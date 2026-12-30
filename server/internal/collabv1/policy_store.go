package collabv1

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
)

// PolicyAdminStore is the tenant-scoped administration surface for explicit
// authorization policies. PolicyFilter scopes list results to one exact scope.
type PolicyAdminStore interface {
	GetPolicy(ctx context.Context, id string) (Policy, *Error)
	ListPolicies(ctx context.Context, filter PolicyFilter) ([]Policy, *Error)
	CreatePolicy(ctx context.Context, policy Policy, validate func() *Error) (Policy, *Error)
	UpdatePolicy(ctx context.Context, policy Policy, expectedRev int64, validate func() *Error) (Policy, *Error)
	DeletePolicy(ctx context.Context, tenantID, id string, expectedRev int64) (Policy, *Error)
}

const policySelectColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text, rev, created_by::text, updated_by::text, created_at, updated_at, action, subject_kind, subject_id, effect`

func normalizePolicyCreate(policy Policy) Policy {
	if policy.ID == "" {
		policy.ID = uuid.NewString()
	}
	return policy
}

// ---- memory implementation ----

func (s *MemoryPolicyStore) GetPolicy(_ context.Context, id string) (Policy, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.policies {
		if p.ID == id {
			return p, nil
		}
	}
	return Policy{}, ErrNotFound()
}

func (s *MemoryPolicyStore) ListPolicies(_ context.Context, filter PolicyFilter) ([]Policy, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]Policy, 0)
	for _, p := range s.policies {
		if p.TenantID != filter.TenantID || !samePolicyScope(p.Scope, filter.Scope) {
			continue
		}
		if filter.Action != "" && string(p.Action) != filter.Action {
			continue
		}
		if filter.SubjectKind != "" && string(p.SubjectKind) != filter.SubjectKind {
			continue
		}
		if filter.SubjectID != "" && p.SubjectID != filter.SubjectID {
			continue
		}
		if filter.AfterID != "" && p.ID <= filter.AfterID {
			continue
		}
		rows = append(rows, p)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	if filter.Limit > 0 && len(rows) > filter.Limit {
		rows = rows[:filter.Limit]
	}
	return rows, nil
}

func samePolicyScope(a, b Scope) bool {
	return a.Kind == b.Kind && a.TenantID == b.TenantID &&
		a.WorkspaceID == b.WorkspaceID && a.ProjectID == b.ProjectID
}

func (s *MemoryPolicyStore) CreatePolicy(_ context.Context, policy Policy, validate func() *Error) (Policy, *Error) {
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Policy{}, aerr
		}
	}
	policy = normalizePolicyCreate(policy)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.policies {
		if existing.ID == policy.ID {
			return Policy{}, ErrInvalidField("id", "policy already exists")
		}
	}
	if policy.Rev == 0 {
		policy.Rev = 1
	}
	s.policies = append(s.policies, policy)
	return policy, nil
}

func (s *MemoryPolicyStore) UpdatePolicy(_ context.Context, policy Policy, expectedRev int64, validate func() *Error) (Policy, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.policies {
		if existing.ID != policy.ID {
			continue
		}
		if existing.TenantID != policy.TenantID {
			return Policy{}, ErrNotFound()
		}
		if existing.Rev != expectedRev {
			return Policy{}, ErrRevConflict("")
		}
		if validate != nil {
			if aerr := validate(); aerr != nil {
				return Policy{}, aerr
			}
		}
		updated := existing
		updated.Scope = policy.Scope
		updated.Action = policy.Action
		updated.SubjectKind = policy.SubjectKind
		updated.SubjectID = policy.SubjectID
		updated.Effect = policy.Effect
		updated.Rev = existing.Rev + 1
		updated.UpdatedBy = policy.UpdatedBy
		updated.UpdatedAt = policy.UpdatedAt
		s.policies[i] = updated
		return updated, nil
	}
	return Policy{}, ErrNotFound()
}

func (s *MemoryPolicyStore) DeletePolicy(_ context.Context, tenantID, id string, expectedRev int64) (Policy, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, existing := range s.policies {
		if existing.ID != id || existing.TenantID != tenantID {
			continue
		}
		if existing.Rev != expectedRev {
			return Policy{}, ErrRevConflict("")
		}
		copied := make([]Policy, 0, len(s.policies)-1)
		copied = append(copied, s.policies[:i]...)
		copied = append(copied, s.policies[i+1:]...)
		s.policies = copied
		return existing, nil
	}
	return Policy{}, ErrNotFound()
}

// ---- PostgreSQL implementation ----

// PGPolicyStore persists authorization policies in collab.policy and serves
// both the authorizer's tenant policy reads and the policy admin endpoints.
type PGPolicyStore struct {
	db PeopleDB
}

// NewPGPolicyStore creates a PostgreSQL-backed policy store.
func NewPGPolicyStore(db PeopleDB) *PGPolicyStore { return &PGPolicyStore{db: bindTxDB(db)} }

func scanPolicy(row rowScanner) (Policy, error) {
	var (
		p                                                            Policy
		id, tenantID, scopeKind, workspaceID, projectID, scopeKey    string
		createdBy, updatedBy, action, subjectKind, subjectID, effect string
		createdAt, updatedAt                                         time.Time
	)
	if err := row.Scan(
		&id, &tenantID, &scopeKind, &workspaceID, &projectID, &scopeKey,
		&p.Rev, &createdBy, &updatedBy, &createdAt, &updatedAt,
		&action, &subjectKind, &subjectID, &effect,
	); err != nil {
		return Policy{}, err
	}
	scope := Scope{Kind: ScopeKind(scopeKind), TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID}
	if scope.Validate() != nil {
		return Policy{}, fmt.Errorf("invalid stored policy scope")
	}
	p.ID = id
	p.TenantID = tenantID
	p.Scope = scope
	p.Action = Permission(action)
	p.SubjectKind = SubjectKind(subjectKind)
	p.SubjectID = subjectID
	p.Effect = Effect(effect)
	p.CreatedBy = createdBy
	p.UpdatedBy = updatedBy
	p.CreatedAt = createdAt.UTC()
	p.UpdatedAt = updatedAt.UTC()
	return p, nil
}

func (s *PGPolicyStore) ListByTenant(ctx context.Context, tenantID string) ([]Policy, error) {
	if _, err := uuid.Parse(tenantID); err != nil {
		return nil, fmt.Errorf("invalid tenant id")
	}
	rows, err := s.db.Query(ctx, `SELECT `+policySelectColumns+` FROM collab.policy WHERE tenant_id = $1::uuid ORDER BY id ASC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Policy, 0)
	for rows.Next() {
		policy, scanErr := scanPolicy(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, policy)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *PGPolicyStore) GetPolicy(ctx context.Context, id string) (Policy, *Error) {
	if _, err := uuid.Parse(id); err != nil {
		return Policy{}, ErrNotFound()
	}
	row := s.db.QueryRow(ctx, `SELECT `+policySelectColumns+` FROM collab.policy WHERE id = $1::uuid`, id)
	policy, err := scanPolicy(row)
	if err != nil {
		return Policy{}, mapPeoplePGError(err, nil)
	}
	return policy, nil
}

