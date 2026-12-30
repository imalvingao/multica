-- 1130_tenant_verification_code_lookup_idx: lookup index for tenant
-- verification code redemption and resend throttling.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_tenant_verification_code_lookup
    ON tenant_verification_code (channel, target, purpose, created_at DESC);
