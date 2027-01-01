package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/authz"
)

// splitTestIssues is a deterministic tenant-scoped SplitIssueLookup stub with
// optional read-only execution runs for trace summaries.
type splitTestIssues struct {
	mu     sync.RWMutex
	issues map[string]StoryIssue
	runs   map[string]StoryRun
}

func newSplitTestIssues() *splitTestIssues {
	return &splitTestIssues{issues: map[string]StoryIssue{}, runs: map[string]StoryRun{}}
}

func (r *splitTestIssues) SetIssue(issue StoryIssue) {
	r.mu.Lock()
	r.issues[issue.ID] = issue
	r.mu.Unlock()
}

func (r *splitTestIssues) SetRun(run StoryRun) {
	r.mu.Lock()
	r.runs[run.ID] = run
	r.mu.Unlock()
}

func (r *splitTestIssues) LookupIssue(_ context.Context, tenantID, issueID string) (StoryIssue, *Error) {
	r.mu.RLock()
	issue, ok := r.issues[issueID]
	r.mu.RUnlock()
	if !ok || issue.TenantID != tenantID {
		return StoryIssue{}, ErrNotFound()
	}
	return issue, nil
}

func (r *splitTestIssues) ListEvidenceForIssues(_ context.Context, tenantID string, issueIDs []string) (StoryUpstreamEvidence, *Error) {
	wanted := make(map[string]bool, len(issueIDs))
	for _, id := range issueIDs {
		wanted[id] = true
	}
	out := StoryUpstreamEvidence{Runs: []StoryRun{}, PullRequests: []StoryPullRequest{}}
	r.mu.RLock()
	for _, run := range r.runs {
		if run.TenantID == tenantID && wanted[run.IssueID] {
			out.Runs = append(out.Runs, run)
		}
	}
	r.mu.RUnlock()
	sort.Slice(out.Runs, func(i, j int) bool {
		if !out.Runs[i].CreatedAt.Equal(out.Runs[j].CreatedAt) {
			return out.Runs[i].CreatedAt.Before(out.Runs[j].CreatedAt)
		}
		return out.Runs[i].ID < out.Runs[j].ID
	})
	return out, nil
}

func (r *splitTestIssues) snapshot() (map[string]StoryIssue, map[string]StoryRun) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	issues := make(map[string]StoryIssue, len(r.issues))
	for k, v := range r.issues {
		issues[k] = v
	}
	runs := make(map[string]StoryRun, len(r.runs))
	for k, v := range r.runs {
		runs[k] = v
	}
	return issues, runs
}

var (
	_ SplitIssueLookup    = (*splitTestIssues)(nil)
	_ splitIssueRunLister = (*splitTestIssues)(nil)
)

// splitFixture mounts the split routes on the shared HTTP harness with
// in-memory collab stores so eligibility, directory and guard tests exercise
// the same authorizer, directory and audit path as production wiring.
type splitFixture struct {
	*testHarness
	ctx context.Context

	reqs          *MemoryRequirementStore
	templates     *MemoryTemplateStore
	reviews       *MemoryReviewStore
	baselines     *MemoryBaselineStore
	handovers     *MemoryHandoverStore
	epics         *MemoryEpicStore
	stories       *MemoryStoryStore
	solutions     *MemorySolutionStore
	splitPolicies *MemorySplitPolicyReader
	attachments   *MemoryAttachmentStore
	agents        *MemorySplitAgentDirectory
	issues        *splitTestIssues
	svc           *SplitService
	now           time.Time
	reqSeq        int
	issueSeq      int

	template TemplateRecord
}

// splitTestTemplateConfig returns a handover-exempt workflow template with a
// baseline-confirmed state and an R&D state reachable after it.
func splitTestTemplateConfig() TemplateConfig {
	cfg := TemplateConfig{
		States: []StateDef{
			{Code: "draft", Name: "Draft", Initial: true},
			{Code: TemplateStateBaselined, Name: "Baselined", BaselineConfirmed: true},
			{Code: TemplateStateInDevelopment, Name: "In development"},
			{Code: TemplateStateDone, Name: "Done"},
			{Code: TemplateStateClosed, Name: "Closed", Terminal: true},
		},
		Edges: []EdgeDef{
			{From: "draft", To: TemplateStateBaselined},
			{From: TemplateStateBaselined, To: TemplateStateInDevelopment},
			{From: TemplateStateInDevelopment, To: TemplateStateDone},
			{From: TemplateStateDone, To: TemplateStateClosed},
		},
	}
	cfg.Normalize()
	return cfg
}

