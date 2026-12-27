-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY org_member_scope_list_idx
    ON collab.org_member (tenant_id, scope_kind, scope_key, updated_at DESC, id);
