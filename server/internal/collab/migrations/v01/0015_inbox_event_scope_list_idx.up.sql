-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY inbox_event_scope_list_idx
    ON collab.inbox_event (tenant_id, scope_kind, scope_key, updated_at DESC, id);
