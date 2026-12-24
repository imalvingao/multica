# Multi-tenant SaaS (0.17.3.01) — Implementation Notes

Product label `0.17.3.01` is not a git branch/tag and does not change
`apps/desktop/package.json` or `apps/web/package.json` versions. Integration
branch: `feat/0.17.3.01-multitenant-saas`, which includes the merged frontend
branch `feat/0.17.3.01-frontend` (`3f59ab4ed`, single PR to `main`).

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
  exposure.
- **Contract alignment (frontend integration)**: `GET /api/invitations`
  envelope + tenant invitation accept/decline; `restricted_items` member list;
  single-member PATCH/admin-transfer responses; `GET /api/agents/{id}/transfers`;
  top-level scope-request/transfer/lifecycle DTOs; platform content attachments
  list, autopilots/runs and agent chat-sessions/messages; `TENANT_ONBOARDING_ENABLED`
  primary with `ONBOARDING_ENABLED` fallback; mode-gated route mounting
  (`legacy` none, `dual` platform + migration/conflict entry, `tenant` full).
- **R7 enforcement**: task tokens are forced to workspace scope + token
  `execution_namespace` in plugin storage; ordinary callers only see the empty
  namespace; SQL/sqlc carry `execution_namespace` in every plugin storage query
  and quota check.
- **Revocation**: realtime disconnect on tenant suspend, workspace/member
  removal, and project member removal; WS handshake/write checks active tenant
  and membership; scheduled/planned/webhook triggers re-check tenant/membership
  and record `stopped_unauthorized`.
- **C5 integration**: workspace closed-by-default join requests and access
  conversion; members-only project default and legacy access preservation;
  agent scope-change/transfer/pause flows; task claim fixes
  `execution_namespace`/tenant/scope and binds task tokens to epoch; workspace
  member removal cascades project membership; daemon injects
  `MULTICA_EXECUTION_NAMESPACE`/`MULTICA_PROJECT_ID`/`MULTICA_TENANT_ID` and
  shards Hermes memory, Codex session stores and task roots by namespace,
  failing closed in `tenant` mode when the namespace is missing.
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
  handler suite on a migrated database; isolated migration/rollback drill
  `scripts/tenant-migrate-drill.sh`.
- Actual results and environment are recorded in the I74-197 delivery comment.

## Known limitations / not yet verified

- Frontend desktop routes for `/apply`, `/tenants/*`, `/platform/*` remain
  web-only per the frontend delivery note; E2E (`e2e/tenant-saas.spec.ts`) was
  not executed in this delivery (requires a running web dev server plus the
  API; backend dual/tenant boot was verified separately).
- WebSocket disconnect is enforced for suspended tenants, removed workspace
  members and removed project members (existing sockets close and must
  reconnect); per-event project-visibility filtering on an already open
  workspace socket after a project-only membership change relies on that
  disconnect, not a separate payload filter.
- Search and some legacy endpoints honor project visibility/tenant membership
  via shared queries, but cross-tenant search-collection enforcement has not
  been covered by a dedicated automated test.
- Real SMTP/Resend/Aliyun/Tencent delivery was not exercised (no provider
  credentials); log mode, channel resolution, masking and production guards
  are covered by `internal/notify` and `internal/verification` tests.
- Full server boot was verified for `dual` and `tenant` against an isolated
  migrated database, and fail-closed startup was verified before 993; a
  long-running soak/ui E2E against the booted process was not performed.
