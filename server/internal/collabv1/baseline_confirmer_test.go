package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func baselineGateConfig(t *testing.T, mode string, roles ...string) TemplateConfig {
	t.Helper()
	cfg := requirementConfig(t)
	if len(roles) == 0 {
		roles = []string{"reviewer"}
	}
	cfg.Gates = []GateDef{{
		Stage: baselineReviewStage, Name: "Baseline review", Roles: roles,
		CountersignMode: mode, ReturnTo: GateReturnCurrent,
	}}
	return cfg
}

func (h *baselineHarness) createGateRequirement(t *testing.T, title, owner string, assignments ...RequirementRole) string {
	t.Helper()
	payload := map[string]any{
		"scope": h.proj1Scope(), "type": "requirement", "title": title,
		"owner": owner, "priority": "high",
		"values": map[string]any{"category": "feature", "goal": "Let auditors export", "expected_at": "2027-01-15"},
	}
	if len(assignments) > 0 {
		roles := make([]any, 0, len(assignments))
		for _, assignment := range assignments {
			users := make([]any, 0, len(assignment.Users))
			for _, user := range assignment.Users {
				users = append(users, user)
			}
			roles = append(roles, map[string]any{"role": assignment.Role, "users": users})
		}
		payload["roles"] = roles
	}
	req := h.createRequirement(t, h.memberA, payload)
	return req["id"].(string)
}

func (h *baselineHarness) seedConfirmerBinding(t *testing.T, scope Scope, role, mode string, users ...string) {
	t.Helper()
	ctx := context.Background()
	admin := serviceIdentity(h.tenantA, h.adminA)
	orgView, aerr := h.rt.people.CreateOrg(ctx, admin, scope, OrgCreateRequest{Scope: &scope, Name: "Baseline reviewers"})
	requireNoServiceError(t, aerr)
	orgID, err := uuid.Parse(orgView.ID)
	if err != nil {
		t.Fatalf("parse org id: %v", err)
	}
	orgRev := orgView.Rev
	for i, user := range users {
		rank := i
		primary := i == 0
		member, aerr := h.rt.people.AddMember(ctx, admin, scope, orgID, MemberCreateRequest{
			User: user, Role: role, Rank: &rank, Primary: &primary,
		}, orgRev)
		requireNoServiceError(t, aerr)
		orgRev = member.Rev
	}
	_, aerr = h.rt.people.CreateBinding(ctx, admin, scope, BindingCreateRequest{
		Scope: &scope, Org: orgView.ID, Role: role, Mode: mode,
	})
	requireNoServiceError(t, aerr)
}

func (h *baselineHarness) draftBaselineFullResponse(t *testing.T, reqID string, snapshot map[string]any, accepts any) (map[string]any, []string) {
	t.Helper()
	payload := map[string]any{
		"scope": h.proj1Scope(), "requirement_id": reqID, "target": "baseline_confirmed", "snapshot": snapshot,
	}
	if accepts != nil {
		payload["acceptance_refs"] = accepts
	}
	rec := h.do(http.MethodPost, APIPrefix+"/baselines", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("bl-create"), ""))
	body := decodeSuccess(t, rec, http.StatusCreated)
	return requirementData(t, body), actionsFromBody(t, body)
}

func baselineActionsForUser(t *testing.T, h *baselineHarness, user, baselineID string) []string {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/baselines/"+baselineID, user, "", nil)
	return actionsFromBody(t, decodeSuccess(t, rec, http.StatusOK))
}

func assertBaselineUnchanged(t *testing.T, h *baselineHarness, reqID, baselineID string, wantEvents int) {
	t.Helper()
	req := requirementData(t, h.getRequirement(t, h.memberA, reqID))
	if req["current_baseline"] != nil {
		t.Fatalf("failed confirmation moved current_baseline: %#v", req["current_baseline"])
	}
	b, err := h.baseStore.GetByID(context.Background(), baselineID)
	if err != nil || b.State != "draft" || b.No != 0 || b.Rev != 1 {
		t.Fatalf("failed confirmation mutated baseline: %+v err=%+v", b, err)
	}
	if len(h.events.Events()) != wantEvents || len(h.events.Outbox()) != wantEvents {
		t.Fatalf("failed confirmation events/outbox = %d/%d, want %d", len(h.events.Events()), len(h.events.Outbox()), wantEvents)
	}
}

