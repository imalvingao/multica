package tenantgov

import (
	"net/http"
	"strings"
)

// Decision is the outcome of one governance check. When Allow is false, Status,
// Code and Message mirror the HTTP rejection the handler emits.
type Decision struct {
	Allow   bool
	Status  int
	Code    string
	Message string
}

// Allow is the decision returned when a check passes.
var Allow = Decision{Allow: true}

// Deny builds a rejecting decision.
func Deny(status int, code, message string) Decision {
	return Decision{Status: status, Code: code, Message: message}
}

// Shared rejections mirroring authz sentinel errors and handler error codes.
var (
	denyNotFound          = Deny(http.StatusNotFound, "not_found", "not found")
	denyForbidden         = Deny(http.StatusForbidden, "forbidden", "forbidden")
	denyConflict          = Deny(http.StatusConflict, "conflict", "conflict")
	denyValidation        = Deny(http.StatusUnprocessableEntity, "validation_failed", "validation failed")
	denyTenantAdminReq    = Deny(http.StatusConflict, "tenant_admin_required", "tenant requires at least one active admin")
	denyLastTenantAdmin   = Deny(http.StatusConflict, "last_tenant_admin", "cannot remove the last active tenant admin")
	denyTenantSuspended   = Deny(http.StatusForbidden, "tenant_suspended", "tenant is suspended")
	denyTenantNotReady    = Deny(http.StatusConflict, "tenant_not_ready", "tenant is not ready for this operation")
	denyGuestConfirm      = Deny(http.StatusConflict, "guest_confirmation_required", "restricted guest must be promoted through migration conflict confirmation")
	denyModeUnavailable   = Deny(http.StatusForbidden, "tenant_mode_unavailable", "not available in current tenant mode")
	denyPlatformRequired  = Deny(http.StatusForbidden, "platform_required", "platform administrator required")
	denyAgentArchived     = Deny(http.StatusConflict, "agent_archived", "agent is archived")
	denyAuditUnavailable  = Deny(http.StatusServiceUnavailable, "audit_unavailable", "audit logging unavailable; request refused")
	denyInvitationAccount = Deny(http.StatusForbidden, "invitation_wrong_account", "invitation does not belong to you")
	denyInvitationPending = Deny(http.StatusConflict, "invitation_not_pending", "invitation is not pending")
	denyInvitationExpired = Deny(http.StatusGone, "invitation_expired", "invitation has expired")
	denyContentReadOnly   = Deny(http.StatusMethodNotAllowed, "method_not_allowed", "platform content namespace is read-only")
)

// Guard names one rollout guard attached to a governance route family.
type Guard string

const (
	// GuardPlatformSaaS hides /api/platform/* in legacy mode.
	GuardPlatformSaaS Guard = "platform_saas"
	// GuardPlatformContentRead hides the content namespace in legacy mode and
	// only admits GET/HEAD in dual and tenant mode.
	GuardPlatformContentRead Guard = "platform_content_read"
	// GuardOnboarding allows /api/onboarding/* in tenant mode only.
	GuardOnboarding Guard = "onboarding"
	// GuardTenantControlPlane allows reads and migration confirmations in dual
	// mode and all methods in tenant mode.
	GuardTenantControlPlane Guard = "tenant_control_plane"
	// GuardTenantModeFull allows the route in tenant mode only.
	GuardTenantModeFull Guard = "tenant_mode_full"
)

// RouteGuard evaluates the rollout guard for one request. It reproduces the
// handler middleware decision order: the route-family guard runs before the
// per-namespace guard.
func RouteGuard(mode Mode, guard Guard, method, path string) Decision {
	switch guard {
	case GuardPlatformSaaS:
		return guardSaaSEnabled(mode)
	case GuardPlatformContentRead:
		if d := guardSaaSEnabled(mode); !d.Allow {
			return d
		}
		return DecideContentRead(method)
	case GuardOnboarding, GuardTenantModeFull:
		return guardTenantOnly(mode)
	case GuardTenantControlPlane:
		return guardControlPlane(mode, method, path)
	default:
		return denyNotFound
	}
}

func guardSaaSEnabled(mode Mode) Decision {
	if !mode.SaaSEnabled() {
		return denyNotFound
	}
	return Allow
}

