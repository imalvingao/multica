package trace

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// Context ref kinds exposed by GET /context.
const (
	ContextKindRequirementBackground = "requirement_background"
	ContextKindSolutionVersion       = "solution_version"
	ContextKindAcceptanceCriteria    = "acceptance_criteria"
	ContextKindDecision              = "decision"
	ContextKindHandover              = "handover"
	ContextKindEvidence              = "evidence"
	ContextKindEpic                  = "epic"
	ContextKindStory                 = "story"
	ContextKindCheck                 = "check"
)

// ContextRef is one authorized reference in a task context pack. Permission is
// used only for pre-filtering and is never serialized.
type ContextRef struct {
	Kind       string              `json:"kind"`
	ID         string              `json:"id"`
	Scope      collabv1.Scope      `json:"scope"`
	Title      string              `json:"title,omitempty"`
	Version    string              `json:"version,omitempty"`
	EventID    string              `json:"event_id,omitempty"`
	Permission collabv1.Permission `json:"-"`
}

// ContextSource supplies candidate business-object references for a task (for
// example requirement background, solution version, acceptance criteria,
// historical decisions, handovers and evidence). The source must return only
// candidates effective at asOf. The service still filters every candidate by
// caller permission and scope before returning it.
type ContextSource interface {
	ListContextRefs(ctx context.Context, tenantID, taskID string, asOf time.Time) ([]ContextRef, error)
}

// ContextPrincipal is the server-derived principal summary in a context pack.
type ContextPrincipal struct {
	ActorType       string `json:"actor_type"`
	ActorID         string `json:"actor_id"`
	UserID          string `json:"user_id,omitempty"`
	EffectiveUserID string `json:"effective_user_id,omitempty"`
	AgentID         string `json:"agent_id,omitempty"`
	TaskID          string `json:"task_id,omitempty"`
	TenantID        string `json:"tenant_id"`
}

// ContextPack is the contract v0.1 task context response.
type ContextPack struct {
	Principal ContextPrincipal `json:"principal"`
	Refs      []ContextRef     `json:"refs"`
	Relations []Relation       `json:"relations"`
	ValidAt   string           `json:"valid_at"`
}

// FDMReadResult groups authorized process events from the demand and execution
// sides for the same tenant and caller permissions.
type FDMReadResult struct {
	TenantID  string          `json:"tenant_id"`
	Scope     collabv1.Scope  `json:"scope"`
	Demand    []EventEnvelope `json:"demand"`
	Execution []EventEnvelope `json:"execution"`
	Counts    map[string]int  `json:"counts"`
}

// FailureReport is input for recording an observable operational failure.
type FailureReport struct {
	// EventID optionally pins the failure event ID for idempotent retries.
	// Empty keeps the default random UUID behavior.
	EventID      string
	Kind         string
	Source       string
	Scope        collabv1.Scope
	Actor        EventActor
	EntityType   string
	EntityID     string
	TaskID       string
	Reason       string
	ErrorCode    string
	Retryable    bool
	TraceID      string
	OccurredAt   time.Time
	Refs         map[string]any
	Payload      map[string]any
	BeforeRefs   []string
	AfterRefs    []string
	EvidenceRefs []string
}

// FailureNotification is delivered to the notification port after a failure
// event is persisted. T-14a consumes this port to write deduplicated notices.
type FailureNotification struct {
	EventID    string
	TenantID   string
	Kind       string
	Type       string
	Reason     string
	ErrorCode  string
	TaskID     string
	Scope      collabv1.Scope
	Refs       map[string]any
	OccurredAt string
}

// FailureNotifier is the notification trigger port for key failures.
type FailureNotifier interface {
	NotifyFailure(ctx context.Context, notification FailureNotification) error
}

// EventSubscriber consumes persisted process events for notification fan-out.
// A subscriber error is returned alongside the persisted event, matching the
// notifier contract; the event itself is never rolled back.
type EventSubscriber interface {
	HandleEvent(ctx context.Context, event EventEnvelope) error
}

