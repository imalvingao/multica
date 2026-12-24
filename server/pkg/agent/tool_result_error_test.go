package agent

import (
	"encoding/json"
	"testing"
)

func drainToolResults(t *testing.T, ch <-chan Message) map[string]bool {
	t.Helper()
	results := make(map[string]bool)
	for msg := range ch {
		if msg.Type != MessageToolResult {
			t.Fatalf("unexpected message type %q", msg.Type)
		}
		results[msg.CallID] = msg.IsError
	}
	if len(results) != 2 {
		t.Fatalf("tool results = %v, want two entries", results)
	}
	return results
}

func TestToolResultIsErrorPropagation(t *testing.T) {
	const userJSON = `{"content":[{"type":"tool_result","tool_use_id":"call-failed","content":"permission denied","is_error":true},{"type":"tool_result","tool_use_id":"call-ok","content":"done"}]}`

	t.Run("claude", func(t *testing.T) {
		ch := make(chan Message, 4)
		var b claudeBackend
		b.handleUser(claudeSDKMessage{Type: "user", Message: json.RawMessage(userJSON)}, ch)
		close(ch)
		got := drainToolResults(t, ch)
		if !got["call-failed"] || got["call-ok"] {
			t.Fatalf("claude tool result errors = %v", got)
		}
	})

	t.Run("codebuddy", func(t *testing.T) {
		ch := make(chan Message, 4)
		var b codebuddyBackend
		b.handleUser(codebuddySDKMessage{Type: "user", Message: json.RawMessage(userJSON)}, ch)
		close(ch)
		got := drainToolResults(t, ch)
		if !got["call-failed"] || got["call-ok"] {
			t.Fatalf("codebuddy tool result errors = %v", got)
		}
	})

	t.Run("amp", func(t *testing.T) {
		ch := make(chan Message, 4)
		var event ampStreamEvent
		if err := json.Unmarshal([]byte(`{"type":"user","message":`+userJSON+`}`), &event); err != nil {
			t.Fatalf("decode amp event: %v", err)
		}
		handleAmpEvent(event, ch, &ampStreamState{})
		close(ch)
		got := drainToolResults(t, ch)
		if !got["call-failed"] || got["call-ok"] {
			t.Fatalf("amp tool result errors = %v", got)
		}
	})

	t.Run("qwen", func(t *testing.T) {
		ch := make(chan Message, 4)
		handleQwenUser(json.RawMessage(userJSON), ch)
		close(ch)
		got := drainToolResults(t, ch)
		if !got["call-failed"] || got["call-ok"] {
			t.Fatalf("qwen tool result errors = %v", got)
		}
	})
}
