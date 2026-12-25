package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// terminalRecoveryFixture is an isolated workspace + agent + issue graph for
// exercising the M2 terminal-recovery server flows against a real database.
// Every row belongs to this fixture's workspace and is removed by t.Cleanup.
type terminalRecoveryFixture struct {
	pool        *pgxpool.Pool
	svc         *TaskService
	workspaceID string
	ownerID     string
	runtimeID   string
	agentID     string
	issueID     string
	rootComment pgtype.UUID
}

func newTerminalRecoveryFixture(t *testing.T) *terminalRecoveryFixture {
	t.Helper()
	pool := newResolveOriginatorPool(t)
	workspaceID, userID, agentID, issueID := seedAttributionFixture(t, pool)
	ctx := context.Background()
	var runtimeID string
	if err := pool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID); err != nil {
		t.Fatalf("load fixture runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE issue SET status = 'in_progress' WHERE id = $1`, issueID); err != nil {
		t.Fatalf("activate fixture issue: %v", err)
	}
	f := &terminalRecoveryFixture{
		pool:        pool,
		svc:         NewTaskService(db.New(pool), pool, nil, events.New()),
		workspaceID: workspaceID,
		ownerID:     userID,
		runtimeID:   runtimeID,
		agentID:     agentID,
		issueID:     issueID,
	}
	f.rootComment = f.insertComment(t, f.issueID, "member", f.ownerID, "terminal recovery root trigger")
	return f
}

func nullableUUID(id pgtype.UUID) any {
	if !id.Valid {
		return nil
	}
	return util.UUIDToString(id)
}

func (f *terminalRecoveryFixture) insertComment(t *testing.T, issueID, authorType, authorID, content string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`, f.workspaceID, issueID, authorType, authorID, content).Scan(&id); err != nil {
		t.Fatalf("insert comment: %v", err)
	}
	return id
}

func (f *terminalRecoveryFixture) insertSystemComment(t *testing.T, issueID, content string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, type)
		VALUES ($1, $2, 'system', '00000000-0000-0000-0000-000000000000'::uuid, $3, 'system')
		RETURNING id`, f.workspaceID, issueID, content).Scan(&id); err != nil {
		t.Fatalf("insert system comment: %v", err)
	}
	return id
}

// insertResetCommentAfterTask writes a member reset confirmation whose
// created_at is strictly after the referenced task completed, independent of
// wall-clock resolution.
func (f *terminalRecoveryFixture) insertResetCommentAfterTask(t *testing.T, issueID, authorID string, afterTaskID pgtype.UUID, content string) pgtype.UUID {
	t.Helper()
	var id pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, created_at)
		SELECT $1, $2, 'member', $3, $4,
		       COALESCE((SELECT completed_at FROM agent_task_queue WHERE id = $5), now()) + interval '1 millisecond'
		RETURNING id`, f.workspaceID, issueID, authorID, content, nullableUUID(afterTaskID)).Scan(&id); err != nil {
		t.Fatalf("insert reset comment: %v", err)
	}
	return id
}

type terminalRecoveryTaskSeed struct {
	agentID             string
	status              string
	failureReason       string
	triggerCommentID    pgtype.UUID
	rerunOfTaskID       pgtype.UUID
	parentTaskID        pgtype.UUID
	delegatedFromTaskID pgtype.UUID
	evidenceKind        string
	evidenceRefID       pgtype.UUID
	resultJSON          string
	originatorID        string
	accountableID       string
	nullAttribution     bool
}

func (f *terminalRecoveryFixture) insertTask(t *testing.T, seed terminalRecoveryTaskSeed) pgtype.UUID {
	t.Helper()
	agentID := seed.agentID
	if agentID == "" {
		agentID = f.agentID
	}
	status := seed.status
	if status == "" {
		status = "running"
	}
	originator := seed.originatorID
	accountable := seed.accountableID
	if originator == "" && accountable == "" && !seed.nullAttribution {
		originator = f.ownerID
		accountable = f.ownerID
	}
	originatorSource := ""
	if originator != "" || accountable != "" {
		originatorSource = "direct_human"
	}
	var id pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
			trigger_comment_id, parent_task_id, rerun_of_task_id, delegated_from_task_id,
			trigger_evidence_kind, trigger_evidence_ref_id, result,
			originator_user_id, accountable_user_id, originator_source,
			failure_reason, completed_at
		)
		VALUES (
			$1, $2, $3, $4, 0, 1, 1,
			$5::uuid, $6::uuid, $7::uuid, $8::uuid,
			NULLIF($9, ''), $10::uuid, NULLIF($11, '')::jsonb,
			NULLIF($12, '')::uuid, NULLIF($13, '')::uuid, NULLIF($14, ''),
			NULLIF($15, ''),
			CASE WHEN $4 IN ('failed', 'completed', 'cancelled') THEN now() ELSE NULL END
		)
		RETURNING id`,
		agentID, f.runtimeID, f.issueID, status,
		nullableUUID(seed.triggerCommentID), nullableUUID(seed.parentTaskID),
		nullableUUID(seed.rerunOfTaskID), nullableUUID(seed.delegatedFromTaskID),
		seed.evidenceKind, nullableUUID(seed.evidenceRefID), seed.resultJSON,
		originator, accountable, originatorSource, seed.failureReason).Scan(&id); err != nil {
		t.Fatalf("insert task: %v", err)
	}
	return id
}

func (f *terminalRecoveryFixture) markTaskRunning(t *testing.T, taskID pgtype.UUID) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), `
		UPDATE agent_task_queue
		SET status = 'running',
		    dispatched_at = COALESCE(dispatched_at, now()),
		    started_at = COALESCE(started_at, now()),
		    completed_at = NULL
		WHERE id = $1`, nullableUUID(taskID)); err != nil {
		t.Fatalf("mark task running: %v", err)
	}
}

func (f *terminalRecoveryFixture) failTask(t *testing.T, taskID pgtype.UUID, reason string) *db.AgentTaskQueue {
	t.Helper()
	f.markTaskRunning(t, taskID)
	task, err := f.svc.FailTask(context.Background(), taskID, "terminal recovery test failure", "", "", "", reason, false, "", "")
	if err != nil {
		t.Fatalf("FailTask(%s): %v", util.UUIDToString(taskID), err)
	}
	return task
}

