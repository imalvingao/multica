package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

type daemonCallRecorder struct {
	mu       sync.Mutex
	acks     []map[string]any
	fails    []map[string]any
	complete []map[string]any
	status   []map[string]any
}

func (r *daemonCallRecorder) record(path string, body []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var payload map[string]any
	if len(body) > 0 {
		_ = json.Unmarshal(body, &payload)
	}
	switch {
	case strings.HasSuffix(path, "/cancel-ack"):
		r.acks = append(r.acks, payload)
	case strings.HasSuffix(path, "/fail"):
		r.fails = append(r.fails, payload)
	case strings.HasSuffix(path, "/complete"):
		r.complete = append(r.complete, payload)
	}
}

func (r *daemonCallRecorder) snapshot() (acks, fails, complete []map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]map[string]any(nil), r.acks...), append([]map[string]any(nil), r.fails...), append([]map[string]any(nil), r.complete...)
}

func newHandoffTestDaemon(url string, poll time.Duration) *Daemon {
	return &Daemon{
		cfg:                Config{AgentProgressGrace: 15 * time.Minute},
		client:             NewClient(url),
		logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		workspaces:         make(map[string]*workspaceState),
		runtimeIndex:       map[string]Runtime{"rt-1": {ID: "rt-1", Provider: "claude"}},
		cancelPollInterval: poll,
	}
}

func configureTestProgress(runCtx context.Context) *runProgress {
	progress := runProgressFromContext(runCtx)
	if progress == nil {
		return nil
	}
	progress.configure(progressguard.DefaultPolicy(15*time.Minute), "", false)
	progress.recordToolUse("Bash", "call-1", map[string]any{"command": "ls"}, progress.runStartAwake+time.Minute, progress.runStartWall.Add(time.Minute))
	return progress
}

func forceLocalHardCeiling(progress *runProgress) {
	for at := time.Minute; at <= 45*time.Minute; at += time.Minute {
		if result := progress.tick(progress.runStartAwake+at, progress.runStartWall.Add(at)); result.Cancel {
			return
		}
	}
}

func assertNoCheckpointDaemonHandoff(t *testing.T, handoff string) {
	t.Helper()
	if handoff == "" {
		t.Fatal("handoff is empty")
	}
	if len(handoff) > progressguard.MaxHandoffBytes || !utf8.ValidString(handoff) {
		t.Fatalf("handoff is not bounded valid UTF-8: len=%d", len(handoff))
	}
	if !strings.HasPrefix(handoff, "no progress guard:") {
		t.Fatalf("handoff missing prefix: %q", handoff)
	}
	if !strings.HasSuffix(handoff, progressguard.ResumeHint) {
		t.Fatalf("handoff missing resume hint: %q", handoff)
	}
	for _, want := range []string{"no valid checkpoint recorded", "checkpoint_status: none", "recent_tools: Bash", "tool_call_count: 1"} {
		if !strings.Contains(handoff, want) {
			t.Errorf("handoff missing %q:\n%s", want, handoff)
		}
	}
}

