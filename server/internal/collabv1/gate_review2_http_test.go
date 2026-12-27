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
)

func handoverGateWorkflowConfig(gates ...GateDef) TemplateConfig {
	cfg := gateWorkflowConfig(gates...)
	cfg.Edges = append(cfg.Edges, EdgeDef{
		From: "draft", To: "closed", Label: "Close with handover",
		RequiredFields:   []string{},
		Defaults:         map[string]any{},
		EditableFields:   []string{"title"},
		HandoverRequired: true,
		ReceiverScope:    &ReceiverScope{Kinds: []string{"user"}, Roles: []string{"owner"}},
	})
	return cfg
}

func TestGateSequentialCycleWithSoDModesMemory(t *testing.T) {
	for _, tc := range []struct {
		name string
		sod  bool
	}{
		{name: "sod_enabled", sod: true},
		{name: "sod_disabled", sod: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newGateHarness(t)
			h.createGateTemplate(t,
				GateDef{Stage: "S1", Name: "Cyclic sequential", Roles: []string{"role_a", "role_b"}, CountersignMode: GateModeSequential, SeparationOfDuties: boolRef(tc.sod), ReturnTo: GateReturnCurrent},
			)
			reqID := h.createRequirementWithRoles(t, h.memberA, "Cyclic sequential requirement "+tc.name, []any{
				map[string]any{"role": "role_a", "users": []string{h.leadA, h.adminA}},
				map[string]any{"role": "role_b", "users": []string{h.adminA, h.leadA}},
			})
			rec := h.submitGate(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "cycle-proof"})
			e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
			if !strings.Contains(e.Message, "sequential") {
				t.Errorf("sequential cycle error = %q", e.Message)
			}
			if n := len(h.gates.AllEvents()); n != 0 {
				t.Errorf("rejected sequential cycle emitted events = %d", n)
			}
			if n := len(h.gates.AllNotices()); n != 0 {
				t.Errorf("rejected sequential cycle emitted notices = %d", n)
			}
			all, err := h.gates.List(context.Background(), h.tenantA, h.proj1Scope(), GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: reqID})
			if err != nil {
				t.Fatalf("list gates after cycle rejection: %+v", err)
			}
			if len(all) != 0 {
				t.Errorf("rejected sequential cycle persisted gates = %d", len(all))
			}
		})
	}

	// Acyclic cross-group sequential lists remain usable when SoD is disabled.
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Acyclic sequential", Roles: []string{"role_a", "role_b"}, CountersignMode: GateModeSequential, SeparationOfDuties: boolRef(false), ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Acyclic sequential requirement", []any{
		map[string]any{"role": "role_a", "users": []string{h.leadA, h.adminA}},
		map[string]any{"role": "role_b", "users": []string{h.adminA, h.memberA}},
	})
	gate := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "acyclic-proof"})
	gateID := gate["id"].(string)
	rec := h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.voteGate(t, h.adminA, gateID, map[string]any{"result": "pass"}, "2")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass", "reason": "explicit override in acyclic sequential gate"}, "3")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed {
		t.Fatalf("acyclic sequential gate = %#v", passed)
	}
}

func TestGateReopenStalePausedRoundMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Paused round binding", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Stale paused reopen requirement", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
	})
	round1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "qa-original-proof"})
	round1ID := round1["id"].(string)
	denyID := testUUID(t, 1201)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
	})
	paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round1ID), http.StatusOK))
	if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
		t.Fatalf("paused round1 = %#v", paused)
	}
	if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
		t.Fatalf("restore checker policy: %+v", err)
	}
	rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-r2"), "2"))
	round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round2ID := round2["id"].(string)
	if round2["round"] != float64(2) || round2["previous_gate_id"] != round1ID || round2["status"] != GateStatusPending {
		t.Fatalf("reopened round2 = %#v", round2)
	}
	rec = h.voteGate(t, h.leadA, round2ID, map[string]any{"result": "return", "reason": "rework required"}, "1")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned {
		t.Fatalf("round2 return = %#v", returned)
	}
	eventsBefore := len(h.gates.AllEvents())
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-stale"), "2"))
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "latest") && !strings.Contains(e.Message, "paused") {
		t.Errorf("stale reopen error = %q", e.Message)
	}
	if n := len(h.gates.AllEvents()); n != eventsBefore {
		t.Errorf("stale reopen emitted events: before=%d after=%d", eventsBefore, n)
	}
	all, err := h.gates.List(context.Background(), h.tenantA, h.proj1Scope(), GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: reqID})
	if err != nil {
		t.Fatalf("list gates after stale reopen: %+v", err)
	}
	if len(all) != 2 {
		t.Errorf("gate rows after stale reopen = %d, want 2", len(all))
	}
	old := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round1ID), http.StatusOK))
	if old["status"] != GateStatusPaused || old["round"] != float64(1) || old["proof"].(map[string]any)["ref"] != "qa-original-proof" {
		t.Errorf("old paused round after stale reopen = %#v", old)
	}
	if r2 := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round2ID), http.StatusOK)); r2["status"] != GateStatusReturned {
		t.Errorf("latest round after stale reopen = %#v", r2)
	}
	audits := auditActionsContaining(h, "gate.reopen")
	if len(audits) != 1 || audits[0].Result != "success" || audits[0].Metadata["reopened_from"] != round1ID {
		t.Errorf("gate.reopen audits = %+v", audits)
	}
}

func TestGateReopenAgainPausedAndConcurrentMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Paused round again", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Concurrent reopen requirement", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
	})
	round1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "round1-proof"})
	round1ID := round1["id"].(string)
	denyID := testUUID(t, 1202)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
	})
	paused1 := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round1ID), http.StatusOK))
	if paused1["status"] != GateStatusPaused || paused1["rev"] != float64(2) {
		t.Fatalf("round1 pause = %#v", paused1)
	}
	if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
		t.Fatalf("restore checker policy: %+v", err)
	}
	rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-r2"), "2"))
	round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round2ID := round2["id"].(string)
	// Pause the new latest round, restore eligibility, then race two explicit
	// reopen requests bound to the same paused revision.
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
	})
	paused2 := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round2ID), http.StatusOK))
	if paused2["status"] != GateStatusPaused || paused2["rev"] != float64(2) {
		t.Fatalf("round2 pause = %#v", paused2)
	}
	if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
		t.Fatalf("restore checker policy: %+v", err)
	}
	h.audit.Reset()
	eventsBefore := len(h.gates.AllEvents())
	path := APIPrefix + "/gates/" + round2ID + "/reopen"
	headersA := writeHeaders(h.nextKey("reopen-race-a"), "2")
	headersB := writeHeaders(h.nextKey("reopen-race-b"), "2")
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for _, headers := range []map[string]string{headersA, headersB} {
		hdrs := headers
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- h.do(http.MethodPost, path, h.adminA, jsonBody(map[string]any{}), hdrs)
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	created, rejected := 0, 0
	for rec := range results {
		switch rec.Code {
		case http.StatusCreated:
			created++
			data := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
			if data["round"] != float64(3) || data["previous_gate_id"] != round2ID {
				t.Errorf("concurrent reopen winner = %#v", data)
			}
		case http.StatusUnprocessableEntity, http.StatusConflict:
			rejected++
			var e Error
			if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
				t.Errorf("concurrent reopen error body = %s", rec.Body.String())
			}
		default:
			t.Errorf("concurrent reopen status = %d body=%s", rec.Code, rec.Body.String())
		}
	}
	if created != 1 || rejected != 1 {
		t.Fatalf("concurrent reopen outcomes = created:%d rejected:%d", created, rejected)
	}
	if got := len(h.gates.AllEvents()) - eventsBefore; got != 1 {
		t.Errorf("concurrent reopen emitted %d events, want 1", got)
	}
	all, err := h.gates.List(context.Background(), h.tenantA, h.proj1Scope(), GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: reqID})
	if err != nil {
		t.Fatalf("list gates after concurrent reopen: %+v", err)
	}
	round3 := 0
	for _, g := range all {
		if g.Round == 3 {
			round3++
			if g.PreviousGateID != round2ID {
				t.Errorf("round3 previous = %q, want %q", g.PreviousGateID, round2ID)
			}
		}
	}
	if round3 != 1 {
		t.Errorf("round3 rows after concurrent reopen = %d, want 1", round3)
	}
	audits := auditActionsContaining(h, "gate.reopen")
	success := 0
	for _, a := range audits {
		if a.Result == "success" {
			success++
			if a.Metadata["reopened_from"] != round2ID {
				t.Errorf("successful audit reopened_from = %#v, want %q", a.Metadata["reopened_from"], round2ID)
			}
		}
	}
	if success != 1 {
		t.Errorf("successful gate.reopen audits = %d, want 1 (all=%+v)", success, audits)
	}
}

func TestGateReopenPreservesAgentExecutorMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Agent executor reopen", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Agent executor reopen requirement", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.memberA, h.leadA}},
	})
	agentP := h.addAgent(t, testUUID(t, 1204), testUUID(t, 1205), h.memberA)
	payload := map[string]any{
		"scope":                   h.proj1Scope(),
		"subject":                 map[string]any{"kind": "requirement", "id": reqID},
		"stage":                   "S1",
		"proof":                   map[string]any{"type": "text", "ref": "agent-delivery"},
		"actual_executor_user_id": h.memberA,
	}
	rec := h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("agent-exec-submit"), ""), agentP)
	round1 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round1ID := round1["id"].(string)
	if round1["actual_executor_user_id"] != h.memberA || round1["submitted_by_user"] != h.memberA {
		t.Fatalf("agent submitted gate = %#v", round1)
	}
	denyID := testUUID(t, 1203)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny, Rev: 1,
	})
	paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.memberA, round1ID), http.StatusOK))
	if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
		t.Fatalf("paused agent gate = %#v", paused)
	}
	if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
		t.Fatalf("restore leadA policy: %+v", err)
	}
	// A reopen actor cannot replace the original actual executor.
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{"actual_executor_user_id": h.adminA}), writeHeaders(h.nextKey("reopen-conflict-exec"), "2"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-preserve-exec"), "2"))
	round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	round2ID := round2["id"].(string)
	if round2["actual_executor_user_id"] != h.memberA || round2["created_by"] != h.adminA || round2["status"] != GateStatusPending {
		t.Fatalf("reopened agent gate = %#v", round2)
	}
	audits := auditActionsContaining(h, "gate.reopen")
	successAudits := 0
	for _, a := range audits {
		if a.Result == "success" {
			successAudits++
			if a.Metadata["reopened_from"] != round1ID || a.Metadata["reopened_by"] != h.adminA || a.Metadata["actual_executor_user_id"] != h.memberA {
				t.Errorf("gate.reopen audit metadata = %#v", a.Metadata)
			}
		}
	}
	if successAudits != 1 {
		t.Errorf("successful gate.reopen audits = %d, want 1", successAudits)
	}
	eventsBefore := len(h.gates.AllEvents())
	rec = h.voteGate(t, h.memberA, round2ID, map[string]any{"result": "pass"}, "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if n := len(h.gates.AllEvents()); n != eventsBefore {
		t.Errorf("blocked executor self-vote emitted events: before=%d after=%d", eventsBefore, n)
	}
	if votes, err := h.gates.GetByID(context.Background(), round2ID); err != nil || len(votes.Votes) != 0 {
		t.Errorf("blocked executor self-vote persisted votes: rec=%+v err=%+v", votes, err)
	}
	rec = h.voteGate(t, h.leadA, round2ID, map[string]any{"result": "pass"}, "1")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed {
		t.Fatalf("independent checker vote = %#v", passed)
	}
	view := gateViewFromDecision(t, passed)
	if view["actual_executor_user_id"] != h.memberA {
		t.Errorf("passed view executor = %#v, want %s", view["actual_executor_user_id"], h.memberA)
	}
}

