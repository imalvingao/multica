package collabv1

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// GateConfig is the stage-gate configuration that affects role resolution.
// Exempt marks an explicitly configured check-exempt gate; Mode overrides the
// multi-assignee mode of a scope binding for the current stage node; Action is
// the trusted operation permission supplied by the stage-gate, acceptance, or
// baseline-confirmation domain (gate.vote, acceptance.decide,
// acceptance.user_confirm, or baseline.confirm). An empty Action defaults to
// gate.vote.
type GateConfig struct {
	Exempt bool
	Mode   string
	Action Permission
	// DisallowUpwardFallback restricts binding resolution to the requested
	// scope and disables the project -> workspace -> tenant fallback chain
	// when the trusted stage configuration requires exact-scope binding.
	DisallowUpwardFallback bool
}

// GateConfigReader supplies trusted, server-side gate configuration to the
// resolver. The HTTP resolve request never carries an exempt flag or action:
// exemption and operation permission are only honored when this reader (owned
// by the gate/template slice) reports them. A nil reader means no gate is
// exempt, no node mode override applies, and the action defaults to gate.vote.
type GateConfigReader interface {
	ResolveGateConfig(ctx context.Context, scope Scope, reqID, stage, role string) (GateConfig, *Error)
}

// isResolutionAction reports whether perm is one of the trusted server-side
// operation permissions a resolution may evaluate candidates against.
func isResolutionAction(perm Permission) bool {
	switch perm {
	case PermGateVote, PermAcceptanceDecide, PermAcceptanceUserConfirm, PermBaselineConfirm:
		return true
	}
	return false
}

// PeopleService implements the people-organization CRUD operations and the
// role-to-person resolution engine. Authorization is enforced by the HTTP
// guard; the service performs tenant/scope consistency, ownership, membership
// and RBAC joint checks required by the domain rules.
type PeopleService struct {
	authz        *Authorizer
	store        PeopleStore
	gateConfig   GateConfigReader
	requirements RequirementReader
	now          func() time.Time
}

// NewPeopleService builds a PeopleService over the given store. A nil
// RequirementReader fails closed for requirement-scoped resolution and
// nomination operations.
func NewPeopleService(authz *Authorizer, store PeopleStore, gate GateConfigReader, requirements RequirementReader, now func() time.Time) *PeopleService {
	if store == nil {
		store = NewMemoryPeopleStore()
	}
	if now == nil {
		now = time.Now
	}
	return &PeopleService{authz: authz, store: store, gateConfig: gate, requirements: requirements, now: now}
}

func (s *PeopleService) nowTime() time.Time { return s.now().UTC() }

func (s *PeopleService) actorUUID(id Identity) (uuid.UUID, *Error) {
	raw := id.ActorID()
	if raw == "" {
		return uuid.Nil, ErrInternal()
	}
	actor, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, ErrInternal()
	}
	return actor, nil
}

func (s *PeopleService) checkCallerTenant(id Identity, tenant uuid.UUID) *Error {
	if id.TenantID != "" && id.TenantID != tenant.String() {
		return ErrDenied("tenant mismatch")
	}
	return nil
}

func recordScope(meta shared.RecordMeta) (shared.Scope, *Error) {
	scope, err := meta.Scope()
	if err != nil {
		return shared.Scope{}, ErrInternal()
	}
	return scope, nil
}

func normalizeStateFilter(raw string) (string, *Error) {
	state := strings.ToLower(strings.TrimSpace(raw))
	switch state {
	case "":
		return shared.RecordStateActive, nil
	case shared.RecordStateActive, shared.RecordStateArchived, "all":
		return state, nil
	default:
		return "", ErrInvalidField("state", "state must be active, archived or all")
	}
}

func effectiveLimit(limit int) int {
	if limit <= 0 {
		return DefaultPageSize
	}
	return limit
}

// ---- organizations ----

// CreateOrg creates an organization in the requested scope.
func (s *PeopleService) CreateOrg(ctx context.Context, id Identity, scope Scope, req OrgCreateRequest) (OrgView, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return OrgView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return OrgView{}, aerr
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return OrgView{}, aerr
	}
	name, aerr := normalizeName(req.Name)
	if aerr != nil {
		return OrgView{}, aerr
	}
	meta, err := shared.NewRecordMeta(sharedScope.TenantID, sharedScope, actor, s.nowTime())
	if err != nil {
		return OrgView{}, ErrInternal()
	}
	org := shared.Org{RecordMeta: meta, Name: name, State: shared.RecordStateActive}
	saved, aerr := s.store.CreateOrg(ctx, org)
	if aerr != nil {
		return OrgView{}, aerr
	}
	return orgView(saved), nil
}

