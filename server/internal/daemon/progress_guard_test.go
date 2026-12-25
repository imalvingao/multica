package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/progressguard"
)

var testWallBase = time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)

func newTestProgress(t *testing.T, policy progressguard.Policy, workDir string) *runProgress {
	t.Helper()
	p := newRunProgress(policy.Grace, 0, testWallBase)
	p.configure(policy, workDir, true)
	return p
}

func tickAt(p *runProgress, at time.Duration) progressTickResult {
	return p.tick(at, testWallBase.Add(at))
}

func tickEveryMinute(t *testing.T, p *runProgress, from, to time.Duration) ([]progressNudge, *progressTickResult) {
	t.Helper()
	var nudges []progressNudge
	var cancel *progressTickResult
	start := from
	if start <= 0 {
		start = time.Minute
	}
	for at := start; at <= to; at += time.Minute {
		result := tickAt(p, at)
		if result.Nudge != nil {
			nudges = append(nudges, *result.Nudge)
		}
		if result.Cancel {
			copyResult := result
			cancel = &copyResult
			break
		}
	}
	return nudges, cancel
}

func checkpointFields() map[string]any {
	return map[string]any{
		"version":    1,
		"status":     "in_progress",
		"summary":    "Completed API audit with concrete findings ready",
		"evidence":   []string{"server/internal/daemon/progress_guard.go:42 verified"},
		"next_step":  "Run targeted integration tests and report",
		"updated_at": "2026-12-24T07:30:00Z",
	}
}

func checkpointJSON(t *testing.T, fields map[string]any) []byte {
	t.Helper()
	data, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal checkpoint: %v", err)
	}
	return data
}

var checkpointMtime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func writeCheckpointFile(t *testing.T, workDir string, data []byte) string {
	t.Helper()
	path := filepath.Join(workDir, progressguard.CheckpointRelPath)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write checkpoint: %v", err)
	}
	checkpointMtime = checkpointMtime.Add(time.Second)
	if err := os.Chtimes(path, checkpointMtime, checkpointMtime); err != nil {
		t.Fatalf("touch checkpoint: %v", err)
	}
	return path
}

func eventMessages(result progressTickResult) []string {
	msgs := make([]string, 0, len(result.Events))
	for _, event := range result.Events {
		msgs = append(msgs, event.Msg)
	}
	return msgs
}

func hasEvent(result progressTickResult, msg string) bool {
	for _, event := range result.Events {
		if event.Msg == msg {
			return true
		}
	}
	return false
}

func eventAttr(result progressTickResult, msg, key string) any {
	for _, event := range result.Events {
		if event.Msg != msg {
			continue
		}
		for i := 0; i+1 < len(event.Attrs); i += 2 {
			if event.Attrs[i] == key {
				return event.Attrs[i+1]
			}
		}
	}
	return nil
}

func TestProgressGuardGracePeriodAndStrikes(t *testing.T) {
	const grace = 15 * time.Minute
	p := newRunProgress(grace, time.Hour, testWallBase)

	if result := p.tick(time.Hour+grace-time.Nanosecond, testWallBase.Add(grace-time.Nanosecond)); result.Strike != 0 || result.Reason != "" {
		t.Fatalf("before grace period: strike=%d reason=%q, want 0/empty", result.Strike, result.Reason)
	}
	if result := p.tick(time.Hour+grace, testWallBase.Add(grace)); result.Strike != 1 || result.Reason != progressguard.TriggerNoProgress {
		t.Fatalf("at grace period: strike=%d reason=%q, want 1/no_progress", result.Strike, result.Reason)
	}
	if result := p.tick(time.Hour+2*grace-time.Nanosecond, testWallBase.Add(2*grace-time.Nanosecond)); result.Strike != 0 || result.Reason != "" {
		t.Fatalf("before second grace period: strike=%d reason=%q, want 0/empty", result.Strike, result.Reason)
	}
	if result := p.tick(time.Hour+2*grace, testWallBase.Add(2*grace)); result.Strike != 2 {
		t.Fatalf("second strike = %d, want 2", result.Strike)
	}
	result := p.tick(time.Hour+3*grace, testWallBase.Add(3*grace))
	if !result.Cancel || result.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("at hard ceiling: cancel=%v trigger=%q, want true/hard_ceiling", result.Cancel, result.Trigger)
	}
}

func TestProgressGuardDisabledWithZeroGrace(t *testing.T) {
	p := newRunProgress(0, 0, testWallBase)
	if result := p.tick(24*time.Hour, testWallBase.Add(24*time.Hour)); result.Cancel || result.Strike != 0 || result.Nudge != nil {
		t.Fatalf("zero grace: result=%+v, want no-op", result)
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
	if !strings.Contains(got, "3") || !strings.Contains(got, "15m0s") || !strings.Contains(got, "no-progress guard") {
		t.Fatalf("noProgressTimeoutReason = %q, want strike count, grace and guard label", got)
	}
}

// S1: an idle read-only run gets reminders at 15m and 30m and is cancelled at
// 45m with no valid checkpoint.
func TestProgressGuardScenarioS1ReadOnlyIdleK0(t *testing.T) {
	workDir := t.TempDir()
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	p.recordToolUse("Bash", "ls-1", map[string]any{"command": "ls"}, 1*time.Minute, testWallBase)
	p.recordToolUse("Read", "read-1", map[string]any{"file_path": "README.md"}, 2*time.Minute, testWallBase)

	nudges, cancel := tickEveryMinute(t, p, 0, 46*time.Minute)
	if len(nudges) != 2 {
		t.Fatalf("nudges = %d, want 2", len(nudges))
	}
	if nudges[0].Strike != 1 || !strings.HasPrefix(nudges[0].Text, "[PROGRESS CHECK 1/2]") {
		t.Fatalf("first nudge = %+v", nudges[0])
	}
	if nudges[1].Strike != 2 || !strings.HasPrefix(nudges[1].Text, "[PROGRESS CHECK 2/2 — FINAL WARNING]") {
		t.Fatalf("second nudge = %+v", nudges[1])
	}
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel = %+v, want hard_ceiling at 45m", cancel)
	}
	if p.cancelTimeForTest() != 45*time.Minute {
		t.Fatalf("cancel time = %s, want 45m", p.cancelTimeForTest())
	}
	handoff := p.handoffText()
	if !strings.Contains(handoff, "no valid checkpoint recorded") {
		t.Fatalf("handoff missing no-checkpoint line:\n%s", handoff)
	}
	if !strings.Contains(handoff, "tool_call_count: 2") || !strings.Contains(handoff, "recent_tools: Bash, Read") {
		t.Fatalf("handoff missing diagnostics:\n%s", handoff)
	}
	if !strings.HasSuffix(handoff, progressguard.ResumeHint) {
		t.Fatalf("handoff missing resume hint:\n%s", handoff)
	}
	if len(handoff) > progressguard.MaxHandoffBytes {
		t.Fatalf("handoff length = %d, want <= %d", len(handoff), progressguard.MaxHandoffBytes)
	}
}

