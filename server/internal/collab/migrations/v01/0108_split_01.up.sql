-- v01 split_01: storage foundation for the split.v1 requirement -> epic ->
-- story -> main issue split flow. Creates the batch, candidate node, agent
-- attempt, idempotency receipt, origin fingerprint, template policy, and
-- progress projection tables. Isolated namespace: schema collab. Upstream
-- tables and historical migrations are untouched. No foreign keys or cascades:
-- ownership, scope, source revisions and target permissions are re-validated
-- by the transactional write entry. Triggers enforce invariants that cannot
-- be expressed without cross-row reads: parent keys and batch references must
-- exist in the same tenant, scope, and batch, and nodes are frozen once their
-- batch is committed.
CREATE TABLE collab.split_batch (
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
    actor UUID NOT NULL,
    source_kind TEXT NOT NULL,
    source_id UUID NOT NULL,
    source_rev BIGINT NOT NULL,
    baseline_id UUID NOT NULL,
    template_rev BIGINT NOT NULL,
    snapshot_hash TEXT NOT NULL,
    steps JSONB NOT NULL DEFAULT '[]'::jsonb,
    status TEXT NOT NULL DEFAULT 'draft',
    tree_hash TEXT NOT NULL DEFAULT '',
    include_children BOOLEAN NOT NULL DEFAULT false,
    confirmed_by UUID,
    confirmed_at TIMESTAMPTZ,
    result JSONB,
    CONSTRAINT split_batch_pkey PRIMARY KEY (id),
    CONSTRAINT split_batch_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_batch_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_batch_rev_check CHECK (rev >= 1),
    CONSTRAINT split_batch_source_kind_check CHECK (source_kind IN ('requirement', 'epic', 'story')),
    CONSTRAINT split_batch_source_rev_check CHECK (source_rev >= 1),
    CONSTRAINT split_batch_template_rev_check CHECK (template_rev >= 1),
    CONSTRAINT split_batch_snapshot_hash_check CHECK (btrim(snapshot_hash) <> '' AND char_length(snapshot_hash) <= 128),
    CONSTRAINT split_batch_steps_array_check CHECK (jsonb_typeof(steps) = 'array'),
    CONSTRAINT split_batch_status_check CHECK (status IN ('draft', 'generating', 'review', 'committed', 'failed')),
    CONSTRAINT split_batch_tree_hash_check CHECK (char_length(tree_hash) <= 128),
    CONSTRAINT split_batch_result_array_check CHECK (result IS NULL OR jsonb_typeof(result) = 'array'),
    CONSTRAINT split_batch_confirmed_pair_check CHECK ((confirmed_by IS NULL) = (confirmed_at IS NULL)),
    CONSTRAINT split_batch_committed_check CHECK (
        status <> 'committed'
        OR (confirmed_by IS NOT NULL AND confirmed_at IS NOT NULL AND result IS NOT NULL AND btrim(tree_hash) <> '')
    )
);

CREATE TABLE collab.split_node (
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
    batch_id UUID NOT NULL,
    local_id TEXT NOT NULL,
    parent_local_id TEXT,
    kind TEXT NOT NULL,
    fields JSONB NOT NULL DEFAULT '{}'::jsonb,
    reason TEXT NOT NULL DEFAULT '',
    origin TEXT NOT NULL DEFAULT 'manual',
    attempt_id UUID,
    edited BOOLEAN NOT NULL DEFAULT false,
    original_fields JSONB NOT NULL DEFAULT '{}'::jsonb,
    diff JSONB NOT NULL DEFAULT '{}'::jsonb,
    target_id UUID,
    CONSTRAINT split_node_pkey PRIMARY KEY (id),
    CONSTRAINT split_node_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_node_batch_local_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, local_id),
    CONSTRAINT split_node_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_node_rev_check CHECK (rev >= 1),
    CONSTRAINT split_node_local_id_check CHECK (btrim(local_id) <> '' AND char_length(local_id) <= 64),
    CONSTRAINT split_node_parent_local_id_check CHECK (parent_local_id IS NULL OR (btrim(parent_local_id) <> '' AND char_length(parent_local_id) <= 64)),
    CONSTRAINT split_node_parent_not_self_check CHECK (parent_local_id IS NULL OR parent_local_id <> local_id),
    CONSTRAINT split_node_kind_check CHECK (kind IN ('epic', 'story', 'issue', 'sub_issue')),
    CONSTRAINT split_node_fields_object_check CHECK (jsonb_typeof(fields) = 'object'),
    CONSTRAINT split_node_reason_length_check CHECK (char_length(reason) <= 4000),
    CONSTRAINT split_node_origin_check CHECK (origin IN ('manual', 'agent')),
    CONSTRAINT split_node_original_fields_object_check CHECK (jsonb_typeof(original_fields) = 'object'),
    CONSTRAINT split_node_diff_object_check CHECK (jsonb_typeof(diff) = 'object')
);

