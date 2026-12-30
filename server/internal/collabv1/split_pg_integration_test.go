package collabv1

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type pgSplitEnv struct {
	t       *testing.T
	pool    *pgxpool.Pool
	ctx     context.Context
	router  chi.Router
	dir     *MemoryDirectory
	tenant  string
	ws      string
	project string
	admin   string
	scope   Scope
	keySeq  int
}

func newPGSplitEnv(t *testing.T) *pgSplitEnv {
	t.Helper()
	pool, ctx := newTemplateIntegrationPool(t)
	h := &pgSplitEnv{
		t: t, pool: pool, ctx: ctx,
		tenant: uuid.NewString(), ws: uuid.NewString(), project: uuid.NewString(), admin: uuid.NewString(),
		dir: NewMemoryDirectory(),
	}
	h.scope = Scope{Kind: ScopeKindProject, TenantID: h.tenant, WorkspaceID: h.ws, ProjectID: h.project}
	h.dir.AddTenant(TenantRecord{ID: h.tenant})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenant, UserID: h.admin, Role: "admin"})
	h.dir.AddUserEpoch(h.admin, 1)
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.ws, TenantID: h.tenant})
	h.dir.AddWorkspaceMember(h.ws, h.admin, "owner")
	h.dir.AddProject(ProjectRecord{ID: h.project, WorkspaceID: h.ws, TenantID: h.tenant, Visibility: "members", LeadUserID: h.admin})
	h.dir.AddProjectMember(h.project, h.admin)
	h.router = chi.NewRouter()
	rt := Mount(h.router, Deps{
		Directory: h.dir, Policies: NewMemoryPolicyStore(),
		Idempotency: NewMemoryIdempotencyStore(), Audit: NewMemoryAuditSink(),
	})
	store := NewPGSplitStore(pool)
	templateStore := NewPGTemplateStore(pool)
	reqStore := NewPGRequirementStoreWithTx(pool, pool)
	baseStore := NewPGBaselineStoreWithTx(pool, pool)
	epicStore := NewPGEpicStoreWithTx(pool, pool)
	storyStore := NewPGStoryStoreWithTx(pool, pool)
	commit := NewSplitPGCommitAdapter(pool, pool)
	commit.Epics = epicStore
	commit.Stories = storyStore
	source := &SplitSourceAdapter{
		Requirements: reqStore, Epics: epicStore, Stories: storyStore, Baselines: baseStore,
		Templates: templateStore, Policies: store,
	}
	RegisterSplitRoutes(rt, SplitDeps{
		Store: store, Sources: source, Commit: commit,
		TracePort: NewSplitTraceAdapter(pool, rt.Authorizer()),
		Templates: &SplitTemplateAdapter{Templates: templateStore},
		Audit:     NewMemoryAuditSink(), Tx: pool,
	})
	return h
}

func (h *pgSplitEnv) key() string { h.keySeq++; return uuid.NewString() }

func (h *pgSplitEnv) do(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(jsonBody(body)))
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(middleware.WithPrincipal(req.Context(), *humanP(h.admin)))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *pgSplitEnv) seedRequirement(title string) (templateID, reqID, baselineID string) {
	h.t.Helper()
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	templateID, reqID, baselineID = uuid.NewString(), uuid.NewString(), uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.template
		(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		 type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json, story_state_linkage_json)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6, $6,
		 'requirement', 'Split test template', 1, 'active', '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '{}'::jsonb)`,
		templateID, h.tenant, h.ws, h.project, h.admin, now); err != nil {
		h.t.Fatalf("seed template: %v", err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.baseline
		(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		 requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6, $6,
		 $7::uuid, 1, 'confirmed', $8, jsonb_build_object('title', $8::text), 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $5::uuid, $6)`,
		baselineID, h.tenant, h.ws, h.project, h.admin, now, reqID, title); err != nil {
		h.t.Fatalf("seed baseline: %v", err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.requirement
		(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		 type, template_id, template_version, template_rev, title, state, current_baseline, values_json, roles_json)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6, $6,
		 'requirement', $7::uuid, 1, 1, $8, 'in_development', $9::uuid, '{"description":"Seeded description"}'::jsonb, '[]'::jsonb)`,
		reqID, h.tenant, h.ws, h.project, h.admin, now, templateID, title, baselineID); err != nil {
		h.t.Fatalf("seed requirement: %v", err)
	}
	return templateID, reqID, baselineID
}

func pgSplitCount(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", sql, err)
	}
	return n
}

