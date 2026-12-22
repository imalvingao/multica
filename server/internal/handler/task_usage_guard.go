package handler

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const (
	// taskNoProgressStrikes is the number of daemon progress-guard strikes
	// after which the server backstop stops a task. The daemon's own guard
	// cancels at the same count; this backstop covers a daemon that stopped
	// reporting progress (for example a hung flush).
	taskNoProgressStrikes = 3

	// taskUsageAlertWindow bounds the rate window used for usage alerts.
	taskUsageAlertWindow = 15 * time.Minute
	// taskHighBurnTokensPerMinute is the sustained token rate that, combined
	// with no file progress in the last 15 minutes, looks like a runaway loop.
	taskHighBurnTokensPerMinute = 50_000
	// taskLowCacheHitMinTokens is the cumulative token count above which a low
	// prompt-cache hit rate is worth flagging.
	taskLowCacheHitMinTokens int64 = 5_000_000
	// taskLowCacheHitRate is the cache hit ratio below which a report is
	// flagged once the cumulative token count exceeds
	// taskLowCacheHitMinTokens.
	taskLowCacheHitRate = 0.60
	// taskCompactionStormThreshold is the number of context compactions inside
	// taskUsageAlertWindow that indicates a compaction loop.
	taskCompactionStormThreshold = 6
)

// taskTokenTotals aggregates the four token counters of a task's usage rows.
type taskTokenTotals struct {
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
}

func (t taskTokenTotals) total() int64 {
	return t.Input + t.Output + t.CacheRead + t.CacheWrite
}

// inputSide is the denominator for cache hit ratio: every token that was
// processed as input, cached or not.
func (t taskTokenTotals) inputSide() int64 {
	return t.Input + t.CacheRead + t.CacheWrite
}

func (t taskTokenTotals) cacheRatio() float64 {
	denom := t.inputSide()
	if denom <= 0 {
		return 0
	}
	return float64(t.CacheRead) / float64(denom)
}

func taskTokenTotalsFromPayloads(payloads []TaskUsagePayload) taskTokenTotals {
	var totals taskTokenTotals
	for _, p := range payloads {
		totals.Input += p.InputTokens
		totals.Output += p.OutputTokens
		totals.CacheRead += p.CacheReadTokens
		totals.CacheWrite += p.CacheWriteTokens
	}
	return totals
}

func taskTokenTotalsFromRows(rows []db.TaskUsage) taskTokenTotals {
	var totals taskTokenTotals
	for _, row := range rows {
		totals.Input += row.InputTokens
		totals.Output += row.OutputTokens
		totals.CacheRead += row.CacheReadTokens
		totals.CacheWrite += row.CacheWriteTokens
	}
	return totals
}

// taskTokensPerMinute returns the average token rate over elapsed.
func taskTokensPerMinute(totalTokens int64, elapsed time.Duration) float64 {
	if totalTokens <= 0 || elapsed <= 0 {
		return 0
	}
	return float64(totalTokens) / elapsed.Minutes()
}

// taskUsageStartedAt picks the timestamp the token-rate window starts from.
func taskUsageStartedAt(task db.AgentTaskQueue) time.Time {
	switch {
	case task.StartedAt.Valid:
		return task.StartedAt.Time
	case task.DispatchedAt.Valid:
		return task.DispatchedAt.Time
	default:
		return task.CreatedAt.Time
	}
}

// taskUsageSummary is the compact view of one task's usage and progress that
// feeds both the structured logs and the threshold alerts.
type taskUsageSummary struct {
	TotalTokens      int64
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	CacheRatio       float64
	TokensPerMinute  float64
	Elapsed          time.Duration
	Compactions      int
	TotalCompactions int
	LastProgressAt   *time.Time
	FailureReason    string
}

func buildTaskUsageSummary(totals taskTokenTotals, startedAt, now time.Time, compactions, totalCompactions int, lastProgressAt *time.Time, failureReason string) taskUsageSummary {
	elapsed := now.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	var progressCopy *time.Time
	if lastProgressAt != nil && !lastProgressAt.IsZero() {
		t := lastProgressAt.UTC()
		progressCopy = &t
	}
	return taskUsageSummary{
		TotalTokens:      totals.total(),
		InputTokens:      totals.Input,
		OutputTokens:     totals.Output,
		CacheReadTokens:  totals.CacheRead,
		CacheWriteTokens: totals.CacheWrite,
		CacheRatio:       totals.cacheRatio(),
		TokensPerMinute:  taskTokensPerMinute(totals.total(), elapsed),
		Elapsed:          elapsed,
		Compactions:      compactions,
		TotalCompactions: totalCompactions,
		LastProgressAt:   progressCopy,
		FailureReason:    failureReason,
	}
}

