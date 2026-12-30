package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Terminal recovery V1 reuses the existing task, comment and inbox surfaces:
// an idempotent system comment records each abnormal terminal state, diagnosis
// and continuation runs are ordinary agent_task_queue rows distinguished by
// their trigger_evidence_kind, and one terminal recovery sweep rides the
// existing recovery sweep rather than adding tables, APIs, CLIs or schedulers.
const (
	terminalRecoveryReceiptPrefix     = "terminal recovery receipt:"
	terminalRecoveryDecisionPrefix    = "terminal recovery decision:"
	terminalRecoveryEscalationPrefix  = "terminal recovery escalation:"
	terminalRecoveryAlertPrefix       = "terminal recovery alert:"
	terminalRecoveryResetPrefix       = "terminal recovery reset:"
	terminalDiagnosisEvidenceKind     = "terminal_recovery_diagnosis"
	terminalContinuationEvidenceKind  = "terminal_recovery_resume"
	terminalRecoveryDecisionMarker    = "MULTICA_TERMINAL_RECOVERY_DECISION:"
	terminalRecoverySnapshotMaxBytes  = 3600
	terminalRecoveryPromptMaxBytes    = 6000
	terminalRecoveryMaxChainDepth     = 50
	terminalRecoveryCommentLimit      = 200
	terminalRecoveryDecisionReasonCap = 600
	// recentStopSnapshotContextKey stores the daemon's latest available recent
	// snapshot reference in the existing agent_task_queue.context JSONB.
	recentStopSnapshotContextKey = "recent_stop_snapshot"
	// preStopRefreshStopClass is the retired out-of-enum class earlier daemon
	// builds wrote for periodic refreshes. Server records still accept and
	// replace it (alongside an omitted class) with the actual terminal stop
	// class when citing a recent snapshot.
	preStopRefreshStopClass = "in_progress"
)

// terminalRecoveryAssessment is the pure classification of one terminal row.
type terminalRecoveryAssessment struct {
	Abnormal      bool
	FailureClass  string
	FailureReason string
}

func terminalFailureClass(reason string) string {
	r := strings.TrimSpace(reason)
	switch {
	case r == "":
		return "agent_error"
	case r == "no_progress_timeout":
		return "no_progress"
	case r == "wall_clock_exceeded" || r == "timeout" || r == "codex_semantic_inactivity":
		return "timeout"
	case r == "token_budget_exceeded":
		return "token_budget"
	case r == "idle_watchdog":
		return "liveness"
	case strings.HasPrefix(r, "cleanup_"):
		return "cleanup"
	case strings.HasPrefix(r, "runtime_") || r == "local_directory_error" || r == "runtime_offline" || r == "runtime_recovery":
		return "runtime"
	case strings.HasPrefix(r, "agent_provider_"):
		return "provider"
	case strings.HasPrefix(r, "agent_error"):
		return "agent_error"
	default:
		if i := strings.IndexByte(r, '.'); i > 0 {
			return r[:i]
		}
		return r
	}
}

func isExplicitCancellationReason(reason string) bool {
	r := strings.ToLower(strings.TrimSpace(reason))
	switch {
	case r == "":
		return true
	case r == "cancelled", r == "canceled", r == "user_cancelled", r == "reassigned", r == "reassignment",
		r == "handoff", r == "workflow_handoff", r == "requeued", r == "superseded", r == "duplicate",
		r == "comment_change", r == "comment_changed", r == "comment_deleted", r == "issue_deleted",
		r == "queue_cleanup", r == "task_cancelled":
		return true
	case strings.Contains(r, "reassign"), strings.Contains(r, "handoff"):
		return true
	default:
		return false
	}
}

func assessTerminalTask(task db.AgentTaskQueue) terminalRecoveryAssessment {
	reason := strings.TrimSpace(task.FailureReason.String)
	class := terminalFailureClass(reason)
	if strings.HasPrefix(reason, "cleanup_") {
		return terminalRecoveryAssessment{Abnormal: false, FailureClass: class, FailureReason: reason}
	}
	abnormal := false
	switch task.Status {
	case "failed":
		abnormal = true
	case "cancelled":
		if task.CancelledByType.String == "system" && reason != "" && !isExplicitCancellationReason(reason) {
			abnormal = true
		}
	case "blocked":
		switch class {
		case "no_progress", "timeout", "token_budget", "runtime", "liveness":
			abnormal = reason != ""
		}
	}
	return terminalRecoveryAssessment{Abnormal: abnormal, FailureClass: class, FailureReason: reason}
}

func isTerminalDiagnosisTask(task db.AgentTaskQueue) bool {
	return task.TriggerEvidenceKind.Valid && task.TriggerEvidenceKind.String == terminalDiagnosisEvidenceKind
}

func isTerminalContinuationTask(task db.AgentTaskQueue) bool {
	return task.TriggerEvidenceKind.Valid && task.TriggerEvidenceKind.String == terminalContinuationEvidenceKind
}

// skipGenericTerminalRecovery leaves the legacy delegated-failure recovery and
// non-issue task classes untouched. Delegated failures already have a
// coordinator handoff; delegated_failure recovery runs must not recursively
// open another generic recovery chain.
func skipGenericTerminalRecovery(task db.AgentTaskQueue) bool {
	if !task.IssueID.Valid || !task.AgentID.Valid {
		return true
	}
	if task.AutopilotRunID.Valid || task.ChatSessionID.Valid {
		return true
	}
	if task.TriggerEvidenceKind.Valid && task.TriggerEvidenceKind.String == "delegated_failure" {
		return true
	}
	if task.Status == "failed" && task.DelegatedFromTaskID.Valid {
		return true
	}
	// A queued task expired before a daemon ever claimed it: there is no run
	// state to diagnose or resume, and creating a diagnosis task on the same
	// offline runtime would keep the issue from returning to todo.
	if task.Status == "failed" && task.FailureReason.Valid && task.FailureReason.String == taskfailure.ReasonQueuedExpired.String() {
		return true
	}
	if IsTriageTask(task) {
		return true
	}
	return false
}

func truncateRecoveryBytes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "\n[truncated]"
	budget := maxBytes - len(suffix)
	if budget < 0 {
		budget = maxBytes
	}
	cut := 0
	for i := range s {
		if i > budget {
			break
		}
		cut = i
	}
	if cut == 0 {
		return suffix
	}
	return strings.ToValidUTF8(s[:cut], "") + suffix
}

// serviceStopClassForTask maps a server terminal row to the N-1 stop class
// vocabulary when no daemon reference was reported.
func serviceStopClassForTask(task db.AgentTaskQueue) string {
	reason := strings.TrimSpace(task.FailureReason.String)
	switch {
	case reason == "no_progress_timeout":
		return "guard_no_progress"
	case reason == "wall_clock_exceeded" || reason == "timeout" || reason == "codex_semantic_inactivity":
		return "wall_clock"
	case reason == "token_budget_exceeded":
		return "token_budget"
	case reason == "idle_watchdog":
		return "idle_watchdog"
	case reason == "tool_watchdog":
		return "tool_watchdog"
	case strings.HasPrefix(reason, "runtime_") || reason == "local_directory_error":
		return "runtime_offline"
	case task.Status == "cancelled":
		return "system_cancelled"
	default:
		return "failed"
	}
}

func defaultMissingStopSnapshotRef(task db.AgentTaskQueue) *protocol.StopSnapshotRef {
	reason := "daemon_did_not_report_stop_snapshot"
	failureReason := strings.TrimSpace(task.FailureReason.String)
	switch {
	case strings.HasPrefix(failureReason, "runtime_"):
		// No live daemon can confirm a final write when the runtime is offline.
		reason = "daemon_unavailable_runtime_offline"
	case task.Status == "cancelled":
		reason = "daemon_final_snapshot_pending"
	case task.Status == "blocked":
		reason = "snapshot_not_reported"
	}
	ref := &protocol.StopSnapshotRef{
		Available:     false,
		RunID:         util.UUIDToString(task.ID),
		StopClass:     serviceStopClassForTask(task),
		Ref:           protocol.StopStateRelPath,
		MissingReason: reason,
	}
	protocol.SanitizeStopSnapshotRef(ref)
	return ref
}

// recentStopSnapshotRefFromTask reads the daemon-refreshed recent snapshot
// reference stored in the task context JSONB. It returns nil when absent,
// malformed, unavailable, or scoped to a different run.
func recentStopSnapshotRefFromTask(task db.AgentTaskQueue) *protocol.StopSnapshotRef {
	if len(task.Context) == 0 {
		return nil
	}
	var payload struct {
		RecentStopSnapshot *protocol.StopSnapshotRef `json:"recent_stop_snapshot"`
	}
	if err := json.Unmarshal(task.Context, &payload); err != nil || payload.RecentStopSnapshot == nil {
		return nil
	}
	clone := payload.RecentStopSnapshot.Clone()
	if clone == nil || !clone.Available {
		return nil
	}
	taskID := util.UUIDToString(task.ID)
	if clone.RunID == "" {
		clone.RunID = taskID
	}
	if taskID != "" && clone.RunID != taskID {
		return nil
	}
	return clone
}

// applyServiceStopSnapshotDefaults fills identity/class defaults on a cited
// reference. A recent refresh omits stop_class (older builds wrote the retired
// "in_progress" value); the server terminal row knows the actual stop class and
// replaces it.
func applyServiceStopSnapshotDefaults(clone *protocol.StopSnapshotRef, task db.AgentTaskQueue) *protocol.StopSnapshotRef {
	if clone == nil {
		return nil
	}
	if clone.RunID == "" {
		clone.RunID = util.UUIDToString(task.ID)
	}
	if clone.StopClass == "" || clone.StopClass == preStopRefreshStopClass {
		clone.StopClass = serviceStopClassForTask(task)
	}
	protocol.SanitizeStopSnapshotRef(clone)
	return clone
}

func visibleStopSnapshotRef(ref *protocol.StopSnapshotRef) *protocol.StopSnapshotRef {
	if ref == nil {
		return nil
	}
	clone := ref.Clone()
	if clone == nil {
		return nil
	}
	// User-visible comments omit the internal run UUID; lineage stays in
	// source_task_id/task fields and internal prompts rehydrate it.
	clone.RunID = ""
	protocol.SanitizeStopSnapshotRef(clone)
	return clone
}

// normalizeServiceStopSnapshotRef fills identity/class defaults and falls back
// to the most recent persistent reference when the incoming reference is
// missing or unavailable.
func normalizeServiceStopSnapshotRef(ref *protocol.StopSnapshotRef, task db.AgentTaskQueue) *protocol.StopSnapshotRef {
	if ref == nil || !ref.Available {
		if recent := recentStopSnapshotRefFromTask(task); recent != nil {
			return applyServiceStopSnapshotDefaults(recent.Clone(), task)
		}
	}
	if ref == nil {
		return defaultMissingStopSnapshotRef(task)
	}
	clone := ref.Clone()
	clone = applyServiceStopSnapshotDefaults(clone, task)
	if !clone.Available && clone.MissingReason == "" {
		clone.MissingReason = "daemon_did_not_report_stop_snapshot"
		if task.Status == "cancelled" {
			clone.MissingReason = "daemon_final_snapshot_pending"
		}
	}
	protocol.SanitizeStopSnapshotRef(clone)
	return clone
}

