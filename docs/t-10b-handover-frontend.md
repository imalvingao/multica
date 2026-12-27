# Handover UI (collab v1 contract, adapted to T-10a)

Frontend implementation of the handover slice described in `docs/collab-v1-contract.md`.
This change ships the client data layer, contract test double, shared views, web/desktop
routes, sidebar badge, translations and opt-in live joint integration tests. It is
adapted to the handover endpoints delivered by T-10a (`d6df71a19`, merged in
`4778ba675`).

- Round 2 (`ba65d2365`) fixed the two architecture review blockers: receiver candidates
  are computed per selected target edge, and restricted receiver kinds (agent-only /
  user-only / role-only edges) expose a canonical UUID entry path with server
  validation retained.
- Round 3 (`c8704f27a`) merges the T-02b requirement collaboration pages (last source
  commit `0e4725e8c`, history preserved), mounts `SubjectHandoverPanel` on the
  requirement detail page, and fixes D-03 through D-08 from the second review (`1f38f10e6`
  makes the live lock-race case satisfy the required comment; `51f175887` stabilizes
  live UI waits for cold-start runs).
- Round 4 (`40fb4b9aa` for the first N-01/N-02 pass, completed in `3b2427bb3`) fixes
  the two P2 items from the third product review (N-01, N-02) and the two QA re-review
  findings (D-09, D-10): an empty `allowed_actions` under an in-flight handover lock is
  treated as a temporary lock rather than missing permission on both the panel and the
  requirement detail page header, unwired workflow entries are omitted unless the host
  provides a handler, and wired entries are disabled with an explicit reason for
  read-only actors. The earlier wording that all three lock entries were always shown on
  the requirement detail page was inaccurate and is corrected in this document.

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
  derivation (server `allowed_actions` preferred, but unknown/terminal statuses never
  expose actions), receiver row derivation, draft validation, search/sort, in-flight
  subject lookup, template config extraction per handover-required edge and per-target
  receiver option resolution (`receiverOptionsForTarget`). Role assignments are resolved
  into `role_users` by `mergeRoleUsersIntoConfig` without flattening them into
  `users` / `user_ids`; the server applies roles ∩ user_ids for each target edge and
  disallows agents whenever either restriction is present.
- `logic.ts` — `validateReceiverScope` takes the selected `to_state`, rejects malformed
  or uppercase receiver UUIDs (`invalid_id`), rejects kinds not allowed by that edge,
  rejects agents on restricted edges, and refuses empty intersections instead of
  falling back to unrestricted candidates.
- `logic.ts` — each target edge carries `comment_required` parsed from
  `edges[].comment_required` (also accepts the older `requires_comment` spelling in
  normalized configs). `commentRequiredForTarget(config, toState)` resolves the
  requirement for the selected edge, and `validateHandoverDraft` returns
  `errors.comment = "required"` when the selected edge requires a comment and the draft
  comment is blank.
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
  action, in-flight lock notice and workflow entries disabled while in flight. The host
  passes `canInitiate`, `canWrite`, `archived` and `handoverLocked`; when `canInitiate`
  is false the panel disables Start and shows a visible reason
  (`data-slot="handover-no-permission-hint"`, `subject.no_permission`) only when the
  subject is neither locked nor archived. In-flight locks and archive/read-only states
  already have their own notices, so they suppress the permission hint instead of
  misreporting a permission failure. The `Workflow actions` section renders only when
  the host supplies at least one handler: `Change state` requires `onChangeState`,
  `Edit baseline` requires `onEditBaseline`, and `Delete receivers` requires
  `onDeleteReceivers`. Every rendered entry is disabled while locked or when
  `canWrite={false}`; locked entries show their lock hints, while a read-only actor
  (`canWrite={false}`, not locked, not archived) sees the localized
  `handover-workflow-no-permission-hint` (`subject.no_write_permission` in all nine
  locales) and the disabled entries reference it through `aria-describedby`. When the
  effective template scopes receivers by `roles`, the panel reads the requirement's
  role assignments and merges them into per-target scope data before creating the
  handover. Start is also disabled while role resolution is loading or failed, and when
  the config has no usable handover edge for the current state (`handover-no-edge-hint`);
  role load failures show `handover-roles-error` with Retry. `onHandoverCreated` lets
  the host refetch after a successful create.
