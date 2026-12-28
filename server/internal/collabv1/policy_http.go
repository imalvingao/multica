package collabv1

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
)

var policyNoActions = []string{}

// loadPolicyMeta is the resource loader for policy admin item routes.
func (rt *Router) loadPolicyMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	policy, aerr := rt.policy.store.GetPolicy(ctx, rawID)
	if aerr != nil {
		return nil, aerr
	}
	if aerr := policy.Scope.Validate(); aerr != nil {
		return nil, ErrInternal()
	}
	return &ResourceMeta{
		ID:             policy.ID,
		Kind:           "policy",
		Subtype:        "policy",
		Scope:          policy.Scope,
		State:          "active",
		Rev:            policy.Rev,
		AllowedActions: policyNoActions,
	}, nil
}

func (rt *Router) RegisterPolicyRoutes() {
	rt.RegisterEndpoint(http.MethodGet, "/policies", nil, nil, rt.handleListPolicies)
	rt.RegisterEndpoint(http.MethodPost, "/policies", nil, func() any { return &PolicyCreateRequest{} }, rt.handleCreatePolicy)
	rt.RegisterEndpoint(http.MethodPatch, "/policies/{id}", rt.loadPolicyMeta, func() any { return &PolicyPatchRequest{} }, rt.handlePatchPolicy)
	rt.RegisterEndpoint(http.MethodDelete, "/policies/{id}", rt.loadPolicyMeta, nil, rt.handleDeletePolicy)
}

func (rt *Router) handleListPolicies(w http.ResponseWriter, r *http.Request) {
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
	query := PolicyListQuery{
		Action:      r.URL.Query().Get("action"),
		SubjectKind: r.URL.Query().Get("subject_kind"),
		SubjectID:   r.URL.Query().Get("subject_id"),
	}
	items, next, aerr := rt.policy.ListPolicies(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleCreatePolicy(w http.ResponseWriter, r *http.Request) {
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
	var req PolicyCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.policy.CreatePolicy(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, policyNoActions)
}

func (rt *Router) handlePatchPolicy(w http.ResponseWriter, r *http.Request) {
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
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req PolicyPatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	policyID := chi.URLParam(r, "id")
	view, aerr := rt.policy.UpdatePolicy(r.Context(), id, scope, policyID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, policyNoActions)
}

func (rt *Router) handleDeletePolicy(w http.ResponseWriter, r *http.Request) {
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
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	policyID := chi.URLParam(r, "id")
	view, aerr := rt.policy.DeletePolicy(r.Context(), id, scope, policyID, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, policyNoActions)
}
