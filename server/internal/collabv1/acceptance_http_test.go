package collabv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// acceptanceHarness extends the stage gate HTTP harness with the acceptance
// routes over the in-memory acceptance store.
type acceptanceHarness struct {
	*gateHarness
	acceptances *MemoryAcceptanceStore
	accSvc      *AcceptanceService
}

func newAcceptanceHarness(t *testing.T) *acceptanceHarness {
	t.Helper()
	h := &acceptanceHarness{gateHarness: newGateHarness(t)}
	h.acceptances = NewMemoryAcceptanceStore()
	h.acceptances.Requirements = h.reqStore
	h.accSvc = RegisterAcceptanceRoutes(h.rt, AcceptanceDeps{
		Acceptances:  h.acceptances,
		Requirements: h.reqStore,
		Templates:    h.store,
		Gates:        h.gates,
		People:       h.rt.people,
		Audit:        h.audit,
	})
	base := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	tick := 0
	var clockMu sync.Mutex
	h.accSvc.Now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	return h
}

func acceptanceWorkflowConfig(defs ...AcceptanceDef) TemplateConfig {
	cfg := requirementWorkflowConfig()
	cfg.Acceptances = defs
	return cfg
}

func (h *acceptanceHarness) createAcceptanceRecorder(t *testing.T, user string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/acceptances", user, jsonBody(payload), writeHeaders(h.nextKey("acc-create"), ""))
}

func (h *acceptanceHarness) createAcceptance(t *testing.T, user string, payload map[string]any) map[string]any {
	t.Helper()
	return requirementData(t, decodeSuccess(t, h.createAcceptanceRecorder(t, user, payload), http.StatusCreated))
}

func (h *acceptanceHarness) decideAcceptanceRecorder(t *testing.T, user, id string, payload map[string]any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", user, jsonBody(payload), writeHeaders(h.nextKey("acc-decide"), ifMatch))
}

func (h *acceptanceHarness) decideAcceptance(t *testing.T, user, id string, payload map[string]any, ifMatch string) *httptest.ResponseRecorder {
	t.Helper()
	return h.decideAcceptanceRecorder(t, user, id, payload, ifMatch)
}

func (h *acceptanceHarness) getAcceptanceRecorder(t *testing.T, user, id string) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodGet, APIPrefix+"/acceptances/"+id, user, "", nil)
}

func (h *acceptanceHarness) getAcceptance(t *testing.T, user, id string) map[string]any {
	t.Helper()
	return requirementData(t, decodeSuccess(t, h.getAcceptanceRecorder(t, user, id), http.StatusOK))
}

func (h *acceptanceHarness) listAcceptances(t *testing.T, user, extra string) map[string]any {
	t.Helper()
	return h.listAcceptancesInScope(t, user, h.proj1Scope(), extra)
}

func (h *acceptanceHarness) listAcceptancesInScope(t *testing.T, user string, scope Scope, extra string) map[string]any {
	t.Helper()
	path := APIPrefix + "/acceptances?" + h.scopeQuery(scope)
	if extra != "" {
		path += "&" + extra
	}
	return decodeSuccess(t, h.do(http.MethodGet, path, user, "", nil), http.StatusOK)
}

func (h *acceptanceHarness) newAcceptanceRequirement(t *testing.T, creator, owner string, scope Scope, title string, roles []any) map[string]any {
	t.Helper()
	payload := map[string]any{
		"scope":    scope,
		"type":     "workflow",
		"title":    title,
		"priority": "p1",
	}
	if owner != "" {
		payload["owner"] = owner
	}
	if len(roles) > 0 {
		payload["roles"] = roles
	}
	return h.createRequirement(t, creator, payload)
}

func (h *acceptanceHarness) acceptanceEvents(t *testing.T, reqID string) []AcceptanceEvent {
	t.Helper()
	events, err := h.acceptances.ListEvents(context.Background(), h.tenantA, "requirement:"+reqID)
	if err != nil {
		t.Fatalf("list acceptance events: %+v", err)
	}
	return events
}

func acceptanceAudits(h *acceptanceHarness, action, targetID string) []AuditRecord {
	out := make([]AuditRecord, 0)
	for _, rec := range h.audit.Records() {
		if rec.Action == action && rec.TargetID == targetID {
			out = append(out, rec)
		}
	}
	return out
}

