-- 1015_tenant_lockout_channel_target_purpose_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_verification_lockout_channel_target_purpose
    ON verification_code_lockout (channel, target, purpose);
