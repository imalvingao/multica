package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func restrictedTestRegistryWithSpec(t *testing.T, mod wasmTestModule, timeoutMS int64, maxMemoryBytes int64) (string, restrictedModuleSpec) {
	t.Helper()
	dir := t.TempDir()
	spec := restrictedTestSpec(t, dir, "module-codex.wasm", mod, "codex", "model-a")
	if timeoutMS > 0 {
		spec.TimeoutMS = timeoutMS
	}
	if maxMemoryBytes > 0 {
		spec.MaxMemoryBytes = maxMemoryBytes
	}
	path := writeRestrictedRegistryFile(t, dir, "gen-1", spec)
	return path, spec
}

func claimRestrictedTestTask(t *testing.T, d *Daemon, srv *restrictedTestServer, runtimeID string, opts restrictedSplitTaskOptions) Task {
	t.Helper()
	opts.RuntimeID = runtimeID
	if opts.TaskID == "" {
		opts.TaskID = restrictedTestTaskID
	}
	taskJSON := restrictedSplitTaskJSON(t, opts)
	srv.queueTask(runtimeID, taskJSON)
	result, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, []string{runtimeID}, 1)
	if err != nil {
		t.Fatalf("claim restricted task: %v", err)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("claimed restricted tasks = %d, want 1", len(result.Tasks))
	}
	return *result.Tasks[0]
}

func restrictedRegisteredCapability(t *testing.T, srv *restrictedTestServer, entryIndex int) string {
	t.Helper()
	bodies := srv.registerBodiesCopy()
	if len(bodies) == 0 {
		t.Fatalf("no register body captured")
	}
	entries, _ := bodies[len(bodies)-1]["runtimes"].([]any)
	if entryIndex >= len(entries) {
		t.Fatalf("registered entries = %#v, want index %d", entries, entryIndex)
	}
	entry, _ := entries[entryIndex].(map[string]any)
	caps, _ := entry["capabilities"].(string)
	return caps
}

func waitForRestrictedCondition(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not reached within %s", timeout)
}

func TestRestrictedSandboxRejectsHostImportsWithNoSideEffects(t *testing.T) {
	cases := []struct {
		name    string
		imports []wasmTestImport
	}{
		{
			name: "file read/write import",
			imports: []wasmTestImport{
				{module: "wasi_snapshot_preview1", name: "path_open", kind: 0, typeIdx: 0},
				{module: "wasi_snapshot_preview1", name: "fd_read", kind: 0, typeIdx: 0},
				{module: "wasi_snapshot_preview1", name: "fd_write", kind: 0, typeIdx: 0},
			},
		},
		{
			name: "environment read import",
			imports: []wasmTestImport{
				{module: "wasi_snapshot_preview1", name: "environ_get", kind: 0, typeIdx: 0},
				{module: "wasi_snapshot_preview1", name: "environ_sizes_get", kind: 0, typeIdx: 0},
			},
		},
		{
			name: "network import",
			imports: []wasmTestImport{
				{module: "wasi_snapshot_preview1", name: "sock_open", kind: 0, typeIdx: 0},
				{module: "wasi_snapshot_preview1", name: "sock_connect", kind: 0, typeIdx: 0},
			},
		},
		{
			name: "tool call import",
			imports: []wasmTestImport{
				{module: "host", name: "tool_call", kind: 0, typeIdx: 0},
			},
		},
		{
			name: "user proxy import",
			imports: []wasmTestImport{
				{module: "host", name: "ask_user", kind: 0, typeIdx: 0},
				{module: "host", name: "approve_action", kind: 0, typeIdx: 0},
			},
		},
		{
			name: "memory import",
			imports: []wasmTestImport{
				{module: "env", name: "memory", kind: 2},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MULTICA_RESTRICTED_FAKE_TOKEN", "FAKE_TOKEN_SENTINEL")
			sentinelDir := t.TempDir()
			sentinelPath := filepath.Join(sentinelDir, "workspace-sentinel.txt")
			original := []byte("WORKSPACE_SENTINEL_ORIGINAL")
			if err := os.WriteFile(sentinelPath, original, 0o600); err != nil {
				t.Fatalf("write sentinel: %v", err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen loopback: %v", err)
			}
			var accepted atomic.Int64
			acceptDone := make(chan struct{})
			go func() {
				defer close(acceptDone)
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					accepted.Add(1)
					_ = conn.Close()
				}
			}()

			mod := wasmTestModule{imports: tc.imports, outputJSON: restrictedValidOutput("story")}
			dir := t.TempDir()
			spec := restrictedTestSpec(t, dir, "module-codex.wasm", mod, "codex", "model-a")
			registryPath := writeRestrictedRegistryFile(t, dir, "gen-1", spec)

			if err := probeRestrictedModuleBytes(spec, mod.build()); err == nil {
				t.Fatalf("probe accepted host import module")
			}
			snap := loadRestrictedRegistrySnapshot(registryPath)
			if len(snap.Modules) != 0 {
				t.Fatalf("snapshot verified %d modules for import probe, want 0", len(snap.Modules))
			}
			if snap.runtimeEligible("codex", "", "") {
				t.Fatalf("runtime eligible despite rejected import probe")
			}

			srv := newRestrictedTestServer(t)
			d, logs := newRestrictedTestDaemon(t, registryPath, srv)
			ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
			if caps := restrictedRegisteredCapability(t, srv, 0); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("registration capabilities advertised split despite rejected probe: %q", caps)
			}
			task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
			claims := srv.claimsCopy()
			if len(claims) != 1 || strings.Contains(claims[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("claim advertised split despite rejected probe: %#v", claims)
			}
			d.handleTask(context.Background(), task, nil)
			if d.restrictedStarts.Load() != 0 {
				t.Fatalf("import probe module started %d times, want 0", d.restrictedStarts.Load())
			}
			if len(srv.completesCopy()) != 0 {
				t.Fatalf("import probe module produced a completion callback")
			}
			fails := srv.failsCopy()
			if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
				!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
				t.Fatalf("import probe failure = %#v", fails)
			}
			if got, err := os.ReadFile(sentinelPath); err != nil || !bytes.Equal(got, original) {
				t.Fatalf("sentinel file changed: %q, err=%v", got, err)
			}
			_ = listener.Close()
			<-acceptDone
			if accepted.Load() != 0 {
				t.Fatalf("loopback listener accepted %d connections, want 0", accepted.Load())
			}
			if strings.Contains(logs.String(), "FAKE_TOKEN_SENTINEL") {
				t.Fatalf("logs leaked fake token sentinel: %s", logs.String())
			}
		})
	}
}