// splitTestHandoverTemplateConfig declares a required handover from the
// baseline-confirmed state plus an explicit handing_over state.
func splitTestHandoverTemplateConfig() TemplateConfig {
	cfg := splitTestTemplateConfig()
	cfg.States = append(cfg.States,
		StateDef{Code: TemplateStateHandingOver, Name: "Handing over"},
	)
	cfg.Edges = []EdgeDef{
		{From: "draft", To: TemplateStateBaselined},
		{From: TemplateStateBaselined, To: TemplateStateHandingOver, HandoverRequired: true},
		{From: TemplateStateHandingOver, To: TemplateStateInDevelopment},
		{From: TemplateStateInDevelopment, To: TemplateStateDone},
		{From: TemplateStateDone, To: TemplateStateClosed},
	}
	cfg.Normalize()
	return cfg
}

// splitTestNoBaselineConfig defines an active template with no
// baseline-confirmed state.
func splitTestNoBaselineConfig() TemplateConfig {
	cfg := TemplateConfig{
		States: []StateDef{
			{Code: "draft", Name: "Draft", Initial: true},
			{Code: TemplateStateInDevelopment, Name: "In development"},
			{Code: TemplateStateClosed, Name: "Closed", Terminal: true},
		},
		Edges: []EdgeDef{
			{From: "draft", To: TemplateStateInDevelopment},
			{From: TemplateStateInDevelopment, To: TemplateStateClosed},
		},
	}
	cfg.Normalize()
	return cfg
}

func newSplitFixture(t *testing.T) *splitFixture {
	t.Helper()
	return newSplitFixtureWith(t, nil)
}

// newSplitFixtureWith builds the fixture and lets the caller adjust SplitDeps
// before the service is constructed.
func newSplitFixtureWith(t *testing.T, configure func(*SplitDeps)) *splitFixture {
	t.Helper()
	h := newHarness(t)
	f := &splitFixture{
		testHarness:   h,
		ctx:           context.Background(),
		reqs:          NewMemoryRequirementStore(),
		templates:     NewMemoryTemplateStore(),
		reviews:       NewMemoryReviewStore(),
		epics:         NewMemoryEpicStore(),
		stories:       NewMemoryStoryStore(),
		solutions:     NewMemorySolutionStore(),
		splitPolicies: NewMemorySplitPolicyReader(),
		attachments:   NewMemoryAttachmentStore(),
		agents:        NewMemorySplitAgentDirectory(),
		issues:        newSplitTestIssues(),
		now:           time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC),
	}
	// The baseline and handover stores observe the same requirement rows as
	// the resolver.
	f.baselines = NewMemoryBaselineStore(f.reqs, NewMemoryEventStore())
	f.handovers = NewMemoryHandoverStore(f.reqs, NewMemoryNoteStore())
	f.stories.SetEpics(f.epics)
	f.epics.SetChildren(f.solutions, f.stories)
	f.solutions.SetStories(f.stories)

	f.template = f.seedTemplate("split workflow", splitTestTemplateConfig())

	deps := SplitDeps{
		Requirements: f.reqs,
		Templates:    f.templates,
		Reviews:      f.reviews,
		Baselines:    f.baselines,
		Handovers:    f.handovers,
		Epics:        f.epics,
		Stories:      f.stories,
		Solutions:    f.solutions,
		Attachments:  f.attachments,
		Policies:     f.splitPolicies,
		Agents:       f.agents,
		Issues:       f.issues,
		Audit:        f.audit,
		Now:          func() time.Time { return f.now },
	}
	if configure != nil {
		configure(&deps)
	}
	f.svc = RegisterSplitRoutes(f.rt, deps)
	return f
}

func (f *splitFixture) nextNow() time.Time {
	f.now = f.now.Add(time.Second)
	return f.now
}

func (f *splitFixture) human(userID string) Identity {
	return Identity{
		TenantID:        f.tenantA,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
	}
}