func TestSplitPGMigrationUpDownUp(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	// Insert a legacy row that must survive the split_01 down/up cycle.
	tenant := uuid.NewString()
	policyID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO collab.policy
		(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1::uuid, $2::uuid, 'tenant', NULL, NULL, $2::uuid, 1, $3::uuid, $3::uuid, now(), now(), 'epic.create', 'role', 'admin', 'allow')`,
		policyID, tenant, uuid.NewString()); err != nil {
		t.Fatalf("seed legacy policy: %v", err)
	}
	if n := pgSplitCount(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema='collab' AND table_name LIKE 'split_%'`); n != 8 {
		t.Fatalf("split tables after up = %d, want 8", n)
	}
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Down, TargetVersion: "v01.0107_acceptance"}); err != nil {
		t.Fatalf("down split_01: %v", err)
	}
	if n := pgSplitCount(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema='collab' AND table_name LIKE 'split_%'`); n != 0 {
		t.Fatalf("split tables after down = %d, want 0", n)
	}
	if n := pgSplitCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid`, policyID); n != 1 {
		t.Fatalf("legacy policy row lost during down/up: %d", n)
	}
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("re-up split_01: %v", err)
	}
	if n := pgSplitCount(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema='collab' AND table_name LIKE 'split_%'`); n != 8 {
		t.Fatalf("split tables after re-up = %d, want 8", n)
	}
	if n := pgSplitCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid`, policyID); n != 1 {
		t.Fatalf("legacy policy row changed after re-up: %d", n)
	}
}

