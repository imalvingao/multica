-- 994_tenant_contact_email_pending_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_tenant_pending_contact_email
    ON tenant (lower(contact_email)) WHERE status IN ('pending_verification','pending_review') AND source = 'self_service';
