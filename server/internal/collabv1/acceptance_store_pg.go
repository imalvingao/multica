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

// PGAcceptanceStore persists acceptance records in the isolated
// collab.acceptance table and appends immutable events, outbox rows and in-app
// notices in the same transaction. Stage gates live in collab.gate and are
// never overwritten by acceptance writes.
type PGAcceptanceStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGAcceptanceStore(db PGExecutor) *PGAcceptanceStore {
	return NewPGAcceptanceStoreWithTx(db, nil)
}

func NewPGAcceptanceStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGAcceptanceStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGAcceptanceStore{db: db, tx: bindTxStarter(tx)}
}

const acceptanceSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	rev, created_by::text, updated_by::text, created_at, updated_at,
	subject_kind, subject_id::text, key, name, kind, round, template_id::text, template_version, template_rev,
	status, source, COALESCE(assignee::text, ''), assignees, roles, criteria, evidence_required, proof, return_to, reason,
	COALESCE(decided_by::text, ''), decided_at, COALESCE(baseline_id::text, ''), baseline_no,
	COALESCE(previous_acceptance_id::text, ''), created_by_kind`

func scanAcceptance(row interface{ Scan(dest ...any) error }) (AcceptanceRecord, error) {
	var rec AcceptanceRecord
	var scopeKey string
	var assigneesJSON, rolesJSON, proofJSON []byte
	var decidedAt pgtype.Timestamptz
	var baselineNo pgtype.Int8
	err := row.Scan(
		&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, &scopeKey,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt,
		&rec.SubjectKind, &rec.SubjectID, &rec.Key, &rec.Name, &rec.Kind, &rec.Round,
		&rec.TemplateID, &rec.TemplateVersion, &rec.TemplateRev,
		&rec.Status, &rec.Source, &rec.Assignee, &assigneesJSON, &rolesJSON, &rec.Criteria,
		&rec.EvidenceRequired, &proofJSON, &rec.ReturnTo, &rec.Reason,
		&rec.DecidedBy, &decidedAt, &rec.BaselineID, &baselineNo,
		&rec.PreviousAcceptanceID, &rec.CreatedByKind,
	)
	if err != nil {
		return AcceptanceRecord{}, err
	}
	_ = scopeKey
	if len(assigneesJSON) > 0 {
		if err := json.Unmarshal(assigneesJSON, &rec.Assignees); err != nil {
			return AcceptanceRecord{}, err
		}
	}
	if len(rolesJSON) > 0 {
		if err := json.Unmarshal(rolesJSON, &rec.Roles); err != nil {
			return AcceptanceRecord{}, err
		}
	}
	if len(proofJSON) > 0 {
		_ = json.Unmarshal(proofJSON, &rec.Proof)
	}
	if rec.Assignees == nil {
		rec.Assignees = []string{}
	}
	if rec.Roles == nil {
		rec.Roles = []string{}
	}
	if decidedAt.Valid {
		t := decidedAt.Time
		rec.DecidedAt = &t
	}
	if baselineNo.Valid {
		rec.BaselineNo = baselineNo.Int64
	}
	return rec, nil
}

func scanAcceptanceRow(row interface{ Scan(dest ...any) error }) (AcceptanceRecord, *Error) {
	rec, err := scanAcceptance(row)
	if err == nil {
		return rec, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return AcceptanceRecord{}, ErrNotFound()
	}
	return AcceptanceRecord{}, ErrInternal()
}

func acceptanceJSONArray(values []string) []byte {
	if values == nil {
		values = []string{}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return []byte("[]")
	}
	return data
}

func nullableBaselineNo(no int64) any {
	if no <= 0 {
		return nil
	}
	return no
}

func (s *PGAcceptanceStore) GetByID(ctx context.Context, id string) (AcceptanceRecord, *Error) {
	if s == nil || s.db == nil {
		return AcceptanceRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return AcceptanceRecord{}, ErrNotFound()
	}
	return scanAcceptanceRow(s.db.QueryRow(ctx, `SELECT `+acceptanceSelectColumns+` FROM collab.acceptance WHERE id = $1::uuid`, id))
}

func (s *PGAcceptanceStore) List(ctx context.Context, tenantID string, scope Scope, filter AcceptanceFilter) ([]AcceptanceRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + acceptanceSelectColumns + ` FROM collab.acceptance WHERE tenant_id = $1::uuid`)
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
		sb.WriteString(` AND status = ANY($` + fmt.Sprint(next) + `::text[])`)
		args = append(args, filter.Statuses)
		next++
	}
	if len(filter.Kinds) > 0 {
		sb.WriteString(` AND kind = ANY($` + fmt.Sprint(next) + `::text[])`)
		args = append(args, filter.Kinds)
		next++
	}
	if filter.SubjectKind != "" {
		sb.WriteString(` AND subject_kind = $` + fmt.Sprint(next) + `::text`)
		args = append(args, filter.SubjectKind)
		next++
	}
	if filter.SubjectID != "" {
		sb.WriteString(` AND subject_id = $` + fmt.Sprint(next) + `::uuid`)
		args = append(args, filter.SubjectID)
		next++
	}
	if filter.Key != "" {
		sb.WriteString(` AND key = $` + fmt.Sprint(next) + `::text`)
		args = append(args, filter.Key)
		next++
	}
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]AcceptanceRecord, 0)
	for rows.Next() {
		rec, scanErr := scanAcceptance(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		if !acceptanceMatchesFilter(rec, filter) {
			continue
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func loadAcceptanceOrderConfigPG(ctx context.Context, q PGExecutor, tenantID, templateID string) (TemplateConfig, *Error) {
	templateID = strings.TrimSpace(templateID)
	if templateID == "" {
		return TemplateConfig{}, nil
	}
	var gatesJSON, acceptancesJSON []byte
	err := q.QueryRow(ctx, `SELECT gates_json, acceptances_json FROM collab.template
		WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, templateID).Scan(&gatesJSON, &acceptancesJSON)
	if err != nil {
		return TemplateConfig{}, ErrInternal()
	}
	cfg := TemplateConfig{}
	if len(gatesJSON) > 0 && string(gatesJSON) != "null" {
		if err := json.Unmarshal(gatesJSON, &cfg.Gates); err != nil {
			return TemplateConfig{}, ErrInternal()
		}
	}
	if len(acceptancesJSON) > 0 && string(acceptancesJSON) != "null" {
		if err := json.Unmarshal(acceptancesJSON, &cfg.Acceptances); err != nil {
			return TemplateConfig{}, ErrInternal()
		}
	}
	cfg.Normalize()
	return cfg, nil
}

