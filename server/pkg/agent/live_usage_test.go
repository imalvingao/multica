package agent

import (
	"reflect"
	"testing"
)

func TestLiveUsageSnapshotSanitizesAndCopies(t *testing.T) {
	t.Parallel()

	source := map[string]TokenUsage{
		"model-a": {InputTokens: 10, OutputTokens: 2},
		"negative": {
			InputTokens:      -5,
			OutputTokens:     -1,
			CacheReadTokens:  -2,
			CacheWriteTokens: -3,
			CostUSDTicks:     -4,
		},
		"mixed": {
			InputTokens:      -5,
			OutputTokens:     4,
			CacheReadTokens:  3,
			CacheWriteTokens: 2,
		},
		"oversized":       {InputTokens: maxLiveUsageCounterTokens + 1},
		"zero":            {},
		"":                {InputTokens: 99},
		"cost-only-valid": {CostUSDTicks: 7},
	}

	got := liveUsageSnapshot(source)
	want := map[string]TokenUsage{
		"model-a":         {InputTokens: 10, OutputTokens: 2},
		"mixed":           {OutputTokens: 4, CacheReadTokens: 3, CacheWriteTokens: 2},
		"cost-only-valid": {CostUSDTicks: 7},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("liveUsageSnapshot() = %#v, want %#v", got, want)
	}

	// A snapshot must not alias the accumulator it was taken from.
	if source["model-a"].InputTokens != 10 {
		t.Fatalf("snapshot mutated source: %#v", source["model-a"])
	}
	got["model-a"] = TokenUsage{InputTokens: 999}
	if source["model-a"].InputTokens != 10 {
		t.Fatalf("snapshot and source share state: %#v", source["model-a"])
	}

	if snapshot := liveUsageSnapshot(map[string]TokenUsage{
		"":     {InputTokens: 1},
		"zero": {},
		"neg":  {InputTokens: -1},
		"huge": {OutputTokens: maxLiveUsageCounterTokens + 1},
	}); snapshot != nil {
		t.Fatalf("snapshot with no usable entries = %#v, want nil", snapshot)
	}
	if snapshot := liveUsageSnapshot(nil); snapshot != nil {
		t.Fatalf("nil usage snapshot = %#v, want nil", snapshot)
	}
}

func TestNotifyLiveUsageHandsOffFreshSnapshotOnly(t *testing.T) {
	t.Parallel()

	var observed []int64
	calls := 0
	notifyLiveUsage(func(usage map[string]TokenUsage) {
		calls++
		observed = append(observed, usage["m"].InputTokens)
		// The callback mutating its argument must not affect later snapshots.
		for model, value := range usage {
			value.InputTokens = 12345
			usage[model] = value
		}
	}, map[string]TokenUsage{"m": {InputTokens: 1}})
	notifyLiveUsage(func(usage map[string]TokenUsage) {
		calls++
		observed = append(observed, usage["m"].InputTokens)
	}, map[string]TokenUsage{"m": {InputTokens: 0}})

	if calls != 1 || len(observed) != 1 {
		t.Fatalf("callback calls = %d, observations = %d, want 1 and 1", calls, len(observed))
	}
	if observed[0] != 1 {
		t.Fatalf("first snapshot input = %d, want 1", observed[0])
	}
	notifyLiveUsage(nil, map[string]TokenUsage{"m": {InputTokens: 1}})
}