func (f *splitFixture) humanInTenant(tenantID, userID string) Identity {
	return Identity{
		TenantID:        tenantID,
		UserID:          userID,
		EffectiveUserID: userID,
		ActorType:       authz.ActorUser,
		Source:          authz.SourceJWT,
	}
}

// agentIdentity builds a task-token Agent identity whose effective user is
// userID. It models a valid task binding resolved by the directory.
func (f *splitFixture) agentIdentity(userID, agentID, taskID string) Identity {
	return Identity{
		TenantID:        f.tenantA,
		UserID:          userID,
		EffectiveUserID: userID,
		AgentID:         agentID,
		TaskID:          taskID,
		ActorType:       authz.ActorAgent,
		Source:          authz.SourceTaskToken,
	}
}

func (f *splitFixture) seedTemplate(name string, cfg TemplateConfig) TemplateRecord {
	f.t.Helper()
	rec := TemplateRecord{Scope: f.projAScope(), Type: "requirement", Name: name}
	rec.ApplyTemplateConfig(cfg)
	created, err := f.templates.Create(f.ctx, rec, f.adminA, f.now)
	if err != nil {
		f.t.Fatalf("seed template create: %+v", err)
	}
	active, err := f.templates.UpdateState(f.ctx, f.tenantA, created.ID, created.Rev, TemplateVersionDraft, TemplateVersionActive, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed template activate: %+v", err)
	}
	return active
}

func (f *splitFixture) seedRequirement(title string, tpl TemplateRecord, state string, roles []RequirementRole) RequirementRecord {
	f.t.Helper()
	return f.seedRequirementScoped(f.projAScope(), title, tpl, state, roles)
}

func (f *splitFixture) seedRequirementScoped(scope Scope, title string, tpl TemplateRecord, state string, roles []RequirementRole) RequirementRecord {
	f.t.Helper()
	f.reqSeq++
	if title == "" {
		title = fmt.Sprintf("Requirement %d", f.reqSeq)
	}
	rec := RequirementRecord{
		Scope:           scope,
		Type:            "requirement",
		TemplateID:      tpl.ID,
		TemplateVersion: tpl.Version,
		TemplateRev:     tpl.Rev,
		Title:           title,
		Owner:           f.memberA,
		Priority:        "high",
		State:           state,
		Values: map[string]any{
			"description":         "Let users narrow lists to one project",
			"acceptance_criteria": []any{"Filtering works on every list view"},
			"followers":           []any{f.leadA},
		},
		Roles: append([]RequirementRole{}, roles...),
	}
	created, err := f.reqs.Create(f.ctx, rec, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed requirement: %+v", err)
	}
	return created
}

func (f *splitFixture) updateRequirement(id string, mutate func(*RequirementRecord)) RequirementRecord {
	f.t.Helper()
	f.reqs.mu.Lock()
	rec, ok := f.reqs.records[id]
	if !ok {
		f.reqs.mu.Unlock()
		f.t.Fatalf("requirement %s not found for mutation", id)
	}
	mutate(&rec)
	rec.Rev++
	f.reqs.records[id] = cloneRequirementRecord(rec)
	out := cloneRequirementRecord(rec)
	f.reqs.mu.Unlock()
	return out
}

func (f *splitFixture) seedReview(req RequirementRecord, result, opinion, reviewer string, at time.Time) ReviewRecord {
	f.t.Helper()
	rec, err := f.reviews.Create(f.ctx, ReviewRecord{
		Scope:         req.Scope,
		RequirementID: req.ID,
		Result:        result,
		Opinion:       opinion,
		ReviewerID:    reviewer,
		ReviewerType:  "user",
	}, reviewer, at)
	if err != nil {
		f.t.Fatalf("seed review: %+v", err)
	}
	return rec
}

func (f *splitFixture) passReview(req RequirementRecord) ReviewRecord {
	f.t.Helper()
	return f.seedReview(req, ReviewResultPassed, "Review passed", f.leadA, f.nextNow())
}