func TestRestrictedProbeRejectsABIMemoryAndStartViolations(t *testing.T) {
	cases := []struct {
		name string
		mod  wasmTestModule
	}{
		{name: "missing memory export", mod: wasmTestModule{omitMemoryExport: true}},
		{name: "missing alloc export", mod: wasmTestModule{omitAllocExport: true}},
		{name: "missing generate export", mod: wasmTestModule{omitGenerateExport: true}},
		{name: "wrong alloc signature", mod: wasmTestModule{allocType: 2}},
		{name: "wrong generate signature", mod: wasmTestModule{generateType: 4}},
		{name: "out of bounds alloc", mod: wasmTestModule{allocOOB: true}},
		{name: "start section present", mod: wasmTestModule{extraStartSection: true}},
		{name: "memory exceeds configured limit", mod: wasmTestModule{minPages: 300}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			spec := restrictedTestSpec(t, dir, "module-codex.wasm", tc.mod, "codex", "model-a")
			spec.MaxMemoryBytes = 16 << 20
			registryPath := writeRestrictedRegistryFile(t, dir, "gen-1", spec)
			if err := probeRestrictedModuleBytes(spec, tc.mod.build()); err == nil {
				t.Fatalf("probe accepted invalid module")
			}
			snap := loadRestrictedRegistrySnapshot(registryPath)
			if len(snap.Modules) != 0 || snap.runtimeEligible("codex", "", "") {
				t.Fatalf("invalid module remained eligible: modules=%d eligible=%v", len(snap.Modules), snap.runtimeEligible("codex", "", ""))
			}
		})
	}
}

func TestRestrictedModuleTimeoutValidation(t *testing.T) {
	spec := restrictedModuleSpec{
		ID: "m", RuntimeProvider: "codex", AgentID: restrictedTestAgentID, Model: "model-a",
		Path: "/tmp/module.wasm", SHA256: strings.Repeat("a", 64), MaxMemoryBytes: 16 << 20,
		TimeoutMS: 120001,
	}
	if err := validateRestrictedModuleSpec(spec); err == nil {
		t.Fatalf("module timeout above 120s accepted")
	}
	spec.TimeoutMS = 120000
	if err := validateRestrictedModuleSpec(spec); err != nil {
		t.Fatalf("module timeout at 120s rejected: %v", err)
	}
}

