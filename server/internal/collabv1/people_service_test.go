package collabv1

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type stubGateConfig struct {
	cfg       GateConfig
	err       *Error
	calls     int
	lastScope Scope
	lastReq   string
	lastStage string
	lastRole  string
}

func (g *stubGateConfig) ResolveGateConfig(_ context.Context, scope Scope, reqID, stage, role string) (GateConfig, *Error) {
	g.calls++
	g.lastScope, g.lastReq, g.lastStage, g.lastRole = scope, reqID, stage, role
	if g.err != nil {
		return GateConfig{}, g.err
	}
	return g.cfg, nil
}

type peopleFixture struct {
	t      *testing.T
	h      *testHarness
	store  *MemoryPeopleStore
	svc    *PeopleService
	gate   *stubGateConfig
	reqs   *stubRequirements
	now    time.Time
	ctx    context.Context
	admin  Identity
	member Identity
	guest  Identity
	lead   Identity
	// tenantOnly is an active tenant member without workspace/project access.
	tenantOnly Identity
	// extraMember is an active tenant member and workspace member used for
	// multi-member resolution scenarios.
	extraMember Identity
	projScope   Scope
	wsScope     Scope
	tenantScope Scope
}

func newPeopleFixture(t *testing.T) *peopleFixture {
	t.Helper()
	h := newHarness(t)
	f := &peopleFixture{
		t:           t,
		h:           h,
		store:       NewMemoryPeopleStore(),
		gate:        &stubGateConfig{},
		reqs:        newStubRequirements(),
		now:         time.Date(2026, 12, 27, 8, 30, 0, 0, time.UTC),
		ctx:         context.Background(),
		admin:       serviceIdentity(h.tenantA, h.adminA),
		member:      serviceIdentity(h.tenantA, h.memberA),
		guest:       serviceIdentity(h.tenantA, h.guestA),
		lead:        serviceIdentity(h.tenantA, h.leadA),
		tenantOnly:  serviceIdentity(h.tenantA, testUUID(t, 701)),
		extraMember: serviceIdentity(h.tenantA, testUUID(t, 702)),
		projScope:   h.projAScope(),
		wsScope:     Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1},
		tenantScope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA},
	}
	f.h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: f.tenantOnly.UserID, Role: "member"})
	f.h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: f.extraMember.UserID, Role: "member"})
	f.h.dir.AddWorkspaceMember(h.wsA1, f.extraMember.UserID, "member")
	f.h.dir.AddProjectMember(h.projA, f.extraMember.UserID)
	f.reqs.add(mustUUID(t, h.reqA), f.projScope, "draft", 3, true)
	f.reqs.add(mustUUID(t, h.reqPriv), Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}, "draft", 1, true)
	f.reqs.add(mustUUID(t, h.reqA2), Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}, "draft", 2, true)
	f.reqs.add(mustUUID(t, h.reqB), Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}, "draft", 1, true)
	f.svc = NewPeopleService(h.rt.Authorizer(), f.store, f.gate, f.reqs, func() time.Time { return f.now })
	return f
}

func serviceIdentity(tenantID, userID string) Identity {
	return Identity{TenantID: tenantID, UserID: userID, EffectiveUserID: userID, ActorType: authz.ActorUser, Source: authz.SourceJWT}
}

func requireServiceError(t *testing.T, aerr *Error, status int, code string) *Error {
	t.Helper()
	if aerr == nil {
		t.Fatalf("expected error %d %s, got nil", status, code)
	}
	if aerr.Status != status || aerr.Code != code {
		t.Fatalf("error = %d %s (%s), want %d %s", aerr.Status, aerr.Code, aerr.Message, status, code)
	}
	return aerr
}

func requireNoServiceError(t *testing.T, aerr *Error) {
	t.Helper()
	if aerr != nil {
		t.Fatalf("unexpected error: %d %s (%s)", aerr.Status, aerr.Code, aerr.Message)
	}
}

func (f *peopleFixture) identityFor(scope Scope) Identity {
	if scope.TenantID == f.h.tenantA {
		return f.admin
	}
	return serviceIdentity(scope.TenantID, f.h.outsiderB)
}

func (f *peopleFixture) createOrg(scope Scope, name string) OrgView {
	f.t.Helper()
	view, aerr := f.svc.CreateOrg(f.ctx, f.identityFor(scope), scope, OrgCreateRequest{Scope: &scope, Name: name})
	requireNoServiceError(f.t, aerr)
	return view
}

func (f *peopleFixture) addMember(orgID string, orgRev int64, user Identity, role string, rank int, primary bool) (MemberView, int64) {
	f.t.Helper()
	view, aerr := f.svc.AddMember(f.ctx, f.admin, f.tenantScope, mustUUID(f.t, orgID), MemberCreateRequest{
		User: user.UserID, Role: role, Rank: &rank, Primary: &primary,
	}, orgRev)
	requireNoServiceError(f.t, aerr)
	return view, view.Rev
}

func (f *peopleFixture) createBinding(scope Scope, orgID, role, mode string) BindingView {
	f.t.Helper()
	view, aerr := f.svc.CreateBinding(f.ctx, f.identityFor(scope), scope, BindingCreateRequest{
		Scope: &scope, Org: orgID, Role: role, Mode: mode,
	})
	requireNoServiceError(f.t, aerr)
	return view
}

func (f *peopleFixture) archiveOrg(orgID string, rev int64, scope Scope) OrgView {
	f.t.Helper()
	view, aerr := f.svc.ArchiveOrg(f.ctx, f.admin, scope, mustUUID(f.t, orgID), rev)
	requireNoServiceError(f.t, aerr)
	return view
}

func mustUUID(t *testing.T, raw string) uuid.UUID {
	t.Helper()
	id, err := uuid.Parse(raw)
	if err != nil {
		t.Fatalf("parse uuid %q: %v", raw, err)
	}
	return id
}

func (f *peopleFixture) addRequirement(reqID string, scope Scope, state string, rev int64, editable bool) {
	f.t.Helper()
	f.reqs.add(mustUUID(f.t, reqID), scope, state, rev, editable)
}

func (f *peopleFixture) seedNomination(reqID, role string, user Identity) {
	f.t.Helper()
	sharedScope, aerr := sharedScopeFromContract(f.projScope)
	requireNoServiceError(f.t, aerr)
	meta, err := shared.NewRecordMeta(sharedScope.TenantID, sharedScope, mustUUID(f.t, f.admin.UserID), f.now)
	if err != nil {
		f.t.Fatalf("nomination meta: %v", err)
	}
	_, aerr = f.store.CreateNomination(f.ctx, shared.Nomination{
		RecordMeta: meta,
		ReqID:      mustUUID(f.t, reqID),
		Role:       role,
		UserID:     mustUUID(f.t, user.UserID),
		State:      shared.RecordStateActive,
		Position:   0,
	})
	requireNoServiceError(f.t, aerr)
}

