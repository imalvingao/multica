package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	stopStateMaxListItems = 32
	stopStateMaxItemRunes = 200
	stopStateMaxNextStep  = 1000
	// A periodic progress refresh is a recent-state snapshot, not a final stop
	// decision. The v1 contract enumerates actual stop classes only, so a
	// recent snapshot omits stop_class (and declares it missing); the server
	// records the actual stop class when it cites this snapshot.
	stopStateRecentClass  = ""
	stopStateRecentReason = "recent_snapshot"
)

type stopStateWriteFunc func(ctx context.Context, workDir string, data []byte, gate *stopStateCommitGate, epoch uint64) error

type stopStateBuildFunc func(input stopStateBuildInput, deadline time.Time) (*stopStateSnapshot, []byte, error)

var (
	// stopStateWriteTimeout bounds the best-effort pre-stop snapshot write.
	// The stop decision is never delayed or cancelled because of this timeout;
	// tests may shorten it through this seam (it is not a business threshold).
	stopStateWriteTimeout = 2 * time.Second
	// stopStateRefreshInterval throttles periodic recent-state refreshes so a
	// long run cannot rewrite the file faster than once per interval. A state
	// change (accepted evidence/checkpoint or a reminder) bypasses the throttle
	// while still sharing the single in-flight writer.
	stopStateRefreshInterval                    = time.Minute
	stopStateWriteFile       stopStateWriteFunc = writeStopStateFileAtomic
	// stopStateBuildSnapshot is the snapshot builder seam. Tests that shorten
	// stopStateWriteTimeout replace it so the build phase cannot race the write
	// timeout they are exercising; production always uses buildStopStateSnapshot.
	stopStateBuildSnapshot      stopStateBuildFunc = buildStopStateSnapshot
	stopStateNow                                   = time.Now
	stopStateTempSeq            atomic.Uint64
	errStopStateWriteSuperseded = errors.New("stop_state_write_superseded")
)

// stopStateCommitGate serializes snapshot replacement with epoch fencing. Every
// write attempt begins a new epoch; the final write advances the epoch again,
// so a timed-out refresh writer can never rename its stale snapshot after the
// final one.
type stopStateCommitGate struct {
	mu    sync.Mutex
	epoch atomic.Uint64
}

func (g *stopStateCommitGate) begin() uint64 {
	return g.epoch.Add(1)
}

func (g *stopStateCommitGate) invalidate() {
	// Wait out any rename already past its epoch check so no stale replacement
	// can land after the timeout returns to the caller.
	g.mu.Lock()
	g.epoch.Add(1)
	g.mu.Unlock()
}

func (g *stopStateCommitGate) rename(ctx context.Context, epoch uint64, tmp, target string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if g.epoch.Load() != epoch {
		return errStopStateWriteSuperseded
	}
	return os.Rename(tmp, target)
}

type stopStateStage struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

type stopStateWorktree struct {
	RootHint          string `json:"root_hint"`
	Branch            string `json:"branch"`
	HeadSHA           string `json:"head_sha"`
	DirtyFileCount    int    `json:"dirty_file_count"`
	WorkingTreeDigest string `json:"working_tree_digest"`
}

type stopStateGit struct {
	Worktrees []stopStateWorktree `json:"worktrees"`
}

type stopStateArtifact struct {
	Kind     string `json:"kind"`
	RootHint string `json:"root_hint"`
	Locator  string `json:"locator"`
	Digest   string `json:"digest,omitempty"`
}

type stopStateLastProgress struct {
	At                  string  `json:"at"`
	Kind                string  `json:"kind"`
	AcceptedCount       int     `json:"accepted_count"`
	Digest              string  `json:"digest"`
	NoEffectiveEvidence bool    `json:"no_effective_evidence"`
	NoEvidenceReason    *string `json:"no_evidence_reason"`
}

type stopStateCheckpointRef struct {
	Present      bool   `json:"present"`
	RelativePath string `json:"relative_path"`
	Digest       string `json:"digest"`
}

type stopStateMeta struct {
	Digest    string `json:"digest"`
	SizeBytes int    `json:"size_bytes"`
	Truncated bool   `json:"truncated"`
}

// stopStateSnapshot is the bounded multica.stop_state.v1 document persisted in
// <workdir>/.multica-stop-state.json before a forced stop. It intentionally
// contains only whitelisted summaries and relative locators: no file contents,
// tool logs, credentials, or absolute host paths.
type stopStateSnapshot struct {
	Schema                string                 `json:"schema"`
	RunID                 string                 `json:"run_id"`
	TaskID                string                 `json:"task_id"`
	IssueID               string                 `json:"issue_id"`
	WorkspaceID           string                 `json:"workspace_id"`
	StopSeq               int64                  `json:"stop_seq"`
	StoppedAt             string                 `json:"stopped_at"`
	StopClass             string                 `json:"stop_class,omitempty"`
	StopReason            string                 `json:"stop_reason"`
	GuardTrigger          string                 `json:"guard_trigger"`
	Stage                 stopStateStage         `json:"stage"`
	Completed             []string               `json:"completed"`
	Unfinished            []string               `json:"unfinished"`
	Git                   stopStateGit           `json:"git"`
	Artifacts             []stopStateArtifact    `json:"artifacts"`
	LastEffectiveProgress stopStateLastProgress  `json:"last_effective_progress"`
	CheckpointRef         stopStateCheckpointRef `json:"checkpoint_ref"`
	NextStep              string                 `json:"next_step"`
	MissingFields         []string               `json:"missing_fields"`
	Snapshot              stopStateMeta          `json:"snapshot"`
}