func TestRestrictedSandboxPrivateCopyAndFreshInstance(t *testing.T) {
	mod := wasmTestModule{
		mutateInput:       true,
		assertFreshMemory: true,
		outputJSON:        restrictedValidOutput("story"),
	}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	snap := loadRestrictedRegistrySnapshot(registryPath)
	if !snap.Usable || len(snap.Modules) != 1 {
		t.Fatalf("registry snapshot usable=%v modules=%d", snap.Usable, len(snap.Modules))
	}
	taskJSON := restrictedSplitTaskJSON(t, restrictedSplitTaskOptions{RuntimeID: "20000000-0000-4000-8000-000000000001"})
	var task Task
	if err := json.Unmarshal(taskJSON, &task); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	rc, cerr := parseRestrictedTask(task)
	if cerr != nil {
		t.Fatalf("parse restricted task: %v (%s)", cerr, cerr.Detail)
	}
	envelope, err := buildRestrictedEnvelope(rc)
	if err != nil {
		t.Fatalf("build envelope: %v", err)
	}
	originalTaskRaw := append([]byte(nil), task.SplitCandidate...)
	originalInput := append([]byte(nil), rc.Input...)
	originalEnvelope := append([]byte(nil), envelope...)
	for i := 0; i < 2; i++ {
		out, err := executeRestrictedModule(context.Background(), snap.Modules[0], envelope)
		if err != nil {
			t.Fatalf("execution %d failed: %v", i+1, err)
		}
		if err := validateRestrictedOutput(out, "story"); err != nil {
			t.Fatalf("execution %d output invalid: %v", i+1, err)
		}
		if !bytes.Equal(envelope, originalEnvelope) {
			t.Fatalf("execution %d mutated envelope snapshot", i+1)
		}
		if !bytes.Equal(rc.Input, originalInput) {
			t.Fatalf("execution %d mutated restricted input snapshot", i+1)
		}
		if !bytes.Equal(task.SplitCandidate, originalTaskRaw) {
			t.Fatalf("execution %d mutated raw task split_candidate", i+1)
		}
	}
}

