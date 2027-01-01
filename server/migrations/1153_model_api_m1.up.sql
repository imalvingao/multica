-- 1153_model_api_m1: tenant model API base configuration (ARC-MUL-430 3.1).
--
-- One tenant_model_config row is the single root for a tenant; profiles live
-- under the root keyed by (tenant_id, id) and keep soft-deleted rows so an id
-- can never be reused. Workspace choices have one header per workspace and one
-- detail row per step; a detail row stores only the selected profile_id.
-- Commands carry the 24h idempotency key and outbox rows are deduplicated by
-- (tenant_id, workspace_scope, rev, kind).
--
-- Repository migrations do not declare FOREIGN KEY constraints (MUL-11569, no
-- foreign keys in the schema). The referential edges named by the architecture
-- are enforced by the guard triggers below, which raise SQLSTATE 23503
-- (foreign_key_violation) with the edge name in CONSTRAINT, so callers observe
-- the same failure as a PostgreSQL foreign key while parent teardown stays in
-- application code.

CREATE SEQUENCE IF NOT EXISTS tenant_model_generation_seq
    AS BIGINT
    START WITH 1
    INCREMENT BY 1
    MINVALUE 1
    NO MAXVALUE
    CACHE 1;

CREATE TABLE IF NOT EXISTS tenant_model_config (
    tenant_id UUID PRIMARY KEY,
    base_url TEXT NOT NULL DEFAULT '',
    environment TEXT NOT NULL DEFAULT '',
    egress_permit BOOLEAN NOT NULL DEFAULT false,
    enabled BOOLEAN NOT NULL DEFAULT false,
    limits JSONB NOT NULL,
    default_profiles JSONB NOT NULL DEFAULT '{}'::jsonb,
    secret_version UUID,
    rev BIGINT NOT NULL DEFAULT 1 CHECK (rev BETWEEN 1 AND 9007199254740991),
    generation BIGINT NOT NULL DEFAULT nextval('tenant_model_generation_seq')
        CHECK (generation BETWEEN 1 AND 9007199254740991),
    digest TEXT NOT NULL DEFAULT '',
    policy_digest TEXT NOT NULL DEFAULT '',
    rotation_pending BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_by UUID NOT NULL,
    updated_by UUID NOT NULL,
    CONSTRAINT tenant_model_config_limits_object_check CHECK (jsonb_typeof(limits) = 'object'),
    CONSTRAINT tenant_model_config_default_profiles_object_check CHECK (jsonb_typeof(default_profiles) = 'object')
);

CREATE TABLE IF NOT EXISTS tenant_model_profile (
    tenant_id UUID NOT NULL,
    id TEXT NOT NULL,
    label TEXT NOT NULL,
    model TEXT NOT NULL,
    steps TEXT[] NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT false,
    max_input_bytes BIGINT NOT NULL CHECK (max_input_bytes BETWEEN 1 AND 9007199254740991),
    max_output_tokens BIGINT NOT NULL CHECK (max_output_tokens BETWEEN 1 AND 9007199254740991),
    max_cost_per_call_micros BIGINT NOT NULL CHECK (max_cost_per_call_micros BETWEEN 1 AND 9007199254740991),
    deleted_at TIMESTAMPTZ,
    PRIMARY KEY (tenant_id, id),
    CONSTRAINT tenant_model_profile_id_format CHECK (id ~ '^[A-Za-z0-9._-]{1,128}$'),
    CONSTRAINT tenant_model_profile_label_bytes CHECK (octet_length(label) BETWEEN 1 AND 128),
    CONSTRAINT tenant_model_profile_model_bytes CHECK (octet_length(model) BETWEEN 1 AND 128),
    CONSTRAINT tenant_model_profile_steps_check CHECK (
        cardinality(steps) BETWEEN 1 AND 3
        AND array_position(steps, NULL::text) IS NULL
        AND steps <@ ARRAY['epic','story','issue']::text[]
        AND (cardinality(steps) < 2 OR steps[1] <> steps[2])
        AND (cardinality(steps) < 3 OR (steps[1] <> steps[3] AND steps[2] <> steps[3]))
    )
);

