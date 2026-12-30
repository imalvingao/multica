package collabv1

import (
	"net/http"
	"strings"
)

// RegisterSplitRoutes mounts the split.v1 routes under the authenticated
// collaboration router. B7 ships the read-only options endpoint; B5 adds the draft, generate,
// cancel and confirm write endpoints over the same service and guard. Routes are additive relative paths of /api/collab/v1 and are mounted
// behind the unified identity middleware; every handler enforces permissions,
// validation and the error envelope explicitly.
func RegisterSplitRoutes(rt *Router, deps SplitDeps) *SplitService {
	if rt == nil {
		panic("collabv1: router is required for split routes")
	}
	svc := NewSplitService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.SetAuthorizer(a)
	}
	rt.HandleRaw(http.MethodGet, "/split/options", svc.handleOptions)
	rt.HandleRaw(http.MethodPost, "/split/batches", svc.handleCreateBatch)
	rt.HandleRaw(http.MethodGet, "/split/batches/{batchID}", svc.handleGetBatch)
	rt.HandleRaw(http.MethodPut, "/split/batches/{batchID}/tree", svc.handleReplaceTree)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/generate", svc.handleGenerateBatch)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/cancel", svc.handleCancelBatch)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/confirm", svc.handleConfirmBatch)
	return svc
}

func splitIdentity(w http.ResponseWriter, r *http.Request) (Identity, bool) {
	id, ok := IdentityFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrUnauthenticated("authentication required"))
		return Identity{}, false
	}
	return id, true
}

func (s *SplitService) handleOptions(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	// Raw routes bypass the catalog guard, so attach the concrete route
	// template for denial audit metadata.
	r = r.WithContext(withRoute(r.Context(), r.Method, APIPrefix+"/split/options"))
	q := r.URL.Query()
	kind := strings.TrimSpace(q.Get("kind"))
	sourceID := strings.TrimSpace(q.Get("id"))
	if kind == "" {
		WriteError(w, r, ErrInvalidField("kind", "kind must be requirement, epic or story"))
		return
	}
	if sourceID == "" {
		WriteError(w, r, ErrInvalidField("id", "id must be a UUID"))
		return
	}
	requested := Scope{}
	if q.Get("scope_kind") != "" || q.Get("tenant_id") != "" || q.Get("workspace_id") != "" || q.Get("project_id") != "" {
		var ok bool
		requested, ok = queryRequestedScope(r)
		if !ok {
			WriteError(w, r, ErrInvalidField("scope", "requested scope is invalid"))
			return
		}
	}
	resp, err := s.Options(r.Context(), id, kind, sourceID, requested)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, resp, nil)
}
