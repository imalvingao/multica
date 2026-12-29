package service

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func testTask(id, agent, issue, status, reason string) db.AgentTaskQueue {
	t := db.AgentTaskQueue{
		ID:          util.MustParseUUID(id),
		AgentID:     util.MustParseUUID(agent),
		IssueID:     util.MustParseUUID(issue),
		Status:      status,
		Priority:    2,
		CreatedAt:   pgtype.Timestamptz{Time: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true},
		CompletedAt: pgtype.Timestamptz{Time: time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC), Valid: true},
	}
	if reason != "" {
		t.FailureReason = pgtype.Text{String: reason, Valid: true}
	}
	return t
}

func TestAssessTerminalTask(t *testing.T) {
	tests := []struct {
		name     string
		task     db.AgentTaskQueue
		abnormal bool
		class    string
	}{
		{name: "failed", task: testTask("00000000-0000-0000-0000-000000000001", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout"), abnormal: true, class: "no_progress"},
		{name: "failed empty reason", task: testTask("00000000-0000-0000-0000-000000000002", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", ""), abnormal: true, class: "agent_error"},
		{name: "failed cleanup unconfirmed", task: testTask("00000000-0000-0000-0000-000000000003", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "cleanup_unconfirmed"), abnormal: false, class: "cleanup"},
		{name: "failed cleanup blocked", task: testTask("00000000-0000-0000-0000-000000000004", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "cleanup_blocked"), abnormal: false, class: "cleanup"},
		{name: "cancelled system no_progress", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-000000000005", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "no_progress_timeout")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: true, class: "no_progress"},
		{name: "cancelled system token budget", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-000000000006", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "token_budget_exceeded")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: true, class: "token_budget"},
		{name: "cancelled system runtime", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-000000000007", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "runtime_offline")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: true, class: "runtime"},
		{name: "cancelled system empty reason", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-000000000008", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: false, class: "agent_error"},
		{name: "cancelled member with reason", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-000000000009", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "token_budget_exceeded")
			tk.CancelledByType = pgtype.Text{String: "member", Valid: true}
			return tk
		}(), abnormal: false, class: "token_budget"},
		{name: "cancelled agent", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-00000000000a", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "no_progress_timeout")
			tk.CancelledByType = pgtype.Text{String: "agent", Valid: true}
			return tk
		}(), abnormal: false, class: "no_progress"},
		{name: "cancelled system cleanup", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-00000000000b", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "cleanup_unconfirmed")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: false, class: "cleanup"},
		{name: "cancelled system reassigned", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-00000000000c", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "reassigned_to_other_agent")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: false, class: "reassigned_to_other_agent"},
		{name: "cancelled system handoff", task: func() db.AgentTaskQueue {
			tk := testTask("00000000-0000-0000-0000-00000000000d", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "cancelled", "handoff_cancel")
			tk.CancelledByType = pgtype.Text{String: "system", Valid: true}
			return tk
		}(), abnormal: false, class: "handoff_cancel"},
		{name: "blocked guard", task: testTask("00000000-0000-0000-0000-00000000000e", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "blocked", "no_progress_timeout"), abnormal: true, class: "no_progress"},
		{name: "blocked non guard", task: testTask("00000000-0000-0000-0000-00000000000f", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "blocked", "agent_error.provider_refused"), abnormal: false, class: "agent_error"},
		{name: "completed", task: testTask("00000000-0000-0000-0000-000000000010", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "completed", ""), abnormal: false, class: "agent_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := assessTerminalTask(tc.task)
			if got.Abnormal != tc.abnormal {
				t.Fatalf("abnormal = %v, want %v", got.Abnormal, tc.abnormal)
			}
			if got.FailureClass != tc.class {
				t.Fatalf("class = %q, want %q", got.FailureClass, tc.class)
			}
		})
	}
}

func TestTerminalFailureClassTable(t *testing.T) {
	cases := map[string]string{
		"":                           "agent_error",
		"no_progress_timeout":        "no_progress",
		"wall_clock_exceeded":        "timeout",
		"timeout":                    "timeout",
		"token_budget_exceeded":      "token_budget",
		"runtime_offline":            "runtime",
		"runtime_cli_timeout":        "runtime",
		"local_directory_error":      "runtime",
		"agent_error.unknown":        "agent_error",
		"agent_provider_quota_limit": "provider",
		"idle_watchdog":              "liveness",
		"cleanup_unconfirmed":        "cleanup",
	}
	for reason, want := range cases {
		if got := terminalFailureClass(reason); got != want {
			t.Errorf("terminalFailureClass(%q) = %q, want %q", reason, got, want)
		}
	}
}

func TestParseTerminalRecoveryDecision(t *testing.T) {
	tests := []struct {
		name   string
		output string
		action string
		reason string
	}{
		{name: "marker json", output: "analysis\nMULTICA_TERMINAL_RECOVERY_DECISION: {\"action\":\"resume\",\"reason\":\"checkpoint valid\"}\n", action: "resume", reason: "checkpoint valid"},
		{name: "marker bare", output: "MULTICA_TERMINAL_RECOVERY_DECISION: blocked need credentials", action: "blocked", reason: "need credentials"},
		{name: "marker invalid json", output: "MULTICA_TERMINAL_RECOVERY_DECISION: {not-json", action: "no_action", reason: "no structured decision emitted"},
		{name: "fenced json", output: "Summary\n```json\n{\"action\":\"escalate\",\"reason\":\"human needed\"}\n```", action: "escalate", reason: "human needed"},
		{name: "whole json", output: "{\"action\":\"no_action\",\"reason\":\"nothing to do\"}", action: "no_action", reason: "nothing to do"},
		{name: "unknown action", output: "MULTICA_TERMINAL_RECOVERY_DECISION: {\"action\":\"retry_all\",\"reason\":\"x\"}", action: "no_action", reason: "no structured decision emitted"},
		{name: "empty", output: "   ", action: "no_action", reason: "no structured decision emitted"},
		{name: "embedded marker in text with uppercase", output: "Decision follows.\nMULTICA_TERMINAL_RECOVERY_DECISION: {\"action\":\"RESUME\",\"reason\":\"ok\"}", action: "resume", reason: "ok"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseTerminalRecoveryDecision(tc.output)
			if got.Action != tc.action || got.Reason != tc.reason {
				t.Fatalf("got %+v, want action=%q reason=%q", got, tc.action, tc.reason)
			}
		})
	}
}

func TestTerminalRecoveryResetAfter(t *testing.T) {
	base := time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC)
	comment := func(authorType, content string, at time.Time) db.Comment {
		return db.Comment{AuthorType: authorType, AuthorID: util.MustParseUUID("30000000-0000-0000-0000-000000000001"), Content: content, CreatedAt: pgtype.Timestamptz{Time: at, Valid: true}}
	}
	if terminalRecoveryResetAfter([]db.Comment{comment("member", "terminal recovery reset: reviewed", base.Add(time.Minute))}, base) != true {
		t.Fatal("member reset marker after escalation was not recognized")
	}
	if terminalRecoveryResetAfter([]db.Comment{comment("member", "terminal recovery reset: reviewed", base.Add(-time.Minute))}, base) != false {
		t.Fatal("reset marker before the terminal task must not reset")
	}
	if terminalRecoveryResetAfter([]db.Comment{comment("system", "terminal recovery reset: should ignore", base.Add(time.Minute))}, base) != false {
		t.Fatal("system-authored reset marker must not count as human confirmation")
	}
	if terminalRecoveryResetAfter([]db.Comment{comment("agent", "确认恢复：已检查产物", base.Add(time.Minute))}, base) != true {
		t.Fatal("agent confirmation in Chinese was not recognized")
	}
	deleted := comment("member", "terminal recovery reset: reviewed", base.Add(time.Minute))
	deleted.DeletedAt = pgtype.Timestamptz{Time: base.Add(2 * time.Minute), Valid: true}
	if terminalRecoveryResetAfter([]db.Comment{deleted}, base) {
		t.Fatal("deleted reset comment must not reset")
	}
}

func TestEvaluateTerminalRecoveryChain(t *testing.T) {
	issueID := "20000000-0000-0000-0000-000000000001"
	agentID := "10000000-0000-0000-0000-000000000001"
	otherAgent := "10000000-0000-0000-0000-000000000002"

	mk := func(id, status, reason string, setup func(*db.AgentTaskQueue)) db.AgentTaskQueue {
		task := testTask(id, agentID, issueID, status, reason)
		if setup != nil {
			setup(&task)
		}
		return task
	}
	lookupFrom := func(tasks ...db.AgentTaskQueue) func(pgtype.UUID) (db.AgentTaskQueue, bool) {
		byID := map[string]db.AgentTaskQueue{}
		for _, task := range tasks {
			byID[util.UUIDToString(task.ID)] = task
		}
		return func(id pgtype.UUID) (db.AgentTaskQueue, bool) {
			task, ok := byID[util.UUIDToString(id)]
			return task, ok
		}
	}

	t.Run("first failure", func(t *testing.T) {
		cur := mk("00000000-0000-0000-0000-000000000101", "failed", "no_progress_timeout", nil)
		chain := evaluateTerminalRecoveryChain(cur, lookupFrom(cur), nil)
		if chain.Consecutive != 1 || len(chain.Prior) != 0 {
			t.Fatalf("chain = %+v, want one consecutive failure", chain)
		}
	})

	t.Run("two same-class via retry", func(t *testing.T) {
		first := mk("00000000-0000-0000-0000-000000000102", "failed", "no_progress_timeout", nil)
		cur := mk("00000000-0000-0000-0000-000000000103", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.RetryOfTaskID = first.ID
		})
		chain := evaluateTerminalRecoveryChain(cur, lookupFrom(cur, first), nil)
		if chain.Consecutive != 2 || len(chain.Prior) != 1 {
			t.Fatalf("chain = %+v, want two consecutive failures", chain)
		}
	})

	t.Run("different failure class resets", func(t *testing.T) {
		first := mk("00000000-0000-0000-0000-000000000104", "failed", "no_progress_timeout", nil)
		cur := mk("00000000-0000-0000-0000-000000000105", "failed", "token_budget_exceeded", func(task *db.AgentTaskQueue) {
			task.RerunOfTaskID = first.ID
		})
		chain := evaluateTerminalRecoveryChain(cur, lookupFrom(cur, first), nil)
		if chain.Consecutive != 1 {
			t.Fatalf("chain = %+v, want count reset to 1", chain)
		}
	})

	t.Run("completed resets", func(t *testing.T) {
		first := mk("00000000-0000-0000-0000-000000000106", "completed", "", nil)
		cur := mk("00000000-0000-0000-0000-000000000107", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.ParentTaskID = first.ID
		})
		chain := evaluateTerminalRecoveryChain(cur, lookupFrom(cur, first), nil)
		if chain.Consecutive != 1 {
			t.Fatalf("chain = %+v, want count reset by completed work", chain)
		}
	})

	t.Run("diagnosis is transparent and resume counts prior failure", func(t *testing.T) {
		original := mk("00000000-0000-0000-0000-000000000108", "failed", "no_progress_timeout", nil)
		diagnosis := mk("00000000-0000-0000-0000-000000000109", "completed", "", func(task *db.AgentTaskQueue) {
			task.TriggerEvidenceKind = pgtype.Text{String: terminalDiagnosisEvidenceKind, Valid: true}
			task.TriggerEvidenceRefID = original.ID
		})
		resume := mk("00000000-0000-0000-0000-00000000010a", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.RerunOfTaskID = original.ID
			task.TriggerEvidenceKind = pgtype.Text{String: terminalContinuationEvidenceKind, Valid: true}
			task.TriggerEvidenceRefID = diagnosis.ID
		})
		chain := evaluateTerminalRecoveryChain(resume, lookupFrom(resume, diagnosis, original), nil)
		if chain.Consecutive != 2 || len(chain.Prior) != 1 || chain.Prior[0].ID != original.ID {
			t.Fatalf("chain = %+v, want original failure counted through transparent diagnosis", chain)
		}
	})

	t.Run("diagnosis completion is not a work failure", func(t *testing.T) {
		original := mk("00000000-0000-0000-0000-00000000010b", "failed", "no_progress_timeout", nil)
		diagnosis := mk("00000000-0000-0000-0000-00000000010c", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.TriggerEvidenceKind = pgtype.Text{String: terminalDiagnosisEvidenceKind, Valid: true}
			task.TriggerEvidenceRefID = original.ID
		})
		chain := evaluateTerminalRecoveryChain(diagnosis, lookupFrom(diagnosis, original), nil)
		if chain.Consecutive != 0 {
			t.Fatalf("chain = %+v, want diagnosis not counted as work failure", chain)
		}
	})

	t.Run("reset confirmation cuts the sequence", func(t *testing.T) {
		first := mk("00000000-0000-0000-0000-00000000010d", "failed", "no_progress_timeout", nil)
		cur := mk("00000000-0000-0000-0000-00000000010e", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.RerunOfTaskID = first.ID
		})
		chain := evaluateTerminalRecoveryChain(cur, lookupFrom(cur, first), func(prev db.AgentTaskQueue) bool {
			return util.UUIDToString(prev.ID) == util.UUIDToString(first.ID)
		})
		if chain.Consecutive != 1 {
			t.Fatalf("chain = %+v, want reset to stop at prior failure", chain)
		}
	})

	t.Run("cycle terminates", func(t *testing.T) {
		first := mk("00000000-0000-0000-0000-00000000010f", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.AgentID = util.MustParseUUID(otherAgent)
		})
		second := mk("00000000-0000-0000-0000-000000000110", "failed", "no_progress_timeout", func(task *db.AgentTaskQueue) {
			task.ParentTaskID = first.ID
		})
		first.ParentTaskID = second.ID
		chain := evaluateTerminalRecoveryChain(second, lookupFrom(second, first), nil)
		if chain.Consecutive != 2 {
			t.Fatalf("chain = %+v, want bounded cycle count", chain)
		}
	})
}

