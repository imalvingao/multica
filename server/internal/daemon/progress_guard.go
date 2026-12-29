package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/awakeclock"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	// progressGuardMaxTick caps how often the no-progress guard checks a run.
	// The effective interval is also shortened with the grace period so tests
	// and small per-run budgets do not wait a full minute.
	progressGuardMaxTick = time.Minute
	// progressGuardMaxStrikes is the legacy fixed strike count kept for callers
	// that only have a grace period; the active policy carries MaxStrikes.
	progressGuardMaxStrikes = progressguard.DefaultMaxStrikes
	// compactionStormWindow is the rolling window used to detect repeated
	// main-thread context compactions.
	compactionStormWindow = 30 * time.Minute
	// compactionStormThreshold is how many compact_boundary events inside
	// compactionStormWindow count as a no-progress strike.
	compactionStormThreshold = 6
	// maxRecentToolNames bounds handoff diagnostics for runs without a valid
	// checkpoint.
	maxRecentToolNames = 8
)

// progressGuardTickInterval returns the polling interval for a grace period.
// Production grace periods poll at most once per minute; shorter periods poll
// proportionally faster.
func progressGuardTickInterval(grace time.Duration) time.Duration {
	interval := grace / 4
	if interval > progressGuardMaxTick {
		interval = progressGuardMaxTick
	}
	if interval <= 0 {
		interval = grace
	}
	return interval
}

// isFileWriteTool reports whether a provider tool name mutates workspace
// files. Read-only tools never count as progress: the guard exists to stop
// runs that keep reading, searching and compacting without producing changes.
func isFileWriteTool(tool string) bool {
	name := strings.ToLower(strings.TrimSpace(tool))
	if i := strings.LastIndex(name, "__"); i >= 0 {
		name = name[i+2:]
	}
	switch name {
	case "edit", "write", "multiedit", "notebookedit", "apply_patch", "patch_apply",
		"str_replace_editor", "str_replace_based_edit_tool", "create_file",
		"write_file", "edit_file", "delete_file", "patch":
		return true
	default:
		return false
	}
}

// progressLogEvent is emitted by tick and logged by the guard after releasing
// the progress mutex, so a slow log sink never blocks state updates.
type progressLogEvent struct {
	Level slog.Level
	Msg   string
	Attrs []any
}

func logProgressEvent(logger *slog.Logger, event progressLogEvent) {
	if logger == nil {
		return
	}
	logger.Log(context.Background(), event.Level, event.Msg, event.Attrs...)
}

type progressNudge struct {
	Strike int
	Reason string
	Text   string
}

type progressTickResult struct {
	Strike  int
	Reason  string
	Cancel  bool
	Trigger string
	Nudge   *progressNudge
	Events  []progressLogEvent
}

