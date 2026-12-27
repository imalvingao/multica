package shared

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrInvalidRecord marks model validation failures for collab rows.
var ErrInvalidRecord = errors.New("invalid collab record")

// Table name constants for the v01 shared foundation and event tables.
const (
	TablePolicy     = "policy"
	TableRequestKey = "request_key"
	TableImportMap  = "import_map"
	TableEvent      = "event"
	TableOutbox     = "outbox"
	TableInboxEvent = "inbox_event"
	TableProjection = "projection"
	TableRelation   = "relation"
	TableNotice     = "notice"
)

// V01TableNames returns the nine table names created by migration v01.
func V01TableNames() []string {
	return []string{
		TablePolicy,
		TableRequestKey,
		TableImportMap,
		TableEvent,
		TableOutbox,
		TableInboxEvent,
		TableProjection,
		TableRelation,
		TableNotice,
	}
}

// RecordMeta holds the shared columns every collab table carries. Rev is the
// optimistic concurrency version; CreatedBy/UpdatedBy are actor UUIDs (human or
// agent). Times are UTC timestamps.
type RecordMeta struct {
	ID          uuid.UUID  `db:"id" json:"id"`
	TenantID    uuid.UUID  `db:"tenant_id" json:"tenant_id"`
	ScopeKind   ScopeKind  `db:"scope_kind" json:"scope_kind"`
	WorkspaceID *uuid.UUID `db:"workspace_id" json:"workspace_id,omitempty"`
	ProjectID   *uuid.UUID `db:"project_id" json:"project_id,omitempty"`
	ScopeKey    uuid.UUID  `db:"scope_key" json:"scope_key"`
	Rev         int64      `db:"rev" json:"rev"`
	CreatedBy   uuid.UUID  `db:"created_by" json:"created_by"`
	UpdatedBy   uuid.UUID  `db:"updated_by" json:"updated_by"`
	CreatedAt   time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at" json:"updated_at"`
}

