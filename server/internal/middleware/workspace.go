package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/tenantctx"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// Context keys for workspace-scoped request data.
type contextKey int

const (
	ctxKeyWorkspaceID contextKey = iota
	ctxKeyMember
)

// MemberFromContext returns the workspace member injected by the workspace middleware.
func MemberFromContext(ctx context.Context) (db.Member, bool) {
	m, ok := ctx.Value(ctxKeyMember).(db.Member)
	return m, ok
}

// WorkspaceIDFromContext returns the workspace ID injected by the workspace middleware.
func WorkspaceIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(ctxKeyWorkspaceID).(string)
	return id
}

// SetMemberContext injects workspace ID, member, and workspace-scoped feature
// flag evaluation context into ctx.
func SetMemberContext(ctx context.Context, workspaceID string, member db.Member) context.Context {
	ctx = context.WithValue(ctx, ctxKeyWorkspaceID, workspaceID)
	ctx = context.WithValue(ctx, ctxKeyMember, member)
	ctx = featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		UserID:      util.UUIDToString(member.UserID),
		WorkspaceID: workspaceID,
	})
	return ctx
}

// errWorkspaceNotFound is returned when a slug was provided but doesn't match
// any workspace. This lets the middleware distinguish "no identifier provided"
// (400) from "identifier provided but invalid" (404).
var errWorkspaceNotFound = errors.New("workspace not found")

// ResolveWorkspaceIDFromRequest returns the workspace UUID for an HTTP
// request using the same priority order as the workspace middleware. This is
// the single source of truth for "which workspace is this request targeting?",
// shared by middleware-protected routes (via context fast path) and
// middleware-less routes (e.g. /api/upload-file) that must resolve the slug
// themselves.
//
// Priority:
//  1. task-token binding (X-Actor-Source == "task_token") — authoritative,
//     server-set, cannot be re-negotiated by the client (MUL-2600)
//  2. middleware-injected context (fast path for middleware-protected routes)
//  3. X-Workspace-Slug header → GetWorkspaceBySlug → UUID (post-refactor frontend)
//  4. ?workspace_slug query → GetWorkspaceBySlug → UUID
//  5. X-Workspace-ID header (CLI/daemon compat)
//  6. ?workspace_id query (CLI/daemon compat)
//
// Returns "" when no identifier was provided OR a slug was provided but
// doesn't resolve to any workspace. Callers that need to distinguish "no
// identifier" (400) from "invalid slug" (404) should use the middleware's
// internal resolver instead — this helper collapses both cases to "" for
// simpler handler-level checks.
func ResolveWorkspaceIDFromRequest(r *http.Request, queries *db.Queries) string {
	// A mat_ task token is bound to exactly one workspace by the token
	// row. Auth middleware writes that workspace into X-Workspace-ID
	// after stripping any client-supplied X-Actor-Source. Any other
	// workspace identifier on the request (slug header/query, ID
	// query, URL param) is the agent trying to widen its blast
	// radius — ignore it. Explicit selectors that conflict with the
	// binding were already rejected by Auth (checkTaskTokenWorkspaceTarget,
	// GitHub #9403); this branch is the backstop.
	if r.Header.Get("X-Actor-Source") == "task_token" {
		return r.Header.Get("X-Workspace-ID")
	}
	if id := WorkspaceIDFromContext(r.Context()); id != "" {
		return id
	}
	if slug := r.Header.Get("X-Workspace-Slug"); slug != "" {
		if ws, err := queries.GetWorkspaceBySlug(r.Context(), slug); err == nil {
			return util.UUIDToString(ws.ID)
		}
	}
	if slug := r.URL.Query().Get("workspace_slug"); slug != "" {
		if ws, err := queries.GetWorkspaceBySlug(r.Context(), slug); err == nil {
			return util.UUIDToString(ws.ID)
		}
	}
	if id := r.Header.Get("X-Workspace-ID"); id != "" {
		return id
	}
	return r.URL.Query().Get("workspace_id")
}

// workspaceResolver extracts a workspace UUID from the request.
// Returns ("", nil) if no workspace identifier was provided at all.
// Returns ("", errWorkspaceNotFound) if a slug was provided but doesn't exist.
// Returns (uuid, nil) on success.
type workspaceResolver func(r *http.Request) (string, error)