// runProgress tracks one task run's confirmed file writes, validated
// checkpoints, no-progress strikes, extension quota and recent compaction
// boundaries. Time readings passed in are awake clock readings except wall
// timestamps, which are reported to the server and rendered in reminders and
// handoff text.
type runProgress struct {
	mu      sync.Mutex
	policy  progressguard.Policy
	workDir string
	report  bool
	armed   bool
	stopped bool

	runStartAwake time.Duration
	runStartWall  time.Time

	segmentStartAwake  time.Duration
	segmentStartWall   time.Time
	lastProgressAwake  time.Duration
	lastProgressWall   time.Time
	lastEffectiveAwake time.Duration
	lastEffectiveWall  time.Time

	nextStrikeAwake time.Duration
	strikes         int
	extensionsUsed  int
	remindersSent   int

	compactions      []time.Duration
	totalCompactions int

	checkpointSig           string
	accepted                *acceptedCheckpoint
	acceptedDigest          string
	acceptedEvidence        map[string]struct{}
	lastCheckpointWall      *time.Time
	checkpointInvalidReason string

	pendingWrites map[string]pendingToolWrite
	pendingOrder  []string
	toolCalls     int
	recentTools   []string

	// Progress evidence (M1): authorized git worktree state and commit
	// changes, strict authorization roots, and separate liveness state.
	evidenceCfg           progressEvidenceConfig
	evidenceRoots         []progressEvidenceRoot
	evidenceRootsAt       time.Time
	rootDigests           map[string]string
	rootHeads             map[string]string
	rootGitDigests        map[string]string
	artifactFiles         map[string]map[string]string
	accountedWritePaths   map[string]struct{}
	ledger                *evidenceLedger
	evidenceScan          func(root string) (evidenceSnapshot, bool, error)
	evidenceCount         int
	effectiveEvidenceKind string
	lastEvidenceAt        *time.Time
	ignoredEvidence       int
	ignoredReasons        map[string]int
	livenessAt            *time.Time
	livenessState         string
	blockedState          bool
	// toolWaitPause is a candidate switch that stays disabled in V1.
	toolWaitPause bool

	// N-1 pre-stop state snapshot bookkeeping. The writer is bounded and never
	// updates progress timers, budgets or evidence counters.
	stopStateMu      sync.Mutex
	stopTaskID       string
	stopIssueID      string
	stopWorkspaceID  string
	stopRef          *protocol.StopSnapshotRef
	stopSeq          int64
	stopClass        string
	stopReason       string
	stopGuardTrigger string
	stopStoppedAt    time.Time
	// Recent-state refresh bookkeeping. The refresh is throttled, bounded and
	// asynchronous, and only the single snapshot writer touches the file.
	stopStateRefreshAt       time.Time
	stopStateRefreshInFlight bool
	stopStateRefreshPending  bool
	stopStateFinalized       bool
	// stopStateGate fences timed-out background writes so a late rename cannot
	// replace a newer final (or retired) snapshot.
	stopStateGate stopStateCommitGate

	cancelSnapshot  *cancelSnapshot
	canceledAtAwake time.Duration
}

func newRunProgress(grace time.Duration, awakeNow time.Duration, wallNow time.Time) *runProgress {
	wall := wallNow.UTC()
	policy := progressguard.DefaultPolicy(grace)
	p := &runProgress{
		policy:             policy,
		runStartAwake:      awakeNow,
		runStartWall:       wall,
		segmentStartAwake:  awakeNow,
		segmentStartWall:   wall,
		lastProgressAwake:  awakeNow,
		lastProgressWall:   wall,
		lastEffectiveAwake: awakeNow,
		lastEffectiveWall:  wall,
	}
	if grace > 0 {
		p.nextStrikeAwake = awakeNow + grace
	}
	return p
}

// configure installs the negotiated (or local fallback) policy and workdir.
// It is idempotent so the StartTask negotiation wins over the later helper
// fallback in executeAndDrain.
func (p *runProgress) configure(policy progressguard.Policy, workDir string, reportNewFields bool) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.armed {
		return
	}
	if policy.Grace < 0 || policy.MaxStrikes <= 0 || policy.MaxCheckpointExtensions < 0 || policy.MaxCheckpointExtensions > progressguard.MaxCheckpointExtensionsLimit {
		policy = progressguard.DefaultPolicy(p.policy.Grace)
		reportNewFields = false
	}
	if policy.Grace > 0 {
		if err := policy.Validate(); err != nil {
			policy = progressguard.DefaultPolicy(p.policy.Grace)
			reportNewFields = false
		}
	} else {
		policy.MaxCheckpointExtensions = 0
		policy.MaxStrikes = progressguard.DefaultMaxStrikes
	}
	p.policy = policy
	p.report = reportNewFields
	if workDir != "" {
		if abs, err := filepath.Abs(workDir); err == nil {
			p.workDir = abs
		} else {
			p.workDir = workDir
		}
	}
	p.armed = true
	if policy.Grace > 0 {
		p.nextStrikeAwake = p.segmentStartAwake + policy.Grace
	} else {
		p.nextStrikeAwake = 0
	}
	p.checkpointSig = currentCheckpointSignature(p.workDir)
	// Capture the starting worktree state as a non-progress baseline.
	p.seedEvidenceBaselineLocked(0, p.runStartWall, nil)
}

