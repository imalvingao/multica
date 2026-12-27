package handler

import (
	"time"

	"github.com/go-chi/chi/v5"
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
	// Upstream wiring dependencies:
	//   - Requirements: authoritative requirement reader from the requirement
	//     slice (T-01a). Nil intentionally fails closed, so resolve rejects
	//     until that reader is injected; nomination routes return an internal
	//     error instead of trusting client-supplied requirement data.
	//   - GateConfig: trusted stage-gate config from the template/gate slice.
	//     Nil means no gate is exempt and resolution evaluates gate.vote.
	//   - Policies and Planning use the durable collab tables from the slice-05
	//     migration (collab.policy, collab.iteration, collab.release).
	//     Idempotency remains the shared-foundation in-memory store.
	policyStore := collabv1.NewPGPolicyStore(h.DB)
	requirements := h.CollabV1Requirements
	if requirements == nil {
		requirements = collabv1.NewPGRequirementReader(h.DB)
	}
	h.CollabV1 = collabv1.Mount(r, collabv1.Deps{
		Directory:      collabv1.NewPGDirectory(h.DB),
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    collabv1.NewMemoryIdempotencyStore(),
		Audit:          collabv1.NewDBAuditSink(h.DB),
		People:         collabv1.NewPGPeopleStore(h.DB),
		Planning:       collabv1.NewPGPlanningStore(h.DB),
		GateConfig:     h.CollabV1GateConfig,
		Requirements:   requirements,
		ReleaseContent: h.CollabV1ReleaseContent,
		TenantModeOn:   tenantSaaSEnabled,
	})
	collabv1.RegisterTemplateRoutes(h.CollabV1, collabv1.NewPGTemplateStore(h.DB))
	reqStore := collabv1.NewPGRequirementStoreWithTx(h.DB, h.TxStarter)
	templateStore := collabv1.NewPGTemplateStore(h.DB)
	reviewStore := collabv1.NewPGReviewStore(h.DB)
	baselineStore := collabv1.NewPGBaselineStoreWithTx(h.DB, h.TxStarter)
	changeStore := collabv1.NewPGChangeStoreWithTx(h.DB, h.TxStarter)
	collabv1.RegisterRequirementRoutes(h.CollabV1, collabv1.RequirementDeps{
		Requirements: reqStore,
		Templates:    templateStore,
		Notes:        collabv1.NewPGNoteStore(h.DB),
		Attachments:  collabv1.NewPGAttachmentStore(h.DB),
		Reviews:      reviewStore,
		Baselines:    baselineStore,
	})
	collabv1.RegisterBaselineRoutes(h.CollabV1, collabv1.BaselineDeps{
		Requirements: reqStore,
		Baselines:    baselineStore,
		Reviews:      reviewStore,
		Templates:    templateStore,
	})
	collabv1.RegisterChangeRoutes(h.CollabV1, collabv1.ChangeDeps{Requirements: reqStore, Baselines: baselineStore, Changes: changeStore})
	h.CollabV1.RegisterPeopleRoutes()
	h.CollabV1.RegisterPolicyRoutes()
	h.CollabV1.RegisterPlanningRoutes()

	auditSink := collabv1.NewDBAuditSink(h.DB)
	traceSvc := trace.NewService(
		trace.NewPGEventStore(h.DB, h.TxStarter),
		trace.NewPGRelationStore(h.DB),
		trace.NewPGAuditQuery(h.DB),
		auditSink,
		nil,
	)
	traceSvc.Now = time.Now
	trace.RegisterHandlers(h.CollabV1, traceSvc)
}
