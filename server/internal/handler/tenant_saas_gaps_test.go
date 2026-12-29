package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/notify"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ---------------------------------------------------------------------------
// Mode gating and env configuration (no database required)
// ---------------------------------------------------------------------------

func runGatedRequest(t *testing.T, mode, method, path string, mw func(http.Handler) http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	t.Setenv("MULTICA_TENANT_MODE", mode)
	h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	}))
	req := httptest.NewRequest(method, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errorCodeOf(t *testing.T, body []byte) string {
	t.Helper()
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode error response %q: %v", string(body), err)
	}
	return payload.Code
}

func TestTenantModeGateMatrix(t *testing.T) {
	t.Run("legacy hides tenant SaaS routes", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			mw     func(http.Handler) http.Handler
			method string
			path   string
		}{
			{"mode full", requireTenantModeFull, http.MethodGet, "/api/agents/a/transfers"},
			{"saas enabled", requireTenantSaaSEnabled, http.MethodGet, "/api/platform/tenants"},
			{"onboarding", requireTenantOnboardingMode, http.MethodPost, "/api/onboarding/applications"},
			{"control plane GET", requireTenantControlPlaneMode, http.MethodGet, "/api/tenants/t"},
			{"control plane POST", requireTenantControlPlaneMode, http.MethodPost, "/api/tenants/t/invitations"},
		} {
			rec := runGatedRequest(t, "legacy", tc.method, tc.path, tc.mw)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: status = %d, want 404: %s", tc.name, rec.Code, rec.Body.String())
			}
			if code := errorCodeOf(t, rec.Body.Bytes()); code != "not_found" {
				t.Fatalf("%s: code = %q, want not_found", tc.name, code)
			}
		}
	})

	t.Run("dual allows reads and migration confirmation only", func(t *testing.T) {
		if rec := runGatedRequest(t, "dual", http.MethodPost, "/api/platform/tenants", requireTenantSaaSEnabled); rec.Code != http.StatusOK {
			t.Fatalf("dual platform write: status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if rec := runGatedRequest(t, "dual", http.MethodGet, "/api/tenants/t/agents", requireTenantControlPlaneMode); rec.Code != http.StatusOK {
			t.Fatalf("dual tenant read: status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		for _, path := range []string{
			"/api/tenants/t/migration/conflicts/resolve",
			"/api/tenants/t/migration/access-conversion/batch",
		} {
			if rec := runGatedRequest(t, "dual", http.MethodPost, path, requireTenantControlPlaneMode); rec.Code != http.StatusOK {
				t.Fatalf("dual %s: status = %d, want 200: %s", path, rec.Code, rec.Body.String())
			}
		}
		for _, tc := range []struct {
			name string
			mw   func(http.Handler) http.Handler
			path string
		}{
			{"full", requireTenantModeFull, "/api/agents/a/transfers"},
			{"onboarding", requireTenantOnboardingMode, "/api/onboarding/applications"},
			{"tenant invitations", requireTenantControlPlaneMode, "/api/tenants/t/invitations"},
		} {
			rec := runGatedRequest(t, "dual", http.MethodPost, tc.path, tc.mw)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("dual %s: status = %d, want 403: %s", tc.name, rec.Code, rec.Body.String())
			}
			if code := errorCodeOf(t, rec.Body.Bytes()); code != "tenant_mode_unavailable" {
				t.Fatalf("dual %s: code = %q, want tenant_mode_unavailable", tc.name, code)
			}
		}
	})

	t.Run("tenant opens all SaaS routes", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			mw   func(http.Handler) http.Handler
			path string
		}{
			{"full", requireTenantModeFull, "/api/agents/a/transfers"},
			{"saas enabled", requireTenantSaaSEnabled, "/api/platform/tenants"},
			{"onboarding", requireTenantOnboardingMode, "/api/onboarding/applications"},
			{"control plane", requireTenantControlPlaneMode, "/api/tenants/t/invitations"},
		} {
			if rec := runGatedRequest(t, "tenant", http.MethodPost, tc.path, tc.mw); rec.Code != http.StatusOK {
				t.Fatalf("tenant %s: status = %d, want 200: %s", tc.name, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("unknown mode fails closed like legacy", func(t *testing.T) {
		if rec := runGatedRequest(t, "bogus", http.MethodGet, "/api/platform/tenants", requireTenantSaaSEnabled); rec.Code != http.StatusNotFound {
			t.Fatalf("unknown mode: status = %d, want 404", rec.Code)
		}
	})
}

func TestOnboardingEnabledPrecedence(t *testing.T) {
	cases := []struct {
		name       string
		tenantFlag string
		legacyFlag string
		want       bool
	}{
		{"tenant flag false overrides legacy true", "false", "true", false},
		{"tenant flag true", "true", "false", true},
		{"legacy fallback used when tenant flag empty", "", "false", false},
		{"legacy fallback true", "", "true", true},
		{"defaults on", "", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TENANT_ONBOARDING_ENABLED", tc.tenantFlag)
			t.Setenv("ONBOARDING_ENABLED", tc.legacyFlag)
			if got := onboardingEnabled(); got != tc.want {
				t.Fatalf("onboardingEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGetConfigOnboardingUsesTenantFlag(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("ONBOARDING_ENABLED", "true")

	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	t.Setenv("TENANT_ONBOARDING_ENABLED", "false")
	rec := testutil.Call(t, testHandler.GetConfig, testutil.JSONRequest(http.MethodGet, "/api/config", nil)).Want(http.StatusOK)
	var cfg struct {
		TenantMode        string `json:"tenant_mode"`
		OnboardingEnabled bool   `json:"onboarding_enabled"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg.TenantMode != "tenant" || cfg.OnboardingEnabled {
		t.Fatalf("tenant mode config = %+v, want tenant_mode=tenant onboarding_enabled=false", cfg)
	}

	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	t.Setenv("TENANT_ONBOARDING_ENABLED", "true")
	rec = testutil.Call(t, testHandler.GetConfig, testutil.JSONRequest(http.MethodGet, "/api/config", nil)).Want(http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg.OnboardingEnabled {
		t.Fatalf("legacy config must keep onboarding disabled: %+v", cfg)
	}
}

// ---------------------------------------------------------------------------
// Database fixture helpers
// ---------------------------------------------------------------------------

type tenantGapFixture struct {
	t          *testing.T
	tenantID   string
	userIDs    []string
	workspaces []string
	agentIDs   []string
	projectIDs []string
}

func newTenantGapFixture(t *testing.T, status string) *tenantGapFixture {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := &tenantGapFixture{t: t}
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO tenant (name, status, source, activated_at)
		VALUES ($1, $2, 'migration', CASE WHEN $2='active' THEN now() ELSE NULL END)
		RETURNING id::text
	`, fmt.Sprintf("tenant-gap-%s", suffix), status).Scan(&f.tenantID)
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	t.Cleanup(f.cleanup)
	return f
}

func (f *tenantGapFixture) cleanup() {
	ctx := context.Background()
	ws := f.workspaces
	if len(ws) > 0 {
		_, _ = testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id = ANY($1::uuid[]))`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM chat_session WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM autopilot_run WHERE autopilot_id IN (SELECT id FROM autopilot WHERE workspace_id = ANY($1::uuid[]))`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM autopilot WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM attachment WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace_join_request WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM project_member WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM migration_conflict_resolution WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM project WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM agent WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM member WHERE workspace_id = ANY($1::uuid[])`, ws)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE id = ANY($1::uuid[])`, ws)
	}
	_, _ = testPool.Exec(ctx, `DELETE FROM agent_scope_change_request WHERE tenant_id=$1::uuid`, f.tenantID)
	_, _ = testPool.Exec(ctx, `DELETE FROM agent_transfer WHERE tenant_id=$1::uuid`, f.tenantID)
	_, _ = testPool.Exec(ctx, `DELETE FROM tenant_invitation WHERE tenant_id=$1::uuid`, f.tenantID)
	_, _ = testPool.Exec(ctx, `DELETE FROM tenant_membership WHERE tenant_id=$1::uuid`, f.tenantID)
	_, _ = testPool.Exec(ctx, `DELETE FROM tenant WHERE id=$1::uuid`, f.tenantID)
	for _, uid := range f.userIDs {
		_, _ = testPool.Exec(ctx, `DELETE FROM platform_admin WHERE user_id=$1::uuid`, uid)
		_, _ = testPool.Exec(ctx, `DELETE FROM user_authz_epoch WHERE user_id=$1::uuid`, uid)
		_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE id=$1::uuid`, uid)
	}
}

func (f *tenantGapFixture) user(prefix string) (string, string) {
	f.t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	email := fmt.Sprintf("%s-%s@example.com", prefix, suffix)
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id::text
	`, prefix+" "+suffix, email).Scan(&id)
	if err != nil {
		f.t.Fatalf("create user: %v", err)
	}
	f.userIDs = append(f.userIDs, id)
	return id, email
}

func (f *tenantGapFixture) tenantMembership(userID, role, status string) {
	f.t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, $3, $4)
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET role=EXCLUDED.role, status=EXCLUDED.status, updated_at=now()
	`, f.tenantID, userID, role, status); err != nil {
		f.t.Fatalf("create tenant membership: %v", err)
	}
}

func (f *tenantGapFixture) workspace(name string) string {
	f.t.Helper()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO workspace (name, slug, description, issue_prefix, tenant_id)
		VALUES ($1, $2, '', 'TEN', $3::uuid)
		RETURNING id::text
	`, name, "gap-"+suffix, f.tenantID).Scan(&id)
	if err != nil {
		f.t.Fatalf("create workspace: %v", err)
	}
	f.workspaces = append(f.workspaces, id)
	return id
}

func (f *tenantGapFixture) member(wsID, userID, role string) {
	f.t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, $3)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET role=EXCLUDED.role
	`, wsID, userID, role); err != nil {
		f.t.Fatalf("create workspace member: %v", err)
	}
}

func (f *tenantGapFixture) agent(wsID, name, scopeType, scopeID, managerID, ownerID, lifecycle string) string {
	f.t.Helper()
	if lifecycle == "" {
		lifecycle = "active"
	}
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config, runtime_id,
			visibility, permission_mode, max_concurrent_tasks, owner_id,
			tenant_id, scope_type, scope_id, lifecycle_status, manager_user_id, created_by, legacy_invocation
		) VALUES ($1::uuid, $2, '', 'cloud', '{}'::jsonb, NULL, 'workspace', 'public_to', 1, $3::uuid,
		          $4::uuid, $5, $6::uuid, $7, $8::uuid, $9::uuid, true)
		RETURNING id::text
	`, wsID, name, ownerID, f.tenantID, scopeType, scopeID, lifecycle, managerID, managerID).Scan(&id)
	if err != nil {
		f.t.Fatalf("create agent: %v", err)
	}
	f.agentIDs = append(f.agentIDs, id)
	return id
}

func (f *tenantGapFixture) project(wsID, title, visibility string, legacyAccess bool) string {
	f.t.Helper()
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO project (workspace_id, title, visibility, legacy_access)
		VALUES ($1::uuid, $2, $3, $4) RETURNING id::text
	`, wsID, title, visibility, legacyAccess).Scan(&id)
	if err != nil {
		f.t.Fatalf("create project: %v", err)
	}
	f.projectIDs = append(f.projectIDs, id)
	return id
}

func (f *tenantGapFixture) platformAdmin(userID string) {
	f.t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO platform_admin (user_id, role, created_by_system)
		VALUES ($1::uuid, 'super_admin', true) ON CONFLICT (user_id) DO NOTHING
	`, userID); err != nil {
		f.t.Fatalf("grant platform admin: %v", err)
	}
}

