# Tenant Query and Task Scope Adapter (T-16q)

This document describes the tenant-aware query extension layer added for
T-16q: the extension package layout, the query mapping to the legacy workspace
queries, the task-ownership predicate, the mode gating and preflight checks,
the HTTP fields added for fork task columns, and the verification steps. It
matches the implementation in `server/internal/tenantquery`,
`server/internal/handler/tenant_query.go`, and the handler hooks in
`server/internal/handler/{agent.go,agent_access.go,handler.go}`.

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
| `ListAgentsForWorkspace` | `agent.sql` | Same query; runtime path reads from the extension. |
| `ListAllAgentsForWorkspace` | `agent.sql` | Same query; used by list (`include_archived`) and `accessibleAgentIDs`. |
| `ListAllAgentsAnyKind` | `agent.sql` | Tenant-aware; used by `restrictedAgentIDs`. |
| `GetAgentForWorkspace` | `agent.sql` | Same query; used by `loadAgentForUserWithTenant`. |
| `GetWorkspaceAgentRunCounts` | `agent.sql` | Agent visibility widened to tenant-scoped agents; tasks selected by the strict workspace ownership predicate below. |
| `GetWorkspaceAgentActivity30d` | `agent.sql` | Same agent visibility and strict task ownership. |
| `ListWorkspaceAgentTaskSnapshot` | `agent.sql` | Same agent visibility and strict task ownership; the latest completed/failed outcome is filtered before `ORDER BY ... LIMIT 1`; `SELECT atq.*` / `latest.*` keeps all columns. |
| `ListWorkspaceWorkingAgents` | `agent.sql` | Same agent visibility and strict task ownership; issue/mine/parent/project predicates compare against the request workspace (`$1`). |
| `ListAgentTasksInWorkspace` | `ListAgentTasks` | New strict workspace-scoped history query with the same full column projection and cursor semantics. |

## 2. Mode gating and fail-closed behavior

`tenantQueries()` returns the extension handle when `Handler.DB` is set in
`dual`/`tenant` mode. In `legacy` mode (or when tenant checks are disabled) it
returns nil and the handler uses the upstream queries, preserving the legacy
behavior. If tenant checks are enabled and `Handler.DB` is nil, the query
helpers return an error and the request fails with 500 instead of silently
falling back to the legacy agent-only queries. There is no fallback path in a
real tenant request that could bypass task isolation.

Before running a workspace aggregate or working-agent query in `dual`/`tenant`
mode, `preflightWorkspaceAgentAggregate` validates the effective viewer
(`agentReadViewerForRequest`), resolves the request workspace's hidden projects
(`requestHiddenProjects`), and computes the accessible agent set
(`accessibleAgentIDsForViewer`). Invalid or unauthenticated viewers get 403,
hidden-project lookup errors are propagated, and access-resolution failures
return 500 before any workspace-wide task query executes. `ListAgentTasks`
explicitly checks workspace membership (`workspaceMember`) and hidden projects
(`requestHiddenProjects`) before reading history.

## 3. Agent visibility versus task ownership

The two concerns are independent in every extension query.

**Agent visibility** decides which agents may be listed or aggregated:

```sql
(a.workspace_id = $1 OR
 (a.scope_type = 'tenant' AND a.tenant_id = w.tenant_id))
```

It matches `ListAgents`, `GetAgent`, and the agent loaders and never grants
access to a task. Run history (`ListAgentTasks`) remains bound to the agent's
home workspace (`loadAgentForUser`), so a sibling-workspace member cannot enter
another workspace's agent history.

**Task ownership** decides whether a task row belongs to the request workspace.
It is identical in run counts, activity, snapshot active/deferred/outcome
branches, working agents, and `ListAgentTasksInWorkspace`:

- An explicit `execution_namespace` must be well formed for this tenant and
  workspace: `t:<tenant>/w:<workspace>/p:<uuid|none>/a:<agent>/s:<scope>:<id>/u:<uuid|shared>`
  with exactly six segments (`cardinality(string_to_array(namespace, '/')) = 6`).
  Every UUID segment must use canonical 8-4-4-4-12 grouping; trailing slashes,
  empty seventh segments followed by content, missing segments, and malformed
  UUIDs are rejected. The tenant and workspace segments must equal the request
  tenant and workspace; when the project segment names a project, that project
  must belong to the request workspace. The agent's home workspace does not
  override the namespace.
