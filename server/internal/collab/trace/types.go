// Package trace implements the collaboration process-event timeline, change
// history, audit query/export, task context pack, relation validity extension,
// FDM read sample and failure observability for contract v0.1.
//
// Events are append-only. Corrections are new events that reference the
// corrected event; this package exposes no update or delete operation. The
// package is isolated from the existing live co-editing package internal/collab
// and uses the v01 collab schema in server/internal/collab/migrations.
package trace

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

const (
	// EventSchemaVersion is the event envelope schema version.
	EventSchemaVersion = "v0.1"

	SourceDemand    = "demand"
	SourceExecution = "execution"

	// Standard reference keys present on every written event.
	RefKeyEntityID        = "entity_id"
	RefKeyBefore          = "before"
	RefKeyAfter           = "after"
	RefKeyEvidence        = "evidence"
	RefKeyCorrectsEventID = "corrects_event_id"

	maxRefsJSONBytes    = 256 << 10
	maxPayloadJSONBytes = 512 << 10
	maxRefKeyLength     = 128

	// systemActorUUID is used for created_by when the envelope actor is the
	// system actor (the envelope itself keeps id null as required by v0.1).
	systemActorUUID = "00000000-0000-4000-8000-000000000000"
)

// Failure kinds and their process-event types.
const (
	FailureSyncFailed   = "sync_failed"
	FailureRoleUnmapped = "role_unmapped"
	FailureAgentBlocked = "agent_blocked"
	FailureAgentFailed  = "agent_failed"

	EventTypeCorrection   = "event.corrected"
	EventTypeSyncFailed   = "sync.failed"
	EventTypeRoleUnmapped = "blocking.role_unmapped"
	EventTypeAgentBlocked = "agent.blocked"
	EventTypeAgentFailed  = "agent.failed"
)

// FailureEventTypes maps a failure kind to its process-event type.
func FailureEventType(kind string) (string, bool) {
	switch kind {
	case FailureSyncFailed:
		return EventTypeSyncFailed, true
	case FailureRoleUnmapped:
		return EventTypeRoleUnmapped, true
	case FailureAgentBlocked:
		return EventTypeAgentBlocked, true
	case FailureAgentFailed:
		return EventTypeAgentFailed, true
	default:
		return "", false
	}
}

// FailureKinds returns all observable failure kinds in stable order.
func FailureKinds() []string {
	return []string{FailureSyncFailed, FailureRoleUnmapped, FailureAgentBlocked, FailureAgentFailed}
}

// EventActor is the envelope actor object. User and agent actors require an
// ID; agent actors also require task_id. The system actor has id null.
type EventActor struct {
	Type   string  `json:"type"`
	ID     *string `json:"id"`
	TaskID string  `json:"task_id,omitempty"`
}

// UserActor builds a human actor.
func UserActor(userID string) EventActor {
	id := userID
	return EventActor{Type: "user", ID: &id}
}

// AgentActor builds an agent actor bound to a task.
func AgentActor(agentID, taskID string) EventActor {
	id := agentID
	return EventActor{Type: "agent", ID: &id, TaskID: taskID}
}

// SystemActor builds the system actor with id null.
func SystemActor() EventActor { return EventActor{Type: "system", ID: nil} }

// Validate checks the v0.1 actor rules.
func (a EventActor) Validate() error {
	switch a.Type {
	case "user":
		if a.ID == nil || !canonicalUUID(*a.ID) {
			return fmt.Errorf("actor.id must be a canonical UUID for user actors")
		}
		if a.TaskID != "" && !canonicalUUID(a.TaskID) {
			return fmt.Errorf("actor.task_id must be a canonical UUID when present")
		}
	case "agent":
		if a.ID == nil || !canonicalUUID(*a.ID) {
			return fmt.Errorf("actor.id must be a canonical UUID for agent actors")
		}
		if !canonicalUUID(a.TaskID) {
			return fmt.Errorf("actor.task_id must be a canonical UUID for agent actors")
		}
	case "system":
		if a.ID != nil {
			return fmt.Errorf("system actor must have id null")
		}
		if a.TaskID != "" && !canonicalUUID(a.TaskID) {
			return fmt.Errorf("actor.task_id must be a canonical UUID when present")
		}
	default:
		return fmt.Errorf("actor.type must be user, agent or system")
	}
	return nil
}

// ActorUUID returns the actor identifier stored in collab created_by columns.
func (a EventActor) ActorUUID() string {
	if a.Type == "system" || a.ID == nil {
		return systemActorUUID
	}
	return *a.ID
}

