package handler

import (
	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// RegisterCollabV1Routes is the single router integration point for the
// collaboration domain contract v0.1. It must run inside the standard
// authenticated REST group so platform credentials, rate limiting and request
// metadata behave like every other authenticated endpoint.
//
// The new domain stays closed in legacy tenant mode (no effective tenant
// context). Implementation slices register their contract endpoints on the
// handle kept on the Handler, so router.go changes once.
func (h *Handler) RegisterCollabV1Routes(r chi.Router) {
	if !tenantSaaSEnabled() {
		return
	}
	h.CollabV1 = collabv1.Mount(r, collabv1.Deps{
		Directory:    collabv1.NewPGDirectory(h.DB),
		Policies:     collabv1.NewMemoryPolicyStore(),
		Idempotency:  collabv1.NewMemoryIdempotencyStore(),
		Audit:        collabv1.NewDBAuditSink(h.DB),
		TenantModeOn: tenantSaaSEnabled,
	})
	collabv1.RegisterTemplateRoutes(h.CollabV1, collabv1.NewPGTemplateStore(h.DB))
	collabv1.RegisterRequirementRoutes(h.CollabV1, collabv1.RequirementDeps{
		Requirements: collabv1.NewPGRequirementStoreWithTx(h.DB, h.TxStarter),
		Templates:    collabv1.NewPGTemplateStore(h.DB),
		Notes:        collabv1.NewPGNoteStore(h.DB),
		Attachments:  collabv1.NewPGAttachmentStore(h.DB),
		Reviews:      collabv1.NewPGReviewStore(h.DB),
	})
}
