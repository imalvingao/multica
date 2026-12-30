package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestGateRoleGroupSequentialAndAnyCountersignMemory(t *testing.T) {
	t.Run("sequential applies within each role group with cross-role duplicate member", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Joint sequential confirmation", Roles: []string{"tech_manager", "developer"}, CountersignMode: GateModeSequential, ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Sequential role-group requirement", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
			map[string]any{"role": "developer", "users": []string{h.memberA, h.leadA}},
		})
		agentID := testUUID(t, 941)
		taskID := testUUID(t, 942)
		agentP := h.addAgent(t, agentID, taskID, h.memberA)
		// A pure agent submission has no recorded human executor, so all
		// authorized human members of both sequential groups are eligible.
		rec := h.submitGateAsPrincipal(t, agentP, reqID, "S1", map[string]any{"type": "text", "ref": "joint-delivery"})
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		gateID := created["id"].(string)
		roster, _ := created["roster"].([]any)
		if len(roster) != 2 {
			t.Fatalf("roster role groups = %#v", roster)
		}
		first, _ := roster[0].(map[string]any)
		second, _ := roster[1].(map[string]any)
		if first["role"] != "tech_manager" || second["role"] != "developer" || fmt.Sprint(first["users"]) != fmt.Sprint([]any{h.leadA, h.adminA}) || fmt.Sprint(second["users"]) != fmt.Sprint([]any{h.memberA, h.leadA}) {
			t.Errorf("frozen role groups = %#v / %#v", first, second)
		}
		if checkers, _ := created["checkers"].([]any); len(checkers) != 3 {
			t.Errorf("checkers union (deduped) = %#v", checkers)
		}

		// tech_manager next is leadA, developer next is memberA: adminA (tech
		// second) and leadA (developer second) are both out of order.
		rec = h.voteGate(t, h.adminA, gateID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "1")
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "1")
		partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial["status"] != GateStatusPartiallyPassed {
			t.Fatalf("memberA first sequential vote = %#v", partial)
		}
		// leadA is now next in both groups and counts for both.
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "2")
		partial2 := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial2["status"] != GateStatusPartiallyPassed {
			t.Fatalf("leadA joint sequential vote = %#v", partial2)
		}
		rec = h.voteGate(t, h.adminA, gateID, map[string]any{"result": "pass"}, "3")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed {
			t.Fatalf("sequential passed = %#v", passed)
		}
		gateView := gateViewFromDecision(t, passed)
		votes, _ := gateView["votes"].([]any)
		if len(votes) != 3 {
			t.Fatalf("sequential votes = %#v", votes)
		}
		roleByUser := map[string]string{}
		for _, raw := range votes {
			v, _ := raw.(map[string]any)
			roleByUser[v["actual_checker"].(string)] = v["role"].(string)
		}
		if roleByUser[h.memberA] != "developer" || roleByUser[h.adminA] != "tech_manager" || !strings.Contains(roleByUser[h.leadA], "tech_manager") || !strings.Contains(roleByUser[h.leadA], "developer") {
			t.Errorf("vote roles = %#v", roleByUser)
		}
	})

	t.Run("any applies within each role group and one role cannot pass the gate", func(t *testing.T) {
		h := newGateHarness(t)
		h.createGateTemplate(t,
			GateDef{Stage: "S1", Name: "Joint any confirmation", Roles: []string{"tech_manager", "developer"}, CountersignMode: GateModeAny, ReturnTo: GateReturnCurrent},
		)
		reqID := h.createRequirementWithRoles(t, h.memberA, "Any role-group requirement", []any{
			map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
			map[string]any{"role": "developer", "users": []string{h.memberA}},
		})
		agentP := h.addAgent(t, testUUID(t, 951), testUUID(t, 952), h.memberA)
		rec := h.submitGateAsPrincipal(t, agentP, reqID, "S1", map[string]any{"type": "text", "ref": "joint-any"})
		created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		gateID := created["id"].(string)

		rec = h.voteGate(t, h.adminA, gateID, map[string]any{"result": "pass"}, "1")
		partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial["status"] != GateStatusPartiallyPassed {
			t.Fatalf("tech_manager alone passed gate: %#v", partial)
		}
		// A second any-member of the same tech_manager group does not satisfy
		// the developer group either.
		rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "2")
		partial2 := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if partial2["status"] != GateStatusPartiallyPassed {
			t.Fatalf("tech_manager group alone satisfied whole gate: %#v", partial2)
		}
		rec = h.voteGate(t, h.memberA, gateID, map[string]any{"result": "pass"}, "3")
		passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if passed["status"] != GateStatusPassed {
			t.Fatalf("developer pass did not complete gate: %#v", passed)
		}
	})
}

