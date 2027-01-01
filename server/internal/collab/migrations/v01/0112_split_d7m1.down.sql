-- Refuse to roll back while external split records exist or the external LLM
-- switch is enabled: shutting down, cancelling and verifying terminal state is
-- an operational prerequisite, not something a migration may discard.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM collab.split_batch WHERE executor = 'external')
       OR EXISTS (SELECT 1 FROM collab.split_attempt WHERE executor = 'external')
       OR EXISTS (SELECT 1 FROM collab.split_llm_config WHERE enabled) THEN
        RAISE EXCEPTION 'cannot roll back split_d7m1 while external split records or an enabled split_llm_config exist'
            USING ERRCODE = '23514';
    END IF;
END
$$;

DROP TABLE collab.split_llm_config;

ALTER TABLE collab.split_attempt
    DROP CONSTRAINT split_attempt_call_id_unique,
    DROP CONSTRAINT split_attempt_binding_check,
    DROP CONSTRAINT split_attempt_executor_check,
    DROP COLUMN call_id,
    DROP COLUMN policy_rev,
    DROP COLUMN template_digest,
    DROP COLUMN model,
    DROP COLUMN generation,
    DROP COLUMN profile_id,
    DROP COLUMN executor;

ALTER TABLE collab.split_batch
    DROP CONSTRAINT split_batch_generation_check,
    DROP CONSTRAINT split_batch_executor_check,
    DROP COLUMN generation,
    DROP COLUMN executor;
