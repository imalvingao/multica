package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// fakeHangingRuntimeScript returns a minimal POSIX CLI fixture for provider
// that completes its handshake, reports that a turn is in flight, and then
// blocks without making progress until the daemon cancels it.
func fakeHangingRuntimeScript(provider string) string {
	version := "1.0.0"
	var body strings.Builder
	switch provider {
	case "codex":
		version = "0.179.0"
		body.WriteString(`
read line
echo '{"jsonrpc":"2.0","id":1,"result":{}}'
read line
read line
echo '{"jsonrpc":"2.0","id":2,"result":{"thread":{"id":"thr-hang"}}}'
read line
echo '{"jsonrpc":"2.0","id":3,"result":{}}'
echo '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"thr-hang","turn":{"id":"turn-hang"}}}'
echo '{"jsonrpc":"2.0","method":"item/started","params":{"threadId":"thr-hang","turnId":"turn-hang","item":{"type":"reasoning","id":"reason-1"}}}'
sleep 30
`)
	case "codebuddy":
		version = "2.191.3"
		body.WriteString(`
IFS= read -r _
printf '%s\n' '{"type":"system","subtype":"init","session_id":"cb-hang"}'
printf '%s\n' '{"type":"assistant","message":{"id":"msg_hang","role":"assistant","model":"test-model","usage":{"input_tokens":10,"output_tokens":1},"content":[{"type":"text","text":"working without writing files"}]}}'
sleep 30
`)
	case "dsh":
		body.WriteString(`
printf '%s\n' '{"v":1,"type":"ready","runtime":"dsh","plugin_version":"test","capabilities":{}}'
IFS= read -r command
printf '%s\n' '{"v":1,"type":"session","request_id":"test-task","session_id":"dsh-hang","resumed":false}'
sleep 30
`)
	}
	return "#!/bin/sh\n" +
		`if [ "$1" = "--version" ]; then echo "` + version + `"; exit 0; fi` + "\n" +
		body.String()
}

// fakeCompletingRuntimeScript returns a minimal POSIX CLI fixture for provider
// that runs its normal startup handshake, completes one turn, and reports
// usage. It fails when the launch arguments drift from the driver contract.
func fakeCompletingRuntimeScript(provider string) string {
	version := "1.0.0"
	var body strings.Builder
	switch provider {
	case "codex":
		version = "0.179.0"
		body.WriteString(`
if [ "$1" != "app-server" ] || [ "$2" != "--listen" ] || [ "$3" != "stdio://" ]; then exit 8; fi
thread=""
while IFS= read -r line; do
  [ -z "$line" ] && continue
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9][0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"userAgent":"codex-test"}}\n' "$id"
      ;;
    *'"method":"thread/start"'*)
      thread="thr-ok"
      if [ -n "$CODEX_HOME" ]; then
        mkdir -p "$CODEX_HOME/sessions/2026/12/23"
        printf '{}\n' > "$CODEX_HOME/sessions/2026/12/23/rollout-2026-12-23T00-00-00-${thread}.jsonl"
      fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"thread":{"id":"%s"}}}\n' "$id" "$thread"
      ;;
    *'"method":"turn/start"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"turn":{"id":"turn-ok"}}}\n' "$id"
      printf '{"jsonrpc":"2.0","method":"turn/started","params":{"threadId":"%s","turn":{"id":"turn-ok"}}}\n' "$thread"
      printf '{"jsonrpc":"2.0","method":"item/completed","params":{"threadId":"%s","item":{"id":"msg-ok","type":"agentMessage","text":"Codex ready"}}}\n' "$thread"
      printf '{"jsonrpc":"2.0","method":"turn/completed","params":{"threadId":"%s","turn":{"id":"turn-ok","status":"completed","usage":{"input_tokens":12,"cached_input_tokens":2,"output_tokens":3}}}}\n' "$thread"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`)
	case "codebuddy":
		version = "2.191.3"
		body.WriteString(`
case " $* " in *" --max-turns 400 "*) ;; *) exit 8 ;; esac
IFS= read -r _
printf '%s\n' '{"type":"system","subtype":"init","session_id":"cb-ok"}'
printf '%s\n' '{"type":"assistant","message":{"id":"msg_ok","role":"assistant","model":"test-model","usage":{"input_tokens":10,"output_tokens":2},"content":[{"type":"text","text":"CodeBuddy ready"}]}}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"cb-ok","result":"CodeBuddy ready","modelUsage":{"test-model":{"inputTokens":10,"outputTokens":2}}}'
`)
	case "dsh":
		body.WriteString(`
if [ "$1" != "--profile" ] || [ "$2" != "multica" ] || [ "$3" != "--stdio" ]; then exit 8; fi
printf '%s\n' '{"v":1,"type":"ready","runtime":"dsh","plugin_version":"test","capabilities":{}}'
IFS= read -r command
case "$command" in *'"type":"execute"'*) ;; *) exit 8 ;; esac
printf '%s\n' '{"v":1,"type":"session","request_id":"test-task","session_id":"dsh-ok","resumed":false}'
printf '%s\n' '{"v":1,"type":"text","request_id":"test-task","content":"DSH ready"}'
printf '%s\n' '{"v":1,"type":"usage","request_id":"test-task","provider":"test-provider","model":"test-model","input_tokens":12,"output_tokens":3,"cache_read_tokens":2}'
printf '%s\n' '{"v":1,"type":"result","request_id":"test-task","status":"completed","session_id":"dsh-ok","output":"DSH ready","resume_rejected":false}'
`)
	}
	return "#!/bin/sh\n" +
		`if [ "$1" = "--version" ]; then echo "` + version + `"; exit 0; fi` + "\n" +
		body.String()
}

