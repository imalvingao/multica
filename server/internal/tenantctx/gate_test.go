package tenantctx

import (
	"bytes"
	"log/slog"
	"strings"
	"sync"
	"testing"
)

var (
	allowDecision = Allow
	denyOld       = Deny(404, "not_found", "workspace not found")
	denySame      = Deny(404, "not_found", "workspace not found")
	denyOther     = Deny(403, "forbidden", "tenant does not match workspace")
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
	got, verdict := g.Decide(ModeDual, "workspace", denyOld, denySame)
	if got != denyOld || verdict != VerdictMatch {
		t.Fatalf("dual match: got (%+v, %s)", got, verdict)
	}
	got, verdict = g.Decide(ModeTenant, "workspace", denyOld, denySame)
	if got != denyOld || verdict != VerdictMatch {
		t.Fatalf("tenant match: got (%+v, %s)", got, verdict)
	}
	if g.Stopped() {
		t.Fatal("matching decisions must not stop the switch")
	}
}

// Without an approved stricter-denial exception, legacy allow + port deny is
// an unexplained difference. Both modes must latch and enforce the legacy
// allow on this request and every later request.
func TestGateOldAllowNewDenyStopsAndFallsBackInEveryMode(t *testing.T) {
	for _, mode := range []Mode{ModeDual, ModeTenant} {
		t.Run(string(mode), func(t *testing.T) {
			g := NewGate()
			got, verdict := g.Decide(mode, "workspace", allowDecision, denyOther)
			if verdict != VerdictUnexplained {
				t.Fatalf("verdict = %s, want unexplained", verdict)
			}
			if got != allowDecision {
				t.Fatalf("decision = %+v, want legacy allow", got)
			}
			if !g.Stopped() {
				t.Fatal("unexplained narrowing must latch the switch")
			}
			event, ok := g.StopEvent()
			if !ok || event.Verdict != VerdictUnexplained || event.Mode != mode ||
				event.Stage != "workspace" || event.Old != allowDecision || event.New != denyOther {
				t.Fatalf("unexpected stop event: %+v (ok=%v)", event, ok)
			}

			// The port now agrees with the legacy allow, but the latch still
			// makes every later decision come from the legacy path.
			got, verdict = g.Decide(mode, "token", allowDecision, allowDecision)
			if verdict != VerdictStoppedFallback {
				t.Fatalf("post-stop verdict = %s, want stopped_fallback", verdict)
			}
			if got != allowDecision {
				t.Fatalf("post-stop decision = %+v, want legacy decision", got)
			}
		})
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
			if !ok || event.Verdict != VerdictExpansion || event.Mode != mode ||
				event.Stage != "workspace" || event.Old != denyOld || event.New != allowDecision {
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
	// Both implementations deny, but with different responses. The switch
	// must stop and legacy must win in both modes.
	for _, mode := range []Mode{ModeDual, ModeTenant} {
		t.Run(string(mode), func(t *testing.T) {
			g := NewGate()
			got, verdict := g.Decide(mode, "workspace", denyOld, denyOther)
			if verdict != VerdictUnexplained {
				t.Fatalf("verdict = %s, want unexplained", verdict)
			}
			if got != denyOld {
				t.Fatalf("decision = %+v, want legacy deny fallback", got)
			}
			if !g.Stopped() {
				t.Fatal("unexplained difference must latch the switch")
			}
		})
	}
}

func TestGateLatchIsSharedAcrossStages(t *testing.T) {
	prev := DefaultGate()
	defaultGate = NewGate()
	t.Cleanup(func() { defaultGate = prev })

	// Workspace stage latches on an old-allow/new-deny difference.
	got, verdict := DefaultGate().Decide(ModeTenant, "workspace_tenant", allowDecision, denyOther)
	if verdict != VerdictUnexplained || got != allowDecision || !DefaultGate().Stopped() {
		t.Fatalf("workspace stage: got (%+v, %s), stopped=%v", got, verdict, DefaultGate().Stopped())
	}

	// Task-token epoch stage shares the same latch and falls back to its own
	// legacy decision, not to a legacy-mode decision.
	got, verdict = DefaultGate().Decide(ModeTenant, "task_token_epoch", allowDecision, denyOther)
	if verdict != VerdictStoppedFallback || got != allowDecision {
		t.Fatalf("token stage: got (%+v, %s), want (legacy allow, stopped_fallback)", got, verdict)
	}
	event, ok := DefaultGate().StopEvent()
	if !ok || event.Stage != "workspace_tenant" || event.Verdict != VerdictUnexplained {
		t.Fatalf("stop event changed or lost: %+v (ok=%v)", event, ok)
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
	got, verdict := g.Decide(ModeTenant, "workspace", denyOld, denySame)
	if got != denySame || verdict != VerdictMatch {
		t.Fatalf("after reset: got (%+v, %s)", got, verdict)
	}
}

func TestGateLogsStopAndDifferencesWithoutRequestData(t *testing.T) {
	logs := captureLogs(t)
	g := NewGate()
	g.Decide(ModeDual, "workspace", allowDecision, denyOther)
	out := logs.String()
	if !strings.Contains(out, "tenantctx shadow decision difference") {
		t.Fatalf("expected shadow difference warning, got %q", out)
	}
	if !strings.Contains(out, "tenantctx switch stopped; falling back to legacy decision") {
		t.Fatalf("expected stop error, got %q", out)
	}
	for _, want := range []string{
		"mode=dual",
		"stage=workspace",
		"verdict=unexplained",
		"old_allow=true",
		"new_allow=false",
		"new_status=403",
		"new_code=forbidden",
		"switch_stopped=true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stop log missing %q: %q", want, out)
		}
	}
	for _, forbidden := range []string{"path=", "user_id=", "tenant_id=", "token=", "Authorization", "X-Tenant-ID"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("stop log must not include %q: %q", forbidden, out)
		}
	}

	logs.Reset()
	g.Reset()
	g.Decide(ModeTenant, "token", denyOld, allowDecision)
	out = logs.String()
	if !strings.Contains(out, "verdict=expansion") || !strings.Contains(out, "switch_stopped=true") {
		t.Fatalf("expansion log missing structured fields: %q", out)
	}
	if !strings.Contains(out, "tenantctx shadow decision difference") ||
		!strings.Contains(out, "tenantctx switch stopped; falling back to legacy decision") {
		t.Fatalf("expansion should emit both difference and stop logs: %q", out)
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
				g.Decide(ModeTenant, "workspace", denyOld, denySame)
			} else {
				g.Decide(ModeDual, "workspace", denyOld, denySame)
			}
		}(i)
	}
	wg.Wait()
	if g.Stopped() {
		t.Fatal("matching decisions must not latch the switch")
	}
}
