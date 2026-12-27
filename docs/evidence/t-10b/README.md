# T-10b handover frontend evidence

Evidence for the handover frontend slice. All identifiers are synthetic fixture UUIDs
and no credentials or production data are included.

## Contract simulation (initial delivery, retained)

Produced before T-10a was available, against the in-memory fetch-level test double in
`packages/core/collab/testing/contract-mock.ts`:

| File | Content |
|---|---|
| `core-collab-tests.log` | `pnpm --filter @multica/core exec vitest run collab` (initial contract-simulation run: 5 files / 44 tests passed) |
| `views-handovers-tests.log` | `pnpm --filter @multica/views exec vitest run handovers` (initial run: 3 files / 22 tests passed) |
| `core-routes-tests.log` | path/route/icon/diagnostic parity tests (14 files / 173 tests passed) |
| `core-tests.log` | `pnpm --filter @multica/core test` (current full run: 352 files / 4876 tests passed, 1 file / 6 tests skipped; live suite skipped without env) |
| `views-tests.log` | `pnpm --filter @multica/views test` initial full run: 914 files / 13119 tests passed, 4 failures. Three are unrelated pre-existing/environment failures (`layout/dashboard-layout.v1-toggle`, `onboarding/steps/cli-install-instructions`, `runtimes/components/connect-remote-dialog`); `layout/route-icon-components` (`ArrowLeftRight` icon body) was a T-10b-introduced regression, fixed in Round 3 and no longer counted as pre-existing. The initial log is retained unchanged for traceability; see `round3-views-full-tests.txt` for the current result |
| `typecheck-core.log`, `typecheck-views.log`, `typecheck-web.log` | package typechecks (passed) |
| `typecheck-root.log` | root typecheck; only pre-existing desktop main-process errors remain (`cli-bootstrap.ts`, `updater.ts`) |
| `lint-root.log` | root lint (passed) |
| `contract-mock-simulation.json` | create -> list -> partial accept -> full accept -> detail exchange with request headers/bodies, responses, audit events and notifications from the mock |

The initial delivery had no T-10a server available and no database snapshot; it is kept
here for traceability and is not counted as joint integration.

## Live joint integration with T-10a (`@10b-J`)

Executed on 2026-12-27 against an isolated local harness mounting the T-10a collab v1
routes (`POST /handovers`, `GET /handovers`, `GET /handovers/{id}`,
`POST /handovers/{id}/decide`, requirement and template routes) with simulated actor
tokens and an isolated PostgreSQL database (`collab_t10b_test`, schema dropped and
rebuilt before the run).

- Build commit under test: `7bc5069a4579465e3f48a8b8c881f86efe8efeb2` (`build_dirty: "0"`).
- Harness health recorded in `live-joint-test-report.json` (`health` block).
- Core live suite: `packages/core/collab/handover.live.integration.test.ts` — 5 tests passed.
- UI live suite: `packages/views/handovers/handovers.live.integration.test.tsx` — 4 tests passed.
- Database before the run: all collab tables and `public.audit_event` empty (`live-db-before.json`).
- Database after the run: 11 handovers, 11 requirements, 13 recipients, 23 events, 23 outbox rows,
  29 notices, 65 audit events, 4 templates (`live-db-after.json`).

| File | Content |
|---|---|
| `live-joint-test-report.json` | Detailed step-by-step report for `T-10-C01@10b-J`, `T-10-C02@10b-J`, `T-10-C03@10b-J` plus remind/revoke and agent authorization supplements: actor, method/path, status, trace id, handover/requirement id, error code/field and idempotency/If-Match observations |
| `live-joint-http.jsonl` | Redacted harness request/response log for the run (method, path, query, effective actor, status, request/response bodies, trace id, idempotency key, `If-Match`, replay flag; no Authorization header, bearer token or password) |
| `live-db-before.json` | Row counts before the run |
| `live-db-after.json` | Row counts plus handovers, receivers/decisions, event ids/types, outbox ids/event ids, notice ids/event ids and audit event ids/actions/results/targets/metadata/request ids |
| `live-core-joint-tests.txt` | Vitest output for the core live suite (5 passed) |
| `live-ui-joint-tests.txt` | Vitest output for the UI live suite (4 passed) |
| `core-collab-tests.log` | `pnpm --filter @multica/core exec vitest run collab` (5 files / 51 tests passed, live suite skipped without env) |
| `views-handovers-tests.log` | `pnpm --filter @multica/views exec vitest run handovers` (3 files / 22 tests passed, live suite skipped without env) |

