package agent

import (
	"reflect"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestCodexClientReportsLiveUsageSnapshots(t *testing.T) {
	t.Parallel()

	c := &codexClient{}
	c.attachTurnHooks(codexTurnHooks{usageModel: "gpt-test", onUsage: func(usage map[string]TokenUsage) {
		t.Errorf("unexpected usage before any helper installed a sink: %v", usage)
	}})
	// attachTurnHooks clears active turn state, so establish the turn after
	// installing the hooks.
	c.setActiveTurnID("turn-current")

	var snapshots []map[string]TokenUsage
	c.usageMu.Lock()
	c.onUsage = func(usage map[string]TokenUsage) {
		snapshots = append(snapshots, usage)
	}
	c.usageMu.Unlock()

	c.updateThreadTokenUsage(codexThreadTokenUsageParams(
		"thread-1", "turn-current",
		map[string]any{"inputTokens": float64(100), "cachedInputTokens": float64(30), "outputTokens": float64(10)},
		map[string]any{"inputTokens": float64(100), "cachedInputTokens": float64(30), "outputTokens": float64(10)},
	))
	c.updateThreadTokenUsage(codexThreadTokenUsageParams(
		"thread-1", "turn-current",
		map[string]any{"inputTokens": float64(160), "cachedInputTokens": float64(50), "outputTokens": float64(30)},
		map[string]any{"inputTokens": float64(160), "cachedInputTokens": float64(50), "outputTokens": float64(30)},
	))
	// Duplicate delivery is idempotent and must not emit another snapshot.
	c.updateThreadTokenUsage(codexThreadTokenUsageParams(
		"thread-1", "turn-current",
		map[string]any{"inputTokens": float64(160), "cachedInputTokens": float64(50), "outputTokens": float64(30)},
		map[string]any{"inputTokens": float64(160), "cachedInputTokens": float64(50), "outputTokens": float64(30)},
	))

	want := []map[string]TokenUsage{
		{"gpt-test": {InputTokens: 70, OutputTokens: 10, CacheReadTokens: 30}},
		{"gpt-test": {InputTokens: 110, OutputTokens: 30, CacheReadTokens: 50}},
	}
	if !reflect.DeepEqual(snapshots, want) {
		t.Fatalf("live usage snapshots = %#v, want %#v", snapshots, want)
	}

	// Legacy codex/event usage maps report cumulative snapshots too.
	c.extractUsageFromMap(map[string]any{"usage": map[string]any{
		"input_tokens": float64(20), "cached_input_tokens": float64(5), "output_tokens": float64(4),
	}})
	if len(snapshots) != 3 {
		t.Fatalf("snapshots after legacy usage = %d, want 3", len(snapshots))
	}
	if got := snapshots[2]["gpt-test"]; got != (TokenUsage{InputTokens: 125, OutputTokens: 34, CacheReadTokens: 55}) {
		t.Fatalf("legacy live usage = %+v, want accumulated cumulative usage", got)
	}

	c.detachTurnHooks()
	c.updateThreadTokenUsage(codexThreadTokenUsageParams(
		"thread-1", "turn-current",
		map[string]any{"inputTokens": float64(999), "outputTokens": float64(99)},
		map[string]any{"inputTokens": float64(999), "outputTokens": float64(99)},
	))
	if len(snapshots) != 3 {
		t.Fatalf("detached hooks still reported usage: %d snapshots", len(snapshots))
	}
}

func TestCodexExecuteReportsOnUsageEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-live"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-live","turn":{"id":"turn-live"}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"thread/tokenUsage/updated","params":{"threadId":"thr-live","turnId":"turn-live","tokenUsage":{"total":{"inputTokens":100,"cachedInputTokens":20,"outputTokens":10},"last":{"inputTokens":100,"cachedInputTokens":20,"outputTokens":10}}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-live","turnId":"turn-live","item":{"type":"agentMessage","id":"msg-1","text":"Done"}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-live","turn":{"id":"turn-live","status":"completed"}}}'`+"\n")

	var mu sync.Mutex
	var snapshots []map[string]TokenUsage
	result := executeFakeCodex(t, fakePath, ExecOptions{
		Timeout: 5 * time.Second,
		Model:   "gpt-test",
		OnUsage: func(usage map[string]TokenUsage) {
			mu.Lock()
			defer mu.Unlock()
			copied := make(map[string]TokenUsage, len(usage))
			for model, value := range usage {
				copied[model] = value
			}
			snapshots = append(snapshots, copied)
		},
	})
	if result.Status != "completed" {
		t.Fatalf("status = %q, want completed: %s", result.Status, result.Error)
	}
	want := TokenUsage{InputTokens: 80, OutputTokens: 10, CacheReadTokens: 20}
	mu.Lock()
	defer mu.Unlock()
	if len(snapshots) == 0 || snapshots[len(snapshots)-1]["gpt-test"] != want {
		t.Fatalf("OnUsage snapshots = %#v, want a final snapshot for gpt-test %+v", snapshots, want)
	}
	if !reflect.DeepEqual(result.Usage, map[string]TokenUsage{"gpt-test": want}) {
		t.Fatalf("terminal usage = %#v, want live snapshot key/values %+v", result.Usage, want)
	}
}

func TestCodexExecuteIgnoresMaxTurnsWithoutProtocolField(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	// The app-server has no max_turns field on thread/start or turn/start. A
	// request carrying one despite that contract fails the fixture.
	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`case "$line" in *max_turns*|*maxTurns*) exit 7;; esac`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`case "$line" in *max_turns*|*maxTurns*) exit 7;; esac`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-turns"}}}'`+"\n"+
		`read line`+"\n"+
		`case "$line" in *max_turns*|*maxTurns*) exit 7;; esac`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-turns","turn":{"id":"turn-turns"}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-turns","turnId":"turn-turns","item":{"type":"agentMessage","id":"msg-1","text":"Done"}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-turns","turn":{"id":"turn-turns","status":"completed"}}}'`+"\n")

	result := executeFakeCodex(t, fakePath, ExecOptions{
		Timeout:  5 * time.Second,
		MaxTurns: 25,
	})
	if result.Status != "completed" {
		t.Fatalf("status = %q, error = %q, want completed despite MaxTurns", result.Status, result.Error)
	}
}
