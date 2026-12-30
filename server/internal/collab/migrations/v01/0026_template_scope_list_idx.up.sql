-- single statement
CREATE INDEX CONCURRENTLY template_scope_list_idx
    ON collab.template (tenant_id, scope_kind, scope_key, state, updated_at DESC, id);
