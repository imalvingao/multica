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

## Upstream upgrade simulation, migration hardening and conflict map (T-16u)

This section records a **simulation only** (`git merge-tree --write-tree`); no
upstream merge was executed and no branch was rewritten.

### Replay method and snapshots

- Historical replay: fork snapshot `54f8dac1e` merged against upstream snapshot
  `62f5ebd493` from merge base `b62a76ab02` produced tree
  `64d8ce77cd6139774e7c95438c2f541ac16bc915` with 29 textual conflict paths
  (none under the v0.1 extension directories). Exact reproduction (the
  conflict-marker labels are part of the written tree hash, so pass full
  40-character SHAs):
  `git merge-tree --write-tree --messages 54f8dac1e09234888a69507680479ef8b702917e 62f5ebd493922ad107841ee5450c149d7f3d009a`.
  Abbreviated SHAs change those labels and produce a different tree
  (`95a0ff54f247b1f5dfec44ed8b9275454ee71b86`), so they must not be used for
  replay comparison.
- Current/final trees use symbolic refs `HEAD upstream/main`:
  `git merge-tree --write-tree --messages HEAD upstream/main`. At candidate
  code/test snapshot `05da6ce1c1e57f34b07a13645805e96d3cf23278` (checked out
  as `HEAD`) against `upstream/main`
  `0ab6397e7bcb02bd20421d05b39d40a2ce02a88d` (8 commits after `62f5ebd493`)
  this produced tree `c8b7a1055bca01c8d89229fea3ba9ab9752e8ef3` with exactly
  **2 textual conflicts** and **zero conflicts under extension-owned paths**.
  Later documentation-only commits keep the same two conflict paths; the
  exact tree hash for the commit that contains this file is recorded in the
  delivery comment, because embedding it here would itself change the hash.
  This two-conflict snapshot is historical: after the resolution merge and
  convergence commits the final branch has `upstream/main` as an ancestor and
  replay is conflict-free; see the final convergence rerun below.
  Build/test commands below ran on `4146fc448d`; after the final import-order
  `gofmt` fix (`05da6ce1c`), `go build ./...` and `collabv1` integration tests
  were rerun and passed.
- The extension-owned surface is `server/internal/collab*` (including
  `collab`, `collabv1`, `collabimport`), `server/cmd/collab-import`,
  `server/internal/collab/migrations`, `packages/core/collab`,
  `packages/views/collab`, `apps/collab`, collab-specific `e2e/` and
  `docs/collab-*`. All are disjoint from upstream paths in the simulation.
- Automatic (non-conflicting) overlaps in the current snapshot touch
  `CLI_AND_DAEMON.md`, `packages/core/package.json`,
  `packages/views/chat/components/chat-message-list.test.tsx`,
  `packages/views/layout/account-menu.test.tsx`,
  `server/cmd/server/main.go`, `server/cmd/server/runtime_sweeper_test.go`,
  `server/pkg/db/generated/supplement.sql.go` and
  `server/pkg/taskfailure/classify_test.go`; these still require re-running the
  owning tests/builds because auto-merge is not semantic verification.

### Historical replay conflict map (fork `54f8dac1e` vs upstream `62f5ebd493`)

| Path | Fork side | Upstream side | Resolution in replay | Re-verifier |
|---|---|---|---|---|
| `apps/desktop/package.json` | package version/dependency edit | package version/dependency edit | Keep upstream dependency updates and fork package metadata; rebuild desktop | Desktop owner |
| `apps/desktop/src/renderer/src/components/desktop-layout.tsx` | +2 tenant menu/shell hooks | +217/−60 layout refactor | Rebase tenant hooks onto upstream layout shell; run desktop tenant/navigation tests | Desktop + tenant frontend |
| `packages/core/api/schemas.ts` | +50 tenant/onboarding DTOs | +400/−48 API schema changes | Keep upstream schemas and reapply tenant DTOs; run core schema tests | Core frontend |
| `packages/core/config/index.ts` | +36 tenant mode/config flags | +15 config flags | Merge both flag sets; run config tests | Core frontend |
| `packages/core/platform/auth-initializer.tsx` | +9 tenant session bootstrap | +27/−2 auth init refactor | Preserve upstream auth flow plus tenant bootstrap; test logout/switch cleanup | Core frontend |
| `packages/views/layout/account-menu.tsx` | +58 tenant switcher/menu | +246/−146 account menu refactor | Reapply tenant menu extension to upstream menu; run layout tests | Views frontend |
| `packages/views/layout/dashboard-layout.tsx` | +2 tenant surface hook | +121/−33 dashboard layout refactor | Reapply tenant surface hook; run layout/sidebar tests | Views frontend |
| `server/cmd/migrate/main.go` | +109/−6 tenant cleanup map/concurrent entries | +14 upstream cleanup entries | Rebuild union cleanup map using local numbering; run `go test ./cmd/migrate` | Server |
| `server/cmd/server/router.go` | +94/−27 tenant route groups | +73/−38 route registration changes | Keep upstream route registration shape and call tenant/collab route registration functions; run handler/server tests | Server |
| `server/internal/auth/verification_code.go` | +31/−2 tenant verification purposes | +8/−1 auth changes | Keep upstream hash/auth logic; tenant purposes live in dedicated tenant storage, reject tenant purposes in upstream path | Server auth |
| `server/internal/daemon/{client,daemon,types}.go` | +190/−22, +335/−39, +19/−12 execution namespace/claim changes | +33/−11, +227/−57, +1 daemon changes | Reapply namespace/tenant context to upstream daemon; run daemon/execenv tests | Server |
| `server/internal/handler/{agent,config,daemon}.go` | tenant scope/agent governance and config exposure | upstream agent/config/daemon handler changes | Reapply tenant enforcement on upstream handlers; run handler tests | Server |
| `server/internal/handler/property_test.go` | +1/−1 fixture alignment | +32/−79 property test updates | Take upstream property tests and retain tenant fixture setup; run handler property tests | Server |
| `server/internal/service/task_project_access.go` | +1/−1 access helper | +23/−46 project access refactor | Keep upstream access logic with tenant scope predicate; run service tests | Server |
| `server/pkg/agent/codex.go` | +80/−10 namespace/session changes | +127/−10 codex agent changes | Reapply namespace/session handling to upstream codex; run pkg/agent tests | Server |
| `server/pkg/db/generated/*.sql.go` (10 files: `account_deletion`, `agent`, `chat`, `issue_notify_cursor`, `issue_workflow`, `models`, `project`, `project_member`, `project_owner_recovery`, `search_index`) | generated from fork queries | generated from upstream queries | Merge SQL definitions first, then regenerate with `sqlc`; never hand-merge generated files | Server |

