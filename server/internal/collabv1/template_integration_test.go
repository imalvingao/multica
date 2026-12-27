package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func templateIntegrationDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL to an isolated collab_*_test database to run template PostgreSQL integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse COLLAB_TEST_DATABASE_URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing template integration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

func newTemplateIntegrationPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, templateIntegrationDatabaseURL(t))
	if err != nil {
		t.Fatalf("create template integration pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping template integration database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}
	drop := func() {
		if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS collab CASCADE"); err != nil {
			t.Fatalf("drop collab schema: %v", err)
		}
	}
	drop()
	t.Cleanup(drop)
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("apply collab migrations: %v", err)
	}
	return pool, ctx
}

func templateConfigJSON(t *testing.T, rec TemplateRecord) string {
	t.Helper()
	cfg := rec.TemplateConfig()
	cfg.Normalize()
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal template config: %v", err)
	}
	return string(data)
}

func pgTemplateScope(kind ScopeKind, tenant, workspace, project int) Scope {
	s := Scope{Kind: kind, TenantID: fmt.Sprintf("00000000-0000-4000-8000-%012d", tenant)}
	if workspace > 0 {
		s.WorkspaceID = fmt.Sprintf("00000000-0000-4000-8000-%012d", workspace)
	}
	if project > 0 {
		s.ProjectID = fmt.Sprintf("00000000-0000-4000-8000-%012d", project)
	}
	return s
}

