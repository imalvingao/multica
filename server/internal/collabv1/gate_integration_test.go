package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// pgGateHarness wires requirement, template and stage gate HTTP stacks onto
// PostgreSQL stores so the gate lifecycle is verified against real rows,
// transactions, events, outbox and notices.
type pgGateHarness struct {
	*reqHarness
	pgGate      *PGGateStore
	pgHandover  *PGHandoverStore
	gateSvc     *GateService
	handoverSvc *HandoverService
	pgReq       *PGRequirementStore
	pgTemplates *PGTemplateStore
	pgNotes     *PGNoteStore
	active      TemplateRecord

	nowMu   sync.Mutex
	nowBase time.Time
	nowTick int
}

func (h *pgGateHarness) now() time.Time {
	h.nowMu.Lock()
	defer h.nowMu.Unlock()
	h.nowTick++
	return h.nowBase.Add(time.Duration(h.nowTick) * time.Second)
}

func newPGGateHarness(t *testing.T, pool *pgxpool.Pool, ctx context.Context, gates ...GateDef) *pgGateHarness {
	t.Helper()
	return newPGGateHarnessWithConfig(t, pool, ctx, gateWorkflowConfig(gates...))
}

func newPGGateHarnessWithConfig(t *testing.T, pool *pgxpool.Pool, ctx context.Context, cfg TemplateConfig) *pgGateHarness {
	t.Helper()
	return newPGGateHarnessWithConfigAndStore(t, pool, ctx, cfg, nil)
}

func newPGGateHarnessWithConfigAndStore(t *testing.T, pool *pgxpool.Pool, ctx context.Context, cfg TemplateConfig, wrapGateStore func(GateStore) GateStore) *pgGateHarness {
	t.Helper()
	h := &pgGateHarness{
		reqHarness:  &reqHarness{templateHarness: newTemplateHarness(t)},
		pgTemplates: NewPGTemplateStore(pool),
		pgReq:       NewPGRequirementStoreWithTx(pool, pool),
		pgNotes:     NewPGNoteStore(pool),
		pgGate:      NewPGGateStoreWithTx(pool, pool),
		pgHandover:  NewPGHandoverStoreWithTx(pool, pool),
		nowBase:     time.Date(2026, 12, 27, 9, 20, 0, 0, time.UTC),
	}
	var gateStore GateStore = h.pgGate
	if wrapGateStore != nil {
		gateStore = wrapGateStore(gateStore)
	}
	h.gateSvc = RegisterGateRoutes(h.rt, GateDeps{
		Gates:        gateStore,
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		People:       h.rt.people,
	})
	h.reqSvc = RegisterRequirementRoutes(h.rt, RequirementDeps{
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Notes:        h.pgNotes,
		Attachments:  NewPGAttachmentStore(pool),
		Reviews:      NewPGReviewStore(pool),
	})
	h.handoverSvc = RegisterHandoverRoutes(h.rt, HandoverDeps{
		Handovers:    h.pgHandover,
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Notes:        h.pgNotes,
	})
	h.reqSvc.Gates = h.gateSvc
	h.reqSvc.Handover = h.handoverSvc
	h.handoverSvc.Gates = h.gateSvc
	h.reqSvc.Now = h.now
	h.gateSvc.Now = h.now
	h.handoverSvc.Now = h.now

	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: h.proj1Scope(), Type: "workflow", Name: "PG gate workflow"}
	rec.ApplyTemplateConfig(cfg)
	created, err := h.pgTemplates.Create(ctx, rec, h.adminA, seedTime)
	if err != nil {
		t.Fatalf("seed PG gate template create: %+v", err)
	}
	active, err := h.pgTemplates.UpdateState(ctx, h.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, seedTime.Add(time.Second))
	if err != nil {
		t.Fatalf("seed PG gate template activate: %+v", err)
	}
	h.active = active
	return h
}

func (h *pgGateHarness) createReq(t *testing.T, creator, title string, roles []any) string {
	t.Helper()
	created := h.createRequirement(t, creator, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    title,
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "deliver stage"},
		"roles":    roles,
	})
	return created["id"].(string)
}

func (h *pgGateHarness) submit(t *testing.T, user, reqID, stage string, proof map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": reqID},
		"stage":   stage,
	}
	if proof != nil {
		payload["proof"] = proof
	}
	return h.do(http.MethodPost, APIPrefix+"/gates", user, jsonBody(payload), writeHeaders(h.nextKey("pg-gate-submit"), ""))
}

func (h *pgGateHarness) submitAs(t *testing.T, p *middleware.Principal, reqID, stage string, proof map[string]any, executor string) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": reqID},
		"stage":   stage,
	}
	if proof != nil {
		payload["proof"] = proof
	}
	if executor != "" {
		payload["actual_executor_user_id"] = executor
	}
	return h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("pg-gate-submit-agent"), ""), p)
}

func (h *pgGateHarness) submitOK(t *testing.T, user, reqID, stage string, proof map[string]any) map[string]any {
	t.Helper()
	return requirementData(t, decodeSuccess(t, h.submit(t, user, reqID, stage, proof), http.StatusCreated))
}

func (h *pgGateHarness) vote(t *testing.T, user, gateID string, payload map[string]any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/gates/"+gateID+"/vote", user, jsonBody(payload), writeHeaders(h.nextKey("pg-gate-vote"), ifMatch))
}

func (h *pgGateHarness) getGate(t *testing.T, user, gateID string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodGet, APIPrefix+"/gates/"+gateID, user, "", nil)
}

func (h *pgGateHarness) addAgent(t *testing.T, agentID, taskID, effectiveUser string) *middleware.Principal {
	t.Helper()
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: effectiveUser, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	h.policies.Add(Policy{
		TenantID:    h.tenantA,
		Scope:       h.proj1Scope(),
		Action:      "*",
		SubjectKind: SubjectAgent,
		SubjectID:   agentID,
		Effect:      EffectAllow,
	})
	return taskP(agentID, taskID, effectiveUser)
}

func pgGateCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, requirementID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.gate WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid`, tenantID, requirementID).Scan(&n); err != nil {
		t.Fatalf("count gate rows: %v", err)
	}
	return n
}

func pgVoteCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, gateID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, tenantID, gateID).Scan(&n); err != nil {
		t.Fatalf("count vote rows: %v", err)
	}
	return n
}

func pgEventCountForRequirement(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, requirementID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text`, tenantID, "requirement:"+requirementID).Scan(&n); err != nil {
		t.Fatalf("count events: %v", err)
	}
	return n
}

