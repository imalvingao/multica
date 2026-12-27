package migrations

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestV01PlanningPolicyWideningPreflightAndRecoveryDrill(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	tenant := uuid.New()

	uuidPolicyID := uuid.New()
	uuidSubject := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1, $2, 'tenant', NULL, NULL, $2, 1, $3, $3, $4, $4, 'iteration.create', 'user', $5, 'allow')`,
		uuidPolicyID, tenant, uuid.New(), testNow, uuidSubject.String()); err != nil {
		t.Fatalf("insert UUID policy: %v", err)
	}
	rolePolicyID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1, $2, 'tenant', NULL, NULL, $2, 1, $3, $3, $4, $4, 'iteration.create', 'role', 'scope_admin', 'allow')`,
		rolePolicyID, tenant, uuid.New(), testNow); err != nil {
		t.Fatalf("insert role policy: %v", err)
	}

	// Downgrade preflight must refuse role-key policies before any table DDL,
	// keeping planning tables and every policy row intact.
	base := "v01.0062_change_requirement_list_idx"
	_, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: base})
	if err == nil {
		t.Fatal("downgrade with role policy should fail preflight")
	}
	for _, fragment := range []string{
		"cannot downgrade 0063_planning_master",
		"collab.policy",
		"scope_admin",
		"no tables have been dropped",
		"no policy rows were modified or deleted",
		"back up collab.policy",
	} {
		if !strings.Contains(err.Error(), fragment) {
			t.Errorf("downgrade error = %q, want fragment %q", err.Error(), fragment)
		}
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version WHERE version = 'v01.0063_planning_master'`); n != 1 {
		t.Errorf("ledger has 0055 = %d, want 1 after blocked downgrade", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name IN ('iteration', 'release', 'iteration_requirement', 'release_content')`); n != 4 {
		t.Errorf("planning tables after blocked downgrade = %d, want 4", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy`); n != 2 {
		t.Errorf("policy rows after blocked downgrade = %d, want 2", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE id = '`+rolePolicyID.String()+`'::uuid AND subject_id = 'scope_admin'`); n != 1 {
		t.Errorf("role policy changed after blocked downgrade: %d", n)
	}

	// Recovery drill: operator backs up the role policy explicitly, removes it,
	// downgrades, verifies UUID policy round trip and event compatibility, then
	// upgrades again and restores the saved role policy.
	if _, err := pool.Exec(ctx, `DELETE FROM collab.policy WHERE id = $1`, rolePolicyID); err != nil {
		t.Fatalf("operator remove backed-up role policy: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: base}); err != nil {
		t.Fatalf("downgrade after operator recovery step error = %v", err)
	}
	var subjectType string
	if err := pool.QueryRow(ctx, `SELECT data_type FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'policy' AND column_name = 'subject_id'`).Scan(&subjectType); err != nil {
		t.Fatalf("read downgraded policy subject_id type: %v", err)
	}
	if subjectType != "uuid" {
		t.Errorf("downgraded policy.subject_id type = %q, want uuid", subjectType)
	}
	var gotUUIDPolicy uuid.UUID
	var gotSubject uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id, subject_id FROM collab.policy WHERE id = $1`, uuidPolicyID).Scan(&gotUUIDPolicy, &gotSubject); err != nil {
		t.Fatalf("read UUID policy after downgrade: %v", err)
	}
	if gotUUIDPolicy != uuidPolicyID || gotSubject != uuidSubject {
		t.Errorf("UUID policy after downgrade = (%s, %s), want (%s, %s)", gotUUIDPolicy, gotSubject, uuidPolicyID, uuidSubject)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name IN ('iteration', 'release', 'iteration_requirement', 'release_content')`); n != 0 {
		t.Errorf("planning tables after downgrade = %d, want 0", n)
	}
	// 0055 down leaves event trace_id and the per-source sequence constraint
	// for the event migration owner / base schema rollback.
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'`); n != 1 {
		t.Errorf("event.trace_id columns after 0055 down = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique after 0055 down = %d, want 1", n)
	}

	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("re-upgrade after recovery drill error = %v", err)
	}
	var gotSubjectText string
	if err := pool.QueryRow(ctx, `SELECT subject_id FROM collab.policy WHERE id = $1`, uuidPolicyID).Scan(&gotSubjectText); err != nil {
		t.Fatalf("read UUID policy after re-upgrade: %v", err)
	}
	if gotSubjectText != uuidSubject.String() {
		t.Errorf("UUID policy subject after re-upgrade = %q, want %q", gotSubjectText, uuidSubject.String())
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1, $2, 'tenant', NULL, NULL, $2, 1, $3, $3, $4, $4, 'iteration.create', 'role', 'scope_admin', 'allow')`,
		rolePolicyID, tenant, uuid.New(), testNow); err != nil {
		t.Fatalf("restore backed-up role policy after re-upgrade: %v", err)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE id = '`+rolePolicyID.String()+`'::uuid AND subject_kind = 'role' AND subject_id = 'scope_admin'`); n != 1 {
		t.Errorf("restored role policy rows = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE id = '`+uuidPolicyID.String()+`'::uuid AND subject_id = '`+uuidSubject.String()+`'`); n != 1 {
		t.Errorf("UUID policy rows after round trip = %d, want 1", n)
	}
}