func TestGateExemptionEvidenceBranchesAndGuardMemory(t *testing.T) {
	// evidence_required=true + allow_exempt=true: missing proof is rejected
	// before exemption; proof creates a system-generated exempt record that
	// satisfies EX-16 close/archive.
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Waivable evidence check", Roles: []string{"product_manager"}, AllowExempt: true, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
	)
	reqID, rev := h.createApprovedRequirement(t, h.memberA, "Evidence before exemption", []any{
		map[string]any{"role": "product_manager", "users": []string{h.leadA}},
	})
	rec := h.submitGate(t, h.memberA, reqID, "S1", nil)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
	if len(h.gates.AllEvents()) != 0 {
		t.Fatalf("evidence rejection emitted events: %+v", h.gates.AllEvents())
	}
	rec = h.submitGate(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "evidence-present"})
	exempt := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if exempt["status"] != GateStatusExempt || exempt["basis"] != GateExemptBasisTemplate || exempt["decided_by"] != nil || exempt["decided_at"] != nil {
		t.Fatalf("exempt gate = %#v", exempt)
	}
	reqAfter := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("exempt-archive"), fmt.Sprintf("%d", int64(reqAfter["rev"].(float64)))))
	decodeSuccess(t, rec, http.StatusOK)
	_ = rev

	// evidence_required=false: exemption needs no proof and carries no proof.
	h2 := newGateHarness(t)
	h2.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "No-evidence waivable check", Roles: []string{"product_manager"}, AllowExempt: true, ReturnTo: GateReturnCurrent},
	)
	req2, _ := h2.createApprovedRequirement(t, h2.memberA, "No proof exemption", []any{
		map[string]any{"role": "product_manager", "users": []string{h2.leadA}},
	})
	rec = h2.submitGate(t, h2.memberA, req2, "S2", nil)
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h2.submitGate(t, h2.memberA, req2, "S1", nil)
	exempt2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if exempt2["status"] != GateStatusExempt || exempt2["source"] != GateSourceExempt || exempt2["exempt"] != true || exempt2["basis"] != GateExemptBasisTemplate {
		t.Fatalf("no-evidence exempt gate = %#v", exempt2)
	}
	if _, hasProof := exempt2["proof"]; hasProof {
		t.Errorf("exempt gate without proof carried proof: %#v", exempt2["proof"])
	}
	if _, hasDecidedBy := exempt2["decided_by"]; hasDecidedBy {
		t.Errorf("no-evidence exempt gate carried decided_by: %#v", exempt2["decided_by"])
	}
	events := h2.gates.AllEvents()
	if len(events) != 1 || events[0].Type != "gate.exempted" || events[0].Payload["basis"] != GateExemptBasisTemplate || events[0].Payload["exempt"] != true {
		t.Errorf("no-evidence exempt events = %+v", events)
	}
	if len(h2.gates.AllNotices()) != 0 {
		t.Errorf("no-evidence exempt gate emitted notices: %+v", h2.gates.AllNotices())
	}
}

func TestGateReturnPreviousSupersedesChainMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Stage one", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Stage two", Roles: []string{"architect"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S3", Name: "Stage three", Roles: []string{"developer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnPrevious},
	)
	reqID, _ := h.createApprovedRequirement(t, h.memberA, "Return previous chain", []any{
		map[string]any{"role": "pm", "users": []string{h.leadA}},
		map[string]any{"role": "architect", "users": []string{h.leadA}},
		map[string]any{"role": "developer", "users": []string{h.adminA}},
	})
	// S1 pass.
	s1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "s1-r1"})
	rec := h.voteGate(t, h.leadA, s1["id"].(string), map[string]any{"result": "pass", "reason": "s1 ok"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	// S2 pass with an opinion that must remain visible as immutable history.
	s2 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "s2-r1"})
	s2ID := s2["id"].(string)
	rec = h.voteGate(t, h.leadA, s2ID, map[string]any{"result": "pass", "reason": "s2 first approval"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	// S3 returns to S2, superseding S2's passed round while S1 stays passed.
	s3 := h.submitGateOK(t, h.memberA, reqID, "S3", map[string]any{"type": "text", "ref": "s3-r1"})
	s3ID := s3["id"].(string)
	rec = h.voteGate(t, h.adminA, s3ID, map[string]any{"result": "return", "reason": "stage3 rework to stage2", "return_to": "previous"}, "1")
	returned := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if returned["status"] != GateStatusReturned || returned["returned_stage"] != "S2" || returned["next_executable_stage"] != "S2" {
		t.Fatalf("S3 returned = %#v", returned)
	}
	if got, _ := returned["superseded_gate_ids"].([]any); len(got) != 1 || got[0] != s2ID {
		t.Errorf("superseded gate ids = %#v, want [%s]", returned["superseded_gate_ids"], s2ID)
	}
	s1Now := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s1["id"].(string)), http.StatusOK))
	if s1Now["status"] != GateStatusPassed {
		t.Errorf("S1 should remain effective passed: %#v", s1Now)
	}
	// S2 is now superseded; its vote/opinion stays queryable and immutable.
	s2Old := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s2ID), http.StatusOK))
	if s2Old["status"] != GateStatusSuperseded || len(s2Old["votes"].([]any)) != 1 {
		t.Fatalf("old S2 after supersede = %#v", s2Old)
	}
	oldVote := s2Old["votes"].([]any)[0].(map[string]any)
	if oldVote["reason"] != "s2 first approval" || oldVote["round"] != float64(1) {
		t.Errorf("old S2 vote = %#v", oldVote)
	}
	s3Old := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s3ID), http.StatusOK))
	if s3Old["status"] != GateStatusReturned || s3Old["outcome_reason"] != "stage3 rework to stage2" || len(s3Old["votes"].([]any)) != 1 {
		t.Errorf("old S3 history = %#v", s3Old)
	}
	// Successor S3 is blocked until S2 is re-passed; archive is blocked by
	// the superseded/returned effective rounds.
	rec = h.submitGate(t, h.memberA, reqID, "S3", map[string]any{"type": "text", "ref": "s3-too-early"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	reqNow := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("chain-archive-blocked"), fmt.Sprintf("%d", int64(reqNow["rev"].(float64)))))
	assertError(t, rec, http.StatusConflict, CodeGatePending)

	// S2 round 2 passes, then S3 round 2 passes; history stays intact.
	s2r2 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "s2-r2"})
	if s2r2["round"] != float64(2) || s2r2["previous_gate_id"] != s2ID {
		t.Fatalf("S2 round2 = %#v", s2r2)
	}
	rec = h.voteGate(t, h.leadA, s2r2["id"].(string), map[string]any{"result": "pass", "reason": "s2 rechecked"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	s3r2 := h.submitGateOK(t, h.memberA, reqID, "S3", map[string]any{"type": "text", "ref": "s3-r2"})
	if s3r2["round"] != float64(2) || s3r2["previous_gate_id"] != s3ID {
		t.Fatalf("S3 round2 = %#v", s3r2)
	}
	rec = h.voteGate(t, h.adminA, s3r2["id"].(string), map[string]any{"result": "pass", "reason": "s3 rechecked"}, "1")
	s3Passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if s3Passed["status"] != GateStatusPassed || s3Passed["next_executable_stage"] != "" {
		t.Fatalf("S3 round2 passed = %#v", s3Passed)
	}
	// Old rounds remain immutable after the new rounds passed.
	s2OldAgain := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s2ID), http.StatusOK))
	if s2OldAgain["status"] != GateStatusSuperseded || len(s2OldAgain["votes"].([]any)) != 1 {
		t.Errorf("old S2 mutated after rework: %#v", s2OldAgain)
	}
	s3OldAgain := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, s3ID), http.StatusOK))
	if s3OldAgain["status"] != GateStatusReturned || len(s3OldAgain["votes"].([]any)) != 1 {
		t.Errorf("old S3 mutated after rework: %#v", s3OldAgain)
	}
	// All required stages now have effective passed rounds, so archive works.
	reqNow = requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("chain-archive-ok"), fmt.Sprintf("%d", int64(reqNow["rev"].(float64)))))
	decodeSuccess(t, rec, http.StatusOK)
}