func TestSelectTerminalRecoveryRecipientOrder(t *testing.T) {
	ids := []string{
		"10000000-0000-0000-0000-000000000011",
		"10000000-0000-0000-0000-000000000012",
		"10000000-0000-0000-0000-000000000013",
		"10000000-0000-0000-0000-000000000014",
	}
	candidates := []terminalRecoveryRecipientCandidate{
		{Kind: "agent", ID: util.MustParseUUID(ids[0]), Source: "trigger_comment_agent", Valid: false},
		{Kind: "agent", ID: util.MustParseUUID(ids[1]), Source: "delegated_source_agent", Valid: true},
		{Kind: "agent", ID: util.MustParseUUID(ids[2]), Source: "recovery_chain_coordinator", Valid: true},
		{Kind: "member", ID: util.MustParseUUID(ids[3]), Source: "issue_assignee_member", Valid: true},
	}
	kind, id, source := selectTerminalRecoveryRecipient(candidates)
	if kind != "agent" || id != util.MustParseUUID(ids[1]) || source != "delegated_source_agent" {
		t.Fatalf("selected %s %s %s, want delegated source agent", kind, util.UUIDToString(id), source)
	}
	kind, id, source = selectTerminalRecoveryRecipient(candidates[:1])
	if kind != "none" || id.Valid || source != "no_recipient" {
		t.Fatalf("selected %s %s %s, want no recipient when none eligible", kind, util.UUIDToString(id), source)
	}
	kind, id, source = selectTerminalRecoveryRecipient(candidates[3:])
	if kind != "member" || id != util.MustParseUUID(ids[3]) || source != "issue_assignee_member" {
		t.Fatalf("selected %s %s %s, want member assignee", kind, util.UUIDToString(id), source)
	}
}