- `components/create-handover-dialog.tsx` — per-edge receiver candidates (role ∩
  user_ids), target state selection that clears the previous selection, manual draft,
  touched/validation state and error state when switching edges, canonical lowercase
  UUID manual entry for restricted kinds without a fixed candidate list (with
  `isImeComposing` guard on Enter), comment, validation and `HANDOVER_LOCKED` refresh
  path. On a `comment_required` target edge the comment label switches to
  `Comment (required)`, the textarea sets `aria-required`, and a blank comment is
  blocked locally with `data-slot="comment-required-error"` before any request is sent.
  The dialog always shows the receiver freeze notice
  (`data-slot="receivers-frozen-hint"`). The server remains authoritative for receiver
  scope and comment validation; the client never widens the configured scope.
- `components/handover-action-dialog.tsx` — accept / reject / remind / revoke flow
  with required reason where applicable, `REV_CONFLICT` refresh prompt, error
  mapping and stable `Idempotency-Key`.
- `components/pending-badge.tsx` — localized count badge (`99+` overflow, hidden at 0).
- `components/receiver-list.tsx`, `components/status-badge.tsx`, `errors.ts`,
  `format.ts`, `hooks.ts` — shared rendering, error text mapping and scope/lock hooks.
  `errors.ts` maps `INVALID_FIELD` with `field=comment` to
  `errors.invalid_comment`, and maps only the official `RATE_LIMIT` error code.

### Requirement collaboration pages (merged from T-02b in Round 3)

The requirement list, create and detail pages plus their shared transition dialog and
nine-locale `collab.json` resources are included in this branch via merge commit
`c8704f27a` (parent `0e4725e8c`). The detail page
(`packages/views/collab/requirement-detail-page.tsx`) mounts `SubjectHandoverPanel`
with:

- `subject={{ kind: "requirement", id: requirement.id }}`
- `projectId` only when the requirement uses project scope
- `subjectType={requirement.type || null}` and `currentState={requirement.state}`
- `canInitiate={canWrite}` and `canWrite={canWrite}`, where `canWrite` is the effective
  capability derived from the requirement envelope's allowed actions (`update` or
  `transition`). Guests and read-only actors receive an empty action list and therefore
  cannot start or change state (`handover-no-permission-hint` and
  `handover-workflow-no-permission-hint` are shown, Start and the rendered
  `Change state` entry are disabled, and `Change state` does not open the transition
  dialog).
- `archived={requirement.archived}` and
  `handoverLocked={requirement.handover_locked || requirement.in_flight}` so the panel
  keeps the lock/archive notices and does not show the permission hints. The page header
  computes `handoverLocked` the same way and `readOnly = !authorized && !handoverLocked`;
  the `Read only` badge and `View only` alert render only when `readOnly`, so an active
  handover lock (`allowed_actions: []`) is not misreported as a read-only actor.
- `onChangeState` opening the host transition dialog and `onHandoverCreated` refetching
  the requirement so the in-flight lock is reflected immediately

The old duplicate top-of-page handover alerts were removed; the panel now owns the
in-flight notice and locked workflow entries. The host does not wire
`onEditBaseline` / `onDeleteReceivers` because the current T-02b page has no baseline
edit or receiver deletion actions. Since Round 4 the panel omits entries whose handlers
are absent, so the mounted page only shows the real `Change state` entry (disabled while
locked or read-only) instead of clickable no-op buttons. `transition-dialog.tsx` applies
server `INVALID_FIELD` errors with `field=comment` to the comment field
(`issues.comment`).

### Routes and entry points

- Web: `apps/web/app/[workspaceSlug]/(dashboard)/handovers/page.tsx` and
  `apps/web/app/[workspaceSlug]/(dashboard)/handovers/[id]/page.tsx`, plus the
  requirement collaboration routes under `apps/web/app/[workspaceSlug]/(dashboard)/collab`.