func TestAcceptanceHTTPConfigurableDecisionRoundsAndHistory(t *testing.T) {
	h := newAcceptanceHarness(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{
			Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage,
			Roles: []string{"tester"}, Criteria: "stage criteria", EvidenceRequired: true,
			ReturnTo: AcceptanceReturnResubmit,
		},
		AcceptanceDef{
			Key: "second_review", Name: "Second review", Kind: AcceptanceKindStage,
			Assignees: []string{h.leadA}, Criteria: "second criteria", EvidenceRequired: false,
			ReturnTo: "S1",
		},
	)
	cfg.Gates = []GateDef{{
		Stage: "S1", Name: "Product gate", Enabled: boolRef(false),
		Roles: []string{"tester"}, ReturnTo: GateReturnCurrent,
	}}
	active := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Acceptance workflow", cfg)
	templateID := active["id"].(string)

	req := h.newAcceptanceRequirement(t, h.memberA, h.adminA, h.proj1Scope(), "Acceptance workflow requirement", []any{
		map[string]any{"role": "tester", "users": []string{h.memberA}},
	})
	reqID := req["id"].(string)

	createPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
	}
	rec := h.createAcceptanceRecorder(t, h.memberA, createPayload)
	createdBody := decodeSuccess(t, rec, http.StatusCreated)
	created := requirementData(t, createdBody)
	firstID := created["id"].(string)

	if created["key"] != "stage_review" || created["name"] != "Stage review" || created["kind"] != AcceptanceKindStage {
		t.Errorf("created acceptance identity = %#v", created)
	}
	if created["status"] != AcceptanceResultPending || created["round"] != float64(1) || created["rev"] != float64(1) {
		t.Errorf("created acceptance state = %#v", created)
	}
	if created["source"] != AcceptanceSourceConfiguredRole || created["fallback_source"] != AcceptanceSourceConfiguredRole || created["decision_source"] != AcceptanceDecisionSourceStage {
		t.Errorf("created acceptance resolution = %#v", created)
	}
	if created["assignee"] != h.memberA || created["criteria"] != "stage criteria" || created["evidence_required"] != true {
		t.Errorf("created acceptance assignment = %#v", created)
	}
	if created["template_id"] != templateID || created["return_to"] != AcceptanceReturnResubmit {
		t.Errorf("created acceptance template/return = %#v", created)
	}
	if actions := gateActionsFromBody(t, createdBody); len(actions) != 1 || actions[0] != "decide" {
		t.Errorf("creator allowed_actions = %v, want [decide]", actions)
	}

	events := h.acceptanceEvents(t, reqID)
	if len(events) != 1 {
		t.Fatalf("events after create = %d, want 1", len(events))
	}
	if events[0].Type != "acceptance.submitted" || events[0].Refs["acceptance_id"] != firstID || events[0].Payload["requirement_id"] != reqID {
		t.Errorf("create event = %#v", events[0])
	}
	if events[0].Payload["evidence_required"] != true || events[0].Payload["decision_source"] != AcceptanceDecisionSourceStage {
		t.Errorf("create event payload = %#v", events[0].Payload)
	}
	notices := h.acceptances.AllNotices()
	if len(notices) != 1 || notices[0].UserID != h.memberA || notices[0].EventID != events[0].ID {
		t.Errorf("notices after create = %#v", notices)
	}
	audits := acceptanceAudits(h, "acceptance.create", firstID)
	if len(audits) != 1 {
		t.Fatalf("create audits = %d, want 1", len(audits))
	}
	metadata := audits[0].Metadata
	if metadata["fallback_source"] != AcceptanceSourceConfiguredRole || metadata["decision_source"] != AcceptanceDecisionSourceStage || metadata["evidence_required"] != true || metadata["proof_present"] != false {
		t.Errorf("create audit metadata = %#v", metadata)
	}
	if _, hasRawProof := metadata["proof"]; hasRawProof {
		t.Errorf("create audit must not contain raw proof: %#v", metadata)
	}

	assertError(t, h.createAcceptanceRecorder(t, h.memberA, createPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "missing_key",
	}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"kind":    "bogus_kind",
	}), http.StatusBadRequest, CodeInvalidField)

	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, firstID, map[string]any{"result": "maybe"}, "1"), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, firstID, map[string]any{"result": AcceptanceResultReturned}, "1"), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, firstID, map[string]any{"result": AcceptanceResultPassed}, "1"), HTTPStatusUnprocessable, CodeEvidenceRequired)
	assertError(t, h.decideAcceptanceRecorder(t, h.leadA, firstID, map[string]any{
		"result": AcceptanceResultPassed,
		"proof":  map[string]any{"type": "text", "ref": "lead-proof"},
	}, "1"), http.StatusForbidden, CodeDenied)

	passBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, firstID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "stage accepted",
		"proof":  map[string]any{"type": "text", "ref": "stage-proof"},
	}, "1"), http.StatusOK)
	passed := requirementData(t, passBody)
	if passed["status"] != AcceptanceResultPassed || passed["actual_acceptor"] != h.memberA || passed["decided_by"] != h.memberA || passed["rev"] != float64(2) {
		t.Errorf("passed acceptance = %#v", passed)
	}
	if passed["decision_source"] != AcceptanceDecisionSourceStage || passed["acceptance_id"] != firstID || passed["event_id"] == "" {
		t.Errorf("passed decision fields = %#v", passed)
	}
	if actions := gateActionsFromBody(t, passBody); len(actions) != 0 {
		t.Errorf("passed allowed_actions = %v, want []", actions)
	}
	events = h.acceptanceEvents(t, reqID)
	if len(events) != 2 || events[1].Type != "acceptance.passed" || events[1].ID != passed["event_id"] {
		t.Errorf("events after pass = %#v", events)
	}
	if events[1].Payload["actual_acceptor"] != h.memberA || events[1].Payload["result"] != AcceptanceResultPassed {
		t.Errorf("pass event payload = %#v", events[1].Payload)
	}
	decideAudits := acceptanceAudits(h, "acceptance.decide", firstID)
	if len(decideAudits) < 1 {
		t.Fatalf("decide audits = %d, want at least 1", len(decideAudits))
	}
	var successAudit *AuditRecord
	for i := range decideAudits {
		if decideAudits[i].Result == "success" {
			successAudit = &decideAudits[i]
		}
	}
	if successAudit == nil {
		t.Fatalf("missing success decide audit: %#v", decideAudits)
	}
	if successAudit.Metadata["actual_acceptor"] != h.memberA || successAudit.Metadata["decision_source"] != AcceptanceDecisionSourceStage || successAudit.Metadata["result"] != AcceptanceResultPassed {
		t.Errorf("success decide audit metadata = %#v", successAudit.Metadata)
	}
	if _, hasRawProof := successAudit.Metadata["proof"]; hasRawProof {
		t.Errorf("decide audit must not contain raw proof: %#v", successAudit.Metadata)
	}
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, firstID, map[string]any{
		"result": AcceptanceResultPassed,
		"proof":  map[string]any{"type": "text", "ref": "again"},
	}, "2"), HTTPStatusUnprocessable, CodeInvalidEdge)

	second := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	secondID := second["id"].(string)
	if second["source"] != AcceptanceSourceConfiguredAssignee || second["assignee"] != h.leadA || second["return_to"] != "S1" {
		t.Errorf("second review created = %#v", second)
	}
	assertError(t, h.decideAcceptanceRecorder(t, h.leadA, secondID, map[string]any{"result": AcceptanceResultReturned, "reason": "stale"}, "2"), http.StatusConflict, CodeRevConflict)

	returnedBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, secondID, map[string]any{
		"result": AcceptanceResultReturned,
		"reason": "needs revision",
	}, "1"), http.StatusOK)
	returned := requirementData(t, returnedBody)
	if returned["status"] != AcceptanceResultReturned || returned["returned_to"] != "S1" || returned["reason"] != "needs revision" {
		t.Errorf("returned decision = %#v", returned)
	}
	if events := h.acceptanceEvents(t, reqID); events[len(events)-1].Type != "acceptance.returned" {
		t.Errorf("return event = %#v", events[len(events)-1])
	}

	round2 := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	round2ID := round2["id"].(string)
	if round2["round"] != float64(2) || round2["previous_acceptance_id"] != secondID || round2["status"] != AcceptanceResultPending {
		t.Errorf("round 2 after return = %#v", round2)
	}
	if events := h.acceptanceEvents(t, reqID); events[len(events)-1].Type != "acceptance.resubmitted" {
		t.Errorf("resubmit event = %#v", events[len(events)-1])
	}
	rejectedBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, round2ID, map[string]any{
		"result": AcceptanceResultRejected,
		"reason": "rejected reason",
	}, "1"), http.StatusOK)
	rejected := requirementData(t, rejectedBody)
	if rejected["status"] != AcceptanceResultRejected || rejected["returned_to"] != "S1" || rejected["reason"] != "rejected reason" {
		t.Errorf("rejected decision = %#v", rejected)
	}

	round3 := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	})
	round3ID := round3["id"].(string)
	if round3["round"] != float64(3) || round3["previous_acceptance_id"] != round2ID {
		t.Errorf("round 3 after reject = %#v", round3)
	}
	opinionBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, round3ID, map[string]any{
		"result":  AcceptanceResultPassed,
		"opinion": "ok-opinion",
	}, "1"), http.StatusOK)
	opinion := requirementData(t, opinionBody)
	if opinion["status"] != AcceptanceResultPassed || opinion["reason"] != "ok-opinion" || opinion["opinion"] != "ok-opinion" {
		t.Errorf("opinion decision = %#v", opinion)
	}
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "second_review",
	}), HTTPStatusUnprocessable, CodeInvalidEdge)

	history := listItems(t, h.listAcceptances(t, h.leadA, "key=second_review"))
	if len(history) != 3 {
		t.Fatalf("second_review history = %d rows, want 3", len(history))
	}
	wantStatuses := []string{AcceptanceResultPassed, AcceptanceResultRejected, AcceptanceResultReturned}
	for i, want := range wantStatuses {
		if history[i]["status"] != want || history[i]["round"] != float64(3-i) {
			t.Errorf("history[%d] = status=%v round=%v, want %s round %d", i, history[i]["status"], history[i]["round"], want, 3-i)
		}
	}
}

