# Tenant Context Adapter and Revocation Comparison Set

This document describes the phase-1 tenant context adapter for the HTTP
middleware: the access points it wraps, the unified `ScopePort` contract, the
`legacy` / `dual` / `tenant` modes, the shadow comparison gate, the revocation
comparison set, and the verification steps. It matches the implementation in
`server/internal/tenantctx` and the hooks in
`server/internal/middleware/auth.go` and
`server/internal/middleware/workspace.go`.

## 1. Mode selection

The mode is read from the `MULTICA_TENANT_MODE` environment variable on each
request. Values are trimmed and lower-cased. Any value other than `dual` or
`tenant` is treated as `legacy`.

| Mode | Tenant checks | Authority | Behavior |
| --- | --- | --- | --- |
| `legacy` (default) | Off | Legacy middleware | No tenant context query, no authz epoch query, no header checks. Existing behavior is unchanged. |
| `dual` | On | Legacy decision | Runs both the legacy decision and the unified port, compares them through the gate, and always responds with the legacy decision. Differences are logged. |
| `tenant` | On | Unified port | Runs both decisions through the gate. While the gate is open the port decides; once the gate latches it falls back to the legacy decision for the rest of the process. |

## 2. Access points and retained legacy checks

| Access point | Location | Legacy checks retained |
| --- | --- | --- |
| Task-token revocation | `server/internal/middleware/auth.go` (`Auth`) | Revoked token returns `401 {"error":"token revoked","code":"token_revoked"}`. A missing epoch row defaults to epoch 1; an epoch lookup error or a mismatching epoch returns the same 401. |
| Task-token lookup failures | `server/internal/middleware/auth.go` (`Auth`) | Not found returns `401 {"error":"invalid token"}`; lookup unavailable returns `503`; canceled request returns `499`. These remain before the gate and are unchanged in all modes. An expired token has no lookup row, so it takes this `not found` branch and is rejected before the gate; it is not shadow-compared online (the adapter covers the same outcome in the revocation comparison set). |
| Workspace tenant context | `server/internal/middleware/workspace.go` (`RequireWorkspaceMember` chain) | Missing tenant context returns `404 not_found`. A non-empty `X-Tenant-ID` that differs from the workspace tenant returns `403 forbidden`. A `task_token` actor whose `X-Task-Tenant-ID` differs from the workspace tenant returns `401 token_revoked`. Suspended tenants return `403 tenant_suspended`; other non-active statuses return `404 not_found`. Restricted guests with a non-guest role return `404 not_found`. Human memberships that are not active (except a restricted guest acting as guest) return `404 not_found`. |

Checks that run before the tenant hooks (token binding to workspace, PAT
binding, missing or malformed `X-User-ID`, workspace UUID parsing, membership
lookup, machine-role capping, guest refusal, role whitelist) are untouched.
Client-supplied `X-Actor-Source`, `X-Agent-ID`, `X-Task-ID`, `X-Authz-Epoch`,
`X-Task-Execution-Namespace`, and `X-Task-Tenant-ID` headers are still stripped
at the start of `Auth`.

The legacy tenant check body is kept independently as
`legacyWorkspaceTenantDecision` in `workspace.go`, so `dual` and a latched
`tenant` gate continue to use the exact pre-adapter decision and response
shape. Task-token revocations and epoch mismatches build the same legacy
decision inline in `auth.go`.

## 3. Unified `ScopePort` contract

`server/internal/tenantctx` defines the interface and the default adapter:

```go
type ScopePort interface {
    AuthorizeToken(ctx context.Context, mode Mode, facts TokenFacts) Decision
    AuthorizeWorkspace(ctx context.Context, mode Mode, facts WorkspaceFacts) Decision
}
```

`Decision` carries `Allow`, `Status`, `Code`, and `Message`. The default
`Adapter` (`NewAdapter()`) has no database access; callers gather facts in the
middleware and pass them in:

- `TokenFacts`: token state (`active`, `not_found`, `lookup_unavailable`,
  `request_canceled`), `Revoked`, `TokenEpoch`, `CurrentEpoch`, `EpochFound`,
  and `EpochLookupErr`.
- `WorkspaceFacts`: `MemberFound`, `TenantContextFound`, `WorkspaceTenantID`,
  `TenantHint`, `ActorSource`, `TaskTenantBinding`, `TenantStatus`,
  `RestrictedGuest`, `MemberRole`, and `MembershipStatus`.

`AuthorizeToken` returns the token lookup failures unchanged, denies revoked
tokens, and when tenant checks are enabled compares the token epoch with the
current epoch. A missing epoch row resolves to `DefaultUserAuthzEpoch` before
the facts are built; a lookup error fails closed as `401 token_revoked`.

`AuthorizeWorkspace` first keeps the shared `MemberFound` denial, allows
immediately in `legacy` mode, and otherwise applies the tenant checks in the
same order as the legacy block: tenant context, tenant hint, task-token tenant
binding, tenant status, restricted guest, and human membership status.

`tenantScopePort` in `middleware/workspace.go` is the package-level seam that
holds the active port. Production uses `tenantctx.NewAdapter()`; tests may
replace it to exercise gate latching and fallback.

## 4. Shadow comparison gate

`tenantctx.Gate` (`DefaultGate()`) compares the legacy and port decisions:

