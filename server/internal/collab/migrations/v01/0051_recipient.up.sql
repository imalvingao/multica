-- v01 handover recipient: frozen recipient snapshots and per-recipient
-- decisions for a handover order. Isolated namespace: schema collab.
CREATE TABLE collab.recipient (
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
    handover_id UUID NOT NULL,
    kind TEXT NOT NULL,
    id_ref UUID NOT NULL,
    decision TEXT NOT NULL DEFAULT 'pending',
    reason TEXT NOT NULL DEFAULT '',
    decided_at TIMESTAMPTZ,
    position INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT recipient_pkey PRIMARY KEY (id),
    CONSTRAINT recipient_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT recipient_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT recipient_rev_check CHECK (rev >= 1),
    CONSTRAINT recipient_kind_check CHECK (kind IN ('user', 'agent')),
    CONSTRAINT recipient_decision_check CHECK (decision IN ('pending', 'accepted', 'rejected', 'invalidated')),
    CONSTRAINT recipient_handover_actor_unique UNIQUE (tenant_id, handover_id, kind, id_ref),
    CONSTRAINT recipient_position_non_negative_check CHECK (position >= 0),
    CONSTRAINT recipient_decided_time_check CHECK (
        decision IN ('accepted', 'rejected') OR decided_at IS NULL
    )
);
