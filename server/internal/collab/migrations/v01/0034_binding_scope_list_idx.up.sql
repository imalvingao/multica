-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY binding_scope_list_idx
    ON collab.binding (tenant_id, scope_kind, scope_key, updated_at DESC, id);
