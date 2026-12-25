package daemon

import (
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
)

var (
	// stopStateWriteTimeout bounds the best-effort pre-stop snapshot write.
	// The stop decision is never delayed or cancelled because of this timeout;
	// tests may shorten it through this seam (it is not a business threshold).
	stopStateWriteTimeout = 2 * time.Second
	stopStateWriteFile    = writeStopStateFileAtomic
	stopStateNow          = time.Now
	stopStateTempSeq      atomic.Uint64
)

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
	StopClass             string                 `json:"stop_class"`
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

type stopStateBuildInput struct {
	RunID                 string
	IssueID               string
	WorkspaceID           string
	WorkDir               string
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

// writeForcedStopState persists the bounded stop snapshot and returns its
// reference (available on success, explicit unavailable on any failure/timeout).
// It never mutates progress timers, strikes, budgets, evidence counters, or the
// evidence ledger.
func (p *runProgress) writeForcedStopState(stopClass, stopReason, trigger string) *protocol.StopSnapshotRef {
	if p == nil {
		return unavailableStopSnapshotRef("", stopClass, "no_progress_state")
	}
	p.stopStateMu.Lock()
	defer p.stopStateMu.Unlock()

	if stopClass == "" {
		stopClass = "failed"
	}
	if stopReason == "" {
		stopReason = stopClass
	}
	now := stopStateNow().UTC()

	// One forced-stop class/sequence per run: a later final write refreshes the
	// same run snapshot instead of minting a second sequence.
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
	workDir := p.workDir
	taskID := p.stopTaskID
	issueID := p.stopIssueID
	workspaceID := p.stopWorkspaceID
	checkpoint := p.accepted
	var checkpointCopy *acceptedCheckpoint
	if checkpoint != nil {
		cp := *checkpoint
		cp.Evidence = append([]string(nil), checkpoint.Evidence...)
		checkpointCopy = &cp
	}
	evidenceCount := p.evidenceCount
	evidenceKind := p.effectiveEvidenceKind
	lastEffective := p.lastEffectiveWall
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
	scan := p.scanRootEvidence
	p.mu.Unlock()

	if taskID == "" {
		taskID = p.stopTaskID
	}
	if workDir == "" {
		ref := unavailableStopSnapshotRef(taskID, stopClass, "no_workdir")
		ref.StopSeq = seq
		p.rememberStopSnapshotRef(ref)
		return ref
	}

	input := stopStateBuildInput{
		RunID:                 taskID,
		IssueID:               issueID,
		WorkspaceID:           workspaceID,
		WorkDir:               workDir,
		StopSeq:               seq,
		StoppedAt:             now,
		StopClass:             stopClass,
		StopReason:            stopReason,
		GuardTrigger:          trigger,
		Checkpoint:            checkpointCopy,
		EvidenceCount:         evidenceCount,
		EffectiveEvidenceKind: evidenceKind,
		LastEffectiveAt:       lastEffective,
		LastEvidenceAt:        lastEvidence,
		EvidenceDigest:        rootDigest,
		HasEffectiveEvidence:  evidenceCount > 0,
		Scan:                  scan,
	}

	writeTimeout := stopStateWriteTimeout
	writeFile := stopStateWriteFile
	deadline := time.Now().Add(writeTimeout)
	type writeResult struct {
		snap *stopStateSnapshot
		data []byte
		err  error
	}
	ch := make(chan writeResult, 1)
	go func() {
		snap, data, err := buildStopStateSnapshot(input, deadline)
		if err != nil {
			ch <- writeResult{err: err}
			return
		}
		if time.Now().After(deadline) {
			ch <- writeResult{err: errors.New("write_timeout")}
			return
		}
		if err := writeFile(workDir, data); err != nil {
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
			p.rememberStopSnapshotRef(ref)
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
		p.rememberStopSnapshotRef(ref)
		return ref.Clone()
	case <-timer.C:
		ref := unavailableStopSnapshotRef(taskID, stopClass, "write_timeout")
		ref.StopSeq = seq
		p.rememberStopSnapshotRef(ref)
		return ref
	}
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
		if ref := p.currentStopSnapshotRef(); ref != nil {
			return ref
		}
		return nil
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

	// Scan the run workdir for a bounded git state summary. No file contents
	// are persisted in the snapshot, only counts and digests.
	var worktree *stopStateWorktree
	scan := input.Scan
	if scan == nil {
		scan = scanWorktreeEvidence
	}
	if input.WorkDir != "" {
		if snapEvidence, ok, err := scan(input.WorkDir); err == nil && ok && snapEvidence.Digest != "" {
			branch := readWorktreeBranch(input.WorkDir)
			digest := "sha256:" + snapEvidence.Digest
			worktree = &stopStateWorktree{
				RootHint: "run", Branch: branch, HeadSHA: snapEvidence.Head,
				DirtyFileCount: snapEvidence.Files, WorkingTreeDigest: digest,
			}
			snap.Git.Worktrees = append(snap.Git.Worktrees, *worktree)
			if snapEvidence.Head != "" {
				snap.Artifacts = append(snap.Artifacts, stopStateArtifact{Kind: "commit", RootHint: "run", Locator: snapEvidence.Head, Digest: digest})
			}
		} else if err != nil || !ok {
			// A non-git workdir is valid; record that no git summary exists.
			snap.MissingFields = append(snap.MissingFields, "git=not_a_worktree")
		}
		if worktree == nil && checkpoint == nil && input.HasEffectiveEvidence {
			snap.Stage = stopStateStage{Name: "worktree_evidence", Source: "evidence"}
			if snap.NextStep == "unknown" {
				snap.NextStep = "Inspect the saved worktree/branch state and continue the unfinished task."
			}
			snap.MissingFields = append(snap.MissingFields, "completed=unknown", "unfinished=unknown")
		}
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
	if worktree != nil && evidenceDigest == "" {
		evidenceDigest = strings.TrimPrefix(worktree.WorkingTreeDigest, "sha256:")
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

// writeStopStateFileAtomic writes temp-file + fsync + rename in the same
// directory with owner-only permissions. The target path is fixed; no caller
// path is joined into the filename.
func writeStopStateFileAtomic(workDir string, data []byte) error {
	if strings.TrimSpace(workDir) == "" {
		return errors.New("stop-state workdir is empty")
	}
	if len(data) > protocol.MaxStopStateBytes {
		return fmt.Errorf("stop-state payload too large: %d", len(data))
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
	tmp := filepath.Join(workDir, fmt.Sprintf(".%s.tmp-%d-%d", protocol.StopStateRelPath, os.Getpid(), seq))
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
	if err := os.Rename(tmp, path); err != nil {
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
