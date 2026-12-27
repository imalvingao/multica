-- Tenant-aware query extension for T-16q.
--
-- Every query here keeps agent visibility separate from task ownership:
--
--   * Agent visibility is the workspace's own agents plus tenant-scoped agents
--     of the same tenant:
--
--       (a.workspace_id = $1 OR
--        (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
--
--     It matches GetAgentForWorkspace / ListAgentsForWorkspace /
--     ListAllAgentsForWorkspace and only decides which agents may appear.
--     It never grants access to a task.
--
--   * Task ownership is decided by the task itself, in the request workspace
--     only. An explicit execution_namespace must be well formed for this
--     tenant/workspace (and its project, when named, must belong to this
--     workspace); a legacy empty namespace needs an issue or chat session in
--     this workspace. The agent's home workspace never overrides an explicit
--     namespace, and a task with no namespace/issue/chat evidence belongs to
--     no workspace.
--
-- Task, issue, chat-session, project and tenant references are also checked
-- against the request workspace/tenant so inconsistent rows fail closed.
-- All legacy safety predicates (visibility history cleanup, kind, archived_at,
-- 30-day windows, work/mine/parent/project filters) are preserved verbatim.

-- name: ListAgentsForWorkspace :many
-- User agents visible in a workspace: its own agents plus tenant-scoped
-- agents belonging to the same tenant.
SELECT * FROM agent
WHERE (agent.workspace_id = $1 OR (agent.scope_type = 'tenant' AND agent.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND agent.archived_at IS NULL AND agent.kind = 'user'
ORDER BY agent.created_at ASC;

-- name: ListAllAgentsForWorkspace :many
-- ListAgentsForWorkspace including archived agents, for include_archived reads
-- and workspace aggregations.
SELECT * FROM agent
WHERE (agent.workspace_id = $1 OR (agent.scope_type = 'tenant' AND agent.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND agent.kind = 'user'
ORDER BY agent.created_at ASC;

-- name: ListAllAgentsAnyKind :many
-- Every agent row visible in the workspace, including system carriers.
SELECT * FROM agent
WHERE (agent.workspace_id = $1 OR (agent.scope_type = 'tenant' AND agent.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
ORDER BY agent.created_at ASC;

-- name: GetAgentForWorkspace :one
-- Loads a user agent in a workspace, allowing a tenant-scoped agent from
-- another workspace of the same tenant.
SELECT * FROM agent
WHERE agent.id = $1 AND agent.kind = 'user'
  AND (agent.workspace_id = $2 OR (agent.scope_type = 'tenant' AND agent.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $2)));

-- name: GetWorkspaceAgentRunCounts :many
-- Total task runs per agent over the trailing 30 days, including tenant-scoped
-- agents of the workspace's tenant. The history visibility predicate is copied
-- verbatim from GetWorkspaceAgentRunCounts so deferred/cancelled unused
-- fallback runs are excluded.
SELECT
    atq.agent_id,
    COUNT(*)::int AS run_count
FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
JOIN workspace w ON w.id = $1
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = $1
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
  )
  AND NOT (atq.escalation_for_task_id IS NOT NULL AND atq.started_at IS NULL
           AND atq.status IN ('deferred', 'cancelled'))
  AND atq.created_at > now() - INTERVAL '30 days'
GROUP BY atq.agent_id;

-- name: GetWorkspaceAgentActivity30d :many
-- Per-agent daily activity buckets for the last 30 days, including
-- tenant-scoped agents of the workspace's tenant.
SELECT
    atq.agent_id,
    DATE_TRUNC('day', atq.completed_at)::timestamptz AS bucket,
    COUNT(*)::int AS task_count,
    COUNT(*) FILTER (WHERE atq.status = 'failed')::int AS failed_count,
    COUNT(*) FILTER (WHERE atq.status = 'completed')::int AS completed_count,
    COUNT(*) FILTER (WHERE atq.status = 'cancelled')::int AS cancelled_count,
    COALESCE(SUM(EXTRACT(EPOCH FROM (atq.completed_at - atq.started_at)) * 1000)
        FILTER (WHERE atq.completed_at > atq.started_at), 0)::float8 AS duration_ms,
    COUNT(*) FILTER (WHERE atq.completed_at > atq.started_at)::int AS duration_count
FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
JOIN workspace w ON w.id = $1
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = $1
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
  )
  AND atq.completed_at IS NOT NULL
  AND atq.completed_at > now() - INTERVAL '30 days'
GROUP BY atq.agent_id, bucket
ORDER BY atq.agent_id, bucket;

-- name: ListWorkspaceAgentTaskSnapshot :many
-- Active/deferred/outcome task snapshot including tenant-scoped agents of the
-- workspace's tenant. SELECT atq.* is deliberate: the generated row converts to
-- db.AgentTaskQueue at compile time, so a missing task column fails the build.
SELECT atq.* FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
JOIN workspace w ON w.id = $1
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = $1
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
  )
  AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')

UNION ALL

SELECT atq.* FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
JOIN workspace w ON w.id = $1
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = $1
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
  )
  AND atq.status = 'deferred'
  AND atq.context->>'wakeup_id' IS NOT NULL

UNION ALL

-- The per-agent latest outcome is selected AFTER task ownership is restricted
-- to this workspace, so a newer outcome in another workspace can never hide
-- this workspace's latest completed/failed run.
SELECT latest.* FROM agent a
JOIN workspace w ON w.id = $1
JOIN LATERAL (
  SELECT atq.*
  FROM agent_task_queue atq
  WHERE atq.agent_id = a.id
    AND atq.status IN ('completed', 'failed')
    AND (
      (
        atq.execution_namespace <> ''
        AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
        AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
        AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
        AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
        AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
        AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
        AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
        AND (
          split_part(atq.execution_namespace, '/', 3) = 'p:none'
          OR EXISTS (
            SELECT 1 FROM project np
            WHERE np.workspace_id = $1
              AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
          )
        )
      )
      OR (
        atq.execution_namespace = ''
        AND (
          EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
          OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
        )
      )
    )
    AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
    AND (
      atq.project_id IS NULL
      OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
    )
    AND (
      atq.issue_id IS NULL
      OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
    )
    AND (
      atq.chat_session_id IS NULL
      OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
    )
  ORDER BY atq.completed_at DESC NULLS LAST, atq.created_at DESC, atq.id DESC
  LIMIT 1
) latest ON TRUE
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id));

-- name: ListWorkspaceWorkingAgents :many
-- Running user-authored agents, including tenant-scoped agents of the
-- workspace's tenant. Issue-based filters compare against the request
-- workspace ($1), not the agent's home workspace, so a tenant agent working on
-- this workspace's issue matches scope=mine/parent/project filters.
SELECT
  a.id,
  a.name,
  a.avatar_url,
  COUNT(*)::int AS running_task_count,
  COALESCE(
    ARRAY_AGG(DISTINCT atq.issue_id ORDER BY atq.issue_id)
      FILTER (WHERE atq.issue_id IS NOT NULL),
    ARRAY[]::uuid[]
  )::uuid[] AS issue_ids
FROM agent a
JOIN agent_task_queue atq ON atq.agent_id = a.id
JOIN workspace w ON w.id = $1
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = $1
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = $1)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = $1)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = $1)
  )
  AND a.kind = 'user'
  AND a.archived_at IS NULL
  AND atq.status = 'running'
  AND (
    @work_type::text = ''
    OR (@work_type::text = 'chat' AND atq.chat_session_id IS NOT NULL)
    OR (
      @work_type::text = 'autopilot'
      AND atq.chat_session_id IS NULL
      AND atq.autopilot_run_id IS NOT NULL
    )
    OR (
      @work_type::text = 'issue'
      AND atq.chat_session_id IS NULL
      AND atq.autopilot_run_id IS NULL
      AND atq.issue_id IS NOT NULL
    )
  )
  AND (
    @mine_relation::text = ''
    OR EXISTS (
      SELECT 1
      FROM issue i
      WHERE i.id = atq.issue_id
        AND i.workspace_id = $1
        AND (
          (
            @mine_relation::text IN ('assigned', 'any')
            AND i.assignee_type = 'member'
            AND i.assignee_id = @member_id::uuid
          )
          OR (
            @mine_relation::text IN ('created', 'any')
            AND ((i.creator_type = 'member' AND i.creator_id = @member_id::uuid)
                 OR i.requester_user_id = @member_id::uuid)
          )
          OR (
            @mine_relation::text IN ('involved', 'any')
            AND (
              (
                i.assignee_type = 'agent'
                AND EXISTS (
                  SELECT 1
                  FROM agent owned_agent
                  WHERE owned_agent.id = i.assignee_id
                    AND owned_agent.workspace_id = $1
                    AND owned_agent.owner_id = @member_id::uuid
                )
              )
              OR (
                i.assignee_type = 'squad'
                AND EXISTS (
                  SELECT 1
                  FROM squad s
                  JOIN agent leader ON leader.id = s.leader_id
                  WHERE s.id = i.assignee_id
                    AND s.workspace_id = $1
                    AND leader.workspace_id = $1
                    AND leader.owner_id = @member_id::uuid
                )
              )
            )
          )
        )
    )
  )
  AND (
    @parent_issue_id::uuid IS NULL
    OR EXISTS (
      SELECT 1
      FROM issue child
      WHERE child.id = atq.issue_id
        AND child.workspace_id = $1
        AND child.parent_issue_id = @parent_issue_id::uuid
    )
  )
  AND (
    sqlc.narg('project_id')::uuid IS NULL
    OR EXISTS (
      SELECT 1
      FROM issue pi
      WHERE pi.id = atq.issue_id
        AND pi.workspace_id = $1
        AND pi.project_id = sqlc.narg('project_id')::uuid
    )
  )
