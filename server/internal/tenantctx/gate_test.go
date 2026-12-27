package tenantctx

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

var (
	allowDecision   = Allow
	denyOld         = Deny(404, "not_found", "workspace not found")
	denyNewStricter = Deny(404, "not_found", "workspace not found")
	denyOther       = Deny(403, "forbidden", "tenant does not match workspace")
)

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestGateLegacyReturnsLegacyDecision(t *testing.T) {
	g := NewGate()
	got, verdict := g.Decide(ModeLegacy, "workspace", allowDecision, denyOld)
	if got != allowDecision || verdict != VerdictLegacy {
		t.Fatalf("legacy: got (%+v, %s), want (allow, legacy)", got, verdict)
	}
	if g.Stopped() {
		t.Fatal("legacy mode must not latch the switch even when the port denies")
	}
}

func TestGateMatch(t *testing.T) {
	g := NewGate()
	got, verdict := g.Decide(ModeDual, "workspace", denyOld, denyNewStricter)
	if got != denyOld || verdict != VerdictMatch {
		t.Fatalf("dual match: got (%+v, %s)", got, verdict)
	}
	got, verdict = g.Decide(ModeTenant, "workspace", denyOld, denyNewStricter)
	if got != denyNewStricter || verdict != VerdictMatch {
		t.Fatalf("tenant match: got (%+v, %s)", got, verdict)
	}
	if g.Stopped() {
		t.Fatal("matching decisions must not stop the switch")
	}
}

func TestGateDualKeepsLegacyAuthoritative(t *testing.T) {
	// Legacy allows while the port denies: an explained narrowing (stricter).
	g := NewGate()
	got, verdict := g.Decide(ModeDual, "workspace", allowDecision, denyOther)
	if got != allowDecision || verdict != VerdictStricter {
		t.Fatalf("dual stricter: got (%+v, %s), want legacy allow and stricter", got, verdict)
	}
	if g.Stopped() {
		t.Fatal("a stricter port decision must not stop the switch")
	}
}

func TestGateTenantUsesPortUntilStricter(t *testing.T) {
	g := NewGate()
	got, verdict := g.Decide(ModeTenant, "workspace", allowDecision, denyOther)
	if got != denyOther || verdict != VerdictStricter {
		t.Fatalf("tenant stricter: got (%+v, %s), want port deny and stricter", got, verdict)
	}
	if g.Stopped() {
		t.Fatal("a stricter port decision must not stop the switch")
	}
}

func TestGateExpansionStopsAndFallsBackInEveryMode(t *testing.T) {
	for _, mode := range []Mode{ModeDual, ModeTenant} {
		t.Run(string(mode), func(t *testing.T) {
			g := NewGate()
			got, verdict := g.Decide(mode, "workspace", denyOld, allowDecision)
			if verdict != VerdictExpansion {
				t.Fatalf("verdict = %s, want expansion", verdict)
			}
			if got != denyOld {
				t.Fatalf("decision = %+v, want legacy deny fallback", got)
			}
			if !g.Stopped() {
				t.Fatal("expansion must latch the switch")
			}
			event, ok := g.StopEvent()
			if !ok || event.Verdict != VerdictExpansion || event.Mode != mode || event.Stage != "workspace" || event.Old != denyOld || event.New != allowDecision {
				t.Fatalf("unexpected stop event: %+v (ok=%v)", event, ok)
			}

			// Once stopped, even a matching suggestion from the port falls
			// back to the legacy decision.
			got, verdict = g.Decide(mode, "token", denyOther, denyOther)
			if verdict != VerdictStoppedFallback {
				t.Fatalf("post-stop verdict = %s, want stopped_fallback", verdict)
			}
			if got != denyOther {
				t.Fatalf("post-stop decision = %+v, want legacy decision", got)
			}
		})
	}
}

func TestGateUnexplainedDifferenceStops(t *testing.T) {
	// Both implementations deny, but with different responses. That is not an
	// explained narrowing, so the switch must stop and legacy must win.
	g := NewGate()
	got, verdict := g.Decide(ModeTenant, "workspace", denyOld, denyOther)
	if verdict != VerdictUnexplained {
		t.Fatalf("verdict = %s, want unexplained", verdict)
	}
	if got != denyOld {
		t.Fatalf("decision = %+v, want legacy deny fallback", got)
	}
	if !g.Stopped() {
		t.Fatal("unexplained difference must latch the switch")
	}
}

func TestGateResetClearsLatch(t *testing.T) {
	g := NewGate()
	g.Decide(ModeTenant, "workspace", denyOld, allowDecision)
	if !g.Stopped() {
		t.Fatal("expected switch to stop")
	}
	g.Reset()
	if g.Stopped() {
		t.Fatal("reset must clear the latch")
	}
	got, verdict := g.Decide(ModeTenant, "workspace", denyOld, denyNewStricter)
	if got != denyNewStricter || verdict != VerdictMatch {
		t.Fatalf("after reset: got (%+v, %s)", got, verdict)
	}
}

func TestGateLogsStopAndDifferencesWithoutRequestData(t *testing.T) {
	logs := captureLogs(t)
	g := NewGate()
	g.Decide(ModeDual, "workspace", allowDecision, denyOther)
	if !strings.Contains(logs.String(), "tenantctx shadow decision difference") || !strings.Contains(logs.String(), "verdict=stricter") {
		t.Fatalf("expected shadow difference log, got %q", logs.String())
	}
	logs.Reset()
	g.Decide(ModeDual, "token", denyOld, allowDecision)
	out := logs.String()
	if !strings.Contains(out, "tenantctx switch stopped; falling back to legacy decision") {
		t.Fatalf("expected stop log, got %q", out)
	}
	if !strings.Contains(out, "verdict=expansion") || !strings.Contains(out, "switch_stopped=true") {
		t.Fatalf("stop log missing structured fields: %q", out)
	}
}

func TestGateConcurrentDecideDoesNotRace(t *testing.T) {
	g := NewGate()
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				g.Decide(ModeTenant, "workspace", denyOld, denyNewStricter)
			} else {
				g.Decide(ModeDual, "workspace", allowDecision, denyOther)
			}
		}(i)
	}
	wg.Wait()
	if g.Stopped() {
		t.Fatal("matching and stricter decisions must not latch the switch")
	}
}
