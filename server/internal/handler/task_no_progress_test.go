package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

func newNoProgressTestHandler(t *testing.T, grace time.Duration, extensions int) *Handler {
	t.Helper()
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)
	h.cfg.AgentTokenBudget = 0
	h.cfg.AgentProgressGrace = grace
	h.cfg.AgentProgressCheckpointExtensions = extensions
	return &h
}

func newNoProgressTestTask(t *testing.T, label string) string {
	t.Helper()
	issueID := dbfx.Issue(t, label)
	agentID := dbfx.Agent(t, label+" agent", testRuntimeID)
	return dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
}

func taskStatusReasonMessage(t *testing.T, h *Handler, taskID string) (status, reason, message string) {
	t.Helper()
	got, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return got.Status, got.FailureReason.String, got.Error.String
}

func postUsageBody(t *testing.T, h *Handler, taskID string, body map[string]any) {
	t.Helper()
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
	testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)
}

func TestReportTaskUsageNoProgressDualConditionBoundaries(t *testing.T) {
	now := time.Now().UTC()
	ts := func(age time.Duration) string { return now.Add(-age).Format(time.RFC3339Nano) }
	tests := []struct {
		name          string
		extensions    int
		segmentAge    time.Duration
		effectiveAge  *time.Duration
		wantStatus    string
		wantReason    string
		wantTrigger   string
		wantMaxExt    int
		wantLegacyMsg bool
	}{
		{
			name: "new K0 effective and segment 44:59 continue", extensions: 0,
			segmentAge: 44*time.Minute + 59*time.Second, effectiveAge: durPtr(44*time.Minute + 59*time.Second),
			wantStatus: "running",
		},
		{
			name: "new K0 effective and segment 45:00 cancel hard ceiling", extensions: 0,
			segmentAge: 45 * time.Minute, effectiveAge: durPtr(45 * time.Minute),
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "hard_ceiling", wantMaxExt: 0,
		},
		{
			name: "K0 rejects fresh effective to protect 45m ceiling", extensions: 0,
			segmentAge: 44*time.Minute + 59*time.Second, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "running",
		},
		{
			name: "K0 fresh effective still cancels at 45m segment", extensions: 0,
			segmentAge: 45 * time.Minute, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "hard_ceiling", wantMaxExt: 0,
		},
		{
			name: "legacy last_progress 44:59 continue", extensions: 1,
			segmentAge: 44*time.Minute + 59*time.Second,
			wantStatus: "running",
		},
		{
			name: "legacy last_progress 45:00 cancel", extensions: 1,
			segmentAge: 45 * time.Minute,
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "no_progress", wantMaxExt: 1, wantLegacyMsg: true,
		},
		{
			name: "K1 hard ceiling 59:59 continue", extensions: 1,
			segmentAge: 59*time.Minute + 59*time.Second, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "running",
		},
		{
			name: "K1 hard ceiling 60:00 cancel", extensions: 1,
			segmentAge: 60 * time.Minute, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "hard_ceiling", wantMaxExt: 1,
		},
		{
			name: "K1 effective 44:59 continue", extensions: 1,
			segmentAge: 49*time.Minute + 59*time.Second, effectiveAge: durPtr(44*time.Minute + 59*time.Second),
			wantStatus: "running",
		},
		{
			name: "K1 effective 45:00 cancels before ceiling", extensions: 1,
			segmentAge: 50 * time.Minute, effectiveAge: durPtr(45 * time.Minute),
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "no_progress", wantMaxExt: 1,
		},
		{
			name: "K2 hard ceiling 74:59 continue", extensions: 2,
			segmentAge: 74*time.Minute + 59*time.Second, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "running",
		},
		{
			name: "K2 hard ceiling 75:00 cancel", extensions: 2,
			segmentAge: 75 * time.Minute, effectiveAge: durPtr(10 * time.Minute),
			wantStatus: "cancelled", wantReason: taskfailure.ReasonNoProgressTimeout.String(),
			wantTrigger: "hard_ceiling", wantMaxExt: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newNoProgressTestHandler(t, 15*time.Minute, tt.extensions)
			taskID := newNoProgressTestTask(t, "progress boundary")
			body := map[string]any{
				"usage":            []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 10}},
				"last_progress_at": ts(tt.segmentAge),
			}
			if tt.effectiveAge != nil {
				body["last_effective_progress_at"] = ts(*tt.effectiveAge)
				body["last_checkpoint_at"] = ts(*tt.effectiveAge)
				body["checkpoint_extensions"] = tt.extensions
			}
			postUsageBody(t, h, taskID, body)
			status, reason, message := taskStatusReasonMessage(t, h, taskID)
			if status != tt.wantStatus || reason != tt.wantReason {
				t.Fatalf("status=%q reason=%q, want %q/%q (message=%q)", status, reason, tt.wantStatus, tt.wantReason, message)
			}
			if tt.wantReason == "" {
				if message != "" {
					t.Fatalf("running task has error message %q", message)
				}
				return
			}
			if tt.wantLegacyMsg {
				if !strings.Contains(message, "no progress guard trigger="+tt.wantTrigger) {
					t.Fatalf("legacy cancellation message = %q", message)
				}
			}
			for _, want := range []string{
				"trigger=" + tt.wantTrigger,
				"last_effective_progress_at=",
				"segment_start=",
				"extensions=",
				"max_checkpoint_extensions=" + strconv.Itoa(tt.wantMaxExt),
			} {
				if !strings.Contains(message, want) {
					t.Errorf("cancellation message missing %q: %q", want, message)
				}
			}
			usageRows, err := h.Queries.GetTaskUsage(context.Background(), parseUUID(taskID))
			if err != nil {
				t.Fatalf("load usage: %v", err)
			}
			if taskTokenTotalsFromRows(usageRows).total() != 10 {
				t.Fatalf("usage total = %d, want 10", taskTokenTotalsFromRows(usageRows).total())
			}
		})
	}
}

