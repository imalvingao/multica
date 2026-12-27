# Tenant Query and Task Scope Adapter (T-16q)

This document describes the tenant-aware query extension layer added for
T-16q: the extension package layout, the query mapping to the legacy workspace
queries, the workspace task-scope predicate, the HTTP fields added for fork task
columns, and the verification steps. It matches the implementation in
`server/internal/tenantquery`, `server/internal/handler/tenant_query.go`, and
the handler hooks in `server/internal/handler/{agent.go,agent_access.go,handler.go}`.

It is based on REQ-MUL-002 v1.0 and ARCH-MUL-002 v1.0 §3.1/§3.2 (P2-TECH-04,
T-16q, T-16-C01). No upstream query files, table structures, or historical
migrations were modified by this task.

## 1. Extension layout

Tenant-aware SQL lives only in `server/internal/tenantquery/queries.sql` and is
generated into `server/internal/tenantquery/tenantdb` by `sqlc.yaml` (pgx/v5,
same generator settings as the main query package). Generated files must be
recreated from the SQL source with `make sqlc` (or
`go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1 generate` from `server/`);
do not hand-edit `tenantdb`.

| Extension query | Legacy counterpart | Difference |
| --- | --- | --- |
| `ListAgentsForWorkspace` | `agent.sql` | Same query; runtime path now reads from the extension. |
| `ListAllAgentsForWorkspace` | `agent.sql` | Same query; used by list (`include_archived`) and `accessibleAgentIDs`. |
| `ListAllAgentsAnyKind` | `agent.sql` | Tenant-aware; used by `restrictedAgentIDs`. |
| `GetAgentForWorkspace` | `agent.sql` | Same query; used by `loadAgentForUserWithTenant`. |
| `GetWorkspaceAgentRunCounts` | `agent.sql` | Agent predicate widened from home workspace to tenant; task rows scoped to the request workspace. |
| `GetWorkspaceAgentActivity30d` | `agent.sql` | Same widening and task scope. |
| `ListWorkspaceAgentTaskSnapshot` | `agent.sql` | Same widening and task scope; `SELECT atq.*` / `latest.*` keeps all columns. |
| `ListWorkspaceWorkingAgents` | `agent.sql` | Same widening and task scope; issue/mine/parent/project predicates compare against the request workspace (`$1`) instead of the agent's home workspace. |

Handlers use the extension queries when `Handler.DB` is available. Handlers
constructed with only `*db.Queries` (light unit tests) fall back to the legacy
queries. Authorization, redaction, hydration, and response shaping stay in the
handlers and are shared by both paths.

## 2. Agent predicate and task scope

The widened agent predicate is identical in every extension query:

```sql
(a.workspace_id = $1 OR
 (a.scope_type = 'tenant' AND
  a.tenant_id = (SELECT w.tenant_id FROM workspace w WHERE w.id = $1)))
```

It matches the visible-agent set used by `ListAgents` and `GetAgent`, so the
workspace aggregates can only return agents the viewer can list and open
(after the existing `accessibleAgentIDs`/`restrictedAgentIDs` filters).

Task rows for tenant agents are scoped to the request workspace so a workspace
does not receive another workspace's task data. Every aggregate query keeps:

```sql
AND (
  a.workspace_id = $1
  OR atq.execution_namespace LIKE '%/w:' || $1::text || '/%'
  OR (
    atq.execution_namespace = ''
    AND (
      EXISTS (SELECT 1 FROM issue ws_issue
              WHERE ws_issue.id = atq.issue_id AND ws_issue.workspace_id = $1)
      OR EXISTS (SELECT 1 FROM chat_session ws_chat
                 WHERE ws_chat.id = atq.chat_session_id AND ws_chat.workspace_id = $1)
    )
  )
)
```

Home-workspace agents keep their full task history (the `a.workspace_id = $1`
branch), including legacy rows created before execution namespaces existed.
Existing predicates are preserved verbatim: the visible-history cleanup
(`NOT (escalation_for_task_id IS NOT NULL AND started_at IS NULL AND status IN
('deferred','cancelled'))`), the 30-day windows, `kind = 'user'`,
`archived_at IS NULL`, and all working-agent work/mine/parent/project filters.
Agent run history (`ListAgentTasks`) remains bound to the agent's home
workspace.

