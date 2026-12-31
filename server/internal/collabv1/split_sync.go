package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Split state synchronization (ARC-MUL-372 §3.6): story -> epic -> requirement
// two-hop mapping and aggregation, process events with event+target dedup,
// split_progress projection and template policy switching.
const (
	SplitSyncSource                  = "split"
	SplitSyncEventProgress           = "split.progress.changed"
	SplitSyncSchemaVersion           = "v0.1"
	SplitSyncHopStoryToEpic          = "story_to_epic"
	SplitSyncHopEpicToReq            = "epic_to_requirement"
	SplitSyncReasonMissing           = "MISSING_MAPPING"
	SplitSyncReasonDisabled          = "POLICY_DISABLED"
	SplitSyncReasonNoMapping         = "NO_MAPPING"
	SplitSyncReasonInvalidTransition = "INVALID_TRANSITION"
	SplitSyncReasonHandoverLocked    = CodeHandoverLocked

	// SplitSyncStatusDisabled marks a historical split_progress projection as
	// disabled while the template policy is switched off.
	SplitSyncStatusDisabled = "disabled"

	// Canonical split progress values stored in collab.split_progress.
	SplitProgressPending    = "pending"
	SplitProgressDraft      = "draft"
	SplitProgressInProgress = "in_progress"
	SplitProgressActive     = "active"
	SplitProgressBlocked    = "blocked"
	SplitProgressDone       = "done"
)

var (
	// SplitStorySourceStates is the default story state domain that the
	// story_to_epic mapping must cover.
	SplitStorySourceStates = []string{"draft", "todo", "in_progress", "active", "blocked", "done"}
	// SplitEpicSourceStates is the default epic state domain that the
	// epic_to_requirement mapping must cover.
	SplitEpicSourceStates = []string{"draft", "active", "blocked", "done"}
	// SplitRequirementProgressTargets is the valid target enum for the
	// requirement progress projection.
	SplitRequirementProgressTargets = map[string]bool{
		SplitProgressPending: true, SplitProgressInProgress: true, SplitProgressBlocked: true, SplitProgressDone: true,
	}
)

// SplitProgressRecord is one projected split_progress row.
type SplitProgressRecord struct {
	Scope       Scope
	Kind        string
	SubjectID   string
	BaselineID  string
	Value       string
	SourceEvent string
	PolicyRev   int64
	UpdatedAt   time.Time
	Rev         int64
}

// SplitProgressReader reads projected split progress for trace responses.
type SplitProgressReader interface {
	GetProgress(ctx context.Context, tenantID, kind, subjectID, baselineID string) (SplitProgressRecord, bool, *Error)
}

// SplitSyncEventRecord is one persisted process event of the state sync.
type SplitSyncEventRecord struct {
	ID            string
	CausalEventID string
	Scope         Scope
	Hop           string
	TargetKind    string
	TargetID      string
	BaselineID    string
	Before        string
	After         string
	PolicyRev     int64
	Rule          string
	Reason        string
	Actor         string
	At            time.Time
}

func (e SplitSyncEventRecord) payload() map[string]any {
	return map[string]any{
		"schema":          SplitSyncSchemaVersion,
		"event_id":        e.ID,
		"causal_event_id": e.CausalEventID,
		"hop":             e.Hop,
		"target_kind":     e.TargetKind,
		"target_id":       e.TargetID,
		"baseline_id":     e.BaselineID,
		"before":          e.Before,
		"after":           e.After,
		"policy_rev":      e.PolicyRev,
		"rule":            e.Rule,
		"reason":          e.Reason,
	}
}

// SplitStateSync is the hook story and epic stores call after a successful
// mutation so manual and split paths share the same two-hop entry point.
type SplitStateSync interface {
	StoryChanged(ctx context.Context, story StoryRecord, causeEventID, actor string, now time.Time) *Error
	EpicChanged(ctx context.Context, epic EpicRecord, causeEventID, actor string, now time.Time) *Error
	RecomputeTemplate(ctx context.Context, tenantID, templateID, actor string, now time.Time) *Error
}

// ---- policy validation ----

