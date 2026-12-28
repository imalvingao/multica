package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type fakeReleaseGateReader struct {
	mu    sync.Mutex
	items map[string][]MissingGateItem
}

func newFakeReleaseGateReader() *fakeReleaseGateReader {
	return &fakeReleaseGateReader{items: map[string][]MissingGateItem{}}
}

func (f *fakeReleaseGateReader) set(releaseID string, items ...MissingGateItem) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(items) == 0 {
		delete(f.items, releaseID)
		return
	}
	f.items[releaseID] = items
}

func (f *fakeReleaseGateReader) MissingReleaseGateItems(_ context.Context, _ string, releaseID string) ([]MissingGateItem, *Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := append([]MissingGateItem{}, f.items[releaseID]...)
	return out, nil
}

type execLocalHarness struct {
	*testHarness
	tplStore   *MemoryTemplateStore
	reqStore   *MemoryRequirementStore
	attStore   *MemoryAttachmentStore
	baseStore  *MemoryBaselineStore
	epicStore  *MemoryEpicStore
	solStore   *MemorySolutionStore
	storyStore *MemoryStoryStore
	planning   *MemoryPlanningStore
	syncStore  *MemorySyncStore
	upstream   *fakeStoryUpstream
	gates      *fakeReleaseGateReader
	storySvc   *StoryService
	now        time.Time
	keySeq     int
}

func newExecLocalHarness(t *testing.T) *execLocalHarness {
	t.Helper()
	base := newHarness(t)
	h := &execLocalHarness{testHarness: base}
	h.tplStore = NewMemoryTemplateStore()
	h.reqStore = NewMemoryRequirementStore()
	h.attStore = NewMemoryAttachmentStore()
	h.baseStore = NewMemoryBaselineStore(h.reqStore, NewMemoryEventStore())
	h.epicStore = NewMemoryEpicStore()
	h.solStore = NewMemorySolutionStore()
	h.storyStore = NewMemoryStoryStore()
	h.planning = NewMemoryPlanningStore()
	h.syncStore = h.planning.SyncStore().(*MemorySyncStore)
	h.upstream = newFakeStoryUpstream()
	h.gates = newFakeReleaseGateReader()
	h.now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	h.epicStore.SetChildren(h.solStore, h.storyStore)
	h.storyStore.SetEpics(h.epicStore)
	h.storyStore.SetSyncStore(h.syncStore)
	clock := func() time.Time {
		h.now = h.now.Add(time.Second)
		return h.now
	}
	base.router = chi.NewRouter()
	base.rt = Mount(base.router, Deps{
		Directory:      base.dir,
		Policies:       base.policies,
		PolicyAdmin:    base.policies,
		Idempotency:    base.idem,
		Audit:          base.audit,
		Requirements:   base.reqs,
		ReleaseContent: base.contents,
		Planning:       h.planning,
		Sync:           h.syncStore,
		ReleaseGates:   h.gates,
		Now:            clock,
	})
	epicSvc := RegisterEpicRoutes(base.rt, EpicDeps{Epics: h.epicStore, Baselines: h.baseStore, Requirements: h.reqStore, Solutions: h.solStore, Stories: h.storyStore})
	solSvc := RegisterSolutionRoutes(base.rt, SolutionDeps{Solutions: h.solStore, Epics: h.epicStore, Attachments: h.attStore, Stories: h.storyStore})
	h.storySvc = RegisterStoryRoutes(base.rt, StoryDeps{
		Stories: h.storyStore, Epics: h.epicStore, Solutions: h.solStore,
		Baselines: h.baseStore, Requirements: h.reqStore, Templates: h.tplStore,
		Planning: h.planning, Upstream: h.upstream,
	})
	epicSvc.Now = clock
	solSvc.Now = clock
	base.rt.RegisterPlanningRoutes()
	base.rt.RegisterSyncRoutes()
	return h
}

func (h *execLocalHarness) scope() Scope { return h.projAScope() }

func (h *execLocalHarness) nextKey(prefix string) string {
	h.keySeq++
	return prefix + "-" + string(rune('a'+h.keySeq%26)) + string(rune('0'+h.keySeq%10))
}

func (h *execLocalHarness) identity(user string) Identity {
	return Identity{TenantID: h.tenantA, UserID: user, EffectiveUserID: user, ActorType: authz.ActorUser, Source: authz.SourceJWT}
}

