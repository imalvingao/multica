package audit

import "context"

type ctxKey int

const (
	ctxKeyActorType ctxKey = iota
	ctxKeyActorID
)

// WithActor stamps the audit actor onto a context so services called from a
// handler can record who performed an action without threading parameters.
func WithActor(ctx context.Context, actorType, actorID string) context.Context {
	ctx = context.WithValue(ctx, ctxKeyActorType, actorType)
	if actorID != "" {
		ctx = context.WithValue(ctx, ctxKeyActorID, actorID)
	}
	return ctx
}

// ActorTypeFromContext returns the stamped actor type, defaulting to system.
func ActorTypeFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(ctxKeyActorType).(string); ok && v != "" {
		return v
	}
	return "system"
}

// ActorIDFromContext returns the stamped actor id, or empty when system.
func ActorIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyActorID).(string)
	return v
}
