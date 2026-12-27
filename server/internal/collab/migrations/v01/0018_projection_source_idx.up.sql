-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY projection_source_idx
    ON collab.projection (tenant_id, source, updated_at DESC, id);