// taskDiffLinesApproximation stands in for the repository diff line count,
// which the server does not track. Any file write observed inside the alert
// window counts as progress (1); otherwise there is no recent change (0).
func taskDiffLinesApproximation(lastProgressAt *time.Time, now time.Time) int {
	if lastProgressAt == nil || lastProgressAt.IsZero() {
		return 0
	}
	if now.Sub(*lastProgressAt) < taskUsageAlertWindow {
		return 1
	}
	return 0
}

// evaluateTaskUsageAlerts returns the alert names triggered by summary.
func evaluateTaskUsageAlerts(summary taskUsageSummary, diffLines int) []string {
	var alerts []string
	if summary.Elapsed >= taskUsageAlertWindow &&
		summary.TokensPerMinute > taskHighBurnTokensPerMinute &&
		diffLines == 0 {
		alerts = append(alerts, "high_token_burn_no_diff")
	}
	if summary.TotalTokens > taskLowCacheHitMinTokens && summary.CacheRatio < taskLowCacheHitRate {
		alerts = append(alerts, "low_cache_hit_rate")
	}
	if summary.Compactions >= taskCompactionStormThreshold {
		alerts = append(alerts, "compaction_storm")
	}
	return alerts
}

func taskUsageLogAttrs(taskID string, summary taskUsageSummary) []any {
	attrs := []any{
		"task_id", taskID,
		"total_tokens", summary.TotalTokens,
		"input_tokens", summary.InputTokens,
		"output_tokens", summary.OutputTokens,
		"cache_read_tokens", summary.CacheReadTokens,
		"cache_write_tokens", summary.CacheWriteTokens,
		"cache_ratio", summary.CacheRatio,
		"tokens_per_minute", math.Round(summary.TokensPerMinute),
		"compactions", summary.Compactions,
		"total_compactions", summary.TotalCompactions,
	}
	if summary.LastProgressAt != nil {
		attrs = append(attrs, "last_progress_at", summary.LastProgressAt.UTC().Format(time.RFC3339))
	}
	if summary.FailureReason != "" {
		attrs = append(attrs, "failure_reason", summary.FailureReason)
	}
	return attrs
}

func logTaskUsageReport(taskID string, snapshot bool, summary taskUsageSummary, alerts []string) {
	attrs := taskUsageLogAttrs(taskID, summary)
	if snapshot {
		slog.Info("task usage snapshot", attrs...)
	} else {
		slog.Info("task usage summary", attrs...)
	}
	for _, alert := range alerts {
		slog.Warn("task usage alert", append(attrs, "alert", alert)...)
	}
}

// enforceTaskNoProgress is the server-side backstop for a run that stopped
// making file progress. The daemon reports last_progress_at on every usage
// flush; when it is older than taskNoProgressStrikes grace periods the task
// is cancelled with failure_reason=no_progress_timeout.
func (h *Handler) enforceTaskNoProgress(ctx context.Context, task db.AgentTaskQueue, taskID string, lastProgressAt *time.Time, now time.Time) bool {
	if h.cfg.AgentProgressGrace <= 0 || h.TaskService == nil {
		return false
	}
	if lastProgressAt == nil || lastProgressAt.IsZero() {
		return false
	}
	if !taskTokenBudgetStopEligible(task.Status) {
		return false
	}
	stale := now.Sub(*lastProgressAt)
	threshold := taskNoProgressStrikes * h.cfg.AgentProgressGrace
	if stale < threshold {
		return false
	}
	msg := fmt.Sprintf("task stopped: no file progress since %s", lastProgressAt.UTC().Format(time.RFC3339))
	slog.Warn("task no-progress backstop reached; cancelling",
		"task_id", taskID,
		"last_progress_at", lastProgressAt.UTC().Format(time.RFC3339),
		"stale", stale.String(),
		"grace", h.cfg.AgentProgressGrace.String(),
	)
	if _, err := h.TaskService.CancelTaskWithReason(ctx, task.ID, msg, taskfailure.ReasonNoProgressTimeout.String()); err != nil {
		slog.Warn("cancel task after no-progress backstop failed", "task_id", taskID, "error", err)
		return false
	}
	return true
}