### Current simulation conflicts and required handling

1. `server/cmd/migrate/main.go` — candidate adds tenant concurrent-index
   cleanup entries (`994`–`1020`, `1130`) and remapped upstream entries
   (`1060`–`1128`); upstream adds one cleanup entry for
   `1059_comment_source_task_id_idx`. Handling: keep the candidate cleanup map
   (including the `1130_tenant_verification_code_lookup_idx` ->
   `idx_tenant_verification_code_lookup` entry), renumber the incoming
   migration pair (both `.up.sql` and `.down.sql`, see below) and register the
   index under the new number `1132_comment_source_task_id_idx` ->
   `idx_comment_source_task_id`. Verify with `go test ./cmd/migrate` and the
   migration-number check script.
2. `packages/views/issues/components/execution-log-section.test.tsx` — candidate
   adds `it.each` guard-reason localization assertions
   (`wall_clock_exceeded`, `token_budget_exceeded`, `no_progress_timeout`);
   upstream consolidates two locale assertions into one test. Handling: keep
   both guard-reason cases and the consolidated locale test, then run the views
   test file (and locale coverage).
3. **Semantic migration-number collision (not reported as a textual conflict):**
   core migrations live under `server/migrations/`; `server/internal/collab/migrations/`
   holds only collab extension v0.1 migrations and is unrelated to these
   files. Upstream adds `server/migrations/1058_issue_blocker_skip_unstaged.{up,down}.sql`
   and `server/migrations/1059_comment_source_task_id_idx.{up,down}.sql`, while
   candidate already owns `server/migrations/1058_issue_view_preference_v1_sidebar.{up,down}.sql`
   and `server/migrations/1059_comment_reply_actions.{up,down}.sql`. A plain
   merge-tree auto-adds both files with duplicate numeric prefixes.
   `node scripts/check-migration-numbers.mjs --head upstream/main` reports both
   collisions. Handling before any real merge: rename the incoming pair
   together (both up and down files) to the next free numbers after candidate's
   maximum `1130`:
   `server/migrations/1131_issue_blocker_skip_unstaged.{up,down}.sql` and
   `server/migrations/1132_comment_source_task_id_idx.{up,down}.sql`, and
   register `1132_comment_source_task_id_idx` ->
   `idx_comment_source_task_id` in `server/cmd/migrate/main.go` cleanup maps
   (upstream `1059_comment_source_task_id_idx` is the single-statement
   concurrent index). Keep the candidate `1130` cleanup entry. Re-run migration
   numbering check, `go test ./cmd/migrate`, migration up/down/replay on an
   isolated database (including concurrent-index failure cleanup), and the
   query-plan/regression tests for the view/index. The `1058` view replacement
   and `1059` index use existing columns/tables only; no tenant table
   dependency was found. Re-verify with `go test ./internal/migrations
   ./cmd/migrate` and full backend regression after renumbering. Actual conflict
   resolution waits for the frontend integration branch SHA and is performed in
   an isolated copy; the historical/candidate trees above remain simulation
   evidence only.
4. **Historical re-verification checklist (ARCH §3.1)**: on any real merge,
   inspect conflict paths and both sides, resolve non-extension conflicts as
   above, confirm extension paths remain conflict-free, verify no new core
   diffs outside the integration anchors, check the migration summary and
   regenerate SQL, run Go build/tests, Web/Desktop typecheck and build,
   `e2e/tenant-{legacy,dual,saas}.spec.ts`, and tenant project/issue/workflow/
   agent/autopilot regressions plus AC-01/18/24/29. If any step fails, stop the
   candidate, keep the previous package and database snapshot.

### Migration hardening for tenant verification (T-16f/T-16u)

Core verification migrations live under `server/migrations/`
(`server/internal/collab/migrations/` contains only collab extension v0.1
migrations):

- `988_tenant_verification.{up,down}.sql` adds `channel`/`target` and a
  `verification_code_purpose_check` allowing `login`, `account_deletion`,
  `tenant_apply_email`, `tenant_apply_phone`, `tenant_contact_email` and
  `tenant_contact_phone`, and creates old `verification_throttle`.
- `1110_verification_code_two_factor_purpose.{up,down}.sql` narrows upstream
  `verification_code.purpose` to `login`, `account_deletion`, `two_factor`
  with a `NOT VALID` check; `1111_verification_code_two_factor_purpose_validate.{up,down}.sql`
  runs `VALIDATE CONSTRAINT verification_code_purpose_check` in a separate
  transaction. (The stale comment in `1110` mentions `1040`; the actual
  validator is `1111`.)
- `1129_tenant_verification_storage.{up,down}.sql` creates tenant-owned
  `tenant_verification_code` (only `code_hash`, channel/purpose checks) and
  `tenant_verification_throttle`; `1130_tenant_verification_code_lookup_idx.{up,down}.sql`
  is a single-statement concurrent lookup index with cleanup registered. There
  is no backfill from upstream `verification_code`.

**Pre-upgrade checks (mandatory before applying `1110`/`1111`):**

- Count **all** upstream `verification_code` purposes outside the target core
  set, not only the two apply purposes (the `988` check also allowed the two
  contact purposes):

  ```sql
  SELECT purpose, count(*)
  FROM verification_code
  WHERE purpose NOT IN ('login', 'account_deletion', 'two_factor')
  GROUP BY purpose
  ORDER BY purpose;
  ```

  Any row means `1111_verification_code_two_factor_purpose_validate` will fail
  with SQLSTATE `23514` (check constraint violation). Stop the upgrade, keep
  the previous package and database snapshot, and review migration/cleanup
  separately; do not edit or delete historical rows silently.
