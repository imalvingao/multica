# Collaboration in-app notices v1

This document describes the server-side in-app notice slice for the
collaboration contract v0.1. It consumes persisted process events from
`internal/collab/trace`, writes one notice per recipient using the existing
`collab.notice` and `collab.outbox` tables, and exposes the catalog's own-only
read endpoints. It does not add endpoints outside the contract catalog, change
migrations, or implement the frontend inbox/badge.

Event consumption and outbox fan-out commit atomically with the source event
when the runtime wires transactional storage. A background worker started by
the server drains due outbox rows, including rows left behind by a crash or
restart.

## Endpoints

Both routes are registered through the collaboration v1 guard, which resolves
the caller identity, validates tenant/scope, requires `Idempotency-Key` on
writes, and enforces `If-Match` on object updates.

| Method | Path | Permission | Scope | Behavior |
| --- | --- | --- | --- | --- |
| `GET` | `/api/collab/v1/notices` | `notice.read` | query | List or detail the caller's own notices; strictly read-only. |
| `POST` | `/api/collab/v1/notices/{id}/read` | `notice.read` | resource | Mark one own notice read at the current `rev`; writes an immutable read state only. |

The catalog has no separate `GET /notices/{id}` route. Read-only detail is
served by the list endpoint with an exact `id` query filter (`GET /notices?id=<uuid>`).
This preserves the route catalog while giving clients a single-item view.

Notice responses include `id`, `rev`, `scope`, `event_id`, `event_type`,
`user_id`, `type`, `state` (`unread` or `read`), `read_at`, `business_object`
(`{kind, id}`), `jump_link`, `source`, `occurred_at`, `created_at`, and
`updated_at`. The notice type, business object and jump link are derived from
the immutable source event at read time; `collab.notice` stores only read state
and references.

### List filters and pagination

| Parameter | Description |
| --- | --- |
| `state` | Optional `unread` or `read`. |
| `type` | Optional repeatable or comma-separated notice type filter; unknown types return `INVALID_FIELD`. |
| `id` | Optional notice UUID for single-item detail lookup. |
| `limit`, `cursor` | Standard collaboration v1 pagination bound to the active filters. |

Results are ordered by `created_at DESC, id DESC`. Items are filtered for
ownership, scope containment and current item permissions before pagination, so
unauthorized notices never consume page slots.

A direct `id` lookup that is missing, owned by another user, or denied by a
current permission check returns an empty list with `200` and records a
desensitized `notice.read` denial audit. Hidden or missing lookups use reason
`not_found_or_denied` and clear the target notice id so another user's notice id
is not disclosed; a current-permission denial uses `permission_denied`. If the
caller's own notice exists and passes permissions but is filtered out only by a
mismatching `state` or `type` query filter, that is not a denial and no denial
audit is written.

### Marking read

`POST /notices/{id}/read` requires `Idempotency-Key` and `If-Match: <rev>` and
accepts an empty body or `{}`. It atomically moves `rev` from `n` to `n+1`,
sets `read_at`, and returns the updated notice with an empty `allowed_actions`
list. Repeating with the same `Idempotency-Key` replays the stored response.
Repeating with a fresh key and the current read `rev` returns the same view
without changing `rev` or emitting another read audit. A stale `If-Match`
returns `REV_CONFLICT`. Another user's notice, a cross-tenant notice, or a
notice whose target object permission was lost returns `NOT_FOUND`.

`GET /notices` never marks a notice read, including when requested with `id`.

## Notice types and event classification

`Classify` applies rules in this order:

1. Failure event types or `payload.failure_kind` select a failure notice type.
2. Return markers take priority over every other marker:
   `payload.returned` / `payload.is_returned`, or a
   `payload.action` / `result` / `decision` / `vote` / `status` / `state`
   token containing a return, reject, revoke, or send-back marker.