// S2 (K=0): a checkpoint is accepted and carried in the handoff but does not
// extend the 45m cancellation.
func TestProgressGuardScenarioS2CheckpointK0NoExtension(t *testing.T) {
	workDir := t.TempDir()
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	nudges, cancel := tickEveryMinute(t, p, 0, 15*time.Minute)
	if len(nudges) != 1 {
		t.Fatalf("nudges at 15m = %d, want 1", len(nudges))
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	result := tickAt(p, 16*time.Minute)
	if !hasEvent(result, "checkpoint_accepted") {
		t.Fatalf("checkpoint not accepted at 16m: %v", eventMessages(result))
	}
	if eventAttr(result, "checkpoint_accepted", "extension_granted") != false {
		t.Fatalf("K=0 checkpoint must not grant an extension")
	}
	if !hasEvent(result, "checkpoint_recorded_no_extension") {
		t.Fatalf("missing checkpoint_recorded_no_extension: %v", eventMessages(result))
	}
	more, cancel := tickEveryMinute(t, p, 17*time.Minute, 50*time.Minute)
	if len(more) != 1 {
		t.Fatalf("nudges after checkpoint = %d, want 1 (30m)", len(more))
	}
	if cancel == nil || !cancel.Cancel {
		t.Fatal("run was not cancelled at 45m")
	}
	if p.cancelTimeForTest() != 45*time.Minute {
		t.Fatalf("cancel time = %s, want 45m", p.cancelTimeForTest())
	}
	handoff := p.handoffText()
	if !strings.Contains(handoff, "status: in_progress") || !strings.Contains(handoff, "Completed API audit") || !strings.Contains(handoff, "server/internal/daemon/progress_guard.go:42 verified") {
		t.Fatalf("handoff missing accepted checkpoint:\n%s", handoff)
	}
	if !strings.Contains(handoff, "max_checkpoint_extensions=0 extensions_used=0") {
		t.Fatalf("handoff missing K=0 parameters:\n%s", handoff)
	}
}

// S2 (K=1): a checkpoint at 16m resets strikes and grants one extension; the
// next reminders fire at 31m and 46m and the hard ceiling cancels at 60m.
func TestProgressGuardScenarioS2CheckpointK1ExtendsToHardCeiling(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	first, cancel := tickEveryMinute(t, p, 0, 15*time.Minute)
	if len(first) != 1 || cancel != nil {
		t.Fatalf("at 15m nudges=%d cancel=%v, want 1/nil", len(first), cancel)
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	result := tickAt(p, 16*time.Minute)
	if !hasEvent(result, "checkpoint_accepted") {
		t.Fatalf("checkpoint not accepted: %v", eventMessages(result))
	}
	if eventAttr(result, "checkpoint_accepted", "extension_granted") != true {
		t.Fatal("K=1 checkpoint did not grant an extension")
	}
	rest, cancel := tickEveryMinute(t, p, 17*time.Minute, 65*time.Minute)
	if len(rest) != 2 {
		t.Fatalf("reminders after extension = %d, want 2", len(rest))
	}
	if rest[0].Strike != 1 || rest[1].Strike != 2 {
		t.Fatalf("post-extension reminder strikes = %d,%d, want 1,2", rest[0].Strike, rest[1].Strike)
	}
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel = %+v, want hard_ceiling", cancel)
	}
	if p.cancelTimeForTest() != 60*time.Minute {
		t.Fatalf("cancel time = %s, want 60m", p.cancelTimeForTest())
	}
	handoff := p.handoffText()
	if !strings.Contains(handoff, "trigger=hard_ceiling") || !strings.Contains(handoff, "max_checkpoint_extensions=1 extensions_used=1") {
		t.Fatalf("handoff header wrong:\n%s", handoff)
	}
}

// S3 (K=1): a checkpoint at 5m grants one extension; repeated identical
// checkpoints are rejected and the run cancels at 50m (effective + 45m).
func TestProgressGuardScenarioS3RepeatedCheckpointCancelsAtEffectivePlusGrace(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	result := tickAt(p, 5*time.Minute)
	if !hasEvent(result, "checkpoint_accepted") || eventAttr(result, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("first checkpoint not accepted with extension: %v", eventMessages(result))
	}
	// Repeated identical checkpoints are rejected every five minutes while the
	// run ticks once per minute; reminders fire at 20m and 35m and the run
	// cancels at 50m (effective + 45m).
	var nudges []progressNudge
	var cancel *progressTickResult
	rejections := 0
	for at := time.Minute; at <= 55*time.Minute; at += time.Minute {
		if at%(5*time.Minute) == 0 && at >= 10*time.Minute {
			writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
		}
		res := tickAt(p, at)
		if hasEvent(res, "checkpoint_rejected") && eventAttr(res, "checkpoint_rejected", "reason") == "duplicate_content" {
			rejections++
		}
		if res.Nudge != nil {
			nudges = append(nudges, *res.Nudge)
		}
		if res.Cancel {
			copyResult := res
			cancel = &copyResult
			break
		}
	}
	if rejections != 9 {
		t.Fatalf("duplicate rejections = %d, want 9", rejections)
	}
	if len(nudges) != 2 {
		t.Fatalf("nudges = %d, want 2", len(nudges))
	}
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerNoProgress {
		t.Fatalf("cancel = %+v, want no_progress", cancel)
	}
	if p.cancelTimeForTest() != 50*time.Minute {
		t.Fatalf("cancel time = %s, want 50m", p.cancelTimeForTest())
	}
	if !strings.Contains(p.handoffText(), "extensions_used=1") {
		t.Fatalf("handoff missing extension count:\n%s", p.handoffText())
	}
}

// K=2 hard ceiling: two extensions let the run reach the 75m ceiling.
func TestProgressGuardScenarioK2HardCeilingAt75m(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 2}
	p := newTestProgress(t, policy, workDir)
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	res := tickAt(p, 10*time.Minute)
	if eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("first checkpoint not extended: %v", eventMessages(res))
	}
	fields := checkpointFields()
	fields["evidence"] = []string{"server/internal/daemon/progress_handoff.go:61 verified"}
	fields["summary"] = "Second checkpoint records verified handoff and reminder behavior"
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	res = tickAt(p, 30*time.Minute)
	if eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("second checkpoint not extended: %v", eventMessages(res))
	}
	_, cancel := tickEveryMinute(t, p, 31*time.Minute, 80*time.Minute)
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel = %+v, want hard_ceiling", cancel)
	}
	if p.cancelTimeForTest() != 75*time.Minute {
		t.Fatalf("cancel time = %s, want 75m", p.cancelTimeForTest())
	}
}

// S4: normal code work with confirmed file writes every 10m never triggers the
// progress guard and resets extension usage on every write.
func TestProgressGuardScenarioS4ConfirmedWritesNeverCancel(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "main.go")
	if err := os.WriteFile(target, []byte("initial"), 0o644); err != nil {
		t.Fatal(err)
	}
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	if res := tickAt(p, 5*time.Minute); eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("checkpoint at 5m not extended: %v", eventMessages(res))
	}
	var nudges []progressNudge
	for at := 10 * time.Minute; at <= 90*time.Minute; at += time.Minute {
		if at%10 == 0 {
			callID := "write-" + at.String()
			p.recordToolUse("Write", callID, map[string]any{"file_path": target}, at, testWallBase.Add(at))
			if err := os.WriteFile(target, []byte(callID), 0o644); err != nil {
				t.Fatal(err)
			}
			ok, reason := p.recordToolResult("Write", callID, false, "", at, testWallBase.Add(at))
			if !ok || reason != "progress_recorded" {
				t.Fatalf("write at %s not recorded: ok=%v reason=%q", at, ok, reason)
			}
		}
		res := tickAt(p, at)
		if res.Nudge != nil {
			nudges = append(nudges, *res.Nudge)
		}
		if res.Cancel {
			t.Fatalf("normal write run cancelled at %s", at)
		}
	}
	if len(nudges) != 0 {
		t.Fatalf("normal write run got %d nudges, want 0", len(nudges))
	}
	snap := p.telemetry(90 * time.Minute)
	if snap.CheckpointExtensions != 0 {
		t.Fatalf("extensions used after writes = %d, want 0", snap.CheckpointExtensions)
	}
}

// S5: compaction storms consume one strike, do not stack with a stale strike in
// the same tick, and clear their rolling window.
func TestProgressGuardCompactionStorm(t *testing.T) {
	const grace = 100 * time.Minute
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)

	for i := 1; i <= compactionStormThreshold-1; i++ {
		p.recordCompaction(time.Duration(i) * time.Minute)
		res := tickAt(p, time.Duration(i)*time.Minute)
		if res.Strike != 0 || res.Cancel {
			t.Fatalf("below threshold at %dm: %+v", i, res)
		}
	}
	p.recordCompaction(6 * time.Minute)
	res := tickAt(p, 6*time.Minute)
	if res.Strike != 1 || res.Reason != progressguard.TriggerCompactionStorm || res.Cancel {
		t.Fatalf("storm tick = %+v, want strike 1 compaction_storm", res)
	}
	if res.Nudge == nil || res.Nudge.Strike != 1 || res.Nudge.Reason != progressguard.TriggerCompactionStorm {
		t.Fatalf("storm nudge = %+v", res.Nudge)
	}
	// Window cleared and nextStrike pushed out: an immediate re-check is quiet.
	if again := tickAt(p, 6*time.Minute); again.Strike != 0 || again.Cancel {
		t.Fatalf("after storm window clear: %+v", again)
	}
	snap := p.telemetry(6 * time.Minute)
	if snap.Compactions != 0 || snap.TotalCompactions != compactionStormThreshold {
		t.Fatalf("telemetry after storm: recent=%d total=%d, want 0/%d", snap.Compactions, snap.TotalCompactions, compactionStormThreshold)
	}
}

func TestProgressGuardCompactionWindowSlides(t *testing.T) {
	const grace = 100 * time.Minute
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)
	for i := 0; i < compactionStormThreshold-1; i++ {
		p.recordCompaction(time.Duration(i) * time.Minute)
	}
	res := tickAt(p, 31*time.Minute)
	if res.Strike != 0 || res.Reason != "" {
		t.Fatalf("expired boundaries should not form a storm: %+v", res)
	}
	p.recordCompaction(31 * time.Minute)
	res = tickAt(p, 31*time.Minute)
	if res.Strike != 0 || res.Reason != "" {
		t.Fatalf("five in-window boundaries should not storm: %+v", res)
	}
	snap := p.telemetry(31 * time.Minute)
	if snap.Compactions != compactionStormThreshold-1 || snap.TotalCompactions != compactionStormThreshold {
		t.Fatalf("telemetry after expiry: recent=%d total=%d, want %d/%d", snap.Compactions, snap.TotalCompactions, compactionStormThreshold-1, compactionStormThreshold)
	}
	p.recordCompaction(31 * time.Minute)
	res = tickAt(p, 31*time.Minute)
	if res.Strike != 1 || res.Reason != progressguard.TriggerCompactionStorm {
		t.Fatalf("six in-window boundaries should storm: %+v", res)
	}
}

func TestProgressGuardCompactionStormDoesNotStackWithStaleStrike(t *testing.T) {
	const grace = 15 * time.Minute
	p := newTestProgress(t, progressguard.DefaultPolicy(grace), "")
	for i := 0; i < compactionStormThreshold; i++ {
		p.recordCompaction(10*time.Minute + time.Duration(i)*time.Second)
	}
	res := tickAt(p, 15*time.Minute)
	if res.Strike != 1 || res.Reason != progressguard.TriggerCompactionStorm {
		t.Fatalf("storm at stale boundary: %+v, want single storm strike", res)
	}
	if progressStrikes(p) != 1 {
		t.Fatalf("strikes = %d, want 1", progressStrikes(p))
	}
	// The storm cleared the window, so the next tick is quiet until the
	// freshly pushed strike deadline.
	if next := tickAt(p, 16*time.Minute); next.Strike != 0 || next.Cancel {
		t.Fatalf("tick after storm should be quiet: %+v", next)
	}
	if next := tickAt(p, 30*time.Minute); next.Strike != 2 || next.Reason != progressguard.TriggerNoProgress {
		t.Fatalf("stale strike after storm = %+v, want strike 2", next)
	}
}

