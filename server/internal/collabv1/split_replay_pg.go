package collabv1

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// PGSplitReplayStore is the PostgreSQL-backed split.confirm outbox consumer
// state store. It uses collab.outbox, collab.inbox_event and collab.event so
// event-ID dedupe, lease takeover and replay reuse the shared durable tables.
type PGSplitReplayStore struct {
	db PGExecutor
	tx PGTxBeginner
}

// NewPGSplitReplayStore creates a PostgreSQL split replay store.
func NewPGSplitReplayStore(db PGExecutor, tx PGTxBeginner) *PGSplitReplayStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGSplitReplayStore{db: db, tx: bindTxStarter(tx)}
}

func (s *PGSplitReplayStore) withTx(ctx context.Context, fn func(pgx.Tx) *Error) *Error {
	if s == nil || s.tx == nil {
		return ErrInternal()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil || tx == nil {
		return ErrInternal()
	}
	if aerr := fn(tx); aerr != nil {
		_ = tx.Rollback(ctx)
		return aerr
	}
	if err := tx.Commit(ctx); err != nil {
		return ErrInternal()
	}
	return nil
}

func (s *PGSplitReplayStore) ClaimSplitReplay(ctx context.Context, now time.Time, lease time.Duration, tenantFilter string) (SplitReplayWork, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitReplayWork{}, false, ErrInternal()
	}
	if lease <= 0 {
		lease = SplitReplayDefaultLease
	}
	now = now.UTC()
	var work SplitReplayWork
	claimed := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		var (
			outboxID, tenantID, eventID                 string
			scopeKind, workspaceID, projectID, scopeKey string
			createdBy                                   string
			attempt                                     int
			rev                                         int64
		)
		err := tx.QueryRow(ctx, `
			SELECT o.id::text, o.tenant_id::text, o.event_id::text, o.attempt, o.rev,
			       o.scope_kind, COALESCE(o.workspace_id::text, ''), COALESCE(o.project_id::text, ''), o.scope_key::text,
			       o.created_by::text
			FROM collab.outbox o
			WHERE o.destination = $1
			  AND ($3::text = '' OR o.tenant_id::text = $3::text)
			  AND ((o.status = 'pending' AND o.next_at <= $2)
			    OR (o.status = 'leased' AND o.lease IS NOT NULL AND o.lease <= $2))
			ORDER BY o.next_at ASC, o.id ASC
			LIMIT 1
			FOR UPDATE OF o SKIP LOCKED`, SplitReplayConsumer, now, tenantFilter).Scan(
			&outboxID, &tenantID, &eventID, &attempt, &rev,
			&scopeKind, &workspaceID, &projectID, &scopeKey, &createdBy,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return ErrInternal()
		}
		sharedScope, scopeErr := scannedSharedScope(tenantID, scopeKind, workspaceID, projectID, scopeKey)
		if scopeErr != nil {
			return ErrInternal()
		}
		creator, parseErr := uuid.Parse(createdBy)
		if parseErr != nil {
			return ErrInternal()
		}
		nextAttempt := attempt + 1
		nextRev := rev + 1
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'leased', lease = $1, attempt = $2, updated_by = $3::uuid, updated_at = $4, rev = $5
			WHERE id = $6::uuid AND tenant_id = $7::uuid`,
			now.Add(lease), nextAttempt, creator.String(), now, nextRev, outboxID, tenantID); err != nil {
			return ErrInternal()
		}
		work = SplitReplayWork{
			OutboxID:  outboxID,
			TenantID:  tenantID,
			EventID:   eventID,
			Attempt:   nextAttempt,
			Rev:       nextRev,
			Scope:     contractScopeFromShared(sharedScope),
			CreatedBy: creator.String(),
		}
		claimed = true
		return nil
	})
	if aerr != nil {
		return SplitReplayWork{}, false, aerr
	}
	return work, claimed, nil
}

func (s *PGSplitReplayStore) LoadSplitReplayEvent(ctx context.Context, tenantID, eventID string) (SplitReplayEvent, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitReplayEvent{}, false, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(eventID) {
		return SplitReplayEvent{}, false, nil
	}
	row := s.db.QueryRow(ctx, `
		SELECT e.id::text, e.tenant_id::text, e.scope_kind, COALESCE(e.workspace_id::text, ''), COALESCE(e.project_id::text, ''), e.scope_key::text,
		       e.stream, e.type, e.source, COALESCE(e.refs, '{}'::jsonb), COALESCE(e.payload, '{}'::jsonb), e.at, e.created_by::text,
		       o.status, o.attempt, o.rev, o.next_at, o.lease
		FROM collab.event e
		JOIN collab.outbox o
		  ON o.tenant_id = e.tenant_id AND o.event_id = e.id AND o.destination = $3
		WHERE e.tenant_id = $1::uuid AND e.id = $2::uuid`, tenantID, eventID, SplitReplayConsumer)
	var (
		ev                                                      SplitReplayEvent
		id, tenant, scopeKind, workspaceID, projectID, scopeKey string
		createdBy                                               string
		refsRaw, payloadRaw                                     []byte
		at, nextAt                                              time.Time
		lease                                                   pgtype.Timestamptz
	)
	if err := row.Scan(
		&id, &tenant, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&ev.Stream, &ev.Type, &ev.Source, &refsRaw, &payloadRaw, &at, &createdBy,
		&ev.OutboxStatus, &ev.OutboxAttempt, &ev.OutboxRev, &nextAt, &lease,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SplitReplayEvent{}, false, nil
		}
		return SplitReplayEvent{}, false, ErrInternal()
	}
	sharedScope, scopeErr := scannedSharedScope(tenant, scopeKind, workspaceID, projectID, scopeKey)
	if scopeErr != nil {
		return SplitReplayEvent{}, false, ErrInternal()
	}
	ev.EventID = id
	ev.TenantID = tenant
	ev.Scope = contractScopeFromShared(sharedScope)
	ev.Refs = decodeSplitReplayMap(refsRaw)
	ev.Payload = decodeSplitReplayMap(payloadRaw)
	ev.CreatedBy = createdBy
	ev.At = at.UTC()
	ev.NextAt = nextAt.UTC()
	if lease.Valid {
		t := lease.Time.UTC()
		ev.Lease = &t
	}
	return ev, true, nil
}

func (s *PGSplitReplayStore) MarkSplitReplaySent(ctx context.Context, work SplitReplayWork, now time.Time) (bool, bool, *Error) {
	if s == nil || s.db == nil {
		return false, false, ErrInternal()
	}
	now = now.UTC()
	applied := false
	duplicate := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		held, holdErr := splitReplayClaimHeld(ctx, tx, work)
		if holdErr != nil {
			return holdErr
		}
		if !held {
			return nil
		}
		lockKey := work.TenantID + "|" + SplitReplayConsumer + "|" + work.EventID
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return ErrInternal()
		}
		ws, proj := splitReplayNullableScope(work.Scope)
		scopeKey := work.Scope.ScopeKey()
		creator := work.CreatedBy
		if !ValidUUID(creator) {
			creator = uuid.Nil.String()
		}
		var inboxID string
		err := tx.QueryRow(ctx, `
			INSERT INTO collab.inbox_event (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
				rev, created_by, updated_by, created_at, updated_at, consumer, event_id
			) VALUES (
				$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid,
				1, $7::uuid, $7::uuid, $8, $8, $9::text, $10::uuid
			)
			ON CONFLICT (tenant_id, consumer, event_id) DO NOTHING
			RETURNING id::text`,
			uuid.NewString(), work.TenantID, string(work.Scope.Kind), ws, proj, scopeKey,
			creator, now, SplitReplayConsumer, work.EventID).Scan(&inboxID)
		switch {
		case err == nil:
			duplicate = false
		case errors.Is(err, pgx.ErrNoRows):
			duplicate = true
		default:
			return ErrInternal()
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'sent', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1
			WHERE id = $3::uuid AND tenant_id = $4::uuid`,
			creator, now, work.OutboxID, work.TenantID); err != nil {
			return ErrInternal()
		}
		applied = true
		return nil
	})
	if aerr != nil {
		return false, false, aerr
	}
	return applied, duplicate, nil
}

