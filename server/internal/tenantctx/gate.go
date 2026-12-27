package tenantctx

import (
	"log/slog"
	"sync"
	"time"
)

// Verdict classifies how the unified port's decision relates to the legacy
// decision for the same request.
type Verdict string

const (
	// VerdictLegacy means tenant checks are off; only the legacy decision ran.
	VerdictLegacy Verdict = "legacy"
	// VerdictMatch means both implementations returned the same outcome.
	VerdictMatch Verdict = "match"
	// VerdictExpansion means legacy denied the request and the port allowed it.
	// The allowed set widens, which always stops the switch.
	VerdictExpansion Verdict = "expansion"
	// VerdictUnexplained means the decisions differ without an approved rule:
	// either legacy allowed while the port denied, or both denied with a
	// different status, code or message. No stricter-denial exception is
	// approved in the current baseline, so a shrinking decision is also
	// unexplained and stops the switch.
	VerdictUnexplained Verdict = "unexplained"
	// VerdictStoppedFallback means the switch had already stopped; the legacy
	// decision was returned.
	VerdictStoppedFallback Verdict = "stopped_fallback"
)

// StopEvent records why the fail-safe switch latched.
type StopEvent struct {
	Time    time.Time
	Mode    Mode
	Stage   string
	Verdict Verdict
	Old     Decision
	New     Decision
}

// Gate compares legacy and unified-port decisions and controls whether the
// unified port may become authoritative.
//
// In dual mode the legacy decision is always returned. In tenant mode the
// unified-port decision is returned until the switch latches, after which the
// legacy decision is returned for every subsequent request. The latch is
// process-wide through DefaultGate and is one-way until restart or an explicit
// Reset.
type Gate struct {
	mu      sync.Mutex
	stopped bool
	stop    StopEvent
}

// NewGate returns a fresh gate in the running state.
func NewGate() *Gate { return &Gate{} }

var defaultGate = NewGate()

// DefaultGate is the process-wide gate shared by middleware.
func DefaultGate() *Gate { return defaultGate }

// Decide compares the decisions and returns the decision to enforce together
// with its verdict.
//
// Expansion and unexplained differences latch the switch immediately and fall
// back to the legacy decision even in tenant mode. An already-latched gate
// always returns the legacy decision.
func (g *Gate) Decide(mode Mode, stage string, oldDecision, newDecision Decision) (Decision, Verdict) {
	if !mode.TenantChecksEnabled() {
		return oldDecision, VerdictLegacy
	}

	g.mu.Lock()
	if g.stopped {
		g.mu.Unlock()
		return oldDecision, VerdictStoppedFallback
	}

	verdict := classify(oldDecision, newDecision)
	var event StopEvent
	latch := verdict == VerdictExpansion || verdict == VerdictUnexplained
	if latch {
		event = StopEvent{
			Time:    time.Now().UTC(),
			Mode:    mode,
			Stage:   stage,
			Verdict: verdict,
			Old:     oldDecision,
			New:     newDecision,
		}
		g.stopped = true
		g.stop = event
	}
	g.mu.Unlock()

	if verdict != VerdictMatch {
		attrs := []any{
			"mode", string(mode),
			"stage", stage,
			"verdict", string(verdict),
			"old_allow", oldDecision.Allow,
			"old_status", oldDecision.Status,
			"old_code", oldDecision.Code,
			"new_allow", newDecision.Allow,
			"new_status", newDecision.Status,
			"new_code", newDecision.Code,
			"switch_stopped", latch,
		}
		slog.Warn("tenantctx shadow decision difference", attrs...)
		if latch {
			slog.Error("tenantctx switch stopped; falling back to legacy decision", attrs...)
		}
	}

	if latch {
		return oldDecision, verdict
	}
	if mode == ModeDual {
		return oldDecision, verdict
	}
	return newDecision, verdict
}

func classify(oldDecision, newDecision Decision) Verdict {
	if oldDecision.Allow && newDecision.Allow {
		return VerdictMatch
	}
	if !oldDecision.Allow && newDecision.Allow {
		return VerdictExpansion
	}
	if oldDecision.Allow != newDecision.Allow {
		// Legacy allows while the port denies. No stricter-denial exception
		// is approved in the current baseline, so this is unexplained.
		return VerdictUnexplained
	}
	if oldDecision.Status == newDecision.Status &&
		oldDecision.Code == newDecision.Code &&
		oldDecision.Message == newDecision.Message {
		return VerdictMatch
	}
	return VerdictUnexplained
}

// Stopped reports whether the fail-safe switch has latched.
func (g *Gate) Stopped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stopped
}

// StopEvent returns the latch event and whether the switch is stopped.
func (g *Gate) StopEvent() (StopEvent, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stop, g.stopped
}

// Reset clears the latch. It exists for tests and controlled operator
// restarts; production traffic never calls it.
func (g *Gate) Reset() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = false
	g.stop = StopEvent{}
}