func TestRestrictedRunnerValidStoryCallbackOnly(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	if task.RuntimeID != ids[0] || task.SplitCandidate == nil {
		t.Fatalf("claimed task = %+v", task)
	}
	d.handleTask(context.Background(), task, nil)

	if d.restrictedStarts.Load() != 1 {
		t.Fatalf("restricted module starts = %d, want 1", d.restrictedStarts.Load())
	}
	if fails := srv.failsCopy(); len(fails) != 0 {
		t.Fatalf("unexpected failures: %#v", fails)
	}
	completes := srv.completesCopy()
	if len(completes) != 1 {
		t.Fatalf("complete callbacks = %d, want 1", len(completes))
	}
	if completes[0].TaskID != restrictedTestTaskID {
		t.Fatalf("complete task id = %q", completes[0].TaskID)
	}
	out, derr := collabv1.DecodeSplitCandidateOutput([]byte(completes[0].Output))
	if derr != nil {
		t.Fatalf("callback output is not split.v1: %v (%s)", derr, completes[0].Output)
	}
	if out.Schema != collabv1.SplitSchemaV1 || out.Step != "story" || len(out.Items) != 1 {
		t.Fatalf("callback candidate = %+v, want one story item", out)
	}
	if got := srv.unexpectedCopy(); len(got) != 0 {
		t.Fatalf("restricted run called non-control-plane endpoints: %#v", got)
	}
	entries, err := os.ReadDir(d.cfg.WorkspacesRoot)
	if err != nil {
		t.Fatalf("read workspaces root: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("restricted run created ordinary workspace state: %#v", entries)
	}
}

func TestRestrictedRunnerInvalidOutputs(t *testing.T) {
	item := `{"parent":"E1","fields":{"title":"Restricted Story"}}`
	cases := []struct {
		name   string
		output string
	}{
		{
			name:   "extra command field",
			output: `{"schema":"split.v1","step":"story","items":[` + item + `],"command":"echo tool"}`,
		},
		{
			name:   "extra tool field",
			output: `{"schema":"split.v1","step":"story","items":[` + item + `],"tool_calls":[{"name":"shell"}]}`,
		},
		{
			name:   "extra confirm field",
			output: `{"schema":"split.v1","step":"story","items":[` + item + `],"confirm":true}`,
		},
		{
			name:   "step mismatch",
			output: `{"schema":"split.v1","step":"epic","items":[` + item + `]}`,
		},
		{
			name:   "non object output",
			output: `["not-an-object"]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := wasmTestModule{outputJSON: tc.output}
			registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
			srv := newRestrictedTestServer(t)
			d, logs := newRestrictedTestDaemon(t, registryPath, srv)
			ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
			task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
			d.handleTask(context.Background(), task, nil)

			if d.restrictedStarts.Load() != 1 {
				t.Fatalf("starts = %d, want 1", d.restrictedStarts.Load())
			}
			if completes := srv.completesCopy(); len(completes) != 0 {
				t.Fatalf("invalid output produced completion callback: %#v", completes)
			}
			fails := srv.failsCopy()
			if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentEmptyOrUnparseableOutput.String() {
				t.Fatalf("invalid output failure = %#v", fails)
			}
			if !strings.Contains(logs.String(), "reason="+restrictedReasonInvalidOutput) {
				t.Fatalf("audit log missing %s: %s", restrictedReasonInvalidOutput, logs.String())
			}
		})
	}
}

func TestRestrictedRunnerOversizedOutputIsInvalidOutput(t *testing.T) {
	oversized := `{"schema":"split.v1","step":"story","items":[{"parent":"E1","fields":{"title":"Restricted Story"}}],"pad":"` +
		strings.Repeat("a", restrictedMaxOutputBytes+64) + `"}`
	mod := wasmTestModule{outputJSON: oversized, minPages: 20}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	d.handleTask(context.Background(), task, nil)

	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("oversized output produced completion callback")
	}
	fails := srv.failsCopy()
	if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentEmptyOrUnparseableOutput.String() {
		t.Fatalf("oversized output failure = %#v", fails)
	}
	if !strings.Contains(logs.String(), "reason="+restrictedReasonInvalidOutput) {
		t.Fatalf("oversized output log missing %s: %s", restrictedReasonInvalidOutput, logs.String())
	}
}

func TestRestrictedRunnerSandboxTraps(t *testing.T) {
	cases := []struct {
		name string
		mod  wasmTestModule
	}{
		{
			name: "output pointer out of bounds",
			mod: wasmTestModule{
				outputJSON:        restrictedValidOutput("story"),
				outAddr:           65530,
				outLenOverride:    100,
				outLenOverrideSet: true,
			},
		},
		{name: "generate trap", mod: wasmTestModule{outputJSON: restrictedValidOutput("story"), generateTrap: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			registryPath, _ := restrictedTestRegistry(t, tc.mod, "codex", "model-a")
			srv := newRestrictedTestServer(t)
			d, logs := newRestrictedTestDaemon(t, registryPath, srv)
			ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
			task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
			d.handleTask(context.Background(), task, nil)

			if completes := srv.completesCopy(); len(completes) != 0 {
				t.Fatalf("trap produced completion callback")
			}
			fails := srv.failsCopy()
			if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
				!strings.Contains(fails[0].Error, restrictedReasonTrap) {
				t.Fatalf("trap failure = %#v", fails)
			}
			if !strings.Contains(logs.String(), "reason="+restrictedReasonTrap) {
				t.Fatalf("trap audit log missing reason: %s", logs.String())
			}
		})
	}
}

func TestRestrictedRunnerTimeoutInterruptsLoop(t *testing.T) {
	mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistryWithSpec(t, mod, 100, 0)
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	started := time.Now()
	d.handleTask(context.Background(), task, nil)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s, want prompt interruption", elapsed)
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("timeout produced completion callback")
	}
	fails := srv.failsCopy()
	if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentTimeout.String() {
		t.Fatalf("timeout failure = %#v", fails)
	}
	if !strings.Contains(logs.String(), "reason="+restrictedReasonTimeout) {
		t.Fatalf("timeout audit log missing reason: %s", logs.String())
	}
}

func TestRestrictedRunnerCancellationInterruptsLoopWithoutCallback(t *testing.T) {
	mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistryWithSpec(t, mod, 60000, 0)
	srv := newRestrictedTestServer(t)
	srv.mu.Lock()
	srv.statusFn = func(call int) string { return "cancelled" }
	srv.mu.Unlock()
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	done := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), task, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("cancelled restricted task did not stop promptly")
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("cancelled task produced completion callback")
	}
	if fails := srv.failsCopy(); len(fails) != 0 {
		t.Fatalf("cancelled task produced failure callback")
	}
	if !strings.Contains(logs.String(), "reason="+restrictedReasonCancelled) {
		t.Fatalf("cancelled audit log missing reason: %s", logs.String())
	}
}

