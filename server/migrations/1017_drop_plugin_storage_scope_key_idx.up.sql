-- 1017_drop_plugin_storage_scope_key_idx: drop superseded workspace-only unique index.
DROP INDEX CONCURRENTLY IF EXISTS idx_plugin_storage_scope_key;
