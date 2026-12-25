package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// D-07 regression: a tenant-scoped agent is visible and invocable from another
// workspace of the same tenant by an active tenant member, while workspace,
// project, personal, guest, removed-member, and cross-tenant boundaries stay
// intact.
func TestTenantScopedAgentSharedAcrossTenantWorkspaces(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("r6-tenant-admin")
	ws1Member, _ := f.user("r6-ws1-member")
	ws2Owner, _ := f.user("r6-ws2-owner")
	ws2Member, _ := f.user("r6-ws2-member")
	ws2Removed, _ := f.user("r6-ws2-removed")
	ws2Guest, _ := f.user("r6-ws2-guest")
	ws2GuestMember, _ := f.user("r6-ws2-guest-member")

	f.tenantMembership(adminID, "admin", "active")
	for _, uid := range []string{ws1Member, ws2Owner, ws2Member, ws2Removed, ws2GuestMember} {
		f.tenantMembership(uid, "member", "active")
	}
	f.tenantMembership(ws2Guest, "guest", "restricted")

	ws1 := f.workspace("Round6 ws1")
	ws2 := f.workspace("Round6 ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws1, ws1Member, "member")
	f.member(ws2, ws2Owner, "owner")
	f.member(ws2, ws2Member, "member")
	f.member(ws2, ws2Removed, "member")
	f.member(ws2, ws2Guest, "guest")
	f.member(ws2, ws2GuestMember, "guest")

	foreign := newTenantGapFixture(t, "active")
	foreignUser, _ := foreign.user("r6-foreign-user")
	foreign.tenantMembership(foreignUser, "member", "active")
	foreignWS := foreign.workspace("Round6 foreign ws")
	foreign.member(foreignWS, foreignUser, "owner")

	rt := dbfx.Runtime(t, "round6 runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	tenantAgent := f.agent(ws1, "round6 tenant agent", "tenant", f.tenantID, adminID, adminID, "active")
	workspaceAgent := f.agent(ws1, "round6 workspace agent", "workspace", ws1, adminID, adminID, "active")
	personalAgent := f.agent(ws1, "round6 personal agent", "personal", ws1Member, ws1Member, ws1Member, "active")
	project := f.project(ws1, "Round6 project", "members", false)
	projectAgent := f.agent(ws1, "round6 project agent", "project", project, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, ws1, project, ws1Member, adminID); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	for _, id := range []string{tenantAgent, workspaceAgent, personalAgent, projectAgent} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
			VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
		`, id, ws1, adminID); err != nil {
			t.Fatalf("add invocation target: %v", err)
		}
	}

	listAgents := func(user, ws string) (int, []AgentResponse) {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/agents", user, ws, f.tenantID, nil), ws, user)
		w := httptest.NewRecorder()
		testHandler.ListAgents(w, req)
		var items []AgentResponse
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
				t.Fatalf("decode agent list: %v: %s", err, w.Body.String())
			}
		}
		return w.Code, items
	}
	hasAgent := func(items []AgentResponse, id string) bool {
		for _, item := range items {
			if item.ID == id {
				return true
			}
		}
		return false
	}
	getAgent := func(user, ws string, agentID string) int {
		req := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+agentID, user, ws, f.tenantID, nil), "id", agentID)
		req = withTenantMemberContext(t, req, ws, user)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}
	createChat := func(user, ws string, agentID string) *httptest.ResponseRecorder {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodPost, "/api/chat/sessions", user, ws, f.tenantID, map[string]any{
			"agent_id": agentID,
		}), ws, user)
		w := httptest.NewRecorder()
		testHandler.CreateChatSession(w, req)
		return w
	}
	listSessions := func(user, ws string) (int, []ChatSessionResponse) {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/chat/sessions", user, ws, f.tenantID, nil), ws, user)
		w := httptest.NewRecorder()
		testHandler.ListChatSessions(w, req)
		var items []ChatSessionResponse
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
				t.Fatalf("decode chat sessions: %v: %s", err, w.Body.String())
			}
		}
		return w.Code, items
	}

	// Positive: same-tenant active members and owners see and use the shared
	// tenant-scoped agent from ws2, while ws1-only agents stay hidden.
	code, ws2Items := listAgents(ws2Member, ws2)
	if code != http.StatusOK || !hasAgent(ws2Items, tenantAgent) {
		t.Fatalf("ws2 member list = %d, tenant agent present=%v, want 200 and present", code, hasAgent(ws2Items, tenantAgent))
	}
	for _, hidden := range []string{workspaceAgent, personalAgent, projectAgent} {
		if hasAgent(ws2Items, hidden) {
			t.Fatalf("ws2 member list leaked ws1-only agent %s", hidden)
		}
	}
	if code, items := listAgents(ws2Owner, ws2); code != http.StatusOK || !hasAgent(items, tenantAgent) {
		t.Fatalf("ws2 owner list = %d, tenant agent present=%v", code, hasAgent(items, tenantAgent))
	}
	if code, items := listAgents(ws1Member, ws1); code != http.StatusOK || !hasAgent(items, tenantAgent) || !hasAgent(items, personalAgent) {
		t.Fatalf("ws1 home list = %d, tenant=%v personal=%v", code, hasAgent(items, tenantAgent), hasAgent(items, personalAgent))
	}

	if got := getAgent(ws2Member, ws2, tenantAgent); got != http.StatusOK {
		t.Fatalf("ws2 member GET tenant agent = %d, want 200", got)
	}
	if got := getAgent(ws2Owner, ws2, tenantAgent); got != http.StatusOK {
		t.Fatalf("ws2 owner GET tenant agent = %d, want 200", got)
	}
	if got := getAgent(ws1Member, ws1, tenantAgent); got != http.StatusOK {
		t.Fatalf("ws1 member GET tenant agent = %d, want 200", got)
	}

	chatResp := createChat(ws2Member, ws2, tenantAgent)
	if chatResp.Code != http.StatusCreated {
		t.Fatalf("ws2 member chat with tenant agent = %d, want 201: %s", chatResp.Code, chatResp.Body.String())
	}
	var session ChatSessionResponse
	if err := json.Unmarshal(chatResp.Body.Bytes(), &session); err != nil || session.ID == "" || session.AgentID != tenantAgent || session.WorkspaceID != ws2 {
		t.Fatalf("ws2 chat session payload = %+v err=%v", session, err)
	}
	if code, sessions := listSessions(ws2Member, ws2); code != http.StatusOK {
		t.Fatalf("ws2 member list sessions = %d, want 200", code)
	} else {
		found := false
		for _, s := range sessions {
			if s.ID == session.ID && s.AgentID == tenantAgent {
				found = true
			}
		}
		if !found {
			t.Fatalf("ws2 session list missing tenant-agent session %s: %+v", session.ID, sessions)
		}
	}

	// Tenant governance list remains unchanged and still includes the agent.
	taReq := testutil.WithHeaders(
		testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/tenants/"+f.tenantID+"/agents", nil), "tid", f.tenantID),
		"X-User-ID", adminID,
	)
	taRec := testutil.Call(t, testHandler.ListTenantAgents, taReq).Want(http.StatusOK)
	var taList struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(taRec.Body.Bytes(), &taList); err != nil {
		t.Fatalf("decode tenant agent list: %v", err)
	}
	taHas := false
	for _, item := range taList.Items {
		if item.ID == tenantAgent {
			taHas = true
		}
	}
	if !taHas {
		t.Fatalf("tenant governance list missing tenant agent %s", tenantAgent)
	}

	// Negative: guests in ws2, even with active tenant membership, cannot see
	// or invoke the tenant agent from ws2.
	for _, guest := range []string{ws2Guest, ws2GuestMember} {
		if code, items := listAgents(guest, ws2); code != http.StatusOK || hasAgent(items, tenantAgent) {
			t.Fatalf("guest %s ws2 list = %d, tenant agent present=%v, want 200 and absent", guest, code, hasAgent(items, tenantAgent))
		}
		if got := getAgent(guest, ws2, tenantAgent); got != http.StatusForbidden {
			t.Fatalf("guest %s GET tenant agent = %d, want 403", guest, got)
		}
		if got := createChat(guest, ws2, tenantAgent).Code; got != http.StatusForbidden {
			t.Fatalf("guest %s chat tenant agent = %d, want 403", guest, got)
		}
	}

	// Negative: ws1 workspace/personal/project agents remain unreachable from ws2.
	for _, hidden := range []string{workspaceAgent, personalAgent, projectAgent} {
		if got := getAgent(ws2Member, ws2, hidden); got != http.StatusNotFound {
			t.Fatalf("ws2 GET ws1-only agent %s = %d, want 404", hidden, got)
		}
		if got := createChat(ws2Member, ws2, hidden).Code; got != http.StatusNotFound {
			t.Fatalf("ws2 chat ws1-only agent %s = %d, want 404", hidden, got)
		}
	}

	// Negative: a non-member of ws2 cannot list or read through ws2.
	nonMemberList := httptest.NewRecorder()
	testHandler.ListAgents(nonMemberList, tenantScopedRequest(http.MethodGet, "/api/agents", ws1Member, ws2, f.tenantID, nil))
	if nonMemberList.Code != http.StatusNotFound {
		t.Fatalf("ws1 member list ws2 = %d, want 404", nonMemberList.Code)
	}
	nonMemberGetReq := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+tenantAgent, ws1Member, ws2, f.tenantID, nil), "id", tenantAgent)
	if got := testutil.Call(t, testHandler.GetAgent, nonMemberGetReq).Code; got != http.StatusNotFound {
		t.Fatalf("ws1 member GET tenant agent via ws2 = %d, want 404", got)
	}

	// Negative: another tenant's workspace cannot see, read, or invoke it.
	foreignListReq := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/agents", foreignUser, foreignWS, foreign.tenantID, nil), foreignWS, foreignUser)
	foreignList := httptest.NewRecorder()
	testHandler.ListAgents(foreignList, foreignListReq)
	if foreignList.Code != http.StatusOK {
		t.Fatalf("foreign tenant list = %d, want 200", foreignList.Code)
	}
	var foreignItems []AgentResponse
	if err := json.Unmarshal(foreignList.Body.Bytes(), &foreignItems); err != nil {
		t.Fatalf("decode foreign list: %v", err)
	}
	if hasAgent(foreignItems, tenantAgent) {
		t.Fatal("foreign tenant list leaked cross-tenant agent")
	}
	foreignGetReq := withTenantMemberContext(t, withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+tenantAgent, foreignUser, foreignWS, foreign.tenantID, nil), "id", tenantAgent), foreignWS, foreignUser)
	if got := testutil.Call(t, testHandler.GetAgent, foreignGetReq).Code; got != http.StatusNotFound {
		t.Fatalf("foreign tenant GET tenant agent = %d, want 404", got)
	}
	foreignChatReq := withTenantMemberContext(t, tenantScopedRequest(http.MethodPost, "/api/chat/sessions", foreignUser, foreignWS, foreign.tenantID, map[string]any{
		"agent_id": tenantAgent,
	}), foreignWS, foreignUser)
	foreignChat := httptest.NewRecorder()
	testHandler.CreateChatSession(foreignChat, foreignChatReq)
	if foreignChat.Code != http.StatusNotFound {
		t.Fatalf("foreign tenant chat tenant agent = %d, want 404", foreignChat.Code)
	}

	// Removed tenant membership: still a ws2 member, but loses tenant-shared access.
	if code, items := listAgents(ws2Removed, ws2); code != http.StatusOK || !hasAgent(items, tenantAgent) {
		t.Fatalf("pre-removal ws2 member list = %d, tenant present=%v", code, hasAgent(items, tenantAgent))
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, f.tenantID, ws2Removed); err != nil {
		t.Fatalf("remove tenant membership: %v", err)
	}
	if code, items := listAgents(ws2Removed, ws2); code != http.StatusOK || hasAgent(items, tenantAgent) {
		t.Fatalf("removed tenant member ws2 list = %d, tenant present=%v, want absent", code, hasAgent(items, tenantAgent))
	}
	if got := getAgent(ws2Removed, ws2, tenantAgent); got != http.StatusForbidden {
		t.Fatalf("removed tenant member GET tenant agent = %d, want 403", got)
	}
	if got := createChat(ws2Removed, ws2, tenantAgent).Code; got != http.StatusForbidden {
		t.Fatalf("removed tenant member chat tenant agent = %d, want 403", got)
	}
}

// D-08 regression: promoting a workspace guest conflict never downgrades an
// existing tenant admin, and keeps existing active member/guest promotion
// semantics plus audit, epoch bump, keep_guest, self-grant denial, and invalid
// decision handling.
func TestGuestPromotionPreservesExistingTenantAdmin(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	resolverID, _ := f.user("r6-resolver-admin")
	existingAdminID, _ := f.user("r6-existing-admin")
	existingMemberID, _ := f.user("r6-existing-member")
	existingGuestID, _ := f.user("r6-existing-guest")
	noRowGuestID, _ := f.user("r6-no-row-guest")
	keepGuestID, _ := f.user("r6-keep-guest")
	selfGuestID, _ := f.user("r6-self-guest")
	invalidGuestID, _ := f.user("r6-invalid-guest")

	f.tenantMembership(resolverID, "admin", "active")
	f.tenantMembership(existingAdminID, "admin", "active")
	f.tenantMembership(existingMemberID, "member", "active")
	f.tenantMembership(existingGuestID, "guest", "restricted")
	f.tenantMembership(keepGuestID, "guest", "restricted")
	f.tenantMembership(selfGuestID, "admin", "active")
	f.tenantMembership(invalidGuestID, "guest", "restricted")

	ws := f.workspace("Round6 migration workspace")
	f.member(ws, resolverID, "owner")
	for _, uid := range []string{existingAdminID, existingMemberID, existingGuestID, noRowGuestID, keepGuestID, selfGuestID, invalidGuestID} {
		f.member(ws, uid, "guest")
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM audit_event WHERE tenant_id=$1::uuid`, f.tenantID)
	})

	conflictID := func(userID string) string { return "guest:" + userID + ":" + ws }
	resolve := func(actor string, items []map[string]any) (*testutil.Response, []struct {
		ConflictID string `json:"conflict_id"`
		Status     string `json:"status"`
		Code       string `json:"code"`
	}) {
		req := testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/tenants/"+f.tenantID+"/migration/conflicts/resolve", map[string]any{
			"items": items,
		}), "X-User-ID", actor)
		req = testutil.WithURLParams(req, "tid", f.tenantID)
		rec := testutil.Call(t, testHandler.TenantResolveConflicts, req)
		var payload struct {
			Items []struct {
				ConflictID string `json:"conflict_id"`
				Status     string `json:"status"`
				Code       string `json:"code"`
			} `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode resolve response: %v: %s", err, rec.Body.String())
		}
		return rec, payload.Items
	}
	epochOf := func(userID string) int64 {
		var epoch int64
		if err := testPool.QueryRow(context.Background(), `
			SELECT COALESCE((SELECT epoch FROM user_authz_epoch WHERE user_id=$1::uuid), 0)
		`, userID).Scan(&epoch); err != nil {
			t.Fatalf("load authz epoch: %v", err)
		}
		return epoch
	}
	membershipOf := func(userID string) (role, status string, exists bool) {
		err := testPool.QueryRow(context.Background(), `
			SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, f.tenantID, userID).Scan(&role, &status)
		if err != nil {
			if err.Error() == "no rows in result set" {
				return "", "", false
			}
			t.Fatalf("load tenant membership: %v", err)
		}
		return role, status, true
	}
	auditCount := func(action, actorID, targetID string) int {
		var n int
		if err := testPool.QueryRow(context.Background(), `
			SELECT count(*) FROM audit_event
			WHERE tenant_id=$1::uuid AND action=$2 AND actor_id=$3::uuid AND target_id=$4::uuid
		`, f.tenantID, action, actorID, targetID).Scan(&n); err != nil {
			t.Fatalf("count audit events: %v", err)
		}
		return n
	}

	epochsBefore := map[string]int64{}
	for _, uid := range []string{existingAdminID, existingMemberID, existingGuestID, noRowGuestID} {
		epochsBefore[uid] = epochOf(uid)
	}

	rec, items := resolve(resolverID, []map[string]any{
		{"conflict_id": conflictID(existingAdminID), "decision": "promote_member"},
		{"conflict_id": conflictID(existingMemberID), "decision": "promote_member"},
		{"conflict_id": conflictID(existingGuestID), "decision": "promote_member"},
		{"conflict_id": conflictID(noRowGuestID), "decision": "promote_member"},
	})
	if rec.Code != http.StatusOK || len(items) != 4 {
		t.Fatalf("promote resolve = %d items=%+v body=%s", rec.Code, items, rec.Body.String())
	}
	for _, item := range items {
		if item.Status != "resolved" {
			t.Fatalf("promote item not resolved: %+v", item)
		}
	}

	if role, status, ok := membershipOf(existingAdminID); !ok || role != "admin" || status != "active" {
		t.Fatalf("existing tenant admin after promotion = %s/%s (exists=%v), want admin/active", role, status, ok)
	}
	if role, status, ok := membershipOf(existingMemberID); !ok || role != "member" || status != "active" {
		t.Fatalf("existing tenant member after promotion = %s/%s (exists=%v), want member/active", role, status, ok)
	}
	for _, uid := range []string{existingGuestID, noRowGuestID} {
		if role, status, ok := membershipOf(uid); !ok || role != "member" || status != "active" {
			t.Fatalf("promoted guest %s = %s/%s (exists=%v), want member/active", uid, role, status, ok)
		}
	}
	for _, uid := range []string{existingAdminID, existingMemberID, existingGuestID, noRowGuestID} {
		if epochOf(uid) <= epochsBefore[uid] {
			t.Fatalf("authz epoch for %s did not increase: before=%d after=%d", uid, epochsBefore[uid], epochOf(uid))
		}
		if n := auditCount("tenant.member.guest_promoted", resolverID, uid); n != 1 {
			t.Fatalf("guest_promoted audit for %s = %d, want 1", uid, n)
		}
	}

	// keep_guest leaves the restricted guest unchanged.
	rec, items = resolve(resolverID, []map[string]any{
		{"conflict_id": conflictID(keepGuestID), "decision": "keep_guest"},
	})
	if rec.Code != http.StatusOK || len(items) != 1 || items[0].Status != "resolved" {
		t.Fatalf("keep_guest resolve = %d items=%+v", rec.Code, items)
	}
	if role, status, ok := membershipOf(keepGuestID); !ok || role != "guest" || status != "restricted" {
		t.Fatalf("keep_guest membership = %s/%s (exists=%v), want guest/restricted", role, status, ok)
	}

	// A tenant admin who is also a workspace guest cannot promote themselves.
	rec, items = resolve(selfGuestID, []map[string]any{
		{"conflict_id": conflictID(selfGuestID), "decision": "promote_member"},
	})
	if rec.Code != http.StatusUnprocessableEntity || len(items) != 1 || items[0].Code != "self_grant_forbidden" {
		t.Fatalf("self promotion resolve = %d items=%+v, want 422 self_grant_forbidden", rec.Code, items)
	}
	if role, status, ok := membershipOf(selfGuestID); !ok || role != "admin" || status != "active" {
		t.Fatalf("self-grant target membership = %s/%s (exists=%v), want admin/active", role, status, ok)
	}
	if n := auditCount("authz.self_grant_denied", selfGuestID, selfGuestID); n != 1 {
		t.Fatalf("self_grant_denied audit count = %d, want 1", n)
	}

	// Invalid decision is rejected with 422 and changes nothing.
	rec, items = resolve(resolverID, []map[string]any{
		{"conflict_id": conflictID(invalidGuestID), "decision": "bogus"},
	})
	if rec.Code != http.StatusUnprocessableEntity || len(items) != 1 || items[0].Code != "validation_failed" {
		t.Fatalf("invalid decision resolve = %d items=%+v, want 422 validation_failed", rec.Code, items)
	}
	if role, status, ok := membershipOf(invalidGuestID); !ok || role != "guest" || status != "restricted" {
		t.Fatalf("invalid decision changed membership = %s/%s (exists=%v)", role, status, ok)
	}
}