// ListOrgs lists organizations in the exact target scope.
func (s *PeopleService) ListOrgs(ctx context.Context, id Identity, scope Scope, query OrgListQuery, page Page) ([]OrgView, string, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListOrgs(ctx, OrgFilter{
		TenantID: sharedScope.TenantID,
		Scope:    sharedScope,
		State:    state,
		AfterID:  page.AfterID,
		Limit:    limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]OrgView, 0, len(rows))
	for _, org := range rows {
		views = append(views, orgView(org))
	}
	return views, next, nil
}

func (s *PeopleService) loadOrg(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID) (shared.Org, *Error) {
	org, aerr := s.store.GetOrg(ctx, orgID)
	if aerr != nil {
		return shared.Org{}, aerr
	}
	if org.TenantID.String() != scope.TenantID {
		return shared.Org{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, org.TenantID); aerr != nil {
		return shared.Org{}, aerr
	}
	return org, nil
}

// GetOrg returns one organization.
func (s *PeopleService) GetOrg(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID) (OrgView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return OrgView{}, aerr
	}
	return orgView(org), nil
}

// UpdateOrg renames an organization.
func (s *PeopleService) UpdateOrg(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID, req OrgPatchRequest, expectedRev int64) (OrgView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return OrgView{}, aerr
	}
	if req.Name == nil {
		return OrgView{}, ErrInvalidField("name", "name is required")
	}
	name, aerr := normalizeName(*req.Name)
	if aerr != nil {
		return OrgView{}, aerr
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return OrgView{}, aerr
	}
	org.Name = name
	org.UpdatedBy = actor
	org.UpdatedAt = s.nowTime()
	saved, aerr := s.store.UpdateOrg(ctx, org, expectedRev)
	if aerr != nil {
		return OrgView{}, aerr
	}
	return orgView(saved), nil
}

// ArchiveOrg archives an organization. Repeated archives are idempotent and
// return the archived organization.
func (s *PeopleService) ArchiveOrg(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID, expectedRev int64) (OrgView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return OrgView{}, aerr
	}
	if org.State == shared.RecordStateArchived {
		return orgView(org), nil
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return OrgView{}, aerr
	}
	saved, aerr := s.store.ArchiveOrg(ctx, org.ID, org.TenantID, actor, s.nowTime(), expectedRev)
	if aerr != nil {
		return OrgView{}, aerr
	}
	return orgView(saved), nil
}

// ---- organization members ----

// AddMember adds a human tenant member to an organization role. One person
// may hold several roles; a role may have several people. At most one member
// per (organization, role) may be flagged primary.
func (s *PeopleService) AddMember(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID, req MemberCreateRequest, expectedOrgRev int64) (MemberView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return MemberView{}, aerr
	}
	if org.State == shared.RecordStateArchived {
		return MemberView{}, ErrInvalidField("state", "organization is archived")
	}
	userID, aerr := parseUUIDField("user", req.User)
	if aerr != nil {
		return MemberView{}, aerr
	}
	role, aerr := normalizeRole(req.Role)
	if aerr != nil {
		return MemberView{}, aerr
	}
	rank := 0
	if req.Rank != nil {
		rank = *req.Rank
	}
	if rank < 0 {
		return MemberView{}, ErrInvalidField("rank", "rank must be non-negative")
	}
	primary := false
	if req.Primary != nil {
		primary = *req.Primary
	}
	if s.authz != nil {
		ok, aerr := s.authz.ActiveTenantMember(ctx, org.TenantID.String(), userID.String())
		if aerr != nil {
			return MemberView{}, aerr
		}
		if !ok {
			return MemberView{}, ErrInvalidField("user", "user must be an active member of the tenant")
		}
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return MemberView{}, aerr
	}
	orgScope, aerr := recordScope(org.RecordMeta)
	if aerr != nil {
		return MemberView{}, aerr
	}
	meta, err := shared.NewRecordMeta(org.TenantID, orgScope, actor, s.nowTime())
	if err != nil {
		return MemberView{}, ErrInternal()
	}
	member := shared.OrgMember{
		RecordMeta: meta,
		OrgID:      org.ID,
		UserID:     userID,
		Role:       role,
		Rank:       rank,
		IsPrimary:  primary,
	}
	saved, updatedOrg, aerr := s.store.AddMember(ctx, member, expectedOrgRev)
	if aerr != nil {
		return MemberView{}, aerr
	}
	return memberView(saved, updatedOrg.Rev), nil
}