// stopStateAuthorizedRoot is one M1-authorized worktree scanned for the
// bounded git summary. RootHint is the public-safe label persisted in the
// snapshot; Path is never serialized.
type stopStateAuthorizedRoot struct {
	Path     string
	RootHint string
}

type stopStateBuildInput struct {
	RunID                 string
	IssueID               string
	WorkspaceID           string
	WorkDir               string
	AuthorizedRoots       []stopStateAuthorizedRoot
	StopSeq               int64
	StoppedAt             time.Time
	StopClass             string
	StopReason            string
	GuardTrigger          string
	Checkpoint            *acceptedCheckpoint
	CheckpointDigest      string
	CheckpointReadReason  string
	Worktree              *stopStateWorktree
	EvidenceCount         int
	EffectiveEvidenceKind string
	LastEffectiveAt       time.Time
	LastEvidenceAt        time.Time
	EvidenceDigest        string
	HasEffectiveEvidence  bool
	Scan                  func(root string) (evidenceSnapshot, bool, error)
}

func (p *runProgress) configureStopState(taskID, issueID, workspaceID string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stopTaskID = strings.TrimSpace(taskID)
	p.stopIssueID = strings.TrimSpace(issueID)
	p.stopWorkspaceID = strings.TrimSpace(workspaceID)
}

func (p *runProgress) currentStopSnapshotRef() *protocol.StopSnapshotRef {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopRef == nil {
		return nil
	}
	return p.stopRef.Clone()
}

func (p *runProgress) currentStopClass() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopClass
}

func (p *runProgress) currentWorkDir() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.workDir
}

// writeStopStateForGuard synchronously waits (bounded) for the best-effort
// pre-stop snapshot write before the guard cancels the run.
func (p *runProgress) writeStopStateForGuard(trigger, reason string) *protocol.StopSnapshotRef {
	stopClass := "guard_no_progress"
	if trigger == progressguard.TriggerHardCeiling {
		stopClass = "guard_hard_ceiling"
	}
	if strings.TrimSpace(reason) == "" {
		reason = "no_progress_timeout"
	}
	return p.writeForcedStopState(stopClass, reason, trigger)
}

// stopStateAuthorizedRootsLocked snapshots the current M1-authorized root set
// for the bounded git summary. The current run root is always hint "run"; peer
// roots follow in enumeration order as authorized_2, authorized_3, ... so no
// absolute path is serialized.
func (p *runProgress) stopStateAuthorizedRootsLocked() []stopStateAuthorizedRoot {
	roots := make([]stopStateAuthorizedRoot, 0, len(p.evidenceRoots))
	seen := map[string]struct{}{}
	add := func(path, hint string) bool {
		path = strings.TrimSpace(path)
		if path == "" {
			return false
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			return false
		}
		seen[clean] = struct{}{}
		roots = append(roots, stopStateAuthorizedRoot{Path: clean, RootHint: hint})
		return true
	}
	currentAdded := false
	for _, root := range p.evidenceRoots {
		if root.current || root.id == "current" {
			if add(firstNonEmpty(root.path, p.workDir), "run") {
				currentAdded = true
			}
		}
	}
	if !currentAdded && p.workDir != "" {
		add(p.workDir, "run")
	}
	next := 2
	for _, root := range p.evidenceRoots {
		if root.current || root.id == "current" {
			continue
		}
		if add(root.path, fmt.Sprintf("authorized_%d", next)) {
			next++
		}
	}
	return roots
}

// captureStopStateInputLocked reads the consistent snapshot inputs. The caller
// holds p.mu; no progress timer, budget, strike, or evidence field is changed.
func (p *runProgress) captureStopStateInputLocked(now time.Time, seq int64, stopClass, stopReason, trigger string) (stopStateBuildInput, string, string) {
	workDir := p.workDir
	taskID := p.stopTaskID
	checkpoint := p.accepted
	var checkpointCopy *acceptedCheckpoint
	if checkpoint != nil {
		cp := *checkpoint
		cp.Evidence = append([]string(nil), checkpoint.Evidence...)
		checkpointCopy = &cp
	}
	lastEvidence := time.Time{}
	if p.lastEvidenceAt != nil {
		lastEvidence = *p.lastEvidenceAt
	}
	rootDigest := ""
	if p.workDir != "" {
		if d := p.rootDigests["current"]; d != "" {
			rootDigest = d
		}
	}
	input := stopStateBuildInput{
		RunID:                 taskID,
		IssueID:               p.stopIssueID,
		WorkspaceID:           p.stopWorkspaceID,
		WorkDir:               workDir,
		AuthorizedRoots:       p.stopStateAuthorizedRootsLocked(),
		StopSeq:               seq,
		StoppedAt:             now,
		StopClass:             stopClass,
		StopReason:            stopReason,
		GuardTrigger:          trigger,
		Checkpoint:            checkpointCopy,
		EvidenceCount:         p.evidenceCount,
		EffectiveEvidenceKind: p.effectiveEvidenceKind,
		LastEffectiveAt:       p.lastEffectiveWall,
		LastEvidenceAt:        lastEvidence,
		EvidenceDigest:        rootDigest,
		HasEffectiveEvidence:  p.evidenceCount > 0,
		Scan:                  p.scanRootEvidence,
	}
	return input, workDir, taskID
}