GROUP BY a.id, a.name, a.avatar_url, a.created_at
ORDER BY a.created_at ASC;

-- name: ListAgentTasksInWorkspace :many
-- Agent run history scoped to the request workspace. The projection matches
-- upstream ListAgentTasks (result is selected as NULL), so the generated row
-- converts to db.AgentTaskQueue at compile time and a new task column cannot be
-- missed. Task ownership uses the same predicate as the workspace aggregates,
-- so an explicit namespace in another workspace cannot be overridden by the
-- agent's home workspace.
SELECT atq.id, atq.agent_id, atq.issue_id, atq.status, atq.priority, atq.dispatched_at, atq.started_at,
       atq.completed_at, NULL::jsonb AS result, atq.error, atq.created_at, atq.context,
       atq.runtime_id, atq.session_id, atq.work_dir, atq.trigger_comment_id, atq.chat_session_id,
       atq.autopilot_run_id, atq.attempt, atq.max_attempts, atq.parent_task_id,
       atq.failure_reason, atq.trigger_summary, atq.force_fresh_session, atq.is_leader_task,
       atq.wait_reason, atq.initiator_user_id, atq.handoff_note, atq.prepare_lease_expires_at,
       atq.squad_id, atq.runtime_mcp_overlay, atq.escalation_for_task_id, atq.fire_at,
       atq.originator_user_id, atq.runtime_connected_apps, atq.coalesced_comment_ids,
       atq.delivered_comment_ids, atq.chat_input_task_id, atq.chat_finalize_deferred_at,
       atq.originator_source, atq.delegated_from_task_id, atq.retry_of_task_id,
       atq.rerun_of_task_id, atq.rule_version_id, atq.trigger_evidence_kind,
       atq.trigger_evidence_ref_id, atq.accountable_user_id, atq.session_rollout_missing,
       atq.retired_session_id, atq.quick_actions_disabled,
       atq.regenerate_quick_actions_for, atq.branch_name, atq.durable_work_dir,
       atq.channel_context_revision, atq.comment_thread_id, atq.cancelled_by_type,
       atq.cancelled_by_id, atq.cancelled_by_name, atq.issue_snapshot, atq.workflow_step,
       atq.usage_squad_id, atq.doc_id, atq.doc_thread_id, atq.doc_comment_id,
       atq.transcript_purged_at, atq.transcript_purged_by, atq.first_dispatched_at,
       atq.tenant_id, atq.project_id, atq.execution_scope, atq.execution_namespace, atq.stopped_reason