func TestTerminalRecoverySnapshotBoundedAndRedacted(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000201", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout")
	task.SessionID = pgtype.Text{String: "session-1", Valid: true}
	task.WorkDir = pgtype.Text{String: "/tmp/work", Valid: true}
	secret := "sk-" + strings.Repeat("z", 32)
	task.Error = pgtype.Text{String: "no progress guard: checkpoint summary " + strings.Repeat("x", 10000) + " " + secret, Valid: true}
	snapshot := terminalRecoverySnapshot(task)
	if len(snapshot) > terminalRecoverySnapshotMaxBytes {
		t.Fatalf("snapshot length = %d, want <= %d", len(snapshot), terminalRecoverySnapshotMaxBytes)
	}
	if snapshot == "" || !strings.Contains(snapshot, "state_writeback:") || !strings.Contains(snapshot, "saved_session=true") {
		t.Fatalf("snapshot missing state summary fields: %q", snapshot[:min(len(snapshot), 200)])
	}
	if strings.Contains(snapshot, secret) {
		t.Fatalf("snapshot leaked secret")
	}
	receipt := formatTerminalRecoveryReceipt(task)
	if !strings.HasPrefix(receipt, terminalRecoveryReceiptPrefix) || len(receipt) > terminalRecoverySnapshotMaxBytes+512 {
		t.Fatalf("receipt invalid prefix/length: %d", len(receipt))
	}
	escalation := formatTerminalRecoveryEscalation(task, 2)
	if !strings.HasPrefix(escalation, terminalRecoveryEscalationPrefix) || !strings.Contains(escalation, terminalRecoveryResetPrefix) || !strings.Contains(escalation, "failure_class=no_progress") {
		t.Fatalf("escalation comment missing marker/class/reset instructions: %q", escalation)
	}
	decision := formatTerminalRecoveryDecision("resume", secret, task, "")
	if len(decision) > 6200 || !strings.HasPrefix(decision, terminalRecoveryDecisionPrefix) {
		t.Fatalf("decision comment invalid prefix/length: %d", len(decision))
	}
	prompt := buildTerminalRecoveryDiagnosisPrompt(task)
	if len(prompt) > terminalRecoveryPromptMaxBytes || !strings.Contains(prompt, terminalRecoveryDecisionMarker) {
		t.Fatalf("diagnosis prompt invalid length/marker: %d", len(prompt))
	}
	resumePrompt := buildTerminalRecoveryResumePrompt(task, testTask("00000000-0000-0000-0000-000000000202", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "completed", ""))
	if len(resumePrompt) > terminalRecoveryPromptMaxBytes || !strings.Contains(resumePrompt, "Continue the original task") {
		t.Fatalf("resume prompt invalid length/content: %d", len(resumePrompt))
	}
}

