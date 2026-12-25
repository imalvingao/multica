package progressguard

import (
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestServerBackstopHandoffCarriesUnavailableSnapshotReference(t *testing.T) {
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
	handoff := BuildServerBackstopHandoff(policy, decision, input)
	if len(handoff) > MaxHandoffBytes {
		t.Fatalf("handoff length = %d > %d", len(handoff), MaxHandoffBytes)
	}
	if !strings.Contains(handoff, protocol.StopSnapshotReferencePrefix+" unavailable") {
		t.Fatalf("server backstop handoff missing unavailable snapshot line:\n%s", handoff)
	}
	if !strings.Contains(handoff, "reason=daemon_final_snapshot_pending") || !strings.Contains(handoff, "ref="+protocol.StopStateRelPath) {
		t.Fatalf("server backstop handoff missing explicit reason/locator:\n%s", handoff)
	}
	if !strings.HasSuffix(handoff, "\n\n"+ResumeHint) {
		t.Fatalf("server backstop handoff lost resume hint")
	}
}
