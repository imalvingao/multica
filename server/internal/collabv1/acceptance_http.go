package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// AcceptanceRoleResolver resolves eligible human assignees for one acceptance
// role through the shared people-resolution pipeline with the acceptance
// operation permission.
type AcceptanceRoleResolver interface {
	ResolveAcceptanceAssignees(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, stage, role string, perm Permission) (ResolveView, *Error)
}

// AcceptanceDeps bundles the stores required by the acceptance routes.
type AcceptanceDeps struct {
	Acceptances  AcceptanceStore
	Requirements RequirementStore
	Templates    TemplateStore
	Gates        GateStore
	People       AcceptanceRoleResolver
	Baselines    BaselineStore
	Audit        AuditSink
}

// AcceptanceService implements acceptance creation, listing, detail and human
// decision endpoints over the contract middleware.
type AcceptanceService struct {
	Acceptances  AcceptanceStore
	Requirements RequirementStore
	Templates    TemplateStore
	Gates        GateStore
	People       AcceptanceRoleResolver
	Baselines    BaselineStore
	Audit        AuditSink
	Now          func() time.Time
	authz        *Authorizer
}

func NewAcceptanceService(deps AcceptanceDeps) *AcceptanceService {
	return &AcceptanceService{
		Acceptances:  deps.Acceptances,
		Requirements: deps.Requirements,
		Templates:    deps.Templates,
		Gates:        deps.Gates,
		People:       deps.People,
		Baselines:    deps.Baselines,
		Audit:        deps.Audit,
		Now:          time.Now,
	}
}

func (s *AcceptanceService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// RegisterAcceptanceRoutes mounts the acceptance routes on the router.
func RegisterAcceptanceRoutes(rt *Router, deps AcceptanceDeps) *AcceptanceService {
	if rt == nil {
		panic("collabv1: router is required for acceptance routes")
	}
	if deps.Acceptances == nil || deps.Requirements == nil || deps.Templates == nil {
		panic("collabv1: acceptance stores are required")
	}
	svc := NewAcceptanceService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if svc.Audit == nil && a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	if svc.People == nil {
		svc.People = rt.people
	}
	if svc.Audit == nil {
		svc.Audit = NopAuditSink{}
	}
	loader := acceptanceLoader(deps.Acceptances)
	rt.RegisterEndpoint(http.MethodGet, "/acceptances", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/acceptances", nil, func() any { return &acceptanceCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/acceptances/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPost, "/acceptances/{id}/decide", loader, func() any { return &acceptanceDecideRequest{} }, svc.handleDecide)
	if mem, ok := deps.Acceptances.(*MemoryAcceptanceStore); ok {
		if mem.Requirements == nil {
			mem.Requirements = deps.Requirements
		}
		if mem.Templates == nil {
			mem.Templates = deps.Templates
		}
		if mem.Gates == nil {
			mem.Gates = deps.Gates
		}
	}
	return svc
}

type acceptanceCreateRequest struct {
	Scope     *Scope               `json:"scope"`
	Subject   AcceptanceSubjectRef `json:"subject"`
	Key       string               `json:"key,omitempty"`
	Kind      string               `json:"kind,omitempty"`
	Name      string               `json:"name,omitempty"`
	Criteria  string               `json:"criteria,omitempty"`
	Assignee  string               `json:"assignee,omitempty"`
	Assignees []string             `json:"assignees,omitempty"`
	Roles     []string             `json:"roles,omitempty"`
	Proof     *Proof               `json:"proof,omitempty"`
}

func (r *acceptanceCreateRequest) RequestScope() *Scope { return r.Scope }

type acceptanceDecideRequest struct {
	Result  string `json:"result"`
	Reason  string `json:"reason,omitempty"`
	Opinion string `json:"opinion,omitempty"`
	Proof   *Proof `json:"proof,omitempty"`
}

func acceptanceResourceMeta(rec AcceptanceRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "acceptance",
		Subtype: rec.Kind,
		Scope:   rec.Scope,
		State:   rec.Status,
		Rev:     rec.Rev,
	}
}

func acceptanceLoader(store AcceptanceStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return acceptanceResourceMeta(rec), nil
	}
}

