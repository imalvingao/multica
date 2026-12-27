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
