# Collab v1 Execution Fields & Merge-Back Slice (T-07b) Integration Record

- Task: I74-262 (T-07b, frontend iteration/release execution views, local field editing, merge-back evidence, close-gate prompt, contract mock, real integration).
- Execution basis: REQ-MUL-002 v1.0 (platform history 3), ARCH-MUL-002 v1.0 (platform history 2), user confirmation in I74-238 comment `01a2b648-79a3-739d-ab72-71afeb5f4fd2`, and `docs/collab-v1-contract.md` v0.1.1 from T-07a commit `85335cce1`.
- Execution date: 2026-12-27 to 2026-12-28 (UTC). Report date: 2026-12-28.
- Dependency status at verification: T-00b (done), T-06b (done), T-07a (done, server commit `85335cce1`), T-09a/T-09b (done). T-07b is delivered for professional review and QA; internal completion is not user acceptance.
- Environment: isolated local worktree with Docker PostgreSQL 16 (`collab_t07b_test`, container `collab-t07b-pg`) and a Go server built from T-07a commit `85335cce1` in dual-tenant mode (`http://127.0.0.1:18080`), plus the real Next.js web app (`pnpm --filter @multica/web dev`, `/api` proxied to the isolated server). Synthetic tenant, user, workspace, and fixture records only; no production database, no real credentials, no live GitHub or agent runtime.

## Implemented pages and modules

- `/collab/iterations/:id` (`packages/views/collab/iteration-detail-page.tsx`, `components/execution.tsx`): execution view section on the existing iteration detail page with period, attributed stories/tasks, progress (`done / total`), related versions, master read-only marker, stale alert/retry, and load error/unavailable states.
- `/collab/releases/:id` (`packages/views/collab/release-detail-page.tsx`, `components/execution.tsx`): execution view with master read-only block (publish state, published time, parent/child relations, content references), local fields (progress, attributed stories, acceptance summary read-only display), merge-back evidence (source/target branches, commit, PR, status, proof, gate state, audit-note), merge-back editor, stale/error states, and close-gate guard integrated into the transition panel.
- Shared transition guard (`components/transition-panel.tsx`): accepts an optional `guard` that renders a per-target prompt and disables submit when blocked; release close is guarded with the merge-back gate notice.
- Core modules (`packages/core/collab/execution.ts`, `schema.ts`, `api.ts`, `queries.ts`, `mutations.ts`, `mock.ts`, `types.ts`, `index.ts`): lenient execution projection schemas, merge-back completeness/gate helpers, merge-back form validation, execution list queries, merge mutation (`Idempotency-Key` + `If-Match`), contract mock planning/execution/merge surfaces, and planning permission simulation.
- Locales: execution strings and merge-back form validation errors added to all nine `packages/views/locales/*/collab.json` files; parity and copy-hygiene tests pass.

## Contract mock

- `createCollabMockServer` in `packages/core/collab/mock.ts` now simulates planning iterations/releases transitions, execution iteration/release projections, merge-back writes, close gates, stale projections, `SYNC_UNAVAILABLE`, permissions, `If-Match`/`Idempotency-Key` behavior, and master/local separation.
- Mirrors v0.1.1: merge-back form and server rules (commit 7–64 hex, canonical lowercase PR UUID, proof type in `file|link|text|commit|pr|test|run`, proof ref ≤ 2048, target equals release main), monotonic status (`pending → merged → verified`, downgrade 422 `INVALID_EDGE`), stale/unavailable 503 `SYNC_UNAVAILABLE`, close gate 409 `MERGE_REQUIRED` for incomplete/stale must-merge releases, and `must_merge=false` closing without merge evidence.
- Simulated scope: in-memory only; no PostgreSQL, sync worker, or real upstream services. Contract mock results are not counted as real integration.

## Contract alignment and review notes

