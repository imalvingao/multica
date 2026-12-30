package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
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
	Q             string
	IDs           []string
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
	if ev.Source == "" {
		ev.Source = "demand"
	}
	// Sequences are allocated per (tenant, source, stream) under a
	// transaction-scoped advisory lock, matching the shared event store and
	// the event_source_stream_seq_unique constraint.
	lockKey := ev.TenantID + "|" + ev.Source + "|" + ev.Stream
	if _, err := q.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
		return EventRecord{}, ErrInternal()
	}
	var seq int64
	if err := q.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM collab.event WHERE tenant_id = $1::uuid AND source = $2::text AND stream = $3::text`, ev.TenantID, ev.Source, ev.Stream).Scan(&seq); err != nil {
		return EventRecord{}, ErrInternal()
	}
	ev.Seq = seq
	actor, _ := json.Marshal(eventActor(ev.ActorType, ev.ActorID, ev.TaskID))
	refs, _ := json.Marshal(ev.Refs)
	payload, _ := json.Marshal(ev.Payload)
	_, err := q.Exec(ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload, trace_id
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8::timestamptz, $8::timestamptz,
		$9::text, $10, $11::text, $12::jsonb, $13::text, $14::jsonb, $15::timestamptz, $16::jsonb, $17::text)`,
		ev.ID, ev.TenantID, string(ev.Scope.Kind), nullableScopeUUID(ev.Scope.WorkspaceID), nullableScopeUUID(ev.Scope.ProjectID), ev.Scope.ScopeKey(),
		nullableScopeUUID(ev.ActorID), now.UTC(), ev.Stream, seq, ev.Type, actor, ev.Source, refs, now.UTC(), payload, ev.TraceID)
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

// baselineAllowedKeys maps accepted snapshot/delta keys to the canonical
// frozen-baseline field names.
var baselineAllowedKeys = map[string]string{
	"title":                  "title",
	"goal":                   "goal",
	"value":                  "goal",
	"target":                 "target",
	"handover_target":        "target",
	"scope_boundary":         "scope_boundary",
	"scope":                  "scope_boundary",
	"acceptance_criteria":    "acceptance_criteria",
	"acceptance":             "acceptance_criteria",
	"priority":               "priority",
	"constraints":            "constraints",
	"key_constraints":        "constraints",
	"roles":                  "roles",
	"related_roles":          "roles",
	"people":                 "roles",
	"dependency_risks":       "dependency_risks",
	"dependencies":           "dependency_risks",
	"risks":                  "dependency_risks",
	"dependencies_and_risks": "dependency_risks",
	"expected_at":            "expected_at",
	"expected_time":          "expected_at",
	"expected":               "expected_at",
	"acceptance_refs":        "acceptance_refs",
}

// baselineRequiredFields is the fixed content set frozen by baseline
// confirmation (REQ P2-REQ-05). acceptance_refs is optional and may be empty.
var baselineRequiredFields = []string{
	"title", "goal", "target", "scope_boundary", "acceptance_criteria",
	"priority", "constraints", "roles", "dependency_risks", "expected_at",
}

var forbiddenDomainTokens = []string{"architect", "solution", "technical_proposal", "tech_design", "design_doc", "task_breakdown", "wbs", "sprint_task", "development", "test_entry", "testing", "test_plan", "test_case", "implementation", "code_entry", "repo", "branch", "commit", "dispatch"}

func baselineFieldPath(prefix, key string) string {
	if prefix == "" {
		prefix = "snapshot"
	}
	return prefix + "." + key
}

func jsonRoundTrip(v any, dst any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func baselineStringValue(path string, v any) (string, *Error) {
	s, ok := v.(string)
	if !ok {
		return "", ErrInvalidField(path, "field must be a string")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrInvalidField(path, "field must not be empty")
	}
	return s, nil
}

func baselineStringList(path string, v any, allowEmpty bool) ([]string, *Error) {
	var raw []any
	if err := jsonRoundTrip(v, &raw); err != nil {
		return nil, ErrInvalidField(path, "field must be an array of non-empty strings")
	}
	if len(raw) == 0 && !allowEmpty {
		return nil, ErrInvalidField(path, "field must contain at least one item")
	}
	out := make([]string, 0, len(raw))
	for i, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "item must be a string")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, ErrInvalidField(fmt.Sprintf("%s[%d]", path, i), "item must not be empty")
		}
		out = append(out, s)
	}
	return out, nil
}

func baselineAcceptanceCriteriaValue(path string, v any) (any, *Error) {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil, ErrInvalidField(path, "field must not be empty")
		}
		return s, nil
	}
	items, err := baselineStringList(path, v, false)
	if err != nil {
		return nil, ErrInvalidField(path, "field must be a non-empty string or a non-empty array of non-empty strings")
	}
	return items, nil
}

func baselineRolesValue(path string, v any) ([]any, *Error) {
	var raw []any
	if err := jsonRoundTrip(v, &raw); err != nil {
		return nil, ErrInvalidField(path, "roles must be an array of role strings or {role, users} objects")
	}
	if len(raw) == 0 {
		return nil, ErrInvalidField(path, "roles must contain at least one item")
	}
	out := make([]any, 0, len(raw))
	for i, item := range raw {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		switch typed := item.(type) {
		case string:
			role := strings.TrimSpace(typed)
			if role == "" {
				return nil, ErrInvalidField(itemPath, "role must not be empty")
			}
			out = append(out, role)
		case map[string]any:
			roleRaw, ok := typed["role"]
			if !ok {
				return nil, ErrInvalidField(itemPath+".role", "role is required")
			}
			role, err := baselineStringValue(itemPath+".role", roleRaw)
			if err != nil {
				return nil, err
			}
			entry := map[string]any{"role": role}
			if usersRaw, hasUsers := typed["users"]; hasUsers {
				users, uerr := baselineStringList(itemPath+".users", usersRaw, false)
				if uerr != nil {
					return nil, uerr
				}
				for j, user := range users {
					if !ValidUUID(user) || strings.ToLower(user) != user {
						return nil, ErrInvalidField(fmt.Sprintf("%s.users[%d]", itemPath, j), "user id must be a canonical UUID")
					}
				}
				entry["users"] = users
			}
			for k := range typed {
				if k != "role" && k != "users" {
					return nil, ErrInvalidField(itemPath+"."+k, "unknown role detail field")
				}
			}
			out = append(out, entry)
		default:
			return nil, ErrInvalidField(itemPath, "role item must be a string or {role, users} object")
		}
	}
	return out, nil
}

