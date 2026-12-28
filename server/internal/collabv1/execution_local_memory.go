package collabv1

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// SetPlanningMirror wires the in-memory planning store so merge-back records
// recorded through the execution side also satisfy the in-memory release close
// guard in unit tests.
func (s *MemorySyncStore) SetPlanningMirror(planning *MemoryPlanningStore) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.planning = planning
	s.mu.Unlock()
}

func (s *MemorySyncStore) GetExecutionIteration(_ context.Context, tenantID, id uuid.UUID) (IterationProjection, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.iterations[id]
	if !ok || proj.TenantID != tenantID {
		return IterationProjection{}, ErrNotFound()
	}
	return cloneIterationProjection(proj), nil
}

func (s *MemorySyncStore) GetExecutionRelease(_ context.Context, tenantID, id uuid.UUID) (ReleaseProjection, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.releases[id]
	if !ok || proj.TenantID != tenantID {
		return ReleaseProjection{}, ErrNotFound()
	}
	return cloneReleaseProjection(proj), nil
}

func (s *MemorySyncStore) GetReleaseMergeBack(_ context.Context, tenantID, releaseID uuid.UUID) (MergeBackRecord, bool, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.mergeBacks[releaseID]
	if !ok || rec.Scope.TenantID != tenantID.String() {
		return MergeBackRecord{}, false, nil
	}
	return rec, true, nil
}

func mergeBackViewMap(view MergeBackView) map[string]any {
	raw, err := json.Marshal(view)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (s *MemorySyncStore) RecordReleaseMergeBack(_ context.Context, in MergeBackWriteInput) (MergeBackRecord, *Error) {
	if s == nil {
		return MergeBackRecord{}, ErrInternal()
	}
	now := in.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	s.mu.Lock()
	proj, ok := s.releases[in.ReleaseID]
	if !ok || proj.TenantID != in.TenantID {
		s.mu.Unlock()
		return MergeBackRecord{}, ErrSyncUnavailable("release projection is unavailable; retry after sync")
	}
	if proj.ArchivedAt != nil {
		s.mu.Unlock()
		return MergeBackRecord{}, ErrInvalidEdge("release projection is archived")
	}
	if !releaseProjectionFresh(proj, in.ReleaseSourceVersion) {
		s.mu.Unlock()
		return MergeBackRecord{}, ErrSyncUnavailable("release projection is stale; retry after sync")
	}
	existing, exists := s.mergeBacks[in.ReleaseID]
	if exists && mergeBackStatusRank(in.Status) < mergeBackStatusRank(existing.Status) {
		s.mu.Unlock()
		return MergeBackRecord{}, ErrInvalidEdge("merge-back status cannot move backwards")
	}
	rec := MergeBackRecord{
		ID:        uuid.NewString(),
		Scope:     in.Scope,
		ReleaseID: in.ReleaseID.String(),
		Status:    in.Status,
		Source:    in.Source,
		Target:    in.Target,
		Commit:    cloneStringPtrValue(in.Commit),
		PR:        cloneStringPtrValue(in.PR),
		Proof:     cloneProofPtr(in.Proof),
		Actor:     in.Actor.String(),
		Rev:       1,
		UpdatedAt: now,
	}
	if exists {
		rec.ID = existing.ID
		rec.Rev = existing.Rev + 1
	}
	local := cloneJSONMap(proj.Local)
	local["merge_back"] = mergeBackViewMap(mergeBackViewFromRecord(rec))
	proj.Local = local
	s.releases[in.ReleaseID] = proj
	s.mergeBacks[in.ReleaseID] = rec
	planning := s.planning
	s.mu.Unlock()
	if planning != nil {
		planning.setReleaseMergeBackLocal(rec)
	}
	return rec, nil
}

func (s *MemorySyncStore) SetReleaseAcceptanceSummary(_ context.Context, tenantID, releaseID uuid.UUID, summary AcceptanceSummaryView) (AcceptanceSummaryView, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.releases[releaseID]
	if !ok || proj.TenantID != tenantID || proj.ArchivedAt != nil {
		return AcceptanceSummaryView{}, ErrNotFound()
	}
	local := cloneJSONMap(proj.Local)
	local["acceptance_summary"] = map[string]any{
		"result":     summary.Result,
		"round":      summary.Round,
		"updated_at": summary.UpdatedAt,
	}
	proj.Local = local
	s.releases[releaseID] = proj
	return summary, nil
}

func (s *MemorySyncStore) setIterationLocalStoryData(tenantID uuid.UUID, iterationID string, storyIDs []string, total, done int) {
	if s == nil {
		return
	}
	id, err := uuid.Parse(iterationID)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.iterations[id]
	if !ok || proj.TenantID != tenantID {
		return
	}
	local := cloneJSONMap(proj.Local)
	ids := make([]any, 0, len(storyIDs))
	for _, storyID := range storyIDs {
		ids = append(ids, storyID)
	}
	local["story_ids"] = ids
	local["progress"] = map[string]any{"total": total, "done": done}
	proj.Local = local
	s.iterations[id] = proj
}

func (s *MemorySyncStore) setReleaseLocalStoryData(tenantID uuid.UUID, releaseID string, storyIDs []string, total, done int) {
	if s == nil {
		return
	}
	id, err := uuid.Parse(releaseID)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.releases[id]
	if !ok || proj.TenantID != tenantID {
		return
	}
	local := cloneJSONMap(proj.Local)
	ids := make([]any, 0, len(storyIDs))
	for _, storyID := range storyIDs {
		ids = append(ids, storyID)
	}
	local["story_ids"] = ids
	local["progress"] = map[string]any{"total": total, "done": done}
	proj.Local = local
	s.releases[id] = proj
}
