package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/google/uuid"
)

// splitBatchResult carries the outcome of one split batch write.
type splitBatchResult struct {
	batch    *SplitBatch
	status   int
	replayed bool
}

func (s *SplitService) requireBatchStore() *Error {
	if s == nil || s.Batches == nil || s.guard == nil || s.resolver == nil {
		return ErrInternal()
	}
	return nil
}

func splitNodesFromRecords(records []SplitNodeRecord) []SplitNode {
	out := make([]SplitNode, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.SplitNode)
	}
	return out
}

func decodeSplitBatchPayload(raw []byte) (*SplitBatch, *Error) {
	var batch SplitBatch
	if err := json.Unmarshal(raw, &batch); err != nil {
		return nil, ErrInternal()
	}
	if batch.Nodes == nil {
		batch.Nodes = []SplitNode{}
	}
	if batch.Attempts == nil {
		batch.Attempts = []SplitAttemptSummary{}
	}
	if batch.Violations == nil {
		batch.Violations = []SplitViolation{}
	}
	if batch.Steps == nil {
		batch.Steps = []SplitStep{}
	}
	batch.Executor = splitExecutorOrDefault(batch.Executor)
	return &batch, nil
}

func (s *SplitService) auditSplitSuccess(ctx context.Context, ident Identity, perm Permission, batch SplitBatchRecord, extras map[string]any) {
	now := splitNow(s.Now)
	if s.authz != nil {
		meta := &ResourceMeta{
			ID:      batch.ID,
			Kind:    "split_batch",
			Subtype: "split_batch",
			Scope:   batch.Scope,
			State:   batch.Status,
			Rev:     batch.Rev,
		}
		s.authz.AuditSuccess(ctx, ident, perm, meta, extras)
		return
	}
	if s.Audit == nil {
		return
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  now,
		TenantID:    batch.Scope.TenantID,
		WorkspaceID: batch.Scope.WorkspaceID,
		ProjectID:   batch.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      string(perm),
		ActorType:   string(ident.ActorType),
		ActorID:     ident.ActorID(),
		TargetType:  "split_batch",
		TargetID:    batch.ID,
		Result:      "success",
		RequestID:   TraceIDFromContext(ctx),
		Metadata:    extras,
	})
}

// Split confirm audit outcomes distinguish a pre-transaction rejection from
// a transaction that actually rolled back and from a commit whose outcome is
// unknown after the database failed to acknowledge it.
const (
	splitConfirmAuditRejected      = "rejected"
	splitConfirmAuditRolledBack    = "rolled_back"
	splitConfirmAuditCommitUnknown = "commit_unknown"
)

func (s *SplitService) auditSplitFailure(ctx context.Context, ident Identity, perm Permission, scope Scope, batchID, operation string, aerr *Error) {
	s.auditSplitFailureOutcome(ctx, ident, perm, scope, batchID, operation, aerr, "")
}

func (s *SplitService) auditSplitConfirmRejected(ctx context.Context, ident Identity, perm Permission, scope Scope, batchID string, aerr *Error) {
	s.auditSplitFailureOutcome(ctx, ident, perm, scope, batchID, "confirm", aerr, splitConfirmAuditRejected)
}

func (s *SplitService) auditSplitFailureOutcome(ctx context.Context, ident Identity, perm Permission, scope Scope, batchID, operation string, aerr *Error, outcome string) {
	if aerr == nil {
		return
	}
	result := "denied"
	if operation == "confirm" {
		result = "failed"
	}
	extras := map[string]any{
		"operation": operation,
		"batch_id":  batchID,
		"code":      aerr.Code,
		"rollback":  outcome == splitConfirmAuditRolledBack,
	}
	if outcome != "" {
		extras["outcome"] = outcome
	}
	if ident.EffectiveUserID != "" {
		extras["effective_user_id"] = ident.EffectiveUserID
	}
	if s.authz != nil {
		var meta *ResourceMeta
		if batchID != "" {
			meta = splitBatchResourceMeta(scope, batchID, 0)
		}
		s.authz.audit(ctx, ident, perm, scope, meta, result, aerr.Code, extras)
		return
	}
	if s.Audit == nil {
		return
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  splitNow(s.Now),
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      string(perm),
		ActorType:   string(ident.ActorType),
		ActorID:     ident.ActorID(),
		TargetType:  "split_batch",
		TargetID:    batchID,
		Result:      result,
		ReasonCode:  aerr.Code,
		RequestID:   TraceIDFromContext(ctx),
		Metadata:    extras,
	})
}

func splitBatchAuditPermission(source *SplitResolvedSource, steps []SplitStep, nodes []SplitNode) Permission {
	return splitWriteAuditPermission(SplitWriteInput{
		Source: source,
		Steps:  steps,
		Nodes:  nodes,
	})
}

func splitBatchAuditNodes(records []SplitNodeRecord) []SplitNode {
	return splitNodesFromRecords(records)
}

// loadBatchSource loads a batch by tenant id and its source header, hiding
// missing and cross-tenant batches behind NOT_FOUND.
func (s *SplitService) loadBatchSource(ctx context.Context, ident Identity, batchID string) (SplitBatchRecord, SplitResolvedSource, *Error) {
	if s.requireBatchStore() != nil {
		return SplitBatchRecord{}, SplitResolvedSource{}, ErrInternal()
	}
	if !ValidUUID(batchID) {
		return SplitBatchRecord{}, SplitResolvedSource{}, ErrNotFound()
	}
	rec, err := s.Batches.GetBatch(ctx, ident.TenantID, batchID)
	if err != nil {
		return SplitBatchRecord{}, SplitResolvedSource{}, err
	}
	base, lerr := s.resolver.LoadBase(ctx, ident, rec.Source.Kind, rec.Source.ID)
	if lerr != nil {
		if lerr.Code == CodeNotFound {
			s.guard.AuditMissingSource(ctx, ident, rec.Source.Kind, rec.Source.ID)
		}
		return SplitBatchRecord{}, SplitResolvedSource{}, lerr
	}
	return rec, base, nil
}

func splitValidateIdempotencyKey(key string) *Error {
	key = strings.TrimSpace(key)
	if key == "" {
		return ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key is required for write requests")
	}
	if !validUUID(key) {
		return ErrInvalidField(HeaderIdempotencyKey, "Idempotency-Key must be a UUID")
	}
	return nil
}

// splitReceiptPrecheck returns a stored replay for an existing receipt or
// KEY_REUSED when the same key was used with a different request payload.
func (s *SplitService) splitReceiptPrecheck(ctx context.Context, scope Scope, actor, operation, key, requestHash string) (*SplitBatch, int, bool, *Error) {
	receipt, found, err := s.Batches.GetReceipt(ctx, scope, actor, operation, key)
	if err != nil {
		return nil, 0, false, err
	}
	if !found {
		return nil, 0, false, nil
	}
	if receipt.RequestHash != requestHash {
		return nil, 0, false, ErrKeyReused()
	}
	batch, derr := decodeSplitBatchPayload(receipt.Response)
	if derr != nil {
		return nil, 0, false, derr
	}
	return batch, receipt.StatusCode, true, nil
}

func (s *SplitService) splitReceiptInTx(ctx context.Context, tx SplitTx, scope Scope, actor, operation, key, requestHash string) (*SplitBatch, int, bool, *Error) {
	receipt, found, err := tx.FindReceipt(ctx, scope, actor, operation, key)
	if err != nil {
		return nil, 0, false, err
	}
	if !found {
		return nil, 0, false, nil
	}
	if receipt.RequestHash != requestHash {
		return nil, 0, false, ErrKeyReused()
	}
	batch, derr := decodeSplitBatchPayload(receipt.Response)
	if derr != nil {
		return nil, 0, false, derr
	}
	return batch, receipt.StatusCode, true, nil
}

