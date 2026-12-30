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
	Q               string
	IDs             []string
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
	Q               string
	IDs             []string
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

// PlanningTx exposes the transaction-scoped reads used by write validators.
// Implementations share the store transaction (or memory lock) of the target
// mutation so authorization, ownership, edge and reference checks observe the
// same committed state as the write.
type PlanningTx interface {
	LoadIteration(ctx context.Context, id uuid.UUID) (Iteration, *Error)
	LockIterationForShare(ctx context.Context, id uuid.UUID) (Iteration, *Error)
	LoadRelease(ctx context.Context, id uuid.UUID) (Release, *Error)
	LockReleaseForShare(ctx context.Context, id uuid.UUID) (Release, *Error)
	ListReleasesReferencing(ctx context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error)
	ListChildReleases(ctx context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error)
}

// PlanningValidateFunc runs inside the store transaction after the mutable
// target row is locked. Returning an error rolls back the whole mutation.
type PlanningValidateFunc func(PlanningTx) *Error

// planningTxLocalReads marks an in-process planning transaction whose store
// mutex serializes local reference reads with the mutation. Durable stores
// such as PostgreSQL deliberately do not implement it, so write validators
// must use transaction-aware readers that lock target rows; falling back to a
// pool read would let targets change between validation and commit.
type planningTxLocalReads interface {
	AllowsLocalReferenceReads() bool
}

// PlanningStore persists planning master records (iterations and releases)
// and appends their immutable planning events and outbox rows in the same
// transaction as each master mutation. Implementations enforce revision CAS,
// uniqueness and state adjacency; business validation lives in PlanningService.
type PlanningStore interface {
	CreateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, validate PlanningValidateFunc) (Iteration, *Error)
	GetIteration(ctx context.Context, id uuid.UUID) (Iteration, *Error)
	ListIterations(ctx context.Context, filter IterationFilter) ([]Iteration, *Error)
	UpdateIteration(ctx context.Context, iter Iteration, event PlanningEventSpec, expectedRev int64, replaceRequirements, scopeRequested bool, validate PlanningValidateFunc) (Iteration, *Error)
	TransitionIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Iteration, *Error)
	ArchiveIteration(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Iteration, *Error)

	CreateRelease(ctx context.Context, rel Release, event PlanningEventSpec, validate PlanningValidateFunc) (Release, *Error)
	GetRelease(ctx context.Context, id uuid.UUID) (Release, *Error)
	ListReleases(ctx context.Context, filter ReleaseFilter) ([]Release, *Error)
	UpdateRelease(ctx context.Context, rel Release, event PlanningEventSpec, expectedRev int64, replaceContent, scopeRequested bool, validate PlanningValidateFunc) (Release, *Error)
	TransitionRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64, to string) (Release, *Error)
	ArchiveRelease(ctx context.Context, tenantID, id, actor uuid.UUID, now time.Time, event PlanningEventSpec, expectedRev int64) (Release, *Error)

	ListReleasesReferencing(ctx context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error)
	ListChildReleases(ctx context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error)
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

func sameRecordScope(meta shared.RecordMeta, scopeKind shared.ScopeKind, workspaceID, projectID *uuid.UUID, scopeKey uuid.UUID) bool {
	if meta.ScopeKind != scopeKind || meta.ScopeKey != scopeKey {
		return false
	}
	if (meta.WorkspaceID == nil) != (workspaceID == nil) || (meta.WorkspaceID != nil && *meta.WorkspaceID != *workspaceID) {
		return false
	}
	if (meta.ProjectID == nil) != (projectID == nil) || (meta.ProjectID != nil && *meta.ProjectID != *projectID) {
		return false
	}
	return true
}

// MemoryPlanningStore is a concurrency-safe in-memory PlanningStore for unit
// tests and contract skeletons. It mirrors the PG store's revision CAS,
// uniqueness, state adjacency and event/outbox behavior.
type MemoryPlanningStore struct {
	mu         sync.Mutex
	iterations map[uuid.UUID]Iteration
	releases   map[uuid.UUID]Release
	mergeBacks map[uuid.UUID]MergeBackRecord
	events     []StoredPlanningEvent
	outbox     []StoredOutboxRow
	seq        map[string]int64
	sync       *MemorySyncStore
}

