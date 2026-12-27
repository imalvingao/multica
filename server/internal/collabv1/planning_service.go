package collabv1

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// PlanningListQuery carries list filters for iteration and release masters.
type PlanningListQuery struct {
	State           string
	IncludeArchived bool
}

// PlanningService implements iteration and release master data rules.
// Authorization is enforced by the HTTP guard; the service performs tenant,
// scope, reference, state-machine and audit checks required by the domain.
type PlanningService struct {
	authz        *Authorizer
	store        PlanningStore
	requirements RequirementReader
	now          func() time.Time
}

// NewPlanningService builds a PlanningService. A nil store defaults to an
// empty in-memory store; a nil requirement reader fails closed when
// requirement references must be verified.
func NewPlanningService(authz *Authorizer, store PlanningStore, requirements RequirementReader, now func() time.Time) *PlanningService {
	if store == nil {
		store = NewMemoryPlanningStore()
	}
	if now == nil {
		now = time.Now
	}
	return &PlanningService{authz: authz, store: store, requirements: requirements, now: now}
}

func (s *PlanningService) nowTime() time.Time { return s.now().UTC() }

func (s *PlanningService) checkCallerTenant(id Identity, tenant uuid.UUID) *Error {
	if id.TenantID != "" && id.TenantID != tenant.String() {
		return ErrDenied("tenant mismatch")
	}
	return nil
}

func (s *PlanningService) requirementInfo(ctx context.Context, reqID uuid.UUID) (RequirementInfo, *Error) {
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
	info.ID = reqID
	if info.Scope.Validate() != nil {
		return RequirementInfo{}, ErrInternal()
	}
	return info, nil
}

func requirementContractScope(info RequirementInfo) Scope {
	return info.Scope
}

// validateRequirementRefs rechecks every requirement reference for tenant,
// scope containment, shared authorization and readability. It is called from
// the store's transactional validation callback so any failure rolls back the
// whole mutation.
func (s *PlanningService) validateRequirementRefs(ctx context.Context, id Identity, scope Scope, ids []uuid.UUID) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, reqID)
		if aerr != nil {
			return aerr
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID {
			return ErrNotFound()
		}
		if aerr := ValidateAssociationScopes(scope, reqScope); aerr != nil {
			return aerr
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, reqScope, requirementMeta(info)); aerr != nil {
				return aerr
			}
		}
	}
	return nil
}

// validateRequirementCoverage checks scope containment for already stored
// references during a scope change. Readability is not required for refs the
// caller is not replacing.
func (s *PlanningService) validateRequirementCoverage(ctx context.Context, scope Scope, ids []uuid.UUID) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, reqID)
		if aerr != nil {
			return aerr
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID {
			return ErrNotFound()
		}
		if aerr := ValidateAssociationScopes(scope, reqScope); aerr != nil {
			return aerr
		}
	}
	return nil
}

// ensureExistingRequirementsReadable blocks replacement of requirement_ids
// when the current stored set is not fully readable, preventing accidental
// deletion of associations the caller cannot see.
func (s *PlanningService) ensureExistingRequirementsReadable(ctx context.Context, id Identity, scope Scope, ids []uuid.UUID) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, reqID)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return aerr
			}
			return ErrDenied("existing requirement references are not fully readable")
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID || ValidateAssociationScopes(scope, reqScope) != nil {
			return ErrDenied("existing requirement references are not fully readable")
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, reqScope, requirementMeta(info)); aerr != nil {
				if aerr.Code == CodeInternal {
					return aerr
				}
				return ErrDenied("existing requirement references are not fully readable")
			}
		}
	}
	return nil
}

// filterReadableRequirementIDs drops references the caller cannot read or
// that no longer belong to a valid, covered requirement scope.
func (s *PlanningService) filterReadableRequirementIDs(ctx context.Context, id Identity, scope Scope, ids []uuid.UUID) ([]uuid.UUID, *Error) {
	if len(ids) == 0 {
		return []uuid.UUID{}, nil
	}
	if s.requirements == nil {
		return nil, ErrInternal()
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, reqID)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return nil, aerr
			}
			continue
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID {
			continue
		}
		if ValidateAssociationScopes(scope, reqScope) != nil {
			continue
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, reqScope, requirementMeta(info)); aerr != nil {
				if aerr.Code == CodeInternal {
					return nil, aerr
				}
				continue
			}
		}
		out = append(out, reqID)
	}
	return out, nil
}

func (s *PlanningService) requirementRelatedScopesLenient(ctx context.Context, ids []uuid.UUID) ([]Scope, *Error) {
	if len(ids) == 0 {
		return nil, nil
	}
	if s.requirements == nil {
		return nil, ErrInternal()
	}
	out := make([]Scope, 0, len(ids))
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, reqID)
		if aerr != nil {
			if aerr.Code == CodeNotFound || aerr.Code == CodeDenied {
				continue
			}
			return nil, aerr
		}
		out = append(out, requirementContractScope(info))
	}
	return out, nil
}

func iterationSharedScope(iter Iteration) (shared.Scope, *Error) {
	return shared.Scope{
		Kind:        shared.ScopeKind(iter.ScopeKind),
		TenantID:    iter.TenantID,
		WorkspaceID: iter.WorkspaceID,
		ProjectID:   iter.ProjectID,
		ScopeKey:    iter.ScopeKey,
	}, nil
}

