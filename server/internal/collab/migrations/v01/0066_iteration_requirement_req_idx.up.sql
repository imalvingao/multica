-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY iteration_requirement_req_idx
    ON collab.iteration_requirement (tenant_id, requirement_id);