// EventTxSubscriber consumes an event inside the same database transaction as
// the event append. Implementations fan out durable delivery rows before the
// transaction commits, so a source write, the immutable event and its outbox
// rows commit or roll back together.
type EventTxSubscriber interface {
	HandleEventTx(ctx context.Context, tx pgx.Tx, event EventEnvelope) error
}

// EventCommitHook is an optional best-effort hook invoked after the event and
// its delivery rows have committed. It must not be required for correctness:
// the durable outbox remains the delivery guarantee if the process stops.
type EventCommitHook interface {
	EventCommitted(ctx context.Context, event EventEnvelope)
}

// txEventAppender is implemented by event stores that can append inside a
// caller-owned transaction.
type txEventAppender interface {
	AppendTx(ctx context.Context, tx pgx.Tx, input EventInput) (EventEnvelope, error)
}

// Service coordinates event, audit, relation, context, FDM and failure ports.
type Service struct {
	Events        EventStore
	Relations     RelationStore
	Audit         AuditQuery
	AuditSink     collabv1.AuditSink
	Authorizer    *collabv1.Authorizer
	ContextSource ContextSource
	Notifier      FailureNotifier
	// Subscriber receives every event persisted through AppendEvent. Failure
	// events reported through ReportFailure are delivered to Notifier when it
	// is set, or to Subscriber when Notifier is nil, so a wired notice service
	// is invoked once per failure event. When Subscriber implements
	// EventTxSubscriber and Tx is configured, the event and subscriber rows
	// commit atomically in one transaction.
	Subscriber EventSubscriber
	// Tx supplies transactions for event append plus transactional subscriber
	// fan-out. When nil, AppendEvent falls back to an event-store-owned
	// transaction followed by a non-transactional subscriber call.
	Tx  TxBeginner
	Now func() time.Time
}

// NewService builds a trace service.
func NewService(events EventStore, relations RelationStore, audit AuditQuery, sink collabv1.AuditSink, authorizer *collabv1.Authorizer) *Service {
	return &Service{
		Events:     events,
		Relations:  relations,
		Audit:      audit,
		AuditSink:  sink,
		Authorizer: authorizer,
	}
}

func (s *Service) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// AppendEvent appends one immutable process event and notifies the configured
// subscriber. When the event store supports caller-owned transactions and the
// subscriber implements EventTxSubscriber, the event append and subscriber
// fan-out share one transaction and commit atomically. Immediate post-commit
// delivery is best-effort through EventCommitHook.
func (s *Service) AppendEvent(ctx context.Context, input EventInput) (EventEnvelope, error) {
	return s.appendEvent(ctx, input, true)
}

// AppendEventTx appends one immutable process event and invokes the
// transactional subscriber inside the caller's transaction. The caller must
// commit or roll back tx. After commit the caller should call DeliverCommitted
// to trigger best-effort immediate delivery; durable outbox rows already exist
// and are recovered by the runtime worker if the process stops.
func (s *Service) AppendEventTx(ctx context.Context, tx pgx.Tx, input EventInput) (EventEnvelope, error) {
	if s == nil || s.Events == nil {
		return EventEnvelope{}, fmt.Errorf("event store is required")
	}
	if tx == nil {
		return EventEnvelope{}, fmt.Errorf("event transaction is required")
	}
	appender, ok := s.Events.(txEventAppender)
	if !ok {
		return EventEnvelope{}, fmt.Errorf("event store does not support transactional append")
	}
	var txSub EventTxSubscriber
	if s.Subscriber != nil {
		txSub, ok = s.Subscriber.(EventTxSubscriber)
		if !ok {
			return EventEnvelope{}, fmt.Errorf("subscriber does not support transactional handling")
		}
	}
	if input.TraceID == "" {
		input.TraceID = uuid.NewString()
	}
	ev, err := appender.AppendTx(ctx, tx, input)
	if err != nil {
		return ev, err
	}
	if txSub != nil {
		if subErr := txSub.HandleEventTx(ctx, tx, ev); subErr != nil {
			return EventEnvelope{}, fmt.Errorf("notify subscriber %s: %w", ev.EventID, subErr)
		}
	}
	return ev, nil
}

