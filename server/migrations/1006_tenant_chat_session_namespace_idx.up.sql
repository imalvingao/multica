-- 1006_tenant_chat_session_namespace_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_chat_session_namespace
    ON chat_session (tenant_id, execution_namespace, created_at DESC);
