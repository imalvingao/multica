package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func permissionsTestHumanIdentity(tenantID, userID string) Identity {
	return Identity{
		TenantID:        tenantID,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
		CredentialType:  "session_bearer",
	}
}

func permissionsTestAgentIdentity(h *testHarness, userID, agentID, taskID string) Identity {
	return Identity{
		TenantID:        h.tenantA,
		UserID:          userID,
		EffectiveUserID: userID,
		AgentID:         agentID,
		TaskID:          taskID,
		ActorType:       authz.ActorAgent,
		Source:          authz.SourceTaskToken,
		CredentialType:  "task_token",
	}
}

func requireSyncPermissions(t *testing.T, body map[string]any, wantRead, wantRetry bool) {
	t.Helper()
	raw, ok := body["permissions"]
	if !ok {
		t.Fatalf("response missing permissions: %#v", body)
	}
	perms, ok := raw.(map[string]any)
	if !ok {
		t.Fatalf("permissions = %#v, want object", raw)
	}
	if len(perms) != 2 {
		t.Fatalf("permissions keys = %#v, want exactly sync.read and sync.retry", perms)
	}
	if perms["sync.read"] != wantRead || perms["sync.retry"] != wantRetry {
		t.Fatalf("permissions = %#v, want sync.read=%v sync.retry=%v", perms, wantRead, wantRetry)
	}
}

func requireNoSyncPermissions(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if _, ok := body["permissions"]; ok {
		t.Fatalf("response must not include permissions: %s", rec.Body.String())
	}
}

