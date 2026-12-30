package tenantgov

import (
	"net/http"
	"strings"
)

// Application review facts read from the tenant row under lock.
type ApplicationFacts struct {
	Exists         bool
	Source         string
	Status         string
	EmailVerified  bool
	PhoneVerified  bool
	ApplicantFound bool
}

// DecideApplicationApprove evaluates POST /api/platform/applications/{id}/approve.
func DecideApplicationApprove(f ApplicationFacts) Decision {
	if !f.Exists {
		return denyNotFound
	}
	if f.Source != "self_service" || f.Status != "pending_review" {
		return denyConflict
	}
	if !f.EmailVerified || !f.PhoneVerified {
		return denyValidation
	}
	if !f.ApplicantFound {
		return denyTenantAdminReq
	}
	return Allow
}

// DecideApplicationReject evaluates POST /api/platform/applications/{id}/reject.
// reason is the raw request reason; it is trimmed before the non-empty check.
func DecideApplicationReject(exists bool, source, status, reason string) (string, Decision) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return reason, denyValidation
	}
	if !exists {
		return reason, denyNotFound
	}
	if source != "self_service" || status != "pending_review" {
		return reason, denyConflict
	}
	return reason, Allow
}

// DecideTenantActivate evaluates POST /api/platform/tenants/{id}/activate.
// The boolean reports the already-active no-op path.
func DecideTenantActivate(status string, activeAdmins int) (Decision, bool) {
	if status == "active" {
		return Allow, true
	}
	if status != "pending_admin" && status != "pending_review" {
		return denyConflict, false
	}
	if activeAdmins < 1 {
		return denyTenantAdminReq, false
	}
	return Allow, false
}

// RequireReason trims a required request reason and denies empty values.
func RequireReason(raw string) (string, Decision) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return trimmed, denyValidation
	}
	return trimmed, Allow
}

// DecideTenantSuspend evaluates the state guard for
// POST /api/platform/tenants/{id}/suspend after the reason was validated.
func DecideTenantSuspend(status string) Decision {
	if status != "active" {
		return denyConflict
	}
	return Allow
}

// DecideTenantResume evaluates POST /api/platform/tenants/{id}/resume.
func DecideTenantResume(status string, activeAdmins int) Decision {
	if status != "suspended" {
		return denyConflict
	}
	if activeAdmins < 1 {
		return denyTenantAdminReq
	}
	return Allow
}

// Platform admin and read-only audit rules.

// DecidePlatformAdmin evaluates the caller check for /api/platform/* routes.
// actorIsUser is false for task-token (agent) actors.
func DecidePlatformAdmin(actorIsUser, isPlatformAdmin bool) Decision {
	if !actorIsUser || !isPlatformAdmin {
		return denyPlatformRequired
	}
	return Allow
}

// DecideContentRead evaluates contentReadOnlyMiddleware.
func DecideContentRead(method string) Decision {
	if method == http.MethodGet || method == http.MethodHead {
		return Allow
	}
	return denyContentReadOnly
}

// DecidePlatformReadAudit enforces the fail-closed audit rule: when the
// platform_access audit row cannot be written, no business content is served.
func DecidePlatformReadAudit(auditWriteFailed bool) Decision {
	if auditWriteFailed {
		return denyAuditUnavailable
	}
	return Allow
}

// Invitation acceptance rules.

// InvitationFacts is the locked invitation, tenant and membership state read by
// acceptTenantInvitation.
type InvitationFacts struct {
	SameInvitee      bool
	InvitationStatus string
	MembershipExists bool
	Expired          bool
	TenantStatus     string
	MembershipFound  bool
	MembershipRole   string
	MembershipStatus string
	InvitationRole   string
}

// InvitationAcceptDecision carries the accept outcome plus the follow-up
// effects the handler performs in the same transaction.
type InvitationAcceptDecision struct {
	Decision
	Idempotent     bool
	PersistExpired bool
	ActivateTenant bool
}

// DecideInvitationAccept evaluates POST /api/invitations/{id}/accept.
func DecideInvitationAccept(f InvitationFacts) InvitationAcceptDecision {
	if !f.SameInvitee {
		return InvitationAcceptDecision{Decision: denyInvitationAccount}
	}
	if f.InvitationStatus != "pending" {
		if f.InvitationStatus == "accepted" && f.MembershipExists {
			return InvitationAcceptDecision{Decision: Allow, Idempotent: true}
		}
		return InvitationAcceptDecision{Decision: denyInvitationPending}
	}
	if f.Expired {
		return InvitationAcceptDecision{Decision: denyInvitationExpired, PersistExpired: true}
	}
	switch f.TenantStatus {
	case "suspended":
		return InvitationAcceptDecision{Decision: denyTenantSuspended}
	case "pending_verification", "rejected":
		return InvitationAcceptDecision{Decision: denyTenantNotReady}
	}
	if f.MembershipFound && f.MembershipRole == "guest" && f.MembershipStatus == "restricted" {
		return InvitationAcceptDecision{Decision: denyGuestConfirm}
	}
	return InvitationAcceptDecision{
		Decision:       Allow,
		ActivateTenant: f.TenantStatus == "pending_admin" && f.InvitationRole == "admin",
	}
}

