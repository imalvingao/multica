-- 1012_tenant_scope_change_pending_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_agent_scope_change_pending
    ON agent_scope_change_request (agent_id) WHERE status = 'pending';