func (h *execLocalHarness) seedRequirementBaseline(t *testing.T, title string) (string, string) {
	t.Helper()
	scope := h.scope()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	reqID := mustUUIDString(t)
	baselineID := mustUUIDString(t)
	req := RequirementRecord{
		ID: reqID, Scope: scope, Type: "requirement", TemplateID: mustUUIDString(t), Title: title, State: "baseline_confirmed",
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now, CurrentBaseline: baselineID,
	}
	h.reqStore.mu.Lock()
	h.reqStore.records[reqID] = req
	h.reqStore.mu.Unlock()
	confirmedAt := now
	base := BaselineRecord{
		ID: baselineID, Scope: scope, RequirementID: reqID, No: 1, State: "confirmed",
		Title: title + " baseline", Target: "baseline_confirmed",
		Snapshot: map[string]any{
			"title": title + " baseline", "goal": "Ship execution local fields", "target": "baseline_confirmed",
			"scope_boundary": "Execution local", "acceptance_criteria": []any{"Persisted"},
			"priority": "high", "constraints": []any{"No schema rewrite"}, "roles": []any{"reviewer"},
			"dependency_risks": []any{"Event retention"}, "expected_at": "2027-01-15",
		},
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now, ConfirmedAt: &confirmedAt,
	}
	h.baseStore.mu.Lock()
	h.baseStore.records[baselineID] = base
	h.baseStore.mu.Unlock()
	return reqID, baselineID
}

func mustUUIDString(t *testing.T) string {
	t.Helper()
	id := testUUID(t, mustSeq())
	return id
}

var uuidSeq int

func mustSeq() int {
	uuidSeq++
	return 90000 + uuidSeq
}

func (h *execLocalHarness) createEpic(t *testing.T, baselineID string) string {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/epics", humanP(h.memberA), jsonBody(map[string]any{
		"scope": h.scope(), "title": "Execution local epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-epic")})
	data := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	return data["id"].(string)
}

func (h *execLocalHarness) createStory(t *testing.T, epicID, title string, progress int) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/stories", humanP(h.memberA), jsonBody(map[string]any{
		"scope": h.scope(), "epic": epicID, "title": title, "progress": progress,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-story")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalHarness) createIteration(t *testing.T, name string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), jsonBody(map[string]any{
		"scope": h.scope(), "name": name, "start_at": "2027-01-04T00:00:00Z", "end_at": "2027-01-25T00:00:00Z",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-iter")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalHarness) createRelease(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"scope": h.scope(), "name": "Release", "main": "main", "target": "release/1.0", "content": []any{}}
	for k, v := range payload {
		body[k] = v
	}
	rec := h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), jsonBody(body), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-rel")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalHarness) syncIteration(t *testing.T, iterID string) Iteration {
	t.Helper()
	iter, aerr := h.planning.GetIteration(context.Background(), mustUUID(t, iterID))
	if aerr != nil {
		t.Fatalf("load iteration master: %+v", aerr)
	}
	local := map[string]any{}
	if existing, err := h.syncStore.GetExecutionIteration(context.Background(), iter.TenantID, iter.ID); err == nil {
		local = existing.Local
	}
	scope := shared.Scope{Kind: shared.ScopeKind(iter.ScopeKind), TenantID: iter.TenantID, WorkspaceID: iter.WorkspaceID, ProjectID: iter.ProjectID, ScopeKey: iter.ScopeKey}
	h.syncStore.PutIterationProjection(IterationProjection{
		ID: iter.ID, TenantID: iter.TenantID, Scope: scope, Rev: 1,
		Name: iter.Name, Goal: iter.Goal, RequirementIDs: iter.RequirementIDs,
		StartAt: iter.StartAt, EndAt: iter.EndAt, State: iter.State,
		SourceVersion: iter.SourceVersion, SourceUpdatedAt: iter.UpdatedAt,
		SyncStatus: SyncStatusSuccess, AppliedSourceVersion: iter.SourceVersion, AppliedSeq: iter.SourceVersion,
		ObservedSourceVersion: iter.SourceVersion, Local: local, UpdatedAt: iter.UpdatedAt,
	})
	return iter
}

