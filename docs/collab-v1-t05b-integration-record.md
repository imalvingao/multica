# Collab v1 T-05b integration record (I74-252)

## 1. Summary

- Task: I74-252 (T-05b) — iteration and release list, detail, and create UI plus real `/api/collab/v1` integration evidence.
- Result: **PASS** for the synthetic joint scenarios below. All 216 assertions passed; no scenario assertion failed.
- Important boundary: this record is frontend/integration evidence, not product or architecture final acceptance. It is also not a substitute for execution-side sync verification (see Limitations).
- Tested frontend revision: `201f46cbd` on branch `agent/mini/9d7ba1c8cf40` (ADR-252 alignment on top of initial T-05b delivery `717d94713`).
- Tested backend revision: T-05a `44ada11ee1784d524fbc34f081117c3e21551f1e`, contract `docs/collab-v1-contract.md` v0.1.1.
- Test time: 2026-12-27 (UTC).

## 2. Basis and scope

| Item | Version / source | Use in this record |
|---|---|---|
| Product requirements | REQ-MUL-002 v1.0 (workspace doc `352ee56c-8669-4a04-9aa4-5fa5fbb57877`) | Demand-side iteration/release pages, explicit scope, permission hints, scope change control (P2-IV-01/02/05/06). |
| Architecture | ARCH-MUL-002 v1.0 (workspace doc `df93bbbd-7845-43ec-ad9b-a256fa880711`) + Appendix ADR-252 v1.0 (platform history 6) | Collab v1 boundaries, identity model, read filtering, sync lock, and write rules. |
| API contract | T-05a `44ada11ee:docs/collab-v1-contract.md` v0.1.1 | `/api/collab/v1` request/response fields, error codes, If-Match/Idempotency-Key rules. |
| T-05a implementation | commit `44ada11ee1784d524fbc34f081117c3e21551f1e` | Authoritative backend under test. |
| T-05b implementation | commit `201f46cbd` | Frontend types, validation, forms, lists, detail views, and post-sync lock UI. |

## 3. Environment and synthetic data

- Backend: isolated local process compiled from T-05a commit `44ada11ee`, running `/api/collab/v1` against an isolated PostgreSQL 16 container. Tenant mode `dual`; dev verification code flow used only to obtain synthetic PATs.
- Frontend: local Next.js web build loaded in headless Chromium against the same backend through the web proxy.
- No production database, production credentials, or real user data were used. Bearer values are redacted as `Bearer [REDACTED synthetic PAT for <role>]`.
- Synthetic tenant: `11111111-1111-4111-8111-111111111111` (T05B Lab Tenant). Synthetic workspace: `22222222-2222-4222-8222-222222222222` (`t05b-lab`, T05B Lab Workspace).
- Synthetic projects: `33333333-3333-4333-8333-333333333331` (Visible Project, workspace visibility), `33333333-3333-4333-8333-333333333332` (Private Project, private, admin only).
- Synthetic requirements: R1 `44444444-4444-4444-8444-444444444441` (visible active), R2 `44444444-4444-4444-8444-444444444442` (private, hidden from member), R3 `44444444-4444-4444-8444-444444444443` (archived), R4 `44444444-4444-4444-8444-444444444444` (visible active).
- Synthetic identities: admin `admin@example.test`, member `member@example.test`, outsider `outsider@example.test` (no tenant or workspace membership).

## 4. T-05a conformance check against ADR-252 and contract v0.1.1

| Requirement | Observed T-05a behavior | Result | Evidence |
|---|---|---|---|
| Iteration exposes `goal` and `requirement_ids` | Create/detail/list/patch/transition responses and events include both fields; `goal` defaults to empty and has a 2000-rune limit. | Match | S1.1, S1.6, S2.1, S3.4, S5.1 |
| Iteration `requirement_ids` validation | Duplicate IDs and invalid UUIDs return `400 INVALID_FIELD(requirement_ids)`; archived requirement returns `422 INVALID_EDGE` and rolls back; unreadable existing or replacement association returns `403 DENIED`. | Match | S1.3, S1.4, S1.5, S2.5 |
| Iteration whole-set replacement and clearing | PATCH replaces the ordered set (`[R4,R1]`), explicit `[]` clears it, and a later PATCH restores it; association positions are preserved in DB rows. | Match | S3.4, S3.5, S3.6 |
| Invisible references filtered on read | Member detail/list returns only readable R1; admin still sees R1 and R2; stored rows remain unchanged. | Match | S2.1, S2.2, S2.3, S2.4 |
| Release exposes `name` | Create/patch/detail/list responses and events include `name`; values over 200 runes return `400 INVALID_FIELD(name)`. | Match | S7.1, S7.2, S7.9, S7.10, S7.11 |
| Release parent write rules | Patch/temp create without parent returns `400 INVALID_FIELD(parent)`; PATCH with `parent=null` or `parent=""` returns `400 INVALID_FIELD(field=parent)` and does not clear the stored parent; a valid replacement parent succeeds and is persisted. | Match | S7.3, S7.4, S7.5, S7.6, S7.8, S7.10 |
| Scope change allowed before sync | Iteration B and release REL-3 move workspace -> project before sync; scope lists move accordingly. | Match | S6.1-S6.3, S8.2-S8.4 |
| Post-sync scope change rejected | PATCH with raw `scope` after `synced_at` is set returns `400 INVALID_FIELD(field=scope)` (`"scope change is locked after sync"`), records a denied audit with `locked=true, synced=true`, and leaves rows/events/outbox unchanged. Normal edits without `scope` still succeed and set `sync_status=pending` while preserving `synced_at`. | Match | S6.4-S6.7, S8.5-S8.6 |
| Release create requires raw `content` | T-05a rejects a create request that omits raw `content` with `400 INVALID_FIELD(field=content)`; the frontend `validateReleaseCreate` always includes `content` (empty array when no references), and all scenario requests include `content: []`. | Match with client behavior; recorded observation | S7.1; frontend contract test `packages/core/collab/api.contract.test.ts` |
No conflict with ADR-252 or contract v0.1.1 was found in the scenarios exercised. Two integration constraints were observed and are documented in Section 10 rather than treated as passes: the requirement table ownership gap and the lack of an execution-side sync executor.

## 5. Scenario results

