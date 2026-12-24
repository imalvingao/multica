-- 990_tenant_project_access: explicit legacy access marker for pre-migration projects.
ALTER TABLE project ADD COLUMN IF NOT EXISTS legacy_access BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE project ADD COLUMN IF NOT EXISTS migration_run_id UUID;
