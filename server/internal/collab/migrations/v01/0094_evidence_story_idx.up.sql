CREATE INDEX CONCURRENTLY evidence_story_idx
    ON collab.evidence (tenant_id, story_id, created_at, id);
