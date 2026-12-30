package collabv1

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func TestPeopleResolverRequirementIsolation(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Isolation Org")
	f.addMember(org.ID, 1, f.admin, "tech_manager", 0, false)
	f.createBinding(f.projScope, org.ID, "tech_manager", shared.BindingModeAll)
	projPrivScope := Scope{Kind: ScopeKindProject, TenantID: f.h.tenantA, WorkspaceID: f.h.wsA1, ProjectID: f.h.projPriv}
	projBScope := Scope{Kind: ScopeKindProject, TenantID: f.h.tenantB, WorkspaceID: f.h.wsB1, ProjectID: f.h.projB}

	// Any isolation failure must happen before trusted gate configuration is
	// consulted, so an exempt config can never leak through a bad request.
	f.gate.cfg = GateConfig{Exempt: true}

	checkNoGateOrCandidates := func(t *testing.T, aerr *Error, wantStatus int, wantCode string) {
		t.Helper()
		if wantStatus != 0 {
			e := requireServiceError(t, aerr, wantStatus, wantCode)
			if e.Message == "" {
				t.Error("error message is empty")
			}
		} else if aerr == nil {
			t.Fatal("expected isolation error, got nil")
		}
		if f.gate.calls != 0 {
			t.Errorf("gate config consulted %d times during isolation failure", f.gate.calls)
		}
	}

	// Same-tenant project A request cannot resolve a project A2 requirement.
	_, aerr := f.resolveReq(f.h.reqA2, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 422, CodeScopeMismatch)

	// Parent workspace and tenant request scopes cannot substitute for the
	// requirement's own project scope; the trusted exempt config is not read.
	for _, requestScope := range []Scope{f.wsScope, f.tenantScope} {
		_, aerr = f.resolveReqAt(requestScope, f.member, f.h.reqA, "tech_manager")
		checkNoGateOrCandidates(t, aerr, 422, CodeScopeMismatch)
	}

	// Unauthorized same-tenant requirement is hidden as 404.
	_, aerr = f.resolveReqAt(f.projScope, f.member, f.h.reqPriv, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 404, CodeNotFound)

	// Cross-tenant requirement is hidden as 404.
	_, aerr = f.resolveReqAt(f.projScope, f.member, f.h.reqB, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 404, CodeNotFound)

	// Nonexistent requirement is 404 and never reads gate config.
	_, aerr = f.resolveReq(uuid.NewString(), "tech_manager")
	checkNoGateOrCandidates(t, aerr, 404, CodeNotFound)

	// A requirement read denial is hidden as 404 before config.
	f.h.policies.Add(Policy{
		ID: testUUID(t, 9101), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermRequirementRead, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny, Rev: 1,
	})
	_, aerr = f.resolveReq(f.h.reqA, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 404, CodeNotFound)
	f.h.policies.Replace(nil)

	// binding.read is required after requirement isolation and before config.
	f.h.policies.Add(Policy{
		ID: testUUID(t, 9102), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermBindingRead, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny, Rev: 1,
	})
	_, aerr = f.resolveReq(f.h.reqA, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 403, CodeDenied)
	f.h.policies.Replace(nil)

	// Requirement reader failure is internal and fails closed.
	f.reqs.err = ErrInternal()
	_, aerr = f.resolveReq(f.h.reqA, "tech_manager")
	checkNoGateOrCandidates(t, aerr, 500, CodeInternal)
	f.reqs.err = nil

	// Missing requirement reader fails closed.
	f.gate.calls = 0
	noRequirements := NewPeopleService(f.h.rt.Authorizer(), f.store, f.gate, nil, func() time.Time { return f.now })
	_, aerr = noRequirements.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{
		Scope: &f.projScope, Req: f.h.reqA, Stage: "S2", Role: "tech_manager",
	})
	requireServiceError(t, aerr, 500, CodeInternal)
	if f.gate.calls != 0 {
		t.Errorf("gate config consulted without requirement reader: %d", f.gate.calls)
	}

	// With a valid authoritative requirement the exempt config is honored.
	f.gate.cfg = GateConfig{Exempt: true}
	f.gate.calls = 0
	view, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireNoServiceError(t, aerr)
	if !view.Exempt || len(view.Users) != 0 || f.gate.calls != 1 {
		t.Errorf("valid exempt view = %+v gate_calls=%d", view, f.gate.calls)
	}
	_ = projPrivScope
	_ = projBScope
}

