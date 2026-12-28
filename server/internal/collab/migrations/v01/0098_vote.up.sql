-- v01 stage gate votes. One vote per checker per gate round; rounds are
-- separate gate rows, and votes from returned rounds are retained unchanged.
-- No foreign keys or cascades: the gate id is validated under the gate lock by
-- the transactional write entry.
CREATE TABLE collab.vote (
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
    gate_id UUID NOT NULL,
    user_id UUID NOT NULL,
    round INTEGER NOT NULL DEFAULT 1,
    result TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    proof JSONB NOT NULL DEFAULT '{}'::jsonb,
    separation_of_duties BOOLEAN NOT NULL DEFAULT true,
    sod_override BOOLEAN NOT NULL DEFAULT false,
    CONSTRAINT vote_pkey PRIMARY KEY (id),
    CONSTRAINT vote_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT vote_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT vote_rev_check CHECK (rev >= 1),
    CONSTRAINT vote_round_positive_check CHECK (round >= 1),
    CONSTRAINT vote_result_check CHECK (result IN ('pass', 'return', 'reject')),
    CONSTRAINT vote_reason_length_check CHECK (char_length(reason) <= 4000),
    CONSTRAINT vote_reason_required_check CHECK (result = 'pass' OR char_length(btrim(reason)) > 0),
    CONSTRAINT vote_proof_object_check CHECK (jsonb_typeof(proof) = 'object'),
    CONSTRAINT vote_sod_override_check CHECK (NOT sod_override OR NOT separation_of_duties),
    CONSTRAINT vote_gate_user_unique UNIQUE (tenant_id, gate_id, user_id),
    CONSTRAINT vote_non_empty_check CHECK (gate_id IS NOT NULL AND user_id IS NOT NULL)
);