// ---------------------------------------------------------------------------
// 1. Restricted guest workspace listing
// ---------------------------------------------------------------------------

func TestRestrictedGuestListsOriginalWorkspaces(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("guest-list-admin")
	f.tenantMembership(adminID, "admin", "active")
	guestID, _ := f.user("guest-list-guest")
	f.tenantMembership(guestID, "guest", "restricted")
	wsID := f.workspace("Guest workspace")
	f.member(wsID, adminID, "owner")
	f.member(wsID, guestID, "guest")

	req := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodGet, "/api/workspaces", nil),
		"X-User-ID", guestID,
		"X-Tenant-ID", f.tenantID,
	)
	rec := testutil.Call(t, testHandler.ListWorkspaces, req).Want(http.StatusOK)
	var got []struct {
		ID           string `json:"id"`
		TenantID     string `json:"tenant_id"`
		TenantStatus string `json:"tenant_status"`
		JoinState    string `json:"join_state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode workspaces: %v", err)
	}
	if len(got) != 1 || got[0].ID != wsID {
		t.Fatalf("restricted guest workspaces = %+v, want [%s]", got, wsID)
	}
	if got[0].TenantID != f.tenantID || got[0].TenantStatus != "active" || got[0].JoinState != "joined" {
		t.Fatalf("restricted guest workspace tenant fields = %+v", got[0])
	}

	// Restricted guests are still rejected by tenant management surfaces.
	managementReq := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/members", nil),
		"X-User-ID", guestID,
	)
	managementReq = testutil.WithURLParams(managementReq, "tid", f.tenantID)
	mrec := testutil.Call(t, testHandler.ListTenantMembers, managementReq).Want(http.StatusForbidden)
	if code := errorCodeOf(t, mrec.Body.Bytes()); code == "" {
		t.Fatal("expected a machine error code for restricted guest management access")
	}
}

// ---------------------------------------------------------------------------
// 2. AgentResponse governance fields + lifecycle
// ---------------------------------------------------------------------------

func TestAgentResponseGovernanceFieldsAndPauseResume(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerID, _ := f.user("agent-gov-owner")
	f.tenantMembership(ownerID, "admin", "active")
	wsID := f.workspace("Agent gov workspace")
	f.member(wsID, ownerID, "owner")
	agentID := f.agent(wsID, "Governed agent", "workspace", wsID, ownerID, ownerID, "active")

	pauseReq := testutil.WithURLParams(
		testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/pause", map[string]any{"reason": "maintenance"}), "X-User-ID", ownerID),
		"id", agentID,
	)
	prec := testutil.Call(t, testHandler.SetAgentPaused(true), pauseReq).Want(http.StatusOK)
	var pauseResp struct {
		ID              string  `json:"id"`
		LifecycleStatus string  `json:"lifecycle_status"`
		PausedAt        *string `json:"paused_at"`
		PauseReason     *string `json:"pause_reason"`
		Paused          bool    `json:"paused"`
	}
	if err := json.Unmarshal(prec.Body.Bytes(), &pauseResp); err != nil {
		t.Fatalf("decode pause response: %v", err)
	}
	if pauseResp.ID != agentID || pauseResp.LifecycleStatus != "suspended" || !pauseResp.Paused || pauseResp.PausedAt == nil || pauseResp.PauseReason == nil || *pauseResp.PauseReason != "maintenance" {
		t.Fatalf("pause response = %+v", pauseResp)
	}

	getReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/agents/"+agentID, nil), "id", agentID),
		"X-User-ID", ownerID,
		"X-Workspace-ID", wsID,
	)
	rec := testutil.Call(t, testHandler.GetAgent, getReq).Want(http.StatusOK)
	var got AgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode agent response: %v", err)
	}
	if got.TenantID == nil || *got.TenantID != f.tenantID {
		t.Fatalf("tenant_id = %v, want %s", got.TenantID, f.tenantID)
	}
	if got.ScopeType != "workspace" || got.ScopeID == nil || *got.ScopeID != wsID {
		t.Fatalf("scope fields = %q %v", got.ScopeType, got.ScopeID)
	}
	if got.LifecycleStatus != "suspended" || got.PausedAt == nil || got.PauseReason == nil || *got.PauseReason != "maintenance" {
		t.Fatalf("lifecycle fields = %q %v %v", got.LifecycleStatus, got.PausedAt, got.PauseReason)
	}
	if got.ManagerUserID == nil || *got.ManagerUserID != ownerID {
		t.Fatalf("manager_user_id = %v, want %s", got.ManagerUserID, ownerID)
	}
	if got.CreatedBy == nil || *got.CreatedBy != ownerID {
		t.Fatalf("created_by = %v, want %s", got.CreatedBy, ownerID)
	}
	if !got.LegacyInvocation {
		t.Fatal("legacy_invocation = false, want true")
	}
	if got.ScopeChangePending || got.PendingTransferID != nil {
		t.Fatalf("unexpected pending flags: scope=%v transfer=%v", got.ScopeChangePending, got.PendingTransferID)
	}

	resumeReq := testutil.WithURLParams(
		testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/resume", map[string]any{}), "X-User-ID", ownerID),
		"id", agentID,
	)
	rec = testutil.Call(t, testHandler.SetAgentPaused(false), resumeReq).Want(http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &pauseResp); err != nil {
		t.Fatalf("decode resume response: %v", err)
	}
	if pauseResp.LifecycleStatus != "active" || pauseResp.Paused || pauseResp.PausedAt != nil || pauseResp.PauseReason != nil {
		t.Fatalf("resume response = %+v", pauseResp)
	}
}

// ---------------------------------------------------------------------------
// 3. Tenant agent list, scope-change approval flags, transfers
// ---------------------------------------------------------------------------

func TestTenantAgentsListAllScopesAndFilter(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tenant-agents-admin")
	f.tenantMembership(adminID, "admin", "active")
	wsID := f.workspace("Tenant agents workspace")
	f.member(wsID, adminID, "owner")
	projectID := f.project(wsID, "Agents project", "workspace", false)

	tenantAgent := f.agent(wsID, "Tenant scope", "tenant", f.tenantID, adminID, adminID, "active")
	workspaceAgent := f.agent(wsID, "Workspace scope", "workspace", wsID, adminID, adminID, "active")
	projectAgent := f.agent(wsID, "Project scope", "project", projectID, adminID, adminID, "active")
	personalAgent := f.agent(wsID, "Personal scope", "personal", adminID, adminID, adminID, "active")

	list := func(query string) (*testutil.Response, map[string]any) {
		req := testutil.WithHeaders(
			testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/agents"+query, nil),
			"X-User-ID", adminID,
		)
		req = testutil.WithURLParams(req, "tid", f.tenantID)
		rec := testutil.Call(t, testHandler.ListTenantAgents, req)
		var payload map[string]any
		if rec.Code == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode tenant agents: %v", err)
			}
		}
		return rec, payload
	}

	rec, payload := list("")
	if rec.Code != http.StatusOK {
		t.Fatalf("list tenant agents: status %d: %s", rec.Code, rec.Body.String())
	}
	items, _ := payload["items"].([]any)
	seen := map[string]string{}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		seen[fmt.Sprint(item["id"])] = fmt.Sprint(item["scope_type"])
	}
	for id, wantScope := range map[string]string{
		tenantAgent: "tenant", workspaceAgent: "workspace", projectAgent: "project", personalAgent: "personal",
	} {
		if seen[id] != wantScope {
			t.Fatalf("tenant agent list scope for %s = %q, want %q (all=%v)", id, seen[id], wantScope, seen)
		}
	}
	if _, ok := payload["pending_scope_change_count"]; !ok {
		t.Fatalf("missing pending_scope_change_count in %v", payload)
	}
	if _, ok := payload["pending_transfer_count"]; !ok {
		t.Fatalf("missing pending_transfer_count in %v", payload)
	}

	rec, payload = list("?scope_type=project")
	if rec.Code != http.StatusOK {
		t.Fatalf("filtered tenant agents: status %d: %s", rec.Code, rec.Body.String())
	}
	filtered, _ := payload["items"].([]any)
	if len(filtered) != 1 {
		t.Fatalf("filtered items = %v, want exactly the project agent", filtered)
	}
	if item, _ := filtered[0].(map[string]any); item["id"] != projectAgent {
		t.Fatalf("filtered item id = %v, want %s", item["id"], projectAgent)
	}

	rec, _ = list("?scope_type=bogus")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid scope filter: status %d, want 422: %s", rec.Code, rec.Body.String())
	}
}

func TestScopeChangeApprovalFlags(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("scope-admin")
	memberBID, _ := f.user("scope-b")
	memberCID, _ := f.user("scope-c")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberBID, "member", "active")
	f.tenantMembership(memberCID, "member", "active")

	ws1 := f.workspace("Scope ws1")
	ws2 := f.workspace("Scope ws2")
	ws3 := f.workspace("Scope ws3")
	f.member(ws1, adminID, "owner")
	f.member(ws2, memberBID, "owner")
	f.member(ws3, memberCID, "owner")

	// C owns an agent in ws3 (same manager, different tenant member) and asks
	// to move it to ws1, where tenant admin A is owner: A can decide it.
	agentC := f.agent(ws3, "C agent", "workspace", ws3, memberCID, memberCID, "active")
	createReq := testutil.WithURLParams(
		testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentC+"/scope-change-requests", map[string]any{
			"to_scope_type": "workspace",
			"to_scope_id":   ws1,
			"reason":        "move to shared workspace",
		}), "X-User-ID", memberCID),
		"id", agentC,
	)
	rec := testutil.Call(t, testHandler.CreateAgentScopeChangeRequest, createReq).Want(http.StatusCreated)
	var created map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created scope change: %v", err)
	}
	if created["id"] == nil || created["agent_id"] != agentC || created["status"] != "pending" || created["self_request"] != true {
		t.Fatalf("created scope-change payload = %v", created)
	}

	// A owns an agent in ws1 and asks to move it to ws2: self request, cannot decide.
	agentA := f.agent(ws1, "A agent", "workspace", ws1, adminID, adminID, "active")
	selfReq := testutil.WithURLParams(
		testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentA+"/scope-change-requests", map[string]any{
			"to_scope_type": "workspace",
			"to_scope_id":   ws2,
		}), "X-User-ID", adminID),
		"id", agentA,
	)
	testutil.Call(t, testHandler.CreateAgentScopeChangeRequest, selfReq).Want(http.StatusCreated)

	listReq := testutil.WithHeaders(
		testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/scope-change-requests?status=pending", nil),
		"X-User-ID", adminID,
	)
	listReq = testutil.WithURLParams(listReq, "tid", f.tenantID)
	rec = testutil.Call(t, testHandler.ListTenantScopeChangeRequests, listReq).Want(http.StatusOK)
	var list struct {
		Items []struct {
			ID            string `json:"id"`
			AgentID       string `json:"agent_id"`
			AgentName     string `json:"agent_name"`
			RequesterName string `json:"requester_name"`
			CanDecide     bool   `json:"can_decide"`
			SelfRequest   bool   `json:"self_request"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode tenant scope-change list: %v", err)
	}
	byAgent := map[string]int{}
	for i, it := range list.Items {
		byAgent[it.AgentID] = i
		if it.AgentName == "" || it.RequesterName == "" {
			t.Fatalf("scope-change item missing names: %+v", it)
		}
	}
	cItem, ok := byAgent[agentC]
	if !ok {
		t.Fatalf("scope-change list missing C agent request: %+v", list.Items)
	}
	if !list.Items[cItem].CanDecide || list.Items[cItem].SelfRequest {
		t.Fatalf("C request flags = %+v, want can_decide=true self_request=false", list.Items[cItem])
	}
	aItem, ok := byAgent[agentA]
	if !ok {
		t.Fatalf("scope-change list missing A agent request: %+v", list.Items)
	}
	if list.Items[aItem].CanDecide || !list.Items[aItem].SelfRequest {
		t.Fatalf("A request flags = %+v, want can_decide=false self_request=true", list.Items[aItem])
	}

	// AgentResponse reflects the pending scope-change request.
	getReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/agents/"+agentC, nil), "id", agentC),
		"X-User-ID", memberCID,
		"X-Workspace-ID", ws3,
	)
	rec = testutil.Call(t, testHandler.GetAgent, getReq).Want(http.StatusOK)
	var agentResp AgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &agentResp); err != nil {
		t.Fatalf("decode agent: %v", err)
	}
	if !agentResp.ScopeChangePending {
		t.Fatal("scope_change_pending = false, want true for pending request")
	}
}