func TestRunProgressCancellationHandoffWithoutLocalCancel(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.DefaultPolicy(15 * time.Minute)
	p := newTestProgress(t, policy, workDir)
	p.recordToolUse("Bash", "ls-1", map[string]any{"command": "ls"}, time.Minute, testWallBase)
	p.recordToolUse("Read", "read-1", map[string]any{"file_path": "README.md"}, 2*time.Minute, testWallBase)
	_, _ = tickEveryMinute(t, p, 0, 5*time.Minute)
	strikesBefore := p.strikes
	segmentBefore := p.segmentStartWall

	handoff := p.cancellationHandoff(progressguard.TriggerHardCeiling)
	if handoff == "" {
		t.Fatal("cancellationHandoff returned empty")
	}
	if len(handoff) > progressguard.MaxHandoffBytes || !utf8.ValidString(handoff) {
		t.Fatalf("handoff is not bounded valid UTF-8: len=%d", len(handoff))
	}
	for _, want := range []string{
		"trigger=hard_ceiling",
		"no valid checkpoint recorded",
		"checkpoint_status: none",
		"recent_tools: Bash, Read",
		"tool_call_count: 2",
		progressguard.ResumeHint,
	} {
		if !strings.Contains(handoff, want) {
			t.Errorf("handoff missing %q:\n%s", want, handoff)
		}
	}
	if p.cancelTrigger() != "" || p.handoffText() != "" || p.cancelSnapshot != nil {
		t.Fatal("cancellationHandoff mutated runProgress cancel state")
	}
	if p.strikes != strikesBefore || !p.segmentStartWall.Equal(segmentBefore) {
		t.Fatalf("cancellationHandoff mutated timer state: strikes %d->%d segment %s->%s", strikesBefore, p.strikes, segmentBefore, p.segmentStartWall)
	}
	if got := p.cancellationHandoff(""); !strings.Contains(got, "trigger=no_progress") {
		t.Fatalf("empty trigger defaulted to %q", got)
	}

	// Accepted checkpoint data is included even though the local guard never
	// cancelled. checkpointFields timestamps are static; pin them to the run.
	fields := checkpointFields()
	fields["updated_at"] = testWallBase.Add(10 * time.Minute).Format(time.RFC3339)
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	if result := tickAt(p, 11*time.Minute); !hasEvent(result, "checkpoint_accepted") {
		t.Fatalf("checkpoint not accepted: %v", eventMessages(result))
	}
	withCheckpoint := p.cancellationHandoff(progressguard.TriggerHardCeiling)
	if !strings.Contains(withCheckpoint, "status: in_progress") || !strings.Contains(withCheckpoint, "Completed API audit") || !strings.HasSuffix(withCheckpoint, progressguard.ResumeHint) {
		t.Fatalf("checkpoint handoff missing accepted details:\n%s", withCheckpoint)
	}
	if len(withCheckpoint) > progressguard.MaxHandoffBytes || p.cancelTrigger() != "" {
		t.Fatalf("checkpoint handoff invalid: len=%d trigger=%q", len(withCheckpoint), p.cancelTrigger())
	}

	if disabled := newTestProgress(t, progressguard.Policy{Grace: 0, MaxStrikes: 3}, workDir); disabled.cancellationHandoff("hard_ceiling") != "" {
		t.Fatal("zero-grace progress produced a handoff")
	}
	var nilProgress *runProgress
	if nilProgress.cancellationHandoff("hard_ceiling") != "" {
		t.Fatal("nil progress produced a handoff")
	}
}

