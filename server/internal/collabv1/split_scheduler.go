package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SplitScheduler ports and defaults. The scheduler drives layered candidate
// generation: each layer job is enqueued through the batch transaction into
// the durable outbox, dispatched to a restricted split_candidate task by the
// outbox consumer, and its validated result atomically saved before the next
// layer is triggered.
type SplitSchedulerDeps struct {
	Batches SplitBatchStore
	Queue   SplitLayerQueue
	// ExternalQueue is the dedicated external outbox queue. When nil the
	// scheduler falls back to Queue if it also implements
	// SplitExternalLayerQueue.
	ExternalQueue SplitExternalLayerQueue
	Tasks         SplitCandidateTaskDispatcher
	Audit         AuditSink
	Now           func() time.Time
	Lease         time.Duration
	// AuthorizeDispatch optionally revalidates eligibility and permissions
	// before a layer job is handed to the task service.
	AuthorizeDispatch func(ctx context.Context, job SplitLayerJob) *Error
}

// SplitScheduler is the layered split.v1 candidate generation scheduler and
// outbox consumer. It implements SplitGenerationPort for the batch service.
type SplitScheduler struct {
	Batches           SplitBatchStore
	Queue             SplitLayerQueue
	ExternalQueue     SplitExternalLayerQueue
	Tasks             SplitCandidateTaskDispatcher
	Audit             AuditSink
	Now               func() time.Time
	Lease             time.Duration
	Interval          time.Duration
	AuthorizeDispatch func(ctx context.Context, job SplitLayerJob) *Error
}

