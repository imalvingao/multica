package handler

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestTaskTokenTotalsAndRatios(t *testing.T) {
	totals := taskTokenTotalsFromPayloads([]TaskUsagePayload{
		{InputTokens: 100, OutputTokens: 50, CacheReadTokens: 300, CacheWriteTokens: 50},
		{InputTokens: 20, OutputTokens: 10, CacheReadTokens: 80, CacheWriteTokens: 0},
	})
	if totals.Input != 120 || totals.Output != 60 || totals.CacheRead != 380 || totals.CacheWrite != 50 {
		t.Fatalf("payload totals = %+v", totals)
	}
	if totals.total() != 610 {
		t.Fatalf("total tokens = %d, want 610", totals.total())
	}
	wantRatio := 380.0 / 550.0
	if got := totals.cacheRatio(); got < wantRatio-1e-9 || got > wantRatio+1e-9 {
		t.Fatalf("cacheRatio = %v, want %v", got, wantRatio)
	}
	if got := (taskTokenTotals{}).cacheRatio(); got != 0 {
		t.Fatalf("empty cacheRatio = %v, want 0", got)
	}

	rows := []db.TaskUsage{
		{InputTokens: 10, OutputTokens: 5, CacheReadTokens: 20, CacheWriteTokens: 1},
		{InputTokens: 3, OutputTokens: 2, CacheReadTokens: 4, CacheWriteTokens: 6},
	}
	rowTotals := taskTokenTotalsFromRows(rows)
	if rowTotals.total() != 51 || taskTokenUsageTotal(rows) != 51 {
		t.Fatalf("row totals = %d / %d, want 51", rowTotals.total(), taskTokenUsageTotal(rows))
	}
}

func TestTaskTokensPerMinute(t *testing.T) {
	if got := taskTokensPerMinute(0, time.Minute); got != 0 {
		t.Fatalf("zero tokens rate = %v, want 0", got)
	}
	if got := taskTokensPerMinute(100, 0); got != 0 {
		t.Fatalf("zero elapsed rate = %v, want 0", got)
	}
	if got := taskTokensPerMinute(100_000, 2*time.Minute); got != 50_000 {
		t.Fatalf("rate = %v, want 50000", got)
	}
}

func TestBuildTaskUsageSummary(t *testing.T) {
	started := time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)
	now := started.Add(10 * time.Minute)
	progress := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3600))
	totals := taskTokenTotals{Input: 100, Output: 100, CacheRead: 300, CacheWrite: 0}
	summary := buildTaskUsageSummary(totals, started, now, 2, 7, &progress, "failed")

	if summary.TotalTokens != 500 || summary.TokensPerMinute != 50 {
		t.Fatalf("summary totals = %+v", summary)
	}
	if summary.CacheRatio != 0.75 {
		t.Fatalf("cache ratio = %v, want 0.75", summary.CacheRatio)
	}
	if summary.Elapsed != 10*time.Minute || summary.Compactions != 2 || summary.TotalCompactions != 7 || summary.FailureReason != "failed" {
		t.Fatalf("summary metadata = %+v", summary)
	}
	if summary.LastProgressAt == nil || !summary.LastProgressAt.Equal(progress) || summary.LastProgressAt.Location() != time.UTC {
		t.Fatalf("last progress = %v, want UTC %v", summary.LastProgressAt, progress)
	}

	// A start timestamp in the future clamps elapsed to zero rather than
	// reporting a negative rate.
	clamped := buildTaskUsageSummary(totals, now.Add(time.Minute), now, 0, 0, nil, "")
	if clamped.Elapsed != 0 || clamped.TokensPerMinute != 0 || clamped.LastProgressAt != nil {
		t.Fatalf("clamped summary = %+v", clamped)
	}
}

func TestTaskDiffLinesApproximation(t *testing.T) {
	now := time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)
	if got := taskDiffLinesApproximation(nil, now); got != 0 {
		t.Fatalf("nil progress diff lines = %d, want 0", got)
	}
	recent := now.Add(-(taskUsageAlertWindow - time.Second))
	if got := taskDiffLinesApproximation(&recent, now); got != 1 {
		t.Fatalf("recent progress diff lines = %d, want 1", got)
	}
	stale := now.Add(-taskUsageAlertWindow)
	if got := taskDiffLinesApproximation(&stale, now); got != 0 {
		t.Fatalf("stale progress diff lines = %d, want 0", got)
	}
}

