-- 1003_tenant_task_queue_tenant_project_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_agent_task_queue_tenant_project
    ON agent_task_queue (tenant_id, project_id);