func (f *peopleFixture) resolveReq(reqID, role string, executors ...Identity) (ResolveView, *Error) {
	return f.resolveReqAt(f.projScope, f.member, reqID, role, executors...)
}

func (f *peopleFixture) resolveReqAt(scope Scope, caller Identity, reqID, role string, executors ...Identity) (ResolveView, *Error) {
	raw := make([]string, 0, len(executors))
	for _, e := range executors {
		raw = append(raw, e.UserID)
	}
	return f.svc.Resolve(f.ctx, caller, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: role, Executors: raw,
	})
}

func (f *peopleFixture) resolutionAudits(reqID string) []AuditRecord {
	f.t.Helper()
	var out []AuditRecord
	for _, rec := range f.h.audit.Records() {
		if rec.Action == string(PermBindingRead) && rec.TargetType == "requirement" && rec.TargetID == reqID {
			out = append(out, rec)
		}
	}
	return out
}

func TestPeopleOrgCRUDAndValidation(t *testing.T) {
	f := newPeopleFixture(t)

	created := f.createOrg(f.projScope, "  Platform Team  ")
	if created.Name != "Platform Team" {
		t.Errorf("name = %q, want trimmed", created.Name)
	}
	if created.State != shared.RecordStateActive || created.Rev != 1 {
		t.Errorf("state=%q rev=%d, want active/1", created.State, created.Rev)
	}
	if created.Scope != f.projScope {
		t.Errorf("scope = %+v, want %+v", created.Scope, f.projScope)
	}
	if created.CreatedBy != f.admin.UserID || created.UpdatedBy != f.admin.UserID {
		t.Errorf("created_by/updated_by = %s/%s, want admin", created.CreatedBy, created.UpdatedBy)
	}
	mustUUID(t, created.ID)

	// Validation failures.
	_, aerr := f.svc.CreateOrg(f.ctx, f.admin, f.projScope, OrgCreateRequest{Scope: &f.projScope, Name: "   "})
	e := requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "name" {
		t.Errorf("blank name field = %q, want name", e.Field)
	}
	_, aerr = f.svc.CreateOrg(f.ctx, f.admin, f.projScope, OrgCreateRequest{Scope: &f.projScope, Name: strings.Repeat("x", 201)})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "name" {
		t.Errorf("long name field = %q, want name", e.Field)
	}
	badScope := Scope{Kind: ScopeKindTenant, TenantID: f.h.tenantA, WorkspaceID: f.h.wsA1}
	_, aerr = f.svc.CreateOrg(f.ctx, f.admin, badScope, OrgCreateRequest{Scope: &badScope, Name: "Bad"})
	requireServiceError(t, aerr, 400, CodeInvalidField)
	foreignCaller := serviceIdentity(f.h.tenantB, f.h.outsiderB)
	_, aerr = f.svc.CreateOrg(f.ctx, foreignCaller, f.projScope, OrgCreateRequest{Scope: &f.projScope, Name: "Foreign"})
	requireServiceError(t, aerr, 403, CodeDenied)

	// Exact-scope list and pagination.
	other := f.createOrg(f.projScope, "Second Team")
	f.createOrg(f.wsScope, "Workspace Team")
	all, next, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{}, Page{Limit: DefaultPageSize})
	requireNoServiceError(t, aerr)
	if len(all) != 2 || next != "" {
		t.Errorf("list all = %d items next=%q, want 2/empty", len(all), next)
	}
	page1, cursor, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{}, Page{Limit: 1})
	requireNoServiceError(t, aerr)
	if len(page1) != 1 || cursor == "" {
		t.Fatalf("page1 = %d cursor=%q, want 1/non-empty", len(page1), cursor)
	}
	if page1[0].ID > cursor {
		t.Errorf("page ordering broken: first=%s cursor(last)=%s", page1[0].ID, cursor)
	}
	page2, cursor2, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{}, Page{Limit: 1, AfterID: cursor})
	requireNoServiceError(t, aerr)
	if len(page2) != 1 || cursor2 != "" {
		t.Errorf("page2 = %d cursor=%q, want 1/empty", len(page2), cursor2)
	}
	seen := map[string]bool{page1[0].ID: true, page2[0].ID: true}
	if !seen[created.ID] || !seen[other.ID] {
		t.Errorf("pages did not cover created orgs: %v", seen)
	}
	_, _, aerr = f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{State: "deleted"}, Page{})
	requireServiceError(t, aerr, 400, CodeInvalidField)

	// Update: name required, rev conflict, archived write rejection.
	_, aerr = f.svc.UpdateOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), OrgPatchRequest{}, 1)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "name" {
		t.Errorf("missing name field = %q, want name", e.Field)
	}
	newName := "Renamed Team"
	updated, aerr := f.svc.UpdateOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), OrgPatchRequest{Name: &newName}, createRev(t, f, created.ID))
	requireNoServiceError(t, aerr)
	if updated.Name != newName || updated.Rev != 2 {
		t.Errorf("updated name=%q rev=%d, want %q/2", updated.Name, updated.Rev, newName)
	}
	_, aerr = f.svc.UpdateOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), OrgPatchRequest{Name: &newName}, 1)
	requireServiceError(t, aerr, 409, CodeRevConflict)

	// Archive: rev check, state filter, repeated archive is idempotent.
	_, aerr = f.svc.ArchiveOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), 1)
	requireServiceError(t, aerr, 409, CodeRevConflict)
	archived := f.archiveOrg(created.ID, 2, f.tenantScope)
	if archived.State != shared.RecordStateArchived || archived.Rev != 3 {
		t.Errorf("archived state=%q rev=%d, want archived/3", archived.State, archived.Rev)
	}
	again, aerr := f.svc.ArchiveOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), 999)
	requireNoServiceError(t, aerr)
	if again.Rev != archived.Rev {
		t.Errorf("idempotent archive rev = %d, want %d", again.Rev, archived.Rev)
	}
	active, _, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{}, Page{})
	requireNoServiceError(t, aerr)
	for _, o := range active {
		if o.ID == created.ID {
			t.Error("archived org appeared in default active list")
		}
	}
	archivedList, _, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{State: "archived"}, Page{})
	requireNoServiceError(t, aerr)
	if len(archivedList) != 1 || archivedList[0].ID != created.ID {
		t.Errorf("archived filter = %+v", archivedList)
	}
	allList, _, aerr := f.svc.ListOrgs(f.ctx, f.admin, f.projScope, OrgListQuery{State: "all"}, Page{})
	requireNoServiceError(t, aerr)
	if len(allList) != 2 {
		t.Errorf("all filter = %d, want 2", len(allList))
	}
	_, aerr = f.svc.UpdateOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), OrgPatchRequest{Name: &newName}, 3)
	requireServiceError(t, aerr, 400, CodeInvalidField)
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, mustUUID(t, created.ID), MemberCreateRequest{User: f.member.UserID, Role: "tech_manager"}, 3)
	requireServiceError(t, aerr, 400, CodeInvalidField)

	// Cross-tenant reads are hidden as not found.
	tenantB := Scope{Kind: ScopeKindTenant, TenantID: f.h.tenantB}
	foreignOrg := f.createOrg(tenantB, "Tenant B Team")
	_, aerr = f.svc.GetOrg(f.ctx, f.admin, f.tenantScope, mustUUID(t, foreignOrg.ID))
	requireServiceError(t, aerr, 404, CodeNotFound)
}

