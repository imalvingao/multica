package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// splitMemoryIssueWriter is the in-memory SplitTargetWriter for primary issue
// nodes. It mirrors the PostgreSQL writer's validation, controlled description
// generation, story primary-edge check and work_link insert so HTTP lifecycle
// and reverse-trace tests can run without a database.
type splitMemoryIssueWriter struct {
	issues       *splitTestIssues
	stories      *MemoryStoryStore
	epics        *MemoryEpicStore
	reqs         *MemoryRequirementStore
	baselines    *MemoryBaselineStore
	mu           sync.Mutex
	calls        []SplitTargetWriteRequest
	descriptions map[string]string
	seq          int
}

func (w *splitMemoryIssueWriter) Calls() []SplitTargetWriteRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]SplitTargetWriteRequest{}, w.calls...)
}

func (w *splitMemoryIssueWriter) Description(issueID string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.descriptions[issueID]
}

func (w *splitMemoryIssueWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	if w.descriptions == nil {
		w.descriptions = map[string]string{}
	}
	w.mu.Unlock()
	plan, perr := splitPlanIssueWrite(req)
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	story, serr := w.stories.GetByID(ctx, req.SourceID)
	if serr != nil {
		return SplitTargetWriteResult{}, serr
	}
	if story.Scope.TenantID != req.Scope.TenantID || !splitScopesEqual(story.Scope, req.Scope) {
		return SplitTargetWriteResult{}, ErrScopeMismatch("story scope does not match the split scope")
	}
	if story.Archived() {
		return SplitTargetWriteResult{}, storyArchivedError()
	}
	if strings.TrimSpace(story.BaselineID) != strings.TrimSpace(req.BaselineID) {
		return SplitTargetWriteResult{}, newError(http.StatusConflict, "BASELINE_CHANGED", "story baseline no longer matches the split baseline", "baseline_id")
	}
	links, lerr := w.stories.ListLinks(ctx, story.Scope.TenantID, story.ID)
	if lerr != nil {
		return SplitTargetWriteResult{}, lerr
	}
	for _, link := range links {
		if link.IssueID != "" && link.Primary {
			return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story already has a primary issue: "+link.IssueID, "nodes["+req.Node.LocalID+"]")
		}
	}
	epic, eerr := w.epics.GetByID(ctx, story.EpicID)
	if eerr != nil {
		return SplitTargetWriteResult{}, eerr
	}
	reqRec, rerr := w.reqs.GetByID(ctx, epic.RequirementID)
	if rerr != nil {
		return SplitTargetWriteResult{}, rerr
	}
	base, berr := w.baselines.GetByID(ctx, story.BaselineID)
	if berr != nil {
		return SplitTargetWriteResult{}, berr
	}
	chain := splitIssueStoryChain{
		Story: story, EpicID: epic.ID, EpicCode: epic.Code, EpicTitle: epic.Title,
		EpicRev: epic.Rev, EpicBaseID: epic.BaselineID, ReqID: reqRec.ID,
		ReqTitle: reqRec.Title, ReqRev: reqRec.Rev, ReqBaseID: reqRec.CurrentBaseline,
		BaseNo: base.No, BaseTitle: base.Title, BaseRev: base.Rev, BaseState: base.State,
	}
	description, derr := splitBuildIssueDescription(plan.Values, chain)
	if derr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(req.Node, "description", derr)
	}

	w.mu.Lock()
	w.seq++
	number := 100 + w.seq
	w.mu.Unlock()
	id := uuid.NewString()
	code := fmt.Sprintf("MUL-%d", number)
	now := time.Now().UTC()
	issue := StoryIssue{
		ID: id, TenantID: story.Scope.TenantID, WorkspaceID: story.Scope.WorkspaceID, ProjectID: story.Scope.ProjectID,
		Title: plan.Values.Title, Status: "todo", Number: number, Code: code, Rev: 1,
		AssigneeType: plan.Values.OwnerType, AssigneeID: plan.Values.OwnerID, ParentIssueID: "",
	}
	w.issues.SetIssue(issue)
	w.mu.Lock()
	w.descriptions[id] = description
	w.mu.Unlock()

	w.stories.mu.Lock()
	if w.stories.links == nil {
		w.stories.links = map[string]WorkLinkRecord{}
	}
	for _, link := range w.stories.links {
		if link.Scope.TenantID == story.Scope.TenantID && link.StoryID == story.ID && link.IssueID != "" && link.Primary {
			w.stories.mu.Unlock()
			return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story already has a primary issue: "+link.IssueID, "nodes["+req.Node.LocalID+"]")
		}
	}
	linkID := uuid.NewString()
	w.stories.links[linkID] = WorkLinkRecord{
		ID: linkID, Scope: story.Scope, StoryID: story.ID, IssueID: id, Primary: true,
		Rev: 1, CreatedBy: plan.Actor, UpdatedBy: plan.Actor, CreatedAt: now, UpdatedAt: now,
	}
	w.stories.mu.Unlock()
	return SplitTargetWriteResult{ID: id, Code: code}, nil
}

type splitB3ATestEnv struct {
	*splitBatchTestEnv
	issueWriter *splitMemoryIssueWriter
}

