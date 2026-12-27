-- single statement
CREATE UNIQUE INDEX CONCURRENTLY solution_active_unique
    ON collab.solution (tenant_id, epic_id, type)
    WHERE active AND archived_at IS NULL;