CREATE TABLE collab.split_attempt (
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
    batch_id UUID NOT NULL,
    step TEXT NOT NULL,
    attempt INTEGER NOT NULL,
    agent_id UUID NOT NULL,
    task_id UUID,
    run_id UUID,
    input_hash TEXT NOT NULL,
    output_hash TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'pending',
    deadline TIMESTAMPTZ NOT NULL,
    error_code TEXT NOT NULL DEFAULT '',
    CONSTRAINT split_attempt_pkey PRIMARY KEY (id),
    CONSTRAINT split_attempt_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_attempt_batch_step_attempt_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, step, attempt),
    CONSTRAINT split_attempt_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_attempt_rev_check CHECK (rev >= 1),
    CONSTRAINT split_attempt_step_check CHECK (step IN ('epic', 'story', 'issue', 'sub_issue')),
    CONSTRAINT split_attempt_attempt_positive_check CHECK (attempt >= 1),
    CONSTRAINT split_attempt_input_hash_check CHECK (btrim(input_hash) <> '' AND char_length(input_hash) <= 128),
    CONSTRAINT split_attempt_output_hash_check CHECK (char_length(output_hash) <= 128),
    CONSTRAINT split_attempt_status_check CHECK (status IN ('pending', 'running', 'succeeded', 'failed', 'cancelled', 'superseded')),
    CONSTRAINT split_attempt_error_code_length_check CHECK (char_length(error_code) <= 64)
);

CREATE TABLE collab.split_receipt (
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
    actor UUID NOT NULL,
    operation TEXT NOT NULL,
    key TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    batch_id UUID,
    response JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT split_receipt_pkey PRIMARY KEY (id),
    CONSTRAINT split_receipt_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_receipt_actor_operation_key_unique UNIQUE (tenant_id, scope_kind, scope_key, actor, operation, key),
    CONSTRAINT split_receipt_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_receipt_rev_check CHECK (rev >= 1),
    CONSTRAINT split_receipt_operation_check CHECK (btrim(operation) <> '' AND char_length(operation) <= 200),
    CONSTRAINT split_receipt_key_check CHECK (btrim(key) <> '' AND char_length(key) <= 128),
    CONSTRAINT split_receipt_request_hash_check CHECK (btrim(request_hash) <> '' AND char_length(request_hash) <= 128),
    CONSTRAINT split_receipt_response_object_check CHECK (jsonb_typeof(response) = 'object')
);

CREATE TABLE collab.split_origin (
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
    parent_kind TEXT NOT NULL,
    parent_id UUID NOT NULL,
    baseline_id UUID NOT NULL,
    kind TEXT NOT NULL,
    fingerprint TEXT NOT NULL,
    target_id UUID NOT NULL,
    batch_id UUID NOT NULL,
    local_id TEXT NOT NULL,
    CONSTRAINT split_origin_pkey PRIMARY KEY (id),
    CONSTRAINT split_origin_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_origin_parent_unique UNIQUE (tenant_id, scope_kind, scope_key, parent_kind, parent_id, baseline_id, kind, fingerprint),
    CONSTRAINT split_origin_batch_local_unique UNIQUE (tenant_id, scope_kind, scope_key, batch_id, local_id),
    CONSTRAINT split_origin_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_origin_rev_check CHECK (rev >= 1),
    CONSTRAINT split_origin_parent_kind_check CHECK (parent_kind IN ('requirement', 'epic', 'story', 'issue')),
    CONSTRAINT split_origin_kind_check CHECK (kind IN ('epic', 'story', 'issue', 'sub_issue')),
    CONSTRAINT split_origin_fingerprint_check CHECK (btrim(fingerprint) <> '' AND char_length(fingerprint) <= 128),
    CONSTRAINT split_origin_local_id_check CHECK (btrim(local_id) <> '' AND char_length(local_id) <= 64)
);