- Inspect old `verification_throttle` for **all** non-core purposes and check
  active locks, active 24-hour windows **and** non-zero failure counters:

  ```sql
  SELECT channel, purpose,
         count(*) FILTER (WHERE locked_until > now()) AS active_locks,
         count(*) FILTER (WHERE window_start > now() - interval '24 hours') AS active_windows,
         count(*) FILTER (WHERE consecutive_failures > 0) AS failure_counters
  FROM verification_throttle
  WHERE purpose NOT IN ('login', 'account_deletion', 'two_factor')
  GROUP BY channel, purpose
  ORDER BY channel, purpose;
  ```

  Either migrate the active state into `tenant_verification_throttle` under an
  approved procedure, or wait until locks/windows expire and failure counters
  decay/reset before cutover; otherwise throttles reset to zero and recent
  codes/failures are forgotten. Checking only locks/windows is insufficient
  because `consecutive_failures > 0` can outlive them and must block an
  unchanged cutover.
- **Freeze legacy writes and recheck:** stop old-purpose writes (maintenance or
  read-only old writers) and rerun both queries immediately before applying
  `1110`/`1111`, so no row can appear between check and migration. Record
  desensitized evidence: timestamp, purpose/channel, aggregate counts only — no
  code, target, email/phone or contact plaintext. Any hit blocks the upgrade;
  if state cannot be cleared, pause and request an approved migration/decay
  procedure rather than deleting rows.

**Rollback/replay loss:**

- `1110` down deletes all `two_factor` rows (`DELETE FROM verification_code
  WHERE purpose = 'two_factor'`) before restoring the narrower
  `('login','account_deletion')` check `NOT VALID`. Rolling back `1110` is
  therefore lossy for in-flight two-factor codes; users must request new codes.
- `1129` down drops both `tenant_verification_throttle` and
  `tenant_verification_code`; replaying `1129` up creates empty tables. This
  loses outstanding tenant verification codes, `used`/`attempts`, send counts,
  locks and failure state, and resets limits. Take a database snapshot/backup
  before migrating, verify restore recovery in an isolated database before
  cutover, and document that down/replay is not a non-lossy rollback.

**Existing database from old branch (`1129_tenant_verification_code`)**: that
table has legacy `email TEXT NOT NULL`, plaintext `code`/backfill semantics
and is not compatible with the merged `1129_tenant_verification_storage`.
Because the migration filename differs, `IF NOT EXISTS` will not repair the
old table. Rebuild the isolated database from empty with the current
migration chain, or perform an approved conversion (create the new tables,
migrate only `code_hash` rows for unexpired/unused codes if approved, then
drop the old table after snapshot/backup). Never stack the new `1129` on top
of the old-branch table.

**Retention/cleanup and contact-verification exposure policy**:

- The 24-hour retention window is approved in principle only; it does not
  authorize deploying cleanup autonomously. No cleanup job/sweeper is
  implemented or deployed in this change; enabling one requires a separately
  approved deployment plan (migration, tests, monitoring, rollback).
- When implemented, `tenant_verification_code` cleanup may delete only rows
  already expired and outside the 24-hour send-statistics window
  (`expires_at < now() AND created_at < now() - interval '24 hours'`); retain
  newer rows for cooldown, daily-cap counting and active verification.
- `tenant_verification_throttle` cleanup may delete only idle rows older than
  24 hours with no active lock/window and `consecutive_failures = 0`, using an
  atomic recheck in the delete predicate so locks/failure counters are not
  reset early.
- Tenant contact verification purposes (`tenant_contact_email`,
  `tenant_contact_phone`) are **default off**. Before exposure, the server must
  enforce tenant membership and operator permission, prove contact ownership,
  bind each code to tenant/purpose/target/operator, and reject cross-tenant
  redemption, target or purpose changes, expiry, reuse and replay; add
  negative authorization tests and audit/rate limits before enabling.
- **Test-environment reset**: isolated databases that previously applied old
  branch `1129_tenant_verification_code` or `70c6162e9`/`90111dd95` artifacts
  must be rebuilt from empty (or approved-converted) before joint tests; rerun
  T-16f evidence on final deliverable commit `0f9694500` and the T-16u
  candidate. T-16g's previously observed `verification_code_purpose_check`
  failure (`TestOnboardingPhoneVerificationSendAndVerify`) is resolved by the
  dedicated tenant tables: the test passes on the current handler suite.

### Integration points and current candidate verification (2026-12-28)

The candidate diff relative to integration base `d03dadc6f` contains 646
paths: 462 extension-owned paths, 36 locale resource paths and 148 shared
integration/harness paths. Architecture review classified the 148 shared
paths as:

- 52 docs/tests/fixtures accepted, including tenant E2E specs;
- 35 app entrypoints;
- 25 shared frontend thin wrappers/bridges;
- 23 backend access points;
- 13 storage queries accepted **conditionally**.

Conditional acceptance requires:

- The 13 storage queries must be compared against the authz set and
  revocation semantics (especially agent/access/scope, auth, workspace) before
  final acceptance.
- `session-cleanup` must verify cache/subscription clearing on tenant switch
  and logout.
- The 8 auto-merge overlap files listed above must have their owning
  tests/builds re-run after final integration.
- After the separate frontend integration task lands and conflicts/renumbering
  are resolved in an isolated copy, the 646-path list must be updated and the
  final diff must prove zero new core diffs outside the accepted list. Until
  that integration branch SHA is received, server-side conflict resolution and
  full reruns remain pending.

Shared integration points include:

- Backend anchors: `server/cmd/migrate/main.go` (+ `collab.go`), `server/cmd/server/{main,router}.go`,
  `server/internal/handler/tenant*.go` and `collabv1_routes.go`,
  `server/internal/middleware/{auth,workspace}.go`,
  `server/internal/tenantctx|tenantgov|tenantquery`, verification/dual-table
  integration and test harness.
- Frontend shared registration/surface: `packages/core/tenant/*`,
  `packages/core/paths/*`, `packages/core/diagnostics/diagnostic-context.ts`,
  `packages/core/platform/session-cleanup*`, `packages/views/tenant/*`,
  `packages/views/extensions/*`, `packages/views/layout/*`,
  `packages/views/editor/utils/link-handler.ts`, `packages/views/search`,
  `apps/web/app/tenants|platform|apply` routes and `apps/web/components`,
  Desktop `tenant-overlay`/navigation/routes, plus collab pages mounted under
  existing authenticated route groups.
