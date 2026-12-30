package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// HandoverDeps bundles the stores required by the handover routes.
type HandoverDeps struct {
	Handovers    HandoverStore
	Requirements RequirementStore
	Templates    TemplateStore
	Notes        NoteStore
	Audit        AuditSink
	// Events emits the requirement lifecycle transition event when a handover
	// completes and applies its target state.
	Events RequirementEventAppender
}

// HandoverService implements the handover create/list/detail/decision
// endpoints over the contract middleware.
type HandoverService struct {
	Handovers    HandoverStore
	Requirements RequirementStore
	Templates    TemplateStore
	Notes        NoteStore
	Audit        AuditSink
	Events       RequirementEventAppender
	Gates        GatePendingChecker
	Now          func() time.Time
	authz        *Authorizer
}

func NewHandoverService(deps HandoverDeps) *HandoverService {
	svc := &HandoverService{
		Handovers:    deps.Handovers,
		Requirements: deps.Requirements,
		Templates:    deps.Templates,
		Notes:        deps.Notes,
		Audit:        deps.Audit,
		Events:       deps.Events,
		Now:          time.Now,
	}
	bindRequirementEvents(deps.Handovers, deps.Events)
	return svc
}

// SetEvents attaches the requirement lifecycle event appender to the handover
// store so handover completion emits demand.requirement.transitioned in the
// same transaction as the state change.
func (s *HandoverService) SetEvents(appender RequirementEventAppender) {
	if s == nil {
		return
	}
	s.Events = appender
	bindRequirementEvents(s.Handovers, appender)
}

func (s *HandoverService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// RegisterHandoverRoutes mounts the slice-10 handover routes on the router.
func RegisterHandoverRoutes(rt *Router, deps HandoverDeps) *HandoverService {
	if rt == nil {
		panic("collabv1: router is required for handover routes")
	}
	if deps.Handovers == nil || deps.Requirements == nil || deps.Templates == nil {
		panic("collabv1: handover stores are required")
	}
	svc := NewHandoverService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if svc.Audit == nil && a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	if svc.Audit == nil {
		svc.Audit = NopAuditSink{}
	}
	loader := handoverLoader(deps.Handovers)
	rt.RegisterEndpoint(http.MethodGet, "/handovers", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/handovers", nil, func() any { return &handoverCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/handovers/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPost, "/handovers/{id}/decide", loader, func() any { return &handoverDecideRequest{} }, svc.handleDecide)
	return svc
}

type handoverCreateRequest struct {
	Scope     *Scope             `json:"scope"`
	Subject   HandoverSubjectRef `json:"subject"`
	ToState   string             `json:"to_state"`
	Receivers []Receiver         `json:"receivers"`
	Comment   string             `json:"comment,omitempty"`
}

func (r *handoverCreateRequest) RequestScope() *Scope { return r.Scope }

type handoverDecideRequest struct {
	Action string `json:"action"`
	Reason string `json:"reason,omitempty"`
}

func handoverResourceMeta(rec HandoverRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:      rec.ID,
		Kind:    "handover",
		Subtype: "handover",
		Scope:   rec.Scope,
		State:   rec.Status,
		Rev:     rec.Rev,
	}
}

func handoverLoader(store HandoverStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return handoverResourceMeta(rec), nil
	}
}

func identityActorKind(ident Identity) string {
	if ident.IsAgent() {
		return "agent"
	}
	return "user"
}

func (s *HandoverService) auditHandover(ctx context.Context, ident Identity, action string, rec HandoverRecord, extra map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	metadata := map[string]any{
		"scope_kind":   string(rec.Scope.Kind),
		"handover_id":  rec.ID,
		"subject_kind": rec.SubjectKind,
		"subject_id":   rec.SubjectID,
		"source_state": rec.FromState,
		"to_state":     rec.ToState,
		"status":       rec.Status,
		"rev":          rec.Rev,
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
		TargetType:  "handover",
		TargetID:    rec.ID,
		Result:      "success",
		RequestID:   traceFromContext(ctx),
		Metadata:    metadata,
	})
}

