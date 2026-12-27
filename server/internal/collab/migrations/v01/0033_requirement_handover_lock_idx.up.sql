-- single statement
CREATE INDEX CONCURRENTLY requirement_handover_lock_idx
    ON collab.requirement (tenant_id, handover_lock_id)
    WHERE handover_lock_id IS NOT NULL;
