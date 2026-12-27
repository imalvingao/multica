-- v01 template configuration: requirement types, state sets, transition matrix,
-- field rules, stage gates, and acceptance stages per scope and version.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.template (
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
    type TEXT NOT NULL,
    name TEXT NOT NULL,
    version BIGINT NOT NULL,
    state TEXT NOT NULL DEFAULT 'draft',
    fields_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    states_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    edges_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    gates_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    acceptances_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    CONSTRAINT template_pkey PRIMARY KEY (id),
    CONSTRAINT template_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT template_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT template_rev_check CHECK (rev >= 1),
    CONSTRAINT template_version_positive_check CHECK (version >= 1),
    CONSTRAINT template_state_check CHECK (state IN ('draft', 'active', 'archived')),
    CONSTRAINT template_type_format_check CHECK (type ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT template_name_non_empty_check CHECK (btrim(name) <> ''),
    CONSTRAINT template_type_version_unique UNIQUE (tenant_id, scope_kind, scope_key, type, version),
    CONSTRAINT template_config_arrays_check CHECK (
        jsonb_typeof(fields_json) = 'array'
        AND jsonb_typeof(states_json) = 'array'
        AND jsonb_typeof(edges_json) = 'array'
        AND jsonb_typeof(gates_json) = 'array'
        AND jsonb_typeof(acceptances_json) = 'array'
    )
);
