package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

// SplitExternalWorkerBridge connects the in-process splitllm external worker
// to the PostgreSQL-backed split batch store and external outbox:
//
//   - Claim leases one split.external.generate outbox job and resolves the
//     persisted attempt, binding snapshot and per-layer deadline.
//   - BeginCall atomically verifies the scope, attempt id, call id, revision,
//     generation and deadline under the batch lock, moves the attempt from
//     pending to running persisting the call id, and releases the lock before
//     the provider call.
//   - WriteBack applies the result through SplitScheduler.ApplyExternalLayerResult
//     with a conditional single-row terminal update.
//   - Ack finalizes the outbox lease: claimed calls are never re-sent; rows
//     denied before any send are completed, while pre-send capacity/rate errors
//     are retried until the dispatch attempt limit is reached.
type SplitExternalWorkerBridge struct {
	Scheduler *SplitScheduler
	Store     SplitBatchStore
	Queue     SplitExternalLayerQueue
	// RevalidateWriteBack optionally re-checks configuration, permission and
	// snapshot inside the write-back transaction (phase "writeback").
	RevalidateWriteBack func(ctx context.Context, facts SplitExternalCallFacts) *Error
	Now                 func() time.Time
	Lease               time.Duration

	mu      sync.Mutex
	claimed map[string]bool
}

// NewSplitExternalWorkerBridge builds a bridge with defensive defaults.
func NewSplitExternalWorkerBridge(scheduler *SplitScheduler, store SplitBatchStore, queue SplitExternalLayerQueue) *SplitExternalWorkerBridge {
	return &SplitExternalWorkerBridge{
		Scheduler: scheduler,
		Store:     store,
		Queue:     queue,
		Now:       time.Now,
		Lease:     time.Minute,
		claimed:   map[string]bool{},
	}
}

func (b *SplitExternalWorkerBridge) nowTime() time.Time {
	if b != nil && b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *SplitExternalWorkerBridge) lease() time.Duration {
	if b != nil && b.Lease > 0 {
		return b.Lease
	}
	return time.Minute
}

func (b *SplitExternalWorkerBridge) markClaimed(jobID string) {
	b.mu.Lock()
	if b.claimed == nil {
		b.claimed = map[string]bool{}
	}
	b.claimed[jobID] = true
	b.mu.Unlock()
}

func (b *SplitExternalWorkerBridge) takeClaimed(jobID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	claimed := b.claimed[jobID]
	delete(b.claimed, jobID)
	return claimed
}

