package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// GateRoleResolver resolves the eligible human checkers for one stage gate
// role. PeopleService implements it on the shared T-04a resolution pipeline
// and checks every candidate against gate.vote (human only).
type GateRoleResolver interface {
	ResolveGateCheckers(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, stage, role string) (ResolveView, *Error)
}

// GateDeps bundles the stores required by the stage gate routes.
type GateDeps struct {
	Gates        GateStore
	Requirements RequirementStore
	Templates    TemplateStore
	People       GateRoleResolver
	Audit        AuditSink
}

// GateService implements stage gate submission, listing, detail and voting
// endpoints over the contract middleware.
type GateService struct {
	Gates        GateStore
	Requirements RequirementStore
	Templates    TemplateStore
	People       GateRoleResolver
	Audit        AuditSink
	Now          func() time.Time
	authz        *Authorizer
}

func NewGateService(deps GateDeps) *GateService {
	return &GateService{
		Gates:        deps.Gates,
		Requirements: deps.Requirements,
		Templates:    deps.Templates,
		People:       deps.People,
		Audit:        deps.Audit,
		Now:          time.Now,
	}
}

func (s *GateService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// RegisterGateRoutes mounts the slice-11 stage gate routes on the router.
func RegisterGateRoutes(rt *Router, deps GateDeps) *GateService {
	if rt == nil {
		panic("collabv1: router is required for gate routes")
	}
	if deps.Gates == nil || deps.Requirements == nil || deps.Templates == nil {
		panic("collabv1: gate stores are required")
	}
	svc := NewGateService(deps)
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
	loader := gateLoader(deps.Gates)
	rt.RegisterEndpoint(http.MethodGet, "/gates", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/gates", nil, func() any { return &gateCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/gates/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPost, "/gates/{id}/vote", loader, func() any { return &gateVoteRequest{} }, svc.handleVote)
	rt.RegisterEndpoint(http.MethodPost, "/gates/{id}/reopen", loader, func() any { return &gateReopenRequest{} }, svc.handleReopen)
	if mem, ok := deps.Gates.(*MemoryGateStore); ok && mem.Requirements == nil {
		mem.Requirements = deps.Requirements
	}
	return svc
}

type gateCreateRequest struct {
	Scope                *Scope         `json:"scope"`
	Subject              GateSubjectRef `json:"subject"`
	Stage                string         `json:"stage"`
	Proof                *Proof         `json:"proof,omitempty"`
	ActualExecutorUserID string         `json:"actual_executor_user_id,omitempty"`
}

type gateReopenRequest struct {
	Proof                *Proof `json:"proof,omitempty"`
	ActualExecutorUserID string `json:"actual_executor_user_id,omitempty"`
}

func (r *gateCreateRequest) RequestScope() *Scope { return r.Scope }

type gateVoteRequest struct {
	Result   string `json:"result"`
	Reason   string `json:"reason,omitempty"`
	ReturnTo string `json:"return_to,omitempty"`
	Proof    *Proof `json:"proof,omitempty"`
}

func gateResourceMeta(rec GateRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "gate",
		Subtype: "gate",
		Scope:   rec.Scope,
		State:   rec.Status,
		Rev:     rec.Rev,
	}
}

func gateLoader(store GateStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return gateResourceMeta(rec), nil
	}
}

// HasPendingGate implements the requirement EX-16 gate guard: close/archive
// transitions are rejected with 409 GATE_PENDING while a required stage gate
// is still in flight.
func (s *GateService) HasPendingGate(ctx context.Context, tenantID, requirementID string) (bool, *Error) {
	if s == nil || s.Gates == nil {
		return false, nil
	}
	return s.Gates.HasPending(ctx, tenantID, requirementID)
}

