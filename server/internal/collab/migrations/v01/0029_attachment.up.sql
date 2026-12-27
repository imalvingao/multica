-- v01 requirement attachments: uploaded binary metadata and content bound to a
-- requirement (and optionally a note). Single file size is capped at 50 MB.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.attachment (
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
    note_id UUID,
    filename TEXT NOT NULL,
    content_type TEXT NOT NULL,
    size_bytes BIGINT NOT NULL,
    sha256 TEXT NOT NULL,
    content BYTEA NOT NULL,
    CONSTRAINT attachment_pkey PRIMARY KEY (id),
    CONSTRAINT attachment_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT attachment_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT attachment_rev_check CHECK (rev >= 1),
    CONSTRAINT attachment_filename_non_empty_check CHECK (btrim(filename) <> ''),
    CONSTRAINT attachment_content_type_non_empty_check CHECK (btrim(content_type) <> ''),
    CONSTRAINT attachment_size_check CHECK (size_bytes >= 1 AND size_bytes <= 52428800),
    CONSTRAINT attachment_sha256_format_check CHECK (sha256 ~ '^[0-9a-f]{64}$')
);
