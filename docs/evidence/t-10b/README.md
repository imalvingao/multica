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
| `views-tests.log` | `pnpm --filter @multica/views test` current full run: 914 files / 13119 tests passed, 4 unrelated pre-existing failures in `layout/dashboard-layout.v1-toggle`, `layout/route-icon-components` (ArrowLeftRight icon body), `onboarding/steps/cli-install-instructions` and `runtimes/components/connect-remote-dialog` (files untouched by this slice); targeted handover/layout/search/editor/locale regression suite passes |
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
| `round2-views-full-tests.txt` | Full views suite (914 files / 13128 tests passed; 4 unrelated pre-existing failures listed in the root fixture log) |
| `round2-typecheck.txt` | Root typecheck (pre-existing desktop main-process errors only) |
| `round2-core-typecheck.txt`, `round2-views-typecheck.txt` | Package typechecks for core and views (passed) |
| `round2-lint.txt` | Root lint (passed; 0 errors, 20 existing warnings) |
| `round2-ui-tokens.txt`, `round2-ui-motion.txt` | UI visual/motion token checks (clean, 1742 source files) |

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
