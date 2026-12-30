package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	tenantdb "github.com/multica-ai/multica/server/internal/tenantquery/tenantdb"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestTenantQueryTaskOwnershipEvidenceAndMismatchFailClosed verifies that task
// ownership is decided by the task row itself, never by the agent's home
// workspace. Empty namespaces need an issue or chat session in the request
// workspace; malformed namespaces and cross-workspace/tenant/project/issue/chat
// references are excluded from every workspace.
func TestTenantQueryTaskOwnershipEvidenceAndMismatchFailClosed(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-ev-admin")
	w1Member, _ := f.user("tq-ev-w1")
	w2Member, _ := f.user("tq-ev-w2")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(w1Member, "member", "active")
	f.tenantMembership(w2Member, "member", "active")
	ws1 := f.workspace("TQ evidence ws1")
	ws2 := f.workspace("TQ evidence ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws1, w1Member, "member")
	f.member(ws2, adminID, "owner")
	f.member(ws2, w2Member, "member")
	projectWS1 := f.project(ws1, "TQ evidence ws1 project", "public", false)
	projectWS2 := f.project(ws2, "TQ evidence ws2 project", "public", false)
	rt := dbfx.Runtime(t, "tq evidence runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws1, "tq evidence agent", "tenant", f.tenantID, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	tqAddTarget(t, agentID, ws1, adminID)
	tqAddTarget(t, agentID, ws2, adminID)
	tqCleanupFixture(t, f)

	issueWS1 := tqInsertIssue(t, ws1, adminID, "tq-ev-w1-issue")
	issueWS2 := tqInsertIssue(t, ws2, adminID, "tq-ev-w2-issue")
	chatWS1 := tqInsertChat(t, ws1, agentID, adminID, "tq-ev-w1-chat")
	chatWS2 := tqInsertChat(t, ws2, agentID, adminID, "tq-ev-w2-chat")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	ns := func(ws, project, issueWorkspace string, agent string) string {
		return tqNamespace(f.tenantID, ws, project, agent, "tenant", f.tenantID, "shared")
	}
	insert := func(spec tqTaskSpec) string {
		if spec.runtimeID == "" {
			spec.runtimeID = rt
		}
		if spec.userID == "" {
			spec.userID = adminID
		}
		if spec.tenantID == "" {
			spec.tenantID = f.tenantID
		}
		if spec.status == "" {
			spec.status = "running"
		}
		if spec.createdAt.IsZero() {
			spec.createdAt = base
		}
		return tqInsertTask(t, spec)
	}
	nsWS1 := ns(ws1, "", "", agentID)
	nsWS2 := ns(ws2, "", "", agentID)
	validW1 := insert(tqTaskSpec{agentID: agentID, namespace: nsWS1, issueID: issueWS1})
	validW2 := insert(tqTaskSpec{agentID: agentID, namespace: nsWS2, issueID: issueWS2})
	validW1IssueEmpty := insert(tqTaskSpec{agentID: agentID, namespace: "", issueID: issueWS1})
	validW2ChatEmpty := insert(tqTaskSpec{agentID: agentID, namespace: "", chatSessionID: chatWS2})
	validW1ChatEmpty := insert(tqTaskSpec{agentID: agentID, namespace: "", chatSessionID: chatWS1})
	noEvidence := insert(tqTaskSpec{agentID: agentID, namespace: ""})
	malformed := insert(tqTaskSpec{agentID: agentID, namespace: "t:" + f.tenantID + "/w:" + ws1 + "/bad"})
	nsProjectFromSibling := insert(tqTaskSpec{
		agentID: agentID, namespace: ns(ws1, projectWS2, "", agentID),
	})
	nsProjectMismatch := insert(tqTaskSpec{
		agentID: agentID, namespace: ns(ws1, projectWS1, "", agentID), projectID: projectWS2,
	})
	crossIssue := insert(tqTaskSpec{agentID: agentID, namespace: nsWS1, issueID: issueWS2})
	crossChat := insert(tqTaskSpec{agentID: agentID, namespace: nsWS1, chatSessionID: chatWS2})
	tenantMismatch := insert(tqTaskSpec{
		agentID: agentID, namespace: nsWS1, tenantID: "11111111-1111-1111-1111-111111111111",
	})
	projectCross := insert(tqTaskSpec{agentID: agentID, namespace: nsWS1, projectID: projectWS2})

	ext := tenantdb.New(testPool)
	ctx := context.Background()
	extSnapW1, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension W1 snapshot: %v", err)
	}
	extSnapW2, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension W2 snapshot: %v", err)
	}
	extRunW1, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension W1 run counts: %v", err)
	}
	extRunW2, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension W2 run counts: %v", err)
	}
	legacySnapW1, err := testHandler.Queries.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("legacy W1 snapshot: %v", err)
	}
	wantW1 := tqSorted(validW1, validW1IssueEmpty, validW1ChatEmpty)
	wantW2 := tqSorted(validW2, validW2ChatEmpty)
	excluded := tqSorted(
		noEvidence, malformed, nsProjectFromSibling, nsProjectMismatch,
		crossIssue, crossChat, tenantMismatch, projectCross,
	)
	t.Logf("EVIDENCE ownership evidence W1 snapshot=%v want=%v; W2 snapshot=%v want=%v; excluded=%v",
		tqExtTaskIDs(extSnapW1), wantW1, tqExtTaskIDs(extSnapW2), wantW2, excluded)
	if got := tqExtTaskIDs(extSnapW1); !slices.Equal(got, wantW1) {
		t.Fatalf("extension W1 snapshot = %v, want %v (W2 evidence tasks and all invalid rows must be excluded)", got, wantW1)
	}
	if got := tqExtTaskIDs(extSnapW2); !slices.Equal(got, wantW2) {
		t.Fatalf("extension W2 snapshot = %v, want %v", got, wantW2)
	}
	for _, id := range excluded {
		if slices.Contains(tqExtTaskIDs(extSnapW1), id) || slices.Contains(tqExtTaskIDs(extSnapW2), id) {
			t.Fatalf("invalid ownership task %s leaked into W1=%v or W2=%v", id, tqExtTaskIDs(extSnapW1), tqExtTaskIDs(extSnapW2))
		}
	}
	if got := tqMapRunCounts(extRunW1)[agentID]; got != 3 {
		t.Fatalf("extension W1 run count = %d, want 3 (valid W1 evidence rows only)", got)
	}
	if got := tqMapRunCounts(extRunW2)[agentID]; got != 2 {
		t.Fatalf("extension W2 run count = %d, want 2 (valid W2 evidence rows only)", got)
	}
	if !slices.Contains(tqDBTaskIDs(legacySnapW1), noEvidence) {
		t.Fatalf("legacy W1 snapshot = %v, expected it to include no-evidence home task %s as the documented legacy leak", tqDBTaskIDs(legacySnapW1), noEvidence)
	}
	if slices.Contains(tqExtTaskIDs(extSnapW1), noEvidence) {
		t.Fatalf("extension W1 snapshot unexpectedly included no-evidence task %s", noEvidence)
	}

	// HTTP snapshot for W1/W2 must expose only the valid workspace evidence.
	httpSnapIDs := func(userID, workspaceID string) []string {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentTaskResponse](t, w, "snapshot "+workspaceID)
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ID)
		}
		slices.Sort(out)
		return out
	}
	gotHTTPW1 := httpSnapIDs(w1Member, ws1)
	gotHTTPW2 := httpSnapIDs(w2Member, ws2)
	t.Logf("EVIDENCE http ownership evidence W1=%v want=%v; W2=%v want=%v", gotHTTPW1, wantW1, gotHTTPW2, wantW2)
	if !slices.Equal(gotHTTPW1, wantW1) || !slices.Equal(gotHTTPW2, wantW2) {
		t.Fatalf("HTTP snapshot ownership W1=%v (want %v) W2=%v (want %v)", gotHTTPW1, wantW1, gotHTTPW2, wantW2)
	}
}