// Claim implements splitllm.JobSource. It leases one due external outbox row
// and returns the persisted attempt as a worker job. Missing or non-external
// rows are completed immediately without a provider call.
func (b *SplitExternalWorkerBridge) Claim(ctx context.Context) (*splitllm.Job, error) {
	if b == nil || b.Store == nil || b.Queue == nil {
		return nil, splitllm.ErrWorkerIncomplete
	}
	jobs, err := b.Queue.ClaimSplitExternalLayers(ctx, b.nowTime(), b.lease(), 1)
	if err != nil {
		return nil, fmt.Errorf("split external claim: %s", err.Code)
	}
	if len(jobs) == 0 {
		return nil, nil
	}
	layerJob := jobs[0]
	batch, berr := b.Store.GetBatch(ctx, layerJob.TenantID, layerJob.BatchID)
	if berr != nil {
		if berr.Code == CodeNotFound {
			if cerr := b.Queue.CompleteSplitExternalLayer(ctx, layerJob.ID, layerJob.QueueTries); cerr != nil {
				return nil, fmt.Errorf("split external claim cleanup missing batch: %s", cerr.Code)
			}
			return nil, nil
		}
		return nil, fmt.Errorf("split external load batch: %s", berr.Code)
	}
	if batch.Scope.TenantID != layerJob.TenantID || batch.Scope.WorkspaceID != layerJob.WorkspaceID ||
		batch.Scope.ProjectID != layerJob.ProjectID {
		if cerr := b.Queue.CompleteSplitExternalLayer(ctx, layerJob.ID, layerJob.QueueTries); cerr != nil {
			return nil, fmt.Errorf("split external claim cleanup scope mismatch: %s", cerr.Code)
		}
		return nil, nil
	}
	idx := splitFindAttemptIndex(batch.Attempts, layerJob.Step, layerJob.Attempt)
	if idx < 0 {
		if cerr := b.Queue.CompleteSplitExternalLayer(ctx, layerJob.ID, layerJob.QueueTries); cerr != nil {
			return nil, fmt.Errorf("split external claim cleanup missing attempt: %s", cerr.Code)
		}
		return nil, nil
	}
	attempt := batch.Attempts[idx]
	if attempt.ID != layerJob.AttemptID || splitExecutorOrDefault(attempt.Executor) != SplitExecutorExternal {
		if cerr := b.Queue.CompleteSplitExternalLayer(ctx, layerJob.ID, layerJob.QueueTries); cerr != nil {
			return nil, fmt.Errorf("split external claim cleanup attempt mismatch: %s", cerr.Code)
		}
		return nil, nil
	}
	rawInput, merr := json.Marshal(layerJob.Input)
	if merr != nil {
		_ = b.Queue.FailSplitExternalLayer(ctx, layerJob.ID, "INTERNAL", time.Time{}, layerJob.QueueTries)
		return nil, fmt.Errorf("split external encode input: %w", merr)
	}
	actor := batch.CreatedBy
	if !ValidUUID(actor) {
		actor = batch.Actor
	}
	job := &splitllm.Job{
		ID:             layerJob.ID,
		TenantID:       batch.Scope.TenantID,
		WorkspaceID:    batch.Scope.WorkspaceID,
		ProjectID:      batch.Scope.ProjectID,
		BatchID:        batch.ID,
		AttemptID:      attempt.ID,
		CallID:         attempt.CallID,
		SourceKind:     batch.Source.Kind,
		SourceID:       batch.Source.ID,
		SourceRev:      batch.Source.Rev,
		BaselineID:     batch.BaselineID,
		SnapshotHash:   batch.SnapshotHash,
		Step:           attempt.Step,
		Attempt:        attempt.Attempt,
		Executor:       SplitExecutorExternal,
		ProfileID:      attempt.ProfileID,
		AgentID:        attempt.AgentID,
		Generation:     attempt.Generation,
		PolicyRev:      attempt.PolicyRev,
		Model:          attempt.Model,
		TemplateDigest: attempt.TemplateDigest,
		ActorID:        actor,
		Deadline:       attempt.Deadline,
		QueuedAt:       layerJob.CreatedAt,
		AttemptRev:     splitAttemptRev(attempt.Rev),
		QueueTries:     layerJob.QueueTries,
		Input:          rawInput,
	}
	if err := job.Validate(); err != nil {
		if cerr := b.Queue.CompleteSplitExternalLayer(ctx, layerJob.ID, layerJob.QueueTries); cerr != nil {
			return nil, fmt.Errorf("split external claim cleanup invalid job: %s (%v)", cerr.Code, err)
		}
		return nil, fmt.Errorf("split external claim invalid job: %w", err)
	}
	return job, nil
}

