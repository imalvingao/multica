package collabv1

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// GateFilter selects stage gate records for list queries.
type GateFilter struct {
	View        string
	ActorID     string
	Statuses    []string
	SubjectKind string
	SubjectID   string
	Stage       string
}

// GateCreateResult is returned by GateStore.Create.
type GateCreateResult struct {
	Record GateRecord
	Event  GateEvent
}

// GateVoteResult is returned by GateStore.Vote.
type GateVoteResult struct {
	Record            GateRecord
	Event             GateEvent
	Vote              GateVoteRecord
	Plan              gateVotePlan
	SupersededGateIDs []string
}

// GatePauseInput suspends an active gate after checker eligibility changes.
type GatePauseInput struct {
	TenantID        string
	SubjectID       string
	GateID          string
	ExpectedRev     int64
	ActorID         string
	ActorKind       string
	InvalidCheckers []string
	Now             time.Time
}

// GateMutationResult is returned by GateStore.Pause.
type GateMutationResult struct {
	Record GateRecord
	Event  GateEvent
}

// GateStore persists stage gate rounds, frozen rosters, checker votes, and the
// immutable process events/outbox/notices each action emits.
type GateStore interface {
	Create(ctx context.Context, rec GateRecord, actorKind, actorID string, now time.Time) (GateCreateResult, *Error)
	GetByID(ctx context.Context, id string) (GateRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter GateFilter) ([]GateRecord, *Error)
	Vote(ctx context.Context, in GateVoteInput) (GateVoteResult, *Error)
	Pause(ctx context.Context, in GatePauseInput) (GateMutationResult, *Error)
	HasPending(ctx context.Context, tenantID, subjectID string) (bool, *Error)
	ListEvents(ctx context.Context, tenantID, stream string) ([]GateEvent, *Error)
	ListNotices(ctx context.Context, tenantID, userID string) ([]GateNotice, *Error)
}

func gateEventRefs(rec GateRecord) map[string]any {
	refs := map[string]any{
		"gate_id":      rec.ID,
		"subject_kind": rec.SubjectKind,
		"subject_id":   rec.SubjectID,
		"stage":        rec.Stage,
		"round":        rec.Round,
	}
	if rec.SubjectKind == GateSubjectRequirement {
		refs["requirement_id"] = rec.SubjectID
	}
	return refs
}

func gateRosterPayload(roster GateRoster) []map[string]any {
	out := make([]map[string]any, 0, len(roster.Roles))
	for _, role := range roster.Roles {
		out = append(out, map[string]any{
			"role":   role.Role,
			"users":  append([]string(nil), role.Users...),
			"source": role.Source,
			"mode":   role.Mode,
		})
	}
	return out
}

func buildGateCreatedEvent(rec GateRecord, actorKind, actorID string, now time.Time) GateEvent {
	eventType := "gate.submitted"
	if rec.Status == GateStatusExempt {
		eventType = "gate.exempted"
	} else if rec.Round > 1 {
		eventType = "gate.resubmitted"
	}
	if actorKind == "" {
		actorKind = "user"
	}
	payload := map[string]any{
		"gate_id":                 rec.ID,
		"subject":                 map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID},
		"stage":                   rec.Stage,
		"name":                    rec.Snapshot.Name,
		"round":                   rec.Round,
		"status":                  rec.Status,
		"source":                  rec.Source,
		"exempt":                  rec.Status == GateStatusExempt,
		"basis":                   rec.Basis,
		"template_id":             rec.TemplateID,
		"template_version":        rec.TemplateVersion,
		"template_rev":            rec.TemplateRev,
		"submitted_by":            actorID,
		"submitted_by_kind":       rec.CreatedByKind,
		"submitted_by_user":       rec.SubmittedByUser,
		"actual_executor_user_id": rec.ActualExecutor,
		"proof_present":           proofPointer(rec.Proof) != nil,
		"previous_gate_id":        rec.PreviousGateID,
		"next_executable_stage":   rec.NextExecutableStage,
		"config": map[string]any{
			"roles":                append([]string(nil), rec.Snapshot.Roles...),
			"countersign_mode":     rec.Snapshot.CountersignMode,
			"evidence_required":    rec.Snapshot.EvidenceRequired,
			"allow_exempt":         rec.Snapshot.AllowExempt,
			"separation_of_duties": rec.Snapshot.SeparationOfDuties,
			"return_to":            rec.Snapshot.ReturnTo,
			"stage_order":          append([]string(nil), rec.Snapshot.StageOrder...),
		},
		"roster":   gateRosterPayload(rec.Roster),
		"checkers": append([]string(nil), rec.Roster.Users...),
	}
	return GateEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      eventType,
		Actor:     map[string]any{"type": actorKind, "id": actorID},
		Source:    "demand",
		Refs:      gateEventRefs(rec),
		Payload:   payload,
		At:        now.UTC(),
		CreatedBy: actorID,
	}
}

