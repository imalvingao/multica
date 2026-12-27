-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY org_scope_list_idx
    ON collab.org (tenant_id, scope_kind, scope_key, updated_at DESC, id);