## Round 2 rectification live joint integration (`@10b-J`, 2026-12-27)

Re-executed after fixing the two architecture review blockers: receiver candidates are
computed per selected target edge (roles ∩ user_ids, agents disallowed on restricted
edges, empty intersection stays empty), and restricted receiver kinds expose a
canonical UUID entry path while the server remains authoritative. The harness was
restarted against a freshly dropped/remigrated isolated `collab_t10b_test` database;
the first-round `live-*` evidence is retained unchanged.

- Build commit under test: `ba65d23656982fc98469a9a9b85beefda22e3a2d` (`build_dirty: "0"`).
- Harness health recorded in `round2-harness-health.json` and in the report
  (`health` block): isolated simulated-identity mode, database `collab_t10b_test`.
- Core live suite: `packages/core/collab/handover.live.integration.test.ts` — 6 tests passed.
- UI live suite: `packages/views/handovers/handovers.live.integration.test.tsx` — 7 tests passed.
- Database before the run: all collab tables and `public.audit_event` empty (`round2-live-db-before.json`).
- Database after the run: 17 handovers, 19 recipients, 16 requirements, 32 events,
  32 outbox rows, 35 notices, 9 templates, 99 audit events (`round2-live-db-after.json`).
- HTTP request/response log: 222 redacted entries, 0 occurrences of `Bearer`, `sim:`,
  `password` or `authorization`.

| File | Content |
|---|---|
| `round2-harness-health.json` | Harness `/__health` response captured before the run (build SHA, dirty flag, database, mode) |
| `round2-live-joint-test-report.json` | Round 2 core step report including the new `edges_*` per-edge scenario (closed edge owner ∩ user_ids → member only; returned edge reviewer → guest only; rejected out-of-scope/agent attempts) |
| `round2-live-joint-http.jsonl` | Redacted harness request/response log for both the core and UI live suites, including the UI-created handovers |
| `round2-live-db-before.json` | Row counts before the round 2 run (all zero) |
| `round2-live-db-after.json` | Detailed row counts and IDs/actions captured after the round 2 run |
| `round2-live-core-joint-tests.txt` | Vitest output for the core live suite (6 passed) |
| `round2-live-ui-joint-tests.txt` | Vitest output for the UI live suite (7 passed) |
| `round2-core-collab-unit-tests.txt` | `pnpm --filter @multica/core exec vitest run collab` (5 files / 58 tests passed; live file 6 skipped) |
| `round2-views-handover-unit-tests.txt` | `pnpm --filter @multica/views exec vitest run handovers` (3 files / 31 tests passed; live file 7 skipped) |
| `round2-core-full-tests.txt` | Full core suite (352 files / 4883 tests passed, 1 file / 7 tests skipped) |
| `round2-views-full-tests.txt` | Full views suite (914 files / 13128 tests passed; 4 failures in the historical log: 3 pre-existing/environment failures plus the `layout/route-icon-components` T-10b regression fixed in Round 3) |
| `round2-typecheck.txt` | Root typecheck (pre-existing desktop main-process errors only) |
| `round2-core-typecheck.txt`, `round2-views-typecheck.txt` | Package typechecks for core and views (passed) |
| `round2-lint.txt` | Root lint (passed; 0 errors, 20 existing warnings) |
| `round2-ui-tokens.txt`, `round2-ui-motion.txt` | UI visual/motion token checks (clean, 1742 source files) |

## Round 3 rectification live joint integration (`@10b-J`, 2026-12-27)

Re-executed after the second review rectification: T-02b context merged and
`SubjectHandoverPanel` mounted on the requirement detail page (D-03), per-edge
`comment_required` read/validation/error mapping (D-04), `ArrowLeftRight` icon
regeneration (D-05), official `RATE_LIMIT` only mapping (D-06), host `canInitiate`
reason and receiver freeze hint (D-07), and live UI cold-start waiting stabilization
(D-08). D-01 and D-02 remain fixed and are re-verified. The harness was rebuilt at the
final commit and restarted against a freshly dropped/remigrated isolated
`collab_t10b_test` database; Round 1 and Round 2 evidence is retained unchanged.

- Build commit under test: `51f175887f8aea172870df16b60830aa9dfe1731` (`build_dirty: "0"`).
- Harness health: `round3-harness-health.json` (isolated simulated-identity mode,
  database `collab_t10b_test`, same build SHA as recorded in the report health block).
- Core live suite: `packages/core/collab/handover.live.integration.test.ts` — 6 tests passed.
- UI live suite: `packages/views/handovers/handovers.live.integration.test.tsx` — 8 tests passed;
  2 additional repeat runs passed 8 tests each.