func TestAcceptanceHTTPAdHocAndZeroConfiguredStages(t *testing.T) {
	h := newAcceptanceHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "No configured acceptances", acceptanceWorkflowConfig())
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Ad hoc acceptance requirement", nil)
	reqID := req["id"].(string)

	stage := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":       "custom_check",
		"kind":      AcceptanceKindStage,
		"name":      "Custom check",
		"criteria":  "custom criteria",
		"assignees": []string{h.leadA},
	})
	if stage["kind"] != AcceptanceKindStage || stage["name"] != "Custom check" || stage["source"] != AcceptanceSourceDesignated || stage["assignee"] != h.leadA {
		t.Errorf("ad hoc stage = %#v", stage)
	}
	if stage["roles"] == nil || stage["roles"].([]any) == nil || len(stage["roles"].([]any)) != 0 {
		t.Errorf("ad hoc stage roles = %#v, want []", stage["roles"])
	}
	final := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"subject":  map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":      "custom_final",
		"kind":     AcceptanceKindFinal,
		"name":     "Custom final",
		"criteria": "final criteria",
		"assignee": h.memberA,
	})
	if final["kind"] != AcceptanceKindFinal || final["source"] != AcceptanceSourceDesignated || final["assignee"] != h.memberA {
		t.Errorf("ad hoc final = %#v", final)
	}

	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
	}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "Bad Key",
		"kind":    AcceptanceKindStage,
	}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "bad_kind",
		"kind":    "bogus",
	}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"subject":  map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":      "bad_roles",
		"kind":     AcceptanceKindStage,
		"name":     "Bad roles",
		"criteria": "invalid role",
		"roles":    []string{"Bad Role"},
	}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"subject":  map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":      "orphan_stage",
		"kind":     AcceptanceKindStage,
		"name":     "Orphan",
		"criteria": "no assignee",
	}), HTTPStatusUnprocessable, CodeRoleUnmapped)
}