func pgNoticeCountForRequirement(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, requirementID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.notice n JOIN collab.event e ON e.id = n.event_id AND e.tenant_id = n.tenant_id WHERE n.tenant_id = $1::uuid AND e.stream = $2::text`, tenantID, "requirement:"+requirementID).Scan(&n); err != nil {
		t.Fatalf("count requirement notices: %v", err)
	}
	return n
}

func pgOutboxCountForRequirement(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, requirementID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id = o.event_id AND e.tenant_id = o.tenant_id WHERE o.tenant_id = $1::uuid AND e.stream = $2::text AND o.destination = 'webhook' AND o.status = 'pending'`, tenantID, "requirement:"+requirementID).Scan(&n); err != nil {
		t.Fatalf("count requirement outbox rows: %v", err)
	}
	return n
}

func TestGatePostgresHTTPIntegrationLifecycle(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGGateHarness(t, pool, ctx,
		GateDef{Stage: "S1", Name: "Product confirmation", Roles: []string{"product_manager"}, CountersignMode: GateModeAny, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager", "developer"}, CountersignMode: GateModeAll, EvidenceRequired: true, ReturnTo: GateReturnPrevious},
		GateDef{Stage: "S3", Name: "Development confirmation", Roles: []string{"engineer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	roles := []any{
		map[string]any{"role": "product_manager", "users": []string{h.leadA}},
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
		map[string]any{"role": "developer", "users": []string{h.adminA}},
		map[string]any{"role": "engineer", "users": []string{h.memberA, h.leadA}},
		map[string]any{"role": "owner", "users": []string{h.memberA}},
	}
	reqID, reqRev := h.createApprovedRequirement(t, h.memberA, "PG gate lifecycle", roles)
	agentID := testUUID(t, 901)
	taskID := testUUID(t, 902)
	agentP := h.addAgent(t, agentID, taskID, h.memberA)

	// Stage order: S2 cannot be submitted before S1 passes.
	rec := h.submit(t, h.adminA, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/too-early"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Fatalf("out-of-order submission persisted gates = %d", n)
	}

	// S1 passes first. Human submitter adminA is not in the S1 roster.
	s1 := h.submitOK(t, h.adminA, reqID, "S1", nil)
	s1ID := s1["id"].(string)
	if s1["status"] != GateStatusPending || s1["next_executable_stage"] != "S1" || s1["actual_executor_user_id"] != h.adminA {
		t.Fatalf("S1 gate = %#v", s1)
	}
	rec = h.vote(t, h.leadA, s1ID, map[string]any{"result": "pass", "reason": "product ok"}, "1")
	s1Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s1Passed["status"] != GateStatusPassed || s1Passed["next_executable_stage"] != "S2" {
		t.Fatalf("S1 passed = %#v", s1Passed)
	}

	// Agent submits stage evidence; the gate snapshot, roster, proof, event,
	// outbox row and checker notices are persisted atomically.
	rec = h.submitAs(t, agentP, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/pdf-arch"}, "")
	createEnv := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, createEnv)
	gate1 := created["id"].(string)
	if created["status"] != GateStatusPending || created["source"] != GateSourceVotes || created["round"] != float64(1) || created["submitted_by_kind"] != "agent" || created["next_executable_stage"] != "S2" {
		t.Fatalf("created gate = %#v", created)
	}
	if _, hasExecutor := created["actual_executor_user_id"]; hasExecutor {
		t.Errorf("pure agent gate invented actual executor: %#v", created)
	}

	var (
		dbSubjectKind, dbSubjectID, dbStage, dbStatus, dbSource, dbKind, dbSubmittedUser, dbExecutor string
		dbRound                                                                                      int
		dbTemplateID                                                                                 string
		dbTemplateVersion, dbTemplateRev                                                             int64
		dbSnapshot, dbRoster, dbProof                                                                []byte
		dbPreviousID                                                                                 string
	)
	if err := pool.QueryRow(ctx, `SELECT subject_kind, subject_id::text, stage, round, template_id::text, template_version, template_rev, status, source, created_by_kind, COALESCE(submitted_by_user::text, ''), COALESCE(actual_executor_user_id::text, ''), snapshot, roster, proof, COALESCE(previous_gate_id::text, '')
		FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gate1).Scan(
		&dbSubjectKind, &dbSubjectID, &dbStage, &dbRound, &dbTemplateID, &dbTemplateVersion, &dbTemplateRev, &dbStatus, &dbSource, &dbKind, &dbSubmittedUser, &dbExecutor, &dbSnapshot, &dbRoster, &dbProof, &dbPreviousID); err != nil {
		t.Fatalf("query persisted gate row: %v", err)
	}
	if dbSubjectKind != "requirement" || dbSubjectID != reqID || dbStage != "S2" || dbRound != 1 || dbTemplateID != h.active.ID || dbTemplateVersion != 1 || dbTemplateRev != h.active.Rev || dbStatus != GateStatusPending || dbSource != GateSourceVotes || dbKind != "agent" || dbSubmittedUser != h.memberA || dbExecutor != "" || dbPreviousID != "" {
		t.Errorf("persisted gate row = %s/%s stage:%s round:%d template:%s v%d r%d status:%s source:%s kind:%s submitted:%s executor:%q prev:%q", dbSubjectKind, dbSubjectID, dbStage, dbRound, dbTemplateID, dbTemplateVersion, dbTemplateRev, dbStatus, dbSource, dbKind, dbSubmittedUser, dbExecutor, dbPreviousID)
	}
	var snapshot GateConfigSnapshot
	if err := json.Unmarshal(dbSnapshot, &snapshot); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if snapshot.Stage != "S2" || snapshot.Name != "Architecture approval" || snapshot.CountersignMode != GateModeAll || !snapshot.EvidenceRequired || snapshot.ReturnTo != GateReturnPrevious || fmt.Sprint(snapshot.StageOrder) != "[S1 S2 S3]" || fmt.Sprint(snapshot.Roles) != "[tech_manager developer]" {
		t.Errorf("persisted snapshot = %+v", snapshot)
	}
	var roster GateRoster
	if err := json.Unmarshal(dbRoster, &roster); err != nil {
		t.Fatalf("unmarshal roster: %v", err)
	}
	if len(roster.Roles) != 2 || roster.Roles[0].Role != "tech_manager" || roster.Roles[1].Role != "developer" || fmt.Sprint(roster.Users) != fmt.Sprint([]string{h.leadA, h.adminA}) || roster.Roles[0].Source != "requirement" || roster.Roles[0].Mode != GateModeAll {
		t.Errorf("persisted roster = %+v", roster)
	}
	var proof Proof
	if err := json.Unmarshal(dbProof, &proof); err != nil || proof.Type != "link" || proof.Ref != "https://docs.example/pdf-arch" {
		t.Errorf("persisted proof = %+v err=%v", proof, err)
	}

	// Persisted event, outbox and checker notices for S2 submission.
	var (
		eventID, eventType, eventActorType, eventActorID, eventSource string
		eventSeq                                                      int64
		eventPayload                                                  []byte
	)
	if err := pool.QueryRow(ctx, `SELECT id::text, seq, type, actor->>'type', actor->>'id', source, payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text ORDER BY seq DESC LIMIT 1`, h.tenantA, "requirement:"+reqID).Scan(&eventID, &eventSeq, &eventType, &eventActorType, &eventActorID, &eventSource, &eventPayload); err != nil {
		t.Fatalf("query submitted event: %v", err)
	}
	if eventSeq != 3 || eventType != "gate.submitted" || eventActorType != "agent" || eventActorID != agentID || eventSource != "demand" || !strings.Contains(string(eventPayload), `"proof_present": true`) || !strings.Contains(string(eventPayload), `"round": 1`) || !strings.Contains(string(eventPayload), `"actual_executor_user_id": ""`) {
		t.Errorf("persisted event = seq:%d type:%s actor:%s/%s source:%s payload:%s", eventSeq, eventType, eventActorType, eventActorID, eventSource, eventPayload)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 3 {
		t.Errorf("outbox rows after S2 submit = %d, want 3", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 4 {
		t.Errorf("notice rows after S2 submit = %d, want 4 (S1 submit/pass + 2 S2 checkers)", n)
	}
	var dbNoticeUsers string
	if err := pool.QueryRow(ctx, `SELECT string_agg(user_id::text, ',' ORDER BY user_id::text) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, eventID).Scan(&dbNoticeUsers); err != nil {
		t.Fatalf("query notice users: %v", err)
	}
	if !strings.Contains(dbNoticeUsers, h.leadA) || !strings.Contains(dbNoticeUsers, h.adminA) {
		t.Errorf("notice users = %s, want %v", dbNoticeUsers, []string{h.leadA, h.adminA})
	}

	// Agent vote is rejected by the human-only guard; non-roster human is denied.
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates/"+gate1+"/vote", `{"result":"pass"}`, writeHeaders(h.nextKey("pg-agent-vote"), "1"), agentP)
	assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	rec = h.vote(t, h.memberA, gate1, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if n := pgVoteCount(t, pool, ctx, h.tenantA, gate1); n != 0 {
		t.Errorf("vote rows after denials = %d, want 0", n)
	}

	// EX-16 blocks archive and close while the gate is pending.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("pg-archive-pending"), reqRev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	rec = h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		`{"to":"closed","comment":"done","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`, writeHeaders(h.nextKey("pg-close-pending"), reqRev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	var state string
	var archived, handoverLocked bool
	if err := pool.QueryRow(ctx, `SELECT state, archived_at IS NOT NULL, handover_lock_id IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&state, &archived, &handoverLocked); err != nil {
		t.Fatalf("query requirement after blocked close: %v", err)
	}
	if state != "approved" || archived || handoverLocked {
		t.Errorf("requirement mutated by blocked close: state=%s archived=%v locked=%v", state, archived, handoverLocked)
	}

	// All-countersign partial pass persists one vote and keeps the gate in flight.
	rec = h.vote(t, h.leadA, gate1, map[string]any{"result": "pass", "reason": "tech approved", "proof": map[string]any{"type": "text", "ref": "reviewed"}}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["round"] != float64(1) || partial["next_executable_stage"] != "S2" || partial["actual_checker"] != h.leadA || partial["rev"] != float64(2) {
		t.Fatalf("partial decision = %#v", partial)
	}
	var dbGateStatus string
	var dbGateRev int64
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gate1).Scan(&dbGateStatus, &dbGateRev); err != nil {
		t.Fatalf("query partial gate: %v", err)
	}
	if dbGateStatus != GateStatusPartiallyPassed || dbGateRev != 2 {
		t.Errorf("persisted partial gate = %s rev %d", dbGateStatus, dbGateRev)
	}
	var (
		dbVoteUser, dbVoteResult, dbVoteReason, dbVoteBasis string
		dbVoteRound                                         int
		dbVoteProof                                         []byte
		dbVoteSoD, dbVoteOverride                           bool
	)
	if err := pool.QueryRow(ctx, `SELECT user_id::text, round, result, reason, proof, separation_of_duties, sod_override, sod_override_basis FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, h.tenantA, gate1).Scan(&dbVoteUser, &dbVoteRound, &dbVoteResult, &dbVoteReason, &dbVoteProof, &dbVoteSoD, &dbVoteOverride, &dbVoteBasis); err != nil {
		t.Fatalf("query partial vote: %v", err)
	}
	if dbVoteUser != h.leadA || dbVoteRound != 1 || dbVoteResult != GateVotePass || dbVoteReason != "tech approved" || !strings.Contains(string(dbVoteProof), "reviewed") || !dbVoteSoD || dbVoteOverride || dbVoteBasis != "" {
		t.Errorf("persisted partial vote = user:%s round:%d result:%s reason:%q proof:%s sod:%v override:%v basis:%q", dbVoteUser, dbVoteRound, dbVoteResult, dbVoteReason, dbVoteProof, dbVoteSoD, dbVoteOverride, dbVoteBasis)
	}

	// Developer returns to the previous stage with a mandatory opinion,
	// superseding S1's passed round.
	rec = h.vote(t, h.adminA, gate1, map[string]any{"result": "return", "reason": "可实施性不足", "return_to": "previous"}, "2")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned || returned["returned_stage"] != "S1" || returned["next_executable_stage"] != "S1" || returned["return_to"] != GateReturnPrevious || returned["rev"] != float64(3) {
		t.Fatalf("returned decision = %#v", returned)
	}
	if ids, _ := returned["superseded_gate_ids"].([]any); len(ids) != 1 || ids[0] != s1ID {
		t.Errorf("return superseded ids = %#v, want [%s]", returned["superseded_gate_ids"], s1ID)
	}
	var dbS1Status string
	if err := pool.QueryRow(ctx, `SELECT status FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, s1ID).Scan(&dbS1Status); err != nil {
		t.Fatalf("query superseded S1: %v", err)
	}
	if dbS1Status != GateStatusSuperseded {
		t.Errorf("S1 status after previous return = %s, want superseded", dbS1Status)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, s1ID); n != 1 {
		t.Errorf("S1 old vote rows = %d, want retained 1", n)
	}
	var dbReturnTo, dbReturnedStage, dbNextStage, dbOutcome, dbDecidedBy string
	var dbDecidedAtSet bool
	if err := pool.QueryRow(ctx, `SELECT status, rev, return_to, returned_stage, next_executable_stage, outcome_reason, COALESCE(decided_by::text, ''), decided_at IS NOT NULL FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gate1).Scan(&dbGateStatus, &dbGateRev, &dbReturnTo, &dbReturnedStage, &dbNextStage, &dbOutcome, &dbDecidedBy, &dbDecidedAtSet); err != nil {
		t.Fatalf("query returned gate fields: %v", err)
	}
	if dbGateStatus != GateStatusReturned || dbGateRev != 3 || dbReturnTo != GateReturnPrevious || dbReturnedStage != "S1" || dbNextStage != "S1" || dbOutcome != "可实施性不足" || dbDecidedBy != h.adminA || !dbDecidedAtSet {
		t.Errorf("persisted returned gate = status:%s rev:%d return_to:%s returned:%s next:%s outcome:%q decided_by:%s at:%v", dbGateStatus, dbGateRev, dbReturnTo, dbReturnedStage, dbNextStage, dbOutcome, dbDecidedBy, dbDecidedAtSet)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, gate1); n != 2 {
		t.Errorf("round1 vote rows = %d, want 2", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 5 {
		t.Errorf("notices after return = %d, want 5", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 5 {
		t.Errorf("outbox rows after return = %d, want 5", n)
	}

	// S2 resubmission is rejected while S1 is superseded.
	rec = h.submitAs(t, agentP, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/pdf-arch-v2"}, "")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// S1 rework passes in round 2, then S2 resubmission creates round 2 and
	// preserves all old rounds and votes.
	s1r2 := h.submitOK(t, h.adminA, reqID, "S1", nil)
	if s1r2["round"] != float64(2) || s1r2["previous_gate_id"] != s1ID || s1r2["status"] != GateStatusPending {
		t.Fatalf("S1 round2 = %#v", s1r2)
	}
	rec = h.vote(t, h.leadA, s1r2["id"].(string), map[string]any{"result": "pass", "reason": "s1 rework ok"}, "1")
	decodeSuccess(t, rec, http.StatusOK)

	rec = h.submitAs(t, agentP, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/pdf-arch-v2"}, "")
	round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	gate2 := round2["id"].(string)
	if gate2 == gate1 || round2["round"] != float64(2) || round2["previous_gate_id"] != gate1 || round2["status"] != GateStatusPending || round2["rev"] != float64(1) {
		t.Fatalf("round2 = %#v", round2)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, gate1); n != 2 {
		t.Errorf("round1 votes after resubmit = %d, want retained 2", n)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, gate2); n != 0 {
		t.Errorf("round2 votes = %d, want 0", n)
	}
	oldDetail := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gate1), http.StatusOK))
	if oldDetail["status"] != GateStatusReturned || len(oldDetail["votes"].([]any)) != 2 {
		t.Errorf("round1 detail after resubmit = %#v", oldDetail)
	}

	// Round 2 completes all-countersign and advances to S3.
	rec = h.vote(t, h.leadA, gate2, map[string]any{"result": "pass", "reason": "r2 tech approved"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.vote(t, h.adminA, gate2, map[string]any{"result": "pass", "reason": "r2 implementable"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["next_executable_stage"] != "S3" || passed["round"] != float64(2) || passed["rev"] != float64(3) {
		t.Fatalf("round2 passed = %#v", passed)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, gate2); n != 2 {
		t.Errorf("round2 vote rows = %d, want 2", n)
	}

	// S3 is required too: archive stays blocked until it passes.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("pg-archive-missing-s3"), reqRev))
	e := assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "S3") {
		t.Errorf("missing S3 message = %q", e.Message)
	}
	s3 := h.submitOK(t, h.adminA, reqID, "S3", nil)
	s3ID := s3["id"].(string)
	rec = h.vote(t, h.memberA, s3ID, map[string]any{"result": "pass", "reason": "dev ok"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.vote(t, h.leadA, s3ID, map[string]any{"result": "pass", "reason": "lead ok"}, "2")
	s3Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s3Passed["status"] != GateStatusPassed || s3Passed["next_executable_stage"] != "" {
		t.Fatalf("S3 passed = %#v", s3Passed)
	}

	// Persisted process event timeline is contiguous and covers every step.
	rows, err := pool.Query(ctx, `SELECT seq, type, payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text ORDER BY seq ASC`, h.tenantA, "requirement:"+reqID)
	if err != nil {
		t.Fatalf("query requirement events: %v", err)
	}
	defer rows.Close()
	var eventTypes []string
	var lastSeq int64
	for rows.Next() {
		var seq int64
		var typ string
		var payload []byte
		if err := rows.Scan(&seq, &typ, &payload); err != nil {
			t.Fatalf("scan event: %v", err)
		}
		if seq != lastSeq+1 {
			t.Errorf("event seq gap: got %d after %d", seq, lastSeq)
		}
		lastSeq = seq
		eventTypes = append(eventTypes, typ)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate requirement events: %v", err)
	}
	wantTypes := []string{
		"gate.submitted", "gate.passed",
		"gate.submitted", "gate.partially_passed", "gate.returned",
		"gate.resubmitted", "gate.passed",
		"gate.resubmitted", "gate.partially_passed", "gate.passed",
		"gate.submitted", "gate.partially_passed", "gate.passed",
	}
	if fmt.Sprint(eventTypes) != fmt.Sprint(wantTypes) {
		t.Errorf("event types = %v, want %v", eventTypes, wantTypes)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 13 {
		t.Errorf("notices after all stages = %d, want 13", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 13 {
		t.Errorf("outbox rows after all stages = %d, want 13", n)
	}

	// After passing every required gate, archive is allowed.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("pg-archive-ok"), reqRev))
	decodeSuccess(t, rec, http.StatusOK)
	if err := pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&archived); err != nil {
		t.Fatalf("query archived requirement: %v", err)
	}
	if !archived {
		t.Error("requirement not archived after all required gates passed")
	}
}

func TestGatePostgresSatisfiabilityActualExecutorExemptionAndOverride(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)

	t.Run("exemption checks evidence before exempt and records system decided fields", func(t *testing.T) {
		h := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S1", Name: "Exempt product check", Roles: []string{"product_manager"}, AllowExempt: true, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
		)
		reqID, reqRev := h.createApprovedRequirement(t, h.memberA, "PG exempt stage", []any{
			map[string]any{"role": "product_manager", "users": []string{h.leadA}},
		})
		rec := h.submit(t, h.memberA, reqID, "S1", nil)
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
			t.Fatalf("evidence rejection created gate rows = %d", n)
		}
		if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
			t.Fatalf("evidence rejection created events = %d", n)
		}
		noticesBefore := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID)
		outboxBefore := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID)
		rec = h.submit(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "exempt-proof"})
		exempt := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		exemptID := exempt["id"].(string)
		if exempt["status"] != GateStatusExempt || exempt["source"] != GateSourceExempt || exempt["exempt"] != true || exempt["basis"] != GateExemptBasisTemplate || exempt["next_executable_stage"] != "" {
			t.Fatalf("exempt gate = %#v", exempt)
		}
		if _, has := exempt["decided_by"]; has {
			t.Errorf("exempt gate decided_by present: %#v", exempt["decided_by"])
		}
		if _, has := exempt["decided_at"]; has {
			t.Errorf("exempt gate decided_at present: %#v", exempt["decided_at"])
		}
		var exemptStatus, exemptSource, exemptBasis, exemptCreatedKind, exemptDecidedBy, exemptDecidedAt, exemptProof, exemptExecutor string
		if err := pool.QueryRow(ctx, `SELECT status, source, basis, created_by_kind, COALESCE(decided_by::text, ''), COALESCE(decided_at::text, ''), proof::text, COALESCE(actual_executor_user_id::text, '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, exemptID).Scan(&exemptStatus, &exemptSource, &exemptBasis, &exemptCreatedKind, &exemptDecidedBy, &exemptDecidedAt, &exemptProof, &exemptExecutor); err != nil {
			t.Fatalf("query exempt gate row: %v", err)
		}
		if exemptStatus != GateStatusExempt || exemptSource != GateSourceExempt || exemptBasis != GateExemptBasisTemplate || exemptCreatedKind != "user" || exemptDecidedBy != "" || exemptDecidedAt != "" || !strings.Contains(exemptProof, "exempt-proof") || exemptExecutor != h.memberA {
			t.Errorf("persisted exempt gate = status:%s source:%s basis:%s kind:%s decided_by:%q at:%q proof:%s executor:%q", exemptStatus, exemptSource, exemptBasis, exemptCreatedKind, exemptDecidedBy, exemptDecidedAt, exemptProof, exemptExecutor)
		}
		if n := pgVoteCount(t, pool, ctx, h.tenantA, exemptID); n != 0 {
			t.Errorf("exempt gate vote rows = %d", n)
		}
		if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesBefore {
			t.Errorf("exempt gate notices = %d, want unchanged %d", n, noticesBefore)
		}
		if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxBefore+1 {
			t.Errorf("exempt gate outbox rows = %d, want %d", n, outboxBefore+1)
		}
		var exemptEventType string
		var exemptEventPayload []byte
		if err := pool.QueryRow(ctx, `SELECT type, payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text`, h.tenantA, "requirement:"+reqID).Scan(&exemptEventType, &exemptEventPayload); err != nil {
			t.Fatalf("query exempt event: %v", err)
		}
		if exemptEventType != "gate.exempted" || !strings.Contains(string(exemptEventPayload), `"exempt": true`) || !strings.Contains(string(exemptEventPayload), `"basis": "template_allow_exempt"`) || !strings.Contains(string(exemptEventPayload), `"source": "exempt"`) {
			t.Errorf("exempt event = %s / %s", exemptEventType, exemptEventPayload)
		}
		rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("pg-exempt-archive"), reqRev))
		decodeSuccess(t, rec, http.StatusOK)
	})

	t.Run("satisfiability and actual executor semantics", func(t *testing.T) {
		h := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S2", Name: "Architecture any", Roles: []string{"engineer"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		roles := []any{map[string]any{"role": "engineer", "users": []string{h.memberA, h.leadA}}}
		// Human executor is in the any group but an independent checker exists:
		// create is allowed, executor vote is denied, other checker passes.
		reqSoD := h.createReq(t, h.memberA, "PG SoD denial", roles)
		gateSoD := h.submitOK(t, h.memberA, reqSoD, "S2", map[string]any{"type": "text", "ref": "delivery"})
		gateSoDID := gateSoD["id"].(string)
		if gateSoD["actual_executor_user_id"] != h.memberA {
			t.Fatalf("actual executor = %#v", gateSoD["actual_executor_user_id"])
		}
		h.audit.Reset()
		rec := h.vote(t, h.memberA, gateSoDID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if n := pgVoteCount(t, pool, ctx, h.tenantA, gateSoDID); n != 0 {
			t.Errorf("votes persisted on SoD denial = %d", n)
		}
		var status string
		var rev int64
		if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gateSoDID).Scan(&status, &rev); err != nil {
			t.Fatalf("query SoD gate: %v", err)
		}
		if status != GateStatusPending || rev != 1 {
			t.Errorf("SoD gate mutated on denial: status=%s rev=%d", status, rev)
		}
		deniedAudits := 0
		for _, ar := range h.audit.Records() {
			if ar.Action == "gate.vote" && ar.Result == "denied" {
				deniedAudits++
				if ar.Metadata["code"] != CodeDenied || ar.TargetID != gateSoDID || ar.ActorID != h.memberA || ar.Metadata["actual_executor_user_id"] != h.memberA {
					t.Errorf("denied audit = %+v", ar)
				}
			}
		}
		if deniedAudits != 1 {
			t.Errorf("denied gate.vote audits = %d, want 1", deniedAudits)
		}
		rec = h.vote(t, h.leadA, gateSoDID, map[string]any{"result": "pass"}, "1")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.leadA {
			t.Fatalf("independent checker pass = %#v", passed)
		}

		// Pure agent submission has no actual executor; the effective user is
		// proxy attribution and may vote as an authorized human checker.
		agentP := h.addAgent(t, testUUID(t, 931), testUUID(t, 932), h.memberA)
		reqProxy := h.createReq(t, h.memberA, "PG pure agent proxy", roles)
		rec = h.submitAs(t, agentP, reqProxy, "S2", map[string]any{"type": "text", "ref": "proxy delivery"}, "")
		proxyGate := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		proxyID := proxyGate["id"].(string)
		if _, has := proxyGate["actual_executor_user_id"]; has {
			t.Errorf("pure agent gate has actual executor: %#v", proxyGate)
		}
		var dbExecutor string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(actual_executor_user_id::text, '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, proxyID).Scan(&dbExecutor); err != nil {
			t.Fatalf("query proxy executor: %v", err)
		}
		if dbExecutor != "" {
			t.Errorf("pure agent actual_executor column = %q, want empty", dbExecutor)
		}
		rec = h.vote(t, h.memberA, proxyID, map[string]any{"result": "pass"}, "1")
		proxyPassed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if proxyPassed["status"] != GateStatusPassed || proxyPassed["actual_checker"] != h.memberA {
			t.Fatalf("effective user could not pass pure agent gate: %#v", proxyPassed)
		}

		// Agent actual executor on any-group: allowed, persisted executor blocks
		// that person from voting and independent checker passes.
		reqAgentExec := h.createReq(t, h.memberA, "PG agent actual executor", roles)
		rec = h.submitAs(t, agentP, reqAgentExec, "S2", map[string]any{"type": "text", "ref": "agent exec delivery"}, h.memberA)
		agentGate := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		agentGateID := agentGate["id"].(string)
		if agentGate["actual_executor_user_id"] != h.memberA || agentGate["submitted_by_user"] != h.memberA {
			t.Fatalf("agent executor gate = %#v", agentGate)
		}
		if err := pool.QueryRow(ctx, `SELECT actual_executor_user_id::text FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, agentGateID).Scan(&dbExecutor); err != nil || dbExecutor != h.memberA {
			t.Errorf("persisted agent actual executor = %q err=%v", dbExecutor, err)
		}
		rec = h.vote(t, h.memberA, agentGateID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.vote(t, h.leadA, agentGateID, map[string]any{"result": "pass"}, "1")
		decodeSuccess(t, rec, http.StatusOK)
		// Agent with recorded human executor is subject to SoD; an all-group
		// containing that executor is rejected before create.
		hAll := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S2", Name: "Architecture all", Roles: []string{"engineer"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqAll := hAll.createReq(t, hAll.memberA, "PG all group executor", []any{map[string]any{"role": "engineer", "users": []string{hAll.memberA, hAll.leadA}}})
		agentAll := hAll.addAgent(t, testUUID(t, 941), testUUID(t, 942), hAll.leadA)
		rec = hAll.submitAs(t, agentAll, reqAll, "S2", map[string]any{"type": "text", "ref": "agent all"}, hAll.memberA)
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if e.Message != "检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任" {
			t.Errorf("satisfiability message = %q", e.Message)
		}
		if n := pgGateCount(t, pool, ctx, hAll.tenantA, reqAll); n != 0 {
			t.Errorf("blocked agent submission created gates = %d", n)
		}
	})

	t.Run("explicit override requires reason and records basis", func(t *testing.T) {
		h := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S2_override", Name: "Shared engineering check", Roles: []string{"engineer"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(false), ReturnTo: GateReturnCurrent},
		)
		reqOverride := h.createReq(t, h.memberA, "PG SoD explicit override", []any{
			map[string]any{"role": "engineer", "users": []string{h.memberA}},
		})
		overrideGate := h.submitOK(t, h.memberA, reqOverride, "S2_override", map[string]any{"type": "text", "ref": "shared delivery"})
		overrideID := overrideGate["id"].(string)
		rec := h.vote(t, h.memberA, overrideID, map[string]any{"result": "pass"}, "1")
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "reason" {
			t.Errorf("override reason field = %q", e.Field)
		}
		h.audit.Reset()
		rec = h.vote(t, h.memberA, overrideID, map[string]any{"result": "pass", "reason": "small team shared approval"}, "1")
		overridePassed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if overridePassed["status"] != GateStatusPassed || overridePassed["separation_of_duties"] != false || overridePassed["separation_of_duties_override"] != true || overridePassed["actual_checker"] != h.memberA || overridePassed["next_executable_stage"] != "" {
			t.Fatalf("override decision = %#v", overridePassed)
		}
		var dbUser, dbResult, dbBasis string
		var dbSoD, dbOverride bool
		if err := pool.QueryRow(ctx, `SELECT user_id::text, result, separation_of_duties, sod_override, sod_override_basis FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, h.tenantA, overrideID).Scan(&dbUser, &dbResult, &dbSoD, &dbOverride, &dbBasis); err != nil {
			t.Fatalf("query override vote row: %v", err)
		}
		if dbUser != h.memberA || dbResult != GateVotePass || dbSoD || !dbOverride || dbBasis != GateSODOverrideBasis {
			t.Errorf("persisted override vote = user:%s result:%s sod:%v override:%v basis:%q", dbUser, dbResult, dbSoD, dbOverride, dbBasis)
		}
		var status string
		var rev int64
		if err := pool.QueryRow(ctx, `SELECT status, rev, COALESCE(decided_by::text, '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, overrideID).Scan(&status, &rev, &dbUser); err != nil {
			t.Fatalf("query override gate: %v", err)
		}
		if status != GateStatusPassed || rev != 2 || dbUser != h.memberA {
			t.Errorf("persisted override gate = status:%s rev:%d decided_by:%s", status, rev, dbUser)
		}
		var overrideEventPayload []byte
		if err := pool.QueryRow(ctx, `SELECT payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text AND type = 'gate.passed' ORDER BY seq DESC LIMIT 1`, h.tenantA, "requirement:"+reqOverride).Scan(&overrideEventPayload); err != nil {
			t.Fatalf("query override event: %v", err)
		}
		if !strings.Contains(string(overrideEventPayload), `"sod_override": true`) || !strings.Contains(string(overrideEventPayload), `"sod_override_basis": "stage_gate.separation_of_duties=false"`) || !strings.Contains(string(overrideEventPayload), `"actual_checker": "`+h.memberA+`"`) || !strings.Contains(string(overrideEventPayload), `"separation_of_duties": false`) {
			t.Errorf("override event payload = %s", overrideEventPayload)
		}
		foundOverrideAudit := false
		for _, ar := range h.audit.Records() {
			if ar.Action == "gate.vote" && ar.Result == "success" && ar.TargetID == overrideID {
				foundOverrideAudit = true
				if ar.Metadata["actual_checker"] != h.memberA || ar.Metadata["sod_override"] != true || ar.Metadata["sod_override_basis"] != GateSODOverrideBasis || ar.Metadata["separation_of_duties"] != false {
					t.Errorf("override audit = %+v", ar)
				}
			}
		}
		if !foundOverrideAudit {
			t.Errorf("missing override success audit: %+v", h.audit.Records())
		}
	})

	t.Run("unmapped role and forbidden candidate persist no rows", func(t *testing.T) {
		h := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S4", Name: "Guest review", Roles: []string{"qa"}, ReturnTo: GateReturnCurrent},
		)
		reqGuest := h.createReq(t, h.memberA, "PG forbidden candidate", []any{
			map[string]any{"role": "qa", "users": []string{h.guestA}},
		})
		rec := h.submit(t, h.memberA, reqGuest, "S4", map[string]any{"type": "text", "ref": "guest"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqGuest); n != 0 {
			t.Errorf("forbidden submission created gates = %d", n)
		}
		h2 := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S3", Name: "Unmapped check", Roles: []string{"ghost_role"}, ReturnTo: GateReturnCurrent},
		)
		reqUnmapped := h2.createReq(t, h2.memberA, "PG unmapped stage", []any{map[string]any{"role": "owner", "users": []string{h2.memberA}}})
		rec = h2.submit(t, h2.memberA, reqUnmapped, "S3", map[string]any{"type": "text", "ref": "no checker"})
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
		if !strings.Contains(e.Message, "角色未分配") {
			t.Errorf("unmapped message = %q", e.Message)
		}
		if n := pgGateCount(t, pool, ctx, h2.tenantA, reqUnmapped); n != 0 {
			t.Errorf("unmapped submission created gate rows = %d", n)
		}
	})

	t.Run("revoked checker permission pauses and reopen creates new round preserving votes", func(t *testing.T) {
		h := newPGGateHarness(t, pool, ctx,
			GateDef{Stage: "S1", Name: "Engineering approval", Roles: []string{"engineer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		)
		reqID := h.createReq(t, h.memberA, "PG pause reopen", []any{
			map[string]any{"role": "engineer", "users": []string{h.leadA, h.adminA}},
		})
		gate := h.submitOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "delivery"})
		gateID := gate["id"].(string)
		rec := h.vote(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "first"}, "1")
		partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial["status"] != GateStatusPartiallyPassed || partial["rev"] != float64(2) {
			t.Fatalf("partial before pause = %#v", partial)
		}
		denyID := testUUID(t, 961)
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
		})
		h.audit.Reset()
		detailEnv := decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK)
		paused := requirementData(t, detailEnv)
		if paused["status"] != GateStatusPaused || paused["rev"] != float64(3) {
			t.Fatalf("paused gate = %#v", paused)
		}
		if !hasString(gateActionsFromBody(t, detailEnv), "reopen") {
			t.Errorf("paused allowed_actions = %#v", detailEnv["allowed_actions"])
		}
		var dbStatus string
		var dbRev int64
		if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gateID).Scan(&dbStatus, &dbRev); err != nil {
			t.Fatalf("query paused gate: %v", err)
		}
		if dbStatus != GateStatusPaused || dbRev != 3 {
			t.Errorf("persisted paused gate = %s rev%d", dbStatus, dbRev)
		}
		var pausedEventPayload []byte
		if err := pool.QueryRow(ctx, `SELECT payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text ORDER BY seq DESC LIMIT 1`, h.tenantA, "requirement:"+reqID).Scan(&pausedEventPayload); err != nil {
			t.Fatalf("query paused event: %v", err)
		}
		if !strings.Contains(string(pausedEventPayload), `"invalid_checkers"`) || !strings.Contains(string(pausedEventPayload), h.adminA) {
			t.Errorf("paused event payload = %s", pausedEventPayload)
		}
		if audits := auditActionsContaining(&gateHarness{reqHarness: h.reqHarness}, "gate.pause"); len(audits) != 1 || audits[0].Result != "success" {
			t.Errorf("gate.pause audit = %+v", audits)
		}
		rec = h.vote(t, h.leadA, gateID, map[string]any{"result": "pass"}, "3")
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if !strings.Contains(e.Message, "paused") || !strings.Contains(e.Message, "reopen") {
			t.Errorf("paused vote message = %q", e.Message)
		}
		if _, derr := h.policies.DeletePolicy(ctx, h.tenantA, denyID, 1); derr != nil {
			t.Fatalf("delete deny policy: %+v", derr)
		}
		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+gateID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("pg-reopen"), "3"))
		reopened := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		newID := reopened["id"].(string)
		if newID == gateID || reopened["round"] != float64(2) || reopened["previous_gate_id"] != gateID || reopened["status"] != GateStatusPending {
			t.Fatalf("reopened gate = %#v", reopened)
		}
		var oldStatus string
		var oldVotes int
		if err := pool.QueryRow(ctx, `SELECT status FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gateID).Scan(&oldStatus); err != nil {
			t.Fatalf("query old paused gate: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, h.tenantA, gateID).Scan(&oldVotes); err != nil {
			t.Fatalf("count old votes: %v", err)
		}
		if oldStatus != GateStatusPaused || oldVotes != 1 {
			t.Errorf("old round after reopen = status:%s votes:%d", oldStatus, oldVotes)
		}
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 2 {
			t.Errorf("gate rows after reopen = %d, want 2", n)
		}
		rec = h.vote(t, h.leadA, newID, map[string]any{"result": "pass"}, "1")
		decodeSuccess(t, rec, http.StatusOK)
		rec = h.vote(t, h.adminA, newID, map[string]any{"result": "pass"}, "2")
		newPassed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if newPassed["status"] != GateStatusPassed || newPassed["round"] != float64(2) {
			t.Fatalf("reopened round passed = %#v", newPassed)
		}
	})
}

func waitForPGRowLockWait(t *testing.T, pool *pgxpool.Pool, ctx context.Context, table string) {
	t.Helper()
	predicate := "%collab." + table + "%"
	for {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND state = 'active' AND query ILIKE $1`, predicate).Scan(&n); err != nil {
			t.Fatalf("query pg_stat_activity: %v", err)
		}
		if n > 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for blocked query on collab.%s", table)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

func TestGatePostgresConcurrentOpenVsCloseRowLock(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	gateDef := GateDef{Stage: "S1", Name: "Stage one", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent}
	h := newPGGateHarness(t, pool, ctx, gateDef)
	cfg := gateWorkflowConfig(gateDef)
	cfg.Normalize()
	snapshot := gateSnapshotFromConfig(gateDef, cfg)
	roles := []any{map[string]any{"role": "pm", "users": []string{h.leadA}}}

	t.Run("archive wins then gate open sees archived requirement", func(t *testing.T) {
		reqID := h.createReq(t, h.memberA, "Concurrent archive first", roles)
		guard := func(gctx context.Context, rec RequirementRecord) *Error {
			return h.gateSvc.CheckRequirementGateGuard(gctx, rec, cfg)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin archive tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		txCtx := withContextTx(ctx, tx)
		// Hold the requirement row lock and archive while uncommitted.
		archivedRec, aerr := h.pgReq.ArchiveGuarded(txCtx, h.tenantA, reqID, 1, h.adminA, time.Now().UTC(), guard)
		if aerr != nil {
			t.Fatalf("archive guarded inside tx: %+v", aerr)
		}
		if !archivedRec.Archived() {
			t.Fatalf("archive did not mark record archived: %+v", archivedRec)
		}

		gateRec := GateRecord{
			Scope:            h.proj1Scope(),
			SubjectKind:      GateSubjectRequirement,
			SubjectID:        reqID,
			Stage:            "S1",
			TemplateID:       h.active.ID,
			TemplateVersion:  h.active.Version,
			TemplateRev:      h.active.Rev,
			CreatedByKind:    "user",
			SubmittedByUser:  h.memberA,
			ActualExecutor:   h.memberA,
			RequirementState: "draft",
			Snapshot:         snapshot,
			Roster: GateRoster{
				Roles: []GateRosterRole{{Role: "pm", Users: []string{h.leadA}, Source: "requirement", Mode: GateModeAll}},
				Users: []string{h.leadA},
			},
			Proof:  Proof{Type: "text", Ref: "concurrent-delivery"},
			Status: GateStatusPending,
			Source: GateSourceVotes,
		}
		type createOutcome struct {
			res GateCreateResult
			err *Error
		}
		started := make(chan struct{})
		done := make(chan createOutcome, 1)
		go func() {
			close(started)
			res, cerr := h.pgGate.Create(ctx, gateRec, "user", h.memberA, time.Now().UTC())
			done <- createOutcome{res: res, err: cerr}
		}()
		<-started
		waitForPGRowLockWait(t, pool, ctx, "requirement")
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit archive tx: %v", err)
		}
		out := <-done
		if out.err == nil {
			t.Fatalf("gate open succeeded after archived requirement: %+v", out.res)
		}
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
			t.Errorf("gate rows after archive won = %d, want 0", n)
		}
		var archived bool
		if err := pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&archived); err != nil {
			t.Fatalf("query archived requirement: %v", err)
		}
		if !archived {
			t.Errorf("requirement not archived")
		}
	})

	t.Run("gate open wins then archive guard blocks under row lock", func(t *testing.T) {
		reqID := h.createReq(t, h.memberA, "Concurrent gate first", roles)
		guard := func(gctx context.Context, rec RequirementRecord) *Error {
			return h.gateSvc.CheckRequirementGateGuard(gctx, rec, cfg)
		}
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin gate tx: %v", err)
		}
		defer func() { _ = tx.Rollback(ctx) }()
		txCtx := withContextTx(ctx, tx)
		gateRec := GateRecord{
			Scope:            h.proj1Scope(),
			SubjectKind:      GateSubjectRequirement,
			SubjectID:        reqID,
			Stage:            "S1",
			TemplateID:       h.active.ID,
			TemplateVersion:  h.active.Version,
			TemplateRev:      h.active.Rev,
			CreatedByKind:    "user",
			SubmittedByUser:  h.memberA,
			ActualExecutor:   h.memberA,
			RequirementState: "draft",
			Snapshot:         snapshot,
			Roster: GateRoster{
				Roles: []GateRosterRole{{Role: "pm", Users: []string{h.leadA}, Source: "requirement", Mode: GateModeAll}},
				Users: []string{h.leadA},
			},
			Proof:  Proof{Type: "text", Ref: "concurrent-delivery"},
			Status: GateStatusPending,
			Source: GateSourceVotes,
		}
		created, cerr := h.pgGate.Create(txCtx, gateRec, "user", h.memberA, time.Now().UTC())
		if cerr != nil {
			t.Fatalf("gate create inside tx: %+v", cerr)
		}
		if created.Record.Status != GateStatusPending {
			t.Fatalf("created gate = %+v", created.Record)
		}
		type archiveOutcome struct {
			rec RequirementRecord
			err *Error
		}
		started := make(chan struct{})
		done := make(chan archiveOutcome, 1)
		go func() {
			close(started)
			rec, aerr := h.pgReq.ArchiveGuarded(ctx, h.tenantA, reqID, 1, h.adminA, time.Now().UTC(), guard)
			done <- archiveOutcome{rec: rec, err: aerr}
		}()
		<-started
		waitForPGRowLockWait(t, pool, ctx, "requirement")
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit gate tx: %v", err)
		}
		out := <-done
		if out.err == nil {
			t.Fatalf("archive succeeded while gate active: %+v", out.rec)
		}
		if out.err.Code != CodeGatePending {
			t.Errorf("archive error = %+v, want GATE_PENDING", out.err)
		}
		var archived bool
		if err := pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&archived); err != nil {
			t.Fatalf("query requirement after blocked archive: %v", err)
		}
		if archived {
			t.Errorf("requirement archived while active gate exists")
		}
		if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 1 {
			t.Errorf("gate rows after gate won = %d, want 1", n)
		}
	})
}

