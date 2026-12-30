package collabv1

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

var planningArchivedNoActions = []string{}

// loadIterationMeta is the resource loader for iteration item routes.
func (rt *Router) loadIterationMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	iterID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	iter, aerr := rt.planning.store.GetIteration(ctx, iterID)
	if aerr != nil {
		return nil, aerr
	}
	meta, aerr := iterationMetaFor(iter)
	if aerr != nil {
		return nil, ErrInternal()
	}
	related, aerr := rt.planning.requirementRelatedScopesLenient(ctx, iter.RequirementIDs)
	if aerr != nil {
		return nil, aerr
	}
	meta.RelatedScopes = related
	return meta, nil
}

// loadReleaseMeta is the resource loader for release item routes.
func (rt *Router) loadReleaseMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	relID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	rel, aerr := rt.planning.store.GetRelease(ctx, relID)
	if aerr != nil {
		return nil, aerr
	}
	meta, aerr := releaseMetaFor(rel)
	if aerr != nil {
		return nil, ErrInternal()
	}
	related, aerr := rt.planning.releaseRelatedScopes(ctx, rel)
	if aerr != nil {
		return nil, aerr
	}
	meta.RelatedScopes = related
	return meta, nil
}

func (rt *Router) RegisterPlanningRoutes() {
	rt.RegisterEndpoint(http.MethodGet, "/iterations", nil, nil, rt.handleListIterations)
	rt.RegisterEndpoint(http.MethodPost, "/iterations", nil, func() any { return &IterationCreateRequest{} }, rt.handleCreateIteration)
	rt.RegisterEndpoint(http.MethodGet, "/iterations/{id}", rt.loadIterationMeta, nil, rt.handleGetIteration)
	rt.RegisterEndpoint(http.MethodPatch, "/iterations/{id}", rt.loadIterationMeta, func() any { return &IterationPatchRequest{} }, rt.handlePatchIteration)
	rt.RegisterEndpoint(http.MethodDelete, "/iterations/{id}", rt.loadIterationMeta, nil, rt.handleArchiveIteration)
	rt.RegisterEndpoint(http.MethodPost, "/iterations/{id}/transition", rt.loadIterationMeta, func() any { return &IterationTransitionRequest{} }, rt.handleTransitionIteration)

	rt.RegisterEndpoint(http.MethodGet, "/releases", nil, nil, rt.handleListReleases)
	rt.RegisterEndpoint(http.MethodPost, "/releases", nil, func() any { return &ReleaseCreateRequest{} }, rt.handleCreateRelease)
	rt.RegisterEndpoint(http.MethodGet, "/releases/{id}", rt.loadReleaseMeta, nil, rt.handleGetRelease)
	rt.RegisterEndpoint(http.MethodPatch, "/releases/{id}", rt.loadReleaseMeta, func() any { return &ReleasePatchRequest{} }, rt.handlePatchRelease)
	rt.RegisterEndpoint(http.MethodDelete, "/releases/{id}", rt.loadReleaseMeta, nil, rt.handleArchiveRelease)
	rt.RegisterEndpoint(http.MethodPost, "/releases/{id}/transition", rt.loadReleaseMeta, func() any { return &ReleaseTransitionRequest{} }, rt.handleTransitionRelease)
}

func (rt *Router) handleListIterations(w http.ResponseWriter, r *http.Request) {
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
	query, aerr := ParsePlanningListQuery("iteration", r.URL.Query())
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	items, next, aerr := rt.planning.ListIterations(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleCreateIteration(w http.ResponseWriter, r *http.Request) {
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
	var req IterationCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.CreateIteration(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, iterationAllowedActions(false))
}

func (rt *Router) handleGetIteration(w http.ResponseWriter, r *http.Request) {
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
	iterID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.GetIteration(r.Context(), id, scope, iterID)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}

func (rt *Router) handlePatchIteration(w http.ResponseWriter, r *http.Request) {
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
	iterID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req IterationPatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.PatchIteration(r.Context(), id, scope, iterID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}

func (rt *Router) handleArchiveIteration(w http.ResponseWriter, r *http.Request) {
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
	iterID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.ArchiveIteration(r.Context(), id, scope, iterID, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, planningArchivedNoActions)
}

func (rt *Router) handleTransitionIteration(w http.ResponseWriter, r *http.Request) {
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
	iterID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req IterationTransitionRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.TransitionIteration(r.Context(), id, scope, iterID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}

func (rt *Router) handleListReleases(w http.ResponseWriter, r *http.Request) {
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
	query, aerr := ParsePlanningListQuery("release", r.URL.Query())
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	items, next, aerr := rt.planning.ListReleases(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleCreateRelease(w http.ResponseWriter, r *http.Request) {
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
	var req ReleaseCreateRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.CreateRelease(r.Context(), id, scope, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusCreated, view, releaseAllowedActions(false))
}

func (rt *Router) handleGetRelease(w http.ResponseWriter, r *http.Request) {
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
	relID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.GetRelease(r.Context(), id, scope, relID)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}

func (rt *Router) handlePatchRelease(w http.ResponseWriter, r *http.Request) {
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
	relID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req ReleasePatchRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.PatchRelease(r.Context(), id, scope, relID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}

func (rt *Router) handleArchiveRelease(w http.ResponseWriter, r *http.Request) {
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
	relID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.ArchiveRelease(r.Context(), id, scope, relID, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, planningArchivedNoActions)
}

func (rt *Router) handleTransitionRelease(w http.ResponseWriter, r *http.Request) {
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
	relID, aerr := pathUUIDParam(r, "id", "id")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	rev, aerr := peopleResourceRev(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req ReleaseTransitionRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.planning.TransitionRelease(r.Context(), id, scope, relID, req, rev)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteData(w, r, http.StatusOK, view, AllowedActionsFor(r.Context()))
}