// validateSplitPolicyConfig enforces the template publish rules for §3.6:
// source state coverage, custom slug coverage and the target progress enum.
func validateSplitPolicyConfig(cfg SplitPolicyConfig) *Error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	for _, state := range SplitStorySourceStates {
		if _, ok := cfg.StoryToEpic[state]; !ok {
			return ErrInvalidField("config.story_to_epic", "story_to_epic is missing source state "+state)
		}
	}
	for _, state := range SplitEpicSourceStates {
		if _, ok := cfg.EpicToRequirement[state]; !ok {
			return ErrInvalidField("config.epic_to_requirement", "epic_to_requirement is missing source state "+state)
		}
	}
	// Every custom epic state produced by story_to_epic must have an
	// epic_to_requirement mapping; missing mapping must be supplied explicitly.
	targets := map[string]bool{}
	for _, target := range cfg.StoryToEpic {
		targets[target] = true
	}
	keys := make([]string, 0, len(targets))
	for target := range targets {
		keys = append(keys, target)
	}
	sort.Strings(keys)
	for _, target := range keys {
		if _, ok := cfg.EpicToRequirement[target]; !ok {
			return ErrInvalidField("config.epic_to_requirement", "epic state "+target+" requires an explicit epic_to_requirement mapping")
		}
	}
	for _, source := range splitSortedKeys(cfg.EpicToRequirement) {
		target := cfg.EpicToRequirement[source]
		if !SplitRequirementProgressTargets[target] {
			return ErrInvalidField("config.epic_to_requirement", "epic_to_requirement target "+target+" must be pending, in_progress, blocked or done")
		}
	}
	return nil
}

// validateSplitPolicyConfigForTemplate extends publish validation with the
// template's actual story state domain: every custom story state declared by
// template.story_state_linkage must be covered by story_to_epic, and every
// linked epic target must have a valid epic_to_requirement mapping.
func validateSplitPolicyConfigForTemplate(cfg SplitPolicyConfig, tpl *TemplateRecord) *Error {
	if err := validateSplitPolicyConfig(cfg); err != nil {
		return err
	}
	if tpl == nil || len(tpl.StoryStateLinkage) == 0 {
		return nil
	}
	sources := make([]string, 0, len(tpl.StoryStateLinkage))
	for source := range tpl.StoryStateLinkage {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	for _, source := range sources {
		source = strings.TrimSpace(source)
		if mapped := strings.TrimSpace(cfg.StoryToEpic[source]); mapped == "" {
			return ErrInvalidField("config.story_to_epic", "story_to_epic is missing template source state "+source)
		}
		target := strings.TrimSpace(tpl.StoryStateLinkage[source])
		if target == "" {
			continue
		}
		mapped, ok := cfg.EpicToRequirement[target]
		if !ok || !SplitRequirementProgressTargets[mapped] {
			return ErrInvalidField("config.epic_to_requirement", "template state_linkage target "+target+" requires an explicit epic_to_requirement mapping")
		}
	}
	return nil
}

// splitEpicTargetReason validates an epic state produced by mapping before
// it is written, returning an empty string when the target is legal and has
// a valid second-hop requirement mapping.
func splitEpicTargetReason(target string, cfg SplitPolicyConfig) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if !splitSlugRe.MatchString(target) {
		return SplitSyncReasonInvalidTransition
	}
	mapped, ok := cfg.EpicToRequirement[target]
	if !ok || !SplitRequirementProgressTargets[mapped] {
		return SplitSyncReasonMissing
	}
	return ""
}

func splitSortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// splitResolvePolicy returns the effective policy, falling back to the default
// configuration for missing or malformed rows. It never guesses custom slugs.
func splitResolvePolicy(cfg SplitPolicyConfig) SplitPolicyConfig {
	if cfg.StoryToEpic == nil || cfg.EpicToRequirement == nil {
		return DefaultSplitPolicyConfig()
	}
	return cfg
}