// RecordRecentStopSnapshotReference persists the latest daemon-refreshed
// recent snapshot reference in the existing task context JSONB. Usage
// telemetry is advisory: malformed or mismatched references are ignored and
// write failures are returned for the caller to log without failing billing.
func (s *TaskService) RecordRecentStopSnapshotReference(ctx context.Context, taskID pgtype.UUID, ref *protocol.StopSnapshotRef) error {
	if s == nil || s.Queries == nil || !taskID.Valid || ref == nil {
		return nil
	}
	clone := ref.Clone()
	if clone == nil || !clone.Available {
		return nil
	}
	taskIDText := util.UUIDToString(taskID)
	if clone.RunID == "" {
		clone.RunID = taskIDText
	}
	if clone.RunID != taskIDText {
		return nil
	}
	raw, err := json.Marshal(clone)
	if err != nil {
		return fmt.Errorf("encode recent stop snapshot reference: %w", err)
	}
	if err := s.Queries.SetAgentTaskRecentStopSnapshot(ctx, db.SetAgentTaskRecentStopSnapshotParams{
		ID:           taskID,
		StopSnapshot: raw,
	}); err != nil {
		return fmt.Errorf("store recent stop snapshot reference: %w", err)
	}
	return nil
}

func stopSnapshotRefFromComment(content string, task db.AgentTaskQueue) *protocol.StopSnapshotRef {
	ref := protocol.ParseStopSnapshotReferenceLine(content)
	if ref == nil {
		return defaultMissingStopSnapshotRef(task)
	}
	return normalizeServiceStopSnapshotRef(ref, task)
}

func stopSnapshotGuidance(ref *protocol.StopSnapshotRef) string {
	if ref != nil && ref.Available {
		return "Persistent stop snapshot: before acting, read workdir-relative `" + protocol.StopStateRelPath + "` from the saved/reused run workdir (or the original run workdir mapping when a new workdir is used), verify schema=" + protocol.StopStateSchemaV1 + " and that snapshot.digest matches, then use stage/completed/unfinished/git/artifacts/last_effective_progress/next_step. If the file is missing, corrupt, unreadable, or its schema is unsupported, explicitly record snapshot_unavailable=<reason>, fall back to the <=4KiB handoff comment plus verifiable branch/commit/checkpoint/artifact evidence, and choose blocked/escalate when that is insufficient. Do not silently start from scratch or fabricate state."
	}
	reason := "snapshot_not_reported"
	if ref != nil && ref.MissingReason != "" {
		reason = ref.MissingReason
	}
	return "Persistent stop snapshot unavailable (reason=" + reason + "). If the saved/reused workdir nevertheless contains a valid `" + protocol.StopStateRelPath + "` (schema=" + protocol.StopStateSchemaV1 + ", snapshot.digest verified), read it and use it. Otherwise explicitly record snapshot_unavailable=" + reason + ", fall back to the <=4KiB handoff comment and verifiable evidence (saved branch/commit/checkpoint/artifacts), and choose blocked/escalate when the fallback is insufficient. Do not silently restart from zero or fabricate state."
}

// terminalRecoverySnapshotWithRef builds the bounded, redacted server terminal
// fields plus the explicit N-1 snapshot reference. It never claims a pre-stop
// file was persisted when the reference is unavailable.
func terminalRecoverySnapshotWithRef(task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	return terminalRecoverySnapshotText(task, normalizeServiceStopSnapshotRef(ref, task))
}

// terminalRecoveryVisibleSnapshotWithRef is the user-visible comment variant:
// it retains the bounded reference fields but omits the internal run UUID.
func terminalRecoveryVisibleSnapshotWithRef(task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	return terminalRecoverySnapshotText(task, visibleStopSnapshotRef(normalizeServiceStopSnapshotRef(ref, task)))
}

func terminalRecoverySnapshotText(task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	var b strings.Builder
	reason := task.FailureReason.String
	if reason == "" {
		reason = "unknown"
	}
	b.WriteString("state_snapshot_kind=server_recorded_terminal_fields\n")
	b.WriteString(protocol.StopSnapshotReferenceLine(ref) + "\n")
	b.WriteString("status=" + task.Status + "\n")
	b.WriteString("failure_class=" + terminalFailureClass(reason) + "\n")
	b.WriteString("failure_reason=" + truncateRecoveryBytes(redact.Text(reason), 160) + "\n")
	b.WriteString(fmt.Sprintf("saved_session=%t saved_workdir=%t durable_workdir=%t saved_branch=%t\n",
		task.SessionID.Valid && strings.TrimSpace(task.SessionID.String) != "",
		task.WorkDir.Valid && strings.TrimSpace(task.WorkDir.String) != "",
		task.DurableWorkDir.Valid && strings.TrimSpace(task.DurableWorkDir.String) != "",
		task.BranchName.Valid && strings.TrimSpace(task.BranchName.String) != "",
	))
	if task.CompletedAt.Valid && !task.CompletedAt.Time.IsZero() {
		b.WriteString("completed_at=" + task.CompletedAt.Time.UTC().Format(time.RFC3339) + "\n")
	}
	if task.Error.Valid && strings.TrimSpace(task.Error.String) != "" {
		errText := truncateRecoveryBytes(redact.Text(strings.TrimSpace(task.Error.String)), terminalRecoverySnapshotMaxBytes-1280)
		b.WriteString("server_terminal_error_summary:\n" + errText + "\n")
	} else {
		b.WriteString("server_terminal_error_summary: none recorded\n")
	}
	b.WriteString("state_writeback: these are server-recorded terminal fields, not a pre-stop snapshot. When stop_snapshot is available, the daemon persisted the bounded " + protocol.StopStateSchemaV1 + " snapshot separately at the referenced workdir-relative path; when unavailable, diagnosis/continuation must explicitly record snapshot_unavailable and fall back to the <=4KiB handoff plus verifiable evidence.")
	return truncateRecoveryBytes(redact.Text(b.String()), terminalRecoverySnapshotMaxBytes)
}

// terminalRecoverySnapshot keeps the original helper shape for callers that
// have no snapshot reference yet; it reports unavailable rather than inventing
// a persisted snapshot.
func terminalRecoverySnapshot(task db.AgentTaskQueue) string {
	return terminalRecoverySnapshotWithRef(task, nil)
}

func formatTerminalRecoveryReceiptWithRef(task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	assessment := assessTerminalTask(task)
	return terminalRecoveryReceiptPrefix + fmt.Sprintf(" abnormal terminal state recorded (status=%s; failure_class=%s; reason=%s). Recovery assessment registered.\n%s",
		task.Status,
		assessment.FailureClass,
		truncateRecoveryBytes(redact.Text(strings.TrimSpace(task.FailureReason.String)), 160),
		terminalRecoveryVisibleSnapshotWithRef(task, ref),
	)
}

func formatTerminalRecoveryReceipt(task db.AgentTaskQueue) string {
	return formatTerminalRecoveryReceiptWithRef(task, nil)
}

func formatTerminalRecoveryEscalationWithRef(task db.AgentTaskQueue, count int, ref *protocol.StopSnapshotRef) string {
	assessment := assessTerminalTask(task)
	return terminalRecoveryEscalationPrefix + fmt.Sprintf(" %d consecutive abnormal terminal work attempts with failure_class=%s. Automatic diagnosis/continuation is paused and the issue is/remains blocked.\n", count, assessment.FailureClass) +
		terminalRecoveryVisibleSnapshotWithRef(task, ref) + "\n" +
		"Unblock condition and responsible owner: the issue assignee/accountable owner must review the saved state above (including the stop snapshot reference or explicit unavailable reason), then confirm recovery by commenting `" + terminalRecoveryResetPrefix + " <reason>` on this issue. Manual confirmation resets the consecutive same-class counter; no run is started automatically by the reset."
}

func formatTerminalRecoveryEscalation(task db.AgentTaskQueue, count int) string {
	return formatTerminalRecoveryEscalationWithRef(task, count, nil)
}

func formatTerminalRecoveryDecisionWithRef(action, reason string, task db.AgentTaskQueue, ref *protocol.StopSnapshotRef, extra string) string {
	reason = strings.TrimSpace(redact.Text(reason))
	if reason == "" {
		reason = "no reason provided"
	}
	content := terminalRecoveryDecisionPrefix + fmt.Sprintf(" action=%s; reason=%s\n", action, truncateRecoveryBytes(reason, terminalRecoveryDecisionReasonCap)) +
		terminalRecoveryVisibleSnapshotWithRef(task, ref)
	if extra != "" {
		content += "\n" + extra
	}
	return truncateRecoveryBytes(content, 6000)
}

func formatTerminalRecoveryDecision(action, reason string, task db.AgentTaskQueue, extra string) string {
	return formatTerminalRecoveryDecisionWithRef(action, reason, task, nil, extra)
}

func buildTerminalRecoveryDiagnosisPromptWithRef(failed db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	ref = normalizeServiceStopSnapshotRef(ref, failed)
	prompt := "Bounded terminal recovery diagnosis. Do not rerun the full task. Inspect the saved state, persistent stop snapshot when available, checkpoint/handoff summary, workdir and session, then choose exactly one action: resume | blocked | escalate | no_action.\n" +
		"Stop snapshot reference: " + protocol.StopSnapshotReferenceLine(ref) + "\n" +
		stopSnapshotGuidance(ref) + "\n" +
		"Recovery state context:\n" + terminalRecoverySnapshotWithRef(failed, ref) + "\n" +
		"Respond with exactly one line in this format:\n" +
		terminalRecoveryDecisionMarker + ` {"action":"resume","reason":"short explanation"}` + "\n" +
		"Use resume only when the snapshot/handoff/verifiable evidence is sufficient to continue the original task without repeating work; includes any snapshot_unavailable reason and fallback evidence in the decision reason when applicable. Use blocked when a concrete dependency or human decision is missing; use escalate when this recovery chain needs human intervention; use no_action when no continuation is useful."
	return truncateRecoveryBytes(prompt, terminalRecoveryPromptMaxBytes)
}

func buildTerminalRecoveryDiagnosisPrompt(failed db.AgentTaskQueue) string {
	return buildTerminalRecoveryDiagnosisPromptWithRef(failed, nil)
}

func buildTerminalRecoveryResumePromptWithRef(original, diagnosis db.AgentTaskQueue, ref *protocol.StopSnapshotRef) string {
	ref = normalizeServiceStopSnapshotRef(ref, original)
	prompt := "Continue the original task from saved state after a bounded terminal recovery diagnosis.\n" +
		"Stop snapshot reference: " + protocol.StopSnapshotReferenceLine(ref) + "\n" +
		stopSnapshotGuidance(ref) + "\n" +
		"Recovery state context:\n" + terminalRecoverySnapshotWithRef(original, ref) + "\n" +
		"Prefer the saved workdir/branch/session. Preserve the snapshot reference and resume context. Do not discard existing intermediate artifacts or restart from scratch unless the saved state is explicitly verified unusable; if snapshot_unavailable applies, continue from the handoff and verifiable evidence, or block/escalate when insufficient. Keep the original task scope and constraints."
	if diagnosis.ID.Valid {
		prompt += "\nDiagnosis reference: " + util.UUIDToString(diagnosis.ID) + "."
	}
	return truncateRecoveryBytes(prompt, terminalRecoveryPromptMaxBytes)
}

func buildTerminalRecoveryResumePrompt(original, diagnosis db.AgentTaskQueue) string {
	return buildTerminalRecoveryResumePromptWithRef(original, diagnosis, nil)
}