func (s *AcceptanceService) auditAcceptance(ctx context.Context, ident Identity, action string, rec AcceptanceRecord, result, code string, extra map[string]any) {
	if s == nil || s.Audit == nil || rec.ID == "" {
		return
	}
	metadata := map[string]any{
		"scope_kind":        string(rec.Scope.Kind),
		"acceptance_id":     rec.ID,
		"subject_kind":      rec.SubjectKind,
		"subject_id":        rec.SubjectID,
		"key":               rec.Key,
		"kind":              rec.Kind,
		"round":             rec.Round,
		"template_id":       rec.TemplateID,
		"template_rev":      rec.TemplateRev,
		"status":            rec.Status,
		"result":            rec.Status,
		"source":            rec.Source,
		"fallback_source":   rec.Source,
		"decision_source":   acceptanceDecisionSource(rec.Kind),
		"evidence_required": rec.EvidenceRequired,
		"proof_present":     proofPointer(rec.Proof) != nil,
		"assignee_count":    len(rec.Assignees),
		"return_to":         rec.ReturnTo,
		"rev":               rec.Rev,
	}
	if rec.BaselineID != "" {
		metadata["baseline_id"] = rec.BaselineID
	}
	if code != "" {
		metadata["code"] = code
	}
	if ident.AgentID != "" {
		metadata["agent_id"] = ident.AgentID
	}
	if ident.EffectiveUserID != "" {
		metadata["effective_user_id"] = ident.EffectiveUserID
	}
	if ident.TaskID != "" {
		metadata["task_id"] = ident.TaskID
	}
	if method, path, ok := routeFromContext(ctx); ok {
		metadata["method"] = method
		metadata["path"] = path
	}
	for k, v := range extra {
		metadata[k] = v
	}
	actorType := ident.ActorType
	if actorType == "" {
		actorType = "user"
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    rec.Scope.TenantID,
		WorkspaceID: rec.Scope.WorkspaceID,
		ProjectID:   rec.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     ident.ActorID(),
		TargetType:  "acceptance",
		TargetID:    rec.ID,
		Result:      result,
		RequestID:   traceFromContext(ctx),
		Metadata:    metadata,
	})
}

func (s *AcceptanceService) allowedActions(ctx context.Context, ident Identity, rec AcceptanceRecord) []string {
	actions := []string{}
	if !acceptanceIsPending(rec.Status) {
		return actions
	}
	if !ident.IsHuman() {
		return actions
	}
	perm := acceptanceActionPermission(rec.Kind)
	if s != nil && s.authz != nil {
		if _, err := s.authz.AuthorizeObject(ctx, ident, perm, rec.Scope, acceptanceResourceMeta(rec)); err != nil {
			return actions
		}
	}
	if AcceptanceDeciderEligible(rec, ident.ActorID()) {
		actions = append(actions, "decide")
	}
	return actions
}

func (s *AcceptanceService) loadPinnedConfig(ctx context.Context, rec RequirementRecord) (TemplateConfig, *Error) {
	return s.loadTemplateConfig(ctx, rec.TemplateID)
}

func (s *AcceptanceService) loadTemplateConfig(ctx context.Context, templateID string) (TemplateConfig, *Error) {
	templateID = strings.TrimSpace(templateID)
	if templateID == "" {
		return TemplateConfig{}, nil
	}
	if s == nil || s.Templates == nil {
		return TemplateConfig{}, ErrInternal()
	}
	tpl, err := s.Templates.GetByID(ctx, templateID)
	if err != nil {
		if err.Code == CodeNotFound {
			return TemplateConfig{}, ErrInternal()
		}
		return TemplateConfig{}, err
	}
	cfg := tpl.TemplateConfig()
	cfg.Normalize()
	return cfg, nil
}

// validateAcceptanceOrder enforces the pinned-template order constraints for
// final overall acceptance and user final confirmation. It runs in the HTTP
// layer for early, clear errors and again inside both acceptance stores under
// their subject locks so direct store callers cannot bypass it.
func (s *AcceptanceService) validateAcceptanceOrder(ctx context.Context, scope Scope, subjectID string, cfg TemplateConfig, kind string) *Error {
	switch strings.TrimSpace(kind) {
	case AcceptanceKindFinal:
		if len(enabledGateStages(cfg)) == 0 {
			return nil
		}
		if s == nil || s.Gates == nil {
			return ErrInternal()
		}
		gates, err := s.Gates.List(ctx, scope.TenantID, scope, GateFilter{
			SubjectKind: GateSubjectRequirement,
			SubjectID:   subjectID,
		})
		if err != nil {
			return err
		}
		return validateFinalAcceptanceOrder(cfg, latestGateRecordsByStage(gates))
	case AcceptanceKindUserFinal:
		if len(configuredFinalAcceptanceDefs(cfg)) == 0 {
			return nil
		}
		records, err := s.Acceptances.List(ctx, scope.TenantID, scope, AcceptanceFilter{
			SubjectKind: AcceptanceSubjectRequirement,
			SubjectID:   subjectID,
			Kinds:       []string{AcceptanceKindFinal},
		})
		if err != nil {
			return err
		}
		return validateUserFinalAcceptanceOrder(cfg, latestAcceptanceRecordsByKey(records))
	default:
		return nil
	}
}

