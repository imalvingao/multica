package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// TestCrossTenantSearchCollectionIsolation proves that the three workspace
// collection search endpoints (/api/issues/search, /api/projects/search and
// /api/docs/search) neither return another tenant's rows nor leak their
// identifiers when a tenant A member or tenant A admin targets tenant B.
//
// The workspace search routes are mounted behind RequireWorkspaceMember. A
// caller who is not a member of the target workspace is rejected with 404
// {"error":"workspace not found"} before any handler runs, and workspace search
// routes do not write audit events for either allowed or denied caller. The
// test also runs the same queries against the caller's own workspace and the
// tenant B owner's workspace so the fixture is demonstrably searchable when the
// tenant boundary is respected.
func TestCrossTenantSearchCollectionIsolation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")

	fA := newTenantGapFixture(t, "active")
	fB := newTenantGapFixture(t, "active")
	memberA, _ := fA.user("xsearch-member-a")
	adminA, _ := fA.user("xsearch-admin-a")
	adminB, _ := fB.user("xsearch-admin-b")
	fA.tenantMembership(memberA, "member", "active")
	fA.tenantMembership(adminA, "admin", "active")
	fB.tenantMembership(adminB, "admin", "active")

	wsA := fA.workspace("Cross-tenant search A")
	wsB := fB.workspace("Cross-tenant search B")
	fA.member(wsA, memberA, "member")
	fA.member(wsA, adminA, "owner")
	fB.member(wsB, adminB, "owner")
	tqCleanupFixture(t, fA)
	tqCleanupFixture(t, fB)

	if _, err := testPool.Exec(context.Background(), `UPDATE workspace SET issue_prefix='XSA' WHERE id=$1::uuid`, wsA); err != nil {
		t.Fatalf("set workspace A prefix: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE workspace SET issue_prefix='XSB' WHERE id=$1::uuid`, wsB); err != nil {
		t.Fatalf("set workspace B prefix: %v", err)
	}

	token := "xsearch" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	markerA := token + "-tenant-a-only"
	markerB := token + "-tenant-b-only"

	insertIssue := func(wsID, userID, title, description string, number int) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO issue (workspace_id, number, title, description, status, priority, creator_type, creator_id)
			VALUES ($1::uuid, $2, $3, $4, 'todo', 'high', 'member', $5::uuid)
			RETURNING id::text
		`, wsID, number, title, description, userID).Scan(&id); err != nil {
			t.Fatalf("create search issue: %v", err)
		}
		return id
	}
	issueA := insertIssue(wsA, memberA, markerA+" issue", token+" body", 11)
	issueB := insertIssue(wsB, adminB, markerB+" issue", token+" body", 12)
	projectA := fA.project(wsA, markerA+" project", "public", false)
	projectB := fB.project(wsB, markerB+" project", "public", false)

	insertDoc := func(wsID, userID, title, content string) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO doc (workspace_id, title, content, created_by_type, created_by_id, updated_by_type, updated_by_id)
			VALUES ($1::uuid, $2, $3, 'member', $4::uuid, 'member', $4::uuid)
			RETURNING id::text
		`, wsID, title, content, userID).Scan(&id); err != nil {
			t.Fatalf("create search doc: %v", err)
		}
		return id
	}
	docA := insertDoc(wsA, memberA, markerA+" doc", token+" body")
	docB := insertDoc(wsB, adminB, markerB+" doc", token+" body")
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM doc WHERE id = ANY($1::uuid[])`, []string{docA, docB})
	})

	router := chi.NewRouter()
	router.Use(middleware.RequireWorkspaceMember(testHandler.Queries))
	router.Get("/api/issues/search", testHandler.SearchIssues)
	router.Get("/api/projects/search", testHandler.SearchProjects)
	router.Get("/api/docs/search", testHandler.SearchDocs)

	search := func(userID, workspaceHeader, tenantHeader, workspaceQuery, path string) *httptest.ResponseRecorder {
		t.Helper()
		target := path + "?q=" + url.QueryEscape(token)
		if workspaceQuery != "" {
			target += "&workspace_id=" + url.QueryEscape(workspaceQuery)
		}
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("X-User-ID", userID)
		if tenantHeader != "" {
			req.Header.Set("X-Tenant-ID", tenantHeader)
		}
		if workspaceHeader != "" {
			req.Header.Set("X-Workspace-ID", workspaceHeader)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	paths := []string{"/api/issues/search", "/api/projects/search", "/api/docs/search"}

	// Own-tenant positive control: every collection returns the A row and none
	// of B's rows or identifiers.
	for _, path := range paths {
		rec := search(memberA, wsA, fA.tenantID, "", path)
		if rec.Code != http.StatusOK {
			t.Fatalf("own-tenant %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, markerA) {
			t.Fatalf("own-tenant %s missing own marker: %s", path, body)
		}
		for _, forbidden := range []string{markerB, wsB, issueB, projectB, docB, "XSB-12"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("own-tenant %s leaked cross-tenant value %q: %s", path, forbidden, body)
			}
		}
	}

	// Tenant B owner positive control proves B's matching rows are searchable
	// when the tenant boundary is respected.
	for _, path := range paths {
		rec := search(adminB, wsB, fB.tenantID, "", path)
		if rec.Code != http.StatusOK {
			t.Fatalf("tenant B %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, markerB) {
			t.Fatalf("tenant B %s missing own marker: %s", path, body)
		}
		for _, forbidden := range []string{markerA, wsA, issueA, projectA, docA, "XSA-11"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("tenant B %s leaked tenant A value %q: %s", path, forbidden, body)
			}
		}
	}

	// Cross-tenant attempts from tenant A member/admin are rejected by the
	// workspace middleware before the search handler runs. Cover header and
	// query selectors, including a request that tries to override a valid
	// workspace header with the tenant B workspace query parameter.
	type deniedCase struct {
		name           string
		userID         string
		workspaceHead  string
		workspaceQuery string
	}
	for _, tc := range []deniedCase{
		{name: "member header", userID: memberA, workspaceHead: wsB},
		{name: "admin header", userID: adminA, workspaceHead: wsB},
		{name: "member query", userID: memberA, workspaceQuery: wsB},
		{name: "admin override query", userID: adminA, workspaceHead: wsA, workspaceQuery: wsB},
	} {
		for _, path := range paths {
			rec := search(tc.userID, tc.workspaceHead, fA.tenantID, tc.workspaceQuery, path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want 404: %s", tc.name, path, rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "workspace not found") {
				t.Fatalf("%s %s error shape = %s, want workspace not found", tc.name, path, body)
			}
			for _, forbidden := range []string{markerB, wsB, issueB, projectB, docB, "XSB-12", token} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("%s %s rejected response leaked %q: %s", tc.name, path, forbidden, body)
				}
			}
		}
	}

	// Workspace search routes do not write audit rows for allowed or denied
	// callers. Platform content reads are audited separately; this assertion
	// records the implementation's audit behavior for the collection routes.
	for _, uid := range []string{memberA, adminA, adminB} {
		var count int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM audit_event WHERE actor_id=$1::uuid`, uid).Scan(&count); err != nil {
			t.Fatalf("count audit rows: %v", err)
		}
		if count != 0 {
			t.Fatalf("workspace search unexpectedly wrote %d audit rows for actor %s", count, uid)
		}
	}

	// Decode one positive response to verify the JSON response shape as well as
	// the raw-body leak checks above.
	rec := search(memberA, wsA, fA.tenantID, "", "/api/issues/search")
	var issuesPayload struct {
		Issues []struct {
			ID          string `json:"id"`
			WorkspaceID string `json:"workspace_id"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &issuesPayload); err != nil {
		t.Fatalf("decode own-tenant issue search: %v", err)
	}
	if len(issuesPayload.Issues) != 1 || issuesPayload.Issues[0].ID != issueA || issuesPayload.Issues[0].WorkspaceID != wsA {
		t.Fatalf("own-tenant issue search shape = %+v, want only %s", issuesPayload.Issues, issueA)
	}
}
