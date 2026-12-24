package main

import (
	"encoding/json"
	"net/http"
	"testing"

	"context"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// The SaaS routes share the authenticated REST middleware chain. These checks
// build the real router per mode so route mounting (and mode gating) is
// verified end to end rather than only at handler level.
func TestTenantSaaSRoutesWiredAndModeGated(t *testing.T) {
	if testPool == nil || testToken == "" {
		t.Skip("no database connection")
	}
	t.Setenv("PLATFORM_ADMIN_EMAILS", "")
	t.Setenv("TENANT_ONBOARDING_ENABLED", "true")

	suffix := uuid.NewString()
	tenantID, tenantWorkspaceID := uuid.NewString(), uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant (id, name, status, source, activated_at)
		VALUES ($1::uuid, $2, 'active', 'platform', now())
	`, tenantID, "wiring-"+suffix[:8]); err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO workspace (id, name, slug, description, issue_prefix, tenant_id)
		VALUES ($1::uuid, 'Wiring workspace', $2, '', 'WIR', $3::uuid)
	`, tenantWorkspaceID, "wiring-"+suffix, tenantID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, 'admin', 'active')
	`, tenantID, testUserID); err != nil {
		t.Fatalf("create tenant membership: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'owner')
	`, tenantWorkspaceID, testUserID); err != nil {
		t.Fatalf("create workspace member: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE workspace_id=$1::uuid`, tenantWorkspaceID)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE id=$1::uuid`, tenantWorkspaceID)
		_, _ = testPool.Exec(ctx, `DELETE FROM tenant_membership WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM tenant WHERE id=$1::uuid`, tenantID)
	})

	build := func(t *testing.T, mode string) http.Handler {
		t.Helper()
		t.Setenv("MULTICA_TENANT_MODE", mode)
		router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
		return router
	}
	call := func(t *testing.T, router http.Handler, method, path string) *dbfx.Response {
		t.Helper()
		req := dbfx.JSONRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		return dbfx.Call(t, router.ServeHTTP, req)
	}
	callTenant := func(t *testing.T, router http.Handler, method, path string) *dbfx.Response {
		t.Helper()
		req := dbfx.JSONRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+testToken)
		req.Header.Set("X-Workspace-ID", tenantWorkspaceID)
		req.Header.Set("X-Tenant-ID", tenantID)
		return dbfx.Call(t, router.ServeHTTP, req)
	}
	jsonCode := func(t *testing.T, rec *dbfx.Response) string {
		t.Helper()
		var body struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("response is not the JSON error envelope: %s", rec.Body.String())
		}
		return body.Code
	}

	t.Run("legacy hides the new SaaS surface", func(t *testing.T) {
		router := build(t, "legacy")
		for _, tc := range []struct{ method, path string }{
			{http.MethodGet, "/api/platform/me"},
			{http.MethodGet, "/api/tenants"},
			{http.MethodPost, "/api/onboarding/applications"},
			{http.MethodGet, "/api/agents/" + uuid.NewString() + "/transfers"},
		} {
			rec := call(t, router, tc.method, tc.path).Want(http.StatusNotFound)
			if code := jsonCode(t, rec); code != "not_found" {
				t.Fatalf("legacy %s %s code = %q, want not_found", tc.method, tc.path, code)
			}
		}
	})

	t.Run("tenant mounts tenant routes without shadowing workspace routes", func(t *testing.T) {
		router := build(t, "tenant")
		rec := callTenant(t, router, http.MethodGet, "/api/workspaces/"+tenantWorkspaceID+"/weixin/installations")
		if rec.Code != http.StatusOK {
			t.Fatalf("workspace route after tenant mount = %d %s, want 200", rec.Code, rec.Body.String())
		}

		rec = callTenant(t, router, http.MethodGet, "/api/agents/"+uuid.NewString()+"/transfers")
		if rec.Code != http.StatusNotFound || jsonCode(t, rec) != "not_found" {
			t.Fatalf("GET transfers route = %d %s, want handler 404 not_found JSON", rec.Code, rec.Body.String())
		}
		rec = callTenant(t, router, http.MethodGet, "/api/agents/"+uuid.NewString()+"/scope-change-requests")
		if rec.Code != http.StatusNotFound || jsonCode(t, rec) != "not_found" {
			t.Fatalf("GET scope-change-requests route = %d %s, want handler 404 not_found JSON", rec.Code, rec.Body.String())
		}

		rec = call(t, router, http.MethodGet, "/api/platform/me")
		if rec.Code != http.StatusForbidden || jsonCode(t, rec) != "platform_required" {
			t.Fatalf("platform route = %d %s, want 403 platform_required JSON", rec.Code, rec.Body.String())
		}
	})

	t.Run("dual allows platform reads and blocks tenant writes", func(t *testing.T) {
		router := build(t, "dual")
		rec := call(t, router, http.MethodGet, "/api/platform/me")
		if rec.Code != http.StatusForbidden || jsonCode(t, rec) != "platform_required" {
			t.Fatalf("dual platform route = %d %s, want 403 platform_required JSON", rec.Code, rec.Body.String())
		}
		rec = callTenant(t, router, http.MethodGet, "/api/tenants/"+tenantID)
		if rec.Code != http.StatusOK {
			t.Fatalf("dual tenant read = %d %s, want 200", rec.Code, rec.Body.String())
		}
		rec = callTenant(t, router, http.MethodPost, "/api/agents/"+uuid.NewString()+"/transfers")
		if rec.Code != http.StatusForbidden || jsonCode(t, rec) != "tenant_mode_unavailable" {
			t.Fatalf("dual transfer route = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
		}
		rec = callTenant(t, router, http.MethodPost, "/api/tenants/"+tenantID+"/invitations")
		if rec.Code != http.StatusForbidden || jsonCode(t, rec) != "tenant_mode_unavailable" {
			t.Fatalf("dual tenant write = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
		}
		rec = call(t, router, http.MethodPost, "/api/onboarding/applications")
		if rec.Code != http.StatusForbidden || jsonCode(t, rec) != "tenant_mode_unavailable" {
			t.Fatalf("dual onboarding route = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
		}
	})
}
