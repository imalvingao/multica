-- Single statement: CREATE UNIQUE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY handover_subject_active_idx
    ON collab.handover (tenant_id, subject_kind, subject_id)
    WHERE status IN ('pending', 'partially_accepted');