func TestAgentTransferLifecycleAndVisibility(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("transfer-admin")
	recipientID, _ := f.user("transfer-recipient")
	rejecterID, _ := f.user("transfer-rejecter")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(recipientID, "member", "active")
	f.tenantMembership(rejecterID, "member", "active")
	wsID := f.workspace("Transfer workspace")
	f.member(wsID, adminID, "owner")
	f.member(wsID, recipientID, "member")
	f.member(wsID, rejecterID, "member")
	agentID := f.agent(wsID, "Transfer agent", "workspace", wsID, adminID, adminID, "active")

	createTransfer := func(actor, toUser string) *testutil.Response {
		req := testutil.WithURLParams(
			testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers", map[string]any{
				"to_user_id": toUser, "reason": "handover",
			}), "X-User-ID", actor),
			"id", agentID,
		)
		return testutil.Call(t, testHandler.CreateAgentTransfer, req)
	}

	rec := createTransfer(adminID, recipientID)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create transfer: status %d: %s", rec.Code, rec.Body.String())
	}
	var transfer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &transfer); err != nil {
		t.Fatalf("decode transfer: %v", err)
	}
	transferID, _ := transfer["id"].(string)
	if transferID == "" || transfer["agent_id"] != agentID || transfer["agent_name"] != "Transfer agent" ||
		transfer["to_user_id"] != recipientID || transfer["status"] != "pending" || transfer["can_accept"] != false {
		t.Fatalf("created transfer payload = %v", transfer)
	}
	if transfer["from_user_name"] == "" || transfer["to_user_name"] == "" {
		t.Fatalf("transfer missing user names: %v", transfer)
	}

	var lifecycle, pauseReason string
	if err := testPool.QueryRow(context.Background(), `SELECT lifecycle_status, COALESCE(pause_reason,'') FROM agent WHERE id=$1::uuid`, agentID).Scan(&lifecycle, &pauseReason); err != nil {
		t.Fatalf("load agent lifecycle: %v", err)
	}
	if lifecycle != "paused_pending_transfer" || pauseReason != "pending_transfer" {
		t.Fatalf("agent lifecycle=%q pause_reason=%q after transfer create", lifecycle, pauseReason)
	}

	// AgentResponse now reports the pending transfer id.
	getReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/agents/"+agentID, nil), "id", agentID),
		"X-User-ID", adminID,
		"X-Workspace-ID", wsID,
	)
	rec = testutil.Call(t, testHandler.GetAgent, getReq).Want(http.StatusOK)
	var agentResp AgentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &agentResp); err != nil {
		t.Fatalf("decode agent: %v", err)
	}
	if agentResp.PendingTransferID == nil || *agentResp.PendingTransferID != transferID {
		t.Fatalf("pending_transfer_id = %v, want %s", agentResp.PendingTransferID, transferID)
	}
	if agentResp.LifecycleStatus != "paused_pending_transfer" {
		t.Fatalf("agent lifecycle_status = %q, want paused_pending_transfer", agentResp.LifecycleStatus)
	}

	// Recipient sees the transfer with can_accept=true.
	listReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/agents/"+agentID+"/transfers", nil), "id", agentID),
		"X-User-ID", recipientID,
	)
	rec = testutil.Call(t, testHandler.ListAgentTransfers, listReq).Want(http.StatusOK)
	var transferList struct {
		Items []struct {
			ID         string `json:"id"`
			CanAccept  bool   `json:"can_accept"`
			AgentName  string `json:"agent_name"`
			ToUserName string `json:"to_user_name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &transferList); err != nil {
		t.Fatalf("decode transfer list: %v", err)
	}
	if len(transferList.Items) != 1 || transferList.Items[0].ID != transferID || !transferList.Items[0].CanAccept ||
		transferList.Items[0].AgentName != "Transfer agent" || transferList.Items[0].ToUserName == "" {
		t.Fatalf("recipient transfer list = %+v", transferList)
	}

	// Tenant admin pending transfer endpoint includes the request.
	pendingReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/agents?pending=transfer", nil), "tid", f.tenantID),
		"X-User-ID", adminID,
	)
	rec = testutil.Call(t, testHandler.ListTenantAgents, pendingReq).Want(http.StatusOK)
	var pendingList struct {
		Items []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pendingList); err != nil {
		t.Fatalf("decode pending transfers: %v", err)
	}
	if len(pendingList.Items) != 1 || pendingList.Items[0].ID != transferID || pendingList.Items[0].Status != "pending" {
		t.Fatalf("pending transfer list = %+v", pendingList)
	}

	acceptReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers/"+transferID+"/accept", map[string]any{}), "id", agentID, "transferId", transferID),
		"X-User-ID", recipientID,
	)
	rec = testutil.Call(t, testHandler.DecideAgentTransfer(true), acceptReq).Want(http.StatusOK)
	transfer = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &transfer); err != nil {
		t.Fatalf("decode accepted transfer: %v", err)
	}
	if transfer["id"] != transferID || transfer["status"] != "accepted" || transfer["manager_user_id"] != recipientID {
		t.Fatalf("accepted transfer payload = %v", transfer)
	}
	var managerID, newOwnerID string
	if err := testPool.QueryRow(context.Background(), `SELECT COALESCE(manager_user_id::text,''), COALESCE(owner_id::text,''), lifecycle_status FROM agent WHERE id=$1::uuid`, agentID).Scan(&managerID, &newOwnerID, &lifecycle); err != nil {
		t.Fatalf("load agent after accept: %v", err)
	}
	if managerID != recipientID || newOwnerID != recipientID || lifecycle != "active" {
		t.Fatalf("agent after accept: manager=%s owner=%s lifecycle=%s", managerID, newOwnerID, lifecycle)
	}

	// Now the new manager requests a transfer to the third user, who rejects it:
	// the agent returns to active and keeps the current manager.
	rec = createTransfer(recipientID, rejecterID)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create second transfer: status %d: %s", rec.Code, rec.Body.String())
	}
	transfer = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &transfer); err != nil {
		t.Fatalf("decode second transfer: %v", err)
	}
	secondID, _ := transfer["id"].(string)
	if secondID == "" {
		t.Fatalf("second transfer missing id: %v", transfer)
	}
	rejectReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers/"+secondID+"/reject", map[string]any{}), "id", agentID, "transferId", secondID),
		"X-User-ID", rejecterID,
	)
	rec = testutil.Call(t, testHandler.DecideAgentTransfer(false), rejectReq).Want(http.StatusOK)
	transfer = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &transfer); err != nil {
		t.Fatalf("decode rejected transfer: %v", err)
	}
	if transfer["status"] != "rejected" {
		t.Fatalf("rejected transfer payload = %v", transfer)
	}
	if err := testPool.QueryRow(context.Background(), `SELECT COALESCE(manager_user_id::text,''), lifecycle_status FROM agent WHERE id=$1::uuid`, agentID).Scan(&managerID, &lifecycle); err != nil {
		t.Fatalf("load agent after reject: %v", err)
	}
	if managerID != recipientID || lifecycle != "active" {
		t.Fatalf("agent after reject: manager=%s lifecycle=%s", managerID, lifecycle)
	}
}

// ---------------------------------------------------------------------------
// 4. Tenant-scoped migration reports and conflict resolution
// ---------------------------------------------------------------------------

func seedTenantMigrationData(t *testing.T, f *tenantGapFixture, prefix string) (adminID, wsID, projectID, guestID string) {
	t.Helper()
	adminID, _ = f.user(prefix + "-admin")
	f.tenantMembership(adminID, "admin", "active")
	wsID = f.workspace(prefix + " workspace")
	f.member(wsID, adminID, "owner")
	projectID = f.project(wsID, prefix+" legacy project", "workspace", true)
	guestID, _ = f.user(prefix + "-guest")
	f.member(wsID, guestID, "guest")
	f.tenantMembership(guestID, "guest", "restricted")
	return
}

func TestTenantMigrationReportIsolation(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f1 := newTenantGapFixture(t, "active")
	admin1, ws1, project1, guest1 := seedTenantMigrationData(t, f1, "mig-one")
	f2 := newTenantGapFixture(t, "active")
	admin2, ws2, project2, guest2 := seedTenantMigrationData(t, f2, "mig-two")
	f2.platformAdmin(admin2)

	report := func(tenantID, actor string) map[string]any {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/tenants/"+tenantID+"/migration/reports", nil), "X-User-ID", actor)
		req = testutil.WithURLParams(req, "tid", tenantID)
		rec := testutil.Call(t, testHandler.ListTenantMigrationReports, req).Want(http.StatusOK)
		var payload map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode migration report: %v", err)
		}
		return payload
	}

	payload := report(f1.tenantID, admin1)
	if payload["tenant_id"] != f1.tenantID {
		t.Fatalf("tenant_id = %v, want %s", payload["tenant_id"], f1.tenantID)
	}
	if payload["pending_project_count"] != float64(1) || payload["pending_guest_count"] != float64(1) {
		t.Fatalf("pending counts = projects %v guests %v, want 1/1", payload["pending_project_count"], payload["pending_guest_count"])
	}
	conflicts, _ := payload["conflicts"].([]any)
	if len(conflicts) == 0 {
		t.Fatal("expected conflict items in tenant report")
	}
	var foundProject, foundGuest bool
	for _, raw := range conflicts {
		item, _ := raw.(map[string]any)
		if item["workspace_id"] == ws2 || item["user_id"] == guest2 {
			t.Fatalf("tenant 1 report leaked tenant 2 conflict: %v", item)
		}
		if item["type"] == "legacy_project_visibility" {
			foundProject = true
			if item["project_id"] != project1 || item["project_title"] != "mig-one legacy project" || item["workspace_name"] != "mig-one workspace" {
				t.Fatalf("project conflict display fields = %v", item)
			}
			hash, _ := item["hash"].(string)
			if !strings.HasPrefix(hash, "sha256:") || item["member_count"] == nil {
				t.Fatalf("project conflict hash/member_count = %v", item)
			}
		}
		if item["type"] == "guest_membership" {
			foundGuest = true
			email, _ := item["user_email"].(string)
			if item["user_id"] != guest1 || item["user_name"] == "" || !strings.Contains(email, "***") {
				t.Fatalf("guest conflict display fields = %v", item)
			}
		}
	}
	if !foundProject || !foundGuest {
		t.Fatalf("missing expected conflict types: project=%v guest=%v (%v)", foundProject, foundGuest, conflicts)
	}

	// Cross-tenant conflict resolution must not find tenant 2's conflict.
	resolveReq := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/tenants/"+f1.tenantID+"/migration/conflicts/resolve", map[string]any{
		"items": []map[string]any{{
			"conflict_id":   "project-workspace:" + project2,
			"decision":      "keep_legacy",
			"expected_hash": "sha256:any",
		}},
	}), "X-User-ID", admin1)
	resolveReq = testutil.WithURLParams(resolveReq, "tid", f1.tenantID)
	rec := testutil.Call(t, testHandler.TenantResolveConflicts, resolveReq).Want(http.StatusConflict)
	var resolved struct {
		Items []struct {
			ConflictID string `json:"conflict_id"`
			Status     string `json:"status"`
			Code       string `json:"code"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resolved); err != nil {
		t.Fatalf("decode resolve response: %v", err)
	}
	if len(resolved.Items) != 1 || resolved.Items[0].Status != "error" || resolved.Items[0].Code != "not_found" {
		t.Fatalf("cross-tenant resolve result = %+v, want not_found", resolved)
	}

	// Platform proxy report is scoped to the target tenant as well.
	platformReq := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/platform/tenants/"+f2.tenantID+"/migration/reports", nil), "X-User-ID", admin2)
	platformReq = testutil.WithURLParams(platformReq, "tid", f2.tenantID)
	rec = testutil.Call(t, testHandler.PlatformMigrationReports, platformReq).Want(http.StatusOK)
	var platformReport map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &platformReport); err != nil {
		t.Fatalf("decode platform migration report: %v", err)
	}
	if platformReport["tenant_id"] != f2.tenantID {
		t.Fatalf("platform report tenant_id = %v, want %s", platformReport["tenant_id"], f2.tenantID)
	}
	for _, raw := range platformReport["conflicts"].([]any) {
		item, _ := raw.(map[string]any)
		if item["workspace_id"] == ws1 || item["user_id"] == guest1 {
			t.Fatalf("platform tenant 2 report leaked tenant 1 conflict: %v", item)
		}
		if pid, _ := item["project_id"].(string); pid != "" && pid != project2 {
			t.Fatalf("platform tenant 2 report contains unexpected project: %v", item)
		}
	}

	// Access conversion preview exposes the flat contract consumed by the UI.
	previewReq := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/workspaces/"+ws1+"/projects/"+project1+"/access-conversion", map[string]any{"mode": "preview"}), "X-User-ID", admin1)
	previewReq = testutil.WithURLParams(previewReq, "id", ws1, "pid", project1)
	rec = testutil.Call(t, testHandler.AccessConversion, previewReq).Want(http.StatusOK)
	var preview struct {
		ProjectID    string `json:"project_id"`
		ExpectedHash string `json:"expected_hash"`
		WillAdd      []struct {
			UserID string `json:"user_id"`
			Name   string `json:"name"`
			Email  string `json:"email"`
		} `json:"will_add"`
		WillRemove       []any `json:"will_remove"`
		SelfGrantBlocked bool  `json:"self_grant_blocked"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
		t.Fatalf("decode conversion preview: %v", err)
	}
	if preview.ProjectID != project1 || !strings.HasPrefix(preview.ExpectedHash, "sha256:") || preview.WillAdd == nil || preview.WillRemove == nil {
		t.Fatalf("conversion preview = %+v", preview)
	}
	if len(preview.WillAdd) != 1 || preview.WillAdd[0].UserID != admin1 || preview.WillAdd[0].Name == "" || !strings.Contains(preview.WillAdd[0].Email, "***") {
		t.Fatalf("conversion preview members = %+v", preview.WillAdd)
	}
	if !preview.SelfGrantBlocked {
		t.Fatal("conversion preview self_grant_blocked = false, want true for actor being added")
	}
}

// ---------------------------------------------------------------------------
// 5. Invitation envelope + tenant invitation accept/decline
// ---------------------------------------------------------------------------

func TestTenantInvitationEnvelopeAndAccept(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "pending_admin")
	inviterID, _ := f.user("invite-inviter")
	inviteeID, inviteeEmail := f.user("invite-target")
	f.tenantMembership(inviterID, "admin", "active")

	var inviteID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, 'admin', 'pending', now() + interval '7 days')
		RETURNING id::text
	`, f.tenantID, inviterID, inviteeEmail).Scan(&inviteID); err != nil {
		t.Fatalf("create tenant invitation: %v", err)
	}

	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/invitations", nil), "X-User-ID", inviteeID)
	rec := testutil.Call(t, testHandler.ListMyInvitations, req).Want(http.StatusOK)
	var envelope struct {
		TenantInvitations    []map[string]any `json:"tenant_invitations"`
		WorkspaceInvitations []any            `json:"workspace_invitations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode invitations envelope: %v", err)
	}
	if envelope.WorkspaceInvitations == nil {
		t.Fatal("workspace_invitations must be an array in the envelope")
	}
	found := false
	for _, it := range envelope.TenantInvitations {
		if it["id"] == inviteID && it["tenant_id"] == f.tenantID && it["tenant_name"] != "" && it["role"] == "admin" && it["status"] == "pending" {
			found = true
		}
	}
	if !found {
		t.Fatalf("tenant invitation not listed in envelope: %+v", envelope)
	}

	acceptReq := testutil.WithHeaders(testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/invitations/"+inviteID+"/accept", map[string]any{}), "id", inviteID), "X-User-ID", inviteeID)
	rec = testutil.Call(t, testHandler.AcceptInvitation, acceptReq).Want(http.StatusOK)
	var accepted map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &accepted); err != nil {
		t.Fatalf("decode accept response: %v", err)
	}
	if accepted["status"] != "accepted" || accepted["tenant_id"] != f.tenantID || accepted["tenant_status"] != "active" || accepted["role"] != "admin" {
		t.Fatalf("accept response = %+v", accepted)
	}
	var tenantStatus, memberRole, inviteStatus string
	if err := testPool.QueryRow(context.Background(), `SELECT status FROM tenant WHERE id=$1::uuid`, f.tenantID).Scan(&tenantStatus); err != nil {
		t.Fatalf("load tenant status: %v", err)
	}
	if tenantStatus != "active" {
		t.Fatalf("tenant status = %q, want active after first admin accepts", tenantStatus)
	}
	if err := testPool.QueryRow(context.Background(), `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, f.tenantID, inviteeID).Scan(&memberRole, &inviteStatus); err != nil {
		t.Fatalf("load tenant membership: %v", err)
	}
	if memberRole != "admin" || inviteStatus != "active" {
		t.Fatalf("membership = %s/%s, want admin/active", memberRole, inviteStatus)
	}
	if err := testPool.QueryRow(context.Background(), `SELECT status FROM tenant_invitation WHERE id=$1::uuid`, inviteID).Scan(&inviteStatus); err != nil {
		t.Fatalf("load invitation status: %v", err)
	}
	if inviteStatus != "accepted" {
		t.Fatalf("invitation status = %q, want accepted", inviteStatus)
	}
}

