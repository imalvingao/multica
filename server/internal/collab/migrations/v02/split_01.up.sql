-- v02 split_01: one-click split batches, candidate nodes, agent attempts, idempotency
-- receipts, creation origins, status-mapping policy and roll-up progress for the
-- requirement -> epic -> story -> main issue chain (ARC-MUL-372 split.v1).
-- Isolated namespace: schema collab. Upstream tables and historical migrations are
-- untouched. No foreign keys or cascades: ownership, scope and lineage are
-- re-validated by the transactional service entry points.
CREATE TABLE collab.split_batch (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    source_kind TEXT NOT NULL,
    source_id UUID NOT NULL,
    source_rev BIGINT NOT NULL,
    baseline_id UUID,
    template_rev BIGINT NOT NULL DEFAULT 0,
    snapshot_hash TEXT NOT NULL,
    snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
    steps JSONB NOT NULL DEFAULT '[]'::jsonb,
    include_children BOOLEAN NOT NULL DEFAULT false,
    existing_primary_id UUID,
    status TEXT NOT NULL DEFAULT 'draft',
    rev BIGINT NOT NULL DEFAULT 1,
    tree_hash TEXT NOT NULL DEFAULT '',
    actor_kind TEXT NOT NULL DEFAULT 'user',
    actor_id UUID NOT NULL,
    confirmed_by UUID,
    confirmed_at TIMESTAMPTZ,
    result JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_batch_pkey PRIMARY KEY (id),
    CONSTRAINT split_batch_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_batch_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_batch_source_kind_check CHECK (source_kind IN ('requirement', 'epic', 'story')),
    CONSTRAINT split_batch_status_check CHECK (status IN ('draft', 'generating', 'review', 'failed', 'committed')),
    CONSTRAINT split_batch_rev_check CHECK (rev >= 1),
    CONSTRAINT split_batch_source_rev_check CHECK (source_rev >= 1),
    CONSTRAINT split_batch_steps_array_check CHECK (jsonb_typeof(steps) = 'array'),
    CONSTRAINT split_batch_snapshot_object_check CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT split_batch_actor_kind_check CHECK (actor_kind IN ('user', 'agent')),
    CONSTRAINT split_batch_confirmed_pair_check CHECK (
        (confirmed_by IS NULL AND confirmed_at IS NULL)
        OR (confirmed_by IS NOT NULL AND confirmed_at IS NOT NULL)
    )
);

CREATE TABLE collab.split_node (
    batch_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    local_id TEXT NOT NULL,
    parent_local_id TEXT,
    ordinal INTEGER NOT NULL DEFAULT 0,
    kind TEXT NOT NULL,
    fields JSONB NOT NULL DEFAULT '{}'::jsonb,
    reason TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT 'manual',
    attempt_id TEXT NOT NULL DEFAULT '',
    edited BOOLEAN NOT NULL DEFAULT false,
    target_id UUID,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_node_pkey PRIMARY KEY (batch_id, local_id),
    CONSTRAINT split_node_kind_check CHECK (kind IN ('epic', 'story', 'issue', 'sub_issue')),
    CONSTRAINT split_node_local_id_check CHECK (local_id ~ '^[A-Za-z0-9_-]{1,64}$'),
    CONSTRAINT split_node_origin_check CHECK (origin IN ('manual', 'agent')),
    CONSTRAINT split_node_fields_object_check CHECK (jsonb_typeof(fields) = 'object')
);

CREATE TABLE collab.split_attempt (
    batch_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    step TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    agent_id UUID NOT NULL,
    task_id UUID,
    run_id UUID,
    input_hash TEXT NOT NULL DEFAULT '',
    output_hash TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued',
    deadline TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_attempt_pkey PRIMARY KEY (batch_id, step, attempt),
    CONSTRAINT split_attempt_step_check CHECK (step IN ('epic', 'story', 'issue', 'sub_issue')),
    CONSTRAINT split_attempt_attempt_check CHECK (attempt >= 1),
    CONSTRAINT split_attempt_status_check CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled', 'superseded'))
);

CREATE TABLE collab.split_receipt (
    tenant_id UUID NOT NULL,
    actor TEXT NOT NULL,
    operation TEXT NOT NULL,
    key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    batch_id UUID,
    status_code INTEGER NOT NULL DEFAULT 0,
    response JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_receipt_pkey PRIMARY KEY (tenant_id, actor, operation, key)
);

CREATE TABLE collab.split_origin (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    scope_kind TEXT NOT NULL,
    workspace_id UUID,
    project_id UUID,
    scope_key UUID NOT NULL,
    parent_kind TEXT NOT NULL,
    parent_id UUID NOT NULL,
    baseline_id UUID,
    kind TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    target_id UUID NOT NULL,
    batch_id UUID NOT NULL,
    local_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_origin_pkey PRIMARY KEY (id),
    CONSTRAINT split_origin_unique UNIQUE NULLS NOT DISTINCT (tenant_id, parent_kind, parent_id, baseline_id, kind, fingerprint),
    CONSTRAINT split_origin_batch_local_unique UNIQUE (batch_id, local_id),
    CONSTRAINT split_origin_parent_kind_check CHECK (parent_kind IN ('requirement', 'epic', 'story')),
    CONSTRAINT split_origin_kind_check CHECK (kind IN ('epic', 'story', 'issue', 'sub_issue'))
);

CREATE TABLE collab.split_policy (
    template_id UUID NOT NULL,
    tenant_id UUID NOT NULL,
    rev BIGINT NOT NULL DEFAULT 1,
    config JSONB NOT NULL,
    updated_by UUID NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_policy_pkey PRIMARY KEY (template_id),
    CONSTRAINT split_policy_rev_check CHECK (rev >= 1),
    CONSTRAINT split_policy_config_object_check CHECK (jsonb_typeof(config) = 'object')
);

CREATE TABLE collab.split_progress (
    tenant_id UUID NOT NULL,
    kind TEXT NOT NULL,
    id UUID NOT NULL,
    baseline_id UUID NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
    value TEXT NOT NULL DEFAULT '',
    source_event UUID,
    policy_rev BIGINT NOT NULL DEFAULT 0,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_progress_pkey PRIMARY KEY (tenant_id, kind, id, baseline_id),
    CONSTRAINT split_progress_kind_check CHECK (kind IN ('requirement', 'epic'))
);

CREATE TABLE collab.split_sync_event (
    id UUID NOT NULL DEFAULT gen_random_uuid(),
    tenant_id UUID NOT NULL,
    event_key TEXT NOT NULL,
    causal_id TEXT NOT NULL DEFAULT '',
    target_kind TEXT NOT NULL,
    target_id UUID NOT NULL,
    baseline_id UUID,
    from_value TEXT NOT NULL DEFAULT '',
    to_value TEXT NOT NULL DEFAULT '',
    rule TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'queued',
    error_code TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_sync_event_pkey PRIMARY KEY (id),
    CONSTRAINT split_sync_event_dedupe UNIQUE (tenant_id, event_key, target_kind, target_id),
    CONSTRAINT split_sync_event_target_kind_check CHECK (target_kind IN ('epic', 'requirement')),
    CONSTRAINT split_sync_event_status_check CHECK (status IN ('queued', 'running', 'synced', 'failed'))
);
