package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestStopStateSnapshotFieldsDigestAndIdempotence(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	fields := checkpointFields()
	fields["summary"] = "Implemented N-1 pre-stop snapshot writer and started validation"
	fields["evidence"] = []string{"server/internal/daemon/progress_stop_state.go:1 added", "internal test fixture"}
	fields["next_step"] = "Finish bounded snapshot tests and update delivery"
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))

	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-1", "issue-1", "workspace-1")
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	if err := os.WriteFile(filepath.Join(repo, "progress.txt"), []byte("github_pat_SHOULD_NOT_LEAK\n"), 0o644); err != nil {
		t.Fatalf("write worktree change: %v", err)
	}
	res := tickAt(p, 2*time.Minute)
	if res.Cancel {
		t.Fatalf("unexpected cancel: %+v", res)
	}

	ref := p.writeForcedStopState("guard_hard_ceiling", "no_progress_timeout", progressguard.TriggerHardCeiling)
	if ref == nil || !ref.Available {
		t.Fatalf("stop snapshot ref = %+v, want available", ref)
	}
	if ref.RunID != "run-1" || ref.StopClass != "guard_hard_ceiling" || ref.StopSeq != 1 || ref.Ref != protocol.StopStateRelPath {
		t.Fatalf("unexpected ref identity: %+v", ref)
	}
	if !strings.HasPrefix(ref.Digest, "sha256:") || len(ref.Digest) != len("sha256:")+64 {
		t.Fatalf("digest = %q, want full sha256", ref.Digest)
	}

	path := filepath.Join(repo, protocol.StopStateRelPath)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat snapshot: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode = %o, want 600", info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if len(data) > protocol.MaxStopStateBytes {
		t.Fatalf("snapshot size = %d > %d", len(data), protocol.MaxStopStateBytes)
	}
	if strings.Contains(string(data), repo) {
		t.Fatalf("snapshot leaked absolute workdir path:\n%s", data)
	}
	if strings.Contains(string(data), "SHOULD_NOT_LEAK") && !strings.Contains(string(data), "[REDACTED]") {
		t.Fatalf("snapshot leaked credential-shaped text:\n%s", data)
	}

	snap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("readStopStateSnapshot: %v", err)
	}
	if snap.Schema != protocol.StopStateSchemaV1 || snap.TaskID != "run-1" || snap.IssueID != "issue-1" || snap.WorkspaceID != "workspace-1" {
		t.Fatalf("unexpected identity fields: %+v", snap)
	}
	if snap.StopSeq != 1 || snap.StopClass != "guard_hard_ceiling" || snap.StopReason != "no_progress_timeout" || snap.GuardTrigger != progressguard.TriggerHardCeiling {
		t.Fatalf("unexpected stop fields: %+v", snap)
	}
	if snap.Stage.Name != checkpointStatusInProgress || snap.Stage.Source != "checkpoint" {
		t.Fatalf("stage = %+v", snap.Stage)
	}
	if len(snap.Completed) != 2 || len(snap.Unfinished) == 0 || snap.NextStep == "" {
		t.Fatalf("checkpoint summaries missing: completed=%v unfinished=%v next=%q", snap.Completed, snap.Unfinished, snap.NextStep)
	}
	if !snap.CheckpointRef.Present || snap.CheckpointRef.RelativePath != progressguard.CheckpointRelPath || snap.CheckpointRef.Digest == "" {
		t.Fatalf("checkpoint_ref = %+v", snap.CheckpointRef)
	}
	if len(snap.Git.Worktrees) != 1 {
		t.Fatalf("git.worktrees = %+v", snap.Git.Worktrees)
	}
	wt := snap.Git.Worktrees[0]
	if wt.Branch == "" || wt.Branch == "unknown" || wt.HeadSHA == "" || wt.DirtyFileCount == 0 || wt.WorkingTreeDigest == "" {
		t.Fatalf("worktree summary incomplete: %+v", wt)
	}
	if snap.Snapshot.Truncated || snap.Snapshot.SizeBytes != len(data) || snap.Snapshot.Digest != ref.Digest {
		t.Fatalf("snapshot meta = %+v ref digest=%s size=%d", snap.Snapshot, ref.Digest, len(data))
	}
	if snap.LastEffectiveProgress.AcceptedCount != 1 || snap.LastEffectiveProgress.NoEffectiveEvidence || snap.LastEffectiveProgress.NoEvidenceReason != nil {
		t.Fatalf("last_effective_progress = %+v", snap.LastEffectiveProgress)
	}

	// A repeated write for the same run keeps one sequence and no temp files.
	ref2 := p.writeForcedStopState("guard_hard_ceiling", "no_progress_timeout", progressguard.TriggerHardCeiling)
	if ref2 == nil || !ref2.Available || ref2.StopSeq != 1 || ref2.Digest != ref.Digest {
		t.Fatalf("second ref = %+v, want available seq 1 with identical digest %s", ref2, ref.Digest)
	}
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), protocol.StopStateRelPath+".tmp-") {
			t.Fatalf("leftover temp file %q", entry.Name())
		}
	}
}