3. An explicit category hint selects the notice category:
   `payload.to_state_category`, `state_category`, `notice_type`, or
   `notice_hint`. The value must belong to the family supported by the event.
4. An explicit pending marker selects the family's pending category:
   `payload.pending` / `payload.is_pending` set to a true value, or the
   family-specific pending tokens documented in the mapping table below.
   `demand.requirement.transitioned` has no pending category of its own; a
   pending flag there without a category hint yields `status_changed`.
5. Only `demand.requirement.transitioned` falls back to the default migration
   state-code mapping in `payload.to_state` / `to` / `state` / `new_state` /
   `target_state`: `reviewing` -> `review_pending`,
   `to_baseline_confirm` -> `baseline_pending`, `handing_over` ->
   `handover_pending`, `accepting` -> `acceptance_pending`, `returned` ->
   `returned`.
6. Every other transition or decision is `status_changed`. Missing, empty or
   unrecognized result/status/state values never default to a pending category;
   a requirement transition with no state and no category hint is
   `status_changed`.

Events that do not match these triggers (for example ordinary field updates or
solution version changes) produce no notice.

### Event-to-notice mapping catalog

`EventMappingCatalog` in `internal/collab/notice/event_mapping.go` is the
single source for this table. Tests assert that the catalog matches the
`Classify` switch, covers every one of the eleven notice types, and agrees with
`trace.EventCoverageManifest`.

Legend for missing-recipient behavior:

- **skip+audit**: no notice is delivered; write a desensitized `notice.deliver`
  failure audit with reason `missing_recipient`, `agent_only_recipients`,
  `invalid_recipients`, or `empty_recipients`.
- **explicit-only**: explicit recipient fields are required; a human actor is
  never substituted when explicit fields resolve to no human recipient.
- **actor-fallback**: explicit recipient fields are authoritative. A human user
  actor is used only for `status_changed` when the event carries no explicit
  recipient field at all. System and agent actors never fall back.

