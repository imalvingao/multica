CREATE INDEX CONCURRENTLY evidence_run_lookup_idx
    ON collab.evidence (tenant_id, run_id, story_id) WHERE run_id IS NOT NULL;
