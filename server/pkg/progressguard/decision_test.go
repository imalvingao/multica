package progressguard

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPolicyProtocolRoundTripAndValidation(t *testing.T) {
	valid := Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: 2}
	roundTripped, err := PolicyFromProtocol(valid.Protocol())
	if err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
	if roundTripped != valid {
		t.Fatalf("round trip = %+v, want %+v", roundTripped, valid)
	}

	cases := []struct {
		name string
		wire protocol.ProgressPolicy
	}{
		{"zero grace", protocol.ProgressPolicy{GraceSeconds: 0, MaxStrikes: 3}},
		{"negative grace", protocol.ProgressPolicy{GraceSeconds: -1, MaxStrikes: 3}},
		{"strikes not fixed", protocol.ProgressPolicy{GraceSeconds: 900, MaxStrikes: 2}},
		{"negative extensions", protocol.ProgressPolicy{GraceSeconds: 900, MaxStrikes: 3, MaxCheckpointExtensions: -1}},
		{"extensions above cap", protocol.ProgressPolicy{GraceSeconds: 900, MaxStrikes: 3, MaxCheckpointExtensions: 3}},
	}
	for _, tc := range cases {
		if _, err := PolicyFromProtocol(tc.wire); err == nil {
			t.Errorf("%s: expected validation error", tc.name)
		}
	}
}

func TestEvaluateBackstopGoldenTable(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 7, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time {
		v := t0.Add(d)
		return &v
	}
	ext := func(v int) *int { return &v }
	policy := func(k int) Policy {
		return Policy{Grace: 15 * time.Minute, MaxStrikes: 3, MaxCheckpointExtensions: k}
	}

	cases := []struct {
		name       string
		policy     Policy
		input      BackstopInput
		now        time.Duration
		wantCancel bool
		wantTrig   string
		wantLegacy bool
		wantFall   string
	}{
		{
			name:   "new effective and segment 44:59 continue",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(0), CheckpointExtensions: ext(0)},
			now: 44*time.Minute + 59*time.Second,
		},
		{
			name:   "new effective 45:00 cancel",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(0), CheckpointExtensions: ext(0)},
			now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress,
		},
		{
			name:   "hard ceiling 59:59 continue",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(49*time.Minute + 59*time.Second), LastCheckpointAt: at(10 * time.Minute), CheckpointExtensions: ext(1)},
			now: 59*time.Minute + 59*time.Second,
		},
		{
			name:   "hard ceiling 60:00 cancel",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(16 * time.Minute), LastCheckpointAt: at(16 * time.Minute), CheckpointExtensions: ext(1)},
			now: 60 * time.Minute, wantCancel: true, wantTrig: TriggerHardCeiling,
		},
		{
			name:   "checkpoint at 5m cancels at 50m by effective rule",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(5 * time.Minute), LastCheckpointAt: at(5 * time.Minute), CheckpointExtensions: ext(1)},
			now: 50 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress,
		},
		{
			name:   "hard ceiling wins when both limits coincide",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(15 * time.Minute), CheckpointExtensions: ext(1)},
			now: 60 * time.Minute, wantCancel: true, wantTrig: TriggerHardCeiling,
		},
		{
			name:   "K=0 checkpoint does not extend effective or ceiling",
			policy: policy(0), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(0), LastCheckpointAt: at(16 * time.Minute), CheckpointExtensions: ext(0)},
			now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerHardCeiling,
		},
		{
			name:   "K=2 allows 75m ceiling",
			policy: policy(2), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(70 * time.Minute), CheckpointExtensions: ext(2)},
			now: 74*time.Minute + 59*time.Second,
		},
		{
			name:   "K=2 ceiling at 75m",
			policy: policy(2), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(70 * time.Minute), CheckpointExtensions: ext(2)},
			now: 75 * time.Minute, wantCancel: true, wantTrig: TriggerHardCeiling,
		},
		{
			name:   "extensions clamp to server K",
			policy: policy(0), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(20 * time.Minute), CheckpointExtensions: ext(2)},
			now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerHardCeiling,
		},
		{
			name:   "legacy missing effective 44:59 continue",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0)}, now: 44*time.Minute + 59*time.Second, wantLegacy: true,
		},
		{
			name:   "legacy missing effective 45:00 cancel",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0)}, now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress, wantLegacy: true,
		},
		{
			name:   "future effective falls back legacy continue",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(time.Hour), CheckpointExtensions: ext(1)},
			now: 44 * time.Minute, wantLegacy: true, wantFall: "future_last_effective_progress_at",
		},
		{
			name:   "future checkpoint falls back legacy cancel",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(20 * time.Minute), LastCheckpointAt: at(time.Hour), CheckpointExtensions: ext(1)},
			now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress, wantLegacy: true, wantFall: "future_last_checkpoint_at",
		},
		{
			name:   "negative extensions falls back legacy",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(20 * time.Minute), CheckpointExtensions: ext(-1)},
			now: 45 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress, wantLegacy: true, wantFall: "invalid_checkpoint_extensions",
		},
		{
			name:   "effective before segment falls back legacy",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(20 * time.Minute), LastEffectiveProgressAt: at(10 * time.Minute), CheckpointExtensions: ext(1)},
			now: 66 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress, wantLegacy: true, wantFall: "effective_before_segment_start",
		},
		{
			name:   "parser invalid reason falls back legacy",
			policy: policy(1), input: BackstopInput{LastProgressAt: at(0), LastEffectiveProgressAt: at(20 * time.Minute), TelemetryInvalidReason: "invalid_last_effective_progress_at"},
			now: 46 * time.Minute, wantCancel: true, wantTrig: TriggerNoProgress, wantLegacy: true, wantFall: "invalid_last_effective_progress_at",
		},
		{
			name:   "missing segment start never evaluates",
			policy: policy(1), input: BackstopInput{LastEffectiveProgressAt: at(0)}, now: 60 * time.Minute,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := EvaluateBackstop(tc.policy, tc.input, t0.Add(tc.now))
			if tc.name == "missing segment start never evaluates" {
				if got.Evaluate {
					t.Fatalf("expected Evaluate=false, got %+v", got)
				}
				return
			}
			if !got.Evaluate {
				t.Fatalf("expected Evaluate=true, got %+v", got)
			}
			if got.Cancel != tc.wantCancel || got.Trigger != tc.wantTrig {
				t.Fatalf("cancel/trigger = %v/%q, want %v/%q", got.Cancel, got.Trigger, tc.wantCancel, tc.wantTrig)
			}
			if got.Legacy != tc.wantLegacy || got.FallbackReason != tc.wantFall {
				t.Fatalf("legacy/fallback = %v/%q, want %v/%q", got.Legacy, got.FallbackReason, tc.wantLegacy, tc.wantFall)
			}
		})
	}
}
