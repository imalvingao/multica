-- single statement
CREATE INDEX CONCURRENTLY requirement_scope_list_idx
    ON collab.requirement (tenant_id, scope_kind, scope_key, updated_at DESC, id);