func (h *execLocalHarness) syncRelease(t *testing.T, relID string) Release {
	t.Helper()
	rel, aerr := h.planning.GetRelease(context.Background(), mustUUID(t, relID))
	if aerr != nil {
		t.Fatalf("load release master: %+v", aerr)
	}
	local := map[string]any{}
	if existing, err := h.syncStore.GetExecutionRelease(context.Background(), rel.TenantID, rel.ID); err == nil {
		local = existing.Local
	}
	scope := shared.Scope{Kind: shared.ScopeKind(rel.ScopeKind), TenantID: rel.TenantID, WorkspaceID: rel.WorkspaceID, ProjectID: rel.ProjectID, ScopeKey: rel.ScopeKey}
	h.syncStore.PutReleaseProjection(ReleaseProjection{
		ID: rel.ID, TenantID: rel.TenantID, Scope: scope, Rev: 1,
		Number: rel.Number, Name: rel.Name, Kind: rel.Kind, ParentID: rel.ParentID,
		Main: rel.Main, Target: rel.Target, MustMerge: rel.MustMerge, Content: rel.Content,
		State: rel.State, PublishedAt: rel.PublishedAt, ClosedAt: rel.ClosedAt,
		SourceVersion: rel.SourceVersion, SourceUpdatedAt: rel.UpdatedAt,
		SyncStatus: SyncStatusSuccess, AppliedSourceVersion: rel.SourceVersion, AppliedSeq: rel.SourceVersion,
		ObservedSourceVersion: rel.SourceVersion, Local: local, UpdatedAt: rel.UpdatedAt,
	})
	return rel
}

func (h *execLocalHarness) transitionRelease(t *testing.T, relID, to, rev string) {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/releases/"+relID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": to}), writeHeaders(h.nextKey("exec-rel-tr-"+to), rev))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncRelease(t, relID)
}

func (h *execLocalHarness) transitionIteration(t *testing.T, iterID, to, rev string) {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": to}), writeHeaders(h.nextKey("exec-iter-tr-"+to), rev))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncIteration(t, iterID)
}

func (h *execLocalHarness) releaseDetail(t *testing.T, relID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/releases/"+relID+"?"+h.scopeQuery(h.scope()), humanP(h.memberA), "", nil)
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func (h *execLocalHarness) iterationDetail(t *testing.T, iterID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID+"?"+h.scopeQuery(h.scope()), humanP(h.memberA), "", nil)
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func (h *execLocalHarness) mergeRelease(t *testing.T, user, relID, rev, key string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	return h.do(http.MethodPost, APIPrefix+"/execution/releases/"+relID+"/merge", humanP(user), jsonBody(body), writeHeaders(key, rev))
}

func mergeBody(source, target, status string) map[string]any {
	body := map[string]any{"source": source, "target": target, "status": status}
	if status != MergeBackStatusPending {
		body["commit"] = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
		body["pr"] = "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
		body["proof"] = map[string]any{"type": "pr", "ref": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1", "note": "merged"}
	}
	return body
}

func (h *execLocalHarness) executionReleaseItem(t *testing.T, relID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/execution/releases?"+h.scopeQuery(h.scope()), humanP(h.memberA), "", nil)
	items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	for _, item := range items {
		if item["id"] == relID {
			return item
		}
	}
	t.Fatalf("execution release %s not found in %#v", relID, items)
	return nil
}

func (h *execLocalHarness) executionIterationItem(t *testing.T, iterID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+h.scopeQuery(h.scope()), humanP(h.memberA), "", nil)
	items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	for _, item := range items {
		if item["id"] == iterID {
			return item
		}
	}
	t.Fatalf("execution iteration %s not found in %#v", iterID, items)
	return nil
}

func localStringList(t *testing.T, local map[string]any, key string) []string {
	t.Helper()
	raw, ok := local[key].([]any)
	if !ok {
		t.Fatalf("local.%s is not an array: %#v", key, local[key])
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(string))
	}
	return out
}

func localProgress(t *testing.T, local map[string]any) (int, int) {
	t.Helper()
	p, ok := local["progress"].(map[string]any)
	if !ok {
		t.Fatalf("local.progress missing: %#v", local)
	}
	return int(p["total"].(float64)), int(p["done"].(float64))
}

