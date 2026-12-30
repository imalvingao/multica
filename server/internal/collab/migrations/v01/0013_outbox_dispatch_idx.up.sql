-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY outbox_dispatch_idx
    ON collab.outbox (tenant_id, status, next_at, id);