// resolveWorkspaceUUID builds a resolver that accepts slug-first identification.
//
// Priority:
//  1. task-token binding (X-Actor-Source == "task_token") — authoritative,
//     server-set; the agent cannot widen its workspace scope by passing a
//     different slug/id (MUL-2600)
//  2. X-Workspace-Slug header / ?workspace_slug query → GetWorkspaceBySlug → UUID
//  3. X-Workspace-ID header / ?workspace_id query → UUID directly (CLI/daemon compat)
//
// TODO: cache slug→UUID lookup (slug is immutable, safe to cache with short TTL)
func resolveWorkspaceUUID(queries *db.Queries) workspaceResolver {
	return func(r *http.Request) (string, error) {
		// Task-token-authenticated requests must operate on the
		// token's bound workspace. The auth middleware wrote that ID
		// into X-Workspace-ID; nothing the agent can put on the wire
		// (slug header/query, id query, URL param) can override it.
		if r.Header.Get("X-Actor-Source") == "task_token" {
			id := r.Header.Get("X-Workspace-ID")
			if id == "" {
				return "", errWorkspaceNotFound
			}
			return id, nil
		}
		// Slug path (preferred — frontend sends this after the URL refactor)
		if slug := r.URL.Query().Get("workspace_slug"); slug != "" {
			ws, err := queries.GetWorkspaceBySlug(r.Context(), slug)
			if err != nil {
				return "", errWorkspaceNotFound
			}
			return util.UUIDToString(ws.ID), nil
		}
		if slug := r.Header.Get("X-Workspace-Slug"); slug != "" {
			ws, err := queries.GetWorkspaceBySlug(r.Context(), slug)
			if err != nil {
				return "", errWorkspaceNotFound
			}
			return util.UUIDToString(ws.ID), nil
		}
		// UUID fallback (CLI, daemon, legacy clients)
		if id := r.URL.Query().Get("workspace_id"); id != "" {
			return id, nil
		}
		if id := r.Header.Get("X-Workspace-ID"); id != "" {
			return id, nil
		}
		return "", nil
	}
}

// tenantScopePort is the unified scope port used by the workspace and
// task-token stages. Tests swap it to prove the fail-safe switch falls back to
// the legacy decision.
var tenantScopePort tenantctx.ScopePort = tenantctx.NewAdapter()

// legacyWorkspaceTenantDecision is the original tenant-context check kept as
// the authority in dual mode and as the fail-safe fallback. It must stay
// behavior-identical to the pre-adapter implementation.
func legacyWorkspaceTenantDecision(f tenantctx.WorkspaceFacts) tenantctx.Decision {
	if !f.TenantContextFound {
		return tenantctx.Deny(http.StatusNotFound, "not_found", "workspace not found")
	}
	if f.TenantHint != "" && f.TenantHint != f.WorkspaceTenantID {
		return tenantctx.Deny(http.StatusForbidden, "forbidden", "tenant does not match workspace")
	}
	if f.ActorSource == "task_token" && f.TaskTenantBinding != "" && f.TaskTenantBinding != f.WorkspaceTenantID {
		return tenantctx.Deny(http.StatusUnauthorized, "token_revoked", "task token is bound to a different tenant")
	}
	switch f.TenantStatus {
	case "suspended":
		return tenantctx.Deny(http.StatusForbidden, "tenant_suspended", "tenant is suspended")
	case "active":
	default:
		return tenantctx.Deny(http.StatusNotFound, "not_found", "workspace not found")
	}
	if f.RestrictedGuest && f.MemberRole != "guest" {
		return tenantctx.Deny(http.StatusNotFound, "not_found", "workspace not found")
	}
	if f.ActorSource != "task_token" &&
		f.MembershipStatus != "active" &&
		!(f.RestrictedGuest && f.MemberRole == "guest") {
		return tenantctx.Deny(http.StatusNotFound, "not_found", "workspace not found")
	}
	return tenantctx.Allow
}

