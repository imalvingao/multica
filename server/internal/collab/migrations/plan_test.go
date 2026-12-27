package migrations

import (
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
	if len(plan) != 1 {
		t.Fatalf("EmbeddedPlan() len = %d, want 1", len(plan))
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
	if len(migration.Checksum) != 64 {
		t.Errorf("checksum length = %d, want 64 hex chars", len(migration.Checksum))
	}
	if strings.TrimSpace(migration.UpSQL) == "" || strings.TrimSpace(migration.DownSQL) == "" {
		t.Fatal("up/down SQL must not be empty")
	}
	if migration.Checksum != Checksum(migration.UpSQL, migration.DownSQL) {
		t.Error("embedded checksum does not match Checksum(up, down)")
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
}

func TestV01UpSQLSchemaStaticChecks(t *testing.T) {
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	up := plan[0].UpSQL
	down := plan[0].DownSQL

	tables := []string{
		"policy", "request_key", "import_map",
		"event", "outbox", "inbox_event", "projection", "relation", "notice",
	}

	if !strings.Contains(up, "CREATE SCHEMA IF NOT EXISTS collab;") {
		t.Error("up SQL must create the isolated collab schema")
	}

	blocks := map[string]string{}
	for _, table := range tables {
		marker := "CREATE TABLE IF NOT EXISTS collab." + table + " ("
		start := strings.Index(up, marker)
		if start < 0 {
			t.Errorf("missing table %s", table)
			continue
		}
		rest := up[start+len(marker):]
		end := strings.Index(rest, "\n);")
		if end < 0 {
			t.Errorf("table %s has no closing", table)
			continue
		}
		blocks[table] = rest[:end]

		// Every table carries the shared identity/scope/version/audit columns
		// and the scope + tenant composite identity constraints.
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
		if !strings.Contains(up, "CREATE INDEX IF NOT EXISTS "+table+"_scope_list_idx") {
			t.Errorf("table %s missing scope list index", table)
		}
		if !strings.Contains(down, "DROP TABLE IF EXISTS collab."+table+";") {
			t.Errorf("down SQL missing DROP TABLE for %s", table)
		}
	}

	// Specific columns and business invariants from ARCH section 3.2.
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
	for _, fragment := range []string{
		"CREATE INDEX IF NOT EXISTS policy_lookup_idx",
		"CREATE INDEX IF NOT EXISTS request_key_created_idx",
		"CREATE INDEX IF NOT EXISTS import_map_batch_idx",
		"CREATE INDEX IF NOT EXISTS event_at_idx",
		"CREATE INDEX IF NOT EXISTS outbox_dispatch_idx",
		"CREATE INDEX IF NOT EXISTS inbox_event_event_idx",
		"CREATE INDEX IF NOT EXISTS projection_source_idx",
		"CREATE UNIQUE INDEX IF NOT EXISTS relation_open_edge_idx",
		"CREATE INDEX IF NOT EXISTS relation_src_idx",
		"CREATE INDEX IF NOT EXISTS relation_dst_idx",
		"CREATE INDEX IF NOT EXISTS notice_user_unread_idx",
		"CREATE OR REPLACE FUNCTION collab.event_append_only()",
		"CREATE TRIGGER event_append_only",
		"BEFORE UPDATE OR DELETE OR TRUNCATE ON collab.event",
	} {
		if !strings.Contains(up, fragment) {
			t.Errorf("up SQL missing %q", fragment)
		}
	}

	// Repository engineering rules: no foreign keys or cascades in migrations.
	noComments := regexp.MustCompile(`(?s)/\*.*?\*/|--[^\n]*`).ReplaceAllString(up, " ")
	noComments = regexp.MustCompile(`--[^\n]*`).ReplaceAllString(noComments, " ")
	for _, forbidden := range []string{"FOREIGN KEY", "REFERENCES", "ON DELETE CASCADE", "ON UPDATE CASCADE"} {
		if strings.Contains(strings.ToUpper(noComments), forbidden) {
			t.Errorf("up SQL must not contain %s", forbidden)
		}
	}

	// Down drops the append-only trigger/function before tables and removes
	// tables in reverse dependency order.
	order := []string{
		"DROP TRIGGER IF EXISTS event_append_only ON collab.event;",
		"DROP FUNCTION IF EXISTS collab.event_append_only();",
		"DROP TABLE IF EXISTS collab.notice;",
		"DROP TABLE IF EXISTS collab.relation;",
		"DROP TABLE IF EXISTS collab.projection;",
		"DROP TABLE IF EXISTS collab.inbox_event;",
		"DROP TABLE IF EXISTS collab.outbox;",
		"DROP TABLE IF EXISTS collab.event;",
		"DROP TABLE IF EXISTS collab.import_map;",
		"DROP TABLE IF EXISTS collab.request_key;",
		"DROP TABLE IF EXISTS collab.policy;",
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
	if strings.Contains(strings.ToUpper(down), "DROP SCHEMA") {
		t.Error("v01 down must not drop the shared collab schema or migration ledger")
	}
}
