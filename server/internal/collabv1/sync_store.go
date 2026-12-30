package collabv1

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// SyncRecord is one published event tracked for delivery to the execution
// side. EventID is the stable idempotency key; retries reuse the same event ID
// and only advance attempt counters.
type SyncRecord struct {
	ID         uuid.UUID
	TenantID   uuid.UUID
	Scope      shared.Scope
	Rev        int64
	CreatedBy  uuid.UUID
	CreatedAt  time.Time
	UpdatedAt  time.Time
	EventID    uuid.UUID
	ObjectType string
	ObjectID   uuid.UUID
	EventType  string
	// SnapshotAction and SnapshotState are read-only values extracted from the
	// immutable planning event payload for this event_id. They are never stored
	// on collab.sync_record and are only used to derive the normalized GET
	// /sync business action without reading current master data.
	SnapshotAction string
	SnapshotState  string
	SourceVersion  int64
	Status         string
	Attempt        int
	AttemptOffset  int
	LastError      *string
	BlockedOn      *uuid.UUID
	RetryReason    *string
	RetriedBy      *uuid.UUID
	RetriedAt      *time.Time
	ScheduledAt    time.Time
	LastAttemptAt  *time.Time
	SyncedAt       *time.Time
}

func cloneSyncRecord(r SyncRecord) SyncRecord {
	out := r
	out.BlockedOn = cloneUUIDPtrValue(r.BlockedOn)
	out.RetryReason = cloneStringPtrValue(r.RetryReason)
	out.RetriedBy = cloneUUIDPtrValue(r.RetriedBy)
	out.LastError = cloneStringPtrValue(r.LastError)
	out.RetriedAt = cloneTimePtrValue(r.RetriedAt)
	out.LastAttemptAt = cloneTimePtrValue(r.LastAttemptAt)
	out.SyncedAt = cloneTimePtrValue(r.SyncedAt)
	return out
}

