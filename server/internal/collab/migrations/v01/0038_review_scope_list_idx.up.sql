-- single statement
CREATE INDEX CONCURRENTLY review_scope_list_idx
    ON collab.review (tenant_id, scope_kind, scope_key, created_at DESC, id);
