-- single statement
CREATE INDEX CONCURRENTLY attachment_requirement_list_idx
    ON collab.attachment (tenant_id, requirement_id, created_at ASC, id);
