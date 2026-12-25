package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func recoveryWorkdirTask(id, issueID, workDir, kind string, refID pgtype.UUID) db.AgentTaskQueue {
	task := db.AgentTaskQueue{
		ID:      util.MustParseUUID(id),
		IssueID: util.MustParseUUID(issueID),
	}
	if workDir != "" {
		task.WorkDir = pgtype.Text{String: workDir, Valid: true}
	}
	if kind != "" {
		task.TriggerEvidenceKind = pgtype.Text{String: kind, Valid: true}
		task.TriggerEvidenceRefID = refID
	}
	return task
}

func TestResolveRecoveryPriorWorkDir(t *testing.T) {
	const (
		issueA = "20000000-0000-0000-0000-000000000301"
		issueB = "20000000-0000-0000-0000-000000000302"
	)
	originalID := util.MustParseUUID("00000000-0000-0000-0000-000000000311")
	diagID := util.MustParseUUID("00000000-0000-0000-0000-000000000312")
	emptyID := util.MustParseUUID("00000000-0000-0000-0000-000000000313")
	contID := "00000000-0000-0000-0000-000000000314"

	original := recoveryWorkdirTask(util.UUIDToString(originalID), issueA, "/tmp/original-workdir", "", pgtype.UUID{})
	empty := recoveryWorkdirTask(util.UUIDToString(emptyID), issueA, "   ", "", pgtype.UUID{})
	diag := recoveryWorkdirTask(util.UUIDToString(diagID), issueA, "/tmp/diagnosis-workdir", "terminal_recovery_diagnosis", originalID)
	otherIssue := recoveryWorkdirTask("00000000-0000-0000-0000-000000000315", issueB, "/tmp/other-issue-workdir", "", pgtype.UUID{})

	byID := map[pgtype.UUID]db.AgentTaskQueue{}
	for _, task := range []db.AgentTaskQueue{original, empty, diag, otherIssue} {
		byID[task.ID] = task
	}
	lookup := func(id pgtype.UUID) (db.AgentTaskQueue, bool) {
		task, ok := byID[id]
		return task, ok
	}

	t.Run("non-recovery task gets nothing", func(t *testing.T) {
		task := recoveryWorkdirTask(contID, issueA, "", "", pgtype.UUID{})
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "" {
			t.Fatalf("PriorWorkDir = %q, want empty", got)
		}
	})

	t.Run("diagnosis uses failed task workdir", func(t *testing.T) {
		task := recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_diagnosis", originalID)
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "/tmp/original-workdir" {
			t.Fatalf("PriorWorkDir = %q, want original workdir", got)
		}
	})

	t.Run("empty workdir yields none", func(t *testing.T) {
		task := recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_diagnosis", emptyID)
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "" {
			t.Fatalf("PriorWorkDir = %q, want empty for blank source workdir", got)
		}
		task = recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_resume", pgtype.UUID{})
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "" {
			t.Fatalf("PriorWorkDir = %q, want empty without lineage", got)
		}
	})

	t.Run("cross-issue source is not offered", func(t *testing.T) {
		task := recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_diagnosis", otherIssue.ID)
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "" {
			t.Fatalf("PriorWorkDir = %q, want empty for another issue's workdir", got)
		}
	})

	t.Run("continuation prefers original then diagnosis lineage", func(t *testing.T) {
		task := recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_resume", diagID)
		task.RerunOfTaskID = originalID
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "/tmp/original-workdir" {
			t.Fatalf("PriorWorkDir = %q, want original workdir", got)
		}

		// The original row has no workdir yet: follow the diagnosis lineage to
		// the older task that still carries it (the only readable old dir).
		lineageOriginal := recoveryWorkdirTask("00000000-0000-0000-0000-000000000316", issueA, "/tmp/lineage-workdir", "", pgtype.UUID{})
		byID[lineageOriginal.ID] = lineageOriginal
		lineageDiag := recoveryWorkdirTask("00000000-0000-0000-0000-000000000317", issueA, "", "terminal_recovery_diagnosis", lineageOriginal.ID)
		byID[lineageDiag.ID] = lineageDiag
		task.RerunOfTaskID = emptyID
		task.TriggerEvidenceRefID = lineageDiag.ID
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "/tmp/lineage-workdir" {
			t.Fatalf("PriorWorkDir = %q, want lineage workdir", got)
		}

		// When only the diagnosis row itself carries a workdir, it is offered.
		lineageOriginal.WorkDir = pgtype.Text{}
		byID[lineageOriginal.ID] = lineageOriginal
		lineageDiag.WorkDir = pgtype.Text{String: "/tmp/diagnosis-only-workdir", Valid: true}
		byID[lineageDiag.ID] = lineageDiag
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "/tmp/diagnosis-only-workdir" {
			t.Fatalf("PriorWorkDir = %q, want diagnosis row workdir", got)
		}
	})

	t.Run("occupied legacy dir still offered as prior pointer", func(t *testing.T) {
		// Occupancy is enforced by the daemon's reuse lock (it starts a fresh
		// workdir when busy). The server must still pass the old path so the
		// recovery run can read the persisted snapshot there.
		occupant := recoveryWorkdirTask("00000000-0000-0000-0000-000000000318", issueA, "/tmp/original-workdir", "", pgtype.UUID{})
		occupant.Status = "running"
		byID[occupant.ID] = occupant
		task := recoveryWorkdirTask(contID, issueA, "", "terminal_recovery_diagnosis", originalID)
		if got := resolveRecoveryPriorWorkDir(task, lookup); got != "/tmp/original-workdir" {
			t.Fatalf("PriorWorkDir = %q, want occupied old workdir pointer", got)
		}
	})
}