func TestMergeBackEndpointAndReleaseGateMemory(t *testing.T) {
	h := newExecLocalHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "Merge-back feature")
	_ = h.createEpic(t, baselineID)

	major := h.createRelease(t, map[string]any{"number": "1.0.0", "kind": "major", "target": "release/1.0.0"})
	majorID := major["id"].(string)
	patch := h.createRelease(t, map[string]any{"number": "1.0.1", "kind": "patch", "parent": majorID, "target": "release/1.0.1"})
	patchID := patch["id"].(string)
	if patch["must_merge"] != true {
		t.Fatalf("patch must_merge = %v, want true", patch["must_merge"])
	}
	h.syncRelease(t, majorID)
	patchRel := h.syncRelease(t, patchID)

	// Execution projections stay read-only: no write route for the collection/item.
	for _, path := range []string{"/execution/iterations", "/execution/releases"} {
		for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
			rec := h.do(method, APIPrefix+path, humanP(h.adminA), "{}", writeHeaders(h.nextKey("exec-ro"), "1"))
			if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
				t.Fatalf("%s %s status=%d body=%s", method, path, rec.Code, rec.Body.String())
			}
		}
	}

	masterBefore := h.releaseDetail(t, patchID)
	eventsBefore := len(h.planning.Events())

	// Authorization and request preconditions.
	rec := h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.guestA), jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders("merge-guest-denied", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.outsiderB), jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders("merge-outsider-denied", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Missing If-Match / Idempotency-Key and stale rev.
	rec = h.mergeRelease(t, h.memberA, patchID, "", "merge-no-ifmatch", mergeBody("feature/1.0.1", "main", MergeBackStatusPending))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA), jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), map[string]string{HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.mergeRelease(t, h.memberA, patchID, "99", "merge-stale-rev", mergeBody("feature/1.0.1", "main", MergeBackStatusPending))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Field validation matrix.
	validationCases := []struct {
		name  string
		body  map[string]any
		field string
	}{
		{"blank source", mergeBody("  ", "main", MergeBackStatusPending), "source"},
		{"blank target", mergeBody("feature/1.0.1", "", MergeBackStatusPending), "target"},
		{"bad status", mergeBody("feature/1.0.1", "main", "done"), "status"},
		{"merged without commit", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1", "proof": map[string]any{"type": "pr", "ref": "x"}}, "commit"},
		{"bad commit", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "commit": "not-a-sha", "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1", "proof": map[string]any{"type": "pr", "ref": "x"}}, "commit"},
		{"merged without pr", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "proof": map[string]any{"type": "pr", "ref": "x"}}, "pr"},
		{"bad pr", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "pr": "not-a-uuid", "proof": map[string]any{"type": "pr", "ref": "x"}}, "pr"},
		{"merged without proof", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"}, "proof"},
		{"bad proof type", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "merged", "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904", "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1", "proof": map[string]any{"type": "video", "ref": "x"}}, "proof.type"},
		{"unknown master field", map[string]any{"source": "feature/1.0.1", "target": "main", "status": "pending", "state": "closed"}, "state"},
	}
	for i, tc := range validationCases {
		rec = h.mergeRelease(t, h.memberA, patchID, "1", "merge-invalid-"+string(rune('a'+i)), tc.body)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if tc.field != "" && e.Field != tc.field {
			t.Errorf("%s field = %q, want %q", tc.name, e.Field, tc.field)
		}
	}
	// Failed attempts must not change master data, merge evidence, or events.
	masterAfterFailures := h.releaseDetail(t, patchID)
	if string(mustJSON(t, masterBefore)) != string(mustJSON(t, masterAfterFailures)) {
		t.Fatalf("failed merge attempts changed release master:\nbefore=%v\nafter=%v", masterBefore, masterAfterFailures)
	}
	if len(h.planning.Events()) != eventsBefore {
		t.Fatalf("failed merge attempts appended planning events")
	}
	if _, found, aerr := h.syncStore.GetReleaseMergeBack(context.Background(), mustUUID(t, h.tenantA), mustUUID(t, patchID)); aerr != nil || found {
		t.Fatalf("failed merge attempts wrote evidence: found=%v err=%+v", found, aerr)
	}

	// Pending merge records info/evidence and updates only the local projection.
	h.transitionRelease(t, patchID, ReleaseStatusInDevelopment, "1")
	h.transitionRelease(t, patchID, ReleaseStatusPendingPublish, "2")
	h.transitionRelease(t, patchID, ReleaseStatusPublished, "3")
	masterPublished := h.releaseDetail(t, patchID)
	eventsBeforeMerge := len(h.planning.Events())
	patchRel = h.syncRelease(t, patchID)
	if patchRel.SourceVersion != 4 {
		t.Fatalf("published patch source_version=%d, want 4", patchRel.SourceVersion)
	}
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-pending", mergeBody("feature/1.0.1", "main", MergeBackStatusPending))
	pendingView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if pendingView["release_id"] != patchID || pendingView["required_merge_satisfied"] != false {
		t.Fatalf("pending merge view = %#v", pendingView)
	}
	if items, ok := pendingView["missing_gate_items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("missing_gate_items = %#v, want []", pendingView["missing_gate_items"])
	}
	pendingMB := pendingView["merge_back"].(map[string]any)
	if pendingMB["status"] != MergeBackStatusPending || pendingMB["source"] != "feature/1.0.1" || pendingMB["target"] != "main" || pendingMB["updated_at"] == nil {
		t.Fatalf("pending merge_back = %#v", pendingMB)
	}
	// Master is untouched by local merge-back writes and no planning event is emitted.
	if string(mustJSON(t, masterPublished)) != string(mustJSON(t, h.releaseDetail(t, patchID))) {
		t.Fatalf("merge-back write changed demand release master")
	}
	if len(h.planning.Events()) != eventsBeforeMerge {
		t.Fatalf("merge-back write appended planning events")
	}
	// Local projection exposes merge_back and preserves acceptance summary defaults.
	local := h.executionReleaseItem(t, patchID)["local"].(map[string]any)
	mbView := local["merge_back"].(map[string]any)
	if mbView["status"] != MergeBackStatusPending || mbView["source"] != "feature/1.0.1" || mbView["target"] != "main" {
		t.Fatalf("execution local merge_back = %#v", mbView)
	}

	// Gate reader items surface on merge and acceptance pre-check.
	gateID := mustUUIDString(t)
	h.gates.set(patchID, MissingGateItem{GateID: gateID, Stage: "S4", Status: "pending", Reason: "QA pending"})
	gateCheck, aerr := h.rt.sync.CheckReleaseAcceptanceGate(context.Background(), h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil {
		t.Fatalf("CheckReleaseAcceptanceGate: %+v", aerr)
	}
	if gateCheck.Allowed || gateCheck.BlockedReason != "merge_required" || gateCheck.RequiredMergeSatisfied || len(gateCheck.MissingGateItems) != 1 {
		t.Fatalf("gate pre-check before merge = %+v", gateCheck)
	}
	h.gates.set(patchID)

	// Merged with the wrong trunk does not satisfy close or acceptance gates.
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-wrong-trunk", mergeBody("feature/1.0.1", "develop", MergeBackStatusMerged))
	wrongView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if wrongView["required_merge_satisfied"] != true {
		t.Fatalf("wrong-trunk merge required_merge_satisfied = %#v", wrongView)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders("close-wrong-trunk", "4"))
	assertError(t, rec, http.StatusConflict, CodeMergeRequired)
	gateCheck, aerr = h.rt.sync.CheckReleaseAcceptanceGate(context.Background(), h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil {
		t.Fatalf("gate check wrong trunk: %+v", aerr)
	}
	if gateCheck.Allowed || gateCheck.BlockedReason != "merge_back_mismatch" {
		t.Fatalf("gate pre-check wrong trunk = %+v", gateCheck)
	}

	// Correct trunk and verify progression; downgrade is rejected.
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-correct-trunk", mergeBody("feature/1.0.1", "main", MergeBackStatusMerged))
	mergedView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	mergedMB := mergedView["merge_back"].(map[string]any)
	if mergedMB["status"] != MergeBackStatusMerged || mergedMB["target"] != "main" || mergedMB["commit"] != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" || mergedMB["pr"] != "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" {
		t.Fatalf("merged merge_back = %#v", mergedMB)
	}
	if proof, ok := mergedMB["proof"].(map[string]any); !ok || proof["type"] != "pr" || proof["ref"] != "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" {
		t.Fatalf("merged proof = %#v", mergedMB["proof"])
	}
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-downgrade", mergeBody("feature/1.0.1", "main", MergeBackStatusPending))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-verify", mergeBody("feature/1.0.1", "main", MergeBackStatusVerified))
	verifyView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if verifyView["merge_back"].(map[string]any)["status"] != MergeBackStatusVerified || verifyView["required_merge_satisfied"] != true {
		t.Fatalf("verified merge view = %#v", verifyView)
	}
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-downgrade-merged", mergeBody("feature/1.0.1", "main", MergeBackStatusMerged))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Idempotent replay returns the original response for the same key and body.
	replayBody := mergeBody("feature/1.0.1", "main", MergeBackStatusVerified)
	rec = h.mergeRelease(t, h.memberA, patchID, "4", "merge-verify", replayBody)
	replayView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rec.Header().Get(HeaderReplayed) != "true" || replayView["merge_back"].(map[string]any)["status"] != MergeBackStatusVerified {
		t.Fatalf("merge replay replayed=%q view=%#v", rec.Header().Get(HeaderReplayed), replayView)
	}

	// Acceptance pre-check now allows the release.
	gateCheck, aerr = h.rt.sync.CheckReleaseAcceptanceGate(context.Background(), h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil || !gateCheck.Allowed || gateCheck.BlockedReason != "" || !gateCheck.RequiredMergeSatisfied {
		t.Fatalf("gate pre-check after verified merge = %+v err=%+v", gateCheck, aerr)
	}
	// Missing execution gates still block acceptance.
	h.gates.set(patchID, MissingGateItem{GateID: gateID, Stage: "S4", Status: "pending", Reason: "QA pending"})
	gateCheck, aerr = h.rt.sync.CheckReleaseAcceptanceGate(context.Background(), h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil || gateCheck.Allowed || gateCheck.BlockedReason != "gates_pending" {
		t.Fatalf("gate pre-check with missing gate = %+v err=%+v", gateCheck, aerr)
	}
	h.gates.set(patchID)

	// Closing a must_merge release is allowed once merge evidence is complete.
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders("close-merged-patch", "4"))
	closed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if closed["state"] != ReleaseStatusClosed || closed["closed_at"] == nil {
		t.Fatalf("closed patch release = %#v", closed)
	}
	// The merge-back records remain the only evidence for the closed release.
	var stored MergeBackRecord
	var found bool
	stored, found, aerr = h.syncStore.GetReleaseMergeBack(context.Background(), mustUUID(t, h.tenantA), mustUUID(t, patchID))
	if aerr != nil || !found || stored.Status != MergeBackStatusVerified || stored.Target != "main" || stored.Commit == nil || stored.PR == nil || stored.Proof == nil {
		t.Fatalf("stored merge_back = %+v found=%v err=%+v", stored, found, aerr)
	}

	// A major release with must_merge=false closes without merge evidence, and a
	// stale projection cannot record merge evidence.
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusInDevelopment}), writeHeaders("major-tr-1", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncRelease(t, majorID)
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusPendingPublish}), writeHeaders("major-tr-2", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncRelease(t, majorID)
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusPublished}), writeHeaders("major-tr-3", "3"))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncRelease(t, majorID)
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders("major-tr-close", "4"))
	majorClosed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if majorClosed["state"] != ReleaseStatusClosed {
		t.Fatalf("major release close = %#v", majorClosed)
	}

	// Stale projection blocks merge recording until sync catches up.
	stalePatch := h.createRelease(t, map[string]any{"number": "1.0.2", "kind": "patch", "parent": majorID, "target": "release/1.0.2"})
	staleID := stalePatch["id"].(string)
	h.syncRelease(t, staleID)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+staleID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Renamed before merge"}), writeHeaders("stale-patch-rename", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.mergeRelease(t, h.memberA, staleID, "2", "merge-stale-projection", mergeBody("feature/1.0.2", "main", MergeBackStatusMerged))
	assertError(t, rec, http.StatusServiceUnavailable, CodeSyncUnavailable)
	h.syncRelease(t, staleID)
	rec = h.mergeRelease(t, h.memberA, staleID, "2", "merge-after-sync", mergeBody("feature/1.0.2", "main", MergeBackStatusMerged))
	decodeSuccess(t, rec, http.StatusOK)
}

