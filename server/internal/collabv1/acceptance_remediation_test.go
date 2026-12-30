package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func seedDefaultForAcceptance(t *testing.T, h *acceptanceHarness) (TemplateRecord, string) {
	t.Helper()
	tpl, created, err := SeedDefaultWorkflowTemplate(context.Background(), h.store, h.proj1Scope(), h.adminA, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	if err != nil || !created {
		t.Fatalf("seed default template: created=%v err=%+v", created, err)
	}
	req := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Order constraints requirement",
		"owner":    h.leadA,
		"priority": "p1",
		"roles": []any{
			map[string]any{"role": DefaultRoleProductManager, "users": []string{h.memberA}},
			map[string]any{"role": DefaultRoleTechManager, "users": []string{h.leadA}},
			map[string]any{"role": DefaultRoleDeveloper, "users": []string{h.memberA}},
			map[string]any{"role": DefaultRoleTester, "users": []string{h.leadA}},
		},
	})
	return tpl, req["id"].(string)
}

func TestAcceptanceHTTPOrderConstraintsFinalAndUserFinalMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	_, reqID := seedDefaultForAcceptance(t, h)

	finalPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     DefaultFinalAcceptanceKey,
		"proof":   map[string]any{"type": "text", "ref": "order-final-proof"},
	}
	e := assertError(t, h.createAcceptanceRecorder(t, h.memberA, finalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, DefaultStageProduct) {
		t.Errorf("final before S1 error = %q, want earliest stage %s", e.Message, DefaultStageProduct)
	}

	// Pass S1, then a pending S2 still blocks final and names S2.
	s1 := h.submitGateOK(t, h.adminA, reqID, DefaultStageProduct, map[string]any{"type": "text", "ref": "s1-proof"})
	passed := requirementData(t, decodeSuccess(t, h.voteGate(t, h.memberA, s1["id"].(string), map[string]any{"result": "pass", "reason": "S1 ok"}, "1"), http.StatusOK))
	if passed["status"] != GateStatusPassed {
		t.Fatalf("S1 gate = %#v", passed)
	}
	e = assertError(t, h.createAcceptanceRecorder(t, h.memberA, finalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, DefaultStageArch) || strings.Contains(e.Message, DefaultStageProduct) {
		t.Errorf("final after S1 error = %q, want earliest unpassed stage %s only", e.Message, DefaultStageArch)
	}
	s2 := h.submitGateOK(t, h.adminA, reqID, DefaultStageArch, map[string]any{"type": "text", "ref": "s2-proof"})
	e = assertError(t, h.createAcceptanceRecorder(t, h.memberA, finalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, DefaultStageArch) {
		t.Errorf("final with pending S2 error = %q, want %s", e.Message, DefaultStageArch)
	}
	for _, stage := range []string{DefaultStageArch, DefaultStageDevelop, DefaultStageTest} {
		var gateID string
		if stage == DefaultStageArch {
			gateID = s2["id"].(string)
		} else {
			submitted := h.submitGateOK(t, h.adminA, reqID, stage, map[string]any{"type": "text", "ref": "proof-" + stage})
			gateID = submitted["id"].(string)
		}
		checker := h.memberA
		if stage == DefaultStageArch || stage == DefaultStageTest {
			checker = h.leadA
		}
		view := requirementData(t, decodeSuccess(t, h.voteGate(t, checker, gateID, map[string]any{"result": "pass", "reason": stage + " ok"}, "1"), http.StatusOK))
		if view["status"] != GateStatusPassed {
			t.Fatalf("%s gate = %#v", stage, view)
		}
	}

	final := h.createAcceptance(t, h.memberA, finalPayload)
	finalID := final["id"].(string)
	if final["kind"] != AcceptanceKindFinal || final["status"] != AcceptanceResultPending {
		t.Fatalf("final = %#v", final)
	}

	userFinalPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     DefaultUserFinalAcceptanceKey,
	}
	e = assertError(t, h.createAcceptanceRecorder(t, h.memberA, userFinalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, DefaultFinalAcceptanceKey) {
		t.Errorf("user final while final pending error = %q, want %s", e.Message, DefaultFinalAcceptanceKey)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID+"&kind="+AcceptanceKindUserFinal)); len(items) != 0 {
		t.Fatalf("user final rows while final pending = %#v, want none", items)
	}

	passedFinal := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, finalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "final ok",
		"proof":  map[string]any{"type": "text", "ref": "order-final-decision-proof"},
	}, "1"), http.StatusOK))
	if passedFinal["status"] != AcceptanceResultPassed {
		t.Fatalf("passed final = %#v", passedFinal)
	}
	userFinal := h.createAcceptance(t, h.memberA, userFinalPayload)
	userFinalID := userFinal["id"].(string)
	if userFinal["status"] != AcceptanceResultPending {
		t.Fatalf("user final = %#v", userFinal)
	}
	userFinalDecided := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.memberA, userFinalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "user accepted",
	}, "1"), http.StatusOK))
	if userFinalDecided["status"] != AcceptanceResultPassed {
		t.Fatalf("user final decision = %#v", userFinalDecided)
	}

	// Store layer rejects reverse-order writes even when the HTTP checks are bypassed.
	ctx := context.Background()
	directReq, err := h.reqStore.GetByID(ctx, reqID)
	if err != nil {
		t.Fatalf("load requirement: %+v", err)
	}
	otherReq := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Order constraints direct store requirement",
		"owner":    h.leadA,
		"priority": "p1",
	})
	otherID := otherReq["id"].(string)
	otherRec, err := h.reqStore.GetByID(ctx, otherID)
	if err != nil {
		t.Fatalf("load second requirement: %+v", err)
	}
	directFinal := AcceptanceRecord{
		Scope:            directReq.Scope,
		SubjectKind:      AcceptanceSubjectRequirement,
		SubjectID:        otherID,
		Key:              DefaultFinalAcceptanceKey,
		Name:             "最终整体验收",
		Kind:             AcceptanceKindFinal,
		TemplateID:       otherRec.TemplateID,
		TemplateVersion:  otherRec.TemplateVersion,
		TemplateRev:      otherRec.TemplateRev,
		Status:           AcceptanceResultPending,
		Source:           AcceptanceSourceRequirementOwner,
		Assignee:         h.leadA,
		Assignees:        []string{h.leadA},
		Roles:            []string{},
		Criteria:         "final criteria",
		EvidenceRequired: true,
		Proof:            Proof{Type: "text", Ref: "direct-store-proof"},
		ReturnTo:         AcceptanceReturnResubmit,
		RequirementState: otherRec.State,
		CreatedByKind:    "user",
	}
	_, storeErr := h.acceptances.Create(ctx, directFinal, "user", h.memberA, time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC))
	if storeErr == nil || storeErr.Status != HTTPStatusUnprocessable || storeErr.Code != CodeInvalidEdge || !strings.Contains(storeErr.Message, DefaultStageProduct) {
		t.Fatalf("direct store final before gates error = %+v, want INVALID_EDGE naming %s", storeErr, DefaultStageProduct)
	}
}

