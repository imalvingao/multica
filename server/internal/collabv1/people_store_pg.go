package collabv1

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// PeopleDB is the database surface used by PGPeopleStore. It is satisfied by
// *pgxpool.Pool, pgx.Tx and the handler's DB executor.
type PeopleDB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type peopleTxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// PGPeopleStore persists the people organization slice in the collab schema.
type PGPeopleStore struct {
	db PeopleDB
}

// NewPGPeopleStore creates a PostgreSQL-backed PeopleStore.
func NewPGPeopleStore(db PeopleDB) *PGPeopleStore { return &PGPeopleStore{db: bindTxDB(db)} }

const orgSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, name, state`
const memberSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, org_id::text, user_id::text, role, rank, is_primary`
const bindingSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, org_id::text, role, mode, state`
const nominationSelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, req_id::text, role, user_id::text, state, position`

type rowScanner interface {
	Scan(dest ...any) error
}

func parseScannedUUID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid uuid %q: %w", raw, err)
	}
	return id, nil
}

func optionalScannedUUID(raw string) (*uuid.UUID, error) {
	if raw == "" {
		return nil, nil
	}
	id, err := parseScannedUUID(raw)
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func scanRecordMeta(row rowScanner, meta *shared.RecordMeta) error {
	var (
		id, tenantID, scopeKind, workspaceID, projectID, scopeKey string
		createdBy, updatedBy                                      string
	)
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&meta.Rev, &createdBy, &updatedBy, &meta.CreatedAt, &meta.UpdatedAt,
	); err != nil {
		return err
	}
	var err error
	if meta.ID, err = parseScannedUUID(id); err != nil {
		return err
	}
	if meta.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return err
	}
	if meta.WorkspaceID, err = optionalScannedUUID(workspaceID); err != nil {
		return err
	}
	if meta.ProjectID, err = optionalScannedUUID(projectID); err != nil {
		return err
	}
	if meta.ScopeKey, err = parseScannedUUID(scopeKey); err != nil {
		return err
	}
	if meta.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return err
	}
	if meta.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return err
	}
	meta.ScopeKind = shared.ScopeKind(scopeKind)
	return nil
}

func scanOrg(row rowScanner) (shared.Org, error) {
	var o shared.Org
	var name, state string
	var id, tenantID, scopeKind, workspaceID, projectID, scopeKey, createdBy, updatedBy string
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&o.Rev, &createdBy, &updatedBy, &o.CreatedAt, &o.UpdatedAt, &name, &state,
	); err != nil {
		return shared.Org{}, err
	}
	var err error
	if o.ID, err = parseScannedUUID(id); err != nil {
		return shared.Org{}, err
	}
	if o.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return shared.Org{}, err
	}
	if o.WorkspaceID, err = optionalScannedUUID(workspaceID); err != nil {
		return shared.Org{}, err
	}
	if o.ProjectID, err = optionalScannedUUID(projectID); err != nil {
		return shared.Org{}, err
	}
	if o.ScopeKey, err = parseScannedUUID(scopeKey); err != nil {
		return shared.Org{}, err
	}
	if o.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return shared.Org{}, err
	}
	if o.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return shared.Org{}, err
	}
	o.ScopeKind = shared.ScopeKind(scopeKind)
	o.Name = name
	o.State = state
	return o, nil
}

func scanMember(row rowScanner) (shared.OrgMember, error) {
	var m shared.OrgMember
	var id, tenantID, scopeKind, workspaceID, projectID, scopeKey, createdBy, updatedBy string
	var orgID, userID, role string
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&m.Rev, &createdBy, &updatedBy, &m.CreatedAt, &m.UpdatedAt,
		&orgID, &userID, &role, &m.Rank, &m.IsPrimary,
	); err != nil {
		return shared.OrgMember{}, err
	}
	var err error
	if m.ID, err = parseScannedUUID(id); err != nil {
		return shared.OrgMember{}, err
	}
	if m.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return shared.OrgMember{}, err
	}
	if m.WorkspaceID, err = optionalScannedUUID(workspaceID); err != nil {
		return shared.OrgMember{}, err
	}
	if m.ProjectID, err = optionalScannedUUID(projectID); err != nil {
		return shared.OrgMember{}, err
	}
	if m.ScopeKey, err = parseScannedUUID(scopeKey); err != nil {
		return shared.OrgMember{}, err
	}
	if m.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return shared.OrgMember{}, err
	}
	if m.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return shared.OrgMember{}, err
	}
	if m.OrgID, err = parseScannedUUID(orgID); err != nil {
		return shared.OrgMember{}, err
	}
	if m.UserID, err = parseScannedUUID(userID); err != nil {
		return shared.OrgMember{}, err
	}
	m.ScopeKind = shared.ScopeKind(scopeKind)
	m.Role = role
	return m, nil
}