func loadLatestGateRecordsPG(ctx context.Context, q PGExecutor, tenantID, subjectID string) ([]GateRecord, *Error) {
	rows, err := q.Query(ctx, `SELECT id::text, stage, round, status, updated_at FROM collab.gate
		WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid`,
		tenantID, GateSubjectRequirement, subjectID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]GateRecord, 0)
	for rows.Next() {
		var rec GateRecord
		if err := rows.Scan(&rec.ID, &rec.Stage, &rec.Round, &rec.Status, &rec.UpdatedAt); err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func loadLatestFinalAcceptancesPG(ctx context.Context, q PGExecutor, tenantID, subjectID string) ([]AcceptanceRecord, *Error) {
	rows, err := q.Query(ctx, `SELECT id::text, key, kind, status, round, updated_at FROM collab.acceptance
		WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid AND kind = $4::text`,
		tenantID, AcceptanceSubjectRequirement, subjectID, AcceptanceKindFinal)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]AcceptanceRecord, 0)
	for rows.Next() {
		var rec AcceptanceRecord
		if err := rows.Scan(&rec.ID, &rec.Key, &rec.Kind, &rec.Status, &rec.Round, &rec.UpdatedAt); err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGAcceptanceStore) Create(ctx context.Context, rec AcceptanceRecord, actorKind, actorID string, now time.Time) (AcceptanceCreateResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return AcceptanceCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	rec.Kind = strings.ToLower(strings.TrimSpace(rec.Kind))
	if !acceptanceKindValid(rec.Kind) {
		return AcceptanceCreateResult{}, ErrInvalidField("kind", "kind must be stage_acceptance, final_acceptance or user_final")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return AcceptanceCreateResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var reqState string
	var archived bool
	var handoverLock, reqTemplateID string
	err = tx.QueryRow(ctx, `SELECT state, archived_at IS NOT NULL, COALESCE(handover_lock_id::text, ''), COALESCE(template_id::text, '')
		FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`,
		rec.Scope.TenantID, rec.SubjectID).Scan(&reqState, &archived, &handoverLock, &reqTemplateID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return AcceptanceCreateResult{}, ErrNotFound()
		}
		return AcceptanceCreateResult{}, ErrInternal()
	}
	if archived {
		return AcceptanceCreateResult{}, requirementArchivedError()
	}
	if handoverLock != "" {
		return AcceptanceCreateResult{}, requirementLockedError()
	}
	if rec.RequirementState != "" && reqState != rec.RequirementState {
		return AcceptanceCreateResult{}, ErrInvalidEdge("requirement state changed; reload and retry")
	}
	if isClosedRequirementState(reqState) {
		return AcceptanceCreateResult{}, ErrInvalidEdge("requirement is closed and cannot open an acceptance stage")
	}
	if rec.Kind == AcceptanceKindFinal || rec.Kind == AcceptanceKindUserFinal {
		templateID := strings.TrimSpace(reqTemplateID)
		if templateID == "" {
			templateID = strings.TrimSpace(rec.TemplateID)
		}
		cfg, cfgErr := loadAcceptanceOrderConfigPG(ctx, tx, rec.Scope.TenantID, templateID)
		if cfgErr != nil {
			return AcceptanceCreateResult{}, cfgErr
		}
		if rec.Kind == AcceptanceKindFinal {
			gates, gateErr := loadLatestGateRecordsPG(ctx, tx, rec.Scope.TenantID, rec.SubjectID)
			if gateErr != nil {
				return AcceptanceCreateResult{}, gateErr
			}
			if orderErr := validateFinalAcceptanceOrder(cfg, latestGateRecordsByStage(gates)); orderErr != nil {
				return AcceptanceCreateResult{}, orderErr
			}
		} else {
			finals, finalErr := loadLatestFinalAcceptancesPG(ctx, tx, rec.Scope.TenantID, rec.SubjectID)
			if finalErr != nil {
				return AcceptanceCreateResult{}, finalErr
			}
			if orderErr := validateUserFinalAcceptanceOrder(cfg, latestAcceptanceRecordsByKey(finals)); orderErr != nil {
				return AcceptanceCreateResult{}, orderErr
			}
		}
	}

	var latestID, latestStatus string
	var latestRound int
	qerr := tx.QueryRow(ctx, `SELECT id::text, round, status FROM collab.acceptance
		WHERE tenant_id = $1::uuid AND subject_kind = $2::text AND subject_id = $3::uuid AND key = $4::text
		ORDER BY round DESC LIMIT 1 FOR UPDATE`,
		rec.Scope.TenantID, rec.SubjectKind, rec.SubjectID, rec.Key).Scan(&latestID, &latestRound, &latestStatus)
	round := 1
	prevID := ""
	if qerr == nil {
		if acceptanceIsPending(latestStatus) {
			return AcceptanceCreateResult{}, ErrInvalidEdge("acceptance already has an in-flight round")
		}
		if latestStatus == AcceptanceResultPassed || latestStatus == AcceptanceResultExempt {
			return AcceptanceCreateResult{}, ErrInvalidEdge(fmt.Sprintf("acceptance %q has already passed", rec.Key))
		}
		round = latestRound + 1
		prevID = latestID
	} else if !errors.Is(qerr, pgx.ErrNoRows) {
		return AcceptanceCreateResult{}, ErrInternal()
	}

	rec.Round = round
	rec.PreviousAcceptanceID = prevID
	rec.Assignees = dedupeStrings(rec.Assignees)
	rec.Roles = dedupeStrings(rec.Roles)
	if rec.Assignee == "" && len(rec.Assignees) > 0 {
		rec.Assignee = rec.Assignees[0]
	}
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.UpdatedBy = actorID
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = actorKind
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	if rec.Status == "" {
		rec.Status = AcceptanceResultPending
	}
	if rec.ReturnTo == "" {
		rec.ReturnTo = AcceptanceDefaultReturnTo
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	row := tx.QueryRow(ctx, `INSERT INTO collab.acceptance (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		subject_kind, subject_id, key, name, kind, round, template_id, template_version, template_rev,
		status, source, assignee, assignees, roles, criteria, evidence_required, proof, return_to, reason,
		decided_by, decided_at, baseline_id, baseline_no, previous_acceptance_id, created_by_kind
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10::uuid, $11::text, $12::text, $13::text, $14, $15::uuid, $16, $17,
		$18::text, $19::text, $20::uuid, $21::jsonb, $22::jsonb, $23::text, $24, $25::jsonb, $26::text, $27::text,
		$28::uuid, $29::timestamptz, $30::uuid, $31, $32::uuid, $33::text
	) RETURNING `+acceptanceSelectColumns,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actorID, now, rec.SubjectKind, rec.SubjectID, rec.Key, rec.Name, rec.Kind, rec.Round,
		rec.TemplateID, rec.TemplateVersion, rec.TemplateRev,
		rec.Status, rec.Source, nullableScopeUUID(rec.Assignee), acceptanceJSONArray(rec.Assignees), acceptanceJSONArray(rec.Roles),
		rec.Criteria, rec.EvidenceRequired, gateProofJSON(rec.Proof), rec.ReturnTo, rec.Reason,
		nullableScopeUUID(rec.DecidedBy), nullableTimeValue(rec.DecidedAt), nullableScopeUUID(rec.BaselineID),
		nullableBaselineNo(rec.BaselineNo), nullableScopeUUID(rec.PreviousAcceptanceID), rec.CreatedByKind,
	)
	stored, rawScanErr := scanAcceptance(row)
	if rawScanErr != nil {
		if isUniqueViolation(rawScanErr) {
			return AcceptanceCreateResult{}, ErrInvalidEdge("acceptance round already exists; reload and retry")
		}
		return AcceptanceCreateResult{}, ErrInternal()
	}
	event := buildAcceptanceCreatedEvent(stored, stored.CreatedByKind, actorID, now)
	notices := []string{}
	if acceptanceIsPending(stored.Status) {
		notices = stored.Assignees
	}
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, notices, actorID)
	if evErr != nil {
		return AcceptanceCreateResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return AcceptanceCreateResult{}, ErrInternal()
	}
	return AcceptanceCreateResult{Record: cloneAcceptanceRecord(stored), Event: event}, nil
}