// terminalRecoveryDecision is the structured action emitted by a bounded
// diagnosis run.
type terminalRecoveryDecision struct {
	Action string
	Reason string
}

func parseTerminalRecoveryDecision(output string) terminalRecoveryDecision {
	defaultDecision := terminalRecoveryDecision{Action: "no_action", Reason: "no structured decision emitted"}
	decide := func(action, reason string) terminalRecoveryDecision {
		a := strings.ToLower(strings.TrimSpace(action))
		switch a {
		case "resume", "blocked", "escalate", "no_action":
			return terminalRecoveryDecision{Action: a, Reason: strings.TrimSpace(reason)}
		}
		return defaultDecision
	}
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return defaultDecision
	}
	if idx := strings.Index(trimmed, terminalRecoveryDecisionMarker); idx >= 0 {
		rest := strings.TrimSpace(trimmed[idx+len(terminalRecoveryDecisionMarker):])
		if d, ok := parseDecisionJSON(rest); ok {
			return decide(d.Action, d.Reason)
		}
		// Support a bare action word after the marker.
		fields := strings.Fields(rest)
		if len(fields) > 0 {
			return decide(strings.Trim(fields[0], "`\"',.;:"), strings.Join(fields[1:], " "))
		}
	}
	if d, ok := parseDecisionJSON(trimmed); ok {
		return decide(d.Action, d.Reason)
	}
	// Fenced or embedded JSON object without the marker.
	if start := strings.Index(trimmed, "{"); start >= 0 {
		if d, ok := parseDecisionJSON(trimmed[start:]); ok {
			return decide(d.Action, d.Reason)
		}
	}
	return defaultDecision
}

func parseDecisionJSON(s string) (terminalRecoveryDecision, bool) {
	var raw struct {
		Action string `json:"action"`
		Reason string `json:"reason"`
	}
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(s)))
	if err := dec.Decode(&raw); err != nil || strings.TrimSpace(raw.Action) == "" {
		// Try to find an embedded JSON object in free-form text.
		start := strings.Index(s, "{")
		end := strings.LastIndex(s, "}")
		if start < 0 || end <= start {
			return terminalRecoveryDecision{}, false
		}
		if err := json.Unmarshal([]byte(s[start:end+1]), &raw); err != nil || strings.TrimSpace(raw.Action) == "" {
			return terminalRecoveryDecision{}, false
		}
	}
	return terminalRecoveryDecision{Action: raw.Action, Reason: raw.Reason}, true
}

// terminalRecoveryResetAfter reports whether a member or agent explicitly
// confirmed recovery after since. The reason stays in the comment body.
func terminalRecoveryResetAfter(comments []db.Comment, since time.Time) bool {
	for _, c := range comments {
		if c.DeletedAt.Valid || c.AuthorType == "system" {
			continue
		}
		if !c.CreatedAt.Valid || !c.CreatedAt.Time.After(since) {
			continue
		}
		content := strings.ToLower(c.Content)
		if strings.Contains(content, terminalRecoveryResetPrefix) ||
			strings.Contains(content, "terminal recovery reset") ||
			strings.Contains(c.Content, "确认恢复") ||
			strings.Contains(c.Content, "确认复位") {
			return true
		}
	}
	return false
}

// terminalRecoveryChain evaluates the work-attempt chain for current. A
// diagnosis run is transparent: it neither counts as a work attempt nor resets
// the sequence. Completed work, different failure classes, and explicit reset
// confirmations reset the consecutive same-class count.
type terminalRecoveryChain struct {
	Consecutive int
	Class       string
	Prior       []db.AgentTaskQueue
}

func evaluateTerminalRecoveryChain(current db.AgentTaskQueue, lookup func(pgtype.UUID) (db.AgentTaskQueue, bool), resetAfter func(db.AgentTaskQueue) bool) terminalRecoveryChain {
	class := terminalFailureClass(current.FailureReason.String)
	chain := terminalRecoveryChain{Class: class}
	if isTerminalDiagnosisTask(current) {
		return chain
	}
	if assessTerminalTask(current).Abnormal {
		chain.Consecutive = 1
	}
	seen := map[string]bool{util.UUIDToString(current.ID): true}
	prev, ok := previousTerminalWorkTask(current, lookup, seen)
	for depth := 0; ok && depth < terminalRecoveryMaxChainDepth; depth++ {
		if isTerminalDiagnosisTask(prev) {
			prev, ok = previousTerminalWorkTask(prev, lookup, seen)
			continue
		}
		if resetAfter != nil && resetAfter(prev) {
			break
		}
		assessment := assessTerminalTask(prev)
		if !assessment.Abnormal || assessment.FailureClass != class {
			break
		}
		chain.Prior = append(chain.Prior, prev)
		chain.Consecutive++
		prev, ok = previousTerminalWorkTask(prev, lookup, seen)
	}
	return chain
}

func previousTerminalWorkTask(task db.AgentTaskQueue, lookup func(pgtype.UUID) (db.AgentTaskQueue, bool), seen map[string]bool) (db.AgentTaskQueue, bool) {
	if isTerminalContinuationTask(task) && task.TriggerEvidenceRefID.Valid {
		if diagnosis, ok := lookup(task.TriggerEvidenceRefID); ok && diagnosis.ID.Valid {
			key := util.UUIDToString(diagnosis.ID)
			if !seen[key] {
				seen[key] = true
				if isTerminalDiagnosisTask(diagnosis) && diagnosis.TriggerEvidenceRefID.Valid {
					if original, ok := lookup(diagnosis.TriggerEvidenceRefID); ok && original.ID.Valid {
						k := util.UUIDToString(original.ID)
						if !seen[k] {
							seen[k] = true
							return original, true
						}
					}
				}
			}
		}
	}
	if isTerminalDiagnosisTask(task) && task.TriggerEvidenceRefID.Valid {
		if prev, ok := lookup(task.TriggerEvidenceRefID); ok && prev.ID.Valid {
			key := util.UUIDToString(prev.ID)
			if !seen[key] {
				seen[key] = true
				return prev, true
			}
		}
		return db.AgentTaskQueue{}, false
	}
	for _, id := range []pgtype.UUID{task.RetryOfTaskID, task.RerunOfTaskID, task.ParentTaskID, task.DelegatedFromTaskID} {
		if !id.Valid {
			continue
		}
		if prev, ok := lookup(id); ok && prev.ID.Valid {
			key := util.UUIDToString(prev.ID)
			if !seen[key] {
				seen[key] = true
				return prev, true
			}
		}
	}
	return db.AgentTaskQueue{}, false
}

// terminalRecoveryRecipientCandidate is one ordered recipient candidate.
type terminalRecoveryRecipientCandidate struct {
	Kind   string // "agent" or "member"
	ID     pgtype.UUID
	Source string
	Valid  bool
}

func selectTerminalRecoveryRecipient(candidates []terminalRecoveryRecipientCandidate) (string, pgtype.UUID, string) {
	for _, c := range candidates {
		if c.Valid && c.ID.Valid && (c.Kind == "agent" || c.Kind == "member") {
			return c.Kind, c.ID, c.Source
		}
	}
	return "none", pgtype.UUID{}, "no_recipient"
}

func agentRecipientEligible(ctx context.Context, q *db.Queries, agentID pgtype.UUID, workspaceID, failedAgentID pgtype.UUID, allowSameAsFailed bool) bool {
	if !agentID.Valid || !workspaceID.Valid {
		return false
	}
	if !allowSameAsFailed && agentID == failedAgentID {
		return false
	}
	agent, err := q.GetAgent(ctx, agentID)
	if err != nil || agent.WorkspaceID != workspaceID || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
		return false
	}
	return true
}

func memberRecipientEligible(ctx context.Context, q *db.Queries, userID, workspaceID pgtype.UUID) bool {
	if !userID.Valid || !workspaceID.Valid {
		return false
	}
	_, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: userID, WorkspaceID: workspaceID})
	return err == nil
}

// resolveTerminalRecoveryRecipient implements M2-R3 ordering:
// trigger-comment agent -> delegated source -> chain coordinator -> issue
// assignee -> issue requester/creator -> none.
func (s *TaskService) resolveTerminalRecoveryRecipient(ctx context.Context, q *db.Queries, failed db.AgentTaskQueue, issue db.Issue) (string, pgtype.UUID, string) {
	candidates := make([]terminalRecoveryRecipientCandidate, 0, 8)
	// 1. Trigger comment author agent (must differ from the failed agent).
	if failed.TriggerCommentID.Valid {
		if c, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: failed.TriggerCommentID, WorkspaceID: issue.WorkspaceID}); err == nil && c.AuthorType == "agent" {
			candidates = append(candidates, terminalRecoveryRecipientCandidate{
				Kind: "agent", ID: c.AuthorID, Source: "trigger_comment_agent",
				Valid: agentRecipientEligible(ctx, q, c.AuthorID, issue.WorkspaceID, failed.AgentID, false),
			})
		}
	}
	// 2. Delegated source task agent, same workspace, different from failed.
	if failed.DelegatedFromTaskID.Valid {
		if src, err := q.GetAgentTask(ctx, failed.DelegatedFromTaskID); err == nil {
			candidates = append(candidates, terminalRecoveryRecipientCandidate{
				Kind: "agent", ID: src.AgentID, Source: "delegated_source_agent",
				Valid: agentRecipientEligible(ctx, q, src.AgentID, issue.WorkspaceID, failed.AgentID, false),
			})
		}
	}
	// 3. Recovery-chain coordinator: the first eligible distinct agent in the
	// predecessor lineage, then a squad leader when the failed run belonged to one.
	for _, taskID := range s.terminalRecoveryLineageIDs(ctx, q, failed) {
		if taskID == failed.ID {
			continue
		}
		t, err := q.GetAgentTask(ctx, taskID)
		if err != nil || t.AgentID == failed.AgentID {
			continue
		}
		candidates = append(candidates, terminalRecoveryRecipientCandidate{
			Kind: "agent", ID: t.AgentID, Source: "recovery_chain_coordinator",
			Valid: agentRecipientEligible(ctx, q, t.AgentID, issue.WorkspaceID, failed.AgentID, false),
		})
		if candidates[len(candidates)-1].Valid {
			break
		}
	}
	if failed.SquadID.Valid {
		if squad, err := q.GetSquad(ctx, failed.SquadID); err == nil && squad.WorkspaceID == issue.WorkspaceID {
			candidates = append(candidates, terminalRecoveryRecipientCandidate{
				Kind: "agent", ID: squad.LeaderID, Source: "recovery_chain_coordinator",
				Valid: agentRecipientEligible(ctx, q, squad.LeaderID, issue.WorkspaceID, failed.AgentID, false),
			})
		}
	}
	// 4. Issue assignee (agent, squad leader, or member).
	switch strings.TrimSpace(issue.AssigneeType.String) {
	case "agent":
		candidates = append(candidates, terminalRecoveryRecipientCandidate{
			Kind: "agent", ID: issue.AssigneeID, Source: "issue_assignee_agent",
			Valid: agentRecipientEligible(ctx, q, issue.AssigneeID, issue.WorkspaceID, failed.AgentID, true),
		})
	case "squad":
		if issue.AssigneeID.Valid {
			if squad, err := q.GetSquad(ctx, issue.AssigneeID); err == nil && squad.WorkspaceID == issue.WorkspaceID {
				candidates = append(candidates, terminalRecoveryRecipientCandidate{
					Kind: "agent", ID: squad.LeaderID, Source: "issue_assignee_agent",
					Valid: agentRecipientEligible(ctx, q, squad.LeaderID, issue.WorkspaceID, failed.AgentID, true),
				})
			}
		}
	case "member":
		candidates = append(candidates, terminalRecoveryRecipientCandidate{
			Kind: "member", ID: issue.AssigneeID, Source: "issue_assignee_member",
			Valid: memberRecipientEligible(ctx, q, issue.AssigneeID, issue.WorkspaceID),
		})
	}
	// 5. Issue requester/creator (member), then task originator/accountable.
	memberCandidate := func(id pgtype.UUID, source string) terminalRecoveryRecipientCandidate {
		return terminalRecoveryRecipientCandidate{
			Kind: "member", ID: id, Source: source,
			Valid: memberRecipientEligible(ctx, q, id, issue.WorkspaceID),
		}
	}
	if issue.RequesterUserID.Valid {
		candidates = append(candidates, memberCandidate(issue.RequesterUserID, "issue_requester_member"))
	}
	if issue.CreatorType == "member" {
		candidates = append(candidates, memberCandidate(issue.CreatorID, "issue_creator_member"))
	}
	if failed.OriginatorUserID.Valid {
		candidates = append(candidates, memberCandidate(failed.OriginatorUserID, "task_originator_member"))
	}
	if failed.AccountableUserID.Valid {
		candidates = append(candidates, memberCandidate(failed.AccountableUserID, "task_accountable_member"))
	}
	return selectTerminalRecoveryRecipient(candidates)
}