func (f *terminalRecoveryFixture) completeTask(t *testing.T, taskID pgtype.UUID, output string) *db.AgentTaskQueue {
	t.Helper()
	f.markTaskRunning(t, taskID)
	result, err := json.Marshal(protocol.TaskCompletedPayload{Output: output})
	if err != nil {
		t.Fatalf("marshal completion result: %v", err)
	}
	task, err := f.svc.CompleteTask(context.Background(), taskID, result, "", "", "", false, "", "")
	if err != nil {
		t.Fatalf("CompleteTask(%s): %v", util.UUIDToString(taskID), err)
	}
	return task
}

func (f *terminalRecoveryFixture) tasksByEvidence(t *testing.T, kind string, refID pgtype.UUID) []db.AgentTaskQueue {
	t.Helper()
	tasks, err := f.svc.Queries.ListTasksByTriggerEvidence(context.Background(), db.ListTasksByTriggerEvidenceParams{
		EvidenceKind: kind, EvidenceRefID: refID,
	})
	if err != nil {
		t.Fatalf("list tasks by evidence %s/%s: %v", kind, util.UUIDToString(refID), err)
	}
	return tasks
}

type recoveryCommentRow struct {
	ID      string
	Content string
	Settled bool
}

func (f *terminalRecoveryFixture) recoveryComment(t *testing.T, issueID, prefix string, sourceTaskID pgtype.UUID) (recoveryCommentRow, bool) {
	t.Helper()
	var row recoveryCommentRow
	err := f.pool.QueryRow(context.Background(), `
		SELECT id::text, content, recovery_settled_at IS NOT NULL
		FROM comment
		WHERE issue_id = $1
		  AND workspace_id = $2
		  AND author_type = 'system'
		  AND type = 'system'
		  AND source_task_id = $3
		  AND deleted_at IS NULL
		  AND content LIKE $4 || '%'
		ORDER BY created_at ASC, id ASC
		LIMIT 1`, issueID, f.workspaceID, nullableUUID(sourceTaskID), prefix).Scan(&row.ID, &row.Content, &row.Settled)
	if errors.Is(err, pgx.ErrNoRows) {
		return recoveryCommentRow{}, false
	}
	if err != nil {
		t.Fatalf("load recovery comment %q: %v", prefix, err)
	}
	return row, true
}

func (f *terminalRecoveryFixture) countRecoveryComments(t *testing.T, issueID, prefix string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM comment
		WHERE issue_id = $1
		  AND workspace_id = $2
		  AND author_type = 'system'
		  AND type = 'system'
		  AND deleted_at IS NULL
		  AND content LIKE $3 || '%'`, issueID, f.workspaceID, prefix).Scan(&n); err != nil {
		t.Fatalf("count recovery comments %q: %v", prefix, err)
	}
	return n
}

func (f *terminalRecoveryFixture) issueStatus(t *testing.T) string {
	t.Helper()
	var status string
	if err := f.pool.QueryRow(context.Background(), `SELECT status FROM issue WHERE id = $1`, f.issueID).Scan(&status); err != nil {
		t.Fatalf("load issue status: %v", err)
	}
	return status
}

func (f *terminalRecoveryFixture) setIssueStatus(t *testing.T, status string) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, status); err != nil {
		t.Fatalf("set issue status %s: %v", status, err)
	}
}

func (f *terminalRecoveryFixture) updateIssueFields(t *testing.T, issueID, assigneeType, assigneeID, requesterID, creatorType, creatorID string) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), `
		UPDATE issue
		SET assignee_type = NULLIF($2, ''),
		    assignee_id = NULLIF($3, '')::uuid,
		    requester_user_id = NULLIF($4, '')::uuid,
		    creator_type = $5,
		    creator_id = $6::uuid
		WHERE id = $1 AND workspace_id = $7`,
		issueID, assigneeType, assigneeID, requesterID, creatorType, creatorID, f.workspaceID); err != nil {
		t.Fatalf("update issue fields: %v", err)
	}
}

func (f *terminalRecoveryFixture) terminalRecoveryInboxCount(t *testing.T, recipientID, issueID, action, source string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM inbox_item
		WHERE workspace_id = $1
		  AND recipient_type = 'member'
		  AND recipient_id = $2
		  AND issue_id = $3
		  AND details->'terminal_recovery'->>'action' = $4
		  AND details->'terminal_recovery'->>'recipient_source' = $5`,
		f.workspaceID, recipientID, issueID, action, source).Scan(&n); err != nil {
		t.Fatalf("count terminal recovery inbox items: %v", err)
	}
	return n
}

func (f *terminalRecoveryFixture) taskCountOnIssue(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, f.issueID).Scan(&n); err != nil {
		t.Fatalf("count issue tasks: %v", err)
	}
	return n
}

