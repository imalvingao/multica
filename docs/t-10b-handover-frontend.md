# Handover UI (collab contract v0.1)

Frontend implementation of the handover slice described in `docs/collab-v1-contract.md`
(contract v0.1). This change ships the client data layer, contract test double, shared
views, web/desktop routes, sidebar badge and translations. The server-side handover
endpoints are out of scope for this change; joint integration is tracked separately.

## Delivered

### Core (`@multica/core/collab`)

- `schema.ts` — lenient Zod schemas and parsers for the T-00b envelopes, handover
  records, receiver decisions, reminders and template configuration. Unknown statuses
  degrade to `unknown`; UI-consumed JSON is parsed through `parseWithFallback`.
- `api.ts` — adapters for `GET/POST /api/collab/v1/handovers`,
  `GET /api/collab/v1/handovers/{id}`, `POST /api/collab/v1/handovers/{id}/decide`
  and `GET /api/collab/v1/templates`, including `X-Tenant-ID`, `Idempotency-Key` and
  `If-Match` headers.
- `logic.ts` — list partitioning (pending for me / initiated by me), allowed-action
  derivation (server `allowed_actions` preferred), receiver row derivation, draft
  validation, search/sort, in-flight subject lookup and template config extraction.
- `queries.ts` / `mutations.ts` — TanStack Query options, cache invalidation and
  pending-badge count hook.
- `testing/contract-mock.ts` — fetch-level in-memory implementation of the v0.1
  contract used by the contract-simulation tests. It enforces envelopes,
  idempotency (replay and `KEY_REUSED`), `If-Match` / `REV_CONFLICT`, receiver scope,
  the in-flight lock (`HANDOVER_LOCKED`), state transitions, audit events and
  notification stubs. It is a test double, not the production server.

### Views (`@multica/views/handovers`)

- `handover-management-page.tsx` — list with "Pending for me" / "Initiated by me"
  tabs, status filter, search, sort, refresh, pagination, row actions and empty /
  loading / error / forbidden states.
- `handover-detail-page.tsx` — detail view with in-flight / terminal banners,
  overview, receiver decisions, reminders, server-authoritative action buttons,
  not-found / forbidden / load-error handling and refresh after conflicts.
- `subject-handover-panel.tsx` — subject-side panel: template config read, create
  action, in-flight lock notice and workflow entries disabled while in flight
  (state change, baseline edit, receiver changes).
- `components/handover-action-dialog.tsx` — accept / reject / remind / revoke flow
  with required reason where applicable, `REV_CONFLICT` refresh prompt, error
  mapping and stable `Idempotency-Key`.
- `components/create-handover-dialog.tsx` — receiver selection limited to template
  candidates, target state selection, comment, validation and `HANDOVER_LOCKED`
  refresh path.
- `components/pending-badge.tsx` — localized count badge (`99+` overflow, hidden at 0).
- `components/receiver-list.tsx`, `components/status-badge.tsx`, `errors.ts`,
  `format.ts`, `hooks.ts` — shared rendering, error text mapping and scope/lock hooks.

### Routes and entry points

- Web: `apps/web/app/[workspaceSlug]/(dashboard)/handovers/page.tsx` and
  `apps/web/app/[workspaceSlug]/(dashboard)/handovers/[id]/page.tsx`.
- Desktop: `handovers` and `handovers/:id` in `apps/desktop/src/renderer/src/routes.tsx`
  with `apps/desktop/src/renderer/src/pages/handover-detail-page.tsx`.
- Navigation: `paths.workspace().handovers()` / `handoverDetail(id)` in
  `packages/core/paths/paths.ts`, route metadata/icons, link handling, search keywords,
  diagnostics route templates and the sidebar entry with pending badge
  (`packages/views/layout/v1-sidebar.tsx`).
- Translations: all 9 locales under `packages/views/locales/<locale>/handovers.json`
  plus `layout.nav.handovers`.

## Contract interpretations and limits

- Contract v0.1 has no server-side filter for pending or initiator; list tabs, status
  filter, search and sort are computed client-side from loaded pages (page size 50
  with cursor pagination). The sidebar badge and subject in-flight lock inspect the
  first list page (limit 100).
- Template handover configuration is read from `GET /templates` and falls back to an
  unconfigured default when absent. In the fallback there is no receiver directory, so
  creation is blocked by draft validation until the server provides configuration.
- Since contract v0.1 does not pin the exact master-data shape for handover template
  configuration or the out-of-scope receiver error code, the client accepts the
  normalized shapes in `logic.ts` and maps the documented receiver validation codes
  (`INVALID_FIELD` on `receivers`, plus permission/role errors). Server-side scope
  rejection is surfaced from the response.
- The detail view tolerates both the extended read model (subject, receivers,
  decisions, reminders, timestamps) and the minimal T-00b sample; missing fields render
  empty states instead of failing.
- Handover routes require authentication and a workspace; restricted guests are
  redirected by the dashboard guard and do not see the sidebar entry.

## Verification

| Check | Command | Result |
|---|---|---|
| Core collab tests | `pnpm --filter @multica/core exec vitest run collab` | 5 files / 44 tests passed |
| Handover views tests | `pnpm --filter @multica/views exec vitest run handovers` | 3 files / 22 tests passed |
| Core routes/diagnostics | `pnpm --filter @multica/core exec vitest run paths consistency route-icons diagnostics` | 14 files / 173 tests passed |
| Views regression set | `pnpm --filter @multica/views exec vitest run handovers layout/v1-sidebar.test.tsx search editor locales` | 155 files / 3186 tests passed |
| Typecheck (core/views/web) | `pnpm --filter @multica/core typecheck`, `... @multica/views typecheck`, `... @multica/web typecheck` | passed |
| Root lint | `pnpm lint` | passed (0 errors; existing warnings) |
| UI checks | `pnpm check:ui-tokens`, `pnpm check:ui-motion` | passed |

The root `pnpm typecheck` and the full `pnpm test` run currently report pre-existing
failures in desktop update/updater tests, a desktop layout tenant-notice test and a
web landing download test; none touch the files added by this change.

## Not included

- The server implementation of the handover endpoints and joint end-to-end
  integration with a running server.
- User-facing documentation under `apps/docs/content/docs`: no existing page covers
  this unreleased slice, and the routes are not usable until the server endpoints
  ship. Add all-locale docs when the feature becomes available to users.

Synthetic contract-simulation logs are stored in `docs/evidence/t-10b/`.
