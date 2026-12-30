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
	Q               string
	IncludeArchived bool
}

// PlanningService implements iteration and release master data rules.
// Authorization is enforced by the HTTP guard; the service performs tenant,
// scope, reference, state-machine and audit checks required by the domain.
type PlanningService struct {
	authz        *Authorizer
	store        PlanningStore
	requirements RequirementReader
	content      ReleaseContentReader
	now          func() time.Time
}

// NewPlanningService builds a PlanningService. A nil store defaults to an
// empty in-memory store; a nil requirement reader fails closed when
// requirement references must be verified, and a nil content reader fails
// closed for release content references outside the iteration domain.
func NewPlanningService(authz *Authorizer, store PlanningStore, requirements RequirementReader, content ReleaseContentReader, now func() time.Time) *PlanningService {
	if store == nil {
		store = NewMemoryPlanningStore()
	}
	if now == nil {
		now = time.Now
	}
	return &PlanningService{authz: authz, store: store, requirements: requirements, content: content, now: now}
}

func (s *PlanningService) nowTime() time.Time { return s.now().UTC() }

func (s *PlanningService) checkCallerTenant(id Identity, tenant uuid.UUID) *Error {
	if id.TenantID != "" && id.TenantID != tenant.String() {
		return ErrDenied("tenant mismatch")
	}
	return nil
}

func (s *PlanningService) requirementInfo(ctx context.Context, tx PlanningTx, reqID uuid.UUID) (RequirementInfo, *Error) {
	if s.requirements == nil {
		return RequirementInfo{}, ErrInternal()
	}
	var (
		info RequirementInfo
		aerr *Error
	)
	if tx != nil {
		if local, ok := tx.(planningTxLocalReads); ok && local.AllowsLocalReferenceReads() {
			info, aerr = s.requirements.LoadRequirement(ctx, reqID)
		} else {
			txReader, ok := s.requirements.(RequirementTxReader)
			if !ok {
				return RequirementInfo{}, ErrInternal()
			}
			q, ok := tx.(RequirementQueryer)
			if !ok {
				return RequirementInfo{}, ErrInternal()
			}
			info, aerr = txReader.LoadRequirementTx(ctx, q, reqID)
		}
	} else {
		info, aerr = s.requirements.LoadRequirement(ctx, reqID)
	}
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
// whole mutation. Every association rejection writes a desensitized denial
// audit under the caller's tenant.
func (s *PlanningService) validateRequirementRefs(ctx context.Context, id Identity, perm Permission, scope Scope, target *ResourceMeta, ids []uuid.UUID, tx PlanningTx) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, tx, reqID)
		if aerr != nil {
			if aerr.Code != CodeInternal {
				auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, Scope{}, target, aerr, map[string]any{"relation": "requirement"})
			}
			return aerr
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID {
			assocErr := ErrNotFound()
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, reqScope, target, assocErr, map[string]any{"relation": "requirement"})
			return assocErr
		}
		if aerr := ValidateAssociationScopes(scope, reqScope); aerr != nil {
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, reqScope, target, aerr, map[string]any{"relation": "requirement"})
			return aerr
		}
		if s.authz != nil {
			if _, aerr := s.authz.AuthorizeObject(ctx, id, PermRequirementRead, reqScope, requirementMeta(info)); aerr != nil {
				return aerr
			}
		}
		if !info.Editable {
			return ErrInvalidEdge("requirement is archived")
		}
	}
	return nil
}

// validateRequirementCoverage checks scope containment for already stored
// references during a scope change. Readability is not required for refs the
// caller is not replacing.
func (s *PlanningService) validateRequirementCoverage(ctx context.Context, id Identity, perm Permission, scope Scope, target *ResourceMeta, ids []uuid.UUID, tx PlanningTx) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, tx, reqID)
		if aerr != nil {
			if aerr.Code != CodeInternal {
				auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, Scope{}, target, aerr, map[string]any{"relation": "requirement"})
			}
			return aerr
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID {
			assocErr := ErrNotFound()
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, reqScope, target, assocErr, map[string]any{"relation": "requirement"})
			return assocErr
		}
		if aerr := ValidateAssociationScopes(scope, reqScope); aerr != nil {
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, reqScope, target, aerr, map[string]any{"relation": "requirement"})
			return aerr
		}
	}
	return nil
}