func scanBinding(row rowScanner) (shared.Binding, error) {
	var b shared.Binding
	var id, tenantID, scopeKind, workspaceID, projectID, scopeKey, createdBy, updatedBy string
	var orgID, role, mode, state string
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&b.Rev, &createdBy, &updatedBy, &b.CreatedAt, &b.UpdatedAt,
		&orgID, &role, &mode, &state,
	); err != nil {
		return shared.Binding{}, err
	}
	var err error
	if b.ID, err = parseScannedUUID(id); err != nil {
		return shared.Binding{}, err
	}
	if b.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return shared.Binding{}, err
	}
	if b.WorkspaceID, err = optionalScannedUUID(workspaceID); err != nil {
		return shared.Binding{}, err
	}
	if b.ProjectID, err = optionalScannedUUID(projectID); err != nil {
		return shared.Binding{}, err
	}
	if b.ScopeKey, err = parseScannedUUID(scopeKey); err != nil {
		return shared.Binding{}, err
	}
	if b.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return shared.Binding{}, err
	}
	if b.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return shared.Binding{}, err
	}
	if b.OrgID, err = parseScannedUUID(orgID); err != nil {
		return shared.Binding{}, err
	}
	b.ScopeKind = shared.ScopeKind(scopeKind)
	b.Role = role
	b.Mode = mode
	b.State = state
	return b, nil
}

func scanNomination(row rowScanner) (shared.Nomination, error) {
	var n shared.Nomination
	var id, tenantID, scopeKind, workspaceID, projectID, scopeKey, createdBy, updatedBy string
	var reqID, role, userID, state string
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&n.Rev, &createdBy, &updatedBy, &n.CreatedAt, &n.UpdatedAt,
		&reqID, &role, &userID, &state, &n.Position,
	); err != nil {
		return shared.Nomination{}, err
	}
	var err error
	if n.ID, err = parseScannedUUID(id); err != nil {
		return shared.Nomination{}, err
	}
	if n.TenantID, err = parseScannedUUID(tenantID); err != nil {
		return shared.Nomination{}, err
	}
	if n.WorkspaceID, err = optionalScannedUUID(workspaceID); err != nil {
		return shared.Nomination{}, err
	}
	if n.ProjectID, err = optionalScannedUUID(projectID); err != nil {
		return shared.Nomination{}, err
	}
	if n.ScopeKey, err = parseScannedUUID(scopeKey); err != nil {
		return shared.Nomination{}, err
	}
	if n.CreatedBy, err = parseScannedUUID(createdBy); err != nil {
		return shared.Nomination{}, err
	}
	if n.UpdatedBy, err = parseScannedUUID(updatedBy); err != nil {
		return shared.Nomination{}, err
	}
	if n.ReqID, err = parseScannedUUID(reqID); err != nil {
		return shared.Nomination{}, err
	}
	if n.UserID, err = parseScannedUUID(userID); err != nil {
		return shared.Nomination{}, err
	}
	n.ScopeKind = shared.ScopeKind(scopeKind)
	n.Role = role
	n.State = state
	return n, nil
}

func uuidArg(id uuid.UUID) string { return id.String() }

func uuidPtrArg(id *uuid.UUID) any {
	if id == nil {
		return nil
	}
	return id.String()
}

