package collabv1

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

const (
	planningIterationNameMaxRunes = 200
	planningGoalMaxRunes          = 2000
	planningReleaseNumberMaxRunes = 64
	planningReleaseNameMaxRunes   = 200
	planningBranchMaxRunes        = 255
	planningTransitionReasonMax   = 1000
)

// Iteration is a planning master record: a time-boxed iteration owned by the
// demand side. RequirementIDs preserves the explicit association order.
type Iteration struct {
	shared.RecordMeta
	Name           string
	Goal           string
	StartAt        time.Time
	EndAt          time.Time
	State          string
	RequirementIDs []uuid.UUID
	SourceVersion  int64
	SyncStatus     string
	SyncEventID    *uuid.UUID
	SyncedAt       *time.Time
	ArchivedAt     *time.Time
}

// ReleaseContent is one typed reference in a release plan.
type ReleaseContent struct {
	Kind string
	ID   uuid.UUID
}

// Release is a planning master record: a major, patch or temporary release
// with an optional parent release and pinned content references.
type Release struct {
	shared.RecordMeta
	Number          string
	Name            string
	Kind            string
	ParentID        *uuid.UUID
	Main            string
	Target          string
	MustMerge       bool
	Content         []ReleaseContent
	State           string
	PublishedAt     *time.Time
	ClosedAt        *time.Time
	MergeBackStatus string
	SourceVersion   int64
	SyncStatus      string
	SyncEventID     *uuid.UUID
	SyncedAt        *time.Time
	ArchivedAt      *time.Time
}

// ---- request DTOs ----

// IterationCreateRequest creates an iteration master in the target scope.
// Raw fields reject explicit null while keeping omitted optional fields
// distinguishable.
type IterationCreateRequest struct {
	Scope          *Scope          `json:"scope"`
	Name           json.RawMessage `json:"name"`
	Goal           json.RawMessage `json:"goal"`
	RequirementIDs json.RawMessage `json:"requirement_ids"`
	StartAt        json.RawMessage `json:"start_at"`
	EndAt          json.RawMessage `json:"end_at"`
}

func (b *IterationCreateRequest) RequestScope() *Scope { return b.Scope }

// IterationPatchRequest edits an iteration. At least one editable field must
// be present; an explicit null is rejected for every field.
type IterationPatchRequest struct {
	Scope          json.RawMessage `json:"scope"`
	Name           json.RawMessage `json:"name"`
	Goal           json.RawMessage `json:"goal"`
	RequirementIDs json.RawMessage `json:"requirement_ids"`
	StartAt        json.RawMessage `json:"start_at"`
	EndAt          json.RawMessage `json:"end_at"`
}

// IterationTransitionRequest moves an iteration along its state machine.
type IterationTransitionRequest struct {
	To     string          `json:"to"`
	Reason json.RawMessage `json:"reason"`
}

func (b *IterationTransitionRequest) TransitionTarget() string { return strings.TrimSpace(b.To) }

// ReleaseCreateRequest creates a release master in the target scope.
type ReleaseCreateRequest struct {
	Scope     *Scope          `json:"scope"`
	Number    json.RawMessage `json:"number"`
	Name      json.RawMessage `json:"name"`
	Kind      json.RawMessage `json:"kind"`
	Parent    json.RawMessage `json:"parent"`
	Main      json.RawMessage `json:"main"`
	Target    json.RawMessage `json:"target"`
	MustMerge json.RawMessage `json:"must_merge"`
	Content   json.RawMessage `json:"content"`
}

func (b *ReleaseCreateRequest) RequestScope() *Scope { return b.Scope }

// ReleasePatchRequest edits a release. Kind is immutable and therefore absent
// from the request struct (sending it is rejected as an unknown field).
type ReleasePatchRequest struct {
	Scope     json.RawMessage `json:"scope"`
	Number    json.RawMessage `json:"number"`
	Name      json.RawMessage `json:"name"`
	Parent    json.RawMessage `json:"parent"`
	Main      json.RawMessage `json:"main"`
	Target    json.RawMessage `json:"target"`
	MustMerge json.RawMessage `json:"must_merge"`
	Content   json.RawMessage `json:"content"`
}

// ReleaseTransitionRequest moves a release along its state machine.
type ReleaseTransitionRequest struct {
	To     string          `json:"to"`
	Reason json.RawMessage `json:"reason"`
}

