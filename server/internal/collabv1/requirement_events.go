package collabv1

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Requirement lifecycle process-event types. Both are part of the
// EventCoverageManifest requirement_change class and are written on stream
// requirement:<id> with source demand.
const (
	RequirementEventUpdated      = "demand.requirement.updated"
	RequirementEventTransitioned = "demand.requirement.transitioned"

	// RequirementEventSchemaVersion is the requirement event payload schema
	// version.
	RequirementEventSchemaVersion = "v0.1"

	RequirementActionCreated      = "created"
	RequirementActionUpdated      = "updated"
	RequirementActionArchived     = "archived"
	RequirementActionTransitioned = "transitioned"
)

// RequirementEvent describes one requirement lifecycle process event emitted
// atomically with the requirement write that produced it.
type RequirementEvent struct {
	Type          string
	Action        string
	Requirement   RequirementRecord
	FromState     string
	ToState       string
	ChangedFields []string
	NoteID        string
	HandoverID    string
	Reopen        bool
	Actor         EventActor
	OccurredAt    time.Time
	TraceID       string
}

// RequirementEventReceipt identifies an appended requirement event and carries
// the adapter-specific envelope needed for best-effort post-commit delivery.
type RequirementEventReceipt struct {
	EventID  string
	Envelope any
}

// RequirementEventAppender appends requirement lifecycle events inside the
// caller-owned transaction so the requirement write and its process event,
// outbox and notice fan-out commit or roll back together. Deliver runs after a
// successful commit and must be best-effort only.
type RequirementEventAppender interface {
	AppendRequirementEventTx(ctx context.Context, tx pgx.Tx, ev RequirementEvent) (RequirementEventReceipt, error)
	DeliverRequirementEvent(ctx context.Context, receipt RequirementEventReceipt)
}

// MemoryRequirementEventAppender records requirement events in memory for
// tests. The optional Err field simulates an append failure.
type MemoryRequirementEventAppender struct {
	mu     sync.Mutex
	events []RequirementEvent
	Err    error
}

func NewMemoryRequirementEventAppender() *MemoryRequirementEventAppender {
	return &MemoryRequirementEventAppender{}
}

func (a *MemoryRequirementEventAppender) AppendRequirementEventTx(_ context.Context, tx pgx.Tx, ev RequirementEvent) (RequirementEventReceipt, error) {
	if a == nil {
		return RequirementEventReceipt{}, ErrInternal()
	}
	if a.Err != nil {
		return RequirementEventReceipt{}, a.Err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	ev.ChangedFields = append([]string(nil), ev.ChangedFields...)
	a.events = append(a.events, ev)
	return RequirementEventReceipt{EventID: uuid.NewString(), Envelope: ev}, nil
}

func (a *MemoryRequirementEventAppender) DeliverRequirementEvent(context.Context, RequirementEventReceipt) {
}

func (a *MemoryRequirementEventAppender) Events() []RequirementEvent {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]RequirementEvent, len(a.events))
	copy(out, a.events)
	return out
}

func (a *MemoryRequirementEventAppender) Reset() {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.events = nil
	a.mu.Unlock()
}

// requirementActorFromIdentity builds the process-event actor for a request
// identity. Humans map to user actors; agent task credentials map to agent
// actors with their task id.
func requirementActorFromIdentity(ident Identity) EventActor {
	actorID, _ := uuid.Parse(strings.TrimSpace(ident.ActorID()))
	return eventActorFromIdentity(ident, actorID)
}

// requirementActorFromParts builds an actor for store-level transitions where
// only the actor kind/id (and optional task id) are available.
func requirementActorFromParts(kind, id, taskID string) EventActor {
	actor := EventActor{Type: "user"}
	if actorID, err := uuid.Parse(strings.TrimSpace(id)); err == nil {
		actor.ID = actorID
	}
	if kind == "agent" {
		actor.Type = "agent"
		if task, err := uuid.Parse(strings.TrimSpace(taskID)); err == nil {
			actor.TaskID = &task
		}
	}
	return actor
}

func requirementEventActorObject(actor EventActor) map[string]any {
	actorType := actor.Type
	if actorType == "" {
		actorType = "user"
	}
	out := map[string]any{"type": actorType}
	if actor.ID == uuid.Nil {
		out["id"] = nil
	} else {
		out["id"] = actor.ID.String()
	}
	if actorType == "agent" && actor.TaskID != nil {
		out["task_id"] = actor.TaskID.String()
	}
	return out
}

