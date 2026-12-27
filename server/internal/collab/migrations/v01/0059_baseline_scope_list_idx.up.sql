-- single statement
CREATE INDEX CONCURRENTLY baseline_scope_list_idx
    ON collab.baseline (tenant_id, scope_kind, scope_key, updated_at DESC, id);
