package collabv1

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func peoplePGTestDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run people integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing destructive people integration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

func newPeoplePGPool(t *testing.T) (*pgxpool.Pool, context.Context) {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, peoplePGTestDatabaseURL(t))
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}
	dropPeoplePGSchema(t, pool)
	t.Cleanup(func() { dropPeoplePGSchema(t, pool) })
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("apply v01 migrations: %v", err)
	}
	return pool, ctx
}

func dropPeoplePGSchema(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS collab CASCADE"); err != nil {
		t.Fatalf("drop collab schema: %v", err)
	}
}

func peoplePGExpectError(t *testing.T, aerr *Error, status int, code string) *Error {
	t.Helper()
	if aerr == nil {
		t.Fatalf("expected error %d/%s, got nil", status, code)
	}
	if aerr.Status != status || aerr.Code != code {
		t.Fatalf("error = %d/%s (%s), want %d/%s", aerr.Status, aerr.Code, aerr.Message, status, code)
	}
	return aerr
}

func peoplePGIdentity(tenantID, userID string) Identity {
	return Identity{
		TenantID:        tenantID,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       "user",
		Source:          "jwt",
		CredentialType:  "session_bearer",
	}
}

func peoplePGAuditForRequest(records []AuditRecord, reqID string) []AuditRecord {
	out := make([]AuditRecord, 0, len(records))
	for _, rec := range records {
		if rec.TargetID == reqID && rec.Action == "binding.read" {
			out = append(out, rec)
		}
	}
	return out
}

