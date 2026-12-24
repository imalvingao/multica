package authz

import (
	"strings"
	"testing"
)

func activeTenant(role, status string) TenantScope {
	return TenantScope{TenantID: "tenant-a", Status: TenantActive, Role: role, MembershipStatus: status}
}

func TestTenantAdminCannotReadWorkspaceContentWithoutMembership(t *testing.T) {
	actor := Actor{UserID: "ta", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleAdmin, MembershipActive)
	ws := WorkspaceScope{WorkspaceID: "ws1", Role: ""}
	if CanReadWorkspaceContent(actor, tenant, ws) {
		t.Fatal("tenant admin without workspace membership must not read workspace content")
	}
	if !CanManageTenant(actor, tenant) {
		t.Fatal("tenant admin should manage the tenant")
	}
	if !CanManageWorkspace(actor, tenant, ws) {
		t.Fatal("tenant admin should manage workspace governance")
	}
	ws.Role = WorkspaceRoleMember
	if !CanReadWorkspaceContent(actor, tenant, ws) {
		t.Fatal("tenant admin who is a member should read content")
	}
}

func TestSelfGrantIsForbidden(t *testing.T) {
	actor := Actor{UserID: "ta", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleAdmin, MembershipActive)
	ws := WorkspaceScope{WorkspaceID: "ws1"}
	if err := CanManageWorkspaceMembers(actor, tenant, ws, "ta"); err != ErrSelfGrantForbidden {
		t.Fatalf("got %v, want self_grant_forbidden", err)
	}
	if err := CanManageWorkspaceMembers(actor, tenant, ws, "other"); err != nil {
		t.Fatalf("adding another member should be allowed for workspace manager: %v", err)
	}
	if err := AssertNotSelfGrant("u1", "U1"); err != ErrSelfGrantForbidden {
		t.Fatal("self-grant check must be case-insensitive")
	}
	if err := AssertNotSelfGrant("u1", "u2"); err != nil {
		t.Fatalf("different users must pass: %v", err)
	}
}

func TestProjectAccessModes(t *testing.T) {
	tenant := activeTenant(TenantRoleMember, MembershipActive)
	member := Actor{UserID: "u1", ActorType: ActorUser}
	owner := WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleOwner}
	plain := WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleMember}
	guest := WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleGuest}

	legacyWorkspace := ProjectScope{ProjectID: "p1", Visibility: ProjectVisibilityWorkspace, LegacyAccess: true}
	if !CanAccessProject(member, tenant, plain, legacyWorkspace) {
		t.Fatal("legacy workspace project must remain visible to workspace members")
	}
	if CanAccessProject(member, tenant, guest, legacyWorkspace) {
		t.Fatal("workspace-scope legacy project must stay hidden from guests")
	}
	legacyPrivate := ProjectScope{ProjectID: "p2", Visibility: ProjectVisibilityPrivate, LegacyAccess: true}
	if !CanAccessProject(member, tenant, owner, legacyPrivate) {
		t.Fatal("legacy private project keeps owner/admin visibility")
	}
	membersOnly := ProjectScope{ProjectID: "p3", Visibility: ProjectVisibilityMembers, LegacyAccess: false, IsMember: false}
	if CanAccessProject(member, tenant, owner, membersOnly) {
		t.Fatal("owner without project membership must not read a members-only project")
	}
	membersOnly.IsMember = true
	for _, ws := range []WorkspaceScope{plain, owner, guest} {
		if !CanAccessProject(member, tenant, ws, membersOnly) {
			t.Fatalf("project member must read members-only project (ws role %q)", ws.Role)
		}
	}
}

func TestRestrictedGuestHasOnlyOriginalGuestAccess(t *testing.T) {
	actor := Actor{UserID: "g1", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleGuest, MembershipRestricted)
	if !CanReadWorkspaceContent(actor, tenant, WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleGuest}) {
		t.Fatal("restricted guest keeps original guest workspace access")
	}
	if CanReadWorkspaceContent(actor, tenant, WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleMember}) {
		t.Fatal("restricted guest must not gain member access")
	}
	if CanManageTenant(actor, TenantScope{TenantID: "t", Status: TenantActive, Role: TenantRoleGuest, MembershipStatus: MembershipRestricted}) {
		t.Fatal("restricted guest must not manage tenant")
	}
}

func TestSuspendedTenantDeniesEverything(t *testing.T) {
	actor := Actor{UserID: "u1", ActorType: ActorUser}
	tenant := TenantScope{TenantID: "t", Status: TenantSuspended, Role: TenantRoleAdmin, MembershipStatus: MembershipActive}
	if err := RequireTenantActive(tenant.Status); err != ErrTenantSuspended {
		t.Fatalf("got %v, want tenant_suspended", err)
	}
	if CanReadWorkspaceContent(actor, tenant, WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleOwner}) {
		t.Fatal("suspended tenant denies workspace content")
	}
	if CanManageTenant(actor, tenant) {
		t.Fatal("suspended tenant denies management")
	}
}

