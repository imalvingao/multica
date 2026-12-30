-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY release_content_release_idx
    ON collab.release_content (tenant_id, release_id, position, id);
