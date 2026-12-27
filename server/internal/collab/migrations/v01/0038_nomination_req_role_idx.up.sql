-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY nomination_req_role_idx
    ON collab.nomination (tenant_id, req_id, role, state, position, created_at, id);
