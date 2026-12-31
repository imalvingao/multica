package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type splitClaimTestResponse struct {
	Task *struct {
		ID                   string                         `json:"id"`
		IssueID              string                         `json:"issue_id"`
		WorkspaceID          string                         `json:"workspace_id"`
		AuthToken            string                         `json:"auth_token"`
		RemoteMCPDaemonToken string                         `json:"remote_mcp_daemon_token"`
		AppsGatewayToken     string                         `json:"apps_gateway_token"`
		SplitCandidate       *service.SplitCandidateContext `json:"split_candidate"`
		Agent                *struct {
			ID string `json:"id"`
		} `json:"agent"`
	} `json:"task"`
}

type splitTaskSeed struct {
	taskID      string
	batchID     string
	attemptID   string
	agentID     string
	runtimeID   string
	context     service.SplitCandidateContext
	tenantID    string
	workspaceID string
}

const splitRestrictedCapabilities = protocol.DaemonCapabilitySplitRestrictedV1

func splitTestTenantID(t *testing.T, ctx context.Context) string {
	t.Helper()
	var tenantID string
	if err := testPool.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id = $1::uuid`, testWorkspaceID).Scan(&tenantID); err != nil {
		t.Fatalf("load workspace tenant: %v", err)
	}
	if tenantID == "" {
		t.Fatal("workspace tenant_id is empty")
	}
	return tenantID
}

func seedSplitCandidateTask(
	t *testing.T,
	ctx context.Context,
	runtimeID, agentID, originatorID string,
	mutateAttempt func(attemptID, batchID string),
) splitTaskSeed {
	t.Helper()
	tenantID := splitTestTenantID(t, ctx)
	// Claim-time source/step authorization uses the B7 authorizer, which
	// requires an active tenant membership in addition to the workspace role.
	if _, err := testPool.Exec(ctx, `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, 'member', 'active')
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET status = 'active'
	`, tenantID, originatorID); err != nil {
		t.Fatalf("seed tenant membership: %v", err)
	}
	var sourceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO collab.requirement (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, type, template_id, template_version, template_rev,
			title, state
		) VALUES (
			$1::uuid, 'workspace', $2::uuid, NULL, $2::uuid, 1,
			$3::uuid, $3::uuid, 'feature', $4::uuid, 1, 1,
			'Split source requirement', 'in_progress'
		)
		RETURNING id
	`, tenantID, testWorkspaceID, originatorID, "00000000-0000-4000-8000-000000099001").Scan(&sourceID); err != nil {
		t.Fatalf("seed split source requirement: %v", err)
	}
	var batchID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO collab.split_batch (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, actor, source_kind, source_id, source_rev,
			baseline_id, template_rev, snapshot_hash, steps, status
		) VALUES (
			$1::uuid, 'workspace', $2::uuid, NULL, $2::uuid, 1,
			$3::uuid, $3::uuid, $3::uuid, 'requirement', $4::uuid, 1,
			$5::uuid, 1, 'snapshot-hash', '[]'::jsonb, 'generating'
		)
		RETURNING id
	`, tenantID, testWorkspaceID, originatorID, sourceID, "00000000-0000-4000-8000-000000088002").Scan(&batchID); err != nil {
		t.Fatalf("seed split batch: %v", err)
	}
	var attemptID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO collab.split_attempt (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, step, attempt, agent_id,
			input_hash, status, deadline
		) VALUES (
			$1::uuid, 'workspace', $2::uuid, NULL, $2::uuid, 1,
			$3::uuid, $3::uuid, $4::uuid, 'epic', 1, $5::uuid,
			'input-hash', 'pending', now() + interval '120 seconds'
		)
		RETURNING id
	`, tenantID, testWorkspaceID, originatorID, batchID, agentID).Scan(&attemptID); err != nil {
		t.Fatalf("seed split attempt: %v", err)
	}
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = testPool.Exec(bg, `DELETE FROM collab.split_attempt WHERE batch_id = $1::uuid`, batchID)
		_, _ = testPool.Exec(bg, `DELETE FROM collab.split_batch WHERE id = $1::uuid`, batchID)
		_, _ = testPool.Exec(bg, `DELETE FROM collab.requirement WHERE id = $1::uuid`, sourceID)
		_, _ = testPool.Exec(bg, `DELETE FROM tenant_membership WHERE tenant_id = $1::uuid AND user_id = $2::uuid`, tenantID, originatorID)
	})
	if mutateAttempt != nil {
		mutateAttempt(attemptID, batchID)
	}
	sc := service.SplitCandidateContext{
		Type:         service.SplitCandidateContextType,
		TenantID:     tenantID,
		WorkspaceID:  testWorkspaceID,
		ScopeKind:    "workspace",
		ScopeKey:     testWorkspaceID,
		BatchID:      batchID,
		Step:         "epic",
		Attempt:      1,
		AttemptID:    attemptID,
		Input:        json.RawMessage(`{"source":{"title":"Add filter"},"parents":[]}`),
		Restrictions: service.SplitCandidateRequiredRestrictions(),
	}
	raw, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("marshal split context: %v", err)
	}
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"context":             string(raw),
		"originator_user_id":  originatorID,
		"initiator_user_id":   originatorID,
		"accountable_user_id": originatorID,
		"originator_source":   "direct_human",
	})
	if _, err := testPool.Exec(ctx, `UPDATE collab.split_attempt SET task_id = $1::uuid, run_id = $1::uuid WHERE id = $2::uuid`, taskID, attemptID); err != nil {
		t.Fatalf("link split attempt: %v", err)
	}
	return splitTaskSeed{
		taskID: taskID, batchID: batchID, attemptID: attemptID,
		agentID: agentID, runtimeID: runtimeID, context: sc,
		tenantID: tenantID, workspaceID: testWorkspaceID,
	}
}

