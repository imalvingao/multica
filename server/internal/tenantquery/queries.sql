-- Tenant-aware query extension for T-16q.
--
-- Every query here mirrors its upstream/legacy counterpart in
-- pkg/db/queries/agent.sql, but widens the agent population from the
-- agent's home workspace to the workspace's tenant:
--
--   (a.workspace_id = $1 OR
--    (a.scope_type = 'tenant' AND
--     a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
--
-- The predicate matches GetAgentForWorkspace / ListAgentsForWorkspace /
-- ListAllAgentsForWorkspace, so the agent set returned by workspace
-- aggregations is the same set the Agents list and detail endpoints authorize.
-- All existing safety predicates (visibility history cleanup, kind,
-- archived_at, work/mine/parent/project filters) are preserved verbatim.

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
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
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
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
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
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND atq.status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')

UNION ALL

SELECT atq.* FROM agent_task_queue atq
JOIN agent a ON a.id = atq.agent_id
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  )
  AND atq.status = 'deferred'
  AND atq.context->>'wakeup_id' IS NOT NULL

UNION ALL

SELECT latest.* FROM agent a
JOIN LATERAL (
  SELECT atq.*
  FROM agent_task_queue atq
  WHERE atq.agent_id = a.id
    AND atq.status IN ('completed', 'failed')
  ORDER BY atq.completed_at DESC NULLS LAST, atq.created_at DESC, atq.id DESC
  LIMIT 1
) latest ON TRUE
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR latest.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      latest.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = latest.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = latest.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
  );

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
WHERE (a.workspace_id = $1 OR (a.scope_type = 'tenant' AND a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
  AND (
    a.workspace_id = $1
    OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
    OR (
      atq.execution_namespace = ''
      AND (
        EXISTS (SELECT 1 FROM issue ws_issue WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
        OR EXISTS (SELECT 1 FROM chat_session ws_chat WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
      )
    )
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
