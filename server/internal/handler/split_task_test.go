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
	`, tenantID, testWorkspaceID, originatorID, "00000000-0000-4000-8000-000000088001", "00000000-0000-4000-8000-000000088002").Scan(&batchID); err != nil {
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
		_, _ = testPool.Exec(context.Background(), `DELETE FROM collab.split_batch WHERE id = $1::uuid`, batchID)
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
