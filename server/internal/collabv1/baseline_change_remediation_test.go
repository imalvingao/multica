package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func decodeErrorBody(t *testing.T, rec *httptest.ResponseRecorder) Error {
	t.Helper()
	var e Error
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body is not JSON: %v body=%s", err, rec.Body.String())
	}
	return e
}

func mustUnmarshalJSON(t *testing.T, body string, dst any) {
	t.Helper()
	if err := json.Unmarshal([]byte(body), dst); err != nil {
		t.Fatalf("body is not JSON: %v body=%s", err, body)
	}
}

func fullTestBaselineSnapshot(memberID string) map[string]any {
	return map[string]any{
		"title":               "Audit export",
		"goal":                "Let auditors export",
		"target":              "baseline_confirmed",
		"scope_boundary":      "Audit export only",
		"acceptance_criteria": []any{"CSV export verified"},
		"priority":            "high",
		"constraints":         []any{"No schema rewrite"},
		"roles":               []any{map[string]any{"role": "reviewer", "users": []any{memberID}}},
		"dependency_risks":    []any{"Event retention"},
		"expected_at":         "2027-01-15",
	}
}

func (h *baselineHarness) draftBaselineFull(t *testing.T, reqID string, snapshot map[string]any, accepts any) map[string]any {
	t.Helper()
	payload := map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed", "snapshot": snapshot,
	}
	if accepts != nil {
		payload["acceptance_refs"] = accepts
	}
	return requirementData(t, h.postJSON(t, "/baselines", h.memberA, payload, ""))
}

func confirmBody() string {
	return jsonBody(map[string]any{"proof": map[string]any{"type": "file", "ref": "baseline-proof"}})
}

func actionsFromBody(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["allowed_actions"].([]any)
	if !ok {
		t.Fatalf("allowed_actions missing or invalid: %#v", body)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("allowed action is not a string: %#v", item)
		}
		out = append(out, s)
	}
	return out
}

func hasAction(actions []string, want string) bool {
	for _, action := range actions {
		if action == want {
			return true
		}
	}
	return false
}

func (h *baselineHarness) changeActions(t *testing.T, user, id string) []string {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/changes/"+id, user, "", nil)
	return actionsFromBody(t, decodeSuccess(t, rec, http.StatusOK))
}