func (f *terminalRecoveryFixture) insertAgent(t *testing.T, name string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO agent (
			workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
			max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
		)
		VALUES ($1, $2, 'cloud', '{}'::jsonb, $3, 'workspace', 1, $4, '', '{}'::jsonb, '[]'::jsonb)
		RETURNING id`, f.workspaceID, fmt.Sprintf("%s-%d", name, time.Now().UnixNano()), f.runtimeID, f.ownerID).Scan(&id); err != nil {
		t.Fatalf("insert agent %q: %v", name, err)
	}
	return id
}

func (f *terminalRecoveryFixture) insertSquad(t *testing.T, leaderID string) string {
	t.Helper()
	var id string
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, $2, '', $3, $4)
		RETURNING id`, f.workspaceID, fmt.Sprintf("recovery-squad-%d", time.Now().UnixNano()), leaderID, f.ownerID).Scan(&id); err != nil {
		t.Fatalf("insert squad: %v", err)
	}
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, id)
		f.pool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, id)
	})
	if _, err := f.pool.Exec(context.Background(), `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, id, leaderID); err != nil {
		t.Fatalf("insert squad member: %v", err)
	}
	return id
}

func (f *terminalRecoveryFixture) runTerminalRecoverySweep(t *testing.T) {
	t.Helper()
	if _, err := f.svc.RecoverPendingTerminalRecoveries(context.Background(), 1000); err != nil {
		t.Fatalf("RecoverPendingTerminalRecoveries: %v", err)
	}
}

func (f *terminalRecoveryFixture) commentSettled(t *testing.T, commentID string) bool {
	t.Helper()
	var settled bool
	if err := f.pool.QueryRow(context.Background(), `SELECT recovery_settled_at IS NOT NULL FROM comment WHERE id = $1`, commentID).Scan(&settled); err != nil {
		t.Fatalf("load comment settlement: %v", err)
	}
	return settled
}

func diagnosisOutput(action, reason string) string {
	payload, _ := json.Marshal(map[string]string{"action": action, "reason": reason})
	return terminalRecoveryDecisionMarker + " " + string(payload)
}

// failOriginalAndResume drives one complete M2 recovery round: an abnormal
// first failure registers a receipt and diagnosis, the diagnosis requests
// resume, and exactly one continuation is created.
func (f *terminalRecoveryFixture) failOriginalAndResume(t *testing.T, failureReason string) (originalID, diagnosisID, continuationID pgtype.UUID) {
	t.Helper()
	originalID = f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
	f.failTask(t, originalID, failureReason)
	diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)
	if len(diagnoses) != 1 {
		t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
	}
	diagnosisID = diagnoses[0].ID
	f.completeTask(t, diagnosisID, diagnosisOutput("resume", "saved state is sufficient to continue"))
	continuations := f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)
	if len(continuations) != 1 {
		t.Fatalf("continuation tasks = %d, want 1", len(continuations))
	}
	return originalID, diagnosisID, continuations[0].ID
}

// AC-R07: abnormal terminal registration is idempotent across repeated
// receipt applications, duplicate failure reports, and dispatch replay.
func TestTerminalRecoveryAbnormalRegistrationIsIdempotent(t *testing.T) {
	ctx := context.Background()
	f := newTerminalRecoveryFixture(t)
	taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})

	if _, err := f.svc.FailTask(ctx, taskID, "wall clock exceeded", "", "", "", "wall_clock_exceeded", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, taskID)
	if !found || !receipt.Settled {
		t.Fatalf("receipt after failure = %+v, found=%v; want settled", receipt, found)
	}
	if !strings.Contains(receipt.Content, "status=failed") || !strings.Contains(receipt.Content, "failure_class=timeout") {
		t.Fatalf("receipt content = %q, want failed/timeout identity", receipt.Content)
	}
	diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)
	if len(diagnoses) != 1 {
		t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
	}
	if diagnoses[0].AgentID.String() != f.agentID || diagnoses[0].Status != "queued" {
		t.Fatalf("diagnosis task = agent=%s status=%s, want agent=%s queued", util.UUIDToString(diagnoses[0].AgentID), diagnoses[0].Status, f.agentID)
	}

	failedTask, err := f.svc.Queries.GetAgentTask(ctx, taskID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	var firstID, secondID pgtype.UUID
	var firstCreated, secondCreated bool
	if err := f.svc.runInTx(ctx, func(qtx *db.Queries) error {
		out1, err := f.svc.applyTerminalRecoveryReceiptTx(ctx, qtx, failedTask, nil)
		if err != nil {
			return err
		}
		out2, err := f.svc.applyTerminalRecoveryReceiptTx(ctx, qtx, failedTask, nil)
		if err != nil {
			return err
		}
		if out1 == nil || out2 == nil || out1.receipt == nil || out2.receipt == nil {
			return errors.New("applyTerminalRecoveryReceiptTx returned nil outcome")
		}
		firstID, firstCreated = out1.receipt.ID, out1.receiptCreated
		secondID, secondCreated = out2.receipt.ID, out2.receiptCreated
		return nil
	}); err != nil {
		t.Fatalf("reapply receipts: %v", err)
	}
	if firstCreated || secondCreated {
		t.Fatalf("reapplied receipt created flags = %v/%v, want false/false", firstCreated, secondCreated)
	}
	if util.UUIDToString(firstID) != receipt.ID || util.UUIDToString(secondID) != receipt.ID {
		t.Fatalf("reapplied receipt ids = %s/%s, want existing %s", util.UUIDToString(firstID), util.UUIDToString(secondID), receipt.ID)
	}

	if _, err := f.svc.recoverTerminalTask(ctx, taskID, true); err != nil {
		t.Fatalf("recoverTerminalTask replay: %v", err)
	}
	if _, err := f.svc.FailTask(ctx, taskID, "wall clock exceeded", "", "", "", "wall_clock_exceeded", false, "", ""); err != nil {
		t.Fatalf("duplicate FailTask: %v", err)
	}
	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 1 {
		t.Fatalf("receipt comments = %d, want 1", got)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 1 {
		t.Fatalf("diagnosis tasks after replay = %d, want 1", got)
	}

	t.Run("system cancellation registers abnormal receipt", func(t *testing.T) {
		f2 := newTerminalRecoveryFixture(t)
		t2 := f2.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f2.rootComment})
		if _, err := f2.svc.CancelTaskWithReason(context.Background(), t2, "wall clock exceeded", "wall_clock_exceeded"); err != nil {
			t.Fatalf("CancelTaskWithReason: %v", err)
		}
		receipt2, found := f2.recoveryComment(t, f2.issueID, terminalRecoveryReceiptPrefix, t2)
		if !found || !receipt2.Settled {
			t.Fatalf("cancel receipt = %+v, found=%v; want settled", receipt2, found)
		}
		if !strings.Contains(receipt2.Content, "status=cancelled") || !strings.Contains(receipt2.Content, "failure_class=timeout") {
			t.Fatalf("cancel receipt content = %q, want cancelled/timeout identity", receipt2.Content)
		}
		if got := len(f2.tasksByEvidence(t, terminalDiagnosisEvidenceKind, t2)); got != 1 {
			t.Fatalf("cancel diagnosis tasks = %d, want 1", got)
		}
	})
}

// AC-R08: non-abnormal terminal transitions never register a terminal recovery
// receipt or enqueue a diagnosis.
func TestTerminalRecoveryNonAbnormalTerminalDoesNotTrigger(t *testing.T) {
	ctx := context.Background()
	t.Run("failed cleanup reason", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		f.failTask(t, taskID, "cleanup_blocked")
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 0 {
			t.Fatalf("receipt comments = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0", got)
		}
	})

	t.Run("user cancellation", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		if _, err := f.svc.CancelTaskWithResult(ctx, taskID, CancelTaskOptions{
			ClientSupportsDraftRestore: true,
			UserInitiated:              true,
			CancelledBy:                TaskCancellationActor{Type: "member", ID: util.MustParseUUID(f.ownerID)},
		}); err != nil {
			t.Fatalf("user cancel: %v", err)
		}
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 0 {
			t.Fatalf("receipt comments = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0", got)
		}
	})

	t.Run("system cancellation with explicit reason", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		if _, err := f.svc.CancelTaskWithReason(ctx, taskID, "reassigned", "reassigned"); err != nil {
			t.Fatalf("system cancel: %v", err)
		}
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 0 {
			t.Fatalf("receipt comments = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0", got)
		}
	})

	t.Run("system cancellation without failure reason", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		if _, err := f.svc.CancelTask(ctx, taskID); err != nil {
			t.Fatalf("CancelTask: %v", err)
		}
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 0 {
			t.Fatalf("receipt comments = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0", got)
		}
	})

	t.Run("completed task is not terminal", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		f.completeTask(t, taskID, "finished normally")
		f.runTerminalRecoverySweep(t)
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryReceiptPrefix); got != 0 {
			t.Fatalf("receipt comments = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0", got)
		}
	})
}

// AC-R09: recipient resolution honors the documented source order against the
// real workspace/member/agent tables.
func TestTerminalRecoveryRecipientResolutionBranches(t *testing.T) {
	ctx := context.Background()

	resolve := func(t *testing.T, f *terminalRecoveryFixture, taskID pgtype.UUID, issueID string) (string, string, string) {
		t.Helper()
		task, err := f.svc.Queries.GetAgentTask(ctx, taskID)
		if err != nil {
			t.Fatalf("load task for recipient: %v", err)
		}
		issue, err := f.svc.Queries.GetIssue(ctx, util.MustParseUUID(issueID))
		if err != nil {
			t.Fatalf("load issue for recipient: %v", err)
		}
		kind, id, source := f.svc.resolveTerminalRecoveryRecipient(ctx, f.svc.Queries, task, issue)
		return kind, util.UUIDToString(id), source
	}
	expect := func(t *testing.T, f *terminalRecoveryFixture, taskID pgtype.UUID, issueID, wantKind, wantID, wantSource string) {
		t.Helper()
		kind, id, source := resolve(t, f, taskID, issueID)
		if kind != wantKind || id != wantID || source != wantSource {
			t.Fatalf("recipient = (%s, %s, %s), want (%s, %s, %s)", kind, id, source, wantKind, wantID, wantSource)
		}
	}

	t.Run("trigger comment agent beats assignee", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		agentB := f.insertAgent(t, "trigger-agent")
		commentID := f.insertComment(t, f.issueID, "agent", agentB, "agent triggered the run")
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: commentID})
		expect(t, f, taskID, f.issueID, "agent", agentB, "trigger_comment_agent")
	})

	t.Run("archived trigger comment agent falls through to assignee", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		agentB := f.insertAgent(t, "archived-trigger-agent")
		if _, err := f.pool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, agentB); err != nil {
			t.Fatalf("archive trigger agent: %v", err)
		}
		commentID := f.insertComment(t, f.issueID, "agent", agentB, "archived agent trigger")
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: commentID})
		expect(t, f, taskID, f.issueID, "agent", f.agentID, "issue_assignee_agent")
	})

	t.Run("delegated source agent", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		agentB := f.insertAgent(t, "delegated-source-agent")
		sourceTask := f.insertTask(t, terminalRecoveryTaskSeed{agentID: agentB, status: "completed", triggerCommentID: f.rootComment})
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment, delegatedFromTaskID: sourceTask,
		})
		expect(t, f, taskID, f.issueID, "agent", agentB, "delegated_source_agent")
	})

	t.Run("recovery chain coordinator", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		agentB := f.insertAgent(t, "chain-coordinator-agent")
		parentTask := f.insertTask(t, terminalRecoveryTaskSeed{agentID: agentB, status: "completed", triggerCommentID: f.rootComment})
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment, parentTaskID: parentTask,
		})
		expect(t, f, taskID, f.issueID, "agent", agentB, "recovery_chain_coordinator")
	})

	t.Run("issue assignee agent may equal failed agent", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment})
		expect(t, f, taskID, f.issueID, "agent", f.agentID, "issue_assignee_agent")
	})

	t.Run("issue assignee squad leader", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		agentB := f.insertAgent(t, "squad-leader-agent")
		squadID := f.insertSquad(t, agentB)
		f.updateIssueFields(t, f.issueID, "squad", squadID, "", "member", f.ownerID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment})
		expect(t, f, taskID, f.issueID, "agent", agentB, "issue_assignee_agent")
	})

	t.Run("issue assignee member", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		memberB := seedExtraMember(t, f.pool, f.workspaceID, "recipient-member")
		f.updateIssueFields(t, f.issueID, "member", memberB, "", "member", f.ownerID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment})
		expect(t, f, taskID, f.issueID, "member", memberB, "issue_assignee_member")
	})

	t.Run("issue requester member", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		memberB := seedExtraMember(t, f.pool, f.workspaceID, "requester-member")
		f.updateIssueFields(t, f.issueID, "", "", memberB, "member", f.ownerID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment})
		expect(t, f, taskID, f.issueID, "member", memberB, "issue_requester_member")
	})

	t.Run("issue creator member", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		f.updateIssueFields(t, f.issueID, "", "", "", "member", f.ownerID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment})
		expect(t, f, taskID, f.issueID, "member", f.ownerID, "issue_creator_member")
	})

	t.Run("task originator member", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		memberB := seedExtraMember(t, f.pool, f.workspaceID, "originator-member")
		f.updateIssueFields(t, f.issueID, "", "", "", "agent", f.agentID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment,
			originatorID: memberB, accountableID: memberB,
		})
		expect(t, f, taskID, f.issueID, "member", memberB, "task_originator_member")
	})

	t.Run("task accountable member", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		memberB := seedExtraMember(t, f.pool, f.workspaceID, "accountable-member")
		f.updateIssueFields(t, f.issueID, "", "", "", "agent", f.agentID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment,
			nullAttribution: true, accountableID: memberB,
		})
		expect(t, f, taskID, f.issueID, "member", memberB, "task_accountable_member")
	})

	t.Run("no eligible recipient", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		f.updateIssueFields(t, f.issueID, "", "", "", "agent", f.agentID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment, nullAttribution: true,
		})
		expect(t, f, taskID, f.issueID, "none", "", "no_recipient")
	})
}

// AC-R10: a completed diagnosis that chooses resume creates exactly one
// continuation, dedupes across replays, and repeats only once.
func TestTerminalRecoveryDiagnosisResumeCreatesSingleContinuation(t *testing.T) {
	ctx := context.Background()
	f := newTerminalRecoveryFixture(t)
	originalID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
	f.failTask(t, originalID, "wall_clock_exceeded")

	diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)
	if len(diagnoses) != 1 {
		t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
	}
	diagnosisID := diagnoses[0].ID
	if diagnoses[0].AgentID.String() != f.agentID {
		t.Fatalf("diagnosis agent = %s, want %s", util.UUIDToString(diagnoses[0].AgentID), f.agentID)
	}
	if !strings.Contains(diagnoses[0].HandoffNote.String, "Bounded terminal recovery diagnosis") {
		t.Fatalf("diagnosis handoff note = %q", diagnoses[0].HandoffNote.String)
	}

	f.completeTask(t, diagnosisID, diagnosisOutput("resume", "saved state is sufficient"))

	decisions := f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)
	if len(decisions) != 1 {
		t.Fatalf("continuation tasks after resume = %d, want 1", len(decisions))
	}
	continuation := decisions[0]
	if continuation.AgentID.String() != f.agentID || continuation.IssueID.String() != f.issueID {
		t.Fatalf("continuation target = agent %s issue %s, want %s/%s",
			util.UUIDToString(continuation.AgentID), util.UUIDToString(continuation.IssueID), f.agentID, f.issueID)
	}
	if !continuation.RerunOfTaskID.Valid || continuation.RerunOfTaskID != originalID {
		t.Fatalf("continuation rerun_of = %s, want original %s", util.UUIDToString(continuation.RerunOfTaskID), util.UUIDToString(originalID))
	}
	if !continuation.TriggerEvidenceRefID.Valid || continuation.TriggerEvidenceRefID != diagnosisID {
		t.Fatalf("continuation evidence ref = %s, want diagnosis %s", util.UUIDToString(continuation.TriggerEvidenceRefID), util.UUIDToString(diagnosisID))
	}
	if continuation.Status != "queued" {
		t.Fatalf("continuation status = %q, want queued", continuation.Status)
	}
	if !strings.Contains(continuation.HandoffNote.String, "Continue the original task from saved state") ||
		!strings.Contains(continuation.HandoffNote.String, "Diagnosis reference: "+util.UUIDToString(diagnosisID)) {
		t.Fatalf("continuation handoff note = %q", continuation.HandoffNote.String)
	}

	decisionComment, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID)
	if !found || !strings.Contains(decisionComment.Content, "action=resume") {
		t.Fatalf("decision comment = %+v, found=%v; want action=resume", decisionComment, found)
	}

	// Processing the same completed diagnosis again or replaying the sweep must
	// not create a second decision or continuation.
	if out, err := f.svc.processTerminalDiagnosis(ctx, diagnosisID); err != nil {
		t.Fatalf("processTerminalDiagnosis replay: %v", err)
	} else if out != nil {
		t.Fatalf("processTerminalDiagnosis replay outcome = %+v, want nil", out)
	}
	f.runTerminalRecoverySweep(t)
	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryDecisionPrefix); got != 1 {
		t.Fatalf("decision comments = %d, want 1", got)
	}
	if got := len(f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)); got != 1 {
		t.Fatalf("continuation tasks after replay = %d, want 1", got)
	}

	// A duplicate receipt dispatch while a diagnosis already exists must attach
	// to the existing diagnosis and settle the receipt, not enqueue another run.
	if _, err := f.pool.Exec(ctx, `
		UPDATE comment SET recovery_settled_at = NULL
		WHERE issue_id = $1 AND source_task_id = $2 AND content LIKE $3 || '%'`,
		f.issueID, util.UUIDToString(originalID), terminalRecoveryReceiptPrefix); err != nil {
		t.Fatalf("reset receipt settlement: %v", err)
	}
	if _, err := f.svc.recoverTerminalTask(ctx, originalID, true); err != nil {
		t.Fatalf("recoverTerminalTask duplicate dispatch: %v", err)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)); got != 1 {
		t.Fatalf("diagnosis tasks after duplicate dispatch = %d, want 1", got)
	}
	receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, originalID)
	if !found || !receipt.Settled {
		t.Fatalf("receipt after duplicate dispatch = %+v, found=%v; want settled", receipt, found)
	}
}

// AC-R10: blocked, escalate, no_action, and resume-ineligible decisions never
// create a continuation; blocked/escalate block the issue and notify the human
// owner while no_action returns a stuck in_progress issue to todo.
func TestTerminalRecoveryNonResumeDecisionsDoNotContinue(t *testing.T) {
	cases := []struct {
		name            string
		decideAction    string
		archiveOriginal bool
		wantDecision    string
		wantIssueStatus string
		wantInboxAction string
		wantInboxSource string
	}{
		{name: "blocked", decideAction: "blocked", wantDecision: "action=blocked", wantIssueStatus: "blocked", wantInboxAction: "blocked", wantInboxSource: "human_owner"},
		{name: "escalate", decideAction: "escalate", wantDecision: "action=escalate", wantIssueStatus: "blocked", wantInboxAction: "escalate", wantInboxSource: "human_owner"},
		{name: "no_action", decideAction: "no_action", wantDecision: "action=no_action", wantIssueStatus: "todo"},
		{name: "resume with archived original agent downgrades to blocked", decideAction: "resume", archiveOriginal: true, wantDecision: "action=blocked", wantIssueStatus: "blocked", wantInboxAction: "blocked", wantInboxSource: "issue_creator_member"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTerminalRecoveryFixture(t)
			ctx := context.Background()
			originalID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
			f.failTask(t, originalID, "wall_clock_exceeded")
			diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)
			if len(diagnoses) != 1 {
				t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
			}
			diagnosisID := diagnoses[0].ID
			if tc.archiveOriginal {
				if _, err := f.pool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1`, f.agentID); err != nil {
					t.Fatalf("archive original agent: %v", err)
				}
			}
			f.completeTask(t, diagnosisID, diagnosisOutput(tc.decideAction, "bounded diagnosis result"))

			decision, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID)
			if !found || !strings.Contains(decision.Content, tc.wantDecision) {
				t.Fatalf("decision comment = %+v, found=%v; want %q", decision, found, tc.wantDecision)
			}
			if got := len(f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)); got != 0 {
				t.Fatalf("continuation tasks = %d, want 0", got)
			}
			if status := f.issueStatus(t); status != tc.wantIssueStatus {
				t.Fatalf("issue status = %q, want %q", status, tc.wantIssueStatus)
			}
			if tc.wantInboxAction != "" {
				if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, tc.wantInboxAction, tc.wantInboxSource); got != 1 {
					t.Fatalf("owner inbox items for action %q source %q = %d, want 1", tc.wantInboxAction, tc.wantInboxSource, got)
				}
			} else if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, "no_action", "human_owner"); got != 0 {
				t.Fatalf("owner inbox items for no_action = %d, want 0", got)
			}
		})
	}
}