- An empty `execution_namespace` requires an issue or chat session belonging
  to the request workspace. A task with no namespace, issue, or chat evidence
  belongs to no workspace, including the agent's home workspace.
- The row's `tenant_id`, `project_id`, `issue_id`, and `chat_session_id` are
  also checked against the request tenant/workspace so inconsistent references
  fail closed.

The legacy predicates are preserved verbatim: visible-history cleanup
(`NOT (escalation_for_task_id IS NOT NULL AND started_at IS NULL AND status IN
('deferred','cancelled'))`), `kind = 'user'`, `archived_at IS NULL`, the
30-day windows, and all working-agent work/mine/parent/project filters.

In `ListWorkspaceAgentTaskSnapshot`, the completed/failed outcome is selected
inside a `LATERAL` subquery whose ownership predicate is applied before
`ORDER BY atq.completed_at DESC NULLS LAST, atq.created_at DESC, atq.id DESC
LIMIT 1`. A newer outcome in another workspace therefore cannot displace this
workspace's latest outcome.

## 4. Task columns and API fields

- `ListWorkspaceAgentTaskSnapshot` selects `atq.*` (and `latest.*`); the
  generated row converts directly to `db.AgentTaskQueue`. A missing task column
  fails compilation in `convertTenantTaskQueueRows`.
- `ListAgentTasksInWorkspace` names every fork column in its projection;
  `null::jsonb` for `result` matches upstream `ListAgentTasks`, and the handler
  converts the generated row to `db.AgentTaskQueue` by value so a new column
  cannot silently go missing.
- `taskToResponse` now carries the fork columns on `AgentTaskResponse`:
  `tenant_id`, `project_id`, `execution_namespace`, and `stopped_reason`
  (all `omitempty`; no existing fields changed). This applies to run history,
  the task snapshot, and other task-response surfaces.

## 5. Dashboard rollups

`task_usage.sql` dashboard rollups are not part of the T-16q §3.1 anchor row.
They continue to aggregate per-agent usage from the agent's home workspace and
fold restricted agents through `restrictedAgentIDs` (now tenant-aware). A
cross-workspace tenant-agent usage split for dashboard rollups is left for the
joint regression slice (T-16u) / follow-up if required. If a dashboard value is
returned from a T-16q endpoint, it is computed from the ownership-scoped task
set above.

## 6. Legacy/extension differences

The extension intentionally closes cross-workspace leaks in the legacy
queries. The tests assert and log these differences explicitly:

- **Run counts/activity/snapshot/working, home workspace**: legacy selects all
  tasks of the home-workspace agent across workspaces; the extension returns
  only tasks owned by the request workspace. A task explicitly namespaced to a
  sibling workspace is excluded from the home workspace and appears only in the
  sibling workspace.
- **Run counts/activity/snapshot/working, sibling workspace**: legacy returns
  no tenant agent or tasks (home-workspace-only); the extension returns the
  tenant agent and only tasks owned by that sibling workspace.
- **Snapshot outcome**: legacy picks the globally latest outcome before any
  workspace filter; the extension picks the latest outcome owned by the request
  workspace.
- **History**: legacy `ListAgentTasks` is agent-only and returns all
  workspaces' tasks (and the same result from any workspace entry); the
  extension `ListAgentTasksInWorkspace` returns only tasks owned by the request
  workspace. The HTTP handler keeps the home-workspace entry check, so a
  sibling member receives 404 and the home member sees the workspace-scoped
  list.
- **Tasks without namespace/issue/chat evidence**: legacy includes them in the
  home workspace; the extension excludes them everywhere until reliable
  ownership evidence exists.

## 7. Verification

Unit test (no database):

```bash
cd server
go test ./internal/handler -run TestTaskToResponseCarriesForkScopeColumns -count=1
```

Integration / isolation tests (require a disposable migrated PostgreSQL):

