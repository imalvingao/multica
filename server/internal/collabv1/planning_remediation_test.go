package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func requireSyncedAt(t *testing.T, label string, got *string, want time.Time) {
	t.Helper()
	if got == nil {
		t.Fatalf("%s synced_at = nil, want %s", label, want.UTC().Format(RFC3339))
	}
	if *got != want.UTC().Format(RFC3339) {
		t.Errorf("%s synced_at = %q, want %q", label, *got, want.UTC().Format(RFC3339))
	}
}

func TestPlanningSyncLockPersistsAcrossEditsAndTransitions(t *testing.T) {
	h, svc, store, _ := newPlanningServiceForTest(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	start := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)

	iter, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
		Scope:          &projA,
		Name:           planningRawJSON(t, "Sync locked"),
		RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	})
	if aerr != nil {
		t.Fatalf("create iteration: %+v", aerr)
	}
	iterID := mustUUID(t, iter.ID)
	rel, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "1.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/1.0.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "iteration", "id": iter.ID}}),
	})
	if aerr != nil {
		t.Fatalf("create release: %+v", aerr)
	}
	relID := mustUUID(t, rel.ID)

	// Simulate the first successful execution sync: synced_at is the permanent
	// first-sync fact, while later edits mark sync_status pending again.
	syncTime := time.Date(2027, 3, 2, 1, 2, 3, 0, time.UTC)
	storedIter, _ := store.GetIteration(ctx, iterID)
	storedIter.SyncedAt = &syncTime
	storedIter.SyncStatus = SyncStatusSuccess
	store.mu.Lock()
	store.iterations[iterID] = cloneIteration(storedIter)
	store.mu.Unlock()

	renamed, aerr := svc.PatchIteration(ctx, admin, projA, iterID, IterationPatchRequest{Name: planningRawJSON(t, "Renamed after sync")}, 1)
	if aerr != nil {
		t.Fatalf("rename synced iteration: %+v", aerr)
	}
	requireSyncedAt(t, "renamed iteration", renamed.SyncedAt, syncTime)
	if renamed.SyncStatus != SyncStatusPending || renamed.Rev != 2 || renamed.Name != "Renamed after sync" {
		t.Errorf("renamed synced iteration = %#v", renamed)
	}
	moved, aerr := svc.TransitionIteration(ctx, admin, projA, iterID, IterationTransitionRequest{To: IterationStatusInProgress}, 2)
	if aerr != nil {
		t.Fatalf("transition synced iteration: %+v", aerr)
	}
	requireSyncedAt(t, "transitioned iteration", moved.SyncedAt, syncTime)
	if moved.SyncStatus != SyncStatusPending || moved.Rev != 3 || moved.State != IterationStatusInProgress {
		t.Errorf("transitioned synced iteration = %#v", moved)
	}

	iterBefore, _ := store.GetIteration(ctx, iterID)
	relBefore, _ := store.GetRelease(ctx, relID)
	beforeEvents := len(store.Events())
	beforeOutbox := len(store.Outbox())
	_, aerr = svc.PatchIteration(ctx, admin, projA, iterID, IterationPatchRequest{Scope: planningRawJSON(t, projA2)}, 3)
	if aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "scope" {
		t.Fatalf("scope change after sync = %+v, want 400 INVALID_FIELD(field=scope)", aerr)
	}
	iterAfter, _ := store.GetIteration(ctx, iterID)
	if iterAfter.Rev != iterBefore.Rev || iterAfter.Name != iterBefore.Name || iterAfter.State != iterBefore.State ||
		iterAfter.ScopeKey != iterBefore.ScopeKey || iterAfter.ProjectID == nil || *iterAfter.ProjectID != mustUUID(t, h.projA) ||
		iterAfter.SyncedAt == nil || iterAfter.SyncStatus != SyncStatusPending || len(iterAfter.RequirementIDs) != 1 || iterAfter.RequirementIDs[0] != mustUUID(t, h.reqA) {
		t.Errorf("rejected iteration scope changed master/edges: before=%#v after=%#v", iterBefore, iterAfter)
	}
	relAfterInvalid, _ := store.GetRelease(ctx, relID)
	if relAfterInvalid.Rev != relBefore.Rev || len(relAfterInvalid.Content) != len(relBefore.Content) || relAfterInvalid.Content[0] != relBefore.Content[0] {
		t.Errorf("rejected iteration scope changed reverse release edge: before=%#v after=%#v", relBefore, relAfterInvalid)
	}
	if len(store.Events()) != beforeEvents || len(store.Outbox()) != beforeOutbox {
		t.Errorf("rejected iteration scope emitted events/outbox: events=%d/%d outbox=%d/%d", len(store.Events()), beforeEvents, len(store.Outbox()), beforeOutbox)
	}

	// Release side: making the release synced and then changing fields or state
	// must keep synced_at, mark pending, and still reject scope changes.
	storedRel, _ := store.GetRelease(ctx, relID)
	storedRel.SyncedAt = &syncTime
	storedRel.SyncStatus = SyncStatusSuccess
	store.mu.Lock()
	store.releases[relID] = cloneRelease(storedRel)
	store.mu.Unlock()

	relRenamed, aerr := svc.PatchRelease(ctx, admin, projA, relID, ReleasePatchRequest{Name: planningRawJSON(t, "Release renamed after sync")}, 1)
	if aerr != nil {
		t.Fatalf("rename synced release: %+v", aerr)
	}
	requireSyncedAt(t, "renamed release", relRenamed.SyncedAt, syncTime)
	if relRenamed.SyncStatus != SyncStatusPending || relRenamed.Rev != 2 || relRenamed.Name != "Release renamed after sync" {
		t.Errorf("renamed synced release = %#v", relRenamed)
	}
	relMoved, aerr := svc.TransitionRelease(ctx, admin, projA, relID, ReleaseTransitionRequest{To: ReleaseStatusInDevelopment}, 2)
	if aerr != nil {
		t.Fatalf("transition synced release: %+v", aerr)
	}
	requireSyncedAt(t, "transitioned release", relMoved.SyncedAt, syncTime)
	if relMoved.SyncStatus != SyncStatusPending || relMoved.Rev != 3 || relMoved.State != ReleaseStatusInDevelopment {
		t.Errorf("transitioned synced release = %#v", relMoved)
	}

	relBefore, _ = store.GetRelease(ctx, relID)
	iterBefore, _ = store.GetIteration(ctx, iterID)
	beforeEvents = len(store.Events())
	beforeOutbox = len(store.Outbox())
	_, aerr = svc.PatchRelease(ctx, admin, projA, relID, ReleasePatchRequest{Scope: planningRawJSON(t, projA2)}, 3)
	if aerr == nil || aerr.Code != CodeInvalidField || aerr.Field != "scope" {
		t.Fatalf("release scope change after sync = %+v, want 400 INVALID_FIELD(field=scope)", aerr)
	}
	relAfter, _ := store.GetRelease(ctx, relID)
	if relAfter.Rev != relBefore.Rev || relAfter.Name != relBefore.Name || relAfter.State != relBefore.State ||
		relAfter.ScopeKey != relBefore.ScopeKey || relAfter.ProjectID == nil || *relAfter.ProjectID != mustUUID(t, h.projA) ||
		relAfter.SyncedAt == nil || relAfter.SyncStatus != SyncStatusPending ||
		len(relAfter.Content) != 1 || relAfter.Content[0] != relBefore.Content[0] {
		t.Errorf("rejected release scope changed master/edges: before=%#v after=%#v", relBefore, relAfter)
	}
	iterAfterInvalid, _ := store.GetIteration(ctx, iterID)
	if iterAfterInvalid.Rev != iterBefore.Rev || len(iterAfterInvalid.RequirementIDs) != len(iterBefore.RequirementIDs) {
		t.Errorf("rejected release scope changed iteration edge: before=%#v after=%#v", iterBefore, iterAfterInvalid)
	}
	if len(store.Events()) != beforeEvents || len(store.Outbox()) != beforeOutbox {
		t.Errorf("rejected release scope emitted events/outbox: events=%d/%d outbox=%d/%d", len(store.Events()), beforeEvents, len(store.Outbox()), beforeOutbox)
	}
}

