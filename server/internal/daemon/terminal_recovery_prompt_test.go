package daemon

import (
	"strings"
	"testing"
)

// TestBuildPromptCommentTriggeredRecoveryRendersHandoffNote pins the terminal
// recovery diagnosis/continuation prompt contract. Those runs are triggered by
// a platform comment (the recovery receipt or decision), so they take the
// comment-prompt branch, but their actual instructions live in HandoffNote.
// The comment branch must render both: the trigger comment alone has no
// decision-marker format or snapshot/continuation guidance.
func TestBuildPromptCommentTriggeredRecoveryRendersHandoffNote(t *testing.T) {
	const (
		receiptID    = "receipt-comment-1"
		decisionID   = "decision-comment-1"
		diagnosisRef = "diagnosis-task-1"
		snapshotLine = "Stop snapshot reference: stop_snapshot: available digest=sha256:abc123 stop_class=guard_hard_ceiling stop_seq=1 ref=.multica-stop-state.json"
		receiptText  = "terminal recovery receipt: abnormal terminal state recorded (status=failed; failure_class=no_progress; reason=no_progress_timeout). Recovery assessment registered."
		decisionText = "terminal recovery decision: action=resume; reason=checkpoint is complete"
	)
	diagnosisNote := "Bounded terminal recovery diagnosis. Do not rerun the full task. Inspect the saved state, persistent stop snapshot when available, checkpoint/handoff summary, workdir and session, then choose exactly one action: resume | blocked | escalate | no_action.\n" +
		snapshotLine + "\n" +
		"Recovery state context:\n" +
		"state_snapshot_kind=server_recorded_terminal_fields\n" +
		"Respond with exactly one line in this format:\n" +
		"MULTICA_TERMINAL_RECOVERY_DECISION: {\"action\":\"resume\",\"reason\":\"short explanation\"}\n" +
		"Use resume only when the snapshot/handoff/verifiable evidence is sufficient to continue the original task without repeating work."

	t.Run("diagnosis", func(t *testing.T) {
		task := Task{
			IssueID:               "issue-recovery-1",
			TriggerCommentID:      receiptID,
			TriggerCommentContent: receiptText,
			TriggerAuthorType:     "system",
			HandoffNote:           diagnosisNote,
		}
		out := BuildPrompt(task, "claude")

		for _, want := range []string{
			"terminal recovery receipt:",
			"You were handed this issue with a handoff note",
			"> Bounded terminal recovery diagnosis.",
			"> " + snapshotLine,
			"MULTICA_TERMINAL_RECOVERY_DECISION:",
			"--parent " + receiptID,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("diagnosis prompt missing %q\n--- output ---\n%s", want, out)
			}
		}
	})

	t.Run("continuation", func(t *testing.T) {
		continuationNote := "Continue the original task from saved state after a bounded terminal recovery diagnosis.\n" +
			snapshotLine + "\n" +
			"Prefer the saved workdir/branch/session. Preserve the snapshot reference and resume context.\n" +
			"Diagnosis reference: " + diagnosisRef + "."
		task := Task{
			IssueID:               "issue-recovery-1",
			TriggerCommentID:      decisionID,
			TriggerCommentContent: decisionText,
			TriggerAuthorType:     "system",
			HandoffNote:           continuationNote,
		}
		out := BuildPrompt(task, "codex")

		for _, want := range []string{
			"terminal recovery decision: action=resume",
			"You were handed this issue with a handoff note",
			"> Continue the original task from saved state after a bounded terminal recovery diagnosis.",
			"> " + snapshotLine,
			"> Diagnosis reference: " + diagnosisRef + ".",
			"--parent " + decisionID,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("continuation prompt missing %q\n--- output ---\n%s", want, out)
			}
		}
	})
}

// TestBuildPromptCommentWithoutHandoffStaysClean pins that ordinary
// comment-triggered tasks keep their existing prompt shape without an empty
// handoff block.
func TestBuildPromptCommentWithoutHandoffStaysClean(t *testing.T) {
	out := BuildPrompt(Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-1",
		TriggerCommentContent: "please look",
	}, "claude")
	if strings.Contains(out, "handoff note") {
		t.Fatalf("comment prompt without HandoffNote gained handoff framing:\n%s", out)
	}
	if !strings.Contains(out, "please look") || !strings.Contains(out, "--parent comment-1") {
		t.Fatalf("ordinary comment prompt lost trigger content or reply target:\n%s", out)
	}
}
