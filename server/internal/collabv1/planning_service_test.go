package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func planningUser(tenantID, userID string) Identity {
	return Identity{TenantID: tenantID, UserID: userID, EffectiveUserID: userID, ActorType: authz.ActorUser, Source: authz.SourceJWT}
}

func planningRawJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal raw json: %v", err)
	}
	return json.RawMessage(b)
}

func newPlanningServiceForTest(t *testing.T) (*testHarness, *PlanningService, *MemoryPlanningStore, *time.Time) {
	t.Helper()
	h := newHarness(t)
	store := NewMemoryPlanningStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	svc := NewPlanningService(h.rt.Authorizer(), store, h.reqs, h.contents, func() time.Time { return now })
	return h, svc, store, &now
}

func TestPlanningIterationGoalRequirementsAndAtomicRollback(t *testing.T) {
	h, svc, store, now := newPlanningServiceForTest(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

	// A failure on a later item rolls back the entire create: no row, event or
	// outbox record is left behind.
	h.reqs.setTransform(func(_ int, info RequirementInfo) (RequirementInfo, *Error) {
		if info.ID.String() == h.reqA2 {
			return RequirementInfo{}, ErrNotFound()
		}
		return info, nil
	})
	createReq := IterationCreateRequest{
		Scope:          &wsScope,
		Name:           planningRawJSON(t, "Sprint 1"),
		Goal:           planningRawJSON(t, "Ship iteration basics"),
		RequirementIDs: planningRawJSON(t, []string{h.reqA, h.reqA2}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	}
	if _, aerr := svc.CreateIteration(ctx, admin, wsScope, createReq); aerr == nil || aerr.Code != CodeNotFound {
		t.Fatalf("create with failing requirement = %+v, want 404 NOT_FOUND", aerr)
	}
	if got := len(store.Events()); got != 0 {
		t.Fatalf("failed create left %d events, want 0", got)
	}
	if got := len(store.Outbox()); got != 0 {
		t.Fatalf("failed create left %d outbox rows, want 0", got)
	}
	rows, aerr := store.ListIterations(ctx, IterationFilter{TenantID: mustUUID(t, h.tenantA), Scope: sharedScopeForTest(t, wsScope), Limit: 10})
	if aerr != nil || len(rows) != 0 {
		t.Fatalf("failed create persisted rows=%v err=%+v", rows, aerr)
	}

	// Successful create persists ordered associations, defaults goal and
	// three-week end_at, and writes the complete master into the event.
	h.reqs.setTransform(nil)
	view, aerr := svc.CreateIteration(ctx, admin, wsScope, createReq)
	if aerr != nil {
		t.Fatalf("create iteration: %+v", aerr)
	}
	if view.Goal != "Ship iteration basics" {
		t.Errorf("goal = %q", view.Goal)
	}
	if len(view.RequirementIDs) != 2 || view.RequirementIDs[0] != h.reqA || view.RequirementIDs[1] != h.reqA2 {
		t.Errorf("requirement_ids = %#v", view.RequirementIDs)
	}
	if view.EndAt != start.Add(21*24*time.Hour).Format(RFC3339) {
		t.Errorf("end_at = %q, want default three weeks", view.EndAt)
	}
	events := store.Events()
	if len(events) != 1 || len(store.Outbox()) != 1 {
		t.Fatalf("events=%d outbox=%d, want 1 and 1", len(events), len(store.Outbox()))
	}
	master := events[0].Payload["master"].(map[string]any)
	if master["goal"] != "Ship iteration basics" || master["name"] != "Sprint 1" {
		t.Errorf("event master fields = %#v", master)
	}
	ids := master["requirement_ids"].([]any)
	if len(ids) != 2 || ids[0] != h.reqA || ids[1] != h.reqA2 {
		t.Errorf("event requirement_ids = %#v", ids)
	}
	parentRefs := events[0].Payload["parent_refs"].(map[string]any)
	if parentRefs["release"] != nil || len(parentRefs["iterations"].([]any)) != 0 || len(parentRefs["stories"].([]any)) != 0 {
		t.Errorf("iteration parent_refs = %#v", parentRefs)
	}

	// Omitted goal and requirement_ids default on a second create.
	view2, aerr := svc.CreateIteration(ctx, admin, wsScope, IterationCreateRequest{
		Scope:   &wsScope,
		Name:    planningRawJSON(t, "Sprint 2"),
		StartAt: planningRawJSON(t, start.Add(24*time.Hour).Format(time.RFC3339)),
	})
	if aerr != nil {
		t.Fatalf("create iteration defaults: %+v", aerr)
	}
	if view2.Goal != "" || view2.RequirementIDs == nil || len(view2.RequirementIDs) != 0 {
		t.Errorf("defaults goal=%q requirement_ids=%#v", view2.Goal, view2.RequirementIDs)
	}

	// Explicit null and duplicates are rejected.
	for name, raw := range map[string]json.RawMessage{
		"goal":            json.RawMessage(`null`),
		"requirement_ids": json.RawMessage(`null`),
	} {
		req := IterationCreateRequest{
			Scope:   &wsScope,
			Name:    planningRawJSON(t, "Bad"),
			StartAt: planningRawJSON(t, start.Format(time.RFC3339)),
		}
		if name == "goal" {
			req.Goal = raw
		} else {
			req.RequirementIDs = raw
		}
		_, aerr := svc.CreateIteration(ctx, admin, wsScope, req)
		if aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != name {
			t.Errorf("create null %s = %+v, want INVALID_FIELD(field=%s)", name, aerr, name)
		}
	}
	dupReq := IterationCreateRequest{
		Scope:          &wsScope,
		Name:           planningRawJSON(t, "Bad"),
		RequirementIDs: planningRawJSON(t, []string{h.reqA, h.reqA}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	}
	if _, aerr := svc.CreateIteration(ctx, admin, wsScope, dupReq); aerr == nil || aerr.Field != "requirement_ids" {
		t.Errorf("duplicate requirement_ids = %+v", aerr)
	}

	// PATCH omitted fields stay unchanged; the array is replaced as a whole and
	// [] clears it. Unseen references are filtered on reads and block replacing
	// the original set.
	iterID := mustUUID(t, view.ID)
	existing, aerr := store.GetIteration(ctx, iterID)
	if aerr != nil {
		t.Fatalf("load iteration: %+v", aerr)
	}
	existing.RequirementIDs = []uuid.UUID{mustUUID(t, h.reqA), mustUUID(t, h.reqA2)}
	store.mu.Lock()
	store.iterations[iterID] = cloneIteration(existing)
	store.mu.Unlock()
	lead := planningUser(h.tenantA, h.leadA)
	patchGoal := IterationPatchRequest{Goal: planningRawJSON(t, "")}
	if view, aerr = svc.PatchIteration(ctx, admin, wsScope, iterID, patchGoal, 1); aerr != nil {
		t.Fatalf("patch goal: %+v", aerr)
	}
	if view.Name != "Sprint 1" || view.Goal != "" || len(view.RequirementIDs) != 2 {
		t.Errorf("patched defaults = %#v", view)
	}
	clearReq := IterationPatchRequest{RequirementIDs: json.RawMessage(`[]`)}
	if view, aerr = svc.PatchIteration(ctx, admin, wsScope, iterID, clearReq, 2); aerr != nil {
		t.Fatalf("clear requirements: %+v", aerr)
	}
	if len(view.RequirementIDs) != 0 {
		t.Errorf("cleared requirement_ids = %#v", view.RequirementIDs)
	}
	replaceReq := IterationPatchRequest{RequirementIDs: planningRawJSON(t, []string{h.reqA})}
	if view, aerr = svc.PatchIteration(ctx, admin, wsScope, iterID, replaceReq, 3); aerr != nil {
		t.Fatalf("replace requirements: %+v", aerr)
	}
	if len(view.RequirementIDs) != 1 || view.RequirementIDs[0] != h.reqA {
		t.Errorf("replaced requirement_ids = %#v", view.RequirementIDs)
	}

	// Seed an unreadable private-project reference: a non-member caller reads
	// only visible refs and cannot replace the stored set.
	iterID2 := mustUUID(t, view2.ID)
	stored2, aerr := store.GetIteration(ctx, iterID2)
	if aerr != nil {
		t.Fatalf("load second iteration: %+v", aerr)
	}
	stored2.RequirementIDs = []uuid.UUID{mustUUID(t, h.reqA), mustUUID(t, h.reqPriv)}
	store.mu.Lock()
	store.iterations[iterID2] = cloneIteration(stored2)
	store.mu.Unlock()
	leadView, aerr := svc.GetIteration(ctx, lead, wsScope, iterID2)
	if aerr != nil {
		t.Fatalf("lead get iteration: %+v", aerr)
	}
	if len(leadView.RequirementIDs) != 1 || leadView.RequirementIDs[0] != h.reqA {
		t.Errorf("lead filtered requirement_ids = %#v", leadView.RequirementIDs)
	}
	adminView, aerr := svc.GetIteration(ctx, admin, wsScope, iterID2)
	if aerr != nil || len(adminView.RequirementIDs) != 2 {
		t.Errorf("admin requirement_ids = %#v err=%+v", adminView.RequirementIDs, aerr)
	}
	beforeEvents := len(store.Events())
	if _, aerr := svc.PatchIteration(ctx, lead, wsScope, iterID2, IterationPatchRequest{RequirementIDs: planningRawJSON(t, []string{h.reqA})}, 1); aerr == nil || aerr.Code != CodeDenied {
		t.Errorf("lead replace with unreadable existing ref = %+v, want 403 DENIED", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("rejected replace emitted an event")
	}
	still, _ := store.GetIteration(ctx, iterID2)
	if len(still.RequirementIDs) != 2 {
		t.Errorf("rejected replace mutated stored refs = %#v", still.RequirementIDs)
	}

	// Replacing while a later target ref fails validation rolls back the whole
	// mutation including stored associations and event sequence.
	h.reqs.setTransform(func(_ int, info RequirementInfo) (RequirementInfo, *Error) {
		if info.ID.String() == h.reqA2 {
			return RequirementInfo{}, ErrNotFound()
		}
		return info, nil
	})
	beforeEvents = len(store.Events())
	if _, aerr := svc.PatchIteration(ctx, admin, wsScope, iterID, IterationPatchRequest{RequirementIDs: planningRawJSON(t, []string{h.reqA, h.reqA2})}, 4); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("replace with missing requirement = %+v, want 404", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("failed replace emitted event")
	}
	afterFailed, _ := store.GetIteration(ctx, iterID)
	if afterFailed.Rev != 4 || len(afterFailed.RequirementIDs) != 1 {
		t.Errorf("failed replace mutated row: rev=%d refs=%#v", afterFailed.Rev, afterFailed.RequirementIDs)
	}
	h.reqs.setTransform(nil)

	// Scope change re-checks all existing edges before mutation and is locked
	// after sync without changing data or emitting an event.
	_ = now
	projA := h.projAScope()
	iterID3, aerr := store.CreateIteration(ctx, Iteration{
		RecordMeta:     mustRecordMeta(t, h.tenantA, sharedScopeForTest(t, wsScope), mustUUID(t, h.adminA), *now),
		Name:           "Scoped",
		RequirementIDs: []uuid.UUID{mustUUID(t, h.reqA), mustUUID(t, h.reqPriv)},
		StartAt:        start,
		EndAt:          start.Add(21 * 24 * time.Hour),
	}, PlanningEventSpec{Action: PlanningActionCreated, Actor: eventActorFromIdentity(admin, mustUUID(t, h.adminA))}, nil)
	if aerr != nil {
		t.Fatalf("seed iteration: %+v", aerr)
	}
	beforeEvents = len(store.Events())
	if _, aerr := svc.PatchIteration(ctx, admin, wsScope, iterID3.ID, IterationPatchRequest{Scope: planningRawJSON(t, projA)}, 1); aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Errorf("scope change not covering private requirement = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("failed scope change emitted event")
	}
	syncedAt := *now
	seeded, _ := store.GetIteration(ctx, iterID3.ID)
	seeded.SyncedAt = &syncedAt
	seeded.RequirementIDs = []uuid.UUID{mustUUID(t, h.reqA)}
	store.mu.Lock()
	store.iterations[iterID3.ID] = cloneIteration(seeded)
	store.mu.Unlock()
	beforeEvents = len(store.Events())
	if _, aerr := svc.PatchIteration(ctx, admin, wsScope, iterID3.ID, IterationPatchRequest{Scope: planningRawJSON(t, projA)}, 1); aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "scope" {
		t.Errorf("scope change after sync = %+v, want 400 INVALID_FIELD(field=scope)", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("locked scope change emitted event")
	}
	locked, _ := store.GetIteration(ctx, iterID3.ID)
	if locked.Rev != 1 || shared.ScopeKind(locked.ScopeKind) != sharedScopeForTest(t, wsScope).Kind {
		t.Errorf("locked scope change mutated row: rev=%d kind=%s", locked.Rev, locked.ScopeKind)
	}
	// Clear synced_at and change scope successfully, preserving refs and edges.
	locked.SyncedAt = nil
	store.mu.Lock()
	store.iterations[iterID3.ID] = cloneIteration(locked)
	store.mu.Unlock()
	scopedView, aerr := svc.PatchIteration(ctx, admin, wsScope, iterID3.ID, IterationPatchRequest{Scope: planningRawJSON(t, projA)}, 1)
	if aerr != nil {
		t.Fatalf("scope change: %+v", aerr)
	}
	if scopedView.Scope.ProjectID != h.projA || scopedView.Rev != 2 || len(scopedView.RequirementIDs) != 1 {
		t.Errorf("scope changed view = %#v", scopedView)
	}
	lastEvent := store.Events()[len(store.Events())-1]
	if lastEvent.Payload["action"] != PlanningActionScopeChanged || lastEvent.Payload["master"].(map[string]any)["scope"].(map[string]any)["kind"] != "project" {
		t.Errorf("scope change event = %#v", lastEvent.Payload)
	}
}

func TestPlanningReleaseFieldsParentsContentAndTransitions(t *testing.T) {
	h, svc, store, now := newPlanningServiceForTest(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	start := time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC)

	// Major release: name defaults to empty, must_merge defaults false, parent
	// may be omitted.
	majorReq := ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "2.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/2.0.0"),
		Content: json.RawMessage(`[]`),
	}
	major, aerr := svc.CreateRelease(ctx, admin, projA, majorReq)
	if aerr != nil {
		t.Fatalf("create major: %+v", aerr)
	}
	if major.Name != "" || major.MustMerge || major.Parent != nil {
		t.Errorf("major defaults = %#v", major)
	}
	if major.Content == nil || len(major.Content) != 0 {
		t.Errorf("major content = %#v", major.Content)
	}
	majorEvent := store.Events()[0].Payload
	master := majorEvent["master"].(map[string]any)
	if master["name"] != "" || master["parent"] != nil {
		t.Errorf("major event master = %#v", master)
	}
	parentRefs := majorEvent["parent_refs"].(map[string]any)
	if parentRefs["release"] != nil || len(parentRefs["baselines"].([]any)) != 0 {
		t.Errorf("major parent_refs = %#v", parentRefs)
	}

	// Duplicate tenant number is rejected without a new event.
	beforeEvents := len(store.Events())
	dup := majorReq
	dup.Number = planningRawJSON(t, "2.0.0")
	if _, aerr := svc.CreateRelease(ctx, admin, projA, dup); aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "number" {
		t.Errorf("duplicate number = %+v, want INVALID_FIELD(field=number)", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("duplicate number emitted an event")
	}

	// Create iteration for content reference validation.
	iter, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
		Scope:   &projA,
		Name:    planningRawJSON(t, "Sprint"),
		StartAt: planningRawJSON(t, start.Format(time.RFC3339)),
	})
	if aerr != nil {
		t.Fatalf("create iteration: %+v", aerr)
	}

	// Patch release requires a parent; its name, must_merge default true and
	// content refs are accepted and appear in detail and event payloads.
	patchReq := ReleaseCreateRequest{
		Scope:  &projA,
		Number: planningRawJSON(t, "2.0.1"),
		Name:   planningRawJSON(t, "Hotfix"),
		Kind:   planningRawJSON(t, "patch"),
		Parent: planningRawJSON(t, major.ID),
		Main:   planningRawJSON(t, "main"),
		Target: planningRawJSON(t, "release/2.0.1"),
		Content: planningRawJSON(t, []map[string]any{
			{"kind": "iteration", "id": iter.ID},
			{"kind": "change", "id": h.reqA},
		}),
	}
	patchRel, aerr := svc.CreateRelease(ctx, admin, projA, patchReq)
	if aerr != nil {
		t.Fatalf("create patch: %+v", aerr)
	}
	if patchRel.Name != "Hotfix" || !patchRel.MustMerge || patchRel.Parent == nil || *patchRel.Parent != major.ID || len(patchRel.Content) != 2 {
		t.Errorf("patch release = %#v", patchRel)
	}
	patchEvent := store.Events()[len(store.Events())-1]
	patchParentRefs := patchEvent.Payload["parent_refs"].(map[string]any)
	if patchParentRefs["release"] != major.ID || len(patchParentRefs["iterations"].([]any)) != 1 {
		t.Errorf("patch parent_refs = %#v", patchParentRefs)
	}

	// Content shape validation: duplicate pair, unknown kind, null rejected.
	badContent := patchReq
	badContent.Number = planningRawJSON(t, "2.0.2")
	badContent.Content = planningRawJSON(t, []map[string]any{
		{"kind": "iteration", "id": iter.ID},
		{"kind": "iteration", "id": iter.ID},
	})
	if _, aerr := svc.CreateRelease(ctx, admin, projA, badContent); aerr == nil || aerr.Field != "content" {
		t.Errorf("duplicate content = %+v", aerr)
	}
	badContent.Content = planningRawJSON(t, []map[string]any{{"kind": "unknown", "id": h.reqA}})
	if _, aerr := svc.CreateRelease(ctx, admin, projA, badContent); aerr == nil || aerr.Field != "content" {
		t.Errorf("unknown content kind = %+v", aerr)
	}
	badContent.Content = json.RawMessage(`null`)
	if _, aerr := svc.CreateRelease(ctx, admin, projA, badContent); aerr == nil || aerr.Field != "content" {
		t.Errorf("null content = %+v", aerr)
	}
	noParent := patchReq
	noParent.Number = planningRawJSON(t, "2.0.3")
	noParent.Parent = nil
	if _, aerr := svc.CreateRelease(ctx, admin, projA, noParent); aerr == nil || aerr.Field != "parent" {
		t.Errorf("patch without parent = %+v", aerr)
	}
	// Cross-tenant iteration content is hidden.
	if _, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "2.0.4"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/2.0.4"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "iteration", "id": h.reqB}}),
	}); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("cross-tenant content = %+v, want 404", aerr)
	}

	// PATCH name and parent rules: omitted keeps parent/name; null/empty parent
	// rejected for every kind; self and cycle rejected; kind immutable at HTTP.
	majorID := mustUUID(t, major.ID)
	if view, aerr := svc.PatchRelease(ctx, admin, projA, mustUUID(t, major.ID), ReleasePatchRequest{Name: planningRawJSON(t, "Major release")}, 1); aerr != nil || view.Name != "Major release" || view.Parent != nil {
		t.Errorf("patch major name = %#v err=%+v", view, aerr)
	}
	for _, raw := range []json.RawMessage{json.RawMessage(`null`), planningRawJSON(t, "")} {
		if _, aerr := svc.PatchRelease(ctx, admin, projA, majorID, ReleasePatchRequest{Parent: raw}, 2); aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "parent" {
			t.Errorf("patch parent %s = %+v, want INVALID_FIELD(field=parent)", raw, aerr)
		}
	}
	if _, aerr := svc.PatchRelease(ctx, admin, projA, majorID, ReleasePatchRequest{Parent: planningRawJSON(t, major.ID)}, 2); aerr == nil || aerr.Field != "parent" {
		t.Errorf("patch self parent = %+v", aerr)
	}
	if _, aerr := svc.PatchRelease(ctx, admin, projA, majorID, ReleasePatchRequest{Parent: planningRawJSON(t, patchRel.ID)}, 2); aerr == nil || aerr.Field != "parent" {
		t.Errorf("patch cycle parent = %+v", aerr)
	}
	// Replace patch parent with another major in same tenant and scope.
	major2, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "3.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/3.0.0"),
		Content: json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create second major: %+v", aerr)
	}
	if view, aerr := svc.PatchRelease(ctx, admin, projA, mustUUID(t, patchRel.ID), ReleasePatchRequest{Parent: planningRawJSON(t, major2.ID)}, 1); aerr != nil || view.Parent == nil || *view.Parent != major2.ID || view.Name != "Hotfix" || !view.MustMerge {
		t.Errorf("patch parent replacement = %#v err=%+v", view, aerr)
	}

	// Release transitions: publish/close timestamps, merge-required guard and
	// archive idempotency.
	noMerge := false
	closedRel, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:     &projA,
		Number:    planningRawJSON(t, "4.0.0"),
		Kind:      planningRawJSON(t, "major"),
		Main:      planningRawJSON(t, "main"),
		Target:    planningRawJSON(t, "release/4.0.0"),
		MustMerge: planningRawJSON(t, noMerge),
		Content:   json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create closable release: %+v", aerr)
	}
	relID := mustUUID(t, closedRel.ID)
	rev := int64(1)
	for _, step := range []struct{ to string }{
		{ReleaseStatusInDevelopment}, {ReleaseStatusPendingPublish}, {ReleaseStatusPublished}, {ReleaseStatusClosed},
	} {
		view, aerr := svc.TransitionRelease(ctx, admin, projA, relID, ReleaseTransitionRequest{To: step.to}, rev)
		if aerr != nil {
			t.Fatalf("transition to %s: %+v", step.to, aerr)
		}
		rev = view.Rev
		if step.to == ReleaseStatusPublished && view.PublishedAt == nil {
			t.Errorf("published_at not set on publish")
		}
		if step.to == ReleaseStatusClosed && view.ClosedAt == nil {
			t.Errorf("closed_at not set on close")
		}
	}
	if _, aerr := svc.TransitionRelease(ctx, admin, projA, relID, ReleaseTransitionRequest{To: ReleaseStatusPlan}, rev); aerr == nil || aerr.Code != CodeInvalidEdge {
		t.Errorf("terminal release move = %+v, want 422 INVALID_EDGE", aerr)
	}
	// merge-required release cannot close before merge-back is merged/verified.
	patchID := mustUUID(t, patchRel.ID)
	rev = 2 // parent replacement bumped it
	for _, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished} {
		view, aerr := svc.TransitionRelease(ctx, admin, projA, patchID, ReleaseTransitionRequest{To: to}, rev)
		if aerr != nil {
			t.Fatalf("patch transition to %s: %+v", to, aerr)
		}
		rev = view.Rev
	}
	if _, aerr := svc.TransitionRelease(ctx, admin, projA, patchID, ReleaseTransitionRequest{To: ReleaseStatusClosed}, rev); aerr == nil || aerr.Code != CodeMergeRequired {
		t.Errorf("close must_merge release = %+v, want 409 MERGE_REQUIRED", aerr)
	}
	archived, aerr := svc.ArchiveRelease(ctx, admin, projA, patchID, rev)
	if aerr != nil || archived.Rev != rev+1 {
		t.Errorf("archive release = %#v err=%+v", archived, aerr)
	}
	beforeEvents = len(store.Events())
	again, aerr := svc.ArchiveRelease(ctx, admin, projA, patchID, rev+1)
	if aerr != nil || again.Rev != archived.Rev || len(store.Events()) != beforeEvents {
		t.Errorf("idempotent archive release = %#v err=%+v events=%d/%d", again, aerr, len(store.Events()), beforeEvents)
	}

	// Scope change after sync is rejected without changing data or events, and
	// edge coverage is enforced before sync.
	_ = projA2
	_ = now
	relBefore, _ := store.GetRelease(ctx, mustUUID(t, closedRel.ID))
	relBefore.SyncedAt = &time.Time{}
	syncedAt := start
	relBefore.SyncedAt = &syncedAt
	store.mu.Lock()
	store.releases[relBefore.ID] = cloneRelease(relBefore)
	store.mu.Unlock()
	beforeEvents = len(store.Events())
	if _, aerr := svc.PatchRelease(ctx, admin, projA, relBefore.ID, ReleasePatchRequest{Scope: planningRawJSON(t, projA2)}, rev); aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "scope" {
		t.Errorf("release scope after sync = %+v, want INVALID_FIELD(field=scope)", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("locked release scope emitted event")
	}
	// Reset state to re-test coverage: synced patch release has parent + content
	// iteration in projA, so moving it to projA2 is mismatched.
	storedPatch, _ := store.GetRelease(ctx, mustUUID(t, patchRel.ID))
	storedPatch.ArchivedAt = nil
	storedPatch.SyncedAt = nil
	store.mu.Lock()
	store.releases[storedPatch.ID] = cloneRelease(storedPatch)
	store.mu.Unlock()
	beforeEvents = len(store.Events())
	if _, aerr := svc.PatchRelease(ctx, admin, projA, storedPatch.ID, ReleasePatchRequest{Scope: planningRawJSON(t, projA2)}, storedPatch.Rev); aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Errorf("release scope not covering edges = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("mismatched release scope emitted event")
	}
}