func splitClaimRequest(runtimeID, capabilities string) *http.Request {
	req := newOwnerDaemonRequest("POST", "/api/daemon/runtimes/"+runtimeID+"/tasks/claim", nil)
	req = withURLParam(req, "runtimeId", runtimeID)
	if capabilities != "" {
		req.Header.Set("X-Client-Capabilities", capabilities)
	}
	return req
}

func callSplitClaim(t *testing.T, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.ClaimTaskByRuntime(w, req)
	return w
}

func splitTestRuntimeAndAgent(t *testing.T, ctx context.Context, metadata string) (string, string) {
	t.Helper()
	runtimeID := dbfx.Runtime(t, "split restricted runtime", testutil.Cols{
		"metadata": testutil.Raw("'" + metadata + "'::jsonb"),
	})
	agentID := dbfx.Agent(t, "split restricted agent", runtimeID, testutil.Cols{
		"lifecycle_status": "active",
		"visibility":       "workspace",
		"permission_mode":  "public_to",
	})
	return runtimeID, agentID
}

func TestSplitCandidateClaimRestrictedNoWriteToken(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
	seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)

	rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
	if rec.Code != http.StatusOK {
		t.Fatalf("claim status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp splitClaimTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode claim: %v body=%s", err, rec.Body.String())
	}
	if resp.Task == nil {
		t.Fatalf("claim returned no task: %s", rec.Body.String())
	}
	task := resp.Task
	if task.ID != seed.taskID {
		t.Fatalf("claimed task = %s, want %s", task.ID, seed.taskID)
	}
	if task.AuthToken != "" || task.RemoteMCPDaemonToken != "" || task.AppsGatewayToken != "" {
		t.Fatalf("restricted split claim exposed a token: %+v", task)
	}
	if task.IssueID != "" {
		t.Fatalf("split candidate claim exposed placeholder issue %q", task.IssueID)
	}
	if task.WorkspaceID != seed.workspaceID || task.SplitCandidate == nil {
		t.Fatalf("split candidate payload = %+v", task)
	}
	sc := task.SplitCandidate
	if sc.BatchID != seed.batchID || sc.Step != "epic" || sc.Attempt != 1 || sc.AttemptID != seed.attemptID {
		t.Fatalf("split candidate identity = %+v, want batch %s attempt %s", sc, seed.batchID, seed.attemptID)
	}
	if sc.Restrictions != service.SplitCandidateRequiredRestrictions() {
		t.Fatalf("split candidate restrictions = %+v", sc.Restrictions)
	}
	if !sc.Restrictions.IsolatedReadOnlyInput || sc.Restrictions.WorkspaceWriteToken ||
		!sc.Restrictions.DisableToolsWrite || !sc.Restrictions.DisableNetworkWrite || !sc.Restrictions.DisableUserProxy {
		t.Fatalf("restricted guarantees missing: %+v", sc.Restrictions)
	}
	if len(sc.Input) == 0 {
		t.Fatal("split candidate input missing")
	}
	if task.Agent == nil || task.Agent.ID != agentID {
		t.Fatalf("split candidate agent = %+v, want %s", task.Agent, agentID)
	}

	// The task row stays issue-less and no task token was minted.
	var issueID *string
	var status string
	if err := testPool.QueryRow(ctx, `SELECT issue_id::text, status FROM agent_task_queue WHERE id = $1::uuid`, seed.taskID).Scan(&issueID, &status); err != nil {
		t.Fatalf("load task row: %v", err)
	}
	if issueID != nil {
		t.Fatalf("split candidate task created placeholder issue %s", *issueID)
	}
	if status != "dispatched" {
		t.Fatalf("task status = %s, want dispatched", status)
	}
	var tokenCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM task_token WHERE task_id = $1::uuid`, seed.taskID).Scan(&tokenCount); err != nil {
		t.Fatalf("count task tokens: %v", err)
	}
	if tokenCount != 0 {
		t.Fatalf("restricted split task minted %d task tokens, want 0", tokenCount)
	}
	var linkedTask, linkedRun *string
	if err := testPool.QueryRow(ctx, `SELECT task_id::text, run_id::text FROM collab.split_attempt WHERE id = $1::uuid`, seed.attemptID).Scan(&linkedTask, &linkedRun); err != nil {
		t.Fatalf("load split attempt: %v", err)
	}
	if linkedTask == nil || *linkedTask != seed.taskID || linkedRun == nil || *linkedRun != seed.taskID {
		t.Fatalf("attempt link = %v / %v, want task and run %s", linkedTask, linkedRun, seed.taskID)
	}
}

func TestSplitCandidateBatchClaimRestrictedNoWriteToken(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
	seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
	rec := postBatchClaimWithCapabilities(t, testWorkspaceID, []string{runtimeID}, 1, splitRestrictedCapabilities)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch claim status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Tasks []struct {
			ID                   string                         `json:"id"`
			IssueID              string                         `json:"issue_id"`
			AuthToken            string                         `json:"auth_token"`
			RemoteMCPDaemonToken string                         `json:"remote_mcp_daemon_token"`
			SplitCandidate       *service.SplitCandidateContext `json:"split_candidate"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode batch claim: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Tasks) != 1 || resp.Tasks[0].ID != seed.taskID {
		t.Fatalf("batch claimed tasks = %+v, want %s", resp.Tasks, seed.taskID)
	}
	task := resp.Tasks[0]
	if task.AuthToken != "" || task.RemoteMCPDaemonToken != "" || task.IssueID != "" {
		t.Fatalf("batch split claim exposed token or issue: %+v", task)
	}
	if task.SplitCandidate == nil || task.SplitCandidate.AttemptID != seed.attemptID || task.SplitCandidate.Restrictions != service.SplitCandidateRequiredRestrictions() {
		t.Fatalf("batch split candidate = %+v", task.SplitCandidate)
	}
	var tokenCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM task_token WHERE task_id = $1::uuid`, seed.taskID).Scan(&tokenCount); err != nil {
		t.Fatalf("count task tokens: %v", err)
	}
	if tokenCount != 0 {
		t.Fatalf("batch split claim minted %d task tokens", tokenCount)
	}
}

func TestSplitCandidateClaimRejectsUnsupportedRuntime(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	for _, tc := range []struct {
		name         string
		metadata     string
		capabilities string
	}{
		{"runtime never advertised capability", `{}`, splitRestrictedCapabilities},
		{"claim request lacks capability", `{"capabilities":["split-restricted-v1"]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, tc.metadata)
			seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
			rec := callSplitClaim(t, splitClaimRequest(runtimeID, tc.capabilities))
			assertSplitTaskNotDelivered(t, rec)
			var status string
			var failureReason *string
			if err := testPool.QueryRow(ctx, `SELECT status, failure_reason::text FROM agent_task_queue WHERE id = $1::uuid`, seed.taskID).Scan(&status, &failureReason); err != nil {
				t.Fatalf("load task row: %v", err)
			}
			if status == "dispatched" || status == "queued" {
				t.Fatalf("unsupported runtime left task %s", status)
			}
			if failureReason == nil || *failureReason != "agent_error.runtime_version_unsupported" {
				t.Fatalf("failure reason = %v, want agent_error.runtime_version_unsupported", failureReason)
			}
			var tokenCount int
			if err := testPool.QueryRow(ctx, `SELECT count(*) FROM task_token WHERE task_id = $1::uuid`, seed.taskID).Scan(&tokenCount); err != nil {
				t.Fatalf("count task tokens: %v", err)
			}
			if tokenCount != 0 {
				t.Fatalf("unsupported runtime claim minted %d task tokens", tokenCount)
			}
		})
	}
}

