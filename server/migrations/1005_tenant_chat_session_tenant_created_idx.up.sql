-- 1005_tenant_chat_session_tenant_created_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_session_tenant_created
    ON chat_session (tenant_id, workspace_id, created_at DESC);