// handoverAllowedActions computes the caller-specific actions for a handover.
func (s *HandoverService) allowedActions(ctx context.Context, ident Identity, rec HandoverRecord) []string {
	actions := []string{}
	if !handoverActive(rec.Status) {
		return actions
	}
	if s != nil && s.authz != nil {
		if _, err := s.authz.AuthorizeObject(ctx, ident, PermHandoverDecide, rec.Scope, handoverResourceMeta(rec)); err != nil {
			return actions
		}
	}
	actorKind := identityActorKind(ident)
	actorID := ident.ActorID()
	if handoverInitiatorMatches(rec, actorKind, actorID) {
		actions = append(actions, "remind", "revoke")
	}
	for _, r := range rec.Recipients {
		if r.Kind == actorKind && r.IDRef == actorID && r.Decision == HandoverRecipientPending {
			actions = append(actions, "accept", "reject")
			break
		}
	}
	return actions
}

func (s *HandoverService) createFromPrepared(ctx context.Context, ident Identity, current RequirementRecord, candidate RequirementRecord, edge EdgeDef, receivers []Receiver, comment string, guard RequirementWriteGuard) (HandoverCreateResult, *Error) {
	actorKind := identityActorKind(ident)
	recipients := make([]HandoverRecipientRecord, 0, len(receivers))
	for _, r := range receivers {
		recipients = append(recipients, HandoverRecipientRecord{Kind: r.Kind, IDRef: r.ID})
	}
	rec := HandoverRecord{
		Scope:       current.Scope,
		SubjectKind: "requirement",
		SubjectID:   current.ID,
		FromState:   current.State,
		ToState:     edge.To,
		Comment:     strings.TrimSpace(comment),
		Candidate:   HandoverCandidate{Title: candidate.Title, Owner: candidate.Owner, Priority: candidate.Priority, Values: cloneValues(candidate.Values)},
		Recipients:  recipients,
		SubjectRev:  current.Rev,
	}
	result, err := s.createHandover(ctx, rec, actorKind, ident.ActorID(), s.now(), guard, current)
	if err != nil {
		return HandoverCreateResult{}, err
	}
	extra := map[string]any{
		"event_id":        result.Event.ID,
		"receiver_count":  len(result.Record.Recipients),
		"comment_present": strings.TrimSpace(result.Record.Comment) != "",
	}
	s.auditHandover(ctx, ident, "handover.create", result.Record, extra)
	return result, nil
}

// handoverCreateGuardedStore is implemented by handover stores that run the
// requirement write guard inside the same transaction and requirement row lock
// that creates the handover. Stores without it fall back to a pre-transaction
// check in HandoverService, which does not close the concurrent gate-open window.
type handoverCreateGuardedStore interface {
	CreateWithGuard(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time, guard RequirementWriteGuard) (HandoverCreateResult, *Error)
}

type handoverDecideGuardedStore interface {
	DecideWithGuard(ctx context.Context, in HandoverDecisionInput, guard RequirementWriteGuard) (HandoverDecisionResult, *Error)
}

func (s *HandoverService) createHandover(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time, guard RequirementWriteGuard, current RequirementRecord) (HandoverCreateResult, *Error) {
	if guarded, ok := s.Handovers.(handoverCreateGuardedStore); ok {
		return guarded.CreateWithGuard(ctx, rec, actorKind, actorID, now, guard)
	}
	if guard != nil {
		if guardErr := guard(ctx, current); guardErr != nil {
			return HandoverCreateResult{}, guardErr
		}
	}
	return s.Handovers.Create(ctx, rec, actorKind, actorID, now)
}

func (s *HandoverService) decideHandover(ctx context.Context, in HandoverDecisionInput, guard RequirementWriteGuard, current RequirementRecord) (HandoverDecisionResult, *Error) {
	if guarded, ok := s.Handovers.(handoverDecideGuardedStore); ok {
		return guarded.DecideWithGuard(ctx, in, guard)
	}
	if guard != nil {
		if guardErr := guard(ctx, current); guardErr != nil {
			return HandoverDecisionResult{}, guardErr
		}
	}
	return s.Handovers.Decide(ctx, in)
}

// CreateFromTransition is called by the requirement transition handler when
// the pinned template marks the edge as handover_required.
func (s *HandoverService) CreateFromTransition(ctx context.Context, ident Identity, current RequirementRecord, candidate RequirementRecord, edge EdgeDef, receivers []Receiver, comment string) (HandoverCreateResult, *Error) {
	if s == nil {
		return HandoverCreateResult{}, ErrInvalidEdge("handover flow is not configured")
	}
	cfg, err := s.loadPinnedConfig(ctx, current)
	if err != nil {
		return HandoverCreateResult{}, err
	}
	return s.createFromPrepared(ctx, ident, current, candidate, edge, receivers, comment, s.handoverGateGuard(cfg, edge.To))
}

