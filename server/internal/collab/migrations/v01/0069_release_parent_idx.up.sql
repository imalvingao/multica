-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY release_parent_idx
    ON collab.release (tenant_id, parent_id);