// createRev loads the current organization revision from the store.
func createRev(t *testing.T, f *peopleFixture, orgID string) int64 {
	t.Helper()
	org, aerr := f.store.GetOrg(f.ctx, mustUUID(t, orgID))
	requireNoServiceError(t, aerr)
	return org.Rev
}

func TestPeopleMemberLifecycle(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Platform Team")
	orgID := mustUUID(t, org.ID)

	leader, rev := f.addMember(org.ID, 1, f.lead, "tech_manager", 0, false)
	if leader.Role != "tech_manager" || leader.Rank != 0 || leader.Primary {
		t.Errorf("leader view = %+v", leader)
	}
	if leader.Rev != 2 {
		t.Errorf("member org rev = %d, want 2", leader.Rev)
	}
	primary, rev := f.addMember(org.ID, rev, f.admin, "tech_manager", 1, true)
	if !primary.Primary || primary.Rev != 3 {
		t.Errorf("primary view = %+v rev=%d", primary, rev)
	}
	// Same user second role is allowed; a role may contain several people.
	_, rev = f.addMember(org.ID, rev, f.admin, "reviewer", 0, false)
	_, rev = f.addMember(org.ID, rev, f.member, "tech_manager", 2, false)
	_, rev = f.addMember(org.ID, rev, f.extraMember, "tech_manager", 3, false)
	if rev != 6 {
		t.Errorf("org rev after four added rows = %d, want 6", rev)
	}
	if current := createRev(t, f, org.ID); current != rev {
		t.Errorf("store org rev = %d, want %d", current, rev)
	}

	// Validation: active tenant member required, duplicate role, primary
	// uniqueness, negative rank, stale org rev, unknown org.
	_, aerr := f.svc.AddMember(f.ctx, f.admin, f.tenantScope, orgID, MemberCreateRequest{User: f.h.nonMemberA, Role: "tech_manager"}, rev)
	e := requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "user" {
		t.Errorf("non-member field = %q, want user", e.Field)
	}
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, orgID, MemberCreateRequest{User: f.lead.UserID, Role: "tech_manager"}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("duplicate role field = %q, want role", e.Field)
	}
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, orgID, MemberCreateRequest{User: f.guest.UserID, Role: "tech_manager", Primary: boolPtr(true)}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "primary" {
		t.Errorf("primary conflict field = %q, want primary", e.Field)
	}
	negative := -1
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, orgID, MemberCreateRequest{User: f.guest.UserID, Role: "tech_manager", Rank: &negative}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "rank" {
		t.Errorf("negative rank field = %q, want rank", e.Field)
	}
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, orgID, MemberCreateRequest{User: f.guest.UserID, Role: "tech_manager"}, rev-1)
	requireServiceError(t, aerr, 409, CodeRevConflict)
	_, aerr = f.svc.AddMember(f.ctx, f.admin, f.tenantScope, uuid.New(), MemberCreateRequest{User: f.guest.UserID, Role: "tech_manager"}, rev)
	requireServiceError(t, aerr, 404, CodeNotFound)

	// List, role filter and pagination.
	members, next, aerr := f.svc.ListMembers(f.ctx, f.admin, f.tenantScope, orgID, "", Page{Limit: DefaultPageSize})
	requireNoServiceError(t, aerr)
	if len(members) != 5 || next != "" {
		t.Errorf("all members = %d next=%q, want 5", len(members), next)
	}
	techMembers, _, aerr := f.svc.ListMembers(f.ctx, f.admin, f.tenantScope, orgID, "tech_manager", Page{Limit: DefaultPageSize})
	requireNoServiceError(t, aerr)
	if len(techMembers) != 4 {
		t.Errorf("tech_manager members = %d, want 4", len(techMembers))
	}
	firstPage, cursor, aerr := f.svc.ListMembers(f.ctx, f.admin, f.tenantScope, orgID, "", Page{Limit: 2})
	requireNoServiceError(t, aerr)
	if len(firstPage) != 2 || cursor == "" {
		t.Fatalf("member page1 = %d cursor=%q", len(firstPage), cursor)
	}
	secondPage, _, aerr := f.svc.ListMembers(f.ctx, f.admin, f.tenantScope, orgID, "", Page{Limit: 2, AfterID: cursor})
	requireNoServiceError(t, aerr)
	if len(secondPage) != 2 {
		t.Errorf("member page2 = %d, want 2", len(secondPage))
	}

	// Multi-role selector: without ?role a user with two roles is ambiguous.
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "", MemberPatchRequest{Rank: intPtr(5)}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("multi-role selector field = %q, want role", e.Field)
	}
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "", MemberPatchRequest{}, rev)
	requireServiceError(t, aerr, 400, CodeInvalidField)
	patched, aerr := f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "tech_manager", MemberPatchRequest{Rank: intPtr(4)}, rev)
	requireNoServiceError(t, aerr)
	if patched.Rank != 4 || patched.Rev != rev+1 {
		t.Errorf("patched = %+v orgRev=%d", patched, patched.Rev)
	}
	rev = patched.Rev
	// Role update to an existing role of the same user is rejected.
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "tech_manager", MemberPatchRequest{Role: strPtr("reviewer")}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("role conflict field = %q, want role", e.Field)
	}
	// Promoting a second member to primary for the same role is rejected.
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.lead.UserID), "tech_manager", MemberPatchRequest{Primary: boolPtr(true)}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "primary" {
		t.Errorf("primary promote field = %q, want primary", e.Field)
	}
	// Stale rev rejected before mutation.
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.lead.UserID), "tech_manager", MemberPatchRequest{Primary: boolPtr(false)}, rev-1)
	requireServiceError(t, aerr, 409, CodeRevConflict)

	// Delete one of two roles leaves the other role intact.
	orgView, aerr := f.svc.DeleteMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "tech_manager", rev)
	requireNoServiceError(t, aerr)
	if orgView.Rev != rev+1 {
		t.Errorf("delete member org rev = %d, want %d", orgView.Rev, rev+1)
	}
	rev = orgView.Rev
	_, aerr = f.svc.DeleteMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.admin.UserID), "tech_manager", rev)
	requireServiceError(t, aerr, 404, CodeNotFound)
	remaining, _, aerr := f.svc.ListMembers(f.ctx, f.admin, f.tenantScope, orgID, "reviewer", Page{})
	requireNoServiceError(t, aerr)
	if len(remaining) != 1 || remaining[0].User != f.admin.UserID {
		t.Errorf("remaining reviewer rows = %+v", remaining)
	}

	// Archived organizations reject all membership mutations.
	for _, row := range remaining {
		_ = row
	}
	archived := f.archiveOrg(org.ID, rev, f.tenantScope)
	rev = archived.Rev
	_, aerr = f.svc.PatchMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.lead.UserID), "tech_manager", MemberPatchRequest{Rank: intPtr(1)}, rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("archived patch field = %q, want state", e.Field)
	}
	_, aerr = f.svc.DeleteMember(f.ctx, f.admin, f.tenantScope, orgID, mustUUID(t, f.lead.UserID), "tech_manager", rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("archived delete field = %q, want state", e.Field)
	}
}