func mapPeoplePGError(err error, unique map[string]*Error) *Error {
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

func (s *PGPeopleStore) withTx(ctx context.Context, fn func(PeopleDB) *Error) *Error {
	if beginner, ok := s.db.(peopleTxBeginner); ok {
		tx, err := beginner.Begin(ctx)
		if err != nil {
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
	return fn(s.db)
}

func (s *PGPeopleStore) CreateOrg(ctx context.Context, org shared.Org) (shared.Org, *Error) {
	if err := org.Validate(); err != nil {
		return shared.Org{}, ErrInternal()
	}
	_, err := s.db.Exec(ctx, `
		INSERT INTO collab.org (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, name, state)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12, $13)`,
		uuidArg(org.ID), uuidArg(org.TenantID), string(org.ScopeKind), uuidPtrArg(org.WorkspaceID), uuidPtrArg(org.ProjectID),
		uuidArg(org.ScopeKey), org.Rev, uuidArg(org.CreatedBy), uuidArg(org.UpdatedBy), org.CreatedAt, org.UpdatedAt, org.Name, org.State)
	if err != nil {
		return shared.Org{}, mapPeoplePGError(err, nil)
	}
	return org, nil
}

func (s *PGPeopleStore) GetOrg(ctx context.Context, id uuid.UUID) (shared.Org, *Error) {
	row := s.db.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid`, uuidArg(id))
	org, err := scanOrg(row)
	if err != nil {
		return shared.Org{}, mapPeoplePGError(err, nil)
	}
	return org, nil
}

type queryBuilder struct {
	conds []string
	args  []any
}

func (b *queryBuilder) add(cond string, arg any) {
	b.args = append(b.args, arg)
	b.conds = append(b.conds, fmt.Sprintf(cond, len(b.args)))
}

func (b *queryBuilder) where() string {
	if len(b.conds) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(b.conds, " AND ")
}

func (s *PGPeopleStore) ListOrgs(ctx context.Context, filter OrgFilter) ([]shared.Org, *Error) {
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("scope_kind = $%d", string(filter.Scope.Kind))
	q.add("workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.WorkspaceID))
	q.add("project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.ProjectID))
	q.add("scope_key = $%d::uuid", uuidArg(filter.Scope.ScopeKey))
	if filter.State != "" && filter.State != "all" {
		q.add("state = $%d", filter.State)
	}
	if filter.AfterID != "" {
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + orgSelectColumns + ` FROM collab.org` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.Org, 0)
	for rows.Next() {
		org, err := scanOrg(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, org)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGPeopleStore) UpdateOrg(ctx context.Context, org shared.Org, expectedRev int64) (shared.Org, *Error) {
	if err := org.Validate(); err != nil {
		return shared.Org{}, ErrInternal()
	}
	var updated shared.Org
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(org.ID), uuidArg(org.TenantID))
		existing, err := scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.State == shared.RecordStateArchived {
			return ErrInvalidField("state", "organization is archived")
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org SET name = $1, rev = rev + 1, updated_by = $2::uuid, updated_at = $3
			WHERE id = $4::uuid AND rev = $5 RETURNING `+orgSelectColumns,
			org.Name, uuidArg(org.UpdatedBy), org.UpdatedAt, uuidArg(org.ID), expectedRev)
		updated, err = scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.Org{}, aerr
	}
	return updated, nil
}

func (s *PGPeopleStore) ArchiveOrg(ctx context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Org, *Error) {
	var result shared.Org
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.State == shared.RecordStateArchived {
			result = existing
			return nil
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		var activeCount int64
		if err := q.QueryRow(ctx, `SELECT count(*) FROM collab.binding WHERE tenant_id = $1::uuid AND org_id = $2::uuid AND state = 'active'`, uuidArg(tenantID), uuidArg(id)).Scan(&activeCount); err != nil {
			return mapPeoplePGError(err, nil)
		}
		if activeCount > 0 {
			return ErrRevConflict("organization has active bindings; archive active bindings first")
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org SET state = $1, rev = rev + 1, updated_by = $2::uuid, updated_at = $3
			WHERE id = $4::uuid AND rev = $5 RETURNING `+orgSelectColumns,
			shared.RecordStateArchived, uuidArg(actor), now.UTC(), uuidArg(id), expectedRev)
		result, err = scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.Org{}, aerr
	}
	return result, nil
}

var memberUniqueErrors = map[string]*Error{
	"org_member_user_role_unique": ErrInvalidField("role", "user already has this role in the organization"),
	"org_member_primary_idx":      ErrInvalidField("primary", "another member is already primary for this role"),
}

func (s *PGPeopleStore) AddMember(ctx context.Context, member shared.OrgMember, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error) {
	if err := member.Validate(); err != nil {
		return shared.OrgMember{}, shared.Org{}, ErrInternal()
	}
	var (
		stored shared.OrgMember
		org    shared.Org
	)
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(member.OrgID), uuidArg(member.TenantID))
		current, err := scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if current.State == shared.RecordStateArchived {
			return ErrInvalidField("state", "organization is archived")
		}
		if current.Rev != expectedOrgRev {
			return ErrRevConflict("")
		}
		row = q.QueryRow(ctx, `
			INSERT INTO collab.org_member (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, org_id, user_id, role, rank, is_primary)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13::uuid, $14, $15, $16)
			RETURNING `+memberSelectColumns,
			uuidArg(member.ID), uuidArg(member.TenantID), string(member.ScopeKind), uuidPtrArg(member.WorkspaceID), uuidPtrArg(member.ProjectID),
			uuidArg(member.ScopeKey), member.Rev, uuidArg(member.CreatedBy), uuidArg(member.UpdatedBy), member.CreatedAt, member.UpdatedAt,
			uuidArg(member.OrgID), uuidArg(member.UserID), member.Role, member.Rank, member.IsPrimary)
		stored, err = scanMember(row)
		if err != nil {
			return mapPeoplePGError(err, memberUniqueErrors)
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org SET rev = rev + 1, updated_by = $1::uuid, updated_at = $2
			WHERE id = $3::uuid RETURNING `+orgSelectColumns,
			uuidArg(member.CreatedBy), member.CreatedAt, uuidArg(member.OrgID))
		org, err = scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.OrgMember{}, shared.Org{}, aerr
	}
	return stored, org, nil
}

