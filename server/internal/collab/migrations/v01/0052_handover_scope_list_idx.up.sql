-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY handover_scope_list_idx
    ON collab.handover (tenant_id, scope_kind, scope_key, status, updated_at DESC, id);
