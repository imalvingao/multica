package collabv1_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/handler"
)

func TestCollabV1RoutesWiring(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "dual")
	r := chi.NewRouter()
	h := &handler.Handler{}
	h.RegisterCollabV1Routes(r)
	if h.CollabV1 == nil {
		t.Fatal("RegisterCollabV1Routes did not mount the collabv1 router")
	}
	mounted := map[string]bool{}
	if err := chi.Walk(r, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted[method+" "+route] = true
		return nil
	}); err != nil {
		t.Fatalf("walk mounted routes: %v", err)
	}
	for _, path := range []string{
		"/templates",
		"/requirements",
		"/requirements/{id}/reviews",
		"/baselines",
		"/baselines/{id}/confirm",
		"/changes",
		"/changes/{id}/decide",
		"/solutions/{id}/activate",
		"/resolve",
	} {
		want := http.MethodPost + " " + collabv1.APIPrefix + path
		if !mounted[want] {
			t.Errorf("route %q is not mounted", want)
		}
	}
	for _, route := range []string{
		http.MethodGet + " /epics",
		http.MethodGet + " /epics/{id}",
		http.MethodPatch + " /epics/{id}",
		http.MethodDelete + " /epics/{id}",
		http.MethodGet + " /solutions",
		http.MethodGet + " /solutions/{id}",
		http.MethodPatch + " /solutions/{id}",
		http.MethodDelete + " /solutions/{id}",
		http.MethodGet + " /stories",
		http.MethodPost + " /stories",
		http.MethodGet + " /stories/{id}",
		http.MethodPatch + " /stories/{id}",
		http.MethodDelete + " /stories/{id}",
		http.MethodPost + " /stories/{id}/links",
		http.MethodPost + " /stories/{id}/dispatch",
	} {
		want := route
		if method, path, ok := strings.Cut(route, " "); ok {
			want = method + " " + collabv1.APIPrefix + path
		}
		if !mounted[want] {
			t.Errorf("route %q is not mounted", want)
		}
	}
	for _, path := range []string{"/events", "/events/options", "/context", "/context/options", "/audit", "/audit/options", "/audit/export"} {
		want := http.MethodGet + " " + collabv1.APIPrefix + path
		if !mounted[want] {
			t.Errorf("route %q is not mounted", want)
		}
	}
}
