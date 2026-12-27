-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY release_content_ref_idx
    ON collab.release_content (tenant_id, kind, ref_id);
