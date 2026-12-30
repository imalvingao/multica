-- v01 merge-back evidence: execution-owned merge-back-to-trunk state and
-- evidence per release. Isolated namespace: schema collab. Upstream tables and
-- historical migrations are untouched.
CREATE TABLE collab.merge_back (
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
    source_branch TEXT NOT NULL,
    target_branch TEXT NOT NULL,
    commit_sha TEXT,
    pr_id UUID,
    status TEXT NOT NULL DEFAULT 'pending',
    proof_json JSONB,
    CONSTRAINT merge_back_pkey PRIMARY KEY (id),
    CONSTRAINT merge_back_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT merge_back_release_unique UNIQUE (tenant_id, release_id),
    CONSTRAINT merge_back_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT merge_back_rev_check CHECK (rev >= 1),
    CONSTRAINT merge_back_status_check CHECK (status IN ('pending', 'merged', 'verified')),
    CONSTRAINT merge_back_branches_check CHECK (
        btrim(source_branch) <> '' AND char_length(source_branch) <= 255
        AND btrim(target_branch) <> '' AND char_length(target_branch) <= 255
    ),
    CONSTRAINT merge_back_commit_sha_check CHECK (commit_sha IS NULL OR commit_sha ~ '^[0-9a-fA-F]{7,64}$'),
    CONSTRAINT merge_back_proof_object_check CHECK (proof_json IS NULL OR jsonb_typeof(proof_json) = 'object'),
    CONSTRAINT merge_back_evidence_required_check CHECK (
        status = 'pending'
        OR (status IN ('merged', 'verified') AND commit_sha IS NOT NULL AND pr_id IS NOT NULL AND proof_json IS NOT NULL)
    )
);
