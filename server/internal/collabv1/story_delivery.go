package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	maxStoryDescriptionBytes = 20000
	maxStoryCriteriaItems    = 200
	maxStoryCriterionBytes   = 4000
	maxStoryCustomBytes      = 65536
	maxStoryStateLinks       = 100
	maxStoryEvidenceBytes    = 4000
)

// WorkLinkRecord is one story association edge to an issue, iteration, or
// release. Exactly one of IssueID, IterationID, ReleaseID is non-empty.
type WorkLinkRecord struct {
	ID          string
	Scope       Scope
	StoryID     string
	IssueID     string
	IterationID string
	ReleaseID   string
	Primary     bool
	Rev         int64
	CreatedBy   string
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (l WorkLinkRecord) clone() WorkLinkRecord { return l }

// EvidenceRecord is one explicit evidence link pinned to a story.
type EvidenceRecord struct {
	ID           string
	Scope        Scope
	StoryID      string
	LinkID       string
	IssueID      string
	RunID        string
	PRID         string
	TestRef      string
	DeliveryNote string
	DedupeKey    string
	Rev          int64
	CreatedBy    string
	UpdatedBy    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

func (e EvidenceRecord) clone() EvidenceRecord { return e }

// StoryEvidenceInput is one explicit evidence payload submitted through the
// story links endpoint.
type StoryEvidenceInput struct {
	IssueID      string
	RunID        string
	PRID         string
	TestRef      string
	DeliveryNote string
}

// StoryLinkMutation atomically updates story links and/or appends evidence.
type StoryLinkMutation struct {
	SetIssue     bool
	IssueID      string
	Primary      bool
	SetIteration bool
	IterationID  string
	SetRelease   bool
	ReleaseID    string
	Evidence     *StoryEvidenceInput
}

// StoryDispatchMutation atomically persists dispatch metadata and issue links.
type StoryDispatchMutation struct {
	AssigneeType   string
	AssigneeID     string
	Stage          string
	PrimaryIssueID string
	SubIssueIDs    []string
	DispatchedBy   string
	DispatchedAt   time.Time
}

// StoryPrimaryEdgeLocker locks a story mutation boundary and returns the
// story's current primary issue id (empty when the story has no primary work
// link). Legacy generate_issue uses it inside the dispatch transaction so it
// never creates a second primary issue or overwrites an existing primary edge.
type StoryPrimaryEdgeLocker interface {
	LockStoryPrimaryEdge(ctx context.Context, tenantID, storyID string, expectedRev int64) (string, *Error)
}

// StoryDeliveryStore is the persistence boundary for story CRUD, links,
// dispatch, and evidence.
type StoryDeliveryStore interface {
	StoryStore
	Update(ctx context.Context, tenantID, id string, expectedRev int64, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (StoryRecord, *Error)
	ApplyLinks(ctx context.Context, tenantID, storyID string, expectedRev int64, mutation StoryLinkMutation, actor string, now time.Time) (StoryRecord, *Error)
	ApplyDispatch(ctx context.Context, tenantID, storyID string, expectedRev int64, mutation StoryDispatchMutation, actor string, now time.Time) (StoryRecord, *Error)
	ListLinks(ctx context.Context, tenantID, storyID string) ([]WorkLinkRecord, *Error)
	ListEvidence(ctx context.Context, tenantID, storyID string) ([]EvidenceRecord, *Error)
}

// StoryDispatchView is the dispatch projection returned on story responses.
type StoryDispatchView struct {
	AssigneeType *string `json:"assignee_type"`
	AssigneeID   *string `json:"assignee_id"`
	Stage        string  `json:"stage"`
	DispatchedBy *string `json:"dispatched_by"`
	DispatchedAt *string `json:"dispatched_at"`
}

// WorkLinkView is the API representation of one story link.
type WorkLinkView struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	IssueID     *string `json:"issue_id,omitempty"`
	IterationID *string `json:"iteration_id,omitempty"`
	ReleaseID   *string `json:"release_id,omitempty"`
	Primary     bool    `json:"primary"`
	Rev         int64   `json:"rev"`
	Unavailable bool    `json:"unavailable"`
	TargetTitle string  `json:"target_title,omitempty"`
	TargetState string  `json:"target_state,omitempty"`
	IssueNumber int     `json:"issue_number,omitempty"`
	CreatedBy   string  `json:"created_by"`
	UpdatedBy   string  `json:"updated_by"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// EvidenceView is one evidence item, either explicit or resolved from the
// linked execution issues.
type EvidenceView struct {
	ID           string  `json:"id"`
	Source       string  `json:"source"`
	Kind         string  `json:"kind"`
	IssueID      *string `json:"issue_id,omitempty"`
	RunID        *string `json:"run_id,omitempty"`
	PRID         *string `json:"pr_id,omitempty"`
	TestRef      string  `json:"test_ref,omitempty"`
	DeliveryNote string  `json:"delivery_note,omitempty"`
	Status       string  `json:"status,omitempty"`
	Title        string  `json:"title,omitempty"`
	URL          string  `json:"url,omitempty"`
	Unavailable  bool    `json:"unavailable,omitempty"`
	CreatedAt    string  `json:"created_at,omitempty"`
}

// StoryTraceView is the bidirectional trace projection embedded in story
// detail responses.
type StoryTraceView struct {
	RequirementID    string   `json:"requirement_id"`
	RequirementTitle string   `json:"requirement_title,omitempty"`
	BaselineID       string   `json:"baseline_id"`
	EpicID           string   `json:"epic_id"`
	SolutionRefs     []string `json:"solution_refs"`
	Iteration        *string  `json:"iteration"`
	Release          *string  `json:"release"`
	Issues           []string `json:"issues"`
	Runs             []string `json:"runs"`
	PullRequests     []string `json:"pull_requests"`
	EvidenceIDs      []string `json:"evidence_ids"`
}

func normalizeStoryType(raw string, allowEmpty bool) (string, *Error) {
	typ := strings.TrimSpace(raw)
	if typ == "" && allowEmpty {
		return StoryTypeUser, nil
	}
	if typ != StoryTypeUser && typ != StoryTypeEnabler {
		return "", ErrInvalidField("type", "type must be user_story or enabler_story")
	}
	return typ, nil
}

func normalizeStoryState(raw string, allowEmpty bool) (string, *Error) {
	state := strings.TrimSpace(raw)
	if state == "" && allowEmpty {
		return EpicStateDraft, nil
	}
	if !configSlugRe.MatchString(state) {
		return "", ErrInvalidField("state", "state must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	return state, nil
}

func normalizeStoryDescription(raw string, allowEmpty bool) (string, *Error) {
	if !allowEmpty && strings.TrimSpace(raw) == "" {
		return "", nil
	}
	if len(raw) > maxStoryDescriptionBytes {
		return "", ErrInvalidField("description", "description must be at most 20000 characters")
	}
	return raw, nil
}

func normalizeStoryCriteria(raw []string) ([]string, *Error) {
	if len(raw) > maxStoryCriteriaItems {
		return nil, ErrInvalidField("criteria", "criteria must contain at most 200 items")
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		value := strings.TrimSpace(item)
		if value == "" {
			return nil, ErrInvalidField("criteria", "criteria entries must be non-empty strings")
		}
		if len(value) > maxStoryCriterionBytes {
			return nil, ErrInvalidField("criteria", "criteria entries must be at most 4000 characters")
		}
		out = append(out, value)
	}
	return out, nil
}

func normalizeStoryCustom(raw map[string]any) (map[string]any, *Error) {
	if raw == nil {
		return map[string]any{}, nil
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		key := strings.TrimSpace(k)
		if key == "" || len(key) > 128 {
			return nil, ErrInvalidField("custom", "custom field keys must be non-empty and at most 128 characters")
		}
		out[key] = v
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, ErrInvalidField("custom", "custom must be a JSON object")
	}
	if len(encoded) > maxStoryCustomBytes {
		return nil, ErrInvalidField("custom", "custom must be at most 64 KB")
	}
	return out, nil
}

func normalizeStoryStateLinkage(raw map[string]string) (map[string]string, *Error) {
	if raw == nil {
		return map[string]string{}, nil
	}
	if len(raw) > maxStoryStateLinks {
		return nil, ErrInvalidField("state_linkage", "state_linkage must contain at most 100 entries")
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		storyState := strings.TrimSpace(k)
		epicState := strings.TrimSpace(v)
		if !configSlugRe.MatchString(storyState) || !configSlugRe.MatchString(epicState) {
			return nil, ErrInvalidField("state_linkage", "state_linkage keys and values must match ^[a-z][a-z0-9_-]{0,63}$")
		}
		out[storyState] = epicState
	}
	return out, nil
}

func storyLinkedEpicState(rec StoryRecord) string {
	if len(rec.StateLinkage) == 0 {
		return ""
	}
	return strings.TrimSpace(rec.StateLinkage[rec.State])
}

func normalizeStoryEvidenceInput(in StoryEvidenceInput) (StoryEvidenceInput, *Error) {
	in.IssueID = strings.TrimSpace(in.IssueID)
	in.RunID = strings.TrimSpace(in.RunID)
	in.PRID = strings.TrimSpace(in.PRID)
	in.TestRef = strings.TrimSpace(in.TestRef)
	in.DeliveryNote = strings.TrimSpace(in.DeliveryNote)
	for field, id := range map[string]string{"evidence.issue": in.IssueID, "evidence.run": in.RunID, "evidence.pr": in.PRID} {
		if id != "" && (!ValidUUID(id) || strings.ToLower(id) != id) {
			return StoryEvidenceInput{}, ErrInvalidField(field, field+" must be a canonical UUID")
		}
	}
	if len(in.TestRef) > maxStoryEvidenceBytes || len(in.DeliveryNote) > maxStoryEvidenceBytes {
		return StoryEvidenceInput{}, ErrInvalidField("evidence", "evidence text must be at most 4000 characters")
	}
	if in.IssueID == "" && in.RunID == "" && in.PRID == "" && in.TestRef == "" && in.DeliveryNote == "" {
		return StoryEvidenceInput{}, ErrInvalidField("evidence", "evidence must carry at least one issue, run, pr, test, or delivery reference")
	}
	return in, nil
}

func evidenceDedupeKey(in StoryEvidenceInput) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{in.IssueID, in.RunID, in.PRID, in.TestRef, in.DeliveryNote}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func storyEvidenceRecordToView(rec EvidenceRecord) EvidenceView {
	view := EvidenceView{
		ID: rec.ID, Source: "explicit", Kind: "explicit",
		TestRef: rec.TestRef, DeliveryNote: rec.DeliveryNote,
		CreatedAt: formatTime(rec.CreatedAt),
	}
	switch {
	case rec.RunID != "":
		view.Kind = "run"
		v := rec.RunID
		view.RunID = &v
	case rec.PRID != "":
		view.Kind = "pr"
		v := rec.PRID
		view.PRID = &v
	case rec.TestRef != "":
		view.Kind = "test"
	case rec.DeliveryNote != "":
		view.Kind = "delivery"
	}
	if rec.IssueID != "" {
		v := rec.IssueID
		view.IssueID = &v
	}
	return view
}

func storyLinkRecordToView(rec WorkLinkRecord) WorkLinkView {
	view := WorkLinkView{
		ID: rec.ID, Primary: rec.Primary, Rev: rec.Rev,
		CreatedBy: rec.CreatedBy, UpdatedBy: rec.UpdatedBy,
		CreatedAt: formatTime(rec.CreatedAt), UpdatedAt: formatTime(rec.UpdatedAt),
	}
	switch {
	case rec.IssueID != "":
		view.Kind = "issue"
		v := rec.IssueID
		view.IssueID = &v
	case rec.IterationID != "":
		view.Kind = "iteration"
		v := rec.IterationID
		view.IterationID = &v
	case rec.ReleaseID != "":
		view.Kind = "release"
		v := rec.ReleaseID
		view.ReleaseID = &v
	}
	return view
}

func sortWorkLinkRecords(records []WorkLinkRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].CreatedAt.Before(records[j].CreatedAt)
		}
		return records[i].ID < records[j].ID
	})
}

func sortEvidenceRecords(records []EvidenceRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		if !records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].CreatedAt.Before(records[j].CreatedAt)
		}
		return records[i].ID < records[j].ID
	})
}

// ---- in-memory story delivery operations ----

func (s *MemoryStoryStore) applyEpicState(epicID, tenantID, state, actor string, now time.Time) {
	if state == "" || s.epics == nil {
		return
	}
	s.epics.applyStateProjection(epicID, tenantID, state, actor, now)
}

func (s *MemoryEpicStore) applyStateProjection(epicID, tenantID, state, actor string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[epicID]
	if !ok || current.Scope.TenantID != tenantID || current.Archived() || current.State == state {
		return
	}
	current.State = state
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	s.records[epicID] = cloneEpicRecord(current)
}

// checkEpicForStory verifies the parent epic without holding the story lock,
// preserving the epic -> story lock order used by MemoryEpicStore.
func (s *MemoryStoryStore) checkEpicForStory(tenantID, epicID string) *Error {
	if s.epics == nil {
		return nil
	}
	s.epics.mu.RLock()
	epic, ok := s.epics.records[epicID]
	s.epics.mu.RUnlock()
	if !ok || epic.Scope.TenantID != tenantID {
		return withEpicNotFoundField(ErrNotFound())
	}
	if epic.Archived() {
		return epicArchivedError()
	}
	return nil
}

// epicForStory snapshots the story's parent epic and validates it before the
// caller takes the story mutex.
func (s *MemoryStoryStore) epicForStory(tenantID, id string) (string, *Error) {
	s.mu.RLock()
	rec, ok := s.records[id]
	s.mu.RUnlock()
	if !ok || rec.Scope.TenantID != tenantID {
		return "", ErrNotFound()
	}
	if epicErr := s.checkEpicForStory(tenantID, rec.EpicID); epicErr != nil {
		return "", epicErr
	}
	return rec.EpicID, nil
}

// SetSyncStore wires the execution projection store so in-memory story link,
// progress, and archive writes keep the local story_ids/progress fields of
// linked iteration and release projections current.
func (s *MemoryStoryStore) SetSyncStore(syncStore *MemorySyncStore) {
	s.mu.Lock()
	s.syncStore = syncStore
	s.mu.Unlock()
}

func (s *MemoryStoryStore) linkedTargetSetsLocked(tenantID, storyID string) (map[string]struct{}, map[string]struct{}) {
	iterSet := map[string]struct{}{}
	relSet := map[string]struct{}{}
	for _, link := range s.links {
		if link.Scope.TenantID != tenantID || link.StoryID != storyID {
			continue
		}
		if link.IterationID != "" {
			iterSet[link.IterationID] = struct{}{}
		}
		if link.ReleaseID != "" {
			relSet[link.ReleaseID] = struct{}{}
		}
	}
	return iterSet, relSet
}

func (s *MemoryStoryStore) localStoryDataLocked(tenantID, kind, targetID string) ([]string, int, int) {
	ids := []string{}
	total, done := 0, 0
	for _, link := range s.links {
		if link.Scope.TenantID != tenantID || link.StoryID == "" {
			continue
		}
		if (kind == "iteration" && link.IterationID != targetID) || (kind == "release" && link.ReleaseID != targetID) {
			continue
		}
		rec, ok := s.records[link.StoryID]
		if !ok || rec.Archived() {
			continue
		}
		ids = append(ids, link.StoryID)
		total++
		if rec.Progress >= 100 {
			done++
		}
	}
	sort.Strings(ids)
	return ids, total, done
}

func (s *MemoryStoryStore) refreshLocalTargetsLocked(tenantID string, iterSet, relSet map[string]struct{}) {
	if s.syncStore == nil {
		return
	}
	tenant, err := uuid.Parse(tenantID)
	if err != nil {
		return
	}
	for id := range iterSet {
		ids, total, done := s.localStoryDataLocked(tenantID, "iteration", id)
		s.syncStore.setIterationLocalStoryData(tenant, id, ids, total, done)
	}
	for id := range relSet {
		ids, total, done := s.localStoryDataLocked(tenantID, "release", id)
		s.syncStore.setReleaseLocalStoryData(tenant, id, ids, total, done)
	}
}

func (s *MemoryStoryStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error) {
	if _, epicErr := s.epicForStory(tenantID, id); epicErr != nil {
		return StoryRecord{}, epicErr
	}
	s.mu.Lock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		s.mu.Unlock()
		return StoryRecord{}, ErrNotFound()
	}
	if current.Archived() {
		s.mu.Unlock()
		return StoryRecord{}, ErrInvalidEdge("story is archived")
	}
	if current.Rev != expectedRev {
		s.mu.Unlock()
		return StoryRecord{}, ErrRevConflict("")
	}
	iterSet, relSet := s.linkedTargetSetsLocked(tenantID, id)
	prevState := current.State
	current.Title = rec.Title
	current.Description = rec.Description
	current.Type = rec.Type
	current.State = rec.State
	current.OwnerType = rec.OwnerType
	current.OwnerID = rec.OwnerID
	current.Followers = append([]string{}, rec.Followers...)
	current.SolutionRefs = append([]string{}, rec.SolutionRefs...)
	current.Criteria = append([]string{}, rec.Criteria...)
	current.Custom = cloneAnyMap(rec.Custom)
	current.StateLinkage = cloneStringMap(rec.StateLinkage)
	current.Progress = rec.Progress
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	current = cloneStoryRecord(current)
	s.records[id] = current
	s.refreshLocalTargetsLocked(tenantID, iterSet, relSet)
	out := cloneStoryRecord(current)
	s.mu.Unlock()
	if prevState != current.State {
		if sync := s.currentSplitSync(); sync != nil {
			if err := sync.StoryChanged(ctx, out, "", actor, now); err != nil {
				return StoryRecord{}, err
			}
		}
	}
	return out, nil
}

func (s *MemoryStoryStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (StoryRecord, *Error) {
	if _, epicErr := s.epicForStory(tenantID, id); epicErr != nil {
		return StoryRecord{}, epicErr
	}
	s.mu.Lock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		s.mu.Unlock()
		return StoryRecord{}, ErrNotFound()
	}
	if current.Archived() {
		s.mu.Unlock()
		return StoryRecord{}, ErrInvalidEdge("story is already archived")
	}
	if current.Rev != expectedRev {
		s.mu.Unlock()
		return StoryRecord{}, ErrRevConflict("")
	}
	iterSet, relSet := s.linkedTargetSetsLocked(tenantID, id)
	at := now.UTC()
	current.ArchivedAt = &at
	current.ArchivedBy = actor
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = at
	current = cloneStoryRecord(current)
	s.records[id] = current
	s.refreshLocalTargetsLocked(tenantID, iterSet, relSet)
	out := cloneStoryRecord(current)
	s.mu.Unlock()
	if sync := s.currentSplitSync(); sync != nil {
		if err := sync.StoryChanged(ctx, out, "", actor, now); err != nil {
			return StoryRecord{}, err
		}
	}
	return out, nil
}

func (s *MemoryStoryStore) ApplyLinks(_ context.Context, tenantID, storyID string, expectedRev int64, mutation StoryLinkMutation, actor string, now time.Time) (StoryRecord, *Error) {
	if _, epicErr := s.epicForStory(tenantID, storyID); epicErr != nil {
		return StoryRecord{}, epicErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	current, ok := s.records[storyID]
	if !ok || current.Scope.TenantID != tenantID {
		return StoryRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return StoryRecord{}, ErrInvalidEdge("story is archived")
	}
	if current.Rev != expectedRev {
		return StoryRecord{}, ErrRevConflict("")
	}
	if s.links == nil {
		s.links = map[string]WorkLinkRecord{}
	}
	if s.evidence == nil {
		s.evidence = map[string]EvidenceRecord{}
	}
	oldIters, oldRels := s.linkedTargetSetsLocked(tenantID, storyID)
	if mutation.SetIssue {
		if mutation.IssueID == "" {
			for id, link := range s.links {
				if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID != "" {
					delete(s.links, id)
				}
			}
		} else {
			if mutation.Primary {
				for id, link := range s.links {
					if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID != "" && link.Primary {
						link.Primary = false
						link.Rev++
						link.UpdatedBy = actor
						link.UpdatedAt = now.UTC()
						s.links[id] = link
					}
				}
			}
			found := false
			for id, link := range s.links {
				if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID == mutation.IssueID {
					link.Primary = mutation.Primary
					link.Rev++
					link.UpdatedBy = actor
					link.UpdatedAt = now.UTC()
					s.links[id] = link
					found = true
					break
				}
			}
			if !found {
				id := uuid.NewString()
				s.links[id] = WorkLinkRecord{
					ID: id, Scope: current.Scope, StoryID: storyID, IssueID: mutation.IssueID, Primary: mutation.Primary,
					Rev: 1, CreatedBy: actor, UpdatedBy: actor, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
				}
			}
		}
	}
	if mutation.SetIteration {
		for id, link := range s.links {
			if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IterationID != "" {
				delete(s.links, id)
			}
		}
		if mutation.IterationID != "" {
			id := uuid.NewString()
			s.links[id] = WorkLinkRecord{
				ID: id, Scope: current.Scope, StoryID: storyID, IterationID: mutation.IterationID,
				Rev: 1, CreatedBy: actor, UpdatedBy: actor, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
			}
		}
	}
	if mutation.SetRelease {
		for id, link := range s.links {
			if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.ReleaseID != "" {
				delete(s.links, id)
			}
		}
		if mutation.ReleaseID != "" {
			id := uuid.NewString()
			s.links[id] = WorkLinkRecord{
				ID: id, Scope: current.Scope, StoryID: storyID, ReleaseID: mutation.ReleaseID,
				Rev: 1, CreatedBy: actor, UpdatedBy: actor, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
			}
		}
	}
	if mutation.Evidence != nil {
		ev := *mutation.Evidence
		dedupe := evidenceDedupeKey(ev)
		linkID := ""
		if ev.IssueID != "" {
			for _, link := range s.links {
				if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID == ev.IssueID {
					linkID = link.ID
					break
				}
			}
		}
		found := false
		for id, existing := range s.evidence {
			if existing.StoryID == storyID && existing.Scope.TenantID == tenantID && existing.DedupeKey == dedupe {
				existing.LinkID = linkID
				existing.IssueID = ev.IssueID
				existing.RunID = ev.RunID
				existing.PRID = ev.PRID
				existing.TestRef = ev.TestRef
				existing.DeliveryNote = ev.DeliveryNote
				existing.Rev++
				existing.UpdatedBy = actor
				existing.UpdatedAt = now.UTC()
				s.evidence[id] = existing
				found = true
				break
			}
		}
		if !found {
			id := uuid.NewString()
			s.evidence[id] = EvidenceRecord{
				ID: id, Scope: current.Scope, StoryID: storyID, LinkID: linkID,
				IssueID: ev.IssueID, RunID: ev.RunID, PRID: ev.PRID, TestRef: ev.TestRef, DeliveryNote: ev.DeliveryNote,
				DedupeKey: dedupe, Rev: 1, CreatedBy: actor, UpdatedBy: actor, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
			}
		}
	}
	newIters, newRels := s.linkedTargetSetsLocked(tenantID, storyID)
	for id := range newIters {
		oldIters[id] = struct{}{}
	}
	for id := range newRels {
		oldRels[id] = struct{}{}
	}
	s.refreshLocalTargetsLocked(tenantID, oldIters, oldRels)
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	current = cloneStoryRecord(current)
	s.records[storyID] = current
	return cloneStoryRecord(current), nil
}

func (s *MemoryStoryStore) LockStoryPrimaryEdge(_ context.Context, tenantID, storyID string, expectedRev int64) (string, *Error) {
	if _, epicErr := s.epicForStory(tenantID, storyID); epicErr != nil {
		return "", epicErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[storyID]
	if !ok || current.Scope.TenantID != tenantID {
		return "", ErrNotFound()
	}
	if current.Archived() {
		return "", ErrInvalidEdge("story is archived")
	}
	if expectedRev > 0 && current.Rev != expectedRev {
		return "", ErrRevConflict("")
	}
	primary := ""
	count := 0
	for _, link := range s.links {
		if link.StoryID != storyID || link.Scope.TenantID != tenantID || link.IssueID == "" || !link.Primary {
			continue
		}
		count++
		if primary == "" || link.IssueID < primary {
			primary = link.IssueID
		}
	}
	if count > 1 {
		return "", ErrInvalidEdge("story has more than one primary issue")
	}
	return primary, nil
}

func (s *MemoryStoryStore) ApplyDispatch(_ context.Context, tenantID, storyID string, expectedRev int64, mutation StoryDispatchMutation, actor string, now time.Time) (StoryRecord, *Error) {
	if _, epicErr := s.epicForStory(tenantID, storyID); epicErr != nil {
		return StoryRecord{}, epicErr
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	current, ok := s.records[storyID]
	if !ok || current.Scope.TenantID != tenantID {
		return StoryRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return StoryRecord{}, ErrInvalidEdge("story is archived")
	}
	if current.Rev != expectedRev {
		return StoryRecord{}, ErrRevConflict("")
	}
	if s.links == nil {
		s.links = map[string]WorkLinkRecord{}
	}
	upsertIssue := func(issueID string, primary bool) {
		if issueID == "" {
			return
		}
		if primary {
			for id, link := range s.links {
				if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID != "" && link.IssueID != issueID && link.Primary {
					link.Primary = false
					link.Rev++
					link.UpdatedBy = actor
					link.UpdatedAt = now.UTC()
					s.links[id] = link
				}
			}
		}
		for id, link := range s.links {
			if link.StoryID == storyID && link.Scope.TenantID == tenantID && link.IssueID == issueID {
				link.Primary = primary
				link.Rev++
				link.UpdatedBy = actor
				link.UpdatedAt = now.UTC()
				s.links[id] = link
				return
			}
		}
		id := uuid.NewString()
		s.links[id] = WorkLinkRecord{
			ID: id, Scope: current.Scope, StoryID: storyID, IssueID: issueID, Primary: primary,
			Rev: 1, CreatedBy: actor, UpdatedBy: actor, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
		}
	}
	for _, subID := range mutation.SubIssueIDs {
		upsertIssue(subID, false)
	}
	if mutation.PrimaryIssueID != "" {
		upsertIssue(mutation.PrimaryIssueID, true)
	}
	current.DispatchAssigneeType = mutation.AssigneeType
	current.DispatchAssigneeID = mutation.AssigneeID
	current.DispatchStage = mutation.Stage
	current.DispatchedBy = mutation.DispatchedBy
	at := mutation.DispatchedAt
	if at.IsZero() {
		at = now.UTC()
	}
	current.DispatchedAt = &at
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	current = cloneStoryRecord(current)
	s.records[storyID] = current
	return cloneStoryRecord(current), nil
}

func (s *MemoryStoryStore) ListIssueLinks(_ context.Context, tenantID, issueID string) ([]WorkLinkRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []WorkLinkRecord{}
	for _, link := range s.links {
		if link.Scope.TenantID == tenantID && link.IssueID == issueID {
			out = append(out, link.clone())
		}
	}
	sortWorkLinkRecords(out)
	return out, nil
}

func (s *MemoryStoryStore) ListLinks(_ context.Context, tenantID, storyID string) ([]WorkLinkRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []WorkLinkRecord{}
	for _, link := range s.links {
		if link.Scope.TenantID == tenantID && link.StoryID == storyID {
			out = append(out, link.clone())
		}
	}
	sortWorkLinkRecords(out)
	return out, nil
}

func (s *MemoryStoryStore) ListEvidence(_ context.Context, tenantID, storyID string) ([]EvidenceRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []EvidenceRecord{}
	for _, ev := range s.evidence {
		if ev.Scope.TenantID == tenantID && ev.StoryID == storyID {
			out = append(out, ev.clone())
		}
	}
	sortEvidenceRecords(out)
	return out, nil
}

func storyOwnerTypeLabel(typ string) (string, *Error) {
	switch typ {
	case "user", "agent":
		return typ, nil
	default:
		return "", ErrInvalidField("owner", "owner type must be user or agent")
	}
}

func storyArchivedError() *Error { return ErrInvalidEdge("story is archived") }

func dispatchStageError(raw string) (string, *Error) {
	stage := strings.TrimSpace(raw)
	if stage == "" {
		return "", nil
	}
	if !configStageRe.MatchString(stage) {
		return "", ErrInvalidField("stage", "stage must match ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$")
	}
	return stage, nil
}

func storyStateDirective(rec StoryRecord, prevState string) string {
	if rec.State == prevState {
		return ""
	}
	return storyLinkedEpicState(rec)
}
