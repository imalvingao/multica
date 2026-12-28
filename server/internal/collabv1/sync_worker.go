package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type syncWorkItem struct {
	outboxID      uuid.UUID
	tenantID      uuid.UUID
	eventID       uuid.UUID
	outboxAttempt int
	outboxRev     int64
	createdBy     uuid.UUID
}

type syncProcessOutcome struct {
	event        *SyncEventRow
	parsed       *parsedSyncObject
	reject       *syncReject
	baselineRefs []syncBaselineRef
	applied      bool
	skipped      bool
	pending      bool
	auditFail    bool
}

// syncBaselineRef captures the confirmed baseline version reference for an
// iteration requirement at the time the event is applied.
type syncBaselineRef struct {
	RequirementID string `json:"requirement_id"`
	BaselineID    string `json:"baseline_id"`
	BaselineNo    int64  `json:"baseline_no"`
	BaselineRev   int64  `json:"baseline_rev"`
}

type syncCursorData struct {
	BaselineRefs []syncBaselineRef `json:"baseline_refs,omitempty"`
}

type syncProjectionState struct {
	exists         bool
	appliedVersion int64
	appliedSeq     int64
	observed       int64
	processedSeq   int64
	cursorData     []byte
}

const (
	syncCursorSourceIteration = "execution.iteration"
	syncCursorSourceRelease   = "execution.release"
)

var errSyncClaimLost = errors.New("sync outbox claim lost")

// SyncWorker consumes execution-destination outbox rows, validates each
// immutable planning event and applies it to the read-only execution
// projections. Failures are recorded on sync_record with attempts and reason;
// permanent validation/permission failures are never auto-retried.
type SyncWorker struct {
	store         *PGSyncStore
	audit         AuditSink
	now           func() time.Time
	Interval      time.Duration
	LeaseDuration time.Duration
	// Fault is a test hook invoked after validation and before apply. A
	// non-nil error simulates a transient consumer failure.
	Fault func(ctx context.Context, eventID uuid.UUID) error
}

// NewSyncWorker creates a worker over a PostgreSQL sync store.
func NewSyncWorker(store *PGSyncStore, audit AuditSink, now func() time.Time) *SyncWorker {
	if audit == nil {
		audit = NopAuditSink{}
	}
	if now == nil {
		now = time.Now
	}
	return &SyncWorker{
		store:         store,
		audit:         audit,
		now:           now,
		Interval:      syncDefaultPollInterval,
		LeaseDuration: syncDefaultLease,
	}
}

// Run polls the outbox until ctx is cancelled.
func (w *SyncWorker) Run(ctx context.Context) {
	if w == nil || w.store == nil || w.store.db == nil {
		return
	}
	interval := w.Interval
	if interval <= 0 {
		interval = syncDefaultPollInterval
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for ctx.Err() == nil {
			did, aerr := w.RunOnce(ctx)
			if aerr != nil {
				slog.Default().ErrorContext(ctx, "collab execution sync worker error", "error", aerr.Message)
				break
			}
			if !did {
				break
			}
		}
		timer.Reset(interval)
	}
}

func (w *SyncWorker) nowTime() time.Time { return w.now().UTC() }