func TestGateConcurrentHandoverAndGateExclusionMemory(t *testing.T) {
	h := newGateHarness(t)
	cfg := handoverGateWorkflowConfig(
		GateDef{Stage: "S1", Name: "Stage one", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate handover race workflow", cfg)
	roles := []any{
		map[string]any{"role": "owner", "users": []string{h.memberA}},
		map[string]any{"role": "pm", "users": []string{h.leadA}},
	}
	newReq := func(i int) string {
		return h.createRequirementWithRoles(t, h.memberA, fmt.Sprintf("Gate handover race %d", i), roles)
	}
	gatePayload := func(reqID string) string {
		return jsonBody(map[string]any{
			"scope":   h.proj1Scope(),
			"subject": map[string]any{"kind": "requirement", "id": reqID},
			"stage":   "S1",
			"proof":   map[string]any{"type": "text", "ref": "race-proof"},
		})
	}
	handoverPayload := func(reqID string) string {
		return jsonBody(map[string]any{
			"scope":     h.proj1Scope(),
			"subject":   map[string]any{"kind": "requirement", "id": reqID},
			"to_state":  "closed",
			"receivers": []any{map[string]any{"kind": "user", "id": h.memberA}},
		})
	}
	gateCount := func(reqID string) int {
		list, err := h.gates.List(context.Background(), h.tenantA, h.proj1Scope(), GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: reqID})
		if err != nil {
			t.Fatalf("list gates: %+v", err)
		}
		return len(list)
	}

	runRace := func(label string, gateReq func(reqID, key string) *httptest.ResponseRecorder, other func(reqID, key string) *httptest.ResponseRecorder) (winner string, gateRec, otherRec *httptest.ResponseRecorder) {
		reqID := newReq(0)
		gateKey := h.nextKey("race-gate-" + label)
		otherKey := h.nextKey("race-other-" + label)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		var gateOut, otherOut *httptest.ResponseRecorder
		go func() {
			defer wg.Done()
			<-start
			gateOut = gateReq(reqID, gateKey)
		}()
		go func() {
			defer wg.Done()
			<-start
			otherOut = other(reqID, otherKey)
		}()
		close(start)
		wg.Wait()
		switch {
		case gateOut.Code == http.StatusCreated && otherOut.Code == http.StatusConflict:
			return "gate", gateOut, otherOut
		case otherOut.Code == http.StatusCreated || otherOut.Code == http.StatusOK:
			if gateOut.Code != http.StatusConflict {
				t.Fatalf("%s: handover won but gate status=%d body=%s", label, gateOut.Code, gateOut.Body.String())
			}
			return "handover", gateOut, otherOut
		default:
			t.Fatalf("%s: unexpected race outcome gate=%d/%s other=%d/%s", label, gateOut.Code, gateOut.Body.String(), otherOut.Code, otherOut.Body.String())
			return "", nil, nil
		}
	}

	for i := 0; i < 6; i++ {
		reqID := newReq(100 + i)
		gateKey := h.nextKey(fmt.Sprintf("race-direct-gate-%d", i))
		otherKey := h.nextKey(fmt.Sprintf("race-direct-other-%d", i))
		start := make(chan struct{})
		var wg sync.WaitGroup
		var gateOut, handoverOut *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
		}()
		go func() {
			defer wg.Done()
			<-start
			handoverOut = h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, handoverPayload(reqID), writeHeaders(otherKey, ""))
		}()
		close(start)
		wg.Wait()
		reqRec, getErr := h.reqStore.GetByID(context.Background(), reqID)
		if getErr != nil {
			t.Fatalf("get race requirement: %+v", getErr)
		}
		switch {
		case gateOut.Code == http.StatusCreated && handoverOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, handoverOut)
			if e.Code != CodeGatePending {
				t.Errorf("direct race iter %d handover error = %+v, want GATE_PENDING", i, e)
			}
			if gateCount(reqID) != 1 || reqRec.HandoverLockID != "" || reqRec.Archived() {
				t.Errorf("direct race iter %d gate-won state: gates=%d lock=%q archived=%v", i, gateCount(reqID), reqRec.HandoverLockID, reqRec.Archived())
			}
		case handoverOut.Code == http.StatusCreated && gateOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, gateOut)
			if e.Code != CodeHandoverLocked {
				t.Errorf("direct race iter %d gate error = %+v, want HANDOVER_LOCKED", i, e)
			}
			if gateCount(reqID) != 0 || reqRec.HandoverLockID == "" || reqRec.State != "draft" {
				t.Errorf("direct race iter %d handover-won state: gates=%d lock=%q state=%q", i, gateCount(reqID), reqRec.HandoverLockID, reqRec.State)
			}
		default:
			t.Fatalf("direct race iter %d unexpected outcome gate=%d/%s handover=%d/%s", i, gateOut.Code, gateOut.Body.String(), handoverOut.Code, handoverOut.Body.String())
		}
	}

	_ = runRace
	// Concurrent transition with receivers vs gate open.
	for i := 0; i < 4; i++ {
		reqID := newReq(200 + i)
		gateKey := h.nextKey(fmt.Sprintf("race-transition-gate-%d", i))
		otherKey := h.nextKey(fmt.Sprintf("race-transition-other-%d", i))
		body := jsonBody(map[string]any{
			"to":        "closed",
			"comment":   "close with handover",
			"receivers": []any{map[string]any{"kind": "user", "id": h.memberA}},
		})
		start := make(chan struct{})
		var wg sync.WaitGroup
		var gateOut, transitionOut *httptest.ResponseRecorder
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
		}()
		go func() {
			defer wg.Done()
			<-start
			transitionOut = h.do(http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, body, writeHeaders(otherKey, "1"))
		}()
		close(start)
		wg.Wait()
		reqRec, getErr := h.reqStore.GetByID(context.Background(), reqID)
		if getErr != nil {
			t.Fatalf("get transition race requirement: %+v", getErr)
		}
		switch {
		case gateOut.Code == http.StatusCreated && transitionOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, transitionOut)
			if e.Code != CodeGatePending {
				t.Errorf("transition race iter %d transition error = %+v, want GATE_PENDING", i, e)
			}
			if gateCount(reqID) != 1 || reqRec.HandoverLockID != "" || reqRec.State != "draft" {
				t.Errorf("transition race iter %d gate-won state: gates=%d lock=%q state=%q", i, gateCount(reqID), reqRec.HandoverLockID, reqRec.State)
			}
		case transitionOut.Code == http.StatusOK && gateOut.Code == http.StatusConflict:
			e := decodeErrorBody(t, gateOut)
			if e.Code != CodeHandoverLocked {
				t.Errorf("transition race iter %d gate error = %+v, want HANDOVER_LOCKED", i, e)
			}
			if gateCount(reqID) != 0 || reqRec.HandoverLockID == "" || reqRec.State != "draft" {
				t.Errorf("transition race iter %d handover-won state: gates=%d lock=%q state=%q", i, gateCount(reqID), reqRec.HandoverLockID, reqRec.State)
			}
		default:
			t.Fatalf("transition race iter %d unexpected outcome gate=%d/%s transition=%d/%s", i, gateOut.Code, gateOut.Body.String(), transitionOut.Code, transitionOut.Body.String())
		}
	}

	// Final acceptance vs gate open: the in-flight handover already owns the
	// requirement lock, and acceptance completes without leaving a gate behind.
	reqID := newReq(300)
	rec := h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, handoverPayload(reqID), writeHeaders(h.nextKey("final-accept-handover"), ""))
	hid := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	gateKey := h.nextKey("final-accept-gate")
	acceptKey := h.nextKey("final-accept-decide")
	start := make(chan struct{})
	var wg sync.WaitGroup
	var gateOut, acceptOut *httptest.ResponseRecorder
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		gateOut = h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, gatePayload(reqID), writeHeaders(gateKey, ""))
	}()
	go func() {
		defer wg.Done()
		<-start
		acceptOut = h.do(http.MethodPost, APIPrefix+"/handovers/"+hid+"/decide", h.memberA, `{"action":"accept"}`, writeHeaders(acceptKey, "1"))
	}()
	close(start)
	wg.Wait()
	if acceptOut.Code != http.StatusOK {
		t.Fatalf("final accept status = %d body=%s", acceptOut.Code, acceptOut.Body.String())
	}
	switch gateOut.Code {
	case http.StatusConflict:
		e := decodeErrorBody(t, gateOut)
		if e.Code != CodeHandoverLocked {
			t.Errorf("final accept race gate error = %+v, want HANDOVER_LOCKED", e)
		}
	case http.StatusUnprocessableEntity:
		e := decodeErrorBody(t, gateOut)
		if e.Code != CodeInvalidEdge {
			t.Errorf("final accept race gate error = %+v, want INVALID_EDGE after closed", e)
		}
	default:
		t.Fatalf("final accept race gate status = %d body=%s", gateOut.Code, gateOut.Body.String())
	}
	finalReq := requirementData(t, decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID, h.memberA, "", nil), http.StatusOK))
	if finalReq["state"] != "closed" || finalReq["handover_locked"] != false {
		t.Errorf("final accepted requirement = %#v", finalReq)
	}
	if gateCount(reqID) != 0 {
		t.Errorf("final accept left gates = %d", gateCount(reqID))
	}
}

