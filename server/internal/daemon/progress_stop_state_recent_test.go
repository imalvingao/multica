package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func isRecentStopSnapshot(s *stopStateSnapshot) bool {
	return s != nil && s.StopClass == "" && s.StopReason == stopStateRecentReason
}

func waitForRecentStopSnapshot(t *testing.T, workDir string, ready func(*stopStateSnapshot) bool) (*stopStateSnapshot, []byte) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		snap, err := readStopStateSnapshot(workDir)
		if err == nil && ready(snap) {
			data, readErr := os.ReadFile(filepath.Join(workDir, protocol.StopStateRelPath))
			if readErr != nil {
				t.Fatalf("read recent stop snapshot: %v", readErr)
			}
			return snap, data
		}
		if time.Now().After(deadline) {
			if err != nil {
				t.Fatalf("recent stop snapshot never became readable: %v", err)
			}
			t.Fatalf("recent stop snapshot did not reach expected state: %+v", snap)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitForStopStateRefreshIdle(t *testing.T, p *runProgress) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		inFlight := p.stopStateRefreshInFlight
		p.mu.Unlock()
		if !inFlight {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("recent stop-state refresh did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func newRecentStopStateProgress(t *testing.T, workDir string) *runProgress {
	t.Helper()
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-recent", "issue-1", "workspace-1")
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.DefaultPolicy(15*time.Minute), workDir, true)
	return p
}

// stubStopStateBuildSnapshot makes snapshot building deterministic and instant
// for tests that shorten stopStateWriteTimeout to exercise the write phase.
// Without it, git scanning inside buildStopStateSnapshot can consume the short
// timeout before the writer seam is ever invoked. The returned restore func
// re-installs the real builder (also registered with t.Cleanup).
func stubStopStateBuildSnapshot(t *testing.T) func() {
	t.Helper()
	oldBuild := stopStateBuildSnapshot
	stopStateBuildSnapshot = func(input stopStateBuildInput, _ time.Time) (*stopStateSnapshot, []byte, error) {
		stoppedAt := input.StoppedAt
		if stoppedAt.IsZero() {
			stoppedAt = time.Now().UTC()
		}
		snap := &stopStateSnapshot{
			Schema:        protocol.StopStateSchemaV1,
			RunID:         input.RunID,
			TaskID:        input.RunID,
			IssueID:       input.IssueID,
			WorkspaceID:   input.WorkspaceID,
			StopSeq:       input.StopSeq,
			StoppedAt:     stoppedAt.UTC().Format(time.RFC3339),
			StopClass:     input.StopClass,
			StopReason:    input.StopReason,
			GuardTrigger:  input.GuardTrigger,
			Stage:         stopStateStage{Name: "unknown", Source: "unknown"},
			Completed:     []string{},
			Unfinished:    []string{},
			Git:           stopStateGit{Worktrees: []stopStateWorktree{}},
			Artifacts:     []stopStateArtifact{},
			NextStep:      "unknown",
			MissingFields: []string{},
		}
		snap.NormalizeLists()
		snap.Snapshot.Digest = "sha256:" + computeStopStateDigest(snap)
		data, err := json.Marshal(snap)
		if err != nil {
			return nil, nil, err
		}
		snap.Snapshot.SizeBytes = len(data)
		data, err = json.Marshal(snap)
		if err != nil {
			return nil, nil, err
		}
		return snap, data, nil
	}
	restored := false
	restore := func() {
		if restored {
			return
		}
		restored = true
		stopStateBuildSnapshot = oldBuild
	}
	t.Cleanup(restore)
	return restore
}

// AC-R17/R19: a progress tick and an accepted checkpoint refresh the recent
// persisted snapshot, the file stays readable across a daemon restart, and a
// later final stop replaces the pre-stop class/digest atomically.
func TestRecentStopStateRefreshOnProgressTickAndStateChange(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)

	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on baseline tick: %+v", res)
	}
	first, data := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s)
	})
	waitForStopStateRefreshIdle(t, p)
	if first.StopReason != stopStateRecentReason || first.StopSeq != 1 {
		t.Fatalf("recent snapshot stop fields = class=%q reason=%q seq=%d", first.StopClass, first.StopReason, first.StopSeq)
	}
	// D-8: a recent refresh is not a stop decision, so it omits the enumerated
	// stop_class field rather than persisting an out-of-contract class.
	if strings.Contains(string(data), `"stop_class"`) {
		t.Fatalf("recent snapshot persisted stop_class:\n%s", data)
	}
	if !slices.Contains(first.MissingFields, "stop_class=not_stopped") {
		t.Fatalf("recent snapshot missing_fields = %v, want stop_class=not_stopped", first.MissingFields)
	}
	if !strings.HasPrefix(first.Snapshot.Digest, "sha256:") || len(data) > protocol.MaxStopStateBytes {
		t.Fatalf("recent snapshot digest=%q size=%d", first.Snapshot.Digest, len(data))
	}
	if strings.Contains(string(data), repo) {
		t.Fatalf("recent snapshot leaked absolute workdir:\n%s", data)
	}
	countAfterBaseline := p.evidenceCount

	// A worktree change accepted on the next tick refreshes the digest without
	// changing the final stop sequence or counting the write as progress.
	if err := os.WriteFile(filepath.Join(repo, "progress.txt"), []byte("real progress\n"), 0o644); err != nil {
		t.Fatalf("write worktree progress: %v", err)
	}
	if res := tickAt(p, 2*time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on progress tick: %+v", res)
	}
	second, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s) && s.Snapshot.Digest != first.Snapshot.Digest
	})
	waitForStopStateRefreshIdle(t, p)
	if second.StopSeq != first.StopSeq || second.StopReason != stopStateRecentReason {
		t.Fatalf("recent refresh changed stop identity: %+v", second)
	}
	if p.evidenceCount != countAfterBaseline+1 {
		t.Fatalf("evidence count = %d, want %d (refresh write must not count as progress)", p.evidenceCount, countAfterBaseline+1)
	}

	// A new checkpoint is another substantive state change and forces a
	// refresh even within the periodic interval.
	fields := checkpointFields()
	fields["summary"] = "Accepted checkpoint refreshed the recent state snapshot"
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	if res := tickAt(p, 2*time.Minute+10*time.Second); res.Cancel {
		t.Fatalf("unexpected cancel on checkpoint tick: %+v", res)
	}
	third, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s) && s.Snapshot.Digest != second.Snapshot.Digest &&
			s.CheckpointRef.Present && len(s.Completed) > 0
	})
	waitForStopStateRefreshIdle(t, p)

	// Simulate a daemon restart reading the same workdir, then a final stop on
	// the restarted state: the recent file is readable before the final write
	// and the final stop atomically replaces it with the real stop class.
	restarted := newRunProgress(15*time.Minute, 0, testWallBase)
	restarted.configureStopState("run-recent", "issue-1", "workspace-1")
	restarted.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	beforeRestartStop, err := readStopStateSnapshot(repo)
	if err != nil || beforeRestartStop.Snapshot.Digest != third.Snapshot.Digest {
		t.Fatalf("restarted reader digest = %+v, err=%v; want %s", beforeRestartStop, err, third.Snapshot.Digest)
	}
	final := restarted.writeForcedStopState("wall_clock", "wall_clock_exceeded", "")
	if final == nil || !final.Available || final.StopClass != "wall_clock" || final.StopSeq != 1 {
		t.Fatalf("final ref after restart = %+v", final)
	}
	finalSnap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("read final snapshot: %v", err)
	}
	if finalSnap.StopClass != "wall_clock" || finalSnap.StopReason != "wall_clock_exceeded" || finalSnap.Snapshot.Digest != final.Digest {
		t.Fatalf("final snapshot = %+v, ref = %+v", finalSnap, final)
	}
	if finalSnap.Snapshot.Digest == third.Snapshot.Digest {
		t.Fatalf("final stop did not replace recent snapshot digest %s", third.Snapshot.Digest)
	}
}

