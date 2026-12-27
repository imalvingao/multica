package collabv1

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// gateHarness extends the requirement HTTP harness with the stage gate routes
// over the in-memory gate store and the shared T-04a people resolver.
type gateHarness struct {
	*reqHarness
	gates   *MemoryGateStore
	gateSvc *GateService
}

func newGateHarness(t *testing.T) *gateHarness {
	t.Helper()
	h := &gateHarness{reqHarness: newReqHarness(t), gates: NewMemoryGateStore()}
	h.gateSvc = RegisterGateRoutes(h.rt, GateDeps{
		Gates:        h.gates,
		Requirements: h.reqStore,
		Templates:    h.store,
		People:       h.rt.people,
	})
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	tick := 0
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	h.gateSvc.Now = clock
	h.reqSvc.Gates = h.gateSvc
	h.handoverSvc.Gates = h.gateSvc
	return h
}

func boolRef(v bool) *bool { return &v }

func gateWorkflowConfig(gates ...GateDef) TemplateConfig {
	cfg := requirementWorkflowConfig()
	cfg.Gates = gates
	return cfg
}

func (h *gateHarness) createGateTemplate(t *testing.T, gates ...GateDef) map[string]any {
	t.Helper()
	return h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow", gateWorkflowConfig(gates...))
}

func (h *gateHarness) createRequirementWithRoles(t *testing.T, creator, title string, roles []any) string {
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

func (h *gateHarness) submitGate(t *testing.T, user, requirementID, stage string, proof map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": requirementID},
		"stage":   stage,
	}
	if proof != nil {
		payload["proof"] = proof
	}
	return h.do(http.MethodPost, APIPrefix+"/gates", user, jsonBody(payload), writeHeaders(h.nextKey("gate-submit"), ""))
}

func (h *gateHarness) submitGateAsPrincipal(t *testing.T, p *middleware.Principal, requirementID, stage string, proof map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": requirementID},
		"stage":   stage,
	}
	if proof != nil {
		payload["proof"] = proof
	}
	return h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("gate-submit-agent"), ""), p)
}

func (h *gateHarness) submitGateOK(t *testing.T, user, requirementID, stage string, proof map[string]any) map[string]any {
	t.Helper()
	rec := h.submitGate(t, user, requirementID, stage, proof)
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *gateHarness) voteGate(t *testing.T, user, gateID string, payload map[string]any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/gates/"+gateID+"/vote", user, jsonBody(payload), writeHeaders(h.nextKey("gate-vote"), ifMatch))
}

func (h *gateHarness) getGate(t *testing.T, user, gateID string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodGet, APIPrefix+"/gates/"+gateID, user, "", nil)
}

func (h *gateHarness) listGates(t *testing.T, user string, extra string) map[string]any {
	t.Helper()
	path := APIPrefix + "/gates?" + h.scopeQuery(h.proj1Scope())
	if extra != "" {
		path += "&" + extra
	}
	return decodeSuccess(t, h.do(http.MethodGet, path, user, "", nil), http.StatusOK)
}

