package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestDefaultWorkflowTemplateConfigAndSeed(t *testing.T) {
	cfg := DefaultWorkflowTemplateConfig()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default template config invalid: %+v", err)
	}
	if len(cfg.Gates) != 4 {
		t.Fatalf("default gates = %d, want 4 (S1-S4)", len(cfg.Gates))
	}
	wantStages := []string{DefaultStageProduct, DefaultStageArch, DefaultStageDevelop, DefaultStageTest}
	wantRoles := []string{DefaultRoleProductManager, DefaultRoleTechManager, DefaultRoleDeveloper, DefaultRoleTester}
	for i, gate := range cfg.Gates {
		if gate.Stage != wantStages[i] {
			t.Errorf("gate[%d].stage = %q, want %q", i, gate.Stage, wantStages[i])
		}
		if gate.Enabled == nil || !*gate.Enabled {
			t.Errorf("gate %s must be enabled", gate.Stage)
		}
		if gate.CountersignMode != GateModeAll {
			t.Errorf("gate %s countersign_mode = %q, want all", gate.Stage, gate.CountersignMode)
		}
		if !gate.EvidenceRequired || gate.AllowExempt {
			t.Errorf("gate %s evidence/exempt = %v/%v, want true/false", gate.Stage, gate.EvidenceRequired, gate.AllowExempt)
		}
		if gate.SeparationOfDuties == nil || !*gate.SeparationOfDuties {
			t.Errorf("gate %s separation_of_duties must be true", gate.Stage)
		}
		if len(gate.Roles) != 1 || gate.Roles[0] != wantRoles[i] {
			t.Errorf("gate %s roles = %v, want [%s]", gate.Stage, gate.Roles, wantRoles[i])
		}
	}
	if cfg.Gates[2].Name != "开发确认（含单元测试）" {
		t.Errorf("S3 name = %q, want development confirmation including unit tests", cfg.Gates[2].Name)
	}
	for _, gate := range cfg.Gates {
		if gate.Stage == "S5" || gate.Stage == "unit_test" {
			t.Errorf("unit tests must not be a separate stage: %+v", gate)
		}
	}
	if len(cfg.Acceptances) != 2 {
		t.Fatalf("default acceptances = %d, want 2", len(cfg.Acceptances))
	}
	finalDef := cfg.Acceptances[0]
	if finalDef.Key != DefaultFinalAcceptanceKey || finalDef.Kind != AcceptanceKindFinal || finalDef.Name != "最终整体验收" {
		t.Errorf("final acceptance def = %+v", finalDef)
	}
	if len(finalDef.Roles) != 0 || len(finalDef.Assignees) != 0 {
		t.Errorf("final acceptance must resolve via fallback chain, got roles=%v assignees=%v", finalDef.Roles, finalDef.Assignees)
	}
	if !finalDef.EvidenceRequired || finalDef.ReturnTo != DefaultStageDevelop {
		t.Errorf("final acceptance evidence/return = %v/%q", finalDef.EvidenceRequired, finalDef.ReturnTo)
	}
	userDef := cfg.Acceptances[1]
	if userDef.Key != DefaultUserFinalAcceptanceKey || userDef.Kind != AcceptanceKindUserFinal || userDef.Name != "用户最终验收" {
		t.Errorf("user final acceptance def = %+v", userDef)
	}
	if len(userDef.Roles) != 0 || len(userDef.Assignees) != 0 || userDef.ReturnTo != AcceptanceReturnResubmit {
		t.Errorf("user final acceptance def = %+v", userDef)
	}

	h := newTemplateHarness(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	first, created, err := SeedDefaultWorkflowTemplate(ctx, h.store, h.proj1Scope(), h.adminA, now)
	if err != nil {
		t.Fatalf("seed default template: %+v", err)
	}
	if !created {
		t.Fatalf("first seed created = false, want true")
	}
	if first.State != TemplateVersionActive || first.Type != DefaultWorkflowTemplateType || first.Version != 1 {
		t.Errorf("seeded template = state=%q type=%q version=%d", first.State, first.Type, first.Version)
	}
	seededCfg := first.TemplateConfig()
	if len(seededCfg.Gates) != 4 || len(seededCfg.Acceptances) != 2 {
		t.Errorf("seeded config gates=%d acceptances=%d", len(seededCfg.Gates), len(seededCfg.Acceptances))
	}

	again, createdAgain, err := SeedDefaultWorkflowTemplate(ctx, h.store, h.proj1Scope(), h.adminA, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("second seed: %+v", err)
	}
	if createdAgain || again.ID != first.ID || again.Rev != first.Rev {
		t.Errorf("second seed = created=%v id=%q rev=%d, want unchanged %q rev=%d", createdAgain, again.ID, again.Rev, first.ID, first.Rev)
	}

	otherScope, createdOther, err := SeedDefaultWorkflowTemplate(ctx, h.store, h.proj2Scope(), h.adminA, now)
	if err != nil {
		t.Fatalf("seed other scope: %+v", err)
	}
	if !createdOther || otherScope.ID == first.ID || otherScope.Scope.ProjectID != h.projA2 {
		t.Errorf("other scope seed = %+v created=%v", otherScope, createdOther)
	}

	// An existing active template in the exact scope is honored and never
	// overwritten by seeding.
	h2 := newReqHarness(t)
	existing := h2.createActiveConfig(t, h2.adminA, h2.proj1Scope(), "requirement", "Custom active", requirementWorkflowConfig())
	existingID, _ := existing["id"].(string)
	kept, createdKept, err := SeedDefaultWorkflowTemplate(ctx, h2.store, h2.proj1Scope(), h2.adminA, now)
	if err != nil {
		t.Fatalf("seed with existing active: %+v", err)
	}
	if createdKept || kept.ID != existingID || len(kept.TemplateConfig().Gates) != 0 {
		t.Errorf("seed honored existing = created=%v id=%q gates=%d", createdKept, kept.ID, len(kept.TemplateConfig().Gates))
	}
}

