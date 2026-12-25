package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	if strings.Contains(receipt, ref.RunID) || strings.Contains(receipt, "run_id=") {
		t.Fatalf("visible receipt leaked internal run id:\n%s", receipt)
	}
	if len(receipt) > terminalRecoverySnapshotMaxBytes+512 {
		t.Fatalf("receipt length = %d exceeds bound", len(receipt))
	}

	escalation := formatTerminalRecoveryEscalationWithRef(task, 2, cloneRefWithStopClass(ref, "chain_escalated"))
	if !strings.Contains(escalation, "stop_snapshot: available") || !strings.Contains(escalation, "stop_class=chain_escalated") || strings.Contains(escalation, "persisted before forced stop") {
		t.Fatalf("escalation missing explicit snapshot reference:\n%s", escalation)
	}
	if strings.Contains(escalation, ref.RunID) || strings.Contains(escalation, "run_id=") {
		t.Fatalf("visible escalation leaked internal run id:\n%s", escalation)
	}

	decision := formatTerminalRecoveryDecisionWithRef("resume", "continue from snapshot", task, ref, "extra context")
	if !strings.Contains(decision, "stop_snapshot: available") || !strings.Contains(decision, "extra context") || !strings.HasPrefix(decision, terminalRecoveryDecisionPrefix) {
		t.Fatalf("decision missing snapshot ref/extra:\n%s", decision)
	}
	if strings.Contains(decision, ref.RunID) || strings.Contains(decision, "run_id=") {
		t.Fatalf("visible decision leaked internal run id:\n%s", decision)
	}
	// Prompts are internal and keep the run id for lineage.
	if prompt := buildTerminalRecoveryDiagnosisPromptWithRef(task, ref); !strings.Contains(prompt, "run_id="+ref.RunID) {
		t.Fatalf("diagnosis prompt lost internal run id:\n%s", prompt)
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

func taskWithRecentStopSnapshot(t *testing.T, task db.AgentTaskQueue, ref protocol.StopSnapshotRef) db.AgentTaskQueue {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"recent_stop_snapshot": ref})
	if err != nil {
		t.Fatal(err)
	}
	task.Context = raw
	return task
}

func TestServiceStopSnapshotUsesRecentPersistedReference(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000911", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout")
	recent := protocol.StopSnapshotRef{
		Available: true,
		Digest:    "sha256:" + strings.Repeat("b", 64),
		StopClass: preStopRefreshStopClass,
		StopSeq:   7,
		Ref:       protocol.StopStateRelPath,
	}
	withRecent := taskWithRecentStopSnapshot(t, task, recent)

	ref := normalizeServiceStopSnapshotRef(nil, withRecent)
	if ref == nil || !ref.Available {
		t.Fatalf("normalize(nil) with recent snapshot = %+v, want available", ref)
	}
	if ref.RunID != util.UUIDToString(task.ID) {
		t.Errorf("RunID = %q, want task id fallback", ref.RunID)
	}
	if ref.StopClass != "guard_no_progress" {
		t.Errorf("StopClass = %q, want the server terminal class replacing legacy in_progress", ref.StopClass)
	}
	if ref.Digest != recent.Digest || ref.StopSeq != 7 || ref.Ref != protocol.StopStateRelPath {
		t.Errorf("recent ref fields lost: %+v", ref)
	}
	// Current daemons omit stop_class on recent refreshes; the server still
	// fills the actual stop class when citing them.
	blankClass := recent
	blankClass.StopClass = ""
	if got := normalizeServiceStopSnapshotRef(nil, taskWithRecentStopSnapshot(t, task, blankClass)); !got.Available || got.StopClass != "guard_no_progress" {
		t.Errorf("blank recent class normalized to %+v, want available guard_no_progress", got)
	}

	// An explicit daemon reference still wins over the persisted recent one.
	explicit := testAvailableStopSnapshotRef()
	explicitTask := withRecent
	got := normalizeServiceStopSnapshotRef(explicit, explicitTask)
	if got.StopClass != explicit.StopClass || got.Digest != explicit.Digest {
		t.Errorf("explicit ref overwritten by recent: %+v", got)
	}
	// A recent class that is already a real stop class is preserved.
	named := recent
	named.StopClass = "guard_hard_ceiling"
	if got := normalizeServiceStopSnapshotRef(nil, taskWithRecentStopSnapshot(t, task, named)); got.StopClass != "guard_hard_ceiling" {
		t.Errorf("named recent class = %q, want preserved", got.StopClass)
	}
	// An explicit unavailable ref falls back to the recent persisted snapshot.
	unavailable := &protocol.StopSnapshotRef{Available: false, MissingReason: "daemon_final_snapshot_pending"}
	if got := normalizeServiceStopSnapshotRef(unavailable, withRecent); !got.Available || got.Digest != recent.Digest {
		t.Errorf("unavailable ref with recent fallback = %+v, want recent", got)
	}

	// A mismatched run id is ignored, and without the recent fallback the
	// reference stays explicitly unavailable.
	mismatched := recent
	mismatched.RunID = "00000000-0000-0000-0000-000000000999"
	mismatchTask := taskWithRecentStopSnapshot(t, task, mismatched)
	got = normalizeServiceStopSnapshotRef(nil, mismatchTask)
	if got.Available || got.MissingReason != "daemon_did_not_report_stop_snapshot" || got.StopClass != "guard_no_progress" {
		t.Errorf("mismatched recent ref normalized to %+v, want explicit unavailable", got)
	}
	// An unavailable stored recent reference is ignored too.
	unavailRecent := recent
	unavailRecent.Available = false
	unavailRecent.MissingReason = "write_failed"
	if got := normalizeServiceStopSnapshotRef(nil, taskWithRecentStopSnapshot(t, task, unavailRecent)); got.Available {
		t.Errorf("unavailable recent ref normalized to available: %+v", got)
	}
	// Malformed context never panics or fabricates availability.
	malformed := task
	malformed.Context = []byte("{not-json")
	if got := normalizeServiceStopSnapshotRef(nil, malformed); got.Available {
		t.Errorf("malformed context normalized to available: %+v", got)
	}
}

