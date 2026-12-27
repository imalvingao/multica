package notice

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

const (
	defaultLeaseDuration      = 30 * time.Second
	defaultMaxAttempts        = 6
	maxBackoff                = 16 * time.Second
	defaultWorkerPollInterval = time.Second
	defaultWorkerBatchSize    = 100
)

// Service coordinates event classification, deduplicated notice creation and
// outbox delivery with bounded retry.
type Service struct {
	Store      Store
	Events     trace.EventReader
	Authorizer *collabv1.Authorizer
	Audit      collabv1.AuditSink
	Now        func() time.Time
	// LeaseDuration bounds how long a claimed outbox row stays leased before
	// another worker may reclaim it. Defaults to 30 seconds.
	LeaseDuration time.Duration
	// MaxAttempts is the number of delivery attempts before a retryable
	// failure moves the row to dead. Defaults to 6 (attempts 1-5 back off
	// 1/2/4/8/16s, attempt 6 marks dead).
	MaxAttempts int
	// PollInterval controls the runtime worker tick when Run is active.
	// Defaults to 1 second.
	PollInterval time.Duration
	// BatchSize bounds each claim cycle in the runtime worker. Defaults to 100.
	BatchSize int
}

// NewService builds a notice service.
func NewService(store Store, events trace.EventReader, authorizer *collabv1.Authorizer, sink collabv1.AuditSink) *Service {
	return &Service{
		Store:      store,
		Events:     events,
		Authorizer: authorizer,
		Audit:      sink,
		Now:        time.Now,
	}
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) leaseDuration() time.Duration {
	if s != nil && s.LeaseDuration > 0 {
		return s.LeaseDuration
	}
	return defaultLeaseDuration
}

func (s *Service) maxAttempts() int {
	if s != nil && s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return defaultMaxAttempts
}

// HandleEvent subscribes to persisted process events in non-transactional
// mode: it consumes the event, enqueues one outbox row per recipient and then
// attempts best-effort immediate delivery. AppendEvent uses HandleEventTx when
// transactional storage is wired so enqueueing commits with the event.
func (s *Service) HandleEvent(ctx context.Context, ev trace.EventEnvelope) error {
	if s == nil || s.Store == nil {
		return fmt.Errorf("notice store is required")
	}
	if err := s.handleEventWithStore(ctx, s.Store, nil, ev); err != nil {
		return err
	}
	if err := s.processPendingForEvent(ctx, ev); err != nil {
		typ, _ := Classify(ev)
		s.auditEventFailure(ev, typ, "claim_error")
	}
	return nil
}

// HandleEventTx implements trace.EventTxSubscriber. It records the notice
// consumer marker and enqueues every recipient outbox row inside the source
// transaction, so a failure or crash rolls back the whole fan-out.
func (s *Service) HandleEventTx(ctx context.Context, tx pgx.Tx, ev trace.EventEnvelope) error {
	if s == nil || s.Store == nil {
		return fmt.Errorf("notice store is required")
	}
	if tx == nil {
		return fmt.Errorf("notice transaction is required")
	}
	txStore, ok := s.Store.(interface {
		WithQuerier(trace.DBQuerier) Store
	})
	if !ok {
		return fmt.Errorf("notice store does not support transactions")
	}
	return s.handleEventWithStore(ctx, txStore.WithQuerier(tx), tx, ev)
}

// EventCommitted implements trace.EventCommitHook. Immediate delivery is
// best-effort after commit; durable pending rows are drained by the runtime
// worker if this process stops.
func (s *Service) EventCommitted(ctx context.Context, ev trace.EventEnvelope) {
	if s == nil || s.Store == nil {
		return
	}
	if err := s.processPendingForEvent(ctx, ev); err != nil {
		typ, _ := Classify(ev)
		s.auditEventFailure(ev, typ, "claim_error")
	}
}

