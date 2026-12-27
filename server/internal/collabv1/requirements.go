package collabv1

import (
	"context"

	"github.com/google/uuid"
)

// RequirementInfo is the authoritative requirement snapshot supplied by the
// requirement-domain reader. People organization code never trusts a request
// body for requirement scope, state, revision, or editability.
type RequirementInfo struct {
	ID       uuid.UUID
	Scope    Scope
	State    string
	Rev      int64
	Editable bool
}

// RequirementReader is the authoritative requirement read port used by the
// people slice for resolution isolation and requirement-level nominations.
// Implementations must look up requirements globally by ID and return
// 404 NOT_FOUND when the requirement does not exist. A nil reader fails closed.
type RequirementReader interface {
	LoadRequirement(ctx context.Context, id uuid.UUID) (RequirementInfo, *Error)
}

func sameContractScope(a, b Scope) bool {
	return a.Kind == b.Kind &&
		a.TenantID == b.TenantID &&
		a.WorkspaceID == b.WorkspaceID &&
		a.ProjectID == b.ProjectID
}

func requirementMeta(req RequirementInfo) *ResourceMeta {
	return &ResourceMeta{
		ID:             req.ID.String(),
		Kind:           "requirement",
		Subtype:        "requirement",
		Scope:          req.Scope,
		State:          req.State,
		Rev:            req.Rev,
		AllowedActions: peopleNoActions,
	}
}

// loadAuthoritativeRequirement reads the requirement from the trusted reader
// and verifies existence, shape, cross-tenant hiding and caller tenant
// consistency. Scope containment is checked separately after the caller's
// requirement.read authorization so unauthorized callers cannot probe scope
// details.
func (s *PeopleService) loadAuthoritativeRequirement(ctx context.Context, id Identity, reqID uuid.UUID) (RequirementInfo, *Error) {
	if s.requirements == nil {
		return RequirementInfo{}, ErrInternal()
	}
	info, aerr := s.requirements.LoadRequirement(ctx, reqID)
	if aerr != nil {
		return RequirementInfo{}, aerr
	}
	if info.ID != uuid.Nil && info.ID != reqID {
		return RequirementInfo{}, ErrInternal()
	}
	if info.ID == uuid.Nil {
		info.ID = reqID
	}
	if aerr := info.Scope.Validate(); aerr != nil {
		return RequirementInfo{}, ErrInternal()
	}
	if _, err := uuid.Parse(info.Scope.TenantID); err != nil {
		return RequirementInfo{}, ErrInternal()
	}
	if id.TenantID != "" && info.Scope.TenantID != id.TenantID {
		// Requirements are looked up globally; another tenant's requirement is
		// hidden identically to a missing one.
		return RequirementInfo{}, ErrNotFound()
	}
	return info, nil
}

// ensureRequirementScope verifies the request scope against the authoritative
// requirement scope. exact requires identical scope (nomination routes);
// otherwise the request scope must cover the requirement scope (resolve).
func ensureRequirementScope(scope Scope, info RequirementInfo, exact bool) *Error {
	if info.Scope.TenantID != scope.TenantID {
		return ErrNotFound()
	}
	if exact {
		if !sameContractScope(scope, info.Scope) {
			return ErrScopeMismatch("target scope does not match the requirement scope")
		}
		return nil
	}
	if !ScopeCovers(scope, info.Scope) {
		return ErrScopeMismatch("requested scope does not cover the requirement scope")
	}
	return nil
}
