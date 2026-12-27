CREATE UNIQUE INDEX CONCURRENTLY work_link_story_iteration_unique
    ON collab.work_link (tenant_id, story_id) WHERE iteration_id IS NOT NULL;