func (s *Service) handleEventWithStore(ctx context.Context, store Store, tx pgx.Tx, ev trace.EventEnvelope) error {
	if store == nil {
		return fmt.Errorf("notice store is required")
	}
	now := s.now()
	consumed, err := store.MarkEventConsumed(ctx, ev.TenantID, ev.EventID, ev.Scope, ev.Actor.ActorUUID(), now)
	if err != nil {
		return fmt.Errorf("mark notice event consumed: %w", err)
	}
	if !consumed {
		return nil
	}
	typ, ok := Classify(ev)
	if !ok {
		return nil
	}
	resolution := ResolveRecipients(ev, typ)
	if len(resolution.Recipients) == 0 {
		if err := s.recordEventFailure(ctx, tx, ev, typ, resolution.Reason); err != nil {
			return fmt.Errorf("audit notice delivery failure for event %s: %w", ev.EventID, err)
		}
		return nil
	}
	createdBy := ev.Actor.ActorUUID()
	for _, recipient := range resolution.Recipients {
		row := OutboxRecord{
			ID:          uuid.NewString(),
			TenantID:    ev.TenantID,
			Scope:       ev.Scope,
			Rev:         1,
			CreatedBy:   createdBy,
			UpdatedBy:   createdBy,
			CreatedAt:   now,
			UpdatedAt:   now,
			EventID:     ev.EventID,
			Destination: NoticeDestinationPrefix + recipient,
			Attempt:     0,
			NextAt:      now,
			Status:      OutboxPending,
		}
		if _, _, err := store.EnqueueOutbox(ctx, row); err != nil {
			return fmt.Errorf("enqueue notice for event %s: %w", ev.EventID, err)
		}
	}
	return nil
}

// NotifyFailure implements trace.FailureNotifier by loading the persisted
// failure event and routing it through the same subscription path as every
// other event. If the event is not found, a minimal envelope is synthesized
// from the notification so a broken reader does not silently drop the notice.
func (s *Service) NotifyFailure(ctx context.Context, note trace.FailureNotification) error {
	if s == nil || s.Events == nil {
		return fmt.Errorf("notice event reader is required")
	}
	ev, found, err := s.Events.GetEvent(ctx, note.TenantID, note.EventID)
	if err != nil {
		return fmt.Errorf("load failure event %s: %w", note.EventID, err)
	}
	if !found {
		eventType := note.Type
		if eventType == "" {
			eventType, _ = trace.FailureEventType(note.Kind)
		}
		payload := map[string]any{}
		if note.Kind != "" {
			payload["failure_kind"] = note.Kind
		}
		if note.Reason != "" {
			payload["reason"] = note.Reason
		}
		if note.ErrorCode != "" {
			payload["error_code"] = note.ErrorCode
		}
		if note.TaskID != "" {
			payload["task_id"] = note.TaskID
		}
		refs := make(map[string]any, len(note.Refs))
		for k, v := range note.Refs {
			refs[k] = v
		}
		ev = trace.EventEnvelope{
			EventID:    note.EventID,
			TenantID:   note.TenantID,
			Scope:      note.Scope,
			Source:     trace.SourceExecution,
			StreamID:   "failure:" + note.EventID,
			Type:       eventType,
			Actor:      trace.SystemActor(),
			OccurredAt: note.OccurredAt,
			Refs:       refs,
			Payload:    payload,
		}
	}
	return s.HandleEvent(ctx, ev)
}

