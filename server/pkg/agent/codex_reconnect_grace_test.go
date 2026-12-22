package agent

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestCodexReconnectGraceClampsToSemanticBackstop(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		semantic   time.Duration
		firstTurn  time.Duration
		configured time.Duration
		want       time.Duration
	}{
		{"disabled", 10 * time.Minute, 60 * time.Second, 0, 0},
		{"negative treated as disabled", 10 * time.Minute, 60 * time.Second, -time.Second, 0},
		{"fits below backstop", 10 * time.Minute, 60 * time.Second, 5 * time.Minute, 5 * time.Minute},
		{"clamped below semantic backstop", 2 * time.Second, 400 * time.Millisecond, 5 * time.Minute, 1200 * time.Millisecond},
		{"no room when first turn already at backstop", 100 * time.Millisecond, 100 * time.Millisecond, 5 * time.Minute, 0},
		{"no semantic cap", 0, 0, 5 * time.Minute, 5 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := codexReconnectGrace(tc.semantic, tc.firstTurn, tc.configured); got != tc.want {
				t.Fatalf("codexReconnectGrace(%s, %s, %s) = %s, want %s",
					tc.semantic, tc.firstTurn, tc.configured, got, tc.want)
			}
		})
	}
}

// TestCodexExecuteFirstTurnReconnectGraceExtendsDeadline verifies a first turn
// that is actively reconnecting gets the configured bounded grace instead of
// failing at the base first-turn deadline.
func TestCodexExecuteFirstTurnReconnectGraceExtendsDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	codexGracefulShutdownTimeoutNanos.Store(int64(100 * time.Millisecond))
	t.Cleanup(func() { codexGracefulShutdownTimeoutNanos.Store(0) })

	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-grace"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-grace","turn":{"id":"turn-grace"}}}'`+"\n"+
		`i=0`+"\n"+
		`while [ $i -lt 20 ]; do`+"\n"+
		`  echo '{"jsonrpc":"2.0","method":"error","params":{"threadId":"thr-grace","error":{"message":"Reconnecting... waiting for network","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}},"additionalDetails":"Connection failed: error sending request"},"willRetry":true}}'`+"\n"+
		`  sleep 0.05`+"\n"+
		`  i=$((i+1))`+"\n"+
		`done`+"\n")

	result := executeFakeCodex(t, fakePath, ExecOptions{
		Timeout:                    5 * time.Second,
		SemanticInactivityTimeout:  2 * time.Second,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
		ReconnectGrace:             300 * time.Millisecond,
	})
	if result.Status != "timeout" {
		t.Fatalf("expected timeout, got status=%q error=%q", result.Status, result.Error)
	}
	for _, want := range []string{
		CodexFirstTurnNoProgressMarker,
		"after 400ms",
		taskfailure.CodexReconnectWitness,
		"last reconnect: Reconnecting... waiting for network",
	} {
		if !strings.Contains(result.Error, want) {
			t.Fatalf("expected error to contain %q, got %q", want, result.Error)
		}
	}
	if got := taskfailure.Classify(result.Error); got != taskfailure.ReasonAgentProviderNetwork {
		t.Fatalf("Classify(reconnect timeout) = %s, want provider_network", got)
	}
}

// TestCodexExecuteFirstTurnReconnectGraceIsFixedFromTurnStart verifies repeated
// reconnects cannot keep extending the first-turn deadline past the one bounded
// grace window.
func TestCodexExecuteFirstTurnReconnectGraceIsFixedFromTurnStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	codexGracefulShutdownTimeoutNanos.Store(int64(100 * time.Millisecond))
	t.Cleanup(func() { codexGracefulShutdownTimeoutNanos.Store(0) })

	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-bounded"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-bounded","turn":{"id":"turn-bounded"}}}'`+"\n"+
		`i=0`+"\n"+
		`while [ $i -lt 100 ]; do`+"\n"+
		`  echo '{"jsonrpc":"2.0","method":"error","params":{"threadId":"thr-bounded","error":{"message":"Reconnecting... waiting for network","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}},"additionalDetails":"Connection failed: error sending request"},"willRetry":true}}'`+"\n"+
		`  sleep 0.05`+"\n"+
		`  i=$((i+1))`+"\n"+
		`done`+"\n")

	start := time.Now()
	result := executeFakeCodex(t, fakePath, ExecOptions{
		Timeout:                    5 * time.Second,
		SemanticInactivityTimeout:  2 * time.Second,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
		ReconnectGrace:             200 * time.Millisecond,
	})
	if result.Status != "timeout" {
		t.Fatalf("expected timeout, got status=%q error=%q", result.Status, result.Error)
	}
	if !strings.Contains(result.Error, "after 300ms") {
		t.Fatalf("expected the fixed 300ms deadline, got %q", result.Error)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("bounded reconnect grace took %s, want well under semantic backstop", elapsed)
	}
}

// TestCodexExecuteFirstTurnRecoversWithinReconnectGrace verifies that a model
// service that becomes reachable inside the grace window lets the turn finish
// instead of failing at the base first-turn deadline.
func TestCodexExecuteFirstTurnRecoversWithinReconnectGrace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}
	codexGracefulShutdownTimeoutNanos.Store(int64(100 * time.Millisecond))
	t.Cleanup(func() { codexGracefulShutdownTimeoutNanos.Store(0) })

	fakePath := writeFakeCodexAppServer(t, ""+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":1,"result":{}}'`+"\n"+
		`read line`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-recover"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-recover","turn":{"id":"turn-recover"}}}'`+"\n"+
		`i=0`+"\n"+
		`while [ $i -lt 5 ]; do`+"\n"+
		`  echo '{"jsonrpc":"2.0","method":"error","params":{"threadId":"thr-recover","error":{"message":"Reconnecting... waiting for network","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":null}},"additionalDetails":"Connection failed: error sending request"},"willRetry":true}}'`+"\n"+
		`  sleep 0.05`+"\n"+
		`  i=$((i+1))`+"\n"+
		`done`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"thr-recover","turnId":"turn-recover","item":{"type":"agentMessage","id":"msg-1","text":"Recovered"}}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"thr-recover","turn":{"id":"turn-recover","status":"completed"}}}'`+"\n")

	result := executeFakeCodex(t, fakePath, ExecOptions{
		Timeout:                    5 * time.Second,
		SemanticInactivityTimeout:  2 * time.Second,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
		ReconnectGrace:             time.Second,
	})
	if result.Status != "completed" || result.Output != "Recovered" {
		t.Fatalf("expected recovery within grace, got status=%q output=%q error=%q",
			result.Status, result.Output, result.Error)
	}
}
