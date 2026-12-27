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
	SyncConsumerExecution   = "execution"
	SyncStaleMissingEvent   = "missing_event"
	SyncStaleMissingParent  = "missing_parent"
	syncMaxAttempts         = 6
	syncDefaultLease        = 30 * time.Second
	syncDefaultPollInterval = 2 * time.Second
	syncErrorMaxLength      = 2000
)

// SyncEventRow is the immutable event row read by the execution projection
// worker.
type SyncEventRow struct {
	ID        uuid.UUID
	TenantID  uuid.UUID
	Scope     shared.Scope
	Stream    string
	Seq       int64
	Type      string
	Source    string
	Actor     []byte
	Refs      []byte
	Payload   []byte
	At        time.Time
	TraceID   string
	CreatedBy uuid.UUID
}

type parsedIterationMaster struct {
	Name           string
	Goal           string
	RequirementIDs []uuid.UUID
	StartAt        time.Time
	EndAt          time.Time
	State          string
	SourceVersion  int64
	SourceUpdated  time.Time
	ArchivedAt     *time.Time
}

type parsedReleaseMaster struct {
	Number        string
	Name          string
	Kind          string
	ParentID      *uuid.UUID
	Main          string
	Target        string
	MustMerge     bool
	Content       []ReleaseContent
	State         string
	PublishedAt   *time.Time
	ClosedAt      *time.Time
	SourceVersion int64
	SourceUpdated time.Time
	ArchivedAt    *time.Time
}

type parsedSyncObject struct {
	ObjectType    string
	ObjectID      uuid.UUID
	Action        string
	SourceVersion int64
	Iteration     *parsedIterationMaster
	Release       *parsedReleaseMaster
}

// syncReject describes a permanent envelope/payload validation failure. It is
// stored on the sync record and emitted to audit; the projection is untouched.
type syncReject struct {
	Reason        string
	ReasonCode    string
	CrossTenant   bool
	ScopeMismatch bool
}

func rejectInvalid(reason string) *syncReject {
	return &syncReject{Reason: reason, ReasonCode: CodeInvalidField}
}

func rejectDenied(reason string) *syncReject {
	return &syncReject{Reason: reason, ReasonCode: CodeDenied}
}

func validPlanningSyncAction(action string) bool {
	switch action {
	case PlanningActionCreated, PlanningActionUpdated, PlanningActionScopeChanged,
		PlanningActionStateChanged, PlanningActionArchived:
		return true
	}
	return false
}

func parseSyncTimestamp(value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, err
	}
	return parsed.UTC(), nil
}

func parseSyncUUIDList(raw json.RawMessage, field string) ([]uuid.UUID, *syncReject) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []uuid.UUID{}, nil
	}
	var values []string
	if err := json.Unmarshal(trimmed, &values); err != nil {
		return nil, rejectInvalid(field + " must be an array of UUID strings")
	}
	out := make([]uuid.UUID, 0, len(values))
	seen := make(map[uuid.UUID]struct{}, len(values))
	for _, rawID := range values {
		parsed, err := uuid.Parse(strings.TrimSpace(rawID))
		if err != nil {
			return nil, rejectInvalid(field + " must contain UUID values")
		}
		if _, dup := seen[parsed]; dup {
			return nil, rejectInvalid(field + " must not contain duplicates")
		}
		seen[parsed] = struct{}{}
		out = append(out, parsed)
	}
	return out, nil
}

func parseSyncReleaseContent(raw json.RawMessage) ([]ReleaseContent, *syncReject) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []ReleaseContent{}, nil
	}
	var items []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, rejectInvalid("content must be an array of {kind,id} objects")
	}
	out := make([]ReleaseContent, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		kind := strings.ToLower(strings.TrimSpace(item.Kind))
		if !validReleaseContentKind(kind) {
			return nil, rejectInvalid("content kind is invalid")
		}
		parsed, err := uuid.Parse(strings.TrimSpace(item.ID))
		if err != nil {
			return nil, rejectInvalid("content id must be a UUID")
		}
		key := kind + ":" + parsed.String()
		if _, dup := seen[key]; dup {
			return nil, rejectInvalid("content must not contain duplicates")
		}
		seen[key] = struct{}{}
		out = append(out, ReleaseContent{Kind: kind, ID: parsed})
	}
	return out, nil
}