func (h *gateHarness) addAgent(t *testing.T, agentID, taskID, effectiveUser string) *middleware.Principal {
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

func gateViewFromDecision(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	gate, ok := body["gate"].(map[string]any)
	if !ok {
		t.Fatalf("decision gate is not an object: %#v", body)
	}
	return gate
}

func gateActionsFromBody(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["allowed_actions"].([]any)
	if !ok {
		t.Fatalf("allowed_actions is not an array: %#v", body["allowed_actions"])
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		out = append(out, v.(string))
	}
	return out
}

func auditActionsContaining(h *gateHarness, needle string) []AuditRecord {
	records := h.audit.Records()
	out := make([]AuditRecord, 0)
	for _, rec := range records {
		if strings.Contains(rec.Action, needle) {
			out = append(out, rec)
		}
	}
	return out
}

func TestGateSnapshotEvidenceAndAllCountersignMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Product confirmation", Roles: []string{"product_manager"}, CountersignMode: GateModeAll, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Stage gate all countersign", []any{
		map[string]any{"role": "product_manager", "users": []string{h.memberA, h.leadA}},
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
	})

	// Evidence is required before the gate can enter the pending state.
	rec := h.submitGate(t, h.memberA, reqID, "S1", nil)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
	if events := h.gates.AllEvents(); len(events) != 0 {
		t.Fatalf("evidence rejection emitted events: %+v", events)
	}

	createEnv := decodeSuccess(t, h.submitGate(t, h.adminA, reqID, "S1", map[string]any{
		"type": "file", "ref": "doc://stage1/spec", "note": "completed product evidence",
	}), http.StatusCreated)
	created := requirementData(t, createEnv)
	gateID := created["id"].(string)
	if created["status"] != GateStatusPending || created["source"] != GateSourceVotes || created["round"] != float64(1) {
		t.Fatalf("created gate = %#v", created)
	}
	subject, _ := created["subject"].(map[string]any)
	if subject["kind"] != "requirement" || subject["id"] != reqID {
		t.Errorf("subject = %#v", subject)
	}
	if created["template_id"] == "" || created["template_version"] != float64(1) || created["template_rev"] == nil {
		t.Errorf("template binding = %#v", created)
	}
	cfg, _ := created["config"].(map[string]any)
	if cfg["stage"] != "S1" || cfg["enabled"] != true || cfg["evidence_required"] != true || cfg["countersign_mode"] != GateModeAll || cfg["return_to"] != GateReturnCurrent || cfg["allow_exempt"] != false || cfg["separation_of_duties"] != true {
		t.Errorf("frozen config = %#v", cfg)
	}
	roles, _ := cfg["roles"].([]any)
	if len(roles) != 1 || roles[0] != "product_manager" {
		t.Errorf("config roles = %#v", roles)
	}
	order, _ := cfg["stage_order"].([]any)
	if fmt.Sprint(order) != "[S1 S2]" {
		t.Errorf("stage order = %#v", order)
	}
	roster, _ := created["roster"].([]any)
	if len(roster) != 1 {
		t.Fatalf("roster = %#v", roster)
	}
	rosterRole, _ := roster[0].(map[string]any)
	if rosterRole["role"] != "product_manager" || rosterRole["source"] != "requirement" || rosterRole["mode"] != GateModeAll {
		t.Errorf("roster role = %#v", rosterRole)
	}
	checkers, _ := created["checkers"].([]any)
	if len(checkers) != 2 {
		t.Fatalf("checkers = %#v", checkers)
	}
	proof, _ := created["proof"].(map[string]any)
	if proof["type"] != "file" || proof["ref"] != "doc://stage1/spec" {
		t.Errorf("proof = %#v", proof)
	}
	if created["submitted_by"] != h.adminA || created["submitted_by_kind"] != "user" || created["submitted_by_user"] != h.adminA {
		t.Errorf("submitter fields = %#v", created)
	}
	if created["next_executable_stage"] != "S1" || created["exempt"] != false || created["rev"] != float64(1) {
		t.Errorf("status fields = %#v", created)
	}
	actions := gateActionsFromBody(t, createEnv)
	if len(actions) != 0 {
		t.Errorf("submitter allowed_actions = %v, want none (not a roster checker)", actions)
	}

	events := h.gates.AllEvents()
	if len(events) != 1 || events[0].Type != "gate.submitted" || events[0].Stream != "requirement:"+reqID {
		t.Fatalf("events after submit = %+v", events)
	}
	if events[0].Actor["type"] != "user" || events[0].Actor["id"] != h.adminA {
		t.Errorf("event actor = %#v", events[0].Actor)
	}
	if len(events[0].Payload["checkers"].([]string)) == 0 || events[0].Payload["proof_present"] != true || events[0].Payload["stage"] != "S1" {
		t.Errorf("event payload = %#v", events[0].Payload)
	}
	notices := h.gates.AllNotices()
	if len(notices) != 2 || notices[0].EventID != events[0].ID || notices[1].EventID != events[0].ID {
		t.Errorf("notices = %+v", notices)
	}
	noticeUsers := map[string]bool{}
	for _, n := range notices {
		noticeUsers[n.UserID] = true
	}
	if !noticeUsers[h.memberA] || !noticeUsers[h.leadA] {
		t.Errorf("notice users = %v", noticeUsers)
	}
	createAudits := auditActionsContaining(h, "gate.create")
	if len(createAudits) != 1 || createAudits[0].Result != "success" {
		t.Fatalf("gate create audit = %+v", h.audit.Records())
	}

	// To-me view uses the frozen roster and honours separation of duties.
	toMeLead := listItems(t, h.listGates(t, h.leadA, "view=to_me"))
	if len(toMeLead) != 1 || toMeLead[0]["id"] != gateID {
		t.Fatalf("lead to_me = %#v", toMeLead)
	}
	toMeMember := listItems(t, h.listGates(t, h.memberA, "view=to_me"))
	if len(toMeMember) != 1 || toMeMember[0]["id"] != gateID {
		t.Fatalf("member to_me = %#v", toMeMember)
	}
	toMeAdmin := listItems(t, h.listGates(t, h.adminA, "view=to_me"))
	if len(toMeAdmin) != 0 {
		t.Fatalf("admin to_me = %#v, want empty", toMeAdmin)
	}
	leadDetail := decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK)
	if !hasString(gateActionsFromBody(t, leadDetail), "vote") {
		t.Errorf("lead detail allowed_actions = %#v", leadDetail["allowed_actions"])
	}

	// First pass leaves the gate partially passed; it cannot release the stage.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "looks good", "proof": map[string]any{"type": "text", "ref": "reviewed"}}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["result"] != "pass" || partial["actual_checker"] != h.leadA || partial["round"] != float64(1) || partial["next_executable_stage"] != "S1" {
		t.Fatalf("partial decision = %#v", partial)
	}
	if partial["rev"] != float64(2) || partial["separation_of_duties_override"] != false {
		t.Errorf("partial rev/sod = %#v", partial)
	}
	partialGate := gateViewFromDecision(t, partial)
	partialVotes, _ := partialGate["votes"].([]any)
	if len(partialVotes) != 1 {
		t.Fatalf("partial votes = %#v", partialVotes)
	}
	v0, _ := partialVotes[0].(map[string]any)
	if v0["actual_checker"] != h.leadA || v0["user_id"] != h.leadA || v0["role"] != "product_manager" || v0["result"] != "pass" || v0["round"] != float64(1) {
		t.Errorf("partial vote view = %#v", v0)
	}
	pendingList := listItems(t, h.listGates(t, h.leadA, "view=pending"))
	if len(pendingList) != 1 || pendingList[0]["id"] != gateID {
		t.Errorf("pending list = %#v", pendingList)
	}
	// Partial pass is still an in-flight check for EX-16.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("req-archive"), fmt.Sprintf("%d", int64(requirementData(t, h.getRequirement(t, h.adminA, reqID))["rev"].(float64)))))
	assertError(t, rec, http.StatusConflict, CodeGatePending)

	// Stale revision is rejected.
	rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	// Same voter cannot vote twice.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Second pass completes all-countersign and moves to the next executable stage.
	rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass", "reason": "confirm product stage"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["next_executable_stage"] != "S2" || passed["actual_checker"] != h.memberA || passed["rev"] != float64(3) {
		t.Fatalf("passed decision = %#v", passed)
	}
	passedGate := gateViewFromDecision(t, passed)
	passedVotes, _ := passedGate["votes"].([]any)
	if len(passedVotes) != 2 {
		t.Errorf("passed votes = %#v", passedVotes)
	}
	events = h.gates.AllEvents()
	if len(events) != 3 || events[1].Type != "gate.partially_passed" || events[2].Type != "gate.passed" {
		t.Fatalf("vote events = %+v", events)
	}
	if events[2].Payload["next_executable_stage"] != "S2" || events[2].Payload["actual_checker"] != h.memberA || events[2].Payload["status"] != GateStatusPassed {
		t.Errorf("passed event payload = %#v", events[2].Payload)
	}
	// The submitter receives a completion notice.
	if n := len(h.gates.AllNotices()); n != 3 {
		t.Errorf("notices count = %d, want 3 (two roster + one submitter completion)", n)
	}
	// After pass, the gate is closed for votes and to_me disappears.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if items := listItems(t, h.listGates(t, h.memberA, "view=to_me")); len(items) != 0 {
		t.Errorf("to_me after pass = %#v", items)
	}
	detailEnv := decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK)
	detail := requirementData(t, detailEnv)
	if detail["status"] != GateStatusPassed || detail["next_executable_stage"] != "S2" {
		t.Errorf("final gate detail = %#v", detail)
	}

	// Submitting the same stage after a pass is rejected. S2 is a required
	// enabled stage that has not passed yet, so archive remains blocked.
	rec = h.submitGate(t, h.adminA, reqID, "S1", map[string]any{"type": "file", "ref": "doc://stage1/spec"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	reqDetail := h.getRequirement(t, h.adminA, reqID)
	reqRev := fmt.Sprintf("%d", int64(requirementData(t, reqDetail)["rev"].(float64)))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("req-archive-missing"), reqRev))
	e := assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "S2") {
		t.Errorf("missing required stage message = %q", e.Message)
	}
	// Passing S2 satisfies every required stage, after which archive is allowed.
	s2 := h.submitGateOK(t, h.adminA, reqID, "S2", nil)
	s2ID := s2["id"].(string)
	if s2["status"] != GateStatusPending || s2["next_executable_stage"] != "S2" {
		t.Fatalf("S2 gate = %#v", s2)
	}
	rec = h.voteGate(t, h.leadA, s2ID, map[string]any{"result": "pass", "reason": "architecture ok"}, "1")
	s2Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s2Passed["status"] != GateStatusPassed || s2Passed["next_executable_stage"] != "" {
		t.Fatalf("S2 passed = %#v", s2Passed)
	}
	reqDetail = h.getRequirement(t, h.adminA, reqID)
	reqRev = fmt.Sprintf("%d", int64(requirementData(t, reqDetail)["rev"].(float64)))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("req-archive-ok"), reqRev))
	decodeSuccess(t, rec, http.StatusOK)
}