// AC-R17/R19: a slow or failing recent refresh is asynchronous, bounded, and
// never replaces the last valid reference or mutates progress/budget state.
func TestRecentStopStateRefreshFailureDoesNotBlockOrOverwriteValidSnapshot(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)

	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on baseline tick: %+v", res)
	}
	old, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s)
	})
	waitForStopStateRefreshIdle(t, p)

	oldWrite := stopStateWriteFile
	oldTimeout := stopStateWriteTimeout
	t.Cleanup(func() {
		stopStateWriteFile = oldWrite
		stopStateWriteTimeout = oldTimeout
	})
	restoreBuild := stubStopStateBuildSnapshot(t)
	blocked := make(chan struct{})
	started := make(chan struct{}, 1)
	stopStateWriteFile = func(context.Context, string, []byte, *stopStateCommitGate, uint64) error {
		started <- struct{}{}
		<-blocked
		return errors.New("disk temporarily unavailable")
	}
	stopStateWriteTimeout = 25 * time.Millisecond

	fields := checkpointFields()
	fields["summary"] = "A checkpoint arrived while the snapshot writer was stuck"
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	start := time.Now()
	res := tickAt(p, 2*time.Minute)
	elapsed := time.Since(start)
	if res.Cancel {
		t.Fatalf("unexpected cancel while snapshot writer stuck: %+v", res)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("tick blocked on recent snapshot refresh for %s", elapsed)
	}
	// The refresh must have started without holding the tick open.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("recent snapshot refresh never invoked the bounded writer")
	}
	evidenceAfterTick := p.evidenceCount
	strikesAfterTick := p.strikes
	lastEffectiveAfterTick := p.lastEffectiveWall
	close(blocked)
	waitForStopStateRefreshIdle(t, p)

	stillOld, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("read preserved snapshot: %v", err)
	}
	if stillOld.Snapshot.Digest != old.Snapshot.Digest || !isRecentStopSnapshot(stillOld) {
		t.Fatalf("failed refresh replaced valid snapshot: got %+v, want digest %s", stillOld, old.Snapshot.Digest)
	}
	ref := p.currentStopSnapshotRef()
	if ref == nil || !ref.Available || ref.Digest != old.Snapshot.Digest {
		t.Fatalf("failed refresh replaced last valid ref: %+v", ref)
	}
	if p.evidenceCount != evidenceAfterTick || p.strikes != strikesAfterTick || !p.lastEffectiveWall.Equal(lastEffectiveAfterTick) {
		t.Fatalf("refresh failure mutated progress state: evidence=%d strikes=%d last=%s", p.evidenceCount, p.strikes, p.lastEffectiveWall)
	}

	// The next successful refresh still lands after the writer recovers.
	stopStateWriteFile = oldWrite
	stopStateWriteTimeout = oldTimeout
	restoreBuild()
	fields["summary"] = "The checkpoint after writer recovery refreshed the snapshot"
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	if res := tickAt(p, 3*time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on recovery tick: %+v", res)
	}
	recovered, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s) && s.Snapshot.Digest != old.Snapshot.Digest
	})
	if recovered.Stage.Source != "checkpoint" {
		t.Fatalf("recovered snapshot stage = %+v, want checkpoint source", recovered.Stage)
	}
	waitForStopStateRefreshIdle(t, p)
}