- Note: shared registration/bridge edits (`entries.ts`, `diagnostic-context.ts`,
  `session-cleanup*`, `views/editor/utils/link-handler.ts`, `collab` route
  wrappers, `e2e/tenant-*`) are outside the narrow ARCH §3.1 anchor list and
  were classified by architecture review as above; the simulation did not add
  any new core diffs outside extension paths.

Verification executed on the candidate (isolated PostgreSQL 17 at
`127.0.0.1:55499`, fresh empty database migrated through `1130`):
`go build ./...` passed; `go test -count=1 -p 1 ./internal/collab/...` passed
(5 packages, including notice/trace migrations); `go test ./internal/collabv1
./internal/collabimport` passed; `go test ./internal/handler` passed
(149.730s); `go test ./internal/middleware ./cmd/migrate` passed
(0.881s/38.359s); frontend `@multica/core` tests 4979 passed (20 skipped),
`@multica/views` 13202 passed with 3 unchanged baseline failures,
`@multica/web` build and `@multica/desktop` build passed; `pnpm lint`,
`check:ui-tokens`, `check:ui-motion` passed. Existing baselines: views/web/
desktop test failures and desktop typecheck failures (unchanged files). T-16f
QA reran E2E-01, tenant-switch and E2E-02 (3/3 pass) on `0f9694500`; those E2E
specs were not re-run on this T-16u candidate, and the seven unmerged frontend
slice commits (`14f3098fb`, `1b4af56ff`, `e54cbddab`, `d77560e05`, `b94bc4d40`,
`9dddafa97`, `ca700aa35`) remain a blocker to full cross-slice green
verification. No screenshots were produced by this server-only simulation;
browser/E2E evidence remains the T-16f QA evidence above.

**`internal/service` clock-skew attribution (second round):** the two failures
seen earlier (`TestWakeupTickTouchesScanOrderInBatches` and
`TestProjectCheckin_TwoMembersStayApart`) were reproduced in a paired
baseline-vs-candidate run. On the original container, a pgx measurement showed
the host clock ahead of PostgreSQL by 73.08–73.32 ms (10 samples, RTT
0.47–0.98 ms). Fresh isolated databases on that container — baseline
`d03dadc6f` migrated through `1128`, candidate `6ef8bd27b` migrated through
`1130` — both failed identically: baseline reported 13 scan-order rules changed
and `runs = 1 and 1` (want 1 and 2), candidate reported 11 rules changed and
`runs = 1 and 1`. This attributes the failures to the shared host/container
clock difference rather than a candidate regression; baseline evidence is for
attribution only and never an automatic exemption. Re-running on an isolated
PostgreSQL with a per-container `libfaketime` offset `+0.0752s` (measured
database clock 0.27–0.62 ms ahead of host, `host_minus_db` = -0.62 to -0.27 ms)
made both targeted cases pass on baseline and candidate; full
`go test -count=1 ./internal/service` passed on candidate in 50.703 s. The full
baseline package still fails at fixtures with `tenant_id` NOT NULL because
baseline lacks candidate's `testutil.InstallLegacyTestTriggers` harness
addition (234 workspace + 1 agent seed failures), which is a baseline harness
gap, not a candidate regression. Paired run logs are attached to the T-16u
task delivery comment.

### Resolved integration merge and stop-candidate verification (2026-12-28)

The earlier simulation sections above are retained as history and are
superseded by this resolution run. The fixed frontend integration input was
`imalvingao/multica` branch `integration/i74-287-frontend-t16u` at
`90d4dfc14f37c6c720327d083852fade70152a7e` (ahead 2 of `candidate/t16u`
`98535cd140ad066f34484191d0285b8e59616d90`; `server/` had zero diff against its
baseline). It was merged with `upstream/main` `0ab6397e7bcb02bd20421d05b39d40a2ce02a88d`
in an isolated worktree; merge base was `62f5ebd493922ad107841ee5450c149d7f3d009a`.
The merge result is branch `resolve/t16u-90d4` commit
`2ac67652aa67cb04e26a5ac30143a7e126b797d6`.

Conflict resolution (only the approved conflict scope was changed):

- `packages/views/issues/components/execution-log-section.test.tsx`: kept the
  integration branch version, preserving localized failure/guard-reason
  assertions (`提供方额度已用尽`, `超出运行时长上限`, `超出 Token 用量上限`,
  `长时间无进展，运行已停止`) and the tooltip assertion that raw provider
  errors are not shown.
- `server/cmd/migrate/main.go`: kept the candidate cleanup map and added
  `"1132_comment_source_task_id_idx": "idx_comment_source_task_id"`; retained
  the `1130_tenant_verification_code_lookup_idx` entry and did not add stale
  upstream historical keys.
- Upstream migration numbers collided with candidate numbers. Free numbers were
  confirmed on `upstream/main`; `1058_issue_blocker_skip_unstaged`
  (`up`/`down`) was renamed to `1131_issue_blocker_skip_unstaged` and
  `1059_comment_source_task_id_idx` (`up`/`down`) to
  `1132_comment_source_task_id_idx` with byte-identical checksums to the
  upstream originals. `1131` hardens the `effective_issue_blocker` view with
  lock/statement timeouts; `1132` creates `idx_comment_source_task_id`
  concurrently. `server/internal/handler/issue_blocker_plan_test.go` was updated
  to read the `1131` down migration. No other table structure or historical
  migration was changed. `node scripts/check-migration-numbers.mjs --base
  upstream/main --head HEAD` reported all 109 added migrations free on
  `upstream/main`; `sqlc generate` produced no diff.

Verification on this resolved version (isolated local PostgreSQL and synthetic
fixtures only):

- Migrations: fresh database migrated empty-to-latest through `1132`; down/up
  replay and concurrent-index failure cleanup tests passed; `cmd/migrate`
  38.947s and `internal/migrations` 1.572s passed.
- Go build passed. `internal/handler` passed (156.490s). `internal/service`
  passed in 46.474s after clock attribution below. Core collab packages passed
  when given an isolated `collab_*_test` database via
  `COLLAB_TEST_DATABASE_URL`: `collab/migrations` 6.539s,
  `collab/notice` 2.644s, `collab/trace` 2.611s, `collabv1` 25.903s,
  `collabimport` 1.450s. Standard CI regular jobs currently export only
  `DATABASE_URL` with a non-`collab_*_test` name, while these tests fatal unless
  their name matches or `COLLAB_TEST_DATABASE_URL` is set; CI/test wiring needs
  a separate alignment.
