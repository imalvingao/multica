package collabv1

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	EpicStateDraft = "draft"

	StaleReasonNonCurrentReference = "non_current_reference"

	maxEpicTitleBytes      = 4000
	maxSolutionNoBytes     = 100
	maxSolutionTagBytes    = 200
	maxSolutionReasonBytes = 4000
	maxStoryTitleBytes     = 4000
)

// EpicRecord is one epic pinned to a confirmed requirement baseline.
type EpicRecord struct {
	ID            string
	Scope         Scope
	Code          string
	Title         string
	State         string
	BaselineID    string
	RequirementID string
	OwnerID       string
	Followers     []string
	Progress      int
	Rev           int64
	CreatedBy     string
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	ArchivedAt    *time.Time
	ArchivedBy    string
}

func (e EpicRecord) Archived() bool { return e.ArchivedAt != nil }

func cloneEpicRecord(rec EpicRecord) EpicRecord {
	out := rec
	out.Followers = append([]string{}, rec.Followers...)
	if rec.ArchivedAt != nil {
		t := *rec.ArchivedAt
		out.ArchivedAt = &t
	}
	return out
}

// EpicView is the HTTP representation of an epic. RequirementTitle and the
// detail-only Solutions/Stories ID lists are filled by the service.
type EpicView struct {
	ID               string    `json:"id"`
	Scope            Scope     `json:"scope"`
	Rev              int64     `json:"rev"`
	Code             string    `json:"code"`
	Title            string    `json:"title"`
	State            string    `json:"state"`
	BaselineID       string    `json:"baseline_id"`
	Baseline         string    `json:"baseline"`
	RequirementID    string    `json:"requirement_id"`
	RequirementTitle string    `json:"requirement_title,omitempty"`
	OwnerID          *string   `json:"owner_id"`
	Owner            *string   `json:"owner"`
	Followers        []string  `json:"followers"`
	Progress         int       `json:"progress"`
	CreatedBy        string    `json:"created_by"`
	UpdatedBy        string    `json:"updated_by"`
	CreatedAt        string    `json:"created_at"`
	UpdatedAt        string    `json:"updated_at"`
	ArchivedAt       *string   `json:"archived_at,omitempty"`
	Solutions        *[]string `json:"solutions,omitempty"`
	Stories          *[]string `json:"stories,omitempty"`
}

func (e EpicRecord) View(requirementTitle string, solutions, stories []string, detail bool) EpicView {
	view := EpicView{
		ID: e.ID, Scope: e.Scope, Rev: e.Rev, Code: e.Code, Title: e.Title, State: e.State,
		BaselineID: e.BaselineID, Baseline: e.BaselineID, RequirementID: e.RequirementID,
		RequirementTitle: requirementTitle, Followers: append([]string{}, e.Followers...),
		Progress: e.Progress, CreatedBy: e.CreatedBy, UpdatedBy: e.UpdatedBy,
		CreatedAt: formatTime(e.CreatedAt), UpdatedAt: formatTime(e.UpdatedAt),
	}
	if len(view.Followers) == 0 {
		view.Followers = []string{}
	}
	if e.OwnerID != "" {
		owner := e.OwnerID
		view.OwnerID = &owner
		view.Owner = &owner
	}
	if e.ArchivedAt != nil {
		at := formatTime(*e.ArchivedAt)
		view.ArchivedAt = &at
	}
	if detail {
		solutionIDs := append([]string{}, solutions...)
		storyIDs := append([]string{}, stories...)
		view.Solutions = &solutionIDs
		view.Stories = &storyIDs
	}
	return view
}

func epicResourceMeta(rec EpicRecord) *ResourceMeta {
	state := rec.State
	if rec.Archived() {
		state = "archived"
	}
	return &ResourceMeta{ID: rec.ID, Kind: "epic", Subtype: "epic", Scope: rec.Scope, State: state, Rev: rec.Rev}
}

// EpicFilter narrows epic lists.
type EpicFilter struct {
	RequirementID  string
	BaselineID     string
	State          string
	OwnerID        string
	IncludeArchive bool
}

