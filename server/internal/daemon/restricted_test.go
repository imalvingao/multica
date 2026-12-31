package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const (
	restrictedTestTenantID      = "10000000-0000-4000-8000-000000000001"
	restrictedTestWorkspaceID   = "10000000-0000-4000-8000-000000000002"
	restrictedTestBatchID       = "10000000-0000-4000-8000-000000000003"
	restrictedTestAttemptID     = "10000000-0000-4000-8000-000000000004"
	restrictedTestTaskID        = "10000000-0000-4000-8000-000000000010"
	restrictedTestAgentID       = "10000000-0000-4000-8000-000000000020"
	restrictedTestWorkspaceSlug = "restricted-test"
)

func restrictedValidOutput(step string) string {
	if step == "" {
		step = "story"
	}
	return fmt.Sprintf(`{"schema":"split.v1","step":%q,"items":[{"parent":"E1","fields":{"title":"Restricted Story"}}]}`, step)
}

type restrictedSplitTaskOptions struct {
	TaskID           string
	RuntimeID        string
	AgentID          string
	Model            string
	Step             string
	Input            json.RawMessage
	Restrictions     map[string]any
	TenantID         string
	WorkspaceID      string
	Typ              string
	ExtraTop         map[string]any
	OmitKeys         []string
	ExtraRestriction map[string]any
}

func restrictedSplitTaskObject(opts restrictedSplitTaskOptions) (map[string]any, map[string]any) {
	if opts.TaskID == "" {
		opts.TaskID = restrictedTestTaskID
	}
	if opts.AgentID == "" {
		opts.AgentID = restrictedTestAgentID
	}
	if opts.Model == "" {
		opts.Model = "model-a"
	}
	if opts.Step == "" {
		opts.Step = "story"
	}
	if opts.TenantID == "" {
		opts.TenantID = restrictedTestTenantID
	}
	if opts.WorkspaceID == "" {
		opts.WorkspaceID = restrictedTestWorkspaceID
	}
	if opts.Typ == "" {
		opts.Typ = "split_candidate"
	}
	if len(opts.Input) == 0 {
		opts.Input = json.RawMessage(`{"requirement":"SECRET_INPUT_SENTINEL"}`)
	}
	restrictions := map[string]any{
		"isolated_read_only_input": true,
		"workspace_write_token":    false,
		"disable_tools_write":      true,
		"disable_network_write":    true,
		"disable_user_proxy":       true,
	}
	for k, v := range opts.Restrictions {
		restrictions[k] = v
	}
	for k, v := range opts.ExtraRestriction {
		restrictions[k] = v
	}
	for _, key := range opts.OmitKeys {
		delete(restrictions, key)
	}
	split := map[string]any{
		"type":         opts.Typ,
		"tenant_id":    opts.TenantID,
		"workspace_id": opts.WorkspaceID,
		"scope_kind":   "workspace",
		"scope_key":    opts.WorkspaceID,
		"batch_id":     restrictedTestBatchID,
		"step":         opts.Step,
		"attempt":      1,
		"attempt_id":   restrictedTestAttemptID,
		"input":        opts.Input,
		"restrictions": restrictions,
	}
	task := map[string]any{
		"id":           opts.TaskID,
		"agent_id":     opts.AgentID,
		"workspace_id": opts.WorkspaceID,
		"tenant_id":    opts.TenantID,
		"agent": map[string]any{
			"id":    opts.AgentID,
			"name":  "Restricted Test Agent",
			"model": opts.Model,
		},
		"split_candidate": split,
	}
	if opts.RuntimeID != "" {
		task["runtime_id"] = opts.RuntimeID
	}
	for k, v := range opts.ExtraTop {
		task[k] = v
	}
	return task, split
}

func restrictedSplitTaskJSON(t *testing.T, opts restrictedSplitTaskOptions) []byte {
	t.Helper()
	task, _ := restrictedSplitTaskObject(opts)
	data, err := json.Marshal(task)
	if err != nil {
		t.Fatalf("marshal split task: %v", err)
	}
	return data
}

type restrictedTestRegistration struct {
	RawRuntimes []map[string]any `json:"runtimes"`
}

type restrictedTestClaim struct {
	Capabilities string   `json:"capabilities"`
	RuntimeIDs   []string `json:"runtime_ids"`
	Path         string   `json:"path"`
}

type restrictedTestComplete struct {
	TaskID string
	Output string
	Raw    map[string]any
}

