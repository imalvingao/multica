-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY inbox_event_event_idx
    ON collab.inbox_event (tenant_id, event_id);