// D-4 / AC-R18: the snapshot scans every M1-authorized root in stable order,
// labels peer roots without absolute paths, and remains bounded.
func TestStopStateSnapshotIncludesAuthorizedPeerRoots(t *testing.T) {
	runRepo := initEvidenceGitRepo(t)
	peerTwo := initEvidenceGitRepo(t)
	peerThree := initEvidenceGitRepo(t)
	if err := os.WriteFile(filepath.Join(peerTwo, "peer-two.txt"), []byte("peer two work\n"), 0o644); err != nil {
		t.Fatalf("write peer two change: %v", err)
	}
	if err := os.WriteFile(filepath.Join(peerThree, "peer-three.txt"), []byte("peer three work\n"), 0o644); err != nil {
		t.Fatalf("write peer three change: %v", err)
	}

	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-roots", "issue-1", "workspace-1")
	p.configureEvidence(progressEvidenceConfig{})
	p.configure(progressguard.DefaultPolicy(15*time.Minute), runRepo, true)
	// Peer two is intentionally duplicated to prove root hints are deduplicated
	// and assigned in enumeration order.
	p.evidenceRoots = []progressEvidenceRoot{
		{path: runRepo, id: "current", current: true},
		{path: peerTwo, id: "cross:two"},
		{path: peerTwo, id: "cross:two-dup"},
		{path: peerThree, id: "cross:three"},
	}

	ref := p.writeForcedStopState("guard_hard_ceiling", "no_progress_timeout", progressguard.TriggerHardCeiling)
	if ref == nil || !ref.Available {
		t.Fatalf("multi-root ref = %+v, want available", ref)
	}
	snap, err := readStopStateSnapshot(runRepo)
	if err != nil {
		t.Fatalf("read multi-root snapshot: %v", err)
	}
	if len(snap.Git.Worktrees) != 3 {
		t.Fatalf("worktrees = %+v, want 3 authorized roots", snap.Git.Worktrees)
	}
	wantHints := []string{"run", "authorized_2", "authorized_3"}
	for i, want := range wantHints {
		wt := snap.Git.Worktrees[i]
		if wt.RootHint != want {
			t.Fatalf("worktree[%d].root_hint = %q, want %q (%+v)", i, wt.RootHint, want, snap.Git.Worktrees)
		}
		if wt.HeadSHA == "" || wt.WorkingTreeDigest == "" || !strings.HasPrefix(wt.WorkingTreeDigest, "sha256:") {
			t.Fatalf("worktree[%d] summary incomplete: %+v", i, wt)
		}
	}
	if len(snap.Artifacts) != 3 {
		t.Fatalf("commit artifacts = %+v, want one per root", snap.Artifacts)
	}
	for i, want := range wantHints {
		if snap.Artifacts[i].Kind != "commit" || snap.Artifacts[i].RootHint != want {
			t.Fatalf("artifact[%d] = %+v, want commit on %q", i, snap.Artifacts[i], want)
		}
	}
	data, err := os.ReadFile(filepath.Join(runRepo, protocol.StopStateRelPath))
	if err != nil {
		t.Fatalf("read multi-root snapshot file: %v", err)
	}
	if len(data) > protocol.MaxStopStateBytes {
		t.Fatalf("multi-root snapshot size = %d > %d", len(data), protocol.MaxStopStateBytes)
	}
	for _, path := range []string{runRepo, peerTwo, peerThree} {
		if strings.Contains(string(data), path) {
			t.Fatalf("multi-root snapshot leaked absolute workdir %q:\n%s", path, data)
		}
	}
}

