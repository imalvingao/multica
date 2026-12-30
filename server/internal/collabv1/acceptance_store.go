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

// AcceptanceFilter selects acceptance records for list queries.
type AcceptanceFilter struct {
	View        string
	ActorID     string
	Statuses    []string
	Kinds       []string
	SubjectKind string
	SubjectID   string
	Key         string
	IDs         []string
}

// AcceptanceCreateResult is returned by AcceptanceStore.Create.
type AcceptanceCreateResult struct {
	Record AcceptanceRecord
	Event  AcceptanceEvent
}

// AcceptanceDecideResult is returned by AcceptanceStore.Decide.
type AcceptanceDecideResult struct {
	Record AcceptanceRecord
	Event  AcceptanceEvent
	Plan   acceptanceDecisionPlan
}

// AcceptanceStore persists acceptance rounds and the immutable process
// events/outbox/notices each action emits. Stage gates live in a separate
// store/table and are never overwritten by acceptance writes.
type AcceptanceStore interface {
	Create(ctx context.Context, rec AcceptanceRecord, actorKind, actorID string, now time.Time) (AcceptanceCreateResult, *Error)
	GetByID(ctx context.Context, id string) (AcceptanceRecord, *Error)
	List(ctx context.Context, tenantID string, scope Scope, filter AcceptanceFilter) ([]AcceptanceRecord, *Error)
	Decide(ctx context.Context, in AcceptanceDecisionInput) (AcceptanceDecideResult, *Error)
	ListEvents(ctx context.Context, tenantID, stream string) ([]AcceptanceEvent, *Error)
	ListNotices(ctx context.Context, tenantID, userID string) ([]AcceptanceNotice, *Error)
}

func acceptanceEventRefs(rec AcceptanceRecord) map[string]any {
	refs := map[string]any{
		"acceptance_id": rec.ID,
		"subject_kind":  rec.SubjectKind,
		"subject_id":    rec.SubjectID,
		"key":           rec.Key,
		"kind":          rec.Kind,
		"round":         rec.Round,
	}
	if rec.SubjectKind == AcceptanceSubjectRequirement {
		refs["requirement_id"] = rec.SubjectID
	}
	if rec.BaselineID != "" {
		refs["baseline_id"] = rec.BaselineID
	}
	return refs
}

func acceptanceEventPayload(rec AcceptanceRecord) map[string]any {
	payload := map[string]any{
		"acceptance_id":          rec.ID,
		"subject":                map[string]any{"kind": rec.SubjectKind, "id": rec.SubjectID},
		"key":                    rec.Key,
		"name":                   rec.Name,
		"kind":                   rec.Kind,
		"acceptance_kind":        rec.Kind,
		"round":                  rec.Round,
		"status":                 rec.Status,
		"result":                 rec.Status,
		"source":                 rec.Source,
		"fallback_source":        rec.Source,
		"decision_source":        acceptanceDecisionSource(rec.Kind),
		"assignee":               rec.Assignee,
		"assignees":              append([]string(nil), rec.Assignees...),
		"roles":                  append([]string(nil), rec.Roles...),
		"criteria":               rec.Criteria,
		"evidence_required":      rec.EvidenceRequired,
		"proof_present":          proofPointer(rec.Proof) != nil,
		"return_to":              rec.ReturnTo,
		"template_id":            rec.TemplateID,
		"template_version":       rec.TemplateVersion,
		"template_rev":           rec.TemplateRev,
		"baseline_id":            rec.BaselineID,
		"baseline_no":            rec.BaselineNo,
		"previous_acceptance_id": rec.PreviousAcceptanceID,
		"created_by_kind":        rec.CreatedByKind,
		"source_version":         rec.Rev,
	}
	if rec.SubjectKind == AcceptanceSubjectRequirement {
		payload["requirement_id"] = rec.SubjectID
	}
	// Event and outbox payloads carry only the desensitized proof_present flag;
	// raw proof content remains on the acceptance record and is never copied
	// into process events, outbox rows, or audit metadata.
	return payload
}

