-- 1017_drop_plugin_storage_scope_key_idx down: rebuild the legacy unique index.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS idx_plugin_storage_scope_key
    ON plugin_storage (installation_id, scope_type, scope_id, key);