// scheduleStopStateRefreshLocked queues a throttled, asynchronous recent-state
// refresh. The caller holds p.mu. A state change forces a refresh; ordinary
// progress ticks share the interval throttle. At most one writer is in flight,
// and a refresh is dropped once a final stop decision is recorded.
func (p *runProgress) scheduleStopStateRefreshLocked(wallNow time.Time, force bool) {
	if p == nil || !p.armed || p.workDir == "" || p.stopStateFinalized || p.stopClass != "" {
		return
	}
	if p.stopStateRefreshInFlight {
		if force {
			p.stopStateRefreshPending = true
		}
		return
	}
	if wallNow.IsZero() {
		wallNow = stopStateNow()
	}
	if !force && !p.stopStateRefreshAt.IsZero() && wallNow.Sub(p.stopStateRefreshAt) < stopStateRefreshInterval {
		return
	}
	p.stopStateRefreshInFlight = true
	p.stopStateRefreshAt = wallNow.UTC()
	go p.refreshRecentStopState()
}

// refreshRecentStopState persists the latest run state through the same
// bounded atomic writer used by final stops. Failures are silent to progress
// and never replace the last valid reference; tests can shorten the write
// timeout seam to inject failures.
func (p *runProgress) refreshRecentStopState() {
	defer func() {
		p.mu.Lock()
		p.stopStateRefreshInFlight = false
		pending := p.stopStateRefreshPending && !p.stopStateFinalized && p.stopClass == ""
		if pending {
			p.stopStateRefreshPending = false
			p.stopStateRefreshInFlight = true
			p.stopStateRefreshAt = stopStateNow().UTC()
		}
		p.mu.Unlock()
		if pending {
			go p.refreshRecentStopState()
		}
	}()

	p.stopStateMu.Lock()
	defer p.stopStateMu.Unlock()

	p.mu.Lock()
	if p.stopStateFinalized || p.stopClass != "" || !p.armed || p.workDir == "" {
		p.mu.Unlock()
		return
	}
	seq := p.stopSeq
	if seq <= 0 {
		seq = 1
	}
	input, workDir, taskID := p.captureStopStateInputLocked(stopStateNow().UTC(), seq, stopStateRecentClass, stopStateRecentReason, "")
	p.mu.Unlock()
	if workDir == "" || taskID == "" {
		return
	}
	ref := p.writeStopStateBounded(input, workDir, taskID, stopStateRecentClass, seq)
	if ref == nil || !ref.Available {
		return
	}
	p.mu.Lock()
	if !p.stopStateFinalized && p.stopClass == "" {
		clone := ref.Clone()
		p.stopRef = clone
		if p.cancelSnapshot != nil {
			p.cancelSnapshot.stopRef = clone.Clone()
		}
	}
	p.mu.Unlock()
}

func (p *runProgress) writeStopStateBounded(input stopStateBuildInput, workDir, taskID, stopClass string, seq int64) *protocol.StopSnapshotRef {
	writeTimeout := stopStateWriteTimeout
	writeFile := stopStateWriteFile
	buildSnapshot := stopStateBuildSnapshot
	deadline := time.Now().Add(writeTimeout)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	epoch := p.stopStateGate.begin()
	type writeResult struct {
		snap *stopStateSnapshot
		data []byte
		err  error
	}
	ch := make(chan writeResult, 1)
	go func() {
		snap, data, err := buildSnapshot(input, deadline)
		if err != nil {
			ch <- writeResult{err: err}
			return
		}
		if time.Now().After(deadline) {
			ch <- writeResult{err: errors.New("write_timeout")}
			return
		}
		if err := writeFile(ctx, workDir, data, &p.stopStateGate, epoch); err != nil {
			ch <- writeResult{err: err}
			return
		}
		ch <- writeResult{snap: snap, data: data}
	}()

	timer := time.NewTimer(writeTimeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		if res.err != nil || res.snap == nil {
			reason := "write_failed"
			if res.err != nil {
				reason = stopStateFailureReason(res.err)
			}
			ref := unavailableStopSnapshotRef(taskID, stopClass, reason)
			ref.StopSeq = seq
			return ref
		}
		digest := strings.TrimPrefix(res.snap.Snapshot.Digest, "sha256:")
		ref := &protocol.StopSnapshotRef{
			Available: true,
			RunID:     taskID,
			Digest:    "sha256:" + digest,
			StopClass: stopClass,
			StopSeq:   seq,
			Ref:       protocol.StopStateRelPath,
		}
		protocol.SanitizeStopSnapshotRef(ref)
		return ref
	case <-timer.C:
		// Cancel and invalidate any in-flight writer before returning the
		// timeout; a late rename must not replace a later final snapshot.
		cancel()
		p.stopStateGate.invalidate()
		ref := unavailableStopSnapshotRef(taskID, stopClass, "write_timeout")
		ref.StopSeq = seq
		return ref
	}
}