func TestGateAnySequentialReturnResubmitAndRejectMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Any confirmation", Roles: []string{"reviewer"}, CountersignMode: GateModeAny, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Sequential confirmation", Roles: []string{"reviewer"}, CountersignMode: GateModeSequential, ReturnTo: GateReturnPrevious},
		GateDef{Stage: "S3", Name: "All confirmation", Roles: []string{"reviewer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	roles := []any{map[string]any{"role": "reviewer", "users": []string{h.leadA, h.memberA}}}
	reqID := h.createRequirementWithRoles(t, h.memberA, "Sequential and return workflow", roles)

	// Stage order: S2 cannot be submitted before S1 passes.
	rec := h.submitGate(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "stage2-too-early"})
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "S1") {
		t.Errorf("out-of-order submission message = %q", e.Message)
	}
	if len(h.gates.AllEvents()) != 0 {
		t.Fatalf("out-of-order submission emitted events: %+v", h.gates.AllEvents())
	}

	// ---- S1 any: one checker passes the single role group ----
	s1 := h.submitGateOK(t, h.adminA, reqID, "S1", map[string]any{"type": "text", "ref": "stage1-delivery"})
	s1ID := s1["id"].(string)
	if s1["status"] != GateStatusPending || s1["round"] != float64(1) || s1["config"].(map[string]any)["countersign_mode"] != GateModeAny {
		t.Fatalf("S1 = %#v", s1)
	}
	rec = h.submitGate(t, h.adminA, reqID, "S1", map[string]any{"type": "text", "ref": "duplicate"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.voteGate(t, h.leadA, s1ID, map[string]any{"result": "pass"}, "1")
	s1Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s1Passed["status"] != GateStatusPassed || s1Passed["next_executable_stage"] != "S2" || s1Passed["rev"] != float64(2) {
		t.Fatalf("S1 passed = %#v", s1Passed)
	}
	rec = h.voteGate(t, h.memberA, s1ID, map[string]any{"result": "pass"}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// ---- S2 sequential: only the first unvoted checker may vote ----
	round1 := h.submitGateOK(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "stage2-delivery"})
	g1 := round1["id"].(string)
	if round1["stage"] != "S2" || round1["status"] != GateStatusPending || round1["round"] != float64(1) || round1["config"].(map[string]any)["countersign_mode"] != GateModeSequential || round1["config"].(map[string]any)["return_to"] != GateReturnPrevious {
		t.Fatalf("round1 = %#v", round1)
	}
	rec = h.submitGate(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "duplicate"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	// Out-of-order checker is denied (memberA precedes leadA in the roster).
	rec = h.voteGate(t, h.memberA, g1, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.voteGate(t, h.leadA, g1, map[string]any{"result": "pass", "reason": "stage delivered"}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["next_executable_stage"] != "S2" {
		t.Fatalf("sequential partial = %#v", partial)
	}
	// Duplicate vote and malformed return requests are rejected.
	rec = h.voteGate(t, h.leadA, g1, map[string]any{"result": "pass"}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.voteGate(t, h.memberA, g1, map[string]any{"result": "return", "return_to": "previous"}, "2")
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if !strings.Contains(e.Message, "reason") {
		t.Errorf("return missing reason error = %q", e.Message)
	}
	rec = h.voteGate(t, h.memberA, g1, map[string]any{"result": "return", "reason": "rework", "return_to": "first"}, "2")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Previous-stage return marks S1 superseded and returns to S1.
	rec = h.voteGate(t, h.memberA, g1, map[string]any{"result": "return", "reason": "needs architecture rework", "return_to": "previous"}, "2")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned || returned["returned_stage"] != "S1" || returned["next_executable_stage"] != "S1" || returned["return_to"] != GateReturnPrevious || returned["reason"] != "needs architecture rework" || returned["round"] != float64(1) || returned["rev"] != float64(3) {
		t.Fatalf("returned decision = %#v", returned)
	}
	supersededRaw, _ := returned["superseded_gate_ids"].([]any)
	if len(supersededRaw) != 1 || supersededRaw[0] != s1ID {
		t.Errorf("superseded_gate_ids = %#v, want [%s]", returned["superseded_gate_ids"], s1ID)
	}
	returnedGate := gateViewFromDecision(t, returned)
	if returnedGate["status"] != GateStatusReturned || returnedGate["outcome_reason"] != "needs architecture rework" || returnedGate["decided_by"] != h.memberA {
		t.Errorf("returned gate view = %#v", returnedGate)
	}
	if votes, _ := returnedGate["votes"].([]any); len(votes) != 2 {
		t.Errorf("returned round votes = %#v, want both retained", votes)
	}
	// The superseded S1 round and its vote remain immutable history.
	s1Old := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s1ID), http.StatusOK))
	if s1Old["status"] != GateStatusSuperseded || len(s1Old["votes"].([]any)) != 1 || s1Old["round"] != float64(1) {
		t.Errorf("superseded S1 round = %#v", s1Old)
	}
	// A returned round cannot accept further votes; successors and S2 itself
	// are blocked until S1 is re-passed.
	rec = h.voteGate(t, h.leadA, g1, map[string]any{"result": "pass"}, "3")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.submitGate(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "too-early-after-return"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "S1") {
		t.Errorf("S2 after previous return message = %q", e.Message)
	}
	rec = h.submitGate(t, h.adminA, reqID, "S3", map[string]any{"type": "text", "ref": "successor-too-early"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// S1 rework creates round 2 and passes; old round 1 stays superseded.
	s1r2 := h.submitGateOK(t, h.adminA, reqID, "S1", map[string]any{"type": "text", "ref": "stage1-rework"})
	s1r2ID := s1r2["id"].(string)
	if s1r2["round"] != float64(2) || s1r2["previous_gate_id"] != s1ID || s1r2["status"] != GateStatusPending {
		t.Fatalf("S1 round2 = %#v", s1r2)
	}
	rec = h.voteGate(t, h.leadA, s1r2ID, map[string]any{"result": "pass"}, "1")
	s1R2Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s1R2Passed["status"] != GateStatusPassed || s1R2Passed["round"] != float64(2) || s1R2Passed["next_executable_stage"] != "S2" {
		t.Fatalf("S1 round2 passed = %#v", s1R2Passed)
	}

	// Resubmission of S2 creates round 2 linked to round 1 and freezes a fresh roster.
	round2 := h.submitGateOK(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "stage2-delivery-r2"})
	g2 := round2["id"].(string)
	if g2 == g1 || round2["round"] != float64(2) || round2["status"] != GateStatusPending || round2["previous_gate_id"] != g1 || round2["rev"] != float64(1) {
		t.Fatalf("round2 = %#v", round2)
	}
	if votes, _ := round2["votes"].([]any); len(votes) != 0 {
		t.Errorf("round2 inherited votes: %#v", votes)
	}
	if checkers, _ := round2["checkers"].([]any); len(checkers) != 2 {
		t.Errorf("round2 checkers = %#v", checkers)
	}
	// Round 1 history remains intact and its votes stay immutable.
	oldEnv := decodeSuccess(t, h.getGate(t, h.leadA, g1), http.StatusOK)
	old := requirementData(t, oldEnv)
	if old["status"] != GateStatusReturned || old["round"] != float64(1) {
		t.Errorf("round1 detail changed = %#v", old)
	}
	if votes, _ := old["votes"].([]any); len(votes) != 2 {
		t.Errorf("round1 detail votes = %#v", votes)
	}

	// Round 2 completes sequential countersign and advances to S3.
	rec = h.voteGate(t, h.leadA, g2, map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.voteGate(t, h.memberA, g2, map[string]any{"result": "pass", "reason": "rework verified"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["next_executable_stage"] != "S3" || passed["round"] != float64(2) || passed["rev"] != float64(3) {
		t.Fatalf("round2 passed = %#v", passed)
	}

	// ---- S3 all mode requires both checkers ----
	s3 := h.submitGateOK(t, h.adminA, reqID, "S3", map[string]any{"type": "text", "ref": "stage3-delivery"})
	s3ID := s3["id"].(string)
	rec = h.voteGate(t, h.leadA, s3ID, map[string]any{"result": "pass"}, "1")
	s3Partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s3Partial["status"] != GateStatusPartiallyPassed || s3Partial["next_executable_stage"] != "S3" {
		t.Fatalf("S3 partial = %#v", s3Partial)
	}
	rec = h.voteGate(t, h.memberA, s3ID, map[string]any{"result": "pass"}, "2")
	s3Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s3Passed["status"] != GateStatusPassed || s3Passed["next_executable_stage"] != "" {
		t.Fatalf("S3 passed = %#v", s3Passed)
	}

	// ---- any mode passes on the first checker decision for the single group ----
	anyReq := h.createRequirementWithRoles(t, h.memberA, "Any confirmation workflow", roles)
	anyGate := h.submitGateOK(t, h.adminA, anyReq, "S1", map[string]any{"type": "text", "ref": "stage1-delivery"})
	anyID := anyGate["id"].(string)
	rec = h.voteGate(t, h.leadA, anyID, map[string]any{"result": "pass"}, "1")
	anyPassed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if anyPassed["status"] != GateStatusPassed || anyPassed["next_executable_stage"] != "S2" || anyPassed["rev"] != float64(2) {
		t.Fatalf("any passed = %#v", anyPassed)
	}
	anyGateView := gateViewFromDecision(t, anyPassed)
	if votes, _ := anyGateView["votes"].([]any); len(votes) != 1 {
		t.Errorf("any votes = %#v", votes)
	}

	// ---- previous-stage return is rejected when the template only allows current ----
	prevReq := h.createRequirementWithRoles(t, h.memberA, "Current-only return workflow", roles)
	prevGate := h.submitGateOK(t, h.adminA, prevReq, "S1", map[string]any{"type": "text", "ref": "stage1"})
	prevID := prevGate["id"].(string)
	rec = h.voteGate(t, h.memberA, prevID, map[string]any{"result": "return", "reason": "redo", "return_to": "previous"}, "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.voteGate(t, h.memberA, prevID, map[string]any{"result": "return", "reason": "redo current stage"}, "1")
	currentReturned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if currentReturned["status"] != GateStatusReturned || currentReturned["returned_stage"] != "S1" || currentReturned["next_executable_stage"] != "S1" || currentReturned["return_to"] != GateReturnCurrent {
		t.Fatalf("current return = %#v", currentReturned)
	}

	// ---- reject requires reason, terminates round, and allows resubmission ----
	rejectReq := h.createRequirementWithRoles(t, h.memberA, "Reject workflow", roles)
	rejectGate := h.submitGateOK(t, h.adminA, rejectReq, "S1", map[string]any{"type": "text", "ref": "stage1"})
	rejectID := rejectGate["id"].(string)
	rec = h.voteGate(t, h.leadA, rejectID, map[string]any{"result": "reject"}, "1")
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.voteGate(t, h.leadA, rejectID, map[string]any{"result": "reject", "reason": "does not meet gate"}, "1")
	rejected := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rejected["status"] != GateStatusRejected || rejected["next_executable_stage"] != "S1" || rejected["reason"] != "does not meet gate" {
		t.Fatalf("rejected = %#v", rejected)
	}
	rejected2 := h.submitGateOK(t, h.adminA, rejectReq, "S1", map[string]any{"type": "text", "ref": "stage1-r2"})
	if rejected2["round"] != float64(2) || rejected2["previous_gate_id"] != rejectID || rejected2["status"] != GateStatusPending {
		t.Fatalf("resubmit after reject = %#v", rejected2)
	}

	// Process event types and payloads cover every transition in order.
	types := make([]string, 0)
	for _, ev := range h.gates.AllEvents() {
		types = append(types, ev.Type)
	}
	wantPrefix := []string{
		"gate.submitted", "gate.passed",
		"gate.submitted", "gate.partially_passed", "gate.returned",
		"gate.resubmitted", "gate.passed",
		"gate.resubmitted", "gate.partially_passed", "gate.passed",
		"gate.submitted", "gate.partially_passed", "gate.passed",
		"gate.submitted", "gate.passed",
		"gate.submitted", "gate.returned",
		"gate.submitted", "gate.rejected", "gate.resubmitted",
	}
	if fmt.Sprint(types) != fmt.Sprint(wantPrefix) {
		t.Errorf("event types = %v, want %v", types, wantPrefix)
	}
	var returnedEvent GateEvent
	for _, ev := range h.gates.AllEvents() {
		if ev.Type == "gate.returned" {
			returnedEvent = ev
			break
		}
	}
	if returnedEvent.Payload["returned_stage"] != "S1" || returnedEvent.Payload["reason_present"] != true || returnedEvent.Payload["result"] != GateVoteReturn || returnedEvent.Payload["actual_checker"] != h.memberA || fmt.Sprint(returnedEvent.Payload["superseded_gate_ids"]) != fmt.Sprint([]string{s1ID}) {
		t.Errorf("returned event payload = %#v", returnedEvent.Payload)
	}

	// List filters: submitted and stage/status filters.
	submitted := listItems(t, h.listGates(t, h.adminA, "view=submitted"))
	if len(submitted) != 9 {
		t.Errorf("submitted list count = %d, want 9: %#v", len(submitted), submitted)
	}
	stage2Returned := listItems(t, h.listGates(t, h.leadA, "status=returned&stage=S2"))
	if len(stage2Returned) != 1 || stage2Returned[0]["id"] != g1 {
		t.Errorf("stage2 returned filter = %#v", stage2Returned)
	}
	byReq := listItems(t, h.listGates(t, h.leadA, "requirement_id="+reqID))
	if len(byReq) != 5 {
		t.Errorf("requirement filter = %#v", byReq)
	}
	seen := map[string]bool{}
	for _, item := range byReq {
		seen[item["id"].(string)] = true
	}
	for _, id := range []string{s1ID, g1, s1r2ID, g2, s3ID} {
		if !seen[id] {
			t.Errorf("requirement filter missing gate %s: %#v", id, byReq)
		}
	}
}

func TestGateSeparationOfDutiesAndExplicitOverrideMemory(t *testing.T) {
	const sodMessage = "检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任"
	roles := func(users ...string) []any {
		return []any{map[string]any{"role": "tech_manager", "users": users}}
	}

	t.Run("all group containing executor blocks before create", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Unsatisfiable all-countersign gate", roles(h.memberA, h.leadA))
		rec := h.submitGate(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "architecture-doc"})
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if e.Message != sodMessage {
			t.Errorf("satisfiability message = %q, want %q", e.Message, sodMessage)
		}
		if len(h.gates.AllEvents()) != 0 || len(h.gates.AllNotices()) != 0 {
			t.Errorf("blocked submission persisted events/notices: %+v / %+v", h.gates.AllEvents(), h.gates.AllNotices())
		}
		if items := listItems(t, h.listGates(t, h.adminA, "requirement_id="+reqID)); len(items) != 0 {
			t.Errorf("blocked submission created gates: %#v", items)
		}
	})

	t.Run("any group with only executor blocks before create", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Unsatisfiable any-countersign gate", roles(h.memberA))
		rec := h.submitGate(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "architecture-doc"})
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if e.Message != sodMessage {
			t.Errorf("satisfiability message = %q, want %q", e.Message, sodMessage)
		}
	})

	t.Run("human executor denied while independent any-checker passes", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Separated any-countersign gate", roles(h.memberA, h.leadA))
		gate := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "architecture-doc"})
		gateID := gate["id"].(string)
		if gate["config"].(map[string]any)["separation_of_duties"] != true || gate["actual_executor_user_id"] != h.memberA {
			t.Fatalf("gate = %#v", gate)
		}
		if actions := gateActionsFromBody(t, decodeSuccess(t, h.getGate(t, h.memberA, gateID), http.StatusOK)); len(actions) != 0 {
			t.Errorf("executor allowed_actions = %v, want none", actions)
		}
		if items := listItems(t, h.listGates(t, h.memberA, "view=to_me")); len(items) != 0 {
			t.Errorf("executor to_me = %#v, want none", items)
		}
		h.audit.Reset()
		rec := h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
		e := assertError(t, rec, http.StatusForbidden, CodeDenied)
		if !strings.Contains(e.Message, "separation of duties") {
			t.Errorf("SoD denial message = %q", e.Message)
		}
		if votes, _ := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK))["votes"].([]any); len(votes) != 0 {
			t.Errorf("votes after denial = %#v", votes)
		}
		if events := h.gates.AllEvents(); len(events) != 1 {
			t.Errorf("events after denial = %d, want 1", len(events))
		}
		deniedAudits := auditActionsContaining(h, "gate.vote")
		if len(deniedAudits) != 1 || deniedAudits[0].Result != "denied" || deniedAudits[0].ActorID != h.memberA || deniedAudits[0].Metadata["code"] != CodeDenied {
			t.Errorf("denied audit = %+v", deniedAudits)
		}
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "1")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.leadA || passed["separation_of_duties_override"] != false {
			t.Fatalf("independent checker vote = %#v", passed)
		}
	})

	t.Run("pure agent proxy attribution does not block human checker", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Pure agent gate", roles(h.memberA, h.leadA))
		agentID := testUUID(t, 901)
		taskID := testUUID(t, 902)
		agentP := h.addAgent(t, agentID, taskID, h.memberA)
		rec := h.submitGateAsPrincipal(t, agentP, reqID, "S2", map[string]any{"type": "text", "ref": "agent-delivery"})
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		gateID := created["id"].(string)
		if created["submitted_by_kind"] != "agent" || created["submitted_by"] != agentID || created["submitted_by_user"] != h.memberA {
			t.Fatalf("agent gate attribution = %#v", created)
		}
		if _, hasExecutor := created["actual_executor_user_id"]; hasExecutor {
			t.Errorf("pure agent gate should not invent an actual executor: %#v", created)
		}
		// memberA is the agent's effective user, but only proxy attribution:
		// the human checker is not blocked by separation of duties.
		detail := decodeSuccess(t, h.getGate(t, h.memberA, gateID), http.StatusOK)
		if !hasString(gateActionsFromBody(t, detail), "vote") {
			t.Errorf("effective user allowed_actions = %#v, want vote", detail["allowed_actions"])
		}
		rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
		partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial["status"] != GateStatusPartiallyPassed || partial["actual_checker"] != h.memberA {
			t.Fatalf("effective user vote = %#v", partial)
		}
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "2")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed {
			t.Fatalf("lead vote = %#v", passed)
		}
	})

	t.Run("agent human executor is subject to separation of duties", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Agent with recorded executor", roles(h.memberA, h.leadA))
		agentID := testUUID(t, 901)
		taskID := testUUID(t, 902)
		agentP := h.addAgent(t, agentID, taskID, h.leadA)
		payload := map[string]any{
			"scope":                   h.proj1Scope(),
			"subject":                 map[string]any{"kind": "requirement", "id": reqID},
			"stage":                   "S2",
			"proof":                   map[string]any{"type": "text", "ref": "agent-delivery"},
			"actual_executor_user_id": h.memberA,
		}
		rec := h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("gate-agent-exec"), ""), agentP)
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		gateID := created["id"].(string)
		if created["actual_executor_user_id"] != h.memberA || created["submitted_by_user"] != h.leadA {
			t.Fatalf("agent actual executor gate = %#v", created)
		}
		rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "1")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.leadA {
			t.Fatalf("independent checker vote = %#v", passed)
		}

		// The same agent submission is rejected at create time when all
		// countersign candidates include the recorded human executor.
		h2 := newGateHarness(t)
		h2.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		req2 := h2.createRequirementWithRoles(t, h2.memberA, "Agent all group with executor", roles(h2.memberA, h2.leadA))
		agentID2 := testUUID(t, 911)
		taskID2 := testUUID(t, 912)
		agentP2 := h2.addAgent(t, agentID2, taskID2, h2.leadA)
		payload2 := map[string]any{
			"scope":                   h2.proj1Scope(),
			"subject":                 map[string]any{"kind": "requirement", "id": req2},
			"stage":                   "S2",
			"proof":                   map[string]any{"type": "text", "ref": "agent-delivery"},
			"actual_executor_user_id": h2.memberA,
		}
		rec = h2.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload2), writeHeaders(h2.nextKey("gate-agent-exec-all"), ""), agentP2)
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if e.Message != sodMessage {
			t.Errorf("agent satisfiability message = %q, want %q", e.Message, sodMessage)
		}
	})

	t.Run("executor attribution validation", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Executor validation", roles(h.leadA))
		for _, tc := range []struct {
			name      string
			executor  string
			agent     bool
			wantField string
		}{
			{name: "human alias", executor: h.leadA, wantField: "actual_executor_user_id"},
			{name: "noncanonical", executor: "00000000-0000-4000-8000-0000000000AB", agent: true, wantField: "actual_executor_user_id"},
		} {
			payload := map[string]any{
				"scope":                   h.proj1Scope(),
				"subject":                 map[string]any{"kind": "requirement", "id": reqID},
				"stage":                   "S2",
				"actual_executor_user_id": tc.executor,
			}
			var rec *httptest.ResponseRecorder
			if tc.agent {
				agentP := h.addAgent(t, testUUID(t, 920), testUUID(t, 921), h.leadA)
				rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("gate-exec-bad"), ""), agentP)
			} else {
				rec = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("gate-exec-bad"), ""))
			}
			e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
			if e.Field != tc.wantField {
				t.Errorf("%s field = %q, want %q", tc.name, e.Field, tc.wantField)
			}
		}
	})

	t.Run("explicit override requires reason and records basis", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S2", Name: "Small-team shared approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(false), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Shared small-team architecture gate", roles(h.memberA))
		gate := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "architecture-doc"})
		gateID := gate["id"].(string)
		if gate["config"].(map[string]any)["separation_of_duties"] != false || gate["actual_executor_user_id"] != h.memberA {
			t.Fatalf("override SoD snapshot = %#v", gate)
		}
		detail := decodeSuccess(t, h.getGate(t, h.memberA, gateID), http.StatusOK)
		if actions := gateActionsFromBody(t, detail); !hasString(actions, "vote") {
			t.Errorf("override executor allowed_actions = %v, want vote", actions)
		}
		rec := h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != "reason" {
			t.Errorf("override missing reason field = %q", e.Field)
		}
		h.audit.Reset()
		rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass", "reason": "same person allowed explicitly"}, "1")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed || passed["separation_of_duties"] != false || passed["separation_of_duties_override"] != true || passed["actual_checker"] != h.memberA || passed["result"] != "pass" {
			t.Fatalf("override decision = %#v", passed)
		}
		overrideGate := gateViewFromDecision(t, passed)
		overrideVotes, _ := overrideGate["votes"].([]any)
		if len(overrideVotes) != 1 {
			t.Fatalf("override votes = %#v", overrideVotes)
		}
		ov, _ := overrideVotes[0].(map[string]any)
		if ov["actual_checker"] != h.memberA || ov["user_id"] != h.memberA || ov["separation_of_duties"] != false || ov["separation_of_duties_override"] != true || ov["separation_of_duties_override_basis"] != GateSODOverrideBasis {
			t.Errorf("override vote view = %#v", ov)
		}
		persisted, _ := h.gates.GetByID(t.Context(), gateID)
		if len(persisted.Votes) != 1 || persisted.Votes[0].SODOverrideBasis != GateSODOverrideBasis || !persisted.Votes[0].SODOverride {
			t.Errorf("persisted override vote = %#v", persisted.Votes)
		}
		successAudits := auditActionsContaining(h, "gate.vote")
		if len(successAudits) != 1 || successAudits[0].Result != "success" || successAudits[0].Metadata["actual_checker"] != h.memberA || successAudits[0].Metadata["sod_override"] != true || successAudits[0].Metadata["separation_of_duties"] != false || successAudits[0].Metadata["sod_override_basis"] != GateSODOverrideBasis || successAudits[0].Metadata["actual_executor_user_id"] != h.memberA {
			t.Errorf("success audit = %+v", successAudits)
		}
		events := h.gates.AllEvents()
		lastEvent := events[len(events)-1]
		if lastEvent.Type != "gate.passed" || lastEvent.Payload["actual_checker"] != h.memberA || lastEvent.Payload["sod_override"] != true || lastEvent.Payload["sod_override_basis"] != GateSODOverrideBasis || lastEvent.Payload["separation_of_duties"] != false || lastEvent.Payload["actual_executor_user_id"] != h.memberA {
			t.Errorf("override event = %+v", lastEvent)
		}
	})
}

