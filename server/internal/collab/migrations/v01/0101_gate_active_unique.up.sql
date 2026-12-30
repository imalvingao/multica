-- v01 partial unique index: at most one in-flight gate per subject and stage.
CREATE UNIQUE INDEX CONCURRENTLY gate_active_unique
    ON collab.gate (tenant_id, subject_kind, subject_id, stage)
    WHERE status IN ('pending', 'partially_passed');