func TestV01EventCompatibilityNoOpAfterEventMigrations(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	base := "v01.0024_notice_user_unread_idx"
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: base}); err != nil {
		t.Fatalf("Run(up --to base) error = %v", err)
	}
	// Simulate the event trace/per-source migrations already applied in
	// integrated schema order before planning migrations run.
	if _, err := pool.Exec(ctx, `ALTER TABLE collab.event ADD COLUMN trace_id TEXT NOT NULL DEFAULT ''`); err != nil {
		t.Fatalf("pre-apply trace_id: %v", err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE collab.event DROP CONSTRAINT event_stream_seq_unique`); err != nil {
		t.Fatalf("pre-apply drop old constraint: %v", err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE collab.event ADD CONSTRAINT event_source_stream_seq_unique UNIQUE (tenant_id, source, stream, seq)`); err != nil {
		t.Fatalf("pre-apply per-source constraint: %v", err)
	}
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) with pre-applied event objects error = %v", err)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'`); n != 1 {
		t.Errorf("trace_id column count = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique count = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'`); n != 0 {
		t.Errorf("legacy event_stream_seq_unique count = %d, want 0", n)
	}
}

func TestV01BaselineUpgradePreservesRowsAndReplacesEventConstraint(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	base := "v01.0024_notice_user_unread_idx"
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: base}); err != nil {
		t.Fatalf("Run(up --to base) error = %v", err)
	}
	tenant := uuid.New()
	scope, _ := sharedTenantScope(tenant)
	policyID := uuid.New()
	subjectID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1, $2, 'tenant', NULL, NULL, $2, 1, $3, $3, $4, $4, 'release.create', 'user', $5, 'allow')`,
		policyID, tenant, uuid.New(), testNow, subjectID); err != nil {
		t.Fatalf("insert baseline UUID policy: %v", err)
	}
	eventID, err := insertTestEvent(ctx, pool, scope.scope)
	if err != nil {
		t.Fatalf("insert baseline event: %v", err)
	}
	// A second event from another source is allowed after the per-source
	// constraint replaces the old per-stream uniqueness.
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("baseline upgrade Run(up) error = %v", err)
	}
	var gotID, gotSubject uuid.UUID
	if err := pool.QueryRow(ctx, `SELECT id, subject_id FROM collab.policy WHERE id = $1`, policyID).Scan(&gotID, &gotSubject); err != nil {
		t.Fatalf("read policy after baseline upgrade: %v", err)
	}
	if gotID != policyID || gotSubject != subjectID {
		t.Errorf("policy after baseline upgrade = (%s, %s), want (%s, %s)", gotID, gotSubject, policyID, subjectID)
	}
	var gotEventID uuid.UUID
	var traceID string
	if err := pool.QueryRow(ctx, `SELECT id, trace_id FROM collab.event WHERE id = $1`, eventID).Scan(&gotEventID, &traceID); err != nil {
		t.Fatalf("read event after baseline upgrade: %v", err)
	}
	if gotEventID != eventID || traceID != "" {
		t.Errorf("event after baseline upgrade = (%s, %q), want (%s, empty)", gotEventID, traceID, eventID)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'`); n != 0 {
		t.Errorf("old event_stream_seq_unique after upgrade = %d, want 0", n)
	}
	// New source can reuse sequence 1 on the same stream after upgrade.
	var stream, source string
	if err := pool.QueryRow(ctx, `SELECT stream, source FROM collab.event WHERE id = $1`, eventID).Scan(&stream, &source); err != nil {
		t.Fatalf("read event stream/source: %v", err)
	}
	if source != "api" {
		t.Fatalf("event source = %q, want api", source)
	}
	if err := insertCollabRow(ctx, pool, "event", scope.scope, 1,
		[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
		[]any{stream, int64(1), "created", map[string]any{"kind": "agent"}, "demand", map[string]any{}, testNow, map[string]any{}}); err != nil {
		t.Errorf("same stream other source sequence 1 after upgrade should be allowed: %v", err)
	}
}