func currentCheckpointSignature(workDir string) string {
	path := checkpointPathForWorkDir(workDir)
	info, err := os.Lstat(path)
	if err != nil {
		return ""
	}
	return checkpointStatSignature(info)
}

func (p *runProgress) graceValue() time.Duration {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy.Grace
}

func (p *runProgress) wallAt(awakeNow time.Duration) time.Time {
	if p == nil {
		return time.Now().UTC()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.runStartWall.Add(awakeNow - p.runStartAwake)
}

func (p *runProgress) recordCompaction(awakeNow time.Duration) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.compactions = append(p.compactions, awakeNow)
	p.totalCompactions++
	p.pruneCompactionsLocked(awakeNow)
}

func (p *runProgress) pruneCompactionsLocked(awakeNow time.Duration) {
	cutoff := awakeNow - compactionStormWindow
	i := 0
	for i < len(p.compactions) && p.compactions[i] < cutoff {
		i++
	}
	if i > 0 {
		p.compactions = p.compactions[i:]
	}
}

func (p *runProgress) checkpointPathLocked() string {
	return checkpointPathForWorkDir(p.workDir)
}

func (p *runProgress) checkpointStatusLocked() string {
	status := ""
	if p.accepted != nil {
		status = p.accepted.Status
	}
	return checkpointSummaryStatus(p.accepted != nil, status, p.checkpointInvalidReason)
}

func (p *runProgress) rejectCheckpointLocked(reason string, result *progressTickResult) {
	p.checkpointInvalidReason = reason
	path := p.checkpointPathLocked()
	result.Events = append(result.Events, progressLogEvent{
		Level: slog.LevelWarn,
		Msg:   "checkpoint_rejected",
		Attrs: []any{"reason", reason, "path", path, "extensions_used", p.extensionsUsed},
	})
}

