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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func scopeListFilter(sb *strings.Builder, scope Scope, args *[]any, next int) int {
	switch scope.Kind {
	case ScopeKindWorkspace:
		sb.WriteString(fmt.Sprintf(` AND workspace_id = $%d::uuid AND scope_kind IN ('workspace', 'project')`, next))
		*args = append(*args, scope.WorkspaceID)
		next++
	case ScopeKindProject:
		sb.WriteString(fmt.Sprintf(` AND scope_kind = 'project' AND workspace_id = $%d::uuid AND project_id = $%d::uuid`, next, next+1))
		*args = append(*args, scope.WorkspaceID, scope.ProjectID)
		next += 2
	}
	return next
}

func mapEpicSolutionPGError(err error, unique map[string]*Error) *Error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound()
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			if mapped, ok := unique[pgErr.ConstraintName]; ok {
				return mapped
			}
			return ErrInvalidField("", "duplicate resource")
		case "23514", "23502", "22P02":
			return ErrInvalidField("", "invalid field value")
		}
	}
	return ErrInternal()
}

// ---- epic PG store ----

const epicColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	code, title, state, baseline_id::text, requirement_id::text, COALESCE(owner_id::text, ''), followers_json, progress,
	rev, created_by::text, updated_by::text, created_at, updated_at, archived_at, COALESCE(archived_by::text, '')`

func scanEpic(row interface{ Scan(dest ...any) error }) (EpicRecord, error) {
	var rec EpicRecord
	var followersJSON []byte
	var archivedAt pgtype.Timestamptz
	err := row.Scan(&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, new(string),
		&rec.Code, &rec.Title, &rec.State, &rec.BaselineID, &rec.RequirementID, &rec.OwnerID, &followersJSON, &rec.Progress,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt, &archivedAt, &rec.ArchivedBy)
	if err != nil {
		return EpicRecord{}, err
	}
	_ = json.Unmarshal(followersJSON, &rec.Followers)
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		rec.ArchivedAt = &t
	}
	return rec, nil
}

func scanEpicRow(row interface{ Scan(dest ...any) error }) (EpicRecord, *Error) {
	rec, err := scanEpic(row)
	if err == nil {
		return rec, nil
	}
	return EpicRecord{}, mapEpicSolutionPGError(err, nil)
}

// PGEpicStore persists epics in collab.epic.
type PGEpicStore struct {
	db PGExecutor
	tx PGTxBeginner
}

var _ EpicStore = (*PGEpicStore)(nil)

func NewPGEpicStore(db PGExecutor) *PGEpicStore { return NewPGEpicStoreWithTx(db, nil) }

func NewPGEpicStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGEpicStore {
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGEpicStore{db: db, tx: tx}
}

func (s *PGEpicStore) Create(ctx context.Context, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error) {
	if s == nil || s.db == nil {
		return EpicRecord{}, ErrInternal()
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	code := strings.TrimSpace(rec.Code)
	if code == "" {
		code = epicCodeForID(rec.ID)
	}
	rec.Code = code
	if rec.State == "" {
		rec.State = EpicStateDraft
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	followers, _ := json.Marshal(append([]string{}, rec.Followers...))
	if rec.Followers == nil {
		followers = []byte("[]")
	}
	query := `INSERT INTO collab.epic (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		code, title, state, baseline_id, requirement_id, owner_id, followers_json, progress
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10::text, $11::text, $12::uuid, $13::uuid, $14::uuid, $15::jsonb, $16
	) RETURNING ` + epicColumns
	row := s.db.QueryRow(ctx, query,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.Code, rec.Title, rec.State, rec.BaselineID, rec.RequirementID, nullableScopeUUID(rec.OwnerID), followers, rec.Progress)
	out, err := scanEpic(row)
	if err != nil {
		return EpicRecord{}, mapEpicSolutionPGError(err, map[string]*Error{
			"epic_tenant_code_unique": ErrInvalidField("code", "epic code already exists"),
		})
	}
	return out, nil
}

func (s *PGEpicStore) GetByID(ctx context.Context, id string) (EpicRecord, *Error) {
	if s == nil || s.db == nil {
		return EpicRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return EpicRecord{}, ErrNotFound()
	}
	return scanEpicRow(s.db.QueryRow(ctx, `SELECT `+epicColumns+` FROM collab.epic WHERE id = $1::uuid`, id))
}

func (s *PGEpicStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error) {
	if s == nil || s.db == nil {
		return EpicRecord{}, ErrInternal()
	}
	if !ValidUUID(id) || !ValidUUID(tenantID) {
		return EpicRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	followers, _ := json.Marshal(append([]string{}, rec.Followers...))
	if rec.Followers == nil {
		followers = []byte("[]")
	}
	row := s.db.QueryRow(ctx, `UPDATE collab.epic SET
		title = $3::text, state = $4::text, owner_id = $5::uuid, followers_json = $6::jsonb, progress = $7,
		rev = rev + 1, updated_by = $8::uuid, updated_at = $9::timestamptz
		WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND rev = $10
		RETURNING `+epicColumns,
		id, tenantID, rec.Title, rec.State, nullableScopeUUID(rec.OwnerID), followers, rec.Progress, nullableScopeUUID(actor), now.UTC(), expectedRev)
	out, err := scanEpic(row)
	if err == nil {
		return out, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		current, gerr := s.GetByID(ctx, id)
		if gerr != nil || current.Scope.TenantID != tenantID {
			return EpicRecord{}, ErrNotFound()
		}
		if current.Archived() {
			return EpicRecord{}, ErrInvalidEdge("epic is archived")
		}
		return EpicRecord{}, ErrRevConflict("")
	}
	return EpicRecord{}, mapEpicSolutionPGError(err, nil)
}

func (s *PGEpicStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (EpicRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return EpicRecord{}, ErrInternal()
	}
	if !ValidUUID(id) || !ValidUUID(tenantID) {
		return EpicRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return EpicRecord{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Fixed lock order: lock the epic row before reading solution/story
	// references so archive serializes with reference writers that lock the
	// parent epic first.
	current, err := scanEpic(tx.QueryRow(ctx, `SELECT `+epicColumns+` FROM collab.epic
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, id, tenantID))
	if err != nil {
		return EpicRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if current.Archived() {
		return EpicRecord{}, ErrInvalidEdge("epic is already archived")
	}
	if current.Rev != expectedRev {
		return EpicRecord{}, ErrRevConflict("")
	}
	var hasSolutions, hasStories bool
	if err := tx.QueryRow(ctx, `SELECT
		EXISTS(SELECT 1 FROM collab.solution WHERE tenant_id = $1::uuid AND epic_id = $2::uuid AND archived_at IS NULL),
		EXISTS(SELECT 1 FROM collab.story WHERE tenant_id = $1::uuid AND epic_id = $2::uuid AND archived_at IS NULL)`,
		tenantID, id).Scan(&hasSolutions, &hasStories); err != nil {
		return EpicRecord{}, ErrInternal()
	}
	if hasSolutions || hasStories {
		return EpicRecord{}, ErrInvalidEdge("epic has associated solution versions or stories and cannot be archived")
	}
	row := tx.QueryRow(ctx, `UPDATE collab.epic SET
		archived_at = $3::timestamptz, archived_by = $4::uuid, rev = rev + 1, updated_by = $4::uuid, updated_at = $3::timestamptz
		WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND rev = $5
		RETURNING `+epicColumns,
		id, tenantID, now.UTC(), nullableScopeUUID(actor), expectedRev)
	out, err := scanEpic(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return EpicRecord{}, ErrRevConflict("")
		}
		return EpicRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if err := tx.Commit(ctx); err != nil {
		return EpicRecord{}, ErrInternal()
	}
	return out, nil
}

