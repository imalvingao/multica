package collabv1

import (
	"context"
	"strings"

	"github.com/google/uuid"
)

// authorizeNominationAccess loads the authoritative requirement in the exact
// target scope, verifies the caller can read it, and optionally checks an
// additional requirement-scoped permission. The returned requirement metadata
// is the trusted snapshot used for the operation.
func (s *PeopleService) authorizeNominationAccess(ctx context.Context, id Identity, scope Scope, reqID uuid.UUID, perm Permission) (RequirementInfo, Scope, *Error) {
	if s.authz == nil {
		return RequirementInfo{}, Scope{}, ErrInternal()
	}
	info, aerr := s.loadAuthoritativeRequirement(ctx, id, reqID)
	if aerr != nil {
		return RequirementInfo{}, Scope{}, aerr
	}
	if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, info.Scope, requirementMeta(info)); aerr != nil {
		return RequirementInfo{}, Scope{}, aerr
	}
	if aerr := ensureRequirementScope(scope, info, true); aerr != nil {
		return RequirementInfo{}, Scope{}, aerr
	}
	if perm != "" && perm != PermRequirementRead {
		if _, aerr := s.authz.AuthorizeObject(ctx, id, perm, info.Scope, requirementMeta(info)); aerr != nil {
			return RequirementInfo{}, Scope{}, aerr
		}
	}
	return info, info.Scope, nil
}

func nominationUsersView(users []uuid.UUID) []string {
	out := make([]string, 0, len(users))
	for _, userID := range users {
		out = append(out, userID.String())
	}
	return out
}

// GetNominations returns the active ordered nomination set for one requirement
// role. It requires requirement.read on the authoritative requirement scope.
func (s *PeopleService) GetNominations(ctx context.Context, id Identity, scope Scope, reqID uuid.UUID, roleRaw string) (NominationSetView, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return NominationSetView{}, aerr
	}
	role, aerr := normalizeRole(roleRaw)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	info, reqScope, aerr := s.authorizeNominationAccess(ctx, id, scope, reqID, PermRequirementRead)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	sharedScope, aerr = sharedScopeFromContract(reqScope)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	set, aerr := s.store.GetNominationSet(ctx, sharedScope.TenantID, info.ID, role)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	return NominationSetView{Role: role, Users: nominationUsersView(set.Users), Rev: set.Rev}, nil
}

// PutNominations replaces the ordered nomination set for one requirement role
// under expectedRev (from If-Match). An empty list revokes the nominations.
// The requirement's real scope, editability and active tenant users are
// re-validated inside the store transaction before any row changes, and a
// successful replacement is audited.
func (s *PeopleService) PutNominations(ctx context.Context, id Identity, scope Scope, reqID uuid.UUID, roleRaw string, req NominationPutRequest, expectedRev int64) (NominationSetView, *Error) {
	sharedCallerScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedCallerScope.TenantID); aerr != nil {
		return NominationSetView{}, aerr
	}
	role, aerr := normalizeRole(roleRaw)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	if req.Users == nil {
		return NominationSetView{}, ErrInvalidField("users", "users is required")
	}
	users := make([]uuid.UUID, 0, len(*req.Users))
	seen := make(map[uuid.UUID]struct{}, len(*req.Users))
	for _, raw := range *req.Users {
		userID, aerr := parseUUIDField("users", strings.TrimSpace(raw))
		if aerr != nil {
			return NominationSetView{}, aerr
		}
		if _, ok := seen[userID]; ok {
			continue
		}
		seen[userID] = struct{}{}
		users = append(users, userID)
	}
	actor, aerr := s.actorUUID(id)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	info, reqScope, aerr := s.authorizeNominationAccess(ctx, id, scope, reqID, PermRequirementUpdate)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	sharedScope, aerr := sharedScopeFromContract(reqScope)
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	validateInsideTx := func() *Error {
		// Re-read the authoritative requirement and re-check scope, edit
		// restrictions, permissions and active tenant membership while the
		// nomination set lock is held.
		current, currentScope, aerr := s.authorizeNominationAccess(ctx, id, reqScope, reqID, PermRequirementUpdate)
		if aerr != nil {
			return aerr
		}
		if !current.Editable {
			return ErrInvalidField("state", "requirement is not editable")
		}
		currentShared, aerr := sharedScopeFromContract(currentScope)
		if aerr != nil {
			return aerr
		}
		if currentShared.TenantID != sharedScope.TenantID {
			return ErrScopeMismatch("requirement scope changed")
		}
		if s.authz == nil {
			return ErrInternal()
		}
		for _, userID := range users {
			ok, aerr := s.authz.ActiveTenantMember(ctx, currentShared.TenantID.String(), userID.String())
			if aerr != nil {
				return aerr
			}
			if !ok {
				return ErrInvalidField("users", "users must be active members of the tenant")
			}
		}
		return nil
	}
	set, aerr := s.store.ReplaceNominations(ctx, NominationSetWrite{
		TenantID:    sharedScope.TenantID,
		Scope:       sharedScope,
		ReqID:       info.ID,
		Role:        role,
		Users:       users,
		ExpectedRev: expectedRev,
		Actor:       actor,
		Now:         s.nowTime(),
		Validate:    validateInsideTx,
	})
	if aerr != nil {
		return NominationSetView{}, aerr
	}
	if s.authz != nil {
		s.authz.AuditNominationUpdate(ctx, id, reqScope, info.ID.String(), role, set.Rev, len(set.Users), len(set.Users) == 0, map[string]any{
			"requirement_rev": info.Rev,
		})
	}
	return NominationSetView{Role: role, Users: nominationUsersView(set.Users), Rev: set.Rev}, nil
}