func requirementNullableString(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func requirementArchivedAt(rec RequirementRecord) any {
	if rec.ArchivedAt == nil {
		return nil
	}
	return formatTime(*rec.ArchivedAt)
}

func requirementSnapshotForEvent(rec RequirementRecord) map[string]any {
	return map[string]any{
		"id":               rec.ID,
		"type":             rec.Type,
		"scope":            rec.Scope,
		"title":            rec.Title,
		"owner":            requirementNullableString(rec.Owner),
		"priority":         requirementNullableString(rec.Priority),
		"values":           cloneValues(rec.Values),
		"state":            rec.State,
		"rev":              rec.Rev,
		"template_id":      rec.TemplateID,
		"template_version": rec.TemplateVersion,
		"template_rev":     rec.TemplateRev,
		"created_by":       rec.CreatedBy,
		"updated_by":       rec.UpdatedBy,
		"created_at":       formatTime(rec.CreatedAt),
		"updated_at":       formatTime(rec.UpdatedAt),
		"archived":         rec.Archived(),
		"archived_at":      requirementArchivedAt(rec),
	}
}

// requirementStateCategory mirrors the notice contract's requirement state
// mapping so transition events carry the classification hint explicitly.
func requirementStateCategory(code string) string {
	normalized := strings.ToLower(strings.TrimSpace(code))
	switch normalized {
	case "return", "returned", "reject", "rejected", "revoke", "revoked", "send_back", "sendback", "rework", "reopened":
		return "returned"
	case "reviewing", "review_pending", "in_review", "review":
		return "review_pending"
	case "to_baseline_confirm", "baseline_review", "to_baseline", "baseline_confirm", "baseline_pending":
		return "baseline_pending"
	case "handing_over", "handover_pending", "pending_handover":
		return "handover_pending"
	case "accepting", "acceptance_pending", "pending_acceptance", "to_accept":
		return "acceptance_pending"
	default:
		return "status_changed"
	}
}

// RequirementEventPayload builds the event-type-specific payload. The full
// requirement snapshot is nested under "requirement" so top-level keys stay
// limited to identifiers, actions and state fields and never trigger notice
// recipient resolution labels such as "owner".
func RequirementEventPayload(ev RequirementEvent) map[string]any {
	rec := ev.Requirement
	toState := ev.ToState
	if toState == "" {
		toState = rec.State
	}
	changed := append([]string{}, ev.ChangedFields...)
	if changed == nil {
		changed = []string{}
	}
	sort.Strings(changed)
	payload := map[string]any{
		"action":           ev.Action,
		"schema_version":   RequirementEventSchemaVersion,
		"requirement_id":   rec.ID,
		"requirement_type": rec.Type,
		"state":            rec.State,
		"from_state":       ev.FromState,
		"to_state":         toState,
		"rev":              rec.Rev,
		"title":            rec.Title,
		"changed_fields":   changed,
		"requirement":      requirementSnapshotForEvent(rec),
	}
	if ev.Type == RequirementEventTransitioned {
		payload["reopen"] = ev.Reopen
		payload["state_category"] = requirementStateCategory(toState)
	}
	if ev.NoteID != "" {
		payload["note_id"] = ev.NoteID
	}
	if ev.HandoverID != "" {
		payload["handover_id"] = ev.HandoverID
	}
	return payload
}

// RequirementEventRefs builds the identifier-only refs object for a
// requirement lifecycle event.
func RequirementEventRefs(ev RequirementEvent) map[string]any {
	refs := map[string]any{"requirement_id": ev.Requirement.ID}
	if ev.NoteID != "" {
		refs["note_id"] = ev.NoteID
	}
	if ev.HandoverID != "" {
		refs["handover_id"] = ev.HandoverID
	}
	return refs
}

// requirementChangedFields returns the changed content field paths between two
// requirement records in stable order.
func requirementChangedFields(before, after RequirementRecord) []string {
	changed := []string{}
	add := func(field string) {
		for _, existing := range changed {
			if existing == field {
				return
			}
		}
		changed = append(changed, field)
	}
	if before.Title != after.Title {
		add("title")
	}
	if before.Owner != after.Owner {
		add("owner")
	}
	if before.Priority != after.Priority {
		add("priority")
	}
	if before.State != after.State {
		add("state")
	}
	keys := map[string]bool{}
	for key := range before.Values {
		keys[key] = true
	}
	for key := range after.Values {
		keys[key] = true
	}
	sortedKeys := make([]string, 0, len(keys))
	for key := range keys {
		sortedKeys = append(sortedKeys, key)
	}
	sort.Strings(sortedKeys)
	for _, key := range sortedKeys {
		if !requirementValueEqual(before.Values[key], after.Values[key]) {
			add("values." + key)
		}
	}
	sort.Strings(changed)
	return changed
}

func requirementValueEqual(a, b any) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	left, leftErr := json.Marshal(a)
	right, rightErr := json.Marshal(b)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return string(left) == string(right)
}

