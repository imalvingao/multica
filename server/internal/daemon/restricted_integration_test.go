package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// restrictedIntegrationEnv wires the real daemon restricted runner to the real
// daemon HTTP handlers (registration, claim, start, complete, fail, status)
// backed by the isolated PostgreSQL test database and the production collabv1
// split scheduler. No HTTP behavior is faked.
type restrictedIntegrationEnv struct {
	pool         *pgxpool.Pool
	fx           *testutil.Fixture
	userID       string
	tenantID     string
	workspaceID  string
	agentID      string
	runtimeID    string
	spec         restrictedModuleSpec
	registryPath string
	handler      *handler.Handler
	server       *httptest.Server
	daemon       *Daemon
	logs         *restrictedSafeBuffer
}

func newRestrictedIntegrationEnv(t *testing.T, mod wasmTestModule) *restrictedIntegrationEnv {
	t.Helper()
	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		t.Skip("DATABASE_URL is not set; skipping restricted real-handler/PostgreSQL integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("configure integration database from DATABASE_URL: %v", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		t.Fatalf("connect integration database from DATABASE_URL: %v", err)
	}
	t.Cleanup(pool.Close)
	t.Setenv("MULTICA_TENANT_MODE", "tenant")

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	fx := testutil.New(pool, "", "")
	userID := fx.User(t, "Restricted Integration User", "restricted-int-"+suffix+"@multica.ai")
	tenantID := fx.Insert(t, "tenant", testutil.Cols{
		"name":   "Restricted integration tenant " + suffix,
		"status": "active",
		"source": "platform",
	})
	workspaceID := fx.Workspace(t, "Restricted integration workspace "+suffix, "restricted-int-"+suffix, testutil.Cols{
		"tenant_id": tenantID,
	})
	fx.WorkspaceID = workspaceID
	fx.UserID = userID
	fx.Member(t, workspaceID, userID, "owner")
	fx.InsertNoID(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID,
		"user_id":   userID,
		"role":      "admin",
		"status":    "active",
	}, "tenant_id = $1::uuid AND user_id = $2::uuid", tenantID, userID)
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, query := range []string{
			`DELETE FROM collab.split_origin WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_node WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_attempt WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.split_batch WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.requirement WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.event WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.outbox WHERE tenant_id = $1::uuid`,
			`DELETE FROM audit_event WHERE tenant_id = $1::uuid`,
		} {
			_, _ = pool.Exec(cleanupCtx, query, tenantID)
		}
	})

	hub := realtime.NewHub()
	go hub.Run()
	h := handler.New(db.New(pool), pool, hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, handler.Config{AllowSignup: true})
	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-User-ID") == "" {
				r.Header.Set("X-User-ID", userID)
			}
			if r.Header.Get("X-Workspace-ID") == "" {
				r.Header.Set("X-Workspace-ID", workspaceID)
			}
			next.ServeHTTP(w, r)
		})
	})
	h.RegisterCollabV1Routes(router)
	if h.CollabSplitScheduler == nil {
		t.Fatal("RegisterCollabV1Routes did not initialize the split scheduler")
	}
	router.Post("/api/daemon/register", h.DaemonRegister)
	router.Post("/api/daemon/tasks/claim", h.ClaimTasksByRuntime)
	router.Post("/api/daemon/tasks/{taskId}/start", h.StartTask)
	router.Post("/api/daemon/tasks/{taskId}/complete", h.CompleteTask)
	router.Post("/api/daemon/tasks/{taskId}/fail", h.FailTask)
	router.Get("/api/daemon/tasks/{taskId}/status", h.GetTaskStatus)
	server := httptest.NewServer(router)
	t.Cleanup(server.Close)

	agentID := uuid.NewString()
	dir := t.TempDir()
	modulePath, digest := writeRestrictedModuleFile(t, dir, "module-codex.wasm", mod.build())
	spec := restrictedModuleSpec{
		ID:              "module-restricted-integration",
		RuntimeProvider: "codex",
		AgentID:         agentID,
		Model:           "model-a",
		Path:            modulePath,
		SHA256:          digest,
		MaxMemoryBytes:  16 << 20,
	}
	registryPath := writeRestrictedRegistryFile(t, dir, "gen-1", spec)

	logs := &restrictedSafeBuffer{}
	d := &Daemon{
		cfg: Config{
			DaemonID:              "restricted-integration-daemon",
			DeviceName:            "restricted-integration-device",
			CLIVersion:            "0.0.1",
			WorkspacesRoot:        t.TempDir(),
			RestrictedModulesPath: registryPath,
		},
		client:                  NewClient(server.URL),
		logger:                  slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		workspaces:              make(map[string]*workspaceState),
		runtimeIndex:            make(map[string]Runtime),
		wsRPC:                   newWSRPCClient(2 * time.Second),
		cancelPollInterval:      30 * time.Millisecond,
		restrictedWatchInterval: 10 * time.Millisecond,
	}
	resp, err := d.registerBuiltinRuntimesForWorkspaceLocked(ctx, workspaceID, []map[string]string{restrictedBuiltinEntry("codex")})
	if err != nil {
		t.Fatalf("register runtime through real handler: %v", err)
	}
	if len(resp.Runtimes) != 1 || resp.Runtimes[0].ID == "" {
		t.Fatalf("registered runtimes = %+v, want 1 runtime", resp.Runtimes)
	}
	rt := resp.Runtimes[0]
	d.mu.Lock()
	d.runtimeIndex[rt.ID] = Runtime{ID: rt.ID, Name: rt.Name, Provider: rt.Provider, Status: rt.Status, ProfileID: rt.ProfileID}
	d.mu.Unlock()
	runtimeID := rt.ID

	insertedAgentID := fx.Agent(t, "Restricted Integration Agent", runtimeID, testutil.Cols{
		"id":               agentID,
		"model":            "model-a",
		"runtime_mode":     "local",
		"lifecycle_status": "active",
		"visibility":       "workspace",
		"permission_mode":  "public_to",
	})
	if insertedAgentID != agentID {
		t.Fatalf("fixture agent id = %s, want module-bound %s", insertedAgentID, agentID)
	}

	return &restrictedIntegrationEnv{
		pool:         pool,
		fx:           fx,
		userID:       userID,
		tenantID:     tenantID,
		workspaceID:  workspaceID,
		agentID:      agentID,
		runtimeID:    runtimeID,
		spec:         spec,
		registryPath: registryPath,
		handler:      h,
		server:       server,
		daemon:       d,
		logs:         logs,
	}
}

