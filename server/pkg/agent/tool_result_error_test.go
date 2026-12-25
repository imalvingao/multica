package agent

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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

func drainToolResultErrorMap(ch <-chan Message) map[string]bool {
	got := make(map[string]bool)
	for msg := range ch {
		if msg.Type != MessageToolResult {
			continue
		}
		got[msg.CallID] = msg.IsError
	}
	return got
}

func assertTwoToolResults(t *testing.T, provider string, got map[string]bool) {
	t.Helper()
	if len(got) != 2 {
		t.Fatalf("%s tool results = %v, want two entries", provider, got)
	}
	if !got["call-failed"] || got["call-ok"] {
		t.Fatalf("%s tool result errors = %v, want call-failed=true call-ok=false", provider, got)
	}
}

// TestProviderToolResultFailureSignalCoversKnownFailures extends the error
// propagation contract to every provider that can observe a failed tool
// result. A missing IsError would let the daemon treat a failed or partial
// write as confirmed progress when the file fingerprint changed.
func TestProviderToolResultFailureSignalCoversKnownFailures(t *testing.T) {
	t.Run("dsh", func(t *testing.T) {
		state := &dshRunState{usage: make(map[string]TokenUsage)}
		ch := make(chan Message, 4)
		handleDshFrame(dshFrame{Version: DshProtocolVersion, Type: "tool_result", RequestID: "req", CallID: "call-failed", Name: "write", Output: "permission denied", IsError: true}, "req", ch, state)
		handleDshFrame(dshFrame{Version: DshProtocolVersion, Type: "tool_result", RequestID: "req", CallID: "call-ok", Name: "write", Output: "done"}, "req", ch, state)
		close(ch)
		assertTwoToolResults(t, "dsh", drainToolResultErrorMap(ch))
	})

	t.Run("pi", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("shell-script fixture is POSIX-only")
		}
		script := "#!/bin/sh\n" +
			"cat > /dev/null\n" +
			`printf '%s\n' '{"type":"agent_start"}'` + "\n" +
			`printf '%s\n' '{"type":"tool_execution_start","toolCallId":"call-failed","toolName":"write","args":{}}'` + "\n" +
			`printf '%s\n' '{"type":"tool_execution_end","toolCallId":"call-failed","toolName":"write","result":"permission denied","isError":true}'` + "\n" +
			`printf '%s\n' '{"type":"tool_execution_start","toolCallId":"call-ok","toolName":"write","args":{}}'` + "\n" +
			`printf '%s\n' '{"type":"tool_execution_end","toolCallId":"call-ok","toolName":"write","result":"done","isError":false}'` + "\n" +
			`printf '%s\n' '{"type":"turn_start"}'` + "\n" +
			`printf '%s\n' '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"done"}}'` + "\n" +
			`printf '%s\n' '{"type":"turn_end","message":{"role":"assistant","model":"test"}}'` + "\n"
		backend := newPiTestBackend(t, script, 0)
		session, err := backend.Execute(context.Background(), "prompt-ignored", ExecOptions{
			Timeout:         15 * time.Second,
			ResumeSessionID: filepath.Join(t.TempDir(), "session.jsonl"),
		})
		if err != nil {
			t.Fatalf("execute pi: %v", err)
		}
		gotCh := make(chan map[string]bool, 1)
		go func() { gotCh <- drainToolResultErrorMap(session.Messages) }()
		_ = waitPiResult(t, session, 20*time.Second)
		assertTwoToolResults(t, "pi", <-gotCh)
	})

	t.Run("opencode", func(t *testing.T) {
		b := &opencodeBackend{}
		ch := make(chan Message, 4)
		b.handleToolUseEvent(opencodeEvent{Part: opencodeEventPart{Tool: "write", CallID: "call-failed", State: &opencodeToolState{Status: "error", Error: "permission denied"}}}, ch)
		b.handleToolUseEvent(opencodeEvent{Part: opencodeEventPart{Tool: "write", CallID: "call-ok", State: &opencodeToolState{Status: "completed", Output: "done"}}}, ch)
		close(ch)
		assertTwoToolResults(t, "opencode", drainToolResultErrorMap(ch))
	})

	t.Run("codearts", func(t *testing.T) {
		b := &codeartsBackend{}
		ch := make(chan Message, 4)
		b.handleToolUseEvent(codeartsEvent{Part: codeartsEventPart{Tool: "write", CallID: "call-failed", State: &codeartsToolState{Status: "error", Error: "permission denied"}}}, ch)
		b.handleToolUseEvent(codeartsEvent{Part: codeartsEventPart{Tool: "write", CallID: "call-ok", State: &codeartsToolState{Status: "completed", Output: "done"}}}, ch)
		close(ch)
		assertTwoToolResults(t, "codearts", drainToolResultErrorMap(ch))
	})

	t.Run("deveco", func(t *testing.T) {
		b := &devecoBackend{}
		ch := make(chan Message, 4)
		b.handleToolUseEvent(devecoEvent{Part: devecoEventPart{Tool: "write", CallID: "call-failed", State: &devecoToolState{Status: "error", Error: "permission denied"}}}, ch)
		b.handleToolUseEvent(devecoEvent{Part: devecoEventPart{Tool: "write", CallID: "call-ok", State: &devecoToolState{Status: "completed", Output: "done"}}}, ch)
		close(ch)
		assertTwoToolResults(t, "deveco", drainToolResultErrorMap(ch))
	})

	t.Run("droid", func(t *testing.T) {
		ch := make(chan Message, 4)
		state := &droidStreamState{}
		handleDroidEvent(droidStreamEvent{Type: "tool_result", ID: "call-failed", IsError: true, Error: json.RawMessage(`"permission denied"`)}, ch, state)
		handleDroidEvent(droidStreamEvent{Type: "tool_result", ID: "call-ok", Value: json.RawMessage(`"done"`)}, ch, state)
		close(ch)
		assertTwoToolResults(t, "droid", drainToolResultErrorMap(ch))
	})

	t.Run("copilot", func(t *testing.T) {
		st := newCopilotEventState("copilot", false)
		var msgs []Message
		for _, raw := range []string{
			`{"type":"tool.execution_complete","data":{"toolCallId":"call-failed","success":false,"error":{"message":"permission denied"}}}`,
			`{"type":"tool.execution_complete","data":{"toolCallId":"call-ok","success":true,"result":{"content":"done"}}}`,
		} {
			var evt copilotEvent
			if err := json.Unmarshal([]byte(raw), &evt); err != nil {
				t.Fatalf("decode copilot event: %v", err)
			}
			msgs = append(msgs, handleCopilotEvent(evt, st)...)
		}
		ch := make(chan Message, len(msgs))
		for _, msg := range msgs {
			ch <- msg
		}
		close(ch)
		assertTwoToolResults(t, "copilot", drainToolResultErrorMap(ch))
	})

	t.Run("zcode", func(t *testing.T) {
		got := make(map[string]bool)
		for _, payload := range []string{
			`{"kind":"error","toolCallId":"call-failed","toolName":"write","error":{"message":"permission denied"}}`,
			`{"kind":"result","toolCallId":"call-ok","toolName":"write","result":{"content":"done"}}`,
		} {
			msg, ok := zcodeEventToMessage(zcodeSessionEvent{Type: "tool.updated", Payload: json.RawMessage(payload)})
			if !ok {
				t.Fatalf("zcode payload %s produced no message", payload)
			}
			got[msg.CallID] = msg.IsError
		}
		assertTwoToolResults(t, "zcode", got)
	})

	t.Run("antigravity", func(t *testing.T) {
		states := make(map[int]antigravityToolState)
		var got []Message
		for _, raw := range []string{
			`{"step_index":0,"state":"ERROR","step_type":"tool","tool_name":"write","tool_info":{"error":{"type":"TOOL_ERROR","message":"permission denied"}}}`,
			`{"step_index":1,"state":"DONE","step_type":"tool","tool_name":"write","tool_info":{"output":"done"}}`,
		} {
			var step antigravityStreamStepUpdate
			if err := json.Unmarshal([]byte(raw), &step); err != nil {
				t.Fatalf("decode antigravity step: %v", err)
			}
			got = append(got, antigravityToolMessages(&step, states)...)
		}
		results := make(map[string]bool)
		for _, msg := range got {
			if msg.Type == MessageToolResult {
				results[msg.CallID] = msg.IsError
			}
		}
		if len(results) != 2 || !results["agy-step-0"] || results["agy-step-1"] {
			t.Fatalf("antigravity tool result errors = %v, want agy-step-0=true agy-step-1=false", results)
		}
	})
}
