package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentinvoke"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// isSplitCandidateTask reports whether the claimed task is a restricted
// split.v1 candidate generation run. Such a run never carries a workspace
// write token and is dispatched only to a runtime that advertises
// split-restricted-v1.
func isSplitCandidateTask(task *db.AgentTaskQueue) bool {
	return task != nil && service.TaskHasSplitCandidateContext(*task)
}

// splitAttemptLinked verifies that the context's batch/step/attempt names an
// attempt row bound to this exact task and run. Any mismatch (foreign tenant,
// stale/superseded attempt, unlinked task) rejects dispatch.
func (h *Handler) splitAttemptLinked(ctx context.Context, sc service.SplitCandidateContext, taskID pgtype.UUID) (bool, error) {
	expectedWorkspace := sc.WorkspaceID
	if sc.ScopeKind == "tenant" {
		expectedWorkspace = ""
	}
	var linked bool
	err := h.DB.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM collab.split_attempt
			WHERE id = $1::uuid
			  AND tenant_id = $2::uuid
			  AND scope_kind = $3
			  AND workspace_id IS NOT DISTINCT FROM NULLIF($4, '')::uuid
			  AND project_id IS NOT DISTINCT FROM NULLIF($5, '')::uuid
			  AND scope_key = $6::uuid
			  AND batch_id = $7::uuid
			  AND step = $8
			  AND attempt = $9
			  AND task_id = $10::uuid
			  AND run_id = $10::uuid
			  AND status IN ('pending', 'running')
		)
	`, sc.AttemptID, sc.TenantID, sc.ScopeKind, expectedWorkspace, sc.ProjectID, sc.ScopeKey, sc.BatchID, sc.Step, sc.Attempt, taskID).Scan(&linked)
	if err != nil {
		return false, err
	}
	return linked, nil
}

func cloneSplitCandidateContext(sc service.SplitCandidateContext) *service.SplitCandidateContext {
	out := sc
	out.Input = append(json.RawMessage{}, sc.Input...)
	out.Restrictions = service.SplitCandidateRequiredRestrictions()
	return &out
}

// buildSplitCandidateClaimResponse builds the claim payload for a restricted
// split candidate task. It enforces workspace isolation, the runtime
// restricted-task capability, attempt linkage, agent lifecycle and a fresh
// eligibility/revocation check (agent directory, bans, workspace config and
// initiator membership) before any response is returned. The payload carries
// no AuthToken and no Remote MCP/daemon token.
func (h *Handler) buildSplitCandidateClaimResponse(r *http.Request, task *db.AgentTaskQueue, runtime db.AgentRuntime, runtimeID, runtimeWorkspaceID string) (resp AgentTaskResponse, deliveredCommentIDs []pgtype.UUID, issueSnapshot []byte, agentSkillCount, builtinSkillCount int, failure *claimBuildFailure) {
	ctx := r.Context()
	resp = taskToResponse(*task, runtimeWorkspaceID)
	resp.SquadID = ""
	if task.OriginatorUserID.Valid {
		originatorID := uuidToString(task.OriginatorUserID)
		if err := auth.CheckAccountAccess(ctx, originatorID, ""); err != nil {
			switch {
			case errors.Is(err, auth.ErrAccountSuspended):
				return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task, auth.AccountSuspendedError, taskfailure.ReasonInvalidTaskIdentity, "account_disabled", http.StatusConflict, auth.AccountSuspendedError)
			case errors.Is(err, auth.ErrAccountDeleted):
				return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task, auth.AccountDeletedError, taskfailure.ReasonInvalidTaskIdentity, auth.AccountDeletedCode, http.StatusConflict, auth.AccountDeletedError)
			case errors.Is(err, auth.ErrAccessNotAllowed):
				return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task, auth.AccessNotAllowedError, taskfailure.ReasonInvalidTaskIdentity, auth.AccessNotAllowedCode, http.StatusConflict, auth.AccessNotAllowedError)
			default:
				return resp, nil, nil, 0, 0, h.rejectClaimSourceLoad(ctx, task, err, "account_access", originatorID)
			}
		}
	}
	sc, ok := service.ParseSplitCandidateContext(*task)
	if !ok {
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"Task identity is invalid: the split candidate context is missing or inconsistent.",
			taskfailure.ReasonInvalidTaskIdentity,
			"error_split_invalid_context", http.StatusConflict, "split candidate context is invalid")
	}
	resp.WorkspaceID = sc.WorkspaceID
	resp.TenantID = sc.TenantID
	if failure := h.rejectClaimOnWorkspaceMismatch(ctx, task, resp.WorkspaceID, runtimeID, runtimeWorkspaceID, false); failure != nil {
		return resp, nil, nil, 0, 0, failure
	}
	// The runtime must advertise restricted split execution both in its stored
	// registration metadata and on the current claim request. Missing either is
	// treated as "cannot guarantee isolation" and refuses the run.
	if !runtimeHasCapability(runtime.Metadata, protocol.DaemonCapabilitySplitRestrictedV1) ||
		!requestHasClientCapability(r, protocol.DaemonCapabilitySplitRestrictedV1) {
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"This agent's runtime cannot guarantee restricted split execution. Update the Multica CLI on that machine or select another agent.",
			taskfailure.ReasonAgentRuntimeVersionUnsupported,
			"error_split_restricted_unsupported", http.StatusConflict, "runtime does not support restricted split tasks")
	}
	agent, err := h.Queries.GetAgent(ctx, task.AgentID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
				"Task identity is invalid: the assigned agent no longer exists.",
				taskfailure.ReasonInvalidTaskIdentity,
				"error_invalid_task_identity", http.StatusConflict, "task agent no longer exists")
		}
		slog.Error("split claim: load task agent failed; requeueing claim",
			"task_id", uuidToString(task.ID), "agent_id", uuidToString(task.AgentID), "error", err)
		h.requeueSplitClaimAfterBuildError(ctx, task)
		return resp, nil, nil, 0, 0, &claimBuildFailure{outcome: "error_load_task_agent", status: http.StatusInternalServerError, message: "failed to load task agent"}
	}
	if agent.RuntimeID != task.RuntimeID {
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"The agent moved to another runtime before this task could start. Retry the task to run it on the agent's current runtime.",
			taskfailure.ReasonInvalidTaskIdentity,
			"error_agent_runtime_changed", http.StatusConflict, "agent runtime changed before split task delivery")
	}
	if agent.ArchivedAt.Valid || !agentinvoke.LifecycleAllows(agent) {
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"The selected agent is no longer active. Select another agent and try again.",
			taskfailure.ReasonRuntimeAccessDenied,
			"error_split_agent_inactive", http.StatusForbidden, "split agent is inactive or archived")
	}
	linked, linkErr := h.splitAttemptLinked(ctx, sc, task.ID)
	if linkErr != nil {
		slog.Error("split claim: verify split attempt link failed; requeueing claim",
			"task_id", uuidToString(task.ID), "attempt_id", sc.AttemptID, "error", linkErr)
		h.requeueSplitClaimAfterBuildError(ctx, task)
		return resp, nil, nil, 0, 0, &claimBuildFailure{outcome: "error_split_attempt_link", status: http.StatusInternalServerError, message: "failed to verify split attempt"}
	}
	if !linked {
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"Task identity is invalid: the split attempt is no longer current for this run.",
			taskfailure.ReasonInvalidTaskIdentity,
			"error_split_attempt_link", http.StatusConflict, "split attempt is missing, cancelled, superseded or linked to another task")
	}
	guard := collabv1.NewPGSplitClaimGuard(h.DB, h.TxStarter, h.splitClaimAuthorizer())
	claimErr := guard.AuthorizeClaim(ctx, collabv1.SplitClaimInput{
		TenantID:    sc.TenantID,
		WorkspaceID: sc.WorkspaceID,
		ProjectID:   sc.ProjectID,
		ScopeKind:   sc.ScopeKind,
		ScopeKey:    sc.ScopeKey,
		BatchID:     sc.BatchID,
		Step:        sc.Step,
		Attempt:     sc.Attempt,
		AgentID:     uuidToString(agent.ID),
		InitiatorID: uuidToString(task.OriginatorUserID),
	})
	if claimErr != nil {
		if claimErr.Code == collabv1.CodeInternal {
			slog.Error("split claim: eligibility revalidation failed; requeueing claim",
				"task_id", uuidToString(task.ID), "agent_id", uuidToString(agent.ID), "error", claimErr.Message)
			h.requeueSplitClaimAfterBuildError(ctx, task)
			return resp, nil, nil, 0, 0, &claimBuildFailure{outcome: "error_split_claim_check", status: http.StatusInternalServerError, message: "failed to verify split eligibility"}
		}
		return resp, nil, nil, 0, 0, h.failClaimedTaskBeforeLaunch(ctx, task,
			"The split source, step permission, selected agent or initiator is no longer eligible for restricted split generation. Refresh the split and try again.",
			taskfailure.ReasonRuntimeAccessDenied,
			"error_split_agent_revoked", http.StatusForbidden, "split source, step, agent eligibility or initiator membership revoked")
	}

	resp.SplitCandidate = cloneSplitCandidateContext(sc)
	resp.ThreadName = fmt.Sprintf("Split %s attempt %d", sc.Step, sc.Attempt)
	var runtimeConfig json.RawMessage
	if rc := bytes.TrimSpace(agent.RuntimeConfig); len(rc) > 0 && !bytes.Equal(rc, []byte("{}")) && !bytes.Equal(rc, []byte("null")) {
		runtimeConfig = json.RawMessage(agent.RuntimeConfig)
	}
	resp.Agent = &TaskAgentData{
		ID:            uuidToString(agent.ID),
		Name:          agent.Name,
		Model:         agent.Model.String,
		ThinkingLevel: agent.ThinkingLevel.String,
		ServiceTier:   agent.ServiceTier.String,
		RuntimeConfig: runtimeConfig,
	}
	return resp, []pgtype.UUID{}, nil, 0, 0, nil
}

// splitClaimAuthorizer reuses the mounted collaboration authorizer when the
// domain is registered, and otherwise builds the same PostgreSQL-backed
// authorizer so claim-time source and step checks always run through B7.
func (h *Handler) splitClaimAuthorizer() *collabv1.Authorizer {
	if h.CollabV1 != nil {
		if authz := h.CollabV1.Authorizer(); authz != nil {
			return authz
		}
	}
	return &collabv1.Authorizer{
		Directory:    collabv1.NewPGDirectory(h.DB),
		Policies:     collabv1.NewPGPolicyStore(h.DB),
		Audit:        collabv1.NewDBAuditSink(h.DB),
		TenantModeOn: true,
	}
}

func (h *Handler) requeueSplitClaimAfterBuildError(ctx context.Context, task *db.AgentTaskQueue) {
	if _, err := h.TaskService.RequeueTaskAfterClaimFailure(ctx, *task); err != nil {
		slog.Error("split claim: requeue after build failure failed; stale reclaim will recover it",
			"task_id", uuidToString(task.ID), "error", err)
	}
}
