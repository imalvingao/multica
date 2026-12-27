# Collaboration API Contract v0.1

This document is the phase-1 interface contract for the collaboration domain:
request and response envelopes, authentication and authorization, the
permission key catalog, scope rules, error codes, pagination, domain enums,
the endpoint catalog, and verification steps. It matches the implementation in
`server/internal/collabv1`.

## 1. Conventions

- Base path: `/api/collab/v1`. Paths below are relative to this prefix.
- Transport: JSON over HTTPS, UTF-8. Timestamps use RFC 3339. IDs are UUIDs.
- Unknown request fields are rejected with `400 INVALID_FIELD`; the field name
  is reported in `field` when it can be determined.
- Request bodies are limited to 2 MiB by the contract middleware. Attachment
  uploads are capped at 50 MB by their handler, reject SVG, and verify the
  actual content type.
- Multi-resource naming: `GET /<resources>`, `GET /<resources>/{id}`,
  `POST /<resources>`, `PATCH /<resources>/{id}`, `DELETE /<resources>/{id}`.
  `DELETE` archives an unreferenced draft; business objects are never
  physically deleted.
- Actions are `POST` endpoints on `/{id}/<action>` paths.
- Headers:

| Header | Direction | Meaning |
| --- | --- | --- |
| `X-Tenant-ID` | request | Optional tenant selection hint; identity is still resolved server-side. |
| `Idempotency-Key` | request (writes) | Required on every write. Opaque string, 1–255 characters. |
| `If-Match` | request (writes on resources) | Current `rev` as an integer, optionally quoted. |
| `X-Trace-ID` | response | Request trace identifier, same value as `trace_id` in the body. |
| `Idempotent-Replayed` | response | `true` when the response was replayed from the idempotency store. |

## 2. Response envelopes

Single resource:

```json
{
  "data": {
    "id": "11111111-1111-4111-8111-111111111111",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 3,
    "state": "draft"
  },
  "allowed_actions": ["update", "transition"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

List:

```json
{
  "items": [],
  "next_cursor": "eyJrIjoiMjAyNi0wMS0wMVQwMDowMDowMFoiLCJpIjoiLi4uIiwiZiI6Ii4uLiJ9",
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Errors use a single envelope with no `data` wrapper:

```json
{
  "code": "REV_CONFLICT",
  "message": "rev precondition failed; reload the resource and retry",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "retryable": false
}
```

- `allowed_actions` is never `null`; handlers return `[]` when the caller has
  no actions on the current resource.
- List `items` is never `null`.
- `trace_id` is echoed from the request id middleware, or generated when
  absent.
- `field` is present on validation errors that can be attributed to one input
  field.

### 2.1 Error catalog

| Code | HTTP | Retryable | When |
| --- | --- | --- | --- |
| `INVALID_FIELD` | 400 | no | Malformed JSON, unknown field, missing required field, invalid pagination, `If-Match` missing or invalid. |
| `UNAUTHENTICATED` | 401 | no | Missing or invalid credentials; revoked, expired, or stale-epoch task binding. |
| `DENIED` | 403 | no | Authenticated but not authorized; legacy tenant mode; platform admin action outside the read-only audit view; suspended tenant; inactive membership; inactive agent; target outside agent delegation scope. |
| `HUMAN_REQUIRED` | 403 | no | Agent principal attempts a human-only action. |
| `NOT_FOUND` | 404 | no | Object missing, cross-tenant, or hidden because the caller lacks read permission on its object. |
| `REV_CONFLICT` | 409 | no | `If-Match` does not equal the current resource `rev`. |
| `KEY_REUSED` | 409 | no | `Idempotency-Key` reused with a different request fingerprint. |
| `HANDOVER_LOCKED` | 409 | no | Mutation blocked by an in-flight handover. |
| `BASELINE_REQUIRED` | 409 | no | Operation requires a confirmed baseline. |
| `MERGE_REQUIRED` | 409 | no | Patch/temporary release cannot close until merge-back is complete. |
| `GATE_PENDING` | 409 | no | Close/archive blocked by an unfinished required stage gate. |
| `INVALID_EDGE` | 422 | no | State transition not allowed by the template edge set. |
| `SCOPE_MISMATCH` | 422 | no | Association or request scope does not cover the target scope, or requested scope is not contained in the authorized scope. |
| `ROLE_UNMAPPED` | 422 | no | Required role has no resolvable assignee. |
| `ROLE_FORBIDDEN` | 422 | no | Resolved assignee lacks permission for the role. |
| `EVIDENCE_REQUIRED` | 422 | no | Required proof or evidence is missing. |
| `RATE_LIMIT` | 429 | yes | Rate limit exceeded. |
| `SYNC_UNAVAILABLE` | 503 | yes | Sync dependency unavailable. |
| `INTERNAL` | 500 | yes | Unexpected server failure. |

### 2.2 Pagination

- Query parameters: `limit` (default 50, range 1–500) and `cursor` (opaque,
  issued by the server as `next_cursor`).
- A cursor is bound to the request path, tenant/scope parameters, and every
  other filter parameter except `cursor` and `limit`. Changing a filter or
  scope while reusing a cursor returns `400 INVALID_FIELD` with
  `field=cursor`.
- Malformed or tampered cursors return `400 INVALID_FIELD`.
- List endpoints authorized at object level (`GET /attachments`) filter items
  individually before paginating so an item the caller cannot read is never
  counted or returned.

## 3. Authentication, identity, and scope

### 3.1 Credentials

All endpoints share one authentication path for humans and agents. The
existing platform authentication middleware sets the principal; `collabv1`
resolves it to an `Identity` through `Directory.ResolveIdentity`.

| Principal | Credentials | Result |
| --- | --- | --- |
| Human | session cookie, session bearer, PAT, MCP OAuth token | `TenantID`, `UserID == EffectiveUserID`, `ActorType=user`, source from the credential type. |
| Agent | task token (`CredentialTaskToken`) | `TenantID`, `AgentID`, `TaskID`, `UserID` as the effective user, `ActorType=agent`. |

An agent identity is accepted only when all of the following hold:

1. The `task_token` row exists and matches the principal's task, agent, and
   user.
2. `revoked_at` is empty and `expires_at` is in the future.
3. The token `authz_epoch` equals the latest `user_authz_epoch` of the token
   owner (default 1).
4. The agent row exists, belongs to the same tenant, and has
   `lifecycle_status=active`.

Failures return `401 UNAUTHENTICATED`. A request without a resolved
non-empty user id returns `401 UNAUTHENTICATED`.

### 3.2 Request scope

Scope is a JSON object on creates and query parameters on lists:

```json
{
  "kind": "project",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
  "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
}
```

| `kind` | Required | Must be absent |
| --- | --- | --- |
| `tenant` | `tenant_id` | `workspace_id`, `project_id` |
| `workspace` | `tenant_id`, `workspace_id` | `project_id` |
| `project` | `tenant_id`, `workspace_id`, `project_id` | — |

Query parsing (`GET` lists): `scope_kind` (default `tenant`), `tenant_id`
(defaults to `X-Tenant-ID`, then the resolved identity tenant),
`workspace_id`, `project_id`. Invalid combinations return `400 INVALID_FIELD`.

Object routes (`ScopeFromResource`): the resource loader supplies the
authoritative scope. If the caller also supplies a scope (body or query), it
must be in the same tenant (otherwise `404 NOT_FOUND`) and must cover the
resource scope (otherwise `422 SCOPE_MISMATCH`).

Containment (`ScopeCovers(outer, inner)`):

- Tenant covers every workspace and project in the same tenant.
- Workspace covers itself and its projects within the same tenant.
- Project covers only itself.
- Different tenants never cover each other.

Association checks (`ValidateAssociationScopes(plan, target)`): both scopes
must be valid; different tenants return `404 NOT_FOUND`; `plan` not covering
`target` returns `422 SCOPE_MISMATCH`.

### 3.3 Principal checks and visibility

Order of checks on a guarded route:

1. Identity resolution (`401 UNAUTHENTICATED`).
2. Request body read (capped) and strict decode (`400 INVALID_FIELD`).
3. Target scope/resource resolution (`400`, `404`, or `422` as above).
4. Authorization (`403`/`404` as below).
5. Idempotency lookup for writes (section 4).
6. `If-Match` check for resource writes.
7. Handler, then idempotency completion on 2xx or release otherwise.

Tenant mode disabled (`TenantModeOn` false) closes the domain with `403
DENIED`.

Access requires: an active tenant; active tenant membership (or a restricted
guest treated by the existing authz kernel rules, which cannot access
tenant-scope data); for workspace/project scopes, an existing workspace
with a role and workspace content read access; for project scopes, project
membership/lead/visibility per `authz.CanAccessProject`. Tenant or workspace
mismatch returns `404 NOT_FOUND`.

Agent delegation:

- The target tenant must equal the agent identity tenant (`404 NOT_FOUND`).
- The agent row must exist and be active (`403 DENIED`).
- The agent's configured scope must cover the target: tenant scope covers its
  tenant, workspace scope covers that workspace's scope, project scope covers
  that project only. Personal agents have no collaboration-domain scope
  (`403 DENIED`).
- The agent must hold an explicit allow for the permission and the effective
  user must also be allowed (explicit or default). Agents never receive default
  role grants.

Human-only actions: `baseline.confirm`, `change.decide`, `gate.vote`,
`acceptance.decide`, `acceptance.user_confirm`. Agents receive `403
HUMAN_REQUIRED` even when otherwise granted.

`POST /acceptances/{id}/decide` evaluates `acceptance.user_confirm` instead
of `acceptance.decide` when the loaded acceptance resource has
`Subtype == "user_final"` or `Kind == "user_final"` (see section 7).

Object existence hiding:

- Cross-tenant or out-of-scope object: `404 NOT_FOUND`.
- Missing permission on an object route: if the caller's read permission for
  that resource is allowed, return `403 DENIED`; otherwise return `404
  NOT_FOUND`.
- Missing permission on a collection route: `403 DENIED`.
- Unknown permission key: `403 DENIED`.

Platform administrator: by default only `audit.read` is permitted (as a
read-only audit view), and only for a human principal. Every other action
returns `403 DENIED`. This default is pending an explicit platform-level
configuration decision and is isolated in one branch of `Authorizer.authorize`.

Denials and scope denials are written to the audit sink with category
`collab`, result `denied`, reason code, actor identity, target ids, and a
desensitized metadata map containing only `scope_kind`, `method`, and `path`.
Platform-admin audit reads are audited as `success`.

## 4. Idempotency and optimistic concurrency

- Every write (`POST` except `POST /resolve`, `PATCH`, `PUT`, `DELETE`)
  requires a non-empty `Idempotency-Key` of at most 255 characters.
- Authorization always runs before idempotency replay. A replay never grants
  access the caller no longer has.
- Fingerprint = SHA-256 of actor id, HTTP method, path, and raw request body.
- The idempotency namespace is `<tenant_id>:<actor_id>`; the same key for
  another actor is independent.
- Same key and same fingerprint: replay the stored status, body, and
  `Content-Type`, set `Idempotent-Replayed: true`, and emit a fresh trace id.
  Replay does not re-run the handler and does not re-check `If-Match`, so a
  timed-out write can be retried with its original key even after `rev`
  advanced.
- Same key and different fingerprint: `409 KEY_REUSED` with
  `field=Idempotency-Key`.
- Only 2xx handler results are stored. Non-2xx results release the key so the
  caller can correct the request and retry.
- `If-Match` is required on resource writes. Missing or non-integer values
  return `400 INVALID_FIELD` (`field=If-Match`) and release the key. A stale
  value returns `409 REV_CONFLICT` and releases the key. Callers reload the
  resource, diff, and retry.

## 5. Domain enums

| Group | Values |
| --- | --- |
| Handover action | `accept`, `reject`, `revoke`, `remind` |
| Handover status | `pending`, `partially_accepted`, `accepted`, `rejected`, `revoked` |
| Gate vote | `pass`, `return`, `reject` |
| Acceptance kind | `stage_acceptance`, `final_acceptance`, `user_final` |
| Acceptance result | `pending`, `passed`, `returned`, `exempt`, `rejected` |
| Iteration status | `plan`, `in_progress`, `completed`, `cancelled` |
| Release kind | `major`, `patch`, `temp` |
| Release status | `plan`, `in_development`, `pending_publish`, `published`, `closed`, `cancelled` |
| Merge-back status | `pending`, `merged`, `verified` |
| Sync status | `pending`, `success`, `failed`, `skipped_stale` |
| Solution type | `product`, `tech` |
| Story type | `user_story`, `enabler_story` |
| Requirement state (default set) | `draft`, `clarifying`, `reviewing`, `to_baseline_confirm`, `baselined`, `handing_over`, `in_development`, `accepting`, `done`, `closed` |
| Template default state values | same codes as the requirement state set; templates may override codes but must keep a state equivalent to baseline-confirmed |

The default iteration duration is 3 weeks (`DefaultIterationWeeks`).

## 6. Request shapes by slice

Requests below show business fields; `scope` and identifiers are UUIDs. The
shared envelope, `rev`, and audit fields are server-managed and rejected if
sent by clients.

| Slice | Request fields | Result |
| --- | --- | --- |
| 01, 02 | `templates(type, fields, states, edges, gates, acceptances)`; `requirements(scope, type, title, owner, priority, values, roles)`; `requirements/{id}/transition(to, comment, receivers, values)`; `notes(kind, body, file_ref)` | Template version is pinned; transition validates allowed edges and writable fields. Requirement list accepts `view=all\|participating\|created\|pending\|stale` and authorizes each item. |
| 03 | `requirements/{id}/reviews(result, opinion)`; `baselines(snapshot, target, proof)`; `baselines/{id}/confirm(proof)`; `changes(from_id, reason, delta, impact)`; `changes/{id}/decide(result, proof)` | Baseline confirmation issues `baseline_id`, `no`, and `event_id`. Rejection keeps the current baseline pointer. |
| 04 | `orgs(name)`; `orgs/{id}/members(user, role, rank, primary)`; `bindings(scope, org, role, mode)`; `resolve(scope, req, stage, role, executors)` | Resolve returns `{users, source, mode, blocked_reason, policy_rev}`. |
| 05 | `policies(scope, action, subject_kind, subject_id, effect)`; `iterations(scope, name, start_at, end_at)`; `releases(scope, number, kind, parent, main, target, must_merge, content)`; `iterations/{id}/transition(to, reason)`; `releases/{id}/transition(to, reason)` | Returns master data and sync status. |
| 06, 07 | `GET sync`; `sync/{event}/retry(reason)`; `GET execution/iterations`; `GET execution/releases`; `execution/releases/{id}/merge(source, target, commit, pr, status, proof)` | Retry returns `202` with the original `event_id`. Execution projections distinguish `master` and `local` fields. Merge returns missing gate items. |
| 08, 09 | `epics(baseline, owner, followers)`; `solutions(epic, type, no, tag, reason, file)`; `solutions/{id}/activate(reason)`; `stories(epic, solution_refs, type, owner, criteria, custom)`; `stories/{id}/links(issue, iteration, release, primary)`; `stories/{id}/dispatch(assignee, stage)` | Pinned references, stale-reference marker, issue/run lookup links, dispatch result; execution-side bindings carry projection ids only. |
| 10 | `handovers(subject, to_state, receivers, comment)`; `handovers/{id}/decide(action, reason)` | Decision supports `accept`, `reject`, `revoke`, `remind`; returns remaining recipients and source state. |
| 11, 12 | `gates(subject, stage, proof)`; `gates/{id}/vote(result, reason, return_to, proof)`; `acceptances(subject, kind, criteria, assignee)`; `acceptances/{id}/decide(result, reason, proof)` | Returns result, actual human actor, round, source, and next executable stage. Results are `pending`, `passed`, `returned`, or `exempt`. |
| 13, 14 | `GET events?entity&since&format`; `GET context?task_id&as_of`; `GET notices`; `notices/{id}/read` | Timeline or authorized export; task context `{principal, refs, relations, valid_at}`; read state. Events are immutable; there is no update route. |

Example create request, `POST /requirements` with `Idempotency-Key: 4c1b...`:

```json
{
  "scope": {"kind": "project", "tenant_id": "T", "workspace_id": "W", "project_id": "P"},
  "type": "feature",
  "title": "Add audit export",
  "owner": "U",
  "priority": "high",
  "values": {},
  "roles": []
}
```

Example resolve request and response (`POST /resolve`, no `Idempotency-Key`
required because it is read-only):

```json
{
  "scope": {"kind": "project", "tenant_id": "T", "workspace_id": "W", "project_id": "P"},
  "req": "R",
  "stage": "S2",
  "role": "tech_manager",
  "executors": ["A"]
}
```

```json
{
  "data": {
    "users": ["U"],
    "source": "project",
    "mode": "all",
    "blocked_reason": null,
    "policy_rev": 7
  },
  "allowed_actions": [],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

## 7. Acceptance decision mapping

`POST /acceptances/{id}/decide` uses `acceptance.decide` by default.
When the loaded acceptance record is a `user_final` acceptance
(`Subtype == "user_final"` or `Kind == "user_final"`), the guard requires
`acceptance.user_confirm` instead. Both keys are human-only. Internal
completion, stage acceptance, final acceptance, exemptions, and user final
acceptance remain separate records; internal state never substitutes for a
user confirmation record.

## 8. Permission key catalog

Each key maps one-to-one to an operation in the catalog and is bound to
exactly one endpoint row in section 9. `DefaultRole` is the default grant
class used when no explicit policy applies: `guest` (read-only defaults,
inherited by members and admins), `member` (member and admin), or `admin`
(scope admin only: tenant admin, workspace owner/admin, or project lead for
project scope). `HumanOnly=yes` rejects agent principals with
`403 HUMAN_REQUIRED`.

| Key | Human only | Default role | Covered operations |
| --- | --- | --- | --- |
| `template.read` | no | guest | View requirement types and workflow templates (field templates, stage gate config, acceptance config) |
| `template.create` | no | admin | Configure requirement types and workflow templates (create) |
| `template.update` | no | admin | Configure requirement types and workflow templates (stage gates, acceptance stages, custom fields) |
| `template.archive` | no | admin | Configure requirement types and workflow templates (archive) |
| `requirement.read` | no | guest | View requirements (list, detail, linked attachments) |
| `requirement.create` | no | member | Create requirements |
| `requirement.update` | no | member | Edit requirements |
| `requirement.archive` | no | admin | Archive requirements (no hard delete) |
| `requirement.transition` | no | member | Transition requirement state |
| `note.read` | no | guest | View requirement comments/notes |
| `note.create` | no | member | Create requirement comments/notes |
| `note.update` | no | member | Edit requirement comments/notes |
| `note.archive` | no | admin | Archive requirement comments/notes |
| `attachment.read` | no | guest | View and download attachments (list and detail checks) |
| `attachment.create` | no | member | Upload attachments (max 50 MB, SVG rejected) |
| `review.read` | no | guest | View requirement reviews |
| `review.create` | no | member | Submit requirement reviews |
| `baseline.read` | no | guest | View baselines |
| `baseline.create` | no | member | Generate baseline drafts |
| `baseline.confirm` | yes | member | Confirm baselines (human only) |
| `change.read` | no | guest | View change requests |
| `change.create` | no | member | Create change requests |
| `change.update` | no | member | Edit change requests |
| `change.archive` | no | admin | Archive change requests |
| `change.decide` | yes | member | Decide change requests (approve or reject) |
| `org.read` | no | member | View organizations |
| `org.create` | no | admin | Manage organizations (create) |
| `org.update` | no | admin | Manage organizations (update) |
| `org.archive` | no | admin | Manage organizations (archive) |
| `org.member_manage` | no | admin | Manage organization memberships |
| `binding.read` | no | member | View bindings and resolve role assignees |
| `binding.create` | no | admin | Manage bindings (create) |
| `binding.update` | no | admin | Manage bindings (update) |
| `binding.archive` | no | admin | Manage bindings (archive) |
| `policy.read` | no | admin | View authorization policies |
| `policy.manage` | no | admin | Manage authorization policies (scope admin) |
| `iteration.read` | no | guest | View iterations |
| `iteration.create` | no | admin | Create iterations (default: scope admin or project lead) |
| `iteration.update` | no | member | Edit iterations, transition state, and change scope |
| `iteration.archive` | no | admin | Archive iterations |
| `release.read` | no | guest | View releases |
| `release.create` | no | admin | Create releases (default: scope admin or project lead) |
| `release.update` | no | member | Edit releases, transition state, and change scope |
| `release.archive` | no | admin | Archive releases |
| `release.merge` | no | member | Record patch/temporary release merge-back to trunk |
| `sync.read` | no | member | View sync status and records |
| `sync.retry` | no | admin | Retry or resend sync events |
| `epic.read` | no | guest | View epics |
| `epic.create` | no | member | Create epics |
| `epic.update` | no | member | Edit epics |
| `epic.archive` | no | admin | Archive epics |
| `solution.read` | no | guest | View solution versions |
| `solution.create` | no | member | Create solution versions |
| `solution.update` | no | member | Edit solution versions and activate the current version |
| `solution.archive` | no | admin | Archive solution versions |
| `story.read` | no | guest | View stories |
| `story.create` | no | member | Create stories |
| `story.update` | no | member | Edit stories and maintain links |
| `story.archive` | no | admin | Archive stories |
| `story.dispatch` | no | member | Dispatch stories (bind issues and runs) |
| `handover.read` | no | guest | View handovers |
| `handover.create` | no | member | Create handovers |
| `handover.decide` | no | member | Decide handovers (accept, reject, revoke, remind) |
| `gate.read` | no | guest | View stage gate records |
| `gate.create` | no | member | Submit stage gate deliverables (agents may submit) |
| `gate.vote` | yes | member | Vote on stage gates (human only) |
| `acceptance.read` | no | guest | View acceptance stages |
| `acceptance.create` | no | member | Create acceptance stages |
| `acceptance.decide` | yes | member | Decide acceptance stages (human only) |
| `acceptance.user_confirm` | yes | member | Record user final acceptance confirmation (human only, separate from internal completion) |
| `event.read` | no | guest | View change history and process event timeline, and export |
| `context.read` | no | guest | View task context and relation snapshots |
| `notice.read` | no | guest | View and mark in-app notices as read (own only) |
| `audit.read` | no | admin | View audit log |
| `audit.export` | no | admin | Export audit log |

### 8.1 Policy evaluation

`ListByTenant` returns policies for the tenant; a policy applies when:

- `Action` equals the permission key or is `"*"`.
- `TenantID` is empty or equals the target tenant.
- The policy `Scope` covers the request scope.
- The subject matches:

| `SubjectKind` | `SubjectID` matching |
| --- | --- |
| `user` | Effective user id (token owner for agents). |
| `agent` | Agent id; matches only agent identities. |
| `workspace` | The request scope's workspace id. |
| `role` | Role names: `scope_admin`, `tenant_admin`, `workspace_admin`, `project_lead`, `agent`, `owner`, `admin`, `member`, `guest`, `tenant_member`. `owner`/`admin`/`member`/`guest` compare against the tenant role at tenant scope and the workspace role at workspace/project scope. |

Evaluation order:

1. Any matching `deny` policy wins (`Effect=deny`) and denies immediately.
2. A matching allow whose subject is the agent or role `agent` is an agent
   grant. Other allows are user grants.
3. Agent: requires an agent grant AND (a matching user grant OR the effective
   user's default role grant).
4. Human: a matching user grant allows; otherwise the default role grant
   decides.
5. No matching grant and no default grant → denied.

### 8.2 Scope admin

A caller is a scope admin when they are an active tenant admin, or (for
workspace/project scope) a workspace owner/admin, or (for project scope) the
project lead. Scope admins receive every permission on default.

### 8.3 Creation defaults

Three creation classes default to scope admin or project lead only:
`iteration.create` and `release.create` are `admin` by default; templates and
bindings/policies are also `admin` by default. Explicit policies can grant or
revoke them by role, user, agent, or workspace. Tenant-pool items spanning
workspaces require explicit sharing and per-object permission; workspace scope
covers only its projects; project scope covers only itself.

## 9. Endpoint catalog

`Scope` column: `query` reads scope from query parameters, `body` reads the
`scope` object from the JSON body, `resource` loads the target resource and
uses its scope. Every write requires `Idempotency-Key`; writes on `resource`
routes also require `If-Match`, except `POST /resolve` (read-only despite
`POST`).

| Method | Path | Permission | Scope | Behavior |
| --- | --- | --- | --- | --- |
| GET | `/templates` | `template.read` | query | List templates (nearest complete version inherited project → workspace → tenant) |
| POST | `/templates` | `template.create` | body | Create template version |
| GET | `/templates/{id}` | `template.read` | resource | Get template |
| PATCH | `/templates/{id}` | `template.update` | resource | Update template config (fields, states, transitions, stage gates, acceptance, custom fields) |
| DELETE | `/templates/{id}` | `template.archive` | resource | Archive an unreferenced template draft |
| GET | `/requirements` | `requirement.read` | query | List requirements (view=all\|participating\|created\|pending\|stale, per-item authorization) |
| POST | `/requirements` | `requirement.create` | body | Create requirement |
| GET | `/requirements/{id}` | `requirement.read` | resource | Get requirement |
| PATCH | `/requirements/{id}` | `requirement.update` | resource | Edit requirement fields allowed by its state |
| DELETE | `/requirements/{id}` | `requirement.archive` | resource | Archive requirement (no hard delete) |
| POST | `/requirements/{id}/transition` | `requirement.transition` | resource | Transition requirement state (validates template edges, required fields, comments, assignees, handover lock, baseline gate) |
| GET | `/requirements/{id}/notes` | `note.read` | resource | List requirement comments/notes |
| POST | `/requirements/{id}/notes` | `note.create` | resource | Add comment/note (with attachment references) |
| GET | `/notes/{id}` | `note.read` | resource | Get comment/note |
| PATCH | `/notes/{id}` | `note.update` | resource | Edit comment/note |
| DELETE | `/notes/{id}` | `note.archive` | resource | Archive comment/note |
| GET | `/attachments` | `attachment.read` | query | List attachments (filtered by object permission) |
| POST | `/attachments` | `attachment.create` | body | Upload attachment (max 50 MB, SVG rejected, content type verified) |
| GET | `/attachments/{id}` | `attachment.read` | resource | Get attachment metadata (object permission checked) |
| GET | `/attachments/{id}/download` | `attachment.read` | resource | Download attachment (object permission checked) |
| GET | `/requirements/{id}/reviews` | `review.read` | resource | List requirement reviews |
| POST | `/requirements/{id}/reviews` | `review.create` | resource | Submit review conclusion |
| GET | `/reviews/{id}` | `review.read` | resource | Get review |
| GET | `/baselines` | `baseline.read` | query | List baselines |
| POST | `/baselines` | `baseline.create` | body | Generate baseline snapshot (draft) |
| GET | `/baselines/{id}` | `baseline.read` | resource | Get baseline |
| POST | `/baselines/{id}/confirm` | `baseline.confirm` | resource | Confirm baseline (human only; issues baseline_id, number, event_id) |
| GET | `/changes` | `change.read` | query | List change requests |
| POST | `/changes` | `change.create` | body | Create change request |
| GET | `/changes/{id}` | `change.read` | resource | Get change request |
| PATCH | `/changes/{id}` | `change.update` | resource | Edit change draft or impact assessment |
| DELETE | `/changes/{id}` | `change.archive` | resource | Archive an unconfirmed change draft |
| POST | `/changes/{id}/decide` | `change.decide` | resource | Approve or reject change request (rejection keeps current baseline pointer) |
| GET | `/orgs` | `org.read` | query | List organizations |
| POST | `/orgs` | `org.create` | body | Create organization |
| GET | `/orgs/{id}` | `org.read` | resource | Get organization |
| PATCH | `/orgs/{id}` | `org.update` | resource | Update organization |
| DELETE | `/orgs/{id}` | `org.archive` | resource | Archive organization |
| GET | `/orgs/{id}/members` | `org.read` | resource | List organization members |
| POST | `/orgs/{id}/members` | `org.member_manage` | resource | Add organization member (user, role, primary) |
| PATCH | `/orgs/{id}/members/{user_id}` | `org.member_manage` | resource | Update organization member role or primary flag |
| DELETE | `/orgs/{id}/members/{user_id}` | `org.member_manage` | resource | Remove organization member |
| GET | `/bindings` | `binding.read` | query | List role bindings |
| POST | `/bindings` | `binding.create` | body | Create binding of role, person, and workspace/organization |
| GET | `/bindings/{id}` | `binding.read` | resource | Get binding |
| PATCH | `/bindings/{id}` | `binding.update` | resource | Update binding (including multi-assignee policy) |
| DELETE | `/bindings/{id}` | `binding.archive` | resource | Delete binding |
| POST | `/resolve` | `binding.read` | body | Resolve stage/acceptance role assignees (users, source, mode, blocked_reason, policy_rev) |
| GET | `/policies` | `policy.read` | query | List authorization policies |
| POST | `/policies` | `policy.manage` | body | Create allow/deny policy (deny wins) |
| PATCH | `/policies/{id}` | `policy.manage` | resource | Update authorization policy |
| DELETE | `/policies/{id}` | `policy.manage` | resource | Delete authorization policy |
| GET | `/iterations` | `iteration.read` | query | List iterations (master data and sync status) |
| POST | `/iterations` | `iteration.create` | body | Create iteration master data |
| GET | `/iterations/{id}` | `iteration.read` | resource | Get iteration |
| PATCH | `/iterations/{id}` | `iteration.update` | resource | Edit iteration or change scope (validates old/new permissions and all edges before sync) |
| DELETE | `/iterations/{id}` | `iteration.archive` | resource | Archive iteration |
| POST | `/iterations/{id}/transition` | `iteration.update` | resource | Transition iteration state (planned, active, completed, cancelled) |
| GET | `/releases` | `release.read` | query | List releases (master data and sync status) |
| POST | `/releases` | `release.create` | body | Create release master data (major, patch, temporary; parent and merge-back flag) |
| GET | `/releases/{id}` | `release.read` | resource | Get release |
| PATCH | `/releases/{id}` | `release.update` | resource | Edit release or change scope |
| DELETE | `/releases/{id}` | `release.archive` | resource | Archive release |
| POST | `/releases/{id}/transition` | `release.update` | resource | Transition release state (non-terminal releases can be cancelled) |
| GET | `/sync` | `sync.read` | query | View sync records and backlog status |
| POST | `/sync/{event}/retry` | `sync.retry` | resource | Resend sync event with the original event ID (202 returns the original event_id) |
| GET | `/execution/iterations` | `iteration.read` | query | Read-only execution-side iteration projection |
| GET | `/execution/releases` | `release.read` | query | Read-only execution-side release projection (master vs local) |
| POST | `/execution/releases/{id}/merge` | `release.merge` | resource | Record merge-back-to-trunk evidence (returns missing gate items) |
| GET | `/execution/epics` | `epic.read` | query | Execution-side epic projection |
| GET | `/execution/stories` | `story.read` | query | Execution-side story projection |
| GET | `/epics` | `epic.read` | query | List epics (pinned requirement and baseline references) |
| POST | `/epics` | `epic.create` | body | Create epic (rejected when baseline is unconfirmed) |
| GET | `/epics/{id}` | `epic.read` | resource | Get epic |
| PATCH | `/epics/{id}` | `epic.update` | resource | Edit epic |
| DELETE | `/epics/{id}` | `epic.archive` | resource | Archive epic |
| GET | `/solutions` | `solution.read` | query | List solution versions (with stale-reference marker) |
| POST | `/solutions` | `solution.create` | body | Create solution version (product or technical) |
| GET | `/solutions/{id}` | `solution.read` | resource | Get solution version |
| PATCH | `/solutions/{id}` | `solution.update` | resource | Edit solution version |
| DELETE | `/solutions/{id}` | `solution.archive` | resource | Archive an unreferenced solution version |
| POST | `/solutions/{id}/activate` | `solution.update` | resource | Activate solution version (only one active) |
| GET | `/stories` | `story.read` | query | List stories (with linked issue/run lookup) |
| POST | `/stories` | `story.create` | body | Create story |
| GET | `/stories/{id}` | `story.read` | resource | Get story |
| PATCH | `/stories/{id}` | `story.update` | resource | Edit story |
| DELETE | `/stories/{id}` | `story.archive` | resource | Archive story |
| POST | `/stories/{id}/links` | `story.update` | resource | Link story to issue, iteration, or release (validates scope containment) |
| POST | `/stories/{id}/dispatch` | `story.dispatch` | resource | Dispatch story (binds main issue, execution sub-issues, assignee, stage) |
| GET | `/handovers` | `handover.read` | query | List handovers |
| POST | `/handovers` | `handover.create` | body | Create handover (locks source object, freezes recipients) |
| GET | `/handovers/{id}` | `handover.read` | resource | Get handover |
| POST | `/handovers/{id}/decide` | `handover.decide` | resource | Decide handover: accept, reject, revoke, remind |
| GET | `/gates` | `gate.read` | query | List stage gate records |
| POST | `/gates` | `gate.create` | body | Submit stage gate deliverables (agents may submit) |
| GET | `/gates/{id}` | `gate.read` | resource | Get stage gate record |
| POST | `/gates/{id}/vote` | `gate.vote` | resource | Vote on stage gate: pass, return, reject (human only, round and roster frozen) |
| GET | `/acceptances` | `acceptance.read` | query | List acceptance stages |
| POST | `/acceptances` | `acceptance.create` | body | Create acceptance stage (stage_acceptance, final_acceptance, user_final) |
| GET | `/acceptances/{id}` | `acceptance.read` | resource | Get acceptance stage |
| POST | `/acceptances/{id}/decide` | `acceptance.decide` | resource | Decide acceptance stage: pending, passed, returned, exempt, rejected (human only; user_final uses acceptance.user_confirm) |
| GET | `/events` | `event.read` | query | Process event timeline (entity filters, since, format=json\|csv export) |
| GET | `/context` | `context.read` | query | Task context: {principal, refs, relations, valid_at} |
| GET | `/notices` | `notice.read` | query | List in-app notices (own only) |
| POST | `/notices/{id}/read` | `notice.read` | resource | Mark notice as read (own only; events are immutable) |
| GET | `/audit` | `audit.read` | query | View audit log (scope admin) |
| GET | `/audit/export` | `audit.export` | query | Export audit log (authorized) |

## 10. Events

Event envelope v0.1:

```json
{
  "event_id": "d9c5e1f0-1111-4111-8111-111111111111",
  "tenant_id": "T",
  "scope": {"kind": "project", "tenant_id": "T", "workspace_id": "W", "project_id": "P"},
  "source": "demand",
  "stream_id": "requirement:R",
  "seq": 12,
  "schema_version": "v0.1",
  "type": "demand.baseline.confirmed",
  "actor": {"type": "user", "id": "U"},
  "occurred_at": "2026-12-27T00:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {"requirement_id": "R", "baseline_id": "B"},
  "payload": {}
}
```

Events are immutable and append-only. `GET /events` returns the timeline for
authorized entities; `format=csv` is an authorized export. Correcting an event
means appending a new event.

## 11. Implementation notes and deviations

- Package layout: the implementation lives in `server/internal/collabv1`,
  isolated from the existing live co-editing package `internal/collab`, so the
  two can evolve independently.
- `org.member_manage` is an explicit key for organization membership
  mutations (`POST/PATCH/DELETE /orgs/{id}/members`), separate from
  `org.create/update/archive`.
- `acceptance.user_confirm` is an explicit key for the `user_final`
  acceptance subtype on `/acceptances/{id}/decide`, in addition to
  `acceptance.decide`.
- List responses include `trace_id` alongside `items` and `next_cursor`.
- `GATE_PENDING` is part of the error catalog, served with HTTP 409.
- Idempotency replay occurs before the `If-Match` check so retries of a
  completed write succeed with the original key.
- In the server wiring (`server/internal/handler/collabv1_routes.go`),
  `PGDirectory` and `PGAuditSink` use the existing tenant/workspace/project/
  agent/task-token tables and audit package. Policy and idempotency stores are
  in-memory skeletons until dedicated persistence tables are introduced.
- The contract middleware is mounted inside the existing authenticated tenant
  SaaS router group and is enabled only when tenant SaaS mode is on.

## 12. Verification

Run from `server/` with the Go toolchain on `PATH`:

```sh
gofmt -l internal/collabv1 internal/handler/collabv1_routes.go
go vet ./internal/collabv1/ ./internal/handler/ ./cmd/server/
go build ./internal/collabv1/ ./internal/handler/ ./cmd/server/
go test ./internal/collabv1/ -count=1 -v
go test ./internal/collabv1/ -count=1 -coverprofile=coverage.out
```

The test suite is self-contained and runs against in-memory stores
(`MemoryDirectory`, `MemoryPolicyStore`, `MemoryIdempotencyStore`,
`MemoryAuditSink`) with synthetic UUIDs:

- `contract_test.go`: scope validation/containment, association checks, strict
  decoding, query scope parsing, `If-Match` parsing, pagination and cursor
  binding, response envelopes, error status mapping.
- `permissions_test.go`: catalog integrity (unique keys, one-to-one
  resource/operation, default role classes, human-only set), endpoint catalog
  integrity (unique route/method, write/If-Match consistency, required
  phase-1 endpoints, attachment/org member routes), error catalog consistency,
  in-memory policy store isolation.
- `authorizer_test.go`: default role matrix, scope admin inheritance, explicit
  grants and deny-wins, cross-tenant hiding, platform admin audit-only view,
  human-only enforcement, object hiding, scope containment, agent delegation
  and epoch/revocation checks.
- `middleware_test.go`: end-to-end HTTP guard behavior with the mock
  directory/resources: unauthenticated and invalid credential handling, human
  authorization and object hiding, agent authorization and delegation scope,
  idempotency replay/key reuse ordering, `If-Match` conflict and field errors,
  acceptance `user_final` permission substitution, scope mismatch, list
  pagination, attachment detail/download, sync retry with `{event}`, and
  audit record content.

Out of scope for this test suite: database-backed integration of
`PGDirectory` and `PGAuditSink` against a live PostgreSQL instance, and
domain slice handlers (templates, requirements, baselines, changes, handovers,
gates, acceptances, sync worker). Those are verified by the slices that
implement them.