func durPtr(d time.Duration) *time.Duration { return &d }

func TestReportTaskUsageInvalidTelemetryStillSucceedsAndPersistsUsage(t *testing.T) {
	h := newNoProgressTestHandler(t, 15*time.Minute, 1)
	now := time.Now().UTC()

	// Malformed optional metadata must not reject the report or lose usage;
	// the legacy rule sees only 10 minutes of staleness and keeps the task up.
	taskID := newNoProgressTestTask(t, "invalid telemetry")
	postUsageBody(t, h, taskID, map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 123}},
		"last_progress_at":           now.Add(-10 * time.Minute).Format(time.RFC3339Nano),
		"last_effective_progress_at": "not-a-timestamp",
		"last_checkpoint_at":         12345,
		"checkpoint_extensions":      "two",
		"compactions":                "six",
	})
	status, reason, message := taskStatusReasonMessage(t, h, taskID)
	if status != "running" || reason != "" || message != "" {
		t.Fatalf("invalid telemetry changed task: status=%q reason=%q message=%q", status, reason, message)
	}
	usageRows, err := h.Queries.GetTaskUsage(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("load usage: %v", err)
	}
	if got := taskTokenTotalsFromRows(usageRows).total(); got != 123 {
		t.Fatalf("usage total = %d, want 123", got)
	}

	// Invalid new fields fall back to the legacy rule and can still cancel a
	// genuinely stale task; usage is persisted before the guard runs.
	staleTaskID := newNoProgressTestTask(t, "invalid telemetry stale")
	postUsageBody(t, h, staleTaskID, map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 456}},
		"last_progress_at":           now.Add(-46 * time.Minute).Format(time.RFC3339Nano),
		"last_effective_progress_at": false,
		"checkpoint_extensions":      1,
	})
	status, reason, message = taskStatusReasonMessage(t, h, staleTaskID)
	if status != "cancelled" || reason != taskfailure.ReasonNoProgressTimeout.String() {
		t.Fatalf("stale invalid telemetry: status=%q reason=%q message=%q", status, reason, message)
	}
	if !strings.Contains(message, "trigger=no_progress") {
		t.Fatalf("fallback cancellation message = %q", message)
	}
	usageRows, err = h.Queries.GetTaskUsage(context.Background(), parseUUID(staleTaskID))
	if err != nil {
		t.Fatalf("load stale usage: %v", err)
	}
	if got := taskTokenTotalsFromRows(usageRows).total(); got != 456 {
		t.Fatalf("stale usage total = %d, want 456", got)
	}

	// Future effective progress (>5m ahead) is ignored and the legacy rule
	// uses last_progress_at, both for continuing and cancelling.
	futureTaskID := newNoProgressTestTask(t, "future effective")
	postUsageBody(t, h, futureTaskID, map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 1}},
		"last_progress_at":           now.Add(-46 * time.Minute).Format(time.RFC3339Nano),
		"last_effective_progress_at": now.Add(10 * time.Minute).Format(time.RFC3339Nano),
		"checkpoint_extensions":      1,
	})
	status, reason, _ = taskStatusReasonMessage(t, h, futureTaskID)
	if status != "cancelled" || reason != taskfailure.ReasonNoProgressTimeout.String() {
		t.Fatalf("future effective fallback: status=%q reason=%q", status, reason)
	}
	freshFutureTaskID := newNoProgressTestTask(t, "future effective fresh legacy")
	postUsageBody(t, h, freshFutureTaskID, map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 1}},
		"last_progress_at":           now.Add(-10 * time.Minute).Format(time.RFC3339Nano),
		"last_effective_progress_at": now.Add(10 * time.Minute).Format(time.RFC3339Nano),
		"checkpoint_extensions":      1,
	})
	if status, reason, _ := taskStatusReasonMessage(t, h, freshFutureTaskID); status != "running" || reason != "" {
		t.Fatalf("future effective fresh legacy: status=%q reason=%q", status, reason)
	}
}

