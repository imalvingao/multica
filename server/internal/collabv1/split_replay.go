package collabv1

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// Split confirmation outbox replay (ARC-MUL-372 §3.5 item 4). The confirm
// transaction writes the split.confirmed event and its split.confirm outbox
// row atomically; this consumer acknowledges delivery exactly once by event
// ID, takes over expired leases, retries at 1/5/20 seconds and marks the
// outbox dead with a failure notification after the retry budget is spent.
// Manual replay only requeues the original event ID and never creates objects.
const (
	SplitReplayConsumer       = "split.confirm"
	SplitReplaySchemaVersion  = "v0.1"
	SplitReplayStatusQueued   = "queued"
	SplitReplayErrorCode      = "SPLIT_REPLAY_FAILED"
	SplitReplayEventConfirmed = "split.confirmed"

	SplitReplayMaxAttempts   = 4
	SplitReplayDefaultLease  = 30 * time.Second
	SplitReplayPollInterval  = 2 * time.Second
	SplitReplayFailureReason = "split confirmation delivery failed after retries"
)

// SplitReplayRetryDelays is the §3.5 retry sequence. Attempt 1 schedules +1s,
// attempt 2 +5s, attempt 3 +20s; attempt 4 exhausts the budget and marks dead.
var SplitReplayRetryDelays = []time.Duration{1 * time.Second, 5 * time.Second, 20 * time.Second}

// SplitReplayRetryDelay returns the delay after the given failed attempt, or
// zero when the attempt has exhausted the retry budget.
func SplitReplayRetryDelay(attempt int) time.Duration {
	if attempt <= 0 || attempt > len(SplitReplayRetryDelays) {
		return 0
	}
	return SplitReplayRetryDelays[attempt-1]
}

// SplitReplayWork is one claimed split.confirm outbox row. Rev is the
// monotonic fencing token verified before any delivery state is written.
type SplitReplayWork struct {
	OutboxID  string
	TenantID  string
	EventID   string
	Attempt   int
	Rev       int64
	Scope     Scope
	CreatedBy string
}

// SplitReplayEvent is the immutable split.confirmed event joined with its
// split.confirm outbox state.
type SplitReplayEvent struct {
	EventID       string
	TenantID      string
	Scope         Scope
	Stream        string
	Type          string
	Source        string
	Refs          map[string]any
	Payload       map[string]any
	CreatedBy     string
	At            time.Time
	OutboxStatus  string
	OutboxAttempt int
	OutboxRev     int64
	NextAt        time.Time
	Lease         *time.Time
}

// SplitEventRetryView is the 202 response body of POST /split/events/{id}/retry.
type SplitEventRetryView struct {
	EventID string `json:"event_id"`
	Status  string `json:"status"`
}

// SplitEventRetryRequest is the empty request body of the retry endpoint.
type SplitEventRetryRequest struct{}

// SplitReplayFailure carries the facts of an exhausted split.confirm delivery
// to the failure notification port. The handler adapter reports it through the
// shared trace failure channel so it is queryable and fan-out through notice.
type SplitReplayFailure struct {
	EventID     string
	TenantID    string
	Scope       Scope
	BatchID     string
	SourceKind  string
	SourceID    string
	RecipientID string
	Attempt     int
	Reason      string
	ErrorCode   string
	At          time.Time
}

// SplitReplayStore is the persistence contract of the split outbox consumer
// and manual replay endpoint.
type SplitReplayStore interface {
	ClaimSplitReplay(ctx context.Context, now time.Time, lease time.Duration, tenantID string) (SplitReplayWork, bool, *Error)
	LoadSplitReplayEvent(ctx context.Context, tenantID, eventID string) (SplitReplayEvent, bool, *Error)
	MarkSplitReplaySent(ctx context.Context, work SplitReplayWork, now time.Time) (applied, duplicate bool, aerr *Error)
	FailSplitReplay(ctx context.Context, work SplitReplayWork, now time.Time, reason string, permanent bool) (applied, dead bool, aerr *Error)
	RetrySplitReplayEvent(ctx context.Context, tenantID, eventID, actor string, now time.Time) (SplitEventRetryView, *Error)
}

