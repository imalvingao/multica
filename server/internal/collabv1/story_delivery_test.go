package collabv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type fakeStoryUpstream struct {
	mu     sync.RWMutex
	issues map[string]StoryIssue
	runs   map[string]StoryRun
	prs    map[string]StoryPullRequest
	seq    int
}

func newFakeStoryUpstream() *fakeStoryUpstream {
	return &fakeStoryUpstream{
		issues: map[string]StoryIssue{},
		runs:   map[string]StoryRun{},
		prs:    map[string]StoryPullRequest{},
	}
}

func (f *fakeStoryUpstream) addIssue(scope Scope, title, status string) StoryIssue {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	id := uuid.NewString()
	issue := StoryIssue{
		ID: id, TenantID: scope.TenantID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID,
		Title: title, Status: status, Number: 100 + f.seq,
	}
	f.issues[id] = issue
	return issue
}

func (f *fakeStoryUpstream) addRun(tenantID, issueID, status string) StoryRun {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.NewString()
	run := StoryRun{ID: id, TenantID: tenantID, IssueID: issueID, AgentID: uuid.NewString(), Status: status, CreatedAt: time.Date(2026, 12, 27, 12, 30, 0, 0, time.UTC)}
	f.runs[id] = run
	return run
}

func (f *fakeStoryUpstream) addPR(tenantID, issueID, title, state string) StoryPullRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.NewString()
	pr := StoryPullRequest{
		ID: id, TenantID: tenantID, IssueID: issueID, WorkspaceID: "", Provider: "github",
		Title: title, State: state, URL: "https://example.invalid/pr/1", Number: 1,
		UpdatedAt: time.Date(2026, 12, 27, 12, 31, 0, 0, time.UTC),
	}
	f.prs[id] = pr
	return pr
}

func (f *fakeStoryUpstream) LookupIssue(_ context.Context, tenantID, issueID string) (StoryIssue, *Error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	issue, ok := f.issues[issueID]
	if !ok || issue.TenantID != tenantID {
		return StoryIssue{}, ErrNotFoundWithField("issue", "issue not found")
	}
	return issue, nil
}

func (f *fakeStoryUpstream) LookupRun(_ context.Context, tenantID, runID string) (StoryRun, *Error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	run, ok := f.runs[runID]
	if !ok || run.TenantID != tenantID {
		return StoryRun{}, ErrNotFoundWithField("run", "run not found")
	}
	return run, nil
}

func (f *fakeStoryUpstream) LookupPullRequest(_ context.Context, tenantID, prID string) (StoryPullRequest, *Error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	pr, ok := f.prs[prID]
	if !ok || pr.TenantID != tenantID {
		return StoryPullRequest{}, ErrNotFoundWithField("pr", "pr not found")
	}
	return pr, nil
}

func (f *fakeStoryUpstream) ListEvidenceForIssues(_ context.Context, tenantID string, issueIDs []string) (StoryUpstreamEvidence, *Error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	wanted := map[string]bool{}
	for _, id := range issueIDs {
		wanted[id] = true
	}
	out := StoryUpstreamEvidence{Runs: []StoryRun{}, PullRequests: []StoryPullRequest{}}
	for _, run := range f.runs {
		if run.TenantID == tenantID && wanted[run.IssueID] {
			out.Runs = append(out.Runs, run)
		}
	}
	for _, pr := range f.prs {
		if pr.TenantID == tenantID && wanted[pr.IssueID] {
			out.PullRequests = append(out.PullRequests, pr)
		}
	}
	return out, nil
}

func (f *fakeStoryUpstream) removeIssue(issueID string) {
	f.mu.Lock()
	delete(f.issues, issueID)
	f.mu.Unlock()
}

type fakeCreatorUpstream struct {
	*fakeStoryUpstream
	created []StoryIssue
	txSeen  pgx.Tx
}