func boolPtr(v bool) *bool    { return &v }
func intPtr(v int) *int       { return &v }
func strPtr(v string) *string { return &v }

func TestPeopleBindingLifecycle(t *testing.T) {
	f := newPeopleFixture(t)
	projOrg := f.createOrg(f.projScope, "Project Org")
	wsOrg := f.createOrg(f.wsScope, "Workspace Org")
	tenantOrg := f.createOrg(f.tenantScope, "Tenant Org")
	otherProjOrg := f.createOrg(f.projScope, "Other Project Org")

	binding := f.createBinding(f.projScope, projOrg.ID, "tech_manager", "")
	if binding.Mode != shared.BindingModeAll || binding.State != shared.RecordStateActive || binding.Rev != 1 {
		t.Errorf("binding = %+v, want mode all active rev 1", binding)
	}
	if binding.Scope != f.projScope || binding.Org != projOrg.ID || binding.Role != "tech_manager" {
		t.Errorf("binding fields = %+v", binding)
	}
	// Org scope must cover the binding scope.
	f.createBinding(f.wsScope, wsOrg.ID, "tech_manager", shared.BindingModeSequential)
	f.createBinding(f.wsScope, tenantOrg.ID, "qa_lead", shared.BindingModeAny)
	wsToProject := f.createBinding(f.projScope, wsOrg.ID, "reviewer", shared.BindingModePrimary)
	if wsToProject.Mode != shared.BindingModePrimary {
		t.Errorf("mode = %q, want primary", wsToProject.Mode)
	}
	f.createBinding(f.tenantScope, tenantOrg.ID, "tech_manager", shared.BindingModeAll)

	// Validation failures.
	_, aerr := f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: projOrg.ID, Role: "tech_manager"})
	e := requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("duplicate binding field = %q, want role", e.Field)
	}
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: projOrg.ID, Role: "qa", Mode: "round_robin"})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "mode" {
		t.Errorf("bad mode field = %q, want mode", e.Field)
	}
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: "not-a-uuid", Role: "qa"})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "org" {
		t.Errorf("bad org field = %q, want org", e.Field)
	}
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: uuid.NewString(), Role: "qa"})
	requireServiceError(t, aerr, 404, CodeNotFound)
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: otherProjOrg.ID, Role: "  "})
	requireServiceError(t, aerr, 400, CodeInvalidField)
	// Project-scoped org cannot back a workspace-scoped binding.
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.wsScope, BindingCreateRequest{Scope: &f.wsScope, Org: projOrg.ID, Role: "qa"})
	requireServiceError(t, aerr, 422, CodeScopeMismatch)
	// Workspace A org cannot back a Project B binding.
	tenantB := Scope{Kind: ScopeKindTenant, TenantID: f.h.tenantB}
	bOrg := f.createOrg(tenantB, "Tenant B Org")
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: bOrg.ID, Role: "qa"})
	requireServiceError(t, aerr, 404, CodeNotFound)
	// Archived org cannot be bound.
	archivedOrg := f.createOrg(f.projScope, "Archived Org")
	f.archiveOrg(archivedOrg.ID, 1, f.projScope)
	_, aerr = f.svc.CreateBinding(f.ctx, f.admin, f.projScope, BindingCreateRequest{Scope: &f.projScope, Org: archivedOrg.ID, Role: "qa"})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "org" {
		t.Errorf("archived org field = %q, want org", e.Field)
	}

	// List with filters and archived visibility.
	projectBindings, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{}, Page{})
	requireNoServiceError(t, aerr)
	if len(projectBindings) != 2 {
		t.Errorf("project bindings = %d, want 2", len(projectBindings))
	}
	roleFiltered, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{Role: "tech_manager"}, Page{})
	requireNoServiceError(t, aerr)
	if len(roleFiltered) != 1 || roleFiltered[0].ID != binding.ID {
		t.Errorf("role filter = %+v", roleFiltered)
	}
	orgFiltered, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{Org: wsOrg.ID}, Page{})
	requireNoServiceError(t, aerr)
	if len(orgFiltered) != 1 || orgFiltered[0].ID != wsToProject.ID {
		t.Errorf("org filter = %+v", orgFiltered)
	}
	_, _, aerr = f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{State: "bogus"}, Page{})
	requireServiceError(t, aerr, 400, CodeInvalidField)
	_, _, aerr = f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{Org: "bogus"}, Page{})
	requireServiceError(t, aerr, 400, CodeInvalidField)
	firstPage, cursor, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{}, Page{Limit: 1})
	requireNoServiceError(t, aerr)
	if len(firstPage) != 1 || cursor == "" {
		t.Fatalf("binding page1 = %d cursor=%q", len(firstPage), cursor)
	}
	secondPage, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{}, Page{Limit: 1, AfterID: cursor})
	requireNoServiceError(t, aerr)
	if len(secondPage) != 1 {
		t.Errorf("binding page2 = %d, want 1", len(secondPage))
	}

	// Patch: at least one field, rev conflict, duplicate role, scope immutable.
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{}, 1)
	requireServiceError(t, aerr, 400, CodeInvalidField)
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("any")}, 2)
	requireServiceError(t, aerr, 409, CodeRevConflict)
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("invalid")}, 1)
	requireServiceError(t, aerr, 400, CodeInvalidField)
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Org: strPtr(otherProjOrg.ID)}, 1)
	requireNoServiceError(t, aerr)
	// otherProjOrg is project-scoped; binding scope project scope is covered.
	updated, aerr := f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("sequential")}, createBindingRev(t, f, binding.ID))
	requireNoServiceError(t, aerr)
	if updated.Mode != shared.BindingModeSequential || updated.Rev != 3 {
		t.Errorf("updated binding = %+v, want sequential rev 3", updated)
	}
	// Changing role to an existing active binding role at the same scope.
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Role: strPtr("reviewer")}, updated.Rev)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("conflicting role field = %q, want role", e.Field)
	}

	// Archive: rev check, idempotency, default filter hides archived, and the
	// role can be bound again after archiving.
	_, aerr = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), updated.Rev-1)
	requireServiceError(t, aerr, 409, CodeRevConflict)
	archived, aerr := f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), updated.Rev)
	requireNoServiceError(t, aerr)
	if archived.State != shared.RecordStateArchived || archived.Rev != updated.Rev+1 {
		t.Errorf("archived binding = %+v", archived)
	}
	again, aerr := f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), 999)
	requireNoServiceError(t, aerr)
	if again.Rev != archived.Rev {
		t.Errorf("idempotent archive rev = %d, want %d", again.Rev, archived.Rev)
	}
	_, aerr = f.svc.UpdateBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("all")}, archived.Rev)
	requireServiceError(t, aerr, 400, CodeInvalidField)
	activeList, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{Role: "tech_manager"}, Page{})
	requireNoServiceError(t, aerr)
	if len(activeList) != 0 {
		t.Errorf("archived binding still listed active: %+v", activeList)
	}
	archivedList, _, aerr := f.svc.ListBindings(f.ctx, f.admin, f.projScope, BindingListQuery{Role: "tech_manager", State: "archived"}, Page{})
	requireNoServiceError(t, aerr)
	if len(archivedList) != 1 || archivedList[0].ID != binding.ID {
		t.Errorf("archived filter = %+v", archivedList)
	}
	recreated := f.createBinding(f.projScope, projOrg.ID, "tech_manager", shared.BindingModeAll)
	if recreated.ID == binding.ID {
		t.Error("recreated binding reused archived id")
	}
	// Foreign tenant binding is hidden.
	foreignBinding := f.createBinding(tenantB, bOrg.ID, "tech_manager", "")
	_, aerr = f.svc.GetBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, foreignBinding.ID))
	requireServiceError(t, aerr, 404, CodeNotFound)
}