// NewRecordMeta allocates a stable ID and builds the shared columns for a new
// object in scope. It mirrors the database scope CHECK constraints in Go.
func NewRecordMeta(tenantID uuid.UUID, scope Scope, actorID uuid.UUID, now time.Time) (RecordMeta, error) {
	if err := scope.Validate(); err != nil {
		return RecordMeta{}, err
	}
	if scope.TenantID != tenantID {
		return RecordMeta{}, fmt.Errorf("%w: scope tenant %s does not match tenant %s", ErrInvalidScope, scope.TenantID, tenantID)
	}
	if actorID == uuid.Nil {
		return RecordMeta{}, fmt.Errorf("%w: actor is required", ErrInvalidRecord)
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}
	meta := RecordMeta{
		ID:        NewStableID(),
		TenantID:  tenantID,
		ScopeKind: scope.Kind,
		ScopeKey:  scope.ScopeKey,
		Rev:       1,
		CreatedBy: actorID,
		UpdatedBy: actorID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if scope.WorkspaceID != nil {
		value := *scope.WorkspaceID
		meta.WorkspaceID = &value
	}
	if scope.ProjectID != nil {
		value := *scope.ProjectID
		meta.ProjectID = &value
	}
	if err := meta.Validate(); err != nil {
		return RecordMeta{}, err
	}
	return meta, nil
}

// Scope reconstructs and validates the object's scope.
func (m RecordMeta) Scope() (Scope, error) {
	scope := Scope{
		Kind:     m.ScopeKind,
		TenantID: m.TenantID,
		ScopeKey: m.ScopeKey,
	}
	if m.WorkspaceID != nil {
		value := *m.WorkspaceID
		scope.WorkspaceID = &value
	}
	if m.ProjectID != nil {
		value := *m.ProjectID
		scope.ProjectID = &value
	}
	if err := scope.Validate(); err != nil {
		return Scope{}, err
	}
	return scope, nil
}

// Validate checks the shared columns against the v01 schema constraints.
func (m RecordMeta) Validate() error {
	if err := ValidateStableID(m.ID); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	if _, err := m.Scope(); err != nil {
		return err
	}
	if m.Rev < 1 {
		return fmt.Errorf("%w: rev must be >= 1", ErrInvalidRecord)
	}
	if m.CreatedBy == uuid.Nil || m.UpdatedBy == uuid.Nil {
		return fmt.Errorf("%w: created_by and updated_by are required", ErrInvalidRecord)
	}
	if m.CreatedAt.IsZero() || m.UpdatedAt.IsZero() {
		return fmt.Errorf("%w: created_at and updated_at are required", ErrInvalidRecord)
	}
	if m.UpdatedAt.Before(m.CreatedAt) {
		return fmt.Errorf("%w: updated_at must not precede created_at", ErrInvalidRecord)
	}
	return nil
}

// Policy is a permission support rule.
type Policy struct {
	RecordMeta
	Action      string    `db:"action" json:"action"`
	SubjectKind string    `db:"subject_kind" json:"subject_kind"`
	SubjectID   uuid.UUID `db:"subject_id" json:"subject_id"`
	Effect      string    `db:"effect" json:"effect"`
}

const (
	EffectAllow = "allow"
	EffectDeny  = "deny"
)

// Validate checks a Policy row.
func (p Policy) Validate() error {
	if err := p.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(p.Action) == "" || strings.TrimSpace(p.SubjectKind) == "" {
		return fmt.Errorf("%w: policy action and subject_kind are required", ErrInvalidRecord)
	}
	if p.SubjectID == uuid.Nil {
		return fmt.Errorf("%w: policy subject_id is required", ErrInvalidRecord)
	}
	if p.Effect != EffectAllow && p.Effect != EffectDeny {
		return fmt.Errorf("%w: policy effect must be %q or %q", ErrInvalidRecord, EffectAllow, EffectDeny)
	}
	return nil
}

// RequestKey records idempotent request results keyed by tenant, actor and key.
type RequestKey struct {
	RecordMeta
	Actor  uuid.UUID       `db:"actor" json:"actor"`
	Key    string          `db:"key" json:"key"`
	Hash   string          `db:"hash" json:"hash"`
	Result json.RawMessage `db:"result" json:"result"`
}

// Validate checks a RequestKey row.
func (r RequestKey) Validate() error {
	if err := r.RecordMeta.Validate(); err != nil {
		return err
	}
	if r.Actor == uuid.Nil {
		return fmt.Errorf("%w: request_key actor is required", ErrInvalidRecord)
	}
	if strings.TrimSpace(r.Key) == "" || strings.TrimSpace(r.Hash) == "" {
		return fmt.Errorf("%w: request_key key and hash are required", ErrInvalidRecord)
	}
	if err := validateJSON(r.Result, "request_key.result"); err != nil {
		return err
	}
	return nil
}

// ImportMap maps a legacy/imported key to a new stable collab ID.
type ImportMap struct {
	RecordMeta
	Source string    `db:"source" json:"source"`
	OldID  string    `db:"old_id" json:"old_id"`
	NewID  uuid.UUID `db:"new_id" json:"new_id"`
	Batch  string    `db:"batch" json:"batch"`
}

// Validate checks an ImportMap row.
func (m ImportMap) Validate() error {
	if err := m.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(m.Source) == "" || strings.TrimSpace(m.OldID) == "" || strings.TrimSpace(m.Batch) == "" {
		return fmt.Errorf("%w: import_map source, old_id and batch are required", ErrInvalidRecord)
	}
	if m.NewID == uuid.Nil {
		return fmt.Errorf("%w: import_map new_id is required", ErrInvalidRecord)
	}
	return nil
}

// Event is an append-only process event.
type Event struct {
	RecordMeta
	Stream  string          `db:"stream" json:"stream"`
	Seq     int64           `db:"seq" json:"seq"`
	Type    string          `db:"type" json:"type"`
	Actor   json.RawMessage `db:"actor" json:"actor"`
	Source  string          `db:"source" json:"source"`
	Refs    json.RawMessage `db:"refs" json:"refs"`
	At      time.Time       `db:"at" json:"at"`
	Payload json.RawMessage `db:"payload" json:"payload"`
}

// Validate checks an Event row. Events are append-only in the database; this
// method validates structure only.
func (e Event) Validate() error {
	if err := e.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(e.Stream) == "" || strings.TrimSpace(e.Type) == "" || strings.TrimSpace(e.Source) == "" {
		return fmt.Errorf("%w: event stream, type and source are required", ErrInvalidRecord)
	}
	if e.Seq <= 0 {
		return fmt.Errorf("%w: event seq must be > 0", ErrInvalidRecord)
	}
	if err := validateJSONObject(e.Actor, "event.actor"); err != nil {
		return err
	}
	if err := validateJSON(e.Refs, "event.refs"); err != nil {
		return err
	}
	if err := validateJSON(e.Payload, "event.payload"); err != nil {
		return err
	}
	if e.At.IsZero() {
		return fmt.Errorf("%w: event at is required", ErrInvalidRecord)
	}
	return nil
}

// Outbox status values.
const (
	OutboxStatusPending = "pending"
	OutboxStatusLeased  = "leased"
	OutboxStatusSent    = "sent"
	OutboxStatusFailed  = "failed"
	OutboxStatusDead    = "dead"
)

// Outbox is a durable delivery work item for an event.
type Outbox struct {
	RecordMeta
	EventID     uuid.UUID  `db:"event_id" json:"event_id"`
	Destination string     `db:"destination" json:"destination"`
	Attempt     int        `db:"attempt" json:"attempt"`
	NextAt      time.Time  `db:"next_at" json:"next_at"`
	Lease       *time.Time `db:"lease" json:"lease,omitempty"`
	Status      string     `db:"status" json:"status"`
}

// Validate checks an Outbox row.
func (o Outbox) Validate() error {
	if err := o.RecordMeta.Validate(); err != nil {
		return err
	}
	if o.EventID == uuid.Nil {
		return fmt.Errorf("%w: outbox event_id is required", ErrInvalidRecord)
	}
	if strings.TrimSpace(o.Destination) == "" {
		return fmt.Errorf("%w: outbox destination is required", ErrInvalidRecord)
	}
	if o.Attempt < 0 {
		return fmt.Errorf("%w: outbox attempt must be >= 0", ErrInvalidRecord)
	}
	if o.NextAt.IsZero() {
		return fmt.Errorf("%w: outbox next_at is required", ErrInvalidRecord)
	}
	switch o.Status {
	case OutboxStatusPending, OutboxStatusLeased, OutboxStatusSent, OutboxStatusFailed, OutboxStatusDead:
	default:
		return fmt.Errorf("%w: unsupported outbox status %q", ErrInvalidRecord, o.Status)
	}
	return nil
}

// InboxEvent records that a consumer has consumed an event.
type InboxEvent struct {
	RecordMeta
	Consumer string    `db:"consumer" json:"consumer"`
	EventID  uuid.UUID `db:"event_id" json:"event_id"`
}

// Validate checks an InboxEvent row.
func (i InboxEvent) Validate() error {
	if err := i.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(i.Consumer) == "" {
		return fmt.Errorf("%w: inbox_event consumer is required", ErrInvalidRecord)
	}
	if i.EventID == uuid.Nil {
		return fmt.Errorf("%w: inbox_event event_id is required", ErrInvalidRecord)
	}
	return nil
}

// Projection is a read model updated from an event stream.
type Projection struct {
	RecordMeta
	Source  string          `db:"source" json:"source"`
	IDRef   uuid.UUID       `db:"id_ref" json:"id_ref"`
	LastSeq int64           `db:"last_seq" json:"last_seq"`
	Data    json.RawMessage `db:"data" json:"data"`
}

// Validate checks a Projection row.
func (p Projection) Validate() error {
	if err := p.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(p.Source) == "" {
		return fmt.Errorf("%w: projection source is required", ErrInvalidRecord)
	}
	if p.IDRef == uuid.Nil {
		return fmt.Errorf("%w: projection id_ref is required", ErrInvalidRecord)
	}
	if p.LastSeq < 0 {
		return fmt.Errorf("%w: projection last_seq must be >= 0", ErrInvalidRecord)
	}
	if err := validateJSON(p.Data, "projection.data"); err != nil {
		return err
	}
	return nil
}

// Relation is a typed, time-bounded edge between two collab objects.
type Relation struct {
	RecordMeta
	SrcKind   string     `db:"src_kind" json:"src_kind"`
	SrcID     uuid.UUID  `db:"src_id" json:"src_id"`
	DstKind   string     `db:"dst_kind" json:"dst_kind"`
	DstID     uuid.UUID  `db:"dst_id" json:"dst_id"`
	Kind      string     `db:"kind" json:"kind"`
	ValidFrom time.Time  `db:"valid_from" json:"valid_from"`
	ValidTo   *time.Time `db:"valid_to" json:"valid_to,omitempty"`
}

// Validate checks a Relation row.
func (r Relation) Validate() error {
	if err := r.RecordMeta.Validate(); err != nil {
		return err
	}
	if strings.TrimSpace(r.SrcKind) == "" || strings.TrimSpace(r.DstKind) == "" || strings.TrimSpace(r.Kind) == "" {
		return fmt.Errorf("%w: relation src_kind, dst_kind and kind are required", ErrInvalidRecord)
	}
	if r.SrcID == uuid.Nil || r.DstID == uuid.Nil {
		return fmt.Errorf("%w: relation src_id and dst_id are required", ErrInvalidRecord)
	}
	if r.ValidFrom.IsZero() {
		return fmt.Errorf("%w: relation valid_from is required", ErrInvalidRecord)
	}
	if r.ValidTo != nil && !r.ValidTo.After(r.ValidFrom) {
		return fmt.Errorf("%w: relation valid_to must be after valid_from", ErrInvalidRecord)
	}
	return nil
}

// Notice is an event notification for a recipient.
type Notice struct {
	RecordMeta
	EventID uuid.UUID  `db:"event_id" json:"event_id"`
	UserID  uuid.UUID  `db:"user_id" json:"user_id"`
	ReadAt  *time.Time `db:"read_at" json:"read_at,omitempty"`
}

// Validate checks a Notice row.
func (n Notice) Validate() error {
	if err := n.RecordMeta.Validate(); err != nil {
		return err
	}
	if n.EventID == uuid.Nil || n.UserID == uuid.Nil {
		return fmt.Errorf("%w: notice event_id and user_id are required", ErrInvalidRecord)
	}
	return nil
}

func validateJSON(raw json.RawMessage, field string) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return fmt.Errorf("%w: %s must be valid JSON", ErrInvalidRecord, field)
	}
	return nil
}

func validateJSONObject(raw json.RawMessage, field string) error {
	if err := validateJSON(raw, field); err != nil {
		return err
	}
	if bytes.TrimSpace(raw)[0] != '{' {
		return fmt.Errorf("%w: %s must be a JSON object", ErrInvalidRecord, field)
	}
	return nil
}
