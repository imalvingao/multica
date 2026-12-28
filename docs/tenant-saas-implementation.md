# Multi-tenant SaaS (0.17.3.01) — Implementation Notes

Product label `0.17.3.01` is not a git branch/tag and does not change
`apps/desktop/package.json` or `apps/web/package.json` versions. Integration
branch: `feat/0.17.3.01-multitenant-saas`, which includes the merged frontend
branch `feat/0.17.3.01-frontend` (`3a7683551`, single PR to `main`).

## Delivered areas

- **C1 schema**: migrations `987_tenant_core`–`992_tenant_governance`,
  `993_tenant_constraints`, and concurrent index migrations `994`–`1020`.
  Every index migration is a single `CONCURRENTLY` statement registered in
  `cmd/migrate` cleanup maps. `cmd/migrate --to <version>` limits `up --to N`
  to versions `<= N` and `down --to N` to versions `> N`.
  Numbering note: the design sketch showed index migrations as `992+`, but
  repo lint requires unique numeric prefixes and single-statement concurrent
  index files, so indexes are numbered `994`–`1020` after the `993` boundary.
- **C2 authz kernel**: `internal/authz` (role/scope/epoch decisions, execution
  namespace builder/hash, self-grant/self-approval sentinels),
  `internal/tenantmigrate` runtime preflight (`MULTICA_TENANT_MODE` default
  `legacy`, fail-closed `dual`/`tenant`), `X-Tenant-ID` handling and task-token
  binding in middleware, immutable execution namespace snapshot.
- **C3 governance**: platform tenant lifecycle and admin assign/revoke/activate,
  migration reports/conflict resolution, tenant members/invitations/directory,
  audit events (append-only trigger) with platform content read-only access
  auditing, offboarding cascade and revocation, authz epoch invalidation.
- **C4 onboarding**: application state machine with email/phone verification,
  manual review approve/reject/resubmit, independent SMTP/SMS/log channels,
  TTL/single-use/attempt/resend/daily throttles, production guards, `/api/config`
  exposure. Tenant-purpose verification codes and throttles live in the dedicated
  `tenant_verification_code` and `tenant_verification_throttle` tables created by
  `1129_tenant_verification_storage`, with the lookup index from
  `1130_tenant_verification_code_lookup_idx`; the upstream `verification_code`
  table and its login/account-deletion/two-factor purposes are unchanged. Tenant
  code rows store only `code_hash`, with no plaintext code or upstream backfill,
  and writes reject purposes outside the four tenant purposes.
- **Contract alignment (frontend integration)**: `GET /api/invitations`
  envelope + tenant invitation accept/decline; `restricted_items` member list;
  single-member PATCH/admin-transfer responses; `GET /api/agents/{id}/transfers`;
  top-level scope-request/transfer/lifecycle DTOs; platform content attachments
  list, autopilots/runs and agent chat-sessions/messages; `TENANT_ONBOARDING_ENABLED`
  primary with `ONBOARDING_ENABLED` fallback; mode-gated route mounting
  (`legacy` none, `dual` platform + migration/conflict entry, `tenant` full);
  agent governance routes (`/api/agents/{id}/pause|resume|transfers|
  scope-change-requests`) are user-scoped so the tenant console can drive them
  without a workspace header while handlers enforce tenant/workspace/project
  authorization from the agent row.
- **CORS**: `X-Tenant-ID` is in the server CORS allowlist so browser clients
  with an active tenant context can call the API cross-origin.
- **R7 enforcement**: task tokens are forced to workspace scope + token
  `execution_namespace` in plugin storage; ordinary callers only see the empty
  namespace; SQL/sqlc carry `execution_namespace` in every plugin storage query
  and quota check.
- **Agent scope and lifecycle enforcement**: `POST /api/agents` now accepts and
  persists `scope_type`/`scope_id` (workspace default; personal/tenant require
  `X-Tenant-ID`; personal only targets the caller; project targets require
  project membership) and stores manager/creator ownership. Personal
  scope-change requests are decided by the target user or a tenant admin while
  requester self-approval stays forbidden. Invocation and read gates enforce
  active lifecycle (`409 agent_paused`/`agent_archived` for new sessions/sends/
  triggers/claims; no new tasks) and ownership scope (personal is visible and
  invokable only by its bound user; project/tenant require matching membership)
  in `agentinvoke.Allowed`, handler reads, agent lists and daemon claim
  delivery.
