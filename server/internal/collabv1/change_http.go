package collabv1

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type ChangeDeps struct {
	Requirements RequirementStore
	Baselines    BaselineStore
	Changes      ChangeStore
}

type ChangeService struct {
	Requirements RequirementStore
	Baselines    BaselineStore
	Changes      ChangeStore
	Audit        AuditSink
	Now          func() time.Time
	authz        *Authorizer
}

func NewChangeService(deps ChangeDeps) *ChangeService {
	return &ChangeService{Requirements: deps.Requirements, Baselines: deps.Baselines, Changes: deps.Changes, Audit: NopAuditSink{}, Now: time.Now}
}

func (s *ChangeService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func changeLoader(store ChangeStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		c, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return changeResourceMeta(c), nil
	}
}

func (s *ChangeService) audit(ctx context.Context, r *http.Request, ident Identity, action string, c ChangeRecord, extra map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	md := map[string]any{"scope_kind": string(c.Scope.Kind), "state": c.State, "rev": c.Rev, "requirement_id": c.RequirementID, "from_id": c.FromID, "to_id": c.ToID, "kind": c.Kind}
	for k, v := range extra {
		md[k] = v
	}
	s.Audit.Record(ctx, AuditRecord{OccurredAt: s.now(), TenantID: c.Scope.TenantID, WorkspaceID: c.Scope.WorkspaceID, ProjectID: c.Scope.ProjectID,
		Category: AuditCategoryCollab, Action: action, ActorType: actorType, ActorID: ident.ActorID(), TargetType: "change", TargetID: c.ID,
		Result: "success", RequestID: TraceID(r), Metadata: md})
}

type changeCreateRequest struct {
	Scope         *Scope         `json:"scope"`
	RequirementID string         `json:"requirement_id,omitempty"`
	FromID        string         `json:"from_id"`
	Reason        string         `json:"reason"`
	Delta         map[string]any `json:"delta,omitempty"`
	Impact        map[string]any `json:"impact,omitempty"`
	Kind          string         `json:"kind,omitempty"`
}

func (r *changeCreateRequest) RequestScope() *Scope { return r.Scope }

type changePatchRequest struct {
	Reason *string         `json:"reason,omitempty"`
	Delta  *map[string]any `json:"delta,omitempty"`
	Impact *map[string]any `json:"impact,omitempty"`
	State  *string         `json:"state,omitempty"`
}

type changeDecideRequest struct {
	Result string `json:"result"`
	Proof  *Proof `json:"proof"`
}

type changeDecideResponse struct {
	ChangeView
	BaselineID string `json:"baseline_id,omitempty"`
	EventID    string `json:"event_id,omitempty"`
	No         int64  `json:"no,omitempty"`
}

func normalizeChangeKind(kind string) (string, *Error) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "standard", "normal", "change":
		return "standard", nil
	case "temporary_insertion", "temp_insertion", "insertion":
		return "temporary_insertion", nil
	case "production_hotfix", "hotfix", "prod_hotfix":
		return "production_hotfix", nil
	default:
		return "", ErrInvalidField("kind", "kind must be standard, temporary_insertion, or production_hotfix")
	}
}