func cloneStringPtrValue(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func timePtrValue(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	v := t.UTC()
	return &v
}

// IterationProjection is the execution-side read model of an iteration. ID is
// the same stable UUID as the demand-side master; local data is stored
// separately and is never written back to the master.
type IterationProjection struct {
	ID                    uuid.UUID
	TenantID              uuid.UUID
	Scope                 shared.Scope
	Rev                   int64
	Name                  string
	Goal                  string
	RequirementIDs        []uuid.UUID
	StartAt               time.Time
	EndAt                 time.Time
	State                 string
	SourceVersion         int64
	SourceUpdatedAt       time.Time
	ArchivedAt            *time.Time
	SyncStatus            string
	AppliedSourceVersion  int64
	AppliedSeq            int64
	ObservedSourceVersion int64
	StaleReason           *string
	PendingEventID        *uuid.UUID
	Local                 map[string]any
	UpdatedAt             time.Time
}

// ReleaseProjection is the execution-side read model of a release.
type ReleaseProjection struct {
	ID                    uuid.UUID
	TenantID              uuid.UUID
	Scope                 shared.Scope
	Rev                   int64
	Number                string
	Name                  string
	Kind                  string
	ParentID              *uuid.UUID
	Main                  string
	Target                string
	MustMerge             bool
	Content               []ReleaseContent
	State                 string
	PublishedAt           *time.Time
	ClosedAt              *time.Time
	SourceVersion         int64
	SourceUpdatedAt       time.Time
	ArchivedAt            *time.Time
	SyncStatus            string
	AppliedSourceVersion  int64
	AppliedSeq            int64
	ObservedSourceVersion int64
	StaleReason           *string
	PendingEventID        *uuid.UUID
	Local                 map[string]any
	UpdatedAt             time.Time
}

// SyncRecordFilter narrows sync record lists to one exact scope.
type SyncRecordFilter struct {
	TenantID   uuid.UUID
	Scope      shared.Scope
	Status     string
	ObjectType string
	ObjectID   *uuid.UUID
	AfterID    string
	Limit      int
}

// ExecutionProjectionFilter narrows execution projection lists to one exact
// scope.
type ExecutionProjectionFilter struct {
	TenantID        uuid.UUID
	Scope           shared.Scope
	State           string
	IncludeArchived bool
	AfterID         string
	Limit           int
}

// SyncRetryInput carries the authorized retry request for one sync record.
type SyncRetryInput struct {
	TenantID    uuid.UUID
	EventID     uuid.UUID
	Actor       uuid.UUID
	Reason      string
	Now         time.Time
	ExpectedRev int64
}

// SyncStore is the persistence contract for sync records and execution
// projections. Publishing sync records happens in the planning store
// transaction; the worker uses the PostgreSQL-backed implementation directly.
type SyncStore interface {
	GetSyncRecordByEvent(ctx context.Context, eventID uuid.UUID) (SyncRecord, *Error)
	ListSyncRecords(ctx context.Context, filter SyncRecordFilter) ([]SyncRecord, *Error)
	RetrySyncEvent(ctx context.Context, input SyncRetryInput) (SyncRecord, *Error)
	ListExecutionIterations(ctx context.Context, filter ExecutionProjectionFilter) ([]IterationProjection, *Error)
	ListExecutionReleases(ctx context.Context, filter ExecutionProjectionFilter) ([]ReleaseProjection, *Error)
	GetExecutionIteration(ctx context.Context, tenantID, id uuid.UUID) (IterationProjection, *Error)
	GetExecutionRelease(ctx context.Context, tenantID, id uuid.UUID) (ReleaseProjection, *Error)
	GetReleaseMergeBack(ctx context.Context, tenantID, releaseID uuid.UUID) (MergeBackRecord, bool, *Error)
	RecordReleaseMergeBack(ctx context.Context, input MergeBackWriteInput) (MergeBackRecord, *Error)
	SetReleaseAcceptanceSummary(ctx context.Context, tenantID, releaseID uuid.UUID, summary AcceptanceSummaryView) (AcceptanceSummaryView, *Error)
}

// MemorySyncStore is a concurrency-safe in-memory SyncStore for unit tests.
type MemorySyncStore struct {
	mu            sync.Mutex
	records       map[uuid.UUID]SyncRecord
	iterations    map[uuid.UUID]IterationProjection
	releases      map[uuid.UUID]ReleaseProjection
	projectionSeq map[uuid.UUID]int64
	mergeBacks    map[uuid.UUID]MergeBackRecord
	planning      *MemoryPlanningStore
}

// NewMemorySyncStore creates an empty in-memory sync store.
func NewMemorySyncStore() *MemorySyncStore {
	return &MemorySyncStore{
		records:    map[uuid.UUID]SyncRecord{},
		iterations: map[uuid.UUID]IterationProjection{},
		releases:   map[uuid.UUID]ReleaseProjection{},
		mergeBacks: map[uuid.UUID]MergeBackRecord{},
	}
}

// recordPublished adds a pending sync record for a newly published planning
// event. Planning and sync records are updated under the planning store lock.
func (s *MemorySyncStore) recordPublished(record planningEventRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recordPublishedLocked(record)
}

// planningPayloadSnapshot extracts the business action and resulting master
// state recorded in an immutable planning event payload. Missing or malformed
// payloads return empty strings so legacy records surface no action.
func planningPayloadSnapshot(payload []byte) (string, string) {
	if len(payload) == 0 {
		return "", ""
	}
	var snapshot struct {
		Action string `json:"action"`
		Master *struct {
			State string `json:"state"`
		} `json:"master"`
	}
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		return "", ""
	}
	state := ""
	if snapshot.Master != nil {
		state = snapshot.Master.State
	}
	return snapshot.Action, state
}