func acceptanceCanonicalSingle(field, raw string) (string, *Error) {
	value := strings.TrimSpace(raw)
	canonical := strings.ToLower(value)
	if value == "" || !ValidUUID(canonical) || value != canonical {
		return "", ErrInvalidField(field, field+" must be a canonical UUID")
	}
	return canonical, nil
}

func (s *AcceptanceService) candidateAllowed(ctx context.Context, tenantID, userID string, perm Permission, scope Scope) (bool, *Error) {
	if s == nil || s.authz == nil || s.authz.Directory == nil {
		return false, ErrInternal()
	}
	return s.authz.CandidateAllowed(ctx, tenantID, userID, perm, scope)
}

// resolveAcceptanceFallback applies the final acceptance fallback chain:
// requirement owner -> project lead -> requirement creator. A specified
// candidate without the required permission blocks without falling through to
// the next level; when no level yields a person the request is blocked with
// ROLE_UNMAPPED.
func (s *AcceptanceService) resolveAcceptanceFallback(ctx context.Context, ident Identity, req RequirementRecord, perm Permission) ([]string, string, *Error) {
	candidate := func(raw, source, forbiddenMsg string) ([]string, string, *Error) {
		user := strings.ToLower(strings.TrimSpace(raw))
		if !ValidUUID(user) {
			return nil, "", ErrRoleForbidden(forbiddenMsg)
		}
		allowed, aerr := s.candidateAllowed(ctx, req.Scope.TenantID, user, perm, req.Scope)
		if aerr != nil {
			return nil, "", aerr
		}
		if !allowed {
			return nil, "", ErrRoleForbidden(forbiddenMsg)
		}
		return []string{user}, source, nil
	}
	if owner := strings.TrimSpace(req.Owner); owner != "" {
		return candidate(owner, AcceptanceSourceRequirementOwner, "requirement owner lacks acceptance permission")
	}
	lead := ""
	if req.Scope.Kind == ScopeKindProject && s.authz != nil && s.authz.Directory != nil {
		access, aerr := s.authz.Directory.LoadAccess(ctx, ident, req.Scope)
		if aerr != nil {
			return nil, "", aerr
		}
		if access.Project != nil {
			lead = strings.TrimSpace(access.Project.LeadUserID)
		}
	}
	if lead != "" {
		return candidate(lead, AcceptanceSourceProjectLead, "project lead lacks acceptance permission")
	}
	creator := strings.TrimSpace(req.CreatedBy)
	if creator == "" {
		return nil, "", ErrRoleUnmapped("角色未分配：最终验收无可用人员（未指定需求负责人、项目负责人或需求创建人）")
	}
	return candidate(creator, AcceptanceSourceRequirementCreator, "requirement creator lacks acceptance permission")
}

// resolveUserFinalAssignee resolves the original requirement creator as the
// user final acceptance confirmer when no explicit assignee is configured.
// User final confirmation is separate from the final overall acceptance
// fallback chain and is never derived from internal completion.
func (s *AcceptanceService) resolveUserFinalAssignee(ctx context.Context, req RequirementRecord, perm Permission) ([]string, string, *Error) {
	creator := strings.ToLower(strings.TrimSpace(req.CreatedBy))
	if creator == "" || !ValidUUID(creator) {
		return nil, "", ErrRoleUnmapped("角色未分配：用户最终验收无需求创建人")
	}
	allowed, aerr := s.candidateAllowed(ctx, req.Scope.TenantID, creator, perm, req.Scope)
	if aerr != nil {
		return nil, "", aerr
	}
	if !allowed {
		return nil, "", ErrRoleForbidden("requirement creator lacks user final confirmation permission")
	}
	return []string{creator}, AcceptanceSourceRequirementCreator, nil
}

