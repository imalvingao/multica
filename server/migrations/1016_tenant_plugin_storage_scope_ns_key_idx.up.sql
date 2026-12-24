-- 1016_tenant_plugin_storage_scope_ns_key_idx: tenant index built concurrently.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_plugin_storage_scope_ns_key
    ON plugin_storage (installation_id, scope_type, scope_id, execution_namespace, key);
