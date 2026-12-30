package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestTenantGovernanceReplaySixFlows replays the six tenant-governance flows
// named by ARCH-MUL-002 §3.1 against real handlers and PostgreSQL:
// registration review, invitation accept/decline, superadmin read-only audit,
// tenant suspension convergence, member removal/leave, and agent ownership
// transfer. Each flow asserts both the HTTP contract and the persisted rows.
func TestTenantGovernanceReplaySixFlows(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	ctx := context.Background()

	cleanupAudit := func(tenantID string) {
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM audit_event WHERE tenant_id=$1::uuid`, tenantID)
		})
	}

	t.Run("registration review", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		{
			f := newTenantGapFixture(t, "pending_review")
			cleanupAudit(f.tenantID)
			applicant, _ := f.user("replay-reg-applicant")
			admin, _ := f.user("replay-reg-admin")
			f.platformAdmin(admin)
			if _, err := testPool.Exec(ctx, `
				UPDATE tenant SET source='self_service', applicant_user_id=$2::uuid,
				       email_verified_at=now(), phone_verified_at=now()
				WHERE id=$1::uuid
			`, f.tenantID, applicant); err != nil {
				t.Fatalf("seed application: %v", err)
			}
			approveReq := testutil.WithURLParams(
				asUser(newRequest(http.MethodPost, "/api/platform/applications/"+f.tenantID+"/approve", map[string]any{}), admin),
				"id", f.tenantID,
			)
			rec := testutil.Call(t, testHandler.PlatformApproveApplication, approveReq)
			if rec.Code != http.StatusOK {
				t.Fatalf("approve application: %d %s", rec.Code, rec.Body.String())
			}
			var status, role string
			if err := testPool.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, f.tenantID).Scan(&status); err != nil || status != "active" {
				t.Fatalf("tenant status = %q err=%v, want active", status, err)
			}
			if err := testPool.QueryRow(ctx, `
				SELECT role FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND status='active'
			`, f.tenantID, applicant).Scan(&role); err != nil || role != "admin" {
				t.Fatalf("applicant membership role = %q err=%v, want admin", role, err)
			}
			var audits int
			if err := testPool.QueryRow(ctx, `
				SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid
				  AND action IN ('tenant.application.approved','tenant.admin.assigned','tenant.activated')
			`, f.tenantID).Scan(&audits); err != nil || audits != 3 {
				t.Fatalf("approval audit rows = %d err=%v, want 3", audits, err)
			}
			// A second approval is rejected as a state conflict.
			rec = testutil.Call(t, testHandler.PlatformApproveApplication, approveReq)
			if rec.Code != http.StatusConflict || errorCodeOf(t, rec.Body.Bytes()) != "conflict" {
				t.Fatalf("repeat approve = %d %s, want 409 conflict", rec.Code, rec.Body.String())
			}

			// Rejection: empty reason is validation; a valid reason persists
			// rejected status, review note, and audit row.
			rf := newTenantGapFixture(t, "pending_review")
			cleanupAudit(rf.tenantID)
			rejectApplicant, _ := rf.user("replay-reg-reject-applicant")
			if _, err := testPool.Exec(ctx, `UPDATE tenant SET source='self_service', applicant_user_id=$2::uuid WHERE id=$1::uuid`, rf.tenantID, rejectApplicant); err != nil {
				t.Fatalf("seed reject application: %v", err)
			}
			reject := func(reason string) *testutil.Response {
				req := testutil.WithURLParams(
					asUser(newRequest(http.MethodPost, "/api/platform/applications/"+rf.tenantID+"/reject", map[string]any{"reason": reason}), admin),
					"id", rf.tenantID,
				)
				return testutil.Call(t, testHandler.PlatformRejectApplication, req)
			}
			if resp := reject("   "); resp.Code != http.StatusUnprocessableEntity {
				t.Fatalf("empty reject reason = %d %s, want 422", resp.Code, resp.Body.String())
			}
			if resp := reject("incomplete materials"); resp.Code != http.StatusOK {
				t.Fatalf("reject application = %d %s", resp.Code, resp.Body.String())
			}
			var rejectStatus, reviewNote string
			if err := testPool.QueryRow(ctx, `SELECT status, COALESCE(review_note,'') FROM tenant WHERE id=$1::uuid`, rf.tenantID).Scan(&rejectStatus, &reviewNote); err != nil || rejectStatus != "rejected" || reviewNote != "incomplete materials" {
				t.Fatalf("rejected tenant = status %q note %q err=%v", rejectStatus, reviewNote, err)
			}
			var rejectAudits int
			if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='tenant.application.rejected'`, rf.tenantID).Scan(&rejectAudits); err != nil || rejectAudits != 1 {
				t.Fatalf("rejection audit rows = %d err=%v, want 1", rejectAudits, err)
			}
		}
	})

	t.Run("invitation accept decline", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		f := newTenantGapFixture(t, "pending_admin")
		cleanupAudit(f.tenantID)
		inviter, _ := f.user("replay-inviter")
		invitee, inviteeEmail := f.user("replay-invitee")
		other, _ := f.user("replay-other")
		decliner, declinerEmail := f.user("replay-decliner")
		expiredUser, expiredEmail := f.user("replay-expired")

		insertInvitation := func(email, status, role, expires string, inviteeUser string, withUser bool) string {
			var id string
			var userArg any
			if withUser {
				userArg = inviteeUser
			}
			if err := testPool.QueryRow(ctx, `
				INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, invitee_user_id, role, status, expires_at)
				VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, $6, `+expires+`)
				RETURNING id::text
			`, f.tenantID, inviter, email, userArg, role, status).Scan(&id); err != nil {
				t.Fatalf("insert invitation: %v", err)
			}
			return id
		}
		invID := insertInvitation(inviteeEmail, "pending", "admin", "now() + interval '1 day'", invitee, true)
		declineID := insertInvitation(declinerEmail, "pending", "member", "now() + interval '1 day'", decliner, true)
		expiredID := insertInvitation(expiredEmail, "pending", "member", "now() - interval '1 hour'", expiredUser, true)

		callInvite := func(h http.HandlerFunc, userID, id string) *testutil.Response {
			req := testutil.WithURLParams(asUser(newRequest(http.MethodPost, "/api/invitations/"+id+"/accept", map[string]any{}), userID), "id", id)
			return testutil.Call(t, h, req)
		}
		// Non-target accounts are refused per invitation.
		if resp := callInvite(testHandler.AcceptInvitation, other, invID); resp.Code != http.StatusForbidden || errorCodeOf(t, resp.Body.Bytes()) != "invitation_wrong_account" {
			t.Fatalf("wrong account accept = %d %s", resp.Code, resp.Body.String())
		}
		// First admin accept activates the pending_admin tenant and writes admin membership.
		if resp := callInvite(testHandler.AcceptInvitation, invitee, invID); resp.Code != http.StatusOK {
			t.Fatalf("accept invitation = %d %s", resp.Code, resp.Body.String())
		}
		var tenantStatus, role, invStatus string
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, f.tenantID).Scan(&tenantStatus); err != nil || tenantStatus != "active" {
			t.Fatalf("tenant status after accept = %q err=%v, want active", tenantStatus, err)
		}
		if err := testPool.QueryRow(ctx, `SELECT role FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND status='active'`, f.tenantID, invitee).Scan(&role); err != nil || role != "admin" {
			t.Fatalf("membership role after accept = %q err=%v, want admin", role, err)
		}
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_invitation WHERE id=$1::uuid`, invID).Scan(&invStatus); err != nil || invStatus != "accepted" {
			t.Fatalf("invitation status after accept = %q err=%v, want accepted", invStatus, err)
		}
		// Repeat acceptance is idempotent and leaves a single membership row.
		if resp := callInvite(testHandler.AcceptInvitation, invitee, invID); resp.Code != http.StatusOK {
			t.Fatalf("idempotent accept = %d %s", resp.Code, resp.Body.String())
		}
		var memberships int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, f.tenantID, invitee).Scan(&memberships); err != nil || memberships != 1 {
			t.Fatalf("membership rows after repeat accept = %d err=%v, want 1", memberships, err)
		}
		// Decline persists declined status and is scoped to the invitee.
		if resp := callInvite(testHandler.DeclineInvitation, decliner, declineID); resp.Code != http.StatusNoContent {
			t.Fatalf("decline invitation = %d %s", resp.Code, resp.Body.String())
		}
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_invitation WHERE id=$1::uuid`, declineID).Scan(&invStatus); err != nil || invStatus != "declined" {
			t.Fatalf("invitation status after decline = %q err=%v, want declined", invStatus, err)
		}
		if resp := callInvite(testHandler.DeclineInvitation, other, declineID); resp.Code != http.StatusForbidden {
			t.Fatalf("wrong account decline = %d %s, want 403", resp.Code, resp.Body.String())
		}
		// Expired invitation is rejected with 410.
		if resp := callInvite(testHandler.AcceptInvitation, expiredUser, expiredID); resp.Code != http.StatusGone || errorCodeOf(t, resp.Body.Bytes()) != "invitation_expired" {
			t.Fatalf("expired accept = %d %s, want 410 invitation_expired", resp.Code, resp.Body.String())
		}
	})

	t.Run("superadmin read-only audit", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		f := newTenantGapFixture(t, "active")
		cleanupAudit(f.tenantID)
		platformUser, _ := f.user("replay-platform")
		normalUser, _ := f.user("replay-normal")
		f.platformAdmin(platformUser)
		ws := f.workspace("Replay audit workspace")
		f.tenantMembership(normalUser, "admin", "active")
		f.member(ws, normalUser, "owner")

		getWorkspaces := func(userID string) *testutil.Response {
			req := testutil.WithURLParams(
				asUser(newRequest(http.MethodGet, "/api/platform/tenants/"+f.tenantID+"/content/workspaces", nil), userID),
				"tid", f.tenantID,
			)
			return testutil.Call(t, testHandler.PlatformContentWorkspaces, req)
		}
		rec := getWorkspaces(platformUser)
		if rec.Code != http.StatusOK {
			t.Fatalf("platform content read = %d %s", rec.Code, rec.Body.String())
		}
		var auditRows int
		if err := testPool.QueryRow(ctx, `
			SELECT count(*) FROM audit_event
			WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND category='platform_access' AND action='platform.content.read'
		`, f.tenantID, platformUser).Scan(&auditRows); err != nil || auditRows != 1 {
			t.Fatalf("platform.content.read audit rows = %d err=%v, want 1", auditRows, err)
		}
		// Tenant admin is not a platform admin and is denied.
		if resp := getWorkspaces(normalUser); resp.Code != http.StatusForbidden || errorCodeOf(t, resp.Body.Bytes()) != "platform_required" {
			t.Fatalf("non-platform content read = %d %s, want 403 platform_required", resp.Code, resp.Body.String())
		}
		// Content namespace rejects mutations with 405.
		writeHandler := contentReadOnlyMiddleware(http.HandlerFunc(testHandler.PlatformContentWorkspaces))
		writeReq := testutil.WithURLParams(
			asUser(newRequest(http.MethodPost, "/api/platform/tenants/"+f.tenantID+"/content/workspaces", map[string]any{"name": "x"}), platformUser),
			"tid", f.tenantID,
		)
		writeRec := httptest.NewRecorder()
		writeHandler.ServeHTTP(writeRec, writeReq)
		if writeRec.Code != http.StatusMethodNotAllowed || errorCodeOf(t, writeRec.Body.Bytes()) != "method_not_allowed" {
			t.Fatalf("content write = %d %s, want 405 method_not_allowed", writeRec.Code, writeRec.Body.String())
		}
		// Platform audit query is platform-admin only.
		auditReq := testutil.WithHeaders(
			newRequest(http.MethodGet, "/api/platform/audit-events?tenant_id="+f.tenantID, nil),
			"X-User-ID", platformUser,
		)
		auditRec := testutil.Call(t, testHandler.PlatformAuditEvents, auditReq)
		if auditRec.Code != http.StatusOK {
			t.Fatalf("platform audit query = %d %s", auditRec.Code, auditRec.Body.String())
		}
		var events struct {
			Items []map[string]any `json:"items"`
		}
		if err := json.Unmarshal(auditRec.Body.Bytes(), &events); err != nil || len(events.Items) == 0 {
			t.Fatalf("platform audit events = %v err=%v, want non-empty", events.Items, err)
		}
		normalAuditReq := testutil.WithHeaders(
			newRequest(http.MethodGet, "/api/platform/audit-events?tenant_id="+f.tenantID, nil),
			"X-User-ID", normalUser,
		)
		if resp := testutil.Call(t, testHandler.PlatformAuditEvents, normalAuditReq); resp.Code != http.StatusForbidden {
			t.Fatalf("non-platform audit query = %d %s, want 403", resp.Code, resp.Body.String())
		}
	})

	t.Run("tenant suspension convergence", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		f := newTenantGapFixture(t, "active")
		cleanupAudit(f.tenantID)
		admin, _ := f.user("replay-suspend-admin")
		member, _ := f.user("replay-suspend-member")
		f.tenantMembership(admin, "admin", "active")
		f.tenantMembership(member, "member", "active")
		f.platformAdmin(admin)
		ws := f.workspace("Replay suspend workspace")
		f.member(ws, admin, "owner")
		f.member(ws, member, "member")
		rt := dbfx.Runtime(t, "replay suspend runtime", testutil.Cols{
			"workspace_id": ws, "owner_id": admin, "visibility": "public", "tenant_id": f.tenantID,
		})
		agentID := f.agent(ws, "replay suspend agent", "workspace", ws, admin, admin, "active")
		if _, err := testPool.Exec(ctx, `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)
		taskIDs := map[string]string{
			"queued":   insertTenantScopedTask(t, agentID, rt, f.tenantID, member, "queued"),
			"deferred": insertTenantScopedTask(t, agentID, rt, f.tenantID, member, "deferred"),
		}

		suspend := func(reason string) *httptest.ResponseRecorder {
			req := testutil.WithURLParams(
				asUser(newRequest(http.MethodPost, "/api/platform/tenants/"+f.tenantID+"/suspend", map[string]any{"reason": reason}), admin),
				"id", f.tenantID,
			)
			w := httptest.NewRecorder()
			testHandler.PlatformSuspendTenant(w, req)
			return w
		}
		if w := suspend("  "); w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("suspend with blank reason = %d %s, want 422", w.Code, w.Body.String())
		}
		w := suspend("replay suspension")
		if w.Code != http.StatusOK {
			t.Fatalf("suspend tenant = %d %s", w.Code, w.Body.String())
		}
		var resp struct {
			StoppedTasks int `json:"stopped_tasks"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil || resp.StoppedTasks != 2 {
			t.Fatalf("suspend response = %s err=%v, want stopped_tasks=2", w.Body.String(), err)
		}
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, f.tenantID).Scan(&status); err != nil || status != "suspended" {
			t.Fatalf("tenant status after suspend = %q err=%v, want suspended", status, err)
		}
		for name, id := range taskIDs {
			var taskStatus, stoppedReason string
			if err := testPool.QueryRow(ctx, `
				SELECT status, COALESCE(stopped_reason,'') FROM agent_task_queue WHERE id=$1::uuid
			`, id).Scan(&taskStatus, &stoppedReason); err != nil || taskStatus != "cancelled" || stoppedReason != "tenant_suspended" {
				t.Fatalf("%s task after suspend = %q/%q err=%v, want cancelled/tenant_suspended", name, taskStatus, stoppedReason, err)
			}
		}
		// Suspending an already suspended tenant is a conflict.
		if w := suspend("again"); w.Code != http.StatusConflict {
			t.Fatalf("repeat suspend = %d %s, want 409", w.Code, w.Body.String())
		}
	})

	t.Run("member removal and leave", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		f := newTenantGapFixture(t, "active")
		cleanupAudit(f.tenantID)
		admin, _ := f.user("replay-exit-admin")
		removed, _ := f.user("replay-exit-removed")
		leaver, _ := f.user("replay-exit-leaver")
		f.tenantMembership(admin, "admin", "active")
		f.tenantMembership(removed, "member", "active")
		f.tenantMembership(leaver, "member", "active")
		ws := f.workspace("Replay exit workspace")
		f.member(ws, admin, "owner")
		f.member(ws, removed, "member")
		f.member(ws, leaver, "member")

		removeReq := testutil.WithURLParams(
			asUser(newRequest(http.MethodDelete, "/api/tenants/"+f.tenantID+"/members/"+removed, nil), admin),
			"tid", f.tenantID, "userId", removed,
		)
		if resp := testutil.Call(t, testHandler.RemoveTenantMember, removeReq); resp.Code != http.StatusOK {
			t.Fatalf("remove member = %d %s", resp.Code, resp.Body.String())
		}
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, f.tenantID, removed).Scan(&status); err != nil || status != "removed" {
			t.Fatalf("removed membership status = %q err=%v, want removed", status, err)
		}
		var memberRows int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, ws, removed).Scan(&memberRows); err != nil || memberRows != 0 {
			t.Fatalf("removed workspace rows = %d err=%v, want 0", memberRows, err)
		}
		var removedAudit int
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='tenant.member.removed' AND target_id=$2`, f.tenantID, removed).Scan(&removedAudit); err != nil || removedAudit != 1 {
			t.Fatalf("member removed audit rows = %d err=%v, want 1", removedAudit, err)
		}
		// Last active admin cannot be removed.
		lastAdminReq := testutil.WithURLParams(
			asUser(newRequest(http.MethodDelete, "/api/tenants/"+f.tenantID+"/members/"+admin, nil), admin),
			"tid", f.tenantID, "userId", admin,
		)
		if resp := testutil.Call(t, testHandler.RemoveTenantMember, lastAdminReq); resp.Code != http.StatusConflict || errorCodeOf(t, resp.Body.Bytes()) != "last_tenant_admin" {
			t.Fatalf("remove last admin = %d %s, want 409 last_tenant_admin", resp.Code, resp.Body.String())
		}
		// A member leaves, clearing tenant and workspace membership.
		leaveReq := testutil.WithURLParams(
			asUser(newRequest(http.MethodPost, "/api/tenants/"+f.tenantID+"/leave", map[string]any{}), leaver),
			"tid", f.tenantID,
		)
		if resp := testutil.Call(t, testHandler.LeaveTenant, leaveReq); resp.Code != http.StatusOK {
			t.Fatalf("leave tenant = %d %s", resp.Code, resp.Body.String())
		}
		if err := testPool.QueryRow(ctx, `SELECT status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, f.tenantID, leaver).Scan(&status); err != nil || status != "left" {
			t.Fatalf("left membership status = %q err=%v, want left", status, err)
		}
		if err := testPool.QueryRow(ctx, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, ws, leaver).Scan(&memberRows); err != nil || memberRows != 0 {
			t.Fatalf("left workspace rows = %d err=%v, want 0", memberRows, err)
		}
	})

	t.Run("agent ownership transfer", func(t *testing.T) {
		t.Setenv("MULTICA_TENANT_MODE", "tenant")
		f := newTenantGapFixture(t, "active")
		cleanupAudit(f.tenantID)
		owner, _ := f.user("replay-transfer-owner")
		recipient, _ := f.user("replay-transfer-recipient")
		rejecter, _ := f.user("replay-transfer-rejecter")
		f.tenantMembership(owner, "admin", "active")
		f.tenantMembership(recipient, "member", "active")
		f.tenantMembership(rejecter, "member", "active")
		ws := f.workspace("Replay transfer workspace")
		f.member(ws, owner, "owner")
		f.member(ws, recipient, "member")
		f.member(ws, rejecter, "member")
		agentID := f.agent(ws, "Replay transfer agent", "workspace", ws, owner, owner, "active")

		create := func(actor, toUser string) *testutil.Response {
			req := testutil.WithURLParams(
				asUser(newRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers", map[string]any{"to_user_id": toUser, "reason": "handover"}), actor),
				"id", agentID,
			)
			return testutil.Call(t, testHandler.CreateAgentTransfer, req)
		}
		decide := func(actor, transferID string, accept bool) *testutil.Response {
			action := "reject"
			if accept {
				action = "accept"
			}
			req := testutil.WithURLParams(
				asUser(newRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers/"+transferID+"/"+action, map[string]any{}), actor),
				"id", agentID, "transferId", transferID,
			)
			return testutil.Call(t, testHandler.DecideAgentTransfer(accept), req)
		}
		transferIDOf := func(resp *testutil.Response) string {
			var payload map[string]any
			if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode transfer: %v", err)
			}
			id, _ := payload["id"].(string)
			if id == "" {
				t.Fatalf("transfer payload missing id: %s", resp.Body.String())
			}
			return id
		}
		loadAgent := func() (managerID, ownerID, lifecycle string) {
			if err := testPool.QueryRow(ctx, `
				SELECT COALESCE(manager_user_id::text,''), COALESCE(owner_id::text,''), lifecycle_status
				FROM agent WHERE id=$1::uuid
			`, agentID).Scan(&managerID, &ownerID, &lifecycle); err != nil {
				t.Fatalf("load agent: %v", err)
			}
			return
		}

		// Create transfer pauses the agent and persists a pending row.
		resp := create(owner, recipient)
		if resp.Code != http.StatusCreated {
			t.Fatalf("create transfer = %d %s", resp.Code, resp.Body.String())
		}
		firstID := transferIDOf(resp)
		if _, _, lifecycle := loadAgent(); lifecycle != "paused_pending_transfer" {
			t.Fatalf("agent lifecycle after create = %q, want paused_pending_transfer", lifecycle)
		}
		// Accept moves ownership to the recipient and reactivates the agent.
		if resp := decide(recipient, firstID, true); resp.Code != http.StatusOK {
			t.Fatalf("accept transfer = %d %s", resp.Code, resp.Body.String())
		}
		manager, ownerID, lifecycle := loadAgent()
		if manager != recipient || ownerID != recipient || lifecycle != "active" {
			t.Fatalf("agent after accept = manager=%s owner=%s lifecycle=%s, want recipient/recipient/active", manager, ownerID, lifecycle)
		}
		var transferStatus string
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_transfer WHERE id=$1::uuid`, firstID).Scan(&transferStatus); err != nil || transferStatus != "accepted" {
			t.Fatalf("first transfer status = %q err=%v, want accepted", transferStatus, err)
		}
		// Reject keeps the current manager and reactivates the agent.
		resp = create(recipient, rejecter)
		if resp.Code != http.StatusCreated {
			t.Fatalf("create second transfer = %d %s", resp.Code, resp.Body.String())
		}
		secondID := transferIDOf(resp)
		if resp := decide(rejecter, secondID, false); resp.Code != http.StatusOK {
			t.Fatalf("reject transfer = %d %s", resp.Code, resp.Body.String())
		}
		manager, ownerID, lifecycle = loadAgent()
		if manager != recipient || ownerID != recipient || lifecycle != "active" {
			t.Fatalf("agent after reject = manager=%s owner=%s lifecycle=%s, want recipient/recipient/active", manager, ownerID, lifecycle)
		}
		if err := testPool.QueryRow(ctx, `SELECT status FROM agent_transfer WHERE id=$1::uuid`, secondID).Scan(&transferStatus); err != nil || transferStatus != "rejected" {
			t.Fatalf("second transfer status = %q err=%v, want rejected", transferStatus, err)
		}
	})
}
