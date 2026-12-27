-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY relation_src_idx
    ON collab.relation (tenant_id, src_kind, src_id, kind);