func (s *TaskService) terminalRecoveryLineageIDs(ctx context.Context, q *db.Queries, failed db.AgentTaskQueue) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, 8)
	seen := map[string]bool{util.UUIDToString(failed.ID): true}
	add := func(id pgtype.UUID) {
		if !id.Valid {
			return
		}
		key := util.UUIDToString(id)
		if seen[key] {
			return
		}
		seen[key] = true
		ids = append(ids, id)
	}
	if isTerminalContinuationTask(failed) && failed.TriggerEvidenceRefID.Valid {
		add(failed.TriggerEvidenceRefID)
		if diagnosis, err := q.GetAgentTask(ctx, failed.TriggerEvidenceRefID); err == nil && diagnosis.TriggerEvidenceRefID.Valid {
			add(diagnosis.TriggerEvidenceRefID)
		}
	}
	if isTerminalDiagnosisTask(failed) && failed.TriggerEvidenceRefID.Valid {
		add(failed.TriggerEvidenceRefID)
	}
	add(failed.ParentTaskID)
	add(failed.DelegatedFromTaskID)
	add(failed.RerunOfTaskID)
	add(failed.RetryOfTaskID)
	return ids
}

// terminalRecoveryParentIDForTask resolves a safe same-issue parent for the
// platform comment.
func terminalRecoveryParentIDForTask(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, issue db.Issue) pgtype.UUID {
	if !task.TriggerCommentID.Valid {
		return pgtype.UUID{}
	}
	comment, err := q.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{ID: task.TriggerCommentID, WorkspaceID: issue.WorkspaceID})
	if err != nil || comment.IssueID != issue.ID || comment.DeletedAt.Valid {
		return pgtype.UUID{}
	}
	// Avoid nesting recovery receipts indefinitely; keep the root trigger.
	if strings.HasPrefix(comment.Content, terminalRecoveryReceiptPrefix) || strings.HasPrefix(comment.Content, terminalRecoveryDecisionPrefix) {
		if comment.ParentID.Valid {
			return comment.ParentID
		}
		return pgtype.UUID{}
	}
	return comment.ID
}

func getTerminalRecoveryComment(ctx context.Context, q *db.Queries, issue db.Issue, sourceTaskID pgtype.UUID, prefix string) (db.Comment, bool, error) {
	c, err := q.GetTerminalRecoveryComment(ctx, db.GetTerminalRecoveryCommentParams{
		IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, SourceTaskID: sourceTaskID, ContentPrefix: prefix,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.Comment{}, false, nil
	}
	if err != nil {
		return db.Comment{}, false, err
	}
	return c, true, nil
}

func ensureTerminalRecoveryCommentTx(ctx context.Context, q *db.Queries, issue db.Issue, task db.AgentTaskQueue, prefix, content string) (db.Comment, bool, error) {
	existing, ok, err := getTerminalRecoveryComment(ctx, q, issue, task.ID, prefix)
	if err != nil || ok {
		return existing, false, err
	}
	created, err := q.CreateComment(ctx, db.CreateCommentParams{
		ID:           dbid.NewV7(),
		IssueID:      issue.ID,
		WorkspaceID:  issue.WorkspaceID,
		AuthorType:   "system",
		AuthorID:     pgtype.UUID{Valid: true},
		Content:      content,
		Type:         "system",
		ParentID:     terminalRecoveryParentIDForTask(ctx, q, task, issue),
		SourceTaskID: task.ID,
	})
	if err != nil {
		return db.Comment{}, false, fmt.Errorf("create terminal recovery comment: %w", err)
	}
	return created.Comment(), true, nil
}

// terminalRecoveryOutcome collects post-commit side effects.
type terminalRecoveryOutcome struct {
	issue              *db.Issue
	receipt            *db.Comment
	receiptCreated     bool
	decisionComment    *db.Comment
	decisionCreated    bool
	escalationComment  *db.Comment
	escalationCreated  bool
	alertComment       *db.Comment
	alertCreated       bool
	diagnosisTask      *db.AgentTaskQueue
	continuationTask   *db.AgentTaskQueue
	existingTask       *db.AgentTaskQueue
	updatedIssue       *db.Issue
	prevIssueStatus    string
	inbox              inbox.Deferred
	inboxRecipient     pgtype.UUID
	inboxRecipientType string
	reportNoRecipient  bool
	reportAlert        bool
}

func (s *TaskService) publishTerminalRecoveryOutcome(ctx context.Context, out *terminalRecoveryOutcome) {
	if s == nil || out == nil {
		return
	}
	if out.issue != nil {
		if out.receipt != nil && out.receiptCreated {
			s.publishTerminalRecoveryComment(ctx, *out.issue, *out.receipt, false)
		}
		if out.decisionComment != nil && out.decisionCreated {
			s.publishTerminalRecoveryComment(ctx, *out.issue, *out.decisionComment, false)
		}
		if out.escalationComment != nil && out.escalationCreated {
			s.publishTerminalRecoveryComment(ctx, *out.issue, *out.escalationComment, false)
		}
		if out.alertComment != nil && out.alertCreated {
			s.publishTerminalRecoveryComment(ctx, *out.issue, *out.alertComment, false)
		}
	}
	if out.diagnosisTask != nil {
		s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, *out.diagnosisTask)
		s.NotifyTaskEnqueued(ctx, *out.diagnosisTask)
	}
	if out.continuationTask != nil {
		s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, *out.continuationTask)
		s.NotifyTaskEnqueued(ctx, *out.continuationTask)
	}
	if out.updatedIssue != nil {
		s.broadcastIssueUpdated(ctx, *out.updatedIssue, out.prevIssueStatus)
	}
	out.inbox.Flush(s.Bus)
	if out.reportNoRecipient && out.issue != nil {
		slog.Error("terminal recovery: no eligible recipient; alert recorded",
			"issue_id", util.UUIDToString(out.issue.ID))
	}
}

func (s *TaskService) publishTerminalRecoveryComment(ctx context.Context, issue db.Issue, comment db.Comment, updated bool) {
	if s == nil || s.Bus == nil || !comment.ID.Valid {
		return
	}
	fields := commentEventFields(comment)
	fields["revision"] = comment.Revision
	payload := map[string]any{
		"comment":      fields,
		"issue_title":  issue.Title,
		"issue_status": issue.Status,
	}
	eventType := protocol.EventCommentCreated
	if updated {
		eventType = protocol.EventCommentUpdated
	}
	s.Bus.Publish(events.Event{
		Type:        eventType,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   "system",
		ActorID:     "",
		Payload:     payload,
	})
}

func terminalRecoveryNotificationDetails(action, failureClass, recipientSource string) []byte {
	payload := map[string]any{
		"terminal_recovery": map[string]any{
			"action":           action,
			"failure_class":    failureClass,
			"recipient_source": recipientSource,
		},
	}
	raw, _ := json.Marshal(payload)
	return raw
}

func (s *TaskService) deliverTerminalRecoveryInboxTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, issue db.Issue, recipientID pgtype.UUID, recipientType, body, action, failureClass, source string) error {
	if !recipientID.Valid || recipientType != "member" {
		return nil
	}
	status := issue.Status
	_, inserted, err := inbox.Deliver(ctx, qtx, &out.inbox, inbox.Notification{
		Params: db.CreateInboxItemParams{
			ID:            dbid.NewV7(),
			WorkspaceID:   issue.WorkspaceID,
			RecipientType: "member",
			RecipientID:   recipientID,
			Type:          "task_failed",
			Severity:      "action_required",
			IssueID:       issue.ID,
			Title:         issue.Title,
			Body:          pgtype.Text{String: truncateRecoveryBytes(redact.Text(body), 1600), Valid: true},
			ActorType:     pgtype.Text{String: "system", Valid: true},
			Details:       terminalRecoveryNotificationDetails(action, failureClass, source),
		},
		IssueStatus:       &status,
		IgnorePreferences: true,
	})
	if err != nil {
		return fmt.Errorf("deliver terminal recovery inbox: %w", err)
	}
	if inserted {
		out.inboxRecipient = recipientID
		out.inboxRecipientType = recipientType
	}
	return nil
}

func (s *TaskService) notifyTerminalRecoveryAlertTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, issue db.Issue, task db.AgentTaskQueue, body, action, failureClass string) error {
	members, err := qtx.ListMembersWithUser(ctx, issue.WorkspaceID)
	if err != nil {
		return fmt.Errorf("list members for terminal recovery alert: %w", err)
	}
	alertRecipient := pgtype.UUID{}
	for _, m := range members {
		if m.Role == "owner" || m.Role == "admin" {
			alertRecipient = m.UserID
			break
		}
	}
	if alertRecipient.Valid {
		if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, alertRecipient, "member", body, action, failureClass, "workspace_manager"); err != nil {
			return err
		}
	}
	content := terminalRecoveryAlertPrefix + " no eligible recovery recipient was found; alerting workspace managers.\n" + terminalRecoveryVisibleSnapshotWithRef(task, stopSnapshotRefFromComment(body, task))
	comment, created, err := ensureTerminalRecoveryCommentTx(ctx, qtx, issue, task, terminalRecoveryAlertPrefix, content)
	if err != nil {
		return err
	}
	out.alertComment = &comment
	out.alertCreated = created
	out.reportNoRecipient = true
	out.reportAlert = true
	return nil
}

func setTerminalRecoveryIssueBlockedTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, issue db.Issue, sourceTaskID pgtype.UUID) error {
	// Never mis-set done or in_review; keep blocked/in_review policy explicit:
	// escalation/blocked outcome moves open work to blocked (including in_review
	// because automatic recovery cannot continue while review is pending).
	if issue.Status == "blocked" {
		return nil
	}
	if issue.Status == "done" || issue.Status == "cancelled" {
		return nil
	}
	updated, err := qtx.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{
		SourceTaskID: sourceTaskID,
		ID:           issue.ID,
		Status:       "blocked",
		WorkspaceID:  issue.WorkspaceID,
	})
	if err != nil {
		return fmt.Errorf("block terminal recovery issue: %w", err)
	}
	out.updatedIssue = &updated
	out.prevIssueStatus = issue.Status
	return nil
}

// applyTerminalRecoveryReceiptTx atomically registers the abnormal terminal
// receipt in the same transaction as the terminal transition. Dispatch happens
// after commit; a crash leaves the unsettled receipt for the existing recovery
// sweep to replay.
func (s *TaskService) applyTerminalRecoveryReceiptTx(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) (*terminalRecoveryOutcome, error) {
	if s == nil || qtx == nil || skipGenericTerminalRecovery(task) {
		return nil, nil
	}
	if !assessTerminalTask(task).Abnormal {
		return nil, nil
	}
	normalizedRef := normalizeServiceStopSnapshotRef(ref, task)
	issue, err := qtx.GetIssue(ctx, task.IssueID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("load issue for terminal recovery receipt: %w", err)
	}
	receipt, created, err := ensureTerminalRecoveryCommentTx(ctx, qtx, issue, task, terminalRecoveryReceiptPrefix, formatTerminalRecoveryReceiptWithRef(task, normalizedRef))
	if err != nil {
		return nil, err
	}
	return &terminalRecoveryOutcome{
		issue:          &issue,
		receipt:        &receipt,
		receiptCreated: created,
	}, nil
}

// publishTerminalRecoveryReceipt announces a receipt created atomically inside
// a terminal transition. Dispatch itself runs in recoverTerminalTask after
// commit.
func (s *TaskService) publishTerminalRecoveryReceipt(ctx context.Context, out *terminalRecoveryOutcome) {
	if out == nil || out.receipt == nil || !out.receiptCreated || out.issue == nil {
		return
	}
	s.publishTerminalRecoveryComment(ctx, *out.issue, *out.receipt, false)
}

// recoverTerminalTask is the idempotent dispatch entry point. When requireReceipt
// is true the receipt is ensured (used by direct terminal hooks); when false
// only an existing receipt is dispatched (used by the sweep).
func (s *TaskService) recoverTerminalTask(ctx context.Context, taskID pgtype.UUID, requireReceipt bool) (*terminalRecoveryOutcome, error) {
	if s == nil || s.Queries == nil || !taskID.Valid {
		return nil, nil
	}
	var out *terminalRecoveryOutcome
	err := s.runInTx(ctx, func(qtx *db.Queries) error {
		task, err := qtx.GetAgentTaskForDelegatedFailureUpdate(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock task for terminal recovery: %w", err)
		}
		if skipGenericTerminalRecovery(task) {
			return nil
		}
		assessment := assessTerminalTask(task)
		if !assessment.Abnormal {
			return nil
		}
		issue, err := qtx.GetIssue(ctx, task.IssueID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load issue for terminal recovery: %w", err)
		}
		receipt, found, err := getTerminalRecoveryComment(ctx, qtx, issue, task.ID, terminalRecoveryReceiptPrefix)
		if err != nil {
			return err
		}
		receiptCreated := false
		if !found {
			if !requireReceipt {
				return nil
			}
			var created bool
			receipt, created, err = ensureTerminalRecoveryCommentTx(ctx, qtx, issue, task, terminalRecoveryReceiptPrefix, formatTerminalRecoveryReceiptWithRef(task, nil))
			if err != nil {
				return err
			}
			receiptCreated = created
			found = true
		}
		if receipt.RecoverySettledAt.Valid {
			return nil
		}
		out = &terminalRecoveryOutcome{issue: &issue, receipt: &receipt, receiptCreated: receiptCreated}
		if isTerminalDiagnosisTask(task) {
			return s.dispatchTerminalDiagnosisFailureTx(ctx, qtx, out, task, issue, receipt)
		}
		return s.dispatchTerminalRecoveryTx(ctx, qtx, out, task, issue, receipt)
	})
	if err != nil {
		return out, err
	}
	s.publishTerminalRecoveryOutcome(ctx, out)
	return out, nil
}

func settleTerminalRecoveryReceiptTx(ctx context.Context, qtx *db.Queries, receiptID pgtype.UUID) error {
	if !receiptID.Valid {
		return nil
	}
	if _, err := qtx.SettleTerminalRecoveryComment(ctx, receiptID); err != nil {
		return fmt.Errorf("settle terminal recovery receipt: %w", err)
	}
	return nil
}

func (s *TaskService) terminalRecoveryResetChecker(ctx context.Context, q *db.Queries, issue db.Issue) func(db.AgentTaskQueue) bool {
	if !issue.ID.Valid {
		return nil
	}
	comments, err := q.ListCommentsForIssue(ctx, db.ListCommentsForIssueParams{
		IssueID: issue.ID, WorkspaceID: issue.WorkspaceID, Limit: terminalRecoveryCommentLimit,
	})
	if err != nil {
		return nil
	}
	return func(prev db.AgentTaskQueue) bool {
		if !prev.CompletedAt.Valid || prev.CompletedAt.Time.IsZero() {
			return false
		}
		return terminalRecoveryResetAfter(comments, prev.CompletedAt.Time)
	}
}

func (s *TaskService) chainLookup(ctx context.Context, q *db.Queries) func(pgtype.UUID) (db.AgentTaskQueue, bool) {
	return func(id pgtype.UUID) (db.AgentTaskQueue, bool) {
		if !id.Valid {
			return db.AgentTaskQueue{}, false
		}
		t, err := q.GetAgentTask(ctx, id)
		if err != nil {
			return db.AgentTaskQueue{}, false
		}
		return t, true
	}
}

func (s *TaskService) dispatchTerminalRecoveryTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, task db.AgentTaskQueue, issue db.Issue, receipt db.Comment) error {
	assessment := assessTerminalTask(task)
	chain := evaluateTerminalRecoveryChain(task, s.chainLookup(ctx, qtx), s.terminalRecoveryResetChecker(ctx, qtx, issue))
	if chain.Consecutive >= 2 {
		return s.escalateTerminalRecoveryTx(ctx, qtx, out, task, issue, receipt, chain)
	}

	recipientKind, recipientID, recipientSource := s.resolveTerminalRecoveryRecipient(ctx, qtx, task, issue)
	switch recipientKind {
	case "agent":
		agent, err := qtx.GetAgent(ctx, recipientID)
		if err != nil {
			return s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, receipt.Content, "alert", assessment.FailureClass)
		}
		diagnosis, err := s.enqueueTerminalDiagnosisTx(ctx, qtx, out, issue, agent, task, receipt, recipientSource)
		if err != nil {
			return err
		}
		out.diagnosisTask = diagnosis
		return settleTerminalRecoveryReceiptTx(ctx, qtx, receipt.ID)
	case "member":
		if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, recipientID, "member", receipt.Content, "notify_member", assessment.FailureClass, recipientSource); err != nil {
			return err
		}
		if !out.inboxRecipient.Valid {
			if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, receipt.Content, "alert", assessment.FailureClass); err != nil {
				return err
			}
		}
		return settleTerminalRecoveryReceiptTx(ctx, qtx, receipt.ID)
	default:
		if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, receipt.Content, "alert", assessment.FailureClass); err != nil {
			return err
		}
		return settleTerminalRecoveryReceiptTx(ctx, qtx, receipt.ID)
	}
}

func (s *TaskService) enqueueTerminalDiagnosisTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, issue db.Issue, agent db.Agent, failed db.AgentTaskQueue, receipt db.Comment, recipientSource string) (*db.AgentTaskQueue, error) {
	// Triage has no derived executor: a pending Triage issue must not start an
	// automatic diagnosis run, matching the delegated failure recovery guard.
	if issue.TriageState.Valid {
		slog.Info("terminal diagnosis skipped: issue is in triage",
			"issue_id", util.UUIDToString(issue.ID),
			"failed_task_id", util.UUIDToString(failed.ID))
		return nil, nil
	}
	// Blockers hold assignment-derived starts. An automatic diagnosis derived
	// from a failed assignment run must wait with it, while a comment-driven
	// run that was admitted past the blockers stays eligible for diagnosis.
	if err := guardAutoRetry(ctx, qtx, failed); err != nil {
		if errors.Is(err, ErrIssueInTriage) || errors.Is(err, ErrIssueHasBlockers) {
			slog.Info("terminal diagnosis skipped: issue does not run",
				"issue_id", util.UUIDToString(issue.ID),
				"failed_task_id", util.UUIDToString(failed.ID),
				"error", err)
			return nil, nil
		}
		return nil, err
	}
	existing, err := qtx.ListTasksByTriggerEvidence(ctx, db.ListTasksByTriggerEvidenceParams{
		EvidenceKind: terminalDiagnosisEvidenceKind, EvidenceRefID: failed.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("list existing terminal diagnoses: %w", err)
	}
	for i := range existing {
		if existing[i].Status != "cancelled" {
			out.existingTask = &existing[i]
			return nil, nil
		}
	}
	// Merge into an active run for the same issue+agent instead of duplicating.
	active, err := qtx.HasActiveTaskForIssueAndAgent(ctx, db.HasActiveTaskForIssueAndAgentParams{IssueID: issue.ID, AgentID: agent.ID})
	if err != nil {
		return nil, fmt.Errorf("check active task for terminal diagnosis: %w", err)
	}
	if active {
		if merged, mergeErr := qtx.MergeDelegatedFailureCommentIntoPendingTask(ctx, db.MergeDelegatedFailureCommentIntoPendingTaskParams{
			CommentID:      receipt.ID,
			TriggerSummary: s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, receipt.ID),
			IssueID:        issue.ID,
			AgentID:        agent.ID,
		}); mergeErr == nil {
			out.existingTask = &merged
			return nil, nil
		} else if !errors.Is(mergeErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("merge terminal diagnosis into pending task: %w", mergeErr)
		}
		if activeTask, regErr := qtx.RegisterPlannedCommentForActiveTask(ctx, db.RegisterPlannedCommentForActiveTaskParams{
			CommentID: receipt.ID,
			IssueID:   issue.ID,
			AgentID:   agent.ID,
		}); regErr == nil {
			if loaded, loadErr := qtx.GetAgentTask(ctx, activeTask.ID); loadErr == nil {
				out.existingTask = &loaded
			}
			return nil, nil
		} else if !errors.Is(regErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("register terminal diagnosis on active task: %w", regErr)
		}
		slog.Info("terminal diagnosis covered by existing active run on same issue/agent",
			"issue_id", util.UUIDToString(issue.ID),
			"agent_id", util.UUIDToString(agent.ID),
			"failed_task_id", util.UUIDToString(failed.ID),
		)
		return nil, nil
	}
	if err := s.guardRunProjectAccess(ctx, issue, agent, failed.OriginatorUserID, failed.AccountableUserID); err != nil {
		if errors.Is(err, ErrProjectAccessDenied) {
			slog.Warn("terminal diagnosis skipped: project access denied",
				"issue_id", util.UUIDToString(issue.ID),
				"agent_id", util.UUIDToString(agent.ID),
			)
			return nil, nil
		}
		return nil, err
	}
	overlay, err := s.buildRuntimeMCPOverlayWithQueries(ctx, qtx, failed.OriginatorUserID, agent)
	if err != nil {
		return nil, err
	}
	squadID := pgtype.UUID{}
	isLeader := false
	if recipientSource == "issue_assignee_agent" && issue.AssigneeType.String == "squad" {
		squadID = issue.AssigneeID
		isLeader = true
	} else if failed.AgentID == agent.ID {
		squadID = failed.SquadID
		isLeader = failed.IsLeaderTask
	}
	usageSquadID := failed.UsageSquadID
	if !usageSquadID.Valid {
		usageSquadID = s.resolveInheritedSquadID(ctx, issue, agent.ID, squadID, failed.ID)
	}
	priority := failed.Priority
	if priority <= 0 {
		priority = priorityToInt(issue.Priority)
	}
	created, err := qtx.CreateAgentTask(ctx, db.CreateAgentTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              agent.ID,
		RuntimeID:            agent.RuntimeID,
		IssueID:              issue.ID,
		Priority:             priority,
		TriggerCommentID:     receipt.ID,
		TriggerSummary:       s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, receipt.ID),
		IsLeaderTask:         pgtype.Bool{Bool: isLeader, Valid: isLeader},
		SquadID:              squadID,
		UsageSquadID:         usageSquadID,
		OriginatorUserID:     failed.OriginatorUserID,
		AccountableUserID:    failed.AccountableUserID,
		RuntimeMcpOverlay:    overlay.Overlay,
		RuntimeConnectedApps: overlay.ConnectedApps,
		OriginatorSource:     failed.OriginatorSource,
		RuleVersionID:        failed.RuleVersionID,
		TriggerEvidenceKind:  pgtype.Text{String: terminalDiagnosisEvidenceKind, Valid: true},
		TriggerEvidenceRefID: failed.ID,
		HandoffNote:          pgtype.Text{String: buildTerminalRecoveryDiagnosisPromptWithRef(failed, stopSnapshotRefFromComment(receipt.Content, failed)), Valid: true},
		HeadSha:              headShaText(s.ResolveIssueReviewSHA(ctx, issue.ID)),
	})
	if err != nil {
		return nil, fmt.Errorf("create terminal diagnosis task: %w", err)
	}
	return &created, nil
}