func TestPeopleResolverProjectRequirementRequiresExactScope(t *testing.T) {
	f := newPeopleFixture(t)

	projectOrg := f.createOrg(f.projScope, "Exact Project Org")
	f.addMember(projectOrg.ID, 1, f.member, "tech_manager", 0, false)
	f.createBinding(f.projScope, projectOrg.ID, "tech_manager", shared.BindingModeAll)

	// A workspace member without project membership holds only the parent
	// scope permission; organization membership alone must not grant access.
	workspaceOnly := serviceIdentity(f.h.tenantA, testUUID(t, 710))
	f.h.dir.AddMembership(MembershipRecord{TenantID: f.h.tenantA, UserID: workspaceOnly.UserID, Role: "member"})
	f.h.dir.AddWorkspaceMember(f.h.wsA1, workspaceOnly.UserID, "member")
	wsOrg := f.createOrg(f.wsScope, "Workspace Only Org")
	f.addMember(wsOrg.ID, 1, workspaceOnly, "workspace_role", 0, false)
	f.createBinding(f.wsScope, wsOrg.ID, "workspace_role", shared.BindingModeAll)

	// Parent workspace/tenant scopes are rejected before gate configuration even
	// when an exempt config is present for the requirement role.
	f.gate.cfg = GateConfig{Exempt: true}
	f.gate.calls = 0
	for _, requestScope := range []Scope{f.wsScope, f.tenantScope} {
		for _, role := range []string{"tech_manager", "workspace_role"} {
			_, aerr := f.resolveReqAt(requestScope, f.member, f.h.reqA, role)
			e := requireServiceError(t, aerr, 422, CodeScopeMismatch)
			if e.Message == "" {
				t.Error("scope mismatch message is empty")
			}
			if f.gate.calls != 0 {
				t.Errorf("gate config consulted %d times for %s request on %s", f.gate.calls, role, requestScope.Kind)
			}
		}
	}

	// The exact project scope still resolves from the project binding normally.
	f.gate.cfg = GateConfig{}
	view, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireNoServiceError(t, aerr)
	if view.Source != "project" || len(view.Users) != 1 || view.Users[0] != f.member.UserID {
		t.Fatalf("exact project resolve = %+v", view)
	}

	// Falling back to a workspace binding still evaluates candidates against the
	// project scope: a workspace-only candidate cannot be selected.
	_, aerr = f.resolveReq(f.h.reqA, "workspace_role")
	e := requireServiceError(t, aerr, 422, CodeRoleForbidden)
	if e.Message != "候选人员无权限" {
		t.Errorf("workspace-only candidate message = %q", e.Message)
	}

	// A workspace-scope request cannot resolve the workspace-only candidate from
	// the same parent binding without any exemption configuration.
	_, aerr = f.resolveReqAt(f.wsScope, f.member, f.h.reqA, "workspace_role")
	requireServiceError(t, aerr, 422, CodeScopeMismatch)

	// Project gate configuration is authoritative for the exact project scope.
	f.gate.cfg = GateConfig{DisallowUpwardFallback: true}
	_, aerr = f.resolveReq(f.h.reqA, "workspace_role")
	requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	f.gate.cfg = GateConfig{}
}