func newSplitB3ATestEnv(t *testing.T, configure func(*SplitDeps)) *splitB3ATestEnv {
	t.Helper()
	writer := &splitMemoryIssueWriter{}
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		delete(deps.Writers, SplitKindSubIssue)
		deps.Writers[SplitKindIssue] = writer
		if configure != nil {
			configure(deps)
		}
	})
	splitB2UseFieldTemplate(t, env)
	writer.issues = env.issues
	writer.stories = env.stories
	writer.epics = env.epics
	writer.reqs = env.reqs
	writer.baselines = env.baselines
	return &splitB3ATestEnv{splitBatchTestEnv: env, issueWriter: writer}
}

func splitB3AIssueNode(t *testing.T, env *splitB3ATestEnv, story StoryRecord, title string) SplitNode {
	t.Helper()
	node := splitTestNode("i1", "", SplitKindIssue, title)
	node.Fields.Description = "Issue body from story"
	node.Fields.Criteria = []string{"Issue criterion one", "Issue criterion two"}
	node.Fields.Priority = "high"
	node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: env.memberA}
	node.Fields.Followers = []string{env.leadA}
	node.Fields.SolutionRefs = append([]string{}, story.SolutionRefs...)
	return node
}

func TestSplitB3APrimaryIssueDefaultBranchAndReverseTrace(t *testing.T) {
	env := newSplitB3ATestEnv(t, nil)
	req, baseline := env.eligibleRequirement("B3A requirement", nil)
	epic := env.seedEpic(req, baseline.ID, "B3A epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "B3A story", TemplateStateInDevelopment, nil)

	options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	if !options.Allowed || len(options.Steps) != 1 || options.Steps[0].Kind != SplitKindIssue || !options.Steps[0].ManualAllowed {
		t.Fatalf("story options = %+v, want one manual issue step", options)
	}
	if len(options.Existing) != 0 {
		t.Fatalf("unlinked story options existing = %+v", options.Existing)
	}
	steps := []SplitStep{splitManualStep(SplitKindIssue)}
	batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceStory, story.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
	node := splitB3AIssueNode(t, env, story, "B3A primary issue")
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{node}, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
		t.Fatalf("committed = %+v", committed)
	}
	item := committed.Result[0]
	if item.Kind != SplitKindIssue || item.ParentID != nil || item.Code == "" || !ValidUUID(item.ID) {
		t.Fatalf("default branch result = %+v, want one root primary issue and no children", item)
	}
	writes := env.issueWriter.Calls()
	if len(writes) != 1 {
		t.Fatalf("issue writer calls = %+v", writes)
	}
	if writes[0].SourceKind != SplitSourceStory || writes[0].SourceID != story.ID || writes[0].Parent != nil {
		t.Fatalf("issue write request = %+v", writes[0])
	}
	if _, conflict := env.issueWriter.CreateSplitTarget(env.ctx, nil, writes[0]); conflict == nil ||
		conflict.Status != http.StatusConflict || conflict.Code != "ALREADY_LINKED" {
		t.Fatalf("second primary issue write = %+v, want 409 ALREADY_LINKED", conflict)
	}
	if len(env.writers[SplitKindSubIssue].Calls()) != 0 {
		t.Fatalf("default branch must not write sub-issues")
	}
	issue, lookErr := env.issues.LookupIssue(env.ctx, env.tenantA, item.ID)
	if lookErr != nil || issue.Code != item.Code || issue.Title != "B3A primary issue" || issue.ParentIssueID != "" {
		t.Fatalf("created issue = %+v err=%+v", issue, lookErr)
	}
	links, lerr := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if lerr != nil || len(links) != 1 || links[0].IssueID != item.ID || !links[0].Primary {
		t.Fatalf("story links = %+v err=%+v, want exactly one primary issue", links, lerr)
	}
	desc := env.issueWriter.Description(item.ID)
	for _, want := range []string{
		storyCodeForID(story.ID), story.Title, "Issue body from story", "Issue criterion one", "Issue criterion two",
		splitRequirementCodeForID(req.ID), epic.Code, baseline.ID, "#1", "/collab/stories/" + story.ID,
		"/collab/epics/" + epic.ID, "/collab/requirements/" + req.ID,
	} {
		if !strings.Contains(desc, want) {
			t.Fatalf("issue description missing %q:\n%s", want, desc)
		}
	}

	// Issue -> story -> epic -> requirement reverse trace reaches the fixed baseline chain.
	trace := env.getTrace(t, humanP(env.memberA), SplitKindIssue, item.ID)
	if len(trace.Nodes) != 4 || len(trace.Edges) != 3 {
		t.Fatalf("issue trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
	}
	assertTraceNode(t, trace, SplitKindIssue, item.ID, issue.Title, issue.Code)
	assertTraceNode(t, trace, SplitKindStory, story.ID, story.Title, storyCodeForID(story.ID))
	assertTraceNode(t, trace, SplitKindEpic, epic.ID, epic.Title, epic.Code)
	assertTraceNode(t, trace, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	assertTraceEdge(t, trace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindIssue, item.ID), To: splitTraceNodeKey(SplitKindStory, story.ID), Type: "work_link", Primary: true})
	assertTraceEdge(t, trace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, story.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})
	assertTraceEdge(t, trace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindEpic, epic.ID), To: splitTraceNodeKey(SplitSourceRequirement, req.ID), Type: "requirement_epic", Primary: true})
	for _, node := range trace.Nodes {
		if node.Kind == SplitKindIssue && node.ID == item.ID {
			if node.URL != "/issues/"+issue.Code || node.Rev != issue.Rev || node.Status != "todo" {
				t.Fatalf("issue trace node = %+v", node)
			}
		}
	}

	// Story trace exposes the linked issue through the same authoritative work_link.
	storyTrace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, story.ID)
	assertTraceNode(t, storyTrace, SplitKindIssue, item.ID, issue.Title, issue.Code)
	assertTraceEdge(t, storyTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindIssue, item.ID), To: splitTraceNodeKey(SplitKindStory, story.ID), Type: "work_link", Primary: true})

	foreignRec := env.do(http.MethodGet, splitTracePath(SplitKindIssue, item.ID, "", 0), humanP(env.outsiderB), "", nil)
	assertError(t, foreignRec, http.StatusNotFound, CodeNotFound)

	// A failed confirmation after the writer does not commit split events or
	// origins for a second story. The full PostgreSQL rollback test below also
	// verifies issue and work_link rollback inside the shared transaction.
	otherStory := env.seedStory(epic, baseline.ID, "B3A rollback story", TemplateStateInDevelopment, nil)
	otherOptions := env.optionsSnapshot(t, SplitSourceStory, otherStory.ID, humanP(env.memberA))
	otherSteps := []SplitStep{splitManualStep(SplitKindIssue)}
	otherBatch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceStory, otherStory.ID, otherOptions.SourceRev, otherOptions.SnapshotHash, otherSteps, http.StatusCreated)
	otherNode := splitB3AIssueNode(t, env, otherStory, "B3A rollback issue")
	otherReview := splitDecodeBatch(t, env.putTree(t, otherBatch, uuid.NewString(), []SplitNode{otherNode}, otherSteps, false), http.StatusOK)
	eventsBefore := len(env.store.Events())
	originsBefore := len(env.store.Origins())
	key := uuid.NewString()
	env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, LocalID: "i1", Kind: SplitKindIssue}, nil)
	rec := env.confirmBatch(t, humanP(env.memberA), otherReview, key, otherReview.TreeHash, otherReview.SnapshotHash, otherReview.Rev)
	assertError(t, rec, http.StatusServiceUnavailable, "FAULT_INJECTED")
	if len(env.store.Events()) != eventsBefore || len(env.store.Origins()) != originsBefore {
		t.Fatalf("rolled-back confirm left split state: events=%d->%d origins=%d->%d", eventsBefore, len(env.store.Events()), originsBefore, len(env.store.Origins()))
	}
	stored, gerr := env.store.GetBatch(env.ctx, env.tenantA, otherReview.ID)
	if gerr != nil || stored.Status != SplitBatchStatusReview || stored.Rev != otherReview.Rev || len(stored.Result) != 0 {
		t.Fatalf("batch after rollback = %+v err=%+v", stored, gerr)
	}
}