- **Agent-actor read scope (D-05 / D-05-R1 / D-05-R2)**: task-token reads no
  longer take an unconditional agent-actor bypass. Agent actors are evaluated
  as the intersection of every run principal resolved from
  `middleware.TaskRun` (`TaskRun.People`, runtime owner) and
  `projectaccess.RunPrincipals` (human trigger/accountable + current agent
  owner). All principals must be workspace members and simultaneously satisfy
  the target's personal/project/tenant scope and visibility rules; the
  effective workspace role is the lowest among them via `TaskRun.CapRole`
  (no-originator runs are capped at `member` using the accountable user).
  Missing, terminal, mismatched or cross-workspace task context fails closed.
  The principal set gates agent detail/list/task-history/subresource reads,
  workspace aggregation endpoints, task transcripts and task/chat-session
  attachment scope checks. Self-agent A2A reads and authorized
  shared/public-to agents keep working only when every principal passes, while
  personal agents remain visible only to their bound user (including against
  workspace admins and other users' task tokens). Dashboard per-agent rollups
  run scope-aware folding for every actor, including workspace owners/admins,
  so personal/project/tenant agents outside the actor's scope fold to
  `__restricted_agents__` instead of exposing real agent IDs, while
  workspace-scope private agents remain visible to workspace admins.
- **Task-token trigger identity consistency (D-06)**: `agentTaskActorRun`
  validates the actor against both the TaskRun context's original
  `runtime_owner_id` and `TaskRun.RecordsFor(requestUser)`. Trigger-wrapped
  `RequireTrigger`/`PreferTrigger` routes rewrite `X-User-ID` to the run trigger
  after `ForTrigger()`, so requiring `X-User-ID == runtime_owner_id` rejected
  valid trigger requests. Unrecorded or unrelated identities still fail closed,
  and all D-05 principal intersection, role caps, terminal/mismatch/
  cross-workspace rejection and dashboard folding rules remain unchanged.
- **Tenant-scoped agent visibility (D-07)**: `scope_type='tenant'` agents are
  shared across workspaces of the same tenant. Agent list/detail, chat session
  creation and agent-access helper queries resolve the request's workspace and
  tenant, so an active member of another workspace in the same tenant sees the
  tenant agent in lists, gets 200 on `GET /api/agents/{id}` and can create
  sessions/invoke it. Workspace, project and personal boundaries, non-member
  and restricted-guest checks, other-tenant isolation (404), and the tenant
  governance list remain unchanged.
- **Guest promotion preserves tenant admin (D-08)**: conflict resolution
  `promote_member` updates an existing `tenant_membership` row with
  `role = CASE WHEN role = 'admin' THEN 'admin' ELSE 'member' END,
  status='active'`, and the insert path uses the same admin-preserving
  `ON CONFLICT DO UPDATE`, so an existing tenant admin stays `admin/active`
  while guests/restricted/no-row are promoted to active `member`. Permission
  checks, audit events and `bumpUserAuthzEpoch` are unchanged.
- **Agent transfer authorization and reachability (D-09)**: creating a transfer
  validates that the recipient is an active workspace member (non-guest) and
  active tenant member, and that the requester can manage the agent; invalid
  recipients return 422 before any transfer row is written or the agent is
  paused. Transfer listing requires an active tenant member and allows only
  the agent manager, tenant admin or a valid recipient (`can_accept`); deciding
  re-validates the actor's current workspace/tenant membership (removed
  membership returns 403 before mutation). After accept the new owner can list,
  view, manage and create sessions for the agent in its workspace; personal
  scope remains self-governed, so the old owner and tenant admin no longer
  manage or read it, and `execution_namespace` on existing tasks/chat sessions
  is unchanged.