func TestPeopleResolverTrustedActionAndIndependentRejection(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Action Org")
	f.addMember(org.ID, 1, f.member, "renamed_custom_role_without_acceptance", 0, false)
	f.createBinding(f.projScope, org.ID, "renamed_custom_role_without_acceptance", shared.BindingModeAll)
	role := "renamed_custom_role_without_acceptance"

	lastPermission := func() string {
		audits := f.resolutionAudits(f.h.reqA)
		if len(audits) == 0 {
			t.Fatal("missing resolution audit")
		}
		got, _ := audits[len(audits)-1].Metadata["permission"].(string)
		return got
	}

	// Role names never imply permissions: a renamed role defaults to gate.vote.
	view, aerr := f.resolveReq(f.h.reqA, role)
	requireNoServiceError(t, aerr)
	if len(view.Users) != 1 || view.Users[0] != f.member.UserID || lastPermission() != string(PermGateVote) {
		t.Fatalf("default action view=%+v permission=%q", view, lastPermission())
	}

	// A role named like acceptance still defaults to gate.vote.
	f.addMember(org.ID, 2, f.member, "acceptance_stage", 0, false)
	f.createBinding(f.projScope, org.ID, "acceptance_stage", shared.BindingModeAll)
	_, aerr = f.resolveReq(f.h.reqA, "acceptance_stage")
	requireNoServiceError(t, aerr)
	if got := lastPermission(); got != string(PermGateVote) {
		t.Errorf("acceptance-named role permission = %q, want gate.vote", got)
	}
	_, aerr = f.resolveReq(f.h.reqA, "user_final_acceptance")
	requireServiceError(t, aerr, 422, CodeRoleUnmapped)

	// Trusted action selects each permission independently of role naming.
	for _, perm := range []Permission{PermAcceptanceDecide, PermAcceptanceUserConfirm} {
		f.gate.cfg = GateConfig{Action: perm}
		_, aerr = f.resolveReq(f.h.reqA, role)
		requireNoServiceError(t, aerr)
		if got := lastPermission(); got != string(perm) {
			t.Errorf("trusted action %s recorded permission %q", perm, got)
		}
	}
	invalid := GateConfig{Action: PermRequirementRead}
	f.gate.cfg = invalid
	_, aerr = f.resolveReq(f.h.reqA, role)
	requireServiceError(t, aerr, 500, CodeInternal)
	_, aerr = f.svc.ResolveForPermission(f.ctx, f.member, f.projScope, ResolveRequest{
		Scope: &f.projScope, Req: f.h.reqA, Stage: "S2", Role: role,
	}, PermRequirementRead)
	requireServiceError(t, aerr, 500, CodeInternal)
	f.gate.cfg = GateConfig{}

	// Independent rejection: denying one action does not affect the others and
	// ROLE_FORBIDDEN stays generic without naming the permission.
	actions := []Permission{PermGateVote, PermAcceptanceDecide, PermAcceptanceUserConfirm}
	for _, deniedPerm := range actions {
		f.h.policies.Replace([]Policy{{
			ID: testUUID(t, 9200), TenantID: f.h.tenantA, Scope: f.projScope,
			Action: deniedPerm, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny, Rev: 1,
		}})
		f.gate.cfg = GateConfig{Action: deniedPerm}
		_, aerr = f.resolveReq(f.h.reqA, role)
		e := requireServiceError(t, aerr, 422, CodeRoleForbidden)
		if e.Message != "候选人员无权限" {
			t.Errorf("forbidden message = %q, want generic message", e.Message)
		}
		for _, other := range actions {
			if other == deniedPerm {
				continue
			}
			f.gate.cfg = GateConfig{Action: other}
			res, err := f.resolveReq(f.h.reqA, role)
			if err != nil {
				t.Fatalf("deny %s must not affect %s: %+v", deniedPerm, other, err)
			}
			if len(res.Users) != 1 || lastPermission() != string(other) {
				t.Errorf("deny %s, action %s => users=%v permission=%q", deniedPerm, other, res.Users, lastPermission())
			}
		}
	}
	f.h.policies.Replace(nil)
	f.gate.cfg = GateConfig{}

	// Audit on forbidden holds counts and no leaked users.
	f.h.policies.Replace([]Policy{{
		ID: testUUID(t, 9210), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermGateVote, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny, Rev: 1,
	}})
	_, aerr = f.resolveReq(f.h.reqA, role)
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	audits := f.resolutionAudits(f.h.reqA)
	last := audits[len(audits)-1]
	if got, _ := last.Metadata["users"].([]string); len(got) != 0 {
		t.Errorf("forbidden audit users = %v, want empty", got)
	}
	if got, _ := last.Metadata["users_count"].(int); got != 0 {
		t.Errorf("forbidden audit users_count = %v, want 0", got)
	}
	if got, _ := last.Metadata["forbidden_count"].(int); got != 1 {
		t.Errorf("forbidden audit forbidden_count = %v, want 1", got)
	}
	if got, _ := last.Metadata["candidates"].(int); got != 1 {
		t.Errorf("forbidden audit candidates = %v, want 1", got)
	}
	if got, _ := last.Metadata["permission"].(string); got != string(PermGateVote) {
		t.Errorf("forbidden audit permission = %v, want gate.vote", got)
	}
	f.h.policies.Replace(nil)
}

