package agent

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// These in-process fixture modes are re-executed test binaries. They keep the
// post-response timing inside one Go process instead of spawning shell `sleep`
// children, so the shortened test windows retain a deterministic margin over
// the fixture event interval without weakening the backend assertions.
const (
	acpLateFixtureEnv  = "MULTICA_TEST_ACP_LATE_FIXTURE"
	codexFakeServerEnv = "MULTICA_TEST_CODEX_FAKE_SERVER"
	codexFakeMarkerEnv = "MULTICA_TEST_CODEX_FAKE_MARKER"
)

// acpLateFixtureDelay matches the real ACP agents that emit a trailing
// notification shortly after session/prompt returns. TestMain shortens the
// 250ms production quiet window to 200ms, leaving a 175ms scheduler margin.
const acpLateFixtureDelay = 25 * time.Millisecond

type fixtureRPCRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func writeFixtureRPCResult(w io.Writer, id json.RawMessage, resultJSON string) {
	idText := strings.TrimSpace(string(id))
	if idText == "" {
		idText = "null"
	}
	fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", idText, resultJSON)
}

func writeFixtureRPCError(w io.Writer, id json.RawMessage, code int, message string) {
	idText := strings.TrimSpace(string(id))
	if idText == "" {
		idText = "null"
	}
	payload, _ := json.Marshal(message)
	fmt.Fprintf(w, "{\"jsonrpc\":\"2.0\",\"id\":%s,\"error\":{\"code\":%d,\"message\":%s}}\n", idText, code, payload)
}

func writeFixtureLine(w io.Writer, line string) {
	fmt.Fprintln(w, line)
}

func testBinaryPath(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func runFakeACPLateFixture(mode string) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req fixtureRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			writeFixtureRPCResult(os.Stdout, req.ID, acpLateInitializeResult(mode))
		case "authenticate":
			writeFixtureRPCResult(os.Stdout, req.ID, "{}")
		case "session/new":
			writeFixtureRPCResult(os.Stdout, req.ID, acpLateSessionResult(mode))
		case "session/load", "session/set_model", "session/set_config_option":
			writeFixtureRPCResult(os.Stdout, req.ID, "{}")
		case "session/prompt":
			acpLatePrompt(os.Stdout, mode, req.ID)
			return
		default:
			writeFixtureRPCError(os.Stdout, req.ID, -32601, "method not found")
		}
	}
}

func acpLateInitializeResult(mode string) string {
	switch mode {
	case "grok":
		return `{"protocolVersion":1,"authMethods":[{"id":"cached_token","name":"Cached login"}],"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true,"sse":true}}}`
	case "kimi":
		return `{"protocolVersion":1,"agentCapabilities":{}}`
	case "kiro":
		return `{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`
	case "qoder":
		return `{"protocolVersion":1,"agentCapabilities":{}}`
	case "traecli":
		return `{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"mcpCapabilities":{"http":true,"sse":true}}}`
	default:
		return `{"protocolVersion":1,"agentCapabilities":{}}`
	}
}

func acpLateSessionResult(mode string) string {
	switch mode {
	case "grok":
		return `{"sessionId":"ses_new","models":{"availableModels":[{"modelId":"grok-4.6","name":"Grok 4.6"},{"modelId":"grok-4.5","name":"Grok 4.5"}],"currentModelId":"grok-4.6"}}`
	case "kimi":
		return `{"sessionId":"ses_fake"}`
	case "kiro":
		return `{"sessionId":"ses_new","models":{"currentModelId":"auto","availableModels":[{"modelId":"auto","name":"auto"}]}}`
	case "qoder":
		return `{"sessionId":"ses_fake"}`
	case "traecli":
		return `{"sessionId":"ses_new","models":{"availableModels":[{"modelId":"Doubao-Seed-2.1-Pro","name":"Doubao-Seed-2.1-Pro","description":""},{"modelId":"GLM-5.2","name":"GLM-5.2","description":""}]}}`
	default:
		return `{"sessionId":"ses_fake"}`
	}
}

func acpLatePrompt(w io.Writer, mode string, id json.RawMessage) {
	switch mode {
	case "grok":
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking about it"}}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","name":"Shell","status":"pending","parameters":{"command":"echo hi"}}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","name":"Shell","output":"hi\\n"}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pong"}}}}`)
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn"}`)
		time.Sleep(acpLateFixtureDelay)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" tail"}}}}`)
	case "kimi":
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fake","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pong"}}}}`)
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn"}`)
		time.Sleep(acpLateFixtureDelay)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fake","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" tail"}}}}`)
	case "kiro":
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_loaded","update":{"type":"ToolCallUpdate","toolCallId":"tc-current","status":"completed","name":"Shell","parameters":{"command":"echo current"},"output":"current tool output\n"}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_loaded","update":{"type":"AgentMessageChunk","content":{"type":"text","text":"loaded"}}}}`)
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn","usage":{"inputTokens":2,"outputTokens":1,"cacheReadTokens":7,"cacheWriteTokens":3,"costUsdTicks":900}}`)
		time.Sleep(acpLateFixtureDelay)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_loaded","update":{"type":"AgentMessageChunk","content":{"type":"text","text":" tail"}}}}`)
	case "qoder":
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_fake","update":{"type":"AgentMessageChunk","content":{"type":"text","text":"ok"}}}}`)
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn","usage":{"inputTokens":1,"outputTokens":2}}`)
		time.Sleep(acpLateFixtureDelay)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_fake","update":{"type":"AgentMessageChunk","content":{"type":"text","text":" tail"}}}}`)
	case "traecli":
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking about it"}}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call","toolCallId":"tc-1","name":"Shell","status":"pending","parameters":{"command":"echo hi"}}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"tool_call_update","toolCallId":"tc-1","status":"completed","name":"Shell","output":"hi\\n"}}}`)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"pong"}}}}`)
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn","usage":{"inputTokens":17,"outputTokens":5,"cachedReadTokens":3,"cachedWriteTokens":2,"costUsdTicks":900}}`)
		time.Sleep(acpLateFixtureDelay)
		writeFixtureLine(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":" tail"}}}}`)
	default:
		writeFixtureRPCResult(w, id, `{"stopReason":"end_turn"}`)
	}
}