- **Revocation task convergence**: member removal, tenant suspension and
  project-access revocation cancel `queued`, `dispatched`, `deferred` and
  `waiting_local_directory` tasks (marking `running` tasks) and record
  `stopped_reason`, `failure_reason`, `error` and `completed_at`; claim-time
  fallback cancels for a departed starter or inactive agent persist the same
  reason fields. `stopped_tasks` counts every task acted on.
- **Revocation**: realtime disconnect on tenant suspend, workspace/member
  removal, and project member removal; WS handshake/write checks active tenant
  and membership; scheduled/planned/webhook triggers re-check tenant/membership
  and record `stopped_unauthorized`. Tenant console entry
  (`requireActiveTenantMember`) admits only `tenant_membership.status='active'`:
  `left`, `removed` and `restricted` memberships get 403 (outsiders 404) before
  any tenant governance read or write, so removed/left admins cannot rename or
  create workspaces, read members/directory/audit/invitations, or call other
  tenant console routes (D-01 regression).
- **Unified SMTP transport (D-10)**: login, onboarding and notification email
  all use `internal/smtptransport` (`SMTP_HOST`, `SMTP_PORT`, `SMTP_FROM_EMAIL`
  with `RESEND_FROM_EMAIL` fallback, `SMTP_USERNAME`, `SMTP_PASSWORD`,
  `SMTP_TLS`, `SMTP_TLS_INSECURE`, `SMTP_EHLO_NAME`). Strict certificate verification stays the default;
  `SMTP_TLS_INSECURE=true` is the only explicit opt-out. `SMTP_TLS=implicit`
  supports SMTPS (auto on port 465), STARTTLS upgrades when advertised, PLAIN
  falls back to LOGIN only when rejected, and send errors omit credentials and
  verification codes.
- **Hermes session namespace sharding (D-11)**: Hermes session store paths use
  the same `ns_<sha256[:8]>` shard as Hermes memory and Codex session stores,
  with namespace-less legacy tasks keeping the legacy layout. Pruning walks
  both sharded and legacy layouts and leaves malformed or active stores alone.
  Per architecture §3.4 D8, only an unchanged legacy task that still carries an
  empty execution namespace can mount pre-existing unsharded local data. Any
  task with a non-empty namespace, including after personal-to-tenant expansion,
  scope change or transfer, mounts only its own namespace shard and never reads
  another namespace's transcript or unsharded legacy data; old unsharded stores
  are left for operator retention and cleanup instead of being migrated into a
  new namespace.
- **Namespace-safe workdir reuse (D-12)**: `execution_namespace` is recorded in
  managed-env provenance, the task context marker and task-root `root.json`.
  Prior workdir and local-worktree reuse require the current task namespace to
  match every recorded namespace field and fail closed when namespace evidence
  is missing, malformed, or partial; mismatches receive a fresh isolated
  directory. Legacy roots written before provenance/marker namespace fields
  existed are accepted only when the task-root record matches, and tenant mode
  still refuses runs with a missing namespace.
- **C5 integration**: workspace closed-by-default join requests and access
  conversion; members-only project default and legacy access preservation;
  agent scope-change/transfer/pause flows; task claim fixes
  `execution_namespace`/tenant/scope and binds task tokens to epoch; workspace
  member removal cascades project membership; daemon injects
  `MULTICA_EXECUTION_NAMESPACE`/`MULTICA_PROJECT_ID`/`MULTICA_TENANT_ID` and
  shards Hermes memory, Hermes session stores, Codex session stores and task
  roots by namespace, failing closed in `tenant` mode when the namespace is
  missing.
- **C6 tooling**: `cmd/tenant-migrate` (`inventory/preflight/apply/verify/
  rollback`), default tenant creation, backfill, conflicts, readiness checks,
  JSON/Markdown reports.

## Tests and verification

- Unit: `internal/authz` matrix (self-grant denial, guest restriction,
  cross-scope approval, super-admin allowlist/credential exclusion, execution
  namespace), `internal/notify` (channel independence, production guards,
  masking/log hook), `internal/daemon/execenv` (namespace sharding/legacy
  stability), `cmd/migrate` (`--to` parsing).
