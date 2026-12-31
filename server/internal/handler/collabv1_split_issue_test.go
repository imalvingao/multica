package handler

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func TestCollabSplitIssuePortCreateIssueTxCommitsAndRollsBack(t *testing.T) {
	if testHandler == nil || testPool == nil || testHandler.IssueService == nil {
		t.Skip("handler test database is not configured")
	}
	ctx := context.Background()
	port := newCollabSplitIssuePort(testHandler)

	var prefix string
	if err := testPool.QueryRow(ctx, `SELECT COALESCE(issue_prefix, '') FROM workspace WHERE id = $1::uuid`, testWorkspaceID).Scan(&prefix); err != nil {
		t.Fatalf("load workspace prefix: %v", err)
	}
	if strings.TrimSpace(prefix) == "" {
		t.Fatalf("handler fixture workspace prefix is empty")
	}
	cleanupIssue := func(id string) {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_subscriber WHERE issue_id = $1::uuid`, id)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue WHERE id = $1::uuid`, id)
	}

	titleRollback := "B3a rollback " + uuid.NewString()
	var counterBefore int32
	if err := testPool.QueryRow(ctx, `SELECT issue_counter FROM workspace WHERE id = $1::uuid`, testWorkspaceID).Scan(&counterBefore); err != nil {
		t.Fatalf("load issue counter: %v", err)
	}
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	res, cerr := port.CreateIssueTx(ctx, tx, collabv1.SplitIssueCreateRequest{
		WorkspaceID:  testWorkspaceID,
		Title:        titleRollback,
		Description:  "transactional issue body",
		Status:       "todo",
		Priority:     "high",
		AssigneeType: collabv1.SplitOwnerTypeUser,
		AssigneeID:   testUserID,
		CreatorID:    testUserID,
		Followers:    []string{testUserID},
		SuppressRun:  true,
	})
	if cerr != nil {
		t.Fatalf("CreateIssueTx in rollback tx: %+v", cerr)
	}
	if !collabv1.ValidUUID(res.ID) || res.Code != prefix+"-"+itoa32(int32(res.Number)) || res.Status != "todo" {
		t.Fatalf("rollback tx issue result = %+v", res)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	var rolledBackCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid AND title = $2::text`, testWorkspaceID, titleRollback).Scan(&rolledBackCount); err != nil {
		t.Fatalf("count rolled back issue: %v", err)
	}
	if rolledBackCount != 0 {
		t.Fatalf("rollback left %d issue rows", rolledBackCount)
	}
	var counterAfter int32
	if err := testPool.QueryRow(ctx, `SELECT issue_counter FROM workspace WHERE id = $1::uuid`, testWorkspaceID).Scan(&counterAfter); err != nil {
		t.Fatalf("reload issue counter: %v", err)
	}
	if counterAfter != counterBefore {
		t.Fatalf("rollback changed issue counter: %d -> %d", counterBefore, counterAfter)
	}

	titleCommit := "B3a commit " + uuid.NewString()
	tx2, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin commit tx: %v", err)
	}
	committed, cerr := port.CreateIssueTx(ctx, tx2, collabv1.SplitIssueCreateRequest{
		WorkspaceID:  testWorkspaceID,
		Title:        titleCommit,
		Description:  "committed issue body",
		Status:       "todo",
		Priority:     "urgent",
		AssigneeType: collabv1.SplitOwnerTypeUser,
		AssigneeID:   testUserID,
		CreatorID:    testUserID,
		Followers:    []string{testUserID},
		SuppressRun:  true,
	})
	if cerr != nil {
		_ = tx2.Rollback(ctx)
		t.Fatalf("CreateIssueTx in commit tx: %+v", cerr)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	t.Cleanup(func() { cleanupIssue(committed.ID) })

	var gotTitle, gotDesc, gotStatus, gotPriority, gotAssigneeType, gotAssigneeID, gotCreatorType, gotCreatorID string
	if err := testPool.QueryRow(ctx, `SELECT title, COALESCE(description, ''), status, priority,
		COALESCE(assignee_type, ''), COALESCE(assignee_id::text, ''), creator_type, creator_id::text
		FROM issue WHERE id = $1::uuid`, committed.ID).Scan(
		&gotTitle, &gotDesc, &gotStatus, &gotPriority, &gotAssigneeType, &gotAssigneeID, &gotCreatorType, &gotCreatorID,
	); err != nil {
		t.Fatalf("load committed issue: %v", err)
	}
	if gotTitle != titleCommit || gotDesc != "committed issue body" || gotStatus != "todo" || gotPriority != "urgent" ||
		gotAssigneeType != "member" || gotAssigneeID != testUserID || gotCreatorType != "member" || gotCreatorID != testUserID {
		t.Fatalf("committed issue row = title=%q desc=%q status=%q priority=%q assignee=%q/%q creator=%q/%q",
			gotTitle, gotDesc, gotStatus, gotPriority, gotAssigneeType, gotAssigneeID, gotCreatorType, gotCreatorID)
	}
	if committed.Code != prefix+"-"+itoa32(int32(committed.Number)) {
		t.Fatalf("issued code = %q, want %s-%d", committed.Code, prefix, committed.Number)
	}
	var subscriberCount, taskCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue_subscriber WHERE issue_id = $1::uuid AND user_type = 'member' AND user_id = $2::uuid AND reason = 'manual'`, committed.ID, testUserID).Scan(&subscriberCount); err != nil {
		t.Fatalf("query issue subscriber: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1::uuid`, committed.ID).Scan(&taskCount); err != nil {
		t.Fatalf("query issue tasks: %v", err)
	}
	if subscriberCount != 1 {
		t.Fatalf("follower subscriber rows = %d, want 1", subscriberCount)
	}
	if taskCount != 0 {
		t.Fatalf("SuppressRun issue queued %d tasks", taskCount)
	}

	// Legacy generate_issue uses the same safe port through its transaction-
	// aware method and its self-committing fallback.
	tenantID := uuid.NewString()
	scope := collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: tenantID, WorkspaceID: testWorkspaceID}
	titleLegacyTx := "B3a legacy tx " + uuid.NewString()
	txLegacy, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin legacy rollback tx: %v", err)
	}
	legacyTx, lerr := port.CreateUnassignedIssueTx(ctx, txLegacy, tenantID, testUserID, scope, titleLegacyTx, "legacy tx body")
	if lerr != nil {
		_ = txLegacy.Rollback(ctx)
		t.Fatalf("CreateUnassignedIssueTx: %+v", lerr)
	}
	if !collabv1.ValidUUID(legacyTx.ID) || legacyTx.Status != "todo" || legacyTx.Code == "" {
		_ = txLegacy.Rollback(ctx)
		t.Fatalf("legacy tx result = %+v", legacyTx)
	}
	if err := txLegacy.Rollback(ctx); err != nil {
		t.Fatalf("rollback legacy tx: %v", err)
	}
	var legacyRolledBack int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE workspace_id = $1::uuid AND title = $2::text`, testWorkspaceID, titleLegacyTx).Scan(&legacyRolledBack); err != nil {
		t.Fatalf("count rolled back legacy issue: %v", err)
	}
	if legacyRolledBack != 0 {
		t.Fatalf("legacy tx rollback left %d issue rows", legacyRolledBack)
	}
	titleLegacy := "B3a legacy " + uuid.NewString()
	legacy, lerr := port.CreateUnassignedIssue(ctx, tenantID, testUserID, scope, titleLegacy, "legacy body")
	if lerr != nil {
		t.Fatalf("CreateUnassignedIssue: %+v", lerr)
	}
	t.Cleanup(func() { cleanupIssue(legacy.ID) })
	var legacyCount, legacyTasks int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM issue WHERE id = $1::uuid AND title = $2::text AND status = 'todo' AND creator_type = 'member' AND creator_id = $3::uuid`, legacy.ID, titleLegacy, testUserID).Scan(&legacyCount); err != nil {
		t.Fatalf("query legacy issue: %v", err)
	}
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1::uuid`, legacy.ID).Scan(&legacyTasks); err != nil {
		t.Fatalf("query legacy tasks: %v", err)
	}
	if legacyCount != 1 || legacyTasks != 0 {
		t.Fatalf("legacy issue rows=%d tasks=%d", legacyCount, legacyTasks)
	}
}
