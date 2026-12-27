-- v01 people organization: org, org_member, binding and nomination.
-- Isolated namespace: schema collab. Upstream tables and historical migrations
-- are untouched. Every table carries the shared scope columns and the standard
-- scope CHECK; foreign keys and cascades are prohibited by repository rules.

CREATE TABLE collab.org (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    name TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'active',
    CONSTRAINT org_pkey PRIMARY KEY (id),
    CONSTRAINT org_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT org_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT org_rev_check CHECK (rev >= 1),
    CONSTRAINT org_state_check CHECK (state IN ('active', 'archived')),
    CONSTRAINT org_non_empty_check CHECK (btrim(name) <> '' AND char_length(name) <= 200)
);

CREATE TABLE collab.org_member (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    org_id UUID NOT NULL,
    user_id UUID NOT NULL,
    role TEXT NOT NULL,
    rank INTEGER NOT NULL DEFAULT 0,
    is_primary BOOLEAN NOT NULL DEFAULT false,
    CONSTRAINT org_member_pkey PRIMARY KEY (id),
    CONSTRAINT org_member_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT org_member_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT org_member_rev_check CHECK (rev >= 1),
    CONSTRAINT org_member_user_role_unique UNIQUE (tenant_id, org_id, user_id, role),
    CONSTRAINT org_member_rank_non_negative_check CHECK (rank >= 0),
    CONSTRAINT org_member_non_empty_check CHECK (btrim(role) <> '')
);

CREATE TABLE collab.binding (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    org_id UUID NOT NULL,
    role TEXT NOT NULL,
    mode TEXT NOT NULL DEFAULT 'all',
    state TEXT NOT NULL DEFAULT 'active',
    CONSTRAINT binding_pkey PRIMARY KEY (id),
    CONSTRAINT binding_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT binding_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT binding_rev_check CHECK (rev >= 1),
    CONSTRAINT binding_state_check CHECK (state IN ('active', 'archived')),
    CONSTRAINT binding_mode_check CHECK (mode IN ('primary', 'all', 'any', 'sequential')),
    CONSTRAINT binding_non_empty_check CHECK (btrim(role) <> '')
);

CREATE TABLE collab.nomination (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    req_id UUID NOT NULL,
    role TEXT NOT NULL,
    user_id UUID NOT NULL,
    state TEXT NOT NULL DEFAULT 'active',
    position INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT nomination_pkey PRIMARY KEY (id),
    CONSTRAINT nomination_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT nomination_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT nomination_rev_check CHECK (rev >= 1),
    CONSTRAINT nomination_state_check CHECK (state IN ('active', 'archived')),
    CONSTRAINT nomination_position_non_negative_check CHECK (position >= 0),
    CONSTRAINT nomination_req_role_user_unique UNIQUE (tenant_id, req_id, role, user_id),
    CONSTRAINT nomination_non_empty_check CHECK (btrim(role) <> '')
);