// NewMemoryPlanningStore creates an empty in-memory planning store.
func NewMemoryPlanningStore() *MemoryPlanningStore {
	return &MemoryPlanningStore{
		iterations: map[uuid.UUID]Iteration{},
		releases:   map[uuid.UUID]Release{},
		mergeBacks: map[uuid.UUID]MergeBackRecord{},
		seq:        map[string]int64{},
		sync:       NewMemorySyncStore(),
	}
}

func (s *MemoryPlanningStore) setReleaseMergeBackLocal(rec MergeBackRecord) {
	relID, err := uuid.Parse(rec.ReleaseID)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.mergeBacks == nil {
		s.mergeBacks = map[uuid.UUID]MergeBackRecord{}
	}
	s.mergeBacks[relID] = rec
	if rel, ok := s.releases[relID]; ok {
		rel.MergeBackStatus = rec.Status
		s.releases[relID] = rel
	}
}

// SyncStore returns the in-memory sync store fed by planning event publication.
func (s *MemoryPlanningStore) SyncStore() SyncStore { return s.sync }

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

func (s *MemoryPlanningStore) nextSeqLocked(tenantID uuid.UUID, source, stream string) int64 {
	key := tenantID.String() + "\x00" + source + "\x00" + stream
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
		TraceID:   record.TraceID,
	})
	s.outbox = append(s.outbox, StoredOutboxRow{
		EventID:     record.ID,
		Destination: PlanningOutboxDestination,
		Status:      "pending",
		Attempt:     0,
		NextAt:      record.At,
	})
	if s.sync == nil {
		s.sync = NewMemorySyncStore()
	}
	s.sync.recordPublishedLocked(record)
}

// memoryPlanningTx reads through the memory store while its mutex is held by
// the wrapping mutation.
type memoryPlanningTx struct {
	store *MemoryPlanningStore
}

// AllowsLocalReferenceReads marks the memory store transaction as an
// in-process lock domain, preserving the in-memory simulation path.
func (memoryPlanningTx) AllowsLocalReferenceReads() bool { return true }

func (t memoryPlanningTx) LoadIteration(_ context.Context, id uuid.UUID) (Iteration, *Error) {
	iter, ok := t.store.iterations[id]
	if !ok {
		return Iteration{}, ErrNotFound()
	}
	return cloneIteration(iter), nil
}

func (t memoryPlanningTx) LockIterationForShare(ctx context.Context, id uuid.UUID) (Iteration, *Error) {
	return t.LoadIteration(ctx, id)
}

func (t memoryPlanningTx) LoadRelease(_ context.Context, id uuid.UUID) (Release, *Error) {
	rel, ok := t.store.releases[id]
	if !ok {
		return Release{}, ErrNotFound()
	}
	return cloneRelease(rel), nil
}

func (t memoryPlanningTx) LockReleaseForShare(ctx context.Context, id uuid.UUID) (Release, *Error) {
	return t.LoadRelease(ctx, id)
}

func (t memoryPlanningTx) ListReleasesReferencing(_ context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error) {
	return t.store.listReleasesReferencingLocked(tenantID, kind, refID), nil
}

func (t memoryPlanningTx) ListChildReleases(_ context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error) {
	return t.store.listChildReleasesLocked(tenantID, parentID), nil
}

func (s *MemoryPlanningStore) listReleasesReferencingLocked(tenantID uuid.UUID, kind string, refID uuid.UUID) []Release {
	out := make([]Release, 0)
	for _, rel := range s.releases {
		if rel.TenantID != tenantID {
			continue
		}
		for _, ref := range rel.Content {
			if ref.Kind == kind && ref.ID == refID {
				out = append(out, cloneRelease(rel))
				break
			}
		}
	}
	return out
}

func (s *MemoryPlanningStore) listChildReleasesLocked(tenantID, parentID uuid.UUID) []Release {
	out := make([]Release, 0)
	for _, rel := range s.releases {
		if rel.TenantID == tenantID && rel.ParentID != nil && *rel.ParentID == parentID {
			out = append(out, cloneRelease(rel))
		}
	}
	return out
}

