package service

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func newNoProgressHandoffServiceFixture(t *testing.T) (*TaskService, *testutil.Fixture, *pgxpool.Pool, string, string) {
	t.Helper()
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	fx.UserID = fx.User(t, "handoff service", "handoff-service-"+suffix+"@example.test")
	fx.WorkspaceID = fx.Workspace(t, "handoff service", "handoff-service-"+suffix)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	runtimeID := fx.Runtime(t, "handoff service runtime")
	agentID := fx.Agent(t, "handoff service agent", runtimeID)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	return svc, fx, pool, runtimeID, agentID
}

func newNoProgressHandoffTask(t *testing.T, fx *testutil.Fixture, runtimeID, agentID, label string) (taskID, issueID string) {
	t.Helper()
	issueID = fx.Issue(t, label)
	fx.Cleanup(t, "DELETE FROM comment WHERE issue_id = $1", issueID)
	taskID = fx.Task(t, agentID, testutil.Cols{
		"issue_id":   issueID,
		"runtime_id": runtimeID,
		"status":     "running",
		"started_at": testutil.Raw("now()"),
	})
	return taskID, issueID
}

func readNoProgressHandoffs(t *testing.T, pool *pgxpool.Pool, issueID string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT content FROM comment
		WHERE issue_id = $1 AND deleted_at IS NULL
		  AND author_type = 'agent' AND type = 'system'
		  AND content LIKE 'no progress guard:%'
		ORDER BY created_at ASC, id ASC
	`, issueID)
	if err != nil {
		t.Fatalf("query handoff comments: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatalf("scan handoff comment: %v", err)
		}
		out = append(out, content)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate handoff comments: %v", err)
	}
	return out
}

const serviceDaemonHandoff = "no progress guard: trigger=hard_ceiling stopped by no-progress guard; grace=15m0s max_strikes=3 max_checkpoint_extensions=0 extensions_used=0 strikes=3 hard_ceiling=45m0s; checkpoint_status: none; no valid checkpoint recorded\n\n" + progressguard.ResumeHint

const serviceServerHandoff = "no progress guard: trigger=hard_ceiling stopped by no-progress guard; grace=15m0s max_strikes=3 max_checkpoint_extensions=0 extensions_used=0 strikes=0 hard_ceiling=45m0s segment_start=2026-01-01T00:00:00Z last_effective_progress_at=2026-01-01T00:30:00Z; checkpoint_status: none; no valid checkpoint recorded; " + progressguard.ServerBackstopPendingMarker + "\n\n" + progressguard.ResumeHint

// The server backstop and the daemon's local hard ceiling can report at the
// same time. Whichever transaction commits first, the issue must end with
// exactly one handoff comment carrying the daemon summary.
func TestNoProgressHandoffCancelFailRace(t *testing.T) {
	svc, fx, pool, runtimeID, agentID := newNoProgressHandoffServiceFixture(t)
	ctx := context.Background()

	for i := 0; i < 12; i++ {
		taskID, issueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, fmt.Sprintf("cancel fail race %d", i))
		start := make(chan struct{})
		var wg sync.WaitGroup
		var cancelErr, failErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			if _, cancelErr = svc.CancelTaskWithNoProgressHandoff(ctx, util.MustParseUUID(taskID), "server backstop stop", serviceServerHandoff); cancelErr == nil {
				_, cancelErr = svc.EnsureNoProgressHandoffComment(ctx, util.MustParseUUID(taskID), serviceServerHandoff, false)
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			_, _, failErr = svc.FailTaskWithTransition(ctx, util.MustParseUUID(taskID), protocol.TaskFailRequest{
				Error:         serviceDaemonHandoff,
				FailureReason: taskfailure.ReasonNoProgressTimeout.String(),
			})
		}()
		close(start)
		wg.Wait()
		if cancelErr != nil || failErr != nil {
			t.Fatalf("race %d errors: cancel=%v fail=%v", i, cancelErr, failErr)
		}
		handoffs := readNoProgressHandoffs(t, pool, issueID)
		if len(handoffs) != 1 {
			t.Fatalf("race %d handoff count = %d, want 1: %+v", i, len(handoffs), handoffs)
		}
		if handoffs[0] != serviceDaemonHandoff {
			t.Fatalf("race %d final handoff = %q, want daemon summary %q", i, handoffs[0], serviceDaemonHandoff)
		}
	}
}

func TestNoProgressHandoffDuplicateFailRace(t *testing.T) {
	svc, fx, pool, runtimeID, agentID := newNoProgressHandoffServiceFixture(t)
	ctx := context.Background()

	for i := 0; i < 8; i++ {
		taskID, issueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, fmt.Sprintf("duplicate fail race %d", i))
		start := make(chan struct{})
		var wg sync.WaitGroup
		transitioned := make([]bool, 2)
		errs := make([]error, 2)
		for worker := 0; worker < 2; worker++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				_, transitioned[idx], errs[idx] = svc.FailTaskWithTransition(ctx, util.MustParseUUID(taskID), protocol.TaskFailRequest{
					Error:         serviceDaemonHandoff,
					FailureReason: taskfailure.ReasonNoProgressTimeout.String(),
				})
			}(worker)
		}
		close(start)
		wg.Wait()
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("duplicate race %d errors: %v, %v", i, errs[0], errs[1])
		}
		if transitioned[0] == transitioned[1] {
			t.Fatalf("duplicate race %d transitions = %v, want exactly one", i, transitioned)
		}
		handoffs := readNoProgressHandoffs(t, pool, issueID)
		if len(handoffs) != 1 || handoffs[0] != serviceDaemonHandoff {
			t.Fatalf("duplicate race %d handoffs = %+v, want one daemon summary", i, handoffs)
		}
	}
}

func TestNoProgressHandoffEnsureNormalizesAndSkipsOtherReasons(t *testing.T) {
	svc, fx, pool, runtimeID, agentID := newNoProgressHandoffServiceFixture(t)
	ctx := context.Background()

	// A running task is not terminal yet: ensure is a no-op.
	runningID, runningIssueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, "ensure running")
	if _, err := svc.EnsureNoProgressHandoffComment(ctx, util.MustParseUUID(runningID), serviceDaemonHandoff, true); err != nil {
		t.Fatalf("ensure on running task: %v", err)
	}
	if got := readNoProgressHandoffs(t, pool, runningIssueID); len(got) != 0 {
		t.Fatalf("running task got handoff: %+v", got)
	}

	// Non-no-progress cancellation reasons never accept a handoff.
	otherID, otherIssueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, "ensure other reason")
	if _, err := svc.CancelTaskWithReason(ctx, util.MustParseUUID(otherID), "token budget exhausted", "token_budget"); err != nil {
		t.Fatalf("cancel token budget: %v", err)
	}
	if _, err := svc.EnsureNoProgressHandoffComment(ctx, util.MustParseUUID(otherID), serviceDaemonHandoff, true); err != nil {
		t.Fatalf("ensure on other reason: %v", err)
	}
	if got := readNoProgressHandoffs(t, pool, otherIssueID); len(got) != 0 {
		t.Fatalf("other cancellation reason got handoff: %+v", got)
	}

	// A raw daemon summary is bounded, prefixed and given the resume hint;
	// the placeholder is upgraded in place, and replays leave it alone.
	taskID, issueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, "ensure normalize")
	if _, err := svc.CancelTaskWithNoProgressHandoff(ctx, util.MustParseUUID(taskID), "server backstop stop", serviceServerHandoff); err != nil {
		t.Fatalf("server cancel: %v", err)
	}
	raw := "daemon summary " + strings.Repeat("é", 5000)
	if _, err := svc.EnsureNoProgressHandoffComment(ctx, util.MustParseUUID(taskID), raw, true); err != nil {
		t.Fatalf("ensure raw daemon handoff: %v", err)
	}
	got := readNoProgressHandoffs(t, pool, issueID)
	if len(got) != 1 {
		t.Fatalf("normalized handoff count = %d, want 1", len(got))
	}
	if len(got[0]) > progressguard.MaxHandoffBytes || !utf8.ValidString(got[0]) || !strings.HasPrefix(got[0], "no progress guard:") || !strings.HasSuffix(got[0], progressguard.ResumeHint) {
		t.Fatalf("normalized handoff invalid: len=%d valid=%v prefix=%v suffix=%v", len(got[0]), utf8.ValidString(got[0]), strings.HasPrefix(got[0], "no progress guard:"), strings.HasSuffix(got[0], progressguard.ResumeHint))
	}
	if strings.Contains(got[0], progressguard.ServerBackstopPendingMarker) {
		t.Fatalf("upgraded handoff still contains pending marker: %q", got[0])
	}
	if _, err := svc.EnsureNoProgressHandoffComment(ctx, util.MustParseUUID(taskID), serviceDaemonHandoff, true); err != nil {
		t.Fatalf("replay ensure: %v", err)
	}
	if replay := readNoProgressHandoffs(t, pool, issueID); len(replay) != 1 || replay[0] != got[0] {
		t.Fatalf("replay changed handoff: %+v", replay)
	}
}
