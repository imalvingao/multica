-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY event_at_idx
    ON collab.event (tenant_id, at DESC, id);
