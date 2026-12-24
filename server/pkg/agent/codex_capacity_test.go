package agent

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// TestCodexCapacityReconnectTimeoutIsClassifiedAsCapacity pins the
// duplicate-retry failure: Codex reports an explicit "Selected model is at
// capacity. Please try a different model." inside a retrying reconnect
// notification. The driver bounds the wait with the first-turn watchdog, and
// the resulting timeout must classify as capacity, not retryable
// provider_network, so the platform does not automatically replay the same
// wait.
func TestCodexCapacityReconnectTimeoutIsClassifiedAsCapacity(t *testing.T) {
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
		`echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-capacity"}}}'`+"\n"+
		`read line`+"\n"+
		`echo '{"jsonrpc":"2.0","id":3,"result":{}}'`+"\n"+
		`echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-capacity","turn":{"id":"turn-capacity"}}}'`+"\n"+
		`i=0`+"\n"+
		`while [ $i -lt 20 ]; do`+"\n"+
		`  echo '{"jsonrpc":"2.0","method":"error","params":{"threadId":"thr-capacity","error":{"message":"Reconnecting... 1/5","additionalDetails":"Selected model is at capacity. Please try a different model."},"willRetry":true}}'`+"\n"+
		`  sleep 0.05`+"\n"+
		`  i=$((i+1))`+"\n"+
		`done`+"\n")

	result := executeFakeCodex(t, fakePath, ExecOptions{
		Model:                      "test-model",
		Timeout:                    5 * time.Second,
		SemanticInactivityTimeout:  2 * time.Second,
		FirstTurnNoProgressTimeout: 100 * time.Millisecond,
		ReconnectGrace:             200 * time.Millisecond,
	})
	if result.Status != "timeout" {
		t.Fatalf("expected timeout, got status=%q error=%q", result.Status, result.Error)
	}
	for _, want := range []string{
		"Selected model is at capacity",
		"test-model",
	} {
		if !strings.Contains(result.Error, want) {
			t.Fatalf("expected error to contain %q, got %q", want, result.Error)
		}
	}
	if got := taskfailure.Classify(result.Error); got != taskfailure.ReasonAgentProviderCapacityOrRateLimit {
		t.Fatalf("Classify(%q) = %s, want %s", result.Error, got, taskfailure.ReasonAgentProviderCapacityOrRateLimit)
	}
}
