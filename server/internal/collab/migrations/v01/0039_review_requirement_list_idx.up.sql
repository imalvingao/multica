-- single statement
CREATE INDEX CONCURRENTLY review_requirement_list_idx
    ON collab.review (tenant_id, requirement_id, created_at ASC, id);
