-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY recipient_handover_idx
    ON collab.recipient (tenant_id, handover_id, position, id);
