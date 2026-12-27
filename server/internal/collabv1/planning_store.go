package collabv1

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

// IterationFilter selects iteration master rows. Scope is matched exactly;
// State filters the lifecycle state when non-empty. Archived rows are excluded
// unless IncludeArchived is set.
type IterationFilter struct {
	TenantID        uuid.UUID
	Scope           shared.Scope
	State           string
	IncludeArchived bool
	AfterID         string
	Limit           int
}

// ReleaseFilter selects release master rows with the same exact-scope and
// archive semantics as IterationFilter.
type ReleaseFilter struct {
	TenantID        uuid.UUID
	Scope           shared.Scope
	State           string
	IncludeArchived bool
	AfterID         string
	Limit           int
}

// PolicyFilter selects authorization policies of a tenant in an exact scope.
type PolicyFilter struct {
	TenantID    string
	Scope       Scope
	Action      string
	SubjectKind string
	SubjectID   string
	AfterID     string
	Limit       int
}

// PlanningStore persists planning master records (iterations and releases)
// and appends their immutable planning events and outbox rows in the same
// transaction as each master mutation. Implementations enforce revision CAS,
// uniqueness and state adjacency; business validation lives in PlanningService.
type PlanningStore interface {
	CreateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, validate func() *Error) (Iteration, *Error)
	GetIteration(ctx context.Context, id uuid.UUID) (Iteration, *Error)
	ListIterations(ctx context.Context, filter IterationFilter) ([]Iteration, *Error)
	UpdateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, expectedRev int64, replaceRequirements bool, validate func() *Error) (Iteration, *Error)
	TransitionIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Iteration, *Error)
	ArchiveIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Iteration, *Error)

	CreateRelease(ctx context.Context, rel Release, event PlanningEventSpec, validate func() *Error) (Release, *Error)
	GetRelease(ctx context.Context, id uuid.UUID) (Release, *Error)
	ListReleases(ctx context.Context, filter ReleaseFilter) ([]Release, *Error)
	UpdateRelease(ctx context.Context, rel Release, event PlanningEventSpec, expectedRev int64, replaceContent bool, validate func() *Error) (Release, *Error)
	TransitionRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Release, *Error)
	ArchiveRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Release, *Error)
}

func cloneUUIDPtrValue(p *uuid.UUID) *uuid.UUID {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTimePtrValue(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneIteration(iter Iteration) Iteration {
	out := iter
	out.WorkspaceID = cloneUUIDPtrValue(iter.WorkspaceID)
	out.ProjectID = cloneUUIDPtrValue(iter.ProjectID)
	out.SyncEventID = cloneUUIDPtrValue(iter.SyncEventID)
	out.SyncedAt = cloneTimePtrValue(iter.SyncedAt)
	out.ArchivedAt = cloneTimePtrValue(iter.ArchivedAt)
	if iter.RequirementIDs != nil {
		out.RequirementIDs = append([]uuid.UUID(nil), iter.RequirementIDs...)
	} else {
		out.RequirementIDs = []uuid.UUID{}
	}
	return out
}

func cloneRelease(rel Release) Release {
	out := rel
	out.WorkspaceID = cloneUUIDPtrValue(rel.WorkspaceID)
	out.ProjectID = cloneUUIDPtrValue(rel.ProjectID)
	out.ParentID = cloneUUIDPtrValue(rel.ParentID)
	out.SyncEventID = cloneUUIDPtrValue(rel.SyncEventID)
	out.SyncedAt = cloneTimePtrValue(rel.SyncedAt)
	out.ArchivedAt = cloneTimePtrValue(rel.ArchivedAt)
	out.PublishedAt = cloneTimePtrValue(rel.PublishedAt)
	out.ClosedAt = cloneTimePtrValue(rel.ClosedAt)
	if rel.Content != nil {
		out.Content = append([]ReleaseContent(nil), rel.Content...)
	} else {
		out.Content = []ReleaseContent{}
	}
	return out
}

// MemoryPlanningStore is a concurrency-safe in-memory PlanningStore for unit
// tests and contract skeletons. It mirrors the PG store's revision CAS,
// uniqueness, state adjacency and event/outbox behavior.
type MemoryPlanningStore struct {
	mu         sync.Mutex
	iterations map[uuid.UUID]Iteration
	releases   map[uuid.UUID]Release
	events     []StoredPlanningEvent
	outbox     []StoredOutboxRow
	seq        map[string]int64
}

// NewMemoryPlanningStore creates an empty in-memory planning store.
func NewMemoryPlanningStore() *MemoryPlanningStore {
	return &MemoryPlanningStore{
		iterations: map[uuid.UUID]Iteration{},
		releases:   map[uuid.UUID]Release{},
		seq:        map[string]int64{},
	}
}

// Events returns a copy of captured planning events.
func (s *MemoryPlanningStore) Events() []StoredPlanningEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]StoredPlanningEvent(nil), s.events...)
}

