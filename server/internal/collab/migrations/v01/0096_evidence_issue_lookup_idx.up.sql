CREATE INDEX CONCURRENTLY evidence_issue_lookup_idx
    ON collab.evidence (tenant_id, issue_id, story_id) WHERE issue_id IS NOT NULL;