// EpicStore persists epics.
type EpicStore interface {
	Create(ctx context.Context, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error)
	GetByID(ctx context.Context, id string) (EpicRecord, *Error)
	Update(ctx context.Context, tenantID, id string, expectedRev int64, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (EpicRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter EpicFilter) ([]EpicRecord, *Error)
}

// SolutionRecord is one product or technical solution version of an epic.
type SolutionRecord struct {
	ID               string
	Scope            Scope
	EpicID           string
	Type             string
	No               string
	Tag              string
	Reason           string
	FileID           string
	Active           bool
	ActivatedBy      string
	ActivatedAt      *time.Time
	ActivationReason string
	Rev              int64
	CreatedBy        string
	UpdatedBy        string
	CreatedAt        time.Time
	UpdatedAt        time.Time
	ArchivedAt       *time.Time
	ArchivedBy       string
}

func (s SolutionRecord) Archived() bool { return s.ArchivedAt != nil }

func cloneSolutionRecord(rec SolutionRecord) SolutionRecord {
	out := rec
	if rec.ActivatedAt != nil {
		t := *rec.ActivatedAt
		out.ActivatedAt = &t
	}
	if rec.ArchivedAt != nil {
		t := *rec.ArchivedAt
		out.ArchivedAt = &t
	}
	return out
}

// SolutionView is the HTTP representation of a solution version. File
// metadata and stale-reference fields are filled by the service.
type SolutionView struct {
	ID               string          `json:"id"`
	Scope            Scope           `json:"scope"`
	Rev              int64           `json:"rev"`
	EpicID           string          `json:"epic_id"`
	Epic             string          `json:"epic"`
	Type             string          `json:"type"`
	No               string          `json:"no"`
	VersionNo        string          `json:"version_no"`
	Tag              string          `json:"tag"`
	Reason           string          `json:"reason"`
	File             *string         `json:"file"`
	FileID           *string         `json:"file_id"`
	FileName         *string         `json:"file_name"`
	FileContentType  *string         `json:"file_content_type,omitempty"`
	FileSize         *int64          `json:"file_size"`
	Active           bool            `json:"active"`
	IsActive         bool            `json:"is_active"`
	State            string          `json:"state"`
	Stale            bool            `json:"stale"`
	StaleReason      *string         `json:"stale_reason"`
	ActivatedBy      *string         `json:"activated_by,omitempty"`
	ActivatedAt      *string         `json:"activated_at,omitempty"`
	ActivationReason string          `json:"activation_reason,omitempty"`
	CreatedBy        string          `json:"created_by"`
	UpdatedBy        string          `json:"updated_by"`
	CreatedAt        string          `json:"created_at"`
	UpdatedAt        string          `json:"updated_at"`
	ArchivedAt       *string         `json:"archived_at,omitempty"`
	FileMeta         *AttachmentMeta `json:"-"`
}

// AttachmentMeta is the subset of attachment metadata exposed on a solution.
type AttachmentMeta struct {
	ID          string
	Filename    string
	ContentType string
	SizeBytes   int64
}

func (s SolutionRecord) View(file *AttachmentMeta, stale bool) SolutionView {
	view := SolutionView{
		ID: s.ID, Scope: s.Scope, Rev: s.Rev, EpicID: s.EpicID, Epic: s.EpicID,
		Type: s.Type, No: s.No, VersionNo: s.No, Tag: s.Tag, Reason: s.Reason,
		Active: s.Active, IsActive: s.Active, Stale: stale,
		ActivationReason: s.ActivationReason, CreatedBy: s.CreatedBy, UpdatedBy: s.UpdatedBy,
		CreatedAt: formatTime(s.CreatedAt), UpdatedAt: formatTime(s.UpdatedAt),
	}
	switch {
	case s.Archived():
		view.State = "archived"
	case s.Active:
		view.State = "active"
	default:
		view.State = "inactive"
	}
	if file != nil {
		fileID := file.ID
		if fileID == "" {
			fileID = s.FileID
		}
		view.File = &fileID
		view.FileID = &fileID
		name := file.Filename
		ct := file.ContentType
		size := file.SizeBytes
		view.FileName = &name
		view.FileContentType = &ct
		view.FileSize = &size
	}
	if stale {
		reason := StaleReasonNonCurrentReference
		view.StaleReason = &reason
	}
	if s.ActivatedBy != "" {
		by := s.ActivatedBy
		view.ActivatedBy = &by
	}
	if s.ActivatedAt != nil {
		at := formatTime(*s.ActivatedAt)
		view.ActivatedAt = &at
	}
	if s.ArchivedAt != nil {
		at := formatTime(*s.ArchivedAt)
		view.ArchivedAt = &at
	}
	return view
}

func solutionResourceMeta(rec SolutionRecord) *ResourceMeta {
	state := "inactive"
	if rec.Archived() {
		state = "archived"
	} else if rec.Active {
		state = "active"
	}
	return &ResourceMeta{ID: rec.ID, Kind: "solution", Subtype: "solution", Scope: rec.Scope, State: state, Rev: rec.Rev}
}

// SolutionFilter narrows solution version lists.
type SolutionFilter struct {
	EpicID         string
	Type           string
	IncludeArchive bool
}

// SolutionActivateInput switches the active version within one epic and type.
type SolutionActivateInput struct {
	TenantID    string
	SolutionID  string
	ExpectedRev int64
	Reason      string
	ActorID     string
	Now         time.Time
}

// SolutionActivateResult carries the newly active version and the versions
// that were deactivated in the same transaction.
type SolutionActivateResult struct {
	Solution    SolutionRecord
	Deactivated []SolutionRecord
}

// solutionIsDraft reports whether a solution version is still an unactivated
// draft: it is inactive and has never been activated (no activation metadata).
func solutionIsDraft(rec SolutionRecord) bool {
	return !rec.Active && rec.ActivatedAt == nil && rec.ActivatedBy == "" && rec.ActivationReason == ""
}

// SolutionStore persists solution versions.
type SolutionStore interface {
	Create(ctx context.Context, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error)
	GetByID(ctx context.Context, id string) (SolutionRecord, *Error)
	Update(ctx context.Context, tenantID, id string, expectedRev int64, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error)
	Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (SolutionRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter SolutionFilter) ([]SolutionRecord, *Error)
	Activate(ctx context.Context, in SolutionActivateInput) (SolutionActivateResult, *Error)
}

// StoryRecord is the read-core story projection used by epic related-story
// queries and solution stale-reference detection. Full story CRUD, links and
// evidence are owned by the story slice (T-09a).
type StoryRecord struct {
	ID                   string
	Scope                Scope
	EpicID               string
	Type                 string
	Title                string
	Description          string
	State                string
	OwnerType            string
	OwnerID              string
	Followers            []string
	SolutionRefs         []string
	Criteria             []string
	Custom               map[string]any
	StateLinkage         map[string]string
	BaselineID           string
	Progress             int
	DispatchAssigneeType string
	DispatchAssigneeID   string
	DispatchStage        string
	DispatchedBy         string
	DispatchedAt         *time.Time
	Rev                  int64
	CreatedBy            string
	UpdatedBy            string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	ArchivedAt           *time.Time
	ArchivedBy           string
}

func (s StoryRecord) Archived() bool { return s.ArchivedAt != nil }

func cloneStoryRecord(rec StoryRecord) StoryRecord {
	out := rec
	out.Followers = append([]string{}, rec.Followers...)
	out.SolutionRefs = append([]string{}, rec.SolutionRefs...)
	out.Criteria = append([]string{}, rec.Criteria...)
	out.Custom = cloneAnyMap(rec.Custom)
	out.StateLinkage = cloneStringMap(rec.StateLinkage)
	if rec.ArchivedAt != nil {
		t := *rec.ArchivedAt
		out.ArchivedAt = &t
	}
	if rec.DispatchedAt != nil {
		t := *rec.DispatchedAt
		out.DispatchedAt = &t
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// StoryView is the HTTP representation returned by the epic related-story
// query endpoint.
type StoryView struct {
	ID              string            `json:"id"`
	Scope           Scope             `json:"scope"`
	Rev             int64             `json:"rev"`
	Code            string            `json:"code"`
	EpicID          string            `json:"epic_id"`
	Epic            string            `json:"epic"`
	Type            string            `json:"type"`
	Title           string            `json:"title"`
	Description     string            `json:"description"`
	State           string            `json:"state"`
	OwnerType       *string           `json:"owner_type"`
	OwnerID         *string           `json:"owner_id"`
	Followers       []string          `json:"followers"`
	SolutionRefs    []string          `json:"solution_refs"`
	Criteria        []string          `json:"criteria"`
	Custom          map[string]any    `json:"custom"`
	StateLinkage    map[string]string `json:"state_linkage"`
	BaselineID      *string           `json:"baseline_id"`
	Stale           bool              `json:"stale"`
	StaleReason     *string           `json:"stale_reason"`
	Progress        int               `json:"progress"`
	Dispatch        StoryDispatchView `json:"dispatch"`
	ArchivedAt      *string           `json:"archived_at,omitempty"`
	Links           *[]WorkLinkView   `json:"links,omitempty"`
	Evidence        *[]EvidenceView   `json:"evidence,omitempty"`
	MissingEvidence *[]string         `json:"missing_evidence,omitempty"`
	Trace           *StoryTraceView   `json:"trace,omitempty"`
	CreatedBy       string            `json:"created_by"`
	UpdatedBy       string            `json:"updated_by"`
	CreatedAt       string            `json:"created_at"`
	UpdatedAt       string            `json:"updated_at"`
}

func storyCodeForID(id string) string {
	clean := strings.ToUpper(strings.ReplaceAll(id, "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "ST-" + clean
}

func (s StoryRecord) View(stale bool) StoryView {
	view := StoryView{
		ID: s.ID, Scope: s.Scope, Rev: s.Rev, Code: storyCodeForID(s.ID), EpicID: s.EpicID, Epic: s.EpicID,
		Type: s.Type, Title: s.Title, Description: s.Description, State: s.State,
		Followers: append([]string{}, s.Followers...), SolutionRefs: append([]string{}, s.SolutionRefs...),
		Criteria: append([]string{}, s.Criteria...), Custom: cloneAnyMap(s.Custom), StateLinkage: cloneStringMap(s.StateLinkage),
		Stale: stale, Progress: s.Progress, CreatedBy: s.CreatedBy, UpdatedBy: s.UpdatedBy,
		CreatedAt: formatTime(s.CreatedAt), UpdatedAt: formatTime(s.UpdatedAt),
		Dispatch: StoryDispatchView{
			Stage: s.DispatchStage,
		},
	}
	if len(view.Followers) == 0 {
		view.Followers = []string{}
	}
	if len(view.SolutionRefs) == 0 {
		view.SolutionRefs = []string{}
	}
	if view.Criteria == nil {
		view.Criteria = []string{}
	}
	if view.Custom == nil {
		view.Custom = map[string]any{}
	}
	if view.StateLinkage == nil {
		view.StateLinkage = map[string]string{}
	}
	if s.OwnerType != "" {
		t := s.OwnerType
		view.OwnerType = &t
	}
	if s.OwnerID != "" {
		id := s.OwnerID
		view.OwnerID = &id
	}
	if s.BaselineID != "" {
		id := s.BaselineID
		view.BaselineID = &id
	}
	if s.ArchivedAt != nil {
		at := formatTime(*s.ArchivedAt)
		view.ArchivedAt = &at
	}
	if s.DispatchAssigneeType != "" {
		v := s.DispatchAssigneeType
		view.Dispatch.AssigneeType = &v
	}
	if s.DispatchAssigneeID != "" {
		v := s.DispatchAssigneeID
		view.Dispatch.AssigneeID = &v
	}
	if s.DispatchedBy != "" {
		v := s.DispatchedBy
		view.Dispatch.DispatchedBy = &v
	}
	if s.DispatchedAt != nil {
		v := formatTime(*s.DispatchedAt)
		view.Dispatch.DispatchedAt = &v
	}
	if stale {
		reason := StaleReasonNonCurrentReference
		view.StaleReason = &reason
	}
	return view
}

// StoryFilter narrows story lists used by related queries and reverse lookup.
type StoryFilter struct {
	EpicID         string
	EpicIDs        []string
	RequirementID  string
	BaselineID     string
	SolutionRef    string
	Type           string
	State          string
	OwnerID        string
	IssueID        string
	RunID          string
	RunIssueID     string
	PRID           string
	PRIssueID      string
	IterationID    string
	ReleaseID      string
	IncludeArchive bool
}

// StoryStore persists the story read-core projection.
type StoryStore interface {
	Create(ctx context.Context, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error)
	GetByID(ctx context.Context, id string) (StoryRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter StoryFilter) ([]StoryRecord, *Error)
}

// ---- validation helpers ----

func normalizeEpicTitle(raw string) (string, *Error) {
	title := strings.TrimSpace(raw)
	if title == "" {
		return "", ErrInvalidField("title", "title is required")
	}
	if len(title) > maxEpicTitleBytes {
		return "", ErrInvalidField("title", "title must be at most 4000 characters")
	}
	return title, nil
}

func normalizeEpicState(raw string) (string, *Error) {
	state := strings.TrimSpace(raw)
	if state == "" {
		return EpicStateDraft, nil
	}
	if !configSlugRe.MatchString(state) {
		return "", ErrInvalidField("state", "state must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	return state, nil
}

func normalizeOwnerID(raw string) (string, *Error) {
	owner := strings.TrimSpace(raw)
	if owner == "" {
		return "", nil
	}
	if !ValidUUID(owner) || strings.ToLower(owner) != owner {
		return "", ErrInvalidField("owner", "owner must be a canonical UUID")
	}
	return owner, nil
}

func normalizeUUIDList(raw []string, field string) ([]string, *Error) {
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, entry := range raw {
		id := strings.TrimSpace(entry)
		if !ValidUUID(id) || strings.ToLower(id) != id {
			return nil, ErrInvalidField(field, "entries must be canonical UUIDs")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out, nil
}

func normalizeSolutionType(raw string) (string, *Error) {
	typ := strings.TrimSpace(raw)
	if typ != SolutionTypeProduct && typ != SolutionTypeTech {
		return "", ErrInvalidField("type", "type must be product or tech")
	}
	return typ, nil
}

func normalizeSolutionNo(raw string) (string, *Error) {
	no := strings.TrimSpace(raw)
	if no == "" {
		return "", ErrInvalidField("no", "no is required")
	}
	if len(no) > maxSolutionNoBytes {
		return "", ErrInvalidField("no", "no must be at most 100 characters")
	}
	return no, nil
}

func normalizeSolutionTag(raw string) (string, *Error) {
	tag := strings.TrimSpace(raw)
	if tag == "" {
		return "", ErrInvalidField("tag", "tag is required")
	}
	if len(tag) > maxSolutionTagBytes {
		return "", ErrInvalidField("tag", "tag must be at most 200 characters")
	}
	return tag, nil
}

func normalizeSolutionReason(raw string) (string, *Error) {
	reason := strings.TrimSpace(raw)
	if reason == "" {
		return "", ErrInvalidField("reason", "reason is required")
	}
	if len(reason) > maxSolutionReasonBytes {
		return "", ErrInvalidField("reason", "reason must be at most 4000 characters")
	}
	return reason, nil
}

func epicCodeForID(id string) string {
	clean := strings.ToUpper(strings.ReplaceAll(id, "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "EP-" + clean
}

// ---- memory stores ----

type MemoryEpicStore struct {
	mu        sync.RWMutex
	records   map[string]EpicRecord
	solutions SolutionStore
	stories   StoryStore
	stateSync SplitStateSync
}

func NewMemoryEpicStore() *MemoryEpicStore {
	return &MemoryEpicStore{records: map[string]EpicRecord{}}
}

// SetChildren optionally wires the solution and story stores consulted by the
// archive guard so in-memory archival enforces the same reference boundary as
// the PostgreSQL store. It is safe to leave nil for stores used only for
// unrelated tests.
func (s *MemoryEpicStore) SetChildren(solutions SolutionStore, stories StoryStore) {
	s.mu.Lock()
	s.solutions = solutions
	s.stories = stories
	s.mu.Unlock()
}

func (s *MemoryEpicStore) hasUnarchivedChildrenLocked(ctx context.Context, rec EpicRecord) (bool, *Error) {
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: rec.Scope.TenantID}
	if s.solutions != nil {
		sols, err := s.solutions.List(ctx, rec.Scope.TenantID, tenantScope, SolutionFilter{EpicID: rec.ID, IncludeArchive: false})
		if err != nil {
			return false, err
		}
		if len(sols) > 0 {
			return true, nil
		}
	}
	if s.stories != nil {
		stories, err := s.stories.List(ctx, rec.Scope.TenantID, tenantScope, StoryFilter{EpicID: rec.ID, IncludeArchive: false})
		if err != nil {
			return false, err
		}
		if len(stories) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryEpicStore) Create(ctx context.Context, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error) {
	s.mu.Lock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Scope.Validate() != nil {
		s.mu.Unlock()
		return EpicRecord{}, ErrInvalidField("scope", "valid scope is required")
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Code == "" {
		rec.Code = epicCodeForID(rec.ID)
	}
	for _, existing := range s.records {
		if existing.Scope.TenantID == rec.Scope.TenantID && existing.Code == rec.Code {
			s.mu.Unlock()
			return EpicRecord{}, ErrInvalidField("code", "epic code already exists")
		}
	}
	if rec.State == "" {
		rec.State = EpicStateDraft
	}
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	rec = cloneEpicRecord(rec)
	s.records[rec.ID] = rec
	sync := s.stateSync
	s.mu.Unlock()
	out := cloneEpicRecord(rec)
	if sync != nil {
		if err := sync.EpicChanged(ctx, out, "", actor, now); err != nil {
			return EpicRecord{}, err
		}
	}
	return out, nil
}

func (s *MemoryEpicStore) GetByID(_ context.Context, id string) (EpicRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return EpicRecord{}, ErrNotFound()
	}
	return cloneEpicRecord(rec), nil
}

func (s *MemoryEpicStore) Update(ctx context.Context, tenantID, id string, expectedRev int64, rec EpicRecord, actor string, now time.Time) (EpicRecord, *Error) {
	s.mu.Lock()
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		s.mu.Unlock()
		return EpicRecord{}, ErrNotFound()
	}
	if current.Archived() {
		s.mu.Unlock()
		return EpicRecord{}, ErrInvalidEdge("epic is archived")
	}
	if current.Rev != expectedRev {
		s.mu.Unlock()
		return EpicRecord{}, ErrRevConflict("")
	}
	prevState := current.State
	current.Title = rec.Title
	current.State = rec.State
	current.OwnerID = rec.OwnerID
	current.Followers = append([]string{}, rec.Followers...)
	current.Progress = rec.Progress
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	current = cloneEpicRecord(current)
	s.records[id] = current
	sync := s.stateSync
	s.mu.Unlock()
	out := cloneEpicRecord(current)
	// Direct epic state changes feed the requirement hop through the same
	// entry point as story-driven aggregation.
	if sync != nil && prevState != out.State {
		if err := sync.EpicChanged(ctx, out, "", actor, now); err != nil {
			return EpicRecord{}, err
		}
	}
	return out, nil
}

func (s *MemoryEpicStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (EpicRecord, *Error) {
	s.mu.Lock()
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		s.mu.Unlock()
		return EpicRecord{}, ErrNotFound()
	}
	if current.Archived() {
		s.mu.Unlock()
		return EpicRecord{}, ErrInvalidEdge("epic is already archived")
	}
	if current.Rev != expectedRev {
		s.mu.Unlock()
		return EpicRecord{}, ErrRevConflict("")
	}
	blocked, refErr := s.hasUnarchivedChildrenLocked(ctx, current)
	if refErr != nil {
		s.mu.Unlock()
		return EpicRecord{}, refErr
	}
	if blocked {
		s.mu.Unlock()
		return EpicRecord{}, ErrInvalidEdge("epic has associated solution versions or stories and cannot be archived")
	}
	at := now.UTC()
	current.ArchivedAt = &at
	current.ArchivedBy = actor
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = at
	current = cloneEpicRecord(current)
	s.records[id] = current
	sync := s.stateSync
	s.mu.Unlock()
	out := cloneEpicRecord(current)
	if sync != nil {
		if err := sync.EpicChanged(ctx, out, "", actor, now); err != nil {
			return EpicRecord{}, err
		}
	}
	return out, nil
}

func (s *MemoryEpicStore) List(_ context.Context, tenantID string, scope Scope, filter EpicFilter) ([]EpicRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]EpicRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !filter.IncludeArchive && rec.Archived() {
			continue
		}
		if filter.RequirementID != "" && rec.RequirementID != filter.RequirementID {
			continue
		}
		if filter.BaselineID != "" && rec.BaselineID != filter.BaselineID {
			continue
		}
		if filter.State != "" && rec.State != filter.State {
			continue
		}
		if filter.OwnerID != "" && rec.OwnerID != filter.OwnerID {
			continue
		}
		out = append(out, cloneEpicRecord(rec))
	}
	sortEpicRecords(out)
	return out, nil
}

func sortEpicRecords(records []EpicRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.ID > b.ID
	})
}

type MemorySolutionStore struct {
	mu      sync.RWMutex
	records map[string]SolutionRecord
	stories StoryStore
}

func NewMemorySolutionStore() *MemorySolutionStore {
	return &MemorySolutionStore{records: map[string]SolutionRecord{}}
}

// SetStories optionally wires the story store consulted by the archive guard
// so in-memory archival enforces the same reference boundary as PostgreSQL.
func (s *MemorySolutionStore) SetStories(stories StoryStore) {
	s.mu.Lock()
	s.stories = stories
	s.mu.Unlock()
}

func (s *MemorySolutionStore) hasUnarchivedStoryRefsLocked(ctx context.Context, rec SolutionRecord) (bool, *Error) {
	if s.stories == nil {
		return false, nil
	}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: rec.Scope.TenantID}
	stories, err := s.stories.List(ctx, rec.Scope.TenantID, tenantScope, StoryFilter{SolutionRef: rec.ID, IncludeArchive: false})
	if err != nil {
		return false, err
	}
	return len(stories) > 0, nil
}

func (s *MemorySolutionStore) uniqueNoLocked(tenantID, epicID, typ, no, excludeID string) bool {
	for _, rec := range s.records {
		if rec.ID == excludeID {
			continue
		}
		if rec.Scope.TenantID == tenantID && rec.EpicID == epicID && rec.Type == typ && rec.No == no {
			return false
		}
	}
	return true
}

func (s *MemorySolutionStore) Create(_ context.Context, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Scope.Validate() != nil {
		return SolutionRecord{}, ErrInvalidField("scope", "valid scope is required")
	}
	if !s.uniqueNoLocked(rec.Scope.TenantID, rec.EpicID, rec.Type, rec.No, "") {
		return SolutionRecord{}, ErrInvalidField("no", "version number already exists for this epic and type")
	}
	if rec.Active {
		for _, other := range s.records {
			if other.Scope.TenantID == rec.Scope.TenantID && other.EpicID == rec.EpicID && other.Type == rec.Type && other.Active && !other.Archived() {
				return SolutionRecord{}, ErrRevConflict("another solution version is already active for this epic and type")
			}
		}
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	rec = cloneSolutionRecord(rec)
	s.records[rec.ID] = rec
	return cloneSolutionRecord(rec), nil
}

func (s *MemorySolutionStore) GetByID(_ context.Context, id string) (SolutionRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return SolutionRecord{}, ErrNotFound()
	}
	return cloneSolutionRecord(rec), nil
}

func (s *MemorySolutionStore) Update(_ context.Context, tenantID, id string, expectedRev int64, rec SolutionRecord, actor string, now time.Time) (SolutionRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		return SolutionRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return SolutionRecord{}, ErrInvalidEdge("solution version is archived")
	}
	if current.Rev != expectedRev {
		return SolutionRecord{}, ErrRevConflict("")
	}
	if !s.uniqueNoLocked(current.Scope.TenantID, current.EpicID, current.Type, rec.No, current.ID) {
		return SolutionRecord{}, ErrInvalidField("no", "version number already exists for this epic and type")
	}
	current.No = rec.No
	current.Tag = rec.Tag
	current.Reason = rec.Reason
	current.FileID = rec.FileID
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	current = cloneSolutionRecord(current)
	s.records[id] = current
	return cloneSolutionRecord(current), nil
}

func (s *MemorySolutionStore) Archive(ctx context.Context, tenantID, id string, expectedRev int64, actor string, now time.Time) (SolutionRecord, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[id]
	if !ok || current.Scope.TenantID != tenantID {
		return SolutionRecord{}, ErrNotFound()
	}
	if current.Archived() {
		return SolutionRecord{}, ErrInvalidEdge("solution version is already archived")
	}
	if current.Rev != expectedRev {
		return SolutionRecord{}, ErrRevConflict("")
	}
	if !solutionIsDraft(current) {
		return SolutionRecord{}, ErrInvalidEdge("only unactivated draft solution versions can be archived")
	}
	referenced, refErr := s.hasUnarchivedStoryRefsLocked(ctx, current)
	if refErr != nil {
		return SolutionRecord{}, refErr
	}
	if referenced {
		return SolutionRecord{}, ErrInvalidEdge("solution version is referenced by stories and cannot be archived")
	}
	at := now.UTC()
	current.Active = false
	current.ArchivedAt = &at
	current.ArchivedBy = actor
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = at
	current = cloneSolutionRecord(current)
	s.records[id] = current
	return cloneSolutionRecord(current), nil
}

func (s *MemorySolutionStore) List(_ context.Context, tenantID string, scope Scope, filter SolutionFilter) ([]SolutionRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SolutionRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !filter.IncludeArchive && rec.Archived() {
			continue
		}
		if filter.EpicID != "" && rec.EpicID != filter.EpicID {
			continue
		}
		if filter.Type != "" && rec.Type != filter.Type {
			continue
		}
		out = append(out, cloneSolutionRecord(rec))
	}
	sortSolutionRecords(out)
	return out, nil
}

func sortSolutionRecords(records []SolutionRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.After(b.CreatedAt)
		}
		return a.ID > b.ID
	})
}