| Area | Contract v0.1.1 / real server behavior | Frontend adaptation and verification |
| --- | --- | --- |
| Execution projections | `GET /execution/iterations` and `/execution/releases` return only `{id, scope, master, local, stale, stale_reason, sync_status}` items; master mirrors synced demand data, local overlays are execution-owned | Lenient schemas parse master/local with safe defaults; iteration and release pages render both sections; live GETs matched the real projection payloads |
| Merge-back evidence | `POST /execution/releases/{id}/merge` requires `Idempotency-Key` and `If-Match` = current release master rev; response returns `{release_id, merge_back, missing_gate_items, required_merge_satisfied}` and `allowed_actions`; merge does not advance master rev/source_version | UI form requires evidence when status is merged/verified, uses release rev from detail, and displays evidence after refetch; live API merge at master rev 4 left master rev/source_version unchanged and returned local `merge_back.status=verified` |
| Close gate | Server requires complete merge-back (`status` merged/verified, valid commit/PR/proof, `target` equals `main`) and fresh projection before close; incomplete or mismatched returns 409 `MERGE_REQUIRED`; stale projection blocks close and merge returns 503 `SYNC_UNAVAILABLE` | Client computes completeness from the full evidence tuple (review note S-2; does not trust the status-only `required_merge_satisfied` hint), renders the close-gate notice in the transition panel, disables close when blocked, and shows stale alerts/errors; live verified 409/503/422 paths |
| `must_merge=false` releases | Optional merge-back closure; pending merge-back does not represent a missing gate | UI labels pending merge-back as not applicable (review note S-5); verified on major release 1.0.0 |
| Acceptance summary | `local.acceptance_summary` is readable; no HTTP route to write it in T-07a (acceptance flow is T-12a) | Displayed read-only with pending badge/round/updated time and explanatory hint (review note S-3); transitions do not alter it |
| Merge operator | `merge_back` schema has no operator field | UI shows an audit-note explaining that operator is not stored in merge-back and changes are written to the audit log (review note S-4) |
| Stale projections | Projection items carry `stale`, `stale_reason`, and sync metadata; stale gates must not trust last-known local values | Pages show a stale alert with reason and Retry; merge form server error renders 503; close guard blocks stale projections |

No blocking contract divergence was found in this slice. Review notes S-2 through S-5 are implemented as described above.

## Automated verification executed

- `pnpm --filter @multica/core exec vitest run collab --reporter=dot` — **7 files, 93 tests passed** (76 existing + 17 new in `packages/core/collab/execution.contract.test.ts`; includes merge-back completeness, gate states, lenient projection parsing, planning permissions, merge idempotency/validation/monotonic/stale behavior, close gate, iteration/release independence, local overlay persistence).
- `pnpm --filter @multica/views exec vitest run collab locales/copy-hygiene.test.ts locales/parity.test.ts --reporter=dot` — **9 files, 565 tests passed** (554 existing + 11 new in `packages/views/collab/collab-execution-pages.test.tsx`; includes iteration/release execution rendering, stale/error/retry states, read-only master marker, relations, not-applicable label, close gate block/allow, DENIED merge error, locale parity/copy hygiene).
- `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts --reporter=dot` — **1 file, 47 tests passed**.
- `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck` — passed.
- `pnpm lint` — passed (0 errors, 20 pre-existing warnings, none in the collab change set).
- `pnpm check:ui-tokens` — clean (1765 source files); `pnpm check:ui-motion` — clean (1765 source files).
- `git diff --check` — clean.
- Full `pnpm typecheck` fails only in pre-existing `@multica/desktop` main-process files (`src/main/cli-bootstrap.ts:125`, `src/main/updater.ts:256`), outside this change set.
- Coverage percentage was not collected because the repository has no configured coverage provider; test scope and case names are listed in the two new test files above. No test was skipped.

## Real integration executed

### Joint T-07a + T-07b scenario

The isolated server was built from T-07a commit `85335cce1`; T-09 story endpoints were used through the real story link API. All identifiers below are synthetic fixture values.