func (s *PGPeopleStore) ListMembers(ctx context.Context, filter MemberFilter) ([]shared.OrgMember, *Error) {
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("org_id = $%d::uuid", uuidArg(filter.OrgID))
	if filter.Role != "" {
		q.add("role = $%d", filter.Role)
	}
	if filter.AfterID != "" {
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + memberSelectColumns + ` FROM collab.org_member` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.OrgMember, 0)
	for rows.Next() {
		member, err := scanMember(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, member)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGPeopleStore) ListUserMembers(ctx context.Context, tenantID, orgID, userID uuid.UUID) ([]shared.OrgMember, *Error) {
	rows, err := s.db.Query(ctx, `SELECT `+memberSelectColumns+` FROM collab.org_member WHERE tenant_id = $1::uuid AND org_id = $2::uuid AND user_id = $3::uuid ORDER BY role ASC, id ASC`,
		uuidArg(tenantID), uuidArg(orgID), uuidArg(userID))
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.OrgMember, 0)
	for rows.Next() {
		member, err := scanMember(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, member)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func queryUserMembers(ctx context.Context, q PeopleDB, tenantID, orgID, userID uuid.UUID) ([]shared.OrgMember, *Error) {
	rows, err := q.Query(ctx, `SELECT `+memberSelectColumns+` FROM collab.org_member WHERE tenant_id = $1::uuid AND org_id = $2::uuid AND user_id = $3::uuid ORDER BY role ASC, id ASC FOR UPDATE`,
		uuidArg(tenantID), uuidArg(orgID), uuidArg(userID))
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.OrgMember, 0)
	for rows.Next() {
		member, err := scanMember(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, member)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGPeopleStore) UpdateMember(ctx context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, role *string, rank *int, primary *bool, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error) {
	var (
		stored shared.OrgMember
		org    shared.Org
	)
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(orgID), uuidArg(tenantID))
		current, err := scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if current.State == shared.RecordStateArchived {
			return ErrInvalidField("state", "organization is archived")
		}
		if current.Rev != expectedOrgRev {
			return ErrRevConflict("")
		}
		rows, aerr := queryUserMembers(ctx, q, tenantID, orgID, userID)
		if aerr != nil {
			return aerr
		}
		target, aerr := selectUserMember(rows, currentRole)
		if aerr != nil {
			return aerr
		}
		newRole := target.Role
		if role != nil {
			newRole = *role
		}
		newRank := target.Rank
		if rank != nil {
			newRank = *rank
		}
		if newRank < 0 {
			return ErrInvalidField("rank", "rank must be non-negative")
		}
		newPrimary := target.IsPrimary
		if primary != nil {
			newPrimary = *primary
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org_member SET role = $1, rank = $2, is_primary = $3, rev = rev + 1, updated_by = $4::uuid, updated_at = $5
			WHERE id = $6::uuid RETURNING `+memberSelectColumns,
			newRole, newRank, newPrimary, uuidArg(actor), now.UTC(), uuidArg(target.ID))
		stored, err = scanMember(row)
		if err != nil {
			return mapPeoplePGError(err, memberUniqueErrors)
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org SET rev = rev + 1, updated_by = $1::uuid, updated_at = $2
			WHERE id = $3::uuid RETURNING `+orgSelectColumns,
			uuidArg(actor), now.UTC(), uuidArg(orgID))
		org, err = scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.OrgMember{}, shared.Org{}, aerr
	}
	return stored, org, nil
}

