-- 1009_tenant_invitation_pending_email_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_tenant_invitation_pending_email
    ON tenant_invitation (tenant_id, lower(invitee_email)) WHERE status = 'pending';