func (s *Service) processPendingForEvent(ctx context.Context, ev trace.EventEnvelope) error {
	now := s.now()
	rows, err := s.Store.ClaimOutbox(ctx, OutboxClaimFilter{
		TenantID: ev.TenantID,
		EventID:  ev.EventID,
		Limit:    100,
	}, now, now.Add(s.leaseDuration()))
	if err != nil {
		return fmt.Errorf("claim outbox for event %s: %w", ev.EventID, err)
	}
	var firstErr error
	for _, row := range rows {
		if err := s.deliverRow(ctx, row, now, &ev); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ProcessDue claims due outbox rows (pending with next_at <= now or leased
// with an expired lease) and attempts delivery once per row. Delivery
// failures are recorded as retryable backoff, dead-letter, or permanent
// permission failure rather than returned as errors.
func (s *Service) ProcessDue(ctx context.Context, limit int) (int, error) {
	if s == nil || s.Store == nil {
		return 0, fmt.Errorf("notice store is required")
	}
	now := s.now()
	rows, err := s.Store.ClaimOutbox(ctx, OutboxClaimFilter{Limit: limit}, now, now.Add(s.leaseDuration()))
	if err != nil {
		return 0, fmt.Errorf("claim due outbox rows: %w", err)
	}
	var firstErr error
	processed := 0
	for _, row := range rows {
		processed++
		if err := s.deliverRow(ctx, row, now, nil); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return processed, firstErr
}

// Run is the runtime outbox worker. It drains due notice rows in bounded
// claims, looping immediately while a full batch was processed so a backlog
// larger than one claim batch is not stranded. It returns when ctx is
// cancelled and performs no work when the store is nil.
func (s *Service) Run(ctx context.Context) {
	if s == nil || s.Store == nil || ctx == nil {
		return
	}
	interval := s.PollInterval
	if interval <= 0 {
		interval = defaultWorkerPollInterval
	}
	batch := s.BatchSize
	if batch <= 0 {
		batch = defaultWorkerBatchSize
	}
	s.drainDue(ctx, batch)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.drainDue(ctx, batch)
		}
	}
}

func (s *Service) drainDue(ctx context.Context, batch int) {
	for {
		if ctx.Err() != nil {
			return
		}
		processed, err := s.ProcessDue(ctx, batch)
		if err != nil || processed < batch {
			return
		}
	}
}

func (s *Service) deliverRow(ctx context.Context, row OutboxRecord, now time.Time, known *trace.EventEnvelope) error {
	recipient, ok := parseDestination(row.Destination)
	if !ok {
		return s.finishPermanent(ctx, row, trace.EventEnvelope{TenantID: row.TenantID}, "", "invalid_destination", now)
	}
	var ev trace.EventEnvelope
	if known != nil && known.EventID == row.EventID && known.TenantID == row.TenantID {
		ev = *known
	} else {
		if s.Events == nil {
			return s.finishRetryable(ctx, row, trace.EventEnvelope{TenantID: row.TenantID}, "", fmt.Errorf("notice event reader is required"), now)
		}
		loaded, found, err := s.Events.GetEvent(ctx, row.TenantID, row.EventID)
		if err != nil {
			return s.finishRetryable(ctx, row, trace.EventEnvelope{TenantID: row.TenantID}, "", err, now)
		}
		if !found {
			return s.finishPermanent(ctx, row, trace.EventEnvelope{TenantID: row.TenantID}, "", "event_not_found", now)
		}
		ev = loaded
	}
	typ, ok := Classify(ev)
	if !ok {
		return s.finishPermanent(ctx, row, ev, "", "unsupported_event", now)
	}
	allowed, authErr := s.authorizeDelivery(ctx, row.TenantID, recipient, ev, typ)
	if authErr != nil {
		return s.finishRetryable(ctx, row, ev, typ, fmt.Errorf("notice delivery authorization: %s", authErr.Code), now)
	}
	if !allowed {
		return s.finishPermanent(ctx, row, ev, typ, "permission_denied", now)
	}
	actor := ev.Actor.ActorUUID()
	rec := NoticeRecord{
		ID:        uuid.NewString(),
		TenantID:  row.TenantID,
		Scope:     ev.Scope,
		Rev:       1,
		CreatedBy: actor,
		UpdatedBy: actor,
		CreatedAt: now,
		UpdatedAt: now,
		EventID:   ev.EventID,
		UserID:    recipient,
	}
	if _, _, err := s.Store.CreateNotice(ctx, rec); err != nil {
		return s.finishRetryable(ctx, row, ev, typ, err, now)
	}
	updatedBy := actor
	if !canonicalUUID(updatedBy) {
		updatedBy = systemActorUUID
	}
	if err := s.Store.CompleteOutbox(ctx, row.TenantID, row.ID, row.Attempt, row.Rev, OutboxSent, now, nil, now, updatedBy); err != nil {
		return fmt.Errorf("complete sent outbox row %s: %w", row.ID, err)
	}
	s.auditOutbox(row, ev, typ, "success", "", nil)
	return nil
}

func (s *Service) finishPermanent(ctx context.Context, row OutboxRecord, ev trace.EventEnvelope, typ NoticeType, reason string, now time.Time) error {
	actor := ev.Actor.ActorUUID()
	if !canonicalUUID(actor) {
		actor = systemActorUUID
	}
	if err := s.Store.CompleteOutbox(ctx, row.TenantID, row.ID, row.Attempt, row.Rev, OutboxFailed, now, nil, now, actor); err != nil {
		return fmt.Errorf("complete failed outbox row %s: %w", row.ID, err)
	}
	s.auditOutbox(row, ev, typ, "failure", reason, nil)
	return nil
}

func (s *Service) finishRetryable(ctx context.Context, row OutboxRecord, ev trace.EventEnvelope, typ NoticeType, _ error, now time.Time) error {
	actor := ev.Actor.ActorUUID()
	if !canonicalUUID(actor) {
		actor = systemActorUUID
	}
	if row.Attempt >= s.maxAttempts() {
		if err := s.Store.CompleteOutbox(ctx, row.TenantID, row.ID, row.Attempt, row.Rev, OutboxDead, now, nil, now, actor); err != nil {
			return fmt.Errorf("dead-letter outbox row %s: %w", row.ID, err)
		}
		s.auditOutbox(row, ev, typ, "failure", "max_attempts_exhausted", nil)
		return nil
	}
	delay := backoffFor(row.Attempt)
	nextAt := now.Add(delay)
	if err := s.Store.CompleteOutbox(ctx, row.TenantID, row.ID, row.Attempt, row.Rev, OutboxPending, nextAt, nil, now, actor); err != nil {
		return fmt.Errorf("reschedule outbox row %s: %w", row.ID, err)
	}
	s.auditOutbox(row, ev, typ, "failure", "delivery_error", map[string]any{
		"will_retry": true,
	})
	return nil
}

func backoffFor(attempt int) time.Duration {
	if attempt <= 1 {
		return time.Second
	}
	if attempt >= 6 {
		return maxBackoff
	}
	delay := time.Second << (attempt - 1)
	if delay > maxBackoff {
		return maxBackoff
	}
	return delay
}

// RetryOutbox manually resets a failed or dead notice outbox row to pending
// with attempt zero while keeping its original ID, event ID and destination.
// Only rows with the notice: destination and no active lease are eligible;
// other consumers, sent/pending/leased rows and other tenants are unchanged.
// The caller must present an authorized identity holding scope-admin
// permission (policy.manage) on the row's scope.
func (s *Service) RetryOutbox(ctx context.Context, actor collabv1.Identity, tenantID, outboxID, reason string) (OutboxRecord, bool, error) {
	if s == nil || s.Store == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice store is required")
	}
	if !canonicalUUID(tenantID) || !canonicalUUID(outboxID) {
		return OutboxRecord{}, false, fmt.Errorf("tenant_id and outbox id must be canonical UUIDs")
	}
	if s.Authorizer == nil {
		return OutboxRecord{}, false, fmt.Errorf("notice authorizer is required")
	}
	if actor.TenantID == "" || actor.TenantID != tenantID {
		return OutboxRecord{}, false, collabv1.ErrNotFound()
	}
	rec, found, err := s.Store.GetOutbox(ctx, tenantID, outboxID)
	if err != nil {
		return OutboxRecord{}, false, fmt.Errorf("load outbox row: %w", err)
	}
	if !found {
		return OutboxRecord{}, false, nil
	}
	if !strings.HasPrefix(rec.Destination, NoticeDestinationPrefix) ||
		(rec.Status != OutboxFailed && rec.Status != OutboxDead) || rec.Lease != nil {
		return rec, false, nil
	}
	if actor.TenantID != rec.TenantID {
		return OutboxRecord{}, false, collabv1.ErrNotFound()
	}
	if _, authErr := s.Authorizer.AuthorizeScope(ctx, actor, collabv1.PermPolicyManage, rec.Scope); authErr != nil {
		return OutboxRecord{}, false, authErr
	}
	actorID := actor.ActorID()
	if !canonicalUUID(actorID) {
		actorID = systemActorUUID
	}
	now := s.now()
	updated, changed, err := s.Store.RetryOutbox(ctx, tenantID, outboxID, now, actorID)
	if err != nil {
		return OutboxRecord{}, false, fmt.Errorf("retry outbox row: %w", err)
	}
	if !changed {
		return updated, false, nil
	}
	if s.Audit != nil {
		actorType := actor.ActorType
		if actorType == "" {
			actorType = "user"
		}
		metadata := map[string]any{"attempt": 0}
		if strings.TrimSpace(reason) != "" {
			metadata["reason_present"] = true
		}
		s.Audit.Record(ctx, collabv1.AuditRecord{
			OccurredAt:  now,
			TenantID:    updated.Scope.TenantID,
			WorkspaceID: updated.Scope.WorkspaceID,
			ProjectID:   updated.Scope.ProjectID,
			Category:    collabv1.AuditCategoryCollab,
			Action:      "notice.outbox.retry",
			ActorType:   actorType,
			ActorID:     actorID,
			TargetType:  "notice_outbox",
			TargetID:    updated.ID,
			Result:      "success",
			Metadata:    metadata,
		})
	}
	return updated, true, nil
}

func parseDestination(destination string) (string, bool) {
	if !strings.HasPrefix(destination, NoticeDestinationPrefix) {
		return "", false
	}
	recipient := strings.TrimPrefix(destination, NoticeDestinationPrefix)
	if !canonicalUUID(recipient) {
		return "", false
	}
	return recipient, true
}

func (s *Service) authorizeDelivery(ctx context.Context, tenantID, recipient string, ev trace.EventEnvelope, typ NoticeType) (bool, *collabv1.Error) {
	id := collabv1.Identity{
		TenantID:        tenantID,
		UserID:          recipient,
		EffectiveUserID: recipient,
		ActorType:       "user",
		Source:          "jwt",
	}
	return s.authorizeNoticeRead(ctx, id, ev, typ)
}

func (s *Service) authorizeNoticeRead(ctx context.Context, id collabv1.Identity, ev trace.EventEnvelope, typ NoticeType) (bool, *collabv1.Error) {
	if s.Authorizer == nil {
		return false, collabv1.ErrInternal()
	}
	allowed, err := s.Authorizer.CanAccessScope(ctx, id, collabv1.PermNoticeRead, ev.Scope)
	if err != nil {
		return false, err
	}
	if !allowed {
		return false, nil
	}
	required := RequiredPermission(ev, typ)
	if required == collabv1.PermNoticeRead {
		return true, nil
	}
	allowed, err = s.Authorizer.CanAccessScope(ctx, id, required, ev.Scope)
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func (s *Service) auditOutbox(row OutboxRecord, ev trace.EventEnvelope, typ NoticeType, result, reason string, extra map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	metadata := map[string]any{
		"attempt": row.Attempt,
	}
	if ev.EventID != "" {
		metadata["event_type"] = ev.Type
	}
	if typ != "" {
		metadata["notice_type"] = string(typ)
	}
	for k, v := range extra {
		metadata[k] = v
	}
	actorID := ev.Actor.ActorUUID()
	actorType := ev.Actor.Type
	if actorType == "" {
		actorType = "system"
	}
	s.Audit.Record(context.Background(), collabv1.AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    row.TenantID,
		WorkspaceID: row.Scope.WorkspaceID,
		ProjectID:   row.Scope.ProjectID,
		Category:    collabv1.AuditCategoryCollab,
		Action:      "notice.deliver",
		ActorType:   actorType,
		ActorID:     actorID,
		TargetType:  "notice_outbox",
		TargetID:    row.ID,
		Result:      result,
		ReasonCode:  reason,
		RequestID:   ev.TraceID,
		Metadata:    metadata,
	})
}

// auditEventFailure records a best-effort claim diagnostic outside the event
// transaction. Transactional missing-recipient diagnostics use recordEventFailure
// with the caller transaction so rollback removes them.
func (s *Service) auditEventFailure(ev trace.EventEnvelope, typ NoticeType, reason string) {
	_ = s.recordEventFailure(context.Background(), nil, ev, typ, reason)
}

func (s *Service) recordEventFailure(ctx context.Context, tx pgx.Tx, ev trace.EventEnvelope, typ NoticeType, reason string) error {
	if s == nil || s.Audit == nil {
		return nil
	}
	metadata := map[string]any{}
	if ev.Type != "" {
		metadata["event_type"] = ev.Type
	}
	if typ != "" {
		metadata["notice_type"] = string(typ)
	}
	rec := collabv1.AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    ev.TenantID,
		WorkspaceID: ev.Scope.WorkspaceID,
		ProjectID:   ev.Scope.ProjectID,
		Category:    collabv1.AuditCategoryCollab,
		Action:      "notice.deliver",
		ActorType:   ev.Actor.Type,
		ActorID:     ev.Actor.ActorUUID(),
		TargetType:  "event",
		TargetID:    ev.EventID,
		Result:      "failure",
		ReasonCode:  reason,
		RequestID:   ev.TraceID,
		Metadata:    metadata,
	}
	if tx == nil {
		s.Audit.Record(ctx, rec)
		return nil
	}
	sink, ok := s.Audit.(collabv1.AuditTxSink)
	if !ok {
		return fmt.Errorf("notice audit sink does not support transaction-bound writes")
	}
	return sink.RecordTx(ctx, tx, rec)
}