func TestProgressGuardCompactionStormCanCancel(t *testing.T) {
	workDir := t.TempDir()
	p := newTestProgress(t, progressguard.DefaultPolicy(5*time.Minute), workDir)
	// Three storm windows, each with six compactions inside five minutes, while
	// grace is short enough that each storm strike advances toward cancellation.
	var cancel *progressTickResult
	for window := 0; window < 3 && cancel == nil; window++ {
		base := time.Duration(window) * 4 * time.Minute
		for i := 0; i < compactionStormThreshold; i++ {
			p.recordCompaction(base + time.Duration(i)*time.Second)
		}
		res := tickAt(p, base+3*time.Minute)
		if res.Cancel {
			copyResult := res
			cancel = &copyResult
			break
		}
	}
	// Compactions are 4m apart, so the 30m window can retain up to 8 entries;
	// a storm clears the window after each detection. Drive explicit ticks to
	// ensure cancellation is reached within the grace/ceiling window.
	if cancel == nil {
		for at := 12 * time.Minute; at <= 20*time.Minute; at += time.Second {
			p.recordCompaction(at)
			res := tickAt(p, at)
			if res.Cancel {
				copyResult := res
				cancel = &copyResult
				break
			}
		}
	}
	if cancel == nil || !cancel.Cancel {
		t.Fatal("repeated compaction storms did not cancel")
	}
	if p.cancelTrigger() != progressguard.TriggerCompactionStorm {
		t.Fatalf("cancel trigger = %q, want compaction_storm", p.cancelTrigger())
	}
}

func TestProgressGuardTelemetryAndApplyTo(t *testing.T) {
	const grace = 15 * time.Minute
	p := newTestProgress(t, progressguard.DefaultPolicy(grace), "")
	snap := p.telemetry(0)
	if !snap.LastProgressAt.Equal(testWallBase) || !snap.LastEffectiveProgressAt.Equal(testWallBase) {
		t.Fatalf("initial telemetry times = (%v,%v), want base", snap.LastProgressAt, snap.LastEffectiveProgressAt)
	}
	if snap.CheckpointExtensions != 0 || snap.Compactions != 0 || snap.TotalCompactions != 0 {
		t.Fatalf("initial counters = %+v", snap)
	}
	if !snap.ReportNewFields {
		t.Fatal("negotiated progress should report new fields")
	}
	p.recordCompaction(time.Hour + 6*time.Minute)
	writeWall := testWallBase.Add(5 * time.Minute)
	p.recordToolUse("Write", "w1", map[string]any{"file_path": "/does/not/exist"}, time.Hour+5*time.Minute, writeWall)
	// An unverified absent target must not change progress timestamps.
	p.recordToolResult("Write", "w1", false, "", time.Hour+5*time.Minute, writeWall)
	snap = p.telemetry(time.Hour + 7*time.Minute)
	if !snap.LastProgressAt.Equal(testWallBase) {
		t.Fatalf("unverified write changed lastProgressAt to %v", snap.LastProgressAt)
	}
	if snap.Compactions != 1 || snap.TotalCompactions != 1 {
		t.Fatalf("after compaction = %+v", snap)
	}
	if got := p.telemetry(time.Hour + 40*time.Minute); got.Compactions != 0 || got.TotalCompactions != 1 {
		t.Fatalf("after window telemetry = %+v", got)
	}

	var telemetry taskUsageTelemetry
	snap.applyTo(&telemetry)
	if telemetry.LastProgressAt == nil || telemetry.LastEffectiveProgressAt == nil || telemetry.CheckpointExtensions == nil || telemetry.ReportProgressCheckpoint != true {
		t.Fatalf("negotiated applyTo = %+v", telemetry)
	}
	if *telemetry.CheckpointExtensions != 0 {
		t.Fatalf("checkpoint_extensions = %d, want 0", *telemetry.CheckpointExtensions)
	}
	var legacy taskUsageTelemetry
	telemetrySnapshot{LastProgressAt: testWallBase}.applyTo(&legacy)
	if legacy.LastProgressAt == nil || legacy.LastEffectiveProgressAt != nil || legacy.CheckpointExtensions != nil || legacy.ReportProgressCheckpoint {
		t.Fatalf("unnegotiated applyTo leaked new fields: %+v", legacy)
	}
}