CREATE TABLE collab.split_policy (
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
    template_id UUID NOT NULL,
    config JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT split_policy_pkey PRIMARY KEY (id),
    CONSTRAINT split_policy_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_policy_template_rev_unique UNIQUE (tenant_id, scope_kind, scope_key, template_id, rev),
    CONSTRAINT split_policy_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_policy_rev_check CHECK (rev >= 1),
    CONSTRAINT split_policy_config_object_check CHECK (jsonb_typeof(config) = 'object')
);

CREATE TABLE collab.split_progress (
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
    kind TEXT NOT NULL,
    subject_id UUID NOT NULL,
    baseline_id UUID NOT NULL,
    value TEXT NOT NULL DEFAULT '',
    source_event UUID,
    policy_rev BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT split_progress_pkey PRIMARY KEY (id),
    CONSTRAINT split_progress_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT split_progress_target_unique UNIQUE (tenant_id, scope_kind, scope_key, kind, subject_id, baseline_id),
    CONSTRAINT split_progress_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT split_progress_rev_check CHECK (rev >= 1),
    CONSTRAINT split_progress_kind_check CHECK (kind IN ('requirement', 'epic')),
    CONSTRAINT split_progress_value_check CHECK (value IN ('', 'pending', 'draft', 'in_progress', 'active', 'blocked', 'done')),
    CONSTRAINT split_progress_policy_rev_check CHECK (policy_rev >= 0)
);

CREATE FUNCTION collab.validate_split_node_parent() RETURNS TRIGGER AS $$
DECLARE
    parent_exists BOOLEAN;
BEGIN
    IF NEW.parent_local_id IS NULL THEN
        RETURN NEW;
    END IF;
    SELECT EXISTS (
        SELECT 1
        FROM collab.split_node p
        WHERE p.tenant_id = NEW.tenant_id
          AND p.scope_kind = NEW.scope_kind
          AND p.scope_key = NEW.scope_key
          AND p.batch_id = NEW.batch_id
          AND p.local_id = NEW.parent_local_id
    ) INTO parent_exists;
    IF NOT parent_exists THEN
        RAISE EXCEPTION 'split_node parent % does not exist in batch %', NEW.parent_local_id, NEW.batch_id
            USING ERRCODE = '23503';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE FUNCTION collab.split_node_guard() RETURNS TRIGGER AS $$