// TestSplitCandidateRegistrationCapabilitiesPerRuntime verifies that the
// daemon registration body carries a per-runtime capability list, the server
// persists it per runtime even when the request-wide header advertises split,
// and a claim succeeds only for the runtime whose stored registration and claim
// request both carry split-restricted-v1.
func TestSplitCandidateRegistrationCapabilitiesPerRuntime(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	daemonID := "test-daemon-split-capabilities"
	cleanup := func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE workspace_id = $1::uuid AND daemon_id = $2`, testWorkspaceID, daemonID)
	}
	cleanup()
	t.Cleanup(cleanup)

	req := newDaemonTokenRequest("POST", "/api/daemon/register", map[string]any{
		"workspace_id": testWorkspaceID,
		"daemon_id":    daemonID,
		"device_name":  "test-device",
		"runtimes": []map[string]any{
			{"name": "split capable", "type": "claude", "version": "1.0.0", "status": "online", "capabilities": "local-worktree-v1,split-restricted-v1"},
			{"name": "split plain", "type": "codex", "version": "1.0.0", "status": "online", "capabilities": "local-worktree-v1"},
		},
	}, testWorkspaceID, daemonID)
	// A legacy request-wide header must not override the per-runtime list.
	req.Header.Set("X-Client-Capabilities", splitRestrictedCapabilities)
	w := testutil.Call(t, testHandler.DaemonRegister, req).Want(http.StatusOK)
	var resp struct {
		Runtimes []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"runtimes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode register response: %v body=%s", err, w.Body.String())
	}
	ids := map[string]string{}
	for _, rt := range resp.Runtimes {
		ids[rt.Provider] = rt.ID
	}
	if ids["claude"] == "" || ids["codex"] == "" {
		t.Fatalf("register response runtimes = %+v", resp.Runtimes)
	}
	// Each runtime runs in its own subtest so the fixtures it creates (including
	// the seed helper's fixed requirement title) are cleaned up before the next
	// runtime starts, independent of iteration order.
	for _, tc := range []struct {
		provider  string
		wantSplit bool
	}{
		{provider: "claude", wantSplit: true},
		{provider: "codex", wantSplit: false},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			provider, wantSplit := tc.provider, tc.wantSplit
			runtimeID := ids[provider]
			var metadata []byte
			if err := testPool.QueryRow(ctx, `SELECT metadata FROM agent_runtime WHERE id = $1::uuid`, runtimeID).Scan(&metadata); err != nil {
				t.Fatalf("load %s runtime metadata: %v", provider, err)
			}
			var meta struct {
				Capabilities []string `json:"capabilities"`
			}
			if err := json.Unmarshal(metadata, &meta); err != nil {
				t.Fatalf("decode %s metadata: %v", provider, err)
			}
			hasSplit := false
			for _, capability := range meta.Capabilities {
				if capability == splitRestrictedCapabilities {
					hasSplit = true
				}
			}
			if hasSplit != wantSplit {
				t.Fatalf("%s stored capabilities = %v, want split=%t", provider, meta.Capabilities, wantSplit)
			}
			agentID := dbfx.Agent(t, "split registered "+provider+" agent", runtimeID, testutil.Cols{
				"lifecycle_status": "active",
				"visibility":       "workspace",
				"permission_mode":  "public_to",
			})
			seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
			rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
			if wantSplit {
				if rec.Code != http.StatusOK {
					t.Fatalf("%s claim status = %d body=%s", provider, rec.Code, rec.Body.String())
				}
				var claim splitClaimTestResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &claim); err != nil {
					t.Fatalf("decode %s claim: %v", provider, err)
				}
				if claim.Task == nil || claim.Task.ID != seed.taskID || claim.Task.SplitCandidate == nil {
					t.Fatalf("%s claim did not deliver candidate: %s", provider, rec.Body.String())
				}
				return
			}
			assertSplitTaskNotDelivered(t, rec)
			assertSplitTaskBlocked(t, ctx, seed.taskID)
		})
	}
}

func TestSplitCandidateClaimBlocksRevokedAgentAndInitiator(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	t.Run("agent paused before claim", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		if _, err := testPool.Exec(ctx, `UPDATE agent SET lifecycle_status = 'paused', paused_at = now() WHERE id = $1::uuid`, agentID); err != nil {
			t.Fatalf("pause agent: %v", err)
		}
		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		assertSplitTaskBlocked(t, ctx, seed.taskID)
	})

	t.Run("runtime capability revoked after enqueue", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET metadata = '{}'::jsonb WHERE id = $1::uuid`, runtimeID); err != nil {
			t.Fatalf("revoke runtime capability: %v", err)
		}
		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		assertSplitTaskBlocked(t, ctx, seed.taskID)
	})

	t.Run("agent banned by workspace config", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		var originalSettings []byte
		if err := testPool.QueryRow(ctx, `SELECT settings FROM workspace WHERE id = $1::uuid`, testWorkspaceID).Scan(&originalSettings); err != nil {
			t.Fatalf("load workspace settings: %v", err)
		}
		t.Cleanup(func() {
			_, _ = testPool.Exec(context.Background(), `UPDATE workspace SET settings = $2::jsonb WHERE id = $1::uuid`, testWorkspaceID, string(originalSettings))
		})
		if _, err := testPool.Exec(ctx, `
			UPDATE workspace
			SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), '{split_config}', jsonb_build_object('banned_agents', jsonb_build_array($2::text)))
			WHERE id = $1::uuid
		`, testWorkspaceID, agentID); err != nil {
			t.Fatalf("ban split agent: %v", err)
		}
		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		assertSplitTaskBlocked(t, ctx, seed.taskID)
	})

	t.Run("attempt cancelled before claim", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, func(attemptID, _ string) {
			if _, err := testPool.Exec(ctx, `UPDATE collab.split_attempt SET status = 'cancelled' WHERE id = $1::uuid`, attemptID); err != nil {
				t.Fatalf("cancel attempt: %v", err)
			}
		})
		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		assertSplitTaskBlocked(t, ctx, seed.taskID)
	})
}

