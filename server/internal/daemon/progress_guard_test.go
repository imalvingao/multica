package daemon

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProgressGuardGracePeriodAndStrikes(t *testing.T) {
	const grace = 15 * time.Minute
	base := time.Hour
	p := newRunProgress(grace, base, time.Now())

	if strike, reason := p.check(base + grace - time.Nanosecond); strike != 0 || reason != "" {
		t.Fatalf("before grace period: strike=%d reason=%q, want 0/empty", strike, reason)
	}
	if strike, reason := p.check(base + grace); strike != 1 || reason != "no_progress" {
		t.Fatalf("at grace period: strike=%d reason=%q, want 1/no_progress", strike, reason)
	}
	if strike, reason := p.check(base + 2*grace - time.Nanosecond); strike != 0 || reason != "" {
		t.Fatalf("before second grace period: strike=%d reason=%q, want 0/empty", strike, reason)
	}
	if strike, _ := p.check(base + 2*grace); strike != 2 {
		t.Fatalf("second strike = %d, want 2", strike)
	}
	if strike, _ := p.check(base + 3*grace); strike != 3 {
		t.Fatalf("third strike = %d, want 3", strike)
	}
}

func TestProgressGuardFileWriteResetsStrikes(t *testing.T) {
	const grace = 15 * time.Minute
	base := time.Hour
	wall := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	p := newRunProgress(grace, base, wall)

	if strike, _ := p.check(base + grace); strike != 1 {
		t.Fatalf("expected first strike, got %d", strike)
	}
	if p.recordToolUse("Read", base+grace+time.Minute, wall.Add(time.Minute)) {
		t.Fatal("read-only tool must not count as file-write progress")
	}
	if strike, _ := p.check(base + 2*grace); strike != 2 {
		t.Fatalf("read-only tool should not reset strikes: strike=%d, want 2", strike)
	}
	if !p.recordToolUse("Edit", base+2*grace+time.Minute, wall.Add(31*time.Minute)) {
		t.Fatal("Edit must count as file-write progress")
	}
	if strike, _ := p.check(base + 3*grace); strike != 0 {
		t.Fatalf("write should reset strikes and push next strike out: strike=%d, want 0", strike)
	}
	if strike, _ := p.check(base + 3*grace + time.Minute); strike != 1 {
		t.Fatalf("strike after write: got %d, want 1", strike)
	}
}

func TestProgressGuardCompactionStorm(t *testing.T) {
	const grace = 15 * time.Minute
	p := newRunProgress(grace, 0, time.Now())

	for i := 1; i <= compactionStormThreshold-1; i++ {
		p.recordCompaction(time.Duration(i) * time.Minute)
	}
	if strike, reason := p.check(6 * time.Minute); strike != 0 || reason != "" {
		t.Fatalf("below threshold: strike=%d reason=%q, want 0/empty", strike, reason)
	}
	p.recordCompaction(6 * time.Minute)
	if strike, reason := p.check(6 * time.Minute); strike != 1 || reason != "compaction_storm" {
		t.Fatalf("storm: strike=%d reason=%q, want 1/compaction_storm", strike, reason)
	}
	// The window is cleared after a storm, so an immediate re-check is quiet.
	if strike, reason := p.check(6 * time.Minute); strike != 0 || reason != "" {
		t.Fatalf("after storm window clear: strike=%d reason=%q, want 0/empty", strike, reason)
	}
	recent, total := 0, 0
	if _, recent, total = p.telemetry(6 * time.Minute); recent != 0 || total != compactionStormThreshold {
		t.Fatalf("telemetry after storm: recent=%d total=%d, want 0/%d", recent, total, compactionStormThreshold)
	}
}

func TestProgressGuardCompactionWindowSlides(t *testing.T) {
	const grace = 100 * time.Minute
	p := newRunProgress(grace, 0, time.Now())

	for i := 0; i < compactionStormThreshold-1; i++ {
		p.recordCompaction(time.Duration(i) * time.Minute)
	}
	// At 31m the boundary at 0m is outside the 30m window, leaving fewer than
	// the threshold and no no-progress strike because grace is still open.
	if strike, reason := p.check(31 * time.Minute); strike != 0 || reason != "" {
		t.Fatalf("expired boundaries should not form a storm: strike=%d reason=%q", strike, reason)
	}
	p.recordCompaction(31 * time.Minute)
	if strike, reason := p.check(31 * time.Minute); strike != 0 || reason != "" {
		t.Fatalf("five in-window boundaries should not storm: strike=%d reason=%q", strike, reason)
	}
	_, recent, total := p.telemetry(31 * time.Minute)
	if recent != compactionStormThreshold-1 || total != compactionStormThreshold {
		t.Fatalf("telemetry after expiry: recent=%d total=%d, want %d/%d", recent, total, compactionStormThreshold-1, compactionStormThreshold)
	}
	p.recordCompaction(31 * time.Minute)
	if strike, reason := p.check(31 * time.Minute); strike != 1 || reason != "compaction_storm" {
		t.Fatalf("six in-window boundaries should storm: strike=%d reason=%q, want 1/compaction_storm", strike, reason)
	}
}

