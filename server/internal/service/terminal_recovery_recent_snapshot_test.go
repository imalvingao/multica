package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func testStopSnapshotRefFor(runID, digestSeed, stopClass string, seq int64) *protocol.StopSnapshotRef {
	return &protocol.StopSnapshotRef{
		Available: true,
		RunID:     runID,
		Digest:    "sha256:" + strings.Repeat(digestSeed, 64),
		StopClass: stopClass,
		StopSeq:   seq,
		Ref:       protocol.StopStateRelPath,
	}
}

func TestRecordRecentStopSnapshotReferencePersistsTaskContext(t *testing.T) {
	svc, fx, pool, runtimeID, agentID := newNoProgressHandoffServiceFixture(t)
	ctx := context.Background()
	taskID, _ := newNoProgressHandoffTask(t, fx, runtimeID, agentID, "recent stop snapshot context")
	fx.Exec(t, `UPDATE agent_task_queue SET context = '{"existing":"keep"}'::jsonb WHERE id = $1`, taskID)

	ref := testStopSnapshotRefFor(util.UUIDToString(util.MustParseUUID(taskID)), "c", preStopRefreshStopClass, 4)
	if err := svc.RecordRecentStopSnapshotReference(ctx, util.MustParseUUID(taskID), ref); err != nil {
		t.Fatalf("RecordRecentStopSnapshotReference: %v", err)
	}
	task, err := svc.Queries.GetAgentTask(ctx, util.MustParseUUID(taskID))
	if err != nil {
		t.Fatalf("GetAgentTask: %v", err)
	}
	var payload struct {
		Existing           string                    `json:"existing"`
		RecentStopSnapshot *protocol.StopSnapshotRef `json:"recent_stop_snapshot"`
	}
	if err := json.Unmarshal(task.Context, &payload); err != nil {
		t.Fatalf("unmarshal context: %v (%s)", err, task.Context)
	}
	if payload.Existing != "keep" {
		t.Errorf("existing task context lost: %s", task.Context)
	}
	if payload.RecentStopSnapshot == nil || !payload.RecentStopSnapshot.Available ||
		payload.RecentStopSnapshot.Digest != ref.Digest || payload.RecentStopSnapshot.StopSeq != 4 ||
		payload.RecentStopSnapshot.StopClass != preStopRefreshStopClass {
		t.Fatalf("stored recent snapshot = %+v, want %+v", payload.RecentStopSnapshot, ref)
	}

	// A reference scoped to another run, an unavailable reference, and a nil
	// reference are all ignored without error.
	mismatched := testStopSnapshotRefFor("00000000-0000-0000-0000-000000000999", "d", preStopRefreshStopClass, 9)
	if err := svc.RecordRecentStopSnapshotReference(ctx, util.MustParseUUID(taskID), mismatched); err != nil {
		t.Fatalf("mismatched recent snapshot: %v", err)
	}
	unavailable := &protocol.StopSnapshotRef{Available: false, MissingReason: "write_failed", RunID: util.UUIDToString(util.MustParseUUID(taskID))}
	if err := svc.RecordRecentStopSnapshotReference(ctx, util.MustParseUUID(taskID), unavailable); err != nil {
		t.Fatalf("unavailable recent snapshot: %v", err)
	}
	if err := svc.RecordRecentStopSnapshotReference(ctx, util.MustParseUUID(taskID), nil); err != nil {
		t.Fatalf("nil recent snapshot: %v", err)
	}
	var raw json.RawMessage
	if err := pool.QueryRow(ctx, `SELECT context->'recent_stop_snapshot' FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var stored protocol.StopSnapshotRef
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Digest != ref.Digest || stored.StopSeq != 4 {
		t.Fatalf("ignored references overwrote stored snapshot: %+v", stored)
	}
}

func TestRecordTerminalStopSnapshotReferenceBackfillsReceiptsAndQueuedHandoffs(t *testing.T) {
	svc, fx, pool, runtimeID, agentID := newNoProgressHandoffServiceFixture(t)
	ctx := context.Background()
	taskID, issueID := newNoProgressHandoffTask(t, fx, runtimeID, agentID, "terminal snapshot backfill")
	fx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', failure_reason = 'no_progress_timeout', completed_at = now() WHERE id = $1`, taskID)

	unavailableLine := (&protocol.StopSnapshotRef{
		Available: false, RunID: taskID, StopClass: "guard_no_progress", Ref: protocol.StopStateRelPath, MissingReason: "daemon_final_snapshot_pending",
	}).ReferenceLine()
	receiptID := fx.Comment(t, issueID, terminalRecoveryReceiptPrefix+" abnormal terminal state recorded\n"+unavailableLine, testutil.Cols{
		"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000", "type": "system", "source_task_id": taskID,
	})
	escalationID := fx.Comment(t, issueID, terminalRecoveryEscalationPrefix+" 3 consecutive abnormal terminal work attempts\n"+unavailableLine, testutil.Cols{
		"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000", "type": "system", "source_task_id": taskID,
	})
	alertID := fx.Comment(t, issueID, terminalRecoveryAlertPrefix+" no eligible recovery recipient\n"+unavailableLine, testutil.Cols{
		"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000", "type": "system", "source_task_id": taskID,
	})
	promptDiagnosis := "diagnosis prompt without snapshot\n" + unavailableLine
	diagnosisID := fx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   terminalDiagnosisEvidenceKind,
		"trigger_evidence_ref_id": taskID,
		"trigger_comment_id":      receiptID,
		"handoff_note":            promptDiagnosis,
	})
	runningDiagnosisID := fx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "running",
		"trigger_evidence_kind":   terminalDiagnosisEvidenceKind,
		"trigger_evidence_ref_id": taskID,
		"trigger_comment_id":      escalationID,
		"handoff_note":            promptDiagnosis,
	})
	promptContinuation := "continuation prompt without snapshot\n" + unavailableLine
	continuationID := fx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   terminalContinuationEvidenceKind,
		"trigger_evidence_ref_id": diagnosisID,
		"rerun_of_task_id":        taskID,
		"trigger_comment_id":      alertID,
		"handoff_note":            promptContinuation,
	})

	ref := testStopSnapshotRefFor(taskID, "e", "guard_no_progress", 5)
	if err := svc.RecordTerminalStopSnapshotReference(ctx, util.MustParseUUID(taskID), ref, ""); err != nil {
		t.Fatalf("RecordTerminalStopSnapshotReference: %v", err)
	}

	commentContent := func(commentID string) string {
		t.Helper()
		var content string
		if err := pool.QueryRow(ctx, `SELECT content FROM comment WHERE id = $1`, commentID).Scan(&content); err != nil {
			t.Fatalf("load comment %s: %v", commentID, err)
		}
		return content
	}
	for name, id := range map[string]string{"receipt": receiptID, "alert": alertID} {
		content := commentContent(id)
		if !strings.Contains(content, protocol.StopSnapshotReferencePrefix+" available") || !strings.Contains(content, "digest="+ref.Digest) {
			t.Errorf("%s missing available reference after backfill:\n%s", name, content)
		}
		if strings.Contains(content, "stop_snapshot: unavailable") {
			t.Errorf("%s still has unavailable reference:\n%s", name, content)
		}
		if strings.Contains(content, ref.RunID) || strings.Contains(content, "run_id=") {
			t.Errorf("%s visible comment leaked internal run id:\n%s", name, content)
		}
	}
	escalation := commentContent(escalationID)
	if !strings.Contains(escalation, "stop_snapshot: available") || !strings.Contains(escalation, "stop_class=chain_escalated") || !strings.Contains(escalation, "digest="+ref.Digest) {
		t.Errorf("escalation reference not relabelled chain_escalated:\n%s", escalation)
	}
	if strings.Contains(escalation, ref.RunID) || strings.Contains(escalation, "run_id=") {
		t.Errorf("visible escalation leaked internal run id:\n%s", escalation)
	}
	var commentCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1 AND source_task_id = $2`, issueID, taskID).Scan(&commentCount); err != nil {
		t.Fatal(err)
	}
	if commentCount != 3 {
		t.Errorf("comments for task = %d, want backfill in place without duplicates", commentCount)
	}

	handoffNote := func(id string) string {
		t.Helper()
		var note pgtype.Text
		if err := pool.QueryRow(ctx, `SELECT handoff_note FROM agent_task_queue WHERE id = $1`, id).Scan(&note); err != nil {
			t.Fatal(err)
		}
		return note.String
	}
	if got := handoffNote(diagnosisID); !strings.Contains(got, "stop_snapshot: available") || !strings.Contains(got, "digest="+ref.Digest) || strings.Contains(got, protocol.StopSnapshotReferencePrefix+" unavailable") {
		t.Errorf("queued diagnosis handoff not refreshed with available snapshot:\n%s", got)
	}
	if got := handoffNote(continuationID); !strings.Contains(got, "stop_snapshot: available") || !strings.Contains(got, "digest="+ref.Digest) {
		t.Errorf("queued continuation handoff not refreshed with available snapshot:\n%s", got)
	}
	if got := handoffNote(runningDiagnosisID); got != promptDiagnosis {
		t.Errorf("non-queued diagnosis handoff was rewritten:\n%s", got)
	}

	beforeReceipt := commentContent(receiptID)
	beforeAlert := commentContent(alertID)
	beforeEscalation := commentContent(escalationID)
	// A late unavailable replay must not downgrade an available reference.
	if err := svc.RecordTerminalStopSnapshotReference(ctx, util.MustParseUUID(taskID), unavailableLineRef(taskID), ""); err != nil {
		t.Fatalf("unavailable replay: %v", err)
	}
	if got := commentContent(receiptID); got != beforeReceipt {
		t.Errorf("unavailable replay downgraded receipt:\n%s", got)
	}
	if got := commentContent(alertID); got != beforeAlert {
		t.Errorf("unavailable replay downgraded alert:\n%s", got)
	}
	if got := commentContent(escalationID); got != beforeEscalation {
		t.Errorf("unavailable replay downgraded escalation:\n%s", got)
	}
}

func unavailableLineRef(runID string) *protocol.StopSnapshotRef {
	return &protocol.StopSnapshotRef{
		Available: false, RunID: runID, StopClass: "guard_no_progress", Ref: protocol.StopStateRelPath, MissingReason: "daemon_final_snapshot_pending",
	}
}

func TestFailTaskDelegatedFailureKeepsStopSnapshotAndStopNoticeUsesRetryExhausted(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	f.requireWoken(t, f.failWorker(t, svc, processFailure))
	f.requireWoken(t, f.failWorker(t, svc, processFailure))

	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)
	ref := testStopSnapshotRefFor(util.UUIDToString(failedID), "f", "guard_hard_ceiling", 3)
	if _, transitioned, err := svc.FailTaskWithTransition(ctx, failedID, protocol.TaskFailRequest{
		Error:         "process failed after guard hard ceiling",
		FailureReason: processFailure,
		StopSnapshot:  ref,
	}); err != nil || !transitioned {
		t.Fatalf("FailTaskWithTransition = transitioned %v err %v", transitioned, err)
	}

	var recoveryContent string
	if err := f.pool.QueryRow(ctx, `SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'progress_update' AND source_task_id = $2`,
		f.issueID, failedID).Scan(&recoveryContent); err != nil {
		t.Fatalf("load delegated recovery signal: %v", err)
	}
	if !strings.Contains(recoveryContent, "stop_snapshot: available") || !strings.Contains(recoveryContent, "digest="+ref.Digest) || !strings.Contains(recoveryContent, "stop_class=guard_hard_ceiling") {
		t.Fatalf("delegated recovery signal lost daemon snapshot reference:\n%s", recoveryContent)
	}
	if failedUUID := util.UUIDToString(failedID); strings.Contains(recoveryContent, failedUUID) || strings.Contains(recoveryContent, "run_id=") {
		t.Fatalf("visible delegated recovery signal leaked internal run id:\n%s", recoveryContent)
	}

	notice := f.requireStopped(t, svc, failedID, "failed 3 times")
	if !strings.Contains(notice, "stop_snapshot: available") || !strings.Contains(notice, "digest="+ref.Digest) || !strings.Contains(notice, "stop_class=retry_exhausted") {
		t.Fatalf("delegated stop notice missing retry_exhausted snapshot reference:\n%s", notice)
	}
	if failedUUID := util.UUIDToString(failedID); strings.Contains(notice, failedUUID) || strings.Contains(notice, "run_id=") {
		t.Fatalf("visible delegated stop notice leaked internal run id:\n%s", notice)
	}
}

func TestRecordTerminalStopSnapshotReferenceBackfillsDelegatedFailure(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	f.requireWoken(t, f.failWorker(t, svc, processFailure))
	f.requireWoken(t, f.failWorker(t, svc, processFailure))

	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)
	if _, err := svc.FailTask(ctx, failedID, "process failed without snapshot", "", "", "", processFailure, false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	notice := f.requireStopped(t, svc, failedID, "failed 3 times")
	if !strings.Contains(notice, "stop_snapshot: unavailable") || !strings.Contains(notice, "stop_class=retry_exhausted") {
		t.Fatalf("stop notice should start explicitly unavailable retry_exhausted:\n%s", notice)
	}

	// Simulate comments written by an older build that included the internal run
	// UUID; the update path must scrub it while backfilling the reference.
	leakedLine := protocol.StopSnapshotReferenceLine(&protocol.StopSnapshotRef{
		Available:     false,
		RunID:         util.UUIDToString(failedID),
		StopClass:     "retry_exhausted",
		Ref:           protocol.StopStateRelPath,
		MissingReason: "snapshot_not_reported",
	})
	rows, err := f.pool.Query(ctx, `SELECT id::text, content FROM comment
		WHERE issue_id = $1 AND source_task_id = $2 AND author_type = 'system' AND type IN ('progress_update', 'system')`,
		f.issueID, failedID)
	if err != nil {
		t.Fatalf("load visible comments to seed legacy run id: %v", err)
	}
	type legacyComment struct{ id, content string }
	var legacy []legacyComment
	for rows.Next() {
		var c legacyComment
		if err := rows.Scan(&c.id, &c.content); err != nil {
			rows.Close()
			t.Fatalf("scan visible comment: %v", err)
		}
		legacy = append(legacy, c)
	}
	rows.Close()
	if len(legacy) != 2 {
		t.Fatalf("visible comments = %d, want recovery signal and stop notice", len(legacy))
	}
	for _, c := range legacy {
		updated := replaceStopSnapshotLine(c.content, leakedLine)
		if updated == c.content || !strings.Contains(updated, "run_id=") {
			t.Fatalf("failed to seed legacy run id in comment %s:\n%s", c.id, updated)
		}
		if _, err := f.pool.Exec(ctx, `UPDATE comment SET content = $2 WHERE id = $1::uuid`, c.id, updated); err != nil {
			t.Fatalf("seed legacy run id in comment %s: %v", c.id, err)
		}
	}

	ref := testStopSnapshotRefFor(util.UUIDToString(failedID), "a", "guard_hard_ceiling", 6)
	if err := svc.RecordTerminalStopSnapshotReference(ctx, failedID, ref, ""); err != nil {
		t.Fatalf("RecordTerminalStopSnapshotReference: %v", err)
	}
	var recoveryContent string
	if err := f.pool.QueryRow(ctx, `SELECT content FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'progress_update' AND source_task_id = $2`,
		f.issueID, failedID).Scan(&recoveryContent); err != nil {
		t.Fatalf("load delegated recovery signal: %v", err)
	}
	if !strings.Contains(recoveryContent, "stop_snapshot: available") || !strings.Contains(recoveryContent, "digest="+ref.Digest) {
		t.Fatalf("delegated recovery signal not backfilled:\n%s", recoveryContent)
	}
	if failedUUID := util.UUIDToString(failedID); strings.Contains(recoveryContent, failedUUID) || strings.Contains(recoveryContent, "run_id=") {
		t.Fatalf("backfilled recovery signal leaked internal run id:\n%s", recoveryContent)
	}
	notices := f.stopNotices(t, failedID)
	if len(notices) != 1 {
		t.Fatalf("stop notices = %d, want one updated in place", len(notices))
	}
	if !strings.Contains(notices[0], "stop_snapshot: available") || !strings.Contains(notices[0], "digest="+ref.Digest) || !strings.Contains(notices[0], "stop_class=retry_exhausted") {
		t.Fatalf("delegated stop notice not backfilled with retry_exhausted reference:\n%s", notices[0])
	}
	if failedUUID := util.UUIDToString(failedID); strings.Contains(notices[0], failedUUID) || strings.Contains(notices[0], "run_id=") {
		t.Fatalf("backfilled stop notice leaked internal run id:\n%s", notices[0])
	}
}
