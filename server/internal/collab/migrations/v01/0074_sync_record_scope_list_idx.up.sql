-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY sync_record_scope_list_idx
    ON collab.sync_record (tenant_id, scope_kind, scope_key, updated_at DESC, id);
