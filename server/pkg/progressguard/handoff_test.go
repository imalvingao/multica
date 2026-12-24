package progressguard

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestBuildServerBackstopHandoffWithoutCheckpoint(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	start := now.Add(-45 * time.Minute)
	ext := 0
	input := BackstopInput{
		LastProgressAt:          &start,
		LastEffectiveProgressAt: &start,
		CheckpointExtensions:    &ext,
	}
	policy := Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 0}
	decision := EvaluateBackstop(policy, input, now)
	if !decision.Cancel || decision.Trigger != TriggerHardCeiling {
		t.Fatalf("decision = %+v, want hard_ceiling cancel", decision)
	}

	handoff := BuildServerBackstopHandoff(policy, decision, input)
	if len(handoff) > MaxHandoffBytes {
		t.Fatalf("handoff length = %d, want <= %d", len(handoff), MaxHandoffBytes)
	}
	for _, want := range []string{
		"no progress guard: trigger=hard_ceiling",
		NoCheckpointHandoffLine,
		"checkpoint_status: none",
		ServerBackstopPendingMarker,
		"recent_tools: unavailable",
		"tool_call_count: unknown",
		"last_effective_progress_at: " + start.Format(time.RFC3339),
	} {
		if !strings.Contains(handoff, want) {
			t.Errorf("handoff missing %q:\n%s", want, handoff)
		}
	}
	if !strings.HasSuffix(handoff, "\n\n"+ResumeHint) {
		t.Fatalf("handoff missing resume hint:\n%s", handoff)
	}
}

func TestBuildServerBackstopHandoffWithCheckpoint(t *testing.T) {
	now := time.Date(2026, 12, 24, 8, 0, 0, 0, time.UTC)
	start := now.Add(-50 * time.Minute)
	effective := now.Add(-45 * time.Minute)
	checkpoint := now.Add(-30 * time.Minute)
	ext := 1
	input := BackstopInput{
		LastProgressAt:          &start,
		LastEffectiveProgressAt: &effective,
		LastCheckpointAt:        &checkpoint,
		CheckpointExtensions:    &ext,
	}
	policy := Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 1}
	decision := EvaluateBackstop(policy, input, now)
	if !decision.Cancel || decision.Trigger != TriggerNoProgress {
		t.Fatalf("decision = %+v, want no_progress cancel", decision)
	}

	handoff := BuildServerBackstopHandoff(policy, decision, input)
	if strings.Contains(handoff, NoCheckpointHandoffLine) || strings.Contains(handoff, "checkpoint_status: none") {
		t.Fatalf("checkpoint handoff must not claim no checkpoint:\n%s", handoff)
	}
	for _, want := range []string{
		"no progress guard: trigger=no_progress",
		"checkpoint_status: accepted",
		"last_checkpoint_at: " + checkpoint.Format(time.RFC3339),
		"summary: unavailable (" + ServerBackstopPendingMarker + ")",
	} {
		if !strings.Contains(handoff, want) {
			t.Errorf("handoff missing %q:\n%s", want, handoff)
		}
	}
	if !strings.HasSuffix(handoff, "\n\n"+ResumeHint) {
		t.Fatalf("handoff missing resume hint:\n%s", handoff)
	}
}

func TestBoundHandoffPreservesUTF8AndResumeHint(t *testing.T) {
	prefix := "no progress guard: trigger=no_progress " + strings.Repeat("é", 3000)
	handoff := prefix + "\n\n" + ResumeHint
	got := BoundHandoff(handoff)
	if len(got) > MaxHandoffBytes {
		t.Fatalf("bounded length = %d, want <= %d", len(got), MaxHandoffBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("bounded handoff is not valid UTF-8")
	}
	if !strings.HasPrefix(got, "no progress guard: trigger=no_progress ") {
		t.Fatalf("bounded handoff lost prefix: %q", got[:40])
	}
	if !strings.HasSuffix(got, "\n\n"+ResumeHint) {
		t.Fatalf("bounded handoff lost resume hint")
	}
	if short := "no progress guard: short\n\n" + ResumeHint; BoundHandoff(short) != short {
		t.Fatalf("short handoff changed")
	}
}
