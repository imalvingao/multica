package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func callTenantHandler(t *testing.T, h http.HandlerFunc, actor, method, path string, params map[string]string, body any) int {
	t.Helper()
	req := testutil.WithHeaders(testutil.JSONRequest(method, path, body), "X-User-ID", actor)
	kv := make([]string, 0, len(params)*2)
	for k, v := range params {
		kv = append(kv, k, v)
	}
	if len(kv) > 0 {
		req = testutil.WithURLParams(req, kv...)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code
}

// TestTenantGovernanceRevokedMembershipDenied is the regression test for QA
// D-01: removed/left memberships (including former tenant admins), restricted
// guests and outsiders must not reach tenant governance reads or writes.
func TestTenantGovernanceRevokedMembershipDenied(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newTenantGapFixture(t, "active")
	targetID, _ := f.user("revoked-target")
	ws := f.workspace("revoked workspace")
	f.member(ws, targetID, "owner")
	invID := uuid.NewString()
	projectID := uuid.NewString()

	type endpoint struct {
		name   string
		method string
		path   string
		params map[string]string
		body   any
		handle http.HandlerFunc
	}
	tid := f.tenantID
	endpoints := []endpoint{
		{"get tenant", http.MethodGet, "/api/tenants/" + tid, map[string]string{"tid": tid}, nil, testHandler.GetTenant},
		{"get directory", http.MethodGet, "/api/tenants/" + tid + "/directory", map[string]string{"tid": tid}, nil, testHandler.GetTenantDirectory},
		{"list members", http.MethodGet, "/api/tenants/" + tid + "/members", map[string]string{"tid": tid}, nil, testHandler.ListTenantMembers},
		{"list workspaces", http.MethodGet, "/api/tenants/" + tid + "/workspaces", map[string]string{"tid": tid}, nil, testHandler.ListTenantWorkspaces},
		{"list audit", http.MethodGet, "/api/tenants/" + tid + "/audit-events", map[string]string{"tid": tid}, nil, testHandler.ListTenantAuditEvents},
		{"list invitations", http.MethodGet, "/api/tenants/" + tid + "/invitations", map[string]string{"tid": tid}, nil, testHandler.ListTenantInvitations},
		{"list agents", http.MethodGet, "/api/tenants/" + tid + "/agents", map[string]string{"tid": tid}, nil, testHandler.ListTenantAgents},
		{"list scope changes", http.MethodGet, "/api/tenants/" + tid + "/scope-change-requests", map[string]string{"tid": tid}, nil, testHandler.ListTenantScopeChangeRequests},
		{"list migration reports", http.MethodGet, "/api/tenants/" + tid + "/migration/reports", map[string]string{"tid": tid}, nil, testHandler.ListTenantMigrationReports},
		{"rename tenant", http.MethodPatch, "/api/tenants/" + tid, map[string]string{"tid": tid}, map[string]any{"name": "hijacked"}, testHandler.PatchTenant},
		{"create workspace", http.MethodPost, "/api/tenants/" + tid + "/workspaces", map[string]string{"tid": tid}, map[string]any{"name": "hijacked ws"}, testHandler.CreateTenantWorkspace},
		{"patch member", http.MethodPatch, "/api/tenants/" + tid + "/members/" + targetID, map[string]string{"tid": tid, "userId": targetID}, map[string]any{"department": "x"}, testHandler.PatchTenantMember},
		{"remove member", http.MethodDelete, "/api/tenants/" + tid + "/members/" + targetID, map[string]string{"tid": tid, "userId": targetID}, nil, testHandler.RemoveTenantMember},
		{"leave tenant", http.MethodPost, "/api/tenants/" + tid + "/leave", map[string]string{"tid": tid}, map[string]any{}, testHandler.LeaveTenant},
		{"admin transfer", http.MethodPost, "/api/tenants/" + tid + "/admin-transfer", map[string]string{"tid": tid}, map[string]any{"user_id": targetID}, testHandler.TenantAdminTransfer},
		{"create invitation", http.MethodPost, "/api/tenants/" + tid + "/invitations", map[string]string{"tid": tid}, map[string]any{"email": "x@example.test", "role": "admin"}, testHandler.CreateTenantInvitation},
		{"revoke invitation", http.MethodDelete, "/api/tenants/" + tid + "/invitations/" + invID, map[string]string{"tid": tid, "invId": invID}, nil, testHandler.RevokeTenantInvitation},
		{"resolve conflicts", http.MethodPost, "/api/tenants/" + tid + "/migration/conflicts/resolve", map[string]string{"tid": tid}, map[string]any{"items": []any{map[string]any{"conflict_id": uuid.NewString(), "decision": "keep_guest"}}}, testHandler.TenantResolveConflicts},
		{"batch conversion", http.MethodPost, "/api/tenants/" + tid + "/migration/access-conversion/batch", map[string]string{"tid": tid}, map[string]any{"items": []any{map[string]any{"workspace_id": ws, "project_id": projectID}}}, testHandler.BatchAccessConversion},
	}

	actors := []struct {
		name   string
		role   string
		status string
		want   int
	}{
		{"removed admin", "admin", "removed", http.StatusForbidden},
		{"left admin", "admin", "left", http.StatusForbidden},
		{"removed member", "member", "removed", http.StatusForbidden},
		{"left member", "member", "left", http.StatusForbidden},
		{"restricted guest", "guest", "restricted", http.StatusForbidden},
	}

	for _, a := range actors {
		userID, _ := f.user("revoked-" + a.name)
		f.tenantMembership(userID, a.role, a.status)
		for _, ep := range endpoints {
			code := callTenantHandler(t, ep.handle, userID, ep.method, ep.path, ep.params, ep.body)
			if code != a.want {
				t.Errorf("%s %s: status = %d, want %d", a.name, ep.name, code, a.want)
			}
		}
	}

	// No membership at all keeps the existing outsider 404 semantics.
	outsider, _ := f.user("tenant-outsider")
	for _, ep := range []endpoint{endpoints[0], endpoints[2], endpoints[4]} {
		if code := callTenantHandler(t, ep.handle, outsider, ep.method, ep.path, ep.params, ep.body); code != http.StatusNotFound {
			t.Errorf("outsider %s: status = %d, want %d", ep.name, code, http.StatusNotFound)
		}
	}
}

func TestTenantGovernanceActiveMemberNotOverblocked(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newTenantGapFixture(t, "active")
	memberID, _ := f.user("active-member")
	f.tenantMembership(memberID, "member", "active")
	ws := f.workspace("active member ws")
	f.member(ws, memberID, "member")
	tid := f.tenantID

	// Active plain members retain the read endpoints granted by the contract.
	for _, tc := range []struct {
		name string
		h    http.HandlerFunc
		path string
	}{
		{"get tenant", testHandler.GetTenant, "/api/tenants/" + tid},
		{"get directory", testHandler.GetTenantDirectory, "/api/tenants/" + tid + "/directory"},
		{"list workspaces", testHandler.ListTenantWorkspaces, "/api/tenants/" + tid + "/workspaces"},
	} {
		req := testutil.WithURLParams(testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, tc.path, nil), "X-User-ID", memberID), "tid", tid)
		if rec := testutil.Call(t, tc.h, req); rec.Code != http.StatusOK {
			t.Errorf("active member %s: status = %d, want 200", tc.name, rec.Code)
		}
	}
	// Admin-only reads and writes remain forbidden for a non-admin active member.
	adminOnly := []struct {
		name string
		h    http.HandlerFunc
		m    string
		p    string
		b    any
	}{
		{"list members", testHandler.ListTenantMembers, http.MethodGet, "/api/tenants/" + tid + "/members", nil},
		{"list audit", testHandler.ListTenantAuditEvents, http.MethodGet, "/api/tenants/" + tid + "/audit-events", nil},
		{"list invitations", testHandler.ListTenantInvitations, http.MethodGet, "/api/tenants/" + tid + "/invitations", nil},
		{"rename tenant", testHandler.PatchTenant, http.MethodPatch, "/api/tenants/" + tid, map[string]any{"name": "nope"}},
		{"create workspace", testHandler.CreateTenantWorkspace, http.MethodPost, "/api/tenants/" + tid + "/workspaces", map[string]any{"name": "nope"}},
	}
	for _, tc := range adminOnly {
		code := callTenantHandler(t, tc.h, memberID, tc.m, tc.p, map[string]string{"tid": tid}, tc.b)
		if code != http.StatusForbidden {
			t.Errorf("active member %s: status = %d, want 403", tc.name, code)
		}
	}
}