func TestExecutionLocalStoryBindingsMemory(t *testing.T) {
	h := newExecLocalHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "Story binding feature")
	epicID := h.createEpic(t, baselineID)
	story1 := h.createStory(t, epicID, "First story", 40)
	story1ID := story1["id"].(string)
	story2 := h.createStory(t, epicID, "Second story", 40)
	story2ID := story2["id"].(string)

	iter := h.createIteration(t, "Sprint 7")
	iterID := iter["id"].(string)
	major := h.createRelease(t, map[string]any{"number": "2.0.0", "kind": "major", "target": "release/2.0.0"})
	relID := major["id"].(string)
	h.syncIteration(t, iterID)
	h.syncRelease(t, relID)

	iterBefore := h.iterationDetail(t, iterID)
	relBefore := h.releaseDetail(t, relID)

	// Both targets are empty before any story link.
	iterItem := h.executionIterationItem(t, iterID)
	if ids := localStringList(t, iterItem["local"].(map[string]any), "story_ids"); len(ids) != 0 {
		t.Fatalf("iteration story_ids before links = %v", ids)
	}
	relItem := h.executionReleaseItem(t, relID)
	if ids := localStringList(t, relItem["local"].(map[string]any), "story_ids"); len(ids) != 0 {
		t.Fatalf("release story_ids before links = %v", ids)
	}

	// A story can belong to an iteration and a release at the same time.
	rec := h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA), peopleJSON(t, map[string]any{"progress": 100}), writeHeaders("story1-progress", "1"))
	story1Data := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if story1Data["progress"] != float64(100) || story1Data["rev"] != float64(2) {
		t.Fatalf("story1 after progress patch = %#v", story1Data)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+story1ID+"/links", humanP(h.memberA), peopleJSON(t, map[string]any{"iteration": iterID, "release": relID}), writeHeaders("story1-links", "2"))
	story1Data = requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	kinds := map[string]bool{}
	for _, raw := range story1Data["links"].([]any) {
		kinds[raw.(map[string]any)["kind"].(string)] = true
	}
	if !kinds["iteration"] || !kinds["release"] {
		t.Fatalf("story1 links = %#v", story1Data["links"])
	}

	iterLocal := h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("iteration story_ids after link = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 1 || done != 1 {
		t.Fatalf("iteration progress after link = %d/%d, want 1/1", done, total)
	}
	relLocal := h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if ids := localStringList(t, relLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("release story_ids after link = %v", ids)
	}
	if total, done := localProgress(t, relLocal); total != 1 || done != 1 {
		t.Fatalf("release progress after link = %d/%d, want 1/1", done, total)
	}

	// Second story linked only to the iteration; progress is derived from >= 100.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+story2ID+"/links", humanP(h.memberA), peopleJSON(t, map[string]any{"iteration": iterID}), writeHeaders("story2-links", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 2 {
		t.Fatalf("iteration story_ids with two stories = %v", ids)
	} else {
		sort.Strings(ids)
		want := []string{story1ID, story2ID}
		sort.Strings(want)
		if strings.Join(ids, ",") != strings.Join(want, ",") {
			t.Fatalf("iteration story_ids = %v, want %v", ids, want)
		}
	}
	if total, done := localProgress(t, iterLocal); total != 2 || done != 1 {
		t.Fatalf("iteration progress with two stories = %d/%d, want 2/1", done, total)
	}
	_ = h.executionReleaseItem(t, relID)

	// Updating progress refreshes the local counters in both targets.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA), peopleJSON(t, map[string]any{"progress": 50}), writeHeaders("story1-progress-2", "3"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if total, done := localProgress(t, iterLocal); total != 2 || done != 0 {
		t.Fatalf("iteration progress after lowering story1 = %d/%d, want 2/0", done, total)
	}
	relLocal = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if total, done := localProgress(t, relLocal); total != 1 || done != 0 {
		t.Fatalf("release progress after lowering story1 = %d/%d, want 1/0", done, total)
	}

	// Archiving a story removes it from local binding and progress.
	rec = h.do(http.MethodDelete, APIPrefix+"/stories/"+story2ID, humanP(h.adminA), "", writeHeaders("story2-archive", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("iteration story_ids after archive = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 1 || done != 0 {
		t.Fatalf("iteration progress after archive = %d/%d, want 1/0", done, total)
	}

	// Unlinking the iteration clears only that target; the release binding stays.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+story1ID+"/links", humanP(h.memberA), peopleJSON(t, map[string]any{"iteration": nil}), writeHeaders("story1-unlink-iter", "4"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 0 {
		t.Fatalf("iteration story_ids after unlink = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 0 || done != 0 {
		t.Fatalf("iteration progress after unlink = %d/%d, want 0/0", done, total)
	}
	relLocal = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if ids := localStringList(t, relLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("release story_ids after iteration unlink = %v", ids)
	}

	// Reverse association queries still resolve through work_link.
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(h.scope())+"&release_id="+relID, humanP(h.memberA), "", nil)
	releaseStories := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	if len(releaseStories) != 1 || releaseStories[0]["id"] != story1ID {
		t.Fatalf("stories by release = %#v", releaseStories)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(h.scope())+"&iteration_id="+iterID, humanP(h.memberA), "", nil)
	if iterationStories := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(iterationStories) != 0 {
		t.Fatalf("stories by unlinked iteration = %#v", iterationStories)
	}

	// Story link/progress writes never overwrite iteration or release master data.
	if string(mustJSON(t, iterBefore)) != string(mustJSON(t, h.iterationDetail(t, iterID))) {
		t.Fatalf("story local updates changed iteration master")
	}
	if string(mustJSON(t, relBefore)) != string(mustJSON(t, h.releaseDetail(t, relID))) {
		t.Fatalf("story local updates changed release master")
	}

	// Master planning fields remain read-only through story endpoints.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA), peopleJSON(t, map[string]any{"iteration": iterID}), writeHeaders("story1-master-iter", "5"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA), peopleJSON(t, map[string]any{"release": relID}), writeHeaders("story1-master-rel", "5"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
}

