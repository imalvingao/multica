-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY iteration_scope_list_idx
    ON collab.iteration (tenant_id, scope_kind, scope_key, state, updated_at DESC, id);
