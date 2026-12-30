-- v01 sync and execution projection: sync records, iteration projection and
-- release projection. Isolated namespace: schema collab. Upstream tables and
-- historical migrations are untouched.
-- Sync records track every published planning event per tenant/event with its
-- idempotency key (event_id), source business version, delivery status,
-- attempt count and last error. Projection tables hold the local mapping keyed
-- by the source stable ID (id equals the demand-side object UUID) together
-- with read-only master columns and an isolated local JSONB column that is
-- never written back to the source master. Foreign keys and cascades are
-- prohibited by repository rules; tenant/scope/reference validity is enforced
-- by the transactional sync worker and API guards.

CREATE TABLE collab.sync_record (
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
    event_id UUID NOT NULL,
    object_type TEXT NOT NULL,
    object_id UUID NOT NULL,
    event_type TEXT NOT NULL,
    source_version BIGINT NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'pending',
    attempt INTEGER NOT NULL DEFAULT 0,
    attempt_offset INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    blocked_on UUID,
    retry_reason TEXT,
    retried_by UUID,
    retried_at TIMESTAMPTZ,
    scheduled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_attempt_at TIMESTAMPTZ,
    synced_at TIMESTAMPTZ,
    CONSTRAINT sync_record_pkey PRIMARY KEY (id),
    CONSTRAINT sync_record_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT sync_record_event_unique UNIQUE (tenant_id, event_id),
    CONSTRAINT sync_record_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT sync_record_rev_check CHECK (rev >= 1),
    CONSTRAINT sync_record_status_check CHECK (status IN ('pending', 'success', 'failed', 'skipped_stale')),
    CONSTRAINT sync_record_attempt_non_negative_check CHECK (attempt >= 0 AND attempt_offset >= 0),
    CONSTRAINT sync_record_source_version_check CHECK (source_version >= 1),
    CONSTRAINT sync_record_non_empty_check CHECK (
        btrim(object_type) <> '' AND btrim(event_type) <> ''
        AND (last_error IS NULL OR char_length(last_error) <= 2000)
        AND (retry_reason IS NULL OR (char_length(retry_reason) >= 1 AND char_length(retry_reason) <= 500))
    )
);

CREATE TABLE collab.execution_iteration_projection (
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
    goal TEXT NOT NULL DEFAULT '',
    requirement_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    start_at TIMESTAMPTZ NOT NULL,
    end_at TIMESTAMPTZ NOT NULL,
    state TEXT NOT NULL DEFAULT 'plan',
    source_version BIGINT NOT NULL DEFAULT 1,
    source_updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    archived_at TIMESTAMPTZ,
    sync_status TEXT NOT NULL DEFAULT 'pending',
    applied_source_version BIGINT NOT NULL DEFAULT 0,
    applied_seq BIGINT NOT NULL DEFAULT 0,
    observed_source_version BIGINT NOT NULL DEFAULT 0,
    stale_reason TEXT,
    pending_event_id UUID,
    local JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT execution_iteration_projection_pkey PRIMARY KEY (id),
    CONSTRAINT execution_iteration_projection_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT execution_iteration_projection_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT execution_iteration_projection_rev_check CHECK (rev >= 1),
    CONSTRAINT execution_iteration_projection_state_check CHECK (state IN ('plan', 'in_progress', 'completed', 'cancelled')),
    CONSTRAINT execution_iteration_projection_window_check CHECK (end_at > start_at),
    CONSTRAINT execution_iteration_projection_name_non_empty_check CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    CONSTRAINT execution_iteration_projection_goal_length_check CHECK (char_length(goal) <= 2000),
    CONSTRAINT execution_iteration_projection_requirements_array_check CHECK (jsonb_typeof(requirement_ids) = 'array'),
    CONSTRAINT execution_iteration_projection_source_version_check CHECK (source_version >= 1),
    CONSTRAINT execution_iteration_projection_sync_status_check CHECK (sync_status IN ('pending', 'success', 'failed', 'skipped_stale')),
    CONSTRAINT execution_iteration_projection_applied_check CHECK (applied_source_version >= 0 AND applied_seq >= 0 AND observed_source_version >= 0),
    CONSTRAINT execution_iteration_projection_stale_reason_check CHECK (stale_reason IS NULL OR stale_reason IN ('missing_event', 'missing_parent')),
    CONSTRAINT execution_iteration_projection_local_object_check CHECK (jsonb_typeof(local) = 'object')
);

CREATE TABLE collab.execution_release_projection (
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
    number TEXT NOT NULL,
    name TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    parent_id UUID,
    main_branch TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    must_merge BOOLEAN NOT NULL DEFAULT false,
    content JSONB NOT NULL DEFAULT '[]'::jsonb,
    state TEXT NOT NULL DEFAULT 'plan',
    published_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    source_version BIGINT NOT NULL DEFAULT 1,
    source_updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    archived_at TIMESTAMPTZ,
    sync_status TEXT NOT NULL DEFAULT 'pending',
    applied_source_version BIGINT NOT NULL DEFAULT 0,
    applied_seq BIGINT NOT NULL DEFAULT 0,
    observed_source_version BIGINT NOT NULL DEFAULT 0,
    stale_reason TEXT,
    pending_event_id UUID,
    local JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT execution_release_projection_pkey PRIMARY KEY (id),
    CONSTRAINT execution_release_projection_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT execution_release_projection_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT execution_release_projection_rev_check CHECK (rev >= 1),
    CONSTRAINT execution_release_projection_kind_check CHECK (kind IN ('major', 'patch', 'temp')),
    CONSTRAINT execution_release_projection_parent_required_check CHECK (kind = 'major' OR parent_id IS NOT NULL),
    CONSTRAINT execution_release_projection_parent_not_self_check CHECK (parent_id IS NULL OR parent_id <> id),
    CONSTRAINT execution_release_projection_state_check CHECK (state IN ('plan', 'in_development', 'pending_publish', 'published', 'closed', 'cancelled')),
    CONSTRAINT execution_release_projection_number_non_empty_check CHECK (btrim(number) <> '' AND char_length(number) <= 64),
    CONSTRAINT execution_release_projection_name_length_check CHECK (char_length(name) <= 200),
    CONSTRAINT execution_release_projection_branch_non_empty_check CHECK (
        btrim(main_branch) <> '' AND char_length(main_branch) <= 255
        AND btrim(target_branch) <> '' AND char_length(target_branch) <= 255
    ),
    CONSTRAINT execution_release_projection_content_array_check CHECK (jsonb_typeof(content) = 'array'),
    CONSTRAINT execution_release_projection_source_version_check CHECK (source_version >= 1),
    CONSTRAINT execution_release_projection_sync_status_check CHECK (sync_status IN ('pending', 'success', 'failed', 'skipped_stale')),
    CONSTRAINT execution_release_projection_applied_check CHECK (applied_source_version >= 0 AND applied_seq >= 0 AND observed_source_version >= 0),
    CONSTRAINT execution_release_projection_stale_reason_check CHECK (stale_reason IS NULL OR stale_reason IN ('missing_event', 'missing_parent')),
    CONSTRAINT execution_release_projection_local_object_check CHECK (jsonb_typeof(local) = 'object')
);