func sharedScopeForTest(t *testing.T, scope Scope) shared.Scope {
	t.Helper()
	out, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		t.Fatalf("shared scope: %+v", aerr)
	}
	return out
}

func mustRecordMeta(t *testing.T, tenantID string, scope shared.Scope, actor uuid.UUID, now time.Time) shared.RecordMeta {
	t.Helper()
	meta, err := shared.NewRecordMeta(mustUUID(t, tenantID), scope, actor, now)
	if err != nil {
		t.Fatalf("record meta: %v", err)
	}
	return meta
}

func ctxForTest() context.Context { return context.Background() }

func newPlanningHTTPHarness(t *testing.T) (*testHarness, *MemoryPlanningStore) {
	t.Helper()
	h := newHarness(t)
	store := NewMemoryPlanningStore()
	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:      h.dir,
		Policies:       h.policies,
		PolicyAdmin:    h.policies,
		Idempotency:    h.idem,
		Audit:          h.audit,
		Requirements:   h.reqs,
		ReleaseContent: h.contents,
		Planning:       store,
	})
	h.rt.RegisterPolicyRoutes()
	h.rt.RegisterPlanningRoutes()
	return h, store
}

func TestPlanningHTTPContractAndPolicies(t *testing.T) {
	h, store := newPlanningHTTPHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)

	// Route registration must not shadow catalog checks; unauthenticated access
	// is rejected before body validation.
	rec := h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery, nil, "", nil)
	assertError(t, rec, http.StatusUnauthorized, CodeUnauthenticated)

	// Default creation permissions: member is denied, admin and project lead
	// pass. Policies can grant member creation and deny wins over the grant.
	body := peopleJSON(t, map[string]any{
		"scope":    projA,
		"name":     "Sprint 12",
		"goal":     "Deliver iteration and release master data",
		"start_at": "2027-01-04T00:00:00Z",
	})
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), body, writeHeaders("iter-member-denied", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Policy CRUD: admin creates an allow policy for memberA, lists it, patches
	// it, and denies win once a matching deny exists.
	policyBody := peopleJSON(t, map[string]any{
		"scope":        projA,
		"action":       "iteration.create",
		"subject_kind": "user",
		"subject_id":   h.memberA,
		"effect":       "allow",
	})
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), policyBody, writeHeaders("pol-create-1", ""))
	createdPolicy := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	policyID := createdPolicy["id"].(string)
	if createdPolicy["effect"] != "allow" || createdPolicy["created_by"] != h.adminA || createdPolicy["rev"] != float64(1) {
		t.Fatalf("created policy = %#v", createdPolicy)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/policies?"+projQuery, humanP(h.adminA), "", nil)
	listBody := decodeSuccess(t, rec, http.StatusOK)
	if items := listBody["items"].([]any); len(items) != 1 {
		t.Fatalf("policy list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/policies?"+h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}), humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("policy list isolation = %#v", items)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+policyID, humanP(h.adminA), peopleJSON(t, map[string]any{"effect": "allow"}), writeHeaders("pol-patch-1", "1"))
	if decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["rev"] != float64(2) {
		t.Fatalf("policy patch rev mismatch")
	}
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), body, writeHeaders("iter-member-allowed", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	if iterData["goal"] != "Deliver iteration and release master data" || iterData["end_at"] != "2027-01-25T00:00:00Z" || iterData["state"] != "plan" {
		t.Fatalf("created iteration = %#v", iterData)
	}
	if ids, ok := iterData["requirement_ids"].([]any); !ok || len(ids) != 0 {
		t.Fatalf("default requirement_ids = %#v", iterData["requirement_ids"])
	}
	// Replay returns identical body; unknown fields fail strict decode.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), body, writeHeaders("iter-member-allowed", ""))
	if rec.Code != http.StatusCreated || rec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("create replay status=%d header=%q", rec.Code, rec.Header().Get(HeaderReplayed))
	}
	unknown := `{"scope":{"kind":"project","tenant_id":"` + h.tenantA + `","workspace_id":"` + h.wsA1 + `","project_id":"` + h.projA + `"},"name":"x","start_at":"2027-01-04T00:00:00Z","state":"plan"}`
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), unknown, writeHeaders("iter-unknown", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "state" {
		t.Errorf("unknown state field = %q", e.Field)
	}
	// Deny wins over the member allow.
	denyBody := peopleJSON(t, map[string]any{
		"scope":        projA,
		"action":       "iteration.create",
		"subject_kind": "role",
		"subject_id":   "member",
		"effect":       "deny",
	})
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), denyBody, writeHeaders("pol-deny-1", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), body, writeHeaders("iter-member-denied2", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// Delete the deny policy to restore the grant; policy read/edit is scope
	// admin only and validation rejects unknown actions/roles.
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+policyID, humanP(h.memberA), peopleJSON(t, map[string]any{"effect": "deny"}), writeHeaders("pol-member-patch", "2"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "not.a.permission", "subject_kind": "role", "subject_id": "member", "effect": "allow",
	}), writeHeaders("pol-bad-action", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "action" {
		t.Errorf("bad policy action field = %q", e.Field)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/policies/"+policyID, humanP(h.adminA), "", writeHeaders("pol-del-allow", "2"))
	decodeSuccess(t, rec, http.StatusOK)

	// Detail read-back and list isolation by exact scope.
	rec = h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), "", nil)
	got := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if got["id"] != iterID || got["goal"] != "Deliver iteration and release master data" {
		t.Fatalf("get iteration = %#v", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery, humanP(h.memberA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 1 {
		t.Fatalf("iteration list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}), humanP(h.memberA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("iteration list isolation = %#v", items)
	}

	// Null rejection for new fields and PATCH semantics via HTTP.
	patchNull := `{"goal":null}`
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), patchNull, writeHeaders("iter-patch-null", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "goal" {
		t.Errorf("patch null goal field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA, h.reqA}}), writeHeaders("iter-patch-dup", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "requirement_ids" {
		t.Errorf("patch duplicate field = %q", e.Field)
	}
	// Assign a requirement and replace it through detail/list.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA}}), writeHeaders("iter-patch-assign", "1"))
	patched := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if len(patched["requirement_ids"].([]any)) != 1 || patched["rev"] != float64(2) {
		t.Fatalf("patched requirements = %#v", patched)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), "", nil)
	if ids := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["requirement_ids"].([]any); len(ids) != 1 {
		t.Fatalf("detail requirement_ids = %#v", ids)
	}

	// Labels: member has default iteration.update, but scope_change requires
	// the independent grant on old and new scopes.
	newScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	// Move requirement ref away so projA2 covers edges: first clear, then move.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{}}), writeHeaders("iter-clear-req", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), peopleJSON(t, map[string]any{"scope": newScope}), writeHeaders("iter-scope-denied", "3"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// Grant scope_change on old and new scopes plus update allow to member.
	for i, grant := range []map[string]any{
		{"scope": projA, "action": "iteration.scope_change", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow"},
		{"scope": newScope, "action": "iteration.scope_change", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow"},
	} {
		rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, grant), writeHeaders("pol-grant-scope-"+string(rune('a'+i)), ""))
		decodeSuccess(t, rec, http.StatusCreated)
	}
	h.audit.Reset()
	beforeEvents := len(store.Events())
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), peopleJSON(t, map[string]any{"scope": newScope}), writeHeaders("iter-scope-ok", "3"))
	scoped := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if scoped["scope"].(map[string]any)["project_id"] != h.projA2 || scoped["rev"] != float64(4) {
		t.Fatalf("scope changed iteration = %#v", scoped)
	}
	if len(store.Events()) != beforeEvents+1 {
		t.Fatalf("scope change events = %d, want %d", len(store.Events()), beforeEvents+1)
	}
	var authorized, applied bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermIterationScopeChange) && a.Result == "success" {
			switch a.Metadata["phase"] {
			case "authorized":
				authorized = true
			case "applied":
				applied = true
			}
			if a.Metadata["old_scope"] == nil || a.Metadata["new_scope"] == nil {
				t.Errorf("scope change audit missing scopes: %#v", a.Metadata)
			}
		}
	}
	if !authorized || !applied {
		t.Errorf("scope change audits authorized=%v applied=%v records=%#v", authorized, applied, h.audit.Records())
	}

	// After sync the scope field is rejected even for an authorized admin with
	// no data change and no new event.
	syncedAt := time.Now().UTC()
	stored, _ := store.GetIteration(ctxForTest(), mustUUID(t, iterID))
	stored.SyncedAt = &syncedAt
	store.mu.Lock()
	store.iterations[stored.ID] = cloneIteration(stored)
	store.mu.Unlock()
	beforeEvents = len(store.Events())
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("iter-scope-locked", "4"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("locked scope field = %q", e.Field)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("locked scope request emitted event")
	}
	afterLock, _ := store.GetIteration(ctxForTest(), mustUUID(t, iterID))
	if afterLock.Rev != 4 || afterLock.ProjectID == nil || *afterLock.ProjectID != mustUUID(t, h.projA2) {
		t.Errorf("locked scope request mutated row: %#v", afterLock)
	}

	// Transition reopen requires iteration.reopen and a reason; audit phases are
	// recorded only for authorized + applied outcomes.
	for i, step := range []struct {
		to       string
		ifMatch  string
		idem     string
		reason   string
		wantCode int
	}{
		{IterationStatusInProgress, "4", "iter-tr-1", "", 200},
		{IterationStatusCompleted, "5", "iter-tr-2", "", 200},
		{IterationStatusPlan, "6", "iter-tr-3", "retry next sprint", 403},
	} {
		payload := map[string]any{"to": step.to}
		if step.reason != "" {
			payload["reason"] = step.reason
		}
		rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.memberA), peopleJSON(t, payload), writeHeaders(step.idem, step.ifMatch))
		if step.wantCode != 200 {
			assertError(t, rec, step.wantCode, CodeDenied)
			continue
		}
		view := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
		if view["state"] != step.to || view["rev"] != float64(5+i) {
			t.Fatalf("transition %d view=%#v", i, view)
		}
	}
	// Grant reopen and verify missing reason failure then successful reopen.
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": newScope, "action": "iteration.reopen", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}), writeHeaders("pol-reopen", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.memberA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress}), writeHeaders("iter-reopen-noreason", "6"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "reason" {
		t.Errorf("reopen missing reason field = %q", e.Field)
	}
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.memberA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress, "reason": "carry over"}), writeHeaders("iter-reopen-ok", "6"))
	reopened := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if reopened["state"] != IterationStatusInProgress || reopened["rev"] != float64(7) {
		t.Fatalf("reopened iteration = %#v", reopened)
	}
	authorized, applied = false, false
	for _, a := range h.audit.Records() {
		if a.Action == string(PermIterationReopen) && a.Result == "success" {
			switch a.Metadata["phase"] {
			case "authorized":
				authorized = true
			case "applied":
				applied = true
				if a.Metadata["reopen"] != true || a.Metadata["from_state"] != IterationStatusCompleted {
					t.Errorf("reopen applied audit = %#v", a.Metadata)
				}
			}
		}
	}
	if !authorized || !applied {
		t.Errorf("reopen audits authorized=%v applied=%v", authorized, applied)
	}

	// Archive: admin-only by default, idempotent retry does not bump rev.
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), "", writeHeaders("iter-arch-denied", "7"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), "", writeHeaders("iter-arch-1", "7"))
	archived := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if archived["rev"] != float64(8) {
		t.Fatalf("archived rev = %#v", archived["rev"])
	}
	beforeEvents = len(store.Events())
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), "", writeHeaders("iter-arch-2", "8"))
	if decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["rev"] != float64(8) || len(store.Events()) != beforeEvents {
		t.Fatalf("idempotent archive changed state")
	}
}