// splitMapStoryState maps one story to its epic state. A per-story
// state_linkage entry wins over the template policy mapping for the same key.
func splitMapStoryState(cfg SplitPolicyConfig, story StoryRecord) (string, string) {
	state := strings.TrimSpace(story.State)
	if state == "" {
		state = EpicStateDraft
	}
	if story.StateLinkage != nil {
		if mapped := strings.TrimSpace(story.StateLinkage[state]); mapped != "" {
			if splitSlugRe.MatchString(mapped) {
				return mapped, ""
			}
			return "", SplitSyncReasonInvalidTransition
		}
	}
	if mapped, ok := cfg.StoryToEpic[state]; ok && strings.TrimSpace(mapped) != "" {
		return mapped, ""
	}
	return "", SplitSyncReasonMissing
}

// splitProgressValue keeps split_progress values within the storage enum. A
// custom epic state maps through epic_to_requirement when configured and
// otherwise falls back to active (in progress) without guessing completion.
func splitProgressValue(value string, cfg *SplitPolicyConfig) string {
	switch value {
	case "", SplitProgressPending, SplitProgressDraft, SplitProgressInProgress, SplitProgressActive, SplitProgressBlocked, SplitProgressDone:
		return value
	}
	if cfg != nil {
		if mapped, ok := cfg.EpicToRequirement[value]; ok {
			switch mapped {
			case SplitProgressPending, SplitProgressInProgress, SplitProgressBlocked, SplitProgressDone:
				return mapped
			}
		}
	}
	return SplitProgressActive
}

// splitAggregateMapped collapses mapped child states per §3.6: blocked wins,
// then all done, then all initial, then a uniform custom target, otherwise in
// progress. An empty set returns "" (no aggregation; clear derived display).
func splitAggregateMapped(values []string, initial, active string) string {
	if len(values) == 0 {
		return ""
	}
	allDone, allInitial, hasBlocked := true, true, false
	uniform, first := true, values[0]
	for _, v := range values {
		if v == SplitProgressBlocked {
			hasBlocked = true
		}
		if v != SplitProgressDone {
			allDone = false
		}
		if v != initial {
			allInitial = false
		}
		if v != first {
			uniform = false
		}
	}
	if hasBlocked {
		return SplitProgressBlocked
	}
	if allDone {
		return SplitProgressDone
	}
	if allInitial {
		return initial
	}
	if uniform && first != "" {
		return first
	}
	return active
}

// ---- memory progress store ----

type MemorySplitProgressStore struct {
	mu       sync.RWMutex
	rows     map[string]SplitProgressRecord
	events   []SplitSyncEventRecord
	dedup    map[string]bool
	eventSeq int
}

func NewMemorySplitProgressStore() *MemorySplitProgressStore {
	return &MemorySplitProgressStore{rows: map[string]SplitProgressRecord{}, dedup: map[string]bool{}}
}

func splitProgressKey(tenantID, kind, subjectID, baselineID string) string {
	return tenantID + "\x00" + kind + "\x00" + subjectID + "\x00" + baselineID
}

func (s *MemorySplitProgressStore) GetProgress(_ context.Context, tenantID, kind, subjectID, baselineID string) (SplitProgressRecord, bool, *Error) {
	if s == nil {
		return SplitProgressRecord{}, false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.rows[splitProgressKey(tenantID, kind, subjectID, baselineID)]
	return rec, ok, nil
}

func (s *MemorySplitProgressStore) setProgress(rec SplitProgressRecord) (SplitProgressRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := splitProgressKey(rec.Scope.TenantID, rec.Kind, rec.SubjectID, rec.BaselineID)
	prev, ok := s.rows[key]
	if ok && prev.Value == rec.Value {
		return prev, false
	}
	if ok {
		rec.Rev = prev.Rev + 1
	} else {
		rec.Rev = 1
	}
	s.rows[key] = rec
	return rec, true
}

func (s *MemorySplitProgressStore) progressByScope(scope Scope) []SplitProgressRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []SplitProgressRecord{}
	for _, rec := range s.rows {
		if rec.Scope.TenantID == scope.TenantID && (scope.Kind == "" || rec.Scope == scope) {
			out = append(out, rec)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].SubjectID != out[j].SubjectID {
			return out[i].SubjectID < out[j].SubjectID
		}
		return out[i].BaselineID < out[j].BaselineID
	})
	return out
}

