-- 1129_tenant_verification_storage: dedicated storage for tenant onboarding
-- and contact verification codes. Upstream verification_code carries a CHECK
-- that only allows auth purposes (1110), so tenant purposes belong in their
-- own tables and neither purpose list constrains the other.
CREATE TABLE IF NOT EXISTS tenant_verification_code (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    channel TEXT NOT NULL CHECK (channel IN ('email', 'phone')),
    target TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('tenant_apply_email', 'tenant_apply_phone', 'tenant_contact_email', 'tenant_contact_phone')),
    code_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    used BOOLEAN NOT NULL DEFAULT FALSE,
    attempts INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS tenant_verification_throttle (
    channel TEXT NOT NULL CHECK (channel IN ('email', 'phone')),
    target TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('tenant_apply_email', 'tenant_apply_phone', 'tenant_contact_email', 'tenant_contact_phone')),
    window_start TIMESTAMPTZ NOT NULL DEFAULT now(),
    send_count INTEGER NOT NULL DEFAULT 0,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    locked_until TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, target, purpose)
);
