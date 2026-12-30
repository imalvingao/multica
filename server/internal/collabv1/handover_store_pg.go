package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// PGHandoverStore persists handover orders in the isolated collab.handover and
// collab.recipient tables and appends immutable events, outbox rows and
// in-app notices in the same transaction.
type PGHandoverStore struct {
	db                PGExecutor
	tx                PGTxBeginner
	requirementEvents RequirementEventAppender
}

func NewPGHandoverStore(db PGExecutor) *PGHandoverStore {
	return NewPGHandoverStoreWithTx(db, nil)
}

func NewPGHandoverStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGHandoverStore {
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGHandoverStore{db: db, tx: tx}
}

func (s *PGHandoverStore) SetRequirementEventAppender(appender RequirementEventAppender) {
	if s == nil {
		return
	}
	s.requirementEvents = appender
}

const handoverSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at, created_by_kind,
	subject_kind, subject_id::text, from_state, to_state, status, comment, candidate_json,
	close_reason, accepted_at, closed_at, remind_count, last_reminded_at`

const recipientSelectColumns = `id::text, kind, id_ref::text, decision, reason, decided_at, position, rev, created_by::text, updated_by::text, created_at, updated_at`

func scanHandover(row interface{ Scan(dest ...any) error }) (HandoverRecord, error) {
	var rec HandoverRecord
	var scopeKey string
	var candidateJSON []byte
	var acceptedAt, closedAt, lastRemindedAt pgtype.Timestamptz
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt, &rec.CreatedByKind,
		&rec.SubjectKind, &rec.SubjectID, &rec.FromState, &rec.ToState, &rec.Status, &rec.Comment, &candidateJSON,
		&rec.CloseReason, &acceptedAt, &closedAt, &rec.RemindCount, &lastRemindedAt,
	)
	if err != nil {
		return HandoverRecord{}, err
	}
	if len(candidateJSON) > 0 {
		if err := json.Unmarshal(candidateJSON, &rec.Candidate); err != nil {
			return HandoverRecord{}, err
		}
	}
	if rec.Candidate.Values == nil {
		rec.Candidate.Values = map[string]any{}
	}
	if acceptedAt.Valid {
		t := acceptedAt.Time
		rec.AcceptedAt = &t
	}
	if closedAt.Valid {
		t := closedAt.Time
		rec.ClosedAt = &t
	}
	if lastRemindedAt.Valid {
		t := lastRemindedAt.Time
		rec.LastRemindedAt = &t
	}
	return rec, nil
}

func scanHandoverRow(row interface{ Scan(dest ...any) error }) (HandoverRecord, *Error) {
	rec, err := scanHandover(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return HandoverRecord{}, ErrNotFound()
	}
	return HandoverRecord{}, ErrInternal()
}

func scanRecipient(row interface{ Scan(dest ...any) error }) (HandoverRecipientRecord, error) {
	var rec HandoverRecipientRecord
	var decidedAt pgtype.Timestamptz
	err := row.Scan(
		&rec.ID, &rec.Kind, &rec.IDRef, &rec.Decision, &rec.Reason, &decidedAt,
		&rec.Position, &rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return HandoverRecipientRecord{}, err
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		rec.DecidedAt = &t
	}
	return rec, nil
}

func loadRecipientsWith(ctx context.Context, q PGExecutor, handoverID string, forUpdate bool) ([]HandoverRecipientRecord, *Error) {
	query := `SELECT ` + recipientSelectColumns + ` FROM collab.recipient WHERE handover_id = $1::uuid ORDER BY position ASC, id ASC`
	if forUpdate {
		query += ` FOR UPDATE`
	}
	rows, err := q.Query(ctx, query, handoverID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]HandoverRecipientRecord, 0)
	for rows.Next() {
		rec, scanErr := scanRecipient(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGHandoverStore) attachRecipients(ctx context.Context, q PGExecutor, rec HandoverRecord, forUpdate bool) (HandoverRecord, *Error) {
	recipients, err := loadRecipientsWith(ctx, q, rec.ID, forUpdate)
	if err != nil {
		return HandoverRecord{}, err
	}
	rec.Recipients = recipients
	return rec, nil
}

func nullableTimeValue(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC()
}

func (s *PGHandoverStore) GetByID(ctx context.Context, id string) (HandoverRecord, *Error) {
	if s == nil || s.db == nil {
		return HandoverRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return HandoverRecord{}, ErrNotFound()
	}
	rec, err := scanHandoverRow(s.db.QueryRow(ctx, `SELECT `+handoverSelectColumns+` FROM collab.handover WHERE id = $1::uuid`, id))
	if err != nil {
		return HandoverRecord{}, err
	}
	return s.attachRecipients(ctx, s.db, rec, false)
}

func (s *PGHandoverStore) List(ctx context.Context, tenantID string, scope Scope, filter HandoverFilter) ([]HandoverRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + handoverSelectColumns + ` FROM collab.handover WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := 2
	switch scope.Kind {
	case ScopeKindWorkspace:
		sb.WriteString(fmt.Sprintf(` AND workspace_id = $%d::uuid AND scope_kind IN ('workspace', 'project')`, next))
		args = append(args, scope.WorkspaceID)
		next++
	case ScopeKindProject:
		sb.WriteString(fmt.Sprintf(` AND scope_kind = 'project' AND workspace_id = $%d::uuid AND project_id = $%d::uuid`, next, next+1))
		args = append(args, scope.WorkspaceID, scope.ProjectID)
		next += 2
	}
	if len(filter.Statuses) > 0 {
		sb.WriteString(fmt.Sprintf(` AND status = ANY($%d::text[])`, next))
		args = append(args, filter.Statuses)
		next++
	}
	if filter.SubjectKind != "" {
		sb.WriteString(fmt.Sprintf(` AND subject_kind = $%d::text`, next))
		args = append(args, filter.SubjectKind)
		next++
	}
	if filter.SubjectID != "" {
		sb.WriteString(fmt.Sprintf(` AND subject_id = $%d::uuid`, next))
		args = append(args, filter.SubjectID)
		next++
	}
	if filter.Active != nil {
		if *filter.Active {
			sb.WriteString(` AND status IN ('pending', 'partially_accepted')`)
		} else {
			sb.WriteString(` AND status NOT IN ('pending', 'partially_accepted')`)
		}
	}
	switch filter.View {
	case HandoverViewInitiated:
		sb.WriteString(fmt.Sprintf(` AND created_by = $%d::uuid AND created_by_kind = $%d::text`, next, next+1))
		args = append(args, filter.ActorID, normalizedHandoverActorKind(filter.ActorKind))
		next += 2
	case HandoverViewPending:
		sb.WriteString(` AND status IN ('pending', 'partially_accepted')`)
		sb.WriteString(fmt.Sprintf(` AND EXISTS (SELECT 1 FROM collab.recipient r WHERE r.tenant_id = collab.handover.tenant_id AND r.handover_id = collab.handover.id AND r.kind = $%d::text AND r.id_ref = $%d::uuid AND r.decision = 'pending')`, next, next+1))
		args = append(args, filter.ActorKind, filter.ActorID)
		next += 2
	}
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]HandoverRecord, 0)
	for rows.Next() {
		rec, scanErr := scanHandover(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	for i := range out {
		withRecipients, attachErr := s.attachRecipients(ctx, s.db, out[i], false)
		if attachErr != nil {
			return nil, attachErr
		}
		out[i] = withRecipients
	}
	return out, nil
}

func pgAppendHandoverEvent(ctx context.Context, q PGExecutor, ev HandoverEvent, noticeUsers []string, actorID string) (HandoverEvent, *Error) {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	if ev.TenantID == "" {
		ev.TenantID = ev.Scope.TenantID
	}
	if ev.Scope.TenantID == "" {
		ev.Scope.TenantID = ev.TenantID
	}
	now := ev.At
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ev.At = now.UTC()
	actorJSON, err := json.Marshal(ev.Actor)
	if err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	refsJSON, err := json.Marshal(ev.Refs)
	if err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	if len(refsJSON) == 0 || string(refsJSON) == "null" {
		refsJSON = []byte("{}")
	}
	payloadJSON, err := json.Marshal(ev.Payload)
	if err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	if len(payloadJSON) == 0 || string(payloadJSON) == "null" {
		payloadJSON = []byte("{}")
	}
	// Sequences are allocated per (tenant, source, stream) under the same
	// transaction-scoped advisory lock as the shared event store so handover
	// and requirement lifecycle events on one stream stay strictly ordered.
	streamLock := ev.TenantID + "|" + ev.Source + "|" + ev.Stream
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, streamLock); err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event WHERE tenant_id = $1::uuid AND source = $2::text AND stream = $3::text`, ev.TenantID, ev.Source, ev.Stream).Scan(&ev.Seq); err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	_, err = q.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $8::timestamptz, $15::jsonb
	)`,
		ev.ID, ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		actorID, now.UTC(), ev.Stream, ev.Seq, ev.Type, actorJSON, ev.Source, refsJSON, payloadJSON,
	)
	if err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	if _, err := q.Exec(ctx, `INSERT INTO collab.outbox (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		event_id, destination, attempt, next_at, status
	) VALUES (
		$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, 'webhook', 0, $7::timestamptz, 'pending'
	)`,
		ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		actorID, now.UTC(), ev.ID,
	); err != nil {
		return HandoverEvent{}, ErrInternal()
	}
	for _, user := range dedupeStrings(noticeUsers) {
		if !ValidUUID(user) {
			continue
		}
		if _, err := q.Exec(ctx, `INSERT INTO collab.notice (
			tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at, event_id, user_id
		) VALUES (
			$1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
			$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz, $8::uuid, $9::uuid
		)`,
			ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
			actorID, now.UTC(), ev.ID, user,
		); err != nil {
			return HandoverEvent{}, ErrInternal()
		}
	}
	return ev, nil
}