func (b *ReleaseTransitionRequest) TransitionTarget() string { return strings.TrimSpace(b.To) }

// PolicyCreateRequest creates an explicit allow/deny authorization policy.
type PolicyCreateRequest struct {
	Scope       *Scope          `json:"scope"`
	Action      json.RawMessage `json:"action"`
	SubjectKind json.RawMessage `json:"subject_kind"`
	SubjectID   json.RawMessage `json:"subject_id"`
	Effect      json.RawMessage `json:"effect"`
}

func (b *PolicyCreateRequest) RequestScope() *Scope { return b.Scope }

// PolicyPatchRequest edits an authorization policy. The body scope is the
// target scope of the policy, validated by the handler.
type PolicyPatchRequest struct {
	Scope       json.RawMessage `json:"scope"`
	Action      json.RawMessage `json:"action"`
	SubjectKind json.RawMessage `json:"subject_kind"`
	SubjectID   json.RawMessage `json:"subject_id"`
	Effect      json.RawMessage `json:"effect"`
}

// ---- response views ----

// IterationView is the API view of an iteration master including sync state.
type IterationView struct {
	ID             string   `json:"id"`
	Scope          Scope    `json:"scope"`
	Rev            int64    `json:"rev"`
	Name           string   `json:"name"`
	Goal           string   `json:"goal"`
	RequirementIDs []string `json:"requirement_ids"`
	StartAt        string   `json:"start_at"`
	EndAt          string   `json:"end_at"`
	State          string   `json:"state"`
	SourceVersion  int64    `json:"source_version"`
	SyncStatus     string   `json:"sync_status"`
	SyncEventID    *string  `json:"sync_event_id"`
	SyncedAt       *string  `json:"synced_at"`
	Source         string   `json:"source"`
	CreatedBy      string   `json:"created_by"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

// ReleaseContentView is one content reference in a release response.
type ReleaseContentView struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ReleaseView is the API view of a release master including sync state.
type ReleaseView struct {
	ID            string               `json:"id"`
	Scope         Scope                `json:"scope"`
	Rev           int64                `json:"rev"`
	Number        string               `json:"number"`
	Name          string               `json:"name"`
	Kind          string               `json:"kind"`
	Parent        *string              `json:"parent"`
	Main          string               `json:"main"`
	Target        string               `json:"target"`
	MustMerge     bool                 `json:"must_merge"`
	Content       []ReleaseContentView `json:"content"`
	State         string               `json:"state"`
	PublishedAt   *string              `json:"published_at"`
	ClosedAt      *string              `json:"closed_at"`
	SourceVersion int64                `json:"source_version"`
	SyncStatus    string               `json:"sync_status"`
	SyncEventID   *string              `json:"sync_event_id"`
	SyncedAt      *string              `json:"synced_at"`
	Source        string               `json:"source"`
	CreatedBy     string               `json:"created_by"`
	CreatedAt     string               `json:"created_at"`
	UpdatedAt     string               `json:"updated_at"`
}

// PolicyView is the API view of an authorization policy.
type PolicyView struct {
	ID          string `json:"id"`
	Scope       Scope  `json:"scope"`
	Rev         int64  `json:"rev"`
	Action      string `json:"action"`
	SubjectKind string `json:"subject_kind"`
	SubjectID   string `json:"subject_id"`
	Effect      string `json:"effect"`
	CreatedBy   string `json:"created_by"`
	UpdatedBy   string `json:"updated_by"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// ---- raw JSON field helpers ----

func rawPresent(raw json.RawMessage) bool {
	return len(bytes.TrimSpace(raw)) > 0
}

func rawIsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func parseRawString(raw json.RawMessage, field string) (string, *Error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) || trimmed[0] != '"' {
		return "", ErrInvalidField(field, field+" must be a string")
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", ErrInvalidField(field, field+" must be a string")
	}
	return value, nil
}

// optionalRawString returns nil when the field is absent. An explicit null is
// rejected.
func optionalRawString(raw json.RawMessage, field string) (*string, *Error) {
	if !rawPresent(raw) {
		return nil, nil
	}
	if rawIsNull(raw) {
		return nil, ErrInvalidField(field, field+" must not be null")
	}
	value, aerr := parseRawString(raw, field)
	if aerr != nil {
		return nil, aerr
	}
	return &value, nil
}

