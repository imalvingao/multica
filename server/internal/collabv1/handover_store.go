package collabv1

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// HandoverCreateResult is returned by HandoverStore.Create.
type HandoverCreateResult struct {
	Record HandoverRecord
	Event  HandoverEvent
}

// HandoverDecisionInput is one atomic decision command. ActorKind is the
// identity class ("user" or "agent") and ActorID is the actor UUID (the agent
// id for agent principals).
type HandoverDecisionInput struct {
	TenantID    string
	HandoverID  string
	ExpectedRev int64
	Action      string
	ActorKind   string
	ActorID     string
	ActorTaskID string
	Reason      string
	Now         time.Time
}

// HandoverDecisionResult is returned by HandoverStore.Decide.
type HandoverDecisionResult struct {
	Record             HandoverRecord
	Event              HandoverEvent
	Action             string
	DecidedBy          string
	DecidedAt          time.Time
	UpdatedRequirement *RequirementRecord
}

// HandoverStore persists handover orders, frozen recipients, their decision
// history, and the immutable events/outbox/notices each action emits.
type HandoverStore interface {
	Create(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time) (HandoverCreateResult, *Error)
	GetByID(ctx context.Context, id string) (HandoverRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter HandoverFilter) ([]HandoverRecord, *Error)
	Decide(ctx context.Context, in HandoverDecisionInput) (HandoverDecisionResult, *Error)
	ListEvents(ctx context.Context, tenantID, stream string) ([]HandoverEvent, *Error)
	ListNotices(ctx context.Context, tenantID, userID string) ([]HandoverNotice, *Error)
}

type handoverDecisionPlan struct {
	Action         string
	Status         string
	Recipients     []HandoverRecipientRecord
	Complete       bool
	Accepted       []Receiver
	Remaining      []Receiver
	CloseReason    string
	EventType      string
	NoticeUsers    []string
	RemindCount    int
	LastRemindedAt *time.Time
	DecidedAt      time.Time
}

func handoverNoticeUsers(rec HandoverRecord, recipients []HandoverRecipientRecord, includeInitiator bool, pendingOnly bool) []string {
	users := make([]string, 0, len(recipients)+1)
	add := func(id string) {
		if ValidUUID(id) {
			users = append(users, id)
		}
	}
	if includeInitiator && rec.CreatedByKind != "agent" {
		add(rec.CreatedBy)
	}
	for _, r := range recipients {
		if r.Kind != "user" {
			continue
		}
		if pendingOnly && r.Decision != HandoverRecipientPending {
			continue
		}
		add(r.IDRef)
	}
	return dedupeStrings(users)
}

func pendingReceivers(recipients []HandoverRecipientRecord) []Receiver {
	out := make([]Receiver, 0, len(recipients))
	for _, r := range recipients {
		if r.Decision == HandoverRecipientPending {
			out = append(out, Receiver{Kind: r.Kind, ID: r.IDRef})
		}
	}
	return out
}

func acceptedHandoverReceivers(recipients []HandoverRecipientRecord) []Receiver {
	out := make([]Receiver, 0, len(recipients))
	for _, r := range recipients {
		if r.Decision == HandoverRecipientAccepted {
			out = append(out, Receiver{Kind: r.Kind, ID: r.IDRef})
		}
	}
	return out
}

