package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// PGGateStore persists stage gate rounds in the isolated collab.gate and
// collab.vote tables and appends immutable events, outbox rows and in-app
// notices in the same transaction.
type PGGateStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGGateStore(db PGExecutor) *PGGateStore {
	return NewPGGateStoreWithTx(db, nil)
}

func NewPGGateStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGGateStore {
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGGateStore{db: db, tx: tx}
}

const gateSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	subject_kind, subject_id::text, stage, round, template_id::text, template_version, template_rev,
	status, source, basis, created_by_kind, COALESCE(submitted_by_user::text, ''),
	snapshot, roster, proof, return_to, returned_stage, next_executable_stage, outcome_reason,
	COALESCE(decided_by::text, ''), decided_at, COALESCE(previous_gate_id::text, '')`

const voteSelectColumns = `id::text, gate_id::text, user_id::text, round, result, reason, proof,
	separation_of_duties, sod_override, rev, created_by::text, updated_by::text, created_at, updated_at`

func scanGate(row interface{ Scan(dest ...any) error }) (GateRecord, error) {
	var rec GateRecord
	var scopeKey string
	var snapshotJSON, rosterJSON, proofJSON []byte
	var decidedAt pgtype.Timestamptz
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.SubjectKind, &rec.SubjectID, &rec.Stage, &rec.Round, &rec.TemplateID, &rec.TemplateVersion, &rec.TemplateRev,
		&rec.Status, &rec.Source, &rec.Basis, &rec.CreatedByKind, &rec.SubmittedByUser,
		&snapshotJSON, &rosterJSON, &proofJSON, &rec.ReturnTo, &rec.ReturnedStage, &rec.NextExecutableStage, &rec.OutcomeReason,
		&rec.DecidedBy, &decidedAt, &rec.PreviousGateID,
	)
	if err != nil {
		return GateRecord{}, err
	}
	_ = scopeKey
	if len(snapshotJSON) > 0 {
		if err := json.Unmarshal(snapshotJSON, &rec.Snapshot); err != nil {
			return GateRecord{}, err
		}
	}
	if len(rosterJSON) > 0 {
		if err := json.Unmarshal(rosterJSON, &rec.Roster); err != nil {
			return GateRecord{}, err
		}
	}
	if len(proofJSON) > 0 {
		_ = json.Unmarshal(proofJSON, &rec.Proof)
	}
	if rec.Snapshot.Roles == nil {
		rec.Snapshot.Roles = []string{}
	}
	if rec.Snapshot.StageOrder == nil {
		rec.Snapshot.StageOrder = []string{}
	}
	if rec.Roster.Roles == nil {
		rec.Roster.Roles = []GateRosterRole{}
	}
	if rec.Roster.Users == nil {
		rec.Roster.Users = []string{}
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		rec.DecidedAt = &t
	}
	return rec, nil
}

func scanGateRow(row interface{ Scan(dest ...any) error }) (GateRecord, *Error) {
	rec, err := scanGate(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return GateRecord{}, ErrNotFound()
	}
	return GateRecord{}, ErrInternal()
}

func scanVote(row interface{ Scan(dest ...any) error }) (GateVoteRecord, error) {
	var rec GateVoteRecord
	var proofJSON []byte
	err := row.Scan(
		&rec.ID, &rec.GateID, &rec.UserID, &rec.Round, &rec.Result, &rec.Reason, &proofJSON,
		&rec.SeparationOfDuties, &rec.SODOverride, &rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return GateVoteRecord{}, err
	}
	if len(proofJSON) > 0 {
		_ = json.Unmarshal(proofJSON, &rec.Proof)
	}
	return rec, nil
}

func loadGateVotesWith(ctx context.Context, q PGExecutor, gateID string) ([]GateVoteRecord, *Error) {
	rows, err := q.Query(ctx, `SELECT `+voteSelectColumns+` FROM collab.vote WHERE gate_id = $1::uuid ORDER BY created_at ASC, id ASC`, gateID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]GateVoteRecord, 0)
	for rows.Next() {
		rec, scanErr := scanVote(rows)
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

func (s *PGGateStore) attachVotes(ctx context.Context, q PGExecutor, rec GateRecord) (GateRecord, *Error) {
	votes, err := loadGateVotesWith(ctx, q, rec.ID)
	if err != nil {
		return GateRecord{}, err
	}
	rec.Votes = votes
	return rec, nil
}

func gateJSONObject(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil || len(data) == 0 || string(data) == "null" {
		return []byte("{}")
	}
	return data
}

func gateProofJSON(p Proof) []byte {
	if strings.TrimSpace(p.Type) == "" && strings.TrimSpace(p.Ref) == "" && strings.TrimSpace(p.Note) == "" {
		return []byte("{}")
	}
	return gateJSONObject(p)
}

func (s *PGGateStore) GetByID(ctx context.Context, id string) (GateRecord, *Error) {
	if s == nil || s.db == nil {
		return GateRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return GateRecord{}, ErrNotFound()
	}
	rec, err := scanGateRow(s.db.QueryRow(ctx, `SELECT `+gateSelectColumns+` FROM collab.gate WHERE id = $1::uuid`, id))
	if err != nil {
		return GateRecord{}, err
	}
	return s.attachVotes(ctx, s.db, rec)
}

func (s *PGGateStore) List(ctx context.Context, tenantID string, scope Scope, filter GateFilter) ([]GateRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + gateSelectColumns + ` FROM collab.gate WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := 2
	switch scope.Kind {
	case ScopeKindWorkspace:
		sb.WriteString(` AND workspace_id = $2::uuid AND scope_kind IN ('workspace', 'project')`)
		args = append(args, scope.WorkspaceID)
		next = 3
	case ScopeKindProject:
		sb.WriteString(` AND scope_kind = 'project' AND workspace_id = $2::uuid AND project_id = $3::uuid`)
		args = append(args, scope.WorkspaceID, scope.ProjectID)
		next = 4
	}
	if len(filter.Statuses) > 0 {
		sb.WriteString(` AND status = ANY($` + strconv.Itoa(next) + `::text[])`)
		args = append(args, filter.Statuses)
		next++
	}
	if filter.SubjectKind != "" {
		sb.WriteString(` AND subject_kind = $` + strconv.Itoa(next) + `::text`)
		args = append(args, filter.SubjectKind)
		next++
	}
	if filter.SubjectID != "" {
		sb.WriteString(` AND subject_id = $` + strconv.Itoa(next) + `::uuid`)
		args = append(args, filter.SubjectID)
		next++
	}
	if filter.Stage != "" {
		sb.WriteString(` AND stage = $` + strconv.Itoa(next) + `::text`)
		args = append(args, filter.Stage)
		next++
	}
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]GateRecord, 0)
	for rows.Next() {
		rec, scanErr := scanGate(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	filtered := make([]GateRecord, 0, len(out))
	for _, rec := range out {
		withVotes, attachErr := s.attachVotes(ctx, s.db, rec)
		if attachErr != nil {
			return nil, attachErr
		}
		if !gateMatchesFilter(withVotes, filter) {
			continue
		}
		filtered = append(filtered, withVotes)
	}
	return filtered, nil
}

func (s *PGGateStore) Create(ctx context.Context, rec GateRecord, actorKind, actorID string, now time.Time) (GateCreateResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return GateCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return GateCreateResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	lockKey := "gate:" + rec.Scope.TenantID + ":" + rec.SubjectKind + ":" + rec.SubjectID + ":" + strings.TrimSpace(rec.Stage)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, lockKey); err != nil {
		return GateCreateResult{}, ErrInternal()
	}
	var latestID, latestStatus string
	var latestRound int
	err = tx.QueryRow(ctx, `SELECT id::text, status, round FROM collab.gate
		WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid AND stage = $4::text
		ORDER BY round DESC LIMIT 1 FOR UPDATE`,
		rec.Scope.TenantID, rec.SubjectKind, rec.SubjectID, strings.TrimSpace(rec.Stage),
	).Scan(&latestID, &latestStatus, &latestRound)
	round := 1
	prevID := ""
	if err == nil {
		if gateIsActive(latestStatus) {
			return GateCreateResult{}, ErrInvalidEdge("stage gate already has an in-flight check")
		}
		if latestStatus == GateStatusPassed || latestStatus == GateStatusExempt {
			return GateCreateResult{}, ErrInvalidEdge("stage gate has already passed")
		}
		round = latestRound + 1
		prevID = latestID
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return GateCreateResult{}, ErrInternal()
	}
	rec.SubjectKind = strings.TrimSpace(rec.SubjectKind)
	rec.SubjectID = strings.TrimSpace(rec.SubjectID)
	rec.Stage = strings.TrimSpace(rec.Stage)
	rec.Round = round
	rec.PreviousGateID = prevID
	rec.Roster = normalizeGateRoster(rec.Roster)
	rec.Snapshot.Roles = dedupeStrings(rec.Snapshot.Roles)
	rec.Snapshot.StageOrder = dedupeStrings(rec.Snapshot.StageOrder)
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.UpdatedBy = actorID
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = actorKind
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	if rec.Source == "" {
		rec.Source = GateSourceVotes
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	if rec.Status == "" {
		rec.Status = GateStatusPending
	}
	rec.NextExecutableStage = gateNextExecutableStage(rec.Snapshot, rec.Status, rec.ReturnTo)
	if rec.Status == GateStatusExempt && rec.DecidedBy == "" {
		rec.DecidedBy = actorID
		decided := now
		rec.DecidedAt = &decided
	}
	row := tx.QueryRow(ctx, `INSERT INTO collab.gate (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		subject_kind, subject_id, stage, round, template_id, template_version, template_rev,
		status, source, basis, created_by_kind, submitted_by_user,
		snapshot, roster, proof, return_to, returned_stage, next_executable_stage, outcome_reason,
		decided_by, decided_at, previous_gate_id
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10::uuid, $11::text, $12, $13::uuid, $14, $15,
		$16::text, $17::text, $18::text, $19::text, $20::uuid,
		$21::jsonb, $22::jsonb, $23::jsonb, $24::text, $25::text, $26::text, $27::text,
		$28::uuid, $29::timestamptz, $30::uuid
	) RETURNING `+gateSelectColumns,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actorID, now, rec.SubjectKind, rec.SubjectID, rec.Stage, rec.Round, rec.TemplateID, rec.TemplateVersion, rec.TemplateRev,
		rec.Status, rec.Source, rec.Basis, rec.CreatedByKind, nullableScopeUUID(rec.SubmittedByUser),
		gateJSONObject(rec.Snapshot), gateJSONObject(rec.Roster), gateProofJSON(rec.Proof), rec.ReturnTo, rec.ReturnedStage, rec.NextExecutableStage, rec.OutcomeReason,
		nullableScopeUUID(rec.DecidedBy), nullableTimeValue(rec.DecidedAt), nullableScopeUUID(rec.PreviousGateID),
	)
	stored, scanErr := scanGateRow(row)
	if scanErr != nil {
		if scanErr.Code == CodeInternal {
			return GateCreateResult{}, ErrInternal()
		}
		return GateCreateResult{}, scanErr
	}
	stored.Votes = []GateVoteRecord{}
	event := buildGateCreatedEvent(stored, stored.CreatedByKind, actorID, now)
	notices := []string{}
	if stored.Status != GateStatusExempt {
		notices = stored.Roster.Users
	}
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, notices, actorID)
	if evErr != nil {
		return GateCreateResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return GateCreateResult{}, ErrInternal()
	}
	return GateCreateResult{Record: cloneGateRecord(stored), Event: event}, nil
}

