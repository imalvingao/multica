package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type pgStoryHarness struct {
	*reqHarness
	pool       *pgxpool.Pool
	ctx        context.Context
	epicStore  *PGEpicStore
	storyStore *PGStoryStore
	planning   *MemoryPlanningStore
	upstream   *fakeStoryUpstream
	storySvc   *StoryService
}

func newPGStoryHarness(t *testing.T) *pgStoryHarness {
	t.Helper()
	pool, ctx := newTemplateIntegrationPool(t)
	base := newTemplateHarness(t)
	var tick atomic.Int64
	now := func() time.Time {
		return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC).Add(time.Duration(tick.Add(1)) * time.Second)
	}
	tplStore := NewPGTemplateStore(pool)
	tplSvc := RegisterTemplateRoutes(base.rt, tplStore)
	tplSvc.Now = now
	base.svc = tplSvc

	reqStore := NewPGRequirementStore(pool)
	baseStore := NewPGBaselineStore(pool)
	epicStore := NewPGEpicStore(pool)
	solStore := NewPGSolutionStoreWithTx(pool, nil)
	storyStore := NewPGStoryStoreWithTx(pool, nil)
	planning := NewMemoryPlanningStore()
	upstream := newFakeStoryUpstream()
	_ = RegisterRequirementRoutes(base.rt, RequirementDeps{Requirements: reqStore, Templates: tplStore, Notes: NewPGNoteStore(pool), Attachments: NewPGAttachmentStore(pool), Reviews: NewPGReviewStore(pool), Baselines: baseStore})
	_ = RegisterBaselineRoutes(base.rt, BaselineDeps{Requirements: reqStore, Baselines: baseStore, Reviews: NewPGReviewStore(pool), Templates: tplStore})
	epicSvc := RegisterEpicRoutes(base.rt, EpicDeps{Epics: epicStore, Baselines: baseStore, Requirements: reqStore, Solutions: solStore, Stories: storyStore})
	solSvc := RegisterSolutionRoutes(base.rt, SolutionDeps{Solutions: solStore, Epics: epicStore, Attachments: NewPGAttachmentStore(pool), Stories: storyStore})
	storySvc := RegisterStoryRoutes(base.rt, StoryDeps{
		Stories: storyStore, Epics: epicStore, Solutions: solStore, Baselines: baseStore,
		Requirements: reqStore, Templates: tplStore, Planning: planning, Upstream: upstream,
	})
	epicSvc.Now = now
	solSvc.Now = now
	storySvc.Now = now
	return &pgStoryHarness{
		reqHarness: &reqHarness{templateHarness: base},
		pool:       pool,
		ctx:        ctx,
		epicStore:  epicStore,
		storyStore: storyStore,
		planning:   planning,
		upstream:   upstream,
		storySvc:   storySvc,
	}
}

func (h *pgStoryHarness) seedPGRequirementBaseline(t *testing.T, scope Scope, title, templateID, baselineState string) (string, string) {
	t.Helper()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	reqID := uuid.NewString()
	baselineID := uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'baseline_confirmed')`,
		reqID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, templateID, title); err != nil {
		t.Fatalf("seed PG requirement: %v", err)
	}
	var no any = 1
	var confirmedBy any = h.memberA
	var confirmedAt any = now
	if baselineState == "draft" {
		no, confirmedBy, confirmedAt = nil, nil, nil
	}
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, $10, $8::text, $9::text, jsonb_build_object('title', $9::text), 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $11::uuid, $12::timestamptz)`,
		baselineID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, reqID, baselineState, title, no, confirmedBy, confirmedAt); err != nil {
		t.Fatalf("seed PG baseline: %v", err)
	}
	return reqID, baselineID
}

func (h *pgStoryHarness) seedPGTemplateLinkage(t *testing.T, scope Scope, linkage map[string]string) string {
	t.Helper()
	rec, err := NewPGTemplateStore(h.pool).Create(h.ctx, TemplateRecord{
		Scope: scope, Type: "requirement", Name: "PG story linkage template",
		State: TemplateVersionActive, StoryStateLinkage: linkage,
	}, h.memberA, time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed PG template: %+v", err)
	}
	return rec.ID
}

