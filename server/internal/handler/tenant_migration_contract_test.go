package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// migrationConflictView is the client-facing conflict shape serialized by the
// migration report endpoints.
type migrationConflictView struct {
	ID                    string   `json:"id"`
	Type                  string   `json:"type"`
	Status                string   `json:"status"`
	RecommendedResolution string   `json:"recommended_resolution"`
	SupportedDecisions    []string `json:"supported_decisions"`
	SelfGrantBlocked      bool     `json:"self_grant_blocked"`
	Resolution            *string  `json:"resolution"`
}

type migrationConflictResolveResult struct {
	Items []struct {
		ConflictID string `json:"conflict_id"`
		Decision   string `json:"decision"`
		Status     string `json:"status"`
		Code       string `json:"code"`
	} `json:"items"`
}

func fetchTenantMigrationConflicts(t *testing.T, tenantID, actorID string) []migrationConflictView {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/tenants/"+tenantID+"/migration/reports", nil), "X-User-ID", actorID)
	req = testutil.WithURLParams(req, "tid", tenantID)
	rec := testutil.Call(t, testHandler.ListTenantMigrationReports, req).Want(http.StatusOK)
	var payload struct {
		Conflicts []migrationConflictView `json:"conflicts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tenant migration report: %v: %s", err, rec.Body.String())
	}
	return payload.Conflicts
}

func fetchPlatformMigrationConflicts(t *testing.T, tenantID, actorID string) []migrationConflictView {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/platform/tenants/"+tenantID+"/migration/reports", nil), "X-User-ID", actorID)
	req = testutil.WithURLParams(req, "tid", tenantID)
	rec := testutil.Call(t, testHandler.PlatformMigrationReports, req).Want(http.StatusOK)
	var payload struct {
		Conflicts []migrationConflictView `json:"conflicts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode platform migration report: %v: %s", err, rec.Body.String())
	}
	return payload.Conflicts
}

func resolveTenantMigrationConflicts(t *testing.T, tenantID, actorID string, items []map[string]any) (*testutil.Response, migrationConflictResolveResult) {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/tenants/"+tenantID+"/migration/conflicts/resolve", map[string]any{"items": items}), "X-User-ID", actorID)
	req = testutil.WithURLParams(req, "tid", tenantID)
	rec := testutil.Call(t, testHandler.TenantResolveConflicts, req)
	return rec, decodeResolveResult(t, rec)
}

func resolvePlatformMigrationConflicts(t *testing.T, tenantID, actorID string, items []map[string]any) (*testutil.Response, migrationConflictResolveResult) {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/platform/tenants/"+tenantID+"/migration/conflicts/resolve", map[string]any{"items": items}), "X-User-ID", actorID)
	req = testutil.WithURLParams(req, "tid", tenantID)
	rec := testutil.Call(t, testHandler.PlatformResolveConflicts, req)
	return rec, decodeResolveResult(t, rec)
}

func decodeResolveResult(t *testing.T, rec *testutil.Response) migrationConflictResolveResult {
	t.Helper()
	var payload migrationConflictResolveResult
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode resolve response: %v: %s", err, rec.Body.String())
	}
	return payload
}

func findConflict(items []migrationConflictView, id string) *migrationConflictView {
	for i := range items {
		if items[i].ID == id {
			return &items[i]
		}
	}
	return nil
}

func containsDecision(values []string, want string) bool {
	for _, v := range values {
		if v == want {
			return true
		}
	}
	return false
}

func assertConflictDecisionContract(t *testing.T, label string, items []migrationConflictView) {
	t.Helper()
	if len(items) == 0 {
		t.Fatalf("%s: no conflicts returned", label)
	}
	for _, item := range items {
		if len(item.SupportedDecisions) == 0 {
			t.Fatalf("%s: conflict %s (%s) has no supported_decisions", label, item.ID, item.Type)
		}
		if !containsDecision(item.SupportedDecisions, item.RecommendedResolution) {
			t.Fatalf("%s: conflict %s (%s) recommended_resolution %q not in supported_decisions %v", label, item.ID, item.Type, item.RecommendedResolution, item.SupportedDecisions)
		}
	}
}

type migrationContractFixture struct {
	f            *tenantGapFixture
	admin1       string // workspace owner, not an explicit project member (will_add)
	admin2       string // workspace admin, explicit project member (not in will_add)
	guest        string
	ws           string
	project      string
	privateAgent string
	targetAgent  string
}

