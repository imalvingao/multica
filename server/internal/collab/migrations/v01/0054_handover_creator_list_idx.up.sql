-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY handover_creator_list_idx
    ON collab.handover (tenant_id, created_by, status, updated_at DESC, id);