// planHandoverDecision validates one decision against the given record and
// computes the next handover state without mutating anything. It is shared by
// the service (pre-validation) and both stores (authoritative under the lock).
func planHandoverDecision(rec HandoverRecord, in HandoverDecisionInput) (handoverDecisionPlan, *Error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	action := strings.TrimSpace(in.Action)
	switch action {
	case HandoverActionAccept, HandoverActionReject, HandoverActionRevoke, HandoverActionRemind:
	default:
		return handoverDecisionPlan{}, ErrInvalidField("action", "action must be accept, reject, revoke or remind")
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) > maxHandoverReasonBytes {
		return handoverDecisionPlan{}, ErrInvalidField("reason", "reason must be at most 4000 characters")
	}
	if !handoverActive(rec.Status) {
		return handoverDecisionPlan{}, ErrInvalidEdge(fmt.Sprintf("handover is already %s", rec.Status))
	}
	recipients := make([]HandoverRecipientRecord, 0, len(rec.Recipients))
	for _, r := range rec.Recipients {
		cp := r
		if r.DecidedAt != nil {
			t := *r.DecidedAt
			cp.DecidedAt = &t
		}
		recipients = append(recipients, cp)
	}
	plan := handoverDecisionPlan{
		Action:     action,
		Status:     rec.Status,
		Recipients: recipients,
		DecidedAt:  now,
	}

	switch action {
	case HandoverActionAccept, HandoverActionReject:
		idx := -1
		for i := range recipients {
			if recipients[i].Kind == in.ActorKind && recipients[i].IDRef == in.ActorID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return handoverDecisionPlan{}, ErrDenied("only an assigned recipient can decide this handover")
		}
		if recipients[idx].Decision != HandoverRecipientPending {
			return handoverDecisionPlan{}, ErrInvalidEdge(fmt.Sprintf("recipient has already %s this handover", recipients[idx].Decision))
		}
		if action == HandoverActionReject && reason == "" {
			return handoverDecisionPlan{}, ErrInvalidField("reason", "reason is required for reject")
		}
		decidedAt := now
		recipients[idx].DecidedAt = &decidedAt
		recipients[idx].Reason = reason
		recipients[idx].Rev++
		if action == HandoverActionAccept {
			recipients[idx].Decision = HandoverRecipientAccepted
			plan.Remaining = pendingReceivers(recipients)
			if len(plan.Remaining) == 0 {
				plan.Status = HandoverStatusAccepted
				plan.Complete = true
				plan.Accepted = acceptedHandoverReceivers(recipients)
				plan.EventType = "handover.accepted"
				plan.NoticeUsers = handoverNoticeUsers(rec, recipients, true, false)
			} else {
				plan.Status = HandoverStatusPartiallyAccepted
				plan.EventType = "handover.partially_accepted"
				plan.NoticeUsers = handoverNoticeUsers(rec, recipients, true, false)
				// Only the initiator needs to know about a partial accept.
				initiator := []string{}
				if rec.CreatedByKind != "agent" && ValidUUID(rec.CreatedBy) {
					initiator = append(initiator, rec.CreatedBy)
				}
				plan.NoticeUsers = initiator
			}
		} else {
			recipients[idx].Decision = HandoverRecipientRejected
			for i := range recipients {
				if recipients[i].Decision == HandoverRecipientPending {
					recipients[i].Decision = HandoverRecipientInvalidated
					recipients[i].DecidedAt = nil
				}
			}
			plan.Status = HandoverStatusRejected
			plan.CloseReason = reason
			plan.Remaining = []Receiver{}
			plan.EventType = "handover.rejected"
			plan.NoticeUsers = handoverNoticeUsers(rec, recipients, true, false)
		}
	case HandoverActionRevoke:
		if !handoverInitiatorMatches(rec, in.ActorKind, in.ActorID) {
			return handoverDecisionPlan{}, ErrDenied("only the initiator can revoke this handover")
		}
		if reason == "" {
			return handoverDecisionPlan{}, ErrInvalidField("reason", "reason is required for revoke")
		}
		for i := range recipients {
			if recipients[i].Decision == HandoverRecipientPending {
				recipients[i].Decision = HandoverRecipientInvalidated
				recipients[i].DecidedAt = nil
			}
		}
		plan.Status = HandoverStatusRevoked
		plan.CloseReason = reason
		plan.Remaining = []Receiver{}
		plan.EventType = "handover.revoked"
		plan.NoticeUsers = handoverNoticeUsers(rec, recipients, false, false)
	case HandoverActionRemind:
		if !handoverInitiatorMatches(rec, in.ActorKind, in.ActorID) {
			return handoverDecisionPlan{}, ErrDenied("only the initiator can remind pending recipients")
		}
		if rec.LastRemindedAt != nil && now.Before(rec.LastRemindedAt.Add(HandoverRemindCooldown)) {
			return handoverDecisionPlan{}, ErrRateLimit()
		}
		plan.RemindCount = rec.RemindCount + 1
		remindedAt := now
		plan.LastRemindedAt = &remindedAt
		plan.Remaining = pendingReceivers(recipients)
		plan.EventType = "handover.reminded"
		plan.NoticeUsers = handoverNoticeUsers(rec, recipients, false, true)
	}
	plan.Recipients = recipients
	return plan, nil
}