// ListOptions filters the caller's notice inbox.
type ListOptions struct {
	State string
	Types []string
	ID    string
}

// ListResult is one authorized page of notice views.
type ListResult struct {
	Items       []NoticeView
	HasMore     bool
	NextSortKey string
	NextID      string
}

func noticeUserID(id collabv1.Identity) string {
	if id.EffectiveUserID != "" {
		return id.EffectiveUserID
	}
	return id.UserID
}

// List returns the caller's own notices authorized on each item's event scope.
// Unauthorized items are filtered before pagination so they never consume the
// page limit. An id filter provides read-only detail lookup through the same
// list endpoint; direct-link denials are recorded as desensitized audits.
func (s *Service) List(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, opts ListOptions, page collabv1.Page, requestID string) (ListResult, *collabv1.Error) {
	if s == nil || s.Store == nil {
		return ListResult{}, collabv1.ErrInternal()
	}
	tenantID := id.TenantID
	userID := noticeUserID(id)
	if !canonicalUUID(tenantID) || !canonicalUUID(userID) {
		return ListResult{}, collabv1.ErrInternal()
	}
	if scope.TenantID == "" || scope.TenantID != tenantID {
		return ListResult{}, collabv1.ErrNotFound()
	}
	switch opts.State {
	case "", NoticeStateUnread, NoticeStateRead:
	default:
		return ListResult{}, collabv1.ErrInvalidField("state", "state must be unread or read")
	}
	typeSet := make(map[string]bool, len(opts.Types))
	for _, raw := range opts.Types {
		if !IsNoticeType(raw) {
			return ListResult{}, collabv1.ErrInvalidField("type", "unknown notice type")
		}
		typeSet[raw] = true
	}
	if opts.ID != "" && !canonicalUUID(opts.ID) {
		return ListResult{}, collabv1.ErrInvalidField("id", "id must be a UUID")
	}
	var afterTime time.Time
	afterID := page.AfterID
	if page.AfterKey != "" {
		parsed, err := time.Parse(time.RFC3339Nano, page.AfterKey)
		if err != nil {
			return ListResult{}, collabv1.ErrInvalidField("cursor", "cursor is malformed")
		}
		afterTime = parsed.UTC()
	}
	if page.AfterID != "" && !canonicalUUID(page.AfterID) {
		return ListResult{}, collabv1.ErrInvalidField("cursor", "cursor is malformed")
	}
	limit := page.Limit
	if limit <= 0 || limit > collabv1.MaxPageSize {
		limit = collabv1.DefaultPageSize
	}
	chunk := limit + 1
	if chunk < 50 {
		chunk = 50
	}
	if chunk > 200 {
		chunk = 200
	}
	filter := NoticeFilter{
		TenantID: tenantID,
		UserID:   userID,
		Scope:    &scope,
		State:    opts.State,
		ID:       opts.ID,
	}
	type collected struct {
		view NoticeView
		rec  NoticeRecord
	}
	got := make([]collected, 0, limit+1)
	deniedFound := false
	var deniedScope collabv1.Scope
	for {
		records, more, err := s.Store.ListNotices(ctx, filter, afterTime, afterID, chunk)
		if err != nil {
			return ListResult{}, collabv1.ErrInternal()
		}
		if len(records) == 0 {
			break
		}
		ids := make([]string, 0, len(records))
		for _, rec := range records {
			ids = append(ids, rec.EventID)
		}
		events, loadErr := s.loadEvents(ctx, tenantID, ids)
		if loadErr != nil {
			return ListResult{}, collabv1.ErrInternal()
		}
		for _, rec := range records {
			ev, ok := events[rec.EventID]
			if !ok {
				continue
			}
			typ, ok := Classify(ev)
			if !ok {
				continue
			}
			if len(typeSet) > 0 && !typeSet[string(typ)] {
				continue
			}
			allowed, authErr := s.authorizeNoticeRead(ctx, id, ev, typ)
			if authErr != nil {
				return ListResult{}, authErr
			}
			if !allowed {
				deniedFound = true
				deniedScope = rec.Scope
				continue
			}
			view, ok := BuildView(rec, ev)
			if !ok {
				continue
			}
			got = append(got, collected{view: view, rec: rec})
			if len(got) > limit {
				break
			}
		}
		if len(got) > limit || !more {
			break
		}
		afterTime = records[len(records)-1].CreatedAt
		afterID = records[len(records)-1].ID
	}
	if opts.ID != "" && len(got) == 0 {
		if deniedFound {
			s.auditReadDenial(ctx, id, deniedScope, scope, opts.ID, "permission_denied", requestID, map[string]any{})
		} else {
			// A state/type filter mismatch on the caller's own notice is not a
			// denial. Only audit a true missing, non-owned or permission-denied
			// direct lookup.
			owned, found, getErr := s.Store.GetNotice(ctx, tenantID, userID, opts.ID)
			if getErr != nil {
				return ListResult{}, collabv1.ErrInternal()
			}
			if !found {
				s.auditReadDenial(ctx, id, collabv1.Scope{}, scope, opts.ID, "not_found_or_denied", requestID, map[string]any{})
			} else {
				if s.Events != nil {
					ev, evFound, evErr := s.Events.GetEvent(ctx, tenantID, owned.EventID)
					if evErr != nil {
						return ListResult{}, collabv1.ErrInternal()
					}
					if evFound {
						if typ, classified := Classify(ev); classified {
							allowed, authErr := s.authorizeNoticeRead(ctx, id, ev, typ)
							if authErr != nil {
								return ListResult{}, authErr
							}
							if !allowed {
								s.auditReadDenial(ctx, id, owned.Scope, scope, opts.ID, "permission_denied", requestID, map[string]any{})
							}
						}
					}
				}
			}
		}
	}
	result := ListResult{Items: make([]NoticeView, 0, len(got))}
	if len(got) > limit {
		result.HasMore = true
		got = got[:limit]
		if len(got) > 0 {
			last := got[len(got)-1]
			result.NextSortKey = last.rec.CreatedAt.UTC().Format(time.RFC3339Nano)
			result.NextID = last.rec.ID
		}
	}
	for _, item := range got {
		result.Items = append(result.Items, item.view)
	}
	return result, nil
}

