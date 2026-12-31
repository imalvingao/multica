package migrations

import (
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	k0ExternalCallID = "c0000000-0000-4000-8000-000000000001"
	k0ExternalBatch  = "b0000000-0000-4000-8000-000000000001"
	k0ExternalTry    = "b0000000-0000-4000-8000-000000000021"
	k0OldBatch       = "b0000000-0000-4000-8000-000000000002"
	k0OldAttempt     = "b0000000-0000-4000-8000-000000000022"
	k0OldNode        = "b0000000-0000-4000-8000-000000000023"
	k0OldReceipt     = "b0000000-0000-4000-8000-000000000024"
	k0OldOrigin      = "b0000000-0000-4000-8000-000000000025"
	k0ExternalOther  = "b0000000-0000-4000-8000-000000000031"
)

func snapshotSplitData(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tables []string) map[string]legacyTableDigest {
	t.Helper()
	snapshot := map[string]legacyTableDigest{}
	for _, table := range tables {
		var digest legacyTableDigest
		query := fmt.Sprintf(
			"SELECT count(*), md5(coalesce(string_agg(t::text, E'\\n' ORDER BY t::text), '')) FROM collab.%s t",
			table,
		)
		if err := pool.QueryRow(ctx, query).Scan(&digest.Rows, &digest.Digest); err != nil {
			t.Fatalf("snapshot split table %s: %v", table, err)
		}
		snapshot[table] = digest
	}
	return snapshot
}

func insertSplitExternalBatchRow(ctx context.Context, pool *pgxpool.Pool, id, tenantID, workspaceID, projectID, generation string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			actor, source_kind, source_id, source_rev, baseline_id, template_rev,
			snapshot_hash, steps, status, tree_hash, executor, generation
		) VALUES (
			$1, $2, 'project', $3, $4, $4,
			1, $5, $5, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z',
			$5, 'requirement', $6, 5, $7, 1,
			'hash-ext', '[{"kind":"epic","profile_id":"p1","generation":2,"model":"model-ext","template_digest":"digest-ext","policy_rev":3}]'::jsonb,
			'review', '', 'external', $8::bigint
		)
	`, id, tenantID, workspaceID, projectID, splitLegacyUserID, splitLegacyRequirementID, splitLegacyBaselineID, generation)
	return err
}

func insertSplitExternalAttemptRow(
	ctx context.Context, pool *pgxpool.Pool,
	id, batchID, tenantID, workspaceID, projectID, step, profile, callID string,
	attempt int, taskID *string,
) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			batch_id, step, attempt, agent_id, task_id, run_id, input_hash, status, deadline,
			executor, profile_id, generation, model, template_digest, policy_rev, call_id
		) VALUES (
			$1, $2, 'project', $3, $4, $4,
			1, $5, $5, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z',
			$6, $7, $8, '30000000-0000-4000-8000-000000000001', $9, NULL, 'input-hash-ext', 'pending',
			'2026-12-15T00:05:00Z',
			'external', $10, 2, 'model-ext', 'digest-ext', 3, $11::uuid
		)
	`, id, tenantID, workspaceID, projectID, splitLegacyUserID, batchID, step, attempt, taskID, profile, callID)
	return err
}