func (s *PGPeopleStore) DeleteMember(ctx context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.Org, *Error) {
	var org shared.Org
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+orgSelectColumns+` FROM collab.org WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(orgID), uuidArg(tenantID))
		current, err := scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if current.State == shared.RecordStateArchived {
			return ErrInvalidField("state", "organization is archived")
		}
		if current.Rev != expectedOrgRev {
			return ErrRevConflict("")
		}
		rows, aerr := queryUserMembers(ctx, q, tenantID, orgID, userID)
		if aerr != nil {
			return aerr
		}
		target, aerr := selectUserMember(rows, currentRole)
		if aerr != nil {
			return aerr
		}
		if _, err := q.Exec(ctx, `DELETE FROM collab.org_member WHERE id = $1::uuid`, uuidArg(target.ID)); err != nil {
			return mapPeoplePGError(err, nil)
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.org SET rev = rev + 1, updated_by = $1::uuid, updated_at = $2
			WHERE id = $3::uuid RETURNING `+orgSelectColumns,
			uuidArg(actor), now.UTC(), uuidArg(orgID))
		org, err = scanOrg(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.Org{}, aerr
	}
	return org, nil
}

var bindingUniqueErrors = map[string]*Error{
	"binding_active_scope_role_idx": ErrInvalidField("role", "a binding for this scope and role already exists"),
}

func lockActiveOrgForBinding(ctx context.Context, q PeopleDB, tenantID, orgID uuid.UUID) *Error {
	var orgTenant, orgState string
	err := q.QueryRow(ctx, `SELECT tenant_id::text, state FROM collab.org WHERE id = $1::uuid FOR UPDATE`, uuidArg(orgID)).Scan(&orgTenant, &orgState)
	if err != nil {
		return mapPeoplePGError(err, nil)
	}
	if orgTenant != tenantID.String() {
		return ErrNotFound()
	}
	if orgState == shared.RecordStateArchived {
		return ErrInvalidField("state", "organization is archived")
	}
	return nil
}

func (s *PGPeopleStore) CreateBinding(ctx context.Context, binding shared.Binding) (shared.Binding, *Error) {
	if err := binding.Validate(); err != nil {
		return shared.Binding{}, ErrInternal()
	}
	var stored shared.Binding
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		if aerr := lockActiveOrgForBinding(ctx, q, binding.TenantID, binding.OrgID); aerr != nil {
			return aerr
		}
		row := q.QueryRow(ctx, `
			INSERT INTO collab.binding (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, org_id, role, mode, state)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13, $14, $15)
			RETURNING `+bindingSelectColumns,
			uuidArg(binding.ID), uuidArg(binding.TenantID), string(binding.ScopeKind), uuidPtrArg(binding.WorkspaceID), uuidPtrArg(binding.ProjectID),
			uuidArg(binding.ScopeKey), binding.Rev, uuidArg(binding.CreatedBy), uuidArg(binding.UpdatedBy), binding.CreatedAt, binding.UpdatedAt,
			uuidArg(binding.OrgID), binding.Role, binding.Mode, binding.State)
		var err error
		stored, err = scanBinding(row)
		if err != nil {
			return mapPeoplePGError(err, bindingUniqueErrors)
		}
		return nil
	})
	if aerr != nil {
		return shared.Binding{}, aerr
	}
	return stored, nil
}

func (s *PGPeopleStore) GetBinding(ctx context.Context, id uuid.UUID) (shared.Binding, *Error) {
	row := s.db.QueryRow(ctx, `SELECT `+bindingSelectColumns+` FROM collab.binding WHERE id = $1::uuid`, uuidArg(id))
	binding, err := scanBinding(row)
	if err != nil {
		return shared.Binding{}, mapPeoplePGError(err, nil)
	}
	return binding, nil
}

