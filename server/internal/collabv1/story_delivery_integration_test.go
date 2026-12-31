package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgStoryHarness struct {
	*reqHarness
	pool       *pgxpool.Pool
	ctx        context.Context
	epicStore  *PGEpicStore
	storyStore *PGStoryStore
	baseStore  *PGBaselineStore
	planning   *PGPlanningStore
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
	planning := NewPGPlanningStore(pool)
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
		baseStore:  baseStore,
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
	var currentBaseline any
	if baselineState != "draft" {
		currentBaseline = baselineID
	}
	templateArg := templateID
	if strings.TrimSpace(templateArg) == "" {
		templateArg = uuid.NewString()
	}
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state, current_baseline)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'baseline_confirmed', $9::uuid)`,
		reqID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, templateArg, title, currentBaseline); err != nil {
		t.Fatalf("seed PG requirement: %v", err)
	}
	var no any = 1
	var confirmedBy any = h.memberA
	var confirmedAt any = now
	if baselineState == "draft" {
		no, confirmedBy, confirmedAt = nil, nil, nil
	}
	snapshot, _ := json.Marshal(map[string]any{
		"title": title, "goal": "Ship baseline store", "target": "baseline_confirmed",
		"scope_boundary": "Store only", "acceptance_criteria": []any{"Persisted"},
		"priority": "high", "constraints": []any{"No schema rewrite"}, "roles": []any{"reviewer"},
		"dependency_risks": []any{"Event retention"}, "expected_at": "2027-01-15",
	})
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, $10, $8::text, $9::text, $13::jsonb, 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $11::uuid, $12::timestamptz)`,
		baselineID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, reqID, baselineState, title, no, confirmedBy, confirmedAt, snapshot); err != nil {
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
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	var archivedAt any
	if archived {
		archivedAt = now
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.iteration (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		name, goal, start_at, end_at, state, source_version, sync_status, archived_at
	) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz,
		$7::text, 'goal', $8::timestamptz, $9::timestamptz, 'plan', 1, 'pending', $10::timestamptz)`,
		id, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, name,
		time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 10, 0, 0, 0, 0, time.UTC), archivedAt); err != nil {
		h.t.Fatalf("seed PG iteration: %v", err)
	}
	return id
}

func (h *pgStoryHarness) seedPlanningRelease(scope Scope, number, name string, archived bool) string {
	id := uuid.NewString()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	var archivedAt any
	if archived {
		archivedAt = now
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.release (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		number, name, kind, main_branch, target_branch, must_merge, state, source_version, sync_status, archived_at
	) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz,
		$7::text, $8::text, 'major', 'main', 'main', false, 'plan', 1, 'pending', $9::timestamptz)`,
		id, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, number, name, archivedAt); err != nil {
		h.t.Fatalf("seed PG release: %v", err)
	}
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
		"state_linkage": map[string]string{"ready": "done"},
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-story-override")})
	override := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if override["state"] != "ready" {
		t.Errorf("override PG story = %#v", override)
	}
	// The epic already has an in_progress story mapped to active, so the
	// mixed mapped states aggregate to active rather than the override slug.
	epicAfter, epicErr = h.epicStore.GetByID(h.ctx, epicID)
	if epicErr != nil || epicAfter.State != "active" || epicAfter.Rev != 2 {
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

	// Moving the linked issue out of the story scope hides restricted upstream
	// details and removes issue/run/pr reverse-filter hits without breaking reads.
	otherScope := h.proj2Scope()
	h.upstream.mu.Lock()
	moved := h.upstream.issues[mainIssue.ID]
	moved.WorkspaceID = otherScope.WorkspaceID
	moved.ProjectID = otherScope.ProjectID
	h.upstream.issues[mainIssue.ID] = moved
	h.upstream.mu.Unlock()
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	hiddenDetail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	var hiddenIssueUnavailable bool
	for _, link := range storyLinkList(t, hiddenDetail) {
		if link["kind"] == "issue" {
			hiddenIssueUnavailable = link["unavailable"] == true
			if _, leaked := link["target_title"]; leaked {
				t.Errorf("PG moved issue link leaked title: %#v", link)
			}
		}
	}
	if !hiddenIssueUnavailable {
		t.Errorf("PG moved issue link not unavailable: %#v", hiddenDetail["links"])
	}
	hiddenSources := map[string]int{}
	for _, ev := range storyEvidenceList(t, hiddenDetail) {
		hiddenSources[ev["source"].(string)+":"+ev["kind"].(string)]++
	}
	if hiddenSources["upstream:run"] != 0 || hiddenSources["upstream:pr"] != 0 || hiddenSources["explicit:test"] != 1 {
		t.Errorf("PG hidden evidence sources = %#v", hiddenSources)
	}
	if missing := storyMissingEvidence(t, hiddenDetail); strings.Join(missing, ",") != "run,pr" {
		t.Errorf("PG hidden missing evidence = %v", missing)
	}
	hiddenTrace, _ := hiddenDetail["trace"].(map[string]any)
	if len(hiddenTrace["issues"].([]any)) != 0 || len(hiddenTrace["runs"].([]any)) != 0 || len(hiddenTrace["pull_requests"].([]any)) != 0 {
		t.Errorf("PG hidden trace leaked upstream targets: %#v", hiddenTrace)
	}
	for _, query := range []string{"&issue=" + mainIssue.ID, "&run=" + run.ID, "&pr=" + pr.ID} {
		rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+query, h.memberA, "", nil)
		if items := listItems(t, decodeSuccess(t, rec, http.StatusOK)); len(items) != 0 {
			t.Errorf("PG hidden reverse filter %s matched stories: %#v", query, items)
		}
	}
	h.upstream.mu.Lock()
	restored := h.upstream.issues[mainIssue.ID]
	restored.WorkspaceID = scope.WorkspaceID
	restored.ProjectID = scope.ProjectID
	h.upstream.issues[mainIssue.ID] = restored
	h.upstream.mu.Unlock()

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

	// Archived stories reject further writes; archive is persisted and the
	// remaining override story now drives the epic projection alone.
	rec = h.do(http.MethodDelete, APIPrefix+"/stories/"+storyID, h.adminA, "", writeHeaders(h.nextKey("pg-story-del"), "5"))
	archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archived["rev"] != float64(6) || archived["archived_at"] == nil {
		t.Errorf("PG archived story = %#v", archived)
	}
	if epicArchived, eerr := h.epicStore.GetByID(h.ctx, epicID); eerr != nil || epicArchived.State != "done" || epicArchived.Rev != 3 {
		t.Errorf("PG epic after archiving mixed story = %#v err=%+v", epicArchived, eerr)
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
		CREATE TABLE %[1]s.workspace (id UUID PRIMARY KEY, tenant_id UUID NOT NULL, issue_prefix TEXT NOT NULL DEFAULT 'MUL');
		CREATE TABLE %[1]s.issue (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, project_id UUID, title TEXT NOT NULL,
			status TEXT NOT NULL, number INT NOT NULL, revision BIGINT NOT NULL DEFAULT 1,
			assignee_type TEXT, assignee_id UUID, parent_issue_id UUID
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

func TestStoryPinnedBaselineAndStateLinkagePostgresIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedPGRequirementBaseline(t, scope, "PG pinned baseline requirement", "", "confirmed")

	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG pinned baseline epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-pinned-epic")})
	epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	epicID := epic["id"].(string)

	// Confirm a change request through the real baseline change flow: the old
	// baseline becomes superseded and the requirement points at the replacement.
	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	changeStore := NewPGChangeStore(h.pool)
	change, cerr := changeStore.Create(h.ctx, ChangeRecord{
		Scope: scope, RequirementID: reqID, FromID: baselineID, Kind: "standard",
		Reason: "Expand approved scope", Delta: map[string]any{"scope_boundary": "Expanded baseline boundary"},
		Impact: map[string]any{"affected_acceptance_criteria": []any{"Persisted"}}, State: "draft",
	}, h.memberA, now)
	if cerr != nil {
		t.Fatalf("create PG change: %+v", cerr)
	}
	change, cerr = changeStore.Update(h.ctx, scope.TenantID, change.ID, change.Rev, ChangeRecord{
		Reason: change.Reason, Delta: change.Delta, Impact: change.Impact, State: "pending_confirm",
	}, h.memberA, now.Add(time.Second))
	if cerr != nil || change.State != "pending_confirm" {
		t.Fatalf("pending PG change = %+v err=%+v", change, cerr)
	}
	approved, aerr := h.baseStore.SupersedeForChange(h.ctx, ChangeApproveInput{
		ChangeID: change.ID, ChangeRev: change.Rev, RequirementID: reqID, SourceBaselineID: baselineID,
		Delta: change.Delta, Impact: change.Impact, Kind: change.Kind,
		Proof: Proof{Type: "file", Ref: "pg-change-proof"}, ActorID: h.memberA, ActorType: "user",
		TraceID: "pg-change-trace", Now: now.Add(2 * time.Second),
	})
	if aerr != nil {
		t.Fatalf("approve PG change: %+v", aerr)
	}
	oldBaseline, berr := h.baseStore.GetByID(h.ctx, baselineID)
	if berr != nil || oldBaseline.State != "superseded" || oldBaseline.ConfirmedAt == nil || approved.Baseline.State != "confirmed" {
		t.Fatalf("PG baseline after change = %+v replacement=%+v err=%+v", oldBaseline, approved.Baseline, berr)
	}

	// Delivery remains allowed under the superseded pinned baseline.
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "title": "PG deliver under superseded baseline",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-pinned-story")})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	if story["baseline_id"] != baselineID {
		t.Errorf("PG superseded story baseline_id = %v, want %s", story["baseline_id"], baselineID)
	}
	storyID := story["id"].(string)
	issue := h.upstream.addIssue(scope, "PG pinned issue", "todo")
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"issue": issue.ID, "stage": "dev",
	}), writeHeaders(h.nextKey("pg-pinned-dispatch"), "1"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if dispatch, _ := dispatched["dispatch"].(map[string]any); dispatch["stage"] != "dev" {
		t.Errorf("PG dispatch under superseded baseline = %#v", dispatched["dispatch"])
	}

	// Mapping-only updates and state_linkage: null preserve the epic state/rev.
	// A dedicated epic keeps the mapped story as the sole aggregation input.
	linkageEpic, lerr := h.epicStore.Create(h.ctx, EpicRecord{
		Scope: scope, Title: "PG linkage epic", BaselineID: baselineID, RequirementID: reqID,
	}, h.memberA, time.Now().UTC())
	if lerr != nil {
		t.Fatalf("create PG linkage epic: %+v", lerr)
	}
	linkageEpicID := linkageEpic.ID
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": linkageEpicID, "title": "PG linkage story", "state": "draft",
		"state_linkage": map[string]string{"in_progress": "active", "done": "done"},
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-linkage-story")})
	linkageStory := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	linkageStoryID := linkageStory["id"].(string)
	epicBefore, _ := h.epicStore.GetByID(h.ctx, linkageEpicID)
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+linkageStoryID, h.memberA, jsonBody(map[string]any{
		"state_linkage": map[string]string{"done": "done"},
	}), writeHeaders(h.nextKey("pg-linkage-only"), "1"))
	mapped := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	epicAfterMapping, _ := h.epicStore.GetByID(h.ctx, linkageEpicID)
	if epicAfterMapping.State != epicBefore.State || epicAfterMapping.Rev != epicBefore.Rev {
		t.Errorf("PG mapping-only patch rewrote epic: before=%#v after=%#v", epicBefore, epicAfterMapping)
	}
	if linkage, _ := mapped["state_linkage"].(map[string]any); linkage["done"] != "done" {
		t.Errorf("PG mapping-only state_linkage = %#v", mapped["state_linkage"])
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+linkageStoryID, h.memberA, jsonBody(map[string]any{
		"state": "done",
	}), writeHeaders(h.nextKey("pg-linkage-done"), "2"))
	decodeSuccess(t, rec, http.StatusOK)
	epicAfterDone, _ := h.epicStore.GetByID(h.ctx, linkageEpicID)
	if epicAfterDone.State != "done" || epicAfterDone.Rev != epicAfterMapping.Rev+1 {
		t.Errorf("PG epic after mapped story transition = %#v", epicAfterDone)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+linkageStoryID, h.memberA, jsonBody(map[string]any{
		"state_linkage": nil,
	}), writeHeaders(h.nextKey("pg-linkage-null"), "3"))
	cleared := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	clearedLinkage, ok := cleared["state_linkage"].(map[string]any)
	if !ok || len(clearedLinkage) != 0 {
		t.Errorf("PG state_linkage:null = %#v", cleared["state_linkage"])
	}
	epicAfterNull, _ := h.epicStore.GetByID(h.ctx, linkageEpicID)
	if epicAfterNull.State != epicAfterDone.State || epicAfterNull.Rev != epicAfterDone.Rev {
		t.Errorf("PG state_linkage null rewrote epic: %#v", epicAfterNull)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/stories/"+linkageStoryID, h.memberA, jsonBody(map[string]any{
		"state": "in_progress",
	}), writeHeaders(h.nextKey("pg-linkage-transition"), "4"))
	decodeSuccess(t, rec, http.StatusOK)
	epicAfterClear, _ := h.epicStore.GetByID(h.ctx, linkageEpicID)
	if epicAfterClear.State != "active" || epicAfterClear.Rev != epicAfterNull.Rev+1 {
		t.Errorf("PG cleared mapping did not use the default policy: %#v", epicAfterClear)
	}

	// Draft baseline still blocks create, dispatch, and links with no side effects.
	_, draftBaseline := h.seedPGRequirementBaseline(t, scope, "PG draft gate requirement", "", "confirmed")
	rec = h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG draft gate epic", "baseline": draftBaseline,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-draft-epic")})
	draftEpic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	draftEpicID := draftEpic["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": draftEpicID, "title": "PG live story before draft flip",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-draft-live")})
	live := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	liveID := live["id"].(string)
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.baseline SET state = 'draft', no = NULL, confirmed_by = NULL, confirmed_at = NULL WHERE id = $1::uuid`, draftBaseline); err != nil {
		t.Fatalf("flip PG draft baseline: %v", err)
	}
	beforeRows := h.storyRowCount(t, scope.TenantID)
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": draftEpicID, "title": "PG create blocked",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-draft-create")})
	e := assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" || h.storyRowCount(t, scope.TenantID) != beforeRows {
		t.Errorf("PG draft create gate field=%q rows before=%d after=%d", e.Field, beforeRows, h.storyRowCount(t, scope.TenantID))
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+liveID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"stage": "dev",
	}), writeHeaders(h.nextKey("pg-draft-dispatch"), "1"))
	e = assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("PG draft dispatch gate field = %q", e.Field)
	}
	var liveRev int64
	var liveStage string
	if err := h.pool.QueryRow(h.ctx, `SELECT rev, dispatch_stage FROM collab.story WHERE id = $1::uuid`, liveID).Scan(&liveRev, &liveStage); err != nil || liveRev != 1 || liveStage != "" {
		t.Errorf("PG draft dispatch side effects rev=%d stage=%q err=%v", liveRev, liveStage, err)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+liveID+"/links", h.memberA, jsonBody(map[string]any{
		"evidence": map[string]any{"test": "blocked"},
	}), writeHeaders(h.nextKey("pg-draft-link"), "1"))
	e = assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	if e.Field != "baseline" {
		t.Errorf("PG draft links gate field = %q", e.Field)
	}
	var linkCount, evidenceCount, liveRevAfter int64
	if err := h.pool.QueryRow(h.ctx, `SELECT
		(SELECT COUNT(*) FROM collab.work_link WHERE story_id = $1::uuid AND tenant_id = $2::uuid),
		(SELECT COUNT(*) FROM collab.evidence WHERE story_id = $1::uuid AND tenant_id = $2::uuid),
		(SELECT rev FROM collab.story WHERE id = $1::uuid)`, liveID, scope.TenantID).Scan(&linkCount, &evidenceCount, &liveRevAfter); err != nil || linkCount != 0 || evidenceCount != 0 || liveRevAfter != 1 {
		t.Errorf("PG draft links side effects links=%d evidence=%d rev=%d err=%v", linkCount, evidenceCount, liveRevAfter, err)
	}
}

func TestStoryDeliveryTxTargetRevalidationPostgresIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedPGRequirementBaseline(t, scope, "PG tx revalidation requirement", "", "confirmed")
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG tx epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-tx-epic")})
	epic := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	epicID := epic["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "tx-v1", "tag": "Tx v1", "reason": "Tx reason",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-tx-sol")})
	sol := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	solID := sol["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/stories", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "title": "PG tx story",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-tx-story")})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)

	// Archive the unreferenced solution first, then bypass the HTTP precheck to
	// verify the store transaction rejects the archived reference and writes nothing.
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+solID, h.adminA, "", writeHeaders(h.nextKey("pg-tx-sol-archive"), "1"))
	decodeSuccess(t, rec, http.StatusOK)
	now := time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)
	storyRowsBefore := h.storyRowCount(t, scope.TenantID)
	_, createErr := h.storyStore.Create(h.ctx, StoryRecord{
		Scope: scope, EpicID: epicID, Type: StoryTypeUser, Title: "PG tx archived ref create",
		BaselineID: baselineID, SolutionRefs: []string{solID},
	}, h.memberA, now)
	if createErr == nil || createErr.Status != http.StatusUnprocessableEntity || createErr.Code != CodeInvalidEdge {
		t.Errorf("PG tx create archived solution error = %+v", createErr)
	}
	if h.storyRowCount(t, scope.TenantID) != storyRowsBefore {
		t.Errorf("PG tx archived solution create inserted story")
	}
	current, gerr := h.storyStore.GetByID(h.ctx, storyID)
	if gerr != nil {
		t.Fatalf("get PG tx story: %+v", gerr)
	}
	epicBefore, _ := h.epicStore.GetByID(h.ctx, epicID)
	candidate := cloneStoryRecord(current)
	candidate.SolutionRefs = []string{solID}
	_, updateErr := h.storyStore.Update(h.ctx, scope.TenantID, storyID, current.Rev, candidate, h.memberA, now)
	if updateErr == nil || updateErr.Status != http.StatusUnprocessableEntity || updateErr.Code != CodeInvalidEdge {
		t.Errorf("PG tx patch archived solution error = %+v", updateErr)
	}
	afterRejected, _ := h.storyStore.GetByID(h.ctx, storyID)
	epicAfterRejected, _ := h.epicStore.GetByID(h.ctx, epicID)
	if afterRejected.Rev != current.Rev || len(afterRejected.SolutionRefs) != 0 || epicAfterRejected.Rev != epicBefore.Rev || epicAfterRejected.State != epicBefore.State {
		t.Errorf("PG tx rejected solution write side effects story=%#v epic=%#v", afterRejected, epicAfterRejected)
	}

	// Concurrency: A updates the story with an unreferenced solution while B
	// archives it. We hold the story lock so A already holds the epic lock and
	// waits on the story, while B waits on the epic. Releasing lets A commit
	// first; B must then reject archive because the story references it.
	rec = h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": epicID, "type": "product", "no": "tx-v2", "tag": "Tx v2", "reason": "Tx reason",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-tx-sol2")})
	sol2 := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	sol2ID := sol2["id"].(string)

	lockTx, txErr := h.pool.Begin(h.ctx)
	if txErr != nil {
		t.Fatalf("begin story lock tx: %v", txErr)
	}
	var lockedStory string
	if err := lockTx.QueryRow(h.ctx, `SELECT id::text FROM collab.story WHERE id = $1::uuid FOR UPDATE`, storyID).Scan(&lockedStory); err != nil {
		_ = lockTx.Rollback(h.ctx)
		t.Fatalf("lock story row: %v", err)
	}
	aKey, bKey := h.nextKey("pg-conc-patch"), h.nextKey("pg-conc-archive")
	aDone := make(chan *httptestResponse, 1)
	bDone := make(chan *httptestResponse, 1)
	go func() {
		r := h.do(http.MethodPatch, APIPrefix+"/stories/"+storyID, h.memberA, jsonBody(map[string]any{
			"solution_refs": []string{sol2ID},
		}), writeHeaders(aKey, fmt.Sprint(current.Rev)))
		aDone <- &httptestResponse{rec: r}
	}()
	waitForLockWait := func(min int) bool {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var waiting int
			if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting); err == nil && waiting >= min {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	if !waitForLockWait(1) {
		_ = lockTx.Rollback(h.ctx)
		t.Fatalf("A did not block on story lock")
	}
	go func() {
		r := h.do(http.MethodDelete, APIPrefix+"/solutions/"+sol2ID, h.adminA, "", writeHeaders(bKey, "1"))
		bDone <- &httptestResponse{rec: r}
	}()
	if !waitForLockWait(2) {
		_ = lockTx.Rollback(h.ctx)
		t.Fatalf("B did not block on epic lock")
	}
	if err := lockTx.Rollback(h.ctx); err != nil {
		t.Fatalf("release story lock tx: %v", err)
	}
	var aResp, bResp *httptestResponse
	select {
	case aResp = <-aDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("A did not finish after releasing story lock")
	}
	select {
	case bResp = <-bDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("B did not finish after releasing story lock")
	}
	aData := requirementData(t, decodeSuccess(t, aResp.rec, http.StatusOK))
	if refs, _ := aData["solution_refs"].([]any); len(refs) != 1 || refs[0] != sol2ID {
		t.Errorf("A concurrent patch solution_refs = %#v", aData["solution_refs"])
	}
	bErr := assertError(t, bResp.rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if bErr.Code != CodeInvalidEdge {
		t.Errorf("B concurrent archive error = %+v", bErr)
	}
	var sol2Archived bool
	if err := h.pool.QueryRow(h.ctx, `SELECT archived_at IS NOT NULL FROM collab.solution WHERE id = $1::uuid`, sol2ID).Scan(&sol2Archived); err != nil || sol2Archived {
		t.Errorf("solution archived after A committed: archived=%v err=%v", sol2Archived, err)
	}

	// Iteration/release links validate archived and foreign-scope targets inside
	// the story transaction, even when callers bypass the HTTP precheck.
	current, _ = h.storyStore.GetByID(h.ctx, storyID)
	iterID := h.seedPlanningIteration(scope, "PG tx archived iteration", false)
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.iteration SET archived_at = now(), rev = rev + 1 WHERE id = $1::uuid`, iterID); err != nil {
		t.Fatalf("archive PG iteration: %v", err)
	}
	_, linkErr := h.storyStore.ApplyLinks(h.ctx, scope.TenantID, storyID, current.Rev, StoryLinkMutation{
		SetIteration: true, IterationID: iterID,
	}, h.memberA, now)
	if linkErr == nil || linkErr.Status != http.StatusUnprocessableEntity || linkErr.Code != CodeInvalidEdge {
		t.Errorf("PG tx archived iteration link error = %+v", linkErr)
	}
	releaseID := h.seedPlanningRelease(scope, "TX-R1", "PG tx archived release", false)
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.release SET archived_at = now(), rev = rev + 1 WHERE id = $1::uuid`, releaseID); err != nil {
		t.Fatalf("archive PG release: %v", err)
	}
	_, linkErr = h.storyStore.ApplyLinks(h.ctx, scope.TenantID, storyID, current.Rev, StoryLinkMutation{
		SetRelease: true, ReleaseID: releaseID,
	}, h.memberA, now)
	if linkErr == nil || linkErr.Status != http.StatusUnprocessableEntity || linkErr.Code != CodeInvalidEdge {
		t.Errorf("PG tx archived release link error = %+v", linkErr)
	}
	otherScope := h.proj2Scope()
	otherIterID := h.seedPlanningIteration(otherScope, "PG tx foreign iteration", false)
	_, linkErr = h.storyStore.ApplyLinks(h.ctx, scope.TenantID, storyID, current.Rev, StoryLinkMutation{
		SetIteration: true, IterationID: otherIterID,
	}, h.memberA, now)
	if linkErr == nil || linkErr.Status != http.StatusUnprocessableEntity || linkErr.Code != CodeScopeMismatch || linkErr.Field != "iteration" {
		t.Errorf("PG tx foreign iteration link error = %+v", linkErr)
	}
	var planningLinkCount int
	var storyRevAfterReject int64
	if err := h.pool.QueryRow(h.ctx, `SELECT
		(SELECT COUNT(*) FROM collab.work_link WHERE story_id = $1::uuid AND tenant_id = $2::uuid AND (iteration_id IS NOT NULL OR release_id IS NOT NULL)),
		(SELECT rev FROM collab.story WHERE id = $1::uuid)`, storyID, scope.TenantID).Scan(&planningLinkCount, &storyRevAfterReject); err != nil || planningLinkCount != 0 || storyRevAfterReject != current.Rev {
		t.Errorf("PG tx planning reject side effects links=%d rev=%d err=%v", planningLinkCount, storyRevAfterReject, err)
	}

	// PostgreSQL upstream issue targets are revalidated after the story/epic
	// locks; a same-tenant issue moved out of the story scope is rejected.
	schema := "t09a_tx_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE SCHEMA %s`, schema),
		fmt.Sprintf(`CREATE TABLE %s.workspace (id UUID PRIMARY KEY, tenant_id UUID NOT NULL, issue_prefix TEXT NOT NULL DEFAULT 'MUL')`, schema),
		fmt.Sprintf(`CREATE TABLE %s.issue (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, project_id UUID, title TEXT NOT NULL,
			status TEXT NOT NULL, number INT NOT NULL, revision BIGINT NOT NULL DEFAULT 1,
			assignee_type TEXT, assignee_id UUID, parent_issue_id UUID
		)`, schema),
	} {
		if _, err := h.pool.Exec(h.ctx, stmt); err != nil {
			t.Fatalf("create tx upstream schema: %v", err)
		}
	}
	if _, err := h.pool.Exec(h.ctx, fmt.Sprintf(`INSERT INTO %s.workspace (id, tenant_id) VALUES ($1::uuid, $2::uuid)`, schema),
		scope.WorkspaceID, scope.TenantID); err != nil {
		t.Fatalf("seed tx upstream workspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = h.pool.Exec(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schema))
	})
	upstreamIssueID := uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, fmt.Sprintf(`INSERT INTO %s.issue (id, workspace_id, project_id, title, status, number)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'PG tx issue', 'in_progress', 21)`, schema),
		upstreamIssueID, scope.WorkspaceID, scope.ProjectID); err != nil {
		t.Fatalf("seed tx upstream issue: %v", err)
	}
	h.storyStore.SetUpstreamPort(NewPGStoryUpstreamPortWithSchema(h.pool, schema))
	current, _ = h.storyStore.GetByID(h.ctx, storyID)
	_, linkErr = h.storyStore.ApplyLinks(h.ctx, scope.TenantID, storyID, current.Rev, StoryLinkMutation{
		SetIssue: true, IssueID: upstreamIssueID, Primary: true,
	}, h.memberA, now)
	if linkErr != nil {
		t.Fatalf("PG tx in-scope issue link error = %+v", linkErr)
	}
	if _, err := h.pool.Exec(h.ctx, fmt.Sprintf(`UPDATE %s.issue SET project_id = $2::uuid WHERE id = $1::uuid`, schema),
		upstreamIssueID, otherScope.ProjectID); err != nil {
		t.Fatalf("move tx upstream issue: %v", err)
	}
	current, _ = h.storyStore.GetByID(h.ctx, storyID)
	_, linkErr = h.storyStore.ApplyLinks(h.ctx, scope.TenantID, storyID, current.Rev, StoryLinkMutation{
		SetIssue: true, IssueID: upstreamIssueID, Primary: true,
	}, h.memberA, now)
	if linkErr == nil || linkErr.Status != http.StatusUnprocessableEntity || linkErr.Code != CodeScopeMismatch || linkErr.Field != "issue" {
		t.Errorf("PG tx moved issue link error = %+v", linkErr)
	}
	_, dispatchErr := h.storyStore.ApplyDispatch(h.ctx, scope.TenantID, storyID, current.Rev, StoryDispatchMutation{
		PrimaryIssueID: upstreamIssueID, Stage: "dev", DispatchedBy: h.memberA, DispatchedAt: now,
	}, h.memberA, now)
	if dispatchErr == nil || dispatchErr.Status != http.StatusUnprocessableEntity || dispatchErr.Code != CodeScopeMismatch || dispatchErr.Field != "issue" {
		t.Errorf("PG tx moved issue dispatch error = %+v", dispatchErr)
	}
	afterMoved, _ := h.storyStore.GetByID(h.ctx, storyID)
	if afterMoved.Rev != current.Rev || afterMoved.DispatchStage != "" {
		t.Errorf("PG tx moved issue reject side effects = %#v", afterMoved)
	}
}

type httptestResponse struct {
	rec *httptest.ResponseRecorder
}