func TestTenantInvitationWrongAccountRestrictedGuestAndDecline(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	inviterID, _ := f.user("invite2-inviter")
	targetID, targetEmail := f.user("invite2-target")
	wrongID, _ := f.user("invite2-wrong")
	guestID, guestEmail := f.user("invite2-guest")
	f.tenantMembership(inviterID, "admin", "active")
	f.tenantMembership(targetID, "member", "active")
	f.tenantMembership(wrongID, "member", "active")
	f.tenantMembership(guestID, "guest", "restricted")

	insertInvite := func(email, role string) string {
		var id string
		if err := testPool.QueryRow(context.Background(), `
			INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
			VALUES ($1::uuid, $2::uuid, $3, $4, 'pending', now() + interval '7 days')
			RETURNING id::text
		`, f.tenantID, inviterID, email, role).Scan(&id); err != nil {
			t.Fatalf("create invitation: %v", err)
		}
		return id
	}

	declineID := insertInvite(targetEmail, "member")
	wrongReq := testutil.WithHeaders(testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/invitations/"+declineID+"/accept", map[string]any{}), "id", declineID), "X-User-ID", wrongID)
	rec := testutil.Call(t, testHandler.AcceptInvitation, wrongReq).Want(http.StatusForbidden)
	if code := errorCodeOf(t, rec.Body.Bytes()); code != "invitation_wrong_account" {
		t.Fatalf("wrong account accept code = %q, want invitation_wrong_account", code)
	}

	declineReq := testutil.WithHeaders(testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/invitations/"+declineID+"/decline", map[string]any{}), "id", declineID), "X-User-ID", targetID)
	testutil.Call(t, testHandler.DeclineInvitation, declineReq).Want(http.StatusNoContent)
	var status string
	if err := testPool.QueryRow(context.Background(), `SELECT status FROM tenant_invitation WHERE id=$1::uuid`, declineID).Scan(&status); err != nil {
		t.Fatalf("load declined invitation: %v", err)
	}
	if status != "declined" {
		t.Fatalf("declined invitation status = %q, want declined", status)
	}

	guestInviteID := insertInvite(guestEmail, "member")
	guestReq := testutil.WithHeaders(testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/invitations/"+guestInviteID+"/accept", map[string]any{}), "id", guestInviteID), "X-User-ID", guestID)
	rec = testutil.Call(t, testHandler.AcceptInvitation, guestReq).Want(http.StatusConflict)
	if code := errorCodeOf(t, rec.Body.Bytes()); code != "guest_confirmation_required" {
		t.Fatalf("restricted guest accept code = %q, want guest_confirmation_required", code)
	}
}

// ---------------------------------------------------------------------------
// 6. Platform read-only content routes + platform admin bootstrap
// ---------------------------------------------------------------------------

func TestPlatformContentReadOnlyRoutes(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerID, _ := f.user("content-owner")
	adminID, _ := f.user("content-platform-admin")
	f.tenantMembership(ownerID, "admin", "active")
	f.platformAdmin(adminID)
	wsID := f.workspace("Content workspace")
	f.member(wsID, ownerID, "owner")
	agentID := f.agent(wsID, "Content agent", "workspace", wsID, ownerID, ownerID, "active")

	var attachmentID, autopilotID, sessionID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO attachment (workspace_id, uploader_type, uploader_id, filename, url, content_type, size_bytes, tenant_id)
		VALUES ($1::uuid, 'member', $2::uuid, 'notes.txt', 'https://example.invalid/notes.txt', 'text/plain', 42, $3::uuid)
		RETURNING id::text
	`, wsID, ownerID, f.tenantID).Scan(&attachmentID); err != nil {
		t.Fatalf("create attachment: %v", err)
	}
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO autopilot (workspace_id, title, assignee_id, status, execution_mode, created_by_type, created_by_id)
		VALUES ($1::uuid, 'Nightly check', $2::uuid, 'active', 'create_issue', 'member', $3::uuid)
		RETURNING id::text
	`, wsID, agentID, ownerID).Scan(&autopilotID); err != nil {
		t.Fatalf("create autopilot: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO autopilot_run (autopilot_id, source, status, triggered_at, completed_at, failure_reason)
		VALUES ($1::uuid, 'manual', 'failed', now() - interval '1 minute', now(), 'boom')
	`, autopilotID); err != nil {
		t.Fatalf("create autopilot run: %v", err)
	}
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, tenant_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'Content session', $4::uuid)
		RETURNING id::text
	`, wsID, agentID, ownerID, f.tenantID).Scan(&sessionID); err != nil {
		t.Fatalf("create chat session: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO chat_message (chat_session_id, role, content) VALUES ($1::uuid, 'user', 'hello world')
	`, sessionID); err != nil {
		t.Fatalf("create chat message: %v", err)
	}

	call := func(handler http.HandlerFunc, actor, method, path string, params ...string) *testutil.Response {
		if path == "" {
			path = "/api/platform/content"
		}
		req := testutil.WithHeaders(testutil.JSONRequest(method, path, nil), "X-User-ID", actor)
		req = testutil.WithURLParams(req, params...)
		return testutil.Call(t, handler, req)
	}

	// Non-platform admins stay out.
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/platform/content", nil), "X-User-ID", ownerID)
	req = testutil.WithURLParams(req, "tid", f.tenantID, "wid", wsID)
	rec := testutil.Call(t, testHandler.PlatformContentAttachments, req).Want(http.StatusForbidden)
	if code := errorCodeOf(t, rec.Body.Bytes()); code != "platform_required" {
		t.Fatalf("non-platform content read code = %q, want platform_required", code)
	}

	rec = call(testHandler.PlatformContentAttachments, adminID, http.MethodGet, "", "tid", f.tenantID, "wid", wsID).Want(http.StatusOK)
	var attachments struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attachments); err != nil {
		t.Fatalf("decode attachments: %v", err)
	}
	if len(attachments.Items) != 1 || attachments.Items[0]["id"] != attachmentID || attachments.Items[0]["filename"] != "notes.txt" {
		t.Fatalf("attachments payload = %+v", attachments.Items)
	}
	if _, ok := attachments.Items[0]["url"]; ok {
		t.Fatalf("attachment response must not include storage url: %+v", attachments.Items[0])
	}

	rec = call(testHandler.PlatformContentAutopilots, adminID, http.MethodGet, "", "tid", f.tenantID, "wid", wsID).Want(http.StatusOK)
	var autopilots struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &autopilots); err != nil {
		t.Fatalf("decode autopilots: %v", err)
	}
	if len(autopilots.Items) != 1 || autopilots.Items[0]["id"] != autopilotID || autopilots.Items[0]["title"] != "Nightly check" {
		t.Fatalf("autopilots payload = %+v", autopilots.Items)
	}

	rec = call(testHandler.PlatformContentAutopilotRuns, adminID, http.MethodGet, "", "tid", f.tenantID, "wid", wsID, "autopilotId", autopilotID).Want(http.StatusOK)
	var runs struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &runs); err != nil {
		t.Fatalf("decode autopilot runs: %v", err)
	}
	if len(runs.Items) != 1 || runs.Items[0]["status"] != "failed" || runs.Items[0]["error"] != "boom" {
		t.Fatalf("autopilot runs payload = %+v", runs.Items)
	}

	rec = call(testHandler.PlatformContentAgentChatSessions, adminID, http.MethodGet, "", "tid", f.tenantID, "aid", agentID).Want(http.StatusOK)
	var sessions struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("decode chat sessions: %v", err)
	}
	if len(sessions.Items) != 1 || sessions.Items[0]["id"] != sessionID || sessions.Items[0]["title"] != "Content session" {
		t.Fatalf("chat sessions payload = %+v", sessions.Items)
	}

	rec = call(testHandler.PlatformContentAgentChatMessages, adminID, http.MethodGet, "", "tid", f.tenantID, "aid", agentID, "sid", sessionID).Want(http.StatusOK)
	var messages struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &messages); err != nil {
		t.Fatalf("decode chat messages: %v", err)
	}
	if len(messages.Items) != 1 || messages.Items[0]["content"] != "hello world" {
		t.Fatalf("chat messages payload = %+v", messages.Items)
	}

	// A workspace in another tenant is hidden.
	f2 := newTenantGapFixture(t, "active")
	rec = call(testHandler.PlatformContentAttachments, adminID, http.MethodGet, "", "tid", f2.tenantID, "wid", wsID).Want(http.StatusNotFound)
	if code := errorCodeOf(t, rec.Body.Bytes()); code != "not_found" {
		t.Fatalf("cross-tenant content read code = %q, want not_found", code)
	}
}

func TestPlatformAdminBootstrapFromEnv(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	existingID, existingEmail := f.user("bootstrap-existing")
	freshID, freshEmail := f.user("bootstrap-fresh")
	legacyID, legacyEmail := f.user("bootstrap-legacy")

	t.Setenv("PLATFORM_ADMIN_EMAILS", strings.Join([]string{" " + strings.ToUpper(existingEmail) + " ", freshEmail}, ","))
	testHandler.EnsurePlatformAdmins(context.Background())
	for _, uid := range []string{existingID, freshID} {
		var ok bool
		if err := testPool.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM platform_admin WHERE user_id=$1::uuid AND revoked_at IS NULL)`, uid).Scan(&ok); err != nil {
			t.Fatalf("check platform admin row: %v", err)
		}
		if !ok {
			t.Fatalf("user %s was not promoted from PLATFORM_ADMIN_EMAILS", uid)
		}
	}

	// Registration/login path promotes accounts created after boot.
	loginID, loginEmail := f.user("bootstrap-login")
	t.Setenv("PLATFORM_ADMIN_EMAILS", loginEmail)
	testHandler.EnsurePlatformAdminForUser(context.Background(), loginID, loginEmail)
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/platform/me", nil), "X-User-ID", loginID)
	rec := testutil.Call(t, testHandler.PlatformMe, req).Want(http.StatusOK)
	var me struct {
		IsPlatformAdmin bool   `json:"is_platform_admin"`
		UserID          string `json:"user_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode platform me: %v", err)
	}
	if !me.IsPlatformAdmin || me.UserID != loginID {
		t.Fatalf("platform me = %+v", me)
	}

	// Legacy mode must not grant platform admins implicitly.
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	t.Setenv("PLATFORM_ADMIN_EMAILS", legacyEmail)
	testHandler.EnsurePlatformAdmins(context.Background())
	testHandler.EnsurePlatformAdminForUser(context.Background(), legacyID, legacyEmail)
	var ok bool
	if err := testPool.QueryRow(context.Background(), `SELECT EXISTS(SELECT 1 FROM platform_admin WHERE user_id=$1::uuid)`, legacyID).Scan(&ok); err != nil {
		t.Fatalf("check legacy platform admin: %v", err)
	}
	if ok {
		t.Fatal("legacy mode must not grant platform_admin from PLATFORM_ADMIN_EMAILS")
	}
}

// ---------------------------------------------------------------------------
// 7. Onboarding phone verification delivery
// ---------------------------------------------------------------------------

func TestOnboardingPhoneVerificationSendAndVerify(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	t.Setenv("TENANT_ONBOARDING_ENABLED", "true")
	t.Setenv("APP_ENV", "development")
	for _, k := range []string{"SMTP_HOST", "RESEND_API_KEY", "SMS_PROVIDER", "SMS_USE_LOG_MODE", "SMTP_USE_LOG_MODE"} {
		t.Setenv(k, "")
	}
	f := newTenantGapFixture(t, "active")
	uid, email := f.user("onboard-phone")
	phone := "+8613800000123"
	company := "Onboard Phone Co " + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	var appID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO tenant (name, status, source, applicant_user_id, contact_name, contact_email, contact_phone, submitted_at)
		VALUES ($1, 'pending_verification', 'self_service', $2::uuid, 'Onboard Contact', $3, $4, now())
		RETURNING id::text
	`, company, uid, email, phone).Scan(&appID); err != nil {
		t.Fatalf("create onboarding application: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM tenant_verification_code WHERE target=$1 AND purpose='tenant_apply_phone'`, phone)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM tenant_verification_throttle WHERE target=$1 AND purpose='tenant_apply_phone'`, phone)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM tenant WHERE id=$1::uuid`, appID)
	})

	var captured string
	notify.SetLogHook(func(channel, target, purpose, code, requestID string) {
		if channel == "phone" && purpose == "tenant_apply_phone" {
			captured = code
		}
	})
	t.Cleanup(func() { notify.SetLogHook(nil) })

	sendReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/onboarding/applications/"+appID+"/verification/send", map[string]any{"channel": "phone"}), "id", appID),
		"X-User-ID", uid,
	)
	rec := testutil.Call(t, testHandler.SendOnboardingVerification, sendReq).Want(http.StatusOK)
	var sent struct {
		Mode         string `json:"mode"`
		TargetMasked string `json:"target_masked"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sent); err != nil {
		t.Fatalf("decode send response: %v", err)
	}
	if sent.Mode != "log" || sent.ExpiresIn != 600 || sent.TargetMasked != "+86****23" || captured == "" {
		t.Fatalf("phone send response = %+v captured=%q", sent, captured)
	}

	verifyReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, "/api/onboarding/applications/"+appID+"/verification/verify", map[string]any{"channel": "phone", "code": captured}), "id", appID),
		"X-User-ID", uid,
	)
	rec = testutil.Call(t, testHandler.VerifyOnboardingChannel, verifyReq).Want(http.StatusOK)
	var verified struct {
		Application struct {
			PhoneVerified bool `json:"phone_verified"`
		} `json:"application"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &verified); err != nil {
		t.Fatalf("decode verify response: %v", err)
	}
	if !verified.Application.PhoneVerified {
		t.Fatalf("phone_verified = false after verify: %s", rec.Body.String())
	}
}

func TestPlatformContentIssuesCommentsAndSearch(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerID, _ := f.user("content-issue-owner")
	adminID, _ := f.user("content-issue-admin")
	f.tenantMembership(ownerID, "admin", "active")
	f.platformAdmin(adminID)
	wsID := f.workspace("Content issue workspace")
	f.member(wsID, ownerID, "owner")
	projectID := f.project(wsID, "Content issue title project A", "workspace", false)

	var issueID, commentID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue (workspace_id, number, title, description, status, priority, creator_type, creator_id)
		VALUES ($1::uuid, 7, 'Content issue title', 'searchable body', 'todo', 'high', 'member', $2::uuid)
		RETURNING id::text
	`, wsID, ownerID).Scan(&issueID); err != nil {
		t.Fatalf("create issue: %v", err)
	}
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
		VALUES ($1::uuid, $2::uuid, 'member', $3::uuid, 'hello issue') RETURNING id::text
	`, wsID, issueID, ownerID).Scan(&commentID); err != nil {
		t.Fatalf("create comment: %v", err)
	}
	var docID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO doc (workspace_id, title, content, created_by_type, created_by_id, updated_by_type, updated_by_id)
		VALUES ($1::uuid, 'Content issue title doc A', 'searchable body doc A', 'member', $2::uuid, 'member', $2::uuid)
		RETURNING id::text
	`, wsID, ownerID).Scan(&docID); err != nil {
		t.Fatalf("create doc: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM doc WHERE id=$1::uuid`, docID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM comment WHERE id=$1::uuid`, commentID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue WHERE id=$1::uuid`, issueID)
	})

	// Tenant B fixture: matching issue/project/doc rows prove the same query is
	// non-empty in tenant B but must never surface in tenant A's results.
	fB := newTenantGapFixture(t, "active")
	ownerB, _ := fB.user("content-issue-owner-b")
	fB.tenantMembership(ownerB, "admin", "active")
	wsB := fB.workspace("Content issue workspace B")
	fB.member(wsB, ownerB, "owner")
	if _, err := testPool.Exec(context.Background(), `UPDATE workspace SET issue_prefix='TNB' WHERE id=$1::uuid`, wsB); err != nil {
		t.Fatalf("set tenant B issue prefix: %v", err)
	}
	var issueB, docB string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue (workspace_id, number, title, description, status, priority, creator_type, creator_id)
		VALUES ($1::uuid, 9, 'Content issue title tenant B', 'searchable body tenant B', 'todo', 'high', 'member', $2::uuid)
		RETURNING id::text
	`, wsB, ownerB).Scan(&issueB); err != nil {
		t.Fatalf("create tenant B issue: %v", err)
	}
	projectB := fB.project(wsB, "Content issue title tenant B project", "workspace", false)
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO doc (workspace_id, title, content, created_by_type, created_by_id, updated_by_type, updated_by_id)
		VALUES ($1::uuid, 'Content issue title tenant B doc', 'searchable body tenant B doc', 'member', $2::uuid, 'member', $2::uuid)
		RETURNING id::text
	`, wsB, ownerB).Scan(&docB); err != nil {
		t.Fatalf("create tenant B doc: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM doc WHERE id=$1::uuid`, docB)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue WHERE id=$1::uuid`, issueB)
	})

	call := func(handler http.HandlerFunc, method, path string, params ...string) *testutil.Response {
		req := testutil.WithHeaders(testutil.JSONRequest(method, path, nil), "X-User-ID", adminID)
		req = testutil.WithURLParams(req, params...)
		return testutil.Call(t, handler, req)
	}

	rec := call(testHandler.PlatformContentIssues, http.MethodGet, "/api/platform/content", "tid", f.tenantID, "wid", wsID).Want(http.StatusOK)
	var list struct {
		Items []struct {
			ID         string `json:"id"`
			Identifier string `json:"identifier"`
			Number     int32  `json:"number"`
			Title      string `json:"title"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode content issues: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != issueID || list.Items[0].Identifier != "TEN-7" || list.Items[0].Number != 7 || list.Items[0].Title != "Content issue title" {
		t.Fatalf("content issues = %+v", list.Items)
	}

	rec = call(testHandler.PlatformContentIssue, http.MethodGet, "/api/platform/content", "tid", f.tenantID, "wid", wsID, "issueId", issueID).Want(http.StatusOK)
	var detail struct {
		ID         string `json:"id"`
		Identifier string `json:"identifier"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode content issue: %v", err)
	}
	if detail.ID != issueID || detail.Identifier != "TEN-7" {
		t.Fatalf("content issue detail = %+v", detail)
	}

	rec = call(testHandler.PlatformContentIssueComments, http.MethodGet, "/api/platform/content", "tid", f.tenantID, "wid", wsID, "issueId", issueID).Want(http.StatusOK)
	var comments struct {
		Items []struct {
			ID         string `json:"id"`
			AuthorName string `json:"author_name"`
			Content    string `json:"content"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &comments); err != nil {
		t.Fatalf("decode content comments: %v", err)
	}
	if len(comments.Items) != 1 || comments.Items[0].ID != commentID || comments.Items[0].AuthorName == "" || comments.Items[0].Content != "hello issue" {
		t.Fatalf("content comments = %+v", comments.Items)
	}

	rec = call(testHandler.PlatformContentSearch, http.MethodGet, "/api/platform/content?q=Content+issue+title", "tid", f.tenantID, "q", "Content issue title").Want(http.StatusOK)
	var search struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &search); err != nil {
		t.Fatalf("decode content search: %v", err)
	}
	found := false
	for _, item := range search.Items {
		if item["type"] == "issue" && item["id"] == issueID {
			found = true
			if item["title"] != "Content issue title" || item["workspace_id"] != wsID || item["snippet"] != "searchable body" || item["identifier"] != "TEN-7" {
				t.Fatalf("content search issue = %v", item)
			}
			if _, hasLabel := item["label"]; hasLabel {
				t.Fatalf("content search must use the frontend contract fields, got legacy label/context: %v", item)
			}
		}
	}
	if !found {
		t.Fatalf("content search missing issue result: %+v", search.Items)
	}
	if len(search.Items) != 3 {
		t.Fatalf("content search returned %d items, want tenant A issue/project/doc only: %+v", len(search.Items), search.Items)
	}
	seenTypes := map[string]string{}
	for _, item := range search.Items {
		typ, _ := item["type"].(string)
		id, _ := item["id"].(string)
		if item["workspace_id"] != wsID {
			t.Fatalf("content search returned workspace %v, want tenant A workspace %s: %v", item["workspace_id"], wsID, item)
		}
		seenTypes[typ] = id
	}
	if seenTypes["issue"] != issueID || seenTypes["project"] != projectID || seenTypes["doc"] != docID {
		t.Fatalf("content search tenant A ids = %+v, want issue=%s project=%s doc=%s", seenTypes, issueID, projectID, docID)
	}
	for _, forbidden := range []string{issueB, projectB, docB, wsB, "TNB-9", "tenant B"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Fatalf("tenant A content search leaked tenant B value %q: %s", forbidden, rec.Body.String())
		}
	}
	var auditRows int
	var auditResultCount string
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*), COALESCE(max(metadata->>'result_count'), '')
		FROM audit_event
		WHERE tenant_id=$1::uuid AND actor_id=$2::uuid
		  AND category='platform_access' AND action='platform.content.read'
		  AND target_type='search' AND result='success'
	`, f.tenantID, adminID).Scan(&auditRows, &auditResultCount); err != nil {
		t.Fatalf("query content search audit: %v", err)
	}
	if auditRows != 1 || auditResultCount != "3" {
		t.Fatalf("tenant A content search audit rows=%d result_count=%q, want 1 and 3", auditRows, auditResultCount)
	}

	// The same query against tenant B returns B's issue/project/doc (and still
	// no tenant A rows), proving tenant scoping rather than an empty fixture.
	rec = call(testHandler.PlatformContentSearch, http.MethodGet, "/api/platform/content?q=Content+issue+title", "tid", fB.tenantID, "q", "Content issue title").Want(http.StatusOK)
	var searchB struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchB); err != nil {
		t.Fatalf("decode tenant B content search: %v", err)
	}
	seenB := map[string]string{}
	for _, item := range searchB.Items {
		typ, _ := item["type"].(string)
		id, _ := item["id"].(string)
		if item["workspace_id"] != wsB {
			t.Fatalf("tenant B content search returned workspace %v, want %s: %v", item["workspace_id"], wsB, item)
		}
		seenB[typ] = id
	}
	if len(searchB.Items) != 3 || seenB["issue"] != issueB || seenB["project"] != projectB || seenB["doc"] != docB {
		t.Fatalf("tenant B content search = %+v, want issue=%s project=%s doc=%s", searchB.Items, issueB, projectB, docB)
	}
	for _, forbidden := range []string{issueID, projectID, docID, wsID, "TEN-7", "tenant A"} {
		if strings.Contains(rec.Body.String(), forbidden) {
			t.Fatalf("tenant B content search leaked tenant A value %q: %s", forbidden, rec.Body.String())
		}
	}

	// Tenant A's admin is not a platform admin: requesting tenant B's content
	// search is denied with 403 platform_required, no data, and no
	// platform.content.read audit row.
	deniedReq := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/platform/content?q=Content+issue+title", nil), "X-User-ID", ownerID)
	deniedReq = testutil.WithURLParams(deniedReq, "tid", fB.tenantID, "q", "Content issue title")
	denied := testutil.Call(t, testHandler.PlatformContentSearch, deniedReq).Want(http.StatusForbidden)
	if code := errorCodeOf(t, denied.Body.Bytes()); code != "platform_required" {
		t.Fatalf("tenant admin platform content search code = %q, want platform_required", code)
	}
	for _, forbidden := range []string{issueB, projectB, docB, wsB, "TNB-9", "tenant B"} {
		if strings.Contains(denied.Body.String(), forbidden) {
			t.Fatalf("denied platform content search leaked %q: %s", forbidden, denied.Body.String())
		}
	}
	var deniedAudit int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM audit_event
		WHERE actor_id=$1::uuid AND category='platform_access' AND action='platform.content.read'
	`, ownerID).Scan(&deniedAudit); err != nil {
		t.Fatalf("query denied platform content search audit: %v", err)
	}
	if deniedAudit != 0 {
		t.Fatalf("denied platform content search wrote %d audit rows, want 0", deniedAudit)
	}
}

func TestTenantWorkspaceListRoleAndJoinState(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("ws-list-admin")
	memberID, _ := f.user("ws-list-member")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberID, "member", "active")

	joinedWS := f.workspace("Joined workspace")
	f.member(joinedWS, adminID, "owner")
	f.member(joinedWS, memberID, "member")
	openWS := f.workspace("Open workspace")
	f.member(openWS, memberID, "owner")
	pendingWS := f.workspace("Pending workspace")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO workspace_join_request (tenant_id, workspace_id, user_id, status)
		VALUES ($1::uuid, $2::uuid, $3::uuid, 'pending')
	`, f.tenantID, pendingWS, adminID); err != nil {
		t.Fatalf("create join request: %v", err)
	}

	listAs := func(actor string) map[string]map[string]any {
		req := testutil.WithHeaders(
			testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/workspaces", nil),
			"X-User-ID", actor,
		)
		req = testutil.WithURLParams(req, "tid", f.tenantID)
		rec := testutil.Call(t, testHandler.ListTenantWorkspaces, req).Want(http.StatusOK)
		var payload struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode tenant workspaces: %v", err)
		}
		out := map[string]map[string]any{}
		for _, item := range payload.Items {
			out[fmt.Sprint(item["id"])] = item
		}
		return out
	}

	adminList := listAs(adminID)
	if len(adminList) != 3 {
		t.Fatalf("admin tenant workspaces = %+v, want all 3", adminList)
	}
	if got := adminList[pendingWS]; got["role"] != nil || got["join_state"] != "pending" {
		t.Fatalf("admin pending workspace = %+v, want role=nil join_state=pending", got)
	}
	if got := adminList[joinedWS]; got["role"] != "owner" || got["join_state"] != "joined" || got["member_count"] != float64(2) {
		t.Fatalf("admin joined workspace = %+v, want role=owner join_state=joined member_count=2", got)
	}
	if got := adminList[openWS]; got["role"] != nil || got["join_state"] != nil {
		t.Fatalf("admin open workspace = %+v, want role=nil join_state=nil", got)
	}

	memberList := listAs(memberID)
	if len(memberList) != 2 {
		t.Fatalf("member tenant workspaces = %+v, want only the 2 joined workspaces", memberList)
	}
	if memberList[joinedWS]["role"] != "member" || memberList[joinedWS]["join_state"] != "joined" {
		t.Fatalf("member joined workspace = %+v", memberList[joinedWS])
	}
	if memberList[openWS]["role"] != "owner" || memberList[openWS]["join_state"] != "joined" {
		t.Fatalf("member owned workspace = %+v", memberList[openWS])
	}
	if _, leaked := memberList[pendingWS]; leaked {
		t.Fatalf("member list leaked unjoined workspace: %+v", memberList[pendingWS])
	}
}

