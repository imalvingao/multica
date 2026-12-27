-- 1129_tenant_verification_code: tenant-owned verification code storage.
--
-- Upstream migration 1110 rebuilds verification_code_purpose_check with only
-- the sign-in purposes (login, account_deletion, two_factor), so tenant
-- onboarding and contact codes can no longer be inserted into the upstream
-- verification_code table. Keep tenant codes in their own table instead of
-- changing the upstream table or its constraint; upstream flows continue to
-- use verification_code unchanged. The lookup index is built concurrently in
-- 1130.
CREATE TABLE IF NOT EXISTS tenant_verification_code (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email TEXT NOT NULL,
    channel TEXT NOT NULL DEFAULT 'email',
    target TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('tenant_apply_email', 'tenant_apply_phone', 'tenant_contact_email', 'tenant_contact_phone')),
    code TEXT NOT NULL DEFAULT '',
    code_hash TEXT NOT NULL DEFAULT '',
    expires_at TIMESTAMPTZ NOT NULL,
    used BOOLEAN NOT NULL DEFAULT FALSE,
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Preserve tenant codes issued before the upstream CHECK narrowed. Codes
-- expire within minutes, so this only covers an upgrade window; the guard
-- keeps a retried migration idempotent.
INSERT INTO tenant_verification_code (email, channel, target, purpose, code, code_hash, expires_at, used, attempts, created_at)
SELECT vc.email, vc.channel, COALESCE(vc.target, vc.email), vc.purpose, vc.code, vc.code_hash, vc.expires_at, vc.used, vc.attempts, vc.created_at
FROM verification_code vc
WHERE vc.purpose IN ('tenant_apply_email', 'tenant_apply_phone', 'tenant_contact_email', 'tenant_contact_phone')
  AND NOT EXISTS (
      SELECT 1 FROM tenant_verification_code t
      WHERE t.channel = vc.channel
        AND t.target = COALESCE(vc.target, vc.email)
        AND t.purpose = vc.purpose
        AND t.code_hash = vc.code_hash
  );