| Event types | Notice type(s) | Producer / manifest | Classification | Target id keys | Recipient keys | Missing behavior |
| --- | --- | --- | --- | --- | --- | --- |
| `demand.requirement.transitioned` | `review_pending`, `baseline_pending`, `handover_pending`, `acceptance_pending`, `returned`, `status_changed` | Requirement lifecycle emitter; in coverage manifest | Category hint; return markers; otherwise state-code fallback; missing category/state -> `status_changed` | `requirement_id`, `baseline_id` | `recipient_ids`, `recipients`, `reviewer_ids`, `assignee_ids`, `acceptors`, `owner_ids` | skip+audit; pending/returned never fall back to the initiator |
| `review.requested`, `demand.review.requested`, `review.pending`, `review.created` | `review_pending` | Review/baseline compatibility alias; beyond manifest | Fixed event type | `requirement_id` | `recipient_ids`, `reviewer_ids`, `reviewers` | explicit-only + skip+audit |
| `review.returned`, `review.rejected` | `returned` | Review/baseline compatibility alias; beyond manifest | Fixed event type | `requirement_id` | `recipient_ids`, `requester_ids`, `owner_ids` | explicit-only + skip+audit |
| `review.passed`, `review.approved`, `review.completed` | `status_changed` | Review/baseline compatibility alias; beyond manifest | Fixed event type | `requirement_id` | `recipient_ids`, `owner_ids` | skip+audit; actor-fallback allowed |
| `demand.baseline.confirmed` | `status_changed` | Review/baseline emitter; in coverage manifest | Fixed event type | `requirement_id`, `baseline_id` | `recipient_ids`, `owner_ids`, `requester_ids` | skip+audit; actor-fallback allowed |
| `baseline.requested`, `demand.baseline.requested`, `baseline.pending`, `baseline.created` | `baseline_pending` | Review/baseline compatibility alias; beyond manifest | Fixed event type | `requirement_id`, `baseline_id` | `recipient_ids`, `assignee_ids`, `owner_ids`, `approver_ids` | explicit-only + skip+audit |
| `handover.created`, `handover.requested`, `handover.pending`, `handover.reminded`, `handover.remind` | `handover_pending` | Handover emitter; beyond manifest | Fixed event type | `handover_id`, `requirement_id` | `recipient_ids`, `receivers`, `remaining_receivers` | explicit-only + skip+audit |
| `handover.decided` | `handover_pending`, `returned`, `status_changed` | Handover emitter; in coverage manifest | Return markers -> `returned`; category hint or pending/remind/requested markers -> `handover_pending`; otherwise `status_changed` | `handover_id`, `requirement_id` | `recipient_ids`, `receivers`, `remaining_receivers` | explicit-only + skip+audit |
| `handover.accepted` | `status_changed` | Handover emitter; in coverage manifest | Fixed event type | `handover_id`, `requirement_id` | `recipient_ids`, `receivers`, `requester_ids`, `owner_ids` | skip+audit; actor-fallback allowed |
| `handover.rejected`, `handover.returned`, `handover.revoked` | `returned` | Handover compatibility alias; beyond manifest | Fixed event type | `handover_id`, `requirement_id` | `recipient_ids`, `receivers`, `requester_ids` | explicit-only + skip+audit |
| `gate.created`, `gate.requested`, `gate.pending`, `gate.started` | `gate_pending` | Gate emitter; beyond manifest | Fixed event type | `gate_id`, `requirement_id` | `recipient_ids`, `checker_ids`, `checkers`, `reviewer_ids` | explicit-only + skip+audit |
| `gate.voted` | `gate_pending`, `returned`, `status_changed` | Gate emitter; in coverage manifest | Return markers -> `returned`; category hint or pending/waiting/requested/created -> `gate_pending`; otherwise `status_changed` | `gate_id`, `requirement_id` | `recipient_ids`, `checker_ids`, `checkers`, `reviewer_ids` | explicit-only + skip+audit |
| `delivery.gate.changed` | `gate_pending`, `returned`, `status_changed` | Gate emitter; in coverage manifest | Return markers -> `returned`; category hint or pending/waiting/requested/created -> `gate_pending`; otherwise `status_changed` | `gate_id`, `requirement_id` | `recipient_ids`, `checker_ids`, `checkers`, `reviewer_ids` | explicit-only + skip+audit |
| `gate.rejected`, `gate.returned`, `gate.revoked` | `returned` | Gate compatibility alias; beyond manifest | Fixed event type | `gate_id`, `requirement_id` | `recipient_ids`, `submitter_ids`, `requester_ids` | explicit-only + skip+audit |
| `acceptance.created`, `acceptance.requested`, `acceptance.pending` | `acceptance_pending` | Acceptance emitter; beyond manifest | Fixed event type | `acceptance_id`, `requirement_id`, `story_id` | `recipient_ids`, `acceptance_assignee_ids`, `assignee_ids`, `acceptors` | explicit-only + skip+audit |
| `acceptance.decided` | `acceptance_pending`, `returned`, `status_changed` | Acceptance emitter; beyond manifest | Return markers -> `returned`; category hint or pending/waiting/requested/created -> `acceptance_pending`; otherwise `status_changed` | `acceptance_id`, `requirement_id`, `story_id` | `recipient_ids`, `acceptance_assignee_ids`, `assignee_ids`, `acceptors` | explicit-only + skip+audit |
| `delivery.acceptance.changed` | `acceptance_pending`, `returned`, `status_changed` | Acceptance emitter; in coverage manifest | Return markers -> `returned`; category hint or pending/waiting/requested/created -> `acceptance_pending`; otherwise `status_changed` | `acceptance_id`, `requirement_id`, `story_id` | `recipient_ids`, `acceptance_assignee_ids`, `assignee_ids`, `acceptors` | explicit-only + skip+audit |
| `acceptance.rejected`, `acceptance.returned` | `returned` | Acceptance compatibility alias; beyond manifest | Fixed event type | `acceptance_id`, `requirement_id`, `story_id` | `recipient_ids`, `submitter_ids`, `requester_ids` | explicit-only + skip+audit |
| `sync.failed` | `sync_failed` | Sync emitter via trace failure port; in coverage manifest | Fixed failure type or `payload.failure_kind=sync_failed` | `sync_id`, `requirement_id`, `handover_id`, `gate_id`, `acceptance_id`, `baseline_id`, `iteration_id`, `release_id`, `story_id`, `task_id` | `recipient_ids`, `target_user_ids`, `manager_user_id`, `owner_ids` | skip+audit; system actor never falls back |
| `blocking.role_unmapped` | `role_unmapped` | Role resolution emitter via trace failure port; in coverage manifest | Fixed failure type or `payload.failure_kind=role_unmapped` | `task_id`, `requirement_id`, `handover_id`, `gate_id`, `acceptance_id`, `baseline_id`, `iteration_id`, `release_id`, `story_id` | `recipient_ids`, `target_user_ids`, `owner_ids`, `manager_user_id` | skip+audit; system actor never falls back |
| `agent.blocked` | `agent_blocked` | Agent execution trace failure port; in coverage manifest | Fixed failure type or `payload.failure_kind=agent_blocked` | `task_id`, `requirement_id`, `handover_id`, `gate_id`, `acceptance_id`, `baseline_id`, `iteration_id`, `release_id`, `story_id` | `recipient_ids`, `target_user_ids`, `owner_ids`, `assignee_ids` | skip+audit; system actor never falls back |
| `agent.failed` | `agent_failed` | Agent execution trace failure port; in coverage manifest | Fixed failure type or `payload.failure_kind=agent_failed` | `task_id`, `requirement_id`, `handover_id`, `gate_id`, `acceptance_id`, `baseline_id`, `iteration_id`, `release_id`, `story_id` | `recipient_ids`, `target_user_ids`, `owner_ids`, `assignee_ids` | skip+audit; system actor never falls back |
| any other event type | `sync_failed`, `role_unmapped`, `agent_blocked`, `agent_failed` | Trace failure port compatibility payload; beyond manifest | `payload.failure_kind` selects the failure notice type | `task_id`, `sync_id`, `requirement_id`, `handover_id`, `gate_id`, `acceptance_id`, `baseline_id`, `story_id` | `recipient_ids`, `target_user_ids`, `owner_ids`, `manager_user_id` | skip+audit; system actor never falls back |

