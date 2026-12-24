-- 1014_tenant_verification_code_channel_idx: tenant index built concurrently.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_verification_code_channel_target
    ON verification_code (channel, target, purpose, created_at DESC);