func TestBaselineInitialConfirmationGatesMemory(t *testing.T) {
	t.Run("requires latest passed review", func(t *testing.T) {
		h := newBaselineHarness(t)
		req := h.setupRequirement(t, requirementConfig(t))
		reqID := req["id"].(string)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)

		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-norev"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		if len(h.events.Events()) != 0 || len(h.events.Outbox()) != 0 {
			t.Fatalf("failed confirmation emitted events/outbox")
		}
		if requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != nil {
			t.Fatalf("failed confirmation moved current_baseline")
		}

		h.passReview(t, reqID, h.memberA)
		requirement := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/reviews", h.leadA,
			jsonBody(map[string]any{"result": "returned", "opinion": "Needs more detail"}), fmt.Sprint(int64(requirement["rev"].(float64))))
		decodeSuccess(t, rec, http.StatusCreated)

		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-returned"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		if len(h.events.Events()) != 0 {
			t.Fatalf("non-passed latest review emitted event")
		}

		h.passReview(t, reqID, h.memberA)
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-ok"), "1"))
		confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if confirmed["baseline_id"] != id || len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("confirmed=%#v events=%d outbox=%d", confirmed, len(h.events.Events()), len(h.events.Outbox()))
		}
	})

	t.Run("competing initial drafts only one succeeds", func(t *testing.T) {
		h := newBaselineHarness(t)
		req := h.setupRequirement(t, requirementConfig(t))
		reqID := req["id"].(string)
		snap1 := fullTestBaselineSnapshot(h.memberA)
		snap2 := fullTestBaselineSnapshot(h.memberA)
		snap2["scope_boundary"] = "Audit export and import"
		d1 := h.draftBaselineFull(t, reqID, snap1, nil)
		d2 := h.draftBaselineFull(t, reqID, snap2, nil)
		id1, id2 := d1["id"].(string), d2["id"].(string)
		h.passReview(t, reqID, h.memberA)

		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id1+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-d1"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
		reqBefore := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id2+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-d2"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		reqAfter := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		if reqAfter["current_baseline"] != id1 || reqAfter["rev"] != reqBefore["rev"] {
			t.Fatalf("second confirmation changed requirement: before=%#v after=%#v", reqBefore, reqAfter)
		}
		if len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("competing drafts emitted extra events/outbox: %d/%d", len(h.events.Events()), len(h.events.Outbox()))
		}
		draft2, err := h.baseStore.GetByID(t.Context(), id2)
		if err != nil || draft2.State != "draft" || draft2.Rev != 1 {
			t.Fatalf("losing draft mutated: %+v err=%+v", draft2, err)
		}
		items, lerr := h.baseStore.List(t.Context(), h.tenantA, h.proj1Scope(), BaselineFilter{RequirementID: reqID})
		if lerr != nil || len(items) != 2 {
			t.Fatalf("baseline rows = %d err=%+v, want 2", len(items), lerr)
		}
	})

	t.Run("rejects non-configured confirmer and accepts owner", func(t *testing.T) {
		h := newBaselineHarness(t)
		req := h.setupRequirement(t, requirementConfig(t))
		reqID := req["id"].(string)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), nil)
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)

		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.adminA, confirmBody(), writeHeaders(h.nextKey("confirm-admin"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
		if len(h.events.Events()) != 0 {
			t.Fatalf("rejected confirmer emitted event")
		}
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-owner"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
	})

	t.Run("accepts configured baseline_review role member", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Baseline workflow", requirementConfig(t))
		req := h.createRequirement(t, h.memberA, map[string]any{
			"scope": h.proj1Scope(), "type": "requirement", "title": "Role confirmed baseline",
			"owner": h.leadA, "priority": "high",
			"values": map[string]any{"category": "feature", "goal": "Let auditors export", "expected_at": "2027-01-15"},
			"roles":  []any{map[string]any{"role": "reviewer", "users": []any{h.memberA}}},
		})
		reqID := req["id"].(string)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), nil)
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-role"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
	})

	for _, state := range []string{"closed", "done"} {
		t.Run("rejects confirmation in "+state+" requirement state", func(t *testing.T) {
			h := newBaselineHarness(t)
			cfg := requirementConfig(t)
			if state == "closed" {
				cfg.States = append(cfg.States, StateDef{Code: "closed", Name: "Closed", Terminal: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
			}
			cfg.Edges = append(cfg.Edges, EdgeDef{From: "draft", To: state, Label: "Close", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}})
			req := h.setupRequirement(t, cfg)
			reqID := req["id"].(string)
			draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), nil)
			id := draft["id"].(string)
			rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
				jsonBody(map[string]any{"to": state}), fmt.Sprint(int64(req["rev"].(float64))))
			decodeSuccess(t, rec, http.StatusOK)
			h.passReview(t, reqID, h.memberA)
			rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-closed"), "1"))
			assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
			if len(h.events.Events()) != 0 || requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != nil {
				t.Fatalf("closed-state confirmation mutated state/events")
			}
		})
	}
}

func TestBaselineFinalSnapshotRequiredFieldsMemory(t *testing.T) {
	h := newBaselineHarness(t)
	req := h.setupRequirement(t, requirementConfig(t))
	reqID := req["id"].(string)
	h.passReview(t, reqID, h.memberA)
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	for _, field := range baselineRequiredFields {
		snap := cloneValues(fullTestBaselineSnapshot(h.memberA))
		delete(snap, field)
		draft, cerr := h.baseStore.Create(context.Background(), BaselineRecord{
			Scope: h.proj1Scope(), RequirementID: reqID, Title: "Audit export", Target: "baseline_confirmed", Snapshot: snap,
		}, h.memberA, now)
		if cerr != nil {
			t.Fatalf("draft missing %q rejected at creation: %+v", field, cerr)
		}
		_, err := h.baseStore.Confirm(context.Background(), BaseConfirmInput{
			BaselineID: draft.ID, ExpectedRev: draft.Rev, Proof: Proof{Type: "file", Ref: "proof"},
			ActorID: h.memberA, ActorType: "user", Now: now.Add(time.Second),
		})
		if err == nil || err.Status != http.StatusBadRequest || err.Code != CodeInvalidField || err.Field != "snapshot."+field {
			t.Fatalf("missing %q confirm error = %+v, want 400 INVALID_FIELD snapshot.%s", field, err, field)
		}
		if got, gerr := h.baseStore.GetByID(context.Background(), draft.ID); gerr != nil || got.State != "draft" || got.No != 0 {
			t.Fatalf("draft mutated after failed confirm: %+v err=%+v", got, gerr)
		}
		if len(h.events.Events()) != 0 || len(h.events.Outbox()) != 0 {
			t.Fatalf("failed confirm emitted events/outbox")
		}
		if requirementData(t, h.getRequirement(t, h.memberA, reqID))["current_baseline"] != nil {
			t.Fatalf("failed confirm moved pointer")
		}
	}
	// A complete snapshot with an explicitly empty acceptance_refs list confirms.
	draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
	rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+draft["id"].(string)+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("confirm-full"), "1"))
	confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if confirmed["baseline_id"] != draft["id"] || len(h.events.Events()) != 1 {
		t.Fatalf("complete snapshot confirmation = %#v events=%d", confirmed, len(h.events.Events()))
	}
}

