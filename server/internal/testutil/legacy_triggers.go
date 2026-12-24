package testutil

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LegacyTestTenantID is the deterministic tenant used by legacy-mode test
// fixtures that insert workspace/agent rows without tenant columns (those
// columns are NOT NULL after migration 993).
const LegacyTestTenantID = "00000000-0000-0000-0000-0000000000aa"

// InstallLegacyTestTriggers fills tenant/scope columns only when a raw test
// INSERT leaves them NULL, keeping pre-multi-tenant tests working on the
// post-993 schema. Explicit values are never modified.
func InstallLegacyTestTriggers(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO tenant (id, name, status, source) VALUES
			('`+LegacyTestTenantID+`', 'Legacy Test Tenant', 'active', 'platform')
		ON CONFLICT (id) DO NOTHING;
		CREATE OR REPLACE FUNCTION test_autofill_workspace_tenant() RETURNS trigger AS $$
		BEGIN
			IF NEW.tenant_id IS NULL THEN
				NEW.tenant_id := '`+LegacyTestTenantID+`';
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql;
		DROP TRIGGER IF EXISTS trg_test_autofill_workspace_tenant ON workspace;
		CREATE TRIGGER trg_test_autofill_workspace_tenant BEFORE INSERT ON workspace
			FOR EACH ROW EXECUTE FUNCTION test_autofill_workspace_tenant();
		CREATE OR REPLACE FUNCTION test_autofill_agent_scope() RETURNS trigger AS $$
		BEGIN
			IF NEW.tenant_id IS NULL THEN
				SELECT w.tenant_id INTO NEW.tenant_id FROM workspace w WHERE w.id = NEW.workspace_id;
			END IF;
			IF NEW.tenant_id IS NULL THEN
				NEW.tenant_id := '`+LegacyTestTenantID+`';
			END IF;
			IF NEW.scope_type IS NULL OR NEW.scope_type = '' THEN
				NEW.scope_type := 'workspace';
			END IF;
			IF NEW.scope_id IS NULL THEN
				NEW.scope_id := NEW.workspace_id;
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql;
		DROP TRIGGER IF EXISTS trg_test_autofill_agent_scope ON agent;
		CREATE TRIGGER trg_test_autofill_agent_scope BEFORE INSERT ON agent
			FOR EACH ROW EXECUTE FUNCTION test_autofill_agent_scope();
	`)
	return err
}
