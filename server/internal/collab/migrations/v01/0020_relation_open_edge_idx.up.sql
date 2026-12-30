-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY relation_open_edge_idx
    ON collab.relation (tenant_id, src_kind, src_id, dst_kind, dst_id, kind) WHERE valid_to IS NULL;