func TestBaselineSnapshotAndChangeFieldValidationMemory(t *testing.T) {
	h := newBaselineHarness(t)
	req := h.setupRequirement(t, requirementConfig(t))
	reqID := req["id"].(string)
	badSnapshots := []struct {
		name  string
		snap  map[string]any
		field string
	}{
		{"forbidden null", map[string]any{"architecture_design": nil}, "snapshot.architecture_design"},
		{"unknown null", map[string]any{"unknown_field": nil}, "snapshot.unknown_field"},
		{"null fixed field", map[string]any{"scope_boundary": nil}, "snapshot.scope_boundary"},
		{"empty acceptance list", map[string]any{"acceptance_criteria": []any{}}, "snapshot.acceptance_criteria"},
		{"constraints wrong type", map[string]any{"constraints": "not an array"}, "snapshot.constraints"},
		{"empty roles", map[string]any{"roles": []any{}}, "snapshot.roles"},
		{"bad dependency item", map[string]any{"dependency_risks": []any{"ok", ""}}, "snapshot.dependency_risks[1]"},
		{"expected_at wrong type", map[string]any{"expected_at": 123}, "snapshot.expected_at"},
		{"null acceptance refs", map[string]any{"acceptance_refs": nil}, "snapshot.acceptance_refs"},
		{"bad acceptance ref field", map[string]any{"acceptance_refs": []any{map[string]any{"kind": "stage_acceptance", "criteria": "ok", "assignee": h.memberA, "extra": "x"}}}, "snapshot.acceptance_refs[0].extra"},
		{"bad acceptance ref type", map[string]any{"acceptance_refs": []any{map[string]any{"kind": "stage_acceptance", "criteria": "ok", "assignee": 12}}}, "snapshot.acceptance_refs[0].assignee"},
	}
	for _, tc := range badSnapshots {
		rec := h.do(http.MethodPost, APIPrefix+"/baselines", h.memberA, jsonBody(map[string]any{
			"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed", "snapshot": tc.snap,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("bad-snap")})
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != tc.field {
			t.Fatalf("%s field = %q, want %q", tc.name, e.Field, tc.field)
		}
	}

	confirmed := h.createAndConfirmBaseline(t, reqID)
	baseID := confirmed["baseline_id"].(string)
	badChanges := []struct {
		name   string
		delta  map[string]any
		impact map[string]any
		field  string
	}{
		{"forbidden delta null", map[string]any{"architecture_design": nil}, map[string]any{}, "delta.architecture_design"},
		{"unknown delta null", map[string]any{"unknown_field": nil}, map[string]any{}, "delta.unknown_field"},
		{"null delta field", map[string]any{"scope_boundary": nil}, map[string]any{}, "delta.scope_boundary"},
		{"bad delta list", map[string]any{"constraints": "bad"}, map[string]any{}, "delta.constraints"},
		{"bad delta refs", map[string]any{"acceptance_refs": []any{map[string]any{"kind": "bad", "criteria": "x", "assignee": h.memberA}}}, map[string]any{}, "delta.acceptance_refs[0].kind"},
		{"missing delta ref assignee", map[string]any{"acceptance_refs": []any{map[string]any{"kind": "final_acceptance", "criteria": "x"}}}, map[string]any{}, "delta.acceptance_refs[0].assignee"},
		{"forbidden impact null", map[string]any{}, map[string]any{"architecture_design": nil}, "impact.architecture_design"},
		{"unknown impact null", map[string]any{}, map[string]any{"unknown_field": nil}, "impact.unknown_field"},
		{"bad impact duration", map[string]any{}, map[string]any{"affected_duration": 3}, "impact.affected_duration"},
		{"bad impact list", map[string]any{}, map[string]any{"affected_epics": "epic-1"}, "impact.affected_epics"},
		{"bad impact item", map[string]any{}, map[string]any{"affected_epics": []any{"epic-1", nil}}, "impact.affected_epics[1]"},
	}
	for _, tc := range badChanges {
		rec := h.do(http.MethodPost, APIPrefix+"/changes", h.memberA, jsonBody(map[string]any{
			"scope": h.proj1Scope(), "from_id": baseID, "kind": "standard", "reason": "Validation test",
			"delta": tc.delta, "impact": tc.impact,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("bad-change")})
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != tc.field {
			t.Fatalf("%s field = %q, want %q", tc.name, e.Field, tc.field)
		}
	}
	rec := h.do(http.MethodGet, APIPrefix+"/changes?"+h.scopeQuery(h.proj1Scope()), h.memberA, "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	if items := listItems(t, body); len(items) != 0 {
		t.Fatalf("invalid change requests were persisted: %#v", items)
	}
}

func TestChangeAllowedActionsMatchPermissionsMemory(t *testing.T) {
	h := newBaselineHarness(t)
	req := h.setupRequirement(t, requirementConfig(t))
	reqID := req["id"].(string)
	confirmed := h.createAndConfirmBaseline(t, reqID)
	baseID := confirmed["baseline_id"].(string)
	ch := h.createChange(t, h.memberA, baseID, "standard")
	chID := ch["id"].(string)

	memberDraftActions := h.changeActions(t, h.memberA, chID)
	if !hasAction(memberDraftActions, "view") || !hasAction(memberDraftActions, "update") || hasAction(memberDraftActions, "archive") || hasAction(memberDraftActions, "decide") {
		t.Fatalf("member draft actions = %v", memberDraftActions)
	}
	guestActions := h.changeActions(t, h.guestA, chID)
	if len(guestActions) != 1 || guestActions[0] != "view" {
		t.Fatalf("guest draft actions = %v", guestActions)
	}
	rec := h.mutatingDo(t, http.MethodPatch, APIPrefix+"/changes/"+chID, h.guestA, jsonBody(map[string]any{"reason": "guest edit"}), "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.mutatingDo(t, http.MethodDelete, APIPrefix+"/changes/"+chID, h.guestA, "", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	h.advanceChange(t, h.memberA, chID, 1)
	memberPendingActions := h.changeActions(t, h.memberA, chID)
	if !hasAction(memberPendingActions, "update") || !hasAction(memberPendingActions, "decide") || hasAction(memberPendingActions, "archive") {
		t.Fatalf("member pending actions = %v", memberPendingActions)
	}
	guestPendingActions := h.changeActions(t, h.guestA, chID)
	if len(guestPendingActions) != 1 || guestPendingActions[0] != "view" {
		t.Fatalf("guest pending actions = %v", guestPendingActions)
	}
	adminBody := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/changes/"+chID, h.adminA, "", nil), http.StatusOK)
	adminActions := actionsFromBody(t, adminBody)
	for _, want := range []string{"view", "update", "archive", "decide"} {
		if !hasAction(adminActions, want) {
			t.Fatalf("admin pending actions = %v, missing %q", adminActions, want)
		}
	}

	agentID := testUUID(t, 9501)
	taskID := testUUID(t, 9502)
	// The agent acts through its manager; grant the manager archive explicitly
	// so the agent has both required grants.
	h.policies.Add(Policy{ID: testUUID(t, 9503), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermChangeArchive, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1, ManagerUserID: h.memberA})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	for i, perm := range []Permission{PermChangeRead, PermChangeUpdate, PermChangeArchive, PermChangeDecide, PermBaselineRead, PermBaselineConfirm} {
		h.policies.Add(Policy{ID: testUUID(t, 9510+i), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: perm, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow})
	}
	agentRec := h.doBytes(http.MethodGet, APIPrefix+"/changes/"+chID, "", taskP(agentID, taskID, h.memberA), nil, nil)
	agentActions := actionsFromBody(t, decodeSuccess(t, agentRec, http.StatusOK))
	if !hasAction(agentActions, "view") || !hasAction(agentActions, "update") || !hasAction(agentActions, "archive") || hasAction(agentActions, "decide") {
		t.Fatalf("agent change actions = %v", agentActions)
	}
	agentDecideBody := []byte(jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "agent-proof"}}))
	agentDecideRec := h.doBytes(http.MethodPost, APIPrefix+"/changes/"+chID+"/decide", "", taskP(agentID, taskID, h.memberA), agentDecideBody, writeHeaders(h.nextKey("agent-decide"), "3"))
	if agentDecideRec.Code < 400 {
		t.Fatalf("agent decide succeeded: %d %s", agentDecideRec.Code, agentDecideRec.Body.String())
	}
	e := decodeErrorBody(t, agentDecideRec)
	if e.Code != CodeHumanRequired {
		t.Fatalf("agent decide error = %+v, want HUMAN_REQUIRED", e)
	}

	// Baseline actions also hide confirm from agents and allow confirm for a human member.
	// A second initial draft after an active baseline must never advertise confirm.
	activeDraft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), nil)
	activeDraftID := activeDraft["id"].(string)
	h.passReview(t, reqID, h.memberA)
	activeBody := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines/"+activeDraftID, h.memberA, "", nil), http.StatusOK)
	if hasAction(actionsFromBody(t, activeBody), "confirm") {
		t.Fatalf("draft with active baseline exposed confirm: %#v", activeBody)
	}
	// A fresh requirement with passed review exposes confirm to an eligible human.
	eligibleReq := h.createRequirement(t, h.memberA, map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": "Eligible baseline actions",
		"owner": h.memberA, "priority": "high",
		"values": map[string]any{"category": "feature", "goal": "Let auditors export", "expected_at": "2027-01-15"},
		"roles":  []any{map[string]any{"role": "reviewer", "users": []any{h.memberA}}},
	})
	eligibleReqID := eligibleReq["id"].(string)
	baselineDraft := h.draftBaselineFull(t, eligibleReqID, fullTestBaselineSnapshot(h.memberA), nil)
	baseDraftID := baselineDraft["id"].(string)
	h.passReview(t, eligibleReqID, h.memberA)
	humanBaseBody := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines/"+baseDraftID, h.memberA, "", nil), http.StatusOK)
	if !hasAction(actionsFromBody(t, humanBaseBody), "confirm") {
		t.Fatalf("human member baseline actions missing confirm: %#v", humanBaseBody)
	}
	agentBaseRec := h.doBytes(http.MethodGet, APIPrefix+"/baselines/"+baseDraftID, "", taskP(agentID, taskID, h.memberA), nil, nil)
	agentBaseActions := actionsFromBody(t, decodeSuccess(t, agentBaseRec, http.StatusOK))
	if hasAction(agentBaseActions, "confirm") {
		t.Fatalf("agent baseline actions expose confirm: %v", agentBaseActions)
	}
	agentConfirmRec := h.doBytes(http.MethodPost, APIPrefix+"/baselines/"+baseDraftID+"/confirm", "", taskP(agentID, taskID, h.memberA), []byte(confirmBody()), writeHeaders(h.nextKey("agent-confirm"), "1"))
	if agentConfirmRec.Code < 400 || decodeErrorBody(t, agentConfirmRec).Code != CodeHumanRequired {
		t.Fatalf("agent confirm response = %d %s", agentConfirmRec.Code, agentConfirmRec.Body.String())
	}
}

