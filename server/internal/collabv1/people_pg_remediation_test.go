package collabv1

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func TestPeopleIntegrationPGArchiveBindingConcurrency(t *testing.T) {
	pool, ctx := newPeoplePGPool(t)
	store := NewPGPeopleStore(pool)
	tenant := mustUUID(t, uuid.NewString())
	actor := mustUUID(t, uuid.NewString())
	wsID := mustUUID(t, uuid.NewString())
	projID := mustUUID(t, uuid.NewString())
	scope := Scope{Kind: ScopeKindProject, TenantID: tenant.String(), WorkspaceID: wsID.String(), ProjectID: projID.String()}
	sharedScope, aerr := sharedScopeFromContract(scope)
	requireNoServiceError(t, aerr)
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	makeOrg := func(name string, rev int64) shared.Org {
		meta := testPeopleMeta(t, tenant, sharedScope, actor, now, rev)
		meta.ID = uuid.New()
		org := shared.Org{RecordMeta: meta, Name: name, State: shared.RecordStateActive}
		saved, aerr := store.CreateOrg(ctx, org)
		if aerr != nil {
			t.Fatalf("CreateOrg: %+v", aerr)
		}
		return saved
	}
	makeBinding := func(orgID uuid.UUID, role string) shared.Binding {
		meta := testPeopleMeta(t, tenant, sharedScope, actor, now, 1)
		meta.ID = uuid.New()
		return shared.Binding{RecordMeta: meta, OrgID: orgID, Role: role, Mode: shared.BindingModeAll, State: shared.RecordStateActive}
	}
	assertNoDangling := func() {
		t.Helper()
		var count int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FROM collab.binding b
			JOIN collab.org o ON o.tenant_id = b.tenant_id AND o.id = b.org_id
			WHERE b.tenant_id = $1::uuid AND b.state = 'active' AND o.state = 'archived'`, uuidArg(tenant)).Scan(&count); err != nil {
			t.Fatalf("query dangling bindings: %v", err)
		}
		if count != 0 {
			t.Fatalf("found %d active bindings on archived organizations", count)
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

	// Archive vs create binding on the same organization.
	for i := 0; i < 15; i++ {
		org := makeOrg("PG Race Org", 1)
		binding := makeBinding(org.ID, fmt.Sprintf("race_role_%d", i))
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
		if createErr != nil {
			if createErr.Code != CodeInvalidField {
				t.Fatalf("create race error = %+v", createErr)
			}
			if !strings.Contains(createErr.Message, "archived") {
				t.Fatalf("create race message = %q", createErr.Message)
			}
		}
		assertNoDangling()
	}

	// Rebind to a target organization concurrent with archiving that target.
	for i := 0; i < 15; i++ {
		orgA := makeOrg("PG Race Org A", 1)
		orgB := makeOrg("PG Race Org B", 1)
		binding := makeBinding(orgA.ID, fmt.Sprintf("rebind_role_%d", i))
		if _, aerr := store.CreateBinding(ctx, binding); aerr != nil {
			t.Fatalf("seed binding: %+v", aerr)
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
		if updateErr != nil {
			if updateErr.Code != CodeInvalidField || !strings.Contains(updateErr.Message, "archived") {
				t.Fatalf("rebind error = %+v", updateErr)
			}
		}
		assertNoDangling()
	}

	// Moving a binding away from an organization concurrent with archive of
	// the old organization must never leave a dangling active binding.
	for i := 0; i < 15; i++ {
		orgA := makeOrg("PG Race Old Org", 1)
		orgB := makeOrg("PG Race New Org", 1)
		binding := makeBinding(orgA.ID, fmt.Sprintf("move_role_%d", i))
		if _, aerr := store.CreateBinding(ctx, binding); aerr != nil {
			t.Fatalf("seed binding: %+v", aerr)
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
		assertNoDangling()
	}

	// Explicit archive rejection with an active binding, then archive succeeds
	// after the binding is archived.
	org := makeOrg("PG Archive Guard Org", 1)
	binding := makeBinding(org.ID, "guard_role")
	savedBinding, aerr := store.CreateBinding(ctx, binding)
	requireNoServiceError(t, aerr)
	_, aerr = store.ArchiveOrg(ctx, org.ID, tenant, actor, now, 1)
	e := peoplePGExpectError(t, aerr, 409, CodeRevConflict)
	if !strings.Contains(e.Message, "active binding") {
		t.Errorf("archive active binding message = %q", e.Message)
	}
	if _, aerr := store.ArchiveBinding(ctx, savedBinding.ID, tenant, actor, now, savedBinding.Rev); aerr != nil {
		t.Fatalf("ArchiveBinding: %+v", aerr)
	}
	archived, aerr := store.ArchiveOrg(ctx, org.ID, tenant, actor, now, 1)
	requireNoServiceError(t, aerr)
	if archived.State != shared.RecordStateArchived || archived.Rev != 2 {
		t.Fatalf("archived org = %+v", archived)
	}
	assertNoDangling()
}

func TestPeopleIntegrationPGNominationsAndIsolation(t *testing.T) {
	pool, ctx := newPeoplePGPool(t)
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)
	tenant := uuid.NewString()
	ws := uuid.NewString()
	proj := uuid.NewString()
	adminID := uuid.NewString()
	memberID := uuid.NewString()
	leadID := uuid.NewString()
	guestID := uuid.NewString()
	scope := Scope{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: proj}

	dir := NewMemoryDirectory()
	dir.AddTenant(TenantRecord{ID: tenant})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: adminID, Role: "admin"})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: memberID, Role: "member"})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: leadID, Role: "member"})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: guestID, Role: "guest"})
	dir.AddWorkspace(WorkspaceRecord{ID: ws, TenantID: tenant})
	dir.AddWorkspaceMember(ws, adminID, "owner")
	dir.AddWorkspaceMember(ws, memberID, "member")
	dir.AddWorkspaceMember(ws, leadID, "member")
	dir.AddWorkspaceMember(ws, guestID, "guest")
	dir.AddProject(ProjectRecord{ID: proj, WorkspaceID: ws, TenantID: tenant, Visibility: "members"})
	for _, u := range []string{adminID, memberID, leadID, guestID} {
		dir.AddProjectMember(proj, u)
	}
	audit := NewMemoryAuditSink()
	policies := NewMemoryPolicyStore()
	authzr := &Authorizer{Directory: dir, Policies: policies, Audit: audit, TenantModeOn: true, Now: func() time.Time { return now }}
	store := NewPGPeopleStore(pool)
	reqs := newStubRequirements()
	svc := NewPeopleService(authzr, store, nil, reqs, func() time.Time { return now })
	admin := peoplePGIdentity(tenant, adminID)
	member := peoplePGIdentity(tenant, memberID)

	org, aerr := svc.CreateOrg(ctx, admin, scope, OrgCreateRequest{Scope: &scope, Name: "PG Nomination Org"})
	requireNoServiceError(t, aerr)
	for i, user := range []string{adminID} {
		_, aerr = svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{User: user, Role: "tech_manager", Rank: intPtr(i)}, org.Rev)
		requireNoServiceError(t, aerr)
	}
	org, aerr = svc.GetOrg(ctx, admin, scope, mustUUID(t, org.ID))
	requireNoServiceError(t, aerr)
	_, aerr = svc.CreateBinding(ctx, admin, scope, BindingCreateRequest{Scope: &scope, Org: org.ID, Role: "tech_manager", Mode: shared.BindingModeAll})
	requireNoServiceError(t, aerr)

	reqID := uuid.NewString()
	reqUUID := mustUUID(t, reqID)
	reqs.add(reqUUID, scope, "draft", 5, true)

	initial, aerr := svc.GetNominations(ctx, member, scope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if initial.Rev != 0 || len(initial.Users) != 0 || initial.Role != "tech_manager" {
		t.Fatalf("initial PG nomination set = %+v", initial)
	}

	ordered := []string{leadID, memberID}
	view, aerr := svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &ordered}, 0)
	requireNoServiceError(t, aerr)
	if view.Rev != 1 || strings.Join(view.Users, ",") != strings.Join(ordered, ",") {
		t.Fatalf("created PG nomination set = %+v", view)
	}
	var activeCount int
	var distinctPositions int
	if err := pool.QueryRow(ctx, `
		SELECT count(*), count(DISTINCT position) FROM collab.nomination
		WHERE tenant_id = $1::uuid AND req_id = $2::uuid AND role = 'tech_manager' AND state = 'active'`, uuidArg(mustUUID(t, tenant)), uuidArg(reqUUID)).Scan(&activeCount, &distinctPositions); err != nil {
		t.Fatalf("query nomination rows: %v", err)
	}
	if activeCount != 2 || distinctPositions != 2 {
		t.Fatalf("PG active nomination rows count=%d positions=%d", activeCount, distinctPositions)
	}

	// Resolve uses persisted nominations in order.
	resolved, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager"})
	requireNoServiceError(t, aerr)
	if resolved.Source != "requirement" || strings.Join(resolved.Users, ",") != strings.Join(ordered, ",") {
		t.Fatalf("PG nomination resolve = %+v", resolved)
	}

	// Concurrent replacements with the same expected revision: one succeeds
	// and one conflicts; no partial rows remain.
	reqs.set(RequirementInfo{ID: reqUUID, Scope: scope, State: "draft", Rev: 5, Editable: true})
	candidates := [][]string{{leadID}, {memberID}}
	var wg sync.WaitGroup
	results := make([]NominationSetView, 2)
	errs := make([]*Error, 2)
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			users := candidates[i]
			results[i], errs[i] = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &users}, 1)
		}()
	}
	close(start)
	wg.Wait()
	successIdx, conflictIdx := -1, -1
	for i := 0; i < 2; i++ {
		if errs[i] == nil {
			successIdx = i
		} else if errs[i].Code == CodeRevConflict {
			conflictIdx = i
		}
	}
	if successIdx < 0 || conflictIdx < 0 {
		t.Fatalf("concurrent nomination PUT results: views=%+v errs=%+v", results, errs)
	}
	if results[successIdx].Rev != 2 || len(results[successIdx].Users) != 1 {
		t.Fatalf("concurrent winner = %+v", results[successIdx])
	}
	got, aerr := svc.GetNominations(ctx, member, scope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 2 || len(got.Users) != 1 || got.Users[0] != candidates[successIdx][0] {
		t.Fatalf("state after concurrent PUT = %+v, winner=%+v", got, results[successIdx])
	}

	// Transaction-time revalidation rolls back all row changes when the
	// requirement becomes non-editable inside the store callback.
	baseCalls := reqs.callCount()
	reqs.setTransform(func(call int, info RequirementInfo) (RequirementInfo, *Error) {
		if call >= baseCalls+2 {
			info.Editable = false
		}
		return info, nil
	})
	proposed := []string{adminID}
	_, aerr = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &proposed}, 2)
	e := requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("tx rollback field = %q, want state", e.Field)
	}
	reqs.setTransform(nil)
	got, aerr = svc.GetNominations(ctx, member, scope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 2 || len(got.Users) != 1 || got.Users[0] != candidates[successIdx][0] {
		t.Fatalf("failed tx changed PG state: %+v", got)
	}

	// Clearing archives rows, preserves revision and falls back to binding.
	empty := []string{}
	view, aerr = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &empty}, 2)
	requireNoServiceError(t, aerr)
	if view.Rev != 3 || len(view.Users) != 0 {
		t.Fatalf("PG cleared set = %+v", view)
	}
	var archivedRows, activeRows int
	if err := pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'archived'), count(*) FILTER (WHERE state = 'active')
		FROM collab.nomination WHERE tenant_id = $1::uuid AND req_id = $2::uuid AND role = 'tech_manager'`,
		uuidArg(mustUUID(t, tenant)), uuidArg(reqUUID)).Scan(&archivedRows, &activeRows); err != nil {
		t.Fatalf("query cleared nomination rows: %v", err)
	}
	if activeRows != 0 || archivedRows == 0 {
		t.Fatalf("cleared PG nomination rows active=%d archived=%d", activeRows, archivedRows)
	}
	got, aerr = svc.GetNominations(ctx, member, scope, reqUUID, "tech_manager")
	requireNoServiceError(t, aerr)
	if got.Rev != 3 || len(got.Users) != 0 {
		t.Fatalf("PG read after clear = %+v", got)
	}
	fallback, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager"})
	requireNoServiceError(t, aerr)
	if fallback.Source != "project" || len(fallback.Users) != 1 || fallback.Users[0] != adminID {
		t.Fatalf("PG resolution after clear = %+v", fallback)
	}
	view, aerr = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &empty}, 3)
	requireNoServiceError(t, aerr)
	if view.Rev != 4 {
		t.Fatalf("PG second clear rev = %d, want 4", view.Rev)
	}

	// Audit records exist for successful replacements only.
	var nomAudits int
	for _, rec := range audit.Records() {
		if rec.Action == string(PermRequirementUpdate) && rec.TargetType == "requirement" && rec.TargetID == reqID && rec.ReasonCode == "nominations_replaced" {
			nomAudits++
		}
	}
	if nomAudits != 4 {
		t.Fatalf("PG nomination update audit count = %d, want 4", nomAudits)
	}

	// Missing reader fails closed; scope isolation and not-editable validation.
	noReqSvc := NewPeopleService(authzr, store, nil, nil, func() time.Time { return now })
	_, aerr = noReqSvc.GetNominations(ctx, member, scope, reqUUID, "tech_manager")
	requireServiceError(t, aerr, 500, CodeInternal)
	_, aerr = noReqSvc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager"})
	requireServiceError(t, aerr, 500, CodeInternal)
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: tenant, WorkspaceID: ws}
	_, aerr = svc.GetNominations(ctx, member, wsScope, reqUUID, "tech_manager")
	requireServiceError(t, aerr, 422, CodeScopeMismatch)
	reqs.set(RequirementInfo{ID: reqUUID, Scope: scope, State: "draft", Rev: 5, Editable: false})
	_, aerr = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &proposed}, 4)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("non-editable PG field = %q, want state", e.Field)
	}
	reqs.set(RequirementInfo{ID: reqUUID, Scope: scope, State: "draft", Rev: 5, Editable: true})
	_, aerr = svc.PutNominations(ctx, member, scope, reqUUID, "tech_manager", NominationPutRequest{Users: &[]string{uuid.NewString()}}, 4)
	e = requireServiceError(t, aerr, 400, CodeInvalidField)
	if e.Field != "users" {
		t.Errorf("inactive user PG field = %q, want users", e.Field)
	}
}