func newMigrationContractFixture(t *testing.T) *migrationContractFixture {
	t.Helper()
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	admin1, _ := f.user("mig-contract-admin1")
	admin2, _ := f.user("mig-contract-admin2")
	guest, _ := f.user("mig-contract-guest")
	f.tenantMembership(admin1, "admin", "active")
	f.tenantMembership(admin2, "admin", "active")
	f.tenantMembership(guest, "guest", "restricted")

	ws := f.workspace("mig contract workspace")
	f.member(ws, admin1, "owner")
	f.member(ws, admin2, "admin")
	f.member(ws, guest, "guest")

	project := f.project(ws, "mig contract legacy project", "workspace", true)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, ws, project, admin2, admin1); err != nil {
		t.Fatalf("seed project member: %v", err)
	}

	privateAgent := f.agent(ws, "mig-contract-private-agent", "workspace", ws, admin1, admin1, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET permission_mode='private' WHERE id=$1::uuid`, privateAgent); err != nil {
		t.Fatalf("mark agent private: %v", err)
	}
	targetAgent := f.agent(ws, "mig-contract-target-agent", "workspace", ws, admin1, admin1, "active")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1::uuid, 'member', $2::uuid, $2::uuid)
	`, targetAgent, guest); err != nil {
		t.Fatalf("seed agent invocation target: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_invocation_target WHERE agent_id=$1::uuid`, targetAgent)
	})

	return &migrationContractFixture{
		f: f, admin1: admin1, admin2: admin2, guest: guest, ws: ws, project: project,
		privateAgent: privateAgent, targetAgent: targetAgent,
	}
}

func (m *migrationContractFixture) conflictIDs() (projectConflict, privateAgentConflict, targetAgentConflict, guestConflict string) {
	return "project-workspace:" + m.project,
		"agent-private:" + m.privateAgent,
		"agent-targets:" + m.targetAgent,
		"guest:" + m.guest + ":" + m.ws
}