```bash
cd server
DATABASE_URL='<disposable migrated postgres DSN>' \
  go test ./internal/handler -run \
  'TestTenantQueryScopeIsolationAndTaskColumns|TestTenantQuerySnapshotOutcomeIsolationInterleaved|TestTenantQueryTaskOwnershipEvidenceAndMismatchFailClosed|TestTenantQueryNamespaceSyntaxRules|TestTenantQueryPrivateProjectAggregateAccess|TestTenantQueryModeFailClosedAndPreflightOrdering|TestTenantTaskTokenRealBindingAndRevocation|TestTaskToResponseCarriesForkScopeColumns' \
  -count=1 -v
```

Coverage:

1. **Bidirectional isolation and old/new differences
   (`TestTenantQueryScopeIsolationAndTaskColumns`)**: W1/W2 fixtures with a
   tenant agent home W1 and a W1-only agent; asserts direct extension and HTTP
   counts, activity, snapshot active/deferred/outcome, working counts and issue
   IDs, and direct/HTTP history in both workspaces. Legacy outputs are logged
   and asserted for the documented differences (home cross-workspace leak,
   sibling empty).
2. **Interleaved snapshot outcomes
   (`TestTenantQuerySnapshotOutcomeIsolationInterleaved`)**: interleaves
   completed/failed/running/deferred tasks across W1 and W2 for one agent and
   asserts each workspace always returns its own latest outcome and its own
   active/deferred set after every write.
3. **Ownership evidence and fail-closed rows
   (`TestTenantQueryTaskOwnershipEvidenceAndMismatchFailClosed`)**: malformed
   namespaces, no-evidence tasks, mismatched tenant/workspace/project/issue/chat
   references are excluded from every workspace and endpoint.
4. **Namespace syntax across all seven query copies
   (`TestTenantQueryNamespaceSyntaxRules`)**: trailing slash,
   empty-seventh-segment-with-content, missing segment, and noncanonical UUID
   grouping for every UUID segment are inserted as running, completed, and
   deferred tasks; snapshot active/deferred/outcome, run counts, activity,
   working agents, and history all exclude the 21 malformed rows and return
   only the three valid six-segment control rows per workspace.
5. **Project access and preflight
   (`TestTenantQueryPrivateProjectAggregateAccess`,
   `TestTenantQueryModeFailClosedAndPreflightOrdering`)**: private project
   filtering/redaction; non-member 404, invalid viewer 403 before DB access,
   and tenant/dual DB-nil requests fail with 500 while legacy mode keeps its
   existing path.
6. **Token binding and revocation
   (`TestTenantTaskTokenRealBindingAndRevocation`)**: real `Auth` +
   `RequireWorkspaceMember` middleware; valid token, forged identity headers
   overridden, cross-workspace header 403, task/agent mismatch 403, effective
   user mismatch 403/404, token revocation and epoch bump 401, and membership
   removal refusing the old token on history, detail, snapshot, activity, and
   working agents.
7. **Fork columns**: `ListAgentTasks` responses carry `tenant_id`,
   `execution_namespace`, `project_id`, and `stopped_reason`; `result` remains
   null in history.

Related regressions run before delivery: `TestTenantScopedAgentSharedAcrossTenantWorkspaces`,
`TestTenantRectification*`, `TestWorkingAgentsReadFromReplica`,
`TestAgentTaskSnapshotDoesNotServePurgedOutputFromLaggingReplica`,
`TestListWorkspaceAgentTaskSnapshot*`, `TestListWorkspaceWorkingAgents*`,
`TestAgentActivity*`, and `TestAgentTaskPagination*`.

## 8. Known limitations

- The extension package uses its own generated types; conversion to
  `db.Agent`/`db.AgentTaskQueue` is by value and compile-checked.
- `ListWorkspaceWorkingAgents` still uses the read replica when configured via
  `dbreader.ReadRaw`; the primary fallback happens on replica failure, as
  before. The extension query itself runs on whichever handle the read selector
  provides.
- A task with an empty execution namespace and no issue or chat session (for
  example an unclaimed quick-create run from another workspace) cannot be
  attributed to a workspace and is omitted from all workspaces until claimed.
- `ListAgentTasks` remains home-workspace bound; sibling-workspace history
  access is intentionally rejected with 404 rather than widening the entry
  point.
- Existing D-07 tenant-aware queries remain in `pkg/db/queries/agent.sql` as
  the legacy-mode path; runtime tenant requests use the extension queries.