// ensureExistingRequirementsReadable blocks replacement of requirement_ids
// when the current stored set is not fully readable, preventing accidental
// deletion of associations the caller cannot see.
func (s *PlanningService) ensureExistingRequirementsReadable(ctx context.Context, id Identity, perm Permission, scope Scope, target *ResourceMeta, ids []uuid.UUID, tx PlanningTx) *Error {
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, tx, reqID)
		if aerr != nil {
			if aerr.Code == CodeInternal {
				return aerr
			}
			denied := ErrDenied("existing requirement references are not fully readable")
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, Scope{}, target, denied, map[string]any{"relation": "requirement"})
			return denied
		}
		reqScope := requirementContractScope(info)
		if reqScope.TenantID != scope.TenantID || ValidateAssociationScopes(scope, reqScope) != nil {
			denied := ErrDenied("existing requirement references are not fully readable")
			auditAssociationDenied(ctx, s.authz, nil, id, perm, scope, reqScope, target, denied, map[string]any{"relation": "requirement"})
			return denied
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
// that no longer belong to a valid, covered requirement scope. Read filtering
// is not an association rejection: it returns a filtered read response and
// intentionally writes no denial audit.
func (s *PlanningService) filterReadableRequirementIDs(ctx context.Context, id Identity, scope Scope, ids []uuid.UUID) ([]uuid.UUID, *Error) {
	if len(ids) == 0 {
		return []uuid.UUID{}, nil
	}
	if s.requirements == nil {
		return nil, ErrInternal()
	}
	out := make([]uuid.UUID, 0, len(ids))
	for _, reqID := range ids {
		info, aerr := s.requirementInfo(ctx, nil, reqID)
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
		info, aerr := s.requirementInfo(ctx, nil, reqID)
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
	qText, _, qErr := ParseQValues(values)
	if qErr != nil {
		return PlanningListQuery{}, qErr
	}
	return PlanningListQuery{State: state, Q: qText, IncludeArchived: includeArchived}, nil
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
	target := &ResourceMeta{Kind: "iteration", Subtype: "iteration", Scope: scope}
	created, aerr := s.store.CreateIteration(ctx, iter, eventSpec, func(tx PlanningTx) *Error {
		return s.validateRequirementRefs(ctx, id, PermIterationCreate, scope, target, reqIDs, tx)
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
		Q:               query.Q,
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
	releases, aerr := s.store.ListReleasesReferencing(ctx, iter.TenantID, "iteration", iter.ID)
	if aerr != nil {
		return nil, aerr
	}
	for _, rel := range releases {
		relShared, aerr := releaseSharedScope(rel)
		if aerr != nil {
			return nil, ErrInternal()
		}
		scopes = append(scopes, contractScopeFromShared(relShared))
	}
	return scopes, nil
}

func (s *PlanningService) authoriseIterationUpdateTx(ctx context.Context, id Identity, oldScope, newScope Scope, scopeChanged bool) *Error {
	if s.authz == nil {
		return nil
	}
	if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationUpdate, oldScope); aerr != nil {
		return aerr
	}
	if scopeChanged {
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationScopeChange, oldScope); aerr != nil {
			return aerr
		}
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermIterationScopeChange, newScope); aerr != nil {
			return aerr
		}
	}
	return nil
}

func (s *PlanningService) authoriseReleaseUpdateTx(ctx context.Context, id Identity, oldScope, newScope Scope, scopeChanged bool) *Error {
	if s.authz == nil {
		return nil
	}
	if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseUpdate, oldScope); aerr != nil {
		return aerr
	}
	if scopeChanged {
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseScopeChange, oldScope); aerr != nil {
			return aerr
		}
		if _, aerr := s.authz.AuthorizeScope(ctx, id, PermReleaseScopeChange, newScope); aerr != nil {
			return aerr
		}
	}
	return nil
}

