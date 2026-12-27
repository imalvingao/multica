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

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// pgGateHarness wires requirement, template and stage gate HTTP stacks onto
// PostgreSQL stores so the gate lifecycle is verified against real rows,
// transactions, events, outbox and notices.
type pgGateHarness struct {
	*reqHarness
	pgGate      *PGGateStore
	gateSvc     *GateService
	pgReq       *PGRequirementStore
	pgTemplates *PGTemplateStore
	pgNotes     *PGNoteStore
	active      TemplateRecord

	nowBase time.Time
	nowTick int
}

func (h *pgGateHarness) now() time.Time {
	h.nowTick++
	return h.nowBase.Add(time.Duration(h.nowTick) * time.Second)
}

func newPGGateHarness(t *testing.T, pool *pgxpool.Pool, ctx context.Context, gates ...GateDef) *pgGateHarness {
	t.Helper()
	h := &pgGateHarness{
		reqHarness:  &reqHarness{templateHarness: newTemplateHarness(t)},
		pgTemplates: NewPGTemplateStore(pool),
		pgReq:       NewPGRequirementStoreWithTx(pool, pool),
		pgNotes:     NewPGNoteStore(pool),
		pgGate:      NewPGGateStoreWithTx(pool, pool),
		nowBase:     time.Date(2026, 12, 27, 9, 20, 0, 0, time.UTC),
	}
	h.gateSvc = RegisterGateRoutes(h.rt, GateDeps{
		Gates:        h.pgGate,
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
	h.reqSvc.Gates = h.gateSvc
	h.reqSvc.Now = h.now
	h.gateSvc.Now = h.now

	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	rec := TemplateRecord{Scope: h.proj1Scope(), Type: "workflow", Name: "PG gate workflow"}
	rec.ApplyTemplateConfig(gateWorkflowConfig(gates...))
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

func (h *pgGateHarness) submitAs(t *testing.T, p *middleware.Principal, reqID, stage string, proof map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": reqID},
		"stage":   stage,
	}
	if proof != nil {
		payload["proof"] = proof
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

	// Agent submits stage evidence; the gate snapshot, roster, proof, event,
	// outbox row and checker notices are persisted atomically.
	rec := h.submitAs(t, agentP, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/pdf-arch"})
	createEnv := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, createEnv)
	gate1 := created["id"].(string)
	if created["status"] != GateStatusPending || created["source"] != GateSourceVotes || created["round"] != float64(1) || created["submitted_by_kind"] != "agent" || created["next_executable_stage"] != "S2" {
		t.Fatalf("created gate = %#v", created)
	}

	var (
		dbSubjectKind, dbSubjectID, dbStage, dbStatus, dbSource, dbKind, dbSubmittedUser string
		dbRound                                                                          int
		dbTemplateID                                                                     string
		dbTemplateVersion, dbTemplateRev                                                 int64
		dbSnapshot, dbRoster, dbProof                                                    []byte
		dbPreviousID                                                                     string
	)
	if err := pool.QueryRow(ctx, `SELECT subject_kind, subject_id::text, stage, round, template_id::text, template_version, template_rev, status, source, created_by_kind, COALESCE(submitted_by_user::text, ''), snapshot, roster, proof, COALESCE(previous_gate_id::text, '')
		FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gate1).Scan(
		&dbSubjectKind, &dbSubjectID, &dbStage, &dbRound, &dbTemplateID, &dbTemplateVersion, &dbTemplateRev, &dbStatus, &dbSource, &dbKind, &dbSubmittedUser, &dbSnapshot, &dbRoster, &dbProof, &dbPreviousID); err != nil {
		t.Fatalf("query persisted gate row: %v", err)
	}
	if dbSubjectKind != "requirement" || dbSubjectID != reqID || dbStage != "S2" || dbRound != 1 || dbTemplateID != h.active.ID || dbTemplateVersion != 1 || dbTemplateRev != h.active.Rev || dbStatus != GateStatusPending || dbSource != GateSourceVotes || dbKind != "agent" || dbSubmittedUser != h.memberA || dbPreviousID != "" {
		t.Errorf("persisted gate row = %s/%s stage:%s round:%d template:%s v%d r%d status:%s source:%s kind:%s submitted:%s prev:%q", dbSubjectKind, dbSubjectID, dbStage, dbRound, dbTemplateID, dbTemplateVersion, dbTemplateRev, dbStatus, dbSource, dbKind, dbSubmittedUser, dbPreviousID)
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

	// Persisted event, outbox and checker notices.
	var (
		eventID, eventType, eventActorType, eventActorID, eventSource string
		eventSeq                                                      int64
		eventPayload                                                  []byte
	)
	if err := pool.QueryRow(ctx, `SELECT id::text, seq, type, actor->>'type', actor->>'id', source, payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text ORDER BY seq ASC`, h.tenantA, "requirement:"+reqID).Scan(&eventID, &eventSeq, &eventType, &eventActorType, &eventActorID, &eventSource, &eventPayload); err != nil {
		t.Fatalf("query submitted event: %v", err)
	}
	if eventSeq != 1 || eventType != "gate.submitted" || eventActorType != "agent" || eventActorID != agentID || eventSource != "demand" || !strings.Contains(string(eventPayload), `"proof_present": true`) || !strings.Contains(string(eventPayload), `"round": 1`) {
		t.Errorf("persisted event = seq:%d type:%s actor:%s/%s source:%s payload:%s", eventSeq, eventType, eventActorType, eventActorID, eventSource, eventPayload)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("outbox rows after submit = %d, want 1", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 2 {
		t.Errorf("notice rows after submit = %d, want 2 roster checkers", n)
	}
	var dbNoticeUsers string
	if err := pool.QueryRow(ctx, `SELECT string_agg(user_id::text, ',' ORDER BY user_id::text) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, eventID).Scan(&dbNoticeUsers); err != nil {
		t.Fatalf("query notice users: %v", err)
	}
	wantUsers := []string{h.leadA, h.adminA}
	if strings.Contains(dbNoticeUsers, h.leadA) == false || strings.Contains(dbNoticeUsers, h.adminA) == false {
		t.Errorf("notice users = %s, want %v", dbNoticeUsers, wantUsers)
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
		dbVoteUser, dbVoteResult, dbVoteReason string
		dbVoteRound                            int
		dbVoteProof                            []byte
		dbVoteSoD, dbVoteOverride              bool
	)
	if err := pool.QueryRow(ctx, `SELECT user_id::text, round, result, reason, proof, separation_of_duties, sod_override FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, h.tenantA, gate1).Scan(&dbVoteUser, &dbVoteRound, &dbVoteResult, &dbVoteReason, &dbVoteProof, &dbVoteSoD, &dbVoteOverride); err != nil {
		t.Fatalf("query partial vote: %v", err)
	}
	if dbVoteUser != h.leadA || dbVoteRound != 1 || dbVoteResult != GateVotePass || dbVoteReason != "tech approved" || !strings.Contains(string(dbVoteProof), "reviewed") || !dbVoteSoD || dbVoteOverride {
		t.Errorf("persisted partial vote = user:%s round:%d result:%s reason:%q proof:%s sod:%v override:%v", dbVoteUser, dbVoteRound, dbVoteResult, dbVoteReason, dbVoteProof, dbVoteSoD, dbVoteOverride)
	}

	// Developer returns to the previous stage with a mandatory opinion.
	rec = h.vote(t, h.adminA, gate1, map[string]any{"result": "return", "reason": "可实施性不足", "return_to": "previous"}, "2")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned || returned["returned_stage"] != "S1" || returned["next_executable_stage"] != "S1" || returned["return_to"] != GateReturnPrevious || returned["rev"] != float64(3) {
		t.Fatalf("returned decision = %#v", returned)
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
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 3 {
		t.Errorf("notices after return = %d, want 3 (2 roster + submitter completion)", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 3 {
		t.Errorf("outbox rows after return = %d, want 3", n)
	}

	// Resubmission creates round 2 linked to round 1 and keeps round 1 votes.
	rec = h.submitAs(t, agentP, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/pdf-arch-v2"})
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
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 5 {
		t.Errorf("notices after resubmit = %d, want 5 (previous 3 + 2 new checkers)", n)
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
	if err := pool.QueryRow(ctx, `SELECT status, rev, next_executable_stage, COALESCE(decided_by::text, '') FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, gate2).Scan(&dbGateStatus, &dbGateRev, &dbNextStage, &dbDecidedBy); err != nil {
		t.Fatalf("query passed gate: %v", err)
	}
	if dbGateStatus != GateStatusPassed || dbGateRev != 3 || dbNextStage != "S3" || dbDecidedBy != h.adminA {
		t.Errorf("persisted passed gate = %s rev%d next%s decided_by%s", dbGateStatus, dbGateRev, dbNextStage, dbDecidedBy)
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
	wantTypes := []string{"gate.submitted", "gate.partially_passed", "gate.returned", "gate.resubmitted", "gate.partially_passed", "gate.passed"}
	if fmt.Sprint(eventTypes) != fmt.Sprint(wantTypes) {
		t.Errorf("event types = %v, want %v", eventTypes, wantTypes)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 6 {
		t.Errorf("notices after pass = %d, want 6", n)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != 6 {
		t.Errorf("outbox rows after pass = %d, want 6", n)
	}

	// After passing there is no pending gate, so archive is allowed.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("pg-archive-ok"), reqRev))
	decodeSuccess(t, rec, http.StatusOK)
	if err := pool.QueryRow(ctx, `SELECT archived_at IS NOT NULL FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, reqID).Scan(&archived); err != nil {
		t.Fatalf("query archived requirement: %v", err)
	}
	if !archived {
		t.Error("requirement not archived after gate passed")
	}
}

func TestGatePostgresSoDOverrideExemptUnmappedAndConcurrency(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGGateHarness(t, pool, ctx,
		GateDef{Stage: "S1", Name: "Exempt product check", Roles: []string{"product_manager"}, AllowExempt: true, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Separated engineering check", Roles: []string{"engineer"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2_override", Name: "Shared engineering check", Roles: []string{"engineer"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(false), ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S3", Name: "Unmapped check", Roles: []string{"ghost_role"}, ReturnTo: GateReturnCurrent},
	)
	ownerRole := map[string]any{"role": "owner", "users": []string{h.memberA}}

	// Default separation of duties rejects the human executor as checker and
	// leaves no vote, event or revision change behind.
	reqSoD := h.createReq(t, h.memberA, "PG SoD denial", []any{
		map[string]any{"role": "engineer", "users": []string{h.memberA, h.leadA}},
		ownerRole,
	})
	gateSoD := h.submitOK(t, h.memberA, reqSoD, "S2", map[string]any{"type": "text", "ref": "delivery"})
	gateSoDID := gateSoD["id"].(string)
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
			if ar.Metadata["code"] != CodeDenied || ar.TargetID != gateSoDID || ar.ActorID != h.memberA {
				t.Errorf("denied audit = %+v", ar)
			}
		}
	}
	if deniedAudits != 1 {
		t.Errorf("denied gate.vote audits = %d, want 1", deniedAudits)
	}

	// Explicit SoD override allows the same person and records actual checker
	// and override truthfully in vote row, gate, event and audit.
	reqOverride := h.createReq(t, h.memberA, "PG SoD explicit override", []any{
		map[string]any{"role": "engineer", "users": []string{h.memberA}},
		ownerRole,
	})
	overrideGate := h.submitOK(t, h.memberA, reqOverride, "S2_override", map[string]any{"type": "text", "ref": "shared delivery"})
	overrideID := overrideGate["id"].(string)
	h.audit.Reset()
	rec = h.vote(t, h.memberA, overrideID, map[string]any{"result": "pass", "reason": "small team shared approval"}, "1")
	overridePassed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if overridePassed["status"] != GateStatusPassed || overridePassed["separation_of_duties"] != false || overridePassed["separation_of_duties_override"] != true || overridePassed["actual_checker"] != h.memberA || overridePassed["next_executable_stage"] != "S3" {
		t.Fatalf("override decision = %#v", overridePassed)
	}
	var (
		dbUser, dbResult string
		dbSoD            bool
		dbOverride       bool
	)
	if err := pool.QueryRow(ctx, `SELECT user_id::text, result, separation_of_duties, sod_override FROM collab.vote WHERE tenant_id = $1::uuid AND gate_id = $2::uuid`, h.tenantA, overrideID).Scan(&dbUser, &dbResult, &dbSoD, &dbOverride); err != nil {
		t.Fatalf("query override vote row: %v", err)
	}
	if dbUser != h.memberA || dbResult != GateVotePass || dbSoD || !dbOverride {
		t.Errorf("persisted override vote = user:%s result:%s sod:%v override:%v", dbUser, dbResult, dbSoD, dbOverride)
	}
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
	if !strings.Contains(string(overrideEventPayload), `"sod_override": true`) || !strings.Contains(string(overrideEventPayload), `"actual_checker": "`+h.memberA+`"`) || !strings.Contains(string(overrideEventPayload), `"separation_of_duties": false`) {
		t.Errorf("override event payload = %s", overrideEventPayload)
	}
	foundOverrideAudit := false
	for _, ar := range h.audit.Records() {
		if ar.Action == "gate.vote" && ar.Result == "success" && ar.TargetID == overrideID {
			foundOverrideAudit = true
			if ar.Metadata["actual_checker"] != h.memberA || ar.Metadata["sod_override"] != true || ar.Metadata["separation_of_duties"] != false {
				t.Errorf("override audit = %+v", ar)
			}
		}
	}
	if !foundOverrideAudit {
		t.Errorf("missing override success audit: %+v", h.audit.Records())
	}

	// Explicit template exemption writes exempt + basis + event + outbox and
	// emits no checker notices, even when the role has no mapped person/evidence.
	reqExempt := h.createReq(t, h.memberA, "PG exempt stage", []any{ownerRole})
	noticesBefore := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqExempt)
	outboxBefore := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqExempt)
	rec = h.submit(t, h.memberA, reqExempt, "S1", nil)
	exempt := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	exemptID := exempt["id"].(string)
	if exempt["status"] != GateStatusExempt || exempt["source"] != GateSourceExempt || exempt["exempt"] != true || exempt["basis"] != GateExemptBasisTemplate || exempt["next_executable_stage"] != "S2" {
		t.Fatalf("exempt gate = %#v", exempt)
	}
	var exemptCreatedKind, exemptBasis, exemptDecidedBy, exemptDecidedAt, exemptProof string
	if err := pool.QueryRow(ctx, `SELECT status, source, basis, created_by_kind, COALESCE(decided_by::text, ''), COALESCE(decided_at::text, ''), proof::text FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, exemptID).Scan(&status, &dbUser, &exemptBasis, &exemptCreatedKind, &exemptDecidedBy, &exemptDecidedAt, &exemptProof); err != nil {
		t.Fatalf("query exempt gate row: %v", err)
	}
	if status != GateStatusExempt || dbUser != GateSourceExempt || exemptBasis != GateExemptBasisTemplate || exemptCreatedKind != "user" || exemptDecidedBy != h.memberA || exemptDecidedAt == "" || exemptProof != "{}" {
		t.Errorf("persisted exempt gate = status:%s source:%s basis:%s kind:%s decided_by:%s at:%s proof:%s", status, dbUser, exemptBasis, exemptCreatedKind, exemptDecidedBy, exemptDecidedAt, exemptProof)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, exemptID); n != 0 {
		t.Errorf("exempt gate vote rows = %d", n)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqExempt); n != noticesBefore {
		t.Errorf("exempt gate notices = %d, want unchanged %d", n, noticesBefore)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqExempt); n != outboxBefore+1 {
		t.Errorf("exempt gate outbox rows = %d, want %d", n, outboxBefore+1)
	}
	var exemptEventType string
	var exemptEventPayload []byte
	if err := pool.QueryRow(ctx, `SELECT type, payload FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text`, h.tenantA, "requirement:"+reqExempt).Scan(&exemptEventType, &exemptEventPayload); err != nil {
		t.Fatalf("query exempt event: %v", err)
	}
	if exemptEventType != "gate.exempted" || !strings.Contains(string(exemptEventPayload), `"exempt": true`) || !strings.Contains(string(exemptEventPayload), `"basis": "template_allow_exempt"`) || !strings.Contains(string(exemptEventPayload), `"source": "exempt"`) {
		t.Errorf("exempt event = %s / %s", exemptEventType, exemptEventPayload)
	}

	// Unmapped role is blocked and persists no gate row.
	reqUnmapped := h.createReq(t, h.memberA, "PG unmapped stage", []any{ownerRole})
	rec = h.submit(t, h.memberA, reqUnmapped, "S3", map[string]any{"type": "text", "ref": "no checker"})
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped message = %q", e.Message)
	}
	if n := pgGateCount(t, pool, ctx, h.tenantA, reqUnmapped); n != 0 {
		t.Errorf("unmapped submission created gate rows = %d", n)
	}

	// Two checkers voting concurrently against the same revision: one commits
	// and the other gets REV_CONFLICT; the gate then completes with the second.
	reqRace := h.createReq(t, h.memberA, "PG concurrent votes", []any{
		map[string]any{"role": "engineer", "users": []string{h.leadA, h.memberA}},
		ownerRole,
	})
	// Admin submits so both roster checkers are independent of the executor.
	raceGate := h.submitOK(t, h.adminA, reqRace, "S2", map[string]any{"type": "text", "ref": "race delivery"})
	raceID := raceGate["id"].(string)
	type voteOutcome struct {
		actor string
		res   GateVoteResult
		err   *Error
	}
	start := make(chan struct{})
	results := make(chan voteOutcome, 2)
	var wg sync.WaitGroup
	for _, actor := range []string{h.leadA, h.memberA} {
		wg.Add(1)
		go func(actor string) {
			defer wg.Done()
			<-start
			res, verr := h.pgGate.Vote(ctx, GateVoteInput{
				TenantID:    h.tenantA,
				GateID:      raceID,
				ExpectedRev: 1,
				ActorID:     actor,
				ActorKind:   "user",
				Result:      GateVotePass,
				Reason:      "concurrent pass",
			})
			results <- voteOutcome{actor: actor, res: res, err: verr}
		}(actor)
	}
	close(start)
	wg.Wait()
	close(results)
	var winner string
	var loser string
	wins, conflicts := 0, 0
	for out := range results {
		if out.err == nil {
			wins++
			winner = out.actor
		} else if out.err.Code == CodeRevConflict {
			conflicts++
			loser = out.actor
		} else {
			t.Errorf("unexpected concurrent vote error for %s: %+v", out.actor, out.err)
		}
	}
	if wins != 1 || conflicts != 1 || winner == "" || loser == "" {
		t.Fatalf("concurrent vote outcomes = wins:%d conflicts:%d winner:%s loser:%s", wins, conflicts, winner, loser)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, raceID); n != 1 {
		t.Errorf("vote rows after concurrent votes = %d, want 1", n)
	}
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, raceID).Scan(&status, &rev); err != nil {
		t.Fatalf("query race gate: %v", err)
	}
	if status != GateStatusPartiallyPassed || rev != 2 {
		t.Errorf("race gate after first commit = status:%s rev:%d", status, rev)
	}
	// The loser retries with the fresh revision and completes all-countersign.
	final, verr := h.pgGate.Vote(ctx, GateVoteInput{
		TenantID:    h.tenantA,
		GateID:      raceID,
		ExpectedRev: 2,
		ActorID:     loser,
		ActorKind:   "user",
		Result:      GateVotePass,
		Reason:      "retry after conflict",
	})
	if verr != nil {
		t.Fatalf("retry vote error: %+v", verr)
	}
	if final.Record.Status != GateStatusPassed || final.Record.Rev != 3 || final.Record.NextExecutableStage != "S2_override" {
		t.Errorf("final race gate = status:%s rev:%d next:%s", final.Record.Status, final.Record.Rev, final.Record.NextExecutableStage)
	}
	if n := pgVoteCount(t, pool, ctx, h.tenantA, raceID); n != 2 {
		t.Errorf("vote rows after retry = %d, want 2", n)
	}
}