func TestDefaultWorkflowTemplateS1ToS5Flow(t *testing.T) {
	h := newAcceptanceHarness(t)
	ctx := context.Background()
	tpl, created, err := SeedDefaultWorkflowTemplate(ctx, h.store, h.proj1Scope(), h.adminA, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC))
	if err != nil || !created {
		t.Fatalf("seed default template: created=%v err=%+v", created, err)
	}

	req := h.createRequirement(t, h.memberA, map[string]any{
		"scope":    h.proj1Scope(),
		"type":     "requirement",
		"title":    "Default S1-S5 flow",
		"owner":    h.leadA,
		"priority": "p1",
		"roles": []any{
			map[string]any{"role": DefaultRoleProductManager, "users": []string{h.memberA}},
			map[string]any{"role": DefaultRoleTechManager, "users": []string{h.leadA}},
			map[string]any{"role": DefaultRoleDeveloper, "users": []string{h.memberA}},
			map[string]any{"role": DefaultRoleTester, "users": []string{h.leadA}},
		},
	})
	reqID := req["id"].(string)
	if req["template_id"] != tpl.ID {
		t.Fatalf("requirement template = %v, want seeded %q", req["template_id"], tpl.ID)
	}

	gateCheckers := map[string]string{
		DefaultStageProduct: h.memberA,
		DefaultStageArch:    h.leadA,
		DefaultStageDevelop: h.memberA,
		DefaultStageTest:    h.leadA,
	}
	for i, stage := range []string{DefaultStageProduct, DefaultStageArch, DefaultStageDevelop, DefaultStageTest} {
		submitted := h.submitGateOK(t, h.adminA, reqID, stage, map[string]any{"type": "text", "ref": fmt.Sprintf("evidence-%s", stage)})
		gateID := submitted["id"].(string)
		if submitted["status"] != GateStatusPending || submitted["stage"] != stage {
			t.Fatalf("%s submitted = %#v", stage, submitted)
		}
		checker := gateCheckers[stage]
		rec := h.voteGate(t, checker, gateID, map[string]any{"result": "pass", "reason": stage + " ok"}, "1")
		view := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if view["status"] != GateStatusPassed {
			t.Fatalf("%s vote result = %#v", stage, view)
		}
		wantNext := ""
		if i < len(gateCheckers)-1 {
			wantNext = []string{DefaultStageProduct, DefaultStageArch, DefaultStageDevelop, DefaultStageTest}[i+1]
		}
		if view["next_executable_stage"] != wantNext {
			t.Errorf("%s next_executable_stage = %v, want %q", stage, view["next_executable_stage"], wantNext)
		}
	}

	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID)); len(items) != 0 {
		t.Fatalf("acceptances after S1-S4 gates = %#v, want none auto-created", items)
	}

	final := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     DefaultFinalAcceptanceKey,
		"proof":   map[string]any{"type": "text", "ref": "final-evidence"},
	})
	finalID := final["id"].(string)
	if final["kind"] != AcceptanceKindFinal || final["name"] != "最终整体验收" || final["status"] != AcceptanceResultPending || final["decision_source"] != AcceptanceDecisionSourceFinal {
		t.Fatalf("final acceptance created = %#v", final)
	}
	if final["source"] != AcceptanceSourceRequirementOwner || final["fallback_source"] != AcceptanceSourceRequirementOwner || final["assignee"] != h.leadA {
		t.Errorf("final acceptance resolution = source=%v fallback=%v assignee=%v", final["source"], final["fallback_source"], final["assignee"])
	}
	rec := h.decideAcceptance(t, h.leadA, finalID, map[string]any{
		"result": AcceptanceResultPassed,
		"reason": "整体验收通过",
		"proof":  map[string]any{"type": "text", "ref": "final-accepted"},
	}, "1")
	finalDecision := decodeSuccess(t, rec, http.StatusOK)
	decisionData := requirementData(t, finalDecision)
	if decisionData["status"] != AcceptanceResultPassed || decisionData["actual_acceptor"] != h.leadA || decisionData["decided_by"] != h.leadA || decisionData["decision_source"] != AcceptanceDecisionSourceFinal {
		t.Fatalf("final acceptance decision = %#v", decisionData)
	}

	// S5 passing never creates or passes the separate user final confirmation.
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID+"&kind="+AcceptanceKindUserFinal)); len(items) != 0 {
		t.Fatalf("user final acceptances after S5 = %#v, want none", items)
	}

	userFinal := h.createAcceptance(t, h.memberA, map[string]any{
		"scope":   h.proj1Scope(),
		"subject": map[string]any{"kind": AcceptanceSubjectRequirement, "id": reqID},
		"key":     DefaultUserFinalAcceptanceKey,
	})
	userFinalID := userFinal["id"].(string)
	if userFinal["kind"] != AcceptanceKindUserFinal || userFinal["name"] != "用户最终验收" || userFinal["status"] != AcceptanceResultPending || userFinal["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Fatalf("user final created = %#v", userFinal)
	}
	if userFinal["source"] != AcceptanceSourceRequirementCreator || userFinal["assignee"] != h.memberA {
		t.Errorf("user final resolution = source=%v assignee=%v, want requirement_creator/%s", userFinal["source"], userFinal["assignee"], h.memberA)
	}
	if userFinal["id"] == finalID || userFinal["round"] != float64(1) {
		t.Errorf("user final must be a separate round-1 record: %#v", userFinal)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID+"&kind="+AcceptanceKindFinal)); len(items) != 1 || items[0]["id"] != finalID || items[0]["status"] != AcceptanceResultPassed {
		t.Errorf("final acceptance after creating user final = %#v", items)
	}
	if items := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID+"&kind="+AcceptanceKindUserFinal)); len(items) != 1 || items[0]["id"] != userFinalID || items[0]["status"] != AcceptanceResultPending {
		t.Errorf("user final remains pending before human confirmation: %#v", items)
	}

	rec = h.decideAcceptance(t, h.memberA, userFinalID, map[string]any{"result": AcceptanceResultPassed, "reason": "用户确认接受"}, "1")
	userFinalDecision := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if userFinalDecision["status"] != AcceptanceResultPassed || userFinalDecision["actual_acceptor"] != h.memberA || userFinalDecision["decision_source"] != AcceptanceDecisionSourceUserFinal {
		t.Fatalf("user final decision = %#v", userFinalDecision)
	}

	// Acceptance decisions are stored independently from the stage gates.
	gateItems := listItems(t, h.listGates(t, h.adminA, "subject_id="+reqID))
	if len(gateItems) != 4 {
		t.Fatalf("gate count after acceptances = %d, want 4", len(gateItems))
	}
	for _, gate := range gateItems {
		if gate["status"] != GateStatusPassed {
			t.Errorf("gate %v status changed after acceptances: %v", gate["stage"], gate["status"])
		}
	}
	if accepted := listItems(t, h.listAcceptances(t, h.memberA, "subject_id="+reqID)); len(accepted) != 2 {
		t.Errorf("acceptance rows = %d, want 2 independent records", len(accepted))
	}
}