func buildAcceptanceCreatedEvent(rec AcceptanceRecord, actorKind, actorID string, now time.Time) AcceptanceEvent {
	eventType := "acceptance.submitted"
	if rec.Round > 1 {
		eventType = "acceptance.resubmitted"
	}
	if actorKind == "" {
		actorKind = "user"
	}
	return AcceptanceEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      eventType,
		Actor:     map[string]any{"type": actorKind, "id": actorID},
		Source:    "demand",
		Refs:      acceptanceEventRefs(rec),
		Payload:   acceptanceEventPayload(rec),
		At:        now.UTC(),
		CreatedBy: actorID,
	}
}

func buildAcceptanceDecisionEvent(rec AcceptanceRecord, plan acceptanceDecisionPlan, in AcceptanceDecisionInput) AcceptanceEvent {
	actorKind := in.ActorKind
	if actorKind == "" {
		actorKind = "user"
	}
	payload := acceptanceEventPayload(rec)
	payload["result"] = rec.Status
	payload["status"] = rec.Status
	payload["actual_acceptor"] = rec.DecidedBy
	payload["decided_by"] = rec.DecidedBy
	payload["reason_present"] = strings.TrimSpace(rec.Reason) != ""
	payload["returned_to"] = plan.ReturnedTo
	return AcceptanceEvent{
		TenantID:  rec.Scope.TenantID,
		Scope:     rec.Scope,
		Stream:    "requirement:" + rec.SubjectID,
		Type:      plan.EventType,
		Actor:     map[string]any{"type": actorKind, "id": in.ActorID},
		Source:    "demand",
		Refs:      acceptanceEventRefs(rec),
		Payload:   payload,
		At:        in.Now.UTC(),
		CreatedBy: in.ActorID,
	}
}

