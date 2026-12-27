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
	createdBy     uuid.UUID
}

type syncProcessOutcome struct {
	event     *SyncEventRow
	parsed    *parsedSyncObject
	reject    *syncReject
	applied   bool
	skipped   bool
	pending   bool
	auditFail bool
}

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
			SELECT o.id::text, o.tenant_id::text, o.event_id::text, o.attempt, sr.created_by::text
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
		)
		if err := row.Scan(&outboxID, &tenantID, &eventID, &attempt, &createdBy); err != nil {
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
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'leased', lease = $1, attempt = $2, updated_by = $3::uuid, updated_at = $4, rev = rev + 1
			WHERE id = $5::uuid`,
			now.Add(w.LeaseDuration), nextAttempt, uuidArg(creatorUUID), now, uuidArg(outboxUUID)); err != nil {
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
		work = syncWorkItem{outboxID: outboxUUID, tenantID: tenantUUID, eventID: eventUUID, outboxAttempt: nextAttempt, createdBy: creatorUUID}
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
		if failErr := w.recordTransientFailure(ctx, work, &event, now, procErr.Error()); failErr != nil {
			return true, failErr
		}
		return true, nil
	}
	if outcome.auditFail {
		w.recordRejectionAudit(ctx, *outcome.event, outcome.parsed, outcome.reject)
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
	var duplicate bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid)`,
		uuidArg(event.TenantID), SyncConsumerExecution, uuidArg(event.ID)).Scan(&duplicate); err != nil {
		return syncProcessOutcome{}, err
	}
	if duplicate {
		if aerr := w.handleSkippedTx(ctx, tx, work, event, now, "duplicate event delivery acknowledged without overwrite"); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{skipped: true}, nil
	}

	projExists, appliedVersion, appliedSeq, _, err := w.lockProjectionTx(ctx, tx, event.TenantID, parsed)
	if err != nil {
		return syncProcessOutcome{}, err
	}
	if projExists && (parsed.SourceVersion <= appliedVersion || event.Seq <= appliedSeq) {
		reason := fmt.Sprintf("stale event skipped: source_version %d (applied %d), seq %d (applied %d)",
			parsed.SourceVersion, appliedVersion, event.Seq, appliedSeq)
		if aerr := w.handleSkippedTx(ctx, tx, work, event, now, reason); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{skipped: true}, nil
	}

	if reject := w.validateReferencesTx(ctx, tx, event, parsed); reject != nil {
		if aerr := w.handlePermanentFailureTx(ctx, tx, work, event, &parsed, reject, now); aerr != nil {
			return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
		}
		return syncProcessOutcome{reject: reject, auditFail: true, parsed: &parsed}, nil
	}

	// Sequence gap: all lower seq values must be applied first.
	if event.Seq > appliedSeq+1 {
		missingSeq := appliedSeq + 1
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
		if aerr := w.handlePendingTx(ctx, tx, work, event, parsed, projExists, appliedVersion, now, SyncStaleMissingEvent, blockedOn, reason); aerr != nil {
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
			if aerr := w.handlePendingTx(ctx, tx, work, event, parsed, projExists, appliedVersion, now, SyncStaleMissingParent, &blockedOn, reason); aerr != nil {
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
	if aerr := w.applyProjectionTx(ctx, tx, work, event, parsed, now); aerr != nil {
		return syncProcessOutcome{}, fmt.Errorf("%s", aerr.Message)
	}
	return syncProcessOutcome{applied: true}, nil
}

func (w *SyncWorker) lockProjectionTx(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, parsed parsedSyncObject) (bool, int64, int64, int64, error) {
	if parsed.ObjectType == "iteration" {
		var appliedVersion, appliedSeq, observed int64
		err := tx.QueryRow(ctx, `SELECT applied_source_version, applied_seq, observed_source_version FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`,
			uuidArg(tenantID), uuidArg(parsed.ObjectID)).Scan(&appliedVersion, &appliedSeq, &observed)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, 0, 0, 0, nil
		}
		if err != nil {
			return false, 0, 0, 0, err
		}
		return true, appliedVersion, appliedSeq, observed, nil
	}
	var appliedVersion, appliedSeq, observed int64
	err := tx.QueryRow(ctx, `SELECT applied_source_version, applied_seq, observed_source_version FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`,
		uuidArg(tenantID), uuidArg(parsed.ObjectID)).Scan(&appliedVersion, &appliedSeq, &observed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, 0, 0, 0, nil
	}
	if err != nil {
		return false, 0, 0, 0, err
	}
	return true, appliedVersion, appliedSeq, observed, nil
}

func (w *SyncWorker) validateReferencesTx(ctx context.Context, tx pgx.Tx, event SyncEventRow, parsed parsedSyncObject) *syncReject {
	eventScope := contractScopeFromShared(event.Scope)
	if parsed.Iteration != nil {
		for _, reqID := range parsed.Iteration.RequirementIDs {
			refTenant, refScope, err := loadReferenceScopeTx(ctx, tx, "collab.requirement", reqID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return rejectInvalid("requirement reference not found")
				}
				return rejectInvalid("requirement reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return &syncReject{Reason: "requirement reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return &syncReject{Reason: "requirement reference scope is not covered by iteration scope", ReasonCode: CodeDenied, ScopeMismatch: true}
			}
		}
	}
	if parsed.Release != nil {
		if parsed.Release.ParentID != nil {
			refTenant, refScope, err := loadReferenceScopeTx(ctx, tx, "collab.release", *parsed.Release.ParentID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return rejectInvalid("parent release reference not found")
				}
				return rejectInvalid("parent release reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return &syncReject{Reason: "parent release reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return &syncReject{Reason: "parent release reference scope is not covered by release scope", ReasonCode: CodeDenied, ScopeMismatch: true}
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
				// No phase-1 collab table owns these references; structural
				// validation above still guarantees UUID shape and uniqueness.
				continue
			default:
				return rejectInvalid("release content reference kind is unsupported")
			}
			refTenant, refScope, err := loadReferenceScopeTx(ctx, tx, table, ref.ID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return rejectInvalid(ref.Kind + " reference not found")
				}
				return rejectInvalid(ref.Kind + " reference could not be loaded")
			}
			if refTenant != event.TenantID {
				return &syncReject{Reason: ref.Kind + " reference tenant mismatch", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
			}
			if ValidateAssociationScopes(eventScope, refScope) != nil {
				return &syncReject{Reason: ref.Kind + " reference scope is not covered by release scope", ReasonCode: CodeDenied, ScopeMismatch: true}
			}
		}
	}
	return nil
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

func (w *SyncWorker) handleSkippedTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, now time.Time, reason string) *Error {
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
	if aerr := w.upsertPendingProjectionTx(ctx, tx, event, parsed, projExists, appliedVersion, status, truncateSyncError(fmt.Sprintf("pending: %s", truncated)), staleReason, now); aerr != nil {
		return aerr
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

func (w *SyncWorker) applyProjectionTx(ctx context.Context, tx pgx.Tx, work syncWorkItem, event SyncEventRow, parsed parsedSyncObject, now time.Time) *Error {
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
				sync_status = 'success', applied_source_version = EXCLUDED.applied_source_version, applied_seq = EXCLUDED.applied_seq,
				observed_source_version = GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version),
				stale_reason = CASE WHEN GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'missing_event' ELSE NULL END,
				pending_event_id = CASE WHEN GREATEST(collab.execution_iteration_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN collab.execution_iteration_projection.pending_event_id ELSE NULL END`,
			uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
			uuidArg(event.CreatedBy), now, master.Name, master.Goal, string(reqJSON), master.StartAt, master.EndAt, master.State, master.SourceVersion, master.SourceUpdated,
			nullableTimeArg(master.ArchivedAt), event.Seq); err != nil {
			return mapPeoplePGError(err, nil)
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
				sync_status = 'success', applied_source_version = EXCLUDED.applied_source_version, applied_seq = EXCLUDED.applied_seq,
				observed_source_version = GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version),
				stale_reason = CASE WHEN GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN 'missing_event' ELSE NULL END,
				pending_event_id = CASE WHEN GREATEST(collab.execution_release_projection.observed_source_version, EXCLUDED.observed_source_version) > EXCLUDED.source_version THEN collab.execution_release_projection.pending_event_id ELSE NULL END`,
			uuidArg(parsed.ObjectID), uuidArg(event.TenantID), string(event.Scope.Kind), uuidPtrArg(event.Scope.WorkspaceID), uuidPtrArg(event.Scope.ProjectID), uuidArg(event.Scope.ScopeKey),
			uuidArg(event.CreatedBy), now, master.Number, master.Name, master.Kind, uuidPtrArg(master.ParentID), master.Main, master.Target,
			master.MustMerge, string(contentJSON), master.State, nullableTimeArg(master.PublishedAt), nullableTimeArg(master.ClosedAt),
			master.SourceVersion, master.SourceUpdated, nullableTimeArg(master.ArchivedAt), event.Seq); err != nil {
			return mapPeoplePGError(err, nil)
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
	// Requeue pending records blocked on the applied object event or its object
	// ID so dependencies resolve without waiting for the full backoff window.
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
