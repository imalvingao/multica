-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY binding_org_idx
    ON collab.binding (tenant_id, org_id, state);