func TestTerminalRecoveryHumanOwner(t *testing.T) {
	task := testTask("00000000-0000-0000-0000-000000000301", "10000000-0000-0000-0000-000000000001", "20000000-0000-0000-0000-000000000001", "failed", "no_progress_timeout")
	issue := db.Issue{ID: task.IssueID, WorkspaceID: util.MustParseUUID("40000000-0000-0000-0000-000000000001")}
	issue.AssigneeType = pgtype.Text{String: "agent", Valid: true}
	issue.AssigneeID = task.AgentID
	issue.RequesterUserID = util.MustParseUUID("30000000-0000-0000-0000-000000000002")
	if got := terminalRecoveryHumanOwner(issue, task); got != issue.RequesterUserID {
		t.Fatalf("owner = %s, want requester", util.UUIDToString(got))
	}
	issue.AssigneeType = pgtype.Text{String: "member", Valid: true}
	issue.AssigneeID = util.MustParseUUID("30000000-0000-0000-0000-000000000003")
	if got := terminalRecoveryHumanOwner(issue, task); got != issue.AssigneeID {
		t.Fatalf("owner = %s, want member assignee", util.UUIDToString(got))
	}
}

func TestSkipGenericTerminalRecovery(t *testing.T) {
	issueID := util.MustParseUUID("20000000-0000-0000-0000-000000000011")
	agentID := util.MustParseUUID("10000000-0000-0000-0000-000000000011")
	otherAgent := util.MustParseUUID("10000000-0000-0000-0000-000000000012")
	tests := []struct {
		name string
		task db.AgentTaskQueue
		skip bool
	}{
		{name: "ordinary issue failure handled generically", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed"}, skip: false},
		{name: "no issue", task: db.AgentTaskQueue{AgentID: agentID, Status: "failed"}, skip: true},
		{name: "no agent", task: db.AgentTaskQueue{IssueID: issueID, Status: "failed"}, skip: true},
		{name: "delegated failure keeps legacy recovery", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", DelegatedFromTaskID: otherAgent}, skip: true},
		{name: "queued expired before start", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", FailureReason: pgtype.Text{String: "queued_expired", Valid: true}}, skip: true},
		{name: "cancelled delegated task can use generic recovery", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "cancelled", DelegatedFromTaskID: otherAgent}, skip: false},
		{name: "delegated_failure recovery run", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", TriggerEvidenceKind: pgtype.Text{String: "delegated_failure", Valid: true}}, skip: true},
		{name: "autopilot run", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", AutopilotRunID: otherAgent}, skip: true},
		{name: "chat task", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", ChatSessionID: otherAgent}, skip: true},
		{name: "diagnosis run", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", TriggerEvidenceKind: pgtype.Text{String: terminalDiagnosisEvidenceKind, Valid: true}}, skip: false},
		{name: "continuation run", task: db.AgentTaskQueue{IssueID: issueID, AgentID: agentID, Status: "failed", TriggerEvidenceKind: pgtype.Text{String: terminalContinuationEvidenceKind, Valid: true}}, skip: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := skipGenericTerminalRecovery(tc.task); got != tc.skip {
				t.Fatalf("skipGenericTerminalRecovery = %v, want %v", got, tc.skip)
			}
		})
	}
}