func TestMigrationReportConflictDecisionsAndSelfGrantBlocked(t *testing.T) {
	m := newMigrationContractFixture(t)
	projectConflictID, privateConflictID, targetConflictID, guestConflictID := m.conflictIDs()

	// Tenant report for an admin who is in will_add (workspace owner, never
	// explicitly added to the project).
	tenantAsAdmin1 := fetchTenantMigrationConflicts(t, m.f.tenantID, m.admin1)
	assertConflictDecisionContract(t, "tenant report as admin1", tenantAsAdmin1)

	project := findConflict(tenantAsAdmin1, projectConflictID)
	if project == nil {
		t.Fatalf("tenant report missing project conflict %s: %+v", projectConflictID, tenantAsAdmin1)
	}
	if !project.SelfGrantBlocked {
		t.Fatal("tenant report project conflict self_grant_blocked = false for admin in will_add, want true")
	}
	if project.RecommendedResolution != "convert_project" || !containsDecision(project.SupportedDecisions, "convert_project") || !containsDecision(project.SupportedDecisions, "keep_legacy") {
		t.Fatalf("project conflict decisions = recommended %q supported %v", project.RecommendedResolution, project.SupportedDecisions)
	}

	privateAgent := findConflict(tenantAsAdmin1, privateConflictID)
	if privateAgent == nil {
		t.Fatalf("tenant report missing private agent conflict %s: %+v", privateConflictID, tenantAsAdmin1)
	}
	if privateAgent.RecommendedResolution != "keep_legacy" || len(privateAgent.SupportedDecisions) != 1 || privateAgent.SupportedDecisions[0] != "keep_legacy" {
		t.Fatalf("private_agent_scope decisions = recommended %q supported %v, want keep_legacy only", privateAgent.RecommendedResolution, privateAgent.SupportedDecisions)
	}
	if privateAgent.SelfGrantBlocked {
		t.Fatal("private_agent_scope self_grant_blocked = true, want false")
	}

	targetAgent := findConflict(tenantAsAdmin1, targetConflictID)
	if targetAgent == nil {
		t.Fatalf("tenant report missing agent_member_targets conflict %s: %+v", targetConflictID, tenantAsAdmin1)
	}
	if targetAgent.RecommendedResolution != "keep_legacy" || len(targetAgent.SupportedDecisions) != 1 || targetAgent.SupportedDecisions[0] != "keep_legacy" {
		t.Fatalf("agent_member_targets decisions = recommended %q supported %v, want keep_legacy only", targetAgent.RecommendedResolution, targetAgent.SupportedDecisions)
	}

	guest := findConflict(tenantAsAdmin1, guestConflictID)
	if guest == nil {
		t.Fatalf("tenant report missing guest conflict %s: %+v", guestConflictID, tenantAsAdmin1)
	}
	if guest.RecommendedResolution != "keep_guest" || !containsDecision(guest.SupportedDecisions, "promote_member") || !containsDecision(guest.SupportedDecisions, "keep_guest") {
		t.Fatalf("guest conflict decisions = recommended %q supported %v", guest.RecommendedResolution, guest.SupportedDecisions)
	}

	// Another tenant admin who is already an explicit project member is not in
	// will_add, so conversion is not self-blocked for them.
	tenantAsAdmin2 := fetchTenantMigrationConflicts(t, m.f.tenantID, m.admin2)
	assertConflictDecisionContract(t, "tenant report as admin2", tenantAsAdmin2)
	project2 := findConflict(tenantAsAdmin2, projectConflictID)
	if project2 == nil {
		t.Fatalf("tenant report as admin2 missing project conflict %s: %+v", projectConflictID, tenantAsAdmin2)
	}
	if project2.SelfGrantBlocked {
		t.Fatal("tenant report project conflict self_grant_blocked = true for explicit project member, want false")
	}

	// Platform proxy report computes the same fields for the current platform
	// admin actor and stays consistent with the tenant report.
	m.f.platformAdmin(m.admin1)
	m.f.platformAdmin(m.admin2)

	platformAsAdmin1 := fetchPlatformMigrationConflicts(t, m.f.tenantID, m.admin1)
	assertConflictDecisionContract(t, "platform report as admin1", platformAsAdmin1)
	platformProject1 := findConflict(platformAsAdmin1, projectConflictID)
	if platformProject1 == nil {
		t.Fatalf("platform report as admin1 missing project conflict %s: %+v", projectConflictID, platformAsAdmin1)
	}
	if !platformProject1.SelfGrantBlocked {
		t.Fatal("platform report project conflict self_grant_blocked = false for platform admin in will_add, want true")
	}
	if platformProject1.RecommendedResolution != project.RecommendedResolution || len(platformProject1.SupportedDecisions) != len(project.SupportedDecisions) {
		t.Fatalf("platform project decisions %q/%v differ from tenant report %q/%v", platformProject1.RecommendedResolution, platformProject1.SupportedDecisions, project.RecommendedResolution, project.SupportedDecisions)
	}

	platformAsAdmin2 := fetchPlatformMigrationConflicts(t, m.f.tenantID, m.admin2)
	assertConflictDecisionContract(t, "platform report as admin2", platformAsAdmin2)
	platformProject2 := findConflict(platformAsAdmin2, projectConflictID)
	if platformProject2 == nil {
		t.Fatalf("platform report as admin2 missing project conflict %s: %+v", projectConflictID, platformAsAdmin2)
	}
	if platformProject2.SelfGrantBlocked {
		t.Fatal("platform report project conflict self_grant_blocked = true for explicit project member, want false")
	}
	for _, id := range []string{privateConflictID, targetConflictID, guestConflictID} {
		platformItem := findConflict(platformAsAdmin2, id)
		tenantItem := findConflict(tenantAsAdmin2, id)
		if platformItem == nil || tenantItem == nil {
			t.Fatalf("conflict %s missing (platform=%v tenant=%v)", id, platformItem != nil, tenantItem != nil)
		}
		if platformItem.RecommendedResolution != tenantItem.RecommendedResolution || len(platformItem.SupportedDecisions) != len(tenantItem.SupportedDecisions) {
			t.Fatalf("conflict %s decisions differ: platform %q/%v vs tenant %q/%v", id, platformItem.RecommendedResolution, platformItem.SupportedDecisions, tenantItem.RecommendedResolution, tenantItem.SupportedDecisions)
		}
	}
}