func TestPeopleResolverPolicySnapshotAudit(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Snapshot Org")
	f.addMember(org.ID, 1, f.member, "tech_manager", 0, false)
	f.createBinding(f.projScope, org.ID, "tech_manager", shared.BindingModeAll)

	p1 := Policy{ID: testUUID(t, 9301), TenantID: f.h.tenantA, Scope: f.tenantScope, Action: PermGateVote, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectAllow, Rev: 4}
	p2 := Policy{ID: testUUID(t, 9302), TenantID: f.h.tenantA, Scope: f.tenantScope, Action: PermGateRead, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectAllow, Rev: 7}
	f.h.policies.Replace([]Policy{p2, p1})

	snapA, aerr := f.h.rt.Authorizer().PolicySnapshot(f.ctx, f.h.tenantA)
	requireNoServiceError(t, aerr)
	if snapA.Rev != 7 || snapA.Count != 2 || len(snapA.Versions) != 2 || snapA.Versions[0] != 4 || snapA.Versions[1] != 7 {
		t.Fatalf("snapshot = %+v", snapA)
	}
	if len(snapA.Fingerprint) != 64 {
		t.Fatalf("fingerprint length = %d, want 64", len(snapA.Fingerprint))
	}
	// Fingerprint is order-independent.
	snapB, aerr := f.h.rt.Authorizer().PolicySnapshot(f.ctx, f.h.tenantA)
	requireNoServiceError(t, aerr)
	if snapA.Fingerprint != snapB.Fingerprint {
		t.Errorf("fingerprint not deterministic: %s != %s", snapA.Fingerprint, snapB.Fingerprint)
	}

	view, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireNoServiceError(t, aerr)
	if view.PolicyRev != 7 {
		t.Errorf("response policy_rev = %d, want watermark 7", view.PolicyRev)
	}
	audits := f.resolutionAudits(f.h.reqA)
	last := audits[len(audits)-1]
	if got, _ := last.Metadata["policy_rev"].(int64); got != 7 {
		t.Errorf("audit policy_rev = %v, want 7", got)
	}
	if got, _ := last.Metadata["policy_count"].(int); got != 2 {
		t.Errorf("audit policy_count = %v, want 2", got)
	}
	versions, _ := last.Metadata["policy_versions"].([]int64)
	if len(versions) != 2 || versions[0] != 4 || versions[1] != 7 {
		t.Errorf("audit policy_versions = %v, want [4 7]", versions)
	}
	if got, _ := last.Metadata["policy_fingerprint"].(string); got != snapA.Fingerprint {
		t.Errorf("audit policy_fingerprint = %q, want %q", got, snapA.Fingerprint)
	}
	for key, want := range map[string]any{
		"candidates":      1,
		"users_count":     1,
		"forbidden_count": 0,
		"allow_basis":     "resolved",
		"source":          "project",
		"resolver":        "binding",
	} {
		if got := last.Metadata[key]; got != want {
			t.Errorf("audit %s = %v, want %v", key, got, want)
		}
	}

	// Empty policy sets have the same deterministic empty fingerprint whether
	// the store is absent or returns no rows.
	emptySnap, aerr := f.h.rt.Authorizer().PolicySnapshot(f.ctx, f.h.tenantB)
	requireNoServiceError(t, aerr)
	if emptySnap.Count != 0 || emptySnap.Rev != 0 || len(emptySnap.Versions) != 0 || emptySnap.Fingerprint != emptyPolicyFingerprint {
		t.Fatalf("empty policy snapshot = %+v", emptySnap)
	}
	nilPolicies := &Authorizer{}
	nilSnap, aerr := nilPolicies.PolicySnapshot(f.ctx, f.h.tenantA)
	requireNoServiceError(t, aerr)
	if nilSnap.Fingerprint != emptySnap.Fingerprint || nilSnap.Count != 0 {
		t.Fatalf("nil policy snapshot = %+v, empty=%+v", nilSnap, emptySnap)
	}

	// Same max revision with a different policy set yields another snapshot.
	p3 := Policy{ID: testUUID(t, 9303), TenantID: f.h.tenantA, Scope: f.tenantScope, Action: PermGateRead, SubjectKind: SubjectUser, SubjectID: f.lead.UserID, Effect: EffectAllow, Rev: 7}
	f.h.policies.Add(p3)
	snapC, aerr := f.h.rt.Authorizer().PolicySnapshot(f.ctx, f.h.tenantA)
	requireNoServiceError(t, aerr)
	if snapC.Rev != 7 || snapC.Count != 3 || snapC.Fingerprint == snapA.Fingerprint {
		t.Errorf("changed policy set snapshot = %+v, want rev 7 count 3 different fingerprint", snapC)
	}
	f.h.policies.Replace(nil)
}