func TestStopStateSnapshotTruncatesToBound(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	fields := checkpointFields()
	evidence := make([]string, 32)
	for i := range evidence {
		evidence[i] = strings.Repeat("界", 499) + string(rune('a'+i%26))
	}
	fields["evidence"] = evidence
	fields["next_step"] = strings.Repeat("步", 1000)
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))

	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-bound", "issue-1", "workspace-1")
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	ref := p.writeForcedStopState("guard_hard_ceiling", "no_progress_timeout", progressguard.TriggerHardCeiling)
	if ref == nil || !ref.Available {
		t.Fatalf("large checkpoint ref = %+v, want available bounded snapshot", ref)
	}
	data, err := os.ReadFile(filepath.Join(repo, protocol.StopStateRelPath))
	if err != nil {
		t.Fatalf("read snapshot: %v", err)
	}
	if len(data) > protocol.MaxStopStateBytes {
		t.Fatalf("snapshot size = %d > %d", len(data), protocol.MaxStopStateBytes)
	}
	snap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("validate bounded snapshot: %v", err)
	}
	if !snap.Snapshot.Truncated {
		t.Fatalf("snapshot.truncated = false, want true after trimming %d-byte input", len(data))
	}
	if snap.Schema != protocol.StopStateSchemaV1 || snap.RunID != "run-bound" || snap.StopClass == "" || snap.StopSeq != 1 {
		t.Fatalf("required fields lost during truncation: %+v", snap)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode snapshot JSON: %v", err)
	}
	for _, field := range []string{"schema", "run_id", "task_id", "issue_id", "workspace_id", "stop_seq", "stopped_at", "stop_class", "stop_reason", "stage", "completed", "unfinished", "git", "artifacts", "last_effective_progress", "checkpoint_ref", "next_step", "missing_fields", "snapshot"} {
		if _, ok := decoded[field]; !ok {
			t.Errorf("snapshot missing required field %q", field)
		}
	}
}

func TestStopStateWriteFailureAndTimeoutDoNotBlockStop(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-fail", "issue-1", "workspace-1")
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	strikesBefore := p.strikes
	segmentBefore := p.segmentStartWall
	lastEffectiveBefore := p.lastEffectiveWall
	evidenceBefore := p.evidenceCount

	oldWrite := stopStateWriteFile
	oldTimeout := stopStateWriteTimeout
	t.Cleanup(func() {
		stopStateWriteFile = oldWrite
		stopStateWriteTimeout = oldTimeout
	})
	stopStateWriteFile = func(context.Context, string, []byte, *stopStateCommitGate, uint64) error {
		return errors.New("disk full")
	}
	ref := p.writeForcedStopState("failed", "agent_error", "")
	if ref == nil || ref.Available || ref.MissingReason == "" {
		t.Fatalf("failed write ref = %+v, want explicit unavailable reason", ref)
	}
	if ref.RunID != "run-fail" || ref.StopClass != "failed" {
		t.Fatalf("failed ref identity = %+v", ref)
	}
	if p.strikes != strikesBefore || !p.segmentStartWall.Equal(segmentBefore) || !p.lastEffectiveWall.Equal(lastEffectiveBefore) || p.evidenceCount != evidenceBefore {
		t.Fatalf("failed write mutated progress state: strikes=%d segment=%s last=%s evidence=%d", p.strikes, p.segmentStartWall, p.lastEffectiveWall, p.evidenceCount)
	}

	// Timeout also returns promptly with an explicit unavailable reference and
	// leaves the stop decision unblocked.
	p2 := newRunProgress(15*time.Minute, 0, testWallBase)
	p2.configureStopState("run-timeout", "issue-1", "workspace-1")
	p2.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	restoreBuild := stubStopStateBuildSnapshot(t)
	stopStateWriteTimeout = 30 * time.Millisecond
	blocked := make(chan struct{})
	writerDone := make(chan struct{})
	stopStateWriteFile = func(context.Context, string, []byte, *stopStateCommitGate, uint64) error {
		<-blocked
		close(writerDone)
		return nil
	}
	start := time.Now()
	ref2 := p2.writeForcedStopState("idle_watchdog", "idle_watchdog", "")
	elapsed := time.Since(start)
	close(blocked)
	<-writerDone
	restoreBuild()
	if ref2 == nil || ref2.Available || ref2.MissingReason != "write_timeout" {
		t.Fatalf("timeout ref = %+v, want unavailable write_timeout", ref2)
	}
	if elapsed > time.Second {
		t.Fatalf("stop-state timeout took %s, must stay bounded near configured timeout", elapsed)
	}
}

