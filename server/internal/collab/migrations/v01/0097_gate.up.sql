-- v01 stage gate records. One row per requirement stage attempt (round).
-- Isolated namespace: schema collab. Upstream tables and historical migrations
-- are untouched. No foreign keys or cascades: subject ownership, scope, roster
-- and template snapshots are re-validated by the transactional write entry.
CREATE TABLE collab.gate (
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
    stage TEXT NOT NULL,
    round INTEGER NOT NULL DEFAULT 1,
    template_id UUID NOT NULL,
    template_version BIGINT NOT NULL DEFAULT 1,
    template_rev BIGINT NOT NULL DEFAULT 1,
    status TEXT NOT NULL DEFAULT 'pending',
    source TEXT NOT NULL DEFAULT 'votes',
    basis TEXT NOT NULL DEFAULT '',
    created_by_kind TEXT NOT NULL DEFAULT 'user',
    submitted_by_user UUID,
    snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
    roster JSONB NOT NULL DEFAULT '{}'::jsonb,
    proof JSONB NOT NULL DEFAULT '{}'::jsonb,
    return_to TEXT NOT NULL DEFAULT '',
    returned_stage TEXT NOT NULL DEFAULT '',
    next_executable_stage TEXT NOT NULL DEFAULT '',
    outcome_reason TEXT NOT NULL DEFAULT '',
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    previous_gate_id UUID,
    CONSTRAINT gate_pkey PRIMARY KEY (id),
    CONSTRAINT gate_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT gate_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT gate_rev_check CHECK (rev >= 1),
    CONSTRAINT gate_subject_kind_check CHECK (subject_kind IN ('requirement')),
    CONSTRAINT gate_stage_format_check CHECK (stage ~ '^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$'),
    CONSTRAINT gate_round_positive_check CHECK (round >= 1),
    CONSTRAINT gate_template_refs_check CHECK (template_version >= 1 AND template_rev >= 1),
    CONSTRAINT gate_status_check CHECK (status IN ('pending', 'partially_passed', 'passed', 'returned', 'rejected', 'exempt')),
    CONSTRAINT gate_source_check CHECK (source IN ('votes', 'exempt')),
    CONSTRAINT gate_basis_length_check CHECK (char_length(basis) <= 2000),
    CONSTRAINT gate_return_to_check CHECK (return_to IN ('', 'current', 'previous')),
    CONSTRAINT gate_returned_stage_length_check CHECK (char_length(returned_stage) <= 64),
    CONSTRAINT gate_next_stage_length_check CHECK (char_length(next_executable_stage) <= 64),
    CONSTRAINT gate_outcome_reason_length_check CHECK (char_length(outcome_reason) <= 4000),
    CONSTRAINT gate_created_by_kind_check CHECK (created_by_kind IN ('user', 'agent')),
    CONSTRAINT gate_snapshot_object_check CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT gate_roster_object_check CHECK (jsonb_typeof(roster) = 'object'),
    CONSTRAINT gate_proof_object_check CHECK (jsonb_typeof(proof) = 'object'),
    CONSTRAINT gate_decided_pair_check CHECK (
        (decided_by IS NULL AND decided_at IS NULL)
        OR (decided_by IS NOT NULL AND decided_at IS NOT NULL)
    ),
    CONSTRAINT gate_round_unique UNIQUE (tenant_id, subject_kind, subject_id, stage, round)
);