// BeginCall implements splitllm.CallLocker. The attempt claim runs in one
// transaction under the batch lock; the lock is released before the worker
// invokes the provider.
func (b *SplitExternalWorkerBridge) BeginCall(ctx context.Context, job *splitllm.Job) error {
	if b == nil || b.Scheduler == nil || b.Scheduler.Batches == nil || job == nil {
		return splitllm.ErrWorkerIncomplete
	}
	if !ValidUUID(job.TenantID) || !ValidUUID(job.BatchID) || !ValidUUID(job.AttemptID) || !ValidUUID(job.CallID) ||
		!validSplitKind(job.Step) || job.Attempt < 1 || job.Generation < 1 || job.PolicyRev < 1 {
		return splitllm.ErrStale
	}
	expectedRev := job.AttemptRev
	if expectedRev < 1 {
		return splitllm.ErrStale
	}
	var denyErr error
	claimed := false
	timedOut := false
	txErr := b.Scheduler.Batches.RunSplitTx(ctx, Scope{TenantID: job.TenantID}, []string{splitBatchLockKey(job.TenantID, job.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, job.TenantID, job.BatchID)
		if err != nil {
			return err
		}
		// Re-read the clock only after the scope lock is held so lock wait time
		// counts against the per-layer deadline and nothing is claimed expired.
		now := b.nowTime().UTC()
		if batch.Scope.TenantID != job.TenantID || batch.Scope.WorkspaceID != job.WorkspaceID ||
			batch.Scope.ProjectID != job.ProjectID {
			denyErr = splitllm.ErrCallNotActive
			return nil
		}
		if splitExecutorOrDefault(batch.Executor) != SplitExecutorExternal || batch.Status != SplitBatchStatusGenerating {
			denyErr = splitllm.ErrCallNotActive
			return nil
		}
		idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
		if idx < 0 {
			denyErr = splitllm.ErrCallNotActive
			return nil
		}
		attempt := batch.Attempts[idx]
		if attempt.ID != job.AttemptID || attempt.CallID != job.CallID {
			denyErr = splitllm.ErrStale
			return nil
		}
		if splitExecutorOrDefault(attempt.Executor) != SplitExecutorExternal || attempt.ProfileID != job.ProfileID ||
			attempt.AgentID != job.AgentID || attempt.Generation != job.Generation || attempt.PolicyRev != job.PolicyRev ||
			attempt.Model != job.Model || attempt.TemplateDigest != job.TemplateDigest {
			denyErr = splitllm.ErrStale
			return nil
		}
		switch attempt.Status {
		case SplitAttemptStatusRunning:
			// Another delivery already claimed this attempt; never send twice.
			denyErr = splitllm.ErrCallAlreadyClaimed
			return nil
		case SplitAttemptStatusPending:
		default:
			denyErr = splitllm.ErrCallNotActive
			return nil
		}
		if batch.Generation != job.Generation {
			denyErr = splitllm.ErrStale
			return nil
		}
		if splitAttemptRev(attempt.Rev) != expectedRev {
			denyErr = splitllm.ErrStale
			return nil
		}
		if attempt.Deadline.IsZero() || !now.Before(attempt.Deadline) {
			audit := SplitLayerAudit{
				At:         now,
				Scope:      batch.Scope,
				BatchID:    batch.ID,
				Step:       attempt.Step,
				Attempt:    attempt.Attempt,
				AttemptID:  attempt.ID,
				AgentID:    attempt.AgentID,
				ProfileID:  attempt.ProfileID,
				Generation: attempt.Generation,
				CallID:     attempt.CallID,
				Actor:      batch.Actor,
			}
			if terr := b.Scheduler.applyTimeoutTx(txCtx, tx, &batch, idx, now, audit); terr != nil {
				return terr
			}
			timedOut = true
			return nil
		}
		batch.Attempts[idx].Status = SplitAttemptStatusRunning
		batch.Rev++
		batch.UpdatedAt = now
		updatedBy := batch.CreatedBy
		if !ValidUUID(updatedBy) {
			updatedBy = job.ActorID
		}
		batch.UpdatedBy = updatedBy
		if uerr := tx.UpdateBatch(txCtx, batch); uerr != nil {
			return uerr
		}
		claimed = true
		return nil
	})
	if txErr != nil {
		if txErr.Code == CodeRevConflict {
			return fmt.Errorf("%w: %s", splitllm.ErrStale, txErr.Code)
		}
		return fmt.Errorf("split external begin call: %s", txErr.Code)
	}
	if timedOut {
		return splitllm.ErrDeadline
	}
	if denyErr != nil {
		return denyErr
	}
	if !claimed {
		return splitllm.ErrCallNotActive
	}
	job.AttemptRev = expectedRev + 1
	b.markClaimed(job.ID)
	return nil
}

