package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// TestTenantVerificationStorageMigrations applies the verification_code
// history through 1111 (the state carried forward to 1128) and then the 1129
// and 1130 extension migrations. Tenant purposes move to dedicated tables and
// the upstream purpose CHECK stays untouched.
func TestTenantVerificationStorageMigrations(t *testing.T) {
	ctx := context.Background()
	base := openTestPool(t)
	schema := createScratchSchema(t, ctx, base, "migrate_tenant_verif_")
	pool := openTestPoolWithSearchPath(t, schema)
	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1

	// 764_account_deletion touches "user" for the tombstone column, which is
	// unrelated to verification storage; a minimal stub keeps this test
	// focused on the verification migration chain.
	if _, err := pool.Exec(ctx, `CREATE TABLE "user" (id UUID PRIMARY KEY DEFAULT gen_random_uuid())`); err != nil {
		t.Fatalf("create user stub table: %v", err)
	}

	migrate := func(direction string, versions []string) error {
		t.Helper()
		return runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
			Conditions:            conditionsForDirection(direction),
		})
	}

	baseline := []string{
		"009_verification_code",
		"010_verification_code_attempts",
		"757_verification_code_hash_and_lockout",
		"764_account_deletion",
		"988_tenant_verification",
		"1014_tenant_verification_code_channel_idx",
		"1015_tenant_lockout_channel_target_purpose_idx",
		"1110_verification_code_two_factor_purpose",
		"1111_verification_code_two_factor_purpose_validate",
	}
	if err := migrate("up", baseline); err != nil {
		t.Fatalf("apply baseline migrations: %v", err)
	}

	const upstreamConstraintSQL = `
		SELECT pg_get_constraintdef(c.oid)
		FROM pg_constraint c
		JOIN pg_class t ON t.oid = c.conrelid
		JOIN pg_namespace n ON n.oid = t.relnamespace
		WHERE n.nspname = $1
		  AND t.relname = 'verification_code'
		  AND c.conname = 'verification_code_purpose_check'`
	var beforeConstraint string
	if err := pool.QueryRow(ctx, upstreamConstraintSQL, schema).Scan(&beforeConstraint); err != nil {
		t.Fatalf("read baseline constraint: %v", err)
	}
	if !strings.Contains(beforeConstraint, "'two_factor'") || strings.Contains(beforeConstraint, "tenant_apply_") {
		t.Fatalf("baseline constraint = %q, want upstream purposes without tenant purposes", beforeConstraint)
	}

	// Baseline upstream accepts auth purposes and rejects tenant purposes.
	for _, purpose := range []string{"login", "account_deletion", "two_factor"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO verification_code (email, expires_at, purpose)
			VALUES ($1, now() + interval '10 minutes', $2)
		`, "baseline-"+purpose+"@example.test", purpose); err != nil {
			t.Fatalf("baseline rejected auth purpose %q: %v", purpose, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO verification_code (email, expires_at, purpose)
		VALUES ('baseline-tenant@example.test', now() + interval '10 minutes', 'tenant_apply_email')
	`); !tenantVerificationCheckViolation(err) {
		t.Fatalf("baseline tenant purpose error = %v, want check violation", err)
	}

	extension := []string{
		"1129_tenant_verification_storage",
		"1130_tenant_verification_code_lookup_idx",
	}
	if err := migrate("up", extension); err != nil {
		t.Fatalf("apply extension migrations: %v", err)
	}

	// Dedicated tables and their lookup index exist.
	for _, table := range []string{"tenant_verification_code", "tenant_verification_throttle"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if !exists {
			t.Fatalf("extension migration did not create %s", table)
		}
	}
	var indexValid bool
	if err := pool.QueryRow(ctx, `
		SELECT i.indisvalid
		FROM pg_index i
		JOIN pg_class c ON c.oid = i.indexrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = 'idx_tenant_verification_code_lookup'
	`, schema).Scan(&indexValid); err != nil {
		t.Fatalf("read tenant verification index: %v", err)
	}
	if !indexValid {
		t.Fatal("idx_tenant_verification_code_lookup is missing or invalid")
	}

	// Tenant table accepts all four tenant purposes and rejects upstream and
	// unknown purposes.
	for _, purpose := range []string{
		"tenant_apply_email",
		"tenant_apply_phone",
		"tenant_contact_email",
		"tenant_contact_phone",
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_verification_code (channel, target, purpose, code_hash, expires_at)
			VALUES ('email', 'tenant@example.test', $1, 'hash', now() + interval '10 minutes')
		`, purpose); err != nil {
			t.Errorf("tenant_verification_code rejected purpose %q: %v", purpose, err)
		}
	}
	for _, purpose := range []string{"login", "account_deletion", "two_factor", "not_a_purpose"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_verification_code (channel, target, purpose, code_hash, expires_at)
			VALUES ('email', 'tenant@example.test', $1, 'hash', now() + interval '10 minutes')
		`, purpose); !tenantVerificationCheckViolation(err) {
			t.Errorf("tenant_verification_code purpose %q error = %v, want check violation", purpose, err)
		}
	}

	// Upstream constraint definition is unchanged and still accepts the three
	// auth purposes while rejecting tenant purposes.
	var afterConstraint string
	if err := pool.QueryRow(ctx, upstreamConstraintSQL, schema).Scan(&afterConstraint); err != nil {
		t.Fatalf("read extended constraint: %v", err)
	}
	if afterConstraint != beforeConstraint {
		t.Fatalf("extension changed upstream constraint: before=%q after=%q", beforeConstraint, afterConstraint)
	}
	for _, purpose := range []string{"login", "account_deletion", "two_factor"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO verification_code (email, expires_at, purpose)
			VALUES ($1, now() + interval '10 minutes', $2)
		`, "extended-"+purpose+"@example.test", purpose); err != nil {
			t.Errorf("extension broke auth purpose %q: %v", purpose, err)
		}
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO verification_code (email, expires_at, purpose)
		VALUES ('extended-tenant@example.test', now() + interval '10 minutes', 'tenant_apply_email')
	`); !tenantVerificationCheckViolation(err) {
		t.Errorf("extension accepted tenant purpose in verification_code: %v", err)
	}

	// Rolling back the extension removes only its tables and leaves the
	// upstream constraint untouched.
	if err := migrate("down", []string{
		"1130_tenant_verification_code_lookup_idx",
		"1129_tenant_verification_storage",
	}); err != nil {
		t.Fatalf("roll back extension migrations: %v", err)
	}
	for _, table := range []string{"tenant_verification_code", "tenant_verification_throttle"} {
		var exists bool
		if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, table).Scan(&exists); err != nil {
			t.Fatalf("check table %s after rollback: %v", table, err)
		}
		if exists {
			t.Fatalf("rollback left %s behind", table)
		}
	}
	var rolledBackConstraint string
	if err := pool.QueryRow(ctx, upstreamConstraintSQL, schema).Scan(&rolledBackConstraint); err != nil {
		t.Fatalf("read rolled-back constraint: %v", err)
	}
	if rolledBackConstraint != beforeConstraint {
		t.Fatalf("rollback changed upstream constraint: before=%q after=%q", beforeConstraint, rolledBackConstraint)
	}
}

func tenantVerificationCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}