func splitReplayClaimHeld(ctx context.Context, tx pgx.Tx, work SplitReplayWork) (bool, *Error) {
	var status string
	var attempt int
	var rev int64
	err := tx.QueryRow(ctx, `SELECT status, attempt, rev FROM collab.outbox WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
		work.OutboxID, work.TenantID).Scan(&status, &attempt, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, ErrInternal()
	}
	return status == "leased" && attempt == work.Attempt && rev == work.Rev, nil
}

func splitReplayNullableScope(scope Scope) (*string, *string) {
	var ws, proj *string
	if scope.WorkspaceID != "" {
		v := scope.WorkspaceID
		ws = &v
	}
	if scope.ProjectID != "" {
		v := scope.ProjectID
		proj = &v
	}
	return ws, proj
}

func (s *PGSplitReplayStore) FailSplitReplay(ctx context.Context, work SplitReplayWork, now time.Time, failure SplitReplayFailure, permanent bool) (bool, bool, *Error) {
	if s == nil || s.db == nil {
		return false, false, ErrInternal()
	}
	now = now.UTC()
	applied := false
	dead := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		held, holdErr := splitReplayClaimHeld(ctx, tx, work)
		if holdErr != nil {
			return holdErr
		}
		if !held {
			return nil
		}
		delay := SplitReplayRetryDelay(work.Attempt)
		dead = permanent || delay <= 0 || work.Attempt >= SplitReplayMaxAttempts
		creator := work.CreatedBy
		if !ValidUUID(creator) {
			creator = uuid.Nil.String()
		}
		deadRev := work.Rev + 1
		if dead {
			if _, err := tx.Exec(ctx, `
				UPDATE collab.outbox
				SET status = 'dead', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1
				WHERE id = $3::uuid AND tenant_id = $4::uuid`,
				creator, now, work.OutboxID, work.TenantID); err != nil {
				return ErrInternal()
			}
			// Persist the notification intent atomically with the dead
			// transition. The original split.confirmed event is the outbox
			// reference (the append-only event table cannot lose it); a truly
			// missing event cannot be referenced and is reported directly by
			// the worker as non-retryable.
			var eventExists bool
			if err := tx.QueryRow(ctx, `
				SELECT EXISTS(SELECT 1 FROM collab.event WHERE tenant_id = $1::uuid AND id = $2::uuid)`,
				work.TenantID, work.EventID).Scan(&eventExists); err != nil {
				return ErrInternal()
			}
			if eventExists {
				attempt := failure.Attempt
				if attempt <= 0 {
					attempt = work.Attempt
				}
				reason := strings.TrimSpace(failure.Reason)
				if reason == "" {
					reason = SplitReplayFailureReason
				}
				destination := splitReplayNoticeDestination(attempt, deadRev, reason)
				ws, proj := splitReplayNullableScope(work.Scope)
				scopeKey := work.Scope.ScopeKey()
				if _, err := tx.Exec(ctx, `
					INSERT INTO collab.outbox (
						id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
						rev, created_by, updated_by, created_at, updated_at,
						event_id, destination, attempt, next_at, lease, status
					) VALUES (
						$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid,
						1, $7::uuid, $7::uuid, $8, $8,
						$9::uuid, $10::text, 0, $8, NULL, 'pending'
					)
					ON CONFLICT (tenant_id, event_id, destination) DO NOTHING`,
					uuid.NewString(), work.TenantID, string(work.Scope.Kind), ws, proj, scopeKey,
					creator, now, work.EventID, destination); err != nil {
					return ErrInternal()
				}
			}
		} else {
			if _, err := tx.Exec(ctx, `
				UPDATE collab.outbox
				SET status = 'pending', next_at = $1, lease = NULL, updated_by = $2::uuid, updated_at = $3, rev = rev + 1
				WHERE id = $4::uuid AND tenant_id = $5::uuid`,
				now.Add(delay), creator, now, work.OutboxID, work.TenantID); err != nil {
				return ErrInternal()
			}
		}
		applied = true
		return nil
	})
	if aerr != nil {
		return false, false, aerr
	}
	return applied, dead, nil
}

func (s *PGSplitReplayStore) ClaimSplitReplayNotice(ctx context.Context, now time.Time, lease time.Duration, tenantFilter string) (SplitReplayFailureNotice, bool, *Error) {
	if s == nil || s.db == nil {
		return SplitReplayFailureNotice{}, false, ErrInternal()
	}
	if lease <= 0 {
		lease = SplitReplayDefaultLease
	}
	now = now.UTC()
	var work SplitReplayFailureNotice
	claimed := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		var (
			outboxID, tenantID, eventID, destination    string
			scopeKind, workspaceID, projectID, scopeKey string
			createdBy                                   string
			attempt                                     int
			rev                                         int64
		)
		err := tx.QueryRow(ctx, `
			SELECT o.id::text, o.tenant_id::text, o.event_id::text, o.destination, o.attempt, o.rev,
			       o.scope_kind, COALESCE(o.workspace_id::text, ''), COALESCE(o.project_id::text, ''), o.scope_key::text,
			       o.created_by::text
			FROM collab.outbox o
			WHERE o.destination LIKE $1
			  AND ($3::text = '' OR o.tenant_id::text = $3::text)
			  AND ((o.status = 'pending' AND o.next_at <= $2)
			    OR (o.status = 'leased' AND o.lease IS NOT NULL AND o.lease <= $2))
			ORDER BY o.next_at ASC, o.id ASC
			LIMIT 1
			FOR UPDATE OF o SKIP LOCKED`, SplitReplayFailureNoticePrefix+"%", now, tenantFilter).Scan(
			&outboxID, &tenantID, &eventID, &destination, &attempt, &rev,
			&scopeKind, &workspaceID, &projectID, &scopeKey, &createdBy,
		)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return ErrInternal()
		}
		sharedScope, scopeErr := scannedSharedScope(tenantID, scopeKind, workspaceID, projectID, scopeKey)
		if scopeErr != nil {
			return ErrInternal()
		}
		creator, parseErr := uuid.Parse(createdBy)
		if parseErr != nil {
			return ErrInternal()
		}
		nextAttempt := attempt + 1
		nextRev := rev + 1
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'leased', lease = $1, attempt = $2, updated_by = $3::uuid, updated_at = $4, rev = $5
			WHERE id = $6::uuid AND tenant_id = $7::uuid`,
			now.Add(lease), nextAttempt, creator.String(), now, nextRev, outboxID, tenantID); err != nil {
			return ErrInternal()
		}
		work = SplitReplayFailureNotice{
			OutboxID: outboxID, TenantID: tenantID, EventID: eventID, Destination: destination,
			Attempt: nextAttempt, Rev: nextRev,
			Scope: contractScopeFromShared(sharedScope), CreatedBy: creator.String(),
		}
		claimed = true
		return nil
	})
	if aerr != nil {
		return SplitReplayFailureNotice{}, false, aerr
	}
	return work, claimed, nil
}

