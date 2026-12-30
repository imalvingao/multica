# Collaboration API Contract v0.1.2

This document is the phase-1 interface contract for the collaboration domain:
request and response envelopes, authentication and authorization, the
permission key catalog, scope rules, error codes, pagination, domain enums,
the endpoint catalog, and verification steps. It matches the implementation in
`server/internal/collabv1`.

v0.1.2 is a backward-compatible addendum to v0.1.1: `GET /sync` list responses
include an authoritative `permissions` metadata object with the caller's
effective `sync.read` and `sync.retry` decisions for the exact request scope.
All v0.1.1 fields, endpoints, error codes, and semantics are unchanged; no new
endpoint, table, or migration is required.

## 1. Conventions

- Base path: `/api/collab/v1`. Paths below are relative to this prefix.
- Transport: JSON over HTTPS, UTF-8. Timestamps use RFC 3339 UTC (`Z`). IDs are
  canonical lowercase UUID strings: every `*_id`, `id`, `parent`, `subject.id`,
  `user`, `agent`, `task`, `event`, `baseline`, `issue`, `run`, `pr`, `review`,
  `org`, and `link` field uses the UUID format. Policy `subject_id` is a UUID
  for `user`, `agent`, and `workspace` subjects but is a role key string for
  `role` subjects.
- Unknown request fields are rejected with `400 INVALID_FIELD`; the field name
  is reported in `field` when it can be determined. A JSON body must be an
  object, not `null`, an array, or a scalar.
- Request bodies are limited to 2 MiB by the contract middleware. Attachment
  uploads are capped at 50 MB by their handler, reject SVG, and verify the
  actual content type.
- Field type rules used throughout section 6: `string` values are non-empty
  unless marked nullable; `uuid` values are canonical UUID strings; `date-time`
  values are RFC 3339 UTC; `int` values are non-negative JSON integers unless a
  minimum is stated; `bool` values are JSON booleans; arrays are never `null`
  and use `[]` when empty. An optional field may be omitted; a nullable field
  may be `null` only where noted. Server-managed fields (`id`, `rev`, `state`
  where documented as defaulted, `published_at`, `closed_at`, `sync_status`,
  `sync_event_id`, `synced_at`, `source_version`, `event_id`, timestamps) are
  rejected with `400 INVALID_FIELD` when sent by a client on create or update.
- Multi-resource naming: `GET /<resources>`, `GET /<resources>/{id}`,
  `POST /<resources>`, `PATCH /<resources>/{id}`, `DELETE /<resources>/{id}`.
  `DELETE` archives an unreferenced draft; business objects are never
  physically deleted.
- Actions are `POST` endpoints on `/{id}/<action>` paths.
- Headers:

| Header | Direction | Meaning |
| --- | --- | --- |
| `X-Tenant-ID` | request | Optional tenant selection hint; the server resolves the caller tenant from server-side memberships. A unique membership resolves automatically, multiple memberships require a matching verified hint, and an unverified or conflicting hint is rejected rather than silently ignored. Agent task bindings ignore the hint except to reject a conflicting value. |
| `Idempotency-Key` | request (writes) | Required on every write. Opaque string, 1–255 characters. |
| `If-Match` | request (writes on resources) | Current `rev` as an integer, optionally quoted; weak validator prefixes (`W/`) are rejected with `400 INVALID_FIELD`. |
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
| `INVALID_FIELD` | 400 | no | Malformed JSON or non-object body, unknown field, missing required field or invalid type, invalid pagination or cursor for the current context, `If-Match` missing or invalid, invalid enum value, scope change after a master record was synced, invalid transition request, or ambiguous/unverified human tenant selection (`field=X-Tenant-ID`). |
| `UNAUTHENTICATED` | 401 | no | Missing or invalid credentials; revoked, expired, or stale-epoch task binding. |
| `DENIED` | 403 | no | Authenticated but not authorized; authenticated human with no valid tenant membership; legacy tenant mode; platform admin action outside the read-only audit view; suspended tenant; inactive membership; inactive agent; restricted guest on a collection route; target outside agent delegation scope on a collection/create route. |
| `HUMAN_REQUIRED` | 403 | no | Agent principal attempts a human-only action on an object the caller can read. |
| `NOT_FOUND` | 404 | no | Object missing, hidden because the caller lacks read permission on its object, object target outside the agent delegation scope or restricted-guest tenant access, cross-tenant target, cross-tenant requested scope, or a tenant-selection hint that conflicts with the caller's verified tenant/task binding. Missing and hidden objects return identical responses. |
| `REV_CONFLICT` | 409 | no | `If-Match` does not equal the current resource `rev`. |
| `KEY_REUSED` | 409 | no | `Idempotency-Key` reused with a different request fingerprint. |
| `HANDOVER_LOCKED` | 409 | no | Mutation blocked by an in-flight handover. |
| `BASELINE_REQUIRED` | 409 | no | Operation requires a confirmed baseline. |
| `MERGE_REQUIRED` | 409 | no | Patch/temporary release cannot close until merge-back is complete. |
| `GATE_PENDING` | 409 | no | Close/archive blocked by an unfinished required stage gate. |
| `INVALID_EDGE` | 422 | no | State transition not allowed by the template edge set, operation on an archived/terminal resource, or handover creation on an edge that does not require a handover. |
| `SCOPE_MISMATCH` | 422 | no | Association or request scope does not cover the target scope, or requested scope is not contained in the authorized scope. Only evaluated after the caller has read access to the target object. |
| `ROLE_UNMAPPED` | 422 | no | Required role has no resolvable assignee. |
| `ROLE_FORBIDDEN` | 422 | no | Resolved assignee lacks permission for the role. |
| `EVIDENCE_REQUIRED` | 422 | no | Required proof or evidence is missing. |
| `RATE_LIMIT` | 429 | yes | Rate limit exceeded. |
| `SYNC_UNAVAILABLE` | 503 | yes | Sync dependency unavailable. |
| `INTERNAL` | 500 | yes | Unexpected server failure, including a policy store read failure that stops authorization. |

### 2.2 Pagination

- Query parameters: `limit` (default 50, range 1–500) and `cursor` (opaque,
  issued by the server as `next_cursor`; an empty string means the last page).
- A cursor is bound to the request path, the caller's context tenant (resolved
  request/object scope tenant, then identity tenant, then `X-Tenant-ID`), and
  every tenant/scope/filter parameter except `cursor` and `limit`. Changing a
  filter, scope, or context tenant while reusing a cursor returns `400
  INVALID_FIELD` with `field=cursor`.
- Malformed or tampered cursors return `400 INVALID_FIELD`.
- List endpoints authorized at object level (`GET /attachments`) filter items
  individually before paginating so an item the caller cannot read is never
  counted or returned.

#### Text search (`q`)

List endpoints `GET /requirements`, `/epics`, `/solutions`, `/stories`,
`/iterations`, `/releases`, `/baselines`, and `/changes` accept an optional
single `q` query parameter:

- `q` is trimmed and limited to 128 Unicode characters after trimming. A
  repeated `q`, or a value over the limit, returns `400 INVALID_FIELD`
  (`field=q`).
- An empty `q` lists the candidates in scope unchanged.
- A complete UUID matches the resource `id` exactly only and never matches
  display fields.