// confirmBaseline seeds a confirmed baseline on the requirement and points the
// requirement at it, mirroring a finalized baseline confirmation.
func (f *splitFixture) confirmBaseline(req RequirementRecord) BaselineRecord {
	f.t.Helper()
	created, err := f.baselines.Create(f.ctx, BaselineRecord{
		Scope:         req.Scope,
		RequirementID: req.ID,
		Title:         req.Title,
		Snapshot:      map[string]any{"title": req.Title, "target": "baseline_confirmed"},
	}, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed baseline: %+v", err)
	}
	f.baselines.mu.Lock()
	stored := created.clone()
	stored.State = "confirmed"
	stored.No = 1
	stored.ConfirmedBy = f.adminA
	confirmedAt := f.nextNow()
	stored.ConfirmedAt = &confirmedAt
	stored.UpdatedAt = confirmedAt
	f.baselines.records[created.ID] = stored
	f.baselines.mu.Unlock()
	f.updateRequirement(req.ID, func(rec *RequirementRecord) {
		rec.CurrentBaseline = created.ID
	})
	return stored.clone()
}

// eligibleRequirement creates a requirement that passes every §3.2 gate.
func (f *splitFixture) eligibleRequirement(title string, roles []RequirementRole) (RequirementRecord, BaselineRecord) {
	f.t.Helper()
	req := f.seedRequirement(title, f.template, TemplateStateInDevelopment, roles)
	f.passReview(req)
	baseline := f.confirmBaseline(req)
	fresh, err := f.reqs.GetByID(f.ctx, req.ID)
	if err != nil {
		f.t.Fatalf("reload requirement: %+v", err)
	}
	return fresh, baseline
}

func (f *splitFixture) seedHandover(req RequirementRecord, status string) HandoverRecord {
	f.t.Helper()
	rec := HandoverRecord{
		ID:          fmt.Sprintf("00000000-0000-4000-8000-%012d", 90000+len(f.handovers.records)+1),
		Scope:       req.Scope,
		Rev:         1,
		SubjectKind: "requirement",
		SubjectID:   req.ID,
		Status:      status,
		CreatedBy:   f.memberA,
		CreatedAt:   f.now,
		UpdatedAt:   f.now,
	}
	f.handovers.mu.Lock()
	f.handovers.records[rec.ID] = rec
	f.handovers.mu.Unlock()
	return rec
}

func (f *splitFixture) seedEpic(req RequirementRecord, baselineID, title, state string) EpicRecord {
	f.t.Helper()
	epic, err := f.epics.Create(f.ctx, EpicRecord{
		Scope:         req.Scope,
		Title:         title,
		State:         state,
		BaselineID:    baselineID,
		RequirementID: req.ID,
		OwnerID:       f.memberA,
	}, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed epic: %+v", err)
	}
	return epic
}

func (f *splitFixture) seedStory(epic EpicRecord, baselineID, title, state string, refs []string) StoryRecord {
	f.t.Helper()
	story, err := f.stories.Create(f.ctx, StoryRecord{
		Scope:        epic.Scope,
		EpicID:       epic.ID,
		Type:         StoryTypeUser,
		Title:        title,
		Description:  "Story description",
		State:        state,
		OwnerType:    SplitOwnerTypeUser,
		OwnerID:      f.memberA,
		Followers:    []string{f.leadA},
		SolutionRefs: append([]string{}, refs...),
		Criteria:     []string{"Criterion one"},
		Custom:       map[string]any{"note": "keep"},
		BaselineID:   baselineID,
	}, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed story: %+v", err)
	}
	return story
}

func (f *splitFixture) seedSolution(epic EpicRecord, typ, no string, active, archived bool) SolutionRecord {
	f.t.Helper()
	rec := SolutionRecord{
		Scope:  epic.Scope,
		EpicID: epic.ID,
		Type:   typ,
		No:     no,
		Tag:    typ + "-" + no,
		Active: active,
	}
	if archived {
		at := f.now
		rec.ArchivedAt = &at
	}
	created, err := f.solutions.Create(f.ctx, rec, f.adminA, f.nextNow())
	if err != nil {
		f.t.Fatalf("seed solution: %+v", err)
	}
	return created
}

func (f *splitFixture) archiveStory(storyID string) {
	f.t.Helper()
	f.stories.mu.Lock()
	rec := f.stories.records[storyID]
	at := f.nextNow()
	rec.ArchivedAt = &at
	rec.Rev++
	f.stories.records[storyID] = cloneStoryRecord(rec)
	f.stories.mu.Unlock()
}