type restrictedTestFail struct {
	TaskID        string
	Error         string `json:"error"`
	FailureReason string `json:"failure_reason"`
}

type restrictedTestServer struct {
	t   *testing.T
	srv *httptest.Server

	mu                  sync.Mutex
	registerBodies      []map[string]any
	runtimeIDs          map[string]string // provider+"|"+profile -> id
	nextRuntime         int
	claimRequests       []restrictedTestClaim
	legacyRequests      []restrictedTestClaim
	taskQueue           map[string][][]byte
	completes           []restrictedTestComplete
	fails               []restrictedTestFail
	unexpected          []string
	statusCalls         int
	status              string
	statusFn            func(call int) string
	startFailureStatus  int
	startFailureBody    string
	statusFailureStatus int
	statusFailureBody   string
	batchUnsupported    bool
	registerError       bool
	requestCount        atomic.Int64
	statusHandlerDone   chan struct{}
}

func newRestrictedTestServer(t *testing.T) *restrictedTestServer {
	t.Helper()
	s := &restrictedTestServer{
		t:          t,
		runtimeIDs: make(map[string]string),
		taskQueue:  make(map[string][][]byte),
		status:     "running",
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *restrictedTestServer) URL() string { return s.srv.URL }

func (s *restrictedTestServer) queueTask(runtimeID string, taskJSON []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.taskQueue[runtimeID] = append(s.taskQueue[runtimeID], append([]byte(nil), taskJSON...))
}

func (s *restrictedTestServer) registerBodiesCopy() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]map[string]any, 0, len(s.registerBodies))
	for _, body := range s.registerBodies {
		raw, _ := json.Marshal(body)
		var cp map[string]any
		_ = json.Unmarshal(raw, &cp)
		out = append(out, cp)
	}
	return out
}

func (s *restrictedTestServer) claimsCopy() []restrictedTestClaim {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]restrictedTestClaim(nil), s.claimRequests...)
}

func (s *restrictedTestServer) legacyClaimsCopy() []restrictedTestClaim {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]restrictedTestClaim(nil), s.legacyRequests...)
}

func (s *restrictedTestServer) completesCopy() []restrictedTestComplete {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]restrictedTestComplete(nil), s.completes...)
}

func (s *restrictedTestServer) failsCopy() []restrictedTestFail {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]restrictedTestFail(nil), s.fails...)
}

func (s *restrictedTestServer) unexpectedCopy() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.unexpected...)
}

func (s *restrictedTestServer) writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *restrictedTestServer) popTaskLocked(runtimeID string) []byte {
	queue := s.taskQueue[runtimeID]
	if len(queue) == 0 {
		return nil
	}
	task := queue[0]
	s.taskQueue[runtimeID] = queue[1:]
	return task
}

