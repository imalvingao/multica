package migrations

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

var templateExtraColumns = []string{
	"type", "name", "version", "state",
	"fields_json", "states_json", "edges_json", "gates_json", "acceptances_json",
}

func templateExtraValues(typ, name string, version int64, state string) []any {
	return []any{
		typ, name, version, state,
		[]any{}, []any{}, []any{}, []any{}, []any{},
	}
}

func insertTemplateRow(ctx context.Context, pool *pgxpool.Pool, scope testScope, rev int64, typ, name string, version int64, state string) error {
	return insertCollabRow(ctx, pool, "template", scope, rev, templateExtraColumns,
		templateExtraValues(typ, name, version, state))
}

func TestV01TemplateSchemaConstraintsAndIncrements(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}

	tenant := uuid.New()
	workspace := uuid.New()
	project := uuid.New()
	tenantScope, _ := sharedTenantScope(tenant)
	workspaceScope, _ := sharedWorkspaceScope(tenant, workspace)
	projectScope, _ := sharedProjectScope(tenant, workspace, project)
	otherTenant := uuid.New()
	otherTenantScope, _ := sharedTenantScope(otherTenant)

	// Valid inserts across all scope shapes, types, and versions.
	for _, tc := range []struct {
		name  string
		scope testScope
		typ   string
		ver   int64
	}{
		{"tenant requirement v1", tenantScope.scope, "requirement", 1},
		{"workspace requirement v1", workspaceScope.scope, "requirement", 1},
		{"project requirement v1", projectScope.scope, "requirement", 1},
		{"tenant requirement v2", tenantScope.scope, "requirement", 2},
		{"tenant bug v2 same scope different type", tenantScope.scope, "bug", 2},
		{"other tenant requirement v1", otherTenantScope.scope, "requirement", 1},
	} {
		if err := insertTemplateRow(ctx, pool, tc.scope, 1, tc.typ, tc.name, tc.ver, "draft"); err != nil {
			t.Errorf("valid insert %s failed: %v", tc.name, err)
		}
	}

	// Unique version per (tenant, scope, type).
	err := insertTemplateRow(ctx, pool, tenantScope.scope, 1, "requirement", "duplicate version", 1, "draft")
	assertPgError(t, err, "23505", "template_type_version_unique")

	// Scope CHECK rejects malformed scope combinations.
	invalidScopes := []struct {
		name  string
		scope testScope
	}{
		{"tenant_with_workspace", testScope{Kind: "tenant", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: tenant}},
		{"tenant_with_project", testScope{Kind: "tenant", TenantID: tenant, ProjectID: &project, ScopeKey: tenant}},
		{"workspace_missing_workspace", testScope{Kind: "workspace", TenantID: tenant, ScopeKey: workspace}},
		{"workspace_with_project", testScope{Kind: "workspace", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: workspace}},
		{"project_missing_workspace", testScope{Kind: "project", TenantID: tenant, ProjectID: &project, ScopeKey: project}},
		{"project_missing_project", testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: workspace}},
		{"project_wrong_scope_key", testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: workspace}},
		{"unknown_scope_kind", testScope{Kind: "global", TenantID: tenant, ScopeKey: tenant}},
	}
	for i, invalid := range invalidScopes {
		err := insertTemplateRow(ctx, pool, invalid.scope, 1, "invalid_scope", "invalid scope", int64(100+i), "draft")
		assertPgError(t, err, "23514", "template_scope_check")
	}

	// rev, version, state, type, name, and config shape CHECK constraints.
	if err := insertTemplateRow(ctx, pool, tenantScope.scope, 0, "requirement", "rev zero", 50, "draft"); err == nil {
		t.Fatal("rev 0 unexpectedly inserted")
	} else {
		assertPgError(t, err, "23514", "template_rev_check")
	}
	if err := insertTemplateRow(ctx, pool, tenantScope.scope, 1, "requirement", "version zero", 0, "draft"); err == nil {
		t.Fatal("version 0 unexpectedly inserted")
	} else {
		assertPgError(t, err, "23514", "template_version_positive_check")
	}
	if err := insertTemplateRow(ctx, pool, tenantScope.scope, 1, "requirement", "bad state", 51, "pending"); err == nil {
		t.Fatal("invalid state unexpectedly inserted")
	} else {
		assertPgError(t, err, "23514", "template_state_check")
	}
	for i, typ := range []string{"Requirement", "1requirement", "req space", "req.dot", ""} {
		if err := insertTemplateRow(ctx, pool, tenantScope.scope, 1, typ, "bad type", int64(60+i), "draft"); err == nil {
			t.Errorf("invalid type %q unexpectedly inserted", typ)
		} else {
			assertPgError(t, err, "23514", "template_type_format_check")
		}
	}
	if err := insertTemplateRow(ctx, pool, tenantScope.scope, 1, "requirement", "   ", 70, "draft"); err == nil {
		t.Fatal("blank name unexpectedly inserted")
	} else {
		assertPgError(t, err, "23514", "template_name_non_empty_check")
	}

	for i, column := range []string{"fields_json", "states_json", "edges_json", "gates_json", "acceptances_json"} {
		extras := append([]string(nil), templateExtraColumns...)
		vals := templateExtraValues("requirement", "bad config", int64(80+i), "draft")
		for j, col := range extras {
			if col == column {
				vals[j] = map[string]any{"not": "an array"}
			}
		}
		err := insertCollabRow(ctx, pool, "template", tenantScope.scope, 1, extras, vals)
		assertPgError(t, err, "23514", "template_config_arrays_check")
	}

	// Defaults: state draft, arrays [], rev 1, generated id.
	var (
		defaultID     uuid.UUID
		defaultRev    int64
		defaultState  string
		defaultFields string
		defaultGates  string
	)
	actor := uuid.New()
	err = pool.QueryRow(ctx, `
		INSERT INTO collab.template (tenant_id, scope_kind, workspace_id, project_id, scope_key, created_by, updated_by, type, name, version)
		VALUES ($1, 'tenant', NULL, NULL, $1, $2, $2, 'requirement', 'Defaulted template', 90)
		RETURNING id, rev, state, jsonb_typeof(fields_json) || ':' || fields_json::text, jsonb_typeof(gates_json) || ':' || gates_json::text`,
		tenant, actor).Scan(&defaultID, &defaultRev, &defaultState, &defaultFields, &defaultGates)
	if err != nil {
		t.Fatalf("default value insert failed: %v", err)
	}
	if defaultID == uuid.Nil || defaultRev != 1 || defaultState != "draft" {
		t.Errorf("defaults id=%v rev=%d state=%q", defaultID, defaultRev, defaultState)
	}
	if defaultFields != "array:[]" || defaultGates != "array:[]" {
		t.Errorf("default jsonb columns = %q / %q, want array:[]", defaultFields, defaultGates)
	}

	// Roll back later increments first, then roll back only the index
	// increment and only the table increment, and re-apply each in isolation.
	res, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0026_template_scope_list_idx"})
	if err != nil {
		t.Fatalf("down to v01.0026 error = %v", err)
	}
	if len(res.RolledBack) != 2 ||
		res.RolledBack[0] != "v01.0028_event_source_stream_seq_unique" ||
		res.RolledBack[1] != "v01.0027_event_trace_id" {
		t.Fatalf("down to v01.0026 rolled back = %v", res.RolledBack)
	}
	res, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0025_template_config"})
	if err != nil {
		t.Fatalf("down to v01.0025 error = %v", err)
	}
	if len(res.RolledBack) != 1 || res.RolledBack[0] != "v01.0026_template_scope_list_idx" {
		t.Fatalf("down to v01.0025 rolled back = %v", res.RolledBack)
	}
	if !relationExists(t, ctx, pool, "collab.template", "r") {
		t.Error("collab.template should remain after rolling back only the index migration")
	}
	if relationExists(t, ctx, pool, "collab.template_scope_list_idx", "i") {
		t.Error("template_scope_list_idx should be dropped after down to v01.0025")
	}
	var keptRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.template`).Scan(&keptRows); err != nil || keptRows == 0 {
		t.Errorf("rows after index down = %d, %v; table data should be retained", keptRows, err)
	}
	res, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0024_notice_user_unread_idx"})
	if err != nil {
		t.Fatalf("down to v01.0024 error = %v", err)
	}
	if len(res.RolledBack) != 1 || res.RolledBack[0] != "v01.0025_template_config" {
		t.Fatalf("down to v01.0024 rolled back = %v", res.RolledBack)
	}
	if relationExists(t, ctx, pool, "collab.template", "r") {
		t.Error("collab.template should be dropped after rolling back v01.0025")
	}
	var appliedCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&appliedCount); err != nil || appliedCount != 24 {
		t.Errorf("applied ledger rows after down to v01.0024 = %d, %v; want 24", appliedCount, err)
	}
	res, err = Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0025_template_config"})
	if err != nil {
		t.Fatalf("up to v01.0025 error = %v", err)
	}
	if len(res.Applied) != 1 || res.Applied[0] != "v01.0025_template_config" {
		t.Fatalf("up to v01.0025 applied = %v", res.Applied)
	}
	if !relationExists(t, ctx, pool, "collab.template", "r") {
		t.Error("collab.template missing after up to v01.0025")
	}
	if relationExists(t, ctx, pool, "collab.template_scope_list_idx", "i") {
		t.Error("template_scope_list_idx should not exist before v01.0026")
	}
	res, err = Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0026_template_scope_list_idx"})
	if err != nil {
		t.Fatalf("up to v01.0026 error = %v", err)
	}
	if len(res.Applied) != 1 || res.Applied[0] != "v01.0026_template_scope_list_idx" {
		t.Fatalf("up to v01.0026 applied = %v", res.Applied)
	}
	res, err = Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("up to latest error = %v", err)
	}
	if len(res.Applied) != 2 ||
		res.Applied[0] != "v01.0027_event_trace_id" ||
		res.Applied[1] != "v01.0028_event_source_stream_seq_unique" {
		t.Fatalf("up to latest applied = %v", res.Applied)
	}
	var indexDef string
	if err := pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname = 'collab' AND tablename = 'template' AND indexname = 'template_scope_list_idx'`).Scan(&indexDef); err != nil {
		t.Fatalf("query template index definition: %v", err)
	}
	if !strings.Contains(indexDef, "ON collab.template") ||
		!strings.Contains(indexDef, "(tenant_id, scope_kind, scope_key, state, updated_at DESC, id)") {
		t.Errorf("template index definition = %q", indexDef)
	}
}

func relationExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, qualifiedName, relkind string) bool {
	t.Helper()
	var exists bool
	err := pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = 'collab' AND c.relname = $1 AND c.relkind = $2
		)`, strings.TrimPrefix(qualifiedName, "collab."), relkind).Scan(&exists)
	if err != nil {
		t.Fatalf("query relation existence for %s: %v", qualifiedName, err)
	}
	return exists
}