func TestSplitB3ASubIssueWriterUnavailableAndPortDisabled(t *testing.T) {
	// B3a does not register a sub_issue writer; explicit child creation fails
	// closed with PORT_UNAVAILABLE until B3b.
	env := newSplitB3ATestEnv(t, nil)
	req, baseline := env.eligibleRequirement("B3A child port requirement", nil)
	epic := env.seedEpic(req, baseline.ID, "B3A child port epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "B3A child port story", TemplateStateInDevelopment, nil)
	primary := env.seedIssue(env.projA, "Existing primary")
	if _, err := env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: primary, Primary: true}, env.adminA, env.nextNow()); err != nil {
		t.Fatalf("link primary: %+v", err)
	}
	options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	if len(options.Steps) != 1 || options.Steps[0].Kind != SplitKindSubIssue {
		t.Fatalf("story with primary options steps = %+v", options.Steps)
	}
	steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
	body := map[string]any{
		"source":              map[string]any{"kind": SplitSourceStory, "id": story.ID, "rev": options.SourceRev},
		"snapshot_hash":       options.SnapshotHash,
		"steps":               steps,
		"include_children":    false,
		"existing_primary_id": primary,
	}
	batch := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{splitTestNode("u1", "", SplitKindSubIssue, "Child issue")}, steps, false), http.StatusOK)
	rec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
	assertError(t, rec, http.StatusServiceUnavailable, "PORT_UNAVAILABLE")
	if len(env.store.Events()) != 0 || len(env.store.Origins()) != 0 {
		t.Fatalf("unavailable child port wrote split state")
	}

	// Without an issue port, options disclose manual issue creation as disabled.
	disabled := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.IssueSupported = func() bool { return false }
		delete(deps.Writers, SplitKindIssue)
	})
	dreq, dbase := disabled.eligibleRequirement("B3A disabled port requirement", nil)
	depic := disabled.seedEpic(dreq, dbase.ID, "B3A disabled port epic", TemplateStateInDevelopment)
	dstory := disabled.seedStory(depic, dbase.ID, "B3A disabled port story", TemplateStateInDevelopment, nil)
	dopts := disabled.optionsSnapshot(t, SplitSourceStory, dstory.ID, humanP(disabled.memberA))
	if len(dopts.Steps) != 1 || dopts.Steps[0].Kind != SplitKindIssue || dopts.Steps[0].ManualAllowed {
		t.Fatalf("disabled issue port options steps = %+v", dopts.Steps)
	}
}

