package main

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/modelapi"
)

var modelAPIM1Versions = []string{
	"1153_model_api_m1",
	"1154_workspace_tenant_id_id_key",
}

var modelAPIM1Tables = []string{
	"tenant_model_config",
	"tenant_model_profile",
	"workspace_model_choice",
	"workspace_model_choice_item",
	"model_command",
	"model_change_outbox",
}

var modelAPIM1Triggers = []string{
	"trg_tenant_model_config_guard",
	"trg_tenant_model_profile_guard",
	"trg_workspace_model_choice_guard",
	"trg_workspace_model_choice_item_guard",
}

var modelAPIM1Functions = []string{
	"tenant_model_config_guard",
	"tenant_model_profile_guard",
	"workspace_model_choice_guard",
	"workspace_model_choice_item_guard",
}

// setupModelAPIM1 creates an isolated scratch schema, applies the real tenant
// baseline (001 workspace/user/member tables and 987 tenant/tenant_membership
// plus workspace.tenant_id) and returns a migration runner bound to that
// schema.
func setupModelAPIM1(t *testing.T) (context.Context, *pgxpool.Pool, string, func(string, []string) error) {
	t.Helper()
	ctx := t.Context()
	base := openTestPool(t)
	schema := createScratchSchema(t, ctx, base, "migrate_model_api_m1_")
	pool := openTestPoolWithSearchPath(t, schema)
	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string, versions []string) error {
		return runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
			Conditions:            conditionsForDirection(direction),
		})
	}
	if err := migrate("up", []string{"001_init", "987_tenant_core"}); err != nil {
		t.Fatalf("apply tenant baseline migrations: %v", err)
	}
	return ctx, pool, schema, migrate
}

// schemaStructure captures every relation, column, constraint, index,
// sequence, function and trigger in the scratch schema so up/down can be
// checked for byte-for-byte structural restoration.
func schemaStructure(t *testing.T, ctx context.Context, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	queries := []string{
		`SELECT 'relation:' || c.relkind::text || ':' || c.relname
		 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = $1`,
		`SELECT 'column:' || c.relname || ':' || a.attname || ':' || format_type(a.atttypid, a.atttypmod)
		        || ':' || a.attnotnull::text || ':' || coalesce(pg_get_expr(d.adbin, d.adrelid), '')
		        || ':' || a.attidentity::text || ':' || a.attgenerated::text
		 FROM pg_attribute a
		 JOIN pg_class c ON c.oid = a.attrelid
		 JOIN pg_namespace n ON n.oid = c.relnamespace
		 LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		 WHERE n.nspname = $1 AND c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped`,
		`SELECT 'constraint:' || c.relname || ':' || con.conname || ':' || pg_get_constraintdef(con.oid)
		 FROM pg_constraint con
		 JOIN pg_class c ON c.oid = con.conrelid
		 JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = $1`,
		`SELECT 'index:' || c.relname || ':' || pg_get_indexdef(c.oid)
		 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = $1 AND c.relkind = 'i'`,
		`SELECT 'sequence:' || c.relname || ':' || s.seqstart || ':' || s.seqincrement
		        || ':' || s.seqmin || ':' || s.seqmax || ':' || s.seqcycle::text
		 FROM pg_class c
		 JOIN pg_sequence s ON s.seqrelid = c.oid
		 JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = $1`,
		`SELECT 'function:' || p.proname || ':' || pg_get_function_identity_arguments(p.oid)
		        || ':' || md5(coalesce(p.prosrc, ''))
		 FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		 WHERE n.nspname = $1`,
		`SELECT 'trigger:' || c.relname || ':' || tg.tgname || ':' || pg_get_triggerdef(tg.oid)
		 FROM pg_trigger tg
		 JOIN pg_class c ON c.oid = tg.tgrelid
		 JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = $1 AND NOT tg.tgisinternal`,
	}
	var snapshot []string
	for _, query := range queries {
		rows, err := pool.Query(ctx, query, schema)
		if err != nil {
			t.Fatalf("snapshot query failed: %v\n%s", err, query)
		}
		for rows.Next() {
			var entry string
			if err := rows.Scan(&entry); err != nil {
				rows.Close()
				t.Fatalf("scan snapshot entry: %v", err)
			}
			snapshot = append(snapshot, entry)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			t.Fatalf("iterate snapshot rows: %v", err)
		}
		rows.Close()
	}
	sort.Strings(snapshot)
	return snapshot
}

func assertPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	if err == nil {
		t.Fatalf("statement succeeded, want SQLSTATE %s", code)
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("error %v is not a PostgreSQL error, want SQLSTATE %s", err, code)
	}
	if pgErr.Code != code {
		t.Fatalf("SQLSTATE = %s (%s), want %s", pgErr.Code, pgErr.Message, code)
	}
	if constraint != "" && pgErr.ConstraintName != constraint {
		t.Fatalf("constraint = %q, want %q (message: %s)", pgErr.ConstraintName, constraint, pgErr.Message)
	}
}

func modelAPISecretVersion() *uuid.UUID {
	id := uuid.MustParse("6f1d4a7c-2b8e-4f3a-9c5d-1e2f3a4b5c6d")
	return &id
}

// TestModelAPIM1UpDownRestoresStructure covers MAP-01 C01S0: on an isolated
// empty schema the M1 up migration adds the M1 tables, sequence, triggers and
// workspace reference index, and down restores the original structure exactly.
func TestModelAPIM1UpDownRestoresStructure(t *testing.T) {
	ctx, pool, schema, migrate := setupModelAPIM1(t)
	before := schemaStructure(t, ctx, pool, schema)

	if err := migrate("up", modelAPIM1Versions); err != nil {
		t.Fatalf("apply M1 up migrations: %v", err)
	}

	for _, table := range modelAPIM1Tables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Errorf("M1 up did not create table %s", table)
		}
	}
	var sequenceExists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('tenant_model_generation_seq') IS NOT NULL`).Scan(&sequenceExists); err != nil {
		t.Fatalf("check generation sequence: %v", err)
	}
	if !sequenceExists {
		t.Error("M1 up did not create tenant_model_generation_seq")
	}
	var first, second int64
	if err := pool.QueryRow(ctx, `SELECT nextval('tenant_model_generation_seq'), nextval('tenant_model_generation_seq')`).Scan(&first, &second); err != nil {
		t.Fatalf("read generation sequence values: %v", err)
	}
	if first != 1 || second != 2 {
		t.Errorf("generation sequence returned %d,%d, want 1,2", first, second)
	}
	for _, function := range modelAPIM1Functions {
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = $1 AND p.proname = $2
		`, schema, function).Scan(&count); err != nil {
			t.Fatalf("check function %s: %v", function, err)
		}
		if count != 1 {
			t.Errorf("function %s count = %d, want 1", function, count)
		}
	}
	for _, trigger := range modelAPIM1Triggers {
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_trigger tg
			JOIN pg_class c ON c.oid = tg.tgrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND tg.tgname = $2 AND NOT tg.tgisinternal
		`, schema, trigger).Scan(&count); err != nil {
			t.Fatalf("check trigger %s: %v", trigger, err)
		}
		if count != 1 {
			t.Errorf("trigger %s count = %d, want 1", trigger, count)
		}
	}
	var unique, valid bool
	if err := pool.QueryRow(ctx, `
		SELECT i.indisunique, i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = 'uq_workspace_tenant_id_id'
	`, schema).Scan(&unique, &valid); err != nil {
		t.Fatalf("read workspace unique index: %v", err)
	}
	if !unique || !valid {
		t.Errorf("uq_workspace_tenant_id_id unique=%v valid=%v, want true/true", unique, valid)
	}

	downVersions := slices.Clone(modelAPIM1Versions)
	slices.Reverse(downVersions)
	if err := migrate("down", downVersions); err != nil {
		t.Fatalf("apply M1 down migrations: %v", err)
	}
	for _, table := range modelAPIM1Tables {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s after down: %v", table, err)
		}
		if exists {
			t.Errorf("M1 down left table %s behind", table)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT to_regclass('tenant_model_generation_seq') IS NOT NULL`).Scan(&sequenceExists); err != nil {
		t.Fatalf("check sequence after down: %v", err)
	}
	if sequenceExists {
		t.Error("M1 down left tenant_model_generation_seq behind")
	}
	for _, function := range modelAPIM1Functions {
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
			WHERE n.nspname = $1 AND p.proname = $2
		`, schema, function).Scan(&count); err != nil {
			t.Fatalf("check function %s after down: %v", function, err)
		}
		if count != 0 {
			t.Errorf("M1 down left function %s behind", function)
		}
	}
	after := schemaStructure(t, ctx, pool, schema)
	if !slices.Equal(before, after) {
		t.Errorf("down migration did not restore the original schema structure:\n%s", structureDiff(before, after))
	}
}

func structureDiff(before, after []string) string {
	beforeSet := make(map[string]bool, len(before))
	for _, entry := range before {
		beforeSet[entry] = true
	}
	afterSet := make(map[string]bool, len(after))
	for _, entry := range after {
		afterSet[entry] = true
	}
	var lines []string
	for _, entry := range before {
		if !afterSet[entry] {
			lines = append(lines, "- "+entry)
		}
	}
	for _, entry := range after {
		if !beforeSet[entry] {
			lines = append(lines, "+ "+entry)
		}
	}
	if len(lines) == 0 {
		return "order-only difference"
	}
	return joinLines(lines)
}

func joinLines(lines []string) string {
	out := ""
	for _, line := range lines {
		out += line + "\n"
	}
	return out
}

func loadModelAPIM1Sample(t *testing.T, name string) (modelapi.TenantConfigResponse, []byte) {
	t.Helper()
	path := filepath.Join("..", "..", "internal", "modelapi", "testdata", "contracts", "v1", "positive", name)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read sample %s: %v", path, err)
	}
	resp, err := modelapi.DecodeTenantConfigResponse(raw)
	if err != nil {
		t.Fatalf("decode sample %s: %v", name, err)
	}
	if err := modelapi.ValidateTenantConfigResponse(resp); err != nil {
		t.Fatalf("validate sample %s: %v", name, err)
	}
	return resp, raw
}

// TestModelAPIM1RoundTripRootAndTwoProfiles covers MAP-03 C01S0P: a root row
// with two profiles rebuilt from the frozen DTO sample reads back as the same
// DTO projection.
func TestModelAPIM1RoundTripRootAndTwoProfiles(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	if err := migrate("up", modelAPIM1Versions); err != nil {
		t.Fatalf("apply M1 up migrations: %v", err)
	}
	tenantID := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	actorID := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name) VALUES ($1, 'Tenant T')`, tenantID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	sample, _ := loadModelAPIM1Sample(t, "tenant_get_configured.json")
	if len(sample.Profiles) != 2 {
		t.Fatalf("sample profiles = %d, want 2", len(sample.Profiles))
	}
	if sample.Limits == nil {
		t.Fatal("sample limits is nil")
	}
	limitsJSON, err := json.Marshal(sample.Limits)
	if err != nil {
		t.Fatalf("marshal limits: %v", err)
	}
	defaultsJSON, err := json.Marshal(sample.DefaultProfiles)
	if err != nil {
		t.Fatalf("marshal default_profiles: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_config (
			tenant_id, base_url, environment, egress_permit, enabled,
			limits, default_profiles, secret_version, rev, generation,
			digest, policy_digest, created_by, updated_by
		) VALUES ($1,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8,$9,$10,'test-digest','test-policy',$11,$11)
	`, tenantID, sample.BaseURL, sample.Environment, sample.EgressPermit, sample.Enabled,
		limitsJSON, defaultsJSON, modelAPISecretVersion(), sample.Rev, sample.Generation, actorID); err != nil {
		t.Fatalf("insert tenant_model_config: %v", err)
	}
	for _, profile := range sample.Profiles {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_model_profile (
				tenant_id, id, label, model, steps, enabled,
				max_input_bytes, max_output_tokens, max_cost_per_call_micros
			) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		`, tenantID, profile.ID, profile.Label, profile.Model, profile.Steps, profile.Enabled,
			profile.MaxInputBytes, profile.MaxOutputTokens, profile.MaxCostPerCallMicros); err != nil {
			t.Fatalf("insert tenant_model_profile %s: %v", profile.ID, err)
		}
	}

	rebuilt := modelapi.TenantConfigResponse{Configured: true}
	var limitsRaw, defaultsRaw []byte
	if err := pool.QueryRow(ctx, `
		SELECT rev, generation, enabled, base_url, environment, egress_permit,
		       limits, default_profiles, secret_version IS NOT NULL
		FROM tenant_model_config WHERE tenant_id = $1
	`, tenantID).Scan(
		&rebuilt.Rev, &rebuilt.Generation, &rebuilt.Enabled, &rebuilt.BaseURL, &rebuilt.Environment,
		&rebuilt.EgressPermit, &limitsRaw, &defaultsRaw, &rebuilt.SecretConfigured,
	); err != nil {
		t.Fatalf("read tenant_model_config: %v", err)
	}
	var limits modelapi.Limits
	if err := json.Unmarshal(limitsRaw, &limits); err != nil {
		t.Fatalf("unmarshal limits: %v", err)
	}
	rebuilt.Limits = &limits
	if err := json.Unmarshal(defaultsRaw, &rebuilt.DefaultProfiles); err != nil {
		t.Fatalf("unmarshal default_profiles: %v", err)
	}
	rows, err := pool.Query(ctx, `
		SELECT id, label, model, steps, enabled,
		       max_input_bytes, max_output_tokens, max_cost_per_call_micros
		FROM tenant_model_profile
		WHERE tenant_id = $1 AND deleted_at IS NULL
		ORDER BY id
	`, tenantID)
	if err != nil {
		t.Fatalf("read tenant_model_profile: %v", err)
	}
	defer rows.Close()
	rebuilt.Profiles = []modelapi.Profile{}
	for rows.Next() {
		var profile modelapi.Profile
		if err := rows.Scan(
			&profile.ID, &profile.Label, &profile.Model, &profile.Steps, &profile.Enabled,
			&profile.MaxInputBytes, &profile.MaxOutputTokens, &profile.MaxCostPerCallMicros,
		); err != nil {
			t.Fatalf("scan tenant_model_profile: %v", err)
		}
		rebuilt.Profiles = append(rebuilt.Profiles, profile)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate tenant_model_profile: %v", err)
	}
	// Availability is derived at read time from policy and credential binding;
	// for this fixture all persisted prerequisites are present, matching the
	// configured-and-available sample.
	rebuilt.Available = rebuilt.Enabled && rebuilt.EgressPermit && rebuilt.SecretConfigured
	if !rebuilt.Available {
		rebuilt.Reason = modelapi.ReasonPtr(modelapi.ReasonDisabled)
	}
	if err := modelapi.ValidateTenantConfigResponse(rebuilt); err != nil {
		t.Fatalf("rebuilt DTO invalid: %v", err)
	}
	if !reflect.DeepEqual(rebuilt, sample) {
		gotJSON, _ := json.MarshalIndent(rebuilt, "", "  ")
		wantJSON, _ := json.MarshalIndent(sample, "", "  ")
		t.Fatalf("root + two profile DTO roundtrip mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
	}

	// Soft deleting a profile keeps its id occupied so the same id cannot be
	// reused by a later save.
	if _, err := pool.Exec(ctx, `UPDATE tenant_model_profile SET deleted_at = now() WHERE tenant_id = $1 AND id = 'p1'`, tenantID); err != nil {
		t.Fatalf("soft delete profile: %v", err)
	}
	profile := sample.Profiles[0]
	_, err = pool.Exec(ctx, `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
	`, tenantID, profile.ID, profile.Label, profile.Model, profile.Steps, profile.Enabled,
		profile.MaxInputBytes, profile.MaxOutputTokens, profile.MaxCostPerCallMicros)
	assertPgError(t, err, "23505", "tenant_model_profile_pkey")
}