// ListMembers lists the members of an organization, optionally filtered by
// role.
func (s *PeopleService) ListMembers(ctx context.Context, id Identity, scope Scope, orgID uuid.UUID, roleFilter string, page Page) ([]MemberView, string, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListMembers(ctx, MemberFilter{
		TenantID: org.TenantID,
		OrgID:    org.ID,
		Role:     strings.TrimSpace(roleFilter),
		AfterID:  page.AfterID,
		Limit:    limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]MemberView, 0, len(rows))
	for _, member := range rows {
		views = append(views, memberView(member, org.Rev))
	}
	return views, next, nil
}

// PatchMember updates a member row. currentRole selects the row when the user
// holds several roles in the organization.
func (s *PeopleService) PatchMember(ctx context.Context, id Identity, scope Scope, orgID, userID uuid.UUID, currentRole string, req MemberPatchRequest, expectedOrgRev int64) (MemberView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return MemberView{}, aerr
	}
	if org.State == shared.RecordStateArchived {
		return MemberView{}, ErrInvalidField("state", "organization is archived")
	}
	if req.Role == nil && req.Rank == nil && req.Primary == nil {
		return MemberView{}, ErrInvalidField("", "at least one of role, rank or primary is required")
	}
	var role *string
	if req.Role != nil {
		normalized, aerr := normalizeRole(*req.Role)
		if aerr != nil {
			return MemberView{}, aerr
		}
		role = &normalized
	}
	if req.Rank != nil && *req.Rank < 0 {
		return MemberView{}, ErrInvalidField("rank", "rank must be non-negative")
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return MemberView{}, aerr
	}
	saved, updatedOrg, aerr := s.store.UpdateMember(ctx, org.TenantID, org.ID, userID, strings.TrimSpace(currentRole), role, req.Rank, req.Primary, actor, s.nowTime(), expectedOrgRev)
	if aerr != nil {
		return MemberView{}, aerr
	}
	return memberView(saved, updatedOrg.Rev), nil
}

// DeleteMember removes a member row and returns the updated organization view
// (whose rev advanced with the membership mutation).
func (s *PeopleService) DeleteMember(ctx context.Context, id Identity, scope Scope, orgID, userID uuid.UUID, currentRole string, expectedOrgRev int64) (OrgView, *Error) {
	org, aerr := s.loadOrg(ctx, id, scope, orgID)
	if aerr != nil {
		return OrgView{}, aerr
	}
	if org.State == shared.RecordStateArchived {
		return OrgView{}, ErrInvalidField("state", "organization is archived")
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return OrgView{}, aerr
	}
	updatedOrg, aerr := s.store.DeleteMember(ctx, org.TenantID, org.ID, userID, strings.TrimSpace(currentRole), actor, s.nowTime(), expectedOrgRev)
	if aerr != nil {
		return OrgView{}, aerr
	}
	return orgView(updatedOrg), nil
}

// ---- scope bindings ----

func (s *PeopleService) validateBindingOrg(ctx context.Context, id Identity, bindingScope Scope, orgID uuid.UUID, field string) (shared.Org, *Error) {
	org, aerr := s.store.GetOrg(ctx, orgID)
	if aerr != nil {
		if aerr.Code == CodeNotFound {
			return shared.Org{}, ErrNotFound()
		}
		return shared.Org{}, aerr
	}
	if org.TenantID.String() != bindingScope.TenantID {
		return shared.Org{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, org.TenantID); aerr != nil {
		return shared.Org{}, aerr
	}
	if org.State != shared.RecordStateActive {
		return shared.Org{}, ErrInvalidField(field, "organization is archived")
	}
	orgScope, aerr := recordScope(org.RecordMeta)
	if aerr != nil {
		return shared.Org{}, aerr
	}
	contractOrgScope := contractScopeFromShared(orgScope)
	if s.authz != nil {
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermOrgRead, contractOrgScope); aerr != nil {
			return shared.Org{}, aerr
		}
	}
	if !ScopeCovers(contractOrgScope, bindingScope) {
		return shared.Org{}, ErrScopeMismatch("binding scope must be within the organization scope")
	}
	return org, nil
}

// CreateBinding binds a role at a scope to an organization. The binding scope
// must be contained in the organization's own scope, and the organization must
// belong to the same tenant.
func (s *PeopleService) CreateBinding(ctx context.Context, id Identity, scope Scope, req BindingCreateRequest) (BindingView, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return BindingView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return BindingView{}, aerr
	}
	orgID, aerr := parseUUIDField("org", req.Org)
	if aerr != nil {
		return BindingView{}, aerr
	}
	role, aerr := normalizeRole(req.Role)
	if aerr != nil {
		return BindingView{}, aerr
	}
	mode, aerr := normalizeBindingMode(req.Mode, true)
	if aerr != nil {
		return BindingView{}, aerr
	}
	org, aerr := s.validateBindingOrg(ctx, id, scope, orgID, "org")
	if aerr != nil {
		return BindingView{}, aerr
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return BindingView{}, aerr
	}
	meta, err := shared.NewRecordMeta(sharedScope.TenantID, sharedScope, actor, s.nowTime())
	if err != nil {
		return BindingView{}, ErrInternal()
	}
	binding := shared.Binding{
		RecordMeta: meta,
		OrgID:      org.ID,
		Role:       role,
		Mode:       mode,
		State:      shared.RecordStateActive,
	}
	saved, aerr := s.store.CreateBinding(ctx, binding)
	if aerr != nil {
		return BindingView{}, aerr
	}
	return bindingView(saved), nil
}