func TestProgressGuardFileWriteResetsStrikes(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "app.go")
	if err := os.WriteFile(target, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	if res := tickAt(p, 15*time.Minute); res.Strike != 1 {
		t.Fatalf("expected first strike, got %+v", res)
	}
	p.recordToolUse("Read", "r1", map[string]any{"file_path": target}, 16*time.Minute, testWallBase.Add(16*time.Minute))
	if res := tickAt(p, 30*time.Minute); res.Strike != 2 {
		t.Fatalf("read-only tool should not reset strikes: %+v", res)
	}
	p.recordToolUse("Edit", "e1", map[string]any{"file_path": target}, 31*time.Minute, testWallBase.Add(31*time.Minute))
	if err := os.WriteFile(target, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, reason := p.recordToolResult("Edit", "e1", false, "", 31*time.Minute, testWallBase.Add(31*time.Minute))
	if !ok || reason != "progress_recorded" {
		t.Fatalf("Edit not recorded: ok=%v reason=%q", ok, reason)
	}
	if progressStrikes(p) != 0 {
		t.Fatalf("write should reset strikes, got %d", progressStrikes(p))
	}
	if res := tickAt(p, 45*time.Minute); res.Strike != 0 || res.Cancel {
		t.Fatalf("within new grace after write: %+v", res)
	}
	if res := tickAt(p, 46*time.Minute); res.Strike != 1 || res.Reason != progressguard.TriggerNoProgress {
		t.Fatalf("strike after write: %+v, want strike 1", res)
	}
	if res := tickAt(p, 61*time.Minute); res.Cancel {
		t.Fatalf("new hard ceiling at 31+45=76m, should still run at 61m: %+v", res)
	}
}

func TestProgressGuardWriteToolRequiresConfirmedContentChange(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "feature.go")
	if err := os.WriteFile(target, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	at := 10 * time.Minute

	// Success status but unchanged content does not reset progress.
	p.recordToolUse("Write", "unchanged", map[string]any{"file_path": target}, at, testWallBase.Add(at))
	ok, reason := p.recordToolResult("Write", "unchanged", false, "", at, testWallBase.Add(at))
	if ok || reason != "content_unchanged" {
		t.Fatalf("unchanged write = (%v,%q), want false/content_unchanged", ok, reason)
	}
	if !p.telemetry(at).LastProgressAt.Equal(testWallBase) {
		t.Fatal("unchanged write changed lastProgressAt")
	}

	// Error result does not reset progress even when bytes changed on disk.
	p.recordToolUse("Write", "failed", map[string]any{"file_path": target}, at, testWallBase.Add(at))
	if err := os.WriteFile(target, []byte("changed despite error"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, reason = p.recordToolResult("Write", "failed", true, "", at, testWallBase.Add(at))
	if ok || reason != "write_failed" {
		t.Fatalf("failed write = (%v,%q), want false/write_failed", ok, reason)
	}
	if !p.telemetry(at).LastProgressAt.Equal(testWallBase) {
		t.Fatal("failed write changed lastProgressAt")
	}

	// Non-success status string is treated as failure too.
	p.recordToolUse("Edit", "denied", map[string]any{"path": target}, at, testWallBase.Add(at))
	if err := os.WriteFile(target, []byte("changed after denial"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, reason = p.recordToolResult("Edit", "denied", false, "denied", at, testWallBase.Add(at))
	if ok || reason != "write_failed" {
		t.Fatalf("denied edit = (%v,%q), want false/write_failed", ok, reason)
	}

	// Write tool without a recognizable path stays unverified.
	p.recordToolUse("Write", "nopath", map[string]any{"content": "x"}, at, testWallBase.Add(at))
	ok, reason = p.recordToolResult("Write", "nopath", false, "", at, testWallBase.Add(at))
	if ok || reason != "no_target_paths" {
		t.Fatalf("pathless write = (%v,%q), want false/no_target_paths", ok, reason)
	}
}

func TestProgressGuardFailedOrPartialWriteNeverResetsTimersOrStrikes(t *testing.T) {
	workDir := t.TempDir()
	first := filepath.Join(workDir, "first.go")
	second := filepath.Join(workDir, "second.go")
	if err := os.WriteFile(first, []byte("first-before"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(second, []byte("second-before"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	if res := tickAt(p, 15*time.Minute); res.Nudge == nil || res.Strike != 1 {
		t.Fatalf("15m reminder = %+v", res)
	}
	if res := tickAt(p, 30*time.Minute); res.Nudge == nil || res.Strike != 2 {
		t.Fatalf("30m reminder = %+v", res)
	}
	if got := p.remindersSentForTest(); got != 2 {
		t.Fatalf("reminders after 30m = %d, want 2", got)
	}

	cases := []struct {
		name    string
		tool    string
		isError bool
		status  string
		reason  string
		input   func() map[string]any
		mutate  func()
	}{
		{
			name: "is_error with changed file", tool: "Write", isError: true, status: "", reason: "write_failed",
			input:  func() map[string]any { return map[string]any{"file_path": first} },
			mutate: func() { _ = os.WriteFile(first, []byte("changed on failure 1"), 0o644) },
		},
		{
			name: "failed status with changed file", tool: "Edit", isError: false, status: "failed", reason: "write_failed",
			input:  func() map[string]any { return map[string]any{"path": first} },
			mutate: func() { _ = os.WriteFile(first, []byte("changed on failure 2"), 0o644) },
		},
		{
			name: "partial status with changed file", tool: "Write", isError: false, status: "partial", reason: "write_failed",
			input:  func() map[string]any { return map[string]any{"file_path": first} },
			mutate: func() { _ = os.WriteFile(first, []byte("changed on failure 3"), 0o644) },
		},
		{
			name: "unknown status is conservatively unconfirmed", tool: "Write", isError: false, status: "mystery", reason: "write_unconfirmed",
			input:  func() map[string]any { return map[string]any{"file_path": first} },
			mutate: func() { _ = os.WriteFile(first, []byte("changed on unknown status"), 0o644) },
		},
		{
			name: "partial failure across multiple changed files", tool: "MultiEdit", isError: true, status: "", reason: "write_failed",
			input: func() map[string]any {
				return map[string]any{"files": map[string]any{
					first:  map[string]any{"content": "multi"},
					second: map[string]any{"content": "multi"},
				}}
			},
			mutate: func() {
				_ = os.WriteFile(first, []byte("changed by partial multi edit"), 0o644)
				_ = os.WriteFile(second, []byte("changed by partial multi edit"), 0o644)
			},
		},
	}
	for i, tc := range cases {
		callID := fmt.Sprintf("failed-write-%d", i)
		at := time.Duration(31+i) * time.Minute
		p.recordToolUse(tc.tool, callID, tc.input(), at, testWallBase.Add(at))
		tc.mutate()
		ok, reason := p.recordToolResult(tc.tool, callID, tc.isError, tc.status, at, testWallBase.Add(at))
		if ok || reason != tc.reason {
			t.Fatalf("%s = (%v,%q), want false/%s", tc.name, ok, reason, tc.reason)
		}
		if got := progressStrikes(p); got != 2 {
			t.Fatalf("%s reset strikes to %d, want 2", tc.name, got)
		}
		if got := p.remindersSentForTest(); got != 2 {
			t.Fatalf("%s reset reminders to %d, want 2", tc.name, got)
		}
		if got := p.telemetry(at).LastProgressAt; !got.Equal(testWallBase) {
			t.Fatalf("%s changed lastProgressAt to %s, want %s", tc.name, got, testWallBase)
		}
	}
	cancel := tickAt(p, 45*time.Minute)
	if !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling || p.cancelTimeForTest() != 45*time.Minute {
		t.Fatalf("cancel = %+v at %s, want hard_ceiling at 45m", cancel, p.cancelTimeForTest())
	}
}

func TestProgressGuardConfirmedCompletionStatusStillResetsProgress(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "feature.go")
	if err := os.WriteFile(target, []byte("before"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	if res := tickAt(p, 15*time.Minute); res.Strike != 1 {
		t.Fatalf("15m strike = %+v", res)
	}
	for i, status := range []string{"completed", "success", "ok", ""} {
		at := time.Duration(16+i) * time.Minute
		callID := fmt.Sprintf("confirmed-%d", i)
		p.recordToolUse("Write", callID, map[string]any{"file_path": target}, at, testWallBase.Add(at))
		if err := os.WriteFile(target, []byte(fmt.Sprintf("changed-%d", i)), 0o644); err != nil {
			t.Fatal(err)
		}
		ok, reason := p.recordToolResult("Write", callID, false, status, at, testWallBase.Add(at))
		if !ok || reason != "progress_recorded" {
			t.Fatalf("confirmed write status %q = (%v,%q), want true/progress_recorded", status, ok, reason)
		}
		if got := progressStrikes(p); got != 0 {
			t.Fatalf("confirmed write status %q did not clear strikes: %d", status, got)
		}
	}
}

func TestProgressGuardWriteToolPatchInputExtractsPaths(t *testing.T) {
	workDir := t.TempDir()
	target := filepath.Join(workDir, "patched.go")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	patch := "*** Begin Patch\n*** Update File: patched.go\n@@\n-old\n+new\n*** End Patch"
	at := 5 * time.Minute
	p.recordToolUse("apply_patch", "patch-1", map[string]any{"input": patch}, at, testWallBase.Add(at))
	if err := os.WriteFile(target, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, reason := p.recordToolResult("apply_patch", "patch-1", false, "", at, testWallBase.Add(at))
	if !ok || reason != "progress_recorded" {
		t.Fatalf("patch write = (%v,%q), want true/progress_recorded", ok, reason)
	}
	if got := p.telemetry(at).LastProgressAt; !got.Equal(testWallBase.Add(at)) {
		t.Fatalf("lastProgressAt = %v, want %v", got, testWallBase.Add(at))
	}
}

func TestProgressGuardCompactionStormAfterCheckpointCancelsEarly(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	// A checkpoint extension resets strikes but cannot extend the 60m ceiling.
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	if res := tickAt(p, 16*time.Minute); eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("checkpoint at 16m not extended: %v", eventMessages(res))
	}
	// Six compactions within a short window after the extension force a strike
	// and a reminder; with only one extension the third strike cancels at 51m.
	for i := 0; i < compactionStormThreshold; i++ {
		p.recordCompaction(20*time.Minute + time.Duration(i)*time.Second)
	}
	res := tickAt(p, 21*time.Minute)
	if res.Strike != 1 || res.Reason != progressguard.TriggerCompactionStorm || res.Nudge == nil {
		t.Fatalf("storm after checkpoint = %+v", res)
	}
	_, cancel := tickEveryMinute(t, p, 22*time.Minute, 65*time.Minute)
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerNoProgress {
		t.Fatalf("cancel = %+v, want no_progress", cancel)
	}
	if p.cancelTimeForTest() != 51*time.Minute {
		t.Fatalf("cancel time = %s, want 51m", p.cancelTimeForTest())
	}
}

func TestCheckpointValidationTable(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"valid", func(map[string]any) {}, ""},
		{"missing version", func(m map[string]any) { delete(m, "version") }, "missing_version"},
		{"unsupported version", func(m map[string]any) { m["version"] = 2 }, "unsupported_version"},
		{"missing status", func(m map[string]any) { delete(m, "status") }, "missing_status"},
		{"invalid status", func(m map[string]any) { m["status"] = "paused" }, "invalid_status"},
		{"missing summary", func(m map[string]any) { delete(m, "summary") }, "missing_summary"},
		{"short summary", func(m map[string]any) { m["summary"] = "too short" }, "summary_too_short"},
		{"long summary", func(m map[string]any) { m["summary"] = strings.Repeat("a", 2001) }, "summary_too_long"},
		{"missing evidence", func(m map[string]any) { delete(m, "evidence") }, "missing_evidence"},
		{"empty evidence", func(m map[string]any) { m["evidence"] = []string{} }, "missing_evidence"},
		{"short evidence", func(m map[string]any) { m["evidence"] = []string{"short"} }, "evidence_too_short"},
		{"long evidence", func(m map[string]any) { m["evidence"] = []string{strings.Repeat("e", 501)} }, "evidence_too_long"},
		{"missing next step", func(m map[string]any) { delete(m, "next_step") }, "missing_next_step"},
		{"short next step", func(m map[string]any) { m["next_step"] = "short" }, "next_step_too_short"},
		{"long next step", func(m map[string]any) { m["next_step"] = strings.Repeat("n", 1001) }, "next_step_too_long"},
		{"missing blocked reason", func(m map[string]any) { m["status"] = "blocked" }, "missing_blocked_reason"},
		{"blank blocked reason", func(m map[string]any) { m["status"] = "blocked"; m["blocked_reason"] = "   " }, "missing_blocked_reason"},
		{"long blocked reason allowed", func(m map[string]any) { m["status"] = "blocked"; m["blocked_reason"] = strings.Repeat("b", 1001) }, ""},
		{"missing updated at", func(m map[string]any) { delete(m, "updated_at") }, "missing_updated_at"},
		{"invalid updated at", func(m map[string]any) { m["updated_at"] = "yesterday" }, "invalid_updated_at"},
		{"done without next step", func(m map[string]any) { m["status"] = "done"; delete(m, "next_step") }, ""},
		{"done with short next step", func(m map[string]any) { m["status"] = "done"; m["next_step"] = "x" }, ""},
		{"done with long next step", func(m map[string]any) { m["status"] = "done"; m["next_step"] = strings.Repeat("n", 2001) }, ""},
		{"blocked with short next step", func(m map[string]any) {
			m["status"] = "blocked"
			m["next_step"] = "x"
			m["blocked_reason"] = "waiting for credentials"
		}, ""},
		{"blocked valid", func(m map[string]any) {
			m["status"] = "blocked"
			delete(m, "next_step")
			m["blocked_reason"] = "waiting for credentials"
		}, ""},
		{"unknown fields allowed", func(m map[string]any) { m["unknown"] = "ignored" }, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fields := checkpointFields()
			tt.mutate(fields)
			cp, reason, err := parseAndValidateCheckpoint(checkpointJSON(t, fields))
			if reason != tt.want {
				t.Fatalf("reason = %q (err=%v), want %q", reason, err, tt.want)
			}
			if tt.want == "" {
				if err != nil || cp.Version != 1 {
					t.Fatalf("valid checkpoint returned err=%v cp=%+v", err, cp)
				}
			}
		})
	}
}

func TestCheckpointSchemaBoundaries(t *testing.T) {
	t.Run("in_progress next_step length boundaries", func(t *testing.T) {
		cases := []struct {
			length int
			want   string
		}{
			{9, "next_step_too_short"},
			{10, ""},
			{1000, ""},
			{1001, "next_step_too_long"},
		}
		for _, tc := range cases {
			fields := checkpointFields()
			fields["next_step"] = strings.Repeat("n", tc.length)
			if _, reason, _ := parseAndValidateCheckpoint(checkpointJSON(t, fields)); reason != tc.want {
				t.Fatalf("in_progress next_step length %d reason = %q, want %q", tc.length, reason, tc.want)
			}
		}
	})

	t.Run("non in_progress next_step has no length gate", func(t *testing.T) {
		for _, status := range []string{checkpointStatusDone, checkpointStatusBlocked} {
			for _, length := range []int{1, 2000} {
				fields := checkpointFields()
				fields["status"] = status
				fields["next_step"] = strings.Repeat("n", length)
				if status == checkpointStatusBlocked {
					fields["blocked_reason"] = "waiting for credentials"
				}
				if _, reason, err := parseAndValidateCheckpoint(checkpointJSON(t, fields)); reason != "" {
					t.Fatalf("%s next_step length %d rejected: reason=%q err=%v", status, length, reason, err)
				}
			}
		}
	})

	t.Run("blocked_reason only requires non-empty", func(t *testing.T) {
		fields := checkpointFields()
		fields["status"] = checkpointStatusBlocked
		delete(fields, "next_step")
		fields["blocked_reason"] = strings.Repeat("b", 2000)
		if _, reason, err := parseAndValidateCheckpoint(checkpointJSON(t, fields)); reason != "" {
			t.Fatalf("long blocked_reason rejected: reason=%q err=%v", reason, err)
		}
	})

	t.Run("64 KiB total file limit is preserved", func(t *testing.T) {
		fields := checkpointFields()
		fields["pad"] = ""
		base := checkpointJSON(t, fields)
		pad := progressguard.MaxCheckpointBytes - len(base)
		if pad <= 0 {
			t.Fatalf("checkpoint base already %d bytes", len(base))
		}
		fields["pad"] = strings.Repeat("a", pad)
		exact := checkpointJSON(t, fields)
		if len(exact) != progressguard.MaxCheckpointBytes {
			t.Fatalf("fixture size = %d, want %d", len(exact), progressguard.MaxCheckpointBytes)
		}
		if _, reason, err := parseAndValidateCheckpoint(exact); reason != "" {
			t.Fatalf("exactly 64 KiB checkpoint rejected: reason=%q err=%v", reason, err)
		}
		fields["pad"] = strings.Repeat("a", pad+1)
		if _, reason, _ := parseAndValidateCheckpoint(checkpointJSON(t, fields)); reason != "too_large" {
			t.Fatalf("64 KiB + 1 reason = %q, want too_large", reason)
		}
	})
}

func TestCheckpointRawValidationReasons(t *testing.T) {
	if _, reason, _ := parseAndValidateCheckpoint([]byte("{not json")); reason != "invalid_json" {
		t.Fatalf("invalid JSON reason = %q", reason)
	}
	if _, reason, _ := parseAndValidateCheckpoint([]byte{0xff, 0xfe}); reason != "invalid_utf8" {
		t.Fatalf("invalid UTF-8 reason = %q", reason)
	}
	large := bytes.Repeat([]byte("a"), progressguard.MaxCheckpointBytes+1)
	if _, reason, _ := parseAndValidateCheckpoint(large); reason != "too_large" {
		t.Fatalf("too large reason = %q", reason)
	}
}

func TestCheckpointFileSafetyAndNormalization(t *testing.T) {
	workDir := t.TempDir()
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)

	// Symlink is rejected and never accepted.
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, checkpointJSON(t, checkpointFields()), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workDir, progressguard.CheckpointRelPath)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	res := tickAt(p, time.Minute)
	if !hasEvent(res, "checkpoint_rejected") || eventAttr(res, "checkpoint_rejected", "reason") != "symlink" {
		t.Fatalf("symlink rejection = %v", res.Events)
	}
	if p.acceptedCheckpointForTest() != nil {
		t.Fatal("symlink checkpoint was accepted")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	// A directory at the checkpoint path is rejected as non-regular.
	if err := os.Mkdir(link, 0o755); err != nil {
		t.Fatal(err)
	}
	res = tickAt(p, 2*time.Minute)
	if eventAttr(res, "checkpoint_rejected", "reason") != "not_regular_file" {
		t.Fatalf("directory rejection = %v", res.Events)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	// An oversized regular file is rejected before JSON parsing.
	writeCheckpointFile(t, workDir, bytes.Repeat([]byte("x"), progressguard.MaxCheckpointBytes+1))
	res = tickAt(p, 3*time.Minute)
	if eventAttr(res, "checkpoint_rejected", "reason") != "too_large" {
		t.Fatalf("oversized rejection = %v", res.Events)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	// Invalid checkpoint is rejected, keeps timers, and does not overwrite a
	// previously accepted checkpoint.
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	if res := tickAt(p, 4*time.Minute); !hasEvent(res, "checkpoint_accepted") {
		t.Fatalf("valid checkpoint not accepted: %v", res.Events)
	}
	bad := checkpointFields()
	bad["summary"] = "short"
	writeCheckpointFile(t, workDir, checkpointJSON(t, bad))
	res = tickAt(p, 5*time.Minute)
	if eventAttr(res, "checkpoint_rejected", "reason") != "summary_too_short" {
		t.Fatalf("invalid checkpoint rejection = %v", res.Events)
	}
	got := p.acceptedCheckpointForTest()
	if got == nil || got.Summary != "Completed API audit with concrete findings ready" {
		t.Fatalf("accepted checkpoint overwritten by invalid content: %+v", got)
	}

	// Punctuation/whitespace-only rewrite is rejected as duplicate content.
	fields := checkpointFields()
	fields["summary"] = "Completed API audit with concrete findings ready!!!   "
	fields["updated_at"] = "2026-12-24T07:31:00Z"
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	res = tickAt(p, 6*time.Minute)
	if eventAttr(res, "checkpoint_rejected", "reason") != "duplicate_content" {
		t.Fatalf("punctuation duplicate rejection = %v", res.Events)
	}

	// Changed content without new evidence is rejected.
	fields = checkpointFields()
	fields["summary"] = "Completely rewritten conclusion but no new evidence item"
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	res = tickAt(p, 7*time.Minute)
	if eventAttr(res, "checkpoint_rejected", "reason") != "no_new_evidence" {
		t.Fatalf("no-new-evidence rejection = %v", res.Events)
	}

	// New evidence with changed content is accepted.
	fields = checkpointFields()
	fields["summary"] = "Second conclusion after verifying new checkpoint behavior"
	fields["evidence"] = []string{
		"server/internal/daemon/progress_guard.go:42 verified",
		"server/internal/daemon/progress_checkpoint_test.go:1 verified",
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	res = tickAt(p, 8*time.Minute)
	if !hasEvent(res, "checkpoint_accepted") {
		t.Fatalf("new-evidence checkpoint not accepted: %v", res.Events)
	}
}

func TestProgressGuardOrdinaryWriteToCheckpointDoesNotResetTimers(t *testing.T) {
	workDir := t.TempDir()
	p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
	// Advance to 30m so two strikes are recorded.
	if res := tickAt(p, 15*time.Minute); res.Strike != 1 {
		t.Fatalf("strike at 15m = %+v", res)
	}
	if res := tickAt(p, 30*time.Minute); res.Strike != 2 {
		t.Fatalf("strike at 30m = %+v", res)
	}
	checkpointPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
	at := 40 * time.Minute
	p.recordToolUse("Write", "cp-write", map[string]any{"file_path": checkpointPath}, at, testWallBase.Add(at))
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	ok, reason := p.recordToolResult("Write", "cp-write", false, "", at, testWallBase.Add(at))
	if ok || reason != "checkpoint_write_ignored" {
		t.Fatalf("checkpoint ordinary write = (%v,%q), want false/checkpoint_write_ignored", ok, reason)
	}
	if progressStrikes(p) != 2 {
		t.Fatalf("checkpoint Write reset strikes to %d, want 2", progressStrikes(p))
	}
	// The checkpoint is still validated on the next tick, but K=0 means no
	// extension; cancellation still happens at 45m.
	res := tickAt(p, 40*time.Minute)
	if !hasEvent(res, "checkpoint_accepted") {
		t.Fatalf("checkpoint not accepted on tick: %v", res.Events)
	}
	if eventAttr(res, "checkpoint_accepted", "extension_granted") != false {
		t.Fatal("K=0 checkpoint Write granted extension")
	}
	cancel := tickAt(p, 45*time.Minute)
	if !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel at 45m = %+v", cancel)
	}
}

func TestProgressGuardBashWrittenCheckpointDetectedByStat(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	at := 10 * time.Minute
	p.recordToolUse("Bash", "bash-cp", map[string]any{"command": "cat > .multica-progress.json < cp.json"}, at, testWallBase.Add(at))
	if _, reason := p.recordToolResult("Bash", "bash-cp", false, "", at, testWallBase.Add(at)); reason != "" {
		t.Fatalf("Bash tool result reason = %q, want empty", reason)
	}
	if progressStrikes(p) != 0 || p.telemetry(at).CheckpointExtensions != 0 {
		t.Fatal("Bash tool itself must not reset progress")
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	res := tickAt(p, 16*time.Minute)
	if !hasEvent(res, "checkpoint_accepted") || eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("Bash-written checkpoint not accepted: %v", res.Events)
	}
}

func TestProgressGuardReminderTextContract(t *testing.T) {
	k0 := progressguard.DefaultPolicy(15 * time.Minute)
	workDir := t.TempDir()
	p := newTestProgress(t, k0, workDir)
	res := tickAt(p, 15*time.Minute)
	if res.Nudge == nil {
		t.Fatal("missing strike-1 nudge")
	}
	text := res.Nudge.Text
	absPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
	for _, want := range []string{
		"[PROGRESS CHECK 1/2]",
		"No effective progress has been recorded for 15m0s.",
		"Current checkpoint status: none.",
		"stop exploring now and report the conclusion, evidence, and next step",
		"within the next 5 minutes",
		absPath,
		`"version": 1`,
		`"evidence":`,
		"Checkpoint extensions are disabled (K=0)",
		"does not extend the deadline",
		"Earliest cancellation: 2026-12-24T07:45:00Z; latest cancellation: 2026-12-24T07:45:00Z",
		"Do not continue repeated read-only search or compaction loops",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("K=0 strike-1 reminder missing %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "can grant one limited extension") || strings.Contains(text, "still available") {
		t.Fatalf("K=0 reminder must not promise an extension:\n%s", text)
	}

	k1 := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p1 := newTestProgress(t, k1, workDir)
	first := tickAt(p1, 15*time.Minute)
	if first.Nudge == nil || !strings.HasPrefix(first.Nudge.Text, "[PROGRESS CHECK 1/3]") || !strings.Contains(first.Nudge.Text, "remaining quota: 1") {
		t.Fatalf("K=1 strike-1 reminder should be numbered against the segment cap and mention remaining quota:\n%+v", first.Nudge)
	}
	second := tickAt(p1, 30*time.Minute)
	if second.Nudge == nil || !strings.HasPrefix(second.Nudge.Text, "[PROGRESS CHECK 2/3 — FINAL WARNING]") {
		t.Fatalf("K=1 strike-2 reminder = %+v", second.Nudge)
	}
	for _, want := range []string{
		"Only the final grace period (15m0s)",
		"remaining time to the hard ceiling",
		"remaining quota: 1",
		"Earliest cancellation: 2026-12-24T07:45:00Z; latest cancellation: 2026-12-24T08:00:00Z",
	} {
		if !strings.Contains(second.Nudge.Text, want) {
			t.Errorf("K=1 strike-2 reminder missing %q:\n%s", want, second.Nudge.Text)
		}
	}

	// Quota exhausted: always use a fresh tracker so the text reflects used=1.
	pUsed := newTestProgress(t, k1, workDir)
	if err := os.WriteFile(absPath, checkpointJSON(t, checkpointFields()), 0o644); err != nil {
		t.Fatal(err)
	}
	checkpointMtime = checkpointMtime.Add(time.Second)
	if err := os.Chtimes(absPath, checkpointMtime, checkpointMtime); err != nil {
		t.Fatal(err)
	}
	if r := tickAt(pUsed, 5*time.Minute); eventAttr(r, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("failed to consume extension: %v", r.Events)
	}
	used := tickAt(pUsed, 20*time.Minute)
	if used.Nudge == nil || strings.Contains(used.Nudge.Text, "remaining quota") || !strings.Contains(used.Nudge.Text, "No checkpoint extension quota remains; no further extension will be granted.") {
		t.Fatalf("quota-exhausted reminder text wrong:\n%+v", used.Nudge)
	}
}

func TestProgressGuardHandoffWhitelistAndTruncation(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	fields := checkpointFields()
	fields["summary"] = strings.Repeat("summary ", 40)
	fields["evidence"] = []string{
		strings.Repeat("e", 500),
		strings.Repeat("f", 500),
		strings.Repeat("g", 500),
		strings.Repeat("h", 500),
		strings.Repeat("i", 500),
		strings.Repeat("j", 500),
		strings.Repeat("k", 500),
	}
	fields["next_step"] = "Produce the next concrete artifact and final report"
	fields["secret_field"] = "do not leak this raw field"
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	if res := tickAt(p, 5*time.Minute); !hasEvent(res, "checkpoint_accepted") {
		t.Fatalf("large checkpoint rejected: %v", res.Events)
	}
	_, cancel := tickEveryMinute(t, p, 6*time.Minute, 55*time.Minute)
	if cancel == nil || !cancel.Cancel {
		t.Fatal("expected cancellation")
	}
	handoff := p.handoffText()
	if len(handoff) > progressguard.MaxHandoffBytes {
		t.Fatalf("handoff length = %d > %d", len(handoff), progressguard.MaxHandoffBytes)
	}
	if !strings.HasPrefix(handoff, "no progress guard: trigger=") {
		t.Fatalf("handoff must start with reason header:\n%s", handoff)
	}
	if !strings.Contains(handoff, "Accepted checkpoint (latest, whitelisted fields only):") {
		t.Fatalf("handoff missing accepted checkpoint heading:\n%s", handoff)
	}
	if strings.Contains(handoff, "secret_field") || strings.Contains(handoff, "do not leak") {
		t.Fatalf("handoff leaked unknown field:\n%s", handoff)
	}
	if !strings.Contains(handoff, "[checkpoint summary truncated for length; remaining fields omitted]") {
		t.Fatalf("handoff missing truncation marker:\n%s", handoff)
	}
	if !strings.HasSuffix(handoff, progressguard.ResumeHint) {
		t.Fatalf("handoff missing resume hint:\n%s", handoff)
	}
}

func TestProgressGuardHandoffWithoutCheckpointUsesRejectedReason(t *testing.T) {
	workDir := t.TempDir()
	k1 := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, k1, workDir)
	p.recordToolUse("Bash", "b1", map[string]any{"command": "rg foo"}, 1*time.Minute, testWallBase.Add(1*time.Minute))
	bad := checkpointFields()
	delete(bad, "summary")
	writeCheckpointFile(t, workDir, checkpointJSON(t, bad))
	if res := tickAt(p, 5*time.Minute); eventAttr(res, "checkpoint_rejected", "reason") != "missing_summary" {
		t.Fatalf("missing_summary rejection = %v", res.Events)
	}
	// Fill the remaining tool ring with >8 calls to verify bounded recent tools.
	for i := 0; i < 12; i++ {
		name := "Read"
		if i%2 == 0 {
			name = "Grep"
		}
		p.recordToolUse(name, "call", map[string]any{"pattern": "x"}, 6*time.Minute, testWallBase.Add(6*time.Minute))
	}
	_, cancel := tickEveryMinute(t, p, 6*time.Minute, 55*time.Minute)
	if cancel == nil || !cancel.Cancel {
		t.Fatal("expected cancellation at 45m with K=1 and no extension")
	}
	if p.cancelTimeForTest() != 45*time.Minute {
		t.Fatalf("cancel time = %s, want 45m", p.cancelTimeForTest())
	}
	handoff := p.handoffText()
	for _, want := range []string{
		"no valid checkpoint recorded",
		"checkpoint_status: invalid (missing_summary)",
		"tool_call_count: 13",
		"last_checkpoint_rejection_reason: missing_summary",
		"recent_tools: Grep, Read, Grep, Read, Grep, Read, Grep, Read",
	} {
		if !strings.Contains(handoff, want) {
			t.Errorf("handoff missing %q:\n%s", want, handoff)
		}
	}
	if strings.Contains(handoff, "Accepted checkpoint") || strings.Contains(handoff, "rg foo") {
		t.Fatalf("handoff leaked rejected content or accepted section:\n%s", handoff)
	}
}

func TestProgressGuardCheckpointAcceptanceLogsAndTimer(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	p := newTestProgress(t, policy, workDir)
	if res := tickAt(p, 15*time.Minute); res.Strike != 1 || res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 1/3]") {
		t.Fatalf("strike at 15m = %+v", res)
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	res := tickAt(p, 16*time.Minute)
	if !hasEvent(res, "checkpoint_accepted") {
		t.Fatalf("events = %v", res.Events)
	}
	if got := eventAttr(res, "checkpoint_accepted", "extensions_used"); got != 1 {
		t.Fatalf("extensions_used = %v, want 1", got)
	}
	if got := eventAttr(res, "checkpoint_accepted", "max_checkpoint_extensions"); got != 1 {
		t.Fatalf("max_checkpoint_extensions = %v, want 1", got)
	}
	if got := eventAttr(res, "checkpoint_accepted", "checkpoint_status"); got != "in_progress" {
		t.Fatalf("checkpoint_status = %v, want in_progress", got)
	}
	if progressStrikes(p) != 0 {
		t.Fatalf("strikes after extension = %d, want 0", progressStrikes(p))
	}
	// Reminder cap per segment is S+K-1 = 3; the 15m reminder still counts,
	// so post-extension reminders continue as 2/3 and 3/3 FINAL WARNING.
	if res := tickAt(p, 31*time.Minute); res.Strike != 1 || res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 2/3]") {
		t.Fatalf("post-extension strike 1 = %+v", res)
	}
	if res := tickAt(p, 46*time.Minute); res.Strike != 2 || res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 3/3 — FINAL WARNING]") {
		t.Fatalf("post-extension strike 2 = %+v", res)
	}
	if got := p.remindersSentForTest(); got != 3 {
		t.Fatalf("reminders sent = %d, want cap 3", got)
	}
	if res := tickAt(p, 60*time.Minute); !res.Cancel || res.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel at 60m = %+v", res)
	}
}

func TestProgressGuardReminderCapNoSpam(t *testing.T) {
	workDir := t.TempDir()
	policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 2}
	p := newTestProgress(t, policy, workDir)
	// Timeline: 15m reminder, checkpoint at 16m (extension 1), reminders at 31m
	// and 46m, checkpoint at 47m (extension 2), reminder at 62m, then the hard
	// ceiling cancels at 75m. Reminders are capped at S+K-1 = 4 per segment and
	// the fifth expiry never produces a fifth reminder.
	if res := tickAt(p, 15*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 1/4]") {
		t.Fatalf("reminder at 15m missing or misnumbered: %+v", res.Nudge)
	}
	writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
	if res := tickAt(p, 16*time.Minute); eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("first extension failed: %v", res.Events)
	}
	if res := tickAt(p, 31*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 2/4]") {
		t.Fatalf("reminder at 31m missing or misnumbered: %+v", res.Nudge)
	}
	if res := tickAt(p, 46*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 3/4 — FINAL WARNING]") {
		t.Fatalf("reminder at 46m missing or misnumbered: %+v", res.Nudge)
	}
	fields := checkpointFields()
	fields["summary"] = "Second checkpoint consumes remaining extension quota"
	fields["evidence"] = []string{"server/internal/daemon/progress_guard.go:528 verified"}
	writeCheckpointFile(t, workDir, checkpointJSON(t, fields))
	if res := tickAt(p, 47*time.Minute); eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
		t.Fatalf("second extension failed: %v", res.Events)
	}
	nudges, cancel := tickEveryMinute(t, p, 48*time.Minute, 80*time.Minute)
	if cancel == nil || !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
		t.Fatalf("cancel at 75m = %+v", cancel)
	}
	if p.cancelTimeForTest() != 75*time.Minute {
		t.Fatalf("cancel time = %s, want 75m", p.cancelTimeForTest())
	}
	if len(nudges) != 1 {
		t.Fatalf("nudges after 47m = %d, want 1 (at 62m)", len(nudges))
	}
	if !strings.HasPrefix(nudges[0].Text, "[PROGRESS CHECK 4/4 — FINAL WARNING]") {
		t.Fatalf("reminder at 62m misnumbered: %+v", nudges[0])
	}
	if p.remindersSentForTest() != policy.MaxReminders() {
		t.Fatalf("reminders sent = %d, max = %d", p.remindersSentForTest(), policy.MaxReminders())
	}
}