// writeScopeDecision writes a rejected scope decision using the response shape
// the legacy middleware used for that check.
func writeScopeDecision(w http.ResponseWriter, d tenantctx.Decision) {
	if d.Message == "" {
		w.WriteHeader(d.Status)
		return
	}
	writeErrorCodeJSON(w, d.Status, d.Code, d.Message)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeErrorCodeJSON(w, status, "", msg)
}

func writeErrorCodeJSON(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if code == "" {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg, "code": code})
}

// tenantModeEnforced reports whether the new tenant authorization checks apply.
// The default (legacy) keeps pre-multi-tenant behavior unchanged.
func tenantModeEnforced() bool {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	return mode == "dual" || mode == "tenant"
}

// WorkspaceAccessDeniedAction is the audit action recorded when the
// workspace authorization boundary rejects an authenticated request. The
// record is desensitized: it carries the caller, route template and server
// request ID, never a target tenant/workspace/object identifier.
const WorkspaceAccessDeniedAction = "authz.workspace_access_denied"

// RequireWorkspaceMember resolves the workspace from slug (preferred) or UUID
// (fallback), validates membership, and injects the member and workspace ID
// into the request context.
func RequireWorkspaceMember(queries *db.Queries) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceUUID(queries), nil, nil)
}

// RequireWorkspaceMemberAudited is RequireWorkspaceMember with denial audit
// recording at the unified workspace authorization boundary. Production
// workspace routes use this variant; nil auditDB behaves like
// RequireWorkspaceMember.
func RequireWorkspaceMemberAudited(queries *db.Queries, auditDB audit.Execer) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceUUID(queries), nil, auditDB)
}

// RequireWorkspaceRole is like RequireWorkspaceMember but additionally checks
// that the member has one of the specified roles.
func RequireWorkspaceRole(queries *db.Queries, roles ...string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceUUID(queries), roles, nil)
}

// RequireWorkspaceRoleAudited is RequireWorkspaceRole with denial audit
// recording at the unified workspace authorization boundary.
func RequireWorkspaceRoleAudited(queries *db.Queries, auditDB audit.Execer, roles ...string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceUUID(queries), roles, auditDB)
}

// RequireWorkspaceMemberFromURL resolves the workspace ID from a chi URL
// parameter, validates membership, and injects into context.
func RequireWorkspaceMemberFromURL(queries *db.Queries, param string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceParam(param), nil, nil)
}

// RequireWorkspaceMemberFromURLAudited is RequireWorkspaceMemberFromURL with
// denial audit recording at the unified workspace authorization boundary.
func RequireWorkspaceMemberFromURLAudited(queries *db.Queries, auditDB audit.Execer, param string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceParam(param), nil, auditDB)
}

// RequireWorkspaceRoleFromURL is like RequireWorkspaceMemberFromURL but
// additionally checks that the member has one of the specified roles.
func RequireWorkspaceRoleFromURL(queries *db.Queries, param string, roles ...string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceParam(param), roles, nil)
}

// RequireWorkspaceRoleFromURLAudited is RequireWorkspaceRoleFromURL with
// denial audit recording at the unified workspace authorization boundary.
func RequireWorkspaceRoleFromURLAudited(queries *db.Queries, auditDB audit.Execer, param string, roles ...string) func(http.Handler) http.Handler {
	return buildMiddleware(queries, resolveWorkspaceParam(param), roles, auditDB)
}

func resolveWorkspaceParam(param string) workspaceResolver {
	return func(r *http.Request) (string, error) {
		id := chi.URLParam(r, param)
		if id == "" {
			return "", nil
		}
		return id, nil
	}
}

