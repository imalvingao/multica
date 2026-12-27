-- v01 requirement core: requirement records pinned to an active template
-- version, carrying lifecycle state, template field values, role assignments,
-- the in-flight handover lock primitive, and soft archive metadata.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.requirement (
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
    template_id UUID NOT NULL,
    template_version BIGINT NOT NULL,
    template_rev BIGINT NOT NULL,
    title TEXT NOT NULL,
    owner UUID,
    priority TEXT,
    values_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    roles_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    state TEXT NOT NULL,
    handover_lock_id UUID,
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT requirement_pkey PRIMARY KEY (id),
    CONSTRAINT requirement_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT requirement_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT requirement_rev_check CHECK (rev >= 1),
    CONSTRAINT requirement_type_format_check CHECK (type ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT requirement_template_version_positive_check CHECK (template_version >= 1),
    CONSTRAINT requirement_template_rev_positive_check CHECK (template_rev >= 1),
    CONSTRAINT requirement_title_non_empty_check CHECK (btrim(title) <> ''),
    CONSTRAINT requirement_priority_non_empty_check CHECK (priority IS NULL OR btrim(priority) <> ''),
    CONSTRAINT requirement_state_format_check CHECK (state ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT requirement_values_object_check CHECK (jsonb_typeof(values_json) = 'object'),
    CONSTRAINT requirement_roles_array_check CHECK (jsonb_typeof(roles_json) = 'array'),
    CONSTRAINT requirement_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL))
);