func TestPeopleResolverDisallowUpwardFallbackAndPreviewExecutors(t *testing.T) {
	f := newPeopleFixture(t)
	wsOrg := f.createOrg(f.wsScope, "Workspace Fallback Org")
	f.addMember(wsOrg.ID, 1, f.lead, "tech_manager", 0, false)
	f.createBinding(f.wsScope, wsOrg.ID, "tech_manager", shared.BindingModeAll)

	reqID := uuid.NewString()
	f.addRequirement(reqID, f.projScope, "draft", 1, true)

	// Default configuration permits upward fallback to the workspace binding.
	view, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if view.Source != "workspace" || len(view.Users) != 1 || view.Users[0] != f.lead.UserID {
		t.Fatalf("fallback view = %+v", view)
	}

	// Trusted config can disallow upward fallback.
	f.gate.cfg = GateConfig{DisallowUpwardFallback: true}
	_, aerr = f.resolveReq(reqID, "tech_manager")
	e := requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped message = %q", e.Message)
	}
	f.gate.cfg = GateConfig{}

	// Explicit executors are a read-only preview: they win for the response,
	// are audited with resolver=executors and preview=true, and never mutate
	// stored nominations, which execution re-resolution reads.
	lead := f.lead
	users := []string{lead.UserID}
	_, aerr = f.svc.PutNominations(f.ctx, f.member, f.projScope, mustUUID(t, reqID), "tech_manager", NominationPutRequest{Users: &users}, 0)
	requireNoServiceError(t, aerr)
	preview, aerr := f.resolveReq(reqID, "tech_manager", f.member)
	requireNoServiceError(t, aerr)
	if len(preview.Users) != 1 || preview.Users[0] != f.member.UserID || preview.Source != "requirement" {
		t.Fatalf("explicit preview = %+v", preview)
	}
	audits := f.resolutionAudits(reqID)
	var previewAudit AuditRecord
	for _, rec := range audits {
		if rec.ReasonCode == "resolved" {
			previewAudit = rec
		}
	}
	if got, _ := previewAudit.Metadata["resolver"].(string); got != "executors" {
		t.Errorf("preview resolver = %v, want executors", got)
	}
	if got, _ := previewAudit.Metadata["preview"].(bool); !got {
		t.Errorf("preview flag = %v, want true", got)
	}
	trusted, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(trusted.Users) != 1 || trusted.Users[0] != lead.UserID {
		t.Fatalf("trusted re-resolve = %+v, want stored nomination", trusted)
	}
	last := audits[len(audits)-1]
	nomAudit := f.resolutionAudits(reqID)[len(f.resolutionAudits(reqID))-1]
	if got, _ := nomAudit.Metadata["resolver"].(string); got != "nomination" {
		t.Errorf("trusted resolver = %v, want nomination (last=%+v)", got, last)
	}
}

