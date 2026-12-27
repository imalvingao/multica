# Handover UI (collab v1 contract, adapted to T-10a)

Frontend implementation of the handover slice described in `docs/collab-v1-contract.md`.
This change ships the client data layer, contract test double, shared views, web/desktop
routes, sidebar badge, translations and opt-in live joint integration tests. It is
adapted to the handover endpoints delivered by T-10a (`d6df71a19`, merged in
`4778ba675`).

## Delivered

### Core (`@multica/core/collab`)

- `schema.ts` — lenient Zod schemas and parsers for the T-00b envelopes, handover
  records, receiver decisions, reminders and template configuration. Unknown statuses
  degrade to `unknown`; UI-consumed JSON is parsed through `parseWithFallback`.
- `api.ts` — adapters for `GET/POST /api/collab/v1/handovers`,
  `GET /api/collab/v1/handovers/{id}`, `POST /api/collab/v1/handovers/{id}/decide`,
  `GET /api/collab/v1/templates` and `GET /api/collab/v1/requirements/{id}` (role
  assignments), including `X-Tenant-ID`, `Idempotency-Key` and `If-Match` headers.
  List queries use the server-side `view=all|pending|initiated`, `status`,
  `subject_kind`/`subject_id` and `active` filters.
- `logic.ts` — list partitioning (pending for me / initiated by me), allowed-action
  derivation (server `allowed_actions` preferred), receiver row derivation, draft
  validation, search/sort, in-flight subject lookup, template config extraction and
  role-based receiver resolution (`mergeRoleUsersIntoConfig`).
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
  (state change, baseline edit, receiver changes). When the effective template scopes
  receivers by `roles`, the panel reads the requirement's role assignments and merges
  the matching users into the dialog candidates before creating the handover.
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

- List tabs use the T-10a server-side `view=all|pending|initiated` filter; search and
  sort remain client-side over loaded pages (page size 50 with cursor pagination). The
  sidebar badge uses `view=pending&limit=100`; the subject in-flight lookup uses
  `active=true` with subject filters.
- Template handover configuration is read as `GET /templates?view=effective&type=<slug>`
  and extracted from `edges[]` entries with `handover_required: true` and
  `receiver_scope` (`kinds`, `roles`, `user_ids`). The adapter also accepts the older
  normalized `handover`/`handover_config` shapes for the contract test double.
- When a template restricts receivers via `roles`, the effective template response
  only names the roles. The panel resolves concrete users from the requirement's
  `roles` assignments (`GET /requirements/{id}`) and merges users of allowed roles
  into the dialog candidates. `receiver_scope.user_ids` is still enforced server-side.
- Receiver scope validation errors surface as `400 INVALID_FIELD` with
  `field=receivers`; the client maps them to the receiver-scope message. Permission
  errors such as `403 DENIED` and lock/conflict errors (`409 HANDOVER_LOCKED`,
  `409 REV_CONFLICT`) are surfaced from the response.
- Remind rate limiting returns `429 RATE_LIMIT` on the T-10a server (the handover
  doc table lists `RATE_LIMITED`); both codes are mapped to the rate-limit message.
- The T-10a slice has no handover `PATCH` / receiver-edit route and no `/baselines`
  route yet. Receivers are frozen at creation; the UI does not expose in-place
  receiver editing and shows in-flight lock entries disabled. Baseline lock is
  verified through requirement PATCH/transition/archive rejection while in flight.
- The detail view tolerates both the extended read model (subject, receivers,
  decisions, reminders, timestamps) and minimal samples; missing fields render empty
  states instead of failing.
- Handover routes require authentication and a workspace; restricted guests are
  redirected by the dashboard guard and do not see the sidebar entry.

## Verification

| Check | Command | Result |
|---|---|---|
| Core collab tests | `pnpm --filter @multica/core exec vitest run collab` | 5 files / 51 tests passed, 1 live file skipped without env |
| Handover views tests | `pnpm --filter @multica/views exec vitest run handovers` | 3 files / 22 tests passed, 1 live file skipped without env |
| Core live joint tests (`@10b-J`) | `pnpm exec vitest run packages/core/collab/handover.live.integration.test.ts` | 5 tests passed against isolated T-10a harness |
| UI live joint tests (`@10b-J`) | `pnpm --filter @multica/views exec vitest run handovers/handovers.live.integration.test.tsx` | 4 tests passed against isolated T-10a harness |
| Core routes/diagnostics | `pnpm --filter @multica/core exec vitest run paths consistency route-icons diagnostics` | 14 files / 173 tests passed |
| Views regression set | `pnpm --filter @multica/views exec vitest run handovers layout/v1-sidebar.test.tsx search editor locales` | 155 files / 3186 tests passed |
| Typecheck (core/views/web) | `pnpm --filter @multica/core typecheck`, `... @multica/views typecheck`, `... @multica/web typecheck` | passed |
| Root lint | `pnpm lint` | passed (0 errors; existing warnings) |
| UI checks | `pnpm check:ui-tokens`, `pnpm check:ui-motion` | passed |

The root `pnpm typecheck` currently reports only pre-existing desktop main-process
errors (`cli-bootstrap.ts`, `updater.ts`). The full `@multica/core` suite passes
(352 files / 4876 tests, 1 skipped). The full `@multica/views` suite has 4 failures in
unrelated files untouched by this slice (`layout/dashboard-layout.v1-toggle`,
`layout/route-icon-components` ArrowLeftRight icon body,
`onboarding/steps/cli-install-instructions`,
`runtimes/components/connect-remote-dialog`); all handover/locale regression tests
pass.

## Not included / cross-slice limits

- The server implementation of the handover endpoints is owned by T-10a and is not
  modified here.
- Baseline editing routes are outside the T-10a handover slice; the live run verifies
  requirement fields/values, transition and archive lock rejection instead of a
  `/baselines` endpoint.
- User-facing documentation under `apps/docs/content/docs`: no existing page covers
  this unreleased slice, and the routes are not usable until the server endpoints
  ship. Add all-locale docs when the feature becomes available to users.

Evidence, including the retained contract-simulation logs and the new live joint
request/response log, database snapshots and report, is stored in
`docs/evidence/t-10b/`.