| Step | Real action | Result / evidence |
| --- | --- | --- |
| 1 | Bootstrap template, requirement, baseline, iteration, epic/solution, major release, patch release, story through real API | Requirement template active; baseline `a222779b-1cc8-43a7-8c96-105dab7d78fd` confirmed (event `6ec2f36a-26ed-4c51-a8c7-b1f8e36eaa22`); iteration `93970644-12fd-4bce-a739-9c2b7b6b6bbd` (plan, rev 1, source_version 1, trace `b459742edb4f/BQPTlFBWGq-000013`); major release `7644a550-4991-410d-bdfa-80cb67e27f9b` (1.0.0, major, `must_merge=false`); patch release `533843ba-bbd2-4730-8aab-43af4d48f350` (1.0.1, patch, `must_merge=true`, parent major, trace `...-000019`); story `b82882fb-f750-4318-8004-3d485563bb2f` (`in_progress`, progress 60, inherited linkage) |
| 2 | Read execution projections after sync worker polling | Iteration and releases returned `sync_status: "success"`, `stale: false`, master and local fields matching API; iteration local `story_ids: []`, progress `0/0`; release local merge-back default `pending` sink/source target `release/1.0.1` → `main`, acceptance summary `pending` |
| 3 | Link story to iteration and patch release (`POST /stories/{id}/links`, `If-Match: 1`) | 200 at story rev 2 (trace `...-000024`); execution projections refreshed local `story_ids: [story]`, progress `0/1`; later story progress 100 patch (trace `...-000048`) produced progress `1/1` on both iteration and release; master release/iteration data unchanged |
| 4 | Transition patch release `plan → in_development → pending_publish → published`, then attempt close without merge evidence | Transitions 200 at rev 2/3/4 (`...-000028` to `...-000030`); projection synced to `published` (source_version 4); close returned **409 `MERGE_REQUIRED`** with trace `...-000034` |
| 5 | Malformed merge: status `merged` without evidence | **400 `INVALID_FIELD`** `field: "commit"` ("commit is required when status is merged or verified"), trace `...-000035` |
| 6 | Merge-back `merged` with wrong target branch `develop`, then attempt close | 200 accepted, `merge_back.status: "merged"`, `target: "develop"`, `required_merge_satisfied: true`, `missing_gate_items: []` (status-level hint only, trace `...-000036`); close still returned **409 `MERGE_REQUIRED`** (mismatch, trace `...-000037`) |
| 7 | Merge-back `verified` with target `main`, commit, PR UUID, test proof; attempt downgrade; close | 200 at version 2, `required_merge_satisfied: true`, `missing_gate_items: []` (trace `...-000038`); projection local `merge_back` became `verified` with target `main` and full evidence, acceptance summary stayed `pending`; downgrade to `pending` returned **422 `INVALID_EDGE`** ("merge-back status cannot move backwards", trace `...-000039`); close returned **200 `closed`** at rev 5 with `closed_at`, source_version 5 (trace `...-000041`) |
| 8 | Independence checks: release publish/close while iteration remains `plan`; then iteration `plan → in_progress → completed` after release closed | Release publish/close left iteration `state: "plan"`; transition iteration 200 rev 2/3 (`...-000052`, `...-000053`); final projection iteration `completed`, patch release still `closed` with acceptance summary `pending`, merge-back `verified`, progress `1/1`; major release remained `plan` after iteration completion |
| 9 | Stale projection fault injection for release 1.0.2 (`02df0d8c-21fb-4709-b003-882a83bb041a`): SQL set `applied_source_version = source_version - 1`, `observed_source_version = source_version + 1`, `stale_reason = 'missing_event'` | Execution GET returned `stale: true`, `stale_reason: "missing_event"`; close returned **409 `MERGE_REQUIRED`** (trace `...-000065`); merge returned **503 `SYNC_UNAVAILABLE`** "release projection is stale; retry after sync" (trace `...-000066`) |
| 10 | Real browser verification against Next.js app proxying the isolated server | See browser section below: 40 assertions passed, 0 page errors; only expected console error was the intentional stale-release 503 merge test |

### Sanitized request/response excerpts

Auth headers and synthetic session tokens are omitted/redacted. All IDs and text are synthetic fixture data.

Execution release read (excerpt):

```http
GET /api/collab/v1/execution/releases?scope_kind=workspace&tenant_id=1dc00cf6-9a4f-4a79-8e2b-e34d8362c9b1&workspace_id=c92079a5-cd20-430f-be82-3823893e44e3&include_archived=true&limit=20
X-Tenant-ID: 1dc00cf6-9a4f-4a79-8e2b-e34d8362c9b1
X-Workspace-ID: c92079a5-cd20-430f-be82-3823893e44e3
```

