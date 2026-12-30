-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY handover_subject_list_idx
    ON collab.handover (tenant_id, subject_kind, subject_id, updated_at DESC, id);
