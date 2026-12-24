-- 987_tenant_core: tenant/tenant_membership entities and workspace ownership columns.
CREATE TABLE IF NOT EXISTS tenant (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    name TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending_verification'
        CHECK (status IN ('pending_verification','pending_review','pending_admin','rejected','active','suspended')),
    source TEXT NOT NULL DEFAULT 'self_service'
        CHECK (source IN ('self_service','platform','migration')),
    applicant_user_id UUID,
    contact_name TEXT,
    contact_email TEXT,
    contact_phone TEXT,
    contact_title TEXT,
    application_note TEXT,
    review_note TEXT,
    reviewed_by UUID,
    reviewed_at TIMESTAMPTZ,
    submitted_at TIMESTAMPTZ,
    activated_at TIMESTAMPTZ,
    suspended_at TIMESTAMPTZ,
    suspend_reason TEXT,
    email_verified_at TIMESTAMPTZ,
    phone_verified_at TIMESTAMPTZ,
    verified_email TEXT,
    verified_phone TEXT,
    authz_version BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS tenant_membership (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    user_id UUID NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('admin','member','guest')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','restricted','left','removed')),
    department TEXT,
    title TEXT,
    invited_by UUID,
    joined_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    left_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (tenant_id, user_id)
);

ALTER TABLE workspace ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE member ADD COLUMN IF NOT EXISTS authz_version BIGINT NOT NULL DEFAULT 1;
