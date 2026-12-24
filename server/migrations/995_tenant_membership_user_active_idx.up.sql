-- 995_tenant_membership_user_active_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tenant_membership_user_active
    ON tenant_membership (user_id) WHERE status = 'active';
