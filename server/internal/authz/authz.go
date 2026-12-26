// Package authz is the single authorization decision kernel for multi-tenant
// mode. It holds pure decision functions shared by middleware, loaders and
// handlers so that role and scope rules are defined in exactly one place.
package authz

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
)

// Error is an authorization failure carrying the HTTP status and machine code
// the API error envelope uses. Nil *Error means allowed.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// Common authorization errors (design §4.4).
var (
	ErrNotFound           = &Error{http.StatusNotFound, "not_found", "not found"}
	ErrForbidden          = &Error{http.StatusForbidden, "forbidden", "forbidden"}
	ErrUnauthenticated    = &Error{http.StatusUnauthorized, "unauthenticated", "unauthenticated"}
	ErrTokenRevoked       = &Error{http.StatusUnauthorized, "token_revoked", "token has been revoked"}
	ErrTenantSuspended    = &Error{http.StatusForbidden, "tenant_suspended", "tenant is suspended"}
	ErrTenantNotActive    = &Error{http.StatusForbidden, "tenant_not_active", "tenant is not active"}
	ErrPlatformRequired   = &Error{http.StatusForbidden, "platform_required", "platform administrator required"}
	ErrSelfGrantForbidden = &Error{http.StatusForbidden, "self_grant_forbidden", "governance actions cannot grant access to yourself"}
	ErrSelfApproval       = &Error{http.StatusForbidden, "self_approval_forbidden", "requester cannot approve their own request"}
	ErrUseTransferFlow    = &Error{http.StatusForbidden, "use_transfer_flow", "personal agent ownership changes use the transfer flow"}
	ErrAgentPaused        = &Error{http.StatusConflict, "agent_paused", "agent is paused"}
	ErrAgentArchived      = &Error{http.StatusConflict, "agent_archived", "agent is archived"}
	ErrTenantAdminReq     = &Error{http.StatusConflict, "tenant_admin_required", "tenant requires at least one active admin"}
	ErrLastTenantAdmin    = &Error{http.StatusConflict, "last_tenant_admin", "cannot remove the last active tenant admin"}
	ErrTenantNotReady     = &Error{http.StatusConflict, "tenant_not_ready", "tenant is not ready for this operation"}
	ErrGuestConfirm       = &Error{http.StatusConflict, "guest_confirmation_required", "restricted guest must be promoted through migration conflict confirmation"}
	ErrCrossTenantScope   = &Error{http.StatusUnprocessableEntity, "cross_tenant_scope_change_forbidden", "agent scope cannot change across tenants"}
	ErrTenantModeUnavail  = &Error{http.StatusForbidden, "tenant_mode_unavailable", "not available in current tenant mode"}
	ErrScopeChangePending = &Error{http.StatusConflict, "scope_change_pending", "a scope change request is pending"}
	ErrMethodNotAllowed   = &Error{http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed"}
	ErrValidation         = &Error{http.StatusUnprocessableEntity, "validation_failed", "validation failed"}
	ErrConflict           = &Error{http.StatusConflict, "conflict", "conflict"}
)

// DefaultUserAuthzEpoch is the authorization epoch assumed for a user with no
// user_authz_epoch row. Token minting and task-token verification must agree
// on this value, otherwise a freshly minted token is rejected as revoked.
const DefaultUserAuthzEpoch int64 = 1

// Actor types and credential sources.
const (
	ActorUser          = "user"
	ActorAgent         = "agent"
	ActorSystem        = "system"
	ActorPlatformAdmin = "platform_admin"

	SourceJWT       = "jwt"
	SourcePAT       = "pat"
	SourceTaskToken = "task_token"
	SourcePlatform  = "platform"
)

// Actor is the authenticated principal of a request.
type Actor struct {
	UserID        string
	AgentID       string
	TaskID        string
	ActorType     string
	Source        string
	PlatformAdmin bool
	Epoch         int64
}

// IsHuman reports whether the actor is a person (or an agent acting for one).
func (a Actor) IsHuman() bool { return a.ActorType == ActorUser || a.ActorType == ActorPlatformAdmin }

// Tenant statuses (design §3.3a).
const (
	TenantPendingVerification = "pending_verification"
	TenantPendingReview       = "pending_review"
	TenantPendingAdmin        = "pending_admin"
	TenantRejected            = "rejected"
	TenantActive              = "active"
	TenantSuspended           = "suspended"
)

// Tenant membership roles, statuses and sources.
const (
	TenantRoleAdmin  = "admin"
	TenantRoleMember = "member"
	TenantRoleGuest  = "guest"

	MembershipActive     = "active"
	MembershipRestricted = "restricted"
	MembershipLeft       = "left"
	MembershipRemoved    = "removed"

	TenantSourceSelfService = "self_service"
	TenantSourcePlatform    = "platform"
	TenantSourceMigration   = "migration"
)

// Workspace / project roles and states.
const (
	WorkspaceRoleOwner  = "owner"
	WorkspaceRoleAdmin  = "admin"
	WorkspaceRoleMember = "member"
	WorkspaceRoleGuest  = "guest"

	ProjectVisibilityWorkspace = "workspace"
	ProjectVisibilityPrivate   = "private"
	ProjectVisibilityMembers   = "members"
)

// Agent scope types and lifecycle states.
const (
	ScopeTenant    = "tenant"
	ScopeWorkspace = "workspace"
	ScopeProject   = "project"
	ScopePersonal  = "personal"

	AgentLifecycleActive    = "active"
	AgentLifecyclePaused    = "paused_pending_transfer"
	AgentLifecycleSuspended = "suspended"
	AgentLifecycleArchived  = "archived"
	ExecutionScopeWorkspace = "workspace"
	ExecutionScopeProject   = "project"
	ExecutionScopePersonal  = "personal"
)

// TenantScope is the caller's tenant context within a request.
type TenantScope struct {
	TenantID         string
	Status           string
	Role             string
	MembershipStatus string
}

// WorkspaceScope is the caller's workspace context within a request.
type WorkspaceScope struct {
	WorkspaceID string
	Role        string
}

// ProjectScope describes a project and the caller's relationship to it.
type ProjectScope struct {
	ProjectID    string
	WorkspaceID  string
	Visibility   string
	LegacyAccess bool
	IsMember     bool
	LeadUserID   string
}

// AgentScope is the authorization view of an agent.
type AgentScope struct {
	AgentID            string
	TenantID           string
	WorkspaceID        string
	ScopeType          string
	ScopeID            string
	LifecycleStatus    string
	ManagerUserID      string
	LegacyInvocation   bool
	LegacyPrivate      bool
	LegacyOwnerID      string
	PendingScopeChange bool
}

// IsRestrictedGuest reports whether the membership is the migration-only
// restricted guest state that carries no tenant-community capabilities.
func IsRestrictedGuest(role, status string) bool {
	return role == TenantRoleGuest && status == MembershipRestricted
}

// RequireTenantActive maps a tenant status to the decision error callers must
// return: suspended is distinguishable (403 tenant_suspended), every other
// non-active state is tenant_not_active.
func RequireTenantActive(status string) *Error {
	switch status {
	case TenantActive:
		return nil
	case TenantSuspended:
		return ErrTenantSuspended
	default:
		return ErrTenantNotActive
	}
}

// CanManageTenant reports whether the actor administers tenant governance.
func CanManageTenant(actor Actor, tenant TenantScope) bool {
	if actor.PlatformAdmin || actor.ActorType != ActorUser {
		return false
	}
	return tenant.Status == TenantActive &&
		tenant.MembershipStatus == MembershipActive &&
		tenant.Role == TenantRoleAdmin
}

// CanReadWorkspaceContent reports whether the actor may read content scoped to
// ws. Tenant admin is deliberately not enough: the caller must be a workspace
// member. A restricted guest keeps access to its original guest workspaces only.
func CanReadWorkspaceContent(actor Actor, tenant TenantScope, ws WorkspaceScope) bool {
	if actor.PlatformAdmin {
		return false
	}
	if tenant.Status != TenantActive {
		return false
	}
	if IsRestrictedGuest(tenant.Role, tenant.MembershipStatus) {
		return ws.Role == WorkspaceRoleGuest
	}
	if tenant.MembershipStatus != MembershipActive {
		return false
	}
	switch ws.Role {
	case WorkspaceRoleOwner, WorkspaceRoleAdmin, WorkspaceRoleMember, WorkspaceRoleGuest:
		return true
	default:
		return false
	}
}

// CanAccessProject applies the project access mode (§3.3e). Historical projects
// keep legacy_access semantics until a tenant admin explicitly converts them;
// new projects are members-only and workspace roles grant nothing.
func CanAccessProject(actor Actor, tenant TenantScope, ws WorkspaceScope, project ProjectScope) bool {
	if !CanReadWorkspaceContent(actor, tenant, ws) {
		return false
	}
	if project.LegacyAccess {
		switch project.Visibility {
		case ProjectVisibilityPrivate:
			return project.IsMember || ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin
		case ProjectVisibilityWorkspace, "":
			return ws.Role != WorkspaceRoleGuest
		}
	}
	switch project.Visibility {
	case ProjectVisibilityMembers:
		return project.IsMember
	case ProjectVisibilityPrivate:
		// Legacy private rows are converted to legacy_access=true during
		// migration; a private row without legacy_access is treated as members.
		return project.IsMember
	case ProjectVisibilityWorkspace:
		return ws.Role != WorkspaceRoleGuest
	default:
		return false
	}
}

// CanManageWorkspace reports governance rights over a workspace (lifecycle,
// member metadata). It does not grant workspace content access.
func CanManageWorkspace(actor Actor, tenant TenantScope, ws WorkspaceScope) bool {
	if actor.PlatformAdmin || actor.ActorType != ActorUser {
		return false
	}
	if tenant.Status != TenantActive || tenant.MembershipStatus != MembershipActive {
		return false
	}
	if tenant.Role == TenantRoleAdmin {
		return true
	}
	return ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin
}

// CanManageWorkspaceMembers enforces the R2 anti-self-grant rule: governance
// operations may never target the actor's own user id.
func CanManageWorkspaceMembers(actor Actor, tenant TenantScope, ws WorkspaceScope, targetUserID string) *Error {
	if err := AssertNotSelfGrant(actor.UserID, targetUserID); err != nil {
		return err
	}
	if !CanManageWorkspace(actor, tenant, ws) {
		return ErrForbidden
	}
	return nil
}

// CanManageProjectMembers enforces who may maintain project members (project
// lead, workspace owner/admin, or tenant admin for governance) and rejects
// adding the actor themselves.
func CanManageProjectMembers(actor Actor, tenant TenantScope, ws WorkspaceScope, project ProjectScope, targetUserID string, targetIsWorkspaceMember bool) *Error {
	if err := AssertNotSelfGrant(actor.UserID, targetUserID); err != nil {
		return err
	}
	if actor.PlatformAdmin || actor.ActorType != ActorUser || tenant.Status != TenantActive || tenant.MembershipStatus != MembershipActive {
		return ErrForbidden
	}
	mgr := false
	if ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin {
		mgr = true
	}
	if project.LeadUserID != "" && project.LeadUserID == actor.UserID {
		// A lead must be an active workspace member (caller verified wsRole != "").
		mgr = ws.Role != ""
	}
	if tenant.Role == TenantRoleAdmin && project.LeadUserID != "" && project.LeadUserID == actor.UserID {
		mgr = true
	}
	if !mgr {
		return ErrForbidden
	}
	if !targetIsWorkspaceMember {
		return ErrValidation
	}
	return nil
}

// CanInvokeAgent decides whether actor may invoke agent. Visibility, invocation
// and management are separate: being a manager does not grant invocation and
// an agent never inherits a platform-admin exception.
func CanInvokeAgent(actor Actor, tenant TenantScope, ws WorkspaceScope, agent AgentScope, isProjectMember bool) *Error {
	if err := RequireTenantActive(tenant.Status); err != nil {
		return err
	}
	if actor.PlatformAdmin {
		return ErrForbidden
	}
	if agent.PendingScopeChange {
		return ErrScopeChangePending
	}
	switch agent.LifecycleStatus {
	case AgentLifecycleArchived:
		return ErrAgentArchived
	case AgentLifecycleActive, "":
	default:
		return ErrAgentPaused
	}
	if agent.LegacyPrivate {
		allowed := actor.UserID != "" && (actor.UserID == agent.LegacyOwnerID || actor.UserID == agent.ManagerUserID)
		if !allowed {
			return ErrForbidden
		}
		if tenant.MembershipStatus != MembershipActive && !IsRestrictedGuest(tenant.Role, tenant.MembershipStatus) {
			return ErrForbidden
		}
		return nil
	}
	switch agent.ScopeType {
	case ScopeTenant:
		if tenant.MembershipStatus != MembershipActive {
			return ErrForbidden
		}
		return nil
	case ScopeWorkspace:
		if tenant.MembershipStatus != MembershipActive {
			return ErrForbidden
		}
		if ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin || ws.Role == WorkspaceRoleMember {
			return nil
		}
		return ErrForbidden
	case ScopeProject:
		if tenant.MembershipStatus != MembershipActive || !isProjectMember {
			return ErrForbidden
		}
		return nil
	case ScopePersonal:
		if tenant.MembershipStatus != MembershipActive {
			return ErrForbidden
		}
		if actor.UserID != "" && actor.UserID == agent.ScopeID {
			return nil
		}
		return ErrForbidden
	default:
		return ErrForbidden
	}
}

// CanManageAgent reports management rights over an agent: creator/manager plus
// the manager of the agent's own scope. Management does not grant invocation
// or execution-data reads.
func CanManageAgent(actor Actor, tenant TenantScope, ws WorkspaceScope, isProjectLead bool, agent AgentScope) bool {
	if actor.PlatformAdmin || actor.ActorType != ActorUser {
		return false
	}
	if tenant.Status != TenantActive || tenant.MembershipStatus != MembershipActive {
		return false
	}
	if actor.UserID != "" && (actor.UserID == agent.ManagerUserID || actor.UserID == agent.LegacyOwnerID) {
		return true
	}
	switch agent.ScopeType {
	case ScopeTenant:
		return tenant.Role == TenantRoleAdmin
	case ScopeWorkspace:
		return ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin
	case ScopeProject:
		return isProjectLead || ws.Role == WorkspaceRoleOwner || ws.Role == WorkspaceRoleAdmin
	case ScopePersonal:
		return actor.UserID != "" && actor.UserID == agent.ScopeID
	default:
		return false
	}
}

// CanApproveScopeChange reports whether the actor may approve a scope change
// whose target is (toScopeType, toScopeID). targetIsProjectLead and
// targetWorkspaceRole describe the actor at the target scope.
func CanApproveScopeChange(actor Actor, tenant TenantScope, requesterUserID, toScopeType, toScopeID string, targetWorkspaceRole string, targetIsProjectLead bool) *Error {
	if actor.UserID != "" && actor.UserID == requesterUserID {
		return ErrSelfApproval
	}
	if actor.PlatformAdmin || actor.ActorType != ActorUser || tenant.Status != TenantActive || tenant.MembershipStatus != MembershipActive {
		return ErrForbidden
	}
	switch toScopeType {
	case ScopeTenant:
		if tenant.Role == TenantRoleAdmin {
			return nil
		}
	case ScopeWorkspace:
		if targetWorkspaceRole == WorkspaceRoleOwner || targetWorkspaceRole == WorkspaceRoleAdmin {
			return nil
		}
	case ScopeProject:
		if targetIsProjectLead || targetWorkspaceRole == WorkspaceRoleOwner || targetWorkspaceRole == WorkspaceRoleAdmin {
			return nil
		}
	case ScopePersonal:
		// The target user may approve a change into their own personal scope.
		// When the requester is that same user (self-approval is forbidden
		// above), a tenant admin is the fallback approver so the request cannot
		// deadlock with no eligible decision-maker.
		if actor.UserID != "" && actor.UserID == toScopeID {
			return nil
		}
		if tenant.Role == TenantRoleAdmin {
			return nil
		}
	default:
		return ErrValidation
	}
	return ErrForbidden
}

// CanReadExecutionData checks whether an actor may read an execution record
// carrying namespace scope information.
func CanReadExecutionData(actor Actor, tenant TenantScope, ws WorkspaceScope, scopeType, initiatorUserID, managerUserID string, isProjectMember bool) bool {
	if actor.PlatformAdmin {
		return false
	}
	if tenant.Status != TenantActive {
		return false
	}
	switch scopeType {
	case ExecutionScopePersonal:
		if tenant.MembershipStatus != MembershipActive {
			return false
		}
		return actor.UserID != "" && (actor.UserID == initiatorUserID || actor.UserID == managerUserID)
	case ExecutionScopeProject:
		return CanReadWorkspaceContent(actor, tenant, ws) && isProjectMember
	default:
		return CanReadWorkspaceContent(actor, tenant, ws)
	}
}

// platformContentTypes is the allowlist for the super-admin read-only content
// namespace. Credential types are permanently excluded and never match.
var platformContentTypes = map[string]bool{
	"workspace": true, "project": true, "issue": true, "comment": true,
	"doc": true, "chat_session": true, "chat_message": true, "run": true,
	"agent_config": true, "attachment": true, "autopilot": true, "autopilot_run": true,
	"personal_agent": true, "search": true,
}

// CanReadPlatformContent reports whether objectType is in the read-only
// allowlist. A true result still requires a per-access audit record.
func CanReadPlatformContent(platformAdmin bool, objectType string) bool {
	return platformAdmin && platformContentTypes[objectType]
}

// AssertNotSelfGrant rejects governance operations targeting the actor's own
// user id. The caller is responsible for writing the authz.self_grant_denied
// audit record before returning the error.
func AssertNotSelfGrant(actorUserID, targetUserID string) *Error {
	if actorUserID != "" && targetUserID != "" && strings.EqualFold(actorUserID, targetUserID) {
		return ErrSelfGrantForbidden
	}
	return nil
}

// ExecutionSnapshot is the immutable input used to derive a task's
// execution_namespace at enqueue time.
type ExecutionSnapshot struct {
	TenantID        string
	WorkspaceID     string
	ProjectID       string
	AgentID         string
	ScopeType       string
	ScopeID         string
	InitiatorUserID string
}

// ExecutionNamespace builds the deterministic namespace key described in
// design §3.4. Shared scopes use u:shared; personal executions always bind the
// initiating user so they cannot be widened by an agent scope change.
func ExecutionNamespace(s ExecutionSnapshot) string {
	project := s.ProjectID
	if project == "" {
		project = "none"
	}
	user := "shared"
	if s.ScopeType == ScopePersonal {
		user = s.InitiatorUserID
	}
	agent := s.AgentID
	if agent == "" {
		agent = "none"
	}
	return fmt.Sprintf("t:%s/w:%s/p:%s/a:%s/s:%s:%s/u:%s", s.TenantID, s.WorkspaceID, project, agent, s.ScopeType, s.ScopeID, user)
}

// NamespaceHash is the short filesystem-safe shard key used by the daemon
// execenv for Hermes/Codex storage paths.
func NamespaceHash(namespace string) string {
	sum := sha256.Sum256([]byte(namespace))
	return hex.EncodeToString(sum[:8])
}

// ValidTenantStatus reports whether status is a known tenant state.
func ValidTenantStatus(status string) bool {
	switch status {
	case TenantPendingVerification, TenantPendingReview, TenantPendingAdmin, TenantRejected, TenantActive, TenantSuspended:
		return true
	}
	return false
}

// ValidScopeType reports whether t is one of the four agent scope types.
func ValidScopeType(t string) bool {
	switch t {
	case ScopeTenant, ScopeWorkspace, ScopeProject, ScopePersonal:
		return true
	}
	return false
}
