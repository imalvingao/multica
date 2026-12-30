-- v01 requirement notes: comments, clarification notes, and transition
-- comments attached to a requirement, with soft archive metadata.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.note (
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
    requirement_id UUID NOT NULL,
    kind TEXT NOT NULL DEFAULT 'comment',
    body TEXT NOT NULL,
    file_refs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT note_pkey PRIMARY KEY (id),
    CONSTRAINT note_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT note_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT note_rev_check CHECK (rev >= 1),
    CONSTRAINT note_kind_check CHECK (kind IN ('comment', 'clarification', 'transition')),
    CONSTRAINT note_body_check CHECK (btrim(body) <> '' AND char_length(body) <= 40000),
    CONSTRAINT note_file_refs_array_check CHECK (jsonb_typeof(file_refs_json) = 'array'),
    CONSTRAINT note_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL))
);
