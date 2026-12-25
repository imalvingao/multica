package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	composio "github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func tenantScopedRequest(method, path, userID, workspaceID, tenantID string, body any) *http.Request {
	req := newRequest(method, path, body)
	req.Header.Set("X-User-ID", userID)
	if workspaceID == "" {
		req.Header.Del("X-Workspace-ID")
	} else {
		req.Header.Set("X-Workspace-ID", workspaceID)
	}
	if tenantID == "" {
		req.Header.Del("X-Tenant-ID")
	} else {
		req.Header.Set("X-Tenant-ID", tenantID)
	}
	return req
}

func withTenantMemberContext(t *testing.T, req *http.Request, workspaceID, userID string) *http.Request {
	t.Helper()
	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      util.MustParseUUID(userID),
		WorkspaceID: util.MustParseUUID(workspaceID),
	})
	if err != nil {
		t.Fatalf("load member row: %v", err)
	}
	return req.WithContext(middleware.SetMemberContext(req.Context(), workspaceID, member))
}

func insertTenantScopedTask(t *testing.T, agentID, runtimeID string, tenantID, userID, status string) string {
	t.Helper()
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue
			(agent_id, runtime_id, status, initiator_user_id, originator_user_id, accountable_user_id,
			 tenant_id, execution_scope, execution_namespace, fire_at, dispatched_at, started_at, created_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $4::uuid, $4::uuid,
			$5::uuid, 'workspace', '', CASE WHEN $3 = 'deferred' THEN now() - interval '1 minute' ELSE NULL END,
			CASE WHEN $3 IN ('dispatched','running') THEN now() ELSE NULL END,
			CASE WHEN $3 = 'running' THEN now() ELSE NULL END, now())
		RETURNING id::text
	`, agentID, runtimeID, status, userID, tenantID).Scan(&id)
	if err != nil {
		t.Fatalf("insert task (%s): %v", status, err)
	}
	return id
}

func cleanupTenantFixtureRows(t *testing.T, agentIDs, workspaceIDs []string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		if len(agentIDs) > 0 {
			_, _ = testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN (SELECT id FROM chat_session WHERE agent_id = ANY($1::uuid[]))`, agentIDs)
			_, _ = testPool.Exec(ctx, `DELETE FROM chat_session WHERE agent_id = ANY($1::uuid[])`, agentIDs)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE agent_id = ANY($1::uuid[])`, agentIDs)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_invocation_target WHERE agent_id = ANY($1::uuid[])`, agentIDs)
		}
	})
}

