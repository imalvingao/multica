package handler

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestReportTaskUsageNoProgressBackstop(t *testing.T) {
	issueID := dbfx.Issue(t, "no progress")
	agentID := dbfx.Agent(t, "no progress agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	h.cfg.AgentTokenBudget = 0
	h.cfg.AgentProgressGrace = 15 * time.Minute

	report := func(snapshot bool, input int64, lastProgressAt time.Time, compactions, totalCompactions int) {
		t.Helper()
		body := map[string]any{
			"usage":             []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: input}},
			"last_progress_at":  lastProgressAt.UTC().Format(time.RFC3339Nano),
			"compactions":       compactions,
			"total_compactions": totalCompactions,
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

	// Progress within three grace periods keeps the task running, and
	// compaction counts alone do not cancel without the daemon's strikes.
	report(true, 1000, time.Now().Add(-44*time.Minute), 6, 6)
	if status, reason := getTask(); status != "running" || reason != "" {
		t.Fatalf("fresh-enough progress changed task: status=%q reason=%q", status, reason)
	}

	// Progress older than three grace periods cancels the running task with
	// the dedicated failure reason.
	report(true, 2000, time.Now().Add(-46*time.Minute), 6, 6)
	status, reason := getTask()
	if status != "cancelled" || reason != taskfailure.ReasonNoProgressTimeout.String() {
		t.Fatalf("stale progress: status=%q reason=%q; want cancelled/%s", status, reason, taskfailure.ReasonNoProgressTimeout)
	}

	// A late terminal report on an already-cancelled task must not fail or
	// replace the recorded failure reason.
	report(false, 3000, time.Now().Add(-60*time.Minute), 0, 6)
	if status, reason = getTask(); status != "cancelled" || reason != taskfailure.ReasonNoProgressTimeout.String() {
		t.Fatalf("late terminal report changed task: status=%q reason=%q", status, reason)
	}
}

func TestReportTaskUsageNoProgressSkipsDisabledAndTerminal(t *testing.T) {
	issueID := dbfx.Issue(t, "no progress disabled")
	agentID := dbfx.Agent(t, "no progress disabled agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	h.cfg.AgentTokenBudget = 0

	report := func(lastProgressAt time.Time) {
		t.Helper()
		body := map[string]any{
			"usage":            []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 10}},
			"last_progress_at": lastProgressAt.UTC().Format(time.RFC3339Nano),
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
		testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)
	}

	// Zero grace disables the server backstop.
	h.cfg.AgentProgressGrace = 0
	report(time.Now().Add(-24 * time.Hour))
	if got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID)); err != nil || got.Status != "running" {
		t.Fatalf("disabled backstop changed task: status=%q err=%v", got.Status, err)
	}

	// A terminal task is never transitioned by the backstop.
	h.cfg.AgentProgressGrace = 15 * time.Minute
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, parseUUID(taskID))
	report(time.Now().Add(-24 * time.Hour))
	if got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID)); err != nil || got.Status != "completed" || got.FailureReason.Valid {
		t.Fatalf("terminal task changed: status=%q reason=%q err=%v", got.Status, got.FailureReason.String, err)
	}
}
