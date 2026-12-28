package notice

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

// RegisterHandlers mounts the notice endpoints on the collaboration v1
// router. Both routes are present in the contract endpoint catalog; detail
// lookup uses the same list endpoint with an id query filter because no
// separate detail route exists in contract v0.1.
func RegisterHandlers(rt *collabv1.Router, svc *Service) {
	if rt == nil {
		panic("notice: router is required")
	}
	if svc == nil {
		panic("notice: service is required")
	}
	if a := rt.Authorizer(); a != nil {
		if svc.Authorizer == nil {
			svc.Authorizer = a
		}
		if svc.Audit == nil && a.Audit != nil {
			svc.Audit = a.Audit
		}
	}
	loader := func(ctx context.Context, _ *http.Request, id string) (*collabv1.ResourceMeta, *collabv1.Error) {
		identity, ok := collabv1.IdentityFromContext(ctx)
		if !ok {
			return nil, collabv1.ErrUnauthenticated("authentication required")
		}
		return svc.MetaForNotice(ctx, identity, id)
	}
	rt.RegisterEndpoint(http.MethodGet, "/notices", nil, nil, svc.HandleList)
	rt.RegisterEndpoint(http.MethodPost, "/notices/{id}/read", loader, nil, svc.HandleMarkRead)
}

// HandleList implements GET /notices with optional state, type and id
// filters. The id filter returns a single notice (read-only detail view).
func (s *Service) HandleList(w http.ResponseWriter, r *http.Request) {
	id, ok := collabv1.IdentityFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrUnauthenticated("authentication required"))
		return
	}
	scope, ok := collabv1.ScopeFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrInternal())
		return
	}
	opts, err := parseListOptions(r)
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	page, pageErr := collabv1.PageFromRequest(r)
	if pageErr != nil {
		collabv1.WriteError(w, r, pageErr)
		return
	}
	result, listErr := s.List(r.Context(), id, scope, opts, page, collabv1.TraceID(r))
	if listErr != nil {
		collabv1.WriteError(w, r, listErr)
		return
	}
	next := ""
	if result.HasMore && result.NextSortKey != "" && result.NextID != "" {
		next = collabv1.EncodeCursor(r, result.NextSortKey, result.NextID)
	}
	collabv1.WriteList(w, r, result.Items, next)
}

func parseListOptions(r *http.Request) (ListOptions, *collabv1.Error) {
	q := r.URL.Query()
	var opts ListOptions
	if rawState := strings.TrimSpace(q.Get("state")); rawState != "" {
		state := strings.ToLower(rawState)
		if state != NoticeStateUnread && state != NoticeStateRead {
			return opts, collabv1.ErrInvalidField("state", "state must be unread or read")
		}
		opts.State = state
	}
	if rawID := strings.TrimSpace(q.Get("id")); rawID != "" {
		if !collabv1.ValidUUID(rawID) || !canonicalUUID(rawID) {
			return opts, collabv1.ErrInvalidField("id", "id must be a UUID")
		}
		opts.ID = rawID
	}
	seen := map[string]bool{}
	for _, raw := range q["type"] {
		for _, part := range strings.Split(raw, ",") {
			typ := strings.ToLower(strings.TrimSpace(part))
			if typ == "" {
				continue
			}
			if !IsNoticeType(typ) {
				return opts, collabv1.ErrInvalidField("type", "unknown notice type")
			}
			if !seen[typ] {
				seen[typ] = true
				opts.Types = append(opts.Types, typ)
			}
		}
	}
	return opts, nil
}

// HandleMarkRead implements POST /notices/{id}/read. The guard has already
// loaded the own notice, authorized notice.read on its scope, verified
// Idempotency-Key and If-Match, and applied target permission checks in the
// loader.
func (s *Service) HandleMarkRead(w http.ResponseWriter, r *http.Request) {
	id, ok := collabv1.IdentityFromContext(r.Context())
	if !ok {
		collabv1.WriteError(w, r, collabv1.ErrUnauthenticated("authentication required"))
		return
	}
	meta, ok := collabv1.ResourceFromContext(r.Context())
	if !ok || meta == nil {
		collabv1.WriteError(w, r, collabv1.ErrNotFound())
		return
	}
	if err := decodeOptionalEmptyBody(r); err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	view, err := s.MarkRead(r.Context(), id, meta.ID, meta.Rev, collabv1.TraceID(r))
	if err != nil {
		collabv1.WriteError(w, r, err)
		return
	}
	collabv1.WriteData(w, r, http.StatusOK, view, []string{})
}

func decodeOptionalEmptyBody(r *http.Request) *collabv1.Error {
	if r == nil || r.Body == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, collabv1.MaxBodyBytes+1))
	if err != nil {
		return collabv1.ErrInvalidField("", "request body could not be read")
	}
	if len(data) > collabv1.MaxBodyBytes {
		return collabv1.ErrInvalidField("", "request body too large")
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var empty struct{}
	if decodeErr := collabv1.DecodeStrict(data, &empty); decodeErr != nil {
		return decodeErr
	}
	return nil
}