// CreateFromTransitionWithGuard is the transition-handler entry point that
// reuses the already-loaded pinned config's requirement write guard.
func (s *HandoverService) CreateFromTransitionWithGuard(ctx context.Context, ident Identity, current RequirementRecord, candidate RequirementRecord, edge EdgeDef, receivers []Receiver, comment string, guard RequirementWriteGuard) (HandoverCreateResult, *Error) {
	if s == nil {
		return HandoverCreateResult{}, ErrInvalidEdge("handover flow is not configured")
	}
	return s.createFromPrepared(ctx, ident, current, candidate, edge, receivers, comment, guard)
}

func (s *HandoverService) handoverGateGuard(cfg TemplateConfig, to string) RequirementWriteGuard {
	if s == nil || s.Gates == nil {
		return nil
	}
	target := findStateDef(cfg, to)
	if target == nil || (!target.Terminal && !isClosedRequirementState(to)) {
		return nil
	}
	return func(ctx context.Context, rec RequirementRecord) *Error {
		return s.Gates.CheckRequirementGateGuard(ctx, rec, cfg)
	}
}

func (s *HandoverService) checkHandoverGateGuard(ctx context.Context, rec RequirementRecord, to string, cfg TemplateConfig) *Error {
	guard := s.handoverGateGuard(cfg, to)
	if guard == nil {
		return nil
	}
	return guard(ctx, rec)
}

func (s *HandoverService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req handoverCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	kind := strings.TrimSpace(req.Subject.Kind)
	if kind != "requirement" {
		WriteError(w, r, ErrInvalidField("subject.kind", "subject kind must be requirement"))
		return
	}
	subjectID := strings.TrimSpace(req.Subject.ID)
	if !ValidUUID(subjectID) || strings.ToLower(subjectID) != subjectID {
		WriteError(w, r, ErrInvalidField("subject.id", "subject id must be a canonical UUID"))
		return
	}
	to := strings.TrimSpace(req.ToState)
	if to == "" {
		WriteError(w, r, ErrInvalidField("to_state", "to_state is required"))
		return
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
	if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermHandoverCreate, scope, requirementResourceMeta(current)); authErr != nil {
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
	prep, prepErr := prepareRequirementTransition(cfg, current, to, req.Comment, nil, receiverList(req.Receivers))
	if prepErr != nil {
		WriteError(w, r, prepErr)
		return
	}
	if !prep.Edge.HandoverRequired {
		WriteError(w, r, ErrInvalidEdge(fmt.Sprintf("transition from %q to %q does not require a handover", current.State, to)))
		return
	}
	if ts := findStateDef(cfg, to); ts != nil && ts.BaselineConfirmed {
		WriteError(w, r, ErrInvalidEdge(fmt.Sprintf("transition from %q to %q enters the baseline_confirmed state and requires the baseline confirmation flow", current.State, to)))
		return
	}
	createGuard := s.handoverGateGuard(cfg, prep.Edge.To)
	if createGuard != nil {
		if guardErr := createGuard(r.Context(), current); guardErr != nil {
			WriteError(w, r, guardErr)
			return
		}
	}
	result, createErr := s.createFromPrepared(r.Context(), ident, current, prep.Candidate, prep.Edge, prep.Receivers, prep.Comment, createGuard)
	if createErr != nil {
		WriteError(w, r, createErr)
		return
	}
	WriteData(w, r, http.StatusCreated, result.Record.View(), s.allowedActions(r.Context(), ident, result.Record))
}

func (s *HandoverService) loadPinnedConfig(ctx context.Context, rec RequirementRecord) (TemplateConfig, *Error) {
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

func (s *HandoverService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Handovers.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(), s.allowedActions(r.Context(), ident, rec))
}

func normalizeHandoverViewFilter(raw string) (string, *Error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return HandoverViewAll, nil
	case "pending", "to_me", "todo":
		return HandoverViewPending, nil
	case "initiated", "created", "mine":
		return HandoverViewInitiated, nil
	default:
		return "", ErrInvalidField("view", "view must be all, pending or initiated")
	}
}

func validHandoverStatus(status string) bool {
	switch status {
	case HandoverStatusPending, HandoverStatusPartiallyAccepted, HandoverStatusAccepted, HandoverStatusRejected, HandoverStatusRevoked:
		return true
	}
	return false
}