func TestPeopleBindingOrgAuthorizationScopeAndArchive(t *testing.T) {
	f := newPeopleFixture(t)
	projOrg := f.createOrg(f.projScope, "Project Org")

	// Creating a binding requires org.read on the organization scope.
	f.h.policies.Add(Policy{
		ID: testUUID(t, 9401), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermOrgRead, SubjectKind: SubjectUser, SubjectID: f.admin.UserID, Effect: EffectDeny, Rev: 1,
	})
	_, aerr := f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{
		Scope: &f.projScope, Org: projOrg.ID, Role: "tech_manager",
	})
	requireServiceError(t, aerr, 403, CodeDenied)
	f.h.policies.Replace(nil)
	rows, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{}, Page{})
	requireNoServiceError(t, aerr)
	if len(rows) != 0 {
		t.Fatalf("denied create persisted bindings: %+v", rows)
	}

	// Organization scope must cover the binding target scope (outer org scope
	// covers the inner binding scope).
	wsOrg := f.createOrg(f.wsScope, "Workspace Org")
	wsBinding := f.createBinding(f.projScope, wsOrg.ID, "tech_manager", shared.BindingModeAll)
	if wsBinding.Org != wsOrg.ID {
		t.Fatalf("workspace-scoped org binding = %+v", wsBinding)
	}
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.wsScope, BindingCreateRequest{
		Scope: &f.wsScope, Org: projOrg.ID, Role: "tech_manager",
	})
	requireServiceError(t, aerr, 422, CodeScopeMismatch)

	// Rebind validates org.read on the replacement organization and leaves the
	// original binding intact on denial.
	otherOrg := f.createOrg(f.projScope, "Other Org")
	original := f.createBinding(f.projScope, projOrg.ID, "reviewer", shared.BindingModeAll)
	f.h.policies.Add(Policy{
		ID: testUUID(t, 9402), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermOrgRead, SubjectKind: SubjectUser, SubjectID: f.admin.UserID, Effect: EffectDeny, Rev: 1,
	})
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.projScope, mustUUID(t, original.ID), BindingPatchRequest{Org: strPtr(otherOrg.ID)}, original.Rev)
	requireServiceError(t, aerr, 403, CodeDenied)
	f.h.policies.Replace(nil)
	stored, aerr := f.store.GetBinding(f.ctx, mustUUID(t, original.ID))
	requireNoServiceError(t, aerr)
	if stored.OrgID.String() != projOrg.ID || stored.Rev != original.Rev {
		t.Fatalf("denied rebind mutated binding: %+v", stored)
	}

	// Archive rejects an organization with active bindings in both service and
	// memory store; after archiving the bindings archive succeeds.
	orgRev := createRev(t, f, projOrg.ID)
	_, aerr = f.svc.ArchiveOrg(f.ctx, f.admin, f.projScope, mustUUID(t, projOrg.ID), orgRev)
	e := requireServiceError(t, aerr, 409, CodeRevConflict)
	if !strings.Contains(e.Message, "active binding") {
		t.Errorf("archive conflict message = %q", e.Message)
	}
	for _, binding := range []BindingView{original, wsBinding} {
		if _, aerr := f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), binding.Rev); aerr != nil {
			t.Fatalf("archive binding: %+v", aerr)
		}
	}
	archivedOrg := f.archiveOrg(projOrg.ID, createRev(t, f, projOrg.ID), f.projScope)
	if archivedOrg.State != shared.RecordStateArchived {
		t.Fatalf("archived org = %+v", archivedOrg)
	}
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{
		Scope: &f.projScope, Org: projOrg.ID, Role: "archived_role",
	})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "org" {
		t.Errorf("archived org binding field = %q, want org", e.Field)
	}
}

func testPeopleMeta(t *testing.T, tenant uuid.UUID, scope shared.Scope, actor uuid.UUID, now time.Time, rev int64) shared.RecordMeta {
	t.Helper()
	meta, err := shared.NewRecordMeta(tenant, scope, actor, now)
	if err != nil {
		t.Fatalf("record meta: %v", err)
	}
	meta.Rev = rev
	return meta
}