func TestPlanningReleaseContentValidationIsolationAndFiltering(t *testing.T) {
	h, svc, store, now := newPlanningServiceForTest(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	lead := planningUser(h.tenantA, h.leadA)
	projA := h.projAScope()
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	start := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)

	baseA := testUUID(t, 301)
	changeA := testUUID(t, 302)
	storyA := testUUID(t, 303)
	fixA := testUUID(t, 304)
	basePriv := testUUID(t, 305)
	storyB := testUUID(t, 306)
	for _, entry := range []struct {
		kind string
		id   string
		perm Permission
	}{
		{"baseline", baseA, PermBaselineRead},
		{"change", changeA, PermChangeRead},
		{"story", storyA, PermStoryRead},
		{"fix", fixA, PermRequirementRead},
	} {
		h.contents.add(entry.kind, mustUUID(t, entry.id), projA, "draft", 3, entry.perm)
	}
	h.contents.add("baseline", mustUUID(t, basePriv), projPriv, "active", 2, PermBaselineRead)
	h.contents.add("story", mustUUID(t, storyB), projB, "draft", 1, PermStoryRead)

	iter, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
		Scope:   &projA,
		Name:    planningRawJSON(t, "Content iteration"),
		StartAt: planningRawJSON(t, start.Format(time.RFC3339)),
	})
	if aerr != nil {
		t.Fatalf("create iteration: %+v", aerr)
	}

	allKindsBody := []map[string]any{
		{"kind": "baseline", "id": baseA},
		{"kind": "change", "id": changeA},
		{"kind": "story", "id": storyA},
		{"kind": "fix", "id": fixA},
		{"kind": "iteration", "id": iter.ID},
	}
	relAll, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.0.0"),
		Content: planningRawJSON(t, allKindsBody),
	})
	if aerr != nil {
		t.Fatalf("create release with all content kinds: %+v", aerr)
	}
	if len(relAll.Content) != 5 {
		t.Fatalf("all content kinds = %#v", relAll.Content)
	}
	for i, want := range []string{"baseline", "change", "story", "fix", "iteration"} {
		if relAll.Content[i].Kind != want {
			t.Errorf("content[%d].kind = %q, want %q", i, relAll.Content[i].Kind, want)
		}
	}
	eventParentRefs := store.Events()[len(store.Events())-1].Payload["parent_refs"].(map[string]any)
	for key, wantLen := range map[string]int{"baselines": 1, "changes": 1, "stories": 1, "iterations": 1} {
		if got := len(eventParentRefs[key].([]any)); got != wantLen {
			t.Errorf("event parent_refs[%s] len = %d, want %d", key, got, wantLen)
		}
	}

	// Containment and tenant checks apply to every non-iteration kind.
	if _, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.0.1"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.0.1"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "baseline", "id": basePriv}}),
	}); aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Errorf("content outside release scope = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	if _, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.0.2"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.0.2"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "story", "id": storyB}}),
	}); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("cross-tenant content = %+v, want 404", aerr)
	}
	h.contents.setTransform(func(_ int, kind string, info ReleaseContentInfo) (ReleaseContentInfo, *Error) {
		if kind == "story" {
			// Simulate a reader returning a non-read permission key.
			info.ReadPermission = PermRequirementTransition
		}
		return info, nil
	})
	if _, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.0.3"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.0.3"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "story", "id": storyA}}),
	}); aerr == nil || aerr.Code != CodeInternal {
		t.Errorf("non-read content permission = %+v, want 500 INTERNAL", aerr)
	}
	h.contents.setTransform(nil)

	// A missing content reader fails closed for non-iteration writes while
	// iteration references continue to work; reads hide unverifiable content.
	svcNoReader := NewPlanningService(h.rt.Authorizer(), store, h.reqs, nil, func() time.Time { return *now })
	if _, aerr := svcNoReader.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.1.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.1.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "baseline", "id": basePriv}}),
	}); aerr == nil || aerr.Code != CodeInternal {
		t.Errorf("missing content reader write = %+v, want 500 INTERNAL", aerr)
	}
	iterOnly, aerr := svcNoReader.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "10.1.1"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/10.1.1"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "iteration", "id": iter.ID}}),
	})
	if aerr != nil || len(iterOnly.Content) != 1 {
		t.Errorf("iteration-only release without content reader = %#v err=%+v", iterOnly, aerr)
	}

	// A workspace release with a readable change and an unreadable private
	// baseline filters content in list, detail and write responses; replacement
	// attempts cannot drop hidden stored content.
	wsRel, aerr := svc.CreateRelease(ctx, admin, wsScope, ReleaseCreateRequest{
		Scope:  &wsScope,
		Number: planningRawJSON(t, "12.0.0"),
		Name:   planningRawJSON(t, "Workspace release"),
		Kind:   planningRawJSON(t, "major"),
		Main:   planningRawJSON(t, "main"),
		Target: planningRawJSON(t, "release/12.0.0"),
		Content: planningRawJSON(t, []map[string]any{
			{"kind": "change", "id": h.reqA},
			{"kind": "baseline", "id": basePriv},
		}),
	})
	if aerr != nil {
		t.Fatalf("create workspace release: %+v", aerr)
	}
	wsRelID := mustUUID(t, wsRel.ID)

	leadDetail, aerr := svc.GetRelease(ctx, lead, wsScope, wsRelID)
	if aerr != nil {
		t.Fatalf("lead get workspace release: %+v", aerr)
	}
	if len(leadDetail.Content) != 1 || leadDetail.Content[0].Kind != "change" || leadDetail.Content[0].ID != h.reqA {
		t.Errorf("lead filtered content = %#v", leadDetail.Content)
	}
	leadList, _, aerr := svc.ListReleases(ctx, lead, wsScope, PlanningListQuery{}, Page{})
	if aerr != nil {
		t.Fatalf("lead list workspace releases: %+v", aerr)
	}
	foundLead := false
	for _, item := range leadList {
		if item.ID == wsRel.ID {
			foundLead = true
			if len(item.Content) != 1 || item.Content[0].Kind != "change" {
				t.Errorf("lead list release content = %#v", item.Content)
			}
		}
	}
	if !foundLead {
		t.Fatalf("lead list missing workspace release")
	}
	adminDetail, aerr := svc.GetRelease(ctx, admin, wsScope, wsRelID)
	if aerr != nil || len(adminDetail.Content) != 2 {
		t.Errorf("admin workspace release content = %#v err=%+v", adminDetail.Content, aerr)
	}
	noReaderDetail, aerr := svcNoReader.GetRelease(ctx, admin, wsScope, wsRelID)
	if aerr != nil {
		t.Fatalf("no-reader get release: %+v", aerr)
	}
	if len(noReaderDetail.Content) != 0 {
		t.Errorf("no-reader detail exposed unverifiable content = %#v", noReaderDetail.Content)
	}

	leadRenamed, aerr := svc.PatchRelease(ctx, lead, wsScope, wsRelID, ReleasePatchRequest{Name: planningRawJSON(t, "Lead renamed")}, 1)
	if aerr != nil {
		t.Fatalf("lead rename workspace release: %+v", aerr)
	}
	if len(leadRenamed.Content) != 1 || leadRenamed.Content[0].Kind != "change" {
		t.Errorf("lead write response exposed hidden content = %#v", leadRenamed.Content)
	}
	storedWsRel, _ := store.GetRelease(ctx, wsRelID)
	if len(storedWsRel.Content) != 2 {
		t.Errorf("lead rename dropped hidden stored content = %#v", storedWsRel.Content)
	}
	beforeEvents := len(store.Events())
	if _, aerr := svc.PatchRelease(ctx, lead, wsScope, wsRelID, ReleasePatchRequest{
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	}, 2); aerr == nil || aerr.Code != CodeDenied {
		t.Errorf("lead replace with hidden stored content = %+v, want 403 DENIED", aerr)
	}
	storedWsRel, _ = store.GetRelease(ctx, wsRelID)
	if storedWsRel.Rev != 2 || len(storedWsRel.Content) != 2 || len(store.Events()) != beforeEvents {
		t.Errorf("denied replacement mutated stored release: %#v events=%d/%d", storedWsRel, len(store.Events()), beforeEvents)
	}
	replacedByAdmin, aerr := svc.PatchRelease(ctx, admin, wsScope, wsRelID, ReleasePatchRequest{
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	}, 2)
	if aerr != nil || len(replacedByAdmin.Content) != 1 {
		t.Errorf("admin replace content = %#v err=%+v", replacedByAdmin, aerr)
	}
	noReaderAfterReplace, aerr := svcNoReader.GetRelease(ctx, admin, wsScope, wsRelID)
	if aerr != nil || len(noReaderAfterReplace.Content) != 0 {
		t.Errorf("no-reader detail after replace = %#v err=%+v", noReaderAfterReplace, aerr)
	}

	// Parent references follow the same readability filtering on reads.
	privateParent, aerr := svc.CreateRelease(ctx, admin, projPriv, ReleaseCreateRequest{
		Scope:   &projPriv,
		Number:  planningRawJSON(t, "13.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/13.0.0"),
		Content: json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create private parent: %+v", aerr)
	}
	wsChild, aerr := svc.CreateRelease(ctx, admin, wsScope, ReleaseCreateRequest{
		Scope:   &wsScope,
		Number:  planningRawJSON(t, "13.0.1"),
		Kind:    planningRawJSON(t, "temp"),
		Parent:  planningRawJSON(t, privateParent.ID),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/13.0.1"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	})
	if aerr != nil {
		t.Fatalf("create workspace child: %+v", aerr)
	}
	leadChild, aerr := svc.GetRelease(ctx, lead, wsScope, mustUUID(t, wsChild.ID))
	if aerr != nil {
		t.Fatalf("lead get workspace child: %+v", aerr)
	}
	if leadChild.Parent != nil || len(leadChild.Content) != 1 {
		t.Errorf("lead child view parent=%v content=%#v", leadChild.Parent, leadChild.Content)
	}
	adminChild, aerr := svc.GetRelease(ctx, admin, wsScope, mustUUID(t, wsChild.ID))
	if aerr != nil || adminChild.Parent == nil || *adminChild.Parent != privateParent.ID {
		t.Errorf("admin child view = %#v err=%+v", adminChild, aerr)
	}
}

func TestPlanningRemediationPolicyScopeCoverageMemory(t *testing.T) {
	h, _ := newPlanningHTTPHarness(t)
	ctx := context.Background()
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	projA := h.projAScope()
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}

	createPolicy := func(body map[string]any, idem string) map[string]any {
		t.Helper()
		rec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, body), writeHeaders(idem, ""))
		return decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	}
	policyScope := func(policy map[string]any) string {
		return policy["scope"].(map[string]any)["kind"].(string)
	}
	requirePolicyDenied := func(policyID, idem string, wantStatus int, wantCode string, wantOld, wantNew Scope) {
		t.Helper()
		h.audit.Reset()
		rec := h.do(http.MethodPatch, APIPrefix+"/policies/"+policyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wantNew}), writeHeaders(idem, "1"))
		assertError(t, rec, wantStatus, wantCode)
		stored, aerr := h.policies.GetPolicy(ctx, policyID)
		if aerr != nil {
			t.Fatalf("get policy after denied scope update: %+v", aerr)
		}
		if stored.Rev != 1 || !samePolicyScope(stored.Scope, wantOld) {
			t.Errorf("denied scope update mutated policy: %#v", stored)
		}
		for _, a := range h.audit.Records() {
			if a.Action == string(PermPolicyManage) && a.Result == "success" && a.TargetID == policyID {
				t.Errorf("denied scope update wrote success audit: %#v", a)
			}
		}
		if wantCode == CodeScopeMismatch {
			var denied bool
			for _, a := range h.audit.Records() {
				if a.Action == string(PermPolicyManage) && a.Result == "denied" && a.ReasonCode == CodeScopeMismatch && a.TargetID == policyID {
					denied = true
					if a.Metadata["old_scope"] != wantOld.ScopeKey() || a.Metadata["new_scope"] != wantNew.ScopeKey() {
						t.Errorf("scope denial audit metadata = %#v", a.Metadata)
					}
				}
			}
			if !denied {
				t.Errorf("scope denial audit missing: %#v", h.audit.Records())
			}
		}
	}

	wsPolicy := createPolicy(map[string]any{
		"scope": wsA1, "action": "iteration.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}, "pol-scope-ws")
	wsPolicyID := wsPolicy["id"].(string)

	// Narrowing workspace -> project is rejected with SCOPE_MISMATCH, leaves the
	// policy untouched and records a denied policy.manage audit, not a success.
	requirePolicyDenied(wsPolicyID, "pol-scope-narrow", http.StatusUnprocessableEntity, CodeScopeMismatch, wsA1, projA)
	// Moving across workspaces in the same tenant does not cover the stored
	// workspace scope and is rejected without mutation.
	requirePolicyDenied(wsPolicyID, "pol-scope-cross-ws", http.StatusUnprocessableEntity, CodeScopeMismatch, wsA1, wsA2)
	// A nonexistent project in the same tenant workspace is hidden as 404.
	missingProject := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: testUUID(t, 8801)}
	requirePolicyDenied(wsPolicyID, "pol-scope-missing-project", http.StatusNotFound, CodeNotFound, wsA1, missingProject)
	// A new scope in another tenant is hidden as 404.
	requirePolicyDenied(wsPolicyID, "pol-scope-cross-tenant", http.StatusNotFound, CodeNotFound, wsA1, projB)

	// Updating with the same scope remains valid and bumps rev.
	h.audit.Reset()
	rec := h.do(http.MethodPatch, APIPrefix+"/policies/"+wsPolicyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsA1}), writeHeaders("pol-scope-same", "1"))
	same := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if same["rev"] != float64(2) || policyScope(same) != "workspace" {
		t.Fatalf("same-scope update = %#v", same)
	}
	var sameAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.TargetID == wsPolicyID && a.Metadata["action"] == "updated" {
			sameAudit = true
		}
	}
	if !sameAudit {
		t.Errorf("same-scope update success audit missing: %#v", h.audit.Records())
	}

	// Widening project -> workspace is allowed, bumps rev and records old/new
	// scopes in the success audit.
	projPolicy := createPolicy(map[string]any{
		"scope": projA, "action": "release.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}, "pol-scope-proj")
	projPolicyID := projPolicy["id"].(string)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+projPolicyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsA1}), writeHeaders("pol-scope-widen", "1"))
	widened := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if widened["rev"] != float64(2) || policyScope(widened) != "workspace" || widened["scope"].(map[string]any)["workspace_id"] != h.wsA1 {
		t.Fatalf("widened policy = %#v", widened)
	}
	var widenAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.TargetID == projPolicyID && a.Metadata["action"] == "updated" {
			widenAudit = true
			if a.Metadata["old_scope"] != projA.ScopeKey() || a.Metadata["new_scope"] != wsA1.ScopeKey() {
				t.Errorf("widen audit scope metadata = %#v", a.Metadata)
			}
		}
	}
	if !widenAudit {
		t.Errorf("widened update success audit missing: %#v", h.audit.Records())
	}
}