func TestEvaluateTaskUsageAlerts(t *testing.T) {
	mkSummary := func() taskUsageSummary {
		return taskUsageSummary{
			TotalTokens:     100_000,
			TokensPerMinute: 10_000,
			Elapsed:         15 * time.Minute,
			CacheRatio:      0.9,
		}
	}

	if alerts := evaluateTaskUsageAlerts(mkSummary(), 1); len(alerts) != 0 {
		t.Fatalf("healthy summary alerts = %v, want none", alerts)
	}

	// High burn alert: elapsed >= 15m, rate > 50k/min, no recent progress.
	highBurn := mkSummary()
	highBurn.TokensPerMinute = taskHighBurnTokensPerMinute + 1
	if alerts := evaluateTaskUsageAlerts(highBurn, 0); len(alerts) != 1 || alerts[0] != "high_token_burn_no_diff" {
		t.Fatalf("high burn alerts = %v, want [high_token_burn_no_diff]", alerts)
	}
	if alerts := evaluateTaskUsageAlerts(highBurn, 1); len(alerts) != 0 {
		t.Fatalf("high burn with recent diff alerts = %v, want none", alerts)
	}
	atThreshold := highBurn
	atThreshold.TokensPerMinute = taskHighBurnTokensPerMinute
	if alerts := evaluateTaskUsageAlerts(atThreshold, 0); len(alerts) != 0 {
		t.Fatalf("at-threshold rate alerts = %v, want none", alerts)
	}
	shortRun := highBurn
	shortRun.Elapsed = taskUsageAlertWindow - time.Second
	if alerts := evaluateTaskUsageAlerts(shortRun, 0); len(alerts) != 0 {
		t.Fatalf("short run alerts = %v, want none", alerts)
	}

	// Low cache hit alert: cumulative > 5M tokens and ratio < 0.60.
	lowCache := mkSummary()
	lowCache.TotalTokens = taskLowCacheHitMinTokens + 1
	lowCache.CacheRatio = 0.59
	if alerts := evaluateTaskUsageAlerts(lowCache, 1); len(alerts) != 1 || alerts[0] != "low_cache_hit_rate" {
		t.Fatalf("low cache alerts = %v, want [low_cache_hit_rate]", alerts)
	}
	atMinTokens := lowCache
	atMinTokens.TotalTokens = taskLowCacheHitMinTokens
	if alerts := evaluateTaskUsageAlerts(atMinTokens, 1); len(alerts) != 0 {
		t.Fatalf("at-min-token cache alerts = %v, want none", alerts)
	}
	atRatio := lowCache
	atRatio.CacheRatio = taskLowCacheHitRate
	if alerts := evaluateTaskUsageAlerts(atRatio, 1); len(alerts) != 0 {
		t.Fatalf("at-threshold cache alerts = %v, want none", alerts)
	}

	// Compaction storm alert at the threshold.
	storm := mkSummary()
	storm.Compactions = taskCompactionStormThreshold - 1
	if alerts := evaluateTaskUsageAlerts(storm, 1); len(alerts) != 0 {
		t.Fatalf("below-threshold compactions alerts = %v, want none", alerts)
	}
	storm.Compactions = taskCompactionStormThreshold
	if alerts := evaluateTaskUsageAlerts(storm, 1); len(alerts) != 1 || alerts[0] != "compaction_storm" {
		t.Fatalf("storm alerts = %v, want [compaction_storm]", alerts)
	}

	// Multiple alerts are returned in a stable order.
	all := taskUsageSummary{
		TotalTokens:     taskLowCacheHitMinTokens + 1,
		TokensPerMinute: taskHighBurnTokensPerMinute + 1,
		Elapsed:         20 * time.Minute,
		CacheRatio:      0.1,
		Compactions:     taskCompactionStormThreshold,
	}
	got := evaluateTaskUsageAlerts(all, 0)
	want := []string{"high_token_burn_no_diff", "low_cache_hit_rate", "compaction_storm"}
	if len(got) != len(want) {
		t.Fatalf("all alerts = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("all alerts[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestTaskUsageStartedAt(t *testing.T) {
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	dispatched := created.Add(time.Minute)
	started := created.Add(2 * time.Minute)
	ts := func(v time.Time) pgtype.Timestamptz {
		return pgtype.Timestamptz{Time: v, Valid: true}
	}
	if got := taskUsageStartedAt(db.AgentTaskQueue{CreatedAt: ts(created), DispatchedAt: ts(dispatched), StartedAt: ts(started)}); !got.Equal(started) {
		t.Fatalf("startedAt = %v, want %v", got, started)
	}
	if got := taskUsageStartedAt(db.AgentTaskQueue{CreatedAt: ts(created), DispatchedAt: ts(dispatched)}); !got.Equal(dispatched) {
		t.Fatalf("fallback dispatched = %v, want %v", got, dispatched)
	}
	if got := taskUsageStartedAt(db.AgentTaskQueue{CreatedAt: ts(created)}); !got.Equal(created) {
		t.Fatalf("fallback created = %v, want %v", got, created)
	}
}

func TestTaskToResponseRunLimits(t *testing.T) {
	limits := taskRunLimits{MaxTurns: 400, TokenBudget: 30_000_000, WallClock: 7200}
	resp := taskToResponse(db.AgentTaskQueue{}, "ws-1", limits)
	if resp.MaxTurns != 400 || resp.TokenBudget != 30_000_000 || resp.WallClock != 7200 {
		t.Fatalf("limits = (%d, %d, %d), want (400, 30000000, 7200)", resp.MaxTurns, resp.TokenBudget, resp.WallClock)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["max_turns"] != float64(400) || decoded["token_budget"] != float64(30_000_000) || decoded["wall_clock"] != float64(7200) {
		t.Fatalf("marshaled limits = %v", decoded)
	}

	without := taskToResponse(db.AgentTaskQueue{}, "ws-1")
	if without.MaxTurns != 0 || without.TokenBudget != 0 || without.WallClock != 0 {
		t.Fatalf("limits without caller = (%d, %d, %d), want zeros", without.MaxTurns, without.TokenBudget, without.WallClock)
	}
}
