-- 997_tenant_agent_scope_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_tenant_scope
    ON agent (tenant_id, scope_type, scope_id);
