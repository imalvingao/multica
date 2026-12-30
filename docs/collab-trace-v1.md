# Collaboration v1 Process Events, Audit, and Context Pack

This document describes the process-event persistence, change history, audit,
task context pack, explicit relation extension, failure observability, and
coverage checks implemented in `server/internal/collab/trace`.

The endpoint contracts remain defined by
[`collab-v1-contract.md`](collab-v1-contract.md). This document covers the
backend implementation details, query parameters, response shapes, and
verification steps for the trace slice.

## Scope and boundaries

- Process events are append-only and immutable. Corrections are appended as
  `event.corrected` events referencing the corrected event.
- Event and audit access are separate:
  - `GET /events` and `GET /events?format=csv` require `event.read` and return
    process events only.
  - `GET /audit` requires `audit.read` and `GET /audit/export` requires
    `audit.export`. Audit rows never contain process-event payloads, and audit
    permissions never grant business-object or event access.
- Candidate references and relations returned by `GET /context` are filtered by
  the caller's permissions and scope before serialization. Unauthorized
  candidates are omitted rather than disclosed.
- Relations are an explicit writable extension over `collab.relation`. No
  automatic semantic extraction or semantic-layer write is performed.
- The FDM read sample reads demand and execution events under the same tenant
  and caller permission checks; it does not widen visibility.

## Persistence

In the integrated v01 migration plan, `v01.0063_planning_master` owns the
compatible event schema change for the trace slice's original two increments
(`0027_event_trace_id` -> `trace_id TEXT NOT NULL DEFAULT ''` on
`collab.event`; `0028_event_source_stream_seq_unique` -> `(tenant_id, source,
stream, seq)` uniqueness replacing `event_stream_seq_unique`). It adds the
column and constraint only when absent, so it is a no-op when the event
increments ran earlier; the integrated plan does not carry separate
`0027_event_trace_id` or `0028_event_source_stream_seq_unique` versions because
those numbers are occupied by requirement-domain migrations. Stored events are
never renumbered: the up migration refuses existing per-source sequence gaps,
and the down migration refuses to restore the old constraint when different
sources share `(tenant_id, stream, seq)` (back up and restore a pre-upgrade
backup or rebuild into a new schema before downgrading).

- `PGEventStore` appends into `collab.event` and allocates the next `seq` per
  `(tenant_id, source, stream_id)` while holding a tenant/source/stream advisory
  lock. Sequences are contiguous for each source, so interleaved demand and
  execution events on the same stream do not create false gaps for either
  source's consumer, and concurrent writers never receive the same value.
- Retrying the same `event_id` returns the existing event when tenant, stream,
  and content match (idempotent retry). Reusing an `event_id` for another
  tenant is rejected.
- `AppendTx` participates in a caller transaction. A rolled-back append does not
  consume a visible sequence number.
- `PGRelationStore` reads and writes `collab.relation`. It supports explicit
  add/close operations, validity windows `[valid_from, valid_to)`, and the
  existing open-edge uniqueness constraint.
- The upstream `audit_event` table remains append-only (database trigger).
  `PGAuditQuery` queries it without modifying its schema.

### Transactional subscriber fan-out

The trace service supports committing an event together with durable
downstream fan-out rows:

- `EventTxSubscriber` implements
  `HandleEventTx(ctx, tx pgx.Tx, event EventEnvelope) error`. The subscriber
  runs on the same transaction that appended the event, so a subscriber error
  or transaction failure rolls back the event and all subscriber writes.
- `EventCommitHook` implements `EventCommitted(ctx, event EventEnvelope)`. It is
  an optional best-effort callback invoked after commit for immediate delivery;
  callers must not rely on it for durability.
- `Service.Tx` supplies the transaction beginner used by `AppendEvent`. When
  `Subscriber` implements `EventTxSubscriber`, `Events` implements an internal
  transactional appender (`AppendTx`), and `Tx` is configured, `AppendEvent`
  begins a transaction, appends the event, runs the subscriber, commits, and
  then invokes `DeliverCommitted`. Any failure or commit error returns the zero
  envelope after rollback.