func (s *Service) loadEvents(ctx context.Context, tenantID string, ids []string) (map[string]trace.EventEnvelope, error) {
	if len(ids) == 0 {
		return map[string]trace.EventEnvelope{}, nil
	}
	if s == nil || s.Events == nil {
		return nil, fmt.Errorf("notice event reader is required")
	}
	if batch, ok := s.Events.(trace.EventBatchReader); ok {
		return batch.GetEvents(ctx, tenantID, ids)
	}
	out := make(map[string]trace.EventEnvelope, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		ev, found, err := s.Events.GetEvent(ctx, tenantID, id)
		if err != nil {
			return nil, err
		}
		if found {
			out[id] = ev
		}
	}
	return out, nil
}

func (s *Service) auditReadDenial(ctx context.Context, id collabv1.Identity, recordScope, requestedScope collabv1.Scope, noticeID, reason, requestID string, metadata map[string]any) {
	if s == nil || s.Audit == nil {
		return
	}
	scope := requestedScope
	if recordScope.TenantID != "" {
		scope = recordScope
	}
	actorType := id.ActorType
	if actorType == "" {
		actorType = "user"
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	targetID := noticeID
	if reason == "not_found_or_denied" {
		// Hidden or missing ids must not leak another user's notice id into
		// the caller's audit row.
		targetID = ""
	}
	s.Audit.Record(ctx, collabv1.AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    collabv1.AuditCategoryCollab,
		Action:      "notice.read",
		ActorType:   actorType,
		ActorID:     id.ActorID(),
		TargetType:  "notice",
		TargetID:    targetID,
		Result:      "denied",
		ReasonCode:  reason,
		RequestID:   requestID,
		Metadata:    metadata,
	})
}