func requiredRawString(raw json.RawMessage, field string) (string, *Error) {
	if !rawPresent(raw) {
		return "", ErrInvalidField(field, field+" is required")
	}
	if rawIsNull(raw) {
		return "", ErrInvalidField(field, field+" must not be null")
	}
	return parseRawString(raw, field)
}

func optionalRawTime(raw json.RawMessage, field string) (*time.Time, *Error) {
	if !rawPresent(raw) {
		return nil, nil
	}
	if rawIsNull(raw) {
		return nil, ErrInvalidField(field, field+" must not be null")
	}
	value, aerr := parseRawString(raw, field)
	if aerr != nil {
		return nil, aerr
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, ErrInvalidField(field, field+" must be an RFC3339 date-time")
	}
	utc := parsed.UTC()
	return &utc, nil
}

func requiredRawTime(raw json.RawMessage, field string) (time.Time, *Error) {
	if !rawPresent(raw) {
		return time.Time{}, ErrInvalidField(field, field+" is required")
	}
	parsed, aerr := optionalRawTime(raw, field)
	if aerr != nil {
		return time.Time{}, aerr
	}
	if parsed == nil {
		return time.Time{}, ErrInvalidField(field, field+" is required")
	}
	return *parsed, nil
}

func optionalRawBool(raw json.RawMessage, field string) (*bool, *Error) {
	if !rawPresent(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, ErrInvalidField(field, field+" must not be null")
	}
	if !bytes.Equal(trimmed, []byte("true")) && !bytes.Equal(trimmed, []byte("false")) {
		return nil, ErrInvalidField(field, field+" must be a boolean")
	}
	value := bytes.Equal(trimmed, []byte("true"))
	return &value, nil
}

func optionalRawScope(raw json.RawMessage, field string) (*Scope, *Error) {
	if !rawPresent(raw) {
		return nil, nil
	}
	if rawIsNull(raw) {
		return nil, ErrInvalidField(field, field+" must not be null")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrInvalidField(field, field+" must be an object")
	}
	var scope Scope
	if err := json.Unmarshal(trimmed, &scope); err != nil {
		return nil, ErrInvalidField(field, field+" is invalid")
	}
	if aerr := scope.Validate(); aerr != nil {
		return nil, aerr
	}
	return &scope, nil
}

func optionalRawStringSlice(raw json.RawMessage, field string) (*[]string, *Error) {
	if !rawPresent(raw) {
		return nil, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, ErrInvalidField(field, field+" must not be null")
	}
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, ErrInvalidField(field, field+" must be an array")
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, ErrInvalidField(field, field+" must be an array")
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		value, aerr := parseRawString(item, field)
		if aerr != nil {
			return nil, aerr
		}
		out = append(out, value)
	}
	return &out, nil
}

type releaseContentRaw struct {
	Kind json.RawMessage `json:"kind"`
	ID   json.RawMessage `json:"id"`
}