- `internal/service` clock-skew attribution: on an unsynchronized container the
  host clock was 70.16–71.16 ms ahead of PostgreSQL; fresh paired databases
  (baseline `d03dadc6f` through `1128`, candidate through `1132`) failed both
  targeted cases identically. On an isolated PostgreSQL with a `+0.071s`
  container clock offset (measured 0.02–0.39 ms) both targeted cases passed on
  baseline and candidate, and full candidate `internal/service` passed.
- Stop-candidate result: deterministic failures remain, so per ARCH-MUL-002
  §3.1 the candidate is stopped rather than accepted. `internal/testutil`
  `TestSharedDatabaseSchemaChangesUseExecDDL` fails with 24 raw-DDL guard
  violations: baseline `d03dadc6f` already has 2 in
  `internal/handler/tenant_saas_test.go`, and the integration branch adds 22 in
  the new collab tests (`collab/migrations`, `collab/notice`, `collabv1`).
  Pre-existing baseline deployment-customization tests also fail identically on
  baseline and resolved: `cmd/multica` `TestResolveSelfHostServerURL` (2
  subcases), `internal/cli` `TestReleaseSourceDefaultsToGitHub`, and
  `internal/selfhosttelemetry` (3 tests). `cmd/server`
  `TestProjectChatRealtimeStopsAtProjectRemoval` fails identically on baseline
  and resolved (websocket closes after 2 frames before `issue:updated`).
  `pkg/agent` full run failed 9 tests; the package source is identical between
  baseline and resolved, and serial reruns on both show the same timing-sensitive
  subset failing (notification-drain truncation, short semantic-inactivity
  timeouts, and process-tree timing). These are not accepted as green: under
  §3.1 any failure stops the candidate and requires the owning follow-up fixes.
- Frontend typecheck/build/tests and browser E2E (`tenant-legacy`, `tenant-dual`,
  `tenant-saas`) were not rerun after the Go gate stopped the candidate; the
  earlier T-16f QA evidence remains separate and cannot substitute for a resolved
  version run. No screenshots were produced in this resolution run.

### Post-fix rerun on `ff60036c7` and current stop-candidate evidence (2026-12-28)

After the architecture ruling, test-only DDL guard fixes were committed as
`ff60036c7ed32f1e268ca0bf9020dfaf3e950c5b` (pushed to the same delivery branch)
and the ARCH §3.1 matrix was rerun on that exact revision. No table structure,
historical migration, product behavior, guard scan rule, or CI workflow was
changed in the fix.

- DDL guard fix evidence: seven collab test files were registered in
  `ownDatabase` only after verifying each test uses a dedicated
  `collab_*_test` database or independent schema with cleanup; they are
  `internal/collab/migrations/{planning_migration_integration_test.go,runner_integration_test.go}`,
  `internal/collab/notice/pg_remediation_integration_test.go`,
  `internal/collabv1/{acceptance_integration_test.go,handover_integration_test.go,planning_remediation_pg_integration_test.go,requirement_integration_test.go}`.
  Each collab package was run sequentially against its own isolated database
  and left zero residual sessions. In `internal/handler/tenant_saas_test.go`,
  the trigger CREATE/DROP statements now use `testutil.ExecDDL` with checked
  errors (function DDL remains raw). `TestSharedDatabaseSchemaChangesUseExecDDL`
  passes; full `internal/testutil` passes (41 pass events, 0 skipped, 4.238s)
  after legacy triggers were present. The guard test is green with no
  allowlist widening or assertion weakening.
- Migrations/build/SQL: fresh migrate up through `1132`, down/up/replay, and
  concurrent-index failure cleanup pass; `internal/migrations` and
  `cmd/migrate` pass; migration-number check reports all 109 added migrations
  free on `upstream/main`; `sqlc generate` produces no diff; `go build ./...`
  passes.
- Backend tests: full `internal/handler` passes (146.876s). Collab packages
  pass with isolated databases: `collab/migrations` 62/0/0,
  `collab/notice` 136/0/0, `collab/trace` 112/0/0, `collabv1` 559/0/0,
  `collabimport` 55/0/0 (pass/fail/skip events; zero residual DB sessions).
  `internal/service` clock attribution was repeated with paired baseline
  `d03dadc6f` through `1128` vs candidate through `1132`: on the unsynced
  container both fail the two targeted cases identically (host clock about
  +77.9 ms); on a container with synchronized clock (host-minus-DB about
  +0.15 ms) both pass, and full candidate `internal/service` passes (45.742s).
- Frontend: `pnpm build` passes (7/7 tasks, 48.069s). `pnpm lint` has warnings
  only (0 errors); `check:ui-tokens` and `check:ui-motion` pass (1863 files).
  `pnpm typecheck` fails only `@multica/desktop#typecheck` in
  `src/main/cli-bootstrap.ts:125` and `src/main/updater.ts:256`; both files
  have zero diff against baseline. Root `pnpm test` fails only the baseline
  `@multica/web` `cli-section.test.tsx` case (`567 passed, 1 failed, 2 skipped`);
  `@multica/core` passes 5331 (`43 skipped`); `@multica/views` has 4 baseline
  failing files (`13031 passed, 4 failed, 27 skipped`); `@multica/desktop` has
  7 baseline failing files (`1321 passed, 60 failed`); the failing web/views/
  desktop test files are unchanged against baseline. `ui`, `collab`, `ee`, and
  `docs` tests pass.
- Browser E2E on synthetic data: `tenant-legacy.spec.ts` passes 1/1;
  `tenant-dual.spec.ts` passes 1/1; `tenant-saas.spec.ts` passes 12/13.
  E2E-04a-UI fails because baseline spec line 492 expects the text
  `The conversion would add you as a member.` while baseline
  `packages/views/locales/en/tenant.json` renders
  `This conversion would add you as a member and cannot be run by your own account...`
  Both files are unchanged between baseline and this revision; recorded as a
  baseline test/copy mismatch, not weakened or edited here. Screenshots exist
  only from the passing legacy/dual/SaaS flows.