type acceptanceResolvedAssignment struct {
	Assignees []string
	Source    string
}

func (s *AcceptanceService) resolveAssignments(ctx context.Context, ident Identity, current RequirementRecord, key, kind string, roles, assignees []string, requestAssigned bool) (acceptanceResolvedAssignment, *Error) {
	perm := acceptanceActionPermission(kind)
	if len(roles) == 0 && len(assignees) == 0 {
		if kind == AcceptanceKindFinal {
			users, source, ferr := s.resolveAcceptanceFallback(ctx, ident, current, perm)
			if ferr != nil {
				return acceptanceResolvedAssignment{}, ferr
			}
			return acceptanceResolvedAssignment{Assignees: users, Source: source}, nil
		}
		if kind == AcceptanceKindUserFinal {
			users, source, ferr := s.resolveUserFinalAssignee(ctx, current, perm)
			if ferr != nil {
				return acceptanceResolvedAssignment{}, ferr
			}
			return acceptanceResolvedAssignment{Assignees: users, Source: source}, nil
		}
		return acceptanceResolvedAssignment{}, ErrRoleUnmapped("角色未分配：acceptance requires at least one configured role or assignee")
	}
	resolved := make([]string, 0)
	usedRoles := false
	if len(roles) > 0 {
		if s.People == nil {
			return acceptanceResolvedAssignment{}, ErrInternal()
		}
		usedRoles = true
		for _, rawRole := range roles {
			role := strings.TrimSpace(rawRole)
			if role == "" {
				continue
			}
			view, rerr := s.People.ResolveAcceptanceAssignees(ctx, ident, current.Scope, current, key, role, perm)
			if rerr != nil {
				return acceptanceResolvedAssignment{}, rerr
			}
			if view.Exempt {
				return acceptanceResolvedAssignment{}, ErrInvalidEdge("acceptance resolution does not support exemption")
			}
			if len(view.Users) == 0 {
				return acceptanceResolvedAssignment{}, ErrRoleUnmapped(fmt.Sprintf("角色未分配：acceptance role %q has no eligible assignee", role))
			}
			resolved = append(resolved, view.Users...)
		}
	}
	if len(assignees) > 0 {
		for _, raw := range assignees {
			user := strings.ToLower(strings.TrimSpace(raw))
			if user == "" || !ValidUUID(user) {
				return acceptanceResolvedAssignment{}, ErrInvalidField("assignees", "acceptance assignees must be canonical UUIDs")
			}
			allowed, aerr := s.candidateAllowed(ctx, current.Scope.TenantID, user, perm, current.Scope)
			if aerr != nil {
				return acceptanceResolvedAssignment{}, aerr
			}
			if !allowed {
				return acceptanceResolvedAssignment{}, ErrRoleForbidden("acceptance assignee lacks permission")
			}
			resolved = append(resolved, user)
		}
	}
	resolved = dedupeStrings(resolved)
	if len(resolved) == 0 {
		return acceptanceResolvedAssignment{}, ErrRoleUnmapped("角色未分配：acceptance resolved no eligible assignee")
	}
	source := AcceptanceSourceConfiguredRole
	if requestAssigned {
		source = AcceptanceSourceDesignated
	} else if !usedRoles {
		source = AcceptanceSourceConfiguredAssignee
	}
	return acceptanceResolvedAssignment{Assignees: resolved, Source: source}, nil
}