func requiredRawReleaseContent(raw json.RawMessage) ([]ReleaseContent, *Error) {
	if !rawPresent(raw) {
		return nil, ErrInvalidField("content", "content is required")
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, ErrInvalidField("content", "content must not be null")
	}
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, ErrInvalidField("content", "content must be an array")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var items []releaseContentRaw
	if err := dec.Decode(&items); err != nil {
		return nil, ErrInvalidField("content", "content must be an array of {kind,id} objects")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err == nil {
		return nil, ErrInvalidField("content", "content must be a single array")
	}
	out := make([]ReleaseContent, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		kind, aerr := parseRawString(item.Kind, "content")
		if aerr != nil {
			return nil, ErrInvalidField("content", "content item kind must be a string")
		}
		idRaw, aerr := parseRawString(item.ID, "content")
		if aerr != nil {
			return nil, ErrInvalidField("content", "content item id must be a UUID")
		}
		id, aerr := parseUUIDField("content", idRaw)
		if aerr != nil {
			return nil, ErrInvalidField("content", "content item id must be a UUID")
		}
		kind = strings.ToLower(strings.TrimSpace(kind))
		if !validReleaseContentKind(kind) {
			return nil, ErrInvalidField("content", "content kind must be baseline, change, story, fix or iteration")
		}
		key := kind + ":" + id.String()
		if _, dup := seen[key]; dup {
			return nil, ErrInvalidField("content", "content must not contain duplicate (kind, id) items")
		}
		seen[key] = struct{}{}
		out = append(out, ReleaseContent{Kind: kind, ID: id})
	}
	return out, nil
}

// ---- validation and state rules ----

func validReleaseContentKind(kind string) bool {
	switch kind {
	case "baseline", "change", "story", "fix", "iteration":
		return true
	}
	return false
}

func normalizeIterationName(raw string) (string, *Error) {
	name := strings.TrimSpace(raw)
	if name == "" || utf8.RuneCountInString(name) > planningIterationNameMaxRunes {
		return "", ErrInvalidField("name", "name must be 1-200 characters")
	}
	return name, nil
}

func normalizeIterationGoal(raw string) (string, *Error) {
	if utf8.RuneCountInString(raw) > planningGoalMaxRunes {
		return "", ErrInvalidField("goal", "goal must be at most 2000 characters")
	}
	return raw, nil
}

func normalizeReleaseNumber(raw string) (string, *Error) {
	number := strings.TrimSpace(raw)
	if number == "" || utf8.RuneCountInString(number) > planningReleaseNumberMaxRunes {
		return "", ErrInvalidField("number", "number must be 1-64 characters")
	}
	return number, nil
}

func normalizeReleaseName(raw string) (string, *Error) {
	if utf8.RuneCountInString(raw) > planningReleaseNameMaxRunes {
		return "", ErrInvalidField("name", "name must be at most 200 characters")
	}
	return raw, nil
}

func normalizeBranch(raw, field string) (string, *Error) {
	branch := strings.TrimSpace(raw)
	if branch == "" || utf8.RuneCountInString(branch) > planningBranchMaxRunes {
		return "", ErrInvalidField(field, field+" must be 1-255 characters")
	}
	return branch, nil
}

func normalizeReleaseKind(raw string) (string, *Error) {
	kind := strings.ToLower(strings.TrimSpace(raw))
	switch kind {
	case ReleaseKindMajor, ReleaseKindPatch, ReleaseKindTemp:
		return kind, nil
	}
	return "", ErrInvalidField("kind", "kind must be major, patch or temp")
}

func validIterationStatus(state string) bool {
	switch state {
	case IterationStatusPlan, IterationStatusInProgress, IterationStatusCompleted, IterationStatusCancelled:
		return true
	}
	return false
}

func validReleaseStatus(state string) bool {
	switch state {
	case ReleaseStatusPlan, ReleaseStatusInDevelopment, ReleaseStatusPendingPublish,
		ReleaseStatusPublished, ReleaseStatusClosed, ReleaseStatusCancelled:
		return true
	}
	return false
}

// validIterationTransition reports whether the state machine allows from -> to.
// Leaving completed or cancelled is a reopen, restricted to plan/in_progress.
func validIterationTransition(from, to string) bool {
	switch from {
	case IterationStatusPlan:
		return to == IterationStatusInProgress || to == IterationStatusCancelled
	case IterationStatusInProgress:
		return to == IterationStatusCompleted || to == IterationStatusCancelled
	case IterationStatusCompleted, IterationStatusCancelled:
		return to == IterationStatusPlan || to == IterationStatusInProgress
	default:
		return false
	}
}

// validReleaseTransition implements plan -> in_development -> pending_publish ->
// published -> closed plus cancel from any non-terminal state. Closed and
// cancelled are terminal.
func validReleaseTransition(from, to string) bool {
	if from == ReleaseStatusClosed || from == ReleaseStatusCancelled {
		return false
	}
	if to == ReleaseStatusCancelled {
		return true
	}
	switch from {
	case ReleaseStatusPlan:
		return to == ReleaseStatusInDevelopment
	case ReleaseStatusInDevelopment:
		return to == ReleaseStatusPendingPublish
	case ReleaseStatusPendingPublish:
		return to == ReleaseStatusPublished
	case ReleaseStatusPublished:
		return to == ReleaseStatusClosed
	default:
		return false
	}
}

func iterationAllowedActions(archived bool) []string {
	if archived {
		return []string{}
	}
	return []string{"update", "transition", "archive"}
}

func releaseAllowedActions(archived bool) []string {
	if archived {
		return []string{}
	}
	return []string{"update", "transition", "archive"}
}

// ---- conversions ----

func formatTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	v := t.UTC().Format(RFC3339)
	return &v
}

