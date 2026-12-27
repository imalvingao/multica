# Collab v1 Story Slice (T-09b) Integration Record

- Task: I74-260 (T-09b, frontend story list/detail, evidence display, contract mock, real integration).
- Execution basis: REQ-MUL-002 v1.0 (platform history 3), ARCH-MUL-002 v1.0 (platform history 2), and `docs/collab-v1-contract.md` v0.1.1 from T-09a commit `79b3a094b` (merged locally into this task branch by merge commit `929f0ebda`).
- Execution date: 2026-12-27 (UTC). Report updated: 2026-12-28.
- Environment: isolated local worktree with Docker PostgreSQL 16 (`collab_t09b_test`) and a Go server built from T-09a, plus the Next.js web app proxying `/api` to the isolated server. Synthetic user, workspace, issues, run, and pull-request fixtures only; no production database, no real credentials, no live GitHub or agent runtime.

## Implemented pages

- `/collab` and `/collab/stories` (web app and desktop route): story list with type/owner/state filters, cursor pagination, create dialog gated by list load with server-authoritative create denial surfaced in the dialog, and story links.
- `/collab/stories/:id` (web app and desktop route): story detail with type/state/owner/followers/epic/state linkage/progress, iteration/release, requirement/baseline/solution references (including stale marker), acceptance criteria, custom fields, main issue / sub-issues / runs / dispatch / evidence / missing evidence / trace navigation, edit/link/dispatch/archive flows, and conflict/permission error handling.
- Shared modules: `packages/core/collab/*` (lenient schemas, API client, TanStack Query options/mutations, contract mock server), `packages/views/collab/*` (pages, form, shared badges/error text), 9-locale `collab` namespace and `layout.nav.collab`.
- Ownership cells and detail owner/follower values truncate long UUIDs instead of overlapping adjacent columns (found during real browser verification and fixed).

## Contract mock

- Implementation: `packages/core/collab/mock.ts` (`createCollabMockServer`).
- Mirrors contract v0.1.1: flat story fields; detail envelope `{data, allowed_actions, trace_id}` with verb `allowed_actions`; list envelope `{items, next_cursor, trace_id}` with `next_cursor: ""` and no detail-only fields or permission metadata; strict create/PATCH decoding with `epic` on create; wire `owner`/`assignee` as `{type, id}` and flat response `owner_type`/`owner_id`; cursor bound to filters/scope (`INVALID_FIELD field=cursor`); `Idempotency-Key` required/replayed and `KEY_REUSED`; `If-Match` and `REV_CONFLICT`; `401 UNAUTHENTICATED`; `403 DENIED`; `404 NOT_FOUND`; `422 INVALID_EDGE` including `evidence.issue` must already be linked; archive returning a 200 detail envelope with `archived_at` and `allowed_actions: []`; link/dispatch mutations and request logging.
- Simulated scope: in-memory stories only (no PostgreSQL, no identity provider, no handover/gate/acceptance/event/audit slices). The contract mock is **not** counted as real integration.

## Contract alignment and deviations

The first T-09b delivery used v0.1 field assumptions. Those were reconciled against the final v0.1.1 contract and then verified against the running T-09a server:

| Area | v0.1 assumption | v0.1.1 contract and real server | Frontend adaptation / verification |
| --- | --- | --- | --- |
| Story shape | Nested `links{issue,sub_issues,iteration,release}`, `runs[]`, `check_records[]`, label/option fields | Flat story fields; detail adds `dispatch`, optional `archived_at`, `links[]`, `evidence[]`, `missing_evidence[]`, `trace`; list omits detail-only fields; no `check_records` | Schemas and pages read the flat shape and render links/evidence/trace sections; list strips detail-only fields in the mock; verified by live list/detail |
| Create/PATCH body | `epic_id`, nested receiver | `epic` on create (immutable); `epic_id`/`epic` both in responses; wire `owner`/`assignee` are `{type, id}`; optional `state_linkage`, `progress`, `followers`; strict unknown-field rejection | `wireCreate` sends `epic` and `wireReceiver`; `wirePatch` sends mutable subset; live UI create/PATCH returned 201/200 |
| List filters | `owner_kind` + `owner_id` | `epic`/`epic_id`, `requirement_id`, `baseline_id`, single `owner` UUID, `type`, `state`, `solution_ref`, issue/iteration/release/run/pr filters, `include_archived`; no `owner_kind`/`owner_id` | Filter UI and query builder use single `owner` UUID and the contract filter set; mock rejects malformed/unknown filters |
| Permissions | `allowed_actions` on list and detail; UI pre-disabled create | List exposes no permission metadata; create permission is server-authoritative (`403 DENIED`); detail `allowed_actions` are verbs (`update`, `archive`, `dispatch`), archived stories return `[]` | New story is enabled once the list loads and relies on the dialog's server error; edit/link/dispatch/archive gating uses detail verb actions; covered by mock tests |
| Archive | `DELETE` expected 204 | Real `DELETE /stories/{id}` returns HTTP 200 detail envelope with `archived_at` and `allowed_actions: []`; archived rows are excluded from default list | API client accepts both 200 envelope and empty 204; live UI archive returned 200 and removed the story from the active list |
| Link + evidence | One link call may include evidence with a new issue | `evidence.issue` must already be linked to the story, otherwise `422 INVALID_EDGE` field `evidence.issue`; evidence dedupe tuple; link bumps story `rev` by one | UI work-link dialog edits issue/iteration/release only; evidence API path verified by separate real call after issue link; mock enforces the same edge rule |
| Dispatch | `assignee` and `stage` required; generate issue assumed | `generate_issue: true` is rejected `400 INVALID_FIELD` in association-only mode; dispatch returns detail with `dispatch` and links; `rev` increments | UI dispatch dialog supports association-only assignee/stage/issue/sub-issue fields; live UI dispatch returned 200 and rendered stage/assignee |
| Trace fields | `trace.iteration`/`trace.release` described only as nullable | Real server returns scalar UUID strings (or null) for `trace.iteration`/`trace.release`; arrays are UUID strings | Lenient `StoryTraceSchema` accepts nullable strings; live detail rendered requirement title, baseline, solution refs, issues, runs, PRs, evidence IDs |
| Status codes / trace | Unspecified | Create 201; GET/PATCH/link/dispatch/DELETE 200; `X-Trace-ID` matches `trace_id`; writes require `Idempotency-Key` and resource writes require `If-Match` | API client sends both headers; captured trace IDs below |
| Primary issue default (second-round review P2 T-09-C02@09b-M/J) | Detail fell back to the first `kind=issue` link when no link had `primary: true`, showing it as main issue and pre-filling it as the dispatch main issue | Only an explicit `primary: true` issue link is the main issue; with no primary, the main issue and dispatch main-issue default stay empty, while all non-primary issue links remain preserved and jumpable | `story-detail-page.tsx` uses only an explicit primary; contract and page tests cover non-primary preservation, empty dispatch defaults, and unique primary promotion; real API and browser re-verified below; fixed in code commit `8d3d4e896` |
| Archived story lifecycle (second-round review P2 T-09-C01@09b-M) | Mock tracked archived stories in a separate in-memory set, did not increment `rev` on archive, and treated archived detail and a second archive as 404 | Real server archive returns HTTP 200 envelope with `rev+1`, `archived_at`, `allowed_actions: []`; same-key replay returns the cached response without incrementing `rev`; default list hides archived stories while `include_archived=true` and detail GET remain readable (200); new-key PATCH/links/dispatch/archive on an archived story return 422 `INVALID_EDGE`; stale `If-Match` on an active story returns 409 `REV_CONFLICT` | `mock.ts` now derives archived state solely from `story.archived_at`, increments `rev` on archive, preserves the archive envelope and replay semantics, and mirrors the 422/409 branches; contract tests and live API re-verification below; fixed in code commit `8d3d4e896` |