// Diagnosis creation merges into an active same-agent run instead of creating
// a duplicate diagnosis task.
func TestTerminalRecoveryDiagnosisMergesIntoActiveRun(t *testing.T) {
	f := newTerminalRecoveryFixture(t)
	activeID := f.insertTask(t, terminalRecoveryTaskSeed{status: "queued", triggerCommentID: f.rootComment})
	failedID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
	f.failTask(t, failedID, "wall_clock_exceeded")

	receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, failedID)
	if !found || !receipt.Settled {
		t.Fatalf("receipt = %+v, found=%v; want settled", receipt, found)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, failedID)); got != 0 {
		t.Fatalf("diagnosis tasks = %d, want 0 when active run exists", got)
	}
	active, err := f.svc.Queries.GetAgentTask(context.Background(), activeID)
	if err != nil {
		t.Fatalf("load active task: %v", err)
	}
	if active.Status != "queued" {
		t.Fatalf("active task status = %q, want queued", active.Status)
	}
	if util.UUIDToString(active.TriggerCommentID) != receipt.ID {
		t.Fatalf("active task trigger = %s, want receipt %s", util.UUIDToString(active.TriggerCommentID), receipt.ID)
	}
	if !containsUUID(active.CoalescedCommentIds, f.rootComment) {
		t.Fatalf("active task coalesced comments = %v, want prior trigger %s", active.CoalescedCommentIds, util.UUIDToString(f.rootComment))
	}
}

