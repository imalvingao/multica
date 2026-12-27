-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY iteration_requirement_uniq
    ON collab.iteration_requirement (tenant_id, iteration_id, requirement_id);