func splitReplayNoticeClaimHeld(ctx context.Context, tx pgx.Tx, work SplitReplayFailureNotice) (bool, *Error) {
	var status, destination string
	var attempt int
	var rev int64
	err := tx.QueryRow(ctx, `SELECT status, destination, attempt, rev FROM collab.outbox WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`,
		work.OutboxID, work.TenantID).Scan(&status, &destination, &attempt, &rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, ErrInternal()
	}
	return status == "leased" && destination == work.Destination && attempt == work.Attempt && rev == work.Rev, nil
}

func (s *PGSplitReplayStore) MarkSplitReplayNoticeSent(ctx context.Context, work SplitReplayFailureNotice, now time.Time) (bool, *Error) {
	if s == nil || s.db == nil {
		return false, ErrInternal()
	}
	now = now.UTC()
	applied := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		held, holdErr := splitReplayNoticeClaimHeld(ctx, tx, work)
		if holdErr != nil {
			return holdErr
		}
		if !held {
			return nil
		}
		creator := work.CreatedBy
		if !ValidUUID(creator) {
			creator = uuid.Nil.String()
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'sent', lease = NULL, updated_by = $1::uuid, updated_at = $2, rev = rev + 1
			WHERE id = $3::uuid AND tenant_id = $4::uuid`,
			creator, now, work.OutboxID, work.TenantID); err != nil {
			return ErrInternal()
		}
		applied = true
		return nil
	})
	if aerr != nil {
		return false, aerr
	}
	return applied, nil
}

func (s *PGSplitReplayStore) FailSplitReplayNotice(ctx context.Context, work SplitReplayFailureNotice, now time.Time, reason string) (bool, *Error) {
	if s == nil || s.db == nil {
		return false, ErrInternal()
	}
	_ = reason
	now = now.UTC()
	applied := false
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		held, holdErr := splitReplayNoticeClaimHeld(ctx, tx, work)
		if holdErr != nil {
			return holdErr
		}
		if !held {
			return nil
		}
		delay := SplitReplayRetryDelay(work.Attempt)
		if delay <= 0 {
			delay = SplitReplayRetryDelays[len(SplitReplayRetryDelays)-1]
		}
		creator := work.CreatedBy
		if !ValidUUID(creator) {
			creator = uuid.Nil.String()
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'pending', next_at = $1, lease = NULL, updated_by = $2::uuid, updated_at = $3, rev = rev + 1
			WHERE id = $4::uuid AND tenant_id = $5::uuid`,
			now.Add(delay), creator, now, work.OutboxID, work.TenantID); err != nil {
			return ErrInternal()
		}
		applied = true
		return nil
	})
	if aerr != nil {
		return false, aerr
	}
	return applied, nil
}