func (s *MemorySolutionStore) Activate(_ context.Context, in SolutionActivateInput) (SolutionActivateResult, *Error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target, ok := s.records[in.SolutionID]
	if !ok || target.Scope.TenantID != in.TenantID {
		return SolutionActivateResult{}, ErrNotFound()
	}
	if target.Archived() {
		return SolutionActivateResult{}, ErrInvalidEdge("archived solution version cannot be activated")
	}
	if target.Rev != in.ExpectedRev {
		return SolutionActivateResult{}, ErrRevConflict("")
	}
	now := in.Now.UTC()
	deactivated := make([]SolutionRecord, 0)
	for id, other := range s.records {
		if id == target.ID {
			continue
		}
		if other.Scope.TenantID != target.Scope.TenantID || other.EpicID != target.EpicID || other.Type != target.Type {
			continue
		}
		if !other.Active || other.Archived() {
			continue
		}
		other.Active = false
		other.Rev++
		other.UpdatedBy = in.ActorID
		other.UpdatedAt = now
		s.records[id] = other
		deactivated = append(deactivated, cloneSolutionRecord(other))
	}
	target.Active = true
	target.ActivatedBy = in.ActorID
	at := now
	target.ActivatedAt = &at
	target.ActivationReason = in.Reason
	target.Rev++
	target.UpdatedBy = in.ActorID
	target.UpdatedAt = now
	target = cloneSolutionRecord(target)
	s.records[target.ID] = target
	sortSolutionRecords(deactivated)
	return SolutionActivateResult{Solution: target, Deactivated: deactivated}, nil
}

