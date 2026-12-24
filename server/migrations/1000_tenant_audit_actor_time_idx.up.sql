-- 1000_tenant_audit_actor_time_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_audit_event_actor_time
    ON audit_event (actor_id, occurred_at DESC);
