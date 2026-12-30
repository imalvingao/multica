package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	tenantdb "github.com/multica-ai/multica/server/internal/tenantquery/tenantdb"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func tqAgentIDs(agents []db.Agent) []string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, uuidToString(a.ID))
	}
	slices.Sort(out)
	return out
}

func tqTenantAgentIDs(agents []tenantdb.Agent) []string {
	out := make([]string, 0, len(agents))
	for _, a := range agents {
		out = append(out, uuidToString(a.ID))
	}
	slices.Sort(out)
	return out
}

func tqSorted(values ...string) []string {
	out := append([]string(nil), values...)
	slices.Sort(out)
	return out
}

func tqExtTaskIDs(rows []tenantdb.AgentTaskQueue) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, uuidToString(row.ID))
	}
	slices.Sort(out)
	return out
}

func tqDBTaskIDs(rows []db.AgentTaskQueue) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, uuidToString(row.ID))
	}
	slices.Sort(out)
	return out
}

func tqExtHistoryIDs(rows []tenantdb.ListAgentTasksInWorkspaceRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, uuidToString(row.ID))
	}
	slices.Sort(out)
	return out
}

func tqLegacyHistoryIDs(rows []db.ListAgentTasksRow) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		out = append(out, uuidToString(row.ID))
	}
	slices.Sort(out)
	return out
}

func tqMapRunCounts(rows []tenantdb.GetWorkspaceAgentRunCountsRow) map[string]int32 {
	out := map[string]int32{}
	for _, row := range rows {
		out[uuidToString(row.AgentID)] += row.RunCount
	}
	return out
}

func tqMapLegacyRunCounts(rows []db.GetWorkspaceAgentRunCountsRow) map[string]int32 {
	out := map[string]int32{}
	for _, row := range rows {
		out[uuidToString(row.AgentID)] += row.RunCount
	}
	return out
}

type tqActivityTotals struct {
	task, failed, completed, cancelled, duration int32
}

func tqMapExtActivity(rows []tenantdb.GetWorkspaceAgentActivity30dRow) map[string]tqActivityTotals {
	out := map[string]tqActivityTotals{}
	for _, row := range rows {
		t := out[uuidToString(row.AgentID)]
		t.task += row.TaskCount
		t.failed += row.FailedCount
		t.completed += row.CompletedCount
		t.cancelled += row.CancelledCount
		t.duration += row.DurationCount
		out[uuidToString(row.AgentID)] = t
	}
	return out
}

func tqMapLegacyActivity(rows []db.GetWorkspaceAgentActivity30dRow) map[string]tqActivityTotals {
	out := map[string]tqActivityTotals{}
	for _, row := range rows {
		t := out[uuidToString(row.AgentID)]
		t.task += row.TaskCount
		t.failed += row.FailedCount
		t.completed += row.CompletedCount
		t.cancelled += row.CancelledCount
		t.duration += row.DurationCount
		out[uuidToString(row.AgentID)] = t
	}
	return out
}

func tqMapExtWorking(rows []tenantdb.ListWorkspaceWorkingAgentsRow) map[string]int32 {
	out := map[string]int32{}
	for _, row := range rows {
		out[uuidToString(row.ID)] += row.RunningTaskCount
	}
	return out
}

func tqMapLegacyWorking(rows []db.ListWorkspaceWorkingAgentsRow) map[string]int32 {
	out := map[string]int32{}
	for _, row := range rows {
		out[uuidToString(row.ID)] += row.RunningTaskCount
	}
	return out
}

func tqNamespace(tenantID, workspaceID, projectID, agentID, scopeType, scopeID, userID string) string {
	project := "none"
	if projectID != "" {
		project = projectID
	}
	return fmt.Sprintf("t:%s/w:%s/p:%s/a:%s/s:%s:%s/u:%s",
		tenantID, workspaceID, project, agentID, scopeType, scopeID, userID)
}

type tqTaskSpec struct {
	agentID, runtimeID, userID string
	tenantID                   string
	namespace, status          string
	projectID, issueID         string
	chatSessionID              string
	stoppedReason              string
	createdAt                  time.Time
	startedAt, completedAt     time.Time
}

func tqInsertTask(t *testing.T, spec tqTaskSpec) string {
	t.Helper()
	var projectID, issueID, chatID, stopped, started, completed any
	if spec.projectID != "" {
		projectID = spec.projectID
	}
	if spec.issueID != "" {
		issueID = spec.issueID
	}
	if spec.chatSessionID != "" {
		chatID = spec.chatSessionID
	}
	if spec.stoppedReason != "" {
		stopped = spec.stoppedReason
	}
	if !spec.startedAt.IsZero() {
		started = spec.startedAt
	}
	if !spec.completedAt.IsZero() {
		completed = spec.completedAt
	}
	dispatched := any(nil)
	if spec.status != "deferred" && spec.status != "queued" {
		dispatched = spec.createdAt
	}
	fireAt := any(nil)
	if spec.status == "deferred" {
		fireAt = spec.createdAt
	}
	contextJSON := `'{}'::jsonb`
	if spec.status == "deferred" {
		contextJSON = `'{"wakeup_id":"11111111-1111-1111-1111-111111111111"}'::jsonb`
	}
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue
			(agent_id, runtime_id, status, priority, initiator_user_id, originator_user_id, accountable_user_id,
			 tenant_id, project_id, issue_id, chat_session_id, execution_scope, execution_namespace, stopped_reason,
			 dispatched_at, started_at, completed_at, created_at, fire_at, context)
		VALUES ($1::uuid, $2::uuid, $3, 0, $4::uuid, $4::uuid, $4::uuid,
			$5::uuid, $6::uuid, $7::uuid, $8::uuid, 'workspace', $9, $10,
			$11, $12, $13, $14, $15, `+contextJSON+`)
		RETURNING id::text
	`, spec.agentID, spec.runtimeID, spec.status, spec.userID, spec.tenantID, projectID, issueID, chatID,
		spec.namespace, stopped, dispatched, started, completed, spec.createdAt, fireAt).Scan(&id)
	if err != nil {
		t.Fatalf("insert tenant-query task (%s): %v", spec.status, err)
	}
	return id
}

func tqInsertIssue(t *testing.T, workspaceID, userID, title string) string {
	t.Helper()
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue (workspace_id, title, status, priority, creator_id, creator_type, number, position)
		VALUES ($1::uuid, $2, 'todo', 'none', $3::uuid, 'member',
		        (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1::uuid), 0)
		RETURNING id::text
	`, workspaceID, title, userID).Scan(&id)
	if err != nil {
		t.Fatalf("insert issue (%s): %v", title, err)
	}
	return id
}