func TestPlanningRemediationScopeChangeOldEdgesAndArchivedRefs(t *testing.T) {
	h, svc, store, _ := newPlanningServiceForTest(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	projA := h.projAScope()
	start := time.Date(2027, 4, 1, 0, 0, 0, 0, time.UTC)

	iter, aerr := svc.CreateIteration(ctx, admin, wsA1, IterationCreateRequest{
		Scope:          &wsA1,
		Name:           planningRawJSON(t, "Old requirement edge"),
		RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	})
	if aerr != nil {
		t.Fatalf("create iteration: %+v", aerr)
	}
	iterID := mustUUID(t, iter.ID)
	eventsBefore, outboxBefore := len(store.Events()), len(store.Outbox())
	_, aerr = svc.PatchIteration(ctx, admin, wsA1, iterID, IterationPatchRequest{
		Scope:          planningRawJSON(t, wsA2),
		RequirementIDs: json.RawMessage(`[]`),
	}, 1)
	if aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Fatalf("iteration scope change with out-of-scope old requirement and empty replacement = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	storedIter, _ := store.GetIteration(ctx, iterID)
	if storedIter.Rev != 1 || storedIter.ScopeKey != mustUUID(t, h.wsA1) || len(storedIter.RequirementIDs) != 1 || storedIter.RequirementIDs[0] != mustUUID(t, h.reqA) {
		t.Errorf("rejected iteration scope+replace mutated stored row: %#v", storedIter)
	}
	if len(store.Events()) != eventsBefore || len(store.Outbox()) != outboxBefore {
		t.Errorf("rejected iteration scope+replace emitted events/outbox: %d/%d want %d/%d", len(store.Events()), len(store.Outbox()), eventsBefore, outboxBefore)
	}

	rel, aerr := svc.CreateRelease(ctx, admin, wsA1, ReleaseCreateRequest{
		Scope:   &wsA1,
		Number:  planningRawJSON(t, "5.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/5.0.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	})
	if aerr != nil {
		t.Fatalf("create release: %+v", aerr)
	}
	relID := mustUUID(t, rel.ID)
	eventsBefore, outboxBefore = len(store.Events()), len(store.Outbox())
	_, aerr = svc.PatchRelease(ctx, admin, wsA1, relID, ReleasePatchRequest{
		Scope:   planningRawJSON(t, wsA2),
		Content: json.RawMessage(`[]`),
	}, 1)
	if aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Fatalf("release scope change with out-of-scope old content and empty replacement = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	storedRel, _ := store.GetRelease(ctx, relID)
	if storedRel.Rev != 1 || storedRel.ScopeKey != mustUUID(t, h.wsA1) || len(storedRel.Content) != 1 || storedRel.Content[0].ID != mustUUID(t, h.reqA) {
		t.Errorf("rejected release scope+replace mutated stored row: %#v", storedRel)
	}
	if len(store.Events()) != eventsBefore || len(store.Outbox()) != outboxBefore {
		t.Errorf("rejected release scope+replace emitted events/outbox: %d/%d want %d/%d", len(store.Events()), len(store.Outbox()), eventsBefore, outboxBefore)
	}

	// An old parent edge outside the new scope rejects even when the request
	// replaces it with a parent inside the new scope and clears content.
	oldParent, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope: &projA, Number: planningRawJSON(t, "6.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/6.0.0"), Content: json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create old parent: %+v", aerr)
	}
	newParent, aerr := svc.CreateRelease(ctx, admin, wsA2, ReleaseCreateRequest{
		Scope: &wsA2, Number: planningRawJSON(t, "7.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/7.0.0"), Content: json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create new parent: %+v", aerr)
	}
	child, aerr := svc.CreateRelease(ctx, admin, wsA1, ReleaseCreateRequest{
		Scope: &wsA1, Number: planningRawJSON(t, "6.0.1"), Kind: planningRawJSON(t, "patch"),
		Parent: planningRawJSON(t, oldParent.ID), Main: planningRawJSON(t, "main"),
		Target: planningRawJSON(t, "release/6.0.1"), Content: json.RawMessage(`[]`),
	})
	if aerr != nil {
		t.Fatalf("create child release: %+v", aerr)
	}
	childID := mustUUID(t, child.ID)
	eventsBefore, outboxBefore = len(store.Events()), len(store.Outbox())
	_, aerr = svc.PatchRelease(ctx, admin, wsA1, childID, ReleasePatchRequest{
		Scope:   planningRawJSON(t, wsA2),
		Parent:  planningRawJSON(t, newParent.ID),
		Content: json.RawMessage(`[]`),
	}, 1)
	if aerr == nil || aerr.Code != CodeScopeMismatch {
		t.Fatalf("release scope change with out-of-scope old parent = %+v, want 422 SCOPE_MISMATCH", aerr)
	}
	storedChild, _ := store.GetRelease(ctx, childID)
	if storedChild.Rev != 1 || storedChild.ScopeKey != mustUUID(t, h.wsA1) || storedChild.ParentID == nil || *storedChild.ParentID != mustUUID(t, oldParent.ID) || len(storedChild.Content) != 0 {
		t.Errorf("rejected release parent scope change mutated stored row: %#v", storedChild)
	}
	if len(store.Events()) != eventsBefore || len(store.Outbox()) != outboxBefore {
		t.Errorf("rejected release parent scope change emitted events/outbox: %d/%d want %d/%d", len(store.Events()), len(store.Outbox()), eventsBefore, outboxBefore)
	}

	// Archived requirements cannot be newly associated or replace an existing
	// set; the stored iteration and event stream stay unchanged.
	archivedReqID := mustUUID(t, testUUID(t, 88051))
	h.reqs.add(archivedReqID, projA, "draft", 1, false)
	eventsBefore, outboxBefore = len(store.Events()), len(store.Outbox())
	_, aerr = svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
		Scope:          &projA,
		Name:           planningRawJSON(t, "Archived requirement create"),
		RequirementIDs: planningRawJSON(t, []string{archivedReqID.String()}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	})
	if aerr == nil || aerr.Code != CodeInvalidEdge {
		t.Fatalf("create with archived requirement = %+v, want 422 INVALID_EDGE", aerr)
	}
	_, aerr = svc.PatchIteration(ctx, admin, wsA1, iterID, IterationPatchRequest{
		RequirementIDs: planningRawJSON(t, []string{archivedReqID.String()}),
	}, 1)
	if aerr == nil || aerr.Code != CodeInvalidEdge {
		t.Fatalf("replace with archived requirement = %+v, want 422 INVALID_EDGE", aerr)
	}
	storedIter, _ = store.GetIteration(ctx, iterID)
	if storedIter.Rev != 1 || len(storedIter.RequirementIDs) != 1 || storedIter.RequirementIDs[0] != mustUUID(t, h.reqA) {
		t.Errorf("rejected archived replacement mutated stored iteration: %#v", storedIter)
	}
	if len(store.Events()) != eventsBefore || len(store.Outbox()) != outboxBefore {
		t.Errorf("rejected archived references emitted events/outbox: %d/%d want %d/%d", len(store.Events()), len(store.Outbox()), eventsBefore, outboxBefore)
	}
}