func (s *HandoverService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	view, viewErr := normalizeHandoverViewFilter(q.Get("view"))
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	filter := HandoverFilter{
		View:      view,
		ActorKind: identityActorKind(ident),
		ActorID:   ident.ActorID(),
	}
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		for _, part := range strings.Split(raw, ",") {
			status := strings.TrimSpace(part)
			if status == "" {
				continue
			}
			if !validHandoverStatus(status) {
				WriteError(w, r, ErrInvalidField("status", "status must be pending, partially_accepted, accepted, rejected or revoked"))
				return
			}
			filter.Statuses = append(filter.Statuses, status)
		}
	}
	if raw := strings.TrimSpace(q.Get("subject_kind")); raw != "" {
		if raw != "requirement" && raw != "epic" && raw != "story" {
			WriteError(w, r, ErrInvalidField("subject_kind", "subject_kind must be requirement, epic or story"))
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
	if raw := strings.TrimSpace(q.Get("active")); raw != "" {
		switch raw {
		case "true":
			v := true
			filter.Active = &v
		case "false":
			v := false
			filter.Active = &v
		default:
			WriteError(w, r, ErrInvalidField("active", "active must be true or false"))
			return
		}
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Handovers.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type listItem struct {
		key  string
		view HandoverView
	}
	items := make([]listItem, 0, len(records))
	for _, rec := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermHandoverRead, rec.Scope, handoverResourceMeta(rec)); authErr != nil {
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
	views := make([]HandoverView, 0, end-start)
	for _, it := range items[start:end] {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

func (s *HandoverService) handleDecide(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req handoverDecideRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	current, err := s.Handovers.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Rev != meta.Rev {
		WriteError(w, r, ErrRevConflict(""))
		return
	}
	now := s.now()
	in := HandoverDecisionInput{
		TenantID:    current.Scope.TenantID,
		HandoverID:  current.ID,
		ExpectedRev: meta.Rev,
		Action:      req.Action,
		ActorKind:   identityActorKind(ident),
		ActorID:     ident.ActorID(),
		ActorTaskID: ident.TaskID,
		Reason:      req.Reason,
		Now:         now,
	}
	// Pre-validate on the loaded record so permission and rate-limit failures
	// return the same errors before touching the store transaction.
	plan, planErr := planHandoverDecision(current, in)
	if planErr != nil {
		WriteError(w, r, planErr)
		return
	}
	var decideGuard RequirementWriteGuard
	var guardRequirement RequirementRecord
	if plan.Action == HandoverActionAccept && plan.Complete {
		reqRec, reqErr := s.Requirements.GetByID(r.Context(), current.SubjectID)
		if reqErr != nil {
			WriteError(w, r, reqErr)
			return
		}
		guardRequirement = reqRec
		cfg, tplErr := s.loadPinnedConfig(r.Context(), reqRec)
		if tplErr != nil {
			WriteError(w, r, tplErr)
			return
		}
		decideGuard = s.handoverGateGuard(cfg, current.ToState)
	}
	result, decideErr := s.decideHandover(r.Context(), in, decideGuard, guardRequirement)
	if decideErr != nil {
		WriteError(w, r, decideErr)
		return
	}
	extra := map[string]any{
		"decision_action": result.Action,
		"event_id":        result.Event.ID,
		"reason_present":  strings.TrimSpace(req.Reason) != "",
		"remaining_count": len(result.Record.remainingReceivers()),
		"remind_count":    result.Record.RemindCount,
	}
	s.auditHandover(r.Context(), ident, "handover."+result.Action, result.Record, extra)
	view := HandoverDecisionView{
		ID:                 result.Record.ID,
		Scope:              result.Record.Scope,
		Rev:                result.Record.Rev,
		Status:             result.Record.Status,
		SourceState:        result.Record.FromState,
		ToState:            result.Record.ToState,
		RemainingReceivers: result.Record.remainingReceivers(),
		Receivers:          result.Record.View().Receivers,
		Action:             result.Action,
		DecidedBy:          result.DecidedBy,
		DecidedAt:          formatTime(result.DecidedAt),
		EventID:            result.Event.ID,
		CloseReason:        result.Record.CloseReason,
		RemindCount:        result.Record.RemindCount,
	}
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, result.Record))
}

// SortedStatuses is a small helper keeping deterministic status lists for
// callers that aggregate filters.
func SortedStatuses(statuses []string) []string {
	out := append([]string(nil), statuses...)
	sort.Strings(out)
	return out
}