func TestProgressGuardTelemetryLastProgressAt(t *testing.T) {
	const grace = 15 * time.Minute
	wall := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	p := newRunProgress(grace, time.Hour, wall)

	gotWall, recent, total := p.telemetry(time.Hour)
	if !gotWall.Equal(wall) || recent != 0 || total != 0 {
		t.Fatalf("initial telemetry = (%v, %d, %d), want (%v, 0, 0)", gotWall, recent, total, wall)
	}
	writeWall := wall.Add(5 * time.Minute)
	if !p.recordToolUse("Write", time.Hour+5*time.Minute, writeWall) {
		t.Fatal("Write must count as progress")
	}
	p.recordCompaction(time.Hour + 6*time.Minute)
	gotWall, recent, total = p.telemetry(time.Hour + 7*time.Minute)
	if !gotWall.Equal(writeWall) || recent != 1 || total != 1 {
		t.Fatalf("after write telemetry = (%v, %d, %d), want (%v, 1, 1)", gotWall, recent, total, writeWall)
	}
	_, recent, total = p.telemetry(time.Hour + 40*time.Minute)
	if recent != 0 || total != 1 {
		t.Fatalf("after window telemetry = (recent=%d total=%d), want (0, 1)", recent, total)
	}
}

func TestProgressGuardDisabledWithZeroGrace(t *testing.T) {
	p := newRunProgress(0, 0, time.Now())
	if strike, reason := p.check(24 * time.Hour); strike != 0 || reason != "" {
		t.Fatalf("zero grace: strike=%d reason=%q, want 0/empty", strike, reason)
	}
}

func TestIsFileWriteTool(t *testing.T) {
	writes := []string{
		"Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch", "patch_apply",
		"str_replace_editor", "STR_REPLACE_BASED_EDIT_TOOL", "create_file",
		"write_file", "edit_file", "delete_file", "patch",
		"mcp__filesystem__write_file", "functions__edit", "mcp__codex__patch_apply",
	}
	for _, tool := range writes {
		if !isFileWriteTool(tool) {
			t.Errorf("isFileWriteTool(%q) = false, want true", tool)
		}
	}
	reads := []string{"", "Read", "Grep", "Glob", "Bash", "TodoWrite", "WebFetch", "ls", "read_file", "bash__grep"}
	for _, tool := range reads {
		if isFileWriteTool(tool) {
			t.Errorf("isFileWriteTool(%q) = true, want false", tool)
		}
	}
}

func TestProgressGuardTickInterval(t *testing.T) {
	if got := progressGuardTickInterval(15 * time.Minute); got != time.Minute {
		t.Fatalf("15m grace interval = %s, want 1m", got)
	}
	if got := progressGuardTickInterval(2 * time.Minute); got != 30*time.Second {
		t.Fatalf("2m grace interval = %s, want 30s", got)
	}
	if got := progressGuardTickInterval(time.Second); got != 250*time.Millisecond {
		t.Fatalf("1s grace interval = %s, want 250ms", got)
	}
}

func TestProgressGuardNoProgressTimeoutReason(t *testing.T) {
	got := noProgressTimeoutReason(15 * time.Minute)
	if !strings.Contains(got, "3") || !strings.Contains(got, "15m0s") {
		t.Fatalf("noProgressTimeoutReason = %q, want strike count and grace", got)
	}
}

func TestRunProgressGuardNudgesOnceThenCancels(t *testing.T) {
	const grace = time.Hour
	p := newRunProgress(grace, 0, time.Now())
	var clock atomic.Int64
	clock.Store(int64(grace))

	guardCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	nudges := make(chan string, 4)
	nudge := func(_ context.Context, text string) error {
		nudges <- text
		return nil
	}

	var d Daemon
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runProgressGuardWithClock(guardCtx, grace, p, nudge, cancel, &fired, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Duration {
			return time.Duration(clock.Load())
		}, time.Millisecond)
	}()

	waitFor := func(cond func() bool, msg string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cond() {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal(msg)
	}

	waitFor(func() bool { return progressStrikes(p) == 1 }, "guard did not issue first strike")
	select {
	case text := <-nudges:
		if text != progressGuardNudgeText {
			t.Fatalf("nudge text = %q, want progressGuardNudgeText", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first strike did not send nudge")
	}

	clock.Store(int64(2 * grace))
	waitFor(func() bool { return progressStrikes(p) == 2 }, "guard did not issue second strike")
	if fired.Load() {
		t.Fatal("guard fired before reaching max strikes")
	}

	clock.Store(int64(3 * grace))
	waitFor(func() bool { return fired.Load() }, "guard did not fire at max strikes")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit after cancel")
	}
	if len(nudges) != 0 {
		t.Fatalf("guard sent %d extra nudges, want only the strike-1 nudge", len(nudges))
	}
}

func progressStrikes(p *runProgress) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.strikes
}
