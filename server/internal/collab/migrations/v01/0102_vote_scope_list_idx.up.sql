-- v01 stage gate vote list index by scope and creation order.
CREATE INDEX CONCURRENTLY vote_scope_list_idx
    ON collab.vote (tenant_id, scope_kind, scope_key, created_at ASC, id);