func iterationView(iter Iteration) IterationView {
	scope := contractScopeFromShared(shared.Scope{
		Kind:        shared.ScopeKind(iter.ScopeKind),
		TenantID:    iter.TenantID,
		WorkspaceID: iter.WorkspaceID,
		ProjectID:   iter.ProjectID,
		ScopeKey:    iter.ScopeKey,
	})
	reqIDs := make([]string, 0, len(iter.RequirementIDs))
	for _, id := range iter.RequirementIDs {
		reqIDs = append(reqIDs, id.String())
	}
	var syncEventID *string
	if iter.SyncEventID != nil {
		v := iter.SyncEventID.String()
		syncEventID = &v
	}
	return IterationView{
		ID:             iter.ID.String(),
		Scope:          scope,
		Rev:            iter.Rev,
		Name:           iter.Name,
		Goal:           iter.Goal,
		RequirementIDs: reqIDs,
		StartAt:        iter.StartAt.UTC().Format(RFC3339),
		EndAt:          iter.EndAt.UTC().Format(RFC3339),
		State:          iter.State,
		SourceVersion:  iter.SourceVersion,
		SyncStatus:     iter.SyncStatus,
		SyncEventID:    syncEventID,
		SyncedAt:       formatTimePtr(iter.SyncedAt),
		Source:         "demand",
		CreatedBy:      iter.CreatedBy.String(),
		CreatedAt:      iter.CreatedAt.UTC().Format(RFC3339),
		UpdatedAt:      iter.UpdatedAt.UTC().Format(RFC3339),
	}
}

func releaseView(rel Release) ReleaseView {
	scope := contractScopeFromShared(shared.Scope{
		Kind:        shared.ScopeKind(rel.ScopeKind),
		TenantID:    rel.TenantID,
		WorkspaceID: rel.WorkspaceID,
		ProjectID:   rel.ProjectID,
		ScopeKey:    rel.ScopeKey,
	})
	var parent *string
	if rel.ParentID != nil {
		v := rel.ParentID.String()
		parent = &v
	}
	content := make([]ReleaseContentView, 0, len(rel.Content))
	for _, ref := range rel.Content {
		content = append(content, ReleaseContentView{Kind: ref.Kind, ID: ref.ID.String()})
	}
	var syncEventID *string
	if rel.SyncEventID != nil {
		v := rel.SyncEventID.String()
		syncEventID = &v
	}
	return ReleaseView{
		ID:            rel.ID.String(),
		Scope:         scope,
		Rev:           rel.Rev,
		Number:        rel.Number,
		Name:          rel.Name,
		Kind:          rel.Kind,
		Parent:        parent,
		Main:          rel.Main,
		Target:        rel.Target,
		MustMerge:     rel.MustMerge,
		Content:       content,
		State:         rel.State,
		PublishedAt:   formatTimePtr(rel.PublishedAt),
		ClosedAt:      formatTimePtr(rel.ClosedAt),
		SourceVersion: rel.SourceVersion,
		SyncStatus:    rel.SyncStatus,
		SyncEventID:   syncEventID,
		SyncedAt:      formatTimePtr(rel.SyncedAt),
		Source:        "demand",
		CreatedBy:     rel.CreatedBy.String(),
		CreatedAt:     rel.CreatedAt.UTC().Format(RFC3339),
		UpdatedAt:     rel.UpdatedAt.UTC().Format(RFC3339),
	}
}

func policyView(p Policy) PolicyView {
	return PolicyView{
		ID:          p.ID,
		Scope:       p.Scope,
		Rev:         p.Rev,
		Action:      string(p.Action),
		SubjectKind: string(p.SubjectKind),
		SubjectID:   p.SubjectID,
		Effect:      string(p.Effect),
		CreatedBy:   p.CreatedBy,
		UpdatedBy:   p.UpdatedBy,
		CreatedAt:   p.CreatedAt.UTC().Format(RFC3339),
		UpdatedAt:   p.UpdatedAt.UTC().Format(RFC3339),
	}
}
