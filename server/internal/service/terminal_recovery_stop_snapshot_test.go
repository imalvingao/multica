package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func testAvailableStopSnapshotRef() *protocol.StopSnapshotRef {
	return &protocol.StopSnapshotRef{
		Available: true,
		RunID:     "00000000-0000-0000-0000-000000000901",
		Digest:    "sha256:" + strings.Repeat("a", 64),
		StopClass: "guard_hard_ceiling",
		StopSeq:   1,
		Ref:       protocol.StopStateRelPath,
	}
}

func TestTerminalRecoveryReceiptUsesExplicitSnapshotReference(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000901", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout")
	ref := testAvailableStopSnapshotRef()
	snapshot := terminalRecoverySnapshotWithRef(task, ref)
	if len(snapshot) > terminalRecoverySnapshotMaxBytes {
		t.Fatalf("snapshot length = %d > %d", len(snapshot), terminalRecoverySnapshotMaxBytes)
	}
	for _, want := range []string{
		"state_snapshot_kind=server_recorded_terminal_fields",
		"stop_snapshot: available",
		"run_id=00000000-0000-0000-0000-000000000901",
		"digest=sha256:" + strings.Repeat("a", 64),
		"stop_class=guard_hard_ceiling",
		"stop_seq=1",
		"ref=.multica-stop-state.json",
		"state_writeback: these are server-recorded terminal fields, not a pre-stop snapshot",
	} {
		if !strings.Contains(snapshot, want) {
			t.Errorf("snapshot missing %q:\n%s", want, snapshot)
		}
	}
	// Defect 2: the false claim that the server wrote a snapshot before stop
	// must never appear anywhere.
	if strings.Contains(snapshot, "persisted before forced stop") {
		t.Fatalf("snapshot still claims pre-stop persistence:\n%s", snapshot)
	}

	receipt := formatTerminalRecoveryReceiptWithRef(task, ref)
	if !strings.HasPrefix(receipt, terminalRecoveryReceiptPrefix) || !strings.Contains(receipt, "stop_snapshot: available") {
		t.Fatalf("receipt missing reference line:\n%s", receipt)
	}
	if len(receipt) > terminalRecoverySnapshotMaxBytes+512 {
		t.Fatalf("receipt length = %d exceeds bound", len(receipt))
	}

	escalation := formatTerminalRecoveryEscalationWithRef(task, 2, ref)
	if !strings.Contains(escalation, "stop_snapshot: available") || strings.Contains(escalation, "persisted before forced stop") {
		t.Fatalf("escalation missing explicit snapshot reference:\n%s", escalation)
	}

	decision := formatTerminalRecoveryDecisionWithRef("resume", "continue from snapshot", task, ref, "extra context")
	if !strings.Contains(decision, "stop_snapshot: available") || !strings.Contains(decision, "extra context") || !strings.HasPrefix(decision, terminalRecoveryDecisionPrefix) {
		t.Fatalf("decision missing snapshot ref/extra:\n%s", decision)
	}
}

func TestTerminalRecoveryMissingSnapshotDeclaredExplicitly(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000902", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "token_budget_exceeded")
	task.CancelledByType = pgtype.Text{String: "system", Valid: true}
	receipt := formatTerminalRecoveryReceipt(task)
	if !strings.Contains(receipt, "stop_snapshot: unavailable") {
		t.Fatalf("receipt missing unavailable declaration:\n%s", receipt)
	}
	for _, want := range []string{"reason=daemon_final_snapshot_pending", "ref=.multica-stop-state.json", "not a pre-stop snapshot"} {
		if !strings.Contains(receipt, want) {
			t.Errorf("unavailable receipt missing %q:\n%s", want, receipt)
		}
	}
	if strings.Contains(receipt, "persisted before forced stop") || strings.Contains(receipt, "stop_snapshot: available") {
		t.Fatalf("unavailable receipt fabricated availability:\n%s", receipt)
	}

	runtimeTask := testTask("00000000-0000-0000-0000-000000000903", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "runtime_offline")
	runtimeReceipt := formatTerminalRecoveryReceipt(runtimeTask)
	if !strings.Contains(runtimeReceipt, "reason=daemon_unavailable_runtime_offline") {
		t.Fatalf("runtime-offline receipt missing explicit reason:\n%s", runtimeReceipt)
	}

	ref := normalizeServiceStopSnapshotRef(&protocol.StopSnapshotRef{Available: true, Digest: "bad", Ref: "../../escape"}, task)
	if ref == nil || ref.Available || ref.MissingReason == "" || ref.Ref != protocol.StopStateRelPath {
		t.Fatalf("invalid ref normalized to %+v, want unavailable safe locator", ref)
	}
}