func pgActor(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func TestTemplatePostgresStoreIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	store := NewPGTemplateStore(pool)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	actor := pgActor(100)
	actor2 := pgActor(101)

	t.Run("CRUD lifecycle versioning and isolation", func(t *testing.T) {
		tenant := pgTemplateScope(ScopeKindTenant, 1, 0, 0)
		tenantB := pgTemplateScope(ScopeKindTenant, 2, 0, 0)
		ws := pgTemplateScope(ScopeKindWorkspace, 1, 10, 0)
		proj := pgTemplateScope(ScopeKindProject, 1, 10, 20)
		cfg := validTemplateConfig(t)

		newRecord := func(scope Scope, typ, name string) TemplateRecord {
			rec := TemplateRecord{Scope: scope, Type: typ, Name: name}
			rec.ApplyTemplateConfig(cfg)
			return rec
		}

		created, err := store.Create(ctx, newRecord(proj, "requirement", "Project requirement v1"), actor, now)
		if err != nil {
			t.Fatalf("Create project v1 error: %+v", err)
		}
		if !ValidUUID(created.ID) || created.Version != 1 || created.State != TemplateVersionDraft || created.Rev != 1 {
			t.Fatalf("created = %+v", created)
		}
		if created.Scope != proj || created.CreatedBy != actor || created.UpdatedBy != actor ||
			!created.CreatedAt.Equal(now) || !created.UpdatedAt.Equal(now) {
			t.Errorf("created metadata = %+v", created)
		}
		if got, want := templateConfigJSON(t, created), templateConfigJSON(t, newRecord(proj, "requirement", "x")); got != want {
			t.Errorf("stored config mismatch\n got=%s\nwant=%s", got, want)
		}

		second, err := store.Create(ctx, newRecord(proj, "requirement", "Project requirement v2"), actor, now)
		if err != nil || second.Version != 2 {
			t.Fatalf("second create = %+v, %+v, want version 2", second, err)
		}
		bug, err := store.Create(ctx, newRecord(proj, "bug", "Project bug v1"), actor, now)
		if err != nil || bug.Version != 1 {
			t.Fatalf("bug create = %+v, %+v, want version 1", bug, err)
		}
		wsReq, err := store.Create(ctx, newRecord(ws, "requirement", "Workspace requirement v1"), actor, now)
		if err != nil || wsReq.Version != 1 {
			t.Fatalf("workspace create = %+v, %+v, want version 1", wsReq, err)
		}
		otherTenant, err := store.Create(ctx, newRecord(tenantB, "requirement", "Tenant B requirement v1"), actor, now)
		if err != nil || otherTenant.Version != 1 {
			t.Fatalf("other tenant create = %+v, %+v, want version 1", otherTenant, err)
		}

		// Global GetByID plus not-found cases.
		got, err := store.GetByID(ctx, created.ID)
		if err != nil || got.ID != created.ID || got.Scope != proj || got.Name != created.Name || got.Version != 1 {
			t.Fatalf("GetByID = %+v, %+v", got, err)
		}
		if gotOther, err := store.GetByID(ctx, otherTenant.ID); err != nil || gotOther.Scope.TenantID != tenantB.TenantID {
			t.Errorf("global GetByID other tenant = %+v, %+v", gotOther, err)
		}
		for _, badID := range []string{"", "not-a-uuid", pgActor(9999)} {
			if _, err := store.GetByID(ctx, badID); err == nil || err.Code != CodeNotFound || err.Status != http.StatusNotFound {
				t.Errorf("GetByID(%q) = %+v, want 404 NOT_FOUND", badID, err)
			}
		}

		// List filters and ordering.
		all, err := store.List(ctx, tenant.TenantID, nil, "", nil)
		if err != nil || len(all) != 4 {
			t.Fatalf("tenant list = %d, %+v, want 4", len(all), err)
		}
		for _, rec := range all {
			if rec.Scope.TenantID != tenant.TenantID {
				t.Errorf("tenant list leaked record: %+v", rec)
			}
		}
		scoped, err := store.List(ctx, tenant.TenantID, []Scope{proj}, "requirement", nil)
		if err != nil || len(scoped) != 2 || scoped[0].Version != 2 || scoped[1].Version != 1 {
			t.Fatalf("scoped list = %+v, %+v, want [v2, v1]", scoped, err)
		}
		bugList, err := store.List(ctx, tenant.TenantID, nil, "bug", nil)
		if err != nil || len(bugList) != 1 || bugList[0].ID != bug.ID {
			t.Fatalf("bug list = %+v, %+v", bugList, err)
		}
		activeList, err := store.List(ctx, tenant.TenantID, nil, "", []string{TemplateVersionActive})
		if err != nil || len(activeList) != 0 {
			t.Fatalf("active list = %+v, %+v, want empty", activeList, err)
		}
		otherList, err := store.List(ctx, tenantB.TenantID, nil, "", nil)
		if err != nil || len(otherList) != 1 || otherList[0].ID != otherTenant.ID {
			t.Fatalf("other tenant list = %+v, %+v", otherList, err)
		}

		// Draft update persists and increments rev; stale, wrong-tenant, and
		// immutable updates fail with the expected errors.
		updatedCfg := validTemplateConfig(t)
		updatedCfg.Fields[0].Default = float64(8)
		updated, err := store.UpdateConfig(ctx, tenant.TenantID, created.ID, 1, "Renamed requirement", updatedCfg, actor2, now.Add(time.Minute))
		if err != nil {
			t.Fatalf("UpdateConfig error: %+v", err)
		}
		if updated.Rev != 2 || updated.Name != "Renamed requirement" || updated.UpdatedBy != actor2 || !updated.UpdatedAt.Equal(now.Add(time.Minute)) {
			t.Errorf("updated = %+v", updated)
		}
		if updated.Fields[0].Default != float64(8) {
			t.Errorf("updated config field default = %#v, want 8", updated.Fields[0].Default)
		}
		reloaded, err := store.GetByID(ctx, created.ID)
		if err != nil || reloaded.Rev != 2 || reloaded.Name != "Renamed requirement" || reloaded.Fields[0].Default != float64(8) {
			t.Errorf("reloaded after update = %+v, %+v", reloaded, err)
		}
		if _, err := store.UpdateConfig(ctx, tenant.TenantID, created.ID, 1, "Stale", cfg, actor, now); err == nil || err.Code != CodeRevConflict || err.Status != http.StatusConflict {
			t.Errorf("stale UpdateConfig = %+v, want 409 REV_CONFLICT", err)
		}
		if _, err := store.UpdateConfig(ctx, tenantB.TenantID, created.ID, 2, "Wrong tenant", cfg, actor, now); err == nil || err.Code != CodeNotFound {
			t.Errorf("cross-tenant UpdateConfig = %+v, want 404 NOT_FOUND", err)
		}
		if _, err := store.UpdateConfig(ctx, tenant.TenantID, pgActor(9998), 1, "Missing", cfg, actor, now); err == nil || err.Code != CodeNotFound {
			t.Errorf("missing UpdateConfig = %+v, want 404 NOT_FOUND", err)
		}

		// Draft archive.
		if _, err := store.Create(ctx, newRecord(proj, "requirement", "Project requirement v3"), actor, now); err != nil {
			t.Fatalf("create v3 error: %+v", err)
		}
		// created.ID is v1; archive v3 via List lookup.
		versions, err := store.List(ctx, tenant.TenantID, []Scope{proj}, "requirement", []string{TemplateVersionDraft})
		if err != nil || len(versions) != 3 {
			t.Fatalf("draft versions = %d, %+v, want 3", len(versions), err)
		}
		var v3 TemplateRecord
		for _, rec := range versions {
			if rec.Version == 3 {
				v3 = rec
			}
		}
		if v3.ID == "" {
			t.Fatal("version 3 not found")
		}
		archived, err := store.UpdateState(ctx, tenant.TenantID, v3.ID, v3.Rev, TemplateVersionDraft, TemplateVersionArchived, actor2, now.Add(2*time.Minute))
		if err != nil || archived.State != TemplateVersionArchived || archived.Rev != 2 || archived.UpdatedBy != actor2 {
			t.Fatalf("archive = %+v, %+v", archived, err)
		}
		if _, err := store.UpdateState(ctx, tenant.TenantID, v3.ID, 2, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeInvalidEdge {
			t.Errorf("activate archived = %+v, want INVALID_EDGE", err)
		}

		// Activate v1 and reject later edits or re-activation.
		active, err := store.UpdateState(ctx, tenant.TenantID, created.ID, 2, TemplateVersionDraft, TemplateVersionActive, actor2, now.Add(3*time.Minute))
		if err != nil || active.State != TemplateVersionActive || active.Rev != 3 {
			t.Fatalf("activate v1 = %+v, %+v", active, err)
		}
		if _, err := store.UpdateConfig(ctx, tenant.TenantID, created.ID, 3, "Late edit", cfg, actor, now); err == nil || err.Code != CodeInvalidEdge || err.Status != http.StatusUnprocessableEntity {
			t.Errorf("active UpdateConfig = %+v, want 422 INVALID_EDGE", err)
		}
		if _, err := store.UpdateState(ctx, tenant.TenantID, created.ID, 3, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeInvalidEdge {
			t.Errorf("re-activate active = %+v, want INVALID_EDGE", err)
		}
		// v2 is still draft rev 1; stale rev produces rev conflict.
		if _, err := store.UpdateState(ctx, tenant.TenantID, second.ID, 5, TemplateVersionDraft, TemplateVersionActive, actor, now); err == nil || err.Code != CodeRevConflict {
			t.Errorf("stale activate = %+v, want REV_CONFLICT", err)
		}
		activeList, err = store.List(ctx, tenant.TenantID, nil, "", []string{TemplateVersionActive})
		if err != nil || len(activeList) != 1 || activeList[0].ID != created.ID {
			t.Errorf("active list after lifecycle = %+v, %+v", activeList, err)
		}
	})

	t.Run("effective resolution and shadowing", func(t *testing.T) {
		tenantA := pgTemplateScope(ScopeKindTenant, 3, 0, 0)
		tenantB := pgTemplateScope(ScopeKindTenant, 4, 0, 0)
		ws1 := pgTemplateScope(ScopeKindWorkspace, 3, 30, 0)
		ws2 := pgTemplateScope(ScopeKindWorkspace, 3, 31, 0)
		proj1 := pgTemplateScope(ScopeKindProject, 3, 30, 40)
		proj2 := pgTemplateScope(ScopeKindProject, 3, 30, 41)
		projB := pgTemplateScope(ScopeKindProject, 4, 32, 42)
		cfg := validTemplateConfig(t)

		create := func(scope Scope, typ, name string) TemplateRecord {
			rec := TemplateRecord{Scope: scope, Type: typ, Name: name}
			rec.ApplyTemplateConfig(cfg)
			out, err := store.Create(ctx, rec, actor, now)
			if err != nil {
				t.Fatalf("Create(%s %s %s): %+v", scope.Kind, typ, name, err)
			}
			return out
		}
		activate := func(rec TemplateRecord) TemplateRecord {
			out, err := store.UpdateState(ctx, rec.Scope.TenantID, rec.ID, rec.Rev, TemplateVersionDraft, TemplateVersionActive, actor, now)
			if err != nil {
				t.Fatalf("activate %s: %+v", rec.ID, err)
			}
			return out
		}
		createActive := func(scope Scope, typ, name string) TemplateRecord {
			return activate(create(scope, typ, name))
		}

		createActive(tenantA, "requirement", "Tenant req v1")
		tenantReq2 := createActive(tenantA, "requirement", "Tenant req v2")
		tenantBug := createActive(tenantA, "bug", "Tenant bug v1")
		create(tenantA, "epic", "Tenant epic draft")
		ws1Req := createActive(ws1, "requirement", "WS1 req v1")
		ws2Req := createActive(ws2, "requirement", "WS2 req v1")
		proj1Req := createActive(proj1, "requirement", "Proj1 req v1")
		create(proj1, "requirement", "Proj1 req v2 draft")
		proj1Bug := create(proj1, "bug", "Proj1 bug archived")
		if _, err := store.UpdateState(ctx, proj1.TenantID, proj1Bug.ID, proj1Bug.Rev, TemplateVersionDraft, TemplateVersionArchived, actor, now); err != nil {
			t.Fatalf("archive proj1 bug: %+v", err)
		}
		tenantBReq := createActive(tenantB, "requirement", "Tenant B req v1")

		resolve := func(scope Scope) []EffectiveTemplate {
			records, err := store.List(ctx, scope.TenantID, ScopeChain(scope), "", []string{TemplateVersionActive})
			if err != nil {
				t.Fatalf("List(%v): %+v", scope, err)
			}
			return ResolveEffectiveTemplates(scope, records)
		}

		proj1Resolved := resolve(proj1)
		if len(proj1Resolved) != 2 || proj1Resolved[0].Template.Type != "bug" || proj1Resolved[1].Template.Type != "requirement" {
			t.Fatalf("proj1 resolved = %+v", proj1Resolved)
		}
		if proj1Resolved[0].Template.ID != tenantBug.ID || !proj1Resolved[0].Inherited || len(proj1Resolved[0].Shadowed) != 0 {
			t.Errorf("proj1 bug effective = %+v", proj1Resolved[0])
		}
		proj1ReqEff := proj1Resolved[1]
		if proj1ReqEff.Template.ID != proj1Req.ID || proj1ReqEff.Inherited || proj1ReqEff.SourceScope != proj1 {
			t.Errorf("proj1 requirement effective = %+v", proj1ReqEff)
		}
		if len(proj1ReqEff.Shadowed) != 2 ||
			proj1ReqEff.Shadowed[0].Scope != ws1 || proj1ReqEff.Shadowed[0].Version != 1 ||
			proj1ReqEff.Shadowed[1].Scope != tenantA || proj1ReqEff.Shadowed[1].TemplateID != tenantReq2.ID {
			t.Errorf("proj1 requirement shadowed = %+v", proj1ReqEff.Shadowed)
		}

		proj2Resolved := resolve(proj2)
		proj2ReqEff := proj2Resolved[1]
		if proj2ReqEff.Template.ID != ws1Req.ID || !proj2ReqEff.Inherited || proj2ReqEff.SourceScope != ws1 {
			t.Errorf("proj2 requirement effective = %+v", proj2ReqEff)
		}
		if len(proj2ReqEff.Shadowed) != 1 || proj2ReqEff.Shadowed[0].Scope != tenantA || proj2ReqEff.Shadowed[0].Version != 2 {
			t.Errorf("proj2 requirement shadowed = %+v", proj2ReqEff.Shadowed)
		}

		ws1Resolved := resolve(ws1)
		if ws1Resolved[1].Template.ID != ws1Req.ID || ws1Resolved[1].Inherited ||
			len(ws1Resolved[1].Shadowed) != 1 || ws1Resolved[1].Shadowed[0].Version != 2 {
			t.Errorf("ws1 requirement effective = %+v", ws1Resolved[1])
		}
		ws2Resolved := resolve(ws2)
		if ws2Resolved[1].Template.ID != ws2Req.ID || ws2Resolved[1].Inherited {
			t.Errorf("ws2 requirement effective = %+v", ws2Resolved[1])
		}
		tenantResolved := resolve(tenantA)
		if len(tenantResolved) != 2 || tenantResolved[1].Template.ID != tenantReq2.ID || len(tenantResolved[1].Shadowed) != 0 {
			t.Errorf("tenant requirement effective = %+v", tenantResolved)
		}
		otherResolved := resolve(projB)
		if len(otherResolved) != 1 || otherResolved[0].Template.ID != tenantBReq.ID || !otherResolved[0].Inherited {
			t.Errorf("projB effective = %+v", otherResolved)
		}

		// Version filters on the exact project scope.
		drafts, err := store.List(ctx, tenantA.TenantID, []Scope{proj1}, "requirement", []string{TemplateVersionDraft})
		if err != nil || len(drafts) != 1 || drafts[0].Version != 2 {
			t.Errorf("proj1 draft versions = %+v, %+v", drafts, err)
		}
		archivedBug, err := store.List(ctx, tenantA.TenantID, []Scope{proj1}, "bug", []string{TemplateVersionArchived})
		if err != nil || len(archivedBug) != 1 || archivedBug[0].ID != proj1Bug.ID {
			t.Errorf("proj1 archived bug versions = %+v, %+v", archivedBug, err)
		}
	})

	t.Run("concurrent version allocation", func(t *testing.T) {
		proj := pgTemplateScope(ScopeKindProject, 5, 50, 60)
		base := TemplateRecord{Scope: proj, Type: "requirement", Name: "Concurrent base"}
		base.ApplyTemplateConfig(validTemplateConfig(t))
		const workers = 4
		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan string, workers)
		results := make(chan TemplateRecord, workers)
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				rec := cloneTemplateRecord(base)
				rec.Name = fmt.Sprintf("Concurrent %d", i)
				out, err := store.Create(ctx, rec, actor, now)
				if err != nil {
					errs <- fmt.Sprintf("worker %d: %+v", i, err)
					return
				}
				results <- out
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)
		close(results)
		for msg := range errs {
			t.Errorf("concurrent Create failed: %s", msg)
		}
		versions := make([]int64, 0, workers)
		seenIDs := map[string]bool{}
		for rec := range results {
			if seenIDs[rec.ID] {
				t.Errorf("duplicate template id %s", rec.ID)
			}
			seenIDs[rec.ID] = true
			versions = append(versions, rec.Version)
		}
		if len(versions) != workers {
			t.Fatalf("concurrent created %d records, want %d", len(versions), workers)
		}
		sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
		for i, v := range versions {
			if v != int64(i+1) {
				t.Errorf("versions = %v, want 1..%d", versions, workers)
				break
			}
		}
		stored, err := store.List(ctx, proj.TenantID, []Scope{proj}, "requirement", nil)
		if err != nil || len(stored) != workers {
			t.Errorf("stored concurrent templates = %d, %+v, want %d", len(stored), err, workers)
		}
	})

	t.Run("HTTP contract with PostgreSQL persistence", func(t *testing.T) {
		tenantA := pgTemplateScope(ScopeKindTenant, 6, 0, 0)
		ws := pgTemplateScope(ScopeKindWorkspace, 6, 70, 0)
		proj1 := pgTemplateScope(ScopeKindProject, 6, 70, 80)
		proj2 := pgTemplateScope(ScopeKindProject, 6, 70, 81)
		adminA := pgActor(600)
		leadA := pgActor(601)
		memberA := pgActor(602)
		guestA := pgActor(603)

		dir := NewMemoryDirectory()
		dir.AddTenant(TenantRecord{ID: tenantA.TenantID})
		dir.AddMembership(MembershipRecord{TenantID: tenantA.TenantID, UserID: adminA, Role: "admin"})
		dir.AddMembership(MembershipRecord{TenantID: tenantA.TenantID, UserID: leadA, Role: "member"})
		dir.AddMembership(MembershipRecord{TenantID: tenantA.TenantID, UserID: memberA, Role: "member"})
		dir.AddMembership(MembershipRecord{TenantID: tenantA.TenantID, UserID: guestA, Role: "guest"})
		for _, u := range []string{adminA, leadA, memberA, guestA} {
			dir.AddUserEpoch(u, 1)
		}
		dir.AddWorkspace(WorkspaceRecord{ID: ws.WorkspaceID, TenantID: tenantA.TenantID})
		dir.AddWorkspaceMember(ws.WorkspaceID, adminA, "owner")
		dir.AddWorkspaceMember(ws.WorkspaceID, leadA, "member")
		dir.AddWorkspaceMember(ws.WorkspaceID, memberA, "member")
		dir.AddWorkspaceMember(ws.WorkspaceID, guestA, "guest")
		for _, p := range []Scope{proj1, proj2} {
			dir.AddProject(ProjectRecord{ID: p.ProjectID, WorkspaceID: ws.WorkspaceID, TenantID: tenantA.TenantID, Visibility: "members", LeadUserID: leadA})
			for _, u := range []string{adminA, leadA, memberA, guestA} {
				dir.AddProjectMember(p.ProjectID, u)
			}
		}

		router := chi.NewRouter()
		rt := Mount(router, Deps{
			Directory:   dir,
			Policies:    NewMemoryPolicyStore(),
			Idempotency: NewMemoryIdempotencyStore(),
			Audit:       NewMemoryAuditSink(),
		})
		svc := RegisterTemplateRoutes(rt, store)
		svc.Now = func() time.Time { return now.Add(10 * time.Minute) }

		do := func(method, path, user, body string, headers map[string]string) *httptest.ResponseRecorder {
			var req *http.Request
			if body == "" {
				req = httptest.NewRequest(method, path, nil)
			} else {
				req = httptest.NewRequest(method, path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
			}
			req = req.WithContext(middleware.WithPrincipal(req.Context(), *humanP(user)))
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}
		createBody := func(scope Scope, typ, name string, cfg TemplateConfig) string {
			return jsonBody(map[string]any{
				"scope": scope, "type": typ, "name": name,
				"fields": cfg.Fields, "states": cfg.States, "edges": cfg.Edges,
				"gates": cfg.Gates, "acceptances": cfg.Acceptances,
			})
		}
		cfg := validTemplateConfig(t)

		// Tenant and workspace active templates are inherited by projects.
		for i, tc := range []struct {
			scope Scope
			name  string
			typ   string
		}{
			{tenantA, "Tenant requirement", "requirement"},
			{ws, "Workspace requirement", "requirement"},
		} {
			rec := do(http.MethodPost, APIPrefix+"/templates", adminA, createBody(tc.scope, tc.typ, tc.name, cfg),
				map[string]string{HeaderIdempotencyKey: fmt.Sprintf("pg-http-create-%d", i)})
			created := templateData(t, decodeSuccess(t, rec, http.StatusCreated))
			id := created["id"].(string)
			rec = do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", adminA, "",
				map[string]string{HeaderIdempotencyKey: fmt.Sprintf("pg-http-activate-%d", i), HeaderIfMatch: "1"})
			decodeSuccess(t, rec, http.StatusOK)
		}

		// Project1 lifecycle through HTTP persists to PostgreSQL.
		rec := do(http.MethodPost, APIPrefix+"/templates", leadA, createBody(proj1, "requirement", "Project1 requirement", cfg),
			map[string]string{HeaderIdempotencyKey: "pg-http-create-project"})
		createdEnvelope := decodeSuccess(t, rec, http.StatusCreated)
		if got := strings.Join(templateActions(t, createdEnvelope), ","); got != "update,activate,archive" {
			t.Errorf("project1 draft create allowed_actions = [%s]", got)
		}
		created := templateData(t, createdEnvelope)
		id := created["id"].(string)
		rec = do(http.MethodGet, APIPrefix+"/templates/"+id, guestA, "", nil)
		if got := templateActions(t, decodeSuccess(t, rec, http.StatusOK)); len(got) != 0 {
			t.Errorf("guest draft GET allowed_actions = %v, want empty", got)
		}
		rec = do(http.MethodGet, APIPrefix+"/templates/"+id, leadA, "", nil)
		if got := strings.Join(templateActions(t, decodeSuccess(t, rec, http.StatusOK)), ","); got != "update,activate,archive" {
			t.Errorf("lead draft GET allowed_actions = [%s]", got)
		}
		var storedState, storedName string
		var storedRev int64
		if err := pool.QueryRow(ctx, `SELECT state, name, rev FROM collab.template WHERE id = $1::uuid`, id).Scan(&storedState, &storedName, &storedRev); err != nil {
			t.Fatalf("query inserted template row: %v", err)
		}
		if storedState != TemplateVersionDraft || storedName != "Project1 requirement" || storedRev != 1 {
			t.Errorf("inserted row = %s/%s/rev%d", storedState, storedName, storedRev)
		}

		rec = do(http.MethodPatch, APIPrefix+"/templates/"+id, leadA, `{"name":"Project1 requirement updated"}`,
			map[string]string{HeaderIdempotencyKey: "pg-http-patch-project", HeaderIfMatch: "1"})
		patched := templateData(t, decodeSuccess(t, rec, http.StatusOK))
		if patched["rev"] != float64(2) || patched["name"] != "Project1 requirement updated" {
			t.Errorf("patched = %#v", patched)
		}
		if err := pool.QueryRow(ctx, `SELECT name, rev FROM collab.template WHERE id = $1::uuid`, id).Scan(&storedName, &storedRev); err != nil {
			t.Fatalf("query updated template row: %v", err)
		}
		if storedName != "Project1 requirement updated" || storedRev != 2 {
			t.Errorf("updated row = %s/rev%d", storedName, storedRev)
		}

		rec = do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", leadA, "",
			map[string]string{HeaderIdempotencyKey: "pg-http-activate-project", HeaderIfMatch: "2"})
		activatedEnvelope := decodeSuccess(t, rec, http.StatusOK)
		if got := strings.Join(templateActions(t, activatedEnvelope), ","); got != "archive" {
			t.Errorf("activated allowed_actions = [%s], want [archive]", got)
		}
		activated := templateData(t, activatedEnvelope)
		if activated["state"] != TemplateVersionActive || activated["rev"] != float64(3) {
			t.Errorf("activated = %#v", activated)
		}
		rec = do(http.MethodGet, APIPrefix+"/templates/"+id, guestA, "", nil)
		if got := templateActions(t, decodeSuccess(t, rec, http.StatusOK)); len(got) != 0 {
			t.Errorf("guest active GET allowed_actions = %v, want empty", got)
		}
		if err := pool.QueryRow(ctx, `SELECT state, rev FROM collab.template WHERE id = $1::uuid`, id).Scan(&storedState, &storedRev); err != nil {
			t.Fatalf("query activated template row: %v", err)
		}
		if storedState != TemplateVersionActive || storedRev != 3 {
			t.Errorf("activated row = %s/rev%d", storedState, storedRev)
		}
		// Active version rejects PATCH at the public guard/handler.
		rec = do(http.MethodPatch, APIPrefix+"/templates/"+id, leadA, `{"name":"Illegal"}`,
			map[string]string{HeaderIdempotencyKey: "pg-http-patch-active", HeaderIfMatch: "3"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

		// Effective list via HTTP+PostgreSQL: project1 override wins and shadows
		// workspace and tenant; sibling project2 inherits workspace override.
		queryScope := func(scope Scope) string {
			q := fmt.Sprintf("scope_kind=%s&tenant_id=%s", scope.Kind, scope.TenantID)
			if scope.WorkspaceID != "" {
				q += "&workspace_id=" + scope.WorkspaceID
			}
			if scope.ProjectID != "" {
				q += "&project_id=" + scope.ProjectID
			}
			return q
		}
		rec = do(http.MethodGet, APIPrefix+"/templates?"+queryScope(proj1), guestA, "", nil)
		body := decodeSuccess(t, rec, http.StatusOK)
		items := body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("project1 effective items = %#v", items)
		}
		projEff := items[0].(map[string]any)
		if projEff["id"] != id || projEff["inherited"] != false || len(projEff["shadowed"].([]any)) != 2 {
			t.Errorf("project1 effective = %#v", projEff)
		}
		rec = do(http.MethodGet, APIPrefix+"/templates?"+queryScope(proj2), guestA, "", nil)
		body = decodeSuccess(t, rec, http.StatusOK)
		items = body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("project2 effective items = %#v", items)
		}
		proj2Eff := items[0].(map[string]any)
		if proj2Eff["inherited"] != true || proj2Eff["source_scope"].(map[string]any)["kind"] != "workspace" || len(proj2Eff["shadowed"].([]any)) != 1 {
			t.Errorf("project2 effective = %#v", proj2Eff)
		}
		// Member cannot override; rejected without a new row.
		rec = do(http.MethodPost, APIPrefix+"/templates", memberA, createBody(proj2, "requirement", "Member override", cfg),
			map[string]string{HeaderIdempotencyKey: "pg-http-denied-project"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		var rowCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.template WHERE tenant_id = $1::uuid`, tenantA.TenantID).Scan(&rowCount); err != nil {
			t.Fatalf("count template rows: %v", err)
		}
		if rowCount != 3 {
			t.Errorf("tenant template row count = %d, want 3", rowCount)
		}

		// Active archive through HTTP persists active -> archived and effective
		// resolution falls back to the inherited workspace version.
		rec = do(http.MethodGet, APIPrefix+"/templates/"+id, leadA, "", nil)
		if got := strings.Join(templateActions(t, decodeSuccess(t, rec, http.StatusOK)), ","); got != "archive" {
			t.Errorf("lead active GET allowed_actions = [%s], want [archive]", got)
		}
		rec = do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", leadA, "",
			map[string]string{HeaderIdempotencyKey: "pg-http-archive-active", HeaderIfMatch: "3"})
		archivedEnvelope := decodeSuccess(t, rec, http.StatusOK)
		if got := templateActions(t, archivedEnvelope); len(got) != 0 {
			t.Errorf("archived allowed_actions = %v, want empty", got)
		}
		archivedData := templateData(t, archivedEnvelope)
		if archivedData["state"] != TemplateVersionArchived || archivedData["rev"] != float64(4) {
			t.Errorf("archived active = %#v", archivedData)
		}
		if err := pool.QueryRow(ctx, `SELECT state, rev FROM collab.template WHERE id = $1::uuid`, id).Scan(&storedState, &storedRev); err != nil {
			t.Fatalf("query archived template row: %v", err)
		}
		if storedState != TemplateVersionArchived || storedRev != 4 {
			t.Errorf("archived row = %s/rev%d", storedState, storedRev)
		}
		rec = do(http.MethodGet, APIPrefix+"/templates?"+queryScope(proj1), guestA, "", nil)
		body = decodeSuccess(t, rec, http.StatusOK)
		items = body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("project1 effective after archive items = %#v", items)
		}
		fallbackEff := items[0].(map[string]any)
		if fallbackEff["id"] == id || fallbackEff["inherited"] != true ||
			fallbackEff["source_scope"].(map[string]any)["kind"] != "workspace" ||
			len(fallbackEff["shadowed"].([]any)) != 1 {
			t.Errorf("project1 fallback after archive = %#v", fallbackEff)
		}
	})
}