func (f *splitFixture) archiveEpic(epicID string) {
	f.t.Helper()
	f.epics.mu.Lock()
	rec := f.epics.records[epicID]
	at := f.nextNow()
	rec.ArchivedAt = &at
	rec.Rev++
	f.epics.records[epicID] = cloneEpicRecord(rec)
	f.epics.mu.Unlock()
}

func (f *splitFixture) addAgent(candidate SplitAgentCandidate) {
	f.t.Helper()
	f.agents.AddAgent(candidate)
}

// seedIssue registers one tenant-scoped issue projection for split options.
func (f *splitFixture) seedIssue(projectID, title string) string {
	f.t.Helper()
	f.issueSeq++
	id := testUUID(f.t, 80000+f.issueSeq)
	issue := StoryIssue{
		ID:            id,
		TenantID:      f.tenantA,
		WorkspaceID:   f.wsA1,
		ProjectID:     projectID,
		Title:         title,
		Status:        "todo",
		AssigneeType:  "agent",
		AssigneeID:    f.agentA,
		ParentIssueID: "",
	}
	f.issues.SetIssue(issue)
	return id
}

// seedHandoverDecision inserts a handover order with one recipient decision
// and an explicit acceptance timestamp.
func (f *splitFixture) seedHandoverDecision(req RequirementRecord, from, to, status string, acceptedAt *time.Time, decision string) HandoverRecord {
	f.t.Helper()
	id := fmt.Sprintf("00000000-0000-4000-8000-%012d", 91000+len(f.handovers.records)+1)
	recipientID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 92000+len(f.handovers.records)+1)
	rec := HandoverRecord{
		ID:            id,
		Scope:         req.Scope,
		Rev:           1,
		SubjectKind:   "requirement",
		SubjectID:     req.ID,
		FromState:     from,
		ToState:       to,
		Status:        status,
		CreatedBy:     f.memberA,
		CreatedByKind: "user",
		UpdatedBy:     f.memberA,
		CreatedAt:     f.now,
		UpdatedAt:     f.now,
		AcceptedAt:    acceptedAt,
		Recipients: []HandoverRecipientRecord{{
			ID:        recipientID,
			Kind:      "user",
			IDRef:     f.leadA,
			Decision:  decision,
			Position:  0,
			Rev:       1,
			CreatedBy: f.memberA,
			UpdatedBy: f.memberA,
			CreatedAt: f.now,
			UpdatedAt: f.now,
		}},
	}
	f.handovers.mu.Lock()
	f.handovers.records[rec.ID] = rec
	f.handovers.mu.Unlock()
	return rec
}

func splitBlockerCodes(blockers []SplitBlocker) []string {
	out := make([]string, 0, len(blockers))
	for _, b := range blockers {
		out = append(out, b.Code)
	}
	return out
}

func splitHasBlocker(blockers []SplitBlocker, code, field string) bool {
	for _, b := range blockers {
		if b.Code == code && (field == "" || b.Field == field) {
			return true
		}
	}
	return false
}

func splitRequireBlocker(t *testing.T, src *SplitResolvedSource, code, field string) {
	t.Helper()
	if src == nil {
		t.Fatalf("resolved source is nil; want blocker %s", code)
	}
	if !splitHasBlocker(src.Blockers, code, field) {
		t.Fatalf("blockers = %+v, want %s field %q", src.Blockers, code, field)
	}
}

func splitRequireEligible(t *testing.T, src *SplitResolvedSource) {
	t.Helper()
	if src == nil {
		t.Fatal("resolved source is nil")
	}
	if len(src.Blockers) != 0 {
		t.Fatalf("blockers = %+v, want eligible", src.Blockers)
	}
}

func splitFindAudits(records []AuditRecord, actorID, action, reason string) []AuditRecord {
	out := make([]AuditRecord, 0)
	for _, rec := range records {
		if actorID != "" && rec.ActorID != actorID {
			continue
		}
		if action != "" && rec.Action != action {
			continue
		}
		if reason != "" && rec.ReasonCode != reason {
			continue
		}
		out = append(out, rec)
	}
	return out
}

func splitAuditContains(rec AuditRecord, needle string) bool {
	if needle == "" {
		return false
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return false
	}
	return jsonContainsString(raw, needle)
}

func jsonContainsString(raw []byte, needle string) bool {
	return strings.Contains(string(raw), needle)
}