func TestRestrictedRunnerCapabilityLossCancelsActiveExecution(t *testing.T) {
	mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
	registryPath, spec := restrictedTestRegistryWithSpec(t, mod, 60000, 0)
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	done := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), task, nil)
		close(done)
	}()
	waitForRestrictedCondition(t, 2*time.Second, func() bool { return d.restrictedStarts.Load() == 1 })
	dir := filepath.Dir(registryPath)
	writeRestrictedRegistryFile(t, dir, "gen-2", spec)
	d.refreshRestrictedCapabilities()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("capability loss did not interrupt active restricted execution")
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("capability loss produced completion callback")
	}
	fails := srv.failsCopy()
	if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
		!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
		t.Fatalf("capability loss failure = %#v", fails)
	}
	if !strings.Contains(logs.String(), "reason="+restrictedReasonUnavailable) {
		t.Fatalf("capability loss audit log missing reason: %s", logs.String())
	}
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, ids, 1); err != nil {
		t.Fatalf("claim after capability loss: %v", err)
	}
	claims := srv.claimsCopy()
	if strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim after capability loss still advertised split: %#v", claims[len(claims)-1])
	}
}

// The in-flight revocation path must not depend on a new claim, reconnect or
// manual refresh. A single occupied slot whose registry generation changes or
// whose module disappears must interrupt execution promptly, emit zero success
// callbacks, withdraw the capability, and restore it only after the server
// confirms a fresh registration.
func TestRestrictedRunnerInFlightRevocationIndependentOfClaims(t *testing.T) {
	cases := []string{"generation changed", "module file removed"}
	for _, tc := range cases {
		t.Run(tc, func(t *testing.T) {
			mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
			registryPath, spec := restrictedTestRegistryWithSpec(t, mod, 60000, 0)
			originalBytes := mod.build()
			srv := newRestrictedTestServer(t)
			d, logs := newRestrictedTestDaemon(t, registryPath, srv)
			ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
			task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
			claimsBefore := len(srv.claimsCopy())
			done := make(chan struct{})
			go func() {
				d.handleTask(context.Background(), task, nil)
				close(done)
			}()
			waitForRestrictedCondition(t, 2*time.Second, func() bool { return d.restrictedStarts.Load() == 1 })
			switch tc {
			case "generation changed":
				writeRestrictedRegistryFile(t, filepath.Dir(registryPath), "gen-2", spec)
			case "module file removed":
				if err := os.Remove(spec.Path); err != nil {
					t.Fatalf("remove module file: %v", err)
				}
			}
			// No d.refreshRestrictedCapabilities() and no subsequent claim:
			// the in-flight watcher alone must observe the change.
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatalf("in-flight revocation did not interrupt active execution promptly")
			}
			if d.restrictedStarts.Load() != 1 {
				t.Fatalf("restricted starts = %d, want 1", d.restrictedStarts.Load())
			}
			if completes := srv.completesCopy(); len(completes) != 0 {
				t.Fatalf("revoked in-flight execution produced completion callback: %#v", completes)
			}
			fails := srv.failsCopy()
			if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
				!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
				t.Fatalf("in-flight revocation failure = %#v", fails)
			}
			if len(srv.claimsCopy()) != claimsBefore {
				t.Fatalf("revocation triggered a claim refresh, claims before=%d after=%d", claimsBefore, len(srv.claimsCopy()))
			}
			if !strings.Contains(logs.String(), "reason="+restrictedReasonUnavailable) {
				t.Fatalf("revocation audit log missing unavailable reason: %s", logs.String())
			}
			if strings.Contains(logs.String(), "reason=completed") {
				t.Fatalf("revocation audit log reported completion: %s", logs.String())
			}
			if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("capability was not withdrawn after revocation: %q", caps)
			}
			// Re-probing the restored registry alone must not restore the
			// capability; only a server-confirmed registration does.
			if tc == "module file removed" {
				if err := os.WriteFile(spec.Path, originalBytes, 0o600); err != nil {
					t.Fatalf("restore module file: %v", err)
				}
			}
			d.refreshRestrictedCapabilities()
			if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("capability restored without registration confirmation: %q", caps)
			}
			registerRestrictedTestRuntimes(t, d, srv, "codex")
			if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("capability not restored after confirmed re-registration: %q", caps)
			}
			if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, ids, 1); err != nil {
				t.Fatalf("claim after re-registration: %v", err)
			}
			claims := srv.claimsCopy()
			if !strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("claim after confirmed re-registration omitted split: %#v", claims[len(claims)-1])
			}
		})
	}
}

