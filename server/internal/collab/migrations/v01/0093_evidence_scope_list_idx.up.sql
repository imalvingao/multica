CREATE INDEX CONCURRENTLY evidence_scope_list_idx
    ON collab.evidence (tenant_id, scope_kind, scope_key, updated_at DESC, id);
