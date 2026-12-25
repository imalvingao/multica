//go:build unix

package agent

import (
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func TestCursorToolResultErrorPropagation(t *testing.T) {
	t.Parallel()
	script := `#!/bin/sh
cat > /dev/null
printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess-err"}'
printf '%s\n' '{"type":"tool_result","tool_id":"call-failed","output":"permission denied","is_error":true}'
printf '%s\n' '{"type":"tool_result","tool_id":"call-ok","output":"done","is_error":false}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"sess-err"}'
`
	fakePath := filepath.Join(t.TempDir(), "cursor-agent")
	writeTestExecutable(t, fakePath, []byte(script))
	backend, err := New("cursor", Config{ExecutablePath: fakePath, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(cursor): %v", err)
	}
	session, err := backend.Execute(t.Context(), "hello", ExecOptions{Timeout: 15 * time.Second})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	gotCh := make(chan map[string]bool, 1)
	go func() { gotCh <- drainToolResultErrorMap(session.Messages) }()
	result := <-session.Result
	if result.Status != "completed" {
		t.Fatalf("status = %q, want completed; error=%q", result.Status, result.Error)
	}
	got := <-gotCh
	if len(got) != 2 || !got["call-failed"] || got["call-ok"] {
		t.Fatalf("cursor tool result errors = %v, want call-failed=true call-ok=false", got)
	}
}
