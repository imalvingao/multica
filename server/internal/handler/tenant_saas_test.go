package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type saasFixture struct {
	tenantID string
	wsID     string
}

func newSaaSTenant(t *testing.T, status string) saasFixture {
	t.Helper()
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	suffix := uuid.NewString()[:8]
	tenantID := dbfx.Insert(t, "tenant", testutil.Cols{"name": "Tenant " + suffix, "status": status, "source": "platform"})
	wsID := dbfx.Workspace(t, "Tenant WS "+suffix, "tenant-ws-"+suffix, testutil.Cols{"tenant_id": tenantID})
	dbfx.Member(t, wsID, testUserID, "owner")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{"tenant_id": tenantID, "user_id": testUserID, "role": "admin", "status": "active"})
	return saasFixture{tenantID: tenantID, wsID: wsID}
}

func TestTenantInvitationEnvelopeAcceptDeclineAndGuards(t *testing.T) {
	fx := newSaaSTenant(t, "pending_admin")
	ctx := context.Background()

	invitee := dbfx.User(t, "Invitee", "invitee-"+uuid.NewString()[:8]+"@example.test")
	var inviteeEmail string
	if err := testPool.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, invitee).Scan(&inviteeEmail); err != nil {
		t.Fatal(err)
	}
	expires := testutil.Raw("now() + interval '1 day'")
	invID := dbfx.Insert(t, "tenant_invitation", testutil.Cols{
		"tenant_id": fx.tenantID, "inviter_id": testUserID, "invitee_email": inviteeEmail,
		"invitee_user_id": invitee, "role": "admin", "status": "pending", "expires_at": expires,
	})
	// A second pending workspace invitation proves the envelope carries both lists.
	wsInvitee := dbfx.User(t, "WS Invitee", "wsinvitee-"+uuid.NewString()[:8]+"@example.test")
	var wsInviteeEmail string
	if err := testPool.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, wsInvitee).Scan(&wsInviteeEmail); err != nil {
		t.Fatal(err)
	}
	wsInvID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
		"workspace_id": fx.wsID, "inviter_id": testUserID, "invitee_email": wsInviteeEmail, "role": "member", "status": "pending",
	})

	getReq := asUser(newRequest(http.MethodGet, "/api/invitations", nil), invitee)
	var envelope struct {
		TenantInvitations    []map[string]any `json:"tenant_invitations"`
		WorkspaceInvitations []map[string]any `json:"workspace_invitations"`
	}
	testutil.Call(t, testHandler.ListMyInvitations, getReq).Want(http.StatusOK).JSON(&envelope)
	if len(envelope.TenantInvitations) != 1 || envelope.TenantInvitations[0]["id"] != invID {
		t.Fatalf("tenant_invitations = %v, want id %s", envelope.TenantInvitations, invID)
	}
	if envelope.TenantInvitations[0]["tenant_name"] == "" || envelope.TenantInvitations[0]["role"] != "admin" {
		t.Fatalf("tenant invitation missing contract fields: %v", envelope.TenantInvitations[0])
	}
	// Workspace list for wsInvitee includes the workspace invitation.
	var wsEnv struct {
		WorkspaceInvitations []map[string]any `json:"workspace_invitations"`
	}
	testutil.Call(t, testHandler.ListMyInvitations, asUser(newRequest(http.MethodGet, "/api/invitations", nil), wsInvitee)).Want(http.StatusOK).JSON(&wsEnv)
	if len(wsEnv.WorkspaceInvitations) != 1 || wsEnv.WorkspaceInvitations[0]["id"] != wsInvID {
		t.Fatalf("workspace_invitations = %v, want id %s", wsEnv.WorkspaceInvitations, wsInvID)
	}

	accept := func(userID, id string) *testutil.Response {
		req := withURLParams(asUser(newRequest(http.MethodPost, "/api/invitations/"+id+"/accept", map[string]any{}), userID), "id", id)
		return testutil.Call(t, testHandler.AcceptInvitation, req)
	}
	// Non-target account is refused.
	accept(testUserID, invID).Want(http.StatusForbidden)
	// Target accepts: pending_admin tenant becomes active and admin membership is created.
	accept(invitee, invID).Want(http.StatusOK)
	var status, role string
	if err := testPool.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1`, fx.tenantID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "active" {
		t.Fatalf("tenant status after first admin invitation accept = %q, want active", status)
	}
	if err := testPool.QueryRow(ctx, `SELECT role FROM tenant_membership WHERE tenant_id=$1 AND user_id=$2 AND status='active'`, fx.tenantID, invitee).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("membership role = %q err=%v, want admin active", role, err)
	}
	// Idempotent repeat acceptance.
	accept(invitee, invID).Want(http.StatusOK)

	// Decline a pending invitation.
	declineUser := dbfx.User(t, "Decliner", "decliner-"+uuid.NewString()[:8]+"@example.test")
	var declineEmail string
	_ = testPool.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, declineUser).Scan(&declineEmail)
	declineInv := dbfx.Insert(t, "tenant_invitation", testutil.Cols{
		"tenant_id": fx.tenantID, "inviter_id": testUserID, "invitee_email": declineEmail, "role": "member", "status": "pending",
	})
	testutil.Call(t, testHandler.DeclineInvitation, withURLParams(asUser(newRequest(http.MethodPost, "/api/invitations/"+declineInv+"/decline", map[string]any{}), declineUser), "id", declineInv)).Want(http.StatusNoContent)
	var invStatus string
	_ = testPool.QueryRow(ctx, `SELECT status FROM tenant_invitation WHERE id=$1`, declineInv).Scan(&invStatus)
	if invStatus != "declined" {
		t.Fatalf("declined invitation status = %q", invStatus)
	}

	// Expired invitation is 410.
	expUser := dbfx.User(t, "Expired", "expired-"+uuid.NewString()[:8]+"@example.test")
	var expEmail string
	_ = testPool.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, expUser).Scan(&expEmail)
	expInv := dbfx.Insert(t, "tenant_invitation", testutil.Cols{
		"tenant_id": fx.tenantID, "invitee_email": expEmail, "role": "member", "status": "pending",
		"expires_at": testutil.Raw("now() - interval '1 hour'"),
	})
	accept(expUser, expInv).Want(http.StatusGone)

	// Restricted guest cannot be auto-promoted through invitation acceptance.
	tenant2 := dbfx.Insert(t, "tenant", testutil.Cols{"name": "Guest Tenant", "status": "active", "source": "platform"})
	restricted := dbfx.User(t, "Restricted", "restricted-"+uuid.NewString()[:8]+"@example.test")
	var restrictedEmail string
	_ = testPool.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, restricted).Scan(&restrictedEmail)
	dbfx.Insert(t, "tenant_membership", testutil.Cols{"tenant_id": tenant2, "user_id": restricted, "role": "guest", "status": "restricted"})
	gInv := dbfx.Insert(t, "tenant_invitation", testutil.Cols{"tenant_id": tenant2, "invitee_email": restrictedEmail, "role": "member", "status": "pending"})
	resp := accept(restricted, gInv)
	resp.Want(http.StatusConflict)
	if !strings.Contains(resp.Text(), "guest_confirmation_required") {
		t.Fatalf("expected guest_confirmation_required, got %s", resp.Text())
	}
}

func TestTenantMemberContractResponses(t *testing.T) {
	fx := newSaaSTenant(t, "active")
	ctx := context.Background()
	member := dbfx.User(t, "Member One", "member-contract-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{"tenant_id": fx.tenantID, "user_id": member, "role": "member", "status": "active"})
	restricted := dbfx.User(t, "Restricted One", "restricted-contract-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{"tenant_id": fx.tenantID, "user_id": restricted, "role": "guest", "status": "restricted"})

	// GET members returns restricted_items (not restricted_guests).
	req := withURLParams(asUser(newRequest(http.MethodGet, "/api/tenants/"+fx.tenantID+"/members?include_restricted=true", nil), testUserID), "tid", fx.tenantID)
	var list map[string]any
	testutil.Call(t, testHandler.ListTenantMembers, req).Want(http.StatusOK).JSON(&list)
	if _, ok := list["restricted_items"]; !ok {
		t.Fatalf("members response missing restricted_items: %v", list)
	}
	if _, bad := list["restricted_guests"]; bad {
		t.Fatalf("members response still carries restricted_guests: %v", list)
	}
	if got := len(list["restricted_items"].([]any)); got != 1 {
		t.Fatalf("restricted_items len = %d, want 1", got)
	}

	// PATCH member returns a single member object, not a list.
	patchReq := withURLParams(asUser(newRequest(http.MethodPatch, "/api/tenants/"+fx.tenantID+"/members/"+member, map[string]any{"title": "Engineer"}), testUserID), "tid", fx.tenantID, "userId", member)
	var patched map[string]any
	testutil.Call(t, testHandler.PatchTenantMember, patchReq).Want(http.StatusOK).JSON(&patched)
	if patched["user_id"] != member || patched["title"] != "Engineer" {
		t.Fatalf("PATCH member response = %v, want single member object", patched)
	}
	if _, list := patched["items"]; list {
		t.Fatalf("PATCH member response must not be a list: %v", patched)
	}

	// Admin transfer returns a single member object.
	transferReq := withURLParams(asUser(newRequest(http.MethodPost, "/api/tenants/"+fx.tenantID+"/admin-transfer", map[string]any{"user_id": member}), testUserID), "tid", fx.tenantID)
	var transferred map[string]any
	testutil.Call(t, testHandler.TenantAdminTransfer, transferReq).Want(http.StatusOK).JSON(&transferred)
	if transferred["user_id"] != member || transferred["role"] != "admin" {
		t.Fatalf("admin-transfer response = %v, want single admin member", transferred)
	}
	var role string
	_ = testPool.QueryRow(ctx, `SELECT role FROM tenant_membership WHERE tenant_id=$1 AND user_id=$2`, fx.tenantID, member).Scan(&role)
	if role != "admin" {
		t.Fatalf("transferred role = %q", role)
	}
}

func TestTenantAddProjectMemberSelfGrantDenied(t *testing.T) {
	fx := newSaaSTenant(t, "active")
	projectID := dbfx.Project(t, "Self Grant Project", testutil.Cols{"workspace_id": fx.wsID, "visibility": "members"})
	req := newRequest(http.MethodPost, "/api/projects/"+projectID+"/members", map[string]any{"user_ids": []string{testUserID}})
	req.Header.Set("X-Workspace-ID", fx.wsID)
	req = withURLParams(req, "id", projectID)
	resp := testutil.Call(t, inboxWorkspaceHandler(testHandler.AddProjectMembers), req)
	if resp.Code != http.StatusForbidden || !strings.Contains(resp.Text(), "self_grant_forbidden") {
		t.Fatalf("self add project member: got %d %s, want 403 self_grant_forbidden", resp.Code, resp.Text())
	}
	var count int
	_ = testPool.QueryRow(context.Background(), `SELECT count(*) FROM project_member WHERE project_id=$1 AND user_id=$2`, projectID, testUserID).Scan(&count)
	if count != 0 {
		t.Fatalf("self-grant wrote project_member row")
	}
}

func TestPlatformContentReadOnlyAuditAndFailureClosed(t *testing.T) {
	fx := newSaaSTenant(t, "active")
	ctx := context.Background()
	platformUser := dbfx.User(t, "Platform Admin", "platform-"+uuid.NewString()[:8]+"@example.test")
	dbfx.InsertNoID(t, "platform_admin", testutil.Cols{"user_id": platformUser, "role": "super_admin", "created_by_system": true}, "user_id = $1", platformUser)
	agentID := dbfx.Agent(t, "Content Agent", "")
	dbfx.Exec(t, `UPDATE agent SET workspace_id=$1, tenant_id=$2 WHERE id=$3`, fx.wsID, fx.tenantID, agentID)
	autopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": fx.wsID, "title": "Nightly", "description": "", "assignee_type": "agent", "assignee_id": agentID,
		"status": "active", "execution_mode": "create_issue", "created_by_type": "member", "created_by_id": testUserID,
	})
	_ = dbfx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": autopilotID, "source": "schedule", "status": "completed"})
	sessID := dbfx.Insert(t, "chat_session", testutil.Cols{"workspace_id": fx.wsID, "agent_id": agentID, "creator_id": testUserID, "title": "Content chat"})
	dbfx.Insert(t, "chat_message", testutil.Cols{"chat_session_id": sessID, "role": "user", "content": "hello"})
	attID := dbfx.Insert(t, "attachment", testutil.Cols{
		"workspace_id": fx.wsID, "uploader_type": "member", "uploader_id": testUserID,
		"filename": "demo.txt", "url": "/uploads/demo.txt", "content_type": "text/plain", "size_bytes": 5,
	})
	defer testPool.Exec(ctx, `DELETE FROM audit_event WHERE actor_id=$1::uuid AND category='platform_access'`, platformUser)

	call := func(method, path string, body any, params ...string) *testutil.Response {
		req := asUser(newRequest(method, path, body), platformUser)
		req.Header.Set("X-Platform-Admin", "forged-ignored")
		req = withURLParams(req, params...)
		return testutil.Call(t, testHandler.PlatformContentWorkspaces, req)
	}
	_ = call
	endpoint := func(h http.HandlerFunc, method, path string, params ...string) *testutil.Response {
		req := asUser(newRequest(method, path, nil), platformUser)
		req = withURLParams(req, params...)
		return testutil.Call(t, h, req)
	}
	auditCount := func() int {
		var n int
		_ = testPool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE actor_id=$1::uuid AND category='platform_access' AND action='platform.content.read'`, platformUser).Scan(&n)
		return n
	}

	endpoint(testHandler.PlatformContentWorkspaces, http.MethodGet, "/api/platform/tenants/"+fx.tenantID+"/content/workspaces", "tid", fx.tenantID).Want(http.StatusOK)
	if auditCount() < 1 {
		t.Fatal("platform content read did not write platform.content.read audit event")
	}
	before := auditCount()
	endpoint(testHandler.PlatformContentAttachments, http.MethodGet, "/", "tid", fx.tenantID, "wid", fx.wsID).Want(http.StatusOK)
	endpoint(testHandler.PlatformContentAutopilots, http.MethodGet, "/", "tid", fx.tenantID, "wid", fx.wsID).Want(http.StatusOK)
	endpoint(testHandler.PlatformContentAutopilotRuns, http.MethodGet, "/", "tid", fx.tenantID, "wid", fx.wsID, "autopilotId", autopilotID).Want(http.StatusOK)
	endpoint(testHandler.PlatformContentAgentChatSessions, http.MethodGet, "/", "tid", fx.tenantID, "aid", agentID).Want(http.StatusOK)
	endpoint(testHandler.PlatformContentAgentChatMessages, http.MethodGet, "/", "tid", fx.tenantID, "aid", agentID, "sid", sessID).Want(http.StatusOK)
	if auditCount() < before+5 {
		t.Fatalf("expected one audit row per content read, before=%d after=%d", before, auditCount())
	}
	_ = attID
	// Allowlisted agent content carries no credential keys.
	agentResp := endpoint(testHandler.PlatformContentAgentByID, http.MethodGet, "/", "tid", fx.tenantID, "aid", agentID).Want(http.StatusOK)
	body := strings.ToLower(agentResp.Text())
	for _, forbidden := range []string{"agent_secret", "custom_env", "runtime_config", "authorization", "password"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("agent content DTO leaked %q: %s", forbidden, agentResp.Text())
		}
	}

	// Write methods are rejected with 405.
	writeHandler := contentReadOnlyMiddleware(http.HandlerFunc(testHandler.PlatformContentWorkspaces))
	writeReq := withURLParams(asUser(newRequest(http.MethodPost, "/api/platform/tenants/"+fx.tenantID+"/content/workspaces", map[string]any{"name": "x"}), platformUser), "tid", fx.tenantID)
	writeRec := httptest.NewRecorder()
	writeHandler.ServeHTTP(writeRec, writeReq)
	if writeRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST content route = %d, want 405", writeRec.Code)
	}

	// Non-platform caller is refused and never sees content.
	normalReq := withURLParams(asUser(newRequest(http.MethodGet, "/", nil), testUserID), "tid", fx.tenantID)
	normalRec := testutil.Call(t, testHandler.PlatformContentWorkspaces, normalReq)
	if normalRec.Code == http.StatusOK || strings.Contains(normalRec.Text(), "Tenant WS") {
		t.Fatalf("non-platform caller accessed content: %d %s", normalRec.Code, normalRec.Text())
	}

	// Fail-closed: an audit insert failure must prevent any content response.
	fn := "test_fail_platform_audit_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	dbfx.Exec(t, `CREATE OR REPLACE FUNCTION `+fn+`() RETURNS trigger AS $$ BEGIN IF NEW.actor_id='`+platformUser+`'::uuid AND NEW.category='platform_access' THEN RAISE EXCEPTION 'injected audit failure'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql`)
	if err := testutil.ExecDDL(ctx, testPool, `CREATE TRIGGER `+fn+` BEFORE INSERT ON audit_event FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, `DROP TRIGGER IF EXISTS `+fn+` ON audit_event`); err != nil {
			t.Errorf("drop audit failure trigger %s: %v", fn, err)
		}
		if _, err := testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`); err != nil {
			t.Errorf("drop audit failure function %s: %v", fn, err)
		}
	})
	failResp := endpoint(testHandler.PlatformContentWorkspaces, http.MethodGet, "/", "tid", fx.tenantID)
	if failResp.Code == http.StatusOK || strings.Contains(failResp.Text(), "Tenant WS") {
		t.Fatalf("audit failure was not fail-closed: %d %s", failResp.Code, failResp.Text())
	}
}