func (s *restrictedTestServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.requestCount.Add(1)
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == "/api/daemon/register":
		bodyBytes, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(bodyBytes, &body)
		s.mu.Lock()
		s.registerBodies = append(s.registerBodies, body)
		registerError := s.registerError
		if registerError {
			s.mu.Unlock()
			http.Error(w, "register failed", http.StatusInternalServerError)
			return
		}
		entries, _ := body["runtimes"].([]any)
		rows := make([]map[string]any, 0, len(entries))
		for _, rawEntry := range entries {
			entry, _ := rawEntry.(map[string]any)
			provider, _ := entry["type"].(string)
			profile, _ := entry["profile_id"].(string)
			name, _ := entry["name"].(string)
			key := provider + "|" + profile
			id, ok := s.runtimeIDs[key]
			if !ok {
				s.nextRuntime++
				id = fmt.Sprintf("20000000-0000-4000-8000-%012d", s.nextRuntime)
				s.runtimeIDs[key] = id
			}
			row := map[string]any{
				"id":       id,
				"name":     name,
				"provider": provider,
				"status":   "online",
			}
			if profile != "" {
				row["profile_id"] = profile
			}
			rows = append(rows, row)
		}
		s.mu.Unlock()
		s.writeJSON(w, map[string]any{"runtimes": rows, "repos": []any{}})

	case r.Method == http.MethodPost && path == "/api/daemon/tasks/claim":
		bodyBytes, _ := io.ReadAll(r.Body)
		var body struct {
			RuntimeIDs []string `json:"runtime_ids"`
		}
		_ = json.Unmarshal(bodyBytes, &body)
		s.mu.Lock()
		claim := restrictedTestClaim{
			Capabilities: r.Header.Get("X-Client-Capabilities"),
			RuntimeIDs:   append([]string(nil), body.RuntimeIDs...),
			Path:         path,
		}
		s.claimRequests = append(s.claimRequests, claim)
		if s.batchUnsupported {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		var tasks []json.RawMessage
		for _, id := range body.RuntimeIDs {
			if task := s.popTaskLocked(id); task != nil {
				tasks = append(tasks, json.RawMessage(task))
			}
		}
		s.mu.Unlock()
		s.writeJSON(w, map[string]any{"tasks": tasks})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/daemon/runtimes/") && strings.HasSuffix(path, "/tasks/claim"):
		runtimeID := strings.TrimSuffix(strings.TrimPrefix(path, "/api/daemon/runtimes/"), "/tasks/claim")
		s.mu.Lock()
		s.legacyRequests = append(s.legacyRequests, restrictedTestClaim{
			Capabilities: r.Header.Get("X-Client-Capabilities"),
			RuntimeIDs:   []string{runtimeID},
			Path:         path,
		})
		task := s.popTaskLocked(runtimeID)
		s.mu.Unlock()
		if task == nil {
			s.writeJSON(w, map[string]any{"task": nil})
			return
		}
		s.writeJSON(w, map[string]any{"task": json.RawMessage(task)})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/daemon/tasks/") && strings.HasSuffix(path, "/start"):
		s.mu.Lock()
		failureStatus := s.startFailureStatus
		failureBody := s.startFailureBody
		s.mu.Unlock()
		if failureStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(failureStatus)
			_, _ = io.WriteString(w, failureBody)
			return
		}
		s.writeJSON(w, map[string]any{})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/daemon/tasks/") && strings.HasSuffix(path, "/complete"):
		taskID := strings.TrimSuffix(strings.TrimPrefix(path, "/api/daemon/tasks/"), "/complete")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		output, _ := body["output"].(string)
		s.mu.Lock()
		s.completes = append(s.completes, restrictedTestComplete{TaskID: taskID, Output: output, Raw: body})
		s.mu.Unlock()
		s.writeJSON(w, map[string]any{})

	case r.Method == http.MethodPost && strings.HasPrefix(path, "/api/daemon/tasks/") && strings.HasSuffix(path, "/fail"):
		taskID := strings.TrimSuffix(strings.TrimPrefix(path, "/api/daemon/tasks/"), "/fail")
		var body restrictedTestFail
		_ = json.NewDecoder(r.Body).Decode(&body)
		body.TaskID = taskID
		s.mu.Lock()
		s.fails = append(s.fails, body)
		s.mu.Unlock()
		s.writeJSON(w, map[string]any{})

	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/daemon/tasks/") && strings.HasSuffix(path, "/status"):
		s.mu.Lock()
		s.statusCalls++
		call := s.statusCalls
		status := s.status
		if s.statusFn != nil {
			status = s.statusFn(call)
		}
		failureStatus := s.statusFailureStatus
		failureBody := s.statusFailureBody
		s.mu.Unlock()
		if failureStatus != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(failureStatus)
			_, _ = io.WriteString(w, failureBody)
			return
		}
		s.writeJSON(w, map[string]any{"status": status})

	default:
		s.mu.Lock()
		s.unexpected = append(s.unexpected, r.Method+" "+path)
		s.mu.Unlock()
		http.NotFound(w, r)
	}
}

type restrictedSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *restrictedSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *restrictedSafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newRestrictedTestDaemon(t *testing.T, registryPath string, srv *restrictedTestServer) (*Daemon, *restrictedSafeBuffer) {
	t.Helper()
	logs := &restrictedSafeBuffer{}
	d := &Daemon{
		cfg: Config{
			DaemonID:              "restricted-test-daemon",
			DeviceName:            "restricted-test-device",
			CLIVersion:            "0.0.1",
			WorkspacesRoot:        t.TempDir(),
			RestrictedModulesPath: registryPath,
		},
		client:                  NewClient(srv.URL()),
		logger:                  slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		workspaces:              make(map[string]*workspaceState),
		runtimeIndex:            make(map[string]Runtime),
		wsRPC:                   newWSRPCClient(2 * time.Second),
		cancelPollInterval:      30 * time.Millisecond,
		restrictedWatchInterval: 10 * time.Millisecond,
	}
	return d, logs
}

