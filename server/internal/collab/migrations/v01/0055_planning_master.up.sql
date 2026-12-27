-- v01 planning master: iterations, iteration-requirement associations, releases and release content.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
-- All business objects are created strictly; every table carries the shared scope columns and the
-- standard scope CHECK. Foreign keys and cascades are prohibited by repository rules; parent and
-- requirement references are validated by the non-bypassable transactional write entry.
-- collab.policy.subject_id is widened to TEXT so configurable policies can target role keys
-- (for example scope_admin or project_lead) in addition to UUID user/agent/workspace subjects.
-- The policy CHECK constraints keep the widened column constrained to known subject kinds,
-- role-key values for role subjects, and UUID values for user/agent/workspace subjects.

ALTER TABLE collab.policy ALTER COLUMN subject_id TYPE TEXT USING subject_id::text;

ALTER TABLE collab.policy
    ADD CONSTRAINT policy_subject_kind_check CHECK (subject_kind IN ('role', 'user', 'agent', 'workspace')),
    ADD CONSTRAINT policy_subject_id_format_check CHECK (
        btrim(subject_id) <> '' AND char_length(subject_id) <= 200 AND (
            (subject_kind = 'role' AND subject_id IN (
                'scope_admin', 'tenant_admin', 'workspace_admin', 'project_lead', 'agent',
                'owner', 'admin', 'member', 'guest', 'tenant_member'
            ))
            OR (subject_kind <> 'role' AND subject_id ~* '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$')
        )
    );

-- Compatibility with the event trace/per-source sequence migrations (0027/0028):
-- when those migrations run before this one (integrated schema order) the objects
-- already exist and these blocks are no-ops; on an isolated planning branch the
-- event table still has the old per-stream constraint, so create the compatible
-- objects here. Existing rows are never renumbered; a per-source gap refuses the
-- upgrade with a recovery condition.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = 'collab' AND table_name = 'event' AND column_name = 'trace_id'
    ) THEN
        ALTER TABLE collab.event ADD COLUMN trace_id TEXT NOT NULL DEFAULT '';
    END IF;
END;
$$;

DO $$
DECLARE
    gap RECORD;
    has_source_constraint BOOLEAN;
    has_stream_constraint BOOLEAN;
BEGIN
    SELECT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE connamespace = 'collab'::regnamespace AND conname = 'event_source_stream_seq_unique'
    ) INTO has_source_constraint;
    IF has_source_constraint THEN
        RETURN;
    END IF;
    SELECT tenant_id, source, stream, min(seq) AS min_seq,
           max(seq) AS max_seq, count(*) AS row_count
      INTO gap
      FROM collab.event
     GROUP BY tenant_id, source, stream
    HAVING min(seq) <> 1 OR max(seq) <> count(*)
     LIMIT 1;
    IF FOUND THEN
        RAISE EXCEPTION 'cannot add per-source event sequence uniqueness in 0055_planning_master: tenant %, source %, stream % has min seq %, max seq %, % rows (per-source sequence gap); back up collab.event and restore a pre-upgrade backup before upgrading; stored events are never renumbered',
            gap.tenant_id, gap.source, gap.stream, gap.min_seq, gap.max_seq, gap.row_count
            USING ERRCODE = '23514';
    END IF;
    SELECT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE connamespace = 'collab'::regnamespace AND conname = 'event_stream_seq_unique'
    ) INTO has_stream_constraint;
    IF has_stream_constraint THEN
        ALTER TABLE collab.event DROP CONSTRAINT event_stream_seq_unique;
    END IF;
    ALTER TABLE collab.event
        ADD CONSTRAINT event_source_stream_seq_unique UNIQUE (tenant_id, source, stream, seq);
END;
$$;

