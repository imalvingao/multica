package migrations

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func TestEmbeddedPlanContainsV01SharedFoundation(t *testing.T) {
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	if len(plan) != 112 {
		t.Fatalf("EmbeddedPlan() len = %d, want 112 (1 base + 23 shared indexes + template table + template index + requirement domain tables and indexes + people tables and indexes + handover/recipient tables and indexes + baseline/change tables and indexes + planning tables and indexes + sync projection tables and indexes + epic/solution/story tables and indexes + story delivery tables and indexes + stage gate/vote tables and indexes + merge-back table and index + acceptance table + split_01 tables and indexes + split_d7m1 table)", len(plan))
	}
	migration := plan[0]
	if migration.Version != "v01.0001_shared_foundation" {
		t.Errorf("version = %q, want v01.0001_shared_foundation", migration.Version)
	}
	if migration.UpPath != "v01/0001_shared_foundation.up.sql" {
		t.Errorf("up path = %q", migration.UpPath)
	}
	if migration.DownPath != "v01/0001_shared_foundation.down.sql" {
		t.Errorf("down path = %q", migration.DownPath)
	}
	if migration.ConcurrentIndex != nil {
		t.Errorf("base migration shouldn't be marked as a concurrent index: %+v", migration.ConcurrentIndex)
	}
	if len(migration.Checksum) != 64 {
		t.Errorf("checksum length = %d, want 64 hex chars", len(migration.Checksum))
	}
	if strings.TrimSpace(migration.UpSQL) == "" || strings.TrimSpace(migration.DownSQL) == "" {
		t.Fatal("up/down SQL must not be empty")
	}
	if migration.Checksum != Checksum(migration.UpSQL, migration.DownSQL) {
		t.Error("embedded checksum does not match Checksum(up, down)")
	}

	cleanups := ConcurrentIndexCleanups(plan)
	if len(cleanups) != 91 {
		t.Errorf("registered concurrent index cleanups = %d, want 91", len(cleanups))
	}
	seenIndexes := map[string]bool{}
	for _, migration := range plan[1:] {
		if isTableMigrationVersion(migration.Version) {
			// Incremental domain migration: transactional table migration, not
			// a concurrent index migration.
			if migration.ConcurrentIndex != nil {
				t.Errorf("%s: table migration must not carry concurrent index metadata", migration.Version)
			}
			if len(migration.Checksum) != 64 || migration.Checksum != Checksum(migration.UpSQL, migration.DownSQL) {
				t.Errorf("%s: invalid checksum", migration.Version)
			}
			if _, ok := cleanups[migration.Version]; ok {
				t.Errorf("%s: table migration must not register a concurrent index cleanup", migration.Version)
			}
			continue
		}
		if migration.ConcurrentIndex == nil {
			t.Errorf("%s: missing concurrent index metadata", migration.Version)
			continue
		}
		spec := migration.ConcurrentIndex
		if spec.Schema != SchemaName || spec.Table == "" || spec.Name == "" {
			t.Errorf("%s: invalid concurrent index spec %+v", migration.Version, spec)
		}
		if seenIndexes[spec.Name] {
			t.Errorf("duplicate index migration for %s", spec.Name)
		}
		seenIndexes[spec.Name] = true
		if _, ok := cleanups[migration.Version]; !ok {
			t.Errorf("%s: missing cleanup registration", migration.Version)
		}
		if len(migration.Checksum) != 64 || migration.Checksum != Checksum(migration.UpSQL, migration.DownSQL) {
			t.Errorf("%s: invalid checksum", migration.Version)
		}
	}
	for _, name := range expectedV01IndexNames() {
		if !seenIndexes[name] {
			t.Errorf("missing migration for index %s", name)
		}
	}
}

