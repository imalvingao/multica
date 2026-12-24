-- 999_tenant_audit_category_time_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_event_category_time
    ON audit_event (category, occurred_at DESC);