// CreateBatch creates a manual review batch (201) or an agent generating batch
// (202) with an idempotency receipt.
func (s *SplitService) CreateBatch(ctx context.Context, ident Identity, key string, req SplitBatchCreateRequest) (*SplitBatch, int, bool, *Error) {
	if err := s.requireBatchStore(); err != nil {
		return nil, 0, false, err
	}
	if err := splitValidateIdempotencyKey(key); err != nil {
		return nil, 0, false, err
	}
	if err := req.Validate(); err != nil {
		return nil, 0, false, err
	}
	base, err := s.resolver.LoadBase(ctx, ident, req.Source.Kind, req.Source.ID)
	if err != nil {
		if err.Code == CodeNotFound {
			s.guard.AuditMissingSource(ctx, ident, req.Source.Kind, req.Source.ID)
		}
		return nil, 0, false, err
	}
	if err := s.guard.AuthorizeSourceRead(ctx, ident, &base, base.Scope); err != nil {
		return nil, 0, false, err
	}
	key = strings.TrimSpace(key)
	operation := SplitReceiptOperationCreate
	executor := splitExecutorOrDefault(req.Executor)
	externalCfg, cfgErr := s.splitExternalConfig(ctx, base.Scope)
	if cfgErr != nil {
		return nil, 0, false, cfgErr
	}
	if executor == SplitExecutorExternal && !externalCfg.Enabled {
		return nil, 0, false, splitErrLLMUnavailable("executor")
	}
	if executor == SplitExecutorLocal && externalCfg.Enabled {
		for i, step := range req.Steps {
			if step.AgentID != nil {
				conflict := newError(http.StatusConflict, "REV_CONFLICT", "refresh split options; external executor requires profile_id and agent_id bindings", "steps["+itoa(i)+"].profile_id")
				return nil, 0, false, conflict
			}
		}
	}
	var requestHash string
	var src SplitResolvedSource
	resolvedSteps := cloneSplitSteps(req.Steps)
	if executor == SplitExecutorExternal {
		if req.Generation != externalCfg.Generation {
			conflict := newError(http.StatusConflict, "REV_CONFLICT", "external configuration generation changed; refresh split options", "generation")
			return nil, 0, false, conflict
		}
		var rerr *Error
		resolvedSrc, rerr := s.resolver.Resolve(ctx, ident, req.Source.Kind, req.Source.ID)
		if rerr != nil {
			return nil, 0, false, rerr
		}
		src = *resolvedSrc
		var serr *Error
		resolvedSteps, serr = s.splitResolveCreateSteps(ctx, ident, &src, externalCfg, req.Steps)
		if serr != nil {
			return nil, 0, false, serr
		}
		requestHash = splitReceiptRequestHash(map[string]any{
			"operation":        operation,
			"source":           req.Source,
			"snapshot_hash":    req.SnapshotHash,
			"steps":            resolvedSteps,
			"include_children": req.IncludeChildren,
			"existing_primary": req.ExistingPrimary,
			"executor":         executor,
			"generation":       externalCfg.Generation,
			"policy_rev":       externalCfg.PolicyRev,
		})
	} else {
		requestHash = splitReceiptRequestHash(map[string]any{
			"operation":        operation,
			"source":           req.Source,
			"snapshot_hash":    req.SnapshotHash,
			"steps":            req.Steps,
			"include_children": req.IncludeChildren,
			"existing_primary": req.ExistingPrimary,
		})
	}
	if replay, status, found, rerr := s.splitReceiptPrecheck(ctx, base.Scope, ident.UserID, operation, key, requestHash); rerr != nil {
		return nil, 0, false, rerr
	} else if found {
		return replay, status, true, nil
	}

	if executor == SplitExecutorLocal || src.ID == "" {
		resolvedSrc, rerr := s.resolver.Resolve(ctx, ident, req.Source.Kind, req.Source.ID)
		if rerr != nil {
			return nil, 0, false, rerr
		}
		src = *resolvedSrc
	}
	if err := s.guard.AuthorizeWrite(ctx, ident, SplitWriteInput{
		Source:               &src,
		Steps:                resolvedSteps,
		RequestedScope:       src.Scope,
		ExpectedSourceRev:    req.Source.Rev,
		ExpectedSnapshotHash: req.SnapshotHash,
		ExistingPrimaryID:    req.ExistingPrimary,
		IssueSupported:       s.issueSupported(),
		Operation:            "create",
	}); err != nil {
		return nil, 0, false, err
	}
	if req.ExistingPrimary == nil && src.Kind == SplitSourceStory && src.ExistingPrimaryID != "" && splitStepsContainKind(resolvedSteps, SplitKindIssue) {
		conflict := newError(http.StatusConflict, "ALREADY_LINKED", "story already has a primary issue; append sub-issues instead", "steps")
		return nil, 0, false, conflict
	}
	// Agent generation only starts when the first selected layer is agent
	// driven. A manual first layer prefills and pauses at that layer; later
	// agent layers are started explicitly through /generate.
	agentStep := -1
	if len(resolvedSteps) > 0 && resolvedSteps[0].AgentID != nil {
		agentStep = 0
	}
	if agentStep >= 0 && s.Generator == nil {
		return nil, 0, false, splitErrPortUnavailable("steps")
	}
	status := SplitBatchStatusReview
	httpStatus := http.StatusCreated
	if agentStep >= 0 {
		status = SplitBatchStatusGenerating
		httpStatus = http.StatusAccepted
	}
	now := splitNow(s.Now)
	batchID := uuid.NewString()
	attempts := []SplitAttemptRecord{}
	var initialAttemptID string
	if agentStep >= 0 {
		step := resolvedSteps[agentStep]
		initialAttemptID = uuid.NewString()
		attempt := SplitAttemptRecord{
			ID:       initialAttemptID,
			Step:     step.Kind,
			Attempt:  1,
			AgentID:  *step.AgentID,
			Status:   SplitAttemptStatusPending,
			Deadline: now.Add(SplitLayerTimeout),
		}
		if executor == SplitExecutorExternal {
			if step.ProfileID == nil || step.Generation < 1 || step.Model == "" || step.TemplateDigest == "" || step.PolicyRev < 1 {
				return nil, 0, false, ErrInternal()
			}
			attempt.Executor = SplitExecutorExternal
			attempt.ProfileID = *step.ProfileID
			attempt.Generation = step.Generation
			attempt.Model = step.Model
			attempt.TemplateDigest = step.TemplateDigest
			attempt.PolicyRev = step.PolicyRev
			attempt.CallID = uuid.NewString()
			attempt.InputHash = splitExternalAttemptInputHash(batchID, step.Kind, 1, "", req.SnapshotHash, attempt)
		} else {
			attempt.InputHash = splitReceiptRequestHash(map[string]any{
				"batch_id":      batchID,
				"step":          step.Kind,
				"attempt":       1,
				"tree_hash":     "",
				"snapshot_hash": req.SnapshotHash,
			})
		}
		attempts = append(attempts, attempt)
	}
	generation := int64(0)
	if executor == SplitExecutorExternal {
		generation = externalCfg.Generation
	}
	rec := SplitBatchRecord{
		ID:              batchID,
		Scope:           src.Scope,
		Rev:             1,
		CreatedBy:       ident.UserID,
		UpdatedBy:       ident.UserID,
		CreatedAt:       now,
		UpdatedAt:       now,
		Actor:           ident.UserID,
		Executor:        executor,
		Generation:      generation,
		Source:          SplitSource{Kind: src.Kind, ID: src.ID, Rev: src.Rev},
		BaselineID:      src.BaselineID,
		TemplateRev:     maxInt64(src.TemplateRev, 1),
		SnapshotHash:    req.SnapshotHash,
		Steps:           resolvedSteps,
		Status:          status,
		TreeHash:        "",
		IncludeChildren: req.IncludeChildren,
		Nodes:           []SplitNodeRecord{},
		Attempts:        attempts,
		Violations:      []SplitViolation{},
	}
	perm := splitBatchAuditPermission(&src, resolvedSteps, nil)
	var result *SplitBatch
	var replayStatus int
	replayed := false
	txErr := s.Batches.RunSplitTx(ctx, rec.Scope, []string{splitReceiptLockKey(rec.Scope, ident.UserID, operation, key)}, func(txCtx context.Context, tx SplitTx) *Error {
		if replay, storedStatus, found, err := s.splitReceiptInTx(txCtx, tx, rec.Scope, ident.UserID, operation, key, requestHash); err != nil {
			return err
		} else if found {
			result = replay
			replayStatus = storedStatus
			replayed = true
			return nil
		}
		if agentStep >= 0 {
			step := resolvedSteps[agentStep]
			sourceInput, trustedFields := splitSourceCandidateInput(src)
			start, err := s.Generator.StartSplitGeneration(txCtx, SplitGenerationRequest{
				Identity:     ident,
				BatchID:      rec.ID,
				Scope:        rec.Scope,
				Step:         step.Kind,
				Attempt:      1,
				AttemptID:    initialAttemptID,
				AgentID:      *step.AgentID,
				TreeHash:     rec.TreeHash,
				SnapshotHash: rec.SnapshotHash,
				Tx:           tx,
				Batch:        rec,
				Source:       sourceInput,
				Trusted:      trustedFields,
			})
			if err != nil {
				return err
			}
			if rec.Executor == SplitExecutorExternal {
				if start.TaskID != "" || start.RunID != "" {
					return ErrInternal()
				}
			} else if start.TaskID != "" {
				rec.Attempts[0].TaskID = start.TaskID
				rec.Attempts[0].RunID = start.RunID
				rec.Attempts[0].Status = SplitAttemptStatusRunning
			}
		}
		if err := tx.CreateBatch(txCtx, rec); err != nil {
			return err
		}
		if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultCreateAfterBatch, BatchID: rec.ID}); err != nil {
			return err
		}
		response := splitMarshalJSON(rec.Contract())
		if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
			Scope:       rec.Scope,
			Actor:       ident.UserID,
			Operation:   operation,
			Key:         key,
			RequestHash: requestHash,
			BatchID:     rec.ID,
			StatusCode:  httpStatus,
			Response:    response,
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		s.auditSplitSuccess(txCtx, ident, perm, rec, map[string]any{
			"operation":   "create",
			"batch_id":    rec.ID,
			"status":      rec.Status,
			"source_kind": rec.Source.Kind,
			"source_id":   rec.Source.ID,
			"step_count":  len(rec.Steps),
		})
		contract := rec.Contract()
		result = &contract
		return nil
	})
	if txErr != nil {
		s.auditSplitFailure(ctx, ident, perm, rec.Scope, rec.ID, "create", txErr)
		return nil, 0, false, txErr
	}
	if replayed && replayStatus != 0 {
		httpStatus = replayStatus
	}
	return result, httpStatus, replayed, nil
}