// MetaForNotice loads one own notice for the object route guard and checks
// that the caller can still read the underlying business object. Hidden or
// inaccessible notices return NOT_FOUND so existence is not revealed.
func (s *Service) MetaForNotice(ctx context.Context, id collabv1.Identity, noticeID string) (*collabv1.ResourceMeta, *collabv1.Error) {
	if s == nil || s.Store == nil {
		return nil, collabv1.ErrInternal()
	}
	tenantID := id.TenantID
	userID := noticeUserID(id)
	if !canonicalUUID(tenantID) || !canonicalUUID(userID) || !canonicalUUID(noticeID) {
		return nil, collabv1.ErrNotFound()
	}
	rec, found, err := s.Store.GetNotice(ctx, tenantID, userID, noticeID)
	if err != nil {
		return nil, collabv1.ErrInternal()
	}
	if !found {
		return nil, collabv1.ErrNotFound()
	}
	if s.Events == nil {
		return nil, collabv1.ErrInternal()
	}
	ev, found, err := s.Events.GetEvent(ctx, tenantID, rec.EventID)
	if err != nil {
		return nil, collabv1.ErrInternal()
	}
	if !found {
		return nil, collabv1.ErrNotFound()
	}
	typ, ok := Classify(ev)
	if !ok {
		return nil, collabv1.ErrNotFound()
	}
	allowed, authErr := s.authorizeNoticeRead(ctx, id, ev, typ)
	if authErr != nil {
		return nil, authErr
	}
	if !allowed {
		return nil, collabv1.ErrNotFound()
	}
	state := NoticeStateUnread
	if rec.ReadAt != nil {
		state = NoticeStateRead
	}
	return &collabv1.ResourceMeta{
		ID:             rec.ID,
		Kind:           "notice",
		Subtype:        string(typ),
		Scope:          rec.Scope,
		State:          state,
		Rev:            rec.Rev,
		AllowedActions: []string{},
	}, nil
}

