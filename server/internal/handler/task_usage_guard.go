package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"time"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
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

// taskUsageRequest is the decoded usage report body. Progress telemetry is
// kept as raw JSON so malformed optional metadata can never fail the whole
// report: billing rows are persisted first and the guard falls back safely.
type taskUsageRequest struct {
	Usage []TaskUsagePayload `json:"usage"`
	// Snapshot marks a mid-run cumulative report from a daemon that meters
	// while its agent works (STOE-30). Rows are upserted per (task_id,
	// provider, model), so repeated snapshots for the same model do not
	// accumulate. A terminal report is authoritative for every provider it
	// includes and removes that provider's model rows missing from its
	// payload, which folds a live fallback key (such as Codex's "unknown")
	// into the resolved model. The additive metrics counter and per-run
	// cache-ratio log stay on the terminal report: summing each cumulative
	// snapshot into RecordLLMUsage would bill the same tokens once per flush.
	Snapshot bool `json:"snapshot"`
	// LastProgressAt is the daemon's last observed file-write progress for
	// this run. It moves only when a file-writing tool completes, so it
	// stays old while a loop burns tokens without changing the worktree.
	LastProgressAt json.RawMessage `json:"last_progress_at"`
	// Compactions and TotalCompactions report context compaction
	// boundaries seen by the daemon: the most recent window and the run
	// total. A burst inside a 30-minute window indicates a compaction loop.
	Compactions      json.RawMessage `json:"compactions"`
	TotalCompactions json.RawMessage `json:"total_compactions"`
	// Optional progress-checkpoint telemetry. Older daemons omit these and
	// keep the legacy last_progress_at rule.
	LastEffectiveProgressAt json.RawMessage `json:"last_effective_progress_at"`
	LastCheckpointAt        json.RawMessage `json:"last_checkpoint_at"`
	CheckpointExtensions    json.RawMessage `json:"checkpoint_extensions"`
	// Optional M1 evidence/liveness telemetry. These fields are additive and
	// never gate cancellation; malformed values are ignored so usage billing
	// is unaffected.
	EvidenceCount         json.RawMessage `json:"evidence_count"`
	EffectiveEvidenceKind json.RawMessage `json:"effective_evidence_kind"`
	IgnoredEvidenceCount  json.RawMessage `json:"ignored_evidence_count"`
	LivenessAt            json.RawMessage `json:"liveness_at"`
	LivenessState         json.RawMessage `json:"liveness_state"`
	Blocked               json.RawMessage `json:"blocked"`
	ToolWaitPause         json.RawMessage `json:"tool_wait_pause"`
	// StopSnapshot is the daemon's latest available reference to the bounded
	// recent-state file persisted in the run workdir. Optional and strictly
	// additive: malformed values are dropped without affecting billing or the
	// progress guard.
	StopSnapshot json.RawMessage `json:"stop_snapshot"`
}

// taskProgressTelemetry is the parsed, tolerant view of a usage report's
// progress metadata.
type taskProgressTelemetry struct {
	LastProgressAt          *time.Time
	LastEffectiveProgressAt *time.Time
	LastCheckpointAt        *time.Time
	CheckpointExtensions    *int
	Compactions             int
	TotalCompactions        int
	EvidenceCount           int
	EffectiveEvidenceKind   string
	IgnoredEvidenceCount    int
	LivenessAt              *time.Time
	LivenessState           string
	Blocked                 bool
	ToolWaitPause           bool
	StopSnapshot            *protocol.StopSnapshotRef
	InvalidReason           string
}

func parseOptionalTimeRaw(raw json.RawMessage) (*time.Time, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return nil, false
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return nil, false
	}
	parsed = parsed.UTC()
	return &parsed, true
}

func parseOptionalIntRaw(raw json.RawMessage) (*int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, true
	}
	var value int
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return nil, false
	}
	return &value, true
}

func parseOptionalTimeField(raw json.RawMessage, name string, now time.Time) (*time.Time, string) {
	parsed, ok := parseOptionalTimeRaw(raw)
	if !ok {
		return nil, "invalid_" + name
	}
	if parsed == nil {
		return nil, ""
	}
	if parsed.After(now.Add(progressguard.MaxFutureSkew)) {
		return parsed, "future_" + name
	}
	return parsed, ""
}