func TestReleaseAcceptanceSummaryAndStateIndependenceMemory(t *testing.T) {
	h := newExecLocalHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "Independent states feature")
	_ = h.createEpic(t, baselineID)
	iter := h.createIteration(t, "Sprint 8")
	iterID := iter["id"].(string)
	rel := h.createRelease(t, map[string]any{"number": "3.0.0", "kind": "major", "target": "release/3.0.0"})
	relID := rel["id"].(string)
	h.syncIteration(t, iterID)
	h.syncRelease(t, relID)
	relBefore := h.releaseDetail(t, relID)

	// Iteration completion does not publish or close any release.
	h.transitionIteration(t, iterID, IterationStatusInProgress, "1")
	h.transitionIteration(t, iterID, IterationStatusCompleted, "2")
	relAfterIter := h.releaseDetail(t, relID)
	if relAfterIter["state"] != ReleaseStatusPlan {
		t.Fatalf("iteration completion changed release state: %#v", relAfterIter["state"])
	}
	iterDetail := h.iterationDetail(t, iterID)
	if iterDetail["state"] != IterationStatusCompleted {
		t.Fatalf("iteration state = %#v", iterDetail["state"])
	}

	// Acceptance summary update changes only execution local fields.
	summaryAt := time.Date(2027, 1, 20, 9, 0, 0, 0, time.UTC)
	summary, aerr := h.rt.sync.RecordReleaseAcceptanceSummary(context.Background(), h.tenantA, relID, AcceptanceResultPassed, 2, summaryAt)
	if aerr != nil {
		t.Fatalf("RecordReleaseAcceptanceSummary: %+v", aerr)
	}
	if summary.Result != AcceptanceResultPassed || summary.Round != 2 || summary.UpdatedAt != summaryAt.Format(RFC3339) {
		t.Fatalf("summary = %+v", summary)
	}
	local := h.executionReleaseItem(t, relID)["local"].(map[string]any)
	stored := local["acceptance_summary"].(map[string]any)
	if stored["result"] != AcceptanceResultPassed || stored["round"] != float64(2) || stored["updated_at"] != summaryAt.Format(RFC3339) {
		t.Fatalf("execution local acceptance_summary = %#v", stored)
	}
	if string(mustJSON(t, relBefore)) != string(mustJSON(t, h.releaseDetail(t, relID))) {
		t.Fatalf("acceptance summary update changed release master")
	}
	if _, aerr := h.rt.sync.RecordReleaseAcceptanceSummary(context.Background(), h.tenantA, relID, "unknown", 0, summaryAt); aerr == nil || aerr.Code != CodeInvalidField {
		t.Fatalf("invalid summary error = %+v, want INVALID_FIELD", aerr)
	}

	// Release publish/close does not complete the iteration or alter acceptance summary.
	h.transitionRelease(t, relID, ReleaseStatusInDevelopment, "1")
	h.transitionRelease(t, relID, ReleaseStatusPendingPublish, "2")
	h.transitionRelease(t, relID, ReleaseStatusPublished, "3")
	h.transitionRelease(t, relID, ReleaseStatusClosed, "4")
	if got := h.iterationDetail(t, iterID)["state"]; got != IterationStatusCompleted {
		t.Fatalf("release publish/close changed iteration state to %#v", got)
	}
	local = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	stored = local["acceptance_summary"].(map[string]any)
	if stored["result"] != AcceptanceResultPassed || stored["round"] != float64(2) {
		t.Fatalf("release close changed acceptance_summary: %#v", stored)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return raw
}