Review notes for the system architect (implemented compatibly, no blocking divergence found):

- `DELETE /stories/{id}` returns a 200 detail envelope instead of 204; the client accepts both and the mock mirrors the 200 envelope.
- `GET /stories` carries no permission metadata, so the UI cannot pre-disable create for callers lacking `story.create`; the server-authoritative denial is displayed in the create dialog.
- Story writes did not produce `collab.event` rows in this T-09a build; the only collab events observed were the baseline confirmation, iteration change, and release change listed below. If story-level audit events are expected, the architect should confirm the intended event contract; T-09b UI display does not depend on them.

## Automated verification executed

- `pnpm --filter @multica/core exec vitest run collab/collab.contract.test.ts paths/route-icons.test.ts paths/spaces.test.ts --reporter=dot` — 3 files, 43 tests passed (contract mock/API suite: 21 tests).
- `pnpm --filter @multica/views exec vitest run collab/collab-pages.test.tsx locales/parity.test.ts locales/copy-hygiene.test.ts --reporter=dot` — 3 files, 502 tests passed (page integration suite: 18 tests; locale parity/hygiene: 484 tests).
- `pnpm --filter @multica/views exec vitest run search/search-command.test.tsx search/search-command.visibility.test.tsx --reporter=dot` — 2 files, 140 tests passed.
- `pnpm --filter @multica/views exec vitest run layout/panels/work-panel.test.tsx layout/global-shortcuts.chat.test.tsx --reporter=dot` — 2 files, 65 tests passed.
- `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts --reporter=dot` — 1 file, 40 tests passed.
- `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck` — passed.
- `pnpm lint` — passed (0 errors; 20 pre-existing warnings, none in the collab change set).
- `pnpm check:ui-tokens` — clean (1735 source files); `pnpm check:ui-motion` — clean (1735 source files).
- Full `pnpm typecheck` failed only in pre-existing `@multica/desktop` main-process files (`src/main/cli-bootstrap.ts:125`, `src/main/updater.ts:256`), outside this change set.
- Coverage percentage was not collected (no coverage provider configured in this repository); test scope and case names are listed in the test files above. No test was skipped.

## Real integration executed

### Joint T-09a + T-09b scenario

The isolated server was built from T-09a commit `79b3a094b`; the database is `collab_t09b_test` in an isolated PostgreSQL 16 container. All identifiers below are synthetic fixture values.