func TestPlanningHTTPReleaseContractScopeAndParents(t *testing.T) {
	h, store := newPlanningHTTPHarness(t)
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projQuery := h.scopeQuery(projA)

	// Member cannot create release by default; admin creates major without
	// parent, with name and default must_merge false.
	majorBody := peopleJSON(t, map[string]any{
		"scope":   projA,
		"number":  "1.0.0",
		"name":    "General availability",
		"kind":    "major",
		"main":    "main",
		"target":  "release/1.0.0",
		"content": []any{},
	})
	rec := h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.memberA), majorBody, writeHeaders("rel-member-denied", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), majorBody, writeHeaders("rel-major-1", ""))
	major := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	majorID := major["id"].(string)
	if major["name"] != "General availability" || major["must_merge"] != false || major["parent"] != nil || major["state"] != "plan" {
		t.Fatalf("created major release = %#v", major)
	}
	if content, ok := major["content"].([]any); !ok || len(content) != 0 {
		t.Fatalf("major content = %#v", major["content"])
	}
	// Duplicate number and patch without parent fail with field errors.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), majorBody, writeHeaders("rel-dup-number", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "number" {
		t.Errorf("duplicate number field = %q", e.Field)
	}
	patchNoParent := peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.1", "name": "Hotfix", "kind": "patch", "main": "main", "target": "release/1.0.1", "content": []any{},
	})
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), patchNoParent, writeHeaders("rel-patch-noparent", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
		t.Errorf("patch missing parent field = %q", e.Field)
	}
	// Create iteration and valid patch with content refs.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Sprint 1", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("rel-iter-1", ""))
	iterID := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["id"].(string)
	patchBody := peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.1", "name": "Hotfix", "kind": "patch", "parent": majorID,
		"main": "main", "target": "release/1.0.1",
		"content": []map[string]any{{"kind": "iteration", "id": iterID}},
	})
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), patchBody, writeHeaders("rel-patch-1", ""))
	patchRel := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	patchID := patchRel["id"].(string)
	if patchRel["name"] != "Hotfix" || patchRel["must_merge"] != true || patchRel["parent"] != majorID {
		t.Fatalf("created patch release = %#v", patchRel)
	}
	// Detail/list include name; exact scope list isolates projA2.
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+patchID, humanP(h.memberA), "", nil)
	if decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["name"] != "Hotfix" {
		t.Fatalf("release detail missing name")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+projQuery, humanP(h.memberA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 2 {
		t.Fatalf("release list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(projA2), humanP(h.memberA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("release list isolation = %#v", items)
	}
	// PATCH parent null/empty rejected with INVALID_FIELD(parent); kind is
	// immutable via strict decode; name null rejected; self/cycle rejected.
	for _, raw := range []string{`{"parent":null}`, `{"parent":""}`} {
		rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), raw, writeHeaders("rel-patch-badparent-"+raw, "1"))
		if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
			t.Errorf("patch parent %s field = %q", raw, e.Field)
		}
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), `{"kind":"temp"}`, writeHeaders("rel-patch-kind", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "kind" {
		t.Errorf("immutable kind field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), `{"name":null}`, writeHeaders("rel-patch-nullname", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "name" {
		t.Errorf("null release name field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), peopleJSON(t, map[string]any{"parent": patchID}), writeHeaders("rel-cycle", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
		t.Errorf("parent cycle field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), peopleJSON(t, map[string]any{"parent": majorID}), writeHeaders("rel-self", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
		t.Errorf("self parent field = %q", e.Field)
	}
	// Replace parent with another valid major and name via PATCH.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "2.0.0", "name": "Next major", "kind": "major", "main": "main", "target": "release/2.0.0", "content": []any{},
	}), writeHeaders("rel-major-2", ""))
	major2ID := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+patchID, humanP(h.adminA), peopleJSON(t, map[string]any{"parent": major2ID, "name": "Hotfix 2"}), writeHeaders("rel-patch-parent", "1"))
	updatedPatch := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if updatedPatch["parent"] != major2ID || updatedPatch["name"] != "Hotfix 2" || updatedPatch["rev"] != float64(2) {
		t.Fatalf("patched patch release = %#v", updatedPatch)
	}
	// Cross-tenant parent object is hidden.
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+patchID, humanP(h.adminA), peopleJSON(t, map[string]any{"parent": h.reqB}), writeHeaders("rel-parent-missing", "2"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Release transitions and merge-back guard via HTTP.
	relPath := APIPrefix + "/releases/" + patchID + "/transition"
	rev := "2"
	for i, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished} {
		rec = h.do(http.MethodPost, relPath, humanP(h.adminA), peopleJSON(t, map[string]any{"to": to}), writeHeaders("rel-tr-"+string(rune('a'+i)), rev))
		view := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
		if view["state"] != to {
			t.Fatalf("release transition to %s = %#v", to, view)
		}
		rev = fmtInt(float64(3 + i))
	}
	rec = h.do(http.MethodPost, relPath, humanP(h.adminA), peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders("rel-close-merge", rev))
	assertError(t, rec, http.StatusConflict, CodeMergeRequired)
	// Invalid edge returns 422 INVALID_EDGE.
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": ReleaseStatusPublished}), writeHeaders("rel-edge-invalid", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Release scope change: requires independent grant on old/new scopes; a
	// release with a child release outside the target scope is rejected by the
	// reverse-edge validation; check authorized/applied audits; then synced lock
	// rejects 400(field=scope).
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+major2ID, humanP(h.memberA), peopleJSON(t, map[string]any{"scope": projA2}), writeHeaders("rel-scope-denied", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	h.audit.Reset()
	for i, grant := range []map[string]any{
		{"scope": projA, "action": "release.scope_change", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow"},
		{"scope": projA2, "action": "release.scope_change", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow"},
	} {
		rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, grant), writeHeaders("pol-rel-scope-"+string(rune('a'+i)), ""))
		decodeSuccess(t, rec, http.StatusCreated)
	}
	// major2 now has patch as a child in projA, which projA2 does not cover.
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+major2ID, humanP(h.memberA), peopleJSON(t, map[string]any{"scope": projA2}), writeHeaders("rel-scope-child", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	// A stand-alone release has no children or content and moves successfully.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "3.0.0", "name": "Scoped major", "kind": "major", "main": "main", "target": "release/3.0.0", "content": []any{},
	}), writeHeaders("rel-major-3", ""))
	scopeRel := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	scopeRelID := scopeRel["id"].(string)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+scopeRelID, humanP(h.memberA), peopleJSON(t, map[string]any{"scope": projA2}), writeHeaders("rel-scope-ok", "1"))
	scoped := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if scoped["scope"].(map[string]any)["project_id"] != h.projA2 || scoped["rev"] != float64(2) {
		t.Fatalf("scoped release = %#v", scoped)
	}
	var authorized, applied bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermReleaseScopeChange) && a.Result == "success" {
			switch a.Metadata["phase"] {
			case "authorized":
				authorized = true
			case "applied":
				applied = true
			}
		}
	}
	if !authorized || !applied {
		t.Errorf("release scope audits authorized=%v applied=%v", authorized, applied)
	}
	// Edge mismatch: patch release content iteration is in projA, moving to
	// projA2 must fail 422 before any mutation.
	if _, aerr := store.GetRelease(ctxForTest(), mustUUID(t, patchID)); aerr != nil {
		t.Fatalf("load patch release: %+v", aerr)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+patchID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA2}), writeHeaders("rel-scope-edge", rev))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	// Lock via synced_at and confirm no data/event change even for admin.
	syncedAt := time.Now().UTC()
	storedMajor, _ := store.GetRelease(ctxForTest(), mustUUID(t, scopeRelID))
	storedMajor.SyncedAt = &syncedAt
	store.mu.Lock()
	store.releases[storedMajor.ID] = cloneRelease(storedMajor)
	store.mu.Unlock()
	beforeEvents := len(store.Events())
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+scopeRelID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("rel-scope-locked", "2"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("locked release scope field = %q", e.Field)
	}
	if len(store.Events()) != beforeEvents {
		t.Errorf("locked release scope emitted event")
	}
	afterLock, _ := store.GetRelease(ctxForTest(), mustUUID(t, scopeRelID))
	if afterLock.Rev != 2 || afterLock.ProjectID == nil || *afterLock.ProjectID != mustUUID(t, h.projA2) {
		t.Errorf("locked release scope mutated row: %#v", afterLock)
	}
}