// A resume continuation merges into an active same-agent queued run instead of
// creating a duplicate task.
func TestTerminalRecoveryContinuationMergesIntoActiveRun(t *testing.T) {
	f := newTerminalRecoveryFixture(t)
	ctx := context.Background()
	triggerAgent := f.insertAgent(t, "continuation-trigger-agent")
	triggerComment := f.insertComment(t, f.issueID, "agent", triggerAgent, "diagnosis trigger by agent")
	originalID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: triggerComment})
	f.failTask(t, originalID, "wall_clock_exceeded")

	diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)
	if len(diagnoses) != 1 {
		t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
	}
	diagnosisID := diagnoses[0].ID
	if diagnoses[0].AgentID.String() != triggerAgent {
		t.Fatalf("diagnosis agent = %s, want trigger comment agent %s", util.UUIDToString(diagnoses[0].AgentID), triggerAgent)
	}

	activeID := f.insertTask(t, terminalRecoveryTaskSeed{status: "queued", triggerCommentID: triggerComment})
	f.completeTask(t, diagnosisID, diagnosisOutput("resume", "active run can absorb continuation"))

	decision, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID)
	if !found {
		t.Fatal("decision comment not found")
	}
	if got := len(f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)); got != 0 {
		t.Fatalf("continuation tasks = %d, want 0 when active run exists", got)
	}
	active, err := f.svc.Queries.GetAgentTask(ctx, activeID)
	if err != nil {
		t.Fatalf("load active task: %v", err)
	}
	if active.Status != "queued" {
		t.Fatalf("active task status = %q, want queued", active.Status)
	}
	if util.UUIDToString(active.TriggerCommentID) != decision.ID {
		t.Fatalf("active task trigger = %s, want decision %s", util.UUIDToString(active.TriggerCommentID), decision.ID)
	}
	if !containsUUID(active.CoalescedCommentIds, triggerComment) {
		t.Fatalf("active task coalesced comments = %v, want prior trigger %s", active.CoalescedCommentIds, util.UUIDToString(triggerComment))
	}
}