func (s *MemorySplitProgressStore) Events() []SplitSyncEventRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]SplitSyncEventRecord{}, s.events...)
}

func (s *MemorySplitProgressStore) appendEvent(ev SplitSyncEventRecord) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	dedupKey := ev.Scope.TenantID + "\x00" + ev.CausalEventID + "\x00" + ev.Hop + "\x00" + ev.TargetKind + "\x00" + ev.TargetID
	if s.dedup[dedupKey] {
		return "", false
	}
	s.dedup[dedupKey] = true
	if ev.ID == "" {
		ev.ID = uuid.NewString()
	}
	s.eventSeq++
	s.events = append(s.events, ev)
	return ev.ID, true
}

// ---- memory sync engine ----

// MemorySplitSync wires the two-hop state synchronization over in-memory
// stores for tests and the contract harness.
type MemorySplitSync struct {
	Stories      *MemoryStoryStore
	Epics        *MemoryEpicStore
	Requirements RequirementStore
	Policies     SplitPolicyReader
	Progress     *MemorySplitProgressStore
	// TemplateLookup optionally maps requirement template ids to records so
	// policy defaults and template state linkage can be resolved.
	Templates TemplateStore
}

func NewMemorySplitSync(stories *MemoryStoryStore, epics *MemoryEpicStore, policies SplitPolicyReader, progress *MemorySplitProgressStore) *MemorySplitSync {
	if progress == nil {
		progress = NewMemorySplitProgressStore()
	}
	return &MemorySplitSync{Stories: stories, Epics: epics, Policies: policies, Progress: progress}
}

func (m *MemorySplitSync) policyFor(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	if m != nil && m.Policies != nil && ValidUUID(templateID) {
		rev, cfg, err := m.Policies.LatestPolicy(ctx, tenantID, templateID)
		if err != nil {
			return 0, SplitPolicyConfig{}, err
		}
		if rev < 1 {
			rev = SplitDefaultPolicyRev
		}
		return rev, splitResolvePolicy(cfg), nil
	}
	return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
}