// TestTenantQueryNamespaceSyntaxRules verifies the shared explicit-namespace
// predicate copied into all seven tenant queries: exactly six '/'-delimited
// segments and canonical 8-4-4-4-12 UUID groups. Each malformed namespace is
// inserted as running, completed (newer than the control outcome), and deferred
// so snapshot active/deferred/outcome, run counts, activity, working agents,
// and history all reject it. A valid six-segment control must be returned by
// every query in both workspaces.
func TestTenantQueryNamespaceSyntaxRules(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-ns-admin")
	w1Member, _ := f.user("tq-ns-w1")
	w2Member, _ := f.user("tq-ns-w2")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(w1Member, "member", "active")
	f.tenantMembership(w2Member, "member", "active")
	ws1 := f.workspace("TQ ns syntax ws1")
	ws2 := f.workspace("TQ ns syntax ws2")
	f.member(ws1, adminID, "owner")
	f.member(ws1, w1Member, "member")
	f.member(ws2, adminID, "owner")
	f.member(ws2, w2Member, "member")
	rt := dbfx.Runtime(t, "tq ns syntax runtime", testutil.Cols{
		"workspace_id": ws1, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws1, "tq ns syntax agent", "tenant", f.tenantID, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	tqAddTarget(t, agentID, ws1, adminID)
	tqAddTarget(t, agentID, ws2, adminID)
	tqCleanupFixture(t, f)

	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	nsW1 := tqNamespace(f.tenantID, ws1, "", agentID, "workspace", ws1, "shared")
	nsW2 := tqNamespace(f.tenantID, ws2, "", agentID, "workspace", ws2, "shared")
	insertTriplet := func(label, namespace string, createdAt time.Time) map[string]string {
		t.Helper()
		running := tqInsertTask(t, tqTaskSpec{
			agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
			namespace: namespace, status: "running", createdAt: createdAt, startedAt: createdAt,
		})
		completed := tqInsertTask(t, tqTaskSpec{
			agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
			namespace: namespace, status: "completed",
			createdAt: createdAt.Add(time.Minute), startedAt: createdAt.Add(time.Minute), completedAt: createdAt.Add(3 * time.Minute),
		})
		deferred := tqInsertTask(t, tqTaskSpec{
			agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
			namespace: namespace, status: "deferred", createdAt: createdAt.Add(2 * time.Minute),
		})
		t.Logf("EVIDENCE namespace syntax fixture %s: running=%s completed=%s deferred=%s ns=%q",
			label, running, completed, deferred, namespace)
		return map[string]string{"running": running, "completed": completed, "deferred": deferred}
	}

	validW1 := insertTriplet("valid-w1", nsW1, base)
	validW2 := insertTriplet("valid-w2", nsW2, base)

	malformedCases := []struct {
		name      string
		namespace string
	}{
		{"trailing-slash", nsW1 + "/"},
		{"empty-seventh-with-content", nsW1 + "//extra"},
		{"missing-segment", strings.Join(strings.Split(nsW1, "/")[:5], "/")},
		{"noncanonical-project-uuid", tqNamespace(f.tenantID, ws1, strings.Repeat("d", 36), agentID, "workspace", ws1, "shared")},
		{"noncanonical-agent-uuid", tqNamespace(f.tenantID, ws1, "", strings.Repeat("a", 36), "workspace", ws1, "shared")},
		{"noncanonical-scope-uuid", tqNamespace(f.tenantID, ws1, "", agentID, "workspace", strings.Repeat("b", 36), "shared")},
		{"noncanonical-user-uuid", tqNamespace(f.tenantID, ws1, "", agentID, "personal", adminID, strings.Repeat("c", 36))},
	}
	var excluded []string
	var malformedNames []string
	for i, tc := range malformedCases {
		malformedNames = append(malformedNames, tc.name)
		ids := insertTriplet(tc.name, tc.namespace, base.Add(time.Duration(30+i)*time.Minute))
		excluded = append(excluded, ids["running"], ids["completed"], ids["deferred"])
	}
	wantW1 := tqSorted(validW1["running"], validW1["completed"], validW1["deferred"])
	wantW2 := tqSorted(validW2["running"], validW2["completed"], validW2["deferred"])

	ext := tenantdb.New(testPool)
	ctx := context.Background()
	snapW1, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension W1 snapshot: %v", err)
	}
	snapW2, err := ext.ListWorkspaceAgentTaskSnapshot(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension W2 snapshot: %v", err)
	}
	gotSnapW1 := tqExtTaskIDs(snapW1)
	gotSnapW2 := tqExtTaskIDs(snapW2)
	t.Logf("EVIDENCE namespace syntax snapshot W1=%v want=%v; W2=%v want=%v; malformed=%v excluded=%v",
		gotSnapW1, wantW1, gotSnapW2, wantW2, malformedNames, tqSorted(excluded...))
	if !slices.Equal(gotSnapW1, wantW1) {
		t.Fatalf("snapshot W1 = %v, want %v (malformed namespaces must be excluded)", gotSnapW1, wantW1)
	}
	if !slices.Equal(gotSnapW2, wantW2) {
		t.Fatalf("snapshot W2 = %v, want %v", gotSnapW2, wantW2)
	}
	// The HTTP snapshot must match the direct extension result (architect repro).
	httpSnapIDs := func(userID, workspaceID string) []string {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, workspaceID, f.tenantID))
		rows := tqJSON[AgentTaskResponse](t, w, "snapshot "+workspaceID)
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ID)
		}
		slices.Sort(out)
		return out
	}
	if got := httpSnapIDs(w1Member, ws1); !slices.Equal(got, wantW1) {
		t.Fatalf("HTTP snapshot W1 = %v, want %v", got, wantW1)
	}
	if got := httpSnapIDs(w2Member, ws2); !slices.Equal(got, wantW2) {
		t.Fatalf("HTTP snapshot W2 = %v, want %v", got, wantW2)
	}

	runW1, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension W1 run counts: %v", err)
	}
	runW2, err := ext.GetWorkspaceAgentRunCounts(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension W2 run counts: %v", err)
	}
	wantRun := map[string]int32{agentID: 3}
	t.Logf("EVIDENCE namespace syntax run counts W1=%v W2=%v want=%v", tqMapRunCounts(runW1), tqMapRunCounts(runW2), wantRun)
	if got := tqMapRunCounts(runW1); !mapEq(got, wantRun) {
		t.Fatalf("run counts W1 = %v, want %v", got, wantRun)
	}
	if got := tqMapRunCounts(runW2); !mapEq(got, wantRun) {
		t.Fatalf("run counts W2 = %v, want %v", got, wantRun)
	}

	actW1, err := ext.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws1))
	if err != nil {
		t.Fatalf("extension W1 activity: %v", err)
	}
	actW2, err := ext.GetWorkspaceAgentActivity30d(ctx, parseUUID(ws2))
	if err != nil {
		t.Fatalf("extension W2 activity: %v", err)
	}
	wantAct := map[string]tqActivityTotals{agentID: {task: 1, completed: 1, duration: 1}}
	t.Logf("EVIDENCE namespace syntax activity W1=%v W2=%v want=%v", tqMapExtActivity(actW1), tqMapExtActivity(actW2), wantAct)
	if !activityEq(tqMapExtActivity(actW1), wantAct) {
		t.Fatalf("activity W1 = %v, want %v", tqMapExtActivity(actW1), wantAct)
	}
	if !activityEq(tqMapExtActivity(actW2), wantAct) {
		t.Fatalf("activity W2 = %v, want %v", tqMapExtActivity(actW2), wantAct)
	}

	workW1, err := ext.ListWorkspaceWorkingAgents(ctx, tenantdb.ListWorkspaceWorkingAgentsParams{ID: parseUUID(ws1)})
	if err != nil {
		t.Fatalf("extension W1 working: %v", err)
	}
	workW2, err := ext.ListWorkspaceWorkingAgents(ctx, tenantdb.ListWorkspaceWorkingAgentsParams{ID: parseUUID(ws2)})
	if err != nil {
		t.Fatalf("extension W2 working: %v", err)
	}
	wantWork := map[string]int32{agentID: 1}
	t.Logf("EVIDENCE namespace syntax working W1=%v W2=%v want=%v", tqMapExtWorking(workW1), tqMapExtWorking(workW2), wantWork)
	if got := tqMapExtWorking(workW1); !mapEq(got, wantWork) {
		t.Fatalf("working W1 = %v, want %v", got, wantWork)
	}
	if got := tqMapExtWorking(workW2); !mapEq(got, wantWork) {
		t.Fatalf("working W2 = %v, want %v", got, wantWork)
	}

	before := pgtype.Timestamptz{InfinityModifier: pgtype.Infinity, Valid: true}
	histW1, err := ext.ListAgentTasksInWorkspace(ctx, tenantdb.ListAgentTasksInWorkspaceParams{
		WorkspaceID: parseUUID(ws1), AgentID: parseUUID(agentID), BeforeCreatedAt: before, BeforeID: parseUUID(agentID), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("extension W1 history: %v", err)
	}
	histW2, err := ext.ListAgentTasksInWorkspace(ctx, tenantdb.ListAgentTasksInWorkspaceParams{
		WorkspaceID: parseUUID(ws2), AgentID: parseUUID(agentID), BeforeCreatedAt: before, BeforeID: parseUUID(agentID), PageLimit: 100,
	})
	if err != nil {
		t.Fatalf("extension W2 history: %v", err)
	}
	t.Logf("EVIDENCE namespace syntax history W1=%v W2=%v wantW1=%v wantW2=%v", tqExtHistoryIDs(histW1), tqExtHistoryIDs(histW2), wantW1, wantW2)
	if got := tqExtHistoryIDs(histW1); !slices.Equal(got, wantW1) {
		t.Fatalf("history W1 = %v, want %v", got, wantW1)
	}
	if got := tqExtHistoryIDs(histW2); !slices.Equal(got, wantW2) {
		t.Fatalf("history W2 = %v, want %v", got, wantW2)
	}
}