```json
{
  "id": "533843ba-bbd2-4730-8aab-43af4d48f350",
  "master": {
    "number": "1.0.1", "name": "Synthetic T07b patch release", "kind": "patch",
    "parent": "7644a550-4991-410d-bdfa-80cb67e27f9b",
    "main": "main", "target": "release/1.0.1", "must_merge": true,
    "content": [{"kind": "iteration", "id": "93970644-12fd-4bce-a739-9c2b7b6b6bbd"}],
    "state": "published", "published_at": "2026-12-27T20:20:17Z", "closed_at": null,
    "source_version": 4, "updated_at": "2026-12-27T20:20:17Z"
  },
  "local": {
    "story_ids": ["b82882fb-f750-4318-8004-3d485563bb2f"],
    "progress": {"total": 1, "done": 0},
    "acceptance_summary": {"result": "pending", "round": 1, "updated_at": "2026-12-27T20:20:17Z"},
    "merge_back": {"status": "verified", "source": "release/1.0.1", "target": "main", "commit": "4f2c9a1b7d3e5f60718293a4b5c6d7e8f9012345", "pr": "42113c1f-e1cd-4730-bf30-e683f791d7dd", "proof": {"type": "test", "ref": "go test ./internal/collabv1 -run TestSyntheticT07b", "note": "Synthetic T07b integration evidence"}, "updated_at": "2026-12-27T20:20:19Z"}
  },
  "stale": false, "stale_reason": null, "sync_status": "success"
}
```

Merge-back request (headers: synthetic bearer token, tenant/workspace, `Idempotency-Key`, `If-Match: 4`):

```json
{
  "source": "release/1.0.1",
  "target": "main",
  "status": "verified",
  "commit": "4f2c9a1b7d3e5f60718293a4b5c6d7e8f9012345",
  "pr": "42113c1f-e1cd-4730-bf30-e683f791d7dd",
  "proof": {"type": "test", "ref": "go test ./internal/collabv1 -run TestSyntheticT07b", "note": "Synthetic T07b integration evidence"}
}
```

Merge-back response (200, trace `b459742edb4f/BQPTlFBWGq-000038`):

```json
{
  "data": {
    "release_id": "533843ba-bbd2-4730-8aab-43af4d48f350",
    "merge_back": {
      "status": "verified", "source": "release/1.0.1", "target": "main",
      "commit": "4f2c9a1b7d3e5f60718293a4b5c6d7e8f9012345",
      "pr": "42113c1f-e1cd-4730-bf30-e683f791d7dd",
      "proof": {"type": "test", "ref": "go test ./internal/collabv1 -run TestSyntheticT07b", "note": "Synthetic T07b integration evidence"},
      "updated_at": "2026-12-27T20:20:19Z"
    },
    "missing_gate_items": [],
    "required_merge_satisfied": true
  },
  "allowed_actions": [],
  "trace_id": "b459742edb4f/BQPTlFBWGq-000038"
}
```

Close gate failure (409, trace `...-000034`):

```json
{"code":"MERGE_REQUIRED","message":"release must complete merge-back before closing","trace_id":"b459742edb4f/BQPTlFBWGq-000034","retryable":false}
```

Stale merge failure (503, trace `...-000066`):

```json
{"code":"SYNC_UNAVAILABLE","message":"release projection is stale; retry after sync","trace_id":"b459742edb4f/BQPTlFBWGq-000066","retryable":true}
```

Downgrade rejection (422, trace `...-000039`):

```json
{"code":"INVALID_EDGE","message":"merge-back status cannot move backwards","trace_id":"b459742edb4f/BQPTlFBWGq-000039","retryable":false}
```

### Database before/after snapshots

Captured from the isolated `collab` schema before lifecycle/merge operations and after the primary scenario; snapshots were captured locally for this report and are not committed (synthetic data only).

