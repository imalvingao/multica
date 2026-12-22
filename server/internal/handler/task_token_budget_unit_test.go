package handler

import (
	"testing"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestTaskTokenUsageTotalSumsEveryCounterAcrossRows(t *testing.T) {
	rows := []db.TaskUsage{
		{Provider: "anthropic", Model: "claude-opus-5", InputTokens: 100, OutputTokens: 50, CacheReadTokens: 10, CacheWriteTokens: 5},
		{Provider: "deepseek", Model: "deepseek:v4.1-flash", InputTokens: 1000, OutputTokens: 200, CacheReadTokens: 400, CacheWriteTokens: 0},
	}
	if got := taskTokenUsageTotal(rows); got != 1765 {
		t.Fatalf("total = %d, want 1765", got)
	}
	if got := taskTokenUsageTotal(nil); got != 0 {
		t.Fatalf("empty total = %d, want 0", got)
	}
}

func TestTaskTokenBudgetStopEligible(t *testing.T) {
	for _, status := range []string{"queued", "dispatched", "running", "waiting_local_directory", "deferred"} {
		if !taskTokenBudgetStopEligible(status) {
			t.Errorf("status %q should be eligible for budget cancellation", status)
		}
	}
	for _, status := range []string{"completed", "failed", "cancelled", ""} {
		if taskTokenBudgetStopEligible(status) {
			t.Errorf("status %q must not be eligible for budget cancellation", status)
		}
	}
}