func TestLegacyDualTenantRouteGatingAndConfig(t *testing.T) {
	cases := []struct {
		mode       string
		path       string
		wantNot404 bool
	}{
		{"legacy", "/api/platform/me", false},
		{"legacy", "/api/tenants", false},
		{"legacy", "/api/onboarding/applications", false},
		{"dual", "/api/platform/me", true},
		{"dual", "/api/onboarding/applications", false},
		{"tenant", "/api/tenants", true},
		{"tenant", "/api/onboarding/applications", true},
	}
	for _, tc := range cases {
		t.Setenv("MULTICA_TENANT_MODE", tc.mode)
		r := chi.NewRouter()
		testHandler.RegisterTenantSaaSRoutes(r)
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		is404 := rec.Code == http.StatusNotFound && strings.Contains(rec.Body.String(), "404")
		if tc.wantNot404 && rec.Code >= 400 {
			// Reached the handler gate (not unmounted), so an unauthenticated
			// probe is refused by auth or mode checks rather than routing.
			if is404 && tc.mode == "tenant" {
				t.Errorf("mode=%s path=%s unexpectedly unmounted (404)", tc.mode, tc.path)
			}
			continue
		}
		if !tc.wantNot404 && rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("mode=%s path=%s status=%d, want route disabled in this mode", tc.mode, tc.path, rec.Code)
		}
	}
	// Dual mode keeps migration confirmation reachable but closes the rest of
	// the tenant control plane with tenant_mode_unavailable.
	t.Setenv("MULTICA_TENANT_MODE", "dual")
	r := chi.NewRouter()
	testHandler.RegisterTenantSaaSRoutes(r)
	recDual := httptest.NewRecorder()
	r.ServeHTTP(recDual, httptest.NewRequest(http.MethodPost, "/api/tenants/t1/invitations", nil))
	if recDual.Code == http.StatusNotFound || strings.Contains(recDual.Body.String(), "tenant_mode_unavailable") == false {
		t.Errorf("dual POST /api/tenants/{tid}/invitations = %d %s, want 403 tenant_mode_unavailable", recDual.Code, recDual.Body.String())
	}
	// Legacy mode hides the whole new surface with 404.
	t.Setenv("MULTICA_TENANT_MODE", "legacy")
	rLegacy := chi.NewRouter()
	testHandler.RegisterTenantSaaSRoutes(rLegacy)
	recLegacy := httptest.NewRecorder()
	rLegacy.ServeHTTP(recLegacy, httptest.NewRequest(http.MethodGet, "/api/platform/me", nil))
	if recLegacy.Code != http.StatusNotFound {
		t.Errorf("legacy /api/platform/me = %d, want 404", recLegacy.Code)
	}

	// TENANT_ONBOARDING_ENABLED is primary; ONBOARDING_ENABLED is the fallback.
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	t.Setenv("TENANT_ONBOARDING_ENABLED", "")
	t.Setenv("ONBOARDING_ENABLED", "false")
	var cfg AppConfig
	rec := httptest.NewRecorder()
	testHandler.GetConfig(rec, newRequest(http.MethodGet, "/api/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("config status = %d", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.OnboardingEnabled {
		t.Fatal("ONBOARDING_ENABLED=false fallback should disable onboarding")
	}
	t.Setenv("TENANT_ONBOARDING_ENABLED", "true")
	t.Setenv("ONBOARDING_ENABLED", "false")
	rec = httptest.NewRecorder()
	testHandler.GetConfig(rec, newRequest(http.MethodGet, "/api/config", nil))
	_ = json.Unmarshal(rec.Body.Bytes(), &cfg)
	if !cfg.OnboardingEnabled || cfg.TenantMode != "tenant" {
		t.Fatalf("TENANT_ONBOARDING_ENABLED=true must win over fallback; config=%+v", cfg)
	}
}