func TestBaselineConfirmerCountersignAndResolutionMemory(t *testing.T) {
	t.Run("all requires every resolved confirmer and confirms once", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "All baseline workflow", baselineGateConfig(t, GateModeAll))
		reqID := h.createGateRequirement(t, "All confirmer baseline", h.adminA, RequirementRole{Role: "reviewer", Users: []string{h.memberA, h.leadA}})
		draft, createActions := h.draftBaselineFullResponse(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		if hasAction(createActions, "confirm") {
			t.Fatalf("creation response exposed confirm before review: %v", createActions)
		}
		h.passReview(t, reqID, h.memberA)
		if hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("confirm exposed before all countersign evidence")
		}
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("all-missing"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		assertBaselineUnchanged(t, h, reqID, id, 0)

		h.passReview(t, reqID, h.leadA)
		if hasAction(baselineActionsForUser(t, h, h.adminA, id), "confirm") {
			t.Fatalf("owner outside resolved candidates saw confirm")
		}
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.adminA, confirmBody(), writeHeaders(h.nextKey("all-owner"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
		assertBaselineUnchanged(t, h, reqID, id, 0)

		if !hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("eligible confirmer missing confirm after all countersigns")
		}
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("all-ok"), "1"))
		confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if confirmed["baseline_id"] != id || len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("confirmed=%#v events=%d outbox=%d", confirmed, len(h.events.Events()), len(h.events.Outbox()))
		}
		reqAfter := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		// A second confirmation must not take effect again.
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.leadA, confirmBody(), writeHeaders(h.nextKey("all-again"), "1"))
		assertError(t, rec, http.StatusConflict, CodeRevConflict)
		// Use the baseline's new rev from GET to exercise the state gate as well.
		afterBody := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/baselines/"+id, h.leadA, "", nil), http.StatusOK)
		afterRev := int64(afterBody["data"].(map[string]any)["rev"].(float64))
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.leadA, confirmBody(), writeHeaders(h.nextKey("all-again3"), fmt.Sprint(afterRev)))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		reqAfterSecond := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		if reqAfterSecond["current_baseline"] != id || reqAfterSecond["rev"] != reqAfter["rev"] {
			t.Fatalf("second confirmation changed requirement: before=%#v after=%#v", reqAfter, reqAfterSecond)
		}
		if len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("second confirmation emitted events/outbox: %d/%d", len(h.events.Events()), len(h.events.Outbox()))
		}
	})

	t.Run("any accepts one eligible confirmer", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Any baseline workflow", baselineGateConfig(t, GateModeAny))
		reqID := h.createGateRequirement(t, "Any confirmer baseline", h.adminA, RequirementRole{Role: "reviewer", Users: []string{h.memberA, h.leadA}})
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		if hasAction(baselineActionsForUser(t, h, h.adminA, id), "confirm") {
			t.Fatalf("non-candidate owner saw confirm for any gate")
		}
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("any-ok"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
		if len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("any countersign events/outbox = %d/%d", len(h.events.Events()), len(h.events.Outbox()))
		}
	})

	t.Run("sequential rejects out-of-order reviews and confirms in order", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Sequential baseline workflow", baselineGateConfig(t, GateModeSequential))
		reqID := h.createGateRequirement(t, "Sequential confirmer baseline", h.adminA, RequirementRole{Role: "reviewer", Users: []string{h.memberA, h.leadA}})
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.leadA)
		h.passReview(t, reqID, h.memberA)
		if hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("confirm exposed for out-of-order sequential evidence")
		}
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("seq-bad"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		assertBaselineUnchanged(t, h, reqID, id, 0)

		// Re-approval after the first signer restores the configured order.
		h.passReview(t, reqID, h.leadA)
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("seq-ok"), "1"))
		confirmed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		if confirmed["baseline_id"] != id || len(h.events.Events()) != 1 {
			t.Fatalf("sequential confirmation = %#v events=%d", confirmed, len(h.events.Events()))
		}
	})

	t.Run("scope binding fallback maps only permitted humans", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Org fallback baseline workflow", baselineGateConfig(t, GateModeAll))
		// The requirement has no role assignments or nominations; resolve through a
		// workspace-scope people organization binding.
		reqID := h.createGateRequirement(t, "Org fallback baseline", h.adminA)
		wsScope := h.ws1Scope()
		h.seedConfirmerBinding(t, wsScope, "reviewer", shared.BindingModeAll, h.memberA, h.leadA)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("org-missing"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeEvidenceRequired)
		assertBaselineUnchanged(t, h, reqID, id, 0)
		h.passReview(t, reqID, h.leadA)
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.leadA, confirmBody(), writeHeaders(h.nextKey("org-ok"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
		if len(h.events.Events()) != 1 {
			t.Fatalf("org fallback events=%d", len(h.events.Events()))
		}
	})

	t.Run("blocks unmapped role and forbidden candidate", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Blocked confirmer workflow", baselineGateConfig(t, GateModeAll))
		reqID := h.createGateRequirement(t, "Unmapped baseline", h.memberA)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		if hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("confirm exposed for unmapped confirmer role")
		}
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("unmapped"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
		assertBaselineUnchanged(t, h, reqID, id, 0)

		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Forbidden confirmer workflow", baselineGateConfig(t, GateModeAll))
		req2ID := h.createGateRequirement(t, "Forbidden baseline", h.adminA, RequirementRole{Role: "reviewer", Users: []string{h.memberA, h.leadA}})
		h.policies.Add(Policy{ID: testUUID(t, 9701), TenantID: h.tenantA, Scope: h.proj1Scope(), Action: PermBaselineConfirm, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
		draft2 := h.draftBaselineFull(t, req2ID, fullTestBaselineSnapshot(h.memberA), []any{})
		id2 := draft2["id"].(string)
		h.passReview(t, req2ID, h.memberA)
		h.passReview(t, req2ID, h.leadA)
		if hasAction(baselineActionsForUser(t, h, h.leadA, id2), "confirm") {
			t.Fatalf("confirm exposed when a resolved candidate lacks baseline.confirm")
		}
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id2+"/confirm", h.leadA, confirmBody(), writeHeaders(h.nextKey("forbidden"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
		assertBaselineUnchanged(t, h, req2ID, id2, 0)
	})
}

func TestBaselineConfirmRejectedPreservesActiveBaselineMemory(t *testing.T) {
	for _, tc := range []struct {
		name   string
		lock   bool
		status int
		code   string
	}{
		{name: "archived requirement", status: http.StatusUnprocessableEntity, code: CodeInvalidEdge},
		{name: "handover lock", lock: true, status: http.StatusConflict, code: CodeHandoverLocked},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newBaselineHarness(t)
			reqID := h.setupRequirement(t, requirementConfig(t))["id"].(string)
			b1 := h.createAndConfirmBaseline(t, reqID)
			b1ID := b1["baseline_id"].(string)
			b2 := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
			b2ID := b2["id"].(string)
			reqBefore, err := h.reqStore.GetByID(context.Background(), reqID)
			if err != nil {
				t.Fatalf("get requirement: %+v", err)
			}
			eventsBefore := len(h.events.Events())
			if tc.lock {
				if _, lerr := h.reqStore.AcquireHandoverLock(context.Background(), h.tenantA, reqID, testUUID(t, 9911), h.adminA, h.baseSvc.now()); lerr != nil {
					t.Fatalf("acquire handover lock: %+v", lerr)
				}
			} else {
				if _, aerr := h.reqStore.Archive(context.Background(), h.tenantA, reqID, reqBefore.Rev, h.adminA, h.baseSvc.now()); aerr != nil {
					t.Fatalf("archive requirement: %+v", aerr)
				}
			}
			rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+b2ID+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("rejected-confirm"), "1"))
			assertError(t, rec, tc.status, tc.code)
			b1After, err := h.baseStore.GetByID(context.Background(), b1ID)
			if err != nil {
				t.Fatalf("get b1: %+v", err)
			}
			b2After, err := h.baseStore.GetByID(context.Background(), b2ID)
			if err != nil {
				t.Fatalf("get b2: %+v", err)
			}
			reqAfter, err := h.reqStore.GetByID(context.Background(), reqID)
			if err != nil {
				t.Fatalf("get requirement after: %+v", err)
			}
			if b1After.State != "confirmed" || b2After.State != "draft" || reqAfter.CurrentBaseline != b1ID {
				t.Fatalf("rejected confirm mutated baseline state: b1=%q b2=%q pointer=%q", b1After.State, b2After.State, reqAfter.CurrentBaseline)
			}
			if len(h.events.Events()) != eventsBefore {
				t.Fatalf("rejected confirm emitted events: before=%d after=%d", eventsBefore, len(h.events.Events()))
			}
		})
	}
}

