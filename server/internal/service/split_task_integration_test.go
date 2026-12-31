package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func splitITUUID(prefix string, n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%s%010d", prefix, n)
}

func TestEnqueueSplitCandidateTaskIntegration(t *testing.T) {
	pool := sharedTestPool(t)
	ctx := context.Background()
	now := time.Now().UnixNano() % 1000000
	tenantID := splitITUUID("91", 10)
	workspaceID := splitITUUID("92", int(now)+1)
	userID := splitITUUID("93", int(now)+2)
	runtimeID := splitITUUID("94", int(now)+3)
	agentID := splitITUUID("95", int(now)+4)
	batchID := splitITUUID("96", int(now)+5)
	attemptID := splitITUUID("97", int(now)+6)
	otherWorkspaceID := splitITUUID("92", int(now)+7)

	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM collab.split_attempt WHERE tenant_id = $1::uuid`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM collab.split_batch WHERE tenant_id = $1::uuid`, tenantID)
		_, _ = pool.Exec(bg, `DELETE FROM agent_task_queue WHERE agent_id = $1::uuid`, agentID)
		_, _ = pool.Exec(bg, `DELETE FROM agent WHERE id = $1::uuid`, agentID)
		_, _ = pool.Exec(bg, `DELETE FROM agent_runtime WHERE id = $1::uuid`, runtimeID)
		_, _ = pool.Exec(bg, `DELETE FROM workspace WHERE id IN ($1::uuid, $2::uuid)`, workspaceID, otherWorkspaceID)
		_, _ = pool.Exec(bg, `DELETE FROM "user" WHERE id = $1::uuid`, userID)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO "user" (id, name, email) VALUES ($1::uuid, 'Split IT user', $2)`, userID, "split-it-"+userID+"@example.com"); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO workspace (id, name, slug, tenant_id, settings) VALUES
			($1::uuid, 'Split IT workspace', $3, $4::uuid, '{}'::jsonb),
			($2::uuid, 'Split IT other workspace', $5, $4::uuid, '{}'::jsonb)
	`, workspaceID, otherWorkspaceID, "split-it-"+workspaceID, tenantID, "split-it-"+otherWorkspaceID); err != nil {
		t.Fatalf("seed workspace: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent_runtime (id, workspace_id, daemon_id, name, runtime_mode, provider, status, device_info, metadata, owner_id, visibility, last_seen_at)
		VALUES ($1::uuid, $2::uuid, NULL, 'Split IT runtime', 'cloud', 'handler_test_runtime', 'online', '', '{"capabilities":["split-restricted-v1"]}'::jsonb, $3::uuid, 'private', now())
	`, runtimeID, workspaceID, userID); err != nil {
		t.Fatalf("seed runtime: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO agent (
			id, workspace_id, name, description, runtime_mode, runtime_config, runtime_id,
			visibility, permission_mode, max_concurrent_tasks, owner_id, tenant_id,
			lifecycle_status, scope_type, scope_id
		) VALUES (
			$1::uuid, $2::uuid, 'Split IT agent', '', 'cloud', '{}'::jsonb, $3::uuid,
			'workspace', 'public_to', 1, $4::uuid, $5::uuid,
			'active', 'workspace', $2::uuid
		)
	`, agentID, workspaceID, runtimeID, userID, tenantID); err != nil {
		t.Fatalf("seed agent: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.split_batch (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, actor, source_kind, source_id, source_rev,
			baseline_id, template_rev, snapshot_hash, steps, status
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $4::uuid, 'requirement', $5::uuid, 1,
			$6::uuid, 1, 'snapshot-hash', '[]'::jsonb, 'generating'
		)
	`, batchID, tenantID, workspaceID, userID, splitITUUID("98", 1), splitITUUID("99", 2)); err != nil {
		t.Fatalf("seed split batch: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, step, attempt, agent_id, input_hash, status, deadline
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $5::uuid, 'epic', 1, $6::uuid, 'input-hash', 'pending', now() + interval '120 seconds'
		)
	`, attemptID, tenantID, workspaceID, userID, batchID, agentID); err != nil {
		t.Fatalf("seed split attempt: %v", err)
	}
	svc := &TaskService{Queries: db.New(pool), TxStarter: pool}
	params := SplitCandidateEnqueueParams{
		TenantID:        tenantID,
		WorkspaceID:     workspaceID,
		ScopeKind:       "workspace",
		ScopeKey:        workspaceID,
		BatchID:         batchID,
		Step:            "epic",
		Attempt:         1,
		AttemptID:       attemptID,
		AgentID:         agentID,
		InitiatorUserID: userID,
		Input:           json.RawMessage(`{"source":{"title":"Add filter"},"parents":[]}`),
	}
	task, err := svc.EnqueueSplitCandidateTask(ctx, params)
	if err != nil {
		t.Fatalf("enqueue split candidate: %v", err)
	}
	if task.IssueID.Valid || task.ChatSessionID.Valid || task.AutopilotRunID.Valid || task.DocID.Valid {
		t.Fatalf("split task has a placeholder link: %+v", task)
	}
	if task.Status != "queued" || task.AgentID.String() != "" && util.UUIDToString(task.AgentID) != agentID {
		t.Fatalf("task = %+v", task)
	}
	parsed, ok := ParseSplitCandidateContext(task)
	if !ok {
		t.Fatalf("enqueued context not parseable: %s", task.Context)
	}
	if parsed.BatchID != batchID || parsed.Step != "epic" || parsed.Attempt != 1 || parsed.AttemptID != attemptID {
		t.Fatalf("stored context = %+v", parsed)
	}
	if parsed.Restrictions != SplitCandidateRequiredRestrictions() {
		t.Fatalf("stored restrictions = %+v", parsed.Restrictions)
	}
	if parsed.WorkspaceID != workspaceID || parsed.TenantID != tenantID {
		t.Fatalf("stored scope = %+v", parsed)
	}
	var linkedTask, linkedRun pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT task_id, run_id FROM collab.split_attempt WHERE id = $1::uuid`, attemptID).Scan(&linkedTask, &linkedRun); err != nil {
		t.Fatalf("load attempt: %v", err)
	}
	if util.UUIDToString(linkedTask) != util.UUIDToString(task.ID) || util.UUIDToString(linkedRun) != util.UUIDToString(task.ID) {
		t.Fatalf("attempt links = %v / %v, want task %s", util.UUIDToString(linkedTask), util.UUIDToString(linkedRun), util.UUIDToString(task.ID))
	}
	var issueCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid`, workspaceID).Scan(&issueCount); err != nil {
		t.Fatalf("count issues: %v", err)
	}
	if issueCount != 0 {
		t.Fatalf("split enqueue created %d placeholder issues", issueCount)
	}

	// Re-linking the same attempt is rejected and creates no second task.
	if _, err := svc.EnqueueSplitCandidateTask(ctx, params); !errors.Is(err, ErrSplitAttemptLink) {
		t.Fatalf("relink err = %v, want ErrSplitAttemptLink", err)
	}
	var taskCount int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1::uuid`, agentID).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("task count = %d, want 1", taskCount)
	}

	// Mismatched scope/batch/step/attempt never links.
	mismatches := []SplitCandidateEnqueueParams{
		func() SplitCandidateEnqueueParams { p := params; p.BatchID = splitITUUID("96", 9001); return p }(),
		func() SplitCandidateEnqueueParams { p := params; p.Step = "story"; return p }(),
		func() SplitCandidateEnqueueParams { p := params; p.Attempt = 2; return p }(),
		func() SplitCandidateEnqueueParams { p := params; p.ScopeKey = otherWorkspaceID; return p }(),
		func() SplitCandidateEnqueueParams {
			p := params
			p.WorkspaceID = otherWorkspaceID
			p.ScopeKey = otherWorkspaceID
			return p
		}(),
	}
	for i, bad := range mismatches {
		if _, err := svc.EnqueueSplitCandidateTask(ctx, bad); err == nil {
			t.Fatalf("mismatch %d accepted", i)
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1::uuid`, agentID).Scan(&taskCount); err != nil {
		t.Fatalf("count tasks after mismatches: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("task count after mismatches = %d, want 1", taskCount)
	}

	// An archived agent cannot be enqueued.
	if _, err := pool.Exec(ctx, `UPDATE agent SET archived_at = now() WHERE id = $1::uuid`, agentID); err != nil {
		t.Fatalf("archive agent: %v", err)
	}
	archivedAttempt := splitITUUID("97", 9002)
	if _, err := pool.Exec(ctx, `
		INSERT INTO collab.split_attempt (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, batch_id, step, attempt, agent_id, input_hash, status, deadline
		) VALUES (
			$1::uuid, $2::uuid, 'workspace', $3::uuid, NULL, $3::uuid, 1,
			$4::uuid, $4::uuid, $5::uuid, 'story', 1, $6::uuid, 'input-hash', 'pending', now() + interval '120 seconds'
		)
	`, archivedAttempt, tenantID, workspaceID, userID, batchID, agentID); err != nil {
		t.Fatalf("seed archived agent attempt: %v", err)
	}
	archivedParams := params
	archivedParams.AttemptID = archivedAttempt
	archivedParams.Step = "story"
	if _, err := svc.EnqueueSplitCandidateTask(ctx, archivedParams); err == nil {
		t.Fatal("archived agent enqueued a split candidate task")
	}
}