func releaseSharedScope(rel Release) (shared.Scope, *Error) {
	return shared.Scope{
		Kind:        shared.ScopeKind(rel.ScopeKind),
		TenantID:    rel.TenantID,
		WorkspaceID: rel.WorkspaceID,
		ProjectID:   rel.ProjectID,
		ScopeKey:    rel.ScopeKey,
	}, nil
}

func iterationMetaFor(iter Iteration) (*ResourceMeta, *Error) {
	sharedScope, aerr := iterationSharedScope(iter)
	if aerr != nil {
		return nil, aerr
	}
	return &ResourceMeta{
		ID:             iter.ID.String(),
		Kind:           "iteration",
		Subtype:        "iteration",
		Scope:          contractScopeFromShared(sharedScope),
		State:          iter.State,
		Rev:            iter.Rev,
		Synced:         iter.SyncedAt != nil,
		AllowedActions: iterationAllowedActions(iter.ArchivedAt != nil),
	}, nil
}

func releaseMetaFor(rel Release) (*ResourceMeta, *Error) {
	sharedScope, aerr := releaseSharedScope(rel)
	if aerr != nil {
		return nil, aerr
	}
	return &ResourceMeta{
		ID:             rel.ID.String(),
		Kind:           "release",
		Subtype:        "release",
		Scope:          contractScopeFromShared(sharedScope),
		State:          rel.State,
		Rev:            rel.Rev,
		Synced:         rel.SyncedAt != nil,
		AllowedActions: releaseAllowedActions(rel.ArchivedAt != nil),
	}, nil
}

// ---- iterations ----

func normalizeIterationStateFilter(raw string) (string, *Error) {
	state := strings.ToLower(strings.TrimSpace(raw))
	if state == "" || state == "all" {
		return state, nil
	}
	if !validIterationStatus(state) {
		return "", ErrInvalidField("state", "state must be plan, in_progress, completed, cancelled or all")
	}
	return state, nil
}

func normalizeReleaseStateFilter(raw string) (string, *Error) {
	state := strings.ToLower(strings.TrimSpace(raw))
	if state == "" || state == "all" {
		return state, nil
	}
	if !validReleaseStatus(state) {
		return "", ErrInvalidField("state", "state must be a valid release state or all")
	}
	return state, nil
}

func parseIncludeArchived(raw string) (bool, *Error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "false", "0":
		return false, nil
	case "true", "1":
		return true, nil
	}
	return false, ErrInvalidField("include_archived", "include_archived must be true or false")
}

func ParsePlanningListQuery(kind string, values url.Values) (PlanningListQuery, *Error) {
	includeArchived, aerr := parseIncludeArchived(values.Get("include_archived"))
	if aerr != nil {
		return PlanningListQuery{}, aerr
	}
	var state string
	if kind == "iteration" {
		state, aerr = normalizeIterationStateFilter(values.Get("state"))
	} else {
		state, aerr = normalizeReleaseStateFilter(values.Get("state"))
	}
	if aerr != nil {
		return PlanningListQuery{}, aerr
	}
	return PlanningListQuery{State: state, IncludeArchived: includeArchived}, nil
}

func parseRawUUIDList(raw json.RawMessage, field string) ([]uuid.UUID, bool, *Error) {
	values, aerr := optionalRawStringSlice(raw, field)
	if aerr != nil {
		return nil, false, aerr
	}
	if values == nil {
		return nil, false, nil
	}
	out := make([]uuid.UUID, 0, len(*values))
	seen := make(map[uuid.UUID]struct{}, len(*values))
	for _, rawID := range *values {
		parsed, err := uuid.Parse(strings.TrimSpace(rawID))
		if err != nil {
			return nil, false, ErrInvalidField(field, field+" must contain UUID values")
		}
		if _, dup := seen[parsed]; dup {
			return nil, false, ErrInvalidField(field, field+" must not contain duplicates")
		}
		seen[parsed] = struct{}{}
		out = append(out, parsed)
	}
	return out, true, nil
}

func (s *PlanningService) viewIteration(ctx context.Context, id Identity, iter Iteration) (IterationView, *Error) {
	sharedScope, aerr := iterationSharedScope(iter)
	if aerr != nil {
		return IterationView{}, aerr
	}
	scope := contractScopeFromShared(sharedScope)
	filtered, aerr := s.filterReadableRequirementIDs(ctx, id, scope, iter.RequirementIDs)
	if aerr != nil {
		return IterationView{}, aerr
	}
	copyIter := iter
	copyIter.RequirementIDs = filtered
	return iterationView(copyIter), nil
}

