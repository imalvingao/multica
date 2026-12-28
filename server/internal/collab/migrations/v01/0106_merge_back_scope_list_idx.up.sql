CREATE INDEX CONCURRENTLY merge_back_scope_list_idx
    ON collab.merge_back (tenant_id, scope_kind, scope_key, updated_at DESC, id);