func maxInt64(v, min int64) int64 {
	if v < min {
		return min
	}
	return v
}

func splitStepsContainKind(steps []SplitStep, kind string) bool {
	for _, step := range steps {
		if step.Kind == kind {
			return true
		}
	}
	return false
}

func (s *SplitService) tripSplitFault(ctx context.Context, point SplitFaultPoint) *Error {
	if s.Faults == nil {
		return nil
	}
	return s.Faults.TripSplitFault(ctx, point)
}

// GetBatch returns one batch after source read authorization.
func (s *SplitService) GetBatch(ctx context.Context, ident Identity, batchID string) (*SplitBatch, *Error) {
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return nil, err
	}
	if err := s.guard.AuthorizeSourceRead(ctx, ident, &base, rec.Scope); err != nil {
		return nil, err
	}
	contract := rec.Contract()
	return &contract, nil
}

// ReplaceTree replaces the editable batch tree during review/failed and
// recomputes tree hash, violations and attempt supersession.
func (s *SplitService) ReplaceTree(ctx context.Context, ident Identity, batchID, key string, expectedRev int64, req SplitTreeUpdateRequest) (*SplitBatch, bool, *Error) {
	if err := s.requireBatchStore(); err != nil {
		return nil, false, err
	}
	if err := splitValidateIdempotencyKey(key); err != nil {
		return nil, false, err
	}
	if len(req.Nodes) > SplitMaxNodes {
		return nil, false, splitErrInvalidTree("tree exceeds the 100 node limit", "nodes")
	}
	if payload := splitMarshalJSON(req.Nodes); len(payload) > SplitMaxPayloadBytes {
		return nil, false, ErrInvalidField("nodes", "tree payload exceeds 1 MiB")
	}
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return nil, false, err
	}
	if err := s.guard.AuthorizeDraftMutation(ctx, ident, &base, batchID, "user", rec.Actor); err != nil {
		return nil, false, err
	}
	key = strings.TrimSpace(key)
	operation := SplitReceiptOperationTreePrefix + batchID
	mergedSteps, merr := s.splitMergeTreeSteps(rec, req.Steps)
	if merr != nil {
		return nil, false, merr
	}
	requestHash := splitReceiptRequestHash(map[string]any{
		"operation":        operation,
		"expected_rev":     expectedRev,
		"nodes":            orderSplitNodes(req.Nodes),
		"steps":            mergedSteps,
		"include_children": req.IncludeChildren,
	})
	if replay, _, found, rerr := s.splitReceiptPrecheck(ctx, rec.Scope, ident.UserID, operation, key, requestHash); rerr != nil {
		return nil, false, rerr
	} else if found {
		return replay, true, nil
	}
	if rec.Status == SplitBatchStatusCommitted {
		return nil, false, ErrRevConflict("committed batch is frozen")
	}
	if expectedRev != rec.Rev {
		return nil, false, ErrRevConflict("")
	}
	appendMode := splitBatchAppendMode(rec.Steps)
	if splitBatchAppendMode(mergedSteps) != appendMode {
		return nil, false, ErrInvalidField("steps", "steps must keep the batch append mode")
	}
	var requestedExisting *string
	if appendMode {
		if rec.Source.Kind != SplitSourceStory {
			return nil, false, ErrInvalidField("steps", "sub_issue steps are only allowed for story sources")
		}
		id := rec.Source.ID
		requestedExisting = &id
	}
	if !appendMode {
		if err := validateSplitStepsForSource(rec.Source.Kind, mergedSteps, req.IncludeChildren, nil); err != nil {
			return nil, false, err
		}
	}
	fresh, rerr := s.resolver.RevalidateForWrite(ctx, ident, rec.Source.Kind, rec.Source.ID, rec.BaselineID, rec.SnapshotHash)
	if rerr != nil {
		return nil, false, rerr
	}
	var existingPrimary *string
	if appendMode {
		if fresh.ExistingPrimaryID == "" {
			return nil, false, newError(http.StatusConflict, "ALREADY_LINKED", "story has no primary issue to append sub-issues to", "steps")
		}
		id := fresh.ExistingPrimaryID
		existingPrimary = &id
		requestedExisting = &id
	}
	if err := validateSplitStepsForSource(rec.Source.Kind, mergedSteps, req.IncludeChildren, requestedExisting); err != nil {
		return nil, false, err
	}
	if err := ValidateSplitTreeStructure(rec.Source.Kind, existingPrimary, req.Nodes); err != nil {
		return nil, false, err
	}
	perm := splitBatchAuditPermission(fresh, mergedSteps, req.Nodes)
	if err := s.guard.AuthorizeWrite(ctx, ident, SplitWriteInput{
		Source:               fresh,
		Steps:                mergedSteps,
		Nodes:                req.Nodes,
		RequestedScope:       rec.Scope,
		ExpectedSnapshotHash: rec.SnapshotHash,
		ExistingPrimaryID:    existingPrimary,
		IssueSupported:       s.issueSupported(),
		Operation:            "update_tree",
	}); err != nil {
		return nil, false, err
	}
	var result *SplitBatch
	replayed := false
	txErr := s.Batches.RunSplitTx(ctx, rec.Scope, []string{
		splitReceiptLockKey(rec.Scope, ident.UserID, operation, key),
		splitBatchLockKey(ident.TenantID, batchID),
	}, func(txCtx context.Context, tx SplitTx) *Error {
		if replay, _, found, err := s.splitReceiptInTx(txCtx, tx, rec.Scope, ident.UserID, operation, key, requestHash); err != nil {
			return err
		} else if found {
			result = replay
			replayed = true
			return nil
		}
		batch, err := tx.LockBatch(txCtx, ident.TenantID, batchID)
		if err != nil {
			return err
		}
		if batch.Status == SplitBatchStatusCommitted {
			return ErrRevConflict("committed batch is frozen")
		}
		if batch.Status != SplitBatchStatusReview && batch.Status != SplitBatchStatusFailed {
			return newError(http.StatusConflict, "REV_CONFLICT", "batch is not editable in status "+batch.Status, "status")
		}
		if batch.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if s.SourceLocker != nil {
			if err := s.SourceLocker.LockSplitSource(txCtx, ident.TenantID, batch.Source.Kind, batch.Source.ID, batch.BaselineID); err != nil {
				return err
			}
		}
		txFresh, err := s.resolver.RevalidateForWrite(txCtx, ident, batch.Source.Kind, batch.Source.ID, batch.BaselineID, batch.SnapshotHash)
		if err != nil {
			return err
		}
		txMergedSteps, txMergeErr := s.splitMergeTreeSteps(batch, req.Steps)
		if txMergeErr != nil {
			return txMergeErr
		}
		txAppend := splitBatchAppendMode(txMergedSteps)
		var txExistingPrimary *string
		if txAppend {
			if txFresh.ExistingPrimaryID == "" {
				return newError(http.StatusConflict, "ALREADY_LINKED", "story has no primary issue to append sub-issues to", "steps")
			}
			id := txFresh.ExistingPrimaryID
			txExistingPrimary = &id
		}
		if err := ValidateSplitTreeStructure(batch.Source.Kind, txExistingPrimary, req.Nodes); err != nil {
			return err
		}
		if err := s.guard.AuthorizeWrite(txCtx, ident, SplitWriteInput{
			Source:               txFresh,
			Steps:                txMergedSteps,
			Nodes:                req.Nodes,
			RequestedScope:       batch.Scope,
			ExpectedSnapshotHash: batch.SnapshotHash,
			ExistingPrimaryID:    txExistingPrimary,
			IssueSupported:       s.issueSupported(),
			Operation:            "update_tree",
		}); err != nil {
			return err
		}
		nodes := orderSplitNodes(req.Nodes)
		updated := cloneSplitBatchRecord(batch)
		updated.Nodes = splitApplyTreeEdit(batch.Nodes, nodes)
		updated.Steps = cloneSplitSteps(txMergedSteps)
		updated.IncludeChildren = req.IncludeChildren
		updated.TreeHash = ComputeSplitTreeHash(nodes)
		updated.Violations = ComputeSplitTreeViolations(batch.Source.Kind, txExistingPrimary, txMergedSteps, nodes)
		if updated.Violations == nil {
			updated.Violations = []SplitViolation{}
		}
		for i := range updated.Attempts {
			if updated.Attempts[i].Status == SplitAttemptStatusPending || updated.Attempts[i].Status == SplitAttemptStatusRunning {
				updated.Attempts[i].Status = SplitAttemptStatusSuperseded
			}
		}
		updated.Status = SplitBatchStatusReview
		now := splitNow(s.Now)
		updated.Rev = batch.Rev + 1
		updated.UpdatedBy = ident.UserID
		updated.UpdatedAt = now
		if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultTreeAfterUpdate, BatchID: batchID}); err != nil {
			return err
		}
		if err := tx.UpdateBatch(txCtx, updated); err != nil {
			return err
		}
		if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
			Scope:       updated.Scope,
			Actor:       ident.UserID,
			Operation:   operation,
			Key:         key,
			RequestHash: requestHash,
			BatchID:     updated.ID,
			StatusCode:  http.StatusOK,
			Response:    splitMarshalJSON(updated.Contract()),
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		s.auditSplitSuccess(txCtx, ident, perm, updated, map[string]any{
			"operation":  "update_tree",
			"batch_id":   updated.ID,
			"tree_hash":  updated.TreeHash,
			"node_count": len(updated.Nodes),
			"step_count": len(updated.Steps),
			"violations": len(updated.Violations),
		})
		contract := updated.Contract()
		result = &contract
		return nil
	})
	if txErr != nil {
		s.auditSplitFailure(ctx, ident, perm, rec.Scope, batchID, "update_tree", txErr)
		return nil, false, txErr
	}
	return result, replayed, nil
}