func TestStaleChangeAndConcurrentDecisionMemory(t *testing.T) {
	t.Run("serial stale change cannot overwrite newer baseline", func(t *testing.T) {
		h := newBaselineHarness(t)
		req := h.setupRequirement(t, requirementConfig(t))
		reqID := req["id"].(string)
		confirmed := h.createAndConfirmBaseline(t, reqID)
		baseID := confirmed["baseline_id"].(string)

		// An active baseline blocks direct draft confirmation; changes are the only path.
		extraDraft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), nil)
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+extraDraft["id"].(string)+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("extra-confirm"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if len(h.events.Events()) != 1 {
			t.Fatalf("direct draft confirmation with active baseline emitted event")
		}

		chA := h.createChange(t, h.memberA, baseID, "standard")
		chB := h.createChange(t, h.memberA, baseID, "standard")
		chAID, chBID := chA["id"].(string), chB["id"].(string)
		h.advanceChange(t, h.memberA, chAID, 1)
		h.advanceChange(t, h.memberA, chBID, 1)

		rec = h.do(http.MethodPost, APIPrefix+"/changes/"+chAID+"/decide", h.memberA,
			jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "approve-a"}}),
			writeHeaders(h.nextKey("approve-a"), "3"))
		approvedA := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		newBaseID := approvedA["baseline_id"].(string)
		if newBaseID == "" || newBaseID == baseID || len(h.events.Events()) != 2 || len(h.events.Outbox()) != 2 {
			t.Fatalf("approve A = %#v events=%d outbox=%d", approvedA, len(h.events.Events()), len(h.events.Outbox()))
		}
		reqBefore := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		bBefore := h.getChange(t, h.memberA, chBID)

		rec = h.do(http.MethodPost, APIPrefix+"/changes/"+chBID+"/decide", h.memberA,
			jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "approve-b"}}),
			writeHeaders(h.nextKey("approve-b"), "3"))
		assertError(t, rec, http.StatusConflict, CodeRevConflict)

		reqAfter := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		if reqAfter["current_baseline"] != newBaseID || reqAfter["rev"] != reqBefore["rev"] {
			t.Fatalf("stale change moved requirement: before=%#v after=%#v", reqBefore, reqAfter)
		}
		bAfter := h.getChange(t, h.memberA, chBID)
		if bAfter["state"] != "pending_confirm" || bAfter["rev"] != bBefore["rev"] {
			t.Fatalf("stale change mutated: before=%#v after=%#v", bBefore, bAfter)
		}
		items, lerr := h.baseStore.List(t.Context(), h.tenantA, h.proj1Scope(), BaselineFilter{RequirementID: reqID})
		if lerr != nil || len(items) != 3 {
			t.Fatalf("baseline rows after stale change = %d err=%+v", len(items), lerr)
		}
		extraAfter, eerr := h.baseStore.GetByID(t.Context(), extraDraft["id"].(string))
		if eerr != nil || extraAfter.State != "draft" {
			t.Fatalf("unrelated draft mutated after stale change: %+v err=%+v", extraAfter, eerr)
		}
		current, cerr := h.baseStore.GetByID(t.Context(), newBaseID)
		if cerr != nil || current.State != "confirmed" {
			t.Fatalf("new baseline mutated by stale change: %+v err=%+v", current, cerr)
		}
		if len(h.events.Events()) != 2 || len(h.events.Outbox()) != 2 {
			t.Fatalf("stale change emitted events/outbox: %d/%d", len(h.events.Events()), len(h.events.Outbox()))
		}

		// Creation must strictly equal the current pointer; non-current and empty pointers reject.
		rec = h.do(http.MethodPost, APIPrefix+"/changes", h.memberA, jsonBody(map[string]any{
			"scope": h.proj1Scope(), "from_id": baseID, "kind": "standard", "reason": "stale source",
			"delta": map[string]any{}, "impact": map[string]any{},
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("stale-create")})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		h.reqStore.mu.Lock()
		stored := h.reqStore.records[reqID]
		stored.CurrentBaseline = ""
		h.reqStore.records[reqID] = stored
		h.reqStore.mu.Unlock()
		rec = h.do(http.MethodPost, APIPrefix+"/changes", h.memberA, jsonBody(map[string]any{
			"scope": h.proj1Scope(), "from_id": newBaseID, "kind": "standard", "reason": "empty pointer",
			"delta": map[string]any{}, "impact": map[string]any{},
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("empty-create")})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	})

	t.Run("concurrent decisions only one succeeds", func(t *testing.T) {
		h := newBaselineHarness(t)
		req := h.setupRequirement(t, requirementConfig(t))
		reqID := req["id"].(string)
		confirmed := h.createAndConfirmBaseline(t, reqID)
		baseID := confirmed["baseline_id"].(string)
		chA := h.createChange(t, h.memberA, baseID, "temporary_insertion")
		chB := h.createChange(t, h.memberA, baseID, "production_hotfix")
		chAID, chBID := chA["id"].(string), chB["id"].(string)
		h.advanceChange(t, h.memberA, chAID, 1)
		h.advanceChange(t, h.memberA, chBID, 1)
		reqBefore := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		keyA := h.nextKey("conc-a")
		keyB := h.nextKey("conc-b")

		results := make([]*httptestRecorder, 2)
		var wg sync.WaitGroup
		run := func(idx int, id, key string) {
			defer wg.Done()
			rec := h.do(http.MethodPost, APIPrefix+"/changes/"+id+"/decide", h.memberA,
				jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "conc-proof"}}),
				writeHeaders(key, "3"))
			results[idx] = &httptestRecorder{code: rec.Code, body: rec.Body.String()}
		}
		wg.Add(2)
		go run(0, chAID, keyA)
		go run(1, chBID, keyB)
		wg.Wait()

		successes, conflicts := 0, 0
		var winnerID, winnerBase string
		for i, result := range results {
			switch result.code {
			case http.StatusOK:
				successes++
				var resp struct {
					Data map[string]any `json:"data"`
				}
				mustUnmarshalJSON(t, result.body, &resp)
				winnerBase, _ = resp.Data["baseline_id"].(string)
				if i == 0 {
					winnerID = chAID
				} else {
					winnerID = chBID
				}
			case http.StatusConflict:
				conflicts++
				var resp Error
				mustUnmarshalJSON(t, result.body, &resp)
				if resp.Code != CodeRevConflict {
					t.Fatalf("concurrent loser error = %+v, want REV_CONFLICT", resp)
				}
			default:
				t.Fatalf("concurrent decision status = %d body=%s", result.code, result.body)
			}
		}
		if successes != 1 || conflicts != 1 {
			t.Fatalf("concurrent results successes=%d conflicts=%d", successes, conflicts)
		}
		reqAfter := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		if reqAfter["current_baseline"] != winnerBase || reqAfter["rev"].(float64) != reqBefore["rev"].(float64)+1 {
			t.Fatalf("concurrent pointer/rev = %#v before=%#v winner=%s", reqAfter, reqBefore, winnerBase)
		}
		if len(h.events.Events()) != 2 || len(h.events.Outbox()) != 2 {
			t.Fatalf("concurrent events/outbox = %d/%d", len(h.events.Events()), len(h.events.Outbox()))
		}
		items, lerr := h.baseStore.List(t.Context(), h.tenantA, h.proj1Scope(), BaselineFilter{RequirementID: reqID})
		if lerr != nil || len(items) != 2 {
			t.Fatalf("concurrent baseline rows = %d err=%+v", len(items), lerr)
		}
		loserID := chAID
		if winnerID == chAID {
			loserID = chBID
		}
		loser := h.getChange(t, h.memberA, loserID)
		if loser["state"] != "pending_confirm" || loser["rev"].(float64) != 3 {
			t.Fatalf("concurrent loser mutated: %#v", loser)
		}
		winner := h.getChange(t, h.memberA, winnerID)
		if winner["state"] != "confirmed" || winner["to_id"] != winnerBase {
			t.Fatalf("concurrent winner = %#v", winner)
		}
	})
}

