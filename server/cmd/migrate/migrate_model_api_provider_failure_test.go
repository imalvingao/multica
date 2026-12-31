package main

import (
	"testing"

	"github.com/google/uuid"
)

// TestModelAPIProviderFailureMigration covers the 1157 additive migration:
// up adds the per-generation provider-failure marker with its safe range,
// down removes only that column, and re-up restores the default marker.
func TestModelAPIProviderFailureMigration(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	upVersions := []string{
		"1153_model_api_m1",
		"1154_workspace_tenant_id_id_key",
		"1155_model_api_probe_result",
		"1156_model_api_shared_rate_limit",
		"1157_model_api_provider_failure",
	}
	if err := migrate("up", upVersions); err != nil {
		t.Fatalf("apply model api provider failure up migration: %v", err)
	}
	columnExists := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = current_schema()
				  AND table_name = 'tenant_model_config'
				  AND column_name = 'provider_unavailable_generation'
			)
		`).Scan(&exists); err != nil {
			t.Fatalf("check provider failure column existence: %v", err)
		}
		return exists
	}
	if !columnExists() {
		t.Fatal("1157 up did not add provider_unavailable_generation")
	}
	tenantID := uuid.NewString()
	actorID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name) VALUES ($1, 'Tenant T')`, tenantID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_config (tenant_id, limits, created_by, updated_by)
		VALUES ($1::uuid, '{"max_concurrency":1,"max_requests_per_minute":1,"max_cost_per_call_micros":1}'::jsonb, $2::uuid, $2::uuid)
	`, tenantID, actorID); err != nil {
		t.Fatalf("insert tenant_model_config: %v", err)
	}
	var initial int64
	if err := pool.QueryRow(ctx, `SELECT provider_unavailable_generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&initial); err != nil {
		t.Fatalf("read provider_unavailable_generation default: %v", err)
	}
	if initial != 0 {
		t.Fatalf("provider_unavailable_generation default = %d, want 0", initial)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_model_config SET provider_unavailable_generation=42 WHERE tenant_id=$1::uuid`, tenantID); err != nil {
		t.Fatalf("persist provider_unavailable_generation: %v", err)
	}
	var updated int64
	if err := pool.QueryRow(ctx, `SELECT provider_unavailable_generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&updated); err != nil {
		t.Fatalf("read persisted provider_unavailable_generation: %v", err)
	}
	if updated != 42 {
		t.Fatalf("provider_unavailable_generation = %d, want 42", updated)
	}
	if _, err := pool.Exec(ctx, `UPDATE tenant_model_config SET provider_unavailable_generation=-1 WHERE tenant_id=$1::uuid`, tenantID); err == nil {
		t.Fatal("provider_unavailable_generation accepted a negative value")
	}

	if err := migrate("down", []string{"1157_model_api_provider_failure"}); err != nil {
		t.Fatalf("apply 1157 down: %v", err)
	}
	if columnExists() {
		t.Fatal("1157 down left provider_unavailable_generation behind")
	}
	if err := migrate("up", []string{"1157_model_api_provider_failure"}); err != nil {
		t.Fatalf("re-apply 1157 up: %v", err)
	}
	if !columnExists() {
		t.Fatal("1157 re-up did not restore provider_unavailable_generation")
	}
	var reset int64
	if err := pool.QueryRow(ctx, `SELECT provider_unavailable_generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&reset); err != nil {
		t.Fatalf("read recreated provider_unavailable_generation: %v", err)
	}
	if reset != 0 {
		t.Fatalf("recreated provider_unavailable_generation = %d, want 0", reset)
	}
}