| Step | Real action | Result / evidence |
| --- | --- | --- |
| 1 | Create and activate template, create requirement, pass review, create and confirm baseline | Requirement `d4dbe380-5b94-4ca5-8b01-135cba4c277e`; baseline `49984934-1dd6-496b-a402-80e92a46a910` confirmed; event `c181272c-ae08-4e34-a055-959b7688ff9a` (`demand.baseline.confirmed`) |
| 2 | Create epic under confirmed baseline, create/activate solution `v1`, create iteration and release | Epic `e37425d8-0021-4f9b-aada-14f6e24ce2c8`; solution `9e03d03e-290d-497b-a87a-c8c676324d64` active; iteration `ae4f67a2-8af3-41b7-b918-a67a822d6afa` (`Sprint 12`), event `85d5718b-897f-408a-9e13-aef69fad6900` (`planning.iteration.changed`); release `3c2b620e-a579-4d48-8028-909235e017f3` (`v1.0 Synthetic release v1.0`), event `e393ed33-8521-404a-a3fd-76402a1f9a29` (`planning.release.changed`) |
| 3 | Create upstream issues through `/api/issues` | Main issue `01a2b894-d7ea-78d7-a787-e4ef24e93d2f` (`COLL-1`), sub-issue `01a2b894-d7f0-7789-9e9f-9d39a411b815` (`COLL-2`); workspace prefix `COLL` |
| 4 | Create story through `POST /api/collab/v1/stories` | 201; story `4ccb5bb8-cb05-482d-8558-d7b8458a4291`, code `ST-4CCB5BB8`, `rev: 1`, `trace_id: ea9940dd6372/ejCn1OoctF-000031` |
| 5 | Link main issue + iteration + release | 200 at `rev: 2`; links for `COLL-1` (primary), `COLL-2`, `Sprint 12`, `v1.0 Synthetic release v1.0` |
| 6 | Add explicit test + delivery evidence after issue link | 200 at `rev: 3`; evidence `b4470dd8-7cd7-4c09-a2ec-7a84e617e92e` with `test_ref: go test ./internal/collabv1` and synthetic delivery note |
| 7 | Dispatch main/sub issue to synthetic agent stage `dev` | 200 at `rev: 4`; dispatch assignee `bbbbbbbb-cccc-4ddd-8eee-ffffffffffff` |
| 8 | PATCH title/description/state/criteria/custom/progress | 200 at `rev: 5`; title `Export tenant audit log as CSV (verified)`, state `review`, progress `55` |
| 9 | Read list and detail through real API and browser | List 200 (`next_cursor: ""`, item without detail-only fields); detail 200 with 4 links, explicit test evidence plus upstream run/PR evidence, `missing_evidence: []`, full `trace`, `allowed_actions: ["update","archive","dispatch"]`, `trace_id: ea9940dd6372/ejCn1OoctF-000038` |
| 10 | Browser list/detail and cross-page navigation | Real list rendered `ST-4CCB5BB8`; detail rendered all fields, links, dispatch, runs, evidence, trace; all `COLL-1` links resolved to `/collab-t09b/issues/COLL-1`; clicking Open issue opened the real issue page with title `Synthetic main issue for audit export story` |
| 11 | Browser UI lifecycle against real API using a temporary synthetic story | Create 201 `c9e777c1-aca5-4bc2-aeaf-e90d2f5647ee` `rev 1`; PATCH 200 `rev 2`; links 200 `rev 3`; dispatch 200 `rev 4`; DELETE/archive 200 `rev 5` with `archived_at: 2026-12-27T17:53:24Z`; archived story hidden from active list; 0 page errors / 0 console errors |

Synthetic upstream data note: to exercise upstream run/PR evidence without real external services, isolated DB fixture rows were inserted for run `11111111-2222-4333-8444-555555555555` on `COLL-1` and pull request `66666666-7777-4888-8999-aaaaaaaaaaaa` (`https://example.test/synthetic-org/synthetic-repo/pull/42`, title `Add CSV audit export evidence`). The collab backend resolved them through its upstream port and returned them as `source: "upstream"` evidence and in `trace.runs` / `trace.pull_requests`; no live GitHub or agent runtime was exercised.

### Sanitized request/response excerpts

Auth headers and tokens are omitted; `Authorization` was a synthetic admin session token redacted in this record. All IDs and text are synthetic fixture data.

List request (real browser HTTP call):

```http
GET /api/collab/v1/stories?scope_kind=workspace&tenant_id=5358b588-94f4-470a-bfe0-1148a070dc49&workspace_id=b864295a-6296-41c2-b17a-5ec8b323d099&limit=20
X-Tenant-ID: 5358b588-94f4-470a-bfe0-1148a070dc49
X-Workspace-ID: b864295a-6296-41c2-b17a-5ec8b323d099
```

List response excerpt (200):

```json
{
  "items": [{
    "id": "4ccb5bb8-cb05-482d-8558-d7b8458a4291",
    "code": "ST-4CCB5BB8",
    "title": "Export tenant audit log as CSV (verified)",
    "state": "review",
    "owner_type": "user",
    "owner_id": "6b3b43e0-f8ef-41c8-84d2-4d7b83e35c43",
    "epic_id": "e37425d8-0021-4f9b-aada-14f6e24ce2c8",
    "progress": 55,
    "stale": false,
    "updated_at": "2026-12-27T17:38:31Z"
  }],
  "next_cursor": "",
  "trace_id": "ea9940dd6372/ejCn1OoctF-000229"
}
```

Create request from the real UI lifecycle (headers: synthetic bearer token, tenant/workspace headers, `Idempotency-Key`, `Content-Type: application/json`):

```json
{
  "scope": {
    "kind": "workspace",
    "tenant_id": "5358b588-94f4-470a-bfe0-1148a070dc49",
    "workspace_id": "b864295a-6296-41c2-b17a-5ec8b323d099"
  },
  "title": "Synthetic UI lifecycle story",
  "description": "Created through the real UI to verify create, edit, link, dispatch, and archive.",
  "type": "user_story",
  "epic": "e37425d8-0021-4f9b-aada-14f6e24ce2c8",
  "solution_refs": [],
  "criteria": [],
  "custom": {"priority": "low", "synthetic": true},
  "state": "in_progress",
  "progress": 10,
  "owner": {"type": "user", "id": "6b3b43e0-f8ef-41c8-84d2-4d7b83e35c43"}
}
```

Create response fragment (201):

```json
{
  "data": {
    "id": "c9e777c1-aca5-4bc2-aeaf-e90d2f5647ee",
    "rev": 1,
    "code": "ST-C9E777C1",
    "title": "Synthetic UI lifecycle story",
    "state": "in_progress",
    "progress": 10,
    "owner_type": "user",
    "owner_id": "6b3b43e0-f8ef-41c8-84d2-4d7b83e35c43"
  },
  "allowed_actions": ["update", "archive", "dispatch"],
  "trace_id": "ea9940dd6372/ejCn1OoctF-000313"
}
```

Detail response excerpt (200; full payload also contains flat story fields, four links, three evidence items, empty `missing_evidence`, and `dispatch`):