// DecideInvitationDecline evaluates POST /api/invitations/{id}/decline. Only
// the ownership check rejects; non-pending invitations are a no-op success.
func DecideInvitationDecline(sameInvitee bool) Decision {
	if !sameInvitee {
		return denyInvitationAccount
	}
	return Allow
}

// Member exit rules.

// MemberRemovalDecision carries the removal outcome and whether only the
// restricted-guest relationship is removed.
type MemberRemovalDecision struct {
	Decision
	RestrictedGuestOnly bool
}

// DecideMemberRemove evaluates DELETE /api/tenants/{tid}/members/{userId}.
func DecideMemberRemove(exists bool, targetRole, targetStatus, tenantStatus string, activeAdmins int) MemberRemovalDecision {
	if !exists {
		return MemberRemovalDecision{Decision: denyNotFound}
	}
	if targetRole == "admin" && targetStatus == "active" && tenantStatus == "active" && activeAdmins <= 1 {
		return MemberRemovalDecision{Decision: denyLastTenantAdmin}
	}
	if targetRole == "guest" && targetStatus == "restricted" {
		return MemberRemovalDecision{Decision: Allow, RestrictedGuestOnly: true}
	}
	return MemberRemovalDecision{Decision: Allow}
}

// DecideMemberLeave evaluates POST /api/tenants/{tid}/leave.
func DecideMemberLeave(role, tenantStatus string, activeAdmins int) Decision {
	if role == "admin" && tenantStatus == "active" && activeAdmins <= 1 {
		return denyLastTenantAdmin
	}
	return Allow
}

// Agent ownership transfer rules.

// ActiveTransferWorkspaceMember reports whether a workspace role counts as an
// active non-guest member for transfer purposes.
func ActiveTransferWorkspaceMember(role string) bool {
	switch role {
	case "owner", "admin", "member":
		return true
	default:
		return false
	}
}

// ActiveTransferTenantMember reports whether a tenant membership counts as an
// active non-guest member for transfer purposes.
func ActiveTransferTenantMember(role, status string) bool {
	return status == "active" && (role == "admin" || role == "member")
}

// TransferScopeType normalizes an agent scope type for transfer checks.
func TransferScopeType(scopeType string) string {
	if scopeType == "" {
		return "workspace"
	}
	return scopeType
}

// TransferRecipientScopeAllowed checks the scope-level part of recipient
// eligibility. inScope is the handler query result (project member or narrower
// workspace member); personal and tenant scopes need no extra membership row.
func TransferRecipientScopeAllowed(scopeType string, inScope bool) bool {
	switch TransferScopeType(scopeType) {
	case "project", "workspace":
		return inScope
	case "personal", "tenant":
		return true
	default:
		return false
	}
}

// TransferCreateFacts covers POST /api/agents/{id}/transfers.
type TransferCreateFacts struct {
	Archived         bool
	ToUserID         string
	ActorUserID      string
	ToUserValid      bool
	WorkspaceRole    string
	TenantStatus     string
	TenantRole       string
	MembershipStatus string
	AgentScopeType   string
	RecipientOK      bool
}

// DecideTransferCreate evaluates transfer proposal creation.
func DecideTransferCreate(f TransferCreateFacts) Decision {
	if f.Archived {
		return denyAgentArchived
	}
	if f.ToUserID == "" {
		return denyValidation
	}
	if f.ToUserID == f.ActorUserID {
		return denyValidation
	}
	if !f.ToUserValid {
		return denyValidation
	}
	isTenantAdmin := f.TenantStatus == "active" && f.TenantRole == "admin" && f.MembershipStatus == "active"
	if !ActiveTransferWorkspaceMember(f.WorkspaceRole) &&
		!(isTenantAdmin && f.AgentScopeType == "tenant") {
		return denyForbidden
	}
	if !f.RecipientOK {
		return denyValidation
	}
	return Allow
}

// TransferDecisionFacts covers POST /api/agents/{id}/transfers/{transferId}/accept|reject.
type TransferDecisionFacts struct {
	Status      string
	ToUserID    string
	ActorUserID string
	RecipientOK bool
}

// DecideTransferDecision evaluates accepting or rejecting a pending transfer.
func DecideTransferDecision(f TransferDecisionFacts) Decision {
	if f.Status != "pending" {
		return denyConflict
	}
	if f.ToUserID == "" || f.ToUserID != f.ActorUserID {
		return denyForbidden
	}
	if !f.RecipientOK {
		return denyForbidden
	}
	return Allow
}