type MemoryStoryStore struct {
	mu        sync.RWMutex
	records   map[string]StoryRecord
	links     map[string]WorkLinkRecord
	evidence  map[string]EvidenceRecord
	epics     *MemoryEpicStore
	syncStore *MemorySyncStore
	stateSync *MemorySplitSync
	clock     func() time.Time
}

func NewMemoryStoryStore() *MemoryStoryStore {
	return &MemoryStoryStore{
		records:  map[string]StoryRecord{},
		links:    map[string]WorkLinkRecord{},
		evidence: map[string]EvidenceRecord{},
	}
}

// SetEpics wires the parent epic store so in-memory story writes can apply
// the configured story→epic state projection under the same lock order as
// PostgreSQL writes.
func (s *MemoryStoryStore) SetEpics(epics *MemoryEpicStore) {
	s.mu.Lock()
	s.epics = epics
	if epics != nil && s.stateSync == nil {
		s.stateSync = NewMemorySplitSync(s, epics, nil, nil)
	}
	sync := s.stateSync
	s.mu.Unlock()
	if epics != nil && sync != nil {
		epics.mu.Lock()
		epics.stateSync = sync
		epics.mu.Unlock()
	}
}

// SetSplitSync overrides the memory state syncer (used by tests that need a
// policy reader, requirement store or injected progress store).
func (s *MemoryStoryStore) SetSplitSync(splitSync *MemorySplitSync) {
	s.mu.Lock()
	s.stateSync = splitSync
	epics := s.epics
	s.mu.Unlock()
	if epics != nil && splitSync != nil {
		epics.mu.Lock()
		epics.stateSync = splitSync
		epics.mu.Unlock()
	}
}