func (f *fakeCreatorUpstream) CreateUnassignedIssueTx(_ context.Context, tx pgx.Tx, tenantID, _ string, scope Scope, title, description string) (StoryIssue, *Error) {
	if tx == nil {
		return StoryIssue{}, ErrInternal()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txSeen = tx
	id := uuid.NewString()
	issue := StoryIssue{ID: id, TenantID: tenantID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID, Title: title, Status: "todo", Number: 900}
	f.issues[id] = issue
	f.created = append(f.created, issue)
	return issue, nil
}

type storyHarness struct {
	*reqHarness
	baseStore  *MemoryBaselineStore
	epicStore  *MemoryEpicStore
	solStore   *MemorySolutionStore
	storyStore *MemoryStoryStore
	planning   *MemoryPlanningStore
	upstream   *fakeStoryUpstream
	storySvc   *StoryService
	clock      atomic.Int64
}

func newStoryHarness(t *testing.T) *storyHarness {
	t.Helper()
	return newStoryHarnessWithDeps(t, nil)
}

func newStoryHarnessWithDeps(t *testing.T, configure func(*StoryDeps, *storyHarness)) *storyHarness {
	t.Helper()
	rh := newReqHarness(t)
	h := &storyHarness{
		reqHarness: rh,
		baseStore:  NewMemoryBaselineStore(rh.reqStore, NewMemoryEventStore()),
		epicStore:  NewMemoryEpicStore(),
		solStore:   NewMemorySolutionStore(),
		storyStore: NewMemoryStoryStore(),
		planning:   NewMemoryPlanningStore(),
		upstream:   newFakeStoryUpstream(),
	}
	h.epicStore.SetChildren(h.solStore, h.storyStore)
	h.solStore.SetStories(h.storyStore)
	h.storyStore.SetEpics(h.epicStore)
	h.clock.Store(0)
	now := func() time.Time {
		base := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
		return base.Add(time.Duration(h.clock.Add(1)) * time.Second)
	}
	epicSvc := RegisterEpicRoutes(h.rt, EpicDeps{Epics: h.epicStore, Baselines: h.baseStore, Requirements: h.reqStore, Solutions: h.solStore, Stories: h.storyStore})
	solSvc := RegisterSolutionRoutes(h.rt, SolutionDeps{Solutions: h.solStore, Epics: h.epicStore, Attachments: h.attStore, Stories: h.storyStore})
	deps := StoryDeps{
		Stories: h.storyStore, Epics: h.epicStore, Solutions: h.solStore,
		Baselines: h.baseStore, Requirements: h.reqStore, Templates: h.store,
		Planning: h.planning, Upstream: h.upstream,
	}
	if configure != nil {
		configure(&deps, h)
	}
	h.storySvc = RegisterStoryRoutes(h.rt, deps)
	epicSvc.Now = now
	solSvc.Now = now
	h.storySvc.Now = now
	return h
}

func (h *storyHarness) seedTemplateLinkage(t *testing.T, scope Scope, linkage map[string]string) string {
	t.Helper()
	rec, err := h.store.Create(context.Background(), TemplateRecord{
		Scope: scope, Type: "requirement", Name: "story linkage template", State: TemplateVersionActive,
		StoryStateLinkage: linkage,
	}, h.memberA, time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed template: %+v", err)
	}
	return rec.ID
}

func (h *storyHarness) seedReqBaseline(t *testing.T, scope Scope, title, templateID, baselineState string, archived bool) (string, string) {
	t.Helper()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	reqID := uuid.NewString()
	baselineID := uuid.NewString()
	req := RequirementRecord{
		ID: reqID, Scope: scope, Type: "requirement", TemplateID: templateID, Title: title, State: "baseline_confirmed",
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	if baselineState == "confirmed" || baselineState == "superseded" {
		req.CurrentBaseline = baselineID
	}
	if archived {
		at := now
		req.ArchivedAt = &at
		req.ArchivedBy = h.adminA
	}
	h.reqStore.mu.Lock()
	h.reqStore.records[reqID] = req
	h.reqStore.mu.Unlock()
	base := BaselineRecord{
		ID: baselineID, Scope: scope, RequirementID: reqID, No: 1, State: baselineState,
		Title: title + " baseline", Target: "baseline_confirmed",
		Snapshot: map[string]any{
			"title": title + " baseline", "goal": "Ship baseline store", "target": "baseline_confirmed",
			"scope_boundary": "Store only", "acceptance_criteria": []any{"Persisted"},
			"priority": "high", "constraints": []any{"No schema rewrite"}, "roles": []any{"reviewer"},
			"dependency_risks": []any{"Event retention"}, "expected_at": "2027-01-15",
		},
		Rev: 2, CreatedBy: h.memberA, UpdatedBy: h.memberA, CreatedAt: now, UpdatedAt: now,
	}
	if baselineState == "confirmed" || baselineState == "superseded" {
		confirmedAt := now
		base.ConfirmedAt = &confirmedAt
	}
	h.baseStore.mu.Lock()
	h.baseStore.records[baselineID] = base
	h.baseStore.mu.Unlock()
	return reqID, baselineID
}

func (h *storyHarness) createEpic(t *testing.T, user, baselineID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/epics", user, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "title": "Story epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("epic-create")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *storyHarness) createSolution(t *testing.T, user, epicID, no string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/solutions", user, jsonBody(map[string]any{
		"scope": h.proj1Scope(), "epic": epicID, "type": "product", "no": no,
		"tag": "Tag " + no, "reason": "Reason " + no,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("sol-create")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *storyHarness) createStory(user string, payload map[string]any) *httptest.ResponseRecorder {
	return h.do(http.MethodPost, APIPrefix+"/stories", user, jsonBody(payload), map[string]string{HeaderIdempotencyKey: h.nextKey("story-create")})
}

func (h *storyHarness) seedPlanningIteration(scope Scope, name string, archived bool) string {
	id := uuid.NewString()
	parsed := uuid.MustParse(id)
	ws := uuid.MustParse(scope.WorkspaceID)
	pr := uuid.MustParse(scope.ProjectID)
	iter := Iteration{
		RecordMeta: shared.RecordMeta{
			ID: parsed, TenantID: uuid.MustParse(scope.TenantID), ScopeKind: shared.ScopeKind(scope.Kind),
			WorkspaceID: &ws, ProjectID: &pr, ScopeKey: pr, Rev: 1,
		},
		Name: name, Goal: "goal", StartAt: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
		EndAt: time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), State: IterationStatusPlan, SourceVersion: 1,
	}
	if archived {
		at := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
		iter.ArchivedAt = &at
	}
	h.planning.mu.Lock()
	h.planning.iterations[parsed] = iter
	h.planning.mu.Unlock()
	return id
}

func (h *storyHarness) seedPlanningRelease(scope Scope, number, name string, archived bool) string {
	id := uuid.NewString()
	parsed := uuid.MustParse(id)
	ws := uuid.MustParse(scope.WorkspaceID)
	pr := uuid.MustParse(scope.ProjectID)
	rel := Release{
		RecordMeta: shared.RecordMeta{
			ID: parsed, TenantID: uuid.MustParse(scope.TenantID), ScopeKind: shared.ScopeKind(scope.Kind),
			WorkspaceID: &ws, ProjectID: &pr, ScopeKey: pr, Rev: 1,
		},
		Number: number, Name: name, Kind: "major", Main: "main", Target: "main",
		State: ReleaseStatusPlan, SourceVersion: 1,
	}
	if archived {
		at := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
		rel.ArchivedAt = &at
	}
	h.planning.mu.Lock()
	h.planning.releases[parsed] = rel
	h.planning.mu.Unlock()
	return id
}

func storyLinkList(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["links"].([]any)
	if !ok {
		t.Fatalf("links is not an array: %#v", data["links"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(map[string]any))
	}
	return out
}

func storyEvidenceList(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["evidence"].([]any)
	if !ok {
		t.Fatalf("evidence is not an array: %#v", data["evidence"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(map[string]any))
	}
	return out
}

func storyMissingEvidence(t *testing.T, data map[string]any) []string {
	t.Helper()
	raw, ok := data["missing_evidence"].([]any)
	if !ok {
		t.Fatalf("missing_evidence is not an array: %#v", data["missing_evidence"])
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.(string))
	}
	return out
}

func TestStoryCreatePatchArchiveStateLinkage(t *testing.T) {
	h := newStoryHarness(t)
	scope := h.proj1Scope()
	tplID := h.seedTemplateLinkage(t, scope, map[string]string{"in_progress": "active", "done": "done"})
	reqID, baselineID := h.seedReqBaseline(t, scope, "Story requirement", tplID, "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	sol1 := h.createSolution(t, h.memberA, epicID, "v1")

	// Create: template linkage inherited, criteria/custom/owner persisted, detail trace and evidence gap returned.
	rec := h.createStory(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "type": "user_story", "title": "  Export audit events  ",
		"description": "Traceable export delivery", "owner": map[string]any{"type": "agent", "id": uuid.NewString()},
		"followers":     []string{h.leadA, h.memberA, h.leadA},
		"solution_refs": []string{sol1["id"].(string), sol1["id"].(string)},
		"criteria":      []string{"CSV download", "Audit log"},
		"custom":        map[string]any{"priority_note": "fast"},
		"progress":      10,
	})
	created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := created["id"].(string)
	if created["code"] != "ST-"+strings.ToUpper(strings.ReplaceAll(storyID, "-", "")[:8]) {
		t.Errorf("story code = %v", created["code"])
	}
	if created["title"] != "Export audit events" || created["description"] != "Traceable export delivery" || created["state"] != "draft" {
		t.Errorf("created story = %#v", created)
	}
	if created["owner_type"] != "agent" || created["owner_id"] == nil {
		t.Errorf("owner = %#v", created)
	}
	linkage, _ := created["state_linkage"].(map[string]any)
	if linkage["in_progress"] != "active" || linkage["done"] != "done" {
		t.Errorf("inherited state linkage = %#v", created["state_linkage"])
	}
	criteria, _ := created["criteria"].([]any)
	if len(criteria) != 2 || criteria[0] != "CSV download" {
		t.Errorf("criteria = %#v", created["criteria"])
	}
	custom, _ := created["custom"].(map[string]any)
	if custom["priority_note"] != "fast" {
		t.Errorf("custom = %#v", created["custom"])
	}
	followers, _ := created["followers"].([]any)
	if len(followers) != 2 {
		t.Errorf("followers not deduplicated: %#v", created["followers"])
	}
	refs, _ := created["solution_refs"].([]any)
	if len(refs) != 1 || refs[0] != sol1["id"] {
		t.Errorf("solution_refs = %#v", created["solution_refs"])
	}
	if missing := storyMissingEvidence(t, created); strings.Join(missing, ",") != "run,pr,test,delivery" {
		t.Errorf("missing evidence = %v", missing)
	}
	trace, _ := created["trace"].(map[string]any)
	if trace["requirement_id"] != reqID || trace["baseline_id"] != baselineID || trace["epic_id"] != epicID {
		t.Errorf("trace = %#v", trace)
	}
	if trace["requirement_title"] != "Story requirement" {
		t.Errorf("trace requirement title = %#v", trace["requirement_title"])
	}

	// Validation failures.
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Bad state", "state": "Not Valid"})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Bad owner", "owner": map[string]any{"type": "team", "id": uuid.NewString()}})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Bad criteria", "criteria": []string{" "}})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Bad custom", "custom": []string{"x"}})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.createStory(h.memberA, map[string]any{"scope": h.proj2Scope(), "epic": epicID, "title": "Scope mismatch"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = h.createStory(h.guestA, map[string]any{"scope": scope, "epic": epicID, "title": "Guest denied"})
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Solution references must exist, be unarchived, and belong to the same epic.
	_, otherBaseline := h.seedReqBaseline(t, scope, "Other epic req", "", "confirmed", false)
	otherEpic := h.createEpic(t, h.memberA, otherBaseline)
	otherSol := h.createSolution(t, h.memberA, otherEpic["id"].(string), "v1")
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Foreign solution", "solution_refs": []string{otherSol["id"].(string)}})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Missing solution", "solution_refs": []string{uuid.NewString()}})
	e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "solution_refs" {
		t.Errorf("solution_refs field = %q", e.Field)
	}

	// Story patch transitions state and atomically projects the linked epic state.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
		"state": "in_progress", "description": "Updated description", "progress": 40,
	}), writeHeaders(h.nextKey("story-patch"), "1"))
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["state"] != "in_progress" || patched["description"] != "Updated description" || patched["rev"] != float64(2) {
		t.Errorf("patched story = %#v", patched)
	}
	epicRec, err := h.epicStore.GetByID(context.Background(), epicID)
	if err != nil || epicRec.State != "active" || epicRec.Rev != 2 {
		t.Errorf("linked epic after story state change = %#v err=%+v", epicRec, err)
	}
	// Stale If-Match conflicts without side effects.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"title": "Stale"}), writeHeaders(h.nextKey("story-patch-stale"), "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Explicit state linkage override is configurable per story and applied on create.
	// Use the otherwise empty epic so the mapped state is the sole aggregate input.
	otherEpicID := otherEpic["id"].(string)
	rec = h.createStory(h.memberA, map[string]any{
		"scope": scope, "epic": otherEpicID, "title": "Override linkage", "state": "ready",
		"state_linkage": map[string]string{"ready": "blocked"},
	})
	override := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if override["state"] != "ready" {
		t.Errorf("override story = %#v", override)
	}
	otherRec, err := h.epicStore.GetByID(context.Background(), otherEpicID)
	if err != nil || otherRec.State != "blocked" {
		t.Errorf("epic after override story create = %#v err=%+v", otherRec, err)
	}

	// Archive soft-deletes and rejects later mutations.
	rec = h.do(http.MethodDelete, APIPrefix+"/stories/"+storyID, h.adminA, "", writeHeaders(h.nextKey("story-del"), "2"))
	archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archived["archived_at"] == nil || archived["rev"] != float64(3) {
		t.Errorf("archived story = %#v", archived)
	}
	if actions, _ := archived["allowed_actions"].([]any); len(actions) != 0 {
		t.Errorf("archived allowed_actions = %#v", archived["allowed_actions"])
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"title": "Nope"}), writeHeaders(h.nextKey("story-patch-arch"), "3"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Baseline gate: story creation under an epic whose baseline is no longer confirmed fails.
	_, baseline2 := h.seedReqBaseline(t, scope, "Baseline gate req", "", "confirmed", false)
	epic2 := h.createEpic(t, h.memberA, baseline2)
	h.baseStore.mu.Lock()
	b2 := h.baseStore.records[baseline2]
	b2.State = "draft"
	h.baseStore.records[baseline2] = b2
	h.baseStore.mu.Unlock()
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epic2["id"].(string), "title": "Unconfirmed"})
	e = assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("baseline gate field = %q", e.Field)
	}
}