func handoverEventRefs(rec HandoverRecord) map[string]any {
	refs := map[string]any{
		"handover_id":  rec.ID,
		"subject_kind": rec.SubjectKind,
		"subject_id":   rec.SubjectID,
		"source_state": rec.FromState,
		"to_state":     rec.ToState,
	}
	if rec.SubjectKind == "requirement" {
		refs["requirement_id"] = rec.SubjectID
	}
	return refs
}

func buildHandoverCreatedEvent(rec HandoverRecord, actorKind, actorID string, now time.Time) HandoverEvent {
	all := make([]Receiver, 0, len(rec.Recipients))
	for _, r := range rec.Recipients {
		all = append(all, Receiver{Kind: r.Kind, ID: r.IDRef})
	}
	payload := map[string]any{
		"handover_id":         rec.ID,
		"subject":             map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID},
		"source_state":        rec.FromState,
		"to_state":            rec.ToState,
		"status":              rec.Status,
		"receivers":           receiverPayload(all),
		"remaining_receivers": receiverPayload(all),
		"created_by":          rec.CreatedBy,
		"comment_present":     strings.TrimSpace(rec.Comment) != "",
	}
	return HandoverEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      "handover.created",
		Actor:     map[string]any{"type": actorKind, "id": actorID},
		Source:    "demand",
		Refs:      handoverEventRefs(rec),
		Payload:   payload,
		At:        now.UTC(),
		CreatedBy: actorID,
	}
}

func buildHandoverDecisionEvent(rec HandoverRecord, plan handoverDecisionPlan, actorKind, actorID string, updatedReq *RequirementRecord, now time.Time) HandoverEvent {
	actorKindValue := actorKind
	if actorKindValue == "" {
		actorKindValue = "user"
	}
	subject := map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID}
	payload := map[string]any{
		"handover_id":         rec.ID,
		"subject":             subject,
		"source_state":        rec.FromState,
		"to_state":            rec.ToState,
		"status":              rec.Status,
		"decided_by":          actorID,
		"remaining_receivers": receiverPayload(plan.Remaining),
		"reason_present":      strings.TrimSpace(rec.CloseReason) != "",
	}
	switch plan.EventType {
	case "handover.accepted":
		sourceVersion := int64(1)
		if updatedReq != nil {
			sourceVersion = updatedReq.Rev
		}
		payload["receivers"] = receiverPayload(plan.Accepted)
		payload["source_version"] = sourceVersion
		payload["proof"] = nil
		delete(payload, "decided_by")
		delete(payload, "remaining_receivers")
		delete(payload, "reason_present")
	case "handover.partially_accepted":
		payload["recipient"] = map[string]any{"kind": actorKind, "id": actorID}
		payload["decided_by"] = actorID
	case "handover.rejected":
		payload["rejected_by"] = actorID
		delete(payload, "reason_present")
		payload["reason_present"] = true
	case "handover.revoked":
		payload["revoked_by"] = actorID
		delete(payload, "reason_present")
		payload["reason_present"] = true
	case "handover.reminded":
		payload["reminded_by"] = actorID
		payload["remind_count"] = rec.RemindCount
		delete(payload, "decided_by")
		delete(payload, "reason_present")
	}
	return HandoverEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      plan.EventType,
		Actor:     map[string]any{"type": actorKindValue, "id": actorID},
		Source:    "demand",
		Refs:      handoverEventRefs(rec),
		Payload:   payload,
		At:        now.UTC(),
		CreatedBy: actorID,
	}
}

// ---- in-memory store ----

// MemoryHandoverStore is a concurrency-safe in-memory HandoverStore used by
// contract and handler tests. It coordinates requirement lock transitions with
// the injected RequirementStore and NoteStore.
type MemoryHandoverStore struct {
	mu                sync.Mutex
	records           map[string]HandoverRecord
	events            []HandoverEvent
	notices           []HandoverNotice
	outbox            []map[string]any
	requirements      RequirementStore
	notes             NoteStore
	requirementEvents RequirementEventAppender
}