// splitApplyTreeEdit merges edited nodes with previous node audit metadata.
func splitApplyTreeEdit(existing []SplitNodeRecord, ordered []SplitNode) []SplitNodeRecord {
	byID := make(map[string]SplitNodeRecord, len(existing))
	for _, rec := range existing {
		byID[rec.LocalID] = rec
	}
	out := make([]SplitNodeRecord, 0, len(ordered))
	for _, node := range ordered {
		prev, ok := byID[node.LocalID]
		if !ok {
			out = append(out, SplitNodeRecord{
				SplitNode:      cloneSplitNode(node),
				Origin:         SplitNodeOriginManual,
				OriginalFields: cloneSplitFields(node.Fields),
				Diff:           map[string]any{},
			})
			continue
		}
		record := SplitNodeRecord{
			SplitNode: cloneSplitNode(node),
			Origin:    prev.Origin,
		}
		if record.Origin == "" {
			record.Origin = SplitNodeOriginManual
		}
		record.AttemptID = prev.AttemptID
		record.OriginalFields = cloneSplitFields(prev.OriginalFields)
		if record.OriginalFields.Title == "" && len(record.OriginalFields.Criteria) == 0 && record.OriginalFields.Description == "" && record.OriginalFields.Priority == "" {
			record.OriginalFields = cloneSplitFields(prev.Fields)
		}
		originalReason := splitOriginalNodeReason(prev)
		diff := splitFieldsDiff(record.OriginalFields, node.Fields)
		if originalReason != node.Reason {
			diff["reason"] = map[string]any{"from": originalReason, "to": node.Reason}
		}
		// Edited is a historical marker: once a reviewer touches a node it
		// stays true even if the final preview reverts to the original
		// candidate. Diff is always the net delta between the original
		// candidate and the final preview, so reverting clears it.
		record.Edited = prev.Edited || len(diff) > 0
		if len(diff) > 0 {
			record.Diff = diff
		} else {
			record.Diff = map[string]any{}
		}
		out = append(out, record)
	}
	return out
}

// splitOriginalNodeReason recovers the original candidate reason from prior
// audit metadata. The node's reason column holds the current value; when a
// reason edit is recorded in Diff its "from" value is the original candidate
// reason. When the current reason equals the original, no reason diff exists
// and the current value is the original.
func splitOriginalNodeReason(prev SplitNodeRecord) string {
	if prev.Diff != nil {
		if raw, ok := prev.Diff["reason"]; ok {
			switch pair := raw.(type) {
			case map[string]any:
				if from, ok := pair["from"].(string); ok {
					return from
				}
			case map[string]string:
				if from, ok := pair["from"]; ok {
					return from
				}
			}
		}
	}
	return prev.Reason
}