Review compatibility aliases may carry `review_id` as an event reference, but
`BusinessObjectFor` does not map `review_id` to a direct requirement target.
Producers that need a direct requirement jump link must include
`requirement_id` (or a `subject` object referencing the requirement). An event
carrying only `review_id` falls through to the stream/event fallback; when the
stream kind has no mapped route (for example `review:<id>`), the jump link is
`/collab/history?event={event_id}`.

Beyond the trace coverage manifest, the following 34 recognized event-type
aliases remain explicitly owned by the listed producer families so no dangling
event mapping exists:

- Review: `review.requested`, `demand.review.requested`, `review.pending`,
  `review.created`, `review.returned`, `review.rejected`, `review.passed`,
  `review.approved`, `review.completed`.
- Baseline: `baseline.requested`, `demand.baseline.requested`,
  `baseline.pending`, `baseline.created`.
- Handover: `handover.created`, `handover.requested`, `handover.pending`,
  `handover.reminded`, `handover.remind`, `handover.rejected`,
  `handover.returned`, `handover.revoked`.
- Gate: `gate.created`, `gate.requested`, `gate.pending`, `gate.started`,
  `gate.rejected`, `gate.returned`, `gate.revoked`.
- Acceptance: `acceptance.created`, `acceptance.requested`,
  `acceptance.pending`, `acceptance.decided`, `acceptance.rejected`,
  `acceptance.returned`.