func TestBaselineAllowedActionsMatchConfirmationMemory(t *testing.T) {
	t.Run("no enabled gate uses owner and checks review and current pointer", func(t *testing.T) {
		h := newBaselineHarness(t)
		cfg := requirementConfig(t)
		cfg.Gates = []GateDef{{
			Stage: baselineReviewStage, Name: "Disabled baseline review", Enabled: boolPtr(false),
			Roles: []string{"approver"}, CountersignMode: GateModeAll, ReturnTo: GateReturnCurrent,
		}}
		for i := range cfg.Acceptances {
			if cfg.Acceptances[i].ReturnTo == baselineReviewStage {
				cfg.Acceptances[i].ReturnTo = AcceptanceReturnResubmit
			}
		}
		reqID := h.setupRequirement(t, cfg)["id"].(string)
		first, firstCreateActions := h.draftBaselineFullResponse(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		firstID := first["id"].(string)
		if hasAction(firstCreateActions, "confirm") {
			t.Fatalf("creation response exposed confirm without review: %v", firstCreateActions)
		}
		h.passReview(t, reqID, h.memberA)
		if !hasAction(baselineActionsForUser(t, h, h.memberA, firstID), "confirm") {
			t.Fatalf("owner missing confirm after passed review")
		}
		// A non-owner member with baseline.confirm must not see confirm when no gate exists.
		if actions := baselineActionsForUser(t, h, h.leadA, firstID); hasAction(actions, "confirm") {
			t.Fatalf("non-owner member saw confirm: %v", actions)
		}
		rec := h.do(http.MethodPost, APIPrefix+"/baselines/"+firstID+"/confirm", h.leadA, confirmBody(), writeHeaders(h.nextKey("nonowner"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)

		second := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		secondID := second["id"].(string)
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+firstID+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("owner-ok"), "1"))
		decodeSuccess(t, rec, http.StatusOK)
		if actions := baselineActionsForUser(t, h, h.memberA, secondID); hasAction(actions, "confirm") {
			t.Fatalf("draft with active baseline saw confirm: %v", actions)
		}
		reqBefore := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+secondID+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("active-ptr"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		reqAfter := requirementData(t, h.getRequirement(t, h.memberA, reqID))
		if reqAfter["current_baseline"] != firstID || reqAfter["rev"] != reqBefore["rev"] || len(h.events.Events()) != 1 || len(h.events.Outbox()) != 1 {
			t.Fatalf("active pointer failure mutated state: before=%#v after=%#v events=%d", reqBefore, reqAfter, len(h.events.Events()))
		}
		third, thirdCreateActions := h.draftBaselineFullResponse(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		if hasAction(thirdCreateActions, "confirm") {
			t.Fatalf("creation response exposed confirm with active baseline: %v", thirdCreateActions)
		}
		if actions := baselineActionsForUser(t, h, h.memberA, third["id"].(string)); hasAction(actions, "confirm") {
			t.Fatalf("detail exposed confirm with active baseline: %v", actions)
		}
	})

	t.Run("gate hides confirm for owner outside candidates and incomplete evidence", func(t *testing.T) {
		h := newBaselineHarness(t)
		h.createActiveConfig(t, h.adminA, h.proj1Scope(), "requirement", "Baseline actions gate", baselineGateConfig(t, GateModeAll))
		reqID := h.createGateRequirement(t, "Gate actions baseline", h.adminA, RequirementRole{Role: "reviewer", Users: []string{h.memberA, h.leadA}})
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		if actions := baselineActionsForUser(t, h, h.memberA, id); hasAction(actions, "confirm") {
			t.Fatalf("eligible confirmer saw confirm with missing countersign: %v", actions)
		}
		h.passReview(t, reqID, h.leadA)
		if actions := baselineActionsForUser(t, h, h.adminA, id); hasAction(actions, "confirm") {
			t.Fatalf("owner outside candidates saw confirm: %v", actions)
		}
		if !hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("eligible confirmer missing confirm after complete evidence")
		}
		// Read-only action evaluation must not write resolution audit rows.
		before := 0
		for _, rec := range h.audit.Records() {
			if rec.Action == string(PermBindingRead) && rec.TargetType == "requirement" {
				before++
			}
		}
		_ = baselineActionsForUser(t, h, h.memberA, id)
		after := 0
		for _, rec := range h.audit.Records() {
			if rec.Action == string(PermBindingRead) && rec.TargetType == "requirement" {
				after++
			}
		}
		if after != before {
			t.Fatalf("allowed_actions wrote resolution audit rows: before=%d after=%d", before, after)
		}
	})

	t.Run("closed state hides confirm", func(t *testing.T) {
		h := newBaselineHarness(t)
		cfg := baselineGateConfig(t, GateModeAll)
		cfg.States = append(cfg.States, StateDef{Code: "closed", Name: "Closed", Terminal: true, EditableFields: []string{"title"}, VisibleFields: []string{"title"}})
		cfg.Edges = append(cfg.Edges, EdgeDef{From: "draft", To: "closed", Label: "Close", RequiredFields: []string{}, Defaults: map[string]any{}, EditableFields: []string{"title"}})
		req := h.setupRequirement(t, cfg)
		reqID := req["id"].(string)
		draft := h.draftBaselineFull(t, reqID, fullTestBaselineSnapshot(h.memberA), []any{})
		id := draft["id"].(string)
		h.passReview(t, reqID, h.memberA)
		if !hasAction(baselineActionsForUser(t, h, h.memberA, id), "confirm") {
			t.Fatalf("owner missing confirm in draft state")
		}
		rec := h.mutatingDo(t, http.MethodPost, APIPrefix+"/requirements/"+reqID+"/transition", h.memberA, jsonBody(map[string]any{"to": "closed"}), fmt.Sprint(int64(req["rev"].(float64))))
		decodeSuccess(t, rec, http.StatusOK)
		if actions := baselineActionsForUser(t, h, h.memberA, id); hasAction(actions, "confirm") {
			t.Fatalf("closed requirement exposed confirm: %v", actions)
		}
		rec = h.do(http.MethodPost, APIPrefix+"/baselines/"+id+"/confirm", h.memberA, confirmBody(), writeHeaders(h.nextKey("closed-confirm"), "1"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	})
}

func TestResolveForPermissionBaselineConfirm(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Baseline reviewers")
	f.addMember(org.ID, org.Rev, f.member, "reviewer", 0, false)
	f.createBinding(f.projScope, org.ID, "reviewer", shared.BindingModeAll)

	// A gate.vote deny must not block baseline confirmation: the trusted
	// action is baseline.confirm, not gate.vote.
	f.h.policies.Add(Policy{ID: testUUID(t, 9801), TenantID: f.h.tenantA, Scope: f.projScope, Action: PermGateVote, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny})
	view, aerr := f.svc.ResolveForPermission(f.ctx, f.member, f.projScope, ResolveRequest{
		Req: f.h.reqA, Stage: baselineReviewStage, Role: "reviewer",
	}, PermBaselineConfirm)
	requireNoServiceError(t, aerr)
	if strings.Join(view.Users, ",") != f.member.UserID {
		t.Fatalf("baseline.confirm resolution users = %+v", view)
	}

	registry := NewGateConfigRegistry()
	requireNoServiceError(t, registry.SetGateConfig(f.projScope, f.h.reqA, baselineReviewStage, "reviewer", GateConfig{Action: PermBaselineConfirm}))
	svc := NewPeopleService(f.h.rt.Authorizer(), f.store, registry, f.reqs, f.svc.now)
	view, aerr = svc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{
		Req: f.h.reqA, Stage: baselineReviewStage, Role: "reviewer",
	})
	requireNoServiceError(t, aerr)
	if strings.Join(view.Users, ",") != f.member.UserID {
		t.Fatalf("trusted gate action baseline.confirm resolution users = %+v", view)
	}

	f.h.policies.Add(Policy{ID: testUUID(t, 9802), TenantID: f.h.tenantA, Scope: f.projScope, Action: PermBaselineConfirm, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny})
	_, aerr = f.svc.ResolveForPermission(f.ctx, f.member, f.projScope, ResolveRequest{
		Req: f.h.reqA, Stage: baselineReviewStage, Role: "reviewer",
	}, PermBaselineConfirm)
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
}