func TestProgressGuardReminderNumberingMatchesPolicyAndSegment(t *testing.T) {
	t.Run("K=0 no checkpoint", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		first := tickAt(p, 15*time.Minute)
		if first.Nudge == nil || !strings.HasPrefix(first.Nudge.Text, "[PROGRESS CHECK 1/2]") || strings.Contains(first.Nudge.Text, "FINAL WARNING") {
			t.Fatalf("15m reminder = %+v", first.Nudge)
		}
		second := tickAt(p, 30*time.Minute)
		if second.Nudge == nil || !strings.HasPrefix(second.Nudge.Text, "[PROGRESS CHECK 2/2 — FINAL WARNING]") {
			t.Fatalf("30m reminder = %+v", second.Nudge)
		}
		cancel := tickAt(p, 45*time.Minute)
		if !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling || p.cancelTimeForTest() != 45*time.Minute {
			t.Fatalf("K=0 cancel = %+v at %s", cancel, p.cancelTimeForTest())
		}
	})

	t.Run("K=2 no checkpoint keeps strike-2 final warning and 45m cancel", func(t *testing.T) {
		workDir := t.TempDir()
		policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 2}
		p := newTestProgress(t, policy, workDir)
		first := tickAt(p, 15*time.Minute)
		if first.Nudge == nil || !strings.HasPrefix(first.Nudge.Text, "[PROGRESS CHECK 1/4]") {
			t.Fatalf("15m reminder = %+v", first.Nudge)
		}
		second := tickAt(p, 30*time.Minute)
		if second.Nudge == nil || !strings.HasPrefix(second.Nudge.Text, "[PROGRESS CHECK 2/4 — FINAL WARNING]") {
			t.Fatalf("30m reminder = %+v", second.Nudge)
		}
		cancel := tickAt(p, 45*time.Minute)
		if !cancel.Cancel || cancel.Trigger != progressguard.TriggerNoProgress || p.cancelTimeForTest() != 45*time.Minute {
			t.Fatalf("K=2 no-checkpoint cancel = %+v at %s", cancel, p.cancelTimeForTest())
		}
	})

	t.Run("K=1 extension continues segment numbering without changing cancel time", func(t *testing.T) {
		workDir := t.TempDir()
		policy := progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
		p := newTestProgress(t, policy, workDir)
		if res := tickAt(p, 15*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 1/3]") {
			t.Fatalf("15m reminder = %+v", res.Nudge)
		}
		writeCheckpointFile(t, workDir, checkpointJSON(t, checkpointFields()))
		if res := tickAt(p, 16*time.Minute); eventAttr(res, "checkpoint_accepted", "extension_granted") != true {
			t.Fatalf("extension not granted: %v", res.Events)
		}
		if res := tickAt(p, 31*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 2/3]") {
			t.Fatalf("31m reminder = %+v", res.Nudge)
		}
		if res := tickAt(p, 46*time.Minute); res.Nudge == nil || !strings.HasPrefix(res.Nudge.Text, "[PROGRESS CHECK 3/3 — FINAL WARNING]") {
			t.Fatalf("46m reminder = %+v", res.Nudge)
		}
		cancel := tickAt(p, 60*time.Minute)
		if !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling || p.cancelTimeForTest() != 60*time.Minute {
			t.Fatalf("K=1 cancel = %+v at %s", cancel, p.cancelTimeForTest())
		}
	})
}

