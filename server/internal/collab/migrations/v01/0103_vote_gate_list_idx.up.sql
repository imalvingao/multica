-- v01 stage gate vote lookup index by gate and creation order.
CREATE INDEX CONCURRENTLY vote_gate_list_idx
    ON collab.vote (tenant_id, gate_id, created_at ASC, id);