// D-09 regression: transfer creation requires a recipient who is an active
// non-guest member of both the agent workspace and tenant (plus project scope
// when applicable); transfer list/accept/reject enforce workspace and tenant
// authorization; a valid accept keeps a personal agent reachable to its new
// owner and preserves historical execution namespaces.
func TestAgentTransferAuthorizationAndReachability(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	owner1, _ := f.user("r6-transfer-owner")
	validRecipient, _ := f.user("r6-transfer-recipient")
	rejectRecipient, _ := f.user("r6-transfer-rejecter")
	nonWsMember, _ := f.user("r6-transfer-nonws")
	wsGuestTenantMember, _ := f.user("r6-transfer-wsguest")
	tenantGuest, _ := f.user("r6-transfer-tenguest")
	removedTenant, _ := f.user("r6-transfer-removed")
	tenantAdmin, _ := f.user("r6-transfer-ta")
	tenantAdminMember, _ := f.user("r6-transfer-ta-member")

	f.tenantMembership(owner1, "admin", "active")
	for _, uid := range []string{validRecipient, rejectRecipient, nonWsMember, wsGuestTenantMember, removedTenant, tenantAdminMember} {
		f.tenantMembership(uid, "member", "active")
	}
	f.tenantMembership(tenantGuest, "guest", "restricted")
	f.tenantMembership(tenantAdmin, "admin", "active")
	f.tenantMembership(tenantAdminMember, "admin", "active")

	wsA := f.workspace("Round6 transfer wsA")
	wsB := f.workspace("Round6 transfer wsB")
	f.member(wsA, owner1, "owner")
	f.member(wsA, validRecipient, "member")
	f.member(wsA, rejectRecipient, "member")
	f.member(wsA, tenantAdminMember, "member")
	f.member(wsA, wsGuestTenantMember, "guest")
	f.member(wsA, tenantGuest, "guest")
	f.member(wsA, removedTenant, "member")
	f.member(wsB, nonWsMember, "owner")

	foreign := newTenantGapFixture(t, "active")
	foreignUser, _ := foreign.user("r6-transfer-foreign")
	foreign.tenantMembership(foreignUser, "member", "active")
	foreignWS := foreign.workspace("Round6 transfer foreign ws")
	foreign.member(foreignWS, foreignUser, "owner")

	rt := dbfx.Runtime(t, "round6 transfer runtime", testutil.Cols{
		"workspace_id": wsA, "owner_id": owner1, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	personalAgent := f.agent(wsA, "round6 personal transfer", "personal", owner1, owner1, owner1, "active")
	workspaceAgent := f.agent(wsA, "round6 workspace transfer", "workspace", wsA, owner1, owner1, "active")
	project := f.project(wsA, "Round6 transfer project", "members", false)
	projectAgent := f.agent(wsA, "round6 project transfer", "project", project, owner1, owner1, "active")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, wsA, project, owner1, owner1); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	for _, id := range []string{personalAgent, workspaceAgent, projectAgent} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
			VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
		`, id, wsA, owner1); err != nil {
			t.Fatalf("add invocation target: %v", err)
		}
	}
	taskID := insertTenantScopedTask(t, personalAgent, rt, f.tenantID, owner1, "completed")
	const originalNamespace = "u:round6:personal:old-owner"
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET execution_namespace=$2 WHERE id=$1::uuid`, taskID, originalNamespace); err != nil {
		t.Fatalf("seed execution namespace: %v", err)
	}

	lifecycleOf := func(agentID string) string {
		var lifecycle string
		if err := testPool.QueryRow(context.Background(), `SELECT lifecycle_status FROM agent WHERE id=$1::uuid`, agentID).Scan(&lifecycle); err != nil {
			t.Fatalf("load agent lifecycle: %v", err)
		}
		return lifecycle
	}
	pendingCount := func(agentID string) int {
		var n int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_transfer WHERE agent_id=$1::uuid AND status='pending'`, agentID).Scan(&n); err != nil {
			t.Fatalf("count pending transfers: %v", err)
		}
		return n
	}
	createTransfer := func(actor, agentID, toUser string) *testutil.Response {
		req := testutil.WithURLParams(
			testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers", map[string]any{
				"to_user_id": toUser, "reason": "handover",
			}), "X-User-ID", actor),
			"id", agentID,
		)
		return testutil.Call(t, testHandler.CreateAgentTransfer, req)
	}
	listTransfers := func(actor, agentID string) int {
		req := testutil.WithURLParams(
			testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/agents/"+agentID+"/transfers", nil), "X-User-ID", actor),
			"id", agentID,
		)
		return testutil.Call(t, testHandler.ListAgentTransfers, req).Code
	}
	decideTransfer := func(actor, agentID, transferID string, accept bool) *testutil.Response {
		action := "reject"
		if accept {
			action = "accept"
		}
		req := testutil.WithURLParams(
			testutil.WithHeaders(testutil.JSONRequest(http.MethodPost, "/api/agents/"+agentID+"/transfers/"+transferID+"/"+action, map[string]any{}), "X-User-ID", actor),
			"id", agentID, "transferId", transferID,
		)
		return testutil.Call(t, testHandler.DecideAgentTransfer(accept), req)
	}

	// Recipient validation: non-workspace members, guests, removed tenant
	// members, cross-tenant users, non-project members, malformed IDs, and
	// self-transfer are all rejected before any transfer row or pause is written.
	invalidRecipients := []struct {
		name    string
		agentID string
		toUser  string
	}{
		{"non-ws active tenant member", personalAgent, nonWsMember},
		{"workspace guest with active tenant membership", personalAgent, wsGuestTenantMember},
		{"tenant guest", personalAgent, tenantGuest},
		{"tenant admin not in workspace", personalAgent, tenantAdmin},
		{"foreign tenant member", personalAgent, foreignUser},
		{"malformed user id", personalAgent, "not-a-uuid"},
		{"self", personalAgent, owner1},
		{"non-ws workspace-agent recipient", workspaceAgent, nonWsMember},
		{"project non-member", projectAgent, rejectRecipient},
	}
	for _, tc := range invalidRecipients {
		rec := createTransfer(owner1, tc.agentID, tc.toUser)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("create transfer %q: status %d, want 422: %s", tc.name, rec.Code, rec.Body.String())
		}
		if n := pendingCount(tc.agentID); n != 0 {
			t.Fatalf("create transfer %q created %d pending rows, want 0", tc.name, n)
		}
		if lifecycle := lifecycleOf(tc.agentID); lifecycle != "active" {
			t.Fatalf("create transfer %q changed lifecycle to %q, want active", tc.name, lifecycle)
		}
	}
	// Tenant membership removal also invalidates a recipient even when they
	// remain a workspace member.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, f.tenantID, removedTenant); err != nil {
		t.Fatalf("remove tenant membership: %v", err)
	}
	if rec := createTransfer(owner1, personalAgent, removedTenant); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create transfer removed tenant member: status %d, want 422: %s", rec.Code, rec.Body.String())
	}
	if pendingCount(personalAgent) != 0 || lifecycleOf(personalAgent) != "active" {
		t.Fatal("removed tenant member create left transfer or pause state")
	}

	// Project-scope recipient must be a project member as well as a workspace
	// and tenant member; adding them to the project allows the transfer.
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, wsA, project, rejectRecipient, owner1); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	projectRec := createTransfer(owner1, projectAgent, rejectRecipient)
	if projectRec.Code != http.StatusCreated {
		t.Fatalf("create project transfer: status %d: %s", projectRec.Code, projectRec.Body.String())
	}
	var projectTransfer map[string]any
	if err := json.Unmarshal(projectRec.Body.Bytes(), &projectTransfer); err != nil {
		t.Fatalf("decode project transfer: %v", err)
	}
	projectTransferID, _ := projectTransfer["id"].(string)
	if projectTransferID == "" || lifecycleOf(projectAgent) != "paused_pending_transfer" {
		t.Fatalf("project transfer payload=%v lifecycle=%q", projectTransfer, lifecycleOf(projectAgent))
	}
	if rec := decideTransfer(rejectRecipient, projectAgent, projectTransferID, false); rec.Code != http.StatusOK {
		t.Fatalf("reject project transfer: status %d: %s", rec.Code, rec.Body.String())
	}
	if lifecycleOf(projectAgent) != "active" {
		t.Fatalf("project agent lifecycle after reject = %q, want active", lifecycleOf(projectAgent))
	}

	// Valid personal-agent transfer to a wsA active member.
	rec := createTransfer(owner1, personalAgent, validRecipient)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create personal transfer: status %d: %s", rec.Code, rec.Body.String())
	}
	var transfer map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &transfer); err != nil {
		t.Fatalf("decode personal transfer: %v", err)
	}
	transferID, _ := transfer["id"].(string)
	if transferID == "" || lifecycleOf(personalAgent) != "paused_pending_transfer" {
		t.Fatalf("personal transfer payload=%v lifecycle=%q", transfer, lifecycleOf(personalAgent))
	}

	// Transfer list visibility: manager, tenant admin (even without workspace
	// membership), and valid recipient may read; non-members, guests, removed
	// tenant members, and unrelated workspace members cannot.
	for _, actor := range []string{owner1, validRecipient, tenantAdmin} {
		if got := listTransfers(actor, personalAgent); got != http.StatusOK {
			t.Fatalf("list transfers as %s = %d, want 200", actor, got)
		}
	}
	for _, actor := range []string{nonWsMember, wsGuestTenantMember, tenantGuest, removedTenant, foreignUser, rejectRecipient} {
		if got := listTransfers(actor, personalAgent); got != http.StatusForbidden {
			t.Fatalf("list transfers as %s = %d, want 403", actor, got)
		}
	}

	// A non-recipient cannot accept.
	if rec := decideTransfer(rejectRecipient, personalAgent, transferID, true); rec.Code != http.StatusForbidden {
		t.Fatalf("non-recipient accept = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if pendingCount(personalAgent) != 1 || lifecycleOf(personalAgent) != "paused_pending_transfer" {
		t.Fatal("non-recipient accept mutated pending transfer or lifecycle")
	}

	// Removing workspace membership blocks listing and accepting until restored.
	if _, err := testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, wsA, validRecipient); err != nil {
		t.Fatalf("remove workspace membership: %v", err)
	}
	if got := listTransfers(validRecipient, personalAgent); got != http.StatusForbidden {
		t.Fatalf("removed workspace member list transfers = %d, want 403", got)
	}
	if rec := decideTransfer(validRecipient, personalAgent, transferID, true); rec.Code != http.StatusForbidden {
		t.Fatalf("removed workspace member accept = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if pendingCount(personalAgent) != 1 || lifecycleOf(personalAgent) != "paused_pending_transfer" {
		t.Fatal("removed workspace member accept mutated pending transfer or lifecycle")
	}
	f.member(wsA, validRecipient, "member")

	// Removing tenant membership also blocks until restored.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, f.tenantID, validRecipient); err != nil {
		t.Fatalf("remove recipient tenant membership: %v", err)
	}
	if got := listTransfers(validRecipient, personalAgent); got != http.StatusForbidden {
		t.Fatalf("removed tenant member list transfers = %d, want 403", got)
	}
	if rec := decideTransfer(validRecipient, personalAgent, transferID, true); rec.Code != http.StatusForbidden {
		t.Fatalf("removed tenant member accept = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if pendingCount(personalAgent) != 1 || lifecycleOf(personalAgent) != "paused_pending_transfer" {
		t.Fatal("removed tenant member accept mutated pending transfer or lifecycle")
	}
	f.tenantMembership(validRecipient, "member", "active")

	// Valid accept hands the personal agent to the new wsA owner.
	acceptRec := decideTransfer(validRecipient, personalAgent, transferID, true)
	if acceptRec.Code != http.StatusOK {
		t.Fatalf("accept personal transfer: status %d: %s", acceptRec.Code, acceptRec.Body.String())
	}
	var managerID, ownerID, scopeID, lifecycle string
	if err := testPool.QueryRow(context.Background(), `
		SELECT COALESCE(manager_user_id::text,''), COALESCE(owner_id::text,''), COALESCE(scope_id::text,''), lifecycle_status
		FROM agent WHERE id=$1::uuid
	`, personalAgent).Scan(&managerID, &ownerID, &scopeID, &lifecycle); err != nil {
		t.Fatalf("load agent after accept: %v", err)
	}
	if managerID != validRecipient || ownerID != validRecipient || scopeID != validRecipient || lifecycle != "active" {
		t.Fatalf("personal agent after accept: manager=%s owner=%s scope=%s lifecycle=%s", managerID, ownerID, scopeID, lifecycle)
	}
	var namespace string
	if err := testPool.QueryRow(context.Background(), `SELECT execution_namespace FROM agent_task_queue WHERE id=$1::uuid`, taskID).Scan(&namespace); err != nil {
		t.Fatalf("load execution namespace: %v", err)
	}
	if namespace != originalNamespace {
		t.Fatalf("historical execution_namespace = %q, want %q", namespace, originalNamespace)
	}

	// New owner can list, view, and start a chat session in wsA.
	listAgents := func(user, ws string) []AgentResponse {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/agents", user, ws, f.tenantID, nil), ws, user)
		w := httptest.NewRecorder()
		testHandler.ListAgents(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("list agents as %s = %d: %s", user, w.Code, w.Body.String())
		}
		var items []AgentResponse
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatalf("decode agent list: %v", err)
		}
		return items
	}
	hasAgent := func(items []AgentResponse, id string) bool {
		for _, item := range items {
			if item.ID == id {
				return true
			}
		}
		return false
	}
	if items := listAgents(validRecipient, wsA); !hasAgent(items, personalAgent) {
		t.Fatalf("new owner list missing personal agent %s", personalAgent)
	}
	getAgent := func(user, ws, agentID string) int {
		req := withTenantMemberContext(t, withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+agentID, user, ws, f.tenantID, nil), "id", agentID), ws, user)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}
	if got := getAgent(validRecipient, wsA, personalAgent); got != http.StatusOK {
		t.Fatalf("new owner GET personal agent = %d, want 200", got)
	}
	chatReq := withTenantMemberContext(t, tenantScopedRequest(http.MethodPost, "/api/chat/sessions", validRecipient, wsA, f.tenantID, map[string]any{
		"agent_id": personalAgent,
	}), wsA, validRecipient)
	chatResp := httptest.NewRecorder()
	testHandler.CreateChatSession(chatResp, chatReq)
	if chatResp.Code != http.StatusCreated {
		t.Fatalf("new owner chat personal agent = %d, want 201: %s", chatResp.Code, chatResp.Body.String())
	}
	var session ChatSessionResponse
	if err := json.Unmarshal(chatResp.Body.Bytes(), &session); err != nil || session.ID == "" {
		t.Fatalf("decode new owner chat session: %v %s", err, chatResp.Body.String())
	}
	sessReq := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/chat/sessions", validRecipient, wsA, f.tenantID, nil), wsA, validRecipient)
	sessResp := httptest.NewRecorder()
	testHandler.ListChatSessions(sessResp, sessReq)
	if sessResp.Code != http.StatusOK {
		t.Fatalf("new owner list sessions = %d, want 200: %s", sessResp.Code, sessResp.Body.String())
	}
	var sessions []ChatSessionResponse
	if err := json.Unmarshal(sessResp.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("decode sessions: %v", err)
	}
	foundSession := false
	for _, s := range sessions {
		if s.ID == session.ID && s.AgentID == personalAgent {
			foundSession = true
		}
	}
	if !foundSession {
		t.Fatalf("new owner session list missing session %s", session.ID)
	}

	// Old owner and tenant admins cannot manage a personal agent; listing and
	// detail access also stay bound to the new owner.
	if items := listAgents(owner1, wsA); hasAgent(items, personalAgent) {
		t.Fatal("old owner list still contains personal agent after accept")
	}
	if got := getAgent(owner1, wsA, personalAgent); got != http.StatusForbidden {
		t.Fatalf("old owner GET personal agent = %d, want 403", got)
	}
	if rec := createTransfer(owner1, personalAgent, rejectRecipient); rec.Code != http.StatusForbidden {
		t.Fatalf("old owner create transfer = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := createTransfer(tenantAdmin, personalAgent, rejectRecipient); rec.Code != http.StatusForbidden {
		t.Fatalf("tenant admin create transfer = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if rec := createTransfer(tenantAdminMember, personalAgent, rejectRecipient); rec.Code != http.StatusForbidden {
		t.Fatalf("workspace-member tenant admin create transfer = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// New owner can manage the agent (start a follow-up transfer, rejected to
	// restore active lifecycle).
	followUp := createTransfer(validRecipient, personalAgent, rejectRecipient)
	if followUp.Code != http.StatusCreated {
		t.Fatalf("new owner create follow-up transfer = %d, want 201: %s", followUp.Code, followUp.Body.String())
	}
	var followPayload map[string]any
	if err := json.Unmarshal(followUp.Body.Bytes(), &followPayload); err != nil {
		t.Fatalf("decode follow-up transfer: %v", err)
	}
	followID, _ := followPayload["id"].(string)
	if followID == "" {
		t.Fatalf("follow-up transfer missing id: %v", followPayload)
	}
	if rec := decideTransfer(rejectRecipient, personalAgent, followID, false); rec.Code != http.StatusOK {
		t.Fatalf("reject follow-up transfer = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if lifecycleOf(personalAgent) != "active" {
		t.Fatalf("personal agent lifecycle after follow-up reject = %q, want active", lifecycleOf(personalAgent))
	}
}