func TestRestrictedRunnerPreCommitRevocationAndCancellation(t *testing.T) {
	t.Run("generation changed before commit", func(t *testing.T) {
		mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
		registryPath, spec := restrictedTestRegistry(t, mod, "codex", "model-a")
		srv := newRestrictedTestServer(t)
		d, logs := newRestrictedTestDaemon(t, registryPath, srv)
		ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
		d.restrictedBeforeCommitHook = func() {
			writeRestrictedRegistryFile(t, filepath.Dir(registryPath), "gen-2", spec)
		}
		task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
		d.handleTask(context.Background(), task, nil)
		if completes := srv.completesCopy(); len(completes) != 0 {
			t.Fatalf("pre-commit generation change produced completion callback: %#v", completes)
		}
		fails := srv.failsCopy()
		if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
			!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
			t.Fatalf("pre-commit generation change failure = %#v", fails)
		}
		if !strings.Contains(logs.String(), "reason="+restrictedReasonUnavailable) ||
			strings.Contains(logs.String(), "reason=completed") {
			t.Fatalf("pre-commit generation change audit log = %s", logs.String())
		}
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability still advertised after pre-commit generation change: %q", caps)
		}
		d.refreshRestrictedCapabilities()
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability restored without registration confirmation: %q", caps)
		}
		registerRestrictedTestRuntimes(t, d, srv, "codex")
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability not restored after confirmed re-registration: %q", caps)
		}
	})

	t.Run("runtime revoked before commit", func(t *testing.T) {
		mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
		registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
		srv := newRestrictedTestServer(t)
		d, logs := newRestrictedTestDaemon(t, registryPath, srv)
		ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
		d.restrictedBeforeCommitHook = func() {
			d.revokeRestrictedRuntime(ids[0], errRestrictedCapabilityLost)
		}
		task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
		d.handleTask(context.Background(), task, nil)
		if completes := srv.completesCopy(); len(completes) != 0 {
			t.Fatalf("pre-commit revocation produced completion callback: %#v", completes)
		}
		fails := srv.failsCopy()
		if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
			!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
			t.Fatalf("pre-commit revocation failure = %#v", fails)
		}
		if !strings.Contains(logs.String(), "reason="+restrictedReasonUnavailable) ||
			strings.Contains(logs.String(), "reason=completed") {
			t.Fatalf("pre-commit revocation audit log = %s", logs.String())
		}
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability still advertised after revocation: %q", caps)
		}
		d.refreshRestrictedCapabilities()
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability restored without registration confirmation: %q", caps)
		}
		registerRestrictedTestRuntimes(t, d, srv, "codex")
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("capability not restored after confirmed re-registration: %q", caps)
		}
	})

	t.Run("server cancellation before commit", func(t *testing.T) {
		mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
		registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
		srv := newRestrictedTestServer(t)
		var cancelTriggered atomic.Bool
		srv.mu.Lock()
		srv.statusFn = func(call int) string {
			if cancelTriggered.Load() {
				return "cancelled"
			}
			return "running"
		}
		srv.mu.Unlock()
		d, logs := newRestrictedTestDaemon(t, registryPath, srv)
		ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
		task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
		taskID := task.ID
		d.restrictedBeforeCommitHook = func() {
			cancelTriggered.Store(true)
			waitForRestrictedCondition(t, 2*time.Second, func() bool {
				d.restrictedMu.Lock()
				defer d.restrictedMu.Unlock()
				active := d.restrictedActive[taskID]
				return active != nil && active.cancelled
			})
		}
		d.handleTask(context.Background(), task, nil)
		if completes := srv.completesCopy(); len(completes) != 0 {
			t.Fatalf("pre-commit cancellation produced completion callback: %#v", completes)
		}
		if fails := srv.failsCopy(); len(fails) != 0 {
			t.Fatalf("pre-commit cancellation produced failure callback: %#v", fails)
		}
		if !strings.Contains(logs.String(), "reason="+restrictedReasonCancelled) ||
			strings.Contains(logs.String(), "reason=completed") {
			t.Fatalf("pre-commit cancellation audit log = %s", logs.String())
		}
		if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
			t.Fatalf("server cancellation wrongly revoked capability: %q", caps)
		}
	})
}

func TestRestrictedRunnerCallbackFailureAuditDistinct(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	d.terminalReportSend = func(ctx context.Context, report terminalTaskReport, schedule []time.Duration) error {
		return errors.New("synthetic callback failure")
	}
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	d.handleTask(context.Background(), task, nil)
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("failed callback reached server: %#v", completes)
	}
	if fails := srv.failsCopy(); len(fails) != 0 {
		t.Fatalf("failed completion callback produced failure callback: %#v", fails)
	}
	text := logs.String()
	if !strings.Contains(text, "reason="+restrictedReasonCallbackFailed) {
		t.Fatalf("callback failure audit missing distinct reason: %s", text)
	}
	if strings.Contains(text, "reason=completed") {
		t.Fatalf("callback failure was logged as completed: %s", text)
	}
	if caps := strings.Join(d.restrictedClaimCapabilities(ids[0]), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("callback failure wrongly revoked capability: %q", caps)
	}
}