| Table / evidence | Before | After |
| --- | --- | --- |
| `collab.release` patch 1.0.1 | rev 1, state `plan`, source_version 1, merge_back_status `pending` | rev 5, state `closed`, source_version 5, published_at and closed_at set; merge itself left master rev/source_version at 4 (see projection/events) |
| `collab.merge_back` | none | row `5729b7dc-69a1-4cec-9981-d716d1cf2d8e`, release `533843ba-...`, rev 2, status `verified`, source `release/1.0.1`, target `main`, commit `4f2c9a1b...`, pr `42113c1f-...`, proof `{type:test, ref:go test ./internal/collabv1 -run TestSyntheticT07b}` |
| `collab.execution_release_projection` local | story_ids [], progress `{total:0,done:0}`, acceptance pending, merge_back pending | story_ids `[b828...]`, progress `{total:1,done:1}`, acceptance_summary pending, merge_back `verified` mirrored with full evidence; iter projection progress `1/1`; master release closed |
| `collab.work_link` | none | 2 rows: story→iteration and story→patch release (`is_primary: false`) |
| `collab.event` (`delivery.merge.changed`) | none | event `6c593831-de45-44b7-adeb-4972a2f303db` for `merged`/`develop` (source_version 1, trace `...-000036`, story_id `b828...`) and event `9d5ab89b-e567-476c-b3ce-8d3d72b0c9f7` for `verified`/`main` (source_version 2, trace `...-000038`); browser release 1.0.6 event `d473ec63-4699-4afd-a0ca-e01b3b7ec90f` (source_version 1, trace `...-001180`, story_id null) |
| `collab.event` planning | iteration/release created | `planning.iteration.changed` events `9c2a4046-...`, `cb51d9ac-...`, `53e6d3f5-...` reflecting plan/in_progress/completed transitions |

### Real browser verification

Real Next.js app (`localhost:3000`, proxying `/api` to the isolated Go server) rendered the execution views with only synthetic data. Playwright Chromium verified 40 assertions across iteration and release pages; page errors were 0; the only console/network error was the intentional stale-release merge attempt returning 503 as expected.

| Browser scenario | Result / evidence |
| --- | --- |
| Iteration detail `/collab-t07b/collab/iterations/93970644-...` | Rendered period, progress `1 / 1`, attributed story, all related versions (`1.0.0`–`1.0.6` including stale/closed), master read-only badge/hint, completed state, state transition panel; screenshot inspected |
| Closed patch release 1.0.1 | Rendered master read-only badge/hint, publish state Closed, parent link to 1.0.0, content iteration, local progress `1 / 1`, attributed story, acceptance Pending read-only, merge-back Verified with commit/PR/test proof, audit note, gate satisfied, merge-back form; screenshot inspected |
| Stale release 1.0.2 | Stale alert with `missing_event` and Retry; selecting Closed showed close-gate blocked message and disabled Apply transition; filling the merge form and submitting surfaced the expected 503 error alert; screenshots inspected |
| Published must-merge release 1.0.6 | Close guard blocked before evidence; filled merge form (Verified, commit `c0ffee1234567890abcdef1234567890abcdef12`, PR `202a5b47-b2cb-4bc9-aeb1-d69b92226b73`, proof type Test, ref `go test ./internal/collabv1 -run TestSyntheticT07bUI`, note synthetic); saved via UI; badge became Verified, gate became satisfied, transition submit enabled; filled reason and applied Closed; server state closed rev 5, projection synced closed after worker poll; screenshots inspected |
| Major release 1.0.0 | `must_merge=false` pending merge-back showed "Not applicable" label; no parent, children 1.0.1–1.0.6 listed, content iteration, progress `0 / 0`, acceptance pending; screenshot inspected |

Screenshots (synthetic only, inspected, attached to the I74-262 delivery comment):

- `iteration-detail.png` — final iteration execution view with period, progress, attributed story, related versions and read-only master marker
- `release-closed-verified.png` — closed 1.0.1 with verified merge-back evidence, acceptance pending and gate satisfied
- `release-stale-alert.png` and `release-stale-close-blocked.png` — stale projection alert and blocked close gate on 1.0.2
- `release-close-blocked.png` — 1.0.6 close guard blocked before merge evidence
- `release-merge-verified.png` — 1.0.6 after saving merge-back through the UI
- `release-closed.png` — 1.0.6 closed after UI transition and synced projection
- `release-major-not-applicable.png` — major release 1.0.0 with not-applicable merge-back

Extra synthetic patch releases 1.0.3–1.0.5 were created during repeated UI verification runs and left closed in the isolated test database; the final clean browser run was performed on 1.0.6.

### Reproducibility and cleanup notes