// EventEnvelope is the contract v0.1 event envelope.
type EventEnvelope struct {
	EventID       string         `json:"event_id"`
	TenantID      string         `json:"tenant_id"`
	Scope         collabv1.Scope `json:"scope"`
	Source        string         `json:"source"`
	StreamID      string         `json:"stream_id"`
	Seq           int64          `json:"seq"`
	SchemaVersion string         `json:"schema_version"`
	Type          string         `json:"type"`
	Actor         EventActor     `json:"actor"`
	OccurredAt    string         `json:"occurred_at"`
	TraceID       string         `json:"trace_id"`
	Refs          map[string]any `json:"refs"`
	Payload       map[string]any `json:"payload"`
}

// EventInput is a request to append one process event. Sequence numbers are
// allocated by the event store per (tenant, source, stream); corrections are
// appended as new events with CorrectsEventID set.
type EventInput struct {
	EventID         string
	TenantID        string
	Scope           collabv1.Scope
	Source          string
	EntityType      string
	EntityID        string
	StreamID        string
	Type            string
	Actor           EventActor
	OccurredAt      time.Time
	TraceID         string
	Refs            map[string]any
	Payload         map[string]any
	BeforeRefs      []string
	AfterRefs       []string
	EvidenceRefs    []string
	CorrectsEventID string
}

// EventFilter narrows a process-event query. Scope is an optional containment
// filter: events whose scope is covered by Scope are returned.
type EventFilter struct {
	TenantID    string
	Scope       *collabv1.Scope
	EntityType  string
	EntityID    string
	Types       []string
	Source      string
	ActorType   string
	ActorID     string
	TaskID      string
	FailureKind string
	Since       time.Time
	Until       time.Time
}

// ParseEntityRef parses "<object_type>:<uuid>" into its parts.
func ParseEntityRef(raw string) (string, string, error) {
	kind, id, ok := strings.Cut(strings.TrimSpace(raw), ":")
	kind = strings.TrimSpace(kind)
	id = strings.TrimSpace(id)
	if !ok || kind == "" || !canonicalUUID(id) {
		return "", "", fmt.Errorf("entity must be <object_type>:<uuid>")
	}
	return kind, id, nil
}

// ParseStreamID validates and splits a stream_id.
func ParseStreamID(stream string) (string, string, error) {
	return ParseEntityRef(stream)
}

// ValidateEventEnvelope checks all contract v0.1 envelope constraints.
func ValidateEventEnvelope(ev EventEnvelope) error {
	if !canonicalUUID(ev.EventID) {
		return fmt.Errorf("event_id must be a canonical UUID")
	}
	if !canonicalUUID(ev.TenantID) {
		return fmt.Errorf("tenant_id must be a canonical UUID")
	}
	if err := ev.Scope.Validate(); err != nil {
		return fmt.Errorf("scope: %s", err.Message)
	}
	if ev.Scope.TenantID != ev.TenantID {
		return fmt.Errorf("scope.tenant_id must equal tenant_id")
	}
	if ev.Source != SourceDemand && ev.Source != SourceExecution {
		return fmt.Errorf("source must be demand or execution")
	}
	if _, _, err := ParseStreamID(ev.StreamID); err != nil {
		return err
	}
	if ev.Seq < 1 {
		return fmt.Errorf("seq must be >= 1")
	}
	if ev.SchemaVersion != EventSchemaVersion {
		return fmt.Errorf("schema_version must be %q", EventSchemaVersion)
	}
	if strings.TrimSpace(ev.Type) == "" {
		return fmt.Errorf("type is required")
	}
	if err := ev.Actor.Validate(); err != nil {
		return err
	}
	if _, err := parseTime(ev.OccurredAt); err != nil {
		return fmt.Errorf("occurred_at must be RFC3339: %w", err)
	}
	if strings.TrimSpace(ev.TraceID) == "" {
		return fmt.Errorf("trace_id is required")
	}
	if err := validateRefs(ev.Refs); err != nil {
		return err
	}
	if err := validatePayload(ev.Payload); err != nil {
		return err
	}
	return nil
}