func buildGateVoteEvent(rec GateRecord, plan gateVotePlan, in GateVoteInput) GateEvent {
	actorKind := in.ActorKind
	if actorKind == "" {
		actorKind = "user"
	}
	payload := map[string]any{
		"gate_id":                 rec.ID,
		"subject":                 map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID},
		"stage":                   rec.Stage,
		"name":                    rec.Snapshot.Name,
		"round":                   rec.Round,
		"status":                  rec.Status,
		"result":                  plan.Vote.Result,
		"source":                  GateSourceVotes,
		"actual_checker":          plan.Vote.UserID,
		"checker_role":            plan.Vote.Role,
		"reason_present":          strings.TrimSpace(plan.Vote.Reason) != "",
		"proof_present":           proofPointer(plan.Vote.Proof) != nil,
		"separation_of_duties":    plan.Vote.SeparationOfDuties,
		"sod_override":            plan.Vote.SODOverride,
		"sod_override_basis":      plan.Vote.SODOverrideBasis,
		"return_to":               plan.ReturnTo,
		"returned_stage":          plan.ReturnedStage,
		"next_executable_stage":   rec.NextExecutableStage,
		"submitted_by_kind":       rec.CreatedByKind,
		"submitted_by_user":       rec.SubmittedByUser,
		"actual_executor_user_id": rec.ActualExecutor,
		"superseded_gate_ids":     append([]string(nil), plan.SupersededGateIDs...),
	}
	return GateEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      plan.EventType,
		Actor:     map[string]any{"type": actorKind, "id": in.ActorID},
		Source:    "demand",
		Refs:      gateEventRefs(rec),
		Payload:   payload,
		At:        in.Now.UTC(),
		CreatedBy: in.ActorID,
	}
}

func buildGatePausedEvent(rec GateRecord, in GatePauseInput) GateEvent {
	actorKind := in.ActorKind
	if actorKind == "" {
		actorKind = "user"
	}
	invalid := append([]string(nil), in.InvalidCheckers...)
	payload := map[string]any{
		"gate_id":               rec.ID,
		"subject":               map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID},
		"stage":                 rec.Stage,
		"name":                  rec.Snapshot.Name,
		"round":                 rec.Round,
		"status":                GateStatusPaused,
		"source":                rec.Source,
		"invalid_checkers":      invalid,
		"returned_stage":        rec.ReturnedStage,
		"next_executable_stage": rec.NextExecutableStage,
		"submitted_by_kind":     rec.CreatedByKind,
		"submitted_by_user":     rec.SubmittedByUser,
	}
	return GateEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      "gate.paused",
		Actor:     map[string]any{"type": actorKind, "id": in.ActorID},
		Source:    "demand",
		Refs:      gateEventRefs(rec),
		Payload:   payload,
		At:        in.Now.UTC(),
		CreatedBy: in.ActorID,
	}
}

