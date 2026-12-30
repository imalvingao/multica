package collabv1

import (
	"bytes"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// RegisterSplitRoutes mounts the split.v1 endpoints under the authenticated
// collaboration router. The paths are additive relative paths of the
// /api/collab/v1 prefix and are intentionally outside the static endpoint
// catalog; every handler enforces identity, scope, permission, idempotency and
// optimistic concurrency explicitly.
func RegisterSplitRoutes(rt *Router, deps SplitDeps) *SplitService {
	if rt == nil {
		panic("collabv1: router is required for split routes")
	}
	svc := NewSplitService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil && deps.Audit == nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil && deps.Now == nil {
			svc.Now = a.Now
		}
	}
	rt.HandleRaw(http.MethodGet, "/split/options", svc.handleOptions)
	rt.HandleRaw(http.MethodPost, "/split/batches", svc.handleCreateBatch)
	rt.HandleRaw(http.MethodGet, "/split/batches/{batchID}", svc.handleGetBatch)
	rt.HandleRaw(http.MethodPut, "/split/batches/{batchID}/tree", svc.handlePutTree)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/generate", svc.handleGenerate)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/cancel", svc.handleCancel)
	rt.HandleRaw(http.MethodPost, "/split/batches/{batchID}/confirm", svc.handleConfirm)
	rt.HandleRaw(http.MethodGet, "/split/trace", svc.handleTrace)
	rt.HandleRaw(http.MethodPost, "/split/events/{eventID}/retry", svc.handleRetryEvent)
	rt.HandleRaw(http.MethodGet, "/templates/{templateID}/split-policy", svc.handleGetPolicy)
	rt.HandleRaw(http.MethodPut, "/templates/{templateID}/split-policy", svc.handlePutPolicy)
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

func splitKey(r *http.Request) string {
	return strings.TrimSpace(r.Header.Get(HeaderIdempotencyKey))
}

func decodeSplitBody(r *http.Request, dst any) *Error {
	limited := io.LimitReader(r.Body, MaxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return ErrInvalidField("", "request body could not be read")
	}
	if len(raw) > MaxBodyBytes {
		return ErrInvalidField("", "request body too large")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return ErrInvalidField("", "request body is required")
	}
	return DecodeStrict(raw, dst)
}

func decodeSplitOptionalBody(r *http.Request, dst any) *Error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBodyBytes+1))
	if err != nil {
		return ErrInvalidField("", "request body could not be read")
	}
	if len(raw) > MaxBodyBytes {
		return ErrInvalidField("", "request body too large")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return DecodeStrict(raw, dst)
}

func splitWriteError(w http.ResponseWriter, r *http.Request, err *Error) {
	WriteError(w, r, err)
}

func (s *SplitService) handleOptions(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	view, err := s.Options(r.Context(), id, q.Get("kind"), q.Get("id"))
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, view, nil)
}

func (s *SplitService) handleCreateBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	var req SplitCreateRequest
	if derr := decodeSplitBody(r, &req); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.CreateBatch(r.Context(), id, splitKey(r), req)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleGetBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	batchID := chi.URLParam(r, "batchID")
	view, err := s.GetBatch(r.Context(), id, batchID)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, view, nil)
}

func (s *SplitService) handlePutTree(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	ifMatch, merr := ParseIfMatch(r)
	if merr != nil {
		splitWriteError(w, r, merr)
		return
	}
	var req SplitTreeRequest
	if derr := decodeSplitBody(r, &req); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.PutTree(r.Context(), id, chi.URLParam(r, "batchID"), splitKey(r), ifMatch, req)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleGenerate(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	var req SplitGenerateRequest
	if derr := decodeSplitBody(r, &req); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.Generate(r.Context(), id, chi.URLParam(r, "batchID"), splitKey(r), req)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	var req SplitCancelRequest
	if derr := decodeSplitOptionalBody(r, &req); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.Cancel(r.Context(), id, chi.URLParam(r, "batchID"), splitKey(r), req)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	ifMatch, merr := ParseIfMatch(r)
	if merr != nil {
		splitWriteError(w, r, merr)
		return
	}
	var req SplitConfirmRequest
	if derr := decodeSplitBody(r, &req); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.Confirm(r.Context(), id, chi.URLParam(r, "batchID"), splitKey(r), ifMatch, req)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleTrace(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := 0
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 {
			splitWriteError(w, r, ErrInvalidField("limit", "limit must be a non-negative integer"))
			return
		}
		limit = v
	}
	view, err := s.Trace(r.Context(), id, q.Get("kind"), q.Get("id"), q.Get("cursor"), limit)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, view, nil)
}

func (s *SplitService) handleRetryEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	view, status, err := s.RetryEvent(r.Context(), id, chi.URLParam(r, "eventID"), splitKey(r))
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}

func (s *SplitService) handleGetPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	view, err := s.GetPolicy(r.Context(), id, chi.URLParam(r, "templateID"))
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, view, nil)
}

func (s *SplitService) handlePutPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	ifMatch, merr := ParseIfMatch(r)
	if merr != nil {
		splitWriteError(w, r, merr)
		return
	}
	var body struct {
		Config SplitPolicyConfig `json:"config"`
	}
	if derr := decodeSplitBody(r, &body); derr != nil {
		splitWriteError(w, r, derr)
		return
	}
	view, status, err := s.PutPolicy(r.Context(), id, chi.URLParam(r, "templateID"), splitKey(r), ifMatch, body.Config)
	if err != nil {
		splitWriteError(w, r, err)
		return
	}
	WriteData(w, r, status, view, nil)
}
