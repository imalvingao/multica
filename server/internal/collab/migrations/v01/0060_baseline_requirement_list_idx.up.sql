-- single statement
CREATE INDEX CONCURRENTLY baseline_requirement_list_idx
    ON collab.baseline (tenant_id, requirement_id, created_at ASC, id);
