package migrations

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestV01SplitMigrationStaticRules(t *testing.T) {
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	byVersion := map[string]Migration{}
	for _, m := range plan {
		byVersion[m.Version] = m
	}
	tableMigration, ok := byVersion["v01.0108_split_01"]
	if !ok {
		t.Fatal("v01.0108_split_01 missing from embedded plan")
	}
	if tableMigration.ConcurrentIndex != nil {
		t.Errorf("v01.0108_split_01 must be a transactional table migration, got concurrent spec %+v", tableMigration.ConcurrentIndex)
	}
	up := tableMigration.UpSQL
	compact := regexp.MustCompile(`\s+`).ReplaceAllString(up, " ")
	for _, fragment := range []string{
		"CREATE TABLE collab.split_batch (",
		"CREATE TABLE collab.split_node (",
		"CREATE TABLE collab.split_attempt (",
		"CREATE TABLE collab.split_receipt (",
		"CREATE TABLE collab.split_origin (",
		"CREATE TABLE collab.split_policy (",
		"CREATE TABLE collab.split_progress (",
		"CONSTRAINT split_batch_pkey PRIMARY KEY (id)",
		"CONSTRAINT split_batch_tenant_id_id_key UNIQUE (tenant_id, id)",
		"CONSTRAINT split_batch_scope_check CHECK (",
		"CONSTRAINT split_batch_source_kind_check CHECK (source_kind IN ('requirement', 'epic', 'story'))",
		"CONSTRAINT split_batch_status_check CHECK (status IN ('draft', 'generating', 'review', 'committed', 'failed'))",
		"CONSTRAINT split_batch_confirmed_pair_check CHECK ((confirmed_by IS NULL) = (confirmed_at IS NULL))",
		"CONSTRAINT split_batch_committed_check CHECK (",
		"include_children BOOLEAN NOT NULL DEFAULT false",
		"original_fields JSONB NOT NULL DEFAULT '{}'::jsonb",
		"diff JSONB NOT NULL DEFAULT '{}'::jsonb",
		"CONSTRAINT split_node_batch_local_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, local_id)",
		"CONSTRAINT split_node_parent_not_self_check CHECK (parent_local_id IS NULL OR parent_local_id <> local_id)",
		"CONSTRAINT split_node_kind_check CHECK (kind IN ('epic', 'story', 'issue', 'sub_issue'))",
		"CONSTRAINT split_node_origin_check CHECK (origin IN ('manual', 'agent'))",
		"CONSTRAINT split_attempt_batch_step_attempt_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, step, attempt)",
		"CONSTRAINT split_attempt_status_check CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled', 'superseded'))",
		"CONSTRAINT split_receipt_actor_operation_key_unique UNIQUE (tenant_id, scope_kind, scope_key, actor, operation, key)",
		"CONSTRAINT split_origin_parent_unique UNIQUE (tenant_id, scope_kind, scope_key, parent_kind, parent_id, baseline_id, kind, fingerprint)",
		"CONSTRAINT split_origin_batch_local_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, local_id)",
		"CONSTRAINT split_origin_parent_kind_check CHECK (parent_kind IN ('requirement', 'epic', 'story', 'issue'))",
		"CONSTRAINT split_policy_template_rev_unique UNIQUE (tenant_id, scope_kind, scope_key, template_id, rev)",
		"CONSTRAINT split_progress_target_unique UNIQUE (tenant_id, scope_kind, scope_key, kind, subject_id, baseline_id)",
		"CONSTRAINT split_progress_value_check CHECK (value IN ('', 'pending', 'draft', 'in_progress', 'active', 'blocked', 'done'))",
		"CREATE FUNCTION collab.validate_split_node_parent() RETURNS TRIGGER AS $$",
		"CREATE FUNCTION collab.split_node_guard() RETURNS TRIGGER AS $$",
		"CREATE FUNCTION collab.validate_split_batch_reference() RETURNS TRIGGER AS $$",
		"split_node ownership and scope are immutable",
		"has child nodes and cannot be deleted",
		"has child nodes and local_id cannot be changed",
		"CREATE TRIGGER split_node_parent_check",
		"CREATE TRIGGER split_node_guard",
		"CREATE TRIGGER split_attempt_batch_check",
		"CREATE TRIGGER split_receipt_batch_check",
		"CREATE TRIGGER split_origin_batch_check",
		"USING ERRCODE = '23503'",
		"USING ERRCODE = '23514'",
	} {
		if !strings.Contains(compact, fragment) {
			t.Errorf("split_01 up migration missing %q", fragment)
		}
	}
	upper := strings.ToUpper(regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(up, ""))
	for _, forbidden := range []string{"FOREIGN KEY", "REFERENCES", "ON DELETE CASCADE", "ON UPDATE CASCADE"} {
		if strings.Contains(upper, forbidden) {
			t.Errorf("split_01 up migration must not contain %s", forbidden)
		}
	}
	if strings.Contains(upper, "IF NOT EXISTS") || strings.Contains(upper, "OR REPLACE") {
		t.Error("split_01 table migration must use strict DDL without IF NOT EXISTS or OR REPLACE")
	}
	down := strings.TrimSpace(tableMigration.DownSQL)
	for _, forbidden := range []string{"IF EXISTS", "CASCADE", "OR REPLACE"} {
		if strings.Contains(strings.ToUpper(down), forbidden) {
			t.Errorf("split_01 down migration must be strict and not contain %s", forbidden)
		}
	}
	for _, want := range []string{
		"DROP TRIGGER split_node_guard ON collab.split_node;",
		"DROP TRIGGER split_node_parent_check ON collab.split_node;",
		"DROP TRIGGER split_attempt_batch_check ON collab.split_attempt;",
		"DROP TRIGGER split_receipt_batch_check ON collab.split_receipt;",
		"DROP TRIGGER split_origin_batch_check ON collab.split_origin;",
		"DROP FUNCTION collab.split_node_guard();",
		"DROP FUNCTION collab.validate_split_node_parent();",
		"DROP FUNCTION collab.validate_split_batch_reference();",
		"DROP TABLE collab.split_node;",
		"DROP TABLE collab.split_progress;",
		"DROP TABLE collab.split_origin;",
		"DROP TABLE collab.split_receipt;",
		"DROP TABLE collab.split_attempt;",
		"DROP TABLE collab.split_policy;",
		"DROP TABLE collab.split_batch;",
	} {
		if !strings.Contains(down, want) {
			t.Errorf("split_01 down migration missing %q", want)
		}
	}
	// Drop order: all triggers go before their functions, functions before
	// tables, and referencing tables go before their batch parent.
	order := []string{
		"DROP TRIGGER split_origin_batch_check",
		"DROP FUNCTION collab.validate_split_batch_reference()",
		"DROP TABLE collab.split_node;",
		"DROP TABLE collab.split_batch;",
	}
	last := -1
	for _, item := range order {
		idx := strings.Index(down, item)
		if idx <= last {
			t.Errorf("split_01 down migration order invalid around %q", item)
		}
		last = idx
	}

	d7m1, ok := byVersion["v01.0112_split_d7m1"]
	if !ok {
		t.Fatal("v01.0112_split_d7m1 missing from embedded plan")
	}
	if d7m1.ConcurrentIndex != nil {
		t.Errorf("v01.0112_split_d7m1 must be a transactional table migration, got concurrent spec %+v", d7m1.ConcurrentIndex)
	}
	d7Up := regexp.MustCompile(`\s+`).ReplaceAllString(d7m1.UpSQL, " ")
	for _, fragment := range []string{
		"ALTER TABLE collab.split_batch ADD COLUMN executor TEXT NOT NULL DEFAULT 'local'",
		"ADD COLUMN generation BIGINT NOT NULL DEFAULT 0",
		"CONSTRAINT split_batch_executor_check CHECK (executor IN ('local', 'external'))",
		"ADD COLUMN profile_id TEXT",
		"ADD COLUMN call_id UUID",
		"CONSTRAINT split_attempt_call_id_unique UNIQUE (call_id)",
		"CREATE TABLE collab.split_llm_config (",
		"CONSTRAINT split_llm_config_generation_check CHECK (",
	} {
		if !strings.Contains(d7Up, fragment) {
			t.Errorf("split_d7m1 up migration missing %q", fragment)
		}
	}
	d7Upper := strings.ToUpper(regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(d7m1.UpSQL, ""))
	for _, forbidden := range []string{"FOREIGN KEY", "REFERENCES", "ON DELETE CASCADE", "ON UPDATE CASCADE"} {
		if strings.Contains(d7Upper, forbidden) {
			t.Errorf("split_d7m1 up migration must not contain %s", forbidden)
		}
	}
	d7Down := strings.TrimSpace(d7m1.DownSQL)
	for _, want := range []string{
		"DROP TABLE collab.split_llm_config;",
		"DROP CONSTRAINT split_attempt_call_id_unique",
		"DROP CONSTRAINT split_batch_generation_check",
		"USING ERRCODE = '23514'",
	} {
		if !strings.Contains(d7Down, want) {
			t.Errorf("split_d7m1 down migration missing %q", want)
		}
	}

	indexes := []struct {
		version  string
		name     string
		upBody   string
		downBody string
	}{
		{
			version:  "v01.0109_split_attempt_run_idx",
			name:     "split_attempt_run_idx",
			upBody:   "ON collab.split_attempt (run_id)",
			downBody: "DROP INDEX CONCURRENTLY IF EXISTS collab.split_attempt_run_idx;",
		},
		{
			version:  "v01.0110_split_origin_target_idx",
			name:     "split_origin_target_idx",
			upBody:   "ON collab.split_origin (tenant_id, scope_kind, scope_key, kind, target_id)",
			downBody: "DROP INDEX CONCURRENTLY IF EXISTS collab.split_origin_target_idx;",
		},
		{
			version:  "v01.0111_split_origin_source_idx",
			name:     "split_origin_source_idx",
			upBody:   "ON collab.split_origin (tenant_id, scope_kind, scope_key, parent_kind, parent_id, baseline_id)",
			downBody: "DROP INDEX CONCURRENTLY IF EXISTS collab.split_origin_source_idx;",
		},
	}
	for _, tc := range indexes {
		migration, ok := byVersion[tc.version]
		if !ok {
			t.Fatalf("%s missing from embedded plan", tc.version)
		}
		if migration.ConcurrentIndex == nil {
			t.Fatalf("%s missing concurrent index metadata", tc.version)
		}
		if spec := migration.ConcurrentIndex; spec.Schema != SchemaName || spec.Table == "" || spec.Name != tc.name {
			t.Errorf("%s index spec = %+v", tc.version, spec)
		}
		compactUp := regexp.MustCompile(`\s+`).ReplaceAllString(migration.UpSQL, " ")
		if !strings.Contains(compactUp, "CREATE INDEX CONCURRENTLY "+tc.name+" ") || !strings.Contains(compactUp, tc.upBody) {
			t.Errorf("%s up SQL = %q", tc.version, migration.UpSQL)
		}
		if strings.Count(strings.TrimSpace(migration.UpSQL), ";") != 1 {
			t.Errorf("%s up SQL must be a single statement: %q", tc.version, migration.UpSQL)
		}
		if strings.TrimSpace(migration.DownSQL) != tc.downBody {
			t.Errorf("%s down SQL = %q, want %q", tc.version, migration.DownSQL, tc.downBody)
		}
	}
}

