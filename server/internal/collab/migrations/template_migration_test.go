package migrations

import (
	"regexp"
	"strings"
	"testing"
)

func TestV01TemplateMigrationStaticRules(t *testing.T) {
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	byVersion := map[string]Migration{}
	for _, m := range plan {
		byVersion[m.Version] = m
	}
	tableMigration, ok := byVersion["v01.0025_template_config"]
	if !ok {
		t.Fatal("v01.0025_template_config missing from embedded plan")
	}
	if tableMigration.ConcurrentIndex != nil {
		t.Errorf("v01.0025_template_config must be a transactional table migration, got concurrent spec %+v", tableMigration.ConcurrentIndex)
	}
	up := tableMigration.UpSQL
	compact := regexp.MustCompile(`\s+`).ReplaceAllString(up, " ")
	for _, fragment := range []string{
		"CREATE TABLE collab.template (",
		"id UUID NOT NULL DEFAULT gen_random_uuid()",
		"tenant_id UUID NOT NULL",
		"scope_kind TEXT NOT NULL",
		"workspace_id UUID",
		"project_id UUID",
		"scope_key UUID NOT NULL",
		"rev BIGINT NOT NULL DEFAULT 1",
		"created_by UUID NOT NULL",
		"updated_by UUID NOT NULL",
		"created_at TIMESTAMPTZ NOT NULL DEFAULT now()",
		"updated_at TIMESTAMPTZ NOT NULL DEFAULT now()",
		"type TEXT NOT NULL",
		"name TEXT NOT NULL",
		"version BIGINT NOT NULL",
		"state TEXT NOT NULL DEFAULT 'draft'",
		"fields_json JSONB NOT NULL DEFAULT '[]'::jsonb",
		"states_json JSONB NOT NULL DEFAULT '[]'::jsonb",
		"edges_json JSONB NOT NULL DEFAULT '[]'::jsonb",
		"gates_json JSONB NOT NULL DEFAULT '[]'::jsonb",
		"acceptances_json JSONB NOT NULL DEFAULT '[]'::jsonb",
		"CONSTRAINT template_pkey PRIMARY KEY (id)",
		"CONSTRAINT template_tenant_id_id_key UNIQUE (tenant_id, id)",
		"CONSTRAINT template_scope_check CHECK (",
		"CONSTRAINT template_rev_check CHECK (rev >= 1)",
		"CONSTRAINT template_version_positive_check CHECK (version >= 1)",
		"CONSTRAINT template_state_check CHECK (state IN ('draft', 'active', 'archived'))",
		"CONSTRAINT template_type_format_check CHECK (type ~ '^[a-z][a-z0-9_-]{0,63}$')",
		"CONSTRAINT template_name_non_empty_check CHECK (btrim(name) <> '')",
		"CONSTRAINT template_type_version_unique UNIQUE (tenant_id, scope_kind, scope_key, type, version)",
		"CONSTRAINT template_config_arrays_check CHECK (",
		"jsonb_typeof(fields_json) = 'array'",
		"jsonb_typeof(states_json) = 'array'",
		"jsonb_typeof(edges_json) = 'array'",
		"jsonb_typeof(gates_json) = 'array'",
		"jsonb_typeof(acceptances_json) = 'array'",
	} {
		if !strings.Contains(compact, fragment) {
			t.Errorf("template up migration missing %q", fragment)
		}
	}
	upper := strings.ToUpper(compact)
	for _, forbidden := range []string{"FOREIGN KEY", "REFERENCES", "ON DELETE CASCADE", "ON UPDATE CASCADE"} {
		if strings.Contains(upper, forbidden) {
			t.Errorf("template up migration must not contain %s", forbidden)
		}
	}
	if strings.Contains(upper, "IF NOT EXISTS") || strings.Contains(upper, "OR REPLACE") {
		t.Error("template table migration must use strict DDL without IF NOT EXISTS or OR REPLACE")
	}
	if strings.TrimSpace(tableMigration.DownSQL) != "DROP TABLE collab.template;" {
		t.Errorf("template down migration = %q, want strict DROP TABLE collab.template;", strings.TrimSpace(tableMigration.DownSQL))
	}

	indexMigration, ok := byVersion["v01.0026_template_scope_list_idx"]
	if !ok {
		t.Fatal("v01.0026_template_scope_list_idx missing from embedded plan")
	}
	if indexMigration.ConcurrentIndex == nil {
		t.Fatal("v01.0026_template_scope_list_idx missing concurrent index metadata")
	}
	spec := indexMigration.ConcurrentIndex
	if spec.Schema != SchemaName || spec.Table != "template" || spec.Name != "template_scope_list_idx" {
		t.Errorf("template index spec = %+v", spec)
	}
	if !strings.Contains(indexMigration.UpSQL, "CREATE INDEX CONCURRENTLY template_scope_list_idx") ||
		!strings.Contains(indexMigration.UpSQL, "ON collab.template (tenant_id, scope_kind, scope_key, state, updated_at DESC, id)") {
		t.Errorf("template index up SQL = %q", indexMigration.UpSQL)
	}
	if strings.TrimSpace(indexMigration.DownSQL) != "DROP INDEX CONCURRENTLY IF EXISTS collab.template_scope_list_idx;" {
		t.Errorf("template index down SQL = %q", indexMigration.DownSQL)
	}
}