// DeliverCommitted runs the subscriber's optional post-commit hook. It is
// best-effort: durable delivery rows have already committed, so errors here are
// handled by the subscriber's outbox worker instead of failing the caller.
func (s *Service) DeliverCommitted(ctx context.Context, ev EventEnvelope) {
	if s == nil || s.Subscriber == nil {
		return
	}
	if hook, ok := s.Subscriber.(EventCommitHook); ok {
		hook.EventCommitted(ctx, ev)
	}
}

func (s *Service) appendEvent(ctx context.Context, input EventInput, notifySubscriber bool) (EventEnvelope, error) {
	if s == nil || s.Events == nil {
		return EventEnvelope{}, fmt.Errorf("event store is required")
	}
	if input.TraceID == "" {
		input.TraceID = uuid.NewString()
	}
	if notifySubscriber && s.Subscriber != nil && s.Tx != nil {
		if _, txCapable := s.Subscriber.(EventTxSubscriber); txCapable {
			if _, storeTxCapable := s.Events.(txEventAppender); storeTxCapable {
				return s.appendEventTransactional(ctx, input)
			}
		}
	}
	ev, err := s.Events.Append(ctx, input)
	if err != nil {
		return ev, err
	}
	if notifySubscriber && s.Subscriber != nil {
		if subErr := s.Subscriber.HandleEvent(ctx, ev); subErr != nil {
			return ev, fmt.Errorf("notify subscriber %s: %w", ev.EventID, subErr)
		}
	}
	return ev, nil
}