// TestTenantQueryPrivateProjectAggregateAccess checks project permissions are
// resolved and applied at the aggregation boundary: a private project the
// caller cannot see is excluded from working-agent queries and issue ids, and
// task snapshot rows are redacted without changing the workspace scope.
func TestTenantQueryPrivateProjectAggregateAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-proj-admin")
	memberID, _ := f.user("tq-proj-member")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(memberID, "member", "active")
	ws := f.workspace("TQ project ws")
	f.member(ws, adminID, "owner")
	f.member(ws, memberID, "member")
	privateProj := f.project(ws, "TQ private project", "members", false)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $3::uuid)
	`, ws, privateProj, adminID); err != nil {
		t.Fatalf("add project member: %v", err)
	}
	rt := dbfx.Runtime(t, "tq project runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws, "tq project agent", "workspace", ws, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	tqAddTarget(t, agentID, ws, adminID)
	tqCleanupFixture(t, f)

	privateIssue := tqInsertIssue(t, ws, adminID, "tq-private-issue")
	if _, err := testPool.Exec(context.Background(), `UPDATE issue SET project_id=$2::uuid WHERE id=$1::uuid`, privateIssue, privateProj); err != nil {
		t.Fatalf("assign issue project: %v", err)
	}
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	ns := tqNamespace(f.tenantID, ws, privateProj, agentID, "workspace", ws, "shared")
	runID := tqInsertTask(t, tqTaskSpec{
		agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
		namespace: ns, status: "running", projectID: privateProj, issueID: privateIssue,
		createdAt: base, startedAt: base,
	})

	// Working agents: filtered project query answers empty for an outsider.
	working := func(userID, query string) []WorkspaceWorkingAgent {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceWorkingAgents(w, tqReq(t, http.MethodGet, "/api/working-agents"+query, userID, ws, f.tenantID))
		return tqJSON[WorkspaceWorkingAgent](t, w, "working "+query)
	}
	outsiderFiltered := working(memberID, "?type=issue&project="+privateProj)
	insiderFiltered := working(adminID, "?type=issue&project="+privateProj)
	t.Logf("EVIDENCE private project working filter outsider=%d rows insider=%d rows (want outsider 0, insider 1)", len(outsiderFiltered), len(insiderFiltered))
	if len(outsiderFiltered) != 0 {
		t.Fatalf("outsider working project filter = %+v, want empty", outsiderFiltered)
	}
	if len(insiderFiltered) != 1 || insiderFiltered[0].ID != agentID || !slices.Contains(insiderFiltered[0].IssueIDs, privateIssue) {
		t.Fatalf("insider working project filter = %+v, want agent with private issue", insiderFiltered)
	}
	outsiderWorking := working(memberID, "?type=issue")
	if len(outsiderWorking) != 1 || outsiderWorking[0].ID != agentID || len(outsiderWorking[0].IssueIDs) != 0 {
		t.Fatalf("outsider working unfiltered = %+v, want agent with hidden issue ids removed", outsiderWorking)
	}

	// Snapshot: the task row remains in scope but is restricted for the outsider.
	snapshot := func(userID string) map[string]AgentTaskResponse {
		w := httptest.NewRecorder()
		testHandler.ListWorkspaceAgentTaskSnapshot(w, tqReq(t, http.MethodGet, "/api/agent-task-snapshot", userID, ws, f.tenantID))
		rows := tqJSON[AgentTaskResponse](t, w, "snapshot")
		out := map[string]AgentTaskResponse{}
		for _, row := range rows {
			out[row.ID] = row
		}
		return out
	}
	outsiderSnap := snapshot(memberID)
	insiderSnap := snapshot(adminID)
	outsideRow, ok := outsiderSnap[runID]
	if !ok {
		t.Fatalf("outsider snapshot missing scoped task %s: %+v", runID, outsiderSnap)
	}
	if !outsideRow.Restricted || outsideRow.ProjectID != "" || outsideRow.IssueID != "" || outsideRow.Result != nil {
		t.Fatalf("outsider snapshot row = restricted:%v project:%q issue:%q result:%v; want restricted with fields redacted",
			outsideRow.Restricted, outsideRow.ProjectID, outsideRow.IssueID, outsideRow.Result)
	}
	insideRow, ok := insiderSnap[runID]
	if !ok || insideRow.Restricted || insideRow.ProjectID != privateProj || insideRow.IssueID != privateIssue {
		t.Fatalf("insider snapshot row = %+v (ok=%v), want visible private-project task", insideRow, ok)
	}
}

// TestTenantQueryModeFailClosedAndPreflightOrdering verifies:
//   - tenant/dual mode never falls back to the legacy query when DB is nil;
//   - only legacy mode (tenant checks disabled) uses the old query;
//   - effective viewer, workspace membership and project access are validated
//     before workspace-wide aggregation queries run.
func TestTenantQueryModeFailClosedAndPreflightOrdering(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newTenantGapFixture(t, "active")
	adminID, _ := f.user("tq-mode-admin")
	outsiderID, _ := f.user("tq-mode-outsider")
	f.tenantMembership(adminID, "admin", "active")
	f.tenantMembership(outsiderID, "member", "active")
	ws := f.workspace("TQ mode ws")
	f.member(ws, adminID, "owner")
	rt := dbfx.Runtime(t, "tq mode runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": adminID, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentID := f.agent(ws, "tq mode agent", "workspace", ws, adminID, adminID, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, agentID, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	tqAddTarget(t, agentID, ws, adminID)
	tqCleanupFixture(t, f)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	ns := tqNamespace(f.tenantID, ws, "", agentID, "workspace", ws, "shared")
	runID := tqInsertTask(t, tqTaskSpec{
		agentID: agentID, runtimeID: rt, userID: adminID, tenantID: f.tenantID,
		namespace: ns, status: "running", createdAt: base, startedAt: base,
	})

	h := *testHandler
	h.DB = nil
	call := func(mode, label string, handler http.HandlerFunc, req *http.Request) *httptest.ResponseRecorder {
		t.Helper()
		t.Setenv("MULTICA_TENANT_MODE", mode)
		w := httptest.NewRecorder()
		handler(w, req)
		t.Logf("EVIDENCE mode=%s handler=%s status=%d body=%s", mode, label, w.Code, w.Body.String())
		return w
	}
	workingReq := func() *http.Request {
		return tqReq(t, http.MethodGet, "/api/working-agents", adminID, ws, f.tenantID)
	}
	runCountsReq := func() *http.Request {
		return tqReq(t, http.MethodGet, "/api/agent-run-counts", adminID, ws, f.tenantID)
	}
	activityReq := func() *http.Request {
		return tqReq(t, http.MethodGet, "/api/agent-activity-30d", adminID, ws, f.tenantID)
	}
	snapshotReq := func() *http.Request {
		return tqReq(t, http.MethodGet, "/api/agent-task-snapshot", adminID, ws, f.tenantID)
	}
	historyReq := func() *http.Request {
		return withURLParam(tqReq(t, http.MethodGet, "/api/agents/"+agentID+"/tasks", adminID, ws, f.tenantID), "id", agentID)
	}
	for _, mode := range []string{"tenant", "dual"} {
		for _, tc := range []struct {
			label   string
			handler http.HandlerFunc
			req     func() *http.Request
		}{
			{"working", h.ListWorkspaceWorkingAgents, workingReq},
			{"run-counts", h.GetWorkspaceAgentRunCounts, runCountsReq},
			{"activity", h.GetWorkspaceAgentActivity30d, activityReq},
			{"snapshot", h.ListWorkspaceAgentTaskSnapshot, snapshotReq},
			{"history", h.ListAgentTasks, historyReq},
		} {
			w := call(mode, tc.label+" db-nil", tc.handler, tc.req())
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("mode=%s %s with DB=nil = %d, want 500 fail-closed (body %s)", mode, tc.label, w.Code, w.Body.String())
			}
		}
	}
	// Dual mode rejects before query here too; tenant mode covered above.
	// Legacy mode keeps the upstream queries, so the same nil-DB test provision
	// still answers 200.
	for _, tc := range []struct {
		label   string
		handler http.HandlerFunc
		req     func() *http.Request
	}{
		{"working", h.ListWorkspaceWorkingAgents, workingReq},
		{"run-counts", h.GetWorkspaceAgentRunCounts, runCountsReq},
		{"activity", h.GetWorkspaceAgentActivity30d, activityReq},
		{"snapshot", h.ListWorkspaceAgentTaskSnapshot, snapshotReq},
		{"history", h.ListAgentTasks, historyReq},
	} {
		w := call("legacy", tc.label+" db-nil", tc.handler, tc.req())
		if w.Code != http.StatusOK {
			t.Fatalf("mode=legacy %s with DB=nil = %d, want 200 legacy path (body %s)", tc.label, w.Code, w.Body.String())
		}
	}

	// Outsider: tenant member but not a workspace member -> rejected by
	// workspaceMember before any query.
	for _, tc := range []struct {
		label   string
		handler http.HandlerFunc
		req     func() *http.Request
	}{
		{"working", h.ListWorkspaceWorkingAgents, func() *http.Request {
			return tenantScopedRequest(http.MethodGet, "/api/working-agents", outsiderID, ws, f.tenantID, nil)
		}},
		{"run-counts", h.GetWorkspaceAgentRunCounts, func() *http.Request {
			return tenantScopedRequest(http.MethodGet, "/api/agent-run-counts", outsiderID, ws, f.tenantID, nil)
		}},
		{"activity", h.GetWorkspaceAgentActivity30d, func() *http.Request {
			return tenantScopedRequest(http.MethodGet, "/api/agent-activity-30d", outsiderID, ws, f.tenantID, nil)
		}},
		{"snapshot", h.ListWorkspaceAgentTaskSnapshot, func() *http.Request {
			return tenantScopedRequest(http.MethodGet, "/api/agent-task-snapshot", outsiderID, ws, f.tenantID, nil)
		}},
		{"history", h.ListAgentTasks, func() *http.Request {
			return withURLParam(tenantScopedRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", outsiderID, ws, f.tenantID, nil), "id", agentID)
		}},
	} {
		w := call("tenant", tc.label+" nonmember", tc.handler, tc.req())
		if w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
			t.Fatalf("nonmember %s = %d, want 404/403 before query (body %s)", tc.label, w.Code, w.Body.String())
		}
	}

	// Invalid effective viewer (agent actor without live task context) returns
	// 403 even with DB=nil, proving viewer validation precedes the agent query
	// that would otherwise fail with 500.
	invalidAgentReq := func(path string) *http.Request {
		req := tqReq(t, http.MethodGet, path, adminID, ws, f.tenantID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Del("X-Task-ID")
		return req
	}
	for _, tc := range []struct {
		label   string
		handler http.HandlerFunc
		path    string
	}{
		{"working", h.ListWorkspaceWorkingAgents, "/api/working-agents"},
		{"run-counts", h.GetWorkspaceAgentRunCounts, "/api/agent-run-counts"},
		{"activity", h.GetWorkspaceAgentActivity30d, "/api/agent-activity-30d"},
		{"snapshot", h.ListWorkspaceAgentTaskSnapshot, "/api/agent-task-snapshot"},
	} {
		w := call("tenant", tc.label+" invalid-viewer db-nil", tc.handler, invalidAgentReq(tc.path))
		if w.Code != http.StatusForbidden {
			t.Fatalf("invalid viewer %s = %d, want 403 from preflight before query (body %s)", tc.label, w.Code, w.Body.String())
		}
	}

	// Member history legacy vs extension status is checked in the scope test;
	// confirm the extension path returns the scoped task in normal tenant mode.
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	normalSnap := httptest.NewRecorder()
	testHandler.ListWorkspaceAgentTaskSnapshot(normalSnap, snapshotReq())
	rows := tqJSON[AgentTaskResponse](t, normalSnap, "normal snapshot")
	found := false
	for _, row := range rows {
		if row.ID == runID {
			found = true
		}
	}
	if !found {
		t.Fatalf("normal tenant-mode snapshot missing fixture task %s: %+v", runID, rows)
	}
}