func TestGateArchitectureDesignNodeChecksAndApprovalMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Product confirmation", Roles: []string{"product_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "架构设计批准", Roles: []string{"tech_manager", "developer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnPrevious},
		GateDef{Stage: "S3", Name: "Development confirmation", Roles: []string{"developer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Architecture node requirement", []any{
		map[string]any{"role": "product_manager", "users": []string{h.leadA}},
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
		map[string]any{"role": "developer", "users": []string{h.adminA}},
	})
	// S2 cannot be submitted before S1 passes.
	rec := h.submitGate(t, h.memberA, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/architecture"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	s1 := h.submitGateOK(t, h.memberA, reqID, "S1", nil)
	s1ID := s1["id"].(string)
	rec = h.voteGate(t, h.leadA, s1ID, map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)

	gate := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/architecture"})
	gateID := gate["id"].(string)
	if gate["name"] != "架构设计批准" || gate["stage"] != "S2" {
		t.Fatalf("architecture gate = %#v", gate)
	}
	roles, _ := gate["roster"].([]any)
	if len(roles) != 2 {
		t.Fatalf("architecture roster = %#v", roles)
	}
	checkers, _ := gate["checkers"].([]any)
	if len(checkers) != 2 {
		t.Fatalf("architecture checkers = %#v", checkers)
	}
	// Only tech_manager passing leaves the gate partially passed: the
	// developer role group is mandatory and cannot be skipped.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "技术方案批准"}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["next_executable_stage"] != "S2" {
		t.Fatalf("architecture partial after tech_manager alone = %#v", partial)
	}
	partialView := gateViewFromDecision(t, partial)
	pv, _ := partialView["votes"].([]any)
	if len(pv) != 1 {
		t.Fatalf("architecture partial votes = %#v", pv)
	}
	firstVote, _ := pv[0].(map[string]any)
	if firstVote["role"] != "tech_manager" || firstVote["actual_checker"] != h.leadA {
		t.Errorf("tech_manager vote view = %#v", firstVote)
	}
	// Developer raises a return, keeping the opinion and reducing execution
	// to the previous stage (which supersedes the passed S1 round).
	rec = h.voteGate(t, h.adminA, gateID, map[string]any{"result": "return", "reason": "可实施性不足：缺少数据迁移方案", "return_to": "previous"}, "2")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned || returned["returned_stage"] != "S1" || returned["next_executable_stage"] != "S1" || returned["return_to"] != GateReturnPrevious || returned["actual_checker"] != h.adminA {
		t.Fatalf("architecture return = %#v", returned)
	}
	if view := gateViewFromDecision(t, returned); view["outcome_reason"] != "可实施性不足：缺少数据迁移方案" {
		t.Errorf("architecture return outcome = %#v", view)
	}
	oldS1 := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s1ID), http.StatusOK))
	if oldS1["status"] != GateStatusSuperseded || len(oldS1["votes"].([]any)) != 1 {
		t.Errorf("superseded S1 after architecture return = %#v", oldS1)
	}
	// S2 resubmission is blocked until S1 is re-passed.
	rec = h.submitGate(t, h.memberA, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/architecture-too-early"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// S1 rework then S2 round 2 approved by both tech_manager and developer.
	s1r2 := h.submitGateOK(t, h.memberA, reqID, "S1", nil)
	if s1r2["round"] != float64(2) || s1r2["previous_gate_id"] != s1ID {
		t.Fatalf("S1 round2 = %#v", s1r2)
	}
	rec = h.voteGate(t, h.leadA, s1r2["id"].(string), map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)

	round2 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "link", "ref": "https://docs.example/architecture-v2"})
	g2 := round2["id"].(string)
	if round2["round"] != float64(2) || round2["previous_gate_id"] != gateID {
		t.Fatalf("architecture round2 = %#v", round2)
	}
	// Old returned round keeps both opinions and votes.
	oldS2 := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK))
	if oldS2["status"] != GateStatusReturned || len(oldS2["votes"].([]any)) != 2 || oldS2["outcome_reason"] != "可实施性不足：缺少数据迁移方案" {
		t.Errorf("architecture round1 history = %#v", oldS2)
	}
	rec = h.voteGate(t, h.leadA, g2, map[string]any{"result": "pass", "reason": "技术方案批准"}, "1")
	partial2 := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial2["status"] != GateStatusPartiallyPassed || partial2["next_executable_stage"] != "S2" {
		t.Fatalf("architecture partial2 = %#v", partial2)
	}
	rec = h.voteGate(t, h.adminA, g2, map[string]any{"result": "pass", "reason": "可实施性确认"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["next_executable_stage"] != "S3" || passed["round"] != float64(2) {
		t.Fatalf("architecture passed = %#v", passed)
	}
	passedView := gateViewFromDecision(t, passed)
	pv, _ = passedView["votes"].([]any)
	if len(pv) != 2 {
		t.Fatalf("architecture votes = %#v", pv)
	}
	secondVote, _ := pv[1].(map[string]any)
	if secondVote["role"] != "developer" || secondVote["actual_checker"] != h.adminA || secondVote["reason"] != "可实施性确认" {
		t.Errorf("developer vote view = %#v", secondVote)
	}
	// S3 developer confirmation passes the requirement's required stages.
	s3 := h.submitGateOK(t, h.memberA, reqID, "S3", nil)
	rec = h.voteGate(t, h.adminA, s3["id"].(string), map[string]any{"result": "pass"}, "1")
	s3Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s3Passed["status"] != GateStatusPassed || s3Passed["next_executable_stage"] != "" {
		t.Fatalf("S3 passed = %#v", s3Passed)
	}
}

func TestGateAgentSubmissionBoundaryAndExemptionMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Product confirmation", Roles: []string{"product_manager"}, AllowExempt: true, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Architecture approval", Roles: []string{"tech_manager"}, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Agent submits architecture stage", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
		map[string]any{"role": "qa", "users": []string{h.guestA}},
	})
	agentID := testUUID(t, 901)
	taskID := testUUID(t, 902)
	agentP := h.addAgent(t, agentID, taskID, h.memberA)

	// Evidence validation runs before the whole-gate exemption branch: a
	// missing proof is EVIDENCE_REQUIRED and creates no exempt row.
	rec := h.submitGateAsPrincipal(t, agentP, reqID, "S1", nil)
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
	if e.Code != CodeEvidenceRequired {
		t.Errorf("evidence error = %+v", e)
	}
	if len(h.gates.AllEvents()) != 0 || len(h.gates.AllNotices()) != 0 {
		t.Fatalf("evidence rejection emitted events/notices: %+v / %+v", h.gates.AllEvents(), h.gates.AllNotices())
	}
	if items := listItems(t, h.listGates(t, h.adminA, "requirement_id="+reqID)); len(items) != 0 {
		t.Fatalf("evidence rejection created gates: %#v", items)
	}

	// Explicit template exemption: whole gate, system-generated, no checkers,
	// votes, notices, or submitter/agent attribution as decider.
	beforeEvents := len(h.gates.AllEvents())
	beforeNotices := len(h.gates.AllNotices())
	rec = h.submitGateAsPrincipal(t, agentP, reqID, "S1", map[string]any{"type": "file", "ref": "doc://stage1/evidence"})
	exemptEnv := decodeSuccess(t, rec, http.StatusCreated)
	exempt := requirementData(t, exemptEnv)
	if exempt["status"] != GateStatusExempt || exempt["source"] != GateSourceExempt || exempt["exempt"] != true || exempt["basis"] != GateExemptBasisTemplate || exempt["next_executable_stage"] != "S2" {
		t.Fatalf("exempt gate = %#v", exempt)
	}
	if checkers, _ := exempt["checkers"].([]any); len(checkers) != 0 {
		t.Errorf("exempt checkers = %#v", checkers)
	}
	if roster, _ := exempt["roster"].([]any); len(roster) != 0 {
		t.Errorf("exempt roster = %#v", roster)
	}
	if votes, _ := exempt["votes"].([]any); len(votes) != 0 {
		t.Errorf("exempt votes = %#v", votes)
	}
	if _, hasDecidedBy := exempt["decided_by"]; hasDecidedBy {
		t.Errorf("exempt gate must have empty system decided_by: %#v", exempt["decided_by"])
	}
	if _, hasDecidedAt := exempt["decided_at"]; hasDecidedAt {
		t.Errorf("exempt gate must have empty system decided_at: %#v", exempt["decided_at"])
	}
	if proof, _ := exempt["proof"].(map[string]any); proof["ref"] != "doc://stage1/evidence" {
		t.Errorf("exempt gate proof = %#v", exempt["proof"])
	}
	if actions := gateActionsFromBody(t, exemptEnv); len(actions) != 0 {
		t.Errorf("exempt allowed_actions = %v", actions)
	}
	if exempt["submitted_by_kind"] != "agent" || exempt["submitted_by"] != agentID || exempt["submitted_by_user"] != h.memberA {
		t.Errorf("exempt submitter metadata = %#v", exempt)
	}
	if _, hasExecutor := exempt["actual_executor_user_id"]; hasExecutor {
		t.Errorf("pure agent exempt gate invented executor: %#v", exempt)
	}
	persistedExempt, _ := h.gates.GetByID(t.Context(), exempt["id"].(string))
	if persistedExempt.DecidedBy != "" || persistedExempt.DecidedAt != nil {
		t.Errorf("persisted exempt decided fields = %q / %v", persistedExempt.DecidedBy, persistedExempt.DecidedAt)
	}
	allEvents := h.gates.AllEvents()
	if len(allEvents) != beforeEvents+1 {
		t.Fatalf("exempt events = %+v", allEvents[beforeEvents:])
	}
	exemptEvent := allEvents[len(allEvents)-1]
	if exemptEvent.Type != "gate.exempted" || exemptEvent.Actor["type"] != "agent" || exemptEvent.Payload["exempt"] != true || exemptEvent.Payload["source"] != GateSourceExempt || exemptEvent.Payload["basis"] != GateExemptBasisTemplate {
		t.Errorf("exempt event = %+v", exemptEvent)
	}
	if len(h.gates.AllNotices()) != beforeNotices {
		t.Errorf("exempt gate emitted notices")
	}
	if len(h.gates.outbox) != len(allEvents) {
		t.Errorf("exempt gate outbox count = %d, want %d", len(h.gates.outbox), len(allEvents))
	}
	foundExemptAudit := false
	for _, ar := range h.audit.Records() {
		if ar.Action == "gate.create" && ar.Metadata != nil && ar.Metadata["gate_id"] == exempt["id"] {
			foundExemptAudit = true
			if ar.Result != "success" || ar.Metadata["source"] != GateSourceExempt || ar.Metadata["exempt_basis"] != GateExemptBasisTemplate || ar.Metadata["submitted_kind"] != "agent" || ar.Metadata["actual_executor_user_id"] != "" {
				t.Errorf("exempt create audit = %+v", ar)
			}
		}
	}
	if !foundExemptAudit {
		t.Errorf("missing exempt create audit: %+v", h.audit.Records())
	}
	// Even a human cannot vote on an exempt gate.
	rec = h.voteGate(t, h.leadA, exempt["id"].(string), map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Agent submits stage evidence: creates a pending human check and notifies
	// the resolved human checker; the agent never auto-passes a human gate.
	rec = h.submitGateAsPrincipal(t, agentP, reqID, "S2", map[string]any{"type": "commit", "ref": "abc1234"})
	env := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, env)
	gateID := created["id"].(string)
	if created["status"] != GateStatusPending || created["source"] != GateSourceVotes || created["submitted_by_kind"] != "agent" || created["submitted_by"] != agentID || created["submitted_by_user"] != h.memberA {
		t.Fatalf("agent-created gate = %#v", created)
	}
	if actions := gateActionsFromBody(t, env); len(actions) != 0 {
		t.Errorf("agent create allowed_actions = %v, want none", actions)
	}
	checkers, _ := created["checkers"].([]any)
	if len(checkers) != 1 || checkers[0] != h.leadA {
		t.Fatalf("agent gate checkers = %#v", checkers)
	}
	events := h.gates.AllEvents()
	if len(events) != beforeEvents+2 || events[len(events)-1].Actor["type"] != "agent" || events[len(events)-1].Actor["id"] != agentID {
		t.Fatalf("agent submit event = %+v", events)
	}
	submitEvent := events[len(events)-1]
	if submitEvent.Payload["submitted_by_kind"] != "agent" || submitEvent.Payload["submitted_by_user"] != h.memberA || submitEvent.Payload["proof_present"] != true || submitEvent.Payload["actual_executor_user_id"] != "" {
		t.Errorf("agent submit payload = %#v", submitEvent.Payload)
	}
	notices := h.gates.AllNotices()
	if len(notices) != 1 || notices[0].UserID != h.leadA || notices[0].EventID != submitEvent.ID {
		t.Fatalf("agent gate notices = %+v", notices)
	}
	// Role resolution audit is written for gate checkers.
	foundResolveAudit := false
	for _, ar := range h.audit.Records() {
		if ar.Metadata != nil && ar.Metadata["phase"] == "resolve" && ar.Metadata["stage"] == "S2" && ar.Metadata["role"] == "tech_manager" {
			foundResolveAudit = true
			if ar.Result != "success" || ar.Metadata["source"] != "requirement" || ar.Metadata["allow_basis"] != "resolved" {
				t.Errorf("resolve audit = %+v", ar)
			}
		}
	}
	if !foundResolveAudit {
		t.Errorf("missing role resolution audit: %+v", h.audit.Records())
	}
	// Agent attempts to confirm/vote are rejected by the human-only contract guard.
	h.audit.Reset()
	rec = h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates/"+gateID+"/vote", `{"result":"pass"}`, writeHeaders(h.nextKey("agent-vote"), "1"), agentP)
	assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	// Non-roster human cannot vote either.
	rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if events := h.gates.AllEvents(); len(events) != beforeEvents+2 {
		t.Errorf("denied votes emitted events: %+v", events)
	}
	detail := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK))
	if detail["status"] != GateStatusPending || len(detail["votes"].([]any)) != 0 {
		t.Errorf("gate after denied votes = %#v", detail)
	}
	// The notified human checker completes the architecture gate.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "architecture accepted"}, "1")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.leadA || passed["next_executable_stage"] != "" {
		t.Fatalf("human pass after agent submit = %#v", passed)
	}
	// The submitting agent/effective user receives a completion notice.
	if n := len(h.gates.AllNotices()); n != 2 {
		t.Errorf("notices after pass = %d, want 2", n)
	}

	// No silent pass: unconfigured stage, disabled gate, unmapped role and
	// candidate without gate.vote permission all fail without creating a gate.
	v2 := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow errors", gateWorkflowConfig(
		GateDef{Stage: "S4", Name: "Guest review", Roles: []string{"qa"}, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S5", Name: "Disabled check", Enabled: boolRef(false), Roles: []string{"product_manager"}, ReturnTo: GateReturnCurrent},
	))
	_ = v2
	reqErr := h.createRequirementWithRoles(t, h.memberA, "Role resolution failures", []any{
		map[string]any{"role": "qa", "users": []string{h.guestA}},
	})
	gateCountBefore := len(listItems(t, h.listGates(t, h.adminA, "subject_id="+reqErr)))
	rec = h.submitGate(t, h.adminA, reqErr, "S9", map[string]any{"type": "text", "ref": "unconfigured"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.submitGate(t, h.adminA, reqErr, "S5", map[string]any{"type": "text", "ref": "disabled"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.submitGate(t, h.memberA, reqErr, "S4", map[string]any{"type": "text", "ref": "guest checker"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
	if gateCountAfter := len(listItems(t, h.listGates(t, h.adminA, "subject_id="+reqErr))); gateCountAfter != gateCountBefore {
		t.Errorf("rejected submissions created gates: before=%d after=%d", gateCountBefore, gateCountAfter)
	}
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow unmapped", gateWorkflowConfig(
		GateDef{Stage: "S3", Name: "Testing confirmation", Roles: []string{"nonexistent_role"}, ReturnTo: GateReturnCurrent},
	))
	reqUnmapped := h.createRequirementWithRoles(t, h.memberA, "Unmapped role requirement", nil)
	rec = h.submitGate(t, h.adminA, reqUnmapped, "S3", map[string]any{"type": "text", "ref": "no checker"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("ROLE_UNMAPPED message = %q", e.Message)
	}
	// S2 without evidence is rejected by EVIDENCE_REQUIRED and leaves no row.
	rec = h.submitGate(t, h.adminA, reqID, "S2", nil)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)

	// Request validation and tenant isolation.
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.adminA, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": "epic", "id": reqID}, "stage": "S2",
	}), writeHeaders(h.nextKey("bad-kind"), ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.adminA, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": "requirement", "id": "not-a-uuid"}, "stage": "S2",
	}), writeHeaders(h.nextKey("bad-id"), ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.adminA, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": "requirement", "id": reqID}, "stage": "S2",
		"proof": map[string]any{"type": "document", "ref": "bad"},
	}), writeHeaders(h.nextKey("bad-proof"), ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	// Cross-tenant access appears as not found.
	crossScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}
	rec = h.do(http.MethodPost, APIPrefix+"/gates", h.adminB, jsonBody(map[string]any{
		"scope": crossScope, "subject": map[string]any{"kind": "requirement", "id": reqID}, "stage": "S2",
		"proof": map[string]any{"type": "text", "ref": "cross"},
	}), writeHeaders(h.nextKey("cross-create"), ""))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/gates/"+gateID, h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/gates?"+h.scopeQuery(crossScope), h.adminB, "", nil)
	if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 0 {
		t.Errorf("cross-tenant list leaked gates: %#v", items)
	}
}

