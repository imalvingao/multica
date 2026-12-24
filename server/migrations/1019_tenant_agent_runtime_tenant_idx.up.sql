-- 1019_tenant_agent_runtime_tenant_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_runtime_tenant
    ON agent_runtime (tenant_id);
