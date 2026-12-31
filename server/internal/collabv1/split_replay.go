package collabv1

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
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

	// SplitReplayFailureNoticePrefix marks durable failure-notification
	// intents stored in collab.outbox alongside the original split.confirmed
	// event, so a dead delivery and its pending notification commit atomically.
	SplitReplayFailureNoticePrefix = "split.failure-notify:"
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

// SplitReplayFailureNotice is one claimed durable failure-notification intent.
// Destination encodes the failed attempt, failure round and reason; the outbox
// row itself is keyed by the original split.confirmed event ID.
type SplitReplayFailureNotice struct {
	OutboxID    string
	TenantID    string
	EventID     string
	Destination string
	Attempt     int
	Rev         int64
	Scope       Scope
	CreatedBy   string
}

// SplitReplayFailure carries the facts of an exhausted split.confirm delivery
// to the failure notification port. The handler adapter reports it through the
// shared trace failure channel so it is queryable and fan-out through notice.
// Round is the dead outbox revision, which makes the failure event ID stable
// for retries of one failure round while distinct across manual replay rounds.
type SplitReplayFailure struct {
	EventID     string
	TenantID    string
	Scope       Scope
	BatchID     string
	SourceKind  string
	SourceID    string
	RecipientID string
	Attempt     int
	Round       int64
	Retryable   bool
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
	FailSplitReplay(ctx context.Context, work SplitReplayWork, now time.Time, failure SplitReplayFailure, permanent bool) (applied, dead bool, aerr *Error)
	ClaimSplitReplayNotice(ctx context.Context, now time.Time, lease time.Duration, tenantID string) (SplitReplayFailureNotice, bool, *Error)
	MarkSplitReplayNoticeSent(ctx context.Context, work SplitReplayFailureNotice, now time.Time) (applied bool, aerr *Error)
	FailSplitReplayNotice(ctx context.Context, work SplitReplayFailureNotice, now time.Time, reason string) (applied bool, aerr *Error)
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
	// NotifyFailure reports an exhausted delivery to the shared failure channel.
	// A retry after a failed/uncertain notification reuses the same deterministic
	// failure event ID, so the failure event and notice stay exactly once.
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

// RunOnce processes at most one due durable split operation: a pending failure
// notification intent first, otherwise one due split.confirm outbox item. It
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
	if notice, claimed, aerr := w.store.ClaimSplitReplayNotice(ctx, now, lease, w.TenantID); aerr != nil {
		return false, aerr
	} else if claimed {
		return true, w.deliverFailureNotice(ctx, notice, now)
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
		// A real read error consumes the attempt budget through the fenced
		// failure transition; it must not leave the row leased until takeover
		// forever. If storage is still unavailable the lease expiry preserves
		// the same budgeted retry on the next claim.
		return true, w.fail(ctx, work, SplitReplayEvent{}, now, "load split event: "+aerr.Message, false, false)
	}
	if !found {
		// The outbox row cannot be joined to its event. Replay is impossible,
		// so stop immediately and report a non-retryable failure.
		return true, w.fail(ctx, work, SplitReplayEvent{}, now, "split.confirmed event not found for outbox delivery", true, true)
	}
	if event.Type != SplitReplayEventConfirmed {
		return true, w.fail(ctx, work, event, now, "unexpected split outbox event type "+event.Type, true, false)
	}
	applied, _, aerr := w.store.MarkSplitReplaySent(ctx, work, now)
	if aerr != nil {
		// The confirmation transaction outcome is uncertain. Check committed
		// state before treating the error as failure so an already-sent event
		// never emits a false failure notice.
		state, foundState, loadErr := w.store.LoadSplitReplayEvent(ctx, work.TenantID, work.EventID)
		if loadErr != nil {
			return true, loadErr
		}
		if foundState && state.OutboxStatus == "sent" {
			return true, nil
		}
		if !foundState || state.OutboxStatus != "leased" || state.OutboxAttempt != work.Attempt || state.OutboxRev != work.Rev {
			// Another worker owns a newer claim or the row already moved on;
			// the stale holder must not write state or emit a failure notice.
			return true, nil
		}
		return true, w.fail(ctx, work, event, now, "mark split event sent: "+aerr.Message, false, false)
	}
	if !applied {
		// The lease expired and another worker owns a newer claim; the stale
		// holder must not write delivery state or emit a failure notice.
		return true, nil
	}
	return true, nil
}