FROM agent_task_queue atq
JOIN workspace w ON w.id = @workspace_id
WHERE atq.agent_id = @agent_id
  AND (
    (
      atq.execution_namespace <> ''
      AND split_part(atq.execution_namespace, '/', 1) = 't:' || w.tenant_id::text
      AND split_part(atq.execution_namespace, '/', 2) = 'w:' || w.id::text
      AND split_part(atq.execution_namespace, '/', 3) ~ '^p:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|none)$'
      AND split_part(atq.execution_namespace, '/', 4) ~ '^a:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 5) ~ '^s:(tenant|workspace|project|personal):[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$'
      AND split_part(atq.execution_namespace, '/', 6) ~ '^u:([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|shared)$'
      AND cardinality(string_to_array(atq.execution_namespace, '/')) = 6
      AND (
        split_part(atq.execution_namespace, '/', 3) = 'p:none'
        OR EXISTS (
          SELECT 1 FROM project np
          WHERE np.workspace_id = w.id
            AND split_part(atq.execution_namespace, '/', 3) = 'p:' || np.id::text
        )
      )
    )
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = w.id)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = w.id)
      )
    )
  )
  AND (atq.tenant_id IS NULL OR atq.tenant_id = w.tenant_id)
  AND (
    atq.project_id IS NULL
    OR EXISTS (SELECT 1 FROM project tp WHERE tp.id = atq.project_id AND tp.workspace_id = w.id)
  )
  AND (
    atq.issue_id IS NULL
    OR EXISTS (SELECT 1 FROM issue ti WHERE ti.id = atq.issue_id AND ti.workspace_id = w.id)
  )
  AND (
    atq.chat_session_id IS NULL
    OR EXISTS (SELECT 1 FROM chat_session tc WHERE tc.id = atq.chat_session_id AND tc.workspace_id = w.id)
  )
  -- Apply visibility before LIMIT so hidden fallbacks cannot end a page early.
  -- Keep this predicate in sync with handler.visibleTaskHistory.
  AND NOT (atq.escalation_for_task_id IS NOT NULL AND atq.started_at IS NULL
           AND atq.status IN ('deferred', 'cancelled'))
  AND (atq.created_at, atq.id) < (@before_created_at::timestamptz, @before_id::uuid)
ORDER BY atq.created_at DESC, atq.id DESC
LIMIT @page_limit;