func (p *runProgress) processCheckpointLocked(awakeNow time.Duration, wallNow time.Time, result *progressTickResult) {
	if !p.armed {
		return
	}
	data, sig, rejectReason, err := readCheckpointFile(p.workDir)
	if errors.Is(err, os.ErrNotExist) {
		p.checkpointSig = ""
		return
	}
	if rejectReason == "" && err != nil {
		rejectReason = "read_failed"
	}
	if sig != "" && sig == p.checkpointSig {
		return
	}
	if sig != "" {
		p.checkpointSig = sig
	} else if rejectReason != "" {
		p.checkpointSig = "error:" + rejectReason
	}
	if rejectReason != "" {
		p.rejectCheckpointLocked(rejectReason, result)
		return
	}
	cp, reason, _ := parseAndValidateCheckpoint(data)
	if reason != "" {
		p.rejectCheckpointLocked(reason, result)
		return
	}
	digest := checkpointDigest(cp)
	if p.accepted != nil {
		if digest == p.acceptedDigest {
			p.rejectCheckpointLocked("duplicate_content", result)
			return
		}
		if !checkpointHasNewEvidence(cp, p.acceptedEvidence) {
			p.rejectCheckpointLocked("no_new_evidence", result)
			return
		}
	}
	evidenceCopy := append([]string(nil), cp.Evidence...)
	cpCopy := cp
	cpCopy.Evidence = evidenceCopy
	p.accepted = &cpCopy
	p.acceptedDigest = digest
	p.acceptedEvidence = checkpointEvidenceSet(cp)
	p.checkpointInvalidReason = ""
	acceptedWall := wallNow.UTC()
	p.lastCheckpointWall = &acceptedWall

	// A blocked checkpoint is an explicit blocked signal: it is recorded for
	// handoff but never extends progress (M1-R4).
	p.blockedState = cp.Status == "blocked"
	// A newly accepted checkpoint is a substantive state change; refresh the
	// recent persistent snapshot asynchronously through the shared writer.
	p.scheduleStopStateRefreshLocked(wallNow, true)
	hardCeiling := p.policy.HardCeiling()
	quotaRemaining := p.extensionsUsed < p.policy.MaxCheckpointExtensions
	beforeHardCeiling := p.policy.Grace > 0 && awakeNow-p.segmentStartAwake < hardCeiling
	extended := quotaRemaining && beforeHardCeiling && cp.Status != "blocked"
	if p.ledger == nil {
		p.ledger = newEvidenceLedger()
	}
	if extended {
		p.extensionsUsed++
		p.lastEffectiveAwake = awakeNow
		p.lastEffectiveWall = acceptedWall
		p.strikes = 0
		p.nextStrikeAwake = awakeNow + p.policy.Grace
		p.evidenceCount++
		p.effectiveEvidenceKind = evidenceKindCheckpoint
		acceptedCopy := acceptedWall
		p.lastEvidenceAt = &acceptedCopy
		p.ledger.markSeen("checkpoint|" + digest)
	} else if p.policy.MaxCheckpointExtensions == 0 {
		// K=0 only records the checkpoint for handoff; it never renews progress.
		p.recordIgnoredEvidenceLocked("checkpoint_no_extension")
	}
	presult := progressTickResult{}
	presult.Events = append(presult.Events, progressLogEvent{
		Level: slog.LevelInfo,
		Msg:   "checkpoint_accepted",
		Attrs: []any{
			"checkpoint_status", cp.Status,
			"extension_granted", extended,
			"extensions_used", p.extensionsUsed,
			"max_checkpoint_extensions", p.policy.MaxCheckpointExtensions,
			"path", p.checkpointPathLocked(),
		},
	})
	if !extended {
		presult.Events = append(presult.Events, progressLogEvent{
			Level: slog.LevelInfo,
			Msg:   "checkpoint_recorded_no_extension",
			Attrs: []any{
				"extensions_used", p.extensionsUsed,
				"max_checkpoint_extensions", p.policy.MaxCheckpointExtensions,
				"checkpoint_status", cp.Status,
			},
		})
	}
	result.Events = append(result.Events, presult.Events...)
}

func (p *runProgress) snapshotCancelLocked(trigger string) *cancelSnapshot {
	earliest, latest := cancelDeadlines(p.policy, p.lastEffectiveWall, p.segmentStartWall)
	snapshot := &cancelSnapshot{
		trigger:        trigger,
		reason:         trigger,
		grace:          p.policy.Grace,
		maxStrikes:     p.policy.MaxStrikes,
		maxExtensions:  p.policy.MaxCheckpointExtensions,
		extensionsUsed: p.extensionsUsed,
		strikes:        p.strikes,
		hardCeiling:    p.policy.HardCeiling(),
		lastEffective:  p.lastEffectiveWall,
		segmentStart:   p.segmentStartWall,
		earliestCancel: earliest,
		lastCheckpoint: p.lastCheckpointWall,
		recentTools:    append([]string(nil), p.recentTools...),
		toolCalls:      p.toolCalls,
		checkpointNote: p.checkpointStatusLocked(),
		invalidReason:  p.checkpointInvalidReason,
	}
	if p.stopRef != nil {
		snapshot.stopRef = p.stopRef.Clone()
	}
	_ = latest
	if p.accepted != nil {
		cp := *p.accepted
		cp.Evidence = append([]string(nil), p.accepted.Evidence...)
		snapshot.accepted = &cp
	}
	if p.lastCheckpointWall != nil {
		t := *p.lastCheckpointWall
		snapshot.lastCheckpoint = &t
	}
	return snapshot
}