// Agent creation persists all four scopes, rejects an out-of-scope personal
// target or missing tenant context, and a personal scope change can be
// approved by the tenant admin without allowing self-approval.
func TestAgentCreateScopesAndPersonalScopeChange(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("rect-admin")
	memberB, _ := f.user("rect-member-b")
	memberC, _ := f.user("rect-member-c")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberC, "member", "active")
	ws := f.workspace("Rectification workspace")
	f.member(ws, adminID, "owner")
	f.member(ws, memberB, "member")
	f.member(ws, memberC, "member")
	project := f.project(ws, "Rectification project", "members", false)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid), ($1::uuid, $2::uuid, $4::uuid, $4::uuid)
	`, ws, project, memberB, adminID); err != nil {
		t.Fatalf("add project members: %v", err)
	}
	rt := dbfx.Runtime(t, "rectification create runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	create := func(name string, body map[string]any, tenantHeader string) *httptest.ResponseRecorder {
		req := tenantScopedRequest(http.MethodPost, "/api/agents", memberB, ws, tenantHeader, body)
		w := httptest.NewRecorder()
		testHandler.CreateAgent(w, req)
		return w
	}
	type row struct {
		TenantID, ScopeType, ScopeID, ManagerID, CreatedBy string
	}
	read := func(id string) row {
		var r row
		if err := testPool.QueryRow(context.Background(), `
			SELECT tenant_id::text, scope_type, scope_id::text, manager_user_id::text, created_by::text
			FROM agent WHERE id=$1::uuid
		`, id).Scan(&r.TenantID, &r.ScopeType, &r.ScopeID, &r.ManagerID, &r.CreatedBy); err != nil {
			t.Fatalf("read agent %s: %v", id, err)
		}
		return r
	}

	// Default remains workspace/current workspace.
	w := create("default-scope", map[string]any{"name": "rect-default", "runtime_id": rt}, f.tenantID)
	if w.Code != http.StatusCreated {
		t.Fatalf("default scope create: %d %s", w.Code, w.Body.String())
	}
	var defaultResp AgentResponse
	_ = json.Unmarshal(w.Body.Bytes(), &defaultResp)
	if r := read(defaultResp.ID); r.ScopeType != "workspace" || r.ScopeID != ws || r.TenantID != f.tenantID || r.ManagerID != memberB || r.CreatedBy != memberB {
		t.Fatalf("default agent row = %+v", r)
	}

	cases := []struct {
		name, scopeType, scopeID, wantStatus string
	}{
		{"personal", "personal", memberB, "personal"},
		{"tenant", "tenant", f.tenantID, "tenant"},
		{"project", "project", project, "project"},
	}
	for _, tc := range cases {
		w := create("rect-"+tc.name, map[string]any{
			"name": "rect-" + tc.name, "runtime_id": rt, "scope_type": tc.scopeType, "scope_id": tc.scopeID,
		}, f.tenantID)
		if w.Code != http.StatusCreated {
			t.Fatalf("%s scope create: %d %s", tc.name, w.Code, w.Body.String())
		}
		var resp AgentResponse
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		r := read(resp.ID)
		if r.ScopeType != tc.wantStatus || r.ScopeID != tc.scopeID || r.TenantID != f.tenantID || r.ManagerID != memberB || r.CreatedBy != memberB {
			t.Fatalf("%s agent row = %+v", tc.name, r)
		}
	}

	// Personal scope targeting another user is rejected (422).
	w = create("personal-other", map[string]any{
		"name": "rect-personal-other", "runtime_id": rt, "scope_type": "personal", "scope_id": memberC,
	}, f.tenantID)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("personal other user: status %d, want 422: %s", w.Code, w.Body.String())
	}
	// Personal scope without tenant context is rejected (422).
	w = create("personal-no-tenant", map[string]any{
		"name": "rect-personal-no-tenant", "runtime_id": rt, "scope_type": "personal", "scope_id": memberB,
	}, "")
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("personal without tenant header: status %d, want 422: %s", w.Code, w.Body.String())
	}

	// Personal scope change: requester cannot self-approve; tenant admin can.
	scReq := tenantScopedRequest(http.MethodPost, "/api/agents/"+defaultResp.ID+"/scope-change-requests", memberB, ws, f.tenantID, map[string]any{
		"to_scope_type": "personal", "to_scope_id": memberB, "reason": "personal-scope-change",
	})
	scReq = withURLParam(scReq, "id", defaultResp.ID)
	scW := httptest.NewRecorder()
	testHandler.CreateAgentScopeChangeRequest(scW, scReq)
	if scW.Code != http.StatusCreated {
		t.Fatalf("create personal scope change: %d %s", scW.Code, scW.Body.String())
	}
	var sc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(scW.Body.Bytes(), &sc); err != nil || sc.ID == "" {
		t.Fatalf("decode scope change: %v %s", err, scW.Body.String())
	}
	approve := func(userID string) *httptest.ResponseRecorder {
		req := withURLParams(tenantScopedRequest(http.MethodPost, "/api/agents/"+defaultResp.ID+"/scope-change-requests/"+sc.ID+"/approve", userID, ws, f.tenantID, map[string]any{}), "id", defaultResp.ID, "reqId", sc.ID)
		w := httptest.NewRecorder()
		testHandler.DecideAgentScopeChange(true)(w, req)
		return w
	}
	if w := approve(memberB); w.Code != http.StatusForbidden {
		t.Fatalf("self approval: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := approve(adminID); w.Code != http.StatusOK {
		t.Fatalf("admin approval of personal scope: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if r := read(defaultResp.ID); r.ScopeType != "personal" || r.ScopeID != memberB {
		t.Fatalf("agent after approved personal scope change = %+v", r)
	}
}

// Personal scope blocks reads/history/invocation by other members even with
// public_to workspace; paused/suspended/pending-transfer lifecycle blocks new
// sessions and sends with a stable 409 agent_paused code; resume restores.
func TestAgentLifecycleAndScopeInvocationGates(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("lifecycle-admin")
	memberB, _ := f.user("lifecycle-b")
	memberC, _ := f.user("lifecycle-c")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberC, "member", "active")
	ws := f.workspace("Lifecycle workspace")
	f.member(ws, adminID, "owner")
	f.member(ws, memberB, "member")
	f.member(ws, memberC, "member")
	rt := dbfx.Runtime(t, "lifecycle runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	// Personal agent bound to B, configured public_to workspace to prove scope wins.
	personalID := f.agent(ws, "personal-b", "personal", memberB, memberB, memberB, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, personalID, rt); err != nil {
		t.Fatalf("bind personal runtime: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1::uuid,'workspace',$2::uuid,$3::uuid)`, personalID, ws, memberB); err != nil {
		t.Fatalf("add personal workspace target: %v", err)
	}

	getReq := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+personalID, memberC, ws, f.tenantID, nil), "id", personalID)
	if w := testutil.Call(t, testHandler.GetAgent, getReq); w.Code != http.StatusForbidden {
		t.Fatalf("C GET personal agent: status %d, want 403: %s", w.Code, w.Body.String())
	}
	tasksReq := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+personalID+"/tasks", memberC, ws, f.tenantID, nil), "id", personalID)
	if w := testutil.Call(t, testHandler.ListAgentTasks, tasksReq); w.Code != http.StatusForbidden {
		t.Fatalf("C GET personal agent tasks: status %d, want 403: %s", w.Code, w.Body.String())
	}
	createChat := func(userID, agentID string) *httptest.ResponseRecorder {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodPost, "/api/chat/sessions", userID, ws, f.tenantID, map[string]any{"agent_id": agentID}), ws, userID)
		w := httptest.NewRecorder()
		testHandler.CreateChatSession(w, req)
		return w
	}
	if w := createChat(memberC, personalID); w.Code != http.StatusForbidden {
		t.Fatalf("C create chat on personal agent: status %d, want 403: %s", w.Code, w.Body.String())
	}
	// The list surface hides personal agents from other members too.
	listReq := withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/agents", memberC, ws, f.tenantID, nil), ws, memberC)
	listW := httptest.NewRecorder()
	testHandler.ListAgents(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("list agents as C: %d %s", listW.Code, listW.Body.String())
	}
	var listResp []AgentResponse
	_ = json.Unmarshal(listW.Body.Bytes(), &listResp)
	for _, a := range listResp {
		if a.ID == personalID {
			t.Fatal("ListAgents leaked B's personal agent to member C")
		}
	}
	// Owner B retains read access to their suspended personal agent.
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET lifecycle_status='suspended', pause_reason='member_removed' WHERE id=$1::uuid`, personalID); err != nil {
		t.Fatalf("suspend personal: %v", err)
	}
	ownerGet := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+personalID, memberB, ws, f.tenantID, nil), "id", personalID)
	if w := testutil.Call(t, testHandler.GetAgent, ownerGet); w.Code != http.StatusOK {
		t.Fatalf("owner GET suspended personal agent: status %d, want 200: %s", w.Code, w.Body.String())
	}

	// Shared agent owned by B, public_to workspace.
	sharedID := f.agent(ws, "shared-b", "workspace", ws, memberB, memberB, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, sharedID, rt); err != nil {
		t.Fatalf("bind shared runtime: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1::uuid,'workspace',$2::uuid,$3::uuid)`, sharedID, ws, memberB); err != nil {
		t.Fatalf("add shared workspace target: %v", err)
	}
	active := createChat(memberC, sharedID)
	if active.Code != http.StatusCreated {
		t.Fatalf("C create chat on active shared agent: %d %s", active.Code, active.Body.String())
	}
	var session ChatSessionResponse
	_ = json.Unmarshal(active.Body.Bytes(), &session)

	for _, tc := range []struct {
		status, reason string
	}{
		{"suspended", "qa_pause"},
		{"paused_pending_transfer", "manager_left"},
	} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET lifecycle_status=$2, pause_reason=$3 WHERE id=$1::uuid`, sharedID, tc.status, tc.reason); err != nil {
			t.Fatalf("set lifecycle %s: %v", tc.status, err)
		}
		createW := createChat(memberC, sharedID)
		if createW.Code != http.StatusConflict {
			t.Fatalf("create chat on %s agent: status %d, want 409: %s", tc.status, createW.Code, createW.Body.String())
		}
		var errBody struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(createW.Body.Bytes(), &errBody)
		if errBody.Code != "agent_paused" {
			t.Fatalf("create chat on %s agent code = %q, want agent_paused", tc.status, errBody.Code)
		}
		// Existing session can no longer enqueue new work either.
		sendReq := withTenantMemberContext(t, withURLParam(tenantScopedRequest(http.MethodPost, "/api/chat/sessions/"+session.ID+"/messages", memberC, ws, f.tenantID, map[string]any{"content": "should be blocked"}), "sessionId", session.ID), ws, memberC)
		sendW := httptest.NewRecorder()
		testHandler.SendChatMessage(sendW, sendReq)
		if sendW.Code != http.StatusConflict {
			t.Fatalf("send on %s agent: status %d, want 409: %s", tc.status, sendW.Code, sendW.Body.String())
		}
	}
	var taskCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE agent_id=$1::uuid`, sharedID).Scan(&taskCount); err != nil {
		t.Fatalf("count shared tasks: %v", err)
	}
	if taskCount != 0 {
		t.Fatalf("paused shared agent created %d task(s), want 0", taskCount)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET lifecycle_status='active', pause_reason=NULL WHERE id=$1::uuid`, sharedID); err != nil {
		t.Fatalf("resume shared agent: %v", err)
	}
	if w := createChat(memberC, sharedID); w.Code != http.StatusCreated {
		t.Fatalf("create chat after resume: status %d, want 201: %s", w.Code, w.Body.String())
	}
}

// Member removal and tenant suspension converge deferred/waiting tasks and
// record an auditable stop reason; claim-time fallback for a departed starter
// records the same reason.
func TestOffboardingAndTenantSuspendConvergeDeferredTasks(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("conv-admin")
	memberB, _ := f.user("conv-member-b")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	ws := f.workspace("Convergence workspace")
	f.member(ws, adminID, "owner")
	f.member(ws, memberB, "member")
	rt := dbfx.Runtime(t, "convergence runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws, "convergence agent", "workspace", ws, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	statuses := []string{"queued", "dispatched", "running", "waiting_local_directory", "deferred"}
	taskIDs := map[string]string{}
	for _, status := range statuses {
		taskIDs[status] = insertTenantScopedTask(t, agentID, rt, f.tenantID, memberB, status)
	}
	removeReq := tenantScopedRequest(http.MethodDelete, "/api/tenants/"+f.tenantID+"/members/"+memberB, adminID, "", "", nil)
	removeReq = withURLParams(removeReq, "tid", f.tenantID, "userId", memberB)
	if w := testutil.Call(t, testHandler.RemoveTenantMember, removeReq); w.Code != http.StatusOK {
		t.Fatalf("remove member: %d %s", w.Code, w.Body.String())
	}
	for _, status := range statuses {
		var gotStatus, stoppedReason string
		var failureReason, errText *string
		var completed pgtype.Timestamptz
		if err := testPool.QueryRow(context.Background(), `
			SELECT status, COALESCE(stopped_reason,''), failure_reason, error, completed_at
			FROM agent_task_queue WHERE id=$1::uuid
		`, taskIDs[status]).Scan(&gotStatus, &stoppedReason, &failureReason, &errText, &completed); err != nil {
			t.Fatalf("read %s task: %v", status, err)
		}
		if stoppedReason != "member_removed" {
			t.Fatalf("%s task stopped_reason = %q, want member_removed", status, stoppedReason)
		}
		if status == "running" {
			if gotStatus != "running" {
				t.Fatalf("running task status = %q, want running", gotStatus)
			}
			continue
		}
		if gotStatus != "cancelled" || !completed.Valid || failureReason == nil || *failureReason != "member_removed" || errText == nil || *errText == "" {
			t.Fatalf("%s task not fully settled: status=%q completed=%v failure=%v error=%v", status, gotStatus, completed.Valid, failureReason, errText)
		}
	}

	// Retire the previous running task so the suspension count covers only the
	// fresh task set below.
	if _, err := testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status='cancelled', completed_at=now() WHERE id=$1::uuid`, taskIDs["running"]); err != nil {
		t.Fatalf("retire prior running task: %v", err)
	}
	// Tenant suspension on a fresh member/task set.
	memberC, _ := f.user("conv-member-c")
	f.tenantMembership(memberC, "member", "active")
	f.member(ws, memberC, "member")
	f.platformAdmin(adminID)
	suspendIDs := map[string]string{}
	for _, status := range []string{"queued", "dispatched", "running", "deferred"} {
		suspendIDs[status] = insertTenantScopedTask(t, agentID, rt, f.tenantID, memberC, status)
	}
	suspendReq := tenantScopedRequest(http.MethodPost, "/api/platform/tenants/"+f.tenantID+"/suspend", adminID, "", "", map[string]any{"reason": "qa suspend"})
	suspendReq = withURLParam(suspendReq, "id", f.tenantID)
	suspendW := httptest.NewRecorder()
	testHandler.PlatformSuspendTenant(suspendW, suspendReq)
	if suspendW.Code != http.StatusOK {
		t.Fatalf("suspend tenant: %d %s", suspendW.Code, suspendW.Body.String())
	}
	var suspendResp struct {
		StoppedTasks int `json:"stopped_tasks"`
	}
	_ = json.Unmarshal(suspendW.Body.Bytes(), &suspendResp)
	// queued, dispatched and deferred are cancelled; running is marked. All 4 count.
	if suspendResp.StoppedTasks != 4 {
		t.Fatalf("stopped_tasks = %d, want 4: %s", suspendResp.StoppedTasks, suspendW.Body.String())
	}
	for _, status := range []string{"queued", "dispatched", "deferred"} {
		var gotStatus, stoppedReason string
		var completed pgtype.Timestamptz
		var failureReason *string
		if err := testPool.QueryRow(context.Background(), `
			SELECT status, COALESCE(stopped_reason,''), failure_reason, completed_at
			FROM agent_task_queue WHERE id=$1::uuid
		`, suspendIDs[status]).Scan(&gotStatus, &stoppedReason, &failureReason, &completed); err != nil {
			t.Fatalf("read suspended %s task: %v", status, err)
		}
		if gotStatus != "cancelled" || stoppedReason != "tenant_suspended" || !completed.Valid || failureReason == nil || *failureReason != "tenant_suspended" {
			t.Fatalf("suspended %s task = status %q reason %q failure %v completed %v", status, gotStatus, stoppedReason, failureReason, completed.Valid)
		}
	}
	var runningReason string
	if err := testPool.QueryRow(context.Background(), `SELECT COALESCE(stopped_reason,'') FROM agent_task_queue WHERE id=$1::uuid`, suspendIDs["running"]).Scan(&runningReason); err != nil || runningReason != "tenant_suspended" {
		t.Fatalf("suspended running stopped_reason = %q err=%v", runningReason, err)
	}
}

