package migrations

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// These integration tests cover the architecture decision for the T-13a trace
// slice merged into the integrated v01 migration line: v01.0063_planning_master
// owns the event trace_id column and per-source sequence constraint, the
// baseline/change tables arrive in v01.0058, and the planning increments span
// v01.0063..v01.0072. The trace increments 0027/0028 are not replayed.

const traceIntegrationBaseVersion = "v01.0062_change_requirement_list_idx"

func seedTraceIntegrationRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tenant uuid.UUID) (testScope, uuid.UUID, uuid.UUID) {
	t.Helper()
	scope, err := sharedTenantScope(tenant)
	if err != nil {
		t.Fatalf("tenant scope: %v", err)
	}
	reqID := uuid.New()
	if err := insertCollabRow(ctx, pool, "requirement", scope.scope, 1,
		[]string{"type", "template_id", "template_version", "template_rev", "title", "state"},
		[]any{"requirement", uuid.New(), int64(1), int64(1), "trace integration requirement", "draft"}); err != nil {
		t.Fatalf("insert requirement: %v", err)
	}
	// insertCollabRow assigns a fresh id; read back the fixture's requirement.
	if err := pool.QueryRow(ctx, `SELECT id FROM collab.requirement WHERE tenant_id = $1::uuid AND title = $2`, tenant, "trace integration requirement").Scan(&reqID); err != nil {
		t.Fatalf("read requirement id: %v", err)
	}
	baseID := uuid.New()
	if err := insertCollabRow(ctx, pool, "baseline", scope.scope, 1,
		[]string{"requirement_id", "no", "state", "title", "snapshot", "target", "proof", "acceptance_refs_json"},
		[]any{reqID, nil, "draft", "trace baseline", map[string]any{"title": "trace baseline"}, "baseline_confirmed", map[string]any{}, []any{}}); err != nil {
		t.Fatalf("insert baseline: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT id FROM collab.baseline WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, tenant, reqID).Scan(&baseID); err != nil {
		t.Fatalf("read baseline id: %v", err)
	}
	if err := insertCollabRow(ctx, pool, "change_req", scope.scope, 1,
		[]string{"requirement_id", "from_id", "to_id", "kind", "reason", "delta", "impact", "state"},
		[]any{reqID, baseID, nil, "standard", "trace integration change", map[string]any{}, map[string]any{}, "draft"}); err != nil {
		t.Fatalf("insert change_req: %v", err)
	}
	policyID := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1, $2, 'tenant', NULL, NULL, $2, 1, $3, $3, $4, $4, 'release.create', 'user', $5, 'allow')`,
		policyID, tenant, uuid.New(), testNow, uuid.New()); err != nil {
		t.Fatalf("insert policy: %v", err)
	}
	return scope.scope, reqID, baseID
}

func insertTraceEvent(ctx context.Context, pool *pgxpool.Pool, scope testScope, stream string, seq int64, source string, traceID string) error {
	cols := []string{"stream", "seq", "type", "actor", "source", "refs", "at", "payload"}
	vals := []any{stream, seq, "created", map[string]any{"kind": "system"}, source, map[string]any{}, testNow, map[string]any{}}
	if traceID != "" {
		cols = append(cols, "trace_id")
		vals = append(vals, traceID)
	}
	return insertCollabRow(ctx, pool, "event", scope, 1, cols, vals)
}

func TestV01TraceIntegrationUpgradeFrom0062WithData(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: traceIntegrationBaseVersion}); err != nil {
		t.Fatalf("Run(up to 0062) error = %v", err)
	}
	tenant := uuid.New()
	scope, reqID, _ := seedTraceIntegrationRows(t, ctx, pool, tenant)
	stream1 := "requirement:" + reqID.String()
	stream2 := "release:" + uuid.NewString()
	if err := insertTraceEvent(ctx, pool, scope, stream1, 1, "demand", ""); err != nil {
		t.Fatalf("seed event 1: %v", err)
	}
	if err := insertTraceEvent(ctx, pool, scope, stream2, 1, "execution", ""); err != nil {
		t.Fatalf("seed event 2: %v", err)
	}

	res, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(up to latest from 0062 with data) error = %v", err)
	}
	if len(res.Applied) != 49 || res.Applied[0] != "v01.0063_planning_master" || res.Applied[48] != "v01.0111_split_origin_source_idx" {
		t.Fatalf("up from 0062 applied = %v, want 49 versions 0063..0111", res.Applied)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.requirement WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("requirement rows after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.baseline WHERE tenant_id = '`+tenant.String()+`' AND requirement_id = '`+reqID.String()+`'`); n != 1 {
		t.Errorf("baseline rows after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.change_req WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("change_req rows after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("policy rows after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = '`+tenant.String()+`' AND trace_id = ''`); n != 2 {
		t.Errorf("event rows with default empty trace_id after upgrade = %d, want 2", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'`); n != 0 {
		t.Errorf("legacy event_stream_seq_unique after upgrade = %d, want 0", n)
	}
	// A second source may start its own sequence at 1 on the same stream, and
	// trace_id round-trips on new rows.
	if err := insertTraceEvent(ctx, pool, scope, stream1, 1, "execution", "trace-abc"); err != nil {
		t.Errorf("same stream other source sequence 1 after upgrade should be allowed: %v", err)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = '`+tenant.String()+`' AND stream = '`+stream1+`' AND source = 'execution' AND seq = 1 AND trace_id = 'trace-abc'`); n != 1 {
		t.Errorf("per-source event with trace_id after upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name IN ('iteration', 'release', 'iteration_requirement', 'release_content')`); n != 4 {
		t.Errorf("planning tables after upgrade = %d, want 4", n)
	}
}

func TestV01TraceIntegrationGapAt0062RefusesAndPreservesData(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: traceIntegrationBaseVersion}); err != nil {
		t.Fatalf("Run(up to 0062) error = %v", err)
	}
	tenant := uuid.New()
	scope, reqID, _ := seedTraceIntegrationRows(t, ctx, pool, tenant)
	// Legacy interleaved per-stream allocation: api=1, execution=2 leaves a
	// per-source gap for execution that the upgrade must refuse.
	gapStream := "requirement:" + reqID.String()
	if err := insertTraceEvent(ctx, pool, scope, gapStream, 1, "api", ""); err != nil {
		t.Fatalf("seed api event: %v", err)
	}
	if err := insertTraceEvent(ctx, pool, scope, gapStream, 2, "execution", ""); err != nil {
		t.Fatalf("seed execution event: %v", err)
	}
	_, err := Run(ctx, pool, Options{Direction: Up})
	if err == nil || !strings.Contains(err.Error(), "per-source sequence gap") || !strings.Contains(err.Error(), "never renumbered") {
		t.Fatalf("upgrade with per-source gap error = %v, want per-source sequence gap refusal", err)
	}
	var appliedCount int
	var lastVersion string
	if e := pool.QueryRow(ctx, `SELECT count(*), max(version) FROM collab.schema_version`).Scan(&appliedCount, &lastVersion); e != nil || appliedCount != 62 || lastVersion != traceIntegrationBaseVersion {
		t.Errorf("ledger after refused upgrade = count:%d max:%q err=%v, want 62 / %s", appliedCount, lastVersion, e, traceIntegrationBaseVersion)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version WHERE version = 'v01.0063_planning_master'`); n != 0 {
		t.Errorf("0063 ledger rows after refused upgrade = %d, want 0", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = '`+tenant.String()+`'`); n != 2 {
		t.Errorf("event rows after refused upgrade = %d, want 2 unchanged", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.requirement WHERE tenant_id = '`+tenant.String()+`' AND id = '`+reqID.String()+`'`); n != 1 {
		t.Errorf("requirement rows after refused upgrade = %d, want 1 unchanged", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.baseline WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("baseline rows after refused upgrade = %d, want 1 unchanged", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("policy rows after refused upgrade = %d, want 1 unchanged", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'`); n != 1 {
		t.Errorf("legacy event_stream_seq_unique after refused upgrade = %d, want 1 intact", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 0 {
		t.Errorf("event_source_stream_seq_unique after refused upgrade = %d, want 0", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'`); n != 0 {
		t.Errorf("event.trace_id columns after refused upgrade = %d, want 0", n)
	}
}

func TestV01TraceIntegrationRollbackFrom0111To0062AndReupgrade(t *testing.T) {
	pool, ctx := newCollabTestPool(t)
	if _, err := Run(ctx, pool, Options{Direction: Up}); err != nil {
		t.Fatalf("Run(up) error = %v", err)
	}
	tenant := uuid.New()
	scope, reqID, _ := seedTraceIntegrationRows(t, ctx, pool, tenant)
	stream := "requirement:" + reqID.String()
	if err := insertTraceEvent(ctx, pool, scope, stream, 1, "demand", "trace-1"); err != nil {
		t.Fatalf("seed demand event: %v", err)
	}
	if err := insertTraceEvent(ctx, pool, scope, stream, 1, "execution", "trace-2"); err != nil {
		t.Fatalf("seed execution event: %v", err)
	}
	iterCols, iterVals := defaultExtras("iteration")
	if err := insertCollabRow(ctx, pool, "iteration", scope, 1, iterCols, iterVals); err != nil {
		t.Fatalf("insert iteration: %v", err)
	}

	down, err := Run(ctx, pool, Options{Direction: Down, TargetVersion: traceIntegrationBaseVersion})
	if err != nil {
		t.Fatalf("Run(down to 0062) error = %v", err)
	}
	if len(down.RolledBack) != 49 || down.RolledBack[0] != "v01.0111_split_origin_source_idx" || down.RolledBack[48] != "v01.0063_planning_master" {
		t.Fatalf("down to 0062 rolled back = %v, want 49 versions 0111..0063", down.RolledBack)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version`); n != 62 {
		t.Errorf("ledger rows after down to 0062 = %d, want 62", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name IN ('iteration', 'release', 'iteration_requirement', 'release_content')`); n != 0 {
		t.Errorf("planning tables after down to 0062 = %d, want 0", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.requirement WHERE tenant_id = '`+tenant.String()+`' AND id = '`+reqID.String()+`'`); n != 1 {
		t.Errorf("requirement rows after down to 0062 = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.baseline WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("baseline rows after down to 0062 = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.change_req WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("change_req rows after down to 0062 = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("policy rows after down to 0062 = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = '`+tenant.String()+`' AND trace_id IN ('trace-1','trace-2')`); n != 2 {
		t.Errorf("event rows after down to 0062 = %d, want 2 preserved with trace_id", n)
	}
	// 0063 down leaves trace_id and the per-source sequence constraint in place.
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'`); n != 1 {
		t.Errorf("event.trace_id columns after down to 0062 = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique after down to 0062 = %d, want 1", n)
	}

	up, err := Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(re-upgrade) error = %v", err)
	}
	if len(up.Applied) != 49 || up.Applied[0] != "v01.0063_planning_master" || up.Applied[48] != "v01.0111_split_origin_source_idx" {
		t.Fatalf("re-upgrade applied = %v, want 49 versions 0063..0111", up.Applied)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.schema_version`); n != 111 {
		t.Errorf("ledger rows after re-upgrade = %d, want 111", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = '`+tenant.String()+`' AND trace_id IN ('trace-1','trace-2')`); n != 2 {
		t.Errorf("event rows after re-upgrade = %d, want 2 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'`); n != 1 {
		t.Errorf("event.trace_id columns after re-upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'`); n != 1 {
		t.Errorf("event_source_stream_seq_unique after re-upgrade = %d, want 1", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM pg_constraint WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'`); n != 0 {
		t.Errorf("legacy event_stream_seq_unique after re-upgrade = %d, want 0", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.requirement WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("requirement rows after re-upgrade = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM collab.policy WHERE tenant_id = '`+tenant.String()+`'`); n != 1 {
		t.Errorf("policy rows after re-upgrade = %d, want 1 preserved", n)
	}
	if n := pgCountForMigrationTest(t, pool, `SELECT count(*) FROM information_schema.tables WHERE table_schema = 'collab' AND table_name IN ('iteration', 'release', 'iteration_requirement', 'release_content')`); n != 4 {
		t.Errorf("planning tables after re-upgrade = %d, want 4", n)
	}
}
