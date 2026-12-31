-- 1156_model_api_shared_rate_limit: shared per-tenant, per-minute model API
-- request quota (ARC-MUL-430 3.2 and 3.4). Probes and future outbound
-- inference calls reserve atomically from the same tenant window, so both
-- directions consume and observe the same budget across server instances.
CREATE TABLE IF NOT EXISTS model_api_rate_limit_window (
    tenant_id UUID NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    total_used BIGINT NOT NULL DEFAULT 0
        CHECK (total_used BETWEEN 0 AND 9007199254740991),
    probe_used BIGINT NOT NULL DEFAULT 0
        CHECK (probe_used BETWEEN 0 AND 9007199254740991),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, window_start),
    CONSTRAINT model_api_rate_limit_window_probe_le_total CHECK (probe_used <= total_used)
);