// D-5: a failed server status lookup still produces one bounded best-effort
// snapshot, preserving an already recorded watchdog/guard class.
func TestWriteStopStateFromServerStateFailureWritesBestEffortSnapshot(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-state-error", "issue-1", "workspace-1")
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	ref := p.writeStopStateFromServerState(TaskStatusState{}, errors.New("task status unavailable"))
	if ref == nil || !ref.Available {
		t.Fatalf("state-error ref = %+v, want available best-effort snapshot", ref)
	}
	if ref.StopClass != "system_cancelled" || ref.StopSeq != 1 {
		t.Fatalf("state-error ref class/seq = %q/%d, want system_cancelled/1", ref.StopClass, ref.StopSeq)
	}
	snap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("read state-error snapshot: %v", err)
	}
	if snap.StopClass != "system_cancelled" || snap.StopReason != "server_state_unavailable" {
		t.Fatalf("state-error snapshot stop fields = %+v", snap)
	}

	// Preserve a watchdog/guard stop class written earlier in the same run.
	repo2 := initEvidenceGitRepo(t)
	p2 := newRunProgress(15*time.Minute, 0, testWallBase)
	p2.configureStopState("run-state-error-watchdog", "issue-1", "workspace-1")
	p2.configure(progressguard.DefaultPolicy(15*time.Minute), repo2, true)
	if pre := p2.writeForcedStopState("idle_watchdog", "idle_watchdog", ""); pre == nil || !pre.Available {
		t.Fatalf("prewrite watchdog snapshot = %+v", pre)
	}
	ref2 := p2.writeStopStateFromServerState(TaskStatusState{}, errors.New("task status unavailable"))
	if ref2 == nil || !ref2.Available || ref2.StopClass != "idle_watchdog" {
		t.Fatalf("state-error ref after watchdog = %+v, want idle_watchdog", ref2)
	}
	snap2, err := readStopStateSnapshot(repo2)
	if err != nil || snap2.StopClass != "idle_watchdog" || snap2.StopReason != "idle_watchdog" {
		t.Fatalf("state-error watchdog snapshot = %+v, err=%v", snap2, err)
	}

	// Without a workdir the failure is still explicit, never nil.
	p3 := newRunProgress(15*time.Minute, 0, testWallBase)
	p3.configureStopState("run-state-error-empty", "issue-1", "workspace-1")
	p3.configure(progressguard.DefaultPolicy(15*time.Minute), "", true)
	ref3 := p3.writeStopStateFromServerState(TaskStatusState{}, errors.New("task status unavailable"))
	if ref3 == nil || ref3.Available || ref3.MissingReason != "no_workdir" {
		t.Fatalf("no-workdir state-error ref = %+v, want unavailable no_workdir", ref3)
	}
}