func TestV01EventCompatibilityRefusesPerSourceGap(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	base := "v01.0024_notice_user_unread_idx"
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: base}); err != nil {
		t.Fatalf("Run(up --to base) error = %v", err)
	}
	tenant := uuid.New()
	scope, _ := sharedTenantScope(tenant)
	// Legacy interleaved sequence: api=1, execution=2 on the same stream.
	for _, row := range []struct {
		source string
		seq    int64
	}{
		{"api", 1},
		{"execution", 2},
	} {
		if err := insertCollabRow(ctx, pool, "event", scope.scope, 1,
			[]string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"},
			[]any{"shared-stream", row.seq, "created", map[string]any{"kind": "agent"}, row.source, map[string]any{}, testNow, map[string]any{}}); err != nil {
			t.Fatalf("seed legacy event: %v", err)
		}
	}
	_, err := Run(ctx, pool, Options{Direction: Up})
	if err == nil || !strings.Contains(err.Error(), "per-source sequence gap") {
		t.Fatalf("upgrade with per-source gap error = %v, want per-source sequence gap refusal", err)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version WHERE version = 'v01.0063_planning_master'`); n != 0 {
		t.Errorf("0055 ledger rows after refused upgrade = %d, want 0", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event`); n != 2 {
		t.Errorf("event rows after refused upgrade = %d, want 2", n)
	}
}

func TestV01EmptyUpDownUpRoundTrip(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	plan, err := EmbeddedPlan()
	if err != nil {
		t.Fatalf("EmbeddedPlan() error = %v", err)
	}
	up, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil || len(up.Applied) != len(plan) {
		t.Fatalf("first up applied=%d err=%v, want %d", len(up.Applied), err, len(plan))
	}
	down, err := Run(ctx, pool, Options{Direction: Down})
	if err != nil || len(down.RolledBack) != len(plan) {
		t.Fatalf("down rolled back=%d err=%v, want %d", len(down.RolledBack), err, len(plan))
	}
	again, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil || len(again.Applied) != len(plan) {
		t.Fatalf("second up applied=%d err=%v, want %d", len(again.Applied), err, len(plan))
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version`); n != len(plan) {
		t.Errorf("ledger rows after round trip = %d, want %d", n, len(plan))
	}
}

func pgCountForMigrationTest(t *testing.T, pool *pgxpool.Pool, query string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}