- Reproduced baseline/inherited failures that remain blockers: deployment
  customization tests fail identically on candidate and baseline —
  `cmd/multica` `TestResolveSelfHostServerURL` (2 subcases), `internal/cli`
  `TestReleaseSourceDefaultsToGitHub`, `internal/selfhosttelemetry` (3 tests);
  `cmd/server` `TestProjectChatRealtimeStopsAtProjectRemoval` fails
  identically on both (normal WebSocket close after 2 frames before the
  sentinel), which matches the deliberate
  `project:access_revoked` disconnect in `RemoveProjectMember`; and the 13
  individual `pkg/agent` cases show the same timing-sensitive failures on both
  sides with zero source diff (10 fail on both, three pass on one side only;
  full run fails 10). These remain unwaived and are tracked as baseline debt /
  follow-up rulings.
- Still unrun or not fully covered on this revision: a dedicated end-to-end
  run of AC-01 (requirements lifecycle/baseline hand-off), AC-29 (default
  stage flow with role-resolved confirmations), and AC-24 cross-tenant full
  audit/API matrix; full non-tenant project/issue/workflow/Agent/Autopilot
  browser regression suite (backend packages and tenant E2E cover slices);
  AC-18's complete merge-refactor acceptance package; mobile checks; and CI
  collab database wiring (kept separate in `MUL-289`).
- Conclusion: the 24 deterministic DDL guard violations are fixed on the
  pushed revision, but baseline failures and the unrun acceptance checks above
  still stop the candidate for internal completion. Downstream frontend/QA
  tasks remain unreleased, and final acceptance belongs to the user.

### Final convergence rerun on `53c6f8ec9` (2026-12-29)

This section records the final T-16u convergence rerun on the pushed delivery
branch. Earlier simulation and post-fix sections above are retained as history;
where their status statements differ, this section is authoritative for
`53c6f8ec9054ca112b1af040531deba1c47966b8`.

**Delivered revision, merge replay and conflict map**

- Repository `imalvingao/multica`, branch `resolve/t16u-90d4`, commit
  `53c6f8ec9054ca112b1af040531deba1c47966b8`. `upstream/main`
  `0ab6397e7bcb02bd20421d05b39d40a2ce02a88d` is an ancestor
  (`git merge-base --is-ancestor` rc 0); the branch is ahead by 205 commits and
  behind by 0 (`git rev-list --left-right --count upstream/main...HEAD` =
  `0 205`). Before the documentation commit,
  `git ls-remote --exit-code origin refs/heads/resolve/t16u-90d4` returned the
  same `53c6f8ec9054ca112b1af040531deba1c47966b8`.
- Historical replay reproduced the documented `29` textual conflict paths and
  tree `64d8ce77cd6139774e7c95438c2f541ac16bc915` with the two-parent command
  recorded above. None of those paths belong to the extension-owned surface.
- Current/final replay:
  `git merge-tree --write-tree --messages HEAD upstream/main` exits 0 with
  **zero conflicts** and produces tree
  `6254ab6020cc9f721f4e19a21606b51e7799f94b`, which equals `HEAD^{tree}`.
  There are no open conflict-map entries at the final revision and no conflicts
  under extension-owned paths (`server/internal/collab*`,
  `server/cmd/collab-import`, `packages/core/collab`,
  `packages/views/collab`, `apps/collab`, collab-specific `e2e/` and
  `docs/collab-*`). The earlier `05da6ce1c` two-conflict tree and the
  `ff60036c7` stop-candidate evidence are superseded history.
- Final convergence commits after the initial resolution merge
  `2ac67652a` contain the reviewed frontend/desktop baseline remediation and
  tenant E2E alignment, the authorized Darwin process-lineage fix
  (`server/pkg/agent/run_scope_lineage_darwin.go`), the T-16u test/fixture
  stabilizations, and documentation. No new upstream migration or table schema
  changes were introduced in this convergence series.

**Environment and gate results**

Isolated local PostgreSQL 17 (`127.0.0.1:55521`, container `t16u-final-pg`,
synthetic test data only) with a tuned `libfaketime` offset; measured
host-minus-database offset averaged `138.68µs` over 25 samples. Toolchains:
Go `1.23.12`, Node `26.15.0`, pnpm `10.28.2`, Git `2.54.0`. No production
database or real credentials were used.

| Gate | Result |
|---|---|
| Fresh migration up | Passed through `1132_comment_source_task_id_idx`; tenant verification tables, `idx_comment_source_task_id`, `idx_tenant_verification_code_lookup` present; 1097 schema migrations recorded |
| Down to `1128` then replay up | Passed (`rc=0`); replay recreated the final migration state |
| Migration tests | `go test -count=1 ./internal/migrations ./cmd/migrate` passed (`1.034s`, `39.165s`) |
| Migration numbering | `node scripts/check-migration-numbers.mjs --base upstream/main --head HEAD` passed; 109 added migrations free |
| SQL regeneration | `sqlc generate` (`v1.31.1`) exited 0 with no diff |
| Go build | `go build ./...` exited 0 at `53c6f8ec9` |
| `internal/handler` | Passed (`147.586s`; 156s wall), including project, issue, workflow, agent, autopilot, tenant/platform and deployment tests |
| `internal/service`, `internal/testutil` | Passed (`45.452s`, `5.759s`) |
| Collab integration (isolated `collab_*_test` databases) | `collab/migrations` 62 pass, `collab/notice` 136 pass, `collab/trace` 112 pass, `collabv1` 559 pass, `collabimport` 55 pass; 0 fail, 0 skip, 0 residual sessions |
| Regular Go packages | 134 packages run; 133 passed (including `cmd/server`, `cmd/multica`, `internal/cli`, `internal/selfhosttelemetry`). `internal/daemon/repocache` failed only under the default long workdir temp path (clone-copy/hardlink test errors); identical package source passes and `TMPDIR=/tmp/t16u_rc go test -count=1 ./internal/daemon/repocache` passed in `46.506s` |
| `pkg/agent` | Full package passed (`TMPDIR=/tmp/t16u_agent`, `-p 2 -parallel 2`, `325.047s`); targeted Darwin lineage/process-tree tests with `-race -count=3` passed (`25.288s`) |
| Frontend typecheck | `pnpm typecheck --force` passed, 14/14 tasks, `13s`, 0 cached |
| Frontend lint | `pnpm lint --force` passed, 8/8 tasks, `17s`, 0 errors, 26 warnings |
| Frontend tests | `pnpm test --force` passed, 9/9 tasks, `157s`, 0 cached: `@multica/ui` 591/1 skip, `@multica/ee` 31, `@multica/collab` 52, `@multica/docs` 1437, `@multica/web` 568/2 skip, `@multica/core` 5331/43 skip, `@multica/desktop` 1382, `@multica/views` 13040/27 skip |
| Frontend build | `pnpm build --force` passed, 7/7 tasks, `50s`, 0 cached (web 70/70 static pages, docs 915/915) |
| UI token/motion checks | `pnpm check:ui-tokens` and `pnpm check:ui-motion` clean on 1863 files |
| Tenant browser E2E | Final production web build plus final server binary on isolated legacy/dual/SaaS databases: `tenant-legacy.spec.ts` 1/1, `tenant-dual.spec.ts` 1/1, `tenant-saas.spec.ts` 13/13 (including E2E-04a-UI and the tenant-switcher focus repair) |
| Core legacy browser regression | `e2e/agent-mcp.spec.ts` 2/2, `e2e/issues.spec.ts` 10/10, `e2e/project-creator-deletion.spec.ts` 1/1, `e2e/project-resource-ref.spec.ts` 1/1 (14/14, `24.5s`) |

