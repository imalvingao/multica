-- v01 acceptance records. One row per acceptance stage/round attempt. Isolated
-- namespace: schema collab. Upstream tables and historical migrations are
-- untouched. No foreign keys or cascades: subject ownership, scope, template
-- snapshot and resolved assignees are re-validated by the transactional write
-- entry. Stage gates, acceptance rounds, final overall acceptance and user
-- final acceptance are stored separately.
CREATE TABLE collab.acceptance (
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
    subject_kind TEXT NOT NULL,
    subject_id UUID NOT NULL,
    key TEXT NOT NULL,
    name TEXT NOT NULL,
    kind TEXT NOT NULL,
    round INTEGER NOT NULL DEFAULT 1,
    template_id UUID NOT NULL,
    template_version BIGINT NOT NULL DEFAULT 1,
    template_rev BIGINT NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'pending',
    source TEXT NOT NULL DEFAULT '',
    assignee UUID,
    assignees JSONB NOT NULL DEFAULT '[]'::jsonb,
    roles JSONB NOT NULL DEFAULT '[]'::jsonb,
    criteria TEXT NOT NULL,
    evidence_required BOOLEAN NOT NULL DEFAULT false,
    proof JSONB NOT NULL DEFAULT '{}'::jsonb,
    return_to TEXT NOT NULL DEFAULT 'resubmit',
    reason TEXT NOT NULL DEFAULT '',
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    baseline_id UUID,
    baseline_no BIGINT,
    previous_acceptance_id UUID,
    created_by_kind TEXT NOT NULL DEFAULT 'user',
    CONSTRAINT acceptance_pkey PRIMARY KEY (id),
    CONSTRAINT acceptance_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT acceptance_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT acceptance_rev_check CHECK (rev >= 1),
    CONSTRAINT acceptance_subject_kind_check CHECK (subject_kind IN ('requirement')),
    CONSTRAINT acceptance_key_format_check CHECK (key ~ '^[a-z][a-z0-9_-]{0,63}$'),
    CONSTRAINT acceptance_name_length_check CHECK (char_length(name) BETWEEN 1 AND 200),
    CONSTRAINT acceptance_kind_check CHECK (kind IN ('stage_acceptance', 'final_acceptance', 'user_final')),
    CONSTRAINT acceptance_round_positive_check CHECK (round >= 1),
    CONSTRAINT acceptance_template_refs_check CHECK (template_version >= 1 AND template_rev >= 1),
    CONSTRAINT acceptance_status_check CHECK (status IN ('pending', 'passed', 'returned', 'rejected', 'exempt')),
    CONSTRAINT acceptance_source_length_check CHECK (char_length(source) <= 128),
    CONSTRAINT acceptance_assignees_array_check CHECK (jsonb_typeof(assignees) = 'array'),
    CONSTRAINT acceptance_roles_array_check CHECK (jsonb_typeof(roles) = 'array'),
    CONSTRAINT acceptance_criteria_length_check CHECK (char_length(criteria) BETWEEN 1 AND 4000),
    CONSTRAINT acceptance_proof_object_check CHECK (jsonb_typeof(proof) = 'object'),
    CONSTRAINT acceptance_return_to_length_check CHECK (char_length(return_to) <= 64),
    CONSTRAINT acceptance_reason_length_check CHECK (char_length(reason) <= 4000),
    CONSTRAINT acceptance_decided_pair_check CHECK (
        (decided_by IS NULL AND decided_at IS NULL)
        OR (decided_by IS NOT NULL AND decided_at IS NOT NULL)
    ),
    CONSTRAINT acceptance_baseline_no_check CHECK (baseline_no IS NULL OR baseline_no >= 1),
    CONSTRAINT acceptance_created_by_kind_check CHECK (created_by_kind IN ('user', 'agent')),
    CONSTRAINT acceptance_round_unique UNIQUE (tenant_id, subject_kind, subject_id, key, round)
);