func TestAcceptanceHTTPUserFinalDecideOrderDoubleLayerMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	userDef := AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"}
	active := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "User final order workflow", acceptanceWorkflowConfig(userDef))
	templateID := active["id"].(string)
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "User final order requirement", nil)
	reqID := req["id"].(string)
	pending := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm",
	})
	ufID := pending["id"].(string)

	// Add a final overall acceptance definition to the pinned template so the
	// pending user final confirmation must now wait for that final acceptance.
	h.store.mu.Lock()
	tplRec := h.store.records[templateID]
	cfg := tplRec.TemplateConfig()
	cfg.Acceptances = append(cfg.Acceptances, AcceptanceDef{
		Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria",
	})
	tplRec.ApplyTemplateConfig(cfg)
	h.store.records[templateID] = tplRec
	h.store.mu.Unlock()

	decidePayload := map[string]any{"result": AcceptanceResultPassed, "reason": "premature user confirm"}
	e := assertError(t, h.decideAcceptanceRecorder(t, h.memberA, ufID, decidePayload, "1"), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, "final_check") {
		t.Errorf("premature user final confirm error = %q, want final_check", e.Message)
	}

	// Direct store Decide also rejects the bypass under its subject lock.
	_, storeErr := h.acceptances.Decide(context.Background(), AcceptanceDecisionInput{
		TenantID:     h.tenantA,
		SubjectID:    reqID,
		AcceptanceID: ufID,
		ExpectedRev:  1,
		ActorID:      h.memberA,
		ActorKind:    "user",
		Result:       AcceptanceResultPassed,
		Reason:       "direct store premature user confirm",
		Now:          time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC),
	})
	if storeErr == nil || storeErr.Status != HTTPStatusUnprocessable || storeErr.Code != CodeInvalidEdge || !strings.Contains(storeErr.Message, "final_check") {
		t.Fatalf("direct store user final decide error = %+v, want INVALID_EDGE naming final_check", storeErr)
	}
	got := h.getAcceptance(t, h.memberA, ufID)
	if got["status"] != AcceptanceResultPending || got["rev"] != float64(1) {
		t.Errorf("user final mutated after denied decide = %#v", got)
	}
}

func TestAcceptanceHTTPAdHocGovernanceAndKindValidationMemory(t *testing.T) {
	// Default template configures acceptance definitions: ad-hoc creation is rejected.
	h := newAcceptanceHarness(t)
	_, reqID := seedDefaultForAcceptance(t, h)
	base := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
	}
	adHoc := map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":       "custom_stage",
		"kind":      AcceptanceKindStage,
		"name":      "Custom stage",
		"criteria":  "custom criteria",
		"assignees": []string{h.leadA},
	}
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, adHoc), http.StatusBadRequest, CodeInvalidField)
	missingKey := map[string]any{"scope": base["scope"], "subject": base["subject"], "kind": AcceptanceKindStage, "criteria": "c"}
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, missingKey), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{"scope": base["scope"], "subject": base["subject"], "criteria": "c"}), http.StatusBadRequest, CodeInvalidField)
	assertError(t, h.createAcceptanceRecorder(t, h.memberA, map[string]any{"scope": base["scope"], "subject": base["subject"], "key": "unknown_key"}), http.StatusBadRequest, CodeInvalidField)
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID)); len(items) != 0 {
		t.Fatalf("rejected ad-hoc/configured creates persisted rows: %#v", items)
	}

	// Zero configured definitions: ad-hoc is allowed only with a valid kind.
	hz := newAcceptanceHarness(t)
	hz.createActiveConfig(t, hz.adminA, hz.proj1Scope(), "workflow", "Zero acceptance workflow", acceptanceWorkflowConfig())
	reqZ := hz.newAcceptanceRequirement(t, hz.memberA, hz.leadA, hz.proj1Scope(), "Zero acceptance ad-hoc requirement", nil)
	reqZID := reqZ["id"].(string)
	valid := requirementData(t, decodeSuccess(t, hz.createAcceptanceRecorder(t, hz.memberA, map[string]any{
		"scope":     hz.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqZID},
		"key":       "custom_stage",
		"kind":      AcceptanceKindStage,
		"name":      "Custom stage",
		"criteria":  "custom criteria",
		"assignees": []string{hz.leadA},
	}), http.StatusCreated))
	if valid["kind"] != AcceptanceKindStage || valid["key"] != "custom_stage" {
		t.Fatalf("valid ad-hoc acceptance = %#v", valid)
	}
	missingKind := hz.createAcceptanceRecorder(t, hz.memberA, map[string]any{
		"scope":    hz.proj1Scope(),
		"subject":  map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqZID},
		"key":      "custom_missing_kind",
		"name":     "Custom",
		"criteria": "criteria",
	})
	assertError(t, missingKind, http.StatusBadRequest, CodeInvalidField)
	invalidKind := hz.createAcceptanceRecorder(t, hz.memberA, map[string]any{
		"scope":    hz.proj1Scope(),
		"subject":  map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqZID},
		"key":      "custom_bad_kind",
		"kind":     "bogus",
		"name":     "Custom",
		"criteria": "criteria",
	})
	assertError(t, invalidKind, http.StatusBadRequest, CodeInvalidField)
	if items := listItems(t, hz.listAcceptances(t, hz.memberA, "subject_id="+reqZID)); len(items) != 1 {
		t.Errorf("zero-def acceptance rows after invalid kind attempts = %d, want 1", len(items))
	}
}

