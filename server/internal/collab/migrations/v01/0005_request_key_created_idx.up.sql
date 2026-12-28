-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY request_key_created_idx
    ON collab.request_key (tenant_id, created_at DESC, id);