// CheckRequirementGateGuard implements EX-16 for close/archive paths. It
// blocks when any gate is in flight or when a requirement that has entered
// the workflow is missing an effective passed/exempt result for an enabled
// required stage gate. A requirement still in its template initial state with
// no gate rounds may be closed or archived early.
func (s *GateService) CheckRequirementGateGuard(ctx context.Context, req RequirementRecord, cfg TemplateConfig) *Error {
	if s == nil || s.Gates == nil {
		return nil
	}
	requiredStages := make([]string, 0, len(cfg.Gates))
	seen := map[string]bool{}
	for _, gate := range cfg.Gates {
		if !gateDefEnabled(gate) {
			continue
		}
		stage := strings.TrimSpace(gate.Stage)
		if stage == "" || seen[stage] {
			continue
		}
		seen[stage] = true
		requiredStages = append(requiredStages, stage)
	}
	if len(requiredStages) == 0 {
		return nil
	}
	records, err := s.Gates.List(ctx, req.Scope.TenantID, req.Scope, GateFilter{
		SubjectKind: GateSubjectRequirement,
		SubjectID:   req.ID,
	})
	if err != nil {
		return err
	}
	for _, rec := range records {
		if gateIsActive(rec.Status) {
			return ErrGatePending("requirement cannot be closed while a stage gate check is pending")
		}
	}
	if len(records) == 0 {
		st := findStateDef(cfg, req.State)
		notEntered := req.State == "" || (st != nil && st.Initial) || (st != nil && st.Terminal) || isClosedRequirementState(req.State)
		if notEntered {
			return nil
		}
	}
	latestByStage := map[string]GateRecord{}
	for _, rec := range records {
		if current, ok := latestByStage[rec.Stage]; !ok || rec.Round > current.Round {
			latestByStage[rec.Stage] = rec
		}
	}
	for _, stage := range requiredStages {
		latest, ok := latestByStage[stage]
		if !ok {
			return ErrGatePending(fmt.Sprintf("required stage gate %q has no effective passed/exempt result", stage))
		}
		if latest.Status != GateStatusPassed && latest.Status != GateStatusExempt {
			return ErrGatePending(fmt.Sprintf("required stage gate %q has no effective passed/exempt result (status %s)", stage, latest.Status))
		}
	}
	return nil
}

func (s *GateService) auditGate(ctx context.Context, ident Identity, action string, rec GateRecord, result, code string, extra map[string]any) {
	if s == nil || s.Audit == nil || rec.ID == "" {
		return
	}
	metadata := map[string]any{
		"scope_kind":              string(rec.Scope.Kind),
		"gate_id":                 rec.ID,
		"subject_kind":            rec.SubjectKind,
		"subject_id":              rec.SubjectID,
		"stage":                   rec.Stage,
		"round":                   rec.Round,
		"template_id":             rec.TemplateID,
		"template_rev":            rec.TemplateRev,
		"status":                  rec.Status,
		"source":                  rec.Source,
		"exempt":                  rec.Status == GateStatusExempt || rec.Source == GateSourceExempt,
		"actual_executor_user_id": rec.ActualExecutor,
		"rev":                     rec.Rev,
		"checker_count":           len(rec.Roster.Users),
		"roster_role_cnt":         len(rec.Roster.Roles),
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
		TargetType:  "gate",
		TargetID:    rec.ID,
		Result:      result,
		RequestID:   traceFromContext(ctx),
		Metadata:    metadata,
	})
}

func (s *GateService) allowedActions(ctx context.Context, ident Identity, rec GateRecord) []string {
	actions := []string{}
	if rec.Status == GateStatusPaused {
		if s != nil && s.authz != nil {
			if _, err := s.authz.AuthorizeObject(ctx, ident, PermGateCreate, rec.Scope, gateResourceMeta(rec)); err == nil {
				actions = append(actions, "reopen")
			}
		}
		return actions
	}
	if !gateIsActive(rec.Status) {
		return actions
	}
	if !ident.IsHuman() {
		return actions
	}
	if s != nil && s.authz != nil {
		if _, err := s.authz.AuthorizeObject(ctx, ident, PermGateVote, rec.Scope, gateResourceMeta(rec)); err != nil {
			return actions
		}
	}
	if GateCheckerEligible(rec, ident.ActorID()) {
		actions = append(actions, "vote")
	}
	return actions
}