func TestCancelAckRecordsWorkDirForRecoveryClaim(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "recovery workdir runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "recovery workdir agent")

	cancelledID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "cancelled",
	})
	workDirOfTask := func(taskID string) string {
		var workDir string
		dbfx.QueryRow(t, `SELECT COALESCE(work_dir, '') FROM agent_task_queue WHERE id = $1`, taskID).Scan(&workDir)
		return workDir
	}
	if got := workDirOfTask(cancelledID); got != "" {
		t.Fatalf("precondition work_dir = %q, want empty", got)
	}

	const oldWorkDir = "/tmp/mul-recovery-old-workdir"
	ackCancelled(t, cancelledID, map[string]any{"work_dir": oldWorkDir})
	if got := workDirOfTask(cancelledID); got != oldWorkDir {
		t.Fatalf("cancel-ack work_dir = %q, want %q", got, oldWorkDir)
	}
	// Replays and later acks never overwrite the recorded mapping.
	ackCancelled(t, cancelledID, map[string]any{"work_dir": "/tmp/mul-recovery-newer-workdir"})
	if got := workDirOfTask(cancelledID); got != oldWorkDir {
		t.Fatalf("replayed cancel-ack overwrote work_dir: %q", got)
	}

	// A stale ack on a non-cancelled row writes nothing.
	completedID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "completed",
	})
	ackCancelled(t, completedID, map[string]any{"work_dir": oldWorkDir})
	if got := workDirOfTask(completedID); got != "" {
		t.Fatalf("completed row received cancel-ack work_dir: %q", got)
	}

	// A diagnosis run claimed after the cancellation receives the cancelled
	// run's workdir through the existing prior_work_dir pointer.
	diagnosisID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   "terminal_recovery_diagnosis",
		"trigger_evidence_ref_id": cancelledID,
	})
	claimed := claimTaskForRuntimeGuard(t, runtimeID, "")
	if claimed.ID != diagnosisID {
		t.Fatalf("claimed task = %s, want diagnosis %s", claimed.ID, diagnosisID)
	}
	if claimed.PriorWorkDir != oldWorkDir {
		t.Fatalf("diagnosis PriorWorkDir = %q, want %q", claimed.PriorWorkDir, oldWorkDir)
	}

	// A continuation run (RerunOfTaskID=original) resolves the same old
	// directory once the diagnosis claim is off the pending slot.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, diagnosisID)
	continuationID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   "terminal_recovery_resume",
		"trigger_evidence_ref_id": diagnosisID,
		"rerun_of_task_id":        cancelledID,
	})
	claimed = claimTaskForRuntimeGuard(t, runtimeID, "")
	if claimed.ID != continuationID {
		t.Fatalf("claimed task = %s, want continuation %s", claimed.ID, continuationID)
	}
	if claimed.PriorWorkDir != oldWorkDir {
		t.Fatalf("continuation PriorWorkDir = %q, want %q", claimed.PriorWorkDir, oldWorkDir)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, continuationID)

	// An empty mapping stays empty on the claim.
	emptyOriginalID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "cancelled",
	})
	emptyDiagnosisID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   "terminal_recovery_diagnosis",
		"trigger_evidence_ref_id": emptyOriginalID,
	})
	claimed = claimTaskForRuntimeGuard(t, runtimeID, "")
	if claimed.ID != emptyDiagnosisID {
		t.Fatalf("claimed task = %s, want empty diagnosis %s", claimed.ID, emptyDiagnosisID)
	}
	if claimed.PriorWorkDir != "" {
		t.Fatalf("PriorWorkDir = %q, want empty when the failed row has no mapping", claimed.PriorWorkDir)
	}
}