// parseTaskUsageTelemetry tolerates malformed optional fields. It records the
// first invalid reason so the guard can fall back to the legacy rule while the
// report still succeeds.
func parseTaskUsageTelemetry(req taskUsageRequest, now time.Time) taskProgressTelemetry {
	var telemetry taskProgressTelemetry
	recordInvalid := func(reason string) {
		if telemetry.InvalidReason == "" {
			telemetry.InvalidReason = reason
		}
	}
	if parsed, reason := parseOptionalTimeField(req.LastProgressAt, "last_progress_at", now); reason != "" {
		recordInvalid(reason)
		telemetry.LastProgressAt = parsed
	} else {
		telemetry.LastProgressAt = parsed
	}
	if parsed, reason := parseOptionalTimeField(req.LastEffectiveProgressAt, "last_effective_progress_at", now); reason != "" {
		recordInvalid(reason)
		telemetry.LastEffectiveProgressAt = parsed
	} else {
		telemetry.LastEffectiveProgressAt = parsed
	}
	if parsed, reason := parseOptionalTimeField(req.LastCheckpointAt, "last_checkpoint_at", now); reason != "" {
		recordInvalid(reason)
		telemetry.LastCheckpointAt = parsed
	} else {
		telemetry.LastCheckpointAt = parsed
	}
	if parsed, ok := parseOptionalIntRaw(req.CheckpointExtensions); !ok {
		recordInvalid("invalid_checkpoint_extensions")
	} else if parsed != nil {
		telemetry.CheckpointExtensions = parsed
		if *parsed < 0 {
			recordInvalid("invalid_checkpoint_extensions")
		}
	}
	if parsed, ok := parseOptionalIntRaw(req.Compactions); !ok {
		recordInvalid("invalid_compactions")
	} else if parsed != nil {
		if *parsed < 0 {
			recordInvalid("invalid_compactions")
		} else {
			telemetry.Compactions = *parsed
		}
	}
	if parsed, ok := parseOptionalIntRaw(req.TotalCompactions); !ok {
		recordInvalid("invalid_total_compactions")
	} else if parsed != nil {
		if *parsed < 0 {
			recordInvalid("invalid_total_compactions")
		} else {
			telemetry.TotalCompactions = *parsed
		}
	}
	// M1 additive telemetry is strictly informational for the backstop. A
	// malformed value is dropped rather than invalidating the progress times,
	// so a bad evidence field can never push cancellation onto the legacy rule
	// or interfere with usage accounting.
	if parsed, ok := parseOptionalIntRaw(req.EvidenceCount); ok && parsed != nil && *parsed >= 0 {
		telemetry.EvidenceCount = *parsed
	}
	if parsed, ok := parseOptionalIntRaw(req.IgnoredEvidenceCount); ok && parsed != nil && *parsed >= 0 {
		telemetry.IgnoredEvidenceCount = *parsed
	}
	if parsed, ok := parseOptionalStringRaw(req.EffectiveEvidenceKind); ok {
		telemetry.EffectiveEvidenceKind = parsed
	}
	if parsed, ok := parseOptionalStringRaw(req.LivenessState); ok {
		telemetry.LivenessState = parsed
	}
	if parsed, ok := parseOptionalBoolRaw(req.Blocked); ok {
		telemetry.Blocked = parsed
	}
	if parsed, ok := parseOptionalBoolRaw(req.ToolWaitPause); ok {
		telemetry.ToolWaitPause = parsed
	}
	if parsed, ok := parseOptionalTimeRaw(req.LivenessAt); ok && parsed != nil && !parsed.After(now.Add(progressguard.MaxFutureSkew)) {
		telemetry.LivenessAt = parsed
	}
	// The recent snapshot reference is a strict opt-in safe field: keep only a
	// fully valid available reference, and drop anything malformed without
	// marking the whole telemetry report invalid.
	if len(bytes.TrimSpace(req.StopSnapshot)) > 0 && !bytes.Equal(bytes.TrimSpace(req.StopSnapshot), []byte("null")) {
		var raw protocol.StopSnapshotRef
		if err := json.Unmarshal(req.StopSnapshot, &raw); err == nil && raw.Available {
			ref := raw.Clone()
			if ref != nil && ref.Available {
				telemetry.StopSnapshot = ref
			}
		}
	}
	return telemetry
}