func TestAcceptanceHTTPFinalFallbackChainAndBlocks(t *testing.T) {
	h := newAcceptanceHarness(t)
	finalDef := AcceptanceDef{
		Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal,
		Criteria: "final criteria", ReturnTo: AcceptanceReturnResubmit,
	}
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Final acceptance workflow", acceptanceWorkflowConfig(finalDef))

	ctx := context.Background()
	req1 := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Fallback owner requirement", nil)
	req1ID := req1["id"].(string)
	ownerFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": req1ID},
		"key":     "final_check",
	})
	ownerFinalID := ownerFinal["id"].(string)
	if ownerFinal["source"] != AcceptanceSourceRequirementOwner || ownerFinal["fallback_source"] != AcceptanceSourceRequirementOwner || ownerFinal["assignee"] != h.leadA {
		t.Fatalf("owner fallback = %#v", ownerFinal)
	}
	decidedBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, ownerFinalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "owner accepted",
	}, "1"), http.StatusOK)
	decided := requirementData(t, decidedBody)
	if decided["actual_acceptor"] != h.leadA || decided["source"] != AcceptanceSourceRequirementOwner || decided["fallback_source"] != AcceptanceSourceRequirementOwner || decided["decision_source"] != AcceptanceDecisionSourceFinal {
		t.Errorf("final decision = %#v", decided)
	}
	audits := acceptanceAudits(h, "acceptance.decide", ownerFinalID)
	if len(audits) == 0 || audits[len(audits)-1].Metadata["actual_acceptor"] != h.leadA || audits[len(audits)-1].Metadata["fallback_source"] != AcceptanceSourceRequirementOwner {
		t.Errorf("final decide audit = %#v", audits)
	}

	req2 := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Fallback project lead requirement", nil)
	req2ID := req2["id"].(string)
	patched := decodeSuccess(t, h.mutatingDo(t, http.MethodPatch, APIPrefix+"/requirements/"+req2ID, h.memberA, `{"owner":null}`, "1"), http.StatusOK)
	if requirementData(t, patched)["owner"] != nil {
		t.Errorf("owner was not cleared: %#v", patched)
	}
	leadFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": req2ID},
		"key":     "final_check",
	})
	if leadFinal["source"] != AcceptanceSourceProjectLead || leadFinal["assignee"] != h.leadA {
		t.Errorf("project lead fallback = %#v", leadFinal)
	}

	noLeadProject := testUUID(t, 50)
	noLeadScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, noLeadProject)
	h.dir.AddProject(ProjectRecord{ID: noLeadProject, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members"})
	h.dir.AddProjectMember(noLeadProject, h.adminA)
	h.dir.AddProjectMember(noLeadProject, h.memberA)
	h.createActiveConfig(t, h.adminA, noLeadScope, "workflow", "No lead workflow", acceptanceWorkflowConfig(finalDef))
	req3 := h.newAcceptanceRequirement(t, h.memberA, "", noLeadScope, "Fallback creator requirement", nil)
	req3ID := req3["id"].(string)
	creatorFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   noLeadScope,
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": req3ID},
		"key":     "final_check",
	})
	if creatorFinal["source"] != AcceptanceSourceRequirementCreator || creatorFinal["assignee"] != h.memberA {
		t.Errorf("creator fallback = %#v", creatorFinal)
	}

	denyID := testUUID(t, 51)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: noLeadScope, Action: PermAcceptanceDecide,
		SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny, Rev: 1,
	})
	req4 := h.newAcceptanceRequirement(t, h.memberA, "", noLeadScope, "Denied creator requirement", nil)
	req4ID := req4["id"].(string)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   noLeadScope,
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": req4ID},
		"key":     "final_check",
	}), HTTPStatusUnprocessable, CodeRoleForbidden)
	if _, derr := h.policies.DeletePolicy(ctx, h.tenantA, denyID, 1); derr != nil {
		t.Fatalf("delete deny policy: %+v", derr)
	}
	if items := listItems(t, h.listAcceptancesInScope(t, h.memberA, noLeadScope, "subject_id="+req4ID)); len(items) != 0 {
		t.Errorf("denied creator acceptance rows = %#v, want none", items)
	}

	badOwnerReq := h.newAcceptanceRequirement(t, h.memberA, h.guestA, h.proj1Scope(), "Unauthorized owner requirement", nil)
	badOwnerID := badOwnerReq["id"].(string)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": badOwnerID},
		"key":     "final_check",
	}), HTTPStatusUnprocessable, CodeRoleForbidden)
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+badOwnerID)); len(items) != 0 {
		t.Errorf("unauthorized owner acceptance rows = %#v, want none (no fallback)", items)
	}

	guestLeadProject := testUUID(t, 52)
	guestLeadScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, guestLeadProject)
	h.dir.AddProject(ProjectRecord{ID: guestLeadProject, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.guestA})
	h.dir.AddProjectMember(guestLeadProject, h.adminA)
	h.dir.AddProjectMember(guestLeadProject, h.memberA)
	h.dir.AddProjectMember(guestLeadProject, h.guestA)
	h.createActiveConfig(t, h.adminA, guestLeadScope, "workflow", "Guest lead workflow", acceptanceWorkflowConfig(finalDef))
	guestLeadDenyID := testUUID(t, 53)
	h.policies.Add(Policy{
		ID: guestLeadDenyID, TenantID: h.tenantA, Scope: guestLeadScope, Action: PermAcceptanceDecide,
		SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectDeny, Rev: 1,
	})
	guestLeadReq := h.newAcceptanceRequirement(t, h.memberA, "", guestLeadScope, "Guest lead requirement", nil)
	guestLeadReqID := guestLeadReq["id"].(string)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{
		"scope":   guestLeadScope,
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": guestLeadReqID},
		"key":     "final_check",
	}), HTTPStatusUnprocessable, CodeRoleForbidden)
	if items := listItems(t, h.listAcceptancesInScope(t, h.memberA, guestLeadScope, "subject_id="+guestLeadReqID)); len(items) != 0 {
		t.Errorf("unauthorized lead acceptance rows = %#v, want none (no fallback)", items)
	}

	ident := humanCandidateIdentity(h.tenantA, h.adminA)
	_, _, err := h.accSvc.resolveAcceptanceFallback(ctx, ident, RequirementRecord{Scope: noLeadScope}, PermAcceptanceDecide)
	if err == nil || err.Code != CodeRoleUnmapped {
		t.Errorf("fallback with no candidate = %+v, want ROLE_UNMAPPED", err)
	}
}

