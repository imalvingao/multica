-- 1011_tenant_join_request_pending_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_join_request_pending
    ON workspace_join_request (workspace_id, user_id) WHERE status = 'pending';