func TestStopStateExcludedFromEvidenceAndWriteProgress(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-evidence", "issue-1", "workspace-1")
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)

	for _, path := range []string{
		protocol.StopStateRelPath,
		protocol.StopStateRelPath + ".tmp-1-1",
		"." + protocol.StopStateRelPath + ".tmp-1-1",
		".multica/daemon_task_context.json",
		".multica/anything",
	} {
		if !evidenceExcludedPath(path) {
			t.Errorf("evidenceExcludedPath(%q) = false, want true", path)
		}
	}
	// D-6: the real atomic-write temp name shares the canonical prefix (one
	// leading dot) and is covered by the evidence/commit exclusions.
	tmpRel := stopStateTempRelPath(123, 1)
	if tmpRel != protocol.StopStateRelPath+".tmp-123-1" || strings.HasPrefix(tmpRel, "..") {
		t.Fatalf("stopStateTempRelPath = %q, want canonical-prefixed temp name", tmpRel)
	}
	if !evidenceExcludedPath(tmpRel) {
		t.Fatalf("evidenceExcludedPath(%q) = false, want true", tmpRel)
	}
	if evidenceExcludedPath("server/internal/daemon/progress_guard.go") {
		t.Fatalf("normal source path excluded from evidence")
	}

	evidenceBefore := p.evidenceCount
	strikesBefore := p.strikes
	segmentBefore := p.segmentStartWall
	lastBefore := p.lastEffectiveWall
	ledgerBefore := 0
	if p.ledger != nil {
		ledgerBefore = len(p.ledger.seen)
	}
	if ref := p.writeForcedStopState("guard_no_progress", "no_progress_timeout", progressguard.TriggerNoProgress); ref == nil || !ref.Available {
		t.Fatalf("write stop state ref = %+v", ref)
	}
	if p.evidenceCount != evidenceBefore || p.strikes != strikesBefore || !p.segmentStartWall.Equal(segmentBefore) || !p.lastEffectiveWall.Equal(lastBefore) {
		t.Fatalf("stop-state write counted as progress: evidence=%d strikes=%d segment=%s last=%s", p.evidenceCount, p.strikes, p.segmentStartWall, p.lastEffectiveWall)
	}
	if p.ledger != nil && len(p.ledger.seen) != ledgerBefore {
		t.Fatalf("stop-state write entered evidence ledger: before=%d after=%d", ledgerBefore, len(p.ledger.seen))
	}

	// Tool writes to the stop-state file are bookkeeping, never progress.
	p.recordToolUse("Write", "stop-write", map[string]any{"file_path": filepath.Join(repo, protocol.StopStateRelPath)}, time.Minute, testWallBase.Add(time.Minute))
	if ok, reason := p.recordToolResult("Write", "stop-write", false, "completed", time.Minute, testWallBase.Add(time.Minute)); ok || reason == "" {
		t.Fatalf("stop-state tool write = ok:%v reason:%q, want rejected bookkeeping", ok, reason)
	}
	if p.evidenceCount != evidenceBefore {
		t.Fatalf("stop-state tool write counted as progress: evidence=%d", p.evidenceCount)
	}

	// A worktree tick also must not count the stop-state file, its real temp
	// sibling left by a crash, or the .multica directory as new worktree
	// evidence.
	if err := os.WriteFile(filepath.Join(repo, tmpRel), []byte(`{"partial":true}`), 0o600); err != nil {
		t.Fatalf("write leftover stop-state temp: %v", err)
	}
	res := tickAt(p, 5*time.Minute)
	if res.Cancel {
		t.Fatalf("unexpected cancel after 5m: %+v", res)
	}
	if p.evidenceCount != evidenceBefore {
		t.Fatalf("stop-state file/temp counted as worktree evidence: count=%d", p.evidenceCount)
	}
	if p.strikes != strikesBefore || !p.segmentStartWall.Equal(segmentBefore) || !p.lastEffectiveWall.Equal(lastBefore) {
		t.Fatalf("stop-state temp file mutated progress state: strikes=%d segment=%s last=%s", p.strikes, p.segmentStartWall, p.lastEffectiveWall)
	}
}