func TestSplitB3AIssueWriterValidation(t *testing.T) {
	scope := Scope{Kind: ScopeKindProject, TenantID: "11111111-1111-4111-8111-111111111111", WorkspaceID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333"}
	sourceID := "44444444-4444-4444-8444-444444444444"
	baselineID := "55555555-5555-4555-8555-555555555555"
	actor := "66666666-6666-4666-8666-666666666666"
	valid := func() SplitTargetWriteRequest {
		node := splitTestNode("i1", "", SplitKindIssue, "Issue title")
		node.Fields.Priority = "medium"
		return SplitTargetWriteRequest{
			Identity: Identity{TenantID: scope.TenantID, UserID: actor, EffectiveUserID: actor, ActorType: "user", Source: "jwt"},
			Scope:    scope, SourceKind: SplitSourceStory, SourceID: sourceID, BaselineID: baselineID, Node: node,
		}
	}
	if _, err := splitPlanIssueWrite(valid()); err != nil {
		t.Fatalf("valid issue request rejected: %+v", err)
	}
	tests := []struct {
		name   string
		mutate func(*SplitTargetWriteRequest)
		status int
		code   string
		field  string
	}{
		{"wrong node kind", func(r *SplitTargetWriteRequest) { r.Node.Kind = SplitKindStory }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].kind"},
		{"wrong source kind", func(r *SplitTargetWriteRequest) { r.SourceKind = SplitSourceRequirement }, http.StatusBadRequest, CodeInvalidField, "source.kind"},
		{"nested primary", func(r *SplitTargetWriteRequest) { p := "s1"; r.Node.ParentLocalID = &p }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].parent_local_id"},
		{"existing primary", func(r *SplitTargetWriteRequest) { r.ExistingPrimaryID = "77777777-7777-4777-8777-777777777777" }, http.StatusConflict, "ALREADY_LINKED", "nodes[i1]"},
		{"blank title", func(r *SplitTargetWriteRequest) { r.Node.Fields.Title = "   " }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.title"},
		{"bad priority", func(r *SplitTargetWriteRequest) { r.Node.Fields.Priority = "p0" }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.priority"},
		{"bad owner type", func(r *SplitTargetWriteRequest) { r.Node.Fields.Owner = &SplitOwner{Type: "squad", ID: actor} }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.owner.type"},
		{"bad follower", func(r *SplitTargetWriteRequest) { r.Node.Fields.Followers = []string{"not-a-uuid"} }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.followers"},
		{"bad solution ref", func(r *SplitTargetWriteRequest) { r.Node.Fields.SolutionRefs = []string{"bad"} }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.solution_refs"},
		{"agent actor", func(r *SplitTargetWriteRequest) { r.Identity.ActorType = "agent"; r.Identity.AgentID = actor }, http.StatusForbidden, CodeHumanRequired, ""},
		{"missing source id", func(r *SplitTargetWriteRequest) { r.SourceID = "" }, http.StatusBadRequest, CodeInvalidField, "source.id"},
		{"missing baseline", func(r *SplitTargetWriteRequest) { r.BaselineID = "" }, http.StatusBadRequest, CodeInvalidField, "baseline_id"},
		{"missing workspace scope", func(r *SplitTargetWriteRequest) { r.Scope = Scope{Kind: ScopeKindTenant, TenantID: scope.TenantID} }, http.StatusBadRequest, CodeInvalidField, "scope"},
		{"unknown custom field", func(r *SplitTargetWriteRequest) { r.Node.Fields.Custom = map[string]any{"unknown": "x"} }, http.StatusBadRequest, CodeInvalidField, "nodes[i1].fields.custom.unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := splitPlanIssueWrite(req)
			if err == nil {
				t.Fatalf("expected %d/%s", tc.status, tc.code)
			}
			if err.Status != tc.status || err.Code != tc.code || (tc.field != "" && err.Field != tc.field) {
				t.Fatalf("error = %d/%s field=%q message=%q, want %d/%s field=%q", err.Status, err.Code, err.Field, err.Message, tc.status, tc.code, tc.field)
			}
		})
	}
	// Template-defined custom fields validate against the pinned definition.
	req := valid()
	req.Node.Fields.Custom = map[string]any{"estimate": "not-a-number"}
	req.TemplateFields = []FieldDef{{Key: "estimate", Label: "Estimate", Type: FieldTypeNumber}}
	if _, err := splitPlanIssueWrite(req); err == nil || err.Status != http.StatusBadRequest || err.Field != "nodes[i1].fields.custom.estimate" {
		t.Fatalf("template custom type error = %+v", err)
	}
}

// ---- PostgreSQL integration: real transaction, writer and rollback ----

type pgB3AIssuePort struct {
	mu         sync.Mutex
	schema     string
	next       int
	calls      []SplitIssueCreateRequest
	createdIDs []string
}

func (p *pgB3AIssuePort) CreateIssueTx(ctx context.Context, tx pgx.Tx, req SplitIssueCreateRequest) (SplitIssueCreateResult, *Error) {
	if tx == nil {
		return SplitIssueCreateResult{}, ErrInternal()
	}
	p.mu.Lock()
	p.next++
	num := p.next
	p.calls = append(p.calls, req)
	p.mu.Unlock()
	id := uuid.NewString()
	code := fmt.Sprintf("MUL-%d", 200+num)
	now := time.Now().UTC()
	var project any
	if strings.TrimSpace(req.ProjectID) != "" {
		project = req.ProjectID
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s.issue (
		id, workspace_id, project_id, title, description, status, priority,
		assignee_type, assignee_id, creator_id, code, rev, created_at
	) VALUES ($1::uuid, $2::uuid, $3::uuid, $4::text, $5::text, $6::text, $7::text,
		NULLIF($8::text, ''), $9::uuid, $10::uuid, $11::text, 1, $12::timestamptz)`, p.schema),
		id, req.WorkspaceID, project, req.Title, req.Description, req.Status, req.Priority,
		req.AssigneeType, nullableScopeUUID(req.AssigneeID), req.CreatorID, code, now)
	if err != nil {
		return SplitIssueCreateResult{}, ErrInternal()
	}
	p.mu.Lock()
	p.createdIDs = append(p.createdIDs, id)
	p.mu.Unlock()
	return SplitIssueCreateResult{
		ID: id, Code: code, Number: num, WorkspaceID: req.WorkspaceID, ProjectID: req.ProjectID,
		Title: req.Title, Status: req.Status, Priority: req.Priority,
		AssigneeType: req.AssigneeType, AssigneeID: req.AssigneeID, Rev: 1,
	}, nil
}

func (p *pgB3AIssuePort) Calls() []SplitIssueCreateRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]SplitIssueCreateRequest{}, p.calls...)
}

func TestPGSplitB3APrimaryIssueWriteAndRollbackIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	schema := "b3a_issue_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		t.Fatalf("create issue test schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schema))
	})
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s.issue (
		id uuid PRIMARY KEY, workspace_id uuid NOT NULL, project_id uuid, title text NOT NULL,
		description text, status text NOT NULL, priority text NOT NULL,
		assignee_type text, assignee_id uuid, creator_id uuid NOT NULL,
		code text NOT NULL, rev bigint NOT NULL, created_at timestamptz NOT NULL
	)`, schema)); err != nil {
		t.Fatalf("create issue test table: %v", err)
	}
	// The PostgreSQL source locker locks linked issue rows in public.issue.
	// An isolated collab_*_test database only applies collab migrations, so
	// provide the same minimal stub used by the B3B and batch-store fixtures.
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.issue (id uuid PRIMARY KEY)`); err != nil {
		t.Fatalf("create public.issue stub: %v", err)
	}
	port := &pgB3AIssuePort{schema: schema}
	epics := NewPGEpicStoreWithTx(pool, pool)
	solutions := NewPGSolutionStoreWithTx(pool, pool)
	stories := NewPGStoryStoreWithTx(pool, pool)
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Epics = epics
		deps.Solutions = solutions
		deps.Stories = stories
		deps.Batches = NewPGSplitBatchStoreWithTx(pool, pool)
		deps.SourceLocker = NewPGSplitSourceLocker(pool)
		delete(deps.Writers, SplitKindSubIssue)
		deps.Writers[SplitKindIssue] = NewSplitIssueWriter(pool, port)
	})
	splitB2UseFieldTemplate(t, env)

	req, baseline := env.eligibleRequirement("PG B3A requirement", nil)
	// Mirror the requirement and baseline rows referenced by the PG writer's
	// source-chain query and source lock.
	now := time.Now().UTC()
	if _, err := pool.Exec(ctx, `INSERT INTO collab.requirement (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		type, template_id, template_version, template_rev, title, owner, priority, values_json, roles_json, state, current_baseline
	) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, $5::bigint, $6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		'requirement', $8::uuid, 1, 1, $9::text, $10::uuid, 'high', '{}'::jsonb, '[]'::jsonb, 'in_development', $11::uuid)`,
		req.ID, req.Scope.TenantID, req.Scope.WorkspaceID, req.Scope.ProjectID, req.Rev, env.adminA, now,
		req.TemplateID, req.Title, env.memberA, baseline.ID); err != nil {
		t.Fatalf("insert mirror requirement: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO collab.baseline (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at,
		requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at
	) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, $5::bigint, $6::uuid, $6::uuid, $7::timestamptz, $7::timestamptz,
		$8::uuid, $9::bigint, 'confirmed', $10::text, '{}'::jsonb, 'default', '{}'::jsonb, '[]'::jsonb, $6::uuid, $7::timestamptz)`,
		baseline.ID, req.Scope.TenantID, req.Scope.WorkspaceID, req.Scope.ProjectID, baseline.Rev, env.adminA, now,
		req.ID, baseline.No, baseline.Title); err != nil {
		t.Fatalf("insert mirror baseline: %v", err)
	}
	epic, eerr := epics.Create(ctx, EpicRecord{
		Scope: req.Scope, Title: "PG B3A epic", State: TemplateStateInDevelopment,
		BaselineID: baseline.ID, RequirementID: req.ID, OwnerID: env.memberA,
	}, env.adminA, now)
	if eerr != nil {
		t.Fatalf("create PG epic: %+v", eerr)
	}
	seedPGStory := func(title string) StoryRecord {
		story, err := stories.Create(ctx, StoryRecord{
			Scope: req.Scope, EpicID: epic.ID, Type: StoryTypeUser, Title: title,
			Description: "Story body for " + title, State: TemplateStateInDevelopment,
			OwnerType: SplitOwnerTypeUser, OwnerID: env.memberA, Followers: []string{env.leadA},
			Criteria: []string{"Story acceptance"}, Custom: map[string]any{"note": "keep"}, BaselineID: baseline.ID,
		}, env.adminA, now)
		if err != nil {
			t.Fatalf("create PG story %s: %+v", title, err)
		}
		return story
	}

	t.Run("default story split commits one issue, work_link, origin and event", func(t *testing.T) {
		story := seedPGStory("PG B3A story")
		options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindIssue)}
		batch := splitB2NewBatch(t, env, SplitSourceStory, story.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		node := splitTestNode("i1", "", SplitKindIssue, "PG B3A primary issue")
		node.Fields.Description = "PG issue body"
		node.Fields.Criteria = []string{"PG issue acceptance"}
		node.Fields.Priority = "high"
		node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: env.memberA}
		node.Fields.Followers = []string{env.leadA}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{node}, steps, false), http.StatusOK)
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
			t.Fatalf("PG B3A committed = %+v", committed)
		}
		item := committed.Result[0]
		if item.Kind != SplitKindIssue || item.ParentID != nil || item.Code == "" {
			t.Fatalf("PG B3A result = %+v", item)
		}
		calls := port.Calls()
		if len(calls) != 1 || !calls[0].SuppressRun || calls[0].Status != "todo" || calls[0].Priority != "high" ||
			calls[0].AssigneeType != SplitOwnerTypeUser || calls[0].AssigneeID != env.memberA ||
			!reflect.DeepEqual(calls[0].Followers, []string{env.leadA}) {
			t.Fatalf("PG port calls = %+v", calls)
		}
		var dbTitle, dbDesc, dbStatus, dbPriority, dbAssigneeType, dbAssigneeID, dbCreator string
		err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT title, COALESCE(description, ''), status, priority,
			COALESCE(assignee_type, ''), COALESCE(assignee_id::text, ''), creator_id::text FROM %s.issue WHERE id = $1::uuid`, schema), item.ID).Scan(
			&dbTitle, &dbDesc, &dbStatus, &dbPriority, &dbAssigneeType, &dbAssigneeID, &dbCreator)
		if err != nil {
			t.Fatalf("load port-created issue: %v", err)
		}
		if dbTitle != "PG B3A primary issue" || dbStatus != "todo" || dbPriority != "high" || dbAssigneeType != SplitOwnerTypeUser ||
			dbAssigneeID != env.memberA || dbCreator != env.memberA {
			t.Fatalf("PG issue row = title=%q desc=%q status=%q priority=%q type=%q assignee=%q creator=%q", dbTitle, dbDesc, dbStatus, dbPriority, dbAssigneeType, dbAssigneeID, dbCreator)
		}
		for _, want := range []string{storyCodeForID(story.ID), "PG issue body", "PG issue acceptance", splitRequirementCodeForID(req.ID), epic.Code, baseline.ID, "/collab/stories/" + story.ID} {
			if !strings.Contains(dbDesc, want) {
				t.Fatalf("PG issue description missing %q:\n%s", want, dbDesc)
			}
		}
		var linkCount, primaryCount, originCount, eventCount, outboxCount int
		if err := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE is_primary) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid`, env.tenantA, story.ID, item.ID).Scan(&linkCount, &primaryCount); err != nil {
			t.Fatalf("query PG work_link: %v", err)
		}
		if linkCount != 1 || primaryCount != 1 {
			t.Fatalf("PG work_link = total %d primary %d", linkCount, primaryCount)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND kind = 'issue' AND parent_kind = 'story' AND parent_id = $3::uuid AND target_id = $4::uuid`, env.tenantA, committed.ID, story.ID, item.ID).Scan(&originCount); err != nil {
			t.Fatalf("query PG origin: %v", err)
		}
		if originCount != 1 {
			t.Fatalf("PG issue origins = %d", originCount)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text AND type = 'split.confirmed'`, env.tenantA, "split:"+committed.ID).Scan(&eventCount); err != nil {
			t.Fatalf("query PG event: %v", err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id IN (SELECT id FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text)`, env.tenantA, "split:"+committed.ID).Scan(&outboxCount); err != nil {
			t.Fatalf("query PG outbox: %v", err)
		}
		if eventCount != 1 || outboxCount != 1 {
			t.Fatalf("PG split event/outbox = %d/%d", eventCount, outboxCount)
		}

		// Trace issue root through PG work_link, story, epic and requirement.
		env.issues.SetIssue(StoryIssue{
			ID: item.ID, TenantID: env.tenantA, WorkspaceID: req.Scope.WorkspaceID, ProjectID: req.Scope.ProjectID,
			Title: "PG B3A primary issue", Status: "todo", Number: 1, Code: item.Code, Rev: 1,
			AssigneeType: SplitOwnerTypeUser, AssigneeID: env.memberA,
		})
		trace := env.getTrace(t, humanP(env.memberA), SplitKindIssue, item.ID)
		if len(trace.Nodes) != 4 || len(trace.Edges) != 3 {
			t.Fatalf("PG issue trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
		}
		assertTraceNode(t, trace, SplitKindIssue, item.ID, "PG B3A primary issue", item.Code)
		assertTraceNode(t, trace, SplitKindStory, story.ID, "PG B3A story", storyCodeForID(story.ID))
		assertTraceNode(t, trace, SplitKindEpic, epic.ID, "PG B3A epic", epic.Code)
		assertTraceNode(t, trace, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	})

	t.Run("fault after issue write rolls back issue, work_link, origin, event and outbox", func(t *testing.T) {
		story := seedPGStory("PG B3A rollback story")
		options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindIssue)}
		batch := splitB2NewBatch(t, env, SplitSourceStory, story.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		node := splitTestNode("i1", "", SplitKindIssue, "PG B3A rollback issue")
		node.Fields.Description = "PG rollback issue body"
		node.Fields.Criteria = []string{"PG rollback criterion"}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{node}, steps, false), http.StatusOK)
		confirmKey := uuid.NewString()
		eventsBefore := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, env.tenantA)
		outboxBefore := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, env.tenantA)
		originsBefore := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantA)
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, LocalID: "i1", Kind: SplitKindIssue}, nil)
		rec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, rec, http.StatusServiceUnavailable, "FAULT_INJECTED")
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, env.tenantA); got != eventsBefore {
			t.Fatalf("rollback changed events: %d -> %d", eventsBefore, got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, env.tenantA); got != outboxBefore {
			t.Fatalf("rollback changed outbox: %d -> %d", outboxBefore, got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid`, env.tenantA); got != originsBefore {
			t.Fatalf("rollback changed origins: %d -> %d", originsBefore, got)
		}
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title = $1::text`, schema), "PG B3A rollback issue"); got != 0 {
			t.Fatalf("rollback left issue rows: %d", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, env.tenantA, story.ID); got != 0 {
			t.Fatalf("rollback left work_link rows: %d", got)
		}
		stored, gerr := NewPGSplitBatchStore(pool).GetBatch(ctx, env.tenantA, review.ID)
		if gerr != nil || stored.Status != SplitBatchStatusReview || stored.Rev != review.Rev || len(stored.Result) != 0 {
			t.Fatalf("rollback mutated batch = %+v err=%+v", stored, gerr)
		}
		var receiptCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_receipt WHERE tenant_id = $1::uuid AND key = $2::text`, env.tenantA, confirmKey).Scan(&receiptCount); err != nil {
			t.Fatalf("query receipt: %v", err)
		}
		if receiptCount != 0 {
			t.Fatalf("rollback wrote receipt")
		}
		// Retry with the same key after clearing the fault creates exactly one issue and one event.
		env.faults.Clear()
		retry := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if retry.Status != SplitBatchStatusCommitted || len(retry.Result) != 1 || retry.Result[0].Kind != SplitKindIssue {
			t.Fatalf("rollback retry = %+v", retry)
		}
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title = $1::text`, schema), "PG B3A rollback issue"); got != 1 {
			t.Fatalf("retry issue rows = %d", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`, env.tenantA, story.ID, retry.Result[0].ID); got != 1 {
			t.Fatalf("retry primary link rows = %d", got)
		}
	})
}