func TestNonClaudeRuntimeNormalCompletion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}

	wantOutput := map[string]string{
		"codex":     "Codex ready",
		"codebuddy": "CodeBuddy ready",
		"dsh":       "DSH ready",
	}
	wantSession := map[string]string{
		"codex":     "thr-ok",
		"codebuddy": "cb-ok",
		"dsh":       "dsh-ok",
	}
	for _, provider := range []string{"codex", "codebuddy", "dsh"} {
		provider := provider
		t.Run(provider, func(t *testing.T) {
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			fake := filepath.Join(t.TempDir(), provider)
			writeTestExecutable(t, fake, []byte(fakeCompletingRuntimeScript(provider)))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{}`))
			}))
			defer srv.Close()
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				deletingEnvRoots: make(map[string]bool), activeStores: make(map[string]int),
				deletingStores: make(map[string]bool),
				agentVersions:  map[string]string{provider: "1.0.0"},
				runtimeIndex:   map[string]Runtime{"test-rt": {ID: "test-rt", Provider: provider}},
				cfg: Config{
					WorkspacesRoot:      t.TempDir(),
					AgentTimeout:        2 * time.Hour,
					AgentMaxTurns:       DefaultAgentMaxTurns,
					AgentTokenBudget:    DefaultAgentTokenBudget,
					AgentProgressGrace:  15 * time.Minute,
					CodexReconnectGrace: DefaultCodexReconnectGrace,
					ServerBaseURL:       srv.URL,
					Agents:              map[string]AgentEntry{provider: {Path: fake}},
				},
			}
			d.activeStoresCond = sync.NewCond(&d.activeStoresMu)
			d.activeEnvRootsCond = sync.NewCond(&d.activeEnvRootsMu)
			task := Task{
				ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
				AgentID: "test-agent", AuthToken: "mat_test_usage",
				Agent: &AgentData{ID: "test-agent", Name: "test"},
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			result, err := d.runTask(ctx, task, provider, 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != "completed" {
				t.Fatalf("result = %+v, want completed", result)
			}
			if !strings.Contains(result.Comment, wantOutput[provider]) {
				t.Fatalf("comment = %q, want it to contain %q", result.Comment, wantOutput[provider])
			}
			if result.SessionID != wantSession[provider] {
				t.Fatalf("session_id = %q, want %q", result.SessionID, wantSession[provider])
			}
			if len(result.Usage) == 0 {
				t.Fatalf("usage = %+v, want at least one entry", result.Usage)
			}
		})
	}
}

func TestNonClaudeRuntimeGuardChain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}

	for _, provider := range []string{"codex", "codebuddy", "dsh"} {
		provider := provider
		t.Run(provider, func(t *testing.T) {
			for _, tc := range []struct {
				name       string
				timeout    time.Duration
				grace      time.Duration
				wantReason taskfailure.Reason
				wantText   string
			}{
				{
					name:       "wall_clock_timeout",
					timeout:    350 * time.Millisecond,
					grace:      0,
					wantReason: taskfailure.ReasonWallClockExceeded,
				},
				{
					name:       "no_progress_guard",
					timeout:    5 * time.Second,
					grace:      80 * time.Millisecond,
					wantReason: taskfailure.ReasonNoProgressTimeout,
					wantText:   "no-progress guard",
				},
			} {
				tc := tc
				t.Run(tc.name, func(t *testing.T) {
					logger := slog.New(slog.NewTextHandler(io.Discard, nil))
					fake := filepath.Join(t.TempDir(), provider)
					writeTestExecutable(t, fake, []byte(fakeHangingRuntimeScript(provider)))
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
						_, _ = w.Write([]byte(`{}`))
					}))
					defer srv.Close()
					timeout := tc.timeout
					if tc.name == "wall_clock_timeout" && provider == "codex" {
						timeout = 2 * time.Second
					}
					d := &Daemon{
						client: NewClient(srv.URL), logger: logger,
						workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
						deletingEnvRoots: make(map[string]bool), activeStores: make(map[string]int),
						deletingStores: make(map[string]bool),
						runtimeIndex:   map[string]Runtime{"test-rt": {ID: "test-rt", Provider: provider}},
						cfg: Config{
							WorkspacesRoot: t.TempDir(), AgentTimeout: timeout, AgentProgressGrace: tc.grace,
							ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{provider: {Path: fake}},
						},
					}
					d.activeStoresCond = sync.NewCond(&d.activeStoresMu)
					d.activeEnvRootsCond = sync.NewCond(&d.activeEnvRootsMu)
					task := Task{
						ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
						AgentID: "test-agent", AuthToken: "mat_test_usage",
						Agent: &AgentData{ID: "test-agent", Name: "test"},
					}
					result, err := d.runTask(context.Background(), task, provider, 0, logger)
					if err != nil {
						t.Fatal(err)
					}
					if result.Status != "blocked" || result.FailureReason != tc.wantReason.String() {
						t.Fatalf("result = %+v, want blocked with failure_reason %s", result, tc.wantReason)
					}
					if tc.wantText != "" && !strings.Contains(result.Comment, tc.wantText) {
						t.Fatalf("comment = %q, want it to contain %q", result.Comment, tc.wantText)
					}
				})
			}
		})
	}
}