```json
{
  "data": {
    "id": "4ccb5bb8-cb05-482d-8558-d7b8458a4291",
    "rev": 5,
    "code": "ST-4CCB5BB8",
    "title": "Export tenant audit log as CSV (verified)",
    "state": "review",
    "progress": 55,
    "stale": false,
    "dispatch": {
      "assignee_type": "agent",
      "assignee_id": "bbbbbbbb-cccc-4ddd-8eee-ffffffffffff",
      "stage": "dev",
      "dispatched_by": "6b3b43e0-f8ef-41c8-84d2-4d7b83e35c43",
      "dispatched_at": "2026-12-27T17:38:31Z"
    },
    "links": [
      {"id": "4de84b60-1de9-41fb-a17a-874059c09f91", "kind": "issue", "issue_id": "01a2b894-d7ea-78d7-a787-e4ef24e93d2f", "primary": true, "rev": 2, "unavailable": false, "target_title": "Synthetic main issue for audit export story", "target_state": "in_progress", "issue_number": 1},
      {"id": "98a824af-be90-4760-a63c-dba6b35a89f8", "kind": "release", "release_id": "3c2b620e-a579-4d48-8028-909235e017f3", "primary": false, "target_title": "v1.0 Synthetic release v1.0", "target_state": "plan", "unavailable": false},
      {"id": "fee861d9-8e54-47a0-9cf2-40c89e076b36", "kind": "iteration", "iteration_id": "ae4f67a2-8af3-41b7-b918-a67a822d6afa", "primary": false, "target_title": "Sprint 12", "target_state": "plan", "unavailable": false},
      {"id": "5cd16f8b-8b19-48dd-b696-6d370f69de79", "kind": "issue", "issue_id": "01a2b894-d7f0-7789-9e9f-9d39a411b815", "primary": false, "target_title": "Synthetic execution sub-issue for audit export story", "target_state": "todo", "issue_number": 2, "unavailable": false}
    ],
    "evidence": [
      {"id": "b4470dd8-7cd7-4c09-a2ec-7a84e617e92e", "source": "explicit", "kind": "test", "issue_id": "01a2b894-d7ea-78d7-a787-e4ef24e93d2f", "test_ref": "go test ./internal/collabv1", "delivery_note": "Synthetic delivery note for evidence trace", "created_at": "2026-12-27T17:38:31Z"},
      {"id": "11111111-2222-4333-8444-555555555555", "source": "upstream", "kind": "run", "issue_id": "01a2b894-d7ea-78d7-a787-e4ef24e93d2f", "run_id": "11111111-2222-4333-8444-555555555555", "status": "completed", "title": "run completed", "created_at": "2026-12-27T17:27:31Z"},
      {"id": "66666666-7777-4888-8999-aaaaaaaaaaaa", "source": "upstream", "kind": "pr", "issue_id": "01a2b894-d7ea-78d7-a787-e4ef24e93d2f", "pr_id": "66666666-7777-4888-8999-aaaaaaaaaaaa", "status": "open", "title": "Add CSV audit export evidence", "url": "https://example.test/synthetic-org/synthetic-repo/pull/42", "created_at": "2026-12-27T17:36:31Z"}
    ],
    "missing_evidence": [],
    "trace": {
      "requirement_id": "d4dbe380-5b94-4ca5-8b01-135cba4c277e",
      "requirement_title": "Synthetic baseline requirement for story delivery",
      "baseline_id": "49984934-1dd6-496b-a402-80e92a46a910",
      "epic_id": "e37425d8-0021-4f9b-aada-14f6e24ce2c8",
      "solution_refs": ["9e03d03e-290d-497b-a87a-c8c676324d64"],
      "iteration": "ae4f67a2-8af3-41b7-b918-a67a822d6afa",
      "release": "3c2b620e-a579-4d48-8028-909235e017f3",
      "issues": ["01a2b894-d7ea-78d7-a787-e4ef24e93d2f", "01a2b894-d7f0-7789-9e9f-9d39a411b815"],
      "runs": ["11111111-2222-4333-8444-555555555555"],
      "pull_requests": ["66666666-7777-4888-8999-aaaaaaaaaaaa"],
      "evidence_ids": ["b4470dd8-7cd7-4c09-a2ec-7a84e617e92e"]
    }
  },
  "allowed_actions": ["update", "archive", "dispatch"],
  "trace_id": "ea9940dd6372/ejCn1OoctF-000038"
}
```

Real UI lifecycle mutation sequence (temporary story `c9e777c1-aca5-4bc2-aeaf-e90d2f5647ee`):

| Call | Request body excerpt | Status | Rev | Trace ID |
| --- | --- | --- | --- | --- |
| `POST /api/collab/v1/stories` | `scope`, `epic`, `owner`, `title`, `description`, `type`, `state`, `progress`, `custom` | 201 | 1 | `ea9940dd6372/ejCn1OoctF-000313` |
| `PATCH /api/collab/v1/stories/{id}` | `title: "... (edited)"`, `state: "review"`, `progress: 45`, `custom: {"priority":"medium","synthetic":true,"ui":true}` | 200 | 2 | `ea9940dd6372/ejCn1OoctF-000318` |
| `POST /api/collab/v1/stories/{id}/links` | `issue: 01a2b894-d7f0-7789-9e9f-9d39a411b815`, `primary: true`, `iteration: ae4f67a2-8af3-41b7-b918-a67a822d6afa`, `release: 3c2b620e-a579-4d48-8028-909235e017f3` | 200 | 3 | `ea9940dd6372/ejCn1OoctF-000319` |
| `POST /api/collab/v1/stories/{id}/dispatch` | `assignee: {"type":"agent","id":"bbbbbbbb-..."}`, `stage: "verify"` | 200 | 4 | `ea9940dd6372/ejCn1OoctF-000320` |
| `DELETE /api/collab/v1/stories/{id}` | empty body, `If-Match: 4`; response has `archived_at: 2026-12-27T17:53:24Z`, `allowed_actions: []` | 200 | 5 | `ea9940dd6372/ejCn1OoctF-000321` |

### Database before/after snapshots

Snapshots were taken from `collab_t09b_test` immediately before and after the browser lifecycle flow on the temporary story (both snapshots include the existing joint-scenario story).

