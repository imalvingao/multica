package collabv1

import (
	"context"
	"net/http"

	"github.com/google/uuid"
)

func syncResourceMeta(rec SyncRecord) *ResourceMeta {
	return &ResourceMeta{
		ID:             rec.EventID.String(),
		Kind:           "sync_record",
		Subtype:        "sync_record",
		Scope:          contractScopeFromShared(rec.Scope),
		State:          rec.Status,
		Rev:            rec.Rev,
		AllowedActions: []string{},
	}
}

// loadSyncRecordMeta is the resource loader for POST /sync/{event}/retry. It
// loads the record globally by event ID; visibility and tenant coverage are
// enforced by the authorizer so missing and cross-tenant ids look equivalent.
func (rt *Router) loadSyncRecordMeta(ctx context.Context, _ *http.Request, rawID string) (*ResourceMeta, *Error) {
	eventID, err := uuid.Parse(rawID)
	if err != nil {
		return nil, ErrNotFound()
	}
	rec, aerr := rt.sync.store.GetSyncRecordByEvent(ctx, eventID)
	if aerr != nil {
		return nil, aerr
	}
	return syncResourceMeta(rec), nil
}

// RegisterSyncRoutes mounts sync status, retry and read-only execution
// projection endpoints. No creation or mutation endpoint exists for the
// execution side: iterations and releases are projected from demand masters
// only.
func (rt *Router) RegisterSyncRoutes() {
	rt.RegisterEndpoint(http.MethodGet, "/sync", nil, nil, rt.handleListSync)
	rt.RegisterEndpoint(http.MethodPost, "/sync/{event}/retry", rt.loadSyncRecordMeta, func() any { return &SyncRetryRequest{} }, rt.handleSyncRetry)
	rt.RegisterEndpoint(http.MethodGet, "/execution/iterations", nil, nil, rt.handleListExecutionIterations)
	rt.RegisterEndpoint(http.MethodGet, "/execution/releases", nil, nil, rt.handleListExecutionReleases)
	rt.RegisterEndpoint(http.MethodPost, "/execution/releases/{id}/merge", rt.loadReleaseMeta, func() any { return &ReleaseMergeRequest{} }, rt.handleReleaseMerge)
}

// syncListResponse is the GET /sync list envelope extended with the caller's
// effective sync permission decisions for the exact request scope. Both keys
// are always present; only these two booleans are exposed.
type syncListResponse struct {
	Items       any             `json:"items"`
	NextCursor  string          `json:"next_cursor"`
	TraceID     string          `json:"trace_id"`
	Permissions SyncPermissions `json:"permissions"`
}

func writeSyncList(w http.ResponseWriter, r *http.Request, items any, nextCursor string, permissions SyncPermissions) {
	if items == nil {
		items = []any{}
	}
	writeJSONBody(w, r, http.StatusOK, syncListResponse{
		Items:       items,
		NextCursor:  nextCursor,
		TraceID:     TraceID(r),
		Permissions: permissions,
	})
}

func (rt *Router) handleListSync(w http.ResponseWriter, r *http.Request) {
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
	query, aerr := ParseSyncListQuery(r.URL.Query())
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	// Re-run the enforcing sync.read scope decision immediately before listing
	// so a revocation or visibility change after the route guard rejects with
	// the original 403/404 semantics and one denial audit record instead of
	// returning records with a misleading snapshot. Once sync.read is allowed,
	// the sync.retry metadata decision is read-only.
	permissions, aerr := rt.authz.AuthorizeEffectiveSyncPermissions(r.Context(), id, scope)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	items, next, aerr := rt.sync.ListSyncRecords(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	writeSyncList(w, r, items, listNextCursor(r, next), permissions)
}

func (rt *Router) handleSyncRetry(w http.ResponseWriter, r *http.Request) {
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
	eventID, aerr := pathUUIDParam(r, "event", "event")
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	var req SyncRetryRequest
	if aerr := DecodeBody(r, &req); aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	expectedRev, aerr := ParseIfMatch(r)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	view, aerr := rt.sync.RetrySyncEvent(r.Context(), id, scope, eventID, expectedRev, req)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	meta := &ResourceMeta{
		ID:      view.EventID,
		Kind:    "sync_record",
		Subtype: "sync_record",
		Scope:   scope,
		State:   SyncStatusPending,
		Rev:     1,
	}
	rt.authz.AuditSuccess(r.Context(), id, PermSyncRetry, meta, map[string]any{
		"event_id":          view.EventID,
		"original_event_id": view.OriginalEventID,
		"reason":            view.Reason,
		"attempt":           view.Attempt,
	})
	WriteData(w, r, http.StatusAccepted, view, []string{})
}

func (rt *Router) handleListExecutionIterations(w http.ResponseWriter, r *http.Request) {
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
	items, next, aerr := rt.sync.ListExecutionIterations(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}

func (rt *Router) handleListExecutionReleases(w http.ResponseWriter, r *http.Request) {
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
	items, next, aerr := rt.sync.ListExecutionReleases(r.Context(), id, scope, query, page)
	if aerr != nil {
		WriteError(w, r, aerr)
		return
	}
	WriteList(w, r, items, listNextCursor(r, next))
}
