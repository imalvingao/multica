-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY release_content_uniq
    ON collab.release_content (tenant_id, release_id, kind, ref_id);
