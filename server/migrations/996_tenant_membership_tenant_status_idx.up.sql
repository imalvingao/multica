-- 996_tenant_membership_tenant_status_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tenant_membership_tenant_status
    ON tenant_membership (tenant_id, status);