func closeableGateWorkflowConfig(gates ...GateDef) TemplateConfig {
	cfg := gateWorkflowConfig(gates...)
	cfg.States = []StateDef{
		{Code: "draft", Name: "Draft", Initial: true, EditableFields: []string{"title", "goal", "owner", "priority", "scope", "expected_at"}, VisibleFields: []string{"title", "goal", "owner", "priority", "scope", "expected_at"}},
		{Code: "reviewing", Name: "Reviewing", EditableFields: []string{"title", "scope"}, VisibleFields: []string{"title", "goal", "scope", "expected_at"}},
		{Code: "approved", Name: "Approved", EditableFields: []string{"title"}, VisibleFields: []string{"title", "scope", "priority"}},
		{Code: "baselined", Name: "Baselined", BaselineConfirmed: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}},
		{Code: "closed", Name: "Closed", Terminal: true, EditableFields: []string{}, VisibleFields: []string{"title"}},
	}
	cfg.Edges = []EdgeDef{
		{
			From: "draft", To: "reviewing", Label: "Start review",
			RequiredFields: []string{"owner", "goal"},
			Defaults:       map[string]any{"scope": "default scope"},
			EditableFields: []string{"title", "owner", "goal", "priority", "scope", "expected_at"},
		},
		{
			From: "reviewing", To: "approved", Label: "Approve",
			RequiredFields:  []string{"scope"},
			Defaults:        map[string]any{},
			EditableFields:  []string{"title", "scope"},
			CommentRequired: true,
		},
		{From: "approved", To: "closed", Label: "Close", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
		{From: "draft", To: "closed", Label: "Close early", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
		{From: "draft", To: "baselined", Label: "Attempt baseline", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
		{From: "baselined", To: "closed", Label: "Finish baseline", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}},
	}
	return cfg
}

func (h *gateHarness) createApprovedWithConfig(t *testing.T, cfg TemplateConfig, title string, roles []any) string {
	t.Helper()
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow "+title, cfg)
	created := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "workflow",
		"title":    title,
		"owner":    h.memberA,
		"priority": "p1",
		"values":   map[string]any{"goal": "deliver stage"},
		"roles":    roles,
	})
	id := created["id"].(string)
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"reviewing","values":{"owner":"`+h.memberA+`","goal":"deliver stage"}}`, "1")
	reviewing := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+id+"/transition", h.memberA,
		`{"to":"approved","comment":"approved"}`, fmt.Sprintf("%d", int64(reviewing["rev"].(float64))))
	decodeSuccess(t, rec, http.StatusOK)
	return id
}

func TestGateEX16EffectiveRoundsAndEarlyCloseMemory(t *testing.T) {
	h := newGateHarness(t)
	cfg := closeableGateWorkflowConfig(
		GateDef{Stage: "S1", Name: "Stage one", Roles: []string{"pm"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
		GateDef{Stage: "S2", Name: "Stage two", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Gate workflow EX16", cfg)
	roles := []any{
		map[string]any{"role": "pm", "users": []string{h.leadA}},
		map[string]any{"role": "tech_manager", "users": []string{h.adminA}},
	}
	// Early archive and early direct close are allowed in the initial state
	// when no gate round exists yet.
	earlyArchive := h.createRequirementWithRoles(t, h.memberA, "Early archive draft", roles)
	earlyData := requirementData(t, h.getRequirement(t, h.adminA, earlyArchive))
	rec := h.do(http.MethodDelete, APIPrefix+"/requirements/"+earlyArchive, h.adminA, "", writeHeaders(h.nextKey("early-archive"), fmt.Sprintf("%d", int64(earlyData["rev"].(float64)))))
	decodeSuccess(t, rec, http.StatusOK)
	earlyClose := h.createRequirementWithRoles(t, h.memberA, "Early close draft", roles)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+earlyClose+"/transition", h.memberA, `{"to":"closed"}`, "1")
	closed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if closed["state"] != "closed" {
		t.Fatalf("early close state = %#v", closed)
	}

	reqID := h.createApprovedWithConfig(t, cfg, "Guarded close requirement", roles)
	// No gate rounds yet in a non-initial state: missing S1 blocks both paths.
	reqData := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rev := fmt.Sprintf("%d", int64(reqData["rev"].(float64)))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-missing"), rev))
	e := assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "S1") {
		t.Errorf("missing gate message = %q", e.Message)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, `{"to":"closed"}`, rev)
	e = assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "S1") {
		t.Errorf("missing gate close message = %q", e.Message)
	}
	unchanged := requirementData(t, h.getRequirement(t, h.adminA, reqID))
	if unchanged["state"] != "approved" || unchanged["archived"] != false || unchanged["rev"] != reqData["rev"] {
		t.Errorf("blocked close mutated requirement: before=%#v after=%#v", reqData, unchanged)
	}

	// Pending S1 blocks.
	s1 := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "s1"})
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-pending"), rev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	rec = h.voteGate(t, h.leadA, s1["id"].(string), map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	// S1 passed but required S2 missing still blocks.
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-missing-s2"), rev))
	e = assertError(t, rec, http.StatusConflict, CodeGatePending)
	if !strings.Contains(e.Message, "S2") {
		t.Errorf("missing S2 message = %q", e.Message)
	}
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, `{"to":"closed"}`, rev)
	assertError(t, rec, http.StatusConflict, CodeGatePending)

	// Returned S2 blocks.
	s2 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "s2-r1"})
	rec = h.voteGate(t, h.adminA, s2["id"].(string), map[string]any{"result": "return", "reason": "rework"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-returned"), rev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, `{"to":"closed"}`, rev)
	assertError(t, rec, http.StatusConflict, CodeGatePending)

	// Rejected S2 blocks.
	s2r2 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "s2-r2"})
	rec = h.voteGate(t, h.adminA, s2r2["id"].(string), map[string]any{"result": "reject", "reason": "rejected"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-rejected"), rev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, `{"to":"closed"}`, rev)
	assertError(t, rec, http.StatusConflict, CodeGatePending)

	// Resubmitted and passed S2 satisfies every required gate.
	s2r3 := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "s2-r3"})
	rec = h.voteGate(t, h.adminA, s2r3["id"].(string), map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	reqData = requirementData(t, h.getRequirement(t, h.adminA, reqID))
	rev = fmt.Sprintf("%d", int64(reqData["rev"].(float64)))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+reqID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-ok"), rev))
	decodeSuccess(t, rec, http.StatusOK)

	// After every required gate passes, a direct close transition succeeds.
	closeReq := h.createApprovedWithConfig(t, cfg, "Close after gates", roles)
	cs1 := h.submitGateOK(t, h.memberA, closeReq, "S1", map[string]any{"type": "text", "ref": "cs1"})
	rec = h.voteGate(t, h.leadA, cs1["id"].(string), map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	cs2 := h.submitGateOK(t, h.memberA, closeReq, "S2", map[string]any{"type": "text", "ref": "cs2"})
	rec = h.voteGate(t, h.adminA, cs2["id"].(string), map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	closeData := requirementData(t, h.getRequirement(t, h.adminA, closeReq))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+closeReq+"/transition", h.memberA, `{"to":"closed"}`, fmt.Sprintf("%d", int64(closeData["rev"].(float64))))
	closedReq := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if closedReq["state"] != "closed" {
		t.Fatalf("close after gates = %#v", closedReq)
	}

	// A paused gate blocks close/archive until reopened and passed.
	pausedID := h.createApprovedWithConfig(t, cfg, "Paused gate blocked", roles)
	ps1 := h.submitGateOK(t, h.memberA, pausedID, "S1", map[string]any{"type": "text", "ref": "ps1"})
	denyID := testUUID(t, 970)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny, Rev: 1,
	})
	pausedDetail := requirementData(t, decodeSuccess(t, h.getGate(t, h.adminA, ps1["id"].(string)), http.StatusOK))
	if pausedDetail["status"] != GateStatusPaused {
		t.Fatalf("revoked checker gate = %#v", pausedDetail)
	}
	pausedReq := requirementData(t, h.getRequirement(t, h.adminA, pausedID))
	pausedRev := fmt.Sprintf("%d", int64(pausedReq["rev"].(float64)))
	rec = h.do(http.MethodDelete, APIPrefix+"/requirements/"+pausedID, h.adminA, "", writeHeaders(h.nextKey("ex16-archive-paused"), pausedRev))
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+pausedID+"/transition", h.memberA, `{"to":"closed"}`, pausedRev)
	assertError(t, rec, http.StatusConflict, CodeGatePending)
	stateAfterPause := requirementData(t, h.getRequirement(t, h.adminA, pausedID))
	if stateAfterPause["state"] != "approved" || stateAfterPause["archived"] != false {
		t.Errorf("blocked paused close mutated requirement: %#v", stateAfterPause)
	}
	_, _ = h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1)
}

func TestGatePauseAndReopenMemory(t *testing.T) {
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S1", Name: "Architecture approval", Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Pause and reopen requirement", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.leadA, h.adminA}},
	})
	gate := h.submitGateOK(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "delivery"})
	gateID := gate["id"].(string)
	// One valid vote before the pause must be preserved with the old round.
	rec := h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass", "reason": "first pass"}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["rev"] != float64(2) {
		t.Fatalf("partial before pause = %#v", partial)
	}
	denyID := testUUID(t, 971)
	h.policies.Add(Policy{
		ID: denyID, TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermGateVote,
		SubjectKind: SubjectUser, SubjectID: h.adminA, Effect: EffectDeny, Rev: 1,
	})
	// Reading the active gate observes the revoked checker permission and
	// pauses it with a gate.paused event and gate.pause audit.
	h.audit.Reset()
	detailEnv := decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK)
	pausedDetail := requirementData(t, detailEnv)
	if pausedDetail["status"] != GateStatusPaused || pausedDetail["rev"] != float64(3) {
		t.Fatalf("paused gate = %#v", pausedDetail)
	}
	if !hasString(gateActionsFromBody(t, detailEnv), "reopen") {
		t.Errorf("paused allowed_actions = %#v, want reopen", detailEnv["allowed_actions"])
	}
	events := h.gates.AllEvents()
	if len(events) != 3 || events[2].Type != "gate.paused" || fmt.Sprint(events[2].Payload["invalid_checkers"]) != fmt.Sprint([]string{h.adminA}) {
		t.Fatalf("pause events = %+v", events)
	}
	pauseAudits := auditActionsContaining(h, "gate.pause")
	if len(pauseAudits) != 1 || pauseAudits[0].Result != "success" || pauseAudits[0].Metadata["event_id"] != events[2].ID {
		t.Errorf("gate.pause audit = %+v", pauseAudits)
	}
	// Votes on a paused gate are rejected with an explicit reopen hint.
	rec = h.voteGate(t, h.leadA, gateID, map[string]any{"result": "pass"}, "3")
	e := assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "paused") || !strings.Contains(e.Message, "reopen") {
		t.Errorf("paused vote message = %q", e.Message)
	}
	// Reopen requires the paused revision and is an explicit new round.
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+gateID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-stale"), "2"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	// Restore checker permission so the new round resolves a valid roster.
	if _, derr := h.policies.DeletePolicy(context.Background(), h.tenantA, denyID, 1); derr != nil {
		t.Fatalf("delete deny policy: %+v", derr)
	}
	// A paused round cannot be reopened implicitly through POST /gates even
	// after the roster becomes valid again.
	rec = h.submitGate(t, h.memberA, reqID, "S1", map[string]any{"type": "text", "ref": "delivery"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "paused") || !strings.Contains(e.Message, "reopen") {
		t.Errorf("paused submit message = %q", e.Message)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+gateID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-ok"), "3"))
	reopened := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	newID := reopened["id"].(string)
	if newID == gateID || reopened["round"] != float64(2) || reopened["previous_gate_id"] != gateID || reopened["status"] != GateStatusPending || reopened["rev"] != float64(1) {
		t.Fatalf("reopened gate = %#v", reopened)
	}
	if votes, _ := reopened["votes"].([]any); len(votes) != 0 {
		t.Errorf("reopened round inherited votes: %#v", votes)
	}
	if checkers, _ := reopened["checkers"].([]any); len(checkers) != 2 {
		t.Errorf("reopened round checkers = %#v", checkers)
	}
	// Old paused round and its vote remain intact and queryable.
	old := requirementData(t, decodeSuccess(t, h.getGate(t, h.leadA, gateID), http.StatusOK))
	if old["status"] != GateStatusPaused || len(old["votes"].([]any)) != 1 || old["round"] != float64(1) {
		t.Errorf("old paused round = %#v", old)
	}
	oldVote := old["votes"].([]any)[0].(map[string]any)
	if oldVote["reason"] != "first pass" || oldVote["actual_checker"] != h.leadA {
		t.Errorf("old paused vote = %#v", oldVote)
	}
	if audits := auditActionsContaining(h, "gate.reopen"); len(audits) != 1 || audits[0].Result != "success" || audits[0].Metadata["reopened_from"] != gateID {
		t.Errorf("gate.reopen audit = %+v", audits)
	}
	// The new round completes normally.
	rec = h.voteGate(t, h.leadA, newID, map[string]any{"result": "pass"}, "1")
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.voteGate(t, h.adminA, newID, map[string]any{"result": "pass"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed || passed["round"] != float64(2) {
		t.Fatalf("reopened round passed = %#v", passed)
	}
	// Reopen is rejected on a non-paused gate.
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+newID+"/reopen", h.memberA, jsonBody(map[string]any{}), writeHeaders(h.nextKey("reopen-nonpaused"), "3"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
}

func TestGateRoleGroupSingleRoleCannotPassWithoutOthersMemory(t *testing.T) {
	// Explicit counterexample memory check: dual-role S2 with tech_manager +
	// developer where only tech_manager passes stays partially_passed.
	h := newGateHarness(t)
	h.createGateTemplate(t,
		GateDef{Stage: "S2", Name: "架构设计批准", Roles: []string{"tech_manager", "developer"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent},
	)
	reqID := h.createRequirementWithRoles(t, h.memberA, "Dual role S2", []any{
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
		map[string]any{"role": "developer", "users": []string{h.adminA}},
	})
	gate := h.submitGateOK(t, h.memberA, reqID, "S2", map[string]any{"type": "text", "ref": "arch"})
	rec := h.voteGate(t, h.leadA, gate["id"].(string), map[string]any{"result": "pass"}, "1")
	partial := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if partial["status"] != GateStatusPartiallyPassed || partial["next_executable_stage"] != "S2" {
		t.Fatalf("only tech_manager passed: %#v", partial)
	}
	rec = h.voteGate(t, h.adminA, gate["id"].(string), map[string]any{"result": "pass"}, "2")
	passed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if passed["status"] != GateStatusPassed {
		t.Fatalf("developer did not complete gate: %#v", passed)
	}
}
