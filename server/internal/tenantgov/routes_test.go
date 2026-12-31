package tenantgov

import (
	"net/http"
	"strings"
	"testing"
)

func TestRouteGuardMatrix(t *testing.T) {
	notFound := Deny(http.StatusNotFound, "not_found", "not found")
	unavail := Deny(http.StatusForbidden, "tenant_mode_unavailable", "not available in current tenant mode")
	readOnly := Deny(http.StatusMethodNotAllowed, "method_not_allowed", "platform content namespace is read-only")

	cases := []struct {
		name   string
		mode   Mode
		guard  Guard
		method string
		path   string
		want   Decision
	}{
		{"platform legacy", ModeLegacy, GuardPlatformSaaS, "GET", "/api/platform/me", notFound},
		{"platform dual", ModeDual, GuardPlatformSaaS, "POST", "/api/platform/tenants", Allow},
		{"platform tenant", ModeTenant, GuardPlatformSaaS, "POST", "/api/platform/tenants", Allow},

		{"onboarding legacy", ModeLegacy, GuardOnboarding, "POST", "/api/onboarding/applications", notFound},
		{"onboarding dual", ModeDual, GuardOnboarding, "POST", "/api/onboarding/applications", unavail},
		{"onboarding tenant", ModeTenant, GuardOnboarding, "POST", "/api/onboarding/applications", Allow},

		{"full legacy", ModeLegacy, GuardTenantModeFull, "GET", "/api/agents/a/transfers", notFound},
		{"full dual", ModeDual, GuardTenantModeFull, "GET", "/api/agents/a/transfers", unavail},
		{"full tenant", ModeTenant, GuardTenantModeFull, "POST", "/api/agents/a/transfers", Allow},

		{"control legacy", ModeLegacy, GuardTenantControlPlane, "GET", "/api/tenants/t", notFound},
		{"control dual get", ModeDual, GuardTenantControlPlane, "GET", "/api/tenants/t", Allow},
		{"control dual head", ModeDual, GuardTenantControlPlane, "HEAD", "/api/tenants/t", Allow},
		{"control dual patch", ModeDual, GuardTenantControlPlane, "PATCH", "/api/tenants/t", unavail},
		{"control dual delete", ModeDual, GuardTenantControlPlane, "DELETE", "/api/tenants/t/members/u", unavail},
		{"control dual resolve", ModeDual, GuardTenantControlPlane, "POST", "/api/tenants/t/migration/conflicts/resolve", Allow},
		{"control dual batch", ModeDual, GuardTenantControlPlane, "POST", "/api/tenants/t/migration/access-conversion/batch", Allow},
		{"control dual unrelated post", ModeDual, GuardTenantControlPlane, "POST", "/api/tenants/t/members", unavail},
		{"control tenant delete", ModeTenant, GuardTenantControlPlane, "DELETE", "/api/tenants/t/members/u", Allow},

		{"content legacy get", ModeLegacy, GuardPlatformContentRead, "GET", "/api/platform/tenants/t/content/workspaces", notFound},
		{"content dual get", ModeDual, GuardPlatformContentRead, "GET", "/api/platform/tenants/t/content/workspaces", Allow},
		{"content dual head", ModeDual, GuardPlatformContentRead, "HEAD", "/api/platform/tenants/t/content/workspaces", Allow},
		{"content dual post", ModeDual, GuardPlatformContentRead, "POST", "/api/platform/tenants/t/content/workspaces", readOnly},
		{"content tenant delete", ModeTenant, GuardPlatformContentRead, "DELETE", "/api/platform/tenants/t/content/workspaces", readOnly},

		{"unknown guard", ModeTenant, Guard("nope"), "GET", "/api/anything", notFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RouteGuard(tc.mode, tc.guard, tc.method, tc.path)
			if got != tc.want {
				t.Fatalf("RouteGuard(%q, %q, %s, %s) = %+v, want %+v", tc.mode, tc.guard, tc.method, tc.path, got, tc.want)
			}
		})
	}
}

func TestRouteInventoryMatchesGuardMatrix(t *testing.T) {
	routes := RouteInventory()
	if len(routes) == 0 {
		t.Fatal("RouteInventory() is empty")
	}
	seen := make(map[string]bool, len(routes))
	perCategory := map[string]int{}
	perGuard := map[Guard]int{}
	for _, route := range routes {
		key := route.Method + " " + route.Pattern
		if seen[key] {
			t.Fatalf("duplicate inventory route %s", key)
		}
		seen[key] = true
		if !strings.HasPrefix(route.Pattern, "/api/") {
			t.Errorf("route %s pattern must start with /api/", key)
		}
		if route.Category == "" || route.Auth == "" || route.Guard == "" {
			t.Errorf("route %s missing metadata: %+v", key, route)
		}
		perCategory[route.Category]++
		perGuard[route.Guard]++

		if d := RouteGuard(ModeTenant, route.Guard, route.Method, route.Pattern); !d.Allow {
			t.Errorf("tenant mode denied inventory route %s: %+v", key, d)
		}
		if d := RouteGuard(ModeLegacy, route.Guard, route.Method, route.Pattern); d.Allow || d.Status != http.StatusNotFound {
			t.Errorf("legacy mode must hide inventory route %s with 404, got %+v", key, d)
		}
		switch route.Guard {
		case GuardTenantModeFull, GuardOnboarding:
			if d := RouteGuard(ModeDual, route.Guard, route.Method, route.Pattern); d.Allow || d.Status != http.StatusForbidden || d.Code != "tenant_mode_unavailable" {
				t.Errorf("dual mode must refuse %s with tenant_mode_unavailable, got %+v", key, d)
			}
		case GuardTenantControlPlane:
			d := RouteGuard(ModeDual, route.Guard, route.Method, route.Pattern)
			isMigrationConfirm := strings.HasSuffix(route.Pattern, "/migration/conflicts/resolve") ||
				strings.HasSuffix(route.Pattern, "/migration/access-conversion/batch")
			wantAllow := route.Method == http.MethodGet || route.Method == http.MethodHead || isMigrationConfirm
			if isMigrationConfirm && route.Method != http.MethodPost {
				t.Errorf("migration confirm route %s must be POST", key)
			}
			if d.Allow != wantAllow {
				t.Errorf("dual mode control-plane route %s allow=%v, want %v (%+v)", key, d.Allow, wantAllow, d)
			}
		case GuardPlatformSaaS, GuardPlatformContentRead:
			if d := RouteGuard(ModeDual, route.Guard, route.Method, route.Pattern); !d.Allow {
				t.Errorf("dual mode should allow %s, got %+v", key, d)
			}
		default:
			t.Errorf("route %s has unknown guard %q", key, route.Guard)
		}
	}

	wantCategories := map[string]int{
		CategoryPlatform:            19 + len(contentPatterns()),
		CategoryOnboarding:          7,
		CategoryTenantConsole:       22,
		CategoryWorkspaceGovernance: 6,
		CategoryAgentGovernance:     10,
	}
	for cat, want := range wantCategories {
		if perCategory[cat] != want {
			t.Errorf("category %s has %d routes, want %d", cat, perCategory[cat], want)
		}
	}
	for guard, n := range perGuard {
		if n == 0 {
			t.Errorf("guard %s has no routes", guard)
		}
	}
	if len(perCategory) != len(wantCategories) {
		t.Errorf("inventory has %d categories, want %d: %v", len(perCategory), len(wantCategories), perCategory)
	}
}