| Scenario | Scope | Result | Key evidence |
|---|---|---|---|
| S0 | Baseline | PASS | Admin and member list workspace/tenant/project scopes on an empty synthetic database; all return empty collections. |
| S1 | Iteration create and validation | PASS | Admin creates iteration A with `goal` and ordered `requirement_ids`; idempotent replay returns the stored response with no new event; duplicate IDs, invalid UUIDs, and over-limit goal are rejected with `400 INVALID_FIELD`; archived requirement R3 is rejected with `422 INVALID_EDGE` and rolled back. |
| S2 | Read visibility and outsider isolation | PASS | Member detail/list responses include only readable requirement R1 while the stored row still has R1 and private R2. In S2.5 the member PATCH request was built from the filtered read and therefore contained only R1, while the stored association set still included hidden R2; T-05a rejected the whole-set replacement with `403 DENIED` (`existing requirement references are not fully readable`). Outsider is denied list and detail. |
| S3 | Tenant isolation and replacement/clear | PASS | Tenant-scoped iteration does not appear in workspace list; admin replaces A requirement IDs with ordered `[R4, R1]`, clears with explicit `[]`, then restores `[R4, R1]` and updates goal. |
| S4 | Unauthorized creates | PASS | Member create iteration and create release are denied `403 DENIED`; outsider create iteration is denied; admin creates iteration B for scope-change scenarios. |
| S5 | Iteration transitions | PASS | Admin transitions A `plan -> in_progress` with `If-Match`; invalid `in_progress -> plan` is rejected `422 INVALID_EDGE`. |
| S6 | Iteration scope change and post-sync lock | PASS | Admin moves B from workspace to project before sync and scope lists move accordingly. Sync state is simulated at the DB boundary. Post-sync scope PATCH is rejected `400 INVALID_FIELD(field=scope)` with a denied audit carrying `locked=true, synced=true` and no row/event/outbox mutation. A normal name edit after sync succeeds, sets `sync_status=pending`, and preserves `synced_at`. |
| S7 | Release create/edit, name and parent rules | PASS | Admin creates major REL-1 with name; over-limit name and missing parent on patch create are rejected `400 INVALID_FIELD`; patch PATCH with `parent=null` or `parent=""` is rejected `400 INVALID_FIELD(field=parent)` and leaves the stored parent intact; replacing parent REL-1 -> REL-1B succeeds; name update preserves parent; list/detail expose name and parent; transition `plan -> in_development` succeeds; member reads readable release detail. |
| S8 | Release scope change and post-sync lock | PASS | Admin moves REL-3 workspace -> project before sync; project list includes it and workspace list excludes it. After DB-boundary sync simulation, scope PATCH is rejected `400 INVALID_FIELD(field=scope)` with denied audit and no data mutation. |
| S9 | Final list isolation | PASS | Workspace/project/tenant lists return only their scoped iterations and releases; member workspace lists show readable data and release names. |

All 62 step records produced 216/216 passing assertions (`failures: []`). The 62 records consist of 60 real HTTP requests and 2 DB-boundary sync simulations (S6.4 and S8.5); the simulations are not counted as execution-side HTTP steps.

## 6. Redacted request/response excerpts
Headers below keep the synthetic actor's `Authorization` only in redacted form and include `X-Tenant-ID`, `Idempotency-Key`, and `If-Match` where sent. Full per-step requests, responses, assertions, and DB snapshots are attached to I74-252 as the redacted evidence JSON artifact.

**S1.1 — Admin creates workspace-scoped iteration with goal and ordered requirement_ids [R1,R2]**

Request: `POST /api/collab/v1/iterations`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "2ffa7922-3256-471a-9443-571ee47e9854",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441",
      "44444444-4444-4444-8444-444444444442"
    ],
    "start_at": "2027-01-04T00:00:00Z"
  }
}

```

Response: HTTP 201

```json
{
  "data": {
    "id": "4b4c04a9-72f9-40b4-b6c4-3217f7aa1978",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 1,
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441",
      "44444444-4444-4444-8444-444444444442"
    ],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "plan",
    "source_version": 1,
    "sync_status": "pending",
    "sync_event_id": "ef14a50e-fd5e-4180-ba37-5d147246df54",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:23Z",
    "updated_at": "2026-12-27T12:51:23Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000056"
}

```

**S1.3 — Duplicate requirement_ids are rejected with 400 INVALID_FIELD(requirement_ids)**

Request: `POST /api/collab/v1/iterations`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "2894c39b-5f66-4e9a-aa99-36f8a380d476",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "name": "Dup refs",
    "start_at": "2027-01-04T00:00:00Z",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441",
      "44444444-4444-4444-8444-444444444441"
    ]
  }
}

```

Response: HTTP 400

```json
{
  "code": "INVALID_FIELD",
  "message": "requirement_ids must not contain duplicates",
  "field": "requirement_ids",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000058",
  "retryable": false
}

```

**S1.5 — Archived requirement R3 is rejected with 422 INVALID_EDGE and rolls back**

Request: `POST /api/collab/v1/iterations`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "6d500af9-083d-4591-b156-d4134ae38a68",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "name": "Archived ref",
    "start_at": "2027-01-04T00:00:00Z",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441",
      "44444444-4444-4444-8444-444444444443"
    ]
  }
}

```

Response: HTTP 422

```json
{
  "code": "INVALID_EDGE",
  "message": "requirement is archived",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000060",
  "retryable": false
}

```

**S2.2 — Member reads iteration A detail: private R2 is filtered out, goal remains visible**

Request: `GET /api/collab/v1/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Authorization": "Bearer [REDACTED synthetic PAT for member]"
  },
  "body": null
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "4b4c04a9-72f9-40b4-b6c4-3217f7aa1978",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 1,
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441"
    ],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "plan",
    "source_version": 1,
    "sync_status": "pending",
    "sync_event_id": "ef14a50e-fd5e-4180-ba37-5d147246df54",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:23Z",
    "updated_at": "2026-12-27T12:51:23Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000063"
}

```

**S3.4 — Admin replaces A requirement_ids with ordered whole set [R4,R1]**

Request: `PATCH /api/collab/v1/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "5ba659f7-db96-47eb-8b0c-66c4b4b973c6",
    "If-Match": "1",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444444",
      "44444444-4444-4444-8444-444444444441"
    ]
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "4b4c04a9-72f9-40b4-b6c4-3217f7aa1978",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 2,
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444444",
      "44444444-4444-4444-8444-444444444441"
    ],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "plan",
    "source_version": 2,
    "sync_status": "pending",
    "sync_event_id": "4dd76d4f-6e64-490c-948c-d207a72c13f7",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:23Z",
    "updated_at": "2026-12-27T12:51:24Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000072"
}

```

**S3.5 — Admin clears A requirement_ids with explicit []**

Request: `PATCH /api/collab/v1/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "758d0136-c9f7-408d-9d4a-9f4f59a5702e",
    "If-Match": "2",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "requirement_ids": []
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "4b4c04a9-72f9-40b4-b6c4-3217f7aa1978",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 3,
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow",
    "requirement_ids": [],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "plan",
    "source_version": 3,
    "sync_status": "pending",
    "sync_event_id": "e03739bf-baec-4fb8-8884-46af3fbf9804",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:23Z",
    "updated_at": "2026-12-27T12:51:24Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000073"
}