func parseOptionalStringRaw(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", false
	}
	return value, true
}

func parseOptionalBoolRaw(raw json.RawMessage) (bool, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, false
	}
	var value bool
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return false, false
	}
	return value, true
}

// enforceTaskNoProgress is the server-side backstop for a run that stopped
// making progress. New daemons report last_effective_progress_at together with
// the segment start and extension count, so the server cancels when either the
// effective age reaches S*G or the segment age reaches the server's own
// (S+K_server)*G ceiling. Legacy daemons and invalid telemetry use the
// original last_progress_at >= S*G rule. The task is cancelled with
// failure_reason=no_progress_timeout.
func (h *Handler) enforceTaskNoProgress(ctx context.Context, task db.AgentTaskQueue, taskID string, input progressguard.BackstopInput, now time.Time) bool {
	if h.cfg.AgentProgressGrace <= 0 || h.TaskService == nil {
		return false
	}
	if input.LastProgressAt == nil || input.LastProgressAt.IsZero() {
		return false
	}
	if !taskTokenBudgetStopEligible(task.Status) {
		return false
	}
	policy := progressguard.Policy{
		Grace:                   h.cfg.AgentProgressGrace,
		MaxStrikes:              progressguard.DefaultMaxStrikes,
		MaxCheckpointExtensions: h.cfg.AgentProgressCheckpointExtensions,
	}
	if policy.Validate() != nil {
		// Direct handler configuration should already be validated at boot;
		// fail closed to the legacy zero-extension ceiling if it is not.
		policy.MaxCheckpointExtensions = 0
	}
	decision := progressguard.EvaluateBackstop(policy, input, now)
	if !decision.Evaluate || !decision.Cancel {
		return false
	}
	lastCheckpointAt := "unknown"
	if input.LastCheckpointAt != nil && !input.LastCheckpointAt.IsZero() {
		lastCheckpointAt = input.LastCheckpointAt.UTC().Format(time.RFC3339)
	}
	msg := fmt.Sprintf("task stopped: no progress guard trigger=%s; last_effective_progress_at=%s segment_start=%s last_progress_at=%s extensions=%d grace=%s max_strikes=%d max_checkpoint_extensions=%d",
		decision.Trigger,
		decision.EffectiveAt.UTC().Format(time.RFC3339),
		decision.SegmentStart.UTC().Format(time.RFC3339),
		input.LastProgressAt.UTC().Format(time.RFC3339),
		decision.Extensions,
		policy.Grace.String(),
		policy.MaxStrikes,
		policy.MaxCheckpointExtensions,
	)
	slog.Warn("task no-progress backstop reached; cancelling",
		"task_id", taskID,
		"trigger", decision.Trigger,
		"legacy", decision.Legacy,
		"fallback_reason", decision.FallbackReason,
		"last_progress_at", input.LastProgressAt.UTC().Format(time.RFC3339),
		"last_effective_progress_at", decision.EffectiveAt.UTC().Format(time.RFC3339),
		"last_checkpoint_at", lastCheckpointAt,
		"segment_start", decision.SegmentStart.UTC().Format(time.RFC3339),
		"extensions", decision.Extensions,
		"effective_age", decision.EffectiveAge.String(),
		"segment_age", decision.SegmentAge.String(),
		"grace", policy.Grace.String(),
		"max_strikes", policy.MaxStrikes,
		"max_checkpoint_extensions", policy.MaxCheckpointExtensions,
	)
	handoff := progressguard.BuildServerBackstopHandoff(policy, decision, input)
	if _, err := h.TaskService.CancelTaskWithNoProgressHandoff(ctx, task.ID, msg, handoff); err != nil {
		slog.Warn("cancel task after no-progress backstop failed", "task_id", taskID, "error", err)
		return false
	}
	// The cancellation transaction persists the fallback atomically when this
	// server wins the status CAS. If a daemon failure/cancel acknowledgement
	// already won the race, this idempotent call fills in a missing handoff
	// without overwriting a daemon-authored one.
	if _, err := h.TaskService.EnsureNoProgressHandoffComment(ctx, task.ID, handoff, false); err != nil {
		slog.Warn("ensure server no-progress handoff failed", "task_id", taskID, "error", err)
	}
	return true
}
