package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// A Claude Code build can end a turn with an empty error result while writing
// its real diagnostic to stderr:
//
//	[claude-code:unrecognized_model] {"model":"...","query_source":"sdk"}
//
// The backend must keep that stderr diagnostic on the failure and the shared
// classifier must label it as a model-unavailable failure instead of the
// catchall unknown bucket.
func TestClaudeExecuteUnrecognizedModelIsClassified(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fixture is POSIX-only")
	}

	fakePath := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\n" +
		"IFS= read -r _\n" +
		`echo '[claude-code:unrecognized_model] {"model":"example/test-model","query_source":"sdk"}' >&2` + "\n" +
		`echo '{"type":"result","subtype":"error","is_error":true,"session_id":"sess-unrecognized","result":""}'` + "\n"
	writeTestExecutable(t, fakePath, []byte(script))

	backend, err := New("claude", Config{
		ExecutablePath: fakePath,
		Env:            map[string]string{"IS_SANDBOX": "1"},
		Logger:         slog.Default(),
	})
	if err != nil {
		t.Fatalf("new claude backend: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "prompt", ExecOptions{
		Model:   "example/test-model",
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	go func() {
		for range session.Messages {
		}
	}()

	select {
	case result, ok := <-session.Result:
		if !ok {
			t.Fatal("result channel closed without a value")
		}
		if result.Status != "failed" {
			t.Fatalf("expected status=failed, got %q (error=%q)", result.Status, result.Error)
		}
		if !strings.Contains(result.Error, "unrecognized_model") {
			t.Fatalf("expected stderr diagnostic in error, got %q", result.Error)
		}
		if got := taskfailure.Classify(result.Error); got != taskfailure.ReasonAgentModelNotFoundOrUnavailable {
			t.Fatalf("Classify(%q) = %s, want %s", result.Error, got, taskfailure.ReasonAgentModelNotFoundOrUnavailable)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for result")
	}
}