func fmtInt(v float64) string {
	return jsonNumberString(int64(v))
}

func jsonNumberString(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestPlanningPolicySubjectsAuditAndReleaseEdges(t *testing.T) {
	h, _ := newPlanningHTTPHarness(t)
	projA := h.projAScope()
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	projQuery := h.scopeQuery(projA)

	// Policy validation covers role keys, UUID subjects and null/empty writes.
	rec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "role", "subject_id": "not_a_role", "effect": "allow",
	}), writeHeaders("pol-bad-role", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "subject_id" {
		t.Errorf("bad role field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "user", "subject_id": "not-a-uuid", "effect": "allow",
	}), writeHeaders("pol-bad-user", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "subject_id" {
		t.Errorf("bad user field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "maybe",
	}), writeHeaders("pol-bad-effect", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "effect" {
		t.Errorf("bad effect field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), `{"scope":{"kind":"project","tenant_id":"`+h.tenantA+`","workspace_id":"`+h.wsA1+`","project_id":"`+h.projA+`"},"action":"iteration.create","subject_kind":"role","subject_id":"member","effect":null}`, writeHeaders("pol-null-effect", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "effect" {
		t.Errorf("null effect field = %q", e.Field)
	}

	// Workspace subject grant applies to callers of that workspace.
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "workspace", "subject_id": h.wsA1, "effect": "allow",
	}), writeHeaders("pol-workspace", ""))
	workspacePolicy := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	if workspacePolicy["subject_kind"] != "workspace" || workspacePolicy["subject_id"] != h.wsA1 {
		t.Fatalf("workspace policy = %#v", workspacePolicy)
	}
	var createAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.Metadata["action"] == "created" && a.TargetID == workspacePolicy["id"] {
			createAudit = true
		}
	}
	if !createAudit {
		t.Errorf("policy create audit missing: %#v", h.audit.Records())
	}
	h.audit.Reset()
	iterBody := peopleJSON(t, map[string]any{"scope": projA, "name": "Workspace granted", "start_at": "2027-01-04T00:00:00Z"})
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), iterBody, writeHeaders("iter-ws-allow", ""))
	created := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	var iterationAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermIterationCreate) && a.Result == "success" && a.TargetID == created["id"] && a.ActorID == h.memberA && a.Metadata["action"] == "created" {
			iterationAudit = true
		}
	}
	if !iterationAudit {
		t.Errorf("iteration create audit missing: %#v", h.audit.Records())
	}

	// Agent grant requires both an agent allow and user-side authorization; the
	// task-bound agent then creates within its delegated project scope.
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}), writeHeaders("pol-agent-user", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	agentOnly := peopleJSON(t, map[string]any{"scope": projA, "name": "Agent denied", "start_at": "2027-01-04T00:00:00Z"})
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", taskP(h.agentA, h.taskA, h.memberA), agentOnly, writeHeaders("iter-agent-no-grant", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "agent", "subject_id": h.agentA, "effect": "allow",
	}), writeHeaders("pol-agent", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", taskP(h.agentA, h.taskA, h.memberA), agentOnly, writeHeaders("iter-agent-allow", ""))
	agentCreated := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	var agentAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermIterationCreate) && a.Result == "success" && a.TargetID == agentCreated["id"] && a.ActorType == "agent" && a.ActorID == h.agentA {
			agentAudit = true
		}
	}
	if !agentAudit {
		t.Errorf("agent create audit missing: %#v", h.audit.Records())
	}

	// Policy update/delete audits and empty patch rejection.
	policyID := workspacePolicy["id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+policyID, humanP(h.adminA), `{}`, writeHeaders("pol-empty-patch", "1"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+policyID, humanP(h.adminA), peopleJSON(t, map[string]any{"effect": "allow"}), writeHeaders("pol-touch", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	var updatedAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.Metadata["action"] == "updated" && a.TargetID == policyID {
			updatedAudit = true
		}
	}
	if !updatedAudit {
		t.Errorf("policy update audit missing: %#v", h.audit.Records())
	}
	h.audit.Reset()
	rec = h.do(http.MethodDelete, APIPrefix+"/policies/"+policyID, humanP(h.adminA), "", writeHeaders("pol-del-touch", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	var deletedAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.Metadata["action"] == "deleted" && a.TargetID == policyID {
			deletedAudit = true
		}
	}
	if !deletedAudit {
		t.Errorf("policy delete audit missing: %#v", h.audit.Records())
	}

	// Temporary release requires a parent; parent visibility hides a private
	// project's release from a caller outside that project.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.0.0", "kind": "temp", "main": "main", "target": "release/9.0.0", "content": []any{},
	}), writeHeaders("rel-temp-noparent", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
		t.Errorf("temp missing parent field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projPriv, "number": "priv-1", "name": "Private", "kind": "major", "main": "main", "target": "release/priv-1", "content": []any{},
	}), writeHeaders("rel-priv", ""))
	privateRel := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	// memberA has a release.create allow at projA but cannot read projPriv.
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "release.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}), writeHeaders("pol-rel-create", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.memberA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.0.1", "kind": "patch", "parent": privateRel["id"], "main": "main", "target": "release/9.0.1", "content": []any{},
	}), writeHeaders("rel-hidden-parent", ""))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Archival hides from default lists and appears with include_archived=true.
	rec = h.do(http.MethodDelete, APIPrefix+"/releases/"+privateRel["id"].(string), humanP(h.adminA), "", writeHeaders("rel-priv-archive", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(projPriv), humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("archived release in default list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(projPriv)+"&include_archived=true", humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 1 {
		t.Fatalf("include_archived list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+projQuery+"&include_archived=maybe", humanP(h.adminA), "", nil)
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "include_archived" {
		t.Errorf("bad include_archived field = %q", e.Field)
	}
	// Unarchived admin-created iteration appears in default list.
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery, humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) < 2 {
		t.Fatalf("default iteration list = %#v", items)
	}
}