func TestSchemaV01SplitDocConsistency(t *testing.T) {
	raw, err := os.ReadFile("SCHEMA_V01.md")
	if err != nil {
		t.Fatalf("read SCHEMA_V01.md: %v", err)
	}
	doc := string(raw)
	for _, want := range []string{
		"`v01.0108_split_01`",
		"`v01.0109_split_attempt_run_idx`",
		"`v01.0110_split_origin_target_idx`",
		"`v01.0111_split_origin_source_idx`",
		"`v01.0112_split_d7m1`",
		"`collab.split_batch`",
		"`split_batch`",
		"`split_node_parent_check`",
		"`split_node_guard`",
		"`validate_split_batch_reference`",
		"`split_attempt_batch_check`",
		"`split_receipt_batch_check`",
		"`split_origin_batch_check`",
		"`split_policy_template_rev_unique`",
		"`include_children`",
		"`original_fields`",
		"`diff`",
		"`subject_id`",
		"`split_attempt_run_idx`",
		"`split_origin_target_idx`",
		"`split_origin_source_idx`",
		"`collab.split_llm_config`",
		"`executor`",
		"`call_id`",
		"`split_attempt_call_id_unique`",
		"`split_attempt_binding_check`",
		"`split_llm_config_generation_check`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("SCHEMA_V01.md split documentation missing %q", want)
		}
	}
}