// ListReleasesReferencing returns releases whose content references the given
// target.
func (s *MemoryPlanningStore) ListReleasesReferencing(_ context.Context, tenantID uuid.UUID, kind string, refID uuid.UUID) ([]Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listReleasesReferencingLocked(tenantID, kind, refID), nil
}

// ListChildReleases returns releases whose parent is parentID.
func (s *MemoryPlanningStore) ListChildReleases(_ context.Context, tenantID, parentID uuid.UUID) ([]Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listChildReleasesLocked(tenantID, parentID), nil
}

// ---- iterations ----

func (s *MemoryPlanningStore) CreateIteration(_ context.Context, iter Iteration, event PlanningEventSpec, validate PlanningValidateFunc) (Iteration, *Error) {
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
	if validate != nil {
		if aerr := validate(memoryPlanningTx{store: s}); aerr != nil {
			return Iteration{}, aerr
		}
	}
	stream := "iteration:" + iter.ID.String()
	seq := s.nextSeqLocked(iter.TenantID, PlanningSourceDemand, stream)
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
		if !MatchQueryText(filter.Q, iter.ID.String(), iter.Name) {
			continue
		}
		if !matchesFilterIDs(filter.IDs, iter.ID.String()) {
			continue
		}
		rows = append(rows, cloneIteration(iter))
	}
	rows = sortAndLimit(rows, func(i Iteration) string { return i.ID.String() }, filter.AfterID, filter.Limit)
	return rows, nil
}

func (s *MemoryPlanningStore) UpdateIteration(_ context.Context, iter Iteration, event PlanningEventSpec, expectedRev int64, replaceRequirements, scopeRequested bool, validate PlanningValidateFunc) (Iteration, *Error) {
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
	scopeChanged := !sameRecordScope(existing.RecordMeta, iter.ScopeKind, iter.WorkspaceID, iter.ProjectID, iter.ScopeKey)
	if (scopeRequested || scopeChanged) && existing.SyncedAt != nil {
		return Iteration{}, ErrInvalidField("scope", "scope change is locked after sync")
	}
	if validate != nil {
		if aerr := validate(memoryPlanningTx{store: s}); aerr != nil {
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "iteration:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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

func (s *MemoryPlanningStore) CreateRelease(_ context.Context, rel Release, event PlanningEventSpec, validate PlanningValidateFunc) (Release, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.releases[rel.ID]; exists {
		return Release{}, ErrInvalidField("id", "release already exists")
	}
	if validate != nil {
		if aerr := validate(memoryPlanningTx{store: s}); aerr != nil {
			return Release{}, aerr
		}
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
	seq := s.nextSeqLocked(rel.TenantID, PlanningSourceDemand, stream)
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
		if !MatchQueryText(filter.Q, rel.ID.String(), rel.Name, rel.Number) {
			continue
		}
		if !matchesFilterIDs(filter.IDs, rel.ID.String()) {
			continue
		}
		rows = append(rows, cloneRelease(rel))
	}
	rows = sortAndLimit(rows, func(r Release) string { return r.ID.String() }, filter.AfterID, filter.Limit)
	return rows, nil
}

func (s *MemoryPlanningStore) UpdateRelease(_ context.Context, rel Release, event PlanningEventSpec, expectedRev int64, replaceContent, scopeRequested bool, validate PlanningValidateFunc) (Release, *Error) {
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
	scopeChanged := !sameRecordScope(existing.RecordMeta, rel.ScopeKind, rel.WorkspaceID, rel.ProjectID, rel.ScopeKey)
	if (scopeRequested || scopeChanged) && existing.SyncedAt != nil {
		return Release{}, ErrInvalidField("scope", "scope change is locked after sync")
	}
	if validate != nil {
		if aerr := validate(memoryPlanningTx{store: s}); aerr != nil {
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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
	if to == ReleaseStatusClosed && existing.MustMerge {
		mb, ok := s.mergeBacks[existing.ID]
		if !ok || !mergeBackComplete(mb, existing.Main) {
			return Release{}, ErrMergeRequired("release must complete merge-back before closing")
		}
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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
	updated.SyncedAt = cloneTimePtrValue(existing.SyncedAt)
	updated.SyncEventID = nil
	stream := "release:" + updated.ID.String()
	seq := s.nextSeqLocked(updated.TenantID, PlanningSourceDemand, stream)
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