func TestAcceptanceHTTPNonAssigneeDeniedPrecedenceAndAuditMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	cfg := acceptanceWorkflowConfig(AcceptanceDef{
		Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage,
		Assignees: []string{h.leadA}, Criteria: "stage criteria", EvidenceRequired: true,
	})
	active := h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Non-assignee precedence workflow", cfg)
	_ = active
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Non-assignee precedence requirement", nil)
	reqID := req["id"].(string)
	acc := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
		"proof":   map[string]any{"type": "text", "ref": "non-assignee-create-proof"},
	})
	id := acc["id"].(string)

	payloads := []map[string]any{
		{"result": AcceptanceResultPassed},
		{"result": AcceptanceResultReturned},
		{"result": "maybe", "reason": "bad value"},
		{"result": AcceptanceResultPassed, "reason": "full", "proof": map[string]any{"type": "text", "ref": "full-proof"}},
	}
	for i, payload := range payloads {
		rec := h.decideAcceptanceRecorder(t, h.memberA, id, payload, "1")
		e := assertError(t, rec, http.StatusForbidden, CodeDenied)
		if !strings.Contains(strings.ToLower(e.Message), "assignee") {
			t.Errorf("payload[%d] denial message = %q, want assignee explanation", i, e.Message)
		}
	}
	got := h.getAcceptance(t, h.memberA, id)
	if got["status"] != AcceptanceResultPending || got["rev"] != float64(1) {
		t.Fatalf("non-assignee attempts mutated acceptance: %#v", got)
	}
	denied := 0
	for _, rec := range h.audit.Records() {
		if rec.Action == "acceptance.decide" && rec.TargetID == id && rec.ActorID == h.memberA && rec.Result == "denied" && rec.Metadata["code"] == CodeDenied {
			denied++
			if _, ok := rec.Metadata["proof"]; ok {
				t.Errorf("denied decide audit leaked proof: %#v", rec.Metadata)
			}
		}
	}
	if denied != len(payloads) {
		t.Fatalf("denied decide audits = %d, want %d", denied, len(payloads))
	}
	if events := h.acceptanceEvents(t, reqID); len(events) != 1 {
		t.Fatalf("events after denied non-assignee attempts = %d, want 1 create event", len(events))
	}
	// Assignee retains the normal path.
	passed := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, id, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "assignee accepted",
		"proof":  map[string]any{"type": "text", "ref": "assignee-proof"},
	}, "1"), http.StatusOK))
	if passed["status"] != AcceptanceResultPassed || passed["actual_acceptor"] != h.leadA {
		t.Fatalf("assignee decision = %#v", passed)
	}
}

func TestAcceptanceCrossScopeCreateDeniedMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	hiddenProj := testUUID(t, 970)
	hiddenScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, hiddenProj)
	h.dir.AddProject(ProjectRecord{ID: hiddenProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(hiddenProj, h.adminA)

	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "HIDDEN-CRITERIA-MARKER"},
		AcceptanceDef{Key: "cross_check", Name: "Cross check", Kind: AcceptanceKindFinal, Criteria: "HIDDEN-CROSS-MARKER"},
	)
	cfg.Gates = []GateDef{{Stage: "S1", Name: "Hidden gate", Enabled: boolRef(true), Roles: []string{"product_manager"}, ReturnTo: GateReturnCurrent}}
	active := h.createActiveConfig(t, h.adminA, hiddenScope, "workflow", "Hidden project workflow", cfg)
	hiddenTemplateID := active["id"].(string)
	req := h.createRequirement(t, h.adminA, map[string]any{
		"scope":    hiddenScope,
		"type":     "workflow",
		"title":    "Hidden project requirement",
		"owner":    h.adminA,
		"priority": "p1",
		"roles": []any{
			map[string]any{"role": "product_manager", "users": []string{h.adminA}},
		},
	})
	reqID := req["id"].(string)

	// Control: memberA cannot read the requirement and sees no row.
	if rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID, h.memberA, "", nil); rec.Code == http.StatusOK {
		t.Fatalf("control failed: memberA read hidden requirement: %s", rec.Body.String())
	}

	acceptanceBefore := listAcceptancesCountMemory(t, h, hiddenScope, reqID)
	for _, sc := range []Scope{hiddenScope, h.ws1Scope(), h.tenantScope()} {
		rec := h.createAcceptanceRecorder(t, h.memberA, map[string]any{
			"scope":   sc,
			"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
			"key":     "final_check",
			"proof":   map[string]any{"type": "text", "ref": "hidden-proof"},
		})
		body := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		_ = body
		if strings.Contains(rec.Body.String(), "HIDDEN-") || strings.Contains(rec.Body.String(), hiddenTemplateID) || strings.Contains(rec.Body.String(), hiddenProj) {
			t.Errorf("acceptance denial leaked hidden metadata at scope %s: %s", sc.Kind, rec.Body.String())
		}
	}
	if got := listAcceptancesCountMemory(t, h, hiddenScope, reqID); got != acceptanceBefore {
		t.Errorf("hidden acceptance rows changed %d -> %d after cross-scope creates", acceptanceBefore, got)
	}
	assertDeniedAuditNoLeak(t, h, "acceptance.create", h.memberA, hiddenProj, hiddenTemplateID)

	// Gate create via a broader scope must be denied before any gate row writes.
	gatePayloads := []Scope{h.ws1Scope(), h.tenantScope()}
	for _, sc := range gatePayloads {
		rec := h.do(http.MethodPost, APIPrefix+"/gates", h.memberA, jsonBody(map[string]any{
			"scope":   sc,
			"subject": map[string]any{"kind": "requirement", "id": reqID},
			"stage":   "S1",
			"proof":   map[string]any{"type": "text", "ref": "hidden-gate-proof"},
		}), writeHeaders(h.nextKey("hidden-gate"), ""))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), "HIDDEN-") || strings.Contains(rec.Body.String(), hiddenTemplateID) || strings.Contains(rec.Body.String(), hiddenProj) {
			t.Errorf("gate denial leaked hidden metadata at scope %s: %s", sc.Kind, rec.Body.String())
		}
	}
	gates, gerr := h.gates.List(context.Background(), h.tenantA, hiddenScope, GateFilter{SubjectKind: GateSubjectRequirement, SubjectID: reqID})
	if gerr != nil {
		t.Fatalf("list hidden gates: %+v", gerr)
	}
	if len(gates) != 0 {
		t.Errorf("hidden gate rows after cross-scope create = %d, want 0", len(gates))
	}
	assertDeniedAuditNoLeak(t, h, "gate.create", h.memberA, hiddenProj, hiddenTemplateID)

	// Handover create via a broader scope must be denied before any handover row writes.
	for _, sc := range []Scope{h.ws1Scope(), h.tenantScope()} {
		rec := h.do(http.MethodPost, APIPrefix+"/handovers", h.memberA, jsonBody(map[string]any{
			"scope":    sc,
			"subject":  map[string]any{"kind": "requirement", "id": reqID},
			"to_state": "approved",
			"receivers": []any{
				map[string]any{"kind": "user", "id": h.adminA},
			},
		}), writeHeaders(h.nextKey("hidden-handover"), ""))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), "HIDDEN-") || strings.Contains(rec.Body.String(), hiddenTemplateID) || strings.Contains(rec.Body.String(), hiddenProj) {
			t.Errorf("handover denial leaked hidden metadata at scope %s: %s", sc.Kind, rec.Body.String())
		}
	}
	handovers, herr := h.handoverStore.List(context.Background(), h.tenantA, hiddenScope, HandoverFilter{SubjectKind: "requirement", SubjectID: reqID})
	if herr != nil {
		t.Fatalf("list hidden handovers: %+v", herr)
	}
	if len(handovers) != 0 {
		t.Errorf("hidden handover rows after cross-scope create = %d, want 0", len(handovers))
	}
	assertDeniedAuditNoLeak(t, h, "handover.create", h.memberA, hiddenProj, hiddenTemplateID)
}