func TestNoProgressHandoffForCancelUnits(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.DefaultPolicy(15 * time.Minute)
	p := newTestProgress(t, policy, workDir)
	p.recordToolUse("Bash", "ls-1", map[string]any{"command": "ls"}, time.Minute, testWallBase)

	// Server first: trigger and no-progress reason come from the status
	// payload, and the handoff is built from the live local checkpoint state.
	handoff := noProgressHandoffForCancel(TaskStatusState{
		Status:          "cancelled",
		FailureReason:   taskfailure.ReasonNoProgressTimeout.String(),
		ProgressTrigger: progressguard.TriggerHardCeiling,
	}, nil, p, TaskResult{Status: "aborted"})
	if !strings.Contains(handoff, "trigger=hard_ceiling") {
		t.Fatalf("server-first handoff missing hard_ceiling trigger:\n%s", handoff)
	}
	assertNoCheckpointDaemonHandoff(t, handoff)

	// Missing server trigger falls back to local trigger, then no_progress.
	if got := noProgressHandoffForCancel(TaskStatusState{
		Status:        "cancelled",
		FailureReason: taskfailure.ReasonNoProgressTimeout.String(),
	}, nil, p, TaskResult{Status: "aborted"}); !strings.Contains(got, "trigger=no_progress") {
		t.Fatalf("default trigger handoff = %q", got)
	}

	// Other cancellation reasons never get a handoff, even when the local
	// guard has already fired or the result carries a handoff comment.
	local := newTestProgress(t, policy, workDir)
	local.recordToolUse("Bash", "ls-2", map[string]any{"command": "ls"}, time.Minute, testWallBase)
	_, cancel := tickEveryMinute(t, local, 0, 46*time.Minute)
	if cancel == nil || !cancel.Cancel {
		t.Fatal("local guard did not cancel")
	}
	if got := noProgressHandoffForCancel(TaskStatusState{
		Status:        "cancelled",
		FailureReason: "token_budget",
	}, nil, local, TaskResult{Status: "aborted", FailureReason: taskfailure.ReasonNoProgressTimeout.String(), Comment: local.handoffText()}); got != "" {
		t.Fatalf("non-no-progress cancellation got handoff: %q", got)
	}
	if got := noProgressHandoffForCancel(TaskStatusState{Status: "cancelled"}, nil, local, TaskResult{Status: "aborted"}); got != "" {
		t.Fatalf("plain cancellation got handoff: %q", got)
	}

	// Local guard fires at hard ceiling; the handoff uses its recorded trigger.
	localHandoff := noProgressHandoffForCancel(TaskStatusState{
		Status:        "cancelled",
		FailureReason: taskfailure.ReasonNoProgressTimeout.String(),
	}, nil, local, TaskResult{Status: "aborted"})
	if !strings.Contains(localHandoff, "trigger=hard_ceiling") || !strings.HasSuffix(localHandoff, progressguard.ResumeHint) {
		t.Fatalf("local-trigger handoff = %q", localHandoff)
	}

	// A failed status lookup only trusts the local no-progress outcome.
	lookupErr := context.DeadlineExceeded
	if got := noProgressHandoffForCancel(TaskStatusState{}, lookupErr, p, TaskResult{Status: "aborted"}); got != "" {
		t.Fatalf("lookup error without local guard produced handoff: %q", got)
	}
	localResult := TaskResult{Status: "aborted", FailureReason: taskfailure.ReasonNoProgressTimeout.String(), Comment: "no progress guard: trigger=hard_ceiling local summary"}
	got := noProgressHandoffForCancel(TaskStatusState{}, lookupErr, nil, localResult)
	if !strings.Contains(got, "local summary") || !strings.HasSuffix(got, progressguard.ResumeHint) {
		t.Fatalf("lookup error local fallback = %q", got)
	}
	if got := noProgressHandoffForCancel(TaskStatusState{}, lookupErr, local, TaskResult{Status: "aborted"}); !strings.Contains(got, "trigger=hard_ceiling") || !strings.HasSuffix(got, progressguard.ResumeHint) {
		t.Fatalf("lookup error local guard handoff = %q", got)
	}
}

func TestBoundedLocalNoProgressHandoff(t *testing.T) {
	if got := boundedLocalNoProgressHandoff("ordinary failure"); got != "" {
		t.Fatalf("ordinary failure produced handoff: %q", got)
	}
	short := "no progress guard: trigger=hard_ceiling short"
	got := boundedLocalNoProgressHandoff(short)
	if got != short+"\n\n"+progressguard.ResumeHint {
		t.Fatalf("short handoff = %q", got)
	}
	large := "no progress guard: trigger=hard_ceiling " + strings.Repeat("é", 5000)
	got = boundedLocalNoProgressHandoff(large)
	if len(got) > progressguard.MaxHandoffBytes || !utf8.ValidString(got) || !strings.HasSuffix(got, progressguard.ResumeHint) {
		t.Fatalf("large handoff invalid: len=%d valid=%v", len(got), utf8.ValidString(got))
	}
}

func TestClientGetTaskStateParsesProgressFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/new/"):
			_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"no_progress_timeout","progress_trigger":"hard_ceiling"}`))
		default:
			_, _ = w.Write([]byte(`{"status":"cancelled"}`))
		}
	}))
	t.Cleanup(srv.Close)
	client := NewClient(srv.URL)
	state, err := client.GetTaskState(context.Background(), "new")
	if err != nil {
		t.Fatalf("GetTaskState new: %v", err)
	}
	if state.Status != "cancelled" || state.FailureReason != taskfailure.ReasonNoProgressTimeout.String() || state.ProgressTrigger != progressguard.TriggerHardCeiling {
		t.Fatalf("new state = %+v", state)
	}
	old, err := client.GetTaskState(context.Background(), "old")
	if err != nil {
		t.Fatalf("GetTaskState old: %v", err)
	}
	if old.Status != "cancelled" || old.FailureReason != "" || old.ProgressTrigger != "" {
		t.Fatalf("old state = %+v", old)
	}
	status, err := client.GetTaskStatus(context.Background(), "new")
	if err != nil || status != "cancelled" {
		t.Fatalf("GetTaskStatus = %q/%v", status, err)
	}
}

func TestHandleTask_PollCancelSendsNoProgressHandoff(t *testing.T) {
	rec := &daemonCallRecorder{}
	runnerReady := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(r.URL.Path, body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/status"):
			<-runnerReady
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"no_progress_timeout","progress_trigger":"hard_ceiling"}`))
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	d := newHandoffTestDaemon(srv.URL, 10*time.Millisecond)
	d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		configureTestProgress(runCtx)
		close(runnerReady)
		<-runCtx.Done()
		return TaskResult{Status: "aborted"}, nil
	})
	task := Task{ID: "task-handoff-poll", RuntimeID: "rt-1", IssueID: "issue-handoff-poll", Agent: &AgentData{Name: "test-agent"}}
	d.handleTask(context.Background(), task, newTestTaskSlot(0))

	acks, fails, complete := rec.snapshot()
	if len(acks) != 1 {
		t.Fatalf("cancel-ack calls = %d, want 1", len(acks))
	}
	if len(fails) != 0 || len(complete) != 0 {
		t.Fatalf("cancelled run reported fail/complete: fails=%d complete=%d", len(fails), len(complete))
	}
	handoff, _ := acks[0]["handoff"].(string)
	assertNoCheckpointDaemonHandoff(t, handoff)
	if !strings.Contains(handoff, "trigger=hard_ceiling") {
		t.Fatalf("poll cancel handoff trigger missing:\n%s", handoff)
	}
}

func TestHandleTask_PostRunCancelHonorsNoProgressReason(t *testing.T) {
	for _, tc := range []struct {
		name        string
		status      string
		wantAck     bool
		wantHandoff bool
	}{
		{
			name:        "no_progress_timeout carries handoff",
			status:      `{"status":"cancelled","failure_reason":"no_progress_timeout","progress_trigger":"hard_ceiling"}`,
			wantAck:     true,
			wantHandoff: true,
		},
		{
			name:    "other cancellation reason omits handoff",
			status:  `{"status":"cancelled","failure_reason":"token_budget"}`,
			wantAck: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := &daemonCallRecorder{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				rec.record(r.URL.Path, body)
				if strings.HasSuffix(r.URL.Path, "/status") {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(tc.status))
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(srv.Close)

			d := newHandoffTestDaemon(srv.URL, time.Hour)
			d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
				configureTestProgress(runCtx)
				return TaskResult{Status: "completed"}, nil
			})
			task := Task{ID: "task-handoff-postrun", RuntimeID: "rt-1", IssueID: "issue-handoff-postrun", Agent: &AgentData{Name: "test-agent"}}
			d.handleTask(context.Background(), task, newTestTaskSlot(0))

			acks, fails, complete := rec.snapshot()
			if tc.wantAck && len(acks) != 1 {
				t.Fatalf("cancel-ack calls = %d, want 1", len(acks))
			}
			if len(fails) != 0 || len(complete) != 0 {
				t.Fatalf("server cancellation reported fail/complete: fails=%d complete=%d", len(fails), len(complete))
			}
			if tc.wantHandoff {
				handoff, _ := acks[0]["handoff"].(string)
				assertNoCheckpointDaemonHandoff(t, handoff)
				if !strings.Contains(handoff, "trigger=hard_ceiling") {
					t.Fatalf("post-run handoff trigger missing:\n%s", handoff)
				}
			} else if _, ok := acks[0]["handoff"]; ok {
				t.Fatalf("non-no-progress cancellation carried handoff: %v", acks[0])
			}
		})
	}
}