func assertSplitTaskNotDelivered(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"task":null`) {
		t.Fatalf("rejected split claim = %d body=%s, want 200 with null task", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"split_candidate"`) || strings.Contains(rec.Body.String(), `"auth_token"`) {
		t.Fatalf("rejected split claim leaked payload: %s", rec.Body.String())
	}
}

func assertSplitTaskBlocked(t *testing.T, ctx context.Context, taskID string) {
	t.Helper()
	var status string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1::uuid`, taskID).Scan(&status); err != nil {
		t.Fatalf("load task status: %v", err)
	}
	if status == "dispatched" || status == "queued" || status == "running" {
		t.Fatalf("rejected split task remained %s", status)
	}
	var tokenCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM task_token WHERE task_id = $1::uuid`, taskID).Scan(&tokenCount); err != nil {
		t.Fatalf("count task tokens: %v", err)
	}
	if tokenCount != 0 {
		t.Fatalf("rejected split task minted %d task tokens", tokenCount)
	}
}

type splitBusinessRowCounts struct {
	Requirements int
	Issues       int
	Epics        int
	Stories      int
}

func splitBusinessCounts(t *testing.T, ctx context.Context) splitBusinessRowCounts {
	t.Helper()
	var counts splitBusinessRowCounts
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM collab.requirement WHERE workspace_id = $1::uuid`, testWorkspaceID).Scan(&counts.Requirements); err != nil {
		t.Fatalf("count requirements: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, testWorkspaceID).Scan(&counts.Issues); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM collab.epic WHERE workspace_id = $1::uuid`, testWorkspaceID).Scan(&counts.Epics); err != nil {
		t.Fatalf("count epics: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM collab.story WHERE workspace_id = $1::uuid`, testWorkspaceID).Scan(&counts.Stories); err != nil {
		t.Fatalf("count stories: %v", err)
	}
	return counts
}