```

**S4.1 — Member create iteration is denied (no iteration.create permission)**

Request: `POST /api/collab/v1/iterations`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "3a8b98f9-5bbb-4509-993c-75f428adffca",
    "Authorization": "Bearer [REDACTED synthetic PAT for member]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "name": "Member attempt",
    "start_at": "2027-03-01T00:00:00Z"
  }
}

```

Response: HTTP 403

```json
{
  "code": "DENIED",
  "message": "permission denied: iteration.create",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000075",
  "retryable": false
}

```

**S5.1 — Admin transitions iteration A plan -> in_progress with If-Match rev 4**

Request: `POST /api/collab/v1/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978/transition`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "ae9b669d-6696-458b-b3c3-55b5970c37c1",
    "If-Match": "4",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "to": "in_progress"
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "4b4c04a9-72f9-40b4-b6c4-3217f7aa1978",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 5,
    "name": "T05B Sprint A",
    "goal": "Ship T-05b planning flow (updated)",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444444",
      "44444444-4444-4444-8444-444444444441"
    ],
    "start_at": "2027-01-04T00:00:00Z",
    "end_at": "2027-01-25T00:00:00Z",
    "state": "in_progress",
    "source_version": 5,
    "sync_status": "pending",
    "sync_event_id": "dd959573-db90-4647-a3ba-371c8a0c3553",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:23Z",
    "updated_at": "2026-12-27T12:51:25Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000079"
}

```

**S6.1 — Admin moves iteration B from workspace scope to visible project P_VIS before sync**

Request: `PATCH /api/collab/v1/iterations/1895252c-26be-4106-9246-1fa815258752`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "6fc8a7a4-d163-4c59-9597-af661a573486",
    "If-Match": "1",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333331"
    }
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "1895252c-26be-4106-9246-1fa815258752",
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333331"
    },
    "rev": 2,
    "name": "T05B Sprint B",
    "goal": "Moved from workspace to project",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441"
    ],
    "start_at": "2027-03-01T00:00:00Z",
    "end_at": "2027-03-22T00:00:00Z",
    "state": "plan",
    "source_version": 2,
    "sync_status": "pending",
    "sync_event_id": "eca59e82-1ff5-479c-ae8e-6a12a503daea",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:25Z",
    "updated_at": "2026-12-27T12:51:25Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000081"
}

```

**S6.6 — Post-sync scope change on iteration B is rejected 400 INVALID_FIELD(field=scope) with no data/event/outbox mutation**

Request: `PATCH /api/collab/v1/iterations/1895252c-26be-4106-9246-1fa815258752`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "ee01cf2b-6bb6-4dcc-9df8-85c2545da6af",
    "If-Match": "2",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    }
  }
}

```

Response: HTTP 400

```json
{
  "code": "INVALID_FIELD",
  "message": "scope change is locked after sync",
  "field": "scope",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000085",
  "retryable": false
}

```

**S6.7 — Regular name edit after sync still succeeds (no scope passed); sync_status becomes pending and synced_at is preserved**

Request: `PATCH /api/collab/v1/iterations/1895252c-26be-4106-9246-1fa815258752`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "50a81c85-46a8-441b-b718-0a6b68b7c0fd",
    "If-Match": "2",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "name": "T05B Sprint B Renamed"
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "1895252c-26be-4106-9246-1fa815258752",
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333331"
    },
    "rev": 3,
    "name": "T05B Sprint B Renamed",
    "goal": "Moved from workspace to project",
    "requirement_ids": [
      "44444444-4444-4444-8444-444444444441"
    ],
    "start_at": "2027-03-01T00:00:00Z",
    "end_at": "2027-03-22T00:00:00Z",
    "state": "plan",
    "source_version": 3,
    "sync_status": "pending",
    "sync_event_id": "11429f58-b705-414b-a439-ce82955a70d7",
    "synced_at": "2026-12-27T12:51:25Z",
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:25Z",
    "updated_at": "2026-12-27T12:51:25Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000086"
}

```

**S7.1 — Admin creates workspace-scoped major release REL-1 with name**

Request: `POST /api/collab/v1/releases`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "a98a87ef-32f1-4a40-94fd-b001474d42de",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "number": "REL-1",
    "name": "Spring Major",
    "kind": "major",
    "main": "main",
    "target": "release/1.0",
    "content": []
  }
}

```

Response: HTTP 201

```json
{
  "data": {
    "id": "269982a9-f062-489a-894f-b72e86f9b925",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 1,
    "number": "REL-1",
    "name": "Spring Major",
    "kind": "major",
    "parent": null,
    "main": "main",
    "target": "release/1.0",
    "must_merge": false,
    "content": [],
    "state": "plan",
    "published_at": null,
    "closed_at": null,
    "source_version": 1,
    "sync_status": "pending",
    "sync_event_id": "82d89bd9-e618-4d44-ac4c-e257dffbdae3",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:25Z",
    "updated_at": "2026-12-27T12:51:25Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000087"
}

```

**S7.5 — Release PATCH parent=null is rejected 400 INVALID_FIELD(parent) and does not clear the stored parent**

Request: `PATCH /api/collab/v1/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "b8f244d9-1666-42a2-92b5-449e2475dbea",
    "If-Match": "1",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "parent": null
  }
}

```

Response: HTTP 400

```json
{
  "code": "INVALID_FIELD",
  "message": "parent must not be null",
  "field": "parent",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000091",
  "retryable": false
}

```

**S7.8 — Release PATCH replaces parent REL-1 -> REL-1B successfully**

Request: `PATCH /api/collab/v1/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "6252a564-1faa-466b-94a6-72ee0daa56da",
    "If-Match": "1",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "parent": "3b6f9db0-f2db-486e-92ab-12d44fb9b0f2"
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "2909d9cc-2c9a-4221-8fea-7db5e72b9d0b",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 2,
    "number": "REL-2",
    "name": "Patch One",
    "kind": "patch",
    "parent": "3b6f9db0-f2db-486e-92ab-12d44fb9b0f2",
    "main": "main",
    "target": "release/1.0.1",
    "must_merge": true,
    "content": [],
    "state": "plan",
    "published_at": null,
    "closed_at": null,
    "source_version": 2,
    "sync_status": "pending",
    "sync_event_id": "1d2c5c6f-f376-46f3-8fb0-ff8ff96b82d9",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:25Z",
    "updated_at": "2026-12-27T12:51:26Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000094"
}