func listAcceptancesCountMemory(t *testing.T, h *acceptanceHarness, scope Scope, reqID string) int {
	t.Helper()
	items, err := h.acceptances.List(context.Background(), h.tenantA, scope, AcceptanceFilter{
		SubjectKind: AcceptanceSubjectRequirement,
		SubjectID:   reqID,
	})
	if err != nil {
		t.Fatalf("list acceptance rows: %+v", err)
	}
	return len(items)
}

func assertDeniedAuditNoLeak(t *testing.T, h *acceptanceHarness, action, actorID, hiddenProj, hiddenTemplateID string) {
	t.Helper()
	records := h.audit.Records()
	denied := 0
	for _, rec := range records {
		if rec.Action != action || rec.ActorID != actorID || rec.Result != "denied" {
			continue
		}
		denied++
		if rec.TargetID != "" {
			t.Errorf("%s denial audit retained target id %q", action, rec.TargetID)
		}
		md, _ := json.Marshal(rec.Metadata)
		if strings.Contains(string(md), hiddenProj) || strings.Contains(string(md), hiddenTemplateID) || strings.Contains(string(md), "HIDDEN-") {
			t.Errorf("%s denial audit leaked hidden metadata: %s", action, md)
		}
	}
	if denied == 0 {
		t.Fatalf("missing denied %s audit for actor %s", action, actorID)
	}
}

func TestAcceptanceEventOutboxProofRedactionMemory(t *testing.T) {
	h := newAcceptanceHarness(t)
	h.createActiveConfig(t, h.adminA, h.proj1Scope(), "workflow", "Proof redaction workflow", acceptanceWorkflowConfig(AcceptanceDef{
		Key: "proof_stage", Name: "Proof stage", Kind: AcceptanceKindStage,
		Assignees: []string{h.leadA}, Criteria: "proof criteria", EvidenceRequired: false,
	}))
	req := h.newAcceptanceRequirement(t, h.memberA, h.leadA, h.proj1Scope(), "Proof redaction requirement", nil)
	reqID := req["id"].(string)
	secret := "SECRET-PROOF-REFERENCE-123"
	acc := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "proof_stage",
		"proof":   map[string]any{"type": "text", "ref": secret},
	})
	id := acc["id"].(string)
	// Raw proof remains visible on the authorized acceptance detail.
	createdDetail := h.getAcceptance(t, h.memberA, id)
	rawCreatedDetail, _ := json.Marshal(createdDetail)
	if !strings.Contains(string(rawCreatedDetail), secret) {
		t.Errorf("authorized acceptance detail lost raw create proof: %s", rawCreatedDetail)
	}
	decision := requirementData(t, decodeSuccess(t, h.decideAcceptanceRecorder(t, h.leadA, id, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "proof checked",
		"proof":  map[string]any{"type": "text", "ref": "SECRET-DECISION-PROOF-456"},
	}, "1"), http.StatusOK))
	if decision["status"] != AcceptanceResultPassed {
		t.Fatalf("decision = %#v", decision)
	}
	// The decision proof remains visible on the authorized acceptance detail.
	detail := h.getAcceptance(t, h.memberA, id)
	rawDetail, _ := json.Marshal(detail)
	if !strings.Contains(string(rawDetail), "SECRET-DECISION-PROOF-456") {
		t.Errorf("authorized acceptance detail lost raw decision proof: %s", rawDetail)
	}
	events := h.acceptanceEvents(t, reqID)
	if len(events) != 2 {
		t.Fatalf("acceptance events = %d, want 2", len(events))
	}
	for _, ev := range events {
		payload, _ := json.Marshal(ev.Payload)
		if strings.Contains(string(payload), secret) || strings.Contains(string(payload), "SECRET-DECISION-PROOF-456") {
			t.Errorf("event payload leaked raw proof: %s", payload)
		}
		if _, hasRaw := ev.Payload["proof"]; hasRaw {
			t.Errorf("event payload contains raw proof key: %s", payload)
		}
		if ev.Payload["proof_present"] != true {
			t.Errorf("event payload proof_present = %v, want true", ev.Payload["proof_present"])
		}
		if ev.Payload["fallback_source"] != ev.Payload["source"] {
			t.Errorf("event payload source/fallback mismatch: %#v", ev.Payload)
		}
		for _, outbox := range h.acceptances.outbox {
			ob, _ := json.Marshal(outbox)
			if strings.Contains(string(ob), secret) || strings.Contains(string(ob), "SECRET-DECISION-PROOF-456") {
				t.Errorf("outbox row leaked raw proof: %s", ob)
			}
		}
	}
	for _, rec := range h.audit.Records() {
		if rec.Action != "acceptance.create" && rec.Action != "acceptance.decide" {
			continue
		}
		md, _ := json.Marshal(rec.Metadata)
		if strings.Contains(string(md), secret) || strings.Contains(string(md), "SECRET-DECISION-PROOF-456") {
			t.Errorf("%s audit leaked raw proof: %s", rec.Action, md)
		}
	}
}