func (w *SyncWorker) claim(ctx context.Context, now time.Time) (syncWorkItem, bool, *Error) {
	var work syncWorkItem
	claimed := false
	aerr := pgSyncWithTx(ctx, w.store.db, func(tx pgx.Tx) *Error {
		row := tx.QueryRow(ctx, `
			SELECT o.id::text, o.tenant_id::text, o.event_id::text, o.attempt, o.rev, sr.created_by::text
			FROM collab.outbox o
			JOIN collab.sync_record sr ON sr.tenant_id = o.tenant_id AND sr.event_id = o.event_id
			WHERE o.destination = $1
			  AND ((o.status = 'pending' AND o.next_at <= $2)
			    OR (o.status = 'leased' AND o.lease IS NOT NULL AND o.lease <= $2))
			ORDER BY o.next_at ASC, o.id ASC
			LIMIT 1
			FOR UPDATE OF o SKIP LOCKED`, PlanningOutboxDestination, now)
		var (
			outboxID, tenantID, eventID, createdBy string
			attempt                                int
			outboxRev                              int64
		)
		if err := row.Scan(&outboxID, &tenantID, &eventID, &attempt, &outboxRev, &createdBy); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return mapPeoplePGError(err, nil)
		}
		outboxUUID, err := parseScannedUUID(outboxID)
		if err != nil {
			return ErrInternal()
		}
		tenantUUID, err := parseScannedUUID(tenantID)
		if err != nil {
			return ErrInternal()
		}
		eventUUID, err := parseScannedUUID(eventID)
		if err != nil {
			return ErrInternal()
		}
		creatorUUID, err := parseScannedUUID(createdBy)
		if err != nil {
			return ErrInternal()
		}
		nextAttempt := attempt + 1
		// outbox.rev is a monotonic fencing token that every retry and claim
		// advances. attempt remains the retry-cycle budget counter and may reset
		// on a manual retry without revoking the unique claim token.
		nextRev := outboxRev + 1
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'leased', lease = $1, attempt = $2, updated_by = $3::uuid, updated_at = $4, rev = $5
			WHERE id = $6::uuid`,
			now.Add(w.LeaseDuration), nextAttempt, uuidArg(creatorUUID), now, nextRev, uuidArg(outboxUUID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		// Attempt counters account for a manual retry offset plus attempts
		// since the last retry reset.
		if _, err := tx.Exec(ctx, `
			UPDATE collab.sync_record
			SET attempt = attempt_offset + $1, last_attempt_at = $2, updated_by = $3::uuid, updated_at = $2
			WHERE tenant_id = $4::uuid AND event_id = $5::uuid`,
			nextAttempt, now, uuidArg(creatorUUID), uuidArg(tenantUUID), uuidArg(eventUUID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		work = syncWorkItem{outboxID: outboxUUID, tenantID: tenantUUID, eventID: eventUUID, outboxAttempt: nextAttempt, outboxRev: nextRev, createdBy: creatorUUID}
		claimed = true
		return nil
	})
	if aerr != nil {
		return syncWorkItem{}, false, aerr
	}
	return work, claimed, nil
}

func (w *SyncWorker) loadEvent(ctx context.Context, eventID uuid.UUID) (SyncEventRow, *Error) {
	row := w.store.db.QueryRow(ctx, `
		SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		       stream, seq, type, source, actor, refs, payload, at, COALESCE(trace_id, ''), created_by::text
		FROM collab.event WHERE id = $1::uuid`, uuidArg(eventID))
	var (
		event                                          SyncEventRow
		id, tenant, scopeKind, ws, proj, sk, createdBy string
	)
	if err := row.Scan(&id, &tenant, &scopeKind, &ws, &proj, &sk, &event.Stream, &event.Seq, &event.Type, &event.Source,
		&event.Actor, &event.Refs, &event.Payload, &event.At, &event.TraceID, &createdBy); err != nil {
		return SyncEventRow{}, mapPeoplePGError(err, nil)
	}
	var err error
	if event.ID, err = parseScannedUUID(id); err != nil {
		return SyncEventRow{}, ErrInternal()
	}
	if event.TenantID, err = parseScannedUUID(tenant); err != nil {
		return SyncEventRow{}, ErrInternal()
	}
	if event.Scope, err = scannedSharedScope(tenant, scopeKind, ws, proj, sk); err != nil {
		return SyncEventRow{}, ErrInternal()
	}
	if event.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return SyncEventRow{}, ErrInternal()
	}
	event.At = event.At.UTC()
	return event, nil
}

// RunOnce claims and processes at most one due outbox item. It returns false
// when no work was due.
func (w *SyncWorker) RunOnce(ctx context.Context) (bool, *Error) {
	if w == nil || w.store == nil || w.store.db == nil {
		return false, nil
	}
	now := w.nowTime()
	work, claimed, aerr := w.claim(ctx, now)
	if aerr != nil {
		return false, aerr
	}
	if !claimed {
		return false, nil
	}
	event, aerr := w.loadEvent(ctx, work.eventID)
	if aerr != nil {
		if aerr.Code == CodeNotFound {
			if failErr := w.recordTransientFailure(ctx, work, nil, now, "event not found for outbox delivery"); failErr != nil {
				return true, failErr
			}
			return true, nil
		}
		return true, aerr
	}
	outcome, procErr := w.process(ctx, work, event, now)
	if procErr != nil {
		if errors.Is(procErr, errSyncClaimLost) {
			return true, nil
		}
		if failErr := w.recordTransientFailure(ctx, work, &event, now, procErr.Error()); failErr != nil {
			return true, failErr
		}
		return true, nil
	}
	if outcome.auditFail {
		w.recordRejectionAudit(ctx, *outcome.event, outcome.parsed, outcome.reject)
	}
	if outcome.applied && outcome.auditFail == false {
		w.recordAppliedAudit(ctx, *outcome.event, outcome.parsed, outcome.baselineRefs)
	}
	return true, nil
}

func (w *SyncWorker) process(ctx context.Context, work syncWorkItem, event SyncEventRow, now time.Time) (syncProcessOutcome, error) {
	beginner, ok := w.store.db.(planningTxBeginner)
	if !ok || beginner == nil {
		return syncProcessOutcome{}, errors.New("database transactions unavailable")
	}
	parsed, reject := parsePlanningSyncEvent(event)
	if reject != nil {
		tx, err := beginner.Begin(ctx)
		if err != nil {
			return syncProcessOutcome{}, err
		}
		held, holdErr := w.claimHeldTx(ctx, tx, work)
		if holdErr != nil {
			_ = tx.Rollback(ctx)
			return syncProcessOutcome{}, holdErr
		}
		if !held {
			_ = tx.Rollback(ctx)
			return syncProcessOutcome{}, errSyncClaimLost
		}
		if err := w.handlePermanentFailureTx(ctx, tx, work, event, nil, reject, now); err != nil {
			_ = tx.Rollback(ctx)
			return syncProcessOutcome{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return syncProcessOutcome{}, err
		}
		return syncProcessOutcome{event: &event, reject: reject, auditFail: true}, nil
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return syncProcessOutcome{}, err
	}
	outcome, procErr := w.processTx(ctx, tx, work, event, parsed, now)
	if procErr != nil {
		_ = tx.Rollback(ctx)
		return syncProcessOutcome{}, procErr
	}
	if err := tx.Commit(ctx); err != nil {
		return syncProcessOutcome{}, err
	}
	outcome.event = &event
	outcome.parsed = &parsed
	return outcome, nil
}

func (w *SyncWorker) processTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed parsedSyncObject, now time.Time) (syncProcessOutcome, error) {
	lockKey := event.TenantID.String() + "|" + SyncConsumerExecution + "|" + event.Stream
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return syncProcessOutcome{}, err
	}
	// The outbox row revision is the unique monotonic fencing token. Lock the
	// row and verify this worker still owns the exact claim before reading or
	// writing any projection or delivery state.
	held, holdErr := w.claimHeldTx(ctx, tx, work)
	if holdErr != nil {
		return syncProcessOutcome{}, holdErr
	}
	if !held {
		return syncProcessOutcome{}, errSyncClaimLost
	}
	var duplicate bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid)`,
		uuidArg(event.TenantID), SyncConsumerExecution, uuidArg(event.ID)).Scan(&duplicate); err != nil {
		return syncProcessOutcome{}, err
	}
	if duplicate {
		if aerr := w.handleSkippedTx(ctx, tx, work, event, parsed, false, now, "duplicate event delivery acknowledged without overwrite"); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{skipped: true}, nil
	}

	state, err := w.lockProjectionTx(ctx, tx, event.TenantID, parsed)
	if err != nil {
		return syncProcessOutcome{}, err
	}
	// Sequence continuity is tracked independently from the applied master so
	// an acknowledged stale event still advances the stream cursor and a later
	// newer event does not wait forever for it.
	if event.Seq <= state.processedSeq {
		reason := fmt.Sprintf("stale event skipped: seq %d already processed (cursor %d)",
			event.Seq, state.processedSeq)
		if aerr := w.handleSkippedTx(ctx, tx, work, event, parsed, false, now, reason); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{skipped: true}, nil
	}
	// A contiguous lower/equal source version or sequence is acknowledged
	// without overwriting state, but its sequence still advances the contiguous
	// cursor. A stale event across a sequence gap must not advance the cursor
	// past the missing predecessor; it waits for the gap to close so the newer
	// event can still be applied.
	if state.exists && (parsed.SourceVersion <= state.appliedVersion || event.Seq <= state.appliedSeq) && event.Seq == state.processedSeq+1 {
		reason := fmt.Sprintf("stale event skipped: source_version %d (applied %d), seq %d (applied %d)",
			parsed.SourceVersion, state.appliedVersion, event.Seq, state.appliedSeq)
		if aerr := w.handleSkippedTx(ctx, tx, work, event, parsed, true, now, reason); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{skipped: true}, nil
	}

	// Validate every reference before any placeholder or projection write, so
	// an out-of-order event for a new object cannot persist unverified
	// requirement_ids, parent_id, or content while waiting for its predecessor.
	baselineRefs, reject := w.validateReferencesTx(ctx, tx, event, parsed)
	if reject != nil {
		if aerr := w.handlePermanentFailureTx(ctx, tx, work, event, &parsed, reject, now); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{reject: reject, auditFail: true, parsed: &parsed}, nil
	}

	if event.Seq > state.processedSeq+1 {
		missingSeq := state.processedSeq + 1
		var blockedOn *uuid.UUID
		var missingID string
		err := tx.QueryRow(ctx, `SELECT id::text FROM collab.event WHERE tenant_id = $1::uuid AND source = $2 AND stream = $3 AND seq = $4`,
			uuidArg(event.TenantID), event.Source, event.Stream, missingSeq).Scan(&missingID)
		if err == nil {
			if parsedID, parseErr := parseScannedUUID(missingID); parseErr == nil {
				blockedOn = &parsedID
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return syncProcessOutcome{}, err
		}
		reason := fmt.Sprintf("missing event seq %d for stream %s", missingSeq, event.Stream)
		if aerr := w.handlePendingTx(ctx, tx, work, event, parsed, state.exists, state.appliedVersion, now, SyncStaleMissingEvent, blockedOn, reason); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{pending: true}, nil
	}

	// Parent release dependency: the parent projection must be applied.
	if parsed.Release != nil && parsed.Release.ParentID != nil {
		parentID := *parsed.Release.ParentID
		var parentApplied int64
		parentExists := true
		err := tx.QueryRow(ctx, `SELECT applied_source_version FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid FOR SHARE`,
			uuidArg(event.TenantID), uuidArg(parentID)).Scan(&parentApplied)
		if errors.Is(err, pgx.ErrNoRows) {
			parentExists = false
		} else if err != nil {
			return syncProcessOutcome{}, err
		}
		if !parentExists || parentApplied == 0 {
			blockedOn := parentID
			reason := fmt.Sprintf("parent release %s is not projected yet", parentID.String())
			if aerr := w.handlePendingTx(ctx, tx, work, event, parsed, state.exists, state.appliedVersion, now, SyncStaleMissingParent, &blockedOn, reason); aerr != nil {
				return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
			}
			return syncProcessOutcome{pending: true}, nil
		}
	}

	if w.Fault != nil {
		if err := w.Fault(ctx, event.ID); err != nil {
			return syncProcessOutcome{}, err
		}
	}
	if aerr := w.applyProjectionTx(ctx, tx, work, event, parsed, baselineRefs, now); aerr != nil {
		return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
	}
	return syncProcessOutcome{applied: true, baselineRefs: baselineRefs}, nil
}

func (w *SyncWorker) lockProjectionTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, parsed parsedSyncObject) (syncProjectionState, error) {
	var state syncProjectionState
	table := "collab.execution_iteration_projection"
	objectType := localStoryProjectionObjectIter
	if parsed.ObjectType == "release" {
		table = "collab.execution_release_projection"
		objectType = localStoryProjectionObjectRel
	}
	// Serialize with story link/progress/archive mutations before touching or
	// creating the projection row, including when no projection row exists yet.
	if aerr := lockLocalStoryProjectionKey(ctx, tx, tenantID.String(), objectType, parsed.ObjectID.String()); aerr != nil {
		return syncProjectionState{}, aerr
	}
	err := tx.QueryRow(ctx, `SELECT applied_source_version, applied_seq, observed_source_version FROM `+table+` WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`,
		uuidArg(tenantID), uuidArg(parsed.ObjectID)).Scan(&state.appliedVersion, &state.appliedSeq, &state.observed)
	if err == nil {
		state.exists = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return syncProjectionState{}, err
	}
	var dataRaw string
	err = tx.QueryRow(ctx, `SELECT last_seq, data::text FROM collab.projection WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid FOR UPDATE`,
		uuidArg(tenantID), syncCursorSource(parsed.ObjectType), uuidArg(parsed.ObjectID)).Scan(&state.processedSeq, &dataRaw)
	if err == nil {
		state.cursorData = []byte(dataRaw)
	} else if errors.Is(err, pgx.ErrNoRows) {
		// Legacy rows created before stream cursors existed start at the last
		// applied sequence.
		state.processedSeq = state.appliedSeq
	} else {
		return syncProjectionState{}, err
	}
	return state, nil
}

