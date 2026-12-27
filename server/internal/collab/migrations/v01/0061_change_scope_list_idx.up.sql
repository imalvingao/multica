-- single statement
CREATE INDEX CONCURRENTLY change_scope_list_idx
    ON collab.change_req (tenant_id, scope_kind, scope_key, updated_at DESC, id);
