# Collaboration in-app notices v1

This document describes the server-side in-app notice slice for the
collaboration contract v0.1. It consumes persisted process events from
`internal/collab/trace`, writes one notice per recipient using the existing
`collab.notice` and `collab.outbox` tables, and exposes the catalog's own-only
read endpoints. It does not add endpoints outside the contract catalog, change
migrations, or implement the frontend inbox/badge.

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
unauthorized notices never consume page slots. A direct `id` lookup that is
hidden or missing returns an empty list with `200` and records a desensitized
`notice.read` denial audit (the target notice id is cleared for hidden/missing
lookups).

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

| `type` | Triggering events or payload |
| --- | --- |
| `review_pending` | `review.requested`, `demand.review.requested`, `review.pending`, `review.created`; `demand.requirement.transitioned` to a reviewing state. |
| `baseline_pending` | `baseline.requested`, `demand.baseline.requested`, `baseline.pending`, `baseline.created`; requirement transition to baseline confirmation. |
| `handover_pending` | `handover.created`, `handover.requested`, `handover.pending`, `handover.reminded`, `handover.remind`; requirement transition to handing over; handover decision `remind`/pending. |
| `gate_pending` | `gate.created`, `gate.requested`, `gate.pending`, `gate.started`; `gate.voted` / `delivery.gate.changed` with pending/waiting/requested/empty status. |
| `acceptance_pending` | `acceptance.created`, `acceptance.requested`, `acceptance.pending`; `acceptance.decided` / `delivery.acceptance.changed` with pending/waiting/created/requested/empty status. |
| `returned` | Review/handover/gate/acceptance rejected, returned or revoked events; requirement transitions or decision payloads with return/reject/revoke/send-back markers. |
| `status_changed` | `demand.baseline.confirmed`, `handover.accepted`, passed/approved/completed review and decisive gate/acceptance outcomes, and other requirement transitions. |
| `sync_failed` | Failure event type `sync.failed` or payload `failure_kind: sync_failed`. |
| `agent_blocked` | Failure event type `agent.blocked` or payload `failure_kind: agent_blocked`. |
| `agent_failed` | Failure event type `agent.failed` or payload `failure_kind: agent_failed`. |
| `role_unmapped` | Failure event type `blocking.role_unmapped` or payload `failure_kind: role_unmapped`. |

Events that do not match these triggers (for example ordinary field updates or
solution version changes) produce no notice.

## Recipient resolution

Recipients are resolved from whitelisted event `payload`/`refs` keys only:
`recipient_id(s)`, `recipients`, `receivers`, `remaining_receivers`,
`notify_user_id(s)`, `notification_user_id(s)`, `reviewer_id(s)`, `reviewers`,
`checker_id(s)`, `checkers`, `assignee_id(s)`, `assignees`, `assignee`,
`acceptance_assignee_id(s)`, `acceptor_id(s)`, `acceptors`,
`approver_id(s)`, `approvers`, `owner_id(s)`, `owner_user_ids`,
`owners`, `owner`, `requester_id(s)`, `requester`, `submitter_id(s)`,
`submitter`, `target_user_id(s)`, `user_id(s)`, `users`,
`manager_user_id`, `manager_id`, `role_assignee_id`, `role_owner_id`,
`created_by`, `decided_by`, plus `acceptance_refs[].assignee` and
`acceptance_refs[].assignee_id`. String values, string arrays, object values
with `id`/`user_id`/`user`/`assignee`, and lists of those are supported. Agent
receivers are skipped because in-app inboxes belong to people.

When no explicit recipient key yields a user id, a human event actor is the
fallback recipient. System actors and events with no recipients produce no
notice. Recipient ids are deduplicated and sorted before outbox fan-out.

## Delivery, deduplication and retry

Each event subscription enqueues one `collab.outbox` row per recipient with
destination `notice:<user_id>`. Uniqueness is enforced twice:

- `collab.outbox` unique `(tenant_id, event_id, destination)` deduplicates the
  delivery row.
- `collab.notice` unique `(tenant_id, event_id, user_id)` deduplicates the
  stored notice.

Replaying the same event id, or redelivering the same outbox row, therefore
never creates a second notice. The outbox row scope copies the source event
scope so the existing reference trigger accepts it.

Delivery checks `notice.read` and the target business permission for the
recipient on the event scope before creating a notice. Rows are claimed with
`FOR UPDATE SKIP LOCKED` and a 30-second lease; each claim increments `attempt`.
`Service.ProcessDue` is the worker tick entry point (it is not scheduled by this
slice). Retryable delivery errors reschedule the same row with backoff
`1s, 2s, 4s, 8s, 16s` after attempts 1 through 5; attempt 6 moves the row to
`dead`. Permission failures, unsupported events, invalid destinations and
missing events move the row to `failed` and are not auto-retried. `RetryOutbox`
manually resets a non-sent row to `pending` with `attempt = 0` while preserving
its original row id, event id and destination; a subsequent worker tick tries
the same row again. Sent rows are immutable to retry.

Delivery outcomes are recorded as desensitized `notice.deliver` audit records
(`success`, `failure` with reason `permission_denied`, `delivery_error`, or
`max_attempts_exhausted`). Metadata carries fixed codes such as `notice_type`,
`event_type`, `attempt` and `will_retry`; it never includes event payloads or
recipient destinations.

### Trace integration

`trace.Service.AppendEvent` invokes an optional `EventSubscriber` after
persisting an event; `ReportFailure` invokes `Notifier` when configured,
otherwise `Subscriber`, so a wired notice service receives each failure once.
Subscriber/enqueue failures are returned alongside the persisted event, while
immediate delivery is best-effort and protected by the outbox. The event store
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
a loader-miss denial audit. Successful mark-read records a `notice.read`
`success` audit with fixed metadata (`notice_type`, `event_type`). All audit
metadata is desensitized.

## Jump links

`jump_link` is workspace-relative; the frontend mounts it under the active
workspace prefix.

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
stream, then the event itself.

## Verification

Unit tests use in-memory stores and the collaboration test directory:

```bash
cd server
go test ./internal/collab/notice/ ./internal/collab/trace/ -count=1
```

PostgreSQL integration tests run against an isolated database whose name starts
with `collab_` and ends with `_test`. The fixture drops and recreates only the
`collab` schema in that database and creates a temporary `audit_event` table if
absent. Never point these tests at a shared or production database.

```bash
cd server
COLLAB_TEST_DATABASE_URL="postgres://USER:PASSWORD@127.0.0.1:5432/collab_notice_test?sslmode=disable" \
  go test -p 1 -count=1 ./internal/collab/... ./internal/collabv1/...
```

## Known limitations and open items

- No background scheduler is started by this slice; operators or the runtime
  host must call `Service.ProcessDue` periodically. Manual retry currently has
  no contract HTTP endpoint and is invoked through the service API / runbook.
- Recipient resolution uses the documented payload/refs convention. Resolving
  recipients from workflow role bindings or task bindings when events carry
  only object ids is an integration item for the business slices that emit
  those events.
- Detail uses `GET /notices?id=<uuid>` because the catalog has no dedicated
  detail route. If a dedicated route is added later it should be introduced
  through an architecture/contract change.
- Notice copy is not stored; clients localize from `type`, `business_object`
  and `jump_link`. Unread counts/badges, WebSocket push, external channels and
  export/retention are outside this server slice.
- Baseline-only events without a requirement reference fall back to the
  history jump link because no baseline route is defined.