func TestProgressGuardCheckpointAliasWriteDoesNotResetTimers(t *testing.T) {
	t.Run("relative dangling symlink alias reproduces K=0 protection", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		first := tickAt(p, 15*time.Minute)
		if first.Nudge == nil || !strings.HasPrefix(first.Nudge.Text, "[PROGRESS CHECK 1/2]") {
			t.Fatalf("15m reminder = %+v", first.Nudge)
		}
		alias := filepath.Join(workDir, "notes.txt")
		if err := os.Symlink(progressguard.CheckpointRelPath, alias); err != nil {
			t.Fatalf("create dangling symlink alias: %v", err)
		}
		at := 20 * time.Minute
		p.recordToolUse("Write", "alias-write", map[string]any{"file_path": "notes.txt"}, at, testWallBase.Add(at))
		if err := os.WriteFile(alias, []byte("{not a valid checkpoint"), 0o644); err != nil {
			t.Fatalf("write through alias: %v", err)
		}
		ok, reason := p.recordToolResult("Write", "alias-write", false, "", at, testWallBase.Add(at))
		if ok || reason != "checkpoint_write_ignored" {
			t.Fatalf("alias write = (%v,%q), want false/checkpoint_write_ignored", ok, reason)
		}
		if progressStrikes(p) != 1 {
			t.Fatalf("alias write reset strikes to %d, want 1", progressStrikes(p))
		}
		if p.acceptedCheckpointForTest() != nil {
			t.Fatal("invalid checkpoint content written through alias was accepted")
		}
		second := tickAt(p, 30*time.Minute)
		if second.Nudge == nil || !strings.HasPrefix(second.Nudge.Text, "[PROGRESS CHECK 2/2 — FINAL WARNING]") {
			t.Fatalf("30m reminder = %+v", second.Nudge)
		}
		cancel := tickAt(p, 45*time.Minute)
		if !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling || p.cancelTimeForTest() != 45*time.Minute {
			t.Fatalf("cancel = %+v at %s, want hard_ceiling at 45m", cancel, p.cancelTimeForTest())
		}
	})

	t.Run("absolute alias path and symlinked parent directory", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		if res := tickAt(p, 15*time.Minute); res.Nudge == nil {
			t.Fatal("missing 15m reminder")
		}
		absAlias := filepath.Join(workDir, "abs-notes.txt")
		checkpointPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
		if err := os.Symlink(checkpointPath, absAlias); err != nil {
			t.Fatalf("create absolute symlink alias: %v", err)
		}
		dirAlias := filepath.Join(workDir, "aliasdir")
		if err := os.Symlink(".", dirAlias); err != nil {
			t.Fatalf("create parent symlink alias: %v", err)
		}
		for i, target := range []string{absAlias, filepath.Join(dirAlias, progressguard.CheckpointRelPath)} {
			callID := "alias-" + string(rune('a'+i))
			at := time.Duration(20+i) * time.Minute
			p.recordToolUse("Write", callID, map[string]any{"file_path": target}, at, testWallBase.Add(at))
			if err := os.WriteFile(target, []byte("{invalid"), 0o644); err != nil {
				t.Fatalf("write %s: %v", target, err)
			}
			if ok, reason := p.recordToolResult("Write", callID, false, "", at, testWallBase.Add(at)); ok || reason != "checkpoint_write_ignored" {
				t.Fatalf("alias write %s = (%v,%q), want false/checkpoint_write_ignored", target, ok, reason)
			}
			if progressStrikes(p) != 1 {
				t.Fatalf("alias write %s reset strikes to %d, want 1", target, progressStrikes(p))
			}
		}
		if cancel := tickAt(p, 45*time.Minute); !cancel.Cancel || cancel.Trigger != progressguard.TriggerHardCeiling {
			t.Fatalf("cancel at 45m = %+v", cancel)
		}
	})

	t.Run("hard link alias is ignored", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		if res := tickAt(p, 15*time.Minute); res.Nudge == nil {
			t.Fatal("missing 15m reminder")
		}
		checkpointPath := filepath.Join(workDir, progressguard.CheckpointRelPath)
		if err := os.WriteFile(checkpointPath, []byte("{invalid"), 0o644); err != nil {
			t.Fatal(err)
		}
		hardLink := filepath.Join(workDir, "hard-notes.txt")
		if err := os.Link(checkpointPath, hardLink); err != nil {
			t.Fatalf("create hard link alias: %v", err)
		}
		at := 20 * time.Minute
		p.recordToolUse("Write", "hard-write", map[string]any{"file_path": hardLink}, at, testWallBase.Add(at))
		if err := os.WriteFile(hardLink, []byte("changed through hard link"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, reason := p.recordToolResult("Write", "hard-write", false, "", at, testWallBase.Add(at)); ok || reason != "checkpoint_write_ignored" {
			t.Fatalf("hard link write = (%v,%q), want false/checkpoint_write_ignored", ok, reason)
		}
		if progressStrikes(p) != 1 {
			t.Fatalf("hard link write reset strikes to %d, want 1", progressStrikes(p))
		}
	})

	t.Run("symlink swapped after tool use is ignored at result time", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		if res := tickAt(p, 15*time.Minute); res.Nudge == nil {
			t.Fatal("missing 15m reminder")
		}
		at := 20 * time.Minute
		target := filepath.Join(workDir, "late.txt")
		p.recordToolUse("Write", "late-write", map[string]any{"file_path": target}, at, testWallBase.Add(at))
		if err := os.Symlink(progressguard.CheckpointRelPath, target); err != nil {
			t.Fatalf("create late symlink alias: %v", err)
		}
		if err := os.WriteFile(target, []byte("{invalid"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, reason := p.recordToolResult("Write", "late-write", false, "", at, testWallBase.Add(at)); ok || reason != "checkpoint_write_ignored" {
			t.Fatalf("late alias write = (%v,%q), want false/checkpoint_write_ignored", ok, reason)
		}
		if progressStrikes(p) != 1 {
			t.Fatalf("late alias write reset strikes to %d, want 1", progressStrikes(p))
		}
	})

	t.Run("normal non-checkpoint writes still reset progress", func(t *testing.T) {
		workDir := t.TempDir()
		p := newTestProgress(t, progressguard.DefaultPolicy(15*time.Minute), workDir)
		if res := tickAt(p, 15*time.Minute); res.Nudge == nil {
			t.Fatal("missing 15m reminder")
		}
		if err := os.Symlink(progressguard.CheckpointRelPath, filepath.Join(workDir, "notes.txt")); err != nil {
			t.Fatalf("create alias: %v", err)
		}
		realPath := filepath.Join(workDir, "main.go")
		if err := os.WriteFile(realPath, []byte("initial"), 0o644); err != nil {
			t.Fatal(err)
		}
		at := 20 * time.Minute
		p.recordToolUse("MultiEdit", "mixed-write", map[string]any{"files": map[string]any{
			"notes.txt": map[string]any{"content": "{invalid"},
			"main.go":   map[string]any{"content": "updated"},
		}}, at, testWallBase.Add(at))
		if err := os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("{invalid"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(realPath, []byte("updated"), 0o644); err != nil {
			t.Fatal(err)
		}
		ok, reason := p.recordToolResult("MultiEdit", "mixed-write", false, "", at, testWallBase.Add(at))
		if !ok || reason != "progress_recorded" {
			t.Fatalf("mixed write = (%v,%q), want true/progress_recorded", ok, reason)
		}
		if progressStrikes(p) != 0 {
			t.Fatalf("normal write alongside alias did not reset strikes: %d", progressStrikes(p))
		}
		// A subsequent ordinary write keeps the run alive past the original 45m
		// hard ceiling because the first confirmed write started a fresh segment.
		more := filepath.Join(workDir, "more.go")
		if err := os.WriteFile(more, []byte("one"), 0o644); err != nil {
			t.Fatal(err)
		}
		at = 25 * time.Minute
		p.recordToolUse("Write", "normal-write", map[string]any{"file_path": more}, at, testWallBase.Add(at))
		if err := os.WriteFile(more, []byte("two"), 0o644); err != nil {
			t.Fatal(err)
		}
		if ok, reason := p.recordToolResult("Write", "normal-write", false, "", at, testWallBase.Add(at)); !ok || reason != "progress_recorded" {
			t.Fatalf("normal write = (%v,%q), want true/progress_recorded", ok, reason)
		}
		if _, cancel := tickEveryMinute(t, p, 26*time.Minute, 50*time.Minute); cancel != nil {
			t.Fatalf("normal writes should not cancel at 45m: %+v", cancel)
		}
	})
}

func TestRunProgressGuardNudgesOnceThenCancels(t *testing.T) {
	const grace = time.Hour
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)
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
		d.runProgressGuardWithClocks(guardCtx, grace, p, nudge, cancel, &fired, slog.New(slog.NewTextHandler(io.Discard, nil)), func() time.Duration {
			return time.Duration(clock.Load())
		}, func() time.Time {
			return testWallBase.Add(time.Duration(clock.Load()))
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
		if !strings.HasPrefix(text, "[PROGRESS CHECK 1/2]") {
			t.Fatalf("first nudge prefix wrong: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first strike did not send nudge")
	}

	clock.Store(int64(2 * grace))
	waitFor(func() bool { return progressStrikes(p) == 2 }, "guard did not issue second strike")
	select {
	case text := <-nudges:
		if !strings.HasPrefix(text, "[PROGRESS CHECK 2/2 — FINAL WARNING]") {
			t.Fatalf("second nudge prefix wrong: %q", text)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("second strike did not send nudge")
	}
	if fired.Load() {
		t.Fatal("guard fired before reaching hard ceiling")
	}

	clock.Store(int64(3 * grace))
	waitFor(func() bool { return fired.Load() }, "guard did not fire at hard ceiling")
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit after cancel")
	}
	if len(nudges) != 0 {
		t.Fatalf("guard sent %d extra nudges, want none after strike 2", len(nudges))
	}
}

func waitForLog(t *testing.T, logs *lockedBuffer, want string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(logs.String(), want) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("log did not contain %q; logs:\n%s", want, logs.String())
}

func TestRunProgressGuardSkipsWithoutSupplement(t *testing.T) {
	const grace = time.Hour
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)
	var clock atomic.Int64
	clock.Store(int64(grace))
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	guardCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	var d Daemon
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runProgressGuardWithClocks(guardCtx, grace, p, nil, cancel, &fired, logger, func() time.Duration {
			return time.Duration(clock.Load())
		}, func() time.Time {
			return testWallBase.Add(time.Duration(clock.Load()))
		}, time.Millisecond)
	}()
	waitForLog(t, logs, "reason=task_supplement_unavailable", 3*time.Second)
	if fired.Load() {
		t.Fatal("guard fired on skipped nudge")
	}
	clock.Store(int64(3 * grace))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !fired.Load() {
		time.Sleep(time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("guard did not cancel at hard ceiling without supplement")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit")
	}
}

func TestRunProgressGuardNudgeErrorLogsAndContinues(t *testing.T) {
	const grace = time.Hour
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)
	var clock atomic.Int64
	clock.Store(int64(grace))
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	guardCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	called := make(chan struct{}, 2)
	nudge := func(_ context.Context, _ string) error {
		select {
		case called <- struct{}{}:
		default:
		}
		return errProgressSupplementNotReady
	}
	var d Daemon
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runProgressGuardWithClocks(guardCtx, grace, p, nudge, cancel, &fired, logger, func() time.Duration {
			return time.Duration(clock.Load())
		}, func() time.Time {
			return testWallBase.Add(time.Duration(clock.Load()))
		}, time.Millisecond)
	}()
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("nudge was not invoked")
	}
	waitForLog(t, logs, "progress guard nudge failed", 3*time.Second)
	clock.Store(int64(3 * grace))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !fired.Load() {
		time.Sleep(time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("guard did not continue to cancellation after nudge failure")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit")
	}
}

