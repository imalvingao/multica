-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY event_type_at_idx
    ON collab.event (tenant_id, type, at DESC, id);