// writeForcedStopState persists the bounded stop snapshot and returns its
// reference (available on success, explicit unavailable on any failure/timeout).
// It never mutates progress timers, strikes, budgets, evidence counters, or the
// evidence ledger.
func (p *runProgress) writeForcedStopState(stopClass, stopReason, trigger string) *protocol.StopSnapshotRef {
	if p == nil {
		return unavailableStopSnapshotRef("", stopClass, "no_progress_state")
	}
	if stopClass == "" {
		stopClass = "failed"
	}
	if stopReason == "" {
		stopReason = stopClass
	}
	now := stopStateNow().UTC()

	// One forced-stop class/sequence per run: a later final write refreshes the
	// same run snapshot instead of minting a second sequence. Marking the final
	// decision before waiting on the writer makes an in-flight refresh skip
	// instead of overwriting the final snapshot.
	p.mu.Lock()
	if p.stopClass == "" {
		p.stopClass = stopClass
		p.stopReason = stopReason
		p.stopGuardTrigger = trigger
		p.stopSeq = 1
		p.stopStoppedAt = now
	} else {
		stopClass = p.stopClass
		stopReason = p.stopReason
		trigger = p.stopGuardTrigger
	}
	if !p.stopStoppedAt.IsZero() {
		now = p.stopStoppedAt
	} else {
		p.stopStoppedAt = now
	}
	seq := p.stopSeq
	if seq <= 0 {
		seq = 1
		p.stopSeq = seq
	}
	p.stopStateFinalized = true
	p.stopStateRefreshPending = false
	input, workDir, taskID := p.captureStopStateInputLocked(now, seq, stopClass, stopReason, trigger)
	p.mu.Unlock()

	p.stopStateMu.Lock()
	defer p.stopStateMu.Unlock()

	if taskID == "" {
		taskID = p.stopTaskID
	}
	if workDir == "" {
		ref := unavailableStopSnapshotRef(taskID, stopClass, "no_workdir")
		ref.StopSeq = seq
		p.rememberStopSnapshotRef(ref)
		return ref
	}

	ref := p.writeStopStateBounded(input, workDir, taskID, stopClass, seq)
	p.rememberStopSnapshotRef(ref)
	return ref.Clone()
}

func stopStateFailureReason(err error) string {
	if err == nil {
		return "write_failed"
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "timeout"):
		return "write_timeout"
	case strings.Contains(msg, "permission"), strings.Contains(msg, "denied"):
		return "write_permission_denied"
	case strings.Contains(msg, "no such file"), strings.Contains(msg, "not exist"):
		return "workdir_unavailable"
	default:
		return "write_failed"
	}
}

func unavailableStopSnapshotRef(runID, stopClass, reason string) *protocol.StopSnapshotRef {
	ref := &protocol.StopSnapshotRef{
		Available:     false,
		RunID:         runID,
		StopClass:     stopClass,
		Ref:           protocol.StopStateRelPath,
		MissingReason: reason,
	}
	protocol.SanitizeStopSnapshotRef(ref)
	return ref
}

func (p *runProgress) rememberStopSnapshotRef(ref *protocol.StopSnapshotRef) {
	if p == nil || ref == nil {
		return
	}
	clone := ref.Clone()
	p.mu.Lock()
	p.stopRef = clone
	if p.cancelSnapshot != nil {
		p.cancelSnapshot.stopRef = clone.Clone()
	}
	p.mu.Unlock()
}

// writeStopStateFromServerState writes the final daemon snapshot after the
// server moved the task to a terminal/forced-stop state. Non-forced terminal
// states (completed, plain user cancel) return nil.
func (p *runProgress) writeStopStateFromServerState(state TaskStatusState, stateErr error) *protocol.StopSnapshotRef {
	if p == nil {
		return nil
	}
	if stateErr != nil {
		if trigger := p.cancelTrigger(); trigger != "" {
			return p.writeStopStateForGuard(trigger, "no_progress_timeout")
		}
		// The status lookup itself failed (for example the server became
		// unreachable after the cancel signal). Still make one bounded,
		// best-effort write so recovery has an explicit final snapshot rather
		// than only a stale refresh or no file at all. Preserve a stop class
		// already recorded by a watchdog/guard write.
		if class := p.currentStopClass(); class != "" {
			return p.writeForcedStopState(class, p.currentStopReason(), p.currentGuardTrigger())
		}
		return p.writeForcedStopState("system_cancelled", "server_state_unavailable", "")
	}
	stopClass, stopReason, forced := stopClassForServerState(state)
	if !forced {
		return nil
	}
	return p.writeForcedStopState(stopClass, stopReason, state.ProgressTrigger)
}

func stopClassForServerState(state TaskStatusState) (string, string, bool) {
	reason := strings.TrimSpace(state.FailureReason)
	trigger := strings.TrimSpace(state.ProgressTrigger)
	switch state.Status {
	case "failed":
		if reason == "" {
			reason = "failed"
		}
		return stopClassForFailureReason(reason, "failed", trigger), reason, true
	case "cancelled":
		if reason == "" {
			return "", "", false
		}
		switch reason {
		case "no_progress_timeout":
			class := "guard_no_progress"
			if trigger == progressguard.TriggerHardCeiling {
				class = "guard_hard_ceiling"
			}
			return class, reason, true
		case "token_budget_exceeded":
			return "token_budget", reason, true
		case "wall_clock_exceeded", "timeout":
			return "wall_clock", reason, true
		}
		if strings.HasPrefix(reason, "runtime_") {
			return "runtime_offline", reason, true
		}
		return "system_cancelled", reason, true
	case "blocked":
		if reason == "" {
			return "", "", false
		}
		return stopClassForFailureReason(reason, "blocked", trigger), reason, true
	default:
		return "", "", false
	}
}

func stopClassForFailureReason(reason, status, trigger string) string {
	reason = strings.TrimSpace(reason)
	switch {
	case reason == "no_progress_timeout":
		if trigger == progressguard.TriggerHardCeiling {
			return "guard_hard_ceiling"
		}
		return "guard_no_progress"
	case reason == "wall_clock_exceeded" || reason == "timeout":
		return "wall_clock"
	case reason == "token_budget_exceeded":
		return "token_budget"
	case reason == "idle_watchdog":
		return "idle_watchdog"
	case reason == "tool_watchdog":
		return "tool_watchdog"
	case strings.HasPrefix(reason, "runtime_"):
		return "runtime_offline"
	case status == "cancelled":
		return "system_cancelled"
	default:
		return "failed"
	}
}