func seedSplitSourceReadDenyPolicy(t *testing.T, ctx context.Context, tenantID, workspaceID, userID string) {
	t.Helper()
	seedSplitActionDenyPolicy(t, ctx, tenantID, workspaceID, userID, "requirement.read")
}

func seedSplitActionDenyPolicy(t *testing.T, ctx context.Context, tenantID, workspaceID, userID, action string) {
	t.Helper()
	var policyID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO collab.policy (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, action, subject_kind, subject_id, effect
		) VALUES (
			$1::uuid, 'workspace', $2::uuid, NULL, $2::uuid, 1,
			$3::uuid, $3::uuid, $4, 'user', $3::uuid, 'deny'
		)
		RETURNING id
	`, tenantID, workspaceID, userID, action).Scan(&policyID); err != nil {
		t.Fatalf("seed %s deny policy: %v", action, err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM collab.policy WHERE id = $1::uuid`, policyID)
	})
}

func assertSplitWorkspaceMemberRetained(t *testing.T, ctx context.Context) {
	t.Helper()
	var role string
	if err := testPool.QueryRow(ctx, `SELECT role FROM member WHERE workspace_id = $1::uuid AND user_id = $2::uuid`, testWorkspaceID, testUserID).Scan(&role); err != nil {
		t.Fatalf("load workspace member: %v", err)
	}
	if role != "owner" && role != "admin" && role != "member" {
		t.Fatalf("workspace member role = %q, want active role retained", role)
	}
}

