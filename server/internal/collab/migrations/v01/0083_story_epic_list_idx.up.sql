-- single statement
CREATE INDEX CONCURRENTLY story_epic_list_idx
    ON collab.story (tenant_id, epic_id, updated_at DESC, id);