func TestStoryLinksDispatchEvidenceAndTrace(t *testing.T) {
	h := newStoryHarness(t)
	scope := h.proj1Scope()
	otherScope := h.proj2Scope()
	tenantBScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	_, baselineID := h.seedReqBaseline(t, scope, "Delivery requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	sol := h.createSolution(t, h.memberA, epicID, "v1")
	rec := h.createStory(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "title": "Deliver audit export", "solution_refs": []string{sol["id"].(string)},
	})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)

	mainIssue := h.upstream.addIssue(scope, "Main delivery issue", "in_progress")
	subIssue := h.upstream.addIssue(scope, "Execution sub issue", "todo")
	outsideIssue := h.upstream.addIssue(otherScope, "Other project issue", "todo")
	foreignIssue := h.upstream.addIssue(tenantBScope, "Foreign issue", "todo")
	unlinkedIssue := h.upstream.addIssue(scope, "Unlinked issue", "todo")
	run := h.upstream.addRun(scope.TenantID, mainIssue.ID, "completed")
	pr := h.upstream.addPR(scope.TenantID, mainIssue.ID, "Deliver audit export PR", "open")
	linkedRun := h.upstream.addRun(scope.TenantID, unlinkedIssue.ID, "failed")
	iterID := h.seedPlanningIteration(scope, "Sprint 1", false)
	archivedIterID := h.seedPlanningIteration(scope, "Archived sprint", true)
	otherIterID := h.seedPlanningIteration(otherScope, "Other sprint", false)
	foreignIterID := h.seedPlanningIteration(tenantBScope, "Foreign sprint", false)
	releaseID := h.seedPlanningRelease(scope, "R1", "Release one", false)
	archivedReleaseID := h.seedPlanningRelease(scope, "R2", "Archived release", true)
	otherReleaseID := h.seedPlanningRelease(otherScope, "R3", "Other release", false)

	link := func(payload map[string]any, rev string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("story-link"), rev))
	}

	// Link main issue, iteration, release, and explicit test/delivery evidence.
	rec = link(map[string]any{
		"issue": mainIssue.ID, "primary": true, "iteration": iterID, "release": releaseID,
		"evidence": map[string]any{"test": "go test ./internal/collabv1", "delivery": "Delivery note v1"},
	}, "1")
	linked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if linked["rev"] != float64(2) {
		t.Errorf("linked story rev = %v", linked["rev"])
	}
	links := storyLinkList(t, linked)
	if len(links) != 3 {
		t.Fatalf("links after link call = %#v", links)
	}
	kinds := map[string]map[string]any{}
	for _, l := range links {
		kinds[l["kind"].(string)] = l
	}
	if kinds["issue"]["issue_id"] != mainIssue.ID || kinds["issue"]["primary"] != true {
		t.Errorf("issue link = %#v", kinds["issue"])
	}
	if kinds["issue"]["target_title"] != "Main delivery issue" || kinds["issue"]["target_state"] != "in_progress" {
		t.Errorf("issue link resolution = %#v", kinds["issue"])
	}
	if kinds["iteration"]["target_title"] != "Sprint 1" || kinds["release"]["target_title"] != "R1 Release one" {
		t.Errorf("planning link resolution = %#v / %#v", kinds["iteration"], kinds["release"])
	}
	// Upstream run/PR evidence resolved through the linked issue, plus explicit test/delivery evidence.
	evs := storyEvidenceList(t, linked)
	sources := map[string]int{}
	for _, ev := range evs {
		sources[ev["source"].(string)+":"+ev["kind"].(string)]++
	}
	if sources["upstream:run"] != 1 || sources["upstream:pr"] != 1 || sources["explicit:test"] != 1 {
		t.Errorf("evidence = %#v", evs)
	}
	for _, ev := range evs {
		if ev["source"] == "explicit" && ev["delivery_note"] != "Delivery note v1" {
			t.Errorf("explicit evidence delivery note = %#v", ev)
		}
	}
	if missing := storyMissingEvidence(t, linked); len(missing) != 0 {
		t.Errorf("missing evidence should be empty, got %v", missing)
	}
	trace, _ := linked["trace"].(map[string]any)
	if issues, _ := trace["issues"].([]any); len(issues) != 1 || issues[0] != mainIssue.ID {
		t.Errorf("trace issues = %#v", trace["issues"])
	}
	if trace["iteration"] != iterID || trace["release"] != releaseID {
		t.Errorf("trace planning = %#v", trace)
	}
	if runs, _ := trace["runs"].([]any); len(runs) != 1 || runs[0] != run.ID {
		t.Errorf("trace runs = %#v", trace["runs"])
	}
	if prs, _ := trace["pull_requests"].([]any); len(prs) != 1 || prs[0] != pr.ID {
		t.Errorf("trace prs = %#v", trace["pull_requests"])
	}
	if evidenceIDs, _ := trace["evidence_ids"].([]any); len(evidenceIDs) != 1 {
		t.Errorf("trace evidence ids = %#v", evidenceIDs)
	}

	// Link validation: hidden/cross-scope/archived targets fail without bumping rev.
	rec = link(map[string]any{"issue": uuid.NewString()}, "2")
	e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "issue" {
		t.Errorf("missing issue field = %q", e.Field)
	}
	rec = link(map[string]any{"issue": foreignIssue.ID}, "2")
	e = assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if e.Field != "issue" {
		t.Errorf("foreign issue field = %q", e.Field)
	}
	rec = link(map[string]any{"issue": outsideIssue.ID}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = link(map[string]any{"iteration": foreignIterID}, "2")
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = link(map[string]any{"iteration": otherIterID}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = link(map[string]any{"iteration": archivedIterID}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = link(map[string]any{"release": otherReleaseID}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = link(map[string]any{"release": archivedReleaseID}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = link(map[string]any{"evidence": map[string]any{"run": linkedRun.ID}}, "2")
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = link(map[string]any{"evidence": map[string]any{"run": uuid.NewString()}}, "2")
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Deduplicated evidence upsert keeps one row and still bumps story rev through the link mutation.
	rec = link(map[string]any{"evidence": map[string]any{"test": "go test ./internal/collabv1", "delivery": "Delivery note v1"}}, "2")
	afterDup := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if afterDup["rev"] != float64(3) {
		t.Errorf("story rev after duplicate evidence = %v", afterDup["rev"])
	}
	evs = storyEvidenceList(t, afterDup)
	explicitCount := 0
	for _, ev := range evs {
		if ev["source"] == "explicit" && ev["kind"] == "test" {
			explicitCount++
		}
	}
	if explicitCount != 1 {
		t.Errorf("duplicate evidence rows = %d, evs = %#v", explicitCount, evs)
	}

	// Reverse queries: issue, run, pr, iteration, release, requirement, baseline.
	for _, query := range []struct {
		label string
		url   string
	}{
		{"issue", "/stories?" + h.scopeQuery(scope) + "&issue=" + mainIssue.ID},
		{"run", "/stories?" + h.scopeQuery(scope) + "&run=" + run.ID},
		{"pr", "/stories?" + h.scopeQuery(scope) + "&pr=" + pr.ID},
		{"iteration", "/stories?" + h.scopeQuery(scope) + "&iteration=" + iterID},
		{"release", "/stories?" + h.scopeQuery(scope) + "&release=" + releaseID},
		{"baseline", "/stories?" + h.scopeQuery(scope) + "&baseline_id=" + baselineID},
		{"requirement", "/stories?" + h.scopeQuery(scope) + "&requirement_id=" + epic["requirement_id"].(string)},
	} {
		rec = h.do(http.MethodGet, APIPrefix+query.url, h.memberA, "", nil)
		items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
		if len(items) != 1 || items[0]["id"] != storyID {
			t.Errorf("reverse query %s = %#v", query.label, items)
		}
	}

	// Distinct reverse filters combine with AND.
	for _, query := range []struct {
		label string
		url   string
		want  int
	}{
		{"issue+iteration match", "/stories?" + h.scopeQuery(scope) + "&issue=" + mainIssue.ID + "&iteration=" + iterID, 1},
		{"issue+foreign iteration mismatch", "/stories?" + h.scopeQuery(scope) + "&issue=" + mainIssue.ID + "&iteration=" + foreignIterID, 0},
		{"run+pr match", "/stories?" + h.scopeQuery(scope) + "&run=" + run.ID + "&pr=" + pr.ID, 1},
		{"run+issue mismatch", "/stories?" + h.scopeQuery(scope) + "&run=" + run.ID + "&issue=" + unlinkedIssue.ID, 0},
	} {
		rec = h.do(http.MethodGet, APIPrefix+query.url, h.memberA, "", nil)
		items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
		if len(items) != query.want {
			t.Errorf("combined reverse query %s = %d items, want %d", query.label, len(items), query.want)
		}
	}

	// Dispatch binds a primary issue and execution sub-issues, an agent assignee, and a stage.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"issue": mainIssue.ID, "sub_issues": []string{subIssue.ID},
		"assignee": map[string]any{"type": "agent", "id": uuid.NewString()}, "stage": "dev",
	}), writeHeaders(h.nextKey("story-dispatch"), "3"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	dispatch, _ := dispatched["dispatch"].(map[string]any)
	if dispatch["assignee_type"] != "agent" || dispatch["stage"] != "dev" || dispatch["dispatched_at"] == nil {
		t.Errorf("dispatch = %#v", dispatched["dispatch"])
	}
	if dispatched["rev"] != float64(4) {
		t.Errorf("dispatched rev = %v", dispatched["rev"])
	}
	links = storyLinkList(t, dispatched)
	primaryCount, subLinked := 0, false
	for _, l := range links {
		if l["kind"] != "issue" {
			continue
		}
		if l["issue_id"] == mainIssue.ID && l["primary"] == true {
			primaryCount++
		}
		if l["issue_id"] == subIssue.ID && l["primary"] == false {
			subLinked = true
		}
	}
	if primaryCount != 1 || !subLinked {
		t.Errorf("dispatch issue links = %#v", links)
	}
	// Stale rev and denied guest link calls.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{"stage": "qa"}), writeHeaders(h.nextKey("story-dispatch-stale"), "3"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.guestA, jsonBody(map[string]any{"stage": "qa"}), writeHeaders(h.nextKey("story-dispatch-guest"), "4"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Secret-free tenant isolation: another tenant cannot read the story.
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Association-only mode: generation without a creation port is rejected.
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Generate issue story"})
	genStory := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+genStory["id"].(string)+"/dispatch", h.memberA, jsonBody(map[string]any{
		"generate_issue": true, "title": "Generated issue", "assignee": map[string]any{"type": "user", "id": h.memberA},
	}), writeHeaders(h.nextKey("story-dispatch-gen"), "1"))
	e = assertError(t, rec, http.StatusServiceUnavailable, "PORT_UNAVAILABLE")
	if e.Field != "issue" {
		t.Errorf("generate issue field = %q", e.Field)
	}
}

func TestStoryGenerationPortAndEvidenceGaps(t *testing.T) {
	var creator *fakeCreatorUpstream
	h := newStoryHarnessWithDeps(t, func(deps *StoryDeps, h *storyHarness) {
		creator = &fakeCreatorUpstream{fakeStoryUpstream: h.upstream}
		deps.Upstream = creator
		deps.Tx = &splitB3AFakeTxStarter{tx: &splitB3AFakeTx{}}
	})
	scope := h.proj1Scope()
	_, baselineID := h.seedReqBaseline(t, scope, "Generation requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	rec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Generate delivery"})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)

	// Generation through a wired creator port binds the new issue as primary.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"generate_issue": true, "title": "Generated main issue", "description": "Generated from story",
		"assignee": map[string]any{"type": "user", "id": h.memberA}, "stage": "build",
	}), writeHeaders(h.nextKey("story-dispatch-create"), "1"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if len(creator.created) != 1 || creator.created[0].Title != "Generated main issue" {
		t.Fatalf("created issues = %#v", creator.created)
	}
	links := storyLinkList(t, dispatched)
	if len(links) != 1 || links[0]["issue_id"] != creator.created[0].ID || links[0]["primary"] != true || links[0]["target_title"] != "Generated main issue" {
		t.Errorf("generated issue links = %#v", links)
	}
	missing := storyMissingEvidence(t, dispatched)
	if strings.Join(missing, ",") != "run,pr,test,delivery" {
		t.Errorf("missing evidence for fresh issue = %v", missing)
	}

	// Missing upstream issue is surfaced as unavailable back-link without failing the read.
	h.upstream.removeIssue(creator.created[0].ID)
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	detail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	links = storyLinkList(t, detail)
	if len(links) != 1 || links[0]["unavailable"] != true {
		t.Errorf("unavailable back-link = %#v", links)
	}
	// Explicit test-only evidence leaves run/pr/delivery gaps.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"test": "unit suite"},
	}), writeHeaders(h.nextKey("story-link-test"), "2"))
	testOnly := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	missing = storyMissingEvidence(t, testOnly)
	if strings.Join(missing, ",") != "run,pr,delivery" {
		t.Errorf("gaps with test evidence = %v", missing)
	}
	// Explicit delivery closes delivery gap.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"delivery": "release handoff"},
	}), writeHeaders(h.nextKey("story-link-delivery"), "3"))
	withDelivery := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	missing = storyMissingEvidence(t, withDelivery)
	if strings.Join(missing, ",") != "run,pr" {
		t.Errorf("gaps with delivery evidence = %v", missing)
	}
	// Delivered story transitions state and projects linked epic state if configured.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"issue": nil, "iteration": nil, "release": nil,
	}), writeHeaders(h.nextKey("story-link-clear"), "4"))
	cleared := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if len(storyLinkList(t, cleared)) != 0 {
		t.Errorf("cleared links = %#v", cleared["links"])
	}
}

