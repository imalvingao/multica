CREATE UNIQUE INDEX CONCURRENTLY work_link_story_release_unique
    ON collab.work_link (tenant_id, story_id) WHERE release_id IS NOT NULL;
