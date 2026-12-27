-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY outbox_scope_list_idx
    ON collab.outbox (tenant_id, scope_kind, scope_key, updated_at DESC, id);