func TestEarlyPinWorkDirSurvivesRuntimeOfflineForRecoveryClaim(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "early pin workdir runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "early pin workdir agent")

	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
		"status":     "dispatched",
	})
	oldWorkDir := t.TempDir()
	snapshotPayload := []byte(`{"schema":"multica.stop_state.v1","stop_class":"failed"}` + "\n")
	if err := os.WriteFile(filepath.Join(oldWorkDir, protocol.StopStateRelPath), snapshotPayload, 0o600); err != nil {
		t.Fatalf("write old workdir stop snapshot: %v", err)
	}
	pinTaskSessionViaAPI(t, taskID, "", "", oldWorkDir)

	var workDir, sessionID string
	if err := testPool.QueryRow(ctx, `
		SELECT COALESCE(work_dir, ''), COALESCE(session_id, '')
		FROM agent_task_queue WHERE id = $1`, taskID).Scan(&workDir, &sessionID); err != nil {
		t.Fatalf("read pinned row: %v", err)
	}
	if workDir != oldWorkDir || sessionID != "" {
		t.Fatalf("early pin stored work_dir=%q session_id=%q, want work_dir without session", workDir, sessionID)
	}

	// Simulate runtime-offline failure: no daemon cancel ack ever arrives.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', failure_reason = 'runtime_offline', completed_at = now() WHERE id = $1`, taskID)
	diagnosisID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "queued",
		"trigger_evidence_kind":   "terminal_recovery_diagnosis",
		"trigger_evidence_ref_id": taskID,
	})
	claimed := claimTaskForRuntimeGuard(t, runtimeID, "")
	if claimed.ID != diagnosisID {
		t.Fatalf("claimed task = %s, want diagnosis %s", claimed.ID, diagnosisID)
	}
	if claimed.PriorWorkDir != oldWorkDir {
		t.Fatalf("diagnosis PriorWorkDir = %q, want early-pinned %q", claimed.PriorWorkDir, oldWorkDir)
	}
	// The recovery run can read the persisted snapshot across the workdir change
	// through the claimed prior_work_dir pointer.
	gotSnapshot, err := os.ReadFile(filepath.Join(claimed.PriorWorkDir, protocol.StopStateRelPath))
	if err != nil {
		t.Fatalf("read prior workdir stop snapshot: %v", err)
	}
	if string(gotSnapshot) != string(snapshotPayload) {
		t.Fatalf("prior workdir snapshot = %q, want %q", gotSnapshot, snapshotPayload)
	}
}

func TestReportTaskUsagePersistsRecentStopSnapshotReference(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	issueID := dbfx.Issue(t, "recent stop snapshot usage")
	agentID := dbfx.Agent(t, "recent stop snapshot agent", testRuntimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issueID, "runtime_id": testRuntimeID, "status": "running"})
	h := *testHandler
	h.Bus = events.New()
	h.TaskService = service.NewTaskService(h.Queries, testPool, h.Hub, h.Bus)

	digest := "sha256:" + strings.Repeat("d", 64)
	post := func(body map[string]any) {
		t.Helper()
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/usage", body), "taskId", taskID)
		testutil.Call(t, h.ReportTaskUsage, req).Want(http.StatusOK)
	}
	post(map[string]any{
		"stop_snapshot": map[string]any{
			"available":  true,
			"run_id":     taskID,
			"digest":     digest,
			"stop_class": "in_progress",
			"stop_seq":   2,
			"ref":        protocol.StopStateRelPath,
		},
	})
	readRecent := func() protocol.StopSnapshotRef {
		t.Helper()
		var raw []byte
		if err := testPool.QueryRow(ctx, `SELECT context->'recent_stop_snapshot' FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw); err != nil {
			t.Fatalf("read recent stop snapshot: %v", err)
		}
		var ref protocol.StopSnapshotRef
		if err := json.Unmarshal(raw, &ref); err != nil {
			t.Fatalf("decode recent stop snapshot: %v (%s)", err, raw)
		}
		return ref
	}
	got := readRecent()
	if !got.Available || got.Digest != digest || got.StopClass != "in_progress" || got.StopSeq != 2 || got.RunID != taskID {
		t.Fatalf("stored recent stop snapshot = %+v", got)
	}

	// A mismatched run id is advisory and ignored; a malformed snapshot is
	// dropped without rejecting the usage report.
	post(map[string]any{
		"stop_snapshot": map[string]any{
			"available":  true,
			"run_id":     "00000000-0000-0000-0000-000000000999",
			"digest":     "sha256:" + strings.Repeat("e", 64),
			"stop_class": "in_progress",
			"stop_seq":   9,
		},
	})
	post(map[string]any{"stop_snapshot": "not-an-object"})
	got = readRecent()
	if got.Digest != digest || got.StopSeq != 2 || got.RunID != taskID {
		t.Fatalf("ignored stop snapshot overwrote stored reference: %+v", got)
	}
}
