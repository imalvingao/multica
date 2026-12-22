package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// TestClaudeExecuteEmitsCompactedMessage verifies that a main-thread
// compact_boundary reaches the daemon as MessageCompacted, while a subagent's
// compaction boundary does not.
func TestClaudeExecuteEmitsCompactedMessage(t *testing.T) {
	t.Parallel()
	const sessionID = "sess-compaction"
	events := []json.RawMessage{
		mustMarshal(t, map[string]any{
			"type": "system", "subtype": "compact_boundary", "session_id": sessionID,
		}),
		mustMarshal(t, map[string]any{
			"type": "system", "subtype": "compact_boundary", "session_id": sessionID,
			"parent_tool_use_id": "tool_subagent",
		}),
		mustMarshal(t, map[string]any{
			"type": "system", "subtype": "compact_boundary", "session_id": sessionID,
		}),
	}
	resultEvent := mustMarshal(t, map[string]any{
		"type": "result", "subtype": "success", "is_error": false,
		"result": "done", "model": "claude-sonnet-4-6", "session_id": sessionID,
	})
	backend := claudeUsageFixtureBackend(t, events, resultEvent, false)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "fixture", ExecOptions{Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	compacted := 0
	for message := range session.Messages {
		if message.Type != MessageCompacted {
			continue
		}
		compacted++
		if message.SessionID != sessionID {
			t.Fatalf("compacted session_id = %q, want %q", message.SessionID, sessionID)
		}
	}
	if compacted != 2 {
		t.Fatalf("MessageCompacted count = %d, want 2 main-thread boundaries", compacted)
	}
	if _, ok := <-session.Result; !ok {
		t.Fatal("missing result")
	}
}
