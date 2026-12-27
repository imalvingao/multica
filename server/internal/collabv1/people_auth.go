package collabv1

import (
	"context"

	"github.com/multica-ai/multica/server/internal/authz"
)

// humanCandidateIdentity builds the human principal used to evaluate a
// resolved person against the RBAC policies and scope membership. The
// candidate is always evaluated as a human user; agent identities are never
// resolved as role assignees.
func humanCandidateIdentity(tenantID, userID string) Identity {
	return Identity{
		TenantID:        tenantID,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
	}
}

// ActiveTenantMember reports whether userID is an active human member of the
// tenant. Organization membership rows may only reference such users.
func (a *Authorizer) ActiveTenantMember(ctx context.Context, tenantID, userID string) (bool, *Error) {
	if a == nil || a.Directory == nil || tenantID == "" || userID == "" {
		return false, nil
	}
	scope := Scope{Kind: ScopeKindTenant, TenantID: tenantID}
	access, aerr := a.Directory.LoadAccess(ctx, humanCandidateIdentity(tenantID, userID), scope)
	if aerr != nil {
		if aerr.Code == CodeInternal {
			return false, aerr
		}
		return false, nil
	}
	t := access.Tenant
	ok := t.TenantID == tenantID &&
		t.Role != "" &&
		t.Status == authz.TenantActive &&
		t.MembershipStatus == authz.MembershipActive
	return ok, nil
}

// CandidateAllowed evaluates a resolved person against the same scope access
// and deny-wins policy evaluation as the caller. Organization membership never
// grants access: the candidate must independently hold the scope membership
// and the permission.
func (a *Authorizer) CandidateAllowed(ctx context.Context, tenantID, userID string, perm Permission, scope Scope) (bool, *Error) {
	if a == nil || a.Directory == nil || tenantID == "" || userID == "" {
		return false, nil
	}
	if scope.TenantID != tenantID {
		return false, nil
	}
	candidate := humanCandidateIdentity(tenantID, userID)
	access, aerr := a.Directory.LoadAccess(ctx, candidate, scope)
	if aerr != nil {
		if aerr.Code == CodeInternal {
			return false, aerr
		}
		return false, nil
	}
	if err := a.checkAccess(candidate, scope, access, false); err != nil {
		if err.Code == CodeInternal {
			return false, err
		}
		return false, nil
	}
	allowed, aerr := a.allowed(ctx, candidate, access, scope, perm)
	if aerr != nil {
		return false, aerr
	}
	return allowed, nil
}

// PolicyRev returns the current revision of the tenant policy set. The rev is
// the highest policy revision for the tenant (0 when none exist). A policy
// store failure is returned as an internal error; there is no fallback.
func (a *Authorizer) PolicyRev(ctx context.Context, tenantID string) (int64, *Error) {
	if a == nil || a.Policies == nil {
		return 0, nil
	}
	policies, err := a.Policies.ListByTenant(ctx, tenantID)
	if err != nil {
		return 0, ErrInternal()
	}
	var rev int64
	for _, p := range policies {
		if p.Rev > rev {
			rev = p.Rev
		}
	}
	return rev, nil
}

// AuditResolution records the role resolution outcome, including exempt,
// blocked and denied outcomes, as a desensitized collab audit event.
func (a *Authorizer) AuditResolution(ctx context.Context, id Identity, scope Scope, reqID, result, reason string, extras map[string]any) {
	if a == nil {
		return
	}
	res := &ResourceMeta{ID: reqID, Kind: "requirement", Scope: scope, State: "resolve"}
	md := map[string]any{"phase": "resolve"}
	for k, v := range extras {
		md[k] = v
	}
	a.audit(ctx, id, PermBindingRead, scope, res, result, reason, md)
}
