package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Proof is the shared human/agent evidence value (contract section 6).
type Proof struct {
	Type string `json:"type"`
	Ref  string `json:"ref"`
	Note string `json:"note,omitempty"`
}

var proofTypes = map[string]bool{"file": true, "link": true, "text": true, "commit": true, "pr": true, "test": true, "run": true}

func (p *Proof) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&raw); err != nil {
		return fmt.Errorf("proof must be an object with type, ref, optional note")
	}
	for k := range raw {
		if k != "type" && k != "ref" && k != "note" {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	if v, ok := raw["type"]; ok {
		if err := json.Unmarshal(v, &p.Type); err != nil {
			return fmt.Errorf("type must be a string")
		}
	}
	if v, ok := raw["ref"]; ok {
		if err := json.Unmarshal(v, &p.Ref); err != nil {
			return fmt.Errorf("ref must be a string")
		}
	}
	if v, ok := raw["note"]; ok && string(v) != "null" {
		if err := json.Unmarshal(v, &p.Note); err != nil {
			return fmt.Errorf("note must be a string")
		}
	}
	return nil
}

func validateProof(p *Proof) *Error {
	if p == nil {
		return ErrInvalidField("proof", "proof is required")
	}
	if !proofTypes[p.Type] {
		return ErrInvalidField("proof.type", "proof type must be file, link, text, commit, pr, test, or run")
	}
	if strings.TrimSpace(p.Ref) == "" || len(p.Ref) > 2048 {
		return ErrInvalidField("proof.ref", "proof ref must be 1-2048 characters")
	}
	return nil
}

func normalizeProof(p *Proof) Proof {
	if p == nil {
		return Proof{}
	}
	return Proof{Type: p.Type, Ref: p.Ref, Note: p.Note}
}

// AcceptanceRef pins an acceptance criterion on a confirmed baseline.
type AcceptanceRef struct {
	Kind     string `json:"kind"`
	Criteria string `json:"criteria"`
	Assignee string `json:"assignee"`
}

type BaselineRecord struct {
	ID               string
	Scope            Scope
	RequirementID    string
	No               int64
	State            string
	Title            string
	Snapshot         map[string]any
	Target           string
	Proof            Proof
	AcceptanceRefs   []AcceptanceRef
	SourceChangeID   string
	SourceBaselineID string
	ConfirmedBy      string
	ConfirmedAt      *time.Time
	Rev              int64
	CreatedBy        string
	UpdatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type BaselineView struct {
	ID               string          `json:"id"`
	Scope            Scope           `json:"scope"`
	RequirementID    string          `json:"requirement_id"`
	No               int64           `json:"no"`
	State            string          `json:"state"`
	Title            string          `json:"title"`
	Snapshot         map[string]any  `json:"snapshot"`
	Target           string          `json:"target"`
	Proof            Proof           `json:"proof"`
	AcceptanceRefs   []AcceptanceRef `json:"acceptance_refs"`
	SourceChangeID   string          `json:"source_change_id,omitempty"`
	SourceBaselineID string          `json:"source_baseline_id,omitempty"`
	ConfirmedBy      *string         `json:"confirmed_by"`
	ConfirmedAt      *string         `json:"confirmed_at"`
	Rev              int64           `json:"rev"`
	CreatedBy        string          `json:"created_by"`
	UpdatedBy        string          `json:"updated_by"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
}

func (b BaselineRecord) clone() BaselineRecord {
	r := b
	r.Snapshot = cloneValues(b.Snapshot)
	r.AcceptanceRefs = append([]AcceptanceRef{}, b.AcceptanceRefs...)
	if b.ConfirmedAt != nil {
		t := *b.ConfirmedAt
		r.ConfirmedAt = &t
	}
	return r
}

func (b BaselineRecord) View() BaselineView {
	v := BaselineView{ID: b.ID, Scope: b.Scope, RequirementID: b.RequirementID, No: b.No, State: b.State, Title: b.Title,
		Snapshot: cloneValues(b.Snapshot), Target: b.Target, Proof: b.Proof, AcceptanceRefs: append([]AcceptanceRef{}, b.AcceptanceRefs...),
		SourceChangeID: b.SourceChangeID, SourceBaselineID: b.SourceBaselineID, Rev: b.Rev, CreatedBy: b.CreatedBy,
		UpdatedBy: b.UpdatedBy, CreatedAt: formatTime(b.CreatedAt), UpdatedAt: formatTime(b.UpdatedAt)}
	if len(v.AcceptanceRefs) == 0 {
		v.AcceptanceRefs = []AcceptanceRef{}
	}
	if b.ConfirmedBy != "" {
		cb := b.ConfirmedBy
		v.ConfirmedBy = &cb
	}
	if b.ConfirmedAt != nil {
		ca := formatTime(*b.ConfirmedAt)
		v.ConfirmedAt = &ca
	}
	return v
}

func baselineResourceMeta(b BaselineRecord) *ResourceMeta {
	return &ResourceMeta{ID: b.ID, Kind: "baseline", Subtype: "baseline", Scope: b.Scope, State: b.State, Rev: b.Rev}
}

// BaselineFilter narrows baseline lists.
type BaselineFilter struct {
	RequirementID string
	State         string
}

// BaselineStore persists immutable post-confirm baseline snapshots. Confirm
// and change-approval atomically move the requirement current_baseline pointer
// and append the sync event and outbox delivery row.
type BaselineStore interface {
	Create(ctx context.Context, rec BaselineRecord, actor string, now time.Time) (BaselineRecord, *Error)
	GetByID(ctx context.Context, id string) (BaselineRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter BaselineFilter) ([]BaselineRecord, *Error)
	// CurrentConfirmed returns the requirement's confirmed current baseline,
	// or ErrBaselineRequired when none exists.
	CurrentConfirmed(ctx context.Context, requirementID string) (BaselineRecord, *Error)
	// Confirm finalizes a draft baseline, supersedes the previous confirmed
	// baseline, updates the requirement pointer, and appends the event/outbox.
	Confirm(ctx context.Context, meta BaseConfirmInput) (BaseConfirmResult, *Error)
	SupersedeForChange(ctx context.Context, in ChangeApproveInput) (ChangeApproveResult, *Error)
}

type BaseConfirmInput struct {
	BaselineID       string
	ExpectedRev      int64
	Proof            Proof
	ActorID          string
	ActorType        string
	TaskID           string
	TraceID          string
	Now              time.Time
	SnapshotOverride map[string]any
}

type BaseConfirmResult struct {
	Baseline BaselineRecord
	EventID  string
	Seq      int64
}

type ChangeApproveInput struct {
	ChangeID         string
	ChangeRev        int64
	ExpectedRev      int64
	RequirementID    string
	SourceBaselineID string
	Delta            map[string]any
	Impact           map[string]any
	Kind             string
	Proof            Proof
	ActorID          string
	ActorType        string
	TaskID           string
	TraceID          string
	Now              time.Time
}

type ChangeApproveResult struct {
	Baseline BaselineRecord
	ChangeID string
	EventID  string
	Seq      int64
}

// ---- Event / outbox writer ----

type EventRecord struct {
	ID        string
	TenantID  string
	Scope     Scope
	Stream    string
	Seq       int64
	Type      string
	Source    string
	ActorType string
	ActorID   string
	TaskID    string
	Refs      map[string]any
	Payload   map[string]any
	At        time.Time
	TraceID   string
}

type OutboxRecord struct {
	ID          string
	TenantID    string
	Scope       Scope
	EventID     string
	Destination string
	Status      string
	Attempt     int
}

const DefaultOutboxDestination = "webhook"

// MemoryEventStore records appended events and outbox rows for unit tests.
type MemoryEventStore struct {
	mu      sync.Mutex
	events  []EventRecord
	outbox  []OutboxRecord
	streams map[string]int64
}

func NewMemoryEventStore() *MemoryEventStore {
	return &MemoryEventStore{streams: map[string]int64{}}
}

func (m *MemoryEventStore) Events() []EventRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]EventRecord{}, m.events...)
}
func (m *MemoryEventStore) Outbox() []OutboxRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]OutboxRecord{}, m.outbox...)
}
func (m *MemoryEventStore) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = nil
	m.outbox = nil
	m.streams = map[string]int64{}
}

func eventActor(actorType, actorID, taskID string) map[string]any {
	if actorType == "agent" || taskID != "" {
		a := map[string]any{"type": "agent", "id": actorID}
		if taskID != "" {
			a["task_id"] = taskID
		}
		return a
	}
	return map[string]any{"type": "user", "id": actorID}
}

func (m *MemoryEventStore) appendEvent(ev EventRecord) (EventRecord, *Error) {
	if m == nil {
		return EventRecord{}, ErrInternal()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := ev.TenantID + "\x00" + ev.Source + "\x00" + ev.Stream
	m.streams[key]++
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	ev.Seq = m.streams[key]
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	m.events = append(m.events, ev)
	ob := OutboxRecord{ID: uuid.NewString(), TenantID: ev.TenantID, Scope: ev.Scope, EventID: ev.ID, Destination: DefaultOutboxDestination, Status: "pending"}
	m.outbox = append(m.outbox, ob)
	return ev, nil
}

type eventEnvelope struct {
	EventID       string         `json:"event_id"`
	TenantID      string         `json:"tenant_id"`
	Scope         Scope          `json:"scope"`
	Source        string         `json:"source"`
	StreamID      string         `json:"stream_id"`
	Seq           int64          `json:"seq"`
	SchemaVersion string         `json:"schema_version"`
	Type          string         `json:"type"`
	Actor         map[string]any `json:"actor"`
	OccurredAt    string         `json:"occurred_at"`
	TraceID       string         `json:"trace_id"`
	Refs          map[string]any `json:"refs"`
	Payload       map[string]any `json:"payload"`
}

func buildBaselineConfirmedEvent(scope Scope, requirementID string, b BaselineRecord, sourceVersion int64, changeID, kind string, actorType, actorID, taskID, traceID string, now time.Time, eventID string) EventRecord {
	if eventID == "" {
		eventID = uuid.NewString()
	}
	payload := map[string]any{
		"baseline_id":     b.ID,
		"requirement_id":  requirementID,
		"no":              b.No,
		"source_version":  sourceVersion,
		"snapshot":        cloneValues(b.Snapshot),
		"target":          b.Target,
		"acceptance_refs": append([]AcceptanceRef{}, b.AcceptanceRefs...),
		"proof":           b.Proof,
	}
	if changeID != "" {
		payload["change_id"] = changeID
	}
	if kind != "" {
		payload["change_kind"] = kind
	}
	refs := map[string]any{"requirement_id": requirementID, "baseline_id": b.ID}
	if changeID != "" {
		refs["change_id"] = changeID
	}
	return EventRecord{
		ID: eventID, TenantID: scope.TenantID, Scope: scope, Stream: "requirement:" + requirementID,
		Type: "demand.baseline.confirmed", Source: "demand", ActorType: actorType, ActorID: actorID,
		TaskID: taskID, Refs: refs, Payload: payload, At: now.UTC(), TraceID: traceID,
	}
}

func insertEventPG(ctx context.Context, q PGExecutor, ev EventRecord, now time.Time) (EventRecord, *Error) {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	var seq int64
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text`, ev.TenantID, ev.Stream).Scan(&seq); err != nil {
		return EventRecord{}, ErrInternal()
	}
	ev.Seq = seq
	actor, _ := json.Marshal(eventActor(ev.ActorType, ev.ActorID, ev.TaskID))
	refs, _ := json.Marshal(ev.Refs)
	payload, _ := json.Marshal(ev.Payload)
	_, err := q.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $15::timestamptz, $16::jsonb)`,
		ev.ID, ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		nullableScopeUUID(ev.ActorID), now.UTC(), ev.Stream, seq, ev.Type, actor, ev.Source, refs, now.UTC(), payload)
	if err != nil {
		return EventRecord{}, ErrInternal()
	}
	_, err = q.Exec(ctx, `INSERT INTO collab.outbox (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		event_id, destination, status, attempt, next_at
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::text, 'pending', 0, $7::timestamptz)`,
		ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		nullableScopeUUID(ev.ActorID), now.UTC(), ev.ID, DefaultOutboxDestination)
	if err != nil {
		return EventRecord{}, ErrInternal()
	}
	return ev, nil
}

// ---- baseline snapshot validation ----

var baselineAllowedKeys = map[string]string{
	"title": "title", "goal": "goal", "value": "goal", "scope_boundary": "scope_boundary", "scope": "scope_boundary",
	"acceptance_criteria": "acceptance_criteria", "acceptance": "acceptance_criteria", "priority": "priority",
	"constraints": "constraints", "key_constraints": "constraints", "roles": "roles", "related_roles": "roles", "people": "roles",
	"dependencies": "dependencies", "risks": "risks", "dependency_risks": "dependencies", "dependencies_and_risks": "dependencies_and_risks",
	"expected_at": "expected_at", "expected_time": "expected_at", "expected": "expected_at", "handover_target": "handover_target", "target": "target",
	"acceptance_refs": "acceptance_refs",
}

var forbiddenDomainTokens = []string{"architect", "solution", "technical_proposal", "tech_design", "design_doc", "task_breakdown", "wbs", "sprint_task", "development", "test_entry", "testing", "test_plan", "test_case", "implementation", "code_entry", "repo", "branch", "commit", "dispatch"}

func validateBaselineSnapshot(raw map[string]any) (map[string]any, *Error) {
	if raw == nil {
		raw = map[string]any{}
	}
	out := map[string]any{}
	for k, v := range raw {
		if v == nil {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(k))
		for _, bad := range forbiddenDomainTokens {
			if strings.Contains(lower, bad) {
				return nil, ErrInvalidField("snapshot."+k, "field is outside the requirement domain")
			}
		}
		canon, ok := baselineAllowedKeys[lower]
		if !ok {
			return nil, ErrInvalidField("snapshot."+k, "unknown baseline snapshot field")
		}
		if canon == "acceptance_refs" {
			// Normalized separately by the handler.
			continue
		}
		out[canon] = v
	}
	return out, nil
}

func mergeSnapshot(base, delta map[string]any) map[string]any {
	out := cloneValues(base)
	for k, v := range delta {
		if v == nil {
			delete(out, k)
			continue
		}
		out[k] = v
	}
	return out
}

func acceptanceRefsValue(v any) ([]AcceptanceRef, *Error) {
	if v == nil {
		return []AcceptanceRef{}, nil
	}
	data, err := json.Marshal(v)
	if err != nil {
		return nil, ErrInvalidField("snapshot.acceptance_refs", "invalid acceptance_refs")
	}
	var refs []AcceptanceRef
	if err := json.Unmarshal(data, &refs); err != nil {
		return nil, ErrInvalidField("snapshot.acceptance_refs", "acceptance_refs must be an array of {kind, criteria, assignee}")
	}
	for i, r := range refs {
		if r.Kind != "stage_acceptance" && r.Kind != "final_acceptance" && r.Kind != "user_final" {
			return nil, ErrInvalidField(fmt.Sprintf("snapshot.acceptance_refs[%d].kind", i), "invalid acceptance kind")
		}
		if strings.TrimSpace(r.Criteria) == "" {
			return nil, ErrInvalidField(fmt.Sprintf("snapshot.acceptance_refs[%d].criteria", i), "criteria is required")
		}
		if !ValidUUID(r.Assignee) {
			return nil, ErrInvalidField(fmt.Sprintf("snapshot.acceptance_refs[%d].assignee", i), "assignee must be a UUID")
		}
	}
	if refs == nil {
		refs = []AcceptanceRef{}
	}
	return refs, nil
}

// ---- memory baseline store ----

type MemoryBaselineStore struct {
	mu       sync.Mutex
	records  map[string]BaselineRecord
	reqStore *MemoryRequirementStore
	events   *MemoryEventStore
}

func NewMemoryBaselineStore(reqStore *MemoryRequirementStore, events *MemoryEventStore) *MemoryBaselineStore {
	if events == nil {
		events = NewMemoryEventStore()
	}
	return &MemoryBaselineStore{records: map[string]BaselineRecord{}, reqStore: reqStore, events: events}
}

func (s *MemoryBaselineStore) Events() *MemoryEventStore { return s.events }

func (s *MemoryBaselineStore) Create(_ context.Context, rec BaselineRecord, actor string, now time.Time) (BaselineRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.State = "draft"
	rec.No = 0
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	s.records[rec.ID] = rec.clone()
	return rec.clone(), nil
}

func (s *MemoryBaselineStore) GetByID(_ context.Context, id string) (BaselineRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.records[id]
	if !ok {
		return BaselineRecord{}, ErrNotFound()
	}
	return r.clone(), nil
}

func (s *MemoryBaselineStore) List(_ context.Context, tenantID string, scope Scope, filter BaselineFilter) ([]BaselineRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []BaselineRecord{}
	for _, r := range s.records {
		if r.Scope.TenantID != tenantID || r.Scope.Kind != scope.Kind || r.Scope.ScopeKey() != scope.ScopeKey() {
			continue
		}
		if filter.RequirementID != "" && r.RequirementID != filter.RequirementID {
			continue
		}
		if filter.State != "" && r.State != filter.State {
			continue
		}
		out = append(out, r.clone())
	}
	return out, nil
}

func (s *MemoryBaselineStore) CurrentConfirmed(ctx context.Context, requirementID string) (BaselineRecord, *Error) {
	if s.reqStore == nil {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed baseline")
	}
	req, err := s.reqStore.GetByID(ctx, requirementID)
	if err != nil {
		return BaselineRecord{}, err
	}
	if req.CurrentBaseline == "" {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed baseline; confirm a baseline first")
	}
	s.mu.Lock()
	r, ok := s.records[req.CurrentBaseline]
	s.mu.Unlock()
	if !ok || r.State != "confirmed" {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed current baseline")
	}
	return r.clone(), nil
}

func (s *MemoryBaselineStore) supersedeLocked(requirementID string, now time.Time, actor string) {
	for id, r := range s.records {
		if r.RequirementID == requirementID && r.State == "confirmed" {
			r.State = "superseded"
			r.UpdatedBy = actor
			r.UpdatedAt = now.UTC()
			r.Rev++
			s.records[id] = r.clone()
		}
	}
}

func (s *MemoryBaselineStore) setRequirementPointer(ctx context.Context, requirementID, baselineID, actor string, now time.Time) (RequirementRecord, *Error) {
	if s.reqStore == nil {
		return RequirementRecord{}, ErrInternal()
	}
	s.reqStore.mu.Lock()
	defer s.reqStore.mu.Unlock()
	req, ok := s.reqStore.records[requirementID]
	if !ok {
		return RequirementRecord{}, ErrNotFound()
	}
	if req.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if req.HandoverLockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	req.CurrentBaseline = baselineID
	req.Rev++
	req.UpdatedBy = actor
	req.UpdatedAt = now.UTC()
	s.reqStore.records[requirementID] = cloneRequirementRecord(req)
	return cloneRequirementRecord(req), nil
}

func (s *MemoryBaselineStore) Confirm(ctx context.Context, in BaseConfirmInput) (BaseConfirmResult, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.records[in.BaselineID]
	if !ok {
		return BaseConfirmResult{}, ErrNotFound()
	}
	if b.State != "draft" {
		return BaseConfirmResult{}, ErrInvalidEdge("only draft baselines can be confirmed")
	}
	if b.Rev != in.ExpectedRev {
		return BaseConfirmResult{}, ErrRevConflict("")
	}
	var maxNo int64
	for _, r := range s.records {
		if r.RequirementID == b.RequirementID && r.No > maxNo {
			maxNo = r.No
		}
	}
	now := in.Now.UTC()
	s.supersedeLocked(b.RequirementID, now, in.ActorID)
	b.No = maxNo + 1
	b.State = "confirmed"
	b.Proof = in.Proof
	if len(in.SnapshotOverride) > 0 {
		b.Snapshot = cloneValues(in.SnapshotOverride)
	}
	b.ConfirmedBy = in.ActorID
	t := now
	b.ConfirmedAt = &t
	b.UpdatedBy = in.ActorID
	b.UpdatedAt = now
	b.Rev++
	req, perr := s.setRequirementPointer(ctx, b.RequirementID, b.ID, in.ActorID, now)
	if perr != nil {
		return BaseConfirmResult{}, perr
	}
	s.records[b.ID] = b.clone()
	ev, err := s.events.appendEvent(buildBaselineConfirmedEvent(b.Scope, b.RequirementID, b, req.Rev, "", "", in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, ""))
	if err != nil {
		return BaseConfirmResult{}, err
	}
	return BaseConfirmResult{Baseline: b.clone(), EventID: ev.ID, Seq: ev.Seq}, nil
}

func (s *MemoryBaselineStore) SupersedeForChange(ctx context.Context, in ChangeApproveInput) (ChangeApproveResult, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	src, ok := s.records[in.SourceBaselineID]
	if !ok {
		return ChangeApproveResult{}, ErrNotFound()
	}
	if src.RequirementID != in.RequirementID {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	var maxNo int64
	for _, r := range s.records {
		if r.RequirementID == in.RequirementID && r.No > maxNo {
			maxNo = r.No
		}
	}
	now := in.Now.UTC()
	s.supersedeLocked(in.RequirementID, now, in.ActorID)
	snapshot := mergeSnapshot(src.Snapshot, in.Delta)
	id := uuid.NewString()
	b := BaselineRecord{ID: id, Scope: src.Scope, RequirementID: in.RequirementID, No: maxNo + 1, State: "confirmed",
		Title: src.Title, Snapshot: snapshot, Target: src.Target, Proof: in.Proof, AcceptanceRefs: append([]AcceptanceRef{}, src.AcceptanceRefs...),
		SourceChangeID: in.ChangeID, SourceBaselineID: src.ID, ConfirmedBy: in.ActorID, ConfirmedAt: &now,
		Rev: 1, CreatedBy: in.ActorID, UpdatedBy: in.ActorID, CreatedAt: now, UpdatedAt: now}
	req, perr := s.setRequirementPointer(ctx, in.RequirementID, id, in.ActorID, now)
	if perr != nil {
		return ChangeApproveResult{}, perr
	}
	s.records[id] = b.clone()
	ev, err := s.events.appendEvent(buildBaselineConfirmedEvent(b.Scope, in.RequirementID, b, req.Rev, in.ChangeID, in.Kind, in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, ""))
	if err != nil {
		return ChangeApproveResult{}, err
	}
	return ChangeApproveResult{Baseline: b.clone(), ChangeID: in.ChangeID, EventID: ev.ID, Seq: ev.Seq}, nil
}

// ---- PostgreSQL baseline store ----

type PGBaselineStore struct {
	db PGExecutor
	tx PGTxBeginner
}

func NewPGBaselineStore(db PGExecutor) *PGBaselineStore { return NewPGBaselineStoreWithTx(db, nil) }
func NewPGBaselineStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGBaselineStore {
	if tx == nil {
		if b, ok := db.(PGTxBeginner); ok {
			tx = b
		}
	}
	return &PGBaselineStore{db: db, tx: tx}
}

const baselineColumns = `id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text,
	requirement_id::text, COALESCE(no, 0), state, title, snapshot, target, proof, acceptance_refs_json,
	COALESCE(source_change_id::text, ''), COALESCE(source_baseline_id::text, ''), COALESCE(confirmed_by::text, ''),
	confirmed_at, rev, created_by::text, updated_by::text, created_at, updated_at`

func scanBaseline(row interface{ Scan(dest ...any) error }) (BaselineRecord, error) {
	var b BaselineRecord
	var scopeKey, proofJSON, refsJSON []byte
	var snapshotJSON []byte
	var confirmedAt pgtype.Timestamptz
	err := row.Scan(&b.ID, &b.Scope.TenantID, &b.Scope.Kind, &b.Scope.WorkspaceID, &b.Scope.ProjectID, &scopeKey,
		&b.RequirementID, &b.No, &b.State, &b.Title, &snapshotJSON, &b.Target, &proofJSON, &refsJSON,
		&b.SourceChangeID, &b.SourceBaselineID, &b.ConfirmedBy, &confirmedAt, &b.Rev, &b.CreatedBy, &b.UpdatedBy, &b.CreatedAt, &b.UpdatedAt)
	if err != nil {
		return BaselineRecord{}, err
	}
	_ = json.Unmarshal(snapshotJSON, &b.Snapshot)
	if b.Snapshot == nil {
		b.Snapshot = map[string]any{}
	}
	_ = json.Unmarshal(proofJSON, &b.Proof)
	_ = json.Unmarshal(refsJSON, &b.AcceptanceRefs)
	if b.AcceptanceRefs == nil {
		b.AcceptanceRefs = []AcceptanceRef{}
	}
	if confirmedAt.Valid {
		t := confirmedAt.Time
		b.ConfirmedAt = &t
	}
	return b, nil
}

func scanBaselineRow(row interface{ Scan(dest ...any) error }) (BaselineRecord, *Error) {
	b, err := scanBaseline(row)
	if err == nil {
		return b, nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return BaselineRecord{}, ErrNotFound()
	}
	return BaselineRecord{}, ErrInternal()
}

func (s *PGBaselineStore) Create(ctx context.Context, rec BaselineRecord, actor string, now time.Time) (BaselineRecord, *Error) {
	if s == nil || s.db == nil {
		return BaselineRecord{}, ErrInternal()
	}
	snapshot, _ := json.Marshal(cloneValues(rec.Snapshot))
	proof, _ := json.Marshal(rec.Proof)
	refs, _ := json.Marshal(rec.AcceptanceRefs)
	if refs == nil || string(refs) == "null" {
		refs = []byte("[]")
	}
	row := s.db.QueryRow(ctx, `INSERT INTO collab.baseline (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, state, title, snapshot, target, proof, acceptance_refs_json
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, 'draft', $9::text, $10::jsonb, $11::text, $12::jsonb, $13::jsonb)
	RETURNING `+baselineColumns,
		rec.Scope.TenantID, string(rec.Scope.Kind), nullableScopeUUID(rec.Scope.WorkspaceID), nullableScopeUUID(rec.Scope.ProjectID), rec.Scope.ScopeKey(),
		nullableScopeUUID(actor), now.UTC(), rec.RequirementID, rec.Title, snapshot, rec.Target, proof, refs)
	return scanBaselineRow(row)
}

func (s *PGBaselineStore) GetByID(ctx context.Context, id string) (BaselineRecord, *Error) {
	if s == nil || s.db == nil {
		return BaselineRecord{}, ErrInternal()
	}
	if !ValidUUID(id) {
		return BaselineRecord{}, ErrNotFound()
	}
	return scanBaselineRow(s.db.QueryRow(ctx, `SELECT `+baselineColumns+` FROM collab.baseline WHERE id = $1::uuid`, id))
}

func (s *PGBaselineStore) List(ctx context.Context, tenantID string, scope Scope, filter BaselineFilter) ([]BaselineRecord, *Error) {
	if s == nil || s.db == nil {
		return nil, ErrInternal()
	}
	sb := strings.Builder{}
	sb.WriteString(`SELECT ` + baselineColumns + ` FROM collab.baseline WHERE tenant_id = $1::uuid AND scope_kind = $2::text AND scope_key = $3::uuid`)
	args := []any{tenantID, string(scope.Kind), scope.ScopeKey()}
	n := 4
	if filter.RequirementID != "" {
		sb.WriteString(fmt.Sprintf(` AND requirement_id = $%d::uuid`, n))
		args = append(args, filter.RequirementID)
		n++
	}
	if filter.State != "" {
		sb.WriteString(fmt.Sprintf(` AND state = $%d::text`, n))
		args = append(args, filter.State)
		n++
	}
	sb.WriteString(` ORDER BY created_at ASC, id ASC`)
	rows, err := s.db.Query(ctx, sb.String(), args...)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := []BaselineRecord{}
	for rows.Next() {
		b, err := scanBaseline(rows)
		if err != nil {
			return nil, ErrInternal()
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *PGBaselineStore) CurrentConfirmed(ctx context.Context, requirementID string) (BaselineRecord, *Error) {
	if s == nil || s.db == nil {
		return BaselineRecord{}, ErrInternal()
	}
	if !ValidUUID(requirementID) {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed baseline")
	}
	var state string
	var current string
	err := s.db.QueryRow(ctx, `SELECT COALESCE(current_baseline::text, ''), state FROM collab.requirement WHERE id = $1::uuid`, requirementID).Scan(&current, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return BaselineRecord{}, ErrNotFound()
	}
	if err != nil {
		return BaselineRecord{}, ErrInternal()
	}
	if current == "" {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed baseline; confirm a baseline first")
	}
	b, bErr := s.GetByID(ctx, current)
	if bErr != nil {
		return BaselineRecord{}, bErr
	}
	if b.State != "confirmed" {
		return BaselineRecord{}, ErrBaselineRequired("requirement has no confirmed current baseline")
	}
	b.State = "confirmed"
	return b, nil
}

func lockRequirementForBaseline(ctx context.Context, tx pgx.Tx, tenantID, requirementID string) (RequirementRecord, *Error) {
	var archivedAt pgtype.Timestamptz
	var lockID string
	err := tx.QueryRow(ctx, `SELECT COALESCE(handover_lock_id::text, ''), archived_at FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, requirementID).Scan(&lockID, &archivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return RequirementRecord{}, ErrNotFound()
	}
	if err != nil {
		return RequirementRecord{}, ErrInternal()
	}
	if archivedAt.Valid {
		return RequirementRecord{}, requirementArchivedError()
	}
	if lockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	return RequirementRecord{ID: requirementID}, nil
}