func (s *AcceptanceService) buildAcceptance(ctx context.Context, ident Identity, current RequirementRecord, cfg TemplateConfig, req acceptanceCreateRequest, proof Proof) (AcceptanceRecord, *Error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "" && !acceptanceKindValid(kind) {
		return AcceptanceRecord{}, ErrInvalidField("kind", "kind must be stage_acceptance, final_acceptance or user_final")
	}
	key := strings.TrimSpace(req.Key)
	if key != "" && !configSlugRe.MatchString(key) {
		return AcceptanceRecord{}, ErrInvalidField("key", "key must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	var def *AcceptanceDef
	if len(cfg.Acceptances) == 0 {
		// Ad-hoc acceptance is allowed only when the pinned template defines
		// zero acceptance stages. kind is required and validated above.
		if kind == "" {
			return AcceptanceRecord{}, ErrInvalidField("kind", "kind is required for an ad-hoc acceptance when no acceptance definitions are configured")
		}
	} else if key != "" {
		for i := range cfg.Acceptances {
			if cfg.Acceptances[i].Key == key {
				cp := cfg.Acceptances[i]
				def = &cp
				break
			}
		}
		if def == nil {
			return AcceptanceRecord{}, ErrInvalidField("key", "key is not configured in the pinned template")
		}
	} else {
		if kind == "" {
			return AcceptanceRecord{}, ErrInvalidField("kind", "kind is required when key is omitted")
		}
		matches := make([]AcceptanceDef, 0, 1)
		for _, candidate := range cfg.Acceptances {
			if candidate.Kind == kind {
				matches = append(matches, candidate)
			}
		}
		switch len(matches) {
		case 1:
			cp := matches[0]
			def = &cp
		case 0:
			return AcceptanceRecord{}, ErrInvalidField("key", "key is required because no configured acceptance definition matches kind")
		default:
			return AcceptanceRecord{}, ErrInvalidField("key", "multiple acceptance definitions match kind; key is required")
		}
	}
	if def != nil {
		if kind != "" && kind != def.Kind {
			return AcceptanceRecord{}, ErrInvalidField("kind", "kind does not match the configured acceptance definition")
		}
		kind = def.Kind
		key = def.Key
	} else {
		if key == "" {
			key = kind
		}
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		if def != nil {
			name = def.Name
		} else {
			name = key
		}
	}
	if name == "" || len(name) > 200 {
		return AcceptanceRecord{}, ErrInvalidField("name", "name must be 1-200 characters")
	}
	criteria := strings.TrimSpace(req.Criteria)
	if criteria == "" && def != nil {
		criteria = strings.TrimSpace(def.Criteria)
	}
	if criteria == "" || len(criteria) > maxAcceptanceCriteriaBytes {
		return AcceptanceRecord{}, ErrInvalidField("criteria", "criteria is required and must be at most 4000 characters")
	}
	returnTo := AcceptanceReturnResubmit
	evidenceRequired := false
	roles := []string{}
	assignees := []string{}
	if def != nil {
		evidenceRequired = def.EvidenceRequired
		if strings.TrimSpace(def.ReturnTo) != "" {
			returnTo = strings.TrimSpace(def.ReturnTo)
		}
		roles = append(roles, def.Roles...)
		assignees = append(assignees, def.Assignees...)
	}
	if len(req.Roles) > 0 {
		validated, verr := acceptanceValidateRoles(req.Roles)
		if verr != nil {
			return AcceptanceRecord{}, verr
		}
		roles = validated
	} else {
		roles = dedupeStrings(roles)
	}
	if returnTo != AcceptanceReturnResubmit {
		if findGateDef(cfg, returnTo) == nil {
			return AcceptanceRecord{}, ErrInvalidField("return_to", "return_to must be resubmit or a configured gate stage")
		}
	}
	requestAssigned := false
	if raw := strings.TrimSpace(req.Assignee); raw != "" {
		canonical, cerr := acceptanceCanonicalSingle("assignee", raw)
		if cerr != nil {
			return AcceptanceRecord{}, cerr
		}
		assignees = append(assignees, canonical)
		requestAssigned = true
	}
	if len(req.Assignees) > 0 {
		canonical, cerr := acceptanceCanonicalUUIDList("assignees", req.Assignees)
		if cerr != nil {
			return AcceptanceRecord{}, cerr
		}
		assignees = append(assignees, canonical...)
		requestAssigned = true
	}
	if len(req.Roles) > 0 {
		requestAssigned = true
	}
	if orderErr := s.validateAcceptanceOrder(ctx, current.Scope, current.ID, cfg, kind); orderErr != nil {
		return AcceptanceRecord{}, orderErr
	}
	assignees = dedupeStrings(assignees)
	assignment, aerr := s.resolveAssignments(ctx, ident, current, key, kind, roles, assignees, requestAssigned)
	if aerr != nil {
		return AcceptanceRecord{}, aerr
	}
	rec := AcceptanceRecord{
		Scope:            current.Scope,
		SubjectKind:      AcceptanceSubjectRequirement,
		SubjectID:        current.ID,
		Key:              key,
		Name:             name,
		Kind:             kind,
		TemplateID:       current.TemplateID,
		TemplateVersion:  current.TemplateVersion,
		TemplateRev:      current.TemplateRev,
		Status:           AcceptanceResultPending,
		Source:           assignment.Source,
		Assignee:         assignment.Assignees[0],
		Assignees:        assignment.Assignees,
		Roles:            roles,
		Criteria:         criteria,
		EvidenceRequired: evidenceRequired,
		Proof:            proof,
		ReturnTo:         returnTo,
		RequirementState: current.State,
		CreatedByKind:    identityActorKind(ident),
	}
	if s.Baselines != nil {
		baseline, bErr := s.Baselines.CurrentConfirmed(ctx, current.ID)
		if bErr == nil {
			rec.BaselineID = baseline.ID
			rec.BaselineNo = baseline.No
		} else if bErr.Code != CodeBaselineRequired {
			return AcceptanceRecord{}, bErr
		}
	}
	return rec, nil
}

func (s *AcceptanceService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req acceptanceCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	kind := strings.TrimSpace(req.Subject.Kind)
	if kind == "" {
		WriteError(w, r, ErrInvalidField("subject.kind", "subject.kind is required"))
		return
	}
	if kind != AcceptanceSubjectRequirement {
		WriteError(w, r, ErrInvalidField("subject.kind", "subject kind must be requirement"))
		return
	}
	subjectID := strings.TrimSpace(req.Subject.ID)
	if !ValidUUID(subjectID) || strings.ToLower(subjectID) != subjectID {
		WriteError(w, r, ErrInvalidField("subject.id", "subject id must be a canonical UUID"))
		return
	}
	var proof Proof
	if req.Proof != nil {
		normalized := normalizeProof(req.Proof)
		if normalized.Type != "" || normalized.Ref != "" || normalized.Note != "" {
			if verr := validateProof(&normalized); verr != nil {
				WriteError(w, r, verr)
				return
			}
			proof = normalized
		}
	}
	current, err := s.Requirements.GetByID(r.Context(), subjectID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Scope.TenantID != scope.TenantID {
		WriteError(w, r, ErrNotFound())
		return
	}
	// Authorize against the loaded requirement's own scope before reading any
	// pinned configuration or writing an acceptance record. AuthorizeObject
	// checks visibility and action permission first and validates the requested
	// scope only for a readable object, so a hidden object with a non-covering
	// requested scope returns 404 and records a denied audit like a missing one.
	if s.authz == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermAcceptanceCreate, scope, requirementResourceMeta(current)); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if current.HandoverLockID != "" {
		WriteError(w, r, requirementLockedError())
		return
	}
	if isClosedRequirementState(current.State) {
		WriteError(w, r, ErrInvalidEdge("requirement is closed and cannot open an acceptance stage"))
		return
	}
	cfg, tplErr := s.loadPinnedConfig(r.Context(), current)
	if tplErr != nil {
		WriteError(w, r, tplErr)
		return
	}
	rec, buildErr := s.buildAcceptance(r.Context(), ident, current, cfg, req, proof)
	if buildErr != nil {
		WriteError(w, r, buildErr)
		return
	}
	result, createErr := s.Acceptances.Create(r.Context(), rec, identityActorKind(ident), ident.ActorID(), s.now())
	if createErr != nil {
		WriteError(w, r, createErr)
		return
	}
	extra := map[string]any{
		"event_id":          result.Event.ID,
		"event_type":        result.Event.Type,
		"fallback_source":   result.Record.Source,
		"decision_source":   acceptanceDecisionSource(result.Record.Kind),
		"assignee_count":    len(result.Record.Assignees),
		"previous_round":    result.Record.PreviousAcceptanceID,
		"template_rev":      result.Record.TemplateRev,
		"baseline_no":       result.Record.BaselineNo,
		"evidence_required": result.Record.EvidenceRequired,
	}
	s.auditAcceptance(r.Context(), ident, "acceptance.create", result.Record, "success", "", extra)
	WriteData(w, r, http.StatusCreated, result.Record.View(), s.allowedActions(r.Context(), ident, result.Record))
}

func (s *AcceptanceService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Acceptances.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(), s.allowedActions(r.Context(), ident, rec))
}

func normalizeAcceptanceView(raw string) (string, *Error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return AcceptanceViewAll, nil
	case "pending":
		return AcceptanceViewPending, nil
	case "to_me", "todo", "mine":
		return AcceptanceViewToMe, nil
	case "submitted", "initiated", "created":
		return AcceptanceViewSubmitted, nil
	default:
		return "", ErrInvalidField("view", "view must be all, pending, to_me or submitted")
	}
}