func (s *PGPeopleStore) ListBindings(ctx context.Context, filter BindingFilter) ([]shared.Binding, *Error) {
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(filter.TenantID))
	q.add("scope_kind = $%d", string(filter.Scope.Kind))
	q.add("workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.WorkspaceID))
	q.add("project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(filter.Scope.ProjectID))
	q.add("scope_key = $%d::uuid", uuidArg(filter.Scope.ScopeKey))
	if filter.Role != "" {
		q.add("role = $%d", filter.Role)
	}
	if filter.OrgID != nil {
		q.add("org_id = $%d::uuid", uuidArg(*filter.OrgID))
	}
	if filter.State != "" && filter.State != "all" {
		q.add("state = $%d", filter.State)
	}
	if filter.AfterID != "" {
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + bindingSelectColumns + ` FROM collab.binding` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.Binding, 0)
	for rows.Next() {
		binding, err := scanBinding(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, binding)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGPeopleStore) UpdateBinding(ctx context.Context, binding shared.Binding, expectedRev int64) (shared.Binding, *Error) {
	if err := binding.Validate(); err != nil {
		return shared.Binding{}, ErrInternal()
	}
	var result shared.Binding
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		if aerr := lockActiveOrgForBinding(ctx, q, binding.TenantID, binding.OrgID); aerr != nil {
			return aerr
		}
		row := q.QueryRow(ctx, `SELECT `+bindingSelectColumns+` FROM collab.binding WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(binding.ID), uuidArg(binding.TenantID))
		existing, err := scanBinding(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.State == shared.RecordStateArchived {
			return ErrInvalidField("state", "binding is archived")
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.binding SET org_id = $1::uuid, role = $2, mode = $3, rev = rev + 1, updated_by = $4::uuid, updated_at = $5
			WHERE id = $6::uuid RETURNING `+bindingSelectColumns,
			uuidArg(binding.OrgID), binding.Role, binding.Mode, uuidArg(binding.UpdatedBy), binding.UpdatedAt, uuidArg(binding.ID))
		result, err = scanBinding(row)
		if err != nil {
			return mapPeoplePGError(err, bindingUniqueErrors)
		}
		return nil
	})
	if aerr != nil {
		return shared.Binding{}, aerr
	}
	return result, nil
}

func (s *PGPeopleStore) ArchiveBinding(ctx context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Binding, *Error) {
	var result shared.Binding
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		row := q.QueryRow(ctx, `SELECT `+bindingSelectColumns+` FROM collab.binding WHERE id = $1::uuid AND tenant_id = $2::uuid FOR UPDATE`, uuidArg(id), uuidArg(tenantID))
		existing, err := scanBinding(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		if existing.State == shared.RecordStateArchived {
			result = existing
			return nil
		}
		if existing.Rev != expectedRev {
			return ErrRevConflict("")
		}
		row = q.QueryRow(ctx, `
			UPDATE collab.binding SET state = $1, rev = rev + 1, updated_by = $2::uuid, updated_at = $3
			WHERE id = $4::uuid AND rev = $5 RETURNING `+bindingSelectColumns,
			shared.RecordStateArchived, uuidArg(actor), now.UTC(), uuidArg(id), expectedRev)
		result, err = scanBinding(row)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		return nil
	})
	if aerr != nil {
		return shared.Binding{}, aerr
	}
	return result, nil
}

func (s *PGPeopleStore) FindActiveBinding(ctx context.Context, tenantID uuid.UUID, scope shared.Scope, role string) (shared.Binding, bool, *Error) {
	row := s.db.QueryRow(ctx, `
		SELECT `+bindingSelectColumns+` FROM collab.binding
		WHERE tenant_id = $1::uuid AND state = 'active' AND scope_kind = $2
		  AND workspace_id IS NOT DISTINCT FROM $3::uuid AND project_id IS NOT DISTINCT FROM $4::uuid
		  AND scope_key = $5::uuid AND role = $6
		ORDER BY id ASC LIMIT 1`,
		uuidArg(tenantID), string(scope.Kind), uuidPtrArg(scope.WorkspaceID), uuidPtrArg(scope.ProjectID), uuidArg(scope.ScopeKey), role)
	binding, err := scanBinding(row)
	if err != nil {
		if mapped := mapPeoplePGError(err, nil); mapped.Code == CodeNotFound {
			return shared.Binding{}, false, nil
		}
		return shared.Binding{}, false, mapPeoplePGError(err, nil)
	}
	return binding, true, nil
}

var nominationUniqueErrors = map[string]*Error{
	"nomination_req_role_user_unique": ErrInvalidField("user", "user is already nominated for this role"),
}