func TestStoryPinnedBaselineSupersededAndDraftGates(t *testing.T) {
	h := newStoryHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedReqBaseline(t, scope, "Pinned baseline requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)

	// A confirmed change supersedes the pinned baseline. Existing epics keep
	// referencing the fixed baseline and remain deliverable.
	changeStore := NewMemoryChangeStore()
	h.baseStore.SetChangeStore(changeStore)
	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	change, cerr := changeStore.Create(context.Background(), ChangeRecord{
		Scope: scope, RequirementID: reqID, FromID: baselineID, Kind: "standard",
		Reason: "Expand approved scope", Delta: map[string]any{"scope_boundary": "Expanded baseline boundary"},
		Impact: map[string]any{"affected_acceptance_criteria": []any{"Persisted"}}, State: "draft",
	}, h.memberA, now)
	if cerr != nil {
		t.Fatalf("create memory change: %+v", cerr)
	}
	change, cerr = changeStore.Update(context.Background(), scope.TenantID, change.ID, change.Rev, ChangeRecord{
		Reason: change.Reason, Delta: change.Delta, Impact: change.Impact, State: "pending_confirm",
	}, h.memberA, now.Add(time.Second))
	if cerr != nil || change.State != "pending_confirm" {
		t.Fatalf("pending memory change = %+v err=%+v", change, cerr)
	}
	approved, aerr := h.baseStore.SupersedeForChange(context.Background(), ChangeApproveInput{
		ChangeID: change.ID, ChangeRev: change.Rev, RequirementID: reqID, SourceBaselineID: baselineID,
		Delta: change.Delta, Impact: change.Impact, Kind: change.Kind,
		Proof: Proof{Type: "file", Ref: "memory-change-proof"}, ActorID: h.memberA, ActorType: "user",
		TraceID: "memory-change-trace", Now: now.Add(2 * time.Second),
	})
	if aerr != nil || approved.Baseline.State != "confirmed" {
		t.Fatalf("approve memory change = %+v err=%+v", approved, aerr)
	}
	superseded, berr := h.baseStore.GetByID(context.Background(), baselineID)
	if berr != nil || superseded.State != "superseded" || superseded.ConfirmedAt == nil {
		t.Fatalf("memory baseline after change = %+v err=%+v", superseded, berr)
	}

	rec := h.createStory(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "title": "Deliver under superseded pinned baseline",
	})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if story["baseline_id"] != baselineID {
		t.Errorf("story baseline_id = %v, want pinned %s", story["baseline_id"], baselineID)
	}
	storyID := story["id"].(string)
	issue := h.upstream.addIssue(scope, "Pinned baseline issue", "todo")
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"issue": issue.ID, "stage": "dev",
	}), writeHeaders(h.nextKey("pinned-dispatch"), "1"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if dispatch, _ := dispatched["dispatch"].(map[string]any); dispatch["stage"] != "dev" {
		t.Errorf("dispatch under superseded baseline = %#v", dispatched["dispatch"])
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"test": "unit", "delivery": "done"},
	}), writeHeaders(h.nextKey("pinned-link"), "2"))
	linked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if len(storyEvidenceList(t, linked)) != 1 {
		t.Errorf("links under superseded baseline evidence = %#v", linked["evidence"])
	}

	// A draft or unconfirmed baseline still rejects create, dispatch, and links
	// with no story, dispatch, or link side effects.
	_, draftBaseline := h.seedReqBaseline(t, scope, "Draft gate requirement", "", "confirmed", false)
	epic2 := h.createEpic(t, h.memberA, draftBaseline)
	epic2ID := epic2["id"].(string)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epic2ID, "title": "Existing story before draft flip"})
	live := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	liveID := live["id"].(string)
	h.baseStore.mu.Lock()
	draft := h.baseStore.records[draftBaseline]
	draft.State = "draft"
	draft.ConfirmedAt = nil
	h.baseStore.records[draftBaseline] = draft
	h.baseStore.mu.Unlock()

	storiesBefore := len(h.storyStore.records)
	rec = h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epic2ID, "title": "Blocked by draft baseline"})
	e := assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("create draft gate field = %q", e.Field)
	}
	if len(h.storyStore.records) != storiesBefore {
		t.Errorf("create draft gate inserted story: before=%d after=%d", storiesBefore, len(h.storyStore.records))
	}

	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+liveID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"stage": "dev",
	}), writeHeaders(h.nextKey("draft-dispatch"), "1"))
	e = assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("dispatch draft gate field = %q", e.Field)
	}
	afterDispatch, _ := h.storyStore.GetByID(context.Background(), liveID)
	if afterDispatch.Rev != 1 || afterDispatch.DispatchStage != "" || afterDispatch.DispatchedAt != nil {
		t.Errorf("dispatch draft gate side effects = %#v", afterDispatch)
	}

	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+liveID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"test": "blocked"},
	}), writeHeaders(h.nextKey("draft-link"), "1"))
	e = assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("links draft gate field = %q", e.Field)
	}
	links, _ := h.storyStore.ListLinks(context.Background(), scope.TenantID, liveID)
	afterLink, _ := h.storyStore.GetByID(context.Background(), liveID)
	if len(links) != 0 || afterLink.Rev != 1 {
		t.Errorf("links draft gate side effects links=%d rev=%d", len(links), afterLink.Rev)
	}
}

