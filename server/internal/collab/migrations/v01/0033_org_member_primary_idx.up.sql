-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY org_member_primary_idx
    ON collab.org_member (tenant_id, org_id, role) WHERE is_primary;
