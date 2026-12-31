-- 1154_workspace_tenant_id_id_key: tenant-scoped workspace reference key for
-- workspace_model_choice. A unique index is built concurrently on its own.
CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_workspace_tenant_id_id
    ON workspace (tenant_id, id);