func (p *runProgress) cancelLocked(trigger string, wallNow time.Time, result *progressTickResult) {
	if p.stopped {
		return
	}
	p.stopped = true
	snapshot := p.snapshotCancelLocked(trigger)
	p.cancelSnapshot = snapshot
	result.Cancel = true
	result.Trigger = trigger
	hardCeiling := p.policy.HardCeiling().String()
	if trigger == progressguard.TriggerHardCeiling {
		result.Events = append(result.Events, progressLogEvent{
			Level: slog.LevelWarn,
			Msg:   "progress guard hard ceiling",
			Attrs: []any{
				"trigger", trigger,
				"grace", p.policy.Grace.String(),
				"max_strikes", p.policy.MaxStrikes,
				"max_checkpoint_extensions", p.policy.MaxCheckpointExtensions,
				"extensions_used", p.extensionsUsed,
				"strikes", p.strikes,
				"hard_ceiling", hardCeiling,
				"segment_start", formatUTC(p.segmentStartWall),
				"last_effective_progress_at", formatUTC(p.lastEffectiveWall),
			},
		})
	}
	result.Events = append(result.Events, progressLogEvent{
		Level: slog.LevelWarn,
		Msg:   "progress guard cancelled",
		Attrs: []any{
			"trigger", trigger,
			"reason", trigger,
			"grace", p.policy.Grace.String(),
			"max_strikes", p.policy.MaxStrikes,
			"max_checkpoint_extensions", p.policy.MaxCheckpointExtensions,
			"extensions_used", p.extensionsUsed,
			"strikes", p.strikes,
			"hard_ceiling", hardCeiling,
			"segment_start", formatUTC(p.segmentStartWall),
			"last_effective_progress_at", formatUTC(p.lastEffectiveWall),
			"wall_now", formatUTC(wallNow),
		},
	})
}