// Observation coverage: idle/tool watchdog, wall-clock drain, runtime-offline
// and token-budget server states all persist their mapped stop class.
func TestWriteStopStateFromServerStateClassMapping(t *testing.T) {
	cases := []struct {
		name       string
		state      TaskStatusState
		wantClass  string
		wantReason string
	}{
		{name: "idle watchdog", state: TaskStatusState{Status: "failed", FailureReason: "idle_watchdog"}, wantClass: "idle_watchdog", wantReason: "idle_watchdog"},
		{name: "tool watchdog", state: TaskStatusState{Status: "failed", FailureReason: "tool_watchdog"}, wantClass: "tool_watchdog", wantReason: "tool_watchdog"},
		{name: "wall clock drain", state: TaskStatusState{Status: "cancelled", FailureReason: "wall_clock_exceeded"}, wantClass: "wall_clock", wantReason: "wall_clock_exceeded"},
		{name: "runtime offline", state: TaskStatusState{Status: "cancelled", FailureReason: "runtime_offline"}, wantClass: "runtime_offline", wantReason: "runtime_offline"},
		{name: "token budget", state: TaskStatusState{Status: "cancelled", FailureReason: "token_budget_exceeded"}, wantClass: "token_budget", wantReason: "token_budget_exceeded"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := initEvidenceGitRepo(t)
			p := newRunProgress(15*time.Minute, 0, testWallBase)
			p.configureStopState("run-"+strings.ReplaceAll(tc.name, " ", "-"), "issue-1", "workspace-1")
			p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
			ref := p.writeStopStateFromServerState(tc.state, nil)
			if ref == nil || !ref.Available || ref.StopClass != tc.wantClass {
				t.Fatalf("ref = %+v, want available class %q", ref, tc.wantClass)
			}
			snap, err := readStopStateSnapshot(repo)
			if err != nil {
				t.Fatalf("read snapshot: %v", err)
			}
			if snap.StopClass != tc.wantClass || snap.StopReason != tc.wantReason {
				t.Fatalf("snapshot stop = %q/%q, want %q/%q", snap.StopClass, snap.StopReason, tc.wantClass, tc.wantReason)
			}
		})
	}

	// Non-forced terminal states still write nothing.
	repo := initEvidenceGitRepo(t)
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configureStopState("run-completed", "issue-1", "workspace-1")
	p.configure(progressguard.DefaultPolicy(15*time.Minute), repo, true)
	if ref := p.writeStopStateFromServerState(TaskStatusState{Status: "completed"}, nil); ref != nil {
		t.Fatalf("completed state wrote snapshot ref %+v", ref)
	}
	if stopSnapshotFileExists(repo) {
		t.Fatal("completed state wrote a stop snapshot file")
	}
}