```

**S7.9 — Release PATCH updates name while preserving parent**

Request: `PATCH /api/collab/v1/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "0e7dc04e-26e0-411c-94f7-171f212566d2",
    "If-Match": "2",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "name": "Patch One Updated"
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "2909d9cc-2c9a-4221-8fea-7db5e72b9d0b",
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    },
    "rev": 3,
    "number": "REL-2",
    "name": "Patch One Updated",
    "kind": "patch",
    "parent": "3b6f9db0-f2db-486e-92ab-12d44fb9b0f2",
    "main": "main",
    "target": "release/1.0.1",
    "must_merge": true,
    "content": [],
    "state": "plan",
    "published_at": null,
    "closed_at": null,
    "source_version": 3,
    "sync_status": "pending",
    "sync_event_id": "43746b81-c9f2-4bf9-b3bf-8606b95099e1",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:25Z",
    "updated_at": "2026-12-27T12:51:26Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000095"
}

```

**S8.2 — Admin moves REL-3 workspace -> project P_VIS before sync**

Request: `PATCH /api/collab/v1/releases/bcaffbf0-9913-4f44-b036-9ff4cb9136c4`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "c7b7622a-4025-4f2c-b9c0-d94e2b325ab6",
    "If-Match": "1",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333331"
    }
  }
}

```

Response: HTTP 200

```json
{
  "data": {
    "id": "bcaffbf0-9913-4f44-b036-9ff4cb9136c4",
    "scope": {
      "kind": "project",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222",
      "project_id": "33333333-3333-4333-8333-333333333331"
    },
    "rev": 2,
    "number": "REL-3",
    "name": "Project Scoped Major",
    "kind": "major",
    "parent": null,
    "main": "main",
    "target": "release/3.0",
    "must_merge": false,
    "content": [],
    "state": "plan",
    "published_at": null,
    "closed_at": null,
    "source_version": 2,
    "sync_status": "pending",
    "sync_event_id": "af145041-ce16-4238-b02f-63990fb1c4af",
    "synced_at": null,
    "source": "demand",
    "created_by": "bef1d441-59fb-42f9-bfb5-57044909b5da",
    "created_at": "2026-12-27T12:51:26Z",
    "updated_at": "2026-12-27T12:51:26Z"
  },
  "allowed_actions": [
    "update",
    "transition",
    "archive"
  ],
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000101"
}

```

**S8.6 — Post-sync scope change on REL-3 is rejected 400 INVALID_FIELD(scope) with no mutation**

Request: `PATCH /api/collab/v1/releases/bcaffbf0-9913-4f44-b036-9ff4cb9136c4`

```json
{
  "headers": {
    "X-Tenant-ID": "11111111-1111-4111-8111-111111111111",
    "Content-Type": "application/json",
    "Idempotency-Key": "508770f4-532f-4cda-a6fa-56bda8fc91c9",
    "If-Match": "2",
    "Authorization": "Bearer [REDACTED synthetic PAT for admin]"
  },
  "body": {
    "scope": {
      "kind": "workspace",
      "tenant_id": "11111111-1111-4111-8111-111111111111",
      "workspace_id": "22222222-2222-4222-8222-222222222222"
    }
  }
}

```

Response: HTTP 400

```json
{
  "code": "INVALID_FIELD",
  "message": "scope change is locked after sync",
  "field": "scope",
  "trace_id": "0d14014e5ce3/0KRRSYl0FD-000104",
  "retryable": false
}

```

## 7. Database before/after snapshots
Each snapshot covers the synthetic tenant across `collab.iteration`, `collab.iteration_requirement`, `collab.release`, `collab.release_content`, `collab.event`, `collab.outbox`, and `audit_event`. Full before/after JSON is in the redacted evidence artifact.