func (s *GateService) invalidRosterCheckers(ctx context.Context, rec GateRecord) ([]string, *Error) {
	if s == nil || s.authz == nil || len(rec.Roster.Users) == 0 {
		if len(rec.Roster.Users) == 0 && gateIsActive(rec.Status) {
			return []string{}, nil
		}
		return nil, nil
	}
	invalid := make([]string, 0)
	for _, user := range rec.Roster.Users {
		allowed, aerr := s.authz.CandidateAllowed(ctx, rec.Scope.TenantID, user, PermGateVote, rec.Scope)
		if aerr != nil {
			return nil, aerr
		}
		if !allowed {
			invalid = append(invalid, user)
		}
	}
	return invalid, nil
}

// refreshActiveGate pauses an active gate when a frozen checker no longer
// holds the human gate.vote permission. Old votes remain immutable history and
// an explicit reopen creates the next round with a freshly resolved roster.
func (s *GateService) refreshActiveGate(ctx context.Context, ident Identity, rec GateRecord) (GateRecord, *Error) {
	if !gateIsActive(rec.Status) || s == nil || s.authz == nil {
		return rec, nil
	}
	invalid, invErr := s.invalidRosterCheckers(ctx, rec)
	if invErr != nil {
		return rec, invErr
	}
	if len(invalid) == 0 && len(rec.Roster.Users) > 0 {
		return rec, nil
	}
	paused, perr := s.Gates.Pause(ctx, GatePauseInput{
		TenantID:        rec.Scope.TenantID,
		SubjectID:       rec.SubjectID,
		GateID:          rec.ID,
		ExpectedRev:     rec.Rev,
		ActorID:         ident.ActorID(),
		ActorKind:       identityActorKind(ident),
		InvalidCheckers: invalid,
		Now:             s.now(),
	})
	if perr != nil {
		if perr.Code == CodeRevConflict {
			fresh, getErr := s.Gates.GetByID(ctx, rec.ID)
			if getErr != nil {
				return rec, getErr
			}
			return fresh, nil
		}
		return rec, perr
	}
	s.auditGate(ctx, ident, "gate.pause", paused.Record, "success", "", map[string]any{
		"event_id":         paused.Event.ID,
		"invalid_checkers": invalid,
		"source":           GateSourceVotes,
	})
	return paused.Record, nil
}

func gateSubmittedByUser(ident Identity) string {
	raw := strings.TrimSpace(ident.UserID)
	if ident.IsAgent() {
		raw = strings.TrimSpace(ident.EffectiveUserID)
	}
	raw = strings.ToLower(raw)
	if !ValidUUID(raw) {
		return ""
	}
	return raw
}

func gateSubmissionExecutor(ident Identity, raw, fallback string) (string, *Error) {
	raw = strings.TrimSpace(raw)
	if ident.IsAgent() {
		if raw == "" {
			raw = strings.TrimSpace(fallback)
		}
		if raw == "" {
			return "", nil
		}
		canonical := strings.ToLower(raw)
		if !ValidUUID(canonical) || raw != canonical {
			return "", ErrInvalidField("actual_executor_user_id", "actual_executor_user_id must be a canonical UUID")
		}
		return canonical, nil
	}
	human := strings.ToLower(strings.TrimSpace(ident.UserID))
	if raw != "" {
		canonical := strings.ToLower(raw)
		if !ValidUUID(canonical) || raw != canonical {
			return "", ErrInvalidField("actual_executor_user_id", "actual_executor_user_id must be a canonical UUID")
		}
		if canonical != human {
			return "", ErrInvalidField("actual_executor_user_id", "actual_executor_user_id is only valid for agent submissions")
		}
	}
	if !ValidUUID(human) {
		return "", ErrInvalidField("", "submitter user id is required")
	}
	return human, nil
}

// gateReopenExecutor preserves the paused round's actual-executor attribution
// when an explicit reopen creates the next round. The reopening actor is
// recorded separately as creator/audit actor and cannot replace the executor.
func gateReopenExecutor(previousActual, raw string) (string, *Error) {
	preserved := strings.ToLower(strings.TrimSpace(previousActual))
	if !ValidUUID(preserved) {
		preserved = ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return preserved, nil
	}
	canonical := strings.ToLower(raw)
	if !ValidUUID(canonical) || raw != canonical {
		return "", ErrInvalidField("actual_executor_user_id", "actual_executor_user_id must be a canonical UUID")
	}
	if preserved == "" || canonical != preserved {
		return "", ErrInvalidField("actual_executor_user_id", "actual_executor_user_id cannot change when reopening a paused round")
	}
	return preserved, nil
}

