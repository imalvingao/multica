package collabv1

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"
)

// TemplateService exposes template configuration CRUD over the contract
// middleware and records configuration audits.
type TemplateService struct {
	Store TemplateStore
	Audit AuditSink
	// Policies optionally validates the template's split policy before it is
	// activated.
	Policies SplitPolicyReader
	Now      func() time.Time
	authz    *Authorizer
}

func NewTemplateService(store TemplateStore) *TemplateService {
	return &TemplateService{Store: store, Audit: NopAuditSink{}, Now: time.Now}
}

func (s *TemplateService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

type templateCreateRequest struct {
	Scope             *Scope            `json:"scope"`
	Type              string            `json:"type"`
	Name              string            `json:"name,omitempty"`
	Fields            []FieldDef        `json:"fields"`
	States            []StateDef        `json:"states"`
	Edges             []EdgeDef         `json:"edges"`
	Gates             []GateDef         `json:"gates"`
	Acceptances       []AcceptanceDef   `json:"acceptances"`
	StoryStateLinkage map[string]string `json:"story_state_linkage,omitempty"`
}

func (r *templateCreateRequest) RequestScope() *Scope { return r.Scope }

type templateDefaultRequest struct {
	Scope *Scope `json:"scope"`
}

func (r *templateDefaultRequest) RequestScope() *Scope { return r.Scope }

type templatePatchRequest struct {
	Name              *string            `json:"name,omitempty"`
	Fields            *[]FieldDef        `json:"fields,omitempty"`
	States            *[]StateDef        `json:"states,omitempty"`
	Edges             *[]EdgeDef         `json:"edges,omitempty"`
	Gates             *[]GateDef         `json:"gates,omitempty"`
	Acceptances       *[]AcceptanceDef   `json:"acceptances,omitempty"`
	StoryStateLinkage *map[string]string `json:"story_state_linkage,omitempty"`
}

// EffectiveTemplateView is one resolved effective template with inheritance
// and override metadata for the requested scope.
type EffectiveTemplateView struct {
	TemplateView
	Inherited   bool               `json:"inherited"`
	SourceScope Scope              `json:"source_scope"`
	Shadowed    []ShadowedTemplate `json:"shadowed"`
}

// allowedActions returns the intersection of the lifecycle-allowed actions for
// the template version state and the caller's effective permissions on the
// template scope. Draft versions may offer update, activate, and archive;
// active versions may offer archive; archived versions are terminal and always
// yield an empty list.
func (s *TemplateService) allowedActions(ctx context.Context, id Identity, rec TemplateRecord) []string {
	actions := []string{}
	if s == nil || s.authz == nil {
		return actions
	}
	if rec.State != TemplateVersionDraft && rec.State != TemplateVersionActive {
		return actions
	}
	a := s.authz
	if !a.tenantModeEnabled() || id.PlatformAdmin {
		return actions
	}
	scope := rec.Scope
	if scope.TenantID == "" || scope.Validate() != nil {
		return actions
	}
	if id.TenantID != "" && scope.TenantID != id.TenantID {
		return actions
	}
	access, err := a.Directory.LoadAccess(ctx, id, scope)
	if err != nil {
		return actions
	}
	if err := a.checkAccess(id, scope, access, true); err != nil {
		return actions
	}
	readable, allowErr := a.allowed(ctx, id, access, scope, PermTemplateRead)
	if allowErr != nil || !readable {
		return actions
	}
	can := func(perm Permission) bool {
		spec, ok := LookupPermission(perm)
		if !ok || (spec.HumanOnly && !id.IsHuman()) {
			return false
		}
		allowed, allowErr := a.allowed(ctx, id, access, scope, perm)
		return allowErr == nil && allowed
	}
	if rec.State == TemplateVersionDraft && can(PermTemplateUpdate) {
		actions = append(actions, "update", "activate")
	}
	if can(PermTemplateArchive) {
		actions = append(actions, "archive")
	}
	return actions
}

// RegisterTemplateRoutes mounts the template configuration endpoints on the
// already-mounted collaboration router.
func RegisterTemplateRoutes(rt *Router, store TemplateStore) *TemplateService {
	if rt == nil {
		panic("collabv1: router is required for template routes")
	}
	if store == nil {
		panic("collabv1: template store is required")
	}
	svc := NewTemplateService(store)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return &ResourceMeta{
			ID:      rec.ID,
			Kind:    "template",
			Subtype: "template",
			Scope:   rec.Scope,
			State:   rec.State,
			Rev:     rec.Rev,
		}, nil
	}
	rt.RegisterEndpoint(http.MethodGet, "/templates", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/templates", nil, func() any { return &templateCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodPost, "/templates/default", nil, func() any { return &templateDefaultRequest{} }, svc.handleSeedDefault)
	rt.RegisterEndpoint(http.MethodGet, "/templates/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/templates/{id}", loader, nil, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodPost, "/templates/{id}/activate", loader, nil, svc.handleActivate)
	rt.RegisterEndpoint(http.MethodDelete, "/templates/{id}", loader, nil, svc.handleArchive)
	rt.RegisterEndpoint(http.MethodPost, "/templates/{id}/archive", loader, nil, svc.handleArchiveActive)
	return svc
}

func (s *TemplateService) auditConfigChange(ctx context.Context, r *http.Request, id Identity, action string, rec TemplateRecord, fromState string) {
	if s == nil || s.Audit == nil {
		return
	}
	actorType := "user"
	if id.IsAgent() {
		actorType = "agent"
	}
	metadata := map[string]any{
		"scope_kind": string(rec.Scope.Kind),
		"type":       rec.Type,
		"version":    rec.Version,
		"state":      rec.State,
		"rev":        rec.Rev,
	}
	if fromState != "" {
		metadata["from_state"] = fromState
		metadata["to_state"] = rec.State
	}
	s.Audit.Record(ctx, AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    rec.Scope.TenantID,
		WorkspaceID: rec.Scope.WorkspaceID,
		ProjectID:   rec.Scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     id.ActorID(),
		TargetType:  "template",
		TargetID:    rec.ID,
		Result:      "success",
		RequestID:   TraceID(r),
		Metadata:    metadata,
	})
}

