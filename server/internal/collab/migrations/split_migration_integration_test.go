package migrations

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	splitLegacyTenantID      = "10000000-0000-4000-8000-000000000001"
	splitLegacyWorkspaceID   = "10000000-0000-4000-8000-000000000002"
	splitLegacyProjectID     = "10000000-0000-4000-8000-000000000003"
	splitLegacyRequirementID = "20000000-0000-4000-8000-000000000001"
	splitLegacyBaselineID    = "21000000-0000-4000-8000-000000000001"
	splitLegacyUserID        = "50000000-0000-4000-8000-000000000001"

	splitTestTargetBefore = "v01.0107_acceptance"
)

type legacyTableDigest struct {
	Rows   int64
	Digest string
}

func splitTableNames() []string {
	return []string{"split_batch", "split_node", "split_attempt", "split_receipt", "split_origin", "split_policy", "split_progress"}
}

func legacyTablesForSnapshot(t *testing.T) []string {
	t.Helper()
	var tables []string
	for _, table := range collabTableNamesForTest() {
		if strings.HasPrefix(table, "split_") {
			continue
		}
		tables = append(tables, table)
	}
	if len(tables) != 38 {
		t.Fatalf("legacy table count = %d, want 38", len(tables))
	}
	return tables
}

func snapshotLegacyTables(t *testing.T, ctx context.Context, pool *pgxpool.Pool) map[string]legacyTableDigest {
	t.Helper()
	snapshot := map[string]legacyTableDigest{}
	for _, table := range legacyTablesForSnapshot(t) {
		var digest legacyTableDigest
		query := fmt.Sprintf(
			"SELECT count(*), md5(coalesce(string_agg(t::text, E'\\n' ORDER BY t::text), '')) FROM collab.%s t",
			table,
		)
		if err := pool.QueryRow(ctx, query).Scan(&digest.Rows, &digest.Digest); err != nil {
			t.Fatalf("snapshot legacy table %s: %v", table, err)
		}
		snapshot[table] = digest
	}
	return snapshot
}

func loadSplitLegacyFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	raw, err := os.ReadFile("testdata/split_01_legacy_fixture.sql")
	if err != nil {
		t.Fatalf("read legacy fixture: %v", err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection for fixture: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Conn().PgConn().Exec(ctx, string(raw)).ReadAll(); err != nil {
		t.Fatalf("load legacy fixture: %v", err)
	}
}

func assertMigrationVersions(t *testing.T, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("versions = %v, want %v", got, want)
	}
}

func ledgerVersionCount(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int {
	t.Helper()
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab.schema_version").Scan(&count); err != nil {
		t.Fatalf("count schema_version: %v", err)
	}
	return count
}

func splitObjectCounts(t *testing.T, ctx context.Context, pool *pgxpool.Pool) (tables, indexes, triggers, functions int) {
	t.Helper()
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'collab' AND table_type = 'BASE TABLE' AND table_name LIKE 'split_%'
	`).Scan(&tables); err != nil {
		t.Fatalf("count split tables: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'collab' AND c.relkind = 'i'
		  AND c.relname IN ('split_attempt_run_idx', 'split_origin_target_idx', 'split_origin_source_idx')
	`).Scan(&indexes); err != nil {
		t.Fatalf("count split indexes: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_trigger tg
		JOIN pg_class c ON c.oid = tg.tgrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'collab' AND NOT tg.tgisinternal
		  AND tg.tgname IN (
		      'split_node_parent_check', 'split_node_guard',
		      'split_attempt_batch_check', 'split_receipt_batch_check', 'split_origin_batch_check'
		  )
	`).Scan(&triggers); err != nil {
		t.Fatalf("count split triggers: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM pg_proc p
		JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname = 'collab'
		  AND p.proname IN ('validate_split_node_parent', 'split_node_guard', 'validate_split_batch_reference')
	`).Scan(&functions); err != nil {
		t.Fatalf("count split functions: %v", err)
	}
	return tables, indexes, triggers, functions
}

func splitTestID(n int) string {
	return fmt.Sprintf("a1000000-0000-4000-8000-%012d", n)
}

