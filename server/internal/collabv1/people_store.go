package collabv1

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// OrgFilter selects organization rows. Scope is matched exactly; State may be
// "active", "archived", or "all" (empty defaults to active).
type OrgFilter struct {
	TenantID uuid.UUID
	Scope    shared.Scope
	State    string
	AfterID  string
	Limit    int
}

// MemberFilter selects organization membership rows. The zero limit returns
// all rows.
type MemberFilter struct {
	TenantID uuid.UUID
	OrgID    uuid.UUID
	Role     string
	AfterID  string
	Limit    int
}

// BindingFilter selects binding rows. Scope is matched exactly; State may be
// "active", "archived", or "all" (empty defaults to active).
type BindingFilter struct {
	TenantID uuid.UUID
	Scope    shared.Scope
	Role     string
	OrgID    *uuid.UUID
	State    string
	AfterID  string
	Limit    int
}

// PeopleStore persists people organizations, their members, role bindings and
// requirement-level nominations. Implementations enforce row uniqueness and
// aggregate revision CAS; business validation lives in PeopleService.
type PeopleStore interface {
	CreateOrg(ctx context.Context, org shared.Org) (shared.Org, *Error)
	GetOrg(ctx context.Context, id uuid.UUID) (shared.Org, *Error)
	ListOrgs(ctx context.Context, filter OrgFilter) ([]shared.Org, *Error)
	UpdateOrg(ctx context.Context, org shared.Org, expectedRev int64) (shared.Org, *Error)
	ArchiveOrg(ctx context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Org, *Error)

	AddMember(ctx context.Context, member shared.OrgMember, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error)
	ListMembers(ctx context.Context, filter MemberFilter) ([]shared.OrgMember, *Error)
	ListUserMembers(ctx context.Context, tenantID, orgID, userID uuid.UUID) ([]shared.OrgMember, *Error)
	UpdateMember(ctx context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, role *string, rank *int, primary *bool, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error)
	DeleteMember(ctx context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.Org, *Error)

	CreateBinding(ctx context.Context, binding shared.Binding) (shared.Binding, *Error)
	GetBinding(ctx context.Context, id uuid.UUID) (shared.Binding, *Error)
	ListBindings(ctx context.Context, filter BindingFilter) ([]shared.Binding, *Error)
	UpdateBinding(ctx context.Context, binding shared.Binding, expectedRev int64) (shared.Binding, *Error)
	ArchiveBinding(ctx context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Binding, *Error)
	FindActiveBinding(ctx context.Context, tenantID uuid.UUID, scope shared.Scope, role string) (shared.Binding, bool, *Error)

	CreateNomination(ctx context.Context, nomination shared.Nomination) (shared.Nomination, *Error)
	ListNominations(ctx context.Context, tenantID, reqID uuid.UUID, role string) ([]shared.Nomination, *Error)
}

