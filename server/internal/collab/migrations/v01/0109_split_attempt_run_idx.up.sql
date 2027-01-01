-- v01 split_01 agent attempt lookup index by run.
CREATE INDEX CONCURRENTLY split_attempt_run_idx
    ON collab.split_attempt (run_id);