// buildGateSubmission freezes the pinned config, applies evidence validation
// before exemption, resolves each role group independently, and verifies that
// separation of duties does not make the countersign impossible. When
// preserveExecutor is true (explicit reopen), fallbackExecutor is retained as
// the actual executor and rawExecutor may only repeat that same value.
func (s *GateService) buildGateSubmission(ctx context.Context, ident Identity, current RequirementRecord, cfg TemplateConfig, stage string, proof Proof, rawExecutor, fallbackExecutor string, preserveExecutor bool) (GateRecord, *Error) {
	gateDef := findGateDef(cfg, stage)
	if gateDef == nil {
		return GateRecord{}, ErrInvalidEdge(fmt.Sprintf("stage %q is not configured as a stage gate in the pinned template", stage))
	}
	if !gateDefEnabled(*gateDef) {
		return GateRecord{}, ErrInvalidEdge(fmt.Sprintf("stage gate %q is disabled in the pinned template", stage))
	}
	snapshot := gateSnapshotFromConfig(*gateDef, cfg)
	if snapshot.EvidenceRequired && proofPointer(proof) == nil {
		return GateRecord{}, ErrEvidenceRequired("evidence is required for this stage gate")
	}
	var actualExecutor string
	var aerr *Error
	if preserveExecutor {
		actualExecutor, aerr = gateReopenExecutor(fallbackExecutor, rawExecutor)
	} else {
		actualExecutor, aerr = gateSubmissionExecutor(ident, rawExecutor, fallbackExecutor)
	}
	if aerr != nil {
		return GateRecord{}, aerr
	}
	rec := GateRecord{
		Scope:            current.Scope,
		SubjectKind:      GateSubjectRequirement,
		SubjectID:        current.ID,
		Stage:            snapshot.Stage,
		TemplateID:       current.TemplateID,
		TemplateVersion:  current.TemplateVersion,
		TemplateRev:      current.TemplateRev,
		CreatedByKind:    identityActorKind(ident),
		SubmittedByUser:  gateSubmittedByUser(ident),
		ActualExecutor:   actualExecutor,
		RequirementState: current.State,
		Snapshot:         snapshot,
		Proof:            proof,
	}
	if snapshot.AllowExempt {
		rec.Status = GateStatusExempt
		rec.Source = GateSourceExempt
		rec.Basis = GateExemptBasisTemplate
		rec.Roster = GateRoster{Roles: []GateRosterRole{}, Users: []string{}}
		rec.DecidedBy = ""
		rec.DecidedAt = nil
		return rec, nil
	}
	if len(snapshot.Roles) == 0 {
		return GateRecord{}, ErrRoleUnmapped("角色未分配：stage gate has no configured check roles")
	}
	if s.People == nil {
		return GateRecord{}, ErrInternal()
	}
	roster := GateRoster{Roles: []GateRosterRole{}, Users: []string{}}
	for _, role := range snapshot.Roles {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		view, rerr := s.People.ResolveGateCheckers(ctx, ident, current.Scope, current, snapshot.Stage, role)
		if rerr != nil {
			return GateRecord{}, rerr
		}
		if view.Exempt {
			return GateRecord{}, ErrInvalidEdge("stage gate resolution does not support per-role exemption; 仅支持整道阶段门显式免检查")
		}
		if len(view.Users) == 0 {
			return GateRecord{}, ErrRoleUnmapped(fmt.Sprintf("角色未分配：role %q has no eligible checker", role))
		}
		roster.Roles = append(roster.Roles, GateRosterRole{
			Role:      role,
			Users:     append([]string(nil), view.Users...),
			Source:    view.Source,
			Mode:      snapshot.CountersignMode,
			PolicyRev: view.PolicyRev,
		})
	}
	roster = normalizeGateRoster(roster)
	if len(roster.Users) == 0 {
		return GateRecord{}, ErrRoleUnmapped("角色未分配：stage gate resolved no eligible checker")
	}
	if satisfErr := gateRosterSatisfiable(snapshot, roster, actualExecutor); satisfErr != nil {
		return GateRecord{}, satisfErr
	}
	rec.Status = GateStatusPending
	rec.Source = GateSourceVotes
	rec.Roster = roster
	return rec, nil
}

