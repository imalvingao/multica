-- 1008_tenant_attachment_namespace_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_attachment_namespace
    ON attachment (tenant_id, execution_namespace);