func TestAcceptanceHTTPUserFinalIsolationAndDynamicPermission(t *testing.T) {
	h := newAcceptanceHarness(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "stage_check", Name: "Stage check", Kind: AcceptanceKindStage, Assignees: []string{h.memberA}, Criteria: "stage criteria"},
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Assignees: []string{h.memberA}, Criteria: "final criteria"},
		AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"},
		AcceptanceDef{Key: "user_confirm_2", Name: "User confirm 2", Kind: AcceptanceKindUserFinal, Criteria: "user criteria 2"},
	)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Isolation workflow", cfg)
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "User final isolation requirement", nil)
	reqID := req["id"].(string)

	final := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "final_check",
	})
	finalID := final["id"].(string)
	finalDecision := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, finalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "final accepted",
	}, "1"), http.StatusOK))
	if finalDecision["status"] != AcceptanceResultPassed || finalDecision["decision_source"] != AcceptanceDecisionSourceFinal {
		t.Fatalf("final decision = %#v", finalDecision)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID+"&kind="+AcceptanceKindUserFinal)); len(items) != 0 {
		t.Fatalf("user final after final pass = %#v, want none", items)
	}

	stage := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_check",
	})
	stageID := stage["id"].(string)
	userFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm",
	})
	userFinalID := userFinal["id"].(string)
	if userFinal["kind"] != AcceptanceKindUserFinal || userFinal["source"] != AcceptanceSourceRequirementCreator || userFinal["assignee"] != h.memberA || userFinal["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Fatalf("user final created = %#v", userFinal)
	}

	ctx := context.Background()
	decideDenyID := testUUID(t, 61)
	h.policies.Add(Policy{
		ID: decideDenyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermAcceptanceDecide,
		SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny, Rev: 1,
	})
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, stageID, map[string]any{"result": AcceptanceResultPassed}, "1"), http.StatusForbidden, CodeDenied)
	userDecisionBody := decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, userFinalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "user confirmed",
	}, "1"), http.StatusOK)
	userDecision := requirementData(t, userDecisionBody)
	if userDecision["status"] != AcceptanceResultPassed || userDecision["actual_acceptor"] != h.memberA || userDecision["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Errorf("user final decision = %#v", userDecision)
	}

	userFinal2 := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm_2",
	})
	userFinal2ID := userFinal2["id"].(string)
	userDenyID := testUUID(t, 62)
	h.policies.Add(Policy{
		ID: userDenyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermAcceptanceUserConfirm,
		SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny, Rev: 1,
	})
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, userFinal2ID, map[string]any{"result": AcceptanceResultPassed}, "1"), http.StatusForbidden, CodeDenied)

	if _, derr := h.policies.DeletePolicy(ctx, h.tenantA, decideDenyID, 1); derr != nil {
		t.Fatalf("delete decide deny: %+v", derr)
	}
	stageDecision := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, stageID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "stage accepted",
	}, "1"), http.StatusOK))
	if stageDecision["status"] != AcceptanceResultPassed || stageDecision["decision_source"] != AcceptanceDecisionSourceStage {
		t.Errorf("stage decision after removing decide deny = %#v", stageDecision)
	}
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, userFinal2ID, map[string]any{"result": AcceptanceResultPassed}, "1"), http.StatusForbidden, CodeDenied)
	pending := h.getAcceptance(t, h.memberA, userFinal2ID)
	if pending["status"] != AcceptanceResultPending || pending["kind"] != AcceptanceKindUserFinal {
		t.Errorf("user final pending after deny = %#v", pending)
	}
	finalAfter := h.getAcceptance(t, h.memberA, finalID)
	if finalAfter["status"] != AcceptanceResultPassed {
		t.Errorf("final acceptance changed by user final flow = %#v", finalAfter)
	}

	_, _, err := h.accSvc.resolveUserFinalAssignee(ctx, RequirementRecord{Scope: h.proj1Scope()}, PermAcceptanceUserConfirm)
	if err == nil || err.Code != CodeRoleUnmapped {
		t.Errorf("missing creator user final resolution = %+v, want ROLE_UNMAPPED", err)
	}
	_, _, err = h.accSvc.resolveUserFinalAssignee(ctx, RequirementRecord{Scope: h.proj1Scope(), CreatedBy: h.memberA}, PermAcceptanceUserConfirm)
	if err == nil || err.Code != CodeRoleForbidden {
		t.Errorf("denied creator user final resolution = %+v, want ROLE_FORBIDDEN", err)
	}
}