| Table / metric | Before | After |
| --- | --- | --- |
| `collab.story` rows | 1 (main story `4ccb5bb8-...`, `rev 5`, `review`, progress `55`, not archived) | 2 (main story unchanged; new story `c9e777c1-...`, `rev 5`, `review`, progress `45`, `archived_at 2026-12-27T17:53:24+00:00`) |
| `collab.work_link` rows | 4 (main issue primary, release, iteration, sub-issue) | 7 (main story links unchanged; new story added primary `COLL-2` issue link plus iteration and release links: `48e59eb5-c621-4946-8d20-651bfcbad700`, `ba82818f-d513-4120-af33-1d0e052c9363`, `f18bd216-11e8-425e-9054-0b2565671a48`) |
| `collab.evidence` rows | 1 (`b4470dd8-7cd7-4c09-a2ec-7a84e617e92e`, explicit test/delivery on main story) | 1 (unchanged) |
| `collab.request_key` rows | 16 | 21 (five new browser write calls created idempotency records) |
| `collab.event` rows | 3 | 3 (story writes did not emit collab events; see note above) |

Joint scenario rows confirmed in the same database:

- Requirement `d4dbe380-5b94-4ca5-8b01-135cba4c277e` → baseline `49984934-1dd6-496b-a402-80e92a46a910` (`no 1`, `confirmed`, `confirmed_at 2026-12-27 17:37:57.699381+00`).
- Epic `e37425d8-0021-4f9b-aada-14f6e24ce2c8` (`EP-E37425D8`) pinned to that baseline; solution `9e03d03e-290d-497b-a87a-c8c676324d64` (`Product v1`, `active = true`); iteration `Sprint 12`; release `v1.0` / `Synthetic release v1.0`.
- `collab.event` rows: baseline confirmation `c181272c-ae08-4e34-a055-959b7688ff9a`; iteration change `85d5718b-897f-408a-9e13-aef69fad6900` (trace `ea9940dd6372/ejCn1OoctF-000025`); release change `e393ed33-8521-404a-a3fd-76402a1f9a29` (trace `ea9940dd6372/ejCn1OoctF-000028`).

### Screenshots

All screenshots were captured against the isolated environment with synthetic data only and are attached to I74-260:

- `list-stories.png` — real story list after loading from the real API.
- `detail-story.png` — full real story detail with links, dispatch, runs, evidence, trace, and requirement/baseline data.
- `issue-jump.png` — real issue page opened by clicking `COLL-1` from the story detail.
- `detail-ui-lifecycle.png` — temporary story created, edited, linked, and dispatched through the browser UI before archive.

## Cleanup and limits

- Isolated Docker containers, network, dev server, and scratch artifacts were stopped/removed after evidence capture; scratch files and tokens were not committed. The implementation commit contains only frontend/core changes, tests, and this record.
- Verified flows used an admin caller with full permissions in one isolated workspace. Role-limited UI behavior is covered by mock/unit tests and the live server's server-authoritative `403`/`allowed_actions` contract; a full multi-user role matrix, archived-epic mutation matrix, and live external run/PR services were not part of this run.
- The isolated template had an empty `story_state_linkage` map, so the live browser detail displayed `State link —`; state-linkage map rendering is covered by the page/contract mock tests, and story-state-to-epic-state linkage is implemented by T-09a on the server.
- No production data, real credentials, or live third-party services were used. Contract mock results are explicitly separated from the real backend results above.

## Second-round review fix addendum (2026-12-28)

Second-round review returned two frontend-only P2 defects on fixed code commit `d4971e5b9a3bebe50ce431619037fdebece49472`. Both were fixed without changing server code, permissions, or the API contract in fixed code commit `8d3d4e896bcac2b8b73c1029c984115764ac51dd` (this document addendum is a separate follow-up commit). The original record above is preserved.

### Fixes

1. **T-09-C02@09b-M/J — explicit primary only.** `packages/views/collab/story-detail-page.tsx` no longer falls back to `issueLinks[0]`. When no issue link has `primary: true`, the detail main issue and dispatch main-issue default stay empty, and every non-primary issue link remains listed and jumpable as a sub-issue. The link dialog starts with an empty main issue and only promotes an issue when the user sets it as primary.
2. **T-09-C01@09b-M — archive lifecycle matches the server.** `packages/core/collab/mock.ts` removed the separate `archivedIds` set and now uses `story.archived_at` as the single source of truth: archive returns a 200 envelope at `rev+1` with `archived_at` and `allowed_actions: []`; same-key replay returns the cached response without bumping `rev`; default list hides archived stories while `include_archived=true` and detail GET still return them; new-key mutations on an archived story return 422 `INVALID_EDGE`; stale `If-Match` on an active story returns 409 `REV_CONFLICT`. The test-only exposed `archivedIds` is now a derived getter over story state.

### Automated tests added and re-executed

- New contract-mock cases in `packages/core/collab/collab.contract.test.ts`:
  - `preserves explicit non-primary issue links and promotes exactly one primary on request`
  - `archives with If-Match returning an envelope with empty allowed_actions, then hides it from active lists only`
- New page case in `packages/views/collab/collab-pages.test.tsx`:
  - `does not promote a non-primary issue link into the main issue or dispatch default`
- Re-executed after the fixes (no test was skipped):
  - `pnpm --filter @multica/core exec vitest run collab/collab.contract.test.ts paths/route-icons.test.ts paths/spaces.test.ts --reporter=dot` — 3 files, **44 tests passed** (contract suite: **20 tests**, one added).
  - `pnpm --filter @multica/views exec vitest run collab/collab-pages.test.tsx locales/parity.test.ts locales/copy-hygiene.test.ts --reporter=dot` — 3 files, **503 tests passed** (page suite: **19 tests**, one added; locale parity/hygiene: 484).
  - `pnpm --filter @multica/views exec vitest run search/search-command.test.tsx search/search-command.visibility.test.tsx --reporter=dot` — 2 files, **140 tests passed**.
  - `pnpm --filter @multica/views exec vitest run layout/panels/work-panel.test.tsx layout/global-shortcuts.chat.test.tsx --reporter=dot` — 2 files, **65 tests passed**.
  - `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts --reporter=dot` — 1 file, **40 tests passed**.
  - `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck` — all passed.
  - `pnpm lint` — passed (0 errors; 20 pre-existing warnings, none in the collab change set).
  - `pnpm check:ui-tokens` and `pnpm check:ui-motion` — clean (1735 source files checked each).
  - `git diff --check` — clean.

