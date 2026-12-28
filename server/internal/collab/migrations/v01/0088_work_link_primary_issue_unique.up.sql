CREATE UNIQUE INDEX CONCURRENTLY work_link_primary_issue_unique
    ON collab.work_link (tenant_id, story_id) WHERE is_primary AND issue_id IS NOT NULL;