// writeStopStateForTaskResult maps a daemon-side terminal result to the
// pre-stop snapshot class and writes it before the terminal callback.
func (p *runProgress) writeStopStateForTaskResult(result TaskResult) *protocol.StopSnapshotRef {
	if p == nil || result.Status == "completed" {
		return nil
	}
	if p.currentStopClass() != "" {
		// A more specific guard/watchdog/server-stop snapshot already captured
		// this stop sequence; refresh its final state without changing class.
		ref := p.currentStopSnapshotRef()
		class, reason := "", ""
		if ref != nil {
			class = ref.StopClass
			if existing := p.currentStopReason(); existing != "" {
				reason = existing
			}
		}
		if class == "" {
			class = "failed"
		}
		if reason == "" {
			reason = resultStopReason(result)
		}
		return p.writeForcedStopState(class, reason, p.currentGuardTrigger())
	}
	if result.Status == "cancelled" {
		reason := strings.TrimSpace(result.FailureReason)
		if reason == "" || reason == "cancelled" {
			return nil
		}
	}
	reason := resultStopReason(result)
	class := stopClassForFailureReason(reason, result.Status, p.cancelTrigger())
	if result.Status == "blocked" && reason == "idle_watchdog" {
		class = "idle_watchdog"
	}
	return p.writeForcedStopState(class, reason, p.cancelTrigger())
}

func resultStopReason(result TaskResult) string {
	if reason := strings.TrimSpace(result.FailureReason); reason != "" && reason != "cancelled" {
		return reason
	}
	switch result.Status {
	case "no_progress_timeout":
		return "no_progress_timeout"
	case "timeout":
		return "wall_clock_exceeded"
	case "idle_watchdog":
		return "idle_watchdog"
	case "blocked":
		return "blocked"
	case "cancelled":
		return "system_cancelled"
	default:
		return "failed"
	}
}

func (p *runProgress) currentStopReason() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopReason
}

func (p *runProgress) currentGuardTrigger() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopGuardTrigger
}