// canonicalizeBaselineFields validates field names, domain boundaries, scalar
// types and structures. It does not require all fixed fields to be present;
// draft creation validates shape while confirmation validates completeness.
// When includeAcceptanceRefs is true, acceptance_refs is retained in the
// returned map (used by change deltas); otherwise it is validated and omitted.
func canonicalizeBaselineFields(raw map[string]any, prefix string, includeAcceptanceRefs bool) (map[string]any, *Error) {
	if raw == nil {
		raw = map[string]any{}
	}
	out := map[string]any{}
	for k, v := range raw {
		path := baselineFieldPath(prefix, k)
		lower := strings.ToLower(strings.TrimSpace(k))
		for _, bad := range forbiddenDomainTokens {
			if strings.Contains(lower, bad) {
				return nil, ErrInvalidField(path, "field is outside the requirement domain")
			}
		}
		canon, ok := baselineAllowedKeys[lower]
		if !ok {
			return nil, ErrInvalidField(path, "unknown baseline snapshot field")
		}
		if v == nil {
			return nil, ErrInvalidField(path, "field must not be null")
		}
		switch canon {
		case "title", "goal", "target", "scope_boundary", "priority", "expected_at":
			sv, err := baselineStringValue(path, v)
			if err != nil {
				return nil, err
			}
			out[canon] = sv
		case "acceptance_criteria":
			av, err := baselineAcceptanceCriteriaValue(path, v)
			if err != nil {
				return nil, err
			}
			out[canon] = av
		case "constraints":
			lv, err := baselineStringList(path, v, false)
			if err != nil {
				return nil, err
			}
			out[canon] = lv
		case "roles":
			rv, err := baselineRolesValue(path, v)
			if err != nil {
				return nil, err
			}
			out[canon] = rv
		case "dependency_risks":
			lv, err := baselineStringList(path, v, false)
			if err != nil {
				return nil, err
			}
			out[canon] = lv
		case "acceptance_refs":
			refs, err := acceptanceRefsValueAt(v, path)
			if err != nil {
				return nil, err
			}
			if includeAcceptanceRefs {
				out[canon] = refs
			}
		}
	}
	return out, nil
}

// validateBaselineSnapshot validates a draft snapshot's names, types and
// structure. Completeness is enforced when the snapshot is frozen by Confirm
// or by a change decision (validateFinalBaselineSnapshot).
func validateBaselineSnapshot(raw map[string]any) (map[string]any, *Error) {
	return canonicalizeBaselineFields(raw, "snapshot", false)
}

// validateBaselineDelta validates a partial change delta; acceptance_refs may
// be present to replace the source baseline's pinned acceptance references.
func validateBaselineDelta(raw map[string]any) (map[string]any, *Error) {
	return canonicalizeBaselineFields(raw, "delta", true)
}

// validateFinalBaselineSnapshot validates a complete merged snapshot before it
// is frozen on a confirmed baseline.
func validateFinalBaselineSnapshot(raw map[string]any) (map[string]any, *Error) {
	out, err := canonicalizeBaselineFields(raw, "snapshot", false)
	if err != nil {
		return nil, err
	}
	for _, field := range baselineRequiredFields {
		v, ok := out[field]
		if !ok || v == nil {
			return nil, ErrInvalidField("snapshot."+field, field+" is required")
		}
	}
	return out, nil
}

func mergeSnapshot(base, delta map[string]any) map[string]any {
	out := cloneValues(base)
	for k, v := range delta {
		if k == "acceptance_refs" || v == nil {
			continue
		}
		out[k] = v
	}
	return out
}

// mergeDeltaSnapshot validates the source snapshot and delta, merges them and
// returns the frozen replacement snapshot plus optional replacement acceptance
// references when the delta carries acceptance_refs.
func mergeDeltaSnapshot(base map[string]any, delta map[string]any) (map[string]any, []AcceptanceRef, bool, *Error) {
	canonDelta, derr := validateBaselineDelta(delta)
	if derr != nil {
		return nil, nil, false, derr
	}
	merged := mergeSnapshot(base, canonDelta)
	final, ferr := validateFinalBaselineSnapshot(merged)
	if ferr != nil {
		return nil, nil, false, ferr
	}
	var refs []AcceptanceRef
	hasRefs := false
	if rawRefs, ok := canonDelta["acceptance_refs"]; ok {
		parsed, rerr := acceptanceRefsValue(rawRefs)
		if rerr != nil {
			return nil, nil, false, rerr
		}
		refs = parsed
		hasRefs = true
	}
	return final, refs, hasRefs, nil
}

func acceptanceRefsValue(v any) ([]AcceptanceRef, *Error) {
	return acceptanceRefsValueAt(v, "snapshot.acceptance_refs")
}