// ListBindings lists the active (by default) bindings of the exact scope.
func (s *PeopleService) ListBindings(ctx context.Context, id Identity, scope Scope, query BindingListQuery, page Page) ([]BindingView, string, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	var orgID *uuid.UUID
	if strings.TrimSpace(query.Org) != "" {
		parsed, aerr := parseUUIDField("org", strings.TrimSpace(query.Org))
		if aerr != nil {
			return nil, "", aerr
		}
		orgID = &parsed
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListBindings(ctx, BindingFilter{
		TenantID: sharedScope.TenantID,
		Scope:    sharedScope,
		Role:     strings.TrimSpace(query.Role),
		OrgID:    orgID,
		State:    state,
		AfterID:  page.AfterID,
		Limit:    limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]BindingView, 0, len(rows))
	for _, binding := range rows {
		views = append(views, bindingView(binding))
	}
	return views, next, nil
}

func (s *PeopleService) loadBinding(ctx context.Context, id Identity, scope Scope, bindingID uuid.UUID) (shared.Binding, *Error) {
	binding, aerr := s.store.GetBinding(ctx, bindingID)
	if aerr != nil {
		return shared.Binding{}, aerr
	}
	if binding.TenantID.String() != scope.TenantID {
		return shared.Binding{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, binding.TenantID); aerr != nil {
		return shared.Binding{}, aerr
	}
	return binding, nil
}

// GetBinding returns one binding.
func (s *PeopleService) GetBinding(ctx context.Context, id Identity, scope Scope, bindingID uuid.UUID) (BindingView, *Error) {
	binding, aerr := s.loadBinding(ctx, id, scope, bindingID)
	if aerr != nil {
		return BindingView{}, aerr
	}
	return bindingView(binding), nil
}

// UpdateBinding changes the organization, role or multi-assignee mode of a
// binding. The binding scope is immutable.
func (s *PeopleService) UpdateBinding(ctx context.Context, id Identity, scope Scope, bindingID uuid.UUID, req BindingPatchRequest, expectedRev int64) (BindingView, *Error) {
	binding, aerr := s.loadBinding(ctx, id, scope, bindingID)
	if aerr != nil {
		return BindingView{}, aerr
	}
	if binding.State == shared.RecordStateArchived {
		return BindingView{}, ErrInvalidField("state", "binding is archived")
	}
	if req.Org == nil && req.Role == nil && req.Mode == nil {
		return BindingView{}, ErrInvalidField("", "at least one of org, role or mode is required")
	}
	if req.Org != nil {
		orgID, aerr := parseUUIDField("org", *req.Org)
		if aerr != nil {
			return BindingView{}, aerr
		}
		bindingSharedScope, aerr := recordScope(binding.RecordMeta)
		if aerr != nil {
			return BindingView{}, aerr
		}
		org, aerr := s.validateBindingOrg(ctx, id, contractScopeFromShared(bindingSharedScope), orgID, "org")
		if aerr != nil {
			return BindingView{}, aerr
		}
		binding.OrgID = org.ID
	}
	if req.Role != nil {
		role, aerr := normalizeRole(*req.Role)
		if aerr != nil {
			return BindingView{}, aerr
		}
		binding.Role = role
	}
	if req.Mode != nil {
		mode, aerr := normalizeBindingMode(*req.Mode, false)
		if aerr != nil {
			return BindingView{}, aerr
		}
		binding.Mode = mode
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return BindingView{}, aerr
	}
	binding.UpdatedBy = actor
	binding.UpdatedAt = s.nowTime()
	saved, aerr := s.store.UpdateBinding(ctx, binding, expectedRev)
	if aerr != nil {
		return BindingView{}, aerr
	}
	return bindingView(saved), nil
}

// ArchiveBinding archives a binding. Repeated archives are idempotent.
func (s *PeopleService) ArchiveBinding(ctx context.Context, id Identity, scope Scope, bindingID uuid.UUID, expectedRev int64) (BindingView, *Error) {
	binding, aerr := s.loadBinding(ctx, id, scope, bindingID)
	if aerr != nil {
		return BindingView{}, aerr
	}
	if binding.State == shared.RecordStateArchived {
		return bindingView(binding), nil
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return BindingView{}, aerr
	}
	saved, aerr := s.store.ArchiveBinding(ctx, binding.ID, binding.TenantID, actor, s.nowTime(), expectedRev)
	if aerr != nil {
		return BindingView{}, aerr
	}
	return bindingView(saved), nil
}

// ---- role resolution engine ----

type resolveCandidate struct {
	userID  string
	primary bool
}

func dedupeCandidates(candidates []resolveCandidate) []resolveCandidate {
	seen := make(map[string]struct{}, len(candidates))
	out := make([]resolveCandidate, 0, len(candidates))
	for _, candidate := range candidates {
		if _, ok := seen[candidate.userID]; ok {
			continue
		}
		seen[candidate.userID] = struct{}{}
		out = append(out, candidate)
	}
	return out
}

func scopeFallbackChain(scope shared.Scope) []shared.Scope {
	chain := []shared.Scope{scope}
	switch scope.Kind {
	case shared.ScopeProject:
		if ws, err := shared.WorkspaceScope(scope.TenantID, *scope.WorkspaceID); err == nil {
			chain = append(chain, ws)
		}
		if tenant, err := shared.TenantScope(scope.TenantID); err == nil {
			chain = append(chain, tenant)
		}
	case shared.ScopeWorkspace:
		if tenant, err := shared.TenantScope(scope.TenantID); err == nil {
			chain = append(chain, tenant)
		}
	}
	return chain
}

func sortOrgMembers(members []shared.OrgMember) []shared.OrgMember {
	sorted := make([]shared.OrgMember, len(members))
	copy(sorted, members)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Rank != sorted[j].Rank {
			return sorted[i].Rank < sorted[j].Rank
		}
		if !sorted[i].CreatedAt.Equal(sorted[j].CreatedAt) {
			return sorted[i].CreatedAt.Before(sorted[j].CreatedAt)
		}
		return sorted[i].ID.String() < sorted[j].ID.String()
	})
	return sorted
}