For the SaaS E2E run, the auth rate limiter defaults to 5 sends/minute per IP;
the isolated test server used `RATE_LIMIT_AUTH=1000` and
`RATE_LIMIT_AUTH_VERIFY=1000` so the 13-test fixture could create its many
synthetic users. The first attempt hit HTTP 429 in test setup; the rerun above
passed with all 13 tests, without changing product code. Playwright screenshots
from the passing runs contain synthetic fixtures only and are attached to the
I74-278 delivery evidence rather than committed to the repository.

**AC-01 / AC-18 / AC-24 / AC-29 materials on `53c6f8ec9`**

| Criterion | Evidence now available | Remaining acceptance material / gap |
|---|---|---|
| AC-01 | Requirement lifecycle, baseline confirmation/change, handover, delivery-binding and acceptance flows pass against real PostgreSQL/HTTP in `collabv1` (559 pass), including `TestRequirementPostgresHTTPIntegration`, `TestBaselineChangePostgresIntegration`, `TestHandoverPostgresHTTPIntegration`, `TestExecutionLocalAcceptanceAndStatesPostgresIntegration`, and `TestDefaultWorkflowTemplateS1ToS5Flow`. Tests assert persisted rows, events, outbox rows and notices. | No dedicated browser recording or page screenshot of the requirement-management lifecycle was produced in this rerun; API/DB integration evidence is complete, page evidence remains an acceptance gap. |
| AC-18 | Final merge replay is conflict-free with `upstream/main` as an ancestor; historical replay map preserved; extension-owned paths remain disjoint; migration numbering, SQL regeneration, Go/frontend builds and full regressions pass; tenant E2E passes in all three modes. The integration-point inventory and prior architecture classifications are retained above. | A final path-by-path acceptance-package refresh for the complete 1624-file branch diff and independent QA verification are still required; the code/test gates above are not a substitute for that review. |
| AC-24 | Cross-tenant read/write/isolation and audit coverage passes in full `internal/handler`, `collab/trace` (112), `collab/notice` (136) and `collabv1`; key cases include `TestCrossTenantSearchCollectionIsolation` (cross-tenant issue/project/doc workspace search rejection with no identifier leak and positive controls for both tenants), `TestCrossTenantSearchDenialAuditThroughProductionRouter` (`server/cmd/server`: six cross-tenant issue/project/doc search requests from tenant A member and tenant admin against tenant B through the full production router, asserting generic 404 parity with a missing workspace, no target identifier leakage, response/audit request-ID correlation, desensitized denied audit rows, and no `platform_access` audit row), `TestRequireWorkspaceMemberAuditedRecordsDesensitizedDenial`, `TestRequireWorkspaceRoleFromURLAuditedRecordsRoleDenial`, `TestRequireWorkspaceMemberAuditedKeepsDenialWhenAuditFails`, `TestPlatformContentIssuesCommentsAndSearch` (same-tenant issue/project/doc results and read audit, no cross-tenant leakage, non-platform tenant admin denial), `TestPlatformContentReadOnlyAuditAndFailureClosed`, `TestPlatformContentReadOnlyRoutes`, `TestTenantQueryScopeIsolationAndTaskColumns`, `TestTenantGovernanceReplaySixFlows`, `TestTenantGovernanceRevokedMembershipDenied`, `TestProjectAndTenantScopeAuthorization`, `TestTenantTaskTokenRealBindingAndRevocation`, and trace FDM/read-without-widening tests. SaaS E2E covers platform read-only views, restricted guest, tenant switching and invitation boundaries. | No single exported cross-tenant endpoint matrix report was generated in this rerun; the evidence is the passing test suites and E2E screenshots above. |
| AC-29 | `TestDefaultWorkflowTemplateS1ToS5Flow`, `TestAcceptancePostgresHTTPIntegrationLifecycle`, `TestAcceptancePostgresHTTPIntegrationFinalFallbackUserFinalAgent`, `TestAcceptanceHTTPFinalFallbackChainAndBlocks`, agent-confirmation rejection tests, separation-of-duties/gate tests and people-resolver tests all pass in `collabv1`; full `collabv1` 559 pass and `internal/handler`/`internal/service` pass. | No browser recording of the full product-to-final-acceptance stage flow was produced in this rerun; backend integration/HTTP evidence is green and user final acceptance remains with the user. |

**P0 denial-audit rectification (2026-12-29, ARCH-MUL-002 rev7 / REQ-MUL-002 rev13)**

- Architecture review found that the prior cross-tenant search isolation test
  pinned zero denial audit rows for rejected workspace-search requests. The
  unified workspace auth boundary now records desensitized denial audit events
  through the audited middleware constructors wired into every production
  workspace route group (including the public MCP backend router): category
  `auth`, action `authz.workspace_access_denied`, result `denied`, target type
  `workspace_access`, with actor identity, reason code, route template, method,
  source, request ID and source IP. Denied responses remain generic 404/403
  responses and add `X-Request-ID` for correlation; tenant/workspace/project/
  target scope IDs are intentionally omitted from the denial event to avoid
  leaking a foreign target. Audit insert failures are logged and never change
  the denial response. The zero-audit expectation was removed from
  `TestCrossTenantSearchCollectionIsolation`; six cross-tenant issue/project/doc
  search requests from a tenant A ordinary member and tenant admin against a
  tenant B workspace are verified end to end through the full production router
  in `TestCrossTenantSearchDenialAuditThroughProductionRouter`, preserving the
  generic 404, no identifier leakage, positive own-tenant search controls and
  platform `platform_access` audit isolation. Verification evidence is recorded
  in the delivery report for this change.