// recordWorkspaceAccessDenied appends one desensitized denial audit event at
// the workspace authorization boundary and attaches the server request ID to
// the rejection response so callers and auditors can correlate the request
// with its evidence. Audit failure never changes the denial decision.
func recordWorkspaceAccessDenied(w http.ResponseWriter, r *http.Request, auditDB audit.Execer, reasonCode, errorCode string) {
	if auditDB == nil {
		return
	}
	reqID := workspaceRequestID(r)
	if reqID != "" && w != nil {
		w.Header().Set("X-Request-ID", reqID)
	}
	actorType := audit.ActorUser
	actorID := validUUIDString(r.Header.Get("X-User-ID"))
	meta := map[string]any{
		"method": r.Method,
		"path":   workspaceRoutePattern(r),
	}
	if errorCode != "" {
		meta["error_code"] = errorCode
	}
	source := ""
	if principal, ok := PrincipalFromContext(r.Context()); ok {
		source = string(principal.CredentialType)
	} else if actorSource := r.Header.Get("X-Actor-Source"); actorSource != "" {
		source = actorSource
	}
	if source != "" {
		meta["source"] = source
	}
	if source == string(CredentialTaskToken) || source == "task_token" {
		actorType = audit.ActorAgent
		if agentID := validUUIDString(r.Header.Get("X-Agent-ID")); agentID != "" {
			actorID = agentID
		}
		if effectiveUser := validUUIDString(r.Header.Get("X-User-ID")); effectiveUser != "" {
			meta["effective_user_id"] = effectiveUser
		}
		if taskID := validUUIDString(r.Header.Get("X-Task-ID")); taskID != "" {
			meta["task_id"] = taskID
		}
	}
	if err := audit.Record(r.Context(), auditDB, audit.Event{
		Category:   audit.CategoryAuth,
		Action:     WorkspaceAccessDeniedAction,
		ActorType:  actorType,
		ActorID:    actorID,
		TargetType: "workspace_access",
		Result:     audit.ResultDenied,
		ReasonCode: reasonCode,
		Metadata:   meta,
		RequestID:  reqID,
		IP:         workspaceRequestIP(r),
	}); err != nil {
		slog.ErrorContext(r.Context(), "workspace access denial audit failed",
			"action", WorkspaceAccessDeniedAction,
			"reason", reasonCode,
			"request_id", reqID,
			"error", err)
	}
}

func validUUIDString(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if _, err := util.ParseUUID(s); err != nil {
		return ""
	}
	return s
}

func workspaceRequestID(r *http.Request) string {
	if id := chimw.GetReqID(r.Context()); id != "" {
		return id
	}
	// Never trust a caller-supplied header here: request IDs appear in audit
	// records and must be server-generated.
	return uuid.NewString()
}

func workspaceRequestIP(r *http.Request) string {
	if ip := ClientIPFromContext(r.Context()); ip.IsValid() {
		return ip.String()
	}
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return host
	}
	return r.RemoteAddr
}

func workspaceRoutePattern(r *http.Request) string {
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pattern := rctx.RoutePattern(); pattern != "" {
			return pattern
		}
	}
	return "unmatched"
}

