-- 993_tenant_constraints: runs only after tenant-migrate apply has backfilled rows.
-- Unconditional SET NOT NULL: never conditionally skipped; a failure leaves 993
-- unrecorded in schema_migrations so it can be retried after repairing backfill.
ALTER TABLE workspace ALTER COLUMN tenant_id SET NOT NULL;
ALTER TABLE agent ALTER COLUMN tenant_id SET NOT NULL;
ALTER TABLE agent ALTER COLUMN scope_type SET NOT NULL;
ALTER TABLE agent ALTER COLUMN scope_id SET NOT NULL;