func insertSplitBatchRow(ctx context.Context, pool *pgxpool.Pool, id, status string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			actor, source_kind, source_id, source_rev, baseline_id, template_rev,
			snapshot_hash, steps, status, tree_hash, confirmed_by, confirmed_at, result
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$6, 'requirement', $7, 5, $8, 1,
			'hash', '[{"kind":"epic","agent_id":null}]'::jsonb, $9,
			CASE WHEN $9 = 'committed' THEN 'treehash' ELSE '' END,
			CASE WHEN $9 = 'committed' THEN $6::uuid ELSE NULL END,
			CASE WHEN $9 = 'committed' THEN '2026-12-10T00:00:00Z'::timestamptz ELSE NULL END,
			CASE WHEN $9 = 'committed' THEN '[]'::jsonb ELSE NULL END
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, splitLegacyRequirementID, splitLegacyBaselineID, status)
	return err
}

func insertSplitBatchInScope(ctx context.Context, pool *pgxpool.Pool, id, tenantID, workspaceID, projectID string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			actor, source_kind, source_id, source_rev, baseline_id, template_rev,
			snapshot_hash, steps, status, tree_hash, confirmed_by, confirmed_at, result
		) VALUES (
			$1, $2, 'project', $3, $4, $4,
			1, $5, $5, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$5, 'requirement', $6, 5, $7, 1,
			'hash', '[{"kind":"epic","agent_id":null}]'::jsonb, 'review', '', NULL, NULL, NULL
		)
	`, id, tenantID, workspaceID, projectID, splitLegacyUserID, splitLegacyRequirementID, splitLegacyBaselineID)
	return err
}

func insertSplitNodeRow(ctx context.Context, pool *pgxpool.Pool, id, batchID, localID string, parent *string, kind string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_node (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			batch_id, local_id, parent_local_id, kind, fields, reason
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$7, $8, $9, $10, '{"title":"Node"}'::jsonb, 'reason'
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, batchID, localID, parent, kind)
	return err
}

func insertSplitAttemptRow(ctx context.Context, pool *pgxpool.Pool, id, batchID, step string, attempt int) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			batch_id, step, attempt, agent_id, input_hash, status, deadline
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$7, $8, $9, '30000000-0000-4000-8000-000000000001', 'input-hash', 'succeeded',
			'2026-12-10T00:05:00Z'
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, batchID, step, attempt)
	return err
}

func insertSplitReceiptRow(ctx context.Context, pool *pgxpool.Pool, id, operation, key string) error {
	return insertSplitReceiptRowWithBatch(ctx, pool, id, operation, key, nil)
}

func insertSplitReceiptRowWithBatch(ctx context.Context, pool *pgxpool.Pool, id, operation, key string, batchID *string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_receipt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			actor, operation, key, request_hash, batch_id
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$6, $7, $8, 'request-hash', $9
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, operation, key, batchID)
	return err
}

func insertSplitOriginRow(ctx context.Context, pool *pgxpool.Pool, id, parentID, kind, fingerprint, targetID, batchID, localID string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_origin (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			parent_kind, parent_id, baseline_id, kind, fingerprint, target_id, batch_id, local_id
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			'requirement', $7, $8, $9, $10, $11, $12, $13
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, parentID, splitLegacyBaselineID, kind, fingerprint, targetID, batchID, localID)
	return err
}

func insertSplitPolicyRow(ctx context.Context, pool *pgxpool.Pool, id, templateID string, rev int) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_policy (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			template_id, config
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			$6, $7, $7, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$8, '{"enabled":true}'::jsonb
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		rev, splitLegacyUserID, templateID)
	return err
}

func insertSplitProgressRow(ctx context.Context, pool *pgxpool.Pool, id, kind, subjectID, value string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_progress (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			kind, subject_id, baseline_id, value, policy_rev
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-10T00:00:00Z', '2026-12-10T00:00:00Z',
			$7, $8, $9, $10, 1
		)
	`, id, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, kind, subjectID, splitLegacyBaselineID, value)
	return err
}

