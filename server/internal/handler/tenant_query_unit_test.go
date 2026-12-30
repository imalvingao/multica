package handler

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestTaskToResponseCarriesForkScopeColumns(t *testing.T) {
	tenantID := "11111111-1111-1111-1111-111111111111"
	projectID := "22222222-2222-2222-2222-222222222222"
	task := db.AgentTaskQueue{
		ID:                 parseUUID("44444444-4444-4444-4444-444444444444"),
		AgentID:            parseUUID("55555555-5555-5555-5555-555555555555"),
		Status:             "cancelled",
		TenantID:           parseUUID(tenantID),
		ProjectID:          parseUUID(projectID),
		ExecutionScope:     "project",
		ExecutionNamespace: "t:" + tenantID + "/w:ws/p:none/a:agent/s:workspace:ws/u:shared",
		StoppedReason:      pgtype.Text{String: "project_access_revoked", Valid: true},
	}
	resp := taskToResponse(task, "33333333-3333-3333-3333-333333333333")
	if resp.TenantID != tenantID {
		t.Fatalf("tenant_id = %q, want %q", resp.TenantID, tenantID)
	}
	if resp.ProjectID != projectID {
		t.Fatalf("project_id = %q, want %q", resp.ProjectID, projectID)
	}
	if resp.ExecutionNamespace != task.ExecutionNamespace {
		t.Fatalf("execution_namespace = %q, want %q", resp.ExecutionNamespace, task.ExecutionNamespace)
	}
	if resp.StoppedReason == nil || *resp.StoppedReason != "project_access_revoked" {
		t.Fatalf("stopped_reason = %v, want project_access_revoked", resp.StoppedReason)
	}
}
