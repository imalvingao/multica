package daemon

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/progressguard"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const progressCheckpointSkeleton = `{
  "version": 1,
  "status": "in_progress",
  "summary": "<20-2000 chars: current conclusion or completed checks>",
  "evidence": ["<8-500 chars: path, command id, or artifact location; at least one new item after the first accepted checkpoint>"],
  "next_step": "<10-1000 chars: required when status is in_progress>",
  "blocked_reason": "<required when status is blocked>",
  "updated_at": "<RFC3339 timestamp>"
}`

const progressGuardSkippedReasonUnavailable = "task_supplement_unavailable"

type cancelSnapshot struct {
	trigger        string
	reason         string
	grace          time.Duration
	maxStrikes     int
	maxExtensions  int
	extensionsUsed int
	strikes        int
	hardCeiling    time.Duration
	lastEffective  time.Time
	segmentStart   time.Time
	earliestCancel time.Time
	lastCheckpoint *time.Time
	accepted       *acceptedCheckpoint
	recentTools    []string
	toolCalls      int
	checkpointNote string
	invalidReason  string
	stopRef        *protocol.StopSnapshotRef
}

func formatUTC(t time.Time) string {
	if t.IsZero() {
		return "unknown"
	}
	return t.UTC().Format(time.RFC3339)
}

func cancelDeadlines(policy progressguard.Policy, lastEffective, segmentStart time.Time) (earliest, latest time.Time) {
	effectiveLimit := lastEffective.Add(policy.EffectiveCancellation())
	hardLimit := segmentStart.Add(policy.HardCeiling())
	earliest = effectiveLimit
	if hardLimit.Before(earliest) {
		earliest = hardLimit
	}
	latest = hardLimit
	if effectiveLimit.After(latest) {
		latest = effectiveLimit
	}
	return earliest, latest
}

func extensionGuidance(policy progressguard.Policy, extensionsUsed int, finalWarning bool) string {
	remaining := policy.MaxCheckpointExtensions - extensionsUsed
	if policy.MaxCheckpointExtensions > 0 && remaining > 0 {
		if finalWarning {
			return fmt.Sprintf("One final extension is still available if a valid new checkpoint is accepted (remaining quota: %d).", remaining)
		}
		return fmt.Sprintf("A valid new checkpoint can grant one limited extension (remaining quota: %d).", remaining)
	}
	if policy.MaxCheckpointExtensions == 0 {
		return "Checkpoint extensions are disabled (K=0): writing a checkpoint records handoff context but does not extend the deadline."
	}
	return "No checkpoint extension quota remains; no further extension will be granted."
}

func buildProgressReminder(policy progressguard.Policy, ordinal, strike int, graceElapsed time.Duration, checkpointPath, checkpointStatus string, lastEffective, segmentStart, now time.Time, extensionsUsed int) string {
	earliest, latest := cancelDeadlines(policy, lastEffective, segmentStart)
	facts := fmt.Sprintf("No effective progress has been recorded for %s. Current checkpoint status: %s.", graceElapsed.Round(time.Second), checkpointStatus)
	maxReminders := policy.MaxReminders()
	if maxReminders < 1 {
		maxReminders = 1
	}
	if ordinal < 1 {
		ordinal = 1
	}
	if ordinal > maxReminders {
		ordinal = maxReminders
	}
	// A reminder is final when the per-segment cap is reached, or when the next
	// strike would cancel the run without an accepted checkpoint extension.
	finalWarning := ordinal >= maxReminders || strike >= policy.MaxStrikes-1
	header := fmt.Sprintf("[PROGRESS CHECK %d/%d]\n", ordinal, maxReminders)
	if finalWarning {
		header = fmt.Sprintf("[PROGRESS CHECK %d/%d — FINAL WARNING]\n", ordinal, maxReminders)
	}

	var b strings.Builder
	if !finalWarning {
		b.WriteString(header)
		b.WriteString(facts + "\n")
		b.WriteString("If the task is complete or blocked, stop exploring now and report the conclusion, evidence, and next step. Otherwise, within the next 5 minutes write a valid checkpoint to " + checkpointPath + " using this minimal JSON skeleton:\n")
		b.WriteString(progressCheckpointSkeleton + "\n")
		b.WriteString("Required fields: version=1; status in_progress/blocked/done; summary 20-2000 characters; evidence with at least one item of 8-500 characters (at least one new item after the first accepted checkpoint); next_step 10-1000 characters for in_progress; blocked_reason for blocked; updated_at as RFC3339. The normalized content must differ from the last accepted checkpoint.\n")
	} else {
		b.WriteString(header)
		b.WriteString(facts + "\n")
		remaining := earliest.Sub(now)
		if remaining < 0 {
			remaining = 0
		}
		b.WriteString(fmt.Sprintf("Only the final grace period (%s) or the remaining time to the hard ceiling (%s) is left; cancellation is at %s. Stop expanding exploration, write the final checkpoint to %s, and report the conclusion, evidence, and next step.\n", policy.Grace, remaining.Round(time.Second), formatUTC(earliest), checkpointPath))
		b.WriteString("Checkpoint skeleton:\n" + progressCheckpointSkeleton + "\n")
	}
	b.WriteString(extensionGuidance(policy, extensionsUsed, finalWarning) + "\n")
	b.WriteString(fmt.Sprintf("Earliest cancellation: %s; latest cancellation: %s (grace=%s, max_strikes=%d, max_checkpoint_extensions=%d, extensions_used=%d).\n", formatUTC(earliest), formatUTC(latest), policy.Grace, policy.MaxStrikes, policy.MaxCheckpointExtensions, extensionsUsed))
	b.WriteString("Do not continue repeated read-only search or compaction loops without producing a concrete artifact or final report.")
	return b.String()
}

func truncateUTF8Bytes(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(value) <= maxBytes {
		return value
	}
	b := []byte(value[:maxBytes])
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return strings.TrimRight(string(b), " \t\r\n")
}

func boundedToolName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "(unknown)"
	}
	return truncateUTF8Bytes(name, 64)
}

func buildCancellationHandoff(snapshot cancelSnapshot) string {
	header := fmt.Sprintf(
		"no progress guard: trigger=%s stopped by no-progress guard; grace=%s max_strikes=%d max_checkpoint_extensions=%d extensions_used=%d strikes=%d hard_ceiling=%s segment_start=%s last_effective_progress_at=%s",
		snapshot.trigger,
		snapshot.grace,
		snapshot.maxStrikes,
		snapshot.maxExtensions,
		snapshot.extensionsUsed,
		snapshot.strikes,
		snapshot.hardCeiling,
		formatUTC(snapshot.segmentStart),
		formatUTC(snapshot.lastEffective),
	)
	stopLine := protocol.StopSnapshotReferenceLine(snapshot.stopRef)
	resume := progressguard.ResumeHint
	budget := progressguard.MaxHandoffBytes - len(header) - len(stopLine) - len(resume) - 8
	if budget < 128 {
		budget = 128
	}
	var body string
	if snapshot.accepted != nil {
		var b strings.Builder
		b.WriteString("Accepted checkpoint (latest, whitelisted fields only):\n")
		b.WriteString("status: " + snapshot.accepted.Status + "\n")
		b.WriteString("summary: " + snapshot.accepted.Summary + "\n")
		b.WriteString("evidence:\n")
		for _, item := range snapshot.accepted.Evidence {
			b.WriteString("- " + item + "\n")
		}
		b.WriteString("next_step: " + snapshot.accepted.NextStep + "\n")
		b.WriteString("blocked_reason: " + snapshot.accepted.BlockedReason)
		body = strings.TrimRight(b.String(), "\n")
		if len(body) > budget {
			const marker = "\n[checkpoint summary truncated for length; remaining fields omitted]"
			cut := budget - len(marker)
			if cut < 0 {
				cut = 0
			}
			body = truncateUTF8Bytes(body, cut) + marker
		}
	} else {
		tools := make([]string, 0, len(snapshot.recentTools))
		for _, tool := range snapshot.recentTools {
			tools = append(tools, boundedToolName(tool))
		}
		recent := "(none)"
		if len(tools) > 0 {
			recent = strings.Join(tools, ", ")
		}
		var b strings.Builder
		b.WriteString(progressguard.NoCheckpointHandoffLine + "\n")
		b.WriteString("checkpoint_status: " + snapshot.checkpointNote + "\n")
		b.WriteString("recent_tools: " + recent + "\n")
		b.WriteString(fmt.Sprintf("tool_call_count: %d\n", snapshot.toolCalls))
		b.WriteString("last_effective_progress_at: " + formatUTC(snapshot.lastEffective) + "\n")
		if snapshot.lastCheckpoint != nil {
			b.WriteString("last_checkpoint_at: " + formatUTC(*snapshot.lastCheckpoint) + "\n")
		}
		if snapshot.invalidReason != "" {
			b.WriteString("last_checkpoint_rejection_reason: " + snapshot.invalidReason)
		}
		body = strings.TrimRight(b.String(), "\n")
		if len(body) > budget {
			const marker = "\n[checkpoint status details truncated for length]"
			cut := budget - len(marker)
			if cut < 0 {
				cut = 0
			}
			body = truncateUTF8Bytes(body, cut) + marker
		}
	}
	if len(body) > progressguard.MaxHandoffBytes-len(header)-len(stopLine)-len(resume)-8 {
		body = truncateUTF8Bytes(body, progressguard.MaxHandoffBytes-len(header)-len(stopLine)-len(resume)-8)
	}
	handoff := header + "\n" + stopLine + "\n" + body + "\n\n" + resume
	if len(handoff) > progressguard.MaxHandoffBytes {
		// Preserve the reference line and resume hint; trim the body only.
		excess := len(handoff) - progressguard.MaxHandoffBytes
		if len(body) > excess {
			body = truncateUTF8Bytes(body, len(body)-excess)
		}
		handoff = header + "\n" + stopLine + "\n" + body + "\n\n" + resume
	}
	return handoff
}
