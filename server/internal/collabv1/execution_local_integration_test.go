package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/authz"
)

type execLocalPGHarness struct {
	*testHarness
	pool       *pgxpool.Pool
	ctx        context.Context
	tplStore   *PGTemplateStore
	reqStore   *PGRequirementStore
	baseStore  *PGBaselineStore
	attStore   *PGAttachmentStore
	epicStore  *PGEpicStore
	solStore   *PGSolutionStore
	storyStore *PGStoryStore
	planning   *PGPlanningStore
	syncStore  *PGSyncStore
	upstream   *fakeStoryUpstream
	gates      *fakeReleaseGateReader
	worker     *SyncWorker
	now        time.Time
	keySeq     int
}

func newExecLocalPGHarness(t *testing.T) *execLocalPGHarness {
	t.Helper()
	pool, ctx := newPeoplePGPool(t)
	base := newHarness(t)
	h := &execLocalPGHarness{
		testHarness: base,
		pool:        pool,
		ctx:         ctx,
		tplStore:    NewPGTemplateStore(pool),
		reqStore:    NewPGRequirementStore(pool),
		baseStore:   NewPGBaselineStore(pool),
		attStore:    NewPGAttachmentStore(pool),
		epicStore:   NewPGEpicStore(pool),
		solStore:    NewPGSolutionStoreWithTx(pool, nil),
		storyStore:  NewPGStoryStoreWithTx(pool, nil),
		planning:    NewPGPlanningStore(pool),
		syncStore:   NewPGSyncStore(pool),
		upstream:    newFakeStoryUpstream(),
		gates:       newFakeReleaseGateReader(),
		now:         time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC),
	}
	clock := func() time.Time {
		h.now = h.now.Add(time.Second)
		return h.now
	}
	h.worker = NewSyncWorker(h.syncStore, h.audit, clock)
	base.router = chi.NewRouter()
	base.rt = Mount(base.router, Deps{
		Directory:      base.dir,
		Policies:       base.policies,
		PolicyAdmin:    base.policies,
		Idempotency:    base.idem,
		Audit:          base.audit,
		Requirements:   NewPGRequirementReader(pool),
		ReleaseContent: base.contents,
		Planning:       h.planning,
		Sync:           h.syncStore,
		ReleaseGates:   h.gates,
		Now:            clock,
	})
	epicSvc := RegisterEpicRoutes(base.rt, EpicDeps{
		Epics: h.epicStore, Baselines: h.baseStore, Requirements: h.reqStore,
		Solutions: h.solStore, Stories: h.storyStore,
	})
	solSvc := RegisterSolutionRoutes(base.rt, SolutionDeps{
		Solutions: h.solStore, Epics: h.epicStore, Attachments: h.attStore, Stories: h.storyStore,
	})
	storySvc := RegisterStoryRoutes(base.rt, StoryDeps{
		Stories: h.storyStore, Epics: h.epicStore, Solutions: h.solStore,
		Baselines: h.baseStore, Requirements: h.reqStore, Templates: h.tplStore,
		Planning: h.planning, Upstream: h.upstream,
	})
	epicSvc.Now = clock
	solSvc.Now = clock
	storySvc.Now = clock
	base.rt.RegisterPlanningRoutes()
	base.rt.RegisterSyncRoutes()
	return h
}

func (h *execLocalPGHarness) scope() Scope { return h.projAScope() }

func (h *execLocalPGHarness) nextKey(prefix string) string {
	h.keySeq++
	return prefix + "-" + uuid.NewString()[:8]
}

func (h *execLocalPGHarness) identity(user string) Identity {
	return Identity{TenantID: h.tenantA, UserID: user, EffectiveUserID: user, ActorType: authz.ActorUser, Source: authz.SourceJWT}
}