func guardTenantOnly(mode Mode) Decision {
	if mode.IsTenant() {
		return Allow
	}
	if mode.SaaSEnabled() {
		return denyModeUnavailable
	}
	return denyNotFound
}

func guardControlPlane(mode Mode, method, path string) Decision {
	if mode.IsTenant() {
		return Allow
	}
	if !mode.SaaSEnabled() {
		return denyNotFound
	}
	if method == http.MethodGet || method == http.MethodHead {
		return Allow
	}
	if strings.HasSuffix(path, "/migration/conflicts/resolve") ||
		strings.HasSuffix(path, "/migration/access-conversion/batch") {
		return Allow
	}
	return denyModeUnavailable
}

// Route categories used to group the registered governance endpoints.
const (
	CategoryPlatform            = "platform"
	CategoryOnboarding          = "onboarding"
	CategoryTenantConsole       = "tenant_console"
	CategoryWorkspaceGovernance = "workspace_governance"
	CategoryAgentGovernance     = "agent_governance"
)

// Route describes one registered governance endpoint. The inventory is checked
// against the routes mounted by the three registration functions so route
// additions cannot bypass the guard matrix.
type Route struct {
	Method   string
	Pattern  string
	Category string
	Guard    Guard
	Auth     string
}

// Auth labels summarize the handler-level caller check. Finer requirements
// (active membership, admin role, actor kind) are enforced by the handlers.
const (
	AuthPlatformAdmin  = "platform_admin"
	AuthAuthenticated  = "authenticated_user"
	AuthTenantMember   = "active_tenant_member"
	AuthTenantAdmin    = "tenant_admin"
	AuthWorkspaceActor = "workspace_actor"
	AuthProjectActor   = "project_actor"
	AuthAgentManager   = "agent_manager_or_recipient"
)