// Recent refreshes stop once a final stop decision exists, so an in-flight
// timer cannot race a final class onto disk.
func TestRecentStopStateRefreshSkippedAfterFinalStop(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)
	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel: %+v", res)
	}
	waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool { return isRecentStopSnapshot(s) })
	waitForStopStateRefreshIdle(t, p)
	final := p.writeForcedStopState("guard_no_progress", "no_progress_timeout", progressguard.TriggerNoProgress)
	if final == nil || !final.Available {
		t.Fatalf("final ref = %+v", final)
	}

	var writes atomic.Int32
	oldWrite := stopStateWriteFile
	t.Cleanup(func() { stopStateWriteFile = oldWrite })
	stopStateWriteFile = func(context.Context, string, []byte, *stopStateCommitGate, uint64) error {
		writes.Add(1)
		return nil
	}
	p.mu.Lock()
	p.stopStateRefreshInFlight = false
	p.stopStateRefreshAt = time.Time{}
	p.scheduleStopStateRefreshLocked(testWallBase.Add(2*time.Minute), true)
	p.mu.Unlock()
	time.Sleep(20 * time.Millisecond)
	if writes.Load() != 0 {
		t.Fatalf("post-final refresh wrote %d time(s), want 0", writes.Load())
	}
	snap, err := readStopStateSnapshot(repo)
	if err != nil || snap.StopClass != "guard_no_progress" {
		t.Fatalf("final snapshot after skipped refresh = %+v, err=%v", snap, err)
	}
}

func TestRecentStopStateRefreshOnEvidenceAccept(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)
	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on baseline tick: %+v", res)
	}
	first, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s)
	})
	waitForStopStateRefreshIdle(t, p)

	if err := os.WriteFile(filepath.Join(repo, "accepted.txt"), []byte("accepted evidence\n"), 0o644); err != nil {
		t.Fatalf("write accepted evidence: %v", err)
	}
	p.mu.Lock()
	before := p.evidenceCount
	p.recordEvidenceAcceptLocked("worktree_git", "run", 2*time.Minute, testWallBase.Add(2*time.Minute), 1, false, nil)
	p.mu.Unlock()

	second, _ := waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s) && s.Snapshot.Digest != first.Snapshot.Digest
	})
	waitForStopStateRefreshIdle(t, p)
	if second.StopReason != stopStateRecentReason || second.LastEffectiveProgress.AcceptedCount == 0 || second.LastEffectiveProgress.NoEffectiveEvidence {
		t.Fatalf("evidence-triggered snapshot = %+v", second)
	}
	p.mu.Lock()
	after := p.evidenceCount
	p.mu.Unlock()
	if after != before+1 {
		t.Fatalf("evidence count = %d, want %d (refresh write must not count as evidence)", after, before+1)
	}
}

func TestRecentStopStateRefreshForcedByProgressReminder(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)
	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on baseline tick: %+v", res)
	}
	waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s)
	})
	waitForStopStateRefreshIdle(t, p)

	oldWrite := stopStateWriteFile
	var writes atomic.Int32
	stopStateWriteFile = func(ctx context.Context, path string, data []byte, gate *stopStateCommitGate, epoch uint64) error {
		writes.Add(1)
		return oldWrite(ctx, path, data, gate, epoch)
	}
	t.Cleanup(func() { stopStateWriteFile = oldWrite })

	// Put the throttle timestamp at the current wall time so a non-forced
	// refresh would be skipped; the reminder must force the write anyway.
	p.mu.Lock()
	p.stopStateRefreshAt = testWallBase.Add(15 * time.Minute)
	p.mu.Unlock()
	res := tickAt(p, 15*time.Minute)
	if res.Nudge == nil {
		t.Fatalf("15m tick did not emit a reminder: %+v", res)
	}
	deadline := time.Now().Add(3 * time.Second)
	for writes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if writes.Load() == 0 {
		t.Fatal("reminder did not force a recent stop-state refresh")
	}
	waitForStopStateRefreshIdle(t, p)
}