func TestStoryStateLinkageNullMappingOnlyAndEpicProjection(t *testing.T) {
	h := newStoryHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedReqBaseline(t, scope, "Linkage requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	rec := h.createStory(h.memberA, map[string]any{
		"scope": scope, "epic": epicID, "title": "Linkage behavior", "state": "draft",
		"state_linkage": map[string]string{"in_progress": "active", "done": "done"},
	})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)
	epicBefore, _ := h.epicStore.GetByID(context.Background(), epicID)

	// Changing only the mapping does not rewrite the epic state or revision.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
		"state_linkage": map[string]string{"done": "done"},
	}), writeHeaders(h.nextKey("linkage-only"), "1"))
	mapped := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	epicAfterMapping, _ := h.epicStore.GetByID(context.Background(), epicID)
	if epicAfterMapping.State != epicBefore.State || epicAfterMapping.Rev != epicBefore.Rev {
		t.Errorf("mapping-only patch rewrote epic: before=%#v after=%#v", epicBefore, epicAfterMapping)
	}
	if linkage, _ := mapped["state_linkage"].(map[string]any); linkage["done"] != "done" {
		t.Errorf("mapping-only state_linkage = %#v", mapped["state_linkage"])
	}

	// A mapped state change projects the newly configured epic state.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"state": "done"}),
		writeHeaders(h.nextKey("linkage-done"), "2"))
	decodeSuccess(t, rec, http.StatusOK)
	epicAfterDone, _ := h.epicStore.GetByID(context.Background(), epicID)
	if epicAfterDone.State != "done" || epicAfterDone.Rev != epicAfterMapping.Rev+1 {
		t.Errorf("epic after mapped story transition = %#v", epicAfterDone)
	}

	// state_linkage: null clears the mapping without rewriting the epic.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"state_linkage": nil}),
		writeHeaders(h.nextKey("linkage-null"), "3"))
	cleared := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	clearedLinkage, ok := cleared["state_linkage"].(map[string]any)
	if !ok || len(clearedLinkage) != 0 {
		t.Errorf("state_linkage:null response = %#v", cleared["state_linkage"])
	}
	epicAfterNull, _ := h.epicStore.GetByID(context.Background(), epicID)
	if epicAfterNull.State != epicAfterDone.State || epicAfterNull.Rev != epicAfterDone.Rev {
		t.Errorf("state_linkage null rewrote epic: before=%#v after=%#v", epicAfterDone, epicAfterNull)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"state": "in_progress"}),
		writeHeaders(h.nextKey("linkage-clear-transition"), "4"))
	decodeSuccess(t, rec, http.StatusOK)
	// Without a state_linkage override the default split policy maps
	// in_progress to active, so the epic projection refreshes.
	epicAfterClearTransition, _ := h.epicStore.GetByID(context.Background(), epicID)
	if epicAfterClearTransition.State != "active" || epicAfterClearTransition.Rev != epicAfterNull.Rev+1 {
		t.Errorf("cleared mapping did not use the default policy: %#v", epicAfterClearTransition)
	}
}