## 3. Task columns and API fields

- `ListWorkspaceAgentTaskSnapshot` selects `atq.*` (and `latest.*`); the
  generated row converts directly to `db.AgentTaskQueue`. A missing task column
  fails compilation in `convertTenantTaskQueueRows`.
- The legacy `ListAgentTasks` projection is unchanged and already names the
  fork columns; the handler conversion to `db.AgentTaskQueue` remains a
  compile-time completeness check.
- `taskToResponse` now carries the fork columns on `AgentTaskResponse`:
  `tenant_id`, `project_id`, `execution_namespace`, and `stopped_reason`
  (all `omitempty`; no existing fields changed). This applies to run history,
  the task snapshot, and other task-response surfaces.

## 4. Dashboard rollups

`task_usage.sql` dashboard rollups are not part of the T-16q §3.1 anchor row.
They continue to aggregate per-agent usage from the agent's home workspace and
fold restricted agents through `restrictedAgentIDs` (now tenant-aware). A
cross-workspace tenant-agent usage split for dashboard rollups is left for the
joint regression slice (T-16u) / follow-up if required.

## 5. Verification

Unit test (no database):

```bash
cd server
go test ./internal/handler -run TestTaskToResponseCarriesForkScopeColumns -count=1
```

Integration / replay comparison test (requires the migrated test database):

```bash
cd server
DATABASE_URL='<disposable migrated postgres DSN>' \
  go test ./internal/handler -run \
  'TestTenantQueryScopeConsistencyAndTaskColumns|TestTaskToResponseCarriesForkScopeColumns' -count=1 -v
```

`TestTenantQueryScopeConsistencyAndTaskColumns` seeds two workspaces of one
tenant plus a tenant-scoped agent, a home-workspace agent, and tasks whose
execution namespaces bind them to each workspace, then checks:

1. **Replay parity in the home workspace**: legacy vs extension returns the
   same agent ID sets, run-count per-agent totals, snapshot task IDs, and
   working-agent rows/counts.
2. **Sibling workspace scope**: the extension returns the tenant agent only,
   counts only tasks bound to that workspace, and excludes home-workspace-only
   agents and tasks.
3. **HTTP authorization set consistency**: `ListAgents`, `GetAgent`,
   `GetWorkspaceAgentRunCounts`, `GetWorkspaceAgentActivity30d`,
   `ListWorkspaceAgentTaskSnapshot`, and `ListWorkspaceWorkingAgents` agree for
   a same-tenant member, with fork task columns present in responses.
4. **Home run history columns**: `ListAgentTasks` returns `tenant_id`,
   `execution_namespace`, `project_id`, and `stopped_reason` (revocation
   cancellation).
5. **Revocation**: after removing the viewer's tenant membership, the tenant
   agent disappears from list and aggregate responses.

Related regressions run before delivery: `TestTenantScopedAgentSharedAcrossTenantWorkspaces`,
`TestTenantRectification*`, `TestWorkingAgentsReadFromReplica`,
`TestAgentTaskSnapshotDoesNotServePurgedOutputFromLaggingReplica`,
`TestListWorkspaceAgentTaskSnapshot*`, `TestListWorkspaceWorkingAgents*`,
`TestAgentActivity*`, and `TestAgentTaskPagination*`.

## 6. Known limitations

- The extension package uses its own generated types; conversion to
  `db.Agent`/`db.AgentTaskQueue` is by value and compile-checked.
- `ListWorkspaceWorkingAgents` still uses the read replica when configured via
  `dbreader.ReadRaw`; the primary fallback happens on replica failure, as
  before.
- A tenant agent task with an empty execution namespace and no issue or chat
  session (for example an unclaimed quick-create run from another workspace)
  cannot be attributed to a workspace and is omitted from sibling-workspace
  aggregates until claimed.
- Existing D-07 tenant-aware queries remain in `pkg/db/queries/agent.sql` as
  the fallback path for handlers without a direct DB handle; runtime handlers
  read the extension copies.