func acceptanceRefsValueAt(v any, path string) ([]AcceptanceRef, *Error) {
	if v == nil {
		return []AcceptanceRef{}, nil
	}
	var raw []any
	if err := jsonRoundTrip(v, &raw); err != nil {
		return nil, ErrInvalidField(path, "acceptance_refs must be an array of {kind, criteria, assignee}")
	}
	refs := make([]AcceptanceRef, 0, len(raw))
	for i, item := range raw {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, ErrInvalidField(itemPath, "item must be an object with kind, criteria, and assignee")
		}
		for k := range obj {
			if k != "kind" && k != "criteria" && k != "assignee" {
				return nil, ErrInvalidField(itemPath+"."+k, "unknown acceptance reference field")
			}
		}
		for _, required := range []string{"kind", "criteria", "assignee"} {
			if val, exists := obj[required]; !exists || val == nil {
				return nil, ErrInvalidField(itemPath+"."+required, required+" is required")
			}
		}
		kind, kerr := baselineStringValue(itemPath+".kind", obj["kind"])
		if kerr != nil {
			return nil, kerr
		}
		if kind != "stage_acceptance" && kind != "final_acceptance" && kind != "user_final" {
			return nil, ErrInvalidField(itemPath+".kind", "invalid acceptance kind")
		}
		criteria, cerr := baselineStringValue(itemPath+".criteria", obj["criteria"])
		if cerr != nil {
			return nil, cerr
		}
		assignee, aerr := baselineStringValue(itemPath+".assignee", obj["assignee"])
		if aerr != nil {
			return nil, aerr
		}
		if !ValidUUID(assignee) {
			return nil, ErrInvalidField(itemPath+".assignee", "assignee must be a UUID")
		}
		refs = append(refs, AcceptanceRef{Kind: kind, Criteria: criteria, Assignee: assignee})
	}
	return refs, nil
}

// ---- memory baseline store ----

const baselineReviewStage = "baseline_review"

// BaselineConfirmerResolver resolves the eligible human confirmer candidates
// for one enabled baseline_review gate role. PeopleService implements it on
// top of the shared T-04a resolution pipeline and checks every candidate
// against baseline.confirm.
type BaselineConfirmerResolver interface {
	ResolveBaselineConfirmers(ctx context.Context, actor Identity, scope Scope, req RequirementRecord, role string, audit bool) (ResolveView, *Error)
}

type MemoryBaselineStore struct {
	mu        sync.Mutex
	records   map[string]BaselineRecord
	reqStore  *MemoryRequirementStore
	events    *MemoryEventStore
	reviews   ReviewStore
	templates TemplateStore
	resolver  BaselineConfirmerResolver
	changes   *MemoryChangeStore
}

func NewMemoryBaselineStore(reqStore *MemoryRequirementStore, events *MemoryEventStore) *MemoryBaselineStore {
	if events == nil {
		events = NewMemoryEventStore()
	}
	return &MemoryBaselineStore{records: map[string]BaselineRecord{}, reqStore: reqStore, events: events}
}

// SetGovernance wires review and template stores used to enforce the initial
// baseline confirmation gates in the memory-backed store.
func (s *MemoryBaselineStore) SetGovernance(reviews ReviewStore, templates TemplateStore) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reviews = reviews
	s.templates = templates
}

// SetConfirmerResolver wires the trusted T-04a role resolution adapter used by
// enabled baseline_review confirmation gates.
func (s *MemoryBaselineStore) SetConfirmerResolver(resolver BaselineConfirmerResolver) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resolver = resolver
}

// SetChangeStore wires the change store whose pending request is atomically
// confirmed when SupersedeForChange succeeds.
func (s *MemoryBaselineStore) SetChangeStore(changes *MemoryChangeStore) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changes = changes
}

func (s *MemoryBaselineStore) Events() *MemoryEventStore { return s.events }