## Recipient resolution

Recipients are resolved from whitelisted event `payload`/`refs` keys only:
`recipient_id(s)`, `recipients`, `receivers`, `remaining_receivers`,
`notify_user_id(s)`, `notification_user_id(s)`, `reviewer_id(s)`, `reviewers`,
`checker_id(s)`, `checkers`, `assignee_id(s)`, `assignees`, `assignee`,
`acceptance_assignee_id(s)`, `acceptor_id(s)`, `acceptors`,
`approver_id(s)`, `approvers`, `owner_id(s)`, `owner_user_ids`, `owner_user_id`,
`owners`, `owner`, `requester_id(s)`, `requester`, `submitter_id(s)`,
`submitter`, `target_user_id(s)`, `user_id(s)`, `users`,
`manager_user_id`, `manager_id`, `role_assignee_id`, `role_owner_id`, plus
`acceptance_refs[].assignee` and `acceptance_refs[].assignee_id`. Creator and
decision metadata keys such as `created_by` and `decided_by` are not recipient
keys. String values, string arrays, object values with
`id`/`user_id`/`user`/`assignee`, and lists of those are supported.

Explicit recipient fields are authoritative:

- If explicit fields contain at least one valid human user id, those
  deduplicated, sorted ids receive notices. The event actor is never added.
- If explicit fields exist but resolve to no valid human user, no notice is
  delivered and a diagnostic audit reason is recorded: agent-only receivers
  yield `agent_only_recipients`; malformed values yield `invalid_recipients`;
  present-but-empty fields yield `empty_recipients`.
- Only when the event carries no explicit recipient field at all does a human
  user actor become the fallback recipient, and only for `status_changed`
  notices. Pending and returned notices never fall back to the initiator, and
  system or agent actors never fall back. Otherwise the reason is
  `missing_recipient`.

## Delivery, deduplication and retry

### Transactional consumption and fan-out

When the collaborative trace service is wired with the notice service, event
append and notice fan-out share one transaction:

1. A source write can call `trace.Service.AppendEventTx(ctx, tx, input)` inside
   its own transaction and commit the source write together with the event.
   `trace.Service.AppendEvent` starts its own transaction when the subscriber
   supports transactional handling and `Service.Tx` is configured.
2. The notice subscriber's `HandleEventTx` runs inside that transaction. It
   records the consumer marker in `collab.inbox_event`, classifies the event,
   resolves recipients, writes missing-recipient diagnostics, and enqueues one
   `collab.outbox` row per recipient, all through the transaction querier.
   Missing-recipient diagnostics use the request context and a
   transaction-capable audit sink (`AuditTxSink.RecordTx`) bound to that same
   transaction. The shared service and its audit sink are not mutated per
   event, and no extra pool connection is acquired while the transaction is
   open.
3. If event append, source write, consumer marking, diagnostic audit write or
   any outbox enqueue fails, the transaction rolls back and no event, consumer
   marker, outbox row or diagnostic audit row is visible. A diagnostic audit
   write failure is returned from `HandleEventTx` so the caller cannot commit
   an event whose failure diagnostic was lost. Replaying the same event after
   a failed transaction is processed once.
4. After commit, the optional `EventCommitHook` performs best-effort immediate
   delivery. Durable pending rows remain the guarantee: if the process stops
   before immediate delivery, the runtime worker drains them after restart.

Uniqueness and idempotency are enforced at three layers:

- `collab.inbox_event` unique `(tenant_id, consumer, event_id)` with consumer
  `notice` ensures one consumption per event; a replay finds the existing
  marker and does not re-enqueue or re-audit.
- `collab.outbox` unique `(tenant_id, event_id, destination)` deduplicates the
  delivery row.
- `collab.notice` unique `(tenant_id, event_id, user_id)` deduplicates the
  stored notice.

The outbox row scope copies the source event scope so the existing reference
trigger accepts it.

