-- 1002_tenant_task_queue_tenant_status_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_tenant_status
    ON agent_task_queue (tenant_id, status);