func TestLegacySchemaTenantColumnsWithoutTestTriggers(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse test DSN: %v", err)
	}
	// The handler test fixture installs autofill triggers. Disable user triggers
	// on this dedicated pool so these writes prove the application queries fill
	// the post-993 NOT NULL tenant/scope columns on their own.
	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		_, err := conn.Exec(ctx, `SET session_replication_role = replica`)
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("open trigger-free pool: %v", err)
	}
	t.Cleanup(pool.Close)
	q := db.New(pool)

	var wantTenant string
	if err := pool.QueryRow(ctx, `
		SELECT id::text FROM tenant
		ORDER BY (source = 'migration') DESC, (status = 'active') DESC, created_at ASC LIMIT 1
	`).Scan(&wantTenant); err != nil {
		t.Fatalf("resolve default tenant: %v", err)
	}
	helperTenant, err := testHandler.legacyDefaultTenantID(ctx)
	if err != nil || helperTenant != wantTenant {
		t.Fatalf("legacyDefaultTenantID = %q, %v; want %q", helperTenant, err, wantTenant)
	}

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	ws, err := q.CreateWorkspace(ctx, db.CreateWorkspaceParams{
		Name: "Legacy schema workspace", Slug: "legacy-schema-" + suffix, IssuePrefix: "LEG",
	})
	if err != nil {
		t.Fatalf("legacy CreateWorkspace: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM agent WHERE workspace_id=$1::uuid`, ws.ID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM workspace WHERE id=$1::uuid`, ws.ID)
	})
	if !ws.TenantID.Valid || uuidToString(ws.TenantID) != wantTenant {
		t.Fatalf("created workspace tenant_id = %v, want %s", ws.TenantID, wantTenant)
	}

	owner, runtimeID := parseUUID(testUserID), parseUUID(testRuntimeID)
	agent, err := q.CreateAgent(ctx, db.CreateAgentParams{
		WorkspaceID: ws.ID, Name: "Legacy agent " + suffix, Description: "",
		RuntimeMode: "cloud", RuntimeConfig: []byte(`{}`), RuntimeID: runtimeID,
		Visibility: "workspace", MaxConcurrentTasks: 1, OwnerID: owner,
		Instructions: "", CustomEnv: []byte(`{}`), CustomArgs: []byte(`[]`), McpConfig: []byte(`{}`),
	})
	if err != nil {
		t.Fatalf("legacy CreateAgent: %v", err)
	}
	assertLegacyAgentGovernance(t, agent, ws, owner)

	if _, err := q.CreateAgentBuilder(ctx, db.CreateAgentBuilderParams{
		WorkspaceID: ws.ID, Name: ".legacy-builder-" + suffix, RuntimeMode: "cloud",
		RuntimeID: runtimeID, OwnerID: owner, Instructions: "builder",
		SystemKey: pgtype.Text{String: "agent_builder:" + suffix, Valid: true},
	}); err != nil {
		t.Fatalf("legacy CreateAgentBuilder: %v", err)
	}
	builder, err := q.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{WorkspaceID: ws.ID, SystemKey: pgtype.Text{String: "agent_builder:" + suffix, Valid: true}})
	if err != nil {
		t.Fatalf("load builder agent: %v", err)
	}
	assertLegacyAgentGovernance(t, builder, ws, owner)

	mika, err := q.CreateSystemUserAgent(ctx, db.CreateSystemUserAgentParams{
		WorkspaceID: ws.ID, Name: "Legacy Mika " + suffix, Description: "mika",
		RuntimeMode: "cloud", RuntimeID: runtimeID, Visibility: "workspace",
		PermissionMode: "public_to", MaxConcurrentTasks: 1, OwnerID: owner,
		SystemKey: pgtype.Text{String: "mika", Valid: true},
	})
	if err != nil {
		t.Fatalf("legacy CreateSystemUserAgent: %v", err)
	}
	assertLegacyAgentGovernance(t, mika, ws, owner)
}

func assertLegacyAgentGovernance(t *testing.T, agent db.Agent, ws db.Workspace, owner pgtype.UUID) {
	t.Helper()
	if !agent.TenantID.Valid || agent.TenantID != ws.TenantID {
		t.Fatalf("agent tenant_id = %v, want workspace tenant %v", agent.TenantID, ws.TenantID)
	}
	if agent.ScopeType != "workspace" || agent.ScopeID != ws.ID {
		t.Fatalf("agent scope = %s/%v, want workspace/%v", agent.ScopeType, agent.ScopeID, ws.ID)
	}
	if agent.ManagerUserID != owner || agent.CreatedBy != owner {
		t.Fatalf("agent manager/created_by = %v/%v, want %v", agent.ManagerUserID, agent.CreatedBy, owner)
	}
}