func TestClaimTaskByRuntime_DepartedStarterRecordsStopReason(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	departedID := departedUser(t, "Rectification departed starter")
	runtimeID := createClaimReclaimRuntime(t, ctx, "Rectification departed runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Rectification departed agent")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID,
		"initiator_user_id": departedID, "originator_user_id": departedID, "accountable_user_id": departedID,
	})
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)

	var status, stoppedReason string
	var failureReason, errText *string
	var completed pgtype.Timestamptz
	if err := testPool.QueryRow(ctx, `
		SELECT status, COALESCE(stopped_reason,''), failure_reason, error, completed_at
		FROM agent_task_queue WHERE id=$1::uuid
	`, taskID).Scan(&status, &stoppedReason, &failureReason, &errText, &completed); err != nil {
		t.Fatalf("read cancelled task: %v", err)
	}
	if status != "cancelled" || stoppedReason != "member_removed" || !completed.Valid ||
		failureReason == nil || *failureReason != "member_removed" || errText == nil || *errText == "" {
		t.Fatalf("fallback cancellation = status %q stopped %q failure %v error %v completed %v",
			status, stoppedReason, failureReason, errText, completed.Valid)
	}
}

func TestClaimTaskByRuntime_InactiveAgentNotDeliveredAndRecorded(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "Rectification inactive runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Rectification inactive agent")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET lifecycle_status='paused_pending_transfer', pause_reason='manager_left' WHERE id=$1::uuid`, agentID); err != nil {
		t.Fatalf("pause agent: %v", err)
	}
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID,
		"initiator_user_id": testUserID, "originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	testutil.Call(t, testHandler.ClaimTaskByRuntime, req).Want(http.StatusOK)

	var status, stoppedReason string
	if err := testPool.QueryRow(ctx, `
		SELECT status, COALESCE(stopped_reason,'') FROM agent_task_queue WHERE id=$1::uuid
	`, taskID).Scan(&status, &stoppedReason); err != nil {
		t.Fatalf("read inactive task: %v", err)
	}
	if status != "cancelled" || stoppedReason != "agent_paused" {
		t.Fatalf("inactive claim task = status %q stopped %q, want cancelled/agent_paused", status, stoppedReason)
	}
}

func TestMemberAllowedToViewAgent_PersonalScopeOnlyBoundUser(t *testing.T) {
	ownerID := "11111111-1111-1111-1111-111111111111"
	otherID := "22222222-2222-2222-2222-222222222222"
	agent := db.Agent{
		OwnerID:        util.MustParseUUID(ownerID),
		ScopeType:      "personal",
		ScopeID:        util.MustParseUUID(ownerID),
		PermissionMode: "public_to",
	}
	if !memberAllowedToViewAgent(agent, []db.AgentInvocationTarget{{TargetType: "workspace"}}, ownerID, "member") {
		t.Fatal("owner must see own personal agent")
	}
	if memberAllowedToViewAgent(agent, []db.AgentInvocationTarget{{TargetType: "workspace"}}, otherID, "member") {
		t.Fatal("other member must not see a personal agent even when public_to workspace")
	}
	if memberAllowedToViewAgent(agent, []db.AgentInvocationTarget{{TargetType: "workspace"}}, otherID, "owner") {
		t.Fatal("workspace admin must not see another user's personal agent")
	}
}

func TestProjectAndTenantScopeAuthorization(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("scope-auth-admin")
	memberB, _ := f.user("scope-auth-b")
	memberD, _ := f.user("scope-auth-d")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberD, "member", "active")
	ws := f.workspace("Scope auth workspace")
	f.member(ws, adminID, "owner")
	f.member(ws, memberB, "member")
	f.member(ws, memberD, "member")
	project := f.project(ws, "Scope auth project", "members", false)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, ws, project, memberB, adminID); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	f.platformAdmin(adminID)
	rt := dbfx.Runtime(t, "scope auth runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	projectAgent := f.agent(ws, "project-agent", "project", project, memberB, memberB, "active")
	tenantAgent := f.agent(ws, "tenant-agent", "tenant", f.tenantID, memberB, memberB, "active")
	for _, id := range []string{projectAgent, tenantAgent} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1::uuid,'workspace',$2::uuid,$3::uuid)`, id, ws, memberB); err != nil {
			t.Fatalf("add target: %v", err)
		}
	}
	get := func(userID, agentID string) int {
		req := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+agentID, userID, ws, f.tenantID, nil), "id", agentID)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}
	createChat := func(userID, agentID string) int {
		req := withTenantMemberContext(t, tenantScopedRequest(http.MethodPost, "/api/chat/sessions", userID, ws, f.tenantID, map[string]any{"agent_id": agentID}), ws, userID)
		w := httptest.NewRecorder()
		testHandler.CreateChatSession(w, req)
		return w.Code
	}

	// Project scope: D is a workspace/tenant member but not a project member.
	if got := get(memberD, projectAgent); got != http.StatusForbidden {
		t.Fatalf("D GET project agent: status %d, want 403", got)
	}
	if got := createChat(memberD, projectAgent); got != http.StatusForbidden {
		t.Fatalf("D chat on project agent: status %d, want 403", got)
	}
	if got := get(memberB, projectAgent); got != http.StatusOK {
		t.Fatalf("B GET project agent: status %d, want 200", got)
	}
	if got := createChat(memberB, projectAgent); got != http.StatusCreated {
		t.Fatalf("B chat on project agent: status %d, want 201", got)
	}
	// Once D is a project member, access is granted.
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
	`, ws, project, memberD, adminID); err != nil {
		t.Fatalf("add D to project: %v", err)
	}
	if got := get(memberD, projectAgent); got != http.StatusOK {
		t.Fatalf("D GET project agent after joining: status %d, want 200", got)
	}
	if got := createChat(memberD, projectAgent); got != http.StatusCreated {
		t.Fatalf("D chat on project agent after joining: status %d, want 201", got)
	}

	// Tenant scope: active tenant membership is required.
	if got := get(memberD, tenantAgent); got != http.StatusOK {
		t.Fatalf("D GET tenant agent: status %d, want 200", got)
	}
	if got := createChat(memberD, tenantAgent); got != http.StatusCreated {
		t.Fatalf("D chat on tenant agent: status %d, want 201", got)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, f.tenantID, memberD); err != nil {
		t.Fatalf("revoke D tenant membership: %v", err)
	}
	if got := get(memberD, tenantAgent); got != http.StatusForbidden {
		t.Fatalf("removed D GET tenant agent: status %d, want 403", got)
	}
	if got := createChat(memberD, tenantAgent); got != http.StatusForbidden {
		t.Fatalf("removed D chat on tenant agent: status %d, want 403", got)
	}
}

// Agent task-token reads are judged as the live task's effective human rather
// than bypassing scope. A workspace member's running agent token cannot see
// another user's personal agent through the detail, history, list, or task
// transcript endpoints, while valid A2A reads of self and other shared
// public_to agents continue to pass.
func TestAgentTokenReadsUseEffectiveUserScope(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("token-read-admin")
	memberB, _ := f.user("token-read-b")
	memberC, _ := f.user("token-read-c")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberC, "member", "active")
	ws := f.workspace("Token read workspace")
	f.member(ws, adminID, "owner")
	f.member(ws, memberB, "member")
	f.member(ws, memberC, "member")
	rt := dbfx.Runtime(t, "token read runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	sharedID := f.agent(ws, "token-shared", "workspace", ws, adminID, adminID, "active")
	sharedOtherID := f.agent(ws, "token-shared-other", "workspace", ws, adminID, adminID, "active")
	personalID := f.agent(ws, "token-personal-c", "personal", memberC, memberC, memberC, "active")
	for _, id := range []string{sharedID, sharedOtherID, personalID} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by) VALUES ($1::uuid,'workspace',$2::uuid,$3::uuid)`, id, ws, adminID); err != nil {
			t.Fatalf("add agent target: %v", err)
		}
	}

	// B is the runtime owner and originator of a running task on shared agent S.
	taskID := insertTenantScopedTask(t, sharedID, rt, f.tenantID, memberB, "running")
	personalTaskID := insertTenantScopedTask(t, personalID, rt, f.tenantID, memberC, "running")

	tokenReq := func(method, path string) *http.Request {
		req := tenantScopedRequest(method, path, memberB, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", sharedID)
		req.Header.Set("X-Task-ID", taskID)
		return withTenantMemberContext(t, req, ws, memberB)
	}
	getAgent := func(req *http.Request, agentID string) *httptest.ResponseRecorder {
		req = withURLParam(req, "id", agentID)
		w := httptest.NewRecorder()
		testHandler.GetAgent(w, req)
		return w
	}
	listTasks := func(req *http.Request, agentID string) *httptest.ResponseRecorder {
		req = withURLParam(req, "id", agentID)
		w := httptest.NewRecorder()
		testHandler.ListAgentTasks(w, req)
		return w
	}
	listAgents := func(req *http.Request) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		testHandler.ListAgents(w, req)
		return w
	}
	humanGet := func(userID, agentID string) int {
		req := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+agentID, userID, ws, f.tenantID, nil), "id", agentID)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}

	// B's task token must not read C's personal agent detail or task history.
	if w := getAgent(tokenReq(http.MethodGet, "/api/agents/"+personalID), personalID); w.Code != http.StatusForbidden {
		t.Fatalf("B task token GET personal agent: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := listTasks(tokenReq(http.MethodGet, "/api/agents/"+personalID+"/tasks"), personalID); w.Code != http.StatusForbidden {
		t.Fatalf("B task token GET personal agent tasks: status %d, want 403: %s", w.Code, w.Body.String())
	}
	listW := listAgents(tokenReq(http.MethodGet, "/api/agents"))
	if listW.Code != http.StatusOK {
		t.Fatalf("B task token ListAgents: status %d, want 200: %s", listW.Code, listW.Body.String())
	}
	var listed []AgentResponse
	if err := json.Unmarshal(listW.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode B task token agent list: %v", err)
	}
	seen := map[string]bool{}
	for _, a := range listed {
		seen[a.ID] = true
	}
	if seen[personalID] {
		t.Fatal("B task token ListAgents leaked C's personal agent")
	}
	if !seen[sharedID] || !seen[sharedOtherID] {
		t.Fatalf("B task token ListAgents omitted shared agents: seen=%v", seen)
	}
	// Human B and workspace owner/admin A still cannot read C's personal agent.
	if got := humanGet(memberB, personalID); got != http.StatusForbidden {
		t.Fatalf("human B GET personal agent: status %d, want 403", got)
	}
	if got := humanGet(adminID, personalID); got != http.StatusForbidden {
		t.Fatalf("workspace admin A GET personal agent: status %d, want 403", got)
	}

	// A personal agent's run transcript is also hidden from B's task token.
	taskMsgReq := withURLParam(tokenReq(http.MethodGet, "/api/tasks/"+personalTaskID+"/messages"), "taskId", personalTaskID)
	taskMsgW := httptest.NewRecorder()
	testHandler.ListTaskMessagesByUser(taskMsgW, taskMsgReq)
	if taskMsgW.Code != http.StatusNotFound {
		t.Fatalf("B task token GET personal agent task messages: status %d, want 404: %s", taskMsgW.Code, taskMsgW.Body.String())
	}

	// Attachments tied to a personal agent's task follow the same scope, while
	// the task token's own shared-agent attachment stays readable.
	insertAttachment := func(taskID, uploaderID, filename string) string {
		var id string
		err := testPool.QueryRow(context.Background(), `
			INSERT INTO attachment
				(workspace_id, task_id, uploader_type, uploader_id, filename, url, content_type, size_bytes, tenant_id)
			VALUES ($1::uuid, $2::uuid, 'member', $3::uuid, $4, $5, 'text/plain', 12, $6::uuid)
			RETURNING id::text
		`, ws, taskID, uploaderID, filename, "https://example.test/"+filename, f.tenantID).Scan(&id)
		if err != nil {
			t.Fatalf("insert %s attachment: %v", filename, err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM attachment WHERE id = $1::uuid`, id)
		})
		return id
	}
	personalAttID := insertAttachment(personalTaskID, memberC, "personal-task.txt")
	sharedAttID := insertAttachment(taskID, memberB, "shared-task.txt")
	getAtt := func(req *http.Request, attachmentID string) *httptest.ResponseRecorder {
		req = withURLParam(req, "id", attachmentID)
		w := httptest.NewRecorder()
		testHandler.GetAttachmentByID(w, req)
		return w
	}
	if w := getAtt(tokenReq(http.MethodGet, "/api/attachments/"+personalAttID), personalAttID); w.Code != http.StatusNotFound {
		t.Fatalf("B task token GET personal agent task attachment: status %d, want 404: %s", w.Code, w.Body.String())
	}
	if w := getAtt(tokenReq(http.MethodGet, "/api/attachments/"+sharedAttID), sharedAttID); w.Code != http.StatusOK {
		t.Fatalf("B task token GET shared agent task attachment: status %d, want 200: %s", w.Code, w.Body.String())
	}

	// Valid A2A reads of self and another authorized shared public_to agent pass.
	if w := getAgent(tokenReq(http.MethodGet, "/api/agents/"+sharedID), sharedID); w.Code != http.StatusOK {
		t.Fatalf("B task token GET self shared agent: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := getAgent(tokenReq(http.MethodGet, "/api/agents/"+sharedOtherID), sharedOtherID); w.Code != http.StatusOK {
		t.Fatalf("B task token GET shared public_to agent: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if w := listTasks(tokenReq(http.MethodGet, "/api/agents/"+sharedID+"/tasks"), sharedID); w.Code != http.StatusOK {
		t.Fatalf("B task token GET self task history: status %d, want 200: %s", w.Code, w.Body.String())
	}

	// Missing task context fails closed instead of falling back to an agent bypass.
	noTask := tokenReq(http.MethodGet, "/api/agents/"+sharedID)
	noTask.Header.Del("X-Task-ID")
	if w := getAgent(noTask, sharedID); w.Code != http.StatusForbidden {
		t.Fatalf("agent actor without task context GET agent: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := listAgents(noTask); w.Code != http.StatusForbidden {
		t.Fatalf("agent actor without task context ListAgents: status %d, want 403: %s", w.Code, w.Body.String())
	}
}

// A task token is judged as the intersection of every run principal. An admin
// originator and admin runtime owner cannot lend their role to a member agent
// owner: the effective role is member, so another member's private workspace
// agent stays hidden from the detail and list endpoints.
func TestAgentTokenReadIntersectsRunPrincipals(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerA, _ := f.user("intersect-owner-a")
	adminB, _ := f.user("intersect-admin-b")
	memberC, _ := f.user("intersect-member-c")
	memberD, _ := f.user("intersect-member-d")
	f.tenantMembership(ownerA, "admin", "active")
	f.tenantMembership(adminB, "admin", "active")
	f.tenantMembership(memberC, "member", "active")
	f.tenantMembership(memberD, "member", "active")
	ws := f.workspace("Intersection workspace")
	f.member(ws, ownerA, "owner")
	f.member(ws, adminB, "admin")
	f.member(ws, memberC, "member")
	f.member(ws, memberD, "member")
	rt := dbfx.Runtime(t, "intersection runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": ownerA, "visibility": "public", "tenant_id": f.tenantID,
	})

	runningID := f.agent(ws, "intersection-running", "workspace", ws, memberC, memberC, "active")
	targetID := f.agent(ws, "intersection-private", "workspace", ws, memberD, memberD, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, runningID, rt); err != nil {
		t.Fatalf("bind running runtime: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET permission_mode='private' WHERE id=$1::uuid`, targetID); err != nil {
		t.Fatalf("make target private: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
	`, runningID, ws, memberC); err != nil {
		t.Fatalf("add running target: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	// Originator adminB, agent owner memberC, runtime owner ownerA. The task
	// row alone carries originator/accountable; middleware supplies runtime
	// owner and agent owner through TaskRun.
	taskID := insertTenantScopedTask(t, runningID, rt, f.tenantID, adminB, "running")
	run := middleware.NewTaskRun(util.MustParseUUID(ownerA), util.MustParseUUID(memberC), util.MustParseUUID(adminB), util.MustParseUUID(adminB))
	tokenReq := func(method, path string) *http.Request {
		req := tenantScopedRequest(method, path, ownerA, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", runningID)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, ownerA)
		return req.WithContext(middleware.WithTaskRun(req.Context(), run))
	}
	getAgent := func(req *http.Request, agentID string) *httptest.ResponseRecorder {
		req = withURLParam(req, "id", agentID)
		w := httptest.NewRecorder()
		testHandler.GetAgent(w, req)
		return w
	}

	if w := getAgent(tokenReq(http.MethodGet, "/api/agents/"+targetID), targetID); w.Code != http.StatusForbidden {
		t.Fatalf("capped member token GET private workspace agent: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if w := getAgent(tokenReq(http.MethodGet, "/api/agents/"+runningID), runningID); w.Code != http.StatusOK {
		t.Fatalf("token GET own running agent: status %d, want 200: %s", w.Code, w.Body.String())
	}
	listW := httptest.NewRecorder()
	testHandler.ListAgents(listW, tokenReq(http.MethodGet, "/api/agents"))
	if listW.Code != http.StatusOK {
		t.Fatalf("token ListAgents: status %d, want 200: %s", listW.Code, listW.Body.String())
	}
	var listed []AgentResponse
	if err := json.Unmarshal(listW.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode token agent list: %v", err)
	}
	seen := map[string]bool{}
	for _, a := range listed {
		seen[a.ID] = true
	}
	if seen[targetID] {
		t.Fatal("capped member token ListAgents leaked another member's private workspace agent")
	}
	if !seen[runningID] {
		t.Fatal("token ListAgents omitted its own running agent")
	}

	// The workspace owner acting as a human still sees workspace-scope private
	// agents, proving the token denial is the principal cap rather than scope.
	humanReq := withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+targetID, ownerA, ws, f.tenantID, nil), "id", targetID)
	if w := testutil.Call(t, testHandler.GetAgent, humanReq); w.Code != http.StatusOK {
		t.Fatalf("human owner GET private workspace agent: status %d, want 200: %s", w.Code, w.Body.String())
	}
}

// A run without a human originator is capped at member and judged as its
// accountable user. Its admin runtime owner/agent owner cannot lend admin
// visibility or project membership to the accountable member.
func TestAgentTokenNoOriginatorUsesAccountableRole(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerA, _ := f.user("accountable-owner-a")
	memberC, _ := f.user("accountable-member-c")
	memberD, _ := f.user("accountable-member-d")
	f.tenantMembership(ownerA, "admin", "active")
	f.tenantMembership(memberC, "member", "active")
	f.tenantMembership(memberD, "member", "active")
	ws := f.workspace("Accountable workspace")
	f.member(ws, ownerA, "owner")
	f.member(ws, memberC, "member")
	f.member(ws, memberD, "member")
	rt := dbfx.Runtime(t, "accountable runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": ownerA, "visibility": "public", "tenant_id": f.tenantID,
	})
	project := f.project(ws, "Accountable project", "members", false)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $3::uuid)
	`, ws, project, ownerA); err != nil {
		t.Fatalf("add project member ownerA: %v", err)
	}

	// Both runtime owner and agent owner are admin/owner; only the accountable
	// user is a plain member.
	runningID := f.agent(ws, "accountable-running", "workspace", ws, ownerA, ownerA, "active")
	privateID := f.agent(ws, "accountable-private", "workspace", ws, memberD, memberD, "active")
	projectAgentID := f.agent(ws, "accountable-project", "project", project, memberD, memberD, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, runningID, rt); err != nil {
		t.Fatalf("bind running runtime: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET permission_mode='private' WHERE id=$1::uuid`, privateID); err != nil {
		t.Fatalf("make private target: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid), ($4::uuid, 'workspace', $2::uuid, $3::uuid)
	`, runningID, ws, ownerA, projectAgentID); err != nil {
		t.Fatalf("add workspace targets: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	taskID := insertTenantScopedTask(t, runningID, rt, f.tenantID, ownerA, "running")
	if _, err := testPool.Exec(context.Background(), `
		UPDATE agent_task_queue
		SET originator_user_id = NULL, accountable_user_id = $2::uuid
		WHERE id = $1::uuid
	`, taskID, memberC); err != nil {
		t.Fatalf("clear originator and set accountable user: %v", err)
	}
	run := middleware.NewTaskRun(util.MustParseUUID(ownerA), util.MustParseUUID(ownerA), pgtype.UUID{}, util.MustParseUUID(memberC))
	tokenReq := func() *http.Request {
		req := tenantScopedRequest(http.MethodGet, "/api/agents/"+privateID, ownerA, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", runningID)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, ownerA)
		return req.WithContext(middleware.WithTaskRun(req.Context(), run))
	}
	getAgent := func(agentID string) int {
		req := withURLParam(tokenReq(), "id", agentID)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}

	if got := getAgent(privateID); got != http.StatusForbidden {
		t.Fatalf("no-originator token GET private workspace agent: status %d, want 403", got)
	}
	if got := getAgent(projectAgentID); got != http.StatusForbidden {
		t.Fatalf("no-originator token GET project agent with non-member accountable: status %d, want 403", got)
	}
}

// Project-scope reads are allowed only when every run principal - runtime
// owner, agent owner and originator - is a member of the target project.
func TestAgentTokenProjectScopeRequiresAllPrincipals(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerA, _ := f.user("project-scope-owner-a")
	memberB, _ := f.user("project-scope-originator-b")
	memberC, _ := f.user("project-scope-agent-owner-c")
	memberD, _ := f.user("project-scope-target-owner-d")
	f.tenantMembership(ownerA, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberC, "member", "active")
	f.tenantMembership(memberD, "member", "active")
	ws := f.workspace("Project scope workspace")
	f.member(ws, ownerA, "owner")
	f.member(ws, memberB, "member")
	f.member(ws, memberC, "member")
	f.member(ws, memberD, "member")
	rt := dbfx.Runtime(t, "project scope runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": ownerA, "visibility": "public", "tenant_id": f.tenantID,
	})
	project := f.project(ws, "Project scope membership", "members", false)
	addProjectMember := func(userID string) {
		t.Helper()
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
			VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid)
			ON CONFLICT DO NOTHING
		`, ws, project, userID, ownerA); err != nil {
			t.Fatalf("add project member %s: %v", userID, err)
		}
	}
	removeProjectMember := func(userID string) {
		t.Helper()
		if _, err := testPool.Exec(context.Background(), `
			DELETE FROM project_member
			WHERE workspace_id = $1::uuid AND project_id = $2::uuid AND user_id = $3::uuid
		`, ws, project, userID); err != nil {
			t.Fatalf("remove project member %s: %v", userID, err)
		}
	}
	// Runtime owner and originator start as project members; the agent owner
	// deliberately is not one.
	addProjectMember(ownerA)
	addProjectMember(memberB)

	runningID := f.agent(ws, "project-scope-running", "workspace", ws, memberC, memberC, "active")
	targetID := f.agent(ws, "project-scope-target", "project", project, memberD, memberD, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, runningID, rt); err != nil {
		t.Fatalf("bind running runtime: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid), ($4::uuid, 'workspace', $2::uuid, $3::uuid)
	`, runningID, ws, memberC, targetID); err != nil {
		t.Fatalf("add workspace targets: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	taskID := insertTenantScopedTask(t, runningID, rt, f.tenantID, memberB, "running")
	run := middleware.NewTaskRun(util.MustParseUUID(ownerA), util.MustParseUUID(memberC), util.MustParseUUID(memberB), util.MustParseUUID(memberB))
	tokenReq := func() *http.Request {
		req := tenantScopedRequest(http.MethodGet, "/api/agents/"+targetID, ownerA, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", runningID)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, ownerA)
		return req.WithContext(middleware.WithTaskRun(req.Context(), run))
	}
	getTarget := func() int {
		req := withURLParam(tokenReq(), "id", targetID)
		return testutil.Call(t, testHandler.GetAgent, req).Code
	}

	if got := getTarget(); got != http.StatusForbidden {
		t.Fatalf("agent owner not in project: status %d, want 403", got)
	}
	addProjectMember(memberC)
	if got := getTarget(); got != http.StatusOK {
		t.Fatalf("all principals in project: status %d, want 200", got)
	}
	removeProjectMember(memberB)
	if got := getTarget(); got != http.StatusForbidden {
		t.Fatalf("originator not in project: status %d, want 403", got)
	}
	addProjectMember(memberB)
	removeProjectMember(ownerA)
	if got := getTarget(); got != http.StatusForbidden {
		t.Fatalf("runtime owner not in project: status %d, want 403", got)
	}
}

// Missing, terminal, mismatched, or cross-workspace task context must fail
// closed instead of degrading to the runtime owner's human identity.
func TestAgentTokenReadFailsClosedOnTaskContext(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	ownerA, _ := f.user("failclosed-owner-a")
	memberB, _ := f.user("failclosed-member-b")
	f.tenantMembership(ownerA, "admin", "active")
	f.tenantMembership(memberB, "member", "active")
	ws := f.workspace("Fail closed workspace")
	f.member(ws, ownerA, "owner")
	f.member(ws, memberB, "member")
	rt := dbfx.Runtime(t, "fail closed runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	runningOne := f.agent(ws, "failclosed-running-one", "workspace", ws, memberB, memberB, "active")
	runningTwo := f.agent(ws, "failclosed-running-two", "workspace", ws, memberB, memberB, "active")
	targetID := f.agent(ws, "failclosed-public-target", "workspace", ws, ownerA, ownerA, "active")
	otherWS := f.workspace("Fail closed other workspace")
	otherRT := dbfx.Runtime(t, "fail closed other runtime", testutil.Cols{
		"workspace_id": otherWS, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	otherAgent := f.agent(otherWS, "failclosed-other-agent", "workspace", otherWS, memberB, memberB, "active")
	for _, id := range []string{runningOne, runningTwo, targetID} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
			VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
		`, id, ws, memberB); err != nil {
			t.Fatalf("add workspace target: %v", err)
		}
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, otherAgent, otherRT); err != nil {
		t.Fatalf("bind other runtime: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	runningTask := insertTenantScopedTask(t, runningOne, rt, f.tenantID, memberB, "running")
	terminalTask := insertTenantScopedTask(t, runningOne, rt, f.tenantID, memberB, "completed")
	otherTask := insertTenantScopedTask(t, otherAgent, otherRT, f.tenantID, memberB, "running")
	run := middleware.NewTaskRun(util.MustParseUUID(memberB), util.MustParseUUID(memberB), util.MustParseUUID(memberB), util.MustParseUUID(memberB))
	tokenReq := func(agentID, taskID string) *http.Request {
		req := tenantScopedRequest(http.MethodGet, "/api/agents/"+targetID, memberB, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, memberB)
		return req.WithContext(middleware.WithTaskRun(req.Context(), run))
	}
	getTarget := func(req *http.Request) int {
		return testutil.Call(t, testHandler.GetAgent, withURLParam(req, "id", targetID)).Code
	}

	if got := getTarget(tokenReq(runningOne, runningTask)); got != http.StatusOK {
		t.Fatalf("valid running task token GET public target: status %d, want 200", got)
	}
	if got := getTarget(tokenReq(runningOne, terminalTask)); got != http.StatusForbidden {
		t.Fatalf("terminal task token GET target: status %d, want 403", got)
	}
	if got := getTarget(tokenReq(runningTwo, runningTask)); got != http.StatusForbidden {
		t.Fatalf("X-Agent-ID/X-Task-ID mismatch GET target: status %d, want 403", got)
	}
	if got := getTarget(tokenReq(otherAgent, otherTask)); got != http.StatusForbidden {
		t.Fatalf("agent/task outside current workspace GET target: status %d, want 403", got)
	}
}

// Agent subresource endpoints all inherit the personal-scope view gate.
func TestAgentTokenSubresourcesEnforcePersonalScope(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	memberB, _ := f.user("subresource-member-b")
	memberC, _ := f.user("subresource-member-c")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(memberC, "member", "active")
	ws := f.workspace("Subresource workspace")
	f.member(ws, memberB, "member")
	f.member(ws, memberC, "member")
	rt := dbfx.Runtime(t, "subresource runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberB, "visibility": "public", "tenant_id": f.tenantID,
	})
	runningID := f.agent(ws, "subresource-running", "workspace", ws, memberB, memberB, "active")
	personalID := f.agent(ws, "subresource-personal", "personal", memberC, memberC, memberC, "active")
	for _, id := range []string{runningID, personalID} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
			VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
		`, id, ws, memberC); err != nil {
			t.Fatalf("add workspace target: %v", err)
		}
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	taskID := insertTenantScopedTask(t, runningID, rt, f.tenantID, memberB, "running")
	run := middleware.NewTaskRun(util.MustParseUUID(memberB), util.MustParseUUID(memberB), util.MustParseUUID(memberB), util.MustParseUUID(memberB))
	appsH := newTenantConfiguredAppsHandler(t)
	tokenReq := func(path string) *http.Request {
		req := tenantScopedRequest(http.MethodGet, path, memberB, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", runningID)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, memberB)
		req = req.WithContext(middleware.WithTaskRun(req.Context(), run))
		return withURLParam(req, "id", personalID)
	}
	checks := []struct {
		name    string
		handler func(http.ResponseWriter, *http.Request)
		path    string
	}{
		{"ListAgentSkills", testHandler.ListAgentSkills, "/api/agents/" + personalID + "/skills"},
		{"ListLabelsForAgent", testHandler.ListLabelsForAgent, "/api/agents/" + personalID + "/labels"},
		{"ListAgentMcpServers", testHandler.ListAgentMcpServers, "/api/agents/" + personalID + "/mcp-servers"},
		{"ListAgentApps", appsH.ListAgentApps, "/api/agents/" + personalID + "/apps"},
	}
	for _, tc := range checks {
		w := httptest.NewRecorder()
		tc.handler(w, tokenReq(tc.path))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s personal agent: status %d, want 403: %s", tc.name, w.Code, w.Body.String())
		}
	}

	// Positive control: the bound user reaches the configured apps endpoint.
	ownerReq := tenantScopedRequest(http.MethodGet, "/api/agents/"+personalID+"/apps", memberC, ws, f.tenantID, nil)
	ownerReq = withURLParam(withTenantMemberContext(t, ownerReq, ws, memberC), "id", personalID)
	ownerW := httptest.NewRecorder()
	appsH.ListAgentApps(ownerW, ownerReq)
	if ownerW.Code != http.StatusOK {
		t.Fatalf("bound user ListAgentApps: status %d, want 200: %s", ownerW.Code, ownerW.Body.String())
	}
}

// A workspace admin's dashboard per-agent rollups fold personal agents outside
// their ownership scope instead of naming their real IDs.
func TestDashboardPersonalAgentFoldedForWorkspaceAdmin(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminA, _ := f.user("dashboard-admin-a")
	memberC, _ := f.user("dashboard-member-c")
	f.tenantMembership(adminA, "admin", "active")
	f.tenantMembership(memberC, "member", "active")
	ws := f.workspace("Dashboard visibility workspace")
	f.member(ws, adminA, "owner")
	f.member(ws, memberC, "member")
	rt := dbfx.Runtime(t, "dashboard visibility runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": adminA, "visibility": "public", "tenant_id": f.tenantID,
	})
	personalID := f.agent(ws, "dashboard-personal-c", "personal", memberC, memberC, memberC, "active")
	visibleID := f.agent(ws, "dashboard-workspace-visible", "workspace", ws, adminA, adminA, "active")
	for _, id := range []string{personalID, visibleID} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	model := "tenant-dashboard-" + ws
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM task_usage_hourly WHERE workspace_id=$1::uuid AND model=$2`, ws, model)
		_, _ = testPool.Exec(ctx, `DELETE FROM task_usage WHERE model=$1`, model)
	})
	started := time.Now().UTC().Add(-30 * time.Minute)
	seedRun := func(agentID, status, failureReason string, tokens int64, offset time.Duration) {
		t.Helper()
		taskID := insertTenantScopedTask(t, agentID, rt, f.tenantID, adminA, status)
		runStart := started.Add(offset)
		runEnd := runStart.Add(5 * time.Minute)
		if _, err := testPool.Exec(context.Background(), `
			UPDATE agent_task_queue
			SET status=$2, failure_reason=NULLIF($3, ''), started_at=$4, completed_at=$5
			WHERE id=$1::uuid
		`, taskID, status, failureReason, runStart, runEnd); err != nil {
			t.Fatalf("finalize %s task: %v", status, err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, created_at)
			VALUES ($1::uuid, 'claude', $2, $3, 0, now())
		`, taskID, model, tokens); err != nil {
			t.Fatalf("insert task usage: %v", err)
		}
	}
	seedRun(personalID, "completed", "", 1000, 0)
	seedRun(personalID, "failed", "runtime_offline", 200, 2*time.Minute)
	seedRun(visibleID, "completed", "", 300, 4*time.Minute)
	seedRun(visibleID, "failed", "timeout", 50, 6*time.Minute)
	if _, err := testPool.Exec(context.Background(), `
		SELECT rollup_task_usage_hourly_window('1970-01-01'::timestamptz, now() + interval '1 hour')
	`); err != nil {
		t.Fatalf("rollup task usage: %v", err)
	}

	endpoints := []struct {
		name    string
		path    string
		handler func(http.ResponseWriter, *http.Request)
	}{
		{"usage/by-agent", "/api/dashboard/usage/by-agent?days=7", testHandler.GetDashboardUsageByAgent},
		{"agent-runtime", "/api/dashboard/agent-runtime?days=7", testHandler.GetDashboardAgentRunTime},
		{"failures/by-agent", "/api/dashboard/failures/by-agent?days=7", testHandler.GetDashboardFailuresByAgent},
	}
	for _, ep := range endpoints {
		req := tenantScopedRequest(http.MethodGet, ep.path, adminA, ws, f.tenantID, nil)
		req = withTenantMemberContext(t, req, ws, adminA)
		w := httptest.NewRecorder()
		ep.handler(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s admin response: status %d, want 200: %s", ep.name, w.Code, w.Body.String())
		}
		body := w.Body.String()
		if strings.Contains(body, personalID) {
			t.Fatalf("%s admin response leaked personal agent id %s: %s", ep.name, personalID, body)
		}
		if !strings.Contains(body, restrictedAgentsRowID) {
			t.Fatalf("%s admin response missing restricted bucket: %s", ep.name, body)
		}
		if !strings.Contains(body, visibleID) {
			t.Fatalf("%s admin response missing visible workspace agent: %s", ep.name, body)
		}
	}
}

// newTenantConfiguredAppsHandler builds a handler copy with Connected Apps and
// the MCP app feature enabled, so ListAgentApps exercises its view gate rather
// than the apps_not_configured response.
func newTenantConfiguredAppsHandler(t *testing.T) *Handler {
	t.Helper()
	fake := &appsFakeSDK{}
	svc, err := composio.NewService(fake, testHandler.Queries, composio.Config{
		StateSecret:     []byte("apps-test-secret"),
		CallbackBaseURL: "https://multica.ai",
		FrontendBaseURL: "https://multica.ai",
	})
	if err != nil {
		t.Fatalf("composio.NewService: %v", err)
	}
	h := *testHandler
	h.Composio = svc
	apps, err := connectedapps.New(connectedapps.Config{
		Queries:       h.Queries,
		TxStarter:     testPool,
		Composio:      svc,
		TokenSecret:   connectedapps.DeriveTokenSecret([]byte("apps-test-secret")),
		PublicBaseURL: "https://api.multica.test",
	})
	if err != nil {
		t.Fatalf("connectedapps.New: %v", err)
	}
	apps.SetResumer(&h)
	h.ConnectedApps = apps
	withComposioMCPAppsFlag(t, &h, true)
	return &h
}
