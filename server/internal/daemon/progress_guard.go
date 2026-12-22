package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/multica-ai/multica/server/pkg/awakeclock"
)

const (
	// progressGuardMaxTick caps how often the no-progress guard checks a run.
	// The effective interval is also shortened with the grace period so tests
	// and small per-run budgets do not wait a full minute.
	progressGuardMaxTick = time.Minute
	// progressGuardMaxStrikes is the number of consecutive grace periods
	// without a file write (or the number of compaction storms) that stops the
	// run with failure_reason=no_progress_timeout.
	progressGuardMaxStrikes = 3
	// compactionStormWindow is the rolling window used to detect repeated
	// main-thread context compactions.
	compactionStormWindow = 30 * time.Minute
	// compactionStormThreshold is how many compact_boundary events inside
	// compactionStormWindow count as a no-progress strike.
	compactionStormThreshold = 6
)

// progressGuardNudgeText is the gentle course-correction prompt injected once
// through the task supplement channel on the first no-progress strike.
const progressGuardNudgeText = "[PROGRESS CHECK] No file changes have been recorded for a while. " +
	"Please make a concrete edit to the workspace now, or if the task is already complete or blocked, " +
	"stop and report the final outcome clearly. Avoid repeating read-only exploration or compaction loops."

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

// runProgress tracks one task run's file-write progress, no-progress strikes
// and recent compaction boundaries. All time readings passed in are awake
// clock readings (see awakeclock) except wallNow, which is the wall-clock
// timestamp reported to the server as last_progress_at.
type runProgress struct {
	mu                sync.Mutex
	grace             time.Duration
	lastProgressAwake time.Duration
	lastProgressWall  time.Time
	nextStrikeAwake   time.Duration
	strikes           int
	compactions       []time.Duration
	totalCompactions  int
}

func newRunProgress(grace time.Duration, awakeNow time.Duration, wallNow time.Time) *runProgress {
	return &runProgress{
		grace:             grace,
		lastProgressAwake: awakeNow,
		lastProgressWall:  wallNow.UTC(),
		nextStrikeAwake:   awakeNow + grace,
	}
}

// recordToolUse records a tool invocation. File-writing tools reset the
// no-progress countdown and refresh last_progress_at; every other tool is
// ignored.
func (p *runProgress) recordToolUse(tool string, awakeNow time.Duration, wallNow time.Time) bool {
	if p == nil || !isFileWriteTool(tool) {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastProgressAwake = awakeNow
	p.lastProgressWall = wallNow.UTC()
	p.strikes = 0
	p.nextStrikeAwake = awakeNow + p.grace
	return true
}

// recordCompaction records one main-thread compact_boundary event.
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

// check evaluates the guard at awakeNow and returns the 1-based strike number
// and reason when a new strike is issued. A grace period of zero disables the
// guard. A compaction storm inside the rolling window triggers a strike once
// and clears the window so the next burst can trigger again.
func (p *runProgress) check(awakeNow time.Duration) (strike int, reason string) {
	if p == nil || p.grace <= 0 {
		return 0, ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneCompactionsLocked(awakeNow)
	storm := len(p.compactions) >= compactionStormThreshold
	stale := awakeNow >= p.nextStrikeAwake
	if !storm && !stale {
		return 0, ""
	}
	p.strikes++
	if storm {
		reason = "compaction_storm"
		p.compactions = nil
	} else {
		reason = "no_progress"
	}
	p.nextStrikeAwake = awakeNow + p.grace
	return p.strikes, reason
}

// telemetry returns the wall-clock timestamp of the last file write (or run
// start when no write has happened yet), the compaction count in the rolling
// window, and the total compactions seen during the run.
func (p *runProgress) telemetry(awakeNow time.Duration) (lastProgressAt time.Time, recentCompactions, totalCompactions int) {
	if p == nil {
		return time.Time{}, 0, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneCompactionsLocked(awakeNow)
	return p.lastProgressWall, len(p.compactions), p.totalCompactions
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

// runProgressGuard ticks until ctx ends or the guard stops the run. On strike
// 1 it injects a course-correction prompt through the task supplement channel;
// on progressGuardMaxStrikes it sets fired and cancels the agent.
func (d *Daemon) runProgressGuard(ctx context.Context, grace time.Duration, progress *runProgress, nudge func(context.Context, string) error, cancel context.CancelFunc, fired *atomic.Bool, taskLog *slog.Logger) {
	d.runProgressGuardWithClock(ctx, grace, progress, nudge, cancel, fired, taskLog, awakeclock.Now, progressGuardTickInterval(grace))
}

func (d *Daemon) runProgressGuardWithClock(ctx context.Context, grace time.Duration, progress *runProgress, nudge func(context.Context, string) error, cancel context.CancelFunc, fired *atomic.Bool, taskLog *slog.Logger, now func() time.Duration, interval time.Duration) {
	if progress == nil || grace <= 0 {
		return
	}
	if interval <= 0 {
		interval = progressGuardTickInterval(grace)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			strike, reason := progress.check(now())
			if strike == 0 {
				continue
			}
			taskLog.Warn("agent made no file-write progress",
				"strike", strike,
				"reason", reason,
				"grace", grace.String(),
			)
			if strike >= progressGuardMaxStrikes {
				fired.Store(true)
				cancel()
				return
			}
			if strike == 1 && nudge != nil {
				go func() {
					if err := nudge(ctx, progressGuardNudgeText); err != nil {
						taskLog.Debug("progress guard nudge not delivered", "error", err)
					} else {
						taskLog.Info("progress guard nudge delivered")
					}
				}()
			}
		}
	}
}

// noProgressTimeoutReason formats the human-facing explanation surfaced on
// no_progress_timeout dispositions.
func noProgressTimeoutReason(grace time.Duration) string {
	return fmt.Sprintf("agent made no file-write progress for %d consecutive %s grace periods; stopped by no-progress guard", progressGuardMaxStrikes, grace)
}

var errProgressSupplementNotReady = errors.New("task supplement channel is not ready")
