package collabv1

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

var peopleNoActions = []string{}

func peopleScope(r *http.Request) (Scope, *Error) {
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		return Scope{}, ErrInternal()
	}
	return scope, nil
}

func peopleIdentity(r *http.Request) (Identity, *Error) {
	id, ok := IdentityFromContext(r.Context())
	if !ok {
		return Identity{}, ErrUnauthenticated("authentication required")
	}
	return id, nil
}

func peopleResourceRev(r *http.Request) (int64, *Error) {
	res, ok := ResourceFromContext(r.Context())
	if !ok || res == nil {
		return 0, ErrInternal()
	}
	return res.Rev, nil
}

func pathUUIDParam(r *http.Request, param, field string) (uuid.UUID, *Error) {
	raw := chi.URLParam(r, param)
	return parseUUIDField(field, raw)
}

func listNextCursor(r *http.Request, nextID string) string {
	if nextID == "" {
		return ""
	}
	return EncodeCursor(r, "id", nextID)
}

// loadOrgMeta is the resource loader for organization item routes.
func (rt *Router) loadOrgMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	orgID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	org, aerr := rt.people.store.GetOrg(ctx, orgID)
	if aerr != nil {
		return nil, aerr
	}
	scope, aerr := recordScope(org.RecordMeta)
	if aerr != nil {
		return nil, aerr
	}
	return &ResourceMeta{
		ID:             org.ID.String(),
		Kind:           "org",
		Scope:          contractScopeFromShared(scope),
		State:          org.State,
		Rev:            org.Rev,
		AllowedActions: peopleNoActions,
	}, nil
}

// loadBindingMeta is the resource loader for binding item routes.
func (rt *Router) loadBindingMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	bindingID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	binding, aerr := rt.people.store.GetBinding(ctx, bindingID)
	if aerr != nil {
		return nil, aerr
	}
	scope, aerr := recordScope(binding.RecordMeta)
	if aerr != nil {
		return nil, aerr
	}
	return &ResourceMeta{
		ID:             binding.ID.String(),
		Kind:           "binding",
		Scope:          contractScopeFromShared(scope),
		State:          binding.State,
		Rev:            binding.Rev,
		AllowedActions: peopleNoActions,
	}, nil
}

// loadNominationMeta is the resource loader for requirement nomination routes.
// The requirement reader is authoritative for scope and existence; the
// resource revision is the current nomination-set revision for the role (0
// when none). A missing reader fails closed.
func (rt *Router) loadNominationMeta(ctx context.Context, r *http.Request, rawID string) (*ResourceMeta, *Error) {
	reqID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	if rt.deps.Requirements == nil {
		return nil, ErrInternal()
	}
	info, aerr := rt.deps.Requirements.LoadRequirement(ctx, reqID)
	if aerr != nil {
		return nil, aerr
	}
	if info.ID != uuid.Nil && info.ID != reqID {
		return nil, ErrInternal()
	}
	if aerr := info.Scope.Validate(); aerr != nil {
		return nil, ErrInternal()
	}
	role := chi.URLParam(r, "role")
	if normalized, roleErr := normalizeRole(role); roleErr == nil {
		role = normalized
	}
	sharedScope, aerr := sharedScopeFromContract(info.Scope)
	if aerr != nil {
		return nil, aerr
	}
	set, aerr := rt.people.store.GetNominationSet(ctx, sharedScope.TenantID, reqID, role)
	if aerr != nil {
		return nil, aerr
	}
	return &ResourceMeta{
		ID:             reqID.String(),
		Kind:           "requirement",
		Subtype:        "requirement",
		Scope:          info.Scope,
		State:          info.State,
		Rev:            set.Rev,
		AllowedActions: peopleNoActions,
	}, nil
}

