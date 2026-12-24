-- 1004_tenant_task_queue_namespace_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_namespace
    ON agent_task_queue (tenant_id, execution_namespace);
