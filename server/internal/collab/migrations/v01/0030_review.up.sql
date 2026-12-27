-- v01 requirement review records: immutable review conclusions with reviewer
-- identity and opinion for baseline confirmation reference.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.review (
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
    result TEXT NOT NULL,
    opinion TEXT NOT NULL,
    reviewer_id UUID NOT NULL,
    reviewer_type TEXT NOT NULL,
    CONSTRAINT review_pkey PRIMARY KEY (id),
    CONSTRAINT review_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT review_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT review_rev_check CHECK (rev >= 1),
    CONSTRAINT review_result_check CHECK (result IN ('passed', 'returned', 'rejected')),
    CONSTRAINT review_opinion_check CHECK (btrim(opinion) <> '' AND char_length(opinion) <= 4000),
    CONSTRAINT review_reviewer_type_check CHECK (reviewer_type IN ('user', 'agent'))
);