func (s *TaskService) escalateTerminalRecoveryTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, task db.AgentTaskQueue, issue db.Issue, receipt db.Comment, chain terminalRecoveryChain) error {
	// Escalation comment is idempotent and is the visible upgrade notice. It
	// references this run's persisted snapshot, or the nearest earlier chain
	// run's available snapshot, and otherwise states unavailability explicitly.
	escalationRef := s.latestTerminalStopSnapshotRef(ctx, qtx, issue, task, receipt, chain)
	escalationRef = cloneRefWithStopClass(escalationRef, "chain_escalated")
	escalationText := formatTerminalRecoveryEscalationWithRef(task, chain.Consecutive, escalationRef)
	comment, created, err := ensureTerminalRecoveryCommentTx(ctx, qtx, issue, task, terminalRecoveryEscalationPrefix, escalationText)
	if err != nil {
		return err
	}
	out.escalationComment = &comment
	out.escalationCreated = created
	if err := setTerminalRecoveryIssueBlockedTx(ctx, qtx, out, issue, task.ID); err != nil {
		return err
	}
	recipientKind, recipientID, source := s.resolveTerminalRecoveryRecipient(ctx, qtx, task, issue)
	body := escalationText
	if recipientKind == "member" {
		if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, recipientID, "member", body, "escalate", chain.Class, source); err != nil {
			return err
		}
	} else if recipientKind == "none" {
		if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, body, "escalate", chain.Class); err != nil {
			return err
		}
	} else {
		// Agent assignee/coordinator: still notify a human owner so escalation
		// is not only visible on the timeline.
		if memberID := terminalRecoveryHumanOwner(issue, task); memberID.Valid {
			if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, memberID, "member", body, "escalate", chain.Class, "human_owner"); err != nil {
				return err
			}
		} else if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, body, "escalate", chain.Class); err != nil {
			return err
		}
	}
	return settleTerminalRecoveryReceiptTx(ctx, qtx, receipt.ID)
}

func terminalRecoveryHumanOwner(issue db.Issue, task db.AgentTaskQueue) pgtype.UUID {
	for _, id := range []pgtype.UUID{issue.AssigneeID, issue.RequesterUserID, issue.CreatorID, task.AccountableUserID, task.OriginatorUserID} {
		if id.Valid {
			if issue.AssigneeType.String == "member" || id != issue.AssigneeID {
				return id
			}
		}
	}
	return pgtype.UUID{}
}

// dispatchTerminalDiagnosisFailureTx closes an abnormal diagnosis run without
// recursing into another diagnosis. The diagnosis result is recorded as an
// escalation decision and the issue is blocked.
func (s *TaskService) dispatchTerminalDiagnosisFailureTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, task db.AgentTaskQueue, issue db.Issue, receipt db.Comment) error {
	assessment := assessTerminalTask(task)
	existing, found, err := getTerminalRecoveryComment(ctx, qtx, issue, task.ID, terminalRecoveryDecisionPrefix)
	if err != nil {
		return err
	}
	if !found {
		reason := fmt.Sprintf("recovery diagnosis run ended abnormally (status=%s failure_class=%s)", task.Status, assessment.FailureClass)
		content := formatTerminalRecoveryDecisionWithRef("escalate", reason, task, stopSnapshotRefFromComment(receipt.Content, task), "Diagnosis did not produce a resumable decision; automatic continuation is paused.")
		created, createErr := qtx.CreateComment(ctx, db.CreateCommentParams{
			ID:           dbid.NewV7(),
			IssueID:      issue.ID,
			WorkspaceID:  issue.WorkspaceID,
			AuthorType:   "system",
			AuthorID:     pgtype.UUID{Valid: true},
			Content:      content,
			Type:         "system",
			ParentID:     terminalRecoveryParentIDForTask(ctx, qtx, task, issue),
			SourceTaskID: task.ID,
		})
		if createErr != nil {
			return fmt.Errorf("create terminal diagnosis failure decision: %w", createErr)
		}
		existing = created.Comment()
		out.decisionComment = &existing
		out.decisionCreated = true
	}
	if err := setTerminalRecoveryIssueBlockedTx(ctx, qtx, out, issue, task.ID); err != nil {
		return err
	}
	recipientKind, recipientID, source := s.resolveTerminalRecoveryRecipient(ctx, qtx, task, issue)
	if recipientKind == "member" {
		if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, recipientID, "member", receipt.Content, "escalate_diagnosis_failed", assessment.FailureClass, source); err != nil {
			return err
		}
	} else if memberID := terminalRecoveryHumanOwner(issue, task); memberID.Valid {
		if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, memberID, "member", receipt.Content, "escalate_diagnosis_failed", assessment.FailureClass, "human_owner"); err != nil {
			return err
		}
	} else if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, task, receipt.Content, "escalate_diagnosis_failed", assessment.FailureClass); err != nil {
		return err
	}
	return settleTerminalRecoveryReceiptTx(ctx, qtx, receipt.ID)
}

func (s *TaskService) latestTerminalStopSnapshotRef(ctx context.Context, qtx *db.Queries, issue db.Issue, task db.AgentTaskQueue, receipt db.Comment, chain terminalRecoveryChain) *protocol.StopSnapshotRef {
	current := stopSnapshotRefFromComment(receipt.Content, task)
	if current.Available || len(chain.Prior) == 0 {
		return current
	}
	for i := range chain.Prior {
		prior := chain.Prior[i]
		priorReceipt, found, err := getTerminalRecoveryComment(ctx, qtx, issue, prior.ID, terminalRecoveryReceiptPrefix)
		if err != nil || !found {
			continue
		}
		ref := protocol.ParseStopSnapshotReferenceLine(priorReceipt.Content)
		if ref != nil && ref.Available {
			return normalizeServiceStopSnapshotRef(ref, prior)
		}
	}
	return current
}

func replaceStopSnapshotLine(content, line string) string {
	lines := strings.Split(content, "\n")
	for i, raw := range lines {
		if strings.HasPrefix(strings.TrimSpace(raw), protocol.StopSnapshotReferencePrefix+" ") {
			lines[i] = line
			return strings.Join(lines, "\n")
		}
	}
	if len(lines) == 0 {
		return line
	}
	return lines[0] + "\n" + line + "\n" + strings.Join(lines[1:], "\n")
}