func (s *GateService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req gateCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	kind := strings.TrimSpace(req.Subject.Kind)
	if kind == "" {
		WriteError(w, r, ErrInvalidField("subject.kind", "subject.kind is required"))
		return
	}
	if kind != GateSubjectRequirement {
		WriteError(w, r, ErrInvalidField("subject.kind", "subject kind must be requirement"))
		return
	}
	subjectID := strings.TrimSpace(req.Subject.ID)
	if !ValidUUID(subjectID) || strings.ToLower(subjectID) != subjectID {
		WriteError(w, r, ErrInvalidField("subject.id", "subject id must be a canonical UUID"))
		return
	}
	stage := strings.TrimSpace(req.Stage)
	if stage == "" {
		WriteError(w, r, ErrInvalidField("stage", "stage is required"))
		return
	}
	var proof Proof
	if req.Proof != nil {
		normalized := normalizeProof(req.Proof)
		if verr := validateProof(&normalized); verr != nil {
			WriteError(w, r, verr)
			return
		}
		proof = normalized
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
	// Authorize against the loaded requirement's actual scope so a broader or
	// non-covering requested scope cannot bypass object-level visibility or
	// permissions. AuthorizeObject validates the requested scope only after
	// visibility and action permission pass, keeping hidden objects 404.
	if s.authz == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermGateCreate, scope, requirementResourceMeta(current)); authErr != nil {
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
	cfg, tplErr := s.loadPinnedConfig(r.Context(), current)
	if tplErr != nil {
		WriteError(w, r, tplErr)
		return
	}
	if st := findStateDef(cfg, current.State); (st != nil && st.Terminal) || isClosedRequirementState(current.State) {
		WriteError(w, r, ErrInvalidEdge("requirement is closed and cannot open a stage gate"))
		return
	}
	rec, buildErr := s.buildGateSubmission(r.Context(), ident, current, cfg, stage, proof, req.ActualExecutorUserID, "", false)
	if buildErr != nil {
		WriteError(w, r, buildErr)
		return
	}
	result, createErr := s.Gates.Create(r.Context(), rec, identityActorKind(ident), ident.ActorID(), s.now())
	if createErr != nil {
		WriteError(w, r, createErr)
		return
	}
	extra := map[string]any{
		"event_id":                result.Event.ID,
		"event_type":              result.Event.Type,
		"exempt":                  result.Record.Status == GateStatusExempt,
		"exempt_basis":            result.Record.Basis,
		"submitted_kind":          result.Record.CreatedByKind,
		"actual_executor_user_id": result.Record.ActualExecutor,
		"proof_present":           proofPointer(result.Record.Proof) != nil,
		"checker_count":           len(result.Record.Roster.Users),
		"next_stage":              result.Record.NextExecutableStage,
		"previous_gate":           result.Record.PreviousGateID,
		"template_rev":            result.Record.TemplateRev,
	}
	action := "gate.create"
	if result.Record.Status == GateStatusExempt {
		extra["source"] = GateSourceExempt
	}
	s.auditGate(r.Context(), ident, action, result.Record, "success", "", extra)
	WriteData(w, r, http.StatusCreated, result.Record.View(), s.allowedActions(r.Context(), ident, result.Record))
}

func (s *GateService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Gates.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	rec, err = s.refreshActiveGate(r.Context(), ident, rec)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(), s.allowedActions(r.Context(), ident, rec))
}

