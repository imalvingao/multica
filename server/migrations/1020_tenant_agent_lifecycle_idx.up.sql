-- 1020_tenant_agent_lifecycle_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_tenant_lifecycle
    ON agent (tenant_id, lifecycle_status);