func TestAgentInvocationScopes(t *testing.T) {
	user := Actor{UserID: "u1", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleMember, MembershipActive)
	ws := WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleMember}
	base := AgentScope{LifecycleStatus: AgentLifecycleActive}

	cases := []struct {
		name      string
		agent     AgentScope
		ws        WorkspaceScope
		isProject bool
		want      bool
	}{
		{"tenant scope active member", AgentScope{ScopeType: ScopeTenant, LifecycleStatus: AgentLifecycleActive}, ws, false, true},
		{"workspace scope member", AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", LifecycleStatus: AgentLifecycleActive}, ws, false, true},
		{"project scope non-member", AgentScope{ScopeType: ScopeProject, ScopeID: "p1", LifecycleStatus: AgentLifecycleActive}, ws, false, false},
		{"project scope member", AgentScope{ScopeType: ScopeProject, ScopeID: "p1", LifecycleStatus: AgentLifecycleActive}, ws, true, true},
		{"personal scope self", AgentScope{ScopeType: ScopePersonal, ScopeID: "u1", LifecycleStatus: AgentLifecycleActive}, ws, false, true},
		{"personal scope other", AgentScope{ScopeType: ScopePersonal, ScopeID: "u2", LifecycleStatus: AgentLifecycleActive}, ws, false, false},
		{"paused agent", AgentScope{ScopeType: ScopeTenant, LifecycleStatus: AgentLifecyclePaused}, ws, false, false},
		{"archived agent", AgentScope{ScopeType: ScopeTenant, LifecycleStatus: AgentLifecycleArchived}, ws, false, false},
		{"legacy private other", AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", LifecycleStatus: AgentLifecycleActive, LegacyPrivate: true, LegacyOwnerID: "u2", ManagerUserID: "u2"}, ws, false, false},
		{"legacy private owner", AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", LifecycleStatus: AgentLifecycleActive, LegacyPrivate: true, LegacyOwnerID: "u1", ManagerUserID: "u1"}, ws, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CanInvokeAgent(user, tenant, tc.ws, tc.agent, tc.isProject)
			if (err == nil) != tc.want {
				t.Fatalf("CanInvokeAgent = %v, want allowed=%v", err, tc.want)
			}
		})
	}
	_ = base

	// A platform admin never inherits invocation rights.
	sa := Actor{UserID: "sa", ActorType: ActorPlatformAdmin, PlatformAdmin: true}
	if err := CanInvokeAgent(sa, tenant, ws, AgentScope{ScopeType: ScopeTenant, LifecycleStatus: AgentLifecycleActive}, false); err == nil {
		t.Fatal("platform admin must not invoke agents")
	}
	// Workspace guest cannot invoke a workspace-scoped shared agent.
	guest := WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleGuest}
	if err := CanInvokeAgent(user, tenant, guest, AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", LifecycleStatus: AgentLifecycleActive}, false); err == nil {
		t.Fatal("workspace guest must not invoke workspace-scoped shared agent")
	}
}

func TestCanManageAgentSeparatesManagementFromInvocation(t *testing.T) {
	tenantAdmin := Actor{UserID: "ta", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleAdmin, MembershipActive)
	agent := AgentScope{ScopeType: ScopeTenant, ScopeID: "tenant-a", ManagerUserID: "creator", LifecycleStatus: AgentLifecycleActive}
	if !CanManageAgent(tenantAdmin, tenant, WorkspaceScope{}, false, agent) {
		t.Fatal("tenant admin governs tenant-scoped agent")
	}
	wsAgentForAdmin := AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", ManagerUserID: "creator", LifecycleStatus: AgentLifecycleActive}
	if CanManageAgent(tenantAdmin, tenant, WorkspaceScope{WorkspaceID: "ws1"}, false, wsAgentForAdmin) {
		t.Fatal("tenant admin does not govern workspace-scoped agents without workspace role")
	}
	if err := CanInvokeAgent(tenantAdmin, tenant, WorkspaceScope{WorkspaceID: "ws1"}, wsAgentForAdmin, false); err == nil {
		t.Fatal("tenant admin who is not a workspace member must not invoke a workspace-scoped agent")
	}
	member := Actor{UserID: "m1", ActorType: ActorUser}
	tenantMember := activeTenant(TenantRoleMember, MembershipActive)
	if CanManageAgent(member, tenantMember, WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleMember}, false, agent) {
		t.Fatal("plain member does not manage a tenant agent they did not create")
	}
	wsAgent := AgentScope{ScopeType: ScopeWorkspace, ScopeID: "ws1", ManagerUserID: "creator"}
	if !CanManageAgent(member, tenantMember, WorkspaceScope{WorkspaceID: "ws1", Role: WorkspaceRoleAdmin}, false, wsAgent) {
		t.Fatal("workspace admin governs workspace-scoped agent")
	}
}

