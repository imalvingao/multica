package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// agentTaskActorRun must trust the TaskRun context's original runtime owner,
// not X-User-ID alone: RequireTrigger/PreferTrigger rewrite that header to the
// run's trigger while keeping the runtime owner in the context. A header that
// is neither the runtime owner nor the recorded trigger still fails closed.
func TestAgentTaskActorRunAcceptsRecordedTriggerAndRejectsIdentityMismatch(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	f := newTenantGapFixture(t, "active")
	runtimeOwner, _ := f.user("actor-identity-runtime-owner")
	trigger, _ := f.user("actor-identity-trigger")
	other, _ := f.user("actor-identity-other")
	f.tenantMembership(runtimeOwner, "admin", "active")
	f.tenantMembership(trigger, "member", "active")
	f.tenantMembership(other, "member", "active")
	ws := f.workspace("Actor identity workspace")
	f.member(ws, runtimeOwner, "owner")
	f.member(ws, trigger, "member")
	f.member(ws, other, "member")
	rt := dbfx.Runtime(t, "actor identity runtime", testutil.Cols{
		"workspace_id": ws, "owner_id": runtimeOwner, "visibility": "public", "tenant_id": f.tenantID,
	})
	ownAgent := f.agent(ws, "actor-identity-own", "workspace", ws, trigger, trigger, "active")
	if _, err := testPool.Exec(context.Background(), `UPDATE agent SET runtime_id=$2::uuid WHERE id=$1::uuid`, ownAgent, rt); err != nil {
		t.Fatalf("bind runtime: %v", err)
	}
	cleanupTenantFixtureRows(t, f.agentIDs, f.workspaces)

	ownTask := insertTenantScopedTask(t, ownAgent, rt, f.tenantID, trigger, "running")
	otherTask := insertTenantScopedTask(t, ownAgent, rt, f.tenantID, other, "running")
	run := middleware.NewTaskRun(
		util.MustParseUUID(runtimeOwner),
		util.MustParseUUID(trigger),
		util.MustParseUUID(trigger),
		util.MustParseUUID(trigger),
	)
	otherRun := middleware.NewTaskRun(
		util.MustParseUUID(runtimeOwner),
		util.MustParseUUID(trigger),
		util.MustParseUUID(other),
		util.MustParseUUID(other),
	)
	request := func(taskID, xUserID string, run middleware.TaskRun) *http.Request {
		req := tenantScopedRequest(http.MethodGet, "/api/agents/"+ownAgent, xUserID, ws, f.tenantID, nil)
		req.Header.Set("X-Actor-Source", "task_token")
		req.Header.Set("X-Agent-ID", ownAgent)
		req.Header.Set("X-Task-ID", taskID)
		req = withTenantMemberContext(t, req, ws, xUserID)
		return req.WithContext(middleware.WithTaskRun(req.Context(), run))
	}
	getOwnAgent := func(req *http.Request) int {
		return testutil.Call(t, testHandler.GetAgent, withURLParam(req, "id", ownAgent)).Code
	}

	cases := []struct {
		name    string
		taskID  string
		xUserID string
		run     middleware.TaskRun
		want    int
	}{
		{"recorded trigger header", ownTask, trigger, run.ForTrigger(), http.StatusOK},
		{"runtime owner header", ownTask, runtimeOwner, run, http.StatusOK},
		{"trigger header without recorded run", ownTask, trigger, run, http.StatusForbidden},
		{"unrelated header on recorded run", ownTask, other, run.ForTrigger(), http.StatusForbidden},
		{"other-triggered agent header", otherTask, other, otherRun.ForTrigger(), http.StatusForbidden},
	}
	for _, tc := range cases {
		if got := getOwnAgent(request(tc.taskID, tc.xUserID, tc.run)); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
}