func TestGateSequentialCycleDirectHelper(t *testing.T) {
	// Unit-level assertion on the shared satisfiability helper for the exact
	// QA counterexample independent of HTTP setup.
	cfg := GateConfigSnapshot{
		Stage: "S1", Enabled: true, Roles: []string{"role_a", "role_b"},
		CountersignMode: GateModeSequential, SeparationOfDuties: false,
		StageOrder: []string{"S1"},
	}
	roster := GateRoster{Roles: []GateRosterRole{
		{Role: "role_a", Users: []string{"user-x", "user-y"}, Mode: GateModeSequential},
		{Role: "role_b", Users: []string{"user-y", "user-x"}, Mode: GateModeSequential},
	}, Users: []string{"user-x", "user-y"}}
	if err := gateRosterSatisfiable(cfg, roster, "executor-z"); err == nil || err.Code != CodeInvalidEdge {
		t.Fatalf("SoD disabled sequential cycle error = %+v, want INVALID_EDGE", err)
	}
	cfg.SeparationOfDuties = true
	if err := gateRosterSatisfiable(cfg, roster, "executor-z"); err == nil || err.Code != CodeInvalidEdge {
		t.Fatalf("SoD enabled sequential cycle error = %+v, want INVALID_EDGE", err)
	}
}