func (s *MemoryStoryStore) currentSplitSync() *MemorySplitSync {
	s.mu.RLock()
	sync := s.stateSync
	s.mu.RUnlock()
	return sync
}

func (s *MemoryStoryStore) Create(ctx context.Context, rec StoryRecord, actor string, now time.Time) (StoryRecord, *Error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if rec.Scope.Validate() != nil {
		return StoryRecord{}, ErrInvalidField("scope", "valid scope is required")
	}
	if epicErr := s.checkEpicForStory(rec.Scope.TenantID, rec.EpicID); epicErr != nil {
		return StoryRecord{}, epicErr
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	if rec.Type == "" {
		rec.Type = StoryTypeUser
	}
	if rec.State == "" {
		rec.State = EpicStateDraft
	}
	if rec.Followers == nil {
		rec.Followers = []string{}
	}
	if rec.SolutionRefs == nil {
		rec.SolutionRefs = []string{}
	}
	if rec.Criteria == nil {
		rec.Criteria = []string{}
	}
	if rec.Custom == nil {
		rec.Custom = map[string]any{}
	}
	if rec.StateLinkage == nil {
		rec.StateLinkage = map[string]string{}
	}
	rec.Rev = 1
	rec.CreatedBy = actor
	rec.UpdatedBy = actor
	rec.CreatedAt = now.UTC()
	rec.UpdatedAt = now.UTC()
	rec = cloneStoryRecord(rec)
	s.mu.Lock()
	s.records[rec.ID] = rec
	s.mu.Unlock()
	if sync := s.currentSplitSync(); sync != nil {
		if err := sync.StoryChanged(ctx, rec, "", actor, now); err != nil {
			return StoryRecord{}, err
		}
	}
	return cloneStoryRecord(rec), nil
}

func (s *MemoryStoryStore) GetByID(_ context.Context, id string) (StoryRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.records[id]
	if !ok {
		return StoryRecord{}, ErrNotFound()
	}
	return cloneStoryRecord(rec), nil
}

func (s *MemoryStoryStore) List(_ context.Context, tenantID string, scope Scope, filter StoryFilter) ([]StoryRecord, *Error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	epicSet := map[string]bool{}
	for _, id := range filter.EpicIDs {
		epicSet[id] = true
	}
	hasLink := func(storyID string, match func(WorkLinkRecord) bool) bool {
		for _, link := range s.links {
			if link.Scope.TenantID != tenantID || link.StoryID != storyID {
				continue
			}
			if match(link) {
				return true
			}
		}
		return false
	}
	hasEvidence := func(storyID string, match func(EvidenceRecord) bool) bool {
		for _, ev := range s.evidence {
			if ev.Scope.TenantID != tenantID || ev.StoryID != storyID {
				continue
			}
			if match(ev) {
				return true
			}
		}
		return false
	}
	matchesRelated := func(storyID string) bool {
		if filter.IssueID != "" {
			if !hasLink(storyID, func(l WorkLinkRecord) bool { return l.IssueID == filter.IssueID }) &&
				!hasEvidence(storyID, func(e EvidenceRecord) bool { return e.IssueID == filter.IssueID }) {
				return false
			}
		}
		if filter.IterationID != "" && !hasLink(storyID, func(l WorkLinkRecord) bool { return l.IterationID == filter.IterationID }) {
			return false
		}
		if filter.ReleaseID != "" && !hasLink(storyID, func(l WorkLinkRecord) bool { return l.ReleaseID == filter.ReleaseID }) {
			return false
		}
		if filter.RunID != "" || filter.RunIssueID != "" {
			matched := (filter.RunID != "" && hasEvidence(storyID, func(e EvidenceRecord) bool { return e.RunID == filter.RunID })) ||
				(filter.RunIssueID != "" && hasLink(storyID, func(l WorkLinkRecord) bool { return l.IssueID == filter.RunIssueID }))
			if !matched {
				return false
			}
		}
		if filter.PRID != "" || filter.PRIssueID != "" {
			matched := (filter.PRID != "" && hasEvidence(storyID, func(e EvidenceRecord) bool { return e.PRID == filter.PRID })) ||
				(filter.PRIssueID != "" && hasLink(storyID, func(l WorkLinkRecord) bool { return l.IssueID == filter.PRIssueID }))
			if !matched {
				return false
			}
		}
		return true
	}
	out := make([]StoryRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !filter.IncludeArchive && rec.Archived() {
			continue
		}
		if filter.EpicID != "" && rec.EpicID != filter.EpicID {
			continue
		}
		if len(epicSet) > 0 && !epicSet[rec.EpicID] {
			continue
		}
		if filter.BaselineID != "" && rec.BaselineID != filter.BaselineID {
			continue
		}
		if filter.Type != "" && rec.Type != filter.Type {
			continue
		}
		if filter.State != "" && rec.State != filter.State {
			continue
		}
		if filter.OwnerID != "" && rec.OwnerID != filter.OwnerID {
			continue
		}
		if filter.SolutionRef != "" && !containsString(rec.SolutionRefs, filter.SolutionRef) {
			continue
		}
		if !matchesRelated(rec.ID) {
			continue
		}
		out = append(out, cloneStoryRecord(rec))
	}
	sortStoryRecords(out)
	return out, nil
}

func sortStoryRecords(records []StoryRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			return a.UpdatedAt.After(b.UpdatedAt)
		}
		return a.ID > b.ID
	})
}