func validateTemplateIdentity(typ, name string) (string, string, *Error) {
	typ = strings.TrimSpace(typ)
	if !configSlugRe.MatchString(typ) {
		return "", "", ErrInvalidField("type", "type must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = typ
	}
	if len(name) > 200 {
		return "", "", ErrInvalidField("name", "name must be at most 200 characters")
	}
	return typ, name, nil
}

func (s *TemplateService) handleCreate(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req templateCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	typ, name, err := validateTemplateIdentity(req.Type, req.Name)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	cfg := TemplateConfig{
		Fields:            req.Fields,
		States:            req.States,
		Edges:             req.Edges,
		Gates:             req.Gates,
		Acceptances:       req.Acceptances,
		StoryStateLinkage: req.StoryStateLinkage,
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		WriteError(w, r, err)
		return
	}
	rec := TemplateRecord{Scope: scope, Type: typ, Name: name}
	rec.ApplyTemplateConfig(cfg)
	created, err := s.Store.Create(r.Context(), rec, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditConfigChange(r.Context(), r, id, "template.create", created, "")
	WriteData(w, r, http.StatusCreated, created.View(), s.allowedActions(r.Context(), id, created))
}

func (s *TemplateService) handleSeedDefault(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req templateDefaultRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	rec, created, err := SeedDefaultWorkflowTemplate(r.Context(), s.Store, scope, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if created {
		s.auditConfigChange(r.Context(), r, id, "template.create", rec, "")
		WriteData(w, r, http.StatusCreated, rec.View(), s.allowedActions(r.Context(), id, rec))
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(), s.allowedActions(r.Context(), id, rec))
}

func (s *TemplateService) handleGet(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Store.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, rec.View(), s.allowedActions(r.Context(), id, rec))
}

func (s *TemplateService) handlePatch(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req templatePatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Name == nil && req.Fields == nil && req.States == nil && req.Edges == nil && req.Gates == nil && req.Acceptances == nil && req.StoryStateLinkage == nil {
		WriteError(w, r, ErrInvalidField("", "at least one template field must be provided"))
		return
	}
	current, err := s.Store.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.State != TemplateVersionDraft {
		WriteError(w, r, invalidTemplateStateError(current.State, "modified"))
		return
	}
	name := current.Name
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if name == "" || len(name) > 200 {
			WriteError(w, r, ErrInvalidField("name", "name is required and must be at most 200 characters"))
			return
		}
	}
	cfg := current.TemplateConfig()
	if req.Fields != nil {
		cfg.Fields = *req.Fields
	}
	if req.States != nil {
		cfg.States = *req.States
	}
	if req.Edges != nil {
		cfg.Edges = *req.Edges
	}
	if req.Gates != nil {
		cfg.Gates = *req.Gates
	}
	if req.Acceptances != nil {
		cfg.Acceptances = *req.Acceptances
	}
	if req.StoryStateLinkage != nil {
		cfg.StoryStateLinkage = *req.StoryStateLinkage
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		WriteError(w, r, err)
		return
	}
	updated, err := s.Store.UpdateConfig(r.Context(), scope.TenantID, meta.ID, meta.Rev, name, cfg, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditConfigChange(r.Context(), r, id, "template.update", updated, "")
	WriteData(w, r, http.StatusOK, updated.View(), s.allowedActions(r.Context(), id, updated))
}

func (s *TemplateService) handleActivate(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	if err := decodeOptionalEmptyBody(r); err != nil {
		WriteError(w, r, err)
		return
	}
	if meta.State != TemplateVersionDraft {
		WriteError(w, r, invalidTemplateStateError(meta.State, "activated"))
		return
	}
	if s.Policies != nil {
		tpl, terr := s.Store.GetByID(r.Context(), meta.ID)
		if terr != nil {
			WriteError(w, r, terr)
			return
		}
		_, cfg, perr := s.Policies.LatestPolicy(r.Context(), scope.TenantID, meta.ID)
		if perr != nil {
			WriteError(w, r, perr)
			return
		}
		if verr := validateSplitPolicyConfigForTemplate(splitResolvePolicy(cfg), &tpl); verr != nil {
			WriteError(w, r, verr)
			return
		}
	}
	updated, err := s.Store.UpdateState(r.Context(), scope.TenantID, meta.ID, meta.Rev, TemplateVersionDraft, TemplateVersionActive, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditConfigChange(r.Context(), r, id, "template.activate", updated, TemplateVersionDraft)
	WriteData(w, r, http.StatusOK, updated.View(), s.allowedActions(r.Context(), id, updated))
}

func (s *TemplateService) handleArchive(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	if meta.State != TemplateVersionDraft {
		WriteError(w, r, invalidTemplateStateError(meta.State, "archived"))
		return
	}
	updated, err := s.Store.UpdateState(r.Context(), scope.TenantID, meta.ID, meta.Rev, TemplateVersionDraft, TemplateVersionArchived, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditConfigChange(r.Context(), r, id, "template.archive", updated, TemplateVersionDraft)
	WriteData(w, r, http.StatusOK, updated.View(), s.allowedActions(r.Context(), id, updated))
}

func (s *TemplateService) handleArchiveActive(w http.ResponseWriter, r *http.Request) {
	id, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	if err := decodeOptionalEmptyBody(r); err != nil {
		WriteError(w, r, err)
		return
	}
	if meta.State != TemplateVersionActive {
		WriteError(w, r, invalidActiveArchiveStateError(meta.State))
		return
	}
	updated, err := s.Store.UpdateState(r.Context(), scope.TenantID, meta.ID, meta.Rev, TemplateVersionActive, TemplateVersionArchived, id.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	s.auditConfigChange(r.Context(), r, id, "template.archive", updated, TemplateVersionActive)
	WriteData(w, r, http.StatusOK, updated.View(), s.allowedActions(r.Context(), id, updated))
}

func decodeOptionalEmptyBody(r *http.Request) *Error {
	raw, ok := bodyFromContext(r.Context())
	if !ok {
		return nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	return DecodeStrict(trimmed, &struct{}{})
}

func (s *TemplateService) handleList(w http.ResponseWriter, r *http.Request) {
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	view := strings.TrimSpace(q.Get("view"))
	if view == "" {
		view = "effective"
	}
	if view != "effective" && view != "versions" {
		WriteError(w, r, ErrInvalidField("view", "view must be effective or versions"))
		return
	}
	typ := strings.TrimSpace(q.Get("type"))
	if typ != "" && !configSlugRe.MatchString(typ) {
		WriteError(w, r, ErrInvalidField("type", "type must match ^[a-z][a-z0-9_-]{0,63}$"))
		return
	}
	state := strings.TrimSpace(q.Get("state"))
	if state != "" {
		switch state {
		case TemplateVersionDraft, TemplateVersionActive, TemplateVersionArchived:
		default:
			WriteError(w, r, ErrInvalidField("state", "state must be draft, active or archived"))
			return
		}
	}
	if view == "effective" && state != "" {
		WriteError(w, r, ErrInvalidField("state", "state filter is only supported with view=versions"))
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	if view == "versions" {
		s.listVersions(w, r, scope, typ, state, page)
		return
	}
	s.listEffective(w, r, scope, typ, page)
}

func (s *TemplateService) listEffective(w http.ResponseWriter, r *http.Request, scope Scope, typ string, page Page) {
	chain := ScopeChain(scope)
	records, err := s.Store.List(r.Context(), scope.TenantID, chain, typ, []string{TemplateVersionActive})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	resolved := ResolveEffectiveTemplates(scope, records)
	all := make([]EffectiveTemplateView, 0, len(resolved))
	for _, eff := range resolved {
		shadowed := eff.Shadowed
		if shadowed == nil {
			shadowed = []ShadowedTemplate{}
		}
		all = append(all, EffectiveTemplateView{
			TemplateView: eff.Template.View(),
			Inherited:    eff.Inherited,
			SourceScope:  eff.SourceScope,
			Shadowed:     shadowed,
		})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Type < all[j].Type })
	start := 0
	for start < len(all) && page.AfterKey != "" && all[start].Type <= page.AfterKey {
		start++
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(all) {
		end = start + page.Limit
		nextCursor = EncodeCursor(r, all[end-1].Type, all[end-1].ID)
	} else {
		end = len(all)
	}
	items := all[start:end]
	if items == nil {
		items = []EffectiveTemplateView{}
	}
	WriteList(w, r, items, nextCursor)
}

func (s *TemplateService) listVersions(w http.ResponseWriter, r *http.Request, scope Scope, typ, state string, page Page) {
	var states []string
	if state != "" {
		states = []string{state}
	}
	records, err := s.Store.List(r.Context(), scope.TenantID, []Scope{scope}, typ, states)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	sortTemplateRecords(records)
	type versionItem struct {
		key  string
		view TemplateView
	}
	items := make([]versionItem, 0, len(records))
	for _, rec := range records {
		view := rec.View()
		key := fmt.Sprintf("%s\x1f%019d\x1f%s", view.Type, uint64(math.MaxInt64-view.Version), view.ID)
		items = append(items, versionItem{key: key, view: view})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })
	start := 0
	for start < len(items) && page.AfterKey != "" && items[start].key <= page.AfterKey {
		start++
	}
	end := len(items)
	nextCursor := ""
	if start+page.Limit < end {
		end = start + page.Limit
		nextCursor = EncodeCursor(r, items[end-1].key, items[end-1].view.ID)
	}
	views := make([]TemplateView, 0, end-start)
	for _, item := range items[start:end] {
		views = append(views, item.view)
	}
	WriteList(w, r, views, nextCursor)
}