func TestV01SplitIncrementalMigrationPreservesLegacyDataAndManualLinks(t *testing.T) {
	pool, ctx := newCollabTestPool(t)

	// Start at the last pre-split version and seed legacy manual data.
	result, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: splitTestTargetBefore})
	if err != nil {
		t.Fatalf("Run(up to pre-split) error = %v", err)
	}
	if len(result.Applied) != 107 || result.Applied[len(result.Applied)-1] != splitTestTargetBefore {
		t.Fatalf("pre-split applied = %d versions, last=%q", len(result.Applied), result.Applied[len(result.Applied)-1])
	}
	if got := ledgerVersionCount(t, ctx, pool); got != 107 {
		t.Fatalf("pre-split ledger count = %d, want 107", got)
	}
	if tables, indexes, triggers, functions := splitObjectCounts(t, ctx, pool); tables != 0 || indexes != 0 || triggers != 0 || functions != 0 {
		t.Fatalf("split objects exist before split_01: tables=%d indexes=%d triggers=%d functions=%d", tables, indexes, triggers, functions)
	}

	loadSplitLegacyFixture(t, ctx, pool)
	seeded := snapshotLegacyTables(t, ctx, pool)
	wantSeededRows := map[string]int64{
		"template": 1, "requirement": 1, "baseline": 1, "epic": 2, "solution": 3,
		"story": 2, "work_link": 3, "evidence": 2,
	}
	for table, wantRows := range wantSeededRows {
		if got := seeded[table].Rows; got != wantRows {
			t.Fatalf("seeded %s rows = %d, want %d", table, got, wantRows)
		}
	}

	// Apply the incremental split_01 and split_d7m1 migrations: two table
	// migrations and three single-statement concurrent index migrations.
	result, err = Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(up split_01) error = %v", err)
	}
	assertMigrationVersions(t, result.Applied, []string{
		"v01.0108_split_01",
		"v01.0109_split_attempt_run_idx",
		"v01.0110_split_origin_target_idx",
		"v01.0111_split_origin_source_idx",
		"v01.0112_split_d7m1",
	})
	if len(result.RolledBack) != 0 {
		t.Fatalf("split_01 up rolled back = %v, want empty", result.RolledBack)
	}
	if got := ledgerVersionCount(t, ctx, pool); got != 112 {
		t.Fatalf("ledger count after split_01 = %d, want 112", got)
	}
	if tables, indexes, triggers, functions := splitObjectCounts(t, ctx, pool); tables != 8 || indexes != 3 || triggers != 5 || functions != 3 {
		t.Fatalf("split objects after split_01: tables=%d indexes=%d triggers=%d functions=%d", tables, indexes, triggers, functions)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seeded) {
		t.Fatal("legacy data changed after applying split_01")
	}
	for _, table := range splitTableNames() {
		var count int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab."+table).Scan(&count); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("%s has %d rows after migration, want 0", table, count)
		}
	}

	// Split table constraints and trigger behavior.
	batch1 := splitTestID(1)
	if err := insertSplitBatchRow(ctx, pool, batch1, "review"); err != nil {
		t.Fatalf("insert review batch: %v", err)
	}
	e1 := "e1"
	if err := insertSplitNodeRow(ctx, pool, splitTestID(11), batch1, "e1", nil, "epic"); err != nil {
		t.Fatalf("insert root node: %v", err)
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(12), batch1, "s1", &e1, "story"); err != nil {
		t.Fatalf("insert child node: %v", err)
	}
	if err := insertSplitAttemptRow(ctx, pool, splitTestID(21), batch1, "epic", 1); err != nil {
		t.Fatalf("insert attempt: %v", err)
	}
	if err := insertSplitAttemptRow(ctx, pool, splitTestID(22), batch1, "epic", 1); err == nil {
		t.Fatal("duplicate attempt accepted")
	} else {
		assertPgError(t, err, "23505", "split_attempt_batch_step_attempt_unique")
	}
	if err := insertSplitAttemptRow(ctx, pool, splitTestID(23), batch1, "epic", 0); err == nil {
		t.Fatal("non-positive attempt accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_attempt_positive_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET step = 'task' WHERE id = $1`, splitTestID(21)); err == nil {
		t.Fatal("invalid attempt step accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_step_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET status = 'queued' WHERE id = $1`, splitTestID(21)); err == nil {
		t.Fatal("invalid attempt status accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_status_check")
	}

	// Attempts must reference an existing batch in the same tenant and scope.
	otherScopeBatch := splitTestID(6)
	if err := insertSplitBatchInScope(ctx, pool, otherScopeBatch, splitLegacyTenantID, splitLegacyWorkspaceID, "10000000-0000-4000-8000-000000000004"); err != nil {
		t.Fatalf("insert same-tenant other-scope batch: %v", err)
	}
	crossTenantBatch := splitTestID(7)
	if err := insertSplitBatchInScope(ctx, pool, crossTenantBatch, "10000000-0000-4000-8000-000000000009", "10000000-0000-4000-8000-00000000000a", "10000000-0000-4000-8000-00000000000b"); err != nil {
		t.Fatalf("insert cross-tenant batch: %v", err)
	}
	for i, tc := range []struct {
		name    string
		batchID string
	}{
		{"missing", splitTestID(999)},
		{"other scope", otherScopeBatch},
		{"other tenant", crossTenantBatch},
	} {
		if err := insertSplitAttemptRow(ctx, pool, splitTestID(24+i), tc.batchID, "story", 1); err == nil {
			t.Fatalf("attempt with %s batch accepted", tc.name)
		} else {
			assertPgError(t, err, "23503", "")
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET batch_id = $2 WHERE id = $1`, splitTestID(21), otherScopeBatch); err == nil {
		t.Fatal("attempt moved to cross-scope batch accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}

	// Node parent trigger: absent parent and cross-batch parent both fail.
	missingParent := "missing"
	if err := insertSplitNodeRow(ctx, pool, splitTestID(13), batch1, "s-missing", &missingParent, "story"); err == nil {
		t.Fatal("node with missing parent accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}
	batch2 := splitTestID(2)
	if err := insertSplitBatchRow(ctx, pool, batch2, "review"); err != nil {
		t.Fatalf("insert second review batch: %v", err)
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(14), batch2, "s-cross", &e1, "story"); err == nil {
		t.Fatal("node with cross-batch parent accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM collab.split_node WHERE id = $1`, splitTestID(11)); err == nil {
		t.Fatal("deleting a parent with children accepted")
	} else {
		assertPgError(t, err, "23514", "")
		if !strings.Contains(err.Error(), "has child nodes") {
			t.Errorf("orphan prevention error = %v, want child node message", err)
		}
	}
	var remainingInBatch int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id = $1`, batch1).Scan(&remainingInBatch); err != nil {
		t.Fatalf("count remaining nodes after rejected delete: %v", err)
	}
	if remainingInBatch != 2 {
		t.Fatalf("nodes in batch after rejected parent delete = %d, want 2", remainingInBatch)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_node SET local_id = 'renamed' WHERE id = $1`, splitTestID(11)); err == nil {
		t.Fatal("renaming a parent with children accepted")
	} else {
		assertPgError(t, err, "23514", "")
		if !strings.Contains(err.Error(), "has child nodes") {
			t.Errorf("parent rename prevention error = %v, want child node message", err)
		}
	}
	var parentLocalID string
	if err := pool.QueryRow(ctx, `SELECT local_id FROM collab.split_node WHERE id = $1`, splitTestID(11)).Scan(&parentLocalID); err != nil {
		t.Fatalf("read parent local_id after rejected rename: %v", err)
	}
	if parentLocalID != "e1" {
		t.Fatalf("parent local_id after rejected rename = %q, want e1", parentLocalID)
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(15), batch2, "self", nil, "epic"); err != nil {
		t.Fatalf("insert node before self-parent update: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_node SET parent_local_id = 'self' WHERE id = $1`, splitTestID(15)); err == nil {
		t.Fatal("self-parent node accepted")
	} else {
		assertPgError(t, err, "23514", "split_node_parent_not_self_check")
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(16), splitTestID(999), "root", nil, "epic"); err == nil {
		t.Fatal("node in missing batch accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(17), batch2, "e1", nil, "epic"); err != nil {
		t.Fatalf("same local_id in a different batch rejected: %v", err)
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(18), batch1, "e1", nil, "epic"); err == nil {
		t.Fatal("duplicate local_id accepted")
	} else {
		assertPgError(t, err, "23505", "split_node_batch_local_unique")
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(19), batch1, "bad", nil, "task"); err == nil {
		t.Fatal("invalid node kind accepted")
	} else {
		assertPgError(t, err, "23514", "split_node_kind_check")
	}

	// Committed batches reject unconfirmed commit and freeze nodes.
	unconfirmed := splitTestID(3)
	if err := insertSplitBatchRow(ctx, pool, unconfirmed, "review"); err != nil {
		t.Fatalf("insert unconfirmed batch: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET status = 'committed', tree_hash = 'treehash', result = '[]'::jsonb WHERE id = $1`, unconfirmed); err == nil {
		t.Fatal("committed batch without confirmation accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_committed_check")
	}
	committed := splitTestID(4)
	if err := insertSplitBatchRow(ctx, pool, committed, "review"); err != nil {
		t.Fatalf("insert batch to commit: %v", err)
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(31), committed, "e1", nil, "epic"); err != nil {
		t.Fatalf("insert node before commit: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE collab.split_batch
		SET status = 'committed', tree_hash = 'treehash',
		    confirmed_by = $2, confirmed_at = '2026-12-10T00:00:00Z', result = '[]'::jsonb
		WHERE id = $1
	`, committed, splitLegacyUserID); err != nil {
		t.Fatalf("commit batch: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_node SET reason = 'changed' WHERE id = $1`, splitTestID(31)); err == nil {
		t.Fatal("node update in committed batch accepted")
	} else {
		assertPgError(t, err, "23514", "")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM collab.split_node WHERE id = $1`, splitTestID(31)); err == nil {
		t.Fatal("node delete in committed batch accepted")
	} else {
		assertPgError(t, err, "23514", "")
	}
	if err := insertSplitNodeRow(ctx, pool, splitTestID(32), committed, "s1", nil, "story"); err == nil {
		t.Fatal("node insert into committed batch accepted")
	} else {
		assertPgError(t, err, "23514", "")
	}
	reviewTarget := splitTestID(5)
	if err := insertSplitBatchRow(ctx, pool, reviewTarget, "review"); err != nil {
		t.Fatalf("insert review batch for freeze bypass check: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE collab.split_node
		SET batch_id = $2, parent_local_id = NULL, local_id = 'moved'
		WHERE id = $1
	`, splitTestID(31), reviewTarget); err == nil {
		t.Fatal("moving a committed batch node to a review batch accepted")
	} else {
		assertPgError(t, err, "23514", "")
		if !strings.Contains(err.Error(), "immutable") {
			t.Errorf("freeze bypass error = %v, want immutable message", err)
		}
	}
	var movedBatchID, movedLocalID, movedReason string
	var movedParent *string
	if err := pool.QueryRow(ctx, `
		SELECT batch_id::text, local_id, parent_local_id, reason
		FROM collab.split_node WHERE id = $1
	`, splitTestID(31)).Scan(&movedBatchID, &movedLocalID, &movedParent, &movedReason); err != nil {
		t.Fatalf("read committed node after rejected move: %v", err)
	}
	if movedBatchID != committed || movedLocalID != "e1" || movedParent != nil || movedReason != "reason" {
		t.Fatalf("committed node changed after rejected move: batch=%s local=%s parent=%v reason=%q", movedBatchID, movedLocalID, movedParent, movedReason)
	}
	var movedRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id = $1`, reviewTarget).Scan(&movedRows); err != nil {
		t.Fatalf("count nodes in review target batch: %v", err)
	}
	if movedRows != 0 {
		t.Fatalf("nodes in review target batch = %d, want 0", movedRows)
	}

	// Batch shape checks.
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET source_kind = 'task' WHERE id = $1`, batch2); err == nil {
		t.Fatal("invalid source_kind accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_source_kind_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET status = 'queued' WHERE id = $1`, batch2); err == nil {
		t.Fatal("invalid batch status accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_status_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET scope_kind = 'tenant' WHERE id = $1`, batch2); err == nil {
		t.Fatal("invalid scope accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_scope_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET snapshot_hash = ' ' WHERE id = $1`, batch2); err == nil {
		t.Fatal("blank snapshot_hash accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_snapshot_hash_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET steps = '{}'::jsonb WHERE id = $1`, batch2); err == nil {
		t.Fatal("non-array steps accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_steps_array_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET result = '{}'::jsonb WHERE id = $1`, batch2); err == nil {
		t.Fatal("non-array result accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_result_array_check")
	}

	// Receipt uniqueness.
	if err := insertSplitReceiptRow(ctx, pool, splitTestID(41), "create_batch", "key-1"); err != nil {
		t.Fatalf("insert receipt: %v", err)
	}
	if err := insertSplitReceiptRow(ctx, pool, splitTestID(42), "create_batch", "key-1"); err == nil {
		t.Fatal("duplicate receipt accepted")
	} else {
		assertPgError(t, err, "23505", "split_receipt_actor_operation_key_unique")
	}
	if err := insertSplitReceiptRowWithBatch(ctx, pool, splitTestID(43), "create_batch_with_batch", "key-batch", &batch1); err != nil {
		t.Fatalf("insert receipt with same-scope batch: %v", err)
	}
	for i, tc := range []struct {
		name    string
		batchID string
	}{
		{"missing", splitTestID(998)},
		{"other scope", otherScopeBatch},
		{"other tenant", crossTenantBatch},
	} {
		batchID := tc.batchID
		if err := insertSplitReceiptRowWithBatch(ctx, pool, splitTestID(44+i), "create_batch_ref", fmt.Sprintf("key-ref-%d", i), &batchID); err == nil {
			t.Fatalf("receipt with %s batch accepted", tc.name)
		} else {
			assertPgError(t, err, "23503", "")
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_receipt SET batch_id = $2 WHERE id = $1`, splitTestID(43), otherScopeBatch); err == nil {
		t.Fatal("receipt moved to cross-scope batch accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}

	// Origin uniqueness on parent fingerprint and batch/local.
	if err := insertSplitOriginRow(ctx, pool, splitTestID(51), splitLegacyRequirementID, "epic", "fp-1", splitTestID(61), batch1, "e1"); err != nil {
		t.Fatalf("insert origin: %v", err)
	}
	if err := insertSplitOriginRow(ctx, pool, splitTestID(52), splitLegacyRequirementID, "epic", "fp-1", splitTestID(62), batch1, "e2"); err == nil {
		t.Fatal("duplicate origin fingerprint accepted")
	} else {
		assertPgError(t, err, "23505", "split_origin_parent_unique")
	}
	if err := insertSplitOriginRow(ctx, pool, splitTestID(53), splitLegacyRequirementID, "epic", "fp-2", splitTestID(63), batch1, "e1"); err == nil {
		t.Fatal("duplicate origin batch/local accepted")
	} else {
		assertPgError(t, err, "23505", "split_origin_batch_local_unique")
	}
	if err := insertSplitOriginRow(ctx, pool, splitTestID(54), splitLegacyRequirementID, "requirement", "fp-3", splitTestID(64), batch1, "e3"); err == nil {
		t.Fatal("invalid origin kind accepted")
	} else {
		assertPgError(t, err, "23514", "split_origin_kind_check")
	}
	for i, tc := range []struct {
		name    string
		batchID string
	}{
		{"missing", splitTestID(997)},
		{"other scope", otherScopeBatch},
		{"other tenant", crossTenantBatch},
	} {
		if err := insertSplitOriginRow(
			ctx, pool, splitTestID(55+i), splitLegacyRequirementID, "epic",
			fmt.Sprintf("fp-ref-%d", i), splitTestID(65+i), tc.batchID, fmt.Sprintf("er-%d", i),
		); err == nil {
			t.Fatalf("origin with %s batch accepted", tc.name)
		} else {
			assertPgError(t, err, "23503", "")
		}
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_origin SET batch_id = $2 WHERE id = $1`, splitTestID(51), otherScopeBatch); err == nil {
		t.Fatal("origin moved to cross-scope batch accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}

	// Policy uniqueness per template version and config shape.
	templateID := "11000000-0000-4000-8000-000000000001"
	if err := insertSplitPolicyRow(ctx, pool, splitTestID(71), templateID, 1); err != nil {
		t.Fatalf("insert policy: %v", err)
	}
	if err := insertSplitPolicyRow(ctx, pool, splitTestID(72), templateID, 1); err == nil {
		t.Fatal("duplicate policy for template version accepted")
	} else {
		assertPgError(t, err, "23505", "split_policy_template_rev_unique")
	}
	if err := insertSplitPolicyRow(ctx, pool, splitTestID(73), templateID, 2); err != nil {
		t.Fatalf("second policy version for template rejected: %v", err)
	}
	if err := insertSplitPolicyRow(ctx, pool, splitTestID(74), templateID, 2); err == nil {
		t.Fatal("duplicate policy for second template version accepted")
	} else {
		assertPgError(t, err, "23505", "split_policy_template_rev_unique")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_policy SET config = '[]'::jsonb WHERE id = $1`, splitTestID(71)); err == nil {
		t.Fatal("non-object policy config accepted")
	} else {
		assertPgError(t, err, "23514", "split_policy_config_object_check")
	}

	// Progress target uniqueness and value checks.
	if err := insertSplitProgressRow(ctx, pool, splitTestID(81), "requirement", splitLegacyRequirementID, "in_progress"); err != nil {
		t.Fatalf("insert progress: %v", err)
	}
	if err := insertSplitProgressRow(ctx, pool, splitTestID(82), "requirement", splitLegacyRequirementID, "done"); err == nil {
		t.Fatal("duplicate progress target accepted")
	} else {
		assertPgError(t, err, "23505", "split_progress_target_unique")
	}
	if err := insertSplitProgressRow(ctx, pool, splitTestID(83), "requirement", splitTestID(900), "unknown"); err == nil {
		t.Fatal("invalid progress value accepted")
	} else {
		assertPgError(t, err, "23514", "split_progress_value_check")
	}
	if err := insertSplitProgressRow(ctx, pool, splitTestID(84), "story", splitTestID(901), "done"); err == nil {
		t.Fatal("invalid progress kind accepted")
	} else {
		assertPgError(t, err, "23514", "split_progress_kind_check")
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seeded) {
		t.Fatal("legacy data changed while writing split tables")
	}

	// Roll split_01 back to the pre-split version: split objects disappear and
	// legacy data remains byte-for-byte identical.
	result, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: splitTestTargetBefore})
	if err != nil {
		t.Fatalf("Run(down split_01) error = %v", err)
	}
	assertMigrationVersions(t, result.RolledBack, []string{
		"v01.0112_split_d7m1",
		"v01.0111_split_origin_source_idx",
		"v01.0110_split_origin_target_idx",
		"v01.0109_split_attempt_run_idx",
		"v01.0108_split_01",
	})
	if len(result.Applied) != 0 {
		t.Fatalf("split_01 down applied = %v, want empty", result.Applied)
	}
	if got := ledgerVersionCount(t, ctx, pool); got != 107 {
		t.Fatalf("ledger count after down = %d, want 107", got)
	}
	if tables, indexes, triggers, functions := splitObjectCounts(t, ctx, pool); tables != 0 || indexes != 0 || triggers != 0 || functions != 0 {
		t.Fatalf("split objects after down: tables=%d indexes=%d triggers=%d functions=%d", tables, indexes, triggers, functions)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seeded) {
		t.Fatal("legacy data changed after rolling back split_01")
	}

	// Re-apply split_01 and confirm idempotent schema restoration and unchanged
	// legacy data.
	result, err = Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(re-up split_01) error = %v", err)
	}
	assertMigrationVersions(t, result.Applied, []string{
		"v01.0108_split_01",
		"v01.0109_split_attempt_run_idx",
		"v01.0110_split_origin_target_idx",
		"v01.0111_split_origin_source_idx",
		"v01.0112_split_d7m1",
	})
	if got := ledgerVersionCount(t, ctx, pool); got != 112 {
		t.Fatalf("ledger count after re-up = %d, want 112", got)
	}
	if tables, indexes, triggers, functions := splitObjectCounts(t, ctx, pool); tables != 8 || indexes != 3 || triggers != 5 || functions != 3 {
		t.Fatalf("split objects after re-up: tables=%d indexes=%d triggers=%d functions=%d", tables, indexes, triggers, functions)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seeded) {
		t.Fatal("legacy data changed after re-applying split_01")
	}

	// Legacy manual create/link still works after split_01 is present.
	newEpic := "81000000-0000-4000-8000-000000000003"
	newSolution := "60000000-0000-4000-8000-000000000004"
	newStory := "82000000-0000-4000-8000-000000000003"
	newPrimaryLink := "83000000-0000-4000-8000-000000000004"
	newIterationLink := "83000000-0000-4000-8000-000000000005"
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.epic (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			code, title, state, baseline_id, requirement_id
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-11T08:00:00Z', '2026-12-11T08:00:00Z',
			'EP-3', 'Manual epic', 'draft', $7, $8
		)
	`, newEpic, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, splitLegacyBaselineID, splitLegacyRequirementID); err != nil {
		t.Fatalf("manual epic insert: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.solution (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			epic_id, type, no, tag, reason
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-11T08:05:00Z', '2026-12-11T08:05:00Z',
			$7, 'product', 'S1', 'draft', 'Manual solution'
		)
	`, newSolution, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, newEpic); err != nil {
		t.Fatalf("manual solution insert: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.story (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			epic_id, type, title, state, owner_type, owner_id, solution_refs_json, baseline_id
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-11T08:10:00Z', '2026-12-11T08:10:00Z',
			$7, 'user_story', 'Manual story', 'draft', 'user', $6, $8, $9
		)
	`, newStory, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, newEpic, []string{newSolution}, splitLegacyBaselineID); err != nil {
		t.Fatalf("manual story insert: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.work_link (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			story_id, issue_id, is_primary
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-11T08:15:00Z', '2026-12-11T08:15:00Z',
			$7, '84000000-0000-4000-8000-000000000003', true
		)
	`, newPrimaryLink, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, newStory); err != nil {
		t.Fatalf("manual primary work_link insert: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.work_link (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			story_id, iteration_id, is_primary
		) VALUES (
			$1, $2, 'project', $3, $4, $5,
			1, $6, $6, '2026-12-11T08:20:00Z', '2026-12-11T08:20:00Z',
			$7, '85000000-0000-4000-8000-000000000002', false
		)
	`, newIterationLink, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyProjectID,
		splitLegacyUserID, newStory); err != nil {
		t.Fatalf("manual iteration work_link insert: %v", err)
	}
	for table, wantRows := range map[string]int64{"epic": 3, "solution": 4, "story": 3, "work_link": 5, "evidence": 2} {
		var count int64
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM collab."+table).Scan(&count); err != nil {
			t.Fatalf("count %s after manual create: %v", table, err)
		}
		if count != wantRows {
			t.Errorf("%s rows after manual create = %d, want %d", table, count, wantRows)
		}
	}
	var linked int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM collab.work_link wl
		JOIN collab.story st ON st.tenant_id = wl.tenant_id AND st.id = wl.story_id
		WHERE wl.story_id = $1 AND wl.is_primary AND wl.issue_id = '84000000-0000-4000-8000-000000000003'
		  AND st.epic_id = $2 AND st.title = 'Manual story'
	`, newStory, newEpic).Scan(&linked); err != nil {
		t.Fatalf("read manual link: %v", err)
	}
	if linked != 1 {
		t.Fatalf("manual primary link rows = %d, want 1", linked)
	}
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM collab.work_link
		WHERE story_id = $1 AND iteration_id = '85000000-0000-4000-8000-000000000002' AND NOT is_primary
	`, newStory).Scan(&linked); err != nil {
		t.Fatalf("read manual iteration link: %v", err)
	}
	if linked != 1 {
		t.Fatalf("manual iteration link rows = %d, want 1", linked)
	}

	// Remove only the rows created by this manual-flow check; legacy fixture
	// data and its snapshot must return to the exact seeded state.
	if _, err := pool.Exec(ctx, "DELETE FROM collab.work_link WHERE id IN ($1, $2)", newPrimaryLink, newIterationLink); err != nil {
		t.Fatalf("cleanup manual work_links: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM collab.story WHERE id = $1", newStory); err != nil {
		t.Fatalf("cleanup manual story: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM collab.solution WHERE id = $1", newSolution); err != nil {
		t.Fatalf("cleanup manual solution: %v", err)
	}
	if _, err := pool.Exec(ctx, "DELETE FROM collab.epic WHERE id = $1", newEpic); err != nil {
		t.Fatalf("cleanup manual epic: %v", err)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seeded) {
		t.Fatal("legacy fixture data changed after manual create/link round-trip")
	}
}
