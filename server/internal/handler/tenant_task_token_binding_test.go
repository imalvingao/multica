package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestTenantTaskTokenRealBindingAndRevocation wires the real Auth and
// RequireWorkspaceMember middleware in front of the detail, history, snapshot
// and aggregate handlers. It proves:
//   - a real task token is bound to its running task/agent/workspace, and
//     forged agent/task headers or a conflicting workspace selector cannot
//     override that binding;
//   - a token whose effective user is not a workspace member, or whose task is
//     bound to another agent, is rejected on detail and snapshot;
//   - a direct request whose effective user disagrees with the live TaskRun
//     owner is rejected on detail and snapshot;
//   - replaying an old token after token revocation, authz-epoch bump, or
//     workspace membership removal is rejected on detail and snapshot alike.
func TestTenantTaskTokenRealBindingAndRevocation(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	memberA, _ := f.user("tq-token-member-a")
	memberB, _ := f.user("tq-token-member-b")
	outsider, _ := f.user("tq-token-outsider")
	f.tenantMembership(memberA, "member", "active")
	f.tenantMembership(memberB, "member", "active")
	f.tenantMembership(outsider, "member", "active")
	ws := f.workspace("TQ token ws")
	wsOther := f.workspace("TQ token other ws")
	f.member(ws, memberA, "member")
	f.member(ws, memberB, "member")
	f.member(wsOther, memberA, "member")
	rt := dbfx.Runtime(t, "tq token runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": memberA, "visibility": "public", "tenant_id": f.tenantID,
	})
	agentA := f.agent(ws, "tq-token-agent-a", "workspace", ws, memberA, memberA, "active")
	agentB := f.agent(ws, "tq-token-agent-b", "workspace", ws, memberB, memberB, "active")
	for _, id := range []string{agentA, agentB} {
		if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, id, rt); err != nil {
			t.Fatalf("bind runtime: %v", err)
		}
		tqAddTarget(t, id, ws, memberA)
		tqAddTarget(t, id, ws, memberB)
	}
	tqCleanupFixture(t, f)

	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	nsA := tqNamespace(f.tenantID, ws, "", agentA, "workspace", ws, "shared")
	nsB := tqNamespace(f.tenantID, ws, "", agentB, "workspace", ws, "shared")
	taskA := tqInsertTask(t, tqTaskSpec{
		agentID: agentA, runtimeID: rt, userID: memberA, tenantID: f.tenantID,
		namespace: nsA, status: "running", createdAt: base, startedAt: base,
	})
	taskB := tqInsertTask(t, tqTaskSpec{
		agentID: agentB, runtimeID: rt, userID: memberB, tenantID: f.tenantID,
		namespace: nsB, status: "running", createdAt: base.Add(-time.Minute), startedAt: base.Add(-time.Minute),
	})

	createToken := func(taskID, agentID, workspaceID, userID string, epoch int64) string {
		t.Helper()
		raw := "mat_tq_binding_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		_, err := testHandler.Queries.CreateTaskToken(context.Background(), db.CreateTaskTokenParams{
			TokenHash:          auth.HashToken(raw),
			TaskID:             parseUUID(taskID),
			AgentID:            parseUUID(agentID),
			WorkspaceID:        parseUUID(workspaceID),
			UserID:             parseUUID(userID),
			TenantID:           parseUUID(f.tenantID),
			ExpiresAt:          pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
			AuthzEpoch:         pgtype.Int8{Int64: epoch, Valid: true},
			ExecutionNamespace: pgtype.Text{String: nsA, Valid: true},
		})
		if err != nil {
			t.Fatalf("create task token: %v", err)
		}
		return raw
	}
	revokeToken := func(raw string) {
		t.Helper()
		if _, err := testPool.Exec(context.Background(),
			`UPDATE task_token SET revoked_at = now() WHERE token_hash = $1`, auth.HashToken(raw)); err != nil {
			t.Fatalf("revoke task token: %v", err)
		}
	}
	bumpEpoch := func(userID string) {
		t.Helper()
		tx, err := testPool.Begin(context.Background())
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback(context.Background()) }()
		if err := bumpUserAuthzEpoch(context.Background(), tx, userID); err != nil {
			t.Fatalf("bumpUserAuthzEpoch: %v", err)
		}
		if err := tx.Commit(context.Background()); err != nil {
			t.Fatalf("commit epoch: %v", err)
		}
	}

	router := chi.NewRouter()
	router.Use(middleware.Auth(testHandler.Queries, nil, nil))
	router.Use(middleware.RequireWorkspaceMember(testHandler.Queries))
	router.Get("/api/agents/{id}/tasks", testHandler.ListAgentTasks)
	router.Get("/api/agents/{id}", testHandler.GetAgent)
	router.Get("/api/agent-task-snapshot", testHandler.ListWorkspaceAgentTaskSnapshot)
	router.Get("/api/agent-run-counts", testHandler.GetWorkspaceAgentRunCounts)
	router.Get("/api/agent-activity-30d", testHandler.GetWorkspaceAgentActivity30d)
	router.Get("/api/working-agents", testHandler.ListWorkspaceWorkingAgents)
	do := func(token, path string, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost"+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	tasksPath := "/api/agents/" + agentA + "/tasks"
	detailPath := "/api/agents/" + agentA
	snapshotPath := "/api/agent-task-snapshot"
	runCountsPath := "/api/agent-run-counts"
	activityPath := "/api/agent-activity-30d"
	workingPath := "/api/working-agents"
	taskIDsFrom := func(w *httptest.ResponseRecorder, label string) []string {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", label, w.Code, w.Body.String())
		}
		var rows []AgentTaskResponse
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatalf("%s: decode: %v (body %s)", label, err, w.Body.String())
		}
		out := make([]string, 0, len(rows))
		for _, row := range rows {
			out = append(out, row.ID)
		}
		slices.Sort(out)
		return out
	}

	// 1. Real token succeeds on detail, history, snapshot, and run counts.
	validToken := createToken(taskA, agentA, ws, memberA, authz.DefaultUserAuthzEpoch)
	if got := taskIDsFrom(do(validToken, tasksPath, nil), "valid token history"); !slices.Equal(got, []string{taskA}) {
		t.Fatalf("valid token history = %v, want [%s]", got, taskA)
	}
	if w := do(validToken, detailPath, nil); w.Code != http.StatusOK {
		t.Fatalf("valid token detail = %d: %s", w.Code, w.Body.String())
	}
	if got := taskIDsFrom(do(validToken, snapshotPath, nil), "valid token snapshot"); !slices.Contains(got, taskA) {
		t.Fatalf("valid token snapshot = %v, want task %s", got, taskA)
	}
	runW := do(validToken, runCountsPath, nil)
	if runW.Code != http.StatusOK {
		t.Fatalf("valid token run counts = %d: %s", runW.Code, runW.Body.String())
	}
	var runRows []AgentRunCount
	if err := json.Unmarshal(runW.Body.Bytes(), &runRows); err != nil {
		t.Fatalf("decode run counts: %v", err)
	}
	runMap := map[string]int32{}
	for _, row := range runRows {
		runMap[row.AgentID] += row.RunCount
	}
	t.Logf("EVIDENCE real token valid: history=%v snapshot=%v runCounts=%v", []string{taskA}, []string{taskA}, runMap)
	if runMap[agentA] != 1 {
		t.Fatalf("valid token run counts for agentA = %d, want 1", runMap[agentA])
	}
	for _, path := range []string{activityPath, workingPath} {
		if w := do(validToken, path, nil); w.Code != http.StatusOK {
			t.Fatalf("valid token %s = %d: %s", path, w.Code, w.Body.String())
		}
	}

	// 2. Forged identity/task headers are overwritten by the token binding.
	// If the forged task/agent survived, the handler's task-agent binding would
	// reject the request; the 200 with taskA proves the token won.
	forged := do(validToken, tasksPath, map[string]string{
		"X-User-ID":      outsider,
		"X-Agent-ID":     agentB,
		"X-Task-ID":      taskB,
		"X-Actor-Source": "member",
	})
	if got := taskIDsFrom(forged, "forged headers history"); !slices.Equal(got, []string{taskA}) {
		t.Fatalf("forged headers history = %v, want token-bound [%s]", got, taskA)
	}
	if w := do(validToken, snapshotPath, map[string]string{
		"X-User-ID": outsider, "X-Agent-ID": agentB, "X-Task-ID": taskB,
	}); w.Code != http.StatusOK {
		t.Fatalf("forged headers snapshot = %d: %s", w.Code, w.Body.String())
	} else if got := taskIDsFrom(w, "forged headers snapshot"); !slices.Contains(got, taskA) {
		t.Fatalf("forged headers snapshot = %v, want token-bound task %s", got, taskA)
	}
	if w := do(validToken, tasksPath, map[string]string{"X-Workspace-ID": wsOther}); w.Code != http.StatusForbidden {
		t.Fatalf("conflicting workspace selector = %d, want 403: %s", w.Code, w.Body.String())
	}
	t.Logf("EVIDENCE real token binding: forged headers answered taskA; conflicting X-Workspace-ID rejected 403")

	// 3. Token whose task is bound to another agent fails closed on detail and
	// snapshot (Auth resolves the real rows, but the task-agent binding fails).
	mismatchedTaskToken := createToken(taskB, agentA, ws, memberA, authz.DefaultUserAuthzEpoch)
	for _, tc := range []struct {
		label string
		path  string
	}{
		{"mismatched task-agent history", tasksPath},
		{"mismatched task-agent detail", detailPath},
		{"mismatched task-agent snapshot", snapshotPath},
		{"mismatched task-agent activity", activityPath},
		{"mismatched task-agent working", workingPath},
	} {
		w := do(mismatchedTaskToken, tc.path, nil)
		t.Logf("EVIDENCE %s status=%d body=%s", tc.label, w.Code, w.Body.String())
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 403: %s", tc.label, w.Code, w.Body.String())
		}
	}

	// 4. Token whose effective user is not a workspace member is rejected by
	// the real workspace middleware on detail, history and snapshot.
	nonMemberToken := createToken(taskA, agentA, ws, outsider, authz.DefaultUserAuthzEpoch)
	for _, tc := range []struct {
		label string
		path  string
	}{
		{"non-member effective user history", tasksPath},
		{"non-member effective user detail", detailPath},
		{"non-member effective user snapshot", snapshotPath},
		{"non-member effective user activity", activityPath},
		{"non-member effective user working", workingPath},
	} {
		w := do(nonMemberToken, tc.path, nil)
		t.Logf("EVIDENCE %s status=%d body=%s", tc.label, w.Code, w.Body.String())
		if w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 404/403: %s", tc.label, w.Code, w.Body.String())
		}
	}

	// 5. Direct handler mismatch: request user memberA does not match the live
	// TaskRun runtime owner memberB. Detail and snapshot both fail closed.
	runMismatch := middleware.NewTaskRun(parseUUID(memberB), parseUUID(memberA), parseUUID(memberB), parseUUID(memberB))
	directReq := func(path string) *http.Request {
		req := tqReq(t, http.MethodGet, path, memberA, ws, f.tenantID)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", agentA)
		req.Header.Set("X-Task-ID", taskA)
		return req.WithContext(middleware.WithTaskRun(req.Context(), runMismatch))
	}
	histW := httptest.NewRecorder()
	testHandler.ListAgentTasks(histW, withURLParam(directReq(tasksPath), "id", agentA))
	detailW := httptest.NewRecorder()
	testHandler.GetAgent(detailW, withURLParam(directReq(detailPath), "id", agentA))
	snapW := httptest.NewRecorder()
	testHandler.ListWorkspaceAgentTaskSnapshot(snapW, directReq(snapshotPath))
	activityW := httptest.NewRecorder()
	testHandler.GetWorkspaceAgentActivity30d(activityW, directReq(activityPath))
	workingW := httptest.NewRecorder()
	testHandler.ListWorkspaceWorkingAgents(workingW, directReq(workingPath))
	t.Logf("EVIDENCE effective user mismatch direct: history=%d detail=%d snapshot=%d activity=%d working=%d (want all 403)",
		histW.Code, detailW.Code, snapW.Code, activityW.Code, workingW.Code)
	if histW.Code != http.StatusForbidden || detailW.Code != http.StatusForbidden || snapW.Code != http.StatusForbidden ||
		activityW.Code != http.StatusForbidden || workingW.Code != http.StatusForbidden {
		t.Fatalf("effective user mismatch statuses = history:%d detail:%d snapshot:%d activity:%d working:%d, want all 403",
			histW.Code, detailW.Code, snapW.Code, activityW.Code, workingW.Code)
	}

	// 6. Revoked token replay is rejected at Auth for detail, history and
	// snapshot before any handler can return data.
	revokeToken(validToken)
	for _, tc := range []struct {
		label string
		path  string
	}{
		{"revoked token history", tasksPath},
		{"revoked token detail", detailPath},
		{"revoked token snapshot", snapshotPath},
		{"revoked token activity", activityPath},
		{"revoked token working", workingPath},
	} {
		w := do(validToken, tc.path, nil)
		t.Logf("EVIDENCE %s status=%d body=%s", tc.label, w.Code, strings.TrimSpace(w.Body.String()))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "token_revoked") {
			t.Fatalf("%s = %d body=%s, want 401 token_revoked", tc.label, w.Code, w.Body.String())
		}
	}

	// 7. Authz epoch bump revokes previously minted tokens; detail and snapshot
	// both reject the old token.
	epochToken := createToken(taskA, agentA, ws, memberA, authz.DefaultUserAuthzEpoch)
	bumpEpoch(memberA)
	for _, tc := range []struct {
		label string
		path  string
	}{
		{"epoch-revoked history", tasksPath},
		{"epoch-revoked detail", detailPath},
		{"epoch-revoked snapshot", snapshotPath},
		{"epoch-revoked activity", activityPath},
		{"epoch-revoked working", workingPath},
	} {
		w := do(epochToken, tc.path, nil)
		t.Logf("EVIDENCE %s status=%d body=%s", tc.label, w.Code, strings.TrimSpace(w.Body.String()))
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "token_revoked") {
			t.Fatalf("%s = %d body=%s, want 401 token_revoked", tc.label, w.Code, w.Body.String())
		}
	}

	// 8. Fresh token at the bumped epoch works, then workspace membership
	// removal makes replay of that live token fail on detail and snapshot.
	memberToken := createToken(taskA, agentA, ws, memberA, authz.DefaultUserAuthzEpoch+1)
	if got := taskIDsFrom(do(memberToken, tasksPath, nil), "post-bump token history"); !slices.Equal(got, []string{taskA}) {
		t.Fatalf("post-bump token history = %v, want [%s]", got, taskA)
	}
	if _, err := testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, ws, memberA); err != nil {
		t.Fatalf("remove workspace membership: %v", err)
	}
	for _, tc := range []struct {
		label string
		path  string
	}{
		{"membership-removed history replay", tasksPath},
		{"membership-removed detail replay", detailPath},
		{"membership-removed snapshot replay", snapshotPath},
		{"membership-removed activity replay", activityPath},
		{"membership-removed working replay", workingPath},
	} {
		w := do(memberToken, tc.path, nil)
		t.Logf("EVIDENCE %s status=%d body=%s", tc.label, w.Code, strings.TrimSpace(w.Body.String()))
		if w.Code != http.StatusNotFound && w.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want 404/403: %s", tc.label, w.Code, w.Body.String())
		}
	}
}
