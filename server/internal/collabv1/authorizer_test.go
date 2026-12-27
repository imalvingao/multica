package collabv1

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/authz"
)

type failingPolicyStore struct{}

func (failingPolicyStore) ListByTenant(context.Context, string) ([]Policy, error) {
	return nil, errors.New("policy store unavailable")
}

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
	h.audit.Reset()
	if _, err := a.AuthorizeObject(ctx, agent, PermRequirementRead, wsA1, &ResourceMeta{ID: testUUID(t, 803), Kind: "requirement", Scope: wsA1, Rev: 1}); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("project agent workspace object = %+v, want 404 NOT_FOUND", err)
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeNotFound || last.Action != string(PermRequirementRead) {
		t.Errorf("project agent workspace object audit = %+v", last)
	}
}

func TestAuthorizerVisibilityOrderingAndPolicyFailure(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	tenantB := Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}
	guest := Identity{TenantID: h.tenantA, UserID: h.guestA, EffectiveUserID: h.guestA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	member := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	agent := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, AgentID: h.agentA, TaskID: h.taskA, ActorType: authz.ActorAgent, Source: authz.SourceTaskToken}
	resReq := &ResourceMeta{ID: h.reqA, Kind: "requirement", Scope: projA, Rev: 3}
	resGate := &ResourceMeta{ID: h.gateA, Kind: "gate", Scope: projA, State: "pending", Rev: 5}

	// No read permission hides the object with 404 even when the requested
	// scope does not cover it; scope mismatch must not override visibility.
	h.policies.Add(Policy{ID: testUUID(t, 901), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermRequirementRead, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectDeny})
	h.audit.Reset()
	if _, err := a.AuthorizeObject(ctx, guest, PermRequirementUpdate, projA2, resReq); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("no-read caller with mismatched scope = %+v, want 404 NOT_FOUND", err)
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeNotFound || last.Action != string(PermRequirementUpdate) {
		t.Errorf("no-read denial audit = %+v", last)
	}
	h.policies.Replace(nil)

	// A caller with read access but no human-only action permission gets 403.
	h.policies.Add(Policy{ID: testUUID(t, 902), TenantID: h.tenantA, Scope: projA, Action: PermGateVote, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	h.audit.Reset()
	if _, err := a.AuthorizeObject(ctx, agent, PermGateVote, projA, resGate); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("agent without gate.read = %+v, want 404 NOT_FOUND", err)
	}
	last = lastAudit(t, h.audit)
	if last.ReasonCode != CodeNotFound || last.Action != string(PermGateVote) {
		t.Errorf("agent no-read audit = %+v", last)
	}
	h.policies.Add(Policy{ID: testUUID(t, 903), TenantID: h.tenantA, Scope: projA, Action: PermGateRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	if _, err := a.AuthorizeObject(ctx, agent, PermGateVote, projA, resGate); err == nil || err.Status != 403 || err.Code != CodeHumanRequired {
		t.Errorf("agent with gate.read voting = %+v, want 403 HUMAN_REQUIRED", err)
	}
	h.policies.Replace(nil)

	// Hidden-but-existing objects return 404; nonexistent IDs do not reach the
	// authorizer and are audited by the HTTP guard instead.
	h.policies.Add(Policy{ID: testUUID(t, 904), TenantID: h.tenantA, Scope: projA, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectDeny})
	_, hiddenErr := a.AuthorizeObject(ctx, agent, PermRequirementRead, projA, resReq)
	h.audit.Reset()
	a.AuditLoaderMiss(ctx, agent, PermRequirementRead, testUUID(t, 905))
	last = lastAudit(t, h.audit)
	if hiddenErr == nil || hiddenErr.Status != 404 || hiddenErr.Code != CodeNotFound {
		t.Fatalf("hidden id = %+v, want 404 NOT_FOUND", hiddenErr)
	}
	if last.Result != "denied" || last.ReasonCode != CodeNotFound || last.TargetID != "" || last.TenantID != h.tenantA || last.Metadata["scope_kind"] != "tenant" {
		t.Errorf("loader miss audit = %+v", last)
	}
	h.policies.Replace(nil)

	// Cross-tenant requested scope is denied with 404 and a desensitized audit
	// record belonging to the caller tenant.
	h.audit.Reset()
	if _, err := a.AuthorizeObject(ctx, member, PermRequirementRead, tenantB, resReq); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("cross-tenant requested scope = %+v, want 404 NOT_FOUND", err)
	}
	last = lastAudit(t, h.audit)
	if last.TenantID != h.tenantA || last.Metadata["cross_tenant"] != true || last.ReasonCode != CodeNotFound {
		t.Errorf("cross-tenant audit = %+v", last)
	}
	for k, v := range last.Metadata {
		if strings.Contains(fmt.Sprint(v), h.tenantB) {
			t.Errorf("cross-tenant audit metadata %q leaks foreign tenant: %v", k, v)
		}
	}

	// Policy store failures stop authorization with 500 and never fall back to
	// role defaults.
	h.audit.Reset()
	a.Policies = failingPolicyStore{}
	if _, err := a.AuthorizeScope(ctx, member, PermRequirementRead, projA); err == nil || err.Status != 500 || err.Code != CodeInternal {
		t.Errorf("scope authorization with failing policy store = %+v, want 500 INTERNAL", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInternal || last.Action != string(PermRequirementRead) {
		t.Errorf("policy failure scope audit = %+v", last)
	}
	h.audit.Reset()
	if _, err := a.AuthorizeObject(ctx, member, PermRequirementRead, projA, resReq); err == nil || err.Status != 500 || err.Code != CodeInternal {
		t.Errorf("object authorization with failing policy store = %+v, want 500 INTERNAL", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInternal {
		t.Errorf("policy failure object audit = %+v", last)
	}
}

func TestAuthorizerIterationReopen(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	projA := h.projAScope()
	member := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	admin := Identity{TenantID: h.tenantA, UserID: h.adminA, EffectiveUserID: h.adminA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	completed := &ResourceMeta{ID: testUUID(t, 910), Kind: "iteration", Scope: projA, State: IterationStatusCompleted, Rev: 4}
	cancelled := &ResourceMeta{ID: testUUID(t, 911), Kind: "iteration", Scope: projA, State: IterationStatusCancelled, Rev: 2}
	active := &ResourceMeta{ID: testUUID(t, 912), Kind: "iteration", Scope: projA, State: IterationStatusInProgress, Rev: 3}

	if got := IterationTransitionPermission(completed, IterationStatusInProgress); got != PermIterationReopen {
		t.Errorf("completed -> in_progress permission = %s, want iteration.reopen", got)
	}
	if got := IterationTransitionPermission(cancelled, IterationStatusPlan); got != PermIterationReopen {
		t.Errorf("cancelled -> plan permission = %s, want iteration.reopen", got)
	}
	if got := IterationTransitionPermission(active, IterationStatusCompleted); got != PermIterationUpdate {
		t.Errorf("in_progress -> completed permission = %s, want iteration.update", got)
	}
	if got := IterationTransitionPermission(completed, IterationStatusCompleted); got != PermIterationUpdate {
		t.Errorf("completed -> completed permission = %s, want iteration.update", got)
	}
	if got := IterationTransitionPermission(completed, ""); got != PermIterationUpdate {
		t.Errorf("completed -> missing to permission = %s, want iteration.update", got)
	}
	if got := TransitionPermissionFor(&ResourceMeta{Kind: "release", State: ReleaseStatusClosed}, ReleaseStatusPlan); got != PermReleaseUpdate {
		t.Errorf("release terminal exit permission = %s, want release.update", got)
	}
	if got := TransitionPermissionFor(completed, IterationStatusInProgress); got != PermIterationReopen {
		t.Errorf("TransitionPermissionFor iteration = %s, want iteration.reopen", got)
	}

	// Member defaults include iteration.update but not iteration.reopen, so a
	// terminal state cannot be reopened with update alone.
	h.audit.Reset()
	if _, err := a.AuthorizeIterationTransition(ctx, member, projA, completed, IterationStatusInProgress); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("reopen with update only = %+v, want 403 DENIED", err)
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeDenied || last.Action != string(PermIterationReopen) {
		t.Errorf("reopen denial audit = %+v", last)
	}
	// Non-terminal transition still uses iteration.update.
	if _, err := a.AuthorizeIterationTransition(ctx, member, projA, active, IterationStatusCompleted); err != nil {
		t.Errorf("member non-terminal transition denied: %v", err)
	}

	// Explicit iteration.reopen grant allows reopening and leaves an
	// authorization audit (phase=authorized) with the state transition details;
	// the public guard separately records phase=applied after the handler succeeds.
	h.policies.Add(Policy{ID: testUUID(t, 920), TenantID: h.tenantA, Scope: projA, Action: PermIterationReopen, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.audit.Reset()
	if _, err := a.AuthorizeIterationTransition(ctx, member, projA, completed, IterationStatusInProgress); err != nil {
		t.Fatalf("explicit reopen grant denied: %v", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "success" || last.Action != string(PermIterationReopen) || last.ActorID != h.memberA {
		t.Errorf("reopen authorization audit = %+v", last)
	}
	if last.Metadata["phase"] != "authorized" || last.Metadata["from_state"] != IterationStatusCompleted || last.Metadata["to_state"] != IterationStatusInProgress {
		t.Errorf("reopen authorization metadata = %+v", last.Metadata)
	}
	if _, hasReopen := last.Metadata["reopen"]; hasReopen {
		t.Errorf("authorization audit must not claim an applied reopen: %+v", last.Metadata)
	}
	// Cancelled -> plan is also reopen-mapped and audited.
	h.audit.Reset()
	if _, err := a.AuthorizeIterationTransition(ctx, member, projA, cancelled, IterationStatusPlan); err != nil {
		t.Fatalf("cancelled reopen denied: %v", err)
	}
	last = lastAudit(t, h.audit)
	if last.Metadata["phase"] != "authorized" || last.Metadata["from_state"] != IterationStatusCancelled || last.Metadata["to_state"] != IterationStatusPlan {
		t.Errorf("cancelled reopen metadata = %+v", last.Metadata)
	}

	// Explicit deny wins over both an explicit allow and admin defaults.
	h.policies.Add(Policy{ID: testUUID(t, 921), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermIterationReopen, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	h.audit.Reset()
	if _, err := a.AuthorizeIterationTransition(ctx, member, projA, completed, IterationStatusInProgress); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("deny vs allow reopen = %+v, want 403 DENIED", err)
	}
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 922), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermIterationReopen, SubjectKind: SubjectRole, SubjectID: "tenant_admin", Effect: EffectDeny},
	})
	h.audit.Reset()
	if _, err := a.AuthorizeIterationTransition(ctx, admin, projA, completed, IterationStatusInProgress); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("denied admin reopen = %+v, want 403 DENIED", err)
	}
	last = lastAudit(t, h.audit)
	if last.ReasonCode != CodeDenied || last.Action != string(PermIterationReopen) {
		t.Errorf("denied admin reopen audit = %+v", last)
	}
	h.policies.Replace(nil)
	if _, err := a.AuthorizeIterationTransition(ctx, admin, projA, completed, IterationStatusInProgress); err != nil {
		t.Errorf("admin default reopen denied: %v", err)
	}
}

func TestAuthorizerScopeChange(t *testing.T) {
	h := newHarness(t)
	a := h.rt.Authorizer()
	ctx := context.Background()
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	member := Identity{TenantID: h.tenantA, UserID: h.memberA, EffectiveUserID: h.memberA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	admin := Identity{TenantID: h.tenantA, UserID: h.adminA, EffectiveUserID: h.adminA, ActorType: authz.ActorUser, Source: authz.SourceJWT}
	iteration := &ResourceMeta{ID: testUUID(t, 930), Kind: "iteration", Scope: projA, State: IterationStatusPlan, Rev: 2}
	release := &ResourceMeta{ID: testUUID(t, 931), Kind: "release", Scope: projA, State: ReleaseStatusPlan, Rev: 2}

	if perm, ok := ScopeChangePermissionFor("iteration", ""); !ok || perm != PermIterationScopeChange {
		t.Errorf("iteration scope change key = %s, %v", perm, ok)
	}
	if perm, ok := ScopeChangePermissionFor("release", ""); !ok || perm != PermReleaseScopeChange {
		t.Errorf("release scope change key = %s, %v", perm, ok)
	}
	if _, ok := ScopeChangePermissionFor("requirement", ""); ok {
		t.Error("requirement unexpectedly supports scope change")
	}

	// New-scope validation runs after old-scope visibility/authorization, so a
	// hidden target returns 404 rather than leaking an invalid new scope.
	hiddenTarget := &ResourceMeta{ID: testUUID(t, 932), Kind: "iteration", Scope: projPriv, State: IterationStatusPlan, Rev: 2}
	if _, err := a.AuthorizeScopeChange(ctx, member, ScopeChangeRequest{Target: hiddenTarget, NewScope: Scope{Kind: "bad"}}); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("hidden target with invalid new scope = %+v, want 404 NOT_FOUND", err)
	}
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: iteration, NewScope: Scope{Kind: "bad"}}); err == nil || err.Status != 400 || err.Code != CodeInvalidField || err.Field != "scope.kind" {
		t.Errorf("invalid new scope = %+v, want 400 INVALID_FIELD field=scope.kind", err)
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInvalidField {
		t.Errorf("invalid new scope audit = %+v", last)
	}

	// iteration.update alone cannot change the scope.
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, member, ScopeChangeRequest{Target: iteration, NewScope: projA2}); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("member scope change without scope_change = %+v, want 403 DENIED", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.Action != string(PermIterationScopeChange) {
		t.Errorf("scope change denial audit = %+v", last)
	}

	// An allow on the old scope only does not authorize the new scope.
	h.policies.Add(Policy{ID: testUUID(t, 940), TenantID: h.tenantA, Scope: projA, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, member, ScopeChangeRequest{Target: iteration, NewScope: projA2}); err == nil || err.Status != 403 || err.Code != CodeDenied {
		t.Errorf("member scope change without new-scope grant = %+v, want 403 DENIED", err)
	}
	last = lastAudit(t, h.audit)
	if last.ReasonCode != CodeDenied || last.Action != string(PermIterationScopeChange) {
		t.Errorf("new scope denial audit = %+v", last)
	}

	// Allows on old and new scopes succeed and record old/new scope metadata.
	h.policies.Add(Policy{ID: testUUID(t, 941), TenantID: h.tenantA, Scope: projA2, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, member, ScopeChangeRequest{Target: iteration, NewScope: projA2}); err != nil {
		t.Fatalf("member scope change with old/new grants denied: %v", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "success" || last.Action != string(PermIterationScopeChange) || last.Metadata["phase"] != "authorized" || last.Metadata["old_scope"] != projA.ScopeKey() || last.Metadata["new_scope"] != projA2.ScopeKey() {
		t.Errorf("scope change authorization audit = %+v", last)
	}
	h.policies.Replace(nil)

	// Release scope changes use release.scope_change; admin defaults allow it.
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: release, NewScope: projA2}); err != nil {
		t.Errorf("admin release scope change denied: %v", err)
	}
	// Associated scopes must remain covered by the new scope.
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: iteration, NewScope: projA2, RelatedScopes: []Scope{projPriv}}); err == nil || err.Status != 422 || err.Code != CodeScopeMismatch {
		t.Errorf("uncovered related scope = %+v, want 422 SCOPE_MISMATCH", err)
	}
	last = lastAudit(t, h.audit)
	if last.ReasonCode != CodeScopeMismatch || last.Action != string(PermIterationScopeChange) {
		t.Errorf("related scope denial audit = %+v", last)
	}
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: iteration, NewScope: projA2, RelatedScopes: []Scope{projB}}); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("cross-tenant related scope = %+v, want 404 NOT_FOUND", err)
	}
	// A covering association is accepted.
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: iteration, NewScope: Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}, RelatedScopes: []Scope{projA2}}); err != nil {
		t.Errorf("covering related scope denied: %v", err)
	}

	// Synced records are locked after authorization passes.
	synced := *iteration
	synced.Synced = true
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: &synced, NewScope: projA2}); err == nil || err.Status != 400 || err.Code != CodeInvalidField || err.Field != "scope" {
		t.Errorf("synced scope change = %+v, want 400 INVALID_FIELD field=scope", err)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInvalidField || last.Metadata["locked"] != true || last.Metadata["synced"] != true {
		t.Errorf("synced lock audit = %+v", last)
	}

	// New scope in another tenant is hidden with 404 and audited without
	// leaking the foreign identifiers.
	h.audit.Reset()
	if _, err := a.AuthorizeScopeChange(ctx, admin, ScopeChangeRequest{Target: iteration, NewScope: projB}); err == nil || err.Status != 404 || err.Code != CodeNotFound {
		t.Errorf("cross-tenant new scope = %+v, want 404 NOT_FOUND", err)
	}
	last = lastAudit(t, h.audit)
	if last.TenantID != h.tenantA || last.Metadata["cross_tenant"] != true {
		t.Errorf("cross-tenant scope change audit = %+v", last)
	}
	for k, v := range last.Metadata {
		s := fmt.Sprint(v)
		for _, foreign := range []string{h.tenantB, h.wsB1, h.projB} {
			if strings.Contains(s, foreign) {
				t.Errorf("cross-tenant scope change metadata %q leaks foreign identifier: %v", k, v)
			}
		}
	}
}

func lastAudit(t *testing.T, sink *MemoryAuditSink) AuditRecord {
	t.Helper()
	records := sink.Records()
	if len(records) == 0 {
		t.Fatal("audit sink is empty")
	}
	return records[len(records)-1]
}