func cloneUUIDPtr(p *uuid.UUID) *uuid.UUID {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneRecordMeta(m shared.RecordMeta) shared.RecordMeta {
	m.WorkspaceID = cloneUUIDPtr(m.WorkspaceID)
	m.ProjectID = cloneUUIDPtr(m.ProjectID)
	return m
}

func cloneOrg(o shared.Org) shared.Org {
	o.RecordMeta = cloneRecordMeta(o.RecordMeta)
	return o
}

func cloneOrgMember(m shared.OrgMember) shared.OrgMember {
	m.RecordMeta = cloneRecordMeta(m.RecordMeta)
	return m
}

func cloneBinding(b shared.Binding) shared.Binding {
	b.RecordMeta = cloneRecordMeta(b.RecordMeta)
	return b
}

func cloneNomination(n shared.Nomination) shared.Nomination {
	n.RecordMeta = cloneRecordMeta(n.RecordMeta)
	return n
}

func scopeMatchesMeta(scope shared.Scope, meta shared.RecordMeta) bool {
	return scope.Kind == meta.ScopeKind &&
		scope.TenantID == meta.TenantID &&
		scope.ScopeKey == meta.ScopeKey &&
		uuidPtrEqual(scope.WorkspaceID, meta.WorkspaceID) &&
		uuidPtrEqual(scope.ProjectID, meta.ProjectID)
}

func uuidPtrEqual(a, b *uuid.UUID) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func stateMatches(filter, row string) bool {
	if filter == "" || filter == "all" {
		return true
	}
	return filter == row
}

func sortAndLimit[T any](rows []T, id func(T) string, afterID string, limit int) []T {
	sort.Slice(rows, func(i, j int) bool { return id(rows[i]) < id(rows[j]) })
	if afterID != "" {
		filtered := rows[:0]
		for _, row := range rows {
			if id(row) > afterID {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	return rows
}

// MemoryPeopleStore is a concurrency-safe in-memory PeopleStore for tests and
// the contract skeleton. It enforces the same uniqueness, archive and revision
// rules as PGPeopleStore.
type MemoryPeopleStore struct {
	mu          sync.RWMutex
	orgs        map[uuid.UUID]shared.Org
	members     map[uuid.UUID]shared.OrgMember
	bindings    map[uuid.UUID]shared.Binding
	nominations map[uuid.UUID]shared.Nomination
}

// NewMemoryPeopleStore creates an empty in-memory people store.
func NewMemoryPeopleStore() *MemoryPeopleStore {
	return &MemoryPeopleStore{
		orgs:        map[uuid.UUID]shared.Org{},
		members:     map[uuid.UUID]shared.OrgMember{},
		bindings:    map[uuid.UUID]shared.Binding{},
		nominations: map[uuid.UUID]shared.Nomination{},
	}
}

func (s *MemoryPeopleStore) CreateOrg(_ context.Context, org shared.Org) (shared.Org, *Error) {
	if err := org.Validate(); err != nil {
		return shared.Org{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.orgs[org.ID]; exists {
		return shared.Org{}, ErrInternal()
	}
	s.orgs[org.ID] = cloneOrg(org)
	return cloneOrg(org), nil
}

func (s *MemoryPeopleStore) GetOrg(_ context.Context, id uuid.UUID) (shared.Org, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	org, ok := s.orgs[id]
	if !ok {
		return shared.Org{}, ErrNotFound()
	}
	return cloneOrg(org), nil
}

func (s *MemoryPeopleStore) ListOrgs(_ context.Context, filter OrgFilter) ([]shared.Org, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]shared.Org, 0)
	for _, org := range s.orgs {
		if org.TenantID != filter.TenantID || !scopeMatchesMeta(filter.Scope, org.RecordMeta) || !stateMatches(filter.State, org.State) {
			continue
		}
		rows = append(rows, cloneOrg(org))
	}
	return sortAndLimit(rows, func(o shared.Org) string { return o.ID.String() }, filter.AfterID, filter.Limit), nil
}

func (s *MemoryPeopleStore) UpdateOrg(_ context.Context, org shared.Org, expectedRev int64) (shared.Org, *Error) {
	if err := org.Validate(); err != nil {
		return shared.Org{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.orgs[org.ID]
	if !ok || existing.TenantID != org.TenantID {
		return shared.Org{}, ErrNotFound()
	}
	if existing.Rev != expectedRev {
		return shared.Org{}, ErrRevConflict("")
	}
	if existing.State == shared.RecordStateArchived {
		return shared.Org{}, ErrInvalidField("state", "organization is archived")
	}
	org.RecordMeta.Rev = existing.Rev + 1
	org.RecordMeta.CreatedBy = existing.CreatedBy
	org.RecordMeta.CreatedAt = existing.CreatedAt
	org.State = existing.State
	s.orgs[org.ID] = cloneOrg(org)
	return cloneOrg(org), nil
}

func (s *MemoryPeopleStore) ArchiveOrg(_ context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Org, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.orgs[id]
	if !ok || existing.TenantID != tenantID {
		return shared.Org{}, ErrNotFound()
	}
	if existing.State == shared.RecordStateArchived {
		return cloneOrg(existing), nil
	}
	if existing.Rev != expectedRev {
		return shared.Org{}, ErrRevConflict("")
	}
	existing.State = shared.RecordStateArchived
	existing.Rev++
	existing.UpdatedBy = actor
	existing.UpdatedAt = now.UTC()
	s.orgs[id] = existing
	return cloneOrg(existing), nil
}

func memberKey(tenantID, orgID uuid.UUID, userID uuid.UUID, role string) string {
	return strings.Join([]string{tenantID.String(), orgID.String(), userID.String(), role}, "|")
}

func (s *MemoryPeopleStore) primaryTaken(tenantID, orgID uuid.UUID, role string, exceptID uuid.UUID) bool {
	for _, m := range s.members {
		if m.ID == exceptID {
			continue
		}
		if m.TenantID == tenantID && m.OrgID == orgID && m.Role == role && m.IsPrimary {
			return true
		}
	}
	return false
}

func (s *MemoryPeopleStore) AddMember(_ context.Context, member shared.OrgMember, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error) {
	if err := member.Validate(); err != nil {
		return shared.OrgMember{}, shared.Org{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	org, ok := s.orgs[member.OrgID]
	if !ok || org.TenantID != member.TenantID {
		return shared.OrgMember{}, shared.Org{}, ErrNotFound()
	}
	if org.State == shared.RecordStateArchived {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("state", "organization is archived")
	}
	if org.Rev != expectedOrgRev {
		return shared.OrgMember{}, shared.Org{}, ErrRevConflict("")
	}
	for _, m := range s.members {
		if m.TenantID == member.TenantID && m.OrgID == member.OrgID && m.UserID == member.UserID && m.Role == member.Role {
			return shared.OrgMember{}, shared.Org{}, ErrInvalidField("role", "user already has this role in the organization")
		}
	}
	if member.IsPrimary && s.primaryTaken(member.TenantID, member.OrgID, member.Role, uuid.Nil) {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("primary", "another member is already primary for this role")
	}
	s.members[member.ID] = cloneOrgMember(member)
	org.Rev++
	org.UpdatedBy = member.CreatedBy
	org.UpdatedAt = member.CreatedAt
	s.orgs[org.ID] = org
	return cloneOrgMember(member), cloneOrg(org), nil
}

func (s *MemoryPeopleStore) ListMembers(_ context.Context, filter MemberFilter) ([]shared.OrgMember, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]shared.OrgMember, 0)
	for _, m := range s.members {
		if m.TenantID != filter.TenantID || m.OrgID != filter.OrgID {
			continue
		}
		if filter.Role != "" && m.Role != filter.Role {
			continue
		}
		rows = append(rows, cloneOrgMember(m))
	}
	return sortAndLimit(rows, func(m shared.OrgMember) string { return m.ID.String() }, filter.AfterID, filter.Limit), nil
}

func (s *MemoryPeopleStore) ListUserMembers(_ context.Context, tenantID, orgID, userID uuid.UUID) ([]shared.OrgMember, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]shared.OrgMember, 0)
	for _, m := range s.members {
		if m.TenantID == tenantID && m.OrgID == orgID && m.UserID == userID {
			rows = append(rows, cloneOrgMember(m))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Role != rows[j].Role {
			return rows[i].Role < rows[j].Role
		}
		return rows[i].ID.String() < rows[j].ID.String()
	})
	return rows, nil
}

func selectUserMember(rows []shared.OrgMember, currentRole string) (shared.OrgMember, *Error) {
	if len(rows) == 0 {
		return shared.OrgMember{}, ErrNotFound()
	}
	if currentRole != "" {
		for _, row := range rows {
			if row.Role == currentRole {
				return row, nil
			}
		}
		return shared.OrgMember{}, ErrNotFound()
	}
	if len(rows) > 1 {
		return shared.OrgMember{}, ErrInvalidField("role", "user has multiple roles in this organization; specify the role query parameter")
	}
	return rows[0], nil
}

func (s *MemoryPeopleStore) UpdateMember(_ context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, role *string, rank *int, primary *bool, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.OrgMember, shared.Org, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	org, ok := s.orgs[orgID]
	if !ok || org.TenantID != tenantID {
		return shared.OrgMember{}, shared.Org{}, ErrNotFound()
	}
	if org.State == shared.RecordStateArchived {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("state", "organization is archived")
	}
	if org.Rev != expectedOrgRev {
		return shared.OrgMember{}, shared.Org{}, ErrRevConflict("")
	}
	rows := s.userMembersLocked(tenantID, orgID, userID)
	target, aerr := selectUserMember(rows, currentRole)
	if aerr != nil {
		return shared.OrgMember{}, shared.Org{}, aerr
	}
	newRole := target.Role
	if role != nil {
		newRole = *role
	}
	if newRole != target.Role {
		for _, m := range s.members {
			if m.ID != target.ID && m.TenantID == tenantID && m.OrgID == orgID && m.UserID == userID && m.Role == newRole {
				return shared.OrgMember{}, shared.Org{}, ErrInvalidField("role", "user already has this role in the organization")
			}
		}
	}
	newPrimary := target.IsPrimary
	if primary != nil {
		newPrimary = *primary
	}
	if newPrimary && s.primaryTaken(tenantID, orgID, newRole, target.ID) {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("primary", "another member is already primary for this role")
	}
	newRank := target.Rank
	if rank != nil {
		newRank = *rank
	}
	if target.IsPrimary && newRole != target.Role && s.primaryTaken(tenantID, orgID, newRole, target.ID) {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("primary", "another member is already primary for this role")
	}
	target.Role = newRole
	target.Rank = newRank
	target.IsPrimary = newPrimary
	target.Rev++
	target.UpdatedBy = actor
	target.UpdatedAt = now.UTC()
	if err := target.Validate(); err != nil {
		return shared.OrgMember{}, shared.Org{}, ErrInvalidField("rank", "rank must be non-negative")
	}
	s.members[target.ID] = cloneOrgMember(target)
	org.Rev++
	org.UpdatedBy = actor
	org.UpdatedAt = now.UTC()
	s.orgs[org.ID] = org
	return cloneOrgMember(target), cloneOrg(org), nil
}

func (s *MemoryPeopleStore) DeleteMember(_ context.Context, tenantID, orgID, userID uuid.UUID, currentRole string, actor uuid.UUID, now time.Time, expectedOrgRev int64) (shared.Org, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	org, ok := s.orgs[orgID]
	if !ok || org.TenantID != tenantID {
		return shared.Org{}, ErrNotFound()
	}
	if org.State == shared.RecordStateArchived {
		return shared.Org{}, ErrInvalidField("state", "organization is archived")
	}
	if org.Rev != expectedOrgRev {
		return shared.Org{}, ErrRevConflict("")
	}
	rows := s.userMembersLocked(tenantID, orgID, userID)
	target, aerr := selectUserMember(rows, currentRole)
	if aerr != nil {
		return shared.Org{}, aerr
	}
	delete(s.members, target.ID)
	org.Rev++
	org.UpdatedBy = actor
	org.UpdatedAt = now.UTC()
	s.orgs[org.ID] = org
	return cloneOrg(org), nil
}

func (s *MemoryPeopleStore) userMembersLocked(tenantID, orgID, userID uuid.UUID) []shared.OrgMember {
	rows := make([]shared.OrgMember, 0)
	for _, m := range s.members {
		if m.TenantID == tenantID && m.OrgID == orgID && m.UserID == userID {
			rows = append(rows, cloneOrgMember(m))
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Role != rows[j].Role {
			return rows[i].Role < rows[j].Role
		}
		return rows[i].ID.String() < rows[j].ID.String()
	})
	return rows
}

func (s *MemoryPeopleStore) activeBindingExists(tenantID uuid.UUID, scope shared.Scope, role string, exceptID uuid.UUID) bool {
	for _, b := range s.bindings {
		if b.ID == exceptID {
			continue
		}
		if b.TenantID == tenantID && b.State == shared.RecordStateActive && b.Role == role && scopeMatchesMeta(scope, b.RecordMeta) {
			return true
		}
	}
	return false
}

func (s *MemoryPeopleStore) CreateBinding(_ context.Context, binding shared.Binding) (shared.Binding, *Error) {
	if err := binding.Validate(); err != nil {
		return shared.Binding{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	org, ok := s.orgs[binding.OrgID]
	if !ok || org.TenantID != binding.TenantID {
		return shared.Binding{}, ErrNotFound()
	}
	scope, err := binding.RecordMeta.Scope()
	if err != nil {
		return shared.Binding{}, ErrInternal()
	}
	if s.activeBindingExists(binding.TenantID, scope, binding.Role, uuid.Nil) {
		return shared.Binding{}, ErrInvalidField("role", "a binding for this scope and role already exists")
	}
	s.bindings[binding.ID] = cloneBinding(binding)
	return cloneBinding(binding), nil
}

func (s *MemoryPeopleStore) GetBinding(_ context.Context, id uuid.UUID) (shared.Binding, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	binding, ok := s.bindings[id]
	if !ok {
		return shared.Binding{}, ErrNotFound()
	}
	return cloneBinding(binding), nil
}

func (s *MemoryPeopleStore) ListBindings(_ context.Context, filter BindingFilter) ([]shared.Binding, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]shared.Binding, 0)
	for _, b := range s.bindings {
		if b.TenantID != filter.TenantID || !scopeMatchesMeta(filter.Scope, b.RecordMeta) || !stateMatches(filter.State, b.State) {
			continue
		}
		if filter.Role != "" && b.Role != filter.Role {
			continue
		}
		if filter.OrgID != nil && b.OrgID != *filter.OrgID {
			continue
		}
		rows = append(rows, cloneBinding(b))
	}
	return sortAndLimit(rows, func(b shared.Binding) string { return b.ID.String() }, filter.AfterID, filter.Limit), nil
}

func (s *MemoryPeopleStore) UpdateBinding(_ context.Context, binding shared.Binding, expectedRev int64) (shared.Binding, *Error) {
	if err := binding.Validate(); err != nil {
		return shared.Binding{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.bindings[binding.ID]
	if !ok || existing.TenantID != binding.TenantID {
		return shared.Binding{}, ErrNotFound()
	}
	if existing.State == shared.RecordStateArchived {
		return shared.Binding{}, ErrInvalidField("state", "binding is archived")
	}
	if existing.Rev != expectedRev {
		return shared.Binding{}, ErrRevConflict("")
	}
	scope, err := binding.RecordMeta.Scope()
	if err != nil {
		return shared.Binding{}, ErrInternal()
	}
	if binding.State == shared.RecordStateActive && s.activeBindingExists(binding.TenantID, scope, binding.Role, binding.ID) {
		return shared.Binding{}, ErrInvalidField("role", "a binding for this scope and role already exists")
	}
	binding.RecordMeta.Rev = existing.Rev + 1
	binding.RecordMeta.CreatedBy = existing.CreatedBy
	binding.RecordMeta.CreatedAt = existing.CreatedAt
	s.bindings[binding.ID] = cloneBinding(binding)
	return cloneBinding(binding), nil
}

func (s *MemoryPeopleStore) ArchiveBinding(_ context.Context, id, tenantID, actor uuid.UUID, now time.Time, expectedRev int64) (shared.Binding, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.bindings[id]
	if !ok || existing.TenantID != tenantID {
		return shared.Binding{}, ErrNotFound()
	}
	if existing.State == shared.RecordStateArchived {
		return cloneBinding(existing), nil
	}
	if existing.Rev != expectedRev {
		return shared.Binding{}, ErrRevConflict("")
	}
	existing.State = shared.RecordStateArchived
	existing.Rev++
	existing.UpdatedBy = actor
	existing.UpdatedAt = now.UTC()
	s.bindings[id] = existing
	return cloneBinding(existing), nil
}

func (s *MemoryPeopleStore) FindActiveBinding(_ context.Context, tenantID uuid.UUID, scope shared.Scope, role string) (shared.Binding, bool, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, b := range s.bindings {
		if b.TenantID == tenantID && b.State == shared.RecordStateActive && b.Role == role && scopeMatchesMeta(scope, b.RecordMeta) {
			return cloneBinding(b), true, nil
		}
	}
	return shared.Binding{}, false, nil
}

func (s *MemoryPeopleStore) CreateNomination(_ context.Context, nomination shared.Nomination) (shared.Nomination, *Error) {
	if err := nomination.Validate(); err != nil {
		return shared.Nomination{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.nominations {
		if n.TenantID == nomination.TenantID && n.ReqID == nomination.ReqID && n.Role == nomination.Role && n.UserID == nomination.UserID {
			return shared.Nomination{}, ErrInvalidField("user", "user is already nominated for this role")
		}
	}
	s.nominations[nomination.ID] = cloneNomination(nomination)
	return cloneNomination(nomination), nil
}

func (s *MemoryPeopleStore) ListNominations(_ context.Context, tenantID, reqID uuid.UUID, role string) ([]shared.Nomination, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows := make([]shared.Nomination, 0)
	for _, n := range s.nominations {
		if n.TenantID != tenantID || n.ReqID != reqID || n.Role != role {
			continue
		}
		rows = append(rows, cloneNomination(n))
	}
	sort.Slice(rows, func(i, j int) bool {
		if !rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].CreatedAt.Before(rows[j].CreatedAt)
		}
		return rows[i].ID.String() < rows[j].ID.String()
	})
	return rows, nil
}

var _ PeopleStore = (*MemoryPeopleStore)(nil)