func (s *PGPolicyStore) ListPolicies(ctx context.Context, filter PolicyFilter) ([]Policy, *Error) {
	sharedScope, aerr := sharedScopeFromContract(filter.Scope)
	if aerr != nil {
		return nil, aerr
	}
	var q queryBuilder
	q.add("tenant_id = $%d::uuid", uuidArg(sharedScope.TenantID))
	q.add("scope_kind = $%d", string(sharedScope.Kind))
	q.add("workspace_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(sharedScope.WorkspaceID))
	q.add("project_id IS NOT DISTINCT FROM $%d::uuid", uuidPtrArg(sharedScope.ProjectID))
	q.add("scope_key = $%d::uuid", uuidArg(sharedScope.ScopeKey))
	if filter.Action != "" {
		q.add("action = $%d", filter.Action)
	}
	if filter.SubjectKind != "" {
		q.add("subject_kind = $%d", filter.SubjectKind)
	}
	if filter.SubjectID != "" {
		q.add("subject_id = $%d", filter.SubjectID)
	}
	if filter.AfterID != "" {
		if _, err := uuid.Parse(filter.AfterID); err != nil {
			return nil, ErrInvalidField("cursor", "cursor is invalid")
		}
		q.add("id > $%d::uuid", filter.AfterID)
	}
	sqlText := `SELECT ` + policySelectColumns + ` FROM collab.policy` + q.where() + ` ORDER BY id ASC`
	if filter.Limit > 0 {
		sqlText += fmt.Sprintf(" LIMIT %d", filter.Limit)
	}
	rows, err := s.db.Query(ctx, sqlText, q.args...)
	if err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	defer rows.Close()
	out := make([]Policy, 0)
	for rows.Next() {
		policy, scanErr := scanPolicy(rows)
		if scanErr != nil {
			return nil, ErrInternal()
		}
		out = append(out, policy)
	}
	if err := rows.Err(); err != nil {
		return nil, mapPeoplePGError(err, nil)
	}
	return out, nil
}

func policyScopeArgs(scope Scope) (string, string, string, string, string, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return "", "", "", "", "", aerr
	}
	workspace := ""
	if sharedScope.WorkspaceID != nil {
		workspace = sharedScope.WorkspaceID.String()
	}
	project := ""
	if sharedScope.ProjectID != nil {
		project = sharedScope.ProjectID.String()
	}
	return sharedScope.TenantID.String(), string(sharedScope.Kind), workspace, project, sharedScope.ScopeKey.String(), nil
}

