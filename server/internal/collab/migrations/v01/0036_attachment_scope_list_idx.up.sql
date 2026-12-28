-- single statement
CREATE INDEX CONCURRENTLY attachment_scope_list_idx
    ON collab.attachment (tenant_id, scope_kind, scope_key, created_at DESC, id);
