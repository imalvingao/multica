package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

type noProgressHandoffComment struct {
	ID           string
	Content      string
	AuthorType   string
	AuthorID     string
	Type         string
	SourceTaskID string
	Revision     int64
	UpdatedAt    time.Time
}

func listNoProgressHandoffComments(t *testing.T, issueID string) []noProgressHandoffComment {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT id::text, content, author_type, author_id::text, type, source_task_id::text, revision, updated_at
		FROM comment
		WHERE issue_id = $1 AND deleted_at IS NULL
		ORDER BY created_at ASC, id ASC
	`, issueID)
	if err != nil {
		t.Fatalf("list comments: %v", err)
	}
	defer rows.Close()
	var out []noProgressHandoffComment
	for rows.Next() {
		var row noProgressHandoffComment
		if err := rows.Scan(&row.ID, &row.Content, &row.AuthorType, &row.AuthorID, &row.Type, &row.SourceTaskID, &row.Revision, &row.UpdatedAt); err != nil {
			t.Fatalf("scan comment: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate comments: %v", err)
	}
	return out
}

func handoffComments(t *testing.T, issueID string) []noProgressHandoffComment {
	t.Helper()
	var out []noProgressHandoffComment
	for _, c := range listNoProgressHandoffComments(t, issueID) {
		if strings.HasPrefix(c.Content, "no progress guard:") {
			out = append(out, c)
		}
	}
	return out
}

func taskIssueAndAgent(t *testing.T, h *Handler, taskID string) (issueID, agentID string) {
	t.Helper()
	task, err := h.Queries.GetAgentTask(context.Background(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	return uuidToString(task.IssueID), uuidToString(task.AgentID)
}

func staleNoProgressUsage(now time.Time) map[string]any {
	return map[string]any{
		"usage":                      []TaskUsagePayload{{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 42}},
		"snapshot":                   true,
		"last_progress_at":           now.Add(-45 * time.Minute).Add(-30 * time.Second).Format(time.RFC3339Nano),
		"last_effective_progress_at": now.Add(-10 * time.Minute).Format(time.RFC3339Nano),
	}
}

func daemonNoProgressHandoff(trigger string) string {
	return "no progress guard: trigger=" + trigger + ` stopped by no-progress guard; grace=15m0s max_strikes=3 max_checkpoint_extensions=0 extensions_used=0 strikes=3 hard_ceiling=45m0s; ` +
		"checkpoint_status: accepted; last_checkpoint_at: 2026-01-01T00:00:00Z; summary: daemon handoff summary\n\n" + progressguard.ResumeHint
}

func assertBoundedNoCheckpointHandoff(t *testing.T, content string) {
	t.Helper()
	if len(content) > progressguard.MaxHandoffBytes {
		t.Fatalf("handoff is %d bytes, want <= %d", len(content), progressguard.MaxHandoffBytes)
	}
	if !utf8.ValidString(content) {
		t.Fatal("handoff is not valid UTF-8")
	}
	if !strings.HasPrefix(content, "no progress guard:") {
		t.Fatalf("handoff missing prefix: %q", content)
	}
	if !strings.HasSuffix(content, progressguard.ResumeHint) {
		t.Fatalf("handoff missing resume hint: %q", content)
	}
	for _, want := range []string{"no valid checkpoint recorded", "checkpoint_status: none", progressguard.ServerBackstopPendingMarker} {
		if !strings.Contains(content, want) {
			t.Errorf("handoff missing %q: %q", want, content)
		}
	}
}

func TestReportTaskUsageNoProgressBackstopPublishesHandoffOnce(t *testing.T) {
	h := newNoProgressTestHandler(t, 15*time.Minute, 0)
	taskID := newNoProgressTestTask(t, "backstop handoff")
	issueID, agentID := taskIssueAndAgent(t, h, taskID)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)

	postUsageBody(t, h, taskID, staleNoProgressUsage(time.Now().UTC()))
	status, reason, message := taskStatusReasonMessage(t, h, taskID)
	if status != "cancelled" || reason != taskfailure.ReasonNoProgressTimeout.String() {
		t.Fatalf("status=%q reason=%q message=%q, want cancelled/%s", status, reason, message, taskfailure.ReasonNoProgressTimeout)
	}
	if !strings.Contains(message, "trigger=hard_ceiling") {
		t.Fatalf("cancellation message = %q, want hard_ceiling", message)
	}

	comments := handoffComments(t, issueID)
	if len(comments) != 1 {
		t.Fatalf("handoff comments = %d, want 1", len(comments))
	}
	first := comments[0]
	assertBoundedNoCheckpointHandoff(t, first.Content)
	if first.AuthorType != "agent" || first.AuthorID != agentID || first.Type != "system" || first.SourceTaskID != taskID {
		t.Fatalf("handoff metadata = type:%q author:%q/%q source:%q; want agent/%s system %s", first.AuthorType, first.AuthorType, first.AuthorID, first.SourceTaskID, agentID, taskID)
	}

	// A replay of the usage report must not publish a second handoff or edit
	// the existing one.
	postUsageBody(t, h, taskID, staleNoProgressUsage(time.Now().UTC()))
	comments = handoffComments(t, issueID)
	if len(comments) != 1 || comments[0].ID != first.ID || comments[0].Revision != first.Revision || comments[0].Content != first.Content {
		t.Fatalf("replayed report changed handoff: before=%+v after=%+v", first, comments)
	}
}

func TestNoProgressHandoffIgnoresOtherCancellationReasons(t *testing.T) {
	ctx := context.Background()
	h := newNoProgressTestHandler(t, 15*time.Minute, 0)

	t.Run("server token budget cancellation", func(t *testing.T) {
		taskID := newNoProgressTestTask(t, "budget cancel handoff")
		issueID, _ := taskIssueAndAgent(t, h, taskID)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
		if _, err := h.TaskService.CancelTaskWithReason(ctx, parseUUID(taskID), "token budget exhausted", "token_budget"); err != nil {
			t.Fatalf("cancel token budget: %v", err)
		}
		if _, err := h.TaskService.EnsureNoProgressHandoffComment(ctx, parseUUID(taskID), daemonNoProgressHandoff("hard_ceiling"), true); err != nil {
			t.Fatalf("ensure handoff: %v", err)
		}
		req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/cancel-ack", map[string]any{
			"failure_reason": "token_budget",
			"handoff":        daemonNoProgressHandoff("hard_ceiling"),
		}), "taskId", taskID)
		testutil.Call(t, h.AckTaskCancelled, req).Want(http.StatusOK)
		if got := handoffComments(t, issueID); len(got) != 0 {
			t.Fatalf("token budget cancellation published handoff: %+v", got)
		}
	})

	t.Run("generic failure keeps ordinary comment", func(t *testing.T) {
		taskID := newNoProgressTestTask(t, "generic fail handoff")
		issueID, _ := taskIssueAndAgent(t, h, taskID)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
		req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/fail", map[string]any{
			"error":          "agent crashed unexpectedly",
			"failure_reason": "agent_error",
		}), "taskId", taskID)
		testutil.Call(t, h.FailTask, req).Want(http.StatusOK)
		if got := handoffComments(t, issueID); len(got) != 0 {
			t.Fatalf("generic failure published handoff: %+v", got)
		}
		comments := listNoProgressHandoffComments(t, issueID)
		var ordinary int
		var receipt int
		for _, c := range comments {
			switch {
			case c.Content == "agent crashed unexpectedly":
				ordinary++
			case strings.HasPrefix(c.Content, "terminal recovery receipt:"):
				receipt++
			}
		}
		if len(comments) != 2 || ordinary != 1 || receipt != 1 {
			t.Fatalf("generic failure comments = %+v, want one ordinary failure comment plus terminal recovery receipt", comments)
		}
	})
}

func TestAckTaskCancelledNoProgressHandoffUpgradesPlaceholder(t *testing.T) {
	ctx := context.Background()
	h := newNoProgressTestHandler(t, 15*time.Minute, 0)
	taskID := newNoProgressTestTask(t, "ack upgrade handoff")
	issueID, _ := taskIssueAndAgent(t, h, taskID)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)

	// Server backstop wins the cancel and writes the placeholder.
	postUsageBody(t, h, taskID, staleNoProgressUsage(time.Now().UTC()))
	before := handoffComments(t, issueID)
	if len(before) != 1 {
		t.Fatalf("placeholder comments = %d, want 1", len(before))
	}
	if !strings.Contains(before[0].Content, progressguard.ServerBackstopPendingMarker) {
		t.Fatalf("server handoff missing pending marker: %q", before[0].Content)
	}

	daemonHandoff := daemonNoProgressHandoff("hard_ceiling")
	req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/cancel-ack", map[string]any{
		"failure_reason": taskfailure.ReasonNoProgressTimeout.String(),
		"handoff":        daemonHandoff,
	}), "taskId", taskID)
	testutil.Call(t, h.AckTaskCancelled, req).Want(http.StatusOK)

	after := handoffComments(t, issueID)
	if len(after) != 1 {
		t.Fatalf("upgraded handoff comments = %d, want 1", len(after))
	}
	got := after[0]
	if got.ID != before[0].ID {
		t.Fatalf("upgrade created a new comment: before=%s after=%s", before[0].ID, got.ID)
	}
	if got.Content != daemonHandoff {
		t.Fatalf("upgraded content = %q, want %q", got.Content, daemonHandoff)
	}
	if got.Revision <= before[0].Revision || !got.UpdatedAt.After(before[0].UpdatedAt) {
		t.Fatalf("upgrade did not advance version: before=%+v after=%+v", before[0], got)
	}

	// A replayed daemon handoff must not overwrite the already-upgraded row.
	replay := daemonNoProgressHandoff("no_progress")
	req = withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/cancel-ack", map[string]any{
		"failure_reason": taskfailure.ReasonNoProgressTimeout.String(),
		"handoff":        replay,
	}), "taskId", taskID)
	testutil.Call(t, h.AckTaskCancelled, req).Want(http.StatusOK)
	if replayComments := handoffComments(t, issueID); len(replayComments) != 1 || replayComments[0].Content != daemonHandoff || replayComments[0].Revision != got.Revision {
		t.Fatalf("replayed ack changed handoff: %+v", replayComments)
	}

	// The handler enforces the byte bound and resume hint even when a daemon
	// sends an oversized summary without the trailing hint.
	largeTaskID := newNoProgressTestTask(t, "ack bounded handoff")
	largeIssueID, _ := taskIssueAndAgent(t, h, largeTaskID)
	dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", largeIssueID)
	postUsageBody(t, h, largeTaskID, staleNoProgressUsage(time.Now().UTC()))
	oversized := "no progress guard: trigger=hard_ceiling " + strings.Repeat("é", 5000)
	req = withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+largeTaskID+"/cancel-ack", map[string]any{
		"failure_reason": taskfailure.ReasonNoProgressTimeout.String(),
		"handoff":        oversized,
	}), "taskId", largeTaskID)
	testutil.Call(t, h.AckTaskCancelled, req).Want(http.StatusOK)
	bounded := handoffComments(t, largeIssueID)
	if len(bounded) != 1 {
		t.Fatalf("bounded handoff comments = %d, want 1", len(bounded))
	}
	if len(bounded[0].Content) > progressguard.MaxHandoffBytes || !utf8.ValidString(bounded[0].Content) || !strings.HasSuffix(bounded[0].Content, progressguard.ResumeHint) {
		t.Fatalf("oversized handoff was not bounded with valid UTF-8 and resume hint: len=%d suffix_ok=%v", len(bounded[0].Content), strings.HasSuffix(bounded[0].Content, progressguard.ResumeHint))
	}
	if _, err := h.Queries.GetAgentTask(ctx, parseUUID(largeTaskID)); err != nil {
		t.Fatalf("get large task: %v", err)
	}
}

func TestFailTaskNoProgressHandoffRaceOrders(t *testing.T) {
	ctx := context.Background()
	h := newNoProgressTestHandler(t, 15*time.Minute, 0)
	serverHandoff := "no progress guard: trigger=no_progress stopped by server; server backstop summary; daemon handoff pending\n\n" + progressguard.ResumeHint
	daemonHandoff := daemonNoProgressHandoff("hard_ceiling")

	failWithHandoff := func(t *testing.T, taskID, handoff string) {
		t.Helper()
		req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/fail", map[string]any{
			"error":          handoff,
			"failure_reason": taskfailure.ReasonNoProgressTimeout.String(),
		}), "taskId", taskID)
		testutil.Call(t, h.FailTask, req).Want(http.StatusOK)
	}

	t.Run("daemon first then server backstop", func(t *testing.T) {
		taskID := newNoProgressTestTask(t, "daemon first handoff")
		issueID, _ := taskIssueAndAgent(t, h, taskID)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
		failWithHandoff(t, taskID, daemonHandoff)
		failWithHandoff(t, taskID, daemonHandoff)
		// The server's later cancel+ensure cannot replace the daemon handoff.
		if _, err := h.TaskService.CancelTaskWithNoProgressHandoff(ctx, parseUUID(taskID), "server stop", serverHandoff); err != nil {
			t.Fatalf("cancel after daemon failure: %v", err)
		}
		if _, err := h.TaskService.EnsureNoProgressHandoffComment(ctx, parseUUID(taskID), serverHandoff, false); err != nil {
			t.Fatalf("ensure after daemon failure: %v", err)
		}
		got := handoffComments(t, issueID)
		if len(got) != 1 || got[0].Content != daemonHandoff {
			t.Fatalf("daemon-first final handoff = %+v, want one daemon handoff", got)
		}
	})

	t.Run("server first then daemon result", func(t *testing.T) {
		taskID := newNoProgressTestTask(t, "server first handoff")
		issueID, _ := taskIssueAndAgent(t, h, taskID)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
		if _, err := h.TaskService.CancelTaskWithNoProgressHandoff(ctx, parseUUID(taskID), "server stop", serverHandoff); err != nil {
			t.Fatalf("server cancel: %v", err)
		}
		before := handoffComments(t, issueID)
		if len(before) != 1 {
			t.Fatalf("server placeholder comments = %d, want 1", len(before))
		}
		failWithHandoff(t, taskID, daemonHandoff)
		after := handoffComments(t, issueID)
		if len(after) != 1 || after[0].ID != before[0].ID || after[0].Content != daemonHandoff {
			t.Fatalf("server-first final handoff = %+v, want upgraded daemon handoff", after)
		}
	})

	t.Run("generic daemon failure does not overwrite no-progress handoff", func(t *testing.T) {
		taskID := newNoProgressTestTask(t, "generic after server handoff")
		issueID, _ := taskIssueAndAgent(t, h, taskID)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
		if _, err := h.TaskService.CancelTaskWithNoProgressHandoff(ctx, parseUUID(taskID), "server stop", serverHandoff); err != nil {
			t.Fatalf("server cancel: %v", err)
		}
		req := withURLParam(newOwnerDaemonRequest("POST", "/api/daemon/tasks/"+taskID+"/fail", map[string]any{
			"error":          "late generic failure",
			"failure_reason": "agent_error",
		}), "taskId", taskID)
		testutil.Call(t, h.FailTask, req).Want(http.StatusOK)
		got := handoffComments(t, issueID)
		if len(got) != 1 || got[0].Content != serverHandoff {
			t.Fatalf("generic race changed handoff: %+v", got)
		}
	})
}

func TestGetTaskStatusReturnsNoProgressState(t *testing.T) {
	h := newNoProgressTestHandler(t, 15*time.Minute, 0)
	agentID := dbfx.Agent(t, "status handoff agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     testRuntimeID,
		"status":         "cancelled",
		"failure_reason": taskfailure.ReasonNoProgressTimeout.String(),
		"error":          "task stopped: no progress guard trigger=hard_ceiling; last_effective_progress_at=2026-01-01T00:00:00Z",
		"completed_at":   testutil.Raw("now()"),
	})
	req := withURLParam(newOwnerDaemonRequest("GET", "/api/daemon/tasks/"+taskID+"/status", nil), "taskId", taskID)
	w := testutil.Call(t, h.GetTaskStatus, req).Want(http.StatusOK)
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode status response: %v (%s)", err, w.Body.String())
	}
	if resp["status"] != "cancelled" || resp["failure_reason"] != taskfailure.ReasonNoProgressTimeout.String() || resp["progress_trigger"] != progressguard.TriggerHardCeiling {
		t.Fatalf("status response = %v, want cancelled/no_progress_timeout/hard_ceiling", resp)
	}

	otherTaskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     testRuntimeID,
		"status":         "failed",
		"failure_reason": "agent_error",
		"error":          "boom trigger=hard_ceiling",
		"completed_at":   testutil.Raw("now()"),
	})
	req = withURLParam(newOwnerDaemonRequest("GET", "/api/daemon/tasks/"+otherTaskID+"/status", nil), "taskId", otherTaskID)
	w = testutil.Call(t, h.GetTaskStatus, req).Want(http.StatusOK)
	resp = nil
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode other status response: %v", err)
	}
	if resp["status"] != "failed" || resp["failure_reason"] != "agent_error" || resp["progress_trigger"] != "" {
		t.Fatalf("other status response = %v", resp)
	}
}