// validateIterationUpdateTx rechecks ownership, authorization, stored-set
// readability, new references and bidirectional reverse release edges inside
// the locking transaction. The returned impact is populated only after the
// callback runs.
func (s *PlanningService) validateIterationUpdateTx(ctx context.Context, id Identity, iterID uuid.UUID, oldScope Scope, expectedRev int64, replaceRequirements bool, newReqIDs []uuid.UUID, newScope Scope, scopeRequested, scopeChanged bool) (PlanningValidateFunc, *scopeChangeImpact) {
	impact := &scopeChangeImpact{}
	return func(tx PlanningTx) *Error {
		current, aerr := tx.LoadIteration(ctx, iterID)
		if aerr != nil {
			return aerr
		}
		if current.TenantID.String() != oldScope.TenantID {
			return ErrNotFound()
		}
		if current.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if current.ArchivedAt != nil {
			return ErrInvalidField("state", "iteration is archived")
		}
		currentShared, aerr := iterationSharedScope(current)
		if aerr != nil {
			return ErrInternal()
		}
		currentScope := contractScopeFromShared(currentShared)
		if (scopeRequested || scopeChanged) && current.SyncedAt != nil {
			return ErrInvalidField("scope", "scope change is locked after sync")
		}
		if scopeChanged && !sameContractScope(currentScope, oldScope) {
			return ErrRevConflict("")
		}
		if aerr := s.authoriseIterationUpdateTx(ctx, id, currentScope, newScope, scopeChanged); aerr != nil {
			return aerr
		}
		updatePerm := PermIterationUpdate
		if scopeRequested || scopeChanged {
			updatePerm = PermIterationScopeChange
		}
		auditTarget := &ResourceMeta{ID: current.ID.String(), Kind: "iteration", Subtype: "iteration", Scope: currentScope}
		// When scope and associations change in the same request, the new scope
		// must cover every stored edge first, including requirements being
		// removed and reverse release edges. An old edge outside the new scope
		// rejects the request even when the replacement set is empty.
		if scopeChanged {
			if aerr := s.validateRequirementCoverage(ctx, id, updatePerm, newScope, auditTarget, current.RequirementIDs, tx); aerr != nil {
				return aerr
			}
			releases, aerr := tx.ListReleasesReferencing(ctx, current.TenantID, "iteration", iterID)
			if aerr != nil {
				return aerr
			}
			for _, rel := range releases {
				if rel.TenantID != current.TenantID {
					return ErrInternal()
				}
				relShared, aerr := releaseSharedScope(rel)
				if aerr != nil {
					return ErrInternal()
				}
				relScope := contractScopeFromShared(relShared)
				if aerr := ValidateAssociationScopes(newScope, relScope); aerr != nil {
					auditAssociationDenied(ctx, s.authz, nil, id, updatePerm, newScope, relScope, auditTarget, aerr, map[string]any{"relation": "edge"})
					return aerr
				}
			}
			impact.Content = len(releases)
		}
		if replaceRequirements {
			if aerr := s.ensureExistingRequirementsReadable(ctx, id, updatePerm, currentScope, auditTarget, current.RequirementIDs, tx); aerr != nil {
				return aerr
			}
			if aerr := s.validateRequirementRefs(ctx, id, updatePerm, newScope, auditTarget, newReqIDs, tx); aerr != nil {
				return aerr
			}
		}
		if !scopeChanged {
			return nil
		}
		if replaceRequirements {
			impact.Requirements = len(newReqIDs)
		} else {
			impact.Requirements = len(current.RequirementIDs)
		}
		return nil
	}, impact
}

