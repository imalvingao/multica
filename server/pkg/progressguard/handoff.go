package progressguard

import (
	"fmt"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"strings"
	"time"
	"unicode/utf8"
)

// ServerBackstopPendingMarker identifies the bounded handoff written by the
// server-side no-progress backstop before the daemon's richer whitelisted
// checkpoint summary arrives. Only that placeholder is upgraded in place.
const ServerBackstopPendingMarker = "server backstop summary; daemon handoff pending"

func handoffUTC(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format(time.RFC3339)
}

func truncateHandoffUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	head := []byte(value[:maxBytes])
	for len(head) > 0 && !utf8.Valid(head) {
		head = head[:len(head)-1]
	}
	return strings.TrimRight(string(head), " \t\r\n")
}

// BoundHandoff keeps a cancellation handoff within the public 4 KiB comment
// budget while preserving its UTF-8 boundaries and trailing resume hint.
func BoundHandoff(handoff string) string {
	if len(handoff) <= MaxHandoffBytes {
		return handoff
	}
	trimmed := strings.TrimRight(handoff, " \t\r\n")
	if strings.HasSuffix(trimmed, ResumeHint) {
		prefix := strings.TrimRight(strings.TrimSuffix(trimmed, ResumeHint), " \t\r\n")
		suffix := "\n\n" + ResumeHint
		budget := MaxHandoffBytes - len(suffix)
		if budget > 0 {
			return truncateHandoffUTF8(prefix, budget) + suffix
		}
	}
	return truncateHandoffUTF8(trimmed, MaxHandoffBytes)
}

// BuildServerBackstopHandoff renders the server-side fallback handoff from
// the telemetry available to the backstop. It uses the same whitelist shape as
// the daemon handoff, including the no-checkpoint diagnostics and resume hint.
// When the daemon acknowledges the cancellation, its handoff replaces the
// placeholder fields in place so the issue keeps exactly one comment.
func BuildServerBackstopHandoff(policy Policy, decision BackstopDecision, input BackstopInput) string {
	trigger := decision.Trigger
	if trigger == "" {
		trigger = TriggerNoProgress
	}
	header := fmt.Sprintf(
		"no progress guard: trigger=%s stopped by no-progress guard; grace=%s max_strikes=%d max_checkpoint_extensions=%d extensions_used=%d strikes=unknown hard_ceiling=%s segment_start=%s last_effective_progress_at=%s",
		trigger,
		policy.Grace,
		policy.MaxStrikes,
		policy.MaxCheckpointExtensions,
		decision.Extensions,
		policy.HardCeiling(),
		handoffUTC(decision.SegmentStart),
		handoffUTC(decision.EffectiveAt),
	)

	var body strings.Builder
	if input.LastCheckpointAt != nil && !input.LastCheckpointAt.IsZero() {
		body.WriteString("checkpoint_status: accepted\n")
		body.WriteString("last_checkpoint_at: " + handoffUTC(*input.LastCheckpointAt) + "\n")
		body.WriteString("summary: unavailable (" + ServerBackstopPendingMarker + ")")
	} else {
		body.WriteString(NoCheckpointHandoffLine + "\n")
		body.WriteString("checkpoint_status: none\n")
		body.WriteString("recent_tools: unavailable (" + ServerBackstopPendingMarker + ")\n")
		body.WriteString("tool_call_count: unknown\n")
		body.WriteString("last_effective_progress_at: " + handoffUTC(decision.EffectiveAt))
	}

	stopRefLine := protocol.StopSnapshotReferenceLine(&protocol.StopSnapshotRef{
		Available:     false,
		StopClass:     "guard_no_progress",
		Ref:           protocol.StopStateRelPath,
		MissingReason: "daemon_final_snapshot_pending",
	})
	return BoundHandoff(header + "\n" + stopRefLine + "\n" + body.String() + "\n\n" + ResumeHint)
}
