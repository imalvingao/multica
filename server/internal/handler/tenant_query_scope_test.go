package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	tenantdb "github.com/multica-ai/multica/server/internal/tenantquery/tenantdb"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func tenantQueryAgentIDs(agents []db.Agent) []string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, uuidToString(a.ID))
	}
	slices.Sort(out)
	return out
}

func tenantQueryTenantIDs(agents []tenantdb.Agent) []string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, uuidToString(a.ID))
	}
	slices.Sort(out)
	return out
}

// T-16q integration/replay check: the extension queries return a superset of
// the legacy per-workspace queries that respects the same authorization set as
// agent list/detail, preserve every legacy predicate in the home workspace,
// scope tenant-agent tasks to the request workspace, and carry all fork task
// columns through the API.
func TestTenantQueryScopeConsistencyAndTaskColumns(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-tenant-admin")
	ws2Member, _ := f.user("tq-ws2-member")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(ws2Member, "member", "active")
	ws1 := f.workspace("TQ ws1")
	ws2 := f.workspace("TQ ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws2, adminID, "owner")
	f.member(ws2, ws2Member, "member")

	rt := dbfx.Runtime(t, "tq runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)
	tenantAgent := f.agent(ws1, "tq tenant agent", "tenant", f.tenantID, adminID, adminID, "active")
	workspaceAgent := f.agent(ws1, "tq ws1 agent", "workspace", ws1, adminID, adminID, "active")
	projectWS2 := f.project(ws2, "TQ ws2 project", "members", false)
	for _, id := range []string{tenantAgent, workspaceAgent} {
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
	ns := func(ws string) string {
		return "t:" + f.tenantID + "/w:" + ws + "/p:none/a:" + tenantAgent + "/s:tenant:" + f.tenantID + "/u:shared"
	}
	insertTask := func(agentID, ws, status, stoppedReason string, projectID string, completed bool) string {
		t.Helper()
		var proj any
		if projectID != "" {
			proj = projectID
		}
		var stopped any
		if stoppedReason != "" {
			stopped = stoppedReason
		}
		started := "NULL"
		completedExpr := "NULL"
		if status == "running" || completed {
			started = "now() - interval '10 minutes'"
		}
		if completed {
			completedExpr = "now() - interval '5 minutes'"
		}
		var id string
		err := testPool.QueryRow(context.Background(), `
			INSERT INTO agent_task_queue
				(agent_id, runtime_id, status, priority, initiator_user_id, originator_user_id, accountable_user_id,
				 tenant_id, project_id, execution_scope, execution_namespace, stopped_reason,
				 dispatched_at, started_at, completed_at, created_at)
			VALUES ($1::uuid, $2::uuid, $3, 0, $4::uuid, $4::uuid, $4::uuid,
				$5::uuid, $6::uuid, 'workspace', $7, $8,
				now() - interval '10 minutes', `+started+`, `+completedExpr+`, now() - interval '10 minutes')
			RETURNING id::text
		`, agentID, rt, status, adminID, f.tenantID, proj, ns(ws), stopped).Scan(&id)
		if err != nil {
			t.Fatalf("insert task (%s): %v", status, err)
		}
		return id
	}
	tenantRunningWS2 := insertTask(tenantAgent, ws2, "running", "", "", false)
	tenantCompletedWS2 := insertTask(tenantAgent, ws2, "completed", "", projectWS2, true)
	tenantRunningWS1 := insertTask(tenantAgent, ws1, "running", "", "", false)
	tenantCancelledWS1 := insertTask(tenantAgent, ws1, "cancelled", "project_access_revoked", "", true)
	workspaceRunningWS1 := insertTask(workspaceAgent, ws1, "running", "", "", false)

	// 1) Replay comparison: in the home workspace the extension must return the
	// exact same ID sets/totals as the legacy queries.
	legacyWS1, err := testHandler.Queries.ListAllAgentsForWorkspace(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy list ws1: %v", err)
	}
	extWS1, err := tenantdb.New(testPool).ListAllAgentsForWorkspace(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension list ws1: %v", err)
	}
	if got, want := tenantQueryAgentIDs(legacyWS1), tenantQueryTenantIDs(extWS1); !slices.Equal(got, want) {
		t.Fatalf("ws1 agent ID sets differ: legacy=%v extension=%v", got, want)
	}
	legacyVisibleWS1, err := testHandler.Queries.ListAgentsForWorkspace(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy visible list ws1: %v", err)
	}
	extVisibleWS1, err := tenantdb.New(testPool).ListAgentsForWorkspace(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension visible list ws1: %v", err)
	}
	if got, want := tenantQueryAgentIDs(legacyVisibleWS1), tenantQueryTenantIDs(extVisibleWS1); !slices.Equal(got, want) {
		t.Fatalf("ws1 visible agent ID sets differ: legacy=%v extension=%v", got, want)
	}
	legacyAnyWS1, err := testHandler.Queries.ListAllAgentsAnyKind(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy any-kind list ws1: %v", err)
	}
	extAnyWS1, err := tenantdb.New(testPool).ListAllAgentsAnyKind(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension any-kind list ws1: %v", err)
	}
	if got, want := tenantQueryAgentIDs(legacyAnyWS1), tenantQueryTenantIDs(extAnyWS1); !slices.Equal(got, want) {
		t.Fatalf("ws1 any-kind agent ID sets differ: legacy=%v extension=%v", got, want)
	}
	legacyRunWS1, err := testHandler.Queries.GetWorkspaceAgentRunCounts(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy run counts ws1: %v", err)
	}
	extRunWS1, err := tenantdb.New(testPool).GetWorkspaceAgentRunCounts(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension run counts ws1: %v", err)
	}
	legacyRunKey := make([]string, 0, len(legacyRunWS1))
	for _, row := range legacyRunWS1 {
		legacyRunKey = append(legacyRunKey, fmt.Sprintf("%s:%d", uuidToString(row.AgentID), row.RunCount))
	}
	extRunKey := make([]string, 0, len(extRunWS1))
	for _, row := range extRunWS1 {
		extRunKey = append(extRunKey, fmt.Sprintf("%s:%d", uuidToString(row.AgentID), row.RunCount))
	}
	slices.Sort(legacyRunKey)
	slices.Sort(extRunKey)
	if !slices.Equal(legacyRunKey, extRunKey) {
		t.Fatalf("ws1 run-count rows differ: legacy=%v extension=%v", legacyRunKey, extRunKey)
	}
	legacyActWS1, err := testHandler.Queries.GetWorkspaceAgentActivity30d(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy activity ws1: %v", err)
	}
	extActWS1, err := tenantdb.New(testPool).GetWorkspaceAgentActivity30d(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension activity ws1: %v", err)
	}
	legacyActKey := make([]string, 0, len(legacyActWS1))
	for _, row := range legacyActWS1 {
		legacyActKey = append(legacyActKey, fmt.Sprintf("%s:%s:%d:%d:%d:%d:%d", uuidToString(row.AgentID), timestampToString(row.Bucket), row.TaskCount, row.FailedCount, row.CompletedCount, row.CancelledCount, row.DurationCount))
	}
	extActKey := make([]string, 0, len(extActWS1))
	for _, row := range extActWS1 {
		extActKey = append(extActKey, fmt.Sprintf("%s:%s:%d:%d:%d:%d:%d", uuidToString(row.AgentID), timestampToString(row.Bucket), row.TaskCount, row.FailedCount, row.CompletedCount, row.CancelledCount, row.DurationCount))
	}
	slices.Sort(legacyActKey)
	slices.Sort(extActKey)
	if !slices.Equal(legacyActKey, extActKey) {
		t.Fatalf("ws1 activity rows differ: legacy=%v extension=%v", legacyActKey, extActKey)
	}
	legacySnapWS1, err := testHandler.Queries.ListWorkspaceAgentTaskSnapshot(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy snapshot ws1: %v", err)
	}
	extSnapWS1, err := tenantdb.New(testPool).ListWorkspaceAgentTaskSnapshot(context.Background(), parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension snapshot ws1: %v", err)
	}
	legacySnapIDs := make([]string, 0, len(legacySnapWS1))
	for _, row := range legacySnapWS1 {
		legacySnapIDs = append(legacySnapIDs, uuidToString(row.ID))
	}
	extSnapIDs := make([]string, 0, len(extSnapWS1))
	for _, row := range extSnapWS1 {
		extSnapIDs = append(extSnapIDs, uuidToString(row.ID))
	}
	slices.Sort(legacySnapIDs)
	slices.Sort(extSnapIDs)
	if !slices.Equal(legacySnapIDs, extSnapIDs) {
		t.Fatalf("ws1 snapshot task IDs differ: legacy=%v extension=%v", legacySnapIDs, extSnapIDs)
	}
	legacyWorkWS1, err := testHandler.Queries.ListWorkspaceWorkingAgents(context.Background(), db.ListWorkspaceWorkingAgentsParams{WorkspaceID: parseUUID(ws1)})
	if err != nil {
		t.Fatalf("legacy working ws1: %v", err)
	}
	extWorkWS1, err := tenantdb.New(testPool).ListWorkspaceWorkingAgents(context.Background(), tenantdb.ListWorkspaceWorkingAgentsParams{WorkspaceID: parseUUID(ws1)})
	if err != nil {
		t.Fatalf("extension working ws1: %v", err)
	}
	legacyWorkKey := make([]string, 0, len(legacyWorkWS1))
	for _, row := range legacyWorkWS1 {
		legacyWorkKey = append(legacyWorkKey, fmt.Sprintf("%s:%d", uuidToString(row.ID), row.RunningTaskCount))
	}
	extWorkKey := make([]string, 0, len(extWorkWS1))
	for _, row := range extWorkWS1 {
		extWorkKey = append(extWorkKey, fmt.Sprintf("%s:%d", uuidToString(row.ID), row.RunningTaskCount))
	}
	slices.Sort(legacyWorkKey)
	slices.Sort(extWorkKey)
	if !slices.Equal(legacyWorkKey, extWorkKey) {
		t.Fatalf("ws1 working-agent rows differ: legacy=%v extension=%v", legacyWorkKey, extWorkKey)
	}

	// 2) Sibling workspace: extension widens only to the tenant-scoped agent
	// and scopes its task rows to ws2.
	extAgentsWS2, err := tenantdb.New(testPool).ListAllAgentsForWorkspace(context.Background(), parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension list ws2: %v", err)
	}
	if !slices.Contains(tenantQueryTenantIDs(extAgentsWS2), tenantAgent) || slices.Contains(tenantQueryTenantIDs(extAgentsWS2), workspaceAgent) {
		t.Fatalf("ws2 extension agents = %v, want tenant agent only", tenantQueryTenantIDs(extAgentsWS2))
	}
	extRunWS2, err := testHandler.listWorkspaceAgentRunCountsIn(context.Background(), parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension run counts ws2: %v", err)
	}
	if len(extRunWS2) != 1 || uuidToString(extRunWS2[0].AgentID) != tenantAgent || extRunWS2[0].RunCount != 2 {
		t.Fatalf("ws2 run counts = %+v, want tenant agent with 2 ws2 runs", extRunWS2)
	}
	extActivityWS2, err := testHandler.listWorkspaceAgentActivity30dIn(context.Background(), parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension activity ws2: %v", err)
	}
	if len(extActivityWS2) != 1 || uuidToString(extActivityWS2[0].AgentID) != tenantAgent || extActivityWS2[0].CompletedCount != 1 {
		t.Fatalf("ws2 activity = %+v, want one completed tenant-agent bucket", extActivityWS2)
	}
	extSnapWS2, err := testHandler.listWorkspaceAgentTaskSnapshotIn(context.Background(), parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension snapshot ws2: %v", err)
	}
	snapIDs := make([]string, 0, len(extSnapWS2))
	for _, task := range extSnapWS2 {
		snapIDs = append(snapIDs, uuidToString(task.ID))
	}
	slices.Sort(snapIDs)
	wantSnap := []string{tenantRunningWS2, tenantCompletedWS2}
	slices.Sort(wantSnap)
	if !slices.Equal(snapIDs, wantSnap) {
		t.Fatalf("ws2 snapshot task IDs = %v, want %v (W1 tasks must stay out)", snapIDs, wantSnap)
	}

	// 3) HTTP authorization-set consistency: list, detail, aggregates, working
	// agents and task snapshot agree for a ws2 member.
	reqFor := func(method, path, user, ws string) *http.Request {
		return withTenantMemberContext(t, tenantScopedRequest(method, path, user, ws, f.tenantID, nil), ws, user)
	}
	listAgents := func() []AgentResponse {
		w := httptest.NewRecorder()
		testHandler.ListAgents(w, reqFor(http.MethodGet, "/api/agents", ws2Member, ws2))
		if w.Code != http.StatusOK {
			t.Fatalf("list agents = %d: %s", w.Code, w.Body.String())
		}
		var items []AgentResponse
		if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
			t.Fatalf("decode agents: %v", err)
		}
		return items
	}
	listed := listAgents()
	var listedIDs []string
	for _, a := range listed {
		listedIDs = append(listedIDs, a.ID)
	}
	slices.Sort(listedIDs)
	if !slices.Contains(listedIDs, tenantAgent) || slices.Contains(listedIDs, workspaceAgent) {
		t.Fatalf("ws2 list agents = %v, want tenant agent only", listedIDs)
	}
	getReq := withURLParam(reqFor(http.MethodGet, "/api/agents/"+tenantAgent, ws2Member, ws2), "id", tenantAgent)
	if w := testutil.Call(t, testHandler.GetAgent, getReq); w.Code != http.StatusOK {
		t.Fatalf("ws2 detail tenant agent = %d: %s", w.Code, w.Body.String())
	}
	// Direct handler calls with the workspace + actor headers used by the
	// tenant middleware.
	runReq := reqFor(http.MethodGet, "/api/agent-run-counts", ws2Member, ws2)
	runW := httptest.NewRecorder()
	testHandler.GetWorkspaceAgentRunCounts(runW, runReq)
	if runW.Code != http.StatusOK {
		t.Fatalf("run counts = %d: %s", runW.Code, runW.Body.String())
	}
	var runResp []AgentRunCount
	if err := json.Unmarshal(runW.Body.Bytes(), &runResp); err != nil {
		t.Fatalf("decode run counts: %v", err)
	}
	if len(runResp) != 1 || runResp[0].AgentID != tenantAgent || runResp[0].RunCount != 2 {
		t.Fatalf("run counts = %+v, want tenant agent x2", runResp)
	}

	activityReq := reqFor(http.MethodGet, "/api/agent-activity-30d", ws2Member, ws2)
	activityW := httptest.NewRecorder()
	testHandler.GetWorkspaceAgentActivity30d(activityW, activityReq)
	if activityW.Code != http.StatusOK {
		t.Fatalf("activity = %d: %s", activityW.Code, activityW.Body.String())
	}
	var activityResp []AgentActivityBucket
	if err := json.Unmarshal(activityW.Body.Bytes(), &activityResp); err != nil {
		t.Fatalf("decode activity: %v", err)
	}
	if len(activityResp) != 1 || activityResp[0].AgentID != tenantAgent {
		t.Fatalf("activity = %+v, want tenant agent", activityResp)
	}

	snapReq := reqFor(http.MethodGet, "/api/agent-task-snapshot", ws2Member, ws2)
	snapW := httptest.NewRecorder()
	testHandler.ListWorkspaceAgentTaskSnapshot(snapW, snapReq)
	if snapW.Code != http.StatusOK {
		t.Fatalf("snapshot = %d: %s", snapW.Code, snapW.Body.String())
	}
	var snapResp []AgentTaskResponse
	if err := json.Unmarshal(snapW.Body.Bytes(), &snapResp); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	byID := map[string]AgentTaskResponse{}
	for _, task := range snapResp {
		byID[task.ID] = task
	}
	runningResp, ok := byID[tenantRunningWS2]
	if !ok {
		t.Fatalf("snapshot missing running ws2 task %s: %+v", tenantRunningWS2, snapResp)
	}
	if runningResp.TenantID != f.tenantID || runningResp.ExecutionNamespace != ns(ws2) {
		t.Fatalf("snapshot task scope columns = tenant:%q ns:%q", runningResp.TenantID, runningResp.ExecutionNamespace)
	}
	completedResp, ok := byID[tenantCompletedWS2]
	if !ok || completedResp.ProjectID != projectWS2 {
		t.Fatalf("snapshot completed task = %+v (ok=%v), want project %s", completedResp, ok, projectWS2)
	}

	workReq := reqFor(http.MethodGet, "/api/working-agents", ws2Member, ws2)
	workW := httptest.NewRecorder()
	testHandler.ListWorkspaceWorkingAgents(workW, workReq)
	if workW.Code != http.StatusOK {
		t.Fatalf("working agents = %d: %s", workW.Code, workW.Body.String())
	}
	var workResp []WorkspaceWorkingAgent
	if err := json.Unmarshal(workW.Body.Bytes(), &workResp); err != nil {
		t.Fatalf("decode working agents: %v", err)
	}
	if len(workResp) != 1 || workResp[0].ID != tenantAgent || workResp[0].RunningTaskCount != 1 {
		t.Fatalf("working agents = %+v, want tenant agent with one ws2 run", workResp)
	}

	// 4) Run history (home workspace) still returns full fork columns,
	// including stopped_reason on a revocation-cancelled task.
	histReq := withURLParam(withTenantMemberContext(t, tenantScopedRequest(http.MethodGet, "/api/agents/"+tenantAgent+"/tasks", adminID, ws1, f.tenantID, nil), ws1, adminID), "id", tenantAgent)
	histW := httptest.NewRecorder()
	testHandler.ListAgentTasks(histW, histReq)
	if histW.Code != http.StatusOK {
		t.Fatalf("list agent tasks = %d: %s", histW.Code, histW.Body.String())
	}
	var history []AgentTaskResponse
	if err := json.Unmarshal(histW.Body.Bytes(), &history); err != nil {
		t.Fatalf("decode history: %v", err)
	}
	histByID := map[string]AgentTaskResponse{}
	for _, task := range history {
		histByID[task.ID] = task
	}
	for _, id := range []string{tenantRunningWS1, tenantCancelledWS1} {
		if _, ok := histByID[id]; !ok {
			t.Fatalf("history missing task %s: %+v", id, history)
		}
	}
	if got := histByID[tenantCancelledWS1]; got.StoppedReason == nil || *got.StoppedReason != "project_access_revoked" || got.TenantID != f.tenantID || got.ExecutionNamespace != ns(ws1) {
		t.Fatalf("cancelled history task columns = %+v", got)
	}
	_ = workspaceRunningWS1

	// 5) Revocation: once the viewer's tenant membership is removed, list,
	// detail and aggregate responses must all drop the tenant agent.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_membership SET status='removed' WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, f.tenantID, ws2Member); err != nil {
		t.Fatalf("remove tenant membership: %v", err)
	}
	afterRemoval := listAgents()
	for _, a := range afterRemoval {
		if a.ID == tenantAgent {
			t.Fatalf("removed member list still includes tenant agent: %+v", afterRemoval)
		}
	}
	revokedReq := reqFor(http.MethodGet, "/api/agent-run-counts", ws2Member, ws2)
	revokedW := httptest.NewRecorder()
	testHandler.GetWorkspaceAgentRunCounts(revokedW, revokedReq)
	if revokedW.Code == http.StatusOK {
		var revokedCounts []AgentRunCount
		if err := json.Unmarshal(revokedW.Body.Bytes(), &revokedCounts); err != nil {
			t.Fatalf("decode revoked run counts: %v", err)
		}
		for _, row := range revokedCounts {
			if row.AgentID == tenantAgent {
				t.Fatalf("removed member run counts still include tenant agent: %+v", revokedCounts)
			}
		}
	}
}