func validateSyncActor(raw []byte) *syncReject {
	if len(bytes.TrimSpace(raw)) == 0 {
		return rejectInvalid("event actor is required")
	}
	var actor map[string]any
	if err := json.Unmarshal(raw, &actor); err != nil || actor == nil {
		return rejectInvalid("event actor must be an object")
	}
	actorType, _ := actor["type"].(string)
	switch actorType {
	case "user", "agent", "system":
	default:
		return rejectInvalid("event actor type is invalid")
	}
	if idValue, ok := actor["id"]; ok && idValue != nil {
		idText, isString := idValue.(string)
		if !isString {
			return rejectInvalid("event actor id must be a UUID")
		}
		if _, err := uuid.Parse(idText); err != nil {
			return rejectInvalid("event actor id must be a UUID")
		}
	}
	if taskValue, ok := actor["task_id"]; ok && taskValue != nil {
		taskText, isString := taskValue.(string)
		if !isString {
			return rejectInvalid("event actor task_id must be a UUID")
		}
		if _, err := uuid.Parse(taskText); err != nil {
			return rejectInvalid("event actor task_id must be a UUID")
		}
	}
	return nil
}

// parsePlanningSyncEvent validates the immutable event envelope and planning
// master payload without touching the database. Structural, tenant and scope
// violations are permanent rejections; the projection must never be written
// for a rejected event.
func parsePlanningSyncEvent(row SyncEventRow) (parsedSyncObject, *syncReject) {
	eventScope := contractScopeFromShared(row.Scope)
	if row.TenantID == uuid.Nil || row.Scope.TenantID != row.TenantID {
		return parsedSyncObject{}, &syncReject{Reason: "event tenant and scope tenant do not match", ReasonCode: CodeDenied, CrossTenant: true}
	}
	if eventScope.Validate() != nil {
		return parsedSyncObject{}, rejectInvalid("event scope is invalid")
	}
	objectType, rawObjectID, hasStream := strings.Cut(row.Stream, ":")
	if !hasStream {
		return parsedSyncObject{}, rejectInvalid("event stream is invalid")
	}
	objectID, err := uuid.Parse(rawObjectID)
	if err != nil {
		return parsedSyncObject{}, rejectInvalid("event stream object id is invalid")
	}
	switch row.Type {
	case PlanningEventIterationChanged:
		if objectType != "iteration" {
			return parsedSyncObject{}, rejectInvalid("event type and stream object type do not match")
		}
	case PlanningEventReleaseChanged:
		if objectType != "release" {
			return parsedSyncObject{}, rejectInvalid("event type and stream object type do not match")
		}
	default:
		return parsedSyncObject{}, rejectInvalid("event type is not a supported planning sync event")
	}
	if row.Source != PlanningSourceDemand {
		return parsedSyncObject{}, rejectDenied("event source is not trusted for execution sync")
	}
	if row.Seq < 1 {
		return parsedSyncObject{}, rejectInvalid("event sequence must be positive")
	}
	if reject := validateSyncActor(row.Actor); reject != nil {
		return parsedSyncObject{}, reject
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(row.Payload, &payload); err != nil || payload == nil {
		return parsedSyncObject{}, rejectInvalid("event payload must be an object")
	}
	if rawSchema, ok := payload["schema_version"]; ok {
		var schemaVersion string
		if err := json.Unmarshal(rawSchema, &schemaVersion); err != nil || schemaVersion != PlanningEventSchemaVersion {
			return parsedSyncObject{}, rejectInvalid("event payload schema_version is unsupported")
		}
	}
	var action string
	if rawAction, ok := payload["action"]; !ok || json.Unmarshal(rawAction, &action) != nil {
		return parsedSyncObject{}, rejectInvalid("event payload action is required")
	}
	if !validPlanningSyncAction(action) {
		return parsedSyncObject{}, rejectInvalid("event payload action is unsupported")
	}
	rawMaster, ok := payload["master"]
	if !ok || len(bytes.TrimSpace(rawMaster)) == 0 || bytes.Equal(bytes.TrimSpace(rawMaster), []byte("null")) {
		return parsedSyncObject{}, rejectInvalid("event payload master is required")
	}
	out := parsedSyncObject{ObjectType: objectType, ObjectID: objectID, Action: action}
	switch objectType {
	case "iteration":
		master, reject := parseIterationSyncMaster(rawMaster, row.TenantID, eventScope, objectID)
		if reject != nil {
			return parsedSyncObject{}, reject
		}
		out.SourceVersion = master.SourceVersion
		out.Iteration = master
	case "release":
		master, reject := parseReleaseSyncMaster(rawMaster, row.TenantID, eventScope, objectID)
		if reject != nil {
			return parsedSyncObject{}, reject
		}
		out.SourceVersion = master.SourceVersion
		out.Release = master
	}
	if out.SourceVersion < 1 {
		return parsedSyncObject{}, rejectInvalid("source_version must be positive")
	}
	return out, nil
}

func validateMasterScope(masterScope Scope, tenantID uuid.UUID, eventScope Scope) *syncReject {
	if aerr := masterScope.Validate(); aerr != nil {
		return rejectInvalid("event master scope is invalid")
	}
	if masterScope.TenantID != tenantID.String() {
		return &syncReject{Reason: "event master scope tenant does not match event tenant", ReasonCode: CodeDenied, CrossTenant: true, ScopeMismatch: true}
	}
	if masterScope.Kind != eventScope.Kind || masterScope.TenantID != eventScope.TenantID ||
		masterScope.WorkspaceID != eventScope.WorkspaceID || masterScope.ProjectID != eventScope.ProjectID {
		return &syncReject{Reason: "event master scope does not match event scope", ReasonCode: CodeDenied, ScopeMismatch: true}
	}
	return nil
}

type iterationSyncMasterRaw struct {
	ID             string          `json:"id"`
	Scope          Scope           `json:"scope"`
	Name           string          `json:"name"`
	Goal           *string         `json:"goal"`
	RequirementIDs json.RawMessage `json:"requirement_ids"`
	StartAt        string          `json:"start_at"`
	EndAt          string          `json:"end_at"`
	State          string          `json:"state"`
	SourceVersion  int64           `json:"source_version"`
	Source         string          `json:"source"`
	CreatedBy      string          `json:"created_by"`
	UpdatedAt      string          `json:"updated_at"`
	ArchivedAt     *string         `json:"archived_at"`
}

func parseIterationSyncMaster(raw json.RawMessage, tenantID uuid.UUID, eventScope Scope, objectID uuid.UUID) (*parsedIterationMaster, *syncReject) {
	var m iterationSyncMasterRaw
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, rejectInvalid("iteration master payload is invalid")
	}
	if m.ID != objectID.String() {
		return nil, rejectInvalid("iteration master id does not match event stream")
	}
	if reject := validateMasterScope(m.Scope, tenantID, eventScope); reject != nil {
		return nil, reject
	}
	if m.Source != "" && m.Source != PlanningSourceDemand {
		return nil, rejectDenied("iteration master source is not trusted")
	}
	name := strings.TrimSpace(m.Name)
	if name == "" || utf8.RuneCountInString(name) > planningIterationNameMaxRunes {
		return nil, rejectInvalid("iteration master name is invalid")
	}
	goal := ""
	if m.Goal != nil {
		goal = *m.Goal
	}
	if utf8.RuneCountInString(goal) > planningGoalMaxRunes {
		return nil, rejectInvalid("iteration master goal is too long")
	}
	reqIDs, reject := parseSyncUUIDList(m.RequirementIDs, "requirement_ids")
	if reject != nil {
		return nil, reject
	}
	startAt, err := parseSyncTimestamp(m.StartAt)
	if err != nil {
		return nil, rejectInvalid("iteration master start_at is invalid")
	}
	endAt, err := parseSyncTimestamp(m.EndAt)
	if err != nil {
		return nil, rejectInvalid("iteration master end_at is invalid")
	}
	if !endAt.After(startAt) {
		return nil, rejectInvalid("iteration master end_at must be after start_at")
	}
	if !validIterationStatus(m.State) {
		return nil, rejectInvalid("iteration master state is invalid")
	}
	if m.SourceVersion < 1 {
		return nil, rejectInvalid("iteration master source_version must be positive")
	}
	updatedAt, err := parseSyncTimestamp(m.UpdatedAt)
	if err != nil {
		return nil, rejectInvalid("iteration master updated_at is invalid")
	}
	var archivedAt *time.Time
	if m.ArchivedAt != nil {
		parsed, err := parseSyncTimestamp(*m.ArchivedAt)
		if err != nil {
			return nil, rejectInvalid("iteration master archived_at is invalid")
		}
		archivedAt = &parsed
	}
	return &parsedIterationMaster{
		Name:           m.Name,
		Goal:           goal,
		RequirementIDs: reqIDs,
		StartAt:        startAt,
		EndAt:          endAt,
		State:          m.State,
		SourceVersion:  m.SourceVersion,
		SourceUpdated:  updatedAt,
		ArchivedAt:     archivedAt,
	}, nil
}