// NewSplitScheduler builds a scheduler with defensive defaults.
func NewSplitScheduler(deps SplitSchedulerDeps) *SplitScheduler {
	s := &SplitScheduler{
		Batches:           deps.Batches,
		Queue:             deps.Queue,
		ExternalQueue:     deps.ExternalQueue,
		Tasks:             deps.Tasks,
		Audit:             deps.Audit,
		Now:               deps.Now,
		Lease:             deps.Lease,
		AuthorizeDispatch: deps.AuthorizeDispatch,
	}
	if s.Audit == nil {
		s.Audit = NopAuditSink{}
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	if s.Lease <= 0 {
		s.Lease = time.Minute
	}
	if s.Interval <= 0 {
		s.Interval = 2 * time.Second
	}
	return s
}

func (s *SplitScheduler) nowTime() time.Time { return splitNow(s.Now).UTC() }

// SplitFailureIsTransient reports whether a failure reason is one of the
// explicitly retryable provider outcomes eligible for the single automatic
// layer retry. Hard quota exhaustion, credential, isolation, policy, unknown
// result, invalid output and timeout failures are never transient.
func SplitFailureIsTransient(reason string) bool {
	switch reason {
	case "agent_error.provider_network",
		"agent_error.provider_server_error",
		"agent_error.provider_capacity_or_rate_limit":
		return true
	default:
		return false
	}
}

// StartSplitGeneration implements SplitGenerationPort. It derives the
// restricted layer input, enqueues a durable outbox job inside the batch
// transaction and returns no task ids yet: the outbox consumer dispatches the
// restricted task after the batch commit.
func (s *SplitScheduler) StartSplitGeneration(ctx context.Context, req SplitGenerationRequest) (SplitGenerationStart, *Error) {
	if s == nil || s.Batches == nil {
		return SplitGenerationStart{}, ErrInternal()
	}
	if req.Tx == nil || !ValidUUID(req.BatchID) || !validSplitKind(req.Step) || req.Attempt < 1 ||
		!ValidUUID(req.AttemptID) || !ValidUUID(req.AgentID) || !ValidUUID(req.Identity.UserID) {
		return SplitGenerationStart{}, ErrInternal()
	}
	input, _, err := BuildSplitLayerInput(req.Batch, req.Step, req.Source)
	if err != nil {
		return SplitGenerationStart{}, err
	}
	now := s.nowTime()
	scope := req.Scope
	if scope.TenantID == "" {
		scope = req.Batch.Scope
	}
	job := SplitLayerJob{
		ID:          uuid.NewString(),
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		ScopeKind:   string(scope.Kind),
		ScopeKey:    scope.ScopeKey(),
		BatchID:     req.BatchID,
		Step:        req.Step,
		Attempt:     req.Attempt,
		AttemptID:   req.AttemptID,
		AgentID:     req.AgentID,
		Executor:    SplitExecutorLocal,
		Actor:       req.Identity.UserID,
		InputHash:   SplitLayerInputHash(input),
		Input:       input,
		Trusted:     cloneSplitFields(req.Trusted),
		CreatedAt:   now,
	}
	if err := splitPopulateLayerJobBinding(&job, req.Batch, req.Step, req.Attempt, req.AttemptID, req.AgentID); err != nil {
		return SplitGenerationStart{}, err
	}
	if err := req.Tx.EnqueueSplitLayer(ctx, job); err != nil {
		return SplitGenerationStart{}, err
	}
	return SplitGenerationStart{}, nil
}

// splitPopulateLayerJobBinding copies the server-resolved binding snapshot
// and external call id from the persisted batch step and attempt onto a layer
// job. Local jobs keep the snapshot fields empty.
func splitPopulateLayerJobBinding(job *SplitLayerJob, batch SplitBatchRecord, step string, attemptNo int, attemptID, agentID string) *Error {
	if job == nil {
		return ErrInternal()
	}
	executor := splitExecutorOrDefault(batch.Executor)
	job.Executor = executor
	if executor == SplitExecutorLocal {
		return nil
	}
	stepBinding, ok := splitFindStep(batch.Steps, step)
	if !ok || stepBinding.ProfileID == nil || stepBinding.AgentID == nil {
		return ErrInternal()
	}
	idx := splitFindAttemptIndex(batch.Attempts, step, attemptNo)
	if idx < 0 {
		return ErrInternal()
	}
	attempt := batch.Attempts[idx]
	if attemptID != "" && attempt.ID != attemptID {
		return ErrInternal()
	}
	if agentID != "" && attempt.AgentID != agentID {
		return ErrInternal()
	}
	if err := normalizeSplitAttemptRecord(&attempt); err != nil {
		return err
	}
	if attempt.Executor != SplitExecutorExternal {
		return ErrInternal()
	}
	job.ProfileID = attempt.ProfileID
	job.Generation = attempt.Generation
	job.Model = attempt.Model
	job.TemplateDigest = attempt.TemplateDigest
	job.PolicyRev = attempt.PolicyRev
	job.CallID = attempt.CallID
	job.AttemptRev = splitAttemptRev(attempt.Rev)
	return nil
}

func splitJobBindingForAttempt(job SplitLayerJob, attempt SplitAttemptRecord) SplitLayerJob {
	if splitExecutorOrDefault(attempt.Executor) == SplitExecutorExternal {
		job.Executor = SplitExecutorExternal
		job.ProfileID = attempt.ProfileID
		job.Generation = attempt.Generation
		job.Model = attempt.Model
		job.TemplateDigest = attempt.TemplateDigest
		job.PolicyRev = attempt.PolicyRev
		job.CallID = attempt.CallID
		job.AttemptRev = splitAttemptRev(attempt.Rev)
	} else {
		job.Executor = SplitExecutorLocal
		job.ProfileID = ""
		job.Generation = 0
		job.Model = ""
		job.TemplateDigest = ""
		job.PolicyRev = 0
		job.CallID = ""
		job.AttemptRev = 0
	}
	return job
}

// DispatchPending claims due layer outbox jobs and dispatches each as a
// restricted split_candidate task after verifying batch, scope, attempt, rev
// and input identity. The returned count is the number of newly dispatched
// tasks; claimed jobs that are dropped, expired or recovered bound work are
// not counted as dispatches.
func (s *SplitScheduler) DispatchPending(ctx context.Context, limit int) (int, *Error) {
	if s == nil || s.Batches == nil || s.Queue == nil || s.Tasks == nil {
		return 0, ErrInternal()
	}
	now := s.nowTime()
	jobs, err := s.Queue.ClaimSplitLayers(ctx, now, s.Lease, limit)
	if err != nil {
		return 0, err
	}
	dispatched := 0
	for _, job := range jobs {
		if s.dispatchJob(ctx, job) {
			dispatched++
		}
	}
	return dispatched, nil
}

func (s *SplitScheduler) dispatchJob(ctx context.Context, job SplitLayerJob) bool {
	now := s.nowTime()
	scope := Scope{Kind: ScopeKind(job.ScopeKind), TenantID: job.TenantID, WorkspaceID: job.WorkspaceID, ProjectID: job.ProjectID}
	audit := SplitLayerAudit{
		At:        now,
		Scope:     scope,
		BatchID:   job.BatchID,
		Step:      job.Step,
		Attempt:   job.Attempt,
		AttemptID: job.AttemptID,
		AgentID:   job.AgentID,
		Actor:     job.Actor,
	}
	if splitExecutorOrDefault(job.Executor) == SplitExecutorExternal {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedMismatch
		audit.Code = "EXTERNAL_JOB"
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	batch, berr := s.Batches.GetBatch(ctx, job.TenantID, job.BatchID)
	if berr != nil {
		if berr.Code == CodeNotFound {
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = SplitLayerDispositionDroppedStale
			audit.Code = "BATCH_MISSING"
			if s.completeJob(ctx, job) {
				s.recordAudit(ctx, audit)
			}
		}
		// Store failure: leave the job leased; the lease expiry retries it.
		return false
	}
	audit.Scope = batch.Scope
	if batch.Scope.TenantID != job.TenantID || string(batch.Scope.Kind) != job.ScopeKind || batch.Scope.ScopeKey() != job.ScopeKey ||
		batch.Scope.WorkspaceID != job.WorkspaceID || batch.Scope.ProjectID != job.ProjectID {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedMismatch
		audit.Code = "SCOPE_MISMATCH"
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
	if idx < 0 || batch.Attempts[idx].ID != job.AttemptID || batch.Attempts[idx].AgentID != job.AgentID {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedMismatch
		audit.Code = "ATTEMPT_MISMATCH"
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	attempt := batch.Attempts[idx]
	splitEnrichAuditFromBatch(&audit, batch, attempt)
	if splitExecutorOrDefault(attempt.Executor) == SplitExecutorExternal {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedMismatch
		audit.Code = "EXTERNAL_ATTEMPT"
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	if batch.Status != SplitBatchStatusGenerating {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedStale
		audit.Code = "BATCH_STATE_" + strings.ToUpper(batch.Status)
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	switch attempt.Status {
	case SplitAttemptStatusCancelled:
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedCancelled
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	case SplitAttemptStatusSuperseded:
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedSuperseded
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	case SplitAttemptStatusPending, SplitAttemptStatusRunning:
	default:
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedStale
		audit.Code = "ATTEMPT_STATE_" + strings.ToUpper(attempt.Status)
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	// Check the per-layer deadline with a fresh clock read for this job. After a
	// long outage an attempt can expire while its outbox job is still pending,
	// or while earlier jobs in the same claimed batch were being processed; it
	// must time out instead of entering the task queue.
	now = s.nowTime()
	audit.At = now
	if !attempt.Deadline.IsZero() && !now.Before(attempt.Deadline) {
		s.expireJobAttempt(ctx, job, now, audit, attempt)
		_ = s.completeJob(ctx, job)
		return false
	}
	// A lease may be redelivered after the task/run was already committed but
	// before the outbox row was marked sent. Reuse that bound task instead of
	// enqueueing a duplicate or treating the link conflict as a batch failure.
	if attempt.TaskID != "" && attempt.RunID != "" {
		s.recoverBoundJob(ctx, job, now, audit)
		return false
	}
	if s.AuthorizeDispatch != nil {
		if aerr := s.AuthorizeDispatch(ctx, job); aerr != nil {
			now = s.nowTime()
			audit.At = now
			s.terminalDispatchFailure(ctx, job, now, audit, aerr.Code)
			return false
		}
	}
	inputJSON, merr := json.Marshal(job.Input)
	if merr != nil {
		_ = s.Queue.FailSplitLayer(ctx, job.ID, "INTERNAL", time.Time{}, job.QueueTries)
		return false
	}
	// Authorization and payload serialization can take time. Read the clock
	// again right before dispatch; if the deadline has been reached or passed in
	// the meantime, time the attempt out instead of enqueueing a task for an
	// already expired layer.
	now = s.nowTime()
	audit.At = now
	if !attempt.Deadline.IsZero() && !now.Before(attempt.Deadline) {
		s.expireJobAttempt(ctx, job, now, audit, attempt)
		_ = s.completeJob(ctx, job)
		return false
	}
	start, derr := s.Tasks.DispatchSplitCandidateTask(ctx, SplitCandidateTaskRequest{
		TenantID:        job.TenantID,
		WorkspaceID:     job.WorkspaceID,
		ProjectID:       job.ProjectID,
		ScopeKind:       job.ScopeKind,
		ScopeKey:        job.ScopeKey,
		BatchID:         job.BatchID,
		Step:            job.Step,
		Attempt:         job.Attempt,
		AttemptID:       job.AttemptID,
		AgentID:         job.AgentID,
		InitiatorUserID: job.Actor,
		Input:           inputJSON,
	})
	if derr != nil {
		if (derr.Code == CodeInternal || derr.Status >= 500) && job.QueueTries < SplitLayerMaxDispatchAttempts {
			if ferr := s.Queue.FailSplitLayer(ctx, job.ID, derr.Code, now.Add(5*time.Second), job.QueueTries); ferr == nil {
				audit.Event = SplitAuditLayerRetried
				audit.Disposition = SplitLayerDispositionRetried
				audit.Code = derr.Code
				s.recordAudit(ctx, audit)
			}
			return false
		}
		s.terminalDispatchFailure(ctx, job, now, audit, derr.Code)
		return false
	}
	// Link the dispatched task/run onto the attempt and mark it running. The
	// batch lock re-checks that the attempt is still current.
	txErr := s.Batches.RunSplitTx(ctx, batch.Scope, []string{splitBatchLockKey(job.TenantID, job.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		locked, err := tx.LockBatch(txCtx, job.TenantID, job.BatchID)
		if err != nil {
			return err
		}
		i := splitFindAttemptIndex(locked.Attempts, job.Step, job.Attempt)
		if i < 0 || locked.Attempts[i].ID != job.AttemptID || locked.Status != SplitBatchStatusGenerating {
			return nil
		}
		if locked.Attempts[i].Status != SplitAttemptStatusPending && locked.Attempts[i].Status != SplitAttemptStatusRunning {
			return nil
		}
		locked.Attempts[i].TaskID = start.TaskID
		locked.Attempts[i].RunID = start.RunID
		locked.Attempts[i].InputHash = job.InputHash
		locked.Attempts[i].Status = SplitAttemptStatusRunning
		locked.Rev++
		locked.UpdatedAt = now
		locked.UpdatedBy = job.Actor
		return tx.UpdateBatch(txCtx, locked)
	})
	if txErr != nil {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedStale
		audit.Code = txErr.Code
		if s.completeJob(ctx, job) {
			s.recordAudit(ctx, audit)
		}
		return false
	}
	audit.Event = SplitAuditLayerDispatched
	audit.Disposition = SplitLayerDispositionSaved
	audit.TaskID = start.TaskID
	audit.RunID = start.RunID
	if s.completeJob(ctx, job) {
		s.recordAudit(ctx, audit)
	}
	return true
}

func (s *SplitScheduler) completeJob(ctx context.Context, job SplitLayerJob) bool {
	if s == nil || s.Queue == nil {
		return false
	}
	return s.Queue.CompleteSplitLayer(ctx, job.ID, job.QueueTries) == nil
}

// recoverBoundJob reconciles a redelivered outbox job whose attempt already
// owns a task/run. It records the attempt as running and completes the job
// without enqueueing a second task.
func (s *SplitScheduler) recoverBoundJob(ctx context.Context, job SplitLayerJob, now time.Time, audit SplitLayerAudit) {
	if s == nil || s.Batches == nil {
		return
	}
	handled := false
	bound := false
	var taskID, runID string
	txErr := s.Batches.RunSplitTx(ctx, Scope{TenantID: job.TenantID}, []string{splitBatchLockKey(job.TenantID, job.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, job.TenantID, job.BatchID)
		if err != nil {
			return err
		}
		idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
		if idx < 0 || batch.Attempts[idx].ID != job.AttemptID {
			handled = true
			return nil
		}
		if batch.Status != SplitBatchStatusGenerating {
			handled = true
			return nil
		}
		a := batch.Attempts[idx]
		if a.Status != SplitAttemptStatusPending && a.Status != SplitAttemptStatusRunning {
			handled = true
			return nil
		}
		if a.TaskID == "" || a.RunID == "" {
			return nil
		}
		if a.Status == SplitAttemptStatusRunning && a.InputHash == job.InputHash {
			handled = true
			bound = true
			taskID, runID = a.TaskID, a.RunID
			return nil
		}
		batch.Attempts[idx].TaskID = a.TaskID
		batch.Attempts[idx].RunID = a.RunID
		batch.Attempts[idx].InputHash = job.InputHash
		batch.Attempts[idx].Status = SplitAttemptStatusRunning
		batch.Rev++
		batch.UpdatedAt = now
		batch.UpdatedBy = job.Actor
		if uerr := tx.UpdateBatch(txCtx, batch); uerr != nil {
			return uerr
		}
		handled = true
		bound = true
		taskID, runID = a.TaskID, a.RunID
		return nil
	})
	if txErr != nil || !handled {
		return
	}
	if !s.completeJob(ctx, job) {
		return
	}
	if bound {
		audit.Event = SplitAuditLayerDispatched
		audit.Disposition = SplitLayerDispositionSaved
		audit.TaskID = taskID
		audit.RunID = runID
	} else {
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedStale
		audit.Code = "ATTEMPT_INACTIVE"
	}
	s.recordAudit(ctx, audit)
}

// expireJobAttempt applies per-layer timeout handling to an expired attempt
// at dispatch time, rechecking the attempt under the batch lock.
func (s *SplitScheduler) expireJobAttempt(ctx context.Context, job SplitLayerJob, now time.Time, audit SplitLayerAudit, attempt SplitAttemptRecord) {
	if s == nil || s.Batches == nil {
		return
	}
	_ = s.Batches.RunSplitTx(ctx, Scope{TenantID: job.TenantID}, []string{splitBatchLockKey(job.TenantID, job.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, job.TenantID, job.BatchID)
		if err != nil {
			return err
		}
		idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
		if idx < 0 || batch.Attempts[idx].ID != job.AttemptID || batch.Status != SplitBatchStatusGenerating {
			return nil
		}
		a := batch.Attempts[idx]
		if a.Status != SplitAttemptStatusPending && a.Status != SplitAttemptStatusRunning {
			return nil
		}
		if a.Deadline.IsZero() || now.Before(a.Deadline) {
			return nil
		}
		audit.AttemptID = attempt.ID
		return s.applyTimeoutTx(txCtx, tx, &batch, idx, now, audit)
	})
}

// terminalDispatchFailure fences the outbox row and then reconciles the batch
// under its lock: a stale lease stops here; an attempt bound by another worker
// is recovered rather than failed; only an active unbound attempt fails.
func (s *SplitScheduler) terminalDispatchFailure(ctx context.Context, job SplitLayerJob, now time.Time, audit SplitLayerAudit, code string) {
	if s == nil || s.Queue == nil || s.Batches == nil {
		return
	}
	if ferr := s.Queue.FailSplitLayer(ctx, job.ID, code, time.Time{}, job.QueueTries); ferr != nil {
		return
	}
	outcome, taskID, runID := s.reconcileDispatchFailure(ctx, job, now)
	switch outcome {
	case "bound":
		audit.Event = SplitAuditLayerDispatched
		audit.Disposition = SplitLayerDispositionSaved
		audit.Code = code
		audit.TaskID = taskID
		audit.RunID = runID
	case "stale":
		audit.Event = SplitAuditLayerDropped
		audit.Disposition = SplitLayerDispositionDroppedStale
		audit.Code = "ATTEMPT_INACTIVE"
	case "failed":
		audit.Event = SplitAuditLayerFailed
		audit.Disposition = SplitLayerDispositionFailed
		audit.Code = code
		audit.NotifyUser = job.Actor
	default:
		return
	}
	s.recordAudit(ctx, audit)
}

func (s *SplitScheduler) reconcileDispatchFailure(ctx context.Context, job SplitLayerJob, now time.Time) (string, string, string) {
	outcome := "error"
	taskID, runID := "", ""
	txErr := s.Batches.RunSplitTx(ctx, Scope{TenantID: job.TenantID}, []string{splitBatchLockKey(job.TenantID, job.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, job.TenantID, job.BatchID)
		if err != nil {
			return err
		}
		idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
		if idx < 0 || batch.Attempts[idx].ID != job.AttemptID || batch.Status != SplitBatchStatusGenerating {
			outcome = "stale"
			return nil
		}
		a := batch.Attempts[idx]
		if a.Status != SplitAttemptStatusPending && a.Status != SplitAttemptStatusRunning {
			outcome = "stale"
			return nil
		}
		if a.TaskID != "" && a.RunID != "" {
			if a.Status == SplitAttemptStatusPending || a.InputHash != job.InputHash {
				batch.Attempts[idx].Status = SplitAttemptStatusRunning
				batch.Attempts[idx].InputHash = job.InputHash
				batch.Rev++
				batch.UpdatedAt = now
				batch.UpdatedBy = batch.Actor
				if uerr := tx.UpdateBatch(txCtx, batch); uerr != nil {
					return uerr
				}
			}
			outcome = "bound"
			taskID, runID = a.TaskID, a.RunID
			return nil
		}
		if a.TaskID != "" || a.RunID != "" {
			outcome = "stale"
			return nil
		}
		batch.Attempts[idx].Status = SplitAttemptStatusFailed
		batch.Attempts[idx].ErrorCode = SplitAttemptErrorFailed
		for i := range batch.Attempts {
			if i != idx && (batch.Attempts[i].Status == SplitAttemptStatusPending || batch.Attempts[i].Status == SplitAttemptStatusRunning) {
				batch.Attempts[i].Status = SplitAttemptStatusCancelled
			}
		}
		batch.Status = SplitBatchStatusFailed
		batch.Rev++
		batch.UpdatedAt = now
		batch.UpdatedBy = batch.CreatedBy
		if uerr := tx.UpdateBatch(txCtx, batch); uerr != nil {
			return uerr
		}
		outcome = "failed"
		return nil
	})
	if txErr != nil {
		return "error", "", ""
	}
	return outcome, taskID, runID
}

func splitFindAttemptIndex(attempts []SplitAttemptRecord, step string, attempt int) int {
	for i := range attempts {
		if attempts[i].Step == step && attempts[i].Attempt == attempt {
			return i
		}
	}
	return -1
}

func splitNextAttemptNumber(attempts []SplitAttemptRecord, step string) int {
	next := 1
	for _, a := range attempts {
		if a.Step == step && a.Attempt >= next {
			next = a.Attempt + 1
		}
	}
	return next
}

// ExpireLayers processes active attempts whose per-layer 120 second deadline
// has passed. Timed out attempts fail with AGENT_TIMEOUT, the batch moves to
// failed and the result audit records the initiator notification target.
func (s *SplitScheduler) ExpireLayers(ctx context.Context, limit int) (int, *Error) {
	if s == nil || s.Batches == nil {
		return 0, ErrInternal()
	}
	src, ok := s.Batches.(SplitExpiredAttemptSource)
	if !ok {
		return 0, nil
	}
	now := s.nowTime()
	refs, err := src.ListExpiredSplitAttempts(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	expired := 0
	for _, ref := range refs {
		if _, aerr := s.ApplyLayerResult(ctx, SplitLayerResultInput{
			TenantID:  ref.TenantID,
			BatchID:   ref.BatchID,
			Step:      ref.Step,
			Attempt:   ref.Attempt,
			AttemptID: ref.AttemptID,
			TaskID:    ref.TaskID,
			RunID:     ref.RunID,
			Status:    "timeout",
			At:        now,
		}); aerr == nil {
			expired++
		}
	}
	return expired, nil
}

// Run polls the layer outbox and the layer deadlines until ctx is cancelled.
func (s *SplitScheduler) Run(ctx context.Context) {
	if s == nil {
		return
	}
	interval := s.Interval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		_, _ = s.ExpireLayers(ctx, 50)
		_, _ = s.ExpireExternalLayers(ctx, 50)
		if s.Queue != nil && s.Tasks != nil {
			_, _ = s.DispatchPending(ctx, 20)
		}
		timer.Reset(interval)
	}
}

// ApplyLayerResult ingests one candidate layer outcome. It verifies tenant,
// batch, attempt, task and run linkage, rejects late/duplicate/cancelled
// results with audit only, validates split.v1 output strictly, atomically
// saves the whole layer and triggers the next layer or moves the batch to
// review. Business objects are never created here.
func (s *SplitScheduler) ApplyLayerResult(ctx context.Context, in SplitLayerResultInput) (*SplitLayerApplyResult, *Error) {
	if s == nil || s.Batches == nil {
		return nil, ErrInternal()
	}
	if !ValidUUID(in.TenantID) || !ValidUUID(in.BatchID) || !validSplitKind(in.Step) || in.Attempt < 1 {
		return nil, ErrInvalidField("batch", "layer result identity is invalid")
	}
	switch in.Status {
	case "succeeded", "failed", "timeout":
	default:
		return nil, ErrInvalidField("status", "layer result status must be succeeded, failed or timeout")
	}
	at := in.At
	if at.IsZero() {
		at = s.nowTime()
	}
	at = at.UTC()
	var job SplitLayerJob
	jobFound := false
	if s.Queue != nil {
		var jerr *Error
		job, jobFound, jerr = s.Queue.GetSplitLayerJob(ctx, in.TenantID, in.BatchID, in.Step, in.Attempt)
		if jerr != nil {
			return nil, jerr
		}
	}
	result := &SplitLayerApplyResult{}
	txErr := s.Batches.RunSplitTx(ctx, Scope{TenantID: in.TenantID}, []string{splitBatchLockKey(in.TenantID, in.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, in.TenantID, in.BatchID)
		if err != nil {
			return err
		}
		audit := SplitLayerAudit{
			At:          at,
			Scope:       batch.Scope,
			BatchID:     batch.ID,
			Step:        in.Step,
			Attempt:     in.Attempt,
			AttemptID:   in.AttemptID,
			RunID:       in.RunID,
			TaskID:      in.TaskID,
			Actor:       batch.Actor,
			SourceKind:  batch.Source.Kind,
			SourceID:    batch.Source.ID,
			SourceRev:   batch.Source.Rev,
			InputDigest: in.InputDigest,
		}
		splitApplyLocalResultMetaToAudit(&audit, in)
		idx := splitFindAttemptIndex(batch.Attempts, in.Step, in.Attempt)
		if idx < 0 {
			result.Disposition = SplitLayerDispositionDroppedMismatch
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = "ATTEMPT_NOT_FOUND"
			s.recordAudit(txCtx, audit)
			return nil
		}
		attempt := batch.Attempts[idx]
		splitEnrichAuditFromBatch(&audit, batch, attempt)
		audit.AttemptID = attempt.ID
		audit.AgentID = attempt.AgentID
		if attempt.TaskID != "" {
			audit.TaskID = attempt.TaskID
		}
		if attempt.RunID != "" {
			audit.RunID = attempt.RunID
		}
		mismatch := (in.AttemptID != "" && in.AttemptID != attempt.ID) ||
			(in.TaskID != "" && attempt.TaskID != "" && in.TaskID != attempt.TaskID) ||
			(in.RunID != "" && attempt.RunID != "" && in.RunID != attempt.RunID)
		if mismatch {
			result.Disposition = SplitLayerDispositionDroppedMismatch
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = "IDENTITY_MISMATCH"
			s.recordAudit(txCtx, audit)
			return nil
		}
		// External attempts are driven by the external worker and never accept
		// local daemon task callbacks or local result application.
		if splitExecutorOrDefault(attempt.Executor) == SplitExecutorExternal {
			result.Disposition = SplitLayerDispositionDroppedMismatch
			result.Code = "EXTERNAL_ATTEMPT"
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = result.Code
			audit.ProfileID = attempt.ProfileID
			audit.Generation = attempt.Generation
			audit.CallID = attempt.CallID
			s.recordAudit(txCtx, audit)
			return nil
		}
		switch attempt.Status {
		case SplitAttemptStatusCancelled:
			result.Disposition = SplitLayerDispositionDroppedCancelled
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = "ATTEMPT_CANCELLED"
			s.recordAudit(txCtx, audit)
			return nil
		case SplitAttemptStatusSuperseded:
			result.Disposition = SplitLayerDispositionDroppedSuperseded
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = "ATTEMPT_SUPERSEDED"
			s.recordAudit(txCtx, audit)
			return nil
		case SplitAttemptStatusSucceeded, SplitAttemptStatusFailed:
			disposition := SplitLayerDispositionDroppedDuplicate
			code := "ATTEMPT_ALREADY_TERMINAL"
			if attempt.Status == SplitAttemptStatusFailed && attempt.ErrorCode == SplitAttemptErrorTimeout {
				disposition = SplitLayerDispositionDroppedLate
				code = "ATTEMPT_TIMED_OUT"
			}
			result.Disposition = disposition
			result.Code = code
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = disposition
			audit.Code = code
			s.recordAudit(txCtx, audit)
			return nil
		}
		if batch.Status != SplitBatchStatusGenerating {
			result.Disposition = SplitLayerDispositionDroppedLate
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = result.Disposition
			audit.Code = "BATCH_STATE_" + strings.ToUpper(batch.Status)
			s.recordAudit(txCtx, audit)
			return nil
		}
		if !attempt.Deadline.IsZero() && !at.Before(attempt.Deadline) {
			result.Disposition = SplitLayerDispositionDroppedLate
			if in.Status == "timeout" {
				result.Disposition = SplitLayerDispositionFailed
			}
			if err := s.applyTimeoutTx(txCtx, tx, &batch, idx, at, audit); err != nil {
				return err
			}
			result.Code = SplitAttemptErrorTimeout
			result.Attempt = batch.Attempts[idx]
			batchCopy := cloneSplitBatchRecord(batch)
			result.Batch = &batchCopy
			return nil
		}
		switch in.Status {
		case "failed", "timeout":
			invalidOutput := in.Status == "failed" && in.InvalidOutput
			return s.applyAttemptFailureTx(txCtx, tx, &batch, idx, in, at, audit, result, invalidOutput, "", job, jobFound)
		case "succeeded":
			return s.applyAttemptSuccessTx(txCtx, tx, &batch, idx, in, at, audit, result, job, jobFound)
		}
		return nil
	})
	if txErr != nil {
		return nil, txErr
	}
	return result, nil
}

// splitEnrichAuditFromBatch copies the immutable source version and attempt
// binding snapshot onto a split layer audit record. It only carries ids,
// digests and counters; provider bodies and raw errors never enter audits.
func splitEnrichAuditFromBatch(audit *SplitLayerAudit, batch SplitBatchRecord, attempt SplitAttemptRecord) {
	if audit == nil {
		return
	}
	audit.SourceKind = batch.Source.Kind
	audit.SourceID = batch.Source.ID
	audit.SourceRev = batch.Source.Rev
	if attempt.ID == "" {
		return
	}
	audit.AttemptID = attempt.ID
	if attempt.AgentID != "" {
		audit.AgentID = attempt.AgentID
	}
	if attempt.ProfileID != "" {
		audit.ProfileID = attempt.ProfileID
	}
	if attempt.Generation > 0 {
		audit.Generation = attempt.Generation
	}
	if attempt.CallID != "" {
		audit.CallID = attempt.CallID
	}
	if attempt.Model != "" {
		audit.Model = attempt.Model
	}
	if attempt.TemplateDigest != "" {
		audit.TemplateDigest = attempt.TemplateDigest
	}
	if attempt.PolicyRev > 0 {
		audit.PolicyRev = attempt.PolicyRev
	}
	if attempt.RunID != "" {
		audit.RunID = attempt.RunID
	}
	if attempt.TaskID != "" {
		audit.TaskID = attempt.TaskID
	}
}

func splitEnrichAuditFromJob(audit *SplitLayerAudit, job SplitLayerJob) {
	if audit == nil {
		return
	}
	if job.AgentID != "" {
		audit.AgentID = job.AgentID
	}
	if job.ProfileID != "" {
		audit.ProfileID = job.ProfileID
	}
	if job.Generation > 0 {
		audit.Generation = job.Generation
	}
	if job.CallID != "" {
		audit.CallID = job.CallID
	}
	if job.Model != "" {
		audit.Model = job.Model
	}
	if job.TemplateDigest != "" {
		audit.TemplateDigest = job.TemplateDigest
	}
	if job.PolicyRev > 0 {
		audit.PolicyRev = job.PolicyRev
	}
}

func splitApplyResultMetaToAudit(audit *SplitLayerAudit, statusClass string, providerStatus int, durationMS, inputTokens, outputTokens, costMicros int64, usageKnown bool, inputDigest, resultDigest string) {
	if audit == nil {
		return
	}
	if statusClass != "" {
		audit.StatusClass = statusClass
	}
	if providerStatus != 0 {
		audit.ProviderStatus = providerStatus
	}
	if durationMS > 0 {
		audit.DurationMS = durationMS
	}
	if inputTokens > 0 {
		audit.InputTokens = inputTokens
	}
	if outputTokens > 0 {
		audit.OutputTokens = outputTokens
	}
	if costMicros != 0 {
		audit.CostMicros = costMicros
	}
	if usageKnown {
		audit.UsageKnown = true
	}
	if inputDigest != "" {
		audit.InputDigest = inputDigest
	}
	if resultDigest != "" {
		audit.ResultDigest = resultDigest
	}
}

func splitApplyLocalResultMetaToAudit(audit *SplitLayerAudit, in SplitLayerResultInput) {
	splitApplyResultMetaToAudit(audit, in.StatusClass, in.ProviderStatus, in.DurationMS, in.InputTokens, in.OutputTokens, in.CostMicros, in.UsageKnown, in.InputDigest, in.ResultDigest)
}

func splitApplyExternalResultMetaToAudit(audit *SplitLayerAudit, in SplitExternalLayerResultInput) {
	splitApplyResultMetaToAudit(audit, in.StatusClass, in.ProviderStatus, in.DurationMS, in.InputTokens, in.OutputTokens, in.CostMicros, in.UsageKnown, in.InputDigest, in.ResultDigest)
}

func splitAuditBindingMetadata(a SplitLayerAudit) map[string]any {
	return map[string]any{
		"agent_id":        a.AgentID,
		"profile_id":      a.ProfileID,
		"generation":      a.Generation,
		"model":           a.Model,
		"template_digest": a.TemplateDigest,
		"policy_rev":      a.PolicyRev,
		"call_id":         a.CallID,
		"step":            a.Step,
		"attempt":         a.Attempt,
		"attempt_id":      a.AttemptID,
	}
}

func (s *SplitScheduler) auditOutcome(audit SplitLayerAudit, event, disposition, code, nextStep string, nodes int, notify string) SplitLayerAudit {
	audit.Event = event
	audit.Disposition = disposition
	audit.Code = code
	audit.NextStep = nextStep
	audit.NodeCount = nodes
	audit.NotifyUser = notify
	return audit
}

func (s *SplitScheduler) applyTimeoutTx(ctx context.Context, tx SplitTx, batch *SplitBatchRecord, idx int, at time.Time, audit SplitLayerAudit) *Error {
	attempt := batch.Attempts[idx]
	splitEnrichAuditFromBatch(&audit, *batch, attempt)
	batch.Attempts[idx].Status = SplitAttemptStatusFailed
	batch.Attempts[idx].ErrorCode = SplitAttemptErrorTimeout
	// Any other active attempt for the batch is cancelled so a late result
	// cannot apply after the timeout.
	for i := range batch.Attempts {
		if i != idx && (batch.Attempts[i].Status == SplitAttemptStatusPending || batch.Attempts[i].Status == SplitAttemptStatusRunning) {
			batch.Attempts[i].Status = SplitAttemptStatusCancelled
		}
	}
	if batch.Status != SplitBatchStatusCommitted {
		batch.Status = SplitBatchStatusFailed
	}
	batch.Rev++
	batch.UpdatedAt = at
	batch.UpdatedBy = batch.Actor
	if err := tx.UpdateBatch(ctx, *batch); err != nil {
		return err
	}
	audit = s.auditOutcome(audit, SplitAuditLayerTimeout, SplitLayerDispositionFailed, SplitAttemptErrorTimeout, "", 0, batch.Actor)
	audit.AttemptID = attempt.ID
	audit.RunID = attempt.RunID
	audit.TaskID = attempt.TaskID
	s.recordAudit(ctx, audit)
	return nil
}

func (s *SplitScheduler) applyAttemptFailureTx(ctx context.Context, tx SplitTx, batch *SplitBatchRecord, idx int, in SplitLayerResultInput, at time.Time, audit SplitLayerAudit, result *SplitLayerApplyResult, invalidOutput bool, code string, job SplitLayerJob, jobFound bool) *Error {
	attempt := batch.Attempts[idx]
	splitEnrichAuditFromBatch(&audit, *batch, attempt)
	splitApplyLocalResultMetaToAudit(&audit, in)
	if invalidOutput {
		code = SplitAttemptErrorInvalidOutput
	} else if in.Status == "timeout" || in.ErrorCode == SplitAttemptErrorTimeout {
		code = SplitAttemptErrorTimeout
	} else {
		code = SplitAttemptErrorFailed
	}
	// Transient transport/provider errors retry automatically at most once
	// with the same restricted input and agent, honoring Retry-After and the
	// original per-layer deadline. Invalid output, timeout, terminal provider
	// errors and a second failure are terminal. Existing reviewed nodes are
	// preserved because the batch tree is never reset here.
	if !invalidOutput && in.Transient && jobFound && attempt.Attempt == 1 &&
		code == SplitAttemptErrorFailed && SplitFailureIsTransient(in.ErrorCode) {
		nextDeadline := attempt.Deadline
		if nextDeadline.IsZero() {
			nextDeadline = at.Add(SplitLayerTimeout)
		}
		retryAt := at
		if in.RetryAfter > 0 {
			retryAt = at.Add(in.RetryAfter)
		}
		// Retry only when the retry budget (one automatic retry) and the
		// remaining layer deadline allow the delayed attempt to start.
		if retryAt.Before(nextDeadline) {
			nextNo := splitNextAttemptNumber(batch.Attempts, attempt.Step)
			next := SplitAttemptRecord{
				ID:        uuid.NewString(),
				Step:      attempt.Step,
				Attempt:   nextNo,
				AgentID:   attempt.AgentID,
				InputHash: job.InputHash,
				Status:    SplitAttemptStatusPending,
				Deadline:  nextDeadline,
			}
			if splitExecutorOrDefault(attempt.Executor) == SplitExecutorExternal {
				next.Executor = SplitExecutorExternal
				next.ProfileID = attempt.ProfileID
				next.Generation = attempt.Generation
				next.Model = attempt.Model
				next.TemplateDigest = attempt.TemplateDigest
				next.PolicyRev = attempt.PolicyRev
				next.CallID = uuid.NewString()
			}
			batch.Attempts[idx].Status = SplitAttemptStatusFailed
			batch.Attempts[idx].ErrorCode = in.ErrorCode
			job.ID = uuid.NewString()
			job.Attempt = nextNo
			job.AttemptID = next.ID
			job.CreatedAt = at
			job.NotBefore = retryAt
			job.QueueStatus = ""
			job.QueueTries = 0
			job = splitJobBindingForAttempt(job, next)
			if enqErr := tx.EnqueueSplitLayer(ctx, job); enqErr != nil {
				// Without a new job the layer cannot continue; fail terminally.
				result.Disposition = SplitLayerDispositionFailed
				result.Code = enqErr.Code
				_ = enqErr
			} else {
				batch.Attempts = append(batch.Attempts, next)
				batch.Rev++
				batch.UpdatedAt = at
				batch.UpdatedBy = batch.Actor
				if uerr := tx.UpdateBatch(ctx, *batch); uerr != nil {
					return uerr
				}
				result.Disposition = SplitLayerDispositionRetried
				result.Code = in.ErrorCode
				result.Attempt = next
				result.NextStep = attempt.Step
				audit = s.auditOutcome(audit, SplitAuditLayerRetried, SplitLayerDispositionRetried, in.ErrorCode, attempt.Step, 0, "")
				audit.RetryAfterMS = in.RetryAfter.Milliseconds()
				audit.RetryAt = retryAt
				s.recordAudit(ctx, audit)
				batchCopy := cloneSplitBatchRecord(*batch)
				result.Batch = &batchCopy
				return nil
			}
		}
	}
	batch.Attempts[idx].Status = SplitAttemptStatusFailed
	batch.Attempts[idx].ErrorCode = code
	for i := range batch.Attempts {
		if i != idx && (batch.Attempts[i].Status == SplitAttemptStatusPending || batch.Attempts[i].Status == SplitAttemptStatusRunning) {
			batch.Attempts[i].Status = SplitAttemptStatusCancelled
		}
	}
	batch.Status = SplitBatchStatusFailed
	batch.Rev++
	batch.UpdatedAt = at
	batch.UpdatedBy = batch.Actor
	if uerr := tx.UpdateBatch(ctx, *batch); uerr != nil {
		return uerr
	}
	result.Disposition = SplitLayerDispositionFailed
	result.Code = code
	result.Attempt = batch.Attempts[idx]
	event := SplitAuditLayerFailed
	if code == SplitAttemptErrorTimeout {
		event = SplitAuditLayerTimeout
	}
	audit = s.auditOutcome(audit, event, SplitLayerDispositionFailed, code, "", 0, batch.Actor)
	s.recordAudit(ctx, audit)
	batchCopy := cloneSplitBatchRecord(*batch)
	result.Batch = &batchCopy
	return nil
}

func (s *SplitScheduler) applyAttemptSuccessTx(ctx context.Context, tx SplitTx, batch *SplitBatchRecord, idx int, in SplitLayerResultInput, at time.Time, audit SplitLayerAudit, result *SplitLayerApplyResult, job SplitLayerJob, jobFound bool) *Error {
	attempt := batch.Attempts[idx]
	splitEnrichAuditFromBatch(&audit, *batch, attempt)
	splitApplyLocalResultMetaToAudit(&audit, in)
	original := cloneSplitBatchRecord(*batch)
	failInvalid := func(code string) *Error {
		audit = s.auditOutcome(audit, SplitAuditLayerFailed, SplitLayerDispositionFailed, code, "", 0, batch.Actor)
		return s.applyAttemptFailureTx(ctx, tx, batch, idx, in, at, audit, result, true, code, job, jobFound)
	}
	failTerminal := func() *Error {
		*batch = original
		terminalIn := in
		terminalIn.Status = "failed"
		terminalIn.Transient = false
		audit = s.auditOutcome(audit, SplitAuditLayerFailed, SplitLayerDispositionFailed, SplitAttemptErrorFailed, "", 0, batch.Actor)
		return s.applyAttemptFailureTx(ctx, tx, batch, idx, terminalIn, at, audit, result, false, "", job, jobFound)
	}
	out, derr := DecodeSplitCandidateOutput(in.Output)
	if derr != nil {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	if out.Step != in.Step {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	_, allowedParents, serr := BuildSplitLayerInput(*batch, in.Step, SplitCandidateSource{Kind: batch.Source.Kind})
	if serr != nil {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	remaining := SplitMaxNodes - len(batch.Nodes)
	if verr := ValidateSplitLayerCandidates(in.Step, out, allowedParents, remaining); verr != nil {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	trusted := SplitNodeFields{}
	source := SplitCandidateSource{Kind: batch.Source.Kind}
	if jobFound {
		trusted = job.Trusted
		source = job.Input.Source
	}
	nodes, berr := BuildSplitLayerNodes(*batch, in.Step, attempt.ID, out, trusted)
	if berr != nil {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	allContract := append(splitNodesFromRecords(batch.Nodes), splitNodesFromRecords(nodes)...)
	if len(splitMarshalJSON(allContract)) > SplitMaxPayloadBytes {
		return failInvalid(SplitAttemptErrorInvalidOutput)
	}
	batch.Nodes = append(batch.Nodes, nodes...)
	allNodes := splitNodesFromRecords(batch.Nodes)
	batch.TreeHash = ComputeSplitTreeHash(allNodes)
	batch.Violations = ComputeSplitTreeViolations(batch.Source.Kind, nil, batch.Steps, allNodes)
	if batch.Violations == nil {
		batch.Violations = []SplitViolation{}
	}
	sum := sha256.Sum256(in.Output)
	batch.Attempts[idx].Status = SplitAttemptStatusSucceeded
	batch.Attempts[idx].OutputHash = hex.EncodeToString(sum[:])
	batch.Attempts[idx].ErrorCode = ""

	nextStep, nextAgent := splitNextAgentStep(batch.Steps, in.Step)
	nextTriggered := ""
	if nextAgent != nil {
		if source.Kind == "" {
			source.Kind = batch.Source.Kind
		}
		if nextInput, _, ierr := BuildSplitLayerInput(*batch, nextStep, source); ierr == nil {
			txExternal := splitExecutorOrDefault(batch.Executor) == SplitExecutorExternal
			var nextBinding SplitStep
			pauseForReconfirmation := false
			if txExternal {
				var ok bool
				nextBinding, ok = splitFindStep(batch.Steps, nextStep)
				if !ok || nextBinding.ProfileID == nil || nextBinding.Generation < 1 ||
					nextBinding.Model == "" || nextBinding.TemplateDigest == "" || nextBinding.PolicyRev < 1 {
					return failTerminal()
				}
				// A binding switch advanced the batch generation. Unrun layers
				// still carry their old snapshot and must be reconfirmed one by
				// one instead of auto-advancing.
				pauseForReconfirmation = nextBinding.Generation != batch.Generation
			}
			if pauseForReconfirmation {
				batch.Status = SplitBatchStatusReview
			} else {
				nextNo := splitNextAttemptNumber(batch.Attempts, nextStep)
				nextAttempt := SplitAttemptRecord{
					ID:        uuid.NewString(),
					Step:      nextStep,
					Attempt:   nextNo,
					AgentID:   *nextAgent,
					InputHash: SplitLayerInputHash(nextInput),
					Status:    SplitAttemptStatusPending,
					Deadline:  at.Add(SplitLayerTimeout),
				}
				if txExternal {
					nextAttempt.Executor = SplitExecutorExternal
					nextAttempt.ProfileID = *nextBinding.ProfileID
					nextAttempt.Generation = nextBinding.Generation
					nextAttempt.Model = nextBinding.Model
					nextAttempt.TemplateDigest = nextBinding.TemplateDigest
					nextAttempt.PolicyRev = nextBinding.PolicyRev
					nextAttempt.CallID = uuid.NewString()
					nextAttempt.InputHash = splitReceiptRequestHash(map[string]any{
						"input_hash":      SplitLayerInputHash(nextInput),
						"executor":        SplitExecutorExternal,
						"profile_id":      nextAttempt.ProfileID,
						"generation":      nextAttempt.Generation,
						"model":           nextAttempt.Model,
						"template_digest": nextAttempt.TemplateDigest,
						"policy_rev":      nextAttempt.PolicyRev,
					})
				}
				job := SplitLayerJob{
					ID:          uuid.NewString(),
					TenantID:    batch.Scope.TenantID,
					WorkspaceID: batch.Scope.WorkspaceID,
					ProjectID:   batch.Scope.ProjectID,
					ScopeKind:   string(batch.Scope.Kind),
					ScopeKey:    batch.Scope.ScopeKey(),
					BatchID:     batch.ID,
					Step:        nextStep,
					Attempt:     nextNo,
					AttemptID:   nextAttempt.ID,
					AgentID:     *nextAgent,
					Actor:       batch.Actor,
					InputHash:   nextAttempt.InputHash,
					Input:       nextInput,
					Trusted:     trusted,
					CreatedAt:   at,
				}
				job = splitJobBindingForAttempt(job, nextAttempt)
				if enqErr := tx.EnqueueSplitLayer(ctx, job); enqErr != nil {
					return failTerminal()
				}
				batch.Attempts = append(batch.Attempts, nextAttempt)
				batch.Status = SplitBatchStatusGenerating
				nextTriggered = nextStep
			}
		} else {
			batch.Status = SplitBatchStatusReview
		}
	} else {
		batch.Status = SplitBatchStatusReview
	}
	batch.Rev++
	batch.UpdatedAt = at
	batch.UpdatedBy = batch.Actor
	if uerr := tx.UpdateBatch(ctx, *batch); uerr != nil {
		return uerr
	}
	result.Disposition = SplitLayerDispositionSaved
	result.LayerNodes = len(nodes)
	result.NextStep = nextTriggered
	result.Attempt = batch.Attempts[idx]
	batchCopy := cloneSplitBatchRecord(*batch)
	result.Batch = &batchCopy
	audit = s.auditOutcome(audit, SplitAuditLayerSaved, SplitLayerDispositionSaved, "", nextTriggered, len(nodes), "")
	s.recordAudit(ctx, audit)
	return nil
}

func (s *SplitScheduler) externalQueue() SplitExternalLayerQueue {
	if s == nil {
		return nil
	}
	if s.ExternalQueue != nil {
		return s.ExternalQueue
	}
	if q, ok := s.Queue.(SplitExternalLayerQueue); ok {
		return q
	}
	return nil
}

// ExpireExternalLayers processes active external attempts whose per-layer 120
// second deadline has passed. Timed out attempts fail with AGENT_TIMEOUT, the
// batch moves to failed and the result audit records the initiator notification
// target. Pending and running attempts expire the same way; results arriving
// after the deadline are dropped as late.
func (s *SplitScheduler) ExpireExternalLayers(ctx context.Context, limit int) (int, *Error) {
	if s == nil || s.Batches == nil {
		return 0, ErrInternal()
	}
	src, ok := s.Batches.(SplitExpiredExternalAttemptSource)
	if !ok {
		return 0, nil
	}
	now := s.nowTime()
	refs, err := src.ListExpiredExternalSplitAttempts(ctx, now, limit)
	if err != nil {
		return 0, err
	}
	expired := 0
	for _, ref := range refs {
		if s.expireExternalAttempt(ctx, ref, now) {
			expired++
		}
	}
	return expired, nil
}

func (s *SplitScheduler) expireExternalAttempt(ctx context.Context, ref SplitAttemptRef, _ time.Time) bool {
	handled := false
	txErr := s.Batches.RunSplitTx(ctx, Scope{TenantID: ref.TenantID}, []string{splitBatchLockKey(ref.TenantID, ref.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, ref.TenantID, ref.BatchID)
		if err != nil {
			return err
		}
		if batch.Status != SplitBatchStatusGenerating {
			return nil
		}
		idx := splitFindAttemptIndex(batch.Attempts, ref.Step, ref.Attempt)
		if idx < 0 {
			return nil
		}
		attempt := batch.Attempts[idx]
		if attempt.ID != ref.AttemptID || splitExecutorOrDefault(attempt.Executor) != SplitExecutorExternal ||
			attempt.CallID != ref.CallID ||
			(attempt.Status != SplitAttemptStatusPending && attempt.Status != SplitAttemptStatusRunning) {
			return nil
		}
		// Re-read the clock under the batch lock: time may have crossed the
		// deadline while waiting for the lock or while earlier rows expired.
		now := s.nowTime().UTC()
		if !attempt.Deadline.IsZero() && now.Before(attempt.Deadline) {
			return nil
		}
		audit := SplitLayerAudit{
			At:         now,
			Scope:      batch.Scope,
			BatchID:    batch.ID,
			Step:       ref.Step,
			Attempt:    ref.Attempt,
			AttemptID:  attempt.ID,
			AgentID:    attempt.AgentID,
			ProfileID:  attempt.ProfileID,
			Generation: attempt.Generation,
			CallID:     attempt.CallID,
			Actor:      batch.Actor,
		}
		if err := s.applyTimeoutTx(txCtx, tx, &batch, idx, now, audit); err != nil {
			return err
		}
		handled = true
		return nil
	})
	return txErr == nil && handled
}

// InvalidateExternalAttempt invalidates an active external attempt whose
// permission was revoked, whose write-back was denied, or whose deadline
// error was observed by the worker. The terminal transition runs under the
// batch lock and only touches a pending/running external attempt matching the
// full identity and binding snapshot; a late provider response cannot revive
// an invalidated attempt and is audited as dropped.
func (s *SplitScheduler) InvalidateExternalAttempt(ctx context.Context, in SplitExternalAttemptInvalidation) *Error {
	if s == nil || s.Batches == nil {
		return ErrInternal()
	}
	if !ValidUUID(in.TenantID) || !ValidUUID(in.BatchID) || !validSplitKind(in.Step) || in.Attempt < 1 ||
		!ValidUUID(in.AttemptID) || !ValidUUID(in.CallID) || in.Generation < 1 || in.PolicyRev < 1 {
		return ErrInvalidField("attempt", "external attempt invalidation identity is invalid")
	}
	return s.Batches.RunSplitTx(ctx, Scope{TenantID: in.TenantID}, []string{splitBatchLockKey(in.TenantID, in.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, in.TenantID, in.BatchID)
		if err != nil {
			return err
		}
		if batch.Status != SplitBatchStatusGenerating {
			return nil
		}
		idx := splitFindAttemptIndex(batch.Attempts, in.Step, in.Attempt)
		if idx < 0 {
			return nil
		}
		attempt := batch.Attempts[idx]
		if attempt.ID != in.AttemptID || attempt.CallID != in.CallID ||
			splitExecutorOrDefault(attempt.Executor) != SplitExecutorExternal ||
			attempt.Generation != in.Generation || batch.Generation != in.Generation ||
			attempt.PolicyRev != in.PolicyRev {
			return nil
		}
		if attempt.Status != SplitAttemptStatusPending && attempt.Status != SplitAttemptStatusRunning {
			return nil
		}
		now := s.nowTime()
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
		splitEnrichAuditFromBatch(&audit, batch, attempt)
		if in.Timeout {
			return s.applyTimeoutTx(txCtx, tx, &batch, idx, now, audit)
		}
		code := in.Code
		if code == "" {
			code = SplitAttemptErrorFailed
		}
		result := &SplitLayerApplyResult{}
		localIn := SplitLayerResultInput{
			TenantID:  in.TenantID,
			BatchID:   in.BatchID,
			Step:      in.Step,
			Attempt:   in.Attempt,
			AttemptID: in.AttemptID,
			Status:    "failed",
			ErrorCode: code,
			At:        now,
		}
		return s.applyAttemptFailureTx(txCtx, tx, &batch, idx, localIn, now, audit, result, false, code, SplitLayerJob{}, false)
	})
}

// ApplyExternalLayerResult ingests one external attempt outcome. Under the
// batch lock it matches tenant, batch, step, attempt id, call id, revision,
// generation, policy revision, batch state and an unexpired running attempt.
// A conditional single-row update is the only terminal write: zero matches
// record a drop audit and change nothing. On a match the result is applied
// through the same layered save path as local results, atomically persisting
// candidate nodes and the next external layer job (with a fresh call id) or
// moving the batch to review/failed.
func (s *SplitScheduler) ApplyExternalLayerResult(ctx context.Context, in SplitExternalLayerResultInput) (*SplitLayerApplyResult, *Error) {
	if s == nil || s.Batches == nil {
		return nil, ErrInternal()
	}
	if !ValidUUID(in.TenantID) || !ValidUUID(in.BatchID) || !validSplitKind(in.Step) || in.Attempt < 1 ||
		!ValidUUID(in.AttemptID) || !ValidUUID(in.CallID) || in.AttemptRev < 1 || in.Generation < 1 || in.PolicyRev < 1 {
		return nil, ErrInvalidField("batch", "external layer result identity is invalid")
	}
	switch in.Status {
	case "succeeded", "failed", "timeout":
	default:
		return nil, ErrInvalidField("status", "layer result status must be succeeded, failed or timeout")
	}
	var job SplitLayerJob
	jobFound := false
	if q := s.externalQueue(); q != nil {
		var jerr *Error
		job, jobFound, jerr = q.GetSplitExternalLayerJob(ctx, in.TenantID, in.BatchID, in.Step, in.Attempt)
		if jerr != nil {
			return nil, jerr
		}
	}
	result := &SplitLayerApplyResult{}
	txErr := s.Batches.RunSplitTx(ctx, Scope{TenantID: in.TenantID}, []string{splitBatchLockKey(in.TenantID, in.BatchID)}, func(txCtx context.Context, tx SplitTx) *Error {
		batch, err := tx.LockBatch(txCtx, in.TenantID, in.BatchID)
		if err != nil {
			return err
		}
		// Always use the server clock read under the batch lock; caller-supplied
		// timestamps must never extend the per-layer deadline.
		lockAt := s.nowTime().UTC()
		audit := SplitLayerAudit{
			At:          lockAt,
			Scope:       batch.Scope,
			BatchID:     batch.ID,
			Step:        in.Step,
			Attempt:     in.Attempt,
			AttemptID:   in.AttemptID,
			Generation:  in.Generation,
			CallID:      in.CallID,
			Actor:       batch.Actor,
			SourceKind:  batch.Source.Kind,
			SourceID:    batch.Source.ID,
			SourceRev:   batch.Source.Rev,
			InputDigest: in.InputDigest,
		}
		if jobFound {
			splitEnrichAuditFromJob(&audit, job)
		}
		splitApplyExternalResultMetaToAudit(&audit, in)
		drop := func(disposition, code string) *Error {
			result.Disposition = disposition
			result.Code = code
			audit.Event = SplitAuditLayerDropped
			audit.Disposition = disposition
			audit.Code = code
			s.recordAudit(txCtx, audit)
			return nil
		}
		idx := splitFindAttemptIndex(batch.Attempts, in.Step, in.Attempt)
		if idx < 0 {
			return drop(SplitLayerDispositionDroppedMismatch, "ATTEMPT_NOT_FOUND")
		}
		attempt := batch.Attempts[idx]
		splitEnrichAuditFromBatch(&audit, batch, attempt)
		audit.AttemptID = attempt.ID
		audit.AgentID = attempt.AgentID
		audit.ProfileID = attempt.ProfileID
		if splitExecutorOrDefault(attempt.Executor) != SplitExecutorExternal {
			return drop(SplitLayerDispositionDroppedMismatch, "LOCAL_ATTEMPT")
		}
		if attempt.ID != in.AttemptID || attempt.CallID != in.CallID {
			return drop(SplitLayerDispositionDroppedMismatch, "IDENTITY_MISMATCH")
		}
		if attempt.Generation != in.Generation || batch.Generation != in.Generation {
			return drop(SplitLayerDispositionDroppedMismatch, "GENERATION_MISMATCH")
		}
		if attempt.PolicyRev != in.PolicyRev {
			return drop(SplitLayerDispositionDroppedMismatch, "POLICY_REV_MISMATCH")
		}
		// Terminal, cancelled or superseded attempts are reported by their
		// effect before the revision check: a late response carries the old
		// revision and should still be audited as late/cancelled rather than as
		// a generic mismatch. It never mutates state either way.
		switch attempt.Status {
		case SplitAttemptStatusCancelled:
			return drop(SplitLayerDispositionDroppedCancelled, "ATTEMPT_CANCELLED")
		case SplitAttemptStatusSuperseded:
			return drop(SplitLayerDispositionDroppedSuperseded, "ATTEMPT_SUPERSEDED")
		case SplitAttemptStatusSucceeded, SplitAttemptStatusFailed:
			disposition := SplitLayerDispositionDroppedDuplicate
			code := "ATTEMPT_ALREADY_TERMINAL"
			if attempt.Status == SplitAttemptStatusFailed && attempt.ErrorCode == SplitAttemptErrorTimeout {
				disposition = SplitLayerDispositionDroppedLate
				code = "ATTEMPT_TIMED_OUT"
			}
			return drop(disposition, code)
		}
		if batch.Status != SplitBatchStatusGenerating {
			return drop(SplitLayerDispositionDroppedLate, "BATCH_STATE_"+strings.ToUpper(batch.Status))
		}
		if splitAttemptRev(attempt.Rev) != in.AttemptRev {
			return drop(SplitLayerDispositionDroppedMismatch, "REV_MISMATCH")
		}
		if attempt.Status == SplitAttemptStatusPending {
			return drop(SplitLayerDispositionDroppedMismatch, "ATTEMPT_NOT_RUNNING")
		}
		if attempt.Status != SplitAttemptStatusRunning {
			return drop(SplitLayerDispositionDroppedStale, "ATTEMPT_STATE_"+strings.ToUpper(attempt.Status))
		}
		timeoutResult := func(at time.Time) *Error {
			audit.At = at
			if terr := s.applyTimeoutTx(txCtx, tx, &batch, idx, at, audit); terr != nil {
				return terr
			}
			if in.Status == "timeout" {
				result.Disposition = SplitLayerDispositionFailed
			} else {
				result.Disposition = SplitLayerDispositionDroppedLate
			}
			result.Code = SplitAttemptErrorTimeout
			result.Attempt = batch.Attempts[idx]
			batchCopy := cloneSplitBatchRecord(batch)
			result.Batch = &batchCopy
			return nil
		}
		if attempt.Deadline.IsZero() || !lockAt.Before(attempt.Deadline) {
			return timeoutResult(lockAt)
		}
		var verifyErr *Error
		if in.VerifyWriteBack != nil {
			verifyErr = in.VerifyWriteBack(txCtx)
		}
		// Permission review can take time (or advance the scheduler clock in
		// tests). Re-read the clock after it and before committing anything so a
		// result that crossed the 120 second deadline cannot be adopted.
		at := s.nowTime().UTC()
		audit.At = at
		if attempt.Deadline.IsZero() || !at.Before(attempt.Deadline) {
			return timeoutResult(at)
		}
		if verifyErr != nil {
			if !splitExternalWriteBackRevocation(verifyErr) {
				code := "WRITE_BACK_DENIED"
				if verifyErr.Code != "" {
					code = verifyErr.Code
				}
				return drop(SplitLayerDispositionDroppedMismatch, code)
			}
			// Definitive permission revocation invalidates the attempt so a later
			// restoration of permission cannot revive the old provider result.
			failureIn := SplitLayerResultInput{
				TenantID:  in.TenantID,
				BatchID:   in.BatchID,
				Step:      in.Step,
				Attempt:   in.Attempt,
				AttemptID: in.AttemptID,
				Status:    "failed",
				ErrorCode: SplitAttemptErrorFailed,
				At:        at,
			}
			return s.applyAttemptFailureTx(txCtx, tx, &batch, idx, failureIn, at, audit, result, false, SplitAttemptErrorFailed, job, jobFound)
		}
		nextStatus := SplitAttemptStatusFailed
		code := SplitAttemptErrorFailed
		invalidOutput := false
		outputHash := ""
		switch in.Status {
		case "succeeded":
			nextStatus = SplitAttemptStatusSucceeded
			code = ""
			sum := sha256.Sum256(in.Output)
			outputHash = hex.EncodeToString(sum[:])
		case "timeout":
			code = SplitAttemptErrorTimeout
		case "failed":
			if in.InvalidOutput {
				invalidOutput = true
				code = SplitAttemptErrorInvalidOutput
			} else {
				code = SplitAttemptErrorFailed
			}
		}
		// Use the actual conditional-update moment for the deadline predicate
		// and row timestamps; never reuse a timestamp sampled before the lock or
		// before permission review.
		commitAt := s.nowTime().UTC()
		audit.At = commitAt
		if attempt.Deadline.IsZero() || !commitAt.Before(attempt.Deadline) {
			return timeoutResult(commitAt)
		}
		matched, cerr := tx.ConditionalUpdateAttempt(txCtx, ConditionalExternalAttemptUpdate{
			TenantID:    in.TenantID,
			BatchID:     in.BatchID,
			Step:        in.Step,
			Attempt:     in.Attempt,
			AttemptID:   in.AttemptID,
			CallID:      in.CallID,
			ExpectedRev: in.AttemptRev,
			Generation:  in.Generation,
			At:          commitAt,
			Status:      nextStatus,
			OutputHash:  outputHash,
			ErrorCode:   code,
			UpdatedBy:   batch.Actor,
			UpdatedAt:   commitAt,
		})
		if cerr != nil {
			return cerr
		}
		if !matched {
			return drop(SplitLayerDispositionDroppedMismatch, "CONDITIONAL_UPDATE_MISMATCH")
		}
		localIn := SplitLayerResultInput{
			TenantID:       in.TenantID,
			BatchID:        in.BatchID,
			Step:           in.Step,
			Attempt:        in.Attempt,
			AttemptID:      in.AttemptID,
			Status:         in.Status,
			Output:         in.Output,
			ErrorCode:      in.ErrorCode,
			Transient:      in.Retryable && SplitFailureIsTransient(in.ErrorCode),
			InvalidOutput:  in.InvalidOutput,
			RetryAfter:     in.RetryAfter,
			StatusClass:    in.StatusClass,
			ProviderStatus: in.ProviderStatus,
			DurationMS:     in.DurationMS,
			InputTokens:    in.InputTokens,
			OutputTokens:   in.OutputTokens,
			CostMicros:     in.CostMicros,
			UsageKnown:     in.UsageKnown,
			InputDigest:    in.InputDigest,
			ResultDigest:   in.ResultDigest,
			At:             commitAt,
		}
		if in.Status == "succeeded" {
			return s.applyAttemptSuccessTx(txCtx, tx, &batch, idx, localIn, commitAt, audit, result, job, jobFound)
		}
		return s.applyAttemptFailureTx(txCtx, tx, &batch, idx, localIn, commitAt, audit, result, invalidOutput, code, job, jobFound)
	})
	if txErr != nil {
		return nil, txErr
	}
	return result, nil
}

// splitExternalWriteBackRevocation distinguishes a definitive permission
// revocation from a transient revalidation failure. Only definitive
// revocations invalidate the running attempt; transient failures drop the
// current result but leave the attempt available while the condition clears.
func splitExternalWriteBackRevocation(err *Error) bool {
	if err == nil {
		return false
	}
	switch err.Code {
	case CodeDenied, CodeRoleForbidden, CodeUnauthenticated, CodeHumanRequired:
		return true
	}
	return err.Status == http.StatusUnauthorized || err.Status == http.StatusForbidden
}

func splitNextAgentStep(steps []SplitStep, current string) (string, *string) {
	for i, step := range steps {
		if step.Kind != current {
			continue
		}
		if i+1 >= len(steps) {
			return "", nil
		}
		next := steps[i+1]
		if next.AgentID == nil {
			return next.Kind, nil
		}
		id := *next.AgentID
		return next.Kind, &id
	}
	return "", nil
}

func (s *SplitScheduler) recordAudit(ctx context.Context, a SplitLayerAudit) {
	if s == nil || s.Audit == nil {
		return
	}
	if a.At.IsZero() {
		a.At = s.nowTime()
	}
	result := "success"
	switch {
	case a.Event == SplitAuditLayerDropped || strings.HasPrefix(a.Disposition, "dropped"):
		result = "denied"
	case a.Disposition == SplitLayerDispositionFailed:
		result = "failed"
	}
	actorType := "user"
	actorID := a.Actor
	if actorID == "" {
		actorType = "system"
	}
	meta := map[string]any{
		"operation":        "split_layer",
		"event":            a.Event,
		"scope_kind":       string(a.Scope.Kind),
		"scope_key":        a.Scope.ScopeKey(),
		"source_kind":      a.SourceKind,
		"source_id":        a.SourceID,
		"source_rev":       a.SourceRev,
		"batch_id":         a.BatchID,
		"step":             a.Step,
		"attempt":          a.Attempt,
		"attempt_id":       a.AttemptID,
		"agent_id":         a.AgentID,
		"profile_id":       a.ProfileID,
		"generation":       a.Generation,
		"call_id":          a.CallID,
		"model":            a.Model,
		"template_digest":  a.TemplateDigest,
		"policy_rev":       a.PolicyRev,
		"binding":          splitAuditBindingMetadata(a),
		"run_id":           a.RunID,
		"task_id":          a.TaskID,
		"disposition":      a.Disposition,
		"code":             a.Code,
		"next_step":        a.NextStep,
		"node_count":       a.NodeCount,
		"notify_user_id":   a.NotifyUser,
		"status_class":     a.StatusClass,
		"provider_status":  a.ProviderStatus,
		"duration_ms":      a.DurationMS,
		"input_tokens":     a.InputTokens,
		"output_tokens":    a.OutputTokens,
		"cost_micros":      a.CostMicros,
		"usage_known":      a.UsageKnown,
		"input_digest":     a.InputDigest,
		"result_digest":    a.ResultDigest,
		"confirm_event_id": a.ConfirmEventID,
		"retry_after_ms":   a.RetryAfterMS,
	}
	if !a.RetryAt.IsZero() {
		meta["retry_at"] = a.RetryAt.UTC().Format(time.RFC3339Nano)
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  a.At.UTC(),
		TenantID:    a.Scope.TenantID,
		WorkspaceID: a.Scope.WorkspaceID,
		ProjectID:   a.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      a.Event,
		ActorType:   actorType,
		ActorID:     actorID,
		TargetType:  "split_batch",
		TargetID:    a.BatchID,
		Result:      result,
		ReasonCode:  a.Code,
		RequestID:   TraceIDFromContext(ctx),
		Metadata:    meta,
	})
}

// compile-time assertion that the scheduler is a split generation port.
var _ SplitGenerationPort = (*SplitScheduler)(nil)