func buildStopStateSnapshot(input stopStateBuildInput, deadline time.Time) (*stopStateSnapshot, []byte, error) {
	now := input.StoppedAt
	if now.IsZero() {
		now = stopStateNow().UTC()
	}
	snap := &stopStateSnapshot{
		Schema:       protocol.StopStateSchemaV1,
		RunID:        input.RunID,
		TaskID:       input.RunID,
		IssueID:      input.IssueID,
		WorkspaceID:  input.WorkspaceID,
		StopSeq:      input.StopSeq,
		StoppedAt:    now.UTC().Format(time.RFC3339),
		StopClass:    input.StopClass,
		StopReason:   input.StopReason,
		GuardTrigger: input.GuardTrigger,
		Stage:        stopStateStage{Name: "unknown", Source: "unknown"},
		Completed:    []string{},
		Unfinished:   []string{},
		Git:          stopStateGit{Worktrees: []stopStateWorktree{}},
		Artifacts:    []stopStateArtifact{},
		CheckpointRef: stopStateCheckpointRef{
			Present:      false,
			RelativePath: progressguard.CheckpointRelPath,
			Digest:       "unknown",
		},
		NextStep:      "unknown",
		MissingFields: []string{},
	}
	if strings.TrimSpace(input.StopClass) == "" {
		// A recent-state refresh is not a stop decision. Keep stop_class absent
		// instead of inventing an out-of-contract enum value; stop_reason marks
		// the refresh and missing_fields records the omission explicitly.
		snap.MissingFields = append(snap.MissingFields, "stop_class=not_stopped")
	}

	// Read the current checkpoint file read-only; the snapshot never mutates
	// the agent checkpoint or feeds it into evidence acceptance.
	checkpoint := input.Checkpoint
	checkpointDigest := input.CheckpointDigest
	if data, _, reject, err := readCheckpointFile(input.WorkDir); err == nil && reject == "" {
		if cp, reason, _ := parseAndValidateCheckpoint(data); reason == "" {
			checkpoint = &cp
			sum := sha256.Sum256(data)
			checkpointDigest = "sha256:" + hex.EncodeToString(sum[:])
		}
	} else if input.CheckpointReadReason != "" {
		snap.MissingFields = append(snap.MissingFields, "checkpoint="+input.CheckpointReadReason)
	}
	if checkpoint != nil {
		snap.Stage = stopStateStage{Name: firstNonEmpty(checkpoint.Status, "unknown"), Source: "checkpoint"}
		snap.Completed = boundedSummaryList(checkpoint.Evidence, stopStateMaxListItems, stopStateMaxItemRunes)
		if checkpoint.Status == checkpointStatusBlocked && strings.TrimSpace(checkpoint.BlockedReason) != "" {
			snap.Unfinished = boundedSummaryList([]string{"blocked: " + checkpoint.BlockedReason}, 1, stopStateMaxItemRunes)
		} else if next := strings.TrimSpace(checkpoint.NextStep); next != "" {
			snap.Unfinished = boundedSummaryList([]string{next}, 1, stopStateMaxItemRunes)
		}
		if next := strings.TrimSpace(checkpoint.NextStep); next != "" {
			snap.NextStep = truncateUTF8Bytes(redactStopStateText(next), stopStateMaxNextStep)
		} else if checkpoint.Status == checkpointStatusBlocked {
			snap.NextStep = truncateUTF8Bytes(redactStopStateText("resolve blocked condition: "+checkpoint.BlockedReason), stopStateMaxNextStep)
		} else {
			snap.MissingFields = append(snap.MissingFields, "next_step=checkpoint_missing")
		}
		if checkpointDigest != "" {
			snap.CheckpointRef = stopStateCheckpointRef{Present: true, RelativePath: progressguard.CheckpointRelPath, Digest: checkpointDigest}
			snap.Artifacts = append(snap.Artifacts, stopStateArtifact{
				Kind: "checkpoint", RootHint: "run", Locator: progressguard.CheckpointRelPath, Digest: checkpointDigest,
			})
		}
	} else {
		snap.MissingFields = append(snap.MissingFields, "stage.source=unknown", "completed=no_checkpoint", "unfinished=no_checkpoint", "next_step=no_checkpoint")
	}

	// Scan every M1-authorized worktree for a bounded git state summary. The
	// current run root uses root_hint "run"; peers use authorized_2, ... in
	// order. No file contents or absolute paths are persisted in the snapshot,
	// only counts, labels and digests.
	roots := input.AuthorizedRoots
	if len(roots) == 0 && input.WorkDir != "" {
		roots = []stopStateAuthorizedRoot{{Path: input.WorkDir, RootHint: "run"}}
	}
	var runWorktree *stopStateWorktree
	var firstWorktreeDigest string
	scan := input.Scan
	if scan == nil {
		scan = scanWorktreeEvidence
	}
	for _, root := range roots {
		if root.Path == "" {
			continue
		}
		hint := strings.TrimSpace(root.RootHint)
		if hint == "" {
			hint = "run"
		}
		isRun := hint == "run"
		snapEvidence, ok, err := scan(root.Path)
		if err == nil && ok && snapEvidence.Digest != "" && snapEvidence.RootGit {
			branch := readWorktreeBranch(root.Path)
			digest := "sha256:" + snapEvidence.Digest
			worktree := stopStateWorktree{
				RootHint: hint, Branch: branch, HeadSHA: snapEvidence.Head,
				DirtyFileCount: snapEvidence.Files, WorkingTreeDigest: digest,
			}
			snap.Git.Worktrees = append(snap.Git.Worktrees, worktree)
			if firstWorktreeDigest == "" {
				firstWorktreeDigest = digest
			}
			if isRun {
				wt := worktree
				runWorktree = &wt
			}
			if snapEvidence.Head != "" {
				snap.Artifacts = append(snap.Artifacts, stopStateArtifact{Kind: "commit", RootHint: hint, Locator: snapEvidence.Head, Digest: digest})
			}
		} else if isRun && (err != nil || !ok || !snapEvidence.RootGit) {
			// A non-git workdir is valid; record that no git summary exists.
			snap.MissingFields = append(snap.MissingFields, "git=not_a_worktree")
		}
	}
	if len(roots) > 0 && runWorktree == nil && checkpoint == nil && input.HasEffectiveEvidence {
		snap.Stage = stopStateStage{Name: "worktree_evidence", Source: "evidence"}
		if snap.NextStep == "unknown" {
			snap.NextStep = "Inspect the saved worktree/branch state and continue the unfinished task."
		}
		snap.MissingFields = append(snap.MissingFields, "completed=unknown", "unfinished=unknown")
	}

	// Last effective progress and evidence summary.
	lastAt := "unknown"
	if !input.LastEffectiveAt.IsZero() {
		lastAt = input.LastEffectiveAt.UTC().Format(time.RFC3339)
	}
	kind := input.EffectiveEvidenceKind
	if kind == "" {
		kind = "none"
	}
	evidenceDigest := input.EvidenceDigest
	if runWorktree != nil && evidenceDigest == "" {
		evidenceDigest = strings.TrimPrefix(runWorktree.WorkingTreeDigest, "sha256:")
	}
	if evidenceDigest == "" && firstWorktreeDigest != "" {
		evidenceDigest = strings.TrimPrefix(firstWorktreeDigest, "sha256:")
	}
	if evidenceDigest != "" && !strings.HasPrefix(evidenceDigest, "sha256:") {
		evidenceDigest = "sha256:" + evidenceDigest
	}
	if evidenceDigest == "" {
		evidenceDigest = "unknown"
	}
	snap.LastEffectiveProgress = stopStateLastProgress{
		At:                  lastAt,
		Kind:                kind,
		AcceptedCount:       input.EvidenceCount,
		Digest:              evidenceDigest,
		NoEffectiveEvidence: !input.HasEffectiveEvidence,
	}
	if !input.HasEffectiveEvidence {
		reason := "no_effective_evidence_recorded"
		if input.Checkpoint == nil && checkpoint == nil {
			reason = "no_effective_evidence_recorded; no_checkpoint"
		}
		snap.LastEffectiveProgress.NoEvidenceReason = &reason
	}
	if input.LastEvidenceAt.IsZero() && !input.LastEffectiveAt.IsZero() {
		// LastEffectiveAt already carries the accepted progress wall time.
		_ = input.LastEvidenceAt
	}

	snap.NormalizeLists()
	snap.MissingFields = dedupeStrings(snap.MissingFields)

	// Enforce the 16 KiB bound by trimming optional lists/fields while keeping
	// schema, run/stop identity, evidence summary, artifacts and next_step core.
	for attempt := 0; attempt < 64; attempt++ {
		digest := computeStopStateDigest(snap)
		snap.Snapshot.Digest = "sha256:" + digest
		var data []byte
		var err error
		// SizeBytes participates in the encoded document; iterate until the
		// recorded size matches the final encoded byte length.
		for sizeAttempt := 0; sizeAttempt < 8; sizeAttempt++ {
			data, err = json.Marshal(snap)
			if err != nil {
				return nil, nil, err
			}
			if snap.Snapshot.SizeBytes == len(data) {
				break
			}
			snap.Snapshot.SizeBytes = len(data)
		}
		data, err = json.Marshal(snap)
		if err != nil {
			return nil, nil, err
		}
		snap.Snapshot.SizeBytes = len(data)
		data, err = json.Marshal(snap)
		if err != nil {
			return nil, nil, err
		}
		if len(data) <= protocol.MaxStopStateBytes {
			if time.Now().After(deadline) {
				return nil, nil, errors.New("write_timeout")
			}
			return snap, data, nil
		}
		snap.Snapshot.Truncated = true
		if !trimStopStateOptional(snap) {
			return nil, nil, fmt.Errorf("stop state snapshot exceeds %d bytes after trimming", protocol.MaxStopStateBytes)
		}
	}
	return nil, nil, fmt.Errorf("stop state snapshot exceeds %d bytes", protocol.MaxStopStateBytes)

}

