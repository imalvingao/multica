package collabv1

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type pgQueryFixture struct {
	pool     *pgxpool.Pool
	ctx      context.Context
	tenantID string
	wsID     string
	projID   string
	actorID  string
	reqID    string
	baseID   string
}

func newPGQueryFixture(t *testing.T) *pgQueryFixture {
	t.Helper()
	pool, ctx := newTemplateIntegrationPool(t)
	f := &pgQueryFixture{
		pool: pool, ctx: ctx,
		tenantID: uuid.NewString(), wsID: uuid.NewString(), projID: uuid.NewString(),
		actorID: uuid.NewString(), reqID: uuid.NewString(), baseID: uuid.NewString(),
	}
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'draft')`,
		f.reqID, f.tenantID, f.wsID, f.projID, f.actorID, now, uuid.NewString(), "Audit Export Requirement"); err != nil {
		t.Fatalf("seed requirement: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'draft')`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, uuid.NewString(), "100% rollout"); err != nil {
		t.Fatalf("seed wildcard requirement: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'draft')`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, uuid.NewString(), "100 percent"); err != nil {
		t.Fatalf("seed plain percent requirement: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, 908172, 'confirmed', $8::text, jsonb_build_object('title', $8::text), 'Release baseline target', '{}'::jsonb, '[]'::jsonb, $5::uuid, $6::timestamptz)`,
		f.baseID, f.tenantID, f.wsID, f.projID, f.actorID, now, f.reqID, "Baseline one"); err != nil {
		t.Fatalf("seed baseline: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.change_req (tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, from_id, kind, reason, delta, impact, state)
		VALUES ($1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, 1, $4::uuid, $4::uuid, $5::timestamptz, $5::timestamptz, $6::uuid, $7::uuid, 'standard', $8::text, '{}'::jsonb, '{}'::jsonb, 'draft')`,
		f.tenantID, f.wsID, f.projID, f.actorID, now, f.reqID, f.baseID, "Customer timeline change"); err != nil {
		t.Fatalf("seed change: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.epic (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, code, title, state, baseline_id, requirement_id, owner_id, followers_json, progress)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'EPIC-11', 'Checkout revamp', 'draft', $7::uuid, $8::uuid, $5::uuid, '[]'::jsonb, 0)`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, f.baseID, f.reqID); err != nil {
		t.Fatalf("seed epic: %v", err)
	}
	epicID := uuid.NewString()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.epic (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, code, title, state, baseline_id, requirement_id, owner_id, followers_json, progress)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'EPIC-12', 'Search revamp', 'draft', $7::uuid, $8::uuid, $5::uuid, '[]'::jsonb, 0)`,
		epicID, f.tenantID, f.wsID, f.projID, f.actorID, now, f.baseID, f.reqID); err != nil {
		t.Fatalf("seed epic2: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.solution (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, epic_id, type, no, tag, reason, file_id, active)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, 'tech', 'SOL-2', 'Cache layer', 'initial', NULL, false)`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, epicID); err != nil {
		t.Fatalf("seed solution: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.story (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, epic_id, type, title, description, state, owner_type, owner_id, followers_json, solution_refs_json, criteria_json, custom_json, state_linkage_json, baseline_id, progress, dispatch_assignee_type, dispatch_assignee_id, dispatch_stage, dispatched_by, dispatched_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, 'user_story', 'Export audit report', 'desc', 'draft', NULL, NULL, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '{}'::jsonb, '{}'::jsonb, NULL, 0, NULL, NULL, '', NULL, NULL)`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, epicID); err != nil {
		t.Fatalf("seed story: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.iteration (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, name, goal, start_at, end_at, state, source_version, sync_status, sync_event_id, synced_at, archived_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'Sprint Alpha', 'Ship search', $6::timestamptz, $7::timestamptz, 'plan', 1, 'pending', NULL, NULL, NULL)`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now, now.Add(21*24*time.Hour)); err != nil {
		t.Fatalf("seed iteration: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.release (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, number, name, kind, parent_id, main_branch, target_branch, must_merge, state, published_at, closed_at, merge_back_status, source_version, sync_status, sync_event_id, synced_at, archived_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'REL-2027.1', 'January Release', 'major', NULL, 'main', 'main', false, 'plan', NULL, NULL, 'pending', 1, 'pending', NULL, NULL, NULL)`,
		uuid.NewString(), f.tenantID, f.wsID, f.projID, f.actorID, now); err != nil {
		t.Fatalf("seed release: %v", err)
	}
	return f
}

func (f *pgQueryFixture) scope() Scope {
	return Scope{Kind: ScopeKindProject, TenantID: f.tenantID, WorkspaceID: f.wsID, ProjectID: f.projID}
}

func TestPGListQuerySearchParity(t *testing.T) {
	f := newPGQueryFixture(t)
	scope := f.scope()

	reqStore := NewPGRequirementStore(f.pool)
	reqs, err := reqStore.List(f.ctx, f.tenantID, scope, RequirementFilter{Q: "aUdIt"})
	if err != nil || len(reqs) != 1 || reqs[0].ID != f.reqID {
		t.Fatalf("PG requirement q title = %#v err=%v", reqs, err)
	}
	wild, err := reqStore.List(f.ctx, f.tenantID, scope, RequirementFilter{Q: "100%"})
	if err != nil || len(wild) != 1 || wild[0].Title != "100% rollout" {
		t.Fatalf("PG requirement literal %% = %#v err=%v", wild, err)
	}
	underscore, err := reqStore.List(f.ctx, f.tenantID, scope, RequirementFilter{Q: "_"})
	if err != nil || len(underscore) != 0 {
		t.Fatalf("PG requirement literal _ = %#v err=%v", underscore, err)
	}
	exact, err := reqStore.List(f.ctx, f.tenantID, scope, RequirementFilter{Q: strings.ToUpper(f.reqID)})
	if err != nil || len(exact) != 1 || exact[0].ID != f.reqID {
		t.Fatalf("PG requirement exact uuid = %#v err=%v", exact, err)
	}
	fragment, err := reqStore.List(f.ctx, f.tenantID, scope, RequirementFilter{Q: f.reqID[:13]})
	if err != nil || len(fragment) != 1 || fragment[0].ID != f.reqID {
		t.Fatalf("PG requirement id fragment = %#v err=%v", fragment, err)
	}

	epics, err := NewPGEpicStore(f.pool).List(f.ctx, f.tenantID, scope, EpicFilter{Q: "epic-12"})
	if err != nil || len(epics) != 1 || epics[0].Code != "EPIC-12" {
		t.Fatalf("PG epic q code = %#v err=%v", epics, err)
	}
	solutions, err := NewPGSolutionStoreWithTx(f.pool, nil).List(f.ctx, f.tenantID, scope, SolutionFilter{Q: "cache"})
	if err != nil || len(solutions) != 1 || solutions[0].No != "SOL-2" {
		t.Fatalf("PG solution q tag = %#v err=%v", solutions, err)
	}
	stories, err := NewPGStoryStore(f.pool).List(f.ctx, f.tenantID, scope, StoryFilter{Q: "AUDIT"})
	if err != nil || len(stories) != 1 || stories[0].Title != "Export audit report" {
		t.Fatalf("PG story q title = %#v err=%v", stories, err)
	}
	baselines, err := NewPGBaselineStore(f.pool).List(f.ctx, f.tenantID, scope, BaselineFilter{Q: "908172"})
	if err != nil || len(baselines) != 1 || baselines[0].ID != f.baseID {
		t.Fatalf("PG baseline q no = %#v err=%v", baselines, err)
	}
	changes, err := NewPGChangeStore(f.pool).List(f.ctx, f.tenantID, scope, ChangeFilter{Q: "TIMELINE"})
	if err != nil || len(changes) != 1 {
		t.Fatalf("PG change q reason = %#v err=%v", changes, err)
	}
	planning := NewPGPlanningStore(f.pool)
	tenantUUID := uuid.MustParse(f.tenantID)
	wsUUID := uuid.MustParse(f.wsID)
	projUUID := uuid.MustParse(f.projID)
	planningScope, scopeErr := shared.NewScope(shared.ScopeProject, tenantUUID, &wsUUID, &projUUID)
	if scopeErr != nil {
		t.Fatalf("shared scope: %v", scopeErr)
	}
	iters, err := planning.ListIterations(f.ctx, IterationFilter{TenantID: tenantUUID, Scope: planningScope, Q: "ALPHA"})
	if err != nil || len(iters) != 1 || iters[0].Name != "Sprint Alpha" {
		t.Fatalf("PG iteration q name = %#v err=%v", iters, err)
	}
	rels, err := planning.ListReleases(f.ctx, ReleaseFilter{TenantID: tenantUUID, Scope: planningScope, Q: "2027.1"})
	if err != nil || len(rels) != 1 || rels[0].Number != "REL-2027.1" {
		t.Fatalf("PG release q number = %#v err=%v", rels, err)
	}
}
