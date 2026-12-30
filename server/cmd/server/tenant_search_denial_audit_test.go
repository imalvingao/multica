package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
)

type searchAuditTenantFixture struct {
	t            *testing.T
	tenantID     string
	userIDs      []string
	workspaceIDs []string
	issueIDs     []string
	projectIDs   []string
	docIDs       []string
}

func newSearchAuditTenantFixture(t *testing.T, label string) *searchAuditTenantFixture {
	t.Helper()
	f := &searchAuditTenantFixture{t: t}
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO tenant (name, status, source, activated_at)
		VALUES ($1, 'active', 'migration', now())
		RETURNING id::text
	`, "search-audit-"+label+"-"+suffix).Scan(&f.tenantID); err != nil {
		t.Fatalf("create tenant %s: %v", label, err)
	}
	t.Cleanup(f.cleanup)
	return f
}

func (f *searchAuditTenantFixture) cleanup() {
	ctx := context.Background()
	if len(f.docIDs) > 0 {
		_, _ = testPool.Exec(ctx, `DELETE FROM doc WHERE id = ANY($1::uuid[])`, f.docIDs)
	}
	if len(f.issueIDs) > 0 {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE id = ANY($1::uuid[])`, f.issueIDs)
	}
	if len(f.projectIDs) > 0 {
		_, _ = testPool.Exec(ctx, `DELETE FROM project WHERE id = ANY($1::uuid[])`, f.projectIDs)
	}
	if len(f.workspaceIDs) > 0 {
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE workspace_id = ANY($1::uuid[])`, f.workspaceIDs)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE id = ANY($1::uuid[])`, f.workspaceIDs)
	}
	_, _ = testPool.Exec(ctx, `DELETE FROM tenant_membership WHERE tenant_id=$1::uuid`, f.tenantID)
	_, _ = testPool.Exec(ctx, `DELETE FROM tenant WHERE id=$1::uuid`, f.tenantID)
	for _, uid := range f.userIDs {
		_, _ = testPool.Exec(ctx, `DELETE FROM user_authz_epoch WHERE user_id=$1::uuid`, uid)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id=$1::uuid`, uid)
	}
}

func (f *searchAuditTenantFixture) user(role string) (string, string) {
	f.t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email := fmt.Sprintf("search-audit-%s-%s@example.com", role, suffix)
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id::text
	`, role+" "+suffix, email).Scan(&id); err != nil {
		f.t.Fatalf("create user: %v", err)
	}
	f.userIDs = append(f.userIDs, id)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, $3, 'active')
	`, f.tenantID, id, role); err != nil {
		f.t.Fatalf("create tenant membership: %v", err)
	}
	return id, email
}

func (f *searchAuditTenantFixture) workspace(name, prefix string) string {
	f.t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO workspace (name, slug, description, issue_prefix, tenant_id)
		VALUES ($1, $2, '', $3, $4::uuid)
		RETURNING id::text
	`, name, "search-audit-"+suffix, prefix, f.tenantID).Scan(&id); err != nil {
		f.t.Fatalf("create workspace: %v", err)
	}
	f.workspaceIDs = append(f.workspaceIDs, id)
	return id
}

func (f *searchAuditTenantFixture) member(workspaceID, userID, role string) {
	f.t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO member (workspace_id, user_id, role)
		VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET role=EXCLUDED.role
	`, workspaceID, userID, role); err != nil {
		f.t.Fatalf("create workspace member: %v", err)
	}
}

func (f *searchAuditTenantFixture) issue(workspaceID, userID, title, description string, number int) string {
	f.t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue (workspace_id, number, title, description, status, priority, creator_type, creator_id)
		VALUES ($1::uuid, $2, $3, $4, 'todo', 'high', 'member', $5::uuid)
		RETURNING id::text
	`, workspaceID, number, title, description, userID).Scan(&id); err != nil {
		f.t.Fatalf("create issue: %v", err)
	}
	f.issueIDs = append(f.issueIDs, id)
	return id
}

func (f *searchAuditTenantFixture) project(workspaceID, title string) string {
	f.t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO project (workspace_id, title, visibility, legacy_access)
		VALUES ($1::uuid, $2, 'public', false)
		RETURNING id::text
	`, workspaceID, title).Scan(&id); err != nil {
		f.t.Fatalf("create project: %v", err)
	}
	f.projectIDs = append(f.projectIDs, id)
	return id
}

func (f *searchAuditTenantFixture) doc(workspaceID, userID, title, content string) string {
	f.t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO doc (workspace_id, title, content, created_by_type, created_by_id, updated_by_type, updated_by_id)
		VALUES ($1::uuid, $2, $3, 'member', $4::uuid, 'member', $4::uuid)
		RETURNING id::text
	`, workspaceID, title, content, userID).Scan(&id); err != nil {
		f.t.Fatalf("create doc: %v", err)
	}
	f.docIDs = append(f.docIDs, id)
	return id
}