### Delivery, worker and retry

Delivery checks `notice.read` and the target business permission for the
recipient on the event scope before creating a notice. Rows are claimed with
`FOR UPDATE SKIP LOCKED` and a 30-second lease; each claim increments both
`attempt` and `rev`. A completion is accepted only while the row is still
`leased` with an active lease, matches the claimed `attempt` and claim `rev`,
and has a `notice:` destination. A worker whose lease was taken over therefore
cannot overwrite the newer owner's result.

The runtime starts `notice.Service.Run(ctx)` from the server process under the
shared worker context, which is cancelled on shutdown. `Run` drains due rows
immediately and then ticks every second (configurable through
`PollInterval`); each tick claims up to 100 rows (configurable through
`BatchSize`) and keeps looping immediately while a full batch was processed, so
a backlog larger than one batch is not stranded. Rows whose lease expired are
reclaimed with the next attempt number.

Retryable delivery errors reschedule the same row with backoff
`1s, 2s, 4s, 8s, 16s` after attempts 1 through 5; attempt 6 moves the row to
`dead`. Permission denials, unsupported events, invalid destinations and
missing events move the row to `failed` and are not auto-retried. Authorization
backend errors are retryable delivery errors.

`RetryOutbox(ctx, actor, tenantID, outboxID, reason)` manually resets an
eligible row to `pending` with `attempt = 0` and no lease while preserving its
original row id, event id and destination; a subsequent worker tick tries the
same row again. Only rows with a `notice:` destination in `failed` or `dead`
status and no active lease are eligible; pending, sent and leased rows, rows of
other consumers, and rows in another tenant are left unchanged. The caller must
present an authorized identity in the row's tenant holding `policy.manage` on
the row's scope. A successful reset writes one desensitized
`notice.outbox.retry` audit record with metadata `attempt: 0` and only
`reason_present: true` when a reason is supplied. Manual retry has no contract
HTTP endpoint; it is invoked through the service API and operator runbook.

Delivery outcomes are recorded as desensitized `notice.deliver` audit records
(`success`, `failure` with reason `permission_denied`, `delivery_error`,
`max_attempts_exhausted`, `event_not_found`, `unsupported_event`,
`invalid_destination`, or a missing-recipient reason). Metadata carries fixed
codes such as `notice_type`, `event_type`, `attempt` and `will_retry`; it never
includes event payloads or recipient destinations.

### Trace integration

`trace.Service.AppendEvent` invokes an optional `EventSubscriber`; when the
subscriber implements `trace.EventTxSubscriber` and `trace.Service.Tx` is set,
the event append and subscriber handling commit in one transaction. A source
transaction can use `trace.Service.AppendEventTx` directly and call
`DeliverCommitted` after commit. `trace.Service.ReportFailure` routes failure
events through `Notifier` when configured, otherwise through `Subscriber`, so a
wired notice service receives each failure once and in the transactional path
failure fan-out rolls back with the event if handling fails. The event store
exposes `GetEvent` and `GetEvents` (`trace.EventReader` /
`trace.EventBatchReader`) for the notice service to resolve referenced events.

## Permissions, scope and audit

Every notice read requires the caller's current `notice.read` permission on the
notice scope plus the target business permission on the event scope:

| Notice/event family | Required target permission |
| --- | --- |
| `handover.*` | `handover.read` |
| `gate.*`, `delivery.gate.*` | `gate.read` |
| `acceptance.*`, `delivery.acceptance.*` | `acceptance.read` |
| `demand.*`, `baseline.*` | `requirement.read` |
| `review.*` | `review.read` |
| `sync_failed` | `sync.read` |
| agent/role failures | `event.read` |
| other events | `requirement.read` for requirement streams, otherwise `event.read` |