// BuildEventEnvelope validates an input and returns the normalized envelope.
// eventID and seq are supplied by the store.
func BuildEventEnvelope(in EventInput, eventID string, seq int64, now time.Time) (EventEnvelope, error) {
	if strings.TrimSpace(eventID) == "" {
		eventID = uuid.NewString()
	}
	scope := in.Scope
	if scope.Kind == "" {
		scope.Kind = collabv1.ScopeKindTenant
	}
	stream := strings.TrimSpace(in.StreamID)
	entityType := strings.TrimSpace(in.EntityType)
	entityID := strings.TrimSpace(in.EntityID)
	if stream == "" {
		if entityType == "" || entityID == "" {
			return EventEnvelope{}, fmt.Errorf("stream_id or entity_type and entity_id are required")
		}
		stream = entityType + ":" + entityID
	}
	streamType, streamID, err := ParseStreamID(stream)
	if err != nil {
		return EventEnvelope{}, err
	}
	if entityType == "" {
		entityType = streamType
	}
	if entityID == "" {
		entityID = streamID
	}
	if entityType != streamType || entityID != streamID {
		return EventEnvelope{}, fmt.Errorf("entity must match stream_id")
	}
	typ := strings.TrimSpace(in.Type)
	if typ == "" && in.CorrectsEventID != "" {
		typ = EventTypeCorrection
	}
	if typ == "" {
		return EventEnvelope{}, fmt.Errorf("type is required")
	}
	if in.TenantID == "" {
		in.TenantID = scope.TenantID
	}
	if in.TenantID != scope.TenantID {
		return EventEnvelope{}, fmt.Errorf("tenant_id must equal scope.tenant_id")
	}
	occurredAt := in.OccurredAt
	if occurredAt.IsZero() {
		occurredAt = now
	}
	if occurredAt.IsZero() {
		occurredAt = time.Now().UTC()
	}
	traceID := strings.TrimSpace(in.TraceID)
	if traceID == "" {
		traceID = uuid.NewString()
	}
	// Validate caller-supplied maps before cloning: cloneMap intentionally
	// degrades to nil on marshal errors, which would otherwise silently turn an
	// unserializable payload into an empty object.
	if in.Refs != nil {
		if err := validateRefs(in.Refs); err != nil {
			return EventEnvelope{}, err
		}
	}
	if in.Payload != nil {
		if err := validatePayload(in.Payload); err != nil {
			return EventEnvelope{}, err
		}
	}
	refs := cloneMap(in.Refs)
	if refs == nil {
		refs = map[string]any{}
	}
	if _, ok := refs[RefKeyEntityID]; !ok {
		refs[RefKeyEntityID] = entityID
	}
	if singular := entityRefKey(entityType); singular != "" {
		if _, ok := refs[singular]; !ok {
			refs[singular] = entityID
		}
	}
	if _, ok := refs[RefKeyBefore]; !ok {
		refs[RefKeyBefore] = stringSliceAny(in.BeforeRefs)
	}
	if _, ok := refs[RefKeyAfter]; !ok {
		refs[RefKeyAfter] = stringSliceAny(in.AfterRefs)
	}
	if _, ok := refs[RefKeyEvidence]; !ok {
		refs[RefKeyEvidence] = stringSliceAny(in.EvidenceRefs)
	}
	payload := cloneMap(in.Payload)
	if payload == nil {
		payload = map[string]any{}
	}
	if in.CorrectsEventID != "" {
		if !canonicalUUID(in.CorrectsEventID) {
			return EventEnvelope{}, fmt.Errorf("corrects_event_id must be a canonical UUID")
		}
		refs[RefKeyCorrectsEventID] = in.CorrectsEventID
		payload[RefKeyCorrectsEventID] = in.CorrectsEventID
	}
	ev := EventEnvelope{
		EventID:       eventID,
		TenantID:      in.TenantID,
		Scope:         scope,
		Source:        strings.TrimSpace(in.Source),
		StreamID:      stream,
		Seq:           seq,
		SchemaVersion: EventSchemaVersion,
		Type:          typ,
		Actor:         in.Actor,
		OccurredAt:    formatTime(occurredAt),
		TraceID:       traceID,
		Refs:          refs,
		Payload:       payload,
	}
	if err := ValidateEventEnvelope(ev); err != nil {
		return EventEnvelope{}, err
	}
	return ev, nil
}

// EventEntity returns the object type and id from the event stream.
func EventEntity(ev EventEnvelope) (string, string, error) {
	return ParseStreamID(ev.StreamID)
}

func entityRefKey(entityType string) string {
	entityType = strings.TrimSpace(entityType)
	if entityType == "" {
		return ""
	}
	return entityType + "_id"
}

