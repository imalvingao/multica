-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY outbox_lease_idx
    ON collab.outbox (tenant_id, lease) WHERE lease IS NOT NULL;