func TestEffectiveScopePermissionMatchesAuthorizeScope(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()

	dualAdmin := testUUID(t, 300)
	h.dir.AddPlatformAdmin(dualAdmin)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: dualAdmin, Role: "admin"})
	h.dir.AddWorkspaceMember(h.wsA1, dualAdmin, "owner")
	h.dir.AddWorkspaceMember(h.wsA2, dualAdmin, "admin")
	h.dir.AddProjectMember(h.projA, dualAdmin)
	h.dir.AddProjectMember(h.projA2, dualAdmin)
	dualResolved, resolveErr := h.dir.ResolveIdentity(ctx, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dualAdmin}, h.tenantA)
	if resolveErr != nil || dualResolved.PlatformAdmin || dualResolved.TenantID != h.tenantA || dualResolved.ActorType != authz.ActorUser {
		t.Fatalf("dual role resolved identity = %+v, %+v; want tenant-scoped user identity", dualResolved, resolveErr)
	}

	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	tenantA := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	tenantB := Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	tenantS := Scope{Kind: ScopeKindTenant, TenantID: h.tenantS}

	identities := []struct {
		name string
		id   Identity
	}{
		{"admin", permissionsTestHumanIdentity(h.tenantA, h.adminA)},
		{"member", permissionsTestHumanIdentity(h.tenantA, h.memberA)},
		{"lead", permissionsTestHumanIdentity(h.tenantA, h.leadA)},
		{"guest", permissionsTestHumanIdentity(h.tenantA, h.guestA)},
		{"restricted guest", permissionsTestHumanIdentity(h.tenantA, h.restrictedGuestA)},
		{"non member", permissionsTestHumanIdentity(h.tenantA, h.nonMemberA)},
		{"suspended member", permissionsTestHumanIdentity(h.tenantS, h.suspUser)},
		{"platform admin", Identity{TenantID: "", UserID: h.platformAdmin, EffectiveUserID: h.platformAdmin, PlatformAdmin: true, ActorType: authz.ActorUser, Source: authz.SourceJWT}},
		{"dual role platform admin tenant context", dualResolved},
		{"outsider B", permissionsTestHumanIdentity(h.tenantB, h.outsiderB)},
		{"agent A", permissionsTestAgentIdentity(h, h.memberA, h.agentA, h.taskA)},
		{"agent tenant", permissionsTestAgentIdentity(h, h.adminA, h.agentTenant, h.taskTenant)},
		{"agent inactive", permissionsTestAgentIdentity(h, h.memberA, h.agentInactive, h.taskInactive)},
		{"agent guest", permissionsTestAgentIdentity(h, h.guestA, h.agentGuest, h.taskGuest)},
	}
	scopes := []struct {
		name  string
		scope Scope
	}{
		{"tenant A", tenantA},
		{"tenant B", tenantB},
		{"tenant suspended", tenantS},
		{"ws A1", wsA1},
		{"ws A2", wsA2},
		{"proj A", projA},
		{"proj A2", projA2},
		{"proj private", projPriv},
		{"proj B", projB},
	}
	perms := []Permission{PermSyncRead, PermSyncRetry, PermIterationRead, PermIterationCreate, PermGateVote, PermAuditRead}

	checkParity := func(phase string) {
		t.Helper()
		for _, idc := range identities {
			for _, sc := range scopes {
				for _, perm := range perms {
					_, authErr := a.AuthorizeScope(ctx, idc.id, perm, sc.scope)
					wantAllowed := authErr == nil
					h.audit.Reset()
					got, effErr := a.EffectiveScopePermission(ctx, idc.id, perm, sc.scope)
					if effErr != nil {
						t.Fatalf("%s %s %s %s: EffectiveScopePermission error %+v", phase, idc.name, sc.name, perm, effErr)
					}
					if got != wantAllowed {
						t.Errorf("%s %s %s %s: EffectiveScopePermission=%v, AuthorizeScope allowed=%v (err=%+v)",
							phase, idc.name, sc.name, perm, got, wantAllowed, authErr)
					}
					if records := h.audit.Records(); len(records) != 0 {
						t.Fatalf("%s %s %s %s: EffectiveScopePermission wrote audit records: %+v",
							phase, idc.name, sc.name, perm, records)
					}
				}
			}
		}
	}

	checkParity("defaults")

	h.policies.Add(Policy{ID: testUUID(t, 2101), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2102), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2103), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2104), TenantID: h.tenantA, Scope: wsA1, Action: PermSyncRetry, SubjectKind: SubjectRole, SubjectID: "member", Effect: EffectDeny})
	h.policies.Add(Policy{ID: testUUID(t, 2105), TenantID: h.tenantA, Scope: tenantA, Action: PermSyncRead, SubjectKind: SubjectRole, SubjectID: "guest", Effect: EffectDeny})
	h.policies.Add(Policy{ID: testUUID(t, 2106), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectWorkspace, SubjectID: h.wsA1, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2107), TenantID: h.tenantA, Scope: projA, Action: PermIterationCreate, SubjectKind: SubjectRole, SubjectID: "agent", Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2108), TenantID: h.tenantA, Scope: projA, Action: PermAuditRead, SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny})
	checkParity("policies")
}