CREATE TABLE collab.iteration (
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
    start_at TIMESTAMPTZ NOT NULL,
    end_at TIMESTAMPTZ NOT NULL,
    state TEXT NOT NULL DEFAULT 'plan',
    source_version BIGINT NOT NULL DEFAULT 1,
    sync_status TEXT NOT NULL DEFAULT 'pending',
    sync_event_id UUID,
    synced_at TIMESTAMPTZ,
    archived_at TIMESTAMPTZ,
    CONSTRAINT iteration_pkey PRIMARY KEY (id),
    CONSTRAINT iteration_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT iteration_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT iteration_rev_check CHECK (rev >= 1),
    CONSTRAINT iteration_state_check CHECK (state IN ('plan', 'in_progress', 'completed', 'cancelled')),
    CONSTRAINT iteration_window_check CHECK (end_at > start_at),
    CONSTRAINT iteration_source_version_check CHECK (source_version >= 1),
    CONSTRAINT iteration_sync_status_check CHECK (sync_status IN ('pending', 'success', 'failed', 'skipped_stale')),
    CONSTRAINT iteration_name_non_empty_check CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    CONSTRAINT iteration_goal_length_check CHECK (char_length(goal) <= 2000),
    CONSTRAINT iteration_non_empty_check CHECK (source_version >= 1)
);

CREATE TABLE collab.iteration_requirement (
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
    iteration_id UUID NOT NULL,
    requirement_id UUID NOT NULL,
    position INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT iteration_requirement_pkey PRIMARY KEY (id),
    CONSTRAINT iteration_requirement_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT iteration_requirement_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT iteration_requirement_rev_check CHECK (rev >= 1),
    CONSTRAINT iteration_requirement_unique UNIQUE (tenant_id, iteration_id, requirement_id),
    CONSTRAINT iteration_requirement_position_non_negative_check CHECK (position >= 0),
    CONSTRAINT iteration_requirement_non_empty_check CHECK (iteration_id <> '00000000-0000-0000-0000-000000000000'::uuid AND requirement_id <> '00000000-0000-0000-0000-000000000000'::uuid)
);

CREATE TABLE collab.release (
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
    state TEXT NOT NULL DEFAULT 'plan',
    published_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    merge_back_status TEXT NOT NULL DEFAULT 'pending',
    source_version BIGINT NOT NULL DEFAULT 1,
    sync_status TEXT NOT NULL DEFAULT 'pending',
    sync_event_id UUID,
    synced_at TIMESTAMPTZ,
    archived_at TIMESTAMPTZ,
    CONSTRAINT release_pkey PRIMARY KEY (id),
    CONSTRAINT release_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT release_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT release_rev_check CHECK (rev >= 1),
    CONSTRAINT release_kind_check CHECK (kind IN ('major', 'patch', 'temp')),
    CONSTRAINT release_parent_required_check CHECK (kind = 'major' OR parent_id IS NOT NULL),
    CONSTRAINT release_parent_not_self_check CHECK (parent_id IS NULL OR parent_id <> id),
    CONSTRAINT release_state_check CHECK (state IN ('plan', 'in_development', 'pending_publish', 'published', 'closed', 'cancelled')),
    CONSTRAINT release_merge_back_status_check CHECK (merge_back_status IN ('pending', 'merged', 'verified')),
    CONSTRAINT release_number_non_empty_check CHECK (btrim(number) <> '' AND char_length(number) <= 64),
    CONSTRAINT release_name_length_check CHECK (char_length(name) <= 200),
    CONSTRAINT release_branch_non_empty_check CHECK (btrim(main_branch) <> '' AND char_length(main_branch) <= 255 AND btrim(target_branch) <> '' AND char_length(target_branch) <= 255),
    CONSTRAINT release_source_version_check CHECK (source_version >= 1),
    CONSTRAINT release_sync_status_check CHECK (sync_status IN ('pending', 'success', 'failed', 'skipped_stale')),
    CONSTRAINT release_non_empty_check CHECK (source_version >= 1)
);

CREATE TABLE collab.release_content (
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
    release_id UUID NOT NULL,
    kind TEXT NOT NULL,
    ref_id UUID NOT NULL,
    position INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT release_content_pkey PRIMARY KEY (id),
    CONSTRAINT release_content_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT release_content_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT release_content_rev_check CHECK (rev >= 1),
    CONSTRAINT release_content_kind_check CHECK (kind IN ('baseline', 'change', 'story', 'fix', 'iteration')),
    CONSTRAINT release_content_unique UNIQUE (tenant_id, release_id, kind, ref_id),
    CONSTRAINT release_content_position_non_negative_check CHECK (position >= 0),
    CONSTRAINT release_content_non_empty_check CHECK (release_id <> '00000000-0000-0000-0000-000000000000'::uuid AND ref_id <> '00000000-0000-0000-0000-000000000000'::uuid)
);