func (s *PGPeopleStore) CreateNomination(ctx context.Context, nomination shared.Nomination) (shared.Nomination, *Error) {
	if err := nomination.Validate(); err != nil {
		return shared.Nomination{}, ErrInternal()
	}
	row := s.db.QueryRow(ctx, `
		INSERT INTO collab.nomination (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, req_id, role, user_id, state, position)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13, $14::uuid, $15, $16)
		RETURNING `+nominationSelectColumns,
		uuidArg(nomination.ID), uuidArg(nomination.TenantID), string(nomination.ScopeKind), uuidPtrArg(nomination.WorkspaceID), uuidPtrArg(nomination.ProjectID),
		uuidArg(nomination.ScopeKey), nomination.Rev, uuidArg(nomination.CreatedBy), uuidArg(nomination.UpdatedBy), nomination.CreatedAt, nomination.UpdatedAt,
		uuidArg(nomination.ReqID), nomination.Role, uuidArg(nomination.UserID), nomination.State, nomination.Position)
	stored, err := scanNomination(row)
	if err != nil {
		return shared.Nomination{}, mapPeoplePGError(err, nominationUniqueErrors)
	}
	return stored, nil
}

func (s *PGPeopleStore) ListNominations(ctx context.Context, tenantID, reqID uuid.UUID, role string) ([]shared.Nomination, *Error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+nominationSelectColumns+` FROM collab.nomination
		WHERE tenant_id = $1::uuid AND req_id = $2::uuid AND role = $3 AND state = 'active'
		ORDER BY position ASC, created_at ASC, id ASC`, uuidArg(tenantID), uuidArg(reqID), role)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]shared.Nomination, 0)
	for rows.Next() {
		nomination, err := scanNomination(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, nomination)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func (s *PGPeopleStore) GetNominationSet(ctx context.Context, tenantID, reqID uuid.UUID, role string) (NominationSet, *Error) {
	// A single statement keeps the reported revision and active users on one
	// consistent snapshot even while a replacement commits concurrently.
	rows, err := s.db.Query(ctx, `
		WITH scoped AS (
			SELECT rev, state, position, created_at, id, user_id
			FROM collab.nomination
			WHERE tenant_id = $1::uuid AND req_id = $2::uuid AND role = $3
		), agg AS (
			SELECT COALESCE(max(rev), 0) AS max_rev FROM scoped
		)
		SELECT agg.max_rev, COALESCE(active.user_id::text, '')
		FROM agg
		LEFT JOIN LATERAL (
			SELECT user_id, position, created_at, id
			FROM scoped
			WHERE state = 'active'
			ORDER BY position ASC, created_at ASC, id ASC
		) active ON true
		ORDER BY active.position ASC NULLS LAST, active.created_at ASC NULLS LAST, active.id ASC NULLS LAST`,
		uuidArg(tenantID), uuidArg(reqID), role)
	if err != nil {
		return NominationSet{}, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	set := NominationSet{Users: []uuid.UUID{}}
	for rows.Next() {
		var maxRev int64
		var raw string
		if err := rows.Scan(&maxRev, &raw); err != nil {
			return NominationSet{}, ErrInternal()
		}
		set.Rev = maxRev
		if raw != "" {
			userID, err := parseScannedUUID(raw)
			if err != nil {
				return NominationSet{}, ErrInternal()
			}
			set.Users = append(set.Users, userID)
		}
	}
	if err := rows.Err(); err != nil {
		return NominationSet{}, mapPeoplePGError(err, nil)
	}
	return set, nil
}

func (s *PGPeopleStore) ReplaceNominations(ctx context.Context, write NominationSetWrite) (NominationSet, *Error) {
	var result NominationSet
	aerr := s.withTx(ctx, func(q PeopleDB) *Error {
		lockKey := strings.Join([]string{write.TenantID.String(), write.ReqID.String(), write.Role}, "|")
		if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return mapPeoplePGError(err, nil)
		}
		rows, err := q.Query(ctx, `
			SELECT `+nominationSelectColumns+` FROM collab.nomination
			WHERE tenant_id = $1::uuid AND req_id = $2::uuid AND role = $3
			ORDER BY id ASC FOR UPDATE`, uuidArg(write.TenantID), uuidArg(write.ReqID), write.Role)
		if err != nil {
			return mapPeoplePGError(err, nil)
		}
		existing := make([]shared.Nomination, 0)
		for rows.Next() {
			n, err := scanNomination(rows)
			if err != nil {
				rows.Close()
				return ErrInternal()
			}
			existing = append(existing, n)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return mapPeoplePGError(err, nil)
		}
		rows.Close()
		var currentRev int64
		hadActive := false
		for _, n := range existing {
			if n.Rev > currentRev {
				currentRev = n.Rev
			}
			if n.State == shared.RecordStateActive {
				hadActive = true
			}
		}
		if currentRev != write.ExpectedRev {
			return ErrRevConflict("")
		}
		if write.Validate != nil {
			if aerr := write.Validate(); aerr != nil {
				return aerr
			}
		}
		if currentRev == 0 && len(write.Users) == 0 {
			result = NominationSet{Users: []uuid.UUID{}, Rev: 0}
			return nil
		}
		newRev := currentRev + 1
		now := write.Now.UTC()
		if now.IsZero() {
			now = time.Now().UTC()
		}
		desired := make(map[uuid.UUID]int, len(write.Users))
		for i, userID := range write.Users {
			desired[userID] = i
		}
		existingByUser := make(map[uuid.UUID]shared.Nomination, len(existing))
		for _, n := range existing {
			existingByUser[n.UserID] = n
		}
		metaBase, err := shared.NewRecordMeta(write.TenantID, write.Scope, write.Actor, now)
		if err != nil {
			return ErrInternal()
		}
		for _, old := range existing {
			pos, wanted := desired[old.UserID]
			if wanted {
				if _, err := q.Exec(ctx, `
					UPDATE collab.nomination SET state = 'active', position = $1, rev = $2, updated_by = $3::uuid, updated_at = $4
					WHERE id = $5::uuid`, pos, newRev, uuidArg(write.Actor), now, uuidArg(old.ID)); err != nil {
					return mapPeoplePGError(err, nominationUniqueErrors)
				}
				continue
			}
			if old.State == shared.RecordStateActive {
				if _, err := q.Exec(ctx, `
					UPDATE collab.nomination SET state = 'archived', rev = $1, updated_by = $2::uuid, updated_at = $3
					WHERE id = $4::uuid`, newRev, uuidArg(write.Actor), now, uuidArg(old.ID)); err != nil {
					return mapPeoplePGError(err, nil)
				}
			}
		}
		for i, userID := range write.Users {
			if _, ok := existingByUser[userID]; ok {
				continue
			}
			meta := metaBase
			meta.ID = uuid.New()
			meta.Rev = newRev
			n := shared.Nomination{
				RecordMeta: meta,
				ReqID:      write.ReqID,
				Role:       write.Role,
				UserID:     userID,
				State:      shared.RecordStateActive,
				Position:   i,
			}
			if err := n.Validate(); err != nil {
				return ErrInternal()
			}
			if _, err := q.Exec(ctx, `
				INSERT INTO collab.nomination (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, req_id, role, user_id, state, position)
				VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $9::uuid, $10, $11, $12::uuid, $13, $14::uuid, $15, $16)`,
				uuidArg(n.ID), uuidArg(n.TenantID), string(n.ScopeKind), uuidPtrArg(n.WorkspaceID), uuidPtrArg(n.ProjectID),
				uuidArg(n.ScopeKey), n.Rev, uuidArg(n.CreatedBy), uuidArg(n.UpdatedBy), n.CreatedAt, n.UpdatedAt,
				uuidArg(n.ReqID), n.Role, uuidArg(n.UserID), n.State, n.Position); err != nil {
				return mapPeoplePGError(err, nominationUniqueErrors)
			}
		}
		if len(write.Users) == 0 && !hadActive && len(existing) > 0 {
			var maxID uuid.UUID
			var maxRev int64 = -1
			for _, n := range existing {
				if n.Rev > maxRev || (n.Rev == maxRev && n.ID.String() < maxID.String()) {
					maxID, maxRev = n.ID, n.Rev
				}
			}
			if _, err := q.Exec(ctx, `
				UPDATE collab.nomination SET rev = $1, updated_by = $2::uuid, updated_at = $3
				WHERE id = $4::uuid`, newRev, uuidArg(write.Actor), now, uuidArg(maxID)); err != nil {
				return mapPeoplePGError(err, nil)
			}
		}
		result = NominationSet{Users: append([]uuid.UUID{}, write.Users...), Rev: newRev}
		return nil
	})
	if aerr != nil {
		return NominationSet{}, aerr
	}
	return result, nil
}

var _ PeopleStore = (*PGPeopleStore)(nil)