func TestEffectiveSyncPermissionsMatrix(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()

	dualAdmin := testUUID(t, 301)
	h.dir.AddPlatformAdmin(dualAdmin)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: dualAdmin, Role: "admin"})
	h.dir.AddWorkspaceMember(h.wsA1, dualAdmin, "owner")
	h.dir.AddWorkspaceMember(h.wsA2, dualAdmin, "admin")
	h.dir.AddProjectMember(h.projA, dualAdmin)
	h.dir.AddProjectMember(h.projA2, dualAdmin)
	dualResolved, resolveErr := h.dir.ResolveIdentity(ctx, middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: dualAdmin}, h.tenantA)
	if resolveErr != nil || dualResolved.PlatformAdmin || dualResolved.TenantID != h.tenantA {
		t.Fatalf("dual role resolved identity = %+v, %+v", dualResolved, resolveErr)
	}

	member := permissionsTestHumanIdentity(h.tenantA, h.memberA)
	admin := permissionsTestHumanIdentity(h.tenantA, h.adminA)
	lead := permissionsTestHumanIdentity(h.tenantA, h.leadA)
	guest := permissionsTestHumanIdentity(h.tenantA, h.guestA)
	restrictedGuest := permissionsTestHumanIdentity(h.tenantA, h.restrictedGuestA)
	nonMember := permissionsTestHumanIdentity(h.tenantA, h.nonMemberA)
	suspended := permissionsTestHumanIdentity(h.tenantS, h.suspUser)
	outsiderB := permissionsTestHumanIdentity(h.tenantB, h.outsiderB)
	platformAdmin := Identity{TenantID: "", UserID: h.platformAdmin, EffectiveUserID: h.platformAdmin, PlatformAdmin: true, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	agent := permissionsTestAgentIdentity(h, h.memberA, h.agentA, h.taskA)
	agentTenant := permissionsTestAgentIdentity(h, h.adminA, h.agentTenant, h.taskTenant)
	agentInactive := permissionsTestAgentIdentity(h, h.memberA, h.agentInactive, h.taskInactive)
	agentGuest := permissionsTestAgentIdentity(h, h.guestA, h.agentGuest, h.taskGuest)

	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	tenantA := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	tenantB := Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}
	tenantS := Scope{Kind: ScopeKindTenant, TenantID: h.tenantS}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}

	check := func(label string, id Identity, scope Scope, wantRead, wantRetry bool) {
		t.Helper()
		got, err := a.EffectiveSyncPermissions(ctx, id, scope)
		if err != nil {
			t.Fatalf("%s: EffectiveSyncPermissions error %+v", label, err)
		}
		if got.Read != wantRead || got.Retry != wantRetry {
			t.Errorf("%s: got %+v, want read=%v retry=%v", label, got, wantRead, wantRetry)
		}
	}

	// Role defaults: members read only; scope admins read and retry; guests,
	// non-members, suspended tenants, and platform admins have neither.
	check("member project", member, projA, true, false)
	check("member workspace", member, wsA1, true, false)
	check("member other workspace", member, wsA2, true, false)
	check("member tenant", member, tenantA, true, false)
	check("project lead project", lead, projA, true, true)
	check("project lead workspace", lead, wsA1, true, false)
	check("tenant admin project", admin, projA, true, true)
	check("tenant admin tenant", admin, tenantA, true, true)
	check("workspace owner other workspace", admin, wsA2, true, true)
	check("tenant owner project", outsiderB, projB, true, true)
	check("guest project", guest, projA, false, false)
	check("restricted guest project", restrictedGuest, projA, false, false)
	check("restricted guest tenant", restrictedGuest, tenantA, false, false)
	check("non member project", nonMember, projA, false, false)
	check("suspended member tenant", suspended, tenantS, false, false)
	check("platform admin project", platformAdmin, projA, false, false)
	check("platform admin audit read", platformAdmin, projA, false, false)
	check("dual role tenant admin project", dualResolved, projA, true, true)
	check("dual role tenant admin tenant", dualResolved, tenantA, true, true)
	check("dual role tenant admin other workspace", dualResolved, wsA2, true, true)
	check("dual role tenant admin other tenant project", dualResolved, projB, false, false)
	check("dual role tenant admin other tenant", dualResolved, tenantB, false, false)

	// Cross-scope and cross-tenant decisions stay false without errors.
	check("member private project", member, projPriv, false, false)
	check("member other tenant", member, tenantB, false, false)
	check("member other tenant project", member, projB, false, false)
	check("outsider tenant A", outsiderB, projA, false, false)

	// Agents receive no defaults even when the effective user is allowed.
	check("agent defaults", agent, projA, false, false)
	check("inactive agent", agentInactive, projA, false, false)
	check("agent tenant defaults", agentTenant, projA, false, false)
	check("agent guest defaults", agentGuest, projA, false, false)

	// Tenant mode disabled closes the domain.
	disabled := &Authorizer{Directory: h.dir, Policies: h.policies, Audit: h.audit, TenantModeOn: false}
	if got, err := disabled.EffectiveSyncPermissions(ctx, member, projA); err != nil || got.Read || got.Retry {
		t.Errorf("tenant mode disabled = (%+v, %+v), want false/false without error", got, err)
	}

	// Explicit user allow grants sync.retry for exactly the covered scope.
	h.policies.Add(Policy{ID: testUUID(t, 2201), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	check("member explicit retry project", member, projA, true, true)
	check("member explicit retry workspace", member, wsA1, true, false)
	check("member explicit retry other project", member, projA2, true, false)

	// Deny wins over the explicit allow; restoring the allow restores retry.
	h.policies.Add(Policy{ID: testUUID(t, 2202), TenantID: h.tenantA, Scope: wsA1, Action: PermSyncRetry, SubjectKind: SubjectRole, SubjectID: "member", Effect: EffectDeny})
	check("member denied retry project", member, projA, true, false)
	check("member denied retry workspace", member, wsA1, true, false)
	h.policies.ReplaceTenant(h.tenantA, []Policy{
		{ID: testUUID(t, 2211), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	check("member restored retry project", member, projA, true, true)
	check("member restored retry other project", member, projA2, true, false)

	// A deny on sync.read also masks retry because read visibility is required.
	h.policies.ReplaceTenant(h.tenantA, []Policy{
		{ID: testUUID(t, 2212), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
		{ID: testUUID(t, 2213), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
	})
	check("member denied read masks retry", member, projA, false, false)

	// Guest grants follow the same deny-wins/default rules; retry without read
	// stays masked until read is also granted.
	h.policies.ReplaceTenant(h.tenantA, []Policy{
		{ID: testUUID(t, 2214), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectAllow},
	})
	check("guest retry without read", guest, projA, false, false)
	h.policies.ReplaceTenant(h.tenantA, []Policy{
		{ID: testUUID(t, 2215), TenantID: h.tenantA, Scope: wsA1, Action: PermSyncRead, SubjectKind: SubjectWorkspace, SubjectID: h.wsA1, Effect: EffectAllow},
		{ID: testUUID(t, 2216), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectAllow},
	})
	check("guest workspace read project retry", guest, projA, true, true)
	check("guest workspace read workspace", guest, wsA1, true, false)
	check("guest tenant scope", guest, tenantA, false, false)

	// Agents need both an explicit agent grant and an effective-user decision.
	h.policies.Replace(nil)
	h.policies.Add(Policy{ID: testUUID(t, 2221), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	check("agent read grant only", agent, projA, true, false)
	h.policies.Add(Policy{ID: testUUID(t, 2222), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	check("agent retry grant without effective user retry", agent, projA, true, false)
	h.policies.Add(Policy{ID: testUUID(t, 2223), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	check("agent retry grant with effective user retry", agent, projA, true, true)
	h.policies.Add(Policy{ID: testUUID(t, 2224), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	check("agent deny wins", agent, projA, true, false)

	// Role `agent` grants satisfy the agent-grant half for any agent.
	h.policies.Replace(nil)
	h.policies.Add(Policy{ID: testUUID(t, 2225), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectRole, SubjectID: "agent", Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2226), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectRole, SubjectID: "agent", Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2227), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2228), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	check("agent role grants with effective user allows", agent, projA, true, true)

	// Inactive agents and guests acting as the effective user stay denied.
	h.policies.Add(Policy{ID: testUUID(t, 2229), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectAgent, SubjectID: h.agentInactive, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2230), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectAgent, SubjectID: h.agentInactive, Effect: EffectAllow})
	check("inactive agent with grants", agentInactive, projA, false, false)

	h.policies.Replace(nil)
	h.policies.Add(Policy{ID: testUUID(t, 2231), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectAgent, SubjectID: h.agentGuest, Effect: EffectAllow})
	h.policies.Add(Policy{ID: testUUID(t, 2232), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectAgent, SubjectID: h.agentGuest, Effect: EffectAllow})
	check("guest agent agent grants only", agentGuest, projA, false, false)
	h.policies.Add(Policy{ID: testUUID(t, 2233), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectAllow})
	check("guest agent with user read only", agentGuest, projA, true, false)
	h.policies.Add(Policy{ID: testUUID(t, 2234), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectAllow})
	check("guest agent with user read and retry", agentGuest, projA, true, true)

	// Unknown permissions and invalid scopes deny without touching the store.
	if got, err := a.EffectiveScopePermission(ctx, member, Permission("bogus.permission"), projA); err != nil || got {
		t.Errorf("unknown permission = (%v, %+v), want false without error", got, err)
	}
	invalidScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	if got, err := a.EffectiveScopePermission(ctx, member, PermSyncRead, invalidScope); err != nil || got {
		t.Errorf("invalid scope = (%v, %+v), want false without error", got, err)
	}

	// Policy store failures fail closed with an internal error and no audit.
	h.audit.Reset()
	failing := &Authorizer{Directory: h.dir, Policies: failingPolicyStore{}, Audit: h.audit, TenantModeOn: true}
	if got, err := failing.EffectiveSyncPermissions(ctx, member, projA); err == nil || err.Status != http.StatusInternalServerError || err.Code != CodeInternal {
		t.Errorf("policy store failure = (%+v, %+v), want 500 INTERNAL", got, err)
	}
	if records := h.audit.Records(); len(records) != 0 {
		t.Errorf("policy store failure wrote audit records: %+v", records)
	}
}

// failAfterPolicyStore delegates to an inner store for the first failAfter
// ListByTenant calls and then fails, simulating an unavailable policy store
// after the guard has already authorized the request.
type failAfterPolicyStore struct {
	inner     PolicyStore
	calls     atomic.Int32
	failAfter int32
}

func (s *failAfterPolicyStore) ListByTenant(ctx context.Context, tenantID string) ([]Policy, error) {
	if s.calls.Add(1) > s.failAfter {
		return nil, errors.New("policy store unavailable")
	}
	return s.inner.ListByTenant(ctx, tenantID)
}

// denyAfterPolicyStore returns the inner store's policies on the first
// ListByTenant call and adds a project-scoped sync.read deny on every later
// call. It simulates a normal permission revocation between the route guard
// and the handler's pre-list re-check without any policy store error.
type denyAfterPolicyStore struct {
	inner PolicyStore
	calls atomic.Int32
	deny  Policy
}

func (s *denyAfterPolicyStore) ListByTenant(ctx context.Context, tenantID string) ([]Policy, error) {
	policies, err := s.inner.ListByTenant(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	if s.calls.Add(1) > 1 {
		policies = append(policies, s.deny)
	}
	return policies, nil
}

// hideAfterDirectory delegates the first LoadAccess call to the inner
// directory and reports the scope as not found afterwards, simulating a
// project becoming private or losing visibility mid-request.
type hideAfterDirectory struct {
	inner Directory
	calls atomic.Int32
}

func (d *hideAfterDirectory) ResolveIdentity(ctx context.Context, p middleware.Principal, tenantHint string) (Identity, *Error) {
	return d.inner.ResolveIdentity(ctx, p, tenantHint)
}

func (d *hideAfterDirectory) LoadAccess(ctx context.Context, id Identity, scope Scope) (Access, *Error) {
	if d.calls.Add(1) > 1 {
		return Access{}, ErrNotFound()
	}
	return d.inner.LoadAccess(ctx, id, scope)
}

func TestSyncHTTPPermissionsRecheckRevocation(t *testing.T) {
	h, _, _ := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Revoked Sprint", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-perm-revoke-iter", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	store := &denyAfterPolicyStore{
		inner: h.policies,
		deny: Policy{
			ID: testUUID(t, 2401), TenantID: h.tenantA, Scope: projA,
			Action: PermSyncRead, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny,
		},
	}
	h.rt.Authorizer().Policies = store
	h.audit.Reset()

	// The route guard sees the original policies and allows the request; the
	// handler's pre-list re-check sees the normal sync.read deny and must
	// reject with the original error and one denial audit instead of returning
	// items with permissions.sync.read=false.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("error response is not JSON: %v body=%s", err, rec.Body.String())
	}
	if _, ok := errBody["items"]; ok {
		t.Fatalf("denied GET /sync must not return items: %s", rec.Body.String())
	}
	if store.calls.Load() < 2 {
		t.Fatalf("policy store calls = %d, want guard plus pre-list re-check", store.calls.Load())
	}
	records := h.audit.Records()
	if len(records) != 1 {
		t.Fatalf("re-check denial audit records = %d, want 1: %+v", len(records), records)
	}
	last := records[0]
	if last.Result != "denied" || last.Action != string(PermSyncRead) || last.ReasonCode != CodeDenied {
		t.Errorf("re-check denial audit = %+v", last)
	}
}

func TestSyncHTTPPermissionsRecheckVisibility(t *testing.T) {
	h, _, _ := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Hidden Sprint", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-perm-hidden-iter", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	directory := &hideAfterDirectory{inner: h.dir}
	h.rt.Authorizer().Directory = directory
	h.audit.Reset()

	// The route guard still sees the project; the handler's pre-list re-check
	// sees it as hidden/private and must return 404 with one denial audit
	// instead of returning items and permissions.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	requireNoSyncPermissions(t, rec)
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("error response is not JSON: %v body=%s", err, rec.Body.String())
	}
	if _, ok := errBody["items"]; ok {
		t.Fatalf("hidden GET /sync must not return items: %s", rec.Body.String())
	}
	if directory.calls.Load() < 2 {
		t.Fatalf("directory LoadAccess calls = %d, want guard plus pre-list re-check", directory.calls.Load())
	}
	records := h.audit.Records()
	if len(records) != 1 {
		t.Fatalf("re-check hiding audit records = %d, want 1: %+v", len(records), records)
	}
	last := records[0]
	if last.Result != "denied" || last.Action != string(PermSyncRead) || last.ReasonCode != CodeNotFound {
		t.Errorf("re-check hiding audit = %+v", last)
	}
}

func TestSyncHTTPPermissionsMetadataMemory(t *testing.T) {
	h, _, _ := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)

	// Create a demand-side master so GET /sync returns a real record.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Permissions Sprint", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-perm-iter", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	eventID := iterData["sync_event_id"].(string)

	// Successful GET /sync returns metadata for the exact scope without
	// writing audit records and keeps the existing list shape.
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	if len(body) != 4 {
		t.Fatalf("GET /sync response keys = %#v, want items/next_cursor/trace_id/permissions", body)
	}
	requireSyncPermissions(t, body, true, false)
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("sync items = %d, want 1", len(items))
	}
	item := items[0].(map[string]any)
	if item["event_id"] != eventID || item["rev"] != float64(1) || item["status"] != SyncStatusPending || item["attempt"] != float64(0) {
		t.Fatalf("sync item = %#v", item)
	}
	for _, key := range []string{"event_id", "rev", "object_type", "object_id", "event_type", "source_version", "status", "attempt", "last_error", "updated_at"} {
		if _, ok := item[key]; !ok {
			t.Fatalf("sync item missing %q: %#v", key, item)
		}
	}
	if records := h.audit.Records(); len(records) != 0 {
		t.Fatalf("successful GET /sync metadata evaluation wrote audit records: %+v", records)
	}

	// Scope admins get retry; other scopes keep their own decisions.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.adminA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, true)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.leadA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, true)
	projA2Query := h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2})
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projA2Query, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	requireSyncPermissions(t, body, true, false)
	if len(body["items"].([]any)) != 0 {
		t.Fatalf("projA2 items = %#v, want empty", body["items"])
	}
	wsA1Query := h.scopeQuery(Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1})
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+wsA1Query, humanP(h.memberA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, false)

	// Existing execution projections stay unchanged and never carry
	// permissions metadata.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	projBody := decodeSuccess(t, rec, http.StatusOK)
	if len(projBody) != 3 {
		t.Fatalf("execution list response keys = %#v, want items/next_cursor/trace_id", projBody)
	}

	// Denied, hidden, cross-scope, and cross-tenant requests return the
	// existing errors with no permissions object.
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.Action != string(PermSyncRead) || last.ReasonCode != CodeDenied {
		t.Errorf("guest GET /sync audit = %+v", last)
	}

	for _, tc := range []struct {
		name   string
		path   string
		status int
		code   string
	}{
		{"cross-tenant project", h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}), http.StatusNotFound, CodeNotFound},
		{"cross-tenant workspace", h.scopeQuery(Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsB1}), http.StatusNotFound, CodeNotFound},
		{"private project", h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}), http.StatusNotFound, CodeNotFound},
	} {
		rec = h.do(http.MethodGet, APIPrefix+"/sync?"+tc.path, humanP(h.memberA), "", nil)
		assertError(t, rec, tc.status, tc.code)
		requireNoSyncPermissions(t, rec)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	requireNoSyncPermissions(t, rec)

	// Retry is denied before the grant and audited unchanged.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA), peopleJSON(t, map[string]any{"reason": "Retry before grant"}), writeHeaders("sync-perm-retry-denied", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&object_id="+iterData["id"].(string), humanP(h.memberA), "", nil)
	item = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)[0].(map[string]any)
	if item["rev"] != float64(1) || item["attempt"] != float64(0) {
		t.Fatalf("denied retry changed sync record: %#v", item)
	}

	createPolicy := func(idem string, body map[string]any) (string, int64) {
		t.Helper()
		policyRec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, body), writeHeaders(idem, ""))
		data := decodeSuccess(t, policyRec, http.StatusCreated)["data"].(map[string]any)
		return data["id"].(string), int64(data["rev"].(float64))
	}
	deletePolicy := func(id, idem string, rev int64) {
		t.Helper()
		policyRec := h.do(http.MethodDelete, APIPrefix+"/policies/"+id, humanP(h.adminA), "", writeHeaders(idem, strconv.FormatInt(rev, 10)))
		decodeSuccess(t, policyRec, http.StatusOK)
	}
	syncState := func(principal *middleware.Principal) (map[string]any, map[string]any) {
		t.Helper()
		listRec := h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, principal, "", nil)
		listBody := decodeSuccess(t, listRec, http.StatusOK)
		rawItems := listBody["items"].([]any)
		if len(rawItems) != 1 {
			t.Fatalf("sync items = %#v, want 1", rawItems)
		}
		return listBody, rawItems[0].(map[string]any)
	}

	// Grant retry through the policy API: metadata and enforcement agree.
	allowRetryID, allowRetryRev := createPolicy("sync-perm-policy-allow-retry", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	})
	if allowRetryID == "" || allowRetryRev != 1 {
		t.Fatalf("created allow policy = (%q, %d)", allowRetryID, allowRetryRev)
	}
	listBody, item := syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)

	retryRec := h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA), peopleJSON(t, map[string]any{"reason": "Retry after grant"}), writeHeaders("sync-perm-retry-allow", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	retryBody := decodeSuccess(t, retryRec, http.StatusAccepted)
	if len(retryBody) != 3 {
		t.Fatalf("retry response keys = %#v, want data/allowed_actions/trace_id", retryBody)
	}
	retryData := retryBody["data"].(map[string]any)
	if retryData["event_id"] != eventID || retryData["original_event_id"] != eventID || retryData["attempt"] != float64(1) || retryData["status"] != SyncStatusPending {
		t.Fatalf("retry response data = %#v", retryData)
	}
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	if item["rev"] != float64(2) || item["attempt"] != float64(1) {
		t.Fatalf("sync record after allowed retry = %#v", item)
	}
	// The project policy does not leak into sibling scopes.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projA2Query, humanP(h.memberA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, false)

	// A role deny wins over the explicit allow for both metadata and retry.
	denyRetryID, denyRetryRev := createPolicy("sync-perm-policy-deny-retry", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "role", "subject_id": "member", "effect": "deny",
	})
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, false)
	h.audit.Reset()
	retryRec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA), peopleJSON(t, map[string]any{"reason": "Retry while denied"}), writeHeaders("sync-perm-retry-denied-role", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	assertError(t, retryRec, http.StatusForbidden, CodeDenied)
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.Action != string(PermSyncRetry) || last.ReasonCode != CodeDenied {
		t.Errorf("denied retry audit = %+v", last)
	}
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, false)
	if item["rev"] != float64(2) || item["attempt"] != float64(1) {
		t.Fatalf("denied retry changed sync record: %#v", item)
	}

	// Deleting the deny restores the explicit allow decision and retry.
	deletePolicy(denyRetryID, "sync-perm-policy-delete-deny-retry", denyRetryRev)
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	retryRec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA), peopleJSON(t, map[string]any{"reason": "Retry after restore"}), writeHeaders("sync-perm-retry-restored", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	retryData = decodeSuccess(t, retryRec, http.StatusAccepted)["data"].(map[string]any)
	if retryData["attempt"] != float64(2) {
		t.Fatalf("restored retry attempt = %#v", retryData)
	}

	// Denying sync.read blocks the list endpoint itself with no metadata;
	// deleting the deny restores read and retry metadata.
	denyReadID, denyReadRev := createPolicy("sync-perm-policy-deny-read", map[string]any{
		"scope": projA, "action": "sync.read", "subject_kind": "user", "subject_id": h.memberA, "effect": "deny",
	})
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	deletePolicy(denyReadID, "sync-perm-policy-delete-deny-read", denyReadRev)
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	if item["attempt"] != float64(2) || item["rev"] != float64(3) {
		t.Fatalf("sync record after read restore = %#v", item)
	}

	// Agent metadata and enforcement require both an explicit agent grant and
	// the effective user's decision.
	h.policies.Replace(nil)
	agentP := taskP(h.agentA, h.taskA, h.memberA)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, agentP, "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)

	h.policies.Add(Policy{ID: testUUID(t, 2301), TenantID: h.tenantA, Scope: projA, Action: PermSyncRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, false)
	h.policies.Add(Policy{ID: testUUID(t, 2302), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, false)
	h.policies.Add(Policy{ID: testUUID(t, 2303), TenantID: h.tenantA, Scope: projA, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, true)

	agentRetry := h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", agentP, peopleJSON(t, map[string]any{"reason": "Agent retry"}), writeHeaders("sync-perm-agent-retry", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	agentRetryData := decodeSuccess(t, agentRetry, http.StatusAccepted)["data"].(map[string]any)
	if agentRetryData["attempt"] != float64(3) {
		t.Fatalf("agent retry response = %#v", agentRetryData)
	}

	// The agent's delegation scope covers only projA; other scopes deny
	// without metadata.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+wsA1Query, agentP, "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)

	// A failing policy store after the guard passes fails closed instead of
	// returning a misleading permissions object.
	fresh, _, _ := newSyncMemoryHarness(t)
	freshProj := fresh.projAScope()
	rec = fresh.do(http.MethodPost, APIPrefix+"/iterations", humanP(fresh.adminA), peopleJSON(t, map[string]any{
		"scope": freshProj, "name": "Failure Sprint", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-perm-fail-iter", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	fresh.rt.Authorizer().Policies = &failAfterPolicyStore{inner: fresh.policies, failAfter: 1}
	rec = fresh.do(http.MethodGet, APIPrefix+"/sync?"+fresh.scopeQuery(freshProj), humanP(fresh.memberA), "", nil)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	requireNoSyncPermissions(t, rec)
}

func TestSyncHTTPPermissionsRetryMetadataFailure(t *testing.T) {
	h, _, _ := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Retry Metadata Failure Sprint", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-perm-retry-fail-iter", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	// sync.read succeeds for both the route guard and pre-list re-check; the
	// read-only sync.retry metadata evaluation then hits a policy store error
	// and must fail closed without items, permissions, or audit records.
	store := &failAfterPolicyStore{inner: h.policies, failAfter: 2}
	h.rt.Authorizer().Policies = store
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	requireNoSyncPermissions(t, rec)
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
		t.Fatalf("error response is not JSON: %v body=%s", err, rec.Body.String())
	}
	if _, ok := errBody["items"]; ok {
		t.Fatalf("failed GET /sync must not return items: %s", rec.Body.String())
	}
	if store.calls.Load() < 3 {
		t.Fatalf("policy store calls = %d, want guard, re-check, and retry metadata", store.calls.Load())
	}
	if records := h.audit.Records(); len(records) != 0 {
		t.Fatalf("read-only metadata failure wrote audit records: %+v", records)
	}
}