func TestStopStateHandoffReferenceLineAndBound(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	fields := checkpointFields()
	fields["evidence"] = []string{strings.Repeat("证", 500), strings.Repeat("据", 500), strings.Repeat("链", 500)}
	fields["next_step"] = strings.Repeat("续", 900)
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-handoff", "issue-1", "workspace-1")
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	ref := p.writeForcedStopState("guard_hard_ceiling", "no_progress_timeout", progressguard.TriggerHardCeiling)
	if ref == nil || !ref.Available {
		t.Fatalf("ref = %+v, want available", ref)
	}
	p.cancelLocked(progressguard.TriggerHardCeiling, testWallBase.Add(45*time.Minute), &progressTickResult{})
	handoff := p.handoffText()
	if len(handoff) > progressguard.MaxHandoffBytes {
		t.Fatalf("handoff length = %d > %d", len(handoff), progressguard.MaxHandoffBytes)
	}
	if !strings.Contains(handoff, protocol.StopSnapshotReferencePrefix+" available") {
		t.Fatalf("handoff missing available stop snapshot line:\n%s", handoff)
	}
	if !strings.Contains(handoff, "run_id=run-handoff") || !strings.Contains(handoff, "digest="+ref.Digest) || !strings.Contains(handoff, "stop_class=guard_hard_ceiling") {
		t.Fatalf("handoff snapshot line missing ref fields:\n%s", handoff)
	}
	if !strings.HasSuffix(handoff, progressguard.ResumeHint) {
		t.Fatalf("handoff lost resume hint after adding snapshot line")
	}
	if strings.Contains(handoff, repo) {
		t.Fatalf("handoff leaked absolute workdir:\n%s", handoff)
	}

	// Unavailable snapshot writes also get an explicit line and stay bounded.
	p2 := newRunProgress(15*time.Minute, 0, testWallBase)
	p2.configureStopState("run-no-workdir", "issue-1", "workspace-1")
	p2.configure(progressguard.DefaultPolicy(15*time.Minute), "", true)
	if ref := p2.writeForcedStopState("failed", "agent_error", ""); ref == nil || ref.Available || ref.MissingReason != "no_workdir" {
		t.Fatalf("no-workdir ref = %+v, want unavailable no_workdir", ref)
	}
	p2.cancelLocked(progressguard.TriggerHardCeiling, testWallBase.Add(45*time.Minute), &progressTickResult{})
	handoff2 := p2.handoffText()
	if len(handoff2) > progressguard.MaxHandoffBytes || !strings.Contains(handoff2, protocol.StopSnapshotReferencePrefix+" unavailable") || !strings.Contains(handoff2, "reason=no_workdir") {
		t.Fatalf("unavailable handoff wrong (len=%d):\n%s", len(handoff2), handoff2)
	}
}