func (s *PGGateStore) Vote(ctx context.Context, in GateVoteInput) (GateVoteResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return GateVoteResult{}, ErrInternal()
	}
	if !ValidUUID(in.GateID) {
		return GateVoteResult{}, ErrNotFound()
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	in.Now = now
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return GateVoteResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var row pgx.Row
	if in.TenantID != "" {
		row = tx.QueryRow(ctx, `SELECT `+gateSelectColumns+` FROM collab.gate WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, in.GateID, in.TenantID)
	} else {
		row = tx.QueryRow(ctx, `SELECT `+gateSelectColumns+` FROM collab.gate WHERE id = $1::uuid FOR UPDATE`, in.GateID)
	}
	rec, scanErr := scanGateRow(row)
	if scanErr != nil {
		return GateVoteResult{}, scanErr
	}
	votes, voteErr := loadGateVotesWith(ctx, tx, rec.ID)
	if voteErr != nil {
		return GateVoteResult{}, voteErr
	}
	rec.Votes = votes
	if rec.Rev != in.ExpectedRev {
		return GateVoteResult{}, ErrRevConflict("")
	}
	plan, perr := planGateVote(rec, in)
	if perr != nil {
		return GateVoteResult{}, perr
	}
	updated := cloneGateRecord(rec)
	updated.Status = plan.Status
	updated.ReturnTo = plan.ReturnTo
	updated.ReturnedStage = plan.ReturnedStage
	if plan.OutcomeReason != "" || plan.Status == GateStatusPassed {
		updated.OutcomeReason = plan.OutcomeReason
	}
	updated.DecidedBy = plan.DecidedBy
	updated.DecidedAt = plan.DecidedAt
	updated.NextExecutableStage = gateNextExecutableStage(updated.Snapshot, updated.Status, updated.ReturnTo)
	updated.Rev = rec.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	if _, err := tx.Exec(ctx, `INSERT INTO collab.vote (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		gate_id, user_id, round, result, reason, proof, separation_of_duties, sod_override
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::uuid, $11, $12::text, $13::text, $14::jsonb, $15, $16
	)`,
		plan.Vote.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		plan.Vote.UserID, now, rec.ID, plan.Vote.UserID, rec.Round, plan.Vote.Result, plan.Vote.Reason, gateProofJSON(plan.Vote.Proof),
		plan.Vote.SeparationOfDuties, plan.Vote.SODOverride,
	); err != nil {
		if isUniqueViolation(err) {
			return GateVoteResult{}, ErrInvalidEdge("checker has already voted in this round")
		}
		return GateVoteResult{}, ErrInternal()
	}
	hrow := tx.QueryRow(ctx, `UPDATE collab.gate SET
		status = $1::text, return_to = $2::text, returned_stage = $3::text,
		next_executable_stage = $4::text, outcome_reason = $5::text,
		decided_by = $6::uuid, decided_at = $7::timestamptz,
		rev = rev + 1, updated_by = $8::uuid, updated_at = $9::timestamptz
	WHERE tenant_id = $10::uuid AND id = $11::uuid AND rev = $12
	RETURNING `+gateSelectColumns,
		updated.Status, updated.ReturnTo, updated.ReturnedStage,
		updated.NextExecutableStage, updated.OutcomeReason,
		nullableScopeUUID(updated.DecidedBy), nullableTimeValue(updated.DecidedAt),
		in.ActorID, now, rec.Scope.TenantID, rec.ID, in.ExpectedRev,
	)
	stored, uErr := scanGateRow(hrow)
	if uErr != nil {
		if uErr.Code == CodeNotFound {
			return GateVoteResult{}, ErrRevConflict("")
		}
		return GateVoteResult{}, uErr
	}
	stored.Votes = append(votes, plan.Vote)
	event := buildGateVoteEvent(stored, plan, in)
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, plan.NoticeUsers, in.ActorID)
	if evErr != nil {
		return GateVoteResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return GateVoteResult{}, ErrInternal()
	}
	return GateVoteResult{
		Record: cloneGateRecord(stored),
		Event:  event,
		Vote:   plan.Vote,
		Plan:   plan,
	}, nil
}

func (s *PGGateStore) HasPending(ctx context.Context, tenantID, subjectID string) (bool, *Error) {
	if s == nil || s.db == nil {
		return false, ErrInternal()
	}
	var exists bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM collab.gate
		WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid AND status IN ('pending', 'partially_passed')
	)`, tenantID, GateSubjectRequirement, subjectID).Scan(&exists); err != nil {
		return false, ErrInternal()
	}
	return exists, nil
}

func (s *PGGateStore) ListEvents(ctx context.Context, tenantID, stream string) ([]GateEvent, *Error) {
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
	out := make([]GateEvent, 0)
	for rows.Next() {
		var ev GateEvent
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

func (s *PGGateStore) ListNotices(ctx context.Context, tenantID, userID string) ([]GateNotice, *Error) {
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
	out := make([]GateNotice, 0)
	for rows.Next() {
		var notice GateNotice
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