func syncCursorSource(objectType string) string {
	if objectType == "release" {
		return syncCursorSourceRelease
	}
	return syncCursorSourceIteration
}

func (w *SyncWorker) claimHeldTx(ctx context.Context, tx pgx.Tx, work syncWorkItem) (bool, error) {
	var status string
	var attempt int
	var rev int64
	err := tx.QueryRow(ctx, `SELECT status, attempt, rev FROM collab.outbox WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
		uuidArg(work.outboxID), uuidArg(work.tenantID)).Scan(&status, &attempt, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == "leased" && attempt == work.outboxAttempt && rev == work.outboxRev, nil
}

func (w *SyncWorker) validateReferencesTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject) ([]syncBaselineRef, *syncReject) {
	eventScope := contractScopeFromShared(event.Scope)
	var baselineRefs []syncBaselineRef
	if parsed.Iteration != nil {
		for _, reqID := range parsed.Iteration.RequirementIDs {
			refTenant, refScope, currentBaseline, baselineID, baselineState, baselineNo, baselineRev, err := loadRequirementReferenceTx(ctx, tx, reqID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil, rejectInvalid("requirement reference not found")
				}
				return nil, rejectInvalid("requirement reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return nil, &syncReject{Reason: "requirement reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return nil, &syncReject{Reason: "requirement reference scope is not covered by iteration scope", ReasonCode: CodeDenied, ScopeMismatch: true}
			}
			if currentBaseline == uuid.Nil || baselineID != currentBaseline || baselineState != "confirmed" || baselineNo < 1 {
				return nil, &syncReject{
					Reason:     fmt.Sprintf("requirement %s has no confirmed current baseline", reqID.String()),
					ReasonCode: CodeBaselineRequired,
				}
			}
			baselineRefs = append(baselineRefs, syncBaselineRef{
				RequirementID: reqID.String(),
				BaselineID:    baselineID.String(),
				BaselineNo:    baselineNo,
				BaselineRev:   baselineRev,
			})
		}
	}
	if parsed.Release != nil {
		if parsed.Release.ParentID != nil {
			refTenant, refScope, err := loadReferenceScopeTx(ctx, tx, "collab.release", *parsed.Release.ParentID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil, rejectInvalid("parent release reference not found")
				}
				return nil, rejectInvalid("parent release reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return nil, &syncReject{Reason: "parent release reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return nil, &syncReject{Reason: "parent release reference scope is not covered by release scope", ReasonCode: CodeDenied, ScopeMismatch: true}
			}
		}
		for _, ref := range parsed.Release.Content {
			var table string
			switch ref.Kind {
			case "iteration":
				table = "collab.iteration"
			case "baseline":
				table = "collab.baseline"
			case "change":
				table = "collab.change_req"
			case "story", "fix":
				// Phase-1 has no trusted owning-domain reader/table for these
				// references. Fail closed instead of persisting an unverified
				// reference into the read-only projection.
				return nil, rejectDenied(ref.Kind + " reference ownership cannot be verified by execution sync")
			default:
				return nil, rejectInvalid("release content reference kind is unsupported")
			}
			refTenant, refScope, err := loadReferenceScopeTx(ctx, tx, table, ref.ID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return nil, rejectInvalid(ref.Kind + " reference not found")
				}
				return nil, rejectInvalid(ref.Kind + " reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return nil, &syncReject{Reason: ref.Kind + " reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return nil, &syncReject{Reason: ref.Kind + " reference scope is not covered by release scope", ReasonCode: CodeDenied, ScopeMismatch: true}
			}
		}
	}
	return baselineRefs, nil
}

func loadRequirementReferenceTx(ctx context.Context, tx pgx.Tx, reqID uuid.UUID) (uuid.UUID, Scope, uuid.UUID, uuid.UUID, string, int64, int64, error) {
	row := tx.QueryRow(ctx, `
		SELECT r.tenant_id::text, r.scope_kind, COALESCE(r.workspace_id::text, ''), COALESCE(r.project_id::text, ''), r.scope_key::text,
		       COALESCE(r.current_baseline::text, ''), COALESCE(b.id::text, ''), COALESCE(b.state, ''), COALESCE(b.no, 0), COALESCE(b.rev, 0)
		FROM collab.requirement r
		LEFT JOIN collab.baseline b ON b.tenant_id = r.tenant_id AND b.id = r.current_baseline
		WHERE r.id = $1::uuid
		FOR SHARE OF r`, uuidArg(reqID))
	var tenant, scopeKind, ws, proj, sk, currentRaw, baselineRaw, baselineState string
	var baselineNo, baselineRev int64
	if err := row.Scan(&tenant, &scopeKind, &ws, &proj, &sk, &currentRaw, &baselineRaw, &baselineState, &baselineNo, &baselineRev); err != nil {
		return uuid.Nil, Scope{}, uuid.Nil, uuid.Nil, "", 0, 0, err
	}
	sharedScope, err := scannedSharedScope(tenant, scopeKind, ws, proj, sk)
	if err != nil {
		return uuid.Nil, Scope{}, uuid.Nil, uuid.Nil, "", 0, 0, err
	}
	currentBaseline, err := optionalScannedUUID(currentRaw)
	if err != nil {
		return uuid.Nil, Scope{}, uuid.Nil, uuid.Nil, "", 0, 0, err
	}
	baselineID, err := optionalScannedUUID(baselineRaw)
	if err != nil {
		return uuid.Nil, Scope{}, uuid.Nil, uuid.Nil, "", 0, 0, err
	}
	cur, bid := uuid.Nil, uuid.Nil
	if currentBaseline != nil {
		cur = *currentBaseline
	}
	if baselineID != nil {
		bid = *baselineID
	}
	return sharedScope.TenantID, contractScopeFromShared(sharedScope), cur, bid, baselineState, baselineNo, baselineRev, nil
}

func loadReferenceScopeTx(ctx context.Context, tx pgx.Tx, table string, refID uuid.UUID) (uuid.UUID, Scope, error) {
	row := tx.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text FROM `+table+` WHERE id = $1::uuid`, uuidArg(refID))
	var tenant, scopeKind, ws, proj, sk string
	if err := row.Scan(&tenant, &scopeKind, &ws, &proj, &sk); err != nil {
		return uuid.Nil, Scope{}, err
	}
	sharedScope, err := scannedSharedScope(tenant, scopeKind, ws, proj, sk)
	if err != nil {
		return uuid.Nil, Scope{}, err
	}
	return sharedScope.TenantID, contractScopeFromShared(sharedScope), nil
}