// Resolve resolves the human assignees for a requirement stage role.
//
// The requirement is loaded from the authoritative requirement reader before
// any gate configuration, nomination or binding data is read. The requested
// scope must match the requirement scope exactly, the caller must hold
// binding.read on that scope and requirement.read on the requirement scope,
// and cross-tenant requirements are hidden as not found. Parent workspace or
// tenant scopes never substitute for the requirement's own project scope, so
// project gate configuration, fallback restrictions and candidate checks can
// never be bypassed by requesting a broader scope.
//
// Priority:
//  1. explicit requirement/task assignees (request executors, then stored
//     requirement nominations for the role);
//  2. the first active binding found along project → workspace → tenant for
//     the requested scope, whose organization members holding the role are
//     returned;
//  3. otherwise the role is unmapped and ROLE_UNMAPPED (角色未分配) is returned.
//
// The resolved candidates are jointly checked against RBAC: every selected
// person must independently hold the scope access and the trusted operation
// permission (gate.vote by default, or the trusted action supplied by gate
// configuration / ResolveForPermission). An organization membership never
// grants access; a candidate without permission blocks the resolution with a
// generic 422 ROLE_FORBIDDEN.
func (s *PeopleService) Resolve(ctx context.Context, id Identity, scope Scope, req ResolveRequest) (ResolveView, *Error) {
	return s.resolveWithPermission(ctx, id, scope, req, "")
}

// ResolveForPermission resolves like Resolve but checks candidates against an
// explicit trusted operation permission chosen by a server-side slice:
// gate.vote, acceptance.decide, acceptance.user_confirm, or baseline.confirm.
// The caller-side RBAC checks (requirement.read and binding.read) remain in
// force for this public-style resolution adapter.
func (s *PeopleService) ResolveForPermission(ctx context.Context, id Identity, scope Scope, req ResolveRequest, perm Permission) (ResolveView, *Error) {
	if !isResolutionAction(perm) {
		return ResolveView{}, ErrInternal()
	}
	return s.resolveWithPermission(ctx, id, scope, req, perm)
}

// resolveInternalOptions carries trusted server-side resolution inputs. The
// zero value keeps the public /resolve isolation and RBAC checks.
type resolveInternalOptions struct {
	// trusted marks an internal caller that has already loaded and authorized
	// the authoritative requirement (for example baseline confirmation). It
	// still resolves candidates through the same nominations, bindings, mode
	// and per-candidate RBAC checks as public resolution.
	trusted bool
	// requirementCandidates supplies authoritative requirement-level role
	// assignees. It is considered after stored nominations and before scope
	// bindings, matching the requirement-designation priority.
	requirementCandidates []string
	// audit records resolution audit rows. Callers performing a read-only
	// allowed_actions evaluation pass false so eligibility checks have no side
	// effects.
	audit bool
	// ignoreGateConfig makes trusted slice callers (stage gates) rely solely on
	// their own frozen configuration instead of legacy gate configuration rows.
	ignoreGateConfig bool
}