### Real T-09a API re-verification (second round)

The same isolated PostgreSQL 16 database and Go server built from T-09a commit `79b3a094b` were used in a fresh isolated tenant/workspace with synthetic data only. Requirement `30a46511-559e-4664-b5ae-180e1252b1d0`, baseline `3192176c-5b37-43e0-8d69-23317bdfa831` (confirmation event `e79b2d04-0032-4803-85c1-edd2b5999397`), epic `7400dab5-1a68-4fff-9848-352152892518`, solution `4ee9d3e3-77c9-49f7-8f23-d671650d25c5`, synthetic issues `COLL-5` (`01a2b8b2-b7ae-7ee8-ad66-6a294644cb52`) and `COLL-6` (`01a2b8b2-b7b7-7349-bfe4-6f79cd20c8be`).

| Scenario | Real API calls | Result | Trace ID(s) |
| --- | --- | --- | --- |
| Preserve non-primary issue links | Create story `83b6de56-ce4f-4261-918f-b05c3e3f469f` (rev 1); link `COLL-5` `primary:false` (rev 2); link `COLL-6` `primary:false` (rev 3); GET detail | Both links stay `primary:false`; refresh returns two issue links with no primary | `5c38df0a268a/3SmkUnB5pM-000086`, `-000087`, `-000088`, `-000089` |
| Explicit primary promotion and switch | Link `COLL-5` `primary:true` (rev 4); link `COLL-6` `primary:true` (rev 5); GET detail | Exactly one primary each time; after refresh `COLL-6` is the only primary and `COLL-5` remains linked as `primary:false` | `-000090`, `-000092` |
| Stale active revision | PATCH active story with `If-Match: 1` and a new idempotency key | 409 `REV_CONFLICT` | `-000093` |
| Archive envelope and increment | Archive story `87b3071b-3976-4b74-b817-d843687535ee` from rev 2 with `If-Match: 2` and key K | 200; `rev: 3`; `archived_at: 2026-12-27T18:10:50Z`; `allowed_actions: []` | `-000097` |
| Archive idempotent replay | Repeat DELETE with same key K and stale `If-Match: 2` | 200; `rev: 3`; same `archived_at`; no further rev increment | `-000098` |
| Archived visibility | Default list; list with `include_archived=true`; GET archived detail | Default list excludes archived story and includes active story; `include_archived=true` returns item at rev 3 with `archived_at`; detail returns 200 at rev 3 with `archived_at` and `allowed_actions: []` | `-000099`, `-000100`, `-000101` |
| Archived mutations reject | New keys at current rev 3: PATCH, POST `/links`, POST `/dispatch`, DELETE | All four return 422 `INVALID_EDGE`; subsequent GET still rev 3 | `-000102` to `-000105`, `-000106` |

### Real browser primary-link verification (second round)

A fresh synthetic story `68b1f7f1-ace2-434c-9bb3-a1538c0a1fa4` (rev 2) with a single non-primary link to `COLL-5` was loaded in the real Next.js app against the real T-09a server:

- Before promotion: detail displayed `No linked issue`, preserved the jumpable `COLL-5` link (`/collab-t09b/issues/COLL-5`), and had no `Open issue` main-issue link. Dispatch dialog showed `Main issue` empty and `Sub-issues` `01a2b8b2-b7ae-7ee8-ad66-6a294644cb52`.
- Edited links: set `COLL-5` as primary. `POST /links` returned 200 rev 3; reload GET returned rev 3 with exactly one primary (`COLL-5`) and `Open issue` pointed to `/collab-t09b/issues/COLL-5`.
- Switched primary to `COLL-6`: `POST /links` returned 200 rev 4; after reload GET returned rev 4 with exactly one primary (`COLL-6`), both issue links preserved, `COLL-5` demoted to `primary:false`, and `Open issue` pointed to `/collab-t09b/issues/COLL-6`.
- Result: 0 page errors, 0 console errors. Synthetic-only screenshots were inspected and attached: `detail-nonprimary.png` (no main issue, non-primary link as sub-issue) and `detail-primary-switched.png` (unique `COLL-6` main issue and preserved `COLL-5` sub-issue after reload).

### Non-empty state linkage verification

To address the review note that an empty linkage map only proves the empty state, non-empty linkage was verified against real server state projection and detail display:

| Step | Real result | Trace ID |
| --- | --- | --- |
| Create story `72cc2b9f-c425-46ca-b79a-57ab0ded3426` with `state: "draft"` and `state_linkage: {"done":"done","in_progress":"active"}` | 201; rev 1; mapping stored in response | `5c38df0a268a/3SmkUnB5pM-000283` |
| PATCH story state to `in_progress` at rev 1 | 200; story rev 2; state `in_progress`; mapping unchanged | `-000284` |
| GET parent epic before/after | Before: `draft`, rev 1; after: `active`, rev 2 (projection applied once) | `-000285` |
| GET story detail | 200; rev 2; non-empty mapping `{"done":"done","in_progress":"active"}` returned | `-000286` |
| Open detail in real browser | Displayed `in_progress` and `State link done → done, in_progress → active`; 0 page/console errors; screenshot `detail-state-linkage.png` inspected | — |

### Updated limits

- The first-run note that the isolated template had an empty `story_state_linkage` remains true for that first scenario; the non-empty linkage scenario above now verifies projection and detail display end to end.
- Still not exercised in a live multi-user matrix: role-limited UI behavior beyond the mock/unit tests and server-authoritative `403`/`allowed_actions` contract, archived-epic mutation matrix, and live external run/PR services.