func TestAcceptanceHTTPAgentCannotConfirmAndHumanValidationConsistent(t *testing.T) {
	h := newAcceptanceHarness(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "stage_check", Name: "Stage check", Kind: AcceptanceKindStage, Assignees: []string{h.memberA}, Criteria: "stage criteria", EvidenceRequired: true},
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Assignees: []string{h.memberA}, Criteria: "final criteria"},
		AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"},
	)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Agent boundary workflow", cfg)
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Agent boundary requirement", nil)
	reqID := req["id"].(string)

	stage := h.createAcceptance(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID}, "key": "stage_check",
	})
	final := h.createAcceptance(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID}, "key": "final_check",
	})
	stageID := stage["id"].(string)
	finalID := final["id"].(string)

	agentID := testUUID(t, 901)
	taskID := testUUID(t, 902)
	agentP := h.addAgent(t, agentID, taskID, h.memberA)
	detailBody := decodeSuccess(t, h.doAsPrincipal(http.MethodGet, APIPrefix+"/acceptances/"+stageID, "", nil, agentP), http.StatusOK)
	if actions := gateActionsFromBody(t, detailBody); len(actions) != 0 {
		t.Errorf("agent allowed_actions = %v, want []", actions)
	}
	for _, id := range []string{stageID, finalID} {
		rec := h.doAsPrincipal(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", jsonBody(map[string]any{
			"result": AcceptanceResultPassed,
			"reason": "agent decision",
		}), writeHeaders(h.nextKey("acc-agent-decide"), "1"), agentP)
		assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	}
	failFast := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, finalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "final accepted before user confirmation",
	}, "1"), http.StatusOK))
	if failFast["status"] != AcceptanceResultPassed {
		t.Fatalf("final acceptance decision = %#v", failFast)
	}
	userFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID}, "key": "user_confirm",
	})
	userFinalID := userFinal["id"].(string)
	finalAgent := h.doAsPrincipal(http.MethodPost, APIPrefix+"/acceptances/"+userFinalID+"/decide", jsonBody(map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "agent user final decision",
	}), writeHeaders(h.nextKey("acc-agent-decide"), "1"), agentP)
	assertError(t, finalAgent, http.StatusForbidden, CodeHumanRequired)

	assertError(t, h.decideAcceptanceRecorder(t, h.leadA, stageID, map[string]any{
		"result": AcceptanceResultPassed,
		"proof":  map[string]any{"type": "text", "ref": "lead-evidence"},
	}, "1"), http.StatusForbidden, CodeDenied)
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, stageID, map[string]any{"result": "bogus"}, "1"), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, stageID, map[string]any{"result": AcceptanceResultReturned}, "1"), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.decideAcceptanceRecorder(t, h.memberA, stageID, map[string]any{"result": AcceptanceResultPassed}, "1"), HTTPStatusUnprocessable, CodeEvidenceRequired)

	foundAgentDenied := false
	for _, aud := range h.audit.Records() {
		if aud.ActorID == agentID && aud.Result == "denied" {
			foundAgentDenied = true
			break
		}
	}
	if !foundAgentDenied {
		t.Errorf("expected denied audit record for agent %s", agentID)
	}

	direct := AcceptanceRecord{
		ID: testUUID(t, 903), Status: AcceptanceResultPending, Kind: AcceptanceKindStage,
		Assignees: []string{h.memberA}, ReturnTo: AcceptanceReturnResubmit,
	}
	if _, err := planAcceptanceDecision(direct, AcceptanceDecisionInput{
		AcceptanceID: direct.ID, ActorID: h.memberA, ActorKind: "agent", Result: AcceptanceResultPassed, Now: time.Now().UTC(),
	}); err == nil || err.Code != CodeHumanRequired {
		t.Errorf("planAcceptanceDecision agent actor = %+v, want HUMAN_REQUIRED", err)
	}
	if _, err := planAcceptanceDecision(direct, AcceptanceDecisionInput{
		AcceptanceID: direct.ID, ActorID: h.leadA, ActorKind: "user", Result: AcceptanceResultPassed, Now: time.Now().UTC(),
	}); err == nil || err.Code != CodeDenied {
		t.Errorf("planAcceptanceDecision non-assignee human = %+v, want DENIED", err)
	}

	h2 := newAcceptanceHarness(t)
	h2.createActiveConfig(t, h2.adminA, h2.proj1Scope(), "workflow", "Agent assignment workflow", acceptanceWorkflowConfig(
		AcceptanceDef{Key: "agent_stage", Name: "Agent stage", Kind: AcceptanceKindStage, Assignees: []string{h2.memberA}, Criteria: "stage criteria"},
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria"},
	))
	req2 := h2.newAcceptanceRequirement(t, h2.memberA, h2.leadA, h2.proj1Scope(), "Agent assignment requirement", nil)
	req2ID := req2["id"].(string)
	assertError(t, h2.createAcceptanceRecorder(t, h2.memberA, map[string]any{
		"scope":     h2.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": req2ID},
		"key":       "agent_stage",
		"assignees": []string{agentID},
	}), HTTPStatusUnprocessable, CodeRoleForbidden)

	req3 := h2.newAcceptanceRequirement(t, h2.memberA, agentID, h2.proj1Scope(), "Agent owner requirement", nil)
	req3ID := req3["id"].(string)
	assertError(t, h2.createAcceptanceRecorder(t, h2.memberA, map[string]any{
		"scope":   h2.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": req3ID},
		"key":     "final_check",
	}), HTTPStatusUnprocessable, CodeRoleForbidden)
}