type httptestRecorder struct {
	code int
	body string
}

func TestRequirementActionsHideBlockedBaselineTransitionMemory(t *testing.T) {
	h := newBaselineHarness(t)
	cfg := requirementConfig(t)
	cfg.States = append(cfg.States, StateDef{Code: "closed", Name: "Closed", Terminal: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
	cfg.Edges = append(cfg.Edges, EdgeDef{From: "baseline_confirmed", To: "closed", Label: "Close", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}})
	req := h.setupRequirement(t, cfg)
	reqID := req["id"].(string)
	h.createAndConfirmBaseline(t, reqID)
	req = requirementData(t, h.getRequirement(t, h.memberA, reqID))
	rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "baseline_confirmed"}), fmt.Sprint(int64(req["rev"].(float64))))
	decodeSuccess(t, rec, http.StatusOK)

	body := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID, h.memberA, "", nil), http.StatusOK)
	if !hasAction(actionsFromBody(t, body), "transition") {
		t.Fatalf("expected transition action while baseline is active: %#v", body["allowed_actions"])
	}
	h.reqStore.mu.Lock()
	stored := h.reqStore.records[reqID]
	stored.CurrentBaseline = ""
	h.reqStore.records[reqID] = stored
	h.reqStore.mu.Unlock()
	body = decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/requirements/"+reqID, h.memberA, "", nil), http.StatusOK)
	if hasAction(actionsFromBody(t, body), "transition") {
		t.Fatalf("transition action exposed without current baseline: %#v", body["allowed_actions"])
	}
	current := requirementData(t, h.getRequirement(t, h.memberA, reqID))
	rec = h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA,
		jsonBody(map[string]any{"to": "closed"}), fmt.Sprint(int64(current["rev"].(float64))))
	assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
}