func createBindingRev(t *testing.T, f *peopleFixture, bindingID string) int64 {
	t.Helper()
	binding, aerr := f.store.GetBinding(f.ctx, mustUUID(t, bindingID))
	requireNoServiceError(t, aerr)
	return binding.Rev
}

func TestPeopleResolverPriorityAndFallback(t *testing.T) {
	f := newPeopleFixture(t)
	projOrg := f.createOrg(f.projScope, "Project Org")
	_, rev := f.addMember(projOrg.ID, 1, f.admin, "tech_manager", 0, false)
	_ = rev
	wsOrg := f.createOrg(f.wsScope, "Workspace Org")
	f.addMember(wsOrg.ID, 1, f.lead, "tech_manager", 0, false)
	tenantOrg := f.createOrg(f.tenantScope, "Tenant Org")
	f.addMember(tenantOrg.ID, 1, f.member, "tech_manager", 0, false)

	projBinding := f.createBinding(f.projScope, projOrg.ID, "tech_manager", shared.BindingModeAll)
	wsBinding := f.createBinding(f.wsScope, wsOrg.ID, "tech_manager", shared.BindingModeAll)
	tenantBinding := f.createBinding(f.tenantScope, tenantOrg.ID, "tech_manager", shared.BindingModeAll)

	reqID := f.h.reqA
	view, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(view.Users) != 1 || view.Users[0] != f.admin.UserID {
		t.Errorf("project resolution users = %v, want [%s]", view.Users, f.admin.UserID)
	}
	if view.Source != "project" || view.Mode != shared.BindingModeAll || view.Exempt || view.AllowBasis != "resolved" || view.BlockedReason != nil {
		t.Errorf("project resolution = %+v", view)
	}
	if f.gate.calls != 1 || f.gate.lastStage != "S2" || f.gate.lastRole != "tech_manager" || f.gate.lastReq != reqID {
		t.Errorf("gate config calls = %d last=%+v", f.gate.calls, f.gate)
	}

	// Explicit requirement executors take precedence over bindings.
	explicit, aerr := f.resolveReq(reqID, "tech_manager", f.member, f.member)
	requireNoServiceError(t, aerr)
	if len(explicit.Users) != 1 || explicit.Users[0] != f.member.UserID || explicit.Source != "requirement" {
		t.Errorf("executor resolution = %+v, want deduped member requirement source", explicit)
	}

	// Stored requirement nominations take precedence over bindings, below
	// explicit executors.
	f.seedNomination(reqID, "tech_manager", f.lead)
	nominated, aerr := f.resolveReq(reqID, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(nominated.Users) != 1 || nominated.Users[0] != f.lead.UserID || nominated.Source != "requirement" {
		t.Errorf("nomination resolution = %+v, want lead requirement source", nominated)
	}
	executorWins, aerr := f.resolveReq(reqID, "tech_manager", f.member)
	requireNoServiceError(t, aerr)
	if len(executorWins.Users) != 1 || executorWins.Users[0] != f.member.UserID {
		t.Errorf("executor should beat nomination: %+v", executorWins)
	}
	// Requirement scope isolation: the project A request cannot resolve the
	// project A2 requirement, and the same-tenant mismatch never returns users.
	_, aerr = f.resolveReq(f.h.reqA2, "tech_manager")
	e := requireServiceError(t, aerr, 422, CodeScopeMismatch)
	if e.Message == "" {
		t.Error("scope mismatch error missing message")
	}
	// Nomination is scoped to the requirement and role.
	projA2Scope := Scope{Kind: ScopeKindProject, TenantID: f.h.tenantA, WorkspaceID: f.h.wsA1, ProjectID: f.h.projA2}
	otherReq, aerr := f.resolveReqAt(projA2Scope, f.member, f.h.reqA2, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(otherReq.Users) != 1 || otherReq.Users[0] != f.lead.UserID || otherReq.Source != "workspace" {
		t.Errorf("nomination leaked to other requirement: %+v", otherReq)
	}

	// First binding in the project → workspace → tenant chain wins; no
	// fallback past it. Use a fresh requirement id without nominations.
	chainReq := uuid.NewString()
	f.addRequirement(chainReq, f.projScope, "draft", 1, true)
	// Organizations with active bindings cannot be archived.
	_, aerr = f.svc.ArchiveOrg(f.ctx, f.admin, f.projScope, mustUUID(t, projOrg.ID), createRev(t, f, projOrg.ID))
	e = requireServiceError(t, aerr, 409, CodeRevConflict)
	if !strings.Contains(e.Message, "active binding") {
		t.Errorf("active binding archive message = %q", e.Message)
	}
	// Remove the project binding; resolution now uses the workspace binding.
	archivedBinding, aerr := f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, projBinding.ID), projBinding.Rev)
	requireNoServiceError(t, aerr)
	if archivedBinding.State != shared.RecordStateArchived {
		t.Fatalf("project binding archive failed: %+v", archivedBinding)
	}
	wsView, aerr := f.resolveReq(chainReq, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(wsView.Users) != 1 || wsView.Users[0] != f.lead.UserID || wsView.Source != "workspace" {
		t.Errorf("workspace resolution = %+v", wsView)
	}
	// Bind to an empty organization at project scope: first binding has no
	// candidates and must block instead of falling through to workspace.
	emptyOrg := f.createOrg(f.projScope, "Empty Org")
	emptyBinding := f.createBinding(f.projScope, emptyOrg.ID, "tech_manager", shared.BindingModeAll)
	_, aerr = f.resolveReq(chainReq, "tech_manager")
	e = requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("empty org message = %q, want 角色未分配", e.Message)
	}
	_, aerr = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, emptyBinding.ID), emptyBinding.Rev)
	requireNoServiceError(t, aerr)

	// Archive workspace binding; tenant binding becomes the fallback.
	_, aerr = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, wsBinding.ID), wsBinding.Rev)
	requireNoServiceError(t, aerr)
	tenantView, aerr := f.resolveReq(chainReq, "tech_manager")
	requireNoServiceError(t, aerr)
	if len(tenantView.Users) != 1 || tenantView.Users[0] != f.member.UserID || tenantView.Source != "tenant" {
		t.Errorf("tenant resolution = %+v", tenantView)
	}

	// Archive tenant binding; role is unmapped and resolution blocks.
	_, aerr = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, tenantBinding.ID), tenantBinding.Rev)
	requireNoServiceError(t, aerr)
	_, aerr = f.resolveReq(chainReq, "tech_manager")
	e = requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped message = %q, want 角色未分配", e.Message)
	}
	audits := f.resolutionAudits(chainReq)
	if len(audits) == 0 {
		t.Fatal("missing resolution audit for unmapped role")
	}
	last := audits[len(audits)-1]
	if last.Result != "denied" || last.ReasonCode != "role_unmapped" {
		t.Errorf("unmapped audit = result=%q reason=%q, want denied/role_unmapped", last.Result, last.ReasonCode)
	}

	// Input validation.
	_, aerr = f.svc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{Scope: &f.projScope, Req: "bad", Stage: "S2", Role: "tech_manager"})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "req" {
		t.Errorf("bad req field = %q, want req", e.Field)
	}
	_, aerr = f.svc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{Scope: &f.projScope, Req: reqID, Stage: " ", Role: "tech_manager"})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "stage" {
		t.Errorf("blank stage field = %q, want stage", e.Field)
	}
	_, aerr = f.svc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{Scope: &f.projScope, Req: reqID, Stage: "S2", Role: " "})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("blank role field = %q, want role", e.Field)
	}
	_, aerr = f.svc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{Scope: &f.projScope, Req: reqID, Stage: "S2", Role: "tech_manager", Executors: []string{"bad"}})
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "executors" {
		t.Errorf("bad executor field = %q, want executors", e.Field)
	}
}

