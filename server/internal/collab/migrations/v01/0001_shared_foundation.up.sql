-- v01 shared foundation: permission support, idempotency/import mapping and event support.
-- Isolated namespace: schema collab. Upstream tables and historical migrations are untouched.
-- All business objects are created strictly: collisions fail the whole step so an
-- existing object is never adopted or replaced. Idempotency comes from schema_version.
-- Internal event references are checked by triggers using tenant + id lookup and scope
-- containment; foreign keys and cascades are prohibited by repository rules.
-- Every table carries the shared scope columns and the scope CHECK:
--   tenant:    workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id
--   workspace: workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id
--   project:   workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id

CREATE TABLE collab.policy (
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
    action TEXT NOT NULL,
    subject_kind TEXT NOT NULL,
    subject_id UUID NOT NULL,
    effect TEXT NOT NULL,
    CONSTRAINT policy_pkey PRIMARY KEY (id),
    CONSTRAINT policy_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT policy_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT policy_rev_check CHECK (rev >= 1),
    CONSTRAINT policy_effect_check CHECK (effect IN ('allow', 'deny')),
    CONSTRAINT policy_non_empty_check CHECK (btrim(action) <> '' AND btrim(subject_kind) <> '')
);

CREATE TABLE collab.request_key (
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
    key TEXT NOT NULL,
    hash TEXT NOT NULL,
    result JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT request_key_pkey PRIMARY KEY (id),
    CONSTRAINT request_key_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT request_key_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT request_key_rev_check CHECK (rev >= 1),
    CONSTRAINT request_key_actor_key_unique UNIQUE (tenant_id, actor, key),
    CONSTRAINT request_key_non_empty_check CHECK (btrim(key) <> '' AND btrim(hash) <> '')
);

CREATE TABLE collab.import_map (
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
    source TEXT NOT NULL,
    old_id TEXT NOT NULL,
    new_id UUID NOT NULL,
    batch TEXT NOT NULL,
    CONSTRAINT import_map_pkey PRIMARY KEY (id),
    CONSTRAINT import_map_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT import_map_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT import_map_rev_check CHECK (rev >= 1),
    CONSTRAINT import_map_source_old_id_unique UNIQUE (tenant_id, source, old_id),
    CONSTRAINT import_map_non_empty_check CHECK (btrim(source) <> '' AND btrim(old_id) <> '' AND btrim(batch) <> '')
);

CREATE TABLE collab.event (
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
    stream TEXT NOT NULL,
    seq BIGINT NOT NULL,
    type TEXT NOT NULL,
    actor JSONB NOT NULL,
    source TEXT NOT NULL,
    refs JSONB NOT NULL DEFAULT '{}'::jsonb,
    at TIMESTAMPTZ NOT NULL DEFAULT now(),
    payload JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT event_pkey PRIMARY KEY (id),
    CONSTRAINT event_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT event_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT event_rev_check CHECK (rev >= 1),
    CONSTRAINT event_stream_seq_unique UNIQUE (tenant_id, stream, seq),
    CONSTRAINT event_seq_positive_check CHECK (seq > 0),
    CONSTRAINT event_actor_object_check CHECK (jsonb_typeof(actor) = 'object'),
    CONSTRAINT event_non_empty_check CHECK (btrim(stream) <> '' AND btrim(type) <> '' AND btrim(source) <> '')
);

CREATE TABLE collab.outbox (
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
    destination TEXT NOT NULL,
    attempt INTEGER NOT NULL DEFAULT 0,
    next_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    lease TIMESTAMPTZ,
    status TEXT NOT NULL DEFAULT 'pending',
    CONSTRAINT outbox_pkey PRIMARY KEY (id),
    CONSTRAINT outbox_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT outbox_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT outbox_rev_check CHECK (rev >= 1),
    CONSTRAINT outbox_event_destination_unique UNIQUE (tenant_id, event_id, destination),
    CONSTRAINT outbox_attempt_non_negative_check CHECK (attempt >= 0),
    CONSTRAINT outbox_status_check CHECK (status IN ('pending', 'leased', 'sent', 'failed', 'dead')),
    CONSTRAINT outbox_non_empty_check CHECK (btrim(destination) <> '')
);

CREATE TABLE collab.inbox_event (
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
    consumer TEXT NOT NULL,
    event_id UUID NOT NULL,
    CONSTRAINT inbox_event_pkey PRIMARY KEY (id),
    CONSTRAINT inbox_event_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT inbox_event_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT inbox_event_rev_check CHECK (rev >= 1),
    CONSTRAINT inbox_event_consumer_event_unique UNIQUE (tenant_id, consumer, event_id),
    CONSTRAINT inbox_event_non_empty_check CHECK (btrim(consumer) <> '')
);

