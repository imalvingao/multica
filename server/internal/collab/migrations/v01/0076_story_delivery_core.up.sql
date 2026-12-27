-- v01 story delivery core: adds story delivery fields (description, acceptance
-- criteria, custom fields, state linkage, dispatch metadata) and creates the
-- work_link and evidence tables for story issue/iteration/release links and
-- run/PR/test/delivery evidence links.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
ALTER TABLE collab.template
    ADD COLUMN story_state_linkage_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD CONSTRAINT template_story_state_linkage_object_check CHECK (jsonb_typeof(story_state_linkage_json) = 'object');

ALTER TABLE collab.story
    ADD COLUMN description TEXT NOT NULL DEFAULT '',
    ADD COLUMN criteria_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN custom_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN state_linkage_json JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN dispatch_assignee_type TEXT,
    ADD COLUMN dispatch_assignee_id UUID,
    ADD COLUMN dispatch_stage TEXT NOT NULL DEFAULT '',
    ADD COLUMN dispatched_by UUID,
    ADD COLUMN dispatched_at TIMESTAMPTZ;

ALTER TABLE collab.story
    ADD CONSTRAINT story_description_length_check CHECK (octet_length(description) <= 20000),
    ADD CONSTRAINT story_criteria_array_check CHECK (jsonb_typeof(criteria_json) = 'array'),
    ADD CONSTRAINT story_custom_object_check CHECK (jsonb_typeof(custom_json) = 'object'),
    ADD CONSTRAINT story_state_linkage_object_check CHECK (jsonb_typeof(state_linkage_json) = 'object'),
    ADD CONSTRAINT story_dispatch_assignee_type_check CHECK (dispatch_assignee_type IS NULL OR dispatch_assignee_type IN ('user', 'agent')),
    ADD CONSTRAINT story_dispatch_pair_check CHECK ((dispatch_assignee_type IS NULL) = (dispatch_assignee_id IS NULL)),
    ADD CONSTRAINT story_dispatch_pair_time_check CHECK ((dispatched_by IS NULL) = (dispatched_at IS NULL)),
    ADD CONSTRAINT story_dispatch_stage_format_check CHECK (dispatch_stage = '' OR dispatch_stage ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$');

CREATE TABLE collab.work_link (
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
    story_id UUID NOT NULL,
    issue_id UUID,
    iteration_id UUID,
    release_id UUID,
    is_primary BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT work_link_pkey PRIMARY KEY (id),
    CONSTRAINT work_link_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT work_link_story_issue_unique UNIQUE (tenant_id, story_id, issue_id),
    CONSTRAINT work_link_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT work_link_rev_check CHECK (rev >= 1),
    CONSTRAINT work_link_target_check CHECK (
        ((issue_id IS NOT NULL)::int + (iteration_id IS NOT NULL)::int + (release_id IS NOT NULL)::int) = 1
    ),
    CONSTRAINT work_link_primary_check CHECK (NOT is_primary OR issue_id IS NOT NULL)
);

CREATE TABLE collab.evidence (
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
    story_id UUID NOT NULL,
    link_id UUID,
    issue_id UUID,
    run_id UUID,
    pr_id UUID,
    test_ref TEXT NOT NULL DEFAULT '',
    delivery_note TEXT NOT NULL DEFAULT '',
    dedupe_key TEXT NOT NULL,
    CONSTRAINT evidence_pkey PRIMARY KEY (id),
    CONSTRAINT evidence_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT evidence_tenant_story_dedupe_unique UNIQUE (tenant_id, story_id, dedupe_key),
    CONSTRAINT evidence_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT evidence_rev_check CHECK (rev >= 1),
    CONSTRAINT evidence_target_check CHECK (
        issue_id IS NOT NULL OR run_id IS NOT NULL OR pr_id IS NOT NULL
        OR btrim(test_ref) <> '' OR btrim(delivery_note) <> ''
    ),
    CONSTRAINT evidence_test_ref_length_check CHECK (octet_length(test_ref) <= 4000),
    CONSTRAINT evidence_delivery_note_length_check CHECK (octet_length(delivery_note) <= 4000),
    CONSTRAINT evidence_dedupe_key_non_empty_check CHECK (btrim(dedupe_key) <> '')
);
