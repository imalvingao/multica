-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY relation_dst_idx
    ON collab.relation (tenant_id, dst_kind, dst_id, kind);
