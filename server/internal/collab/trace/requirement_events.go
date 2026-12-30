package trace

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// RequirementEventAdapter implements collabv1.RequirementEventAppender on top
// of the trace service so requirement lifecycle events share the same
// immutable event store, sequence allocation and notice subscriber fan-out as
// every other process event.
type RequirementEventAdapter struct {
	Service *Service
}

// NewRequirementEventAdapter builds the adapter for a configured trace service.
func NewRequirementEventAdapter(svc *Service) *RequirementEventAdapter {
	return &RequirementEventAdapter{Service: svc}
}

// AppendRequirementEventTx appends one requirement lifecycle event and invokes
// the configured transactional subscriber inside tx. The caller owns commit
// and rollback.
func (a *RequirementEventAdapter) AppendRequirementEventTx(ctx context.Context, tx pgx.Tx, ev collabv1.RequirementEvent) (collabv1.RequirementEventReceipt, error) {
	if a == nil || a.Service == nil {
		return collabv1.RequirementEventReceipt{}, fmt.Errorf("trace service is required for requirement events")
	}
	envelope, err := a.Service.AppendEventTx(ctx, tx, requirementEventInput(ev))
	if err != nil {
		return collabv1.RequirementEventReceipt{}, err
	}
	return collabv1.RequirementEventReceipt{EventID: envelope.EventID, Envelope: envelope}, nil
}

// DeliverRequirementEvent runs the subscriber's best-effort post-commit hook.
func (a *RequirementEventAdapter) DeliverRequirementEvent(ctx context.Context, receipt collabv1.RequirementEventReceipt) {
	if a == nil || a.Service == nil {
		return
	}
	if envelope, ok := receipt.Envelope.(EventEnvelope); ok {
		a.Service.DeliverCommitted(ctx, envelope)
	}
}

func requirementEventActor(actor collabv1.EventActor) EventActor {
	if actor.Type == "system" || actor.ID == uuid.Nil {
		return SystemActor()
	}
	id := actor.ID.String()
	if actor.Type == "agent" {
		taskID := ""
		if actor.TaskID != nil {
			taskID = actor.TaskID.String()
		}
		return AgentActor(id, taskID)
	}
	return UserActor(id)
}

func requirementEventInput(ev collabv1.RequirementEvent) EventInput {
	rec := ev.Requirement
	return EventInput{
		TenantID:   rec.Scope.TenantID,
		Scope:      rec.Scope,
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   rec.ID,
		StreamID:   "requirement:" + rec.ID,
		Type:       ev.Type,
		Actor:      requirementEventActor(ev.Actor),
		OccurredAt: ev.OccurredAt,
		TraceID:    ev.TraceID,
		Refs:       collabv1.RequirementEventRefs(ev),
		Payload:    collabv1.RequirementEventPayload(ev),
	}
}