func TestPeopleIntegrationPGStoreResolverAndTransactions(t *testing.T) {
	pool, ctx := newPeoplePGPool(t)
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)

	tenantA := uuid.NewString()
	wsA := uuid.NewString()
	projA := uuid.NewString()
	adminA := uuid.NewString()
	memberA := uuid.NewString()
	guestA := uuid.NewString()
	extraA := uuid.NewString()

	scope := Scope{Kind: ScopeKindProject, TenantID: tenantA, WorkspaceID: wsA, ProjectID: projA}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		t.Fatalf("convert scope: %+v", aerr)
	}
	tenantUUID, _ := uuid.Parse(tenantA)
	adminUUID, _ := uuid.Parse(adminA)
	memberUUID, _ := uuid.Parse(memberA)
	guestUUID, _ := uuid.Parse(guestA)
	extraUUID, _ := uuid.Parse(extraA)

	dir := NewMemoryDirectory()
	dir.AddTenant(TenantRecord{ID: tenantA})
	dir.AddMembership(MembershipRecord{TenantID: tenantA, UserID: adminA, Role: "admin"})
	dir.AddMembership(MembershipRecord{TenantID: tenantA, UserID: memberA, Role: "member"})
	dir.AddMembership(MembershipRecord{TenantID: tenantA, UserID: guestA, Role: "guest"})
	dir.AddMembership(MembershipRecord{TenantID: tenantA, UserID: extraA, Role: "member"})
	dir.AddWorkspace(WorkspaceRecord{ID: wsA, TenantID: tenantA})
	dir.AddWorkspaceMember(wsA, adminA, "owner")
	dir.AddWorkspaceMember(wsA, memberA, "member")
	dir.AddWorkspaceMember(wsA, guestA, "guest")
	dir.AddWorkspaceMember(wsA, extraA, "member")
	dir.AddProject(ProjectRecord{ID: projA, WorkspaceID: wsA, TenantID: tenantA, Visibility: "members"})
	for _, u := range []string{adminA, memberA, guestA, extraA} {
		dir.AddProjectMember(projA, u)
	}

	audit := NewMemoryAuditSink()
	policies := NewMemoryPolicyStore()
	authz := &Authorizer{
		Directory:    dir,
		Policies:     policies,
		Audit:        audit,
		TenantModeOn: true,
		Now:          func() time.Time { return now },
	}
	store := NewPGPeopleStore(pool)
	reqs := newStubRequirements()
	svc := NewPeopleService(authz, store, nil, reqs, func() time.Time { return now })
	admin := peoplePGIdentity(tenantA, adminA)
	member := peoplePGIdentity(tenantA, memberA)

	// ---- organization create, update CAS and persisted snapshots ----
	org, aerr := svc.CreateOrg(ctx, admin, scope, OrgCreateRequest{Scope: &scope, Name: "Delivery Org"})
	if aerr != nil {
		t.Fatalf("CreateOrg: %+v", aerr)
	}
	if org.Rev != 1 || org.State != shared.RecordStateActive || org.Name != "Delivery Org" {
		t.Fatalf("created org = %+v", org)
	}
	var dbName, dbState, dbKind string
	var dbRev int64
	if err := pool.QueryRow(ctx, `SELECT name, state, rev, scope_kind FROM collab.org WHERE id = $1::uuid`, org.ID).Scan(&dbName, &dbState, &dbRev, &dbKind); err != nil {
		t.Fatalf("query created org row: %v", err)
	}
	if dbName != "Delivery Org" || dbState != "active" || dbRev != 1 || dbKind != "project" {
		t.Fatalf("org row snapshot = %q/%q/%d/%q", dbName, dbState, dbRev, dbKind)
	}
	t.Logf("DB snapshot after CreateOrg: org=%s name=%q state=%s rev=%d scope_kind=%s", org.ID, dbName, dbState, dbRev, dbKind)

	_, aerr = svc.UpdateOrg(ctx, admin, scope, mustUUID(t, org.ID), OrgPatchRequest{Name: strPtr("Stale Update")}, 99)
	peoplePGExpectError(t, aerr, 409, CodeRevConflict)
	if err := pool.QueryRow(ctx, `SELECT name, rev FROM collab.org WHERE id = $1::uuid`, org.ID).Scan(&dbName, &dbRev); err != nil {
		t.Fatalf("query org after stale update: %v", err)
	}
	if dbName != "Delivery Org" || dbRev != 1 {
		t.Fatalf("stale update changed row: name=%q rev=%d", dbName, dbRev)
	}
	updatedOrg, aerr := svc.UpdateOrg(ctx, admin, scope, mustUUID(t, org.ID), OrgPatchRequest{Name: strPtr("Core Delivery Org")}, 1)
	if aerr != nil {
		t.Fatalf("UpdateOrg: %+v", aerr)
	}
	if updatedOrg.Rev != 2 || updatedOrg.Name != "Core Delivery Org" {
		t.Fatalf("updated org = %+v", updatedOrg)
	}

	// ---- members: unique constraints, partial-primary index and rollback ----
	memberView, aerr := svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{
		User: memberA, Role: "tech_manager", Rank: intPtr(2), Primary: boolPtr(true),
	}, 2)
	if aerr != nil {
		t.Fatalf("AddMember memberA: %+v", aerr)
	}
	if memberView.Rev != 3 || memberView.Primary != true || memberView.Rank != 2 {
		t.Fatalf("member view = %+v", memberView)
	}
	guestView, aerr := svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{
		User: guestA, Role: "tech_manager", Rank: intPtr(3),
	}, 3)
	if aerr != nil {
		t.Fatalf("AddMember guestA: %+v", aerr)
	}
	if guestView.Rev != 4 {
		t.Fatalf("guest view = %+v", guestView)
	}

	// Duplicate (org, user, role) hits org_member_user_role_unique.
	_, aerr = svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{
		User: memberA, Role: "tech_manager",
	}, 4)
	e := peoplePGExpectError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Fatalf("duplicate member field = %q, want role", e.Field)
	}
	// A second primary for the same org role hits org_member_primary_idx.
	_, aerr = svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{
		User: extraA, Role: "tech_manager", Primary: boolPtr(true),
	}, 4)
	e = peoplePGExpectError(t, aerr, 400, CodeInvalidField)
	if e.Field != "primary" {
		t.Fatalf("second primary field = %q, want primary", e.Field)
	}
	// Both failed inserts rolled back: no extra rows and the org rev is unchanged.
	var memberCount int
	var orgRev int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.org_member WHERE org_id = $1::uuid`, org.ID).Scan(&memberCount); err != nil {
		t.Fatalf("count members: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT rev FROM collab.org WHERE id = $1::uuid`, org.ID).Scan(&orgRev); err != nil {
		t.Fatalf("read org rev: %v", err)
	}
	if memberCount != 2 || orgRev != 4 {
		t.Fatalf("state after failed member inserts: count=%d rev=%d, want 2/4", memberCount, orgRev)
	}
	t.Logf("DB snapshot after failed duplicate/primary inserts: member_count=%d org_rev=%d (unchanged)", memberCount, orgRev)

	// Update rank and delete guest -> org rev 6.
	patchedMember, aerr := svc.PatchMember(ctx, admin, scope, mustUUID(t, org.ID), memberUUID, "tech_manager", MemberPatchRequest{Rank: intPtr(10)}, 4)
	if aerr != nil {
		t.Fatalf("PatchMember: %+v", aerr)
	}
	if patchedMember.Rank != 10 || patchedMember.Rev != 5 {
		t.Fatalf("patched member = %+v", patchedMember)
	}
	orgAfterDelete, aerr := svc.DeleteMember(ctx, admin, scope, mustUUID(t, org.ID), guestUUID, "tech_manager", 5)
	if aerr != nil {
		t.Fatalf("DeleteMember: %+v", aerr)
	}
	if orgAfterDelete.Rev != 6 {
		t.Fatalf("org rev after delete = %d, want 6", orgAfterDelete.Rev)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.org_member WHERE org_id = $1::uuid`, org.ID).Scan(&memberCount); err != nil {
		t.Fatalf("count members after delete: %v", err)
	}
	if memberCount != 1 {
		t.Fatalf("member count after delete = %d, want 1", memberCount)
	}

	// ---- binding create constraints, CAS update and archive ----
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: tenantA, WorkspaceID: wsA}
	_, aerr = svc.CreateBinding(ctx, admin, wsScope, BindingCreateRequest{
		Scope: &wsScope, Org: org.ID, Role: "tech_manager",
	})
	peoplePGExpectError(t, aerr, 422, CodeScopeMismatch)

	binding, aerr := svc.CreateBinding(ctx, admin, scope, BindingCreateRequest{
		Scope: &scope, Org: org.ID, Role: "tech_manager",
	})
	if aerr != nil {
		t.Fatalf("CreateBinding: %+v", aerr)
	}
	if binding.Mode != shared.BindingModeAll || binding.Rev != 1 || binding.State != shared.RecordStateActive {
		t.Fatalf("binding = %+v", binding)
	}
	var storedOrgID, storedRole, storedMode, storedState string
	var bindingRev int64
	if err := pool.QueryRow(ctx, `SELECT org_id::text, role, mode, state, rev FROM collab.binding WHERE id = $1::uuid`, binding.ID).Scan(&storedOrgID, &storedRole, &storedMode, &storedState, &bindingRev); err != nil {
		t.Fatalf("query binding row: %v", err)
	}
	if storedOrgID != org.ID || storedRole != "tech_manager" || storedMode != "all" || storedState != "active" || bindingRev != 1 {
		t.Fatalf("binding row snapshot = %s/%s/%s/%s/%d", storedOrgID, storedRole, storedMode, storedState, bindingRev)
	}
	t.Logf("DB snapshot after CreateBinding: binding=%s org=%s role=%s mode=%s state=%s rev=%d", binding.ID, storedOrgID, storedRole, storedMode, storedState, bindingRev)
	_, aerr = svc.CreateBinding(ctx, admin, scope, BindingCreateRequest{
		Scope: &scope, Org: org.ID, Role: "tech_manager", Mode: shared.BindingModePrimary,
	})
	e = peoplePGExpectError(t, aerr, 400, CodeInvalidField)
	if e.Field != "role" {
		t.Fatalf("duplicate binding field = %q, want role", e.Field)
	}
	var bindingCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.binding WHERE tenant_id = $1::uuid`, tenantA).Scan(&bindingCount); err != nil {
		t.Fatalf("count bindings: %v", err)
	}
	if bindingCount != 1 {
		t.Fatalf("binding count after duplicate = %d, want 1", bindingCount)
	}
	listedOrgs, orgCursor, aerr := svc.ListOrgs(ctx, admin, scope, OrgListQuery{}, Page{Limit: 10})
	if aerr != nil {
		t.Fatalf("ListOrgs: %+v", aerr)
	}
	if len(listedOrgs) != 1 || listedOrgs[0].ID != org.ID || orgCursor != "" {
		t.Fatalf("listed orgs = %+v cursor=%q", listedOrgs, orgCursor)
	}
	listedBindings, bindingCursor, aerr := svc.ListBindings(ctx, admin, scope, BindingListQuery{Role: "tech_manager"}, Page{Limit: 10})
	if aerr != nil {
		t.Fatalf("ListBindings: %+v", aerr)
	}
	if len(listedBindings) != 1 || listedBindings[0].ID != binding.ID || bindingCursor != "" {
		t.Fatalf("listed bindings = %+v cursor=%q", listedBindings, bindingCursor)
	}

	// ---- resolution over persisted data ----
	reqID := uuid.NewString()
	reqs.add(mustUUID(t, reqID), scope, "draft", 1, true)
	resolved, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager",
	})
	if aerr != nil {
		t.Fatalf("Resolve bound org: %+v", aerr)
	}
	if len(resolved.Users) != 1 || resolved.Users[0] != memberA || resolved.Source != "project" ||
		resolved.Mode != "all" || resolved.AllowBasis != "resolved" || resolved.Exempt || resolved.BlockedReason != nil {
		t.Fatalf("resolved view = %+v", resolved)
	}
	t.Logf("Resolve response: users=%v source=%s mode=%s policy_rev=%d exempt=%v allow_basis=%s", resolved.Users, resolved.Source, resolved.Mode, resolved.PolicyRev, resolved.Exempt, resolved.AllowBasis)
	resolvedAudits := peoplePGAuditForRequest(audit.Records(), reqID)
	if len(resolvedAudits) != 1 {
		t.Fatalf("resolution audits = %d, want 1", len(resolvedAudits))
	}
	lastAudit := resolvedAudits[0]
	if lastAudit.Result != "success" || lastAudit.ReasonCode != "resolved" || lastAudit.TargetType != "requirement" {
		t.Fatalf("resolution audit = %+v", lastAudit)
	}
	if got, _ := lastAudit.Metadata["source"].(string); got != "project" {
		t.Errorf("audit source = %v", lastAudit.Metadata["source"])
	}
	if got, _ := lastAudit.Metadata["resolver"].(string); got != "binding" {
		t.Errorf("audit resolver = %v", lastAudit.Metadata["resolver"])
	}
	if got, _ := lastAudit.Metadata["allow_basis"].(string); got != "resolved" {
		t.Errorf("audit allow_basis = %v", lastAudit.Metadata["allow_basis"])
	}
	if users, _ := lastAudit.Metadata["users"].([]string); len(users) != 1 || users[0] != memberA {
		t.Errorf("audit users = %#v", lastAudit.Metadata["users"])
	}

	// Explicit executors take priority over the binding, and an explicit
	// candidate without permission blocks with ROLE_FORBIDDEN.
	explicit, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager", Executors: []string{memberA},
	})
	if aerr != nil {
		t.Fatalf("Resolve explicit executor: %+v", aerr)
	}
	if len(explicit.Users) != 1 || explicit.Users[0] != memberA || explicit.Source != "requirement" || explicit.Mode != "all" {
		t.Fatalf("explicit resolution = %+v", explicit)
	}
	explicitPerm, aerr := svc.ResolveForPermission(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager", Executors: []string{memberA},
	}, PermGateVote)
	if aerr != nil {
		t.Fatalf("ResolveForPermission: %+v", aerr)
	}
	if len(explicitPerm.Users) != 1 || explicitPerm.Users[0] != memberA || explicitPerm.Source != "requirement" {
		t.Fatalf("explicit permission resolution = %+v", explicitPerm)
	}
	_, aerr = svc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager", Executors: []string{guestA},
	})
	peoplePGExpectError(t, aerr, 422, CodeRoleForbidden)
	audits := peoplePGAuditForRequest(audit.Records(), reqID)
	if len(audits) < 2 {
		t.Fatalf("missing forbidden audit; audits = %d", len(audits))
	}
	forbiddenAudit := audits[len(audits)-1]
	if forbiddenAudit.Result != "denied" || forbiddenAudit.ReasonCode != "candidate_forbidden" {
		t.Fatalf("forbidden audit = %+v", forbiddenAudit)
	}
	if got, _ := forbiddenAudit.Metadata["forbidden_count"].(int); got != 1 {
		t.Errorf("forbidden count audit = %v, want 1", forbiddenAudit.Metadata["forbidden_count"])
	}

	// Requirement nominations have priority over scope bindings.
	reqNom := uuid.NewString()
	reqNomUUID, _ := uuid.Parse(reqNom)
	reqs.add(reqNomUUID, scope, "draft", 1, true)
	nomMeta, err := shared.NewRecordMeta(tenantUUID, sharedScope, adminUUID, now)
	if err != nil {
		t.Fatalf("nomination meta: %v", err)
	}
	if _, aerr := store.CreateNomination(ctx, shared.Nomination{
		RecordMeta: nomMeta, ReqID: reqNomUUID, Role: "tech_manager", UserID: memberUUID,
		State: shared.RecordStateActive, Position: 0,
	}); aerr != nil {
		t.Fatalf("CreateNomination: %+v", aerr)
	}
	nomResolved, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqNom, Stage: "S2", Role: "tech_manager",
	})
	if aerr != nil {
		t.Fatalf("Resolve nomination: %+v", aerr)
	}
	if len(nomResolved.Users) != 1 || nomResolved.Users[0] != memberA || nomResolved.Source != "requirement" {
		t.Fatalf("nomination resolution = %+v", nomResolved)
	}
	nomAudits := peoplePGAuditForRequest(audit.Records(), reqNom)
	if len(nomAudits) != 1 || nomAudits[0].ReasonCode != "resolved" {
		t.Fatalf("nomination audits = %+v", nomAudits)
	}
	if got, _ := nomAudits[0].Metadata["resolver"].(string); got != "nomination" {
		t.Errorf("nomination resolver audit = %v, want nomination", got)
	}

	// Binding CAS update, archive and unmapped resolution.
	_, aerr = svc.UpdateBinding(ctx, admin, scope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("sequential")}, 99)
	peoplePGExpectError(t, aerr, 409, CodeRevConflict)
	patchedBinding, aerr := svc.UpdateBinding(ctx, admin, scope, mustUUID(t, binding.ID), BindingPatchRequest{Mode: strPtr("sequential")}, 1)
	if aerr != nil {
		t.Fatalf("UpdateBinding: %+v", aerr)
	}
	if patchedBinding.Mode != shared.BindingModeSequential || patchedBinding.Rev != 2 {
		t.Fatalf("patched binding = %+v", patchedBinding)
	}
	archived, aerr := svc.ArchiveBinding(ctx, admin, scope, mustUUID(t, binding.ID), 2)
	if aerr != nil {
		t.Fatalf("ArchiveBinding: %+v", aerr)
	}
	if archived.State != shared.RecordStateArchived || archived.Rev != 3 {
		t.Fatalf("archived binding = %+v", archived)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev FROM collab.binding WHERE id = $1::uuid`, binding.ID).Scan(&storedState, &bindingRev); err != nil {
		t.Fatalf("query archived binding: %v", err)
	}
	if storedState != "archived" || bindingRev != 3 {
		t.Fatalf("archived binding row = %q/%d", storedState, bindingRev)
	}
	t.Logf("DB snapshot after ArchiveBinding: binding=%s state=%s rev=%d", binding.ID, storedState, bindingRev)
	_, aerr = svc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager",
	})
	e = peoplePGExpectError(t, aerr, 422, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped message = %q", e.Message)
	}

	// ---- transaction rollback on a mid-transaction failure ----
	rollbackOrg, aerr := svc.CreateOrg(ctx, admin, scope, OrgCreateRequest{Scope: &scope, Name: "Rollback Org"})
	if aerr != nil {
		t.Fatalf("CreateOrg rollback target: %+v", aerr)
	}
	faulty := &faultyPeopleDB{pool: pool, failContains: "UPDATE collab.org SET rev = rev + 1"}
	badSvc := NewPeopleService(authz, NewPGPeopleStore(faulty), nil, reqs, func() time.Time { return now })
	_, aerr = badSvc.AddMember(ctx, admin, scope, mustUUID(t, rollbackOrg.ID), MemberCreateRequest{
		User: memberA, Role: "rollback_role", Rank: intPtr(1),
	}, 1)
	peoplePGExpectError(t, aerr, 500, CodeInternal)
	if !faulty.triggered {
		t.Fatal("fault injection did not trigger; rollback was not exercised")
	}
	var rollbackRoleRows int
	var rollbackOrgRev int64
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.org_member WHERE org_id = $1::uuid AND role = 'rollback_role'`, rollbackOrg.ID).Scan(&rollbackRoleRows); err != nil {
		t.Fatalf("count rollback members: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT rev FROM collab.org WHERE id = $1::uuid`, rollbackOrg.ID).Scan(&rollbackOrgRev); err != nil {
		t.Fatalf("read rollback org rev: %v", err)
	}
	if rollbackRoleRows != 0 || rollbackOrgRev != 1 {
		t.Fatalf("rollback residue: rows=%d org_rev=%d, want 0/1", rollbackRoleRows, rollbackOrgRev)
	}
	t.Logf("DB snapshot after injected mid-transaction failure: rollback_rows=%d org_rev=%d (rolled back)", rollbackRoleRows, rollbackOrgRev)
	// The healthy service still sees a consistent organization rev.
	healthyAfterRollback, aerr := svc.GetOrg(ctx, admin, scope, mustUUID(t, rollbackOrg.ID))
	if aerr != nil {
		t.Fatalf("GetOrg after rollback: %+v", aerr)
	}
	if healthyAfterRollback.Rev != 1 {
		t.Fatalf("org rev after rollback = %d, want 1", healthyAfterRollback.Rev)
	}
	archivedOrg, aerr := svc.ArchiveOrg(ctx, admin, scope, mustUUID(t, rollbackOrg.ID), 1)
	if aerr != nil {
		t.Fatalf("ArchiveOrg: %+v", aerr)
	}
	if archivedOrg.State != shared.RecordStateArchived || archivedOrg.Rev != 2 {
		t.Fatalf("archived org = %+v", archivedOrg)
	}
	if err := pool.QueryRow(ctx, `SELECT state, rev FROM collab.org WHERE id = $1::uuid`, rollbackOrg.ID).Scan(&dbState, &dbRev); err != nil {
		t.Fatalf("query archived org: %v", err)
	}
	if dbState != "archived" || dbRev != 2 {
		t.Fatalf("archived org row = %q/%d", dbState, dbRev)
	}

	// ---- exempt gate: trusted server-side config only ----
	exemptGate := &pgGateConfigStub{cfg: GateConfig{Exempt: true}}
	exemptSvc := NewPeopleService(authz, store, exemptGate, reqs, func() time.Time { return now })
	exemptReq := uuid.NewString()
	reqs.add(mustUUID(t, exemptReq), scope, "draft", 1, true)
	exemptView, aerr := exemptSvc.Resolve(ctx, member, scope, ResolveRequest{
		Scope: &scope, Req: exemptReq, Stage: "S2", Role: "unmapped_role",
	})
	if aerr != nil {
		t.Fatalf("exempt resolve: %+v", aerr)
	}
	if !exemptView.Exempt || exemptView.AllowBasis != "exempt" || exemptView.Source != "exempt" || len(exemptView.Users) != 0 || exemptView.BlockedReason != nil {
		t.Fatalf("exempt view = %+v", exemptView)
	}
	t.Logf("Exempt Resolve response: source=%s exempt=%v allow_basis=%s users=%v", exemptView.Source, exemptView.Exempt, exemptView.AllowBasis, exemptView.Users)
	exemptAudits := peoplePGAuditForRequest(audit.Records(), exemptReq)
	if len(exemptAudits) != 1 || exemptAudits[0].Result != "success" || exemptAudits[0].ReasonCode != "exempt" {
		t.Fatalf("exempt audits = %+v", exemptAudits)
	}
	if got, _ := exemptAudits[0].Metadata["allow_basis"].(string); got != "exempt" {
		t.Errorf("exempt allow_basis = %v, want exempt", got)
	}
	if got, _ := exemptAudits[0].Metadata["exempt"].(bool); !got {
		t.Errorf("exempt audit flag = %v, want true", exemptAudits[0].Metadata["exempt"])
	}
	_ = extraUUID
}

