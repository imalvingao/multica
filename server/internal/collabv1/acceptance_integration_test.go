package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgAcceptanceHarness wires the acceptance HTTP stack onto the PostgreSQL
// acceptance, template and requirement stores so acceptance rounds, events,
// outbox rows and notices are verified against real transactions.
type pgAcceptanceHarness struct {
	*pgGateHarness
	pgAcceptance *PGAcceptanceStore
	accSvc       *AcceptanceService
}

func newPGAcceptanceHarness(t *testing.T, pool *pgxpool.Pool, ctx context.Context, cfg TemplateConfig) *pgAcceptanceHarness {
	t.Helper()
	h := &pgAcceptanceHarness{pgGateHarness: newPGGateHarnessWithConfig(t, pool, ctx, cfg)}
	h.pgAcceptance = NewPGAcceptanceStoreWithTx(pool, pool)
	h.accSvc = RegisterAcceptanceRoutes(h.rt, AcceptanceDeps{
		Acceptances:  h.pgAcceptance,
		Requirements: h.pgReq,
		Templates:    h.pgTemplates,
		Gates:        h.pgGate,
		People:       h.rt.people,
		Audit:        h.audit,
	})
	h.accSvc.Now = h.now
	return h
}

func (h *pgAcceptanceHarness) newReq(t *testing.T, creator, owner, title string, roles []any) string {
	t.Helper()
	payload := map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    title,
		"priority": "p1",
		"roles":    roles,
	}
	if owner != "" {
		payload["owner"] = owner
	}
	created := h.createRequirement(t, creator, payload)
	return created["id"].(string)
}

func (h *pgAcceptanceHarness) createAccRaw(t *testing.T, user string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/acceptances", user, jsonBody(payload), writeHeaders(h.nextKey("pg-acc-create"), ""))
}

func (h *pgAcceptanceHarness) createAcc(t *testing.T, user string, payload map[string]any) map[string]any {
	t.Helper()
	return requirementData(t, decodeSuccess(t, h.createAccRaw(t, user, payload), http.StatusCreated))
}

func (h *pgAcceptanceHarness) decideAccRaw(t *testing.T, user, id string, payload map[string]any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", user, jsonBody(payload), writeHeaders(h.nextKey("pg-acc-decide"), ifMatch))
}

func (h *pgAcceptanceHarness) decideAcc(t *testing.T, user, id string, payload map[string]any, ifMatch string) map[string]any {
	t.Helper()
	return requirementData(t, decodeSuccess(t, h.decideAccRaw(t, user, id, payload, ifMatch), http.StatusOK))
}

func (h *pgAcceptanceHarness) listAcc(t *testing.T, user, extra string) map[string]any {
	t.Helper()
	path := APIPrefix + "/acceptances?" + h.scopeQuery(h.proj1Scope())
	if extra != "" {
		path += "&" + extra
	}
	return decodeSuccess(t, h.do(http.MethodGet, path, user, "", nil), http.StatusOK)
}

func pgAcceptanceCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, reqID string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.acceptance WHERE tenant_id = $1::uuid AND subject_kind = 'requirement' AND subject_id = $2::uuid`, tenantID, reqID).Scan(&n); err != nil {
		t.Fatalf("count acceptance rows: %v", err)
	}
	return n
}

func pgAcceptanceCountForKey(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, reqID, key string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.acceptance WHERE tenant_id = $1::uuid AND subject_id = $2::uuid AND key = $3::text`, tenantID, reqID, key).Scan(&n); err != nil {
		t.Fatalf("count acceptance rows for key: %v", err)
	}
	return n
}

func pgLatestEvent(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, stream string) (eventID, eventType, actorType, actorID, source string, seq int64, payload []byte) {
	t.Helper()
	if err := pool.QueryRow(ctx, `SELECT id::text, seq, type, actor->>'type', actor->>'id', source, payload
		FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text ORDER BY seq DESC LIMIT 1`, tenantID, stream).Scan(
		&eventID, &seq, &eventType, &actorType, &actorID, &source, &payload); err != nil {
		t.Fatalf("query latest event: %v", err)
	}
	return
}