func TestPeopleResolverModesAndOrdering(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Mode Org")
	_, rev := f.addMember(org.ID, 1, f.member, "reviewer", 2, false)
	_, rev = f.addMember(org.ID, rev, f.lead, "reviewer", 0, false)
	_, rev = f.addMember(org.ID, rev, f.admin, "reviewer", 1, true)
	_ = rev

	ordered := []string{f.lead.UserID, f.admin.UserID, f.member.UserID}
	cases := []struct {
		mode string
		want []string
	}{
		{shared.BindingModeAll, ordered},
		{shared.BindingModeAny, ordered},
		{shared.BindingModeSequential, ordered},
		{shared.BindingModePrimary, []string{f.admin.UserID}},
	}
	for _, tc := range cases {
		t.Run("binding mode "+tc.mode, func(t *testing.T) {
			binding := f.createBinding(f.projScope, org.ID, "reviewer", tc.mode)
			view, aerr := f.resolveReq(f.h.reqA, "reviewer")
			requireNoServiceError(t, aerr)
			if view.Mode != tc.mode || view.Source != "project" {
				t.Errorf("view mode/source = %q/%q, want %q/project", view.Mode, view.Source, tc.mode)
			}
			if strings.Join(view.Users, ",") != strings.Join(tc.want, ",") {
				t.Errorf("users = %v, want %v", view.Users, tc.want)
			}
			_, aerr = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, binding.ID), binding.Rev)
			requireNoServiceError(t, aerr)
		})
	}

	// A primary binding with no primary member blocks.
	noPrimaryOrg := f.createOrg(f.projScope, "No Primary Org")
	f.addMember(noPrimaryOrg.ID, 1, f.lead, "reviewer", 0, false)
	noPrimaryBinding := f.createBinding(f.projScope, noPrimaryOrg.ID, "reviewer", shared.BindingModePrimary)
	_, aerr := f.resolveReq(f.h.reqA, "reviewer")
	e := requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") || !strings.Contains(e.Message, "主负责人") {
		t.Errorf("no primary message = %q", e.Message)
	}
	_, _ = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, noPrimaryBinding.ID), noPrimaryBinding.Rev)

	// Node configuration overrides the binding mode for the current stage.
	nodeBinding := f.createBinding(f.projScope, org.ID, "reviewer", shared.BindingModePrimary)
	f.gate.cfg = GateConfig{Mode: shared.BindingModeAll}
	nodeView, aerr := f.resolveReq(f.h.reqA, "reviewer")
	requireNoServiceError(t, aerr)
	if nodeView.Mode != shared.BindingModeAll || len(nodeView.Users) != 3 {
		t.Errorf("node mode override = %+v, want mode all with 3 users", nodeView)
	}
	// Node primary mode with several explicit executors is ambiguous.
	f.gate.cfg = GateConfig{Mode: shared.BindingModePrimary}
	_, aerr = f.resolveReq(f.h.reqA, "reviewer", f.lead, f.member)
	e = requireServiceError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "主负责人") {
		t.Errorf("ambiguous explicit primary message = %q", e.Message)
	}
	f.gate.cfg = GateConfig{Mode: shared.BindingModeSequential}
	seqExecutors, aerr := f.resolveReq(f.h.reqA, "reviewer", f.member, f.lead)
	requireNoServiceError(t, aerr)
	if seqExecutors.Mode != shared.BindingModeSequential || len(seqExecutors.Users) != 2 {
		t.Errorf("sequential explicit view = %+v", seqExecutors)
	}
	_, _ = f.svc.ArchiveBinding(f.ctx, f.admin, f.tenantScope, mustUUID(t, nodeBinding.ID), nodeBinding.Rev)
	f.gate.cfg = GateConfig{}
}