- Desktop: `handovers` and `handovers/:id` in `apps/desktop/src/renderer/src/routes.tsx`
  with `apps/desktop/src/renderer/src/pages/handover-detail-page.tsx`, plus the merged
  requirement pages.
- Navigation: `paths.workspace().handovers()` / `handoverDetail(id)` in
  `packages/core/paths/paths.ts`, route metadata/icons, link handling, search keywords,
  diagnostics route templates and the sidebar entry with pending badge
  (`packages/views/layout/v1-sidebar.tsx`).
- Translations: all 9 locales under `packages/views/locales/<locale>/handovers.json`
  plus `layout.nav.handovers`; the merged collab pages use
  `packages/views/locales/<locale>/collab.json`.

## Contract interpretations and limits

- List tabs use the T-10a server-side `view=all|pending|initiated` filter; search and
  sort remain client-side over loaded pages (page size 50 with cursor pagination). The
  sidebar badge uses `view=pending&limit=100`; the subject in-flight lookup uses
  `active=true` with subject filters.
- Template handover configuration is read as `GET /templates?view=effective&type=<slug>`
  and extracted from each `edges[]` entry with `handover_required: true`, its own
  `comment_required`, and its own `receiver_scope` (`kinds`, `roles`, `user_ids`); each
  handover-required edge is kept as a distinct target (`to_state` + scope) rather than
  merging edges that share the same source state. The adapter also accepts the older
  normalized `handover`/`handover_config` shapes for the contract test double.
- Receiver candidates are computed only for the selected target edge. When both
  `roles` and `user_ids` are present the candidate set is their intersection; an empty
  intersection stays empty. When the template restricts kinds to `agent` with no
  role/user restriction, or to `user` without fixed candidates, or to role-only
  edges, the dialog offers a canonical lowercase UUID input for the allowed kind and
  still submits through the server, which validates scope (`400 INVALID_FIELD`,
  `field=receivers`). Switching target state clears the previous selection, manual
  input, comment-touched state and prior errors.
- When a template restricts receivers via `roles`, the effective template response
  only names the roles. The panel resolves concrete users from the requirement's
  `roles` assignments (`GET /requirements/{id}`) into per-target `role_users` without
  flattening them into `user_ids`; the server enforces roles ∩ user_ids.
- Receiver scope validation errors surface as `400 INVALID_FIELD` with
  `field=receivers`; the client maps them to the receiver-scope message. Comment
  validation errors surface as `400 INVALID_FIELD` with `field=comment` (the server
  checks the comment before receivers for `approved -> closed`); the client maps both
  the create dialog and requirement transition server error to the localized comment
  required message. Permission errors such as `403 DENIED` and lock/conflict errors
  (`409 HANDOVER_LOCKED`, `409 REV_CONFLICT`) are surfaced from the response.
- Remind rate limiting returns the official `429 RATE_LIMIT` code
  (`docs/collab-v1-contract.md:117`); the `RATE_LIMITED` mention at line 680 is a
  documentation erratum. Only `RATE_LIMIT` is mapped (D-06): no compatibility claim is
  made for `RATE_LIMITED`.
- Handover statuses outside the known schema values degrade to `unknown`, and
  `allowedActionsForHandover` returns no actions for unknown or terminal statuses even
  when the server sent a non-empty `allowed_actions` list.
- The T-10a slice has no handover `PATCH` / receiver-edit route and no `/baselines`
  route yet. Receivers are frozen at creation; the create dialog shows the freeze
  notice, the UI does not expose in-place receiver editing, and rendered workflow
  entries are disabled while in flight. Any workflow entry whose handler is absent is
  omitted, including `Change state` when `onChangeState` is not supplied; on the
  requirement detail page the baseline and receiver entries have no host handlers, so
  unbacked actions are not presented as clickable controls. Baseline lock is verified
  through requirement PATCH/transition/archive rejection while in flight.
- The detail view tolerates both the extended read model (subject, receivers,
  decisions, reminders, timestamps) and minimal samples; missing fields render empty
  states instead of failing.
