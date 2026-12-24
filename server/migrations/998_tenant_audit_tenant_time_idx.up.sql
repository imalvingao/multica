-- 998_tenant_audit_tenant_time_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_event_tenant_time
    ON audit_event (tenant_id, occurred_at DESC);