func TestDelegatedFailureStopSnapshotReferenceAndStopClassName(t *testing.T) {
	nilRef := delegatedFailureStopSnapshotRef(nil)
	if nilRef == nil || nilRef.Available || nilRef.StopClass != "retry_exhausted" || nilRef.MissingReason != "snapshot_not_reported" {
		t.Fatalf("nil target ref = %+v, want unavailable retry_exhausted", nilRef)
	}
	legacy := formatDelegatedFailureStop(delegatedRecoveryRepeatedFailure, "worker", "MUL-1", "coordinator")
	if !strings.Contains(legacy, protocol.StopSnapshotReferencePrefix+" unavailable") || !strings.Contains(legacy, "stop_class=retry_exhausted") {
		t.Fatalf("legacy stop notice missing explicit unavailable retry_exhausted line:\n%s", legacy)
	}
	if strings.Contains(legacy, "stop_snapshot: available") {
		t.Fatalf("legacy stop notice fabricated availability:\n%s", legacy)
	}

	ref := testAvailableStopSnapshotRef()
	target := &delegatedFailureRecoveryTarget{failed: testTask("00000000-0000-0000-0000-000000000912", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "agent_error")}
	target.comment = db.Comment{ID: util.MustParseUUID("30000000-0000-0000-0000-000000000912"), Content: "delegated failure recovery: hidden\n" + ref.ReferenceLine()}
	got := delegatedFailureStopSnapshotRef(target)
	if got == nil || !got.Available || got.Digest != ref.Digest || got.StopClass != "retry_exhausted" || got.StopSeq != ref.StopSeq || got.RunID != ref.RunID {
		t.Fatalf("stop snapshot ref = %+v, want recovery signal ref relabelled retry_exhausted with internal run id", got)
	}
	notice := formatDelegatedFailureStopWithRef(delegatedRecoveryProviderRefused, "worker", "MUL-1", "coordinator", got)
	if !strings.Contains(notice, "stop_snapshot: available") || !strings.Contains(notice, "stop_class=retry_exhausted") || !strings.Contains(notice, "digest="+ref.Digest) {
		t.Fatalf("stop notice missing available retry_exhausted ref:\n%s", notice)
	}
	if strings.Contains(notice, ref.RunID) || strings.Contains(notice, "run_id=") {
		t.Fatalf("visible delegated stop notice leaked internal run id:\n%s", notice)
	}

	// Without a signal comment the failed task's recent persisted reference is
	// used and still labelled retry_exhausted.
	recent := ref
	recent.RunID = util.UUIDToString(target.failed.ID)
	recent.StopClass = preStopRefreshStopClass
	target.comment = db.Comment{}
	target.failed = taskWithRecentStopSnapshot(t, target.failed, *recent)
	got = delegatedFailureStopSnapshotRef(target)
	if got == nil || !got.Available || got.Digest != ref.Digest || got.StopClass != "retry_exhausted" {
		t.Fatalf("recent fallback stop snapshot ref = %+v, want available retry_exhausted", got)
	}

	recovery := delegatedFailureRecoveryContentWithRef(context.Background(), nil, nil, ref)
	if !strings.Contains(recovery, protocol.StopSnapshotReferencePrefix+" available") || !strings.Contains(recovery, "digest="+ref.Digest) {
		t.Fatalf("nil-target recovery content missing reference line:\n%s", recovery)
	}
}

func TestCloneRefWithStopClassPreservesSource(t *testing.T) {
	ref := testAvailableStopSnapshotRef()
	escalated := cloneRefWithStopClass(ref, "chain_escalated")
	if escalated == nil || escalated.StopClass != "chain_escalated" || escalated.Digest != ref.Digest || escalated.StopSeq != ref.StopSeq {
		t.Fatalf("clone = %+v, want chain_escalated copy", escalated)
	}
	if ref.StopClass != "guard_hard_ceiling" {
		t.Fatalf("source ref mutated: %+v", ref)
	}
	if cloneRefWithStopClass(nil, "chain_escalated") != nil {
		t.Fatal("nil ref clone should stay nil")
	}
}