func (e *restrictedIntegrationEnv) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("integration fixture exec %q: %v", query, err)
	}
}

func (e *restrictedIntegrationEnv) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("integration fixture count %q: %v", query, err)
	}
	return n
}

type restrictedIntegrationStorySeed struct {
	sourceID      string
	batchID       string
	mainAttemptID string
	mainTaskID    string
	oldAttemptID  string
	oldTaskID     string
	inputHash     string
	inputJSON     []byte
}

// seedStoryTask creates a generating batch whose reviewed epic node e1 already
// exists, one superseded old pending attempt and the current attempt/task pair
// for the story layer. The current task is queued for daemon claim; the old
// task is left running so its late completion can be exercised through the
// real completion handler.
func (e *restrictedIntegrationEnv) seedStoryTask(t *testing.T) restrictedIntegrationStorySeed {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	sourceID := uuid.NewString()
	templateID := uuid.NewString()
	baselineID := uuid.NewString()
	batchID := uuid.NewString()
	oldAttemptID := uuid.NewString()
	mainAttemptID := uuid.NewString()

	e.exec(t, `
		INSERT INTO collab.requirement (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, type, template_id, template_version, template_rev,
			title, state
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, 'feature', $5::uuid, 1, 1,
			'Restricted integration source requirement', 'in_progress'
		)`, sourceID, e.tenantID, e.workspaceID, e.userID, templateID)
	stepsJSON := `[{"kind":"epic","agent_id":null},{"kind":"story","agent_id":null}]`
	e.exec(t, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, actor, source_kind, source_id, source_rev,
			baseline_id, template_rev, snapshot_hash, steps, status
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 2,
			$4::uuid, $4::uuid, $4::uuid, 'requirement', $5::uuid, 1,
			$6::uuid, 1, $7, $8::jsonb, 'generating'
		)`, batchID, e.tenantID, e.workspaceID, e.userID, sourceID, baselineID, "snapshot-"+suffix, stepsJSON)
	reviewedFields := `{"title":"Reviewed Epic"}`
	e.exec(t, `
		INSERT INTO collab.split_node (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, local_id, parent_local_id, kind,
			fields, reason, origin, edited, original_fields, diff
		) VALUES (
			$1::uuid, 'workspace', $2::uuid, NULL, $2::uuid, 1,
			$3::uuid, $3::uuid, $4::uuid, 'e1', NULL, 'epic',
			$5::jsonb, 'reviewed epic', 'manual', false, $5::jsonb, '{}'::jsonb
		)`, e.tenantID, e.workspaceID, e.userID, batchID, reviewedFields)

	batch, berr := collabv1.NewPGSplitBatchStore(e.pool).GetBatch(ctx, e.tenantID, batchID)
	if berr != nil {
		t.Fatalf("load seeded batch: %+v", berr)
	}
	layerInput, allowed, berr := collabv1.BuildSplitLayerInput(batch, "story", collabv1.SplitCandidateSource{Kind: batch.Source.Kind})
	if berr != nil {
		t.Fatalf("build story layer input: %+v", berr)
	}
	if len(allowed) != 1 || allowed[0] != "e1" {
		t.Fatalf("story allowed parents = %#v, want [e1]", allowed)
	}
	inputJSON, err := json.Marshal(layerInput)
	if err != nil {
		t.Fatalf("marshal story layer input: %v", err)
	}
	inputHash := collabv1.SplitLayerInputHash(layerInput)

	e.exec(t, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, step, attempt, agent_id,
			input_hash, status, deadline
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $5::uuid, 'story', 1, $6::uuid,
			$7, 'pending', now() + interval '120 seconds'
		)`, oldAttemptID, e.tenantID, e.workspaceID, e.userID, batchID, e.agentID, inputHash)
	e.exec(t, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, step, attempt, agent_id,
			input_hash, status, deadline
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $5::uuid, 'story', 2, $6::uuid,
			$7, 'pending', now() + interval '120 seconds'
		)`, mainAttemptID, e.tenantID, e.workspaceID, e.userID, batchID, e.agentID, inputHash)

	newTask := func(attempt int, attemptID, status string) string {
		sc := service.SplitCandidateContext{
			Type:         service.SplitCandidateContextType,
			TenantID:     e.tenantID,
			WorkspaceID:  e.workspaceID,
			ScopeKind:    "workspace",
			ScopeKey:     e.workspaceID,
			BatchID:      batchID,
			Step:         "story",
			Attempt:      attempt,
			AttemptID:    attemptID,
			Input:        inputJSON,
			Restrictions: service.SplitCandidateRequiredRestrictions(),
		}
		rawContext, merr := json.Marshal(sc)
		if merr != nil {
			t.Fatalf("marshal split context: %v", merr)
		}
		taskID := e.fx.Task(t, e.agentID, testutil.Cols{
			"status":              status,
			"runtime_id":          e.runtimeID,
			"context":             string(rawContext),
			"tenant_id":           e.tenantID,
			"originator_user_id":  e.userID,
			"initiator_user_id":   e.userID,
			"accountable_user_id": e.userID,
			"originator_source":   "direct_human",
		})
		e.exec(t, `UPDATE collab.split_attempt SET task_id = $1::uuid, run_id = $1::uuid WHERE id = $2::uuid`, taskID, attemptID)
		return taskID
	}
	// Create the current task first so it is the older queued candidate and is
	// the one this single-slot claim picks; the old attempt's task stays queued
	// until the test marks it running for its late completion callback.
	mainTaskID := newTask(2, mainAttemptID, "queued")
	oldTaskID := newTask(1, oldAttemptID, "queued")

	return restrictedIntegrationStorySeed{
		sourceID:      sourceID,
		batchID:       batchID,
		mainAttemptID: mainAttemptID,
		mainTaskID:    mainTaskID,
		oldAttemptID:  oldAttemptID,
		oldTaskID:     oldTaskID,
		inputHash:     inputHash,
		inputJSON:     inputJSON,
	}
}

func (e *restrictedIntegrationEnv) postTaskAction(t *testing.T, taskID, action string, body map[string]any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal %s body: %v", action, err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, e.server.URL+"/api/daemon/tasks/"+taskID+"/"+action, bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("build %s request: %v", action, err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.server.Client().Do(req)
	if err != nil {
		t.Fatalf("post %s: %v", action, err)
	}
	return resp
}

func TestRestrictedRunnerRealClaimCompletionAndPostgres(t *testing.T) {
	storyOutput := `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Restricted Story"}}]}`
	mod := wasmTestModule{outputJSON: storyOutput}
	env := newRestrictedIntegrationEnv(t, mod)
	ctx := context.Background()

	var metadataRaw []byte
	if err := env.pool.QueryRow(ctx, `SELECT metadata FROM agent_runtime WHERE id = $1::uuid`, env.runtimeID).Scan(&metadataRaw); err != nil {
		t.Fatalf("load registered runtime metadata: %v", err)
	}
	var runtimeMeta struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(metadataRaw, &runtimeMeta); err != nil {
		t.Fatalf("decode runtime metadata: %v", err)
	}
	hasSplitCapability := false
	for _, cap := range runtimeMeta.Capabilities {
		if cap == protocol.DaemonCapabilitySplitRestrictedV1 {
			hasSplitCapability = true
		}
	}
	if !hasSplitCapability {
		t.Fatalf("runtime metadata after real registration = %s, want %s", metadataRaw, protocol.DaemonCapabilitySplitRestrictedV1)
	}

	seed := env.seedStoryTask(t)
	businessBefore := map[string]int{
		"epic":        env.count(t, `SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID),
		"story":       env.count(t, `SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID),
		"requirement": env.count(t, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`, env.tenantID),
		"issue":       env.count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID),
		"origin":      env.count(t, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantID),
	}

	claimed, err := env.daemon.claimTasksWSFirst(ctx, env.daemon.cfg.DaemonID, []string{env.runtimeID}, 1)
	if err != nil {
		t.Fatalf("claim through real handler: %v", err)
	}
	if len(claimed.Tasks) != 1 {
		t.Fatalf("claimed tasks = %d, want 1: %+v", len(claimed.Tasks), claimed.Tasks)
	}
	task := *claimed.Tasks[0]
	if task.ID != seed.mainTaskID || task.RuntimeID != env.runtimeID || task.AgentID != env.agentID {
		t.Fatalf("claimed task identity = id:%s runtime:%s agent:%s, want %s/%s/%s", task.ID, task.RuntimeID, task.AgentID, seed.mainTaskID, env.runtimeID, env.agentID)
	}
	if task.IssueID != "" || task.RemoteMCPDaemonToken != "" {
		t.Fatalf("restricted claim exposed issue or token: issue=%q token=%q", task.IssueID, task.RemoteMCPDaemonToken)
	}
	if len(task.SplitCandidate) == 0 {
		t.Fatalf("claimed task lacks split_candidate context: %+v", task)
	}
	var claimedContext service.SplitCandidateContext
	if err := json.Unmarshal(task.SplitCandidate, &claimedContext); err != nil {
		t.Fatalf("decode claimed split context: %v", err)
	}
	if claimedContext.BatchID != seed.batchID || claimedContext.Step != "story" ||
		claimedContext.Attempt != 2 || claimedContext.AttemptID != seed.mainAttemptID {
		t.Fatalf("claimed split identity = %+v, want batch %s step story attempt 2 attempt_id %s", claimedContext, seed.batchID, seed.mainAttemptID)
	}
	if claimedContext.WorkspaceID != env.workspaceID || claimedContext.TenantID != env.tenantID {
		t.Fatalf("claimed split scope = %+v", claimedContext)
	}

	env.daemon.handleTask(context.Background(), task, nil)
	if !strings.Contains(env.logs.String(), "reason=completed") {
		t.Fatalf("restricted execution was not audited as completed: %s", env.logs.String())
	}

	// Task/run identity and attempt linkage.
	var taskStatus, taskResult string
	if err := env.pool.QueryRow(ctx, `SELECT status, COALESCE(result::text, '') FROM agent_task_queue WHERE id = $1::uuid`, seed.mainTaskID).Scan(&taskStatus, &taskResult); err != nil {
		t.Fatalf("load main task row: %v", err)
	}
	if taskStatus != "completed" {
		t.Fatalf("main task status = %s, want completed", taskStatus)
	}
	var attemptID, attemptStatus, attemptInputHash, attemptOutputHash, attemptTaskID, attemptRunID, attemptStep string
	var attemptNo int
	if err := env.pool.QueryRow(ctx, `
		SELECT id::text, step, attempt, status, input_hash, output_hash, task_id::text, run_id::text
		FROM collab.split_attempt WHERE id = $1::uuid`, seed.mainAttemptID).Scan(
		&attemptID, &attemptStep, &attemptNo, &attemptStatus, &attemptInputHash, &attemptOutputHash, &attemptTaskID, &attemptRunID); err != nil {
		t.Fatalf("load main attempt row: %v", err)
	}
	if attemptStatus != "succeeded" {
		t.Fatalf("main attempt status = %s, want succeeded", attemptStatus)
	}
	if attemptStep != "story" || attemptNo != 2 || attemptID != seed.mainAttemptID {
		t.Fatalf("main attempt identity = id:%s step:%s attempt:%d", attemptID, attemptStep, attemptNo)
	}
	if attemptTaskID != seed.mainTaskID || attemptRunID != seed.mainTaskID {
		t.Fatalf("main attempt task/run = %s/%s, want task and run %s", attemptTaskID, attemptRunID, seed.mainTaskID)
	}
	if attemptInputHash != seed.inputHash {
		t.Fatalf("main attempt input_hash = %s, want %s", attemptInputHash, seed.inputHash)
	}
	outputSum := sha256.Sum256([]byte(storyOutput))
	if attemptOutputHash != hex.EncodeToString(outputSum[:]) {
		t.Fatalf("main attempt output_hash = %s, want sha256(output)", attemptOutputHash)
	}
	var storedOutput string
	if err := json.Unmarshal([]byte(taskResult), &struct {
		Output *string `json:"output"`
	}{Output: &storedOutput}); err != nil {
		t.Fatalf("decode stored task result: %v; result=%s", err, taskResult)
	}
	if storedOutput != storyOutput {
		t.Fatalf("stored completed output = %q, want %q", storedOutput, storyOutput)
	}

	// Exactly one candidate node was saved under the reviewed epic, and the
	// pre-existing reviewed node keeps its reviewed fields and metadata.
	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, seed.batchID); got != 2 {
		t.Fatalf("batch node count = %d, want reviewed epic + one story candidate", got)
	}
	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND kind = 'story'`, env.tenantID, seed.batchID); got != 1 {
		t.Fatalf("story candidate node count = %d, want exactly 1", got)
	}
	var candidateParent, candidateTitle, candidateOrigin, candidateAttempt string
	if err := env.pool.QueryRow(ctx, `
		SELECT parent_local_id, fields->>'title', origin, COALESCE(attempt_id::text, '')
		FROM collab.split_node
		WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND kind = 'story'`,
		env.tenantID, seed.batchID).Scan(&candidateParent, &candidateTitle, &candidateOrigin, &candidateAttempt); err != nil {
		t.Fatalf("load candidate story node: %v", err)
	}
	if candidateParent != "e1" || candidateTitle != "Restricted Story" || candidateOrigin != "agent" || candidateAttempt != seed.mainAttemptID {
		t.Fatalf("candidate story = parent:%s title:%s origin:%s attempt:%s", candidateParent, candidateTitle, candidateOrigin, candidateAttempt)
	}
	assertReviewedUnchanged := func(phase string) {
		t.Helper()
		got := env.loadReviewedNode(t, seed.batchID)
		want := restrictedReviewedNode{
			title: "Reviewed Epic", originalTitle: "Reviewed Epic",
			kind: "epic", origin: "manual", edited: false,
		}
		if got != want {
			t.Fatalf("%s: reviewed epic node changed: got %+v, want %+v", phase, got, want)
		}
	}
	assertReviewedUnchanged("after success")

	var batchStatus, treeHash string
	var batchRev int64
	if err := env.pool.QueryRow(ctx, `SELECT status, tree_hash, rev FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`, env.tenantID, seed.batchID).Scan(&batchStatus, &treeHash, &batchRev); err != nil {
		t.Fatalf("load batch row: %v", err)
	}
	if batchStatus != collabv1.SplitBatchStatusReview || treeHash == "" {
		t.Fatalf("batch after success = status:%s tree_hash:%q, want review with tree hash", batchStatus, treeHash)
	}

	assertBusinessUnchanged := func(phase string) {
		t.Helper()
		after := map[string]int{
			"epic":        env.count(t, `SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID),
			"story":       env.count(t, `SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID),
			"requirement": env.count(t, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`, env.tenantID),
			"issue":       env.count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID),
			"origin":      env.count(t, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantID),
		}
		for k, want := range businessBefore {
			if after[k] != want {
				t.Fatalf("%s: business count %s = %d, want %d (no business objects created before confirm)", phase, k, after[k], want)
			}
		}
	}
	assertBusinessUnchanged("after success")

	// Replaying the same completion callback must be idempotent and leave the
	// candidate, batch and attempt untouched.
	auditBeforeReplay := env.count(t, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid`, env.tenantID)
	resp := env.postTaskAction(t, seed.mainTaskID, "complete", map[string]any{"output": storyOutput})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("replayed complete status = %d, want 200", resp.StatusCode)
	}
	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, seed.batchID); got != 2 {
		t.Fatalf("after replay node count = %d, want 2", got)
	}
	var batchStatusAfterReplay string
	var batchRevAfterReplay int64
	if err := env.pool.QueryRow(ctx, `SELECT status, rev FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`, env.tenantID, seed.batchID).Scan(&batchStatusAfterReplay, &batchRevAfterReplay); err != nil {
		t.Fatalf("load batch after replay: %v", err)
	}
	if batchStatusAfterReplay != batchStatus || batchRevAfterReplay != batchRev {
		t.Fatalf("replay changed batch: status=%s rev=%d, want %s/%d", batchStatusAfterReplay, batchRevAfterReplay, batchStatus, batchRev)
	}
	if got := env.count(t, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid`, env.tenantID); got != auditBeforeReplay {
		t.Fatalf("replay wrote %d new audit rows, want 0", got-auditBeforeReplay)
	}

	// A late result from the older attempt 1 (still pending) arriving after the
	// newer attempt 2 already moved the batch to review must be dropped without
	// overwriting reviewed/candidate data.
	env.exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1::uuid`, seed.oldTaskID)
	staleOutput := `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Stale Overwrite"}}]}`
	resp = env.postTaskAction(t, seed.oldTaskID, "complete", map[string]any{"output": staleOutput})
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("late old-attempt complete status = %d, want 200", resp.StatusCode)
	}
	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, seed.batchID); got != 2 {
		t.Fatalf("after late old attempt node count = %d, want 2", got)
	}
	var oldTitle string
	if err := env.pool.QueryRow(ctx, `
		SELECT fields->>'title' FROM collab.split_node
		WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND kind = 'story'`,
		env.tenantID, seed.batchID).Scan(&oldTitle); err != nil {
		t.Fatalf("load story candidate after late attempt: %v", err)
	}
	if oldTitle != "Restricted Story" {
		t.Fatalf("late old attempt overwrote candidate title: %q", oldTitle)
	}
	var oldAttemptStatus string
	var oldOutputHash string
	if err := env.pool.QueryRow(ctx, `SELECT status, output_hash FROM collab.split_attempt WHERE id = $1::uuid`, seed.oldAttemptID).Scan(&oldAttemptStatus, &oldOutputHash); err != nil {
		t.Fatalf("load old attempt row: %v", err)
	}
	if oldAttemptStatus != "pending" || oldOutputHash != "" {
		t.Fatalf("late old attempt row changed: status=%s output_hash=%q", oldAttemptStatus, oldOutputHash)
	}
	var batchStatusAfterLate string
	var batchRevAfterLate int64
	var treeHashAfterLate string
	if err := env.pool.QueryRow(ctx, `SELECT status, rev, tree_hash FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`, env.tenantID, seed.batchID).Scan(&batchStatusAfterLate, &batchRevAfterLate, &treeHashAfterLate); err != nil {
		t.Fatalf("load batch after late attempt: %v", err)
	}
	if batchStatusAfterLate != batchStatus || batchRevAfterLate != batchRev || treeHashAfterLate != treeHash {
		t.Fatalf("late old attempt changed batch: status=%s rev=%d tree=%s, want %s/%d/%s",
			batchStatusAfterLate, batchRevAfterLate, treeHashAfterLate, batchStatus, batchRev, treeHash)
	}
	assertReviewedUnchanged("after replay and late attempt")
	assertBusinessUnchanged("after replay and late attempt")
}