func (s *PGSplitReplayStore) RetrySplitReplayEvent(ctx context.Context, tenantID, eventID, actor string, now time.Time) (SplitEventRetryView, *Error) {
	if s == nil || s.db == nil {
		return SplitEventRetryView{}, ErrInternal()
	}
	if !ValidUUID(tenantID) || !ValidUUID(eventID) {
		return SplitEventRetryView{}, ErrNotFound()
	}
	actorUUID, parseErr := uuid.Parse(actor)
	if parseErr != nil {
		return SplitEventRetryView{}, ErrInternal()
	}
	now = now.UTC()
	var view SplitEventRetryView
	aerr := s.withTx(ctx, func(tx pgx.Tx) *Error {
		var status string
		err := tx.QueryRow(ctx, `
			SELECT status FROM collab.outbox
			WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3
			FOR UPDATE`, tenantID, eventID, SplitReplayConsumer).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound()
		}
		if err != nil {
			return ErrInternal()
		}
		if status != "dead" && status != "failed" {
			return newError(http.StatusConflict, "EVENT_NOT_FAILED", "only failed split events can be retried", "event_id")
		}
		if _, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'pending', attempt = 0, next_at = $1, lease = NULL,
			    updated_by = $2::uuid, updated_at = $1, rev = rev + 1
			WHERE tenant_id = $3::uuid AND event_id = $4::uuid AND destination = $5`,
			now, actorUUID.String(), tenantID, eventID, SplitReplayConsumer); err != nil {
			return ErrInternal()
		}
		view = SplitEventRetryView{EventID: eventID, Status: SplitReplayStatusQueued}
		return nil
	})
	if aerr != nil {
		return SplitEventRetryView{}, aerr
	}
	return view, nil
}

var _ SplitReplayStore = (*PGSplitReplayStore)(nil)