func TestSplitPGRequirementToEpicsAndStoriesIntegration(t *testing.T) {
	h := newPGSplitEnv(t)
	templateID, reqID, baselineID := h.seedRequirement("PG Split Requirement")

	rec := h.do(http.MethodGet, APIPrefix+"/split/options?kind=requirement&id="+reqID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("options status=%d body=%s", rec.Code, rec.Body.String())
	}
	opts := splitDecodeData(t, rec)
	if opts["allowed"] != true || opts["baseline_id"] != baselineID {
		t.Fatalf("unexpected PG options: %+v", opts)
	}
	if notes, _ := opts["notes"].([]any); len(notes) == 0 {
		t.Fatalf("expected disabled issue/agent notes")
	}
	snapshotHash := opts["snapshot_hash"].(string)

	// Create two epics from the requirement in one transaction.
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches", map[string]any{
		"source": map[string]any{"kind": "requirement", "id": reqID, "rev": 1}, "snapshot_hash": snapshotHash,
		"steps": []map[string]any{{"kind": "epic"}},
	}, map[string]string{HeaderIdempotencyKey: h.key()})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	batch := splitDecodeData(t, rec)
	batchID := batch["id"].(string)
	tree := map[string]any{
		"nodes": []map[string]any{
			{"local_id": "e1", "kind": "epic", "fields": map[string]any{"title": "Epic Alpha", "criteria": []string{"a1"}}},
			{"local_id": "e2", "kind": "epic", "fields": map[string]any{"title": "Epic Beta"}},
		},
		"steps": []map[string]any{{"kind": "epic"}},
	}
	rec = h.do(http.MethodPut, APIPrefix+"/split/batches/"+batchID+"/tree", tree, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"1"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("put tree status=%d body=%s", rec.Code, rec.Body.String())
	}
	batch = splitDecodeData(t, rec)
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches/"+batchID+"/confirm", map[string]any{
		"tree_hash": batch["tree_hash"], "snapshot_hash": snapshotHash,
	}, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"2"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	batch = splitDecodeData(t, rec)
	if batch["status"] != SplitStatusCommitted {
		t.Fatalf("batch not committed: %+v", batch)
	}
	result := batch["result"].([]any)
	if len(result) != 2 {
		t.Fatalf("result count=%d", len(result))
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.epic WHERE requirement_id = $1::uuid AND baseline_id = $2::uuid AND archived_at IS NULL`, reqID, baselineID); n != 2 {
		t.Fatalf("persisted epics = %d, want 2", n)
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.split_batch WHERE id = $1::uuid AND status = 'committed'`, batchID); n != 1 {
		t.Fatalf("batch row not committed")
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.split_origin WHERE batch_id = $1::uuid`, batchID); n != 2 {
		t.Fatalf("origins = %d, want 2", n)
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.split_progress WHERE tenant_id = $1::uuid AND kind = 'requirement' AND id = $2::uuid`, h.tenant, reqID); n != 1 {
		t.Fatalf("requirement progress row missing")
	}
	epicID := result[0].(map[string]any)["id"].(string)

	// Trace requirement returns the two epics.
	rec = h.do(http.MethodGet, APIPrefix+"/split/trace?kind=requirement&id="+reqID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("trace status=%d body=%s", rec.Code, rec.Body.String())
	}
	tr := splitDecodeData(t, rec)
	trNodes := tr["nodes"].([]any)
	if len(trNodes) != 3 {
		t.Fatalf("trace nodes = %d, want 3: %s", len(trNodes), rec.Body.String())
	}
	if tr["progress"].(map[string]any)["value"] != "pending" {
		t.Fatalf("trace progress = %+v, want pending", tr["progress"])
	}

	// Create two stories from the epic, then verify persistence and links.
	rec = h.do(http.MethodGet, APIPrefix+"/split/options?kind=epic&id="+epicID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("epic options status=%d body=%s", rec.Code, rec.Body.String())
	}
	epicOpts := splitDecodeData(t, rec)
	if epicOpts["allowed"] != true {
		t.Fatalf("epic options not allowed: %+v", epicOpts)
	}
	epicSnapshot := epicOpts["snapshot_hash"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches", map[string]any{
		"source": map[string]any{"kind": "epic", "id": epicID, "rev": epicOpts["source_rev"]}, "snapshot_hash": epicSnapshot,
		"steps": []map[string]any{{"kind": "story"}},
	}, map[string]string{HeaderIdempotencyKey: h.key()})
	if rec.Code != http.StatusCreated {
		t.Fatalf("story batch status=%d body=%s", rec.Code, rec.Body.String())
	}
	sb := splitDecodeData(t, rec)
	sbID := sb["id"].(string)
	storyTree := map[string]any{
		"nodes": []map[string]any{
			{"local_id": "s1", "kind": "story", "fields": map[string]any{"title": "Story One", "type": "user_story", "criteria": []string{"c1"}}},
			{"local_id": "s2", "kind": "story", "fields": map[string]any{"title": "Story Two", "type": "enabler_story"}},
		},
		"steps": []map[string]any{{"kind": "story"}},
	}
	rec = h.do(http.MethodPut, APIPrefix+"/split/batches/"+sbID+"/tree", storyTree, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"1"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("story tree status=%d body=%s", rec.Code, rec.Body.String())
	}
	sb = splitDecodeData(t, rec)
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches/"+sbID+"/confirm", map[string]any{
		"tree_hash": sb["tree_hash"], "snapshot_hash": epicSnapshot,
	}, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"2"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("story confirm status=%d body=%s", rec.Code, rec.Body.String())
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.story WHERE epic_id = $1::uuid AND archived_at IS NULL`, epicID); n != 2 {
		t.Fatalf("persisted stories = %d, want 2", n)
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.story WHERE epic_id = $1::uuid AND type = 'enabler_story'`, epicID); n != 1 {
		t.Fatalf("enabler story not persisted")
	}

	// Atomic rollback: second story fails solution reference validation, so
	// the first story must not be left behind and the batch stays review.
	before := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.story`)
	rec = h.do(http.MethodGet, APIPrefix+"/split/options?kind=epic&id="+epicID, nil, nil)
	epicOpts = splitDecodeData(t, rec)
	epicSnapshot = epicOpts["snapshot_hash"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches", map[string]any{
		"source": map[string]any{"kind": "epic", "id": epicID, "rev": epicOpts["source_rev"]}, "snapshot_hash": epicSnapshot,
		"steps": []map[string]any{{"kind": "story"}},
	}, map[string]string{HeaderIdempotencyKey: h.key()})
	if rec.Code != http.StatusCreated {
		t.Fatalf("rollback batch status=%d body=%s", rec.Code, rec.Body.String())
	}
	rb := splitDecodeData(t, rec)
	rbID := rb["id"].(string)
	badTree := map[string]any{
		"nodes": []map[string]any{
			{"local_id": "s1", "kind": "story", "fields": map[string]any{"title": "Rollback One", "type": "user_story"}},
			{"local_id": "s2", "kind": "story", "fields": map[string]any{"title": "Rollback Two", "type": "user_story", "solution_refs": []string{uuid.NewString()}}},
		},
		"steps": []map[string]any{{"kind": "story"}},
	}
	rec = h.do(http.MethodPut, APIPrefix+"/split/batches/"+rbID+"/tree", badTree, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"1"`})
	if rec.Code != http.StatusOK {
		t.Fatalf("rollback tree status=%d body=%s", rec.Code, rec.Body.String())
	}
	rb = splitDecodeData(t, rec)
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches/"+rbID+"/confirm", map[string]any{
		"tree_hash": rb["tree_hash"], "snapshot_hash": epicSnapshot,
	}, map[string]string{HeaderIdempotencyKey: h.key(), HeaderIfMatch: `"2"`})
	if rec.Code == http.StatusOK {
		t.Fatalf("rollback confirm unexpectedly succeeded: %s", rec.Body.String())
	}
	if after := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.story`); after != before {
		t.Fatalf("stories after failed confirm = %d, want %d (orphan created)", after, before)
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.split_batch WHERE id = $1::uuid AND status = 'review' AND result IS NULL`, rbID); n != 1 {
		t.Fatalf("failed confirm changed batch state")
	}
	if n := pgSplitCount(t, h.pool, `SELECT count(*) FROM collab.split_origin WHERE batch_id = $1::uuid`, rbID); n != 0 {
		t.Fatalf("failed confirm wrote origins")
	}
	_ = templateID
}

