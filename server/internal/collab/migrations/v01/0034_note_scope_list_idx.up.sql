-- single statement
CREATE INDEX CONCURRENTLY note_scope_list_idx
    ON collab.note (tenant_id, scope_kind, scope_key, created_at DESC, id);