| Step | Operation | Observed DB change | Event IDs | Audit / outbox |
|---|---|---|---|---|
| S1.1 | Admin creates workspace-scoped iteration with goal and ordered requirement_ids [R1,R2] | Iteration A created (`rev=1`, workspace scope, `goal` set, requirements `[R1,R2]`); 1 event, 1 outbox row destination `execution`, 1 success audit. | `ef14a50e-fd5e-4180-ba37-5d147246df54` | outbox: `7a69aa1d-8915-4a88-9b1b-472516ab7174`; audit: `0320718c-c452-4016-960b-1c1c959fa699` iteration.create success |
| S1.2 | Idempotent replay of S1.1 with same Idempotency-Key returns stored response without a new write | Idempotent replay: zero row/event/outbox/audit delta. | — | outbox: —; audit: — |
| S1.3 | Duplicate requirement_ids are rejected with 400 INVALID_FIELD(requirement_ids) | Rejected duplicate: zero data/event/outbox/audit delta. | — | outbox: —; audit: — |
| S1.5 | Archived requirement R3 is rejected with 422 INVALID_EDGE and rolls back | Archived ref rejected: zero data/event/outbox delta after rollback. | — | outbox: —; audit: — |
| S2.5 | Member replacement of A requirement_ids is denied because stored R2 is not readable | Member PATCH request contained only R1 (from the filtered reads) while the stored association set still included hidden R2; replacement denied with `403 DENIED`, stored iteration/requirements unchanged; denied audit `requirement.read` `NOT_FOUND`. | — | outbox: —; audit: `3b0a145f-b91b-4dd5-811c-673ba70fb41b` requirement.read denied `NOT_FOUND` |
| S3.1 | Admin creates a tenant-scoped iteration without goal or requirement_ids (defaults) | Tenant-scoped iteration created with defaults (`goal=""`, `requirement_ids=[]`); 1 event + 1 outbox. | `327f51ef-8f78-4834-a475-a1897f64cc5e` | outbox: `526a6051-a565-43b0-bc5d-0386dc06ac06`; audit: `7b1bec31-8a83-42d1-99c4-971c382c51d8` iteration.create success |
| S3.4 | Admin replaces A requirement_ids with ordered whole set [R4,R1] | A `requirement_ids` rows replaced with ordered `[R4,R1]`, `rev=2`; 1 event + 1 outbox. | `4dd76d4f-6e64-490c-948c-d207a72c13f7` | outbox: `beb606fc-602f-4e7b-b959-bf3c97e9181f`; audit: `7a7477c6-43d3-4896-acb1-ec85dc24a52d` iteration.update success |
| S3.5 | Admin clears A requirement_ids with explicit [] | A requirements cleared (`[]`), `rev=3`; 1 event + 1 outbox. | `e03739bf-baec-4fb8-8884-46af3fbf9804` | outbox: `984e5470-cba5-46e2-b119-4ee9f58bb382`; audit: `e5b767c8-ece2-4210-9ed3-560b2033cc8a` iteration.update success |
| S3.6 | Admin restores A requirement_ids to [R4,R1] and updates goal | A requirements restored to `[R4,R1]` and goal updated, `rev=4`; 1 event + 1 outbox. | `d9ed150a-a4ce-468e-af86-8dc9545d4332` | outbox: `8d84ba4f-0fb3-414f-8e9a-e33c5310793c`; audit: `ac05f961-975b-4cc1-bb19-3efb2ce1d69a` iteration.update success |
| S4.1 | Member create iteration is denied (no iteration.create permission) | Member create denied: zero iteration/event delta; denied audit `iteration.create` `DENIED`. | — | outbox: —; audit: `86f46cf9-bb7a-4e03-95c7-0fdf3d82b230` iteration.create denied `DENIED` |
| S4.4 | Admin creates workspace-scoped iteration B with requirement R1 | Iteration B created, workspace scope, `rev=1`; 1 event + 1 outbox. | `857d0eac-f5b0-4a0a-8af9-540deaab975f` | outbox: `3d7a4c3d-5860-46c3-bd9d-cf05c94c940a`; audit: `f91ed14f-e74c-4af5-be04-b90a9b1f96bc` iteration.create success |
| S5.1 | Admin transitions iteration A plan -> in_progress with If-Match rev 4 | A transitioned `plan -> in_progress`, `rev=5`; 1 event + 1 outbox. | `dd959573-db90-4647-a3ba-371c8a0c3553` | outbox: `5ce8e681-8a41-4e5b-820d-bcc6a4ec5661`; audit: `970c6249-f2fa-4877-af9a-eac317b9697a` iteration.update success |
| S6.1 | Admin moves iteration B from workspace scope to visible project P_VIS before sync | B scope rewritten to project P_VIS, `rev=2`, association rows scope rewritten; 3 scope-change audits + 1 event + 1 outbox. | `eca59e82-1ff5-479c-ae8e-6a12a503daea` | outbox: `23396061-5dcb-46c9-abb5-f8fd267207a0`; audit: `d26ec8fd-fd88-4d2a-98d8-2f2a8156fa86` iteration.scope_change success; `f3ca8f09-0200-4d8a-b8b1-2f594205f942` iteration.scope_change success; `117e476a-363a-4b3a-ad9d-2a20aa275731` iteration.scope_change success |
| S6.4 | DB boundary simulation: mark iteration B synced (T-05a has no sync executor; no execution-side sync run) | **DB boundary simulation**: `synced_at` set and `sync_status=success` on iteration B (`rev=2`); no event/outbox/audit change. Not an execution-side sync run. | — | outbox: —; audit: — |
| S6.6 | Post-sync scope change on iteration B is rejected 400 INVALID_FIELD(field=scope) with no data/event/outbox mutation | Post-sync scope rejection: zero iteration/event/outbox delta; denied audit `iteration.scope_change` with `locked=true, synced=true`. | — | outbox: —; audit: `6da66c01-97b4-4516-b9ae-bf15c46c39e7` iteration.scope_change denied `INVALID_FIELD` |
| S6.7 | Regular name edit after sync still succeeds (no scope passed); sync_status becomes pending and synced_at is preserved | Name edit after sync: `rev=3`, `sync_status=pending`, `synced_at` preserved; 1 event + 1 outbox. | `11429f58-b705-414b-a439-ce82955a70d7` | outbox: `2cc0b747-7d9b-4f41-9970-30c7c864c5ed`; audit: `be7446d4-c44a-43f3-a20b-3a5684f51183` iteration.update success |
| S7.1 | Admin creates workspace-scoped major release REL-1 with name | Release REL-1 created (`rev=1`, workspace, major, name `Spring Major`); 1 event + 1 outbox. | `82d89bd9-e618-4d44-ac4c-e257dffbdae3` | outbox: `2a380c7a-f693-4be4-b4d9-933ddacbe053`; audit: `85117725-5996-419f-86aa-8660286f101a` release.create success |
| S7.5 | Release PATCH parent=null is rejected 400 INVALID_FIELD(parent) and does not clear the stored parent | `parent=null` rejection: zero release/event/outbox/audit delta; stored parent unchanged. | — | outbox: —; audit: — |
| S7.8 | Release PATCH replaces parent REL-1 -> REL-1B successfully | REL-2 parent replaced REL-1 -> REL-1B (`rev=2`); 1 event + 1 outbox. | `1d2c5c6f-f376-46f3-8fb0-ff8ff96b82d9` | outbox: `16ffd62c-a0ff-4a5a-a040-91ade0cb8c28`; audit: `3accacd8-ceb6-4df9-ab8c-142d5558192a` release.update success |
| S7.9 | Release PATCH updates name while preserving parent | REL-2 name updated to `Patch One Updated` (`rev=3`), parent preserved; 1 event + 1 outbox. | `43746b81-c9f2-4bf9-b3bf-8606b95099e1` | outbox: `b5ac3c69-61aa-4908-b88e-63c1fb8a3ee8`; audit: `7673b218-22e5-476d-b28d-99e1ed2d6861` release.update success |
| S8.1 | Admin creates major release REL-3 in workspace scope | Release REL-3 created (`rev=1`, workspace, major, name `Project Scoped Major`); 1 event + 1 outbox. | `a7f8f57d-650f-4889-9df5-842d28245f77` | outbox: `1e168d56-235b-42bb-979d-e84079fdb7ea`; audit: `3b4dd2f6-b376-4891-9395-08045a20df11` release.create success |
| S8.2 | Admin moves REL-3 workspace -> project P_VIS before sync | REL-3 scope rewritten to project P_VIS (`rev=2`); 3 scope-change audits + 1 event + 1 outbox. | `af145041-ce16-4238-b02f-63990fb1c4af` | outbox: `75cfbe4e-6741-4d72-8a16-e7e9c8f7ce66`; audit: `535ab49c-cf97-41ca-bff3-975f4a496933` release.scope_change success; `a5c40a92-196f-4814-af30-98e6efdb95ae` release.scope_change success; `1d4a723d-b30c-4455-924f-e7bf04980cb5` release.scope_change success |
| S8.5 | DB boundary simulation: mark release REL-3 synced (no execution-side sync run) | **DB boundary simulation**: `synced_at` set and `sync_status=success` on REL-3 (`rev=2`); no event/outbox/audit change. Not an execution-side sync run. | — | outbox: —; audit: — |
| S8.6 | Post-sync scope change on REL-3 is rejected 400 INVALID_FIELD(scope) with no mutation | Post-sync scope rejection: zero release/event/outbox delta; denied audit `release.scope_change` with `locked=true, synced=true`. | — | outbox: —; audit: `799e3498-3103-46a5-9480-2c27f818311d` release.scope_change denied `INVALID_FIELD` |

Final synthetic snapshot counts: 3 iterations, 3 iteration-requirement rows, 4 releases, 17 events, 17 outbox rows (destination `execution`, status `pending`), 28 audit rows.

## 8. UI screenshots
Screenshots were captured from the local web build against the integration backend using the synthetic admin identity and synthetic tenant/workspace data. Each image was inspected for synthetic-only data before delivery; bearer values are not shown in any screenshot. Files are attached to I74-252.

