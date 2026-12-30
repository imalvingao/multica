package collabv1

import (
	"context"
	"net/http"
	"strings"
	"time"
)

type BaselineDeps struct {
	Requirements      RequirementStore
	Baselines         BaselineStore
	Reviews           ReviewStore
	Templates         TemplateStore
	ConfirmerResolver BaselineConfirmerResolver
}

type BaselineService struct {
	Requirements      RequirementStore
	Baselines         BaselineStore
	Reviews           ReviewStore
	Templates         TemplateStore
	ConfirmerResolver BaselineConfirmerResolver
	Audit             AuditSink
	Now               func() time.Time
	authz             *Authorizer
}

func NewBaselineService(deps BaselineDeps) *BaselineService {
	return &BaselineService{
		Requirements: deps.Requirements, Baselines: deps.Baselines, Reviews: deps.Reviews,
		Templates: deps.Templates, ConfirmerResolver: deps.ConfirmerResolver,
		Audit: NopAuditSink{}, Now: time.Now,
	}
}

func (s *BaselineService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func baselineLoader(store BaselineStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		b, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return baselineResourceMeta(b), nil
	}
}

func (s *BaselineService) audit(ctx context.Context, r *http.Request, ident Identity, action string, b BaselineRecord, extra map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	md := map[string]any{"scope_kind": string(b.Scope.Kind), "state": b.State, "rev": b.Rev, "requirement_id": b.RequirementID, "no": b.No, "target": b.Target}
	for k, v := range extra {
		md[k] = v
	}
	s.Audit.Record(ctx, AuditRecord{OccurredAt: s.now(), TenantID: b.Scope.TenantID, WorkspaceID: b.Scope.WorkspaceID, ProjectID: b.Scope.ProjectID,
		Category: AuditCategoryCollab, Action: action, ActorType: actorType, ActorID: ident.ActorID(), TargetType: "baseline", TargetID: b.ID,
		Result: "success", RequestID: TraceID(r), Metadata: md})
}

type baselineCreateRequest struct {
	Scope          *Scope         `json:"scope"`
	RequirementID  string         `json:"requirement_id"`
	Snapshot       map[string]any `json:"snapshot,omitempty"`
	Target         string         `json:"target,omitempty"`
	Proof          *Proof         `json:"proof,omitempty"`
	Title          string         `json:"title,omitempty"`
	AcceptanceRefs any            `json:"acceptance_refs,omitempty"`
}

func (r *baselineCreateRequest) RequestScope() *Scope { return r.Scope }

type baselineConfirmRequest struct {
	Proof *Proof `json:"proof"`
}

func scopeCovers(outer, inner Scope) bool {
	if outer.TenantID == "" || outer.TenantID != inner.TenantID {
		return false
	}
	switch outer.Kind {
	case ScopeKindTenant:
		return true
	case ScopeKindWorkspace:
		return inner.Kind != ScopeKindTenant && outer.WorkspaceID == inner.WorkspaceID
	case ScopeKindProject:
		return inner.Kind == ScopeKindProject && outer.WorkspaceID == inner.WorkspaceID && outer.ProjectID == inner.ProjectID
	}
	return false
}

func requirementSnapshotDefaults(req RequirementRecord) map[string]any {
	out := map[string]any{"title": req.Title}
	if req.Priority != "" {
		out["priority"] = req.Priority
	}
	if len(req.Roles) > 0 {
		out["roles"] = req.Roles
	}
	for k, v := range req.Values {
		if v == nil {
			continue
		}
		if canon, ok := baselineAllowedKeys[strings.ToLower(k)]; ok && canon != "acceptance_refs" {
			if _, exists := out[canon]; !exists {
				out[canon] = v
			}
		}
	}
	return out
}

func baselineAcceptanceValue(raw map[string]any) (any, bool) {
	if raw == nil {
		return nil, false
	}
	v, ok := raw["acceptance_refs"]
	return v, ok
}

