-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY import_map_scope_list_idx
    ON collab.import_map (tenant_id, scope_kind, scope_key, updated_at DESC, id);