func validAcceptanceStatus(status string) bool {
	switch status {
	case AcceptanceResultPending, AcceptanceResultPassed, AcceptanceResultReturned, AcceptanceResultRejected, AcceptanceResultExempt:
		return true
	}
	return false
}

func validAcceptanceKind(kind string) bool {
	switch kind {
	case AcceptanceKindStage, AcceptanceKindFinal, AcceptanceKindUserFinal:
		return true
	}
	return false
}

func (s *AcceptanceService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	view, viewErr := normalizeAcceptanceView(q.Get("view"))
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	filter := AcceptanceFilter{View: view, ActorID: ident.ActorID()}
	statusRaw := strings.TrimSpace(q.Get("status"))
	if statusRaw == "" {
		statusRaw = strings.TrimSpace(q.Get("state"))
	}
	if statusRaw == "" {
		statusRaw = strings.TrimSpace(q.Get("result"))
	}
	if statusRaw != "" {
		for _, part := range strings.Split(statusRaw, ",") {
			status := strings.TrimSpace(part)
			if status == "" {
				continue
			}
			if !validAcceptanceStatus(status) {
				WriteError(w, r, ErrInvalidField("status", "status must be pending, passed, returned, rejected or exempt"))
				return
			}
			filter.Statuses = append(filter.Statuses, status)
		}
	}
	kindRaw := strings.TrimSpace(q.Get("kind"))
	if kindRaw == "" {
		kindRaw = strings.TrimSpace(q.Get("acceptance_kind"))
	}
	if kindRaw != "" {
		for _, part := range strings.Split(kindRaw, ",") {
			kind := strings.TrimSpace(part)
			if kind == "" {
				continue
			}
			if !validAcceptanceKind(kind) {
				WriteError(w, r, ErrInvalidField("kind", "kind must be stage_acceptance, final_acceptance or user_final"))
				return
			}
			filter.Kinds = append(filter.Kinds, kind)
		}
	}
	if raw := strings.TrimSpace(q.Get("subject_kind")); raw != "" {
		if raw != AcceptanceSubjectRequirement {
			WriteError(w, r, ErrInvalidField("subject_kind", "subject_kind must be requirement"))
			return
		}
		filter.SubjectKind = raw
	}
	subjectID := strings.TrimSpace(q.Get("subject_id"))
	if subjectID == "" {
		subjectID = strings.TrimSpace(q.Get("requirement_id"))
	}
	if subjectID != "" {
		if !ValidUUID(subjectID) || strings.ToLower(subjectID) != subjectID {
			WriteError(w, r, ErrInvalidField("subject_id", "subject_id must be a canonical UUID"))
			return
		}
		filter.SubjectID = subjectID
	}
	if key := strings.TrimSpace(q.Get("key")); key != "" {
		if !configSlugRe.MatchString(key) {
			WriteError(w, r, ErrInvalidField("key", "key must match ^[a-z][a-z0-9_-]{0,63}$"))
			return
		}
		filter.Key = key
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Acceptances.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type listItem struct {
		key  string
		view AcceptanceView
	}
	items := make([]listItem, 0, len(records))
	for _, rec := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermAcceptanceRead, rec.Scope, acceptanceResourceMeta(rec)); authErr != nil {
				continue
			}
		}
		key := rec.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z")
		items = append(items, listItem{key: key, view: rec.View()})
	}
	start := 0
	for start < len(items) && page.AfterKey != "" {
		it := items[start]
		if it.key > page.AfterKey || (it.key == page.AfterKey && it.view.ID >= page.AfterID) {
			start++
			continue
		}
		break
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(items) {
		nextCursor = EncodeCursor(r, items[end-1].key, items[end-1].view.ID)
	} else {
		end = len(items)
	}
	views := make([]AcceptanceView, 0, end-start)
	for _, it := range items[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

func (s *AcceptanceService) handleDecide(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req acceptanceDecideRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	current, err := s.Acceptances.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Rev != meta.Rev {
		WriteError(w, r, ErrRevConflict(""))
		return
	}
	reason := req.Reason
	if strings.TrimSpace(reason) == "" {
		reason = req.Opinion
	}
	now := s.now()
	in := AcceptanceDecisionInput{
		TenantID:     current.Scope.TenantID,
		SubjectID:    current.SubjectID,
		AcceptanceID: current.ID,
		ExpectedRev:  meta.Rev,
		ActorID:      identityActorIDForDecision(ident),
		ActorKind:    identityActorKind(ident),
		Result:       req.Result,
		Reason:       reason,
		Proof:        req.Proof,
		Now:          now,
	}
	// Pre-validate on the loaded record so assignee, human-only, result and
	// evidence denials are audited and returned before touching the store.
	if _, planErr := planAcceptanceDecision(current, in); planErr != nil {
		if planErr.Code == CodeDenied || planErr.Code == CodeHumanRequired {
			s.auditAcceptance(r.Context(), ident, "acceptance.decide", current, "denied", planErr.Code, map[string]any{
				"requested_result": strings.ToLower(strings.TrimSpace(req.Result)),
				"reason_present":   strings.TrimSpace(reason) != "",
			})
		}
		WriteError(w, r, planErr)
		return
	}
	if strings.TrimSpace(current.Kind) == AcceptanceKindUserFinal {
		cfg, cfgErr := s.loadTemplateConfig(r.Context(), current.TemplateID)
		if cfgErr != nil {
			WriteError(w, r, cfgErr)
			return
		}
		if orderErr := s.validateAcceptanceOrder(r.Context(), current.Scope, current.SubjectID, cfg, current.Kind); orderErr != nil {
			WriteError(w, r, orderErr)
			return
		}
	}
	result, decideErr := s.Acceptances.Decide(r.Context(), in)
	if decideErr != nil {
		WriteError(w, r, decideErr)
		return
	}
	extra := map[string]any{
		"event_id":          result.Event.ID,
		"event_type":        result.Event.Type,
		"result":            result.Record.Status,
		"actual_acceptor":   result.Record.DecidedBy,
		"fallback_source":   result.Record.Source,
		"decision_source":   acceptanceDecisionSource(result.Record.Kind),
		"reason_present":    strings.TrimSpace(result.Record.Reason) != "",
		"proof_present":     proofPointer(result.Record.Proof) != nil,
		"return_to":         result.Record.ReturnTo,
		"returned_to":       result.Plan.ReturnedTo,
		"previous_round":    result.Record.PreviousAcceptanceID,
		"template_rev":      result.Record.TemplateRev,
		"baseline_no":       result.Record.BaselineNo,
		"evidence_required": result.Record.EvidenceRequired,
		"round":             result.Record.Round,
	}
	s.auditAcceptance(r.Context(), ident, "acceptance.decide", result.Record, "success", "", extra)
	view := result.Record.View()
	decision := AcceptanceDecisionView{
		Acceptance:           view,
		ID:                   result.Record.ID,
		Scope:                result.Record.Scope,
		Rev:                  result.Record.Rev,
		AcceptanceID:         result.Record.ID,
		Subject:              AcceptanceSubjectRef{Kind: result.Record.SubjectKind, ID: result.Record.SubjectID},
		Key:                  result.Record.Key,
		Name:                 result.Record.Name,
		Kind:                 result.Record.Kind,
		Round:                result.Record.Round,
		Status:               result.Record.Status,
		Result:               result.Record.Status,
		ActualAcceptor:       result.Record.DecidedBy,
		DecidedBy:            result.Record.DecidedBy,
		Source:               result.Record.Source,
		FallbackSource:       result.Record.Source,
		DecisionSource:       acceptanceDecisionSource(result.Record.Kind),
		Assignee:             result.Record.View().Assignee,
		Assignees:            append([]string(nil), result.Record.Assignees...),
		EvidenceRequired:     result.Record.EvidenceRequired,
		ReturnTo:             result.Record.ReturnTo,
		ReturnedTo:           result.Plan.ReturnedTo,
		Reason:               result.Record.Reason,
		Opinion:              result.Record.Reason,
		Proof:                proofPointer(result.Record.Proof),
		TemplateID:           result.Record.TemplateID,
		TemplateVersion:      result.Record.TemplateVersion,
		TemplateRev:          result.Record.TemplateRev,
		BaselineID:           result.Record.BaselineID,
		BaselineNo:           result.Record.BaselineNo,
		PreviousAcceptanceID: result.Record.PreviousAcceptanceID,
		EventID:              result.Event.ID,
	}
	WriteData(w, r, http.StatusOK, decision, s.allowedActions(r.Context(), ident, result.Record))
}

func identityActorIDForDecision(ident Identity) string {
	if ident.IsAgent() {
		return ident.ActorID()
	}
	return strings.ToLower(strings.TrimSpace(ident.UserID))
}