// tick advances the guard state machine at awakeNow/wallNow. The documented
// order is: validate checkpoint changes, enforce the hard ceiling, consume
// stale strikes, detect a compaction storm, then emit one reminder when the
// per-segment reminder cap allows.
func (p *runProgress) tick(awakeNow time.Duration, wallNow time.Time) progressTickResult {
	var result progressTickResult
	if p == nil {
		return result
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.policy.Grace <= 0 || p.stopped {
		return result
	}
	if wallNow.IsZero() {
		wallNow = p.runStartWall.Add(awakeNow - p.runStartAwake)
	}

	// 1. Checkpoint changes are validated before ceiling and strike checks so
	// an accepted extension can still reset strikes in the same tick.
	p.processCheckpointLocked(awakeNow, wallNow, &result)

	// 1b. Authorized git worktree state and HEAD changes are effective
	// progress even when Bash (cat >, python heredoc, sed -i, git commit)
	// performed the change. The first snapshot per root is a baseline.
	p.scanEvidenceLocked(awakeNow, wallNow, &result)
	// Every progress tick refreshes the recent persistent snapshot at the
	// throttled interval so a server-side hard stop can cite a fresh file
	// even when the daemon never gets to write a final snapshot.
	p.scheduleStopStateRefreshLocked(wallNow, false)

	// 2. Hard ceiling (S+K)*G is checked before strikes; a checkpoint can never
	// extend beyond it.
	if awakeNow-p.segmentStartAwake >= p.policy.HardCeiling() {
		p.cancelLocked(progressguard.TriggerHardCeiling, wallNow, &result)
		p.canceledAtAwake = awakeNow
		return result
	}

	p.pruneCompactionsLocked(awakeNow)
	storm := len(p.compactions) >= compactionStormThreshold
	stale := p.nextStrikeAwake > 0 && awakeNow >= p.nextStrikeAwake

	var strike int
	var reason string
	// 3/4. A storm consumes the strike for this tick; an overdue stale strike is
	// not stacked on top of it. Otherwise catch up any missed grace periods so a
	// coarse tick still reaches the same strike count as 1m ticks.
	if storm {
		p.strikes++
		p.compactions = nil
		p.nextStrikeAwake = awakeNow + p.policy.Grace
		strike = p.strikes
		reason = progressguard.TriggerCompactionStorm
	} else if stale {
		for p.strikes < p.policy.MaxStrikes && p.nextStrikeAwake > 0 && awakeNow >= p.nextStrikeAwake {
			p.strikes++
			p.nextStrikeAwake += p.policy.Grace
		}
		strike = p.strikes
		reason = progressguard.TriggerNoProgress
	}
	if strike == 0 {
		return result
	}
	result.Strike = strike
	result.Reason = reason
	result.Events = append(result.Events, progressLogEvent{
		Level: slog.LevelWarn,
		Msg:   "progress guard strike",
		Attrs: []any{
			"strike", strike,
			"reason", reason,
			"grace", p.policy.Grace.String(),
			"max_strikes", p.policy.MaxStrikes,
			"extensions_used", p.extensionsUsed,
			"hard_ceiling", p.policy.HardCeiling().String(),
			"segment_start", formatUTC(p.segmentStartWall),
			"last_effective_progress_at", formatUTC(p.lastEffectiveWall),
		},
	})
	if p.strikes >= p.policy.MaxStrikes {
		trigger := progressguard.TriggerNoProgress
		if reason == progressguard.TriggerCompactionStorm {
			trigger = progressguard.TriggerCompactionStorm
		}
		p.cancelLocked(trigger, wallNow, &result)
		p.canceledAtAwake = awakeNow
		return result
	}
	if p.remindersSent >= p.policy.MaxReminders() {
		return result
	}
	p.remindersSent++
	elapsed := wallNow.Sub(p.lastEffectiveWall)
	if elapsed < 0 {
		elapsed = 0
	}
	text := buildProgressReminder(
		p.policy,
		p.remindersSent,
		strike,
		elapsed,
		p.checkpointPathLocked(),
		p.checkpointStatusLocked(),
		p.lastEffectiveWall,
		p.segmentStartWall,
		wallNow,
		p.extensionsUsed,
	)
	result.Nudge = &progressNudge{Strike: strike, Reason: reason, Text: text}
	p.scheduleStopStateRefreshLocked(wallNow, true)
	return result
}

// check is the compact legacy entry point retained for state tests: it runs a
// tick at awakeNow with the wall clock derived from the run start.
func (p *runProgress) check(awakeNow time.Duration) (int, string) {
	if p == nil {
		return 0, ""
	}
	wall := p.wallAt(awakeNow)
	result := p.tick(awakeNow, wall)
	return result.Strike, result.Reason
}

// telemetrySnapshot is the progress telemetry attached to usage reports.
type telemetrySnapshot struct {
	LastProgressAt          time.Time
	LastEffectiveProgressAt time.Time
	LastCheckpointAt        *time.Time
	CheckpointExtensions    int
	Compactions             int
	TotalCompactions        int
	EvidenceCount           int
	EffectiveEvidenceKind   string
	IgnoredEvidenceCount    int
	LivenessAt              *time.Time
	LivenessState           string
	Blocked                 bool
	ReportNewFields         bool
	StopRef                 *protocol.StopSnapshotRef
}

func (p *runProgress) telemetry(awakeNow time.Duration) telemetrySnapshot {
	if p == nil {
		return telemetrySnapshot{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneCompactionsLocked(awakeNow)
	snapshot := telemetrySnapshot{
		LastProgressAt:          p.lastProgressWall,
		LastEffectiveProgressAt: p.lastEffectiveWall,
		CheckpointExtensions:    p.extensionsUsed,
		Compactions:             len(p.compactions),
		TotalCompactions:        p.totalCompactions,
		EvidenceCount:           p.evidenceCount,
		EffectiveEvidenceKind:   p.effectiveEvidenceKind,
		IgnoredEvidenceCount:    p.ignoredEvidence,
		LivenessState:           p.livenessState,
		Blocked:                 p.blockedState,
		ReportNewFields:         p.report,
	}
	if p.lastCheckpointWall != nil {
		t := *p.lastCheckpointWall
		snapshot.LastCheckpointAt = &t
	}
	if p.livenessAt != nil {
		t := *p.livenessAt
		snapshot.LivenessAt = &t
	}
	if p.stopRef != nil && p.stopRef.Available {
		snapshot.StopRef = p.stopRef.Clone()
	}
	return snapshot
}

// applyTo copies the snapshot into the usage report payload. Fields that gate
// the server's new dual-condition rule are only emitted when negotiation
// succeeded.
func (s telemetrySnapshot) applyTo(t *taskUsageTelemetry) {
	if t == nil {
		return
	}
	if !s.LastProgressAt.IsZero() {
		last := s.LastProgressAt
		t.LastProgressAt = &last
		t.Compactions = s.Compactions
		t.TotalCompactions = s.TotalCompactions
	}
	if s.StopRef != nil && s.StopRef.Available {
		t.StopSnapshot = s.StopRef.Clone()
	}
	if !s.ReportNewFields {
		return
	}
	if !s.LastEffectiveProgressAt.IsZero() {
		effective := s.LastEffectiveProgressAt
		t.LastEffectiveProgressAt = &effective
	}
	if s.LastCheckpointAt != nil && !s.LastCheckpointAt.IsZero() {
		checkpoint := *s.LastCheckpointAt
		t.LastCheckpointAt = &checkpoint
	}
	extensions := s.CheckpointExtensions
	t.CheckpointExtensions = &extensions
	t.EvidenceCount = s.EvidenceCount
	t.EffectiveEvidenceKind = s.EffectiveEvidenceKind
	t.IgnoredEvidenceCount = s.IgnoredEvidenceCount
	t.LivenessAt = s.LivenessAt
	t.LivenessState = s.LivenessState
	t.Blocked = s.Blocked
	t.ReportProgressCheckpoint = true
}

// handoffText returns the bounded cancellation handoff for the latest guard
// cancel, or an empty string when the guard has not cancelled the run.
func (p *runProgress) handoffText() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancelSnapshot == nil {
		return ""
	}
	return buildCancellationHandoff(*p.cancelSnapshot)
}

// cancellationHandoff returns the bounded handoff for a server-observed
// no-progress cancellation even when this daemon's own guard had not fired
// yet. It snapshots the current checkpoint/tool state without changing any
// timer or strike state.
func (p *runProgress) cancellationHandoff(trigger string) string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancelSnapshot != nil {
		return buildCancellationHandoff(*p.cancelSnapshot)
	}
	if p.policy.Grace <= 0 {
		return ""
	}
	if trigger == "" {
		trigger = progressguard.TriggerNoProgress
	}
	return buildCancellationHandoff(*p.snapshotCancelLocked(trigger))
}

func (p *runProgress) cancelTrigger() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancelSnapshot == nil {
		return ""
	}
	return p.cancelSnapshot.trigger
}