- Handover routes require authentication and a workspace; restricted guests are
  redirected by the dashboard guard and do not see the sidebar entry. Guest initiation
  is rejected by the server (`403 DENIED`); hosts that know the actor lacks initiate
  rights pass `canInitiate={false}` and read-only hosts also pass `canWrite={false}` so
  wired workflow entries are disabled with a visible reason. The requirement detail
  page derives both from the effective requirement allowed actions and treats an empty
  action list as a temporary lock when `handover_locked`/`in_flight` is set.
  Locked and archived requirements also return an empty action list, so the page keeps
  `Read only`/`View only` for actual read-only or archived states and reserves the
  permission hint for actual missing write permission.
- `approved -> closed` validation order on the server checks the comment before
  receivers; archived defaults to admin. Local validation blocks missing required
  comments before submission and the client surfaces server errors on the matching
  field.

## Round 2 rectification (architecture review blockers)

- Blocker 1 — legal receiver kinds had no selection path (P2-HO-01/03). The dialog now
  computes candidates per selected target edge and offers a canonical lowercase UUID
  input for allowed kinds without fixed candidates (agent-only, user-only, role-only).
  The input validates canonical UUID shape and scope client-side, and the server still
  validates the submitted receivers. Live tests use formal templates created and
  activated through the API and create handovers through the mounted UI, then verify
  the persisted receiver in `GET /handovers/{id}`.
- Blocker 2 — scope calculation merged same-source edges and unioned roles with
  `user_ids` (P2-HO-03). `readHandoverConfigFromTemplate` now keeps each
  handover-required edge as its own target scope; `receiverOptionsForTarget` intersects
  role members with `user_ids`, forbids agents when `roles` or `user_ids` is present,
  never degrades an empty intersection to unrestricted candidates, and the dialog
  clears selection and manual input when the target changes. The live scenario covers
  an approved requirement with `closed` (owner {lead, member} ∩ {member, guest} →
  member only) and `returned` (reviewer {guest} → guest only): selecting `closed`
  shows only member, switching to `returned` clears it and shows only guest, and a
  UI-created handover persists the guest receiver.
- Additional hardening: `Start` is disabled while requirement roles load or fail, or
  when no usable handover edge exists for the current state; unknown handover statuses
  ignore non-empty server `allowed_actions`. Round 2 incorrectly claimed both
  `RATE_LIMIT` and `RATE_LIMITED` were mapped; Round 3 corrects this to the official
  `RATE_LIMIT` only (D-06).

## Round 3 rectification (second review: D-01..D-08)

All Round 3 implementation commits retain prior history on the task branch. The
implementation code for D-01/D-02 remains from Round 2 and is re-verified by the
Round 3 targeted and live suites.