func containsUUID(ids []pgtype.UUID, want pgtype.UUID) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// AC-R11: two consecutive same-class failures escalate, block, notify, and
// create no automatic continuation; a member reset lifts the block without
// starting a run, and the next same-class failure starts a fresh chain instead
// of escalating again.
func TestTerminalRecoverySecondSameClassFailureEscalatesAndManualReset(t *testing.T) {
	ctx := context.Background()
	f := newTerminalRecoveryFixture(t)
	_, _, continuationID := f.failOriginalAndResume(t, "wall_clock_exceeded")

	f.failTask(t, continuationID, "wall_clock_exceeded")

	escalation, found := f.recoveryComment(t, f.issueID, terminalRecoveryEscalationPrefix, continuationID)
	if !found {
		t.Fatal("escalation comment not found")
	}
	if !strings.Contains(escalation.Content, "2 consecutive abnormal terminal work attempts with failure_class=timeout") ||
		!strings.Contains(escalation.Content, "Automatic diagnosis/continuation is paused") ||
		!strings.Contains(escalation.Content, terminalRecoveryResetPrefix) {
		t.Fatalf("escalation content = %q", escalation.Content)
	}
	receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, continuationID)
	if !found || !receipt.Settled {
		t.Fatalf("continuation receipt = %+v, found=%v; want settled", receipt, found)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, continuationID)); got != 0 {
		t.Fatalf("diagnosis tasks for escalated failure = %d, want 0", got)
	}
	if status := f.issueStatus(t); status != "blocked" {
		t.Fatalf("issue status after escalation = %q, want blocked", status)
	}
	if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, "escalate", "human_owner"); got != 1 {
		t.Fatalf("owner escalation inbox items = %d, want 1", got)
	}

	// Replaying the unsettled receipt must reuse the escalation comment and
	// never open a diagnosis or a second escalation.
	if _, err := f.pool.Exec(ctx, `
		UPDATE comment SET recovery_settled_at = NULL
		WHERE issue_id = $1 AND source_task_id = $2 AND content LIKE $3 || '%'`,
		f.issueID, util.UUIDToString(continuationID), terminalRecoveryReceiptPrefix); err != nil {
		t.Fatalf("reset continuation receipt settlement: %v", err)
	}
	if _, err := f.svc.recoverTerminalTask(ctx, continuationID, true); err != nil {
		t.Fatalf("recoverTerminalTask escalation replay: %v", err)
	}
	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryEscalationPrefix); got != 1 {
		t.Fatalf("escalation comments after replay = %d, want 1", got)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, continuationID)); got != 0 {
		t.Fatalf("diagnosis tasks after escalation replay = %d, want 0", got)
	}
	if status := f.issueStatus(t); status != "blocked" {
		t.Fatalf("issue status after escalation replay = %q, want blocked", status)
	}

	// A member reset confirmation lifts the blocked issue through the existing
	// terminal recovery sweep and marks the confirmation processed, without
	// starting any run.
	tasksBeforeReset := f.taskCountOnIssue(t)
	resetID := f.insertResetCommentAfterTask(t, f.issueID, f.ownerID, continuationID,
		"terminal recovery reset: reviewed saved state, resume manually")
	f.runTerminalRecoverySweep(t)
	if status := f.issueStatus(t); status != "todo" {
		t.Fatalf("issue status after reset = %q, want todo", status)
	}
	if !f.commentSettled(t, util.UUIDToString(resetID)) {
		t.Fatal("reset confirmation was not marked processed")
	}
	if got := f.taskCountOnIssue(t); got != tasksBeforeReset {
		t.Fatalf("task count after reset = %d, want unchanged %d", got, tasksBeforeReset)
	}

	// The next same-class failure after the reset sees the reset confirmation
	// and starts a fresh single-failure chain (diagnosis), not another escalation.
	f.setIssueStatus(t, "in_progress")
	nextID := f.insertTask(t, terminalRecoveryTaskSeed{
		status: "running", triggerCommentID: resetID, rerunOfTaskID: continuationID,
	})
	f.failTask(t, nextID, "wall_clock_exceeded")
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, nextID)); got != 1 {
		t.Fatalf("diagnosis tasks for post-reset failure = %d, want 1", got)
	}
	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryEscalationPrefix); got != 1 {
		t.Fatalf("escalation comments after post-reset failure = %d, want 1", got)
	}
	if status := f.issueStatus(t); status == "blocked" {
		t.Fatal("post-reset failure unexpectedly blocked the issue")
	}
}