// StoryChanged recomputes the epic state from all active stories of the epic
// and then the requirement progress from all active epics of the same
// baseline.
func (m *MemorySplitSync) StoryChanged(ctx context.Context, story StoryRecord, causeEventID, actor string, now time.Time) *Error {
	if m == nil || m.Epics == nil || m.Stories == nil {
		return nil
	}
	if causeEventID == "" {
		causeEventID = uuid.NewString()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	epic, err := m.Epics.GetByID(ctx, story.EpicID)
	if err != nil {
		return nil
	}
	if epic.Archived() {
		return nil
	}
	var req RequirementRecord
	hasReq := false
	if m.Requirements != nil && ValidUUID(epic.RequirementID) {
		if loaded, rerr := m.Requirements.GetByID(ctx, epic.RequirementID); rerr == nil {
			req, hasReq = loaded, true
		}
	}
	return m.recomputeEpic(ctx, epic, req, hasReq, causeEventID, actor, now)
}

// EpicChanged feeds direct epic state changes into the second hop.
func (m *MemorySplitSync) EpicChanged(ctx context.Context, epic EpicRecord, causeEventID, actor string, now time.Time) *Error {
	if m == nil || m.Epics == nil {
		return nil
	}
	if causeEventID == "" {
		causeEventID = uuid.NewString()
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var req RequirementRecord
	hasReq := false
	if m.Requirements != nil && ValidUUID(epic.RequirementID) {
		if loaded, rerr := m.Requirements.GetByID(ctx, epic.RequirementID); rerr == nil {
			req, hasReq = loaded, true
		}
	}
	return m.recomputeRequirementHopFromEpic(ctx, epic, req, hasReq, causeEventID, actor, now)
}

func (m *MemorySplitSync) recomputeEpic(ctx context.Context, epic EpicRecord, req RequirementRecord, hasReq bool, causeEventID, actor string, now time.Time) *Error {
	tenantID := epic.Scope.TenantID
	rev, cfg, perr := m.policyFor(ctx, tenantID, req.TemplateID)
	if perr != nil {
		return perr
	}
	if !cfg.Enabled {
		return nil
	}
	if hasReq && req.HandoverLockID != "" {
		m.recordEpicBlocked(epic, rev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
		return nil
	}
	stories := m.Stories.activeStoriesForEpic(tenantID, epic.ID)
	if len(stories) == 0 {
		// Empty active set: no aggregation, clear derived display, keep manual state.
		if m.Progress != nil {
			m.Progress.setProgress(SplitProgressRecord{
				Scope: epic.Scope, Kind: SplitKindEpic, SubjectID: epic.ID, BaselineID: epic.BaselineID,
				Value: "", SourceEvent: causeEventID, PolicyRev: rev, UpdatedAt: now.UTC(),
			})
		}
		return m.requirementHop(ctx, epic, req, hasReq, causeEventID, actor, now, rev, cfg)
	}
	mapped := make([]string, 0, len(stories))
	for _, story := range stories {
		value, reason := splitMapStoryState(cfg, story)
		if reason != "" {
			m.recordEvent(SplitSyncEventRecord{
				CausalEventID: causeEventID, Scope: epic.Scope, Hop: SplitSyncHopStoryToEpic,
				TargetKind: SplitKindEpic, TargetID: epic.ID, BaselineID: epic.BaselineID,
				Before: epic.State, After: epic.State, PolicyRev: rev, Rule: "story_to_epic",
				Reason: reason, Actor: actor, At: now.UTC(),
			})
			return nil
		}
		mapped = append(mapped, value)
	}
	for _, value := range mapped {
		if reason := splitEpicTargetReason(value, cfg); reason != "" {
			m.recordRequirementBlocked(ctx, epic, req, hasReq, rev, causeEventID, actor, reason, now)
			return nil
		}
	}
	target := splitAggregateMapped(mapped, SplitProgressDraft, SplitProgressActive)
	if reason := splitEpicTargetReason(target, cfg); reason != "" {
		m.recordRequirementBlocked(ctx, epic, req, hasReq, rev, causeEventID, actor, reason, now)
		return nil
	}
	epicEventID := causeEventID
	if target != "" && target != epic.State {
		updated := m.Epics.applyStateProjectionReturning(epic.ID, tenantID, target, actor, now)
		if updated {
			result := target
			if id := m.recordEvent(SplitSyncEventRecord{
				CausalEventID: causeEventID, Scope: epic.Scope, Hop: SplitSyncHopStoryToEpic,
				TargetKind: SplitKindEpic, TargetID: epic.ID, BaselineID: epic.BaselineID,
				Before: epic.State, After: result, PolicyRev: rev, Rule: "story_to_epic", Actor: actor, At: now.UTC(),
			}); id != "" {
				epicEventID = id
			}
			if m.Progress != nil {
				m.Progress.setProgress(SplitProgressRecord{
					Scope: epic.Scope, Kind: SplitKindEpic, SubjectID: epic.ID, BaselineID: epic.BaselineID,
					Value: splitProgressValue(result, &cfg), SourceEvent: epicEventID, PolicyRev: rev, UpdatedAt: now.UTC(),
				})
			}
			epic.State = result
		}
	} else if target != "" && m.Progress != nil {
		m.Progress.setProgress(SplitProgressRecord{
			Scope: epic.Scope, Kind: SplitKindEpic, SubjectID: epic.ID, BaselineID: epic.BaselineID,
			Value: splitProgressValue(target, &cfg), SourceEvent: causeEventID, PolicyRev: rev, UpdatedAt: now.UTC(),
		})
	}
	// The requirement hop compares against the projected progress before
	// emitting an event, so it is also safe when the epic state was unchanged.
	return m.requirementHop(ctx, epic, req, hasReq, epicEventID, actor, now, rev, cfg)
}

func (m *MemorySplitSync) recomputeRequirementHopFromEpic(ctx context.Context, epic EpicRecord, req RequirementRecord, hasReq bool, causeEventID, actor string, now time.Time) *Error {
	rev, cfg, perr := m.policyFor(ctx, epic.Scope.TenantID, req.TemplateID)
	if perr != nil {
		return perr
	}
	if !cfg.Enabled {
		return nil
	}
	if hasReq && req.HandoverLockID != "" {
		m.recordRequirementBlocked(ctx, epic, req, true, rev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
		return nil
	}
	if m.Progress != nil {
		m.Progress.setProgress(SplitProgressRecord{
			Scope: epic.Scope, Kind: SplitKindEpic, SubjectID: epic.ID, BaselineID: epic.BaselineID,
			Value: splitProgressValue(epic.State, &cfg), SourceEvent: causeEventID, PolicyRev: rev, UpdatedAt: now.UTC(),
		})
	}
	return m.requirementHop(ctx, epic, req, hasReq, causeEventID, actor, now, rev, cfg)
}

func (m *MemorySplitSync) requirementHop(ctx context.Context, epic EpicRecord, req RequirementRecord, hasReq bool, causeEventID, actor string, now time.Time, rev int64, cfg SplitPolicyConfig) *Error {
	if !hasReq || !ValidUUID(req.ID) {
		return nil
	}
	if req.HandoverLockID != "" {
		m.recordRequirementBlocked(ctx, epic, req, true, rev, causeEventID, actor, SplitSyncReasonHandoverLocked, now)
		return nil
	}
	epics := m.epicsForRequirementBaseline(epic.Scope.TenantID, req.ID, epic.BaselineID)
	mapped := make([]string, 0, len(epics))
	for _, e := range epics {
		target, ok := cfg.EpicToRequirement[e.State]
		if !ok || !SplitRequirementProgressTargets[target] {
			m.recordEvent(SplitSyncEventRecord{
				CausalEventID: causeEventID, Scope: epic.Scope, Hop: SplitSyncHopEpicToReq,
				TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: epic.BaselineID,
				PolicyRev: rev, Rule: "epic_to_requirement", Reason: SplitSyncReasonMissing, Actor: actor, At: now.UTC(),
			})
			return nil
		}
		mapped = append(mapped, target)
	}
	if len(mapped) == 0 {
		if m.Progress != nil {
			m.Progress.setProgress(SplitProgressRecord{
				Scope: req.Scope, Kind: SplitSourceRequirement, SubjectID: req.ID, BaselineID: epic.BaselineID,
				Value: "", SourceEvent: causeEventID, PolicyRev: rev, UpdatedAt: now.UTC(),
			})
		}
		return nil
	}
	target := splitAggregateMapped(mapped, SplitProgressPending, SplitProgressInProgress)
	if m.Progress == nil {
		return nil
	}
	prev, ok, _ := m.Progress.GetProgress(ctx, req.Scope.TenantID, SplitSourceRequirement, req.ID, epic.BaselineID)
	if ok && prev.Value == target {
		return nil
	}
	eventID := m.recordEvent(SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: req.Scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: epic.BaselineID,
		Before: prev.Value, After: target, PolicyRev: rev, Rule: "epic_to_requirement", Actor: actor, At: now.UTC(),
	})
	m.Progress.setProgress(SplitProgressRecord{
		Scope: req.Scope, Kind: SplitSourceRequirement, SubjectID: req.ID, BaselineID: epic.BaselineID,
		Value: target, SourceEvent: eventID, PolicyRev: rev, UpdatedAt: now.UTC(),
	})
	return nil
}

func (m *MemorySplitSync) recordEvent(ev SplitSyncEventRecord) string {
	if m.Progress == nil {
		return uuid.NewString()
	}
	id, _ := m.Progress.appendEvent(ev)
	return id
}

func (m *MemorySplitSync) recordEpicBlocked(epic EpicRecord, rev int64, causeEventID, actor, reason string, now time.Time) {
	m.recordEvent(SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: epic.Scope, Hop: SplitSyncHopStoryToEpic,
		TargetKind: SplitKindEpic, TargetID: epic.ID, BaselineID: epic.BaselineID,
		Before: epic.State, After: epic.State, PolicyRev: rev, Rule: "story_to_epic",
		Reason: reason, Actor: actor, At: now.UTC(),
	})
}

func (m *MemorySplitSync) recordRequirementBlocked(ctx context.Context, epic EpicRecord, req RequirementRecord, hasReq bool, rev int64, causeEventID, actor, reason string, now time.Time) {
	if !hasReq || !ValidUUID(req.ID) {
		m.recordEpicBlocked(epic, rev, causeEventID, actor, reason, now)
		return
	}
	prev, _, _ := m.Progress.GetProgress(ctx, req.Scope.TenantID, SplitSourceRequirement, req.ID, epic.BaselineID)
	m.recordEvent(SplitSyncEventRecord{
		CausalEventID: causeEventID, Scope: req.Scope, Hop: SplitSyncHopEpicToReq,
		TargetKind: SplitSourceRequirement, TargetID: req.ID, BaselineID: epic.BaselineID,
		Before: prev.Value, After: prev.Value, PolicyRev: rev, Rule: "epic_to_requirement",
		Reason: reason, Actor: actor, At: now.UTC(),
	})
}

func (m *MemorySplitSync) epicsForRequirementBaseline(tenantID, requirementID, baselineID string) []EpicRecord {
	m.Epics.mu.RLock()
	defer m.Epics.mu.RUnlock()
	out := []EpicRecord{}
	for _, rec := range m.Epics.records {
		if rec.Scope.TenantID != tenantID || rec.RequirementID != requirementID || rec.BaselineID != baselineID || rec.Archived() {
			continue
		}
		out = append(out, cloneEpicRecord(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// RecomputeTemplate recalculates every epic of the template's requirements and
// their requirement projections after a policy switch or mapping change.
func (m *MemorySplitSync) RecomputeTemplate(ctx context.Context, tenantID, templateID, actor string, now time.Time) *Error {
	if m == nil || m.Epics == nil || m.Stories == nil || m.Requirements == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	m.Epics.mu.RLock()
	ids := make([]string, 0, len(m.Epics.records))
	for id := range m.Epics.records {
		ids = append(ids, id)
	}
	m.Epics.mu.RUnlock()
	sort.Strings(ids)
	cause := "policy-recompute:" + uuid.NewString()
	for _, id := range ids {
		epic, err := m.Epics.GetByID(ctx, id)
		if err != nil || epic.Scope.TenantID != tenantID || epic.Archived() {
			continue
		}
		if !ValidUUID(epic.RequirementID) {
			continue
		}
		req, rerr := m.Requirements.GetByID(ctx, epic.RequirementID)
		if rerr != nil || req.TemplateID != templateID {
			continue
		}
		if aerr := m.recomputeEpic(ctx, epic, req, true, cause, actor, now); aerr != nil {
			return aerr
		}
	}
	return nil
}

func (s *MemoryStoryStore) activeStoriesForEpic(tenantID, epicID string) []StoryRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []StoryRecord{}
	for _, rec := range s.records {
		if rec.Scope.TenantID != tenantID || rec.EpicID != epicID || rec.Archived() {
			continue
		}
		out = append(out, cloneStoryRecord(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// applyStateProjectionReturning writes the aggregated epic state and reports
// whether the state actually changed.
func (s *MemoryEpicStore) applyStateProjectionReturning(epicID, tenantID, state, actor string, now time.Time) bool {
	if state == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, ok := s.records[epicID]
	if !ok || current.Scope.TenantID != tenantID || current.Archived() || current.State == state {
		return false
	}
	current.State = state
	current.Rev++
	current.UpdatedBy = actor
	current.UpdatedAt = now.UTC()
	s.records[epicID] = cloneEpicRecord(current)
	return true
}

var _ SplitProgressReader = (*MemorySplitProgressStore)(nil)
var _ SplitStateSync = (*MemorySplitSync)(nil)

// splitSyncEventJSON is used by tests and diagnostics to render event payloads.
func splitSyncEventJSON(ev SplitSyncEventRecord) string {
	raw, _ := json.Marshal(ev.payload())
	return string(raw)
}

// SplitSyncScopeString renders the scope for diagnostics.
func splitSyncScopeString(scope Scope) string {
	return fmt.Sprintf("%s/%s", scope.Kind, scope.TenantID)
}
