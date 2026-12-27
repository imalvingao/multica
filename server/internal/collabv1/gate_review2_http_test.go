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

	"github.com/multica-ai/multica/server/internal/middleware"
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

// gateLoaderHookStore fires a deterministic hook after the first GetByID for
// an armed gate, simulating an interleaving between the route resource loader
// (which captures ResourceMeta.Rev) and the write handler's own re-read.
type gateLoaderHookStore struct {
	GateStore
	mu      sync.Mutex
	armedID string
	hook    func()
}

func (s *gateLoaderHookStore) arm(id string, hook func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.armedID = id
	s.hook = hook
}

func (s *gateLoaderHookStore) GetByID(ctx context.Context, id string) (GateRecord, *Error) {
	rec, err := s.GateStore.GetByID(ctx, id)
	if err != nil {
		return rec, err
	}
	s.mu.Lock()
	var hook func()
	if s.armedID != "" && strings.EqualFold(s.armedID, id) {
		hook = s.hook
		s.armedID = ""
		s.hook = nil
	}
	s.mu.Unlock()
	if hook != nil {
		hook()
	}
	return rec, err
}

func newGateHarnessWithLoaderHook(t *testing.T) (*gateHarness, *gateLoaderHookStore) {
	t.Helper()
	base := newReqHarness(t)
	inner := NewMemoryGateStore()
	inner.Requirements = base.reqStore
	h := &gateHarness{reqHarness: base, gates: inner}
	hooked := &gateLoaderHookStore{GateStore: inner}
	h.gateSvc = RegisterGateRoutes(base.rt, GateDeps{
		Gates:        hooked,
		Requirements: base.reqStore,
		Templates:    base.store,
		People:       base.rt.people,
	})
	baseTime := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	tick := 0
	var clockMu sync.Mutex
	h.gateSvc.Now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		tick++
		return baseTime.Add(time.Duration(tick) * time.Second)
	}
	base.reqSvc.Gates = h.gateSvc
	base.handoverSvc.Gates = h.gateSvc
	return h, hooked
}

func (h *gateHarness) submitGateAsAgentWithExecutor(t *testing.T, p *middleware.Principal, requirementID, stage, proofRef string, executor any) *httptest.ResponseRecorder {
	t.Helper()
	payload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": "requirement", "id": requirementID},
		"stage":   stage,
		"proof":   map[string]any{"type": "text", "ref": proofRef},
	}
	if executor != nil {
		payload["actual_executor_user_id"] = executor
	}
	return h.doAsPrincipal(http.MethodPost, APIPrefix+"/gates", jsonBody(payload), writeHeaders(h.nextKey("gate-submit-agent-exec"), ""), p)
}

func memoryGateList(t *testing.T, h *gateHarness, requirementID string) []GateRecord {
	t.Helper()
	list, err := h.gates.List(context.Background(), h.tenantA, h.proj1Scope(), GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: requirementID})
	if err != nil {
		t.Fatalf("list memory gates: %+v", err)
	}
	return list
}