DECLARE
    batch_status TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        SELECT b.status INTO batch_status
        FROM collab.split_batch b
        WHERE b.tenant_id = OLD.tenant_id
          AND b.scope_kind = OLD.scope_kind
          AND b.scope_key = OLD.scope_key
          AND b.id = OLD.batch_id;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'split_batch % does not exist in scope %', OLD.batch_id, OLD.scope_key
                USING ERRCODE = '23503';
        END IF;
        IF batch_status = 'committed' THEN
            RAISE EXCEPTION 'split_node is frozen after batch % is committed', OLD.batch_id
                USING ERRCODE = '23514';
        END IF;
        IF EXISTS (
            SELECT 1
            FROM collab.split_node c
            WHERE c.tenant_id = OLD.tenant_id
              AND c.scope_kind = OLD.scope_kind
              AND c.scope_key = OLD.scope_key
              AND c.batch_id = OLD.batch_id
              AND c.parent_local_id = OLD.local_id
        ) THEN
            RAISE EXCEPTION 'split_node % has child nodes and cannot be deleted', OLD.local_id
                USING ERRCODE = '23514';
        END IF;
        RETURN OLD;
    END IF;

    IF TG_OP = 'UPDATE' THEN
        IF NEW.tenant_id <> OLD.tenant_id
           OR NEW.scope_kind <> OLD.scope_kind
           OR NEW.workspace_id IS DISTINCT FROM OLD.workspace_id
           OR NEW.project_id IS DISTINCT FROM OLD.project_id
           OR NEW.scope_key <> OLD.scope_key
           OR NEW.batch_id <> OLD.batch_id THEN
            RAISE EXCEPTION 'split_node ownership and scope are immutable'
                USING ERRCODE = '23514';
        END IF;
        SELECT b.status INTO batch_status
        FROM collab.split_batch b
        WHERE b.tenant_id = OLD.tenant_id
          AND b.scope_kind = OLD.scope_kind
          AND b.scope_key = OLD.scope_key
          AND b.id = OLD.batch_id;
        IF NOT FOUND THEN
            RAISE EXCEPTION 'split_batch % does not exist in scope %', OLD.batch_id, OLD.scope_key
                USING ERRCODE = '23503';
        END IF;
        IF batch_status = 'committed' THEN
            RAISE EXCEPTION 'split_node is frozen after batch % is committed', OLD.batch_id
                USING ERRCODE = '23514';
        END IF;
        IF NEW.local_id <> OLD.local_id AND EXISTS (
            SELECT 1
            FROM collab.split_node c
            WHERE c.tenant_id = OLD.tenant_id
              AND c.scope_kind = OLD.scope_kind
              AND c.scope_key = OLD.scope_key
              AND c.batch_id = OLD.batch_id
              AND c.parent_local_id = OLD.local_id
        ) THEN
            RAISE EXCEPTION 'split_node % has child nodes and local_id cannot be changed', OLD.local_id
                USING ERRCODE = '23514';
        END IF;
    END IF;

    SELECT b.status INTO batch_status
    FROM collab.split_batch b
    WHERE b.tenant_id = NEW.tenant_id
      AND b.scope_kind = NEW.scope_kind
      AND b.scope_key = NEW.scope_key
      AND b.id = NEW.batch_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'split_batch % does not exist in scope %', NEW.batch_id, NEW.scope_key
            USING ERRCODE = '23503';
    END IF;
    IF batch_status = 'committed' THEN
        RAISE EXCEPTION 'split_node is frozen after batch % is committed', NEW.batch_id
            USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE FUNCTION collab.validate_split_batch_reference() RETURNS TRIGGER AS $$
DECLARE
    batch_exists BOOLEAN;
BEGIN
    IF NEW.batch_id IS NULL THEN
        RETURN NEW;
    END IF;
    SELECT EXISTS (
        SELECT 1
        FROM collab.split_batch b
        WHERE b.id = NEW.batch_id
          AND b.tenant_id = NEW.tenant_id
          AND b.scope_kind = NEW.scope_kind
          AND b.scope_key = NEW.scope_key
    ) INTO batch_exists;
    IF NOT batch_exists THEN
        RAISE EXCEPTION 'split_batch % does not exist in scope %', NEW.batch_id, NEW.scope_key
            USING ERRCODE = '23503';
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER split_node_parent_check
    BEFORE INSERT OR UPDATE OF parent_local_id, batch_id ON collab.split_node
    FOR EACH ROW EXECUTE FUNCTION collab.validate_split_node_parent();

CREATE TRIGGER split_node_guard
    BEFORE INSERT OR UPDATE OR DELETE ON collab.split_node
    FOR EACH ROW EXECUTE FUNCTION collab.split_node_guard();

CREATE TRIGGER split_attempt_batch_check
    BEFORE INSERT OR UPDATE ON collab.split_attempt
    FOR EACH ROW EXECUTE FUNCTION collab.validate_split_batch_reference();

CREATE TRIGGER split_receipt_batch_check
    BEFORE INSERT OR UPDATE ON collab.split_receipt
    FOR EACH ROW EXECUTE FUNCTION collab.validate_split_batch_reference();

CREATE TRIGGER split_origin_batch_check
    BEFORE INSERT OR UPDATE ON collab.split_origin
    FOR EACH ROW EXECUTE FUNCTION collab.validate_split_batch_reference();
