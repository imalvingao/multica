-- 1013_tenant_transfer_pending_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_agent_transfer_pending
    ON agent_transfer (agent_id) WHERE status = 'pending';