func policyActorValue(raw string) (string, *Error) {
	if _, err := uuid.Parse(raw); err != nil {
		return "", ErrInternal()
	}
	return raw, nil
}

func (s *PGPolicyStore) CreatePolicy(ctx context.Context, policy Policy, validate func() *Error) (Policy, *Error) {
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Policy{}, aerr
		}
	}
	policy = normalizePolicyCreate(policy)
	if _, err := uuid.Parse(policy.ID); err != nil {
		policy.ID = uuid.NewString()
	}
	tenantID, scopeKind, workspace, project, scopeKey, aerr := policyScopeArgs(policy.Scope)
	if aerr != nil {
		return Policy{}, aerr
	}
	createdBy, aerr := policyActorValue(policy.CreatedBy)
	if aerr != nil {
		return Policy{}, aerr
	}
	updatedBy, aerr := policyActorValue(policy.UpdatedBy)
	if aerr != nil {
		return Policy{}, aerr
	}
	row := s.db.QueryRow(ctx, `
		INSERT INTO collab.policy (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, action, subject_kind, subject_id, effect)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, 1, $7::uuid, $8::uuid, $9, $10, $11, $12, $13, $14)
		RETURNING `+policySelectColumns,
		policy.ID, tenantID, scopeKind, nullableUUIDArg(workspace), nullableUUIDArg(project), scopeKey,
		createdBy, updatedBy, policy.CreatedAt, policy.UpdatedAt,
		string(policy.Action), string(policy.SubjectKind), policy.SubjectID, string(policy.Effect))
	created, err := scanPolicy(row)
	if err != nil {
		return Policy{}, mapPeoplePGError(err, nil)
	}
	return created, nil
}

func nullableUUIDArg(raw string) any {
	if raw == "" {
		return nil
	}
	return raw
}

func (s *PGPolicyStore) UpdatePolicy(ctx context.Context, policy Policy, expectedRev int64, validate func() *Error) (Policy, *Error) {
	if _, err := uuid.Parse(policy.ID); err != nil {
		return Policy{}, ErrNotFound()
	}
	if _, err := uuid.Parse(policy.TenantID); err != nil {
		return Policy{}, ErrNotFound()
	}
	tenantID, scopeKind, workspace, project, scopeKey, aerr := policyScopeArgs(policy.Scope)
	if aerr != nil {
		return Policy{}, aerr
	}
	if tenantID != policy.TenantID {
		return Policy{}, ErrNotFound()
	}
	updatedBy, aerr := policyActorValue(policy.UpdatedBy)
	if aerr != nil {
		return Policy{}, aerr
	}
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Policy{}, aerr
		}
	}
	row := s.db.QueryRow(ctx, `
		UPDATE collab.policy
		   SET scope_kind = $2, workspace_id = $3::uuid, project_id = $4::uuid, scope_key = $5::uuid,
		       action = $6, subject_kind = $7, subject_id = $8, effect = $9,
		       rev = rev + 1, updated_by = $10::uuid, updated_at = $11
		 WHERE id = $1::uuid AND tenant_id = $12::uuid AND rev = $13
		RETURNING `+policySelectColumns,
		policy.ID, scopeKind, nullableUUIDArg(workspace), nullableUUIDArg(project), scopeKey,
		string(policy.Action), string(policy.SubjectKind), policy.SubjectID, string(policy.Effect),
		updatedBy, policy.UpdatedAt, policy.TenantID, expectedRev)
	updated, err := scanPolicy(row)
	if err != nil {
		if aerr := mapPeoplePGError(err, nil); aerr.Code == CodeNotFound {
			current, getErr := s.GetPolicy(ctx, policy.ID)
			if getErr == nil && current.TenantID == policy.TenantID {
				return Policy{}, ErrRevConflict("")
			}
		}
		return Policy{}, mapPeoplePGError(err, nil)
	}
	return updated, nil
}

func (s *PGPolicyStore) DeletePolicy(ctx context.Context, tenantID, id string, expectedRev int64) (Policy, *Error) {
	if _, err := uuid.Parse(id); err != nil {
		return Policy{}, ErrNotFound()
	}
	if _, err := uuid.Parse(tenantID); err != nil {
		return Policy{}, ErrNotFound()
	}
	row := s.db.QueryRow(ctx, `DELETE FROM collab.policy WHERE id = $1::uuid AND tenant_id = $2::uuid AND rev = $3 RETURNING `+policySelectColumns, id, tenantID, expectedRev)
	deleted, err := scanPolicy(row)
	if err != nil {
		if aerr := mapPeoplePGError(err, nil); aerr.Code == CodeNotFound {
			current, getErr := s.GetPolicy(ctx, id)
			if getErr == nil && current.TenantID == tenantID {
				return Policy{}, ErrRevConflict("")
			}
		}
		return Policy{}, mapPeoplePGError(err, nil)
	}
	return deleted, nil
}
