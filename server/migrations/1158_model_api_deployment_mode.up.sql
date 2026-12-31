-- 1158_model_api_deployment_mode: explicit deployment mode marker for the
-- split external executor switch (ARC-MUL-430 3.4.5).
--
-- The marker is authoritative across instances once the switch commits: mode
-- is either 'legacy' (pre-tenant deployment singleton) or 'tenant' (per-tenant
-- resolver). egress_enabled is closed first on rollback and scheduling_paused
-- stops new scheduling during the switch drain; rollback keeps mode='tenant'
-- as a permanent fence and never reopens legacy mode. Missing row reads as
-- legacy with egress enabled and scheduling not paused.
CREATE TABLE IF NOT EXISTS model_api_deployment_mode (
    name TEXT PRIMARY KEY,
    mode TEXT NOT NULL,
    egress_enabled BOOLEAN NOT NULL DEFAULT true,
    scheduling_paused BOOLEAN NOT NULL DEFAULT false,
    rev BIGINT NOT NULL DEFAULT 1 CHECK (rev BETWEEN 1 AND 9007199254740991),
    switched_at TIMESTAMPTZ,
    switched_by UUID,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by UUID,
    CONSTRAINT model_api_deployment_mode_name_check CHECK (name = 'current'),
    CONSTRAINT model_api_deployment_mode_mode_check CHECK (mode IN ('legacy', 'tenant'))
);

-- The marker row is initialized explicitly as legacy so every running instance
-- reads an authoritative committed mode. A runtime missing row is treated as
-- closed (fail-closed); it never reopens legacy mode or tenant egress.
INSERT INTO model_api_deployment_mode (name, mode, egress_enabled, scheduling_paused, rev)
VALUES ('current', 'legacy', true, false, 1)
ON CONFLICT (name) DO NOTHING;