func TestAgentCannotConfirmOrDecideMemory(t *testing.T) {
	h := newBaselineHarness(t)
	req := h.setupRequirement(t, requirementConfig(t))
	reqID := req["id"].(string)
	agentID := testUUID(t, 9601)
	taskID := testUUID(t, 9602)
	h.dir.AddAgent(AgentRecord{ID: agentID, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA1, ManagerUserID: h.memberA})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskID, AgentID: agentID, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: time.Now().Add(time.Hour)})
	for i, perm := range []Permission{PermBaselineRead, PermBaselineCreate, PermBaselineConfirm, PermChangeRead, PermChangeCreate, PermChangeUpdate, PermChangeDecide} {
		h.policies.Add(Policy{ID: testUUID(t, 9610+i), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: perm, SubjectKind: SubjectAgent, SubjectID: agentID, Effect: EffectAllow})
	}
	draftBody := []byte(jsonBody(map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed", "snapshot": fullTestBaselineSnapshot(h.memberA),
	}))
	createRec := h.doBytes(http.MethodPost, APIPrefix+"/baselines", "", taskP(agentID, taskID, h.memberA), draftBody, map[string]string{HeaderIdempotencyKey: h.nextKey("agent-draft")})
	draft := requirementData(t, decodeSuccess(t, createRec, http.StatusCreated))
	draftID := draft["id"].(string)
	h.passReview(t, reqID, h.memberA)
	confirmRec := h.doBytes(http.MethodPost, APIPrefix+"/baselines/"+draftID+"/confirm", "", taskP(agentID, taskID, h.memberA), []byte(confirmBody()), writeHeaders(h.nextKey("agent-confirm"), "1"))
	if confirmRec.Code != http.StatusForbidden || decodeErrorBody(t, confirmRec).Code != CodeHumanRequired {
		t.Fatalf("agent confirm = %d %s", confirmRec.Code, confirmRec.Body.String())
	}
	if len(h.events.Events()) != 0 {
		t.Fatalf("agent confirm emitted event")
	}
	// Start a change as the human owner and verify agent decide is rejected.
	rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+draftID+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("human-confirm"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	baseID := draftID
	changeRec := h.doBytes(http.MethodPost, APIPrefix+"/changes", "", taskP(agentID, taskID, h.memberA), []byte(jsonBody(map[string]any{
		"scope": h.proj1Scope(), "from_id": baseID, "kind": "standard", "reason": "Agent change",
		"delta": map[string]any{}, "impact": map[string]any{},
	})), map[string]string{HeaderIdempotencyKey: h.nextKey("agent-change")})
	change := requirementData(t, decodeSuccess(t, changeRec, http.StatusCreated))
	changeID := change["id"].(string)
	h.advanceChange(t, h.memberA, changeID, 1)
	decideRec := h.doBytes(http.MethodPost, APIPrefix+"/changes/"+changeID+"/decide", "", taskP(agentID, taskID, h.memberA),
		[]byte(jsonBody(map[string]any{"result": "approved", "proof": map[string]any{"type": "file", "ref": "agent-decide"}})), writeHeaders(h.nextKey("agent-decide2"), "3"))
	if decideRec.Code != http.StatusForbidden || decodeErrorBody(t, decideRec).Code != CodeHumanRequired {
		t.Fatalf("agent decide = %d %s", decideRec.Code, decideRec.Body.String())
	}
	if len(h.events.Events()) != 1 {
		t.Fatalf("agent decide emitted event")
	}
}