| ID | Review requirement | Resolution | Code / tests |
|---|---|---|---|
| D-01 | Architecture blocker 1 / product F-03①: `kinds`-only templates had no candidates and legal users/agents could not be selected | Retained per-edge candidate builder; kinds without fixed candidates get canonical UUID manual entry, validated locally and by the server. Reinforced by live UI agent-only, user-only and role-scoped scenarios. | `packages/core/collab/logic.ts`, `packages/views/handovers/components/create-handover-dialog.tsx`, `packages/core/collab/logic.test.ts` (`offers manual canonical UUID entry...`), live UI tests `T-10-C03 @10b-J` agent-only and user-only cases |
| D-02 | Architecture blocker 2: same-source multi-target edges merged; roles and `user_ids` unioned | Retained distinct per-target edges and `roles ∩ user_ids`; agent forbidden on restricted edges; empty intersection never falls back. | `logic.ts` `readHandoverConfigFromTemplate` / `receiverOptionsForTarget` / `validateReceiverScope`, `logic.test.ts` (`keeps each handover-required template edge...`, `computes candidates per selected edge...`), live UI multi-target test |
| D-03 | Blocker P1 / product F-01: requirement detail page did not mount `SubjectHandoverPanel` | Merged T-02b context `0e4725e8c` in `c8704f27a`; detail page mounts the panel with scope/type/state/canInitiate/handlers, removes duplicate top alerts, and refetches on create. Page-level unit and live tests cover start → in-flight locks → open handover. | `packages/views/collab/requirement-detail-page.tsx`, `requirement-detail-page.test.tsx` (`starts a handover from the mounted requirement detail panel...`), live UI `T-10-C03/F-01 @10b-J` |
| D-04 | Blocker P1 / product F-02: `edges[].comment_required` unread; no local validation; `field=comment` unmapped | Template parser/normalizer read per-edge `comment_required`; draft validation emits `comment: "required"`; create dialog shows required label/aria/local error; `INVALID_FIELD field=comment` maps to localized comment message in create and transition dialogs; live + integration tests cover local block and server 400. | `packages/core/collab/logic.ts`, `logic.test.ts` (`reads comment_required per target edge...`), `create-handover-dialog.tsx`, `errors.ts`, `transition-dialog.tsx`, `handovers.integration.test.tsx` (`requires a comment on a comment_required target edge...`, `maps the official RATE_LIMIT...`), live UI required-comment case |
| D-05 | P2 regression introduced in Round 2: `ArrowLeftRight` icon lacked `.icon-body`, failing `layout/route-icon-components.test.tsx` | Rebuilt the arrow silhouette paths in `drawings.mjs` and regenerated `glyphs.ts` / icon exports with `pnpm --filter @multica/ui icons`. | `packages/ui/icons/drawings/drawings.mjs`, `glyphs.ts`, `index.ts`; `layout/route-icon-components.test.tsx` 28 passed, `@multica/ui` icon tests 305 passed |
| D-06 | Only official `RATE_LIMIT` is mapped; no compatibility claim for `RATE_LIMITED` | Removed the `RATE_LIMITED` branch from `errors.ts`; integration test now proves `RATE_LIMIT` mapping only; docs corrected. | `packages/views/handovers/errors.ts`, `handovers.integration.test.tsx` |
| D-07 | P3 / product F-05: host must pass `canInitiate`; creation dialog needs receiver freeze notice | Host passes effective write capability (`update`/`transition`), panel shows reason when false; integration test asserts no-permission hint; create dialog always shows `receivers-frozen-hint` in all locales; detail-page test covers no-write host. | `subject-handover-panel.tsx`, `requirement-detail-page.tsx`, `create-handover-dialog.tsx`, 9 locale `handovers.json`, `requirement-detail-page.test.tsx` (`disables handover initiation with a reason...`), `handovers.integration.test.tsx` (`disables Start with a reason...`) |
| D-08 | P3 test robustness: live UI cold-start waits for dialog unmount / stable assertions | Added `configure({ asyncUtilTimeout: 5000 })`, a `waitForDialogClosed()` helper used after create/cancel paths, and `waitFor` on locked-entry state after race refresh in the live UI suite; rerun clean + two repeats all pass. | `packages/views/handovers/handovers.live.integration.test.tsx` (`51f175887`) |

## Round 4 rectification (third product review + QA re-review: N-01, N-02, D-09, D-10)