func (s *PGBaselineStore) Confirm(ctx context.Context, in BaseConfirmInput) (BaseConfirmResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	b, err := s.GetByID(ctx, in.BaselineID)
	if err != nil {
		return BaseConfirmResult{}, err
	}
	if b.State != "draft" {
		return BaseConfirmResult{}, ErrInvalidEdge("only draft baselines can be confirmed")
	}
	if b.Rev != in.ExpectedRev {
		return BaseConfirmResult{}, ErrRevConflict("")
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockRequirementForBaseline(ctx, tx, b.Scope.TenantID, b.RequirementID); err != nil {
		return BaseConfirmResult{}, err
	}
	var lockRev int64
	var state string
	var dbNow time.Time
	if err := tx.QueryRow(ctx, `SELECT rev, state, updated_at FROM collab.baseline WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, b.Scope.TenantID, b.ID).Scan(&lockRev, &state, &dbNow); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BaseConfirmResult{}, ErrNotFound()
		}
		return BaseConfirmResult{}, ErrInternal()
	}
	if lockRev != in.ExpectedRev || state != "draft" {
		return BaseConfirmResult{}, ErrRevConflict("")
	}
	var maxNo int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(no), 0) FROM collab.baseline WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, b.Scope.TenantID, b.RequirementID).Scan(&maxNo); err != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	now := in.Now.UTC()
	if _, err := tx.Exec(ctx, `UPDATE collab.baseline SET state = 'superseded', rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz
		WHERE tenant_id = $3::uuid AND requirement_id = $4::uuid AND state = 'confirmed'`, nullableScopeUUID(in.ActorID), now, b.Scope.TenantID, b.RequirementID); err != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	proof, _ := json.Marshal(in.Proof)
	snapshot := b.Snapshot
	if len(in.SnapshotOverride) > 0 {
		snapshot = in.SnapshotOverride
	}
	snapshotJSON, _ := json.Marshal(cloneValues(snapshot))
	refs, _ := json.Marshal(b.AcceptanceRefs)
	if len(refs) == 0 || string(refs) == "null" {
		refs = []byte("[]")
	}
	no := maxNo + 1
	row := tx.QueryRow(ctx, `UPDATE collab.baseline SET no = $1, state = 'confirmed', proof = $2::jsonb, snapshot = $3::jsonb,
		confirmed_by = $4::uuid, confirmed_at = $5::timestamptz, rev = rev + 1, updated_by = $4::uuid, updated_at = $5::timestamptz
		WHERE tenant_id = $6::uuid AND id = $7::uuid RETURNING `+baselineColumns,
		no, proof, snapshotJSON, nullableScopeUUID(in.ActorID), now, b.Scope.TenantID, b.ID)
	confirmed, scanErr := scanBaselineRow(row)
	if scanErr != nil {
		return BaseConfirmResult{}, scanErr
	}
	var reqRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.requirement SET current_baseline = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $4::uuid AND id = $5::uuid RETURNING rev`, b.ID, nullableScopeUUID(in.ActorID), now, b.Scope.TenantID, b.RequirementID).Scan(&reqRev); err != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	confirmed.AcceptanceRefs = b.AcceptanceRefs
	ev := buildBaselineConfirmedEvent(confirmed.Scope, confirmed.RequirementID, confirmed, reqRev, "", "", in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, "")
	stored, evErr := insertEventPG(ctx, tx, ev, now)
	if evErr != nil {
		return BaseConfirmResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	return BaseConfirmResult{Baseline: confirmed, EventID: stored.ID, Seq: stored.Seq}, nil
}

func (s *PGBaselineStore) SupersedeForChange(ctx context.Context, in ChangeApproveInput) (ChangeApproveResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	src, err := s.GetByID(ctx, in.SourceBaselineID)
	if err != nil {
		return ChangeApproveResult{}, err
	}
	if src.RequirementID != in.RequirementID {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockRequirementForBaseline(ctx, tx, src.Scope.TenantID, in.RequirementID); err != nil {
		return ChangeApproveResult{}, err
	}
	var maxNo int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(no), 0) FROM collab.baseline WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, src.Scope.TenantID, in.RequirementID).Scan(&maxNo); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	now := in.Now.UTC()
	if _, err := tx.Exec(ctx, `UPDATE collab.baseline SET state = 'superseded', rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz
		WHERE tenant_id = $3::uuid AND requirement_id = $4::uuid AND state = 'confirmed'`, nullableScopeUUID(in.ActorID), now, src.Scope.TenantID, in.RequirementID); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	snapshot := mergeSnapshot(src.Snapshot, in.Delta)
	snapshotJSON, _ := json.Marshal(snapshot)
	proof, _ := json.Marshal(in.Proof)
	refs, _ := json.Marshal(src.AcceptanceRefs)
	if len(refs) == 0 || string(refs) == "null" {
		refs = []byte("[]")
	}
	row := tx.QueryRow(ctx, `INSERT INTO collab.baseline (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json,
		source_change_id, source_baseline_id, confirmed_by, confirmed_at
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9, 'confirmed', $10::text, $11::jsonb, $12::text, $13::jsonb, $14::jsonb,
		$15::uuid, $16::uuid, $6::uuid, $7::timestamptz)
	RETURNING `+baselineColumns,
		src.Scope.TenantID, string(src.Scope.Kind), nullableScopeUUID(src.Scope.WorkspaceID), nullableScopeUUID(src.Scope.ProjectID), src.Scope.ScopeKey(),
		nullableScopeUUID(in.ActorID), now, in.RequirementID, maxNo+1, src.Title, snapshotJSON, src.Target, proof, refs,
		in.ChangeID, src.ID)
	created, scanErr := scanBaselineRow(row)
	if scanErr != nil {
		return ChangeApproveResult{}, scanErr
	}
	var reqRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.requirement SET current_baseline = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $4::uuid AND id = $5::uuid RETURNING rev`, created.ID, nullableScopeUUID(in.ActorID), now, src.Scope.TenantID, in.RequirementID).Scan(&reqRev); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	created.AcceptanceRefs = src.AcceptanceRefs
	proofJSON, _ := json.Marshal(in.Proof)
	var changeRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.change_req SET state = 'confirmed', to_id = $1::uuid,
		decided_by = $2::uuid, decided_at = $3::timestamptz, decision_proof = $4::jsonb,
		rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $5::uuid AND id = $6::uuid AND rev = $7 AND archived_at IS NULL AND state = 'pending_confirm'
		RETURNING rev`, created.ID, nullableScopeUUID(in.ActorID), now, proofJSON, src.Scope.TenantID, in.ChangeID, in.ChangeRev).Scan(&changeRev); err != nil {
		return ChangeApproveResult{}, ErrRevConflict("")
	}
	ev := buildBaselineConfirmedEvent(created.Scope, in.RequirementID, created, reqRev, in.ChangeID, in.Kind, in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, "")
	stored, evErr := insertEventPG(ctx, tx, ev, now)
	if evErr != nil {
		return ChangeApproveResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	return ChangeApproveResult{Baseline: created, ChangeID: in.ChangeID, EventID: stored.ID, Seq: stored.Seq}, nil
}