func TestRestrictedRunnerStartFailureLogsOnlyCorrelationFields(t *testing.T) {
	const sentinel = "SENSITIVE_START_BODY_SENTINEL_9f3b"
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	srv.mu.Lock()
	srv.startFailureStatus = http.StatusConflict
	srv.startFailureBody = `{"error":"claim_rejected","detail":"` + sentinel + `"}`
	srv.mu.Unlock()
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{
		ExtraTop: map[string]any{
			"start_claim_supported": true,
			"dispatched_at":         "2026-12-31T00:00:00Z",
		},
	})
	d.handleTask(context.Background(), task, nil)
	if d.restrictedStarts.Load() != 0 {
		t.Fatalf("restricted module started %d times after start failure, want 0", d.restrictedStarts.Load())
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("start failure produced completion callback: %#v", completes)
	}
	fails := srv.failsCopy()
	if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
		!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
		t.Fatalf("start failure callback = %#v", fails)
	}
	text := logs.String()
	if strings.Contains(text, sentinel) {
		t.Fatalf("start failure log leaked response body: %s", text)
	}
	for _, forbidden := range []string{"error=", "requestError", "errStartClaimRejected", "returned 409", "reason=completed"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("start failure log contains forbidden %q: %s", forbidden, text)
		}
	}
	if !strings.Contains(text, "reason="+restrictedReasonUnavailable) {
		t.Fatalf("start failure audit missing fixed reason: %s", text)
	}
}

func TestRestrictedRunnerStatusPollingInterruptionRedactsBody(t *testing.T) {
	const sentinel = "SENSITIVE_STATUS_BODY_SENTINEL_7c1d"
	mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistryWithSpec(t, mod, 60000, 0)
	srv := newRestrictedTestServer(t)
	srv.mu.Lock()
	srv.statusFailureStatus = http.StatusNotFound
	srv.statusFailureBody = `{"error":"task not found","detail":"` + sentinel + `"}`
	srv.mu.Unlock()
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	done := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), task, nil)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("status polling 404 did not interrupt restricted execution promptly")
	}
	if d.restrictedStarts.Load() != 1 {
		t.Fatalf("restricted starts = %d, want 1", d.restrictedStarts.Load())
	}
	srv.mu.Lock()
	statusCalls := srv.statusCalls
	srv.mu.Unlock()
	if statusCalls == 0 {
		t.Fatal("status endpoint was never polled")
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("status polling 404 produced completion callback: %#v", completes)
	}
	if fails := srv.failsCopy(); len(fails) != 0 {
		t.Fatalf("status polling 404 produced failure callback: %#v", fails)
	}
	text := logs.String()
	if strings.Contains(text, sentinel) {
		t.Fatalf("status polling log leaked response body: %s", text)
	}
	for _, forbidden := range []string{"error=", "requestError", "returned 404", "reason=completed"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("status polling log contains forbidden %q: %s", forbidden, text)
		}
	}
	if !strings.Contains(text, "reason="+restrictedReasonCancelled) {
		t.Fatalf("status polling interruption audit missing fixed reason: %s", text)
	}
}

