-- v01 stage gate list index by scope and update order.
CREATE INDEX CONCURRENTLY gate_scope_list_idx
    ON collab.gate (tenant_id, scope_kind, scope_key, updated_at DESC, id);