func TestStoryVisibilityFilteringDetailAndList(t *testing.T) {
	h := newStoryHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedReqBaseline(t, scope, "Visibility requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	rec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Visibility story"})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)

	mainIssue := h.upstream.addIssue(scope, "Visible issue", "in_progress")
	run := h.upstream.addRun(scope.TenantID, mainIssue.ID, "completed")
	pr := h.upstream.addPR(scope.TenantID, mainIssue.ID, "Visible PR", "open")
	iterID := h.seedPlanningIteration(scope, "Visible sprint", false)
	releaseID := h.seedPlanningRelease(scope, "V1", "Visible release", false)

	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"issue": mainIssue.ID, "primary": true, "iteration": iterID, "release": releaseID,
	}), writeHeaders(h.nextKey("visibility-link"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"issue": mainIssue.ID, "test": "go test", "delivery": "handoff"},
	}), writeHeaders(h.nextKey("visibility-evidence"), "2"))
	decodeSuccess(t, rec, http.StatusOK)

	linkByKind := func(data map[string]any, kind string) map[string]any {
		for _, link := range storyLinkList(t, data) {
			if link["kind"] == kind {
				return link
			}
		}
		return nil
	}
	traceMap := func(data map[string]any) map[string]any {
		trace, _ := data["trace"].(map[string]any)
		return trace
	}
	listContainsStory := func(user, query string) bool {
		rec := h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+query, user, "", nil)
		for _, item := range listItems(t, decodeSuccess(t, rec, http.StatusOK)) {
			if item["id"] == storyID {
				return true
			}
		}
		return false
	}

	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	baselineDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if issueLink := linkByKind(baselineDetail, "issue"); issueLink == nil || issueLink["unavailable"] == true || issueLink["target_title"] != "Visible issue" {
		t.Errorf("baseline issue link = %#v", issueLink)
	}
	if iterLink := linkByKind(baselineDetail, "iteration"); iterLink == nil || iterLink["unavailable"] == true || iterLink["target_title"] != "Visible sprint" {
		t.Errorf("baseline iteration link = %#v", iterLink)
	}
	if relLink := linkByKind(baselineDetail, "release"); relLink == nil || relLink["unavailable"] == true || relLink["target_title"] != "V1 Visible release" {
		t.Errorf("baseline release link = %#v", relLink)
	}
	baselineEvidence := storyEvidenceList(t, baselineDetail)
	sources := map[string]int{}
	for _, ev := range baselineEvidence {
		sources[ev["source"].(string)+":"+ev["kind"].(string)]++
	}
	if sources["explicit:test"] != 1 || sources["upstream:run"] != 1 || sources["upstream:pr"] != 1 {
		t.Errorf("baseline evidence sources = %#v", sources)
	}
	if missing := storyMissingEvidence(t, baselineDetail); len(missing) != 0 {
		t.Errorf("baseline missing evidence = %v", missing)
	}
	baselineTrace := traceMap(baselineDetail)
	if baselineTrace["iteration"] != iterID || baselineTrace["release"] != releaseID ||
		!storyContainsString(baselineTrace["issues"], mainIssue.ID) ||
		!storyContainsString(baselineTrace["runs"], run.ID) ||
		!storyContainsString(baselineTrace["pull_requests"], pr.ID) ||
		len(baselineTrace["evidence_ids"].([]any)) != 1 {
		t.Errorf("baseline trace = %#v", baselineTrace)
	}
	for _, query := range []string{"&issue=" + mainIssue.ID, "&run=" + run.ID, "&pr=" + pr.ID, "&iteration=" + iterID, "&release=" + releaseID} {
		if !listContainsStory(h.memberA, query) {
			t.Errorf("authorized reverse filter %s did not find story", query)
		}
	}

	// Move the linked issue to another project scope in the same tenant. The
	// caller can still read the story, but must not see restricted issue data.
	otherScope := h.proj2Scope()
	h.upstream.mu.Lock()
	moved := h.upstream.issues[mainIssue.ID]
	moved.WorkspaceID = otherScope.WorkspaceID
	moved.ProjectID = otherScope.ProjectID
	h.upstream.issues[mainIssue.ID] = moved
	h.upstream.mu.Unlock()

	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	hiddenDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	hiddenIssueLink := linkByKind(hiddenDetail, "issue")
	if hiddenIssueLink == nil || hiddenIssueLink["unavailable"] != true {
		t.Errorf("moved issue link = %#v", hiddenIssueLink)
	}
	if _, leaked := hiddenIssueLink["target_title"]; leaked {
		t.Errorf("moved issue link leaked title: %#v", hiddenIssueLink)
	}
	if _, leaked := hiddenIssueLink["target_state"]; leaked {
		t.Errorf("moved issue link leaked state: %#v", hiddenIssueLink)
	}
	if _, leaked := hiddenIssueLink["issue_number"]; leaked {
		t.Errorf("moved issue link leaked number: %#v", hiddenIssueLink)
	}
	if evs := storyEvidenceList(t, hiddenDetail); len(evs) != 0 {
		t.Errorf("moved issue leaked evidence: %#v", evs)
	}
	if missing := storyMissingEvidence(t, hiddenDetail); strings.Join(missing, ",") != "run,pr,test,delivery" {
		t.Errorf("moved issue missing evidence = %v", missing)
	}
	hiddenTrace := traceMap(hiddenDetail)
	if len(hiddenTrace["issues"].([]any)) != 0 || len(hiddenTrace["runs"].([]any)) != 0 ||
		len(hiddenTrace["pull_requests"].([]any)) != 0 || len(hiddenTrace["evidence_ids"].([]any)) != 0 {
		t.Errorf("moved issue trace leaked targets: %#v", hiddenTrace)
	}
	if hiddenTrace["iteration"] != iterID || hiddenTrace["release"] != releaseID {
		t.Errorf("moved issue hid unrelated planning links: %#v", hiddenTrace)
	}
	for _, query := range []string{"&issue=" + mainIssue.ID, "&run=" + run.ID, "&pr=" + pr.ID} {
		if listContainsStory(h.memberA, query) {
			t.Errorf("hidden reverse filter %s still matched story", query)
		}
	}
	for _, query := range []string{"&iteration=" + iterID, "&release=" + releaseID} {
		if !listContainsStory(h.memberA, query) {
			t.Errorf("unrelated reverse filter %s should still match", query)
		}
	}

	// Restore the authorized control and revoke planning read permissions.
	h.upstream.mu.Lock()
	restored := h.upstream.issues[mainIssue.ID]
	restored.WorkspaceID = scope.WorkspaceID
	restored.ProjectID = scope.ProjectID
	h.upstream.issues[mainIssue.ID] = restored
	h.upstream.mu.Unlock()
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	restoredDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if evs := storyEvidenceList(t, restoredDetail); len(evs) != 3 {
		t.Errorf("restored evidence = %#v", evs)
	}

	h.policies.Add(Policy{ID: uuid.NewString(), TenantID: h.tenantA, Scope: scope, Action: PermIterationRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	h.policies.Add(Policy{ID: uuid.NewString(), TenantID: h.tenantA, Scope: scope, Action: PermReleaseRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})

	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	revokedDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	for _, kind := range []string{"iteration", "release"} {
		link := linkByKind(revokedDetail, kind)
		if link == nil || link["unavailable"] != true {
			t.Errorf("revoked %s link = %#v", kind, link)
		}
		if _, leaked := link["target_title"]; leaked {
			t.Errorf("revoked %s leaked title: %#v", kind, link)
		}
	}
	revokedTrace := traceMap(revokedDetail)
	if revokedTrace["iteration"] != nil || revokedTrace["release"] != nil {
		t.Errorf("revoked planning targets in trace = %#v", revokedTrace)
	}
	for _, query := range []string{"&iteration=" + iterID, "&release=" + releaseID} {
		if listContainsStory(h.memberA, query) {
			t.Errorf("revoked reverse filter %s still matched story", query)
		}
	}
	// Authorized control caller still resolves both planning links.
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.adminA, "", nil)
	controlDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	for _, kind := range []string{"iteration", "release"} {
		link := linkByKind(controlDetail, kind)
		if link == nil || link["unavailable"] == true || link["target_title"] == nil {
			t.Errorf("control %s link = %#v", kind, link)
		}
	}
	controlTrace := traceMap(controlDetail)
	if controlTrace["iteration"] != iterID || controlTrace["release"] != releaseID {
		t.Errorf("control trace = %#v", controlTrace)
	}
	for _, query := range []string{"&iteration=" + iterID, "&release=" + releaseID} {
		if !listContainsStory(h.adminA, query) {
			t.Errorf("control reverse filter %s did not find story", query)
		}
	}
}