func (s *PlanningService) loadIterationForCaller(ctx context.Context, id Identity, scope Scope, iterID uuid.UUID) (Iteration, *Error) {
	iter, aerr := s.store.GetIteration(ctx, iterID)
	if aerr != nil {
		return Iteration{}, aerr
	}
	if iter.TenantID.String() != scope.TenantID {
		return Iteration{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, iter.TenantID); aerr != nil {
		return Iteration{}, aerr
	}
	return iter, nil
}

// CreateIteration creates an iteration master with default end_at of three
// weeks and validated requirement associations.
func (s *PlanningService) CreateIteration(ctx context.Context, id Identity, scope Scope, req IterationCreateRequest) (IterationView, *Error) {
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return IterationView{}, aerr
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return IterationView{}, aerr
	}
	nameRaw, aerr := requiredRawString(req.Name, "name")
	if aerr != nil {
		return IterationView{}, aerr
	}
	name, aerr := normalizeIterationName(nameRaw)
	if aerr != nil {
		return IterationView{}, aerr
	}
	goal := ""
	if rawPresent(req.Goal) {
		goalRaw, aerr := optionalRawString(req.Goal, "goal")
		if aerr != nil {
			return IterationView{}, aerr
		}
		if goalRaw != nil {
			goal, aerr = normalizeIterationGoal(*goalRaw)
			if aerr != nil {
				return IterationView{}, aerr
			}
		}
	}
	reqIDs, _, aerr := parseRawUUIDList(req.RequirementIDs, "requirement_ids")
	if aerr != nil {
		return IterationView{}, aerr
	}
	if reqIDs == nil {
		reqIDs = []uuid.UUID{}
	}
	startAt, aerr := requiredRawTime(req.StartAt, "start_at")
	if aerr != nil {
		return IterationView{}, aerr
	}
	endAt := startAt.Add(DefaultIterationWeeks * 7 * 24 * time.Hour)
	if rawPresent(req.EndAt) {
		endPtr, aerr := optionalRawTime(req.EndAt, "end_at")
		if aerr != nil {
			return IterationView{}, aerr
		}
		if endPtr != nil {
			endAt = *endPtr
		}
	}
	if !endAt.After(startAt) {
		return IterationView{}, ErrInvalidField("end_at", "end_at must be later than start_at")
	}
	meta, err := shared.NewRecordMeta(sharedScope.TenantID, sharedScope, actor, s.nowTime())
	if err != nil {
		return IterationView{}, ErrInternal()
	}
	iter := Iteration{
		RecordMeta:     meta,
		Name:           name,
		Goal:           goal,
		StartAt:        startAt,
		EndAt:          endAt,
		RequirementIDs: reqIDs,
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionCreated,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	created, aerr := s.store.CreateIteration(ctx, iter, eventSpec, func() *Error {
		return s.validateRequirementRefs(ctx, id, scope, reqIDs)
	})
	if aerr != nil {
		return IterationView{}, aerr
	}
	s.auditIteration(ctx, id, PermIterationCreate, created, "created", nil)
	view, aerr := s.viewIteration(ctx, id, created)
	if aerr != nil {
		return IterationView{}, aerr
	}
	return view, nil
}

// ListIterations lists iterations in the exact requested scope.
func (s *PlanningService) ListIterations(ctx context.Context, id Identity, scope Scope, query PlanningListQuery, page Page) ([]IterationView, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeIterationStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListIterations(ctx, IterationFilter{
		TenantID:        sharedScope.TenantID,
		Scope:           sharedScope,
		State:           state,
		IncludeArchived: query.IncludeArchived,
		AfterID:         page.AfterID,
		Limit:           limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]IterationView, 0, len(rows))
	for _, row := range rows {
		view, aerr := s.viewIteration(ctx, id, row)
		if aerr != nil {
			return nil, "", aerr
		}
		views = append(views, view)
	}
	return views, next, nil
}

// GetIteration returns one iteration with requirement refs filtered by
// caller readability.
func (s *PlanningService) GetIteration(ctx context.Context, id Identity, scope Scope, iterID uuid.UUID) (IterationView, *Error) {
	iter, aerr := s.loadIterationForCaller(ctx, id, scope, iterID)
	if aerr != nil {
		return IterationView{}, aerr
	}
	return s.viewIteration(ctx, id, iter)
}

func iterationAuditExtras(action string, extra map[string]any) map[string]any {
	out := map[string]any{"action": action}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (s *PlanningService) auditIteration(ctx context.Context, id Identity, perm Permission, iter Iteration, action string, extra map[string]any) {
	if s.authz == nil {
		return
	}
	meta, aerr := iterationMetaFor(iter)
	if aerr != nil {
		return
	}
	s.authz.AuditSuccess(ctx, id, perm, meta, iterationAuditExtras(action, extra))
}

func relatedScopesForIteration(ctx context.Context, s *PlanningService, iter Iteration) ([]Scope, *Error) {
	scopes, aerr := s.requirementRelatedScopesLenient(ctx, iter.RequirementIDs)
	if aerr != nil {
		return nil, aerr
	}
	return scopes, nil
}

// PatchIteration updates editable iteration fields and supports pre-sync
// scope changes with associated-edge validation and the sync lock.
func (s *PlanningService) PatchIteration(ctx context.Context, id Identity, scope Scope, iterID uuid.UUID, req IterationPatchRequest, expectedRev int64) (IterationView, *Error) {
	existing, aerr := s.loadIterationForCaller(ctx, id, scope, iterID)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if existing.Rev != expectedRev {
		return IterationView{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return IterationView{}, ErrInvalidField("state", "iteration is archived")
	}
	present := rawPresent(req.Scope) || rawPresent(req.Name) || rawPresent(req.Goal) || rawPresent(req.RequirementIDs) || rawPresent(req.StartAt) || rawPresent(req.EndAt)
	if !present {
		return IterationView{}, ErrInvalidField("", "at least one editable field is required")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return IterationView{}, aerr
	}
	oldIterScope, aerr := iterationSharedScope(existing)
	if aerr != nil {
		return IterationView{}, ErrInternal()
	}
	oldContractScope := contractScopeFromShared(oldIterScope)
	effectiveIterScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return IterationView{}, aerr
	}
	scopeChanged := false
	if rawPresent(req.Scope) {
		if existing.SyncedAt != nil {
			return IterationView{}, ErrInvalidField("scope", "scope change is locked after sync")
		}
		newScope, aerr := optionalRawScope(req.Scope, "scope")
		if aerr != nil {
			return IterationView{}, aerr
		}
		sharedNew, aerr := sharedScopeFromContract(*newScope)
		if aerr != nil {
			return IterationView{}, aerr
		}
		if sharedNew.TenantID != existing.TenantID {
			return IterationView{}, ErrNotFound()
		}
		if id.TenantID != "" && sharedNew.TenantID.String() != id.TenantID {
			return IterationView{}, ErrNotFound()
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationUpdate, oldContractScope); aerr != nil {
				return IterationView{}, aerr
			}
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationScopeChange, oldContractScope); aerr != nil {
				return IterationView{}, aerr
			}
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationScopeChange, *newScope); aerr != nil {
				return IterationView{}, aerr
			}
		}
		related, aerr := relatedScopesForIteration(ctx, s, existing)
		if aerr != nil {
			return IterationView{}, aerr
		}
		for _, rel := range related {
			if aerr := ValidateAssociationScopes(*newScope, rel); aerr != nil {
				return IterationView{}, aerr
			}
		}
		effectiveIterScope = sharedNew
		scopeChanged = !sameContractScope(oldContractScope, *newScope)
	}
	name := existing.Name
	if rawPresent(req.Name) {
		rawValue, aerr := optionalRawString(req.Name, "name")
		if aerr != nil {
			return IterationView{}, aerr
		}
		name, aerr = normalizeIterationName(*rawValue)
		if aerr != nil {
			return IterationView{}, aerr
		}
	}
	goal := existing.Goal
	if rawPresent(req.Goal) {
		rawValue, aerr := optionalRawString(req.Goal, "goal")
		if aerr != nil {
			return IterationView{}, aerr
		}
		goal, aerr = normalizeIterationGoal(*rawValue)
		if aerr != nil {
			return IterationView{}, aerr
		}
	}
	startAt := existing.StartAt
	if rawPresent(req.StartAt) {
		rawValue, aerr := optionalRawTime(req.StartAt, "start_at")
		if aerr != nil {
			return IterationView{}, aerr
		}
		startAt = *rawValue
	}
	endAt := existing.EndAt
	if rawPresent(req.EndAt) {
		rawValue, aerr := optionalRawTime(req.EndAt, "end_at")
		if aerr != nil {
			return IterationView{}, aerr
		}
		endAt = *rawValue
	}
	if !endAt.After(startAt) {
		return IterationView{}, ErrInvalidField("end_at", "end_at must be later than start_at")
	}
	replaceRequirements := false
	var newReqIDs []uuid.UUID
	if rawPresent(req.RequirementIDs) {
		replaceRequirements = true
		parsed, _, aerr := parseRawUUIDList(req.RequirementIDs, "requirement_ids")
		if aerr != nil {
			return IterationView{}, aerr
		}
		newReqIDs = parsed
		if aerr := s.ensureExistingRequirementsReadable(ctx, id, oldContractScope, existing.RequirementIDs); aerr != nil {
			return IterationView{}, aerr
		}
	}
	if scopeChanged && !replaceRequirements {
		if aerr := s.validateRequirementCoverage(ctx, effectiveIterScopeContract(effectiveIterScope), existing.RequirementIDs); aerr != nil {
			return IterationView{}, aerr
		}
	}
	updated := existing
	updated.Name = name
	updated.Goal = goal
	updated.StartAt = startAt
	updated.EndAt = endAt
	updated.ScopeKind = effectiveIterScope.Kind
	updated.WorkspaceID = cloneUUIDPtrValue(effectiveIterScope.WorkspaceID)
	updated.ProjectID = cloneUUIDPtrValue(effectiveIterScope.ProjectID)
	updated.ScopeKey = effectiveIterScope.ScopeKey
	if replaceRequirements {
		updated.RequirementIDs = append([]uuid.UUID(nil), newReqIDs...)
	}
	updated.UpdatedBy = actor
	updated.UpdatedAt = s.nowTime()
	action := PlanningActionUpdated
	if scopeChanged {
		action = PlanningActionScopeChanged
	}
	eventSpec := PlanningEventSpec{
		Action:  action,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	newScopeContract := contractScopeFromShared(effectiveIterScope)
	saved, aerr := s.store.UpdateIteration(ctx, updated, eventSpec, expectedRev, replaceRequirements, func() *Error {
		if replaceRequirements {
			return s.validateRequirementRefs(ctx, id, newScopeContract, newReqIDs)
		}
		if scopeChanged {
			return s.validateRequirementCoverage(ctx, newScopeContract, existing.RequirementIDs)
		}
		return nil
	})
	if aerr != nil {
		return IterationView{}, aerr
	}
	if !rawPresent(req.Scope) {
		// Scope changes are audited by the public guard in authorized and
		// applied phases, including the old and new scope keys.
		s.auditIteration(ctx, id, PermIterationUpdate, saved, action, nil)
	}
	view, aerr := s.viewIteration(ctx, id, saved)
	if aerr != nil {
		return IterationView{}, aerr
	}
	return view, nil
}

