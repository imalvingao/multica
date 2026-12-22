package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestReportTaskUsageCancelsTaskOverTokenBudget(t *testing.T) {
	issueID := dbfx.Issue(t, "token budget")
	agentID := dbfx.Agent(t, "token budget agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	h.cfg.AgentTokenBudget = 1000

	report := func(snapshot bool, input, output int64) {
		t.Helper()
		body := map[string]any{
			"usage": []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: input, OutputTokens: output}},
		}
		if snapshot {
			body["snapshot"] = true
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
		testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)
	}
	getTask := func() (status, reason string) {
		t.Helper()
		got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
		if err != nil {
			t.Fatalf("get task: %v", err)
		}
		return got.Status, got.FailureReason.String
	}

	// Under budget: an earlier snapshot does not cancel.
	report(true, 400, 100)
	if status, reason := getTask(); status != "running" || reason != "" {
		t.Fatalf("under-budget snapshot changed task: status=%q reason=%q", status, reason)
	}

	// A cumulative snapshot crossing the budget cancels the running task.
	report(true, 900, 200)
	status, reason := getTask()
	if status != "cancelled" || reason != taskfailure.ReasonTokenBudgetExceeded.String() {
		t.Fatalf("over-budget snapshot: status=%q reason=%q; want cancelled/%s", status, reason, taskfailure.ReasonTokenBudgetExceeded)
	}

	// A late terminal report on an already-cancelled task must not fail.
	report(false, 1500, 400)
	if status, reason = getTask(); status != "cancelled" || reason != taskfailure.ReasonTokenBudgetExceeded.String() {
		t.Fatalf("late terminal report changed task: status=%q reason=%q", status, reason)
	}
}

func TestReportTaskUsageTokenBudgetDisabledAndTerminal(t *testing.T) {
	issueID := dbfx.Issue(t, "token budget disabled")
	agentID := dbfx.Agent(t, "token budget disabled agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)

	report := func(input int64) {
		t.Helper()
		body := map[string]any{
			"usage": []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: input, OutputTokens: 0}},
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
		testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)
	}

	// Zero budget disables the cap.
	h.cfg.AgentTokenBudget = 0
	report(1_000_000)
	if got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID)); err != nil || got.Status != "running" {
		t.Fatalf("disabled budget changed task: status=%q err=%v", got.Status, err)
	}

	// A terminal task over budget is never transitioned by the usage guard.
	h.cfg.AgentTokenBudget = 100
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, parseUUID(taskID))
	report(1_000_000)
	if got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID)); err != nil || got.Status != "completed" || got.FailureReason.Valid {
		t.Fatalf("terminal task should not be cancelled by the budget check: status=%q reason=%q err=%v", got.Status, got.FailureReason.String, err)
	}
}