func TestRestrictedRunnerDuplicateActiveTaskIsDiscarded(t *testing.T) {
	mod := wasmTestModule{generateLoop: true, outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistryWithSpec(t, mod, 200, 0)
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	done := make(chan struct{})
	go func() {
		d.handleTask(context.Background(), task, nil)
		close(done)
	}()
	waitForRestrictedCondition(t, 2*time.Second, func() bool {
		d.restrictedMu.Lock()
		defer d.restrictedMu.Unlock()
		_, ok := d.restrictedActive[task.ID]
		return ok
	})
	d.handleTask(context.Background(), task, nil)
	<-done
	if d.restrictedStarts.Load() != 1 {
		t.Fatalf("duplicate active task started module %d times, want 1", d.restrictedStarts.Load())
	}
	if completes := srv.completesCopy(); len(completes) != 0 {
		t.Fatalf("duplicate active task produced completion callback")
	}
	if fails := srv.failsCopy(); len(fails) != 1 {
		t.Fatalf("duplicate active task failure callbacks = %d, want 1", len(fails))
	}
	if !strings.Contains(logs.String(), "reason=duplicate_discarded") {
		t.Fatalf("duplicate active task was not audited: %s", logs.String())
	}
}

func TestRestrictedClaimedTaskRechecksBeforeStart(t *testing.T) {
	cases := []string{"module removed", "registry generation changed", "module digest changed"}
	for _, tc := range cases {
		t.Run(tc, func(t *testing.T) {
			mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
			dir := t.TempDir()
			spec := restrictedTestSpec(t, dir, "module-codex.wasm", mod, "codex", "model-a")
			registryPath := writeRestrictedRegistryFile(t, dir, "gen-1", spec)
			srv := newRestrictedTestServer(t)
			d, _ := newRestrictedTestDaemon(t, registryPath, srv)
			ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
			task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
			switch tc {
			case "module removed":
				if err := os.Remove(registryPath); err != nil {
					t.Fatalf("remove registry: %v", err)
				}
			case "registry generation changed":
				writeRestrictedRegistryFile(t, dir, "gen-2", spec)
			case "module digest changed":
				if err := os.WriteFile(spec.Path, append(mod.build(), 0x00), 0o600); err != nil {
					t.Fatalf("rewrite module: %v", err)
				}
			}
			d.handleTask(context.Background(), task, nil)
			if d.restrictedStarts.Load() != 0 {
				t.Fatalf("module started %d times despite failed start recheck", d.restrictedStarts.Load())
			}
			if completes := srv.completesCopy(); len(completes) != 0 {
				t.Fatalf("start recheck failure produced completion callback")
			}
			fails := srv.failsCopy()
			if len(fails) != 1 || fails[0].FailureReason != taskfailure.ReasonAgentUnknown.String() ||
				!strings.Contains(fails[0].Error, restrictedReasonUnavailable) {
				t.Fatalf("start recheck failure = %#v", fails)
			}
			if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, ids, 1); err != nil {
				t.Fatalf("claim after failed recheck: %v", err)
			}
			claims := srv.claimsCopy()
			if strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
				t.Fatalf("claim after failed recheck advertised split: %#v", claims[len(claims)-1])
			}
		})
	}
}

func TestRestrictedAuditLogIsCorrelatableAndRedacted(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, spec := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	task := claimRestrictedTestTask(t, d, srv, ids[0], restrictedSplitTaskOptions{})
	d.handleTask(context.Background(), task, nil)
	if len(srv.completesCopy()) != 1 {
		t.Fatalf("valid restricted task did not complete")
	}
	text := logs.String()
	for _, want := range []string{
		"task_id=" + restrictedTestTaskID,
		"run_id=" + restrictedTestTaskID,
		"runtime_id=" + ids[0],
		"agent_id=" + restrictedTestAgentID,
		"batch_id=" + restrictedTestBatchID,
		"step=story",
		"attempt=1",
		"attempt_id=" + restrictedTestAttemptID,
		"generation=gen-1",
		"module_digest=" + spec.SHA256,
		"reason=completed",
		"duration_ms=",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("audit log missing %q: %s", want, text)
		}
	}
	for _, forbidden := range []string{"SECRET_INPUT_SENTINEL", "Restricted Story", "SECRET_TASK_TOKEN_SENTINEL"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("audit log leaked %q: %s", forbidden, text)
		}
	}
}

func TestRestrictedOrdinaryTaskKeepsOrdinaryPath(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)
	ids := registerRestrictedTestRuntimes(t, d, srv, "codex")
	ordinary := map[string]any{
		"id":           restrictedTestTaskID,
		"runtime_id":   ids[0],
		"agent_id":     restrictedTestAgentID,
		"workspace_id": restrictedTestWorkspaceID,
		"tenant_id":    restrictedTestTenantID,
		"issue_id":     "90000000-0000-4000-8000-000000000030",
		"agent": map[string]any{
			"id":    restrictedTestAgentID,
			"name":  "Ordinary Test Agent",
			"model": "model-a",
		},
	}
	raw, err := json.Marshal(ordinary)
	if err != nil {
		t.Fatalf("marshal ordinary task: %v", err)
	}
	srv.queueTask(ids[0], raw)
	result, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, ids, 1)
	if err != nil {
		t.Fatalf("claim ordinary task: %v", err)
	}
	if len(result.Tasks) != 1 {
		t.Fatalf("claimed ordinary tasks = %d, want 1", len(result.Tasks))
	}
	if result.Tasks[0].hasSplitCandidateKey() || len(result.Tasks[0].SplitCandidate) != 0 {
		t.Fatalf("ordinary task was marked as restricted: %+v", result.Tasks[0])
	}
	if result.Tasks[0].IssueID == "" {
		t.Fatalf("ordinary task source was not preserved: %+v", result.Tasks[0])
	}
	if d.restrictedStarts.Load() != 0 {
		t.Fatalf("ordinary claim started restricted module %d times", d.restrictedStarts.Load())
	}
}