func (s *PeopleService) resolveWithPermission(ctx context.Context, id Identity, scope Scope, req ResolveRequest, perm Permission) (ResolveView, *Error) {
	return s.resolveInternal(ctx, id, scope, req, perm, resolveInternalOptions{audit: true})
}

func (s *PeopleService) resolveInternal(ctx context.Context, id Identity, scope Scope, req ResolveRequest, perm Permission, opts resolveInternalOptions) (ResolveView, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return ResolveView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return ResolveView{}, aerr
	}
	reqID, aerr := parseUUIDField("req", req.Req)
	if aerr != nil {
		return ResolveView{}, aerr
	}
	stage := strings.TrimSpace(req.Stage)
	if stage == "" {
		return ResolveView{}, ErrInvalidField("stage", "stage is required")
	}
	role, aerr := normalizeRole(req.Role)
	if aerr != nil {
		return ResolveView{}, aerr
	}
	executors := make([]resolveCandidate, 0, len(req.Executors))
	for _, raw := range req.Executors {
		userID, aerr := parseUUIDField("executors", raw)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		executors = append(executors, resolveCandidate{userID: userID.String()})
	}
	executors = dedupeCandidates(executors)
	roleCandidates := make([]resolveCandidate, 0, len(opts.requirementCandidates))
	for _, raw := range opts.requirementCandidates {
		userID, aerr := parseUUIDField("requirement_candidates", raw)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		roleCandidates = append(roleCandidates, resolveCandidate{userID: userID.String()})
	}
	roleCandidates = dedupeCandidates(roleCandidates)

	if s.authz == nil {
		return ResolveView{}, ErrInternal()
	}

	// Requirement isolation comes first: public resolution loads the
	// authoritative requirement and verifies caller visibility and binding.read
	// before reading gate configuration, nominations or bindings. A trusted
	// internal caller (baseline confirmation) has already loaded and
	// authorized its own authoritative requirement snapshot.
	if !opts.trusted {
		reqInfo, aerr := s.loadAuthoritativeRequirement(ctx, id, reqID)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, reqInfo.Scope, requirementMeta(reqInfo)); aerr != nil {
			return ResolveView{}, aerr
		}
		if aerr := ensureRequirementScope(scope, reqInfo); aerr != nil {
			return ResolveView{}, aerr
		}
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermBindingRead, scope); aerr != nil {
			return ResolveView{}, aerr
		}
	}

	var cfg GateConfig
	if s.gateConfig != nil && !opts.ignoreGateConfig {
		loaded, aerr := s.gateConfig.ResolveGateConfig(ctx, scope, reqID.String(), stage, role)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		cfg = loaded
	}
	cfgMode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfgMode != "" && !shared.ValidBindingMode(cfgMode) {
		return ResolveView{}, ErrInternal()
	}
	if cfg.Action != "" && !isResolutionAction(cfg.Action) {
		return ResolveView{}, ErrInternal()
	}
	if perm == "" {
		if cfg.Action != "" {
			perm = cfg.Action
		} else {
			perm = PermGateVote
		}
	}

	snapshot, aerr := s.authz.PolicySnapshot(ctx, sharedScope.TenantID.String())
	if aerr != nil {
		return ResolveView{}, aerr
	}
	policyRev := snapshot.Rev

	audit := func(result, reason string, extras map[string]any) {
		if !opts.audit {
			return
		}
		base := map[string]any{
			"stage":              stage,
			"role":               role,
			"permission":         string(perm),
			"policy_rev":         policyRev,
			"policy_count":       snapshot.Count,
			"policy_versions":    snapshot.Versions,
			"policy_fingerprint": snapshot.Fingerprint,
			"exempt":             false,
			"allow_basis":        "blocked",
			"source":             "none",
			"resolver":           "",
			"mode":               "",
			"users":              []string{},
			"candidates":         0,
			"users_count":        0,
			"forbidden_count":    0,
		}
		for k, v := range extras {
			base[k] = v
		}
		s.authz.AuditResolution(ctx, id, scope, reqID.String(), result, reason, base)
	}

	// Explicitly configured check-exempt gate: pass without requiring a mapped
	// person, still recording the resolution audit event and basis. Trusted
	// baseline confirmation never treats its confirmer gate as exempt.
	if cfg.Exempt && !opts.trusted {
		mode := cfgMode
		if mode == "" {
			mode = shared.BindingModeAll
		}
		audit("success", "exempt", map[string]any{
			"exempt":      true,
			"allow_basis": "exempt",
			"source":      "exempt",
			"resolver":    "gate_config",
			"mode":        mode,
		})
		return ResolveView{
			Users:         []string{},
			Source:        "exempt",
			Mode:          mode,
			BlockedReason: nil,
			PolicyRev:     policyRev,
			Exempt:        true,
			AllowBasis:    "exempt",
		}, nil
	}

	source := "none"
	resolver := ""
	mode := cfgMode
	candidates := make([]resolveCandidate, 0)
	bindingMode := ""

	switch {
	case len(executors) > 0:
		source = "requirement"
		resolver = "executors"
		candidates = executors
	default:
		nomSet, aerr := s.store.GetNominationSet(ctx, sharedScope.TenantID, reqID, role)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		if len(nomSet.Users) > 0 {
			source = "requirement"
			resolver = "nomination"
			for _, nominationUser := range nomSet.Users {
				candidates = append(candidates, resolveCandidate{userID: nominationUser.String()})
			}
			candidates = dedupeCandidates(candidates)
		} else if len(roleCandidates) > 0 {
			source = "requirement"
			resolver = "requirement_roles"
			candidates = roleCandidates
		} else {
			chain := scopeFallbackChain(sharedScope)
			if cfg.DisallowUpwardFallback {
				chain = chain[:1]
			}
			var binding *shared.Binding
			bindingKind := shared.ScopeKind("")
			for _, candidateScope := range chain {
				found, ok, aerr := s.store.FindActiveBinding(ctx, sharedScope.TenantID, candidateScope, role)
				if aerr != nil {
					return ResolveView{}, aerr
				}
				if ok {
					copyBinding := found
					binding = &copyBinding
					bindingKind = candidateScope.Kind
					break
				}
			}
			if binding == nil {
				audit("denied", "role_unmapped", map[string]any{
					"stage": stage,
					"role":  role,
				})
				return ResolveView{}, ErrRoleUnmapped("角色未分配：no active binding for role in scope chain")
			}
			source = string(bindingKind)
			resolver = "binding"
			bindingMode = binding.Mode
			org, oerr := s.store.GetOrg(ctx, binding.OrgID)
			if oerr != nil {
				if oerr.Code != CodeNotFound {
					return ResolveView{}, oerr
				}
			} else if org.TenantID == sharedScope.TenantID && org.State == shared.RecordStateActive {
				members, merr := s.store.ListMembers(ctx, MemberFilter{
					TenantID: sharedScope.TenantID,
					OrgID:    org.ID,
					Role:     role,
				})
				if merr != nil {
					return ResolveView{}, merr
				}
				for _, member := range sortOrgMembers(members) {
					candidates = append(candidates, resolveCandidate{userID: member.UserID.String(), primary: member.IsPrimary})
				}
				candidates = dedupeCandidates(candidates)
			}
			if len(candidates) == 0 {
				audit("denied", "no_members", map[string]any{
					"stage":    stage,
					"role":     role,
					"source":   source,
					"resolver": resolver,
					"mode":     bindingMode,
				})
				return ResolveView{}, ErrRoleUnmapped("角色未分配：bound organization has no members for role")
			}
		}
	}

	if mode == "" {
		if bindingMode != "" {
			mode = bindingMode
		} else {
			mode = shared.BindingModeAll
		}
	}

	selected := candidates
	if mode == shared.BindingModePrimary {
		if resolver == "binding" {
			primaries := make([]resolveCandidate, 0, 1)
			for _, candidate := range candidates {
				if candidate.primary {
					primaries = append(primaries, candidate)
				}
			}
			if len(primaries) != 1 {
				audit("denied", "primary_not_unique", map[string]any{
					"stage":      stage,
					"role":       role,
					"source":     source,
					"resolver":   resolver,
					"mode":       mode,
					"candidates": len(candidates),
				})
				return ResolveView{}, ErrRoleUnmapped("角色未分配：主负责人未唯一指定")
			}
			selected = primaries
		} else if len(candidates) != 1 {
			audit("denied", "primary_not_unique", map[string]any{
				"stage":      stage,
				"role":       role,
				"source":     source,
				"resolver":   resolver,
				"mode":       mode,
				"candidates": len(candidates),
			})
			return ResolveView{}, ErrRoleUnmapped("角色未分配：主负责人未唯一指定")
		}
	}

	users := make([]string, 0, len(selected))
	forbidden := 0
	for _, candidate := range selected {
		allowed, aerr := s.authz.CandidateAllowed(ctx, sharedScope.TenantID.String(), candidate.userID, perm, scope)
		if aerr != nil {
			return ResolveView{}, aerr
		}
		if !allowed {
			forbidden++
			continue
		}
		users = append(users, candidate.userID)
	}
	if forbidden > 0 {
		audit("denied", "candidate_forbidden", map[string]any{
			"stage":           stage,
			"role":            role,
			"source":          source,
			"resolver":        resolver,
			"mode":            mode,
			"candidates":      len(candidates),
			"forbidden_count": forbidden,
			"users":           []string{},
		})
		return ResolveView{}, ErrRoleForbidden("候选人员无权限")
	}

	resolvedAudit := map[string]any{
		"allow_basis": "resolved",
		"source":      source,
		"resolver":    resolver,
		"mode":        mode,
		"users":       users,
		"candidates":  len(candidates),
		"users_count": len(users),
	}
	if resolver == "executors" {
		resolvedAudit["preview"] = true
	}
	audit("success", "resolved", resolvedAudit)
	return ResolveView{
		Users:         users,
		Source:        source,
		Mode:          mode,
		BlockedReason: nil,
		PolicyRev:     policyRev,
		Exempt:        false,
		AllowBasis:    "resolved",
	}, nil
}