CREATE TABLE IF NOT EXISTS workspace_model_choice (
    tenant_id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    choice_rev BIGINT NOT NULL DEFAULT 1 CHECK (choice_rev BETWEEN 1 AND 9007199254740991),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by UUID NOT NULL,
    PRIMARY KEY (tenant_id, workspace_id)
);

CREATE TABLE IF NOT EXISTS workspace_model_choice_item (
    tenant_id UUID NOT NULL,
    workspace_id UUID NOT NULL,
    step TEXT NOT NULL CHECK (step IN ('epic','story','issue')),
    profile_id TEXT NOT NULL,
    PRIMARY KEY (tenant_id, workspace_id, step),
    CONSTRAINT workspace_model_choice_item_profile_format CHECK (profile_id ~ '^[A-Za-z0-9._-]{1,128}$')
);

CREATE TABLE IF NOT EXISTS model_command (
    tenant_id UUID NOT NULL,
    actor_id UUID NOT NULL,
    route_scope TEXT NOT NULL CHECK (btrim(route_scope) <> '' AND char_length(route_scope) <= 128),
    key UUID NOT NULL,
    request_digest TEXT NOT NULL CHECK (char_length(request_digest) BETWEEN 1 AND 128),
    status TEXT NOT NULL CHECK (status IN ('in_progress','succeeded','failed')),
    result_version BIGINT CHECK (result_version IS NULL OR result_version BETWEEN 1 AND 9007199254740991),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, actor_id, route_scope, key)
);

CREATE TABLE IF NOT EXISTS model_change_outbox (
    tenant_id UUID NOT NULL,
    workspace_scope TEXT NOT NULL CHECK (btrim(workspace_scope) <> '' AND char_length(workspace_scope) <= 128),
    rev BIGINT NOT NULL CHECK (rev BETWEEN 1 AND 9007199254740991),
    kind TEXT NOT NULL CHECK (btrim(kind) <> '' AND char_length(kind) <= 64),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, workspace_scope, rev, kind)
);

CREATE OR REPLACE FUNCTION tenant_model_config_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    limit_concurrency TEXT;
    limit_requests TEXT;
    limit_cost TEXT;
    limit_cost_value BIGINT;
BEGIN
    IF NOT EXISTS (SELECT 1 FROM tenant t WHERE t.id = NEW.tenant_id) THEN
        RAISE EXCEPTION 'tenant % does not exist', NEW.tenant_id
            USING ERRCODE = '23503', CONSTRAINT = 'tenant_model_config_tenant_fkey';
    END IF;
    limit_concurrency := NEW.limits->>'max_concurrency';
    limit_requests := NEW.limits->>'max_requests_per_minute';
    limit_cost := NEW.limits->>'max_cost_per_call_micros';
    IF limit_concurrency IS NULL OR limit_concurrency !~ '^[1-9][0-9]{0,15}$'
        OR limit_requests IS NULL OR limit_requests !~ '^[1-9][0-9]{0,15}$'
        OR limit_cost IS NULL OR limit_cost !~ '^[1-9][0-9]{0,15}$' THEN
        RAISE EXCEPTION 'limits must contain positive max_concurrency, max_requests_per_minute and max_cost_per_call_micros'
            USING ERRCODE = '23514', CONSTRAINT = 'tenant_model_config_limits_check';
    END IF;
    IF limit_concurrency::BIGINT > 9007199254740991
        OR limit_requests::BIGINT > 9007199254740991
        OR limit_cost::BIGINT > 9007199254740991 THEN
        RAISE EXCEPTION 'limits exceed the supported integer range'
            USING ERRCODE = '23514', CONSTRAINT = 'tenant_model_config_limits_check';
    END IF;
    limit_cost_value := limit_cost::BIGINT;
    IF TG_OP = 'UPDATE' AND EXISTS (
        SELECT 1 FROM tenant_model_profile p
        WHERE p.tenant_id = NEW.tenant_id
          AND p.deleted_at IS NULL
          AND p.max_cost_per_call_micros > limit_cost_value
    ) THEN
        RAISE EXCEPTION 'limits.max_cost_per_call_micros % is below an active profile limit', limit_cost_value
            USING ERRCODE = '23514', CONSTRAINT = 'tenant_model_config_profile_cost_check';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_tenant_model_config_guard ON tenant_model_config;