// TestCrossTenantSearchDenialAuditThroughProductionRouter exercises the real
// production route chain (RequestMetadata, Auth, rate limiting, workspace
// authorization middleware and search handlers) for the six cross-tenant
// collection search attempts required by AC-24/P2-AUTH-04:
//
//	tenant A ordinary member  -> tenant B issues/projects/docs search
//	tenant A tenant admin     -> tenant B issues/projects/docs search
//
// Every denied attempt must return the generic 404 without leaking target
// existence, carry a server request ID, and leave exactly one queryable,
// desensitized denial audit row correlated to that request and actor. Own-tenant
// positive controls and tenant B owner searches must still return their data.
func TestCrossTenantSearchDenialAuditThroughProductionRouter(t *testing.T) {
	if testPool == nil || testToken == "" {
		t.Skip("no database connection")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	t.Setenv("PLATFORM_ADMIN_EMAILS", "")

	fA := newSearchAuditTenantFixture(t, "a")
	fB := newSearchAuditTenantFixture(t, "b")
	memberA, memberAEmail := fA.user("member")
	adminA, adminAEmail := fA.user("admin")
	adminB, adminBEmail := fB.user("admin")

	wsA := fA.workspace("Cross-tenant search audit A", "XSA")
	wsB := fB.workspace("Cross-tenant search audit B", "XSB")
	fA.member(wsA, memberA, "member")
	fA.member(wsA, adminA, "owner")
	fB.member(wsB, adminB, "owner")

	token := "xsearch" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	markerA := token + "-tenant-a-only"
	markerB := token + "-tenant-b-only"
	issueA := fA.issue(wsA, memberA, markerA+" issue", token+" body", 11)
	issueB := fB.issue(wsB, adminB, markerB+" issue", token+" body", 12)
	projectA := fA.project(wsA, markerA+" project")
	projectB := fB.project(wsB, markerB+" project")
	docA := fA.doc(wsA, memberA, markerA+" doc", token+" body")
	docB := fB.doc(wsB, adminB, markerB+" doc", token+" body")

	memberAToken, err := generateTestJWT(memberA, memberAEmail, "Search Audit Member A")
	if err != nil {
		t.Fatalf("generate member A JWT: %v", err)
	}
	adminAToken, err := generateTestJWT(adminA, adminAEmail, "Search Audit Admin A")
	if err != nil {
		t.Fatalf("generate admin A JWT: %v", err)
	}
	adminBToken, err := generateTestJWT(adminB, adminBEmail, "Search Audit Admin B")
	if err != nil {
		t.Fatalf("generate admin B JWT: %v", err)
	}

	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	search := func(jwtToken, workspaceID, tenantID, path string) *httptest.ResponseRecorder {
		t.Helper()
		target := path + "?q=" + url.QueryEscape(token)
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Workspace-ID", workspaceID)
		if tenantID != "" {
			req.Header.Set("X-Tenant-ID", tenantID)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	paths := []string{"/api/issues/search", "/api/projects/search", "/api/docs/search"}

	assertSearchResult := func(label, jwtToken, workspaceID, tenantID, marker, ownIssueID string, foreign []string) {
		t.Helper()
		for _, path := range paths {
			rec := search(jwtToken, workspaceID, tenantID, path)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s %s status = %d, want 200: %s", label, path, rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, marker) {
				t.Fatalf("%s %s missing own search marker: %s", label, path, body)
			}
			if path == "/api/issues/search" && !strings.Contains(body, ownIssueID) {
				t.Fatalf("%s %s missing own issue id %s: %s", label, path, ownIssueID, body)
			}
			for _, forbidden := range foreign {
				if forbidden == "" {
					continue
				}
				if strings.Contains(body, forbidden) {
					t.Fatalf("%s %s leaked cross-tenant value %q: %s", label, path, forbidden, body)
				}
			}
		}
	}

	// Positive controls: own-tenant search works for the tenant A member, the
	// tenant A tenant admin and the tenant B workspace owner.
	assertSearchResult("tenant A member own workspace", memberAToken, wsA, fA.tenantID, markerA, issueA, []string{markerB, wsB, issueB, projectB, docB, "XSB-12"})
	assertSearchResult("tenant A admin own workspace", adminAToken, wsA, fA.tenantID, markerA, issueA, []string{markerB, wsB, issueB, projectB, docB, "XSB-12"})
	assertSearchResult("tenant B owner own workspace", adminBToken, wsB, fB.tenantID, markerB, issueB, []string{markerA, wsA, issueA, projectA, docA, "XSA-11"})

	// Probe a nonexistent workspace so the response for an existing foreign
	// workspace can be compared against the same non-leaking 404 shape.
	missingRec := search(memberAToken, uuid.NewString(), fA.tenantID, "/api/issues/search")
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing workspace probe status = %d, want 404: %s", missingRec.Code, missingRec.Body.String())
	}
	missingBody := missingRec.Body.String()

	type denialResult struct {
		actorID string
		path    string
		request string
	}
	var denials []denialResult
	seenRequestIDs := map[string]bool{}

	for _, actor := range []struct {
		name  string
		id    string
		token string
	}{
		{name: "tenant A member", id: memberA, token: memberAToken},
		{name: "tenant A tenant admin", id: adminA, token: adminAToken},
	} {
		for _, path := range paths {
			rec := search(actor.token, wsB, fA.tenantID, path)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s %s status = %d, want 404: %s", actor.name, path, rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if body != missingBody || !strings.Contains(body, "workspace not found") {
				t.Fatalf("%s %s error body = %q, want generic 404 %q", actor.name, path, body, missingBody)
			}
			for _, forbidden := range []string{markerB, wsB, issueB, projectB, docB, "XSB-12", token} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("%s %s rejected response leaked %q: %s", actor.name, path, forbidden, body)
				}
			}
			requestID := rec.Header().Get("X-Request-ID")
			if requestID == "" {
				t.Fatalf("%s %s response missing X-Request-ID correlation header", actor.name, path)
			}
			if seenRequestIDs[requestID] {
				t.Fatalf("%s %s reused request ID %q", actor.name, path, requestID)
			}
			seenRequestIDs[requestID] = true

			var (
				category, action, actorType, gotActorID string
				targetType, targetID, result, reason    string
				tenantID, workspaceID, metadataRaw      string
				storedRequestID, ip                     string
				count                                   int
			)
			if err := testPool.QueryRow(context.Background(), `
				SELECT count(*) OVER (), category, action, actor_type, COALESCE(actor_id::text,''),
				       target_type, COALESCE(target_id::text,''), result, COALESCE(reason_code,''),
				       COALESCE(tenant_id::text,''), COALESCE(workspace_id::text,''), metadata::text,
				       COALESCE(request_id,''), COALESCE(ip,'')
				FROM audit_event
				WHERE actor_id = $1::uuid AND request_id = $2
			`, actor.id, requestID).Scan(&count, &category, &action, &actorType, &gotActorID,
				&targetType, &targetID, &result, &reason, &tenantID, &workspaceID,
				&metadataRaw, &storedRequestID, &ip); err != nil {
				t.Fatalf("%s %s query denial audit for request %s: %v", actor.name, path, requestID, err)
			}
			if count != 1 {
				t.Fatalf("%s %s denial audit rows for request %s = %d, want 1", actor.name, path, requestID, count)
			}
			if category != "auth" || action != middleware.WorkspaceAccessDeniedAction || result != "denied" {
				t.Fatalf("%s %s audit category/action/result = %s/%s/%s, want auth/%s/denied", actor.name, path, category, action, result, middleware.WorkspaceAccessDeniedAction)
			}
			if actorType != "user" || gotActorID != actor.id {
				t.Fatalf("%s %s audit actor = %s/%s, want user/%s", actor.name, path, actorType, gotActorID, actor.id)
			}
			if targetType != "workspace_access" || targetID != "" || tenantID != "" || workspaceID != "" {
				t.Fatalf("%s %s audit leaked target scope: target=%s/%q tenant=%q workspace=%q", actor.name, path, targetType, targetID, tenantID, workspaceID)
			}
			if reason != "workspace_not_found" || storedRequestID != requestID || ip == "" {
				t.Fatalf("%s %s audit reason/request_id/ip = %q/%q/%q, want workspace_not_found/%q/non-empty", actor.name, path, reason, storedRequestID, ip, requestID)
			}
			var meta map[string]any
			if err := json.Unmarshal([]byte(metadataRaw), &meta); err != nil {
				t.Fatalf("%s %s decode audit metadata %q: %v", actor.name, path, metadataRaw, err)
			}
			routePattern := strings.TrimSuffix(path, "/search") + "/*"
			if meta["method"] != http.MethodGet || meta["path"] != routePattern || meta["source"] != "session_bearer" {
				t.Fatalf("%s %s audit metadata method/path/source = %v/%v/%v, want GET/%s/session_bearer", actor.name, path, meta["method"], meta["path"], meta["source"], routePattern)
			}
			for _, forbidden := range []string{markerB, wsB, issueB, projectB, docB, "XSB-12", token} {
				if strings.Contains(metadataRaw, forbidden) {
					t.Fatalf("%s %s audit metadata leaked %q: %s", actor.name, path, forbidden, metadataRaw)
				}
			}
			var platformRows int
			if err := testPool.QueryRow(context.Background(), `
				SELECT count(*) FROM audit_event WHERE request_id = $1 AND category = 'platform_access'
			`, requestID).Scan(&platformRows); err != nil {
				t.Fatalf("%s %s query platform audit isolation: %v", actor.name, path, err)
			}
			if platformRows != 0 {
				t.Fatalf("%s %s denial wrote %d platform_access rows, want 0", actor.name, path, platformRows)
			}
			t.Logf("denial audit correlated: actor=%s actor_id=%s path=%s request_id=%s category=%s action=%s result=%s reason=%s",
				actor.name, actor.id, path, requestID, category, action, result, reason)
			denials = append(denials, denialResult{actorID: actor.id, path: path, request: requestID})
		}
	}
	if len(denials) != 6 {
		t.Fatalf("recorded %d cross-tenant search denials, want 6", len(denials))
	}
}