func (h *execLocalPGHarness) seedRequirementBaseline(t *testing.T, title string) (string, string) {
	t.Helper()
	scope := h.scope()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	tpl, err := h.tplStore.Create(h.ctx, TemplateRecord{
		Scope: scope, Type: "requirement", Name: "Exec local template " + title,
		State: TemplateVersionActive,
		StoryStateLinkage: map[string]string{
			"in_progress": "active",
			"done":        "done",
		},
	}, h.memberA, now)
	if err != nil {
		t.Fatalf("seed PG template: %+v", err)
	}
	reqID := uuid.NewString()
	baselineID := uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.requirement (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev,
			title, state, current_baseline
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2,
			$5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1,
			$8::text, 'baseline_confirmed', $9::uuid)`,
		reqID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, tpl.ID, title, baselineID); err != nil {
		t.Fatalf("seed PG requirement: %v", err)
	}
	snapshot, _ := json.Marshal(map[string]any{
		"title": title, "goal": "Ship execution local fields", "target": "baseline_confirmed",
		"scope_boundary": "Execution local", "acceptance_criteria": []any{"Persisted"},
		"priority": "high", "constraints": []any{"No schema rewrite"}, "roles": []any{"reviewer"},
		"dependency_risks": []any{"Event retention"}, "expected_at": "2027-01-15",
	})
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.baseline (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json,
			confirmed_by, confirmed_at
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2,
			$5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz,
			$7::uuid, 1, 'confirmed', $8::text, $9::jsonb, 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb,
			$5::uuid, $6::timestamptz)`,
		baselineID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now,
		reqID, title+" baseline", snapshot); err != nil {
		t.Fatalf("seed PG baseline: %v", err)
	}
	return reqID, baselineID
}

func (h *execLocalPGHarness) createEpic(t *testing.T, baselineID string) string {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/epics", humanP(h.memberA), jsonBody(map[string]any{
		"scope": h.scope(), "title": "Execution local epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-pg-epic")})
	data := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	return data["id"].(string)
}

func (h *execLocalPGHarness) createStory(t *testing.T, epicID, title string, progress int) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/stories", humanP(h.memberA), jsonBody(map[string]any{
		"scope": h.scope(), "epic": epicID, "title": title, "progress": progress,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-pg-story")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalPGHarness) createIteration(t *testing.T, name string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), jsonBody(map[string]any{
		"scope": h.scope(), "name": name, "start_at": "2027-01-04T00:00:00Z", "end_at": "2027-01-25T00:00:00Z",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-pg-iter")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalPGHarness) createRelease(t *testing.T, payload map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{"scope": h.scope(), "name": "Release", "main": "main", "target": "release/1.0", "content": []any{}}
	for k, v := range payload {
		body[k] = v
	}
	rec := h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), jsonBody(body), map[string]string{HeaderIdempotencyKey: h.nextKey("exec-pg-rel")})
	return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
}

func (h *execLocalPGHarness) syncAll(t *testing.T) {
	t.Helper()
	runSyncIdle(t, h.worker)
}

func (h *execLocalPGHarness) transitionRelease(t *testing.T, relID, to, rev, key string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/releases/"+relID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": to}), writeHeaders(h.nextKey(key), rev))
	data := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	h.syncAll(t)
	return data
}

func (h *execLocalPGHarness) transitionIteration(t *testing.T, iterID, to, rev, key string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": to}), writeHeaders(h.nextKey(key), rev))
	data := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	h.syncAll(t)
	return data
}

func (h *execLocalPGHarness) releaseDetail(t *testing.T, relID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/releases/"+relID, humanP(h.memberA), "", nil)
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func (h *execLocalPGHarness) iterationDetail(t *testing.T, iterID string) map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/iterations/"+iterID, humanP(h.memberA), "", nil)
	return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
}