func TestTenantMemberRemovalAndLeaveRemainOperational(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newTenantGapFixture(t, "active")
	admin1, _ := f.user("lifecycle-admin1")
	admin2, _ := f.user("lifecycle-admin2")
	member, _ := f.user("lifecycle-member")
	f.tenantMembership(admin1, "admin", "active")
	f.tenantMembership(admin2, "admin", "active")
	f.tenantMembership(member, "member", "active")
	ws := f.workspace("lifecycle ws")
	f.member(ws, admin1, "owner")
	f.member(ws, admin2, "member")
	f.member(ws, member, "member")
	tid := f.tenantID
	ctx := context.Background()

	// Removing a non-last admin succeeds, marks the membership removed, clears
	// workspace membership, and writes the audit row.
	code := callTenantHandler(t, testHandler.RemoveTenantMember, admin1, http.MethodDelete, "/api/tenants/"+tid+"/members/"+admin2, map[string]string{"tid": tid, "userId": admin2}, nil)
	if code != http.StatusOK {
		t.Fatalf("remove admin2 status = %d, want 200", code)
	}
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tid, admin2).Scan(&status); err != nil || status != "removed" {
		t.Fatalf("admin2 membership status = %q err=%v, want removed", status, err)
	}
	var memberRows int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, ws, admin2).Scan(&memberRows); err != nil || memberRows != 0 {
		t.Fatalf("admin2 workspace member rows = %d err=%v, want 0", memberRows, err)
	}
	var auditRows int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='tenant.member.removed' AND target_id=$2`, tid, admin2).Scan(&auditRows); err != nil || auditRows == 0 {
		t.Fatalf("tenant.member.removed audit rows = %d err=%v, want >0", auditRows, err)
	}

	// The last active admin cannot be removed or leave.
	if code := callTenantHandler(t, testHandler.RemoveTenantMember, admin1, http.MethodDelete, "/api/tenants/"+tid+"/members/"+admin1, map[string]string{"tid": tid, "userId": admin1}, nil); code != http.StatusConflict {
		t.Fatalf("remove last admin status = %d, want 409", code)
	}
	if code := callTenantHandler(t, testHandler.LeaveTenant, admin1, http.MethodPost, "/api/tenants/"+tid+"/leave", map[string]string{"tid": tid}, map[string]any{}); code != http.StatusConflict {
		t.Fatalf("last admin leave status = %d, want 409", code)
	}

	// A plain member can leave, clearing workspace membership.
	if code := callTenantHandler(t, testHandler.LeaveTenant, member, http.MethodPost, "/api/tenants/"+tid+"/leave", map[string]string{"tid": tid}, map[string]any{}); code != http.StatusOK {
		t.Fatalf("leave tenant status = %d, want 200", code)
	}
	if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tid, member).Scan(&status); err != nil || status != "left" {
		t.Fatalf("member membership status = %q err=%v, want left", status, err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, ws, member).Scan(&memberRows); err != nil || memberRows != 0 {
		t.Fatalf("member workspace member rows = %d err=%v, want 0", memberRows, err)
	}
}