func storyContainsString(raw any, want string) bool {
	items, ok := raw.([]any)
	if !ok {
		return false
	}
	for _, item := range items {
		if s, ok := item.(string); ok && s == want {
			return true
		}
	}
	return false
}

func TestStoryListCrossProjectFilteringAndRequestAudit(t *testing.T) {
	h := newStoryHarness(t)
	scope1 := h.proj1Scope()
	scope2 := h.proj2Scope()
	_, baseline1 := h.seedReqBaseline(t, scope1, "Cross-project P1 requirement", "", "confirmed", false)
	epic1 := h.createEpic(t, h.memberA, baseline1)
	story1 := requirementData(t, decodeSuccess(t, h.createStory(h.memberA, map[string]any{
		"scope": scope1, "epic": epic1["id"], "title": "Cross-project P1 story",
	}), http.StatusCreated))

	_, baseline2 := h.seedReqBaseline(t, scope2, "Cross-project P2 requirement", "", "confirmed", false)
	epic2Rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope2, "title": "Cross-project P2 epic", "baseline": baseline2,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("p2-epic-create")})
	epic2 := requirementData(t, decodeSuccess(t, epic2Rec, http.StatusCreated))
	story2 := requirementData(t, decodeSuccess(t, h.createStory(h.memberA, map[string]any{
		"scope": scope2, "epic": epic2["id"], "title": "Cross-project P2 story",
	}), http.StatusCreated))

	workspaceScope := h.scope(ScopeKindWorkspace, h.tenantA, h.wsA1, "")
	listIDs := func() []string {
		rec := h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(workspaceScope), h.memberA, "", nil)
		items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
		ids := make([]string, 0, len(items))
		for _, item := range items {
			ids = append(ids, item["id"].(string))
		}
		return ids
	}
	contains := func(ids []string, id string) bool {
		for _, got := range ids {
			if got == id {
				return true
			}
		}
		return false
	}

	// Workspace-scoped list spans both projects before a project deny policy.
	all := listIDs()
	if !contains(all, story1["id"].(string)) || !contains(all, story2["id"].(string)) {
		t.Fatalf("baseline workspace list = %v, want both project stories", all)
	}
	// Denying story read on project 2 filters its story out of the same
	// workspace-scoped list without emitting per-item audits.
	h.policies.Add(Policy{ID: uuid.NewString(), TenantID: h.tenantA, Scope: scope2, Action: PermStoryRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	h.audit.Reset()
	filtered := listIDs()
	if !contains(filtered, story1["id"].(string)) {
		t.Fatalf("filtered workspace list = %v, missing project 1 story", filtered)
	}
	if contains(filtered, story2["id"].(string)) {
		t.Fatalf("filtered workspace list = %v leaked denied project 2 story", filtered)
	}
	records := h.audit.Records()
	if len(records) != 1 {
		t.Fatalf("story list audit records = %+v, want one request-level record", records)
	}
	rec := records[0]
	if rec.Action != string(PermStoryRead) || rec.Result != "success" || rec.Metadata["operation"] != "story.list" || rec.Metadata["count"] != len(filtered) {
		t.Fatalf("story list audit = %+v, want request-level story.list success", rec)
	}
}