func buildMiddleware(queries *db.Queries, resolve workspaceResolver, roles []string, auditDB ...audit.Execer) func(http.Handler) http.Handler {
	var recorder audit.Execer
	if len(auditDB) > 0 {
		recorder = auditDB[0]
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			workspaceID, resolveErr := resolve(r)
			if resolveErr != nil {
				recordWorkspaceAccessDenied(w, r, recorder, "workspace_not_found", "")
				writeError(w, http.StatusNotFound, "workspace not found")
				return
			}
			if workspaceID == "" {
				writeError(w, http.StatusBadRequest, "workspace_id or workspace_slug is required")
				return
			}

			// Final task-token binding check: even when the workspace
			// was resolved from a chi URL parameter
			// (RequireWorkspaceMemberFromURL), the agent must not be
			// allowed to operate on a workspace other than the one
			// stamped into its task token. This is the catch-all
			// behind resolveWorkspaceUUID's earlier check. MUL-2600.
			if r.Header.Get("X-Actor-Source") == "task_token" {
				bound := r.Header.Get("X-Workspace-ID")
				if bound == "" || workspaceID != bound {
					recordWorkspaceAccessDenied(w, r, recorder, "workspace_binding_mismatch", "")
					writeError(w, http.StatusForbidden, "task token is bound to a different workspace")
					return
				}
			}
			if pat, ok := PersonalAccessTokenFromContext(r.Context()); ok && pat.WorkspaceID != "" && workspaceID != pat.WorkspaceID {
				recordWorkspaceAccessDenied(w, r, recorder, "workspace_binding_mismatch", "")
				writeError(w, http.StatusForbidden, "token is bound to a different workspace")
				return
			}

			userID := r.Header.Get("X-User-ID")
			if userID == "" {
				writeError(w, http.StatusUnauthorized, "user not authenticated")
				return
			}

			userUUID, err := util.ParseUUID(userID)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "user not authenticated")
				return
			}
			wsUUID, err := util.ParseUUID(workspaceID)
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid workspace_id")
				return
			}
			member, err := queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
				UserID:      userUUID,
				WorkspaceID: wsUUID,
			})
			if err != nil {
				recordWorkspaceAccessDenied(w, r, recorder, "workspace_not_found", "")
				writeError(w, http.StatusNotFound, "workspace not found")
				return
			}
			if mode := tenantctx.ModeFromEnv(); mode.TenantChecksEnabled() {
				tctx, terr := queries.GetWorkspaceTenantContext(r.Context(), db.GetWorkspaceTenantContextParams{
					ID:     wsUUID,
					UserID: userUUID,
				})
				facts := tenantctx.WorkspaceFacts{
					MemberFound:        true,
					TenantContextFound: terr == nil,
					TenantHint:         strings.TrimSpace(r.Header.Get("X-Tenant-ID")),
					ActorSource:        r.Header.Get("X-Actor-Source"),
					TaskTenantBinding:  r.Header.Get("X-Task-Tenant-ID"),
					MemberRole:         member.Role,
				}
				if terr == nil {
					facts.WorkspaceTenantID = util.UUIDToString(tctx.TenantID)
					facts.TenantStatus = tctx.TenantStatus
					facts.RestrictedGuest = tctx.RestrictedGuest
					facts.MembershipStatus = tctx.MembershipStatus
				}
				// The legacy decision stays authoritative in dual mode and is
				// the fallback once the shadow switch latches. The unified
				// scope port is compared against it before it may decide.
				legacyDecision := legacyWorkspaceTenantDecision(facts)
				portDecision := tenantScopePort.AuthorizeWorkspace(r.Context(), mode, facts)
				decision, _ := tenantctx.DefaultGate().Decide(mode, "workspace_tenant", legacyDecision, portDecision)
				if !decision.Allow {
					reason := decision.Code
					if reason == "" {
						reason = "tenant_scope_denied"
					}
					recordWorkspaceAccessDenied(w, r, recorder, reason, decision.Code)
					writeScopeDecision(w, decision)
					return
				}
			}
			ownRole := member.Role
			member, err = CapMachineRole(r.Context(), queries, member)
			if errors.Is(err, ErrTaskRunPersonNotMember) {
				recordWorkspaceAccessDenied(w, r, recorder, "task_run_person_not_member", "")
				writeError(w, http.StatusForbidden, err.Error())
				return
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to resolve workspace role")
				return
			}
			if member.Role == "guest" && !GuestMayRequest(r) {
				if !guestEmptyReadResponse(r) {
					recordWorkspaceAccessDenied(w, r, recorder, "guest_forbidden", "")
				}
				RefuseGuest(w, r)
				return
			}

			if len(roles) > 0 {
				allowed := false
				for _, role := range roles {
					if member.Role == role {
						allowed = true
						break
					}
				}
				if !allowed {
					reason := "insufficient_role"
					if slices.Contains(roles, ownRole) {
						reason = "machine_role_capped"
						recordWorkspaceAccessDenied(w, r, recorder, reason, "")
						writeError(w, http.StatusForbidden, cappedRoleMessage(member.Role, roles))
						return
					}
					recordWorkspaceAccessDenied(w, r, recorder, reason, "")
					writeError(w, http.StatusForbidden, "insufficient permissions")
					return
				}
			}

			ctx := SetMemberContext(r.Context(), workspaceID, member)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// cappedRoleMessage explains a refusal caused by the machine-credential cap
// rather than the account's own role, so an agent can tell its user who has to
// act instead of retrying.
func cappedRoleMessage(cappedRole string, required []string) string {
	return fmt.Sprintf("this agent run is limited to the %s role: a run takes the lowest workspace role among the people behind it (the runtime owner, the agent owner and whoever triggered it), and a run no person triggered is limited to member. This action needs %s; ask someone with that role to do it directly in Multica", cappedRole, strings.Join(required, " or "))
}