func computeStopStateDigest(snap *stopStateSnapshot) string {
	copySnap := *snap
	copySnap.Snapshot = stopStateMeta{}
	copySnap.Completed = append([]string(nil), snap.Completed...)
	copySnap.Unfinished = append([]string(nil), snap.Unfinished...)
	copySnap.Artifacts = append([]stopStateArtifact(nil), snap.Artifacts...)
	copySnap.Git.Worktrees = append([]stopStateWorktree(nil), snap.Git.Worktrees...)
	copySnap.MissingFields = append([]string(nil), snap.MissingFields...)
	data, _ := json.Marshal(copySnap)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func trimStopStateOptional(snap *stopStateSnapshot) bool {
	if len(snap.Git.Worktrees) > 1 {
		snap.Git.Worktrees = snap.Git.Worktrees[:len(snap.Git.Worktrees)-1]
		return true
	}
	if len(snap.Artifacts) > 1 {
		snap.Artifacts = snap.Artifacts[:len(snap.Artifacts)-1]
		return true
	}
	if len(snap.Completed) > 0 {
		snap.Completed = snap.Completed[:len(snap.Completed)-1]
		return true
	}
	if len(snap.Unfinished) > 1 {
		snap.Unfinished = snap.Unfinished[:len(snap.Unfinished)-1]
		return true
	}
	if len(snap.MissingFields) > 0 {
		snap.MissingFields = snap.MissingFields[:len(snap.MissingFields)-1]
		return true
	}
	if len(snap.NextStep) > 120 {
		snap.NextStep = truncateUTF8Bytes(snap.NextStep, len(snap.NextStep)/2)
		return true
	}
	if len(snap.Stage.Name) > 80 {
		snap.Stage.Name = truncateUTF8Bytes(snap.Stage.Name, len(snap.Stage.Name)/2)
		return true
	}
	if len(snap.StopReason) > 120 {
		snap.StopReason = truncateUTF8Bytes(snap.StopReason, len(snap.StopReason)/2)
		return true
	}
	if len(snap.Artifacts) == 1 {
		snap.Artifacts = snap.Artifacts[:0]
		return true
	}
	if len(snap.Git.Worktrees) == 1 {
		snap.Git.Worktrees = snap.Git.Worktrees[:0]
		return true
	}
	return false
}

func (s *stopStateSnapshot) NormalizeLists() {
	if s.Completed == nil {
		s.Completed = []string{}
	}
	if s.Unfinished == nil {
		s.Unfinished = []string{}
	}
	if s.Git.Worktrees == nil {
		s.Git.Worktrees = []stopStateWorktree{}
	}
	if s.Artifacts == nil {
		s.Artifacts = []stopStateArtifact{}
	}
	if s.MissingFields == nil {
		s.MissingFields = []string{}
	}
}

func boundedSummaryList(items []string, maxItems, maxRunes int) []string {
	out := make([]string, 0, min(len(items), maxItems))
	for _, item := range items {
		item = strings.TrimSpace(redactStopStateText(item))
		if item == "" {
			continue
		}
		item = truncateRunes(item, maxRunes)
		out = append(out, item)
		if len(out) >= maxItems {
			break
		}
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes]) + "…"
}

