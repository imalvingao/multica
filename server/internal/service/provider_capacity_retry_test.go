package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// An explicit model capacity rejection is deterministic for the configured
// model: replaying the same request re-pays the same wait. Older daemons report
// it as provider_network (a retryable bucket), so the server must relabel it
// before computing retry eligibility.
func TestModelCapacityReconnectTimeoutIsNotRetried(t *testing.T) {
	t.Parallel()
	const raw = `codex app-server no progress timeout after 6m0s: Codex kept reconnecting to the model service and made no progress (last reconnect: Reconnecting... 1/5; Selected model is at capacity. Please try a different model.; codex_version="codex-cli 0.0.0-test"; thread_id="thr-1"; turn_id="turn-1"; model="test-model"); codex stderr: reconnect`
	for _, reported := range []string{
		"",
		string(taskfailure.ReasonAgentProviderNetwork),
		string(taskfailure.ReasonAgentProcessFailure),
		string(taskfailure.ReasonAgentUnknown),
		string(taskfailure.ReasonAgentTimeout),
		string(taskfailure.ReasonTimeout),
		"codex_semantic_inactivity",
		"agent_error",
	} {
		t.Run("reported="+reported, func(t *testing.T) {
			reason := reported
			if reason == "" {
				reason = taskfailure.Classify(raw).String()
			}
			reason = taskfailure.NormalizeDaemonReason(reason, raw).String()
			if reason != taskfailure.ReasonAgentProviderCapacityOrRateLimit.String() {
				t.Fatalf("resolved reason = %q, want %q", reason, taskfailure.ReasonAgentProviderCapacityOrRateLimit)
			}
			task := db.AgentTaskQueue{
				Attempt: 1, MaxAttempts: 2,
				IssueID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
			}
			if retryEligible(reason, task) {
				t.Fatal("explicit model capacity rejection must not be retried")
			}
			if got := retryAttemptCeiling(reason, task.MaxAttempts); got != task.MaxAttempts {
				t.Errorf("retryAttemptCeiling = %d, want %d", got, task.MaxAttempts)
			}
		})
	}
}

// Claude Code reports an unrecognized model as an empty error result plus a
// stderr diagnostic. Older daemons leave it in the catchall bucket; the server
// should relabel it as model-unavailable and keep it off the retry allowlist.
func TestClaudeUnrecognizedModelIsNotRetried(t *testing.T) {
	t.Parallel()
	const raw = `claude returned an error result without details; claude stderr: [claude-code:unrecognized_model] {"model":"example/test-model","query_source":"sdk"}`
	for _, reported := range []string{
		"",
		string(taskfailure.ReasonAgentUnknown),
		string(taskfailure.ReasonAgentProcessFailure),
		"agent_error",
	} {
		t.Run("reported="+reported, func(t *testing.T) {
			reason := reported
			if reason == "" {
				reason = taskfailure.Classify(raw).String()
			}
			reason = taskfailure.NormalizeDaemonReason(reason, raw).String()
			if reason != taskfailure.ReasonAgentModelNotFoundOrUnavailable.String() {
				t.Fatalf("resolved reason = %q, want %q", reason, taskfailure.ReasonAgentModelNotFoundOrUnavailable)
			}
			task := db.AgentTaskQueue{
				Attempt: 1, MaxAttempts: 2,
				IssueID: pgtype.UUID{Bytes: [16]byte{1}, Valid: true},
			}
			if retryEligible(reason, task) {
				t.Fatal("unrecognized model must not be retried")
			}
		})
	}
}