| Verdict | Condition | Effect |
| --- | --- | --- |
| `match` | Both allow or both deny identically | None. While open, `tenant` mode uses the port decision. |
| `expansion` | Legacy denies, port allows | Latches the gate and logs a warning and an error. Returns the legacy denial in both `dual` and `tenant` mode. |
| `unexplained` | Legacy allows while the port denies, or both deny with a different status, code, or message | Latches the gate and logs a warning and an error. No stricter-denial exception is approved in the current baseline, so a narrowing difference is treated as unexplained. Returns the legacy decision in both `dual` and `tenant` mode. |
| `legacy` | `legacy` mode | Returns the legacy decision. The gate is not consulted and does not latch. |
| `stopped_fallback` | Gate already latched | Returns the legacy decision built by the current mode's path. |

In `dual` mode the gate always returns the legacy decision. In `tenant` mode
it returns the port decision only while open and not latched. Falling back
means using the legacy decision computed by the current mode: the middleware
still runs the tenant-context and epoch checks and still builds both
decisions, and only the enforcement result switches to the legacy one. It does
not switch the request to `legacy` mode. Once latched, every later request in
the process falls back in the same way; the gate does not reset itself.
`Gate.Reset()` exists for tests and controlled operator restarts. The latch is
process-wide and shared across stages (workspace tenant checks and task-token
epoch checks); restarting the process clears it.

Observability is structured logging through `log/slog`:

- Every non-match verdict logs a warning `tenantctx shadow decision difference`.
- A latched difference (expansion or unexplained) additionally logs an error
  `tenantctx switch stopped; falling back to legacy decision`.
- Fields are `mode`, `stage`, `verdict`, `old_allow`, `old_status`,
  `old_code`, `new_allow`, `new_status`, `new_code`, and `switch_stopped`.
  Request paths, user IDs, tenant IDs, and tokens are not logged.

## 5. Revocation comparison set

`tenantctx.RevocationSet()` returns a fixed matrix of 24 scenarios (9 token
and 15 workspace) with the expected decision for each mode.
`CheckRevocationSet(ctx, port)` runs every scenario in `legacy`, `dual`, and
`tenant` (72 comparisons) and returns mismatches. Tests lock the exact count,
the full scenario ID list, uniqueness, and stage distribution.

Token scenarios: active token, revoked token, expired token, bumped epoch,
epoch lookup error, missing epoch row at the default epoch, missing epoch row
at a non-default epoch, token lookup unavailable, and canceled token request
(`499`).

Workspace scenarios: removed member, missing tenant context, forged and
matching `X-Tenant-ID`, task-token tenant mismatch and match, human membership
removed or left, removed membership on a task token (task tokens do not
consult human membership), restricted guest with non-guest or guest role,
suspended tenant, pending-review tenant, unknown tenant status, and an active
member.

The middleware acceptance tests drive the same cases end to end through the
`Auth` → `RequireWorkspaceMember` chain with a fake database and assert the
HTTP status, JSON error, error code, and that no extra queries run in `legacy`
mode.

### Evidence layers

The three test layers cover different things and are not interchangeable:

- **Port evidence**: `CheckRevocationSet` compares `tenantctx.Adapter`
  decisions for all 24 scenarios against the expected decisions in every mode.
  It does not execute SQL or HTTP.
- **HTTP evidence**: middleware tests run the real `Auth` and workspace
  middleware chain with a fake database and injected `tenantScopePort` where
  needed. They cover middleware wiring, response shape, query counts, and
  latching/fallback behavior, not a real PostgreSQL database.
- **Shadow evidence**: gate tests compare legacy and port decisions and verify
  latching, the shared cross-stage latch, and structured logs. Online shadow
  comparison covers the workspace tenant stage and task-token epoch/revocation
  stages. Token lookup failures (`not found`/expired, unavailable, canceled)
  return before the gate and are not shadow-compared online.

## 6. Verification

Run from `server/` with the toolchain on `PATH`. The middleware package has
database-backed tests that expect a migrated database; pointing `DATABASE_URL`
at an unreachable local port skips those tests so the mock-only suites run
deterministically.

```bash
cd server
go vet ./internal/tenantctx/ ./internal/middleware/
go build ./...
DATABASE_URL="postgres://x@127.0.0.1:1/x?sslmode=disable" \
  go test ./internal/tenantctx/ ./internal/middleware/ -count=1
```

Useful focused runs:

```bash
DATABASE_URL="postgres://x@127.0.0.1:1/x?sslmode=disable" \
  go test ./internal/tenantctx/ -run 'TestGate|TestRevocation|TestAdapter|TestMode' -race -count=1
DATABASE_URL="postgres://x@127.0.0.1:1/x?sslmode=disable" \
  go test ./internal/middleware/ -run 'TestWorkspaceTenantContext' -count=1
```

## 7. Scope and limitations

- This layer adapts the existing HTTP middleware. It does not add tables,
  migrations, routes, or business handlers.
- Authorization decisions use facts already loaded by the middleware and the
  caller's server-side membership and tenant records; request headers such as
  `X-Tenant-ID` and `X-Task-Tenant-ID` are only validated, never trusted as
  authority.
- The gate latch is process-local and permanent until restart. A deployment
  that sees an expansion or unexplained difference logs the event and should
  stay on `dual` until the difference is explained. Restarting the process
  clears the latch.
- The middleware tests use an in-memory fake database. A real PostgreSQL
  instance with the tenant migrations is not exercised here; the queries
  themselves are unchanged from the existing middleware.