| File | Route / state | What it shows |
|---|---|---|
| `01-iteration-list.png` | `/t05b-lab/collab/iterations` workspace scope | Iteration list with goal, related requirement count, state, period, revision and explicit scope selector. |
| `02-iteration-create-filled.png` | `/t05b-lab/collab/iterations/new` workspace scope | Create form with explicit scope, goal, ordered requirement IDs `[R4,R1]`, start time, permission/create hint. |
| `03-iteration-detail.png` | iteration A detail | Overview with goal, ordered requirement IDs, state/scope/source/revision/sync fields. |
| `04-iteration-detail-locked-after-sync.png` | iteration B detail (after DB-boundary sync simulation) | Locked scope selector and message `Scope is locked after sync and can no longer be changed.`; normal fields and requirements remain editable. |
| `05-release-list.png` | `/t05b-lab/collab/releases` workspace scope | Release list with name, kind, state, parent version, target branch. |
| `06-release-create-filled.png` | `/t05b-lab/collab/releases/new` workspace scope | Create form with name, kind, parent rules hint, branches, and content references. |
| `07-release-detail-parent-name.png` | release REL-2 detail/edit | Release name `Patch One Updated`, parent version, kind, target branch, and edit hints. |

## 9. Frontend verification

- `pnpm --filter @multica/core exec vitest run collab`: 5 files, 56 tests passed.
- `pnpm --filter @multica/views exec vitest run collab tenant locales/parity.test.ts locales/copy-hygiene.test.ts`: 9 files, 550 tests passed (includes the internal QA remediation tests for parent picker scope, hidden/unresolved references, allowed_actions gating, duplicate hint removal, and direct tenant console context sync).
- `pnpm --filter @multica/core typecheck` and `pnpm --filter @multica/views typecheck`: passed.
- Targeted ESLint on the changed core and views source/test files: passed.
- These unit/contract tests cover field validation, whole-set replacement and `[]` clearing, invisible-reference filtering hints, release parent rules, post-sync lock UI, and error mapping (`errors.scope_locked`, `errors.parent_invalid`). Contract simulation tests are separate from this real HTTP integration run and are not counted as integration passes.
- Pre-existing unrelated repo check issues remain outside this change: `pnpm check:ui-reduced-motion` (`packages/views/tenant/shared.tsx:171`), `pnpm check:ui-radii` (`agent-governance-panel.tsx:147`, `project-members-access.tsx:223`), and desktop typecheck errors (`cli-bootstrap.ts:125`, `updater.ts:256`, `diagnostic-route-reporter.tsx:96`).

## 10. Limitations, risks, and follow-ups
1. **Requirement table ownership gap**: T-05a migrations do not create `collab.requirement`; the table is owned by T-01. This integration database used the fixture DDL from T-05a `internal/collabv1/planning_pg_integration_test.go` (`ensurePlanningRequirementFixture`) and seeded synthetic rows R1-R4. A full stack deployment must apply the T-01 migration before relying on requirement reads/writes. No T-05a code was modified.
2. **No execution-side sync executor in T-05a**: sync state changes were simulated at the DB boundary (`UPDATE ... SET synced_at = now(), sync_status = 'success'` on synthetic rows), matching the T-05a PostgreSQL integration test approach. Execution-side sync events, projection updates, and merge-back are not verified by this record.
3. **Scope lock enforcement**: verified for iteration and release PATCH with raw `scope` after `synced_at` is set; normal edits after sync remain allowed and reset `sync_status` to `pending` while preserving `synced_at`.
4. **Release create content field**: T-05a requires the raw `content` field on create; frontend always sends it (empty array when no references). Any other client must follow the same requirement.
5. **Not covered**: real execution-side sync, pagination beyond the small synthetic data set (cursor is empty), concurrent writes beyond idempotency replay, and actual role-management UI flows beyond seeded permissions.

## 11. Cleanup and reproducibility

- All runtime artifacts (isolated PostgreSQL container, backend process, local web server, and synthetic credential files) are stopped and removed after evidence capture; no production resources were touched.
- Evidence was produced by a Node script using built-in `fetch` against `/api/collab/v1`, with a PostgreSQL JSON snapshot query against the isolated database. The script is not committed because it is task-specific test harness tooling; the redacted JSON evidence, assertions, trace IDs, event IDs, and screenshots are attached to I74-252.
- To reproduce: start an isolated PostgreSQL 16 database, apply T-05a migrations plus the requirement fixture DDL, run the T-05a backend with synthetic identities, seed synthetic tenant/workspace/projects/requirements, then execute the scenario script and capture UI screenshots with the synthetic tenant and PATs.

## 12. Internal QA remediation round (2026-12-27)

Internal QA returned the first T-05b delivery (not a user acceptance result) with findings QA-01 through QA-07. The frontend-only fixes are on branch `agent/mini/9d7ba1c8cf40`; no T-05a backend files were modified.

| Finding | Change | Verification |
|---|---|---|
| QA-01 (P1) parent picker scope | `releaseParentOptionsOptions(tenantId, scope)` now queries releases in the exact scope of the release create form or edit target (`scope_kind` plus matching ids), uses a scope-qualified cache key, and keeps the query disabled until the scope is valid. Parent lists are invalidated after release create/update/transition. The edit picker excludes the release itself. Release list, detail overview, and edit picker render `number — name` (or number when unnamed) and never fall back to a raw parent UUID. Changing create scope clears a stale parent selection. | `packages/core/collab/queries.ts`; `packages/views/collab/components/release-parent.ts`; collab page tests assert workspace and deep-linked project parent requests, self exclusion, label text, invalidation after update, and no raw UUID. |
| QA-02 (P3) report counts and S2.5 summary | Corrected this record to 62 step records (60 HTTP + 2 DB-boundary simulations) and 216/216 assertions; S2.5 now distinguishes the R1-only PATCH request from the stored set containing hidden R2. | This document, Section 1, Section 5, Section 7. |
| QA-03 (P3) hidden references | Release list/detail and iteration detail no longer show ambiguous "No parent" or "No content references" for filtered data. Copy now says no readable references, patch/temp null parent is presented as hidden/unavailable (major can still show none), an unlisted existing parent is shown as unresolved instead of a UUID, and filter hints appear on release content and iteration overview requirement fields. | Locale keys updated across all 9 locale files; collab page tests cover hidden parent/content, unresolved parent, readable-empty wording, and filter hints. Contract limitation: the API does not expose hidden-count metadata, so an empty returned collection is rendered with neutral "No readable..." wording. |
| QA-04 (P3) allowed_actions | Release and iteration detail hide edit and transition surfaces when the corresponding action is absent from `allowed_actions`. | Collab page tests cover `allowed_actions: []`, `["update"]`, and `["transition"]`. Limitations: list envelopes and create pages carry no object-level `allowed_actions`, so list create entries cannot be gated; T-05a currently returns the static action list `["update","transition","archive"]` for non-archived objects (seen on member detail at S2.2), so client gating is best-effort until the backend emits per-caller actions. |
| QA-05 (P3) duplicate post-sync hint | When scope is locked, `ScopeSelector` renders the lock/scope-change hint and the edit form no longer renders a second copy; unlocked forms keep one hint. | Collab page tests assert the scope hint appears once in locked and unlocked detail forms. |
| QA-06 (P3) direct tenant console URL | `TenantConsoleShell` syncs the route `tenantId` into the tenant context store (which also sets the API client `X-Tenant-ID`) when the user is a member, and holds nested content until the active tenant matches the route. Unknown tenants do not overwrite the existing context. | New `packages/views/collab/tenant-collab-route.test.tsx` and extended `packages/views/tenant/tenant-console.test.tsx` cover direct-route sync and unknown-tenant behavior. |
| QA-07 (P3, tracked) | Existing English placeholder locale files remain tracked as known debt; only the new and corrected collab keys were added consistently across all 9 locales. | Locale parity and copy-hygiene tests pass. |

