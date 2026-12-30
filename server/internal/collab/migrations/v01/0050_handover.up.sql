-- v01 handover: handover orders over requirement-domain subjects with frozen
-- source/target states, initiator metadata, frozen transition candidate, and
-- lifecycle state. Isolated namespace: schema collab. Upstream tables and
-- historical migrations are untouched.
CREATE TABLE collab.handover (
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
    created_by_kind TEXT NOT NULL DEFAULT 'user',
    subject_kind TEXT NOT NULL,
    subject_id UUID NOT NULL,
    from_state TEXT NOT NULL,
    to_state TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    comment TEXT NOT NULL DEFAULT '',
    candidate_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    close_reason TEXT NOT NULL DEFAULT '',
    accepted_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    remind_count INTEGER NOT NULL DEFAULT 0,
    last_reminded_at TIMESTAMPTZ,
    CONSTRAINT handover_pkey PRIMARY KEY (id),
    CONSTRAINT handover_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT handover_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT handover_rev_check CHECK (rev >= 1),
    CONSTRAINT handover_creator_kind_check CHECK (created_by_kind IN ('user', 'agent')),
    CONSTRAINT handover_subject_kind_check CHECK (subject_kind IN ('requirement', 'epic', 'story')),
    CONSTRAINT handover_state_format_check CHECK (
        from_state ~ '^[a-z][a-z0-9_-]{0,63}$' AND to_state ~ '^[a-z][a-z0-9_-]{0,63}$'
    ),
    CONSTRAINT handover_status_check CHECK (status IN ('pending', 'partially_accepted', 'accepted', 'rejected', 'revoked')),
    CONSTRAINT handover_candidate_object_check CHECK (jsonb_typeof(candidate_json) = 'object'),
    CONSTRAINT handover_close_reason_check CHECK (
        status NOT IN ('rejected', 'revoked') OR btrim(close_reason) <> ''
    ),
    CONSTRAINT handover_accepted_time_check CHECK (
        (status = 'accepted') = (accepted_at IS NOT NULL)
    ),
    CONSTRAINT handover_closed_time_check CHECK (
        status IN ('pending', 'partially_accepted') OR closed_at IS NOT NULL
    ),
    CONSTRAINT handover_remind_count_non_negative_check CHECK (remind_count >= 0)
);