func NewMemoryHandoverStore(requirements RequirementStore, notes NoteStore) *MemoryHandoverStore {
	return &MemoryHandoverStore{
		records:      map[string]HandoverRecord{},
		requirements: requirements,
		notes:        notes,
	}
}

func (s *MemoryHandoverStore) SetRequirementEventAppender(appender RequirementEventAppender) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.requirementEvents = appender
	s.mu.Unlock()
}

func (s *MemoryHandoverStore) nextEventSeqLocked(tenantID, stream string) int64 {
	var max int64
	for _, ev := range s.events {
		if ev.TenantID == tenantID && ev.Stream == stream && ev.Seq > max {
			max = ev.Seq
		}
	}
	return max + 1
}

func (s *MemoryHandoverStore) appendEventLocked(ev HandoverEvent, noticeUsers []string) HandoverEvent {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	ev.Seq = s.nextEventSeqLocked(ev.TenantID, ev.Stream)
	s.events = append(s.events, ev)
	s.outbox = append(s.outbox, map[string]any{
		"tenant_id":   ev.TenantID,
		"event_id":    ev.ID,
		"destination": "webhook",
		"status":      "pending",
	})
	for _, user := range dedupeStrings(noticeUsers) {
		if !ValidUUID(user) {
			continue
		}
		s.notices = append(s.notices, HandoverNotice{
			ID:        uuid.NewString(),
			TenantID:  ev.TenantID,
			Scope:     ev.Scope,
			EventID:   ev.ID,
			UserID:    user,
			CreatedAt: ev.At,
		})
	}
	return ev
}

func (s *MemoryHandoverStore) Create(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time) (HandoverCreateResult, *Error) {
	return s.CreateWithGuard(ctx, rec, actorKind, actorID, now, nil)
}

