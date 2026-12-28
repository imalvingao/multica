CREATE INDEX CONCURRENTLY work_link_release_lookup_idx
    ON collab.work_link (tenant_id, release_id, story_id) WHERE release_id IS NOT NULL;