func validateRefs(refs map[string]any) error {
	if refs == nil {
		return fmt.Errorf("refs must be an object")
	}
	for key, value := range refs {
		if strings.TrimSpace(key) == "" || len(key) > maxRefKeyLength {
			return fmt.Errorf("refs keys must be non-empty and at most %d characters", maxRefKeyLength)
		}
		switch v := value.(type) {
		case nil:
		case string:
			if !canonicalUUID(v) {
				return fmt.Errorf("refs.%s must be a canonical UUID string, array, or null", key)
			}
		case []any:
			for i, item := range v {
				s, ok := item.(string)
				if !ok || !canonicalUUID(s) {
					return fmt.Errorf("refs.%s[%d] must be a canonical UUID", key, i)
				}
			}
		case []string:
			for i, item := range v {
				if !canonicalUUID(item) {
					return fmt.Errorf("refs.%s[%d] must be a canonical UUID", key, i)
				}
			}
		default:
			return fmt.Errorf("refs.%s must be a UUID string, array, or null", key)
		}
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return fmt.Errorf("refs must be JSON serializable: %w", err)
	}
	if len(raw) > maxRefsJSONBytes {
		return fmt.Errorf("refs exceeds %d bytes", maxRefsJSONBytes)
	}
	return nil
}

func validatePayload(payload map[string]any) error {
	if payload == nil {
		return fmt.Errorf("payload must be an object")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("payload must be JSON serializable: %w", err)
	}
	if len(raw) > maxPayloadJSONBytes {
		return fmt.Errorf("payload exceeds %d bytes", maxPayloadJSONBytes)
	}
	return nil
}

func stringSliceAny(values []string) []any {
	out := make([]any, 0, len(values))
	for _, v := range values {
		out = append(out, v)
	}
	return out
}

func cloneMap(src map[string]any) map[string]any {
	if src == nil {
		return nil
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return nil
	}
	var dst map[string]any
	if err := json.Unmarshal(raw, &dst); err != nil {
		return nil
	}
	return dst
}

func cloneEnvelope(ev EventEnvelope) EventEnvelope {
	raw, err := json.Marshal(ev)
	if err != nil {
		return ev
	}
	var out EventEnvelope
	if err := json.Unmarshal(raw, &out); err != nil {
		return ev
	}
	return out
}

func canonicalUUID(s string) bool {
	u, err := uuid.Parse(strings.TrimSpace(s))
	if err != nil {
		return false
	}
	return u.String() == s
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func refsContainID(refs map[string]any, id string) bool {
	for _, value := range refs {
		switch v := value.(type) {
		case string:
			if v == id {
				return true
			}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok && s == id {
					return true
				}
			}
		case []string:
			for _, s := range v {
				if s == id {
					return true
				}
			}
		}
	}
	return false
}

func eventMatchesEntity(ev EventEnvelope, entityType, entityID string) bool {
	if entityType == "" && entityID == "" {
		return true
	}
	streamType, streamID, err := ParseStreamID(ev.StreamID)
	if err == nil && streamID == entityID && (entityType == "" || streamType == entityType) {
		return true
	}
	return refsContainID(ev.Refs, entityID)
}

func scopeContainsEvent(filter *collabv1.Scope, evScope collabv1.Scope) bool {
	if filter == nil {
		return true
	}
	// A narrower query scope selects events at that scope and below; events at
	// a broader scope are only returned when explicitly requested.
	outer, inner := *filter, evScope
	if outer.TenantID == "" || inner.TenantID != outer.TenantID {
		return false
	}
	switch outer.Kind {
	case collabv1.ScopeKindTenant:
		return true
	case collabv1.ScopeKindWorkspace:
		return inner.WorkspaceID == outer.WorkspaceID && (inner.Kind == collabv1.ScopeKindWorkspace || inner.Kind == collabv1.ScopeKindProject)
	case collabv1.ScopeKindProject:
		return inner.Kind == collabv1.ScopeKindProject && inner.WorkspaceID == outer.WorkspaceID && inner.ProjectID == outer.ProjectID
	default:
		return false
	}
}

func compareCursor(at time.Time, id, afterKey, afterID string) bool {
	if afterKey == "" && afterID == "" {
		return true
	}
	afterTime, err := parseTime(afterKey)
	if err != nil {
		return true
	}
	if at.After(afterTime) {
		return true
	}
	if at.Before(afterTime) {
		return false
	}
	return id > afterID
}

func compareDescCursor(at time.Time, id, afterKey, afterID string) bool {
	if afterKey == "" && afterID == "" {
		return true
	}
	afterTime, err := parseTime(afterKey)
	if err != nil {
		return true
	}
	if at.Before(afterTime) {
		return true
	}
	if at.After(afterTime) {
		return false
	}
	return id < afterID
}

func strconvInt64(raw string) (int64, bool) {
	n, err := strconv.ParseInt(raw, 10, 64)
	return n, err == nil
}
