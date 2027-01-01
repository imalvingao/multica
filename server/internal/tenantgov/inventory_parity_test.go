package tenantgov_test

import (
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/tenantgov"
)

// TestRouteInventoryParity mounts the three unchanged registration functions on
// a fresh router and checks their routes exactly match tenantgov.RouteInventory.
func TestRouteInventoryParity(t *testing.T) {
	h := &handler.Handler{}
	r := chi.NewRouter()
	h.RegisterTenantSaaSRoutes(r)
	r.Route("/api/workspaces", func(r chi.Router) {
		r.Route("/{id}", func(r chi.Router) {
			h.RegisterTenantWorkspaceRoutes(r)
		})
	})
	r.Group(func(r chi.Router) {
		h.RegisterTenantAgentGovernanceRoutes(r)
	})

	mounted := map[string]bool{}
	err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted[method+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	inventory := map[string]bool{}
	var missing, extra []string
	for _, rt := range tenantgov.RouteInventory() {
		key := rt.Method + " " + rt.Pattern
		inventory[key] = true
		if !mounted[key] {
			missing = append(missing, key)
		}
	}
	for key := range mounted {
		if !inventory[key] {
			extra = append(extra, key)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 {
		t.Errorf("inventory lists routes not mounted by registration functions: %v", missing)
	}
	if len(extra) > 0 {
		t.Errorf("registration functions mount routes missing from inventory: %v", extra)
	}

	// Guard attachment parity: the middleware set on each route subtree must
	// match the guard declared in the inventory. chi.Walk does not expose
	// middleware names, so check the guard families by route prefix.
	for _, rt := range tenantgov.RouteInventory() {
		switch {
		case strings.HasPrefix(rt.Pattern, "/api/platform/tenants/{tid}/content"):
			if rt.Guard != tenantgov.GuardPlatformContentRead {
				t.Errorf("content route %s %s guard = %s, want content read guard", rt.Method, rt.Pattern, rt.Guard)
			}
		case strings.HasPrefix(rt.Pattern, "/api/platform/"):
			if rt.Guard != tenantgov.GuardPlatformSaaS {
				t.Errorf("platform route %s %s guard = %s, want platform_saas", rt.Method, rt.Pattern, rt.Guard)
			}
		case strings.HasPrefix(rt.Pattern, "/api/onboarding/"):
			if rt.Guard != tenantgov.GuardOnboarding {
				t.Errorf("onboarding route %s %s guard = %s, want onboarding", rt.Method, rt.Pattern, rt.Guard)
			}
		case strings.HasPrefix(rt.Pattern, "/api/tenants/"):
			if rt.Guard != tenantgov.GuardTenantControlPlane {
				t.Errorf("tenant route %s %s guard = %s, want tenant_control_plane", rt.Method, rt.Pattern, rt.Guard)
			}
		case rt.Pattern == "/api/workspaces/{id}/projects/{pid}/access-conversion":
			if rt.Guard != tenantgov.GuardPlatformSaaS {
				t.Errorf("access-conversion route guard = %s, want platform_saas", rt.Guard)
			}
		case strings.HasPrefix(rt.Pattern, "/api/workspaces/{id}/model-api"):
			if rt.Guard != tenantgov.GuardTenantControlPlane {
				t.Errorf("model-api workspace route guard = %s, want tenant_control_plane", rt.Guard)
			}
		case strings.HasPrefix(rt.Pattern, "/api/agents/"):
			if rt.Guard != tenantgov.GuardTenantModeFull {
				t.Errorf("agent route %s %s guard = %s, want tenant_mode_full", rt.Method, rt.Pattern, rt.Guard)
			}
		default:
			if rt.Guard != tenantgov.GuardTenantModeFull {
				t.Errorf("workspace join-request route %s %s guard = %s, want tenant_mode_full", rt.Method, rt.Pattern, rt.Guard)
			}
		}
	}
}