func pgGateSnapshot(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, gateID string) (string, int64) {
	t.Helper()
	var status string
	var rev int64
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.gate WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, gateID).Scan(&status, &rev); err != nil {
		t.Fatalf("query gate snapshot: %v", err)
	}
	return status, rev
}

func TestAcceptancePostgresHTTPIntegrationLifecycle(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{
			Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage,
			Roles: []string{"tester"}, Criteria: "stage criteria", EvidenceRequired: true,
			ReturnTo: AcceptanceReturnResubmit,
		},
		AcceptanceDef{
			Key: "second_review", Name: "Second review", Kind: AcceptanceKindStage,
			Assignees: []string{testUUID(t, 31)}, Criteria: "second criteria", EvidenceRequired: false,
			ReturnTo: "S1",
		},
	)
	cfg.Gates = []GateDef{{
		Stage: "S1", Name: "Product gate", Enabled: boolRef(true),
		Roles: []string{"product_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent,
	}}
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	reqID := h.newReq(t, h.memberA, h.adminA, "PG acceptance lifecycle", []any{
		map[string]any{"role": "tester", "users": []string{h.memberA}},
		map[string]any{"role": "product_manager", "users": []string{h.leadA}},
	})

	s1 := requirementData(t, decodeSuccess(t, h.submit(t, h.adminA, reqID, "S1", nil), http.StatusCreated))
	gateID := s1["id"].(string)
	passedGate := requirementData(t, decodeSuccess(t, h.vote(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "gate ok"}, "1"), http.StatusOK))
	if passedGate["status"] != GateStatusPassed {
		t.Fatalf("S1 gate = %#v", passedGate)
	}
	gateStatus, gateRev := pgGateSnapshot(t, pool, ctx, h.tenantA, gateID)
	if gateStatus != GateStatusPassed || gateRev != 2 {
		t.Fatalf("persisted gate snapshot = %s rev %d", gateStatus, gateRev)
	}

	eventsBefore := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	outboxBefore := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	noticesBefore := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID)

	createPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
		"proof":   map[string]any{"type": "text", "ref": "submitted-proof"},
	}
	created := h.createAcc(t, h.memberA, createPayload)
	firstID := created["id"].(string)
	if created["status"] != AcceptanceResultPending || created["round"] != float64(1) || created["source"] != AcceptanceSourceConfiguredRole || created["decision_source"] != AcceptanceDecisionSourceStage {
		t.Fatalf("created acceptance = %#v", created)
	}

	var (
		dbSubjectKind, dbSubjectID, dbKey, dbKind, dbStatus, dbSource, dbReturn, dbCreatedByKind, dbAssignee string
		dbRound                                                                                              int
		dbTemplateID                                                                                         string
		dbTemplateVersion, dbTemplateRev, dbRev                                                              int64
		dbAssignees, dbRoles, dbProof                                                                        []byte
		dbEvidence                                                                                           bool
		dbDecidedBy                                                                                          string
	)
	if err := pool.QueryRow(ctx, `SELECT subject_kind, subject_id::text, key, kind, round, template_id::text, template_version, template_rev,
		status, source, COALESCE(assignee::text, ''), assignees, roles, evidence_required, proof, return_to, created_by_kind, COALESCE(decided_by::text, ''), rev
		FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, firstID).Scan(
		&dbSubjectKind, &dbSubjectID, &dbKey, &dbKind, &dbRound, &dbTemplateID, &dbTemplateVersion, &dbTemplateRev,
		&dbStatus, &dbSource, &dbAssignee, &dbAssignees, &dbRoles, &dbEvidence, &dbProof, &dbReturn, &dbCreatedByKind, &dbDecidedBy, &dbRev); err != nil {
		t.Fatalf("query persisted acceptance: %v", err)
	}
	if dbSubjectKind != "requirement" || dbSubjectID != reqID || dbKey != "stage_review" || dbKind != AcceptanceKindStage || dbRound != 1 || dbRev != 1 {
		t.Errorf("persisted acceptance identity = %s/%s key:%s kind:%s round:%d rev:%d", dbSubjectKind, dbSubjectID, dbKey, dbKind, dbRound, dbRev)
	}
	if dbTemplateID != h.active.ID || dbTemplateVersion != 1 || dbTemplateRev != h.active.Rev {
		t.Errorf("persisted template refs = %s v%d r%d, want %s v1 r%d", dbTemplateID, dbTemplateVersion, dbTemplateRev, h.active.ID, h.active.Rev)
	}
	if dbStatus != AcceptanceResultPending || dbSource != AcceptanceSourceConfiguredRole || dbAssignee != h.memberA || dbEvidence != true || dbReturn != AcceptanceReturnResubmit || dbCreatedByKind != "user" || dbDecidedBy != "" {
		t.Errorf("persisted acceptance state = %s source:%s assignee:%s evidence:%v return:%s by:%s decided:%q", dbStatus, dbSource, dbAssignee, dbEvidence, dbReturn, dbCreatedByKind, dbDecidedBy)
	}
	var assignees []string
	var roles []string
	if err := json.Unmarshal(dbAssignees, &assignees); err != nil || len(assignees) != 1 || assignees[0] != h.memberA {
		t.Errorf("persisted assignees = %s err=%v", dbAssignees, err)
	}
	if err := json.Unmarshal(dbRoles, &roles); err != nil || len(roles) != 1 || roles[0] != "tester" {
		t.Errorf("persisted roles = %s err=%v", dbRoles, err)
	}
	var proof Proof
	if err := json.Unmarshal(dbProof, &proof); err != nil || proof.Type != "text" || proof.Ref != "submitted-proof" {
		t.Errorf("persisted proof = %s err=%v", dbProof, err)
	}

	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsBefore+1 {
		t.Errorf("events after create = %d, want %d", n, eventsBefore+1)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxBefore+1 {
		t.Errorf("outbox after create = %d, want %d", n, outboxBefore+1)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesBefore+1 {
		t.Errorf("notices after create = %d, want %d", n, noticesBefore+1)
	}
	eventID, eventType, actorType, actorID, source, _, payload := pgLatestEvent(t, pool, ctx, h.tenantA, "requirement:"+reqID)
	if eventType != "acceptance.submitted" || actorType != "user" || actorID != h.memberA || source != "demand" {
		t.Errorf("create event = type:%s actor:%s/%s source:%s", eventType, actorType, actorID, source)
	}
	if !strings.Contains(string(payload), `"acceptance_id"`) || !strings.Contains(string(payload), `"decision_source": "stage"`) || !strings.Contains(string(payload), `"evidence_required": true`) || !strings.Contains(string(payload), `"requirement_id"`) {
		t.Errorf("create event payload = %s", payload)
	}
	var noticeUser string
	if err := pool.QueryRow(ctx, `SELECT string_agg(user_id::text, ',') FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, eventID).Scan(&noticeUser); err != nil {
		t.Fatalf("query create notice users: %v", err)
	}
	if noticeUser != h.memberA {
		t.Errorf("create notice users = %q, want %s", noticeUser, h.memberA)
	}

	countAfterCreate := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID)
	eventsNow := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	outboxNow := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	noticesNow := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	assertError(t, h.createAccRaw(t, h.memberA, createPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	assertError(t, h.decideAccRaw(t, h.leadA, firstID, map[string]any{
		"result": AcceptanceResultPassed,
		"proof":  map[string]any{"type": "text", "ref": "non-assignee"},
	}, "1"), http.StatusForbidden, CodeDenied)
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != countAfterCreate {
		t.Errorf("acceptance rows after rejected writes = %d, want %d", n, countAfterCreate)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsNow {
		t.Errorf("events after rejected writes = %d, want %d", n, eventsNow)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxNow {
		t.Errorf("outbox after rejected writes = %d, want %d", n, outboxNow)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesNow {
		t.Errorf("notices after rejected writes = %d, want %d", n, noticesNow)
	}

	passed := h.decideAcc(t, h.memberA, firstID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "stage accepted",
		"proof":  map[string]any{"type": "text", "ref": "accepted-proof"},
	}, "1")
	if passed["status"] != AcceptanceResultPassed || passed["actual_acceptor"] != h.memberA {
		t.Fatalf("passed acceptance = %#v", passed)
	}
	var reason string
	var decidedAtSet bool
	var revAfter int64
	var statusAfter string
	if err := pool.QueryRow(ctx, `SELECT status, reason, COALESCE(decided_by::text, ''), decided_at IS NOT NULL, rev
		FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, firstID).Scan(&statusAfter, &reason, &dbDecidedBy, &decidedAtSet, &revAfter); err != nil {
		t.Fatalf("query passed acceptance again: %v", err)
	}
	if statusAfter != AcceptanceResultPassed || reason != "stage accepted" || dbDecidedBy != h.memberA || !decidedAtSet || revAfter != 2 {
		t.Errorf("persisted passed acceptance = status:%s reason:%q decided:%s decided_at:%v rev:%d", statusAfter, reason, dbDecidedBy, decidedAtSet, revAfter)
	}
	_, eventType, actorType, actorID, _, _, payload = pgLatestEvent(t, pool, ctx, h.tenantA, "requirement:"+reqID)
	if eventType != "acceptance.passed" || actorType != "user" || actorID != h.memberA || !strings.Contains(string(payload), `"actual_acceptor": "`+h.memberA+`"`) {
		t.Errorf("pass event = type:%s actor:%s/%s payload:%s", eventType, actorType, actorID, payload)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxNow+1 {
		t.Errorf("outbox after pass = %d, want %d", n, outboxNow+1)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesNow+1 {
		t.Errorf("notices after pass = %d, want %d", n, noticesNow+1)
	}

	second := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	secondID := second["id"].(string)
	if second["source"] != AcceptanceSourceConfiguredAssignee || second["assignee"] != h.leadA || second["return_to"] != "S1" {
		t.Fatalf("second review created = %#v", second)
	}
	assertError(t, h.decideAccRaw(t, h.leadA, secondID, map[string]any{"result": AcceptanceResultReturned, "reason": "stale"}, "2"), http.StatusConflict, CodeRevConflict)
	if n := pgAcceptanceCountForKey(t, pool, ctx, h.tenantA, reqID, "second_review"); n != 1 {
		t.Fatalf("second_review rows after stale conflict = %d, want 1", n)
	}
	returned := h.decideAcc(t, h.leadA, secondID, map[string]any{"result": AcceptanceResultReturned, "reason": "needs revision"}, "1")
	if returned["status"] != AcceptanceResultReturned || returned["returned_to"] != "S1" {
		t.Fatalf("returned decision = %#v", returned)
	}
	round2 := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	round2ID := round2["id"].(string)
	if round2["round"] != float64(2) || round2["previous_acceptance_id"] != secondID {
		t.Fatalf("round2 = %#v", round2)
	}
	rejected := h.decideAcc(t, h.leadA, round2ID, map[string]any{"result": AcceptanceResultRejected, "reason": "rejected reason"}, "1")
	if rejected["status"] != AcceptanceResultRejected || rejected["returned_to"] != "S1" {
		t.Fatalf("rejected = %#v", rejected)
	}
	round3 := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	round3ID := round3["id"].(string)
	if round3["round"] != float64(3) || round3["previous_acceptance_id"] != round2ID {
		t.Fatalf("round3 = %#v", round3)
	}
	final := h.decideAcc(t, h.leadA, round3ID, map[string]any{"result": AcceptanceResultPassed, "opinion": "ok-opinion"}, "1")
	if final["status"] != AcceptanceResultPassed || final["reason"] != "ok-opinion" {
		t.Fatalf("round3 pass = %#v", final)
	}
	assertError(t, h.createAccRaw(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	}), HTTPStatusUnprocessable, CodeInvalidEdge)
	if n := pgAcceptanceCountForKey(t, pool, ctx, h.tenantA, reqID, "second_review"); n != 3 {
		t.Errorf("second_review rows after resubmit denial = %d, want 3", n)
	}
	var round3Prev, round3Reason, round3Status string
	var round3Rev int64
	if err := pool.QueryRow(ctx, `SELECT status, reason, COALESCE(previous_acceptance_id::text, ''), rev FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, round3ID).Scan(&round3Status, &round3Reason, &round3Prev, &round3Rev); err != nil {
		t.Fatalf("query round3 row: %v", err)
	}
	if round3Status != AcceptanceResultPassed || round3Reason != "ok-opinion" || round3Prev != round2ID || round3Rev != 2 {
		t.Errorf("round3 persisted = status:%s reason:%q prev:%s rev:%d", round3Status, round3Reason, round3Prev, round3Rev)
	}

	history := listItems(t, h.listAcc(t, h.leadA, "key=second_review"))
	if len(history) != 3 || history[0]["round"] != float64(3) || history[1]["round"] != float64(2) || history[2]["round"] != float64(1) {
		t.Errorf("persisted history = %#v", history)
	}

	if status, rev := pgGateSnapshot(t, pool, ctx, h.tenantA, gateID); status != GateStatusPassed || rev != 2 {
		t.Errorf("gate row changed by acceptance writes = %s rev %d, want passed rev 2", status, rev)
	}
	var gateRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.gate WHERE tenant_id = $1::uuid AND subject_id = $2::uuid`, h.tenantA, reqID).Scan(&gateRows); err != nil || gateRows != 1 {
		t.Errorf("gate rows = %d err=%v, want 1", gateRows, err)
	}
}

func TestAcceptancePostgresHTTPIntegrationFinalFallbackUserFinalAgent(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria"},
		AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"},
	)
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG final fallback requirement", nil)

	final := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "final_check",
	})
	finalID := final["id"].(string)
	if final["source"] != AcceptanceSourceRequirementOwner || final["assignee"] != h.leadA || final["decision_source"] != AcceptanceDecisionSourceFinal {
		t.Fatalf("final fallback = %#v", final)
	}
	finalDecision := h.decideAcc(t, h.leadA, finalID, map[string]any{"result": AcceptanceResultPassed, "reason": "final ok"}, "1")
	if finalDecision["status"] != AcceptanceResultPassed || finalDecision["actual_acceptor"] != h.leadA {
		t.Fatalf("final decision = %#v", finalDecision)
	}
	if n := pgAcceptanceCountForKey(t, pool, ctx, h.tenantA, reqID, "user_final"); n != 0 {
		t.Fatalf("user final rows after final pass = %d, want 0", n)
	}
	var finalStatus, finalSource, finalDecidedBy string
	if err := pool.QueryRow(ctx, `SELECT status, source, COALESCE(decided_by::text, '') FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, finalID).Scan(&finalStatus, &finalSource, &finalDecidedBy); err != nil {
		t.Fatalf("query final row: %v", err)
	}
	if finalStatus != AcceptanceResultPassed || finalSource != AcceptanceSourceRequirementOwner || finalDecidedBy != h.leadA {
		t.Errorf("persisted final row = %s/%s/%s", finalStatus, finalSource, finalDecidedBy)
	}

	userFinal := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm",
	})
	userFinalID := userFinal["id"].(string)
	if userFinal["kind"] != AcceptanceKindUserFinal || userFinal["source"] != AcceptanceSourceRequirementCreator || userFinal["assignee"] != h.memberA || userFinal["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Fatalf("user final created = %#v", userFinal)
	}
	if userFinalID == finalID {
		t.Fatalf("user final reused final acceptance id")
	}

	agentID := testUUID(t, 911)
	taskID := testUUID(t, 912)
	agentP := h.addAgent(t, agentID, taskID, h.memberA)
	rec := h.doAsPrincipal(http.MethodPost, APIPrefix+"/acceptances/"+userFinalID+"/decide", `{"result":"passed","reason":"agent confirm"}`, writeHeaders(h.nextKey("pg-acc-agent"), "1"), agentP)
	assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	var pendingStatus string
	var pendingRev int64
	var pendingDecided string
	if err := pool.QueryRow(ctx, `SELECT status, rev, COALESCE(decided_by::text, '') FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, userFinalID).Scan(&pendingStatus, &pendingRev, &pendingDecided); err != nil {
		t.Fatalf("query pending user final: %v", err)
	}
	if pendingStatus != AcceptanceResultPending || pendingRev != 1 || pendingDecided != "" {
		t.Errorf("agent attempt mutated user final = status:%s rev:%d decided:%q", pendingStatus, pendingRev, pendingDecided)
	}

	userDecision := h.decideAcc(t, h.memberA, userFinalID, map[string]any{"result": AcceptanceResultPassed, "reason": "user confirmed"}, "1")
	if userDecision["status"] != AcceptanceResultPassed || userDecision["actual_acceptor"] != h.memberA || userDecision["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Fatalf("user final decision = %#v", userDecision)
	}
	var rowCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.acceptance WHERE tenant_id = $1::uuid AND subject_id = $2::uuid AND status = 'passed'`, h.tenantA, reqID).Scan(&rowCount); err != nil || rowCount != 2 {
		t.Errorf("passed acceptance rows = %d err=%v, want 2 independent rows", rowCount, err)
	}
	var finalStatusAfter, userStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, finalID).Scan(&finalStatusAfter); err != nil {
		t.Fatalf("query final after user final: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT status FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, userFinalID).Scan(&userStatus); err != nil {
		t.Fatalf("query user final: %v", err)
	}
	if finalStatusAfter != AcceptanceResultPassed || userStatus != AcceptanceResultPassed {
		t.Errorf("independent statuses = final:%s user:%s", finalStatusAfter, userStatus)
	}
	var gateRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.gate WHERE tenant_id = $1::uuid AND subject_id = $2::uuid`, h.tenantA, reqID).Scan(&gateRows); err != nil || gateRows != 0 {
		t.Errorf("gate rows for acceptance-only requirement = %d err=%v, want 0", gateRows, err)
	}

	badReqID := h.newReq(t, h.memberA, h.guestA, "PG unauthorized fallback requirement", nil)
	assertError(t, h.createAccRaw(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": badReqID},
		"key":     "final_check",
	}), HTTPStatusUnprocessable, CodeRoleForbidden)
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, badReqID); n != 0 {
		t.Errorf("unauthorized fallback persisted rows = %d, want 0", n)
	}
}

func TestAcceptancePostgresRollbackOnEventFailure(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage, Assignees: []string{testUUID(t, 32)}, Criteria: "stage criteria"},
	)
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG acceptance rollback", nil)

	installFailure := func() {
		t.Helper()
		fn := fmt.Sprintf(`CREATE OR REPLACE FUNCTION collab.test_fail_acceptance_notice() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.tenant_id = '%s'::uuid AND NEW.user_id = '%s'::uuid THEN
    RAISE EXCEPTION 'forced acceptance notice failure';
  END IF;
  RETURN NEW;
END $$`, h.tenantA, h.memberA)
		if _, err := pool.Exec(ctx, fn); err != nil {
			t.Fatalf("create failure function: %v", err)
		}
		if _, err := pool.Exec(ctx, `CREATE TRIGGER test_fail_acceptance_notice BEFORE INSERT ON collab.notice FOR EACH ROW EXECUTE FUNCTION collab.test_fail_acceptance_notice()`); err != nil {
			t.Fatalf("create failure trigger: %v", err)
		}
	}
	removeFailure := func() {
		t.Helper()
		if _, err := pool.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail_acceptance_notice ON collab.notice`); err != nil {
			t.Fatalf("drop failure trigger: %v", err)
		}
		if _, err := pool.Exec(ctx, `DROP FUNCTION IF EXISTS collab.test_fail_acceptance_notice()`); err != nil {
			t.Fatalf("drop failure function: %v", err)
		}
	}

	eventsBefore := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	outboxBefore := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	noticesBefore := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	createPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
	}
	installFailure()
	assertError(t, h.createAccRaw(t, h.memberA, createPayload), http.StatusInternalServerError, CodeInternal)
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("acceptance rows after failed create = %d, want 0", n)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsBefore {
		t.Errorf("events after failed create = %d, want %d", n, eventsBefore)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxBefore {
		t.Errorf("outbox after failed create = %d, want %d", n, outboxBefore)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesBefore {
		t.Errorf("notices after failed create = %d, want %d", n, noticesBefore)
	}
	removeFailure()

	created := h.createAcc(t, h.memberA, createPayload)
	accID := created["id"].(string)
	if created["round"] != float64(1) || created["status"] != AcceptanceResultPending {
		t.Fatalf("retry create = %#v", created)
	}
	eventsAfterCreate := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	outboxAfterCreate := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	noticesAfterCreate := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID)
	if eventsAfterCreate != eventsBefore+1 || outboxAfterCreate != outboxBefore+1 || noticesAfterCreate != noticesBefore+1 {
		t.Errorf("retry create side effects = events:%d outbox:%d notices:%d", eventsAfterCreate-eventsBefore, outboxAfterCreate-outboxBefore, noticesAfterCreate-noticesBefore)
	}

	installFailure()
	decidePayload := map[string]any{"result": AcceptanceResultPassed, "reason": "rollback decision"}
	assertError(t, h.decideAccRaw(t, h.memberA, accID, decidePayload, "1"), http.StatusInternalServerError, CodeInternal)
	var status string
	var rev int64
	var decidedBy string
	if err := pool.QueryRow(ctx, `SELECT status, rev, COALESCE(decided_by::text, '') FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, accID).Scan(&status, &rev, &decidedBy); err != nil {
		t.Fatalf("query acceptance after failed decide: %v", err)
	}
	if status != AcceptanceResultPending || rev != 1 || decidedBy != "" {
		t.Errorf("failed decide mutated acceptance = status:%s rev:%d decided:%q", status, rev, decidedBy)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsAfterCreate {
		t.Errorf("events after failed decide = %d, want %d", n, eventsAfterCreate)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxAfterCreate {
		t.Errorf("outbox after failed decide = %d, want %d", n, outboxAfterCreate)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesAfterCreate {
		t.Errorf("notices after failed decide = %d, want %d", n, noticesAfterCreate)
	}
	removeFailure()

	passed := h.decideAcc(t, h.memberA, accID, decidePayload, "1")
	if passed["status"] != AcceptanceResultPassed || passed["actual_acceptor"] != h.memberA || passed["rev"] != float64(2) {
		t.Fatalf("retry decide = %#v", passed)
	}
	if err := pool.QueryRow(ctx, `SELECT status, rev, COALESCE(decided_by::text, '') FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, accID).Scan(&status, &rev, &decidedBy); err != nil {
		t.Fatalf("query acceptance after retry decide: %v", err)
	}
	if status != AcceptanceResultPassed || rev != 2 || decidedBy != h.memberA {
		t.Errorf("retry decide persisted = status:%s rev:%d decided:%q", status, rev, decidedBy)
	}
	if n := pgEventCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != eventsAfterCreate+1 {
		t.Errorf("events after retry decide = %d, want %d", n, eventsAfterCreate+1)
	}
	if n := pgOutboxCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != outboxAfterCreate+1 {
		t.Errorf("outbox after retry decide = %d, want %d", n, outboxAfterCreate+1)
	}
	if n := pgNoticeCountForRequirement(t, pool, ctx, h.tenantA, reqID); n != noticesAfterCreate+1 {
		t.Errorf("notices after retry decide = %d, want %d", n, noticesAfterCreate+1)
	}
}