func countPGTable(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

// ---- legacy generate_issue transaction wiring ----

type splitB3AFakeRow struct{}

func (splitB3AFakeRow) Scan(...any) error { return fmt.Errorf("fake tx row is unavailable") }

type splitB3AFakeTx struct {
	mu        sync.Mutex
	commits   int
	rollbacks int
	nested    int
}

func (t *splitB3AFakeTx) Begin(context.Context) (pgx.Tx, error) {
	t.mu.Lock()
	t.nested++
	t.mu.Unlock()
	return t, nil
}
func (t *splitB3AFakeTx) Commit(context.Context) error {
	t.mu.Lock()
	t.commits++
	t.mu.Unlock()
	return nil
}
func (t *splitB3AFakeTx) Rollback(context.Context) error {
	t.mu.Lock()
	t.rollbacks++
	t.mu.Unlock()
	return nil
}
func (t *splitB3AFakeTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, fmt.Errorf("fake tx copy is unavailable")
}
func (t *splitB3AFakeTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (t *splitB3AFakeTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (t *splitB3AFakeTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, fmt.Errorf("fake tx prepare is unavailable")
}
func (t *splitB3AFakeTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, fmt.Errorf("fake tx exec is unavailable")
}
func (t *splitB3AFakeTx) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, fmt.Errorf("fake tx query is unavailable")
}
func (t *splitB3AFakeTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return splitB3AFakeRow{}
}
func (t *splitB3AFakeTx) Conn() *pgx.Conn { return nil }

func (t *splitB3AFakeTx) counts() (int, int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.commits, t.rollbacks
}

type splitB3AFakeTxStarter struct {
	tx         *splitB3AFakeTx
	beginCalls int
}

func (s *splitB3AFakeTxStarter) Begin(context.Context) (pgx.Tx, error) {
	s.beginCalls++
	return s.tx, nil
}

type splitB3ATxCreator struct {
	*fakeCreatorUpstream
	mu             sync.Mutex
	txCalls        int
	txSeen         pgx.Tx
	txDescriptions map[string]string
}

func (f *splitB3ATxCreator) CreateUnassignedIssueTx(ctx context.Context, tx pgx.Tx, tenantID, actorID string, scope Scope, title, description string) (StoryIssue, *Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.txCalls++
	f.txSeen = tx
	if f.txDescriptions == nil {
		f.txDescriptions = map[string]string{}
	}
	id := uuid.NewString()
	issue := StoryIssue{
		ID: id, TenantID: tenantID, WorkspaceID: scope.WorkspaceID, ProjectID: scope.ProjectID,
		Title: title, Status: "todo", Number: 900 + f.txCalls, Code: fmt.Sprintf("MUL-%d", 900+f.txCalls), Rev: 1,
	}
	f.issues[id] = issue
	f.created = append(f.created, issue)
	f.txDescriptions[id] = description
	return issue, nil
}

func (f *splitB3ATxCreator) snapshot() (int, pgx.Tx, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	desc := ""
	if len(f.created) > 0 {
		desc = f.txDescriptions[f.created[len(f.created)-1].ID]
	}
	return f.txCalls, f.txSeen, desc
}

type splitB3AFailingStoryStore struct {
	*MemoryStoryStore
	seenTx pgx.Tx
}

func (s *splitB3AFailingStoryStore) ApplyDispatch(ctx context.Context, _ string, _ string, _ int64, _ StoryDispatchMutation, _ string, _ time.Time) (StoryRecord, *Error) {
	s.seenTx = contextTxFrom(ctx)
	return StoryRecord{}, ErrInternal()
}

func TestStoryLegacyGenerateIssueUsesTransactionalPort(t *testing.T) {
	t.Run("commits generate issue and dispatch in one transaction", func(t *testing.T) {
		tx := &splitB3AFakeTx{}
		starter := &splitB3AFakeTxStarter{tx: tx}
		var creator *splitB3ATxCreator
		h := newStoryHarnessWithDeps(t, func(deps *StoryDeps, h *storyHarness) {
			creator = &splitB3ATxCreator{fakeCreatorUpstream: &fakeCreatorUpstream{fakeStoryUpstream: h.upstream}}
			deps.Tx = starter
			deps.Upstream = creator
		})
		scope := h.proj1Scope()
		reqID, baselineID := h.seedReqBaseline(t, scope, "Legacy transactional requirement", "", "confirmed", false)
		epic := h.createEpic(t, h.memberA, baselineID)
		epicID := epic["id"].(string)
		rec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Legacy transactional story"})
		story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		storyID := story["id"].(string)

		rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
			"generate_issue": true, "title": "Legacy primary issue", "description": "Legacy body text",
		}), writeHeaders(h.nextKey("legacy-generate-tx"), "1"))
		dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
		txCalls, seenTx, desc := creator.snapshot()
		if starter.beginCalls != 1 || txCalls != 1 || seenTx != tx {
			t.Fatalf("legacy tx wiring = begins %d calls %d seen=%v want tx=%v", starter.beginCalls, txCalls, seenTx, tx)
		}
		commits, rollbacks := tx.counts()
		if commits != 1 || rollbacks != 0 {
			t.Fatalf("legacy tx commit/rollback = %d/%d, want 1/0", commits, rollbacks)
		}
		for _, want := range []string{storyCodeForID(storyID), "Legacy body text", splitRequirementCodeForID(reqID), baselineID, "/collab/stories/" + storyID, "/collab/requirements/" + reqID} {
			if !strings.Contains(desc, want) {
				t.Fatalf("legacy generated description missing %q:\n%s", want, desc)
			}
		}
		links := storyLinkList(t, dispatched)
		if len(links) != 1 || links[0]["issue_id"] != creator.created[0].ID || links[0]["primary"] != true {
			t.Fatalf("legacy generated links = %#v", links)
		}
	})

	t.Run("rolls back issue when dispatch fails", func(t *testing.T) {
		tx := &splitB3AFakeTx{}
		starter := &splitB3AFakeTxStarter{tx: tx}
		var creator *splitB3ATxCreator
		var failingStore *splitB3AFailingStoryStore
		h := newStoryHarnessWithDeps(t, func(deps *StoryDeps, h *storyHarness) {
			creator = &splitB3ATxCreator{fakeCreatorUpstream: &fakeCreatorUpstream{fakeStoryUpstream: h.upstream}}
			failingStore = &splitB3AFailingStoryStore{MemoryStoryStore: h.storyStore}
			deps.Stories = failingStore
			deps.Tx = starter
			deps.Upstream = creator
		})
		scope := h.proj1Scope()
		_, baselineID := h.seedReqBaseline(t, scope, "Legacy rollback requirement", "", "confirmed", false)
		epic := h.createEpic(t, h.memberA, baselineID)
		epicID := epic["id"].(string)
		rec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "Legacy rollback story"})
		rollbackStory := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
		rollbackStoryID := rollbackStory["id"].(string)

		rec = h.do(http.MethodPost, APIPrefix+"/stories/"+rollbackStoryID+"/dispatch", h.memberA, jsonBody(map[string]any{
			"generate_issue": true, "title": "Legacy rollback issue", "description": "Must roll back",
		}), writeHeaders(h.nextKey("legacy-generate-rollback"), "1"))
		assertError(t, rec, http.StatusInternalServerError, CodeInternal)
		txCalls, seenTx, _ := creator.snapshot()
		if starter.beginCalls != 1 || txCalls != 1 || seenTx != tx {
			t.Fatalf("rollback tx wiring = begins %d calls %d seen=%v want tx=%v", starter.beginCalls, txCalls, seenTx, tx)
		}
		commits, rollbacks := tx.counts()
		if commits != 0 || rollbacks == 0 {
			t.Fatalf("rollback tx commit/rollback = %d/%d, want 0/>0", commits, rollbacks)
		}
		if failingStore.seenTx != tx {
			t.Fatalf("ApplyDispatch context tx = %v, want %v", failingStore.seenTx, tx)
		}
		rollbackLinks, err := h.storyStore.ListLinks(context.Background(), scope.TenantID, rollbackStoryID)
		if err != nil || len(rollbackLinks) != 0 {
			t.Fatalf("rolled back dispatch links = %+v err=%+v", rollbackLinks, err)
		}
	})
}