func (s *MemoryBaselineStore) Create(_ context.Context, rec BaselineRecord, actor string, now time.Time) (BaselineRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snapshot, err := validateBaselineSnapshot(rec.Snapshot)
	if err != nil {
		return BaselineRecord{}, err
	}
	rec.Snapshot = snapshot
	if strings.TrimSpace(rec.Title) == "" {
		if title, ok := snapshot["title"].(string); ok {
			rec.Title = title
		}
	}
	if strings.TrimSpace(rec.Target) == "" {
		if target, ok := snapshot["target"].(string); ok {
			rec.Target = target
		}
	}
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
		if !MatchQueryText(filter.Q, r.ID, strconv.FormatInt(r.No, 10), r.Target) {
			continue
		}
		if !matchesFilterIDs(filter.IDs, r.ID) {
			continue
		}
		out = append(out, r.clone())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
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

func baselineScopeMatches(a, b Scope) bool {
	return a.TenantID == b.TenantID && a.Kind == b.Kind && a.WorkspaceID == b.WorkspaceID && a.ProjectID == b.ProjectID
}

func loadPinnedTemplateForBaseline(ctx context.Context, templates TemplateStore, req RequirementRecord) (TemplateConfig, *Error) {
	if templates == nil {
		return TemplateConfig{}, ErrInternal()
	}
	tpl, err := templates.GetByID(ctx, req.TemplateID)
	if err != nil {
		if err.Code == CodeNotFound {
			return TemplateConfig{}, ErrInternal()
		}
		return TemplateConfig{}, err
	}
	cfg := tpl.TemplateConfig()
	cfg.Normalize()
	return cfg, nil
}

func validateBaselineTemplateState(req RequirementRecord, cfg TemplateConfig) *Error {
	st := findStateDef(cfg, req.State)
	if st == nil {
		return ErrInvalidEdge(fmt.Sprintf("requirement state %q is not defined by its pinned template", req.State))
	}
	if st.Terminal || isClosedRequirementState(req.State) {
		return ErrInvalidEdge("requirement is closed; reopen it before confirming a baseline")
	}
	for _, edge := range cfg.Edges {
		if edge.From != req.State {
			continue
		}
		target := findStateDef(cfg, edge.To)
		if target != nil && target.BaselineConfirmed {
			return nil
		}
	}
	return ErrInvalidEdge(fmt.Sprintf("pinned template has no transition from state %q to a baseline-confirmed state", req.State))
}

func enabledBaselineReviewGate(cfg TemplateConfig) *GateDef {
	for i := range cfg.Gates {
		g := cfg.Gates[i]
		if strings.EqualFold(strings.TrimSpace(g.Stage), baselineReviewStage) && (g.Enabled == nil || *g.Enabled) {
			copyGate := g
			return &copyGate
		}
	}
	return nil
}

func baselineActorIdentity(scope Scope, actorID string) Identity {
	return Identity{
		TenantID:        scope.TenantID,
		UserID:          actorID,
		EffectiveUserID: actorID,
		ActorType:       "user",
	}
}

func confirmActorIsHuman(actorType string) bool {
	return !strings.EqualFold(strings.TrimSpace(actorType), "agent")
}

type baselineConfirmGovernance struct {
	reviews   ReviewStore
	templates TemplateStore
	resolver  BaselineConfirmerResolver
}

type baselineConfirmPlan struct {
	FinalSnapshot map[string]any
	Gate          *GateDef
	Candidates    []string
}

func validateBaselineReviewRecords(records []ReviewRecord) *Error {
	if len(records) == 0 {
		return ErrEvidenceRequired("baseline confirmation requires a passed review")
	}
	latest := records[len(records)-1]
	if latest.Result != ReviewResultPassed {
		return ErrEvidenceRequired("latest review is not passed; baseline confirmation requires a passed review")
	}
	if strings.TrimSpace(latest.Opinion) == "" || strings.TrimSpace(latest.ReviewerID) == "" {
		return ErrEvidenceRequired("latest passed review is incomplete; opinion and reviewer are required")
	}
	return nil
}

func isPassedHumanReview(record ReviewRecord) bool {
	if record.Result != ReviewResultPassed || strings.TrimSpace(record.Opinion) == "" || strings.TrimSpace(record.ReviewerID) == "" {
		return false
	}
	reviewerType := strings.ToLower(strings.TrimSpace(record.ReviewerType))
	return reviewerType == "" || reviewerType == "user"
}

func validateBaselineCountersignEvidence(records []ReviewRecord, candidates []string, mode string) *Error {
	candidateSet := make(map[string]bool, len(candidates))
	for _, candidate := range candidates {
		candidateSet[strings.ToLower(strings.TrimSpace(candidate))] = true
	}
	paired := make(map[string]bool, len(candidates))
	for _, record := range records {
		if !isPassedHumanReview(record) {
			continue
		}
		reviewer := strings.ToLower(strings.TrimSpace(record.ReviewerID))
		if candidateSet[reviewer] {
			paired[reviewer] = true
		}
	}
	switch mode {
	case GateModeAll:
		for _, candidate := range candidates {
			if !paired[strings.ToLower(strings.TrimSpace(candidate))] {
				return ErrEvidenceRequired("baseline confirmation requires a passed review from every configured confirmer")
			}
		}
	case GateModeAny:
		if len(paired) == 0 {
			return ErrEvidenceRequired("baseline confirmation requires a passed review from at least one configured confirmer")
		}
	case GateModeSequential:
		next := 0
		for _, record := range records {
			if !isPassedHumanReview(record) {
				continue
			}
			reviewer := strings.ToLower(strings.TrimSpace(record.ReviewerID))
			if reviewer == strings.ToLower(strings.TrimSpace(candidates[next])) {
				next++
				if next == len(candidates) {
					break
				}
			}
		}
		if next != len(candidates) {
			return ErrEvidenceRequired("baseline confirmation requires passed reviews from every configured confirmer in order")
		}
	default:
		return ErrInternal()
	}
	return nil
}

// evaluateBaselineConfirm is the single side-effect-free gate evaluation used
// by both confirmation writes and allowed_actions responses. It checks
// requirement state/lock/scope, the final snapshot, the current baseline
// pointer, the pinned template state and edge, the latest review, T-04a
// confirmer resolution and countersign evidence. Callers must still recheck
// concurrency state under their write lock/transaction before mutating rows.
func evaluateBaselineConfirm(ctx context.Context, gov baselineConfirmGovernance, req RequirementRecord, b BaselineRecord, actorID string, actorHuman bool, auditResolution bool) (baselineConfirmPlan, *Error) {
	if !actorHuman {
		return baselineConfirmPlan{}, ErrHumanRequired("baseline confirmation requires a human principal")
	}
	if req.Archived() {
		return baselineConfirmPlan{}, requirementArchivedError()
	}
	if req.HandoverLockID != "" {
		return baselineConfirmPlan{}, requirementLockedError()
	}
	if !baselineScopeMatches(b.Scope, req.Scope) {
		return baselineConfirmPlan{}, ErrScopeMismatch("baseline scope does not match the requirement scope")
	}
	finalSnap, serr := validateFinalBaselineSnapshot(b.Snapshot)
	if serr != nil {
		return baselineConfirmPlan{}, serr
	}
	if req.CurrentBaseline != "" {
		return baselineConfirmPlan{}, ErrInvalidEdge("requirement already has an active baseline; create a change request instead")
	}
	cfg, err := loadPinnedTemplateForBaseline(ctx, gov.templates, req)
	if err != nil {
		return baselineConfirmPlan{}, err
	}
	if err := validateBaselineTemplateState(req, cfg); err != nil {
		return baselineConfirmPlan{}, err
	}
	if gov.reviews == nil {
		return baselineConfirmPlan{}, ErrInternal()
	}
	reviews, err := gov.reviews.ListByRequirement(ctx, req.Scope.TenantID, req.ID)
	if err != nil {
		return baselineConfirmPlan{}, err
	}
	if err := validateBaselineReviewRecords(reviews); err != nil {
		return baselineConfirmPlan{}, err
	}

	actor := strings.ToLower(strings.TrimSpace(actorID))
	gate := enabledBaselineReviewGate(cfg)
	if gate == nil {
		owner := strings.ToLower(strings.TrimSpace(req.Owner))
		if owner == "" {
			return baselineConfirmPlan{}, ErrRoleUnmapped("requirement owner is not set and no baseline_review gate is configured")
		}
		if actor != owner {
			return baselineConfirmPlan{}, ErrRoleForbidden("only the requirement owner may confirm a baseline when no baseline_review gate is configured")
		}
		return baselineConfirmPlan{FinalSnapshot: finalSnap}, nil
	}

	roles := make([]string, 0, len(gate.Roles))
	for _, raw := range gate.Roles {
		role := strings.ToLower(strings.TrimSpace(raw))
		if role != "" {
			roles = append(roles, role)
		}
	}
	if len(roles) == 0 {
		return baselineConfirmPlan{}, ErrRoleUnmapped("baseline_review gate has no roles configured")
	}
	if gov.resolver == nil {
		return baselineConfirmPlan{}, ErrInternal()
	}
	mode := strings.ToLower(strings.TrimSpace(gate.CountersignMode))
	if mode == "" {
		mode = GateModeAll
	}
	if mode != GateModeAll && mode != GateModeAny && mode != GateModeSequential {
		return baselineConfirmPlan{}, ErrInternal()
	}

	candidates := make([]string, 0)
	seen := map[string]bool{}
	for _, role := range roles {
		view, rerr := gov.resolver.ResolveBaselineConfirmers(ctx, baselineActorIdentity(req.Scope, actorID), req.Scope, req, role, auditResolution)
		if rerr != nil {
			return baselineConfirmPlan{}, rerr
		}
		if len(view.Users) == 0 {
			return baselineConfirmPlan{}, ErrRoleUnmapped("角色未分配：baseline_review role has no eligible confirmer")
		}
		for _, user := range view.Users {
			key := strings.ToLower(strings.TrimSpace(user))
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			candidates = append(candidates, strings.TrimSpace(user))
		}
	}
	if len(candidates) == 0 {
		return baselineConfirmPlan{}, ErrRoleUnmapped("角色未分配：baseline_review role has no eligible confirmer")
	}
	if !seen[actor] {
		return baselineConfirmPlan{}, ErrRoleForbidden("actor is not an eligible baseline confirmer under the pinned template")
	}
	if err := validateBaselineCountersignEvidence(reviews, candidates, mode); err != nil {
		return baselineConfirmPlan{}, err
	}
	return baselineConfirmPlan{FinalSnapshot: finalSnap, Gate: gate, Candidates: candidates}, nil
}

func (s *MemoryBaselineStore) Confirm(ctx context.Context, in BaseConfirmInput) (BaseConfirmResult, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reqStore == nil || s.events == nil || s.reviews == nil || s.templates == nil {
		return BaseConfirmResult{}, ErrInternal()
	}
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
	req, err := s.reqStore.GetByID(ctx, b.RequirementID)
	if err != nil {
		return BaseConfirmResult{}, err
	}
	evalBaseline := b.clone()
	if len(in.SnapshotOverride) > 0 {
		evalBaseline.Snapshot = in.SnapshotOverride
	}
	plan, gerr := evaluateBaselineConfirm(ctx, baselineConfirmGovernance{
		reviews: s.reviews, templates: s.templates, resolver: s.resolver,
	}, req, evalBaseline, in.ActorID, confirmActorIsHuman(in.ActorType), true)
	if gerr != nil {
		return BaseConfirmResult{}, gerr
	}
	finalSnap := plan.FinalSnapshot
	s.reqStore.mu.Lock()
	defer s.reqStore.mu.Unlock()
	req, ok = s.reqStore.records[b.RequirementID]
	if !ok {
		return BaseConfirmResult{}, ErrNotFound()
	}
	if req.Archived() {
		return BaseConfirmResult{}, requirementArchivedError()
	}
	if req.HandoverLockID != "" {
		return BaseConfirmResult{}, requirementLockedError()
	}
	if !baselineScopeMatches(b.Scope, req.Scope) {
		return BaseConfirmResult{}, ErrScopeMismatch("baseline scope does not match the requirement scope")
	}
	if req.CurrentBaseline != "" {
		return BaseConfirmResult{}, ErrInvalidEdge("requirement already has an active baseline; create a change request instead")
	}
	var maxNo int64
	for _, r := range s.records {
		if r.RequirementID == b.RequirementID && r.No > maxNo {
			maxNo = r.No
		}
	}
	now := in.Now.UTC()
	updated := b.clone()
	updated.No = maxNo + 1
	updated.State = "confirmed"
	updated.Proof = in.Proof
	updated.Snapshot = finalSnap
	updated.Title = finalSnap["title"].(string)
	updated.Target = finalSnap["target"].(string)
	updated.ConfirmedBy = in.ActorID
	t := now
	updated.ConfirmedAt = &t
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	updated.Rev++
	reqRev := req.Rev + 1
	ev := buildBaselineConfirmedEvent(updated.Scope, updated.RequirementID, updated, reqRev, "", "", in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, "")
	stored, eerr := s.events.appendEvent(ev)
	if eerr != nil {
		return BaseConfirmResult{}, eerr
	}
	s.records[updated.ID] = updated.clone()
	req.CurrentBaseline = updated.ID
	req.Rev = reqRev
	req.UpdatedBy = in.ActorID
	req.UpdatedAt = now
	s.reqStore.records[req.ID] = cloneRequirementRecord(req)
	return BaseConfirmResult{Baseline: updated.clone(), EventID: stored.ID, Seq: stored.Seq}, nil
}

func (s *MemoryBaselineStore) SupersedeForChange(ctx context.Context, in ChangeApproveInput) (ChangeApproveResult, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reqStore == nil || s.events == nil || s.changes == nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	src0, ok := s.records[in.SourceBaselineID]
	if !ok {
		return ChangeApproveResult{}, ErrNotFound()
	}
	if src0.RequirementID != in.RequirementID {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	s.changes.mu.Lock()
	defer s.changes.mu.Unlock()
	change, ok := s.changes.records[in.ChangeID]
	if !ok {
		return ChangeApproveResult{}, ErrNotFound()
	}
	if !baselineScopeMatches(change.Scope, src0.Scope) || change.RequirementID != src0.RequirementID || change.FromID != src0.ID ||
		in.RequirementID != change.RequirementID || in.SourceBaselineID != change.FromID {
		return ChangeApproveResult{}, ErrScopeMismatch("change request does not belong to the source baseline")
	}
	if change.Archived() {
		return ChangeApproveResult{}, ErrInvalidEdge("archived change requests cannot be decided")
	}
	if change.State != "pending_confirm" {
		return ChangeApproveResult{}, ErrRevConflict("change request is stale; refresh and retry")
	}
	if change.Rev != in.ChangeRev || (in.ExpectedRev != 0 && in.ExpectedRev != change.Rev) {
		return ChangeApproveResult{}, ErrRevConflict("")
	}
	s.reqStore.mu.Lock()
	defer s.reqStore.mu.Unlock()
	req, ok := s.reqStore.records[in.RequirementID]
	if !ok {
		return ChangeApproveResult{}, ErrNotFound()
	}
	if req.Archived() {
		return ChangeApproveResult{}, requirementArchivedError()
	}
	if req.HandoverLockID != "" {
		return ChangeApproveResult{}, requirementLockedError()
	}
	if !baselineScopeMatches(src0.Scope, req.Scope) {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline scope does not match the requirement scope")
	}
	if src0.State != "confirmed" || req.CurrentBaseline != src0.ID {
		return ChangeApproveResult{}, ErrRevConflict("source baseline is no longer current; create a new change request from the current baseline")
	}
	snapshot, refs, hasRefs, merr := mergeDeltaSnapshot(src0.Snapshot, change.Delta)
	if merr != nil {
		return ChangeApproveResult{}, merr
	}
	acceptanceRefs := append([]AcceptanceRef{}, src0.AcceptanceRefs...)
	if hasRefs {
		acceptanceRefs = refs
	}
	var maxNo int64
	for _, r := range s.records {
		if r.RequirementID == in.RequirementID && r.No > maxNo {
			maxNo = r.No
		}
	}
	now := in.Now.UTC()
	id := uuid.NewString()
	updated := BaselineRecord{ID: id, Scope: src0.Scope, RequirementID: in.RequirementID, No: maxNo + 1, State: "confirmed",
		Title: snapshot["title"].(string), Snapshot: snapshot, Target: snapshot["target"].(string), Proof: in.Proof, AcceptanceRefs: acceptanceRefs,
		SourceChangeID: change.ID, SourceBaselineID: src0.ID, ConfirmedBy: in.ActorID, ConfirmedAt: &now,
		Rev: 1, CreatedBy: in.ActorID, UpdatedBy: in.ActorID, CreatedAt: now, UpdatedAt: now}
	reqRev := req.Rev + 1
	ev := buildBaselineConfirmedEvent(updated.Scope, in.RequirementID, updated, reqRev, change.ID, change.Kind, in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, "")
	stored, eerr := s.events.appendEvent(ev)
	if eerr != nil {
		return ChangeApproveResult{}, eerr
	}
	old := src0.clone()
	old.State = "superseded"
	old.Rev++
	old.UpdatedBy = in.ActorID
	old.UpdatedAt = now
	s.records[old.ID] = old
	s.records[id] = updated.clone()
	decided := change.clone()
	decided.State = "confirmed"
	decided.ToID = id
	decided.DecidedBy = in.ActorID
	t := now
	decided.DecidedAt = &t
	decided.DecisionProof = in.Proof
	decided.Rev++
	decided.UpdatedBy = in.ActorID
	decided.UpdatedAt = now
	s.changes.records[decided.ID] = decided.clone()
	req.CurrentBaseline = id
	req.Rev = reqRev
	req.UpdatedBy = in.ActorID
	req.UpdatedAt = now
	s.reqStore.records[req.ID] = cloneRequirementRecord(req)
	return ChangeApproveResult{Baseline: updated.clone(), ChangeID: decided.ID, EventID: stored.ID, Seq: stored.Seq}, nil
}

// ---- PostgreSQL baseline store ----

type PGBaselineStore struct {
	db       PGExecutor
	tx       PGTxBeginner
	resolver BaselineConfirmerResolver
}

func NewPGBaselineStore(db PGExecutor) *PGBaselineStore { return NewPGBaselineStoreWithTx(db, nil) }
func NewPGBaselineStoreWithTx(db PGExecutor, tx PGTxBeginner) *PGBaselineStore {
	db = bindTxDB(db)
	if tx == nil {
		if b, ok := db.(PGTxBeginner); ok {
			tx = b
		}
	}
	return &PGBaselineStore{db: db, tx: bindTxStarter(tx)}
}

// SetConfirmerResolver wires the trusted T-04a role resolution adapter used by
// enabled baseline_review confirmation gates.
func (s *PGBaselineStore) SetConfirmerResolver(resolver BaselineConfirmerResolver) {
	if s == nil {
		return
	}
	s.resolver = resolver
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
	validatedSnapshot, verr := validateBaselineSnapshot(rec.Snapshot)
	if verr != nil {
		return BaselineRecord{}, verr
	}
	rec.Snapshot = validatedSnapshot
	if strings.TrimSpace(rec.Title) == "" {
		if title, ok := validatedSnapshot["title"].(string); ok {
			rec.Title = title
		}
	}
	if strings.TrimSpace(rec.Target) == "" {
		if target, ok := validatedSnapshot["target"].(string); ok {
			rec.Target = target
		}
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
	appendQCondition(&sb, "id", []string{"no::text", "target"}, filter.Q, &args, &n)
	appendIDCondition(&sb, filter.IDs, &args, &n)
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
	row := tx.QueryRow(ctx, `SELECT `+requirementColumns+` FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, requirementID)
	rec, err := scanRequirement(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RequirementRecord{}, ErrNotFound()
		}
		return RequirementRecord{}, ErrInternal()
	}
	if rec.Archived() {
		return RequirementRecord{}, requirementArchivedError()
	}
	if rec.HandoverLockID != "" {
		return RequirementRecord{}, requirementLockedError()
	}
	return rec, nil
}

func (s *PGBaselineStore) Confirm(ctx context.Context, in BaseConfirmInput) (BaseConfirmResult, *Error) {
	if s == nil || s.db == nil || s.tx == nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	b0, err := s.GetByID(ctx, in.BaselineID)
	if err != nil {
		return BaseConfirmResult{}, err
	}
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	req, reqErr := lockRequirementForBaseline(ctx, tx, b0.Scope.TenantID, b0.RequirementID)
	if reqErr != nil {
		return BaseConfirmResult{}, reqErr
	}
	if !baselineScopeMatches(b0.Scope, req.Scope) {
		return BaseConfirmResult{}, ErrScopeMismatch("baseline scope does not match the requirement scope")
	}
	b, bErr := scanBaselineRow(tx.QueryRow(ctx, `SELECT `+baselineColumns+` FROM collab.baseline WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, req.Scope.TenantID, in.BaselineID))
	if bErr != nil {
		return BaseConfirmResult{}, bErr
	}
	if b.RequirementID != req.ID || !baselineScopeMatches(b.Scope, req.Scope) {
		return BaseConfirmResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	if b.State != "draft" {
		return BaseConfirmResult{}, ErrInvalidEdge("only draft baselines can be confirmed")
	}
	if b.Rev != in.ExpectedRev {
		return BaseConfirmResult{}, ErrRevConflict("")
	}
	evalBaseline := b.clone()
	if len(in.SnapshotOverride) > 0 {
		evalBaseline.Snapshot = in.SnapshotOverride
	}
	plan, gerr := evaluateBaselineConfirm(ctx, baselineConfirmGovernance{
		reviews: NewPGReviewStore(tx), templates: NewPGTemplateStore(tx), resolver: s.resolver,
	}, req, evalBaseline, in.ActorID, confirmActorIsHuman(in.ActorType), true)
	if gerr != nil {
		return BaseConfirmResult{}, gerr
	}
	finalSnap := plan.FinalSnapshot
	var maxNo int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(no), 0) FROM collab.baseline WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, req.Scope.TenantID, req.ID).Scan(&maxNo); err != nil {
		return BaseConfirmResult{}, ErrInternal()
	}
	now := in.Now.UTC()
	proof, _ := json.Marshal(in.Proof)
	snapshotJSON, _ := json.Marshal(cloneValues(finalSnap))
	refs, _ := json.Marshal(b.AcceptanceRefs)
	if len(refs) == 0 || string(refs) == "null" {
		refs = []byte("[]")
	}
	no := maxNo + 1
	row := tx.QueryRow(ctx, `UPDATE collab.baseline SET no = $1, state = 'confirmed', title = $2::text, target = $3::text, proof = $4::jsonb, snapshot = $5::jsonb,
		confirmed_by = $6::uuid, confirmed_at = $7::timestamptz, rev = rev + 1, updated_by = $6::uuid, updated_at = $7::timestamptz
		WHERE tenant_id = $8::uuid AND id = $9::uuid RETURNING `+baselineColumns,
		no, finalSnap["title"].(string), finalSnap["target"].(string), proof, snapshotJSON, nullableScopeUUID(in.ActorID), now, req.Scope.TenantID, b.ID)
	confirmed, scanErr := scanBaselineRow(row)
	if scanErr != nil {
		return BaseConfirmResult{}, scanErr
	}
	var reqRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.requirement SET current_baseline = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $4::uuid AND id = $5::uuid AND archived_at IS NULL AND handover_lock_id IS NULL AND current_baseline IS NULL RETURNING rev`,
		confirmed.ID, nullableScopeUUID(in.ActorID), now, req.Scope.TenantID, req.ID).Scan(&reqRev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return BaseConfirmResult{}, ErrRevConflict("requirement state changed; retry")
		}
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
	src0, err := s.GetByID(ctx, in.SourceBaselineID)
	if err != nil {
		return ChangeApproveResult{}, err
	}
	if src0.RequirementID != in.RequirementID {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	tenantID := src0.Scope.TenantID
	tx, txErr := s.tx.Begin(ctx)
	if txErr != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Fixed lock order: requirement -> source baseline -> change request.
	req, reqErr := lockRequirementForBaseline(ctx, tx, tenantID, src0.RequirementID)
	if reqErr != nil {
		return ChangeApproveResult{}, reqErr
	}
	if !baselineScopeMatches(src0.Scope, req.Scope) {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline scope does not match the requirement scope")
	}
	src, srcErr := scanBaselineRow(tx.QueryRow(ctx, `SELECT `+baselineColumns+` FROM collab.baseline WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, req.Scope.TenantID, in.SourceBaselineID))
	if srcErr != nil {
		return ChangeApproveResult{}, srcErr
	}
	if src.RequirementID != req.ID || !baselineScopeMatches(src.Scope, req.Scope) {
		return ChangeApproveResult{}, ErrScopeMismatch("baseline does not belong to requirement")
	}
	if src.State != "confirmed" || req.CurrentBaseline != src.ID {
		return ChangeApproveResult{}, ErrRevConflict("source baseline is no longer current; create a new change request from the current baseline")
	}
	change, changeErr := scanChangeRow(tx.QueryRow(ctx, `SELECT `+changeColumns+` FROM collab.change_req WHERE tenant_id = $1::uuid AND id = $2::uuid FOR UPDATE`, tenantID, in.ChangeID))
	if changeErr != nil {
		return ChangeApproveResult{}, changeErr
	}
	if !baselineScopeMatches(change.Scope, req.Scope) || change.RequirementID != req.ID || change.FromID != src.ID ||
		in.RequirementID != change.RequirementID || in.SourceBaselineID != change.FromID {
		return ChangeApproveResult{}, ErrScopeMismatch("change request does not belong to the source baseline")
	}
	if change.Archived() {
		return ChangeApproveResult{}, ErrInvalidEdge("archived change requests cannot be decided")
	}
	if change.State != "pending_confirm" {
		return ChangeApproveResult{}, ErrRevConflict("change request is stale; refresh and retry")
	}
	if change.Rev != in.ChangeRev || (in.ExpectedRev != 0 && in.ExpectedRev != change.Rev) {
		return ChangeApproveResult{}, ErrRevConflict("")
	}
	snapshot, deltaRefs, hasDeltaRefs, merr := mergeDeltaSnapshot(src.Snapshot, change.Delta)
	if merr != nil {
		return ChangeApproveResult{}, merr
	}
	acceptanceRefs := append([]AcceptanceRef{}, src.AcceptanceRefs...)
	if hasDeltaRefs {
		acceptanceRefs = deltaRefs
	}
	var maxNo int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(no), 0) FROM collab.baseline WHERE tenant_id = $1::uuid AND requirement_id = $2::uuid`, req.Scope.TenantID, req.ID).Scan(&maxNo); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	now := in.Now.UTC()
	if _, err := tx.Exec(ctx, `UPDATE collab.baseline SET state = 'superseded', rev = rev + 1, updated_by = $1::uuid, updated_at = $2::timestamptz
		WHERE tenant_id = $3::uuid AND id = $4::uuid AND state = 'confirmed'`, nullableScopeUUID(in.ActorID), now, req.Scope.TenantID, src.ID); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	snapshotJSON, _ := json.Marshal(snapshot)
	proof, _ := json.Marshal(in.Proof)
	refs, _ := json.Marshal(acceptanceRefs)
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
		req.Scope.TenantID, string(req.Scope.Kind), nullableScopeUUID(req.Scope.WorkspaceID), nullableScopeUUID(req.Scope.ProjectID), req.Scope.ScopeKey(),
		nullableScopeUUID(in.ActorID), now, req.ID, maxNo+1, snapshot["title"].(string), snapshotJSON, snapshot["target"].(string), proof, refs,
		change.ID, src.ID)
	created, scanErr := scanBaselineRow(row)
	if scanErr != nil {
		return ChangeApproveResult{}, scanErr
	}
	var reqRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.requirement SET current_baseline = $1::uuid, rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $4::uuid AND id = $5::uuid AND current_baseline = $6::uuid AND archived_at IS NULL AND handover_lock_id IS NULL RETURNING rev`,
		created.ID, nullableScopeUUID(in.ActorID), now, req.Scope.TenantID, req.ID, src.ID).Scan(&reqRev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ChangeApproveResult{}, ErrRevConflict("source baseline is no longer current; create a new change request from the current baseline")
		}
		return ChangeApproveResult{}, ErrInternal()
	}
	proofJSON, _ := json.Marshal(in.Proof)
	var changeRev int64
	if err := tx.QueryRow(ctx, `UPDATE collab.change_req SET state = 'confirmed', to_id = $1::uuid,
		decided_by = $2::uuid, decided_at = $3::timestamptz, decision_proof = $4::jsonb,
		rev = rev + 1, updated_by = $2::uuid, updated_at = $3::timestamptz
		WHERE tenant_id = $5::uuid AND id = $6::uuid AND rev = $7 AND archived_at IS NULL AND state = 'pending_confirm'
		AND from_id = $8::uuid AND requirement_id = $9::uuid
		RETURNING rev`, created.ID, nullableScopeUUID(in.ActorID), now, proofJSON, req.Scope.TenantID, change.ID, change.Rev, src.ID, req.ID).Scan(&changeRev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ChangeApproveResult{}, ErrRevConflict("change request is stale; refresh and retry")
		}
		return ChangeApproveResult{}, ErrInternal()
	}
	created.AcceptanceRefs = acceptanceRefs
	ev := buildBaselineConfirmedEvent(created.Scope, req.ID, created, reqRev, change.ID, change.Kind, in.ActorType, in.ActorID, in.TaskID, in.TraceID, now, "")
	stored, evErr := insertEventPG(ctx, tx, ev, now)
	if evErr != nil {
		return ChangeApproveResult{}, evErr
	}
	if err := tx.Commit(ctx); err != nil {
		return ChangeApproveResult{}, ErrInternal()
	}
	return ChangeApproveResult{Baseline: created, ChangeID: change.ID, EventID: stored.ID, Seq: stored.Seq}, nil
}