func TestGuardLoopWritesStopStateBeforeCancel(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	fields := checkpointFields()
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-guard", "issue-1", "workspace-1")
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)

	guardCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	var clock atomic.Int64
	clock.Store(int64(45 * time.Minute))
	var d Daemon
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runProgressGuardWithClocks(guardCtx, 15*time.Minute, p, nil, cancel, &fired,
			slog.New(slog.NewTextHandler(io.Discard, nil)),
			func() time.Duration { return time.Duration(clock.Load()) },
			func() time.Time { return testWallBase.Add(time.Duration(clock.Load())) },
			time.Millisecond)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !fired.Load() {
		time.Sleep(time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("guard did not fire at hard ceiling")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit after firing")
	}
	snap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("guard did not persist valid stop state before cancel: %v", err)
	}
	if snap.StopClass != "guard_hard_ceiling" || snap.StopReason != "no_progress_timeout" || snap.GuardTrigger != progressguard.TriggerHardCeiling {
		t.Fatalf("guard snapshot stop fields = %+v", snap)
	}
	handoff := p.handoffText()
	if !strings.Contains(handoff, protocol.StopSnapshotReferencePrefix+" available") {
		t.Fatalf("guard handoff missing snapshot reference:\n%s", handoff)
	}
}

func TestHandleTaskFailReportsStopSnapshot(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	rec := &daemonCallRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(r.URL.Path, body)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	d := newHandoffTestDaemon(srv.URL, time.Hour)
	d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		progress := runProgressFromContext(runCtx)
		progress.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
		progress.recordToolUse("Bash", "call-1", map[string]any{"command": "ls"}, time.Minute, testWallBase.Add(time.Minute))
		return TaskResult{
			Status:        "blocked",
			Comment:       "no progress guard: stopped",
			FailureReason: "no_progress_timeout",
			WorkDir:       repo,
		}, nil
	})
	task := Task{ID: "task-stop-snapshot", RuntimeID: "rt-1", IssueID: "issue-1", WorkspaceID: "workspace-1", Agent: &AgentData{Name: "test-agent"}}
	d.handleTask(context.Background(), task, newTestTaskSlot(0))

	_, fails, complete := rec.snapshot()
	if len(fails) != 1 || len(complete) != 0 {
		t.Fatalf("terminal calls: fails=%d complete=%d, want 1/0", len(fails), len(complete))
	}
	payload, _ := json.Marshal(fails[0])
	var parsed struct {
		StopSnapshot *protocol.StopSnapshotRef `json:"stop_snapshot"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		t.Fatalf("decode fail payload: %v", err)
	}
	if parsed.StopSnapshot == nil || !parsed.StopSnapshot.Available {
		t.Fatalf("fail payload stop_snapshot = %+v, want available", parsed.StopSnapshot)
	}
	if parsed.StopSnapshot.RunID != task.ID || parsed.StopSnapshot.StopClass == "" || parsed.StopSnapshot.Digest == "" {
		t.Fatalf("fail payload stop_snapshot fields = %+v", parsed.StopSnapshot)
	}
	if _, err := readStopStateSnapshot(repo); err != nil {
		t.Fatalf("reported snapshot not valid on disk: %v", err)
	}
}

func TestHandleTaskServerCancellationWritesSnapshotAndReportsRef(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	fields := checkpointFields()
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	rec := &daemonCallRecorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rec.record(r.URL.Path, body)
		if strings.HasSuffix(r.URL.Path, "/status") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"cancelled","failure_reason":"token_budget_exceeded","cancelled_by_type":"system"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	d := newHandoffTestDaemon(srv.URL, time.Hour)
	d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
		progress := runProgressFromContext(runCtx)
		progress.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
		return TaskResult{Status: "completed", WorkDir: repo}, nil
	})
	task := Task{ID: "task-server-cancel-snapshot", RuntimeID: "rt-1", IssueID: "issue-1", WorkspaceID: "workspace-1", Agent: &AgentData{Name: "test-agent"}}
	d.handleTask(context.Background(), task, newTestTaskSlot(0))

	acks, fails, complete := rec.snapshot()
	if len(fails) != 0 || len(complete) != 0 {
		t.Fatalf("terminal calls: fails=%d complete=%d, want 0/0", len(fails), len(complete))
	}
	if len(acks) != 1 {
		t.Fatalf("cancel-ack calls = %d, want 1", len(acks))
	}
	payload, _ := json.Marshal(acks[0])
	var parsed struct {
		StopSnapshot *protocol.StopSnapshotRef `json:"stop_snapshot"`
		WorkDir      string                    `json:"work_dir"`
	}
	if err := json.Unmarshal(payload, &parsed); err != nil {
		t.Fatalf("decode cancel-ack payload: %v", err)
	}
	if parsed.WorkDir != repo {
		t.Fatalf("cancel-ack work_dir = %q, want the run workdir %q", parsed.WorkDir, repo)
	}
	if parsed.StopSnapshot == nil || !parsed.StopSnapshot.Available {
		t.Fatalf("cancel-ack stop_snapshot = %+v, want available", parsed.StopSnapshot)
	}
	if parsed.StopSnapshot.RunID != task.ID || parsed.StopSnapshot.StopClass != "token_budget" || parsed.StopSnapshot.Ref != protocol.StopStateRelPath {
		t.Fatalf("cancel-ack stop_snapshot fields = %+v", parsed.StopSnapshot)
	}
	snap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("cancel snapshot invalid: %v", err)
	}
	if snap.StopClass != "token_budget" || snap.StopReason != "token_budget_exceeded" || snap.StopSeq != 1 {
		t.Fatalf("cancel snapshot fields = %+v", snap)
	}
}

func TestStopStateClassMappingForTerminalResults(t *testing.T) {
	cases := []struct {
		name      string
		result    TaskResult
		wantClass string
		wantNil   bool
	}{
		{name: "completed", result: TaskResult{Status: "completed"}, wantNil: true},
		{name: "explicit member cancel", result: TaskResult{Status: "cancelled", FailureReason: "cancelled"}, wantNil: true},
		{name: "no progress", result: TaskResult{Status: "blocked", FailureReason: "no_progress_timeout"}, wantClass: "guard_no_progress"},
		{name: "wall clock", result: TaskResult{Status: "blocked", FailureReason: "wall_clock_exceeded"}, wantClass: "wall_clock"},
		{name: "timeout status", result: TaskResult{Status: "timeout"}, wantClass: "wall_clock"},
		{name: "idle watchdog", result: TaskResult{Status: "blocked", FailureReason: "idle_watchdog"}, wantClass: "idle_watchdog"},
		{name: "runtime", result: TaskResult{Status: "cancelled", FailureReason: "runtime_offline"}, wantClass: "runtime_offline"},
		{name: "failed generic", result: TaskResult{Status: "failed", FailureReason: "agent_error"}, wantClass: "failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := initEvidenceGitRepo(t)
			p := newRunProgress(15*time.Minute, 0, testWallBase)
			p.configureStopState("run-"+tc.name, "issue-1", "workspace-1")
			p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
			ref := p.writeStopStateForTaskResult(tc.result)
			if tc.wantNil {
				if ref != nil {
					t.Fatalf("ref = %+v, want nil", ref)
				}
				if stopSnapshotFileExists(repo) {
					t.Fatalf("stop-state file written for non-forced result")
				}
				return
			}
			if ref == nil || !ref.Available {
				t.Fatalf("ref = %+v, want available", ref)
			}
			snap, err := readStopStateSnapshot(repo)
			if err != nil {
				t.Fatalf("snapshot invalid: %v", err)
			}
			if snap.StopClass != tc.wantClass {
				t.Fatalf("stop_class = %q, want %q", snap.StopClass, tc.wantClass)
			}
		})
	}
}

func TestPersistedTerminalReportRoundTripsStopSnapshot(t *testing.T) {
	ref := protocol.StopSnapshotRef{
		Available: true, RunID: "run-1", Digest: "sha256:" + strings.Repeat("a", 64),
		StopClass: "guard_hard_ceiling", StopSeq: 1, Ref: protocol.StopStateRelPath,
	}
	report := terminalTaskReport{
		kind: terminalTaskReportFail, taskID: "run-1", errorMessage: "stopped",
		failureReason: "no_progress_timeout", stopSnapshot: ref, stopSnapshotSet: true,
	}
	record, err := persistedTerminalReport(report, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("persistedTerminalReport: %v", err)
	}
	back, err := record.terminalReport()
	if err != nil {
		t.Fatalf("terminalReport: %v", err)
	}
	if back != report {
		t.Fatalf("round-trip report = %+v, want %+v", back, report)
	}
	if !back.stopSnapshotSet || back.stopSnapshot != ref {
		t.Fatalf("round-trip snapshot = %+v set=%v, want %+v", back.stopSnapshot, back.stopSnapshotSet, ref)
	}
}