func TestReportTaskUsageCompactionOnlyDoesNotCancel(t *testing.T) {
	h := newNoProgressTestHandler(t, 15*time.Minute, 1)
	now := time.Now().UTC()
	taskID := newNoProgressTestTask(t, "compaction only")
	postUsageBody(t, h, taskID, map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 100}},
		"snapshot":                   true,
		"last_progress_at":           now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		"last_effective_progress_at": now.Add(-1 * time.Minute).Format(time.RFC3339Nano),
		"compactions":                6,
		"total_compactions":          6,
	})
	if status, reason, _ := taskStatusReasonMessage(t, h, taskID); status != "running" || reason != "" {
		t.Fatalf("compaction-only report changed task: status=%q reason=%q", status, reason)
	}
}

func TestStartTaskProgressPolicyNegotiation(t *testing.T) {
	newTask := func(t *testing.T, label string) string {
		t.Helper()
		issueID := dbfx.Issue(t, label)
		agentID := dbfx.Agent(t, label+" agent", testRuntimeID)
		return dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "dispatched"})
	}
	start := func(t *testing.T, h *Handler, taskID string, capabilities []string) map[string]any {
		t.Helper()
		body := map[string]any{}
		if capabilities != nil {
			body["capabilities"] = capabilities
		}
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/start", body), "taskId", taskID)
		return testutil.Decode[map[string]any](t, h.StartTask, req, http.StatusOK)
	}

	t.Run("capable daemon receives configured policy", func(t *testing.T) {
		h := newNoProgressTestHandler(t, 15*time.Minute, 1)
		taskID := newTask(t, "progress policy offered")
		started := start(t, h, taskID, []string{protocol.DaemonCapabilityProgressCheckpointV1})
		if started["progress_policy_capability"] != protocol.DaemonCapabilityProgressCheckpointV1 {
			t.Fatalf("progress_policy_capability = %v", started["progress_policy_capability"])
		}
		policy, ok := started["progress_policy"].(map[string]any)
		if !ok {
			t.Fatalf("progress_policy = %T %v, want object", started["progress_policy"], started["progress_policy"])
		}
		if policy["grace_seconds"] != float64(900) || policy["max_strikes"] != float64(3) || policy["max_checkpoint_extensions"] != float64(1) {
			t.Fatalf("progress_policy = %v", policy)
		}
	})

	t.Run("default K=0 policy echoed", func(t *testing.T) {
		h := newNoProgressTestHandler(t, 15*time.Minute, 0)
		taskID := newTask(t, "progress policy K0")
		started := start(t, h, taskID, []string{protocol.DaemonCapabilityProgressCheckpointV1, protocol.DaemonCapabilityTaskSupplementV1})
		policy, ok := started["progress_policy"].(map[string]any)
		if !ok || policy["max_checkpoint_extensions"] != float64(0) {
			t.Fatalf("K=0 policy = %v", started["progress_policy"])
		}
		if started["progress_policy_capability"] != protocol.DaemonCapabilityProgressCheckpointV1 {
			t.Fatalf("capability = %v", started["progress_policy_capability"])
		}
	})

	for _, tc := range []struct {
		name         string
		capabilities []string
		grace        time.Duration
		extensions   int
	}{
		{name: "old daemon without capabilities", capabilities: nil, grace: 15 * time.Minute, extensions: 1},
		{name: "daemon offering unrelated capability", capabilities: []string{protocol.DaemonCapabilityTaskSupplementV1}, grace: 15 * time.Minute, extensions: 1},
		{name: "disabled backstop omits policy", capabilities: []string{protocol.DaemonCapabilityProgressCheckpointV1}, grace: 0, extensions: 1},
		{name: "invalid extensions omits policy", capabilities: []string{protocol.DaemonCapabilityProgressCheckpointV1}, grace: 15 * time.Minute, extensions: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newNoProgressTestHandler(t, tc.grace, tc.extensions)
			taskID := newTask(t, "progress policy omitted")
			started := start(t, h, taskID, tc.capabilities)
			if _, present := started["progress_policy_capability"]; present {
				t.Fatalf("progress_policy_capability unexpectedly present: %v", started["progress_policy_capability"])
			}
			if _, present := started["progress_policy"]; present {
				t.Fatalf("progress_policy unexpectedly present: %v", started["progress_policy"])
			}
		})
	}
}
