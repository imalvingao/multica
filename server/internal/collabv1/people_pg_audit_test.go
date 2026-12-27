package collabv1

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func ensurePeoplePGAuditEventTable(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		CREATE TABLE IF NOT EXISTS public.audit_event (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			tenant_id UUID,
			workspace_id UUID,
			project_id UUID,
			category TEXT NOT NULL,
			action TEXT NOT NULL,
			actor_type TEXT NOT NULL CHECK (actor_type IN ('user','agent','system','platform_admin')),
			actor_id UUID,
			target_type TEXT NOT NULL,
			target_id UUID,
			result TEXT NOT NULL CHECK (result IN ('success','denied','failure')),
			reason_code TEXT,
			metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
			request_id TEXT,
			ip TEXT
		)`)
	if err != nil {
		t.Fatalf("ensure audit_event table in isolated test database: %v", err)
	}
}

func TestPeopleIntegrationPGAuditSinkResolutionPersistence(t *testing.T) {
	pool, ctx := newPeoplePGPool(t)
	ensurePeoplePGAuditEventTable(t, pool)
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)

	tenant := uuid.NewString()
	ws := uuid.NewString()
	proj := uuid.NewString()
	adminID := uuid.NewString()
	memberID := uuid.NewString()
	leadID := uuid.NewString()
	scope := Scope{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: proj}

	dir := NewMemoryDirectory()
	dir.AddTenant(TenantRecord{ID: tenant})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: adminID, Role: "admin"})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: memberID, Role: "member"})
	dir.AddMembership(MembershipRecord{TenantID: tenant, UserID: leadID, Role: "member"})
	dir.AddWorkspace(WorkspaceRecord{ID: ws, TenantID: tenant})
	dir.AddWorkspaceMember(ws, adminID, "owner")
	dir.AddWorkspaceMember(ws, memberID, "member")
	dir.AddWorkspaceMember(ws, leadID, "member")
	dir.AddProject(ProjectRecord{ID: proj, WorkspaceID: ws, TenantID: tenant, Visibility: "members"})
	for _, u := range []string{adminID, memberID, leadID} {
		dir.AddProjectMember(proj, u)
	}

	sink := NewDBAuditSink(pool)
	authzr := &Authorizer{
		Directory:    dir,
		Policies:     NewMemoryPolicyStore(),
		Audit:        sink,
		TenantModeOn: true,
		Now:          func() time.Time { return now },
	}
	store := NewPGPeopleStore(pool)
	reqs := newStubRequirements()
	gate := NewGateConfigRegistry()
	svc := NewPeopleService(authzr, store, gate, reqs, func() time.Time { return now })
	admin := peoplePGIdentity(tenant, adminID)
	member := peoplePGIdentity(tenant, memberID)

	org, aerr := svc.CreateOrg(ctx, admin, scope, OrgCreateRequest{Scope: &scope, Name: "Audit Sink Org"})
	requireNoServiceError(t, aerr)
	_, aerr = svc.AddMember(ctx, admin, scope, mustUUID(t, org.ID), MemberCreateRequest{User: adminID, Role: "tech_manager", Rank: intPtr(0)}, org.Rev)
	requireNoServiceError(t, aerr)
	_, aerr = svc.CreateBinding(ctx, admin, scope, BindingCreateRequest{Scope: &scope, Org: org.ID, Role: "tech_manager", Mode: shared.BindingModeAll})
	requireNoServiceError(t, aerr)

	reqID := uuid.NewString()
	reqUUID := mustUUID(t, reqID)
	reqs.add(reqUUID, scope, "draft", 5, true)
	requireNoServiceError(t, gate.SetGateConfig(scope, reqID, "S3", "tech_manager", GateConfig{Exempt: true}))

	resolved, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S2", Role: "tech_manager"})
	requireNoServiceError(t, aerr)
	if resolved.Source != "project" || len(resolved.Users) != 1 || resolved.Users[0] != adminID {
		t.Fatalf("resolved response = %+v", resolved)
	}
	exempt, aerr := svc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S3", Role: "tech_manager"})
	requireNoServiceError(t, aerr)
	if !exempt.Exempt || exempt.Source != "exempt" || len(exempt.Users) != 0 {
		t.Fatalf("exempt response = %+v", exempt)
	}
	_, aerr = svc.Resolve(ctx, member, scope, ResolveRequest{Scope: &scope, Req: reqID, Stage: "S2", Role: "auditor"})
	requireServiceError(t, aerr, 422, CodeRoleUnmapped)

	rows, err := audit.List(ctx, pool, audit.Filter{TenantID: tenant, Action: string(PermBindingRead)})
	if err != nil {
		t.Fatalf("query audit_event rows: %v", err)
	}
	byReason := map[string]audit.Row{}
	for _, row := range rows {
		if row.TargetID == reqID && row.Category == AuditCategoryCollab {
			byReason[row.ReasonCode] = row
		}
	}
	if len(byReason) != 3 {
		t.Fatalf("resolution audit rows = %d (%v), want 3", len(byReason), byReason)
	}

	resolvedRow, ok := byReason["resolved"]
	if !ok || resolvedRow.Result != "success" || resolvedRow.TargetType != "requirement" {
		t.Fatalf("resolved audit row = %+v (ok=%v)", resolvedRow, ok)
	}
	if resolvedRow.Metadata["stage"] != "S2" || resolvedRow.Metadata["role"] != "tech_manager" ||
		resolvedRow.Metadata["permission"] != string(PermGateVote) ||
		resolvedRow.Metadata["source"] != "project" || resolvedRow.Metadata["resolver"] != "binding" ||
		resolvedRow.Metadata["mode"] != "all" || resolvedRow.Metadata["exempt"] != false ||
		resolvedRow.Metadata["allow_basis"] != "resolved" ||
		resolvedRow.Metadata["users_count"] != float64(1) ||
		resolvedRow.Metadata["candidates"] != float64(1) ||
		resolvedRow.Metadata["forbidden_count"] != float64(0) {
		t.Fatalf("resolved audit metadata = %+v", resolvedRow.Metadata)
	}
	users, ok := resolvedRow.Metadata["users"].([]any)
	if !ok || len(users) != 1 || users[0] != adminID {
		t.Fatalf("resolved audit users = %#v", resolvedRow.Metadata["users"])
	}
	if resolvedRow.Metadata["policy_count"] != float64(0) || resolvedRow.Metadata["policy_rev"] != float64(0) ||
		resolvedRow.Metadata["policy_fingerprint"] != emptyPolicyFingerprint {
		t.Fatalf("resolved audit policy metadata = %+v", resolvedRow.Metadata)
	}
	if versions, ok := resolvedRow.Metadata["policy_versions"].([]any); !ok || len(versions) != 0 {
		t.Fatalf("resolved audit policy_versions = %#v", resolvedRow.Metadata["policy_versions"])
	}

	exemptRow, ok := byReason["exempt"]
	if !ok || exemptRow.Result != "success" || exemptRow.TargetType != "requirement" {
		t.Fatalf("exempt audit row = %+v (ok=%v)", exemptRow, ok)
	}
	if exemptRow.Metadata["source"] != "exempt" || exemptRow.Metadata["resolver"] != "gate_config" ||
		exemptRow.Metadata["mode"] != "all" || exemptRow.Metadata["exempt"] != true ||
		exemptRow.Metadata["allow_basis"] != "exempt" {
		t.Fatalf("exempt audit metadata = %+v", exemptRow.Metadata)
	}
	if users, ok := exemptRow.Metadata["users"].([]any); !ok || len(users) != 0 {
		t.Fatalf("exempt audit users = %#v", exemptRow.Metadata["users"])
	}

	deniedRow, ok := byReason["role_unmapped"]
	if !ok || deniedRow.Result != "denied" || deniedRow.TargetType != "requirement" {
		t.Fatalf("denied audit row = %+v (ok=%v)", deniedRow, ok)
	}
	if deniedRow.Metadata["allow_basis"] != "blocked" || deniedRow.Metadata["source"] != "none" ||
		deniedRow.Metadata["users_count"] != float64(0) || deniedRow.Metadata["candidates"] != float64(0) ||
		deniedRow.Metadata["forbidden_count"] != float64(0) {
		t.Fatalf("denied audit metadata = %+v", deniedRow.Metadata)
	}
	if users, ok := deniedRow.Metadata["users"].([]any); !ok || len(users) != 0 {
		t.Fatalf("denied audit users = %#v", deniedRow.Metadata["users"])
	}

	// The real result constraint accepts the emitted values; verify the stored
	// rows are also queryable through the standard audit reader with the
	// expected category/action pairing.
	for _, row := range []audit.Row{resolvedRow, exemptRow, deniedRow} {
		if row.TenantID != tenant || row.WorkspaceID != ws || row.ProjectID != proj || row.ActorID != memberID {
			t.Fatalf("audit row scope/actor mismatch: %+v", row)
		}
		if row.Result != "success" && row.Result != "denied" && row.Result != "failure" {
			t.Fatalf("audit row has non-canonical result %q", row.Result)
		}
	}
}