func TestScopeChangeApprovalCannotSelfApprove(t *testing.T) {
	requester := Actor{UserID: "u1", ActorType: ActorUser}
	tenant := activeTenant(TenantRoleAdmin, MembershipActive)
	if err := CanApproveScopeChange(requester, tenant, "u1", ScopeTenant, "tenant-a", "", false); err != ErrSelfApproval {
		t.Fatalf("requester approving own change: got %v, want self_approval_forbidden", err)
	}
	approver := Actor{UserID: "u2", ActorType: ActorUser}
	if err := CanApproveScopeChange(approver, tenant, "u1", ScopeTenant, "tenant-a", "", false); err != nil {
		t.Fatalf("another tenant admin should approve: %v", err)
	}
	member := Actor{UserID: "u3", ActorType: ActorUser}
	memberTenant := activeTenant(TenantRoleMember, MembershipActive)
	if err := CanApproveScopeChange(member, memberTenant, "u1", ScopeTenant, "tenant-a", "", false); err != ErrForbidden {
		t.Fatalf("plain member cannot approve tenant scope: %v", err)
	}
	if err := CanApproveScopeChange(member, memberTenant, "u1", ScopeWorkspace, "ws2", WorkspaceRoleAdmin, false); err != nil {
		t.Fatalf("target workspace admin approves workspace scope: %v", err)
	}
}

func TestExecutionNamespaceIsDeterministicAndPersonalBound(t *testing.T) {
	shared := ExecutionNamespace(ExecutionSnapshot{
		TenantID: "t1", WorkspaceID: "w1", ProjectID: "p1", AgentID: "a1",
		ScopeType: ScopeWorkspace, ScopeID: "w1", InitiatorUserID: "u1",
	})
	want := "t:t1/w:w1/p:p1/a:a1/s:workspace:w1/u:shared"
	if shared != want {
		t.Fatalf("namespace = %q, want %q", shared, want)
	}
	again := ExecutionNamespace(ExecutionSnapshot{
		TenantID: "t1", WorkspaceID: "w1", ProjectID: "p1", AgentID: "a1",
		ScopeType: ScopeWorkspace, ScopeID: "w1", InitiatorUserID: "u2",
	})
	if again != shared {
		t.Fatal("shared execution namespace must not depend on initiator")
	}
	personalA := ExecutionNamespace(ExecutionSnapshot{
		TenantID: "t1", WorkspaceID: "w1", AgentID: "a1",
		ScopeType: ScopePersonal, ScopeID: "u1", InitiatorUserID: "u1",
	})
	personalB := ExecutionNamespace(ExecutionSnapshot{
		TenantID: "t1", WorkspaceID: "w1", AgentID: "a1",
		ScopeType: ScopePersonal, ScopeID: "u1", InitiatorUserID: "u2",
	})
	if personalA == personalB {
		t.Fatal("personal executions by different initiators must have distinct namespaces")
	}
	if !strings.Contains(personalA, "/s:personal:u1/u:u1") || !strings.Contains(personalA, "/p:none/") {
		t.Fatalf("unexpected personal namespace %q", personalA)
	}
	if NamespaceHash(shared) == NamespaceHash(personalA) || len(NamespaceHash(shared)) != 16 {
		t.Fatal("namespace hash must be 16 hex chars and shard distinct namespaces")
	}
}

func TestPlatformContentAllowlistExcludesCredentials(t *testing.T) {
	for _, allowed := range []string{"workspace", "issue", "doc", "chat_session", "run", "personal_agent", "attachment"} {
		if !CanReadPlatformContent(true, allowed) {
			t.Errorf("%s should be in platform read allowlist", allowed)
		}
		if CanReadPlatformContent(false, allowed) {
			t.Errorf("non platform admin must not read %s", allowed)
		}
	}
	for _, denied := range []string{"agent_secret", "platform_admin", "credential", "token", "env", "mcp_config", "audit_event", "unknown"} {
		if CanReadPlatformContent(true, denied) {
			t.Errorf("%s must never be readable through platform content namespace", denied)
		}
	}
}

func TestExecutionDataReadRules(t *testing.T) {
	tenant := activeTenant(TenantRoleMember, MembershipActive)
	ws := WorkspaceScope{WorkspaceID: "w1", Role: WorkspaceRoleMember}
	actor := Actor{UserID: "u1", ActorType: ActorUser}
	if !CanReadExecutionData(actor, tenant, ws, ExecutionScopeWorkspace, "u2", "u2", false) {
		t.Fatal("workspace execution data readable by workspace member")
	}
	if CanReadExecutionData(actor, tenant, ws, ExecutionScopePersonal, "u2", "u3", false) {
		t.Fatal("personal execution data is private to initiator and manager")
	}
	if !CanReadExecutionData(Actor{UserID: "u2"}, tenant, ws, ExecutionScopePersonal, "u2", "u2", false) {
		t.Fatal("initiator reads own personal execution data")
	}
	if CanReadExecutionData(actor, tenant, ws, ExecutionScopeProject, "u1", "u1", false) {
		t.Fatal("project execution data requires project membership")
	}
	sa := Actor{UserID: "sa", ActorType: ActorPlatformAdmin, PlatformAdmin: true}
	if CanReadExecutionData(sa, tenant, ws, ExecutionScopeWorkspace, "u1", "u1", false) {
		t.Fatal("platform read goes through the audited read-only namespace, not this helper")
	}
}