func TestRunProgressGuardSerializesInFlightNudge(t *testing.T) {
	const grace = time.Hour
	p := newRunProgress(grace, 0, testWallBase)
	p.configure(progressguard.DefaultPolicy(grace), "", false)
	var clock atomic.Int64
	clock.Store(int64(grace))
	logs := &lockedBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))
	guardCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var fired atomic.Bool
	started := make(chan struct{})
	release := make(chan struct{})
	nudge := func(_ context.Context, _ string) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return nil
	}
	var d Daemon
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.runProgressGuardWithClocks(guardCtx, grace, p, nudge, cancel, &fired, logger, func() time.Duration {
			return time.Duration(clock.Load())
		}, func() time.Time {
			return testWallBase.Add(time.Duration(clock.Load()))
		}, time.Millisecond)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("first nudge did not start")
	}
	clock.Store(int64(2 * grace))
	waitForLog(t, logs, "reason=previous_nudge_in_flight", 3*time.Second)
	close(release)
	clock.Store(int64(3 * grace))
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && !fired.Load() {
		time.Sleep(time.Millisecond)
	}
	if !fired.Load() {
		t.Fatal("guard did not cancel after in-flight nudge completed")
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("guard did not exit")
	}
}

func TestProgressGuardPolicyConfigureValidation(t *testing.T) {
	p := newRunProgress(15*time.Minute, 0, testWallBase)
	p.configure(progressguard.Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 9}, "", true)
	if p.policy.MaxCheckpointExtensions != 0 || p.telemetry(0).ReportNewFields {
		t.Fatalf("invalid policy was not rejected: %+v report=%v", p.policy, p.telemetry(0).ReportNewFields)
	}
	p.configure(progressguard.Policy{Grace: 30 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 2}, "", true)
	if p.policy.Grace != 15*time.Minute {
		t.Fatalf("configure after armed changed policy to %+v", p.policy)
	}
}

func progressStrikes(p *runProgress) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.strikes
}

func (p *runProgress) cancelTimeForTest() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.canceledAtAwake
}

func (p *runProgress) acceptedCheckpointForTest() *acceptedCheckpoint {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.accepted == nil {
		return nil
	}
	cp := *p.accepted
	cp.Evidence = append([]string(nil), p.accepted.Evidence...)
	return &cp
}

func (p *runProgress) remindersSentForTest() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.remindersSent
}
