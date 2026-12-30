CREATE INDEX CONCURRENTLY work_link_issue_lookup_idx
    ON collab.work_link (tenant_id, issue_id, story_id) WHERE issue_id IS NOT NULL;
