CREATE INDEX CONCURRENTLY work_link_scope_list_idx
    ON collab.work_link (tenant_id, scope_kind, scope_key, updated_at DESC, id);
