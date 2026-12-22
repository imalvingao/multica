package agent

// Guards for the live usage snapshots reported through ExecOptions.OnUsage.
//
// A live report feeds the server's per-task token budget, so one corrupt or
// replayed provider event must not be able to charge nonsense to the task. The
// ceiling sits orders of magnitude above a real task budget, so it only
// triggers on malformed input, not on legitimate work.
const maxLiveUsageCounterTokens int64 = 1_000_000_000

func clampNonNegativeUsageTokens(v int64) int64 {
	if v < 0 {
		return 0
	}
	return v
}

// liveUsageSnapshot returns a deep-copied, sanitized snapshot keyed exactly
// like Result.Usage so a live report and the terminal report upsert the same
// (task, provider, model) rows. Entries with no tokens are omitted so a run
// that has not metered anything stays unknown instead of reporting zero.
func liveUsageSnapshot(usage map[string]TokenUsage) map[string]TokenUsage {
	if len(usage) == 0 {
		return nil
	}
	out := make(map[string]TokenUsage, len(usage))
	for model, u := range usage {
		if model == "" {
			continue
		}
		if u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 || u.CostUSDTicks < 0 {
			u = TokenUsage{
				InputTokens:      clampNonNegativeUsageTokens(u.InputTokens),
				OutputTokens:     clampNonNegativeUsageTokens(u.OutputTokens),
				CacheReadTokens:  clampNonNegativeUsageTokens(u.CacheReadTokens),
				CacheWriteTokens: clampNonNegativeUsageTokens(u.CacheWriteTokens),
				CostUSDTicks:     clampNonNegativeUsageTokens(u.CostUSDTicks),
			}
		}
		if u.InputTokens > maxLiveUsageCounterTokens ||
			u.OutputTokens > maxLiveUsageCounterTokens ||
			u.CacheReadTokens > maxLiveUsageCounterTokens ||
			u.CacheWriteTokens > maxLiveUsageCounterTokens {
			continue
		}
		if u.InputTokens == 0 && u.OutputTokens == 0 && u.CacheReadTokens == 0 && u.CacheWriteTokens == 0 && u.CostUSDTicks <= 0 {
			continue
		}
		out[model] = u
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// notifyLiveUsage hands a sanitized snapshot to the daemon's live metering
// sink. The snapshot is a fresh map, so later accumulator updates cannot mutate
// what the callback observed. Callers must not hold their accounting lock here.
func notifyLiveUsage(onUsage func(map[string]TokenUsage), usage map[string]TokenUsage) {
	if onUsage == nil {
		return
	}
	if snapshot := liveUsageSnapshot(usage); len(snapshot) > 0 {
		onUsage(snapshot)
	}
}