// WriteBack implements splitllm.Writer. It translates the provider outcome
// into the scheduler's external result input and applies it atomically inside
// the scheduler transaction. A dropped (late/duplicate/cancelled/stale) result
// is a successful write-back: the worker acknowledges the outbox row.
func (b *SplitExternalWorkerBridge) WriteBack(ctx context.Context, job splitllm.Job, result splitllm.Result) error {
	if b == nil || b.Scheduler == nil {
		return splitllm.ErrWorkerIncomplete
	}
	status := "succeeded"
	errorCode := ""
	invalidOutput := false
	switch result.ErrorCode {
	case "":
	case "AGENT_INVALID_OUTPUT":
		status = "failed"
		invalidOutput = true
		errorCode = result.ErrorCode
	case "AGENT_TIMEOUT":
		status = "timeout"
		errorCode = result.ErrorCode
	default:
		status = "failed"
		errorCode = result.ErrorCode
	}
	if status == "succeeded" && len(result.Output) == 0 {
		status = "failed"
		invalidOutput = true
		errorCode = "AGENT_INVALID_OUTPUT"
	}
	facts := splitExternalCallFactsFromLLMJob(job)
	retryable := result.Retryable && postSendRetryableProviderCode(errorCode)
	in := SplitExternalLayerResultInput{
		TenantID:       job.TenantID,
		BatchID:        job.BatchID,
		Step:           job.Step,
		Attempt:        job.Attempt,
		AttemptID:      job.AttemptID,
		CallID:         job.CallID,
		AttemptRev:     job.AttemptRev,
		Generation:     job.Generation,
		PolicyRev:      job.PolicyRev,
		Status:         status,
		Output:         result.Output,
		ErrorCode:      errorCode,
		InvalidOutput:  invalidOutput,
		Retryable:      retryable,
		RetryAfter:     result.RetryAfter,
		StatusClass:    result.StatusClass,
		ProviderStatus: result.ProviderStatus,
		DurationMS:     result.DurationMS,
		InputTokens:    result.InputTokens,
		OutputTokens:   result.OutputTokens,
		CostMicros:     result.CostMicros,
		UsageKnown:     result.UsageKnown,
		InputDigest:    result.InputDigest,
		ResultDigest:   result.ResultDigest,
		At:             b.nowTime(),
	}
	if b.RevalidateWriteBack != nil {
		in.VerifyWriteBack = func(txCtx context.Context) *Error {
			return b.RevalidateWriteBack(txCtx, facts)
		}
	}
	if _, err := b.Scheduler.ApplyExternalLayerResult(ctx, in); err != nil {
		return fmt.Errorf("split external write-back: %s", err.Code)
	}
	return nil
}

// postSendRetryableProviderCode allows automatic retry only for the three
// explicitly retryable provider outcomes. Credential, policy, isolation,
// hard-quota, timeout and invalid-output results are never retried.
func postSendRetryableProviderCode(code string) bool {
	switch code {
	case splitllm.ErrorCodeProviderNetwork,
		splitllm.ErrorCodeProviderServer,
		splitllm.ErrorCodeProviderCapacity:
		return true
	default:
		return false
	}
}

func splitExternalCallFactsFromLLMJob(job splitllm.Job) SplitExternalCallFacts {
	return SplitExternalCallFacts{
		TenantID:       job.TenantID,
		WorkspaceID:    job.WorkspaceID,
		ProjectID:      job.ProjectID,
		BatchID:        job.BatchID,
		AttemptID:      job.AttemptID,
		CallID:         job.CallID,
		Step:           job.Step,
		Attempt:        job.Attempt,
		ProfileID:      job.ProfileID,
		AgentID:        job.AgentID,
		Model:          job.Model,
		TemplateDigest: job.TemplateDigest,
		Generation:     job.Generation,
		PolicyRev:      job.PolicyRev,
		SourceKind:     job.SourceKind,
		SourceID:       job.SourceID,
		SourceRev:      job.SourceRev,
		SnapshotHash:   job.SnapshotHash,
		BaselineID:     job.BaselineID,
	}
}

