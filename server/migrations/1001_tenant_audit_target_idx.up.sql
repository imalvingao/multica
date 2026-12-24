-- 1001_tenant_audit_target_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_event_target
    ON audit_event (target_type, target_id);
