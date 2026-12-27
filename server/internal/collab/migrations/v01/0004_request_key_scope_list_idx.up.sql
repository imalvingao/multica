-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY request_key_scope_list_idx
    ON collab.request_key (tenant_id, scope_kind, scope_key, updated_at DESC, id);
