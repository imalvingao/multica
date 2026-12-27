-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE INDEX CONCURRENTLY policy_lookup_idx
    ON collab.policy (tenant_id, scope_kind, scope_key, action, subject_kind, subject_id);
