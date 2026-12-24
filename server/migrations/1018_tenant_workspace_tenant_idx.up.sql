-- 1018_tenant_workspace_tenant_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_workspace_tenant
    ON workspace (tenant_id);