func (s *MemorySyncStore) recordPublishedLocked(record planningEventRecord) {
	action, state := planningPayloadSnapshot(record.Payload)
	objectType := record.ObjectType
	objectID := record.ObjectID
	if objectType == "" {
		if idx := indexByte(record.Stream, ':'); idx > 0 {
			objectType = record.Stream[:idx]
		}
	}
	if objectID == uuid.Nil {
		if idx := indexByte(record.Stream, ':'); idx > 0 {
			if parsed, err := uuid.Parse(record.Stream[idx+1:]); err == nil {
				objectID = parsed
			}
		}
	}
	if s.records == nil {
		s.records = map[uuid.UUID]SyncRecord{}
	}
	if _, exists := s.records[record.ID]; exists {
		return
	}
	s.records[record.ID] = SyncRecord{
		ID:             uuid.New(),
		TenantID:       record.TenantID,
		Scope:          record.Scope,
		Rev:            1,
		CreatedBy:      record.CreatedBy,
		CreatedAt:      record.At.UTC(),
		UpdatedAt:      record.At.UTC(),
		EventID:        record.ID,
		ObjectType:     objectType,
		ObjectID:       objectID,
		EventType:      record.Type,
		SnapshotAction: action,
		SnapshotState:  state,
		SourceVersion:  record.SourceVersion,
		Status:         SyncStatusPending,
		Attempt:        0,
		AttemptOffset:  0,
		ScheduledAt:    record.At.UTC(),
	}
}

func indexByte(value string, target byte) int {
	for i := 0; i < len(value); i++ {
		if value[i] == target {
			return i
		}
	}
	return -1
}

func (s *MemorySyncStore) GetSyncRecordByEvent(_ context.Context, eventID uuid.UUID) (SyncRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[eventID]
	if !ok {
		return SyncRecord{}, ErrNotFound()
	}
	return cloneSyncRecord(rec), nil
}

func scopeMatchesShared(tenantID uuid.UUID, scope shared.Scope, filterScope shared.Scope) bool {
	if scope.TenantID != tenantID || filterScope.TenantID != tenantID {
		return false
	}
	if scope.Kind != filterScope.Kind || scope.ScopeKey != filterScope.ScopeKey {
		return false
	}
	if (scope.WorkspaceID == nil) != (filterScope.WorkspaceID == nil) || (scope.WorkspaceID != nil && *scope.WorkspaceID != *filterScope.WorkspaceID) {
		return false
	}
	if (scope.ProjectID == nil) != (filterScope.ProjectID == nil) || (scope.ProjectID != nil && *scope.ProjectID != *filterScope.ProjectID) {
		return false
	}
	return true
}