// ResolveBaselineConfirmers resolves the eligible human confirmer candidates
// for one enabled baseline_review gate role using the same T-04a resolution
// pipeline: stored requirement nominations, then requirement-level role
// assignees, then active scope bindings along project -> workspace -> tenant.
// Every candidate is checked against the trusted baseline.confirm permission
// with the regular RBAC kernel. audit controls whether a resolution audit row
// is written; read-only allowed_actions checks pass false.
func (s *PeopleService) ResolveBaselineConfirmers(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, role string, audit bool) (ResolveView, *Error) {
	role = strings.TrimSpace(role)
	roleUsers := make([]string, 0)
	for _, assignment := range req.Roles {
		if strings.EqualFold(strings.TrimSpace(assignment.Role), role) {
			roleUsers = append(roleUsers, assignment.Users...)
			break
		}
	}
	return s.resolveInternal(ctx, actor, scope, ResolveRequest{
		Req: req.ID, Stage: baselineReviewStage, Role: role,
	}, PermBaselineConfirm, resolveInternalOptions{
		trusted:               true,
		requirementCandidates: roleUsers,
		audit:                 audit,
	})
}

// ResolveAcceptanceAssignees resolves the eligible human assignees for one
// acceptance stage role using the same T-04a resolution pipeline: requirement
// role assignees / nominations, then active scope bindings along
// project -> workspace -> tenant. Every candidate is checked against the
// trusted human-only operation permission (acceptance.decide or
// acceptance.user_confirm). It is a trusted internal adapter for the
// acceptance slice (the caller has already authorized acceptance.create on the
// requirement scope), so it does not require the submitter to hold
// binding.read.
func (s *PeopleService) ResolveAcceptanceAssignees(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, stage, role string, perm Permission) (ResolveView, *Error) {
	if perm != PermAcceptanceDecide && perm != PermAcceptanceUserConfirm {
		return ResolveView{}, ErrInternal()
	}
	role = strings.TrimSpace(role)
	roleUsers := make([]string, 0)
	for _, assignment := range req.Roles {
		if strings.EqualFold(strings.TrimSpace(assignment.Role), role) {
			roleUsers = append(roleUsers, assignment.Users...)
			break
		}
	}
	return s.resolveInternal(ctx, actor, scope, ResolveRequest{
		Req: req.ID, Stage: stage, Role: role,
	}, perm, resolveInternalOptions{
		trusted:               true,
		requirementCandidates: roleUsers,
		audit:                 true,
		ignoreGateConfig:      true,
	})
}

// ResolveGateCheckers resolves the eligible human checkers for one stage gate
// role using the same T-04a resolution pipeline as public resolve: requirement
// role assignees / nominations, then active scope bindings along
// project -> workspace -> tenant, with every candidate checked against the
// human-only gate.vote permission. It is a trusted internal adapter for the
// stage gate slice (the caller has already authorized gate.create/read on the
// requirement scope), so it does not require the submitter to hold
// binding.read.
func (s *PeopleService) ResolveGateCheckers(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, stage, role string) (ResolveView, *Error) {
	role = strings.TrimSpace(role)
	roleUsers := make([]string, 0)
	for _, assignment := range req.Roles {
		if strings.EqualFold(strings.TrimSpace(assignment.Role), role) {
			roleUsers = append(roleUsers, assignment.Users...)
			break
		}
	}
	return s.resolveInternal(ctx, actor, scope, ResolveRequest{
		Req: req.ID, Stage: stage, Role: role,
	}, PermGateVote, resolveInternalOptions{
		trusted:               true,
		requirementCandidates: roleUsers,
		audit:                 true,
		ignoreGateConfig:      true,
	})
}
