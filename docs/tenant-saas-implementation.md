# Multi-tenant SaaS (0.17.3.01) — Implementation Notes

Product label `0.17.3.01` is not a git branch/tag and does not change
`apps/desktop/package.json` or `apps/web/package.json` versions. Integration
branch: `feat/0.17.3.01-multitenant-saas` (single PR to `main`).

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

- Frontend M0 contract skeleton/UI is not in this repository branch; server
  endpoints are ready for the frontend task when it materializes.
- `plugin_storage` per-namespace keying is added to schema/queries migration
  wise, but the plugin storage service still keys by `(installation, scope,
  scope_id, key)` for legacy callers; task-token namespace forcing needs a
  follow-up wiring patch and is not claimed verified.
- Realtime socket fanout and scheduled-task rechecks on tenant suspension /
  membership removal rely on task cancellation, token revocation and epoch
  invalidation done at mutation time; dedicated WebSocket disconnect tests
  were not executed here.
- Search and some legacy endpoints honor project visibility/tenant membership
  via shared queries, but cross-tenant search-collection enforcement has not
  been covered by a dedicated automated test.
- `dual`/`tenant` runtime preflight was validated indirectly through
  `tenant-migrate verify` and `CheckRuntimeReady`; a full process boot against
  an isolated dual DB was not exercised.
- Real SMTP/Resend/Aliyun/Tencent delivery was not exercised (network/provider
  credentials unavailable); log mode and signing code paths are unit-tested
  only where applicable.