**Push gate, unresolved items and acceptance gaps**

- Push gate: the delivered branch head before this documentation commit was
  `53c6f8ec9054ca112b1af040531deba1c47966b8` and matched `git ls-remote
  --exit-code origin refs/heads/resolve/t16u-90d4`. The documentation commit
  adding this section is pushed to the same branch; its exact commit SHA and
  remote equality check are recorded in the I74-278 delivery comment (embedding
  them here would change that SHA). No PR is currently open for this branch.
- Independent QA re-verification of the final branch and architecture re-review
  are still pending; they must not be inferred from this developer rerun.
- CI collab database wiring (`MUL-289`) remains separate: CI exports only a
  non-`collab_*_test` `DATABASE_URL`, so collab integration suites skip unless
  `COLLAB_TEST_DATABASE_URL` or a matching database name is provided.
- Full non-tenant browser regression remains limited to the 14 selected core
  specs above; project/issue/workflow/agent/autopilot coverage is otherwise in
  the full Go and frontend unit suites. There is no dedicated browser spec for
  workflow or autopilot in this repository.
- Mobile checks, real external email/SMS provider delivery, long-running soak,
  and desktop installer packaging were not run in this rerun (existing scope
  limitations). The `repocache` gate needs a short temporary directory in this
  host environment; it passed with that environment override and no source
  change.
- I74-292 (PDF test locale locator compatibility) is a separate frontend test
  task and was not modified by this server convergence rerun.
- No baseline failure that previously blocked the gate remains failing in the
  packages recorded above on `53c6f8ec9`; any future acceptance decision,
  including final user acceptance, remains outside this developer report.

### Fork-only differences (旧分叉差异单列)

- Fork deployment commit `771373c44` (`771373c4477f7840ecfaddfe50453a4c10b1b5f7`,
  2026-12-22, `chore(selfhost): configure 0.17.2 deployment for alvin-ai-thoru`,
  19 files) permanently configures the self-hosted build to disable upstream
  auto-update, GitHub release lookups, analytics, and self-host telemetry, and
  sets a self-hosted fallback server URL. This is a deliberate fork behavior
  difference, not an upstream defect. Per the product ruling on `MUL-290` and
  the user decision `align_tests_to_fork`, the fork behavior is retained and
  the stale upstream test expectations were aligned (test code only):
  - `cmd/multica` `TestResolveSelfHostServerURL`: 2 subcases now expect the
    self-hosted fallback URL with `userProvided=false`; the remaining 6
    subcases and precedence assertions are unchanged.
  - `internal/cli` `TestReleaseSourceDefaultsToDisabledReleaseLookups`: asserts
    that the default release API base is empty and both release lookups return
    the disabled-self-hosted-build error, while preserving fallback download
    URL and override behavior.
  - `internal/selfhosttelemetry`: default `DoNotTrack` handling asserts
    telemetry disabled for all inputs, startup logs the self-contained-build
    disabled message, and the default constructor creates no store, collector,
    or sender and sends nothing.
- The 13 `pkg/agent` baseline cases were first stabilized in test code and
  test fixtures (fake agent scripts replaced by deterministic test-binary
  fixtures, widened observation margins relative to production thresholds, and
  zombie-aware cleanup polling matching the production process scan). Product
  thresholds and test assertions were not changed or reduced.
- Review of that revision exposed a production run-scope cleanup defect in the
  Darwin lineage tracker (`pkg/agent/run_scope_lineage_darwin.go`), reproduced
  and diagnosed from `TestWaitOwnedProcessTreeStopsDetachedSystemBinaries`. A
  followed parent could fork a child after the listing snapshot that first saw
  the parent but before its kqueue watch was installed. If the parent then
  exited, the tracker could drop the parent before the next listing. The child
  had been reparented to launchd but kept the parent's process group, so the
  run-scope scan no longer had a followed process group linking it to the run.
  The same loss could occur when an already-exiting parent could not be watched
  and was dropped in the listing where it first appeared. With the user's
  `allow_prod_fix` authorization on `MUL-290`, the minimal production fix:
  - requests a process listing on `NOTE_EXIT` before forgetting the exited
    process, and
  - keeps an unwatched process for one more listing before forgetting it, so a
    child forked after the prior listing's snapshot can still link through the
    parent's process group.

  No production thresholds, ownership checks, or test assertions were weakened.
  A deterministic regression test,
  `TestLineageKeepsUnwatchedParentForNextListing`, fails on the previous
  revision and passes with the fix; the existing process-tree stop test is
  unchanged. The fix revision was reverified with the deployment packages, the
  13 targeted `pkg/agent` cases (including `-race`), the `cmd/server`
  project-removal realtime tests against a real database, and consecutive
  unmodified full-package `pkg/agent` rounds; results are recorded on `MUL-290`.
- Product behavior changes beyond fixing this Darwin run-scope cleanup race:
  none. The full §3.1 matrix is rerun after the convergence merge and is not
  claimed green from this follow-up alone.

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
  via shared queries. Cross-tenant collection search for issues, projects and
  docs is rejected at the shared workspace auth boundary before any handler
  runs: the response remains the generic 404 without exposing whether the target
  workspace exists, while the audited middleware constructors used by the
  production router record a desensitized denial event (category `auth`,
  action `authz.workspace_access_denied`, result `denied`, empty
  tenant/workspace/project/target IDs, route-template metadata and request ID
  correlation via the response `X-Request-ID`). Collection query isolation is
  covered by `TestCrossTenantSearchCollectionIsolation`; the full production
  router, six cross-tenant requests, denial audit correlation and platform
  audit isolation are covered by
  `TestCrossTenantSearchDenialAuditThroughProductionRouter` and the two-tenant
  negative assertions in `TestPlatformContentIssuesCommentsAndSearch` (platform
  content results and their `platform.content.read` audit stay
  tenant-scoped).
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
