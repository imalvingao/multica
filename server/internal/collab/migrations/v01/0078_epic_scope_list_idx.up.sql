-- single statement
CREATE INDEX CONCURRENTLY epic_scope_list_idx
    ON collab.epic (tenant_id, scope_kind, scope_key, updated_at DESC, id);