func runFakeCodexTestAppServer(mode, markerPath string) {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	threadID := map[string]string{
		"legacy":     "thr-legacy",
		"continuous": "thr-progress",
		"delta":      "thr-delta",
		"interrupt":  "thr-near-deadline",
	}[mode]
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req fixtureRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			writeFixtureRPCResult(os.Stdout, req.ID, `{}`)
		case "thread/start":
			writeFixtureRPCResult(os.Stdout, req.ID, fmt.Sprintf(`{"thread":{"id":%q}}`, threadID))
		case "turn/start":
			writeFixtureRPCResult(os.Stdout, req.ID, `{}`)
			switch mode {
			case "legacy":
				runFakeCodexLegacyScenario(os.Stdout)
				return
			case "continuous":
				runFakeCodexContinuousScenario(os.Stdout)
				return
			case "delta":
				runFakeCodexDeltaScenario(os.Stdout)
				return
			case "interrupt":
				writeFixtureLine(os.Stdout, `{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-near-deadline","turn":{"id":"turn-near-deadline"}}}`)
				if markerPath != "" {
					_ = os.WriteFile(markerPath, []byte("ready\n"), 0o644)
				}
			}
		case "turn/interrupt":
			// The test asserts the backend waits for this near-deadline
			// authoritative completion instead of killing the app-server as
			// soon as cancellation arrives.
			time.Sleep(350 * time.Millisecond)
			writeFixtureRPCResult(os.Stdout, req.ID, `{}`)
			writeFixtureLine(os.Stdout, `{"jsonrpc":"2.0","method":"thread/tokenUsage/updated","params":{"threadId":"thr-near-deadline","turnId":"turn-near-deadline","tokenUsage":{"total":{"inputTokens":12,"cachedInputTokens":2,"outputTokens":3,"reasoningOutputTokens":0,"totalTokens":15},"last":{"inputTokens":12,"cachedInputTokens":2,"outputTokens":3,"reasoningOutputTokens":0,"totalTokens":15},"modelContextWindow":200000}}}`)
			writeFixtureLine(os.Stdout, `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-near-deadline","turn":{"id":"turn-near-deadline","status":"interrupted"}}}`)
			return
		default:
			writeFixtureRPCError(os.Stdout, req.ID, -32601, "method not found")
		}
	}
}

func runFakeCodexLegacyScenario(w io.Writer) {
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"codex/event","params":{"msg":{"type":"task_started"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"codex/event","params":{"msg":{"type":"agent_message","message":"legacy alive"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"codex/event","params":{"msg":{"type":"agent_message","message":"legacy alive"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"codex/event","params":{"msg":{"type":"agent_message","message":"legacy alive"}}}`)
	time.Sleep(300 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"codex/event","params":{"msg":{"type":"task_complete"}}}`)
}

func runFakeCodexContinuousScenario(w io.Writer) {
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-progress","turn":{"id":"turn-progress"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-progress","item":{"type":"agentMessage","id":"msg-1","text":"still working"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-progress","item":{"type":"commandExecution","id":"cmd-1","aggregatedOutput":"ok"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-progress","item":{"type":"commandExecution","id":"cmd-2","aggregatedOutput":"ok"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-progress","item":{"type":"commandExecution","id":"cmd-3","aggregatedOutput":"ok"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-progress","turn":{"id":"turn-progress","status":"completed"}}}`)
}

func runFakeCodexDeltaScenario(w io.Writer) {
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-delta","turn":{"id":"turn-delta"}}}`)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/commandExecution/outputDelta","params":{"threadId":"thr-delta","item":{"type":"commandExecution","id":"cmd-1"},"delta":"line 1\n"}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/agentMessage/delta","params":{"threadId":"thr-delta","turnId":"turn-delta","itemId":"msg-1","delta":"thinking"}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/fileChange/outputDelta","params":{"threadId":"thr-delta","item":{"type":"fileChange","id":"patch-1"},"delta":"patched"}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/mcpToolCall/progress","params":{"threadId":"thr-delta","item":{"type":"mcpToolCall","id":"mcp-1"},"progress":{"message":"still running"}}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/commandExecution/outputDelta","params":{"threadId":"thr-delta","item":{"type":"commandExecution","id":"cmd-2"},"delta":"line 2\n"}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"item/agentMessage/delta","params":{"threadId":"thr-delta","turnId":"turn-delta","itemId":"msg-2","delta":"more"}}`)
	time.Sleep(150 * time.Millisecond)
	writeFixtureLine(w, `{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-delta","turn":{"id":"turn-delta","status":"completed"}}}`)
}
