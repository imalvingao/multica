-- v01 epic, solution version, and story read-core: epic pins a confirmed
-- requirement baseline with owner/followers/progress; solution versions are
-- typed product/tech snapshots with at most one active version per epic/type
-- (enforced by the concurrent solution_active_unique index); story carries the
-- minimal fields needed for epic related-story queries and solution reference
-- stale detection (full story CRUD/links arrive in the story slice).
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
CREATE TABLE collab.epic (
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
    code TEXT NOT NULL,
    title TEXT NOT NULL,
    state TEXT NOT NULL,
    baseline_id UUID NOT NULL,
    requirement_id UUID NOT NULL,
    owner_id UUID,
    followers_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    progress INTEGER NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT epic_pkey PRIMARY KEY (id),
    CONSTRAINT epic_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT epic_tenant_code_unique UNIQUE (tenant_id, code),
    CONSTRAINT epic_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT epic_rev_check CHECK (rev >= 1),
    CONSTRAINT epic_code_non_empty_check CHECK (btrim(code) <> ''),
    CONSTRAINT epic_title_non_empty_check CHECK (btrim(title) <> ''),
    CONSTRAINT epic_state_format_check CHECK (state ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT epic_followers_array_check CHECK (jsonb_typeof(followers_json) = 'array'),
    CONSTRAINT epic_progress_check CHECK (progress >= 0 AND progress <= 100),
    CONSTRAINT epic_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL))
);

CREATE TABLE collab.solution (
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
    epic_id UUID NOT NULL,
    type TEXT NOT NULL,
    no TEXT NOT NULL,
    tag TEXT NOT NULL,
    reason TEXT NOT NULL,
    file_id UUID,
    active BOOLEAN NOT NULL DEFAULT FALSE,
    activated_by UUID,
    activated_at TIMESTAMPTZ,
    activation_reason TEXT NOT NULL DEFAULT '',
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT solution_pkey PRIMARY KEY (id),
    CONSTRAINT solution_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT solution_epic_type_no_unique UNIQUE (tenant_id, epic_id, type, no),
    CONSTRAINT solution_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT solution_rev_check CHECK (rev >= 1),
    CONSTRAINT solution_type_check CHECK (type IN ('product', 'tech')),
    CONSTRAINT solution_no_non_empty_check CHECK (btrim(no) <> ''),
    CONSTRAINT solution_tag_non_empty_check CHECK (btrim(tag) <> ''),
    CONSTRAINT solution_reason_non_empty_check CHECK (btrim(reason) <> ''),
    CONSTRAINT solution_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL)),
    CONSTRAINT solution_activation_pair_check CHECK ((activated_at IS NULL) = (activated_by IS NULL)),
    CONSTRAINT solution_active_not_archived_check CHECK (NOT (active AND archived_at IS NOT NULL))
);

CREATE TABLE collab.story (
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
    epic_id UUID NOT NULL,
    type TEXT NOT NULL DEFAULT 'user_story',
    title TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT 'draft',
    owner_type TEXT,
    owner_id UUID,
    followers_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    solution_refs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    baseline_id UUID,
    progress INTEGER NOT NULL DEFAULT 0,
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT story_pkey PRIMARY KEY (id),
    CONSTRAINT story_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT story_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT story_rev_check CHECK (rev >= 1),
    CONSTRAINT story_type_check CHECK (type IN ('user_story', 'enabler_story')),
    CONSTRAINT story_title_non_empty_check CHECK (btrim(title) <> ''),
    CONSTRAINT story_state_format_check CHECK (state ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT story_owner_type_check CHECK (owner_type IS NULL OR owner_type IN ('user', 'agent')),
    CONSTRAINT story_followers_array_check CHECK (jsonb_typeof(followers_json) = 'array'),
    CONSTRAINT story_solution_refs_array_check CHECK (jsonb_typeof(solution_refs_json) = 'array'),
    CONSTRAINT story_progress_check CHECK (progress >= 0 AND progress <= 100),
    CONSTRAINT story_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL))
);
