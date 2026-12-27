-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY notice_user_unread_idx
    ON collab.notice (tenant_id, user_id, read_at, created_at DESC, id);