func TestHandleTask_LocalHardCeilingHandoffSurvivesRace(t *testing.T) {
	runLocalGuard := func(runCtx context.Context) TaskResult {
		progress := configureTestProgress(runCtx)
		forceLocalHardCeiling(progress)
		return TaskResult{
			Status:        "blocked",
			Comment:       progress.handoffText(),
			FailureReason: taskfailure.ReasonNoProgressTimeout.String(),
		}
	}

	t.Run("server still running reports fail with handoff", func(t *testing.T) {
		rec := &daemonCallRecorder{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			rec.record(r.URL.Path, body)
			if strings.HasSuffix(r.URL.Path, "/status") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"running"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		d := newHandoffTestDaemon(srv.URL, time.Hour)
		d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
			return runLocalGuard(runCtx), nil
		})
		task := Task{ID: "task-handoff-local-fail", RuntimeID: "rt-1", IssueID: "issue-handoff-local-fail", Agent: &AgentData{Name: "test-agent"}}
		d.handleTask(context.Background(), task, newTestTaskSlot(0))

		acks, fails, complete := rec.snapshot()
		if len(acks) != 0 || len(complete) != 0 || len(fails) != 1 {
			t.Fatalf("calls: ack=%d fail=%d complete=%d, want 0/1/0", len(acks), len(fails), len(complete))
		}
		if fails[0]["failure_reason"] != taskfailure.ReasonNoProgressTimeout.String() {
			t.Fatalf("fail failure_reason = %v", fails[0]["failure_reason"])
		}
		errorText, _ := fails[0]["error"].(string)
		assertNoCheckpointDaemonHandoff(t, errorText)
		if !strings.Contains(errorText, "trigger=hard_ceiling") {
			t.Fatalf("local fail handoff trigger missing:\n%s", errorText)
		}
	})

	t.Run("server no-progress cancel wins race sends handoff in ack", func(t *testing.T) {
		rec := &daemonCallRecorder{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			rec.record(r.URL.Path, body)
			if strings.HasSuffix(r.URL.Path, "/status") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"no_progress_timeout","progress_trigger":"hard_ceiling"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		d := newHandoffTestDaemon(srv.URL, time.Hour)
		d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
			return runLocalGuard(runCtx), nil
		})
		task := Task{ID: "task-handoff-local-race", RuntimeID: "rt-1", IssueID: "issue-handoff-local-race", Agent: &AgentData{Name: "test-agent"}}
		d.handleTask(context.Background(), task, newTestTaskSlot(0))

		acks, fails, complete := rec.snapshot()
		if len(acks) != 1 || len(fails) != 0 || len(complete) != 0 {
			t.Fatalf("calls: ack=%d fail=%d complete=%d, want 1/0/0", len(acks), len(fails), len(complete))
		}
		handoff, _ := acks[0]["handoff"].(string)
		assertNoCheckpointDaemonHandoff(t, handoff)
		if !strings.Contains(handoff, "trigger=hard_ceiling") {
			t.Fatalf("race ack handoff trigger missing:\n%s", handoff)
		}
	})

	t.Run("server other-reason cancel wins race omits handoff", func(t *testing.T) {
		rec := &daemonCallRecorder{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			rec.record(r.URL.Path, body)
			if strings.HasSuffix(r.URL.Path, "/status") {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"token_budget"}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		d := newHandoffTestDaemon(srv.URL, time.Hour)
		d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
			return runLocalGuard(runCtx), nil
		})
		task := Task{ID: "task-handoff-local-other", RuntimeID: "rt-1", IssueID: "issue-handoff-local-other", Agent: &AgentData{Name: "test-agent"}}
		d.handleTask(context.Background(), task, newTestTaskSlot(0))

		acks, fails, complete := rec.snapshot()
		if len(acks) != 1 || len(fails) != 0 || len(complete) != 0 {
			t.Fatalf("calls: ack=%d fail=%d complete=%d, want 1/0/0", len(acks), len(fails), len(complete))
		}
		if _, ok := acks[0]["handoff"]; ok {
			t.Fatalf("other-reason race carried handoff: %v", acks[0])
		}
	})
}
