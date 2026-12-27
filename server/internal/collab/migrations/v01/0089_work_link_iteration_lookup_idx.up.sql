CREATE INDEX CONCURRENTLY work_link_iteration_lookup_idx
    ON collab.work_link (tenant_id, iteration_id, story_id) WHERE iteration_id IS NOT NULL;