## Product/interaction review remediation addendum (2026-12-28)

Product/interaction review on the second-round delivery raised blocking P1 F-01 (owner and dispatch assignee selection/display unusable), required U-01 (template-inherited non-empty state linkage verification), and listed non-blocking F-02 to F-09 for disposition. F-01 and U-01 were addressed without changing the API contract, server code, or permissions in fixed code commit `82809c982a77e281f63e7d9081916e90dbe56b37` (this document addendum is a separate follow-up commit). The original record and the second-round review addendum above are preserved.

### F-01 — searchable member/Agent picker and resolved names

Implementation:

- Added `packages/views/collab/actor-picker.tsx` with `useCollabActorDirectory`, which reads the existing workspace queries `memberListOptions(wsId)` and `agentListOptions(wsId)`. `ActorPicker` is a searchable popover (matches name, email, and ID), shows People and Agents sections with a Person/Agent badge, displays the member email as auxiliary text, supports clearing the selection, and shows loading/empty states.
- Reused the same picker for create/edit story owner (`story-form.tsx`), dispatch assignee (`story-detail-page.tsx`), and the list owner filter (`story-list-page.tsx`). The wire format is unchanged: `owner` and dispatch `assignee` serialize as `{ "type": "user" | "agent", "id": "..." }`; create omits `owner` when unselected, and clearing an existing owner sends `owner: null`.
- `OwnerLabel` in `shared.tsx` resolves member and Agent names from the workspace directories. Followers also resolve names (the contract carries follower IDs only). When an ID cannot be resolved, the full UUID is shown in monospace with wrapping, a tooltip repeating the full UUID, and a copy-full-ID action that reports `ID copied`; resolved values show name, email when present, and the ID in a tooltip with the same copy action.
- Added `actorPicker` strings to all nine `collab.json` locales and adjusted validation so owner is optional on create/edit.

Tests added or updated in `packages/views/collab/collab-pages.test.tsx`:

- Selecting a member and an Agent in create/edit/detail/dispatch serializes the correct `{type,id}` wire values, and the list/detail render resolved names, including followers.
- Clearing an owner sends `owner: null`, and switching an owner to an Agent sends `{type:"agent", id}` and renders the Agent name.
- An unresolved owner renders the full UUID, exposes the full-ID tooltip, and copies the UUID on demand.
- The list owner filter searches by name and applies/clears the selected owner ID.
- Existing create/dispatch/validation tests were updated to use the picker and verify dispatch to an Agent.

Re-executed checks after F-01 changes (no tests skipped):

- `pnpm --filter @multica/core exec vitest run collab/collab.contract.test.ts paths/route-icons.test.ts paths/spaces.test.ts --reporter=dot` — 3 files, **44 tests passed** (contract suite: 20).
- `pnpm --filter @multica/views exec vitest run collab/collab-pages.test.tsx locales/parity.test.ts locales/copy-hygiene.test.ts --reporter=dot` — 3 files, **506 tests passed** (page suite: **22 tests**, three added; locale parity/hygiene: 484).
- `pnpm --filter @multica/views exec vitest run search/search-command.test.tsx search/search-command.visibility.test.tsx layout/panels/work-panel.test.tsx layout/global-shortcuts.chat.test.tsx --reporter=dot` — 4 files, **205 tests passed** (140 + 65).
- `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts --reporter=dot` — 1 file, **40 tests passed**.
- `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck` — all passed.
- `pnpm lint` — passed (0 errors; 20 pre-existing warnings, none in the collab change set).
- `pnpm check:ui-tokens` and `pnpm check:ui-motion` — clean (1736 source files checked each).
- `git diff --check` — clean.

Real environment F-01 verification (isolated PostgreSQL 16 + Go server built from T-09a commit `79b3a094b` + Next.js dev server):

- Workspace `e8b757c9-c906-490f-b181-94bb119213f3` (tenant `85877b83-35ce-47ac-beb9-c967b78fad97`) was a fresh isolated synthetic workspace. The member was the real workspace owner returned by `GET /api/workspaces/{workspace_id}/members` (`admin`, user ID `4dc7ffbc-8906-4c81-8e2e-ba04f5359aac`). The Agent was `Synthetic Delivery Agent` (ID `5a30ffea-5274-428a-ab80-15c74cb20764`), created through the real `POST /api/agents` endpoint (201) in the isolated environment using a synthetic runtime fixture row; no external Agent execution was triggered.

| Browser scenario | Real API request/result | Trace ID | Screenshot (synthetic only, inspected) |
| --- | --- | --- | --- |
| Create story through New story dialog, open Owner picker showing People (`admin`, `admin@example.test`) and Agents (`Synthetic Delivery Agent`), select Person `admin`, submit | `POST /api/collab/v1/stories` 201, body `owner: {"type":"user","id":"4dc7ffbc-8906-4c81-8e2e-ba04f5359aac"}`; detail shows `Person admin` | `5c38df0a268a/3SmkUnB5pM-000612` | `owner-picker-dropdown.png` |
| Edit owner in Edit story dialog: picker shows current `Person admin` and Agent option; select Agent and save | `PATCH /api/collab/v1/stories/954618b9-6d1f-49d8-adfb-7e500af6f3a1` 200, body `owner: {"type":"agent","id":"5a30ffea-5274-428a-ab80-15c74cb20764"}`; detail shows `Agent Synthetic Delivery Agent` | `5c38df0a268a/3SmkUnB5pM-000617` | `owner-picker-agent.png`, `detail-owner-agent.png` |
| Dispatch dialog: Assignee picker shows member and Agent; select Agent, stage `review`, submit | `POST /api/collab/v1/stories/954618b9-6d1f-49d8-adfb-7e500af6f3a1/dispatch` 200, body `assignee: {"type":"agent","id":"5a30ffea-5274-428a-ab80-15c74cb20764"}`; detail shows `Agent Synthetic Delivery Agent`, stage `review` | `5c38df0a268a/3SmkUnB5pM-000618` | `dispatch-agent-dropdown.png`, `detail-dispatched-agent.png` |
| Edit owner back to the real member and dispatch to the same member, stage `build` | `PATCH` 200 `owner: {"type":"user","id":"4dc7ffbc-8906-4c81-8e2e-ba04f5359aac"}`; `POST .../dispatch` 200 `assignee: {"type":"user","id":"4dc7ffbc-8906-4c81-8e2e-ba04f5359aac"}`; detail shows `Person admin` as owner and dispatch assignee with stage `build` | `5c38df0a268a/3SmkUnB5pM-000780`, `-000782` | `detail-owner-dispatch-member.png` |
| Story list row for the created story | Resolves and displays `Synthetic Delivery Agent` in the Owner column; includes the copy-full-ID icon | GET trace `5c38df0a268a/3SmkUnB5pM-000641` | `list-owner-agent.png` |
| Unresolved owner fallback on story `28ed1d34-e100-4c4e-8c6f-e7156a40433c` | Owner `99999999-9999-4999-8999-999999999991` renders in full without clipping; hover tooltip shows the same UUID; copy action shows `ID copied` and clipboard equals the UUID | GET trace `5c38df0a268a/3SmkUnB5pM-000680` | `detail-owner-fallback-tooltip.png`, `detail-owner-fallback-copied.png` |