// updateCommentStopSnapshotRef rewrites the single bounded stop_snapshot line
// in an existing comment, never downgrading an available reference and using
// the optimistic revision CAS so a concurrent edit wins.
func updateCommentStopSnapshotRef(ctx context.Context, qtx *db.Queries, comment db.Comment, ref *protocol.StopSnapshotRef) error {
	if !comment.ID.Valid || ref == nil {
		return nil
	}
	// Every persisted comment is user-visible: strip the internal run UUID
	// before writing and rewrite older lines that still carry it.
	ref = visibleStopSnapshotRef(ref)
	if ref == nil {
		return nil
	}
	existing := protocol.ParseStopSnapshotReferenceLine(comment.Content)
	if existing != nil {
		if existing.Available && !ref.Available {
			return nil
		}
		if existing.Available && ref.Available && existing.Digest == ref.Digest &&
			existing.StopSeq == ref.StopSeq && existing.StopClass == ref.StopClass &&
			existing.RunID == ref.RunID {
			return nil
		}
		if !existing.Available && !ref.Available && existing.MissingReason == ref.MissingReason &&
			existing.StopClass == ref.StopClass && existing.RunID == ref.RunID {
			return nil
		}
	}
	newContent := replaceStopSnapshotLine(comment.Content, protocol.StopSnapshotReferenceLine(ref))
	if newContent == comment.Content {
		return nil
	}
	_, err := qtx.UpdateComment(ctx, db.UpdateCommentParams{
		ID:               comment.ID,
		Content:          newContent,
		SourceTaskID:     comment.SourceTaskID,
		ExpectedRevision: pgtype.Int8{Int64: comment.Revision, Valid: true},
		ContentBase:      pgtype.Text{String: comment.Content, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Concurrent edit or update: leave the current version in place.
		return nil
	}
	return err
}

func updateTerminalRecoveryCommentSnapshotRef(ctx context.Context, qtx *db.Queries, issue db.Issue, task db.AgentTaskQueue, prefix string, ref *protocol.StopSnapshotRef) error {
	comment, found, err := getTerminalRecoveryComment(ctx, qtx, issue, task.ID, prefix)
	if err != nil || !found {
		return err
	}
	if err := updateCommentStopSnapshotRef(ctx, qtx, comment, ref); err != nil {
		return fmt.Errorf("update terminal %s stop snapshot reference: %w", strings.TrimSpace(strings.TrimSuffix(prefix, ":")), err)
	}
	return nil
}

// refreshQueuedRecoveryHandoffSnapshotsTx re-renders handoff notes for already
// queued recovery runs when a late ack or recent-ref fallback resolves the
// snapshot reference. Dispatched/running rows are untouched because their
// claim payload is immutable.
func (s *TaskService) refreshQueuedRecoveryHandoffSnapshotsTx(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) error {
	diagnoses, err := qtx.ListTasksByTriggerEvidence(ctx, db.ListTasksByTriggerEvidenceParams{
		EvidenceKind:  terminalDiagnosisEvidenceKind,
		EvidenceRefID: task.ID,
	})
	if err != nil {
		return fmt.Errorf("list queued terminal diagnoses for snapshot backfill: %w", err)
	}
	for i := range diagnoses {
		diagnosis := diagnoses[i]
		if diagnosis.Status == "queued" {
			prompt := buildTerminalRecoveryDiagnosisPromptWithRef(task, ref)
			if !diagnosis.HandoffNote.Valid || diagnosis.HandoffNote.String != prompt {
				if err := qtx.UpdateQueuedTaskHandoffNote(ctx, db.UpdateQueuedTaskHandoffNoteParams{
					ID:          diagnosis.ID,
					HandoffNote: pgtype.Text{String: prompt, Valid: true},
				}); err != nil {
					return fmt.Errorf("update queued terminal diagnosis handoff: %w", err)
				}
			}
		}
		continuations, err := qtx.ListTasksByTriggerEvidence(ctx, db.ListTasksByTriggerEvidenceParams{
			EvidenceKind:  terminalContinuationEvidenceKind,
			EvidenceRefID: diagnosis.ID,
		})
		if err != nil {
			return fmt.Errorf("list queued terminal continuations for snapshot backfill: %w", err)
		}
		for j := range continuations {
			continuation := continuations[j]
			if continuation.Status != "queued" {
				continue
			}
			prompt := buildTerminalRecoveryResumePromptWithRef(task, diagnosis, ref)
			if !continuation.HandoffNote.Valid || continuation.HandoffNote.String != prompt {
				if err := qtx.UpdateQueuedTaskHandoffNote(ctx, db.UpdateQueuedTaskHandoffNoteParams{
					ID:          continuation.ID,
					HandoffNote: pgtype.Text{String: prompt, Valid: true},
				}); err != nil {
					return fmt.Errorf("update queued terminal continuation handoff: %w", err)
				}
			}
		}
	}
	return nil
}

// RecordTerminalStopSnapshotReference updates the existing abnormal terminal
// receipt (and any escalation/alert comment created before the daemon ack) with
// the persisted stop snapshot reference or explicit unavailable reason. It
// never creates a second receipt and never downgrades an available reference.
func (s *TaskService) RecordTerminalStopSnapshotReference(ctx context.Context, taskID pgtype.UUID, ref *protocol.StopSnapshotRef, failureReason string) error {
	if s == nil || s.Queries == nil || !taskID.Valid || ref == nil {
		return nil
	}
	return s.runInTx(ctx, func(qtx *db.Queries) error {
		task, err := qtx.GetAgentTask(ctx, taskID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load task for stop snapshot reference: %w", err)
		}
		if !task.IssueID.Valid {
			return nil
		}
		if strings.TrimSpace(task.FailureReason.String) == "" && strings.TrimSpace(failureReason) != "" {
			task.FailureReason = pgtype.Text{String: strings.TrimSpace(failureReason), Valid: true}
		}
		normalized := normalizeServiceStopSnapshotRef(ref, task)
		if skipGenericTerminalRecovery(task) {
			if task.Status == "failed" && task.DelegatedFromTaskID.Valid {
				return s.updateDelegatedFailureStopSnapshotRefs(ctx, qtx, task, normalized)
			}
			return nil
		}
		issue, err := qtx.GetIssue(ctx, task.IssueID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load issue for stop snapshot reference: %w", err)
		}
		for _, prefix := range []string{terminalRecoveryReceiptPrefix, terminalRecoveryEscalationPrefix, terminalRecoveryAlertPrefix} {
			refForPrefix := normalized
			if prefix == terminalRecoveryEscalationPrefix {
				refForPrefix = cloneRefWithStopClass(normalized, "chain_escalated")
			}
			if err := updateTerminalRecoveryCommentSnapshotRef(ctx, qtx, issue, task, prefix, refForPrefix); err != nil {
				return err
			}
		}
		if err := s.refreshQueuedRecoveryHandoffSnapshotsTx(ctx, qtx, task, normalized); err != nil {
			return err
		}
		return nil
	})
}

func cloneRefWithStopClass(ref *protocol.StopSnapshotRef, stopClass string) *protocol.StopSnapshotRef {
	if ref == nil {
		return nil
	}
	clone := ref.Clone()
	if clone == nil {
		return nil
	}
	if stopClass != "" {
		clone.StopClass = stopClass
	}
	protocol.SanitizeStopSnapshotRef(clone)
	return clone
}

// updateDelegatedFailureStopSnapshotRefs backfills the durable delegated
// recovery signal and its terminal stop notice with the daemon's reported or
// recent snapshot reference. The stop notice keeps the retry_exhausted class
// required by the N-1 stop-class vocabulary.
func (s *TaskService) updateDelegatedFailureStopSnapshotRefs(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue, ref *protocol.StopSnapshotRef) error {
	target, err := loadDelegatedFailureRecoveryTarget(ctx, qtx, task)
	if err != nil {
		return fmt.Errorf("resolve delegated failure target for stop snapshot: %w", err)
	}
	if target == nil {
		return nil
	}
	recoveryComment, err := qtx.GetDelegatedFailureRecoveryComment(ctx, db.GetDelegatedFailureRecoveryCommentParams{
		IssueID:      target.issue.ID,
		WorkspaceID:  target.issue.WorkspaceID,
		SourceTaskID: task.ID,
	})
	if err == nil {
		if updateErr := updateCommentStopSnapshotRef(ctx, qtx, recoveryComment, ref); updateErr != nil {
			return fmt.Errorf("update delegated recovery signal snapshot reference: %w", updateErr)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load delegated recovery signal for stop snapshot: %w", err)
	}
	stopComment, err := qtx.GetDelegatedFailureRecoveryExhaustionComment(ctx, db.GetDelegatedFailureRecoveryExhaustionCommentParams{
		IssueID:      target.issue.ID,
		WorkspaceID:  target.issue.WorkspaceID,
		SourceTaskID: task.ID,
	})
	if err == nil {
		if updateErr := updateCommentStopSnapshotRef(ctx, qtx, stopComment, cloneRefWithStopClass(ref, "retry_exhausted")); updateErr != nil {
			return fmt.Errorf("update delegated failure stop snapshot reference: %w", updateErr)
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("load delegated failure stop notice for stop snapshot: %w", err)
	}
	return nil
}

// processTerminalDiagnosis consumes a completed bounded diagnosis run. It is
// idempotent: the decision comment is the durable outcome marker and resume
// task creation uses a durable evidence reference.
func (s *TaskService) processTerminalDiagnosis(ctx context.Context, diagnosisID pgtype.UUID) (*terminalRecoveryOutcome, error) {
	if s == nil || s.Queries == nil || !diagnosisID.Valid {
		return nil, nil
	}
	var out *terminalRecoveryOutcome
	var processErr error
	for attempt := 0; attempt < 2; attempt++ {
		out = nil
		processErr = s.runInTx(ctx, func(qtx *db.Queries) error {
			task, err := qtx.GetAgentTaskForDelegatedFailureUpdate(ctx, diagnosisID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("lock terminal diagnosis: %w", err)
			}
			if !isTerminalDiagnosisTask(task) || task.Status != "completed" || !task.IssueID.Valid {
				return nil
			}
			issue, err := qtx.GetIssue(ctx, task.IssueID)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return fmt.Errorf("load issue for terminal diagnosis: %w", err)
			}
			if _, found, err := getTerminalRecoveryComment(ctx, qtx, issue, task.ID, terminalRecoveryDecisionPrefix); err != nil || found {
				return err
			}
			var payload protocol.TaskCompletedPayload
			output := string(task.Result)
			if len(task.Result) > 0 && json.Unmarshal(task.Result, &payload) == nil && payload.Output != "" {
				output = util.DecodeEscapedAgentOutput(payload.Output)
			}
			decision := parseTerminalRecoveryDecision(output)
			original, originalFound := s.loadTerminalDiagnosisOriginal(ctx, qtx, task, issue)
			stateTask := task
			snapshotRef := defaultMissingStopSnapshotRef(task)
			if originalFound {
				stateTask = original
				snapshotRef = defaultMissingStopSnapshotRef(original)
				if originalReceipt, found, receiptErr := getTerminalRecoveryComment(ctx, qtx, issue, original.ID, terminalRecoveryReceiptPrefix); receiptErr == nil && found {
					snapshotRef = stopSnapshotRefFromComment(originalReceipt.Content, original)
				}
			}
			action := decision.Action
			reason := decision.Reason
			var resumeAgent *db.Agent
			if action == "resume" {
				if !originalFound {
					action = "blocked"
					reason = "original task is unavailable for continuation"
				} else {
					agent, err := qtx.GetAgent(ctx, original.AgentID)
					if err != nil || agent.WorkspaceID != issue.WorkspaceID || agent.ArchivedAt.Valid || !agent.RuntimeID.Valid {
						action = "blocked"
						reason = "original agent is unavailable for continuation"
					} else if err := s.guardRunProjectAccess(ctx, issue, agent, original.OriginatorUserID, original.AccountableUserID); err != nil {
						action = "blocked"
						reason = "project access is unavailable for continuation"
					} else {
						resumeAgent = &agent
					}
				}
			}
			extra := ""
			if action == "resume" {
				extra = "Continuation requested for the original agent with saved workdir/session reuse when available; snapshot reference and resume context are preserved on the continuation handoff."
				if !snapshotRef.Available {
					extra += " Stop snapshot unavailable (reason=" + snapshotRef.MissingReason + "); diagnosis proceeded from the <=4KiB handoff and verifiable evidence fallback."
				}
			} else if action == "blocked" || action == "escalate" {
				extra = "Responsible owner: issue assignee/accountable owner. Unblock condition: review the saved state and confirm recovery with `" + terminalRecoveryResetPrefix + " <reason>` on this issue."
			}
			content := formatTerminalRecoveryDecisionWithRef(action, reason, stateTask, snapshotRef, extra)
			createdDecision, err := qtx.CreateComment(ctx, db.CreateCommentParams{
				ID:           dbid.NewV7(),
				IssueID:      issue.ID,
				WorkspaceID:  issue.WorkspaceID,
				AuthorType:   "system",
				AuthorID:     pgtype.UUID{Valid: true},
				Content:      content,
				Type:         "system",
				ParentID:     terminalRecoveryParentIDForTask(ctx, qtx, task, issue),
				SourceTaskID: task.ID,
			})
			if err != nil {
				return fmt.Errorf("create terminal recovery decision comment: %w", err)
			}
			out = &terminalRecoveryOutcome{issue: &issue, decisionComment: ptrComment(createdDecision.Comment()), decisionCreated: true}
			assessment := assessTerminalTask(stateTask)
			switch action {
			case "resume":
				if resumeAgent == nil {
					return nil
				}
				continuation, err := s.enqueueTerminalContinuationTx(ctx, qtx, out, issue, *resumeAgent, original, task, *out.decisionComment, snapshotRef)
				if err != nil {
					return err
				}
				out.continuationTask = continuation
			case "blocked", "escalate":
				if err := setTerminalRecoveryIssueBlockedTx(ctx, qtx, out, issue, task.ID); err != nil {
					return err
				}
				recipientKind, recipientID, source := s.resolveTerminalRecoveryRecipient(ctx, qtx, stateTask, issue)
				notice := content
				if recipientKind == "member" {
					if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, recipientID, "member", notice, action, assessment.FailureClass, source); err != nil {
						return err
					}
				} else if memberID := terminalRecoveryHumanOwner(issue, stateTask); memberID.Valid {
					if err := s.deliverTerminalRecoveryInboxTx(ctx, qtx, out, issue, memberID, "member", notice, action, assessment.FailureClass, "human_owner"); err != nil {
						return err
					}
				} else if err := s.notifyTerminalRecoveryAlertTx(ctx, qtx, out, issue, stateTask, notice, action, assessment.FailureClass); err != nil {
					return err
				}
			case "no_action":
				// No continuation and no status change; if no other active run
				// exists, release a stuck in_progress issue back to todo.
				if issue.Status == "in_progress" {
					hasActive, err := qtx.HasActiveTaskForIssue(ctx, issue.ID)
					if err == nil && !hasActive {
						updated, updateErr := qtx.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{SourceTaskID: task.ID, ID: issue.ID, Status: "todo", WorkspaceID: issue.WorkspaceID})
						if updateErr == nil {
							out.updatedIssue = &updated
							out.prevIssueStatus = issue.Status
						}
					}
				}
			}
			return nil
		})
		if processErr == nil || !isDuplicatePendingTaskErr(processErr) {
			break
		}
	}
	if processErr != nil {
		return out, processErr
	}
	s.publishTerminalRecoveryOutcome(ctx, out)
	return out, nil
}

func ptrComment(c db.Comment) *db.Comment { return &c }

func (s *TaskService) loadTerminalDiagnosisOriginal(ctx context.Context, q *db.Queries, diagnosis db.AgentTaskQueue, issue db.Issue) (db.AgentTaskQueue, bool) {
	if !diagnosis.TriggerEvidenceRefID.Valid {
		return db.AgentTaskQueue{}, false
	}
	original, err := q.GetAgentTask(ctx, diagnosis.TriggerEvidenceRefID)
	if err != nil || !original.IssueID.Valid || original.IssueID != issue.ID {
		return db.AgentTaskQueue{}, false
	}
	return original, true
}

func (s *TaskService) enqueueTerminalContinuationTx(ctx context.Context, qtx *db.Queries, out *terminalRecoveryOutcome, issue db.Issue, agent db.Agent, original, diagnosis db.AgentTaskQueue, decisionComment db.Comment, snapshotRef *protocol.StopSnapshotRef) (*db.AgentTaskQueue, error) {
	// Triage has no derived executor; never automatically continue work there.
	if issue.TriageState.Valid {
		slog.Info("terminal continuation skipped: issue is in triage",
			"issue_id", util.UUIDToString(issue.ID),
			"diagnosis_task_id", util.UUIDToString(diagnosis.ID))
		return nil, nil
	}
	// A continuation inherits the original run's admission class: an
	// assignment-derived continuation waits for unfinished blockers, while a
	// comment-driven one may proceed as its original run did.
	if err := guardAutoRetry(ctx, qtx, original); err != nil {
		if errors.Is(err, ErrIssueInTriage) || errors.Is(err, ErrIssueHasBlockers) {
			slog.Info("terminal continuation skipped: issue does not run",
				"issue_id", util.UUIDToString(issue.ID),
				"diagnosis_task_id", util.UUIDToString(diagnosis.ID),
				"error", err)
			return nil, nil
		}
		return nil, err
	}
	existing, err := qtx.ListTasksByTriggerEvidence(ctx, db.ListTasksByTriggerEvidenceParams{
		EvidenceKind: terminalContinuationEvidenceKind, EvidenceRefID: diagnosis.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("list existing terminal continuations: %w", err)
	}
	for i := range existing {
		if existing[i].Status != "cancelled" {
			out.existingTask = &existing[i]
			return nil, nil
		}
	}
	active, err := qtx.HasActiveTaskForIssueAndAgent(ctx, db.HasActiveTaskForIssueAndAgentParams{IssueID: issue.ID, AgentID: agent.ID})
	if err != nil {
		return nil, fmt.Errorf("check active task for terminal continuation: %w", err)
	}
	if active {
		if merged, mergeErr := qtx.MergeDelegatedFailureCommentIntoPendingTask(ctx, db.MergeDelegatedFailureCommentIntoPendingTaskParams{
			CommentID:      decisionComment.ID,
			TriggerSummary: s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, decisionComment.ID),
			IssueID:        issue.ID,
			AgentID:        agent.ID,
		}); mergeErr == nil {
			out.existingTask = &merged
			return nil, nil
		} else if !errors.Is(mergeErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("merge terminal continuation into pending task: %w", mergeErr)
		}
		if activeTask, regErr := qtx.RegisterPlannedCommentForActiveTask(ctx, db.RegisterPlannedCommentForActiveTaskParams{
			CommentID: decisionComment.ID,
			IssueID:   issue.ID,
			AgentID:   agent.ID,
		}); regErr == nil {
			if loaded, loadErr := qtx.GetAgentTask(ctx, activeTask.ID); loadErr == nil {
				out.existingTask = &loaded
			}
			return nil, nil
		} else if !errors.Is(regErr, pgx.ErrNoRows) {
			return nil, fmt.Errorf("register terminal continuation on active task: %w", regErr)
		}
		slog.Info("terminal continuation covered by existing active run on same issue/agent",
			"issue_id", util.UUIDToString(issue.ID),
			"agent_id", util.UUIDToString(agent.ID),
			"diagnosis_task_id", util.UUIDToString(diagnosis.ID),
		)
		return nil, nil
	}
	overlay, err := s.buildRuntimeMCPOverlayWithQueries(ctx, qtx, original.OriginatorUserID, agent)
	if err != nil {
		return nil, err
	}
	squadID := original.SquadID
	usageSquadID := original.UsageSquadID
	if !usageSquadID.Valid {
		usageSquadID = s.resolveInheritedSquadID(ctx, issue, agent.ID, squadID, original.ID)
	}
	created, err := qtx.CreateAgentTask(ctx, db.CreateAgentTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              agent.ID,
		RuntimeID:            agent.RuntimeID,
		IssueID:              issue.ID,
		Priority:             original.Priority,
		TriggerCommentID:     decisionComment.ID,
		TriggerSummary:       s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, decisionComment.ID),
		IsLeaderTask:         pgtype.Bool{Bool: original.IsLeaderTask, Valid: original.IsLeaderTask},
		SquadID:              squadID,
		UsageSquadID:         usageSquadID,
		OriginatorUserID:     original.OriginatorUserID,
		AccountableUserID:    original.AccountableUserID,
		RuntimeMcpOverlay:    overlay.Overlay,
		RuntimeConnectedApps: overlay.ConnectedApps,
		OriginatorSource:     original.OriginatorSource,
		RuleVersionID:        original.RuleVersionID,
		RerunOfTaskID:        original.ID,
		TriggerEvidenceKind:  pgtype.Text{String: terminalContinuationEvidenceKind, Valid: true},
		TriggerEvidenceRefID: diagnosis.ID,
		HandoffNote:          pgtype.Text{String: buildTerminalRecoveryResumePromptWithRef(original, diagnosis, snapshotRef), Valid: true},
		HeadSha:              headShaText(s.ResolveIssueReviewSHA(ctx, issue.ID)),
	})
	if err != nil {
		return nil, fmt.Errorf("create terminal continuation task: %w", err)
	}
	return &created, nil
}