func TestGateEX16PendingBlocksCloseAndArchiveMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Stage one check", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID, revStr := h.createApprovedRequirement(t, h.memberA, "Pending gate blocks closure", []any{
		map[string]any{"role": "pm", "users": []string{h.leadA}},
		map[string]any{"role": "owner", "users": []string{h.memberA}},
	})
	gate := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "evidence"})
	gateID := gate["id"].(string)

	// Archive and close are both blocked with 409 GATE_PENDING while the gate
	// is in flight, and no state change occurs.
	rec := h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("gate-archive"), revStr))
	e := assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "stage gate") {
		t.Errorf("archive GATE_PENDING message = %q", e.Message)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		`{"to":"closed","comment":"done","receivers":[{"kind":"user","id":"`+h.memberA+`"}]}`, revStr)
	e = assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "stage gate") {
		t.Errorf("close GATE_PENDING message = %q", e.Message)
	}
	rec = h.createHandoverViaHTTP(t, h.memberA, h.proj1Scope(), reqID, "closed", []Receiver{{Kind: "user", ID: h.memberA}}, "done")
	e = assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "stage gate") {
		t.Errorf("handover close GATE_PENDING message = %q", e.Message)
	}
	requirement := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	if requirement["state"] != "approved" || requirement["handover_locked"] != false || requirement["archived"] != false {
		t.Errorf("requirement changed while gate pending: %#v", requirement)
	}
	// Ordinary field edits remain allowed: EX-16 only blocks close/archive.
	rec = h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+reqID, h.memberA, `{"title":"Edited while gate pending"}`, revStr)
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["title"] != "Edited while gate pending" {
		t.Errorf("patch while gate pending title = %#v", patched["title"])
	}
	// Only one checker exists, so one pass completes the gate.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "ok"}, "1")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed {
		t.Fatalf("single checker pass = %#v", passed)
	}
	// Once passed, archive is allowed.
	reqAfter := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("gate-archive-ok"), fmt.Sprintf("%d", int64(reqAfter["rev"].(float64)))))
	decodeSuccess(t, rec, http.StatusOK)
}

