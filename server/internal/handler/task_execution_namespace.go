package handler

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// applyTaskExecutionNamespace fixes the task's execution_namespace at claim
// time (design §3.4 / R7). The namespace is derived from the immutable task
// snapshot and stored on agent_task_queue; a later retry reuses the stored
// value and never recomputes it. The claim response carries it to the daemon.
func (h *Handler) applyTaskExecutionNamespace(ctx context.Context, task *db.AgentTaskQueue, rt db.AgentRuntime, resp *AgentTaskResponse) error {
	if task == nil || resp == nil {
		return fmt.Errorf("task and response are required")
	}
	tenantID := resp.TenantID
	scopeType := resp.ScopeType
	scopeID := resp.ScopeID
	projectID := resp.ProjectID
	if task.ExecutionNamespace != "" {
		// Immutable: reuse whatever was fixed earlier.
		tenantID = uuidToString(task.TenantID)
	} else {
		var tID *string
		var scopeT, scopeIDPtr, agentTenant *string
		err := h.DB.QueryRow(ctx, `
			SELECT a.tenant_id::text, a.scope_type, a.scope_id::text, COALESCE(a.owner_id::text,''), COALESCE(a.manager_user_id::text,'')
			FROM agent a WHERE a.id=$1
		`, task.AgentID).Scan(&agentTenant, &scopeT, &scopeIDPtr, new(string), new(string))
		if err != nil {
			return err
		}
		tID = agentTenant
		if tID != nil {
			tenantID = *tID
		}
		if scopeT != nil && *scopeT != "" {
			scopeType = *scopeT
		}
		if scopeIDPtr != nil {
			scopeID = *scopeIDPtr
		}
		if tenantID == "" {
			_ = h.DB.QueryRow(ctx, `SELECT w.tenant_id::text FROM workspace w JOIN agent a ON a.workspace_id=w.id WHERE a.id=$1`, task.AgentID).Scan(&tenantID)
		}
		if scopeType == "" {
			scopeType = authz.ScopeWorkspace
		}
		if scopeID == "" {
			scopeID = uuidToString(task.AgentID)
			var wsID string
			if err := h.DB.QueryRow(ctx, `SELECT workspace_id::text FROM agent WHERE id=$1`, task.AgentID).Scan(&wsID); err == nil {
				scopeID = wsID
			}
		}
		if scopeType == authz.ScopeProject && projectID == "" {
			projectID = scopeID
		}
		initiator := ""
		for _, candidate := range []pgtype.UUID{task.InitiatorUserID, task.OriginatorUserID, task.AccountableUserID, rt.OwnerID} {
			if candidate.Valid {
				initiator = uuidToString(candidate)
				break
			}
		}
		execScope := authz.ExecutionScopeWorkspace
		switch {
		case scopeType == authz.ScopePersonal:
			execScope = authz.ExecutionScopePersonal
		case projectID != "":
			execScope = authz.ExecutionScopeProject
		}
		ns := authz.ExecutionNamespace(authz.ExecutionSnapshot{
			TenantID: tenantID, WorkspaceID: resp.WorkspaceID, ProjectID: projectID,
			AgentID: resp.AgentID, ScopeType: scopeType, ScopeID: scopeID, InitiatorUserID: initiator,
		})
		if _, err := h.DB.Exec(ctx, `
			UPDATE agent_task_queue SET tenant_id=$2, project_id=$3, execution_scope=$4, execution_namespace=$5
			WHERE id=$1 AND execution_namespace=''
		`, task.ID, nullID(tenantID), nullID(projectID), execScope, ns); err != nil {
			return err
		}
		task.ExecutionNamespace = ns
		task.ProjectID = parseUUIDOrZero(projectID)
		task.TenantID = parseUUIDOrZero(tenantID)
		resp.ProjectID = projectID
	}
	resp.ExecutionNamespace = task.ExecutionNamespace
	resp.TenantID = tenantID
	resp.ScopeType = scopeType
	resp.ScopeID = scopeID
	return nil
}

func parseUUIDOrZero(s string) pgtype.UUID {
	if s == "" {
		return pgtype.UUID{}
	}
	u, err := util.ParseUUID(s)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: u.Bytes, Valid: true}
}

type taskTokenExecParams struct {
	TenantID           pgtype.UUID
	AuthzEpoch         pgtype.Int8
	ExecutionScope     []byte
	ExecutionNamespace pgtype.Text
}

func (h *Handler) taskTokenExecutionParams(ctx context.Context, task *db.AgentTaskQueue, rt db.AgentRuntime, resp *AgentTaskResponse) taskTokenExecParams {
	var out taskTokenExecParams
	if resp.TenantID != "" {
		out.TenantID = parseUUIDOrZero(resp.TenantID)
	}
	epoch, err := h.userAuthzEpoch(ctx, uuidToString(rt.OwnerID))
	if err != nil {
		epoch = authz.DefaultUserAuthzEpoch
	}
	out.AuthzEpoch = pgtype.Int8{Int64: epoch, Valid: true}
	scope := map[string]any{
		"tenant_id": resp.TenantID, "execution_namespace": resp.ExecutionNamespace,
		"scope_type": resp.ScopeType, "scope_id": resp.ScopeID, "project_id": resp.ProjectID,
	}
	if task.ExecutionScope != "" {
		scope["execution_scope"] = task.ExecutionScope
	}
	b, _ := json.Marshal(scope)
	out.ExecutionScope = b
	if resp.ExecutionNamespace != "" {
		out.ExecutionNamespace = pgtype.Text{String: resp.ExecutionNamespace, Valid: true}
	}
	return out
}