func (s *PGEpicStore) List(ctx context.Context, tenantID string, scope Scope, filter EpicFilter) ([]EpicRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + epicColumns + ` FROM collab.epic WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := scopeListFilter(&sb, scope, &args, 2)
	if !filter.IncludeArchive {
		sb.WriteString(` AND archived_at IS NULL`)
	}
	if filter.RequirementID != "" {
		sb.WriteString(fmt.Sprintf(` AND requirement_id = $%d::uuid`, next))
		args = append(args, filter.RequirementID)
		next++
	}
	if filter.BaselineID != "" {
		sb.WriteString(fmt.Sprintf(` AND baseline_id = $%d::uuid`, next))
		args = append(args, filter.BaselineID)
		next++
	}
	if filter.State != "" {
		sb.WriteString(fmt.Sprintf(` AND state = $%d::text`, next))
		args = append(args, filter.State)
		next++
	}
	if filter.OwnerID != "" {
		sb.WriteString(fmt.Sprintf(` AND owner_id = $%d::uuid`, next))
		args = append(args, filter.OwnerID)
		next++
	}
	appendQCondition(&sb, "id", []string{"title", "code"}, filter.Q, &args, &next)
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []EpicRecord{}
	for rows.Next() {
		rec, err := scanEpic(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

// ---- solution PG store ----

const solutionColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	epic_id::text, type, no, tag, reason, COALESCE(file_id::text, ''), active,
	COALESCE(activated_by::text, ''), activated_at, activation_reason,
	rev, created_by::text, updated_by::text, created_at, updated_at, archived_at, COALESCE(archived_by::text, '')`

func scanSolution(row interface{ Scan(dest ...any) error }) (SolutionRecord, error) {
	var rec SolutionRecord
	var activatedAt, archivedAt pgtype.Timestamptz
	err := row.Scan(&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, new(string),
		&rec.EpicID, &rec.Type, &rec.No, &rec.Tag, &rec.Reason, &rec.FileID, &rec.Active,
		&rec.ActivatedBy, &activatedAt, &rec.ActivationReason,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt, &archivedAt, &rec.ArchivedBy)
	if err != nil {
		return SolutionRecord{}, err
	}
	if activatedAt.Valid {
		t := activatedAt.Time
		rec.ActivatedAt = &t
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		rec.ArchivedAt = &t
	}
	return rec, nil
}

func scanSolutionRow(row interface{ Scan(dest ...any) error }) (SolutionRecord, *Error) {
	rec, err := scanSolution(row)
	if err == nil {
		return rec, nil
	}
	return SolutionRecord{}, mapEpicSolutionPGError(err, nil)
}

func solutionUniqueErrors() map[string]*Error {
	return map[string]*Error{
		"solution_epic_type_no_unique": ErrInvalidField("no", "version number already exists for this epic and type"),
		"solution_active_unique":       ErrRevConflict("another solution version is already active for this epic and type"),
	}
}

// PGSolutionStore persists solution versions in collab.solution.
type PGSolutionStore struct {
	db PGExecutor
	tx PGTxBeginner
}

var _ SolutionStore = (*PGSolutionStore)(nil)

func NewPGSolutionStore(db PGExecutor) *PGSolutionStore { return NewPGSolutionStoreWithTx(db, nil) }

func NewPGSolutionStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGSolutionStore {
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGSolutionStore{db: db, tx: tx}
}

func (s *PGSolutionStore) Create(ctx context.Context, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return SolutionRecord{}, ErrInternal()
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return SolutionRecord{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Fixed lock order: lock and re-check the parent epic in the same
	// transaction before inserting so creation serializes with epic archival.
	var epicTenant string
	var epicArchivedAt pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `SELECT tenant_id::text, archived_at FROM collab.epic
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, rec.EpicID, rec.Scope.TenantID).Scan(&epicTenant, &epicArchivedAt); err != nil {
		return SolutionRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if epicTenant != rec.Scope.TenantID {
		return SolutionRecord{}, ErrNotFound()
	}
	if epicArchivedAt.Valid {
		return SolutionRecord{}, ErrInvalidEdge("epic is archived")
	}
	row := tx.QueryRow(ctx, `INSERT INTO collab.solution (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		epic_id, type, no, tag, reason, file_id, active
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::text, $11::text, $12::text, $13::text, $14::uuid, $15
	) RETURNING `+solutionColumns,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.EpicID, rec.Type, rec.No, rec.Tag, rec.Reason, nullableScopeUUID(rec.FileID), rec.Active)
	out, err := scanSolution(row)
	if err != nil {
		return SolutionRecord{}, mapEpicSolutionPGError(err, solutionUniqueErrors())
	}
	if err := tx.Commit(ctx); err != nil {
		return SolutionRecord{}, ErrInternal()
	}
	return out, nil
}

func (s *PGSolutionStore) GetByID(ctx context.Context, id string) (SolutionRecord, *Error) {
	if s == nil || s.db == nil {
		return SolutionRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return SolutionRecord{}, ErrNotFound()
	}
	return scanSolutionRow(s.db.QueryRow(ctx, `SELECT `+solutionColumns+` FROM collab.solution WHERE id = $1::uuid`, id))
}

func (s *PGSolutionStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error) {
	if s == nil || s.db == nil {
		return SolutionRecord{}, ErrInternal()
	}
	if !ValidUUID(id) || !ValidUUID(tenantID) {
		return SolutionRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	row := s.db.QueryRow(ctx, `UPDATE collab.solution SET
		no = $3::text, tag = $4::text, reason = $5::text, file_id = $6::uuid,
		rev = rev + 1, updated_by = $7::uuid, updated_at = $8::timestamptz
		WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND rev = $9
		RETURNING `+solutionColumns,
		id, tenantID, rec.No, rec.Tag, rec.Reason, nullableScopeUUID(rec.FileID), nullableScopeUUID(actor), now.UTC(), expectedRev)
	out, err := scanSolution(row)
	if err == nil {
		return out, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		current, gerr := s.GetByID(ctx, id)
		if gerr != nil || current.Scope.TenantID != tenantID {
			return SolutionRecord{}, ErrNotFound()
		}
		if current.Archived() {
			return SolutionRecord{}, ErrInvalidEdge("solution version is archived")
		}
		return SolutionRecord{}, ErrRevConflict("")
	}
	return SolutionRecord{}, mapEpicSolutionPGError(err, solutionUniqueErrors())
}

func (s *PGSolutionStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (SolutionRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return SolutionRecord{}, ErrInternal()
	}
	if !ValidUUID(id) || !ValidUUID(tenantID) {
		return SolutionRecord{}, ErrNotFound()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return SolutionRecord{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Fixed lock order: epic -> solution -> story reference check. Reference
	// writers take the same parent epic lock before touching children.
	peek, peekErr := scanSolution(tx.QueryRow(ctx, `SELECT `+solutionColumns+` FROM collab.solution
		WHERE id = $1::uuid AND tenant_id = $2::uuid`, id, tenantID))
	if peekErr != nil {
		return SolutionRecord{}, mapEpicSolutionPGError(peekErr, nil)
	}
	var lockedEpic string
	if err := tx.QueryRow(ctx, `SELECT id::text FROM collab.epic
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, peek.EpicID, tenantID).Scan(&lockedEpic); err != nil {
		return SolutionRecord{}, mapEpicSolutionPGError(err, nil)
	}
	current, scanErr := scanSolution(tx.QueryRow(ctx, `SELECT `+solutionColumns+` FROM collab.solution
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, id, tenantID))
	if scanErr != nil {
		return SolutionRecord{}, mapEpicSolutionPGError(scanErr, nil)
	}
	if current.Archived() {
		return SolutionRecord{}, ErrInvalidEdge("solution version is already archived")
	}
	if current.Rev != expectedRev {
		return SolutionRecord{}, ErrRevConflict("")
	}
	if !solutionIsDraft(current) {
		return SolutionRecord{}, ErrInvalidEdge("only unactivated draft solution versions can be archived")
	}
	var referenced bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM collab.story
		WHERE tenant_id = $1::uuid AND archived_at IS NULL AND solution_refs_json ? $2::text)`,
		tenantID, id).Scan(&referenced); err != nil {
		return SolutionRecord{}, ErrInternal()
	}
	if referenced {
		return SolutionRecord{}, ErrInvalidEdge("solution version is referenced by stories and cannot be archived")
	}
	out, err := scanSolution(tx.QueryRow(ctx, `UPDATE collab.solution SET
		active = FALSE, archived_at = $3::timestamptz, archived_by = $4::uuid,
		rev = rev + 1, updated_by = $4::uuid, updated_at = $3::timestamptz
		WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND rev = $5
		RETURNING `+solutionColumns,
		id, tenantID, now.UTC(), nullableScopeUUID(actor), expectedRev))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SolutionRecord{}, ErrRevConflict("")
		}
		return SolutionRecord{}, mapEpicSolutionPGError(err, solutionUniqueErrors())
	}
	if err := tx.Commit(ctx); err != nil {
		return SolutionRecord{}, ErrInternal()
	}
	return out, nil
}