CREATE TRIGGER trg_tenant_model_config_guard
    BEFORE INSERT OR UPDATE OF tenant_id, limits ON tenant_model_config
    FOR EACH ROW EXECUTE FUNCTION tenant_model_config_guard();

CREATE OR REPLACE FUNCTION tenant_model_profile_guard() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    limit_cost_value BIGINT;
BEGIN
    SELECT (c.limits->>'max_cost_per_call_micros')::BIGINT INTO limit_cost_value
    FROM tenant_model_config c WHERE c.tenant_id = NEW.tenant_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'tenant_model_config % does not exist', NEW.tenant_id
            USING ERRCODE = '23503', CONSTRAINT = 'tenant_model_profile_root_fkey';
    END IF;
    IF limit_cost_value IS NULL OR NEW.max_cost_per_call_micros > limit_cost_value THEN
        RAISE EXCEPTION 'profile max_cost_per_call_micros % exceeds tenant limit %', NEW.max_cost_per_call_micros, limit_cost_value
            USING ERRCODE = '23514', CONSTRAINT = 'tenant_model_profile_cost_limit_check';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_tenant_model_profile_guard ON tenant_model_profile;
CREATE TRIGGER trg_tenant_model_profile_guard
    BEFORE INSERT OR UPDATE ON tenant_model_profile
    FOR EACH ROW EXECUTE FUNCTION tenant_model_profile_guard();

CREATE OR REPLACE FUNCTION workspace_model_choice_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM workspace w
        WHERE w.id = NEW.workspace_id AND w.tenant_id = NEW.tenant_id
    ) THEN
        RAISE EXCEPTION 'workspace % does not belong to tenant %', NEW.workspace_id, NEW.tenant_id
            USING ERRCODE = '23503', CONSTRAINT = 'workspace_model_choice_workspace_fkey';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_workspace_model_choice_guard ON workspace_model_choice;
CREATE TRIGGER trg_workspace_model_choice_guard
    BEFORE INSERT OR UPDATE OF tenant_id, workspace_id ON workspace_model_choice
    FOR EACH ROW EXECUTE FUNCTION workspace_model_choice_guard();

CREATE OR REPLACE FUNCTION workspace_model_choice_item_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM workspace_model_choice c
        WHERE c.tenant_id = NEW.tenant_id AND c.workspace_id = NEW.workspace_id
    ) THEN
        RAISE EXCEPTION 'workspace_model_choice %/% does not exist', NEW.tenant_id, NEW.workspace_id
            USING ERRCODE = '23503', CONSTRAINT = 'workspace_model_choice_item_header_fkey';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM tenant_model_profile p
        WHERE p.tenant_id = NEW.tenant_id AND p.id = NEW.profile_id
    ) THEN
        RAISE EXCEPTION 'tenant_model_profile %/% does not exist', NEW.tenant_id, NEW.profile_id
            USING ERRCODE = '23503', CONSTRAINT = 'workspace_model_choice_item_profile_fkey';
    END IF;
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_workspace_model_choice_item_guard ON workspace_model_choice_item;
CREATE TRIGGER trg_workspace_model_choice_item_guard
    BEFORE INSERT OR UPDATE OF tenant_id, workspace_id, step, profile_id ON workspace_model_choice_item
    FOR EACH ROW EXECUTE FUNCTION workspace_model_choice_item_guard();