func (w *SplitReplayWorker) fail(ctx context.Context, work SplitReplayWork, event SplitReplayEvent, now time.Time, reason string, permanent bool, directNotice bool) *Error {
	reason = truncateSyncError(strings.TrimSpace(reason))
	if reason == "" {
		reason = SplitReplayFailureReason
	}
	failure := splitReplayFailureFromEvent(work, event, reason, now)
	applied, dead, aerr := w.store.FailSplitReplay(ctx, work, now, failure, permanent)
	if aerr != nil {
		return aerr
	}
	if !applied || !dead {
		return nil
	}
	// Normal events have a durable pending notification intent committed in
	// the same transaction as the dead transition. Only a missing event (which
	// cannot be referenced by a new outbox row) falls back to a best-effort
	// direct report; it has no batch/recipient and is marked non-retryable.
	if directNotice && event.EventID == "" && w.NotifyFailure != nil {
		if err := w.NotifyFailure(ctx, failure); err != nil {
			slog.Default().ErrorContext(ctx, "collab split replay failure notification error", "event_id", work.EventID, "error", err.Error())
		}
	}
	return nil
}

func (w *SplitReplayWorker) deliverFailureNotice(ctx context.Context, notice SplitReplayFailureNotice, now time.Time) *Error {
	attempt, round, reason, ok := parseSplitReplayNoticeDestination(notice.Destination)
	if !ok {
		_, aerr := w.store.MarkSplitReplayNoticeSent(ctx, notice, now)
		return aerr
	}
	event, found, aerr := w.store.LoadSplitReplayEvent(ctx, notice.TenantID, notice.EventID)
	if aerr != nil {
		if _, failErr := w.store.FailSplitReplayNotice(ctx, notice, now, "load split event: "+aerr.Message); failErr != nil {
			return failErr
		}
		return nil
	}
	work := SplitReplayWork{
		TenantID: notice.TenantID, EventID: notice.EventID,
		Attempt: attempt, Rev: round - 1, Scope: notice.Scope, CreatedBy: notice.CreatedBy,
	}
	var failure SplitReplayFailure
	if found {
		failure = splitReplayFailureFromEvent(work, event, reason, now)
		failure.Attempt = attempt
		failure.Round = round
	} else {
		failure = SplitReplayFailure{
			EventID: notice.EventID, TenantID: notice.TenantID, Scope: notice.Scope,
			Attempt: attempt, Round: round, Retryable: false,
			Reason: reason, ErrorCode: SplitReplayErrorCode, At: now.UTC(),
		}
	}
	if w.NotifyFailure != nil {
		if err := w.NotifyFailure(ctx, failure); err != nil {
			if _, failErr := w.store.FailSplitReplayNotice(ctx, notice, now, err.Error()); failErr != nil {
				return failErr
			}
			return nil
		}
	}
	_, aerr = w.store.MarkSplitReplayNoticeSent(ctx, notice, now)
	return aerr
}

func splitReplayFailureFromEvent(work SplitReplayWork, event SplitReplayEvent, reason string, now time.Time) SplitReplayFailure {
	failure := SplitReplayFailure{
		EventID:     work.EventID,
		TenantID:    work.TenantID,
		Scope:       work.Scope,
		RecipientID: event.CreatedBy,
		Attempt:     work.Attempt,
		Round:       work.Rev + 1,
		Retryable:   event.Type == SplitReplayEventConfirmed,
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

func splitReplayNoticeDestination(attempt int, round int64, reason string) string {
	if attempt <= 0 {
		attempt = 1
	}
	encoded := base64.RawURLEncoding.EncodeToString([]byte(reason))
	return fmt.Sprintf("%s%d:%d:%s", SplitReplayFailureNoticePrefix, attempt, round, encoded)
}

func parseSplitReplayNoticeDestination(destination string) (attempt int, round int64, reason string, ok bool) {
	if !strings.HasPrefix(destination, SplitReplayFailureNoticePrefix) {
		return 0, 0, "", false
	}
	parts := strings.SplitN(strings.TrimPrefix(destination, SplitReplayFailureNoticePrefix), ":", 3)
	if len(parts) != 3 {
		return 0, 0, "", false
	}
	parsedAttempt, err := strconv.Atoi(parts[0])
	if err != nil || parsedAttempt <= 0 {
		return 0, 0, "", false
	}
	parsedRound, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || parsedRound <= 0 {
		return 0, 0, "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return 0, 0, "", false
	}
	return parsedAttempt, parsedRound, string(raw), true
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