func (s *PlanningService) validateReleaseParentTx(ctx context.Context, id Identity, perm Permission, target *ResourceMeta, relTenant uuid.UUID, relID uuid.UUID, relScope Scope, parentID *uuid.UUID, requireReadable bool, tx PlanningTx) (Scope, *Error) {
	if parentID == nil {
		return Scope{}, nil
	}
	if *parentID == relID {
		return Scope{}, ErrInvalidField("parent", "parent release cannot be the release itself")
	}
	parent, aerr := tx.LockReleaseForShare(ctx, *parentID)
	if aerr != nil {
		if aerr.Code == CodeNotFound {
			assocErr := ErrNotFound()
			auditAssociationDenied(ctx, s.authz, nil, id, perm, relScope, Scope{}, target, assocErr, map[string]any{"relation": "parent"})
			return Scope{}, assocErr
		}
		return Scope{}, aerr
	}
	parentShared, aerr := releaseSharedScope(parent)
	if aerr != nil {
		return Scope{}, ErrInternal()
	}
	parentScope := contractScopeFromShared(parentShared)
	if parent.TenantID != relTenant {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, nil, id, perm, relScope, parentScope, target, assocErr, map[string]any{"relation": "parent"})
		return Scope{}, assocErr
	}
	// Readability is checked before scope containment so an unreadable parent
	// in another scope is indistinguishable from a missing parent. An unchanged
	// stored parent keeps its containment edge without blocking unrelated edits,
	// and its reference is filtered from read and write responses.
	if requireReadable && s.authz != nil {
		meta, aerr := releaseMetaFor(parent)
		if aerr != nil {
			return Scope{}, aerr
		}
		if _, aerr := s.authz.AuthorizeObject(ctx, id, PermReleaseRead, parentScope, meta); aerr != nil {
			return Scope{}, aerr
		}
	}
	if aerr := ValidateAssociationScopes(relScope, parentScope); aerr != nil {
		auditAssociationDenied(ctx, s.authz, nil, id, perm, relScope, parentScope, target, aerr, map[string]any{"relation": "parent"})
		return Scope{}, aerr
	}
	return parentScope, nil
}

// validateReleaseCreateTx revalidates parent visibility/containment and every
// content reference inside the create transaction, using the transaction for
// iteration targets and locked parent rows.
func (s *PlanningService) validateReleaseCreateTx(ctx context.Context, id Identity, rel Release) PlanningValidateFunc {
	return func(tx PlanningTx) *Error {
		relShared, aerr := releaseSharedScope(rel)
		if aerr != nil {
			return ErrInternal()
		}
		relScope := contractScopeFromShared(relShared)
		target := &ResourceMeta{Kind: "release", Subtype: "release", Scope: relScope}
		if _, aerr := s.validateReleaseParentTx(ctx, id, PermReleaseCreate, target, rel.TenantID, rel.ID, relScope, rel.ParentID, true, tx); aerr != nil {
			return aerr
		}
		_, aerr = s.validateReleaseContentRefsTx(ctx, id, rel.TenantID, relScope, rel.Content, tx, PermReleaseCreate, target)
		return aerr
	}
}

func parentChanged(oldParentID, newParentID *uuid.UUID) bool {
	if oldParentID == nil || newParentID == nil {
		return oldParentID != newParentID
	}
	return *oldParentID != *newParentID
}

