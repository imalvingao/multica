# Collab v1 Story Slice (T-09b) Integration Record

- Task: I74-260 (T-09b, frontend story list/detail, evidence display, contract mock).
- Execution basis: REQ-MUL-002 v1.0 (platform history 3), ARCH-MUL-002 v1.0 (platform history 2), contract `docs/collab-v1-contract.md` v0.1 from branch `agent/mini/1ec4e3f9e55f` (not merged into the task branch).
- Date: 2026-12-27.
- Environment: local isolated worktree; no production database, no real credentials, no live backend.

## Implemented pages

- `/collab` and `/collab/stories` (web app and desktop route): story list with type/owner/state filters, cursor pagination, allowed-action gating, create dialog, story and main-issue links.
- `/collab/stories/:id` (web app and desktop route): story detail with type/state/owner/followers/epic/state linkage, iteration/release, solution references (including stale marker), acceptance criteria, custom fields, main issue / sub-issues / runs / dispatch / evidence / check records, edit/link/dispatch/archive flows with conflict and permission error handling.
- Shared modules: `packages/core/collab/*` (lenient schemas, API client, TanStack Query options/mutations, contract mock server), `packages/views/collab/*` (pages, form, shared badges/error text), 9-locale `collab` namespace and `layout.nav.collab`.

## Contract mock

- Implementation: `packages/core/collab/mock.ts` (`createCollabMockServer`).
- Enforces: response envelopes (`data`, `allowed_actions`, `trace_id`), list envelope (`items`, `next_cursor`, `trace_id`), `Idempotency-Key` requirement/replay/`KEY_REUSED`, `If-Match` parsing and `REV_CONFLICT`, cursor bound to filters/scope (`INVALID_FIELD field=cursor`), `401 UNAUTHENTICATED`, `403 DENIED` permission checks, `404 NOT_FOUND`, 204 archive, link/dispatch mutations, and request logging for evidence.
- Simulated scope: in-memory stories only (no PostgreSQL, no identity provider, no handover/gate/acceptance/event/audit slices). This is a contract mock, not a substitute for real backend integration.

## Automated verification executed

- `pnpm --filter @multica/core exec vitest run collab/collab.contract.test.ts paths/route-icons.test.ts paths/spaces.test.ts` — 3 files, 41 tests passed (contract mock/API suite: 17 tests).
- `pnpm --filter @multica/views exec vitest run collab/collab-pages.test.tsx locales/parity.test.ts locales/copy-hygiene.test.ts` — 3 files, 500 tests passed (page integration suite: 16 tests; locale parity/hygiene: 484 tests).
- `pnpm --filter @multica/views exec vitest run search/search-command.test.tsx search/search-command.visibility.test.tsx` — 2 files, 140 tests passed.
- `pnpm --filter @multica/views exec vitest run layout/panels/work-panel.test.tsx layout/global-shortcuts.chat.test.tsx` — 2 files, 65 tests passed.
- `pnpm --filter @multica/desktop exec vitest run src/renderer/src/routes.test.ts` — 1 file, 40 tests passed.
- `pnpm --filter @multica/core typecheck`, `pnpm --filter @multica/views typecheck`, `pnpm --filter @multica/web typecheck`, `pnpm --filter @multica/desktop exec tsc --noEmit` — passed.
- `pnpm lint` — passed (0 errors; pre-existing warnings only).
- `pnpm check:ui-tokens`, `pnpm check:ui-motion` — passed.
- Full `pnpm typecheck` failed only in `@multica/desktop` main-process files (`src/main/cli-bootstrap.ts:125`, `src/main/updater.ts:256`), outside this change set.

## Contract field assumptions requiring architect confirmation

The v0.1 contract summarizes story payloads at field-name level, so the implementation uses lenient Zod schemas (`packages/core/collab/schema.ts`) and reports these assumptions:

- Story response fields: `id`, `rev`, `code`, `title`, `description`, `type`, `state`, `state_label`, `epic_state`, `state_options[]`, `epic_id`/`epic`, `owner`, `followers`, `iteration_id`, `release_id`, `solution_refs[]`, `criteria[]`, `custom`, `links{issue,sub_issues,iteration,release}`, `runs[]`, `evidence[]`, `check_records[]`, `dispatch`, `allowed_actions`.
- List filters: `epic_id`, `type`, `owner_kind`, `owner_id`, `state`, `iteration_id`, `release_id`, plus list scope params; `limit` 1–500 default 50.
- Create body fields sent: `title`, `description`, `type`, `epic_id`, `owner`, `solution_refs`, `criteria`, `custom`, and body `scope` when a tenant/workspace context exists.
- PATCH story includes changed fields and optional `state`; archive uses `DELETE /stories/{id}` with `If-Match` and expects 204.
- Link body: `issue`, `iteration`, `release`, `primary`; dispatch body: `assignee`, `stage` (both treated as required).
- `allowed_actions` is read from the envelope, falling back to `story.allowed_actions` / `data.allowed_actions`; list allowed actions are read from top-level `allowed_actions` when present.

## Real backend integration status

- T-09a (I74-259, server agent) was still `todo` during this run; no real endpoint was available for integration.
- **Not yet verified**: real PostgreSQL/Go handler behavior, real identity/member/agent lookup data, real issue/run URL mapping, real event IDs, and the joint T-09a + T-09b scenario.
- Resume condition: T-09a implementation available and deployed in an isolated test environment; run the same list/detail/create/link/dispatch/archive flows against `/api/collab/v1`, capture desensitized request/response, and execute the joint scenario; then run QA re-verification.
