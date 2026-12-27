-- Single statement: CREATE INDEX CONCURRENTLY cannot run inside a transaction.
CREATE UNIQUE INDEX CONCURRENTLY binding_active_scope_role_idx
    ON collab.binding (tenant_id, scope_kind, scope_key, role) WHERE state = 'active';
