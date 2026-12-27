package migrations

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var testNow = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func testDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run collab migration integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing destructive collab migration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

func newCollabTestPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testDatabaseURL(t))
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}
	dropCollabSchema(t, pool)
	t.Cleanup(func() {
		dropCollabSchema(t, pool)
	})
	return pool, ctx
}

func dropCollabSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS collab CASCADE"); err != nil {
		t.Fatalf("drop collab schema: %v", err)
	}
}

func TestV01UpSchemaMatchesDesign(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}

	var publicBefore int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&publicBefore); err != nil {
		t.Fatalf("count public tables before: %v", err)
	}

	result, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	if len(result.Applied) != 1 || result.Applied[0] != "v01.0001_shared_foundation" {
		t.Fatalf("applied = %v, want [v01.0001_shared_foundation]", result.Applied)
	}
	if len(result.RolledBack) != 0 {
		t.Fatalf("rolled back = %v, want empty", result.RolledBack)
	}

	// Exact table set in the collab schema.
	rows, err := pool.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'collab' AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		t.Fatalf("list collab tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tables: %v", err)
	}
	wantTables := append([]string{"schema_version"}, V01TableNamesForTest()...)
	if fmt.Sprint(sortedCopy(tables)) != fmt.Sprint(sortedCopy(wantTables)) {
		t.Fatalf("collab tables = %v, want %v", sortedCopy(tables), sortedCopy(wantTables))
	}

	// Column/type/nullability contract for every table.
	gotColumns, err := loadCollabColumns(ctx, pool)
	if err != nil {
		t.Fatalf("load collab columns: %v", err)
	}
	expected := expectedCollabColumns()
	for table, wantCols := range expected {
		got, ok := gotColumns[table]
		if !ok {
			t.Errorf("table %s missing from information_schema", table)
			continue
		}
		if len(got) != len(wantCols) {
			t.Errorf("table %s column count = %d, want %d (got %v)", table, len(got), len(wantCols), got)
		}
		for col, want := range wantCols {
			gotCol, ok := got[col]
			if !ok {
				t.Errorf("table %s missing column %s", table, col)
				continue
			}
			if gotCol != want {
				t.Errorf("table %s.%s = %+v, want %+v", table, col, gotCol, want)
			}
		}
	}

	// Constraints: primary keys, composite tenant identity uniqueness, scope
	// and version checks, business invariants; zero FK constraints.
	constraints := map[string]string{}
	rows, err = pool.Query(ctx, `SELECT conname, contype::text FROM pg_constraint WHERE connamespace = 'collab'::regnamespace`)
	if err != nil {
		t.Fatalf("list constraints: %v", err)
	}
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			t.Fatalf("scan constraint: %v", err)
		}
		if kind == "f" {
			t.Errorf("unexpected foreign key constraint %s in collab schema", name)
		}
		constraints[name] = kind
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate constraints: %v", err)
	}
	expectedConstraints := map[string]string{
		"schema_version_pkey": "p",
	}
	for _, table := range V01TableNamesForTest() {
		expectedConstraints[table+"_pkey"] = "p"
		expectedConstraints[table+"_tenant_id_id_key"] = "u"
		expectedConstraints[table+"_scope_check"] = "c"
		expectedConstraints[table+"_rev_check"] = "c"
	}
	for name, kind := range map[string]string{
		"policy_effect_check":                    "c",
		"policy_non_empty_check":                 "c",
		"request_key_actor_key_unique":           "u",
		"request_key_non_empty_check":            "c",
		"import_map_source_old_id_unique":        "u",
		"import_map_non_empty_check":             "c",
		"event_stream_seq_unique":                "u",
		"event_seq_positive_check":               "c",
		"event_actor_object_check":               "c",
		"event_non_empty_check":                  "c",
		"outbox_event_destination_unique":        "u",
		"outbox_attempt_non_negative_check":      "c",
		"outbox_status_check":                    "c",
		"outbox_non_empty_check":                 "c",
		"inbox_event_consumer_event_unique":      "u",
		"inbox_event_non_empty_check":            "c",
		"projection_source_id_ref_unique":        "u",
		"projection_last_seq_non_negative_check": "c",
		"projection_non_empty_check":             "c",
		"relation_valid_window_check":            "c",
		"relation_non_empty_check":               "c",
		"notice_event_user_unique":               "u",
	} {
		expectedConstraints[name] = kind
	}
	for name, wantKind := range expectedConstraints {
		gotKind, ok := constraints[name]
		if !ok {
			t.Errorf("missing constraint %s", name)
			continue
		}
		if gotKind != wantKind {
			t.Errorf("constraint %s type = %q, want %q", name, gotKind, wantKind)
		}
	}
	// Every table's scope CHECK must spell out all three legal shapes.
	for _, table := range V01TableNamesForTest() {
		var def string
		if err := pool.QueryRow(ctx, `SELECT pg_get_constraintdef(oid) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = $1`, table+"_scope_check").Scan(&def); err != nil {
			t.Errorf("read %s_scope_check definition: %v", table, err)
			continue
		}
		for _, fragment := range []string{
			"scope_kind = 'tenant'", "workspace_id IS NULL", "project_id IS NULL", "scope_key = tenant_id",
			"scope_kind = 'workspace'", "workspace_id IS NOT NULL", "scope_key = workspace_id",
			"scope_kind = 'project'", "project_id IS NOT NULL", "scope_key = project_id",
		} {
			if !strings.Contains(def, fragment) {
				t.Errorf("%s_scope_check missing %q in %q", table, fragment, def)
			}
		}
	}

	// Index contract.
	rows, err = pool.Query(ctx, `SELECT indexname FROM pg_indexes WHERE schemaname = 'collab'`)
	if err != nil {
		t.Fatalf("list indexes: %v", err)
	}
	indexes := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		indexes[name] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate indexes: %v", err)
	}
	expectedIndexes := []string{"schema_version_pkey"}
	for _, table := range V01TableNamesForTest() {
		expectedIndexes = append(expectedIndexes,
			table+"_pkey",
			table+"_tenant_id_id_key",
			table+"_scope_list_idx",
		)
	}
	expectedIndexes = append(expectedIndexes,
		"policy_lookup_idx",
		"request_key_actor_key_unique",
		"request_key_created_idx",
		"import_map_source_old_id_unique",
		"import_map_batch_idx",
		"import_map_new_id_idx",
		"event_stream_seq_unique",
		"event_at_idx",
		"event_type_at_idx",
		"outbox_event_destination_unique",
		"outbox_dispatch_idx",
		"outbox_lease_idx",
		"inbox_event_consumer_event_unique",
		"inbox_event_event_idx",
		"projection_source_id_ref_unique",
		"projection_source_idx",
		"relation_open_edge_idx",
		"relation_src_idx",
		"relation_dst_idx",
		"notice_event_user_unique",
		"notice_user_unread_idx",
	)
	for _, name := range expectedIndexes {
		if !indexes[name] {
			t.Errorf("missing index %s", name)
		}
	}

	// Append-only trigger and function exist.
	var triggerCount, functionCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_trigger t
		JOIN pg_class c ON c.oid = t.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'collab' AND c.relname = 'event'
		  AND t.tgname = 'event_append_only' AND NOT t.tgisinternal`).Scan(&triggerCount); err != nil {
		t.Fatalf("check event trigger: %v", err)
	}
	if triggerCount != 1 {
		t.Errorf("event append-only trigger count = %d, want 1", triggerCount)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'collab' AND p.proname = 'event_append_only'`).Scan(&functionCount); err != nil {
		t.Fatalf("check event function: %v", err)
	}
	if functionCount != 1 {
		t.Errorf("event append-only function count = %d, want 1", functionCount)
	}

	// Ledger row.
	var version, checksum string
	var appliedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT version, checksum, applied_at FROM collab.schema_version`).Scan(&version, &checksum, &appliedAt); err != nil {
		t.Fatalf("read ledger: %v", err)
	}
	if version != plan[0].Version || checksum != plan[0].Checksum {
		t.Errorf("ledger = (%q, %q), want (%q, %q)", version, checksum, plan[0].Version, plan[0].Checksum)
	}
	if appliedAt.IsZero() {
		t.Error("applied_at must be populated")
	}

	// Second up is a no-op.
	second, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("second Run(up) error = %v", err)
	}
	if len(second.Applied) != 0 {
		t.Errorf("second Run(up) applied = %v, want none", second.Applied)
	}

	// Public schema untouched.
	var publicAfter int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public'").Scan(&publicAfter); err != nil {
		t.Fatalf("count public tables after: %v", err)
	}
	if publicAfter != publicBefore {
		t.Errorf("public table count changed from %d to %d", publicBefore, publicAfter)
	}

	// Option validation happens before touching schema state.
	if _, err := Run(ctx, pool, Options{Direction: Direction("sideways")}); err == nil {
		t.Error("Run with invalid direction must fail")
	}
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.9999_missing"}); err == nil || !strings.Contains(err.Error(), "unknown collab migration version") {
		t.Errorf("Run with unknown target error = %v, want unknown version", err)
	}
}

func TestV01ScopeConstraintsAndBusinessInvariants(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}

	tenant := uuid.New()
	tenantScope, _ := sharedTenantScope(tenant)
	workspace := uuid.New()
	project := uuid.New()
	workspaceScope, _ := sharedWorkspaceScope(tenant, workspace)
	projectScope, _ := sharedProjectScope(tenant, workspace, project)

	// Every table accepts all three legal scope shapes.
	for _, table := range V01TableNamesForTest() {
		for _, scope := range []scopeForTest{tenantScope, workspaceScope, projectScope} {
			cols, vals := defaultExtras(table)
			if err := insertCollabRow(ctx, pool, table, scope.scope, 1, cols, vals); err != nil {
				t.Errorf("%s insert valid %s scope failed: %v", table, scope.scope.Kind, err)
			}
		}
	}

	// Every table's scope CHECK rejects malformed scope combinations and rev < 1.
	invalidScopes := []struct {
		name  string
		scope scopeForTest
	}{
		{"tenant_with_workspace", scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: tenant}}},
		{"tenant_with_project", scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, ProjectID: &workspace, ScopeKey: tenant}}},
		{"workspace_missing_workspace", scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, ScopeKey: workspace}}},
		{"workspace_with_project", scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &workspace, ScopeKey: workspace}}},
		{"project_missing_workspace", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, ProjectID: &project, ScopeKey: project}}},
		{"project_missing_project", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: workspace}}},
		{"project_wrong_scope_key", scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: workspace}}},
		{"unknown_scope_kind", scopeForTest{scope: testScope{Kind: "global", TenantID: tenant, ScopeKey: tenant}}},
	}
	for _, table := range V01TableNamesForTest() {
		for _, invalid := range invalidScopes {
			cols, vals := defaultExtras(table)
			err := insertCollabRow(ctx, pool, table, invalid.scope.scope, 1, cols, vals)
			assertPgError(t, err, "23514", table+"_scope_check")
		}
		cols, vals := defaultExtras(table)
		err := insertCollabRow(ctx, pool, table, tenantScope.scope, 0, cols, vals)
		assertPgError(t, err, "23514", table+"_rev_check")
	}

	// Business check constraints.
	checkCases := []struct {
		name       string
		table      string
		cols       []string
		vals       []any
		constraint string
	}{
		{
			"policy invalid effect", "policy",
			[]string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "user", uuid.New(), "grant"}, "policy_effect_check",
		},
		{
			"event zero seq", "event",
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-zero", int64(0), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_seq_positive_check",
		},
		{
			"event actor array", "event",
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-array", int64(1), "created", []any{"agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_actor_object_check",
		},
		{
			"outbox negative attempt", "outbox",
			[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{uuid.New(), "webhook", -1, testNow.Add(time.Minute), nil, "pending"}, "outbox_attempt_non_negative_check",
		},
		{
			"outbox unsupported status", "outbox",
			[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{uuid.New(), "webhook", 0, testNow.Add(time.Minute), nil, "queued"}, "outbox_status_check",
		},
		{
			"projection negative last_seq", "projection",
			[]string{"source", "id_ref", "last_seq", "data"},
			[]any{"src", uuid.New(), int64(-1), map[string]any{}}, "projection_last_seq_non_negative_check",
		},
		{
			"relation window not after start", "relation",
			[]string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"},
			[]any{"requirement", uuid.New(), "baseline", uuid.New(), "has", testNow, testNow}, "relation_valid_window_check",
		},
	}
	for _, tt := range checkCases {
		t.Run(tt.name, func(t *testing.T) {
			err := insertCollabRow(ctx, pool, tt.table, tenantScope.scope, 1, tt.cols, tt.vals)
			assertPgError(t, err, "23514", tt.constraint)
		})
	}

	// Unique invariants.
	assertUnique := func(t *testing.T, table string, scope testScope, cols []string, vals []any, constraint string) {
		t.Helper()
		if err := insertCollabRow(ctx, pool, table, scope, 1, cols, vals); err != nil {
			t.Fatalf("%s first insert failed: %v", table, err)
		}
		err := insertCollabRow(ctx, pool, table, scope, 1, cols, vals)
		assertPgError(t, err, "23505", constraint)
	}

	actor := uuid.New()
	assertUnique(t, "request_key", tenantScope.scope,
		[]string{"actor", "key", "hash", "result"},
		[]any{actor, "key-1", "h1", map[string]any{}}, "request_key_actor_key_unique")
	// Different actor or key is allowed.
	if err := insertCollabRow(ctx, pool, "request_key", tenantScope.scope, 1,
		[]string{"actor", "key", "hash", "result"},
		[]any{uuid.New(), "key-1", "h1", map[string]any{}}); err != nil {
		t.Errorf("request_key different actor should be allowed: %v", err)
	}
	if err := insertCollabRow(ctx, pool, "request_key", tenantScope.scope, 1,
		[]string{"actor", "key", "hash", "result"},
		[]any{actor, "key-2", "h1", map[string]any{}}); err != nil {
		t.Errorf("request_key different key should be allowed: %v", err)
	}

	assertUnique(t, "import_map", tenantScope.scope,
		[]string{"source", "old_id", "new_id", "batch"},
		[]any{"legacy", "old-1", uuid.New(), "b1"}, "import_map_source_old_id_unique")
	otherTenantID := uuid.New()
	otherTenantScope, _ := sharedTenantScope(otherTenantID)
	if err := insertCollabRow(ctx, pool, "import_map", otherTenantScope.scope, 1,
		[]string{"source", "old_id", "new_id", "batch"},
		[]any{"legacy", "old-1", uuid.New(), "b1"}); err != nil {
		t.Errorf("import_map same old key in another tenant should be allowed: %v", err)
	}

	assertUnique(t, "event", tenantScope.scope,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{"stream-1", int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}, "event_stream_seq_unique")
	if err := insertCollabRow(ctx, pool, "event", tenantScope.scope, 1,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{"stream-1", int64(2), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}); err != nil {
		t.Errorf("event next seq should be allowed: %v", err)
	}

	outboxEvent := uuid.New()
	assertUnique(t, "outbox", tenantScope.scope,
		[]string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
		[]any{outboxEvent, "webhook", 0, testNow.Add(time.Minute), nil, "pending"}, "outbox_event_destination_unique")
	inboxEvent := uuid.New()
	assertUnique(t, "inbox_event", tenantScope.scope,
		[]string{"consumer", "event_id"},
		[]any{"consumer-1", inboxEvent}, "inbox_event_consumer_event_unique")
	projectionRef := uuid.New()
	assertUnique(t, "projection", tenantScope.scope,
		[]string{"source", "id_ref", "last_seq", "data"},
		[]any{"stream-1", projectionRef, int64(0), map[string]any{}}, "projection_source_id_ref_unique")
	noticeEvent := uuid.New()
	noticeUser := uuid.New()
	assertUnique(t, "notice", tenantScope.scope,
		[]string{"event_id", "user_id", "read_at"},
		[]any{noticeEvent, noticeUser, nil}, "notice_event_user_unique")

	// Partial unique index allows only one open edge; closed edges are outside
	// the index.
	srcID := uuid.New()
	dstID := uuid.New()
	relationCols := []string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"}
	openVals := []any{"requirement", srcID, "baseline", dstID, "has", testNow, nil}
	assertUnique(t, "relation", tenantScope.scope, relationCols, openVals, "relation_open_edge_idx")
	closedVals := []any{"requirement", srcID, "baseline", dstID, "has", testNow, testNow.Add(time.Hour)}
	if err := insertCollabRow(ctx, pool, "relation", tenantScope.scope, 1, relationCols, closedVals); err != nil {
		t.Errorf("closed relation edge should be allowed alongside open edge: %v", err)
	}
}

func TestV01EventIsAppendOnly(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	tenant := uuid.New()
	eventID := uuid.New()
	cols := []string{"id", "tenant_id", "scope_kind", "workspace_id", "project_id", "scope_key", "rev", "created_by", "updated_by", "created_at", "updated_at", "stream", "seq", "type", "actor", "source", "refs", "at", "payload"}
	actor := uuid.New()
	_, err := pool.Exec(ctx, `INSERT INTO collab.event (`+strings.Join(cols, ",")+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		eventID, tenant, "tenant", nil, nil, tenant, 1, actor, actor, testNow, testNow,
		"stream-append", int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{})
	if err != nil {
		t.Fatalf("insert event failed: %v", err)
	}

	_, err = pool.Exec(ctx, `UPDATE collab.event SET type = 'mutated' WHERE id = $1`, eventID)
	assertPgError(t, err, "55000", "")
	_, err = pool.Exec(ctx, `DELETE FROM collab.event WHERE id = $1`, eventID)
	assertPgError(t, err, "55000", "")
	_, err = pool.Exec(ctx, `TRUNCATE collab.event`)
	assertPgError(t, err, "55000", "")

	var remaining int
	var eventType string
	if err := pool.QueryRow(ctx, `SELECT count(*), min(type) FROM collab.event WHERE id = $1`, eventID).Scan(&remaining, &eventType); err != nil {
		t.Fatalf("read event after rejected mutations: %v", err)
	}
	if remaining != 1 || eventType != "created" {
		t.Errorf("event after rejected mutations = (%d, %q), want (1, created)", remaining, eventType)
	}
}

func TestV01DownRollbackAndChecksumGuard(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	version := plan[0].Version

	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	// Seed one row in a table to make rollback meaningful.
	tenant := uuid.New()
	scope, _ := sharedTenantScope(tenant)
	cols, vals := defaultExtras("policy")
	if err := insertCollabRow(ctx, pool, "policy", scope.scope, 1, cols, vals); err != nil {
		t.Fatalf("seed policy row: %v", err)
	}

	result, err := Run(ctx, pool, Options{Direction: Down})
	if err != nil {
		t.Fatalf("Run(down) error = %v", err)
	}
	if len(result.RolledBack) != 1 || result.RolledBack[0] != version {
		t.Fatalf("rolled back = %v, want [%s]", result.RolledBack, version)
	}
	if len(result.Applied) != 0 {
		t.Fatalf("applied during down = %v, want none", result.Applied)
	}

	// Only the ledger table remains, with zero rows; the event function is gone.
	var tableCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name <> 'schema_version'`).Scan(&tableCount); err != nil {
		t.Fatalf("count remaining collab tables: %v", err)
	}
	if tableCount != 0 {
		t.Errorf("tables remaining after down = %d, want 0", tableCount)
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows after down: %v", err)
	}
	if ledgerRows != 0 {
		t.Errorf("ledger rows after down = %d, want 0", ledgerRows)
	}
	var functionCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'collab' AND p.proname = 'event_append_only'`).Scan(&functionCount); err != nil {
		t.Fatalf("count event function after down: %v", err)
	}
	if functionCount != 0 {
		t.Errorf("event append-only function count after down = %d, want 0", functionCount)
	}

	// Repeated down is a no-op.
	again, err := Run(ctx, pool, Options{Direction: Down})
	if err != nil {
		t.Fatalf("second Run(down) error = %v", err)
	}
	if len(again.RolledBack) != 0 {
		t.Errorf("second Run(down) rolled back = %v, want none", again.RolledBack)
	}

	// Re-apply after down succeeds (round trip).
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) after down error = %v", err)
	}

	// Tampered ledger checksum blocks both directions until repaired.
	if _, err := pool.Exec(ctx, `UPDATE collab.schema_version SET checksum = 'tampered' WHERE version = $1`, version); err != nil {
		t.Fatalf("tamper ledger: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("Run(up) with tampered checksum error = %v, want checksum mismatch", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Errorf("Run(down) with tampered checksum error = %v, want checksum mismatch", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.schema_version SET checksum = $1 WHERE version = $2`, plan[0].Checksum, version); err != nil {
		t.Fatalf("restore ledger checksum: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down}); err != nil {
		t.Fatalf("Run(down) after restoring checksum error = %v", err)
	}

	// Unknown applied version beyond the local plan is rejected.
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) before prefix test error = %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.schema_version (version, checksum) VALUES ('v99.0001_future', 'future')`); err != nil {
		t.Fatalf("insert future ledger row: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err == nil || !strings.Contains(err.Error(), "applied migrations") {
		t.Errorf("Run(up) with extra applied version error = %v, want applied prefix error", err)
	}
}

func TestV01ConcurrentRunsSerialize(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}

	start := make(chan struct{})
	type outcome struct {
		result Result
		err    error
	}
	outcomes := make(chan outcome, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			result, err := Run(ctx, pool, Options{Direction: Up})
			outcomes <- outcome{result: result, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(outcomes)

	totalApplied := 0
	for out := range outcomes {
		if out.err != nil {
			t.Fatalf("concurrent Run(up) error = %v", out.err)
		}
		totalApplied += len(out.result.Applied)
	}
	if totalApplied != 1 {
		t.Errorf("total applied across concurrent runs = %d, want 1", totalApplied)
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows: %v", err)
	}
	if ledgerRows != 1 {
		t.Errorf("ledger rows = %d, want 1", ledgerRows)
	}
	var version string
	if err := pool.QueryRow(ctx, `SELECT version FROM collab.schema_version`).Scan(&version); err != nil {
		t.Fatalf("read ledger version: %v", err)
	}
	if version != plan[0].Version {
		t.Errorf("ledger version = %q, want %q", version, plan[0].Version)
	}
}

func TestV01DownTargetKeepsCurrent(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	result, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: plan[0].Version})
	if err != nil {
		t.Fatalf("Run(down --to current) error = %v", err)
	}
	if len(result.RolledBack) != 0 {
		t.Errorf("down --to current rolled back = %v, want none", result.RolledBack)
	}
	var ledgerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.schema_version`).Scan(&ledgerRows); err != nil {
		t.Fatalf("count ledger rows: %v", err)
	}
	if ledgerRows != 1 {
		t.Errorf("ledger rows after down --to current = %d, want 1", ledgerRows)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.9999_missing"}); err == nil {
		t.Error("down with unknown target must fail")
	}
}

