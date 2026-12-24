-- 989_tenant_agent_scope: agent ownership scope, lifecycle and scope/transfer requests.
ALTER TABLE agent ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS scope_type TEXT;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS scope_id UUID;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS lifecycle_status TEXT NOT NULL DEFAULT 'active';
ALTER TABLE agent ADD COLUMN IF NOT EXISTS paused_at TIMESTAMPTZ;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS pause_reason TEXT;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS manager_user_id UUID;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS created_by UUID;
ALTER TABLE agent ADD COLUMN IF NOT EXISTS legacy_invocation BOOLEAN NOT NULL DEFAULT true;

CREATE TABLE IF NOT EXISTS agent_scope_change_request (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    from_scope_type TEXT NOT NULL,
    from_scope_id UUID NOT NULL,
    to_scope_type TEXT NOT NULL,
    to_scope_id UUID NOT NULL,
    requested_by UUID NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','rejected','cancelled')),
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS agent_transfer (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    agent_id UUID NOT NULL,
    from_user_id UUID,
    to_user_id UUID,
    requested_by UUID NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','accepted','rejected','cancelled')),
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

ALTER TABLE agent_runtime ADD COLUMN IF NOT EXISTS tenant_id UUID;