func restrictedBuiltinEntry(provider string) map[string]string {
	return map[string]string{
		"name":    "restricted-test-" + provider,
		"type":    provider,
		"status":  "online",
		"version": "1.0.0",
	}
}

func registerRestrictedTestRuntimes(t *testing.T, d *Daemon, srv *restrictedTestServer, providers ...string) []string {
	t.Helper()
	entries := make([]map[string]string, 0, len(providers))
	for _, provider := range providers {
		entries = append(entries, restrictedBuiltinEntry(provider))
	}
	resp, err := d.registerBuiltinRuntimesForWorkspaceLocked(context.Background(), restrictedTestWorkspaceID, entries)
	if err != nil {
		t.Fatalf("register builtin runtimes: %v", err)
	}
	ids := make([]string, 0, len(resp.Runtimes))
	for _, rt := range resp.Runtimes {
		ids = append(ids, rt.ID)
		d.mu.Lock()
		d.runtimeIndex[rt.ID] = Runtime{ID: rt.ID, Name: rt.Name, Provider: rt.Provider, Status: rt.Status, ProfileID: rt.ProfileID}
		d.mu.Unlock()
	}
	return ids
}

func writeRestrictedRegistryFile(t *testing.T, dir, generation string, specs ...restrictedModuleSpec) string {
	t.Helper()
	cfg := restrictedRegistryConfig{Generation: generation, Modules: specs}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal registry: %v", err)
	}
	path := filepath.Join(dir, "restricted-registry.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return path
}

func writeRestrictedModuleFile(t *testing.T, dir, filename string, binaryBytes []byte) (string, string) {
	t.Helper()
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, binaryBytes, 0o600); err != nil {
		t.Fatalf("write module: %v", err)
	}
	sum := sha256.Sum256(binaryBytes)
	return path, hex.EncodeToString(sum[:])
}

func restrictedTestSpec(t *testing.T, dir, filename string, mod wasmTestModule, provider, model string) restrictedModuleSpec {
	t.Helper()
	path, digest := writeRestrictedModuleFile(t, dir, filename, mod.build())
	return restrictedModuleSpec{
		ID:              "module-" + filename,
		RuntimeProvider: provider,
		AgentID:         restrictedTestAgentID,
		Model:           model,
		Path:            path,
		SHA256:          digest,
		MaxMemoryBytes:  16 << 20,
	}
}

func restrictedTestRegistry(t *testing.T, mod wasmTestModule, provider, model string) (string, restrictedModuleSpec) {
	t.Helper()
	dir := t.TempDir()
	spec := restrictedTestSpec(t, dir, "module-"+provider+".wasm", mod, provider, model)
	registryPath := writeRestrictedRegistryFile(t, dir, "gen-1", spec)
	return registryPath, spec
}