func TestGateReopenConcurrentPauseIfMatchMemory(t *testing.T) {
	t.Run("concurrent pause between loader and handler rejects stale if-match", func(t *testing.T) {
		h, hooked := newGateHarnessWithLoaderHook(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Paused reopen interleaving", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Memory reopen interleaving", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
		})
		round1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "mem-interleaving-proof"})
		round1ID := round1["id"].(string)
		denyID := testUUID(t, 1501)
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
		})
		hooked.arm(round1ID, func() {
			paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, round1ID), http.StatusOK))
			if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
				t.Errorf("interleaved pause = %#v, want paused rev 2", paused)
			}
			if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
				t.Errorf("restore checker policy: %+v", err)
			}
		})

		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-interleave-stale"), "1"))
		assertError(t, rec, http.StatusConflict, CodeRevConflict)
		if gates := memoryGateList(t, h, reqID); len(gates) != 1 {
			t.Errorf("gate rows after stale concurrent-pause reopen = %d, want 1", len(gates))
		}
		events := h.gates.AllEvents()
		if len(events) != 2 || events[0].Type != "gate.submitted" || events[1].Type != "gate.paused" {
			t.Errorf("events after stale concurrent-pause reopen = %+v, want submitted+paused", eventTypes(events))
		}
		if len(h.gates.outbox) != 2 {
			t.Errorf("outbox after stale concurrent-pause reopen = %d, want 2", len(h.gates.outbox))
		}
		if len(h.gates.AllNotices()) != 2 {
			t.Errorf("notices after stale concurrent-pause reopen = %d, want 2", len(h.gates.AllNotices()))
		}
		if audits := auditActionsContaining(h, "gate.reopen"); len(audits) != 0 {
			t.Errorf("stale concurrent-pause reopen emitted audit = %+v", audits)
		}
		pausedRow, err := h.gates.GetByID(context.Background(), round1ID)
		if err != nil || pausedRow.Status != GateStatusPaused || pausedRow.Rev != 2 {
			t.Fatalf("round1 after stale concurrent-pause reopen = status:%s rev:%d err:%+v", pausedRow.Status, pausedRow.Rev, err)
		}

		// Retrying against the now-current paused rev succeeds exactly once.
		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-interleave-current"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		round2ID := round2["id"].(string)
		if round2["round"] != float64(2) || round2["previous_gate_id"] != round1ID || round2["status"] != GateStatusPending {
			t.Fatalf("reopened round2 = %#v", round2)
		}
		if gates := memoryGateList(t, h, reqID); len(gates) != 2 {
			t.Errorf("gate rows after retry = %d, want 2", len(gates))
		}
		events = h.gates.AllEvents()
		if len(events) != 3 || events[2].Type != "gate.resubmitted" {
			t.Errorf("events after retry = %v, want submitted+paused+resubmitted", eventTypes(events))
		}
		if len(h.gates.outbox) != 3 || len(h.gates.AllNotices()) != 4 {
			t.Errorf("outbox/notices after retry = %d/%d, want 3/4", len(h.gates.outbox), len(h.gates.AllNotices()))
		}
		audits := auditActionsContaining(h, "gate.reopen")
		success := 0
		for _, a := range audits {
			if a.Result == "success" {
				success++
				if a.Metadata["reopened_from"] != round1ID || a.Metadata["reopened_by"] != h.memberA {
					t.Errorf("gate.reopen audit metadata = %#v", a.Metadata)
				}
			}
		}
		if success != 1 {
			t.Errorf("successful gate.reopen audits after retry = %d, want 1 (%+v)", success, audits)
		}

		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-interleave-repeat"), "2"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if gates := memoryGateList(t, h, reqID); len(gates) != 2 || len(h.gates.AllEvents()) != 3 || len(h.gates.outbox) != 3 || len(h.gates.AllNotices()) != 4 {
			t.Errorf("repeated stale-rev reopen mutated state: gates=%d events=%d outbox=%d notices=%d", len(gates), len(h.gates.AllEvents()), len(h.gates.outbox), len(h.gates.AllNotices()))
		}
		if r2, err := h.gates.GetByID(context.Background(), round2ID); err != nil || r2.Status != GateStatusPending || r2.Round != 2 {
			t.Errorf("round2 after repeated stale-rev reopen = status:%s round:%d err:%+v", r2.Status, r2.Round, err)
		}
		success = 0
		for _, a := range auditActionsContaining(h, "gate.reopen") {
			if a.Result == "success" {
				success++
			}
		}
		if success != 1 {
			t.Errorf("successful gate.reopen audits after repeated stale-rev reopen = %d, want 1", success)
		}
	})

	t.Run("refresh pause inside reopen rejects stale if-match", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Refresh paused reopen", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Memory refresh pause reopen", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
		})
		round1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "mem-refresh-proof"})
		round1ID := round1["id"].(string)
		denyID := testUUID(t, 1502)
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
		})

		// The reopen request itself observes revoked eligibility and pauses the
		// gate; the handler must reject the now-stale If-Match instead of
		// reopening with the internally refreshed revision.
		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-refresh-stale"), "1"))
		assertError(t, rec, http.StatusConflict, CodeRevConflict)
		if gates := memoryGateList(t, h, reqID); len(gates) != 1 {
			t.Errorf("gate rows after refresh-pause reopen = %d, want 1", len(gates))
		}
		events := h.gates.AllEvents()
		if len(events) != 2 || events[0].Type != "gate.submitted" || events[1].Type != "gate.paused" {
			t.Errorf("events after refresh-pause reopen = %v, want submitted+paused", eventTypes(events))
		}
		if len(h.gates.outbox) != 2 || len(h.gates.AllNotices()) != 2 {
			t.Errorf("outbox/notices after refresh-pause reopen = %d/%d, want 2/2", len(h.gates.outbox), len(h.gates.AllNotices()))
		}
		if audits := auditActionsContaining(h, "gate.reopen"); len(audits) != 0 {
			t.Errorf("refresh-pause stale reopen emitted audit = %+v", audits)
		}
		pausedRow, err := h.gates.GetByID(context.Background(), round1ID)
		if err != nil || pausedRow.Status != GateStatusPaused || pausedRow.Rev != 2 {
			t.Fatalf("round1 after refresh-pause reopen = status:%s rev:%d err:%+v", pausedRow.Status, pausedRow.Rev, err)
		}
		if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
			t.Fatalf("restore checker policy: %+v", err)
		}

		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-refresh-old-rev"), "1"))
		assertError(t, rec, http.StatusConflict, CodeRevConflict)
		if len(memoryGateList(t, h, reqID)) != 1 || len(h.gates.AllEvents()) != 2 || len(h.gates.outbox) != 2 || len(h.gates.AllNotices()) != 2 {
			t.Errorf("old-rev retry after pause mutated state")
		}

		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-refresh-current"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		if round2["round"] != float64(2) || round2["previous_gate_id"] != round1ID || round2["status"] != GateStatusPending {
			t.Fatalf("reopened round2 after refresh pause = %#v", round2)
		}
		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-refresh-repeat"), "2"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if len(memoryGateList(t, h, reqID)) != 2 || len(h.gates.AllEvents()) != 3 || len(h.gates.outbox) != 3 || len(h.gates.AllNotices()) != 4 {
			t.Errorf("repeated reopen after refresh pause mutated state")
		}
		success := 0
		for _, a := range auditActionsContaining(h, "gate.reopen") {
			if a.Result == "success" {
				success++
				if a.Metadata["reopened_from"] != round1ID || a.Metadata["reopened_by"] != h.memberA {
					t.Errorf("refresh gate.reopen audit metadata = %#v", a.Metadata)
				}
			}
		}
		if success != 1 {
			t.Errorf("successful refresh gate.reopen audits = %d, want 1", success)
		}
	})
}