func TestPeopleMemoryStoreArchiveBindingInterleavings(t *testing.T) {
	ctx := context.Background()
	tenant := mustUUID(t, uuid.NewString())
	actor := mustUUID(t, uuid.NewString())
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	scope := Scope{Kind: ScopeKindProject, TenantID: tenant.String(), WorkspaceID: uuid.NewString(), ProjectID: uuid.NewString()}
	sharedScope, aerr := sharedScopeFromContract(scope)
	requireNoServiceError(t, aerr)

	makeOrg := func(store *MemoryPeopleStore, name string) shared.Org {
		meta := testPeopleMeta(t, tenant, sharedScope, actor, now, 1)
		meta.ID = uuid.New()
		org := shared.Org{RecordMeta: meta, Name: name, State: shared.RecordStateActive}
		saved, err := store.CreateOrg(ctx, org)
		if err != nil {
			t.Fatalf("CreateOrg: %+v", err)
		}
		return saved
	}
	makeBinding := func(orgID uuid.UUID, role string) shared.Binding {
		meta := testPeopleMeta(t, tenant, sharedScope, actor, now, 1)
		meta.ID = uuid.New()
		return shared.Binding{RecordMeta: meta, OrgID: orgID, Role: role, Mode: shared.BindingModeAll, State: shared.RecordStateActive}
	}
	assertNoDangling := func(store *MemoryPeopleStore, orgID uuid.UUID) {
		t.Helper()
		org, err := store.GetOrg(ctx, orgID)
		if err != nil {
			t.Fatalf("GetOrg: %+v", err)
		}
		bindings, err := store.ListBindings(ctx, BindingFilter{TenantID: tenant, Scope: sharedScope, State: "active"})
		if err != nil {
			t.Fatalf("ListBindings: %+v", err)
		}
		for _, b := range bindings {
			if b.OrgID == orgID && org.State == shared.RecordStateArchived {
				t.Fatalf("active binding %s references archived org %s", b.ID, orgID)
			}
		}
	}
	runPair := func(first, second func() *Error) (*Error, *Error) {
		var errA, errB *Error
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); <-start; errA = first() }()
		go func() { defer wg.Done(); <-start; errB = second() }()
		close(start)
		wg.Wait()
		return errA, errB
	}

	for i := 0; i < 40; i++ {
		store := NewMemoryPeopleStore()
		org := makeOrg(store, "Race Org")
		binding := makeBinding(org.ID, "race_role")
		archiveErr, createErr := runPair(
			func() *Error {
				_, err := store.ArchiveOrg(ctx, org.ID, tenant, actor, now, 1)
				return err
			},
			func() *Error {
				_, err := store.CreateBinding(ctx, binding)
				return err
			},
		)
		if (archiveErr == nil) == (createErr == nil) {
			t.Fatalf("archive/create race both/neither succeeded: archive=%+v create=%+v", archiveErr, createErr)
		}
		if archiveErr != nil && archiveErr.Code != CodeRevConflict {
			t.Fatalf("archive race error = %+v", archiveErr)
		}
		if createErr != nil && createErr.Code != CodeInvalidField {
			t.Fatalf("create race error = %+v", createErr)
		}
		assertNoDangling(store, org.ID)
	}

	for i := 0; i < 40; i++ {
		store := NewMemoryPeopleStore()
		orgA := makeOrg(store, "Race Org A")
		orgB := makeOrg(store, "Race Org B")
		binding := makeBinding(orgA.ID, "rebind_role")
		if _, err := store.CreateBinding(ctx, binding); err != nil {
			t.Fatalf("seed binding: %+v", err)
		}
		rebound := binding
		rebound.OrgID = orgB.ID
		archiveErr, updateErr := runPair(
			func() *Error {
				_, err := store.ArchiveOrg(ctx, orgB.ID, tenant, actor, now, 1)
				return err
			},
			func() *Error {
				_, err := store.UpdateBinding(ctx, rebound, 1)
				return err
			},
		)
		if (archiveErr == nil) == (updateErr == nil) {
			t.Fatalf("rebind/archive race both/neither succeeded: archive=%+v update=%+v", archiveErr, updateErr)
		}
		if archiveErr != nil && archiveErr.Code != CodeRevConflict {
			t.Fatalf("rebind archive error = %+v", archiveErr)
		}
		if updateErr != nil && updateErr.Code != CodeInvalidField {
			t.Fatalf("rebind update error = %+v", updateErr)
		}
		assertNoDangling(store, orgB.ID)
	}

	for i := 0; i < 40; i++ {
		store := NewMemoryPeopleStore()
		orgA := makeOrg(store, "Race Old Org")
		orgB := makeOrg(store, "Race New Org")
		binding := makeBinding(orgA.ID, "move_role")
		if _, err := store.CreateBinding(ctx, binding); err != nil {
			t.Fatalf("seed binding: %+v", err)
		}
		rebound := binding
		rebound.OrgID = orgB.ID
		_, _ = runPair(
			func() *Error {
				_, err := store.ArchiveOrg(ctx, orgA.ID, tenant, actor, now, 1)
				return err
			},
			func() *Error {
				_, err := store.UpdateBinding(ctx, rebound, 1)
				return err
			},
		)
		assertNoDangling(store, orgA.ID)
		assertNoDangling(store, orgB.ID)
	}
}