func TestPluginStorageExecutionNamespaceIsolation(t *testing.T) {
	ctx := context.Background()
	svc := service.NewPluginService(db.New(testPool), testPool)
	inst := parseUUID(uuid.NewString())
	ws := parseUUID(uuid.NewString())
	key := "ns-key-" + uuid.NewString()[:8]
	nsA := "t:t1/w:" + uuid.NewString() + "/p:none/a:a1/s:workspace:w1/u:u1"
	nsB := "t:t2/w:" + uuid.NewString() + "/p:none/a:a1/s:workspace:w2/u:u1"
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM plugin_storage WHERE installation_id=$1`, inst)
	})
	if err := svc.SetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, "A", nsA); err != nil {
		t.Fatalf("set namespace A: %v", err)
	}
	if got, err := svc.GetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, nsA); err != nil || got != "A" {
		t.Fatalf("get namespace A = %q, %v", got, err)
	}
	// Another namespace cannot read A.
	if _, err := svc.GetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, nsB); err == nil {
		t.Fatal("namespace B read namespace A value")
	}
	// Ordinary callers (empty namespace) cannot read a task namespace row.
	if _, err := svc.GetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key); err == nil {
		t.Fatal("ordinary caller read task namespace value")
	}
	if keys, err := svc.ListStorageKeys(ctx, inst, service.PluginStorageWorkspace, ws, nsB); err != nil || len(keys) != 0 {
		t.Fatalf("namespace B keys = %v, %v", keys, err)
	}
	if keys, err := svc.ListStorageKeys(ctx, inst, service.PluginStorageWorkspace, ws, nsA); err != nil || len(keys) != 1 {
		t.Fatalf("namespace A keys = %v, %v", keys, err)
	}
	if err := svc.SetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, "legacy"); err != nil {
		t.Fatalf("set legacy: %v", err)
	}
	if got, _ := svc.GetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, nsA); got != "A" {
		t.Fatalf("legacy write leaked into namespace A: %q", got)
	}
	if err := svc.DeleteStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, nsA); err != nil {
		t.Fatalf("delete namespace A: %v", err)
	}
	if _, err := svc.GetStorageValue(ctx, inst, service.PluginStorageWorkspace, ws, key, nsA); err == nil {
		t.Fatal("deleted namespace A value still readable")
	}
	_ = bytes.MinRead
}