// effectiveIterScopeContract converts the effective shared scope to the
// contract scope used by association validation.
func effectiveIterScopeContract(scope shared.Scope) Scope {
	return contractScopeFromShared(scope)
}

func normalizeTransitionReason(raw json.RawMessage, required bool) (string, *Error) {
	value, aerr := optionalRawString(raw, "reason")
	if aerr != nil {
		return "", aerr
	}
	reason := ""
	if value != nil {
		reason = strings.TrimSpace(*value)
	}
	if utf8.RuneCountInString(reason) > planningTransitionReasonMax {
		return "", ErrInvalidField("reason", "reason must be at most 1000 characters")
	}
	if required && reason == "" {
		return "", ErrInvalidField("reason", "reason is required when reopening an iteration")
	}
	return reason, nil
}

// TransitionIteration moves an iteration along its state machine and requires
// a reason when leaving a terminal state (reopen).
func (s *PlanningService) TransitionIteration(ctx context.Context, id Identity, scope Scope, iterID uuid.UUID, req IterationTransitionRequest, expectedRev int64) (IterationView, *Error) {
	existing, aerr := s.loadIterationForCaller(ctx, id, scope, iterID)
	if aerr != nil {
		return IterationView{}, aerr
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return IterationView{}, aerr
	}
	to := strings.TrimSpace(req.To)
	if to == "" {
		return IterationView{}, ErrInvalidField("to", "to is required")
	}
	if !validIterationStatus(to) {
		return IterationView{}, ErrInvalidField("to", "to must be plan, in_progress, completed or cancelled")
	}
	if existing.State == to || !validIterationTransition(existing.State, to) {
		return IterationView{}, ErrInvalidEdge("invalid iteration state transition from " + existing.State + " to " + to)
	}
	reopen := isTerminalIterationState(existing.State)
	reason, aerr := normalizeTransitionReason(req.Reason, reopen)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if existing.Rev != expectedRev {
		return IterationView{}, ErrRevConflict("")
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionStateChanged,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	saved, aerr := s.store.TransitionIteration(ctx, existing.TenantID, existing.ID, actor, s.nowTime(), eventSpec, expectedRev, to)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if !reopen {
		s.auditIteration(ctx, id, PermIterationUpdate, saved, PlanningActionStateChanged, map[string]any{
			"from_state": existing.State,
			"to_state":   to,
			"reason":     reason,
		})
	}
	view, aerr := s.viewIteration(ctx, id, saved)
	if aerr != nil {
		return IterationView{}, aerr
	}
	return view, nil
}

// ArchiveIteration soft-deletes an iteration. Repeated archival is idempotent.
func (s *PlanningService) ArchiveIteration(ctx context.Context, id Identity, scope Scope, iterID uuid.UUID, expectedRev int64) (IterationView, *Error) {
	existing, aerr := s.loadIterationForCaller(ctx, id, scope, iterID)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if existing.ArchivedAt != nil {
		return s.viewIteration(ctx, id, existing)
	}
	if existing.Rev != expectedRev {
		return IterationView{}, ErrRevConflict("")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return IterationView{}, aerr
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionArchived,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	saved, aerr := s.store.ArchiveIteration(ctx, existing.TenantID, existing.ID, actor, s.nowTime(), eventSpec, expectedRev)
	if aerr != nil {
		return IterationView{}, aerr
	}
	if saved.Rev != existing.Rev {
		s.auditIteration(ctx, id, PermIterationArchive, saved, PlanningActionArchived, nil)
	}
	view, aerr := s.viewIteration(ctx, id, saved)
	if aerr != nil {
		return IterationView{}, aerr
	}
	return view, nil
}

// ---- releases ----

func (s *PlanningService) loadReleaseForCaller(ctx context.Context, id Identity, scope Scope, relID uuid.UUID) (Release, *Error) {
	rel, aerr := s.store.GetRelease(ctx, relID)
	if aerr != nil {
		return Release{}, aerr
	}
	if rel.TenantID.String() != scope.TenantID {
		return Release{}, ErrNotFound()
	}
	if aerr := s.checkCallerTenant(id, rel.TenantID); aerr != nil {
		return Release{}, aerr
	}
	return rel, nil
}

func parseReleaseParentRaw(raw json.RawMessage) (*uuid.UUID, bool, *Error) {
	if !rawPresent(raw) {
		return nil, false, nil
	}
	if rawIsNull(raw) {
		return nil, true, ErrInvalidField("parent", "parent must not be null")
	}
	value, aerr := parseRawString(raw, "parent")
	if aerr != nil {
		return nil, true, ErrInvalidField("parent", "parent must be a UUID")
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, true, ErrInvalidField("parent", "parent must be a UUID")
	}
	parsed, err := uuid.Parse(value)
	if err != nil {
		return nil, true, ErrInvalidField("parent", "parent must be a UUID")
	}
	return &parsed, true, nil
}

func (s *PlanningService) validateReleaseParentVisibility(ctx context.Context, id Identity, relTenant uuid.UUID, parentID *uuid.UUID) *Error {
	if parentID == nil {
		return nil
	}
	parent, aerr := s.store.GetRelease(ctx, *parentID)
	if aerr != nil {
		return aerr
	}
	if parent.TenantID != relTenant {
		return ErrNotFound()
	}
	if s.authz != nil {
		meta, aerr := releaseMetaFor(parent)
		if aerr != nil {
			return aerr
		}
		if _, aerr := s.authz.AuthorizeObject(ctx, id, PermReleaseRead, meta.Scope, meta); aerr != nil {
			return aerr
		}
	}
	return nil
}

func (s *PlanningService) validateReleaseContentRefs(ctx context.Context, id Identity, relTenant uuid.UUID, relScope Scope, content []ReleaseContent) *Error {
	for _, ref := range content {
		if ref.Kind != "iteration" {
			continue
		}
		iter, aerr := s.store.GetIteration(ctx, ref.ID)
		if aerr != nil {
			return aerr
		}
		if iter.TenantID != relTenant {
			return ErrNotFound()
		}
		iterShared, aerr := iterationSharedScope(iter)
		if aerr != nil {
			return aerr
		}
		iterScope := contractScopeFromShared(iterShared)
		if aerr := ValidateAssociationScopes(relScope, iterScope); aerr != nil {
			return aerr
		}
		if s.authz != nil {
			meta, aerr := iterationMetaFor(iter)
			if aerr != nil {
				return aerr
			}
			if _, aerr := s.authz.AuthorizeObject(ctx, id, PermIterationRead, iterScope, meta); aerr != nil {
				return aerr
			}
		}
	}
	return nil
}

func (s *PlanningService) releaseRelatedScopes(ctx context.Context, rel Release) ([]Scope, *Error) {
	out := make([]Scope, 0)
	if rel.ParentID != nil {
		parent, aerr := s.store.GetRelease(ctx, *rel.ParentID)
		if aerr == nil {
			sharedScope, _ := releaseSharedScope(parent)
			out = append(out, contractScopeFromShared(sharedScope))
		} else if aerr.Code != CodeNotFound {
			return nil, aerr
		}
	}
	for _, ref := range rel.Content {
		if ref.Kind != "iteration" {
			continue
		}
		iter, aerr := s.store.GetIteration(ctx, ref.ID)
		if aerr == nil {
			sharedScope, _ := iterationSharedScope(iter)
			out = append(out, contractScopeFromShared(sharedScope))
		} else if aerr.Code != CodeNotFound {
			return nil, aerr
		}
	}
	return out, nil
}

func (s *PlanningService) auditRelease(ctx context.Context, id Identity, perm Permission, rel Release, action string, extra map[string]any) {
	if s.authz == nil {
		return
	}
	meta, aerr := releaseMetaFor(rel)
	if aerr != nil {
		return
	}
	s.authz.AuditSuccess(ctx, id, perm, meta, iterationAuditExtras(action, extra))
}

// CreateRelease creates a major, patch or temporary release master.
func (s *PlanningService) CreateRelease(ctx context.Context, id Identity, scope Scope, req ReleaseCreateRequest) (ReleaseView, *Error) {
	sharedRelScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if aerr := s.checkCallerTenant(id, sharedRelScope.TenantID); aerr != nil {
		return ReleaseView{}, aerr
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	numberRaw, aerr := requiredRawString(req.Number, "number")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	number, aerr := normalizeReleaseNumber(numberRaw)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	name := ""
	if rawPresent(req.Name) {
		nameRaw, aerr := optionalRawString(req.Name, "name")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if nameRaw != nil {
			name, aerr = normalizeReleaseName(*nameRaw)
			if aerr != nil {
				return ReleaseView{}, aerr
			}
		}
	}
	kindRaw, aerr := requiredRawString(req.Kind, "kind")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	kind, aerr := normalizeReleaseKind(kindRaw)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	parentID, _, aerr := parseReleaseParentRaw(req.Parent)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if (kind == ReleaseKindPatch || kind == ReleaseKindTemp) && parentID == nil {
		return ReleaseView{}, ErrInvalidField("parent", "parent is required for patch and temp releases")
	}
	mainRaw, aerr := requiredRawString(req.Main, "main")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	main, aerr := normalizeBranch(mainRaw, "main")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	targetRaw, aerr := requiredRawString(req.Target, "target")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	target, aerr := normalizeBranch(targetRaw, "target")
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	mustMerge := kind == ReleaseKindPatch || kind == ReleaseKindTemp
	if rawPresent(req.MustMerge) {
		mustMergePtr, aerr := optionalRawBool(req.MustMerge, "must_merge")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if mustMergePtr != nil {
			mustMerge = *mustMergePtr
		}
	}
	content, aerr := requiredRawReleaseContent(req.Content)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if parentID != nil {
		if aerr := s.validateReleaseParentVisibility(ctx, id, sharedRelScope.TenantID, parentID); aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	contractScope := contractScopeFromShared(sharedRelScope)
	if aerr := s.validateReleaseContentRefs(ctx, id, sharedRelScope.TenantID, contractScope, content); aerr != nil {
		return ReleaseView{}, aerr
	}
	meta, err := shared.NewRecordMeta(sharedRelScope.TenantID, sharedRelScope, actor, s.nowTime())
	if err != nil {
		return ReleaseView{}, ErrInternal()
	}
	rel := Release{
		RecordMeta: meta,
		Number:     number,
		Name:       name,
		Kind:       kind,
		ParentID:   parentID,
		Main:       main,
		Target:     target,
		MustMerge:  mustMerge,
		Content:    content,
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionCreated,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	created, aerr := s.store.CreateRelease(ctx, rel, eventSpec, nil)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	s.auditRelease(ctx, id, PermReleaseCreate, created, "created", nil)
	return releaseView(created), nil
}

// ListReleases lists releases in the exact requested scope.
func (s *PlanningService) ListReleases(ctx context.Context, id Identity, scope Scope, query PlanningListQuery, page Page) ([]ReleaseView, string, *Error) {
	if page.AfterID != "" && !ValidUUID(page.AfterID) {
		return nil, "", ErrInvalidField("cursor", "cursor is malformed")
	}
	sharedScope, aerr := sharedScopeFromContract(scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if aerr := s.checkCallerTenant(id, sharedScope.TenantID); aerr != nil {
		return nil, "", aerr
	}
	state, aerr := normalizeReleaseStateFilter(query.State)
	if aerr != nil {
		return nil, "", aerr
	}
	limit := effectiveLimit(page.Limit)
	rows, aerr := s.store.ListReleases(ctx, ReleaseFilter{
		TenantID:        sharedScope.TenantID,
		Scope:           sharedScope,
		State:           state,
		IncludeArchived: query.IncludeArchived,
		AfterID:         page.AfterID,
		Limit:           limit + 1,
	})
	if aerr != nil {
		return nil, "", aerr
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID.String()
	}
	views := make([]ReleaseView, 0, len(rows))
	for _, row := range rows {
		views = append(views, releaseView(row))
	}
	return views, next, nil
}

// GetRelease returns one release.
func (s *PlanningService) GetRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID) (ReleaseView, *Error) {
	rel, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	return releaseView(rel), nil
}

// PatchRelease updates editable release fields, supports pre-sync scope
// changes, and validates parent replacement and content references.
func (s *PlanningService) PatchRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID, req ReleasePatchRequest, expectedRev int64) (ReleaseView, *Error) {
	existing, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if existing.Rev != expectedRev {
		return ReleaseView{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return ReleaseView{}, ErrInvalidField("state", "release is archived")
	}
	present := rawPresent(req.Scope) || rawPresent(req.Number) || rawPresent(req.Name) || rawPresent(req.Parent) || rawPresent(req.Main) || rawPresent(req.Target) || rawPresent(req.MustMerge) || rawPresent(req.Content)
	if !present {
		return ReleaseView{}, ErrInvalidField("", "at least one editable field is required")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	oldRelScope, _ := releaseSharedScope(existing)
	oldContractScope := contractScopeFromShared(oldRelScope)
	effectiveRelScope := oldRelScope
	scopeChanged := false
	if rawPresent(req.Scope) {
		if existing.SyncedAt != nil {
			return ReleaseView{}, ErrInvalidField("scope", "scope change is locked after sync")
		}
		newScope, aerr := optionalRawScope(req.Scope, "scope")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		sharedNew, aerr := sharedScopeFromContract(*newScope)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if sharedNew.TenantID != existing.TenantID {
			return ReleaseView{}, ErrNotFound()
		}
		if id.TenantID != "" && sharedNew.TenantID.String() != id.TenantID {
			return ReleaseView{}, ErrNotFound()
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseUpdate, oldContractScope); aerr != nil {
				return ReleaseView{}, aerr
			}
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseScopeChange, oldContractScope); aerr != nil {
				return ReleaseView{}, aerr
			}
			if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseScopeChange, *newScope); aerr != nil {
				return ReleaseView{}, aerr
			}
		}
		related, aerr := s.releaseRelatedScopes(ctx, existing)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		for _, rel := range related {
			if aerr := ValidateAssociationScopes(*newScope, rel); aerr != nil {
				return ReleaseView{}, aerr
			}
		}
		effectiveRelScope = sharedNew
		scopeChanged = !sameContractScope(oldContractScope, *newScope)
	}
	number := existing.Number
	if rawPresent(req.Number) {
		rawValue, aerr := optionalRawString(req.Number, "number")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		number, aerr = normalizeReleaseNumber(*rawValue)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	name := existing.Name
	if rawPresent(req.Name) {
		rawValue, aerr := optionalRawString(req.Name, "name")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		name, aerr = normalizeReleaseName(*rawValue)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	parentID := cloneUUIDPtrValue(existing.ParentID)
	if rawPresent(req.Parent) {
		parsed, _, aerr := parseReleaseParentRaw(req.Parent)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if parsed == nil {
			return ReleaseView{}, ErrInvalidField("parent", "parent must be a UUID")
		}
		if aerr := s.validateReleaseParentVisibility(ctx, id, existing.TenantID, parsed); aerr != nil {
			return ReleaseView{}, aerr
		}
		parentID = parsed
	}
	if (existing.Kind == ReleaseKindPatch || existing.Kind == ReleaseKindTemp) && parentID == nil {
		return ReleaseView{}, ErrInvalidField("parent", "parent is required for patch and temp releases")
	}
	main := existing.Main
	if rawPresent(req.Main) {
		rawValue, aerr := optionalRawString(req.Main, "main")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		main, aerr = normalizeBranch(*rawValue, "main")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	target := existing.Target
	if rawPresent(req.Target) {
		rawValue, aerr := optionalRawString(req.Target, "target")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		target, aerr = normalizeBranch(*rawValue, "target")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	mustMerge := existing.MustMerge
	if rawPresent(req.MustMerge) {
		rawValue, aerr := optionalRawBool(req.MustMerge, "must_merge")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		mustMerge = *rawValue
	}
	replaceContent := false
	content := existing.Content
	if rawPresent(req.Content) {
		replaceContent = true
		parsed, aerr := requiredRawReleaseContent(req.Content)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		content = parsed
	}
	newScopeContract := contractScopeFromShared(effectiveRelScope)
	if replaceContent {
		if aerr := s.validateReleaseContentRefs(ctx, id, existing.TenantID, newScopeContract, content); aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	if scopeChanged {
		// Parent and content edges must remain covered by the new scope even
		// when the same request updates those edges.
		if parentID != nil {
			parent, aerr := s.store.GetRelease(ctx, *parentID)
			if aerr != nil {
				return ReleaseView{}, aerr
			}
			if parent.TenantID == existing.TenantID {
				sharedParent, _ := releaseSharedScope(parent)
				if aerr := ValidateAssociationScopes(newScopeContract, contractScopeFromShared(sharedParent)); aerr != nil {
					return ReleaseView{}, aerr
				}
			}
		}
		if aerr := s.validateReleaseContentRefs(ctx, id, existing.TenantID, newScopeContract, content); aerr != nil {
			return ReleaseView{}, aerr
		}
	}
	updated := existing
	updated.Number = number
	updated.Name = name
	updated.ParentID = parentID
	updated.Main = main
	updated.Target = target
	updated.MustMerge = mustMerge
	if replaceContent {
		updated.Content = content
	}
	updated.ScopeKind = effectiveRelScope.Kind
	updated.WorkspaceID = cloneUUIDPtrValue(effectiveRelScope.WorkspaceID)
	updated.ProjectID = cloneUUIDPtrValue(effectiveRelScope.ProjectID)
	updated.ScopeKey = effectiveRelScope.ScopeKey
	updated.UpdatedBy = actor
	updated.UpdatedAt = s.nowTime()
	action := PlanningActionUpdated
	if scopeChanged {
		action = PlanningActionScopeChanged
	}
	eventSpec := PlanningEventSpec{
		Action:  action,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	saved, aerr := s.store.UpdateRelease(ctx, updated, eventSpec, expectedRev, replaceContent, nil)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if !rawPresent(req.Scope) {
		// Scope changes are audited by the public guard in authorized and
		// applied phases.
		s.auditRelease(ctx, id, PermReleaseUpdate, saved, action, nil)
	}
	return releaseView(saved), nil
}

// TransitionRelease moves a release along its state machine. Closing a
// must_merge release requires merge-back completion.
func (s *PlanningService) TransitionRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID, req ReleaseTransitionRequest, expectedRev int64) (ReleaseView, *Error) {
	existing, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	to := strings.TrimSpace(req.To)
	if to == "" {
		return ReleaseView{}, ErrInvalidField("to", "to is required")
	}
	if !validReleaseStatus(to) {
		return ReleaseView{}, ErrInvalidField("to", "to must be a valid release state")
	}
	reason, aerr := normalizeTransitionReason(req.Reason, false)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if existing.State == to || !validReleaseTransition(existing.State, to) {
		return ReleaseView{}, ErrInvalidEdge("invalid release state transition from " + existing.State + " to " + to)
	}
	if existing.Rev != expectedRev {
		return ReleaseView{}, ErrRevConflict("")
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionStateChanged,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	saved, aerr := s.store.TransitionRelease(ctx, existing.TenantID, existing.ID, actor, s.nowTime(), eventSpec, expectedRev, to)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	s.auditRelease(ctx, id, PermReleaseUpdate, saved, PlanningActionStateChanged, map[string]any{
		"from_state": existing.State,
		"to_state":   to,
		"reason":     reason,
	})
	return releaseView(saved), nil
}

// ArchiveRelease soft-deletes a release. Repeated archival is idempotent.
func (s *PlanningService) ArchiveRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID, expectedRev int64) (ReleaseView, *Error) {
	existing, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if existing.ArchivedAt != nil {
		return releaseView(existing), nil
	}
	if existing.Rev != expectedRev {
		return ReleaseView{}, ErrRevConflict("")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	eventSpec := PlanningEventSpec{
		Action:  PlanningActionArchived,
		Actor:   eventActorFromIdentity(id, actor),
		TraceID: traceFromContext(ctx),
	}
	saved, aerr := s.store.ArchiveRelease(ctx, existing.TenantID, existing.ID, actor, s.nowTime(), eventSpec, expectedRev)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if saved.Rev != existing.Rev {
		s.auditRelease(ctx, id, PermReleaseArchive, saved, PlanningActionArchived, nil)
	}
	return releaseView(saved), nil
}