func (s *PGHandoverStore) Create(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time) (HandoverCreateResult, *Error) {
	return s.CreateWithGuard(ctx, rec, actorKind, actorID, now, nil)
}

func (s *PGHandoverStore) CreateWithGuard(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time, guard RequirementWriteGuard) (HandoverCreateResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if rec.SubjectKind != "requirement" {
		return HandoverCreateResult{}, ErrInvalidField("subject.kind", "unsupported handover subject kind")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()

	current, scanErr := scanRequirementRow(tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, rec.Scope.TenantID, rec.SubjectID))
	if scanErr != nil {
		return HandoverCreateResult{}, scanErr
	}
	if current.Archived() {
		return HandoverCreateResult{}, requirementArchivedError()
	}
	if current.HandoverLockID != "" && current.HandoverLockID != rec.ID {
		return HandoverCreateResult{}, ErrHandoverLocked("subject already has an in-flight handover")
	}
	if rec.SubjectRev != 0 && current.Rev != rec.SubjectRev {
		return HandoverCreateResult{}, ErrRevConflict("")
	}
	if guard != nil {
		if guardErr := guard(withContextTx(ctx, tx), cloneRequirementRecord(current)); guardErr != nil {
			return HandoverCreateResult{}, guardErr
		}
	}
	var activeExists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM collab.handover WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid AND status IN ('pending', 'partially_accepted'))`, rec.Scope.TenantID, rec.SubjectKind, rec.SubjectID).Scan(&activeExists); err != nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if activeExists {
		return HandoverCreateResult{}, ErrHandoverLocked("subject already has an in-flight handover")
	}
	tag, err := tx.Exec(ctx, `UPDATE collab.requirement SET
		handover_lock_id = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
	WHERE tenant_id = $4::uuid AND id = $5::uuid AND archived_at IS NULL AND (handover_lock_id IS NULL OR handover_lock_id = $1::uuid)`,
		rec.ID, actorID, now, rec.Scope.TenantID, rec.SubjectID)
	if err != nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if tag.RowsAffected() == 0 {
		return HandoverCreateResult{}, ErrHandoverLocked("subject could not be locked")
	}
	candidate := rec.Candidate
	if candidate.Values == nil {
		candidate.Values = map[string]any{}
	}
	rec.Candidate = candidate
	candidateJSON, err := json.Marshal(candidate)
	if err != nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = actorKind
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	rec.Status = HandoverStatusPending
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.UpdatedBy = actorID
	rec.CreatedAt = now
	rec.UpdatedAt = now
	rec.AcceptedAt = nil
	rec.ClosedAt = nil
	rec.CloseReason = ""
	rec.RemindCount = 0
	rec.LastRemindedAt = nil
	row := tx.QueryRow(ctx, `INSERT INTO collab.handover (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, created_by_kind,
		subject_kind, subject_id, from_state, to_state, status, comment,
		candidate_json, close_reason, accepted_at, closed_at, remind_count, last_reminded_at
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz, $9::text,
		$10::text, $11::uuid, $12::text, $13::text, $14::text, $15::text,
		$16::jsonb, '', NULL, NULL, 0, NULL
	) RETURNING `+handoverSelectColumns,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actorID, now, rec.CreatedByKind, rec.SubjectKind, rec.SubjectID, rec.FromState, rec.ToState, rec.Status, rec.Comment, candidateJSON,
	)
	created, err := scanHandover(row)
	if err != nil {
		if isUniqueViolation(err) {
			return HandoverCreateResult{}, ErrHandoverLocked("subject already has an in-flight handover")
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return HandoverCreateResult{}, ErrNotFound()
		}
		return HandoverCreateResult{}, ErrInternal()
	}
	recipients := make([]HandoverRecipientRecord, 0, len(rec.Recipients))
	for i, r := range rec.Recipients {
		recID := uuid.NewString()
		row := tx.QueryRow(ctx, `INSERT INTO collab.recipient (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			handover_id, kind, id_ref, decision, reason, decided_at, position
		) VALUES (
			$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
			$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
			$9::uuid, $10::text, $11::uuid, $12::text, '', NULL, $13
		) RETURNING `+recipientSelectColumns,
			recID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
			actorID, now, rec.ID, r.Kind, r.IDRef, HandoverRecipientPending, i,
		)
		stored, scanRrr := scanRecipient(row)
		if scanRrr != nil {
			return HandoverCreateResult{}, ErrInternal()
		}
		recipients = append(recipients, stored)
	}
	created.Recipients = recipients
	event := buildHandoverCreatedEvent(created, created.CreatedByKind, actorID, now)
	notices := handoverNoticeUsers(created, recipients, false, true)
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, notices, actorID)
	if evErr != nil {
		return HandoverCreateResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	return HandoverCreateResult{Record: cloneHandoverRecord(created), Event: event}, nil
}

func (s *PGHandoverStore) Decide(ctx context.Context, in HandoverDecisionInput) (HandoverDecisionResult, *Error) {
	return s.DecideWithGuard(ctx, in, nil)
}

func (s *PGHandoverStore) DecideWithGuard(ctx context.Context, in HandoverDecisionInput, guard RequirementWriteGuard) (HandoverDecisionResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return HandoverDecisionResult{}, ErrInternal()
	}
	if !ValidUUID(in.HandoverID) {
		return HandoverDecisionResult{}, ErrNotFound()
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	in.Now = now
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return HandoverDecisionResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var row pgx.Row
	if in.TenantID != "" {
		row = tx.QueryRow(ctx, `SELECT `+handoverSelectColumns+` FROM collab.handover WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, in.HandoverID, in.TenantID)
	} else {
		row = tx.QueryRow(ctx, `SELECT `+handoverSelectColumns+` FROM collab.handover WHERE id = $1::uuid FOR UPDATE`, in.HandoverID)
	}
	rec, scanErr := scanHandoverRow(row)
	if scanErr != nil {
		return HandoverDecisionResult{}, scanErr
	}
	recipients, recErr := loadRecipientsWith(ctx, tx, rec.ID, true)
	if recErr != nil {
		return HandoverDecisionResult{}, recErr
	}
	rec.Recipients = recipients
	if rec.Rev != in.ExpectedRev {
		return HandoverDecisionResult{}, ErrRevConflict("")
	}
	plan, perr := planHandoverDecision(rec, in)
	if perr != nil {
		return HandoverDecisionResult{}, perr
	}
	var updatedReq *RequirementRecord
	var requirementEventReceipt *RequirementEventReceipt
	switch plan.Action {
	case HandoverActionAccept:
		if plan.Complete {
			reqRow := tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, rec.Scope.TenantID, rec.SubjectID)
			current, qErr := scanRequirementRow(reqRow)
			if qErr != nil {
				return HandoverDecisionResult{}, qErr
			}
			if current.Archived() {
				return HandoverDecisionResult{}, requirementArchivedError()
			}
			if current.HandoverLockID != rec.ID {
				return HandoverDecisionResult{}, ErrHandoverLocked("subject handover lock does not match the accepted handover")
			}
			if guard != nil {
				if guardErr := guard(withContextTx(ctx, tx), cloneRequirementRecord(current)); guardErr != nil {
					return HandoverDecisionResult{}, guardErr
				}
			}
			candidate := cloneRequirementRecord(current)
			candidate.Title = rec.Candidate.Title
			candidate.Owner = rec.Candidate.Owner
			candidate.Priority = rec.Candidate.Priority
			candidate.Values = cloneValues(rec.Candidate.Values)
			candidate.State = rec.ToState
			completed, cErr := completeRequirementHandoverWith(ctx, tx, rec.Scope.TenantID, rec.SubjectID, rec.ID, candidate, in.ActorID, now)
			if cErr != nil {
				return HandoverDecisionResult{}, cErr
			}
			noteID := ""
			if strings.TrimSpace(rec.Comment) != "" {
				note := NoteRecord{
					Scope:         completed.Scope,
					RequirementID: completed.ID,
					Kind:          NoteKindTransition,
					Body:          rec.Comment,
				}
				createdNote, nErr := insertNoteWith(ctx, tx, note, in.ActorID, now)
				if nErr != nil {
					return HandoverDecisionResult{}, nErr
				}
				noteID = createdNote.ID
			}
			if s.requirementEvents != nil {
				reopen := isClosedRequirementState(rec.FromState) && !isClosedRequirementState(rec.ToState)
				ev := newRequirementTransitionedEvent(
					completed,
					rec.FromState,
					rec.ToState,
					noteID,
					rec.ID,
					reopen,
					requirementChangedFields(current, completed),
					requirementActorFromParts(in.ActorKind, in.ActorID, in.ActorTaskID),
					traceFromContext(ctx),
					now,
				)
				receipt, evErr := appendRequirementEvent(withContextTx(ctx, tx), s.requirementEvents, tx, ev)
				if evErr != nil {
					return HandoverDecisionResult{}, evErr
				}
				if receipt.EventID != "" {
					requirementEventReceipt = &receipt
				}
			}
			updatedReq = &completed
		}
	case HandoverActionReject, HandoverActionRevoke:
		released, rErr := releaseRequirementHandoverLockWith(ctx, tx, rec.Scope.TenantID, rec.SubjectID, rec.ID, in.ActorID, now)
		if rErr != nil {
			if rErr.Code == CodeNotFound {
				current, gErr := scanRequirementRow(tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, rec.Scope.TenantID, rec.SubjectID))
				if gErr != nil {
					return HandoverDecisionResult{}, gErr
				}
				if current.Archived() {
					return HandoverDecisionResult{}, requirementArchivedError()
				}
				return HandoverDecisionResult{}, requirementLockedError()
			}
			return HandoverDecisionResult{}, rErr
		}
		updatedReq = &released
	}
	updated := cloneHandoverRecord(rec)
	updated.Status = plan.Status
	updated.Recipients = plan.Recipients
	updated.Rev = rec.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	updated.CloseReason = plan.CloseReason
	if plan.RemindCount > rec.RemindCount {
		updated.RemindCount = plan.RemindCount
	}
	if plan.LastRemindedAt != nil {
		t := *plan.LastRemindedAt
		updated.LastRemindedAt = &t
	}
	switch plan.Status {
	case HandoverStatusAccepted:
		t := now
		updated.AcceptedAt = &t
		updated.ClosedAt = &t
	case HandoverStatusRejected, HandoverStatusRevoked:
		updated.AcceptedAt = nil
		t := now
		updated.ClosedAt = &t
	}
	hrow := tx.QueryRow(ctx, `UPDATE collab.handover SET
		status = $1::text, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz,
		close_reason = $4::text, accepted_at = $5::timestamptz, closed_at = $6::timestamptz,
		remind_count = $7, last_reminded_at = $8::timestamptz
	WHERE tenant_id = $9::uuid AND id = $10::uuid AND rev = $11
	RETURNING `+handoverSelectColumns,
		updated.Status, in.ActorID, now, updated.CloseReason,
		nullableTimeValue(updated.AcceptedAt), nullableTimeValue(updated.ClosedAt),
		updated.RemindCount, nullableTimeValue(updated.LastRemindedAt),
		rec.Scope.TenantID, rec.ID, in.ExpectedRev,
	)
	stored, uErr := scanHandoverRow(hrow)
	if uErr != nil {
		if uErr.Code == CodeNotFound {
			return HandoverDecisionResult{}, ErrRevConflict("")
		}
		return HandoverDecisionResult{}, uErr
	}
	oldById := map[string]HandoverRecipientRecord{}
	for _, r := range rec.Recipients {
		oldById[r.ID] = r
	}
	for _, r := range plan.Recipients {
		old, ok := oldById[r.ID]
		if ok && old.Decision == r.Decision && old.Reason == r.Reason && sameOptionalTime(old.DecidedAt, r.DecidedAt) {
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE collab.recipient SET
			decision = $1::text, reason = $2::text, decided_at = $3::timestamptz,
			rev = rev + 1, updated_by = $4::uuid, updated_at = $5::timestamptz
		WHERE tenant_id = $6::uuid AND handover_id = $7::uuid AND id = $8::uuid`,
			r.Decision, r.Reason, nullableTimeValue(r.DecidedAt), in.ActorID, now, rec.Scope.TenantID, rec.ID, r.ID,
		); err != nil {
			return HandoverDecisionResult{}, ErrInternal()
		}
	}
	stored.Recipients = plan.Recipients
	actorKind := in.ActorKind
	if actorKind == "" {
		actorKind = "user"
	}
	event := buildHandoverDecisionEvent(stored, plan, actorKind, in.ActorID, updatedReq, now)
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, plan.NoticeUsers, in.ActorID)
	if evErr != nil {
		return HandoverDecisionResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return HandoverDecisionResult{}, ErrInternal()
	}
	if requirementEventReceipt != nil {
		deliverRequirementEvents(ctx, s.requirementEvents, []RequirementEventReceipt{*requirementEventReceipt})
	}
	return HandoverDecisionResult{
		Record:             cloneHandoverRecord(stored),
		Event:              event,
		Action:             plan.Action,
		DecidedBy:          in.ActorID,
		DecidedAt:          now,
		UpdatedRequirement: updatedReq,
	}, nil
}

func sameOptionalTime(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (s *PGHandoverStore) ListEvents(ctx context.Context, tenantID, stream string) ([]HandoverEvent, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	query := `SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		stream, seq, type, actor, source, refs, at, payload, created_by::text
		FROM collab.event WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	if stream != "" {
		query += ` AND stream = $2::text`
		args = append(args, stream)
	}
	query += ` ORDER BY seq ASC, id ASC`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]HandoverEvent, 0)
	for rows.Next() {
		var ev HandoverEvent
		var scopeKey string
		var actorJSON, refsJSON, payloadJSON []byte
		if err := rows.Scan(
			&ev.ID, &ev.TenantID, &ev.Scope.Kind, &ev.Scope.WorkspaceID, &ev.Scope.ProjectID, &scopeKey,
			&ev.Stream, &ev.Seq, &ev.Type, &actorJSON, &ev.Source, &refsJSON, &ev.At, &payloadJSON, &ev.CreatedBy,
		); err != nil {
			return nil, ErrInternal()
		}
		_ = json.Unmarshal(actorJSON, &ev.Actor)
		_ = json.Unmarshal(refsJSON, &ev.Refs)
		_ = json.Unmarshal(payloadJSON, &ev.Payload)
		ev.Scope.TenantID = ev.TenantID
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGHandoverStore) ListNotices(ctx context.Context, tenantID, userID string) ([]HandoverNotice, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	query := `SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
		event_id::text, user_id::text, read_at, created_at
		FROM collab.notice WHERE tenant_id = $1::uuid`
	args := []any{tenantID}
	if userID != "" {
		query += ` AND user_id = $2::uuid`
		args = append(args, userID)
	}
	query += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]HandoverNotice, 0)
	for rows.Next() {
		var notice HandoverNotice
		var scopeKey string
		var readAt pgtype.Timestamptz
		if err := rows.Scan(
			&notice.ID, &notice.TenantID, &notice.Scope.Kind, &notice.Scope.WorkspaceID, &notice.Scope.ProjectID, &scopeKey,
			&notice.EventID, &notice.UserID, &readAt, &notice.CreatedAt,
		); err != nil {
			return nil, ErrInternal()
		}
		if readAt.Valid {
			t := readAt.Time
			notice.ReadAt = &t
		}
		out = append(out, notice)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}