func (s *MemorySyncStore) ListSyncRecords(_ context.Context, filter SyncRecordFilter) ([]SyncRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SyncRecord, 0)
	for _, rec := range s.records {
		if !scopeMatchesShared(filter.TenantID, rec.Scope, filter.Scope) {
			continue
		}
		if filter.Status != "" && rec.Status != filter.Status {
			continue
		}
		if filter.ObjectType != "" && rec.ObjectType != filter.ObjectType {
			continue
		}
		if filter.ObjectID != nil && rec.ObjectID != *filter.ObjectID {
			continue
		}
		if filter.AfterID != "" && rec.ID.String() <= filter.AfterID {
			continue
		}
		out = append(out, cloneSyncRecord(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *MemorySyncStore) RetrySyncEvent(_ context.Context, input SyncRetryInput) (SyncRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[input.EventID]
	if !ok || rec.TenantID != input.TenantID {
		return SyncRecord{}, ErrNotFound()
	}
	if input.ExpectedRev > 0 && rec.Rev != input.ExpectedRev {
		return SyncRecord{}, ErrRevConflict("")
	}
	now := input.Now.UTC()
	newAttempt := rec.Attempt + 1
	rec.Attempt = newAttempt
	rec.AttemptOffset = newAttempt - 1
	rec.Status = SyncStatusPending
	rec.BlockedOn = nil
	rec.ScheduledAt = now
	rec.RetryReason = cloneStringPtrValue(&input.Reason)
	rec.RetriedBy = cloneUUIDPtrValue(&input.Actor)
	rec.RetriedAt = timePtrValue(now)
	rec.UpdatedAt = now
	rec.Rev++
	s.records[input.EventID] = rec
	return cloneSyncRecord(rec), nil
}

func (s *MemorySyncStore) ListExecutionIterations(_ context.Context, filter ExecutionProjectionFilter) ([]IterationProjection, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]IterationProjection, 0)
	for _, row := range s.iterations {
		if !scopeMatchesShared(filter.TenantID, row.Scope, filter.Scope) {
			continue
		}
		if !filter.IncludeArchived && row.ArchivedAt != nil {
			continue
		}
		if filter.State != "" && filter.State != "all" && row.State != filter.State {
			continue
		}
		if filter.AfterID != "" && row.ID.String() <= filter.AfterID {
			continue
		}
		out = append(out, cloneIterationProjection(row))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (s *MemorySyncStore) ListExecutionReleases(_ context.Context, filter ExecutionProjectionFilter) ([]ReleaseProjection, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReleaseProjection, 0)
	for _, row := range s.releases {
		if !scopeMatchesShared(filter.TenantID, row.Scope, filter.Scope) {
			continue
		}
		if !filter.IncludeArchived && row.ArchivedAt != nil {
			continue
		}
		if filter.State != "" && filter.State != "all" && row.State != filter.State {
			continue
		}
		if filter.AfterID != "" && row.ID.String() <= filter.AfterID {
			continue
		}
		out = append(out, cloneReleaseProjection(row))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID.String() < out[j].ID.String() })
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func cloneIterationProjection(p IterationProjection) IterationProjection {
	out := p
	out.RequirementIDs = append([]uuid.UUID{}, p.RequirementIDs...)
	out.ArchivedAt = cloneTimePtrValue(p.ArchivedAt)
	out.StaleReason = cloneStringPtrValue(p.StaleReason)
	out.PendingEventID = cloneUUIDPtrValue(p.PendingEventID)
	out.Local = cloneJSONMap(p.Local)
	return out
}

func cloneReleaseProjection(p ReleaseProjection) ReleaseProjection {
	out := p
	out.ParentID = cloneUUIDPtrValue(p.ParentID)
	out.Content = append([]ReleaseContent{}, p.Content...)
	out.PublishedAt = cloneTimePtrValue(p.PublishedAt)
	out.ClosedAt = cloneTimePtrValue(p.ClosedAt)
	out.ArchivedAt = cloneTimePtrValue(p.ArchivedAt)
	out.StaleReason = cloneStringPtrValue(p.StaleReason)
	out.PendingEventID = cloneUUIDPtrValue(p.PendingEventID)
	out.Local = cloneJSONMap(p.Local)
	return out
}

func cloneJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// PutIterationProjection inserts or replaces a projection for unit tests.
func (s *MemorySyncStore) PutIterationProjection(p IterationProjection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.iterations == nil {
		s.iterations = map[uuid.UUID]IterationProjection{}
	}
	s.iterations[p.ID] = cloneIterationProjection(p)
}

// PutReleaseProjection inserts or replaces a projection for unit tests.
func (s *MemorySyncStore) PutReleaseProjection(p ReleaseProjection) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.releases == nil {
		s.releases = map[uuid.UUID]ReleaseProjection{}
	}
	s.releases[p.ID] = cloneReleaseProjection(p)
}

// PutSyncRecord inserts or replaces a sync record for unit tests.
func (s *MemorySyncStore) PutSyncRecord(r SyncRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.records == nil {
		s.records = map[uuid.UUID]SyncRecord{}
	}
	if r.ID == uuid.Nil {
		r.ID = uuid.New()
	}
	if r.Rev == 0 {
		r.Rev = 1
	}
	if r.CreatedBy == uuid.Nil {
		r.CreatedBy = r.TenantID
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = r.UpdatedAt
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = r.CreatedAt
	}
	if r.ScheduledAt.IsZero() {
		r.ScheduledAt = r.UpdatedAt
	}
	s.records[r.EventID] = cloneSyncRecord(r)
}
