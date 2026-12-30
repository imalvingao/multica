# Tenant Governance Route Convergence

Server-side convergence of tenant registration, platform review, read-only
content audit, tenant suspension, member offboarding, and agent ownership
routes. The three route registration functions in
`server/internal/handler/tenant_routes.go` stay in place as thin mounts; the
business rules live in the `server/internal/tenantgov` use-case package.

Design basis: tenant SaaS architecture design §3.1 (route convergence) and
tenant SaaS requirements §13.1 (minimal tenant loop).

## Package layout

| Path | Responsibility |
| --- | --- |
| `server/internal/tenantgov/mode.go` | `MULTICA_TENANT_MODE` parsing (`legacy` default, `dual`, `tenant`) and capability predicates (`SaaSEnabled`, `IsTenant`, `PlatformConsoleEnabled`, `OnboardingEnabled`). |
| `server/internal/tenantgov/routes.go` | Shared `Decision` type, guard matrix (`RouteGuard`), and the canonical 92-route inventory (`RouteInventory`). |
| `server/internal/tenantgov/rules.go` | Pure decision rules for application review, tenant activate/suspend/resume, platform admin, content read-only/audit fail-closed, invitation accept/decline, member removal/leave, and agent transfer create/decide. |
| `server/internal/tenantgov/usecase.go` | Suspension convergence SQL (`SuspendConvergence`) that cancels or marks in-flight tenant tasks. |
| `server/internal/tenantgov/replay.go` | 43 replay scenarios across six flows; each scenario has expected decisions per mode and can be executed in every mode. |

Handler adapters (`tenant_common.go`, `tenant_platform.go`,
`tenant_invitation.go`, `tenant.go`, `agent_scope.go`) translate
`tenantgov.Decision` into the existing `authz`/HTTP error shapes, so response
status codes, error codes, and legacy behavior are unchanged.

## Rollout guard matrix

`RouteGuard(mode, guard, method, path)` reproduces the middleware decision
order.

| Guard | `legacy` | `dual` | `tenant` |
| --- | --- | --- | --- |
| `GuardPlatformSaaS` | 404 `not_found` | allow | allow |
| `GuardPlatformContentRead` | 404 `not_found` | GET/HEAD allow, other 405 `method_not_allowed` | GET/HEAD allow, other 405 `method_not_allowed` |
| `GuardOnboarding` | 404 `not_found` | 403 `tenant_mode_unavailable` | allow |
| `GuardTenantControlPlane` | 404 `not_found` | GET/HEAD and `/migration/conflicts/resolve`, `/migration/access-conversion/batch` allow; other 403 `tenant_mode_unavailable` | allow |
| `GuardTenantModeFull` | 404 `not_found` | 403 `tenant_mode_unavailable` | allow |

The route inventory covers 92 methods/patterns: 19 platform, 31 read-only
content reads, 7 onboarding, 20 tenant console, 5 workspace governance, and 10
agent governance routes. `TestRouteInventoryMatchesGuardMatrix` (under
`server/internal/tenantgov`) mounts all three registration functions on a fresh
chi router, walks every registered route with `chi.Walk`, and fails if the
registered method+pattern set drifts from `RouteInventory`.

## Replayed governance flows

The six flows named by the architecture design are covered by both pure replay
scenarios and DB-backed handler integration tests:

1. **Registration review** — approve/reject onboarding applications; approval
   activates the tenant, grants the applicant an active admin membership, and
   writes `tenant.application.approved`, `tenant.admin.assigned`, and
   `tenant.activated` audit rows. Rejection requires a non-empty reason and
   records `tenant.application.rejected`.
2. **Invitation accept/decline** — idempotent acceptance, invitee scoping,
   expired invitations (410), decline persistence, and first-admin activation of
   `pending_admin` tenants; restricted guests still require migration
   confirmation.
3. **Superadmin read-only audit** — platform content reads write
   `platform.content.read` audit rows and fail closed when audit insert fails;
   non-platform callers receive 403 `platform_required`; content mutations are
   rejected with 405 `method_not_allowed`; `/api/platform/audit-events` is
   platform-admin only.
4. **Tenant suspension** — requires a non-empty reason, transitions the tenant
   to `suspended`, and cancels/stops in-flight tasks with
   `stopped_reason='tenant_suspended'` through `SuspendConvergence`.
5. **Member exit** — removal and self-leave clear workspace memberships, set
   membership status to `removed`/`left`, write `tenant.member.removed` audit
   rows, and keep the last-active-admin guard (`409 last_tenant_admin`).
6. **Agent ownership transfer** — transfer creation pauses the agent
   (`paused_pending_transfer`); accept moves manager and owner to the recipient
   and reactivates the agent; reject keeps the current manager and reactivates
   the agent.

## Verification

Run from `server/`:

```bash
go test ./internal/tenantgov/... ./internal/tenantctx/... ./internal/authz/... -count=1
DATABASE_URL='postgres://…' go test ./internal/handler/ \
  -run 'Test(TenantGovernanceReplaySixFlows|TenantModeGateMatrix|TenantInvitation|TenantMember|PlatformContent|AgentTransfer|Offboarding|AgentCreateScopes)' -count=1
```

The DB-backed tests require a PostgreSQL instance with all migrations applied.

Known pre-existing branch issue: `TestOnboardingPhoneVerificationSendAndVerify`
fails on the isolated database because migration
`988_tenant_verification.up.sql` allows onboarding verification purposes while
the later upstream migration `1110_verification_code_two_factor_purpose.up.sql`
replaces the same check constraint with only `login`, `account_deletion`, and
`two_factor`. This ordering conflict predates the route convergence work and is
tracked separately; no historical migration was modified here.
