-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY release_scope_list_idx
    ON collab.release (tenant_id, scope_kind, scope_key, state, updated_at DESC, id);