func TestMigrationResolveAgentConflictsTenantPath(t *testing.T) {
	m := newMigrationContractFixture(t)
	projectConflictID, privateConflictID, targetConflictID, guestConflictID := m.conflictIDs()

	// Agent-class conflicts reject convert_project with 422 validation_failed and
	// write no resolution.
	rec, res := resolveTenantMigrationConflicts(t, m.f.tenantID, m.admin1, []map[string]any{
		{"conflict_id": privateConflictID, "decision": "convert_project"},
		{"conflict_id": targetConflictID, "decision": "convert_project"},
	})
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid agent decisions status = %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if len(res.Items) != 2 {
		t.Fatalf("invalid agent decisions items = %+v, want 2", res.Items)
	}
	for _, it := range res.Items {
		if it.Status != "error" || it.Code != "validation_failed" {
			t.Fatalf("invalid agent decision result = %+v, want error/validation_failed", it)
		}
	}
	var resolutionCount int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM migration_conflict_resolution WHERE conflict_id = ANY($1::text[])
	`, []string{privateConflictID, targetConflictID}).Scan(&resolutionCount); err != nil {
		t.Fatalf("count resolutions: %v", err)
	}
	if resolutionCount != 0 {
		t.Fatalf("invalid decisions wrote %d resolution rows, want 0", resolutionCount)
	}

	// keep_legacy resolves both agent-class conflicts plus the guest conflict.
	rec, res = resolveTenantMigrationConflicts(t, m.f.tenantID, m.admin1, []map[string]any{
		{"conflict_id": privateConflictID, "decision": "keep_legacy"},
		{"conflict_id": targetConflictID, "decision": "keep_legacy"},
		{"conflict_id": guestConflictID, "decision": "keep_guest"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("valid resolve status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if len(res.Items) != 3 {
		t.Fatalf("valid resolve items = %+v, want 3", res.Items)
	}
	for _, it := range res.Items {
		if it.Status != "resolved" {
			t.Fatalf("valid resolve item = %+v, want resolved", it)
		}
	}

	for _, cid := range []string{privateConflictID, targetConflictID, guestConflictID} {
		wantDecision := "keep_legacy"
		if cid == guestConflictID {
			wantDecision = "keep_guest"
		}
		var decision, resolvedBy string
		if err := testPool.QueryRow(context.Background(), `
			SELECT decision, COALESCE(resolved_by::text,'') FROM migration_conflict_resolution WHERE conflict_id=$1
		`, cid).Scan(&decision, &resolvedBy); err != nil {
			t.Fatalf("load resolution for %s: %v", cid, err)
		}
		if decision != wantDecision || resolvedBy != m.admin1 {
			t.Fatalf("resolution for %s = decision %q resolved_by %q, want %q/%q", cid, decision, resolvedBy, wantDecision, m.admin1)
		}
	}

	// Each resolved item wrote a tenant.conflict.resolved audit event.
	for _, target := range []string{m.privateAgent, m.targetAgent} {
		var n int
		if err := testPool.QueryRow(context.Background(), `
			SELECT count(*) FROM audit_event
			WHERE tenant_id=$1::uuid AND action='tenant.conflict.resolved' AND actor_id=$2::uuid AND target_id=$3::uuid
		`, m.f.tenantID, m.admin1, target).Scan(&n); err != nil {
			t.Fatalf("count conflict audit: %v", err)
		}
		if n != 1 {
			t.Fatalf("tenant.conflict.resolved audit for %s = %d, want 1", target, n)
		}
	}

	// The report reflects the persisted decisions as resolved.
	report := fetchTenantMigrationConflicts(t, m.f.tenantID, m.admin1)
	for _, cid := range []string{privateConflictID, targetConflictID, guestConflictID} {
		item := findConflict(report, cid)
		if item == nil {
			t.Fatalf("report missing conflict %s", cid)
		}
		if item.Status != "resolved" {
			t.Fatalf("conflict %s status = %q, want resolved", cid, item.Status)
		}
		wantResolution := "keep_legacy"
		if cid == guestConflictID {
			wantResolution = "keep_guest"
		}
		if item.Resolution == nil || *item.Resolution != wantResolution {
			t.Fatalf("conflict %s resolution = %v, want %q", cid, item.Resolution, wantResolution)
		}
	}
	_ = projectConflictID
}

func TestMigrationResolvePlatformProxyMatchesTenantPath(t *testing.T) {
	m := newMigrationContractFixture(t)
	platformID, _ := m.f.user("mig-contract-platform")
	m.f.platformAdmin(platformID)
	_, privateConflictID, targetConflictID, _ := m.conflictIDs()

	// Platform proxy rejects convert_project for agent-class conflicts.
	rec, res := resolvePlatformMigrationConflicts(t, m.f.tenantID, platformID, []map[string]any{
		{"conflict_id": privateConflictID, "decision": "convert_project"},
	})
	if rec.Code != http.StatusUnprocessableEntity || len(res.Items) != 1 || res.Items[0].Code != "validation_failed" {
		t.Fatalf("platform proxy invalid decision = %d %+v, want 422 validation_failed", rec.Code, res.Items)
	}
	// Platform proxy accepts keep_legacy for agent-class conflicts.
	rec, res = resolvePlatformMigrationConflicts(t, m.f.tenantID, platformID, []map[string]any{
		{"conflict_id": privateConflictID, "decision": "keep_legacy"},
		{"conflict_id": targetConflictID, "decision": "keep_legacy"},
	})
	if rec.Code != http.StatusOK || len(res.Items) != 2 {
		t.Fatalf("platform proxy valid resolve = %d %+v, want 200 resolved", rec.Code, res.Items)
	}
	for _, it := range res.Items {
		if it.Status != "resolved" {
			t.Fatalf("platform proxy resolve item = %+v, want resolved", it)
		}
	}
	report := fetchPlatformMigrationConflicts(t, m.f.tenantID, platformID)
	for _, cid := range []string{privateConflictID, targetConflictID} {
		item := findConflict(report, cid)
		if item == nil || item.Status != "resolved" {
			t.Fatalf("platform report conflict %s = %+v, want resolved", cid, item)
		}
	}
}

func TestMigrationResolveProjectSelfGrantProtection(t *testing.T) {
	m := newMigrationContractFixture(t)
	projectConflictID, _, _, _ := m.conflictIDs()

	// The admin in will_add cannot convert the project for themselves.
	rec, res := resolveTenantMigrationConflicts(t, m.f.tenantID, m.admin1, []map[string]any{
		{"conflict_id": projectConflictID, "decision": "convert_project"},
	})
	if rec.Code != http.StatusUnprocessableEntity || len(res.Items) != 1 || res.Items[0].Status != "error" || res.Items[0].Code != "self_grant_forbidden" {
		t.Fatalf("self-grant convert = %d %+v, want 422 self_grant_forbidden", rec.Code, res.Items)
	}
	var visibility string
	var legacyAccess bool
	if err := testPool.QueryRow(context.Background(), `
		SELECT visibility, legacy_access FROM project WHERE id=$1::uuid
	`, m.project).Scan(&visibility, &legacyAccess); err != nil {
		t.Fatalf("load project: %v", err)
	}
	if visibility != "workspace" || !legacyAccess {
		t.Fatalf("project after self-grant denial = visibility %q legacy_access %v, want workspace/true", visibility, legacyAccess)
	}
	var admin1Membership int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM project_member WHERE project_id=$1::uuid AND user_id=$2::uuid
	`, m.project, m.admin1).Scan(&admin1Membership); err != nil {
		t.Fatalf("count admin1 project membership: %v", err)
	}
	if admin1Membership != 0 {
		t.Fatalf("self-grant denial added %d project_member rows for actor, want 0", admin1Membership)
	}
	var deniedAudit int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM audit_event
		WHERE tenant_id=$1::uuid AND action='authz.self_grant_denied' AND actor_id=$2::uuid AND target_id=$3::uuid
	`, m.f.tenantID, m.admin1, m.project).Scan(&deniedAudit); err != nil {
		t.Fatalf("count self-grant audit: %v", err)
	}
	if deniedAudit != 1 {
		t.Fatalf("self_grant_denied audit count = %d, want 1", deniedAudit)
	}

	// Another admin who is not in will_add can convert the project.
	rec, res = resolveTenantMigrationConflicts(t, m.f.tenantID, m.admin2, []map[string]any{
		{"conflict_id": projectConflictID, "decision": "convert_project"},
	})
	if rec.Code != http.StatusOK || len(res.Items) != 1 || res.Items[0].Status != "resolved" {
		t.Fatalf("other admin convert = %d %+v, want 200 resolved", rec.Code, res.Items)
	}
	if err := testPool.QueryRow(context.Background(), `
		SELECT visibility, legacy_access FROM project WHERE id=$1::uuid
	`, m.project).Scan(&visibility, &legacyAccess); err != nil {
		t.Fatalf("load project after conversion: %v", err)
	}
	if visibility != "members" || legacyAccess {
		t.Fatalf("project after conversion = visibility %q legacy_access %v, want members/false", visibility, legacyAccess)
	}
	var admin1MembershipAfter int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM project_member WHERE project_id=$1::uuid AND user_id=$2::uuid
	`, m.project, m.admin1).Scan(&admin1MembershipAfter); err != nil {
		t.Fatalf("count admin1 project membership after conversion: %v", err)
	}
	if admin1MembershipAfter != 1 {
		t.Fatalf("conversion added %d project_member rows for will_add member, want 1", admin1MembershipAfter)
	}
	var decision string
	if err := testPool.QueryRow(context.Background(), `
		SELECT decision FROM migration_conflict_resolution WHERE conflict_id=$1
	`, projectConflictID).Scan(&decision); err != nil {
		t.Fatalf("load project resolution: %v", err)
	}
	if decision != "convert_project" {
		t.Fatalf("project resolution decision = %q, want convert_project", decision)
	}
}