type releaseSyncMasterRaw struct {
	ID            string          `json:"id"`
	Scope         Scope           `json:"scope"`
	Number        string          `json:"number"`
	Name          *string         `json:"name"`
	Kind          string          `json:"kind"`
	Parent        *string         `json:"parent"`
	Main          string          `json:"main"`
	Target        string          `json:"target"`
	MustMerge     *bool           `json:"must_merge"`
	Content       json.RawMessage `json:"content"`
	State         string          `json:"state"`
	PublishedAt   *string         `json:"published_at"`
	ClosedAt      *string         `json:"closed_at"`
	SourceVersion int64           `json:"source_version"`
	Source        string          `json:"source"`
	CreatedBy     string          `json:"created_by"`
	UpdatedAt     string          `json:"updated_at"`
	ArchivedAt    *string         `json:"archived_at"`
}

func parseReleaseSyncMaster(raw json.RawMessage, tenantID uuid.UUID, eventScope Scope, objectID uuid.UUID) (*parsedReleaseMaster, *syncReject) {
	var m releaseSyncMasterRaw
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, rejectInvalid("release master payload is invalid")
	}
	if m.ID != objectID.String() {
		return nil, rejectInvalid("release master id does not match event stream")
	}
	if reject := validateMasterScope(m.Scope, tenantID, eventScope); reject != nil {
		return nil, reject
	}
	if m.Source != "" && m.Source != PlanningSourceDemand {
		return nil, rejectDenied("release master source is not trusted")
	}
	number := strings.TrimSpace(m.Number)
	if number == "" || utf8.RuneCountInString(number) > planningReleaseNumberMaxRunes {
		return nil, rejectInvalid("release master number is invalid")
	}
	name := ""
	if m.Name != nil {
		name = *m.Name
	}
	if utf8.RuneCountInString(name) > planningReleaseNameMaxRunes {
		return nil, rejectInvalid("release master name is too long")
	}
	kind := strings.ToLower(strings.TrimSpace(m.Kind))
	if kind != ReleaseKindMajor && kind != ReleaseKindPatch && kind != ReleaseKindTemp {
		return nil, rejectInvalid("release master kind is invalid")
	}
	var parentID *uuid.UUID
	if m.Parent != nil && strings.TrimSpace(*m.Parent) != "" {
		parsed, err := uuid.Parse(strings.TrimSpace(*m.Parent))
		if err != nil {
			return nil, rejectInvalid("release master parent must be a UUID")
		}
		parentID = &parsed
	}
	if kind != ReleaseKindMajor && parentID == nil {
		return nil, rejectInvalid("release master parent is required for patch and temp releases")
	}
	if parentID != nil && *parentID == objectID {
		return nil, rejectInvalid("release master parent cannot be itself")
	}
	if strings.TrimSpace(m.Main) == "" || utf8.RuneCountInString(strings.TrimSpace(m.Main)) > planningBranchMaxRunes {
		return nil, rejectInvalid("release master main branch is invalid")
	}
	if strings.TrimSpace(m.Target) == "" || utf8.RuneCountInString(strings.TrimSpace(m.Target)) > planningBranchMaxRunes {
		return nil, rejectInvalid("release master target branch is invalid")
	}
	mustMerge := false
	if m.MustMerge != nil {
		mustMerge = *m.MustMerge
	}
	content, reject := parseSyncReleaseContent(m.Content)
	if reject != nil {
		return nil, reject
	}
	if !validReleaseStatus(m.State) {
		return nil, rejectInvalid("release master state is invalid")
	}
	publishedAt, reject := parseOptionalSyncTime(m.PublishedAt, "release master published_at")
	if reject != nil {
		return nil, reject
	}
	closedAt, reject := parseOptionalSyncTime(m.ClosedAt, "release master closed_at")
	if reject != nil {
		return nil, reject
	}
	archivedAt, reject := parseOptionalSyncTime(m.ArchivedAt, "release master archived_at")
	if reject != nil {
		return nil, reject
	}
	if m.SourceVersion < 1 {
		return nil, rejectInvalid("release master source_version must be positive")
	}
	updatedAt, err := parseSyncTimestamp(m.UpdatedAt)
	if err != nil {
		return nil, rejectInvalid("release master updated_at is invalid")
	}
	return &parsedReleaseMaster{
		Number:        m.Number,
		Name:          name,
		Kind:          kind,
		ParentID:      parentID,
		Main:          m.Main,
		Target:        m.Target,
		MustMerge:     mustMerge,
		Content:       content,
		State:         m.State,
		PublishedAt:   publishedAt,
		ClosedAt:      closedAt,
		SourceVersion: m.SourceVersion,
		SourceUpdated: updatedAt,
		ArchivedAt:    archivedAt,
	}, nil
}

func parseOptionalSyncTime(raw *string, field string) (*time.Time, *syncReject) {
	if raw == nil {
		return nil, nil
	}
	if strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	parsed, err := parseSyncTimestamp(*raw)
	if err != nil {
		return nil, rejectInvalid(field + " is invalid")
	}
	return &parsed, nil
}

// syncBackoffDelay returns 1s, 2s, 4s, 8s, 16s for attempts 1..5 and keeps 16s
// for later attempts before quarantine.
func syncBackoffDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	shift := attempt - 1
	if shift > 4 {
		shift = 4
	}
	return time.Duration(1<<shift) * time.Second
}

// syncProjectionStale reports whether a projection is stale due to unresolved
// reasons or because it lags the latest observed master version.
func syncProjectionStale(staleReason *string, applied, observed int64) bool {
	return staleReason != nil || applied < observed
}

func truncateSyncError(reason string) string {
	if utf8.RuneCountInString(reason) <= syncErrorMaxLength {
		return reason
	}
	runes := []rune(reason)
	return string(runes[:syncErrorMaxLength])
}