func TestSplitPGStoreDirect(t *testing.T) {
	h := newPGSplitEnv(t)
	store := NewPGSplitStore(h.pool)
	ctx := h.ctx
	// Policy defaults and optimistic write.
	rev, cfg, err := store.GetPolicy(ctx, templateIDPlaceholder(t))
	if err != nil || rev != 0 || !cfg.Enabled {
		t.Fatalf("default policy = %d,%+v,%+v", rev, cfg, err)
	}
	templateID, _, _ := h.seedRequirement("Policy Template")
	rev, cfg, err = store.GetPolicy(ctx, templateID)
	if err != nil || rev != 0 || !cfg.Enabled {
		t.Fatalf("template default policy = %d,%+v,%+v", rev, cfg, err)
	}
	next := cfg
	next.Enabled = false
	rev, saved, err := store.PutPolicy(ctx, templateID, 0, next, h.admin, time.Now().UTC())
	if err != nil || rev != 1 || saved.Enabled {
		t.Fatalf("put policy = %d,%+v,%+v", rev, saved, err)
	}
	if _, _, err := store.PutPolicy(ctx, templateID, 0, cfg, h.admin, time.Now().UTC()); err == nil || err.Code != CodeRevConflict {
		t.Fatalf("stale policy put err = %+v, want REV_CONFLICT", err)
	}
	// Sync event dedupe and retry state transition.
	ev := SplitSyncEvent{ID: uuid.NewString(), TenantID: h.tenant, EventKey: "k1", TargetKind: SplitKindEpic, TargetID: uuid.NewString(), Status: "failed", ErrorCode: "X"}
	inserted, err := store.RecordSyncEvent(ctx, ev)
	if err != nil || !inserted {
		t.Fatalf("record event inserted=%v err=%+v", inserted, err)
	}
	dup := ev
	dup.ID = uuid.NewString()
	inserted, err = store.RecordSyncEvent(ctx, dup)
	if err != nil || inserted {
		t.Fatalf("duplicate event inserted=%v err=%+v", inserted, err)
	}
	got, ok, err := store.GetSyncEvent(ctx, h.tenant, ev.ID)
	if err != nil || !ok || got.Status != "failed" {
		t.Fatalf("get event = %+v,%v,%+v", got, ok, err)
	}
	got.Status = "queued"
	got.ErrorCode = ""
	if err := store.UpdateSyncEvent(ctx, got); err != nil {
		t.Fatalf("update event: %+v", err)
	}
	events, err := store.ListSyncEvents(ctx, h.tenant, 10)
	if err != nil || len(events) != 1 || events[0].Status != "queued" {
		t.Fatalf("list events = %+v,%+v", events, err)
	}
}

func templateIDPlaceholder(t *testing.T) string {
	t.Helper()
	return uuid.NewString()
}