// TestV01SplitD7m1K0UpgradeWithOldBatchReadWriteSamplesAndDown is the K0
// acceptance scenario: an isolated PostgreSQL database starts at 0111 with an
// old local batch, upgrades through 0112, reads old rows as local generation 0,
// writes new external samples with unique call ids, scope and historical
// references, and only rolls down after new samples are cleared while the
// pre-up old data stays identical.
func TestV01SplitD7m1K0UpgradeWithOldBatchReadWriteSamplesAndDown(t *testing.T) {
	pool, ctx := newCollabTestPool(t)

	// Reach the last migration before D7m1 and seed legacy business data plus
	// an old local batch/attempt and its historical references.
	result, err := Run(ctx, pool, Options{Direction: Up, TargetVersion: "v01.0111_split_origin_source_idx"})
	if err != nil {
		t.Fatalf("Run(up to 0111) error = %v", err)
	}
	if len(result.Applied) == 0 || result.Applied[len(result.Applied)-1] != "v01.0111_split_origin_source_idx" {
		t.Fatalf("up to 0111 applied = %v", result.Applied)
	}
	if got := ledgerVersionCount(t, ctx, pool); got != 111 {
		t.Fatalf("ledger count at 0111 = %d, want 111", got)
	}
	loadSplitLegacyFixture(t, ctx, pool)
	seededLegacy := snapshotLegacyTables(t, ctx, pool)
	if err := insertSplitBatchRow(ctx, pool, k0OldBatch, "review"); err != nil {
		t.Fatalf("insert old batch at 0111: %v", err)
	}
	if err := insertSplitAttemptRow(ctx, pool, k0OldAttempt, k0OldBatch, "epic", 1); err != nil {
		t.Fatalf("insert old attempt at 0111: %v", err)
	}
	if err := insertSplitNodeRow(ctx, pool, k0OldNode, k0OldBatch, "e1", nil, "epic"); err != nil {
		t.Fatalf("insert old node at 0111: %v", err)
	}
	oldBatchID := k0OldBatch
	if err := insertSplitReceiptRowWithBatch(ctx, pool, k0OldReceipt, "create_batch", "k0-old-key", &oldBatchID); err != nil {
		t.Fatalf("insert old receipt at 0111: %v", err)
	}
	if err := insertSplitOriginRow(ctx, pool, k0OldOrigin, splitLegacyRequirementID, "epic", "k0-fp", splitLegacyBaselineID, k0OldBatch, "e1"); err != nil {
		t.Fatalf("insert old origin at 0111: %v", err)
	}
	oldSplitBefore := snapshotSplitData(t, ctx, pool, splitTableNames())
	if oldSplitBefore["split_batch"].Rows != 1 || oldSplitBefore["split_attempt"].Rows != 1 {
		t.Fatalf("old split seed rows = %+v", oldSplitBefore)
	}
	t.Logf("K0 at 0111: ledger=%d old_batch_rows=%d old_attempt_rows=%d legacy_batch_rows=%d",
		ledgerVersionCount(t, ctx, pool), oldSplitBefore["split_batch"].Rows, oldSplitBefore["split_attempt"].Rows, seededLegacy["epic"].Rows)

	// Upgrade to D7m1 only.
	result, err = Run(ctx, pool, Options{Direction: Up})
	if err != nil {
		t.Fatalf("Run(up 0112) error = %v", err)
	}
	assertMigrationVersions(t, result.Applied, []string{"v01.0112_split_d7m1"})
	if got := ledgerVersionCount(t, ctx, pool); got != 112 {
		t.Fatalf("ledger count after 0112 = %d, want 112", got)
	}
	if tables, _, _, _ := splitObjectCounts(t, ctx, pool); tables != 8 {
		t.Fatalf("split tables after 0112 = %d, want 8", tables)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seededLegacy) {
		t.Fatal("legacy business data changed after 0112")
	}
	t.Log("K0 after 0112 up: ledger=112 split_tables=8 old_batch_executor=local old_batch_generation=0 legacy_unchanged=true")

	// Old batch and attempt read as the local executor at generation 0 with
	// zeroed binding snapshots and no call id; historical references remain.
	var oldBatchExecutor string
	var oldBatchGen int64
	if err := pool.QueryRow(ctx, `SELECT executor, generation FROM collab.split_batch WHERE id=$1`, k0OldBatch).Scan(&oldBatchExecutor, &oldBatchGen); err != nil {
		t.Fatalf("read old batch after 0112: %v", err)
	}
	if oldBatchExecutor != "local" || oldBatchGen != 0 {
		t.Fatalf("old batch executor/generation = %s/%d, want local/0", oldBatchExecutor, oldBatchGen)
	}
	var (
		oldAttemptExecutor, oldAttemptProfile, oldAttemptModel, oldAttemptDigest string
		oldAttemptCallID                                                         *string
		oldAttemptGen, oldAttemptPolicyRev                                       int64
	)
	if err := pool.QueryRow(ctx, `
		SELECT executor, coalesce(profile_id, ''), generation, model, template_digest, policy_rev, call_id::text
		FROM collab.split_attempt WHERE id=$1
	`, k0OldAttempt).Scan(&oldAttemptExecutor, &oldAttemptProfile, &oldAttemptGen, &oldAttemptModel, &oldAttemptDigest, &oldAttemptPolicyRev, &oldAttemptCallID); err != nil {
		t.Fatalf("read old attempt after 0112: %v", err)
	}
	if oldAttemptExecutor != "local" || oldAttemptProfile != "" || oldAttemptGen != 0 || oldAttemptModel != "" || oldAttemptDigest != "" || oldAttemptPolicyRev != 0 || oldAttemptCallID != nil {
		t.Fatalf("old attempt binding = %s profile=%q gen=%d model=%q digest=%q policy=%d call=%v",
			oldAttemptExecutor, oldAttemptProfile, oldAttemptGen, oldAttemptModel, oldAttemptDigest, oldAttemptPolicyRev, oldAttemptCallID)
	}
	if got := splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE id=$1 AND batch_id=$2 AND step='epic' AND status='succeeded'`, k0OldAttempt, k0OldBatch); got != 1 {
		t.Fatalf("old attempt row/historical batch reference count = %d, want 1", got)
	}
	if got := splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE id=$1 AND batch_id=$2`, k0OldNode, k0OldBatch); got != 1 {
		t.Fatalf("old node reference count = %d, want 1", got)
	}
	if got := splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE id=$1 AND batch_id=$2`, k0OldReceipt, k0OldBatch); got != 1 {
		t.Fatalf("old receipt reference count = %d, want 1", got)
	}
	if got := splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE id=$1 AND batch_id=$2 AND local_id='e1'`, k0OldOrigin, k0OldBatch); got != 1 {
		t.Fatalf("old origin reference count = %d, want 1", got)
	}

	// Config table stores only the switch, monotonic generation, non-secret
	// digest and metadata; seeded disabled row has generation 0 and empty
	// digest.
	var cfgEnabled bool
	var cfgGen, cfgRev int64
	var cfgDigest string
	if err := pool.QueryRow(ctx, `SELECT enabled, generation, digest, rev FROM collab.split_llm_config WHERE name='current'`).Scan(&cfgEnabled, &cfgGen, &cfgDigest, &cfgRev); err != nil {
		t.Fatalf("read default split_llm_config: %v", err)
	}
	if cfgEnabled || cfgGen != 0 || cfgDigest != "" || cfgRev != 1 {
		t.Fatalf("default split_llm_config = enabled:%v gen:%d digest:%q rev:%d", cfgEnabled, cfgGen, cfgDigest, cfgRev)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=true, generation=2, digest='', rev=2 WHERE name='current'`); err == nil {
		t.Fatal("enabled config with blank digest accepted")
	} else {
		assertPgError(t, err, "23514", "split_llm_config_generation_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=true, generation=0, digest='sha256:synthetic', rev=2 WHERE name='current'`); err == nil {
		t.Fatal("enabled config with generation 0 accepted")
	} else {
		assertPgError(t, err, "23514", "split_llm_config_generation_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_llm_config SET digest = repeat('a', 129) WHERE name='current'`); err == nil {
		t.Fatal("overlong config digest accepted")
	} else {
		assertPgError(t, err, "23514", "split_llm_config_digest_check")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.split_llm_config (name) VALUES ('other')`); err == nil {
		t.Fatal("second config row accepted")
	} else {
		assertPgError(t, err, "23514", "split_llm_config_name_check")
	}
	var configColumns []string
	rows, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_schema='collab' AND table_name='split_llm_config' ORDER BY column_name`)
	if err != nil {
		t.Fatalf("list split_llm_config columns: %v", err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan config column: %v", err)
		}
		configColumns = append(configColumns, name)
	}
	rows.Close()
	if !reflect.DeepEqual(configColumns, []string{"created_at", "digest", "enabled", "generation", "name", "rev", "updated_at"}) {
		t.Fatalf("split_llm_config columns = %v", configColumns)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=true, generation=2, digest='sha256:synthetic', rev=2 WHERE name='current'`); err != nil {
		t.Fatalf("enable config: %v", err)
	}

	// Write and read a new external batch/attempt sample with a unique call id
	// and null task/run links.
	if err := insertSplitExternalBatchRow(ctx, pool, k0ExternalBatch, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "2"); err != nil {
		t.Fatalf("insert external batch: %v", err)
	}
	if err := insertSplitExternalAttemptRow(ctx, pool, k0ExternalTry, k0ExternalBatch, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "epic", "p1", k0ExternalCallID, 1, nil); err != nil {
		t.Fatalf("insert external attempt: %v", err)
	}
	var (
		extBatchExec, extStepBinding, extTryExec, extTryProfile, extTryModel, extTryDigest string
		extBatchGen, extTryGen, extTryPolicyRev                                            int64
		extTryCallID, extTryTaskID, extTryRunID                                            *string
	)
	if err := pool.QueryRow(ctx, `SELECT executor, generation, steps::text FROM collab.split_batch WHERE id=$1`, k0ExternalBatch).Scan(&extBatchExec, &extBatchGen, &extStepBinding); err != nil {
		t.Fatalf("read external batch: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		SELECT executor, profile_id, generation, model, template_digest, policy_rev, call_id::text, task_id::text, run_id::text
		FROM collab.split_attempt WHERE id=$1
	`, k0ExternalTry).Scan(&extTryExec, &extTryProfile, &extTryGen, &extTryModel, &extTryDigest, &extTryPolicyRev, &extTryCallID, &extTryTaskID, &extTryRunID); err != nil {
		t.Fatalf("read external attempt: %v", err)
	}
	if extBatchExec != "external" || extBatchGen != 2 || extStepBinding == "" ||
		extTryExec != "external" || extTryProfile != "p1" || extTryGen != 2 || extTryModel != "model-ext" ||
		extTryDigest != "digest-ext" || extTryPolicyRev != 3 || extTryCallID == nil || *extTryCallID != k0ExternalCallID ||
		extTryTaskID != nil || extTryRunID != nil {
		t.Fatalf("external sample readback = batch:%s/%d steps:%s attempt:%s/%s/%d/%s/%s/%d call:%v task:%v run:%v",
			extBatchExec, extBatchGen, extStepBinding, extTryExec, extTryProfile, extTryGen, extTryModel,
			extTryDigest, extTryPolicyRev, extTryCallID, extTryTaskID, extTryRunID)
	}

	// Unique call id across attempts and batches, including another scope in
	// the same tenant.
	if err := insertSplitExternalMostly(ctx, pool, k0ExternalOther, splitLegacyWorkspaceID, "10000000-0000-4000-8000-000000000004"); err != nil {
		t.Fatalf("insert other-scope external batch: %v", err)
	}
	if err := insertSplitExternalAttemptRow(ctx, pool, "b0000000-0000-4000-8000-000000000041", k0ExternalOther,
		splitLegacyTenantID, splitLegacyWorkspaceID, "10000000-0000-4000-8000-000000000004", "epic", "p1", k0ExternalCallID, 1, nil); err == nil {
		t.Fatal("duplicate call_id across scopes accepted")
	} else {
		assertPgError(t, err, "23505", "split_attempt_call_id_unique")
	}
	if err := insertSplitExternalAttemptRow(ctx, pool, "b0000000-0000-4000-8000-000000000042", k0ExternalBatch,
		splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "epic", "p1", "c0000000-0000-4000-8000-000000000009", 1, nil); err == nil {
		t.Fatal("duplicate attempt step/attempt accepted")
	} else {
		assertPgError(t, err, "23505", "split_attempt_batch_step_attempt_unique")
	}

	// Binding and scope constraints: malformed external/local rows fail closed,
	// and cross-scope batch references stay rejected.
	if err := insertSplitExternalBatchRow(ctx, pool, "b0000000-0000-4000-8000-000000000051", splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "0"); err == nil {
		t.Fatal("external batch at generation 0 accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_generation_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET generation = 1 WHERE id = $1`, k0OldBatch); err == nil {
		t.Fatal("local batch updated to generation 1 accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_generation_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_batch SET executor = 'worker' WHERE id = $1`, k0OldBatch); err == nil {
		t.Fatal("unknown batch executor accepted")
	} else {
		assertPgError(t, err, "23514", "split_batch_executor_check")
	}
	if err := insertSplitExternalAttemptRow(ctx, pool, "b0000000-0000-4000-8000-000000000052", k0ExternalBatch,
		splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "story", "  ", "c0000000-0000-4000-8000-000000000002", 1, nil); err == nil {
		t.Fatal("external attempt with blank profile accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_binding_check")
	}
	var nullCallErr error
	_, nullCallErr = pool.Exec(ctx, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			rev, created_by, updated_by, created_at, updated_at,
			batch_id, step, attempt, agent_id, input_hash, status, deadline,
			executor, profile_id, generation, model, template_digest, policy_rev, call_id
		) VALUES (
			'b0000000-0000-4000-8000-000000000053', $1, 'project', $2, $3, $3,
			1, $4, $4, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z',
			$5, 'story', 2, '30000000-0000-4000-8000-000000000001', 'input-hash-ext', 'pending',
			'2026-12-15T00:05:00Z',
			'external', 'p1', 2, 'model-ext', 'digest-ext', 3, NULL
		)
	`, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyUserID, k0ExternalBatch)
	assertPgError(t, nullCallErr, "23514", "split_attempt_binding_check")
	taskID := "30000000-0000-4000-8000-000000000009"
	if err := insertSplitExternalAttemptRow(ctx, pool, "b0000000-0000-4000-8000-000000000054", k0ExternalBatch,
		splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, "story", "p1", "c0000000-0000-4000-8000-000000000003", 3, &taskID); err == nil {
		t.Fatal("external attempt with task_id accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_binding_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET profile_id = 'p1' WHERE id = $1`, k0OldAttempt); err == nil {
		t.Fatal("local attempt given profile_id accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_binding_check")
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET call_id = 'c0000000-0000-4000-8000-000000000004' WHERE id = $1`, k0OldAttempt); err == nil {
		t.Fatal("local attempt given call_id accepted")
	} else {
		assertPgError(t, err, "23514", "split_attempt_binding_check")
	}
	if err := func() error {
		// Attempt scope must match its batch scope.
		_, err := pool.Exec(ctx, `
			INSERT INTO collab.split_attempt (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
				rev, created_by, updated_by, created_at, updated_at,
				batch_id, step, attempt, agent_id, input_hash, status, deadline,
				executor, profile_id, generation, model, template_digest, policy_rev, call_id
			) VALUES (
				'b0000000-0000-4000-8000-000000000055', $1, 'project', $2, $3, $3,
				1, $4, $4, '2026-12-15T00:00:00Z', '2026-12-15T00:00:00Z',
				$5, 'epic', 5, '30000000-0000-4000-8000-000000000001', 'input-hash-ext', 'pending',
				'2026-12-15T00:05:00Z',
				'external', 'p1', 2, 'model-ext', 'digest-ext', 3, 'c0000000-0000-4000-8000-000000000005'
			)
		`, splitLegacyTenantID, splitLegacyWorkspaceID, splitLegacyProjectID, splitLegacyUserID, k0ExternalOther)
		return err
	}(); err == nil {
		t.Fatal("external attempt with cross-scope batch accepted")
	} else {
		assertPgError(t, err, "23503", "")
	}
	// Old rows and their references are untouched by the new sample writes.
	if got := splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1 AND executor='local' AND generation=0`, k0OldBatch); got != 1 {
		t.Fatal("old local batch changed during new sample writes")
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seededLegacy) {
		t.Fatal("legacy business data changed during new sample writes")
	}
	t.Logf("K0 samples: external_batches=%d external_attempts=%d config_enabled=%v legacy_unchanged=true",
		splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE executor='external'`),
		splitPGInt(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE executor='external'`),
		true)

	// Down is refused while external records exist.
	_, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0111_split_origin_source_idx"})
	assertPgError(t, err, "23514", "")
	if got := ledgerVersionCount(t, ctx, pool); got != 112 {
		t.Fatalf("ledger count after refused down (external rows) = %d, want 112", got)
	}
	if tables, _, _, _ := splitObjectCounts(t, ctx, pool); tables != 8 {
		t.Fatalf("split tables after refused down = %d, want 8", tables)
	}
	t.Log("K0 down refused while external rows exist: ledger=112 split_tables=8")

	// Clear only the new external samples; the enabled switch alone still
	// refuses down.
	if _, err := pool.Exec(ctx, `DELETE FROM collab.split_attempt WHERE executor = 'external'`); err != nil {
		t.Fatalf("delete external attempts: %v", err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM collab.split_batch WHERE executor = 'external'`); err != nil {
		t.Fatalf("delete external batches: %v", err)
	}
	_, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0111_split_origin_source_idx"})
	assertPgError(t, err, "23514", "")
	if got := ledgerVersionCount(t, ctx, pool); got != 112 {
		t.Fatalf("ledger count after refused down (enabled config) = %d, want 112", got)
	}

	// Disable the switch, then down succeeds and old data is byte-identical
	// to the pre-up snapshot.
	if _, err := pool.Exec(ctx, `UPDATE collab.split_llm_config SET enabled=false, generation=0, digest='', rev=3 WHERE name='current'`); err != nil {
		t.Fatalf("disable config: %v", err)
	}
	result, err = Run(ctx, pool, Options{Direction: Down, TargetVersion: "v01.0111_split_origin_source_idx"})
	if err != nil {
		t.Fatalf("Run(down 0112 after cleanup) error = %v", err)
	}
	if !reflect.DeepEqual(result.RolledBack, []string{"v01.0112_split_d7m1"}) {
		t.Fatalf("down 0112 rolled back = %v, want [v01.0112_split_d7m1]", result.RolledBack)
	}
	if got := ledgerVersionCount(t, ctx, pool); got != 111 {
		t.Fatalf("ledger count after down = %d, want 111", got)
	}
	if tables, _, _, _ := splitObjectCounts(t, ctx, pool); tables != 7 {
		t.Fatalf("split tables after down = %d, want 7", tables)
	}
	var configTableExists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('collab.split_llm_config') IS NOT NULL`).Scan(&configTableExists); err != nil {
		t.Fatalf("check split_llm_config after down: %v", err)
	}
	if configTableExists {
		t.Fatal("split_llm_config still exists after down")
	}
	var oldColumnCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.columns
		WHERE table_schema='collab' AND table_name IN ('split_batch','split_attempt')
		  AND column_name IN ('executor','generation','profile_id','model','template_digest','policy_rev','call_id')
	`).Scan(&oldColumnCount); err != nil {
		t.Fatalf("check dropped D7m1 columns: %v", err)
	}
	if oldColumnCount != 0 {
		t.Fatalf("D7m1 columns remaining after down = %d", oldColumnCount)
	}
	if got := snapshotLegacyTables(t, ctx, pool); !reflect.DeepEqual(got, seededLegacy) {
		t.Fatal("legacy business data changed after down")
	}
	if got := snapshotSplitData(t, ctx, pool, splitTableNames()); !reflect.DeepEqual(got, oldSplitBefore) {
		t.Fatalf("old split data after down = %+v, want pre-up %+v", got, oldSplitBefore)
	}
	t.Logf("K0 after cleanup and down: ledger=111 split_tables=7 config_table=false old_split_rows=%d old_attempt_rows=%d legacy_unchanged=true",
		oldSplitBefore["split_batch"].Rows, oldSplitBefore["split_attempt"].Rows)
}

// insertSplitExternalMostly inserts an external batch in a custom scope while
// reusing the standard requirements/test identifiers.
func insertSplitExternalMostly(ctx context.Context, pool *pgxpool.Pool, id, workspaceID, projectID string) error {
	return insertSplitExternalBatchRow(ctx, pool, id, splitLegacyTenantID, workspaceID, projectID, "2")
}

func splitPGInt(t *testing.T, pool *pgxpool.Pool, ctx context.Context, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v\n%s", err, query)
	}
	return n
}
