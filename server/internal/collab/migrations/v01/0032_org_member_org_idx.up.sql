-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY org_member_org_idx
    ON collab.org_member (tenant_id, org_id, role, rank, id);