- DB integration: `internal/verification` send/verify/throttle with log mode;
  `internal/handler` full package suite; `internal/service` full package suite;
  `internal/realtime` disconnect tests; isolated migration/rollback drill
  `scripts/tenant-migrate-drill.sh`.
- Playwright E2E (re-run on integration branch + CORS fix, isolated databases,
  real built `cmd/server` processes loaded from this workdir, web dev server on
  :3000; logs/screenshots under `artifacts/rerun/`):
  - `tenant` mode (`e2e/tenant-saas.spec.ts`): 12 passed (45.8s) — onboarding
    with email+phone verification, platform tenant lifecycle/activation guards,
    tenant invitations and join requests, members-only project access and
    legacy conversion, agent governance (pause/resume, self-approval denial,
    scope change, transfer), migration conflict resolution
    (`promote_member`/`keep_guest`), platform read-only content & audit,
    restricted guest workspace access. Log/screenshots:
    `artifacts/rerun/tenant-saas/`.
  - `dual` mode (`e2e/tenant-dual.spec.ts`): 1 passed (2.2s) — platform console
    live, new tenant writes return 403 `tenant_mode_unavailable`, existing
    workspace APIs work, onboarding closed, read-only content available.
    Log/screenshots: `artifacts/rerun/dual/`.
  - `legacy` mode (`e2e/tenant-legacy.spec.ts`): 1 passed (2.7s) —
    workspace/issues flows work and no tenant/platform/onboarding API is
    called. Log/screenshots: `artifacts/rerun/legacy/`.
  - Desktop/web component regression: `@multica/desktop` tenant overlay +
    navigation tests 45 passed; `@multica/core` tenant/project-access tests 19
    passed; `@multica/views` tenant/platform/project-access/apply/layout tests
    40 passed (`artifacts/rerun/tests/desktop-tenant.log`,
    `core-tenant.log`, `views-tenant.log`).
  - Server regression on fresh isolated DB: targeted tenant/platform/content/
    invitation/governance/onboarding tests passed; full `internal/handler`
    package passed (131.8s after the D-01 fix); `internal/authz`,
    `internal/notify`, `internal/verification`, `internal/daemon/execenv`
    passed; `internal/service` full package passed (29.9s); `internal/realtime`
    full passed; `cmd/server` full passed; `cmd/migrate` `--to`/cleanup tests
    passed; `-race` on authz/notify/verification passed.
  - D-01 regression (QA I74-199): `TestTenantGovernanceRevokedMembershipDenied`,
    `TestTenantGovernanceActiveMemberNotOverblocked`,
    `TestTenantMemberRemovalAndLeaveRemainOperational`; real `multica-server`
    probe on isolated DB `multica_d01_probe` confirmed removed/left admins get
    403 on tenant governance reads/writes, workspace content 404, `GET
    /api/tenants` excludes the tenant, last-admin remove/leave still 409, and
    the remaining active admin still succeeds. Evidence:
    `artifacts/d01/removed-member-probe.log`, `left-member-probe.log`,
    `handler-full.log`.
  - Migration/rollback drill re-run on fresh isolated DB: all positive and
    negative paths passed; empty-admin path returned
    `default_tenant_has_no_active_admin` (exit 1) then recovered after assigning
    an active admin. Evidence: `artifacts/rerun/tenant-migrate-drill.log` and
    `artifacts/rerun/tenant-migrate-drill/`.
  - Scope/lifecycle/convergence regression (isolated DB + real `cmd/server` in
    tenant mode): `TestAgentCreateScopesAndPersonalScopeChange`,
    `TestAgentLifecycleAndScopeInvocationGates`,
    `TestProjectAndTenantScopeAuthorization`,
    `TestOffboardingAndTenantSuspendConvergeDeferredTasks`,
    `TestClaimTaskByRuntime_DepartedStarterRecordsStopReason`,
    `TestClaimTaskByRuntime_InactiveAgentNotDeliveredAndRecorded`, and
    `TestPersonalScopeChangeApprovalHasEligibleApprover` passed; the real API
    probe covered all 32 scope, lifecycle, offboarding, deferred-task and
    tenant-suspend assertions. Full `internal/handler` (141s),
    `internal/service`, `internal/authz`, `internal/realtime`, `internal/notify`,
    `internal/verification` and `cmd/server` (excluding the pre-existing
    schedule-pulse plugin test that needs external plugin hooks) passed.
  - D-05 read-scope regression (QA I74-199):
    `TestAgentTokenReadsUseEffectiveUserScope`,
    `TestIssueTableWorkingAgentsFacetVisibility` and
    `TestTaskMessagesHideToolDetailsOutsideTheAgentsAudience` cover a running
    task token acting as member B against member C's personal agent: detail
    and task history return 403, agent lists omit the personal agent, human B
    and admin A keep 403, the personal task transcript and task attachment
    return 404, while self/shared public-to A2A reads still succeed and
    missing task context fails closed. Full
    `go test ./internal/handler/... -count=1` passed (142.8s) on isolated DB
    `multica_i74_197_test`.
  - D-05-R1/R2 remediation regression (product review round 2, same isolated
    DB): `TestAgentTokenReadIntersectsRunPrincipals` (admin originator +
    admin runtime owner + member agent owner caps token to member; private
    workspace agent returns 403 and is omitted from `ListAgents`),
    `TestAgentTokenNoOriginatorUsesAccountableRole` (no originator uses
    accountable member for role cap and project scope; private workspace
    and project agents return 403), `TestAgentTokenProjectScopeRequiresAllPrincipals`
    (project-scope target denied until runtime owner, originator and agent
    owner are all project members; removing any one returns 403),
    `TestAgentTokenReadFailsClosedOnTaskContext` (terminal task,
    `X-Agent-ID`/`X-Task-ID` mismatch, and agent/task in another workspace all
    403), `TestAgentTokenSubresourcesEnforcePersonalScope` (`ListAgentSkills`,
    `ListLabelsForAgent`, `ListAgentMcpServers`, `ListAgentApps` return 403
    for another member's personal agent), and
    `TestDashboardPersonalAgentFoldedForWorkspaceAdmin` (admin's
    `usage/by-agent`, `agent-runtime`, `failures/by-agent` fold the personal
    agent to `__restricted_agents__` with no real ID while keeping a visible
    workspace agent). Targeted suite passed (1.073s), together with prior D-05
    tests (1.135s); full `go test ./internal/handler/... -count=1` passed
    (148.141s); targeted `-race` on the D-05 tests passed (3.542s).
  - D-06 remediation regression (product review round 4, isolated DB
    `multica_i74_197_test`): `TestTaskRunKeepsItsTriggersOwnRecords` now passes
    with trigger != runtime owner (single run 0.07s, package 1.914s), and new
    `TestTaskRunTriggeredAgentManagesOwnPinnedAgents` covers `GET/POST/DELETE
    /api/chat/pinned-agents` for an own agent under `RequireTrigger` (records
    stored under the trigger, not runtime owner/admin), rejects another
    trigger's agent with 403 and no stray rows, and verifies separate pins for
    a second trigger. New `TestTaskRunTriggeredAgentSeesOwnDocTaskRuns` covers
    `GET /api/docs/{id}/task-runs` under `PreferTrigger`, the only other
    trigger wrapper route calling agent access helpers; the remaining
    `RequireTrigger`/`PreferTrigger` handlers do not call
    `accessibleAgentIDs` or `agentTaskActorRun`. New
    `TestAgentTaskActorRunAcceptsRecordedTriggerAndRejectsIdentityMismatch`
    covers recorded trigger and runtime owner acceptance plus unrecorded
    trigger, unrelated user and other-triggered agent rejection. D-05 probe and
    six D-05-R1/R2 regressions plus docs/dashboard coverage all passed
    (12 tests, 1.285s); targeted `-race` passed (3.195s); full
    `go test ./cmd/server -count=1` passed (21.806s); full
    `go test ./internal/handler/... -count=1` passed (142.198s).
  - D-07/D-08/D-09 remediation regression (QA round 6, isolated DBs
    `qa_i74_197_r6_authz` and `qa_i74_197_r6_mig`, built from this worktree):
    new `TestTenantScopedAgentSharedAcrossTenantWorkspaces`,
    `TestGuestPromotionPreservesExistingTenantAdmin` and
    `TestAgentTransferAuthorizationAndReachability` passed. QA probes:
    `round6-authz-v4` 155/155 passed (including same-tenant other-workspace
    tenant-agent list/detail/session success and negative boundaries),
    `round6-mig-probe` 94/94 passed, `round6-transfer-probe` 24/24 passed, and
    the corrected cross-workspace transfer probe (own copy; QA assertion 6
    aligned to the architecture's personal-only-self-governance rule: old
    owner and tenant admin are denied after accept, new owner is
    reachable/manageable) 38/38 passed. Full `internal/handler`,
    `internal/service`, `internal/authz`, `cmd/server` and targeted
    tenant/agent/project/scope/migration/lifecycle tests passed.
  - D-10/D-11/D-12 remediation regression: `go test ./internal/smtptransport
    ./internal/notify -count=1`, targeted `./internal/service` email/SMTP tests
    and `go test ./internal/verification -count=1` passed (TLS strict reject,
    insecure opt-in, implicit TLS, STARTTLS, EHLO name, PLAIN→LOGIN fallback, no
    code/secret leakage). Isolated real-SMTP probes against a built server and
    isolated DB passed 31/31 checks on both STARTTLS port 25 and implicit TLS
    port 465: login and onboarding sends returned HTTP 200, self-recipient mail
    was read via POP3 and verified, external-recipient onboarding send returned
    200, and server logs contained no credentials or codes. Full `go test
    ./internal/daemon/execenv -count=1` passed (43s), including
    `TestHermesSessionStorePathNamespaceIsolation`,
    `TestPrepareHermesSessionNamespaceDoesNotMountOldTranscript`,
    `TestPruneHermesSessionStoresNamespacedAndLegacy`, existing Codex
    session-store isolation tests, and real Hermes ACP smoke
    `TestHermesManagedHomeRealACPNamespaceIsolation` (real Hermes ACP binary,
    passed in 9.57s). Full `go test ./internal/daemon -count=1` passed (128s),
    including workdir/local-worktree reuse regressions (namespace mismatch,
    missing/malformed records fail closed, legacy root compatibility,
    same-namespace reuse, real `runTask` cross-namespace fresh workdir, and
    tenant-mode missing-namespace refusal).
- Integration fix found during the E2E re-run: the web client sends
  `X-Tenant-ID` once a tenant context is active; it was missing from the CORS
  allowlist, so preflight failed and tenant project pages rendered blank after
  tenant selection. Added to `corsAllowedHeaders` with
  `TestTenantHeaderIsAllowedByCORS`; tenant E2E then passed 12/12.
- Verification note: the E2E run used the system Chrome channel (Playwright
  `channel: "chrome"`) because the bundled Chromium download was unavailable
  in that environment; the command shape was
  `DATABASE_URL=... JWT_SECRET=... NEXT_PUBLIC_API_URL=http://127.0.0.1:8080
  PLAYWRIGHT_BASE_URL=http://localhost:3000 pnpm exec playwright test <spec>`,
  with the server started per mode using `MULTICA_TENANT_MODE`,
  `TENANT_ONBOARDING_ENABLED=true`, `SMTP_USE_LOG_MODE=true`,
  `SMS_USE_LOG_MODE=true` and raised `RATE_LIMIT_AUTH`/`RATE_LIMIT_AUTH_VERIFY`
  for the test run only.
- Actual results and environment are recorded in the I74-197 and I74-198
  delivery comments.

## Shared tenant surface registration and session cleanup (T-16f)

- **Shared route registry**: `packages/core/tenant/entries.ts` owns the tenant
  surface URL grammar (`/apply`, `/tenants/*`, `/platform/*`) and console
  section paths. Web and Desktop both resolve paths through it.
- **Shared views**: `packages/views/tenant/surface.tsx` (`TenantSurfaceView`)
  selects the existing tenant/platform/apply pages. Web's
  `apps/web/app/tenants/[[...slug]]`, `platform/[[...slug]]` and `apply`
  routes preserve the existing URLs (including `/platform` →
  `/platform/tenants` and `?tenant_id=` on audit), while Desktop's
  `tenant-overlay` renders the same view under `DragStrip` for `/apply`,
  `/tenants/*` and `/platform/*`.
- **Entry and cleanup registration**: `packages/views/tenant/register.ts`
  (`registerTenantViews`) registers the tenant menu extension and the tenant
  session-cleanup handler. Both `apps/web/components/web-providers.tsx` and
  `apps/desktop/src/renderer/src/main.tsx` call it at module scope alongside
  `registerEE()`. `packages/core/platform/session-cleanup.ts` invokes
  registered cleanup handlers, so logout/session expiry clears the tenant
  context and persisted key without importing tenant internals directly.
- **Tenant switch**: `switchTenant` updates `X-Tenant-ID`, cancels in-flight
  queries, removes every non-account query root (`me`, `app-config` stay), and
  wipes the local search index; late responses cannot repopulate the cache.
- **Verification (2026-12-27)**: targeted core/views/desktop/web suites cover
  route parsing, surface selection, menu/cleanup registration, overlay routing,
  switcher context and cache clearing (14 files / 138 tests passed: core 4/34,
  views 5/43, desktop 3/50, web 2/11); `pnpm lint`, `check:ui-tokens`,
  `check:ui-motion` pass. An isolated fresh PostgreSQL database was migrated
  through `1130_tenant_verification_code_lookup_idx`; the default tenant admin
  was activated in dual mode, then the real API built from the final server
  verification-storage baseline ran in tenant mode with onboarding enabled and
  the Next.js web app served the routes. Playwright passed `E2E-01`
  (self-service onboarding verifies email and phone then submits for review),
  the tenant switcher cache-reset scenario, and `E2E-02` (platform admin creates
  an enterprise, assigns an administrator and activates it): 3 passed (7.2s).
  Post-run database checks showed one used `tenant_verification_code` row for
  each of the email and phone onboarding purposes, matching rows in
  `tenant_verification_throttle`, zero tenant-purpose rows in upstream
  `verification_code`, and the `idx_tenant_verification_code_lookup` index.
  Desktop packaging/installers were not built. Existing unrelated
  test/typecheck baseline failures remain in `@multica/web` / `@multica/views`
  tab tests and `@multica/desktop` updater/diagnostic files.

## Known limitations / not yet verified

- Web/desktop surfaces for `/apply`, `/tenants/*` and `/platform/*` are wired
  (Web routes plus Desktop window overlays); desktop-specific packaging and
  installers were not built in this environment. Desktop typecheck tracks the
  repository baseline.
- In `dual` mode new tenant-console writes (e.g. creating a workspace via
  `/api/tenants/{tid}/workspaces`) intentionally return 403
  `tenant_mode_unavailable` per design §2.4; existing workspace APIs remain
  available and derive the tenant from the caller.
- WebSocket disconnect is enforced for suspended tenants, removed workspace
  members and removed project members (existing sockets close and must
  reconnect); per-event project-visibility filtering on an already open
  workspace socket after a project-only membership change relies on that
  disconnect, not a separate payload filter.
- Search and some legacy endpoints honor project visibility/tenant membership
  via shared queries, but cross-tenant search-collection enforcement has not
  been covered by a dedicated automated test.
- Real SMTP delivery was verified against an isolated test server and database
  for STARTTLS and implicit TLS (credentials were supplied only via test
  environment variables and were not stored or logged). Resend, Aliyun/Tencent
  SMS and real external SMS delivery were not exercised (no provider
  credentials); SMS log mode, channel resolution, masking and production guards
  are covered by `internal/notify` and `internal/verification` tests.
- A long-running soak against the booted dual/tenant processes was not
  performed; full server boot (tenant/dual/legacy), fail-closed startup before
  993, and full E2E flows were verified.
- The Playwright run used the system Chrome channel because the bundled
  Chromium binary was absent in this environment.
