// Package progressguard holds the no-progress guard contract shared by the
// daemon state machine and the server-side usage backstop. Keeping the policy
// validation and backstop decision here lets both sides assert the same golden
// table across mixed-version negotiation.
package progressguard

import (
	"errors"
	"fmt"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	// CheckpointRelPath is the checkpoint file, relative to the task workdir.
	CheckpointRelPath = ".multica-progress.json"
	// MaxCheckpointBytes bounds the raw checkpoint file size.
	MaxCheckpointBytes = 64 << 10
	// MaxHandoffBytes bounds the accepted checkpoint summary in cancellation
	// handoff and server-side notification text.
	MaxHandoffBytes = 4 << 10
	// DefaultMaxStrikes is the fixed number of grace periods before cancel.
	DefaultMaxStrikes = 3
	// MaxCheckpointExtensionsLimit is the largest supported extension quota.
	MaxCheckpointExtensionsLimit = 2
	// MaxFutureSkew tolerates only a small wall-clock lead on reported times.
	MaxFutureSkew = 5 * time.Minute

	TriggerNoProgress       = "no_progress"
	TriggerCompactionStorm  = "compaction_storm"
	TriggerHardCeiling      = "hard_ceiling"
	ResumeHint              = "Resume from the checkpoint above; produce the next concrete artifact or final report within 10–15 minutes."
	NoCheckpointHandoffLine = "no valid checkpoint recorded"
)

// Policy is the normalized guard policy. Grace drives the reminder cadence,
// MaxStrikes is the number of strikes that triggers cancellation, and
// MaxCheckpointExtensions is the per-segment quota of accepted checkpoints
// that may extend the hard ceiling.
type Policy struct {
	Grace                   time.Duration
	MaxStrikes              int
	MaxCheckpointExtensions int
}

// DefaultPolicy returns the legacy policy with no checkpoint extensions.
func DefaultPolicy(grace time.Duration) Policy {
	return Policy{Grace: grace, MaxStrikes: DefaultMaxStrikes}
}

// Validate rejects values outside the supported contract. Invalid negotiated
// policies must be ignored fail-closed by the caller.
func (p Policy) Validate() error {
	if p.Grace <= 0 {
		return fmt.Errorf("grace must be positive")
	}
	if p.Grace > 24*time.Hour {
		return fmt.Errorf("grace exceeds 24h")
	}
	if p.MaxStrikes != DefaultMaxStrikes {
		return fmt.Errorf("max_strikes must be %d", DefaultMaxStrikes)
	}
	if p.MaxCheckpointExtensions < 0 || p.MaxCheckpointExtensions > MaxCheckpointExtensionsLimit {
		return fmt.Errorf("max_checkpoint_extensions must be between 0 and %d", MaxCheckpointExtensionsLimit)
	}
	return nil
}

// HardCeiling is the per-segment hard limit (S+K)*G.
func (p Policy) HardCeiling() time.Duration {
	return time.Duration(p.MaxStrikes+p.MaxCheckpointExtensions) * p.Grace
}

// EffectiveCancellation is the S*G limit measured from the last effective
// progress.
func (p Policy) EffectiveCancellation() time.Duration {
	return time.Duration(p.MaxStrikes) * p.Grace
}

// MaxReminders is the per-segment reminder cap (S+K-1).
func (p Policy) MaxReminders() int {
	max := p.MaxStrikes + p.MaxCheckpointExtensions - 1
	if max < 0 {
		return 0
	}
	return max
}

// Protocol converts the policy to the StartTask wire shape.
func (p Policy) Protocol() protocol.ProgressPolicy {
	return protocol.ProgressPolicy{
		GraceSeconds:            int(p.Grace / time.Second),
		MaxStrikes:              p.MaxStrikes,
		MaxCheckpointExtensions: p.MaxCheckpointExtensions,
	}
}

// PolicyFromProtocol validates a negotiated policy. Fractions of a second are
// rejected rather than silently rounded.
func PolicyFromProtocol(wire protocol.ProgressPolicy) (Policy, error) {
	if wire.GraceSeconds <= 0 {
		return Policy{}, errors.New("grace_seconds must be positive")
	}
	p := Policy{
		Grace:                   time.Duration(wire.GraceSeconds) * time.Second,
		MaxStrikes:              wire.MaxStrikes,
		MaxCheckpointExtensions: wire.MaxCheckpointExtensions,
	}
	if err := p.Validate(); err != nil {
		return Policy{}, err
	}
	return p, nil
}