// validateReleaseUpdateTx rechecks ownership, old/new authorization, stored
// content readability, replacement content, parent/child edges and impact
// inside the locking transaction.
func (s *PlanningService) validateReleaseUpdateTx(ctx context.Context, id Identity, relID uuid.UUID, oldScope Scope, expectedRev int64, replaceContent bool, newContent []ReleaseContent, newScope Scope, parentID *uuid.UUID, oldParentID *uuid.UUID, parentReplacement bool, scopeRequested, scopeChanged bool) (PlanningValidateFunc, *scopeChangeImpact) {
	impact := &scopeChangeImpact{}
	return func(tx PlanningTx) *Error {
		current, aerr := tx.LoadRelease(ctx, relID)
		if aerr != nil {
			return aerr
		}
		if current.TenantID.String() != oldScope.TenantID {
			return ErrNotFound()
		}
		if current.Rev != expectedRev {
			return ErrRevConflict("")
		}
		if current.ArchivedAt != nil {
			return ErrInvalidField("state", "release is archived")
		}
		currentShared, aerr := releaseSharedScope(current)
		if aerr != nil {
			return ErrInternal()
		}
		currentScope := contractScopeFromShared(currentShared)
		if (scopeRequested || scopeChanged) && current.SyncedAt != nil {
			return ErrInvalidField("scope", "scope change is locked after sync")
		}
		if scopeChanged && !sameContractScope(currentScope, oldScope) {
			return ErrRevConflict("")
		}
		if aerr := s.authoriseReleaseUpdateTx(ctx, id, currentScope, newScope, scopeChanged); aerr != nil {
			return aerr
		}
		updatePerm := PermReleaseUpdate
		if scopeRequested || scopeChanged {
			updatePerm = PermReleaseScopeChange
		}
		auditTarget := &ResourceMeta{ID: current.ID.String(), Kind: "release", Subtype: "release", Scope: currentScope}
		// When scope and content/parent change in the same request, the new
		// scope must cover every stored edge first: old parent, old content
		// (including items being removed) and child releases.
		var children []Release
		if scopeChanged {
			if oldParentID != nil {
				oldParent, aerr := tx.LockReleaseForShare(ctx, *oldParentID)
				if aerr != nil {
					if aerr.Code == CodeNotFound {
						return ErrInternal()
					}
					return aerr
				}
				if oldParent.TenantID != current.TenantID {
					return ErrInternal()
				}
				oldParentShared, aerr := releaseSharedScope(oldParent)
				if aerr != nil {
					return ErrInternal()
				}
				oldParentScope := contractScopeFromShared(oldParentShared)
				if aerr := ValidateAssociationScopes(newScope, oldParentScope); aerr != nil {
					auditAssociationDenied(ctx, s.authz, nil, id, updatePerm, newScope, oldParentScope, auditTarget, aerr, map[string]any{"relation": "edge"})
					return aerr
				}
			}
			if _, aerr := s.validateReleaseContentCoverageTx(ctx, id, current.TenantID, newScope, current.Content, tx, updatePerm, auditTarget); aerr != nil {
				return aerr
			}
			children, aerr = tx.ListChildReleases(ctx, current.TenantID, relID)
			if aerr != nil {
				return aerr
			}
			for _, child := range children {
				if child.TenantID != current.TenantID {
					return ErrInternal()
				}
				childShared, aerr := releaseSharedScope(child)
				if aerr != nil {
					return ErrInternal()
				}
				childScope := contractScopeFromShared(childShared)
				if aerr := ValidateAssociationScopes(newScope, childScope); aerr != nil {
					auditAssociationDenied(ctx, s.authz, nil, id, updatePerm, newScope, childScope, auditTarget, aerr, map[string]any{"relation": "edge"})
					return aerr
				}
			}
		}
		if replaceContent {
			if aerr := s.ensureExistingReleaseContentReadable(ctx, id, current.TenantID, currentScope, current.Content, tx, updatePerm, auditTarget); aerr != nil {
				return aerr
			}
			if _, aerr := s.validateReleaseContentRefsTx(ctx, id, current.TenantID, newScope, newContent, tx, updatePerm, auditTarget); aerr != nil {
				return aerr
			}
		}
		if parentReplacement && oldParentID != nil && (parentID == nil || *parentID != *oldParentID) {
			oldParent, aerr := tx.LockReleaseForShare(ctx, *oldParentID)
			if aerr != nil && aerr.Code != CodeNotFound {
				return aerr
			}
			if aerr == nil && (oldParent.TenantID != current.TenantID || !s.canReadReleaseParent(ctx, id, oldParent)) {
				if oldParent.TenantID != current.TenantID {
					oldParentShared, sharedErr := releaseSharedScope(oldParent)
					if sharedErr == nil {
						auditAssociationDenied(ctx, s.authz, nil, id, updatePerm, newScope, contractScopeFromShared(oldParentShared), auditTarget, ErrNotFound(), map[string]any{"relation": "parent"})
					}
				}
				return ErrDenied("existing parent release is not readable")
			}
		}
		if _, aerr := s.validateReleaseParentTx(ctx, id, updatePerm, auditTarget, current.TenantID, relID, newScope, parentID, parentReplacement || parentChanged(oldParentID, parentID), tx); aerr != nil {
			return aerr
		}
		if !scopeChanged {
			return nil
		}
		if parentID != nil {
			impact.Parent = 1
		}
		effectiveContent := current.Content
		if replaceContent {
			effectiveContent = newContent
		}
		impact.Content = len(effectiveContent)
		impact.Children = len(children)
		return nil
	}, impact
}