- Isolated stack: PostgreSQL 16 container `collab-t07b-pg` (host port 55432, database `collab_t07b_test`), Go server container `collab-t07b-server` built from commit `85335cce1` with dual tenant mode and synthetic JWT/dev verification configuration, network `collab-t07b-net`.
- The stack, web dev server, and temporary integration scripts/evidence under `.t07b-it/` are local-only test artifacts and are not committed. Synthetic JWT tokens in local scratch files were not copied into this record or the repository.

## Limits and open items

- T-07b is delivered for internal/professional review and QA; final acceptance remains with the product manager, system architect, and user. The linked T-07a/T-09/T-06b/T-00b slices are marked done in the platform.
- `local.acceptance_summary` has no HTTP write route in T-07a (T-12a acceptance flow); the UI displays it read-only and preserves it through transitions. This matches review note S-3 and is not a T-07b defect.
- `merge_back` does not store an operator in the current schema; the UI shows the audit-log note (S-4).
- `required_merge_satisfied` is a status-level hint; client close-gate decisions use the full completeness tuple (S-2). A target mismatch merge is accepted by the API but still blocks close until evidence target equals main (verified live).
- After a release transition, the execution projection refreshes asynchronously through the sync worker; the page's execution master block reflects the synchronized projection (reload/refetch after sync shows the new state), while the detail header updates immediately from the master response. This is the existing projection consistency model rather than a local override.
- Real multi-user permission matrices beyond the synthetic admin session, live external PR/commit services, and browser coverage in the desktop shell were not exercised here; they remain covered by unit/mock tests or dependent slices.

## Review rework addendum (2026-12-28, in_review round 1)

Review round 1 returned three P2 blocking items and several P3 dispositions on fixed delivery `bf0995797fcc04e83bf4624e83d58f3c4d9e19e9`; QA passed with no blocking defects. This addendum records the remediation in code commit `cfe23f00339e8e14d707fc79b9a43985c163b907` on branch `agent/mini/9bd429d06a44`; it changes frontend, locale bundles, tests, and this record only (no server, contract, permission, scope, or schema changes).

### R-1 — execution projection pagination

- `packages/core/collab/queries.ts`: both `executionIterationListOptions` and `executionReleaseListOptions` now loop over every page with the same scope/state/include_archived filter and the returned `next_cursor` (`listAllExecutionPages`), guard against a non-advancing cursor, and reject the query if any later page fails so the page-level Retry restarts from page 1.
- Tests: `packages/core/collab/execution.contract.test.ts` adds 501-item iteration and release scenarios with targets and relations on later pages, plus a cursor-page failure/retry test. `packages/views/collab/collab-execution-pages.test.tsx` adds browser-level cross-page tests for iteration targets/related versions, release targets with parent/child relations, and Retry after a later execution page fails.

### R-2 — close gate aligned with release detail and server rules

- `packages/core/collab/execution.ts`: `evaluateReleaseMergeGate(release, projection)` now takes the current release detail as authoritative for `must_merge` / `main` / `source_version`.
  - Optional releases (`must_merge=false`) are never blocked client-side; stale alerts remain visible, but closing is allowed (also fixes product P3-1 and QA-T07b-01).
  - Required releases block with `projection_unavailable` when the projection is missing, `projection_stale` when stale, and `projection_mismatch` when the projection master does not match the detail (must_merge/main/source_version); otherwise the full evidence tuple decides `complete` / `merge_required` / `merge_back_mismatch`.
- `packages/views/collab/release-detail-page.tsx` and `components/execution.tsx`: the transition-panel close guard uses the detail-authoritative gate and renders a refresh/retry action (`close-gate-retry`) for missing, stale, or mismatched projections; stale/optional releases keep the stale alert without blocking close.
- Tests: contract tests cover the required/optional × missing/stale/mismatched/pending/invalid/target-mismatch/complete matrix; view tests cover missing projection + refresh, mismatch + refresh, optional stale close, target-mismatch blocking, and stale required blocking.

### R-3 — optional merge-back card copy and assertions

