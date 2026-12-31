package main

import (
	"testing"

	"github.com/google/uuid"
)

var deploymentModeUpVersions = []string{
	"1153_model_api_m1",
	"1154_workspace_tenant_id_id_key",
	"1155_model_api_probe_result",
	"1156_model_api_shared_rate_limit",
	"1157_model_api_provider_failure",
	"1158_model_api_deployment_mode",
}

// TestModelAPIDeploymentModeMigration covers the 1158 additive migration:
// up adds the single-row deployment mode marker with legacy/tenant semantics,
// down is refused while tenant mode is active or tenant configuration data
// exists, and on an empty deployment down restores the original structure.
func TestModelAPIDeploymentModeMigration(t *testing.T) {
	ctx, pool, schema, migrate := setupModelAPIM1(t)

	for _, version := range deploymentModeUpVersions[:5] {
		if err := migrate("up", []string{version}); err != nil {
			t.Fatalf("apply %s: %v", version, err)
		}
	}
	preDeployment := schemaStructure(t, ctx, pool, schema)
	if err := migrate("up", []string{"1158_model_api_deployment_mode"}); err != nil {
		t.Fatalf("apply 1158 up: %v", err)
	}

	tableExists := func() bool {
		t.Helper()
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass('model_api_deployment_mode') IS NOT NULL`).Scan(&exists); err != nil {
			t.Fatalf("check deployment mode table: %v", err)
		}
		return exists
	}
	if !tableExists() {
		t.Fatal("1158 up did not create model_api_deployment_mode")
	}

	// 1158 up must initialize the single authoritative current marker as legacy.
	var initialMode string
	var egress, paused bool
	var rev int64
	if err := pool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&initialMode, &egress, &paused, &rev); err != nil {
		t.Fatalf("read initialized marker: %v", err)
	}
	if initialMode != "legacy" || !egress || paused || rev != 1 {
		t.Fatalf("initialized marker = mode %q egress %v paused %v rev %d, want legacy true false 1", initialMode, egress, paused, rev)
	}
	var markerRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM model_api_deployment_mode`).Scan(&markerRows); err != nil {
		t.Fatalf("count marker rows: %v", err)
	}
	if markerRows != 1 {
		t.Fatalf("initialized marker rows = %d, want 1", markerRows)
	}
	operatorID := uuid.NewString()
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET updated_by=$1::uuid WHERE name='current'`, operatorID); err != nil {
		t.Fatalf("update legacy marker: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET mode='legacy' WHERE name='current'`); err != nil {
		t.Fatalf("keep legacy marker: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET mode='unexpected' WHERE name='current'`); err == nil {
		t.Fatal("marker accepted an unknown mode")
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO model_api_deployment_mode (name, mode) VALUES ('other', 'legacy')
	`); err == nil {
		t.Fatal("marker accepted a non-current name")
	}
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET rev=0 WHERE name='current'`); err == nil {
		t.Fatal("marker accepted rev below 1")
	}
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET rev=9007199254740992 WHERE name='current'`); err == nil {
		t.Fatal("marker accepted rev beyond the safe integer range")
	}

	// Downgrade is allowed on an empty deployment in legacy mode.
	if err := migrate("down", []string{"1158_model_api_deployment_mode"}); err != nil {
		t.Fatalf("apply 1158 down on empty legacy deployment: %v", err)
	}
	if tableExists() {
		t.Fatal("1158 down left model_api_deployment_mode behind")
	}
	restored := schemaStructure(t, ctx, pool, schema)
	if len(restored) != len(preDeployment) {
		t.Fatalf("1158 down structure length = %d, want %d", len(restored), len(preDeployment))
	}
	for i := range restored {
		if restored[i] != preDeployment[i] {
			t.Fatalf("1158 down structure mismatch at %d: %q != %q", i, restored[i], preDeployment[i])
		}
	}

	// Tenant mode active refuses destructive downgrade.
	if err := migrate("up", []string{"1158_model_api_deployment_mode"}); err != nil {
		t.Fatalf("reapply 1158 up: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO model_api_deployment_mode (name, mode, egress_enabled, scheduling_paused, rev, switched_at, switched_by, updated_by)
		VALUES ('current', 'tenant', true, false, 2, now(), $1::uuid, $1::uuid)
		ON CONFLICT (name) DO UPDATE SET mode='tenant', switched_at=now(), switched_by=$1::uuid, updated_by=$1::uuid
	`, operatorID); err != nil {
		t.Fatalf("activate tenant mode marker: %v", err)
	}
	var activeMode string
	if err := pool.QueryRow(ctx, `SELECT mode FROM model_api_deployment_mode WHERE name='current'`).Scan(&activeMode); err != nil || activeMode != "tenant" {
		t.Fatalf("tenant mode marker before down = %q err=%v", activeMode, err)
	}
	if err := migrate("down", []string{"1158_model_api_deployment_mode"}); err == nil {
		t.Fatal("1158 down succeeded while tenant mode was active")
	}
	if !tableExists() {
		t.Fatal("refused 1158 down dropped the marker table")
	}
	if _, err := pool.Exec(ctx, `UPDATE model_api_deployment_mode SET mode='legacy' WHERE name='current'`); err != nil {
		t.Fatalf("return marker to legacy: %v", err)
	}

	// Existing tenant_model_config rows also refuse destructive downgrade.
	tenantID := uuid.NewString()
	if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name) VALUES ($1, 'Deployment tenant')`, tenantID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_config (tenant_id, limits, created_by, updated_by)
		VALUES ($1::uuid, '{"max_concurrency":1,"max_requests_per_minute":1,"max_cost_per_call_micros":1}'::jsonb, $2::uuid, $2::uuid)
	`, tenantID, operatorID); err != nil {
		t.Fatalf("insert tenant_model_config: %v", err)
	}
	if err := migrate("down", []string{"1158_model_api_deployment_mode"}); err == nil {
		t.Fatal("1158 down succeeded while tenant model configuration data existed")
	}
	if !tableExists() {
		t.Fatal("refused 1158 down dropped the marker table after tenant data refusal")
	}

	// Clean data, then down restores the 1153-1157 structure exactly (the
	// pre-1158 baseline also included the 001/987 schema captured at the top).
	if _, err := pool.Exec(ctx, `DELETE FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); err != nil {
		t.Fatalf("delete tenant_model_config: %v", err)
	}
	if err := migrate("down", []string{"1158_model_api_deployment_mode"}); err != nil {
		t.Fatalf("apply 1158 down after cleanup: %v", err)
	}
	if tableExists() {
		t.Fatal("cleaned 1158 down left the table behind")
	}
}