// TestModelAPIM1CrossTenantChoiceRejected covers MAP-05 C02S0: inserting a
// workspace choice header for a workspace owned by another tenant is rejected
// with the foreign-key violation SQLSTATE. The repository forbids FOREIGN KEY
// DDL, so the guard trigger raises 23503 with the edge name as the constraint.
func TestModelAPIM1CrossTenantChoiceRejected(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	if err := migrate("up", modelAPIM1Versions); err != nil {
		t.Fatalf("apply M1 up migrations: %v", err)
	}
	tenantT := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	tenantU := uuid.MustParse("44444444-4444-4444-8444-444444444444")
	workspaceA := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	workspaceB := uuid.MustParse("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	workspaceC := uuid.MustParse("cccccccc-cccc-4ccc-8ccc-cccccccccccc")
	actor := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	for _, tenant := range []struct {
		id   uuid.UUID
		name string
	}{{tenantT, "Tenant T"}, {tenantU, "Tenant U"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name) VALUES ($1, $2)`, tenant.id, tenant.name); err != nil {
			t.Fatalf("insert tenant %s: %v", tenant.name, err)
		}
	}
	for _, workspace := range []struct {
		id       uuid.UUID
		tenantID uuid.UUID
		slug     string
	}{
		{workspaceA, tenantT, "workspace-a"},
		{workspaceB, tenantU, "workspace-b"},
		{workspaceC, tenantT, "workspace-c"},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO workspace (id, tenant_id, name, slug) VALUES ($1, $2, $3, $4)
		`, workspace.id, workspace.tenantID, workspace.slug, workspace.slug); err != nil {
			t.Fatalf("insert workspace %s: %v", workspace.slug, err)
		}
	}

	// Same-tenant choice header is accepted.
	if _, err := pool.Exec(ctx, `
		INSERT INTO workspace_model_choice (tenant_id, workspace_id, updated_by)
		VALUES ($1, $2, $3)
	`, tenantT, workspaceA, actor); err != nil {
		t.Fatalf("insert same-tenant choice header: %v", err)
	}
	// Cross-tenant choice header: workspace B belongs to tenant U, not T.
	_, err := pool.Exec(ctx, `
		INSERT INTO workspace_model_choice (tenant_id, workspace_id, updated_by)
		VALUES ($1, $2, $3)
	`, tenantT, workspaceB, actor)
	assertPgError(t, err, "23503", "workspace_model_choice_workspace_fkey")
	var crossCount int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM workspace_model_choice WHERE tenant_id = $1 AND workspace_id = $2
	`, tenantT, workspaceB).Scan(&crossCount); err != nil {
		t.Fatalf("count cross-tenant header: %v", err)
	}
	if crossCount != 0 {
		t.Fatalf("cross-tenant choice header count = %d, want 0", crossCount)
	}

	limitsJSON := []byte(`{"max_concurrency":1,"max_requests_per_minute":1,"max_cost_per_call_micros":1000}`)
	for _, tenantID := range []uuid.UUID{tenantT, tenantU} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_model_config (tenant_id, limits, created_by, updated_by)
			VALUES ($1, $2::jsonb, $3, $3)
		`, tenantID, limitsJSON, actor); err != nil {
			t.Fatalf("insert model config for %s: %v", tenantID, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1, 'pt', 'Tenant T profile', 'model-a', ARRAY['epic'], false, 1000, 100, 100)
	`, tenantT); err != nil {
		t.Fatalf("insert tenant T profile: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1, 'pu', 'Tenant U profile', 'model-b', ARRAY['epic'], false, 1000, 100, 100)
	`, tenantU); err != nil {
		t.Fatalf("insert tenant U profile: %v", err)
	}
	// Same-tenant profile choice detail is accepted.
	if _, err := pool.Exec(ctx, `
		INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
		VALUES ($1, $2, 'epic', 'pt')
	`, tenantT, workspaceA); err != nil {
		t.Fatalf("insert same-tenant choice item: %v", err)
	}
	// A profile from another tenant is rejected by the composite profile edge.
	_, err = pool.Exec(ctx, `
		INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
		VALUES ($1, $2, 'story', 'pu')
	`, tenantT, workspaceA)
	assertPgError(t, err, "23503", "workspace_model_choice_item_profile_fkey")
	// A detail row without a choice header is rejected by the header edge.
	_, err = pool.Exec(ctx, `
		INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
		VALUES ($1, $2, 'epic', 'pt')
	`, tenantT, workspaceC)
	assertPgError(t, err, "23503", "workspace_model_choice_item_header_fkey")
	var items int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM workspace_model_choice_item WHERE tenant_id = $1`, tenantT).Scan(&items); err != nil {
		t.Fatalf("count choice items: %v", err)
	}
	if items != 1 {
		t.Fatalf("choice item count = %d, want 1", items)
	}
}

// TestModelAPIM1DuplicateCommandKeyRejected covers MAP-09 C05S0: reinserting
// the same (tenant_id, actor_id, route_scope, key) idempotency tuple fails on
// the primary key, while the same key in another scope is a distinct command.
func TestModelAPIM1DuplicateCommandKeyRejected(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	if err := migrate("up", modelAPIM1Versions); err != nil {
		t.Fatalf("apply M1 up migrations: %v", err)
	}
	tenantID := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	actorID := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	key := uuid.MustParse("55555555-5555-4555-8555-555555555555")
	const scope = "PUT /api/tenants/{tid}/model-api"
	if _, err := pool.Exec(ctx, `
		INSERT INTO model_command (
			tenant_id, actor_id, route_scope, key, request_digest, status, expires_at
		) VALUES ($1, $2, $3, $4, 'sha256:request-one', 'in_progress', now() + interval '24 hours')
	`, tenantID, actorID, scope, key); err != nil {
		t.Fatalf("insert model_command: %v", err)
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO model_command (
			tenant_id, actor_id, route_scope, key, request_digest, status, result_version, expires_at
		) VALUES ($1, $2, $3, $4, 'sha256:request-two', 'succeeded', 7, now() + interval '24 hours')
	`, tenantID, actorID, scope, key)
	assertPgError(t, err, "23505", "model_command_pkey")
	var count int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FROM model_command WHERE tenant_id = $1 AND actor_id = $2 AND route_scope = $3 AND key = $4
	`, tenantID, actorID, scope, key).Scan(&count); err != nil {
		t.Fatalf("count command rows: %v", err)
	}
	if count != 1 {
		t.Fatalf("duplicate command key rows = %d, want 1", count)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO model_command (
			tenant_id, actor_id, route_scope, key, request_digest, status, expires_at
		) VALUES ($1, $2, 'PUT /api/tenants/{tid}/model-api/state', $3, 'sha256:request-three', 'in_progress', now() + interval '24 hours')
	`, tenantID, actorID, key); err != nil {
		t.Fatalf("same key in another route scope rejected: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM model_command`).Scan(&count); err != nil {
		t.Fatalf("count all command rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("command rows = %d, want 2", count)
	}
}

// TestModelAPIM1ProfileAndOutboxConstraints checks the profile P constraints,
// the cost <= L edge in both directions and the outbox dedupe key that M1
// declares for downstream writes.
func TestModelAPIM1ProfileAndOutboxConstraints(t *testing.T) {
	ctx, pool, _, migrate := setupModelAPIM1(t)
	if err := migrate("up", modelAPIM1Versions); err != nil {
		t.Fatalf("apply M1 up migrations: %v", err)
	}
	tenantT := uuid.MustParse("11111111-1111-4111-8111-111111111111")
	tenantU := uuid.MustParse("44444444-4444-4444-8444-444444444444")
	actor := uuid.MustParse("22222222-2222-4222-8222-222222222222")
	for _, tenantID := range []uuid.UUID{tenantT, tenantU} {
		if _, err := pool.Exec(ctx, `INSERT INTO tenant (id, name) VALUES ($1, 'Tenant')`, tenantID); err != nil {
			t.Fatalf("insert tenant: %v", err)
		}
	}
	limitsJSON := []byte(`{"max_concurrency":2,"max_requests_per_minute":10,"max_cost_per_call_micros":5000}`)
	if _, err := pool.Exec(ctx, `
		INSERT INTO tenant_model_config (tenant_id, limits, created_by, updated_by)
		VALUES ($1, $2::jsonb, $3, $3)
	`, tenantT, limitsJSON, actor); err != nil {
		t.Fatalf("insert model config: %v", err)
	}
	insertProfile := func(tenantID uuid.UUID, id string, steps []string, cost int64) error {
		_, err := pool.Exec(ctx, `
			INSERT INTO tenant_model_profile (
				tenant_id, id, label, model, steps, enabled,
				max_input_bytes, max_output_tokens, max_cost_per_call_micros
			) VALUES ($1,$2,'Label','model-a',$3,false,1000,100,$4)
		`, tenantID, id, steps, cost)
		return err
	}
	assertPgError(t, insertProfile(tenantU, "orphan", []string{"epic"}, 100), "23503", "tenant_model_profile_root_fkey")
	assertPgError(t, insertProfile(tenantT, "dupe-step", []string{"epic", "epic"}, 100), "23514", "tenant_model_profile_steps_check")
	assertPgError(t, insertProfile(tenantT, "too-costly", []string{"epic"}, 6000), "23514", "tenant_model_profile_cost_limit_check")
	if err := insertProfile(tenantT, "p1", []string{"epic"}, 1000); err != nil {
		t.Fatalf("insert valid profile: %v", err)
	}
	_, err := pool.Exec(ctx, `
		UPDATE tenant_model_config
		SET limits = '{"max_concurrency":2,"max_requests_per_minute":10,"max_cost_per_call_micros":500}'::jsonb
		WHERE tenant_id = $1
	`, tenantT)
	assertPgError(t, err, "23514", "tenant_model_config_profile_cost_check")

	if _, err := pool.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1, 'tenant', 1, 'tenant_config')
	`, tenantT); err != nil {
		t.Fatalf("insert tenant outbox event: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1, 'tenant', 1, 'tenant_config')
	`, tenantT)
	assertPgError(t, err, "23505", "model_change_outbox_pkey")
	_, err = pool.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1, '', 1, 'tenant_config')
	`, tenantT)
	assertPgError(t, err, "23514", "")
}
