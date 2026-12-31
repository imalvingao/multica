-- 1155_model_api_probe_result: persist the safe outcome of an idempotent
-- tenant model API connectivity probe on its model_command row so an
-- idempotency replay returns the original safe result without re-sending
-- (ARC-MUL-430 3.2 POST T/test). Only non-sensitive outcome facts are stored;
-- credentials, credential references, request bodies and raw provider
-- responses are never written here.
ALTER TABLE model_command
    ADD COLUMN IF NOT EXISTS result_payload JSONB;