// TestSplitCandidateClaimBlocksRevokedSourcePermission verifies that a
// workspace member who keeps their membership but loses current source read
// permission cannot receive candidate input through either the single or
// batch claim endpoint. The normal claim control proves the same fixture is
// dispatchable while permission remains.
func TestSplitCandidateClaimBlocksRevokedSourcePermission(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	t.Run("normal claim control", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		if rec.Code != http.StatusOK {
			t.Fatalf("control claim status = %d body=%s", rec.Code, rec.Body.String())
		}
		var resp splitClaimTestResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode control claim: %v body=%s", err, rec.Body.String())
		}
		if resp.Task == nil || resp.Task.ID != seed.taskID || resp.Task.SplitCandidate == nil {
			t.Fatalf("control claim did not deliver candidate: %s", rec.Body.String())
		}
	})

	t.Run("single claim after source read revoked", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		before := splitBusinessCounts(t, ctx)
		seedSplitSourceReadDenyPolicy(t, ctx, seed.tenantID, seed.workspaceID, testUserID)
		assertSplitWorkspaceMemberRetained(t, ctx)

		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		if strings.Contains(rec.Body.String(), "Add filter") || strings.Contains(rec.Body.String(), `"input"`) {
			t.Fatalf("revoked single claim leaked candidate input: %s", rec.Body.String())
		}
		assertSplitTaskBlocked(t, ctx, seed.taskID)
		if after := splitBusinessCounts(t, ctx); after != before {
			t.Fatalf("revoked single claim created business rows: before=%v after=%v", before, after)
		}
	})

	t.Run("single claim after step permission revoked", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		before := splitBusinessCounts(t, ctx)
		seedSplitActionDenyPolicy(t, ctx, seed.tenantID, seed.workspaceID, testUserID, "epic.create")
		assertSplitWorkspaceMemberRetained(t, ctx)

		rec := callSplitClaim(t, splitClaimRequest(runtimeID, splitRestrictedCapabilities))
		assertSplitTaskNotDelivered(t, rec)
		if strings.Contains(rec.Body.String(), "Add filter") || strings.Contains(rec.Body.String(), `"input"`) {
			t.Fatalf("revoked step single claim leaked candidate input: %s", rec.Body.String())
		}
		assertSplitTaskBlocked(t, ctx, seed.taskID)
		if after := splitBusinessCounts(t, ctx); after != before {
			t.Fatalf("revoked step single claim created business rows: before=%v after=%v", before, after)
		}
	})

	t.Run("batch claim after step permission revoked", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		before := splitBusinessCounts(t, ctx)
		seedSplitActionDenyPolicy(t, ctx, seed.tenantID, seed.workspaceID, testUserID, "epic.create")
		assertSplitWorkspaceMemberRetained(t, ctx)

		rec := postBatchClaimWithCapabilities(t, testWorkspaceID, []string{runtimeID}, 1, splitRestrictedCapabilities)
		if rec.Code != http.StatusOK {
			t.Fatalf("revoked step batch claim status = %d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"split_candidate"`) || strings.Contains(rec.Body.String(), "Add filter") || strings.Contains(rec.Body.String(), `"auth_token"`) {
			t.Fatalf("revoked step batch claim leaked payload: %s", rec.Body.String())
		}
		var resp struct {
			Tasks []json.RawMessage `json:"tasks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode revoked step batch claim: %v body=%s", err, rec.Body.String())
		}
		if len(resp.Tasks) != 0 {
			t.Fatalf("revoked step batch claim delivered %d tasks, want 0", len(resp.Tasks))
		}
		assertSplitTaskBlocked(t, ctx, seed.taskID)
		if after := splitBusinessCounts(t, ctx); after != before {
			t.Fatalf("revoked step batch claim created business rows: before=%v after=%v", before, after)
		}
	})

	t.Run("batch claim after source read revoked", func(t *testing.T) {
		runtimeID, agentID := splitTestRuntimeAndAgent(t, ctx, `{"capabilities":["split-restricted-v1"]}`)
		seed := seedSplitCandidateTask(t, ctx, runtimeID, agentID, testUserID, nil)
		before := splitBusinessCounts(t, ctx)
		seedSplitSourceReadDenyPolicy(t, ctx, seed.tenantID, seed.workspaceID, testUserID)
		assertSplitWorkspaceMemberRetained(t, ctx)

		rec := postBatchClaimWithCapabilities(t, testWorkspaceID, []string{runtimeID}, 1, splitRestrictedCapabilities)
		if rec.Code != http.StatusOK {
			t.Fatalf("revoked batch claim status = %d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), `"split_candidate"`) || strings.Contains(rec.Body.String(), "Add filter") || strings.Contains(rec.Body.String(), `"auth_token"`) {
			t.Fatalf("revoked batch claim leaked payload: %s", rec.Body.String())
		}
		var resp struct {
			Tasks []json.RawMessage `json:"tasks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode revoked batch claim: %v body=%s", err, rec.Body.String())
		}
		if len(resp.Tasks) != 0 {
			t.Fatalf("revoked batch claim delivered %d tasks, want 0", len(resp.Tasks))
		}
		assertSplitTaskBlocked(t, ctx, seed.taskID)
		if after := splitBusinessCounts(t, ctx); after != before {
			t.Fatalf("revoked batch claim created business rows: before=%v after=%v", before, after)
		}
	})
}