func eventTypes(events []GateEvent) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

func TestGateEmptyExecutorReopenSoDMemory(t *testing.T) {
	t.Run("pure agent empty executor reopen allows sole checker operator to pass", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Empty executor reopen", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Memory empty executor reopen", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.adminA}},
		})
		agentP := h.addAgent(t, testUUID(t, 1601), testUUID(t, 1602), h.memberA)
		round1 := requirementData(t, decodeSuccess(t, h.submitGateAsPrincipal(t, agentP, reqID, "S1", map[string]any{"type": "text", "ref": "mem-empty-agent-proof"}), http.StatusCreated))
		round1ID := round1["id"].(string)
		if round1["submitted_by_kind"] != "agent" || round1["submitted_by_user"] != h.memberA {
			t.Fatalf("pure agent round1 attribution = %#v", round1)
		}
		if _, has := round1["actual_executor_user_id"]; has {
			t.Fatalf("pure agent round1 invented executor: %#v", round1)
		}
		denyID := testUUID(t, 1603)
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
		})
		paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.memberA, round1ID), http.StatusOK))
		if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
			t.Fatalf("paused pure agent round1 = %#v", paused)
		}
		if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
			t.Fatalf("restore checker policy: %+v", err)
		}

		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-empty-reopen"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		round2ID := round2["id"].(string)
		if round2["round"] != float64(2) || round2["previous_gate_id"] != round1ID || round2["status"] != GateStatusPending {
			t.Fatalf("reopened empty-executor round2 = %#v", round2)
		}
		if round2["created_by"] != h.adminA || round2["submitted_by_kind"] != "user" || round2["submitted_by_user"] != h.adminA {
			t.Errorf("empty-executor reopen operator attribution = %#v", round2)
		}
		if _, has := round2["actual_executor_user_id"]; has {
			t.Errorf("reopen invented executor from operator: %#v", round2)
		}
		stored, err := h.gates.GetByID(context.Background(), round2ID)
		if err != nil {
			t.Fatalf("load reopened empty-executor round2: %+v", err)
		}
		if stored.ActualExecutor != "" || stored.CreatedBy != h.adminA || stored.CreatedByKind != "user" || stored.SubmittedByUser != h.adminA {
			t.Errorf("reopened stored attribution = executor:%q created_by:%q kind:%q submitted_by:%q", stored.ActualExecutor, stored.CreatedBy, stored.CreatedByKind, stored.SubmittedByUser)
		}
		success := 0
		for _, a := range auditActionsContaining(h, "gate.reopen") {
			if a.Result == "success" {
				success++
				if a.Metadata["reopened_from"] != round1ID || a.Metadata["reopened_by"] != h.adminA || a.Metadata["actual_executor_user_id"] != "" {
					t.Errorf("empty-executor gate.reopen audit metadata = %#v", a.Metadata)
				}
			}
		}
		if success != 1 {
			t.Errorf("successful gate.reopen audits = %d, want 1", success)
		}

		// adminA is the sole checker and the reopening operator. The preserved
		// executor is empty, so SoD must not treat the operator as executor.
		rec = h.voteGate(t, h.adminA, round2ID, map[string]any{"result": "pass"}, "1")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.adminA {
			t.Fatalf("sole checker operator vote after empty-executor reopen = %#v", passed)
		}
		view := gateViewFromDecision(t, passed)
		if _, has := view["actual_executor_user_id"]; has {
			t.Errorf("operator pass invented executor: %#v", view)
		}
		afterVote, err := h.gates.GetByID(context.Background(), round2ID)
		if err != nil {
			t.Fatalf("load passed round2: %+v", err)
		}
		if afterVote.Status != GateStatusPassed || afterVote.ActualExecutor != "" || len(afterVote.Votes) != 1 {
			t.Fatalf("stored passed round2 = status:%s executor:%q votes:%d", afterVote.Status, afterVote.ActualExecutor, len(afterVote.Votes))
		}
		if afterVote.Votes[0].UserID != h.adminA || afterVote.Votes[0].SODOverride || !afterVote.Votes[0].SeparationOfDuties {
			t.Errorf("operator vote SoD fields = %+v", afterVote.Votes[0])
		}
		events := h.gates.AllEvents()
		if len(events) == 0 || events[len(events)-1].Type != "gate.passed" {
			t.Errorf("events after operator pass = %v, want trailing gate.passed", eventTypes(events))
		}
	})

	t.Run("declared executor preserved and self vote remains denied", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Declared executor reopen", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Memory declared executor reopen", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.memberA, h.leadA}},
		})
		agentP := h.addAgent(t, testUUID(t, 1611), testUUID(t, 1612), h.memberA)
		round1 := requirementData(t, decodeSuccess(t, h.submitGateAsAgentWithExecutor(t, agentP, reqID, "S1", "mem-declared-proof", h.memberA), http.StatusCreated))
		round1ID := round1["id"].(string)
		if round1["actual_executor_user_id"] != h.memberA {
			t.Fatalf("declared executor round1 = %#v", round1)
		}
		denyID := testUUID(t, 1613)
		h.policies.Add(Policy{
			ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
			SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny, Rev: 1,
		})
		paused := requirementData(t, decodeSuccess(t, h.getGate(t, h.memberA, round1ID), http.StatusOK))
		if paused["status"] != GateStatusPaused || paused["rev"] != float64(2) {
			t.Fatalf("paused declared executor round1 = %#v", paused)
		}
		if _, err := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); err != nil {
			t.Fatalf("restore checker policy: %+v", err)
		}
		rec := h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{"actual_executor_user_id": h.adminA}), writeHeaders(h.nextKey("mem-declared-conflict"), "2"))
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		rec = h.do(http.MethodPost, APIPrefix+"/gates/"+round1ID+"/reopen", h.adminA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("mem-declared-reopen"), "2"))
		round2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		round2ID := round2["id"].(string)
		if round2["actual_executor_user_id"] != h.memberA || round2["created_by"] != h.adminA || round2["submitted_by_user"] != h.adminA {
			t.Fatalf("reopened declared executor round2 = %#v", round2)
		}
		eventsBefore := len(h.gates.AllEvents())
		rec = h.voteGate(t, h.memberA, round2ID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if len(h.gates.AllEvents()) != eventsBefore {
			t.Errorf("denied declared executor self-vote emitted events")
		}
		if stored, err := h.gates.GetByID(context.Background(), round2ID); err != nil || len(stored.Votes) != 0 {
			t.Errorf("denied declared executor self-vote persisted votes: %+v err=%+v", stored.Votes, err)
		}
		passed := requirementData(t, decodeSuccess(t, h.voteGate(t, h.leadA, round2ID, map[string]any{"result": "pass"}, "1"), http.StatusOK))
		if passed["status"] != GateStatusPassed || gateViewFromDecision(t, passed)["actual_executor_user_id"] != h.memberA || passed["actual_checker"] != h.leadA {
			t.Fatalf("declared executor independent checker pass = %#v", passed)
		}
	})

	t.Run("manual human submission executor empty and rejection boundaries", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Human executor boundaries", Roles: []string{"tech_manager"}, CountersignMode: GateModeAny, SeparationOfDuties: boolRef(true), ReturnTo: GateReturnCurrent},
		)

		// Empty body executor defaults to the human submitter as actual executor.
		for _, tc := range []struct {
			name     string
			executor any
		}{
			{name: "omitted"},
			{name: "empty_string", executor: ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				reqID := h.createRequirementWithRoles(t, h.memberA, "Human executor boundary "+tc.name, []any{
					map[string]any{"role": "tech_manager", "users": []string{h.memberA, h.leadA}},
				})
				payload := map[string]any{
					"scope":   h.proj1Scope(),
					"subject": map[string]any{"kind": "requirement", "id": reqID},
					"stage":   "S1",
					"proof":   map[string]any{"type": "text", "ref": "mem-human-boundary-proof"},
				}
				if tc.executor != nil {
					payload["actual_executor_user_id"] = tc.executor
				}
				rec := h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("mem-human-boundary-"+tc.name), ""))
				round := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
				roundID := round["id"].(string)
				if round["actual_executor_user_id"] != h.memberA || round["submitted_by_kind"] != "user" || round["created_by"] != h.memberA {
					t.Fatalf("human %s executor attribution = %#v", tc.name, round)
				}
				eventsBefore := len(h.gates.AllEvents())
				rec = h.voteGate(t, h.memberA, roundID, map[string]any{"result": "pass"}, "1")
				assertError(t, rec, http.StatusForbidden, CodeDenied)
				if len(h.gates.AllEvents()) != eventsBefore {
					t.Errorf("human %s self-vote emitted events", tc.name)
				}
				if stored, err := h.gates.GetByID(context.Background(), roundID); err != nil || len(stored.Votes) != 0 {
					t.Errorf("human %s self-vote persisted votes: %+v err=%+v", tc.name, stored.Votes, err)
				}
				passed := requirementData(t, decodeSuccess(t, h.voteGate(t, h.leadA, roundID, map[string]any{"result": "pass"}, "1"), http.StatusOK))
				if passed["status"] != GateStatusPassed || passed["actual_checker"] != h.leadA || gateViewFromDecision(t, passed)["actual_executor_user_id"] != h.memberA {
					t.Fatalf("human %s independent checker pass = %#v", tc.name, passed)
				}
			})
		}

		// Explicit conflicting or malformed human executors remain rejected.
		for _, tc := range []struct {
			name     string
			executor string
		}{
			{name: "conflicting_other_user", executor: h.adminA},
			{name: "malformed_uuid", executor: "not-a-uuid"},
		} {
			t.Run("rejected_"+tc.name, func(t *testing.T) {
				reqID := h.createRequirementWithRoles(t, h.memberA, "Human executor rejected "+tc.name, []any{
					map[string]any{"role": "tech_manager", "users": []string{h.memberA, h.leadA}},
				})
				payload := map[string]any{
					"scope":                   h.proj1Scope(),
					"subject":                 map[string]any{"kind": "requirement", "id": reqID},
					"stage":                   "S1",
					"proof":                   map[string]any{"type": "text", "ref": "mem-human-reject-proof"},
					"actual_executor_user_id": tc.executor,
				}
				eventsBefore := len(h.gates.AllEvents())
				noticesBefore := len(h.gates.AllNotices())
				outboxBefore := len(h.gates.outbox)
				rec := h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("mem-human-reject-"+tc.name), ""))
				e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
				if e.Field != "actual_executor_user_id" {
					t.Errorf("rejected human executor field = %q", e.Field)
				}
				if len(memoryGateList(t, h, reqID)) != 0 || len(h.gates.AllEvents()) != eventsBefore || len(h.gates.AllNotices()) != noticesBefore || len(h.gates.outbox) != outboxBefore {
					t.Errorf("rejected human executor %s mutated state", tc.name)
				}
			})
		}

		// A human submitter who is the only configured checker leaves the SoD
		// satisfiability impossible and is rejected rather than treated as empty.
		reqID := h.createRequirementWithRoles(t, h.memberA, "Human sole checker rejected", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.memberA}},
		})
		eventsBefore := len(h.gates.AllEvents())
		noticesBefore := len(h.gates.AllNotices())
		outboxBefore := len(h.gates.outbox)
		rec := h.submitGate(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "mem-human-sole-proof"})
		e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if !strings.Contains(e.Message, "职责分离") {
			t.Errorf("human sole checker SoD rejection message = %q", e.Message)
		}
		if len(memoryGateList(t, h, reqID)) != 0 || len(h.gates.AllEvents()) != eventsBefore || len(h.gates.AllNotices()) != noticesBefore || len(h.gates.outbox) != outboxBefore {
			t.Errorf("human sole checker rejection mutated state")
		}
	})
}