func TestPeopleResolverRBACJointCheck(t *testing.T) {
	f := newPeopleFixture(t)
	org := f.createOrg(f.projScope, "Mixed Org")
	_, rev := f.addMember(org.ID, 1, f.member, "gate_reviewer", 0, false)
	_, rev = f.addMember(org.ID, rev, f.guest, "gate_reviewer", 1, false)
	_, rev = f.addMember(org.ID, rev, f.tenantOnly, "gate_reviewer", 2, false)
	_, rev = f.addMember(org.ID, rev, f.member, "acceptance_stage", 0, false)
	_, rev = f.addMember(org.ID, rev, f.guest, "acceptance_stage", 1, false)
	_, rev = f.addMember(org.ID, rev, f.member, "user_final_acceptance", 0, false)
	_, rev = f.addMember(org.ID, rev, f.guest, "user_final_acceptance", 1, false)
	_ = rev
	f.createBinding(f.projScope, org.ID, "gate_reviewer", shared.BindingModeAll)
	f.createBinding(f.projScope, org.ID, "acceptance_stage", shared.BindingModeAll)
	f.createBinding(f.projScope, org.ID, "user_final_acceptance", shared.BindingModeAll)

	// Any candidate without permission blocks the whole resolution.
	_, aerr := f.resolveReq(f.h.reqA, "gate_reviewer")
	e := requireServiceError(t, aerr, 422, CodeRoleForbidden)
	if !strings.Contains(e.Message, "候选人员无权限") {
		t.Errorf("forbidden message = %q, want 候选人员无权限", e.Message)
	}
	audits := f.resolutionAudits(f.h.reqA)
	if len(audits) == 0 {
		t.Fatal("missing forbidden resolution audit")
	}
	last := audits[len(audits)-1]
	if last.Result != "denied" || last.ReasonCode != "candidate_forbidden" {
		t.Errorf("audit result/reason = %q/%q, want denied/candidate_forbidden", last.Result, last.ReasonCode)
	}
	if got, _ := last.Metadata["forbidden_count"].(int); got != 2 {
		t.Errorf("audit forbidden_count = %v, want 2", last.Metadata["forbidden_count"])
	}
	if got, _ := last.Metadata["allow_basis"].(string); got != "blocked" {
		t.Errorf("audit allow_basis = %v, want blocked", last.Metadata["allow_basis"])
	}

	// An explicit executor who lacks permission is blocked too, and an
	// organization membership alone never grants access.
	_, aerr = f.resolveReq(f.h.reqA, "gate_reviewer", f.guest)
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	_, aerr = f.resolveReq(f.h.reqA, "gate_reviewer", f.tenantOnly)
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	allowedExplicit, aerr := f.resolveReq(f.h.reqA, "gate_reviewer", f.member)
	requireNoServiceError(t, aerr)
	if len(allowedExplicit.Users) != 1 || allowedExplicit.Users[0] != f.member.UserID {
		t.Errorf("allowed explicit = %+v", allowedExplicit)
	}

	// Role-based operation mapping: acceptance roles require acceptance.decide
	// and user-final roles require acceptance.user_confirm.
	authzr := f.h.rt.Authorizer()
	allowed, aerr := authzr.CandidateAllowed(f.ctx, f.h.tenantA, f.member.UserID, PermGateVote, f.projScope)
	requireNoServiceError(t, aerr)
	if !allowed {
		t.Error("member should hold gate.vote at project scope")
	}
	allowed, aerr = authzr.CandidateAllowed(f.ctx, f.h.tenantA, f.guest.UserID, PermGateVote, f.projScope)
	requireNoServiceError(t, aerr)
	if allowed {
		t.Error("guest must not hold gate.vote at project scope")
	}
	allowed, aerr = authzr.CandidateAllowed(f.ctx, f.h.tenantA, f.tenantOnly.UserID, PermGateVote, f.projScope)
	requireNoServiceError(t, aerr)
	if allowed {
		t.Error("tenant-only member must not hold gate.vote at project scope")
	}
	f.gate.cfg = GateConfig{Action: PermAcceptanceDecide}
	_, aerr = f.resolveReq(f.h.reqA, "acceptance_stage")
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	acceptOK, aerr := f.resolveReq(f.h.reqA, "acceptance_stage", f.member)
	requireNoServiceError(t, aerr)
	if len(acceptOK.Users) != 1 {
		t.Errorf("acceptance explicit = %+v", acceptOK)
	}
	f.gate.cfg = GateConfig{Action: PermAcceptanceUserConfirm}
	_, aerr = f.resolveReq(f.h.reqA, "user_final_acceptance")
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	userFinal, aerr := f.resolveReq(f.h.reqA, "user_final_acceptance", f.member)
	requireNoServiceError(t, aerr)
	if len(userFinal.Users) != 1 {
		t.Errorf("user final explicit = %+v", userFinal)
	}
	auditUserFinal := f.resolutionAudits(f.h.reqA)
	gotPerm := ""
	for _, rec := range auditUserFinal {
		if rec.ReasonCode == "resolved" {
			gotPerm, _ = rec.Metadata["permission"].(string)
		}
	}
	if gotPerm != string(PermAcceptanceUserConfirm) {
		t.Errorf("user final audit permission = %q, want %q", gotPerm, PermAcceptanceUserConfirm)
	}
	f.gate.cfg = GateConfig{}

	// Deny-wins policy on the candidate blocks resolution.
	f.h.policies.Add(Policy{
		ID: testUUID(t, 801), TenantID: f.h.tenantA, Scope: f.projScope,
		Action: PermGateVote, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectDeny,
	})
	_, aerr = f.resolveReq(f.h.reqA, "gate_reviewer", f.member)
	requireServiceError(t, aerr, 422, CodeRoleForbidden)
	f.h.policies.Replace(nil)

	// A policy store failure stops resolution with an internal error.
	failingAuthz := &Authorizer{
		Directory:    f.h.dir,
		Policies:     failingPolicyStore{},
		Audit:        f.h.audit,
		TenantModeOn: true,
	}
	failingSvc := NewPeopleService(failingAuthz, f.store, nil, f.reqs, func() time.Time { return f.now })
	_, aerr = failingSvc.Resolve(f.ctx, f.member, f.projScope, ResolveRequest{
		Scope: &f.projScope, Req: f.h.reqA, Stage: "S2", Role: "gate_reviewer", Executors: []string{f.member.UserID},
	})
	requireServiceError(t, aerr, 500, CodeInternal)
}