func (s *Service) appendEventTransactional(ctx context.Context, input EventInput) (EventEnvelope, error) {
	tx, err := s.Tx.Begin(ctx)
	if err != nil {
		return EventEnvelope{}, fmt.Errorf("begin event transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ev, err := s.AppendEventTx(ctx, tx, input)
	if err != nil {
		return EventEnvelope{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return EventEnvelope{}, fmt.Errorf("commit event transaction: %w", err)
	}
	s.DeliverCommitted(ctx, ev)
	return ev, nil
}

// AppendCorrection appends a new event that corrects an earlier event. The
// original event is not modified.
func (s *Service) AppendCorrection(ctx context.Context, input EventInput, correctsEventID, reason string) (EventEnvelope, error) {
	if !canonicalUUID(correctsEventID) {
		return EventEnvelope{}, fmt.Errorf("corrects_event_id must be a canonical UUID")
	}
	if input.Type == "" {
		input.Type = EventTypeCorrection
	}
	input.CorrectsEventID = correctsEventID
	if input.Payload == nil {
		input.Payload = map[string]any{}
	}
	if reason != "" {
		input.Payload["reason"] = reason
	}
	return s.AppendEvent(ctx, input)
}

// accessibleEvent reports whether the caller may read an event's scope. It is
// side-effect free and used to pre-filter before pagination.
func (s *Service) accessibleEvent(ctx context.Context, id collabv1.Identity, ev EventEnvelope, perm collabv1.Permission) (bool, *collabv1.Error) {
	if s.Authorizer == nil {
		return false, collabv1.ErrInternal()
	}
	return s.Authorizer.CanAccessScope(ctx, id, perm, ev.Scope)
}

// ListAuthorizedEvents returns up to limit events visible to the caller,
// filtering unauthorized scopes before pagination. It assumes the route guard
// already authorized the requested collection scope.
func (s *Service) ListAuthorizedEvents(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, filter EventFilter, afterKey, afterID string, limit int) ([]EventEnvelope, bool, error) {
	if limit <= 0 {
		limit = collabv1.DefaultPageSize
	}
	if limit > collabv1.MaxPageSize {
		limit = collabv1.MaxPageSize
	}
	filter.TenantID = scope.TenantID
	filter.Scope = &scope
	batchSize := limit + 1
	if batchSize < 100 {
		batchSize = 100
	}
	if batchSize > collabv1.MaxPageSize {
		batchSize = collabv1.MaxPageSize
	}
	out := make([]EventEnvelope, 0, limit)
	scanKey, scanID := afterKey, afterID
	for {
		batch, more, err := s.Events.ListEvents(ctx, filter, scanKey, scanID, batchSize)
		if err != nil {
			return nil, false, err
		}
		for _, ev := range batch {
			scanKey, scanID = ev.OccurredAt, ev.EventID
			allowed, authErr := s.accessibleEvent(ctx, id, ev, collabv1.PermEventRead)
			if authErr != nil {
				return nil, false, fmt.Errorf("authorize event: %s", authErr.Message)
			}
			if !allowed {
				continue
			}
			if len(out) == limit {
				return out, true, nil
			}
			out = append(out, ev)
		}
		if !more {
			return out, false, nil
		}
	}
}

// ExportAuthorizedEvents walks all matching authorized events up to maxRows.
func (s *Service) ExportAuthorizedEvents(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, filter EventFilter, maxRows int) ([]EventEnvelope, bool, error) {
	if maxRows <= 0 {
		maxRows = 2000
	}
	filter.TenantID = scope.TenantID
	filter.Scope = &scope
	out := make([]EventEnvelope, 0)
	scanKey, scanID := "", ""
	const batchSize = collabv1.MaxPageSize
	for {
		batch, more, err := s.Events.ListEvents(ctx, filter, scanKey, scanID, batchSize)
		if err != nil {
			return nil, false, err
		}
		for _, ev := range batch {
			scanKey, scanID = ev.OccurredAt, ev.EventID
			allowed, authErr := s.accessibleEvent(ctx, id, ev, collabv1.PermEventRead)
			if authErr != nil {
				return nil, false, fmt.Errorf("authorize event export: %s", authErr.Message)
			}
			if !allowed {
				continue
			}
			if len(out) >= maxRows {
				return out, true, nil
			}
			out = append(out, ev)
		}
		if !more {
			return out, false, nil
		}
	}
}

// ExistsEventAny reports whether at least one event matching filter is visible
// to the caller. It is used by tests and callers that need a cheap probe.
func (s *Service) ExistsEventAny(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, filter EventFilter) (bool, error) {
	events, _, err := s.ListAuthorizedEvents(ctx, id, scope, filter, "", "", 1)
	if err != nil {
		return false, err
	}
	return len(events) > 0, nil
}

// ContextPack builds the permission-prefiltered task context pack.
func (s *Service) ContextPack(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, taskID string, asOf time.Time) (ContextPack, *collabv1.Error) {
	if !canonicalUUID(taskID) {
		return ContextPack{}, collabv1.ErrInvalidField("task_id", "task_id must be a UUID")
	}
	if asOf.IsZero() {
		asOf = s.now()
	} else {
		asOf = asOf.UTC()
	}
	if s.Authorizer == nil {
		return ContextPack{}, collabv1.ErrInternal()
	}
	// Collect candidate refs from events correlated to the task and effective
	// at as_of; events recorded after the cutoff are excluded.
	candidates := map[string]ContextRef{}
	filter := EventFilter{TenantID: scope.TenantID, Scope: &scope, TaskID: taskID, Until: asOf}
	scanKey, scanID := "", ""
	for {
		batch, more, err := s.Events.ListEvents(ctx, filter, scanKey, scanID, collabv1.MaxPageSize)
		if err != nil {
			return ContextPack{}, collabv1.ErrInternal()
		}
		for _, ev := range batch {
			scanKey, scanID = ev.OccurredAt, ev.EventID
			collectContextRefsFromEvent(ev, candidates)
		}
		if !more {
			break
		}
	}
	if s.ContextSource != nil {
		sourceRefs, err := s.ContextSource.ListContextRefs(ctx, scope.TenantID, taskID, asOf)
		if err != nil {
			return ContextPack{}, collabv1.ErrInternal()
		}
		for _, ref := range sourceRefs {
			normalized, ok := normalizeContextRef(ref, scope)
			if !ok {
				continue
			}
			candidates[contextRefKey(normalized)] = normalized
		}
	}
	// Permission pre-filter: unauthorized refs are dropped without counts.
	allowedRefs := make([]ContextRef, 0, len(candidates))
	allowedIDs := map[string]bool{taskID: true}
	for _, ref := range candidates {
		perm := ref.Permission
		if perm == "" {
			perm = contextPermissionForKind(ref.Kind)
		}
		allowed, err := s.Authorizer.CanAccessScope(ctx, id, perm, ref.Scope)
		if err != nil {
			return ContextPack{}, collabv1.ErrInternal()
		}
		if !allowed {
			continue
		}
		allowedRefs = append(allowedRefs, ref)
		allowedIDs[ref.ID] = true
	}
	sort.Slice(allowedRefs, func(i, j int) bool {
		if allowedRefs[i].Kind != allowedRefs[j].Kind {
			return allowedRefs[i].Kind < allowedRefs[j].Kind
		}
		if allowedRefs[i].ID != allowedRefs[j].ID {
			return allowedRefs[i].ID < allowedRefs[j].ID
		}
		return allowedRefs[i].Scope.ProjectID < allowedRefs[j].Scope.ProjectID
	})
	// Relations valid at as_of, authorized on relation scope and restricted to
	// endpoints already present in the authorized ref set (or the task id), so
	// a relation can never reveal a hidden object id.
	relations := make([]Relation, 0)
	if s.Relations != nil {
		rawRelations, err := s.Relations.List(ctx, RelationFilter{TenantID: scope.TenantID, Scope: &scope, At: asOf})
		if err != nil {
			return ContextPack{}, collabv1.ErrInternal()
		}
		for _, rel := range rawRelations {
			if !allowedIDs[rel.SrcID] || !allowedIDs[rel.DstID] {
				continue
			}
			allowed, authErr := s.Authorizer.CanAccessScope(ctx, id, collabv1.PermContextRead, rel.Scope)
			if authErr != nil {
				return ContextPack{}, collabv1.ErrInternal()
			}
			if !allowed {
				continue
			}
			relations = append(relations, rel)
		}
	}
	return ContextPack{
		Principal: ContextPrincipal{
			ActorType:       id.ActorType,
			ActorID:         id.ActorID(),
			UserID:          id.UserID,
			EffectiveUserID: id.EffectiveUserID,
			AgentID:         id.AgentID,
			TaskID:          id.TaskID,
			TenantID:        id.TenantID,
		},
		Refs:      allowedRefs,
		Relations: relations,
		ValidAt:   formatTime(asOf),
	}, nil
}

func contextRefKey(ref ContextRef) string {
	return ref.Kind + "\x00" + ref.ID + "\x00" + string(ref.Scope.Kind) + "\x00" + ref.Scope.WorkspaceID + "\x00" + ref.Scope.ProjectID
}

func normalizeContextRef(ref ContextRef, fallback collabv1.Scope) (ContextRef, bool) {
	ref.Kind = strings.TrimSpace(ref.Kind)
	ref.ID = strings.TrimSpace(ref.ID)
	if ref.Kind == "" || !canonicalUUID(ref.ID) {
		return ContextRef{}, false
	}
	if ref.Scope.Kind == "" && ref.Scope.TenantID == "" {
		ref.Scope = fallback
	}
	if ref.Scope.TenantID == "" {
		ref.Scope.TenantID = fallback.TenantID
	}
	if ref.Scope.Kind == "" {
		ref.Scope.Kind = collabv1.ScopeKindTenant
	}
	if err := ref.Scope.Validate(); err != nil {
		return ContextRef{}, false
	}
	if ref.Permission == "" {
		ref.Permission = contextPermissionForKind(ref.Kind)
	}
	return ref, true
}

func collectContextRefsFromEvent(ev EventEnvelope, out map[string]ContextRef) {
	streamType, streamID, err := ParseStreamID(ev.StreamID)
	if err == nil {
		if kind, perm, ok := contextMetaForStreamType(streamType); ok {
			ref := ContextRef{Kind: kind, ID: streamID, Scope: ev.Scope, EventID: ev.EventID, Permission: perm}
			out[contextRefKey(ref)] = ref
		}
	}
	keys := make([]string, 0, len(ev.Refs))
	for key := range ev.Refs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		value := ev.Refs[key]
		if key == RefKeyBefore || key == RefKeyAfter || key == RefKeyEvidence || key == "task_id" || key == "entity_id" {
			if key == RefKeyEvidence {
				for _, refID := range refIDsFromValue(value) {
					ref := ContextRef{Kind: ContextKindEvidence, ID: refID, Scope: ev.Scope, EventID: ev.EventID, Permission: collabv1.PermAttachmentRead}
					out[contextRefKey(ref)] = ref
				}
			}
			continue
		}
		kind, perm, ok := contextMetaForRefKey(key)
		if !ok {
			continue
		}
		for _, refID := range refIDsFromValue(value) {
			if !canonicalUUID(refID) {
				continue
			}
			ref := ContextRef{Kind: kind, ID: refID, Scope: ev.Scope, EventID: ev.EventID, Permission: perm}
			out[contextRefKey(ref)] = ref
		}
	}
}

func refIDsFromValue(value any) []string {
	switch v := value.(type) {
	case string:
		if v != "" {
			return []string{v}
		}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return append([]string(nil), v...)
	}
	return nil
}

func contextMetaForRefKey(key string) (string, collabv1.Permission, bool) {
	switch key {
	case "requirement_id":
		return ContextKindRequirementBackground, collabv1.PermRequirementRead, true
	case "baseline_id":
		return ContextKindAcceptanceCriteria, collabv1.PermBaselineRead, true
	case "acceptance_id":
		return ContextKindAcceptanceCriteria, collabv1.PermAcceptanceRead, true
	case "solution_id", "solution_version_id":
		return ContextKindSolutionVersion, collabv1.PermSolutionRead, true
	case "change_id", "change_request_id":
		return ContextKindDecision, collabv1.PermChangeRead, true
	case "review_id":
		return ContextKindDecision, collabv1.PermReviewRead, true
	case "decision_id":
		return ContextKindDecision, collabv1.PermRequirementRead, true
	case "handover_id":
		return ContextKindHandover, collabv1.PermHandoverRead, true
	case "gate_id":
		return ContextKindCheck, collabv1.PermGateRead, true
	case "epic_id":
		return ContextKindEpic, collabv1.PermEpicRead, true
	case "story_id":
		return ContextKindStory, collabv1.PermStoryRead, true
	case "attachment_id", "evidence_id":
		return ContextKindEvidence, collabv1.PermAttachmentRead, true
	default:
		return "", "", false
	}
}

func contextMetaForStreamType(streamType string) (string, collabv1.Permission, bool) {
	switch streamType {
	case "requirement":
		return ContextKindRequirementBackground, collabv1.PermRequirementRead, true
	case "baseline":
		return ContextKindAcceptanceCriteria, collabv1.PermBaselineRead, true
	case "acceptance":
		return ContextKindAcceptanceCriteria, collabv1.PermAcceptanceRead, true
	case "solution":
		return ContextKindSolutionVersion, collabv1.PermSolutionRead, true
	case "change":
		return ContextKindDecision, collabv1.PermChangeRead, true
	case "review":
		return ContextKindDecision, collabv1.PermReviewRead, true
	case "handover":
		return ContextKindHandover, collabv1.PermHandoverRead, true
	case "gate":
		return ContextKindCheck, collabv1.PermGateRead, true
	case "epic":
		return ContextKindEpic, collabv1.PermEpicRead, true
	case "story":
		return ContextKindStory, collabv1.PermStoryRead, true
	default:
		return "", "", false
	}
}

func contextPermissionForKind(kind string) collabv1.Permission {
	switch kind {
	case ContextKindRequirementBackground:
		return collabv1.PermRequirementRead
	case ContextKindSolutionVersion:
		return collabv1.PermSolutionRead
	case ContextKindAcceptanceCriteria:
		return collabv1.PermAcceptanceRead
	case ContextKindDecision:
		return collabv1.PermChangeRead
	case ContextKindHandover:
		return collabv1.PermHandoverRead
	case ContextKindEvidence:
		return collabv1.PermAttachmentRead
	case ContextKindEpic:
		return collabv1.PermEpicRead
	case ContextKindStory:
		return collabv1.PermStoryRead
	case ContextKindCheck:
		return collabv1.PermGateRead
	default:
		return collabv1.PermContextRead
	}
}

// ReadFDM reads demand and execution process events for the same tenant and
// caller permissions. It never widens visibility: the collection scope is
// authorized with event.read and each event scope is filtered again after the
// store query.
func (s *Service) ReadFDM(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, filter EventFilter, limit int) (FDMReadResult, *collabv1.Error) {
	if s.Authorizer == nil {
		return FDMReadResult{}, collabv1.ErrInternal()
	}
	if _, err := s.Authorizer.AuthorizeScope(ctx, id, collabv1.PermEventRead, scope); err != nil {
		return FDMReadResult{}, err
	}
	if limit <= 0 || limit > collabv1.MaxPageSize {
		limit = collabv1.MaxPageSize
	}
	filter.TenantID = scope.TenantID
	filter.Scope = &scope
	events, _, err := s.ListAuthorizedEvents(ctx, id, scope, filter, "", "", limit)
	if err != nil {
		return FDMReadResult{}, collabv1.ErrInternal()
	}
	res := FDMReadResult{
		TenantID:  scope.TenantID,
		Scope:     scope,
		Demand:    make([]EventEnvelope, 0),
		Execution: make([]EventEnvelope, 0),
		Counts:    map[string]int{SourceDemand: 0, SourceExecution: 0},
	}
	for _, ev := range events {
		switch ev.Source {
		case SourceDemand:
			res.Demand = append(res.Demand, ev)
			res.Counts[SourceDemand]++
		case SourceExecution:
			res.Execution = append(res.Execution, ev)
			res.Counts[SourceExecution]++
		}
	}
	return res, nil
}

// ReportFailure appends an observable failure event and triggers the
// notification port. The event remains queryable even if notification fails;
// the notifier error is returned alongside the persisted event.
func (s *Service) ReportFailure(ctx context.Context, report FailureReport) (EventEnvelope, error) {
	eventType, ok := FailureEventType(report.Kind)
	if !ok {
		return EventEnvelope{}, fmt.Errorf("unsupported failure kind %q", report.Kind)
	}
	if err := report.Scope.Validate(); err != nil {
		return EventEnvelope{}, fmt.Errorf("invalid failure scope: %s", err.Message)
	}
	if report.Actor.Type == "" {
		report.Actor = SystemActor()
	}
	if err := report.Actor.Validate(); err != nil {
		return EventEnvelope{}, err
	}
	if report.TaskID != "" && !canonicalUUID(report.TaskID) {
		return EventEnvelope{}, fmt.Errorf("task_id must be a canonical UUID")
	}
	eventID := strings.TrimSpace(report.EventID)
	if eventID == "" {
		eventID = uuid.NewString()
	} else if !canonicalUUID(eventID) {
		return EventEnvelope{}, fmt.Errorf("event_id must be a canonical UUID")
	}
	entityType := strings.TrimSpace(report.EntityType)
	entityID := strings.TrimSpace(report.EntityID)
	if entityType == "" && entityID == "" {
		entityType = "failure"
		entityID = eventID
	} else if entityType == "" {
		entityType = "failure"
	}
	if entityID == "" {
		entityID = eventID
	}
	payload := cloneMap(report.Payload)
	if payload == nil {
		payload = map[string]any{}
	}
	payload["failure_kind"] = report.Kind
	if report.Reason != "" {
		payload["reason"] = report.Reason
	}
	if report.ErrorCode != "" {
		payload["error_code"] = report.ErrorCode
	}
	payload["retryable"] = report.Retryable
	if report.TaskID != "" {
		payload["task_id"] = report.TaskID
	}
	refs := cloneMap(report.Refs)
	if refs == nil {
		refs = map[string]any{}
	}
	if report.TaskID != "" {
		refs["task_id"] = report.TaskID
	}
	source := report.Source
	if source == "" {
		source = SourceDemand
	}
	input := EventInput{
		EventID:      eventID,
		TenantID:     report.Scope.TenantID,
		Scope:        report.Scope,
		Source:       source,
		EntityType:   entityType,
		EntityID:     entityID,
		Type:         eventType,
		Actor:        report.Actor,
		OccurredAt:   report.OccurredAt,
		TraceID:      report.TraceID,
		Refs:         refs,
		Payload:      payload,
		BeforeRefs:   report.BeforeRefs,
		AfterRefs:    report.AfterRefs,
		EvidenceRefs: report.EvidenceRefs,
	}
	if s.Notifier != nil {
		ev, err := s.appendEvent(ctx, input, false)
		if err != nil {
			return EventEnvelope{}, err
		}
		note := FailureNotification{
			EventID:    ev.EventID,
			TenantID:   ev.TenantID,
			Kind:       report.Kind,
			Type:       ev.Type,
			Reason:     report.Reason,
			ErrorCode:  report.ErrorCode,
			TaskID:     report.TaskID,
			Scope:      ev.Scope,
			Refs:       ev.Refs,
			OccurredAt: ev.OccurredAt,
		}
		if notifyErr := s.Notifier.NotifyFailure(ctx, note); notifyErr != nil {
			return ev, fmt.Errorf("notify failure %s: %w", ev.EventID, notifyErr)
		}
		return ev, nil
	}
	if s.Subscriber != nil {
		return s.appendEvent(ctx, input, true)
	}
	return s.appendEvent(ctx, input, false)
}

// QueryFailures lists observable failure events authorized for the caller.
func (s *Service) QueryFailures(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, kind string, afterKey, afterID string, limit int) ([]EventEnvelope, bool, error) {
	if kind != "" {
		if _, ok := FailureEventType(kind); !ok {
			return nil, false, fmt.Errorf("unsupported failure kind %q", kind)
		}
	}
	return s.ListAuthorizedEvents(ctx, id, scope, EventFilter{FailureKind: kind}, afterKey, afterID, limit)
}

// ListAudit pages audit records for the authorized scope.
func (s *Service) ListAudit(ctx context.Context, scope collabv1.Scope, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool, error) {
	if s == nil || s.Audit == nil {
		return nil, false, fmt.Errorf("audit query is required")
	}
	if filter.TenantID == "" {
		filter.TenantID = scope.TenantID
	}
	filter.Scope = &scope
	return s.Audit.ListAudit(ctx, filter, afterKey, afterID, limit)
}

// ExportAudit walks matching audit records up to maxRows.
func (s *Service) ExportAudit(ctx context.Context, scope collabv1.Scope, filter AuditFilter, maxRows int) ([]AuditEntry, bool, error) {
	if s == nil || s.Audit == nil {
		return nil, false, fmt.Errorf("audit query is required")
	}
	if maxRows <= 0 {
		maxRows = 2000
	}
	if filter.TenantID == "" {
		filter.TenantID = scope.TenantID
	}
	filter.Scope = &scope
	out := make([]AuditEntry, 0)
	scanKey, scanID := "", ""
	const batchSize = collabv1.MaxPageSize
	for {
		batch, more, err := s.Audit.ListAudit(ctx, filter, scanKey, scanID, batchSize)
		if err != nil {
			return nil, false, err
		}
		for _, entry := range batch {
			scanKey, scanID = entry.OccurredAt, entry.ID
			if len(out) >= maxRows {
				return out, true, nil
			}
			out = append(out, entry)
		}
		if !more {
			return out, false, nil
		}
	}
}

// RecordAuditExport writes an audit record for a successful export.
func (s *Service) RecordAuditExport(ctx context.Context, id collabv1.Identity, scope collabv1.Scope, traceID string) {
	if s == nil || s.AuditSink == nil {
		return
	}
	s.AuditSink.Record(ctx, collabv1.AuditRecord{
		OccurredAt:  s.now(),
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    collabv1.AuditCategoryCollab,
		Action:      string(collabv1.PermAuditExport),
		ActorType:   id.ActorType,
		ActorID:     id.ActorID(),
		TargetType:  "scope",
		TargetID:    scope.ScopeKey(),
		Result:      "success",
		RequestID:   traceID,
		Metadata: map[string]any{
			"scope_kind": string(scope.Kind),
			"method":     "GET",
			"path":       collabv1.APIPrefix + "/audit/export",
			"phase":      "completed",
		},
	})
}