func (s *PGSolutionStore) List(ctx context.Context, tenantID string, scope Scope, filter SolutionFilter) ([]SolutionRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + solutionColumns + ` FROM collab.solution WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := scopeListFilter(&sb, scope, &args, 2)
	if !filter.IncludeArchive {
		sb.WriteString(` AND archived_at IS NULL`)
	}
	if filter.EpicID != "" {
		sb.WriteString(fmt.Sprintf(` AND epic_id = $%d::uuid`, next))
		args = append(args, filter.EpicID)
		next++
	}
	if filter.Type != "" {
		sb.WriteString(fmt.Sprintf(` AND type = $%d::text`, next))
		args = append(args, filter.Type)
		next++
	}
	appendQCondition(&sb, "id", []string{"no", "tag", "type"}, filter.Q, &args, &next)
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY created_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []SolutionRecord{}
	for rows.Next() {
		rec, err := scanSolution(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

func (s *PGSolutionStore) Activate(ctx context.Context, in SolutionActivateInput) (SolutionActivateResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return SolutionActivateResult{}, ErrInternal()
	}
	if !ValidUUID(in.SolutionID) || !ValidUUID(in.TenantID) {
		return SolutionActivateResult{}, ErrNotFound()
	}
	now := in.Now.UTC()
	if in.Now.IsZero() {
		now = time.Now().UTC()
	}
	run := func(db PGExecutor) (SolutionActivateResult, *Error) {
		// Read the target without a row lock first only to find its epic. The
		// transaction then locks the epic row before any solution row, so two
		// concurrent activations for the same epic serialize on the epic lock
		// instead of deadlocking while each holds a different solution row.
		peek, err := scanSolution(db.QueryRow(ctx, `SELECT `+solutionColumns+` FROM collab.solution WHERE id = $1::uuid AND tenant_id = $2::uuid`, in.SolutionID, in.TenantID))
		if err != nil {
			return SolutionActivateResult{}, mapEpicSolutionPGError(err, nil)
		}
		var lockedEpic string
		if err := db.QueryRow(ctx, `SELECT id::text FROM collab.epic WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, peek.EpicID, in.TenantID).Scan(&lockedEpic); err != nil {
			return SolutionActivateResult{}, mapEpicSolutionPGError(err, nil)
		}
		prevActive, err := scanSolution(db.QueryRow(ctx, `SELECT `+solutionColumns+` FROM collab.solution
			WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, in.SolutionID, in.TenantID))
		if err != nil {
			return SolutionActivateResult{}, mapEpicSolutionPGError(err, nil)
		}
		if prevActive.Archived() {
			return SolutionActivateResult{}, ErrInvalidEdge("archived solution version cannot be activated")
		}
		if prevActive.Rev != in.ExpectedRev {
			return SolutionActivateResult{}, ErrRevConflict("")
		}
		target := prevActive
		rows, qerr := db.Query(ctx, `UPDATE collab.solution SET
			active = FALSE, rev = rev + 1, updated_by = $3::uuid, updated_at = $4::timestamptz
			WHERE tenant_id = $1::uuid AND epic_id = $2::uuid AND type = $5::text
				AND active AND archived_at IS NULL AND id <> $6::uuid
			RETURNING `+solutionColumns,
			in.TenantID, target.EpicID, nullableScopeUUID(in.ActorID), now, target.Type, target.ID)
		if qerr != nil {
			return SolutionActivateResult{}, ErrInternal()
		}
		deactivated := []SolutionRecord{}
		for rows.Next() {
			rec, scanErr := scanSolution(rows)
			if scanErr != nil {
				rows.Close()
				return SolutionActivateResult{}, ErrInternal()
			}
			deactivated = append(deactivated, rec)
		}
		if rerr := rows.Err(); rerr != nil {
			rows.Close()
			return SolutionActivateResult{}, ErrInternal()
		}
		rows.Close()
		updated, err := scanSolution(db.QueryRow(ctx, `UPDATE collab.solution SET
			active = TRUE, activated_by = $3::uuid, activated_at = $4::timestamptz, activation_reason = $5::text,
			rev = rev + 1, updated_by = $3::uuid, updated_at = $4::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND rev = $6
			RETURNING `+solutionColumns,
			target.ID, in.TenantID, nullableScopeUUID(in.ActorID), now, in.Reason, prevActive.Rev))
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return SolutionActivateResult{}, ErrRevConflict("")
			}
			return SolutionActivateResult{}, mapEpicSolutionPGError(err, solutionUniqueErrors())
		}
		sortSolutionRecords(deactivated)
		return SolutionActivateResult{Solution: updated, Deactivated: deactivated}, nil
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return SolutionActivateResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	result, opErr := run(tx)
	if opErr != nil {
		return SolutionActivateResult{}, opErr
	}
	if err := tx.Commit(ctx); err != nil {
		return SolutionActivateResult{}, ErrInternal()
	}
	return result, nil
}

// ---- story read-core PG store ----

const storyColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	epic_id::text, type, title, description, state, COALESCE(owner_type::text, ''), COALESCE(owner_id::text, ''),
	followers_json, solution_refs_json, criteria_json, custom_json, state_linkage_json, COALESCE(baseline_id::text, ''), progress,
	COALESCE(dispatch_assignee_type, ''), COALESCE(dispatch_assignee_id::text, ''), dispatch_stage, COALESCE(dispatched_by::text, ''), dispatched_at,
	rev, created_by::text, updated_by::text, created_at, updated_at, archived_at, COALESCE(archived_by::text, '')`

func scanStory(row interface{ Scan(dest ...any) error }) (StoryRecord, error) {
	var rec StoryRecord
	var followersJSON, refsJSON, criteriaJSON, customJSON, linkageJSON []byte
	var archivedAt, dispatchedAt pgtype.Timestamptz
	err := row.Scan(&rec.ID, &rec.Scope.TenantID, &rec.Scope.Kind, &rec.Scope.WorkspaceID, &rec.Scope.ProjectID, new(string),
		&rec.EpicID, &rec.Type, &rec.Title, &rec.Description, &rec.State, &rec.OwnerType, &rec.OwnerID,
		&followersJSON, &refsJSON, &criteriaJSON, &customJSON, &linkageJSON, &rec.BaselineID, &rec.Progress,
		&rec.DispatchAssigneeType, &rec.DispatchAssigneeID, &rec.DispatchStage, &rec.DispatchedBy, &dispatchedAt,
		&rec.Rev, &rec.CreatedBy, &rec.UpdatedBy, &rec.CreatedAt, &rec.UpdatedAt, &archivedAt, &rec.ArchivedBy)
	if err != nil {
		return StoryRecord{}, err
	}
	_ = json.Unmarshal(followersJSON, &rec.Followers)
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	_ = json.Unmarshal(refsJSON, &rec.SolutionRefs)
	if rec.SolutionRefs == nil {
		rec.SolutionRefs = []string{}
	}
	_ = json.Unmarshal(criteriaJSON, &rec.Criteria)
	if rec.Criteria == nil {
		rec.Criteria = []string{}
	}
	_ = json.Unmarshal(customJSON, &rec.Custom)
	if rec.Custom == nil {
		rec.Custom = map[string]any{}
	}
	_ = json.Unmarshal(linkageJSON, &rec.StateLinkage)
	if rec.StateLinkage == nil {
		rec.StateLinkage = map[string]string{}
	}
	if archivedAt.Valid {
		t := archivedAt.Time
		rec.ArchivedAt = &t
	}
	if dispatchedAt.Valid {
		t := dispatchedAt.Time
		rec.DispatchedAt = &t
	}
	return rec, nil
}

func scanStoryRow(row interface{ Scan(dest ...any) error }) (StoryRecord, *Error) {
	rec, err := scanStory(row)
	if err == nil {
		return rec, nil
	}
	return StoryRecord{}, mapEpicSolutionPGError(err, nil)
}

// PGStoryStore persists stories, links, dispatch, and evidence in the
// isolated collab schema.
type PGStoryStore struct {
	db       PGExecutor
	tx       PGTxBeginner
	upstream *PGStoryUpstreamPort
}

var _ StoryDeliveryStore = (*PGStoryStore)(nil)

func NewPGStoryStore(db PGExecutor) *PGStoryStore { return NewPGStoryStoreWithTx(db, nil) }

func NewPGStoryStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGStoryStore {
	db = bindTxDB(db)
	if tx == nil {
		if beginner, ok := db.(PGTxBeginner); ok {
			tx = beginner
		}
	}
	return &PGStoryStore{db: db, tx: bindTxStarter(tx)}
}

// SetUpstreamPort wires the read-only PostgreSQL upstream adapter so story
// transactions can revalidate mutable issue targets after taking the epic lock.
func (s *PGStoryStore) SetUpstreamPort(port *PGStoryUpstreamPort) {
	if s != nil {
		s.upstream = port
	}
}

func (s *PGStoryStore) Create(ctx context.Context, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return StoryRecord{}, ErrInternal()
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Type == "" {
		rec.Type = StoryTypeUser
	}
	if rec.State == "" {
		rec.State = EpicStateDraft
	}
	if rec.Description != "" && len(rec.Description) > maxStoryDescriptionBytes {
		return StoryRecord{}, ErrInvalidField("description", "description must be at most 20000 characters")
	}
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	if rec.SolutionRefs == nil {
		rec.SolutionRefs = []string{}
	}
	if rec.Criteria == nil {
		rec.Criteria = []string{}
	}
	if rec.Custom == nil {
		rec.Custom = map[string]any{}
	}
	if rec.StateLinkage == nil {
		rec.StateLinkage = map[string]string{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	followers, _ := json.Marshal(rec.Followers)
	refs, _ := json.Marshal(rec.SolutionRefs)
	criteria, _ := json.Marshal(rec.Criteria)
	custom, _ := json.Marshal(rec.Custom)
	linkage, _ := json.Marshal(rec.StateLinkage)
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return StoryRecord{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Fixed lock order: lock the parent epic before inserting the story so
	// story creation serializes with epic archive and solution reference checks.
	var epicTenant string
	var epicArchivedAt pgtype.Timestamptz
	if err := tx.QueryRow(ctx, `SELECT tenant_id::text, archived_at FROM collab.epic
		WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, rec.EpicID, rec.Scope.TenantID).Scan(&epicTenant, &epicArchivedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return StoryRecord{}, withEpicNotFoundField(ErrNotFound())
		}
		return StoryRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if epicTenant != rec.Scope.TenantID {
		return StoryRecord{}, withEpicNotFoundField(ErrNotFound())
	}
	if epicArchivedAt.Valid {
		return StoryRecord{}, epicArchivedError()
	}
	if refErr := validateStorySolutionRefsTx(ctx, tx, rec.Scope.TenantID, rec.EpicID, rec.SolutionRefs); refErr != nil {
		return StoryRecord{}, refErr
	}
	row := tx.QueryRow(ctx, `INSERT INTO collab.story (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		epic_id, type, title, description, state, owner_type, owner_id, followers_json, solution_refs_json,
		criteria_json, custom_json, state_linkage_json, baseline_id, progress,
		dispatch_assignee_type, dispatch_assignee_id, dispatch_stage, dispatched_by, dispatched_at
	) VALUES (
		$1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::uuid, $10::text, $11::text, $12::text, $13::text, NULLIF($14::text, ''), $15::uuid, $16::jsonb, $17::jsonb,
		$18::jsonb, $19::jsonb, $20::jsonb, $21::uuid, $22,
		NULLIF($23::text, ''), $24::uuid, $25::text, $26::uuid, $27::timestamptz
	) RETURNING `+storyColumns,
		rec.ID, rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		actor, now.UTC(), rec.EpicID, rec.Type, rec.Title, rec.Description, rec.State, rec.OwnerType, nullableScopeUUID(rec.OwnerID), followers, refs,
		criteria, custom, linkage, nullableScopeUUID(rec.BaselineID), rec.Progress,
		rec.DispatchAssigneeType, nullableScopeUUID(rec.DispatchAssigneeID), rec.DispatchStage, nullableScopeUUID(rec.DispatchedBy), rec.DispatchedAt)
	out, err := scanStory(row)
	if err != nil {
		return StoryRecord{}, mapEpicSolutionPGError(err, nil)
	}
	if epicState := storyLinkedEpicState(out); epicState != "" {
		if _, err := tx.Exec(ctx, `UPDATE collab.epic SET state = $3::text, rev = rev + 1,
			updated_by = $4::uuid, updated_at = $5::timestamptz
			WHERE id = $1::uuid AND tenant_id = $2::uuid AND archived_at IS NULL AND state <> $3::text`,
			out.EpicID, out.Scope.TenantID, epicState, actor, now.UTC()); err != nil {
			return StoryRecord{}, ErrInternal()
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return StoryRecord{}, ErrInternal()
	}
	return out, nil
}

func (s *PGStoryStore) GetByID(ctx context.Context, id string) (StoryRecord, *Error) {
	if s == nil || s.db == nil {
		return StoryRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return StoryRecord{}, ErrNotFound()
	}
	return scanStoryRow(s.db.QueryRow(ctx, `SELECT `+storyColumns+` FROM collab.story WHERE id = $1::uuid`, id))
}

func (s *PGStoryStore) List(ctx context.Context, tenantID string, scope Scope, filter StoryFilter) ([]StoryRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	var sb strings.Builder
	sb.WriteString(`SELECT ` + storyColumns + ` FROM collab.story WHERE tenant_id = $1::uuid`)
	args := []any{tenantID}
	next := scopeListFilter(&sb, scope, &args, 2)
	if !filter.IncludeArchive {
		sb.WriteString(` AND archived_at IS NULL`)
	}
	if filter.EpicID != "" {
		sb.WriteString(fmt.Sprintf(` AND epic_id = $%d::uuid`, next))
		args = append(args, filter.EpicID)
		next++
	}
	if len(filter.EpicIDs) > 0 {
		sb.WriteString(fmt.Sprintf(` AND epic_id::text = ANY($%d::text[])`, next))
		args = append(args, filter.EpicIDs)
		next++
	}
	if filter.BaselineID != "" {
		sb.WriteString(fmt.Sprintf(` AND baseline_id = $%d::uuid`, next))
		args = append(args, filter.BaselineID)
		next++
	}
	if filter.Type != "" {
		sb.WriteString(fmt.Sprintf(` AND type = $%d::text`, next))
		args = append(args, filter.Type)
		next++
	}
	if filter.State != "" {
		sb.WriteString(fmt.Sprintf(` AND state = $%d::text`, next))
		args = append(args, filter.State)
		next++
	}
	if filter.OwnerID != "" {
		sb.WriteString(fmt.Sprintf(` AND owner_id = $%d::uuid`, next))
		args = append(args, filter.OwnerID)
		next++
	}
	if filter.SolutionRef != "" {
		sb.WriteString(fmt.Sprintf(` AND solution_refs_json ? $%d::text`, next))
		args = append(args, filter.SolutionRef)
		next++
	}
	if filter.IssueID != "" {
		sb.WriteString(fmt.Sprintf(` AND (EXISTS (SELECT 1 FROM collab.work_link wl WHERE wl.tenant_id = collab.story.tenant_id AND wl.story_id = collab.story.id AND wl.issue_id = $%d::uuid)
			OR EXISTS (SELECT 1 FROM collab.evidence ev WHERE ev.tenant_id = collab.story.tenant_id AND ev.story_id = collab.story.id AND ev.issue_id = $%d::uuid))`, next, next))
		args = append(args, filter.IssueID)
		next++
	}
	if filter.IterationID != "" {
		sb.WriteString(fmt.Sprintf(` AND EXISTS (SELECT 1 FROM collab.work_link wl WHERE wl.tenant_id = collab.story.tenant_id AND wl.story_id = collab.story.id AND wl.iteration_id = $%d::uuid)`, next))
		args = append(args, filter.IterationID)
		next++
	}
	if filter.ReleaseID != "" {
		sb.WriteString(fmt.Sprintf(` AND EXISTS (SELECT 1 FROM collab.work_link wl WHERE wl.tenant_id = collab.story.tenant_id AND wl.story_id = collab.story.id AND wl.release_id = $%d::uuid)`, next))
		args = append(args, filter.ReleaseID)
		next++
	}
	if filter.RunID != "" || filter.RunIssueID != "" {
		clauses := []string{}
		if filter.RunID != "" {
			clauses = append(clauses, fmt.Sprintf(`EXISTS (SELECT 1 FROM collab.evidence ev WHERE ev.tenant_id = collab.story.tenant_id AND ev.story_id = collab.story.id AND ev.run_id = $%d::uuid)`, next))
			args = append(args, filter.RunID)
			next++
		}
		if filter.RunIssueID != "" {
			clauses = append(clauses, fmt.Sprintf(`EXISTS (SELECT 1 FROM collab.work_link wl WHERE wl.tenant_id = collab.story.tenant_id AND wl.story_id = collab.story.id AND wl.issue_id = $%d::uuid)`, next))
			args = append(args, filter.RunIssueID)
			next++
		}
		sb.WriteString(` AND (` + strings.Join(clauses, " OR ") + `)`)
	}
	if filter.PRID != "" || filter.PRIssueID != "" {
		clauses := []string{}
		if filter.PRID != "" {
			clauses = append(clauses, fmt.Sprintf(`EXISTS (SELECT 1 FROM collab.evidence ev WHERE ev.tenant_id = collab.story.tenant_id AND ev.story_id = collab.story.id AND ev.pr_id = $%d::uuid)`, next))
			args = append(args, filter.PRID)
			next++
		}
		if filter.PRIssueID != "" {
			clauses = append(clauses, fmt.Sprintf(`EXISTS (SELECT 1 FROM collab.work_link wl WHERE wl.tenant_id = collab.story.tenant_id AND wl.story_id = collab.story.id AND wl.issue_id = $%d::uuid)`, next))
			args = append(args, filter.PRIssueID)
			next++
		}
		sb.WriteString(` AND (` + strings.Join(clauses, " OR ") + `)`)
	}
	appendQCondition(&sb, "id", []string{"title"}, filter.Q, &args, &next)
	appendIDCondition(&sb, filter.IDs, &args, &next)
	sb.WriteString(` ORDER BY updated_at DESC, id DESC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []StoryRecord{}
	for rows.Next() {
		rec, err := scanStory(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}
