package authz

import "testing"

func TestPersonalScopeChangeApprovalHasEligibleApprover(t *testing.T) {
	tenant := activeTenant(TenantRoleMember, MembershipActive)
	requester := Actor{UserID: "u1", ActorType: ActorUser}
	if err := CanApproveScopeChange(requester, tenant, "u1", ScopePersonal, "u1", "", false); err != ErrSelfApproval {
		t.Fatalf("requester self-approval = %v, want self_approval_forbidden", err)
	}
	adminActor := Actor{UserID: "admin", ActorType: ActorUser}
	adminTenant := activeTenant(TenantRoleAdmin, MembershipActive)
	if err := CanApproveScopeChange(adminActor, adminTenant, "u1", ScopePersonal, "u1", "", false); err != nil {
		t.Fatalf("tenant admin should approve personal scope change: %v", err)
	}
	otherMember := Actor{UserID: "u2", ActorType: ActorUser}
	if err := CanApproveScopeChange(otherMember, tenant, "u1", ScopePersonal, "u1", "", false); err != ErrForbidden {
		t.Fatalf("plain member approving another user's personal scope = %v, want forbidden", err)
	}
	// The target user is eligible when they are not the requester.
	if err := CanApproveScopeChange(requester, adminTenant, "u2", ScopePersonal, "u1", "", false); err != nil {
		t.Fatalf("target user should approve personal scope change: %v", err)
	}
}