// GenerateBatch records a new agent attempt and transitions the batch to
// generating through the generation port.
func (s *SplitService) GenerateBatch(ctx context.Context, ident Identity, batchID, key string, expectedRev int64, req SplitGenerateRequest) (*SplitBatch, bool, *Error) {
	if err := s.requireBatchStore(); err != nil {
		return nil, false, err
	}
	if err := splitValidateIdempotencyKey(key); err != nil {
		return nil, false, err
	}
	if !validSplitKind(req.Step) {
		return nil, false, ErrInvalidField("step", "step must be epic, story, issue or sub_issue")
	}
	if req.RetryOf != nil && *req.RetryOf < 1 {
		return nil, false, ErrInvalidField("retry_of", "retry_of must be at least 1")
	}
	if req.Binding != nil {
		if err := req.Binding.Validate(); err != nil {
			return nil, false, err
		}
	}
	requestBinding := normalizeSplitGenerateBinding(req.Binding)
	if s.Generator == nil {
		return nil, false, splitErrPortUnavailable(req.Step)
	}
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return nil, false, err
	}
	if err := s.guard.AuthorizeDraftMutation(ctx, ident, &base, batchID, "user", rec.Actor); err != nil {
		return nil, false, err
	}
	executor := splitExecutorOrDefault(rec.Executor)
	external := executor == SplitExecutorExternal
	if !external && requestBinding != nil {
		return nil, false, newError(http.StatusConflict, "REV_CONFLICT", "local batch cannot use an external binding", "binding")
	}
	var externalCfg SplitExternalConfig
	var resolvedBinding *SplitExternalBindingResolution
	if external {
		cfg, cfgErr := s.splitExternalConfig(ctx, rec.Scope)
		if cfgErr != nil {
			return nil, false, cfgErr
		}
		if !cfg.Enabled {
			return nil, false, splitErrLLMUnavailable("binding")
		}
		externalCfg = cfg
		step, ok := splitFindStep(rec.Steps, req.Step)
		if !ok {
			return nil, false, ErrInvalidField("step", "step is not an agent layer of this batch")
		}
		if requestBinding != nil {
			if requestBinding.Generation != cfg.Generation {
				conflict := newError(http.StatusConflict, "REV_CONFLICT", "external configuration generation changed; refresh split options", "binding.generation")
				return nil, false, conflict
			}
			if s.ExternalBindings == nil {
				return nil, false, splitErrLLMUnavailable("binding")
			}
			rreq := SplitExternalBindingRequest{
				Step:       req.Step,
				ProfileID:  requestBinding.ProfileID,
				AgentID:    requestBinding.AgentID,
				Generation: cfg.Generation,
			}
			res, rerr := s.ExternalBindings.ResolveSplitBinding(ctx, ident, &base, rreq)
			if rerr != nil {
				return nil, false, rerr
			}
			if verr := validateSplitExternalResolution(rreq, res); verr != nil {
				return nil, false, verr
			}
			resolvedBinding = &res
		} else {
			if step.ProfileID == nil || step.AgentID == nil {
				return nil, false, ErrInvalidField("step", "step is not an agent layer of this batch")
			}
			if step.Generation != cfg.Generation {
				conflict := newError(http.StatusConflict, "REV_CONFLICT", "external configuration generation changed; provide a binding for the current generation", "binding.generation")
				return nil, false, conflict
			}
			if aware, ok := s.ExternalBindings.(interface{ UsesWorkspaceModelPolicy() bool }); ok && aware.UsesWorkspaceModelPolicy() {
				// Enterprise projection mode: re-resolve the persisted binding
				// against the current workspace choices and tenant profiles.
				// A removed or disabled choice never falls back to another
				// profile, and a changed workspace policy revision requires an
				// explicit re-selection instead of silently reusing the old
				// snapshot for a new generation.
				if s.ExternalBindings == nil {
					return nil, false, splitErrLLMUnavailable("binding")
				}
				rreq := SplitExternalBindingRequest{
					Step:       req.Step,
					ProfileID:  *step.ProfileID,
					AgentID:    *step.AgentID,
					Generation: cfg.Generation,
				}
				fresh, ferr := s.ExternalBindings.ResolveSplitBinding(ctx, ident, &base, rreq)
				if ferr != nil {
					return nil, false, ferr
				}
				if fresh.ProfileID != *step.ProfileID || fresh.AgentID != *step.AgentID ||
					fresh.Generation != step.Generation || fresh.Model != step.Model ||
					fresh.TemplateDigest != step.TemplateDigest || fresh.PolicyRev != step.PolicyRev {
					return nil, false, newError(http.StatusConflict, "REV_CONFLICT", "external binding policy changed; refresh split options", "binding.policy_rev")
				}
			}
			res := SplitExternalBindingResolution{
				ProfileID:      *step.ProfileID,
				AgentID:        *step.AgentID,
				Generation:     step.Generation,
				Model:          step.Model,
				TemplateDigest: step.TemplateDigest,
				PolicyRev:      step.PolicyRev,
			}
			rreq := SplitExternalBindingRequest{Step: req.Step, ProfileID: res.ProfileID, AgentID: res.AgentID, Generation: res.Generation}
			if verr := validateSplitExternalResolution(rreq, res); verr != nil {
				return nil, false, verr
			}
			resolvedBinding = &res
		}
	}
	key = strings.TrimSpace(key)
	operation := SplitReceiptOperationGeneratePrefix + batchID
	var requestHash string
	if external {
		requestHash = splitReceiptRequestHash(map[string]any{
			"operation":         operation,
			"expected_rev":      expectedRev,
			"step":              req.Step,
			"retry_of":          req.RetryOf,
			"request_binding":   splitGenerateBindingFingerprint(requestBinding),
			"executor":          executor,
			"generation":        resolvedBinding.Generation,
			"profile_id":        resolvedBinding.ProfileID,
			"agent_id":          resolvedBinding.AgentID,
			"model":             resolvedBinding.Model,
			"template_digest":   resolvedBinding.TemplateDigest,
			"policy_rev":        resolvedBinding.PolicyRev,
			"config_generation": externalCfg.Generation,
			"config_policy_rev": externalCfg.PolicyRev,
		})
	} else {
		requestHash = splitReceiptRequestHash(map[string]any{
			"operation":    operation,
			"expected_rev": expectedRev,
			"step":         req.Step,
			"retry_of":     req.RetryOf,
		})
	}
	if replay, _, found, rerr := s.splitReceiptPrecheck(ctx, rec.Scope, ident.UserID, operation, key, requestHash); rerr != nil {
		return nil, false, rerr
	} else if found {
		return replay, true, nil
	}
	if rec.Status == SplitBatchStatusCommitted {
		return nil, false, ErrRevConflict("committed batch is frozen")
	}
	if !splitBatchDraftEditable(rec.Status) {
		return nil, false, newError(http.StatusConflict, "REV_CONFLICT", "batch is not editable in status "+rec.Status, "status")
	}
	if expectedRev != rec.Rev {
		return nil, false, ErrRevConflict("")
	}
	step, ok := splitFindStep(rec.Steps, req.Step)
	if !ok || (!external && step.AgentID == nil) {
		return nil, false, ErrInvalidField("step", "step is not an agent layer of this batch")
	}
	maxAttempt := 0
	var previous *SplitAttemptRecord
	for i := range rec.Attempts {
		if rec.Attempts[i].Step != req.Step {
			continue
		}
		if rec.Attempts[i].Attempt > maxAttempt {
			maxAttempt = rec.Attempts[i].Attempt
			previous = &rec.Attempts[i]
		}
	}
	if req.RetryOf != nil {
		if previous == nil || previous.Attempt != *req.RetryOf || previous.Status != SplitAttemptStatusFailed {
			return nil, false, ErrInvalidField("retry_of", "retry_of must reference the latest failed attempt of this step")
		}
	} else if previous != nil && (previous.Status == SplitAttemptStatusPending || previous.Status == SplitAttemptStatusRunning || previous.Status == SplitAttemptStatusSucceeded) {
		return nil, false, newError(http.StatusConflict, "REV_CONFLICT", "step already has an active or completed attempt", "step")
	}
	perm := splitBatchAuditPermission(&base, rec.Steps, nil)
	var result *SplitBatch
	replayed := false
	txErr := s.Batches.RunSplitTx(ctx, rec.Scope, []string{
		splitReceiptLockKey(rec.Scope, ident.UserID, operation, key),
		splitBatchLockKey(ident.TenantID, batchID),
	}, func(txCtx context.Context, tx SplitTx) *Error {
		if replay, _, found, err := s.splitReceiptInTx(txCtx, tx, rec.Scope, ident.UserID, operation, key, requestHash); err != nil {
			return err
		} else if found {
			result = replay
			replayed = true
			return nil
		}
		batch, err := tx.LockBatch(txCtx, ident.TenantID, batchID)
		if err != nil {
			return err
		}
		if batch.Status == SplitBatchStatusCommitted {
			return ErrRevConflict("committed batch is frozen")
		}
		if !splitBatchDraftEditable(batch.Status) {
			return newError(http.StatusConflict, "REV_CONFLICT", "batch is not editable in status "+batch.Status, "status")
		}
		if batch.Rev != expectedRev {
			return ErrRevConflict("")
		}
		txExternal := splitExecutorOrDefault(batch.Executor) == SplitExecutorExternal
		if txExternal != external {
			return ErrRevConflict("batch executor changed")
		}
		stepIdx, step, ok := splitFindStepIndex(batch.Steps, req.Step)
		if !ok || (!txExternal && step.AgentID == nil) {
			return ErrInvalidField("step", "step is not an agent layer of this batch")
		}
		bindingChanged := false
		if txExternal {
			if resolvedBinding == nil {
				return ErrInternal()
			}
			newStep := splitApplyStepResolution(step, *resolvedBinding)
			bindingChanged = !splitStepSnapshotMatches(step, newStep)
			if bindingChanged && splitHasReviewedDownstreamNodes(batch, stepIdx) {
				return newError(http.StatusConflict, "REV_CONFLICT", "reviewed downstream nodes must be discarded before changing the binding", "binding")
			}
			if resolvedBinding.Generation < batch.Generation {
				return newError(http.StatusConflict, "REV_CONFLICT", "binding generation cannot move backwards", "binding.generation")
			}
			step = newStep
		}
		nextAttempt := 1
		var latest *SplitAttemptRecord
		for i := range batch.Attempts {
			if batch.Attempts[i].Step != req.Step {
				continue
			}
			if batch.Attempts[i].Attempt >= nextAttempt {
				nextAttempt = batch.Attempts[i].Attempt + 1
				latest = &batch.Attempts[i]
			}
			if batch.Attempts[i].Status == SplitAttemptStatusPending || batch.Attempts[i].Status == SplitAttemptStatusRunning {
				return newError(http.StatusConflict, "REV_CONFLICT", "step already has an active attempt", "step")
			}
		}
		if bindingChanged && latest != nil && latest.Status != SplitAttemptStatusFailed {
			return newError(http.StatusConflict, "REV_CONFLICT", "binding can only change for an unexecuted or failed layer", "binding")
		}
		if req.RetryOf != nil && (latest == nil || latest.Attempt != *req.RetryOf || latest.Status != SplitAttemptStatusFailed) {
			return ErrInvalidField("retry_of", "retry_of must reference the latest failed attempt of this step")
		}
		now := splitNow(s.Now)
		attempt := SplitAttemptRecord{
			ID:       uuid.NewString(),
			Step:     req.Step,
			Attempt:  nextAttempt,
			AgentID:  *step.AgentID,
			Status:   SplitAttemptStatusPending,
			Deadline: now.Add(SplitLayerTimeout),
		}
		if txExternal {
			if step.ProfileID == nil || step.Generation < 1 || step.Model == "" || step.TemplateDigest == "" || step.PolicyRev < 1 {
				return ErrInternal()
			}
			attempt.Executor = SplitExecutorExternal
			attempt.ProfileID = *step.ProfileID
			attempt.Generation = step.Generation
			attempt.Model = step.Model
			attempt.TemplateDigest = step.TemplateDigest
			attempt.PolicyRev = step.PolicyRev
			attempt.CallID = uuid.NewString()
			attempt.InputHash = splitExternalAttemptInputHash(batch.ID, req.Step, nextAttempt, batch.TreeHash, batch.SnapshotHash, attempt)
		} else {
			attempt.InputHash = splitReceiptRequestHash(map[string]any{
				"batch_id":      batch.ID,
				"step":          req.Step,
				"attempt":       nextAttempt,
				"tree_hash":     batch.TreeHash,
				"snapshot_hash": batch.SnapshotHash,
			})
		}
		updated := cloneSplitBatchRecord(batch)
		if txExternal {
			updated.Steps[stepIdx] = splitStepSnapshot(step)
			if step.Generation > updated.Generation {
				updated.Generation = step.Generation
			}
		}
		updated.Attempts = append(updated.Attempts, attempt)
		updated.Status = SplitBatchStatusGenerating
		updated.Rev = batch.Rev + 1
		updated.UpdatedBy = ident.UserID
		updated.UpdatedAt = now
		sourceInput, trustedFields := splitSourceCandidateInput(base)
		start, gerr := s.Generator.StartSplitGeneration(txCtx, SplitGenerationRequest{
			Identity:     ident,
			BatchID:      batch.ID,
			Scope:        batch.Scope,
			Step:         req.Step,
			Attempt:      nextAttempt,
			AttemptID:    attempt.ID,
			AgentID:      *step.AgentID,
			TreeHash:     batch.TreeHash,
			SnapshotHash: batch.SnapshotHash,
			Tx:           tx,
			Batch:        updated,
			Source:       sourceInput,
			Trusted:      trustedFields,
		})
		if gerr != nil {
			return gerr
		}
		if txExternal {
			if start.TaskID != "" || start.RunID != "" {
				return ErrInternal()
			}
			updated.Attempts[len(updated.Attempts)-1].Status = SplitAttemptStatusPending
		} else if start.TaskID != "" {
			attempt.TaskID = start.TaskID
			attempt.RunID = start.RunID
			attempt.Status = SplitAttemptStatusRunning
			updated.Attempts[len(updated.Attempts)-1] = attempt
		} else {
			updated.Attempts[len(updated.Attempts)-1].Status = SplitAttemptStatusPending
		}
		if err := tx.UpdateBatch(txCtx, updated); err != nil {
			return err
		}
		if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
			Scope:       updated.Scope,
			Actor:       ident.UserID,
			Operation:   operation,
			Key:         key,
			RequestHash: requestHash,
			BatchID:     updated.ID,
			StatusCode:  http.StatusAccepted,
			Response:    splitMarshalJSON(updated.Contract()),
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		audit := map[string]any{
			"operation": "generate",
			"batch_id":  updated.ID,
			"step":      req.Step,
			"attempt":   nextAttempt,
			"agent_id":  *step.AgentID,
		}
		if txExternal {
			audit["executor"] = SplitExecutorExternal
			audit["profile_id"] = *step.ProfileID
			audit["generation"] = step.Generation
			audit["call_id"] = attempt.CallID
		}
		s.auditSplitSuccess(txCtx, ident, perm, updated, audit)
		contract := updated.Contract()
		result = &contract
		return nil
	})
	if txErr != nil {
		s.auditSplitFailure(ctx, ident, perm, rec.Scope, batchID, "generate", txErr)
		return nil, false, txErr
	}
	return result, replayed, nil
}