func (s *PGAcceptanceStore) Decide(ctx context.Context, in AcceptanceDecisionInput) (AcceptanceDecideResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return AcceptanceDecideResult{}, ErrInternal()
	}
	if !ValidUUID(in.AcceptanceID) {
		return AcceptanceDecideResult{}, ErrNotFound()
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	in.Now = now
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return AcceptanceDecideResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tenantID := strings.TrimSpace(in.TenantID)
	subjectID := strings.TrimSpace(in.SubjectID)
	if tenantID == "" || subjectID == "" {
		if qerr := tx.QueryRow(ctx, `SELECT tenant_id::text, subject_id::text FROM collab.acceptance WHERE id = $1::uuid`, in.AcceptanceID).Scan(&tenantID, &subjectID); qerr != nil {
			if errors.Is(qerr, pgx.ErrNoRows) {
				return AcceptanceDecideResult{}, ErrNotFound()
			}
			return AcceptanceDecideResult{}, ErrInternal()
		}
	}
	var archived bool
	var handoverLock, reqTemplateID string
	if qerr := tx.QueryRow(ctx, `SELECT archived_at IS NOT NULL, COALESCE(handover_lock_id::text, ''), COALESCE(template_id::text, '')
		FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, subjectID).Scan(&archived, &handoverLock, &reqTemplateID); qerr != nil {
		if errors.Is(qerr, pgx.ErrNoRows) {
			return AcceptanceDecideResult{}, ErrNotFound()
		}
		return AcceptanceDecideResult{}, ErrInternal()
	}
	if archived {
		return AcceptanceDecideResult{}, requirementArchivedError()
	}
	if handoverLock != "" {
		return AcceptanceDecideResult{}, requirementLockedError()
	}
	var row pgx.Row
	if tenantID != "" {
		row = tx.QueryRow(ctx, `SELECT `+acceptanceSelectColumns+` FROM collab.acceptance WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, in.AcceptanceID, tenantID)
	} else {
		row = tx.QueryRow(ctx, `SELECT `+acceptanceSelectColumns+` FROM collab.acceptance WHERE id = $1::uuid FOR UPDATE`, in.AcceptanceID)
	}
	rec, scanErr := scanAcceptanceRow(row)
	if scanErr != nil {
		return AcceptanceDecideResult{}, scanErr
	}
	if rec.SubjectID != subjectID {
		return AcceptanceDecideResult{}, ErrNotFound()
	}
	if rec.Rev != in.ExpectedRev {
		return AcceptanceDecideResult{}, ErrRevConflict("")
	}
	plan, perr := planAcceptanceDecision(rec, in)
	if perr != nil {
		return AcceptanceDecideResult{}, perr
	}
	if rec.Kind == AcceptanceKindUserFinal {
		templateID := strings.TrimSpace(reqTemplateID)
		if templateID == "" {
			templateID = strings.TrimSpace(rec.TemplateID)
		}
		cfg, cfgErr := loadAcceptanceOrderConfigPG(ctx, tx, rec.Scope.TenantID, templateID)
		if cfgErr != nil {
			return AcceptanceDecideResult{}, cfgErr
		}
		finals, finalErr := loadLatestFinalAcceptancesPG(ctx, tx, rec.Scope.TenantID, rec.SubjectID)
		if finalErr != nil {
			return AcceptanceDecideResult{}, finalErr
		}
		if orderErr := validateUserFinalAcceptanceOrder(cfg, latestAcceptanceRecordsByKey(finals)); orderErr != nil {
			return AcceptanceDecideResult{}, orderErr
		}
	}
	hrow := tx.QueryRow(ctx, `UPDATE collab.acceptance SET
		status = $1::text, reason = $2::text, proof = $3::jsonb, return_to = $4::text,
		decided_by = $5::uuid, decided_at = $6::timestamptz,
		rev = rev + 1, updated_by = $7::uuid, updated_at = $8::timestamptz
	WHERE tenant_id = $9::uuid AND id = $10::uuid AND rev = $11
	RETURNING `+acceptanceSelectColumns,
		plan.Status, plan.Reason, gateProofJSON(plan.Proof), plan.ReturnTo,
		nullableScopeUUID(plan.DecidedBy), nullableTimeValue(plan.DecidedAt),
		in.ActorID, now, rec.Scope.TenantID, rec.ID, in.ExpectedRev,
	)
	stored, uErr := scanAcceptanceRow(hrow)
	if uErr != nil {
		if uErr.Code == CodeNotFound {
			return AcceptanceDecideResult{}, ErrRevConflict("")
		}
		return AcceptanceDecideResult{}, uErr
	}
	event := buildAcceptanceDecisionEvent(stored, plan, in)
	event, evErr := pgAppendHandoverEvent(ctx, tx, event, plan.NoticeUsers, in.ActorID)
	if evErr != nil {
		return AcceptanceDecideResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return AcceptanceDecideResult{}, ErrInternal()
	}
	return AcceptanceDecideResult{
		Record: cloneAcceptanceRecord(stored),
		Event:  event,
		Plan:   plan,
	}, nil
}

func (s *PGAcceptanceStore) ListEvents(ctx context.Context, tenantID, stream string) ([]AcceptanceEvent, *Error) {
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
	out := make([]AcceptanceEvent, 0)
	for rows.Next() {
		var ev AcceptanceEvent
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

func (s *PGAcceptanceStore) ListNotices(ctx context.Context, tenantID, userID string) ([]AcceptanceNotice, *Error) {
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
	out := make([]AcceptanceNotice, 0)
	for rows.Next() {
		var notice AcceptanceNotice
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