type faultOnceGateAuditSink struct {
	inner  AuditSink
	mu     sync.Mutex
	failed bool
	action string
}

func (s *faultOnceGateAuditSink) Record(ctx context.Context, rec AuditRecord) {
	if rec.Action == s.action {
		s.mu.Lock()
		if !s.failed {
			s.failed = true
			s.mu.Unlock()
			// Abort the enveloping request transaction so the business writes,
			// stored response and this audit insert roll back together.
			if tx := contextTxFrom(ctx); tx != nil {
				_, _ = tx.Exec(ctx, `SELECT 1/0`)
			}
			return
		}
		s.mu.Unlock()
	}
	s.inner.Record(ctx, rec)
}

func TestGatePostgresRequestTransactionAuditRollbackAndRetry(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGGateHarness(t, pool, ctx,
		GateDef{Stage: "S1", Name: "Audit transaction check", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createReq(t, h.memberA, "Audit rollback retry requirement", []any{
		map[string]any{"role": "pm", "users": []string{h.leadA}},
	})
	// Re-mount the gate routes with PostgreSQL idempotency (request
	// transaction) and an audit sink that aborts the request transaction once.
	faultSink := &faultOnceGateAuditSink{inner: NewDBAuditSink(pool), action: "gate.create"}
	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:   h.dir,
		Policies:    h.policies,
		Idempotency: NewPGIdempotencyStore(pool),
		Audit:       faultSink,
	})
	h.gateSvc = RegisterGateRoutes(h.rt, GateDeps{
		Gates:        h.pgGate,
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Audit:        faultSink,
	})
	h.gateSvc.Now = h.now

	var auditBefore int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND project_id = $2::uuid AND action = 'gate.create'`, h.tenantA, h.projA1).Scan(&auditBefore); err != nil {
		t.Fatalf("count audit before: %v", err)
	}
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": reqID},
		"stage":   "S1",
		"proof":   map[string]any{"type": "text", "ref": "audit-retry"},
	}
	const idemKey = "pg-gate-audit-retry"
	body := jsonBody(payload)
	rec := h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, body, writeHeaders(idemKey, ""))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("first request status = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	// The aborted request transaction rolled back gate/vote/event/outbox,
	// notices, idempotency reservation and audit as one unit.
	if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("gate rows after audit failure = %d, want 0", n)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("events after audit failure = %d, want 0", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("outbox rows after audit failure = %d, want 0", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("notices after audit failure = %d, want 0", n)
	}
	var keyRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.request_key WHERE key = $1`, idemKey).Scan(&keyRows); err != nil {
		t.Fatalf("count request_key after failure: %v", err)
	}
	if keyRows != 0 {
		t.Errorf("idempotency reservations after rollback = %d, want 0", keyRows)
	}
	var auditAfterFailure int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND project_id = $2::uuid AND action = 'gate.create'`, h.tenantA, h.projA1).Scan(&auditAfterFailure); err != nil {
		t.Fatalf("count audit after failure: %v", err)
	}
	if auditAfterFailure != auditBefore {
		t.Errorf("audit rows committed despite failure: before=%d after=%d", auditBefore, auditAfterFailure)
	}

	// Retrying with the same idempotency key succeeds exactly once and its
	// success audit is committed in the same request transaction.
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, body, writeHeaders(idemKey, ""))
	created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	gateID := created["id"].(string)
	if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("gate rows after retry = %d, want 1", n)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("events after retry = %d, want 1", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("outbox rows after retry = %d, want 1", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("notices after retry = %d, want 1", n)
	}
	var auditForGate int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = 'gate.create' AND target_id = $2::uuid AND result = 'success'`, h.tenantA, gateID).Scan(&auditForGate); err != nil {
		t.Fatalf("count audit for gate: %v", err)
	}
	if auditForGate != 1 {
		t.Errorf("gate.create audit rows = %d, want 1", auditForGate)
	}
	// Replaying the same key returns the stored 201 without a second write.
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, body, writeHeaders(idemKey, ""))
	replay := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if replay["id"] != gateID {
		t.Errorf("replay gate id = %v, want %v", replay["id"], gateID)
	}
	if n := pgGateCount(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("gate rows after replay = %d, want 1", n)
	}
}