- Any other text matches a case-insensitive literal substring of the `id` or
  the resource display fields: `title` (requirements), `title`/`code` (epics),
  `no`/`tag`/`type` (solutions), `title` (stories), `name` (iterations),
  `name`/`number` (releases), `no`/`target` (baselines), and `reason`
  (changes). SQL implementations parameterize the value and escape `%`, `_`,
  and `\` so wildcards are literal; both stores apply the same matching.
- `q` is intersected with existing permission, scope, and query filters
  before pagination, with stable ordering and the UUID `id` tiebreak. `limit`
  defaults to 50 and accepts 1–500; `cursor` is bound to the query
  fingerprint (including `q`) and invalid `limit`/`cursor` values return `400
  INVALID_FIELD`.
- `GET /baselines` and `GET /changes` keep their legacy unpaginated response
  when `q` is absent. When `q` is present (including `q=`, an explicit empty
  candidate search) they apply pagination and cursor handling ordered by
  `created_at ASC, id ASC`.

## 3. Authentication, identity, and scope

### 3.1 Credentials

All endpoints share one authentication path for humans and agents. The
existing platform authentication middleware sets the principal; `collabv1`
resolves it to an `Identity` through `Directory.ResolveIdentity`.

| Principal | Credentials | Result |
| --- | --- | --- |
| Human | session cookie, session bearer, PAT, MCP OAuth token | `TenantID` resolved from server-side memberships, `UserID == EffectiveUserID`, `ActorType=user`, source from the credential type. |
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

Caller tenant resolution (`Directory.ResolveIdentity`):

- **Agent**: the task token's server-verified binding fixes the caller tenant.
  The hint is ignored for selection; a non-empty hint that conflicts with the
  binding is rejected with `404 NOT_FOUND`, audited under the binding tenant
  with `cross_tenant: true` and unverified-selection metadata.
- **Human credential binding priority**: current platform session, PAT, and
  MCP credentials do not carry a human tenant binding or server-selected
  tenant in `middleware.Principal`. If a verified binding/server-selected
  tenant is available in a future credential, it takes precedence and must
  still match a valid membership. With no such binding, resolution uses
  server-side membership rows (`tenant_membership`; `removed` and `left`
  excluded).
- Exactly one valid membership resolves automatically.
- Multiple valid memberships require a matching `X-Tenant-ID` hint. Omitting
  the hint, or supplying a hint that is not a valid membership, returns `400
  INVALID_FIELD` with `field=X-Tenant-ID`; no tenant is chosen arbitrarily and
  the event is recorded in platform-level security audit.
- A caller with exactly one valid membership and a non-matching hint is a
  cross-tenant impersonation/conflict: return `404 NOT_FOUND`, record the
  denial under the known caller tenant with `cross_tenant: true`, and include
  `unverified_selection: true`, `selection_reason`, and `field: "X-Tenant-ID"`
  in metadata without recording the hinted foreign identifier.
- A human with no valid membership returns `403 DENIED`; membership-query
  failure or platform-admin lookup failure returns `500 INTERNAL` and never
  falls back to trusting the hint or to tenant resolution.
  These events are recorded in platform-level security audit (`category:
  "collab_security"`, empty `TenantID`, no target/scope identifiers,
  `reason`, `error_code`, optional `unverified_selection`/`field`, `method`,
  and route-template `path`).
- Platform administrators keep an independent global, read-only audit
  perspective unless the request carries an `X-Tenant-ID` hint matching one of
  their active (`removed` and `left` excluded) tenant memberships. With a
  matching hint the request resolves to a tenant-scoped user identity
  (`actor_type=user`, platform-admin privilege not active), so normal tenant
  and workspace role permissions, cross-tenant isolation, object hiding, and
  audit attribution apply. Without a matching hint the platform audit identity
  applies and never inherits a tenant from memberships or hints.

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

Object routes (`ScopeFromResource`): the resource loader loads the object by ID
globally across the domain and supplies its authoritative scope. A loader must
not pre-filter by caller visibility; the authorizer decides visibility from the
loaded object's real scope. If the caller also supplies a requested visibility
scope (body or query), it is evaluated only after visibility and read access: a
different tenant returns `404 NOT_FOUND` and a scope that does not cover the
resource scope returns `422 SCOPE_MISMATCH`.

Exception: on `PATCH /iterations/{id}` and `PATCH /releases/{id}` the body
`scope` field is the target new scope of the object (section 6.3), not a
requested visibility scope; a visibility scope for those routes is supplied
only through query parameters. The loaded target also supplies the scopes of
associated edges that the new scope must cover.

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
3. Target resolution. On object routes the loader resolves the target by ID
   globally across the domain; it must not pre-filter by the caller's
   visibility. A loader miss records a desensitized denial audit and returns
   `404 NOT_FOUND`. On collection and create routes the caller-supplied scope is
   validated (`400 INVALID_FIELD` on an invalid scope).
4. Authorization, in this order for an object route:
   1. Tenant mode is enabled (`403 DENIED` otherwise).
   2. Platform administrator branch (below).
   3. Cross-tenant target (`404 NOT_FOUND`, audited).
   4. Scope access checks (below).
   5. Visibility: evaluate the read permission for the target resource on the
      object's real scope. A policy store failure returns `500 INTERNAL` and
      stops authorization. If the caller cannot read the object, return `404
      NOT_FOUND` and audit it; the action permission, human-only status, and
      requested scope are not evaluated.
   6. Human-only check for a readable object: an agent receives `403
      HUMAN_REQUIRED`, audited.
   7. Action permission check. A policy store failure returns `500 INTERNAL`
      and stops authorization; denial returns `403 DENIED`, audited.
   8. Requested-scope check, only for a readable, action-authorized object:
      an invalid requested scope returns `400 INVALID_FIELD`, a requested scope
      in another tenant returns `404 NOT_FOUND`, and a requested scope that
      does not cover the object's real scope returns `422 SCOPE_MISMATCH`; each
      denial is audited. A requested scope that is wider than the object's
      scope is allowed.
5. Idempotency lookup for writes (section 4). A replay is returned only after
   authorization has succeeded again, including dynamic transition and
   scope-change checks resolved from the current target state.
6. `If-Match` check for resource writes.
7. Handler, then idempotency completion on 2xx or release otherwise.

A collection or create route validates the requested scope, then runs the same
platform-admin, tenant, access, human-only, and permission checks against that
scope before idempotency.

Tenant mode disabled (`TenantModeOn` false) closes the domain with `403
DENIED`.

Access requires: an active tenant; active tenant membership (or a restricted
guest treated by the existing authz kernel rules, which cannot access
tenant-scope data: collection routes return `403 DENIED`, while object routes
hide the target with `404 NOT_FOUND` and a desensitized audit); for
workspace/project scopes, an existing workspace with a role and workspace
content read access; for project scopes, project membership/lead/visibility per
`authz.CanAccessProject`. Tenant or workspace mismatch returns `404 NOT_FOUND`.

Agent delegation:

- The target tenant must equal the agent identity tenant (`404 NOT_FOUND`).
- The agent row must exist and be active (`403 DENIED`).
- The agent's configured scope must cover the target: tenant scope covers its
  tenant, workspace scope covers that workspace's scope, project scope covers
  that project only. Personal agents have no collaboration-domain scope. On
  collection/create routes an out-of-scope target returns `403 DENIED`; on
  object routes it is hidden with `404 NOT_FOUND` and a desensitized audit.
- The agent must hold an explicit allow for the permission and the effective
  user must also be allowed (explicit or default). Agents never receive default
  role grants.
- A deny policy wins over every allow and default.

Human-only actions: `baseline.confirm`, `change.decide`, `gate.vote`,
`acceptance.decide`, `acceptance.user_confirm`. Agents receive `403
HUMAN_REQUIRED` only when the target object is readable by that caller.

Dynamic permission mappings, applied after the guard resolves the target and
before authorization:

- `POST /acceptances/{id}/decide` replaces `acceptance.decide` with
  `acceptance.user_confirm` when the loaded acceptance has `Subtype ==
  "user_final"` or `Kind == "user_final"` (section 7).
- `POST /iterations/{id}/transition` replaces `iteration.update` with
  `iteration.reopen` when the iteration is currently `completed` or `cancelled`
  and the requested target state differs from the current state. The public
  guard applies this mapping before idempotency replay, not only the authorizer
  helper. A passed authorization is audited with `phase: "authorized"`; an
  actual 2xx mutation is audited with `phase: "applied"`, `from_state`,
  `to_state`, and `reopen: true` only after the idempotency, `If-Match`, and
  handler steps succeed. A stale rev or handler failure never records an
  applied reopen. Release transitions keep `release.update`.
- `PATCH /iterations/{id}` and `PATCH /releases/{id}` require an independent
  scope-change key in addition to the update authorization when the request
  body includes `scope` (section 8.3). The guard treats that body scope as the
  target new scope, not a requested visibility scope. After primary update
  authorization it runs the scope-change chain: old-scope visibility and
  authorization, new-scope validation and same-tenant check, sync lock,
  new-scope authorization, and associated-edge coverage. Authorization and
  applied outcomes are audited with distinct `phase` metadata and are checked
  before idempotency replay.

Object visibility rules:

| Situation | Result |
| --- | --- |
| Object ID does not exist | `404 NOT_FOUND`; audited as a loader miss |
| Object exists but the caller lacks read permission on its object | `404 NOT_FOUND`; audited |
| Object exists but is outside the agent delegation scope or restricted guest tenant access | `404 NOT_FOUND`; audited; collection routes keep `403 DENIED` |
| Object is hidden and the request carries a scope in another tenant or a scope that does not cover the object | `404 NOT_FOUND`; audited; requested scope not evaluated |
| Hidden human-only object requested by an agent without read access | `404 NOT_FOUND`; audited |
| Readable human-only object requested by an agent | `403 HUMAN_REQUIRED`; audited |
| Readable object, caller lacks the action permission | `403 DENIED`; audited |
| Readable object, caller has the action permission, requested scope does not cover the object | `422 SCOPE_MISMATCH`; audited |
| Cross-tenant object or cross-tenant requested scope | `404 NOT_FOUND`; audited |
| Missing permission on a collection route | `403 DENIED`; audited |
| Unknown permission key | `403 DENIED`; audited |

Thus the same caller without read permission receives the same response for a
non-existent ID, a hidden object with a non-covering requested scope, and a
hidden human-only object: `404 NOT_FOUND`.

Platform administrator identity (when no matching `X-Tenant-ID` membership
context resolves a tenant-scoped user identity, as defined in §3.1): by default
only human `audit.read` is permitted (a read-only audit view) and is audited as
`success`. Every other action, including `audit.export`, returns `403 DENIED`
and is audited. This default is pending an explicit platform-level
configuration decision and is isolated in one branch of
`Authorizer.authorizePlatformAdmin`.

Audit records:

- Denials, scope denials, loader misses, and reopen/scope-change outcomes are
  written to the audit sink with category `collab`, actor type and ID, target
  type (and desensitized target metadata), result, reason code, request trace
  ID, and a desensitized metadata map.
- Metadata always includes `scope_kind`, `method`, and route-template `path`
  (for example `/api/collab/v1/requirements/{id}`), never the concrete URL with
  object IDs. Agent identities add `agent_id`, `effective_user_id`, and
  `task_id`.
- Cross-tenant denials are recorded under the caller's resolved/verified tenant
  with `cross_tenant: true`; the record clears the original `TargetID`, scope
  key, workspace/project fields, and any extra metadata carrying foreign
  identifiers. `X-Tenant-ID` never changes attribution. Tenant-selection
  conflicts record `unverified_selection: true`, `selection_reason`, and
  `field: "X-Tenant-ID"` without the hinted foreign identifier.
- Loader misses and hidden objects use the same target desensitization: both
  normalize to the trusted caller tenant scope (`scope_kind: "tenant"`), clear
  `TargetID`/workspace/project/scope key, keep the inferred resource
  `TargetType`, and therefore produce identical audit shape as well as
  identical `404 NOT_FOUND` responses. Loader miss never guesses
  `cross_tenant`.
- Static association rejections write a `collab` `denied` audit record with
  `Action` set to the operation or associated-read permission
  (`iteration.create`, `iteration.update`, `iteration.scope_change`,
  `release.create`, `release.update`, `release.scope_change`, `epic.read`,
  `epic.create`, `baseline.read`, `requirement.read`, `solution.create`,
  `story.create`, `story.update`, or `attachment.create`) and metadata
  `relation` identifying the rejected association (`requirement`, `baseline`,
  `content`, `parent`, `edge`, `epic`,
  `iteration`, or `release`), plus `field` when the rejection is exposed as a
  field error. Same-tenant scope or readability rejections keep the caller's
  requested scope and target object only; they never include the related
  object ID, its hidden scope key, or its workspace/project identifier.
  Cross-tenant association rejections follow the `cross_tenant` rules above:
  `reason_code` is `not_found`, `cross_tenant: true` is set, `TargetID`,
  workspace/project fields, and foreign identifiers are cleared. Rejections
  still roll back all master, association, revision, event, outbox, and
  content writes. Failures already rejected by the initial loader, object
  authorization, or requested-scope check keep their single existing denial
  audit and are not duplicated by an association audit. Read-side filtering of
  associated IDs that are hidden or outside the requested scope on list,
  detail, and write responses does not emit a rejection audit.
- Events without trusted tenant attribution use the platform-level security
  audit: category `collab_security`, empty `TenantID`, no target/scope
  identifiers, attempted action, actor, result `denied`, selection reason as
  `ReasonCode`, and metadata `reason`, `error_code`, optional
  `unverified_selection`/`selection_reason`/`field`, `method`, and
  route-template `path`.
- A policy store read failure emits an `INTERNAL` denial audit and returns
  `500 INTERNAL`; it never falls back to default role grants and never reaches
  the handler or an idempotency replay.
- Reopen audits distinguish `phase: "authorized"` (authorization passed) from
  `phase: "applied"` (handler completed with 2xx); only the applied record
  includes `from_state`, `to_state`, and `reopen: true`. Scope-change audits
  likewise distinguish `phase: "authorized"` from `phase: "applied"` and include
  the old and new scope keys and the count of validated associated edges;
  locked and cross-tenant scope-change denials include `locked`, `synced`, and
  `cross_tenant` metadata as applicable without foreign identifiers.

## 4. Idempotency and optimistic concurrency

- Every write (`POST` except `POST /resolve`, `PATCH`, `PUT`, `DELETE`)
  requires a non-empty `Idempotency-Key` of at most 255 characters after
  trimming whitespace.
- Authorization always runs before idempotency lookup and replay. A replay
  never grants access the caller no longer has.
- The idempotency namespace is the delegation key
  `tenant_id ⊕ agent_id ⊕ effective_user_id ⊕ task_id` (NUL-separated): the
  tenant of the authorized scope, the agent id (empty for humans), the
  effective user id (the acting user for agents), and the task id (empty for
  humans). An agent acting for a different effective user or under a different
  task has an independent namespace and cannot read or replay another
  delegation's response. A human and an agent with the same effective user are
  also independent. Audit records for agent actions carry the same
  `agent_id`, `effective_user_id`, and `task_id` fields.
- Fingerprint = SHA-256 of the identity delegation key, HTTP method, path, and
  raw request body. The raw body is used byte-for-byte.
- Same namespace, key, and fingerprint: replay the stored status, body, and
  `Content-Type`, set `Idempotent-Replayed: true`, and set the response trace
  header for the current request. The stored JSON body, including its original
  `trace_id`, is replayed unchanged. Replay does not re-run the handler and
  does not re-check `If-Match`, so a timed-out write can be retried with its
  original key even after `rev` advanced. The same delegation can replay it
  again later; another effective user or task using the same key and body gets
  a fresh execution, not the stored response.
- Same namespace, key, and different fingerprint: `409 KEY_REUSED` with
  `field=Idempotency-Key`.
- Only 2xx handler results are stored. Non-2xx results release the key so the
  caller can correct the request and retry. Authorization failures, policy
  store failures, `If-Match` failures, and handler errors never enter the
  replay store.
- For the PostgreSQL-backed store, the request-key reservation, stored result,
  handler database writes, and applied audit commit in one request transaction
  before the response is flushed. A failure before commit rolls back the
  reservation and partial writes together, so a retry with the same key, body,
  and original `If-Match` re-executes instead of returning `409 KEY_REUSED`.
  After commit, another server instance replays the stored response without
  re-running the handler, incrementing attempts again, or duplicating audit.
  Inner store transactions run as savepoints: an inner failure rolls back its
  partial writes while key release and denial audit remain committable in the
  outer transaction. Non-2xx responses still release the key.
- `If-Match` is required on resource writes. Missing, non-integer, or
  weak-prefixed (`W/`) values return `400 INVALID_FIELD`
  (`field=If-Match`) and release the key. A stale
  value returns `409 REV_CONFLICT` and releases the key. Callers reload the
  resource, diff, and retry.

## 5. Domain enums

| Group | Values | Input ownership |
| --- | --- | --- |
| Handover action | `accept`, `reject`, `revoke`, `remind` | Human/agent decision input |
| Handover status | `pending`, `partially_accepted`, `accepted`, `rejected`, `revoked` | System-derived from decisions |
| Gate vote | `pass`, `return`, `reject` | Human input |
| Acceptance kind | `stage_acceptance`, `final_acceptance`, `user_final` | Creation input |
| Acceptance result | `pending`, `passed`, `returned`, `exempt`, `rejected` | `passed`, `returned`, and `rejected` are human decision inputs. `pending` is the initial system-generated state; `exempt` is system-generated. Humans cannot submit `pending` or `exempt`. `rejected` is a contract-level extension enum aligned with the implementation FSM (see section 6.12). |
| Iteration status | `plan`, `in_progress`, `completed`, `cancelled` | Transition input validated by state rules; leaving `completed` or `cancelled` requires `iteration.reopen` |
| Release kind | `major`, `patch`, `temp` | Creation input |
| Release status | `plan`, `in_development`, `pending_publish`, `published`, `closed`, `cancelled` | Transition input validated by state rules; non-terminal releases can be cancelled |
| Merge-back status | `pending`, `merged`, `verified` | `pending` is the system initial value; `merged` and `verified` are recorded from execution-side merge evidence |
| Sync status | `pending`, `success`, `failed`, `skipped_stale` | System-managed |
| Solution type | `product`, `tech` | Creation input |
| Story type | `user_story`, `enabler_story` | Creation input |
| Requirement state (default set) | `draft`, `clarifying`, `reviewing`, `to_baseline_confirm`, `baselined`, `handing_over`, `in_development`, `accepting`, `done`, `closed` | Transition input validated by the pinned template and guards |
| Template default state values | same codes as the requirement state set; templates may override codes but must keep a state equivalent to baseline-confirmed | Template configuration |
| Template version state | `draft`, `active`, `archived` | System-managed lifecycle. Creation starts in `draft`; `POST /templates/{id}/activate` moves `draft` to `active`; `DELETE /templates/{id}` archives a `draft` version and `POST /templates/{id}/archive` moves an `active` version to `archived`. Only `draft` versions may be edited; `active` versions are immutable; `archived` is terminal (no edits, activation, or re-archiving). Only `active` versions resolve, so archiving an active version stops its resolution and falls back to the highest remaining active version in the same scope or the nearest wider scope. |
| Template field type | `text`, `textarea`, `number`, `date`, `select`, `multiselect`, `user`, `boolean` | Template configuration input |
| Gate countersign mode | `all`, `any`, `sequential` | Template configuration input; defaults to `all` |
| Gate return target | `current`, `previous` | Template configuration input; defaults to `current` |
| Receiver scope kind | `user`, `agent` | Template configuration input; required when an edge requires handover |
| Acceptance return target | `resubmit` or the `stage` of one of the template's configured gates | Template configuration input; defaults to `resubmit` |

Built-in requirement fields that every template may reference: `title` (`text`),
`goal` (`textarea`), `scope` (`textarea`), `acceptance_criteria` (`textarea`),
`constraints` (`textarea`), `priority` (`text`), `owner` (`user`), and
`expected_at` (`date`). Custom fields cannot redefine these keys. A State
designates exactly one `initial` state and exactly one `baseline_confirmed`
state (not `terminal`, and distinct from `initial`); every state must be
reachable from `initial` through configured edges and every non-terminal state
must have an outgoing edge.

The default iteration duration is 3 weeks (`DefaultIterationWeeks`).

`POST /acceptances/{id}/decide` accepts only `passed`, `returned`, or
`rejected` from a human principal. System processes set `pending` on creation
and may set `exempt` when an acceptance is exempted by template rules; a client
that submits `pending` or `exempt` receives `400 INVALID_FIELD` (`field=result`).
System-generated transitions are recorded as events so clients can refresh
state without fabricating a decision.

## 6. Request and payload shapes

This section defines field types, required rules, and payload shapes for each
slice. The shared type rules are in section 1: UUIDs are canonical lowercase,
timestamps are RFC 3339 UTC, arrays are `[]` rather than `null`, and unknown
fields are rejected. Unless a field is marked optional or nullable, it is
required and non-null. Server-managed fields (`id`, `rev`, `event_id`,
`source_version`, `sync_status`, `sync_event_id`, `synced_at`, timestamps)
are rejected when sent by a client.

Shared value shapes:

| Type | Fields |
| --- | --- |
| `Scope` | `kind` (`tenant`, `workspace`, `project`), `tenant_id` uuid, `workspace_id` uuid (required for workspace/project, absent for tenant), `project_id` uuid (required for project, absent for tenant/workspace) |
| `Proof` | `type` (`file`, `link`, `text`, `commit`, `pr`, `test`, `run`), `ref` string (1–2048 characters; attachment UUID, URL, commit SHA, PR UUID, run UUID, or text reference), `note` string optional |
| `SubjectRef` | `kind` (`requirement`, `epic`, `story`), `id` uuid |
| `Receiver` | `kind` (`user`, `agent`), `id` uuid |
| `ReleaseContentRef` | `kind` (`baseline`, `change`, `story`, `fix`, `iteration`), `id` uuid |
| `MasterRef` | A master record reference in a sync event: `entity_id` uuid, `source_version` int ≥ 1, `updated_at` date-time |

### 6.1 Slice request summary

| Slice | Request fields | Result |
| --- | --- | --- |
| 01, 02 | `templates(scope, type, fields, states, edges, gates, acceptances)`; `templates/{id}/activate`; `templates/{id}/archive`; `requirements(scope, type, title, owner, priority, values, roles)`; `requirements/{id}/transition(to, comment, receivers, values)`; `notes(kind, body, file_ref)` | Template versions move `draft` → `active` or `archived`, and `active` → `archived` (stopping effective resolution and falling back to the highest remaining same-scope active version or the nearest wider scope); only active versions resolve. `GET /templates` defaults to `view=effective` (project → workspace → tenant inheritance, nearest scope with the highest active version per type) and accepts `view=versions` or `state=draft\|active\|archived` for one exact scope. Template version is pinned; transition validates allowed edges and writable fields. Requirement list accepts `view=all\|participating\|created\|pending\|stale` and authorizes each item. |
| 03 | `requirements/{id}/reviews(result, opinion)`; `baselines(snapshot, target, proof)`; `baselines/{id}/confirm(proof)`; `changes(from_id, reason, delta, impact, kind)`; `changes/{id}/decide(result, proof)` | Baseline confirmation issues `baseline_id`, `no`, and `event_id` after passing review/template/confirmer gates. Change approval atomically supersedes the source baseline, creates the replacement baseline, moves the pointer, and emits `demand.baseline.confirmed`; stale or concurrent approval returns `409 REV_CONFLICT` with no writes. Rejection keeps the current baseline pointer. Responses include `allowed_actions` computed for the actual caller and human-only rules. |
| 04 | `orgs(name)`; `orgs/{id}/members(user, role, rank, primary)`; `bindings(scope, org, role, mode)`; `requirements/{id}/nominations/{role}(users)`; `resolve(scope, req, stage, role, executors)` | Nomination read/replace returns `{role, users, rev}`. Resolve returns `{users, source, mode, blocked_reason, policy_rev, exempt, allow_basis}`. |
| 05 | `policies(scope, action, subject_kind, subject_id, effect)`; `iterations(scope, name, goal, requirement_ids, start_at, end_at)`; `releases(scope, number, name, kind, parent, main, target, must_merge, content)`; `iterations/{id}/transition(to, reason)`; `releases/{id}/transition(to, reason)` | Returns master data and sync status. Iteration `goal` defaults to `""`, `requirement_ids` to `[]`, and `end_at` to three weeks after `start_at`. Release `name` defaults to `""`. `requirement_ids` and `content` replace as whole arrays; `parent` cannot be detached. A scope change on PATCH is checked by the independent scope-change key and locked after sync. |
| 06, 07 | `GET sync`; `sync/{event}/retry(reason)`; `GET execution/iterations`; `GET execution/releases`; `execution/releases/{id}/merge(source, target, commit, pr, status, proof)` | Retry returns `202` with the original `event_id`. Execution projections distinguish `master` and `local` fields and carry `stale` / `stale_reason`. Merge returns missing gate items. |
| 08, 09 | `epics(baseline, owner, followers)`; `solutions(epic, type, no, tag, reason, file)`; `solutions/{id}/activate(reason)`; `stories(epic, solution_refs, type, owner, criteria, custom)`; `stories/{id}/links(issue, iteration, release, primary)`; `stories/{id}/dispatch(assignee, stage)` | Pinned references, stale-reference marker, issue/run lookup links, dispatch result; execution-side bindings carry projection ids only. |
| 10 | `handovers(subject, to_state, receivers, comment)`; `handovers/{id}/decide(action, reason)` | Decision supports `accept`, `reject`, `revoke`, `remind`; returns remaining recipients, source state, and handover status. |
| 11, 12 | `gates(scope, subject, stage, proof, actual_executor_user_id)`; `gates/{id}/vote(result, reason, return_to, proof)`; `gates/{id}/reopen(proof, actual_executor_user_id)`; `acceptances(scope, subject, key, kind, name, criteria, assignee, assignees, roles, proof)`; `acceptances/{id}/decide(result, reason, opinion, proof)` | Stage gates freeze the pinned template gate config and resolved human role-group roster, enforce pinned stage order and `all`/`any`/`sequential` countersign within every role group, support current/previous return with superseded rework rounds, actual-executor separation-of-duties with satisfiability checks and explicit override recording the actual checker and basis, whole-gate template exemption after evidence validation, pause/reopen when checker eligibility changes, and the EX-16 effective-round close/archive guard. Gate decisions return result, actual human actor, round, source, and next executable stage; human decisions submit `pass`/`return`/`reject`; `pending`, `partially_passed`, `passed`, `returned`, `rejected`, `exempt`, `paused`, and `superseded` are gate states (`pending`, `exempt`, `paused`, and `superseded` system-generated). Acceptance records are independent rows with configurable zero or more stage acceptances, final overall fallback resolution, and a separate user final confirmation; acceptance human decisions submit `passed`, `returned`, or `rejected`. See section 6.11 for stage-gate behavior and section 6.12 for acceptance behavior. |
| 13, 14 | `GET events?entity&since&format`; `GET context?task_id&as_of`; `GET notices`; `notices/{id}/read` | Timeline or authorized export; task context `{principal, refs, relations, valid_at}`; read state. Events are immutable; there is no update route. |

### 6.2 Baseline confirmation, handover, and common examples

Baseline confirmation (`POST /baselines/{id}/confirm`, resource write, requires
`If-Match`):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `proof` | request | `Proof` | yes | Human confirmation evidence. |
| `baseline_id` | response | uuid | yes | Confirmed baseline ID. |
| `requirement_id` | response | uuid | yes | Requirement the baseline belongs to. |
| `no` | response | int | yes | Baseline sequence number within the requirement, starting at 1. |
| `target` | response | string | yes | Handover target state recorded in the baseline. |
| `event_id` | response | uuid | yes | Stable ID of `demand.baseline.confirmed`. |
| `confirmed_at` | response | date-time | yes | Confirmation time. |

```json
{
  "proof": {
    "type": "file",
    "ref": "77777777-7777-4777-8777-777777777777",
    "note": "Signed baseline record"
  }
}
```

Response:

```json
{
  "data": {
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "no": 3,
    "target": "handing_over",
    "event_id": "66666666-6666-4666-8666-666666666666",
    "confirmed_at": "2026-12-27T10:00:00Z"
  },
  "allowed_actions": ["view", "history"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Handover create (`POST /handovers`, body scope):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `scope` | request | `Scope` | yes | Handover scope; must cover the subject scope. |
| `subject` | request | `SubjectRef` | yes | Source requirement/epic/story; source object is locked while in flight. |
| `to_state` | request | string | yes | Target state; must be allowed for the subject template. |
| `receivers` | request | `Receiver[]` | yes | At least one distinct recipient; each recipient must be eligible under `receiver_scope`. `roles` and `user_ids` restrict only `kind=user` recipients (both must match when both are present); `kind=agent` is accepted only when `kinds` includes `agent` and both `roles` and `user_ids` are empty. |
| `comment` | request | string | no | Optional initiator comment. |
| `id`, `scope`, `rev`, `source_state`, `status`, `remaining_receivers`, `created_by`, `created_at`, `updated_at` | response | mixed | yes | `status` is a `HandoverStatus` value; `remaining_receivers` lists recipients who have not decided. |

Handover decide (`POST /handovers/{id}/decide`, resource write, requires
`If-Match`):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `action` | request | `HandoverAction` | yes | `accept`, `reject`, `revoke`, or `remind`. |
| `reason` | request | string | conditional | Required for `reject` and `revoke`; optional for `accept` and `remind`. |
| `id` | response | uuid | yes | Handover ID. |
| `status` | response | `HandoverStatus` | yes | Recomputed status. |
| `source_state` | response | string | yes | Source object state; remains unchanged unless all recipients accept. |
| `to_state` | response | string | yes | Requested target state. |
| `remaining_receivers` | response | `Receiver[]` | yes | Recipients still pending; empty when all accepted or the handover is terminated. |
| `action` | response | `HandoverAction` | yes | Applied action. |
| `decided_by` | response | uuid | yes | Acting user or agent. |
| `decided_at` | response | date-time | yes | Decision time. |
| `event_id` | response | uuid | yes | Event emitted for the decision. |

Create request:

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "subject": {"kind": "requirement", "id": "11111111-1111-4111-8111-111111111111"},
  "to_state": "handing_over",
  "receivers": [
    {"kind": "user", "id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"},
    {"kind": "agent", "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"}
  ],
  "comment": "Handover to development"
}
```

Decide request:

```json
{
  "action": "accept",
  "reason": "Scope and baseline reviewed"
}
```

Decision response:

```json
{
  "data": {
    "id": "33333333-3333-4333-8333-333333333333",
    "status": "partially_accepted",
    "source_state": "baselined",
    "to_state": "handing_over",
    "remaining_receivers": [
      {"kind": "agent", "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"}
    ],
    "action": "accept",
    "decided_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "decided_at": "2026-12-27T10:15:00Z",
    "event_id": "66666666-6666-4666-8666-666666666661"
  },
  "allowed_actions": ["remind", "revoke"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Handover state machine, locking, and decision rules (slice 10 / T-10a):

- Statuses are `pending` (created, no accept yet), `partially_accepted` (at
  least one accept while others are pending), and terminal `accepted`,
  `rejected`, or `revoked`. A partial accept keeps the subject's original state
  and lock; `/decide` also returns `rev`, `receivers` (per-recipient decisions),
  `close_reason`, and `remind_count` alongside the contract fields above.
- One active (`pending` or `partially_accepted`) handover per subject is
  enforced by the partial unique index; concurrent creates on the same subject
  serialize on the requirement row and the loser receives
  `409 HANDOVER_LOCKED`. Creating locks the source requirement
  (`handover_lock_id`) and bumps its `rev`; while locked, requirement edits,
  transitions, and archive are rejected with `409 HANDOVER_LOCKED`, and
  handover create on the same subject is rejected too. Recipients are frozen
  at creation: this slice exposes no recipient add/edit/delete endpoint, and
  T-10b provides no recipient editing entry point while an order is in flight.
  Receiver IDs are not checked for existence or membership against the real
  directory in this slice (isolated environment with simulated identities;
  unified real-directory validation is a separate follow-up task). Requirement
  lists expose `handover_locked` and `handover_id`, and
  `handover_pending=true|false` filters by the lock; the initiator may `revoke`
  an in-flight order to unlock the subject.
- Only a frozen recipient whose own decision is still `pending` may `accept` or
  `reject` a handover, matching the actor kind (`user`/`agent`) and ID. Only
  the initiator may `revoke` or `remind`, matching both the initiator kind and
  ID: a user and an agent sharing the same UUID are distinct actors, so a
  same-UUID agent does not see the order in `view=initiated`, is not offered
  initiator `allowed_actions`, and receives `403 DENIED` for `remind`/`revoke`
  without any business change. Both `reject` and `revoke` require a
  non-blank `reason`; accepted recipients remain accepted records.
- `accept` when other recipients are pending moves the handover to
  `partially_accepted` and notifies only the initiator. The final `accept`
  atomically advances the requirement to `to_state`, applies the frozen
  candidate title/owner/priority/values, writes a `transition` note from the
  handover comment, releases the lock, marks the handover `accepted` with
  `accepted_at`/`closed_at`, and notifies the initiator and human recipients.
- `reject` terminates the whole order (RV-08 default): the subject stays in its
  original state, the lock is released (requirement `rev` advances), pending
  recipients become `invalidated`, previously accepted recipients are kept, and
  a new handover order is required to retry. `revoke` behaves the same way for
  the initiator (no terminal transition, pending recipients invalidated).
- `remind` is rate-limited per handover (`HandoverRemindCooldown`, one minute)
  and returns `429 RATE_LIMITED` inside the cooldown; it increments
  `remind_count`, records `last_reminded_at`, notifies pending human recipients,
  and keeps the handover active and the subject locked.
- Concurrent decisions at the same `If-Match` revision serialize on the
  handover row; exactly one final accept or revoke wins and the other returns
  `409 REV_CONFLICT` without partial writes.
- `GET /handovers` supports scope query parameters, `view=all|pending|initiated`
  (`pending` shows active orders awaiting the caller's decision; `initiated`
  shows orders created by the caller matching both caller kind and ID),
  optional `status`,
  `subject_kind` (`requirement`/`epic`/`story`), `subject_id` /
  `requirement_id`, `active=true|false`, and pagination, with per-item
  `handover.read` authorization.
- `allowed_actions` on a handover is empty for terminal statuses; for active
  orders it lists `remind`/`revoke` for the initiator (matching both kind and
  ID) and `accept`/`reject` for a pending recipient (gated by
  `handover.decide`).
- Each create and decision action appends a `handover.*` event on the subject
  stream (`requirement:<id>`, source `demand`), writes a webhook outbox row and
  per-recipient `notice` rows for human users, and records a desensitized audit
  action (`handover.create`, `handover.accept`, `handover.reject`,
  `handover.revoke`, `handover.remind`). Agent recipients and initiators are
  not written to `notice`; they observe the event/outbox stream and
  `GET /handovers?view=pending`, with T-14a integration confirmation tracked
  separately.

Example create request, `POST /requirements` with `Idempotency-Key: 4c1b...`:

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "type": "feature",
  "title": "Add audit export",
  "owner": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
  "priority": "high",
  "values": {},
  "roles": []
}
```

Example resolve request and response (`POST /resolve`, no `Idempotency-Key`
required because it is read-only):

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "req": "11111111-1111-4111-8111-111111111111",
  "stage": "S2",
  "role": "tech_manager",
  "executors": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"]
}
```

```json
{
  "data": {
    "users": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
    "source": "requirement",
    "mode": "all",
    "blocked_reason": null,
    "policy_rev": 7,
    "exempt": false,
    "allow_basis": "resolved"
  },
  "allowed_actions": [],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Resolve is read-only: it accepts no `Idempotency-Key` or `If-Match` and returns
`200` for an allowed resolution or `422` for a blocked one. Request fields:
`scope` (resolved target scope), `req` (requirement UUID), `stage` (non-empty
stage key), `role` (non-empty role key), and optional `executors` (explicit
requirement/task assignee UUIDs, highest priority). Request bodies may not set
`exempt` or `permission`; exemption comes only from trusted server-side gate
configuration.

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `users` | response | uuid[] | yes | Selected human assignees in deterministic order; empty only when `exempt` is true. |
| `source` | response | string | yes | `requirement` (explicit executors or stored nominations), `project`, `workspace`, `tenant` (scope binding), `exempt`, or `none` on a blocked audit. |
| `mode` | response | string | yes | `primary`, `all`, `any`, or `sequential`. `primary` returns the unique primary member (or requires exactly one candidate for explicit assignees/nominations); `all`/`any`/`sequential` return the candidate set in rank/id order and let the caller apply the voting/ordering policy. A stage gate configuration may override the binding mode. |
| `blocked_reason` | response | string or null | yes | `null` on `200`; blocked resolutions return `422` with `ROLE_UNMAPPED` (message contains `角色未分配`) or `ROLE_FORBIDDEN` (message contains `候选人员无权限`). |
| `policy_rev` | response | int | yes | Effective authorization policy revision for the tenant at resolution time. |
| `exempt` | response | bool | yes | `true` only when trusted gate configuration explicitly marks the stage check exempt; responses then carry `source=exempt`, `allow_basis=exempt`, and empty `users`. |
| `allow_basis` | response | string | yes | `resolved` for a mapped, RBAC-checked resolution; `exempt` for an explicit exemption. |

Requirement nominations (`GET/PUT /requirements/{id}/nominations/{role}`)
persist the ordered requirement-level candidate list used when no explicit
preview executors are supplied:

```json
{
  "users": [
    "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
  ]
}
```

```json
{
  "data": {
    "role": "tech_manager",
    "users": [
      "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"
    ],
    "rev": 1
  },
  "allowed_actions": [],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

`GET` requires `requirement.read`; `PUT` requires `requirement.update` and
requirement readability, and follows the requirement editing restrictions
(`400 INVALID_FIELD`, `field=state`, when the requirement is not editable).
`users` is an ordered, duplicate-free UUID array; an empty array revokes the
set. The response is `{role, users, rev}`. A role with no written set reads
back `users=[]` and `rev=0`; clearing preserves and advances the set revision.
`PUT` is a write: it requires `Idempotency-Key` and `If-Match` carrying the
current set revision, with stale revisions returning `409 REV_CONFLICT`.
Inside the store transaction the authoritative requirement scope, editability,
caller permissions and active tenant membership of every user are re-validated
before rows change, and a successful replacement is audited.

Resolve isolation runs before gate configuration, nominations or bindings are
read: the authoritative requirement is loaded from the server-side
`RequirementReader`, the caller must be able to read it (`requirement.read`),
the request scope must match the requirement scope exactly, and `binding.read`
is required for that scope. A missing reader fails closed with
`500 INTERNAL`; a missing or cross-tenant requirement returns `404 NOT_FOUND`;
same-tenant scope mismatches, including parent workspace or tenant scopes for a
project requirement, return `422 SCOPE_MISMATCH`; in all failure cases no
candidates or exemption are returned and gate configuration is not consulted.

Priority order is explicit `executors` (preview only; execution flows must
re-resolve without `executors` from trusted nominations/bindings), then stored
requirement nominations for the role, then the first active binding along
project → workspace → tenant. Trusted gate configuration may disable the
upward fallback chain so only the requested scope binding is considered.
Candidates are jointly checked against RBAC for the target scope using the
trusted operation action from gate configuration or the `ResolveForPermission`
caller: `gate.vote` (default), `acceptance.decide`,
`acceptance.user_confirm`, or `baseline.confirm`. Required permissions never derive from role names or
substrings; organization membership never grants access, and any candidate
lacking the permission blocks the whole resolution with a generic
`422 ROLE_FORBIDDEN` (`候选人员无权限`) that does not name the permission.

`policy_rev` is the tenant policy-set watermark at resolution time (highest row
revision, `0` when none). It is not a replayable snapshot; audit records
additionally carry `policy_count`, the sorted individual `policy_versions`, and
a deterministic `policy_fingerprint` over the full tenant policy set. Every
resolution attempt writes an audit record carrying `stage`, `role`,
`permission`, `policy_rev`, `policy_count`, `policy_versions`,
`policy_fingerprint`, `source`, `resolver` (`executors`, `nomination`,
`requirement_roles`, `binding`, `gate_config`), `mode`, `candidates`, `users`, `users_count`,
`forbidden_count`, `exempt`, and `allow_basis`. Audit records use the canonical
`audit_event.result` values: allowed resolutions (including explicit
exemptions) are written with `result="success"` and blocked branches with
`result="denied"`. Denied branches keep `users` empty and never expose
candidate identities. A failure to persist an audit record is logged with its
category, action, result and error so missing audit coverage is observable.

### 6.3 Iteration and release master data

`GET /iterations` and `GET /releases` support the shared `q` text search
(`name`; plus `number` for releases) with the same `limit`/`cursor` pagination
rules as other lists.

Iteration create (`POST /iterations`, body scope):

| Field | Direction | Type | Required | Default / rule |
| --- | --- | --- | --- | --- |
| `scope` | request | `Scope` | yes | Must be valid and covered by the caller's authorized create scope. |
| `name` | request | string | yes | 1–200 characters. |
| `goal` | request | string | no | 0–2000 characters; defaults to `""`. An explicit `null` is rejected with `400 INVALID_FIELD` (`field=goal`). |
| `requirement_ids` | request | uuid[] | no | Defaults to `[]`; explicit `null` and duplicate IDs are rejected (`400 INVALID_FIELD`, `field=requirement_ids`). Each reference is re-queried inside the create transaction (`RequirementTxReader` through the active transaction, locking the target row `FOR SHARE` until commit) for same tenant, scope containment, shared authorization, and requirement readability; archived requirements return `422 INVALID_EDGE`. A missing reader or missing transaction-locking capability fails closed with `500 INTERNAL` (no silent fallback to pool reads), and any failure rolls back the whole transaction. |
| `start_at` | request | date-time | yes | Iteration start. |
| `end_at` | request | date-time | no | Defaults to `start_at` plus three weeks (21 days); when present must be later than `start_at` and must not be `null`. |
| `id`, `scope`, `rev`, `name`, `goal`, `requirement_ids`, `start_at`, `end_at`, `state`, `source_version`, `sync_status`, `sync_event_id`, `synced_at`, `source`, `created_by`, `created_at`, `updated_at` | response | mixed | yes | `state` defaults to `plan`. `source` is `demand`. `source_version` starts at 1 and increases by 1 on each accepted master mutation. `sync_status` is a `SyncStatus` value: it returns to `pending` when a mutation emits a new sync event, while the first `synced_at` value is preserved permanently once execution succeeds and is never cleared by later edits or transitions. `sync_event_id` is the latest emitted planning event UUID. `synced_at` is `null` until execution succeeds. List, detail and write responses uniformly filter `requirement_ids` to references the caller can read and that still satisfy tenant and scope containment; a missing requirement reader fails closed with `500 INTERNAL` when a non-empty stored set must be filtered. |

Iteration PATCH (`PATCH /iterations/{id}`, resource write, requires
`If-Match` and `Idempotency-Key`):

- Editable request fields: `name`, `goal`, `requirement_ids`, `start_at`,
  `end_at`, and `scope`. Omitted fields stay unchanged; an explicit `null` is
  rejected with `400 INVALID_FIELD` (`field=<name>`) for every field.
- At least one editable field must be present. Unknown or server-managed fields
  are rejected with `400 INVALID_FIELD`.
- `requirement_ids` is replaced as a whole array; `[]` clears all
  associations. Duplicate IDs are rejected. Inside the update transaction
  (after the iteration lock and ownership/authorization recheck) the stored
  association set is re-read for readability and the replacement references are
  re-queried through the transaction, locking each target requirement row
  `FOR SHARE` until commit, for same tenant, scope containment, shared
  authorization, and requirement readability; archived requirements return
  `422 INVALID_EDGE`. A missing reader or missing transaction-locking
  capability fails closed (`500 INTERNAL`, never a silent pool fallback), and
  any failure rolls back the whole transaction. Replacement is rejected with
  `403 DENIED` when the stored association set is hidden or not fully readable
  by the caller, preventing accidental deletion of hidden references. List,
  detail and write responses filter out references the caller cannot read.
- When one PATCH changes `scope` and replaces `requirement_ids` in the same
  request, the in-transaction validator first checks that the new scope covers
  all stored edges, including requirement associations being removed and
  reverse release-content edges (new scope must cover every referenced
  requirement and every release referencing this iteration); only after that
  does it validate the replacement set. An old edge outside the new scope
  returns `422 SCOPE_MISMATCH` even when the replacement array is empty, and the
  entire transaction rolls back with no master, association, revision, event or
  outbox change.
- `scope` may only be changed before sync. Once `synced_at` is set (first
  successful sync) the public guard and the in-transaction recheck both reject
  the request with `400 INVALID_FIELD` (`field=scope`, reason "scope change is
  locked after sync") even for an authorized caller. Later ordinary edits and
  transitions keep `synced_at` set and only mark `sync_status=pending`; they
  never unlock a scope change. A rejected request leaves the master, child
  association rows, reverse edges, `rev`, events and outbox unchanged. There is
  no exception entry point; a future relaxation requires explicit user
  confirmation.
- The body `scope` is the target new scope, not a requested visibility scope;
  a visibility scope for this route uses query parameters. A scope change
  requires the independent `iteration.scope_change` key in addition to
  `iteration.update` authorization on the target. The guard checks the old
  scope visibility and permission, validates the new scope and same tenant
  (otherwise `404 NOT_FOUND`), checks the sync lock (`400 INVALID_FIELD`,
  `field=scope`), authorizes the new scope, and requires the new scope to
  cover every associated edge scope (otherwise `422 SCOPE_MISMATCH`). The
  in-transaction validator rechecks the row lock, revision CAS, old/new scope
  authorization, stored/replacement readability, reverse release content
  edges, and records the impact (requirements, content, parent, children);
  requirement rows read or replaced in the transaction are locked `FOR SHARE`
  until commit so a concurrent archive or ownership change must wait or
  conflict. It audits authorization (`phase: "authorized"`) and, after a 2xx
  handler, the applied outcome (`phase: "applied"`) with the old/new scope keys
  and the number of checked edges. A cross-tenant new scope or locked change is
  audited with desensitized metadata. On success the master increments `rev`
  and `source_version` and emits a new sync event.

Iteration transition (`POST /iterations/{id}/transition`, resource write,
requires `If-Match` and `Idempotency-Key`):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `to` | request | `IterationStatus` | yes | `plan`, `in_progress`, `completed`, or `cancelled`. Invalid edges return `422 INVALID_EDGE`. |
| `reason` | request | string | conditional | Required when leaving `completed` or `cancelled` for a different state; optional otherwise. |
| `id`, `scope`, `rev`, `state`, `source_version`, `sync_status`, `updated_at` | response | mixed | yes | Updated iteration master data. |

Leaving `completed` or `cancelled` to a different state is a reopen. The public
guard maps the operation to the dedicated `iteration.reopen` key instead of
`iteration.update`; holding only `iteration.update` returns `403 DENIED`, while
holding read plus `iteration.reopen` is sufficient even without
`iteration.update`. A passed authorization records `phase: "authorized"`; only
a 2xx handler records `phase: "applied"` with `from_state`, `to_state`, and
`reopen: true`, then increments `rev` and `source_version` and emits a
`planning.iteration.changed` event. A stale `If-Match` or handler failure does
not record an applied reopen. A deny policy for `iteration.reopen` wins over any
allow. Moving a terminal iteration to its current state does not reopen; a
non-terminal transition keeps `iteration.update`.

Iteration create request:

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "name": "Sprint 12",
  "goal": "Deliver the first planning increment",
  "requirement_ids": ["11111111-1111-4111-8111-111111111111"],
  "start_at": "2027-01-04T00:00:00Z",
  "end_at": "2027-01-25T00:00:00Z"
}
```

Iteration response:

```json
{
  "data": {
    "id": "44444444-4444-4444-8444-444444444444",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 1,
    "name": "Sprint 12",
    "goal": "Deliver the first planning increment",
    "requirement_ids": ["11111111-1111-4111-8111-111111111111"],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "plan",
    "source_version": 1,
    "sync_status": "pending",
    "sync_event_id": "66666666-6666-4666-8666-666666666673",
    "synced_at": null,
    "source": "demand",
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T10:30:00Z",
    "updated_at": "2026-12-27T10:30:00Z"
  },
  "allowed_actions": ["update", "transition", "archive"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Iteration reopen request (`POST /iterations/{id}/transition` after the
iteration is `completed` or `cancelled`):

```json
{
  "to": "in_progress",
  "reason": "Rollover work requires another active sprint"
}
```

Release create (`POST /releases`, body scope):

| Field | Direction | Type | Required | Default / rule |
| --- | --- | --- | --- | --- |
| `scope` | request | `Scope` | yes | Must be valid and covered by the caller's authorized create scope. |
| `number` | request | string | yes | 1–64 characters; unique within the tenant; duplicate returns `400 INVALID_FIELD` (`field=number`). |
| `name` | request | string | no | Independent release name, 0–200 characters; defaults to `""`. An explicit `null` is rejected with `400 INVALID_FIELD` (`field=name`). |
| `kind` | request | `ReleaseKind` | yes | `major`, `patch`, or `temp`. Immutable after create. |
| `parent` | request | uuid | conditional | Required for `patch` and `temp`; optional for `major`. When present, must reference a visible release in the same tenant, must not be the release itself, and must not create a parent cycle. Explicit `null` is rejected with `400 INVALID_FIELD` (`field=parent`). A `patch`/`temp` parent is its base release (normally a `major` release) and is carried into the sync event as the parent reference. |
| `main` | request | string | yes | Main branch name, 1–255 characters. |
| `target` | request | string | yes | Target branch name, 1–255 characters. |
| `must_merge` | request | bool | no | Defaults to `true` for `patch` and `temp`, and `false` for `major`. |
| `content` | request | `ReleaseContentRef[]` | yes | Array of content references; `[]` is allowed for an empty plan. Duplicate `(kind, id)` items are rejected (`400 INVALID_FIELD`, `field=content`). Every item of kind `baseline`, `change`, `story`, `fix`, or `iteration` is re-queried inside the create transaction for same tenant, scope containment and caller readability against its owning domain; transaction-aware domain readers must lock the target row (for example `FOR SHARE`) until commit, and a missing reader or missing transaction-locking capability fails closed (`500 INTERNAL`, no silent pool fallback). Any failure rolls back the whole transaction. |
| `id`, `scope`, `rev`, `number`, `name`, `kind`, `parent`, `main`, `target`, `must_merge`, `content`, `state`, `published_at`, `closed_at`, `source_version`, `sync_status`, `sync_event_id`, `synced_at`, `source`, `created_by`, `created_at`, `updated_at` | response | mixed | yes | `state` defaults to `plan`; `published_at` and `closed_at` are `null` until the corresponding transition; `source_version` starts at 1; `source` is `demand`; response `parent` is nullable and `name` is always a string (including `""`). `sync_status` returns to `pending` on each mutation; `synced_at` is set once by the first successful sync and preserved across later updates, transitions and archive. List, detail and write responses uniformly filter `parent` and `content` references by tenant/scope validity and caller readability. |

Release PATCH (`PATCH /releases/{id}`, resource write):

- Editable request fields: `number`, `name`, `parent`, `main`, `target`,
  `must_merge`, `content`, and `scope`. Omitted fields stay unchanged and an
  explicit `null` is rejected for every field. `kind` is immutable and rejected
  if sent.
- A `scope` change follows the same rules as iteration scope change with the
  independent `release.scope_change` key: the body `scope` is the target new
  scope (not a requested visibility scope), the guard requires target
  `release.update` authorization plus `release.scope_change` on old and new
  scopes, same tenant, all associated edge scopes covered (parent, child
  releases and every content reference kind), locked with `400
  INVALID_FIELD` (`field=scope`) after sync even for an authorized caller with
  no data change or new sync event, and audited with distinct `phase:
  "authorized"` and `phase: "applied"` records including old/new scope keys and
  the checked edge count. The in-transaction validator rechecks the row lock,
  revision CAS, old/new authorization, parent/child cycles, reverse content
  edges (including releases referencing an iteration) and records the impact
  (content, parent, children). When one PATCH changes `scope` and replaces
  `content` and/or `parent` in the same request, the new scope must first cover
  every stored edge: the stored parent release (the old parent, even when it is
  being replaced), the full stored content set (including entries being
  removed) and all child releases. Only after those old edges pass are the
  replacement content references and new parent validated. An old edge outside
  the new scope returns `422 SCOPE_MISMATCH` even when the replacement content
  array is empty, and the entire transaction rolls back with no master, content,
  revision, event or outbox change. Stored content must remain fully readable
  before replacement. Cross-tenant and locked attempts are audited
  with desensitized metadata. Release transitions keep `release.update`, never
  clear an existing `synced_at`, and set `sync_status=pending`. There is no
  exception entry point for post-sync scope changes.
- Changing `parent` replaces the parent UUID and validates visibility, same
  tenant, non-self, and no-cycle rules, inside the transaction under row locks.
  Replacing an existing parent also requires the stored parent to be readable
  (`403 DENIED` otherwise). For every release kind, sending `parent` as `null`
  or `""` returns `400 INVALID_FIELD` (`field=parent`); there is no detach
  operation, and omitting `parent` keeps the stored value. An unchanged stored
  parent keeps its tenant/scope containment edge even when the caller cannot
  read it, so unrelated edits do not fail; that parent reference is filtered
  from list, detail and write responses while the stored edge is preserved.
- `content` is replaced as a whole array; `[]` clears it. Every content item
  (`baseline`, `change`, `story`, `fix`, `iteration`) is resolved inside the
  update transaction through its authoritative owning-domain reader (iteration
  targets are locked and read in the same transaction with `FOR SHARE`;
  external transaction-aware readers must lock target rows until commit) and
  must exist in the same tenant, be covered by the release scope, and be
  readable by the caller; foreign-tenant or missing targets are hidden as `404
  NOT_FOUND`, uncovered scopes return `422 SCOPE_MISMATCH`, unreadable targets
  return `403 DENIED`, and a missing/failing owning-domain reader or missing
  transaction-locking capability fails closed (`500 INTERNAL`, no silent pool
  fallback). Replacement is rejected with `403 DENIED` when any stored content
  reference is hidden or can no longer be verified as readable, preventing
  accidental deletion of hidden references; all list, detail and write
  responses filter unreadable or unverifiable content while stored rows stay
  intact.

Release transition (`POST /releases/{id}/transition`, resource write):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `to` | request | `ReleaseStatus` | yes | `plan`, `in_development`, `pending_publish`, `published`, `closed`, or `cancelled`. Any non-terminal state (`plan`, `in_development`, `pending_publish`, `published`) may transition to `cancelled`; `closed` and `cancelled` are terminal; other moves follow the configured state edges and otherwise return `422 INVALID_EDGE`. |
| `reason` | request | string | no | Optional transition comment. |
| `id`, `scope`, `rev`, `state`, `published_at`, `closed_at`, `source_version`, `sync_status`, `updated_at` | response | mixed | yes | Updated release master data. `published_at` is set when entering `published`; `closed_at` is set when entering `closed`. |

Closing a release configured with `must_merge=true` checks complete merge-back
evidence for the release `main` branch (status `merged` or `verified`, matching
target, and commit/PR/proof present; otherwise `MERGE_REQUIRED`) and required
gates (`GATE_PENDING`). A stale execution projection also blocks close with
`MERGE_REQUIRED` until resynchronized. Release closing does not automatically
close related requirements or acceptances.

Release create request (a patch release with a parent and pinned content):

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "number": "1.2.0",
  "name": "Payments patch",
  "kind": "patch",
  "parent": "55555555-5555-4555-8555-555555555551",
  "main": "main",
  "target": "release/1.2.0",
  "must_merge": true,
  "content": [
    {"kind": "baseline", "id": "22222222-2222-4222-8222-222222222222"},
    {"kind": "change", "id": "88888888-8888-4888-8888-888888888888"},
    {"kind": "story", "id": "99999999-9999-4999-8999-999999999999"}
  ]
}
```

Release response:

```json
{
  "data": {
    "id": "55555555-5555-4555-8555-555555555555",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 1,
    "number": "1.2.0",
    "name": "Payments patch",
    "kind": "patch",
    "parent": "55555555-5555-4555-8555-555555555551",
    "main": "main",
    "target": "release/1.2.0",
    "must_merge": true,
    "content": [
      {"kind": "baseline", "id": "22222222-2222-4222-8222-222222222222"},
      {"kind": "change", "id": "88888888-8888-4888-8888-888888888888"},
      {"kind": "story", "id": "99999999-9999-4999-8999-999999999999"}
    ],
    "state": "plan",
    "published_at": null,
    "closed_at": null,
    "source_version": 1,
    "sync_status": "pending",
    "sync_event_id": "66666666-6666-4666-8666-666666666674",
    "synced_at": null,
    "source": "demand",
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T10:40:00Z",
    "updated_at": "2026-12-27T10:40:00Z"
  },
  "allowed_actions": ["update", "transition", "archive"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

### 6.4 Sync retry and execution projections

Sync retry (`POST /sync/{event}/retry`, write, requires `Idempotency-Key` and
`If-Match` carrying the sync record's current `rev`; the `{event}` path
parameter is a UUID):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `reason` | request | string | yes | 1–500 characters; stored on the sync record and audit. |
| `event_id` | response | uuid | yes | Original event ID; re-sent unchanged. |
| `original_event_id` | response | uuid | yes | Same value as the path `{event}`; equals `event_id`. A retry never creates a new event ID. |
| `status` | response | string | yes | `pending` for the accepted retry. |
| `attempt` | response | int | yes | Attempt count after this retry; at least 1. |
| `reason` | response | string | yes | Echo of the request reason. |
| `scheduled_at` | response | date-time | yes | When the retry was queued. |

Retry request:

```json
{
  "reason": "Retry after consumer outage"
}
```

Retry response (HTTP 202):

```json
{
  "data": {
    "event_id": "66666666-6666-4666-8666-666666666673",
    "original_event_id": "66666666-6666-4666-8666-666666666673",
    "status": "pending",
    "attempt": 2,
    "reason": "Retry after consumer outage",
    "scheduled_at": "2026-12-27T11:00:00Z"
  },
  "allowed_actions": [],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

`GET /sync` returns sync records with `event_id`, `rev`, `object_type`
(`iteration`, `release`, or other synced type), `object_id`, `event_type`,
`action` (string, optional), `target_state` (string, optional),
`source_version`, `status` (`SyncStatus`), `attempt`, `last_error` (string
nullable), and `updated_at`.

`GET /sync` list responses also include a required `permissions` object with
the authenticated caller's effective decisions for the exact request scope:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `permissions.sync.read` | bool | yes | Effective `sync.read` decision for the authenticated principal and exact request scope. |
| `permissions.sync.retry` | bool | yes | Effective `sync.retry` decision for the same principal and scope; `false` when `sync.read` is not effective. |

`permissions` is authoritative server metadata and clients must not derive
permissions from role names or client-side role checks. The server evaluates it
per request with the same decision kernel that enforces `sync.read` and
`sync.retry`: tenant mode, platform-admin audit-only default, tenant boundary,
directory access for the scope (tenant, workspace role, project access), agent
delegation scope and lifecycle, catalog constraints, deny-wins policies,
explicit grants, and default role grants (section 8.1). Scope admins receive
their normal defaults; agents receive no defaults and require an explicit agent
grant plus an effective-user decision; a matching deny overrides any allow and
default. Both keys are always present as booleans (`false`, never omitted).
Only these two booleans are returned; no policy rows, policy identifiers,
subjects, roles, or unrelated permission keys are exposed.

Evaluating the metadata is read-only: it writes no audit records and grants no
access. The server still authorizes each `GET /sync` and
`POST /sync/{event}/retry` independently; denials keep their existing status
codes and audit behavior. Before reading the list, `GET /sync` re-validates
`sync.read` for the exact scope, so a revocation or visibility change observed
during the request also returns the existing error with no `items` or
`permissions` and the existing single denial audit. When `sync.read` is not
effective on the requested scope, `GET /sync` returns the existing error
(`403 DENIED` for a readable scope without permission, or `404 NOT_FOUND` for a
hidden, cross-tenant, or cross-scope target) and no `permissions` object;
clients must treat both `sync.read` and `sync.retry` as false for that scope. A
failed metadata evaluation (for example an unavailable policy store) fails
closed with `500 INTERNAL` and no `permissions` object.
`POST /sync/{event}/retry` keeps its existing response shape and never carries
`permissions`.

Decisions are not cached server-side and may change between requests after
policy create/update/delete, membership, role, or agent delegation changes.
Clients re-request `GET /sync` when the identity or requested scope changes and
after a `403 DENIED` from `POST /sync/{event}/retry`, and must not reuse a
cached decision across identities, tenants, workspaces, or projects.

`action` is the normalized business action computed only from the immutable
planning event snapshot of the same `event_id` (never from current master
data, and without exposing the full event payload): `create` for raw
`created`, `change` for raw `updated`/`scope_changed` or `state_changed` whose
resulting state is neither a completion nor a cancellation, `complete` for
`state_changed` with iteration state `completed` or release state `closed`,
`cancel` for `state_changed` with state `cancelled`, and `archive` for raw
`archived`. `target_state` is the event snapshot's `master.state` (for example
`in_progress`, `published`, or `cancelled`). Both fields are omitted when the
record has no resolvable historical event snapshot (for example legacy records
or unknown event types); clients show the action as unknown in that case. The
action and target state of an earlier event never change when the object's
current state changes. `event_type` and all existing fields keep their
original meaning.

`GET /sync` list response:

```json
{
  "items": [
    {
      "event_id": "66666666-6666-4666-8666-666666666673",
      "rev": 1,
      "object_type": "iteration",
      "object_id": "44444444-4444-4444-8444-444444444444",
      "event_type": "planning.iteration.changed",
      "action": "create",
      "target_state": "plan",
      "source_version": 1,
      "status": "pending",
      "attempt": 0,
      "last_error": null,
      "updated_at": "2027-01-04T09:00:00Z"
    },
    {
      "event_id": "66666666-6666-4666-8666-666666666674",
      "rev": 1,
      "object_type": "release",
      "object_id": "55555555-5555-4555-8555-555555555555",
      "event_type": "planning.release.changed",
      "action": "cancel",
      "target_state": "cancelled",
      "source_version": 5,
      "status": "success",
      "attempt": 1,
      "last_error": null,
      "updated_at": "2027-01-08T09:00:00Z"
    }
  ],
  "next_cursor": "",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "permissions": {
    "sync.read": true,
    "sync.retry": false
  }
}
```

Retrying is idempotent: the same event ID and
new attempt are recorded without creating a duplicate object on the execution
side. A successful retry advances the sync record `rev`; a request carrying an
old `If-Match` value returns `409 REV_CONFLICT` without changing the record.
Idempotency results are stored atomically with the write's database mutations
and applied audit in the durable shared request-key store, so a replay with
the same key and body returns the original response across server instances
after commit or re-executes once after rollback, while a different body returns
`409 KEY_REUSED`. A denied retry does not auto-retry and is audited.

Worker lease fencing uses the monotonic `collab.outbox.rev` claim token, which
advances on every claim and manual retry and is never reset. `outbox.attempt`
(and `sync_record.attempt` with `attempt_offset`) remains the retry-cycle
budget and may reset to 0 on a manual retry; a stalled holder from an older
cycle cannot commit success, rejection, transient failure, or a notice even
when its old attempt value matches the new cycle.

Execution-side projections are read-only over source master data. They are
returned by `GET /execution/iterations` and `GET /execution/releases` as list
envelopes (`items`, `next_cursor`, `trace_id`) and split each item into:

| Field group | Fields | Mutability |
| --- | --- | --- |
| Shared | `id` uuid, `scope` `Scope`, `stale` bool, `stale_reason` string nullable, `sync_status` `SyncStatus` | Read-only projections. |
| Iteration `master` | `name`, `goal`, `requirement_ids` uuid[], `start_at`, `end_at`, `state` (`IterationStatus`), `source_version` int, `updated_at` date-time | Read-only; mirrors the latest applied source master. `requirement_ids` is filtered by caller readability; payloads emitted before v0.1.1 that omit `goal` or `requirement_ids` are read with the POST defaults (`""` and `[]`). |
| Iteration `local` | `story_ids` uuid[], `progress` `{total:int, done:int}` (both ≥ 0, `done` ≤ `total`) | Maintained by execution-side bindings; never written back to source master. |
| Release `master` | `number`, `name`, `kind`, `parent` uuid nullable, `main`, `target`, `must_merge`, `content` `ReleaseContentRef[]`, `state` (`ReleaseStatus`), `published_at` date-time nullable, `closed_at` date-time nullable, `source_version` int, `updated_at` date-time | Read-only; mirrors the latest applied source master. Payloads emitted before v0.1.1 that omit `name` are read with the POST default (`""`); `parent_refs` is unchanged and references remain permission-filtered on read surfaces. |
| Release `local` | `story_ids` uuid[], `progress` `{total:int, done:int}`, `acceptance_summary` `{result: AcceptanceResult, round:int ≥ 1, updated_at: date-time}`, `merge_back` `{status: MergeBackStatus, source:string, target:string, commit:string nullable, pr:uuid nullable, proof:Proof nullable, updated_at:date-time nullable}` | Maintained by execution-side deliveries, gates, and merge evidence; never written back to source master. Local fields do not overwrite any master field. |

Versioning, ordering, and staleness:

- Every master aggregate has a monotonically increasing integer
  `source_version`, starting at 1. Each accepted master mutation (update,
  state transition, scope change, archive) increments it by 1 in the same
  transaction that appends the planning event. A planning event carries the
  complete master record, its `source_version`, and parent references.
- Each event stream is `stream_id = <object_type>:<object_id>`, with a
  monotonic `seq` per stream. The event envelope has `schema_version: "v0.1"`.
  The business version is `source_version`; `seq` is the transport ordering
  counter. Events are immutable and append-only.
- A consumer applies an event only when its `source_version` is strictly
  greater than the projection's applied `source_version` and all lower `seq`
  values and parent dependencies are resolved. A duplicate event ID or an
  already processed `seq` is acknowledged without overwriting state and marked
  `skipped_stale` in the sync record. An equal/lower version is likewise
  acknowledged as `skipped_stale` once its sequence is contiguous; a lower
  version never replaces newer master data. If an equal/lower version arrives
  across a missing sequence, it waits as pending/`missing_event` and is skipped
  only after the gap closes. The consumer tracks contiguous processed `seq`
  independently from the applied master, so acknowledging a contiguous old
  event still advances the sequence cursor without changing master data, while
  a stale event across a gap never advances the cursor past the missing
  sequence. A missing sequence or unresolved parent/event reference leaves the
  projection `pending` and the item `stale: true` with a reason such as
  `missing_event` or `missing_parent`; the worker actively requests retry of
  the missing predecessor/parent delivery and retries use the original event
  ID. A projection whose applied event is still behind an already observed
  newer sequence/version remains `pending`/stale until the stream catches up.
- `stale` is `true` when the stored projection is behind the latest observed
  master version or a required reference is unresolved, with the cause in
  `stale_reason`; otherwise `stale` is `false` and `stale_reason` is `null`.
  Decisions and close/merge guards must treat a stale projection as needing
  refresh/retry, not as current master data.
- `sync_status` is `pending`, `success`, `failed`, or `skipped_stale`.
  `sync_event_id` on the master response is the event ID of the latest master
  mutation; `synced_at` is set when `success` is recorded for that event. A
  pending `missing_event`/`missing_parent` delivery that exhausts its retry
  cycle is quarantined: the sync record is `failed`, the outbox row is `dead`,
  a notice is emitted, the projection is `failed`, and the matching demand
  master row is marked `sync_status=failed` only when that event is still its
  `sync_event_id`.
- Parent references are derived from the master fields: an iteration event has
  no release parent; a release event includes `parent` (when present) and its
  `content` references grouped by kind.
  Completion, cancellation, and archival are all delivered as changed events
  with a new `source_version`; there is no separate delete event.
- Iteration requirement references are validated at sync consumption against
  the requirement's current confirmed baseline. An unconfirmed or missing
  baseline rejects the event permanently with `BASELINE_REQUIRED`, leaves no
  projection, and records the reason; retrying the original event after the
  baseline is confirmed succeeds and records the confirmed baseline version
  reference. Plans with no requirement references are not subject to this
  gate. Release content references without a trusted owning-domain resolver
  fail closed and are audited without writing projection content.
- All requirement, parent-release, and release-content references are
  validated before any missing-sequence or parent-dependency placeholder is
  written. An out-of-order first event for a new object with a cross-tenant,
  missing, unbaselined, or unverifiable reference is rejected immediately on
  first consumption with `status=failed`, outbox `dead`, and a denial audit,
  and leaves no projection row; invalid `requirement_ids`, `parent_id`, or
  `content` associations are never persisted while waiting for a predecessor.

Execution iteration projection:

```json
{
  "items": [
    {
      "id": "44444444-4444-4444-8444-444444444444",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "master": {
        "name": "Sprint 12",
        "start_at": "2027-01-04T00:00:00Z",
        "end_at": "2027-01-25T00:00:00Z",
        "state": "in_progress",
        "source_version": 3,
        "updated_at": "2027-01-04T09:00:00Z"
      },
      "local": {
        "story_ids": ["99999999-9999-4999-8999-999999999999"],
        "progress": {"total": 4, "done": 2}
      },
      "stale": false,
      "stale_reason": null,
      "sync_status": "success"
    }
  ],
  "next_cursor": "",
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Execution release projection:

```json
{
  "items": [
    {
      "id": "55555555-5555-4555-8555-555555555555",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "master": {
        "number": "1.2.0",
        "kind": "patch",
        "parent": "55555555-5555-4555-8555-555555555551",
        "main": "main",
        "target": "release/1.2.0",
        "must_merge": true,
        "content": [
          {"kind": "baseline", "id": "22222222-2222-4222-8222-222222222222"},
          {"kind": "change", "id": "88888888-8888-4888-8888-888888888888"},
          {"kind": "story", "id": "99999999-9999-4999-8999-999999999999"}
        ],
        "state": "in_development",
        "published_at": null,
        "closed_at": null,
        "source_version": 4,
        "updated_at": "2027-01-06T09:00:00Z"
      },
      "local": {
        "story_ids": ["99999999-9999-4999-8999-999999999999"],
        "progress": {"total": 4, "done": 2},
        "acceptance_summary": {
          "result": "pending",
          "round": 1,
          "updated_at": "2027-01-06T09:00:00Z"
        },
        "merge_back": {
          "status": "pending",
          "source": "feature/1.2",
          "target": "main",
          "commit": null,
          "pr": null,
          "proof": null,
          "updated_at": null
        }
      },
      "stale": false,
      "stale_reason": null,
      "sync_status": "success"
    }
  ],
  "next_cursor": "",
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Merge-back recording (`POST /execution/releases/{id}/merge`, resource write,
requires `If-Match` and `Idempotency-Key`):

| Field | Direction | Type | Required | Rule |
| --- | --- | --- | --- | --- |
| `source` | request | string | yes | Source branch, 1–255 characters. |
| `target` | request | string | yes | Target trunk branch, 1–255 characters. |
| `commit` | request | string | conditional | Commit SHA, 7–64 hex characters; required when `status` is `merged` or `verified`. |
| `pr` | request | uuid | conditional | PR ID; required when `status` is `merged` or `verified`. |
| `status` | request | `MergeBackStatus` | yes | `pending`, `merged`, or `verified`. |
| `proof` | request | `Proof` | conditional | Required when `status` is `merged` or `verified`. |
| `release_id`, `merge_back`, `missing_gate_items`, `required_merge_satisfied` | response | mixed | yes | `merge_back` is the updated local object; `missing_gate_items` is an array (never null) of `{gate_id: uuid, stage: string, status: string, reason: string}`; `required_merge_satisfied` is a status-level hint true when `must_merge` is false or the merge status is `merged`/`verified`; close and acceptance checks additionally require `target == main` and complete evidence and must not rely on this hint alone. |

Merge request:

```json
{
  "source": "feature/1.2",
  "target": "main",
  "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
  "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
  "status": "merged",
  "proof": {
    "type": "pr",
    "ref": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
    "note": "Merged to main and verified by CI"
  }
}
```

Merge response:

```json
{
  "data": {
    "release_id": "55555555-5555-4555-8555-555555555555",
    "merge_back": {
      "status": "merged",
      "source": "feature/1.2",
      "target": "main",
      "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
      "pr": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
      "proof": {
        "type": "pr",
        "ref": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
        "note": "Merged to main and verified by CI"
      },
      "updated_at": "2027-01-20T09:00:00Z"
    },
    "missing_gate_items": [],
    "required_merge_satisfied": true
  },
  "allowed_actions": ["verify", "view"],
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Merge-back and local-field behavior:

- The merge write is scoped to the caller's release and requires a fresh
  execution release projection (`source_version` matching the demand master
  with no pending/stale reason). A missing or stale projection rejects the
  write with `503 SYNC_UNAVAILABLE` and no merge evidence, event, or master
  mutation; retry after sync catches up.
- Merge-back state is monotonic (`pending → merged → verified`); a downgrade
  returns `422 INVALID_EDGE`. `merged` and `verified` require a valid commit
  SHA, PR UUID, and `Proof`; failed validation or precondition checks leave
  `collab.merge_back`, the local projection, events, and demand masters
  unchanged. `If-Match` carries the release master `rev` and is not advanced by
  merge writes.
- Merge evidence is stored in the execution-owned `collab.merge_back` row and
  mirrored to `local.merge_back` on the release projection in the same
  transaction. Each accepted change appends one immutable
  `delivery.merge.changed` event with `source="execution"` on the
  `release:<id>` stream and its own per-source `seq`; no demand planning event
  is appended and demand release fields are never overwritten. The event
  payload's `source_version` is the merge record `rev` (1, 2, 3, ... for
  successive writes on the same release), not the release master
  `source_version`, so it advances on each pending/merged/verified update while
  the release master version stays unchanged. Event `story_id`/`issue_id` are
  resolved from an active (non-archived) story linked to the release and its
  primary issue link; either is `null` when no active story/primary issue
  exists. `commit`/`pr_id`/`proof` are `null` only for `pending`. The merge
  transaction takes the per-`(tenant, source, stream)` advisory lock first and
  the per-target release story-binding advisory lock second, before locking the
  release projection row, matching the sync worker lock order.
- The optional `ReleaseGateReader` is evaluated before the merge-back write; a
  reader failure returns an error and leaves no merge row, local projection
  change, event, or master mutation. Merge-back writes, the local mirror,
  `delivery.merge.changed`, and the successful idempotency result share the
  request transaction, so a failure before completion rolls back all of them;
  retrying the same `Idempotency-Key` after a failure executes once and emits
  one event, and replay of a completed key returns the stored response without
  appending another event.
- `must_merge` close guards and the release acceptance pre-check (for
  acceptance slices) require `merge_back.status` in `merged`/`verified` with
  valid evidence and `merge_back.target` equal to the release `main` branch; an
  incomplete or mismatched merge returns `409 MERGE_REQUIRED` on close and
  `blocked_reason` `merge_required` or `merge_back_mismatch` on pre-check. An
  optional `ReleaseGateReader` supplies unfinished required execution gate items
  (`gates_pending`), and a stale/unavailable projection blocks pre-check with
  `projection_stale`.
- Local `story_ids` and `progress` on iteration and release projections are
  derived from unarchived linked stories (`collab.work_link`) sorted by story
  ID, with `done` counting stories whose `progress >= 100`. Story link,
  progress/state update, and archive writes acquire transaction-scoped
  PostgreSQL advisory locks keyed by tenant, object type, and target ID for the
  affected targets in a deterministic order (sorted iteration IDs, then sorted
  release IDs), then lock the matching projection rows in the same order before
  mutating and aggregating links in a new statement. Sync workers and merge
  writes acquire the same per-target advisory lock before locking or creating a
  projection row, so first projection creation and concurrent story mutations
  serialize even when no projection row exists yet and story bindings are
  preserved under either commit order. Lock order is projection before planning
  master, matching merge writes and sync workers. All writes preserve master
  fields and unrelated local keys. Local `acceptance_summary`
  is updated only through the acceptance-slice service method
  (`RecordReleaseAcceptanceSummary`) and is never written back to the demand
  master.
- Pre-existing local projection keys survive planning resyncs. A synced
  iteration or release whose derived story fields were never managed and that
  has no link history keeps pre-existing local values; once story fields have
  been managed (or link rows exist), the worker recomputes only
  `story_ids`/`progress`—including resetting them to `[]`/`{total:0,done:0}`
  after all linked stories are archived or unlinked—while preserving
  `acceptance_summary` and `merge_back`.

### 6.5 Execution-side return payloads

Execution-side return events are append-only summaries for demand-side
visibility. They carry pinned baseline references and issue/run/PR links,
never modify source master data, and never trigger reverse writes. The mapping
from story to epic to requirement is read-only. If a baseline is no longer
current in the demand side, the returned summary keeps its pinned baseline ID
and is marked stale by the consumer; it is not silently re-pinned. Missing
test evidence is reported as a missing item (`test_evidence: []`). Each return
payload increments `source_version` for its aggregate and is delivered with a
stable event ID; consumers apply the same idempotent, source-version ordering
rules described above.

`delivery.progress.changed` payload:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `story_id` | uuid | yes | Story stable ID. |
| `epic_id` | uuid | yes | Parent epic stable ID. |
| `requirement_id` | uuid | yes | Requirement stable ID. |
| `baseline_id` | uuid | yes | Baseline pinned by the story. |
| `iteration_id` | uuid nullable | yes | Linked iteration projection ID, or `null`. |
| `release_id` | uuid nullable | yes | Linked release projection ID, or `null`. |
| `issue_id` | uuid | yes | Main issue ID. |
| `run_id` | uuid nullable | yes | Latest run ID, or `null`. |
| `pr_id` | uuid nullable | yes | Latest PR ID, or `null`. |
| `state` | string | yes | Execution-side story state. |
| `progress` | int | yes | 0–100. |
| `test_evidence` | `Proof[]` | yes | May be empty; an empty array signals missing test evidence. |
| `source_version` | int | yes | ≥ 1, monotonically increasing per story. |

`delivery.acceptance.changed` payload:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `acceptance_id` | uuid | yes | Acceptance record ID. |
| `requirement_id` | uuid | yes | Requirement stable ID. |
| `baseline_id` | uuid | yes | Pinned baseline ID. |
| `story_id` | uuid nullable | yes | Story ID, or `null` for requirement-level acceptance. |
| `acceptance_kind` | `AcceptanceKind` | yes | `stage_acceptance`, `final_acceptance`, or `user_final`. |
| `round` | int | yes | ≥ 1. |
| `result` | `AcceptanceResult` | yes | `pending` and `exempt` are system-generated; `passed`, `returned`, and `rejected` are human decisions. |
| `decided_by` | uuid nullable | yes | Acting human user for human decisions; `null` for system-generated `pending` or `exempt`. |
| `source` | string | yes | Decision source label (for example `stage`, `final`, `user_final`). |
| `proof` | `Proof` nullable | yes | Required for human decisions; may be `null` only for system-generated pending/exempt events. |
| `source_version` | int | yes | ≥ 1, monotonically increasing per acceptance. |

`delivery.merge.changed` payload:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `release_id` | uuid | yes | Release projection ID. |
| `baseline_ids` | uuid[] | yes | Pinned baseline IDs for the release content; may be empty. |
| `story_id` | uuid nullable | yes | Active (non-archived) linked story ID, or `null` for a release-level merge or when no active link exists. |
| `issue_id` | uuid nullable | yes | Primary issue ID of the active linked story, or `null` when there is no active story or primary issue link. |
| `pr_id` | uuid nullable | yes | PR ID; required for `merged`/`verified`, may be `null` for `pending`. |
| `source` | string | yes | Source branch. |
| `target` | string | yes | Target branch. |
| `commit` | string nullable | yes | Commit SHA (7–64 hex characters); required for `merged`/`verified`, may be `null` for `pending`. |
| `status` | `MergeBackStatus` | yes | `pending`, `merged`, or `verified`. |
| `proof` | `Proof` nullable | yes | Merge evidence; required for `merged`/`verified`, may be `null` for `pending`. |
| `source_version` | int | yes | ≥ 1; equals the merge record `rev` and increases by 1 for each accepted merge-back write on that release. |

Full event samples for planning and delivery payloads are in section 10.

### 6.6 Template configuration

A template version configures one requirement type's workflow data. Template
creation requires `template.create` on the requested scope (admin or project
lead by default, or an explicit grant); reads require `template.read`;
`PATCH /templates/{id}` and `POST /templates/{id}/activate` require
`template.update`; `DELETE /templates/{id}` (draft archiving) and
`POST /templates/{id}/archive` (active-version deactivation) require only
`template.archive`. These write grants are checked independently, and an
explicit policy deny takes precedence. Configuration content is validated by
the handler; invalid configurations are rejected with `400 INVALID_FIELD`
(or `422 INVALID_EDGE` for lifecycle failures on immutable or non-draft
versions), never persisted.

Configuration object shapes:

| Object | Fields |
| --- | --- |
| `FieldDef` | `key` slug (1–64 chars, custom fields only), `label` string (defaults to key, max 200), `type` from the field-type enum, `required` boolean, `default` optional typed value, `options` array (required non-empty and unique for `select`/`multiselect`, absent for other types) |
| `StateDef` | `code` slug, `name` string (1–200), `initial` boolean, `terminal` boolean, `baseline_confirmed` boolean, `editable_fields` array of known fields, `visible_fields` array of known fields (when non-empty, `editable_fields` must be a subset) |
| `ReceiverScope` | `kinds` array of `user`/`agent` (required when the edge requires handover), `roles` optional role codes, `user_ids` optional canonical UUIDs; `roles` (assigned role users) and `user_ids` restrict only `kind=user` recipients, and when both are present a user must satisfy both. An agent recipient is allowed only when `kinds` includes `agent` and both `roles` and `user_ids` are empty. |
| `EdgeDef` | `from` and `to` state codes (distinct; `from` non-terminal), `label` optional string, `required_fields` and `editable_fields` arrays of known fields (`required_fields` must be a subset of `editable_fields`), `defaults` object of known fields to typed values, `comment_required` boolean, `handover_required` boolean, `receiver_scope` optional object (required when `handover_required` is true; must be absent/empty otherwise) |
| `GateDef` | `stage` matching `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$` (unique per template), `name` optional string, `enabled` boolean (default true), `roles` array (non-empty when enabled), `countersign_mode` enum (default `all`), `evidence_required` boolean, `allow_exempt` boolean, `separation_of_duties` boolean (default true), `handover_required` boolean, `return_to` enum (default `current`) |
| `AcceptanceDef` | `key` slug (unique per template), `name` optional string, `kind` from the acceptance-kind enum, `roles` and/or `assignees` arrays (at least one non-empty for `stage_acceptance`; `final_acceptance` and `user_final` may omit both to use server resolution rules in section 6.12), `criteria` string (1–4000), `evidence_required` boolean, `return_to` (`resubmit` or a configured gate stage; default `resubmit`) |

The transition matrix is the `edges` set: at least one edge is required, each
pair `(from, to)` is unique, and only configured edges are allowed when a
requirement transitions. Template configuration also accepts an optional
top-level `story_state_linkage` object mapping story state slugs to epic state
slugs (both matching `^[a-z][a-z0-9_-]{0,63}$`, at most 100 entries, defaults to
`{}`); keys and values are trimmed during validation and duplicate keys after
trimming are rejected with `400 INVALID_FIELD` (`field=story_state_linkage`).
It configures story-to-epic state linkage (§6.10). `fields`, `states`,
`edges`, `gates`, and `acceptances` are always arrays in responses (never
`null`), and `story_state_linkage` is always an object (never `null`). `PATCH`
accepts any subset of `name`, `fields`, `states`, `edges`, `gates`,
`acceptances`, and `story_state_linkage`,
merges the provided sections with the current configuration, revalidates the
complete result, and increments `rev`; it never allows a `draft` to become
`active` without the activation endpoint. `POST /templates/{id}/activate`
accepts an empty body and moves a `draft` version to `active`; once active,
the version is immutable. `DELETE /templates/{id}` archives only a `draft`
version and `POST /templates/{id}/archive` accepts an empty body or `{}` and
moves an `active` version to `archived`; both retain the version for history.
`archived` is terminal: archived versions no longer participate in effective
resolution and cannot be edited, activated, or archived again. Calling
`POST /templates/{id}/archive` on a `draft` or `archived` version, or
`DELETE /templates/{id}` on an `active` or `archived` version, returns
`422 INVALID_EDGE`; `POST /templates/{id}/activate` on a non-draft version
also returns `422 INVALID_EDGE`. Archiving an active version does not rewrite
requirements pinned to that version.

Create request (`POST /templates`, body scope). `POST /templates/default`
(body scope, permission `template.create`) is the authorized runtime entry for
the default S1–S5 workflow template described in section 6.12. It validates the
requested exact scope and creates a draft then activates it atomically with an
advisory lock and unique-version retry: the first call returns `201` with the
active template, and repeated or concurrent calls for the same exact scope
return `200` with the existing active template unchanged, without creating a
new version or audit success record. It does not inspect inherited
wider-scope templates. Unauthorized callers receive `403 DENIED` and no
template or audit success record.

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "11111111-1111-4111-8111-111111111111",
    "workspace_id": "22222222-2222-4222-8222-222222222222",
    "project_id": "33333333-3333-4333-8333-333333333333"
  },
  "type": "requirement",
  "name": "Default requirement workflow",
  "fields": [
    {
      "key": "estimate",
      "label": "Estimate",
      "type": "number",
      "required": false,
      "default": 3
    }
  ],
  "states": [
    {
      "code": "draft",
      "name": "Draft",
      "initial": true,
      "terminal": false,
      "baseline_confirmed": false,
      "editable_fields": ["title", "estimate"],
      "visible_fields": ["title", "estimate"]
    },
    {
      "code": "baselined",
      "name": "Baselined",
      "initial": false,
      "terminal": false,
      "baseline_confirmed": true,
      "editable_fields": ["title"],
      "visible_fields": ["title", "estimate"]
    },
    {
      "code": "done",
      "name": "Done",
      "initial": false,
      "terminal": true,
      "baseline_confirmed": false,
      "editable_fields": [],
      "visible_fields": ["title", "estimate"]
    }
  ],
  "edges": [
    {
      "from": "draft",
      "to": "baselined",
      "label": "Confirm baseline",
      "required_fields": ["title"],
      "defaults": {"estimate": 5},
      "editable_fields": ["title"],
      "comment_required": false,
      "handover_required": false
    },
    {
      "from": "baselined",
      "to": "done",
      "label": "Complete",
      "required_fields": ["title"],
      "defaults": {},
      "editable_fields": ["title"],
      "comment_required": true,
      "handover_required": true,
      "receiver_scope": {
        "kinds": ["user", "agent"],
        "roles": ["owner"]
      }
    }
  ],
  "gates": [
    {
      "stage": "baseline_review",
      "name": "Baseline review",
      "enabled": true,
      "roles": ["reviewer"],
      "countersign_mode": "all",
      "evidence_required": false,
      "allow_exempt": true,
      "separation_of_duties": true,
      "handover_required": false,
      "return_to": "current"
    }
  ],
  "acceptances": [
    {
      "key": "final",
      "name": "Final acceptance",
      "kind": "user_final",
      "roles": [],
      "assignees": ["44444444-4444-4444-8444-444444444444"],
      "criteria": "All acceptance criteria verified with evidence.",
      "evidence_required": true,
      "return_to": "baseline_review"
    }
  ]
}
```

Create/update/activate/archive response (`201 Created` for create, `200 OK`
otherwise; `allowed_actions` is the intersection of lifecycle actions for the
version state and the caller's effective permissions: a `draft` may include
`update` and `activate` (both require `template.update`) and `archive`
(requires `template.archive`) in that order; an `active` version includes
`archive` only when the caller has `template.archive`, otherwise `[]`; an
`archived` version always returns `[]`; configuration arrays are abbreviated
here and echo the normalized request values):

```json
{
  "data": {
    "id": "55555555-5555-4555-8555-555555555555",
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333333"
    },
    "type": "requirement",
    "name": "Default requirement workflow",
    "version": 1,
    "state": "draft",
    "fields": [
      {
        "key": "estimate",
        "label": "Estimate",
        "type": "number",
        "required": false,
        "default": 3
      }
    ],
    "states": [
      {
        "code": "draft",
        "name": "Draft",
        "initial": true,
        "terminal": false,
        "baseline_confirmed": false,
        "editable_fields": ["title", "estimate"],
        "visible_fields": ["title", "estimate"]
      }
    ],
    "edges": [
      {
        "from": "draft",
        "to": "baselined",
        "required_fields": ["title"],
        "defaults": {},
        "editable_fields": ["title"],
        "comment_required": false,
        "handover_required": false
      }
    ],
    "gates": [],
    "acceptances": [],
    "rev": 1,
    "created_by": "66666666-6666-4666-8666-666666666666",
    "updated_by": "66666666-6666-4666-8666-666666666666",
    "created_at": "2026-12-27T10:00:00Z",
    "updated_at": "2026-12-27T10:00:00Z"
  },
  "allowed_actions": ["update", "activate", "archive"],
  "trace_id": "trace-template-example"
}
```

Version allocation is automatic: each new template in one `(tenant, scope,
type)` receives the next integer `version` starting at 1; activation never
changes the version number. `GET /templates/{id}` returns the same `data`
shape with `allowed_actions` filtered by the caller's effective permissions
using the same lifecycle and permission rules.

Effective list (`GET /templates` with query scope, for example
`scope_kind=project&tenant_id=...&workspace_id=...&project_id=...`; `view`
defaults to `effective`; configuration arrays are abbreviated in this
example):

```json
{
  "items": [
    {
      "id": "55555555-5555-4555-8555-555555555555",
      "scope": {
        "kind": "project",
        "tenant_id": "11111111-1111-4111-8111-111111111111",
        "workspace_id": "22222222-2222-4222-8222-222222222222",
        "project_id": "33333333-3333-4333-8333-333333333333"
      },
      "type": "requirement",
      "name": "Default requirement workflow",
      "version": 2,
      "state": "active",
      "fields": [],
      "states": [],
      "edges": [],
      "gates": [],
      "acceptances": [],
      "rev": 3,
      "created_by": "66666666-6666-4666-8666-666666666666",
      "updated_by": "66666666-6666-4666-8666-666666666666",
      "created_at": "2026-12-27T10:00:00Z",
      "updated_at": "2026-12-27T10:05:00Z",
      "inherited": false,
      "source_scope": {
        "kind": "project",
        "tenant_id": "11111111-1111-4111-8111-111111111111",
        "workspace_id": "22222222-2222-4222-8222-222222222222",
        "project_id": "33333333-3333-4333-8333-333333333333"
      },
      "shadowed": [
        {
          "scope": {
            "kind": "tenant",
            "tenant_id": "11111111-1111-4111-8111-111111111111"
          },
          "template_id": "77777777-7777-4777-8777-777777777777",
          "version": 4
        }
      ]
    }
  ],
  "next_cursor": "",
  "trace_id": "trace-template-list-example"
}
```

Resolution rules:

- The inheritance chain is project → workspace → tenant; a workspace request
  resolves workspace → tenant and a tenant request resolves only tenant.
- For each requirement `type`, the nearest scope with at least one `active`
  version wins; within that scope the highest active `version` is effective.
  `draft` and `archived` versions never participate.
- `inherited` is true when the winner comes from a wider scope than the
  requested scope; `source_scope` identifies the winning scope; `shadowed`
  lists the highest active version from each wider scope that the winner
  overrides (empty array when none).
- Overrides are confined to their scope: an active version configured on a
  workspace or project never affects sibling workspaces/projects or another
  tenant, and unauthorized overrides are rejected by `template.create` /
  `template.update` on the target scope.
- Archiving an `active` version removes it from resolution: if it was the
  effective winner, resolution falls back to the highest remaining `active`
  version in the same scope when one exists, otherwise to the nearest wider
  scope with an `active` version. `inherited`, `source_scope`, and `shadowed`
  are recomputed accordingly; `draft` and `archived` versions never
  participate. Existing requirements pinned to the archived version keep their
  historical reference.
- `view=versions` lists every version state for the exact requested scope,
  with optional `type` and `state` filters; `state` is rejected with
  `view=effective`. Both views paginate with `limit`/`cursor` bound to the
  query scope and filters.

### 6.7 Requirement workflow, notes, attachments, and reviews

Requirement endpoints require `requirement.read` (guest default) for reads,
`requirement.create`, `requirement.update`, and `requirement.transition`
(member default) for writes, and `requirement.archive` (admin default) for
archiving; note endpoints use `note.read/create/update/archive`; attachment
endpoints use `attachment.read` (list, metadata, download) and
`attachment.create` (upload); review endpoints use `review.read` and
`review.create`. Requirement writes validate the requested or loaded object
scope in addition to the action permission, and collection list endpoints
authorize each returned item before pagination. `GET /requirements` also
accepts the shared `q` search over title and ID (§2.2).

A requirement is created against the active template version resolved for its
`type` at the requested scope (project → workspace → tenant inheritance,
highest active version in the nearest scope). The created requirement pins
`template_id`, `template_version`, and `template_rev`; later template edits or
archiving never rewrite the pin. Values are validated against the pinned
template's built-in and custom fields; defaults fill missing custom fields, and
required custom fields must be present. `title` is required (trimmed, at most
4000 characters) and unique case-insensitively among non-archived requirements
in the same `(tenant, scope, type-independent storage scope)`; a duplicate
returns `400 INVALID_FIELD` (`field=title`). `owner` is a canonical UUID or
null; `priority` is a non-empty string or null; `roles` is an array of
`{role, users}` with unique role slugs and canonical user UUIDs. `roles` may be
supplied on create. Every `PATCH /requirements/{id}` request whose top-level
body contains a `roles` key is rejected with `400 INVALID_FIELD`
(`field=roles`), regardless of the JSON value (including an empty array, a role
array, explicit null, or a mixed update) and regardless of whether the pinned
template defines a custom field also named `roles`. The rejection leaves
top-level roles, other fields, revision, receiver eligibility, and success
audit unchanged. A template-defined custom field named `roles` is distinct and
is addressed only through `values.roles`, where it follows normal custom-field
validation. Archiving is a
soft delete that frees the title for reuse; archived requirements reject
mutations with `422 INVALID_EDGE`. Requirement, note, and other resource writes
use `If-Match` with the current `rev`; stale values return `409 REV_CONFLICT`.

Requirement request shapes:

| Route | Fields |
| --- | --- |
| `POST /requirements` (body scope) | `scope` `Scope`, `type` slug, `title`, optional `owner`, `priority`, `values` object, `roles` array |
| `PATCH /requirements/{id}` (resource scope, `If-Match`) | Any subset of `title`, `owner`, `priority`, `values`, at least one; top-level `roles` is always rejected with `400 INVALID_FIELD` (`field=roles`); each modified field must be in the current state's `editable_fields`; `title` cannot be null or blank; `owner`/`priority` may be null to clear; values update is a merge where a null entry deletes that custom field |
| `POST /requirements/{id}/transition` (resource scope, `If-Match`) | `to`, optional `comment` (at most 40000 characters; required when the edge sets `comment_required`), optional `receivers` array of `{kind, id}`, optional `values` object of per-edge overrides |

Transition validation against the pinned template: the `(from, to)` edge must
exist (`422 INVALID_EDGE` otherwise); a target state with
`baseline_confirmed=true` requires a confirmed current baseline and is
rejected with `409 BASELINE_REQUIRED` (or `422 INVALID_EDGE` when baseline
confirmation is unavailable) when none exists, writing no state, comment note,
or audit event; a confirmed baseline gate also guards transitions out of a
`baseline_confirmed` state;
`values` may only set fields in the edge's `editable_fields` and must be valid
template values; edge `defaults` are applied first; after applying defaults
and overrides every field in `required_fields` must be non-empty
(`400 INVALID_FIELD` naming the field). `receivers` is allowed only on an edge
with `handover_required=true`, must contain at least one distinct receiver,
and each receiver must satisfy the edge's `receiver_scope`: `kinds` must
include the receiver kind; `roles` (assigned role users) and explicit
`user_ids` restrict only `kind=user` receivers and both must match when both
are present; `kind=agent` is accepted only when `kinds` includes `agent` and
both `roles` and `user_ids` are empty, otherwise it is rejected with
`400 INVALID_FIELD` (`field=receivers`) before any order, lock, event, or
audit is written. An in-flight handover lock blocks edits,
transitions, and archive with `409 HANDOVER_LOCKED`; the basic
`handover_locked` flag and `handover_pending=true|false` list filter reflect
the lock. A transition comment is stored as a note of kind `transition` on the
requirement; the requirement update and note insert run in one transaction, so
a note write failure leaves requirement fields, state, rev, notes, and success
audit unchanged. A failed transition releases its idempotency key for retry;
replaying a successful transition key returns the stored response without a
second rev, note, or audit. A transition across an edge with `handover_required=true` validates the edge,
required fields, comment, defaults, overrides, and receivers, then creates a
pending handover order in the same transaction and returns the still-unchanged
requirement now marked `handover_locked=true` with its `handover_id`; it does
not advance the requirement state or write a transition comment yet. The same
rules apply to `POST /handovers`: it requires a non-archived, unlocked subject
in the covered scope, a canonical `subject.id` with `subject.kind=requirement`,
a template edge that sets `handover_required=true`, and at least one distinct
receiver inside the edge's `receiver_scope`: `kinds` must include the receiver
kind; assigned `roles` and explicit `user_ids` restrict only `kind=user`
receivers (both must match when both are present); `kind=agent` requires
`kinds` to include `agent` with both `roles` and `user_ids` empty, otherwise it
is rejected with `400 INVALID_FIELD` (`field=receivers`) with no order, lock,
or business event written. Each receiver must have kind `user` or `agent` and a
canonical UUID ID (existence/membership is not resolved against the directory
in this slice), and a template edge without handover configuration is rejected. After all recipients accept, the
frozen candidate fields and target state are applied atomically (requirement
update, transition note, handover acceptance, event/outbox, and notices commit
together); any failure rolls the whole acceptance back.

Requirement views and lists:

| Query parameter | Values |
| --- | --- |
| `scope_kind`, `tenant_id`, `workspace_id`, `project_id` | Query scope (`ScopeFromQuery`); workspace scope includes workspace and project rows in that workspace; tenant scope includes all rows in the tenant |
| `view` | `all` (default), `participating` (owner, creator, assigned role user, note author, or review author), `created` (creator), `pending` (non-terminal, non-archived: owner if set, otherwise creator), `stale` (non-terminal, non-archived, with `values.expected_at` before the current UTC date) |
| `type`, `state`, `owner`, `priority` | Optional exact filters (`owner` canonical UUID) |
| `handover_pending` | Optional `true` or `false`; filters on an in-flight handover lock |
| `limit`, `cursor` | Standard pagination; requirements sort by `updated_at DESC, id DESC` |

Requirement response object (`GET /requirements/{id}`, and every requirement
write response; `POST /requirements` returns `201 Created`):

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
    "type": "feature",
    "template_id": "55555555-5555-4555-8555-555555555555",
    "template_version": 1,
    "template_rev": 2,
    "title": "Add audit export",
    "owner": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "priority": "high",
    "values": {
      "goal": "Let auditors export the event timeline",
      "expected_at": "2027-01-15"
    },
    "roles": [
      {"role": "reviewer", "users": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"]}
    ],
    "state": "draft",
    "handover_locked": false,
    "archived": false,
    "rev": 1,
    "created_by": "66666666-6666-4666-8666-666666666666",
    "updated_by": "66666666-6666-4666-8666-666666666666",
    "created_at": "2026-12-27T10:00:00Z",
    "updated_at": "2026-12-27T10:00:00Z"
  },
  "allowed_actions": ["update", "transition", "archive"],
  "trace_id": "trace-requirement-example"
}
```

`allowed_actions` is the intersection of caller permissions and state: `update`
when the caller may update, `transition` when the caller may transition and a
non-terminal state has an outgoing edge whose target is permitted (a
`baseline_confirmed` target requires a confirmed current baseline, and an
outgoing edge from a `baseline_confirmed` state is also suppressed when the
requirement's current confirmed baseline is missing), and
`archive` when the caller may archive; archived
or handover-locked requirements return `[]`. Fields not listed in the pinned
state's `visible_fields` (when set) are hidden: `owner` and `priority` become
null and hidden custom values are omitted from `values`; `title` is always
visible. If the pinned template or the requirement's current state definition
cannot be resolved, list responses omit the affected item and detail/write
requests return a controlled error instead of widening field visibility.

List response (`GET /requirements?view=all&scope_kind=project&...`):

```json
{
  "items": [
    {
      "id": "11111111-1111-4111-8111-111111111111",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "type": "feature",
      "template_id": "55555555-5555-4555-8555-555555555555",
      "template_version": 1,
      "template_rev": 2,
      "title": "Add audit export",
      "owner": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "priority": "high",
      "values": {},
      "roles": [],
      "state": "draft",
      "handover_locked": false,
      "archived": false,
      "rev": 1,
      "created_by": "66666666-6666-4666-8666-666666666666",
      "updated_by": "66666666-6666-4666-8666-666666666666",
      "created_at": "2026-12-27T10:00:00Z",
      "updated_at": "2026-12-27T10:00:00Z"
    }
  ],
  "next_cursor": "",
  "trace_id": "trace-requirement-list-example"
}
```

Notes (`/requirements/{id}/notes`, `/notes/{id}`): a note has kind `comment`
(default) or `clarification` on create; `transition` notes are created only by
transitions. `body` is required and at most 40000 characters. `file_refs` is an
array of attachment UUIDs belonging to the same requirement (deduplicated);
`file_ref` is accepted as a single-reference alias on create/update, and
`file_ref` and `file_refs` cannot be combined on update. Creating, updating, or
archiving a note increments only the note's own `rev`, never the requirement
`rev`; note writes on `PATCH`/`DELETE` require `If-Match` with the note `rev`,
while `POST /requirements/{id}/notes` requires the requirement `If-Match` and
starts at note `rev=1`. Note lists sort by `created_at ASC, id ASC` and exclude
archived notes; archived notes reject modification with `422 INVALID_EDGE`.
Transition notes (`kind=transition`) are immutable trace records: `PATCH` and
`DELETE` are rejected with `422 INVALID_EDGE` and their `allowed_actions` is
always `[]`; corrections are added as new comments.
Archiving the parent requirement also makes its existing notes immutable:
`PATCH`/`DELETE` of an unarchived note under an archived requirement returns
`422 INVALID_EDGE`, and child writes lock and require an active parent
requirement in the same statement, so a concurrent archive serializes with
child note, attachment, and review writes.
Note response object (`201 Created` on create):

```json
{
  "data": {
    "id": "99999999-9999-4999-8999-999999999999",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "kind": "comment",
    "body": "Please confirm the export retention window.",
    "file_refs": ["77777777-7777-4777-8777-777777777777"],
    "archived": false,
    "rev": 1,
    "created_by": "66666666-6666-4666-8666-666666666666",
    "updated_by": "66666666-6666-4666-8666-666666666666",
    "created_at": "2026-12-27T10:05:00Z",
    "updated_at": "2026-12-27T10:05:00Z"
  },
  "allowed_actions": ["update", "archive"],
  "trace_id": "trace-note-example"
}
```

Attachments (`POST /attachments`): multipart/form-data upload with exactly one
`file` part and optional text fields `scope_kind`, `tenant_id`, `workspace_id`,
`project_id`, `requirement_id` (required, canonical UUID), and `note_id`
(optional; must belong to the requirement and be non-archived). Unknown or
duplicate fields are rejected. The file must be non-empty and at most 50 MB.
Filenames are reduced to their base name (at most 255 characters). SVG is
rejected by filename, magic content, or declared type; the declared content
type is verified against content sniffing (images must match detected type,
`image/webp` requires a WebP container, PDF must detect as PDF, JSON must parse,
`text/*` must sniff as text/JSON, binary content must not sniff as
image/PDF/HTML), and a missing declared type defaults to the detected type (or
`application/octet-stream`). The attachment inherits the requirement scope and
stores filename, content type, byte size, and SHA-256. Upload requires
`attachment.create` on the request scope covering the requirement scope and
`requirement.read` on the requirement; reads re-check both the attachment scope
and the requirement scope (`attachment.read` and `requirement.read`). Attachment
lists accept query scope, optional `requirement_id` and `note_id` exact filters,
and standard pagination, sorted by `created_at DESC, id DESC`; `GET
/attachments/{id}` returns metadata only, and `GET /attachments/{id}/download`
returns the raw bytes with `Content-Type`, `Content-Disposition: attachment`,
and `X-Content-Type-Options: nosniff`. Attachment response object (`201
Created` on upload):

```json
{
  "data": {
    "id": "77777777-7777-4777-8777-777777777777",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "note_id": null,
    "filename": "evidence.txt",
    "content_type": "text/plain; charset=utf-8",
    "size_bytes": 21,
    "sha256": "2c26b46b68ffc68ff99b453c1d30413413422d706483bfa0f98a5e886266e7ae",
    "rev": 1,
    "created_by": "66666666-6666-4666-8666-666666666666",
    "updated_by": "66666666-6666-4666-8666-666666666666",
    "created_at": "2026-12-27T10:10:00Z",
    "updated_at": "2026-12-27T10:10:00Z"
  },
  "allowed_actions": ["download"],
  "trace_id": "trace-attachment-example"
}
```

Reviews (`/requirements/{id}/reviews`, `/reviews/{id}`): create request fields
`result` (`passed`, `returned`, or `rejected`) and `opinion` (required, at most
4000 characters). A review is immutable and inherits the requirement scope;
creating it requires `review.create` plus `requirement.read` and does not
change the requirement `rev`. `reviewer_id` and `reviewer_type` (`user` or
`agent`) record the acting principal. Lists sort by `created_at ASC, id ASC`
and reads require `review.read` plus `requirement.read` on the owning
requirement. Review response object (`201 Created` on create):

```json
{
  "data": {
    "id": "88888888-8888-4888-8888-888888888888",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "result": "passed",
    "opinion": "Acceptance criteria are testable.",
    "reviewer_id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "reviewer_type": "user",
    "rev": 1,
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T10:15:00Z",
    "updated_at": "2026-12-27T10:15:00Z"
  },
  "allowed_actions": [],
  "trace_id": "trace-review-example"
}
```

### 6.8 Baseline and change requests

`GET /baselines` supports the shared `q` text search over `no`, `target`, and
`id`; `GET /changes` supports `q` over `reason` and `id`. Both keep the legacy
unpaginated response when `q` is absent and enable pagination when `q` is
present, including an explicit empty `q=`, as described in §2.2.

Baseline creation (`POST /baselines`, body scope, `baseline.create`) accepts
`requirement_id`, optional `snapshot`, optional `target`/`title`/`proof`, and
optional top-level `acceptance_refs`. A baseline starts as a draft and is
immutable after confirmation. Draft creation validates field names, types,
substructure, and requirement-domain boundaries while still allowing an
incomplete draft; missing requirement defaults (`title`, `priority`, roles,
and mapped requirement values) are filled in, and `target` defaults from the
snapshot or requirement values. A draft without a resolvable `title` or
`target` is rejected with `400 INVALID_FIELD`.

A confirmed baseline freezes a complete snapshot with these canonical fields.
Accepted aliases normalize to the canonical names (`value` → `goal`,
`handover_target` → `target`, `scope` → `scope_boundary`, `acceptance` →
`acceptance_criteria`, `key_constraints` → `constraints`, `related_roles`/
`people` → `roles`, `dependencies`/`risks`/`dependencies_and_risks` →
`dependency_risks`, `expected_time`/`expected` → `expected_at`):

| Snapshot field | Type | Required | Rule |
| --- | --- | --- | --- |
| `title` | string | yes | Non-empty. |
| `goal` | string | yes | Non-empty business goal; the handover target cannot substitute for it. |
| `target` | string | yes | Non-empty handover target state. |
| `scope_boundary` | string | yes | Non-empty. |
| `acceptance_criteria` | string or string[] | yes | Non-empty string or non-empty array of non-empty strings. |
| `priority` | string | yes | Non-empty. |
| `constraints` | string[] | yes | Non-empty array of non-empty strings. |
| `roles` | array | yes | Non-empty array of non-empty role strings or `{role, users}` objects; `role` is required, optional `users` is a non-empty array of canonical UUIDs, and no other keys are allowed. |
| `dependency_risks` | string[] | yes | Non-empty array of non-empty strings. |
| `expected_at` | string | yes | Non-empty string. |
| `acceptance_refs` | `{kind, criteria, assignee}[]` | no | May be empty. Each item is a strict object with no extra fields: `kind` is `stage_acceptance`, `final_acceptance`, or `user_final`; `criteria` is a non-empty string; `assignee` is a canonical UUID. It is stored on the baseline and event separately rather than inside the snapshot map. |

Initial confirmation (`POST /baselines/{id}/confirm`, resource write with
`If-Match`, `baseline.confirm`, human only) validates the request `proof` and
applies all gates before writing anything:

- The baseline is a `draft` at the current `rev`, its scope matches the
  requirement scope, and the requirement is neither archived nor
  handover-locked.
- The requirement has no active baseline pointer. If a pointer already exists,
  confirmation fails with `422 INVALID_EDGE`; follow-up changes must go through
  a change request instead.
- The requirement's pinned template resolves. The current requirement state is
  defined by that template, is not terminal or a closed state (`closed`,
  `rejected`, `cancelled`, `canceled`, `archived`), and has a legal edge from
  the current state to a target state with `baseline_confirmed=true`;
  otherwise confirmation fails with `422 INVALID_EDGE`.
- The latest review for the requirement (ordered by `created_at`, then `id`)
  exists, has result `passed`, and has non-empty `opinion` and `reviewer_id`;
  otherwise confirmation fails with `422 EVIDENCE_REQUIRED`.
- Confirmer eligibility is resolved through the T-04a people-resolution path.
  When the pinned template has an enabled stage gate named `baseline_review`,
  each role listed in that gate's `roles` is resolved from stored requirement
  nominations, then requirement role assignments, then the first active
  binding fallback project -> workspace -> tenant. An empty gate role list or
  a role with no candidates fails with `422 ROLE_UNMAPPED`. Every candidate
  must be a human identity holding `baseline.confirm` for the baseline scope
  via RBAC; a candidate lacking it blocks with `422 ROLE_FORBIDDEN`. The
  requirement owner is not exempt while the gate is enabled and must resolve
  as a candidate. When no enabled `baseline_review` gate exists, only the
  requirement owner may confirm (an unset owner fails with
  `422 ROLE_UNMAPPED`, another actor with `422 ROLE_FORBIDDEN`). The actor
  must be one of the resolved candidates (`422 ROLE_FORBIDDEN` otherwise).
- Countersign evidence uses immutable human passed review records for the
  requirement (`reviewer_type=user`, non-empty `opinion` and `reviewer_id`).
  Following the gate's `countersign_mode`: `all` requires a passed human review
  from every resolved candidate; `any` requires one from at least one
  candidate; `sequential` requires the records to contain all candidates in
  resolved order (an out-of-order pass may be followed by a later in-order
  pass). Missing or out-of-order evidence fails with `422 EVIDENCE_REQUIRED`.
- The merged draft snapshot must contain every required table field above
  (`400 INVALID_FIELD` named as `snapshot.<field>` otherwise).

Any gate or validation failure returns the listed error and writes no
baseline change, requirement pointer/rev change, event, or outbox row.
Confirmation sets `no` to the next requirement sequence number, marks the
baseline confirmed, moves the requirement pointer and rev, and emits
`demand.baseline.confirmed` with the event/outbox row in the same transaction.

Change requests (`POST /changes`, body scope, `change.create`):

| Request field | Type | Required | Rule |
| --- | --- | --- | --- |
| `scope` | `Scope` | yes | Must cover the source baseline scope. |
| `requirement_id` | uuid | no | When present, must equal the source baseline's requirement. |
| `from_id` | uuid | yes | Must identify a confirmed baseline that is strictly equal to the requirement's current baseline pointer; otherwise `422 INVALID_EDGE` (stale/superseded source baselines are rejected). |
| `reason` | string | yes | Non-empty. |
| `delta` | object | no | Partial canonical baseline fields (including optional `acceptance_refs`). Omitted fields keep the source value; there is no null clear. When `acceptance_refs` is present it must be a valid array (possibly empty) and replaces the source baseline's pinned references. |
| `impact` | object | no | Known impact keys: `affected_acceptance_criteria`, `affected_epics`, `affected_stories`, `affected_iterations`, and `affected_versions` are arrays of non-empty strings (may be empty); `affected_duration` is a non-empty string. |
| `kind` | string | no | `standard` (default), `temporary_insertion`, or `production_hotfix`; legacy aliases normalize to these values. |

`delta` and `impact` validate field types and substructure eagerly on create
and update. Unknown keys, explicit null values, wrong scalar/array shapes,
invalid nested objects, or requirement-domain escapes fail with
`400 INVALID_FIELD` and a field path such as `delta.acceptance_criteria[0]`,
`delta.acceptance_refs[0].assignee`, or `impact.affected_epics[0]`; no change
or baseline rows are written. Change states move `draft` → `assessing` →
`pending_confirm`; `PATCH /changes/{id}` may also update fields in place while
the request is unconfirmed, and `DELETE /changes/{id}` archives an unconfirmed
request. Decided requests (`confirmed`, `rejected`, `merged`) are immutable.

`POST /changes/{id}/decide` (`If-Match`, `change.decide`, human only) accepts
`result` of approve/reject with a valid `proof`. Rejection keeps the
requirement's current baseline pointer. Approval locks the requirement, source
baseline, and change request in that order, verifies tenant/scope/ownership,
that the source baseline is still confirmed and equals the requirement's
current pointer, that the request is `pending_confirm` and unarchived at the
expected rev, and that the merged replacement snapshot is complete. It then
atomically marks the source baseline `superseded`, inserts the new confirmed
baseline with the next `no`, updates the requirement pointer and rev, marks
the change `confirmed` with `to_id` set to the new baseline, and appends the
event and outbox row. A stale source baseline, change state, or rev conflict
(including serial or concurrent competing approvals) returns
`409 REV_CONFLICT` for the losing request without changing baseline state,
pointer, rev, change state, events, or outbox.

`allowed_actions` on baseline and change responses is evaluated against the
actual caller, tenant membership, scope access, effective permissions, and
`HumanOnly` rules rather than state alone. For change requests, readable
callers get `view`; unarchived `draft`/`assessing`/`pending_confirm` requests
add `update` or `archive` only when the caller holds the corresponding
permission; `pending_confirm` adds `decide` only for an allowed human caller
(agents never receive `decide`, and direct requests still fail with
`403 HUMAN_REQUIRED`); archived requests expose only `view`. Baseline drafts
expose `confirm` only when the caller is human, holds `baseline.confirm`, and
would pass the same side-effect-free eligibility, template state, review,
countersign, and current-pointer evaluation as the write. Non-owner callers
with no enabled gate, callers outside resolved gate candidates or lacking
permission, drafts created after an active baseline exists, and drafts with
missing or incomplete review evidence therefore never advertise `confirm`.
Creation and detail responses share this evaluation, while the write path
repeats state, revision, pointer, and gate checks transactionally under lock.
Read-only or guest callers receive only actions their direct requests would
permit.

### 6.9 Epics, solution versions, and related story queries

Epic creation (`POST /epics`, body scope, `epic.create`):

| Request field | Type | Required | Rule |
| --- | --- | --- | --- |
| `scope` | `Scope` | yes | Requested scope; must cover the referenced requirement and baseline scope (`422 SCOPE_MISMATCH` otherwise). |
| `title` | string | yes | Non-empty, at most 4000 bytes. |
| `baseline` | uuid | yes | Canonical UUID of a confirmed requirement baseline in the same tenant. Missing, malformed, or non-canonical values return `400 INVALID_FIELD` (`field=baseline`). Unknown, unconfirmed/draft baselines, and baselines whose requirement is missing return `409 BASELINE_REQUIRED` (`field=baseline`) without creating an epic. Cross-tenant or unreadable baselines and requirements return `404 NOT_FOUND` (`field=baseline`) with a desensitized denial audit; baselines or requirements whose scope is not covered by the requested scope return `422 SCOPE_MISMATCH`. The baseline's requirement must share the baseline scope, be readable by the caller, and be unarchived (`422 INVALID_EDGE` otherwise). |
| `owner` | uuid string or null | no | Canonical lowercase UUID string or null. Omitted or `null` leaves the epic unowned; a non-string value (including an identity object) or a non-canonical UUID returns `400 INVALID_FIELD` (`field=owner`). |
| `followers` | uuid[] | no | Canonical lowercase UUIDs; duplicates are removed preserving order. Defaults to `[]`. |
| `progress` | int | no | Completion percentage `0..100`; defaults to `0`. |

Creating an epic pins the referenced baseline and requirement IDs permanently
(`baseline_id`/`baseline` and `requirement_id`), allocates a display code
`EP-<first 8 characters of the epic ID>` in uppercase, starts in state `draft`,
and returns the detail view with empty `solutions` and `stories` arrays. Epic
detail (`GET /epics/{id}`) returns the related solution IDs in `solutions` and
related story IDs in `stories` (both arrays, possibly empty). `PATCH
/epics/{id}` (`If-Match`, `epic.update`) accepts any non-empty subset of
`title`, `owner`, `followers`, and `progress`; omitted `owner` retains the
current value, `owner: null` clears it, and baseline/requirement links are
immutable. `DELETE /epics/{id}` (`If-Match`, `epic.archive`) soft-archives an
unreferenced epic at `rev+1` and returns `200` with `archived_at` set (archival
is represented by `archived_at`; the stored `state` remains `"draft"`) and
`allowed_actions: []`. An epic with any
unarchived solution version or unarchived story cannot be archived and returns
`422 INVALID_EDGE`; the reference check and archive write run in one
transaction with the epic row locked first. Archived epics reject patch,
archive, and new solution creation with `422 INVALID_EDGE`.
`GET /epics` accepts filters `requirement_id`, `baseline_id`, `state`, `owner`
(canonical UUID), `q` (title, code, or id), and `include_archived=true`
(default excludes archived), and paginates by `updated_at DESC, id DESC`; list
items omit the detail-only `solutions` and `stories` arrays.

Solution versions (`POST /solutions`, body scope, `solution.create`):

| Request field | Type | Required | Rule |
| --- | --- | --- | --- |
| `scope` | `Scope` | yes | Must cover the target epic scope (`422 SCOPE_MISMATCH` otherwise). |
| `epic` | uuid | yes | Canonical UUID of an unarchived epic in the same tenant. Missing, malformed, unknown, or cross-tenant epics return `404 NOT_FOUND` (`field=epic`); archived epics return `422 INVALID_EDGE`. |
| `type` | string | yes | `product` or `tech`. Immutable after creation. |
| `no` | string | yes | Non-empty version number, at most 100 bytes, unique within the epic and type (`400 INVALID_FIELD`, `field=no` on duplicate). |
| `tag` | string | yes | Non-empty, at most 200 bytes. |
| `reason` | string | yes | Non-empty change reason, at most 4000 bytes. |
| `file` | uuid or null | no | Reference to an already uploaded attachment in the same tenant. `null` or omitted leaves the version without an attachment; `PATCH` with `file: null` clears it. |

Attachment references are re-validated against the stored attachment record on
create and update: the attachment must exist, belong to the same tenant and
requirement as the epic's pinned requirement, be non-empty (`> 0` bytes), be at
most 50 MB, and must not be an SVG by filename (`.svg`/`.svgz`) or content type
(`image/svg+xml`). Failures return `400 INVALID_FIELD` with `field=file`; a
cross-tenant or unreadable attachment is hidden as `404 NOT_FOUND` with a
desensitized denial audit, and solution creation/update verifies the caller can
read the parent epic (`epic.read`) and attachment (`attachment.read`). Solution versions start
inactive (`active: false`, `state: "inactive"`, `rev: 1`). `PATCH
/solutions/{id}` (`If-Match`, `solution.update`) edits `no`, `tag`, `reason`,
and `file`; `epic` and `type` are immutable. Every update verifies the caller
can read the parent epic (`epic.read`) before applying any field change.
Responses include resolved attachment metadata (`file_id`, `file_name`,
`file_content_type`, `file_size`) only when attached and the caller can read
the attachment (`attachment.read`); otherwise those fields are `null`, the
attachment identifier is omitted, and a desensitized `attachment.read` denial
audit is recorded. The same per-object attachment filtering applies to
solution detail, list, update, activation, and archive responses.
`GET /solutions` accepts `epic`/`epic_id`, `type`, `q` (no, tag, type, or id),
and `include_archived=true` (default excludes archived), and paginates by
`created_at DESC, id DESC`. Creation locks the parent epic row in the same
transaction, re-validates the tenant and unarchived state, and then inserts the
version; concurrent epic archival and solution creation therefore cannot both
succeed. Creation returns `422 INVALID_EDGE` when the epic was archived first,
and archival returns `422 INVALID_EDGE` when a solution was created first.

Activation (`POST /solutions/{id}/activate`, resource write with `If-Match`,
`solution.update`) requires a non-empty `reason`. In one transaction it locks
the parent epic and target version, deactivates any other active version for
the same epic and type by bumping its `rev` and marking it inactive, activates
the target at `rev+1` with `activated_by`/`activated_at`/`activation_reason`,
and returns the activated version with `active: true`, `state: "active"`,
`stale: false`, and `allowed_actions` without `activate`. Only one unarchived
active version per epic and type may exist; a partial unique index enforces the
same invariant in PostgreSQL. Concurrent activations serialize on the parent
epic row: activating different targets both succeed sequentially with only the
last one active, while competing requests for the same target based on the same
`If-Match` revision fail the loser with `409 REV_CONFLICT` without incrementing
revision or recording a success audit. Reactivating a previously active version
follows the same rules.

Stale-reference judgment is computed at read time and never rewrites stored
references:

- A solution version has `stale: true` and `stale_reason:
  "non_current_reference"` when it is referenced by an unarchived story, is not
  active, and another active version exists for the same epic and type. Active
  versions and versions with no active sibling or no unarchived story
  reference are not stale; `stale_reason` is `null`.
- A story has `stale: true` with the same `stale_reason` when any ID in
  `solution_refs` refers to a missing solution version or to a non-active
  version while another active version exists for that referenced version's
  epic and type. Story `solution_refs` remain unchanged until an explicit,
  audited re-reference; stories that reference only the current active version
  or have no references are not stale.

Archiving (`DELETE /solutions/{id}`, `If-Match`, `solution.archive`) is
admin-only and soft-archives an unactivated draft version at `rev+1`, returning
`200` with `state: "archived"`, `active: false`, `archived_at`, and
`allowed_actions: []`. A draft here means inactive with no activation metadata
(`activated_at`, `activated_by`, and `activation_reason` all empty). Active or
previously activated versions fail with `422 INVALID_EDGE`, as do versions
referenced by any unarchived story; the reference check and archive write run
in one transaction after locking the parent epic then the target version.
Archived versions reject patch and activation with `422 INVALID_EDGE`.
Archiving an epic does not delete its solution versions or stories, and an epic
with unarchived solution versions or stories cannot itself be archived
(`422 INVALID_EDGE`). `allowed_actions` is evaluated per caller: readable callers receive an
empty list or write actions actually permitted (`update` with `epic.update`,
`archive` with `epic.archive`, `update`/`activate` with `solution.update`,
`archive` with `solution.archive`); they never include `view`, and archived
objects return `[]`. Guest callers are read-only.

`GET /stories` (`story.read`) is the read-core related-story query for epics
and solutions. It accepts filters `epic`/`epic_id`, `type`
(`user_story`/`enabler_story`), `state`, `solution_ref` (canonical UUID), `q`
(title or id), and `include_archived=true` (default excludes archived), returns each story with
its `solution_refs`, computed `stale`/`stale_reason`, and owner/follower
references, and paginates by `updated_at DESC, id DESC`. Story CRUD, state
linkage, execution links, dispatch, evidence, and reverse traceability filters
extend this endpoint and are specified in §6.10.

Epic create request:

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "title": "Audit export epic",
  "baseline": "12121212-1212-4121-8121-121212121212",
  "owner": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
  "followers": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
  "progress": 10
}
```

Epic detail response (pins the confirmed baseline and requirement; returns related solution and story IDs):

```json
{
  "data": {
    "id": "13131313-1313-4131-8131-131313131313",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 1,
    "code": "EP-13131313",
    "title": "Audit export epic",
    "state": "draft",
    "baseline_id": "12121212-1212-4121-8121-121212121212",
    "baseline": "12121212-1212-4121-8121-121212121212",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "requirement_title": "Audit export requirement",
    "owner_id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "owner": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "followers": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
    "progress": 10,
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T12:00:01Z",
    "updated_at": "2026-12-27T12:00:01Z",
    "solutions": ["14141414-1414-4141-8141-141414141414"],
    "stories": ["15151515-1515-4151-8151-151515151515"]
  },
  "allowed_actions": ["update"],
  "trace_id": "trace-epic-detail"
}
```

Solution version creation response:

```json
{
  "data": {
    "id": "14141414-1414-4141-8141-141414141414",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 1,
    "epic_id": "13131313-1313-4131-8131-131313131313",
    "epic": "13131313-1313-4131-8131-131313131313",
    "type": "product",
    "no": "v1",
    "version_no": "v1",
    "tag": "Initial product",
    "reason": "First approved product solution",
    "file": "16161616-1616-4161-8161-161616161616",
    "file_id": "16161616-1616-4161-8161-161616161616",
    "file_name": "product-solution.pdf",
    "file_content_type": "application/pdf",
    "file_size": 4096,
    "active": false,
    "is_active": false,
    "state": "inactive",
    "stale": false,
    "stale_reason": null,
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T12:00:02Z",
    "updated_at": "2026-12-27T12:00:02Z"
  },
  "allowed_actions": ["update", "activate"],
  "trace_id": "trace-solution-create"
}
```

Solution activation response (atomic switch; previously active versions are deactivated in the same transaction):

```json
{
  "data": {
    "id": "14141414-1414-4141-8141-141414141414",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 3,
    "epic_id": "13131313-1313-4131-8131-131313131313",
    "epic": "13131313-1313-4131-8131-131313131313",
    "type": "product",
    "no": "v1",
    "version_no": "v1",
    "tag": "Initial product",
    "reason": "First approved product solution",
    "file": "16161616-1616-4161-8161-161616161616",
    "file_id": "16161616-1616-4161-8161-161616161616",
    "file_name": "product-solution.pdf",
    "file_content_type": "application/pdf",
    "file_size": 4096,
    "active": true,
    "is_active": true,
    "state": "active",
    "stale": false,
    "stale_reason": null,
    "activated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "activated_at": "2026-12-27T12:00:05Z",
    "activation_reason": "Restore the approved product version",
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T12:00:02Z",
    "updated_at": "2026-12-27T12:00:05Z"
  },
  "allowed_actions": ["update", "archive"],
  "trace_id": "trace-solution-activate"
}
```

Solution list response showing stale-reference markers after another version became active:

```json
{
  "items": [
    {
      "id": "14141414-1414-4141-8141-141414141414",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "rev": 2,
      "epic_id": "13131313-1313-4131-8131-131313131313",
      "epic": "13131313-1313-4131-8131-131313131313",
      "type": "product",
      "no": "v1",
      "version_no": "v1",
      "tag": "Initial product",
      "reason": "First approved product solution",
      "file": null,
      "file_id": null,
      "file_name": null,
      "file_size": null,
      "active": false,
      "is_active": false,
      "state": "inactive",
      "stale": true,
      "stale_reason": "non_current_reference",
      "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "created_at": "2026-12-27T12:00:02Z",
      "updated_at": "2026-12-27T12:00:06Z"
    },
    {
      "id": "17171717-1717-4171-8171-171717171717",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "rev": 2,
      "epic_id": "13131313-1313-4131-8131-131313131313",
      "epic": "13131313-1313-4131-8131-131313131313",
      "type": "product",
      "no": "v2",
      "version_no": "v2",
      "tag": "Revised product",
      "reason": "Updated after architecture review",
      "file": null,
      "file_id": null,
      "file_name": null,
      "file_size": null,
      "active": true,
      "is_active": true,
      "state": "active",
      "stale": false,
      "stale_reason": null,
      "activated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "activated_at": "2026-12-27T12:00:06Z",
      "activation_reason": "Switch to the revised product solution",
      "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "created_at": "2026-12-27T12:00:03Z",
      "updated_at": "2026-12-27T12:00:06Z"
    }
  ],
  "next_cursor": "",
  "trace_id": "trace-solution-list"
}
```

Related story query response reporting a stale pinned reference without rewriting it:

```json
{
  "items": [
    {
      "id": "15151515-1515-4151-8151-151515151515",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "rev": 1,
      "epic_id": "13131313-1313-4131-8131-131313131313",
      "epic": "13131313-1313-4131-8131-131313131313",
      "type": "user_story",
      "title": "Export audit events",
      "state": "draft",
      "owner_type": "user",
      "owner_id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "followers": [],
      "solution_refs": ["14141414-1414-4141-8141-141414141414"],
      "baseline_id": "12121212-1212-4121-8121-121212121212",
      "stale": true,
      "stale_reason": "non_current_reference",
      "progress": 0,
      "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "created_at": "2026-12-27T12:00:04Z",
      "updated_at": "2026-12-27T12:00:04Z"
    }
  ],
  "next_cursor": "",
  "trace_id": "trace-story-query"
}
```

Unconfirmed baseline rejection:

```json
{
  "code": "BASELINE_REQUIRED",
  "message": "epic must reference a confirmed baseline",
  "field": "baseline",
  "retryable": false,
  "trace_id": "trace-epic-baseline-gate"
}
```

Archiving a solution version referenced by a story:

```json
{
  "code": "INVALID_EDGE",
  "message": "solution version is referenced by stories and cannot be archived",
  "field": "",
  "retryable": false,
  "trace_id": "trace-solution-archive-referenced"
}
```

### 6.10 Story delivery, state linkage, links, dispatch, and traceability

`POST /stories` (`story.create`, body scope) creates a story under an
unarchived epic. The parent epic's pinned baseline must have been confirmed by
a readable requirement (state `confirmed`, or `superseded` after a confirmed
change, with `confirmed_at` set); unknown, draft/unconfirmed, or
missing-association baselines return `409 BASELINE_REQUIRED` (`field=baseline`)
and no story row is written. A superseded pinned baseline stays fixed on the
existing epic and remains usable for delivery; epic creation still requires a
currently `confirmed` baseline (§6.9). A missing, malformed, or archived parent
epic follows §6.9: unknown or cross-tenant epics return `404 NOT_FOUND`
(`field=epic`), archived epics return `422 INVALID_EDGE`, and scope mismatches
return `422 SCOPE_MISMATCH`.

| Request field | Type | Required | Rule |
| --- | --- | --- | --- |
| `scope` | `Scope` | yes | Requested scope; must cover the parent epic scope (`422 SCOPE_MISMATCH` otherwise). |
| `epic` | uuid | yes | Canonical UUID of an unarchived epic in the same tenant readable by the caller. Immutable after creation. |
| `type` | string | no | `user_story` (default) or `enabler_story`. |
| `title` | string | yes | Non-empty, at most 4000 bytes. |
| `description` | string | no | At most 20000 bytes; defaults to `""`. |
| `state` | string | no | Slug matching `^[a-z][a-z0-9_-]{0,63}$`; defaults to `draft`. |
| `owner` | uuid string, object, or null | no | Canonical UUID string (interpreted as `user`) or `{"type":"user"|"agent","id":<canonical UUID>}`. `null` clears on update. Responses expose `owner_type` and `owner_id`. |
| `followers` | uuid[] | no | Canonical lowercase UUIDs; duplicates removed preserving order; defaults to `[]`. |
| `solution_refs` | uuid[] | no | Pinned solution-version IDs; each must exist in the tenant, be readable, unarchived, and belong to the story's epic (`404 NOT_FOUND` when missing/cross-tenant with `field=solution_refs`, `422 INVALID_EDGE` when archived or belonging to another epic). Stale state is computed at read time per §6.9 without rewriting references. |
| `criteria` | string[] | no | At most 200 non-empty entries, each at most 4000 bytes. |
| `custom` | object | no | Custom fields; trimmed non-empty keys of at most 128 bytes; serialized JSON at most 64 KB. |
| `state_linkage` | object | no | Map of story state slug to epic state slug (both matching `^[a-z][a-z0-9_-]{0,63}$`, at most 100 entries). When omitted on create, the story inherits the parent requirement's pinned template `story_state_linkage` (empty when the template is unreadable); an explicit object overrides it and `null` clears it. |
| `progress` | int | no | Completion percentage `0..100`; defaults to `0`. |

Story creation returns `201` with the detail shape, allocates display code
`ST-<first 8 characters of the story ID>` in uppercase, starts at `rev: 1`, and
records `baseline_id` from the parent epic. Template configuration carries an
optional top-level `story_state_linkage` object accepted by template create and
patch (§6.6). State linkage is applied atomically: when a story is created
with a mapped initial state, or a patch changes the story state to a mapped
state, the parent epic state is set to the mapped epic state and the epic
revision is incremented when the state actually changes. Changing
`state_linkage` alone does not retroactively rewrite the epic state.

`PATCH /stories/{id}` (`If-Match`, `story.update`) accepts any non-empty subset
of the mutable create fields (`type`, `title`, `description`, `state`, `owner`,
`followers`, `solution_refs`, `criteria`, `custom`, `state_linkage`,
`progress`); `epic` and `baseline_id` are immutable. `owner: null` and
`state_linkage: null` clear those fields. Every story mutation requires the
caller to read the parent epic (`epic.read`), rejects an archived parent epic
or archived story with `422 INVALID_EDGE`, and rejects a stale `If-Match`
revision with `409 REV_CONFLICT` without side effects. `DELETE /stories/{id}`
(`If-Match`, `story.archive`) soft-archives the story at `rev+1` with
`archived_at`/`archived_by` (`archived_by` is stored and not included in the
response); archived stories reject patch, link, and dispatch writes with
`422 INVALID_EDGE`. Archived stories are excluded from list defaults unless
`include_archived=true`.

`GET /stories/{id}` (`story.read`) returns the detail view: all story fields
above plus `dispatch`, `archived_at` when archived, `links`, `evidence`,
`missing_evidence`, and `trace`. `GET /stories` returns the same story fields
in each list item without the detail-only `links`, `evidence`,
`missing_evidence`, and `trace` fields, paginates by `updated_at DESC, id
DESC`, and authorizes each item. List filters are `epic`/`epic_id`,
`requirement_id`, `baseline_id`, `owner`, `type`, `state`, `solution_ref`,
`issue`/`issue_id`, `iteration`/`iteration_id`, `release`/`release_id`,
`run`/`run_id`, `pr`/`pr_id`, and `include_archived`; all IDs must be canonical
and different filters combine with AND. Reverse filters match stories whose
issue links or explicit evidence reference the target: `requirement_id`
resolves the epics pinned to the requirement, `issue` matches issue links or
evidence, `iteration` and `release` match work links, and `run`/`pr` match
explicit evidence or, when the upstream port resolves the run/pull request to
an issue, work links to that issue. Unknown upstream run/pull requests match
nothing.

`POST /stories/{id}/links` (`If-Match`, `story.update`) maintains execution
links and explicit evidence in one transaction and bumps the story revision by
one:

| Request field | Type | Rule |
| --- | --- | --- |
| `issue` | uuid or null | Canonical UUID of an upstream issue in the same tenant and within the story scope (`404 NOT_FOUND` field `issue` for missing/cross-tenant, `422 SCOPE_MISMATCH` outside scope). `null` removes all issue links from the story. |
| `primary` | boolean | Only valid with a non-null `issue` (`400 INVALID_FIELD`, field `primary` otherwise); marks the issue link as the story's main issue and demotes any previous primary issue link. |
| `iteration` | uuid or null | Canonical UUID of an unarchived iteration in the same tenant and scope; replaces the story's single iteration link (or removes it when `null`/empty). Missing/cross-tenant returns `404 NOT_FOUND` (field `iteration`), archived returns `422 INVALID_EDGE`, scope mismatch returns `422 SCOPE_MISMATCH`. |
| `release` | uuid or null | Same rules as `iteration` for the single release link (`field=release`). |
| `evidence` | object | At least one of `issue`, `run`, `pr`, `test` (alias `test_ref`), or `delivery` (alias `delivery_note`). IDs must be canonical UUIDs. `issue` must already be linked to the story; a `run` or `pr` must resolve through the upstream port to an issue linked to the story; otherwise `422 INVALID_EDGE` with the offending `evidence.*` field. Unknown/cross-tenant targets return `404 NOT_FOUND`. Text values are limited to 4000 bytes. |

At least one of `issue`, `iteration`, `release`, or `evidence` must be
provided. Link writes require the caller to read the parent epic, reject
archived epics or stories, and pass the same pinned-baseline gate as story
creation (`confirmed` or `superseded` with `confirmed_at`; draft/unconfirmed
returns `409 BASELINE_REQUIRED`, `field=baseline`, with no link/evidence
writes). Issue, run, and pull-request references are validated through the
upstream port; nonexistent, unreadable, cross-tenant, or out-of-scope
issues/iterations/releases render as `unavailable: true` in detail links
instead of failing reads, and unreachable or unreadable targets never satisfy
evidence, trace, gaps, or reverse filters. Evidence rows are deduplicated per
story by the tuple `(issue, run, pr, test, delivery)`; submitting the same
tuple updates the existing record, incrementing its own revision, rather than
inserting a duplicate. Link writes in PostgreSQL lock the parent epic then the
story row in the same transaction and revalidate the issue, iteration, release,
and evidence targets after acquiring those locks; an iteration or release
archived or moved out of scope after precheck returns `422 INVALID_EDGE` or
`422 SCOPE_MISMATCH` with no writes.

`POST /stories/{id}/dispatch` (`If-Match`, `story.dispatch`) binds the main
issue, execution sub-issues, assignee, and stage. The parent epic pinned
baseline must pass the same pinned-baseline gate as create and links
(`confirmed` or `superseded` with `confirmed_at`; draft/unconfirmed returns
`409 BASELINE_REQUIRED`, `field=baseline`, with no dispatch or link writes).

| Request field | Type | Rule |
| --- | --- | --- |
| `issue` | uuid | Canonical UUID of the main upstream issue, validated for tenant and scope like `links.issue`; creates or updates the link with `primary: true`. Cannot be combined with `generate_issue: true`. |
| `sub_issues` | uuid[] | Canonical UUIDs of execution sub-issues, each validated for tenant and scope; linked with `primary: false`. |
| `assignee` | uuid string, object, or null | Same shape as `owner`; omitted retains the current dispatch assignee, `null` clears it. |
| `stage` | string or null | Stage matching `^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`; `null`/empty clears it. |
| `generate_issue` | boolean | When `true`, requires `title` (and optional `description`) without `issue`, and calls the optional `StoryIssueCreator` port to create an unassigned parent issue, then links it as the primary issue. The default PostgreSQL upstream port is read-only association-only and does not implement the creator, returning `400 INVALID_FIELD` (`field=issue`, association-only mode). |

At least one dispatch field must be provided. Dispatch returns the updated
detail view with `dispatch` fields (`assignee_type`, `assignee_id`, `stage`,
`dispatched_by`, `dispatched_at`) and links. Dispatch writes serialize with
parent epic locking and story row locking in PostgreSQL, using lock order epic
then story, and revalidate the main issue and execution sub-issues after those
locks. Archived epics or stories reject dispatch with `422 INVALID_EDGE`;
issue targets moved out of scope are rejected with `422 SCOPE_MISMATCH` without
side effects.

Evidence and traceability projection:

- `links` lists each work link (`id`, `kind` = `issue`/`iteration`/`release`,
  target IDs, `primary`, `rev`, `unavailable`, and resolved `target_title`/
  `target_state`, plus `issue_number` for issues). Only targets readable by the
  caller in the matching scope resolve metadata; unreadable, cross-tenant, or
  out-of-scope issues and unreadable/moved iterations or releases keep the
  placeholder with `unavailable: true` and omit target details.
- `evidence` lists explicit evidence records (`source: "explicit"`, `kind`
  `run`/`pr`/`test`/`delivery` by precedence run, pr, test, delivery; target
  IDs, `test_ref`, `delivery_note`, timestamps) followed by upstream runs and
  pull requests discovered through linked issues (`source: "upstream"`, kind
  `run`/`pr`, including `status`, `title`, `url`), excluding explicit run/PR
  records already present. Explicit records whose issue/run/PR target is no
  longer readable or in scope are omitted; upstream runs and pull requests are
  expanded only for readable, in-scope linked issues.
- `missing_evidence` reports gaps in the fixed order `run`, `pr`, `test`,
  `delivery`; a category is covered only by visible explicit evidence or
  upstream evidence for readable linked issues. All categories present yields
  `[]`.
- `trace` links `requirement_id` (and `requirement_title` when readable),
  `baseline_id`, `epic_id`, `solution_refs`, nullable `iteration`/`release`,
  `issues`, `runs`, `pull_requests`, and `evidence_ids` (explicit evidence
  record IDs only). Cross-tenant, unreadable, or out-of-scope satisfying
  objects are omitted from trace arrays/fields (or hidden with the same
  desensitized denial rules as §3); reverse list filters for hidden issue,
  run, pull-request, iteration, or release targets match nothing.
- `allowed_actions` returns write actions actually permitted for the caller
  (`update` with `story.update`, `archive` with `story.archive`, `dispatch`
  with `story.dispatch`) and `[]` for archived stories; `view` is never
  included. Guest callers are read-only.

Story create request:

```json
{
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "epic": "13131313-1313-4131-8131-131313131313",
  "type": "enabler_story",
  "title": "Persist audit export records",
  "description": "Store export jobs with retention metadata",
  "state": "in_progress",
  "owner": {"type": "agent", "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"},
  "followers": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd"],
  "solution_refs": ["14141414-1414-4141-8141-141414141414"],
  "criteria": ["Export rows include retention metadata"],
  "custom": {"source": "web"},
  "state_linkage": {"in_progress": "active", "done": "done"},
  "progress": 20
}
```

Story detail response with links, evidence, missing evidence, and trace:

```json
{
  "data": {
    "id": "15151515-1515-4151-8151-151515151515",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 4,
    "code": "ST-15151515",
    "epic_id": "13131313-1313-4131-8131-131313131313",
    "epic": "13131313-1313-4131-8131-131313131313",
    "type": "enabler_story",
    "title": "Persist audit export records",
    "description": "Store export jobs with retention metadata",
    "state": "in_progress",
    "owner_type": "agent",
    "owner_id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
    "followers": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd"],
    "solution_refs": ["14141414-1414-4141-8141-141414141414"],
    "criteria": ["Export rows include retention metadata"],
    "custom": {"source": "web"},
    "state_linkage": {"in_progress": "active", "done": "done"},
    "baseline_id": "12121212-1212-4121-8121-121212121212",
    "stale": false,
    "stale_reason": null,
    "progress": 20,
    "dispatch": {
      "assignee_type": "agent",
      "assignee_id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
      "stage": "dev",
      "dispatched_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "dispatched_at": "2026-12-27T12:00:08Z"
    },
    "links": [
      {
        "id": "16161616-1616-4161-8161-161616161616",
        "kind": "issue",
        "issue_id": "17171717-1717-4171-8171-171717171717",
        "primary": true,
        "rev": 1,
        "unavailable": false,
        "target_title": "Export audit events",
        "target_state": "in_progress",
        "issue_number": 42,
        "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
        "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
        "created_at": "2026-12-27T12:00:07Z",
        "updated_at": "2026-12-27T12:00:07Z"
      }
    ],
    "evidence": [
      {
        "id": "18181818-1818-4181-8181-181818181818",
        "source": "explicit",
        "kind": "test",
        "issue_id": "17171717-1717-4171-8171-171717171717",
        "test_ref": "TestExportAuditEvents",
        "delivery_note": "Unit and integration checks passed",
        "created_at": "2026-12-27T12:00:09Z"
      }
    ],
    "missing_evidence": ["run", "pr"],
    "trace": {
      "requirement_id": "11111111-1111-4111-8111-111111111111",
      "requirement_title": "Audit export",
      "baseline_id": "12121212-1212-4121-8121-121212121212",
      "epic_id": "13131313-1313-4131-8131-131313131313",
      "solution_refs": ["14141414-1414-4141-8141-141414141414"],
      "iteration": null,
      "release": null,
      "issues": ["17171717-1717-4171-8171-171717171717"],
      "runs": [],
      "pull_requests": [],
      "evidence_ids": ["18181818-1818-4181-8181-181818181818"]
    },
    "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "updated_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "created_at": "2026-12-27T12:00:06Z",
    "updated_at": "2026-12-27T12:00:09Z"
  },
  "allowed_actions": ["update", "archive", "dispatch"],
  "trace_id": "trace-story-detail"
}
```

Link request with issue, iteration, release, and evidence:

```json
{
  "issue": "17171717-1717-4171-8171-171717171717",
  "primary": true,
  "iteration": "19191919-1919-4191-8191-191919191919",
  "release": "20202020-2020-4202-8202-202020202020",
  "evidence": {
    "issue": "17171717-1717-4171-8171-171717171717",
    "test": "TestExportAuditEvents",
    "delivery": "Unit and integration checks passed"
  }
}
```

Dispatch request binding main and execution sub-issues:

```json
{
  "issue": "17171717-1717-4171-8171-171717171717",
  "sub_issues": ["21212121-2121-4212-8212-212121212121"],
  "assignee": {"type": "agent", "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"},
  "stage": "dev"
}
```

### 6.11 Stage gates

`POST /gates` submits one stage-gate round for a requirement. The request body
contains `scope` (the request scope must cover the requirement scope), `subject`
(`{kind: "requirement", id: canonical UUID}`), `stage` (the configured gate
`stage` key), optional `proof`, and optional `actual_executor_user_id` (agent
submissions only). Human principals and agents may submit; the response records
`submitted_by`, `submitted_by_kind` (`user` or `agent`), `submitted_by_user`
(the agent's effective user, or the human submitter), and
`actual_executor_user_id` when known. For a human submission the submitter is
the actual executor. For an agent submission, `actual_executor_user_id` is an
optional canonical UUID identifying the human who actually executed the work;
when omitted, the submission has no recorded human executor and
`submitted_by_user`/the effective user is trigger/proxy attribution used only
for audit and notifications, never as the executor for separation of duties.

The gate rule set is read once from the requirement's pinned template
(`template_id`, `template_version`, `template_rev`) and frozen into the gate
snapshot (`stage`, `name`, `enabled`, `roles`, `countersign_mode`,
`evidence_required`, `allow_exempt`, `separation_of_duties`,
`handover_required`, `return_to`, and the enabled `stage_order` in template
order). Later template edits never change an existing round. A stage that is
not configured or is disabled in the pinned template is rejected with
`422 INVALID_EDGE`; ordinary internal subtasks are not required to configure a
gate for every node.

Stage order is enforced from the pinned `stage_order`: every prior enabled stage
must have a latest effective `passed` or `exempt` round before a later stage may
be submitted, so skipping a stage is `422 INVALID_EDGE` with a prior-stage
not-passed message. The gate engine tracks only effective gate rounds; it does
not force requirement business-state transitions. Returned and rejected rounds
are reworked by submitting a new round at the same stage. A
`return_to=previous` decision returns to the nearest preceding enabled stage (or
the current stage when none precedes), marks the target and later stages'
effective `passed`/`exempt`/active rounds as `superseded` atomically while the
returning round becomes `returned`, and preserves every historical round and
vote as immutable queryable history. Successor stages then reject submission
until the target stage passes/exempts again, and resubmitting the target creates
a new round linked through `previous_gate_id` with the next round number.

For each configured role, the server calls the trusted people-resolution
pipeline (`ResolveGateCheckers`, ignoring legacy gate configuration rows) and
freezes the resolved human checkers into `roster` (`role`, `users`, `source`,
`mode`, `policy_rev`) and `checkers`. Every configured role group is retained
in the roster, including the same user appearing across multiple role groups;
each group's `mode` is the pinned `countersign_mode`. Resolution errors are
returned before any gate row is created: no configured or resolved checker is
`422 ROLE_UNMAPPED` with `角色未分配`, and a candidate without human
`gate.vote` permission is `422 ROLE_FORBIDDEN`; resolution is audited.
Per-role or resolver-reported exemption is not supported; only whole-gate
template exemption is recognized. An active (`pending` or `partially_passed`)
gate rejects another submission for the same requirement and stage
(`422 INVALID_EDGE`); a `passed` or `exempt` gate is terminal for that stage and
also rejects resubmission until superseded by a previous-stage return. A
`returned`, `rejected`, or `superseded` round can be resubmitted and receives
`round = previous.round + 1`, `previous_gate_id`, a newly frozen roster, and no
inherited votes. A `paused` round cannot be resubmitted through `POST /gates`
and must use the explicit `POST /gates/{id}/reopen` action.

Explicit exemption: only when the pinned template gate sets `allow_exempt`
true (whole gate), submission creates a system-generated `exempt` record with
`source: "exempt"`, `exempt: true`, `basis: "template_allow_exempt"`, empty
roster/checkers/votes, and `decided_by`/`decided_at` empty (system-generated,
never the submitter or agent). Evidence validation runs before the exemption
branch: when `evidence_required` is also true and `proof` is missing, submission
returns `422 EVIDENCE_REQUIRED` and creates no gate row. No independent
exemption approval/request and no `gate_config` exemption basis exist; a
missing checker otherwise blocks and never silently passes. Exemption emits
`gate.exempted`, an outbox row, an audit record, and no checker notices.

`POST /gates/{id}/vote` is a human-only `gate.vote` action requiring
`If-Match: rev`; agents are rejected with `403 HUMAN_REQUIRED` and are not
members of eligible rosters. Body fields are `result` (`pass`, `return`,
`reject`), optional `reason` (required and non-empty for `return`/`reject`, at
most 4000 characters; also required for an explicit SoD override), optional
`proof`, and optional `return_to` (`current` or `previous`, valid only for
`return`). Only a checker in a frozen role group may vote; duplicate voting in
a round is `422 INVALID_EDGE`. `countersign_mode` applies inside each role
group and every configured role group must be satisfied before the gate passes:
`all` requires every member of the group to pass, `any` passes the group on the
first pass from any member of that group, and `sequential` requires every
member of the group to pass in the group's frozen order (a checker present in
multiple sequential groups votes only when next in each group). No single role
group can pass the whole gate; a partial pass moves the round to
`partially_passed` without advancing the stage. Any `return` or `reject`
terminates the round immediately and records the opinion, `decided_by` (the
actual human checker), and `decided_at`. `return_to=previous` is allowed only
when the frozen configuration's `return_to` is `previous` (otherwise
`422 INVALID_EDGE`) and sets `returned_stage` to the nearest preceding enabled
stage (or the current stage when none exists), superseding target and later
effective rounds as described above. Independently of `separation_of_duties`,
the union of all `sequential` role-group orders must be acyclic at submission
time; a joint cycle is rejected before any gate row, event, or notice with
`422 INVALID_EDGE` (`stage gate sequential role order is not jointly
satisfiable`). Passing or exemption sets
`next_executable_stage` to the next enabled configured stage (or omits the next
stage value when none follows); returned/rejected rounds report the current or
returned stage as `next_executable_stage`. A stale `If-Match` or a losing
concurrent vote returns `409 REV_CONFLICT` with no writes; a vote on a
non-active gate returns `422 INVALID_EDGE`. If a frozen checker's human
`gate.vote` permission is revoked, reading or voting on the active gate pauses
it to `paused` (emitting `gate.paused` and `gate.pause` audit) and an explicit
`POST /gates/{id}/reopen` (requiring `If-Match` on the paused rev and
`gate.create`) opens a fresh round with a re-resolved roster while preserving
all old rounds and votes immutable. The reopen is bound to both the requested
round and the client-validated `If-Match` revision: after refreshing checker
eligibility, if the current round revision differs from `If-Match` (for
example because a concurrent pause advanced it), the request is rejected with
`409 REV_CONFLICT` and no gate/event/notice/audit write. Inside the
requirement row lock the store binds that `If-Match` revision and revalidates
that the requested round is still the latest round for its stage, remains
`paused`, and matches the bound revision; a historical paused round that is no
longer latest is rejected (`422 INVALID_EDGE`, stale revision
`409 REV_CONFLICT`) with no writes, and `gate.reopen` audit `reopened_from`
equals the actual predecessor. The new round preserves the paused round's
`actual_executor_user_id` (including empty); the reopening actor is recorded
separately as creator/submitter and audit `reopened_by`, and a reopen request
cannot replace the preserved executor. The reopening actor is never inferred
as the actual executor for SoD: the reopened round's executor subject is
exactly the preserved value, so when that value is empty the operator remains
eligible to vote even as the sole checker.

Separation of duties compares the actual human executor. When
`separation_of_duties` is true (default), the actual executor cannot check the
gate: a vote attempt returns `403 DENIED`, writes no vote or event, and records
a denied `gate.vote` audit. At submission time the server checks that the
resolved roster can satisfy the countersign without the executor: an
`all`/`sequential` role group that includes the executor, or an `any` role group
with no eligible non-executor, is rejected before any gate row is created with
`422 INVALID_EDGE` and the message
`检查人与执行人相同且职责分离已开启，请改派检查人或显式配置兼任`, with no silent
downgrade or stuck pending gate. When the pinned configuration explicitly sets
`separation_of_duties: false`, the same person may vote, but an explicit
reason is required and the vote and gate truthfully record
`actual_checker`, `separation_of_duties: false`,
`separation_of_duties_override: true`, and
`separation_of_duties_override_basis: "stage_gate.separation_of_duties=false"`
in the vote view, decision response, event, success audit, and persisted vote
(`sod_override_basis`). A pure agent submission without a recorded human
executor has no executor subject to SoD, so an eligible authorized human
checker is not blocked by proxy attribution; a manual reopen of such an
empty-executor round preserves that empty executor and does not attribute the
reopening operator as executor. Human submissions always persist their
submitter as `actual_executor_user_id` (an explicit non-empty value must equal
the canonical submitter UUID; invalid or differing values are rejected
`400 INVALID_FIELD`), so SoD continues to block the human submitter.
Creator/submitter attribution, including a reopening operator, is never used
as a fallback executor.

The architecture-design node is executed through the same stage-gate engine:
a template configures its stage (for example `S2`) with the required role
groups (for example `tech_manager` approval and `developer` implementability
countersign), and checkers pass/return through the generic endpoint above. No
requirement-domain architecture editing is introduced.

`GET /gates` accepts query scope plus `view=all|pending|to_me|submitted`,
optional comma-separated `status` values (`pending`, `partially_passed`,
`passed`, `returned`, `rejected`, `exempt`, `paused`, `superseded`),
`subject_kind=requirement`, `subject_id` or `requirement_id`, `stage`, and
standard pagination; each item is authorized with `gate.read` object
authorization and sorted by `updated_at DESC, id DESC`. `to_me` lists active
gates for which the caller is an eligible checker under the frozen role groups,
group countersign rules, sequential order, duplicate-vote, and separation-of-
duties rules; `pending` lists active gates; `submitted` lists gates the caller
submitted directly or through an agent task effective user. `GET /gates/{id}`
reads one record with `gate.read` and eligible `allowed_actions` (`["vote"]`
only for an eligible human active-gate checker, `["reopen"]` for a paused gate
when the caller may `gate.create`). Cross-tenant reads/writes and missing IDs
return `404 NOT_FOUND`. Response objects include `id`, `scope`, `rev`,
`subject`, `stage`, `name`, `round`, `template_id`, `template_version`,
`template_rev`, `status`, `source`, optional `basis`, `exempt`, frozen `config`,
`roster`, `checkers`, `votes`, optional `proof`, submitter fields, optional
`actual_executor_user_id`, `return_to`/`returned_stage` when set,
`next_executable_stage`, optional `outcome_reason`/`previous_gate_id`/
`decided_by`/`decided_at`, and audit timestamps. Vote items expose
`actual_checker`, `separation_of_duties`,
`separation_of_duties_override`, and
`separation_of_duties_override_basis` when overridden. The vote response
repeats `result`, `actual_checker`, `round`, `source`, `status`,
`next_executable_stage`, `return_to`/`returned_stage` when relevant, the vote
item, optional `superseded_gate_ids`, and `event_id`.

Gate writes append immutable process events on stream `requirement:<id>` with
source `demand` and contiguous per-`(tenant, source, stream)` sequence, plus an
outbox row and notices in the same transaction: `gate.submitted`,
`gate.resubmitted` (round > 1), `gate.exempted`, `gate.partially_passed`,
`gate.passed`, `gate.returned`, `gate.rejected`, and `gate.paused`. Event
payloads carry the gate/subject/stage/round/status/source, submitter kind and
effective user, `actual_executor_user_id`, frozen config/role-group roster/
checkers, proof presence, result, `actual_checker`, `checker_role`, SoD flags
and `sod_override_basis`, return target/returned stage, `superseded_gate_ids`,
and next executable stage; submission notifies the frozen checkers, while
terminal pass/return/reject notifies the submitter's effective user when
present. Exempted gates carry `source: "exempt"` and `basis:
"template_allow_exempt"` with no notices. Audit actions `gate.create`,
`gate.vote`, `gate.pause`, and `gate.reopen` record desensitized gate metadata
(scope, stage, round, template refs, status/source/exempt/basis, rev,
roster/checker counts, actual executor, invalid checkers for pause, result/
actual checker/SoD flags and basis, superseded gate IDs, event ID,
`reopened_from`/`reopened_by` on reopen, and reason-presence booleans without
reason text). Under EX-16, closing or archiving
a requirement returns `409 GATE_PENDING` without mutating the requirement when:
any gate is active (`pending`/`partially_passed`), or the requirement has left
its template initial state (or has any gate round) and any enabled required
stage gate lacks a latest effective `passed`/`exempt` round (missing,
pending/partial, returned/rejected not repassed, superseded, or paused). A
requirement still in its template initial state with no gate rounds may be
closed or archived early; in-flight handovers continue to return
`409 HANDOVER_LOCKED`. The guard and gate open share the requirement row lock
(and in-memory subject lock) and revalidate inside the write transaction so a
closed requirement can never end with an active gate under concurrency. The
same guard is also revalidated inside close-class handover create/transition
transactions after taking the requirement row lock and inside final handover
acceptance, so a close-class handover and an active stage gate cannot coexist:
when the gate wins, close-class handover creation/transition returns
`409 GATE_PENDING` with no handover lock; when the handover wins, gate
submission returns `409 HANDOVER_LOCKED` (or `422 INVALID_EDGE` if an acceptance
already closed the requirement) with no gate row. Non-terminal handover paths
do not attach this guard. The same guard is reusable by later
acceptance/release close flows.

Create response (`201 Created`):

```json
{
  "data": {
    "id": "22222222-2222-4222-8222-222222222222",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 1,
    "subject": {"kind": "requirement", "id": "11111111-1111-4111-8111-111111111111"},
    "stage": "S2",
    "name": "Architecture design",
    "round": 1,
    "template_id": "44444444-4444-4444-8444-444444444444",
    "template_version": 1,
    "template_rev": 1,
    "status": "pending",
    "source": "votes",
    "exempt": false,
    "config": {
      "stage": "S2",
      "name": "Architecture design",
      "enabled": true,
      "roles": ["tech_manager", "developer"],
      "countersign_mode": "all",
      "evidence_required": true,
      "allow_exempt": false,
      "separation_of_duties": true,
      "handover_required": false,
      "return_to": "current",
      "stage_order": ["S1", "S2", "S3"]
    },
    "roster": [
      {
        "role": "tech_manager",
        "users": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd"],
        "source": "project",
        "mode": "all",
        "policy_rev": 3
      },
      {
        "role": "developer",
        "users": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
        "source": "project",
        "mode": "all",
        "policy_rev": 3
      }
    ],
    "checkers": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
    "votes": [],
    "proof": {"type": "link", "ref": "https://docs.example/architecture-v1"},
    "submitted_by": "efefefef-efef-4efe-8fef-efefefefefef",
    "submitted_by_kind": "agent",
    "submitted_by_user": "f1f1f1f1-f1f1-41f1-81f1-f1f1f1f1f1f1",
    "return_to": "current",
    "next_executable_stage": "S2",
    "created_by": "efefefef-efef-4efe-8fef-efefefefefef",
    "updated_by": "efefefef-efef-4efe-8fef-efefefefefef",
    "created_at": "2026-12-27T13:00:00Z",
    "updated_at": "2026-12-27T13:00:00Z"
  },
  "allowed_actions": [],
  "trace_id": "trace-gate-create"
}
```

Vote decision response (`200 OK`; passing the final checker of an all-countersign
round):

```json
{
  "data": {
    "gate": {
      "id": "22222222-2222-4222-8222-222222222222",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "rev": 4,
      "subject": {"kind": "requirement", "id": "11111111-1111-4111-8111-111111111111"},
      "stage": "S2",
      "name": "Architecture design",
      "round": 1,
      "template_id": "44444444-4444-4444-8444-444444444444",
      "template_version": 1,
      "template_rev": 1,
      "status": "passed",
      "source": "votes",
      "exempt": false,
      "config": {
        "stage": "S2",
        "name": "Architecture design",
        "enabled": true,
        "roles": ["tech_manager", "developer"],
        "countersign_mode": "all",
        "evidence_required": true,
        "allow_exempt": false,
        "separation_of_duties": true,
        "handover_required": false,
        "return_to": "current",
        "stage_order": ["S1", "S2", "S3"]
      },
      "roster": [
        {
          "role": "tech_manager",
          "users": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd"],
          "source": "project",
          "mode": "all",
          "policy_rev": 3
        },
        {
          "role": "developer",
          "users": ["eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
          "source": "project",
          "mode": "all",
          "policy_rev": 3
        }
      ],
      "checkers": ["dddddddd-dddd-4ddd-8ddd-dddddddddddd", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee"],
      "votes": [
        {
          "id": "55555555-5555-4555-8555-555555555555",
          "gate_id": "22222222-2222-4222-8222-222222222222",
          "user_id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
          "actual_checker": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
          "role": "tech_manager",
          "round": 1,
          "result": "pass",
          "separation_of_duties": true,
          "separation_of_duties_override": false,
          "voted_at": "2026-12-27T13:02:00Z"
        },
        {
          "id": "66666666-6666-4666-8666-666666666666",
          "gate_id": "22222222-2222-4222-8222-222222222222",
          "user_id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
          "actual_checker": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
          "role": "developer",
          "round": 1,
          "result": "pass",
          "separation_of_duties": true,
          "separation_of_duties_override": false,
          "voted_at": "2026-12-27T13:03:00Z"
        }
      ],
      "proof": {"type": "link", "ref": "https://docs.example/architecture-v1"},
      "submitted_by": "efefefef-efef-4efe-8fef-efefefefefef",
      "submitted_by_kind": "agent",
      "submitted_by_user": "f1f1f1f1-f1f1-41f1-81f1-f1f1f1f1f1f1",
      "return_to": "current",
      "next_executable_stage": "S3",
      "decided_by": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
      "decided_at": "2026-12-27T13:03:00Z",
      "created_by": "efefefef-efef-4efe-8fef-efefefefefef",
      "updated_by": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
      "created_at": "2026-12-27T13:00:00Z",
      "updated_at": "2026-12-27T13:03:00Z"
    },
    "id": "22222222-2222-4222-8222-222222222222",
    "scope": {
      "kind": "project",
      "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
      "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
      "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
    },
    "rev": 4,
    "gate_id": "22222222-2222-4222-8222-222222222222",
    "stage": "S2",
    "round": 1,
    "result": "pass",
    "status": "passed",
    "actual_checker": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
    "source": "votes",
    "next_executable_stage": "S3",
    "return_to": "current",
    "separation_of_duties": true,
    "separation_of_duties_override": false,
    "vote": {
      "id": "66666666-6666-4666-8666-666666666666",
      "gate_id": "22222222-2222-4222-8222-222222222222",
      "user_id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
      "actual_checker": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
      "role": "developer",
      "round": 1,
      "result": "pass",
      "separation_of_duties": true,
      "separation_of_duties_override": false,
      "voted_at": "2026-12-27T13:03:00Z"
    },
    "event_id": "77777777-7777-4777-8777-777777777777"
  },
  "allowed_actions": [],
  "trace_id": "trace-gate-vote"
}
```

### 6.12 Acceptance stages, final acceptance, and user final confirmation

Acceptance records are persisted in `collab.acceptance` and are independent of
`collab.gate`. A template may configure zero or more acceptance definitions.
Stage acceptance (`stage_acceptance`), final overall acceptance
(`final_acceptance`), and user final confirmation (`user_final`) are distinct
kinds and can never overwrite gate rows or each other. Internal completion,
stage gates, final acceptance, and user final acceptance are layered: an
internal completion state, a gate pass, an exemption, or a passed final
acceptance never creates or passes a user final confirmation record.

Endpoints (all mounted under `/api/collab/v1`, as listed in the endpoint table):

- `POST /acceptances` creates a pending acceptance round. Request fields:
  `scope` (required), `subject` (`{kind: "requirement", id}`), optional `key`,
  `kind`, `name`, `criteria`, `assignee`, `assignees`, `roles`, and `proof`.
  Creation requires `acceptance.create` on the request scope and also passes
  object-level authorization against the loaded requirement's actual scope, so
  a broad request scope that covers a hidden project never creates a record or
  leaks template, criteria, or assignee data from that project; the denial is
  `403 DENIED` (or the standard hidden-object `404 NOT_FOUND` when visibility
  rules require it) and records a denied audit row. `POST /gates` and
  `POST /handovers` apply the same object-level authorization.
  When the pinned template configures acceptances (`len(acceptances) > 0`),
  `key` selects the definition; when `key` is omitted, exactly one matching
  `kind` definition must exist, and an unknown key or omitted key that does not
  resolve to exactly one matching definition is `400 INVALID_FIELD` (with the
  offending field name). Ad-hoc acceptances are allowed only when the pinned
  template configures zero acceptance definitions (`len(acceptances) == 0`);
  in that case `kind` is required and must be one of `stage_acceptance`,
  `final_acceptance`, or `user_final`, and `key` defaults to `kind` when
  omitted. Missing or invalid `kind` returns `400 INVALID_FIELD` and creates no
  row in either the memory or PostgreSQL store. `stage_acceptance` requires at
  least one configured role or explicit assignee; `final_acceptance` and
  `user_final` accept optional explicit `roles`/`assignees` and otherwise use
  the server resolution rules below.
  Creating or resubmitting `final_acceptance` validates the pinned template's
  enabled stage gates in template order: every enabled stage gate (S1–S4 in the
  default template) must have its latest effective round `passed` or `exempt`,
  otherwise the request returns `422 INVALID_EDGE` naming the earliest
  unpassed stage. When the pinned template configures any `final_acceptance`
  definition, `user_final` cannot be created or confirmed until every
  configured `final_acceptance` definition has a latest `passed` round;
  otherwise the request returns `422 INVALID_EDGE` naming the final key. This
  ordering is enforced both in the HTTP service and authoritatively inside
  both store implementations, so direct store calls cannot bypass it.
  Acceptance creation never auto-creates, auto-passes, or rewrites another
  acceptance, gate, or requirement row.
  Creating a key that already has a pending round, or already passed/exempt,
  returns `422 INVALID_EDGE`. A returned or rejected key can be resubmitted:
  the store allocates the next `round` (starting at 1) and links
  `previous_acceptance_id` to the latest round. Returning or rejecting is
  record-only: `return_to` is the configured target, `returned_to` reports the
  recorded target on the decided round, and the same key may be resubmitted;
  it never automatically moves the requirement back to a prior state, resets
  or supersedes stage-gate rows, or changes requirement lifecycle state. The
  `rejected` acceptance result is the non-passing terminal decision of that
  round. It is a contract-level extension enum aligned with the implementation
  FSM: ARCH-MUL-002 v1.0 §3.3 enumerates `pending`, `passed`, `returned`, and
  `exempt` only, while this contract and the implementation FSM additionally
  accept `rejected` from human decisions. Like `returned`, `rejected` leaves
  gates and requirement state untouched and allows a new round for the same
  key. The response `data` is the
  `AcceptanceView` with `id`, `scope`, `rev`, `subject`, `key`, `name`, `kind`,
  `round`, `template_id`, `template_version`, `template_rev`, `status`,
  `result`, `state`, `source`, `fallback_source`, `decision_source`,
  `assignee`, `assignees`, `roles`, `criteria`, `evidence_required`, `proof`,
  `reason`, `opinion`, `return_to`, `returned_to`, `decided_by`,
  `actual_acceptor`, `decided_at`, `baseline_id`, `baseline_no`,
  `previous_acceptance_id`, `created_by`, `updated_by`, `created_by_kind`,
  and timestamps, plus caller-scoped `allowed_actions` (`["decide"]` for a
  pending human assignee with permission, otherwise `[]`).
- `GET /acceptances?scope...` lists acceptance views with per-item
  authorization. Filters: `view=all|pending|to_me|submitted` (aliases `todo`/
  `mine` for `to_me`, `initiated`/`created` for `submitted`), `status` (alias
  `state`, `result`; comma-separated values from the acceptance result enum),
  `kind` (alias `acceptance_kind`; comma-separated values from the acceptance
  kind enum), `subject_kind=requirement`, `subject_id` (alias
  `requirement_id`), and `key`; `limit` and opaque `cursor` paginate with
  `updated_at DESC, id DESC` ordering.
- `GET /acceptances/{id}` returns one acceptance view and caller
  `allowed_actions`.
- `POST /acceptances/{id}/decide` is a resource write requiring `If-Match`
  with the current `rev`. A human assignee submits `result` of `passed`,
  `returned`, or `rejected`; `reason` (or `opinion`) is required for
  `returned`/`rejected` and both are stored as the decision reason. When
  `evidence_required` is true, either the decision proof or the submission
  proof must be present (`422 EVIDENCE_REQUIRED`). Eligibility is checked
  before result, reason, or proof validation: a non-assignee human always
  receives `403 DENIED` regardless of payload and the attempt is audited with
  `result: "denied"`; an agent principal always receives `403 HUMAN_REQUIRED`
  (the decision is never accepted from an agent even if the agent is delegated
  to an eligible human effective user). Stale `If-Match` returns
  `409 REV_CONFLICT`; deciding an already-decided round returns
  `422 INVALID_EDGE`. Deciding a `user_final` acceptance before its configured
  `final_acceptance` is passed returns `422 INVALID_EDGE`. A successful decision
  increments `rev` and returns `AcceptanceDecisionView` with top-level
  `status`, `result`, `actual_acceptor`, `decided_by`, `round`, `source`,
  `fallback_source`, `decision_source`, `returned_to`, `reason`, `opinion`,
  `proof`, `event_id`, and nested `acceptance`.

Assignment resolution and sources:

- Configured roles are resolved through the shared people resolver with
  `acceptance.decide` (or `acceptance.user_confirm` for `user_final`) and the
  current requirement. Role resolution never uses template exemption; an
  exemption result is `422 INVALID_EDGE`, and no eligible user is
  `422 ROLE_UNMAPPED`. Explicit assignees must be canonical UUID human users
  with the required permission; an unauthorized or non-human assignee is
  `422 ROLE_FORBIDDEN`. `source` records `designated` when roles or assignees
  came from the request, otherwise `configured_role` or
  `configured_assignee`.
- `final_acceptance` with no roles/assignees resolves the fallback chain
  requirement owner → project lead → requirement creator. `source` records how
  the human acceptor was resolved (`designated`, `configured_role`,
  `configured_assignee`, or for the chain `requirement_owner`,
  `project_lead`, `requirement_creator`). `fallback_source` currently mirrors
  `source` on every view/decision/event for compatibility, including explicit
  and configured sources that did not use fallback resolution; consumers must
  not infer that a fallback occurred solely from `fallback_source` being set.
  A candidate that is specified but lacks acceptance permission (or is not a
  valid human candidate) blocks with `422 ROLE_FORBIDDEN` and does not fall
  through to the next candidate. When no candidate exists the request blocks
  with `422 ROLE_UNMAPPED`. The decided record stores both the actual human
  acceptor and the resolution source.
- `user_final` with no roles/assignees resolves only the original requirement
  creator (`source=requirement_creator`); a missing creator is
  `422 ROLE_UNMAPPED` and an unauthorized creator is `422 ROLE_FORBIDDEN`.
  `user_final` decisions use the dynamic `acceptance.user_confirm` permission
  (section 7) and are never inferred from `final_acceptance` or internal
  completion.

Events, notices, audit, and default template:

- Every create/decide appends an immutable event on stream
  `requirement:<requirement_id>` with type `acceptance.submitted`,
  `acceptance.resubmitted`, `acceptance.passed`, `acceptance.returned`, or
  `acceptance.rejected`; `refs` carries `acceptance_id`, `subject_kind`,
  `subject_id`, `key`, `kind`, and `round`, and `payload` carries status,
  source, decision source, assignees, evidence/proof flags, template snapshot
  refs, and previous acceptance ref. Outbox rows and notices (pending
  assignees on creation; human creator on decision) commit atomically with the
  acceptance mutation. Audit records `acceptance.create` and
  `acceptance.decide` carry desensitized metadata (`scope_kind`,
  `acceptance_id`, `subject_*`, `key`, `kind`, `round`, `template_*`,
  `source`/`fallback_source`, `decision_source`, `evidence_required`,
  `proof_present`, `assignee_count`, `return_to`, `rev`, and decision result/
  actual acceptor/return target); raw proof content is not recorded in audit.
  Events and outbox payloads likewise carry only `proof_present` and never the
  raw `proof` object; the raw proof remains only on the acceptance record and
  its authorized view. Denied create/decide attempts record
  `result: "denied"` with the error code.
- `DefaultWorkflowTemplateConfig` describes the default S1–S5 flow.
  `POST /templates/default` (body `{scope}`, permission `template.create` on the
  requested scope) is the authorized runtime entry; `SeedDefaultWorkflowTemplate`
  is the underlying atomic operation. It checks only that exact `(tenant,
  scope, type)` has no active requirement template (it does not inspect
  inherited wider-scope templates), returns an existing active template
  unchanged with `200` and no new write, and otherwise creates a draft and
  activates it transactionally under a scope advisory lock with unique-version
  retry, returning `201`. Concurrent or repeated calls therefore yield exactly
  one active template (the highest-version active row, ties by lowest ID) and
  the first creator is audited for `template.create`. The seeded template is type
  `requirement`, name `默认需求流程`, created as a draft and activated. Its four
  stage gates are S1 产品确认 (`product_manager`), S2 架构确认 (`tech_manager`),
  S3 开发确认（含单元测试） (`developer`), and S4 测试确认 (`tester`), all
  enabled in `all` countersign mode with evidence required, exemption
  disallowed, and separation of duties enabled. Unit tests are part of the S3
  evidence and are not a separate stage (there is no S5 or `unit_test` gate).
  Its acceptance definitions are `final_overall_acceptance` (最终整体验收,
  `final_acceptance`, no fixed assignees so the fallback chain applies,
  evidence required, return target S3) and `user_final_confirmation`
  (用户最终验收, `user_final`, no fixed assignees, evidence not required,
  return target `resubmit`). Gate passes never auto-create acceptance rows;
  creating and deciding the final acceptance (S5) never creates or passes the
  separate user final confirmation, which is only recorded by an explicit
  human confirmation.

- `exempt` is a reserved acceptance status: the enum and read paths expose it
  and template gates may exempt gate rows, but there is no acceptance
  exemption configuration or write path today; humans cannot submit it.

## 7. Acceptance decision mapping

`POST /acceptances/{id}/decide` uses `acceptance.decide` by default.
When the loaded acceptance record is a `user_final` acceptance
(`Subtype == "user_final"` or `Kind == "user_final"`), the guard requires
`acceptance.user_confirm` instead. Both keys are human-only and the dynamic
mapping replaces the default key rather than adding a second check. A policy
deny on `acceptance.user_confirm` wins over any allow on `acceptance.decide`.
Internal completion, stage acceptance, final acceptance, exemptions, and user
final acceptance remain separate records; internal state never substitutes for
a user confirmation record.

The decision request accepts a human result of `passed`, `returned`, or
`rejected` with optional reason and required evidence as defined by the
acceptance/template. `pending` is the system initial state and `exempt` is
system-generated for configured exemptions; neither can be submitted through
the decide endpoint.

## 8. Permission key catalog

Each key maps to exactly one catalog operation. Every key is either directly
bound to at least one endpoint row in section 9, or listed in the explicit
dynamic mapping whitelist in section 8.3 and section 11 (an endpoint resolves
the key from resource state, for example `acceptance.user_confirm`, or checks
it as a secondary scope-change key). A key that is neither directly referenced
by an endpoint nor in that whitelist is a contract error. `DefaultRole` is the default grant
class used when no explicit policy applies: `guest` (read-only defaults,
inherited by members and admins), `member` (member and admin), or `admin`
(scope admin only: tenant admin, workspace owner/admin, or project lead for
project scope). `HumanOnly=yes` rejects agent principals with
`403 HUMAN_REQUIRED` on readable objects.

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
| `iteration.update` | no | member | Edit iteration fields and perform non-terminal transition state changes |
| `iteration.reopen` | no | admin | Reopen a completed or cancelled iteration (leaving a terminal state; replaces `iteration.update`, audited) |
| `iteration.scope_change` | no | admin | Change an iteration's scope before sync (secondary check on old and new scopes; locked after sync) |
| `iteration.archive` | no | admin | Archive iterations |
| `release.read` | no | guest | View releases |
| `release.create` | no | admin | Create releases (default: scope admin or project lead) |
| `release.update` | no | member | Edit release fields and transition release state |
| `release.scope_change` | no | admin | Change a release's scope before sync (secondary check on old and new scopes; locked after sync) |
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

Policy administration (`GET /policies`, `POST /policies`, `PATCH
/policies/{id}`, `DELETE /policies/{id}`) stores tenant-scoped explicit
policies in `collab.policy`; `subject_id` is TEXT so role keys are stored
alongside UUID subjects. Create and update validate `action` as `*` or a known
permission key, `subject_kind` as `role`, `user`, `agent`, or `workspace`,
`subject_id` as a known role key or canonical UUID for the other kinds, and
`effect` as `allow` or `deny`; explicit `null` and empty PATCH bodies are
rejected. Updates and deletes use `If-Match` revision CAS. An update that
changes `scope` requires `policy.manage` on the target scope and the new scope
must cover the stored scope; a same-tenant narrowing (for example workspace to
project), cross-workspace move, or other non-covering target returns
`422 SCOPE_MISMATCH` with a denied `policy.manage` audit (old/new scope keys),
leaves the policy fields and `rev` unchanged, and writes no success audit.
Expansion (project to workspace) and same-scope updates remain valid (rev
bumps, success audit records old/new scope keys when the scope changes);
cross-tenant target scopes are hidden as `404 NOT_FOUND`. Lists filter by exact requested scope plus optional
`action`, `subject_kind`, and `subject_id`, ordered by ID; cross-tenant policies
are hidden as `404 NOT_FOUND`. Successful create, update, and delete record a
`policy.manage` success audit. Deny wins and no-match denies remain unchanged
for policies created through this API.

### 8.2 Scope admin

A caller is a scope admin when they are an active tenant admin, or (for
workspace/project scope) a workspace owner/admin, or (for project scope) the
project lead. Scope admins receive every permission on default.

### 8.3 Operation-to-key mapping, secondary checks, and boundaries

| Operation | Key(s) | Entry endpoint | Check mode |
| --- | --- | --- | --- |
| Create iteration | `iteration.create` | `POST /iterations` | Primary permission on the requested scope. |
| Edit iteration fields | `iteration.update` | `PATCH /iterations/{id}` | Primary on the target. If the body includes `scope`, it is the target new scope (not a requested visibility scope); the public guard checks the independent `iteration.scope_change` on the old and new scopes, same tenant, sync lock, and all associated edge scopes; audits distinguish authorized and applied phases. |
| Transition iteration | `iteration.update` or `iteration.reopen` | `POST /iterations/{id}/transition` | Primary on the target in the public guard. If the current state is `completed` or `cancelled` and `to` differs, `iteration.reopen` replaces `iteration.update`; a passed authorization is audited with `phase: "authorized"`, while only a 2xx handler records `phase: "applied"` with `from_state`, `to_state`, and `reopen: true`. Stale rev and handler failures never record an applied reopen. |
| Create release | `release.create` | `POST /releases` | Primary permission on the requested scope. |
| Edit release fields | `release.update` | `PATCH /releases/{id}` | Primary on the target. If the body includes `scope`, it is the target new scope (not a requested visibility scope); the public guard checks the independent `release.scope_change` on the old and new scopes, same tenant, sync lock, and all associated edge scopes; audits distinguish authorized and applied phases. |
| Decide acceptance | `acceptance.decide` or `acceptance.user_confirm` | `POST /acceptances/{id}/decide` | Primary on the target. For a `user_final` acceptance, `acceptance.user_confirm` replaces `acceptance.decide` (section 7). |
| Configure templates | `template.create`, `template.update`, `template.archive` | `POST /templates`, `POST /templates/default`, `PATCH /templates/{id}`, `POST /templates/{id}/activate`, `DELETE /templates/{id}`, `POST /templates/{id}/archive` | Primary on the template scope; `PATCH` and `activate` use `template.update`; `DELETE` (draft) and `POST /archive` (active) use `template.archive`. Configuration content and lifecycle transitions are validated by the handler and audited (`template.create`, `template.update`, `template.activate`, `template.archive`). |
| Read resources and lists | The resource's `.read` key, for example `requirement.read`, `iteration.read`, `release.read` | Corresponding `GET` endpoints | Primary on scope; object reads check visibility first; list endpoints filter unauthorized items before pagination. |
| Read or export events | `event.read` | `GET /events` and `GET /events?format=csv` | Primary; returns authorized change/process history only. |
| Read audit | `audit.read` | `GET /audit` | Primary; audit data only. |
| Export audit | `audit.export` | `GET /audit/export` | Primary; audit data only. |

Dynamic mapping whitelist. Exactly four keys are resolved by resource state
instead of being the static `Permission` column of a single endpoint row:

1. `acceptance.user_confirm` replaces `acceptance.decide` on
   `POST /acceptances/{id}/decide` when the loaded acceptance is `user_final`.
2. `iteration.reopen` replaces `iteration.update` on
   `POST /iterations/{id}/transition` when leaving `completed` or `cancelled`.
3. `iteration.scope_change` is a secondary check on `PATCH /iterations/{id}`
   when `scope` is present.
4. `release.scope_change` is a secondary check on `PATCH /releases/{id}` when
   `scope` is present.

These mappings are implemented in the guard and authorizer, not selected by
clients. A key in this list is still a first-class catalog key with deny-wins
evaluation, human-only and default-role semantics, and audit recording. The
catalog integrity test asserts that every other permission key is directly
referenced by at least one endpoint row and that a key is not both directly
bound and dynamically mapped.

Creation defaults: `iteration.create` and `release.create` default to scope
admin or project lead only (`admin` class); templates, bindings, and policies
are also `admin` by default. Explicit policies can grant or revoke them by
role, user, agent, or workspace. Tenant-pool items spanning workspaces require
explicit sharing and per-object permission; workspace scope covers only its
projects; project scope covers only itself. Default create grants are evaluated
as ordinary policy/default decisions and can be denied by any matching deny
policy.

Template configuration boundary: templates configure workflow data such as
states, allowed edges, required fields, comments, evidence, stage gates,
acceptance stages, custom fields, and receiver/role rules, and may designate an
acceptance as `user_final`. Template content cannot create, rename, grant, or
revoke permission keys; cannot change a key's `HumanOnly` flag, default role
class, deny-wins order, or runtime checks; and cannot give an assignee access
to an operation. Role bindings resolve who fills a role; if a resolved assignee
lacks the permission required for the role action, the operation fails with
`422 ROLE_FORBIDDEN`. Template edits require the template permission keys and
are audited.

Read, event, and audit boundaries:

- Ordinary business reads require the resource's `.read` permission and apply
  object visibility and scope filtering; unauthorized objects are never
  counted or returned in lists.
- `GET /events` and its `format=csv` export require `event.read`. They expose
  the authorized change history and process timeline (including business
  events used for sync) and never expose audit records or grant audit access.
  Events are immutable; there is no update or delete route.
- `GET /audit` requires `audit.read`; `GET /audit/export` requires
  `audit.export`. Neither grants access to business objects or process event
  content. Platform administrators have only the human `audit.read` default
  until an explicit platform-level decision broadens it; `audit.export` is
  currently denied for them by default.
- Audit records store actor/target identifiers, result, reason code, and the
  desensitized metadata described in section 3.3; they are not a substitute
  for authorized business reads or event history.

## 9. Endpoint catalog

`Scope` column: `query` reads scope from query parameters, `body` reads the
`scope` object from the JSON body, `resource` loads the target resource and
uses its scope. Every write requires `Idempotency-Key`; writes on `resource`
routes also require `If-Match`, except `POST /resolve` (read-only despite
`POST`). Resource route loaders must resolve the object by ID globally across
the domain and must not pre-filter by caller visibility; the authorizer applies
the visibility, human-only, action-permission, and requested-scope checks in
the order defined in section 3.3. A missing or hidden object returns the same
`404 NOT_FOUND` response. Status values in behavior text match the domain
enums in section 5 and the dynamic mappings in sections 7, 8.3, and 11.

| Method | Path | Permission | Scope | Behavior |
| --- | --- | --- | --- | --- |
| GET | `/templates` | `template.read` | query | List templates (nearest complete version inherited project → workspace → tenant) |
| POST | `/templates` | `template.create` | body | Create template version |
| POST | `/templates/default` | `template.create` | body | Create or get the default S1-S5 workflow template (idempotent) |
| GET | `/templates/{id}` | `template.read` | resource | Get template |
| PATCH | `/templates/{id}` | `template.update` | resource | Update template config (fields, states, transitions, stage gates, acceptance, custom fields) |
| DELETE | `/templates/{id}` | `template.archive` | resource | Archive an unreferenced template draft |
| POST | `/templates/{id}/archive` | `template.archive` | resource | Archive an active template version (active → archived; stops participating in effective resolution) |
| POST | `/templates/{id}/activate` | `template.update` | resource | Activate template draft version (draft → active; active versions are immutable) |
| GET | `/requirements` | `requirement.read` | query | List requirements (view=all\|participating\|created\|pending\|stale, per-item authorization) |
| POST | `/requirements` | `requirement.create` | body | Create requirement |
| GET | `/requirements/{id}` | `requirement.read` | resource | Get requirement |
| PATCH | `/requirements/{id}` | `requirement.update` | resource | Edit requirement fields allowed by its state |
| DELETE | `/requirements/{id}` | `requirement.archive` | resource | Archive requirement (no hard delete) |
| POST | `/requirements/{id}/transition` | `requirement.transition` | resource | Transition requirement state (validates template edges, required fields, comments, assignees, handover lock, baseline gate) |
| GET | `/requirements/{id}/nominations/{role}` | `requirement.read` | resource | Get requirement role nominations (ordered active users and rev) |
| PUT | `/requirements/{id}/nominations/{role}` | `requirement.update` | resource | Replace requirement role nominations (ordered deduped users, [] revokes) |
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
| POST | `/resolve` | `binding.read` | body | Resolve stage/acceptance role assignees (users, source, mode, blocked_reason, policy_rev, exempt, allow_basis) |
| GET | `/policies` | `policy.read` | query | List authorization policies |
| POST | `/policies` | `policy.manage` | body | Create allow/deny policy (deny wins) |
| PATCH | `/policies/{id}` | `policy.manage` | resource | Update authorization policy |
| DELETE | `/policies/{id}` | `policy.manage` | resource | Delete authorization policy |
| GET | `/iterations` | `iteration.read` | query | List iterations (master data and sync status) |
| POST | `/iterations` | `iteration.create` | body | Create iteration master data |
| GET | `/iterations/{id}` | `iteration.read` | resource | Get iteration |
| PATCH | `/iterations/{id}` | `iteration.update` | resource | Edit iteration fields or change scope (scope change requires `iteration.scope_change`, validates old/new scopes and all associated edges before sync; locked after sync) |
| DELETE | `/iterations/{id}` | `iteration.archive` | resource | Archive iteration |
| POST | `/iterations/{id}/transition` | `iteration.update` | resource | Transition iteration state (`plan`, `in_progress`, `completed`, `cancelled`; leaving `completed` or `cancelled` requires `iteration.reopen`) |
| GET | `/releases` | `release.read` | query | List releases (master data and sync status) |
| POST | `/releases` | `release.create` | body | Create release master data (major, patch, temporary; parent and merge-back flag) |
| GET | `/releases/{id}` | `release.read` | resource | Get release |
| PATCH | `/releases/{id}` | `release.update` | resource | Edit release fields or change scope (scope change requires `release.scope_change`, validates old/new scopes and all associated edges before sync; locked after sync) |
| DELETE | `/releases/{id}` | `release.archive` | resource | Archive release |
| POST | `/releases/{id}/transition` | `release.update` | resource | Transition release state (`plan`, `in_development`, `pending_publish`, `published`, `closed`, `cancelled`; non-terminal states can be cancelled) |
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
| GET | `/stories` | `story.read` | query | List stories with related and reverse traceability filters |
| POST | `/stories` | `story.create` | body | Create story under a confirmed-baseline epic |
| GET | `/stories/{id}` | `story.read` | resource | Get story detail with links, evidence, gaps, and trace |
| PATCH | `/stories/{id}` | `story.update` | resource | Edit story fields and state linkage |
| DELETE | `/stories/{id}` | `story.archive` | resource | Archive story |
| POST | `/stories/{id}/links` | `story.update` | resource | Link story to issue, iteration, release, or evidence (validates scope containment) |
| POST | `/stories/{id}/dispatch` | `story.dispatch` | resource | Dispatch story (binds main issue, execution sub-issues, assignee, stage; optional issue-creation port) |
| GET | `/handovers` | `handover.read` | query | List handovers |
| POST | `/handovers` | `handover.create` | body | Create handover (locks source object, freezes recipients) |
| GET | `/handovers/{id}` | `handover.read` | resource | Get handover |
| POST | `/handovers/{id}/decide` | `handover.decide` | resource | Decide handover: accept, reject, revoke, remind |
| GET | `/gates` | `gate.read` | query | List stage gate records |
| POST | `/gates` | `gate.create` | body | Submit stage gate deliverables (agents may submit) |
| GET | `/gates/{id}` | `gate.read` | resource | Get stage gate record |
| POST | `/gates/{id}/vote` | `gate.vote` | resource | Vote on stage gate: pass, return, reject (human only, round and roster frozen) |
| POST | `/gates/{id}/reopen` | `gate.create` | resource | Reopen a paused stage gate as a new round after checker eligibility changes |
| GET | `/acceptances` | `acceptance.read` | query | List acceptance stages |
| POST | `/acceptances` | `acceptance.create` | body | Create acceptance stage (stage_acceptance, final_acceptance, user_final) |
| GET | `/acceptances/{id}` | `acceptance.read` | resource | Get acceptance stage |
| POST | `/acceptances/{id}/decide` | `acceptance.decide` | resource | Decide acceptance stage: a human submits `passed`, `returned`, or `rejected`; `pending` and `exempt` are system-generated states (human only; `user_final` uses `acceptance.user_confirm`) |
| GET | `/events` | `event.read` | query | Process event timeline (entity filters, since, format=json\|csv export) |
| GET | `/events/options` | `event.read` | query | Filter options derived from visible events (field=entity or actor, q, limit, cursor) |
| GET | `/context` | `context.read` | query | Task context: {principal, refs, relations, valid_at} |
| GET | `/context/options` | `context.read` | query | Task options with visible context (as_of, q, limit, cursor) |
| GET | `/notices` | `notice.read` | query | List in-app notices (own only) |
| POST | `/notices/{id}/read` | `notice.read` | resource | Mark notice as read (own only; events are immutable) |
| GET | `/audit` | `audit.read` | query | View audit log (scope admin) |
| GET | `/audit/export` | `audit.export` | query | Export audit log (authorized) |
| GET | `/audit/options` | `audit.read` | query | Actor filter options derived from visible audit entries (field=actor, q, limit, cursor) |

## 10. Events

Events are immutable, append-only records. Correcting an event means appending a
new event. `GET /events` returns the timeline for authorized entities;
`format=csv` is an authorized export using `event.read`. An event is written in
the same transaction as the source business change and its delivery row. A
retry or resend reuses the original `event_id`; delivery is idempotent by
`event_id`.

Event sequences are allocated per `(tenant_id, source, stream_id)` while holding
a transaction-scoped advisory lock keyed by that tuple, taking `MAX(seq)+1` for
the same tuple. Two sources writing the same stream therefore each maintain
their own contiguous sequence starting at 1, and concurrent writers to the same
tuple are serialized without duplicates or gaps. The event row persists the
originating envelope `trace_id`; if appending the event or its outbox delivery
row fails, the whole transaction rolls back so master changes, child rows, the
allocated event and the outbox row never partially commit.

Event envelope v0.1:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `event_id` | uuid | yes | Stable globally unique ID; never regenerated on retry. |
| `tenant_id` | uuid | yes | Owning tenant. |
| `scope` | `Scope` | yes | Authoritative scope of the event. |
| `source` | string | yes | `demand` or `execution`. |
| `stream_id` | string | yes | `<object_type>:<stable_id>`, for example `requirement:<uuid>`, `iteration:<uuid>`, `release:<uuid>`, `story:<uuid>`, `acceptance:<uuid>`. |
| `seq` | int | yes | ≥ 1; strictly increasing per `(tenant_id, source, stream_id)`. |
| `schema_version` | string | yes | Envelope schema version; `"v0.1"`. |
| `type` | string | yes | Event type, for example `demand.baseline.confirmed`, `planning.iteration.changed`, `delivery.progress.changed`. |
| `actor` | object | yes | `{type: user\|agent\|system, id: uuid\|null, task_id?: uuid}`. `id` is required for `user` and `agent`; `task_id` is present for agent actors. System events use `type: "system"` and `id: null`. |
| `occurred_at` | date-time | yes | Source occurrence time. |
| `trace_id` | string | yes | Trace identifier of the originating action. |
| `refs` | object | yes | Authorized reference IDs relevant to the event; values are UUID strings, arrays of UUID strings, or `null`; never contains data beyond identifiers needed for correlation. |
| `payload` | object | yes | Event-type-specific payload defined below. |

### Requirement lifecycle events

Requirement create, content update, archive, and workflow transition emit
immutable process events on stream `requirement:<id>` with source `demand`:

| Source action | Event type | `payload.action` | Notes |
| --- | --- | --- | --- |
| `POST /requirements` | `demand.requirement.updated` | `created` | Emits the initial requirement snapshot; `from_state` is empty and `to_state` is the initial state. |
| `PATCH /requirements/{id}` | `demand.requirement.updated` | `updated` | Emits the updated snapshot, the sorted `changed_fields` paths, and the new `rev`. |
| `DELETE /requirements/{id}` | `demand.requirement.updated` | `archived` | Emits `changed_fields: ["archived"]` and a snapshot with `archived: true`. |
| `POST /requirements/{id}/transition` | `demand.requirement.transitioned` | `transitioned` | Emits `from_state`, `to_state`, `reopen`, `state_category`, changed fields, and `note_id` when a transition comment note was created. |
| Final handover acceptance | `demand.requirement.transitioned` | `transitioned` | Emits one transition event in the same transaction as the final acceptance, including `handover_id` and `note_id` when present. Handover create, partial acceptance, rejection, and revoke do not emit a requirement lifecycle event; they emit their existing `handover.*` events only. |

Lifecycle events use the envelope above and allocate `seq` per
`(tenant_id, source, stream_id)` under the same advisory lock as other process
events on the stream. The requirement/note/revision write, the event row, the
event coverage refs, the notice consumer marker, and any notice outbox rows
commit or roll back in one transaction. A failed requirement write or failed
event append leaves no event row, no orphan outbox row, and no sequence gap.
`GET /events?entity=requirement:<id>` returns these events through the normal
`event.read` authorization, tenant/scope filtering, pagination, and ordering.
The requirement detail change-history view depends on this entity stream.

Requirement event payload fields:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `action` | string | yes | `created`, `updated`, `archived`, or `transitioned`. |
| `schema_version` | string | yes | Requirement event payload schema version; `"v0.1"`. |
| `requirement_id` | uuid | yes | Requirement stable ID. |
| `requirement_type` | string | yes | Requirement template/type identifier. |
| `state` | string | yes | Requirement state after the write. |
| `from_state` | string | yes | State before the write; empty for `created`. |
| `to_state` | string | yes | State after the write. |
| `rev` | int | yes | ≥ 1; requirement revision after the write. |
| `title` | string | yes | Requirement title summary. |
| `changed_fields` | string[] | yes | Sorted changed field paths; never `null`. Creation lists populated fields, update lists changed content paths, archive is `["archived"]`, and transition lists changed fields such as `state`. |
| `requirement` | object | yes | Complete requirement snapshot with `id`, `type`, `scope`, `title`, `owner`, `priority`, `values`, `state`, `rev`, template refs (`template_id`, `template_version`, `template_rev`), `created_by`, `updated_by`, `created_at`, `updated_at`, `archived`, and `archived_at`. Nested under `requirement` so top-level keys stay limited to identifiers/state/action and do not act as explicit notice recipient fields. |
| `reopen` | boolean | transitioned only | `true` when transitioning out of a terminal or closed-class state into a non-terminal state. |
| `state_category` | string | transitioned only | Notice classification hint: `returned`, `review_pending`, `baseline_pending`, `handover_pending`, `acceptance_pending`, or `status_changed`. |
| `note_id` | uuid | no | Transition comment note created for the transition; also in `refs.note_id`. |
| `handover_id` | uuid | no | Final-accept handover transition; also in `refs.handover_id`. |

`refs` carries `requirement_id`, `entity_id`, empty `before`/`after`/`evidence`
arrays required by the event coverage manifest, plus optional `note_id` and
`handover_id` identifiers. `demand.requirement.updated` events do not trigger
notice fan-out. `demand.requirement.transitioned` events are classified per
`collab-notice-v1.md`: explicit recipient fields in the event may notify
recipients, pending/returned categories without an explicit recipient are
skipped with a desensitized `missing_recipient` audit, and a `status_changed`
transition by a human actor may fall back to the actor. Final handover
acceptance still emits `handover.accepted` for handover receivers, so consumers
may receive both a handover notice and a requirement transition notice for the
same final acceptance.

`demand.baseline.confirmed` payload:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `baseline_id` | uuid | yes | Confirmed baseline. |
| `requirement_id` | uuid | yes | Requirement stable ID. |
| `no` | int | yes | ≥ 1; baseline sequence number within the requirement. |
| `source_version` | int | yes | ≥ 1; master version after confirmation. |
| `snapshot` | object | yes | Frozen baseline snapshot carrying the canonical fixed fields `title`, `goal`, `target`, `scope_boundary`, `acceptance_criteria`, `priority`, `constraints`, `roles`, `dependency_risks`, and `expected_at`; server-echoed. |
| `target` | string | yes | Handover target state recorded on the baseline. |
| `acceptance_refs` | `{kind: AcceptanceKind, criteria: string, assignee: uuid}[]` | yes | Pinned acceptance references; may be empty. Each item's fields are required. |
| `proof` | `Proof` | yes | Confirmation evidence. |
| `change_id` | uuid | no | Present when the baseline was created by approving a change request; omitted for initial confirmation. Also included in `refs.change_id` when present. |
| `change_kind` | string | no | Present with `change_id`; one of `standard`, `temporary_insertion`, or `production_hotfix`. |

`handover.accepted` payload is emitted on the final accept. The other handover
event types (`handover.created`, `handover.partially_accepted`,
`handover.rejected`, `handover.revoked`, `handover.reminded`) use the same
envelope on stream `requirement:<id>` with source `demand` and carry the
handover ID, subject, source state, target state, resulting status, receiver
snapshot/remaining receivers, actor details, and action-specific fields
(`comment_present`, `reason_present`, `remind_count`, or `source_version` on
acceptance). `handover.accepted` carries:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `handover_id` | uuid | yes | Handover record ID. |
| `subject` | `SubjectRef` | yes | Source object. |
| `source_state` | string | yes | State before the handover. |
| `to_state` | string | yes | Target state applied after all recipients accepted. |
| `status` | `HandoverStatus` | yes | Final status (`accepted`). |
| `receivers` | `Receiver[]` | yes | Frozen recipients that accepted. |
| `source_version` | int | yes | ≥ 1; version of the subject after the transition. |
| `proof` | `Proof` nullable | yes | Optional handover credential/evidence. |

Planning event payloads `planning.iteration.changed` and
`planning.release.changed`:

| Field | Type | Required | Rule |
| --- | --- | --- | --- |
| `action` | string | yes | `created`, `updated`, `scope_changed`, `state_changed`, or `archived`. Completion and cancellation are `state_changed` with the corresponding `master.state`; archival is `archived`. |
| `master` | object | yes | Complete master record for the entity, including `id`, `scope`, `source_version`, `state`, `updated_at`, and type-specific fields below. |
| `parent_refs` | object | yes | `{release: uuid\|null, baselines: uuid[], changes: uuid[], iterations: uuid[], stories: uuid[]}`. All arrays are present and never `null`; a release event derives `release` from `master.parent` and the arrays from `master.content`; an iteration event uses `release: null` and empty arrays. |

Iteration `master` contains `id`, `scope`, `name`, `goal`,
`requirement_ids`, `start_at`, `end_at`, `state` (`IterationStatus`),
`source_version`, `source`, `created_by`, and `updated_at`. Release `master`
contains `id`, `scope`, `number`, `name`, `kind`, `parent`, `main`, `target`,
`must_merge`, `content`, `state` (`ReleaseStatus`), `published_at`,
`closed_at`, `source_version`, `source`, `created_by`, and `updated_at`. Both
objects emit the complete master (including the v0.1.1 fields) in their events;
old payloads missing the new fields are read with the POST defaults
(`goal: ""`, `requirement_ids: []`, `name: ""`), references are filtered by
permission on read surfaces, and `parent_refs` keeps its existing shape.

Delivery events `delivery.progress.changed`, `delivery.acceptance.changed`,
and `delivery.merge.changed` use the payload definitions in section 6.5. They
carry pinned baseline references and issue/run/PR links as read-only summaries;
they never modify source master data and never trigger reverse writes. Mapping
story to epic to requirement is read-only. If a baseline is no longer current,
the consumer keeps the pinned baseline and marks the reference stale; it does
not silently re-pin it. Missing test evidence is shown as a missing item
(`test_evidence: []`). The same `source_version` ordering, duplicate handling,
and retry-ID rules apply to these events.

Stage-gate events (`gate.submitted`, `gate.resubmitted`, `gate.exempted`,
`gate.partially_passed`, `gate.passed`, `gate.returned`, `gate.rejected`,
`gate.paused`) use the same envelope on stream `requirement:<id>` with source
`demand` and carry the frozen gate configuration/role-group roster/checkers,
stage, round, status, source, submitter kind/effective user,
`actual_executor_user_id`, proof presence, result, actual checker, checker
role, separation-of-duties flags and `sod_override_basis`, return
target/returned stage, `superseded_gate_ids`, and next executable stage.
`gate.submitted`/`gate.resubmitted` notify the frozen checkers; terminal
pass/return/reject events notify the submitter's effective user when present.
Exempted gates carry `source: "exempt"` and `basis: "template_allow_exempt"`
(`decided_by` empty, no notices); paused events list `invalid_checkers`. Gate
mutations write the event, outbox row, notices, gate/vote rows, and revision
update atomically.

Envelope and baseline event sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666666",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "demand",
  "stream_id": "requirement:11111111-1111-4111-8111-111111111111",
  "seq": 12,
  "schema_version": "v0.1",
  "type": "demand.baseline.confirmed",
  "actor": {"type": "user", "id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"},
  "occurred_at": "2026-12-27T10:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "change_id": "33333333-3333-4333-8333-333333333333"
  },
  "payload": {
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "no": 3,
    "source_version": 3,
    "snapshot": {
      "title": "Add audit export",
      "goal": "Let auditors export the event timeline",
      "target": "handing_over",
      "scope_boundary": "Demand-side audit export only; execution delivery excluded",
      "acceptance_criteria": ["Audit export completes within the agreed SLA"],
      "priority": "high",
      "constraints": ["No schema rewrite"],
      "roles": ["reviewer"],
      "dependency_risks": ["Event retention policy"],
      "expected_at": "2027-01-15"
    },
    "target": "handing_over",
    "acceptance_refs": [
      {
        "kind": "stage_acceptance",
        "criteria": "Stage output passes review",
        "assignee": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
      }
    ],
    "proof": {
      "type": "file",
      "ref": "77777777-7777-4777-8777-777777777777",
      "note": "Signed baseline record"
    },
    "change_id": "33333333-3333-4333-8333-333333333333",
    "change_kind": "standard"
  }
}
```

`planning.iteration.changed` sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666673",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "demand",
  "stream_id": "iteration:44444444-4444-4444-8444-444444444444",
  "seq": 4,
  "schema_version": "v0.1",
  "type": "planning.iteration.changed",
  "actor": {"type": "user", "id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"},
  "occurred_at": "2027-01-04T09:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {"iteration_id": "44444444-4444-4444-8444-444444444444"},
  "payload": {
    "action": "state_changed",
    "master": {
      "id": "44444444-4444-4444-8444-444444444444",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "name": "Sprint 12",
      "start_at": "2027-01-04T00:00:00Z",
      "end_at": "2027-01-25T00:00:00Z",
      "state": "in_progress",
      "source_version": 4,
      "source": "demand",
      "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "updated_at": "2027-01-04T09:00:00Z"
    },
    "parent_refs": {
      "release": null,
      "baselines": [],
      "changes": [],
      "iterations": [],
      "stories": []
    }
  }
}
```

`planning.release.changed` sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666674",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "demand",
  "stream_id": "release:55555555-5555-4555-8555-555555555555",
  "seq": 4,
  "schema_version": "v0.1",
  "type": "planning.release.changed",
  "actor": {"type": "user", "id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"},
  "occurred_at": "2027-01-06T09:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {
    "release_id": "55555555-5555-4555-8555-555555555555",
    "parent_release_id": "55555555-5555-4555-8555-555555555551"
  },
  "payload": {
    "action": "state_changed",
    "master": {
      "id": "55555555-5555-4555-8555-555555555555",
      "scope": {
        "kind": "project",
        "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
        "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
        "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
      },
      "number": "1.2.0",
      "kind": "patch",
      "parent": "55555555-5555-4555-8555-555555555551",
      "main": "main",
      "target": "release/1.2.0",
      "must_merge": true,
      "content": [
        {"kind": "baseline", "id": "22222222-2222-4222-8222-222222222222"},
        {"kind": "change", "id": "88888888-8888-4888-8888-888888888888"},
        {"kind": "story", "id": "99999999-9999-4999-8999-999999999999"}
      ],
      "state": "in_development",
      "published_at": null,
      "closed_at": null,
      "source_version": 4,
      "source": "demand",
      "created_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
      "updated_at": "2027-01-06T09:00:00Z"
    },
    "parent_refs": {
      "release": "55555555-5555-4555-8555-555555555551",
      "baselines": ["22222222-2222-4222-8222-222222222222"],
      "changes": ["88888888-8888-4888-8888-888888888888"],
      "iterations": [],
      "stories": ["99999999-9999-4999-8999-999999999999"]
    }
  }
}
```

`delivery.progress.changed` sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666672",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "execution",
  "stream_id": "story:99999999-9999-4999-8999-999999999999",
  "seq": 7,
  "schema_version": "v0.1",
  "type": "delivery.progress.changed",
  "actor": {
    "type": "agent",
    "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
    "task_id": "ffffffff-ffff-4fff-8fff-ffffffffffff"
  },
  "occurred_at": "2027-01-08T09:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {
    "story_id": "99999999-9999-4999-8999-999999999999",
    "epic_id": "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "issue_id": "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1",
    "iteration_id": "44444444-4444-4444-8444-444444444444",
    "release_id": "55555555-5555-4555-8555-555555555555"
  },
  "payload": {
    "story_id": "99999999-9999-4999-8999-999999999999",
    "epic_id": "a1a1a1a1-a1a1-4a1a-8a1a-a1a1a1a1a1a1",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "iteration_id": "44444444-4444-4444-8444-444444444444",
    "release_id": "55555555-5555-4555-8555-555555555555",
    "issue_id": "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1",
    "run_id": "d1d1d1d1-d1d1-4d1d-8d1d-d1d1d1d1d1d1",
    "pr_id": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
    "state": "in_progress",
    "progress": 50,
    "test_evidence": [
      {"type": "test", "ref": "test-run-1", "note": "Unit tests passed"}
    ],
    "source_version": 7
  }
}
```

`delivery.acceptance.changed` sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666675",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "execution",
  "stream_id": "acceptance:f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2",
  "seq": 2,
  "schema_version": "v0.1",
  "type": "delivery.acceptance.changed",
  "actor": {"type": "user", "id": "dddddddd-dddd-4ddd-8ddd-dddddddddddd"},
  "occurred_at": "2027-01-12T09:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {
    "acceptance_id": "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "story_id": "99999999-9999-4999-8999-999999999999"
  },
  "payload": {
    "acceptance_id": "f2f2f2f2-f2f2-4f2f-8f2f-f2f2f2f2f2f2",
    "requirement_id": "11111111-1111-4111-8111-111111111111",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "story_id": "99999999-9999-4999-8999-999999999999",
    "acceptance_kind": "final_acceptance",
    "round": 1,
    "result": "passed",
    "decided_by": "dddddddd-dddd-4ddd-8ddd-dddddddddddd",
    "source": "stage",
    "proof": {
      "type": "file",
      "ref": "77777777-7777-4777-8777-777777777777",
      "note": "Acceptance evidence"
    },
    "source_version": 2
  }
}
```

`delivery.merge.changed` sample:

```json
{
  "event_id": "66666666-6666-4666-8666-666666666676",
  "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
  "scope": {
    "kind": "project",
    "tenant_id": "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
    "workspace_id": "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
    "project_id": "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
  },
  "source": "execution",
  "stream_id": "release:55555555-5555-4555-8555-555555555555",
  "seq": 5,
  "schema_version": "v0.1",
  "type": "delivery.merge.changed",
  "actor": {
    "type": "agent",
    "id": "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
    "task_id": "ffffffff-ffff-4fff-8fff-ffffffffffff"
  },
  "occurred_at": "2027-01-20T09:00:00Z",
  "trace_id": "7d1f1a7c2f4e4a9c",
  "refs": {
    "release_id": "55555555-5555-4555-8555-555555555555",
    "baseline_id": "22222222-2222-4222-8222-222222222222",
    "story_id": "99999999-9999-4999-8999-999999999999",
    "issue_id": "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1",
    "pr_id": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
  },
  "payload": {
    "release_id": "55555555-5555-4555-8555-555555555555",
    "baseline_ids": ["22222222-2222-4222-8222-222222222222"],
    "story_id": "99999999-9999-4999-8999-999999999999",
    "issue_id": "c1c1c1c1-c1c1-4c1c-8c1c-c1c1c1c1c1c1",
    "pr_id": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1",
    "source": "feature/1.2",
    "target": "main",
    "commit": "4b825dc642cb6eb9a060e54bf8d69288fbee4904",
    "status": "merged",
    "proof": {
      "type": "pr",
      "ref": "e1e1e1e1-e1e1-4e1e-8e1e-e1e1e1e1e1e1"
    },
    "source_version": 5
  }
}
```

### Filter option lookups

Three read-only subpaths return selectable filter candidates without requiring
clients to enumerate hidden resources:

- `GET /events/options` (`event.read`): `field=entity` or `field=actor`.
  For `entity`, optional `entity_type` is one of `requirement`, `epic`,
  `story`, `iteration`, `release`, `acceptance`, `handover`, `baseline`,
  `issue`, `run`, or `pr`; optional `actor_type` narrows the underlying events.
  For `actor`, optional `actor_type` is `user`, `agent`, or `system`; system
  actors carry no ID so `system` yields no candidates. Candidates are
  deduplicated over visible events only. Known entity kinds resolve labels
  through one batched readable resource query per kind, then authorize each
  record against its own full scope with the record kind's read permission
  (cached per permission and scope) so records in inaccessible child projects
  receive no label; `run` and `pr` fall back to event type, time, and short ID.
  Actor labels use readable directory names under the same workspace/tenant
  directory membership rules as the directory APIs; hidden or departed
  directory names and emails are never returned or matched by `q`.
- `GET /audit/options` (`audit.read`): `field=actor` only, optional
  `actor_type` and `category`. Candidates are deduplicated actors from visible
  audit entries under the original audit scope/category rules; system actors
  and invisible entries are excluded.
- `GET /context/options` (`context.read`): optional `as_of` RFC3339 cutoff,
  defaulting to the server current time. Returns only `kind: "task"`
  candidates derived from caller-visible events (event read and desensitization
  rules apply) that have at least one visible, authorized context association
  under the same reference extraction and permission rules as `ContextPack`
  and `context.read`. Task existence is never inferred from an empty context
  pack, binding tables, raw payloads, or hidden IDs, and candidate visibility
  is validated in batch rather than by calling `ContextPack` per candidate.
  Display comes from a visible authorized association title/number when
  available, or the event type, time, and short ID otherwise.

All three accept the shared `q`, `limit`, and opaque `cursor` parameters
(`q` matches only public display fields and ID; a complete UUID matches the ID
exactly and prefilters before label resolution), sort and deduplicate by
`(kind, id)`, resolve labels in batch without per-ID detail queries, and return
`{items: [{kind, id, label, hint}], next_cursor, trace_id}` through the list
envelope. Empty `q` paginates before label resolution; non-empty non-UUID `q`
matches resolved visible labels before pagination. Invalid `field`, types,
`q`, `limit`, `cursor`, or `as_of` values return `400 INVALID_FIELD`; existing
permission, scope, and hidden-object behavior is preserved.

## 11. Implementation notes and deviations

- Package layout: the implementation lives in `server/internal/collabv1`,
  isolated from the existing live co-editing package `internal/collab`, so the
  two can evolve independently.
- The catalog defines 78 permission keys: the base 75 plus
  `iteration.reopen`, `iteration.scope_change`, and `release.scope_change`.
- `org.member_manage` is an explicit key for organization membership
  mutations (`POST/PATCH/DELETE /orgs/{id}/members`), separate from
  `org.create/update/archive`.
- `acceptance.user_confirm` is an explicit key for the `user_final`
  acceptance subtype on `/acceptances/{id}/decide`, separate from
  `acceptance.decide`. Both keys are human-only; the `user_final` mapping
  replaces the default key and a deny on `acceptance.user_confirm` wins.
- List responses include `trace_id` alongside `items` and `next_cursor`.
- `GET /sync` list responses include `permissions` (`sync.read`, `sync.retry`)
  evaluated per request with the same decision order as `AuthorizeScope`:
  tenant mode, platform-admin audit-only default, tenant boundary, directory
  access, catalog constraints, deny-wins policies, agent delegation (explicit
  agent grant plus effective-user decision), and default role grants. Before
  reading the list, `AuthorizeEffectiveSyncPermissions` re-runs the enforcing
  `sync.read` scope decision, so a revocation or visibility change observed
  after the route guard returns the original 403/404 error and one denial
  audit record with no `items` or `permissions`. On success `sync.read` is
  true and `sync.retry` is evaluated read-only from the same resolved access
  and decision kernel, writing no audit records and granting no access;
  `Authorizer.EffectiveSyncPermissions` remains the read-only decision helper.
  Enforcement of `POST /sync/{event}/retry` is unchanged. `sync.retry` is
  reported `false` when `sync.read` is not effective, matching retry's
  visibility-before-action order. Metadata evaluation failures fail closed
  with `500 INTERNAL` and no `permissions` object. `GET /policies` exposes
  admin-only explicit policy rows and `POST /resolve` resolves role assignees;
  neither provides a non-audited effective caller permission read, so this
  backward-compatible metadata field is the reusable authoritative source and
  requires no new endpoint, table, or migration.
- Errors use one envelope (`code`, `message`, optional `field`, `trace_id`,
  `retryable`) for all 19 catalog error codes; there is no separate data
  wrapper on errors.
- `GATE_PENDING` is part of the error catalog, served with HTTP 409.
- Platform administrators default to the human read-only `audit.read` view;
  every other permission, including `audit.export`, is denied and audited.
  This default is isolated in one authorizer branch and is pending an explicit
  platform-level decision.
- Idempotency replay occurs before the `If-Match` check so retries of a
  completed write succeed with the original key. The replay namespace and
  fingerprint use the full delegation key (tenant, agent, effective user,
  task), so an agent cannot share responses across effective users or tasks.
- Policy store read failures stop authorization with `500 INTERNAL`, an
  `INTERNAL` denial audit, and no default-role fallback; they never reach the
  handler or an idempotency replay.
- Object loaders must load by ID globally and must not pre-filter by caller
  visibility. Visibility is evaluated on the object's real scope before the
  action permission, human-only status, and requested scope; missing and hidden
  objects return identical `404 NOT_FOUND` responses. Agent targets outside the
  delegation scope and restricted-guest tenant-level objects are hidden with
  `404 NOT_FOUND` on object routes while collection routes keep `403 DENIED`.
  Cross-tenant denial audits are written under the caller tenant with no foreign
  identifiers.
- Pagination cursors bind the resolved context tenant in addition to path and
  filters; a cursor issued for one tenant is rejected with `400 INVALID_FIELD`
  (`field=cursor`) when used under another tenant.
- Strict body decoding requires a JSON object (not `null`, array, or scalar),
  rejects trailing content, unknown fields, and wrong field types; route
  registration validates the endpoint catalog entry, resource loader, and body
  prototype at construction time.
- In the server wiring (`server/internal/handler/collabv1_routes.go`),
  `PGDirectory` and `PGAuditSink` use the existing tenant/workspace/project/
  agent/task-token tables and audit package. Policies use `PGPolicyStore` over
  `collab.policy`; iterations and releases use `PGPlanningStore` over the slice
  05 tables; only idempotency remains in-memory.
- Human tenant resolution in both `MemoryDirectory` and `PGDirectory` reads
  the caller's non-removed, non-left membership rows. A unique membership
  resolves automatically; multiple memberships require a matching
  `X-Tenant-ID` hint (otherwise `400 INVALID_FIELD`, `field=X-Tenant-ID`); a
  unique caller with a conflicting hint is rejected `404 NOT_FOUND` and
  audited under the caller tenant with `cross_tenant: true` and
  unverified-selection metadata; no valid membership returns `403 DENIED` and
  a platform security audit; membership query failure returns `500 INTERNAL`.
  Agent tasks use their verified binding and reject a conflicting hint
  `404`. Current platform human credentials carry no tenant binding, so
  membership resolution is authoritative until such a binding is introduced.
- Rejection audit route metadata uses route templates, not concrete URLs.
  Cross-tenant and hidden/missing denials clear original `TargetID`, scope key,
  workspace/project identifiers, and foreign-bearing extras; hidden objects
  and loader misses share identical desensitized audit shape. Platform-level
  security audit records use category `collab_security` with empty `TenantID`
  and no target/scope identifiers.
- The contract middleware is mounted inside the existing authenticated tenant
  SaaS router group and is enabled only when tenant SaaS mode is on. Request
  trace IDs from the server middleware/`X-Trace-ID` are propagated through the
  context into every planning event (`trace_id`) and response envelope.
- Scope changes on iterations and releases are allowed only before sync and
  require the independent scope-change key; once `synced_at` is set they are
  locked. `synced_at` is the first successful sync timestamp and is preserved
  forever across later ordinary edits, transitions and archive; those mutations
  keep `synced_at` and reset `sync_status` to `pending` for the new sync event.
  The public guard treats the PATCH body `scope` as the target new scope
  (distinct from a query visibility scope) and checks the old scope
  visibility and permission first, then new-scope validation and same-tenant
  rule, sync lock, new-scope authorization, and every associated edge scope
  (including reverse edges such as releases referencing an iteration). The
  write transaction rechecks the lock, row revision, old/new authorization,
  stored-set readability, new references and reverse edges under the iteration
  or release-parent advisory lock and row lock, so a concurrent sync/rename/
  transition cannot race a scope change; a rejected scope change leaves master,
  edges, revision, events and outbox unchanged. The guard applies dynamic
  transition and scope-change mapping before replay and audits `phase:
  "authorized"` separately from `phase: "applied"` after a 2xx handler;
  stale-rev and handler failures never record applied outcomes.
- `If-Match` accepts a non-negative integer, optionally quoted, and rejects
  weak validator prefixes such as `W/"7"` with `400 INVALID_FIELD`
  (`field=If-Match`).
- Template configuration persistence uses the isolated `collab.template`
  table introduced by `v01.0025_template_config` plus the
  `template_scope_list_idx` concurrent index in
  `v01.0026_template_scope_list_idx`. Rows carry the shared scope metadata
  columns, `type`, `name`, auto-incremented `version` per `(tenant, scope,
  type)`, `state` (`draft`/`active`/`archived`), and JSONB configuration
  arrays (`fields_json`, `states_json`, `edges_json`, `gates_json`,
  `acceptances_json`) validated by CHECK constraints (scope shape, `rev >= 1`,
  positive version, state enum, type slug, non-empty name, array JSON shape).
  `MemoryTemplateStore` mirrors the PostgreSQL store for contract tests.
  Draft edits and lifecycle transitions increment `rev` and require
  `If-Match`; concurrent version allocation retries on unique conflict.
  Lifecycle transitions are `draft → active` via activation, `draft → archived`
  via `DELETE /templates/{id}`, and `active → archived` via
  `POST /templates/{id}/archive`; archived versions are terminal and excluded
  from effective resolution, which falls back to the highest remaining active
  version in the same scope or the nearest wider scope. Template writes record
  desensitized audit metadata (`scope_kind`, `type`, `version`, `state`, `rev`,
  and `from_state`/`to_state` for lifecycle transitions) under actions
  `template.create`, `template.update`, `template.activate`, and
  `template.archive`.

- Requirement-domain persistence uses four isolated `collab` tables:
  `v01.0027_requirement_core` (`requirement`), `v01.0028_note` (`note`),
  `v01.0029_attachment` (`attachment`, including `BYTEA` content capped at 50
  MB by CHECK), and `v01.0030_review` (`review`), plus nine concurrent index
  migrations `v01.0031`–`v01.0039` (scope list, requirement title partial
  unique, handover lock partial, note/attachment/review scope and requirement
  list indexes). Row constraints cover shared scope/rev shapes, archive pair
  consistency, JSONB object/array shape, title/priority/body non-empty rules,
  attachment size and SHA-256 format, note kind, review result/opinion, and
  reviewer type. `MemoryRequirementStore`, `MemoryNoteStore`,
  `MemoryAttachmentStore`, and `MemoryReviewStore` mirror the PostgreSQL
  stores (`PGRequirementStore`, `PGNoteStore`, `PGAttachmentStore`,
  `PGReviewStore`) for contract tests. PostgreSQL unique title violations map
  to `400 INVALID_FIELD` (`field=title`); stale `If-Match` returns
  `409 REV_CONFLICT`; archived notes/requirements reject mutation with
  `422 INVALID_EDGE`; an in-flight handover lock returns `409 HANDOVER_LOCKED`.
  Transitions with a comment update the requirement and insert the transition
  note in one PostgreSQL transaction (`PGRequirementStore.ApplyTransition`);
  transition notes reject update/archive at HTTP and store boundaries; child
  note/attachment/review writes require an active parent requirement and lock
  the parent row (`FOR SHARE`) in the same statement, so a concurrent parent
  archive serializes with child writes and cannot leave writable children. Transitions
  targeting a `baseline_confirmed` state are rejected before any write, `PATCH`
  rejects any top-level `roles` key (including null, empty, or mixed updates)
  with `400 INVALID_FIELD` (`field=roles`) independent of template
  `editable_fields` or a same-name custom field, while `values.roles` remains a
  normal custom field when configured, and template/state resolution failures
  omit list rows and fail detail/write requests rather than widening field
  visibility.
  Cross-tenant reads/updates return `404 NOT_FOUND`; soft archive sets
  `archived_at`/`archived_by` and excludes the row from default lists.
- Requirement HTTP wiring is registered by `RegisterRequirementRoutes` through
  `server/internal/collabv1/requirement_http.go` and
  `requirement_child_http.go`, mounted from
  `server/internal/handler/collabv1_routes.go` when tenant SaaS mode is on and
  wired with `NewPGRequirementStoreWithTx` so transition comments share one
  transaction.
  The middleware guard buffers JSON bodies up to 2 MB and raises the cap to
  `MaxAttachmentBodyBytes` (51 MB) for multipart `POST /attachments`, parsing
  the scope form fields before authorization; uploaded content is verified for
  SVG and declared-vs-sniffed content type. Audit records are desensitized:
  requirement actions record `scope_kind`, `type`, `state`, `rev`, and changed
  field names or transition endpoints/comment presence/note id; note,
  attachment, and review actions record ids, kind/result, counts, size, and
  checksum but never note body, opinion text, file content, or reviewer-free
  sensitive data. Handover creation, state machine, in-flight lock, recipient decisions, and
atomic acceptance are implemented by `server/internal/collabv1/handover_*.go`
(`HandoverService`, `PGHandoverStore`, `RegisterHandoverRoutes`) and wired in
`server/internal/handler/collabv1_routes.go` with
`NewPGHandoverStoreWithTx`; transitions across `handover_required` edges call
`HandoverService.CreateFromTransitionWithGuard` and `CreateWithGuard` /
`DecideWithGuard`, which execute the EX-16 gate guard after locking the
requirement row inside the same handover transaction.
- Stage-gate persistence uses two isolated tables introduced by
  `v01.0097_gate` (`collab.gate`) and `v01.0098_vote` (`collab.vote`), the
  single-statement concurrent index migrations `v01.0099_gate_scope_list_idx`,
  `v01.0100_gate_subject_list_idx`, `v01.0101_gate_active_unique` (partial
  unique on active `pending`/`partially_passed` gate per tenant/subject/stage),
  `v01.0102_vote_scope_list_idx`, and `v01.0103_vote_gate_list_idx`, plus
  `v01.0104_gate_remediation` (`actual_executor_user_id` on `gate`,
  `sod_override_basis` on `vote`, and `gate_status_check` widened for `paused`
  and `superseded`), with matching down migrations and cleanup registration.
  Constraints enforce scope and rev shapes, allowed gate status/source/kind/
  return values, unique `(tenant, subject_kind, subject_id, stage, round)`,
  unique vote per gate and user, vote result enum,
  reason-required-for-return/reject, proof JSON object shape, and
  `sod_override` only when separation of duties is disabled; there are no
  foreign keys or cascades. Public stage-gate behavior lives in
  `server/internal/collabv1/gate_models.go`, `gate_store.go`,
  `gate_store_pg.go`, `gate_http.go`, and `subject_lock.go` (`GateService`,
  `PGGateStore`, `MemoryGateStore`, `RegisterGateRoutes`), wired from
  `server/internal/handler/collabv1_routes.go` with
  `NewPGGateStoreWithTx` and the shared people/template/requirement/audit
  services. `requirement_http.go` builds a reusable
  `GatePendingChecker.CheckRequirementGateGuard` (EX-16 over active gates and
  latest effective passed/exempt rounds) and passes it to
  `ApplyTransitionGuarded`/`ArchiveGuarded`, which lock the requirement row and
  revalidate inside the write transaction before closing/archiving; the same
  guard is available to later acceptance/release close flows. `PGGateStore`
  joins the middleware request transaction through `bindTxDB`/`bindTxStarter`
  (nested savepoints) and locks the requirement row `FOR UPDATE` in
  create/vote/pause so gate open and close/archive serialize; gate rev CAS,
  round allocation, frozen snapshot/role-group roster, vote rows, cross-stage
  supersede updates, event/outbox/notices, and request-layer audit commit
  atomically with the response and idempotency record. Direct store calls
  outside a request transaction use their own transaction and do not include the
  HTTP success audit. The service resolves human checkers through
  `ResolveGateCheckers` (reusing the trusted T-04a pipeline with `gate.vote`
  while ignoring legacy gate configuration rows), verifies role-group
  countersign satisfiability and stage order, tracks actual executor semantics,
  pauses active gates when frozen checkers lose `gate.vote` permission, supports
  explicit `POST /gates/{id}/reopen`, audits `gate.create`/`gate.vote`/
  `gate.pause`/`gate.reopen` (including denied votes) without reason text, and
  records exemption only from the pinned template's whole-gate `allow_exempt`
  after evidence validation.
- `GET /requirements` filters by view and query filters in the store, then
  applies per-item `requirement.read` object authorization and cursor paging
  over `updated_at DESC, id DESC` keys. `GET /attachments` filters per item by
  both attachment and owning requirement read authorization before pagination.
  Note and review collection lists authorize the parent requirement read and
  page over `created_at ASC, id ASC` keys. Cursors bind path, tenant context,
  scope, and filters as described in section 2.2.
- Slice 05 planning persistence uses migrations `0063_planning_master` plus
  `0064` through `0072` (after shared `0001`–`0024`, template `0025`–`0026`,
  requirement `0027`–`0039`, people `0040`–`0049`, and baseline/change
  `0050`–`0057` handover and `0058`–`0062` baseline/change): `0063_planning_master` widens `collab.policy.subject_id` to
  TEXT with subject constraints, conditionally ensures `collab.event.trace_id`
  and `event_source_stream_seq_unique` for compatibility with the event
  migrations (no-op when those objects already exist; refuses per-source
  sequence gaps instead of renumbering stored events), and creates
  `collab.iteration`, `collab.iteration_requirement` (unique
  `(tenant_id, iteration_id, requirement_id)`), `collab.release` (tenant-unique
  number, parent required for patch/temp, non-self parent check), and
  `collab.release_content` (unique `(tenant_id, release_id, kind, ref_id)`)
  with the shared scope columns and checks and no foreign keys or cascades;
  `0064`–`0072` add the single-statement concurrent scope/list, uniqueness,
  parent and reference indexes with matching down migrations and cleanup
  registration. `0063` down preflights `collab.policy` before dropping any
  table: non-UUID policy subjects (such as role policies) raise a recoverable
  preflight error with counts/sample and backup/restore or export-and-remove
  guidance, and no policy rows are ever deleted or rewritten; event `trace_id`
  and the per-source sequence constraint remain owned by the event migrations
  on downgrade. `PGPlanningStore` appends the immutable planning event and
  outbox row in the same transaction as every master mutation, enforces
  revision CAS, parent visibility/cycle checks under a tenant-scoped advisory
  lock, unique number/content/association mapping, scope change updates on
  child association/content rows, and idempotent archive; event sequence
  allocation is serialized per `(tenant, source, stream)` with a
  transaction-scoped advisory lock and `MAX(seq)+1`, writes the request
  `trace_id`, and rolls back master, child rows, event and outbox together if
  any write fails. The service re-validates inside the store transaction
  callback through transaction-aware requirement and release-content readers
  that lock target rows (for example `SELECT ... FOR SHARE`) until commit.
  All association/content references are checked for tenant, scope containment,
  shared authorization and readability; archived requirements are rejected
  with `422 INVALID_EDGE`; stored-set readability is required before
  replacement; and bidirectional parent/child/content edges, including old
  edges being replaced, are covered by a new scope before new replacement sets
  or parents are validated, with any old edge outside the new scope rejecting
  as `422 SCOPE_MISMATCH` even when the new set is empty. Every list, detail
  and write response filters unreadable/unverifiable parent and content
  references while preserving stored relationships. Post-sync scope changes are
  rejected (`400 INVALID_FIELD`, `field=scope`) by both the guard and the
  in-transaction recheck before any mutation or event, while `synced_at` stays
  set and later edits/transitions only mark `sync_status=pending`. Events carry
  the complete master including `goal`, `requirement_ids`, and `name` with
  `parent_refs` unchanged; old payloads missing those fields read POST
  defaults, and permission filtering applies on read surfaces and the T-06
  projection.
- Policy updates enforce scope coverage in `PolicyService.UpdatePolicy`: after
  same-tenant validation and `policy.manage` authorization on the new scope, the
  new scope must cover the stored scope (`ScopeCovers`). A narrowing or
  cross-workspace target returns `422 SCOPE_MISMATCH` with a denied
  `policy.manage` audit carrying old/new scope keys, leaves the policy and
  revision untouched and writes no success audit; same-scope and expansion
  updates keep revision CAS and success auditing (old/new scope keys when the
  scope changes), while cross-tenant or missing target scopes stay hidden as
  `404 NOT_FOUND`.
- Slice 04 people persistence uses migrations `0040`–`0049` (after shared
  `0001`–`0024`, template `0025`–`0026`, and requirement `0027`–`0039`): tables `collab.org`,
  `collab.org_member`, `collab.binding`, and `collab.nomination` with scope
  columns and cleanup registration but no foreign keys or cascades.
  `collab.nomination` carries `state` (`active`/`archived`) and non-negative
  `position`, with unique `(tenant_id, req_id, role, user_id)`. `PGPeopleStore`
  uses explicit `collab.` schema qualification, per-organization/per-binding
  row locks (`FOR UPDATE`), a per-requirement-role advisory transaction lock
  for nomination replacement, and optimistic revision checks for multi-row
  mutations, and maps unique constraint violations to deterministic field
  errors: duplicate member role (`field=role`), second primary member
  (`field=primary`), duplicate active scope/role binding (`field=role`), and
  duplicate requirement nomination (`field=user`). Organization and binding
  archive are idempotent; a stale `If-Match` returns `409 REV_CONFLICT`
  without partial writes. Archiving an organization with active bindings is
  rejected with `409 REV_CONFLICT`; binding create and rebind lock the target
  organization row in the same transaction and re-check the active state so an
  archive/binding race can never leave an active binding on an archived
  organization.
- People organizations and bindings are human-organization records, not
  isolation containers: every item route loads globally and hides foreign
  tenant objects as `404 NOT_FOUND`; list routes return the exact requested
  scope and filter `state=active|archived|all` (default `active`). A binding's
  organization must be in the same tenant, active, readable by the caller
  (`org.read` on the organization scope), and the organization scope must
  cover the target binding scope (`422 SCOPE_MISMATCH` otherwise);
  `PATCH /bindings/{id}` validates a replacement organization the same way
  against the binding's stored scope. Both nomination and resolve routes use
  the authoritative requirement scope exactly, hide foreign requirements as
  `404 NOT_FOUND`, and reject parent workspace/tenant request scopes with `422
  SCOPE_MISMATCH` before reading gate configuration, fallback chains or
  bindings. Nomination routes load the requirement before reading the
  nomination revision for `If-Match`; resolve candidates are always evaluated
  against the requirement's own scope, so upward fallback only changes the
  candidate source and never grants parent-scope access.
- Member mutations bump the parent organization revision and accept
  `If-Match` against that revision; `GET/POST/PATCH/DELETE
  /orgs/{id}/members` authorize `org.read` or `org.member_manage` on the
  organization scope. Members are tenant users from the authoritative
  directory, not free-form names. One person may hold multiple roles and one
  role may have multiple members; only one member per organization and role
  may be primary.
- Resolution records and audit: `POST /resolve` is read-only and requires no
  `Idempotency-Key`/`If-Match`. It records an audit entry for every outcome
  (allowed resolved, allowed exempt, denied unmapped/forbidden/no-members/
  primary-not-unique) with `stage`, `role`, `permission`, `policy_rev`,
  `policy_count`, `policy_versions`, `policy_fingerprint`, `source`,
  `resolver`, `mode`, `candidates`, `users`, `users_count`, `forbidden_count`,
  `exempt`, and `allow_basis`. Exemption and the effective operation permission
  come only from the trusted server-side `GateConfigReader` (or the explicit
  trusted caller in `ResolveForPermission`); role names and substrings are
  never mapped to permissions. HTTP requests carrying `exempt` or `permission`
  fail strict decoding with `400 INVALID_FIELD`. The resolver uses
  `gate.vote` by default; trusted configuration selects `acceptance.decide`,
  `acceptance.user_confirm`, or `baseline.confirm`, and role configuration may
  disallow upward scope fallback. Baseline confirmation resolves the
  `baseline_review` gate roles through this resolver with trusted
  `baseline.confirm`, after baseline route authorization and still checking
  every candidate against RBAC; public `ResolveForPermission` keeps its caller
  `requirement.read` and `binding.read` checks. Candidate denial always returns the generic `422 ROLE_FORBIDDEN`
  without permission details; the permission and counts are written only to
  the controlled audit record.
- Server wiring in `server/internal/handler/collabv1_routes.go` accepts
  `CollabV1GateConfig` (`collabv1.GateConfigRegistry`, a concurrency-safe
  trusted server-side source populated by the template/gate slice),
  `CollabV1Requirements` (authoritative `RequirementReader` from the
  requirement slice; defaults to `NewPGRequirementReader(h.DB)` when unset),
  and `CollabV1ReleaseContent` (authoritative `ReleaseContentReader` for
  non-iteration release content kinds; nil fails closed for unverified external
  writes). A nil gate config reader never exempts and resolves `gate.vote`; a
  nil requirement reader fails closed (`500 INTERNAL`) for resolve, nomination
  and planning requirement references until the upstream reader is wired.
  Policy, planning, handover, requirement, and template stores are injected as
  PG stores through `collabv1.Deps`; idempotency uses the durable
  `collab.request_key` PG store so replay is shared across server instances.

- Epics, solution versions, and related story queries (`epic_solution.go`,
  `epic_solution_http.go`, `epic_solution_pg.go`): `collab.epic`,
  `collab.solution`, and `collab.story` are introduced by increment
  `v01.0077_epic_solution_core` plus six single-statement concurrent index
  migrations (`0078`–`0083`), including the partial unique index
  `collab.solution_active_unique` that permits at most one unarchived active
  version per epic and type. PG solution activation requires a transaction and
  locks the epic row before the target version row, deactivates any active
  sibling with a revision bump, and activates the target with a revision bump,
  so concurrent activations serialize; competing requests for the same target
  based on the same revision return `409 REV_CONFLICT` without side effects.
  Epic creation requires a same-tenant confirmed baseline
  (`409 BASELINE_REQUIRED`, `field=baseline` for unknown/draft baselines and
  missing requirements; `404 NOT_FOUND` for cross-tenant or unreadable
  baselines/requirements; `422 SCOPE_MISMATCH` for scope mismatches; `400
  INVALID_FIELD` for missing/malformed values), verifies requirement/baseline
  association and caller read permissions, and keeps the baseline and
  requirement IDs immutable. Solution attachments are re-validated against
  stored attachment metadata (existence, same tenant/requirement, non-empty,
  ≤ 50 MB, no SVG filename or content type) on create and update, and the
  caller must be able to read the parent epic and attachment. PG solution
  creation requires a transaction, locks the parent epic row, re-checks the
  tenant and unarchived state, and inserts in the same transaction so it
  serializes with epic archival (only one of archive-first or create-first can
  succeed, the other returns `422 INVALID_EDGE`). Every solution update
  verifies `epic.read` on the parent epic, and solution responses resolve
  attachment metadata per object through `attachment.read`, omitting file
  identifiers and metadata with a desensitized denial audit when unreadable.
  Stale judgment is
  computed per request without rewriting story references; `solution_refs` keep
  the pinned version and report `stale: true` with
  `stale_reason: "non_current_reference"` when a referenced version is missing
  or non-active while an active sibling exists, and a solution version is stale
  only when referenced by an unarchived story. Archiving a solution version
  requires an unactivated draft with no unarchived story references, and
  archiving an epic requires no unarchived solution versions or stories; both
  run the reference check and update in one transaction with the parent epic
  locked first (T-09a reference writes must take the same parent epic lock) and
  reject with `422 INVALID_EDGE` (the error catalog defines no separate
  `SOLUTION_REFERENCED` code); archived epics and solution versions return
  `200` with `allowed_actions: []`. Epic `progress`
  is accepted on create and patch (the frontend simulation's write whitelist
  omits it, and the backend keeps it to satisfy progress query/update
  requirements). `GET /stories` in this slice is the read-core query used for
  related-story and stale checks; story CRUD, links, and dispatch remain in
  T-09a. Epic and solution `allowed_actions` omit `view` and list only
  permitted write actions, matching the template/requirement/change pattern.

- Story delivery, execution links, dispatch, and evidence
  (`story_delivery.go`, `story_delivery_http.go`, `story_delivery_pg.go`,
  `story_upstream.go`): `collab.story` delivery columns plus
  `collab.work_link` and `collab.evidence` are introduced by transactional
  increment `v01.0084_story_delivery_core` (which also adds
  `collab.template.story_state_linkage_json`) and twelve single-statement
  concurrent index migrations (`0085`–`0096`). PostgreSQL story
  create/update/archive/links/dispatch run in one transaction and lock the
  parent epic then the story row; creation inherits the pinned template's
  `story_state_linkage` when omitted and story-to-epic linkage is applied
  atomically on create and state-changing updates. Story create, links, and
  dispatch validate the epic's pinned baseline (`confirmed` or `superseded`
  with `confirmed_at`; draft/unconfirmed returns `409 BASELINE_REQUIRED`,
  `field=baseline`), while epic creation remains limited to currently confirmed
  baselines. PostgreSQL create/update transactions revalidate all written
  solution references after locking the epic; links/dispatch revalidate issue,
  iteration, release, and evidence targets inside the same transaction after
  taking the epic and story locks, so archived or moved targets return
  `422 INVALID_EDGE`/`422 SCOPE_MISMATCH` without side effects. Upstream issue,
  run, and pull-request resolution uses a read-only `StoryIssuePort` over the
  existing workspace/issue/agent_task_queue/github_pull_request/vcs_pull_request
  tables (`PGStoryUpstreamPort`, cross-tenant hidden as `404 NOT_FOUND`, scope
  mismatches `422 SCOPE_MISMATCH`); the default port is association-only, and
  `generate_issue` requires an optional `StoryIssueCreator` port, otherwise
  returning `400 INVALID_FIELD` (`field=issue`). Story detail and reverse
  filters only expose/expand evidence and trace for issues, iterations,
  releases, and explicit evidence readable by the caller in scope; hidden
  targets remain `unavailable: true` placeholders and produce no restricted
  details, reverse-filter hits, or evidence-gap coverage. Template
  `story_state_linkage` validation trims keys/values, rejects duplicates after
  normalization, and enforces the 100-entry limit. Evidence gaps report `run`,
  `pr`, `test`, and `delivery`; upstream runs and pull requests are merged
  read-only into story evidence views and trace. List reverse filters combine
  with AND in both the memory and PostgreSQL stores. Memory store and handler
  unit tests and PostgreSQL integration coverage run against the isolated
  `collab` schema with migrations `0084`–`0096`, including pinned-baseline
  change flow, transaction target revalidation races, and visibility/revocation
  scenarios.

Dynamic permission mapping whitelist (the only keys not directly bound to an
endpoint row's static permission column):

| Key | Endpoint | Trigger | Effect |
| --- | --- | --- | --- |
| `acceptance.user_confirm` | `POST /acceptances/{id}/decide` | Loaded acceptance has `Subtype == "user_final"` or `Kind == "user_final"` | Replaces `acceptance.decide`; both human-only; deny wins; audit records the effective key. |
| `iteration.reopen` | `POST /iterations/{id}/transition` | Current iteration state is `completed` or `cancelled` and `to` differs from the current state | Replaces `iteration.update` in the public guard; holding only `iteration.update` is denied; authorization audit has `phase: "authorized"`, applied 2xx audit has `phase: "applied"` plus `from_state`, `to_state`, `reopen: true`; deny wins. |
| `iteration.scope_change` | `PATCH /iterations/{id}` | Request body includes target `scope` | Public-guard secondary check to `iteration.update`: old scope access plus permission on old and new scopes; new-scope validation and same tenant; locked after sync (`400 INVALID_FIELD`, `field=scope`); all associated edge scopes covered; authorization and applied audits are phased. |
| `release.scope_change` | `PATCH /releases/{id}` | Request body includes target `scope` | Public-guard secondary check to `release.update` with the same old/new scope, edge, lock, and phased audit rules as iteration scope change. |

The catalog integrity tests enforce that every permission key other than these
four is directly referenced by at least one endpoint row, that none is both
directly bound and dynamically mapped, and that every dynamic mapping
references a known endpoint. Template configuration cannot grant, revoke, or
rename keys, change human-only or default-role classes, bypass deny-wins, or
make a role assignee authorized without the required permission. Event/csv
reads use `event.read` and never expose audit records; `audit.read` and
`audit.export` are separate audit permissions and never grant business reads.

## 12. Verification

Run from `server/` with the Go toolchain on `PATH`:

```sh
gofmt -l internal/collabv1 internal/handler/collabv1_routes.go internal/handler/handler.go cmd/server/router.go
go vet ./internal/collabv1/ ./internal/handler/ ./cmd/server/
go build ./internal/collabv1/ ./internal/handler/ ./cmd/server/
go test ./internal/collabv1/ ./internal/authz/ -count=1 -v
go test ./internal/collabv1/ ./internal/authz/ -count=1 -coverprofile=coverage.out
COLLAB_TEST_DATABASE_URL='postgres://user:pass@localhost:5432/collab_contract_test?sslmode=disable' \
  go test ./internal/collabv1/ ./internal/collab/migrations/ -count=1
COLLAB_TEST_DATABASE_URL='postgres://…/collab_*_test?sslmode=disable' \
  go test ./internal/collabv1/ -run 'TestPeopleIntegrationPG|TestPlanningIntegration|TestGate' -count=1 -v
COLLAB_TEST_DATABASE_URL='postgres://…/collab_*_test?sslmode=disable' \
  go test ./internal/collabv1/ -run 'TestSyncPermissionsIntegrationPG' -count=1 -v
go test ./internal/collabv1/ -run 'TestEffectiveScopePermission|TestEffectiveSyncPermissions|TestSyncHTTPPermissions' -count=1 -v
COLLAB_TEST_DATABASE_URL='postgres://…/collab_*_test?sslmode=disable' \
  go test ./internal/collab/migrations -count=1 -v
```

`COLLAB_TEST_DATABASE_URL` must point at an isolated test database whose name
matches `collab_*_test`; migration and PostgreSQL store integration tests skip
when it is unset and refuse destructive runs against other databases.

The test suite is self-contained and runs against in-memory stores
(`MemoryDirectory`, `MemoryPolicyStore`, `MemoryIdempotencyStore`,
`MemoryAuditSink`) with synthetic UUIDs, plus PostgreSQL-backed integration
tests for the people slice:

- `people_service_test.go`: organization/member/binding CRUD rules, scope and
  tenant validation, primary-member constraints, requirement isolation
  (scope/tenant/authorization/missing reader), resolver priority (explicit
  preview executors → nominations → project → workspace → tenant), multi-mode
  selection (`primary`/`all`/`any`/`sequential`), trusted action selection and
  independent permission rejection without role-name inference, per-branch
  audit counts and policy snapshot versions, unmapped-role `ROLE_UNMAPPED` with
  `角色未分配`, exempt gate configuration with and without trusted config, and
  nomination persistence/revocation/validation (`TestPeople*`).
- `people_http_test.go`: HTTP contract matrix for slice 04 — authentication,
  permission and cross-tenant hiding, strict decoding, idempotency replay and
  key reuse, `If-Match` CAS and stale conflicts, member and binding lifecycle,
  nomination GET/PUT routes and revocation, resolver response shape and
  fail-closed wiring, pagination and cursor filter binding (`TestPeopleHTTP*`).
- `people_pg_integration_test.go`: real PostgreSQL migrations `0001`–`0049` and
  `PGPeopleStore` — organization/member/binding persistence and revision
  behavior, unique-constraint field mapping, rollback on mid-transaction
  failure, archive/binding locking interleavings, nomination replacement and
  revision retention, resolver over persisted bindings/nominations, trusted
  gate config wiring, exemption, and audit records
  (`TestPeopleIntegrationPG*`). Guarded by
  `COLLAB_TEST_DATABASE_URL` (or `DATABASE_URL`) pointing at a database named
  `collab_*_test`; the test recreates only the `collab` schema test fixtures
  and skips when no such database is configured.

- `planning_service_test.go`: unit coverage for slice 05 — iteration goal
  defaults/null rejection/duplicate rejection, ordered `requirement_ids`
  association replacement and clearing, atomic rollback on mid-transaction
  requirement failure, read filtering and replacement guard for unreadable
  existing references, pre-sync scope-change edge coverage and post-sync lock,
  release name/parent/content rules (major parent optional, patch/temp parent
  required, null/empty parent rejection, self/cycle, parent replacement), merge
  required close guard, publish/close timestamps, archive idempotency, event
  master/`parent_refs` shape, HTTP auth and creation permission configuration,
  deny-wins policies, policy CRUD/validation, reopen permission and reason
  audit phases, scope-change authorized/applied audits, and release HTTP
  contract (`TestPlanning*`).
- `planning_pg_integration_test.go`: real PostgreSQL migrations (shared
  `0001`–`0024`, people `0029`–`0038`, planning `0039`–`0050` with the
  intentional `0042`/`0049` gaps), `PGPlanningStore`, the real
  `PGRequirementReader`, and `PGPolicyStore` — persisted goal/name/ordered
  child rows, transactional event/outbox atomicity and rollback, unique number
  and parent cycle errors without partial writes, scope-change child scope
  updates, post-sync `synced_at` lock with no data/event change and
  desensitized audit, publish/close timestamps, merge-required close, policy
  CRUD with TEXT role subject, PG-backed authorization deny-wins, exact-scope
  list filtering, cross-tenant hiding, and migration up/down/cleanup
  (`TestPlanningIntegration*`).
- `planning_remediation_test.go`: remediation regression coverage — first sync
  `synced_at` preservation across later edits/transitions with
  `sync_status=pending`, iterative/release post-sync scope-change rejection
  with unchanged master/edges/events, all release content kinds validated for
  tenant/scope/readability with missing-reader fail-closed writes, uniform
  parent/content filtering on list/detail/write responses, stored hidden or
  unverifiable set replacement denied without deleting rows, unchanged hidden
  parent preservation, reverse-edge scope checks, trace propagation into
  planning events, policy scope coverage (workspace→project narrowing and
  cross-workspace rejected `422 SCOPE_MISMATCH` with no mutation/success audit
  plus denied audit, same-scope and project→workspace expansion success), and
  simultaneous scope-change plus association/content/parent replacement with
  out-of-scope old edges (including old parent and empty replacement) rejected
  `422 SCOPE_MISMATCH` with full rollback plus archived requirement rejection
  (`422 INVALID_EDGE`) (`TestPlanningRemediation*`).
- `planning_remediation_pg_integration_test.go`: PostgreSQL integration
  coverage with real transactions and rows — sync→rename/transition→scope
  change rejected `400 INVALID_FIELD(field=scope)` with no master/edge/rev/
  event/outbox changes and concurrent sync-vs-PATCH checks; real
  `PGRequirementReader` non-empty associations inside the write transaction,
  reverse release-content edges, cross-tenant hiding and denied hidden-set
  replacement; all content kinds isolation across list/detail/write and
  hidden-parent filtering; per-`(tenant, source, stream)` sequences for two
  sources each contiguous from 1, concurrent allocation without duplicates,
  persisted `trace_id`, full rollback on outbox failure; PG policy scope
  coverage with row/rev/audit assertions; simultaneous scope-change
  replacement old-edge rejection for iteration requirements, release content
  and release parent; fail-closed durable readers without transaction support;
  requirement archive/scope-change committed before create/replace rejected
  with zero side effects; and double-connection tests proving `LoadRequirementTx`
  holds `FOR SHARE` so competing archive or ownership changes conflict while
  validation runs and succeed only after commit
  (`TestPlanningIntegrationPG*`).
- `planning_migration_integration_test.go`: isolated-DB migration verification
  — policy TEXT widening with UUID round trip, downgrade preflight blocking
  role-policy rows before any table is dropped and recovery drill, 0039 event
  compatibility no-op after event migrations and refusal of per-source
  sequence gaps, baseline upgrade from the shared schema, and fresh
  up/down/up round trip (`TestV01*`).
- `contract_test.go`: scope validation/containment, association checks, strict
  decoding (non-object bodies, unknown fields, trailing content, nested
  unknown fields), body-path handling, query scope parsing, `If-Match`
  parsing including weak-prefix rejection (`W/"7"` returns `400 INVALID_FIELD`),
  pagination and cursor tenant binding (`TestParseIfMatch`,
  `TestCursorTenantBinding`, `TestDecodeStrict`, `TestDecodeBodyPaths`,
  `TestRouteRegistrationConstraints`), response envelopes, error status
  mapping.
- `permissions_test.go`: catalog integrity (unique keys, one-to-one
  resource/operation, default role classes, human-only set, bidirectional
  endpoint coverage), endpoint catalog integrity (unique route/method,
  write/If-Match consistency, required phase-1 endpoints, attachment/org member
  routes, dynamic mapping whitelist and mutual exclusion), error catalog
  consistency, in-memory policy store isolation
  (`TestEndpointCatalogIntegrity`, `TestEndpointCatalogCoversEveryPermissionKey`).
- `authorizer_test.go`: default role matrix, scope admin inheritance, explicit
  grants and deny-wins, cross-tenant hiding, platform admin audit-only view,
  human-only enforcement, object visibility ordering including agent
  delegation scope hiding objects with 404, requested-scope validation after
  visibility, policy store failure stops authorization, iteration reopen
  mapping and `phase: "authorized"` audit, scope-change old/new scope and edge
  validation, sync lock, cross-tenant and locked audit sanitization, scope
  containment, agent delegation and epoch/revocation checks
  (`TestAuthorizerObjectHidingAndScopeContainment`,
  `TestAuthorizerVisibilityOrderingAndPolicyFailure`,
  `TestAuthorizerIterationReopen`, `TestAuthorizerScopeChange`).
- `middleware_test.go`: end-to-end HTTP guard behavior with the mock
  directory/resources: unauthenticated and invalid credential handling, human
  authorization and object hiding, missing vs hidden identical responses and
  audits, hidden object with mismatched requested scope, cross-tenant requested
  scope audit, policy store failure stops authorization before handler/replay,
  agent authorization and delegation scope, idempotency replay/key reuse
  ordering, delegation isolation by effective user and task with same-key/body
  replay for the original delegation, `If-Match` conflict and field errors,
  acceptance `user_final` permission substitution, public-guard iteration
  transition mapping for completed/cancelled states (update-only denied,
  read+reopen without update allowed, deny-wins, revocation blocks replay, and
  stale-rev failures record only `phase: "authorized"`), scope-change PATCH
  flows distinguishing target new scope from requested visibility scope
  (same-tenant move succeeds, either-side or both-side scope_change missing
  denied, uncovered edge 422, synced 400, cross-tenant 404, revocation blocks
  replay, stale rev not applied), delegation-limited agent and restricted guest
  missing vs hidden 404 parity with audit shape parity while collection 403 and
  readable action 403 remain, tenant resolution without or with a forged
  `X-Tenant-ID` header (multi-membership ambiguity `400 INVALID_FIELD`,
  unverified/conflicting hint `404 NOT_FOUND` with caller-tenant
  `cross_tenant: true` audit and unverified-selection metadata, agent binding
  conflict, no-membership `403 DENIED` with platform `collab_security` audit,
  membership-lookup failure `500`, cross-tenant requested-scope and
  human-access audits with no foreign IDs, route-template path assertion,
  hidden/missing desensitized target and audit parity), scope mismatch, list
  pagination, cursor tenant binding switch rejection, attachment
  detail/download, sync retry with `{event}`, and audit record content
  (`TestHTTPObjectVisibilityOrderingAndAudit`,
  `TestHTTPObjectVisibilityDelegationAndRestrictedGuest`,
  `TestHTTPTenantResolutionWithoutOrForgedHeader`,
  `TestMemoryDirectoryCallerTenantResolution`,
  `TestHTTPIterationTransitionDynamicAuthorization`,
  `TestHTTPIterationReopenStaleRevIsNotApplied`,
  `TestHTTPScopeChangeAuthorizationAndLock`,
  `TestHTTPScopeChangeStaleRevIsNotApplied`,
  `TestHTTPPolicyStoreFailureStopsAuthorization`,
  `TestHTTPDelegationIdempotencyIsolation`,
  `TestHTTPCursorBoundToTenantContext`).
- `gate_http_test.go`, `gate_integration_test.go`,
  `gate_review2_http_test.go`, `gate_review2_integration_test.go`: pinned stage-gate config
  snapshot and role-group roster freezing (multi-role countersign where one
  role group cannot pass the whole gate, cross-role duplicate members, and
  `all`/`any`/`sequential` within each group), evidence-before-exemption and
  executable evidence failures, whole-gate `allow_exempt` (`template_allow_exempt`)
  with `gate.exempted` events/audit and no notices/votes, stage-order
  enforcement (skip rejection, prior-stage prerequisite, return-to-previous
  supersede chain and successor blocking), current and previous return with
  reason retention, rejected rounds, resubmission round allocation and
  previous-round vote retention, actual-executor separation-of-duties with
  create-time satisfiability blocking, agent human-executor attribution vs pure
  agent proxy semantics, explicit override with required reason and basis, pause
  on revoked checker permission and reopen new round preserving old votes,
  joint sequential cycle rejection with SoD enabled and disabled, stale paused
  round reopen rejection and latest-paused concurrent reopen single winner,
  reopen preserving the original actual executor and blocked self-vote,
  reopen `If-Match` binding across concurrent-pause interleavings (stale rev
  rejected with no writes, refresh retry bound to current paused rev succeeds
  once), empty-executor reopen keeping the reopening operator eligible as sole
  checker while declared-executor self-vote remains blocked, manual human
  submission executor attribution and rejection boundaries,
  handover create/transition/final-accept concurrent exclusion with stage gate
  open, architecture-design stage role checks/approvals, agent submission boundary and
  `403 HUMAN_REQUIRED`/`403 DENIED` vote rejection, list views/filters/pagination
  and per-item authorization, cross-tenant hiding, EX-16 close/archive
  `GATE_PENDING` blocking for active/missing/returned/rejected/superseded/paused
  gates and early initial-state close/archive allowance, shared requirement
  lock concurrent open-vs-close exclusion, request-transaction audit rollback
  and retry, template pinning under later template versions, and PostgreSQL
  HTTP/store persistence, event/outbox/notice/audit rows, and concurrent vote
  revision conflicts against an isolated `collab_*_test` database.
- `handover_http_test.go`, `handover_integration_test.go`: handover
  transition creation and receiver scope validation (including kind isolation
  for same-UUID user/agent receivers under role and `user_ids` restrictions,
  and legal user/agent positives), multi-receiver partial/final accept,
  reject/revoke/remind state machine and RV-08 default termination, in-flight
  lock blocking of requirement edits/transitions/archive and duplicate
  handovers, atomic acceptance rollback/retry, events/outbox/notices/audit
  persistence, list views/filters/authorization, human and agent initiator
  kind isolation for initiated lists/allowed_actions/remind/revoke, and
  PostgreSQL HTTP integration plus concurrency (parallel create, final accept
  vs revoke revision conflict) against an isolated `collab_*_test` database.
- `requirement_http_test.go`, `requirement_child_http_test.go`,
  `requirement_integration_test.go`: requirement CRUD, template pinning and
  required-field validation, state-machine edge/required/comment/receiver
  validation, handover lock blocking, soft archive and title reuse, list views
  (`all`/`participating`/`created`/`pending`/`stale`), filters and
  `handover_pending`, notes/comments with file references, review records,
  attachment upload validation (size, empty, SVG, content-type mismatch,
  multipart fields), metadata/download/list authorization, scope inheritance,
  `If-Match`/idempotency/audit flows, atomic transition failure/retry/replay,
  baseline-state rejection, top-level roles patch rejection including templates
  with a custom `roles` field, template lookup/state
  failure visibility, transition-note immutability, parent-archive note
  immutability and concurrent parent-archive serialization, and memory + PostgreSQL
  store/HTTP integration against an isolated `collab_*_test` database
  (including direct DB snapshots and constraint rejections). `internal/collab/migrations` tests
  cover the 107-entry migration plan, static schema rules, template,
  requirement-domain, people, handover, baseline/change, planning, and
  stage-gate table constraints, up/down rollback, and concurrent index
  cleanup.
- `template_config_test.go`, `template_http_test.go`,
  `template_integration_test.go`: template configuration validation
  (fields, states, edges/transition matrix, stage gates, acceptance stages,
  built-in fields, handover/receiver scope rules), memory and PostgreSQL
  template stores, draft/active/archived lifecycle (including active-version
  archiving and resolution fallback) and immutable active versions,
  automatic version allocation, scope inheritance and override
  resolution with shadowed versions, effective/version list views and cursor
  pagination, HTTP authorization/audit/idempotency/If-Match flows, and
  destructive-migration/DB-constraint checks against an isolated
  `collab_*_test` database.
- `baseline_change_test.go`, `baseline_change_remediation_test.go`,
  `baseline_change_integration_test.go`: baseline draft/confirm lifecycle,
  complete snapshot validation and field/substructure errors, initial
  confirmation gates (passed review, template state/edge, confirmer roles,
  competing initial drafts, closed requirements), change state machine,
  stale source-baseline rejection, serial and concurrent stale change
  decisions (`409 REV_CONFLICT` with no extra pointer/rev/baseline/event/outbox
  writes), agent/human permission and `allowed_actions` consistency, and
  requirement transition action suppression, with memory HTTP and isolated
  PostgreSQL integration coverage.
- `epic_solution_test.go`, `epic_solution_integration_test.go`: epic CRUD,
  baseline pinning gate (`409 BASELINE_REQUIRED`), permission/cross-tenant
  hiding, scope mismatch, progress/owner/follower validation, related
  solution/story IDs, solution CRUD and attachment constraints (missing,
  wrong requirement, SVG, empty, oversized, cross-tenant), activation and
  atomic sibling deactivation, single-active invariant, stale-reference
  judgment for solutions and stories without rewriting references, referenced
  archive rejection, allowed-actions matrix, cursor pagination, and memory
  plus isolated PostgreSQL HTTP/store/concurrency integration
  (`TestEpic*`, `TestSolution*`, `TestStoryQuery*`).
- Execution local fields and merge-back (slice 07a) use the isolated
  `collab.merge_back` table (`v01.0105_merge_back`, unique per
  `(tenant_id, release_id)`, status/commit/proof/branch CHECK constraints)
  plus the concurrent `merge_back_scope_list_idx` index
  (`v01.0106_merge_back_scope_list_idx`). Merge writes take the
  per-`(tenant, source, stream)` advisory lock and then the per-target
  story-binding advisory lock before locking the release projection row, verify
  freshness against the demand release master in the same transaction, upsert
  the merge row, update `local.merge_back`, and append the
  `delivery.merge.changed` execution event with a per-`(tenant, source, stream)`
  sequence and payload `source_version` equal to the merge record `rev`. Gate
  reader evaluation precedes the write, and the
  merge write, local mirror, event, and successful idempotency result share
  one transaction; failures roll back with no merge row/event and retry emits
  one event. Planning `TransitionRelease` rechecks
  the merge row and projection freshness inside the close transaction for
  `must_merge` releases, returning `409 MERGE_REQUIRED` when evidence is
  missing or targets a branch other than `main`; the in-memory planning/sync
  stores mirror the same rules through `SetPlanningMirror` and
  `SetSyncStore`. Story link/progress/archive mutations acquire per-target
  transaction advisory locks in deterministic order (sorted iteration IDs, then
  sorted release IDs) before locking target projection rows in the same order,
  mutating, and aggregating links afterwards, so concurrent writes on different
  stories targeting the same release or iteration serialize without lost
  updates. Sync workers and merge writes acquire the same per-target advisory
  lock before locking or creating a projection row, serializing first
  projection creation with story mutations; clearing the last active story
  resets `story_ids`/`progress` while preserving `acceptance_summary` and
  `merge_back` across resyncs. `SyncService.CheckReleaseAcceptanceGate`,
  `SyncService.RecordReleaseAcceptanceSummary`, and `Deps.ReleaseGates` are the
  integration seams for later gate/acceptance slices (T-11a/T-12a); this
  slice itself adds no gate or acceptance HTTP endpoints (those were added by
  later changes). Verified by
  `execution_local_test.go`,
  `execution_local_integration_test.go`, and
  `execution_local_projection_race_integration_test.go`
  (`TestMergeBackEndpointAndReleaseGateMemory`,
  `TestExecutionLocalStoryBindingsMemory`,
  `TestReleaseAcceptanceSummaryAndStateIndependenceMemory`,
  `TestExecutionLocalStoryBindingsPostgresIntegration`,
  `TestExecutionLocalMergePostgresIntegration`,
  `TestExecutionLocalMergeEventPayloadPostgresIntegration`,
  `TestExecutionLocalMergeFailureAtomicityPostgresIntegration`,
  `TestExecutionLocalStoryBindingsConcurrencyPostgresIntegration`,
  `TestExecutionLocalFirstProjectionStoryBindingRacePostgresIntegration`,
  `TestExecutionLocalAcceptanceAndStatesPostgresIntegration`) plus the
  migration plan/runner schema tests and `SCHEMA_V01.md`.
- `acceptance_models.go`, `acceptance_store.go`, `acceptance_store_pg.go`,
  `acceptance_http.go`: acceptance records persisted in
  `collab.acceptance` (`v01.0107_acceptance`) independently of
  `collab.gate`, configurable acceptance definitions resolved from the pinned
  template, ad-hoc acceptance creation when a template has no definitions,
  stage/final/user-final resolution (including the final acceptance fallback
  chain requirement owner → project lead → requirement creator with
  unauthorized-candidate blocking and recorded fallback source), hidden
  explicit-assignee blocking, round allocation and rejected/returned history,
  user final confirmation separated from internal completion and using the
  dynamic `acceptance.user_confirm` permission, human-only enforcement
  (`403 HUMAN_REQUIRED` for agents), independent per-record `If-Match`/`rev`,
  immutable events/outbox/notices committed atomically with the mutation,
  list views/filters/cursor pagination with per-item authorization, and
  desensitized audit records. Default workflow template configuration and
  seed helpers (`DefaultWorkflowTemplateConfig`,
  `SeedDefaultWorkflowTemplate`) provide the configurable S1–S4 gate plus
  S5 final and separate user-final acceptance definitions without a separate
  unit-test stage. Verified by `default_template_test.go`,
  `acceptance_http_test.go`, and `acceptance_integration_test.go` (memory HTTP
  behavior, resolver/permission boundaries, round history, pagination and
  scope isolation, default S1–S5 flow, PostgreSQL rows/constraints,
  event/outbox/notice/audit persistence, gate-row independence, and
  transaction rollback/retry).
- `sync_permissions_test.go`: effective permission read coverage — parity of
  `Authorizer.EffectiveScopePermission` with `AuthorizeScope` across humans,
  agents, policy sets, scopes, and platform admins with zero audit side
  effects; `EffectiveSyncPermissions` matrix for scope admins, members, guests,
  project leads, restricted guests, cross-tenant/cross-scope targets, explicit
  grants, deny-wins revocation and restore, agent delegation (explicit agent
  grant plus effective-user decision, inactive agents), tenant mode, and
  policy-store failure fail-closed; HTTP `GET /sync` metadata for authorized,
  denied, cross-tenant, cross-scope, and agent identities, no metadata on
  errors, decision changes after policy allow/deny/delete, retry alignment,
  pre-list re-check rejection for a normal mid-request revocation or
  visibility loss with one denial audit and no items or permissions
  (`TestSyncHTTPPermissionsRecheck*`), and existing sync GET/retry
  regression; PostgreSQL integration with
  `PGPolicyStore` and `PGSyncStore` for persisted grants, deny/revoke/restore,
  cross-scope hiding, guest denial, and agent metadata
  (`TestEffectiveScopePermission*`, `TestEffectiveSyncPermissions*`,
  `TestSyncHTTPPermissions*`, `TestSyncPermissionsIntegrationPG`).
- `docs_test.go`: reads this contract, extracts every fenced `json` example,
  validates JSON syntax and UUID formats, checks key request/response/event
  samples against the field types, required fields, enums, event envelope,
  `event_id` retry equality, master/local split, staleness, and parent
  reference shapes, validates the `GET /sync` `permissions` object shape (both
  boolean keys present, no extra keys), and verifies that the endpoint table
  and permission table match `EndpointCatalog` and `PermissionCatalog`
  (including the direct or dynamic binding rule) (`TestContractJSONExamples`,
  `TestContractPermissionTableMatchesCatalog`,
  `TestContractEndpointTableMatchesCatalog`).

No fixed numerical coverage threshold is mandated for this contract slice; the
recorded run reports actual statement coverage and the exercised test names.
Out of scope for this contract harness: database-backed integration of
`PGDirectory` and `PGAuditSink` against a live PostgreSQL instance, real
policy/idempotency persistence verification beyond their PG stores, and the
remaining domain slice handlers (sync worker). The template
configuration, requirement workflow/notes/attachments/reviews, people
organization/resolution, handover, baseline/change lifecycle, planning
(iterations/releases/policies), epic/solution/story-query/story-delivery, and
stage-gate slices are implemented and verified by their own unit, HTTP,
PostgreSQL integration, and migration tests in `internal/collabv1` and
`internal/collab/migrations`; the other slices are verified when implemented.
The mock stores and synthetic examples in this package are the contract test
harness, not a substitute for those later integration tests.
