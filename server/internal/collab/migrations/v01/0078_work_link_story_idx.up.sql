CREATE INDEX CONCURRENTLY work_link_story_idx
    ON collab.work_link (tenant_id, story_id, created_at, id);