func TestGateReopenExecutorPreservationTable(t *testing.T) {
	member := "11111111-1111-4111-8111-11111111111a"
	admin := "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct {
		name           string
		previousActual string
		raw            string
		want           string
		wantErr        bool
	}{
		{name: "empty previous and empty raw stay empty", previousActual: "", raw: "", want: ""},
		{name: "empty previous rejects new executor", previousActual: "", raw: admin, wantErr: true},
		{name: "executor preserved when omitted", previousActual: member, raw: "", want: member},
		{name: "same executor accepted", previousActual: member, raw: member, want: member},
		{name: "different executor rejected", previousActual: member, raw: admin, wantErr: true},
		{name: "uppercase executor rejected", previousActual: member, raw: strings.ToUpper(member), wantErr: true},
		{name: "invalid executor rejected", previousActual: member, raw: "not-a-uuid", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := gateReopenExecutor(tc.previousActual, tc.raw)
			if tc.wantErr {
				if err == nil || err.Code != CodeInvalidField {
					t.Fatalf("gateReopenExecutor(%q, %q) error = %+v, want INVALID_FIELD", tc.previousActual, tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("gateReopenExecutor(%q, %q) unexpected error = %+v", tc.previousActual, tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("gateReopenExecutor(%q, %q) = %q, want %q", tc.previousActual, tc.raw, got, tc.want)
			}
		})
	}
}