// AC-R11: a different failure class resets the consecutive same-class chain.
func TestTerminalRecoveryDifferentClassFailureDoesNotEscalate(t *testing.T) {
	f := newTerminalRecoveryFixture(t)
	_, _, continuationID := f.failOriginalAndResume(t, "wall_clock_exceeded")

	f.failTask(t, continuationID, "agent_error.process_failure")

	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryEscalationPrefix); got != 0 {
		t.Fatalf("escalation comments = %d, want 0", got)
	}
	if status := f.issueStatus(t); status != "in_progress" {
		t.Fatalf("issue status = %q, want in_progress", status)
	}
	diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, continuationID)
	if len(diagnoses) != 1 {
		t.Fatalf("diagnosis tasks for different-class failure = %d, want 1", len(diagnoses))
	}
	if diagnoses[0].AgentID.String() != f.agentID || diagnoses[0].Status != "queued" {
		t.Fatalf("diagnosis task = agent %s status %s, want %s queued", util.UUIDToString(diagnoses[0].AgentID), diagnoses[0].Status, f.agentID)
	}
	receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, continuationID)
	if !found || !receipt.Settled || !strings.Contains(receipt.Content, "failure_class=agent_error") {
		t.Fatalf("different-class receipt = %+v, found=%v", receipt, found)
	}
}

// AC-R11: a completed work attempt resets the chain even when the following
// failure shares the previous failure class.
func TestTerminalRecoveryCompletedContinuationResetsChain(t *testing.T) {
	f := newTerminalRecoveryFixture(t)
	_, _, continuationID := f.failOriginalAndResume(t, "wall_clock_exceeded")

	completed := f.completeTask(t, continuationID, "continued work completed successfully")
	if completed.Status != "completed" {
		t.Fatalf("continuation status = %q, want completed", completed.Status)
	}
	nextID := f.insertTask(t, terminalRecoveryTaskSeed{
		status: "running", triggerCommentID: f.rootComment, rerunOfTaskID: continuationID,
	})
	f.failTask(t, nextID, "wall_clock_exceeded")

	if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryEscalationPrefix); got != 0 {
		t.Fatalf("escalation comments after completed work = %d, want 0", got)
	}
	if status := f.issueStatus(t); status != "in_progress" {
		t.Fatalf("issue status = %q, want in_progress", status)
	}
	if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, nextID)); got != 1 {
		t.Fatalf("diagnosis tasks after completed continuation = %d, want 1", got)
	}
}

// Failure dispatch routes to the resolved recipient: member inbox, no-recipient
// alert, and diagnosis-failure escalation each settle their receipt without
// enqueueing an automatic continuation.
func TestTerminalRecoveryFailureDispatchRoutesByRecipient(t *testing.T) {
	t.Run("member recipient receives inbox notification", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		f.updateIssueFields(t, f.issueID, "member", f.ownerID, "", "member", f.ownerID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		f.failTask(t, taskID, "wall_clock_exceeded")

		receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, taskID)
		if !found || !receipt.Settled {
			t.Fatalf("receipt = %+v, found=%v; want settled", receipt, found)
		}
		if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, "notify_member", "issue_assignee_member"); got != 1 {
			t.Fatalf("member inbox items = %d, want 1", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0 for member recipient", got)
		}
	})

	t.Run("no recipient records alert and notifies workspace manager", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		f.updateIssueFields(t, f.issueID, "", "", "", "agent", f.agentID)
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "running", triggerCommentID: f.rootComment, nullAttribution: true,
		})
		f.failTask(t, taskID, "wall_clock_exceeded")

		receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, taskID)
		if !found || !receipt.Settled {
			t.Fatalf("receipt = %+v, found=%v; want settled", receipt, found)
		}
		alert, found := f.recoveryComment(t, f.issueID, terminalRecoveryAlertPrefix, taskID)
		if !found || !strings.Contains(alert.Content, "no eligible recovery recipient") {
			t.Fatalf("alert comment = %+v, found=%v", alert, found)
		}
		if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, "alert", "workspace_manager"); got != 1 {
			t.Fatalf("workspace manager alert inbox items = %d, want 1", got)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis tasks = %d, want 0 without recipient", got)
		}
	})

	t.Run("abnormal diagnosis run escalates without recursing", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		originalID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		f.failTask(t, originalID, "wall_clock_exceeded")
		diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, originalID)
		if len(diagnoses) != 1 {
			t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
		}
		diagnosisID := diagnoses[0].ID
		f.failTask(t, diagnosisID, "wall_clock_exceeded")

		decision, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID)
		if !found || !strings.Contains(decision.Content, "action=escalate") ||
			!strings.Contains(decision.Content, "recovery diagnosis run ended abnormally") {
			t.Fatalf("diagnosis failure decision = %+v, found=%v", decision, found)
		}
		receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, diagnosisID)
		if !found || !receipt.Settled {
			t.Fatalf("diagnosis failure receipt = %+v, found=%v; want settled", receipt, found)
		}
		if status := f.issueStatus(t); status != "blocked" {
			t.Fatalf("issue status = %q, want blocked", status)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, diagnosisID)); got != 0 {
			t.Fatalf("recursive diagnosis tasks = %d, want 0", got)
		}
		if got := len(f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)); got != 0 {
			t.Fatalf("continuation tasks after diagnosis failure = %d, want 0", got)
		}
		if got := f.terminalRecoveryInboxCount(t, f.ownerID, f.issueID, "escalate_diagnosis_failed", "human_owner"); got != 1 {
			t.Fatalf("diagnosis failure owner inbox items = %d, want 1", got)
		}
	})
}

