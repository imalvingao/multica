-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY iteration_requirement_scope_list_idx
    ON collab.iteration_requirement (tenant_id, scope_kind, scope_key, updated_at DESC, id);