type pgGateConfigStub struct {
	cfg GateConfig
}

func (s *pgGateConfigStub) ResolveGateConfig(context.Context, Scope, string, string, string) (GateConfig, *Error) {
	return s.cfg, nil
}

// faultyPeopleDB injects a failure into a chosen statement so transaction
// rollback can be verified against real PostgreSQL.
type faultyPeopleDB struct {
	pool         *pgxpool.Pool
	failContains string
	triggered    bool
}

type faultyRow struct{ err error }

func (r faultyRow) Scan(...any) error { return r.err }

func (f *faultyPeopleDB) shouldFail(sql string) bool {
	if f.failContains != "" && strings.Contains(sql, f.failContains) {
		f.triggered = true
		return true
	}
	return false
}

func (f *faultyPeopleDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.shouldFail(sql) {
		return pgconn.CommandTag{}, errors.New("injected people db failure")
	}
	return f.pool.Exec(ctx, sql, args...)
}

func (f *faultyPeopleDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if f.shouldFail(sql) {
		return nil, errors.New("injected people db failure")
	}
	return f.pool.Query(ctx, sql, args...)
}

func (f *faultyPeopleDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.shouldFail(sql) {
		return faultyRow{err: errors.New("injected people db failure")}
	}
	return f.pool.QueryRow(ctx, sql, args...)
}

func (f *faultyPeopleDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &faultyTx{Tx: tx, db: f}, nil
}

type faultyTx struct {
	pgx.Tx
	db *faultyPeopleDB
}

func (t *faultyTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if t.db.shouldFail(sql) {
		return pgconn.CommandTag{}, errors.New("injected people db failure")
	}
	return t.Tx.Exec(ctx, sql, args...)
}

func (t *faultyTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if t.db.shouldFail(sql) {
		return nil, errors.New("injected people db failure")
	}
	return t.Tx.Query(ctx, sql, args...)
}

func (t *faultyTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if t.db.shouldFail(sql) {
		return faultyRow{err: errors.New("injected people db failure")}
	}
	return t.Tx.QueryRow(ctx, sql, args...)
}