func TestPeopleResolverExemptAndPolicyRev(t *testing.T) {
	f := newPeopleFixture(t)
	f.h.policies.Add(Policy{ID: testUUID(t, 901), TenantID: f.h.tenantA, Scope: f.tenantScope, Action: PermGateVote, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectAllow, Rev: 4})
	f.h.policies.Add(Policy{ID: testUUID(t, 902), TenantID: f.h.tenantA, Scope: f.tenantScope, Action: PermGateRead, SubjectKind: SubjectUser, SubjectID: f.member.UserID, Effect: EffectAllow, Rev: 7})

	// Unmapped role normally blocks.
	_, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireServiceError(t, aerr, 422, CodeRoleUnmapped)

	// Explicit exempt configuration passes without a mapped person and records
	// the allow basis in both the response and the audit event.
	f.gate.cfg = GateConfig{Exempt: true, Mode: shared.BindingModeSequential}
	exempt, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireNoServiceError(t, aerr)
	if !exempt.Exempt || exempt.AllowBasis != "exempt" || exempt.Source != "exempt" ||
		exempt.Mode != shared.BindingModeSequential || exempt.BlockedReason != nil ||
		len(exempt.Users) != 0 || exempt.PolicyRev != 7 {
		t.Errorf("exempt view = %+v", exempt)
	}
	audits := f.resolutionAudits(f.h.reqA)
	if len(audits) == 0 {
		t.Fatal("missing exempt resolution audit")
	}
	last := audits[len(audits)-1]
	if last.Result != "allowed" || last.ReasonCode != "exempt" {
		t.Errorf("exempt audit = %q/%q, want allowed/exempt", last.Result, last.ReasonCode)
	}
	if got, _ := last.Metadata["allow_basis"].(string); got != "exempt" {
		t.Errorf("exempt audit allow_basis = %v, want exempt", last.Metadata["allow_basis"])
	}
	if got, _ := last.Metadata["exempt"].(bool); !got {
		t.Errorf("exempt audit exempt = %v, want true", last.Metadata["exempt"])
	}
	if got, _ := last.Metadata["source"].(string); got != "exempt" {
		t.Errorf("exempt audit source = %v, want exempt", last.Metadata["source"])
	}
	if got, _ := last.Metadata["resolver"].(string); got != "gate_config" {
		t.Errorf("exempt audit resolver = %v, want gate_config", last.Metadata["resolver"])
	}

	// Invalid node mode and gate config errors fail closed.
	f.gate.cfg = GateConfig{Mode: "bogus"}
	_, aerr = f.resolveReq(f.h.reqA, "tech_manager")
	requireServiceError(t, aerr, 500, CodeInternal)
	f.gate.cfg = GateConfig{}
	f.gate.err = ErrInternal()
	_, aerr = f.resolveReq(f.h.reqA, "tech_manager")
	requireServiceError(t, aerr, 500, CodeInternal)
	f.gate.err = nil

	// Non-exempt resolution reports the tenant policy revision and records the
	// resolution metadata without leaking request bodies.
	org := f.createOrg(f.projScope, "Audit Org")
	f.addMember(org.ID, 1, f.member, "tech_manager", 0, false)
	f.createBinding(f.projScope, org.ID, "tech_manager", shared.BindingModeAny)
	view, aerr := f.resolveReq(f.h.reqA, "tech_manager")
	requireNoServiceError(t, aerr)
	if view.PolicyRev != 7 || view.Mode != shared.BindingModeAny || view.Source != "project" || view.AllowBasis != "resolved" || view.Exempt {
		t.Errorf("resolved view = %+v", view)
	}
	audits = f.resolutionAudits(f.h.reqA)
	last = audits[len(audits)-1]
	if last.Result != "allowed" || last.ReasonCode != "resolved" || last.Action != string(PermBindingRead) {
		t.Errorf("resolved audit = %+v", last)
	}
	for key, want := range map[string]any{
		"allow_basis": "resolved",
		"source":      "project",
		"resolver":    "binding",
		"mode":        shared.BindingModeAny,
		"role":        "tech_manager",
		"stage":       "S2",
		"permission":  string(PermGateVote),
	} {
		if got := last.Metadata[key]; got != want {
			t.Errorf("audit metadata %s = %v, want %v", key, got, want)
		}
	}
	users, ok := last.Metadata["users"].([]string)
	if !ok || len(users) != 1 || users[0] != f.member.UserID {
		t.Errorf("audit metadata users = %v, want [%s]", last.Metadata["users"], f.member.UserID)
	}
	if got, _ := last.Metadata["policy_rev"].(int64); got != 7 {
		t.Errorf("audit metadata policy_rev = %v, want 7", last.Metadata["policy_rev"])
	}
	if _, exists := last.Metadata["exempt_flags"]; exists {
		t.Error("unexpected audit metadata key")
	}
}