func tqInsertChat(t *testing.T, workspaceID, agentID, userID, title string) string {
	t.Helper()
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO chat_session (workspace_id, agent_id, creator_id, title, status, tenant_id)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'active', NULL)
		RETURNING id::text
	`, workspaceID, agentID, userID, title).Scan(&id)
	if err != nil {
		t.Fatalf("insert chat session (%s): %v", title, err)
	}
	return id
}

func tqAddTarget(t *testing.T, agentID, workspaceID, userID string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1::uuid, 'workspace', $2::uuid, $3::uuid)
		ON CONFLICT DO NOTHING
	`, agentID, workspaceID, userID); err != nil {
		t.Fatalf("add invocation target: %v", err)
	}
}

func tqCleanupFixture(t *testing.T, f *tenantGapFixture) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		if len(f.agentIDs) > 0 {
			_, _ = testPool.Exec(ctx, `DELETE FROM task_token WHERE task_id IN (SELECT id FROM agent_task_queue WHERE agent_id = ANY($1::uuid[]))`, f.agentIDs)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE agent_id = ANY($1::uuid[])`, f.agentIDs)
			_, _ = testPool.Exec(ctx, `DELETE FROM agent_invocation_target WHERE agent_id = ANY($1::uuid[])`, f.agentIDs)
		}
		if len(f.workspaces) > 0 {
			_, _ = testPool.Exec(ctx, `DELETE FROM issue WHERE workspace_id = ANY($1::uuid[])`, f.workspaces)
			_, _ = testPool.Exec(ctx, `DELETE FROM chat_message WHERE chat_session_id IN (SELECT id FROM chat_session WHERE workspace_id = ANY($1::uuid[]))`, f.workspaces)
			_, _ = testPool.Exec(ctx, `DELETE FROM chat_session WHERE workspace_id = ANY($1::uuid[])`, f.workspaces)
		}
	})
}

func tqReq(t *testing.T, method, path, userID, workspaceID, tenantID string) *http.Request {
	t.Helper()
	return withTenantMemberContext(t, tenantScopedRequest(method, path, userID, workspaceID, tenantID, nil), workspaceID, userID)
}

func tqJSON[T any](t *testing.T, w *httptest.ResponseRecorder, label string) []T {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("%s: status %d, want 200: %s", label, w.Code, w.Body.String())
	}
	var out []T
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: decode response: %v (body %s)", label, err, w.Body.String())
	}
	return out
}

// TestTenantQueryScopeIsolationAndTaskColumns is the T-16q end-to-end query
// isolation check. Agent visibility is separated from task ownership: a
// tenant-scoped agent owned by W1 is visible in W2, but its W1 tasks must not
// appear in W2 and its W2 tasks must not appear in W1. The test also records
// every intentional legacy-vs-extension difference caused by that isolation
// fix and verifies that history carries all fork task columns.
func TestTenantQueryScopeIsolationAndTaskColumns(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-tenant-admin")
	w1Member, _ := f.user("tq-w1-member")
	w2Member, _ := f.user("tq-w2-member")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(w1Member, "member", "active")
	f.tenantMembership(w2Member, "member", "active")
	ws1 := f.workspace("TQ ws1")
	ws2 := f.workspace("TQ ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws1, w1Member, "member")
	f.member(ws2, adminID, "owner")
	f.member(ws2, w2Member, "member")

	projectWS1 := f.project(ws1, "TQ ws1 project", "public", false)
	projectWS2 := f.project(ws2, "TQ ws2 project", "public", false)
	rt := dbfx.Runtime(t, "tq runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	tenantAgent := f.agent(ws1, "tq tenant agent", "tenant", f.tenantID, adminID, adminID, "active")
	workspaceAgentW1 := f.agent(ws1, "tq ws1 agent", "workspace", ws1, adminID, adminID, "active")
	for _, id := range []string{tenantAgent, workspaceAgentW1} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		tqAddTarget(t, id, ws1, adminID)
	}
	tqAddTarget(t, tenantAgent, ws2, adminID)
	tqCleanupFixture(t, f)

	issueWS1 := tqInsertIssue(t, ws1, adminID, "tq-w1-issue")
	issueWS2 := tqInsertIssue(t, ws2, adminID, "tq-w2-issue")
	now := time.Now().UTC()
	base := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC).Add(-24 * time.Hour)
	nsAgent := tenantAgent
	nsWorkspaceAgent := workspaceAgentW1
	nsW1 := tqNamespace(f.tenantID, ws1, projectWS1, nsAgent, "tenant", f.tenantID, "shared")
	nsW1Workspace := tqNamespace(f.tenantID, ws1, "none", nsWorkspaceAgent, "workspace", ws1, "shared")
	nsW2 := tqNamespace(f.tenantID, ws2, projectWS2, nsAgent, "tenant", f.tenantID, "shared")

	insert := func(spec tqTaskSpec) string {
		if spec.userID == "" {
			spec.userID = adminID
		}
		if spec.runtimeID == "" {
			spec.runtimeID = rt
		}
		if spec.tenantID == "" {
			spec.tenantID = f.tenantID
		}
		return tqInsertTask(t, spec)
	}
	w1Running := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW1, status: "running", issueID: issueWS1,
		createdAt: base.Add(1 * time.Minute), startedAt: base.Add(1 * time.Minute),
	})
	w1Completed := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW1, status: "completed", projectID: projectWS1,
		createdAt: base.Add(-10 * time.Minute), startedAt: base, completedAt: base.Add(10 * time.Minute),
	})
	w1Cancelled := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW1, status: "cancelled", stoppedReason: "tenant_membership_revoked",
		createdAt: base.Add(20 * time.Minute), startedAt: base.Add(21 * time.Minute), completedAt: base.Add(25 * time.Minute),
	})
	w1Deferred := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW1, status: "deferred", createdAt: base.Add(30 * time.Minute),
	})
	w1WorkspaceRunning := insert(tqTaskSpec{
		agentID: workspaceAgentW1, namespace: nsW1Workspace, status: "running",
		createdAt: base.Add(2 * time.Minute), startedAt: base.Add(2 * time.Minute),
	})
	w2Running := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW2, status: "running", issueID: issueWS2,
		createdAt: base.Add(3 * time.Minute), startedAt: base.Add(3 * time.Minute),
	})
	w2Completed := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW2, status: "completed", projectID: projectWS2,
		createdAt: base.Add(-20 * time.Minute), startedAt: base.Add(4 * time.Minute), completedAt: base.Add(50 * time.Minute),
	})
	w2Failed := insert(tqTaskSpec{
		agentID: tenantAgent, namespace: nsW2, status: "failed", projectID: projectWS2,
		createdAt: base.Add(-15 * time.Minute), startedAt: base.Add(5 * time.Minute), completedAt: base.Add(40 * time.Minute),
	})

	ctx := context.Background()
	ext := tenantdb.New(testPool)

	// ---- Agent visibility stays separate from task ownership. ----
	legacyAgentsWS1, err := testHandler.Queries.ListAllAgentsForWorkspace(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy list ws1: %v", err)
	}
	extAgentsWS1, err := ext.ListAllAgentsForWorkspace(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension list ws1: %v", err)
	}
	legacyAgentsWS2, err := testHandler.Queries.ListAllAgentsForWorkspace(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("legacy list ws2: %v", err)
	}
	extAgentsWS2, err := ext.ListAllAgentsForWorkspace(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension list ws2: %v", err)
	}
	t.Logf("EVIDENCE agent visibility legacyW1=%v extW1=%v legacyW2=%v extW2=%v",
		tqAgentIDs(legacyAgentsWS1), tqTenantAgentIDs(extAgentsWS1),
		tqAgentIDs(legacyAgentsWS2), tqTenantAgentIDs(extAgentsWS2))
	if got, want := tqAgentIDs(legacyAgentsWS1), tqTenantAgentIDs(extAgentsWS1); !slices.Equal(got, want) {
		t.Fatalf("W1 agent visibility differs: legacy=%v extension=%v", got, want)
	}
	if got, want := tqTenantAgentIDs(extAgentsWS2), tqSorted(tenantAgent); !slices.Equal(got, want) {
		t.Fatalf("W2 agent visibility = %v, want only tenant agent %v", got, want)
	}
	if slices.Contains(tqTenantAgentIDs(extAgentsWS2), workspaceAgentW1) {
		t.Fatalf("W2 agent visibility leaked W1 home workspace agent %s", workspaceAgentW1)
	}

	// ---- Run counts: extension isolates each workspace; legacy W1 includes W2. ----
	legacyRunWS1, err := testHandler.Queries.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy run counts ws1: %v", err)
	}
	extRunWS1, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension run counts ws1: %v", err)
	}
	legacyRunWS2, err := testHandler.Queries.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("legacy run counts ws2: %v", err)
	}
	extRunWS2, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension run counts ws2: %v", err)
	}
	wantRunWS1 := map[string]int32{tenantAgent: 4, workspaceAgentW1: 1}
	wantRunWS2 := map[string]int32{tenantAgent: 3}
	t.Logf("EVIDENCE run counts legacyW1=%v extW1=%v (want %v) legacyW2=%v extW2=%v (want %v)",
		tqMapLegacyRunCounts(legacyRunWS1), tqMapRunCounts(extRunWS1), wantRunWS1,
		tqMapLegacyRunCounts(legacyRunWS2), tqMapRunCounts(extRunWS2), wantRunWS2)
	if got := tqMapRunCounts(extRunWS1); !mapEq(got, wantRunWS1) {
		t.Fatalf("extension W1 run counts = %v, want %v", got, wantRunWS1)
	}
	if got := tqMapRunCounts(extRunWS2); !mapEq(got, wantRunWS2) {
		t.Fatalf("extension W2 run counts = %v, want %v", got, wantRunWS2)
	}
	if got := tqMapLegacyRunCounts(legacyRunWS1); got[tenantAgent] != 7 {
		t.Fatalf("legacy W1 run count for tenant agent = %d, want 7 (all workspaces, documented legacy leak)", got[tenantAgent])
	}
	if got := tqMapLegacyRunCounts(legacyRunWS2); got[tenantAgent] != 0 {
		t.Fatalf("legacy W2 run count for tenant agent = %d, want 0 (legacy home-only)", got[tenantAgent])
	}

	// ---- Activity: extension only counts the request workspace's terminal tasks. ----
	legacyActWS1, err := testHandler.Queries.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy activity ws1: %v", err)
	}
	extActWS1, err := ext.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension activity ws1: %v", err)
	}
	legacyActWS2, err := testHandler.Queries.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("legacy activity ws2: %v", err)
	}
	extActWS2, err := ext.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension activity ws2: %v", err)
	}
	wantActWS1 := map[string]tqActivityTotals{tenantAgent: {task: 2, completed: 1, cancelled: 1, duration: 2}}
	wantActWS2 := map[string]tqActivityTotals{tenantAgent: {task: 2, completed: 1, failed: 1, duration: 2}}
	t.Logf("EVIDENCE activity legacyW1=%v extW1=%v (want %v) legacyW2=%v extW2=%v (want %v)",
		tqMapLegacyActivity(legacyActWS1), tqMapExtActivity(extActWS1), wantActWS1,
		tqMapLegacyActivity(legacyActWS2), tqMapExtActivity(extActWS2), wantActWS2)
	if got := tqMapExtActivity(extActWS1); !activityEq(got, wantActWS1) {
		t.Fatalf("extension W1 activity = %v, want %v", got, wantActWS1)
	}
	if got := tqMapExtActivity(extActWS2); !activityEq(got, wantActWS2) {
		t.Fatalf("extension W2 activity = %v, want %v", got, wantActWS2)
	}
	if got := tqMapLegacyActivity(legacyActWS1); got[tenantAgent].task != 4 {
		t.Fatalf("legacy W1 activity task count for tenant agent = %d, want 4 (all workspaces, documented legacy leak)", got[tenantAgent].task)
	}
	if got := tqMapLegacyActivity(legacyActWS2); got[tenantAgent].task != 0 {
		t.Fatalf("legacy W2 activity task count for tenant agent = %d, want 0 (legacy home-only)", got[tenantAgent].task)
	}

	// ---- Snapshot: all three branches stay in the request workspace. ----
	legacySnapWS1, err := testHandler.Queries.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy snapshot ws1: %v", err)
	}
	extSnapWS1, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension snapshot ws1: %v", err)
	}
	legacySnapWS2, err := testHandler.Queries.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("legacy snapshot ws2: %v", err)
	}
	extSnapWS2, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension snapshot ws2: %v", err)
	}
	wantSnapWS1 := tqSorted(w1Running, w1Completed, w1Deferred, w1WorkspaceRunning)
	wantSnapWS2 := tqSorted(w2Running, w2Completed)
	t.Logf("EVIDENCE snapshot legacyW1=%v extW1=%v (want %v) legacyW2=%v extW2=%v (want %v)",
		tqDBTaskIDs(legacySnapWS1), tqExtTaskIDs(extSnapWS1), wantSnapWS1,
		tqDBTaskIDs(legacySnapWS2), tqExtTaskIDs(extSnapWS2), wantSnapWS2)
	if got := tqExtTaskIDs(extSnapWS1); !slices.Equal(got, wantSnapWS1) {
		t.Fatalf("extension W1 snapshot = %v, want %v", got, wantSnapWS1)
	}
	if got := tqExtTaskIDs(extSnapWS2); !slices.Equal(got, wantSnapWS2) {
		t.Fatalf("extension W2 snapshot = %v, want %v", got, wantSnapWS2)
	}
	for _, id := range []string{w2Running, w2Failed, w2Completed} {
		if slices.Contains(tqExtTaskIDs(extSnapWS1), id) {
			t.Fatalf("extension W1 snapshot leaked W2 task %s", id)
		}
	}
	for _, id := range []string{w1Running, w1Completed, w1Deferred, w1WorkspaceRunning} {
		if slices.Contains(tqExtTaskIDs(extSnapWS2), id) {
			t.Fatalf("extension W2 snapshot leaked W1 task %s", id)
		}
	}
	if legacyIDs := tqDBTaskIDs(legacySnapWS1); !slices.Contains(legacyIDs, w2Running) || !slices.Contains(legacyIDs, w2Completed) {
		t.Fatalf("legacy W1 snapshot = %v, expected it to include W2 tasks as the documented legacy leak", legacyIDs)
	}
	if legacyIDs := tqDBTaskIDs(legacySnapWS2); len(legacyIDs) != 0 {
		t.Fatalf("legacy W2 snapshot = %v, want empty (legacy home-only)", legacyIDs)
	}

	// ---- Working agents: running count only from the request workspace. ----
	legacyWorkWS1, err := testHandler.Queries.ListWorkspaceWorkingAgents(ctx, db.ListWorkspaceWorkingAgentsParams{WorkspaceID: parseUUID(ws1)})
	if err != nil {
		t.Fatalf("legacy working ws1: %v", err)
	}
	extWorkWS1, err := ext.ListWorkspaceWorkingAgents(ctx, tenantdb.ListWorkspaceWorkingAgentsParams{ID: parseUUID(ws1)})
	if err != nil {
		t.Fatalf("extension working ws1: %v", err)
	}
	legacyWorkWS2, err := testHandler.Queries.ListWorkspaceWorkingAgents(ctx, db.ListWorkspaceWorkingAgentsParams{WorkspaceID: parseUUID(ws2)})
	if err != nil {
		t.Fatalf("legacy working ws2: %v", err)
	}
	extWorkWS2, err := ext.ListWorkspaceWorkingAgents(ctx, tenantdb.ListWorkspaceWorkingAgentsParams{ID: parseUUID(ws2)})
	if err != nil {
		t.Fatalf("extension working ws2: %v", err)
	}
	wantWorkWS1 := map[string]int32{tenantAgent: 1, workspaceAgentW1: 1}
	wantWorkWS2 := map[string]int32{tenantAgent: 1}
	t.Logf("EVIDENCE working legacyW1=%v extW1=%v (want %v) legacyW2=%v extW2=%v (want %v)",
		tqMapLegacyWorking(legacyWorkWS1), tqMapExtWorking(extWorkWS1), wantWorkWS1,
		tqMapLegacyWorking(legacyWorkWS2), tqMapExtWorking(extWorkWS2), wantWorkWS2)
	if got := tqMapExtWorking(extWorkWS1); !mapEq(got, wantWorkWS1) {
		t.Fatalf("extension W1 working = %v, want %v", got, wantWorkWS1)
	}
	if got := tqMapExtWorking(extWorkWS2); !mapEq(got, wantWorkWS2) {
		t.Fatalf("extension W2 working = %v, want %v", got, wantWorkWS2)
	}
	if got := tqMapLegacyWorking(legacyWorkWS1); got[tenantAgent] != 2 {
		t.Fatalf("legacy W1 working count for tenant agent = %d, want 2 (all workspaces, documented legacy leak)", got[tenantAgent])
	}
	if got := tqMapLegacyWorking(legacyWorkWS2); len(got) != 0 {
		t.Fatalf("legacy W2 working = %v, want empty (legacy home-only)", got)
	}

	// ---- History: direct extension queries are workspace-scoped for both W1 and W2. ----
	before := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	extHistW1, err := ext.ListAgentTasksInWorkspace(ctx, tenantdb.ListAgentTasksInWorkspaceParams{
		WorkspaceID: parseUUID(ws1), AgentID: parseUUID(tenantAgent), BeforeCreatedAt: before, BeforeID: parseUUID(tenantAgent), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("extension W1 history: %v", err)
	}
	extHistW2, err := ext.ListAgentTasksInWorkspace(ctx, tenantdb.ListAgentTasksInWorkspaceParams{
		WorkspaceID: parseUUID(ws2), AgentID: parseUUID(tenantAgent), BeforeCreatedAt: before, BeforeID: parseUUID(tenantAgent), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("extension W2 history: %v", err)
	}
	wantHistW1 := tqSorted(w1Running, w1Completed, w1Cancelled, w1Deferred)
	wantHistW2 := tqSorted(w2Running, w2Completed, w2Failed)
	legacyHistW1, err := testHandler.Queries.ListAgentTasks(ctx, db.ListAgentTasksParams{
		AgentID: parseUUID(tenantAgent), BeforeCreatedAt: before, BeforeID: parseUUID(tenantAgent), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("legacy W1 history: %v", err)
	}
	legacyHistW2, err := testHandler.Queries.ListAgentTasks(ctx, db.ListAgentTasksParams{
		AgentID: parseUUID(tenantAgent), BeforeCreatedAt: before, BeforeID: parseUUID(tenantAgent), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("legacy W2 history: %v", err)
	}
	t.Logf("EVIDENCE history legacyW1=%v (leaks W2, documented) extW1=%v (want %v) legacyW2=%v (agent-only query leaks both, documented; HTTP W2 entry 404) extW2=%v (want %v)",
		tqLegacyHistoryIDs(legacyHistW1), tqExtHistoryIDs(extHistW1), wantHistW1,
		tqLegacyHistoryIDs(legacyHistW2), tqExtHistoryIDs(extHistW2), wantHistW2)
	allLegacyHist := tqSorted(w1Running, w1Completed, w1Cancelled, w1Deferred, w2Running, w2Completed, w2Failed)
	if got := tqLegacyHistoryIDs(legacyHistW1); !slices.Equal(got, allLegacyHist) {
		t.Fatalf("legacy history = %v, expected documented cross-workspace leak", got)
	}
	if got := tqLegacyHistoryIDs(legacyHistW2); !slices.Equal(got, allLegacyHist) {
		t.Fatalf("legacy agent-only history = %v, want documented cross-workspace leak %v", got, allLegacyHist)
	}
	if got := tqExtHistoryIDs(extHistW1); !slices.Equal(got, wantHistW1) {
		t.Fatalf("extension W1 history = %v, want %v", got, wantHistW1)
	}
	if got := tqExtHistoryIDs(extHistW2); !slices.Equal(got, wantHistW2) {
		t.Fatalf("extension W2 history = %v, want %v", got, wantHistW2)
	}

	// ---- HTTP handlers through the same authorization set. ----
	snapshotFor := func(userID, workspaceID string) map[string]AgentTaskResponse {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentTaskResponse](t, w, "snapshot "+workspaceID)
		out := map[string]AgentTaskResponse{}
		for _, row := range rows {
			out[row.ID] = row
		}
		return out
	}
	w1SnapResp := snapshotFor(w1Member, ws1)
	w2SnapResp := snapshotFor(w2Member, ws2)
	_, w1HasRunning := w1SnapResp[w1Running]
	_, w1HasW2Running := w1SnapResp[w2Running]
	_, w1HasW2Completed := w1SnapResp[w2Completed]
	_, w2HasW2Running := w2SnapResp[w2Running]
	_, w2HasW2Completed := w2SnapResp[w2Completed]
	_, w2HasW1Running := w2SnapResp[w1Running]
	t.Logf("EVIDENCE http snapshot W1 member: w1Running=%v w2Running=%v w2Completed=%v (want true false false); W2 member: w2Running=%v w2Completed=%v w1Running=%v (want true true false)",
		w1HasRunning, w1HasW2Running, w1HasW2Completed, w2HasW2Running, w2HasW2Completed, w2HasW1Running)
	if !w1HasRunning || w1HasW2Running || w1HasW2Completed {
		t.Fatalf("W1 member snapshot presence = (w1Running:%v w2Running:%v w2Completed:%v), want (true false false)",
			w1HasRunning, w1HasW2Running, w1HasW2Completed)
	}
	if !w2HasW2Running || !w2HasW2Completed || w2HasW1Running {
		t.Fatalf("W2 member snapshot presence = (w2Running:%v w2Completed:%v w1Running:%v), want (true true false)",
			w2HasW2Running, w2HasW2Completed, w2HasW1Running)
	}
	if len(w1SnapResp) != 4 || len(w2SnapResp) != 2 {
		t.Fatalf("HTTP snapshot row counts = W1:%d W2:%d, want W1:4 W2:2", len(w1SnapResp), len(w2SnapResp))
	}
	if row := w2SnapResp[w2Completed]; row.ProjectID != projectWS2 || row.TenantID != f.tenantID || row.ExecutionNamespace != nsW2 {
		t.Fatalf("W2 completed task fields = project:%q tenant:%q ns:%q", row.ProjectID, row.TenantID, row.ExecutionNamespace)
	}

	runCountsHTTP := func(userID, workspaceID string) map[string]int32 {
		w := httptest.NewRecorder()
		testHandler.GetWorkspaceAgentRunCounts(w, tqReq(t, http.MethodGet, "/api/agent-run-counts", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentRunCount](t, w, "run counts "+workspaceID)
		out := map[string]int32{}
		for _, row := range rows {
			out[row.AgentID] += row.RunCount
		}
		return out
	}
	gotW1Runs := runCountsHTTP(w1Member, ws1)
	gotW2Runs := runCountsHTTP(w2Member, ws2)
	t.Logf("EVIDENCE http run counts W1 member=%v want=%v; W2 member=%v want=%v", gotW1Runs, wantRunWS1, gotW2Runs, wantRunWS2)
	if !mapEq(gotW1Runs, wantRunWS1) {
		t.Fatalf("HTTP W1 run counts = %v, want %v", gotW1Runs, wantRunWS1)
	}
	if !mapEq(gotW2Runs, wantRunWS2) {
		t.Fatalf("HTTP W2 run counts = %v, want %v", gotW2Runs, wantRunWS2)
	}

	activityHTTP := func(userID, workspaceID string) map[string]tqActivityTotals {
		w := httptest.NewRecorder()
		testHandler.GetWorkspaceAgentActivity30d(w, tqReq(t, http.MethodGet, "/api/agent-activity-30d", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentActivityBucket](t, w, "activity "+workspaceID)
		out := map[string]tqActivityTotals{}
		for _, row := range rows {
			tot := out[row.AgentID]
			tot.task += row.TaskCount
			tot.failed += row.FailedCount
			tot.completed += row.CompletedCount
			tot.cancelled += row.CancelledCount
			tot.duration += row.DurationCount
			out[row.AgentID] = tot
		}
		return out
	}
	gotActW1 := activityHTTP(w1Member, ws1)
	gotActW2 := activityHTTP(w2Member, ws2)
	t.Logf("EVIDENCE http activity W1 member=%v want=%v; W2 member=%v want=%v", gotActW1, wantActWS1, gotActW2, wantActWS2)
	if !activityEq(gotActW1, wantActWS1) {
		t.Fatalf("HTTP W1 activity = %v, want %v", gotActW1, wantActWS1)
	}
	if !activityEq(gotActW2, wantActWS2) {
		t.Fatalf("HTTP W2 activity = %v, want %v", gotActW2, wantActWS2)
	}

	workingHTTP := func(userID, workspaceID string) (map[string]int32, map[string][]string) {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceWorkingAgents(w, tqReq(t, http.MethodGet, "/api/working-agents", userID, workspaceID, f.tenantID))
		rows := tqJSON[WorkspaceWorkingAgent](t, w, "working "+workspaceID)
		counts := map[string]int32{}
		issues := map[string][]string{}
		for _, row := range rows {
			counts[row.ID] += row.RunningTaskCount
			issues[row.ID] = row.IssueIDs
		}
		return counts, issues
	}
	gotWorkW1, workIssuesW1 := workingHTTP(w1Member, ws1)
	gotWorkW2, workIssuesW2 := workingHTTP(w2Member, ws2)
	t.Logf("EVIDENCE http working W1 member=%v issues=%v want=%v; W2 member=%v issues=%v want=%v",
		gotWorkW1, workIssuesW1, wantWorkWS1, gotWorkW2, workIssuesW2, wantWorkWS2)
	if !mapEq(gotWorkW1, wantWorkWS1) {
		t.Fatalf("HTTP W1 working = %v, want %v", gotWorkW1, wantWorkWS1)
	}
	if !mapEq(gotWorkW2, wantWorkWS2) {
		t.Fatalf("HTTP W2 working = %v, want %v", gotWorkW2, wantWorkWS2)
	}
	if !slices.Equal(workIssuesW1[tenantAgent], []string{issueWS1}) {
		t.Fatalf("HTTP W1 working tenant agent issues = %v, want [%s]", workIssuesW1[tenantAgent], issueWS1)
	}
	if got := workIssuesW2[tenantAgent]; !slices.Equal(got, []string{issueWS2}) {
		t.Fatalf("HTTP W2 working tenant agent issues = %v, want [%s]", got, issueWS2)
	}

	// List/detail authorization set agrees with the aggregate set.
	listAgentIDsHTTP := func(userID, workspaceID string) []string {
		w := httptest.NewRecorder()
		testHandler.ListAgents(w, tqReq(t, http.MethodGet, "/api/agents", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentResponse](t, w, "list agents "+workspaceID)
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ID)
		}
		slices.Sort(out)
		return out
	}
	w1Listed := listAgentIDsHTTP(w1Member, ws1)
	w2Listed := listAgentIDsHTTP(w2Member, ws2)
	t.Logf("EVIDENCE http list agents W1 member=%v W2 member=%v", w1Listed, w2Listed)
	if !slices.Equal(w1Listed, tqSorted(tenantAgent, workspaceAgentW1)) {
		t.Fatalf("W1 member agent list = %v", w1Listed)
	}
	if !slices.Equal(w2Listed, tqSorted(tenantAgent)) {
		t.Fatalf("W2 member agent list = %v, want tenant agent only", w2Listed)
	}
	w1Detail := httptest.NewRecorder()
	testHandler.GetAgent(w1Detail, withURLParam(tqReq(t, http.MethodGet, "/api/agents/"+tenantAgent, w1Member, ws1, f.tenantID), "id", tenantAgent))
	if w1Detail.Code != http.StatusOK {
		t.Fatalf("W1 member tenant agent detail = %d: %s", w1Detail.Code, w1Detail.Body.String())
	}
	w2Detail := httptest.NewRecorder()
	testHandler.GetAgent(w2Detail, withURLParam(tqReq(t, http.MethodGet, "/api/agents/"+tenantAgent, w2Member, ws2, f.tenantID), "id", tenantAgent))
	if w2Detail.Code != http.StatusOK {
		t.Fatalf("W2 member tenant agent detail = %d: %s", w2Detail.Code, w2Detail.Body.String())
	}

	// History is home-workspace bound: W1 member sees only W1 tasks and full
	// fork columns; W2 member cannot enter W1's agent history at all.
	histW := httptest.NewRecorder()
	testHandler.ListAgentTasks(histW, withURLParam(tqReq(t, http.MethodGet, "/api/agents/"+tenantAgent+"/tasks", w1Member, ws1, f.tenantID), "id", tenantAgent))
	history := tqJSON[AgentTaskResponse](t, histW, "W1 member task history")
	histIDs := make([]string, 0, len(history))
	histByID := map[string]AgentTaskResponse{}
	for _, task := range history {
		histIDs = append(histIDs, task.ID)
		histByID[task.ID] = task
	}
	slices.Sort(histIDs)
	t.Logf("EVIDENCE http W1 member history total=%d ids=%v want=%v", len(history), histIDs, wantHistW1)
	if !slices.Equal(histIDs, wantHistW1) {
		t.Fatalf("W1 member history = %v, want %v (no W2 tasks or totals)", histIDs, wantHistW1)
	}
	for _, id := range []string{w2Running, w2Completed, w2Failed} {
		if _, leaked := histByID[id]; leaked {
			t.Fatalf("W1 member history leaked W2 task %s", id)
		}
	}
	if got := histByID[w1Cancelled]; got.StoppedReason == nil || *got.StoppedReason != "tenant_membership_revoked" ||
		got.TenantID != f.tenantID || got.ExecutionNamespace != nsW1 {
		t.Fatalf("W1 cancelled history task columns = %+v", got)
	}
	if got := histByID[w1Completed]; got.ProjectID != projectWS1 || got.Result != nil {
		t.Fatalf("W1 completed history task columns = project:%q result:%v", got.ProjectID, got.Result)
	}
	w2Hist := httptest.NewRecorder()
	testHandler.ListAgentTasks(w2Hist, withURLParam(tqReq(t, http.MethodGet, "/api/agents/"+tenantAgent+"/tasks", w2Member, ws2, f.tenantID), "id", tenantAgent))
	t.Logf("EVIDENCE http W2 member history status=%d (want 404: home-bound history entry not widened)", w2Hist.Code)
	if w2Hist.Code != http.StatusNotFound {
		t.Fatalf("W2 member ListAgentTasks = %d, want 404 (history not widened to sibling workspace)", w2Hist.Code)
	}
}

func mapEq(a, b map[string]int32) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func activityEq(a, b map[string]tqActivityTotals) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// TestTenantQuerySnapshotOutcomeIsolationInterleaved reproduces the blocking
// cross-workspace suppression defect: the per-agent latest outcome must be
// chosen after task ownership is restricted, so newer outcomes written in one
// workspace never displace the other workspace's own latest completed/failed
// run. Active and deferred branches are interleaved at the same time.
func TestTenantQuerySnapshotOutcomeIsolationInterleaved(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-int-admin")
	w1Member, _ := f.user("tq-int-w1")
	w2Member, _ := f.user("tq-int-w2")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(w1Member, "member", "active")
	f.tenantMembership(w2Member, "member", "active")
	ws1 := f.workspace("TQ interleave ws1")
	ws2 := f.workspace("TQ interleave ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws1, w1Member, "member")
	f.member(ws2, adminID, "owner")
	f.member(ws2, w2Member, "member")
	rt := dbfx.Runtime(t, "tq interleave runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws1, "tq interleave agent", "tenant", f.tenantID, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	tqAddTarget(t, agentID, ws1, adminID)
	tqAddTarget(t, agentID, ws2, adminID)
	tqCleanupFixture(t, f)

	now := time.Now().UTC()
	base := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, time.UTC).Add(-24 * time.Hour)
	nsW1 := tqNamespace(f.tenantID, ws1, "", agentID, "tenant", f.tenantID, "shared")
	nsW2 := tqNamespace(f.tenantID, ws2, "", agentID, "tenant", f.tenantID, "shared")
	insert := func(wsNS, status string, created, completed time.Time) string {
		return tqInsertTask(t, tqTaskSpec{
			agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
			namespace: wsNS, status: status, createdAt: created,
			startedAt: created.Add(time.Minute), completedAt: completed,
		})
	}

	// Initial pair: W2 completed first, then a newer W1 completed. Legacy
	// LATERAL used to hide the older W2 outcome behind the newer W1 one.
	w2First := insert(nsW2, "completed", base.Add(1*time.Minute), base.Add(10*time.Minute))
	w1First := insert(nsW1, "completed", base.Add(2*time.Minute), base.Add(20*time.Minute))

	ext := tenantdb.New(testPool)
	ctx := context.Background()
	outcomeFor := func(label, workspaceID, wantID string) {
		t.Helper()
		wire := []struct {
			name string
			run  func() []string
		}{
			{"direct", func() []string {
				rows, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(workspaceID))
				if err != nil {
					t.Fatalf("%s direct snapshot: %v", label, err)
				}
				var outcomes []string
				for _, row := range rows {
					if row.Status == "completed" || row.Status == "failed" {
						if uuidToString(row.AgentID) != agentID {
							continue
						}
						outcomes = append(outcomes, uuidToString(row.ID))
					}
				}
				return outcomes
			}},
			{"http", func() []string {
				userID := w1Member
				if workspaceID == ws2 {
					userID = w2Member
				}
				w := httptest.NewRecorder()
				testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, workspaceID, f.tenantID))
				rows := tqJSON[AgentTaskResponse](t, w, label)
				var outcomes []string
				for _, row := range rows {
					if (row.Status == "completed" || row.Status == "failed") && row.AgentID == agentID {
						outcomes = append(outcomes, row.ID)
					}
				}
				return outcomes
			}},
		}
		for _, mode := range wire {
			got := mode.run()
			if len(got) != 1 || got[0] != wantID {
				t.Fatalf("%s %s outcome = %v, want exactly [%s]", label, mode.name, got, wantID)
			}
		}
	}
	expectedOutcome := func(workspaceID, wantID string, wantActive, wantDeferred []string) {
		t.Helper()
		rows, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(workspaceID))
		if err != nil {
			t.Fatalf("direct snapshot %s: %v", workspaceID, err)
		}
		var outcomes, active, deferred []string
		for _, row := range rows {
			if uuidToString(row.AgentID) != agentID {
				continue
			}
			id := uuidToString(row.ID)
			switch row.Status {
			case "completed", "failed":
				outcomes = append(outcomes, id)
			case "deferred":
				deferred = append(deferred, id)
			default:
				active = append(active, id)
			}
		}
		slices.Sort(active)
		slices.Sort(deferred)
		if !slices.Equal(outcomes, []string{wantID}) || !slices.Equal(active, tqSorted(wantActive...)) || !slices.Equal(deferred, tqSorted(wantDeferred...)) {
			t.Fatalf("snapshot ws=%s outcomes=%v active=%v deferred=%v, want outcome=[%s] active=%v deferred=%v",
				workspaceID, outcomes, active, deferred, wantID, tqSorted(wantActive...), tqSorted(wantDeferred...))
		}
		userID := w1Member
		if workspaceID == ws2 {
			userID = w2Member
		}
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, workspaceID, f.tenantID))
		resp := tqJSON[AgentTaskResponse](t, w, "http snapshot "+workspaceID)
		var gotOutcomes, gotActive, gotDeferred []string
		for _, row := range resp {
			if row.AgentID != agentID {
				continue
			}
			switch row.Status {
			case "completed", "failed":
				gotOutcomes = append(gotOutcomes, row.ID)
			case "deferred":
				gotDeferred = append(gotDeferred, row.ID)
			default:
				gotActive = append(gotActive, row.ID)
			}
		}
		slices.Sort(gotActive)
		slices.Sort(gotDeferred)
		if !slices.Equal(gotOutcomes, []string{wantID}) || !slices.Equal(gotActive, tqSorted(wantActive...)) || !slices.Equal(gotDeferred, tqSorted(wantDeferred...)) {
			t.Fatalf("http snapshot ws=%s outcomes=%v active=%v deferred=%v, want outcome=[%s] active=%v deferred=%v",
				workspaceID, gotOutcomes, gotActive, gotDeferred, wantID, tqSorted(wantActive...), tqSorted(wantDeferred...))
		}
	}
	outcomeFor("w2-before-newer-w1", ws2, w2First)
	outcomeFor("w1-initial", ws1, w1First)

	w1Active := insert(nsW1, "running", base.Add(21*time.Minute), time.Time{})
	w2Active := insert(nsW2, "running", base.Add(22*time.Minute), time.Time{})
	w1Deferred := insert(nsW1, "deferred", base.Add(23*time.Minute), time.Time{})
	w2Deferred := insert(nsW2, "deferred", base.Add(24*time.Minute), time.Time{})
	t.Logf("EVIDENCE interleaved active/deferred w1Active=%s w2Active=%s w1Deferred=%s w2Deferred=%s", w1Active, w2Active, w1Deferred, w2Deferred)
	expectedOutcome(ws1, w1First, []string{w1Active}, []string{w1Deferred})
	expectedOutcome(ws2, w2First, []string{w2Active}, []string{w2Deferred})

	// Newer W1 failed becomes W1's outcome without touching W2.
	w1Failed := insert(nsW1, "failed", base.Add(25*time.Minute), base.Add(30*time.Minute))
	t.Logf("EVIDENCE after w1 failed=%s: ws1 outcome=%s ws2 outcome=%s", w1Failed, w1Failed, w2First)
	expectedOutcome(ws1, w1Failed, []string{w1Active}, []string{w1Deferred})
	expectedOutcome(ws2, w2First, []string{w2Active}, []string{w2Deferred})

	// Newer W2 failed becomes W2's outcome without touching W1.
	w2Failed := insert(nsW2, "failed", base.Add(26*time.Minute), base.Add(40*time.Minute))
	t.Logf("EVIDENCE after w2 failed=%s: ws1 outcome=%s ws2 outcome=%s", w2Failed, w1Failed, w2Failed)
	expectedOutcome(ws1, w1Failed, []string{w1Active}, []string{w1Deferred})
	expectedOutcome(ws2, w2Failed, []string{w2Active}, []string{w2Deferred})

	// A newer completed in W1 again: W1 moves, W2 still returns its own failed.
	w1Completed2 := insert(nsW1, "completed", base.Add(27*time.Minute), base.Add(50*time.Minute))
	t.Logf("EVIDENCE after w1 completed=%s: ws1 outcome=%s ws2 outcome=%s", w1Completed2, w1Completed2, w2Failed)
	expectedOutcome(ws1, w1Completed2, []string{w1Active}, []string{w1Deferred})
	expectedOutcome(ws2, w2Failed, []string{w2Active}, []string{w2Deferred})
}
