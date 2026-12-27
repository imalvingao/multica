-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY release_content_scope_list_idx
    ON collab.release_content (tenant_id, scope_kind, scope_key, updated_at DESC, id);