List items failing either check are omitted before pagination. Object-route
loads hide inaccessible or foreign notices as `NOT_FOUND` and the guard records
a loader-miss denial audit. Direct `id` lookup denial and state/type
filter-mismatch behavior are described under list filters and pagination.
Successful mark-read records a `notice.read` `success` audit with fixed
metadata (`notice_type`, `event_type`). All audit metadata is desensitized.

## Jump links

`jump_link` is workspace-relative; the frontend mounts it under the active
workspace prefix. Links follow the collaboration v1 web route conventions:

| Target | Link |
| --- | --- |
| requirement | `/collab/requirements/{id}` |
| handover | `/collab/handovers/{id}` |
| gate | `/collab/reviews/{id}` |
| acceptance | `/collab/acceptances/{id}` |
| iteration / release / story / epic | `/collab/iterations/{id}`, `/collab/releases/{id}`, `/collab/stories/{id}`, `/collab/epics/{id}` |
| sync failure | `/collab/sync?event={event_id}` |
| agent/role failure | `/collab/history?event={event_id}` |
| fallback unknown object | `/collab/history?event={event_id}` |

The business object is derived from preferred event-specific ids, then a
`subject` object in payload/refs, then standard object id keys, then the event
stream, then the event itself. Review compatibility aliases are not special
cased in this order: `review_id` is not a standard object key, so direct
requirement links require `requirement_id` (or a `subject` object). An event
with only `review_id` uses the stream/event fallback, and a `review:<id>` stream
resolves to an unmapped object kind whose jump link is
`/collab/history?event={event_id}`. Frontend route mounting for the
inbox/badge and end-to-end jump-link navigation are part of the separate client
slice; their joint verification remains pending until that slice lands.

## Verification

Unit tests use in-memory stores and the collaboration test directory. Mapping
tests assert catalog consistency with `Classify` and the trace coverage
manifest and cover representative fixture events, including a single-key
`review_id` event that falls back to event history:

```bash
cd server
go test -race ./internal/collab/notice/ ./internal/collab/trace/ -count=1
```

PostgreSQL integration tests run against an isolated database whose name starts
with `collab_` and ends with `_test`. The fixture drops and recreates only the
`collab` schema in that database and creates a temporary `audit_event` table if
absent. Fault-injection triggers are scoped to the test fixture's destination
or event target and are removed during cleanup. Never point these tests at a
shared or production database.

Integration coverage includes transactional fan-out rollback, missing-recipient
diagnostic rollback/commit/replay for no-field, agent-only, invalid and empty
recipients, transaction-bound audit write failure rollback, process restart
recovery, replay dedupe, manual retry isolation/authorization/fencing, runtime
worker backlog draining, expired-lease recovery, bounded backoff and dead-letter
handling, and permission denials without automatic retry:

```bash
cd server
COLLAB_TEST_DATABASE_URL="postgres://USER:PASSWORD@127.0.0.1:5432/collab_notice_test?sslmode=disable" \
  go test -p 1 -count=1 ./internal/collab/... ./internal/collabv1/...
```

Measure package coverage with:

```bash
cd server
COLLAB_TEST_DATABASE_URL="..." go test -cover ./internal/collab/notice -count=1
```

## Known limitations and open items

- Manual retry has no contract HTTP endpoint and is invoked through the service
  API / operator runbook. The runtime worker is started by the server process;
  `Service.ProcessDue` remains available for targeted drains and tests.
- Recipient resolution uses the documented payload/refs convention. Resolving
  recipients from workflow role bindings or task bindings when events carry
  only object ids is an integration item for the business slices that emit
  those events.
- Detail uses `GET /notices?id=<uuid>` because the catalog has no dedicated
  detail route. If a dedicated route is added later it should be introduced
  through an architecture/contract change.
- Notice copy is not stored; clients localize from `type`, `business_object`
  and `jump_link`. Unread counts/badges, frontend inbox rendering, WebSocket
  push, external channels and export/retention are outside this server slice.
- Baseline-only events without a requirement reference fall back to the
  history jump link because no baseline route is defined.