// D-7 / AC-R18/R19: a recent refresh that times out but later finishes its
// write must not replace the final stop snapshot. The commit gate rejects the
// stale epoch and cleans up its temp file.
func TestRecentStopStateTimedOutWriteCannotOverwriteFinalSnapshot(t *testing.T) {
	repo := initEvidenceGitRepo(t)
	p := newRecentStopStateProgress(t, repo)
	if res := tickAt(p, time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel on baseline tick: %+v", res)
	}
	waitForRecentStopSnapshot(t, repo, func(s *stopStateSnapshot) bool {
		return isRecentStopSnapshot(s)
	})
	waitForStopStateRefreshIdle(t, p)

	oldWrite := stopStateWriteFile
	oldTimeout := stopStateWriteTimeout
	t.Cleanup(func() {
		stopStateWriteFile = oldWrite
		stopStateWriteTimeout = oldTimeout
	})
	restoreBuild := stubStopStateBuildSnapshot(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	lateDone := make(chan error, 1)
	stopStateWriteFile = func(_ context.Context, workDir string, data []byte, gate *stopStateCommitGate, epoch uint64) error {
		started <- struct{}{}
		<-release
		// Deliberately pass a live context: the commit gate's epoch fence must
		// reject this stale writer even without timeout cancellation.
		err := oldWrite(context.Background(), workDir, data, gate, epoch)
		lateDone <- err
		return err
	}
	stopStateWriteTimeout = 25 * time.Millisecond

	fields := checkpointFields()
	fields["summary"] = "checkpoint during blocked refresh"
	writeCheckpointFile(t, repo, checkpointJSON(t, fields))
	if res := tickAt(p, 2*time.Minute); res.Cancel {
		t.Fatalf("unexpected cancel while refresh blocked: %+v", res)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("recent refresh never reached the bounded writer")
	}
	waitForStopStateRefreshIdle(t, p)

	// Final stop uses the real writer and must land after the timed-out refresh.
	stopStateWriteFile = oldWrite
	stopStateWriteTimeout = oldTimeout
	restoreBuild()
	final := p.writeForcedStopState("guard_no_progress", "no_progress_timeout", progressguard.TriggerNoProgress)
	if final == nil || !final.Available {
		t.Fatalf("final ref = %+v, want available", final)
	}
	finalSnap, err := readStopStateSnapshot(repo)
	if err != nil {
		t.Fatalf("read final snapshot: %v", err)
	}
	if finalSnap.StopClass != "guard_no_progress" || finalSnap.Snapshot.Digest != final.Digest {
		t.Fatalf("final snapshot before late release = class=%q digest=%q ref=%+v", finalSnap.StopClass, finalSnap.Snapshot.Digest, final)
	}

	close(release)
	lateErr := <-lateDone
	if !errors.Is(lateErr, errStopStateWriteSuperseded) {
		t.Fatalf("late refresh write error = %v, want errStopStateWriteSuperseded", lateErr)
	}
	// Let the timed-out write goroutine finish reporting to its buffered channel.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		matches, _ := filepath.Glob(filepath.Join(repo, protocol.StopStateRelPath+".tmp-*"))
		legacyMatches, _ := filepath.Glob(filepath.Join(repo, "."+protocol.StopStateRelPath+".tmp-*"))
		after, readErr := readStopStateSnapshot(repo)
		if len(matches) == 0 && len(legacyMatches) == 0 && readErr == nil &&
			after.StopClass == "guard_no_progress" && after.Snapshot.Digest == final.Digest {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	matches, _ := filepath.Glob(filepath.Join(repo, protocol.StopStateRelPath+".tmp-*"))
	after, readErr := readStopStateSnapshot(repo)
	t.Fatalf("late timed-out refresh overwrote final snapshot or left temp: matches=%v snapshot=%+v err=%v", matches, after, readErr)
}