Cross-scope parent policy remains limited by the T-05a list contract, which filters releases by exact scope; the picker therefore offers parents from the same exact scope as the release being created or edited. Hidden reference, restriction, and sync simulations noted in Section 10 remain unchanged.

## Appendix A. Per-step identifiers and assertions
All rows below passed all recorded assertions. API paths are relative to `/api/collab/v1`.

| Step | Request | Status | Trace ID | Event ID(s) | Outbox ID(s) | Audit ID(s) |
|---|---|---|---|---|---|---|
| S0.1 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000052` | — | — | — |
| S0.2 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000053` | — | — | — |
| S0.3 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000054` | — | — | — |
| S0.4 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000055` | — | — | — |
| S1.1 | POST `/iterations` | 201 | `0d14014e5ce3/0KRRSYl0FD-000056` | ef14a50e-fd5e-4180-ba37-5d147246df54 | 7a69aa1d-8915-4a88-9b1b-472516ab7174 | 0320718c-c452-4016-960b-1c1c959fa699 (iteration.create, success) |
| S1.2 | POST `/iterations` | 201 | `0d14014e5ce3/0KRRSYl0FD-000056` | — | — | — |
| S1.3 | POST `/iterations` | 400 | `0d14014e5ce3/0KRRSYl0FD-000058` | — | — | — |
| S1.4 | POST `/iterations` | 400 | `0d14014e5ce3/0KRRSYl0FD-000059` | — | — | — |
| S1.5 | POST `/iterations` | 422 | `0d14014e5ce3/0KRRSYl0FD-000060` | — | — | — |
| S1.6 | POST `/iterations` | 400 | `0d14014e5ce3/0KRRSYl0FD-000061` | — | — | — |
| S2.1 | GET `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 200 | `0d14014e5ce3/0KRRSYl0FD-000062` | — | — | — |
| S2.2 | GET `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 200 | `0d14014e5ce3/0KRRSYl0FD-000063` | — | — | — |
| S2.3 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000064` | — | — | — |
| S2.4 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000065` | — | — | — |
| S2.5 | PATCH `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 403 | `0d14014e5ce3/0KRRSYl0FD-000066` | — | — | 3b0a145f-b91b-4dd5-811c-673ba70fb41b (requirement.read, denied, NOT_FOUND) |
| S2.6 | GET `/iterations` | 403 | `0d14014e5ce3/0KRRSYl0FD-000067` | — | — | — |
| S2.7 | GET `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 403 | `0d14014e5ce3/0KRRSYl0FD-000068` | — | — | — |
| S3.1 | POST `/iterations` | 201 | `0d14014e5ce3/0KRRSYl0FD-000069` | 327f51ef-8f78-4834-a475-a1897f64cc5e | 526a6051-a565-43b0-bc5d-0386dc06ac06 | 7b1bec31-8a83-42d1-99c4-971c382c51d8 (iteration.create, success) |
| S3.2 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000070` | — | — | — |
| S3.3 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000071` | — | — | — |
| S3.4 | PATCH `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 200 | `0d14014e5ce3/0KRRSYl0FD-000072` | 4dd76d4f-6e64-490c-948c-d207a72c13f7 | beb606fc-602f-4e7b-b959-bf3c97e9181f | 7a7477c6-43d3-4896-acb1-ec85dc24a52d (iteration.update, success) |
| S3.5 | PATCH `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 200 | `0d14014e5ce3/0KRRSYl0FD-000073` | e03739bf-baec-4fb8-8884-46af3fbf9804 | 984e5470-cba5-46e2-b119-4ee9f58bb382 | e5b767c8-ece2-4210-9ed3-560b2033cc8a (iteration.update, success) |
| S3.6 | PATCH `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978` | 200 | `0d14014e5ce3/0KRRSYl0FD-000074` | d9ed150a-a4ce-468e-af86-8dc9545d4332 | 8d84ba4f-0fb3-414f-8e9a-e33c5310793c | ac05f961-975b-4cc1-bb19-3efb2ce1d69a (iteration.update, success) |
| S4.1 | POST `/iterations` | 403 | `0d14014e5ce3/0KRRSYl0FD-000075` | — | — | 86f46cf9-bb7a-4e03-95c7-0fdf3d82b230 (iteration.create, denied, DENIED) |
| S4.2 | POST `/releases` | 403 | `0d14014e5ce3/0KRRSYl0FD-000076` | — | — | f9143106-f07f-4482-8fae-d9cbe2d37b64 (release.create, denied, DENIED) |
| S4.3 | POST `/iterations` | 403 | `0d14014e5ce3/0KRRSYl0FD-000077` | — | — | — |
| S4.4 | POST `/iterations` | 201 | `0d14014e5ce3/0KRRSYl0FD-000078` | 857d0eac-f5b0-4a0a-8af9-540deaab975f | 3d7a4c3d-5860-46c3-bd9d-cf05c94c940a | f91ed14f-e74c-4af5-be04-b90a9b1f96bc (iteration.create, success) |
| S5.1 | POST `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978/transition` | 200 | `0d14014e5ce3/0KRRSYl0FD-000079` | dd959573-db90-4647-a3ba-371c8a0c3553 | 5ce8e681-8a41-4e5b-820d-bcc6a4ec5661 | 970c6249-f2fa-4877-af9a-eac317b9697a (iteration.update, success) |
| S5.2 | POST `/iterations/4b4c04a9-72f9-40b4-b6c4-3217f7aa1978/transition` | 422 | `0d14014e5ce3/0KRRSYl0FD-000080` | — | — | — |
| S6.1 | PATCH `/iterations/1895252c-26be-4106-9246-1fa815258752` | 200 | `0d14014e5ce3/0KRRSYl0FD-000081` | eca59e82-1ff5-479c-ae8e-6a12a503daea | 23396061-5dcb-46c9-abb5-f8fd267207a0 | d26ec8fd-fd88-4d2a-98d8-2f2a8156fa86 (iteration.scope_change, success); f3ca8f09-0200-4d8a-b8b1-2f594205f942 (iteration.scope_change, success); 117e476a-363a-4b3a-ad9d-2a20aa275731 (iteration.scope_change, success) |
| S6.2 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000082` | — | — | — |
| S6.3 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000083` | — | — | — |
| S6.4 | SIM `DB boundary sync simulation` | — | `—` | — | — | — |
| S6.5 | GET `/iterations/1895252c-26be-4106-9246-1fa815258752` | 200 | `0d14014e5ce3/0KRRSYl0FD-000084` | — | — | — |
| S6.6 | PATCH `/iterations/1895252c-26be-4106-9246-1fa815258752` | 400 | `0d14014e5ce3/0KRRSYl0FD-000085` | — | — | 6da66c01-97b4-4516-b9ae-bf15c46c39e7 (iteration.scope_change, denied, INVALID_FIELD) |
| S6.7 | PATCH `/iterations/1895252c-26be-4106-9246-1fa815258752` | 200 | `0d14014e5ce3/0KRRSYl0FD-000086` | 11429f58-b705-414b-a439-ce82955a70d7 | 2cc0b747-7d9b-4f41-9970-30c7c864c5ed | be7446d4-c44a-43f3-a20b-3a5684f51183 (iteration.update, success) |
| S7.1 | POST `/releases` | 201 | `0d14014e5ce3/0KRRSYl0FD-000087` | 82d89bd9-e618-4d44-ac4c-e257dffbdae3 | 2a380c7a-f693-4be4-b4d9-933ddacbe053 | 85117725-5996-419f-86aa-8660286f101a (release.create, success) |
| S7.2 | POST `/releases` | 400 | `0d14014e5ce3/0KRRSYl0FD-000088` | — | — | — |
| S7.3 | POST `/releases` | 400 | `0d14014e5ce3/0KRRSYl0FD-000089` | — | — | — |
| S7.4 | POST `/releases` | 201 | `0d14014e5ce3/0KRRSYl0FD-000090` | c2471828-86ff-493a-9c7e-e7b5e198d1c4 | b93651ca-8bda-4744-b53f-ee1824e2f203 | 03b03371-b890-4378-b374-9792e19cdcf9 (release.create, success) |
| S7.5 | PATCH `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 400 | `0d14014e5ce3/0KRRSYl0FD-000091` | — | — | — |
| S7.6 | PATCH `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 400 | `0d14014e5ce3/0KRRSYl0FD-000092` | — | — | — |
| S7.7 | POST `/releases` | 201 | `0d14014e5ce3/0KRRSYl0FD-000093` | 86cd31ba-a7a0-4a52-b71d-9e61bfe7969c | 924ca228-e201-4773-aea1-e67d53db2a8b | 362b6719-9ca4-419b-ade3-d70724b9a96a (release.create, success) |
| S7.8 | PATCH `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 200 | `0d14014e5ce3/0KRRSYl0FD-000094` | 1d2c5c6f-f376-46f3-8fb0-ff8ff96b82d9 | 16ffd62c-a0ff-4a5a-a040-91ade0cb8c28 | 3accacd8-ceb6-4df9-ab8c-142d5558192a (release.update, success) |
| S7.9 | PATCH `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 200 | `0d14014e5ce3/0KRRSYl0FD-000095` | 43746b81-c9f2-4bf9-b3bf-8606b95099e1 | b5ac3c69-61aa-4908-b88e-63c1fb8a3ee8 | 7673b218-22e5-476d-b28d-99e1ed2d6861 (release.update, success) |
| S7.10 | GET `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 200 | `0d14014e5ce3/0KRRSYl0FD-000096` | — | — | — |
| S7.11 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000097` | — | — | — |
| S7.12 | POST `/releases/269982a9-f062-489a-894f-b72e86f9b925/transition` | 200 | `0d14014e5ce3/0KRRSYl0FD-000098` | 9be03bcc-5d2c-431d-ae5a-8f463fab237a | fdc8deeb-8250-43b0-b82a-e29dbe9395b6 | c199a46e-2a17-4f0e-9bc4-4c857131395e (release.update, success) |
| S7.13 | GET `/releases/2909d9cc-2c9a-4221-8fea-7db5e72b9d0b` | 200 | `0d14014e5ce3/0KRRSYl0FD-000099` | — | — | — |
| S8.1 | POST `/releases` | 201 | `0d14014e5ce3/0KRRSYl0FD-000100` | a7f8f57d-650f-4889-9df5-842d28245f77 | 1e168d56-235b-42bb-979d-e84079fdb7ea | 3b4dd2f6-b376-4891-9395-08045a20df11 (release.create, success) |
| S8.2 | PATCH `/releases/bcaffbf0-9913-4f44-b036-9ff4cb9136c4` | 200 | `0d14014e5ce3/0KRRSYl0FD-000101` | af145041-ce16-4238-b02f-63990fb1c4af | 75cfbe4e-6741-4d72-8a16-e7e9c8f7ce66 | 535ab49c-cf97-41ca-bff3-975f4a496933 (release.scope_change, success); a5c40a92-196f-4814-af30-98e6efdb95ae (release.scope_change, success); 1d4a723d-b30c-4455-924f-e7bf04980cb5 (release.scope_change, success) |
| S8.3 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000102` | — | — | — |
| S8.4 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000103` | — | — | — |
| S8.5 | SIM `DB boundary sync simulation` | — | `—` | — | — | — |
| S8.6 | PATCH `/releases/bcaffbf0-9913-4f44-b036-9ff4cb9136c4` | 400 | `0d14014e5ce3/0KRRSYl0FD-000104` | — | — | 799e3498-3103-46a5-9480-2c27f818311d (release.scope_change, denied, INVALID_FIELD) |
| S9.1 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000105` | — | — | — |
| S9.2 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000106` | — | — | — |
| S9.3 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000107` | — | — | — |
| S9.4 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000108` | — | — | — |
| S9.5 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000109` | — | — | — |
| S9.6 | GET `/iterations` | 200 | `0d14014e5ce3/0KRRSYl0FD-000110` | — | — | — |
| S9.7 | GET `/releases` | 200 | `0d14014e5ce3/0KRRSYl0FD-000111` | — | — | — |

## Appendix B. Final synthetic snapshot

| Entity | Count |
|---|---|
| Iterations | 3 |
| Iteration requirement rows | 3 |
| Releases | 4 |
| Collab events | 17 |
| Outbox rows | 17 |
| Audit events | 28 |