The browser run reported 0 page errors and 0 console errors. All attached screenshots were inspected and contain synthetic data only.

### U-01 — template-inherited non-empty `story_state_linkage` verification

A fresh template was created and activated through the real API in the same isolated environment, then a requirement/baseline/epic/story chain inherited the linkage without passing `state_linkage` on story creation:

| Entity / step | Real result | Trace ID / ID |
| --- | --- | --- |
| Template with `story_state_linkage: {"done":"done","in_progress":"active"}` activated | Activated; mapping returned by API | Template `07847b97-a0c8-4039-b2c1-5cc17df05712`; trace `5c38df0a268a/3SmkUnB5pM-000335` |
| Requirement, confirmed baseline | Requirement `2ecad4da-a1b5-4e83-9e80-1278f562ab58`; baseline `6018c7f6-b7e5-4250-b8b7-13b4df2a0d62` confirmed | Confirmation event `c9f96753-0c13-434c-b8b5-a6d594529695` |
| Epic before story PATCH | `state: draft`, `rev: 1` | Epic `3c72cb60-c957-4a7c-9051-de58d9c2ce78`; trace `5c38df0a268a/3SmkUnB5pM-000344` |
| Create story without explicit `state_linkage` | 201; rev 1; inherited `state_linkage: {"done":"done","in_progress":"active"}` | Story `a26bd176-2272-4a00-9279-aeeb17752e58`; trace `5c38df0a268a/3SmkUnB5pM-000343` |
| PATCH story state to `in_progress` at rev 1 | 200; rev 2; state `in_progress`; mapping preserved | Trace `5c38df0a268a/3SmkUnB5pM-000345` |
| Epic after story PATCH | `state: active`, `rev: 2` (linkage projection applied once) | Trace `5c38df0a268a/3SmkUnB5pM-000346` |
| GET story detail | 200; rev 2; non-empty mapping returned | Trace `5c38df0a268a/3SmkUnB5pM-000347` |
| Database snapshot before PATCH | Epic `draft|1`; story `draft|1|{"done": "done", "in_progress": "active"}`; template mapping preserved | — |
| Database snapshot after PATCH | Epic `active|2`; story `in_progress|2|{"done": "done", "in_progress": "active"}`; template mapping preserved | — |
| Open detail in real browser | Displayed `in_progress` and `State link done → done, in_progress → active`; 0 page/console errors | Screenshot `detail-state-linkage-u01.png` inspected |

### Non-blocking review items F-02 to F-09 — dispositions

| Item | Disposition | Decision / owner |
| --- | --- | --- |
| F-02 (P2) reference UUIDs and story-level stale reason | Deferred | Resolving epic/requirement/baseline/solution names and per-reference stale reasons requires additional reference queries and contract fields beyond T-09b's current scope; recorded as follow-up interaction/tech debt for a later story-reference display task. |
| F-03 (P2) remaining manual UUID/text inputs (epic, links, dispatch stage) | Partially fixed / deferred | Owner, dispatch assignee, and list owner filter were fixed by F-01. Epic, link-dialog issue/iteration/release, and dispatch stage remain direct inputs under the current contract; recorded as interaction debt. |
| F-04 (P2) followers read-only in detail | Deferred | Followers resolve names when displayed; editing followers is supported by PATCH but a multi-select editor was not in T-09b's acceptance scope; recorded as interaction debt. |
| F-05 (P3) localized state badge plus raw key | Deferred | Existing detail shows the localized badge and raw state key; unifying the label/tooltip treatment is UI polish follow-up. |
| F-06 (P3) aggregate required validation | Deferred | Submit-level required error remains; field-level validation hints are UI polish follow-up. |
| F-07 (P3) invalid UUID entered in list owner filter | Fixed by F-01 | The owner filter is now a directory selector instead of free-text UUID input, so an invalid owner UUID cannot be submitted from the UI; contract-level validation remains covered by mock tests. |
| F-08 (P3) sidebar independent entry | Not a T-09b defect | Owned by parallel commit `d9dcbff79` on branch `agent/mini/bb167145a798`; no change made here. |
| F-09 (P3) no standalone run route | Accepted note | `Open run` continues to navigate to the issue detail because no standalone run route exists in this scope. |

### Third-round limits

- F-01 real verification used one isolated synthetic workspace with one real member and one real Agent fixture; multi-member/multi-Agent permission matrices and archived member/Agent edge cases remain covered by unit/mock tests rather than a live matrix.
- F-02 to F-06 and F-08/F-09 are recorded dispositions, not hidden fixes; no user acceptance is claimed by this addendum. Re-review and final acceptance remain with the architecture/product reviewers and user.
