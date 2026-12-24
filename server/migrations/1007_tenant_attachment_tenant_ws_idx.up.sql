-- 1007_tenant_attachment_tenant_ws_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachment_tenant_ws
    ON attachment (tenant_id, workspace_id);