- `Service.AppendEventTx(ctx, tx, input)` appends and invokes the transactional
  subscriber inside a caller-owned transaction without committing. The caller
  commits or rolls back the transaction and calls `Service.DeliverCommitted`
  after a successful commit. A subscriber error is returned wrapped and the
  caller should roll back.
- When the configured subscriber is not transactional or `Service.Tx` is nil,
  `AppendEvent` falls back to `Events.Append` followed by the non-transactional
  `EventSubscriber.HandleEvent` call; in that fallback the persisted event is
  returned alongside any subscriber error.
- The production route wiring sets `Service.Tx` to the server transaction
  starter and uses the in-app notice service as the subscriber, so process
  event persistence and notice outbox fan-out are atomic. The notice worker
  drains committed outbox rows and recovers rows left pending by a crash.
- Requirement lifecycle writes (`POST /requirements`,
  `PATCH /requirements/{id}`, `DELETE /requirements/{id}`,
  `POST /requirements/{id}/transition`, and final handover acceptance) use
  `RequirementEventAdapter` to call `Service.AppendEventTx` inside the same
  transaction as the requirement write. They emit
  `demand.requirement.updated` (`created`, `updated`, `archived`) and
  `demand.requirement.transitioned` on stream `requirement:<id>` with source
  `demand`; the requirement store joins the caller transaction through its
  context-bound transaction starter, and post-commit `DeliverCommitted` is
  best-effort. Handover create, partial acceptance, rejection, and revoke keep
  emitting only their existing `handover.*` events. Handover event sequence
  allocation uses the same `tenant_id|source|stream_id` advisory lock and
  source-filtered `MAX(seq)` query as `PGEventStore`, so interleaved handover
  and requirement lifecycle events keep one contiguous per-source sequence.
  In-memory fixtures snapshot the requirement record and remove any freshly
  created transition note when event append fails, matching the PostgreSQL
  rollback behavior.

## Endpoints

### `GET /events`

Permission: `event.read`.

Query parameters:

| Parameter | Description |
| --- | --- |
| `entity` | `<object_type>:<uuid>`; matches the entity stream or event `refs` containing the UUID. |
| `entity_type`, `entity_id` | Alternative to `entity`; both are required together. |
| `type` | Event type; repeatable or comma-separated. |
| `source` | `demand` or `execution`. |
| `actor_type` | `user`, `agent`, or `system`. |
| `actor_id` | Actor UUID. |
| `task_id` | Matches `actor.task_id`, `refs.task_id`, or `payload.task_id`. |
| `failure_kind` | `sync_failed`, `role_unmapped`, `agent_blocked`, or `agent_failed`. |
| `since`, `until` | Inclusive RFC3339 occurrence-time bounds. |
| `format` | `json` (default) or `csv`. |
| `limit`, `cursor` | Standard collaboration v1 pagination and cursor binding. |

JSON responses use the collaboration v1 list envelope
`{items, next_cursor, trace_id}`. Events are ordered by `(occurred_at, event_id)`
ascending. Unauthorized events are filtered before pagination and `has_more` is
computed from the authorized result set.

CSV export uses the same permission and filters, returns up to 2000 rows, and
sets:

- `Content-Type: text/csv; charset=utf-8`
- `Content-Disposition: attachment; filename="events.csv"`
- `X-Trace-ID`
- `X-Export-Truncated: true` when the result was capped

CSV columns: `event_id`, `tenant_id`, `scope_kind`, `workspace_id`,
`project_id`, `source`, `stream_id`, `seq`, `schema_version`, `type`,
`actor_type`, `actor_id`, `actor_task_id`, `occurred_at`, `trace_id`, `refs`,
`payload`.

### `GET /context`