// RouteInventory returns every route mounted by RegisterTenantSaaSRoutes,
// RegisterTenantWorkspaceRoutes and RegisterTenantAgentGovernanceRoutes.
func RouteInventory() []Route {
	routes := []Route{
		// Platform administration, review, audit and content namespace.
		{http.MethodGet, "/api/platform/me", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/tenants", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/tenants/{id}", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPatch, "/api/platform/tenants/{id}", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/tenants/{id}/admins", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants/{id}/admins", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodDelete, "/api/platform/tenants/{id}/admins/{userId}", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants/{id}/activate", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants/{id}/suspend", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants/{id}/resume", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/applications", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/applications/{id}", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/applications/{id}/approve", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/applications/{id}/reject", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/tenants/{tid}/migration/reports", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodPost, "/api/platform/tenants/{tid}/migration/conflicts/resolve", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/audit-events", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},
		{http.MethodGet, "/api/platform/content-access-log", CategoryPlatform, GuardPlatformSaaS, AuthPlatformAdmin},

		// Onboarding.
		{http.MethodPost, "/api/onboarding/applications", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodGet, "/api/onboarding/applications/mine", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodGet, "/api/onboarding/applications/{id}", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodPatch, "/api/onboarding/applications/{id}", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodPost, "/api/onboarding/applications/{id}/verification/send", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodPost, "/api/onboarding/applications/{id}/verification/verify", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},
		{http.MethodPost, "/api/onboarding/applications/{id}/submit", CategoryOnboarding, GuardOnboarding, AuthAuthenticated},

		// Tenant console.
		{http.MethodGet, "/api/tenants/", CategoryTenantConsole, GuardTenantControlPlane, AuthAuthenticated},
		{http.MethodGet, "/api/tenants/{tid}", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantMember},
		{http.MethodPatch, "/api/tenants/{tid}", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/directory", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantMember},
		{http.MethodGet, "/api/tenants/{tid}/members", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPatch, "/api/tenants/{tid}/members/{userId}", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodDelete, "/api/tenants/{tid}/members/{userId}", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPost, "/api/tenants/{tid}/leave", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantMember},
		{http.MethodPost, "/api/tenants/{tid}/admin-transfer", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/invitations", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPost, "/api/tenants/{tid}/invitations", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodDelete, "/api/tenants/{tid}/invitations/{invId}", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/workspaces", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantMember},
		{http.MethodPost, "/api/tenants/{tid}/workspaces", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/audit-events", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/agents", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/scope-change-requests", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/migration/reports", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPost, "/api/tenants/{tid}/migration/conflicts/resolve", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPost, "/api/tenants/{tid}/migration/access-conversion/batch", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodGet, "/api/tenants/{tid}/model-api", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPut, "/api/tenants/{tid}/model-api", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPut, "/api/tenants/{tid}/model-api/state", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPut, "/api/tenants/{tid}/model-api/secret", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},
		{http.MethodPost, "/api/tenants/{tid}/model-api/test", CategoryTenantConsole, GuardTenantControlPlane, AuthTenantAdmin},

		// Workspace governance.
		{http.MethodPost, "/api/workspaces/{id}/join-requests", CategoryWorkspaceGovernance, GuardTenantModeFull, AuthWorkspaceActor},
		{http.MethodGet, "/api/workspaces/{id}/join-requests", CategoryWorkspaceGovernance, GuardTenantModeFull, AuthWorkspaceActor},
		{http.MethodPost, "/api/workspaces/{id}/join-requests/{reqId}/approve", CategoryWorkspaceGovernance, GuardTenantModeFull, AuthWorkspaceActor},
		{http.MethodPost, "/api/workspaces/{id}/join-requests/{reqId}/reject", CategoryWorkspaceGovernance, GuardTenantModeFull, AuthWorkspaceActor},
		{http.MethodPost, "/api/workspaces/{id}/projects/{pid}/access-conversion", CategoryWorkspaceGovernance, GuardPlatformSaaS, AuthProjectActor},
		{http.MethodGet, "/api/workspaces/{id}/model-api", CategoryWorkspaceGovernance, GuardTenantControlPlane, AuthWorkspaceActor},
		{http.MethodPut, "/api/workspaces/{id}/model-api/choices", CategoryWorkspaceGovernance, GuardTenantControlPlane, AuthWorkspaceActor},

		// Agent governance.
		{http.MethodPost, "/api/agents/{id}/scope-change-requests", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodGet, "/api/agents/{id}/scope-change-requests", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/scope-change-requests/{reqId}/approve", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/scope-change-requests/{reqId}/reject", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodGet, "/api/agents/{id}/transfers", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/transfers", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/transfers/{transferId}/accept", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/transfers/{transferId}/reject", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/pause", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
		{http.MethodPost, "/api/agents/{id}/resume", CategoryAgentGovernance, GuardTenantModeFull, AuthAgentManager},
	}

	// Read-only content namespace: GET only under /api/platform/tenants/{tid}/content.
	for _, p := range contentPatterns() {
		routes = append(routes, Route{http.MethodGet, "/api/platform/tenants/{tid}/content" + p, CategoryPlatform, GuardPlatformContentRead, AuthPlatformAdmin})
	}
	return routes
}

// contentPatterns returns the relative patterns mounted under the platform
// content namespace, in registration order.
func contentPatterns() []string {
	return []string{
		"/workspaces",
		"/workspaces/{wid}",
		"/workspaces/{wid}/projects",
		"/workspaces/{wid}/projects/{pid}",
		"/workspaces/{wid}/issues",
		"/workspaces/{wid}/issues/{issueId}",
		"/workspaces/{wid}/issues/{issueId}/comments",
		"/workspaces/{wid}/docs",
		"/workspaces/{wid}/docs/{docId}",
		"/workspaces/{wid}/chat-sessions",
		"/workspaces/{wid}/chat-sessions/{sid}/messages",
		"/workspaces/{wid}/agents",
		"/workspaces/{wid}/agents/{aid}",
		"/workspaces/{wid}/agents/{aid}/runs",
		"/workspaces/{wid}/autopilots",
		"/workspaces/{wid}/autopilots/{autopilotId}/runs",
		"/workspaces/{wid}/attachments",
		"/workspaces/{wid}/attachments/{attachmentId}",
		"/workspaces/{wid}/attachments/{attachmentId}/download",
		"/agents",
		"/agents/{aid}",
		"/agents/{aid}/runs",
		"/agents/{aid}/chat-sessions",
		"/agents/{aid}/chat-sessions/{sid}/messages",
		"/personal-agents",
		"/personal-agents/{aid}",
		"/personal-agents/{aid}/runs",
		"/personal-agents/{aid}/chat-sessions",
		"/personal-agents/{aid}/chat-sessions/{sid}/messages",
		"/personal-agents/{aid}/attachments/{attachmentId}/download",
		"/search",
	}
}