// Outbox returns a copy of captured outbox rows.
func (s *MemoryPlanningStore) Outbox() []StoredOutboxRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]StoredOutboxRow(nil), s.outbox...)
}

func (s *MemoryPlanningStore) nextSeqLocked(tenantID uuid.UUID, stream string) int64 {
	key := tenantID.String() + "\x00" + stream
	s.seq[key]++
	return s.seq[key]
}

func decodeEventMap(raw []byte) map[string]any {
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}

func (s *MemoryPlanningStore) appendEventLocked(record planningEventRecord) {
	s.events = append(s.events, StoredPlanningEvent{
		ID:        record.ID,
		TenantID:  record.TenantID,
		Stream:    record.Stream,
		Seq:       record.Seq,
		Type:      record.Type,
		Actor:     decodeEventMap(record.Actor),
		Refs:      decodeEventMap(record.Refs),
		Payload:   decodeEventMap(record.Payload),
		At:        record.At,
		CreatedBy: record.CreatedBy,
	})
	s.outbox = append(s.outbox, StoredOutboxRow{
		EventID:     record.ID,
		Destination: PlanningOutboxDestination,
		Status:      "pending",
		Attempt:     0,
		NextAt:      record.At,
	})
}

// ---- iterations ----

func (s *MemoryPlanningStore) CreateIteration(_ context.Context, iter Iteration, event PlanningEventSpec, validate func() *Error) (Iteration, *Error) {
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Iteration{}, aerr
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.iterations[iter.ID]; exists {
		return Iteration{}, ErrInvalidField("id", "iteration already exists")
	}
	iter = cloneIteration(iter)
	iter.Rev = 1
	iter.SourceVersion = 1
	iter.State = IterationStatusPlan
	iter.SyncStatus = SyncStatusPending
	iter.SyncedAt = nil
	iter.ArchivedAt = nil
	iter.SyncEventID = nil
	stream := "iteration:" + iter.ID.String()
	seq := s.nextSeqLocked(iter.TenantID, stream)
	record, aerr := newIterationEventRecord(iter, event, seq)
	if aerr != nil {
		return Iteration{}, aerr
	}
	eventID := record.ID
	iter.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.iterations[iter.ID] = cloneIteration(iter)
	return cloneIteration(iter), nil
}

func (s *MemoryPlanningStore) GetIteration(_ context.Context, id uuid.UUID) (Iteration, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	iter, ok := s.iterations[id]
	if !ok {
		return Iteration{}, ErrNotFound()
	}
	return cloneIteration(iter), nil
}

func (s *MemoryPlanningStore) ListIterations(_ context.Context, filter IterationFilter) ([]Iteration, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]Iteration, 0)
	for _, iter := range s.iterations {
		if iter.TenantID != filter.TenantID || !scopeMatchesMeta(filter.Scope, iter.RecordMeta) {
			continue
		}
		if !filter.IncludeArchived && iter.ArchivedAt != nil {
			continue
		}
		if !stateMatches(filter.State, iter.State) {
			continue
		}
		rows = append(rows, cloneIteration(iter))
	}
	rows = sortAndLimit(rows, func(i Iteration) string { return i.ID.String() }, filter.AfterID, filter.Limit)
	return rows, nil
}