type runProgressContextKey struct{}

func withRunProgress(ctx context.Context, progress *runProgress) context.Context {
	return context.WithValue(ctx, runProgressContextKey{}, progress)
}

func runProgressFromContext(ctx context.Context) *runProgress {
	if ctx == nil {
		return nil
	}
	progress, _ := ctx.Value(runProgressContextKey{}).(*runProgress)
	return progress
}

// runProgressGuard ticks until ctx ends or the guard stops the run. It logs
// structured strike/checkpoint/cancel events and injects reminders through the
// task supplement channel with at-most-one delivery in flight.
func (d *Daemon) runProgressGuard(ctx context.Context, grace time.Duration, progress *runProgress, nudge func(context.Context, string) error, cancel context.CancelFunc, fired *atomic.Bool, taskLog *slog.Logger) {
	effectiveGrace := progress.graceValue()
	if effectiveGrace <= 0 {
		effectiveGrace = grace
	}
	d.runProgressGuardWithClocks(ctx, effectiveGrace, progress, nudge, cancel, fired, taskLog, awakeclock.Now, time.Now, progressGuardTickInterval(effectiveGrace))
}

// runProgressGuardWithClock keeps the original test seam; wall timestamps are
// derived from the run start and the injected awake clock.
func (d *Daemon) runProgressGuardWithClock(ctx context.Context, grace time.Duration, progress *runProgress, nudge func(context.Context, string) error, cancel context.CancelFunc, fired *atomic.Bool, taskLog *slog.Logger, now func() time.Duration, interval time.Duration) {
	var wall func() time.Time
	if progress != nil {
		wall = func() time.Time { return progress.wallAt(now()) }
	} else {
		wall = time.Now
	}
	d.runProgressGuardWithClocks(ctx, grace, progress, nudge, cancel, fired, taskLog, now, wall, interval)
}