func TestSplitPGEligibilityRejections(t *testing.T) {
	h := newPGSplitEnv(t)
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	seed := func(name, state, values, roles string, handoverLock bool, withBaseline bool) (reqID string) {
		templateID := uuid.NewString()
		reqID = uuid.NewString()
		baselineID := uuid.NewString()
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.template
			(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
			 type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json, story_state_linkage_json)
			VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6, $6,
			 $7, $8, 1, 'active', '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '{}'::jsonb)`,
			templateID, h.tenant, h.ws, h.project, h.admin, now, "req_"+strings.ToLower(strings.ReplaceAll(name, " ", "_")), "Template "+name); err != nil {
			t.Fatalf("seed template %s: %v", name, err)
		}
		var baseline any
		if withBaseline {
			baseline = baselineID
			if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.baseline
				(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
				 requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
				VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6, $6,
				 $7::uuid, 1, 'confirmed', $8, jsonb_build_object('title', $8::text), 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $5::uuid, $6)`,
				baselineID, h.tenant, h.ws, h.project, h.admin, now, reqID, name); err != nil {
				t.Fatalf("seed baseline %s: %v", name, err)
			}
		}
		var lock any
		if handoverLock {
			lock = uuid.NewString()
		}
		if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.requirement
			(id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
			 type, template_id, template_version, template_rev, title, state, current_baseline, handover_lock_id, values_json, roles_json)
			VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6, $6,
			 'requirement', $7::uuid, 1, 1, $8, $9, $10::uuid, $11::uuid, $12::jsonb, $13::jsonb)`,
			reqID, h.tenant, h.ws, h.project, h.admin, now, templateID, name, state, baseline, lock, values, roles); err != nil {
			t.Fatalf("seed requirement %s: %v", name, err)
		}
		return reqID
	}

	cases := []struct {
		name           string
		reqID          string
		optionsAllowed bool
		blockerCode    string
		createStatus   int
		createCode     string
	}{
		{"baseline_missing", seed("No Baseline", "in_development", "{}", "[]", false, false), false, "BASELINE_REQUIRED", http.StatusUnprocessableEntity, "BASELINE_REQUIRED"},
		{"handover_pending", seed("Handover Pending", "in_development", "{}", "[]", true, true), false, "HANDOVER_PENDING", http.StatusConflict, "HANDOVER_PENDING"},
		{"role_unmapped", seed("Role Unmapped", "in_development", "{}", `[{"role":"owner","users":[]}]`, false, true), false, "ROLE_UNMAPPED", http.StatusUnprocessableEntity, "ROLE_UNMAPPED"},
		{"not_rd_allowed", seed("Not In Dev", "reviewing", "{}", "[]", false, true), false, "NOT_RD_ALLOWED", http.StatusForbidden, "ROLE_FORBIDDEN"},
	}
	for _, tc := range cases {
		rec := h.do(http.MethodGet, APIPrefix+"/split/options?kind=requirement&id="+tc.reqID, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s options status=%d body=%s", tc.name, rec.Code, rec.Body.String())
		}
		opts := splitDecodeData(t, rec)
		if opts["allowed"] != tc.optionsAllowed {
			t.Fatalf("%s allowed=%v body=%s", tc.name, opts["allowed"], rec.Body.String())
		}
		blockers := opts["blockers"].([]any)
		found := false
		for _, b := range blockers {
			if b.(map[string]any)["code"] == tc.blockerCode {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing blocker %s: %+v", tc.name, tc.blockerCode, blockers)
		}
		rec = h.do(http.MethodPost, APIPrefix+"/split/batches", map[string]any{
			"source":        map[string]any{"kind": "requirement", "id": tc.reqID, "rev": 1},
			"snapshot_hash": opts["snapshot_hash"],
			"steps":         []map[string]any{{"kind": "epic"}},
		}, map[string]string{HeaderIdempotencyKey: h.key()})
		splitExpectError(t, rec, tc.createStatus, tc.createCode)
	}

	// Archived requirement is rejected as ARCHIVED.
	archivedID := seed("Archived", "in_development", "{}", "[]", false, true)
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.requirement SET archived_at = now(), archived_by = $2::uuid WHERE id = $1::uuid`, archivedID, h.admin); err != nil {
		t.Fatalf("archive requirement: %v", err)
	}
	rec := h.do(http.MethodGet, APIPrefix+"/split/options?kind=requirement&id="+archivedID, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("archived options status=%d body=%s", rec.Code, rec.Body.String())
	}
	opts := splitDecodeData(t, rec)
	if opts["allowed"] != false {
		t.Fatalf("archived requirement should not be allowed: %+v", opts)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/split/batches", map[string]any{
		"source":        map[string]any{"kind": "requirement", "id": archivedID, "rev": 1},
		"snapshot_hash": opts["snapshot_hash"], "steps": []map[string]any{{"kind": "epic"}},
	}, map[string]string{HeaderIdempotencyKey: h.key()})
	splitExpectError(t, rec, http.StatusConflict, "INVALID_EDGE")
}