func (s *MemoryPlanningStore) UpdateIteration(_ context.Context, iter Iteration, event PlanningEventSpec, expectedRev int64, replaceRequirements bool, validate func() *Error) (Iteration, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.iterations[iter.ID]
	if !ok || existing.TenantID != iter.TenantID {
		return Iteration{}, ErrNotFound()
	}
	if existing.Rev != expectedRev {
		return Iteration{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return Iteration{}, ErrInvalidField("state", "iteration is archived")
	}
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Iteration{}, aerr
		}
	}
	updated := cloneIteration(existing)
	updated.Name = iter.Name
	updated.Goal = iter.Goal
	updated.StartAt = iter.StartAt
	updated.EndAt = iter.EndAt
	updated.ScopeKind = iter.ScopeKind
	updated.WorkspaceID = cloneUUIDPtrValue(iter.WorkspaceID)
	updated.ProjectID = cloneUUIDPtrValue(iter.ProjectID)
	updated.ScopeKey = iter.ScopeKey
	if replaceRequirements {
		updated.RequirementIDs = append([]uuid.UUID(nil), iter.RequirementIDs...)
	}
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = iter.UpdatedBy
	updated.UpdatedAt = iter.UpdatedAt
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newIterationEventRecord(updated, event, seq)
	if aerr != nil {
		return Iteration{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.iterations[updated.ID] = cloneIteration(updated)
	return cloneIteration(updated), nil
}

func (s *MemoryPlanningStore) TransitionIteration(_ context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Iteration, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.iterations[id]
	if !ok || existing.TenantID != tenantID {
		return Iteration{}, ErrNotFound()
	}
	if existing.Rev != expectedRev {
		return Iteration{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return Iteration{}, ErrInvalidField("state", "iteration is archived")
	}
	if existing.State == to || !validIterationTransition(existing.State, to) {
		return Iteration{}, ErrInvalidEdge("invalid iteration state transition from " + existing.State + " to " + to)
	}
	updated := cloneIteration(existing)
	updated.State = to
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newIterationEventRecord(updated, event, seq)
	if aerr != nil {
		return Iteration{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.iterations[updated.ID] = cloneIteration(updated)
	return cloneIteration(updated), nil
}

func (s *MemoryPlanningStore) ArchiveIteration(_ context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Iteration, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.iterations[id]
	if !ok || existing.TenantID != tenantID {
		return Iteration{}, ErrNotFound()
	}
	if existing.ArchivedAt != nil {
		return cloneIteration(existing), nil
	}
	if existing.Rev != expectedRev {
		return Iteration{}, ErrRevConflict("")
	}
	updated := cloneIteration(existing)
	archivedAt := now
	updated.ArchivedAt = &archivedAt
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newIterationEventRecord(updated, event, seq)
	if aerr != nil {
		return Iteration{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.iterations[updated.ID] = cloneIteration(updated)
	return cloneIteration(updated), nil
}

// ---- releases ----

func (s *MemoryPlanningStore) checkReleaseNumberLocked(tenantID uuid.UUID, number string, selfID uuid.UUID) *Error {
	for _, rel := range s.releases {
		if rel.TenantID == tenantID && rel.Number == number && rel.ID != selfID {
			return ErrInvalidField("number", "release number already exists in tenant")
		}
	}
	return nil
}

func (s *MemoryPlanningStore) validateParentLocked(rel Release) *Error {
	if rel.ParentID == nil {
		return nil
	}
	parentID := *rel.ParentID
	if parentID == rel.ID {
		return ErrInvalidField("parent", "parent release cannot be the release itself")
	}
	visited := map[uuid.UUID]bool{rel.ID: true}
	current := parentID
	for {
		parent, ok := s.releases[current]
		if !ok || parent.TenantID != rel.TenantID {
			return ErrNotFound()
		}
		if visited[current] {
			return ErrInvalidField("parent", "parent release cycle is not allowed")
		}
		visited[current] = true
		if parent.ParentID == nil {
			return nil
		}
		current = *parent.ParentID
	}
}

func (s *MemoryPlanningStore) CreateRelease(_ context.Context, rel Release, event PlanningEventSpec, validate func() *Error) (Release, *Error) {
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Release{}, aerr
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.releases[rel.ID]; exists {
		return Release{}, ErrInvalidField("id", "release already exists")
	}
	if aerr := s.checkReleaseNumberLocked(rel.TenantID, rel.Number, rel.ID); aerr != nil {
		return Release{}, aerr
	}
	if aerr := s.validateParentLocked(rel); aerr != nil {
		return Release{}, aerr
	}
	rel = cloneRelease(rel)
	rel.Rev = 1
	rel.SourceVersion = 1
	rel.State = ReleaseStatusPlan
	rel.SyncStatus = SyncStatusPending
	rel.SyncedAt = nil
	rel.ArchivedAt = nil
	rel.PublishedAt = nil
	rel.ClosedAt = nil
	rel.MergeBackStatus = MergeBackStatusPending
	rel.SyncEventID = nil
	stream := "release:" + rel.ID.String()
	seq := s.nextSeqLocked(rel.TenantID, stream)
	record, aerr := newReleaseEventRecord(rel, event, seq)
	if aerr != nil {
		return Release{}, aerr
	}
	eventID := record.ID
	rel.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.releases[rel.ID] = cloneRelease(rel)
	return cloneRelease(rel), nil
}

func (s *MemoryPlanningStore) GetRelease(_ context.Context, id uuid.UUID) (Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rel, ok := s.releases[id]
	if !ok {
		return Release{}, ErrNotFound()
	}
	return cloneRelease(rel), nil
}

func (s *MemoryPlanningStore) ListReleases(_ context.Context, filter ReleaseFilter) ([]Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows := make([]Release, 0)
	for _, rel := range s.releases {
		if rel.TenantID != filter.TenantID || !scopeMatchesMeta(filter.Scope, rel.RecordMeta) {
			continue
		}
		if !filter.IncludeArchived && rel.ArchivedAt != nil {
			continue
		}
		if !stateMatches(filter.State, rel.State) {
			continue
		}
		rows = append(rows, cloneRelease(rel))
	}
	rows = sortAndLimit(rows, func(r Release) string { return r.ID.String() }, filter.AfterID, filter.Limit)
	return rows, nil
}

func (s *MemoryPlanningStore) UpdateRelease(_ context.Context, rel Release, event PlanningEventSpec, expectedRev int64, replaceContent bool, validate func() *Error) (Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.releases[rel.ID]
	if !ok || existing.TenantID != rel.TenantID {
		return Release{}, ErrNotFound()
	}
	if existing.Rev != expectedRev {
		return Release{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return Release{}, ErrInvalidField("state", "release is archived")
	}
	if validate != nil {
		if aerr := validate(); aerr != nil {
			return Release{}, aerr
		}
	}
	if aerr := s.checkReleaseNumberLocked(rel.TenantID, rel.Number, rel.ID); aerr != nil {
		return Release{}, aerr
	}
	if aerr := s.validateParentLocked(rel); aerr != nil {
		return Release{}, aerr
	}
	updated := cloneRelease(existing)
	updated.Number = rel.Number
	updated.Name = rel.Name
	updated.ParentID = cloneUUIDPtrValue(rel.ParentID)
	updated.Main = rel.Main
	updated.Target = rel.Target
	updated.MustMerge = rel.MustMerge
	if replaceContent {
		updated.Content = append([]ReleaseContent(nil), rel.Content...)
	}
	updated.ScopeKind = rel.ScopeKind
	updated.WorkspaceID = cloneUUIDPtrValue(rel.WorkspaceID)
	updated.ProjectID = cloneUUIDPtrValue(rel.ProjectID)
	updated.ScopeKey = rel.ScopeKey
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = rel.UpdatedBy
	updated.UpdatedAt = rel.UpdatedAt
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newReleaseEventRecord(updated, event, seq)
	if aerr != nil {
		return Release{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.releases[updated.ID] = cloneRelease(updated)
	return cloneRelease(updated), nil
}

func (s *MemoryPlanningStore) TransitionRelease(_ context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.releases[id]
	if !ok || existing.TenantID != tenantID {
		return Release{}, ErrNotFound()
	}
	if existing.Rev != expectedRev {
		return Release{}, ErrRevConflict("")
	}
	if existing.ArchivedAt != nil {
		return Release{}, ErrInvalidField("state", "release is archived")
	}
	if existing.State == to || !validReleaseTransition(existing.State, to) {
		return Release{}, ErrInvalidEdge("invalid release state transition from " + existing.State + " to " + to)
	}
	if to == ReleaseStatusClosed && existing.MustMerge && existing.MergeBackStatus != MergeBackStatusMerged && existing.MergeBackStatus != MergeBackStatusVerified {
		return Release{}, ErrMergeRequired("release must complete merge-back before closing")
	}
	updated := cloneRelease(existing)
	updated.State = to
	if to == ReleaseStatusPublished && updated.PublishedAt == nil {
		publishedAt := now
		updated.PublishedAt = &publishedAt
	}
	if to == ReleaseStatusClosed {
		closedAt := now
		updated.ClosedAt = &closedAt
	}
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newReleaseEventRecord(updated, event, seq)
	if aerr != nil {
		return Release{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.releases[updated.ID] = cloneRelease(updated)
	return cloneRelease(updated), nil
}

func (s *MemoryPlanningStore) ArchiveRelease(_ context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.releases[id]
	if !ok || existing.TenantID != tenantID {
		return Release{}, ErrNotFound()
	}
	if existing.ArchivedAt != nil {
		return cloneRelease(existing), nil
	}
	if existing.Rev != expectedRev {
		return Release{}, ErrRevConflict("")
	}
	updated := cloneRelease(existing)
	archivedAt := now
	updated.ArchivedAt = &archivedAt
	updated.Rev = existing.Rev + 1
	updated.SourceVersion = existing.SourceVersion + 1
	updated.UpdatedBy = actor
	updated.UpdatedAt = now
	updated.SyncStatus = SyncStatusPending
	updated.SyncedAt = nil
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, stream)
	record, aerr := newReleaseEventRecord(updated, event, seq)
	if aerr != nil {
		return Release{}, aerr
	}
	eventID := record.ID
	updated.SyncEventID = &eventID
	s.appendEventLocked(record)
	s.releases[updated.ID] = cloneRelease(updated)
	return cloneRelease(updated), nil
}