func splitFindStepIndex(steps []SplitStep, kind string) (int, SplitStep, bool) {
	for i, step := range steps {
		if step.Kind == kind {
			return i, step, true
		}
	}
	return -1, SplitStep{}, false
}

// splitHasReviewedDownstreamNodes reports whether the batch already contains
// nodes produced by the target layer or any later layer. Changing a binding
// cannot silently leave those reviewed nodes attributed to the old binding.
func splitHasReviewedDownstreamNodes(batch SplitBatchRecord, stepIdx int) bool {
	kinds := make(map[string]bool)
	for i := stepIdx; i < len(batch.Steps); i++ {
		kinds[batch.Steps[i].Kind] = true
	}
	for _, node := range batch.Nodes {
		if kinds[node.Kind] {
			return true
		}
	}
	return false
}

func splitFindStep(steps []SplitStep, kind string) (SplitStep, bool) {
	for _, step := range steps {
		if step.Kind == kind {
			return step, true
		}
	}
	return SplitStep{}, false
}

// splitBatchDraftEditable reports whether the batch accepts tree edits,
// generation triggers and cancellation.
func splitBatchDraftEditable(status string) bool {
	return status == SplitBatchStatusDraft || status == SplitBatchStatusReview || status == SplitBatchStatusFailed
}

// CancelBatch terminates active attempts and returns the batch to review.
func (s *SplitService) CancelBatch(ctx context.Context, ident Identity, batchID, key string, expectedRev int64) (*SplitBatch, bool, *Error) {
	if err := s.requireBatchStore(); err != nil {
		return nil, false, err
	}
	if err := splitValidateIdempotencyKey(key); err != nil {
		return nil, false, err
	}
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return nil, false, err
	}
	if err := s.guard.AuthorizeDraftMutation(ctx, ident, &base, batchID, "user", rec.Actor); err != nil {
		return nil, false, err
	}
	key = strings.TrimSpace(key)
	operation := SplitReceiptOperationCancelPrefix + batchID
	requestHash := splitReceiptRequestHash(map[string]any{
		"operation":    operation,
		"expected_rev": expectedRev,
	})
	if replay, _, found, rerr := s.splitReceiptPrecheck(ctx, rec.Scope, ident.UserID, operation, key, requestHash); rerr != nil {
		return nil, false, rerr
	} else if found {
		return replay, true, nil
	}
	if rec.Status == SplitBatchStatusCommitted {
		return nil, false, ErrRevConflict("committed batch is frozen")
	}
	if expectedRev != rec.Rev {
		return nil, false, ErrRevConflict("")
	}
	perm := splitBatchAuditPermission(&base, rec.Steps, nil)
	var result *SplitBatch
	replayed := false
	txErr := s.Batches.RunSplitTx(ctx, rec.Scope, []string{
		splitReceiptLockKey(rec.Scope, ident.UserID, operation, key),
		splitBatchLockKey(ident.TenantID, batchID),
	}, func(txCtx context.Context, tx SplitTx) *Error {
		if replay, _, found, err := s.splitReceiptInTx(txCtx, tx, rec.Scope, ident.UserID, operation, key, requestHash); err != nil {
			return err
		} else if found {
			result = replay
			replayed = true
			return nil
		}
		batch, err := tx.LockBatch(txCtx, ident.TenantID, batchID)
		if err != nil {
			return err
		}
		if batch.Status == SplitBatchStatusCommitted {
			return ErrRevConflict("committed batch is frozen")
		}
		if batch.Rev != expectedRev {
			return ErrRevConflict("")
		}
		updated := cloneSplitBatchRecord(batch)
		cancelled := 0
		for i := range updated.Attempts {
			if updated.Attempts[i].Status == SplitAttemptStatusPending || updated.Attempts[i].Status == SplitAttemptStatusRunning {
				updated.Attempts[i].Status = SplitAttemptStatusCancelled
				cancelled++
			}
		}
		updated.Status = SplitBatchStatusReview
		now := splitNow(s.Now)
		updated.Rev = batch.Rev + 1
		updated.UpdatedBy = ident.UserID
		updated.UpdatedAt = now
		if err := tx.UpdateBatch(txCtx, updated); err != nil {
			return err
		}
		if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
			Scope:       updated.Scope,
			Actor:       ident.UserID,
			Operation:   operation,
			Key:         key,
			RequestHash: requestHash,
			BatchID:     updated.ID,
			StatusCode:  http.StatusOK,
			Response:    splitMarshalJSON(updated.Contract()),
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		s.auditSplitSuccess(txCtx, ident, perm, updated, map[string]any{
			"operation":          "cancel",
			"batch_id":           updated.ID,
			"cancelled_attempts": cancelled,
		})
		contract := updated.Contract()
		result = &contract
		return nil
	})
	if txErr != nil {
		s.auditSplitFailure(ctx, ident, perm, rec.Scope, batchID, "cancel", txErr)
		return nil, false, txErr
	}
	return result, replayed, nil
}

