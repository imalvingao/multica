-- 991_tenant_execution_scope: tenant/namespace columns for task, session, attachment and plugin data.
ALTER TABLE task_token ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE task_token ADD COLUMN IF NOT EXISTS authz_epoch BIGINT NOT NULL DEFAULT 0;
ALTER TABLE task_token ADD COLUMN IF NOT EXISTS execution_scope JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE task_token ADD COLUMN IF NOT EXISTS execution_namespace TEXT NOT NULL DEFAULT '';
ALTER TABLE task_token ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ;

ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS execution_scope TEXT NOT NULL DEFAULT 'workspace';
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS execution_namespace TEXT NOT NULL DEFAULT '';
ALTER TABLE chat_session ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'private';

ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS project_id UUID;
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS execution_scope TEXT NOT NULL DEFAULT 'workspace';
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS execution_namespace TEXT NOT NULL DEFAULT '';
ALTER TABLE agent_task_queue ADD COLUMN IF NOT EXISTS stopped_reason TEXT;

ALTER TABLE attachment ADD COLUMN IF NOT EXISTS tenant_id UUID;
ALTER TABLE attachment ADD COLUMN IF NOT EXISTS project_id UUID;
ALTER TABLE attachment ADD COLUMN IF NOT EXISTS execution_scope TEXT;
ALTER TABLE attachment ADD COLUMN IF NOT EXISTS execution_namespace TEXT NOT NULL DEFAULT '';

ALTER TABLE plugin_storage ADD COLUMN IF NOT EXISTS execution_namespace TEXT NOT NULL DEFAULT '';
