package handler

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// splitCandidateTaskDispatcher enqueues restricted split.v1 candidate tasks
// through the task service for the layer scheduler. It never creates a
// placeholder issue and never mints a workspace write token.
type splitCandidateTaskDispatcher struct {
	tasks *service.TaskService
}

func (d splitCandidateTaskDispatcher) DispatchSplitCandidateTask(ctx context.Context, req collabv1.SplitCandidateTaskRequest) (collabv1.SplitGenerationStart, *collabv1.Error) {
	if d.tasks == nil {
		return collabv1.SplitGenerationStart{}, &collabv1.Error{
			Status:  500,
			Code:    collabv1.CodeInternal,
			Message: "task service is unavailable",
		}
	}
	task, err := d.tasks.EnqueueSplitCandidateTask(ctx, service.SplitCandidateEnqueueParams{
		TenantID:        req.TenantID,
		WorkspaceID:     req.WorkspaceID,
		ScopeKind:       req.ScopeKind,
		ProjectID:       req.ProjectID,
		ScopeKey:        req.ScopeKey,
		BatchID:         req.BatchID,
		Step:            req.Step,
		Attempt:         req.Attempt,
		AttemptID:       req.AttemptID,
		AgentID:         req.AgentID,
		InitiatorUserID: req.InitiatorUserID,
		Input:           req.Input,
	})
	if err != nil {
		if errors.Is(err, service.ErrSplitAttemptLink) {
			return collabv1.SplitGenerationStart{}, &collabv1.Error{
				Status:  409,
				Code:    collabv1.CodeRevConflict,
				Message: "split attempt is no longer linkable",
			}
		}
		slog.Error("split scheduler: enqueue candidate task failed",
			"batch_id", req.BatchID,
			"step", req.Step,
			"attempt", req.Attempt,
			"attempt_id", req.AttemptID,
			"error", err,
		)
		return collabv1.SplitGenerationStart{}, &collabv1.Error{
			Status:  500,
			Code:    collabv1.CodeInternal,
			Message: "failed to enqueue split candidate task",
		}
	}
	id := uuidToString(task.ID)
	return collabv1.SplitGenerationStart{TaskID: id, RunID: id}, nil
}

// applySplitCandidateTaskResult hands the terminal outcome of a restricted
// split candidate task to the layer scheduler. Non-split tasks are ignored.
func (h *Handler) applySplitCandidateTaskResult(ctx context.Context, task db.AgentTaskQueue, status, output, failureReason string) {
	if h == nil || h.CollabSplitScheduler == nil {
		return
	}
	if !service.TaskHasSplitCandidateContext(task) {
		return
	}
	sc, ok := service.ParseSplitCandidateContext(task)
	if !ok {
		slog.Warn("split scheduler: split candidate context is invalid; result ignored",
			"task_id", uuidToString(task.ID))
		return
	}
	if status == "failed" && failureReason == string(taskfailure.ReasonAgentTimeout) {
		status = "timeout"
	}
	invalidOutput := status == "failed" && failureReason == string(taskfailure.ReasonAgentEmptyOrUnparseableOutput)
	in := collabv1.SplitLayerResultInput{
		TenantID:      sc.TenantID,
		BatchID:       sc.BatchID,
		Step:          sc.Step,
		Attempt:       sc.Attempt,
		AttemptID:     sc.AttemptID,
		TaskID:        uuidToString(task.ID),
		RunID:         uuidToString(task.ID),
		Status:        status,
		Output:        []byte(output),
		ErrorCode:     failureReason,
		Transient:     status == "failed" && !invalidOutput && collabv1.SplitFailureIsTransient(failureReason),
		InvalidOutput: invalidOutput,
		At:            time.Now().UTC(),
	}
	res, aerr := h.CollabSplitScheduler.ApplyLayerResult(ctx, in)
	if aerr != nil {
		slog.Error("split scheduler: apply layer result failed",
			"task_id", uuidToString(task.ID),
			"batch_id", sc.BatchID,
			"step", sc.Step,
			"attempt", sc.Attempt,
			"error", aerr.Message,
		)
		return
	}
	disposition := ""
	if res != nil {
		disposition = res.Disposition
	}
	slog.Info("split scheduler: layer result handled",
		"task_id", uuidToString(task.ID),
		"batch_id", sc.BatchID,
		"step", sc.Step,
		"attempt", sc.Attempt,
		"status", status,
		"disposition", disposition,
	)
}