// ConfirmBatch commits the reviewed tree in one atomic transaction with
// idempotent receipts, concurrent-safe replay, last-node rollback and audit.
func (s *SplitService) ConfirmBatch(ctx context.Context, ident Identity, batchID, key string, expectedRev int64, req SplitConfirmRequest) (*SplitBatch, bool, *Error) {
	if err := s.requireBatchStore(); err != nil {
		return nil, false, err
	}
	if err := splitValidateIdempotencyKey(key); err != nil {
		return nil, false, err
	}
	if strings.TrimSpace(req.TreeHash) == "" {
		return nil, false, ErrInvalidField("tree_hash", "tree_hash is required")
	}
	if strings.TrimSpace(req.SnapshotHash) == "" {
		return nil, false, ErrInvalidField("snapshot_hash", "snapshot_hash is required")
	}
	rec, base, err := s.loadBatchSource(ctx, ident, batchID)
	if err != nil {
		return nil, false, err
	}
	if err := s.guard.AuthorizeDraftMutation(ctx, ident, &base, batchID, "user", rec.Actor); err != nil {
		return nil, false, err
	}
	key = strings.TrimSpace(key)
	operation := SplitReceiptOperationConfirmPrefix + batchID
	requestHash := splitReceiptRequestHash(map[string]any{
		"operation":     operation,
		"expected_rev":  expectedRev,
		"tree_hash":     req.TreeHash,
		"snapshot_hash": req.SnapshotHash,
	})
	if replay, _, found, rerr := s.splitReceiptPrecheck(ctx, rec.Scope, ident.UserID, operation, key, requestHash); rerr != nil {
		return nil, false, rerr
	} else if found {
		return replay, true, nil
	}
	perm := splitBatchAuditPermission(&base, rec.Steps, splitBatchAuditNodes(rec.Nodes))

	// Frozen committed batches return the original result for a new key with
	// the same tree and snapshot, and reject differing hashes.
	if rec.Status == SplitBatchStatusCommitted {
		if req.TreeHash != rec.TreeHash || req.SnapshotHash != rec.SnapshotHash {
			conflict := ErrRevConflict("batch is already committed with a different tree")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, conflict)
			return nil, false, conflict
		}
	} else {
		if expectedRev != rec.Rev {
			conflict := ErrRevConflict("")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, conflict)
			return nil, false, conflict
		}
		if req.SnapshotHash != rec.SnapshotHash {
			conflict := newError(http.StatusConflict, "BASELINE_CHANGED", "snapshot changed; refresh and review again", "snapshot_hash")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, conflict)
			return nil, false, conflict
		}
		if req.TreeHash != rec.TreeHash {
			invalid := splitErrInvalidTree("tree_hash does not match the current tree; reload the batch", "tree_hash")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, invalid)
			return nil, false, invalid
		}
		if rec.Status != SplitBatchStatusReview {
			conflict := newError(http.StatusConflict, "REV_CONFLICT", "batch is not in review state", "status")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, conflict)
			return nil, false, conflict
		}
		fresh, rerr := s.resolver.RevalidateForWrite(ctx, ident, rec.Source.Kind, rec.Source.ID, rec.BaselineID, rec.SnapshotHash)
		if rerr != nil {
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, rerr)
			return nil, false, rerr
		}
		appendMode := splitBatchAppendMode(rec.Steps)
		var existingPrimary *string
		if appendMode {
			if fresh.ExistingPrimaryID == "" {
				conflict := newError(http.StatusConflict, "ALREADY_LINKED", "story has no primary issue to append sub-issues to", "existing_primary_id")
				s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, conflict)
				return nil, false, conflict
			}
			id := fresh.ExistingPrimaryID
			existingPrimary = &id
		}
		nodes := splitNodesFromRecords(rec.Nodes)
		if len(nodes) == 0 {
			invalid := splitErrInvalidTree("tree must contain at least one node", "nodes")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, invalid)
			return nil, false, invalid
		}
		if err := ValidateSplitTreeStructure(rec.Source.Kind, existingPrimary, nodes); err != nil {
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, err)
			return nil, false, err
		}
		if violations := ComputeSplitTreeViolations(rec.Source.Kind, existingPrimary, rec.Steps, nodes); len(violations) > 0 {
			invalid := splitErrInvalidTree("tree has unresolved violations", "nodes")
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, invalid)
			return nil, false, invalid
		}
		if err := s.guard.AuthorizeConfirm(ctx, ident, &base, batchID, "user", rec.Actor, SplitWriteInput{
			Source:               fresh,
			Steps:                rec.Steps,
			Nodes:                nodes,
			RequestedScope:       rec.Scope,
			ExpectedBaselineID:   rec.BaselineID,
			ExpectedSnapshotHash: rec.SnapshotHash,
			ExistingPrimaryID:    existingPrimary,
			IssueSupported:       s.issueSupported(),
			Operation:            "confirm",
		}); err != nil {
			s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, err)
			return nil, false, err
		}
		for _, node := range nodes {
			if s.Writers[node.Kind] == nil {
				unavailable := splitErrPortUnavailable(node.Kind)
				s.auditSplitConfirmRejected(ctx, ident, perm, rec.Scope, batchID, unavailable)
				return nil, false, unavailable
			}
		}
	}

	var result *SplitBatch
	replayed := false
	txErr := s.Batches.RunSplitTx(ctx, rec.Scope, []string{
		splitReceiptLockKey(rec.Scope, ident.UserID, operation, key),
		splitBatchLockKey(ident.TenantID, batchID),
	}, func(txCtx context.Context, tx SplitTx) *Error {
		if replay, _, found, err := s.splitReceiptInTx(txCtx, tx, rec.Scope, ident.UserID, operation, key, requestHash); err != nil {
			return err
		} else if found {
			result = replay
			replayed = true
			return nil
		}
		batch, err := tx.LockBatch(txCtx, ident.TenantID, batchID)
		if err != nil {
			return err
		}
		now := splitNow(s.Now)
		if batch.Status == SplitBatchStatusCommitted {
			if req.TreeHash != batch.TreeHash || req.SnapshotHash != batch.SnapshotHash {
				return ErrRevConflict("batch is already committed with a different tree")
			}
			// Different key, same committed tree: record the receipt for this
			// key and return the frozen result without creating objects.
			contract := batch.Contract()
			if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
				Scope:       batch.Scope,
				Actor:       ident.UserID,
				Operation:   operation,
				Key:         key,
				RequestHash: requestHash,
				BatchID:     batch.ID,
				StatusCode:  http.StatusOK,
				Response:    splitMarshalJSON(contract),
				CreatedAt:   now,
			}); err != nil {
				return err
			}
			s.auditSplitSuccess(txCtx, ident, perm, batch, map[string]any{
				"operation":     "confirm",
				"batch_id":      batch.ID,
				"tree_hash":     batch.TreeHash,
				"snapshot_hash": batch.SnapshotHash,
				"source_kind":   batch.Source.Kind,
				"source_id":     batch.Source.ID,
				"source_rev":    batch.Source.Rev,
				"generation":    batch.Generation,
				"confirmed_by":  batch.ConfirmedBy,
				"node_count":    len(batch.Result),
				"result_count":  len(batch.Result),
				"run_ids":       splitAttemptRunIDs(batch.Attempts),
				"call_ids":      splitAttemptCallIDs(batch.Attempts),
				"frozen":        true,
			})
			result = &contract
			return nil
		}
		if batch.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if batch.Status != SplitBatchStatusReview {
			return newError(http.StatusConflict, "REV_CONFLICT", "batch is not in review state", "status")
		}
		if req.TreeHash != batch.TreeHash || req.SnapshotHash != batch.SnapshotHash {
			return ErrRevConflict("batch changed; reload and review again")
		}
		if s.SourceLocker != nil {
			if err := s.SourceLocker.LockSplitSource(txCtx, ident.TenantID, batch.Source.Kind, batch.Source.ID, batch.BaselineID); err != nil {
				return err
			}
		}
		freshSrc, err := s.resolver.RevalidateForWrite(txCtx, ident, batch.Source.Kind, batch.Source.ID, batch.BaselineID, batch.SnapshotHash)
		if err != nil {
			return err
		}
		appendMode := splitBatchAppendMode(batch.Steps)
		var existingPrimary *string
		if appendMode {
			if freshSrc.ExistingPrimaryID == "" {
				return newError(http.StatusConflict, "ALREADY_LINKED", "story has no primary issue to append sub-issues to", "existing_primary_id")
			}
			id := freshSrc.ExistingPrimaryID
			existingPrimary = &id
		}
		nodes := splitNodesFromRecords(batch.Nodes)
		if len(nodes) == 0 {
			return splitErrInvalidTree("tree must contain at least one node", "nodes")
		}
		if err := ValidateSplitTreeStructure(batch.Source.Kind, existingPrimary, nodes); err != nil {
			return err
		}
		if violations := ComputeSplitTreeViolations(batch.Source.Kind, existingPrimary, batch.Steps, nodes); len(violations) > 0 {
			return splitErrInvalidTree("tree has unresolved violations", "nodes")
		}
		if ComputeSplitTreeHash(nodes) != batch.TreeHash {
			return splitErrInvalidTree("stored tree hash does not match the tree", "tree_hash")
		}
		if err := s.guard.AuthorizeWrite(txCtx, ident, SplitWriteInput{
			Source:               freshSrc,
			Steps:                batch.Steps,
			Nodes:                nodes,
			RequestedScope:       batch.Scope,
			ExpectedSnapshotHash: batch.SnapshotHash,
			ExistingPrimaryID:    existingPrimary,
			IssueSupported:       s.issueSupported(),
			Operation:            "confirm",
		}); err != nil {
			return err
		}
		for _, node := range nodes {
			if s.Writers[node.Kind] == nil {
				return splitErrPortUnavailable(node.Kind)
			}
		}
		if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultConfirmAfterLock, BatchID: batch.ID}); err != nil {
			return err
		}

		// Same-title existing downstream objects conflict before any write.
		existingTitles := map[string]map[string]string{}
		for _, existing := range freshSrc.Existing {
			if existingTitles[existing.Kind] == nil {
				existingTitles[existing.Kind] = map[string]string{}
			}
			existingTitles[existing.Kind][splitNormalizeTitle(existing.Title)] = existing.ID
		}
		ordered := orderSplitNodes(nodes)
		nodeMeta := make(map[string]SplitNodeRecord, len(batch.Nodes))
		for _, rec := range batch.Nodes {
			nodeMeta[rec.LocalID] = rec
		}
		byLocal := make(map[string]SplitNode, len(ordered))
		for _, node := range ordered {
			byLocal[node.LocalID] = node
		}
		for _, node := range ordered {
			if node.ParentLocalID != nil {
				continue
			}
			titleKey := splitNormalizeTitle(node.Fields.Title)
			if id, found := existingTitles[node.Kind][titleKey]; found {
				return newError(http.StatusConflict, "ALREADY_LINKED", "an object with the same title already exists: "+id, "nodes["+node.LocalID+"]")
			}
		}
		results := make([]SplitResultItem, 0, len(ordered))
		createdByLocal := make(map[string]SplitCreatedTarget, len(ordered))
		updated := cloneSplitBatchRecord(batch)
		for idx, node := range ordered {
			meta := nodeMeta[node.LocalID]
			var parentTarget *SplitCreatedTarget
			parentKind, parentID := freshSrc.Kind, freshSrc.ID
			var resultParentID *string
			if node.ParentLocalID != nil {
				parent, ok := createdByLocal[*node.ParentLocalID]
				if !ok {
					return ErrInternal()
				}
				parentTarget = &SplitCreatedTarget{LocalID: parent.LocalID, Kind: parent.Kind, ID: parent.ID, Code: parent.Code}
				parentKind, parentID = parent.Kind, parent.ID
				pid := parent.ID
				resultParentID = &pid
			} else if node.Kind == SplitKindSubIssue && appendMode {
				parentKind, parentID = "issue", freshSrc.ExistingPrimaryID
				parentTarget = &SplitCreatedTarget{Kind: "issue", ID: freshSrc.ExistingPrimaryID}
				pid := freshSrc.ExistingPrimaryID
				resultParentID = &pid
			}
			fingerprint := splitNodeFingerprint(parentKind, parentID, batch.BaselineID, node.Kind, node.Fields)
			if origin, found, err := tx.FindOrigin(txCtx, batch.Scope, parentKind, parentID, batch.BaselineID, node.Kind, fingerprint); err != nil {
				return err
			} else if found {
				return newError(http.StatusConflict, "ALREADY_LINKED", "an identical object already exists: "+origin.TargetID, "nodes["+node.LocalID+"]")
			}
			if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultConfirmWriteNode, BatchID: batch.ID, LocalID: node.LocalID, Kind: node.Kind, Index: idx}); err != nil {
				return err
			}
			writer := s.Writers[node.Kind]
			if writer == nil {
				return splitErrPortUnavailable(node.Kind)
			}
			created, werr := writer.CreateSplitTarget(txCtx, tx, SplitTargetWriteRequest{
				Identity:                 ident,
				BatchID:                  batch.ID,
				Scope:                    batch.Scope,
				SourceKind:               freshSrc.Kind,
				SourceID:                 freshSrc.ID,
				SourceRev:                freshSrc.Rev,
				TemplateID:               freshSrc.TemplateID,
				TemplateRev:              freshSrc.TemplateRev,
				PolicyRev:                freshSrc.PolicyRev,
				BaselineID:               batch.BaselineID,
				ExistingPrimaryID:        freshSrc.ExistingPrimaryID,
				TemplateRequiresSolution: splitTemplateRequiresSolution(freshSrc.Template),
				TemplateFields:           splitCloneTemplateFields(freshSrc.Template),
				Node:                     cloneSplitNode(node),
				Depth:                    splitNodeDepth(node, byLocal),
				Origin:                   meta.Origin,
				AttemptID:                meta.AttemptID,
				Edited:                   meta.Edited,
				Reason:                   node.Reason,
				Parent:                   parentTarget,
			})
			if werr != nil {
				return werr
			}
			if !ValidUUID(created.ID) {
				return ErrInternal()
			}
			targetParentID := ""
			if parentTarget != nil {
				targetParentID = parentTarget.ID
			}
			if err := tx.RecordTarget(txCtx, SplitRecordedTarget{
				LocalID:  node.LocalID,
				Kind:     node.Kind,
				ID:       created.ID,
				Code:     created.Code,
				ParentID: targetParentID,
				BatchID:  batch.ID,
			}); err != nil {
				return err
			}
			if err := tx.AddOrigin(txCtx, SplitOriginRecord{
				Scope:       batch.Scope,
				ParentKind:  parentKind,
				ParentID:    parentID,
				BaselineID:  batch.BaselineID,
				Kind:        node.Kind,
				Fingerprint: fingerprint,
				TargetID:    created.ID,
				BatchID:     batch.ID,
				LocalID:     node.LocalID,
				CreatedBy:   ident.UserID,
			}); err != nil {
				return err
			}
			for i := range updated.Nodes {
				if updated.Nodes[i].LocalID == node.LocalID {
					updated.Nodes[i].TargetID = created.ID
					break
				}
			}
			createdByLocal[node.LocalID] = SplitCreatedTarget{LocalID: node.LocalID, Kind: node.Kind, ID: created.ID, Code: created.Code}
			results = append(results, SplitResultItem{
				LocalID:  node.LocalID,
				Kind:     node.Kind,
				ID:       created.ID,
				Code:     created.Code,
				ParentID: resultParentID,
			})
			if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, BatchID: batch.ID, LocalID: node.LocalID, Kind: node.Kind, Index: idx}); err != nil {
				return err
			}
		}
		updated.Status = SplitBatchStatusCommitted
		updated.Rev = batch.Rev + 1
		updated.ConfirmedBy = ident.UserID
		confirmedAt := now
		updated.ConfirmedAt = &confirmedAt
		updated.UpdatedBy = ident.UserID
		updated.UpdatedAt = now
		updated.Result = results
		updated.Violations = []SplitViolation{}
		if err := s.tripSplitFault(txCtx, SplitFaultPoint{Phase: SplitFaultConfirmBeforeCommit, BatchID: batch.ID}); err != nil {
			return err
		}
		if err := tx.UpdateBatch(txCtx, updated); err != nil {
			return err
		}
		runIDs := splitAttemptRunIDs(batch.Attempts)
		confirmEvent := SplitConfirmationEvent{
			ID:           uuid.NewString(),
			Scope:        batch.Scope,
			SourceKind:   freshSrc.Kind,
			SourceID:     freshSrc.ID,
			BaselineID:   batch.BaselineID,
			BatchID:      batch.ID,
			TreeHash:     updated.TreeHash,
			SnapshotHash: batch.SnapshotHash,
			ConfirmedBy:  ident.UserID,
			Result:       results,
			RunIDs:       runIDs,
			At:           now,
		}
		if splitExecutorOrDefault(batch.Executor) == SplitExecutorExternal {
			confirmEvent.Executor = SplitExecutorExternal
			confirmEvent.Generation = batch.Generation
		}
		if err := tx.RecordConfirmationEvent(txCtx, confirmEvent); err != nil {
			return err
		}
		if err := tx.PutReceipt(txCtx, SplitReceiptRecord{
			Scope:       updated.Scope,
			Actor:       ident.UserID,
			Operation:   operation,
			Key:         key,
			RequestHash: requestHash,
			BatchID:     updated.ID,
			StatusCode:  http.StatusOK,
			Response:    splitMarshalJSON(updated.Contract()),
			CreatedAt:   now,
		}); err != nil {
			return err
		}
		s.auditSplitSuccess(txCtx, ident, perm, updated, map[string]any{
			"operation":        "confirm",
			"batch_id":         updated.ID,
			"tree_hash":        updated.TreeHash,
			"snapshot_hash":    updated.SnapshotHash,
			"source_kind":      freshSrc.Kind,
			"source_id":        freshSrc.ID,
			"source_rev":       freshSrc.Rev,
			"generation":       batch.Generation,
			"confirmed_by":     ident.UserID,
			"confirm_event_id": confirmEvent.ID,
			"node_count":       len(results),
			"result_count":     len(results),
			"run_ids":          runIDs,
			"call_ids":         splitAttemptCallIDs(batch.Attempts),
		})
		contract := updated.Contract()
		result = &contract
		return nil
	})
	if txErr != nil {
		outcome := splitConfirmAuditRolledBack
		if isSplitCommitUnknown(txErr) {
			outcome = splitConfirmAuditCommitUnknown
		} else if isSplitTxNotStarted(txErr) {
			outcome = splitConfirmAuditRejected
		}
		s.auditSplitFailureOutcome(ctx, ident, perm, rec.Scope, batchID, "confirm", txErr, outcome)
		return nil, false, txErr
	}
	return result, replayed, nil
}

