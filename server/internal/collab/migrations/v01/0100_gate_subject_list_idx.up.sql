-- v01 stage gate subject/stage/round lookup index.
CREATE INDEX CONCURRENTLY gate_subject_list_idx
    ON collab.gate (tenant_id, subject_kind, subject_id, stage, round DESC);