func (h *pgStoryHarness) seedPlanningIteration(scope Scope, name string, archived bool) string {
	id := uuid.NewString()
	parsed := uuid.MustParse(id)
	ws := uuid.MustParse(scope.WorkspaceID)
	pr := uuid.MustParse(scope.ProjectID)
	iter := Iteration{
		RecordMeta: shared.RecordMeta{ID: parsed, TenantID: uuid.MustParse(scope.TenantID), ScopeKind: shared.ScopeKind(scope.Kind), WorkspaceID: &ws, ProjectID: &pr, ScopeKey: pr, Rev: 1},
		Name:       name, Goal: "goal", StartAt: time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC),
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

func (h *pgStoryHarness) seedPlanningRelease(scope Scope, number, name string, archived bool) string {
	id := uuid.NewString()
	parsed := uuid.MustParse(id)
	ws := uuid.MustParse(scope.WorkspaceID)
	pr := uuid.MustParse(scope.ProjectID)
	rel := Release{
		RecordMeta: shared.RecordMeta{ID: parsed, TenantID: uuid.MustParse(scope.TenantID), ScopeKind: shared.ScopeKind(scope.Kind), WorkspaceID: &ws, ProjectID: &pr, ScopeKey: pr, Rev: 1},
		Number:     number, Name: name, Kind: "major", Main: "main", Target: "main", State: ReleaseStatusPlan, SourceVersion: 1,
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

func (h *pgStoryHarness) storyRowCount(t *testing.T, tenantID string) int {
	t.Helper()
	var count int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.story WHERE tenant_id = $1::uuid`, tenantID).Scan(&count); err != nil {
		t.Fatalf("count PG stories: %v", err)
	}
	return count
}

func TestStoryDeliveryPostgresHTTPIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	tplID := h.seedPGTemplateLinkage(t, scope, map[string]string{"in_progress": "active", "done": "done"})
	reqID, baselineID := h.seedPGRequirementBaseline(t, scope, "PG traceable story requirement", tplID, "confirmed")

	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG story epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-epic")})
	epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	epicID := epic["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "v1", "tag": "Tag v1", "reason": "Reason v1",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-sol")})
	sol := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	solID := sol["id"].(string)

	// Create persists every story delivery field and inherits the template state linkage.
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "type": "enabler_story", "title": "PG story delivery",
		"description": "Persist story delivery data", "owner": map[string]any{"type": "user", "id": h.leadA},
		"followers": []string{h.memberA}, "solution_refs": []string{solID},
		"criteria": []string{"Criterion one", "Criterion two"}, "custom": map[string]any{"source": "pg"},
		"progress": 15,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-create")})
	created := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := created["id"].(string)
	if created["description"] != "Persist story delivery data" || created["type"] != "enabler_story" {
		t.Errorf("created PG story = %#v", created)
	}
	linkage, _ := created["state_linkage"].(map[string]any)
	if linkage["in_progress"] != "active" || linkage["done"] != "done" {
		t.Errorf("inherited PG state linkage = %#v", created["state_linkage"])
	}
	trace, _ := created["trace"].(map[string]any)
	if trace["requirement_id"] != reqID || trace["baseline_id"] != baselineID || trace["epic_id"] != epicID {
		t.Errorf("PG trace = %#v", trace)
	}
	var dbType, dbDescription, dbCustomState, dbLinkageState string
	var dbCriteria, dbCustom, dbLinkage, dbRefs []byte
	if err := h.pool.QueryRow(h.ctx, `SELECT type, description, criteria_json::text, custom_json::text, state_linkage_json::text, solution_refs_json::text FROM collab.story WHERE id = $1::uuid`, storyID).Scan(
		&dbType, &dbDescription, &dbCriteria, &dbCustom, &dbLinkage, &dbRefs,
	); err != nil {
		t.Fatalf("read PG story row: %v", err)
	}
	dbCustomState, dbLinkageState = string(dbCriteria), string(dbCustom)
	if dbType != "enabler_story" || dbDescription != "Persist story delivery data" || !strings.Contains(dbCustomState, "Criterion one") || !strings.Contains(dbLinkageState, `"source": "pg"`) || !strings.Contains(string(dbLinkage), `"in_progress": "active"`) || !strings.Contains(string(dbRefs), solID) {
		t.Errorf("PG story columns = %q %q %s %s %s %s", dbType, dbDescription, dbCriteria, dbCustom, dbLinkage, dbRefs)
	}

	// State transition projects the linked epic state in the same transaction.
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
		"state": "in_progress", "description": "Updated PG description", "progress": 45,
	}), writeHeaders(h.nextKey("pg-story-patch"), "1"))
	patched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["state"] != "in_progress" || patched["rev"] != float64(2) {
		t.Errorf("patched PG story = %#v", patched)
	}
	epicAfter, epicErr := h.epicStore.GetByID(h.ctx, epicID)
	if epicErr != nil || epicAfter.State != "active" || epicAfter.Rev != 2 {
		t.Errorf("PG epic after story state change = %#v err=%+v", epicAfter, epicErr)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"title": "Stale PG"}), writeHeaders(h.nextKey("pg-story-stale"), "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Explicit per-story linkage overrides the inherited template mapping.
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "title": "PG override linkage", "state": "ready",
		"state_linkage": map[string]string{"ready": "planned"},
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-override")})
	override := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if override["state"] != "ready" {
		t.Errorf("override PG story = %#v", override)
	}
	epicAfter, epicErr = h.epicStore.GetByID(h.ctx, epicID)
	if epicErr != nil || epicAfter.State != "planned" || epicAfter.Rev != 3 {
		t.Errorf("PG epic after override story = %#v err=%+v", epicAfter, epicErr)
	}

	// Links, upstream evidence back-links, deduplicated evidence, reverse filters, and dispatch persist.
	mainIssue := h.upstream.addIssue(scope, "PG main issue", "in_progress")
	subIssue := h.upstream.addIssue(scope, "PG sub issue", "todo")
	run := h.upstream.addRun(scope.TenantID, mainIssue.ID, "completed")
	pr := h.upstream.addPR(scope.TenantID, mainIssue.ID, "PG delivery PR", "open")
	iterID := h.seedPlanningIteration(scope, "PG Sprint 1", false)
	releaseID := h.seedPlanningRelease(scope, "R1", "PG Release", false)
	link := func(payload map[string]any, rev string) map[string]any {
		rec := h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/links", h.memberA, jsonBody(payload), writeHeaders(h.nextKey("pg-story-link"), rev))
		return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	}
	linked := link(map[string]any{
		"issue": mainIssue.ID, "primary": true, "iteration": iterID, "release": releaseID,
		"evidence": map[string]any{"test": "go test ./internal/collabv1", "delivery": "PG delivery note"},
	}, "2")
	if linked["rev"] != float64(3) {
		t.Errorf("linked PG story rev = %v", linked["rev"])
	}
	evs := storyEvidenceList(t, linked)
	sources := map[string]int{}
	for _, ev := range evs {
		sources[ev["source"].(string)+":"+ev["kind"].(string)]++
	}
	if sources["upstream:run"] != 1 || sources["upstream:pr"] != 1 || sources["explicit:test"] != 1 {
		t.Errorf("PG evidence = %#v", evs)
	}
	if missing := storyMissingEvidence(t, linked); len(missing) != 0 {
		t.Errorf("PG missing evidence = %v", missing)
	}
	trace, _ = linked["trace"].(map[string]any)
	if trace["iteration"] != iterID || trace["release"] != releaseID {
		t.Errorf("PG linked trace planning = %#v", trace)
	}
	var workLinkCount, evidenceCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.work_link WHERE story_id = $1::uuid AND tenant_id = $2::uuid`, storyID, scope.TenantID).Scan(&workLinkCount); err != nil {
		t.Errorf("count PG work_link: %v", err)
	}
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.evidence WHERE story_id = $1::uuid AND tenant_id = $2::uuid`, storyID, scope.TenantID).Scan(&evidenceCount); err != nil {
		t.Errorf("count PG evidence: %v", err)
	}
	if workLinkCount != 3 || evidenceCount != 1 {
		t.Errorf("PG persisted links/evidence = %d / %d", workLinkCount, evidenceCount)
	}
	// Duplicate evidence upserts in place.
	dup := link(map[string]any{"evidence": map[string]any{"test": "go test ./internal/collabv1", "delivery": "PG delivery note"}}, "3")
	if dup["rev"] != float64(4) {
		t.Errorf("PG duplicate evidence rev = %v", dup["rev"])
	}
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.evidence WHERE story_id = $1::uuid AND tenant_id = $2::uuid`, storyID, scope.TenantID).Scan(&evidenceCount); err != nil || evidenceCount != 1 {
		t.Errorf("PG deduplicated evidence count = %d err=%v", evidenceCount, err)
	}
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
		{"requirement", "/stories?" + h.scopeQuery(scope) + "&requirement_id=" + reqID},
	} {
		rec = h.do(http.MethodGet, APIPrefix+query.url, h.memberA, "", nil)
		items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
		found := false
		for _, item := range items {
			if item["id"] == storyID {
				found = true
			}
		}
		if !found {
			t.Errorf("PG reverse query %s = %#v", query.label, items)
		}
	}

	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"issue": mainIssue.ID, "sub_issues": []string{subIssue.ID},
		"assignee": map[string]any{"type": "agent", "id": uuid.NewString()}, "stage": "dev",
	}), writeHeaders(h.nextKey("pg-story-dispatch"), "4"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	dispatch, _ := dispatched["dispatch"].(map[string]any)
	if dispatch["assignee_type"] != "agent" || dispatch["stage"] != "dev" || dispatched["rev"] != float64(5) {
		t.Errorf("PG dispatch = %#v", dispatched["dispatch"])
	}
	var primaryLinks int
	var dispatchStage string
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FILTER (WHERE is_primary), COALESCE(MAX(s.dispatch_stage), '') FROM collab.work_link l JOIN collab.story s ON s.id = l.story_id WHERE l.story_id = $1::uuid AND l.tenant_id = $2::uuid AND l.issue_id IS NOT NULL`, storyID, scope.TenantID).Scan(&primaryLinks, &dispatchStage); err != nil {
		t.Errorf("read PG dispatch state: %v", err)
	}
	if primaryLinks != 1 || dispatchStage != "dev" {
		t.Errorf("PG dispatch persisted primary=%d stage=%q", primaryLinks, dispatchStage)
	}

	// Archived stories reject further writes; archive is persisted.
	rec = h.do(http.MethodDelete, APIPrefix+"/stories/"+storyID, h.adminA, "", writeHeaders(h.nextKey("pg-story-del"), "5"))
	archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archived["rev"] != float64(6) || archived["archived_at"] == nil {
		t.Errorf("PG archived story = %#v", archived)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{"title": "After archive"}), writeHeaders(h.nextKey("pg-story-after"), "6"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Baseline gate blocks creation without inserting a row.
	_, draftBaseline := h.seedPGRequirementBaseline(t, scope, "PG draft gate requirement", tplID, "draft")
	rec = h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG draft epic", "baseline": draftBaseline,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-epic-draft")})
	assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	before := h.storyRowCount(t, scope.TenantID)
	// Flip the pinned baseline to draft after the epic exists; the gate must reject the write.
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.baseline SET state = 'draft', no = NULL, confirmed_by = NULL, confirmed_at = NULL WHERE id = $1::uuid`, baselineID); err != nil {
		t.Fatalf("flip PG baseline: %v", err)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "title": "Baseline flips to draft retry",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-baseline-retry")})
	errBody := assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if errBody.Field != "baseline" {
		t.Errorf("PG baseline gate field = %q", errBody.Field)
	}
	if after := h.storyRowCount(t, scope.TenantID); after != before {
		t.Errorf("baseline gate inserted a story: before=%d after=%d", before, after)
	}
}

func TestPGStoryUpstreamPortIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	schema := "t09a_up_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	ddl := fmt.Sprintf(`
		CREATE SCHEMA %[1]s;
		CREATE TABLE %[1]s.workspace (id UUID PRIMARY KEY, tenant_id UUID NOT NULL);
		CREATE TABLE %[1]s.issue (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, project_id UUID, title TEXT NOT NULL,
			status TEXT NOT NULL, number INT NOT NULL, assignee_type TEXT, assignee_id UUID, parent_issue_id UUID
		);
		CREATE TABLE %[1]s.agent_task_queue (
			id UUID PRIMARY KEY, issue_id UUID NOT NULL, agent_id UUID, status TEXT NOT NULL,
			error TEXT, result JSONB, created_at TIMESTAMPTZ NOT NULL
		);
		CREATE TABLE %[1]s.github_pull_request (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, title TEXT NOT NULL, state TEXT NOT NULL,
			html_url TEXT NOT NULL, pr_number INT NOT NULL, merged_at TIMESTAMPTZ, updated_at TIMESTAMPTZ NOT NULL
		);
		CREATE TABLE %[1]s.issue_pull_request (issue_id UUID NOT NULL, pull_request_id UUID NOT NULL);
		CREATE TABLE %[1]s.vcs_pull_request (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, provider TEXT NOT NULL, title TEXT NOT NULL,
			state TEXT NOT NULL, html_url TEXT NOT NULL, pr_number INT NOT NULL,
			merged_at TIMESTAMPTZ, updated_at TIMESTAMPTZ NOT NULL
		);
		CREATE TABLE %[1]s.issue_vcs_pull_request (issue_id UUID NOT NULL, pull_request_id UUID NOT NULL);
	`, schema)
	if _, err := pool.Exec(ctx, ddl); err != nil {
		t.Fatalf("create upstream test schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
	})

	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	projA, projB := uuid.NewString(), uuid.NewString()
	issueA, issueB := uuid.NewString(), uuid.NewString()
	missingIssue := uuid.NewString()
	runA := uuid.NewString()
	ghPR := uuid.NewString()
	vcsPR := uuid.NewString()
	agentID := uuid.NewString()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed upstream fixture: %v", err)
		}
	}
	mustExec(fmt.Sprintf(`INSERT INTO %s.workspace (id, tenant_id) VALUES ($1::uuid, $2::uuid), ($3::uuid, $4::uuid)`, schema), wsA, tenantA, wsB, tenantB)
	mustExec(fmt.Sprintf(`INSERT INTO %s.issue (id, workspace_id, project_id, title, status, number, assignee_type, assignee_id, parent_issue_id) VALUES ($1::uuid, $2::uuid, $3::uuid, 'Upstream A', 'in_progress', 7, 'agent', $4::uuid, $5::uuid)`, schema), issueA, wsA, projA, agentID, issueA)
	mustExec(fmt.Sprintf(`INSERT INTO %s.issue (id, workspace_id, project_id, title, status, number) VALUES ($1::uuid, $2::uuid, $3::uuid, 'Upstream B', 'todo', 8)`, schema), issueB, wsB, projB)
	mustExec(fmt.Sprintf(`INSERT INTO %s.agent_task_queue (id, issue_id, agent_id, status, error, result, created_at) VALUES ($1::uuid, $2::uuid, $3::uuid, 'completed', NULL, '{"ok":true}'::jsonb, $4::timestamptz)`, schema), runA, issueA, agentID, now)
	mustExec(fmt.Sprintf(`INSERT INTO %s.github_pull_request (id, workspace_id, title, state, html_url, pr_number, updated_at) VALUES ($1::uuid, $2::uuid, 'GitHub PR', 'open', 'https://example.invalid/gh/1', 1, $3::timestamptz)`, schema), ghPR, wsA, now.Add(time.Minute))
	mustExec(fmt.Sprintf(`INSERT INTO %s.issue_pull_request (issue_id, pull_request_id) VALUES ($1::uuid, $2::uuid)`, schema), issueA, ghPR)
	mustExec(fmt.Sprintf(`INSERT INTO %s.vcs_pull_request (id, workspace_id, provider, title, state, html_url, pr_number, updated_at) VALUES ($1::uuid, $2::uuid, 'gitlab', 'VCS PR', 'merged', 'https://example.invalid/vcs/2', 2, $3::timestamptz)`, schema), vcsPR, wsA, now.Add(2*time.Minute))
	mustExec(fmt.Sprintf(`INSERT INTO %s.issue_vcs_pull_request (issue_id, pull_request_id) VALUES ($1::uuid, $2::uuid)`, schema), issueA, vcsPR)

	port := NewPGStoryUpstreamPortWithSchema(pool, schema)
	issue, aerr := port.LookupIssue(ctx, tenantA, issueA)
	if aerr != nil {
		t.Fatalf("LookupIssue: %+v", aerr)
	}
	if issue.ID != issueA || issue.TenantID != tenantA || issue.WorkspaceID != wsA || issue.ProjectID != projA || issue.Title != "Upstream A" || issue.Status != "in_progress" || issue.Number != 7 || issue.AssigneeType != "agent" || issue.AssigneeID != agentID || issue.ParentIssueID != issueA {
		t.Errorf("LookupIssue = %+v", issue)
	}
	if _, aerr := port.LookupIssue(ctx, tenantB, issueA); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("cross-tenant LookupIssue error = %+v", aerr)
	}
	if _, aerr := port.LookupIssue(ctx, tenantA, missingIssue); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("missing LookupIssue error = %+v", aerr)
	}
	if _, aerr := port.LookupIssue(ctx, tenantA, "not-a-uuid"); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("invalid LookupIssue error = %+v", aerr)
	}
	run, aerr := port.LookupRun(ctx, tenantA, runA)
	if aerr != nil || run.ID != runA || run.IssueID != issueA || run.Status != "completed" || run.AgentID != agentID || run.Result["ok"] != true {
		t.Errorf("LookupRun = %+v err=%+v", run, aerr)
	}
	if _, aerr := port.LookupRun(ctx, tenantB, runA); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("cross-tenant LookupRun error = %+v", aerr)
	}
	gh, aerr := port.LookupPullRequest(ctx, tenantA, ghPR)
	if aerr != nil || gh.ID != ghPR || gh.IssueID != issueA || gh.Provider != "github" || gh.Title != "GitHub PR" {
		t.Errorf("LookupPullRequest github = %+v err=%+v", gh, aerr)
	}
	vcs, aerr := port.LookupPullRequest(ctx, tenantA, vcsPR)
	if aerr != nil || vcs.ID != vcsPR || vcs.IssueID != issueA || vcs.Provider != "gitlab" || vcs.State != "merged" {
		t.Errorf("LookupPullRequest vcs = %+v err=%+v", vcs, aerr)
	}
	if _, aerr := port.LookupPullRequest(ctx, tenantB, ghPR); aerr == nil || aerr.Code != CodeNotFound {
		t.Errorf("cross-tenant LookupPullRequest error = %+v", aerr)
	}
	evidence, aerr := port.ListEvidenceForIssues(ctx, tenantA, []string{issueA, issueB})
	if aerr != nil {
		t.Fatalf("ListEvidenceForIssues: %+v", aerr)
	}
	if len(evidence.Runs) != 1 || evidence.Runs[0].ID != runA {
		t.Errorf("ListEvidenceForIssues runs = %+v", evidence.Runs)
	}
	if len(evidence.PullRequests) != 2 {
		t.Errorf("ListEvidenceForIssues PRs = %+v", evidence.PullRequests)
	}
	foreignEvidence, aerr := port.ListEvidenceForIssues(ctx, tenantB, []string{issueA})
	if aerr != nil || len(foreignEvidence.Runs) != 0 || len(foreignEvidence.PullRequests) != 0 {
		t.Errorf("cross-tenant ListEvidenceForIssues = %+v err=%+v", foreignEvidence, aerr)
	}
}