func TestGatePinnedTemplateSnapshotAndListPaginationMemory(t *testing.T) {
	h := newGateHarness(t)
	v1 := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow v1", gateWorkflowConfig(
		GateDef{Stage: "S1", Name: "Version one check", Roles: []string{"product_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	))
	roles := []any{map[string]any{"role": "product_manager", "users": []string{h.leadA}}, map[string]any{"role": "tech_manager", "users": []string{h.adminA}}}
	reqV1 := h.createRequirementWithRoles(t, h.memberA, "Requirement pinned to template v1", roles)

	// Activate a newer template version with a different gate role/config.
	v2 := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow v2", gateWorkflowConfig(
		GateDef{Stage: "S1", Name: "Version two check", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
	))
	if v2["id"] == v1["id"] || v2["version"] != float64(2) {
		t.Fatalf("v2 template = %#v", v2)
	}
	// New requirement pins v2 and resolves tech_manager.
	reqV2 := h.createRequirementWithRoles(t, h.memberA, "Requirement pinned to template v2", roles)
	gateV2 := h.submitGateOK(t, h.memberA, reqV2, "S1", map[string]any{"type": "text", "ref": "v2 evidence"})
	if gateV2["template_id"] != v2["id"] || gateV2["config"].(map[string]any)["name"] != "Version two check" || gateV2["config"].(map[string]any)["countersign_mode"] != GateModeAny {
		t.Fatalf("v2 gate snapshot = %#v", gateV2)
	}
	if checkers, _ := gateV2["checkers"].([]any); len(checkers) != 1 || checkers[0] != h.adminA {
		t.Fatalf("v2 checkers = %#v", gateV2["checkers"])
	}
	// The earlier requirement remains pinned to v1 and snapshots v1 config.
	gateV1 := h.submitGateOK(t, h.memberA, reqV1, "S1", nil)
	if gateV1["template_id"] != v1["id"] || gateV1["config"].(map[string]any)["name"] != "Version one check" || gateV1["config"].(map[string]any)["countersign_mode"] != GateModeAll {
		t.Fatalf("v1 gate snapshot = %#v", gateV1)
	}
	if checkers, _ := gateV1["checkers"].([]any); len(checkers) != 1 || checkers[0] != h.leadA {
		t.Fatalf("v1 checkers = %#v", gateV1["checkers"])
	}
	// Once created, the gate view keeps its snapshot even after a newer
	// template version exists.
	got := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gateV1["id"].(string)), http.StatusOK))
	if got["config"].(map[string]any)["name"] != "Version one check" || got["template_id"] != v1["id"] {
		t.Errorf("v1 gate detail snapshot = %#v", got)
	}

	// Add a third gate then page through the list two at a time.
	reqV3 := h.createRequirementWithRoles(t, h.memberA, "Third requirement", roles)
	gateV3 := h.submitGateOK(t, h.memberA, reqV3, "S1", map[string]any{"type": "text", "ref": "v3 evidence"})
	firstEnv := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/gates?"+h.scopeQuery(h.proj1Scope())+"&limit=2", h.adminA, "", nil), http.StatusOK)
	firstItems := listItems(t, firstEnv)
	if len(firstItems) != 2 {
		t.Fatalf("first page len = %d, want 2", len(firstItems))
	}
	cursor, _ := firstEnv["next_cursor"].(string)
	if cursor == "" {
		t.Fatalf("first page missing next_cursor: %#v", firstEnv)
	}
	secondEnv := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/gates?"+h.scopeQuery(h.proj1Scope())+"&limit=2&cursor="+cursor, h.adminA, "", nil), http.StatusOK)
	secondItems := listItems(t, secondEnv)
	if len(secondItems) != 1 || secondEnv["next_cursor"] != "" {
		t.Fatalf("second page = %#v / cursor %v", secondItems, secondEnv["next_cursor"])
	}
	ids := []string{firstItems[0]["id"].(string), firstItems[1]["id"].(string), secondItems[0]["id"].(string)}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Errorf("pagination repeated gate %s", id)
		}
		seen[id] = true
	}
	for _, id := range []string{gateV1["id"].(string), gateV2["id"].(string), gateV3["id"].(string)} {
		if !seen[id] {
			t.Errorf("pagination missed gate %s (got %v)", id, ids)
		}
	}
	// Invalid list/view/status filters are rejected.
	for _, query := range []string{"view=nope", "status=bogus", "subject_kind=epic", "subject_id=bad", "limit=0"} {
		rec := h.do(http.MethodGet, APIPrefix+"/gates?"+h.scopeQuery(h.proj1Scope())+"&"+query, h.adminA, "", nil)
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	}
}