- Database before the run: all collab tables and `public.audit_event` empty
  (`round3-live-db-before.json`).
- Database after the core run plus UI main run and 2 UI repeats: 34 handovers,
  36 recipients, 33 requirements, 53 events, 53 outbox rows, 56 notices, 20 templates,
  193 audit events (`round3-live-db-after.json`). Contains 3 `detail page live handover`
  records (one per UI run), each closed to `closed` with the member receiver, lead
  creator, and locked requirement.
- HTTP request/response log: 528 redacted entries, 0 occurrences of `Bearer`, `sim:`,
  `password` or `authorization` (`round3-live-joint-http.jsonl`). Required-comment
  negative cases at lines 239, 378, 517 returned `400 INVALID_FIELD` with
  `field: "comment"`; following creates at lines 241, 380, 519 persisted
  `comment: "detail page live handover"`.
- Targeted checks on the final commit: core collab 7 files / 117 tests passed (1 live
  file / 6 skipped); views collab+handovers 9 files / 77 tests passed (1 live file /
  8 skipped); core/views typecheck passed.
- Full checks on the final commit: core 354 files / 4942 tests passed (1 file / 7
  skipped); views 918 files / 13184 tests passed (1 file / 8 skipped) with 3 unrelated
  pre-existing/environment failures (`layout/dashboard-layout.v1-toggle`,
  `onboarding/steps/cli-install-instructions`,
  `runtimes/components/connect-remote-dialog`) and 0 T-10b failures; root lint passed
  with 0 errors and 25 warnings (UI 3, core 2, views 20; none in changed files);
  UI tokens/motion clean (1751 source files); root typecheck has only the pre-existing
  desktop main-process errors (`cli-bootstrap.ts`, `updater.ts`).
- Icon regression: `layout/route-icon-components.test.tsx` 28 passed;
  `@multica/ui` icon tests 305 passed.

| File | Content |
|---|---|
| `round3-harness-health.json` | Harness `/__health` response before the run (build SHA, dirty flag, database, mode) |
| `round3-live-joint-test-report.json` | Core live step report for `T-10-C01-C03@10b-J`, including per-edge scope and supplements |
| `round3-live-joint-http.jsonl` | Redacted harness request/response log for the core, UI main and UI repeat runs |
| `round3-live-db-before.json` | Row counts before the round 3 run (all zero) |
| `round3-live-db-after.json` | Detailed counts, handovers, receivers, requirement locks and audit events after all round 3 runs |
| `round3-live-core-joint-tests.txt` | Vitest output for the core live suite (6 passed) |
| `round3-live-ui-joint-tests.txt` | Vitest output for the UI live suite (8 passed) |
| `round3-live-ui-repeat-tests.txt` | Two additional UI live repeat runs (8 passed each) |
| `round3-targeted-tests.txt` | Core/views typecheck and targeted collab/handover suites on the final commit |
| `round3-targeted-verbose.txt` | Verbose test-name output for the core and views targeted suites |
| `round3-views-full-tests.txt` | Full views suite on the final commit (3 unrelated failures, 0 T-10b failures) |
| `round3-full-checks.txt` | Full core suite, root lint, UI token/motion checks and root typecheck on the final commit |
| `round3-icon-tests.txt` | Route icon component tests and `@multica/ui` icon tests (28 + 305 passed) |

## Round 4 rectification live joint integration (`@10b-J`, 2026-12-27)

Re-executed after the third product review and QA re-review rectification: the panel
and detail page no longer report missing permission or read-only state when an in-flight
handover lock empties `allowed_actions` (N-01, D-09), unwired workflow entries are
omitted unless the host passes a handler (N-02, option A), and wired entries are
disabled with a visible reason for read-only actors (D-10). The harness was rebuilt at
the final code commit and restarted against a freshly dropped/remigrated isolated
`collab_t10b_test` database; Round 1, Round 2 and Round 3 evidence is retained
unchanged.

- Build commit under test: `3b2427bb3636b5eb08371051de6bc33ca3eebe12` (`build_dirty: "0"`).
- Harness health: `round4-harness-health.json` (isolated simulated-identity mode,
  database `collab_t10b_test`, same build SHA as recorded in the report health block).
- Core live suite: `packages/core/collab/handover.live.integration.test.ts` — 6 tests passed.
- UI live suite: `packages/views/handovers/handovers.live.integration.test.tsx` — 9 tests passed;
  1 additional repeat run passed 9 tests.
- Database before the run: all collab tables and `public.audit_event` empty
  (`round4-live-db-before.json`).