func TestAcceptancePostgresOrderConstraintsHTTPAndStore(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria"},
		AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"},
	)
	cfg.Gates = []GateDef{
		{Stage: "S1", Name: "Product gate", Enabled: boolRef(true), Roles: []string{"product_manager"}, CountersignMode: GateModeAll, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
		{Stage: "S2", Name: "Arch gate", Enabled: boolRef(true), Roles: []string{"tech_manager"}, CountersignMode: GateModeAll, EvidenceRequired: true, ReturnTo: GateReturnCurrent},
	}
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG order constraints requirement", []any{
		map[string]any{"role": "product_manager", "users": []string{h.memberA}},
		map[string]any{"role": "tech_manager", "users": []string{h.leadA}},
	})
	finalPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "final_check",
		"proof":   map[string]any{"type": "text", "ref": "pg-order-final-proof"},
	}
	e := assertError(t, h.createAccRaw(t, h.memberA, finalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, "S1") {
		t.Errorf("PG final before S1 error = %q, want S1", e.Message)
	}
	s1 := requirementData(t, decodeSuccess(t, h.submit(t, h.adminA, reqID, "S1", map[string]any{"type": "text", "ref": "pg-s1"}), http.StatusCreated))
	passedS1 := requirementData(t, decodeSuccess(t, h.vote(t, h.memberA, s1["id"].(string), map[string]any{"result": "pass", "reason": "S1 ok"}, "1"), http.StatusOK))
	if passedS1["status"] != GateStatusPassed {
		t.Fatalf("PG S1 gate = %#v", passedS1)
	}
	e = assertError(t, h.createAccRaw(t, h.memberA, finalPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, "S2") {
		t.Errorf("PG final after S1 error = %q, want S2", e.Message)
	}
	s2 := requirementData(t, decodeSuccess(t, h.submit(t, h.adminA, reqID, "S2", map[string]any{"type": "text", "ref": "pg-s2"}), http.StatusCreated))
	passedS2 := requirementData(t, decodeSuccess(t, h.vote(t, h.leadA, s2["id"].(string), map[string]any{"result": "pass", "reason": "S2 ok"}, "1"), http.StatusOK))
	if passedS2["status"] != GateStatusPassed {
		t.Fatalf("PG S2 gate = %#v", passedS2)
	}
	final := h.createAcc(t, h.memberA, finalPayload)
	finalID := final["id"].(string)
	userPayload := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm",
	}
	e = assertError(t, h.createAccRaw(t, h.memberA, userPayload), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, "final_check") {
		t.Errorf("PG user final while final pending error = %q, want final_check", e.Message)
	}
	if n := pgAcceptanceCountForKey(t, pool, ctx, h.tenantA, reqID, "user_confirm"); n != 0 {
		t.Errorf("PG user final rows while final pending = %d, want 0", n)
	}
	passedFinal := h.decideAcc(t, h.leadA, finalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "final ok",
		"proof":  map[string]any{"type": "text", "ref": "pg-final-proof"},
	}, "1")
	if passedFinal["status"] != AcceptanceResultPassed {
		t.Fatalf("PG final decision = %#v", passedFinal)
	}
	uf := h.createAcc(t, h.memberA, userPayload)
	ufID := uf["id"].(string)
	if uf["status"] != AcceptanceResultPending {
		t.Fatalf("PG user final = %#v", uf)
	}
	ufDecided := h.decideAcc(t, h.memberA, ufID, map[string]any{"result": AcceptanceResultPassed, "reason": "user accepted"}, "1")
	if ufDecided["status"] != AcceptanceResultPassed {
		t.Fatalf("PG user final decision = %#v", ufDecided)
	}

	// PG store direct Create bypass for final acceptance before gates.
	otherReqID := h.newReq(t, h.memberA, h.leadA, "PG order direct store requirement", nil)
	otherRec, rerr := h.pgReq.GetByID(ctx, otherReqID)
	if rerr != nil {
		t.Fatalf("load PG requirement: %+v", rerr)
	}
	directFinal := AcceptanceRecord{
		Scope:            otherRec.Scope,
		SubjectKind:      AcceptanceSubjectRequirement,
		SubjectID:        otherReqID,
		Key:              "final_check",
		Name:             "Final check",
		Kind:             AcceptanceKindFinal,
		TemplateID:       otherRec.TemplateID,
		TemplateVersion:  otherRec.TemplateVersion,
		TemplateRev:      otherRec.TemplateRev,
		Status:           AcceptanceResultPending,
		Source:           AcceptanceSourceRequirementOwner,
		Assignee:         h.leadA,
		Assignees:        []string{h.leadA},
		Roles:            []string{},
		Criteria:         "final criteria",
		EvidenceRequired: false,
		Proof:            Proof{Type: "text", Ref: "pg-direct-store-proof"},
		ReturnTo:         AcceptanceReturnResubmit,
		RequirementState: otherRec.State,
		CreatedByKind:    "user",
	}
	_, storeErr := h.pgAcceptance.Create(ctx, directFinal, "user", h.memberA, h.now())
	if storeErr == nil || storeErr.Status != HTTPStatusUnprocessable || storeErr.Code != CodeInvalidEdge || !strings.Contains(storeErr.Message, "S1") {
		t.Fatalf("PG direct store final before gates error = %+v, want INVALID_EDGE naming S1", storeErr)
	}
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, otherReqID); n != 0 {
		t.Errorf("PG direct store bypass persisted rows = %d, want 0", n)
	}
}