// AC-R12: the existing recovery sweep replays an unsettled receipt, a completed
// diagnosis without its decision, and a pending reset confirmation after a
// restart, without duplicating work on a second pass.
func TestTerminalRecoverySweepReplaysReceiptDiagnosisAndReset(t *testing.T) {
	t.Run("pending receipt", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		ctx := context.Background()
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{
			status: "failed", failureReason: "wall_clock_exceeded", triggerCommentID: f.rootComment,
		})
		task, err := f.svc.Queries.GetAgentTask(ctx, taskID)
		if err != nil {
			t.Fatalf("load failed task: %v", err)
		}
		if err := f.svc.runInTx(ctx, func(qtx *db.Queries) error {
			out, err := f.svc.applyTerminalRecoveryReceiptTx(ctx, qtx, task, nil)
			if err != nil {
				return err
			}
			if out == nil || out.receipt == nil {
				return errors.New("receipt outcome missing")
			}
			return nil
		}); err != nil {
			t.Fatalf("apply receipt: %v", err)
		}
		receipt, found := f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, taskID)
		if !found || receipt.Settled {
			t.Fatalf("pending receipt = %+v, found=%v; want unsettled", receipt, found)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 0 {
			t.Fatalf("diagnosis before sweep = %d, want 0", got)
		}

		f.runTerminalRecoverySweep(t)
		receipt, found = f.recoveryComment(t, f.issueID, terminalRecoveryReceiptPrefix, taskID)
		if !found || !receipt.Settled {
			t.Fatalf("receipt after sweep = %+v, found=%v; want settled", receipt, found)
		}
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 1 {
			t.Fatalf("diagnosis after sweep = %d, want 1", got)
		}
		f.runTerminalRecoverySweep(t)
		if got := len(f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)); got != 1 {
			t.Fatalf("diagnosis after second sweep = %d, want 1", got)
		}
	})

	t.Run("completed diagnosis without decision", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		ctx := context.Background()
		taskID := f.insertTask(t, terminalRecoveryTaskSeed{status: "running", triggerCommentID: f.rootComment})
		f.failTask(t, taskID, "wall_clock_exceeded")
		diagnoses := f.tasksByEvidence(t, terminalDiagnosisEvidenceKind, taskID)
		if len(diagnoses) != 1 {
			t.Fatalf("diagnosis tasks = %d, want 1", len(diagnoses))
		}
		diagnosisID := diagnoses[0].ID
		result, err := json.Marshal(protocol.TaskCompletedPayload{
			Output: diagnosisOutput("resume", "sweep replayed diagnosis resume"),
		})
		if err != nil {
			t.Fatalf("marshal diagnosis result: %v", err)
		}
		if _, err := f.pool.Exec(ctx, `
			UPDATE agent_task_queue
			SET status = 'completed', completed_at = now(), result = $2::jsonb
			WHERE id = $1`, util.UUIDToString(diagnosisID), string(result)); err != nil {
			t.Fatalf("simulate completed diagnosis before decision: %v", err)
		}
		if _, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID); found {
			t.Fatal("decision comment exists before sweep")
		}

		f.runTerminalRecoverySweep(t)
		decision, found := f.recoveryComment(t, f.issueID, terminalRecoveryDecisionPrefix, diagnosisID)
		if !found || !strings.Contains(decision.Content, "action=resume") {
			t.Fatalf("decision after sweep = %+v, found=%v", decision, found)
		}
		continuations := f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)
		if len(continuations) != 1 {
			t.Fatalf("continuations after sweep = %d, want 1", len(continuations))
		}
		if continuations[0].RerunOfTaskID != taskID || continuations[0].TriggerEvidenceRefID != diagnosisID {
			t.Fatalf("continuation lineage = rerun_of %s evidence %s, want %s/%s",
				util.UUIDToString(continuations[0].RerunOfTaskID), util.UUIDToString(continuations[0].TriggerEvidenceRefID),
				util.UUIDToString(taskID), util.UUIDToString(diagnosisID))
		}

		f.runTerminalRecoverySweep(t)
		if got := f.countRecoveryComments(t, f.issueID, terminalRecoveryDecisionPrefix); got != 1 {
			t.Fatalf("decision comments after second sweep = %d, want 1", got)
		}
		if got := len(f.tasksByEvidence(t, terminalContinuationEvidenceKind, diagnosisID)); got != 1 {
			t.Fatalf("continuations after second sweep = %d, want 1", got)
		}
	})

	t.Run("pending reset confirmation", func(t *testing.T) {
		f := newTerminalRecoveryFixture(t)
		f.setIssueStatus(t, "blocked")
		f.insertSystemComment(t, f.issueID, terminalRecoveryEscalationPrefix+
			" 2 consecutive abnormal terminal work attempts with failure_class=timeout. Automatic diagnosis/continuation is paused and the issue is/remains blocked.")
		resetID := f.insertComment(t, f.issueID, "member", f.ownerID,
			terminalRecoveryResetPrefix+" replay reset confirmation")

		f.runTerminalRecoverySweep(t)
		if status := f.issueStatus(t); status != "todo" {
			t.Fatalf("issue status after sweep reset = %q, want todo", status)
		}
		if !f.commentSettled(t, util.UUIDToString(resetID)) {
			t.Fatal("reset confirmation was not marked processed by sweep")
		}
		f.runTerminalRecoverySweep(t)
		if status := f.issueStatus(t); status != "todo" {
			t.Fatalf("issue status after second sweep = %q, want todo", status)
		}
	})
}