func TestLoadPlanOrdersAndValidatesPairs(t *testing.T) {
	t.Run("orders by path and computes versions", func(t *testing.T) {
		fsys := fstest.MapFS{
			"v01/0002_later.up.sql":   {Data: []byte("SELECT 2;")},
			"v01/0002_later.down.sql": {Data: []byte("SELECT -2;")},
			"v01/0001_first.up.sql":   {Data: []byte("SELECT 1;")},
			"v01/0001_first.down.sql": {Data: []byte("SELECT -1;")},
			"v01/README.md":           {Data: []byte("ignored")},
		}
		plan, err := LoadPlan(fsys)
		if err != nil {
			t.Fatalf("LoadPlan() error = %v", err)
		}
		if len(plan) != 2 {
			t.Fatalf("len = %d, want 2", len(plan))
		}
		if plan[0].Version != "v01.0001_first" || plan[1].Version != "v01.0002_later" {
			t.Errorf("versions = %q, %q", plan[0].Version, plan[1].Version)
		}
	})

	t.Run("missing down file", func(t *testing.T) {
		fsys := fstest.MapFS{"v01/0001_only.up.sql": {Data: []byte("SELECT 1;")}}
		if _, err := LoadPlan(fsys); err == nil || !strings.Contains(err.Error(), "missing its .down.sql") {
			t.Fatalf("LoadPlan() error = %v, want missing down error", err)
		}
	})

	t.Run("orphan down file", func(t *testing.T) {
		fsys := fstest.MapFS{"v01/0001_only.down.sql": {Data: []byte("SELECT 1;")}}
		if _, err := LoadPlan(fsys); err == nil || !strings.Contains(err.Error(), "no matching up") {
			t.Fatalf("LoadPlan() error = %v, want orphan down error", err)
		}
	})

	t.Run("empty plan", func(t *testing.T) {
		if _, err := LoadPlan(fstest.MapFS{}); err == nil {
			t.Fatal("LoadPlan() on empty fs should fail")
		}
	})

	t.Run("checksum covers both directions", func(t *testing.T) {
		base := Checksum("up", "down")
		if base == Checksum("up2", "down") {
			t.Error("checksum must change when up SQL changes")
		}
		if base == Checksum("up", "down2") {
			t.Error("checksum must change when down SQL changes")
		}
		if base != Checksum("up", "down") {
			t.Error("checksum must be deterministic")
		}
	})

	t.Run("concurrent index pair parses spec", func(t *testing.T) {
		fsys := fstest.MapFS{
			"v01/0001_idx.up.sql":   {Data: []byte("-- comment\nCREATE UNIQUE INDEX CONCURRENTLY test_idx ON collab.policy (tenant_id);")},
			"v01/0001_idx.down.sql": {Data: []byte("DROP INDEX CONCURRENTLY IF EXISTS collab.test_idx;")},
		}
		plan, err := LoadPlan(fsys)
		if err != nil {
			t.Fatalf("LoadPlan() error = %v", err)
		}
		if len(plan) != 1 || plan[0].ConcurrentIndex == nil {
			t.Fatalf("plan = %+v, want one concurrent index migration", plan)
		}
		want := ConcurrentIndexSpec{Schema: "collab", Table: "policy", Name: "test_idx", Unique: true}
		if *plan[0].ConcurrentIndex != want {
			t.Errorf("spec = %+v, want %+v", *plan[0].ConcurrentIndex, want)
		}
	})

	invalidPlans := map[string]struct {
		up, down string
		want     string
	}{
		"non concurrent index up": {
			up:   "CREATE INDEX test_idx ON collab.policy (tenant_id);",
			down: "SELECT 1;",
			want: "without CONCURRENTLY",
		},
		"non concurrent index down": {
			up:   "SELECT 1;",
			down: "DROP INDEX collab.test_idx;",
			want: "without CONCURRENTLY",
		},
		"if not exists concurrent index": {
			up:   "CREATE INDEX CONCURRENTLY IF NOT EXISTS test_idx ON collab.policy (tenant_id);",
			down: "DROP INDEX CONCURRENTLY IF EXISTS collab.test_idx;",
			want: "IF NOT EXISTS",
		},
		"multi statement concurrent index": {
			up:   "CREATE INDEX CONCURRENTLY test_idx ON collab.policy (tenant_id); SELECT 1;",
			down: "DROP INDEX CONCURRENTLY IF EXISTS collab.test_idx;",
			want: "exactly one statement",
		},
		"unpaired concurrent index": {
			up:   "CREATE INDEX CONCURRENTLY test_idx ON collab.policy (tenant_id);",
			down: "SELECT 1;",
			want: "must pair",
		},
		"mismatched down target": {
			up:   "CREATE INDEX CONCURRENTLY test_idx ON collab.policy (tenant_id);",
			down: "DROP INDEX CONCURRENTLY IF EXISTS collab.other_idx;",
			want: "want collab.test_idx",
		},
	}
	for name, tt := range invalidPlans {
		t.Run(name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"v01/0001_test.up.sql":   {Data: []byte(tt.up)},
				"v01/0001_test.down.sql": {Data: []byte(tt.down)},
			}
			if _, err := LoadPlan(fsys); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("LoadPlan() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestV01UpSQLSchemaStaticChecks(t *testing.T) {
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	up := plan[0].UpSQL
	down := plan[0].DownSQL
	var allUp, allDown strings.Builder
	for _, migration := range plan {
		allUp.WriteString(migration.UpSQL)
		allUp.WriteString("\n")
		allDown.WriteString(migration.DownSQL)
		allDown.WriteString("\n")
	}

	tables := []string{
		"policy", "request_key", "import_map",
		"event", "outbox", "inbox_event", "projection", "relation", "notice",
	}

	orReplace := regexp.MustCompile(`(?i)\bOR\s+REPLACE\b`)
	if regexp.MustCompile(`(?i)\bCREATE\s+SCHEMA\b`).MatchString(up) || regexp.MustCompile(`(?i)\bIF\s+NOT\s+EXISTS\b`).MatchString(up) || orReplace.MatchString(up) {
		t.Error("base up SQL must not create the schema or adopt/replace existing objects")
	}
	if regexp.MustCompile(`(?i)\bIF\s+EXISTS\b`).MatchString(down) || orReplace.MatchString(down) {
		t.Error("base down SQL must not silently ignore missing objects or replace objects")
	}

	blocks := map[string]string{}
	for _, table := range tables {
		marker := "CREATE TABLE collab." + table + " ("
		start := strings.Index(up, marker)
		if start < 0 {
			t.Errorf("missing strict CREATE TABLE for %s", table)
			continue
		}
		rest := up[start+len(marker):]
		end := strings.Index(rest, "\n);")
		if end < 0 {
			t.Errorf("table %s has no closing", table)
			continue
		}
		blocks[table] = rest[:end]

		for _, fragment := range []string{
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
			"CONSTRAINT " + table + "_pkey PRIMARY KEY (id)",
			"CONSTRAINT " + table + "_tenant_id_id_key UNIQUE (tenant_id, id)",
			"CONSTRAINT " + table + "_scope_check CHECK (",
			"CONSTRAINT " + table + "_rev_check CHECK (rev >= 1)",
			"(scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)",
			"(scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)",
			"(scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)",
		} {
			if !strings.Contains(blocks[table], fragment) {
				t.Errorf("table %s missing %q", table, fragment)
			}
		}
		if !strings.Contains(allUp.String(), "CREATE INDEX CONCURRENTLY "+table+"_scope_list_idx\n    ON collab."+table+" (tenant_id, scope_kind, scope_key, updated_at DESC, id);") {
			t.Errorf("table %s missing concurrent scope list index", table)
		}
		if !strings.Contains(down, "DROP TABLE collab."+table+";") {
			t.Errorf("down SQL missing DROP TABLE for %s", table)
		}
	}

	expectedColumns := map[string][]string{
		"policy":      {"action TEXT NOT NULL", "subject_kind TEXT NOT NULL", "subject_id UUID NOT NULL", "effect TEXT NOT NULL"},
		"request_key": {"actor UUID NOT NULL", "key TEXT NOT NULL", "hash TEXT NOT NULL", "result JSONB NOT NULL"},
		"import_map":  {"source TEXT NOT NULL", "old_id TEXT NOT NULL", "new_id UUID NOT NULL", "batch TEXT NOT NULL"},
		"event":       {"stream TEXT NOT NULL", "seq BIGINT NOT NULL", "type TEXT NOT NULL", "actor JSONB NOT NULL", "source TEXT NOT NULL", "refs JSONB NOT NULL", "at TIMESTAMPTZ NOT NULL", "payload JSONB NOT NULL"},
		"outbox":      {"event_id UUID NOT NULL", "destination TEXT NOT NULL", "attempt INTEGER NOT NULL", "next_at TIMESTAMPTZ NOT NULL", "lease TIMESTAMPTZ", "status TEXT NOT NULL"},
		"inbox_event": {"consumer TEXT NOT NULL", "event_id UUID NOT NULL"},
		"projection":  {"source TEXT NOT NULL", "id_ref UUID NOT NULL", "last_seq BIGINT NOT NULL", "data JSONB NOT NULL"},
		"relation":    {"src_kind TEXT NOT NULL", "src_id UUID NOT NULL", "dst_kind TEXT NOT NULL", "dst_id UUID NOT NULL", "kind TEXT NOT NULL", "valid_from TIMESTAMPTZ NOT NULL", "valid_to TIMESTAMPTZ"},
		"notice":      {"event_id UUID NOT NULL", "user_id UUID NOT NULL", "read_at TIMESTAMPTZ"},
	}
	for table, columns := range expectedColumns {
		for _, column := range columns {
			if !strings.Contains(blocks[table], column) {
				t.Errorf("table %s missing column definition %q", table, column)
			}
		}
	}

	expectedUniques := map[string]string{
		"request_key": "request_key_actor_key_unique UNIQUE (tenant_id, actor, key)",
		"import_map":  "import_map_source_old_id_unique UNIQUE (tenant_id, source, old_id)",
		"event":       "event_stream_seq_unique UNIQUE (tenant_id, stream, seq)",
		"outbox":      "outbox_event_destination_unique UNIQUE (tenant_id, event_id, destination)",
		"inbox_event": "inbox_event_consumer_event_unique UNIQUE (tenant_id, consumer, event_id)",
		"projection":  "projection_source_id_ref_unique UNIQUE (tenant_id, source, id_ref)",
		"notice":      "notice_event_user_unique UNIQUE (tenant_id, event_id, user_id)",
	}
	for table, fragment := range expectedUniques {
		if !strings.Contains(blocks[table], fragment) {
			t.Errorf("table %s missing invariant %q", table, fragment)
		}
	}

	upAll := allUp.String()
	for _, fragment := range []string{
		"CREATE INDEX CONCURRENTLY policy_lookup_idx",
		"CREATE INDEX CONCURRENTLY request_key_created_idx",
		"CREATE INDEX CONCURRENTLY import_map_batch_idx",
		"CREATE INDEX CONCURRENTLY import_map_new_id_idx",
		"CREATE INDEX CONCURRENTLY event_at_idx",
		"CREATE INDEX CONCURRENTLY event_type_at_idx",
		"CREATE INDEX CONCURRENTLY outbox_dispatch_idx",
		"CREATE INDEX CONCURRENTLY outbox_lease_idx",
		"CREATE INDEX CONCURRENTLY inbox_event_event_idx",
		"CREATE INDEX CONCURRENTLY projection_source_idx",
		"CREATE UNIQUE INDEX CONCURRENTLY relation_open_edge_idx",
		"CREATE INDEX CONCURRENTLY relation_src_idx",
		"CREATE INDEX CONCURRENTLY relation_dst_idx",
		"CREATE INDEX CONCURRENTLY notice_user_unread_idx",
		"CREATE FUNCTION collab.event_append_only()",
		"CREATE FUNCTION collab.validate_event_reference()",
		"CREATE TRIGGER event_append_only",
		"BEFORE UPDATE OR DELETE OR TRUNCATE ON collab.event",
		"CREATE TRIGGER outbox_event_reference_check",
		"CREATE TRIGGER inbox_event_event_reference_check",
		"CREATE TRIGGER notice_event_reference_check",
		"WHERE e.tenant_id = NEW.tenant_id",
		"AND e.id = NEW.event_id",
		"FOR KEY SHARE",
		"NEW.scope_kind = 'tenant'",
		"NEW.scope_kind = 'workspace' AND target_workspace IS NOT NULL AND target_workspace = NEW.workspace_id",
		"NEW.scope_kind = 'project'",
		"NEW.workspace_id IS NOT NULL AND NEW.project_id IS NOT NULL",
		"target_workspace IS NOT NULL AND target_project IS NOT NULL",
		"target_workspace = NEW.workspace_id AND target_project = NEW.project_id",
		"ERRCODE = '23503'",
	} {
		if !strings.Contains(upAll, fragment) {
			t.Errorf("up SQL missing %q", fragment)
		}
	}
	if strings.Contains(upAll, "CREATE INDEX ") && strings.Contains(upAll, "CREATE INDEX IF") {
		t.Error("up SQL must not use IF NOT EXISTS indexes")
	}

	// Repository engineering rules: no foreign keys or cascades in migrations.
	noComments := regexp.MustCompile(`(?s)/\*.*?\*/|--[^\n]*`).ReplaceAllString(upAll, " ")
	for _, forbidden := range []string{"FOREIGN KEY", "REFERENCES", "ON DELETE CASCADE", "ON UPDATE CASCADE"} {
		if strings.Contains(strings.ToUpper(noComments), forbidden) {
			t.Errorf("up SQL must not contain %s", forbidden)
		}
	}

	order := []string{
		"DROP TRIGGER outbox_event_reference_check ON collab.outbox;",
		"DROP TRIGGER inbox_event_event_reference_check ON collab.inbox_event;",
		"DROP TRIGGER notice_event_reference_check ON collab.notice;",
		"DROP TRIGGER event_append_only ON collab.event;",
		"DROP FUNCTION collab.validate_event_reference();",
		"DROP FUNCTION collab.event_append_only();",
		"DROP TABLE collab.notice;",
		"DROP TABLE collab.relation;",
		"DROP TABLE collab.projection;",
		"DROP TABLE collab.inbox_event;",
		"DROP TABLE collab.outbox;",
		"DROP TABLE collab.event;",
		"DROP TABLE collab.import_map;",
		"DROP TABLE collab.request_key;",
		"DROP TABLE collab.policy;",
	}
	previous := -1
	for _, statement := range order {
		index := strings.Index(down, statement)
		if index < 0 {
			t.Errorf("down SQL missing %q", statement)
			continue
		}
		if index < previous {
			t.Errorf("down SQL statement %q is out of reverse dependency order", statement)
		}
		previous = index
	}
	if strings.Contains(strings.ToUpper(allDown.String()), "DROP SCHEMA") {
		t.Error("v01 down must not drop the shared collab schema or migration ledger")
	}
	for _, migration := range plan {
		if migration.ConcurrentIndex != nil {
			wantDown := fmt.Sprintf("DROP INDEX CONCURRENTLY IF EXISTS collab.%s;", migration.ConcurrentIndex.Name)
			if !strings.Contains(migration.DownSQL, wantDown) {
				t.Errorf("%s: down SQL missing %q", migration.Version, wantDown)
			}
		}
	}
}

func isTableMigrationVersion(version string) bool {
	switch version {
	case "v01.0025_template_config", "v01.0027_requirement_core", "v01.0028_note", "v01.0029_attachment", "v01.0030_review", "v01.0040_people_org", "v01.0050_handover", "v01.0051_recipient", "v01.0058_baseline_change_core", "v01.0063_planning_master", "v01.0073_sync_projection", "v01.0077_epic_solution_core", "v01.0084_story_delivery_core", "v01.0097_gate", "v01.0098_vote", "v01.0104_gate_remediation", "v01.0105_merge_back", "v01.0107_acceptance", "v01.0108_split_01", "v01.0112_split_d7m1":
		return true
	}
	return false
}

func expectedV01IndexNames() []string {
	return []string{
		"policy_scope_list_idx", "policy_lookup_idx",
		"request_key_scope_list_idx", "request_key_created_idx",
		"import_map_scope_list_idx", "import_map_batch_idx", "import_map_new_id_idx",
		"event_scope_list_idx", "event_at_idx", "event_type_at_idx",
		"outbox_scope_list_idx", "outbox_dispatch_idx", "outbox_lease_idx",
		"inbox_event_scope_list_idx", "inbox_event_event_idx",
		"projection_scope_list_idx", "projection_source_idx",
		"relation_scope_list_idx", "relation_open_edge_idx", "relation_src_idx", "relation_dst_idx",
		"notice_scope_list_idx", "notice_user_unread_idx",
		"template_scope_list_idx",
		"requirement_scope_list_idx", "requirement_title_unique", "requirement_handover_lock_idx",
		"note_scope_list_idx", "note_requirement_list_idx",
		"attachment_scope_list_idx", "attachment_requirement_list_idx",
		"review_scope_list_idx", "review_requirement_list_idx",
		"org_scope_list_idx", "org_member_scope_list_idx", "org_member_org_idx", "org_member_primary_idx",
		"binding_scope_list_idx", "binding_active_scope_role_idx", "binding_org_idx",
		"nomination_scope_list_idx", "nomination_req_role_idx",
		"handover_scope_list_idx", "handover_subject_active_idx", "handover_creator_list_idx", "handover_subject_list_idx",
		"recipient_handover_idx", "recipient_actor_list_idx",
		"baseline_scope_list_idx", "baseline_requirement_list_idx",
		"change_scope_list_idx", "change_requirement_list_idx",
		"iteration_scope_list_idx", "iteration_requirement_scope_list_idx",
		"iteration_requirement_req_idx",
		"release_scope_list_idx", "release_number_uniq", "release_parent_idx",
		"release_content_scope_list_idx", "release_content_release_idx",
		"release_content_ref_idx",
		"sync_record_scope_list_idx",
		"execution_iteration_projection_scope_list_idx",
		"execution_release_projection_scope_list_idx",
		"epic_scope_list_idx", "solution_scope_list_idx", "solution_epic_list_idx", "solution_active_unique",
		"story_scope_list_idx", "story_epic_list_idx",
		"work_link_scope_list_idx", "work_link_story_idx", "work_link_issue_lookup_idx", "work_link_primary_issue_unique",
		"work_link_iteration_lookup_idx", "work_link_release_lookup_idx", "work_link_story_iteration_unique", "work_link_story_release_unique",
		"merge_back_scope_list_idx",
		"evidence_scope_list_idx", "evidence_story_idx", "evidence_run_lookup_idx", "evidence_issue_lookup_idx",
		"gate_scope_list_idx", "gate_subject_list_idx", "gate_active_unique",
		"vote_scope_list_idx", "vote_gate_list_idx",
		"split_attempt_run_idx", "split_origin_target_idx", "split_origin_source_idx",
	}
}