func gateMatchesFilter(rec GateRecord, filter GateFilter) bool {
	if len(filter.Statuses) > 0 {
		found := false
		for _, status := range filter.Statuses {
			if rec.Status == status {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if filter.SubjectKind != "" && rec.SubjectKind != filter.SubjectKind {
		return false
	}
	if filter.SubjectID != "" && rec.SubjectID != filter.SubjectID {
		return false
	}
	if filter.Stage != "" && rec.Stage != filter.Stage {
		return false
	}
	switch filter.View {
	case "", GateViewAll:
		return true
	case GateViewPending, GateViewToMe:
		if !gateIsActive(rec.Status) {
			return false
		}
		if filter.View == GateViewToMe {
			return GateCheckerEligible(rec, filter.ActorID)
		}
		return true
	case GateViewSubmitted:
		actor := strings.ToLower(strings.TrimSpace(filter.ActorID))
		return actor != "" && (strings.ToLower(rec.CreatedBy) == actor || strings.ToLower(rec.SubmittedByUser) == actor)
	default:
		return false
	}
}

func sortGateRecords(records []GateRecord) {
	sort.Slice(records, func(i, j int) bool {
		if !records[i].UpdatedAt.Equal(records[j].UpdatedAt) {
			return records[i].UpdatedAt.After(records[j].UpdatedAt)
		}
		return records[i].ID > records[j].ID
	})
}

func gateNoticeUsers(users []string) []string {
	out := make([]string, 0, len(users))
	for _, user := range dedupeStrings(users) {
		if ValidUUID(user) {
			out = append(out, user)
		}
	}
	return out
}

// ---- in-memory store ----

// MemoryGateStore is a concurrency-safe in-memory GateStore used by contract
// and handler tests.
type MemoryGateStore struct {
	mu           sync.Mutex
	records      map[string]GateRecord
	events       []GateEvent
	notices      []GateNotice
	outbox       []map[string]any
	Requirements RequirementStore
}

func NewMemoryGateStore() *MemoryGateStore {
	return &MemoryGateStore{records: map[string]GateRecord{}}
}

func (s *MemoryGateStore) nextEventSeqLocked(tenantID, stream string) int64 {
	var max int64
	for _, ev := range s.events {
		if ev.TenantID == tenantID && ev.Stream == stream && ev.Seq > max {
			max = ev.Seq
		}
	}
	return max + 1
}

func (s *MemoryGateStore) appendEventLocked(ev GateEvent, noticeUsers []string) GateEvent {
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	ev.Seq = s.nextEventSeqLocked(ev.TenantID, ev.Stream)
	s.events = append(s.events, ev)
	s.outbox = append(s.outbox, map[string]any{
		"tenant_id":   ev.TenantID,
		"event_id":    ev.ID,
		"destination": "webhook",
		"status":      "pending",
	})
	for _, user := range gateNoticeUsers(noticeUsers) {
		s.notices = append(s.notices, GateNotice{
			ID:        uuid.NewString(),
			TenantID:  ev.TenantID,
			Scope:     ev.Scope,
			EventID:   ev.ID,
			UserID:    user,
			CreatedAt: ev.At,
		})
	}
	return ev
}

func (s *MemoryGateStore) Create(ctx context.Context, rec GateRecord, actorKind, actorID string, now time.Time) (GateCreateResult, *Error) {
	if s == nil {
		return GateCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	unlock := lockRequirementSubject(rec.Scope.TenantID, rec.SubjectID)
	defer unlock()
	if s.Requirements != nil && ValidUUID(rec.SubjectID) {
		req, reqErr := s.Requirements.GetByID(ctx, rec.SubjectID)
		if reqErr != nil {
			return GateCreateResult{}, reqErr
		}
		if req.Scope.TenantID != rec.Scope.TenantID {
			return GateCreateResult{}, ErrNotFound()
		}
		if req.Archived() {
			return GateCreateResult{}, requirementArchivedError()
		}
		if req.HandoverLockID != "" {
			return GateCreateResult{}, requirementLockedError()
		}
		if rec.RequirementState != "" && req.State != rec.RequirementState {
			return GateCreateResult{}, ErrInvalidEdge("requirement state changed; reload and retry")
		}
		if isClosedRequirementState(req.State) {
			return GateCreateResult{}, ErrInvalidEdge(fmt.Sprintf("requirement cannot open a stage gate in state %q", req.State))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	byStage := map[string]GateRecord{}
	for _, existing := range s.records {
		if existing.Scope.TenantID != rec.Scope.TenantID || existing.SubjectKind != rec.SubjectKind ||
			existing.SubjectID != rec.SubjectID {
			continue
		}
		if current, ok := byStage[existing.Stage]; !ok || existing.Round > current.Round {
			byStage[existing.Stage] = existing
		}
	}
	round, prevID, orderErr := gateValidateSubmitOrder(rec.Snapshot, rec.Stage, byStage, rec.ReopenFromID, rec.ReopenFromRev)
	if orderErr != nil {
		return GateCreateResult{}, orderErr
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.SubjectKind = strings.TrimSpace(rec.SubjectKind)
	rec.SubjectID = strings.TrimSpace(rec.SubjectID)
	rec.Stage = strings.TrimSpace(rec.Stage)
	rec.Round = round
	rec.PreviousGateID = prevID
	rec.Roster = normalizeGateRoster(rec.Roster)
	rec.Snapshot.Roles = dedupeStrings(rec.Snapshot.Roles)
	rec.Snapshot.StageOrder = dedupeStrings(rec.Snapshot.StageOrder)
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.UpdatedBy = actorID
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = actorKind
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	if rec.Source == "" {
		rec.Source = GateSourceVotes
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	if rec.Status == "" {
		rec.Status = GateStatusPending
	}
	rec.NextExecutableStage = gateNextExecutableStage(rec.Snapshot, rec.Status, rec.ReturnTo)
	if rec.Status == GateStatusExempt {
		rec.DecidedBy = ""
		rec.DecidedAt = nil
	}
	event := buildGateCreatedEvent(rec, rec.CreatedByKind, actorID, now)
	notices := []string{}
	if rec.Status != GateStatusExempt {
		notices = rec.Roster.Users
	}
	event = s.appendEventLocked(event, notices)
	stored := cloneGateRecord(rec)
	s.records[stored.ID] = stored
	return GateCreateResult{Record: cloneGateRecord(stored), Event: event}, nil
}

func (s *MemoryGateStore) GetByID(_ context.Context, id string) (GateRecord, *Error) {
	if s == nil {
		return GateRecord{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return GateRecord{}, ErrNotFound()
	}
	return cloneGateRecord(rec), nil
}

func (s *MemoryGateStore) List(_ context.Context, tenantID string, scope Scope, filter GateFilter) ([]GateRecord, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]GateRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !gateMatchesFilter(rec, filter) {
			continue
		}
		out = append(out, cloneGateRecord(rec))
	}
	sortGateRecords(out)
	return out, nil
}

func (s *MemoryGateStore) Vote(ctx context.Context, in GateVoteInput) (GateVoteResult, *Error) {
	if s == nil {
		return GateVoteResult{}, ErrInternal()
	}
	if in.SubjectID == "" {
		s.mu.Lock()
		existing, ok := s.records[in.GateID]
		s.mu.Unlock()
		if ok {
			in.SubjectID = existing.SubjectID
			if in.TenantID == "" {
				in.TenantID = existing.Scope.TenantID
			}
		}
	}
	unlock := lockRequirementSubject(in.TenantID, in.SubjectID)
	defer unlock()
	if s.Requirements != nil && ValidUUID(in.SubjectID) {
		req, reqErr := s.Requirements.GetByID(ctx, in.SubjectID)
		if reqErr != nil {
			return GateVoteResult{}, reqErr
		}
		if req.Archived() {
			return GateVoteResult{}, requirementArchivedError()
		}
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	in.Now = now
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[in.GateID]
	if !ok || (in.TenantID != "" && existing.Scope.TenantID != in.TenantID) {
		return GateVoteResult{}, ErrNotFound()
	}
	if existing.Rev != in.ExpectedRev {
		return GateVoteResult{}, ErrRevConflict("")
	}
	plan, perr := planGateVote(existing, in)
	if perr != nil {
		return GateVoteResult{}, perr
	}
	updated := cloneGateRecord(existing)
	updated.Status = plan.Status
	updated.ReturnTo = plan.ReturnTo
	updated.ReturnedStage = plan.ReturnedStage
	if plan.OutcomeReason != "" || plan.Status == GateStatusPassed {
		updated.OutcomeReason = plan.OutcomeReason
	}
	updated.DecidedBy = plan.DecidedBy
	updated.DecidedAt = plan.DecidedAt
	updated.NextExecutableStage = gateNextExecutableStage(updated.Snapshot, updated.Status, updated.ReturnTo)
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	updated.Votes = append(updated.Votes, plan.Vote)
	superseded := []string{}
	if updated.Status == GateStatusReturned && updated.ReturnTo == GateReturnPrevious {
		stages := gateSupersededStages(updated.Snapshot, updated.ReturnedStage, updated.Stage)
		stageSet := map[string]bool{}
		for _, st := range stages {
			stageSet[st] = true
		}
		for id, other := range s.records {
			if id == updated.ID || other.Scope.TenantID != updated.Scope.TenantID ||
				other.SubjectKind != updated.SubjectKind || other.SubjectID != updated.SubjectID ||
				!stageSet[other.Stage] {
				continue
			}
			if other.Status != GateStatusPassed && other.Status != GateStatusExempt &&
				!gateIsActive(other.Status) {
				continue
			}
			cp := cloneGateRecord(other)
			cp.Status = GateStatusSuperseded
			cp.Rev++
			cp.UpdatedBy = in.ActorID
			cp.UpdatedAt = now
			s.records[id] = cp
			superseded = append(superseded, id)
		}
		sort.Strings(superseded)
		plan.SupersededGateIDs = superseded
	}
	event := buildGateVoteEvent(updated, plan, in)
	event = s.appendEventLocked(event, plan.NoticeUsers)
	s.records[updated.ID] = cloneGateRecord(updated)
	plan.Vote.Round = updated.Round
	return GateVoteResult{
		Record:            cloneGateRecord(updated),
		Event:             event,
		Vote:              plan.Vote,
		Plan:              plan,
		SupersededGateIDs: superseded,
	}, nil
}

func (s *MemoryGateStore) Pause(ctx context.Context, in GatePauseInput) (GateMutationResult, *Error) {
	if s == nil {
		return GateMutationResult{}, ErrInternal()
	}
	if in.SubjectID == "" {
		s.mu.Lock()
		existing, ok := s.records[in.GateID]
		s.mu.Unlock()
		if ok {
			in.SubjectID = existing.SubjectID
			if in.TenantID == "" {
				in.TenantID = existing.Scope.TenantID
			}
		}
	}
	unlock := lockRequirementSubject(in.TenantID, in.SubjectID)
	defer unlock()
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	in.Now = now.UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	existing, ok := s.records[in.GateID]
	if !ok || (in.TenantID != "" && existing.Scope.TenantID != in.TenantID) {
		return GateMutationResult{}, ErrNotFound()
	}
	if existing.Rev != in.ExpectedRev {
		return GateMutationResult{}, ErrRevConflict("")
	}
	if !gateIsActive(existing.Status) {
		return GateMutationResult{}, ErrInvalidEdge(fmt.Sprintf("stage gate is already %s", existing.Status))
	}
	updated := cloneGateRecord(existing)
	updated.Status = GateStatusPaused
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = in.Now
	event := buildGatePausedEvent(updated, in)
	event = s.appendEventLocked(event, nil)
	s.records[updated.ID] = cloneGateRecord(updated)
	return GateMutationResult{Record: cloneGateRecord(updated), Event: event}, nil
}

func (s *MemoryGateStore) HasPending(_ context.Context, tenantID, subjectID string) (bool, *Error) {
	if s == nil {
		return false, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rec := range s.records {
		if rec.Scope.TenantID == tenantID && rec.SubjectKind == GateSubjectRequirement &&
			rec.SubjectID == subjectID && gateIsActive(rec.Status) {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryGateStore) ListEvents(_ context.Context, tenantID, stream string) ([]GateEvent, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]GateEvent, 0)
	for _, ev := range s.events {
		if ev.TenantID == tenantID && (stream == "" || ev.Stream == stream) {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *MemoryGateStore) ListNotices(_ context.Context, tenantID, userID string) ([]GateNotice, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]GateNotice, 0)
	for _, notice := range s.notices {
		if notice.TenantID == tenantID && (userID == "" || notice.UserID == userID) {
			out = append(out, notice)
		}
	}
	return out, nil
}

// AllEvents returns a copy of every emitted event for assertions.
func (s *MemoryGateStore) AllEvents() []GateEvent {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]GateEvent, len(s.events))
	copy(out, s.events)
	return out
}

// AllNotices returns a copy of every emitted notice for assertions.
func (s *MemoryGateStore) AllNotices() []GateNotice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]GateNotice, len(s.notices))
	copy(out, s.notices)
	return out
}