// MarkRead marks the caller's own notice as read at expectedRev. Repeating the
// request after the notice is already read returns the current read view
// without changing rev or emitting a duplicate audit record.
func (s *Service) MarkRead(ctx context.Context, id collabv1.Identity, noticeID string, expectedRev int64, requestID string) (NoticeView, *collabv1.Error) {
	if s == nil || s.Store == nil || s.Events == nil {
		return NoticeView{}, collabv1.ErrInternal()
	}
	tenantID := id.TenantID
	userID := noticeUserID(id)
	if !canonicalUUID(tenantID) || !canonicalUUID(userID) {
		return NoticeView{}, collabv1.ErrInternal()
	}
	if !canonicalUUID(noticeID) {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	rec, found, err := s.Store.GetNotice(ctx, tenantID, userID, noticeID)
	if err != nil {
		return NoticeView{}, collabv1.ErrInternal()
	}
	if !found {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	ev, found, err := s.Events.GetEvent(ctx, tenantID, rec.EventID)
	if err != nil {
		return NoticeView{}, collabv1.ErrInternal()
	}
	if !found {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	typ, ok := Classify(ev)
	if !ok {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	allowed, authErr := s.authorizeNoticeRead(ctx, id, ev, typ)
	if authErr != nil {
		return NoticeView{}, authErr
	}
	if !allowed {
		s.auditReadDenial(ctx, id, rec.Scope, rec.Scope, noticeID, "permission_denied", requestID, map[string]any{
			"notice_type": string(typ),
			"event_type":  ev.Type,
		})
		return NoticeView{}, collabv1.ErrNotFound()
	}
	view, ok := BuildView(rec, ev)
	if !ok {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	if rec.ReadAt != nil {
		if expectedRev != rec.Rev {
			return NoticeView{}, collabv1.ErrRevConflict("")
		}
		return view, nil
	}
	now := s.now()
	updatedBy := id.ActorID()
	if !canonicalUUID(updatedBy) {
		updatedBy = userID
	}
	updated, changed, err := s.Store.UpdateNoticeRead(ctx, tenantID, userID, noticeID, expectedRev, now, updatedBy)
	if err != nil {
		return NoticeView{}, collabv1.ErrInternal()
	}
	if !changed {
		if updated.ID == "" {
			// Not found or no longer owned; distinguish only via a re-read.
			current, nowFound, getErr := s.Store.GetNotice(ctx, tenantID, userID, noticeID)
			if getErr != nil {
				return NoticeView{}, collabv1.ErrInternal()
			}
			if !nowFound {
				return NoticeView{}, collabv1.ErrNotFound()
			}
			if current.ReadAt != nil && current.Rev == expectedRev {
				view, ok := BuildView(current, ev)
				if !ok {
					return NoticeView{}, collabv1.ErrNotFound()
				}
				return view, nil
			}
			return NoticeView{}, collabv1.ErrRevConflict("")
		}
		return NoticeView{}, collabv1.ErrRevConflict("")
	}
	view, ok = BuildView(updated, ev)
	if !ok {
		return NoticeView{}, collabv1.ErrNotFound()
	}
	if s.Audit != nil {
		actorType := id.ActorType
		if actorType == "" {
			actorType = "user"
		}
		s.Audit.Record(ctx, collabv1.AuditRecord{
			OccurredAt:  now,
			TenantID:    rec.Scope.TenantID,
			WorkspaceID: rec.Scope.WorkspaceID,
			ProjectID:   rec.Scope.ProjectID,
			Category:    collabv1.AuditCategoryCollab,
			Action:      "notice.read",
			ActorType:   actorType,
			ActorID:     id.ActorID(),
			TargetType:  "notice",
			TargetID:    rec.ID,
			Result:      "success",
			RequestID:   requestID,
			Metadata: map[string]any{
				"notice_type": string(typ),
				"event_type":  ev.Type,
			},
		})
	}
	return view, nil
}

var _ trace.EventSubscriber = (*Service)(nil)
var _ trace.EventTxSubscriber = (*Service)(nil)
var _ trace.EventCommitHook = (*Service)(nil)
var _ trace.FailureNotifier = (*Service)(nil)
