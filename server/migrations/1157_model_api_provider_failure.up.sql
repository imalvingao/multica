-- 1157_model_api_provider_failure: persist provider authentication or
-- configuration failures per tenant generation (ARC-MUL-430 3.4.4). A failed
-- generation stays unavailable across instances and restarts without changing
-- the configuration revision; a later explicit configuration change advances
-- the generation and re-enables egress.
ALTER TABLE tenant_model_config
    ADD COLUMN IF NOT EXISTS provider_unavailable_generation BIGINT NOT NULL DEFAULT 0
        CHECK (provider_unavailable_generation BETWEEN 0 AND 9007199254740991);
