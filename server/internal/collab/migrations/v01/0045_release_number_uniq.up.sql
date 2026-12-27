-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY release_number_uniq
    ON collab.release (tenant_id, number);