func TestAcceptancePostgresUserFinalDecideOrderDoubleLayer(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(AcceptanceDef{Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria"})
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG user final order double layer", nil)
	uf := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "user_confirm",
	})
	ufID := uf["id"].(string)
	if uf["status"] != AcceptanceResultPending {
		t.Fatalf("PG pending user final = %#v", uf)
	}
	// Add a final overall acceptance def to the pinned template fixture.
	finalDefJSON, err := json.Marshal([]AcceptanceDef{{
		Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria",
	}, {
		Key: "user_confirm", Name: "User confirm", Kind: AcceptanceKindUserFinal, Criteria: "user criteria",
	}})
	if err != nil {
		t.Fatalf("marshal acceptances: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.template SET acceptances_json = $1::jsonb WHERE tenant_id = $2::uuid AND id = $3::uuid`,
		string(finalDefJSON), h.tenantA, h.active.ID); err != nil {
		t.Fatalf("update template acceptances fixture: %v", err)
	}
	payload := map[string]any{"result": AcceptanceResultPassed, "reason": "premature"}
	e := assertError(t, h.decideAccRaw(t, h.memberA, ufID, payload, "1"), HTTPStatusUnprocessable, CodeInvalidEdge)
	if !strings.Contains(e.Message, "final_check") {
		t.Errorf("PG premature user final HTTP error = %q, want final_check", e.Message)
	}
	_, storeErr := h.pgAcceptance.Decide(ctx, AcceptanceDecisionInput{
		TenantID:     h.tenantA,
		SubjectID:    reqID,
		AcceptanceID: ufID,
		ExpectedRev:  1,
		ActorID:      h.memberA,
		ActorKind:    "user",
		Result:       AcceptanceResultPassed,
		Reason:       "premature direct store",
		Now:          h.now(),
	})
	if storeErr == nil || storeErr.Status != HTTPStatusUnprocessable || storeErr.Code != CodeInvalidEdge || !strings.Contains(storeErr.Message, "final_check") {
		t.Fatalf("PG direct store user final decide error = %+v, want INVALID_EDGE naming final_check", storeErr)
	}
	if n := pgAcceptanceCountForKey(t, pool, ctx, h.tenantA, reqID, "user_confirm"); n != 1 {
		t.Errorf("PG user final rows = %d, want 1", n)
	}
	var status string
	var rev int64
	if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, ufID).Scan(&status, &rev); err != nil {
		t.Fatalf("query PG user final: %v", err)
	}
	if status != AcceptanceResultPending || rev != 1 {
		t.Errorf("PG user final mutated after denied decide: status=%s rev=%d", status, rev)
	}
}

func TestAcceptancePostgresAdHocGovernanceAndKindValidation(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	// Default-like definitions present: ad-hoc key/kind rejected with 400, no row.
	h := newPGAcceptanceHarness(t, pool, ctx, acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "final criteria"},
	))
	reqID := h.newReq(t, h.memberA, h.leadA, "PG ad hoc governance requirement", nil)
	base := map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
	}
	adHoc := map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":       "custom_stage",
		"kind":      AcceptanceKindStage,
		"name":      "Custom stage",
		"criteria":  "custom criteria",
		"assignees": []string{h.leadA},
	}
	assertError(t, h.createAccRaw(t, h.memberA, adHoc), http.StatusBadRequest, CodeInvalidField)
	missingKind := map[string]any{
		"scope":     base["scope"],
		"subject":   base["subject"],
		"key":       "custom_missing_kind",
		"name":      "Custom",
		"criteria":  "criteria",
		"assignees": []string{h.leadA},
	}
	assertError(t, h.createAccRaw(t, h.memberA, missingKind), http.StatusBadRequest, CodeInvalidField)
	invalidKind := map[string]any{
		"scope":     base["scope"],
		"subject":   base["subject"],
		"key":       "custom_invalid_kind",
		"kind":      "bogus",
		"name":      "Custom",
		"criteria":  "criteria",
		"assignees": []string{h.leadA},
	}
	assertError(t, h.createAccRaw(t, h.memberA, invalidKind), http.StatusBadRequest, CodeInvalidField)
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("PG rejected ad-hoc creates persisted rows = %d, want 0", n)
	}
	// Direct store Create with missing kind also returns INVALID_FIELD, never 500.
	reqRec, err := h.pgReq.GetByID(ctx, reqID)
	if err != nil {
		t.Fatalf("load PG requirement: %+v", err)
	}
	_, storeErr := h.pgAcceptance.Create(ctx, AcceptanceRecord{
		Scope: reqRec.Scope, SubjectKind: AcceptanceSubjectRequirement, SubjectID: reqID,
		Key: "direct_missing_kind", Name: "Direct", TemplateID: reqRec.TemplateID,
		TemplateVersion: reqRec.TemplateVersion, TemplateRev: reqRec.TemplateRev, Status: AcceptanceResultPending,
		Source: AcceptanceSourceDesignated, Assignee: h.leadA, Assignees: []string{h.leadA}, Roles: []string{}, Criteria: "c",
		ReturnTo: AcceptanceReturnResubmit, RequirementState: reqRec.State, CreatedByKind: "user",
	}, "user", h.memberA, h.now())
	if storeErr == nil || storeErr.Status != http.StatusBadRequest || storeErr.Code != CodeInvalidField {
		t.Fatalf("PG direct store missing kind error = %+v, want 400 INVALID_FIELD", storeErr)
	}
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("PG direct store missing kind persisted rows = %d, want 0", n)
	}
}