// RecoverPendingTerminalRecoveries replays terminal recovery receipts and
// completed diagnosis decisions that were not processed before a crash. It is
// invoked by the existing delegated-failure recovery sweep; no new scheduler is
// added.
func (s *TaskService) RecoverPendingTerminalRecoveries(ctx context.Context, maxPerTick int32) (int, error) {
	if s == nil || s.Queries == nil || maxPerTick <= 0 {
		return 0, nil
	}
	replayed := 0
	var errs []error
	pending, err := s.Queries.ListPendingTerminalRecoveryComments(ctx, db.ListPendingTerminalRecoveryCommentsParams{
		ContentPrefix: terminalRecoveryReceiptPrefix, MaxRows: maxPerTick,
	})
	if err != nil {
		return 0, fmt.Errorf("list pending terminal recovery receipts: %w", err)
	}
	for _, receipt := range pending {
		if !receipt.SourceTaskID.Valid {
			continue
		}
		out, recErr := s.recoverTerminalTask(ctx, receipt.SourceTaskID, false)
		if recErr != nil {
			errs = append(errs, fmt.Errorf("replay terminal recovery receipt %s: %w", util.UUIDToString(receipt.ID), recErr))
			continue
		}
		if out != nil {
			replayed++
		}
	}
	diagnoses, err := s.Queries.ListTerminalRecoveryDiagnosisTasks(ctx, maxPerTick)
	if err != nil {
		errs = append(errs, fmt.Errorf("list pending terminal diagnoses: %w", err))
	} else {
		for _, diagnosis := range diagnoses {
			out, processErr := s.processTerminalDiagnosis(ctx, diagnosis.ID)
			if processErr != nil {
				errs = append(errs, fmt.Errorf("process terminal diagnosis %s: %w", util.UUIDToString(diagnosis.ID), processErr))
				continue
			}
			if out != nil {
				replayed++
			}
		}
	}
	if resetReplayed, resetErr := s.recoverPendingTerminalRecoveryResets(ctx, maxPerTick); resetErr != nil {
		errs = append(errs, resetErr)
	} else {
		replayed += resetReplayed
	}
	if len(errs) > 0 {
		return replayed, errors.Join(errs...)
	}
	return replayed, nil
}

// recoverPendingTerminalRecoveryResets applies explicit member/agent reset
// confirmations to issues blocked by terminal-recovery escalation. It rides the
// same existing recovery sweep and marks the confirmation comment processed.
func (s *TaskService) recoverPendingTerminalRecoveryResets(ctx context.Context, maxPerTick int32) (int, error) {
	comments, err := s.Queries.ListPendingTerminalRecoveryResetComments(ctx, maxPerTick)
	if err != nil {
		return 0, fmt.Errorf("list pending terminal recovery resets: %w", err)
	}
	processed := 0
	for _, comment := range comments {
		if !comment.IssueID.Valid || !comment.WorkspaceID.Valid {
			continue
		}
		issue, err := s.Queries.GetIssue(ctx, comment.IssueID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return processed, fmt.Errorf("load issue for terminal recovery reset: %w", err)
		}
		if issue.WorkspaceID != comment.WorkspaceID {
			continue
		}
		escalated, err := s.Queries.HasTerminalRecoveryEscalationForIssue(ctx, db.HasTerminalRecoveryEscalationForIssueParams{
			IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
		})
		if err != nil {
			return processed, fmt.Errorf("check terminal recovery escalation: %w", err)
		}
		if escalated && issue.Status == "blocked" {
			updated, updateErr := s.Queries.UpdateIssueStatus(ctx, db.UpdateIssueStatusParams{
				ID:          issue.ID,
				Status:      "todo",
				WorkspaceID: issue.WorkspaceID,
			})
			if updateErr != nil {
				return processed, fmt.Errorf("reset blocked issue: %w", updateErr)
			}
			s.broadcastIssueUpdated(ctx, updated, issue.Status)
			processed++
		}
		if _, markErr := s.Queries.MarkTerminalRecoveryCommentProcessed(ctx, comment.ID); markErr != nil {
			return processed, fmt.Errorf("mark terminal recovery reset processed: %w", markErr)
		}
	}
	return processed, nil
}
