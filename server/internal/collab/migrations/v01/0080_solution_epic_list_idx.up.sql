-- single statement
CREATE INDEX CONCURRENTLY solution_epic_list_idx
    ON collab.solution (tenant_id, epic_id, type, created_at DESC, id);