| ID | Review requirement | Resolution | Code / tests |
|---|---|---|---|
| N-01 | In the real in-flight state the server returns an empty `allowed_actions`; the page turned that into `canInitiate=false` and showed the “no permission to start a handover” hint, misreporting a lock as missing permission | `SubjectHandoverPanel` accepts `archived` and `handoverLocked`; `locked` is true when the host marks a lock or the lock query is locked/loading, and `handover-no-permission-hint` renders only when `!canInitiate && !locked && !archived`. The requirement detail page passes `archived={requirement.archived}` and `handoverLocked={requirement.handover_locked || requirement.in_flight}`. Lock and archive keep their own notices. | `packages/views/handovers/subject-handover-panel.tsx`, `packages/views/collab/requirement-detail-page.tsx`, `requirement-detail-page.test.tsx` (in-flight with `allowed_actions: []`, archive with empty actions, read-only guest still gets the hint), `handovers.integration.test.tsx` (`does not show the no-permission hint when a lock or archive blocks initiation`), live UI detail-page assertions |
| N-02 | Unwired `onEditBaseline` / `onDeleteReceivers` rendered as clickable no-op buttons when not locked | Implemented option A: workflow entries are rendered only when the host provides the corresponding handler (`Change state` → `onChangeState`, baseline → `onEditBaseline`, receivers → `onDeleteReceivers`); the section itself is omitted when no handler exists. The requirement detail page wires only `onChangeState`, so it renders only the real `Change state` entry; host-provided panels still render and lock all three entries. | `packages/views/handovers/subject-handover-panel.tsx`, `requirement-detail-page.test.tsx` (page shows no baseline/receiver buttons or hints; only `Change state` locks), `handovers.integration.test.tsx` (`omits workflow entries when the host does not provide handlers`), live UI detail-page assertions |
| D-09 | QA re-review: with `allowed_actions: []` under an in-flight lock, `authorized` became false so the detail page header showed `Read only` and the `View only` write-access alert alongside the panel permission hint. A temporary lock must not be presented as missing permission; page-level and live tests must cover locked and archived empty-action responses. | `requirement-detail-page.tsx` derives `handoverLocked = requirement.handover_locked || requirement.in_flight` and `readOnly = !authorized && !handoverLocked`; the header `Read only` badge and `View only` alert render only when `readOnly`, so an active lock is not shown as a read-only actor while archived or genuinely read-only states still are. The panel receives `handoverLocked` and suppresses permission hints during the lock. The page test server clears the envelope actions after handing over, and tests assert the locked state has no `Read only`, `View only`, permission hints or read-only description; archived requirements still show `View only` with actions disabled. The live UI suite adds locked-page assertions and an archived requirement page case (`T-10-C03/D-09`). | `packages/views/collab/requirement-detail-page.tsx`, `requirement-detail-page.test.tsx` (`shows the in-flight handover notice and locked entries on the detail page`, `starts a handover...`, `does not report missing permission for an archived requirement with empty allowed actions`), `handovers.live.integration.test.tsx` (locked detail-page assertions and archived requirement page test) |
| D-10 | QA re-review: read-only/guest users could still click `Change state`, `Edit baseline` and `Delete receivers`; `Change state` opened the transition dialog even though the header hid `Transition`. Unwired/no-op entries and read-only entries must be hidden or disabled with a reason. | The panel adds `canWrite` (default `true`), computes `entryDisabled = locked || !canWrite`, disables every rendered entry for read-only hosts, and shows `handover-workflow-no-permission-hint` (`subject.no_write_permission` in all nine locales) with `aria-describedby` when the host is read-only and neither locked nor archived. `Change state` is omitted unless `onChangeState` is provided. The requirement detail page passes `canWrite={canWrite}`, so read-only guests see a disabled `Change state` with an explicit reason and clicking it does not open the transition dialog. | `packages/views/handovers/subject-handover-panel.tsx`, 9 locale `packages/views/locales/*/handovers.json`, `packages/views/collab/requirement-detail-page.tsx`, `requirement-detail-page.test.tsx` (`disables handover initiation and workflow entries with a reason when the host has no write permission`), `handovers.integration.test.tsx` (`disables wired workflow entries and explains why for a read-only actor`), live archived page test |

Document correction: the Round 3 delivery note claimed the three locked entries
remained visible on the requirement detail page and described the wiring gap as a
future T-02b concern. In fact those two entries had no host action behind them and
looked clickable when idle. The first Round 4 pass (`40fb4b9aa`) removed the two
unbacked entries and the panel permission hint under lock, but the page header still
misread an empty action list as read-only and wired entries remained clickable for
read-only actors. The completed Round 4 commit (`3b2427bb3`) fixes those gaps (D-09,
D-10) rather than claiming the missing capabilities exist; the panel prop contract
still supports all handlers for hosts that implement the actions.

## Verification

