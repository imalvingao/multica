package collabv1

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

func (s *SplitService) handleRetrySplitEvent(w http.ResponseWriter, r *http.Request) {
	id, ok := splitIdentity(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withRoute(r.Context(), http.MethodPost, APIPrefix+"/split/events/{eventID}/retry"))
	var req SplitEventRetryRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	eventID := strings.TrimSpace(chi.URLParam(r, "eventID"))
	view, err := s.RetryEvent(r.Context(), id, eventID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusAccepted, view, []string{})
}