// SplitReplayWorker consumes split.confirm outbox rows. Processing only
// acknowledges the already-committed split.confirmed event in collab.inbox_event
// (consumer split.confirm); it never recreates targets or rewrites the batch.
type SplitReplayWorker struct {
	store SplitReplayStore
	audit AuditSink
	now   func() time.Time

	Interval      time.Duration
	LeaseDuration time.Duration
	// TenantID optionally restricts claims to one tenant; empty claims across
	// all tenants.
	TenantID string
	// Fault injects a transient delivery failure after loading the event and
	// before acknowledging it. Tests and drills use it to exercise retries.
	Fault func(ctx context.Context, eventID string) error
	// NotifyFailure reports an exhausted delivery to the shared failure channel.
	NotifyFailure func(ctx context.Context, failure SplitReplayFailure) error
}

// NewSplitReplayWorker builds a split outbox replay worker.
func NewSplitReplayWorker(store SplitReplayStore, audit AuditSink, now func() time.Time) *SplitReplayWorker {
	if audit == nil {
		audit = NopAuditSink{}
	}
	if now == nil {
		now = time.Now
	}
	return &SplitReplayWorker{
		store:         store,
		audit:         audit,
		now:           now,
		Interval:      SplitReplayPollInterval,
		LeaseDuration: SplitReplayDefaultLease,
	}
}

func (w *SplitReplayWorker) nowTime() time.Time {
	if w != nil && w.now != nil {
		return w.now().UTC()
	}
	return time.Now().UTC()
}

// Run polls the split.confirm outbox until ctx is cancelled.
func (w *SplitReplayWorker) Run(ctx context.Context) {
	if w == nil || w.store == nil {
		return
	}
	interval := w.Interval
	if interval <= 0 {
		interval = SplitReplayPollInterval
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		for ctx.Err() == nil {
			did, aerr := w.RunOnce(ctx)
			if aerr != nil {
				slog.Default().ErrorContext(ctx, "collab split replay worker error", "error", aerr.Message)
				break
			}
			if !did {
				break
			}
		}
		timer.Reset(interval)
	}
}

// RunOnce claims and processes at most one due split.confirm outbox item. It
// returns false when no work was due.
func (w *SplitReplayWorker) RunOnce(ctx context.Context) (bool, *Error) {
	if w == nil || w.store == nil {
		return false, nil
	}
	now := w.nowTime()
	lease := w.LeaseDuration
	if lease <= 0 {
		lease = SplitReplayDefaultLease
	}
	work, claimed, aerr := w.store.ClaimSplitReplay(ctx, now, lease, w.TenantID)
	if aerr != nil {
		return false, aerr
	}
	if !claimed {
		return false, nil
	}
	event, found, aerr := w.store.LoadSplitReplayEvent(ctx, work.TenantID, work.EventID)
	if aerr != nil {
		return true, aerr
	}
	if !found {
		return true, w.fail(ctx, work, SplitReplayEvent{}, now, "split.confirmed event not found for outbox delivery", true)
	}
	if event.Type != SplitReplayEventConfirmed {
		return true, w.fail(ctx, work, event, now, "unexpected split outbox event type "+event.Type, true)
	}
	if w.Fault != nil {
		if err := w.Fault(ctx, event.EventID); err != nil {
			return true, w.fail(ctx, work, event, now, err.Error(), false)
		}
	}
	applied, _, aerr := w.store.MarkSplitReplaySent(ctx, work, now)
	if aerr != nil {
		return true, aerr
	}
	if !applied {
		// The lease expired and another worker owns a newer claim; the stale
		// holder must not write delivery state or emit a failure notice.
		return true, nil
	}
	return true, nil
}

func (w *SplitReplayWorker) fail(ctx context.Context, work SplitReplayWork, event SplitReplayEvent, now time.Time, reason string, permanent bool) *Error {
	reason = truncateSyncError(strings.TrimSpace(reason))
	if reason == "" {
		reason = SplitReplayFailureReason
	}
	applied, dead, aerr := w.store.FailSplitReplay(ctx, work, now, reason, permanent)
	if aerr != nil {
		return aerr
	}
	if !applied || !dead {
		return nil
	}
	failure := splitReplayFailureFromEvent(work, event, reason, now)
	if w.NotifyFailure != nil {
		if err := w.NotifyFailure(ctx, failure); err != nil {
			slog.Default().ErrorContext(ctx, "collab split replay failure notification error", "event_id", work.EventID, "error", err.Error())
		}
	}
	return nil
}

