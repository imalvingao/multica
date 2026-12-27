# T-10b contract-simulation evidence

Synthetic logs from the handover frontend contract-simulation work. All data is mock
data produced against the in-memory fetch-level test double in
`packages/core/collab/testing/contract-mock.ts`; nothing here is output from a running
T-10a backend.

| File | Content |
|---|---|
| `core-collab-tests.log` | `pnpm --filter @multica/core exec vitest run collab` (5 files / 44 tests passed) |
| `views-handovers-tests.log` | `pnpm --filter @multica/views exec vitest run handovers` (3 files / 22 tests passed) |
| `core-routes-tests.log` | path/route/icon/diagnostic parity tests (14 files / 173 tests passed) |
| `core-tests.log` | `pnpm --filter @multica/core exec vitest run collab paths` (14 files / 160 tests passed) |
| `views-tests.log` | views handoff, layout, search, editor, locale regression run (155 files / 3186 tests passed) |
| `typecheck-core.log`, `typecheck-views.log`, `typecheck-web.log` | package typechecks (passed) |
| `typecheck-root.log` | root typecheck; only pre-existing desktop main-process errors remain |
| `lint-root.log` | root lint (passed) |
| `contract-mock-simulation.json` | create -> list -> partial accept -> full accept -> detail exchange with request headers/bodies, responses, audit events and notifications from the mock |

Joint integration with T-10a (`@10b-J`) has not been executed: no T-10a server is
available and no database snapshot or UI screenshot was produced. No user-visible
screenshot/GIF is attached; UI behavior is verified through component integration
tests with the real API client, query client and views against the fetch-level mock.
