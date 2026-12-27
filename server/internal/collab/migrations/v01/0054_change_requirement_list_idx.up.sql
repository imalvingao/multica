-- single statement
CREATE INDEX CONCURRENTLY change_requirement_list_idx
    ON collab.change_req (tenant_id, requirement_id, created_at ASC, id);