func splitReplayFailureFromEvent(work SplitReplayWork, event SplitReplayEvent, reason string, now time.Time) SplitReplayFailure {
	failure := SplitReplayFailure{
		EventID:     work.EventID,
		TenantID:    work.TenantID,
		Scope:       work.Scope,
		RecipientID: event.CreatedBy,
		Attempt:     work.Attempt,
		Reason:      reason,
		ErrorCode:   SplitReplayErrorCode,
		At:          now.UTC(),
	}
	if event.TenantID != "" {
		failure.TenantID = event.TenantID
	}
	if event.Scope.Kind != "" {
		failure.Scope = event.Scope
	}
	failure.BatchID = splitReplayMapString(event.Payload, "batch_id")
	if failure.BatchID == "" {
		failure.BatchID = splitReplayMapString(event.Refs, "batch_id")
	}
	if failure.BatchID == "" && strings.HasPrefix(event.Stream, "split:") {
		failure.BatchID = strings.TrimPrefix(event.Stream, "split:")
	}
	failure.SourceKind = splitReplayMapString(event.Refs, "source_kind")
	failure.SourceID = splitReplayMapString(event.Refs, "source_id")
	if confirmedBy := splitReplayMapString(event.Payload, "confirmed_by"); confirmedBy != "" {
		failure.RecipientID = confirmedBy
	}
	if failure.RecipientID == "" {
		failure.RecipientID = event.CreatedBy
	}
	return failure
}

func splitReplayMapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func decodeSplitReplayMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func splitReplayEventMeta(event SplitReplayEvent) *ResourceMeta {
	return &ResourceMeta{
		ID:      event.EventID,
		Kind:    "split_event",
		Subtype: "split_event",
		Scope:   event.Scope,
		State:   event.OutboxStatus,
		Rev:     event.OutboxRev,
	}
}

// RetryEvent requeues one failed or dead split.confirm delivery with the
// original event ID. The event and every target object stay untouched.
func (s *SplitService) RetryEvent(ctx context.Context, ident Identity, eventID string) (SplitEventRetryView, *Error) {
	if s == nil || s.Replay == nil || s.authz == nil {
		return SplitEventRetryView{}, ErrInternal()
	}
	eventID = strings.TrimSpace(eventID)
	if !ValidUUID(eventID) {
		return SplitEventRetryView{}, ErrNotFound()
	}
	event, found, aerr := s.Replay.LoadSplitReplayEvent(ctx, ident.TenantID, eventID)
	if aerr != nil {
		return SplitEventRetryView{}, aerr
	}
	if !found {
		return SplitEventRetryView{}, ErrNotFound()
	}
	meta := splitReplayEventMeta(event)
	if _, aerr := s.authz.AuthorizeObject(ctx, ident, PermSyncRetry, event.Scope, meta); aerr != nil {
		return SplitEventRetryView{}, aerr
	}
	if event.OutboxStatus != "dead" && event.OutboxStatus != "failed" {
		conflict := newError(http.StatusConflict, "EVENT_NOT_FAILED", "only failed split events can be retried", "event_id")
		s.authz.audit(ctx, ident, PermSyncRetry, event.Scope, meta, "denied", conflict.Code, map[string]any{
			"operation": "split.event.retry",
			"event_id":  eventID,
			"status":    event.OutboxStatus,
		})
		return SplitEventRetryView{}, conflict
	}
	actor, aerr := actorUUIDFromIdentity(ident)
	if aerr != nil {
		return SplitEventRetryView{}, aerr
	}
	view, aerr := s.Replay.RetrySplitReplayEvent(ctx, event.TenantID, eventID, actor.String(), splitNow(s.Now))
	if aerr != nil {
		return SplitEventRetryView{}, aerr
	}
	meta.State = SplitReplayStatusQueued
	meta.Rev = event.OutboxRev + 1
	s.authz.AuditSuccess(ctx, ident, PermSyncRetry, meta, map[string]any{
		"operation": "split.event.retry",
		"event_id":  eventID,
		"reason":    "manual_replay",
	})
	return view, nil
}
