-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY execution_release_projection_scope_list_idx
    ON collab.execution_release_projection (tenant_id, scope_kind, scope_key, updated_at DESC, id);