func (s *ChangeService) handleList(w http.ResponseWriter, r *http.Request) {
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	qText, hasQ, qErr := ParseQ(r)
	if qErr != nil {
		WriteError(w, r, qErr)
		return
	}
	filter := ChangeFilter{RequirementID: strings.TrimSpace(q.Get("requirement_id")), State: strings.TrimSpace(q.Get("state")), Q: qText, IncludeArchived: q.Get("include_archived") == "true"}
	items, err := s.Changes.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	views := make([]ChangeView, 0, len(items))
	for _, c := range items {
		views = append(views, c.View())
	}
	if !hasQ {
		WriteList(w, r, views, "")
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	type changeListItem struct {
		key  string
		view ChangeView
	}
	listItems := make([]changeListItem, 0, len(items))
	for i, c := range items {
		listItems = append(listItems, changeListItem{key: c.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: views[i]})
	}
	paged, nextCursor := paginateAscending(listItems, func(it changeListItem) string { return it.key }, func(it changeListItem) string { return it.view.ID }, page, r)
	out := make([]ChangeView, 0, len(paged))
	for _, it := range paged {
		out = append(out, it.view)
	}
	WriteList(w, r, out, nextCursor)
}

func (s *ChangeService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req changeCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	fromID := strings.TrimSpace(req.FromID)
	if !ValidUUID(fromID) {
		WriteError(w, r, ErrInvalidField("from_id", "from_id must be a UUID"))
		return
	}
	source, err := s.Baselines.GetByID(r.Context(), fromID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if source.State != "confirmed" {
		WriteError(w, r, ErrInvalidEdge("change requests must start from a confirmed baseline"))
		return
	}
	if !scopeCovers(scope, source.Scope) {
		WriteError(w, r, ErrScopeMismatch("scope must cover the baseline scope"))
		return
	}
	if req.RequirementID != "" && strings.TrimSpace(req.RequirementID) != source.RequirementID {
		WriteError(w, r, ErrScopeMismatch("requirement_id does not match the source baseline"))
		return
	}
	requirement, err := s.Requirements.GetByID(r.Context(), source.RequirementID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if requirement.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if requirement.CurrentBaseline != source.ID {
		WriteError(w, r, ErrInvalidEdge("change requests must start from the current confirmed baseline"))
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		WriteError(w, r, ErrInvalidField("reason", "reason is required"))
		return
	}
	delta, derr := validateBaselineDelta(req.Delta)
	if derr != nil {
		WriteError(w, r, derr)
		return
	}
	impact, ierr := validateImpact(req.Impact)
	if ierr != nil {
		WriteError(w, r, ierr)
		return
	}
	kind, kerr := normalizeChangeKind(req.Kind)
	if kerr != nil {
		WriteError(w, r, kerr)
		return
	}
	rec := ChangeRecord{Scope: source.Scope, RequirementID: source.RequirementID, FromID: source.ID, Kind: kind, Reason: reason, Delta: delta, Impact: impact}
	created, cerr := s.Changes.Create(r.Context(), rec, ident.ActorID(), s.now())
	if cerr != nil {
		WriteError(w, r, cerr)
		return
	}
	s.audit(r.Context(), r, ident, "change.create", created, map[string]any{"from_baseline_id": source.ID})
	WriteData(w, r, http.StatusCreated, created.View(), s.allowedActions(r.Context(), ident, created))
}

func (s *ChangeService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	c, err := s.Changes.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, c.View(), s.allowedActions(r.Context(), ident, c))
}

// allowedActions reports only the actions this caller may actually perform on
// the change request under the same authorization and HumanOnly rules used by
// the write handlers.
func (s *ChangeService) allowedActions(ctx context.Context, ident Identity, c ChangeRecord) []string {
	actions := []string{}
	if s == nil || s.authz == nil || !s.authz.tenantModeEnabled() || ident.PlatformAdmin {
		return actions
	}
	scope := c.Scope
	if scope.TenantID == "" || scope.Validate() != nil || (ident.TenantID != "" && scope.TenantID != ident.TenantID) {
		return actions
	}
	access, err := s.authz.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return actions
	}
	if err := s.authz.checkAccess(ident, scope, access, true); err != nil {
		return actions
	}
	readable, aerr := s.authz.allowed(ctx, ident, access, scope, PermChangeRead)
	if aerr != nil || !readable {
		return actions
	}
	actions = append(actions, "view")
	if c.Archived() {
		return actions
	}
	can := func(perm Permission) bool {
		spec, ok := LookupPermission(perm)
		if !ok {
			return false
		}
		if spec.HumanOnly && !ident.IsHuman() {
			return false
		}
		allowed, err := s.authz.allowed(ctx, ident, access, scope, perm)
		return err == nil && allowed
	}
	if c.State == "draft" || c.State == "assessing" || c.State == "pending_confirm" {
		if can(PermChangeUpdate) {
			actions = append(actions, "update")
		}
		if can(PermChangeArchive) {
			actions = append(actions, "archive")
		}
	}
	if c.State == "pending_confirm" && can(PermChangeDecide) {
		actions = append(actions, "decide")
	}
	return actions
}

func (s *ChangeService) handlePatch(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req changePatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Reason == nil && req.Delta == nil && req.Impact == nil && req.State == nil {
		WriteError(w, r, ErrInvalidField("", "at least one editable field is required"))
		return
	}
	cur, err := s.Changes.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if cur.Archived() {
		WriteError(w, r, ErrInvalidEdge("archived change requests cannot be modified"))
		return
	}
	if cur.State == "confirmed" || cur.State == "rejected" || cur.State == "merged" {
		WriteError(w, r, ErrInvalidEdge("decided change requests cannot be modified"))
		return
	}
	next := cur.clone()
	if req.Reason != nil {
		next.Reason = strings.TrimSpace(*req.Reason)
		if next.Reason == "" {
			WriteError(w, r, ErrInvalidField("reason", "reason must not be blank"))
			return
		}
	}
	if req.Delta != nil {
		delta, derr := validateBaselineDelta(*req.Delta)
		if derr != nil {
			WriteError(w, r, derr)
			return
		}
		next.Delta = delta
	}
	if req.Impact != nil {
		impact, ierr := validateImpact(*req.Impact)
		if ierr != nil {
			WriteError(w, r, ierr)
			return
		}
		next.Impact = impact
	}
	if req.State != nil {
		to := strings.TrimSpace(*req.State)
		if !changeStates[to] || to == "confirmed" || to == "rejected" || to == "merged" {
			WriteError(w, r, ErrInvalidField("state", "state must be draft, assessing, or pending_confirm"))
			return
		}
		if serr := nextChangeState(cur.State, to); serr != nil {
			WriteError(w, r, serr)
			return
		}
		next.State = to
	}
	updated, uerr := s.Changes.Update(r.Context(), cur.Scope.TenantID, cur.ID, meta.Rev, next, ident.ActorID(), s.now())
	if uerr != nil {
		WriteError(w, r, uerr)
		return
	}
	s.audit(r.Context(), r, ident, "change.update", updated, map[string]any{"state_from": cur.State, "state_to": updated.State})
	WriteData(w, r, http.StatusOK, updated.View(), s.allowedActions(r.Context(), ident, updated))
}

func (s *ChangeService) handleArchive(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	cur, err := s.Changes.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	archived, aerr := s.Changes.Archive(r.Context(), cur.Scope.TenantID, cur.ID, meta.Rev, ident.ActorID(), s.now())
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	s.audit(r.Context(), r, ident, "change.archive", archived, map[string]any{"soft_delete": true})
	WriteData(w, r, http.StatusOK, archived.View(), s.allowedActions(r.Context(), ident, archived))
}

func (s *ChangeService) handleDecide(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req changeDecideRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	result, rerr := normalizeChangeResult(req.Result)
	if rerr != nil {
		WriteError(w, r, rerr)
		return
	}
	if perr := validateProof(req.Proof); perr != nil {
		WriteError(w, r, perr)
		return
	}
	cur, err := s.Changes.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if cur.Archived() {
		WriteError(w, r, ErrInvalidEdge("archived change requests cannot be decided"))
		return
	}
	if cur.State != "pending_confirm" {
		WriteError(w, r, ErrInvalidEdge("only pending_confirm change requests can be decided"))
		return
	}
	now := s.now()
	if result == "rejected" {
		rejected, rjerr := s.Changes.Reject(r.Context(), cur.Scope.TenantID, cur.ID, meta.Rev, *req.Proof, ident.ActorID(), now)
		if rjerr != nil {
			WriteError(w, r, rjerr)
			return
		}
		s.audit(r.Context(), r, ident, "change.decide", rejected, map[string]any{"result": "rejected", "baseline_pointer_changed": false})
		WriteData(w, r, http.StatusOK, changeDecideResponse{ChangeView: rejected.View()}, s.allowedActions(r.Context(), ident, rejected))
		return
	}
	if s.Baselines == nil {
		WriteError(w, r, ErrInternal())
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	approved, aerr := s.Baselines.SupersedeForChange(r.Context(), ChangeApproveInput{
		ChangeID: cur.ID, ChangeRev: meta.Rev, ExpectedRev: meta.Rev, RequirementID: cur.RequirementID, SourceBaselineID: cur.FromID,
		Delta: cur.Delta, Impact: cur.Impact, Kind: cur.Kind, Proof: *req.Proof,
		ActorID: ident.ActorID(), ActorType: actorType, TaskID: ident.TaskID, TraceID: TraceID(r), Now: now,
	})
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	updated, gerr := s.Changes.GetByID(r.Context(), cur.ID)
	if gerr != nil {
		WriteError(w, r, gerr)
		return
	}
	s.audit(r.Context(), r, ident, "change.decide", updated, map[string]any{"result": "confirmed", "baseline_id": approved.Baseline.ID, "event_id": approved.EventID, "no": approved.Baseline.No, "baseline_pointer_changed": true})
	WriteData(w, r, http.StatusOK, changeDecideResponse{ChangeView: updated.View(), BaselineID: approved.Baseline.ID, EventID: approved.EventID, No: approved.Baseline.No}, s.allowedActions(r.Context(), ident, updated))
}

func RegisterChangeRoutes(rt *Router, deps ChangeDeps) *ChangeService {
	if rt == nil {
		panic("collabv1: router is required for change routes")
	}
	if deps.Requirements == nil || deps.Baselines == nil || deps.Changes == nil {
		panic("collabv1: change stores are required")
	}
	if memBase, ok := deps.Baselines.(*MemoryBaselineStore); ok {
		if memChanges, ok := deps.Changes.(*MemoryChangeStore); ok {
			memBase.SetChangeStore(memChanges)
		}
	}
	svc := NewChangeService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := changeLoader(deps.Changes)
	rt.RegisterEndpoint(http.MethodGet, "/changes", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/changes", nil, func() any { return &changeCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/changes/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/changes/{id}", loader, func() any { return &changePatchRequest{} }, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodDelete, "/changes/{id}", loader, nil, svc.handleArchive)
	rt.RegisterEndpoint(http.MethodPost, "/changes/{id}/decide", loader, func() any { return &changeDecideRequest{} }, svc.handleDecide)
	return svc
}