func splitAttemptCallIDs(attempts []SplitAttemptRecord) []string {
	callIDs := make([]string, 0)
	seen := map[string]bool{}
	for _, attempt := range attempts {
		if attempt.CallID == "" || seen[attempt.CallID] {
			continue
		}
		seen[attempt.CallID] = true
		callIDs = append(callIDs, attempt.CallID)
	}
	return callIDs
}

func splitAttemptRunIDs(attempts []SplitAttemptRecord) []string {
	runIDs := make([]string, 0)
	seenRuns := map[string]bool{}
	for _, attempt := range attempts {
		if attempt.RunID != "" && !seenRuns[attempt.RunID] {
			seenRuns[attempt.RunID] = true
			runIDs = append(runIDs, attempt.RunID)
		}
	}
	sort.Strings(runIDs)
	return runIDs
}

// TraceIDFromContext returns the request trace id carried in context when set.
func TraceIDFromContext(ctx context.Context) string {
	if trace := traceFromContext(ctx); trace != "" {
		return trace
	}
	return ""
}

// splitSourceCandidateInput restricts the resolved source to the fields a
// candidate layer is allowed to see, and returns the trusted server prefill
// merged into candidate nodes.
func splitSourceCandidateInput(src SplitResolvedSource) (SplitCandidateSource, SplitNodeFields) {
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = strings.TrimSpace(src.Prefill.Title)
	}
	description := strings.TrimSpace(src.Prefill.Description)
	if description == "" && src.Kind == SplitSourceStory && src.Story != nil {
		description = strings.TrimSpace(src.Story.Description)
	}
	source := SplitCandidateSource{
		Kind:        src.Kind,
		Title:       title,
		Description: description,
		Criteria:    append([]string{}, src.Prefill.Criteria...),
	}
	return source, cloneSplitFields(src.Prefill)
}