// --- test helpers ---

type columnSpec struct {
	dataType string
	nullable string
}

func sortedCopy(values []string) []string {
	out := append([]string(nil), values...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func V01TableNamesForTest() []string {
	return []string{"policy", "request_key", "import_map", "event", "outbox", "inbox_event", "projection", "relation", "notice"}
}

func expectedCollabColumns() map[string]map[string]columnSpec {
	common := map[string]columnSpec{
		"id":           {"uuid", "NO"},
		"tenant_id":    {"uuid", "NO"},
		"scope_kind":   {"text", "NO"},
		"workspace_id": {"uuid", "YES"},
		"project_id":   {"uuid", "YES"},
		"scope_key":    {"uuid", "NO"},
		"rev":          {"bigint", "NO"},
		"created_by":   {"uuid", "NO"},
		"updated_by":   {"uuid", "NO"},
		"created_at":   {"timestamp with time zone", "NO"},
		"updated_at":   {"timestamp with time zone", "NO"},
	}
	specific := map[string]map[string]columnSpec{
		"schema_version": {
			"version":    {"text", "NO"},
			"checksum":   {"text", "NO"},
			"applied_at": {"timestamp with time zone", "NO"},
		},
		"policy": {
			"action":       {"text", "NO"},
			"subject_kind": {"text", "NO"},
			"subject_id":   {"uuid", "NO"},
			"effect":       {"text", "NO"},
		},
		"request_key": {
			"actor":  {"uuid", "NO"},
			"key":    {"text", "NO"},
			"hash":   {"text", "NO"},
			"result": {"jsonb", "NO"},
		},
		"import_map": {
			"source": {"text", "NO"},
			"old_id": {"text", "NO"},
			"new_id": {"uuid", "NO"},
			"batch":  {"text", "NO"},
		},
		"event": {
			"stream":  {"text", "NO"},
			"seq":     {"bigint", "NO"},
			"type":    {"text", "NO"},
			"actor":   {"jsonb", "NO"},
			"source":  {"text", "NO"},
			"refs":    {"jsonb", "NO"},
			"at":      {"timestamp with time zone", "NO"},
			"payload": {"jsonb", "NO"},
		},
		"outbox": {
			"event_id":    {"uuid", "NO"},
			"destination": {"text", "NO"},
			"attempt":     {"integer", "NO"},
			"next_at":     {"timestamp with time zone", "NO"},
			"lease":       {"timestamp with time zone", "YES"},
			"status":      {"text", "NO"},
		},
		"inbox_event": {
			"consumer": {"text", "NO"},
			"event_id": {"uuid", "NO"},
		},
		"projection": {
			"source":   {"text", "NO"},
			"id_ref":   {"uuid", "NO"},
			"last_seq": {"bigint", "NO"},
			"data":     {"jsonb", "NO"},
		},
		"relation": {
			"src_kind":   {"text", "NO"},
			"src_id":     {"uuid", "NO"},
			"dst_kind":   {"text", "NO"},
			"dst_id":     {"uuid", "NO"},
			"kind":       {"text", "NO"},
			"valid_from": {"timestamp with time zone", "NO"},
			"valid_to":   {"timestamp with time zone", "YES"},
		},
		"notice": {
			"event_id": {"uuid", "NO"},
			"user_id":  {"uuid", "NO"},
			"read_at":  {"timestamp with time zone", "YES"},
		},
	}
	out := map[string]map[string]columnSpec{"schema_version": specific["schema_version"]}
	for _, table := range V01TableNamesForTest() {
		cols := map[string]columnSpec{}
		for name, spec := range common {
			cols[name] = spec
		}
		for name, spec := range specific[table] {
			cols[name] = spec
		}
		out[table] = cols
	}
	return out
}

func loadCollabColumns(ctx context.Context, pool *pgxpool.Pool) (map[string]map[string]columnSpec, error) {
	rows, err := pool.Query(ctx, `SELECT table_name, column_name, data_type, is_nullable FROM information_schema.columns WHERE table_schema = 'collab'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]columnSpec{}
	for rows.Next() {
		var table, column, dataType, nullable string
		if err := rows.Scan(&table, &column, &dataType, &nullable); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]columnSpec{}
		}
		out[table][column] = columnSpec{dataType: dataType, nullable: nullable}
	}
	return out, rows.Err()
}

func assertPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected PostgreSQL error SQLSTATE %s, got nil", code)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("expected *pgconn.PgError, got %T: %v", err, err)
	}
	if pgErr.Code != code {
		t.Fatalf("SQLSTATE = %s, want %s (message: %s)", pgErr.Code, code, pgErr.Message)
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		t.Errorf("constraint = %q, want %q (message: %s)", pgErr.ConstraintName, constraint, pgErr.Message)
	}
}

// Small local scope mirror so the integration test does not depend on the
// shared package's Go types when constructing intentionally malformed rows.
type testScope struct {
	Kind        string
	TenantID    uuid.UUID
	WorkspaceID *uuid.UUID
	ProjectID   *uuid.UUID
	ScopeKey    uuid.UUID
}

type scopeForTest struct {
	scope testScope
}

func sharedTenantScope(tenant uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "tenant", TenantID: tenant, ScopeKey: tenant}}, nil
}

func sharedWorkspaceScope(tenant, workspace uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "workspace", TenantID: tenant, WorkspaceID: &workspace, ScopeKey: workspace}}, nil
}

func sharedProjectScope(tenant, workspace, project uuid.UUID) (scopeForTest, error) {
	return scopeForTest{scope: testScope{Kind: "project", TenantID: tenant, WorkspaceID: &workspace, ProjectID: &project, ScopeKey: project}}, nil
}

var commonInsertColumns = []string{
	"id", "tenant_id", "scope_kind", "workspace_id", "project_id", "scope_key",
	"rev", "created_by", "updated_by", "created_at", "updated_at",
}

func insertCollabRow(ctx context.Context, pool *pgxpool.Pool, table string, scope testScope, rev int64, extraCols []string, extraVals []any) error {
	if len(extraCols) != len(extraVals) {
		return fmt.Errorf("extra columns/values mismatch")
	}
	cols := append(append([]string{}, commonInsertColumns...), extraCols...)
	actor := uuid.New()
	vals := []any{
		uuid.New(), scope.TenantID, scope.Kind, uuidOrNil(scope.WorkspaceID), uuidOrNil(scope.ProjectID), scope.ScopeKey,
		rev, actor, actor, testNow, testNow,
	}
	vals = append(vals, extraVals...)
	placeholders := make([]string, len(cols))
	for i := range cols {
		placeholders[i] = fmt.Sprintf("$%d", i+1)
	}
	query := fmt.Sprintf("INSERT INTO collab.%s (%s) VALUES (%s)", table, strings.Join(cols, ", "), strings.Join(placeholders, ", "))
	_, err := pool.Exec(ctx, query, vals...)
	return err
}

func uuidOrNil(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return *id
}

func defaultExtras(table string) ([]string, []any) {
	key := uuid.NewString()
	switch table {
	case "policy":
		return []string{"action", "subject_kind", "subject_id", "effect"},
			[]any{"read", "user", uuid.New(), "allow"}
	case "request_key":
		return []string{"actor", "key", "hash", "result"},
			[]any{uuid.New(), "key-" + key, "hash-" + key, map[string]any{"ok": true}}
	case "import_map":
		return []string{"source", "old_id", "new_id", "batch"},
			[]any{"legacy-" + key, "old-" + key, uuid.New(), "batch-" + key}
	case "event":
		return []string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"stream-" + key, int64(1), "created", map[string]any{"kind": "agent"}, "api", map[string]any{}, testNow, map[string]any{}}
	case "outbox":
		return []string{"event_id", "destination", "attempt", "next_at", "lease", "status"},
			[]any{uuid.New(), "dest-" + key, 0, testNow.Add(time.Minute), nil, "pending"}
	case "inbox_event":
		return []string{"consumer", "event_id"},
			[]any{"consumer-" + key, uuid.New()}
	case "projection":
		return []string{"source", "id_ref", "last_seq", "data"},
			[]any{"source-" + key, uuid.New(), int64(0), map[string]any{}}
	case "relation":
		return []string{"src_kind", "src_id", "dst_kind", "dst_id", "kind", "valid_from", "valid_to"},
			[]any{"requirement", uuid.New(), "baseline", uuid.New(), "has-" + key, testNow, nil}
	case "notice":
		return []string{"event_id", "user_id", "read_at"},
			[]any{uuid.New(), uuid.New(), nil}
	default:
		panic("unknown table " + table)
	}
}