func newRequirementCreatedEvent(rec RequirementRecord, ident Identity, traceID string, now time.Time) RequirementEvent {
	changed := make([]string, 0)
	if strings.TrimSpace(rec.Title) != "" {
		changed = append(changed, "title")
	}
	if strings.TrimSpace(rec.Owner) != "" {
		changed = append(changed, "owner")
	}
	if strings.TrimSpace(rec.Priority) != "" {
		changed = append(changed, "priority")
	}
	for key := range rec.Values {
		changed = append(changed, "values."+key)
	}
	sort.Strings(changed)
	return RequirementEvent{
		Type:          RequirementEventUpdated,
		Action:        RequirementActionCreated,
		Requirement:   rec,
		FromState:     "",
		ToState:       rec.State,
		ChangedFields: changed,
		Actor:         requirementActorFromIdentity(ident),
		OccurredAt:    now,
		TraceID:       traceID,
	}
}

func newRequirementUpdatedEvent(rec RequirementRecord, changed []string, ident Identity, traceID string, now time.Time) RequirementEvent {
	return RequirementEvent{
		Type:          RequirementEventUpdated,
		Action:        RequirementActionUpdated,
		Requirement:   rec,
		FromState:     rec.State,
		ToState:       rec.State,
		ChangedFields: changed,
		Actor:         requirementActorFromIdentity(ident),
		OccurredAt:    now,
		TraceID:       traceID,
	}
}

func newRequirementArchivedEvent(rec RequirementRecord, ident Identity, traceID string, now time.Time) RequirementEvent {
	return RequirementEvent{
		Type:          RequirementEventUpdated,
		Action:        RequirementActionArchived,
		Requirement:   rec,
		FromState:     rec.State,
		ToState:       rec.State,
		ChangedFields: []string{"archived"},
		Actor:         requirementActorFromIdentity(ident),
		OccurredAt:    now,
		TraceID:       traceID,
	}
}

func newRequirementTransitionedEvent(rec RequirementRecord, fromState, toState, noteID, handoverID string, reopen bool, changed []string, actor EventActor, traceID string, now time.Time) RequirementEvent {
	if changed == nil {
		changed = []string{}
	}
	return RequirementEvent{
		Type:          RequirementEventTransitioned,
		Action:        RequirementActionTransitioned,
		Requirement:   rec,
		FromState:     fromState,
		ToState:       toState,
		ChangedFields: changed,
		NoteID:        noteID,
		HandoverID:    handoverID,
		Reopen:        reopen,
		Actor:         actor,
		OccurredAt:    now,
		TraceID:       traceID,
	}
}

// appendRequirementEvent appends one requirement event through the configured
// appender. A nil appender is treated as a no-op for fixtures that predate
// lifecycle events.
func appendRequirementEvent(ctx context.Context, appender RequirementEventAppender, tx pgx.Tx, ev RequirementEvent) (RequirementEventReceipt, *Error) {
	if appender == nil {
		return RequirementEventReceipt{}, nil
	}
	receipt, err := appender.AppendRequirementEventTx(ctx, tx, ev)
	if err != nil {
		return RequirementEventReceipt{}, ErrInternal()
	}
	return receipt, nil
}

func deliverRequirementEvents(ctx context.Context, appender RequirementEventAppender, receipts []RequirementEventReceipt) {
	if appender == nil {
		return
	}
	for _, receipt := range receipts {
		if receipt.EventID == "" {
			continue
		}
		appender.DeliverRequirementEvent(ctx, receipt)
	}
}

// requirementUndo captures an in-memory write so a failed event append can
// restore the fixture to its pre-write state.
type requirementUndo interface {
	SnapshotRecord(id string) func()
	DeleteRecord(id string)
}

func (s *MemoryRequirementStore) SnapshotRecord(id string) func() {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	rec, ok := s.records[id]
	s.mu.RUnlock()
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if ok {
			s.records[id] = cloneRequirementRecord(rec)
		} else {
			delete(s.records, id)
		}
	}
}

func (s *MemoryRequirementStore) DeleteRecord(id string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.records, id)
	s.mu.Unlock()
}

func requirementUndoFor(store RequirementStore) requirementUndo {
	if undo, ok := store.(requirementUndo); ok {
		return undo
	}
	return nil
}

// undoCreatedNote removes a freshly created in-memory transition note when the
// lifecycle event append fails; PG writes roll back with their transaction.
func undoCreatedNote(notes NoteStore, note *NoteRecord) {
	if note == nil {
		return
	}
	if deleter, ok := notes.(interface{ DeleteNote(string) }); ok {
		deleter.DeleteNote(note.ID)
	}
}

// bindRequirementEvents attaches a process-event appender to the handover
// store when it accepts lifecycle events.
func bindRequirementEvents(store HandoverStore, appender RequirementEventAppender) {
	if sink, ok := store.(interface {
		SetRequirementEventAppender(RequirementEventAppender)
	}); ok {
		sink.SetRequirementEventAppender(appender)
	}
}