func TestAcceptanceHTTPListViewsPaginationScopeIsolation(t *testing.T) {
	h := newAcceptanceHarness(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "alpha", Name: "Alpha", Kind: AcceptanceKindStage, Assignees: []string{h.memberA}, Criteria: "alpha criteria"},
		AcceptanceDef{Key: "beta", Name: "Beta", Kind: AcceptanceKindStage, Assignees: []string{h.memberA}, Criteria: "beta criteria"},
	)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "List workflow", cfg)
	req := h.newAcceptanceRequirement(t, h.leadA, h.memberA, h.proj1Scope(), "List views requirement", nil)
	reqID := req["id"].(string)

	alpha := h.createAcceptance(t, h.leadA, map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID}, "key": "alpha",
	})
	beta := h.createAcceptance(t, h.leadA, map[string]any{
		"scope": h.proj1Scope(), "subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID}, "key": "beta",
	})
	alphaID := alpha["id"].(string)
	betaID := beta["id"].(string)

	if items := listItems(t, h.listAcceptances(t, h.memberA, "view=to_me")); len(items) != 2 {
		t.Errorf("to_me for assignee = %d, want 2", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.leadA, "view=to_me")); len(items) != 0 {
		t.Errorf("to_me for non-assignee = %d, want 0", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.leadA, "view=submitted")); len(items) != 2 {
		t.Errorf("submitted for creator = %d, want 2", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "view=submitted")); len(items) != 0 {
		t.Errorf("submitted for non-creator = %d, want 0", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "view=pending")); len(items) != 2 {
		t.Errorf("pending view = %d, want 2", len(items))
	}

	passed := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, alphaID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "alpha accepted",
	}, "1"), http.StatusOK))
	if passed["status"] != AcceptanceResultPassed {
		t.Fatalf("alpha decision = %#v", passed)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "view=pending")); len(items) != 1 || items[0]["id"] != betaID {
		t.Errorf("pending after alpha = %#v", items)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "status=passed")); len(items) != 1 || items[0]["id"] != alphaID {
		t.Errorf("status=passed = %#v", items)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "kind="+AcceptanceKindStage)); len(items) != 2 {
		t.Errorf("kind filter = %d, want 2", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "key=alpha")); len(items) != 1 || items[0]["id"] != alphaID {
		t.Errorf("key filter = %#v", items)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID)); len(items) != 2 {
		t.Errorf("subject_id filter = %d, want 2", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "requirement_id="+reqID)); len(items) != 2 {
		t.Errorf("requirement_id alias filter = %d, want 2", len(items))
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "view=to_me")); len(items) != 1 || items[0]["id"] != betaID {
		t.Errorf("to_me after alpha pass = %#v", items)
	}

	invalidQueries := []string{
		"view=bogus",
		"status=done",
		"kind=bogus",
		"subject_kind=gate",
		"subject_id=not-a-uuid",
		"key=Bad%20Key",
	}
	for _, query := range invalidQueries {
		path := APIPrefix + "/acceptances?" + h.scopeQuery(h.proj1Scope()) + "&" + query
		assertError(t, h.do(http.MethodGet, path, h.memberA, "", nil), http.StatusBadRequest, CodeInvalidField)
	}

	firstPage := h.listAcceptances(t, h.memberA, "limit=1")
	firstItems := listItems(t, firstPage)
	cursor, _ := firstPage["next_cursor"].(string)
	if len(firstItems) != 1 || cursor == "" {
		t.Fatalf("first page = %#v cursor=%q", firstItems, cursor)
	}
	secondPage := h.listAcceptances(t, h.memberA, "limit=1&cursor="+url.QueryEscape(cursor))
	secondItems := listItems(t, secondPage)
	if len(secondItems) != 1 || secondItems[0]["id"] == firstItems[0]["id"] || secondPage["next_cursor"] != "" {
		t.Errorf("second page = %#v next=%v", secondItems, secondPage["next_cursor"])
	}
	seen := map[string]bool{firstItems[0]["id"].(string): true, secondItems[0]["id"].(string): true}
	if !seen[alphaID] || !seen[betaID] {
		t.Errorf("pagination seen = %v, want alpha=%s beta=%s", seen, alphaID, betaID)
	}

	if items := listItems(t, h.listAcceptancesInScope(t, h.memberA, h.proj2Scope(), "")); len(items) != 0 {
		t.Errorf("other project scope list = %#v, want empty", items)
	}
	if items := listItems(t, h.listAcceptancesInScope(t, h.adminB, h.scope(ScopeKindProject, h.tenantB, h.wsB1, h.projB), "")); len(items) != 0 {
		t.Errorf("foreign tenant list = %#v, want empty", items)
	}
	assertError(t, h.getAcceptanceRecorder(t, h.adminB, alphaID), http.StatusNotFound, CodeNotFound)
	if items := listItems(t, h.listAcceptances(t, h.guestA, "")); len(items) != 2 {
		t.Errorf("guest read list = %d, want 2", len(items))
	}
	if strings.TrimSpace(beta["status"].(string)) != AcceptanceResultPending {
		t.Errorf("beta status = %v, want pending", beta["status"])
	}
}