Permission: `context.read`.

Query parameters:

| Parameter | Description |
| --- | --- |
| `task_id` | Required UUID identifying the task. |
| `as_of` | Optional RFC3339 timestamp; defaults to the current server time. |

Response (`data`):

```json
{
  "principal": {
    "actor_type": "agent",
    "actor_id": "agent-id",
    "user_id": "user-id",
    "effective_user_id": "user-id",
    "agent_id": "agent-id",
    "task_id": "task-id",
    "tenant_id": "tenant-id"
  },
  "refs": [
    {
      "kind": "requirement_background",
      "id": "requirement-id",
      "scope": {"kind": "project", "tenant_id": "...", "workspace_id": "...", "project_id": "..."},
      "event_id": "event-id"
    }
  ],
  "relations": [
    {
      "id": "relation-id",
      "tenant_id": "...",
      "scope": {"kind": "project", "tenant_id": "...", "workspace_id": "...", "project_id": "..."},
      "src_kind": "requirement",
      "src_id": "requirement-id",
      "dst_kind": "solution",
      "dst_id": "solution-id",
      "kind": "implemented_by",
      "valid_from": "2026-12-27T10:00:00Z",
      "valid_to": "2026-12-28T10:00:00Z",
      "rev": 1,
      "created_by": "user-id"
    }
  ],
  "valid_at": "2026-12-27T10:05:00Z"
}
```

Refs are derived from process events correlated with `task_id` and optional
`ContextSource` candidates. Only events with `occurred_at <= as_of` are scanned,
and `ContextSource.ListContextRefs` receives `as_of` so external candidates are
limited to that point in time. Each candidate ref and each relation endpoint
must pass the caller's permission and scope check and be valid at `as_of`;
relations outside their `[valid_from, valid_to)` window and unauthorized
relations are excluded. Evidence and historical decision refs are included in
`refs` as additional `kind` entries; relations only include rows where both
endpoints are authorized and the row's validity window covers `as_of`.

### `GET /audit`

Permission: `audit.read`.

Query parameters:

| Parameter | Description |
| --- | --- |
| `category`, `action`, `action_prefix` | Audit category, exact action, or action prefix. |
| `actor_type`, `actor_id` | Actor filters. |
| `target_type`, `target_id` | Target filters. |
| `result`, `reason_code` | Outcome filters (`success`, `denied`, `failure`). |
| `from`/`since`, `to`/`until` | Inclusive RFC3339 occurrence-time bounds. |
| `limit`, `cursor` | Standard collaboration v1 pagination. |

Results are ordered most-recent first by `(occurred_at, id)`. Scope containment
follows the caller's resolved scope: tenant scope returns all rows in the
tenant, workspace scope returns rows for that workspace, and project scope
returns rows for that workspace and project.

### `GET /audit/export`

Permission: `audit.export`.

Uses the same filters as `GET /audit`. Up to 2000 rows are returned as CSV with
columns `id`, `occurred_at`, `tenant_id`, `workspace_id`, `project_id`,
`category`, `action`, `actor_type`, `actor_id`, `target_type`, `target_id`,
`result`, `reason_code`, `metadata`, `request_id`, `ip`. The headers match the
event export headers, with filename `audit.csv`.

A successful export writes an audit completion record with action `audit.export`,
result `success`, the response trace ID as `request_id`, and metadata
`scope_kind`, `method`, `path`, and `phase: "completed"`.

### `GET /events/options`

Permission: `event.read`.

Returns deduplicated filter candidates derived from caller-visible events under
the standard collaboration v1 list envelope:

```json
{
  "items": [
    {"kind": "requirement", "id": "11111111-1111-4111-8111-111111111111", "label": "Audit export", "hint": "requirement draft"}
  ],
  "next_cursor": "",
  "trace_id": "7d1f1a7c2f4e4a9c"
}
```

Query parameters:

| Parameter | Description |
| --- | --- |
| `field` | Required; `entity` or `actor`. Any other value returns `400 INVALID_FIELD`. |
| `entity_type` | Optional with `field=entity`: `requirement`, `epic`, `story`, `iteration`, `release`, `acceptance`, `handover`, `baseline`, `issue`, `run`, or `pr`. Rejected for `field=actor` or unknown values. |
| `actor_type` | Optional `user`, `agent`, or `system`. For `field=actor`, restricts actor candidates; for `field=entity`, restricts the underlying visible events. System actors have no ID and produce no actor candidates. |
| `q`, `limit`, `cursor` | Collaboration v1 list search and pagination parameters; `q` matches only `kind`, `label`, `hint`, and `id`, and a complete UUID matches `id` exactly. Cursors are bound to the query fingerprint. |

Candidates are ordered and deduplicated by `(kind, id)`. Labels are resolved
through one batched query per candidate kind rather than per-candidate detail
lookups; an exact UUID `q` filters candidates before label resolution, and an
empty `q` resolves labels only for the returned page. Each returned record is
then authorized against its own full scope with the record kind's read
permission (cached per permission and scope), so a workspace-scope lookup never
uses labels from inaccessible child projects. For entity candidates, labels are
resolved from the corresponding readable resource directory/list only when
that object is readable by the caller; `run` and `pr` use event type,
occurrence time, and a short ID. Actor candidates use the readable directory
display name when available (workspace/project scopes require a current
workspace member caller, tenant scope follows the tenant directory rules, and
empty names never fall back to email), otherwise the metadata fallback.
Hidden entities, private-project events, inaccessible child-project titles,
other tenants, hidden directory names/emails, and system actors never appear or
match `q`; searching for a hidden exact UUID returns an empty list.

### `GET /audit/options`

Permission: `audit.read`.

Query parameters: required `field=actor` (any other value is
`400 INVALID_FIELD`), optional `actor_type` (`user`, `agent`, or `system`) and
`category`, plus the shared `q`, `limit`, and `cursor` parameters.

Candidates are deduplicated actors from audit entries visible under the same
scope and category rules as `GET /audit`, ordered by `(kind, id)`. Entries in
other tenants, hidden scopes, or with system actors contribute no candidates.
Responses use the same `{items, next_cursor, trace_id}` option envelope.

### `GET /context/options`

Permission: `context.read`.

Query parameters: optional `as_of` (RFC3339 cutoff applied to the event scan;
defaults to the server current time, matching `ContextPack`), plus shared `q`,
`limit`, and `cursor`. Invalid `as_of` returns `400 INVALID_FIELD` with
`field=as_of`.

Only `kind: "task"` candidates are returned. Candidate task IDs are gathered
from caller-visible events (event read and desensitization rules apply,
`occurred_at <= as_of`) that also pass `context.read` for the event scope; task
IDs come from `actor.task_id`, `refs.task_id`, and `payload.task_id`. A task is
included only when at least one visible context association is authorized for
the caller: event references are extracted with the same rules as `ContextPack`
(`collectContextRefsFromEvent`) and optional `ContextSource` references are
normalized to the request scope, then each association is checked with
`CanAccessScope` and its kind permission or explicit permission override. A
visible event carrying only `task_id` with no authorized association does not
qualify the task. The handler validates events and associations in batch over
the event stream and never calls `ContextPack` per candidate, never enumerates
binding tables or raw payloads, and never infers task existence from an empty
context pack. Display uses a readable authorized association title/number when
available; otherwise it uses event type, time, and short ID. An unauthorized
task, a task without an authorized association, or an exact search for its UUID
returns an empty list with no existence signal.

## Failure observability

`Service.ReportFailure` records one of four failure kinds as an append-only
process event:

| `failure_kind` | Event type |
| --- | --- |
| `sync_failed` | `sync.failed` |
| `role_unmapped` | `blocking.role_unmapped` |
| `agent_blocked` | `agent.blocked` |
| `agent_failed` | `agent.failed` |

