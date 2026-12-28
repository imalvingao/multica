-- v01 baseline and change request core: adds the current baseline pointer to
-- requirements and creates the append-only baseline snapshots and change
-- request records. Isolated namespace: schema collab.
ALTER TABLE collab.requirement ADD COLUMN current_baseline UUID;

CREATE TABLE collab.baseline (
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
    requirement_id UUID NOT NULL,
    no BIGINT,
    state TEXT NOT NULL,
    title TEXT NOT NULL DEFAULT '',
    snapshot JSONB NOT NULL DEFAULT '{}'::jsonb,
    target TEXT NOT NULL,
    proof JSONB NOT NULL DEFAULT '{}'::jsonb,
    acceptance_refs_json JSONB NOT NULL DEFAULT '[]'::jsonb,
    source_change_id UUID,
    source_baseline_id UUID,
    confirmed_by UUID,
    confirmed_at TIMESTAMPTZ,
    CONSTRAINT baseline_pkey PRIMARY KEY (id),
    CONSTRAINT baseline_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT baseline_requirement_no_unique UNIQUE (tenant_id, requirement_id, no),
    CONSTRAINT baseline_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT baseline_rev_check CHECK (rev >= 1),
    CONSTRAINT baseline_no_positive_check CHECK (no IS NULL OR no >= 1),
    CONSTRAINT baseline_state_check CHECK (state IN ('draft', 'confirmed', 'superseded')),
    CONSTRAINT baseline_target_non_empty_check CHECK (btrim(target) <> ''),
    CONSTRAINT baseline_snapshot_object_check CHECK (jsonb_typeof(snapshot) = 'object'),
    CONSTRAINT baseline_proof_object_check CHECK (jsonb_typeof(proof) = 'object'),
    CONSTRAINT baseline_acceptance_refs_array_check CHECK (jsonb_typeof(acceptance_refs_json) = 'array'),
    CONSTRAINT baseline_confirmed_pair_check CHECK (
        (state = 'draft' AND no IS NULL AND confirmed_by IS NULL AND confirmed_at IS NULL)
        OR (state IN ('confirmed', 'superseded') AND no IS NOT NULL AND confirmed_by IS NOT NULL AND confirmed_at IS NOT NULL)
    )
);

CREATE TABLE collab.change_req (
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
    requirement_id UUID NOT NULL,
    from_id UUID NOT NULL,
    to_id UUID,
    kind TEXT NOT NULL DEFAULT 'standard',
    reason TEXT NOT NULL,
    delta JSONB NOT NULL DEFAULT '{}'::jsonb,
    impact JSONB NOT NULL DEFAULT '{}'::jsonb,
    state TEXT NOT NULL,
    decided_by UUID,
    decided_at TIMESTAMPTZ,
    decision_proof JSONB NOT NULL DEFAULT '{}'::jsonb,
    archived_at TIMESTAMPTZ,
    archived_by UUID,
    CONSTRAINT change_req_pkey PRIMARY KEY (id),
    CONSTRAINT change_req_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT change_req_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT change_req_rev_check CHECK (rev >= 1),
    CONSTRAINT change_req_state_check CHECK (state IN ('draft', 'assessing', 'pending_confirm', 'confirmed', 'rejected', 'merged')),
    CONSTRAINT change_req_kind_check CHECK (kind IN ('standard', 'temporary_insertion', 'production_hotfix')),
    CONSTRAINT change_req_reason_non_empty_check CHECK (btrim(reason) <> ''),
    CONSTRAINT change_req_delta_object_check CHECK (jsonb_typeof(delta) = 'object'),
    CONSTRAINT change_req_impact_object_check CHECK (jsonb_typeof(impact) = 'object'),
    CONSTRAINT change_req_proof_object_check CHECK (jsonb_typeof(decision_proof) = 'object'),
    CONSTRAINT change_req_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL)),
    CONSTRAINT change_req_decision_pair_check CHECK ((decided_by IS NULL) = (decided_at IS NULL))
);