func TestRestrictedRunnerRealPreCommitRevocationPreservesReviewedData(t *testing.T) {
	revokedOutput := `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Revoked Story"}}]}`
	mod := wasmTestModule{outputJSON: revokedOutput}
	env := newRestrictedIntegrationEnv(t, mod)
	ctx := context.Background()
	seed := env.seedStoryTask(t)

	businessBefore := map[string]int{
		"epic":        env.count(t, `SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID),
		"story":       env.count(t, `SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID),
		"requirement": env.count(t, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`, env.tenantID),
		"issue":       env.count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID),
		"origin":      env.count(t, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantID),
	}

	// Bump the registry generation while the attempt is in flight, before the
	// completion callback is decided. No new claim or manual refresh happens.
	env.daemon.restrictedBeforeCommitHook = func() {
		writeRestrictedRegistryFile(t, filepath.Dir(env.registryPath), "gen-2", env.spec)
	}

	claimed, err := env.daemon.claimTasksWSFirst(ctx, env.daemon.cfg.DaemonID, []string{env.runtimeID}, 1)
	if err != nil {
		t.Fatalf("claim through real handler: %v", err)
	}
	if len(claimed.Tasks) != 1 || claimed.Tasks[0].ID != seed.mainTaskID {
		t.Fatalf("claimed tasks = %+v, want main task %s", claimed.Tasks, seed.mainTaskID)
	}
	task := *claimed.Tasks[0]
	env.daemon.handleTask(ctx, task, nil)

	logs := env.logs.String()
	if !strings.Contains(logs, "reason="+restrictedReasonUnavailable) {
		t.Fatalf("revoked execution was not audited as unavailable: %s", logs)
	}
	if strings.Contains(logs, "reason=completed") {
		t.Fatalf("revoked execution reported completion: %s", logs)
	}
	if strings.Contains(logs, "reason="+restrictedReasonCallbackFailed) {
		t.Fatalf("revoked execution reported a callback transport failure instead of withdrawal: %s", logs)
	}

	var taskStatus, taskError string
	if err := env.pool.QueryRow(ctx, `
		SELECT status, COALESCE(error, '')
		FROM agent_task_queue WHERE id = $1::uuid`, seed.mainTaskID).Scan(&taskStatus, &taskError); err != nil {
		t.Fatalf("load revoked task row: %v", err)
	}
	if taskStatus != "failed" {
		t.Fatalf("revoked task status = %s (error=%q), want failed", taskStatus, taskError)
	}
	var attemptStatus, attemptOutputHash string
	if err := env.pool.QueryRow(ctx, `
		SELECT status, COALESCE(output_hash, '')
		FROM collab.split_attempt WHERE id = $1::uuid`, seed.mainAttemptID).Scan(&attemptStatus, &attemptOutputHash); err != nil {
		t.Fatalf("load revoked attempt row: %v", err)
	}
	if attemptStatus != "failed" || attemptOutputHash != "" {
		t.Fatalf("revoked attempt = status:%s output_hash:%q, want failed without output", attemptStatus, attemptOutputHash)
	}
	var batchStatusAfterRevocation string
	if err := env.pool.QueryRow(ctx, `SELECT status FROM collab.split_batch WHERE tenant_id = $1::uuid AND id = $2::uuid`, env.tenantID, seed.batchID).Scan(&batchStatusAfterRevocation); err != nil {
		t.Fatalf("load batch after revocation: %v", err)
	}
	if batchStatusAfterRevocation != collabv1.SplitBatchStatusFailed {
		t.Fatalf("batch status after revocation = %s, want failed", batchStatusAfterRevocation)
	}
	if got := env.count(t, `
		SELECT count(*) FROM audit_event
		WHERE tenant_id = $1::uuid AND target_id = $2::uuid
		  AND action = $3 AND result = 'failure'`,
		env.tenantID, seed.batchID, collabv1.SplitAuditLayerFailed); got != 1 {
		t.Fatalf("layer_failed failure audit count = %d, want 1", got)
	}

	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, seed.batchID); got != 1 {
		t.Fatalf("batch node count after revocation = %d, want only the reviewed epic", got)
	}
	if got := env.count(t, `SELECT count(*) FROM collab.split_node WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND kind = 'story'`, env.tenantID, seed.batchID); got != 0 {
		t.Fatalf("story candidate node count after revocation = %d, want 0", got)
	}
	gotReviewed := env.loadReviewedNode(t, seed.batchID)
	wantReviewed := restrictedReviewedNode{
		title: "Reviewed Epic", originalTitle: "Reviewed Epic",
		kind: "epic", origin: "manual", edited: false,
	}
	if gotReviewed != wantReviewed {
		t.Fatalf("reviewed epic node changed after revocation: got %+v, want %+v", gotReviewed, wantReviewed)
	}
	for name, before := range businessBefore {
		var after int
		switch name {
		case "epic":
			after = env.count(t, `SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID)
		case "story":
			after = env.count(t, `SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID)
		case "requirement":
			after = env.count(t, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`, env.tenantID)
		case "issue":
			after = env.count(t, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, env.workspaceID)
		case "origin":
			after = env.count(t, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantID)
		}
		if after != before {
			t.Fatalf("business object %s changed after revocation: before=%d after=%d", name, before, after)
		}
	}

	if env.daemon.restrictedClaimAllowed(env.runtimeID) {
		t.Fatal("revoked runtime still advertises split capability before refresh")
	}
	env.daemon.refreshRestrictedCapabilities()
	if env.daemon.restrictedClaimAllowed(env.runtimeID) {
		t.Fatal("capability restored by refresh alone without server registration confirmation")
	}
	if caps := strings.Join(env.daemon.restrictedClaimCapabilities(env.runtimeID), ","); strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim capabilities after withdrawal still include split: %s", caps)
	}
	if _, err := env.daemon.registerBuiltinRuntimesForWorkspaceLocked(ctx, env.workspaceID, []map[string]string{restrictedBuiltinEntry("codex")}); err != nil {
		t.Fatalf("re-register runtime through real handler: %v", err)
	}
	if !env.daemon.restrictedClaimAllowed(env.runtimeID) {
		t.Fatal("capability was not restored after server registration confirmation")
	}
	if caps := strings.Join(env.daemon.restrictedClaimCapabilities(env.runtimeID), ","); !strings.Contains(caps, protocol.DaemonCapabilitySplitRestrictedV1) {
		t.Fatalf("claim capabilities after re-registration = %s, want split advertised", caps)
	}
}

type restrictedReviewedNode struct {
	title         string
	originalTitle string
	kind          string
	parent        string
	origin        string
	edited        bool
	attemptID     string
	targetID      string
}

func (e *restrictedIntegrationEnv) loadReviewedNode(t *testing.T, batchID string) restrictedReviewedNode {
	t.Helper()
	var node restrictedReviewedNode
	if err := e.pool.QueryRow(context.Background(), `
		SELECT COALESCE(fields->>'title', ''), COALESCE(original_fields->>'title', ''),
		       kind, COALESCE(parent_local_id, ''), origin, edited,
		       COALESCE(attempt_id::text, ''), COALESCE(target_id::text, '')
		FROM collab.split_node
		WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND local_id = 'e1'`,
		e.tenantID, batchID).Scan(&node.title, &node.originalTitle, &node.kind, &node.parent, &node.origin, &node.edited, &node.attemptID, &node.targetID); err != nil {
		t.Fatalf("load reviewed epic node: %v", err)
	}
	return node
}