func (s *BaselineService) handleList(w http.ResponseWriter, r *http.Request) {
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
	items, err := s.Baselines.List(r.Context(), scope.TenantID, scope, BaselineFilter{RequirementID: strings.TrimSpace(q.Get("requirement_id")), State: strings.TrimSpace(q.Get("state")), Q: qText})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	views := make([]BaselineView, 0, len(items))
	for _, b := range items {
		views = append(views, b.View())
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
	type baselineListItem struct {
		key  string
		view BaselineView
	}
	listItems := make([]baselineListItem, 0, len(items))
	for i, b := range items {
		listItems = append(listItems, baselineListItem{key: b.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: views[i]})
	}
	paged, nextCursor := paginateAscending(listItems, func(it baselineListItem) string { return it.key }, func(it baselineListItem) string { return it.view.ID }, page, r)
	out := make([]BaselineView, 0, len(paged))
	for _, it := range paged {
		out = append(out, it.view)
	}
	WriteList(w, r, out, nextCursor)
}

func (s *BaselineService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req baselineCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	reqID := strings.TrimSpace(req.RequirementID)
	if !ValidUUID(reqID) {
		WriteError(w, r, ErrInvalidField("requirement_id", "requirement_id must be a UUID"))
		return
	}
	requirement, err := s.Requirements.GetByID(r.Context(), reqID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if requirement.Archived() {
		WriteError(w, r, requirementArchivedError())
		return
	}
	if !scopeCovers(scope, requirement.Scope) {
		WriteError(w, r, ErrScopeMismatch("scope must cover the requirement scope"))
		return
	}

	_, hasRawAccepts := baselineAcceptanceValue(req.Snapshot)
	snap, verr := validateBaselineSnapshot(req.Snapshot)
	if verr != nil {
		WriteError(w, r, verr)
		return
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		if v, ok := snap["target"].(string); ok {
			target = strings.TrimSpace(v)
		}
	}
	if target == "" {
		if v, ok := requirement.Values["handover_target"].(string); ok {
			target = strings.TrimSpace(v)
		}
	}
	if target == "" {
		if v, ok := requirement.Values["target"].(string); ok {
			target = strings.TrimSpace(v)
		}
	}
	if target == "" {
		WriteError(w, r, ErrInvalidField("target", "baseline target is required"))
		return
	}
	proof := Proof{}
	if req.Proof != nil {
		if perr := validateProof(req.Proof); perr != nil {
			WriteError(w, r, perr)
			return
		}
		proof = *req.Proof
	}
	merged := requirementSnapshotDefaults(requirement)
	for k, v := range snap {
		merged[k] = v
	}
	merged["target"] = target
	title := strings.TrimSpace(req.Title)
	if title == "" {
		if v, ok := merged["title"].(string); ok {
			title = strings.TrimSpace(v)
		}
	}
	if title == "" {
		title = requirement.Title
	}
	merged["title"] = title
	canonicalDraft, cerr := validateBaselineSnapshot(merged)
	if cerr != nil {
		WriteError(w, r, cerr)
		return
	}
	title, _ = canonicalDraft["title"].(string)
	target, _ = canonicalDraft["target"].(string)
	acceptRaw := req.AcceptanceRefs
	if hasRawAccepts {
		acceptRaw = req.Snapshot["acceptance_refs"]
	}
	accepts, aerr := acceptanceRefsValue(acceptRaw)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rec := BaselineRecord{Scope: requirement.Scope, RequirementID: requirement.ID, Title: title, Snapshot: canonicalDraft, Target: target,
		Proof: proof, AcceptanceRefs: accepts}
	created, cerr := s.Baselines.Create(r.Context(), rec, ident.ActorID(), s.now())
	if cerr != nil {
		WriteError(w, r, cerr)
		return
	}
	s.audit(r.Context(), r, ident, "baseline.create", created, map[string]any{"has_proof": proof.Type != ""})
	WriteData(w, r, http.StatusCreated, created.View(), s.allowedActions(r.Context(), ident, created))
}

func (s *BaselineService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	b, err := s.Baselines.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, b.View(), s.allowedActions(r.Context(), ident, b))
}

func (s *BaselineService) handleConfirm(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req baselineConfirmRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if perr := validateProof(req.Proof); perr != nil {
		WriteError(w, r, perr)
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	result, err := s.Baselines.Confirm(r.Context(), BaseConfirmInput{
		BaselineID: meta.ID, ExpectedRev: meta.Rev, Proof: *req.Proof,
		ActorID: ident.ActorID(), ActorType: actorType, TaskID: ident.TaskID,
		TraceID: TraceID(r), Now: s.now(),
	})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	confirmedAt := s.now()
	if result.Baseline.ConfirmedAt != nil {
		confirmedAt = *result.Baseline.ConfirmedAt
	}
	s.audit(r.Context(), r, ident, "baseline.confirm", result.Baseline, map[string]any{"event_id": result.EventID, "seq": result.Seq})
	WriteData(w, r, http.StatusOK, map[string]any{
		"baseline_id": result.Baseline.ID, "requirement_id": result.Baseline.RequirementID, "no": result.Baseline.No,
		"target": result.Baseline.Target, "event_id": result.EventID, "confirmed_at": formatTime(confirmedAt),
	}, []string{"view", "history"})
}

func (s *BaselineService) allowedActions(ctx context.Context, ident Identity, b BaselineRecord) []string {
	actions := []string{}
	if s == nil || s.authz == nil || s.authz.tenantModeEnabled() == false || ident.PlatformAdmin {
		return actions
	}
	scope := b.Scope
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
	readable, aerr := s.authz.allowed(ctx, ident, access, scope, PermBaselineRead)
	if aerr != nil || !readable {
		return actions
	}
	actions = append(actions, "view")
	if b.State == "draft" {
		if can, ok := s.authz.allowed(ctx, ident, access, scope, PermBaselineConfirm); ok == nil && can && ident.IsHuman() {
			if s.canConfirm(ctx, ident, b) {
				actions = append(actions, "confirm")
			}
		}
	}
	if b.State == "confirmed" {
		actions = append(actions, "history")
	}
	return actions
}

// canConfirm runs the same side-effect-free confirmation eligibility, state,
// review and current-pointer evaluation as writes so allowed_actions never
// advertises an action the caller's confirmation request would reject. It does
// not write audit, events, outbox rows or baseline/requirement state.
func (s *BaselineService) canConfirm(ctx context.Context, ident Identity, b BaselineRecord) bool {
	if s == nil || s.Requirements == nil || s.Reviews == nil || s.Templates == nil || !ident.IsHuman() {
		return false
	}
	req, err := s.Requirements.GetByID(ctx, b.RequirementID)
	if err != nil {
		return false
	}
	_, gerr := evaluateBaselineConfirm(ctx, baselineConfirmGovernance{
		reviews: s.Reviews, templates: s.Templates, resolver: s.ConfirmerResolver,
	}, req, b, ident.ActorID(), ident.IsHuman(), false)
	return gerr == nil
}

func RegisterBaselineRoutes(rt *Router, deps BaselineDeps) *BaselineService {
	if rt == nil {
		panic("collabv1: router is required for baseline routes")
	}
	if deps.Requirements == nil || deps.Baselines == nil {
		panic("collabv1: baseline stores are required")
	}
	resolver := deps.ConfirmerResolver
	if resolver == nil {
		resolver = rt.people
	}
	deps.ConfirmerResolver = resolver
	if mem, ok := deps.Baselines.(*MemoryBaselineStore); ok {
		mem.SetGovernance(deps.Reviews, deps.Templates)
		mem.SetConfirmerResolver(resolver)
	}
	if pg, ok := deps.Baselines.(*PGBaselineStore); ok {
		pg.SetConfirmerResolver(resolver)
	}
	svc := NewBaselineService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := baselineLoader(deps.Baselines)
	rt.RegisterEndpoint(http.MethodGet, "/baselines", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/baselines", nil, func() any { return &baselineCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/baselines/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPost, "/baselines/{id}/confirm", loader, func() any { return &baselineConfirmRequest{} }, svc.handleConfirm)
	return svc
}
