-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY nomination_scope_list_idx
    ON collab.nomination (tenant_id, scope_kind, scope_key, updated_at DESC, id);