func acceptanceMatchesFilter(rec AcceptanceRecord, filter AcceptanceFilter) bool {
	if !matchesFilterIDs(filter.IDs, rec.ID) {
		return false
	}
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
	if len(filter.Kinds) > 0 {
		found := false
		for _, kind := range filter.Kinds {
			if rec.Kind == kind {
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
	if filter.Key != "" && rec.Key != filter.Key {
		return false
	}
	switch filter.View {
	case "", AcceptanceViewAll:
		return true
	case AcceptanceViewPending:
		return acceptanceIsPending(rec.Status)
	case AcceptanceViewToMe:
		return AcceptanceDeciderEligible(rec, filter.ActorID)
	case AcceptanceViewSubmitted:
		actor := strings.ToLower(strings.TrimSpace(filter.ActorID))
		return actor != "" && strings.ToLower(strings.TrimSpace(rec.CreatedBy)) == actor
	default:
		return false
	}
}

func sortAcceptanceRecords(records []AcceptanceRecord) {
	sort.Slice(records, func(i, j int) bool {
		if !records[i].UpdatedAt.Equal(records[j].UpdatedAt) {
			return records[i].UpdatedAt.After(records[j].UpdatedAt)
		}
		return records[i].ID > records[j].ID
	})
}

func loadAcceptanceTemplateConfig(ctx context.Context, store TemplateStore, templateID string) (TemplateConfig, *Error) {
	if store == nil {
		return TemplateConfig{}, ErrInternal()
	}
	tpl, err := store.GetByID(ctx, templateID)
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

func latestFinalAcceptanceRecordsFromMap(records map[string]AcceptanceRecord, tenantID, subjectID string) map[string]AcceptanceRecord {
	filtered := make([]AcceptanceRecord, 0)
	for _, rec := range records {
		if rec.Scope.TenantID != tenantID || rec.SubjectKind != AcceptanceSubjectRequirement ||
			rec.SubjectID != subjectID || rec.Kind != AcceptanceKindFinal {
			continue
		}
		filtered = append(filtered, rec)
	}
	return latestAcceptanceRecordsByKey(filtered)
}

// ---- in-memory store ----

// MemoryAcceptanceStore is a concurrency-safe in-memory AcceptanceStore used
// by contract and handler tests.
type MemoryAcceptanceStore struct {
	mu           sync.Mutex
	records      map[string]AcceptanceRecord
	events       []AcceptanceEvent
	notices      []AcceptanceNotice
	outbox       []map[string]any
	Requirements RequirementStore
	Templates    TemplateStore
	Gates        GateStore
}

func NewMemoryAcceptanceStore() *MemoryAcceptanceStore {
	return &MemoryAcceptanceStore{records: map[string]AcceptanceRecord{}}
}

func (s *MemoryAcceptanceStore) nextEventSeqLocked(tenantID, stream string) int64 {
	var max int64
	for _, ev := range s.events {
		if ev.TenantID == tenantID && ev.Stream == stream && ev.Seq > max {
			max = ev.Seq
		}
	}
	return max + 1
}

func (s *MemoryAcceptanceStore) appendEventLocked(ev AcceptanceEvent, noticeUsers []string) AcceptanceEvent {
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
	for _, user := range acceptanceNoticeUsers(noticeUsers) {
		s.notices = append(s.notices, AcceptanceNotice{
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

func acceptanceNoticeUsers(users []string) []string {
	out := make([]string, 0, len(users))
	for _, user := range dedupeStrings(users) {
		lower := strings.ToLower(strings.TrimSpace(user))
		if ValidUUID(lower) {
			out = append(out, lower)
		}
	}
	return out
}

func (s *MemoryAcceptanceStore) Create(ctx context.Context, rec AcceptanceRecord, actorKind, actorID string, now time.Time) (AcceptanceCreateResult, *Error) {
	if s == nil {
		return AcceptanceCreateResult{}, ErrInternal()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	unlock := lockRequirementSubject(rec.Scope.TenantID, rec.SubjectID)
	defer unlock()
	rec.Kind = strings.ToLower(strings.TrimSpace(rec.Kind))
	if !acceptanceKindValid(rec.Kind) {
		return AcceptanceCreateResult{}, ErrInvalidField("kind", "kind must be stage_acceptance, final_acceptance or user_final")
	}
	var req RequirementRecord
	hasReq := false
	if s.Requirements != nil && ValidUUID(rec.SubjectID) {
		loaded, reqErr := s.Requirements.GetByID(ctx, rec.SubjectID)
		if reqErr != nil {
			return AcceptanceCreateResult{}, reqErr
		}
		req = loaded
		hasReq = true
		if req.Scope.TenantID != rec.Scope.TenantID {
			return AcceptanceCreateResult{}, ErrNotFound()
		}
		if req.Archived() {
			return AcceptanceCreateResult{}, requirementArchivedError()
		}
		if req.HandoverLockID != "" {
			return AcceptanceCreateResult{}, requirementLockedError()
		}
		if rec.RequirementState != "" && req.State != rec.RequirementState {
			return AcceptanceCreateResult{}, ErrInvalidEdge("requirement state changed; reload and retry")
		}
		if isClosedRequirementState(req.State) {
			return AcceptanceCreateResult{}, ErrInvalidEdge("requirement is closed and cannot open an acceptance stage")
		}
	}
	var cfg TemplateConfig
	if rec.Kind == AcceptanceKindFinal || rec.Kind == AcceptanceKindUserFinal {
		templateID := strings.TrimSpace(rec.TemplateID)
		if hasReq && strings.TrimSpace(req.TemplateID) != "" {
			templateID = req.TemplateID
		}
		if strings.TrimSpace(templateID) != "" {
			if s.Templates == nil {
				return AcceptanceCreateResult{}, ErrInternal()
			}
			loadedCfg, tplErr := loadAcceptanceTemplateConfig(ctx, s.Templates, templateID)
			if tplErr != nil {
				return AcceptanceCreateResult{}, tplErr
			}
			cfg = loadedCfg
		}
	}
	var gates []GateRecord
	if rec.Kind == AcceptanceKindFinal && len(enabledGateStages(cfg)) > 0 {
		if s.Gates == nil {
			return AcceptanceCreateResult{}, ErrInternal()
		}
		gateScope := rec.Scope
		if hasReq {
			gateScope = req.Scope
		}
		loadedGates, gateErr := s.Gates.List(ctx, rec.Scope.TenantID, gateScope, GateFilter{
			SubjectKind: GateSubjectRequirement,
			SubjectID:   rec.SubjectID,
		})
		if gateErr != nil {
			return AcceptanceCreateResult{}, gateErr
		}
		gates = loadedGates
		if orderErr := validateFinalAcceptanceOrder(cfg, latestGateRecordsByStage(gates)); orderErr != nil {
			return AcceptanceCreateResult{}, orderErr
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if rec.Kind == AcceptanceKindUserFinal {
		if orderErr := validateUserFinalAcceptanceOrder(cfg, latestFinalAcceptanceRecordsFromMap(s.records, rec.Scope.TenantID, rec.SubjectID)); orderErr != nil {
			return AcceptanceCreateResult{}, orderErr
		}
	}
	var latest *AcceptanceRecord
	for _, existing := range s.records {
		if existing.Scope.TenantID != rec.Scope.TenantID || existing.SubjectKind != rec.SubjectKind ||
			existing.SubjectID != rec.SubjectID || existing.Key != rec.Key {
			continue
		}
		if latest == nil || existing.Round > latest.Round {
			cp := existing
			latest = &cp
		}
	}
	round := 1
	prevID := ""
	if latest != nil {
		if acceptanceIsPending(latest.Status) {
			return AcceptanceCreateResult{}, ErrInvalidEdge("acceptance already has an in-flight round")
		}
		if latest.Status == AcceptanceResultPassed || latest.Status == AcceptanceResultExempt {
			return AcceptanceCreateResult{}, ErrInvalidEdge(fmt.Sprintf("acceptance %q has already passed", rec.Key))
		}
		round = latest.Round + 1
		prevID = latest.ID
	}
	if rec.ID == "" {
		rec.ID = uuid.NewString()
	}
	rec.Round = round
	rec.PreviousAcceptanceID = prevID
	rec.Assignees = dedupeStrings(rec.Assignees)
	rec.Roles = dedupeStrings(rec.Roles)
	if rec.Assignee == "" && len(rec.Assignees) > 0 {
		rec.Assignee = rec.Assignees[0]
	}
	rec.Rev = 1
	rec.CreatedBy = actorID
	rec.UpdatedBy = actorID
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = actorKind
	}
	if rec.CreatedByKind == "" {
		rec.CreatedByKind = "user"
	}
	if rec.Status == "" {
		rec.Status = AcceptanceResultPending
	}
	if rec.ReturnTo == "" {
		rec.ReturnTo = AcceptanceDefaultReturnTo
	}
	rec.CreatedAt = now
	rec.UpdatedAt = now
	event := buildAcceptanceCreatedEvent(rec, rec.CreatedByKind, actorID, now)
	notices := []string{}
	if acceptanceIsPending(rec.Status) {
		notices = rec.Assignees
	}
	event = s.appendEventLocked(event, notices)
	stored := cloneAcceptanceRecord(rec)
	s.records[stored.ID] = stored
	return AcceptanceCreateResult{Record: cloneAcceptanceRecord(stored), Event: event}, nil
}

func (s *MemoryAcceptanceStore) GetByID(_ context.Context, id string) (AcceptanceRecord, *Error) {
	if s == nil {
		return AcceptanceRecord{}, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return AcceptanceRecord{}, ErrNotFound()
	}
	return cloneAcceptanceRecord(rec), nil
}

func (s *MemoryAcceptanceStore) List(_ context.Context, tenantID string, scope Scope, filter AcceptanceFilter) ([]AcceptanceRecord, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AcceptanceRecord, 0)
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || !ScopeCovers(scope, rec.Scope) {
			continue
		}
		if !acceptanceMatchesFilter(rec, filter) {
			continue
		}
		out = append(out, cloneAcceptanceRecord(rec))
	}
	sortAcceptanceRecords(out)
	return out, nil
}

func (s *MemoryAcceptanceStore) Decide(ctx context.Context, in AcceptanceDecisionInput) (AcceptanceDecideResult, *Error) {
	if s == nil {
		return AcceptanceDecideResult{}, ErrInternal()
	}
	if in.SubjectID == "" {
		s.mu.Lock()
		existing, ok := s.records[in.AcceptanceID]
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
			return AcceptanceDecideResult{}, reqErr
		}
		if req.Archived() {
			return AcceptanceDecideResult{}, requirementArchivedError()
		}
		if req.HandoverLockID != "" {
			return AcceptanceDecideResult{}, requirementLockedError()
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
	existing, ok := s.records[in.AcceptanceID]
	if !ok || (in.TenantID != "" && existing.Scope.TenantID != in.TenantID) ||
		(in.SubjectID != "" && existing.SubjectID != in.SubjectID) {
		return AcceptanceDecideResult{}, ErrNotFound()
	}
	if existing.Rev != in.ExpectedRev {
		return AcceptanceDecideResult{}, ErrRevConflict("")
	}
	plan, perr := planAcceptanceDecision(existing, in)
	if perr != nil {
		return AcceptanceDecideResult{}, perr
	}
	if existing.Kind == AcceptanceKindUserFinal && strings.TrimSpace(existing.TemplateID) != "" {
		if s.Templates == nil {
			return AcceptanceDecideResult{}, ErrInternal()
		}
		cfg, cfgErr := loadAcceptanceTemplateConfig(ctx, s.Templates, existing.TemplateID)
		if cfgErr != nil {
			return AcceptanceDecideResult{}, cfgErr
		}
		if orderErr := validateUserFinalAcceptanceOrder(cfg, latestFinalAcceptanceRecordsFromMap(s.records, existing.Scope.TenantID, existing.SubjectID)); orderErr != nil {
			return AcceptanceDecideResult{}, orderErr
		}
	}
	updated := cloneAcceptanceRecord(existing)
	updated.Status = plan.Status
	updated.Reason = plan.Reason
	updated.Proof = plan.Proof
	updated.ReturnTo = plan.ReturnTo
	updated.DecidedBy = plan.DecidedBy
	updated.DecidedAt = plan.DecidedAt
	updated.Rev = existing.Rev + 1
	updated.UpdatedBy = in.ActorID
	updated.UpdatedAt = now
	event := buildAcceptanceDecisionEvent(updated, plan, in)
	event = s.appendEventLocked(event, plan.NoticeUsers)
	s.records[updated.ID] = cloneAcceptanceRecord(updated)
	return AcceptanceDecideResult{
		Record: cloneAcceptanceRecord(updated),
		Event:  event,
		Plan:   plan,
	}, nil
}

func (s *MemoryAcceptanceStore) ListEvents(_ context.Context, tenantID, stream string) ([]AcceptanceEvent, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AcceptanceEvent, 0)
	for _, ev := range s.events {
		if ev.TenantID == tenantID && (stream == "" || ev.Stream == stream) {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *MemoryAcceptanceStore) ListNotices(_ context.Context, tenantID, userID string) ([]AcceptanceNotice, *Error) {
	if s == nil {
		return nil, ErrInternal()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AcceptanceNotice, 0)
	for _, notice := range s.notices {
		if notice.TenantID == tenantID && (userID == "" || notice.UserID == userID) {
			out = append(out, notice)
		}
	}
	return out, nil
}

// AllEvents returns a copy of every emitted event for assertions.
func (s *MemoryAcceptanceStore) AllEvents() []AcceptanceEvent {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AcceptanceEvent, len(s.events))
	copy(out, s.events)
	return out
}

// AllNotices returns a copy of every emitted notice for assertions.
func (s *MemoryAcceptanceStore) AllNotices() []AcceptanceNotice {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AcceptanceNotice, len(s.notices))
	copy(out, s.notices)
	return out
}