func (s *GateService) handleReopen(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req gateReopenRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	previous, err := s.Gates.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	previous, err = s.refreshActiveGate(r.Context(), ident, previous)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if previous.Rev != meta.Rev {
		WriteError(w, r, ErrRevConflict(""))
		return
	}
	if previous.Status != GateStatusPaused {
		WriteError(w, r, ErrInvalidEdge("only a paused stage gate can be reopened as a new round"))
		return
	}
	current, err := s.Requirements.GetByID(r.Context(), previous.SubjectID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Scope.TenantID != previous.Scope.TenantID {
		WriteError(w, r, ErrNotFound())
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
	cfg, tplErr := s.loadPinnedConfig(r.Context(), current)
	if tplErr != nil {
		WriteError(w, r, tplErr)
		return
	}
	if st := findStateDef(cfg, current.State); (st != nil && st.Terminal) || isClosedRequirementState(current.State) {
		WriteError(w, r, ErrInvalidEdge("requirement is closed and cannot reopen a stage gate"))
		return
	}
	proof := previous.Proof
	if req.Proof != nil {
		normalized := normalizeProof(req.Proof)
		if verr := validateProof(&normalized); verr != nil {
			WriteError(w, r, verr)
			return
		}
		proof = normalized
	}
	rec, buildErr := s.buildGateSubmission(r.Context(), ident, current, cfg, previous.Stage, proof, req.ActualExecutorUserID, previous.ActualExecutor, true)
	if buildErr != nil {
		WriteError(w, r, buildErr)
		return
	}
	rec.ReopenFromID = previous.ID
	rec.ReopenFromRev = meta.Rev
	result, createErr := s.Gates.Create(r.Context(), rec, identityActorKind(ident), ident.ActorID(), s.now())
	if createErr != nil {
		WriteError(w, r, createErr)
		return
	}
	extra := map[string]any{
		"event_id":                result.Event.ID,
		"event_type":              result.Event.Type,
		"reopened_from":           result.Record.PreviousGateID,
		"reopened_by":             ident.ActorID(),
		"previous_gate":           result.Record.PreviousGateID,
		"submitted_kind":          result.Record.CreatedByKind,
		"actual_executor_user_id": result.Record.ActualExecutor,
		"proof_present":           proofPointer(result.Record.Proof) != nil,
		"checker_count":           len(result.Record.Roster.Users),
		"next_stage":              result.Record.NextExecutableStage,
	}
	s.auditGate(r.Context(), ident, "gate.reopen", result.Record, "success", "", extra)
	WriteData(w, r, http.StatusCreated, result.Record.View(), s.allowedActions(r.Context(), ident, result.Record))
}

func normalizeGateView(raw string) (string, *Error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return GateViewAll, nil
	case "pending":
		return GateViewPending, nil
	case "to_me", "todo", "mine":
		return GateViewToMe, nil
	case "submitted", "initiated", "created":
		return GateViewSubmitted, nil
	default:
		return "", ErrInvalidField("view", "view must be all, pending, to_me or submitted")
	}
}

func validGateStatus(status string) bool {
	switch status {
	case GateStatusPending, GateStatusPartiallyPassed, GateStatusPassed, GateStatusReturned,
		GateStatusRejected, GateStatusExempt, GateStatusPaused, GateStatusSuperseded:
		return true
	}
	return false
}

func (s *GateService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	view, viewErr := normalizeGateView(q.Get("view"))
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	filter := GateFilter{View: view, ActorID: ident.ActorID()}
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			status := strings.TrimSpace(part)
			if status == "" {
				continue
			}
			if !validGateStatus(status) {
				WriteError(w, r, ErrInvalidField("status", "status must be pending, partially_passed, passed, returned, rejected, exempt, paused or superseded"))
				return
			}
			filter.Statuses = append(filter.Statuses, status)
		}
	}
	if raw := strings.TrimSpace(q.Get("subject_kind")); raw != "" {
		if raw != GateSubjectRequirement {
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
	if stage := strings.TrimSpace(q.Get("stage")); stage != "" {
		filter.Stage = stage
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Gates.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type listItem struct {
		key  string
		view GateView
	}
	items := make([]listItem, 0, len(records))
	for _, rec := range records {
		refreshed, refreshErr := s.refreshActiveGate(r.Context(), ident, rec)
		if refreshErr != nil {
			WriteError(w, r, refreshErr)
			return
		}
		rec = refreshed
		if !gateMatchesFilter(rec, filter) {
			continue
		}
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermGateRead, rec.Scope, gateResourceMeta(rec)); authErr != nil {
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
	views := make([]GateView, 0, end-start)
	for _, it := range items[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

func (s *GateService) handleVote(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req gateVoteRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	current, err := s.Gates.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	current, err = s.refreshActiveGate(r.Context(), ident, current)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Status == GateStatusPaused {
		WriteError(w, r, ErrInvalidEdge("stage gate is paused after checker eligibility changed; reopen a new round"))
		return
	}
	if current.Rev != meta.Rev {
		WriteError(w, r, ErrRevConflict(""))
		return
	}
	now := s.now()
	in := GateVoteInput{
		TenantID:    current.Scope.TenantID,
		SubjectID:   current.SubjectID,
		GateID:      current.ID,
		ExpectedRev: meta.Rev,
		ActorID:     ident.ActorID(),
		ActorKind:   identityActorKind(ident),
		Result:      req.Result,
		Reason:      req.Reason,
		ReturnTo:    req.ReturnTo,
		Proof:       req.Proof,
		Now:         now,
	}
	// Pre-validate on the loaded record so roster, separation-of-duties,
	// return-target and sequential-order denials are audited and returned
	// before touching the store transaction.
	if _, planErr := planGateVote(current, in); planErr != nil {
		if planErr.Code == CodeDenied || planErr.Code == CodeHumanRequired {
			s.auditGate(r.Context(), ident, "gate.vote", current, "denied", planErr.Code, map[string]any{
				"result":         strings.ToLower(strings.TrimSpace(req.Result)),
				"reason_present": strings.TrimSpace(req.Reason) != "",
				"return_to":      strings.TrimSpace(req.ReturnTo),
			})
		}
		WriteError(w, r, planErr)
		return
	}
	result, voteErr := s.Gates.Vote(r.Context(), in)
	if voteErr != nil {
		WriteError(w, r, voteErr)
		return
	}
	voteView := gateVoteView(result.Vote)
	extra := map[string]any{
		"event_id":                result.Event.ID,
		"event_type":              result.Event.Type,
		"result":                  result.Vote.Result,
		"actual_checker":          result.Vote.UserID,
		"checker_role":            result.Vote.Role,
		"reason_present":          strings.TrimSpace(result.Vote.Reason) != "",
		"proof_present":           proofPointer(result.Vote.Proof) != nil,
		"separation_of_duties":    result.Vote.SeparationOfDuties,
		"sod_override":            result.Vote.SODOverride,
		"sod_override_basis":      result.Vote.SODOverrideBasis,
		"actual_executor_user_id": result.Record.ActualExecutor,
		"superseded_gate_ids":     append([]string(nil), result.SupersededGateIDs...),
		"return_to":               result.Record.ReturnTo,
		"returned_stage":          result.Record.ReturnedStage,
		"next_executable_stage":   result.Record.NextExecutableStage,
	}
	s.auditGate(r.Context(), ident, "gate.vote", result.Record, "success", "", extra)
	gateView := result.Record.View()
	decision := GateDecisionView{
		Gate:                gateView,
		ID:                  result.Record.ID,
		Scope:               result.Record.Scope,
		Rev:                 result.Record.Rev,
		GateID:              result.Record.ID,
		Stage:               result.Record.Stage,
		Round:               result.Record.Round,
		Result:              result.Vote.Result,
		Status:              result.Record.Status,
		ActualChecker:       result.Vote.UserID,
		Source:              GateSourceVotes,
		NextExecutableStage: result.Record.NextExecutableStage,
		ReturnTo:            result.Record.ReturnTo,
		ReturnedStage:       result.Record.ReturnedStage,
		Reason:              result.Vote.Reason,
		Proof:               proofPointer(result.Vote.Proof),
		SeparationOfDuties:  result.Vote.SeparationOfDuties,
		SODOverride:         result.Vote.SODOverride,
		Vote:                voteView,
		SupersededGateIDs:   append([]string(nil), result.SupersededGateIDs...),
		EventID:             result.Event.ID,
	}
	WriteData(w, r, http.StatusOK, decision, s.allowedActions(r.Context(), ident, result.Record))
}

func (s *GateService) loadPinnedConfig(ctx context.Context, rec RequirementRecord) (TemplateConfig, *Error) {
	tpl, err := s.Templates.GetByID(ctx, rec.TemplateID)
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