func redactStopStateText(value string) string {
	// The daemon cannot import service redaction rules here without creating a
	// package cycle; snapshot content only includes checkpoint summaries that
	// are already whitelisted/agent-authored. Strip control characters and
	// common credential-shaped tokens conservatively.
	value = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, value)
	fields := strings.Fields(value)
	for i, field := range fields {
		lower := strings.ToLower(field)
		if strings.HasPrefix(lower, "sk-") || strings.HasPrefix(lower, "ghp_") || strings.HasPrefix(lower, "gho_") ||
			strings.HasPrefix(lower, "github_pat_") || strings.HasPrefix(lower, "mat_") || strings.HasPrefix(lower, "bearer") {
			fields[i] = "[REDACTED]"
		}
	}
	return strings.Join(fields, " ")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func dedupeStrings(items []string) []string {
	seen := map[string]struct{}{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}

func readWorktreeBranch(workDir string) string {
	gitPath := filepath.Join(workDir, ".git")
	info, err := os.Lstat(gitPath)
	if err != nil {
		return "unknown"
	}
	headPath := filepath.Join(gitPath, "HEAD")
	if !info.IsDir() {
		if info.Mode()&os.ModeSymlink != 0 {
			return "unknown"
		}
		data, err := os.ReadFile(gitPath)
		if err != nil {
			return "unknown"
		}
		line := strings.TrimSpace(string(data))
		if !strings.HasPrefix(line, "gitdir:") {
			return "unknown"
		}
		gitDir := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
		if !filepath.IsAbs(gitDir) {
			gitDir = filepath.Join(workDir, gitDir)
		}
		if resolved, err := util.ResolveSymlinks(gitDir); err == nil {
			gitDir = resolved
		}
		headPath = filepath.Join(gitDir, "HEAD")
	}
	head, err := os.ReadFile(headPath)
	if err != nil {
		return "unknown"
	}
	line := strings.TrimSpace(string(head))
	if strings.HasPrefix(line, "ref:") {
		ref := strings.TrimSpace(strings.TrimPrefix(line, "ref:"))
		if strings.HasPrefix(ref, "refs/heads/") {
			return strings.TrimPrefix(ref, "refs/heads/")
		}
		return ref
	}
	if len(line) >= 8 {
		return "detached"
	}
	return "unknown"
}

// stopStateTempRelPath is the atomic-write temp filename. It shares the
// canonical stop-state prefix so every evidence/snapshot/commit exclusion also
// covers temp files left behind by a hard crash.
func stopStateTempRelPath(pid int, seq uint64) string {
	return fmt.Sprintf("%s.tmp-%d-%d", protocol.StopStateRelPath, pid, seq)
}

// writeStopStateFileAtomic writes temp-file + fsync + rename in the same
// directory with owner-only permissions. The target path is fixed; no caller
// path is joined into the filename. A canceled or superseded write removes its
// temp file and never replaces the target.
func writeStopStateFileAtomic(ctx context.Context, workDir string, data []byte, gate *stopStateCommitGate, epoch uint64) error {
	if strings.TrimSpace(workDir) == "" {
		return errors.New("stop-state workdir is empty")
	}
	if len(data) > protocol.MaxStopStateBytes {
		return fmt.Errorf("stop-state payload too large: %d", len(data))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(workDir)
	if err != nil {
		return fmt.Errorf("stat workdir: %w", err)
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("workdir is not a real directory")
	}
	path := filepath.Join(workDir, protocol.StopStateRelPath)
	if targetInfo, err := os.Lstat(path); err == nil && targetInfo.IsDir() {
		return errors.New("stop-state target is a directory")
	}
	seq := stopStateTempSeq.Add(1)
	tmp := filepath.Join(workDir, stopStateTempRelPath(os.Getpid(), seq))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create stop-state temp: %w", err)
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("write stop-state temp: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("sync stop-state temp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close stop-state temp: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return fmt.Errorf("chmod stop-state temp: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if gate != nil {
		if err := gate.rename(ctx, epoch, tmp, path); err != nil {
			return err
		}
	} else if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("rename stop-state temp: %w", err)
	}
	cleanup = false
	return nil
}

// readStopStateSnapshot validates and decodes a persisted snapshot for tests
// and daemon-side diagnostics. It verifies schema, size and canonical digest.
func readStopStateSnapshot(workDir string) (*stopStateSnapshot, error) {
	path := filepath.Join(workDir, protocol.StopStateRelPath)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, errors.New("stop-state snapshot is not a regular file")
	}
	if info.Size() > protocol.MaxStopStateBytes {
		return nil, errors.New("stop-state snapshot exceeds size limit")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap stopStateSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("decode stop-state snapshot: %w", err)
	}
	if snap.Schema != protocol.StopStateSchemaV1 {
		return nil, fmt.Errorf("unsupported stop-state schema %q", snap.Schema)
	}
	if snap.Snapshot.SizeBytes != len(data) {
		return nil, errors.New("stop-state size mismatch")
	}
	want := "sha256:" + computeStopStateDigest(&snap)
	if snap.Snapshot.Digest != want {
		return nil, errors.New("stop-state digest mismatch")
	}
	return &snap, nil
}

func stopSnapshotFileExists(workDir string) bool {
	_, err := os.Lstat(filepath.Join(workDir, protocol.StopStateRelPath))
	return err == nil || !errors.Is(err, fs.ErrNotExist)
}

func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// sameStopStatePath recognizes the fixed platform stop-state path, including
// symlink/hard-link aliases, so writes to it never become progress evidence.
func sameStopStatePath(path, workDir string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	target := protocol.StopStateRelPath
	if workDir != "" {
		target = filepath.Join(workDir, protocol.StopStateRelPath)
		if abs, err := filepath.Abs(path); err == nil {
			if absTarget, err := filepath.Abs(target); err == nil && filepath.Clean(abs) == filepath.Clean(absTarget) {
				return true
			}
		}
	} else if filepath.Clean(path) == filepath.Clean(protocol.StopStateRelPath) {
		return true
	}
	if workDir != "" || filepath.IsAbs(target) {
		if resolveSymlinksBestEffort(path) == resolveSymlinksBestEffort(target) {
			return true
		}
	}
	if pathInfo, err := os.Stat(path); err == nil {
		if targetInfo, err := os.Stat(target); err == nil && os.SameFile(pathInfo, targetInfo) {
			return true
		}
	}
	return false
}