- Database after the core run plus UI main run and 1 UI repeat: 26 handovers,
  28 recipients, 27 requirements, 43 events, 43 outbox rows, 46 notices, 17 templates,
  161 audit events (`round4-live-db-after.json`). Contains 2 `detail page live handover`
  records (one per UI run), each closed to `closed` with the member receiver, lead
  creator, and locked requirement (`handover_locked: true`, `archived: false`); 12
  locked and 2 archived requirements are recorded.
- HTTP request/response log: 425 redacted entries, 0 occurrences of `Bearer`, `sim:`,
  `password` or `authorization` (`round4-live-joint-http.jsonl`).
- N-01 / D-09 evidence: 32 `GET /api/collab/v1/requirements/{id}` responses across 14
  requirements returned `allowed_actions: []`, `handover_locked: true` and
  `archived: false`; 8 belong to the two detail-page live subjects
  (`round4-locked-requirement-responses.json`). Three archived requirement `GET`
  responses returned `allowed_actions: []`, `archived: true` and
  `handover_locked: false` (`round4-archived-requirement-responses.json`). Page,
  component and live UI assertions confirm locked requirements show no `Read only` /
  `View only` state or permission hints and only rendered entries lock; archived
  requirements keep `Read only` / `View only` while actions are disabled.
- N-02 / D-10 evidence: the mounted requirement detail page renders no `Edit baseline` /
  `Delete receivers` buttons or lock hints because the host passes no handlers; its
  `Change state` entry is disabled while locked or read-only and read-only actors see
  `handover-workflow-no-permission-hint` with no transition dialog. The host-provided
  panel live scenario still renders and locks all three entries.
- Targeted checks on the final commit: views collab+handovers 9 files / 81 tests
  passed (1 live file / 9 skipped); views typecheck passed.
- Full checks on the final commit: core 354 files / 4942 tests passed (1 file / 7
  skipped); views 918 files / 13188 tests passed (1 file / 9 skipped) with the same 3
  unrelated pre-existing/environment failures (`layout/dashboard-layout.v1-toggle`,
  `onboarding/steps/cli-install-instructions`,
  `runtimes/components/connect-remote-dialog`) and 0 T-10b failures; root lint passed
  with 0 errors and 25 warnings (UI 3, core 2, views 20; none in changed files);
  UI tokens/motion clean (1751 source files); root typecheck has only the pre-existing
  desktop main-process errors (`cli-bootstrap.ts`, `updater.ts`).

| File | Content |
|---|---|
| `round4-harness-health.json` | Harness `/__health` response before the run (build SHA, dirty flag, database, mode) |
| `round4-live-joint-test-report.json` | Core live step report for `T-10-C01-C03@10b-J`, including per-edge scope and supplements |
| `round4-live-joint-http.jsonl` | Redacted harness request/response log for the core, UI main and UI repeat runs |
| `round4-locked-requirement-responses.json` | Extracted locked requirement `GET` responses showing `allowed_actions: []` with `handover_locked: true` and `archived: false` |
| `round4-archived-requirement-responses.json` | Extracted archived requirement `GET` responses showing `allowed_actions: []` with `archived: true` and `handover_locked: false` |
| `round4-live-db-before.json` | Row counts before the round 4 run (all zero) |
| `round4-live-db-after.json` | Detailed counts, handovers, receivers, requirement locks/archive flags and audit events after all round 4 runs |
| `round4-live-core-joint-tests.txt` | Vitest output for the core live suite (6 passed) |
| `round4-live-ui-joint-tests.txt` | Vitest output for the UI live suite (9 passed) |
| `round4-live-ui-repeat-tests.txt` | Additional UI live repeat run (9 passed) |
| `round4-targeted-verbose.txt` | Verbose test-name output for views collab + handover suite on the final commit (81 passed, 9 skipped) |
| `round4-views-full-tests.txt` | Full views suite on the final commit (3 unrelated failures, 0 T-10b failures) |
| `round4-full-checks.txt` | Full core suite, root lint, UI token/motion checks, views typecheck and root typecheck on the final commit |

### How to rerun

Start the isolated harness (or any environment exposing the same routes and mock
identities), then set the `COLLAB_E2E_*` variables listed at the top of the live test
files and run:

```bash
pnpm exec vitest run packages/core/collab/handover.live.integration.test.ts
pnpm --filter @multica/views exec vitest run handovers/handovers.live.integration.test.tsx
```

Evidence has no user-visible screenshot/GIF; UI behavior is verified by mounting the
real views with the real API client and TanStack Query provider against the running
harness.