- `packages/views/collab/components/execution.tsx`: for `!release.must_merge`, the `merge-back-gate-state` row is no longer rendered, the header keeps the "Not applicable" label, and the merge-back form title is explicitly marked `(Optional)`.
- All nine locale bundles update the audit note to "Merge-back records do not display an operator; changes are written to the audit log." (matching the schema/table fact while keeping the audit-log explanation), add `gate.projection_mismatch` and `form.optional_label`, and remove the unused duplicate `form_errors` keys (QA-T07b-02).
- Tests: `collab-execution-pages.test.tsx` asserts `not yet satisfied` is absent for the optional card, the optional form title, and updated audit-note copy.

### P3 dispositions

| Item | Disposition |
| --- | --- |
| Product P3-1 / QA-T07b-01 (`must_merge=false` + stale over-blocking) | Fixed with R-2; real browser verified stale alert visible, no close-gate block, and successful close (rev 5) on a stale optional release. |
| Product P3-2 (audit wording) | Fixed wording across all 9 locales. |
| Product P3-3 / QA-T07b-04 (source unification + projection invalidation) | Merge-back evidence and close gate now both use release detail for must_merge/main; `useUpdateIteration`, `useTransitionIteration`, `useUpdateRelease`, and `useTransitionRelease` invalidate execution projection queries. Story UUID display remains a future readability enhancement (non-blocking). |
| QA-T07b-02 (unused duplicate locale keys) | Fixed: removed `form_errors.invalid_commit/invalid_status/invalid_type` from all 9 locales. |
| QA-T07b-03 (`proof.ref` UTF-8 byte limit) | Fixed: frontend completeness and form validation use UTF-8 byte length ≤ 2048, matching the Go server; tests cover 2-byte characters at 1024/1025 repetitions. |
| Screenshot evidence | Re-captured complete optional merge-back card in the real Next.js app against the isolated T-07a server: `release-major-merge-back-card.png` (full card, header Not applicable, no gate-not-satisfied row, Optional form title, updated audit note), `release-major-merge-back-card-full.png`, and `release-major-optional-stale.png`. |

### Re-executed automated verification (rework commit `cfe23f003`)

- `pnpm --filter @multica/core exec vitest run collab --reporter=dot` — 7 files, **95 tests passed** (`execution.contract.test.ts` is now 19 tests).
- `pnpm --filter @multica/views exec vitest run collab locales/copy-hygiene.test.ts locales/parity.test.ts --reporter=dot` — 9 files, **572 tests passed** (`collab-execution-pages.test.tsx` is now 18 tests).
- `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts --reporter=dot` — 1 file, **47 tests passed**.
- `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck` — passed.
- `pnpm lint` — passed (0 errors; 20 pre-existing warnings, none in collab changes).
- `pnpm check:ui-tokens` / `pnpm check:ui-motion` — clean (1765 source files each); `git diff --check` — clean.

### Real browser re-verification (rework)

- Environment: isolated PostgreSQL 16 (`collab_t07b_test`), Go server built from T-07a (`85335cce1`) in dual-tenant mode, and Next.js web app proxying `/api`; synthetic tenant `882e4bf0-ca33-4c00-9ebe-01599589a03b`, workspace `3ab217b0-2c62-4d2a-b248-e3c3af0cc98c`, major release `470f4965-6813-4368-8675-a3bcaa26e359` (1.0.0, `must_merge=false`), created through the real API (iteration create trace `880af9d0571d/A06v6Aj0X1-000004`, release create trace `...-000005`).
- Optional pending card: browser assertions showed `Not applicable: this release does not require merge-back.`, no `merge-back-gate-state` row, no "not yet satisfied" text, form title `Record merge-back evidence (Optional)`, updated audit note, 0 page/console errors.
- Optional stale close: after publishing the major release (traces `...-000054` to `...-000056`, sync `...-000059`), the projection was marked stale in the isolated DB (`applied_source_version=3`, `observed_source_version=5`, `stale_reason=missing_event`); the browser showed the stale alert, no blocked/unavailable close gate, enabled transition submit, and closing succeeded (`state=closed`, `closed_at=2026-12-28T00:46:43Z`, `rev=5`) with 0 console errors.

### Rework limits

- Real multi-user permission matrix, desktop shell browser run, external GitHub/Agent runtime, and coverage provider remain outside this rework; no server/contract changes were needed.
- The earlier delivery evidence remains valid for the pre-rework commit `bf0995797`; this addendum and the rework commit supersede the affected frontend behavior and fixed delivery object for review round 2.