// PatchIteration updates editable iteration fields and supports pre-sync
// scope changes with associated-edge validation and the sync lock. All
// authorization, readability and edge checks rerun inside the locking
// transaction.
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
	if !rawPresent(req.Scope) && !rawPresent(req.Name) && !rawPresent(req.Goal) && !rawPresent(req.RequirementIDs) && !rawPresent(req.StartAt) && !rawPresent(req.EndAt) {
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
	effectiveIterScope := oldIterScope
	scopeRequested := rawPresent(req.Scope)
	scopeChanged := false
	if scopeRequested {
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
		effectiveIterScope = sharedNew
		scopeChanged = !sameContractScope(oldContractScope, *newScope)
	}
	name := existing.Name
	if rawPresent(req.Name) {
		rawValue, aerr := optionalRawString(req.Name, "name")
		if aerr != nil {
			return IterationView{}, aerr
		}
		if rawValue == nil {
			return IterationView{}, ErrInvalidField("name", "name is required")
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
		if rawValue == nil {
			goal = ""
		} else {
			goal, aerr = normalizeIterationGoal(*rawValue)
			if aerr != nil {
				return IterationView{}, aerr
			}
		}
	}
	startAt := existing.StartAt
	if rawPresent(req.StartAt) {
		rawValue, aerr := optionalRawTime(req.StartAt, "start_at")
		if aerr != nil {
			return IterationView{}, aerr
		}
		if rawValue != nil {
			startAt = *rawValue
		}
	}
	endAt := existing.EndAt
	if rawPresent(req.EndAt) {
		rawValue, aerr := optionalRawTime(req.EndAt, "end_at")
		if aerr != nil {
			return IterationView{}, aerr
		}
		if rawValue != nil {
			endAt = *rawValue
		}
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
		if parsed == nil {
			parsed = []uuid.UUID{}
		}
		newReqIDs = parsed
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
	validate, impact := s.validateIterationUpdateTx(ctx, id, iterID, oldContractScope, expectedRev, replaceRequirements, newReqIDs, newScopeContract, scopeRequested, scopeChanged)
	saved, aerr := s.store.UpdateIteration(ctx, updated, eventSpec, expectedRev, replaceRequirements, scopeRequested, validate)
	if aerr != nil {
		return IterationView{}, aerr
	}
	perm := PermIterationUpdate
	extra := map[string]any(nil)
	if scopeRequested || scopeChanged {
		perm = PermIterationScopeChange
		extra = impact.auditExtras(oldContractScope, newScopeContract)
	}
	s.auditIteration(ctx, id, perm, saved, action, extra)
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

// releaseRelatedScopes collects every associated edge for the guard's
// pre-transaction coverage check: parent, child releases and all content
// reference kinds. The write path rechecks these inside the transaction.
func (s *PlanningService) releaseRelatedScopes(ctx context.Context, rel Release) ([]Scope, *Error) {
	out := make([]Scope, 0)
	if rel.ParentID != nil {
		parent, aerr := s.store.GetRelease(ctx, *rel.ParentID)
		if aerr == nil {
			sharedScope, aerr := releaseSharedScope(parent)
			if aerr != nil {
				return nil, ErrInternal()
			}
			out = append(out, contractScopeFromShared(sharedScope))
		} else if aerr.Code != CodeNotFound {
			return nil, aerr
		}
	}
	children, aerr := s.store.ListChildReleases(ctx, rel.TenantID, rel.ID)
	if aerr != nil {
		return nil, aerr
	}
	for _, child := range children {
		sharedScope, aerr := releaseSharedScope(child)
		if aerr != nil {
			return nil, ErrInternal()
		}
		out = append(out, contractScopeFromShared(sharedScope))
	}
	for _, ref := range rel.Content {
		info, available, aerr := s.loadReleaseContentTarget(ctx, ref, nil)
		if aerr != nil {
			if aerr.Code == CodeNotFound {
				continue
			}
			return nil, aerr
		}
		if !available {
			return nil, ErrInternal()
		}
		out = append(out, info.Scope)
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
	created, aerr := s.store.CreateRelease(ctx, rel, eventSpec, s.validateReleaseCreateTx(ctx, id, rel))
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	s.auditRelease(ctx, id, PermReleaseCreate, created, "created", nil)
	return s.viewReleaseFor(ctx, id, created)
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
		Q:               query.Q,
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
		view, aerr := s.viewReleaseFor(ctx, id, row)
		if aerr != nil {
			return nil, "", aerr
		}
		views = append(views, view)
	}
	return views, next, nil
}

// GetRelease returns one release with parent and content references filtered
// by caller readability.
func (s *PlanningService) GetRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID) (ReleaseView, *Error) {
	rel, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	return s.viewReleaseFor(ctx, id, rel)
}

// PatchRelease updates editable release fields, supports pre-sync scope
// changes, and validates parent replacement and content references inside the
// locking transaction.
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
	if !rawPresent(req.Scope) && !rawPresent(req.Number) && !rawPresent(req.Name) && !rawPresent(req.Parent) && !rawPresent(req.Main) && !rawPresent(req.Target) && !rawPresent(req.MustMerge) && !rawPresent(req.Content) {
		return ReleaseView{}, ErrInvalidField("", "at least one editable field is required")
	}
	actor, aerr := actorUUIDFromIdentity(id)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	oldRelScope, aerr := releaseSharedScope(existing)
	if aerr != nil {
		return ReleaseView{}, ErrInternal()
	}
	oldContractScope := contractScopeFromShared(oldRelScope)
	effectiveRelScope := oldRelScope
	scopeRequested := rawPresent(req.Scope)
	scopeChanged := false
	if scopeRequested {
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
		effectiveRelScope = sharedNew
		scopeChanged = !sameContractScope(oldContractScope, *newScope)
	}
	number := existing.Number
	if rawPresent(req.Number) {
		rawValue, aerr := optionalRawString(req.Number, "number")
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if rawValue == nil {
			return ReleaseView{}, ErrInvalidField("number", "number is required")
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
		if rawValue == nil {
			name = ""
		} else {
			name, aerr = normalizeReleaseName(*rawValue)
			if aerr != nil {
				return ReleaseView{}, aerr
			}
		}
	}
	oldParentID := cloneUUIDPtrValue(existing.ParentID)
	parentID := cloneUUIDPtrValue(existing.ParentID)
	parentReplacement := rawPresent(req.Parent)
	if parentReplacement {
		parsed, _, aerr := parseReleaseParentRaw(req.Parent)
		if aerr != nil {
			return ReleaseView{}, aerr
		}
		if parsed == nil {
			return ReleaseView{}, ErrInvalidField("parent", "parent must be a UUID")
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
		if rawValue == nil {
			return ReleaseView{}, ErrInvalidField("main", "main is required")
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
		if rawValue == nil {
			return ReleaseView{}, ErrInvalidField("target", "target is required")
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
		if rawValue == nil {
			return ReleaseView{}, ErrInvalidField("must_merge", "must_merge must be a boolean")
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
	newScopeContract := contractScopeFromShared(effectiveRelScope)
	validate, impact := s.validateReleaseUpdateTx(ctx, id, relID, oldContractScope, expectedRev, replaceContent, content, newScopeContract, parentID, oldParentID, parentReplacement, scopeRequested, scopeChanged)
	saved, aerr := s.store.UpdateRelease(ctx, updated, eventSpec, expectedRev, replaceContent, scopeRequested, validate)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	perm := PermReleaseUpdate
	extra := map[string]any(nil)
	if scopeRequested || scopeChanged {
		perm = PermReleaseScopeChange
		extra = impact.auditExtras(oldContractScope, newScopeContract)
	}
	s.auditRelease(ctx, id, perm, saved, action, extra)
	return s.viewReleaseFor(ctx, id, saved)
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
	return s.viewReleaseFor(ctx, id, saved)
}

// ArchiveRelease soft-deletes a release. Repeated archival is idempotent.
func (s *PlanningService) ArchiveRelease(ctx context.Context, id Identity, scope Scope, relID uuid.UUID, expectedRev int64) (ReleaseView, *Error) {
	existing, aerr := s.loadReleaseForCaller(ctx, id, scope, relID)
	if aerr != nil {
		return ReleaseView{}, aerr
	}
	if existing.ArchivedAt != nil {
		return s.viewReleaseFor(ctx, id, existing)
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
	return s.viewReleaseFor(ctx, id, saved)
}
