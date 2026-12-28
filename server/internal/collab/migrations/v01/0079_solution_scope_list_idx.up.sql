-- single statement
CREATE INDEX CONCURRENTLY solution_scope_list_idx
    ON collab.solution (tenant_id, scope_kind, scope_key, updated_at DESC, id);
