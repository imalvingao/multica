# Multi-tenant SaaS Operations Guide

This guide covers configuration, two-phase migration, and startup preflight for
the multi-tenant SaaS capability (tenant / workspace / project boundaries,
self-service onboarding, platform console). Default mode is `legacy`: existing
single-workspace deployments behave as before and new tenant APIs stay hidden.

## Environment variables

### Tenant mode

| Variable | Default | Description |
| --- | --- | --- |
| `MULTICA_TENANT_MODE` | `legacy` | `legacy` (default, no new checks), `dual` (tenant data required, legacy reads still allowed during rollout), `tenant` (full enforcement) |
| `PLATFORM_CONSOLE_ENABLED` | `true` | Exposes `/api/platform/*` to DB-verified platform admins |
| `PLATFORM_ADMIN_EMAILS` | empty | Comma-separated emails bootstrapped as `super_admin` at server start (existing users only; idempotent) |
| `TENANT_ONBOARDING_ENABLED` | `true` | Exposes `/api/onboarding/*` self-service application APIs (primary; `ONBOARDING_ENABLED` is accepted as a fallback when unset) |
| `MULTICA_TENANT_MIGRATION_ENABLED` | `false` | Enables `tenant-migrate preflight/apply/rollback` (write commands); read-only `inventory/verify` stay available |

Mode gating: `legacy` does not mount any new tenant/platform/onboarding routes
(existing `/api/invitations` keeps its legacy bare-array response). `dual`
mounts the platform console (unless `PLATFORM_CONSOLE_ENABLED=false`), the
tenant migration/conflict-confirmation endpoints, and enables tenant
invitations in `/api/invitations`; self-service onboarding and other
tenant/workspace/agent governance writes stay unmounted. `tenant` mounts the
full surface.

`dual` and `tenant` are fail-closed at startup: the server refuses to boot
unless migrations 987–993 are applied, `tenant_migration_state.phase='applied'`,
ownership columns are complete, and (in `tenant` mode) the default tenant is
active with at least one active tenant admin. `legacy` always boots.

### Verification delivery (SMTP and SMS are configured independently)

Email channel:

| Variable | Description |
| --- | --- |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_PASSWORD` | SMTP delivery |
| `SMTP_FROM_EMAIL` | Envelope and header sender; falls back to `RESEND_FROM_EMAIL` |
| `SMTP_TLS` | `implicit` (aliases `smtps`, `ssl`) starts TLS on connect; `starttls` upgrades when advertised; defaults to `implicit` on port `465` and `starttls` otherwise |
| `SMTP_TLS_INSECURE` | Set `true` only to skip TLS certificate verification (strict verification is the default) |
| `SMTP_EHLO_NAME` | EHLO/HELO name announced to strict relays |
| `RESEND_API_KEY`, `RESEND_FROM_EMAIL` | Resend delivery (used when SMTP is absent) |
| `SMTP_USE_LOG_MODE` | Force email log mode |

The same SMTP transport and configuration apply to login, onboarding and
notification email delivery; SMTP delivery authenticates with `PLAIN` and falls
back to `LOGIN` when the relay rejects `PLAIN`.

SMS channel:

| Variable | Description |
| --- | --- |
| `SMS_PROVIDER` | `aliyun` or `tencent` |
| `SMS_ALIYUN_ACCESS_KEY_ID`, `SMS_ALIYUN_ACCESS_KEY_SECRET`, `SMS_ALIYUN_SIGN_NAME`, `SMS_ALIYUN_TEMPLATE_CODE` | Aliyun SMS |
| `SMS_TENCENT_SECRET_ID`, `SMS_TENCENT_SECRET_KEY`, `SMS_TENCENT_APP_ID`, `SMS_TENCENT_SIGN_NAME`, `SMS_TENCENT_TEMPLATE_ID` | Tencent SMS |
| `SMS_USE_LOG_MODE` | Force SMS log mode |

When a channel has no provider configured it runs in **log mode**: the code is
still generated, stored hashed, rate-limited and verified exactly like a real
send, and is logged with `[verification-log-mode]` (target masked, request id
included). Log mode never skips verification.

Production protection: with `APP_ENV=production`, the server refuses to start
if either channel is in log mode unless **both**
`VERIFICATION_ALLOW_LOG_MODE_IN_PRODUCTION=true` and
`VERIFICATION_LOG_MODE_ACK=true` are set (controlled trial only), and refuses
`MULTICA_DEV_VERIFICATION_CODE` entirely. `/api/config` reports
`tenant_mode`, `onboarding_enabled`, `platform_console_enabled`, `join_flow`
and per-channel verification modes (never secrets).

## Two-phase migration

`987`–`992` add tenant tables and nullable ownership columns. `993` is the
explicit constraint boundary (`SET NOT NULL` on `workspace.tenant_id` and
`agent.tenant_id/scope_type/scope_id`) and deliberately fails until backfill is
complete. `994`–`1020` add concurrent indexes and may run after `993`.

1. Not in tenant mode: `migrate up --to 992` (existing DDL only).
2. Inspect: `tenant-migrate inventory --report-dir ./reports` (read-only; produces
   `permission-inventory.json`, `conflicts.json`, `tenant-migration-report.md`).
3. Preflight: `MULTICA_TENANT_MIGRATION_ENABLED=true tenant-migrate preflight --report-dir ./reports [--allow-conflicts]`.
   `DEFAULT_TENANT_ADMIN_EMAIL` (or `--admin-email`) selects the default tenant
   admin among existing workspace owners; without it the tenant is created
   `pending_admin` and no owner is auto-promoted.
4. Backfill: `MULTICA_TENANT_MIGRATION_ENABLED=true tenant-migrate apply --report-dir ./reports`.
   Conflicts (`guest_membership`, `legacy_project_visibility`,
   `legacy_private_project_admin_access`, `private_agent_scope`, ...) are
   reported; legacy access is preserved until converted via
   `/api/tenants/{id}/migration/conflicts` or project access-conversion APIs.
5. `migrate up --to 993` — succeeds only after backfill; then `migrate up` for
   indexes `994`–`1020`.
6. Verify: `tenant-migrate verify --report-dir ./reports` must exit `0` with
   `ready_for_tenant_mode=true`. Before `993`, verify exits non-zero with
   blocker `constraint_migration_pending` (expected).
7. Start the server with `MULTICA_TENANT_MODE=dual`; assign/confirm tenant admin
   via platform console if needed; verify again; then switch to `tenant`.

### Rollback

1. Rollback requires `993` to be **down** first: `migrate down --to 992`.
   `tenant-migrate rollback` refuses while `993` is active.
2. `MULTICA_TENANT_MIGRATION_ENABLED=true tenant-migrate rollback --report-dir ./reports`
   (clears migration run ownership and the default tenant created by this run;
   refuses if new tenant data appeared after apply).
3. `migrate down --to 986`.

An isolated drill with synthetic data and every negative path is scripted in
`scripts/tenant-migrate-drill.sh` (`DATABASE_URL` must target a disposable
database).

## Startup preflight troubleshooting

- `constraint_migration_pending`: `migrate up --to 993` not applied (or
  backfill not run). Do not switch out of `legacy` yet.
- `default_tenant_has_no_active_admin`: apply ran without an admin. Assign an
  admin through the platform API (`POST /api/platform/tenants/{id}/admins`) or
  re-run `apply --admin-email`, then `verify`.
- `guest_not_restricted`: unresolved legacy guest conflict; resolve with
  `POST /api/tenants/{id}/migration/conflicts`.
- `legacy_project_visibility` / `legacy_private_project_admin_access`: expected
  until project access conversion is applied; legacy reads remain available via
  `legacy_access=true`.

## Route surface (all authenticated unless noted)

- Plugin storage: task tokens (`mat_`) calling `/v1/storage/{scope}` or the
  plugin bridge are forced to the token's workspace and
  `execution_namespace`; the client-supplied scope is ignored. Ordinary
  callers always address the legacy empty namespace, so they cannot read task
  namespace rows. Cross-namespace reads return 404.
- Platform console: `/api/platform/me`, `/api/platform/tenants` (list/create/
  get/update/suspend/resume/activate), `/api/platform/tenants/{id}/admins`
  (assign/revoke), `/api/platform/tenants/{id}/applications` (review),
  `/api/platform/tenants/{id}/migration` (reports/conflicts),
  `/api/platform/audit-events`, and read-only content endpoints
  (`/api/platform/tenants/{id}/content/...` including workspace attachments,
  autopilots/runs and tenant-agent chat sessions/messages; `GET/HEAD` only,
  writes return 405).
  Every content access writes a fail-closed `platform.content.read` audit event
  before any data is returned; credentials/secrets are excluded by DTO
  allowlist.
- Invitations: `GET /api/invitations` returns
  `{tenant_invitations, workspace_invitations}` in `dual`/`tenant` (legacy
  returns the old workspace array); `POST /api/invitations/{id}/accept` and
  `/decline` accept both workspace and tenant invitations. Only the target
  account may accept/decline; expired invitations return 410; acceptance is
  idempotent; accepting the first admin invitation of a `pending_admin` tenant
  activates it in the same transaction; `pending_review` stays pending until
  platform activation; restricted guests get 409 `guest_confirmation_required`
  and are never auto-promoted.
- Onboarding: `/api/onboarding/applications` (create/list own/get/patch/
  submit), `/{id}/verifications` (send email/phone code), `/{id}/verifications/
  verify`.
- Tenant governance: `/api/tenants` (memberships), `/api/tenants/{id}`
  (members, invitations, workspaces, agents, audit-events, directory,
  migration/conflicts), `PATCH /api/tenants/{id}`, admin transfer.
- Workspace/project/agent: join requests, project access conversion, agent
  scope-change requests, transfers, pause/resume.

## Revocation and scheduled triggers

- Tenant suspension disconnects every WebSocket bound to the tenant's
  workspaces; workspace member removal removes project memberships and closes
  that member's sockets; project member removal cancels/stops project-scoped
  runs (`stopped_reason=project_access_revoked`) and closes that user's
  workspace socket.
- WebSocket handshake and batch write authorization require an active tenant
  and active tenant membership in `dual`/`tenant` mode.
- Autopilot scheduled/planned/webhook dispatches, issue wakeups and chat
  wakeups re-check tenant status and the creator/requester's active tenant
  membership at trigger time; failures are recorded as `stopped_unauthorized`
  (autopilot skipped run reason code, wakeup disabled/last_error or end
  reason).

## Production checklist

- [ ] `TENANT_ONBOARDING_ENABLED` set as intended (it is primary over legacy `ONBOARDING_ENABLED`)
- [ ] `APP_ENV=production`, real SMTP/Resend and Aliyun/Tencent SMS configured
      (verify `/api/config` reports `smtp`/`resend`/`aliyun`/`tencent`).
- [ ] `PLATFORM_ADMIN_EMAILS` limited to named operators; `/api/platform/me`
      checked after deploy.
- [ ] Backup taken before `migrate up --to 992`; `inventory` and `verify`
      reports archived.
- [ ] `tenant-migrate verify` exits 0 before enabling `dual`/`tenant`.
- [ ] Reverse proxy forwards `X-Tenant-ID` (and existing `X-Workspace-ID`);
      the API's CORS allowlist includes `X-Tenant-ID` for browser clients.
- [ ] Rollback runbook includes `migrate down --to 992` before
      `tenant-migrate rollback`.