func (h *execLocalPGHarness) executionReleaseItem(t *testing.T, relID string) map[string]any {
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

func (h *execLocalPGHarness) executionIterationItem(t *testing.T, iterID string) map[string]any {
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

func (h *execLocalPGHarness) mergeBackRow(t *testing.T, releaseID string) (MergeBackRecord, bool) {
	t.Helper()
	rec, found, aerr := h.syncStore.GetReleaseMergeBack(h.ctx, mustUUID(t, h.tenantA), mustUUID(t, releaseID))
	if aerr != nil {
		t.Fatalf("GetReleaseMergeBack: %+v", aerr)
	}
	return rec, found
}

func (h *execLocalPGHarness) countQuery(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := h.pool.QueryRow(h.ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func TestExecutionLocalStoryBindingsPostgresIntegration(t *testing.T) {
	h := newExecLocalPGHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "PG story binding feature")
	epicID := h.createEpic(t, baselineID)
	story1 := h.createStory(t, epicID, "PG first story", 40)
	story1ID := story1["id"].(string)
	story2 := h.createStory(t, epicID, "PG second story", 100)
	story2ID := story2["id"].(string)

	iter := h.createIteration(t, "PG Sprint 7")
	iterID := iter["id"].(string)
	rel := h.createRelease(t, map[string]any{"number": "2.0.0", "kind": "major", "target": "release/2.0.0"})
	relID := rel["id"].(string)
	h.syncAll(t)

	iterBefore := h.iterationDetail(t, iterID)
	relBefore := h.releaseDetail(t, relID)
	iterDBBefore := pgTimestamp(t, h.pool, `SELECT updated_at::text || '|' || rev::text || '|' || name FROM collab.iteration WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID)
	relDBBefore := pgTimestamp(t, h.pool, `SELECT updated_at::text || '|' || rev::text || '|' || name FROM collab.release WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, relID)

	// Both projections start with empty local story bindings.
	if ids := localStringList(t, h.executionIterationItem(t, iterID)["local"].(map[string]any), "story_ids"); len(ids) != 0 {
		t.Fatalf("iteration story_ids before links = %v", ids)
	}
	if ids := localStringList(t, h.executionReleaseItem(t, relID)["local"].(map[string]any), "story_ids"); len(ids) != 0 {
		t.Fatalf("release story_ids before links = %v", ids)
	}

	// story1 binds to iteration and release in the same transaction as work_link.
	rec := h.do(http.MethodPost, APIPrefix+"/stories/"+story1ID+"/links", humanP(h.memberA),
		peopleJSON(t, map[string]any{"iteration": iterID, "release": relID}), writeHeaders(h.nextKey("pg-link-1"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal := h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("iteration story_ids after link = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 1 || done != 0 {
		t.Fatalf("iteration progress after first link = %d/%d", done, total)
	}
	relLocal := h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if ids := localStringList(t, relLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("release story_ids after link = %v", ids)
	}
	if total, done := localProgress(t, relLocal); total != 1 || done != 0 {
		t.Fatalf("release progress after first link = %d/%d", done, total)
	}
	if n := h.countQuery(t, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND (iteration_id = $3::uuid OR release_id = $4::uuid)`,
		h.tenantA, story1ID, iterID, relID); n != 2 {
		t.Fatalf("work_link binding rows = %d, want 2", n)
	}

	// story2 is linked to the iteration only; progress >= 100 counts as done.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+story2ID+"/links", humanP(h.memberA),
		peopleJSON(t, map[string]any{"iteration": iterID}), writeHeaders(h.nextKey("pg-link-2"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 2 {
		t.Fatalf("iteration story_ids with two stories = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 2 || done != 1 {
		t.Fatalf("iteration progress with two stories = %d/%d, want 2/1", done, total)
	}
	if relLocal = h.executionReleaseItem(t, relID)["local"].(map[string]any); len(localStringList(t, relLocal, "story_ids")) != 1 {
		t.Fatalf("release story_ids after iteration-only link = %v", localStringList(t, relLocal, "story_ids"))
	}

	// Progress updates in the story transaction refresh both local projections.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA),
		peopleJSON(t, map[string]any{"progress": 100}), writeHeaders(h.nextKey("pg-progress-1"), "2"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if total, done := localProgress(t, iterLocal); total != 2 || done != 2 {
		t.Fatalf("iteration progress after story1 done = %d/%d, want 2/2", done, total)
	}
	relLocal = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if total, done := localProgress(t, relLocal); total != 1 || done != 1 {
		t.Fatalf("release progress after story1 done = %d/%d, want 1/1", done, total)
	}

	// Lowering progress recalculates done counts.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA),
		peopleJSON(t, map[string]any{"progress": 50}), writeHeaders(h.nextKey("pg-progress-2"), "3"))
	decodeSuccess(t, rec, http.StatusOK)
	if total, done := localProgress(t, h.executionIterationItem(t, iterID)["local"].(map[string]any)); total != 2 || done != 1 {
		t.Fatalf("iteration progress after lowering story1 = %d/%d, want 2/1", done, total)
	}

	// Archiving a story removes it from local binding and progress in the same tx.
	rec = h.do(http.MethodDelete, APIPrefix+"/stories/"+story2ID, humanP(h.adminA), "", writeHeaders(h.nextKey("pg-archive-2"), "2"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("iteration story_ids after archive = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 1 || done != 0 {
		t.Fatalf("iteration progress after archive = %d/%d, want 1/0", done, total)
	}

	// Unlinking the iteration clears only the iteration binding.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+story1ID+"/links", humanP(h.memberA),
		peopleJSON(t, map[string]any{"iteration": nil}), writeHeaders(h.nextKey("pg-unlink-iter"), "4"))
	decodeSuccess(t, rec, http.StatusOK)
	iterLocal = h.executionIterationItem(t, iterID)["local"].(map[string]any)
	if ids := localStringList(t, iterLocal, "story_ids"); len(ids) != 0 {
		t.Fatalf("iteration story_ids after unlink = %v", ids)
	}
	if total, done := localProgress(t, iterLocal); total != 0 || done != 0 {
		t.Fatalf("iteration progress after unlink = %d/%d", done, total)
	}
	relLocal = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	if ids := localStringList(t, relLocal, "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("release story_ids after iteration unlink = %v", ids)
	}

	// A later planning sync preserves execution-owned local fields; story links,
	// progress updates, archive and unlink never altered the iteration master row.
	if string(mustJSON(t, iterBefore)) != string(mustJSON(t, h.iterationDetail(t, iterID))) {
		t.Fatalf("story local updates changed iteration master")
	}
	if iterDBAfter := pgTimestamp(t, h.pool, `SELECT updated_at::text || '|' || rev::text || '|' || name FROM collab.iteration WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); iterDBBefore != iterDBAfter {
		t.Fatalf("story local updates changed iteration master row: before=%q after=%q", iterDBBefore, iterDBAfter)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA),
		peopleJSON(t, map[string]any{"name": "PG Sprint 7 v2"}), writeHeaders(h.nextKey("pg-iter-rename"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	h.syncAll(t)
	iterItem := h.executionIterationItem(t, iterID)
	if iterItem["master"].(map[string]any)["name"] != "PG Sprint 7 v2" {
		t.Fatalf("iteration master after sync = %#v", iterItem["master"])
	}
	if ids := localStringList(t, iterItem["local"].(map[string]any), "story_ids"); len(ids) != 0 {
		t.Fatalf("iteration story_ids after resync = %v", ids)
	}
	relItem := h.executionReleaseItem(t, relID)
	if ids := localStringList(t, relItem["local"].(map[string]any), "story_ids"); len(ids) != 1 || ids[0] != story1ID {
		t.Fatalf("release story_ids after resync = %v", ids)
	}
	// Reverse story association queries keep resolving from work_link.
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(h.scope())+"&release_id="+relID, humanP(h.memberA), "", nil)
	releaseStories := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	if len(releaseStories) != 1 || releaseStories[0]["id"] != story1ID {
		t.Fatalf("stories by release = %#v", releaseStories)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(h.scope())+"&iteration_id="+iterID, humanP(h.memberA), "", nil)
	if iterationStories := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(iterationStories) != 0 {
		t.Fatalf("stories by unlinked iteration = %#v", iterationStories)
	}

	// Execution local updates never alter demand master rows.
	if string(mustJSON(t, relBefore)) != string(mustJSON(t, h.releaseDetail(t, relID))) {
		t.Fatalf("story local updates changed release master")
	}
	if iterDBAfter := pgTimestamp(t, h.pool, `SELECT rev::text || '|' || name FROM collab.iteration WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); iterDBAfter != "2|PG Sprint 7 v2" {
		t.Fatalf("iteration master after rename = %q, want rev 2 and new name", iterDBAfter)
	}
	if relDBBefore != pgTimestamp(t, h.pool, `SELECT updated_at::text || '|' || rev::text || '|' || name FROM collab.release WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, relID) {
		t.Fatalf("story local updates changed release master row")
	}

	// Master planning fields remain read-only through story endpoints.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA),
		peopleJSON(t, map[string]any{"iteration": iterID}), writeHeaders(h.nextKey("pg-master-iter"), "5"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+story1ID, humanP(h.memberA),
		peopleJSON(t, map[string]any{"release": relID}), writeHeaders(h.nextKey("pg-master-rel"), "5"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
}

func TestExecutionLocalMergePostgresIntegration(t *testing.T) {
	h := newExecLocalPGHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "PG merge-back feature")
	_ = h.createEpic(t, baselineID)

	major := h.createRelease(t, map[string]any{"number": "1.0.0", "kind": "major", "target": "release/1.0.0"})
	majorID := major["id"].(string)
	patch := h.createRelease(t, map[string]any{"number": "1.0.1", "kind": "patch", "parent": majorID, "target": "release/1.0.1"})
	patchID := patch["id"].(string)
	if patch["must_merge"] != true {
		t.Fatalf("patch must_merge = %v, want true", patch["must_merge"])
	}
	h.syncAll(t)

	// Execution projections are read-only: no write route for the collection.
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		rec := h.do(method, APIPrefix+"/execution/releases", humanP(h.adminA), "{}", writeHeaders(h.nextKey("pg-ro"), "1"))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /execution/releases status=%d body=%s", method, rec.Code, rec.Body.String())
		}
	}

	masterBefore := h.releaseDetail(t, patchID)
	demandEventsBefore := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'demand' AND stream = $2`, h.tenantA, "release:"+patchID)

	// Authorization and request preconditions.
	rec := h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.guestA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders(h.nextKey("pg-merge-guest"), "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.outsiderB),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders(h.nextKey("pg-merge-outsider"), "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), map[string]string{HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders("", ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders(h.nextKey("pg-merge-stale-rev"), "99"))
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
	for _, tc := range validationCases {
		rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
			jsonBody(tc.body), writeHeaders(h.nextKey("pg-merge-invalid"), "1"))
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if tc.field != "" && e.Field != tc.field {
			t.Errorf("%s field = %q, want %q", tc.name, e.Field, tc.field)
		}
	}
	if string(mustJSON(t, masterBefore)) != string(mustJSON(t, h.releaseDetail(t, patchID))) {
		t.Fatalf("failed merge attempts changed release master")
	}
	if got := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'demand' AND stream = $2`, h.tenantA, "release:"+patchID); got != demandEventsBefore {
		t.Fatalf("failed merge attempts appended demand events: %d -> %d", demandEventsBefore, got)
	}
	if _, found := h.mergeBackRow(t, patchID); found {
		t.Fatalf("failed merge attempts wrote merge_back evidence")
	}
	if got := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`, h.tenantA, "release:"+patchID); got != 0 {
		t.Fatalf("failed merge attempts emitted execution events: %d", got)
	}

	// Publish the patch release, syncing the projection after each transition.
	h.transitionRelease(t, patchID, ReleaseStatusInDevelopment, "1", "pg-patch-dev")
	h.transitionRelease(t, patchID, ReleaseStatusPendingPublish, "2", "pg-patch-pending")
	h.transitionRelease(t, patchID, ReleaseStatusPublished, "3", "pg-patch-publish")
	masterPublished := h.releaseDetail(t, patchID)
	demandEventsBeforeMerge := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'demand' AND stream = $2`, h.tenantA, "release:"+patchID)

	// Pending merge records info/evidence and updates only the local projection.
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders(h.nextKey("pg-merge-pending"), "4"))
	pendingView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if pendingView["release_id"] != patchID || pendingView["required_merge_satisfied"] != false {
		t.Fatalf("pending merge view = %#v", pendingView)
	}
	if items, ok := pendingView["missing_gate_items"].([]any); !ok || len(items) != 0 {
		t.Fatalf("missing_gate_items = %#v, want []", pendingView["missing_gate_items"])
	}
	if mb := pendingView["merge_back"].(map[string]any); mb["status"] != MergeBackStatusPending || mb["source"] != "feature/1.0.1" || mb["target"] != "main" {
		t.Fatalf("pending merge_back = %#v", mb)
	}
	if string(mustJSON(t, masterPublished)) != string(mustJSON(t, h.releaseDetail(t, patchID))) {
		t.Fatalf("merge-back write changed release master")
	}
	if got := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'demand' AND stream = $2`, h.tenantA, "release:"+patchID); got != demandEventsBeforeMerge {
		t.Fatalf("merge-back write appended demand events: %d -> %d", demandEventsBeforeMerge, got)
	}
	localMB := h.executionReleaseItem(t, patchID)["local"].(map[string]any)["merge_back"].(map[string]any)
	if localMB["status"] != MergeBackStatusPending || localMB["source"] != "feature/1.0.1" || localMB["target"] != "main" {
		t.Fatalf("execution local merge_back = %#v", localMB)
	}
	if row, found := h.mergeBackRow(t, patchID); !found || row.Status != MergeBackStatusPending || row.Source != "feature/1.0.1" || row.Target != "main" || row.Commit != nil || row.PR != nil || row.Proof != nil {
		t.Fatalf("stored pending merge_back = %+v found=%v", row, found)
	}
	// The merge change event is recorded on the execution source stream with its own sequence.
	var evType, evSource, evStream, evPayload string
	var evSeq int64
	if err := h.pool.QueryRow(h.ctx, `
		SELECT type, source, stream, seq, payload::text FROM collab.event
		WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2 ORDER BY seq DESC LIMIT 1`,
		h.tenantA, "release:"+patchID).Scan(&evType, &evSource, &evStream, &evSeq, &evPayload); err != nil {
		t.Fatalf("load execution merge event: %v", err)
	}
	var evPayloadMap map[string]any
	if err := json.Unmarshal([]byte(evPayload), &evPayloadMap); err != nil {
		t.Fatalf("decode merge event payload: %v", err)
	}
	if evType != "delivery.merge.changed" || evSource != "execution" || evStream != "release:"+patchID || evSeq != 1 ||
		evPayloadMap["release_id"] != patchID || evPayloadMap["status"] != MergeBackStatusPending {
		t.Fatalf("merge event = type=%s source=%s stream=%s seq=%d payload=%s", evType, evSource, evStream, evSeq, evPayload)
	}

	// Gate reader items surface on acceptance pre-check and block because merge is pending.
	gateID := uuid.NewString()
	h.gates.set(patchID, MissingGateItem{GateID: gateID, Stage: "S4", Status: "pending", Reason: "QA pending"})
	gateCheck, aerr := h.rt.CheckReleaseAcceptanceGate(h.ctx, h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil {
		t.Fatalf("CheckReleaseAcceptanceGate: %+v", aerr)
	}
	if gateCheck.Allowed || gateCheck.BlockedReason != "merge_required" || gateCheck.RequiredMergeSatisfied || len(gateCheck.MissingGateItems) != 1 {
		t.Fatalf("gate pre-check before merge = %+v", gateCheck)
	}
	h.gates.set(patchID)

	// Merged with the wrong trunk does not satisfy the close or acceptance gates.
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "develop", MergeBackStatusMerged)), writeHeaders(h.nextKey("pg-merge-wrong-trunk"), "4"))
	wrongView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if wrongView["required_merge_satisfied"] != true {
		t.Fatalf("wrong-trunk merge required_merge_satisfied = %#v", wrongView)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders(h.nextKey("pg-close-wrong"), "4"))
	assertError(t, rec, http.StatusConflict, CodeMergeRequired)
	gateCheck, aerr = h.rt.CheckReleaseAcceptanceGate(h.ctx, h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil || gateCheck.Allowed || gateCheck.BlockedReason != "merge_back_mismatch" {
		t.Fatalf("gate pre-check wrong trunk = %+v err=%+v", gateCheck, aerr)
	}

	// Correct trunk merge and verified progression; downgrade is rejected.
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusMerged)), writeHeaders(h.nextKey("pg-merge-trunk"), "4"))
	mergedView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	mergedMB := mergedView["merge_back"].(map[string]any)
	if mergedMB["status"] != MergeBackStatusMerged || mergedMB["target"] != "main" ||
		mergedMB["commit"] != "4b825dc642cb6eb9a060e54bf8d69288fbee4904" ||
		mergedMB["pr"] != "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1" {
		t.Fatalf("merged merge_back = %#v", mergedMB)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusPending)), writeHeaders(h.nextKey("pg-merge-downgrade"), "4"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	verifyKey := h.nextKey("pg-merge-verify")
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusVerified)), writeHeaders(verifyKey, "4"))
	verifyView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if verifyView["merge_back"].(map[string]any)["status"] != MergeBackStatusVerified || verifyView["required_merge_satisfied"] != true {
		t.Fatalf("verified merge view = %#v", verifyView)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusMerged)), writeHeaders(h.nextKey("pg-merge-downgrade2"), "4"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Idempotent replay returns the original response and emits no new event.
	eventsBeforeReplay := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`, h.tenantA, "release:"+patchID)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+patchID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.1", "main", MergeBackStatusVerified)), writeHeaders(verifyKey, "4"))
	replayView := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if rec.Header().Get(HeaderReplayed) != "true" || replayView["merge_back"].(map[string]any)["status"] != MergeBackStatusVerified {
		t.Fatalf("merge replay replayed=%q view=%#v", rec.Header().Get(HeaderReplayed), replayView)
	}
	if got := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`, h.tenantA, "release:"+patchID); got != eventsBeforeReplay {
		t.Fatalf("merge replay emitted extra event: %d -> %d", eventsBeforeReplay, got)
	}

	// Acceptance pre-check allows the release once merge and gates are complete.
	gateCheck, aerr = h.rt.CheckReleaseAcceptanceGate(h.ctx, h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil || !gateCheck.Allowed || gateCheck.BlockedReason != "" || !gateCheck.RequiredMergeSatisfied {
		t.Fatalf("gate pre-check after verified merge = %+v err=%+v", gateCheck, aerr)
	}
	h.gates.set(patchID, MissingGateItem{GateID: gateID, Stage: "S4", Status: "pending", Reason: "QA pending"})
	gateCheck, aerr = h.rt.CheckReleaseAcceptanceGate(h.ctx, h.identity(h.memberA), h.scope(), mustUUID(t, patchID))
	if aerr != nil || gateCheck.Allowed || gateCheck.BlockedReason != "gates_pending" {
		t.Fatalf("gate pre-check with pending gate = %+v err=%+v", gateCheck, aerr)
	}
	h.gates.set(patchID)

	// Closing the must_merge release succeeds only after merge evidence is complete.
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA),
		peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders(h.nextKey("pg-close-merged"), "4"))
	closed := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if closed["state"] != ReleaseStatusClosed || closed["closed_at"] == nil {
		t.Fatalf("closed patch release = %#v", closed)
	}
	h.syncAll(t)
	row, found := h.mergeBackRow(t, patchID)
	if !found || row.Status != MergeBackStatusVerified || row.Target != "main" || row.Commit == nil || row.PR == nil || row.Proof == nil {
		t.Fatalf("stored verified merge_back = %+v found=%v", row, found)
	}
	// Events on this stream stay monotonically sequenced: pending, wrong trunk, merged, verified.
	var minSeq, maxSeq, execCount int64
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*), min(seq), max(seq) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`,
		h.tenantA, "release:"+patchID).Scan(&execCount, &minSeq, &maxSeq); err != nil {
		t.Fatalf("load merge event sequence: %v", err)
	}
	if execCount != 4 || minSeq != 1 || maxSeq != 4 {
		t.Fatalf("merge event sequence count=%d min=%d max=%d", execCount, minSeq, maxSeq)
	}
	// Master fields were untouched by merge-back writes across the whole flow.
	if closed["name"] != masterPublished["name"] || closed["target"] != masterPublished["target"] || closed["main"] != masterPublished["main"] {
		t.Fatalf("merge-back flow altered release master fields: %#v", closed)
	}

	// A major release (must_merge=false) closes without merge evidence.
	majorAfter := h.releaseDetail(t, majorID)
	if majorAfter["state"] != ReleaseStatusPlan {
		t.Fatalf("major release state = %#v", majorAfter["state"])
	}
	h.transitionRelease(t, majorID, ReleaseStatusInDevelopment, "1", "pg-major-dev")
	h.transitionRelease(t, majorID, ReleaseStatusPendingPublish, "2", "pg-major-pending")
	h.transitionRelease(t, majorID, ReleaseStatusPublished, "3", "pg-major-publish")
	majorClosed := h.transitionRelease(t, majorID, ReleaseStatusClosed, "4", "pg-major-close")
	if majorClosed["state"] != ReleaseStatusClosed {
		t.Fatalf("major release close = %#v", majorClosed)
	}
	if _, found := h.mergeBackRow(t, majorID); found {
		t.Fatalf("major release unexpectedly requires merge_back")
	}

	// A stale projection blocks merge writes until the worker catches up.
	stalePatch := h.createRelease(t, map[string]any{"number": "1.0.2", "kind": "patch", "parent": majorID, "target": "release/1.0.2"})
	staleID := stalePatch["id"].(string)
	h.syncAll(t)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+staleID, humanP(h.adminA),
		peopleJSON(t, map[string]any{"name": "Renamed before merge"}), writeHeaders(h.nextKey("pg-stale-rename"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	eventsBeforeStale := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`, h.tenantA, "release:"+staleID)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+staleID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.2", "main", MergeBackStatusMerged)), writeHeaders(h.nextKey("pg-merge-stale-proj"), "2"))
	assertError(t, rec, http.StatusServiceUnavailable, CodeSyncUnavailable)
	if _, found := h.mergeBackRow(t, staleID); found {
		t.Fatalf("stale merge wrote merge_back row")
	}
	if got := h.countQuery(t, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND source = 'execution' AND stream = $2`, h.tenantA, "release:"+staleID); got != eventsBeforeStale {
		t.Fatalf("stale merge emitted execution events: %d -> %d", eventsBeforeStale, got)
	}
	h.syncAll(t)
	rec = h.do(http.MethodPost, APIPrefix+"/execution/releases/"+staleID+"/merge", humanP(h.memberA),
		jsonBody(mergeBody("feature/1.0.2", "main", MergeBackStatusMerged)), writeHeaders(h.nextKey("pg-merge-after-sync"), "2"))
	decodeSuccess(t, rec, http.StatusOK)
}

func TestExecutionLocalAcceptanceAndStatesPostgresIntegration(t *testing.T) {
	h := newExecLocalPGHarness(t)
	_, baselineID := h.seedRequirementBaseline(t, "PG independent states feature")
	_ = h.createEpic(t, baselineID)
	iter := h.createIteration(t, "PG Sprint 8")
	iterID := iter["id"].(string)
	rel := h.createRelease(t, map[string]any{"number": "3.0.0", "kind": "major", "target": "release/3.0.0"})
	relID := rel["id"].(string)
	h.syncAll(t)
	relBefore := h.releaseDetail(t, relID)

	// Iteration completion does not publish or close any release.
	h.transitionIteration(t, iterID, IterationStatusInProgress, "1", "pg-iter-start")
	h.transitionIteration(t, iterID, IterationStatusCompleted, "2", "pg-iter-done")
	if got := h.releaseDetail(t, relID); got["state"] != ReleaseStatusPlan {
		t.Fatalf("iteration completion changed release state: %#v", got["state"])
	}
	if got := h.iterationDetail(t, iterID)["state"]; got != IterationStatusCompleted {
		t.Fatalf("iteration state = %#v", got)
	}

	// Acceptance summary update changes only execution local fields.
	summaryAt := time.Date(2027, 1, 20, 9, 0, 0, 0, time.UTC)
	summary, aerr := h.rt.RecordReleaseAcceptanceSummary(h.ctx, h.tenantA, relID, AcceptanceResultPassed, 2, summaryAt)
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
	var dbResult string
	var dbRound int
	if err := h.pool.QueryRow(h.ctx, `
		SELECT local->'acceptance_summary'->>'result', (local->'acceptance_summary'->>'round')::int
		FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`,
		h.tenantA, relID).Scan(&dbResult, &dbRound); err != nil {
		t.Fatalf("read stored acceptance summary: %v", err)
	}
	if dbResult != AcceptanceResultPassed || dbRound != 2 {
		t.Fatalf("stored local acceptance_summary = %s/%d", dbResult, dbRound)
	}
	if string(mustJSON(t, relBefore)) != string(mustJSON(t, h.releaseDetail(t, relID))) {
		t.Fatalf("acceptance summary update changed release master")
	}
	if _, aerr := h.rt.RecordReleaseAcceptanceSummary(h.ctx, h.tenantA, relID, "unknown", 0, summaryAt); aerr == nil || aerr.Code != CodeInvalidField {
		t.Fatalf("invalid summary error = %+v, want INVALID_FIELD", aerr)
	}

	// Release publish/close does not complete the iteration or alter the local summary.
	h.transitionRelease(t, relID, ReleaseStatusInDevelopment, "1", "pg-rel-dev")
	h.transitionRelease(t, relID, ReleaseStatusPendingPublish, "2", "pg-rel-pending")
	h.transitionRelease(t, relID, ReleaseStatusPublished, "3", "pg-rel-publish")
	h.transitionRelease(t, relID, ReleaseStatusClosed, "4", "pg-rel-close")
	if got := h.iterationDetail(t, iterID)["state"]; got != IterationStatusCompleted {
		t.Fatalf("release publish/close changed iteration state to %#v", got)
	}
	local = h.executionReleaseItem(t, relID)["local"].(map[string]any)
	stored = local["acceptance_summary"].(map[string]any)
	if stored["result"] != AcceptanceResultPassed || stored["round"] != float64(2) {
		t.Fatalf("release close changed acceptance_summary: %#v", stored)
	}
}