// RegisterPeopleRoutes mounts the slice-04 people organization, binding and
// resolution endpoints on the Router.
func (rt *Router) RegisterPeopleRoutes() {
	rt.RegisterEndpoint(http.MethodGet, "/orgs", nil, nil, rt.handleListOrgs)
	rt.RegisterEndpoint(http.MethodPost, "/orgs", nil, func() any { return &OrgCreateRequest{} }, rt.handleCreateOrg)
	rt.RegisterEndpoint(http.MethodGet, "/orgs/{id}", rt.loadOrgMeta, nil, rt.handleGetOrg)
	rt.RegisterEndpoint(http.MethodPatch, "/orgs/{id}", rt.loadOrgMeta, func() any { return &OrgPatchRequest{} }, rt.handlePatchOrg)
	rt.RegisterEndpoint(http.MethodDelete, "/orgs/{id}", rt.loadOrgMeta, nil, rt.handleArchiveOrg)
	rt.RegisterEndpoint(http.MethodGet, "/orgs/{id}/members", rt.loadOrgMeta, nil, rt.handleListMembers)
	rt.RegisterEndpoint(http.MethodPost, "/orgs/{id}/members", rt.loadOrgMeta, func() any { return &MemberCreateRequest{} }, rt.handleAddMember)
	rt.RegisterEndpoint(http.MethodPatch, "/orgs/{id}/members/{user_id}", rt.loadOrgMeta, func() any { return &MemberPatchRequest{} }, rt.handlePatchMember)
	rt.RegisterEndpoint(http.MethodDelete, "/orgs/{id}/members/{user_id}", rt.loadOrgMeta, nil, rt.handleDeleteMember)
	rt.RegisterEndpoint(http.MethodGet, "/bindings", nil, nil, rt.handleListBindings)
	rt.RegisterEndpoint(http.MethodPost, "/bindings", nil, func() any { return &BindingCreateRequest{} }, rt.handleCreateBinding)
	rt.RegisterEndpoint(http.MethodGet, "/bindings/{id}", rt.loadBindingMeta, nil, rt.handleGetBinding)
	rt.RegisterEndpoint(http.MethodPatch, "/bindings/{id}", rt.loadBindingMeta, func() any { return &BindingPatchRequest{} }, rt.handlePatchBinding)
	rt.RegisterEndpoint(http.MethodDelete, "/bindings/{id}", rt.loadBindingMeta, nil, rt.handleArchiveBinding)
	rt.RegisterEndpoint(http.MethodPost, "/resolve", nil, func() any { return &ResolveRequest{} }, rt.handleResolve)
	rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}/nominations/{role}", rt.loadNominationMeta, nil, rt.handleGetNominations)
	rt.RegisterEndpoint(http.MethodPut, "/requirements/{id}/nominations/{role}", rt.loadNominationMeta, func() any { return &NominationPutRequest{} }, rt.handlePutNominations)
}

func (rt *Router) handleListOrgs(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	page, aerr := ParsePage(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	items, next, aerr := rt.people.ListOrgs(r.Context(), id, scope, OrgListQuery{State: r.URL.Query().Get("state")}, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleCreateOrg(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req OrgCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.CreateOrg(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, peopleNoActions)
}

func (rt *Router) handleGetOrg(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.GetOrg(r.Context(), id, scope, orgID)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handlePatchOrg(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req OrgPatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.UpdateOrg(r.Context(), id, scope, orgID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleArchiveOrg(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.ArchiveOrg(r.Context(), id, scope, orgID, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleListMembers(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	page, aerr := ParsePage(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	items, next, aerr := rt.people.ListMembers(r.Context(), id, scope, orgID, r.URL.Query().Get("role"), page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleAddMember(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req MemberCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.AddMember(r.Context(), id, scope, orgID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, peopleNoActions)
}

func (rt *Router) handlePatchMember(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	userID, aerr := pathUUIDParam(r, "user_id", "user_id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req MemberPatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.PatchMember(r.Context(), id, scope, orgID, userID, r.URL.Query().Get("role"), req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	orgID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	userID, aerr := pathUUIDParam(r, "user_id", "user_id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.DeleteMember(r.Context(), id, scope, orgID, userID, r.URL.Query().Get("role"), rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleListBindings(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	page, aerr := ParsePage(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	query := BindingListQuery{
		Role:  r.URL.Query().Get("role"),
		Org:   r.URL.Query().Get("org"),
		State: r.URL.Query().Get("state"),
	}
	items, next, aerr := rt.people.ListBindings(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleCreateBinding(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req BindingCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.CreateBinding(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, peopleNoActions)
}

func (rt *Router) handleGetBinding(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	bindingID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.GetBinding(r.Context(), id, scope, bindingID)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handlePatchBinding(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	bindingID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req BindingPatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.UpdateBinding(r.Context(), id, scope, bindingID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleArchiveBinding(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	bindingID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.ArchiveBinding(r.Context(), id, scope, bindingID, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleResolve(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req ResolveRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.people.Resolve(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handleGetNominations(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	reqID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	role := chi.URLParam(r, "role")
	view, aerr := rt.people.GetNominations(r.Context(), id, scope, reqID, role)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}

func (rt *Router) handlePutNominations(w http.ResponseWriter, r *http.Request) {
	id, aerr := peopleIdentity(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	scope, aerr := peopleScope(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	reqID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req NominationPutRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	role := chi.URLParam(r, "role")
	view, aerr := rt.people.PutNominations(r.Context(), id, scope, reqID, role, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, peopleNoActions)
}
