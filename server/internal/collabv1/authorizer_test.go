package collabv1

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/authz"
)

func TestAuthorizerRoleMatrixAndScopeAdmin(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	tenantA := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}

	human := func(userID string) Identity {
		return Identity{TenantID: h.tenantA, UserID: userID, EffectiveUserID: userID, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	}
	admin, member, guest, lead := human(h.adminA), human(h.memberA), human(h.guestA), human(h.leadA)

	// Creation classes default to scope admins only: project lead and tenant
	// admin succeed, ordinary member is denied.
	if _, err := a.AuthorizeScope(ctx, lead, PermIterationCreate, projA2); err != nil {
		t.Errorf("project lead iteration.create denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, lead, PermReleaseCreate, projA2); err != nil {
		t.Errorf("project lead release.create denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, member, PermIterationCreate, projA2); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("member iteration.create = %+v, want 403 DENIED", err)
	}
	if _, err := a.AuthorizeScope(ctx, member, PermReleaseCreate, projA2); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("member release.create = %+v, want 403 DENIED", err)
	}
	if _, err := a.AuthorizeScope(ctx, admin, PermIterationCreate, wsA1); err != nil {
		t.Errorf("tenant admin iteration.create denied: %v", err)
	}

	// Default role reads and writes.
	if _, err := a.AuthorizeScope(ctx, member, PermRequirementRead, tenantA); err != nil {
		t.Errorf("member requirement.read at tenant scope denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, member, PermRequirementCreate, tenantA); err != nil {
		t.Errorf("member requirement.create at tenant scope denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, guest, PermRequirementRead, wsA1); err != nil {
		t.Errorf("guest requirement.read at workspace scope denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, guest, PermRequirementCreate, wsA1); err == nil || err.Code != CodeDenied || err.Status != 403 {
		t.Errorf("guest requirement.create = %+v, want 403 DENIED", err)
	}

	// Explicit user allow elevates above defaults; a deny always wins.
	h.policies.Add(Policy{ID: testUUID(t, 601), TenantID: h.tenantA, Scope: projA2, Action: PermIterationCreate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	if _, err := a.AuthorizeScope(ctx, member, PermIterationCreate, projA2); err != nil {
		t.Errorf("explicit user allow denied: %v", err)
	}
	h.policies.Add(Policy{ID: testUUID(t, 602), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermIterationCreate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	if _, err := a.AuthorizeScope(ctx, member, PermIterationCreate, projA2); err == nil || err.Code != CodeDenied {
		t.Errorf("deny-wins failed: %+v", err)
	}
	h.policies.Replace(nil)

	// Explicit role grant applies to matching role only.
	h.policies.Add(Policy{ID: testUUID(t, 603), TenantID: h.tenantA, Scope: tenantA, Action: PermOrgMemberManage, SubjectKind: SubjectRole, SubjectID: "member", Effect: EffectAllow})
	if _, err := a.AuthorizeScope(ctx, member, PermOrgMemberManage, wsA1); err != nil {
		t.Errorf("role grant denied to member: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, guest, PermOrgMemberManage, wsA1); err == nil || err.Code != CodeDenied {
		t.Errorf("role grant leaked to guest: %+v", err)
	}
	h.policies.Replace(nil)

	// Workspace-subject grant applies to requests in that workspace.
	h.policies.Add(Policy{ID: testUUID(t, 604), TenantID: h.tenantA, Scope: wsA1, Action: PermIterationCreate, SubjectKind: SubjectWorkspace, SubjectID: h.wsA1, Effect: EffectAllow})
	if _, err := a.AuthorizeScope(ctx, member, PermIterationCreate, projA2); err != nil {
		t.Errorf("workspace-subject grant denied: %v", err)
	}
	h.policies.Replace(nil)

	// Unknown permission keys are denied rather than allowed.
	if _, err := a.AuthorizeScope(ctx, member, Permission("unknown.read"), tenantA); err == nil || err.Code != CodeDenied {
		t.Errorf("unknown permission = %+v, want 403 DENIED", err)
	}
	// Invalid scopes fail validation before authorization.
	if _, err := a.AuthorizeScope(ctx, member, PermRequirementRead, Scope{Kind: "bad"}); err == nil || err.Code != CodeInvalidField || err.Status != 400 {
		t.Errorf("invalid scope = %+v, want 400 INVALID_FIELD", err)
	}
	// Cross-tenant agent identity is hidden with 404.
	foreignAgent := Identity{TenantID: h.tenantB, UserID: h.memberA, EffectiveUserID: h.memberA, AgentID: h.agentA, TaskID: h.taskA, ActorType: authz.ActorAgent, Source: authz.SourceTaskToken}
	if _, err := a.AuthorizeScope(ctx, foreignAgent, PermRequirementRead, projA); err == nil || err.Code != CodeNotFound || err.Status != 404 {
		t.Errorf("cross-tenant agent = %+v, want 404 NOT_FOUND", err)
	}
	// Legacy tenant mode closes the collaboration domain.
	legacy := &Authorizer{Directory: h.dir, Policies: h.policies, Audit: h.audit, TenantModeOn: false}
	if _, err := legacy.AuthorizeScope(ctx, member, PermRequirementRead, tenantA); err == nil || err.Code != CodeDenied || err.Status != 403 {
		t.Errorf("legacy mode = %+v, want 403 DENIED", err)
	}
}

func TestAuthorizerPlatformAdminAndAgentDelegation(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	tenantA := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	projA := h.projAScope()

	// Platform administrators have a read-only audit view by default.
	h.audit.Reset()
	pa := Identity{UserID: h.platformAdmin, EffectiveUserID: h.platformAdmin, ActorType: authz.ActorPlatformAdmin, Source: authz.SourcePlatform, PlatformAdmin: true}
	if _, err := a.AuthorizeScope(ctx, pa, PermAuditRead, tenantA); err != nil {
		t.Fatalf("platform admin audit.read denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, pa, PermRequirementRead, tenantA); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("platform admin requirement.read = %+v, want 403 DENIED", err)
	}
	records := h.audit.Records()
	if len(records) != 2 {
		t.Fatalf("platform admin audit records = %d, want 2", len(records))
	}
	if records[0].Result != "success" || records[0].Action != string(PermAuditRead) {
		t.Errorf("audit read record = %+v", records[0])
	}
	if records[1].Result != "denied" || records[1].ReasonCode != CodeDenied || records[1].Action != string(PermRequirementRead) {
		t.Errorf("denied record = %+v", records[1])
	}

	// Agent needs an explicit grant and its effective user must be allowed.
	agent := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, AgentID: h.agentA, TaskID: h.taskA, ActorType: authz.ActorAgent, Source: authz.SourceTaskToken}
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 701), TenantID: h.tenantA, Scope: projA, Action: PermRequirementUpdate, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	if _, err := a.AuthorizeScope(ctx, agent, PermRequirementUpdate, projA); err != nil {
		t.Errorf("granted agent requirement.update denied: %v", err)
	}
	if _, err := a.AuthorizeScope(ctx, agent, PermRequirementRead, projA); err == nil || err.Code != CodeDenied {
		t.Errorf("ungranted agent requirement.read = %+v, want 403 DENIED", err)
	}
	// Delegation scope: project agent cannot act on the whole tenant even with a tenant grant.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 702), TenantID: h.tenantA, Scope: tenantA, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	if _, err := a.AuthorizeScope(ctx, agent, PermRequirementRead, tenantA); err == nil || err.Code != CodeDenied || err.Status != 403 {
		t.Errorf("project agent tenant scope = %+v, want 403 DENIED", err)
	}
	// Effective-user deny blocks the agent even with an explicit agent grant.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 703), TenantID: h.tenantA, Scope: projA, Action: PermRequirementUpdate, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
		{ID: testUUID(t, 704), TenantID: h.tenantA, Scope: tenantA, Action: PermRequirementUpdate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
	})
	if _, err := a.AuthorizeScope(ctx, agent, PermRequirementUpdate, projA); err == nil || err.Code != CodeDenied {
		t.Errorf("effective-user deny failed: %+v", err)
	}

	// Human-only permissions reject agents with HUMAN_REQUIRED even when granted.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 705), TenantID: h.tenantA, Scope: projA, Action: "*", SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	for _, perm := range []Permission{PermBaselineConfirm, PermChangeDecide, PermGateVote, PermAcceptanceDecide, PermAcceptanceUserConfirm} {
		_, err := a.AuthorizeScope(ctx, agent, perm, projA)
		if err == nil || err.Status != 403 || err.Code != CodeHumanRequired {
			t.Errorf("agent %s = %+v, want 403 HUMAN_REQUIRED", perm, err)
		}
	}
	// A non-human-only action is still allowed under the wildcard grant.
	if _, err := a.AuthorizeScope(ctx, agent, PermRequirementUpdate, projA); err != nil {
		t.Errorf("agent wildcard grant denied for non-human-only action: %v", err)
	}
}

func TestAuthorizerObjectHidingAndScopeContainment(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	guest := Identity{TenantID: h.tenantA, UserID: h.guestA, EffectiveUserID: h.guestA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	member := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, ActorType: authz.ActorUser, Source: authz.SourceJWT}

	// Denied object action reveals 403 only when the caller may read the object.
	resProjA := &ResourceMeta{ID: h.reqA, Kind: "requirement", Scope: projA, Rev: 3}
	if _, err := a.AuthorizeObject(ctx, guest, PermRequirementUpdate, projA, resProjA); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("guest update object = %+v, want 403 DENIED", err)
	}
	// Without read permission the object existence is hidden with 404.
	resPolicy := &ResourceMeta{ID: testUUID(t, 801), Kind: "policy", Scope: wsA1, Rev: 1}
	if _, err := a.AuthorizeObject(ctx, guest, PermPolicyManage, wsA1, resPolicy); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("guest policy.manage object = %+v, want 404 NOT_FOUND", err)
	}

	// Resource outside the requested scope -> 422 SCOPE_MISMATCH.
	resProjA2 := &ResourceMeta{ID: h.reqA2, Kind: "requirement", Scope: projA2, Rev: 2}
	if _, err := a.AuthorizeObject(ctx, member, PermRequirementRead, projA, resProjA2); err == nil || err.Status != 422 || err.Code != CodeScopeMismatch {
		t.Errorf("uncovered object scope = %+v, want 422 SCOPE_MISMATCH", err)
	}
	// Resource in another tenant -> 404 NOT_FOUND.
	resProjB := &ResourceMeta{ID: h.reqB, Kind: "requirement", Scope: projB, Rev: 1}
	if _, err := a.AuthorizeObject(ctx, member, PermRequirementRead, Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, resProjB); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("cross-tenant object = %+v, want 404 NOT_FOUND", err)
	}
	// Agent delegation containment is checked even when the permission is granted.
	agent := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, AgentID: h.agentA, TaskID: h.taskA, ActorType: authz.ActorAgent, Source: authz.SourceTaskToken}
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 802), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	if _, err := a.AuthorizeObject(ctx, agent, PermRequirementRead, wsA1, &ResourceMeta{ID: testUUID(t, 803), Kind: "requirement", Scope: wsA1, Rev: 1}); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("project agent workspace object = %+v, want 403 DENIED", err)
	}
}
