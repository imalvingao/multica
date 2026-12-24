-- 1010_tenant_invitation_email_pending_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tenant_invitation_email_pending
    ON tenant_invitation (lower(invitee_email)) WHERE status = 'pending';