func TestRestrictedCapabilityRegistrationAndClaim(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)

	runtimeIDs := registerRestrictedTestRuntimes(t, d, srv, "codex")
	if len(runtimeIDs) != 1 || runtimeIDs[0] == "" {
		t.Fatalf("unexpected runtime ids: %#v", runtimeIDs)
	}

	bodies := srv.registerBodiesCopy()
	if len(bodies) != 1 {
		t.Fatalf("register calls = %d, want 1", len(bodies))
	}
	entries, _ := bodies[0]["runtimes"].([]any)
	if len(entries) != 1 {
		t.Fatalf("registered entries = %#v", entries)
	}
	entry := entries[0].(map[string]any)
	caps, _ := entry["capabilities"].(string)
	if !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("register capabilities %q did not include split-restricted-v1", caps)
	}
	for _, common := range daemonCommonCapabilities() {
		if !strings.Contains(caps, common) {
			t.Fatalf("register capabilities %q lost common capability %q", caps, common)
		}
	}
	if strings.Contains(strings.Join(daemonCommonCapabilities(), ","), protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("split-restricted-v1 leaked into global daemonCommonCapabilities")
	}

	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim: %v", err)
	}
	claims := srv.claimsCopy()
	if len(claims) != 1 {
		t.Fatalf("claim requests = %d, want 1", len(claims))
	}
	if !strings.Contains(claims[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim header %q did not include split-restricted-v1", claims[0].Capabilities)
	}
	if len(claims[0].RuntimeIDs) != 1 || claims[0].RuntimeIDs[0] != runtimeIDs[0] {
		t.Fatalf("claim runtime ids = %#v", claims[0].RuntimeIDs)
	}

	// No registration confirmation yet: a runtime is not allowed to advertise
	// the capability on its first, pre-confirmation claim.
	srv2 := newRestrictedTestServer(t)
	d2, _ := newRestrictedTestDaemon(t, registryPath, srv2)
	unregisteredRuntimeID := "20000000-0000-4000-8000-000000000099"
	d2.mu.Lock()
	d2.runtimeIndex[unregisteredRuntimeID] = Runtime{ID: unregisteredRuntimeID, Provider: "codex", Status: "online"}
	d2.mu.Unlock()
	if _, err := d2.claimTasksWSFirst(context.Background(), d2.cfg.DaemonID, []string{unregisteredRuntimeID}, 4); err != nil {
		t.Fatalf("pre-confirmation claim: %v", err)
	}
	claims = srv2.claimsCopy()
	if len(claims) != 1 || strings.Contains(claims[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("pre-confirmation claim advertised split-restricted-v1: %#v", claims)
	}

	// Failed registration must not confirm the capability.
	srv3 := newRestrictedTestServer(t)
	srv3.registerError = true
	d3, _ := newRestrictedTestDaemon(t, registryPath, srv3)
	if _, err := d3.registerBuiltinRuntimesForWorkspaceLocked(context.Background(), restrictedTestWorkspaceID, []map[string]string{restrictedBuiltinEntry("codex")}); err == nil {
		t.Fatalf("expected register failure")
	}
	if d3.allRuntimesRestrictedCapable([]string{unregisteredRuntimeID}) {
		t.Fatalf("failed registration confirmed restricted capability")
	}

	// Removing the registry revokes the capability and the next claim omits it.
	if err := os.Remove(registryPath); err != nil {
		t.Fatalf("remove registry: %v", err)
	}
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim after registry removal: %v", err)
	}
	claims = srv.claimsCopy()
	last := claims[len(claims)-1]
	if strings.Contains(last.Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim after registry removal still advertised split-restricted-v1: %q", last.Capabilities)
	}
	if d.restrictedRuntimeConfirmed(runtimeIDs[0]) {
		t.Fatalf("capability remained confirmed after registry removal")
	}

	// Restoring the registry still requires a fresh registration confirmation.
	writeRestrictedRegistryFile(t, filepath.Dir(registryPath), "gen-1", restrictedTestSpec(t, filepath.Dir(registryPath), "module-codex.wasm", mod, "codex", "model-a"))
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim after registry restore: %v", err)
	}
	claims = srv.claimsCopy()
	if strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("capability auto-restored without registration confirmation")
	}
	registerRestrictedTestRuntimes(t, d, srv, "codex")
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim after re-registration: %v", err)
	}
	claims = srv.claimsCopy()
	if !strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("split-restricted-v1 not restored after re-registration: %q", claims[len(claims)-1].Capabilities)
	}
}

func TestRestrictedCapabilityGenerationChangeRequiresReRegister(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, spec := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)
	runtimeIDs := registerRestrictedTestRuntimes(t, d, srv, "codex")

	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if last := srv.claimsCopy(); !strings.Contains(last[len(last)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("expected split capability on first claim")
	}

	// Bump generation: capability is revoked until registration is refreshed.
	writeRestrictedRegistryFile(t, filepath.Dir(registryPath), "gen-2", spec)
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim after generation bump: %v", err)
	}
	claims := srv.claimsCopy()
	if strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim after generation bump advertised split-restricted-v1: %q", claims[len(claims)-1].Capabilities)
	}
	registerRestrictedTestRuntimes(t, d, srv, "codex")
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, runtimeIDs, 4); err != nil {
		t.Fatalf("claim after re-register: %v", err)
	}
	claims = srv.claimsCopy()
	if !strings.Contains(claims[len(claims)-1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim after re-register did not restore split-restricted-v1: %q", claims[len(claims)-1].Capabilities)
	}
}

