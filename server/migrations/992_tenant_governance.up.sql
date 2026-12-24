-- 992_tenant_governance: invitations, join requests, platform admins, epochs, audit, migration state.
CREATE TABLE IF NOT EXISTS tenant_invitation (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    inviter_id UUID,
    invitee_email TEXT NOT NULL,
    invitee_user_id UUID,
    role TEXT NOT NULL CHECK (role IN ('admin','member')),
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','declined','expired','revoked')),
    expires_at TIMESTAMPTZ NOT NULL DEFAULT now() + interval '7 days',
    accepted_by UUID,
    accepted_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS workspace_join_request (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    user_id UUID NOT NULL,
    message TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected','cancelled')),
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS platform_admin (
    user_id UUID PRIMARY KEY,
    role TEXT NOT NULL DEFAULT 'super_admin' CHECK (role IN ('super_admin')),
    granted_by UUID,
    created_by_system BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    revoked_at TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS user_authz_epoch (
    user_id UUID PRIMARY KEY,
    epoch BIGINT NOT NULL DEFAULT 1,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS audit_event (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    tenant_id UUID,
    workspace_id UUID,
    project_id UUID,
    category TEXT NOT NULL,
    action TEXT NOT NULL,
    actor_type TEXT NOT NULL CHECK (actor_type IN ('user','agent','system','platform_admin')),
    actor_id UUID,
    target_type TEXT NOT NULL,
    target_id UUID,
    result TEXT NOT NULL CHECK (result IN ('success','denied','failure')),
    reason_code TEXT,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    request_id TEXT,
    ip TEXT
);

CREATE OR REPLACE FUNCTION audit_event_append_only() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION 'audit_event is append-only';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_audit_event_append_only ON audit_event;
CREATE TRIGGER trg_audit_event_append_only
    BEFORE UPDATE OR DELETE ON audit_event
    FOR EACH ROW EXECUTE FUNCTION audit_event_append_only();

CREATE TABLE IF NOT EXISTS tenant_migration_state (
    key TEXT PRIMARY KEY DEFAULT 'default',
    phase TEXT NOT NULL DEFAULT 'pending' CHECK (phase IN ('pending','applying','applied','rolled_back','failed')),
    batch_cursor TEXT,
    started_at TIMESTAMPTZ,
    applied_at TIMESTAMPTZ,
    rolled_back_at TIMESTAMPTZ,
    marker TEXT,
    migration_run_id UUID NOT NULL DEFAULT gen_random_uuid(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS migration_conflict_resolution (
    conflict_id TEXT PRIMARY KEY,
    conflict_type TEXT NOT NULL,
    workspace_id UUID,
    object_type TEXT,
    object_id UUID,
    decision TEXT NOT NULL,
    resolved_by UUID,
    resolved_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb
);

ALTER TABLE workspace ADD COLUMN IF NOT EXISTS migration_run_id UUID;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS migration_run_id UUID;