func (d *Daemon) runProgressGuardWithClocks(ctx context.Context, grace time.Duration, progress *runProgress, nudge func(context.Context, string) error, cancel context.CancelFunc, fired *atomic.Bool, taskLog *slog.Logger, now func() time.Duration, wallNow func() time.Time, interval time.Duration) {
	if progress == nil || grace <= 0 {
		return
	}
	if interval <= 0 {
		interval = progressGuardTickInterval(grace)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var nudgeInFlight atomic.Bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			result := progress.tick(now(), wallNow())
			for _, event := range result.Events {
				logProgressEvent(taskLog, event)
			}
			if result.Cancel {
				// N-1: best-effort bounded pre-stop snapshot write before the
				// cancel decision propagates; failures/timeouts never block stop.
				progress.writeStopStateForGuard(result.Trigger, result.Reason)
				fired.Store(true)
				cancel()
				return
			}
			if result.Nudge == nil {
				continue
			}
			if nudge == nil {
				logProgressEvent(taskLog, progressLogEvent{
					Level: slog.LevelWarn,
					Msg:   "progress guard nudge skipped",
					Attrs: []any{
						"reason", progressGuardSkippedReasonUnavailable,
						"strike", result.Nudge.Strike,
						"trigger", result.Nudge.Reason,
					},
				})
				continue
			}
			if !nudgeInFlight.CompareAndSwap(false, true) {
				logProgressEvent(taskLog, progressLogEvent{
					Level: slog.LevelWarn,
					Msg:   "progress guard nudge skipped",
					Attrs: []any{
						"reason", "previous_nudge_in_flight",
						"strike", result.Nudge.Strike,
						"trigger", result.Nudge.Reason,
					},
				})
				continue
			}
			nudgeEvent := *result.Nudge
			go func() {
				defer nudgeInFlight.Store(false)
				if err := nudge(ctx, nudgeEvent.Text); err != nil {
					logProgressEvent(taskLog, progressLogEvent{
						Level: slog.LevelWarn,
						Msg:   "progress guard nudge failed",
						Attrs: []any{
							"error", err.Error(),
							"strike", nudgeEvent.Strike,
							"trigger", nudgeEvent.Reason,
						},
					})
					return
				}
				logProgressEvent(taskLog, progressLogEvent{
					Level: slog.LevelInfo,
					Msg:   "progress guard nudge delivered",
					Attrs: []any{
						"strike", nudgeEvent.Strike,
						"trigger", nudgeEvent.Reason,
					},
				})
			}()
		}
	}
}

// noProgressTimeoutReason formats the legacy fallback explanation when no
// progress tracker handoff is available.
func noProgressTimeoutReason(grace time.Duration) string {
	return fmt.Sprintf("no progress guard: trigger=no_progress stopped by no-progress guard; grace=%s max_strikes=%d", grace, progressGuardMaxStrikes)
}

var errProgressSupplementNotReady = errors.New("task supplement channel is not ready")
