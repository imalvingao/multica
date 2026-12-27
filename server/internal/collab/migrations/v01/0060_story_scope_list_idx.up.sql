-- single statement
CREATE INDEX CONCURRENTLY story_scope_list_idx
    ON collab.story (tenant_id, scope_kind, scope_key, updated_at DESC, id);