func TestAcceptancePostgresZeroDefsAdHocAllowed(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	h := newPGAcceptanceHarness(t, pool, ctx, acceptanceWorkflowConfig())
	reqID := h.newReq(t, h.memberA, h.leadA, "PG zero defs ad hoc requirement", nil)
	valid := h.createAcc(t, h.memberA, map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":       "custom_stage",
		"kind":      AcceptanceKindStage,
		"name":      "Custom stage",
		"criteria":  "custom criteria",
		"assignees": []string{h.leadA},
	})
	if valid["kind"] != AcceptanceKindStage || valid["key"] != "custom_stage" || valid["source"] != AcceptanceSourceDesignated {
		t.Fatalf("PG valid zero-def ad-hoc = %#v", valid)
	}
	assertError(t, h.createAccRaw(t, h.memberA, map[string]any{
		"scope":     h.proj1Scope(),
		"subject":   map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":       "missing_kind",
		"name":      "Missing kind",
		"criteria":  "criteria",
		"assignees": []string{h.leadA},
	}), http.StatusBadRequest, CodeInvalidField)
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != 1 {
		t.Errorf("PG zero-def rows after missing kind = %d, want 1", n)
	}
}

func TestAcceptancePostgresNonAssigneePrecedenceAndAudit(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	assignee := testUUID(t, 980)
	cfg := acceptanceWorkflowConfig(AcceptanceDef{
		Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage,
		Assignees: []string{assignee}, Criteria: "stage criteria", EvidenceRequired: true,
	})
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: assignee, Role: "member"})
	h.dir.AddUserEpoch(assignee, 1)
	h.dir.AddWorkspaceMember(h.wsA1, assignee, "member")
	h.dir.AddProjectMember(h.projA1, assignee)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG non-assignee precedence", nil)
	acc := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
		"proof":   map[string]any{"type": "text", "ref": "pg-nonassignee-create"},
	})
	id := acc["id"].(string)
	payloads := []map[string]any{
		{"result": AcceptanceResultPassed},
		{"result": AcceptanceResultReturned},
		{"result": "maybe", "reason": "bad"},
		{"result": AcceptanceResultPassed, "reason": "full", "proof": map[string]any{"type": "text", "ref": "full-proof"}},
	}
	for _, payload := range payloads {
		rec := h.decideAccRaw(t, h.leadA, id, payload, "1")
		e := assertError(t, rec, http.StatusForbidden, CodeDenied)
		if !strings.Contains(strings.ToLower(e.Message), "assignee") {
			t.Errorf("PG non-assignee denial message = %q, want assignee explanation", e.Message)
		}
	}
	var status string
	var rev int64
	var decidedBy string
	if err := pool.QueryRow(ctx, `SELECT status, rev, COALESCE(decided_by::text, '') FROM collab.acceptance WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, id).Scan(&status, &rev, &decidedBy); err != nil {
		t.Fatalf("query PG acceptance after non-assignee attempts: %v", err)
	}
	if status != AcceptanceResultPending || rev != 1 || decidedBy != "" {
		t.Errorf("PG non-assignee attempts mutated acceptance: status=%s rev=%d decided=%q", status, rev, decidedBy)
	}
	denied := 0
	for _, rec := range h.audit.Records() {
		if rec.Action == "acceptance.decide" && rec.TargetID == id && rec.ActorID == h.leadA && rec.Result == "denied" && rec.Metadata["code"] == CodeDenied {
			denied++
		}
	}
	if denied != len(payloads) {
		t.Fatalf("PG denied non-assignee audits = %d, want %d", denied, len(payloads))
	}
	passed := h.decideAcc(t, assignee, id, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "assignee accepted",
		"proof":  map[string]any{"type": "text", "ref": "pg-assignee-proof"},
	}, "1")
	if passed["status"] != AcceptanceResultPassed || passed["actual_acceptor"] != assignee {
		t.Fatalf("PG assignee decision = %#v", passed)
	}
}

func TestAcceptancePostgresCrossScopeCreateDenied(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Final check", Kind: AcceptanceKindFinal, Criteria: "HIDDEN-CRITERIA-MARKER"},
		AcceptanceDef{Key: "cross_check", Name: "Cross scope check", Kind: AcceptanceKindFinal, Criteria: "HIDDEN-CROSS-MARKER"},
	)
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	hiddenProj := testUUID(t, 971)
	hiddenScope := h.scope(ScopeKindProject, h.tenantA, h.wsA1, hiddenProj)
	h.dir.AddProject(ProjectRecord{ID: hiddenProj, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProjectMember(hiddenProj, h.adminA)
	hiddenCfg := acceptanceWorkflowConfig(
		AcceptanceDef{Key: "final_check", Name: "Hidden final", Kind: AcceptanceKindFinal, Criteria: "HIDDEN-CRITERIA-MARKER"},
	)
	seedTime := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	hiddenRec := TemplateRecord{Scope: hiddenScope, Type: "workflow", Name: "PG hidden project workflow"}
	hiddenRec.ApplyTemplateConfig(hiddenCfg)
	hiddenCreated, cerr := h.pgTemplates.Create(ctx, hiddenRec, h.adminA, seedTime)
	if cerr != nil {
		t.Fatalf("create hidden PG template: %+v", cerr)
	}
	hiddenActive, cerr := h.pgTemplates.UpdateState(ctx, h.tenantA, hiddenCreated.ID, hiddenCreated.Rev, TemplateVersionDraft, TemplateVersionActive, h.adminA, seedTime.Add(time.Second))
	if cerr != nil {
		t.Fatalf("activate hidden PG template: %+v", cerr)
	}
	hiddenTemplateID := hiddenActive.ID
	req := h.createRequirement(t, h.adminA, map[string]any{
		"scope":    hiddenScope,
		"type":     "workflow",
		"title":    "PG hidden project requirement",
		"owner":    h.adminA,
		"priority": "p1",
	})
	reqID := req["id"].(string)
	if rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID, h.memberA, "", nil); rec.Code == http.StatusOK {
		t.Fatalf("control failed: PG memberA read hidden requirement: %s", rec.Body.String())
	}
	for _, sc := range []Scope{hiddenScope, h.ws1Scope(), h.tenantScope()} {
		rec := h.createAccRaw(t, h.memberA, map[string]any{
			"scope":   sc,
			"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
			"key":     "final_check",
			"proof":   map[string]any{"type": "text", "ref": "hidden-proof"},
		})
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if strings.Contains(rec.Body.String(), "HIDDEN-") || strings.Contains(rec.Body.String(), hiddenTemplateID) || strings.Contains(rec.Body.String(), hiddenProj) {
			t.Errorf("PG acceptance denial leaked hidden metadata at scope %s: %s", sc.Kind, rec.Body.String())
		}
	}
	if n := pgAcceptanceCount(t, pool, ctx, h.tenantA, reqID); n != 0 {
		t.Errorf("PG hidden acceptance rows after cross-scope creates = %d, want 0", n)
	}
	denied := 0
	for _, rec := range h.audit.Records() {
		if rec.Action == "acceptance.create" && rec.ActorID == h.memberA && rec.Result == "denied" {
			denied++
			if rec.TargetID != "" {
				t.Errorf("PG denial audit retained target id %q", rec.TargetID)
			}
			md, _ := json.Marshal(rec.Metadata)
			if strings.Contains(string(md), hiddenProj) || strings.Contains(string(md), hiddenTemplateID) || strings.Contains(string(md), "HIDDEN-") {
				t.Errorf("PG denial audit leaked hidden metadata: %s", md)
			}
		}
	}
	if denied == 0 {
		t.Fatalf("PG missing denied acceptance.create audit")
	}
}

func TestAcceptancePostgresListEventsAndNotices(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	cfg := acceptanceWorkflowConfig(AcceptanceDef{
		Key: "stage_review", Name: "Stage review", Kind: AcceptanceKindStage,
		Assignees: []string{testUUID(t, 981)}, Criteria: "stage criteria", EvidenceRequired: true,
	})
	assignee := testUUID(t, 981)
	h := newPGAcceptanceHarness(t, pool, ctx, cfg)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: assignee, Role: "member"})
	h.dir.AddUserEpoch(assignee, 1)
	h.dir.AddWorkspaceMember(h.wsA1, assignee, "member")
	h.dir.AddProjectMember(h.projA1, assignee)
	reqID := h.newReq(t, h.memberA, h.leadA, "PG events and notices requirement", nil)
	stream := "requirement:" + reqID
	secret := "PG-SECRET-PROOF-REF"
	acc := h.createAcc(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     "stage_review",
		"proof":   map[string]any{"type": "text", "ref": secret},
	})
	id := acc["id"].(string)
	passed := h.decideAcc(t, assignee, id, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "done well",
		"proof":  map[string]any{"type": "text", "ref": "PG-SECRET-DECIDE-REF"},
	}, "1")
	if passed["status"] != AcceptanceResultPassed {
		t.Fatalf("PG decision = %#v", passed)
	}
	events, err := h.pgAcceptance.ListEvents(ctx, h.tenantA, stream)
	if err != nil {
		t.Fatalf("PG ListEvents stream: %+v", err)
	}
	accEvents := make([]AcceptanceEvent, 0, 2)
	var lastSeq int64
	for _, ev := range events {
		if ev.TenantID != h.tenantA || ev.Stream != stream {
			t.Errorf("ListEvents returned foreign event: %#v", ev)
		}
		if ev.Seq <= lastSeq {
			t.Errorf("ListEvents not ordered ascending: seq %d after %d", ev.Seq, lastSeq)
		}
		lastSeq = ev.Seq
		if strings.HasPrefix(ev.Type, "acceptance.") {
			accEvents = append(accEvents, ev)
		}
	}
	if len(accEvents) != 2 {
		t.Fatalf("PG ListEvents acceptance events = %d, want 2; all=%#v", len(accEvents), events)
	}
	for _, ev := range accEvents {
		if ev.ID == "" || ev.Scope.Kind == "" || ev.Scope.TenantID != h.tenantA || ev.Actor == nil || ev.Source == "" || len(ev.Refs) == 0 || len(ev.Payload) == 0 {
			t.Errorf("PG ListEvents event missing fields: %#v", ev)
		}
		payload, _ := json.Marshal(ev.Payload)
		if strings.Contains(string(payload), secret) || strings.Contains(string(payload), "PG-SECRET-DECIDE-REF") || ev.Payload["proof"] != nil {
			t.Errorf("PG event payload leaked raw proof: %s", payload)
		}
		if ev.Payload["proof_present"] != true {
			t.Errorf("PG event payload proof_present = %v, want true: %s", ev.Payload["proof_present"], payload)
		}
	}
	allEvents, err := h.pgAcceptance.ListEvents(ctx, h.tenantA, "")
	if err != nil {
		t.Fatalf("PG ListEvents all streams: %+v", err)
	}
	if len(allEvents) < len(events) {
		t.Errorf("PG ListEvents all streams = %d, want >= %d", len(allEvents), len(events))
	}
	foreign, err := h.pgAcceptance.ListEvents(ctx, testUUID(t, 999), stream)
	if err != nil {
		t.Fatalf("PG ListEvents foreign tenant: %+v", err)
	}
	if len(foreign) != 0 {
		t.Errorf("PG ListEvents foreign tenant = %d, want 0", len(foreign))
	}
	notices, err := h.pgAcceptance.ListNotices(ctx, h.tenantA, assignee)
	if err != nil {
		t.Fatalf("PG ListNotices assignee: %+v", err)
	}
	if len(notices) == 0 {
		t.Fatalf("PG ListNotices assignee returned none")
	}
	eventIDs := map[string]bool{}
	for _, ev := range accEvents {
		eventIDs[ev.ID] = true
	}
	acceptedNotices := 0
	for _, n := range notices {
		if n.TenantID != h.tenantA || n.UserID != assignee || !eventIDs[n.EventID] {
			t.Errorf("PG ListNotices unexpected notice: %#v", n)
		}
		acceptedNotices++
	}
	if acceptedNotices == 0 {
		t.Fatalf("PG ListNotices had no notices tied to acceptance events")
	}
	allNotices, err := h.pgAcceptance.ListNotices(ctx, h.tenantA, "")
	if err != nil {
		t.Fatalf("PG ListNotices all users: %+v", err)
	}
	if len(allNotices) < len(notices) {
		t.Errorf("PG ListNotices all users = %d, want >= %d", len(allNotices), len(notices))
	}
	none, err := h.pgAcceptance.ListNotices(ctx, h.tenantA, h.guestA)
	if err != nil {
		t.Fatalf("PG ListNotices other user: %+v", err)
	}
	if len(none) != 0 {
		t.Errorf("PG ListNotices other user = %d, want 0", len(none))
	}
}
