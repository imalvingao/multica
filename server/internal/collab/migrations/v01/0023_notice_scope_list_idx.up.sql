-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY notice_scope_list_idx
    ON collab.notice (tenant_id, scope_kind, scope_key, updated_at DESC, id);
