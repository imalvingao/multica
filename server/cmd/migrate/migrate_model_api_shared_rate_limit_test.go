package main

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/modelapi"
)

// TestModelAPISharedRateLimitMigration covers the 1156 additive migration:
// up creates the shared per-tenant rate-limit window table, down removes only
// that table, and re-up restores it; the table enforces its probe<=total
// invariant.
func TestModelAPISharedRateLimitMigration(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	upVersions := []string{
		"1153_model_api_m1",
		"1154_workspace_tenant_id_id_key",
		"1155_model_api_probe_result",
		"1156_model_api_shared_rate_limit",
	}
	if err := migrate("up", upVersions); err != nil {
		t.Fatalf("apply model api up migrations: %v", err)
	}
	tableExists := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('model_api_rate_limit_window') IS NOT NULL`).Scan(&exists); err != nil {
			t.Fatalf("check rate limit table existence: %v", err)
		}
		return exists
	}
	if !tableExists() {
		t.Fatal("1156 up did not create model_api_rate_limit_window")
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO model_api_rate_limit_window (tenant_id, window_start, total_used, probe_used)
		VALUES ($1::uuid, date_trunc('minute', now()), 1, 2)
	`, uuid.NewString()); err == nil {
		t.Fatal("model_api_rate_limit_window accepted probe_used > total_used")
	}

	// The shared meter helper works against the migrated table: a probe
	// reservation increments both counters and a following shared request sees
	// the exhausted budget.
	tenantID := uuid.NewString()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin reservation tx: %v", err)
	}
	res, err := modelapi.ReserveRateLimit(ctx, tx, tenantID, modelapi.RateLimitClassProbe, 1, 3)
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("ReserveRateLimit probe: %v", err)
	}
	if !res.Allowed || res.TotalUsed != 1 || res.ProbeUsed != 1 {
		_ = tx.Rollback(ctx)
		t.Fatalf("probe reservation = %+v, want allowed total=1 probe=1", res)
	}
	next, err := modelapi.ReserveRateLimit(ctx, tx, tenantID, modelapi.RateLimitClassInference, 1, 0)
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("ReserveRateLimit inference: %v", err)
	}
	if next.Allowed {
		_ = tx.Rollback(ctx)
		t.Fatalf("inference reservation after shared budget exhausted = %+v, want denied", next)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit reservation tx: %v", err)
	}

	if err := migrate("down", []string{"1156_model_api_shared_rate_limit"}); err != nil {
		t.Fatalf("apply 1156 down: %v", err)
	}
	if tableExists() {
		t.Fatal("1156 down left model_api_rate_limit_window behind")
	}
	if err := migrate("up", []string{"1156_model_api_shared_rate_limit"}); err != nil {
		t.Fatalf("re-apply 1156 up: %v", err)
	}
	if !tableExists() {
		t.Fatal("1156 re-up did not recreate model_api_rate_limit_window")
	}
	var rows int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM model_api_rate_limit_window`).Scan(&rows); err != nil {
		t.Fatalf("count rate limit rows: %v", err)
	}
	if rows != 0 {
		t.Fatalf("recreated table has %d rows, want 0", rows)
	}
}
