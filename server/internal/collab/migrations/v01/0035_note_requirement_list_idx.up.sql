-- single statement
CREATE INDEX CONCURRENTLY note_requirement_list_idx
    ON collab.note (tenant_id, requirement_id, created_at ASC, id);
