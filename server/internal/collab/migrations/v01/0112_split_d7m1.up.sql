-- v01 split_d7m1: split.v1 external executor and step profile bindings.
-- Adds execution type and binding snapshots to batches and attempts, keeps
-- existing rows on the local executor, and stores only the external LLM
-- switch, monotonic generation and a non-secret configuration digest in a
-- single shared row. External attempts require a unique call id and never
-- carry task/run links. No foreign keys or cascades: batch/scope references
-- remain validated by the transactional write entry and existing triggers.
ALTER TABLE collab.split_batch
    ADD COLUMN executor TEXT NOT NULL DEFAULT 'local',
    ADD COLUMN generation BIGINT NOT NULL DEFAULT 0,
    ADD CONSTRAINT split_batch_executor_check CHECK (executor IN ('local', 'external')),
    ADD CONSTRAINT split_batch_generation_check CHECK (
        (executor = 'local' AND generation = 0)
        OR (executor = 'external' AND generation >= 1)
    );

ALTER TABLE collab.split_attempt
    ADD COLUMN executor TEXT NOT NULL DEFAULT 'local',
    ADD COLUMN profile_id TEXT,
    ADD COLUMN generation BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN model TEXT NOT NULL DEFAULT '',
    ADD COLUMN template_digest TEXT NOT NULL DEFAULT '',
    ADD COLUMN policy_rev BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN call_id UUID,
    ADD CONSTRAINT split_attempt_executor_check CHECK (executor IN ('local', 'external')),
    ADD CONSTRAINT split_attempt_binding_check CHECK (
        (
            executor = 'local'
            AND profile_id IS NULL
            AND generation = 0
            AND model = ''
            AND template_digest = ''
            AND policy_rev = 0
            AND call_id IS NULL
        )
        OR (
            executor = 'external'
            AND profile_id IS NOT NULL
            AND btrim(profile_id) <> ''
            AND char_length(profile_id) <= 128
            AND generation >= 1
            AND btrim(model) <> ''
            AND char_length(model) <= 128
            AND btrim(template_digest) <> ''
            AND char_length(template_digest) <= 128
            AND policy_rev >= 1
            AND call_id IS NOT NULL
            AND task_id IS NULL
            AND run_id IS NULL
        )
    ),
    ADD CONSTRAINT split_attempt_call_id_unique UNIQUE (call_id);

CREATE TABLE collab.split_llm_config (
    name TEXT NOT NULL,
    enabled BOOLEAN NOT NULL DEFAULT false,
    generation BIGINT NOT NULL DEFAULT 0,
    digest TEXT NOT NULL DEFAULT '',
    rev BIGINT NOT NULL DEFAULT 1,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT split_llm_config_pkey PRIMARY KEY (name),
    CONSTRAINT split_llm_config_name_check CHECK (name = 'current'),
    CONSTRAINT split_llm_config_rev_check CHECK (rev >= 1),
    CONSTRAINT split_llm_config_generation_check CHECK (
        (enabled = false AND generation >= 0)
        OR (enabled = true AND generation >= 1 AND btrim(digest) <> '')
    ),
    CONSTRAINT split_llm_config_digest_check CHECK (char_length(digest) <= 128)
);

INSERT INTO collab.split_llm_config (name, enabled, generation, digest, rev)
VALUES ('current', false, 0, '', 1);