func TestRestrictedMixedRuntimeClaimsAreGroupedByCapability(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)
	runtimeIDs := registerRestrictedTestRuntimes(t, d, srv, "codex", "claude")
	if len(runtimeIDs) != 2 {
		t.Fatalf("runtime ids = %#v", runtimeIDs)
	}
	codexID, claudeID := runtimeIDs[0], runtimeIDs[1]

	// Shared claim with one eligible and one ineligible runtime must split into
	// two requests and never advertise the capability for the ineligible one.
	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, []string{codexID, claudeID}, 4); err != nil {
		t.Fatalf("mixed claim: %v", err)
	}
	claims := srv.claimsCopy()
	if len(claims) != 2 {
		t.Fatalf("mixed claim requests = %d, want 2: %#v", len(claims), claims)
	}
	if len(claims[0].RuntimeIDs) != 1 || claims[0].RuntimeIDs[0] != codexID ||
		!strings.Contains(claims[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("eligible claim = %#v", claims[0])
	}
	if len(claims[1].RuntimeIDs) != 1 || claims[1].RuntimeIDs[0] != claudeID ||
		strings.Contains(claims[1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("ineligible claim = %#v", claims[1])
	}

	// All-targets-ineligible claim is a single request with no split capability.
	srv2 := newRestrictedTestServer(t)
	d2, _ := newRestrictedTestDaemon(t, registryPath, srv2)
	unreg := "20000000-0000-4000-8000-000000000099"
	d2.mu.Lock()
	d2.runtimeIndex[unreg] = Runtime{ID: unreg, Provider: "claude", Status: "online"}
	d2.mu.Unlock()
	if _, err := d2.claimTasksWSFirst(context.Background(), d2.cfg.DaemonID, []string{unreg}, 4); err != nil {
		t.Fatalf("ineligible claim: %v", err)
	}
	claims = srv2.claimsCopy()
	if len(claims) != 1 || strings.Contains(claims[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("ineligible-only claim = %#v", claims)
	}
}

func TestRestrictedLegacyClaimCarriesPerRuntimeCapability(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	srv.batchUnsupported = true
	d, _ := newRestrictedTestDaemon(t, registryPath, srv)
	runtimeIDs := registerRestrictedTestRuntimes(t, d, srv, "codex", "claude")
	codexID, claudeID := runtimeIDs[0], runtimeIDs[1]

	if _, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, []string{codexID, claudeID}, 4); err != nil {
		t.Fatalf("legacy claim: %v", err)
	}
	legacy := srv.legacyClaimsCopy()
	if len(legacy) != 2 {
		t.Fatalf("legacy claim requests = %d, want 2: %#v", len(legacy), legacy)
	}
	if legacy[0].RuntimeIDs[0] != codexID || !strings.Contains(legacy[0].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("legacy eligible claim = %#v", legacy[0])
	}
	if legacy[1].RuntimeIDs[0] != claudeID || strings.Contains(legacy[1].Capabilities, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("legacy ineligible claim = %#v", legacy[1])
	}
}

func TestRestrictedClientCapabilityScopes(t *testing.T) {
	common := daemonCommonCapabilities()
	for _, cap := range common {
		if cap == protocol.DaemonCapabilitySplitRestrictedV1 {
			t.Fatalf("split-restricted-v1 must not be in daemonCommonCapabilities: %#v", common)
		}
	}
	wsFalse := daemonClientCapabilitiesForWS(false)
	if strings.Contains(wsFalse, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("WS capabilities without eligible runtimes include split: %q", wsFalse)
	}
	wsTrue := daemonClientCapabilitiesForWS(true)
	if !strings.Contains(wsTrue, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("WS capabilities for eligible runtimes missing split: %q", wsTrue)
	}
	split := restrictedSplitClaimCapabilities()
	if len(split) == 0 || split[len(split)-1] != protocol.DaemonCapabilitySplitRestrictedV1 {
		t.Fatalf("restricted split claim capabilities = %#v", split)
	}
	for _, cap := range common {
		if cap == protocol.DaemonCapabilitySplitRestrictedV1 {
			t.Fatalf("global common capabilities mutated: %#v", daemonCommonCapabilities())
		}
	}
}

func TestRestrictedTaskContextRejectedCases(t *testing.T) {
	mod := wasmTestModule{outputJSON: restrictedValidOutput("story")}
	registryPath, _ := restrictedTestRegistry(t, mod, "codex", "model-a")
	srv := newRestrictedTestServer(t)
	d, logs := newRestrictedTestDaemon(t, registryPath, srv)
	runtimeIDs := registerRestrictedTestRuntimes(t, d, srv, "codex")
	runtimeID := runtimeIDs[0]

	baseOpts := func() restrictedSplitTaskOptions {
		return restrictedSplitTaskOptions{RuntimeID: runtimeID}
	}
	cases := []struct {
		name string
		opts func() restrictedSplitTaskOptions
		raw  func(base []byte) []byte
	}{
		{
			name: "null split_candidate",
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				obj["split_candidate"] = nil
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "duplicate split_candidate key",
			raw: func(base []byte) []byte {
				return append([]byte(`{"split_candidate":null,`), base[1:]...)
			},
		},
		{
			name: "missing type",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.Typ = ""
				return o
			},
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				delete(obj["split_candidate"].(map[string]any), "type")
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "missing input",
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				delete(obj["split_candidate"].(map[string]any), "input")
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "missing batch id",
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				delete(obj["split_candidate"].(map[string]any), "batch_id")
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "missing attempt id",
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				delete(obj["split_candidate"].(map[string]any), "attempt_id")
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "missing restrictions",
			raw: func(base []byte) []byte {
				var obj map[string]any
				_ = json.Unmarshal(base, &obj)
				delete(obj["split_candidate"].(map[string]any), "restrictions")
				out, _ := json.Marshal(obj)
				return out
			},
		},
		{
			name: "tenant mismatch",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.TenantID = "90000000-0000-4000-8000-000000000001"
				return o
			},
		},
		{
			name: "workspace mismatch",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.WorkspaceID = "90000000-0000-4000-8000-000000000002"
				return o
			},
		},
		{
			name: "agent id mismatch",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"agent_id": "90000000-0000-4000-8000-000000000020"}
				return o
			},
		},
		{
			name: "missing model",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.Model = ""
				return o
			},
		},
		{
			name: "null input",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.Input = json.RawMessage("null")
				return o
			},
		},
		{
			name: "missing restriction",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.OmitKeys = []string{"isolated_read_only_input"}
				return o
			},
		},
		{
			name: "inverted restriction",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.Restrictions = map[string]any{"workspace_write_token": true}
				return o
			},
		},
		{
			name: "extra restriction key",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraRestriction = map[string]any{"allow_exec": true}
				return o
			},
		},
		{
			name: "auth token present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"auth_token": "SECRET_TASK_TOKEN_SENTINEL"}
				return o
			},
		},
		{
			name: "issue source present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"issue_id": "90000000-0000-4000-8000-000000000030"}
				return o
			},
		},
		{
			name: "chat source present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"chat_session_id": "90000000-0000-4000-8000-000000000031"}
				return o
			},
		},
		{
			name: "first turn issue present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"first_turn_issue": map[string]any{"title": "secret"}}
				return o
			},
		},
		{
			name: "agent instructions present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"agent": map[string]any{
					"id": restrictedTestAgentID, "name": "Restricted Test Agent", "model": "model-a",
					"instructions": "DO SOMETHING",
				}}
				return o
			},
		},
		{
			name: "agent custom env present",
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.ExtraTop = map[string]any{"agent": map[string]any{
					"id": restrictedTestAgentID, "name": "Restricted Test Agent", "model": "model-a",
					"custom_env": map[string]string{"TOKEN": "SECRET"},
				}}
				return o
			},
		},
	}
	// All five restriction keys must be individually required.
	for _, key := range []string{
		"isolated_read_only_input", "workspace_write_token", "disable_tools_write",
		"disable_network_write", "disable_user_proxy",
	} {
		key := key
		cases = append(cases, struct {
			name string
			opts func() restrictedSplitTaskOptions
			raw  func(base []byte) []byte
		}{
			name: "missing " + key,
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.OmitKeys = []string{key}
				return o
			},
		})
	}
	// All five restriction keys must individually reject inversion/null/wrong type.
	for _, tc := range []struct {
		key string
		val any
	}{
		{"isolated_read_only_input", false},
		{"isolated_read_only_input", nil},
		{"workspace_write_token", true},
		{"workspace_write_token", nil},
		{"disable_tools_write", false},
		{"disable_tools_write", "true"},
		{"disable_network_write", false},
		{"disable_network_write", nil},
		{"disable_user_proxy", false},
		{"disable_user_proxy", "x"},
	} {
		tc := tc
		cases = append(cases, struct {
			name string
			opts func() restrictedSplitTaskOptions
			raw  func(base []byte) []byte
		}{
			name: fmt.Sprintf("invalid %s=%v", tc.key, tc.val),
			opts: func() restrictedSplitTaskOptions {
				o := baseOpts()
				o.Restrictions = map[string]any{tc.key: tc.val}
				return o
			},
		})
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := baseOpts()
			if tc.opts != nil {
				opts = tc.opts()
			}
			if opts.TaskID == "" {
				opts.TaskID = restrictedTestTaskID
			}
			if opts.AgentID == "" {
				opts.AgentID = restrictedTestAgentID
			}
			if opts.RuntimeID == "" {
				opts.RuntimeID = runtimeID
			}
			if opts.Step == "" {
				opts.Step = "story"
			}
			if opts.TenantID == "" {
				opts.TenantID = restrictedTestTenantID
			}
			if opts.WorkspaceID == "" {
				opts.WorkspaceID = restrictedTestWorkspaceID
			}
			if opts.Model == "" && tc.name != "missing model" {
				opts.Model = "model-a"
			}
			if tc.name == "missing model" {
				// Remove the model from the agent payload explicitly.
				opts.Model = "model-a"
				if opts.ExtraTop == nil {
					opts.ExtraTop = map[string]any{}
				}
				opts.ExtraTop["agent"] = map[string]any{"id": restrictedTestAgentID, "name": "Restricted Test Agent"}
			}
			if tc.name == "missing type" {
				opts.Typ = "split_candidate"
			}
			if tc.name == "tenant mismatch" || tc.name == "workspace mismatch" {
				// The outer task must match the split context for a valid test;
				// build the split context with the mismatched tenant/workspace and
				// keep the outer task matching it, then tamper only one side via raw.
			}
			taskJSON := restrictedSplitTaskJSON(t, opts)
			if tc.raw != nil {
				taskJSON = tc.raw(taskJSON)
			}
			// Keep the outer task identity aligned with the split context.
			var decoded map[string]any
			if err := json.Unmarshal(taskJSON, &decoded); err == nil {
				if sc, ok := decoded["split_candidate"].(map[string]any); ok && tc.raw == nil {
					decoded["tenant_id"] = sc["tenant_id"]
					decoded["workspace_id"] = sc["workspace_id"]
					taskJSON, _ = json.Marshal(decoded)
				}
			}
			// For tenant/workspace mismatch we need explicit cross-field mismatch;
			// reapply outer fields after alignment for those cases.
			if tc.name == "tenant mismatch" {
				var obj map[string]any
				_ = json.Unmarshal(taskJSON, &obj)
				obj["tenant_id"] = "90000000-0000-4000-8000-000000000001"
				obj["split_candidate"].(map[string]any)["tenant_id"] = restrictedTestTenantID
				taskJSON, _ = json.Marshal(obj)
			}
			if tc.name == "workspace mismatch" {
				var obj map[string]any
				_ = json.Unmarshal(taskJSON, &obj)
				obj["workspace_id"] = "90000000-0000-4000-8000-000000000002"
				obj["split_candidate"].(map[string]any)["workspace_id"] = restrictedTestWorkspaceID
				taskJSON, _ = json.Marshal(obj)
			}

			// Decode through the real claim decoder (HTTP batch path), queue it,
			// and claim it back from the test server.
			srv.queueTask(runtimeID, taskJSON)
			result, err := d.claimTasksWSFirst(context.Background(), d.cfg.DaemonID, []string{runtimeID}, 1)
			if err != nil {
				t.Fatalf("claim: %v", err)
			}
			if len(result.Tasks) != 1 {
				t.Fatalf("claimed tasks = %d, want 1", len(result.Tasks))
			}
			task := result.Tasks[0]
			if tc.name == "duplicate split_candidate key" {
				if task.splitCandidateKeyCount != 2 {
					t.Fatalf("duplicate split_candidate count = %d, want 2", task.splitCandidateKeyCount)
				}
			} else if !task.hasSplitCandidateKey() {
				t.Fatalf("claim decoder lost split_candidate key presence")
			}
			beforeFail := len(srv.failsCopy())
			d.handleTask(context.Background(), *task, nil)
			fails := srv.failsCopy()
			if len(fails) != beforeFail+1 {
				t.Fatalf("fails = %d (before %d), want one restricted_context failure", len(fails), beforeFail)
			}
			last := fails[len(fails)-1]
			if last.Error != "restricted split execution failed: restricted_context" {
				t.Fatalf("failure error = %q", last.Error)
			}
			if last.FailureReason != string(taskfailure.ReasonAgentUnknown) {
				t.Fatalf("failure reason = %q, want %q", last.FailureReason, taskfailure.ReasonAgentUnknown)
			}
			if d.restrictedStarts.Load() != 0 {
				t.Fatalf("restricted module started %d times for invalid context", d.restrictedStarts.Load())
			}
		})
	}
	if strings.Contains(logs.String(), "restricted_trap") {
		t.Fatalf("invalid context test unexpectedly logged trap: %s", logs.String())
	}
}
