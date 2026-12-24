-- 988_tenant_verification: channel/target on verification tables plus throttle state.
ALTER TABLE verification_code ADD COLUMN IF NOT EXISTS channel TEXT NOT NULL DEFAULT 'email';
ALTER TABLE verification_code ADD COLUMN IF NOT EXISTS target TEXT;
ALTER TABLE verification_code DROP CONSTRAINT IF EXISTS verification_code_purpose_check;
ALTER TABLE verification_code ADD CONSTRAINT verification_code_purpose_check
    CHECK (purpose IN ('login','account_deletion','tenant_apply_email','tenant_apply_phone','tenant_contact_email','tenant_contact_phone'));

ALTER TABLE verification_code_lockout ADD COLUMN IF NOT EXISTS channel TEXT NOT NULL DEFAULT 'email';
ALTER TABLE verification_code_lockout ADD COLUMN IF NOT EXISTS target TEXT;
ALTER TABLE verification_code_lockout ADD COLUMN IF NOT EXISTS purpose TEXT NOT NULL DEFAULT 'login';

CREATE TABLE IF NOT EXISTS verification_throttle (
    channel TEXT NOT NULL,
    target TEXT NOT NULL,
    purpose TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL DEFAULT now(),
    send_count INTEGER NOT NULL DEFAULT 0,
    consecutive_failures INTEGER NOT NULL DEFAULT 0,
    locked_until TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (channel, target, purpose)
);