Round 4 evidence is in `docs/evidence/t-10b/round4-*`. It was captured on 2026-12-27
against build commit `3b2427bb3636b5eb08371051de6bc33ca3eebe12` (`build_dirty: "0"`)
with an isolated PostgreSQL database (`collab_t10b_test`) that was dropped and
remigrated before the run. Round 1, Round 2 and Round 3 evidence remain unchanged for
traceability.

| Check | Command | Result |
|---|---|---|
| Views collab + handover tests | `pnpm --filter @multica/views exec vitest run collab handovers` | 9 files / 81 tests passed, 1 live file / 9 tests skipped without env (`round4-targeted-verbose.txt`) |
| Core live joint tests (`@10b-J`) | `pnpm exec vitest run packages/core/collab/handover.live.integration.test.ts` | 6 tests passed against isolated T-10a harness (`round4-live-core-joint-tests.txt`, report `round4-live-joint-test-report.json`) |
| UI live joint tests (`@10b-J`) | `pnpm --filter @multica/views exec vitest run handovers/handovers.live.integration.test.tsx` | 9 tests passed, plus 1 repeat run 9 passed (`round4-live-ui-joint-tests.txt`, `round4-live-ui-repeat-tests.txt`) |
| Full core suite | `pnpm --filter @multica/core test` | 354 files / 4942 tests passed, 1 file / 7 tests skipped (`round4-full-checks.txt`) |
| Full views suite | `pnpm --filter @multica/views test` | 918 files / 13188 tests passed, 1 file / 9 tests skipped; 3 failures in unrelated files untouched by this slice (`layout/dashboard-layout.v1-toggle`, `onboarding/steps/cli-install-instructions`, `runtimes/components/connect-remote-dialog`; `round4-views-full-tests.txt`) |
| Typecheck views | `pnpm --filter @multica/views typecheck` | passed (`round4-full-checks.txt`) |
| Root lint | `pnpm lint` | passed: 0 errors, 25 pre-existing warnings (UI 3, core 2, views 20; none in this slice's changed files) |
| UI checks | `pnpm check:ui-tokens`, `pnpm check:ui-motion` | clean (1751 source files) |
| Root typecheck | `pnpm typecheck` | only pre-existing desktop main-process errors remain (`apps/desktop/src/main/cli-bootstrap.ts`, `updater.ts`) |

Round 3 checks (including the route icon regression) remain recorded in
`docs/evidence/t-10b/round3-*`; Round 4 changed no icon files.

### Round 4 live joint evidence details (`@10b-J`)

- Harness health: `build_sha=3b2427bb3636b5eb08371051de6bc33ca3eebe12`,
  `build_dirty=0`, database `collab_t10b_test`, mode
  `isolated-simulated-identity` (`round4-harness-health.json`).
- Database before the run: all collab tables and `public.audit_event` zero
  (`round4-live-db-before.json`).
- Database after the core run plus the UI main run and 1 UI repeat: 26 handovers,
  28 recipients, 27 requirements, 43 events, 43 outbox rows, 46 notices, 17 templates,
  161 audit events (`round4-live-db-after.json`). The snapshot contains 2
  `detail page live handover` handovers (one per UI run), each with
  `to_state: "closed"`, receiver member `10000000-...-000000000013`, `created_by` the
  lead actor, and a locked requirement (`handover_locked: true`, `archived: false`);
  it also contains 12 locked requirements and 2 archived requirements (the archived
  requirement page cases).
- HTTP request/response log: 425 redacted entries covering the core and UI runs, with
  0 occurrences of `Bearer`, `sim:`, `password` or `authorization`
  (`round4-live-joint-http.jsonl`).
- N-01 / D-09 real-response evidence: 32 `GET /api/collab/v1/requirements/{id}`
  responses across 14 requirements returned `200` with `allowed_actions: []`,
  `handover_locked: true` and `archived: false`; 8 of those responses belong to the two
  detail-page live subjects (`round4-locked-requirement-responses.json`). The page and
  live UI assertions confirm the locked state shows no `Read only` badge, `View only`
  alert, read-only description, `handover-no-permission-hint` or
  `handover-workflow-no-permission-hint`, and only the rendered `Change state` entry is
  locked. Three archived requirement `GET` responses returned `allowed_actions: []`,
  `archived: true` and `handover_locked: false`
  (`round4-archived-requirement-responses.json`); the live archived page test confirms
  `Read only`/`View only` remain visible while `Start handover` and `Change state` are
  disabled and no permission or lock hints are shown.
- N-02 / D-10 real-page evidence: the mounted requirement detail page renders no
  `Edit baseline` / `Delete receivers` buttons or lock hints because the host does not
  provide those handlers; `Change state` is disabled while locked or for read-only
  actors, and a read-only actor sees `handover-workflow-no-permission-hint` and no
  transition dialog opens. The host-provided panel live scenario still renders and
  locks all three entries. Live UI tests cover list views/accept, subject panel create
  and lock, lock race, detail conflict refresh, formal multi-target role ∩ user_ids,
  agent-only manual UUID, user-only manual UUID, the requirement detail page flow, and
  the archived requirement page state.

### Round 3 live joint evidence details (`@10b-J`, retained)

- Harness health: `build_sha=51f175887f8aea172870df16b60830aa9dfe1731`,
  `build_dirty=0`, database `collab_t10b_test`, mode
  `isolated-simulated-identity` (`round3-harness-health.json`).
- Database before the run: all collab tables and `public.audit_event` zero
  (`round3-live-db-before.json`).
- Database after the core run plus the UI main run and 2 UI repeats: 34 handovers,
  36 recipients, 33 requirements, 53 events, 53 outbox rows, 56 notices, 20 templates,
  193 audit events (`round3-live-db-after.json`). The snapshot includes all three UI
  runs; for example it contains 3 `detail page live handover` handovers (one per UI
  run), each with `to_state: "closed"`, receiver member `10000000-...-000000000013`,
  `created_by` the lead actor, and a locked requirement (`handover_lock_id` set,
  `handover_locked: true` in the snapshot).
- HTTP request/response log: 528 redacted entries covering the core and UI runs, with
  0 occurrences of `Bearer`, `sim:`, `password` or `authorization`
  (`round3-live-joint-http.jsonl`).
- Required-comment negative cases from the live UI detail-page flow: requests at
  JSONL lines 239, 378 and 517 returned `400 INVALID_FIELD` with
  `field: "comment"` and `message: "a comment is required for this transition"`; the
  following requests at lines 241, 380 and 519 created the detail-page handovers with
  `comment: "detail page live handover"`.
- Live UI tests cover list views/accept, subject panel create and lock, lock race,
  detail conflict refresh, formal multi-target role ∩ user_ids, agent-only manual UUID,
  user-only manual UUID, and the requirement detail page flow (mount, required comment
  local + server 400, create, in-flight lock entries, `Open handover` navigation to
  `/acme/handovers/<id>`).

### How to rerun the live suites

Set the `COLLAB_E2E_*` variables documented at the top of the live test files against
an isolated harness exposing the T-10a collab v1 routes with simulated actor tokens
and a freshly migrated isolated PostgreSQL database, then run the two live commands
listed above. Evidence contains only synthetic fixture identifiers and no credentials.

## Not included / cross-slice limits

- The server implementation of the handover endpoints is owned by T-10a and is not
  modified here.
- Baseline editing and receiver deletion routes are outside the T-10a handover slice;
  the requirement detail page mounts the panel without `onEditBaseline` /
  `onDeleteReceivers` wiring because those host actions do not exist in the merged
  T-02b page. Since Round 4 the panel does not render entries whose handlers are
  absent, so the page exposes only the real `Change state` action (disabled while
  locked or read-only, with a visible reason for read-only actors). The live run
  verifies requirement fields/values, transition and archive lock rejection instead of
  a `/baselines` endpoint.
- User-facing documentation under `apps/docs/content/docs`: no existing page covers
  this unreleased slice, and the routes are not usable until the server endpoints
  ship. Add all-locale docs when the feature becomes available to users.

Evidence, including the retained contract-simulation logs, Round 1/Round 2 live joint
artifacts and Round 3/Round 4 artifacts, is stored in `docs/evidence/t-10b/`.