The stored payload includes `failure_kind`, `reason`, `error_code`, `retryable`,
and `task_id` when supplied. Failure delivery follows the configured ports:

- When `Notifier` is set, `ReportFailure` persists the event without invoking
  the subscriber and then calls `Notifier.NotifyFailure` with the stored event
  so a notification/alert adapter can deliver it. A notifier failure is
  returned alongside the persisted event; the event remains persisted and
  queryable via `QueryFailures` or `GET /events?failure_kind=...`.
- When `Notifier` is nil and `Subscriber` is set, `ReportFailure` routes the
  failure event through `appendEvent` with subscriber notification enabled. If
  the subscriber supports transactional handling and `Service.Tx` is configured,
  the failure event and subscriber fan-out commit atomically and a subscriber
  error rolls the transaction back. In the non-transactional fallback the
  persisted event is returned alongside any subscriber error.
- Configured subscribers also receive every event appended through
  `AppendEvent`. The in-app notice slice (`internal/collab/notice`, see
  `collab-notice-v1.md`) consumes these ports; production wiring uses the
  transactional subscriber route without a separate notifier.

## FDM read sample

`Service.ReadFDM` returns a `FDMReadResult` with authorized `demand` and
`execution` event slices, counts per source, and the effective tenant and scope.
It authorizes `event.read` for the requested scope first, then applies the same
per-event permission prefilter as `GET /events`. It returns no cross-tenant,
out-of-scope, or unauthorized events.

## Coverage checklists

`EventCoverageManifest` defines the critical process-event classes:
requirement changes, baseline confirmation, solution versions, handovers, gate
checks, acceptance, planning, delivery, and failures. `CheckEventCoverage`
matches recorded events by event type and checks envelope completeness through
`MissingEventFields` (identity, tenant, scope, source, stream, seq, schema
version, type, actor, time, trace ID, `refs` keys `entity_id`, `before`, `after`,
`evidence`, and payload).

`AuditCoverageManifest` defines audit classes: status transitions, configuration
changes, permission changes, sync actions, and authorization denials.
`CheckAuditCoverage` matches entries by exact action, action prefix, or denied
`collab`/`collab_security` audit records.

These manifests are Go values (`EventCoverageManifest`, `AuditCoverageManifest`)
and are exercised by the package tests; they can be consumed by business slices
and review checks without a separate runtime endpoint.

## Verification

Run unit tests (PostgreSQL integration tests are skipped when no test database
is configured):

```bash
cd server
go test ./internal/collab/trace/ -count=1
```

For integration tests, use an isolated local PostgreSQL database whose name
starts with `collab_` and ends with `_test`. The test fixture drops and recreates
only the `collab` schema in that database and creates a temporary `audit_event`
table if the isolated database does not have one.

```bash
cd server
createdb collab_trace_test
COLLAB_TEST_DATABASE_URL="postgres://USER:PASSWORD@127.0.0.1:5432/collab_trace_test?sslmode=disable" \
  go test -p 1 -count=1 ./internal/collab/... ./internal/collabv1/...
```

Use a disposable local database and credentials; never point these tests at a
shared or production database.

## Known limitations

- `GET /events` and `GET /audit/export` cap exports at 2000 rows and signal
  truncation through `X-Export-Truncated`; larger exports require narrower
  filters.
- The context pack reads explicit relations and event-derived refs. It does not
  infer semantic links or mutate business masters.
- Audit CSV export includes `ip` when the audit sink recorded one; the default
  database audit sink delegates to the existing upstream audit recorder, whose
  IP handling is unchanged.
- Failure notifications are delivered through the injected `Notifier` (or
  transactional/non-transactional `Subscriber` when no notifier is set); this
  slice does not add a standalone worker or external channel integration. The
  in-app notice slice provides outbox-backed delivery and the runtime worker
  that drains it.