func (w *SyncWorker) handleSkippedTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed parsedSyncObject, advanceCursor bool, now time.Time, reason string) *Error {
	truncated := truncateSyncError(reason)
	if _, err := tx.Exec(ctx, `
		UPDATE collab.sync_record
		SET status = 'skipped_stale', last_error = $1, blocked_on = NULL, updated_by = $2::uuid, updated_at = $3
		WHERE tenant_id = $4::uuid AND event_id = $5::uuid`,
		truncated, uuidArg(event.CreatedBy), now, uuidArg(event.TenantID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE collab.outbox
		SET status = 'sent', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1
		WHERE id = $3::uuid`,
		uuidArg(event.CreatedBy), now, uuidArg(work.outboxID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if advanceCursor {
		if aerr := upsertSyncCursorTx(ctx, tx, event, parsed, event.Seq, nil, false, now); aerr != nil {
			return aerr
		}
		if aerr := requeueBlockedByObjectTx(ctx, tx, event, parsed, now); aerr != nil {
			return aerr
		}
	}
	return nil
}

func updateMasterSyncFailedByEventTx(ctx context.Context, tx pgx.Tx, event SyncEventRow) *Error {
	prefix, rawID, ok := splitStream(event.Stream)
	if !ok {
		return nil
	}
	var masterTable string
	switch prefix {
	case "iteration":
		masterTable = "collab.iteration"
	case "release":
		masterTable = "collab.release"
	default:
		return nil
	}
	objectID, err := uuid.Parse(rawID)
	if err != nil {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE `+masterTable+` SET sync_status = 'failed'
		WHERE tenant_id = $1::uuid AND id = $2::uuid AND sync_event_id = $3::uuid`,
		uuidArg(event.TenantID), uuidArg(objectID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func insertSyncNoticeTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, now time.Time) *Error {
	if event.CreatedBy == uuid.Nil {
		return nil
	}
	scope := contractScopeFromShared(event.Scope)
	scopeKey, err := uuid.Parse(scope.ScopeKey())
	if err != nil {
		return ErrInternal()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collab.notice (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, event_id, user_id)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8::uuid, $9::uuid)
		ON CONFLICT (tenant_id, event_id, user_id) DO NOTHING`,
		uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(scopeKey),
		uuidArg(event.CreatedBy), now, uuidArg(event.ID), uuidArg(event.CreatedBy)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func (w *SyncWorker) updateProjectionFailureMarkerTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, sourceVersion int64, syncStatus string, now time.Time) *Error {
	if sourceVersion <= 0 {
		return nil
	}
	table := ""
	if parsed.ObjectType == "iteration" {
		table = "collab.execution_iteration_projection"
	} else if parsed.ObjectType == "release" {
		table = "collab.execution_release_projection"
	}
	if table == "" {
		return nil
	}
	if _, err := tx.Exec(ctx, `
		UPDATE `+table+`
		SET observed_source_version = GREATEST(observed_source_version, $1), sync_status = $2, updated_at = $3
		WHERE tenant_id = $4::uuid AND id = $5::uuid`,
		sourceVersion, syncStatus, now, uuidArg(event.TenantID), uuidArg(parsed.ObjectID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if syncStatus == SyncStatusFailed {
		masterTable := "collab.iteration"
		if parsed.ObjectType == "release" {
			masterTable = "collab.release"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE `+masterTable+` SET sync_status = 'failed'
			WHERE tenant_id = $1::uuid AND id = $2::uuid AND sync_event_id = $3::uuid`,
			uuidArg(event.TenantID), uuidArg(parsed.ObjectID), uuidArg(event.ID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
	}
	return nil
}

func (w *SyncWorker) handlePermanentFailureTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed *parsedSyncObject, reject *syncReject, now time.Time) *Error {
	reason := truncateSyncError(reject.Reason)
	if _, err := tx.Exec(ctx, `
		UPDATE collab.sync_record
		SET status = 'failed', last_error = $1, blocked_on = NULL, updated_by = $2::uuid, updated_at = $3
		WHERE tenant_id = $4::uuid AND event_id = $5::uuid`,
		reason, uuidArg(event.CreatedBy), now, uuidArg(event.TenantID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if _, err := tx.Exec(ctx, `UPDATE collab.outbox SET status = 'dead', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1 WHERE id = $3::uuid`,
		uuidArg(event.CreatedBy), now, uuidArg(work.outboxID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if parsed != nil {
		version := int64(0)
		if parsed.Iteration != nil {
			version = parsed.Iteration.SourceVersion
		} else if parsed.Release != nil {
			version = parsed.Release.SourceVersion
		}
		if aerr := w.updateProjectionFailureMarkerTx(ctx, tx, event, *parsed, version, SyncStatusFailed, now); aerr != nil {
			return aerr
		}
	} else if aerr := updateMasterSyncFailedByEventTx(ctx, tx, event); aerr != nil {
		return aerr
	}
	if aerr := insertSyncNoticeTx(ctx, tx, event, now); aerr != nil {
		return aerr
	}
	return nil
}

func (w *SyncWorker) handlePendingTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed parsedSyncObject, projExists bool, appliedVersion int64, now time.Time, staleReason string, blockedOn *uuid.UUID, reason string) *Error {
	exhausted := work.outboxAttempt >= syncMaxAttempts
	truncated := truncateSyncError(reason)
	recordReason := truncated
	status := SyncStatusPending
	if exhausted {
		status = SyncStatusFailed
		recordReason = truncateSyncError(fmt.Sprintf("quarantined after %d attempts: %s", work.outboxAttempt, truncated))
	}
	if _, err := tx.Exec(ctx, `
		UPDATE collab.sync_record
		SET status = $1, last_error = $2, blocked_on = $3::uuid, updated_by = $4::uuid, updated_at = $5
		WHERE tenant_id = $6::uuid AND event_id = $7::uuid`,
		status, recordReason, uuidPtrArg(blockedOn), uuidArg(event.CreatedBy), now, uuidArg(event.TenantID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if exhausted {
		if _, err := tx.Exec(ctx, `UPDATE collab.outbox SET status = 'dead', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1 WHERE id = $3::uuid`,
			uuidArg(event.CreatedBy), now, uuidArg(work.outboxID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := insertSyncNoticeTx(ctx, tx, event, now); aerr != nil {
			return aerr
		}
	} else {
		nextAt := now.Add(syncBackoffDelay(work.outboxAttempt))
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'pending', next_at = $1, lease = NULL, updated_by = $2::uuid, updated_at = $3, rev = rev + 1
			WHERE id = $4::uuid`,
			nextAt, uuidArg(event.CreatedBy), now, uuidArg(work.outboxID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
	}
	if aerr := requestMissingDeliveryTx(ctx, tx, event, staleReason, blockedOn, now); aerr != nil {
		return aerr
	}
	if aerr := w.upsertPendingProjectionTx(ctx, tx, event, parsed, projExists, appliedVersion, status, truncateSyncError(fmt.Sprintf("pending: %s", truncated)), staleReason, now); aerr != nil {
		return aerr
	}
	if exhausted {
		// Quarantining a pending delivery is a failure outcome: mirror it on the
		// matching master row, but only when this event is still the latest one
		// emitted for the object.
		if aerr := updateMasterSyncFailedByEventTx(ctx, tx, event); aerr != nil {
			return aerr
		}
	}
	return nil
}

// requestMissingDeliveryTx pulls an existing pending outbox delivery for the
// missing predecessor sequence (or missing parent release) forward to now so
// the worker actively requests the resend instead of waiting for a backoff.
// It never resurrects dead or leased rows; those remain under manual retry or
// active lease ownership.
func requestMissingDeliveryTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, staleReason string, blockedOn *uuid.UUID, now time.Time) *Error {
	if blockedOn == nil {
		return nil
	}
	switch staleReason {
	case SyncStaleMissingEvent:
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'pending', next_at = LEAST(next_at, $1), lease = NULL, updated_at = $1, rev = rev + 1
			WHERE tenant_id = $2::uuid AND event_id = $3::uuid AND destination = $4 AND status = 'pending'`,
			now, uuidArg(event.TenantID), uuidArg(*blockedOn), PlanningOutboxDestination); err != nil {
			return mapPeoplePGError(err, nil)
		}
	case SyncStaleMissingParent:
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox o
			SET status = 'pending', next_at = LEAST(o.next_at, $1), lease = NULL, updated_at = $1, rev = o.rev + 1
			FROM collab.event e
			WHERE e.id = o.event_id AND e.tenant_id = o.tenant_id
			  AND o.tenant_id = $2::uuid AND o.destination = $3 AND o.status = 'pending'
			  AND e.source = $4 AND e.stream = $5
			  AND e.seq = (SELECT MAX(e2.seq) FROM collab.event e2 WHERE e2.tenant_id = $2::uuid AND e2.source = $4 AND e2.stream = $5)`,
			now, uuidArg(event.TenantID), PlanningOutboxDestination, PlanningSourceDemand, "release:"+blockedOn.String()); err != nil {
			return mapPeoplePGError(err, nil)
		}
	}
	return nil
}

func syncErrorPtr(reason string) *string {
	return &reason
}

func (w *SyncWorker) upsertPendingProjectionTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, projExists bool, appliedVersion int64, syncStatus, reason, staleReason string, now time.Time) *Error {
	pendingEventID := event.ID
	if parsed.Iteration != nil {
		master := parsed.Iteration
		if !projExists {
			reqIDs := make([]string, 0, len(master.RequirementIDs))
			for _, id := range master.RequirementIDs {
				reqIDs = append(reqIDs, id.String())
			}
			reqJSON, err := json.Marshal(reqIDs)
			if err != nil {
				return ErrInternal()
			}
			if aerr := insertIterationPlaceholderTx(ctx, tx, event, parsed, master, string(reqJSON), syncStatus, staleReason, &pendingEventID, now); aerr != nil {
				return aerr
			}
			return nil
		}
		// A projection that never applied a version is still a placeholder;
		// keep its master columns aligned with the latest observed event while
		// preserving applied_* at zero. An applied projection is never
		// overwritten while a dependency is unresolved.
		if appliedVersion == 0 {
			reqIDs := make([]string, 0, len(master.RequirementIDs))
			for _, id := range master.RequirementIDs {
				reqIDs = append(reqIDs, id.String())
			}
			reqJSON, err := json.Marshal(reqIDs)
			if err != nil {
				return ErrInternal()
			}
			if _, err := tx.Exec(ctx, `
				UPDATE collab.execution_iteration_projection
				SET scope_kind = $1, workspace_id = $2::uuid, project_id = $3::uuid, scope_key = $4::uuid,
					rev = rev + 1, updated_by = $5::uuid, updated_at = $6,
					name = $7, goal = $8, requirement_ids = $9::jsonb, start_at = $10, end_at = $11, state = $12,
					source_version = $13, source_updated_at = $14, archived_at = $15,
					sync_status = $16, observed_source_version = GREATEST(observed_source_version, $13),
					stale_reason = $17, pending_event_id = $18::uuid
				WHERE tenant_id = $19::uuid AND id = $20::uuid`,
				string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
				uuidArg(event.CreatedBy), now, master.Name, master.Goal, string(reqJSON), master.StartAt, master.EndAt, master.State,
				master.SourceVersion, master.SourceUpdated, nullableTimeArg(master.ArchivedAt),
				syncStatus, staleReason, uuidArg(pendingEventID), uuidArg(event.TenantID), uuidArg(parsed.ObjectID)); err != nil {
				return mapPeoplePGError(err, nil)
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.execution_iteration_projection
			SET rev = rev + 1, updated_by = $1::uuid, updated_at = $2,
				observed_source_version = GREATEST(observed_source_version, $3), sync_status = $4,
				stale_reason = $5, pending_event_id = $6::uuid
			WHERE tenant_id = $7::uuid AND id = $8::uuid`,
			uuidArg(event.CreatedBy), now, master.SourceVersion, syncStatus, staleReason, uuidArg(pendingEventID), uuidArg(event.TenantID), uuidArg(parsed.ObjectID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	}
	if parsed.Release != nil {
		master := parsed.Release
		if !projExists {
			return insertReleasePlaceholderTx(ctx, tx, event, parsed, master, syncStatus, staleReason, &pendingEventID, now)
		}
		if appliedVersion == 0 {
			contentViews := make([]ReleaseContentView, 0, len(master.Content))
			for _, ref := range master.Content {
				contentViews = append(contentViews, ReleaseContentView{Kind: ref.Kind, ID: ref.ID.String()})
			}
			contentJSON, err := json.Marshal(contentViews)
			if err != nil {
				return ErrInternal()
			}
			if _, err := tx.Exec(ctx, `
				UPDATE collab.execution_release_projection
				SET scope_kind = $1, workspace_id = $2::uuid, project_id = $3::uuid, scope_key = $4::uuid,
					rev = rev + 1, updated_by = $5::uuid, updated_at = $6,
					number = $7, name = $8, kind = $9, parent_id = $10::uuid, main_branch = $11, target_branch = $12,
					must_merge = $13, content = $14::jsonb, state = $15, published_at = $16, closed_at = $17,
					source_version = $18, source_updated_at = $19, archived_at = $20,
					sync_status = $21, observed_source_version = GREATEST(observed_source_version, $18),
					stale_reason = $22, pending_event_id = $23::uuid
				WHERE tenant_id = $24::uuid AND id = $25::uuid`,
				string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
				uuidArg(event.CreatedBy), now, master.Number, master.Name, master.Kind, uuidPtrArg(master.ParentID), master.Main, master.Target,
				master.MustMerge, string(contentJSON), master.State, nullableTimeArg(master.PublishedAt), nullableTimeArg(master.ClosedAt),
				master.SourceVersion, master.SourceUpdated, nullableTimeArg(master.ArchivedAt),
				syncStatus, staleReason, uuidArg(pendingEventID), uuidArg(event.TenantID), uuidArg(parsed.ObjectID)); err != nil {
				return mapPeoplePGError(err, nil)
			}
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.execution_release_projection
			SET rev = rev + 1, updated_by = $1::uuid, updated_at = $2,
				observed_source_version = GREATEST(observed_source_version, $3), sync_status = $4,
				stale_reason = $5, pending_event_id = $6::uuid
			WHERE tenant_id = $7::uuid AND id = $8::uuid`,
			uuidArg(event.CreatedBy), now, master.SourceVersion, syncStatus, staleReason, uuidArg(pendingEventID), uuidArg(event.TenantID), uuidArg(parsed.ObjectID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
	}
	return nil
}

func insertIterationPlaceholderTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, master *parsedIterationMaster, reqJSON, syncStatus, staleReason string, pendingEventID *uuid.UUID, now time.Time) *Error {
	_, err := tx.Exec(ctx, `
		INSERT INTO collab.execution_iteration_projection (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
			name, goal, requirement_ids, start_at, end_at, state, source_version, source_updated_at, archived_at, sync_status,
			applied_source_version, applied_seq, observed_source_version, stale_reason, pending_event_id, local)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $7::uuid, $8, $8,
			$9, $10, $11::jsonb, $12, $13, $14, $15, $16, $17, $18,
			0, 0, $15, $19, $20::uuid, '{}'::jsonb)
		ON CONFLICT (tenant_id, id) DO NOTHING`,
		uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
		uuidArg(event.CreatedBy), now, master.Name, master.Goal, reqJSON, master.StartAt, master.EndAt, master.State, master.SourceVersion, master.SourceUpdated,
		nullableTimeArg(master.ArchivedAt), syncStatus, staleReason, uuidPtrArg(pendingEventID))
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func insertReleasePlaceholderTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, master *parsedReleaseMaster, syncStatus, staleReason string, pendingEventID *uuid.UUID, now time.Time) *Error {
	contentViews := make([]ReleaseContentView, 0, len(master.Content))
	for _, ref := range master.Content {
		contentViews = append(contentViews, ReleaseContentView{Kind: ref.Kind, ID: ref.ID.String()})
	}
	contentJSON, err := json.Marshal(contentViews)
	if err != nil {
		return ErrInternal()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collab.execution_release_projection (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
			number, name, kind, parent_id, main_branch, target_branch, must_merge, content, state, published_at, closed_at,
			source_version, source_updated_at, archived_at, sync_status, applied_source_version, applied_seq, observed_source_version,
			stale_reason, pending_event_id, local)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $7::uuid, $8, $8,
			$9, $10, $11, $12::uuid, $13, $14, $15, $16::jsonb, $17, $18, $19,
			$20, $21, $22, $23, 0, 0, $20, $24, $25::uuid, '{}'::jsonb)
		ON CONFLICT (tenant_id, id) DO NOTHING`,
		uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
		uuidArg(event.CreatedBy), now, master.Number, master.Name, master.Kind, uuidPtrArg(master.ParentID), master.Main, master.Target,
		master.MustMerge, string(contentJSON), master.State, nullableTimeArg(master.PublishedAt), nullableTimeArg(master.ClosedAt),
		master.SourceVersion, master.SourceUpdated, nullableTimeArg(master.ArchivedAt), syncStatus, staleReason, uuidPtrArg(pendingEventID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func (w *SyncWorker) applyProjectionTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed parsedSyncObject, baselineRefs []syncBaselineRef, now time.Time) *Error {
	if parsed.Iteration != nil {
		master := parsed.Iteration
		reqIDs := make([]string, 0, len(master.RequirementIDs))
		for _, id := range master.RequirementIDs {
			reqIDs = append(reqIDs, id.String())
		}
		reqJSON, err := json.Marshal(reqIDs)
		if err != nil {
			return ErrInternal()
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO collab.execution_iteration_projection (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
				name, goal, requirement_ids, start_at, end_at, state, source_version, source_updated_at, archived_at, sync_status,
				applied_source_version, applied_seq, observed_source_version, stale_reason, pending_event_id, local)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $7::uuid, $8, $8,
				$9, $10, $11::jsonb, $12, $13, $14, $15, $16, $17, 'success',
				$15, $18, $15, NULL, NULL, '{}'::jsonb)
			ON CONFLICT (tenant_id, id) DO UPDATE SET
				scope_kind = EXCLUDED.scope_kind, workspace_id = EXCLUDED.workspace_id, project_id = EXCLUDED.project_id, scope_key = EXCLUDED.scope_key,
				rev = collab.execution_iteration_projection.rev + 1, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at,
				name = EXCLUDED.name, goal = EXCLUDED.goal, requirement_ids = EXCLUDED.requirement_ids,
				start_at = EXCLUDED.start_at, end_at = EXCLUDED.end_at, state = EXCLUDED.state,
				source_version = EXCLUDED.source_version, source_updated_at = EXCLUDED.source_updated_at, archived_at = EXCLUDED.archived_at,
				sync_status = CASE WHEN GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'pending' ELSE 'success' END,
				applied_source_version = EXCLUDED.applied_source_version, applied_seq = EXCLUDED.applied_seq,
				observed_source_version = GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version),
				stale_reason = CASE WHEN GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'missing_event' ELSE NULL END,
				pending_event_id = CASE WHEN GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN collab.execution_iteration_projection.pending_event_id ELSE NULL END`,
			uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
			uuidArg(event.CreatedBy), now, master.Name, master.Goal, string(reqJSON), master.StartAt, master.EndAt, master.State, master.SourceVersion, master.SourceUpdated,
			nullableTimeArg(master.ArchivedAt), event.Seq); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := refreshIterationLocalStoryDataIfLinked(ctx, tx, event.TenantID.String(), parsed.ObjectID.String()); aerr != nil {
			return aerr
		}
	} else if parsed.Release != nil {
		master := parsed.Release
		contentViews := make([]ReleaseContentView, 0, len(master.Content))
		for _, ref := range master.Content {
			contentViews = append(contentViews, ReleaseContentView{Kind: ref.Kind, ID: ref.ID.String()})
		}
		contentJSON, err := json.Marshal(contentViews)
		if err != nil {
			return ErrInternal()
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO collab.execution_release_projection (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
				number, name, kind, parent_id, main_branch, target_branch, must_merge, content, state, published_at, closed_at,
				source_version, source_updated_at, archived_at, sync_status, applied_source_version, applied_seq, observed_source_version,
				stale_reason, pending_event_id, local)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $7::uuid, $8, $8,
				$9, $10, $11, $12::uuid, $13, $14, $15, $16::jsonb, $17, $18, $19,
				$20, $21, $22, 'success', $20, $23, $20, NULL, NULL, '{}'::jsonb)
			ON CONFLICT (tenant_id, id) DO UPDATE SET
				scope_kind = EXCLUDED.scope_kind, workspace_id = EXCLUDED.workspace_id, project_id = EXCLUDED.project_id, scope_key = EXCLUDED.scope_key,
				rev = collab.execution_release_projection.rev + 1, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at,
				number = EXCLUDED.number, name = EXCLUDED.name, kind = EXCLUDED.kind, parent_id = EXCLUDED.parent_id,
				main_branch = EXCLUDED.main_branch, target_branch = EXCLUDED.target_branch, must_merge = EXCLUDED.must_merge,
				content = EXCLUDED.content, state = EXCLUDED.state, published_at = EXCLUDED.published_at, closed_at = EXCLUDED.closed_at,
				source_version = EXCLUDED.source_version, source_updated_at = EXCLUDED.source_updated_at, archived_at = EXCLUDED.archived_at,
				sync_status = CASE WHEN GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'pending' ELSE 'success' END,
				applied_source_version = EXCLUDED.applied_source_version, applied_seq = EXCLUDED.applied_seq,
				observed_source_version = GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version),
				stale_reason = CASE WHEN GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'missing_event' ELSE NULL END,
				pending_event_id = CASE WHEN GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN collab.execution_release_projection.pending_event_id ELSE NULL END`,
			uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
			uuidArg(event.CreatedBy), now, master.Number, master.Name, master.Kind, uuidPtrArg(master.ParentID), master.Main, master.Target,
			master.MustMerge, string(contentJSON), master.State, nullableTimeArg(master.PublishedAt), nullableTimeArg(master.ClosedAt),
			master.SourceVersion, master.SourceUpdated, nullableTimeArg(master.ArchivedAt), event.Seq); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if aerr := refreshReleaseLocalStoryDataIfLinked(ctx, tx, event.TenantID.String(), parsed.ObjectID.String()); aerr != nil {
			return aerr
		}
	}
	scopeKey, err := uuid.Parse(contractScopeFromShared(event.Scope).ScopeKey())
	if err != nil {
		return ErrInternal()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collab.inbox_event (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, consumer, event_id)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1, $6::uuid, $6::uuid, $7, $7, $8, $9::uuid)
		ON CONFLICT (tenant_id, consumer, event_id) DO NOTHING`,
		uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(scopeKey),
		uuidArg(event.CreatedBy), now, SyncConsumerExecution, uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE collab.sync_record
		SET status = 'success', last_error = NULL, blocked_on = NULL, synced_at = COALESCE(synced_at, $1),
			updated_by = $2::uuid, updated_at = $1
		WHERE tenant_id = $3::uuid AND event_id = $4::uuid`,
		now, uuidArg(event.CreatedBy), uuidArg(event.TenantID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE collab.outbox
		SET status = 'sent', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1
		WHERE id = $3::uuid`,
		uuidArg(event.CreatedBy), now, uuidArg(work.outboxID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	masterTable := "collab.iteration"
	if parsed.ObjectType == "release" {
		masterTable = "collab.release"
	}
	if _, err := tx.Exec(ctx, `
		UPDATE `+masterTable+`
		SET sync_status = 'success', synced_at = COALESCE(synced_at, $1)
		WHERE tenant_id = $2::uuid AND id = $3::uuid AND sync_event_id = $4::uuid`,
		now, uuidArg(event.TenantID), uuidArg(parsed.ObjectID), uuidArg(event.ID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	var cursorData []byte
	if parsed.Iteration != nil {
		refs := baselineRefs
		if refs == nil {
			refs = []syncBaselineRef{}
		}
		cursorData, err = json.Marshal(syncCursorData{BaselineRefs: refs})
		if err != nil {
			return ErrInternal()
		}
	}
	if aerr := upsertSyncCursorTx(ctx, tx, event, parsed, event.Seq, cursorData, true, now); aerr != nil {
		return aerr
	}
	return requeueBlockedByObjectTx(ctx, tx, event, parsed, now)
}

func upsertSyncCursorTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, seq int64, data []byte, updateData bool, now time.Time) *Error {
	if len(data) == 0 {
		data = []byte("{}")
	}
	actor := event.CreatedBy
	if actor == uuid.Nil {
		actor = event.TenantID
	}
	scopeKey, err := uuid.Parse(contractScopeFromShared(event.Scope).ScopeKey())
	if err != nil {
		return ErrInternal()
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO collab.projection (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, source, id_ref, last_seq, data)
		VALUES (gen_random_uuid(), $1::uuid, $2, $3::uuid, $4::uuid, $5::uuid, 1,
			$6::uuid, $6::uuid, $7, $7, $8, $9::uuid, $10, $11::jsonb)
		ON CONFLICT (tenant_id, source, id_ref) DO UPDATE SET
			scope_kind = EXCLUDED.scope_kind, workspace_id = EXCLUDED.workspace_id, project_id = EXCLUDED.project_id, scope_key = EXCLUDED.scope_key,
			rev = collab.projection.rev + 1, updated_by = EXCLUDED.updated_by, updated_at = EXCLUDED.updated_at,
			last_seq = GREATEST(collab.projection.last_seq, EXCLUDED.last_seq),
			data = CASE WHEN $12 THEN EXCLUDED.data ELSE collab.projection.data END`,
		uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(scopeKey),
		uuidArg(actor), now, syncCursorSource(parsed.ObjectType), uuidArg(parsed.ObjectID), seq, string(data), updateData); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func requeueBlockedByObjectTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject, now time.Time) *Error {
	// Requeue pending records blocked on the applied/acknowledged event or its
	// object ID so dependencies resolve without waiting for the backoff window.
	if _, err := tx.Exec(ctx, `
		UPDATE collab.outbox o
		SET status = 'pending', next_at = LEAST(o.next_at, $1), lease = NULL, updated_at = $1, rev = o.rev + 1
		FROM collab.sync_record sr
		WHERE o.tenant_id = sr.tenant_id AND o.event_id = sr.event_id AND o.destination = $2
		  AND sr.tenant_id = $3::uuid AND sr.status = 'pending' AND sr.event_id <> $4::uuid
		  AND (sr.blocked_on = $5::uuid OR sr.blocked_on = $4::uuid)
		  AND o.status = 'pending'`,
		now, PlanningOutboxDestination, uuidArg(event.TenantID), uuidArg(event.ID), uuidArg(parsed.ObjectID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE collab.sync_record
		SET blocked_on = NULL, updated_at = $1
		WHERE tenant_id = $2::uuid AND status = 'pending' AND event_id <> $3::uuid
		  AND (blocked_on = $4::uuid OR blocked_on = $3::uuid)`,
		now, uuidArg(event.TenantID), uuidArg(event.ID), uuidArg(parsed.ObjectID)); err != nil {
		return mapPeoplePGError(err, nil)
	}
	return nil
}

func (w *SyncWorker) recordTransientFailure(ctx context.Context, work syncWorkItem, event *SyncEventRow, now time.Time, reason string) *Error {
	truncated := truncateSyncError(reason)
	exhausted := work.outboxAttempt >= syncMaxAttempts
	recordReason := truncated
	if exhausted {
		recordReason = truncateSyncError(fmt.Sprintf("quarantined after %d attempts: %s", work.outboxAttempt, truncated))
	}
	var parsed *parsedSyncObject
	if event != nil {
		if p, reject := parsePlanningSyncEvent(*event); reject == nil {
			parsed = &p
		}
	}
	aerr := pgSyncWithTx(ctx, w.store.db, func(tx pgx.Tx) *Error {
		held, holdErr := w.claimHeldTx(ctx, tx, work)
		if holdErr != nil {
			return mapPeoplePGError(holdErr, nil)
		}
		if !held {
			// A newer worker reclaimed the expired lease; the stale holder must
			// not rewrite sync state, requeue the outbox, or emit a notice.
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.sync_record
			SET status = 'failed', last_error = $1, updated_by = $2::uuid, updated_at = $3
			WHERE tenant_id = $4::uuid AND event_id = $5::uuid`,
			recordReason, uuidArg(work.createdBy), now, uuidArg(work.tenantID), uuidArg(work.eventID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if exhausted {
			if _, err := tx.Exec(ctx, `UPDATE collab.outbox SET status = 'dead', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1 WHERE id = $3::uuid`,
				uuidArg(work.createdBy), now, uuidArg(work.outboxID)); err != nil {
				return mapPeoplePGError(err, nil)
			}
		} else {
			nextAt := now.Add(syncBackoffDelay(work.outboxAttempt))
			if _, err := tx.Exec(ctx, `
				UPDATE collab.outbox
				SET status = 'pending', next_at = $1, lease = NULL, updated_by = $2::uuid, updated_at = $3, rev = rev + 1
				WHERE id = $4::uuid`,
				nextAt, uuidArg(work.createdBy), now, uuidArg(work.outboxID)); err != nil {
				return mapPeoplePGError(err, nil)
			}
		}
		if event != nil && parsed != nil {
			version := int64(0)
			if parsed.Iteration != nil {
				version = parsed.Iteration.SourceVersion
			} else if parsed.Release != nil {
				version = parsed.Release.SourceVersion
			}
			projStatus := SyncStatusPending
			if exhausted {
				projStatus = SyncStatusFailed
			}
			if aerr := w.updateProjectionFailureMarkerTx(ctx, tx, *event, *parsed, version, projStatus, now); aerr != nil {
				return aerr
			}
		}
		if exhausted && event != nil {
			if aerr := insertSyncNoticeTx(ctx, tx, *event, now); aerr != nil {
				return aerr
			}
		}
		return nil
	})
	return aerr
}

func (w *SyncWorker) recordAppliedAudit(ctx context.Context, event SyncEventRow, parsed *parsedSyncObject, baselineRefs []syncBaselineRef) {
	if w.audit == nil {
		return
	}
	scope := contractScopeFromShared(event.Scope)
	objectType := ""
	objectID := ""
	sourceVersion := int64(0)
	if parsed != nil {
		objectType = parsed.ObjectType
		objectID = parsed.ObjectID.String()
		sourceVersion = parsed.SourceVersion
	}
	metadata := map[string]any{
		"event_id":       event.ID.String(),
		"object_type":    objectType,
		"object_id":      objectID,
		"source_version": sourceVersion,
	}
	if len(baselineRefs) > 0 {
		refs := make([]map[string]any, 0, len(baselineRefs))
		for _, ref := range baselineRefs {
			refs = append(refs, map[string]any{
				"requirement_id": ref.RequirementID,
				"baseline_id":    ref.BaselineID,
				"baseline_no":    ref.BaselineNo,
				"baseline_rev":   ref.BaselineRev,
			})
		}
		metadata["baseline_refs"] = refs
	}
	rec := AuditRecord{
		OccurredAt: w.nowTime(),
		TenantID:   event.TenantID.String(),
		Category:   AuditCategoryCollab,
		Action:     "sync.consume",
		ActorType:  "system",
		TargetType: "sync_record",
		TargetID:   event.ID.String(),
		Result:     "success",
		RequestID:  event.TraceID,
		Metadata:   metadata,
	}
	if workspace := scope.WorkspaceID; workspace != "" {
		rec.WorkspaceID = workspace
	}
	if project := scope.ProjectID; project != "" {
		rec.ProjectID = project
	}
	w.audit.Record(ctx, rec)
}

func (w *SyncWorker) recordRejectionAudit(ctx context.Context, event SyncEventRow, parsed *parsedSyncObject, reject *syncReject) {
	if w.audit == nil || reject == nil {
		return
	}
	scope := contractScopeFromShared(event.Scope)
	objectType := ""
	objectID := ""
	sourceVersion := int64(0)
	if parsed != nil {
		objectType = parsed.ObjectType
		objectID = parsed.ObjectID.String()
		sourceVersion = parsed.SourceVersion
	}
	if objectType == "" {
		if prefix, rawID, ok := splitStream(event.Stream); ok {
			objectType = prefix
			objectID = rawID
		}
	}
	metadata := map[string]any{
		"event_id":       event.ID.String(),
		"reason":         reject.Reason,
		"object_type":    objectType,
		"object_id":      objectID,
		"source_version": sourceVersion,
	}
	if reject.CrossTenant {
		metadata["cross_tenant"] = true
	}
	if reject.ScopeMismatch {
		metadata["scope_mismatch"] = true
	}
	rec := AuditRecord{
		OccurredAt: w.nowTime(),
		TenantID:   event.TenantID.String(),
		Category:   AuditCategoryCollab,
		Action:     "sync.consume",
		ActorType:  "system",
		TargetType: "sync_record",
		TargetID:   event.ID.String(),
		Result:     "denied",
		ReasonCode: reject.ReasonCode,
		RequestID:  event.TraceID,
		Metadata:   metadata,
	}
	if workspace := scope.WorkspaceID; workspace != "" {
		rec.WorkspaceID = workspace
	}
	if project := scope.ProjectID; project != "" {
		rec.ProjectID = project
	}
	w.audit.Record(ctx, rec)
}

func splitStream(stream string) (string, string, bool) {
	for i := 0; i < len(stream); i++ {
		if stream[i] == ':' {
			return stream[:i], stream[i+1:], true
		}
	}
	return "", "", false
}