func (s *MemoryHandoverStore) CreateWithGuard(ctx context.Context, rec HandoverRecord, actorKind, actorID string, now time.Time, guard RequirementWriteGuard) (HandoverCreateResult, *Error) {
	if s == nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	if s.requirements == nil {
		return HandoverCreateResult{}, ErrInternal()
	}
	if rec.SubjectKind != "requirement" {
		return HandoverCreateResult{}, ErrInvalidField("subject.kind", "unsupported handover subject kind")
	}
	// Coordinate with in-memory gate create and requirement write guards on the
	// same requirement stripe so guard checks and lock acquisition are atomic.
	unlock := lockRequirementSubject(rec.Scope.TenantID, rec.SubjectID)
	defer unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.records {
		if existing.Scope.TenantID == rec.Scope.TenantID && existing.SubjectKind == rec.SubjectKind &&
			existing.SubjectID == rec.SubjectID && handoverActive(existing.Status) {
			return HandoverCreateResult{}, ErrHandoverLocked("subject already has an in-flight handover")
		}
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	current, getErr := s.requirements.GetByID(ctx, rec.SubjectID)
	if getErr != nil {
		return HandoverCreateResult{}, getErr
	}
	if current.Scope.TenantID != rec.Scope.TenantID {
		return HandoverCreateResult{}, ErrNotFound()
	}
	if current.Archived() {
		return HandoverCreateResult{}, requirementArchivedError()
	}
	if current.HandoverLockID != "" {
		return HandoverCreateResult{}, requirementLockedError()
	}
	if rec.SubjectRev != 0 && current.Rev != rec.SubjectRev {
		return HandoverCreateResult{}, ErrRevConflict("")
	}
	if guard != nil {
		if guardErr := guard(ctx, cloneRequirementRecord(current)); guardErr != nil {
			return HandoverCreateResult{}, guardErr
		}
	}
	locked, lockErr := s.requirements.AcquireHandoverLock(ctx, rec.Scope.TenantID, rec.SubjectID, rec.ID, actorID, now)
	if lockErr != nil {
		return HandoverCreateResult{}, lockErr
	}
	_ = locked
	rec.Status = HandoverStatusPending
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.CreatedByKind = actorKind
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	rec.UpdatedBy = actorID
	rec.CreatedAt = now
	rec.UpdatedAt = now
	rec.AcceptedAt = nil
	rec.ClosedAt = nil
	rec.CloseReason = ""
	rec.RemindCount = 0
	rec.LastRemindedAt = nil
	rec.Candidate.Values = cloneValues(rec.Candidate.Values)
	recipients := make([]HandoverRecipientRecord, 0, len(rec.Recipients))
	for i, r := range rec.Recipients {
		recipients = append(recipients, HandoverRecipientRecord{
			ID:        uuid.NewString(),
			Kind:      r.Kind,
			IDRef:     r.IDRef,
			Decision:  HandoverRecipientPending,
			Position:  i,
			Rev:       1,
			CreatedBy: actorID,
			UpdatedBy: actorID,
			CreatedAt: now,
			UpdatedAt: now,
		})
	}
	rec.Recipients = recipients
	event := buildHandoverCreatedEvent(rec, rec.CreatedByKind, actorID, now)
	notices := handoverNoticeUsers(rec, recipients, false, true)
	event = s.appendEventLocked(event, notices)
	s.records[rec.ID] = cloneHandoverRecord(rec)
	return HandoverCreateResult{Record: cloneHandoverRecord(rec), Event: event}, nil
}

func (s *MemoryHandoverStore) GetByID(_ context.Context, id string) (HandoverRecord, *Error) {
	if s == nil {
		return HandoverRecord{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return HandoverRecord{}, ErrNotFound()
	}
	return cloneHandoverRecord(rec), nil
}

func (s *MemoryHandoverStore) List(_ context.Context, tenantID string, scope Scope, filter HandoverFilter) ([]HandoverRecord, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HandoverRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !handoverMatchesFilter(rec, filter) {
			continue
		}
		out = append(out, cloneHandoverRecord(rec))
	}
	sortHandoverRecords(out)
	return out, nil
}

func (s *MemoryHandoverStore) recordSubjectLockKey(handoverID string) (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec, ok := s.records[handoverID]; ok {
		return rec.Scope.TenantID, rec.SubjectID
	}
	return "", ""
}

func (s *MemoryHandoverStore) Decide(ctx context.Context, in HandoverDecisionInput) (HandoverDecisionResult, *Error) {
	return s.DecideWithGuard(ctx, in, nil)
}

func (s *MemoryHandoverStore) DecideWithGuard(ctx context.Context, in HandoverDecisionInput, guard RequirementWriteGuard) (HandoverDecisionResult, *Error) {
	if s == nil {
		return HandoverDecisionResult{}, ErrInternal()
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	in.Now = now
	tenantID, subjectID := s.recordSubjectLockKey(in.HandoverID)
	if subjectID != "" {
		unlock := lockRequirementSubject(tenantID, subjectID)
		defer unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[in.HandoverID]
	if !ok || (in.TenantID != "" && existing.Scope.TenantID != in.TenantID) {
		return HandoverDecisionResult{}, ErrNotFound()
	}
	if existing.Rev != in.ExpectedRev {
		return HandoverDecisionResult{}, ErrRevConflict("")
	}
	plan, perr := planHandoverDecision(existing, in)
	if perr != nil {
		return HandoverDecisionResult{}, perr
	}
	updated := cloneHandoverRecord(existing)
	var updatedReq *RequirementRecord
	var requirementEventReceipt *RequirementEventReceipt
	switch plan.Action {
	case HandoverActionAccept:
		if plan.Complete {
			if s.requirements == nil {
				return HandoverDecisionResult{}, ErrInternal()
			}
			current, getErr := s.requirements.GetByID(ctx, existing.SubjectID)
			if getErr != nil {
				return HandoverDecisionResult{}, getErr
			}
			if current.Archived() {
				return HandoverDecisionResult{}, requirementArchivedError()
			}
			if current.HandoverLockID == "" || current.HandoverLockID != existing.ID {
				return HandoverDecisionResult{}, requirementLockedError()
			}
			if guard != nil {
				if guardErr := guard(ctx, cloneRequirementRecord(current)); guardErr != nil {
					return HandoverDecisionResult{}, guardErr
				}
			}
			var restore func()
			if undo := requirementUndoFor(s.requirements); undo != nil {
				restore = undo.SnapshotRecord(current.ID)
			}
			candidate := cloneRequirementRecord(current)
			candidate.Title = existing.Candidate.Title
			candidate.Owner = existing.Candidate.Owner
			candidate.Priority = existing.Candidate.Priority
			candidate.Values = cloneValues(existing.Candidate.Values)
			candidate.State = existing.ToState
			var note *NoteRecord
			if strings.TrimSpace(existing.Comment) != "" {
				note = &NoteRecord{Kind: NoteKindTransition, Body: existing.Comment}
			}
			completed, createdNote, completeErr := s.requirements.CompleteHandover(ctx, existing.Scope.TenantID, existing.SubjectID, existing.ID, candidate, in.ActorID, now, note, s.notes)
			if completeErr != nil {
				return HandoverDecisionResult{}, completeErr
			}
			if s.requirementEvents != nil {
				noteID := ""
				if createdNote != nil {
					noteID = createdNote.ID
				}
				reopen := isClosedRequirementState(existing.FromState) && !isClosedRequirementState(existing.ToState)
				ev := newRequirementTransitionedEvent(
					completed,
					existing.FromState,
					existing.ToState,
					noteID,
					existing.ID,
					reopen,
					requirementChangedFields(current, completed),
					requirementActorFromParts(in.ActorKind, in.ActorID, in.ActorTaskID),
					traceFromContext(ctx),
					now,
				)
				receipt, evErr := appendRequirementEvent(ctx, s.requirementEvents, nil, ev)
				if evErr != nil {
					if restore != nil {
						restore()
					}
					undoCreatedNote(s.notes, createdNote)
					return HandoverDecisionResult{}, evErr
				}
				if receipt.EventID != "" {
					requirementEventReceipt = &receipt
				}
			}
			updatedReq = &completed
		}
	case HandoverActionReject, HandoverActionRevoke:
		if s.requirements == nil {
			return HandoverDecisionResult{}, ErrInternal()
		}
		released, releaseErr := s.requirements.ReleaseHandoverLock(ctx, existing.Scope.TenantID, existing.SubjectID, existing.ID, in.ActorID, now)
		if releaseErr != nil {
			return HandoverDecisionResult{}, releaseErr
		}
		updatedReq = &released
	}
	updated.Status = plan.Status
	updated.Recipients = plan.Recipients
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	updated.CloseReason = plan.CloseReason
	if plan.RemindCount > existing.RemindCount {
		updated.RemindCount = plan.RemindCount
	}
	if plan.LastRemindedAt != nil {
		t := *plan.LastRemindedAt
		updated.LastRemindedAt = &t
	}
	switch plan.Status {
	case HandoverStatusAccepted:
		t := now
		updated.AcceptedAt = &t
		updated.ClosedAt = &t
	case HandoverStatusRejected, HandoverStatusRevoked:
		updated.AcceptedAt = nil
		t := now
		updated.ClosedAt = &t
	}
	eventActorKind := in.ActorKind
	if eventActorKind == "" {
		eventActorKind = "user"
	}
	event := buildHandoverDecisionEvent(updated, plan, eventActorKind, in.ActorID, updatedReq, now)
	event = s.appendEventLocked(event, plan.NoticeUsers)
	s.records[updated.ID] = cloneHandoverRecord(updated)
	if requirementEventReceipt != nil {
		deliverRequirementEvents(ctx, s.requirementEvents, []RequirementEventReceipt{*requirementEventReceipt})
	}
	return HandoverDecisionResult{
		Record:             cloneHandoverRecord(updated),
		Event:              event,
		Action:             plan.Action,
		DecidedBy:          in.ActorID,
		DecidedAt:          now,
		UpdatedRequirement: updatedReq,
	}, nil
}

func (s *MemoryHandoverStore) ListEvents(_ context.Context, tenantID, stream string) ([]HandoverEvent, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HandoverEvent, 0)
	for _, ev := range s.events {
		if ev.TenantID == tenantID && (stream == "" || ev.Stream == stream) {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *MemoryHandoverStore) ListNotices(_ context.Context, tenantID, userID string) ([]HandoverNotice, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HandoverNotice, 0)
	for _, notice := range s.notices {
		if notice.TenantID == tenantID && (userID == "" || notice.UserID == userID) {
			out = append(out, notice)
		}
	}
	return out, nil
}

// AllEvents returns a copy of every event for assertions.
func (s *MemoryHandoverStore) AllEvents() []HandoverEvent {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]HandoverEvent, len(s.events))
	copy(out, s.events)
	return out
}
