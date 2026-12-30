package collabv1

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

func splitWriteHeaders(w http.ResponseWriter, replayed bool) {
	if replayed {
		w.Header().Set(HeaderReplayed, "true")
	}
}

func (s *SplitService) handleCreateBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPost, APIPrefix+"/split/batches"))
	var req SplitBatchCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	batch, status, replayed, err := s.CreateBatch(r.Context(), id, r.Header.Get(HeaderIdempotencyKey), req)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if status == 0 {
		status = http.StatusOK
	}
	splitWriteHeaders(w, replayed)
	WriteData(w, r, status, batch, nil)
}

func (s *SplitService) handleGetBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodGet, APIPrefix+"/split/batches/{batchID}"))
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	batch, err := s.GetBatch(r.Context(), id, batchID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, batch, nil)
}

func (s *SplitService) handleReplaceTree(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPut, APIPrefix+"/split/batches/{batchID}/tree"))
	expectedRev, err := ParseIfMatch(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	var req SplitTreeUpdateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	batch, replayed, err := s.ReplaceTree(r.Context(), id, batchID, r.Header.Get(HeaderIdempotencyKey), expectedRev, req)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	splitWriteHeaders(w, replayed)
	WriteData(w, r, http.StatusOK, batch, nil)
}

func (s *SplitService) handleGenerateBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPost, APIPrefix+"/split/batches/{batchID}/generate"))
	expectedRev, err := ParseIfMatch(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	var req SplitGenerateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	batch, replayed, err := s.GenerateBatch(r.Context(), id, batchID, r.Header.Get(HeaderIdempotencyKey), expectedRev, req)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	splitWriteHeaders(w, replayed)
	WriteData(w, r, http.StatusAccepted, batch, nil)
}

func (s *SplitService) handleCancelBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPost, APIPrefix+"/split/batches/{batchID}/cancel"))
	expectedRev, err := ParseIfMatch(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	var req SplitCancelRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	batch, replayed, err := s.CancelBatch(r.Context(), id, batchID, r.Header.Get(HeaderIdempotencyKey), expectedRev)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	splitWriteHeaders(w, replayed)
	WriteData(w, r, http.StatusOK, batch, nil)
}

func (s *SplitService) handleConfirmBatch(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPost, APIPrefix+"/split/batches/{batchID}/confirm"))
	expectedRev, err := ParseIfMatch(r)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	var req SplitConfirmRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	batchID := strings.TrimSpace(chi.URLParam(r, "batchID"))
	batch, replayed, err := s.ConfirmBatch(r.Context(), id, batchID, r.Header.Get(HeaderIdempotencyKey), expectedRev, req)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	splitWriteHeaders(w, replayed)
	WriteData(w, r, http.StatusOK, batch, nil)
}
