-- Refuse destructive downgrade while tenant mode is active or tenant model
-- configuration data exists. Rollback keeps the data and the tenant-mode
-- fence; dropping the marker is only allowed on an empty deployment.
DO $$
BEGIN
    IF to_regclass('model_api_deployment_mode') IS NOT NULL
        AND EXISTS (SELECT 1 FROM model_api_deployment_mode WHERE mode = 'tenant') THEN
        RAISE EXCEPTION 'refusing destructive downgrade: tenant model API mode is active'
            USING ERRCODE = '55000';
    END IF;
    IF to_regclass('tenant_model_config') IS NOT NULL
        AND EXISTS (SELECT 1 FROM tenant_model_config) THEN
        RAISE EXCEPTION 'refusing destructive downgrade: tenant model configuration data exists'
            USING ERRCODE = '55000';
    END IF;
END;
$$;
DROP TABLE IF EXISTS model_api_deployment_mode;