CREATE TABLE collab.projection (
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
    source TEXT NOT NULL,
    id_ref UUID NOT NULL,
    last_seq BIGINT NOT NULL DEFAULT 0,
    data JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT projection_pkey PRIMARY KEY (id),
    CONSTRAINT projection_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT projection_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT projection_rev_check CHECK (rev >= 1),
    CONSTRAINT projection_source_id_ref_unique UNIQUE (tenant_id, source, id_ref),
    CONSTRAINT projection_last_seq_non_negative_check CHECK (last_seq >= 0),
    CONSTRAINT projection_non_empty_check CHECK (btrim(source) <> '')
);

CREATE TABLE collab.relation (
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
    src_kind TEXT NOT NULL,
    src_id UUID NOT NULL,
    dst_kind TEXT NOT NULL,
    dst_id UUID NOT NULL,
    kind TEXT NOT NULL,
    valid_from TIMESTAMPTZ NOT NULL DEFAULT now(),
    valid_to TIMESTAMPTZ,
    CONSTRAINT relation_pkey PRIMARY KEY (id),
    CONSTRAINT relation_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT relation_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT relation_rev_check CHECK (rev >= 1),
    CONSTRAINT relation_valid_window_check CHECK (valid_to IS NULL OR valid_to > valid_from),
    CONSTRAINT relation_non_empty_check CHECK (btrim(src_kind) <> '' AND btrim(dst_kind) <> '' AND btrim(kind) <> '')
);

CREATE TABLE collab.notice (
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
    user_id UUID NOT NULL,
    read_at TIMESTAMPTZ,
    CONSTRAINT notice_pkey PRIMARY KEY (id),
    CONSTRAINT notice_tenant_id_id_key UNIQUE (tenant_id, id),
    CONSTRAINT notice_scope_check CHECK (
        (scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
        OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
        OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
    ),
    CONSTRAINT notice_rev_check CHECK (rev >= 1),
    CONSTRAINT notice_event_user_unique UNIQUE (tenant_id, event_id, user_id)
);

-- Process events are append-only. Corrections are new events/versions, never edits.
CREATE FUNCTION collab.event_append_only()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'collab.event is append-only: % is not permitted', TG_OP
        USING ERRCODE = '55000';
END;
$$;

CREATE TRIGGER event_append_only
    BEFORE UPDATE OR DELETE OR TRUNCATE ON collab.event
    FOR EACH STATEMENT
    EXECUTE FUNCTION collab.event_append_only();

-- Event references are checked without SQL foreign keys. The target event is
-- looked up by tenant + id and locked FOR KEY SHARE so a concurrent delete or
-- key update of a mutable target cannot race the reference. The child scope
-- must cover the event scope (tenant > workspace > project). A project scope
-- requires both the target workspace and project to match. Missing, cross-
-- tenant and out-of-scope targets share one error SQLSTATE.
CREATE FUNCTION collab.validate_event_reference()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    target_workspace UUID;
    target_project UUID;
BEGIN
    SELECT e.workspace_id, e.project_id
      INTO target_workspace, target_project
      FROM collab.event AS e
     WHERE e.tenant_id = NEW.tenant_id
       AND e.id = NEW.event_id
     FOR KEY SHARE;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'collab.% event reference is missing or outside the same tenant', TG_TABLE_NAME
            USING ERRCODE = '23503';
    END IF;
    IF NOT (
        NEW.scope_kind = 'tenant'
        OR (NEW.scope_kind = 'workspace' AND target_workspace IS NOT NULL AND target_workspace = NEW.workspace_id)
        OR (NEW.scope_kind = 'project'
            AND NEW.workspace_id IS NOT NULL AND NEW.project_id IS NOT NULL
            AND target_workspace IS NOT NULL AND target_project IS NOT NULL
            AND target_workspace = NEW.workspace_id AND target_project = NEW.project_id)
    ) THEN
        RAISE EXCEPTION 'collab.% event reference is outside the write scope', TG_TABLE_NAME
            USING ERRCODE = '23503';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER outbox_event_reference_check
    BEFORE INSERT OR UPDATE OF tenant_id, scope_kind, workspace_id, project_id, scope_key, event_id
    ON collab.outbox
    FOR EACH ROW
    EXECUTE FUNCTION collab.validate_event_reference();

CREATE TRIGGER inbox_event_event_reference_check
    BEFORE INSERT OR UPDATE OF tenant_id, scope_kind, workspace_id, project_id, scope_key, event_id
    ON collab.inbox_event
    FOR EACH ROW
    EXECUTE FUNCTION collab.validate_event_reference();

CREATE TRIGGER notice_event_reference_check
    BEFORE INSERT OR UPDATE OF tenant_id, scope_kind, workspace_id, project_id, scope_key, event_id
    ON collab.notice
    FOR EACH ROW
    EXECUTE FUNCTION collab.validate_event_reference();
