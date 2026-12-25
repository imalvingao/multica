package progressguard

import "time"

// BackstopInput is the telemetry a daemon reports for server-side stale-task
// cancellation. The new fields are optional pointers so omitted fields are
// distinguishable from zero values.
type BackstopInput struct {
	// LastProgressAt is the start of the current no-write segment. For a
	// legacy daemon it is simply the latest file write or run start.
	LastProgressAt *time.Time
	// LastEffectiveProgressAt is the latest confirmed file write, accepted
	// extension checkpoint, or run start.
	LastEffectiveProgressAt *time.Time
	// LastCheckpointAt is the latest accepted checkpoint, even without an
	// extension.
	LastCheckpointAt *time.Time
	// CheckpointExtensions is the extension count used in the current segment.
	CheckpointExtensions *int
	// TelemetryInvalidReason is set by the request parser when an optional
	// field was present but could not be decoded. It forces the legacy rule.
	TelemetryInvalidReason string
}

// BackstopDecision is the server-side enforcement outcome. Evaluate is false
// when no usable segment start was reported, in which case the caller must not
// cancel.
type BackstopDecision struct {
	Evaluate       bool
	Cancel         bool
	Trigger        string
	Legacy         bool
	FallbackReason string

	SegmentStart time.Time
	EffectiveAt  time.Time
	EffectiveAge time.Duration
	SegmentAge   time.Duration
	Extensions   int
}

// EvaluateBackstop applies the server dual condition:
//
//	legacy:  now - last_progress_at >= S*G
//	new:     now - last_effective_progress_at >= S*G
//	         or now - last_progress_at >= (S+K_server)*G
//
// Invalid or future (>5m ahead) telemetry falls back to the legacy rule
// fail-closed. The clamped extension count is reported for logs and text; the
// server always enforces its own K_server in the segment ceiling. When both
// limits are reached in the same instant the hard ceiling wins, matching the
// daemon tick order.
func EvaluateBackstop(policy Policy, input BackstopInput, now time.Time) BackstopDecision {
	if input.LastProgressAt == nil {
		return BackstopDecision{Evaluate: false}
	}
	segmentStart := input.LastProgressAt.UTC()
	decision := BackstopDecision{
		Evaluate:     true,
		SegmentStart: segmentStart,
		SegmentAge:   now.Sub(segmentStart),
	}

	legacy := func(reason string) BackstopDecision {
		decision.Legacy = true
		decision.FallbackReason = reason
		decision.EffectiveAt = segmentStart
		decision.EffectiveAge = now.Sub(segmentStart)
		if input.CheckpointExtensions != nil {
			ext := *input.CheckpointExtensions
			if ext < 0 {
				ext = 0
			}
			if ext > policy.MaxCheckpointExtensions {
				ext = policy.MaxCheckpointExtensions
			}
			decision.Extensions = ext
		}
		if now.Sub(segmentStart) >= policy.EffectiveCancellation() {
			decision.Cancel = true
			decision.Trigger = TriggerNoProgress
		}
		return decision
	}

	if input.LastEffectiveProgressAt == nil {
		return legacy("")
	}
	if input.TelemetryInvalidReason != "" {
		return legacy(input.TelemetryInvalidReason)
	}
	if *input.LastEffectiveProgressAt == (time.Time{}) {
		return legacy("invalid_last_effective_progress_at")
	}
	if input.LastCheckpointAt != nil && *input.LastCheckpointAt == (time.Time{}) {
		return legacy("invalid_last_checkpoint_at")
	}
	if input.CheckpointExtensions != nil && *input.CheckpointExtensions < 0 {
		return legacy("invalid_checkpoint_extensions")
	}
	if segmentStart.After(now.Add(MaxFutureSkew)) {
		return legacy("future_last_progress_at")
	}
	effective := input.LastEffectiveProgressAt.UTC()
	if effective.After(now.Add(MaxFutureSkew)) {
		return legacy("future_last_effective_progress_at")
	}
	if input.LastCheckpointAt != nil && input.LastCheckpointAt.UTC().After(now.Add(MaxFutureSkew)) {
		return legacy("future_last_checkpoint_at")
	}
	if effective.Before(segmentStart) {
		return legacy("effective_before_segment_start")
	}

	extensions := 0
	if input.CheckpointExtensions != nil {
		extensions = *input.CheckpointExtensions
		if extensions > policy.MaxCheckpointExtensions {
			extensions = policy.MaxCheckpointExtensions
		}
	}
	decision.EffectiveAt = effective
	decision.EffectiveAge = now.Sub(effective)
	decision.Extensions = extensions

	if decision.SegmentAge >= policy.HardCeiling() {
		decision.Cancel = true
		decision.Trigger = TriggerHardCeiling
		return decision
	}
	if decision.EffectiveAge >= policy.EffectiveCancellation() {
		decision.Cancel = true
		decision.Trigger = TriggerNoProgress
	}
	return decision
}
