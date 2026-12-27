package handler

import (
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collab/notice"
	"github.com/multica-ai/multica/server/internal/collab/trace"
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
	auditSink := collabv1.NewDBAuditSink(h.DB)
	eventStore := trace.NewPGEventStore(h.DB, h.TxStarter)
	traceSvc := trace.NewService(
		eventStore,
		trace.NewPGRelationStore(h.DB),
		trace.NewPGAuditQuery(h.DB),
		auditSink,
		nil,
	)
	traceSvc.Now = time.Now
	traceSvc.Tx = h.TxStarter
	noticeSvc := notice.NewService(notice.NewPGStore(h.DB), eventStore, h.CollabV1.Authorizer(), auditSink)
	noticeSvc.Now = time.Now
	// Subscriber handles both regular and failure events inside the event
	// transaction, writing the consumer marker and all recipient outbox rows
	// atomically with the immutable event.
	traceSvc.Subscriber = noticeSvc
	h.CollabNoticeWorker = noticeSvc
	trace.RegisterHandlers(h.CollabV1, traceSvc)
	notice.RegisterHandlers(h.CollabV1, noticeSvc)
}