func TestTerminalRecoveryPromptsReadSnapshotOrFallBackExplicitly(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000904", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout")
	task.Error = pgtype.Text{String: "no progress guard: " + strings.Repeat("x", 9000), Valid: true}
	ref := testAvailableStopSnapshotRef()

	diagnosis := buildTerminalRecoveryDiagnosisPromptWithRef(task, ref)
	if len(diagnosis) > terminalRecoveryPromptMaxBytes {
		t.Fatalf("diagnosis prompt length = %d > %d", len(diagnosis), terminalRecoveryPromptMaxBytes)
	}
	for _, want := range []string{
		"stop_snapshot: available",
		"digest=sha256:" + strings.Repeat("a", 64),
		"read workdir-relative `.multica-stop-state.json`",
		"verify schema=multica.stop_state.v1",
		"snapshot.digest matches",
		"snapshot_unavailable=<reason>",
		"<=4KiB handoff",
		"blocked/escalate",
		"Do not silently start from scratch",
		terminalRecoveryDecisionMarker,
	} {
		if !strings.Contains(diagnosis, want) {
			t.Errorf("available diagnosis prompt missing %q:\n%s", want, diagnosis)
		}
	}

	diagnosisMissing := buildTerminalRecoveryDiagnosisPrompt(task)
	for _, want := range []string{
		"stop_snapshot: unavailable",
		"reason=daemon_did_not_report_stop_snapshot",
		"snapshot_unavailable=daemon_did_not_report_stop_snapshot",
		"fall back to the <=4KiB handoff",
		"Do not silently restart",
		terminalRecoveryDecisionMarker,
	} {
		if !strings.Contains(diagnosisMissing, want) {
			t.Errorf("missing-snapshot diagnosis prompt missing %q:\n%s", want, diagnosisMissing)
		}
	}

	diagnosisTask := testTask("00000000-0000-0000-0000-000000000905", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "completed", "")
	resume := buildTerminalRecoveryResumePromptWithRef(task, diagnosisTask, ref)
	if len(resume) > terminalRecoveryPromptMaxBytes {
		t.Fatalf("resume prompt length = %d > %d", len(resume), terminalRecoveryPromptMaxBytes)
	}
	for _, want := range []string{
		"Continue the original task",
		"stop_snapshot: available",
		"digest=sha256:" + strings.Repeat("a", 64),
		"Preserve the snapshot reference and resume context",
		"snapshot_unavailable=<reason>",
		"blocked/escalate",
	} {
		if !strings.Contains(resume, want) {
			t.Errorf("resume prompt missing %q:\n%s", want, resume)
		}
	}

	resumeMissing := buildTerminalRecoveryResumePrompt(task, diagnosisTask)
	if !strings.Contains(resumeMissing, "stop_snapshot: unavailable") || !strings.Contains(resumeMissing, "snapshot_unavailable=") || !strings.Contains(resumeMissing, "<=4KiB handoff") {
		t.Fatalf("missing-snapshot resume prompt lacks explicit fallback:\n%s", resumeMissing)
	}
}

func TestStopSnapshotReferenceExtractionAndLineReplacement(t *testing.T) {
	ref := testAvailableStopSnapshotRef()
	content := terminalRecoveryReceiptPrefix + " abnormal\n" + ref.ReferenceLine() + "\nstatus=failed\n"
	parsed := protocol.ParseStopSnapshotReferenceLine(content)
	if parsed == nil || !parsed.Available || parsed.Digest != ref.Digest || parsed.RunID != ref.RunID || parsed.StopClass != ref.StopClass {
		t.Fatalf("parsed reference = %+v", parsed)
	}
	replacement := protocol.StopSnapshotReferenceLine(&protocol.StopSnapshotRef{
		Available: false, RunID: ref.RunID, StopClass: ref.StopClass, MissingReason: "write_failed",
	})
	updated := replaceStopSnapshotLine(content, replacement)
	if strings.Count(updated, protocol.StopSnapshotReferencePrefix+" ") != 1 {
		t.Fatalf("replacement duplicated snapshot lines:\n%s", updated)
	}
	if !strings.Contains(updated, "stop_snapshot: unavailable") || !strings.Contains(updated, "status=failed") || !strings.HasPrefix(updated, terminalRecoveryReceiptPrefix) {
		t.Fatalf("replacement lost content or line:\n%s", updated)
	}
	// Inserting into legacy content without a reference preserves the rest.
	legacy := "terminal recovery receipt: legacy\nstatus=failed"
	inserted := replaceStopSnapshotLine(legacy, replacement)
	if !strings.Contains(inserted, "terminal recovery receipt: legacy") || !strings.Contains(inserted, "status=failed") || !strings.Contains(inserted, "stop_snapshot: unavailable") {
		t.Fatalf("legacy insertion wrong:\n%s", inserted)
	}
}