func splitExternalInvalidatingError(err error) bool {
	for _, target := range []error{
		splitllm.ErrDeadline,
		splitllm.ErrSendDenied,
		splitllm.ErrWriteBackDenied,
		splitllm.ErrRevoked,
		splitllm.ErrCostLimit,
		splitllm.ErrCostUnknown,
		splitllm.ErrBudgetExceeded,
		splitllm.ErrPricingUnavailable,
		splitllm.ErrInvocationRejected,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

func splitExternalTerminalNoSend(err error) bool {
	for _, target := range []error{
		splitllm.ErrCallAlreadyClaimed,
		splitllm.ErrCallNotActive,
		splitllm.ErrDeadline,
		splitllm.ErrStale,
		splitllm.ErrRevoked,
		splitllm.ErrSendDenied,
		splitllm.ErrSecretUnavailable,
		splitllm.ErrWriteBackDenied,
		splitllm.ErrCostLimit,
		splitllm.ErrCostUnknown,
		splitllm.ErrBudgetExceeded,
		splitllm.ErrPricingUnavailable,
		splitllm.ErrInvocationRejected,
	} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// Ack implements splitllm.Acker. The claimed-call marker ensures an attempt
// that already entered pending->running is never retried through the outbox;
// its outcome is resolved by write-back or the deadline expiry/manual retry
// path. Pre-send denials are completed, pre-send capacity/rate limits retried
// with backoff, and exhausted attempts are marked dead.
func (b *SplitExternalWorkerBridge) Ack(ctx context.Context, job splitllm.Job, processErr error) error {
	if b == nil || b.Queue == nil {
		return nil
	}
	claimed := b.takeClaimed(job.ID)
	if processErr != nil && b.Scheduler != nil && splitExternalInvalidatingError(processErr) {
		if ierr := b.Scheduler.InvalidateExternalAttempt(ctx, SplitExternalAttemptInvalidation{
			TenantID:   job.TenantID,
			BatchID:    job.BatchID,
			Step:       job.Step,
			Attempt:    job.Attempt,
			AttemptID:  job.AttemptID,
			CallID:     job.CallID,
			Generation: job.Generation,
			PolicyRev:  job.PolicyRev,
			Timeout:    errors.Is(processErr, splitllm.ErrDeadline),
			Code:       SplitAttemptErrorFailed,
		}); ierr != nil {
			return ierr
		}
	}
	if processErr == nil || claimed || splitExternalTerminalNoSend(processErr) {
		if qerr := b.Queue.CompleteSplitExternalLayer(ctx, job.ID, job.QueueTries); qerr != nil {
			return qerr
		}
		return nil
	}
	if job.QueueTries >= SplitLayerMaxDispatchAttempts {
		if qerr := b.Queue.FailSplitExternalLayer(ctx, job.ID, "DISPATCH_EXHAUSTED", time.Time{}, job.QueueTries); qerr != nil {
			return qerr
		}
		return nil
	}
	if qerr := b.Queue.FailSplitExternalLayer(ctx, job.ID, "TRANSIENT", b.nowTime().Add(5*time.Second), job.QueueTries); qerr != nil {
		return qerr
	}
	return nil
}

var (
	_ splitllm.JobSource  = (*SplitExternalWorkerBridge)(nil)
	_ splitllm.CallLocker = (*SplitExternalWorkerBridge)(nil)
	_ splitllm.Writer     = (*SplitExternalWorkerBridge)(nil)
	_ splitllm.Acker      = (*SplitExternalWorkerBridge)(nil)
)
