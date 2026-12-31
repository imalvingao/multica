package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// splitMemorySubIssueWriter mirrors the PostgreSQL SplitSubIssueWriter for
// in-memory HTTP lifecycle tests: it validates the locked story primary edge,
// uses the explicit issue port plan/description helpers and records a
// non-primary work_link without touching the primary edge.
type splitMemorySubIssueWriter struct {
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

func (w *splitMemorySubIssueWriter) Calls() []SplitTargetWriteRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]SplitTargetWriteRequest{}, w.calls...)
}

func (w *splitMemorySubIssueWriter) Description(issueID string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.descriptions[issueID]
}

func (w *splitMemorySubIssueWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	if w.descriptions == nil {
		w.descriptions = map[string]string{}
	}
	w.mu.Unlock()
	plan, perr := splitPlanSubIssueWrite(req)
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
	primaryID := ""
	primaryCount := 0
	for _, link := range links {
		if link.IssueID == "" || !link.Primary {
			continue
		}
		primaryCount++
		if primaryID == "" || link.IssueID < primaryID {
			primaryID = link.IssueID
		}
	}
	if primaryCount > 1 {
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story has more than one primary issue", "nodes["+req.Node.LocalID+"]")
	}
	if primaryCount == 0 || primaryID != req.Parent.ID {
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story primary issue does not match the sub-issue parent", "nodes["+req.Node.LocalID+"]")
	}
	parent, lerr := w.issues.LookupIssue(ctx, req.Scope.TenantID, req.Parent.ID)
	if lerr != nil {
		return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("story primary issue no longer exists", "existing_primary_id")
	}
	if parent.WorkspaceID != req.Scope.WorkspaceID {
		return SplitTargetWriteResult{}, ErrScopeMismatch("parent issue is outside the story workspace scope")
	}
	if parent.ParentIssueID != "" {
		return SplitTargetWriteResult{}, ErrInvalidEdge("primary issue must not itself be a sub-issue")
	}
	if !ScopeCovers(story.Scope, parent.Scope()) {
		return SplitTargetWriteResult{}, ErrScopeMismatch("parent issue is outside the story scope")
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
	description, derr := splitBuildSubIssueDescription(plan.Values, chain, parent.ID, parent.Code)
	if derr != nil {
		return SplitTargetWriteResult{}, splitWriterFieldError(req.Node, "description", derr)
	}
	w.mu.Lock()
	w.seq++
	number := 400 + w.seq
	id := uuid.NewString()
	code := fmt.Sprintf("MUL-%d", number)
	w.mu.Unlock()
	issue := StoryIssue{
		ID: id, TenantID: story.Scope.TenantID, WorkspaceID: story.Scope.WorkspaceID, ProjectID: parent.ProjectID,
		Title: plan.Values.Title, Status: "todo", Number: number, Code: code, Rev: 1,
		AssigneeType: plan.Values.OwnerType, AssigneeID: plan.Values.OwnerID, ParentIssueID: parent.ID,
	}
	w.issues.SetIssue(issue)
	w.mu.Lock()
	w.descriptions[id] = description
	w.mu.Unlock()

	now := time.Now().UTC()
	w.stories.mu.Lock()
	if w.stories.links == nil {
		w.stories.links = map[string]WorkLinkRecord{}
	}
	for _, link := range w.stories.links {
		if link.Scope.TenantID == story.Scope.TenantID && link.StoryID == story.ID && link.IssueID == id {
			w.stories.mu.Unlock()
			return SplitTargetWriteResult{}, ErrSplitAlreadyLinked("issue is already linked to the story", "nodes["+req.Node.LocalID+"]")
		}
	}
	linkID := uuid.NewString()
	w.stories.links[linkID] = WorkLinkRecord{
		ID: linkID, Scope: story.Scope, StoryID: story.ID, IssueID: id, Primary: false,
		Rev: 1, CreatedBy: plan.Actor, UpdatedBy: plan.Actor, CreatedAt: now, UpdatedAt: now,
	}
	w.stories.mu.Unlock()
	return SplitTargetWriteResult{ID: id, Code: code}, nil
}

type splitB3BTestEnv struct {
	*splitBatchTestEnv
	issueWriter *splitMemoryIssueWriter
	subWriter   *splitMemorySubIssueWriter
}

func newSplitB3BTestEnv(t *testing.T, configure func(*SplitDeps)) *splitB3BTestEnv {
	t.Helper()
	issueWriter := &splitMemoryIssueWriter{}
	subWriter := &splitMemorySubIssueWriter{}
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Writers[SplitKindIssue] = issueWriter
		deps.Writers[SplitKindSubIssue] = subWriter
		if configure != nil {
			configure(deps)
		}
	})
	splitB2UseFieldTemplate(t, env)
	issueWriter.issues = env.issues
	issueWriter.stories = env.stories
	issueWriter.epics = env.epics
	issueWriter.reqs = env.reqs
	issueWriter.baselines = env.baselines
	subWriter.issues = env.issues
	subWriter.stories = env.stories
	subWriter.epics = env.epics
	subWriter.reqs = env.reqs
	subWriter.baselines = env.baselines
	return &splitB3BTestEnv{splitBatchTestEnv: env, issueWriter: issueWriter, subWriter: subWriter}
}

var b3bIssueSeq int

func (e *splitB3BTestEnv) seedCodedIssue(projectID, code, title string) StoryIssue {
	e.t.Helper()
	b3bIssueSeq++
	issue := StoryIssue{
		ID: uuid.NewString(), TenantID: e.tenantA, WorkspaceID: e.wsA1, ProjectID: projectID,
		Title: title, Status: "todo", Number: 700 + b3bIssueSeq, Code: code, Rev: 1,
	}
	e.issues.SetIssue(issue)
	return issue
}

func (e *splitB3BTestEnv) seedRunsForIssue(issueID string, statuses ...string) []StoryRun {
	e.t.Helper()
	runs := make([]StoryRun, 0, len(statuses))
	for i, status := range statuses {
		run := StoryRun{
			ID: uuid.NewString(), TenantID: e.tenantA, IssueID: issueID,
			AgentID: uuid.NewString(), Status: status,
			CreatedAt: time.Date(2026, 12, 31, 10, 0, i, 0, time.UTC),
		}
		e.issues.SetRun(run)
		runs = append(runs, run)
	}
	return runs
}

func splitB3BSubIssueNode(localID, parentLocalID, title, memberA, leadA string) SplitNode {
	node := splitTestNode(localID, parentLocalID, SplitKindSubIssue, title)
	node.Fields.Description = "Sub-issue body for " + title
	node.Fields.Criteria = []string{"Sub-issue criterion " + localID}
	node.Fields.Priority = "medium"
	node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: memberA}
	node.Fields.Followers = []string{leadA}
	return node
}

func splitB3BIssueNode(localID, title, memberA, leadA string) SplitNode {
	node := splitTestNode(localID, "", SplitKindIssue, title)
	node.Fields.Description = "Issue body from story"
	node.Fields.Criteria = []string{"Issue criterion one", "Issue criterion two"}
	node.Fields.Priority = "high"
	node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: memberA}
	node.Fields.Followers = []string{leadA}
	return node
}

func splitB3BNewBatch(t *testing.T, env *splitB3BTestEnv, storyID string, rev int64, snapshot string, steps []SplitStep, includeChildren bool, existingPrimary string, wantStatus int) SplitBatch {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceStory, "id": storyID, "rev": rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": includeChildren,
	}
	if existingPrimary != "" {
		body["existing_primary_id"] = existingPrimary
	}
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	if wantStatus != http.StatusCreated {
		if wantStatus == http.StatusOK || wantStatus == http.StatusConflict || wantStatus == http.StatusBadRequest {
			return SplitBatch{}
		}
	}
	return splitDecodeBatch(t, rec, wantStatus)
}

func TestSplitB3BPrimaryWithTwoSubIssuesAndReadOnlyTrace(t *testing.T) {
	env := newSplitB3BTestEnv(t, nil)
	req, baseline := env.eligibleRequirement("B3B requirement", nil)
	epic := env.seedEpic(req, baseline.ID, "B3B epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "B3B story", TemplateStateInDevelopment, nil)

	options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	if !options.Allowed || len(options.Steps) != 1 || options.Steps[0].Kind != SplitKindIssue || !options.Steps[0].ManualAllowed {
		t.Fatalf("unlinked story options = %+v, want one manual issue step", options)
	}
	if len(options.Existing) != 0 {
		t.Fatalf("unlinked story existing = %+v", options.Existing)
	}

	steps := []SplitStep{splitManualStep(SplitKindIssue), splitManualStep(SplitKindSubIssue)}
	batch := splitB3BNewBatch(t, env, story.ID, options.SourceRev, options.SnapshotHash, steps, true, "", http.StatusCreated)
	nodes := []SplitNode{
		splitB3BIssueNode("i1", "B3B primary issue", env.memberA, env.leadA),
		splitB3BSubIssueNode("u1", "i1", "B3B sub-issue one", env.memberA, env.leadA),
		splitB3BSubIssueNode("u2", "i1", "B3B sub-issue two", env.memberA, env.leadA),
	}
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, true), http.StatusOK)
	if len(review.Violations) != 0 {
		t.Fatalf("one primary plus two sub-issues violations = %+v", review.Violations)
	}
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
		t.Fatalf("committed = %+v, want three targets", committed)
	}
	byKind := map[string][]SplitResultItem{}
	for _, item := range committed.Result {
		byKind[item.Kind] = append(byKind[item.Kind], item)
	}
	if len(byKind[SplitKindIssue]) != 1 || len(byKind[SplitKindSubIssue]) != 2 {
		t.Fatalf("result kinds = %+v, want one issue and two sub_issues", byKind)
	}
	primaryItem := byKind[SplitKindIssue][0]
	if primaryItem.ParentID != nil {
		t.Fatalf("primary result parent = %v, want nil", *primaryItem.ParentID)
	}
	issueWrites := env.issueWriter.Calls()
	if len(issueWrites) != 1 || issueWrites[0].Parent != nil || issueWrites[0].SourceID != story.ID {
		t.Fatalf("issue writer calls = %+v", issueWrites)
	}
	subWrites := env.subWriter.Calls()
	if len(subWrites) != 2 {
		t.Fatalf("sub-issue writer calls = %+v", subWrites)
	}
	subByTitle := map[string]SplitResultItem{}
	for _, item := range byKind[SplitKindSubIssue] {
		if item.ParentID == nil || *item.ParentID != primaryItem.ID || !ValidUUID(item.ID) || item.Code == "" {
			t.Fatalf("sub-issue result = %+v, want parent %s", item, primaryItem.ID)
		}
		issue, err := env.issues.LookupIssue(env.ctx, env.tenantA, item.ID)
		if err != nil {
			t.Fatalf("lookup sub-issue %s: %+v", item.ID, err)
		}
		if issue.ParentIssueID != primaryItem.ID || issue.ProjectID != env.projA || issue.Status != "todo" || issue.WorkspaceID != env.wsA1 {
			t.Fatalf("sub-issue row = %+v, want parent %s project %s", issue, primaryItem.ID, env.projA)
		}
		subByTitle[issue.Title] = item
		desc := env.subWriter.Description(item.ID)
		for _, want := range []string{
			"## 执行子单", "父主单：MUL-101", storyCodeForID(story.ID), story.Title,
			"Sub-issue body for", "Sub-issue criterion", splitRequirementCodeForID(req.ID),
			epic.Code, baseline.ID, "#1", parentLabel(env, primaryItem.ID),
			"/collab/stories/" + story.ID, "/collab/epics/" + epic.ID, "/collab/requirements/" + req.ID,
		} {
			if !strings.Contains(desc, want) {
				t.Fatalf("sub-issue description missing %q:\n%s", want, desc)
			}
		}
	}
	if _, ok := subByTitle["B3B sub-issue one"]; !ok {
		t.Fatalf("sub-issue titles = %+v", subByTitle)
	}
	if _, ok := subByTitle["B3B sub-issue two"]; !ok {
		t.Fatalf("sub-issue titles = %+v", subByTitle)
	}
	for _, write := range subWrites {
		if write.ExistingPrimaryID != "" || write.Parent == nil || write.Parent.Kind != SplitKindIssue || write.Parent.ID != primaryItem.ID || write.Parent.LocalID != "i1" {
			t.Fatalf("candidate sub-issue write = %+v", write)
		}
	}
	primaryIssue, _ := env.issues.LookupIssue(env.ctx, env.tenantA, primaryItem.ID)
	if primaryIssue.ParentIssueID != "" || primaryIssue.ProjectID != env.projA || primaryIssue.Title != "B3B primary issue" {
		t.Fatalf("primary issue row = %+v", primaryIssue)
	}

	links, lerr := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if lerr != nil || len(links) != 3 {
		t.Fatalf("story links = %+v err=%+v, want three links", links, lerr)
	}
	primaryLinks := 0
	for _, link := range links {
		if link.Primary {
			primaryLinks++
			if link.IssueID != primaryItem.ID {
				t.Fatalf("primary link = %+v, want issue %s", link, primaryItem.ID)
			}
		}
	}
	if primaryLinks != 1 {
		t.Fatalf("primary links = %d, want 1", primaryLinks)
	}

	// Options now report legacy primary/sub-issue semantics for existing links.
	appendOptions := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	if len(appendOptions.Steps) != 1 || appendOptions.Steps[0].Kind != SplitKindSubIssue {
		t.Fatalf("story with primary options steps = %+v, want sub_issue", appendOptions.Steps)
	}
	existingByID := map[string]SplitExisting{}
	for _, existing := range appendOptions.Existing {
		existingByID[existing.ID] = existing
	}
	if len(existingByID) != 3 || existingByID[primaryItem.ID].Kind != SplitKindIssue {
		t.Fatalf("options existing = %+v, want primary issue plus two sub_issues", appendOptions.Existing)
	}
	for _, item := range byKind[SplitKindSubIssue] {
		if existingByID[item.ID].Kind != SplitKindSubIssue {
			t.Fatalf("options existing sub-issue = %+v", existingByID[item.ID])
		}
	}

	// Read-only run summaries attach to visible issues and sub-issues.
	primaryRun := env.seedRunsForIssue(primaryItem.ID, "succeeded")[0]
	subRun := env.seedRunsForIssue(byKind[SplitKindSubIssue][0].ID, "running")[0]
	foreignRunID := uuid.NewString()
	env.issues.SetRun(StoryRun{
		ID: foreignRunID, TenantID: env.tenantB, IssueID: primaryItem.ID,
		AgentID: uuid.NewString(), Status: "failed", CreatedAt: time.Date(2026, 12, 31, 10, 5, 0, 0, time.UTC),
	})
	invalidRunID := "not-a-uuid"
	env.issues.SetRun(StoryRun{
		ID: invalidRunID, TenantID: env.tenantA, IssueID: primaryItem.ID,
		AgentID: uuid.NewString(), Status: "failed", CreatedAt: time.Date(2026, 12, 31, 10, 6, 0, 0, time.UTC),
	})
	issuesBefore, runsBefore := env.issues.snapshot()
	reqBefore, rerr := env.reqs.GetByID(env.ctx, req.ID)
	if rerr != nil {
		t.Fatalf("reload requirement before trace: %+v", rerr)
	}
	linksBefore, _ := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)

	trace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, story.ID)
	assertTraceNode(t, trace, SplitKindIssue, primaryItem.ID, "B3B primary issue", primaryIssue.Code)
	for _, item := range byKind[SplitKindSubIssue] {
		issue, _ := env.issues.LookupIssue(env.ctx, env.tenantA, item.ID)
		assertTraceNode(t, trace, SplitKindSubIssue, item.ID, issue.Title, item.Code)
		assertTraceEdge(t, trace, SplitTraceEdge{
			From: splitTraceNodeKey(SplitKindSubIssue, item.ID), To: splitTraceNodeKey(SplitKindStory, story.ID),
			Type: "work_link", Primary: false,
		})
	}
	assertTraceEdge(t, trace, SplitTraceEdge{
		From: splitTraceNodeKey(SplitKindIssue, primaryItem.ID), To: splitTraceNodeKey(SplitKindStory, story.ID),
		Type: "work_link", Primary: true,
	})
	assertTraceNode(t, trace, SplitKindStory, story.ID, story.Title, storyCodeForID(story.ID))
	assertTraceNode(t, trace, SplitKindEpic, epic.ID, epic.Title, epic.Code)
	assertTraceNode(t, trace, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	assertTraceEdge(t, trace, SplitTraceEdge{
		From: splitTraceNodeKey(SplitKindStory, story.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID),
		Type: "epic_story", Primary: true,
	})
	assertTraceEdge(t, trace, SplitTraceEdge{
		From: splitTraceNodeKey(SplitKindEpic, epic.ID), To: splitTraceNodeKey(SplitSourceRequirement, req.ID),
		Type: "requirement_epic", Primary: true,
	})

	runNodes := map[string]SplitTraceNode{}
	for _, node := range trace.Nodes {
		if node.Kind == SplitTraceKindRun {
			runNodes[node.ID] = node
		}
	}
	if len(runNodes) != 2 {
		t.Fatalf("trace run nodes = %+v, want only the two valid tenant runs", runNodes)
	}
	if _, leaked := runNodes[foreignRunID]; leaked {
		t.Fatalf("trace leaked foreign tenant run %s", foreignRunID)
	}
	if _, leaked := runNodes[invalidRunID]; leaked {
		t.Fatalf("trace included invalid run id %s", invalidRunID)
	}
	for _, want := range []struct {
		run        StoryRun
		parent     SplitTraceNode
		parentKind string
	}{
		{primaryRun, primaryIssueTraceNodeForTest(primaryIssue), SplitKindIssue},
		{subRun, capTraceNodeByID(t, trace, SplitKindSubIssue, subRun.IssueID), SplitKindSubIssue},
	} {
		node, ok := runNodes[want.run.ID]
		if !ok {
			t.Fatalf("trace missing run %s; nodes=%+v", want.run.ID, trace.Nodes)
		}
		if node.Code != splitTraceRunCode(want.run.ID) || node.Title != "run "+want.run.Status ||
			node.Status != want.run.Status || node.Rev != 1 || node.URL != want.parent.URL {
			t.Fatalf("run node = %+v, parent=%+v", node, want.parent)
		}
		assertTraceEdge(t, trace, SplitTraceEdge{
			From: splitTraceNodeKey(want.parentKind, want.run.IssueID),
			To:   splitTraceNodeKey(SplitTraceKindRun, want.run.ID),
			Type: "run", Primary: false,
		})
	}

	// Reverse trace from a sub-issue reaches its parent story, sibling issues and baseline chain.
	reverse := env.getTrace(t, humanP(env.memberA), SplitKindIssue, byKind[SplitKindSubIssue][0].ID)
	assertTraceNode(t, reverse, SplitKindSubIssue, byKind[SplitKindSubIssue][0].ID, "B3B sub-issue one", byKind[SplitKindSubIssue][0].Code)
	assertTraceNode(t, reverse, SplitKindIssue, primaryItem.ID, "B3B primary issue", primaryIssue.Code)
	assertTraceNode(t, reverse, SplitKindStory, story.ID, story.Title, storyCodeForID(story.ID))
	assertTraceNode(t, reverse, SplitKindEpic, epic.ID, epic.Title, epic.Code)
	assertTraceNode(t, reverse, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	assertTraceEdge(t, reverse, SplitTraceEdge{
		From: splitTraceNodeKey(SplitKindSubIssue, byKind[SplitKindSubIssue][0].ID),
		To:   splitTraceNodeKey(SplitKindStory, story.ID),
		Type: "work_link", Primary: false,
	})

	issuesAfter, runsAfter := env.issues.snapshot()
	if !reflect.DeepEqual(issuesBefore, issuesAfter) || !reflect.DeepEqual(runsBefore, runsAfter) {
		t.Fatalf("trace mutated issue or run state")
	}
	reqAfter, rerr := env.reqs.GetByID(env.ctx, req.ID)
	if rerr != nil || !reflect.DeepEqual(reqBefore, reqAfter) {
		t.Fatalf("trace mutated requirement: before=%+v after=%+v err=%+v", reqBefore, reqAfter, rerr)
	}
	linksAfter, _ := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if !reflect.DeepEqual(linksBefore, linksAfter) {
		t.Fatalf("trace mutated work_link rows")
	}
}

func primaryIssueTraceNodeForTest(issue StoryIssue) SplitTraceNode {
	return splitIssueTraceNode(issue, SplitKindIssue)
}

func capTraceNodeByID(t *testing.T, trace SplitTraceResponse, kind, id string) SplitTraceNode {
	t.Helper()
	for _, node := range trace.Nodes {
		if node.Kind == kind && node.ID == id {
			return node
		}
	}
	t.Fatalf("trace missing node %s/%s in %+v", kind, id, trace.Nodes)
	return SplitTraceNode{}
}

func parentLabel(env *splitB3BTestEnv, issueID string) string {
	issue, err := env.issues.LookupIssue(env.ctx, env.tenantA, issueID)
	if err != nil {
		return issueID
	}
	if strings.TrimSpace(issue.Code) == "" {
		return issueID
	}
	return issue.Code
}

func TestSplitB3BAppendSubIssuesToLegacyPrimary(t *testing.T) {
	env := newSplitB3BTestEnv(t, nil)
	req, baseline := env.eligibleRequirement("B3B append requirement", nil)
	epic := env.seedEpic(req, baseline.ID, "B3B append epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "B3B append story", TemplateStateInDevelopment, nil)
	primary := env.seedCodedIssue(env.projA, "MUL-101", "Legacy primary")
	secondary := env.seedCodedIssue(env.projA, "MUL-102", "Legacy secondary issue")

	updated, err := env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, story.Rev,
		StoryLinkMutation{SetIssue: true, IssueID: primary.ID, Primary: true}, env.adminA, env.nextNow())
	if err != nil {
		t.Fatalf("link legacy primary: %+v", err)
	}
	updated, err = env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, updated.Rev,
		StoryLinkMutation{SetIssue: true, IssueID: secondary.ID, Primary: false}, env.adminA, env.nextNow())
	if err != nil {
		t.Fatalf("link legacy secondary: %+v", err)
	}
	story = updated

	linksBefore, lerr := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if lerr != nil || len(linksBefore) != 2 {
		t.Fatalf("legacy links = %+v err=%+v", linksBefore, lerr)
	}
	primaryLinkBefore := workLinkForIssue(t, linksBefore, primary.ID)
	if !primaryLinkBefore.Primary {
		t.Fatalf("legacy primary link = %+v", primaryLinkBefore)
	}
	secondaryLinkBefore := workLinkForIssue(t, linksBefore, secondary.ID)
	if secondaryLinkBefore.Primary {
		t.Fatalf("legacy secondary link = %+v", secondaryLinkBefore)
	}

	options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	if !options.Allowed || len(options.Steps) != 1 || options.Steps[0].Kind != SplitKindSubIssue || !options.Steps[0].ManualAllowed {
		t.Fatalf("append options = %+v, want one manual sub_issue step", options)
	}
	existingKinds := map[string]string{}
	for _, existing := range options.Existing {
		existingKinds[existing.ID] = existing.Kind
	}
	if len(existingKinds) != 2 || existingKinds[primary.ID] != SplitKindIssue || existingKinds[secondary.ID] != SplitKindSubIssue {
		t.Fatalf("legacy existing kinds = %+v, want primary issue and secondary sub_issue", existingKinds)
	}

	steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
	batch := splitB3BNewBatch(t, env, story.ID, options.SourceRev, options.SnapshotHash, steps, false, primary.ID, http.StatusCreated)
	nodes := []SplitNode{
		splitB3BSubIssueNode("u1", "", "Append child one", env.memberA, env.leadA),
		splitB3BSubIssueNode("u2", "", "Append child two", env.memberA, env.leadA),
	}
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("append committed = %+v", committed)
	}
	firstIDs := map[string]bool{}
	for _, item := range committed.Result {
		if item.Kind != SplitKindSubIssue || item.ParentID == nil || *item.ParentID != primary.ID || item.Code == "" {
			t.Fatalf("append result = %+v, want sub_issue under %s", item, primary.ID)
		}
		firstIDs[item.ID] = true
		issue, ierr := env.issues.LookupIssue(env.ctx, env.tenantA, item.ID)
		if ierr != nil || issue.ParentIssueID != primary.ID || issue.ProjectID != env.projA || issue.Title == "" {
			t.Fatalf("appended issue = %+v err=%+v", issue, ierr)
		}
		desc := env.subWriter.Description(item.ID)
		for _, want := range []string{
			"父主单：MUL-101", primary.ID, storyCodeForID(story.ID), "Append child",
			splitRequirementCodeForID(req.ID), epic.Code, baseline.ID, story.Title,
			"/collab/stories/" + story.ID, "/collab/epics/" + epic.ID, "/collab/requirements/" + req.ID,
		} {
			if !strings.Contains(desc, want) {
				t.Fatalf("append description missing %q:\n%s", want, desc)
			}
		}
	}
	counters := map[string]int{}
	for _, item := range committed.Result {
		counters[item.ID] = 0
	}
	subWrites := env.subWriter.Calls()
	if len(subWrites) != 2 {
		t.Fatalf("sub writer calls = %+v", subWrites)
	}
	for _, write := range subWrites {
		if write.ExistingPrimaryID != primary.ID || write.Parent == nil || write.Parent.Kind != SplitKindIssue ||
			write.Parent.ID != primary.ID || write.Parent.LocalID != "" || write.SourceID != story.ID || write.SourceKind != SplitSourceStory {
			t.Fatalf("append write request = %+v", write)
		}
	}

	// The legacy primary edge is untouched and new links are non-primary.
	linksAfter, _ := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if len(linksAfter) != 4 {
		t.Fatalf("links after append = %+v, want four links", linksAfter)
	}
	if got := workLinkForIssue(t, linksAfter, primary.ID); !reflect.DeepEqual(got, primaryLinkBefore) {
		t.Fatalf("primary link changed: before=%+v after=%+v", primaryLinkBefore, got)
	}
	if got := workLinkForIssue(t, linksAfter, secondary.ID); !reflect.DeepEqual(got, secondaryLinkBefore) {
		t.Fatalf("secondary link changed: before=%+v after=%+v", secondaryLinkBefore, got)
	}
	primaryCount := 0
	for _, link := range linksAfter {
		if link.Primary {
			primaryCount++
		}
		if firstIDs[link.IssueID] && link.Primary {
			t.Fatalf("appended link must not be primary: %+v", link)
		}
	}
	if primaryCount != 1 {
		t.Fatalf("primary links after append = %d, want 1", primaryCount)
	}
	origins := env.store.Origins()
	if len(origins) != 2 {
		t.Fatalf("append origins = %+v", origins)
	}
	for _, origin := range origins {
		if origin.ParentKind != SplitKindIssue || origin.ParentID != primary.ID || origin.Kind != SplitKindSubIssue ||
			origin.BaselineID != baseline.ID || !firstIDs[origin.TargetID] {
			t.Fatalf("append origin = %+v", origin)
		}
	}

	// A second append adds another non-primary child without disturbing the primary edge.
	secondOptions := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	secondBatch := splitB3BNewBatch(t, env, story.ID, secondOptions.SourceRev, secondOptions.SnapshotHash, steps, false, primary.ID, http.StatusCreated)
	secondReview := splitDecodeBatch(t, env.putTree(t, secondBatch, uuid.NewString(), []SplitNode{splitB3BSubIssueNode("u1", "", "Append child three", env.memberA, env.leadA)}, steps, false), http.StatusOK)
	secondCommitted := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), secondReview, uuid.NewString(), secondReview.TreeHash, secondReview.SnapshotHash, secondReview.Rev), http.StatusOK)
	if len(secondCommitted.Result) != 1 || secondCommitted.Result[0].ParentID == nil || *secondCommitted.Result[0].ParentID != primary.ID {
		t.Fatalf("second append result = %+v", secondCommitted.Result)
	}
	linksAfterSecond, _ := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if len(linksAfterSecond) != 5 {
		t.Fatalf("links after second append = %d, want 5", len(linksAfterSecond))
	}
	if got := workLinkForIssue(t, linksAfterSecond, primary.ID); !reflect.DeepEqual(got, primaryLinkBefore) {
		t.Fatalf("primary link changed after second append: before=%+v after=%+v", primaryLinkBefore, got)
	}
	issuesBefore, _ := env.issues.snapshot()
	originsBefore := len(env.store.Origins())

	// Duplicate title against an existing linked sub-issue conflicts before write.
	dupOptions := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	dupBatch := splitB3BNewBatch(t, env, story.ID, dupOptions.SourceRev, dupOptions.SnapshotHash, steps, false, primary.ID, http.StatusCreated)
	dupReview := splitDecodeBatch(t, env.putTree(t, dupBatch, uuid.NewString(), []SplitNode{splitB3BSubIssueNode("u1", "", "Append child one", env.memberA, env.leadA)}, steps, false), http.StatusOK)
	dupRec := env.confirmBatch(t, humanP(env.memberA), dupReview, uuid.NewString(), dupReview.TreeHash, dupReview.SnapshotHash, dupReview.Rev)
	dupErr := assertError(t, dupRec, http.StatusConflict, "ALREADY_LINKED")
	if dupErr.Field == "" {
		t.Fatalf("duplicate append error field is empty: %+v", dupErr)
	}
	issuesAfter, _ := env.issues.snapshot()
	if !reflect.DeepEqual(issuesBefore, issuesAfter) {
		t.Fatalf("duplicate append created issues")
	}
	if len(env.store.Origins()) != originsBefore {
		t.Fatalf("duplicate append wrote origins")
	}

	// A different existing_primary_id is rejected by the guard before batch creation.
	mismatchBody := map[string]any{
		"source":              map[string]any{"kind": SplitSourceStory, "id": story.ID, "rev": dupOptions.SourceRev},
		"snapshot_hash":       dupOptions.SnapshotHash,
		"steps":               steps,
		"include_children":    false,
		"existing_primary_id": secondary.ID,
	}
	mismatch := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(mismatchBody), writeHeaders(uuid.NewString(), ""))
	assertError(t, mismatch, http.StatusConflict, "ALREADY_LINKED")
	missingPrimaryBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceStory, "id": story.ID, "rev": dupOptions.SourceRev},
		"snapshot_hash":    dupOptions.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	missingPrimary := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(missingPrimaryBody), writeHeaders(uuid.NewString(), ""))
	assertError(t, missingPrimary, http.StatusBadRequest, CodeInvalidField)

	// The writer itself re-verifies the locked primary edge against its parent.
	badWrite := SplitTargetWriteRequest{
		Identity: env.human(env.memberA), Scope: story.Scope, SourceKind: SplitSourceStory, SourceID: story.ID,
		BaselineID: baseline.ID, ExistingPrimaryID: secondary.ID,
		Node:   splitB3BSubIssueNode("u9", "", "Bad parent write", env.memberA, env.leadA),
		Parent: &SplitCreatedTarget{Kind: SplitKindIssue, ID: secondary.ID},
	}
	if _, werr := env.subWriter.CreateSplitTarget(env.ctx, nil, badWrite); werr == nil ||
		werr.Status != http.StatusConflict || werr.Code != "ALREADY_LINKED" {
		t.Fatalf("writer primary mismatch = %+v, want 409 ALREADY_LINKED", werr)
	}
}

func workLinkForIssue(t *testing.T, links []WorkLinkRecord, issueID string) WorkLinkRecord {
	t.Helper()
	for _, link := range links {
		if link.IssueID == issueID {
			return link
		}
	}
	t.Fatalf("work_link for issue %s not found in %+v", issueID, links)
	return WorkLinkRecord{}
}

func TestSplitB3BSubIssueWriterValidation(t *testing.T) {
	scope := Scope{Kind: ScopeKindProject, TenantID: "11111111-1111-4111-8111-111111111111", WorkspaceID: "22222222-2222-4222-8222-222222222222", ProjectID: "33333333-3333-4333-8333-333333333333"}
	sourceID := "44444444-4444-4444-8444-444444444444"
	baselineID := "55555555-5555-4555-8555-555555555555"
	actor := "66666666-6666-4666-8666-666666666666"
	primaryID := "77777777-7777-4777-8777-777777777777"
	validAppend := func() SplitTargetWriteRequest {
		node := splitTestNode("u1", "", SplitKindSubIssue, "Sub-issue title")
		node.Fields.Priority = "medium"
		return SplitTargetWriteRequest{
			Identity:          Identity{TenantID: scope.TenantID, UserID: actor, EffectiveUserID: actor, ActorType: "user", Source: "jwt"},
			Scope:             scope,
			SourceKind:        SplitSourceStory,
			SourceID:          sourceID,
			BaselineID:        baselineID,
			ExistingPrimaryID: primaryID,
			Node:              node,
			Parent:            &SplitCreatedTarget{Kind: SplitKindIssue, ID: primaryID},
		}
	}
	validCandidate := func() SplitTargetWriteRequest {
		req := validAppend()
		parentLocal := "i1"
		req.ExistingPrimaryID = ""
		req.Node.ParentLocalID = &parentLocal
		req.Parent = &SplitCreatedTarget{LocalID: "i1", Kind: SplitKindIssue, ID: primaryID}
		return req
	}
	if _, err := splitPlanSubIssueWrite(validAppend()); err != nil {
		t.Fatalf("valid append request rejected: %+v", err)
	}
	if _, err := splitPlanSubIssueWrite(validCandidate()); err != nil {
		t.Fatalf("valid candidate request rejected: %+v", err)
	}
	ptr := func(s string) *string { return &s }
	tests := []struct {
		name   string
		base   func() SplitTargetWriteRequest
		mutate func(*SplitTargetWriteRequest)
		status int
		code   string
		field  string
	}{
		{"wrong node kind", validAppend, func(r *SplitTargetWriteRequest) { r.Node.Kind = SplitKindIssue }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].kind"},
		{"wrong source kind", validAppend, func(r *SplitTargetWriteRequest) { r.SourceKind = SplitSourceEpic }, http.StatusBadRequest, CodeInvalidField, "source.kind"},
		{"missing parent", validAppend, func(r *SplitTargetWriteRequest) { r.Parent = nil }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].parent_local_id"},
		{"wrong parent kind", validAppend, func(r *SplitTargetWriteRequest) { r.Parent.Kind = SplitKindStory }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].parent_local_id"},
		{"invalid parent id", validAppend, func(r *SplitTargetWriteRequest) { r.Parent.ID = "not-a-uuid" }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].parent_local_id"},
		{"append missing existing primary", validAppend, func(r *SplitTargetWriteRequest) { r.ExistingPrimaryID = "" }, http.StatusConflict, "ALREADY_LINKED", "nodes[u1]"},
		{"append existing primary mismatch", validAppend, func(r *SplitTargetWriteRequest) {
			r.ExistingPrimaryID = "88888888-8888-4888-8888-888888888888"
		}, http.StatusConflict, "ALREADY_LINKED", "nodes[u1]"},
		{"candidate with existing primary", validCandidate, func(r *SplitTargetWriteRequest) { r.ExistingPrimaryID = primaryID }, http.StatusBadRequest, CodeInvalidField, "existing_primary_id"},
		{"candidate parent local mismatch", validCandidate, func(r *SplitTargetWriteRequest) { r.Node.ParentLocalID = ptr("i2") }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].parent_local_id"},
		{"candidate missing parent local", validCandidate, func(r *SplitTargetWriteRequest) { r.Parent.LocalID = "" }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].parent_local_id"},
		{"missing workspace scope", validAppend, func(r *SplitTargetWriteRequest) { r.Scope = Scope{Kind: ScopeKindTenant, TenantID: scope.TenantID} }, http.StatusBadRequest, CodeInvalidField, "scope"},
		{"missing source id", validAppend, func(r *SplitTargetWriteRequest) { r.SourceID = "" }, http.StatusBadRequest, CodeInvalidField, "source.id"},
		{"missing baseline", validAppend, func(r *SplitTargetWriteRequest) { r.BaselineID = "" }, http.StatusBadRequest, CodeInvalidField, "baseline_id"},
		{"agent actor", validAppend, func(r *SplitTargetWriteRequest) {
			r.Identity.ActorType = "agent"
			r.Identity.AgentID = actor
		}, http.StatusForbidden, CodeHumanRequired, ""},
		{"blank title", validAppend, func(r *SplitTargetWriteRequest) { r.Node.Fields.Title = "   " }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].fields.title"},
		{"bad priority", validAppend, func(r *SplitTargetWriteRequest) { r.Node.Fields.Priority = "p0" }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].fields.priority"},
		{"bad owner type", validAppend, func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: "squad", ID: actor}
		}, http.StatusBadRequest, CodeInvalidField, "nodes[u1].fields.owner.type"},
		{"bad follower", validAppend, func(r *SplitTargetWriteRequest) { r.Node.Fields.Followers = []string{"not-a-uuid"} }, http.StatusBadRequest, CodeInvalidField, "nodes[u1].fields.followers"},
		{"unknown custom field", validAppend, func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{"unknown": "x"}
		}, http.StatusBadRequest, CodeInvalidField, "nodes[u1].fields.custom.unknown"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := tc.base()
			tc.mutate(&req)
			_, err := splitPlanSubIssueWrite(req)
			if err == nil {
				t.Fatalf("expected %d/%s", tc.status, tc.code)
			}
			if err.Status != tc.status || err.Code != tc.code || (tc.field != "" && err.Field != tc.field) {
				t.Fatalf("error = %d/%s field=%q message=%q, want %d/%s field=%q", err.Status, err.Code, err.Field, err.Message, tc.status, tc.code, tc.field)
			}
		})
	}
}

func TestStoryB3BLegacyGenerateIssuePreservesExistingPrimary(t *testing.T) {
	var creator *splitB3ATxCreator
	tx := &splitB3AFakeTx{}
	starter := &splitB3AFakeTxStarter{tx: tx}
	h := newStoryHarnessWithDeps(t, func(deps *StoryDeps, h *storyHarness) {
		creator = &splitB3ATxCreator{fakeCreatorUpstream: &fakeCreatorUpstream{fakeStoryUpstream: h.upstream}}
		deps.Tx = starter
		deps.Upstream = creator
	})
	scope := h.proj1Scope()
	_, baselineID := h.seedReqBaseline(t, scope, "B3B legacy requirement", "", "confirmed", false)
	epic := h.createEpic(t, h.memberA, baselineID)
	epicID := epic["id"].(string)
	rec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "B3B legacy story"})
	story := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	storyID := story["id"].(string)

	// First generation creates the single primary issue and link.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"generate_issue": true, "title": "B3B generated primary", "description": "First generated body",
	}), writeHeaders(h.nextKey("b3b-generate-first"), "1"))
	dispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	links := storyLinkList(t, dispatched)
	if len(links) != 1 || links[0]["primary"] != true {
		t.Fatalf("first generate links = %#v", links)
	}
	primaryID, _ := links[0]["issue_id"].(string)
	if len(creator.created) != 1 || creator.created[0].ID != primaryID {
		t.Fatalf("created issues = %#v", creator.created)
	}

	// A second generate_issue must fail closed with the existing primary id and create nothing.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+storyID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"generate_issue": true, "title": "B3B second generated primary", "description": "Must not create",
	}), writeHeaders(h.nextKey("b3b-generate-second"), "2"))
	err := assertError(t, rec, http.StatusConflict, "ALREADY_LINKED")
	if err.Field != "issue" || !strings.Contains(err.Message, primaryID) {
		t.Fatalf("second generate error = %+v, want existing primary %s", err, primaryID)
	}
	if txCalls, _, _ := creator.snapshot(); txCalls != 1 {
		t.Fatalf("second generate called creator %d times, want 1 total", txCalls)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/stories/"+storyID, h.memberA, "", nil)
	current := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if current["rev"] != float64(2) {
		t.Fatalf("story rev after rejected generate = %v, want 2", current["rev"])
	}
	linksAfter := storyLinkList(t, current)
	if len(linksAfter) != 1 || linksAfter[0]["issue_id"] != primaryID || linksAfter[0]["primary"] != true {
		t.Fatalf("links after rejected generate = %#v", linksAfter)
	}

	// A story whose primary was linked through the legacy manual path also blocks generate_issue.
	manualStoryRec := h.createStory(h.memberA, map[string]any{"scope": scope, "epic": epicID, "title": "B3B manual primary story"})
	manualStory := requirementData(t, decodeSuccess(t, manualStoryRec, http.StatusCreated))
	manualStoryID := manualStory["id"].(string)
	manualPrimary := h.upstream.addIssue(scope, "B3B manual primary", "todo")
	manualSub := h.upstream.addIssue(scope, "B3B manual sub issue", "todo")
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+manualStoryID+"/links", h.memberA, jsonBody(map[string]any{
		"issue": manualPrimary.ID, "primary": true,
	}), writeHeaders(h.nextKey("b3b-manual-link"), "1"))
	linked := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	manualLinks := storyLinkList(t, linked)
	if len(manualLinks) != 1 || manualLinks[0]["issue_id"] != manualPrimary.ID || manualLinks[0]["primary"] != true {
		t.Fatalf("manual primary links = %#v", manualLinks)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+manualStoryID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"generate_issue": true, "title": "B3B blocked generate", "description": "Must not create",
	}), writeHeaders(h.nextKey("b3b-manual-generate"), "2"))
	err = assertError(t, rec, http.StatusConflict, "ALREADY_LINKED")
	if err.Field != "issue" || !strings.Contains(err.Message, manualPrimary.ID) {
		t.Fatalf("manual primary generate error = %+v, want existing primary %s", err, manualPrimary.ID)
	}
	if txCalls, _, _ := creator.snapshot(); txCalls != 1 {
		t.Fatalf("manual primary generate called creator %d times, want 1 total", txCalls)
	}
	// Legacy manual dispatch with the primary and sub-issues keeps working.
	rec = h.do(http.MethodPost, APIPrefix+"/stories/"+manualStoryID+"/dispatch", h.memberA, jsonBody(map[string]any{
		"issue": manualPrimary.ID, "sub_issues": []string{manualSub.ID},
	}), writeHeaders(h.nextKey("b3b-manual-dispatch"), "2"))
	manualDispatched := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	manualAfter := storyLinkList(t, manualDispatched)
	primaryCount, subLinked := 0, false
	for _, link := range manualAfter {
		if link["issue_id"] == manualPrimary.ID && link["primary"] == true {
			primaryCount++
		}
		if link["issue_id"] == manualSub.ID && link["primary"] == false {
			subLinked = true
		}
	}
	if primaryCount != 1 || !subLinked || len(manualAfter) != 2 {
		t.Fatalf("manual dispatch links = %#v, want primary plus sub-issue", manualAfter)
	}
	if manualDispatched["rev"] != float64(3) {
		t.Fatalf("manual dispatch story rev = %v, want 3", manualDispatched["rev"])
	}
}

func TestSplitB3BAppendRejectsStalePrimarySnapshot(t *testing.T) {
	env := newSplitB3BTestEnv(t, nil)
	req, baseline := env.eligibleRequirement("B3B stale requirement", nil)
	epic := env.seedEpic(req, baseline.ID, "B3B stale epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "B3B stale story", TemplateStateInDevelopment, nil)
	primary := env.seedCodedIssue(env.projA, "MUL-201", "Stale primary")
	replacement := env.seedCodedIssue(env.projA, "MUL-202", "Replacement primary")
	updated, err := env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, story.Rev,
		StoryLinkMutation{SetIssue: true, IssueID: primary.ID, Primary: true}, env.adminA, env.nextNow())
	if err != nil {
		t.Fatalf("link primary: %+v", err)
	}
	story = updated

	options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
	steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
	batch := splitB3BNewBatch(t, env, story.ID, options.SourceRev, options.SnapshotHash, steps, false, primary.ID, http.StatusCreated)
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{splitB3BSubIssueNode("u1", "", "Stale child", env.memberA, env.leadA)}, steps, false), http.StatusOK)
	issuesBefore, _ := env.issues.snapshot()

	// Replacing the story's primary through the legacy manual path changes the
	// story rev, so the prepared batch snapshot is stale and must fail closed.
	if _, err := env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, story.Rev,
		StoryLinkMutation{SetIssue: true, IssueID: replacement.ID, Primary: true}, env.adminA, env.nextNow()); err != nil {
		t.Fatalf("replace primary: %+v", err)
	}
	rec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
	assertError(t, rec, http.StatusConflict, "BASELINE_CHANGED")
	issuesAfter, _ := env.issues.snapshot()
	if !reflect.DeepEqual(issuesBefore, issuesAfter) {
		t.Fatalf("stale append created issue rows")
	}
	if len(env.store.Origins()) != 0 {
		t.Fatalf("stale append wrote origins")
	}
	links, _ := env.stories.ListLinks(env.ctx, env.tenantA, story.ID)
	if len(links) != 2 || len(env.store.Origins()) != 0 {
		t.Fatalf("links after stale append = %+v", links)
	}
	if got := workLinkForIssue(t, links, replacement.ID); !got.Primary {
		t.Fatalf("replacement link = %+v, want primary", got)
	}
	if got := workLinkForIssue(t, links, primary.ID); got.Primary {
		t.Fatalf("demoted link = %+v, want non-primary", got)
	}
}

type pgB3BIssuePort struct {
	mu         sync.Mutex
	schema     string
	next       int
	calls      []SplitIssueCreateRequest
	createdIDs []string
}

func (p *pgB3BIssuePort) CreateIssueTx(ctx context.Context, tx pgx.Tx, req SplitIssueCreateRequest) (SplitIssueCreateResult, *Error) {
	if tx == nil {
		return SplitIssueCreateResult{}, ErrInternal()
	}
	p.mu.Lock()
	p.next++
	num := 300 + p.next
	p.calls = append(p.calls, req)
	p.mu.Unlock()
	id := uuid.NewString()
	code := fmt.Sprintf("MUL-%d", num)
	now := time.Now().UTC()
	var project, parent any
	if strings.TrimSpace(req.ProjectID) != "" {
		project = req.ProjectID
	}
	if strings.TrimSpace(req.ParentIssueID) != "" {
		parent = req.ParentIssueID
	}
	_, err := tx.Exec(ctx, fmt.Sprintf(`INSERT INTO %s.issue (
		id, workspace_id, project_id, parent_issue_id, title, description, status, priority,
		assignee_type, assignee_id, creator_id, code, number, rev, created_at
	) VALUES ($1::uuid, $2::uuid, $3::uuid, $4::uuid, $5::text, $6::text, $7::text, $8::text,
		NULLIF($9::text, ''), $10::uuid, $11::uuid, $12::text, $13::int, 1, $14::timestamptz)`, p.schema),
		id, req.WorkspaceID, project, parent, req.Title, req.Description, req.Status, req.Priority,
		req.AssigneeType, nullableScopeUUID(req.AssigneeID), req.CreatorID, code, num, now)
	if err != nil {
		return SplitIssueCreateResult{}, ErrInternal()
	}
	p.mu.Lock()
	p.createdIDs = append(p.createdIDs, id)
	p.mu.Unlock()
	return SplitIssueCreateResult{
		ID: id, Code: code, Number: num, WorkspaceID: req.WorkspaceID, ProjectID: req.ProjectID,
		ParentIssueID: req.ParentIssueID, Title: req.Title, Status: req.Status, Priority: req.Priority,
		AssigneeType: req.AssigneeType, AssigneeID: req.AssigneeID, Rev: 1,
	}, nil
}

func (p *pgB3BIssuePort) Calls() []SplitIssueCreateRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]SplitIssueCreateRequest{}, p.calls...)
}

func splitB3BNewBatchFor(t *testing.T, env *splitBatchTestEnv, storyID string, rev int64, snapshot string, steps []SplitStep, includeChildren bool, existingPrimary string) SplitBatch {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceStory, "id": storyID, "rev": rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": includeChildren,
	}
	if existingPrimary != "" {
		body["existing_primary_id"] = existingPrimary
	}
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	return splitDecodeBatch(t, rec, http.StatusCreated)
}

func TestPGSplitB3BSubIssueIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	schema := "b3b_issue_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA %s`, schema)); err != nil {
		t.Fatalf("create issue test schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS %s CASCADE`, schema))
	})
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s.issue (
		id uuid PRIMARY KEY, workspace_id uuid NOT NULL, project_id uuid, parent_issue_id uuid,
		title text NOT NULL, description text, status text NOT NULL, priority text NOT NULL,
		assignee_type text, assignee_id uuid, creator_id uuid NOT NULL,
		code text NOT NULL, number int NOT NULL, rev bigint NOT NULL, created_at timestamptz NOT NULL
	)`, schema)); err != nil {
		t.Fatalf("create issue test table: %v", err)
	}
	var hadWorkspace bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.workspace') IS NOT NULL`).Scan(&hadWorkspace); err != nil {
		t.Fatalf("check public.workspace: %v", err)
	}
	if !hadWorkspace {
		if _, err := pool.Exec(ctx, `CREATE TABLE public.workspace (
			id uuid PRIMARY KEY, tenant_id uuid NOT NULL, issue_prefix text
		)`); err != nil {
			t.Fatalf("create public.workspace fixture: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS public.workspace`)
		})
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.issue (id uuid PRIMARY KEY)`); err != nil {
		t.Fatalf("create public.issue stub: %v", err)
	}
	port := &pgB3BIssuePort{schema: schema}
	epics := NewPGEpicStoreWithTx(pool, pool)
	solutions := NewPGSolutionStoreWithTx(pool, pool)
	stories := NewPGStoryStoreWithTx(pool, pool)
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Epics = epics
		deps.Solutions = solutions
		deps.Stories = stories
		deps.Batches = NewPGSplitBatchStoreWithTx(pool, pool)
		deps.SourceLocker = NewPGSplitSourceLocker(pool)
		deps.Writers[SplitKindIssue] = NewSplitIssueWriter(pool, port)
		deps.Writers[SplitKindSubIssue] = NewSplitSubIssueWriterWithSchema(pool, port, schema)
	})
	splitB2UseFieldTemplate(t, env)

	req, baseline := env.eligibleRequirement("PG B3B requirement", nil)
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
	if _, err := pool.Exec(ctx, `INSERT INTO public.workspace (id, tenant_id, issue_prefix)
		VALUES ($1::uuid, $2::uuid, 'MUL')
		ON CONFLICT (id) DO UPDATE SET tenant_id = EXCLUDED.tenant_id, issue_prefix = EXCLUDED.issue_prefix`,
		req.Scope.WorkspaceID, req.Scope.TenantID); err != nil {
		t.Fatalf("insert public.workspace fixture: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM public.workspace WHERE id = $1::uuid`, req.Scope.WorkspaceID)
	})
	epic, eerr := epics.Create(ctx, EpicRecord{
		Scope: req.Scope, Title: "PG B3B epic", State: TemplateStateInDevelopment,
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
	loadPGIssue := func(id string) (title, desc, parentID, code string, number int) {
		t.Helper()
		err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT title, COALESCE(description, ''), COALESCE(parent_issue_id::text, ''), code, number
			FROM %s.issue WHERE id = $1::uuid`, schema), id).Scan(&title, &desc, &parentID, &code, &number)
		if err != nil {
			t.Fatalf("load issue %s: %v", id, err)
		}
		return title, desc, parentID, code, number
	}

	t.Run("candidate primary with two sub-issues rolls back on fault and commits atomically on retry", func(t *testing.T) {
		story := seedPGStory("PG B3B candidate story")
		options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindIssue), splitManualStep(SplitKindSubIssue)}
		batch := splitB3BNewBatchFor(t, env, story.ID, options.SourceRev, options.SnapshotHash, steps, true, "")
		nodes := []SplitNode{
			splitB3BIssueNode("i1", "PG candidate primary", env.memberA, env.leadA),
			splitB3BSubIssueNode("u1", "i1", "PG candidate child one", env.memberA, env.leadA),
			splitB3BSubIssueNode("u2", "i1", "PG candidate child two", env.memberA, env.leadA),
		}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, true), http.StatusOK)
		if len(review.Violations) != 0 {
			t.Fatalf("candidate violations = %+v", review.Violations)
		}
		callsBefore := len(port.Calls())
		confirmKey := uuid.NewString()
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, LocalID: "u2", Kind: SplitKindSubIssue}, nil)
		rec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("confirm status=%d body=%s portCalls=%+v", rec.Code, rec.Body.String(), port.Calls()[callsBefore:])
		}
		assertError(t, rec, http.StatusServiceUnavailable, "FAULT_INJECTED")
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title LIKE 'PG candidate%%'`, schema)); got != 0 {
			t.Fatalf("rolled-back confirm left %d issue rows", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, env.tenantA, story.ID); got != 0 {
			t.Fatalf("rolled-back confirm left %d work_link rows", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantA, batch.ID); got != 0 {
			t.Fatalf("rolled-back confirm left %d origins", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text`, env.tenantA, "split:"+batch.ID); got != 0 {
			t.Fatalf("rolled-back confirm left %d events", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_receipt WHERE tenant_id = $1::uuid AND key = $2::text`, env.tenantA, confirmKey); got != 0 {
			t.Fatalf("rolled-back confirm left %d receipts", got)
		}
		stored, gerr := NewPGSplitBatchStore(pool).GetBatch(ctx, env.tenantA, batch.ID)
		if gerr != nil || stored.Status != SplitBatchStatusReview || stored.Rev != review.Rev || len(stored.Result) != 0 {
			t.Fatalf("batch after rollback = %+v err=%+v", stored, gerr)
		}
		env.faults.Clear()
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
			t.Fatalf("PG candidate committed = %+v", committed)
		}
		byKind := map[string][]SplitResultItem{}
		for _, item := range committed.Result {
			byKind[item.Kind] = append(byKind[item.Kind], item)
		}
		if len(byKind[SplitKindIssue]) != 1 || len(byKind[SplitKindSubIssue]) != 2 {
			t.Fatalf("PG candidate result kinds = %+v", byKind)
		}
		primaryItem := byKind[SplitKindIssue][0]
		if primaryItem.ParentID != nil {
			t.Fatalf("PG primary parent = %v", *primaryItem.ParentID)
		}
		calls := port.Calls()[callsBefore:]
		if len(calls) != 6 {
			t.Fatalf("PG candidate port calls = %d, want 3 rolled-back + 3 committed", len(calls))
		}
		for _, failedCall := range calls[:3] {
			if failedCall.Title != "PG candidate primary" && !strings.HasPrefix(failedCall.Title, "PG candidate child") {
				t.Fatalf("rolled-back call = %+v", failedCall)
			}
		}
		retryCalls := calls[3:]
		if retryCalls[0].ParentIssueID != "" || retryCalls[0].SuppressRun != true {
			t.Fatalf("PG primary port call = %+v", retryCalls[0])
		}
		for _, call := range retryCalls[1:] {
			if call.ParentIssueID != primaryItem.ID || call.SuppressRun != true || call.ProjectID != req.Scope.ProjectID {
				t.Fatalf("PG sub-issue port call = %+v, want parent %s", call, primaryItem.ID)
			}
		}
		primaryTitle, _, primaryParent, primaryCode, primaryNumber := loadPGIssue(primaryItem.ID)
		if primaryTitle != "PG candidate primary" || primaryParent != "" || primaryCode != primaryItem.Code {
			t.Fatalf("PG primary row = title=%q parent=%q code=%q", primaryTitle, primaryParent, primaryCode)
		}
		for _, item := range byKind[SplitKindSubIssue] {
			if item.ParentID == nil || *item.ParentID != primaryItem.ID {
				t.Fatalf("PG sub-issue result = %+v", item)
			}
			title, desc, parentID, code, _ := loadPGIssue(item.ID)
			if parentID != primaryItem.ID || code != item.Code || !strings.HasPrefix(title, "PG candidate child") {
				t.Fatalf("PG sub-issue row = title=%q parent=%q code=%q", title, parentID, code)
			}
			for _, want := range []string{
				"父主单：MUL-" + strconv.Itoa(primaryNumber), primaryItem.ID, storyCodeForID(story.ID), story.Title,
				splitRequirementCodeForID(req.ID), epic.Code, baseline.ID, "/collab/stories/" + story.ID,
				"/collab/epics/" + epic.ID, "/collab/requirements/" + req.ID, "Sub-issue body for PG candidate child",
			} {
				if !strings.Contains(desc, want) {
					t.Fatalf("PG sub-issue description missing %q:\n%s", want, desc)
				}
			}
		}
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title LIKE 'PG candidate%%'`, schema)); got != 3 {
			t.Fatalf("PG candidate issue rows = %d, want 3", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`, env.tenantA, story.ID, primaryItem.ID); got != 1 {
			t.Fatalf("PG primary link rows = %d", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary = false AND issue_id = ANY($3::uuid[])`, env.tenantA, story.ID, []string{byKind[SplitKindSubIssue][0].ID, byKind[SplitKindSubIssue][1].ID}); got != 2 {
			t.Fatalf("PG sub-issue link rows = %d, want 2 non-primary", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'story' AND parent_id = $3::uuid AND kind = 'issue' AND target_id = $4::uuid`, env.tenantA, batch.ID, story.ID, primaryItem.ID); got != 1 {
			t.Fatalf("PG primary origin rows = %d", got)
		}
		for _, item := range byKind[SplitKindSubIssue] {
			if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'issue' AND parent_id = $3::uuid AND kind = 'sub_issue' AND target_id = $4::uuid`, env.tenantA, batch.ID, primaryItem.ID, item.ID); got != 1 {
				t.Fatalf("PG sub-issue origin for %s = %d", item.ID, got)
			}
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text AND type = 'split.confirmed'`, env.tenantA, "split:"+batch.ID); got != 1 {
			t.Fatalf("PG candidate event rows = %d", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id IN (SELECT id FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2::text)`, env.tenantA, "split:"+batch.ID); got != 1 {
			t.Fatalf("PG candidate outbox rows = %d", got)
		}
	})

	t.Run("append sub-issues preserves the legacy primary edge", func(t *testing.T) {
		story := seedPGStory("PG B3B append story")
		options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		issueSteps := []SplitStep{splitManualStep(SplitKindIssue)}
		firstBatch := splitB3BNewBatchFor(t, env, story.ID, options.SourceRev, options.SnapshotHash, issueSteps, false, "")
		firstReview := splitDecodeBatch(t, env.putTree(t, firstBatch, uuid.NewString(), []SplitNode{splitB3BIssueNode("i1", "PG append primary", env.memberA, env.leadA)}, issueSteps, false), http.StatusOK)
		firstCommitted := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), firstReview, uuid.NewString(), firstReview.TreeHash, firstReview.SnapshotHash, firstReview.Rev), http.StatusOK)
		if len(firstCommitted.Result) != 1 || firstCommitted.Result[0].Kind != SplitKindIssue {
			t.Fatalf("PG append primary result = %+v", firstCommitted.Result)
		}
		primaryItem := firstCommitted.Result[0]
		recordPGIssue := func(item SplitResultItem, title string, number int) {
			t.Helper()
			env.issues.SetIssue(StoryIssue{
				ID: item.ID, TenantID: env.tenantA, WorkspaceID: req.Scope.WorkspaceID, ProjectID: req.Scope.ProjectID,
				Title: title, Status: "todo", Number: number, Code: item.Code, Rev: 1,
			})
		}
		recordPGIssue(primaryItem, "PG append primary", 301)
		var primaryLinkID string
		var primaryLinkRev int64
		if err := pool.QueryRow(ctx, `SELECT id::text, rev FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`,
			env.tenantA, story.ID, primaryItem.ID).Scan(&primaryLinkID, &primaryLinkRev); err != nil {
			t.Fatalf("load primary link: %v", err)
		}

		appendOptions := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		if len(appendOptions.Steps) != 1 || appendOptions.Steps[0].Kind != SplitKindSubIssue {
			t.Fatalf("PG append options steps = %+v", appendOptions.Steps)
		}
		steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
		batch := splitB3BNewBatchFor(t, env, story.ID, appendOptions.SourceRev, appendOptions.SnapshotHash, steps, false, primaryItem.ID)
		nodes := []SplitNode{
			splitB3BSubIssueNode("u1", "", "PG append child one", env.memberA, env.leadA),
			splitB3BSubIssueNode("u2", "", "PG append child two", env.memberA, env.leadA),
		}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
		callsBefore := len(port.Calls())
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
			t.Fatalf("PG append committed = %+v", committed)
		}
		appendCalls := port.Calls()[callsBefore:]
		if len(appendCalls) != 2 {
			t.Fatalf("PG append port calls = %d, want 2", len(appendCalls))
		}
		childIDs := make([]string, 0, 2)
		_, _, primaryParent, _, primaryNumber := loadPGIssue(primaryItem.ID)
		if primaryParent != "" {
			t.Fatalf("PG primary row parent = %q, want empty", primaryParent)
		}
		for i, item := range committed.Result {
			if item.Kind != SplitKindSubIssue || item.ParentID == nil || *item.ParentID != primaryItem.ID {
				t.Fatalf("PG append result = %+v", item)
			}
			if appendCalls[i].ParentIssueID != primaryItem.ID || appendCalls[i].SuppressRun != true {
				t.Fatalf("PG append port call = %+v", appendCalls[i])
			}
			title, desc, parentID, code, _ := loadPGIssue(item.ID)
			if parentID != primaryItem.ID || code != item.Code || !strings.HasPrefix(title, "PG append child") {
				t.Fatalf("PG appended row = title=%q parent=%q code=%q", title, parentID, code)
			}
			if !strings.Contains(desc, "父主单：MUL-"+strconv.Itoa(primaryNumber)) || !strings.Contains(desc, storyCodeForID(story.ID)) {
				t.Fatalf("PG append description missing parent/story:\n%s", desc)
			}
			childIDs = append(childIDs, item.ID)
		}
		var gotPrimaryLinkID string
		var gotPrimaryLinkRev int64
		if err := pool.QueryRow(ctx, `SELECT id::text, rev FROM collab.work_link
			WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`,
			env.tenantA, story.ID, primaryItem.ID).Scan(&gotPrimaryLinkID, &gotPrimaryLinkRev); err != nil {
			t.Fatalf("reload primary link: %v", err)
		}
		if gotPrimaryLinkID != primaryLinkID || gotPrimaryLinkRev != primaryLinkRev {
			t.Fatalf("primary link changed: id %q->%q rev %d->%d", primaryLinkID, gotPrimaryLinkID, primaryLinkRev, gotPrimaryLinkRev)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary = true`, env.tenantA, story.ID); got != 1 {
			t.Fatalf("PG primary link count = %d, want 1", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND is_primary = false AND issue_id = ANY($3::uuid[])`, env.tenantA, story.ID, childIDs); got != 2 {
			t.Fatalf("PG append link rows = %d, want 2 non-primary", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid AND parent_kind = 'issue' AND parent_id = $3::uuid AND kind = 'sub_issue'`, env.tenantA, batch.ID, primaryItem.ID); got != 2 {
			t.Fatalf("PG append origin rows = %d, want 2", got)
		}

		// Stale snapshot after replacing the primary rejects the prepared append batch.
		staleStory := seedPGStory("PG B3B stale story")
		staleOptions := env.optionsSnapshot(t, SplitSourceStory, staleStory.ID, humanP(env.memberA))
		seedPrimary := func(title string) SplitResultItem {
			b := splitB3BNewBatchFor(t, env, staleStory.ID, staleOptions.SourceRev, staleOptions.SnapshotHash, issueSteps, false, "")
			r := splitDecodeBatch(t, env.putTree(t, b, uuid.NewString(), []SplitNode{splitB3BIssueNode("i1", title, env.memberA, env.leadA)}, issueSteps, false), http.StatusOK)
			c := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), r, uuid.NewString(), r.TreeHash, r.SnapshotHash, r.Rev), http.StatusOK)
			return c.Result[0]
		}
		firstPrimary := seedPrimary("PG stale primary one")
		env.issues.SetIssue(StoryIssue{
			ID: firstPrimary.ID, TenantID: env.tenantA, WorkspaceID: req.Scope.WorkspaceID, ProjectID: req.Scope.ProjectID,
			Title: "PG stale primary one", Status: "todo", Number: 0, Code: firstPrimary.Code, Rev: 1,
		})
		// Replace the primary through the legacy story link mutation; the story rev
		// changes and the prepared append snapshot becomes stale.
		staleAppendOptions := env.optionsSnapshot(t, SplitSourceStory, staleStory.ID, humanP(env.memberA))
		staleBatch := splitB3BNewBatchFor(t, env, staleStory.ID, staleAppendOptions.SourceRev, staleAppendOptions.SnapshotHash, steps, false, firstPrimary.ID)
		staleReview := splitDecodeBatch(t, env.putTree(t, staleBatch, uuid.NewString(), []SplitNode{splitB3BSubIssueNode("u1", "", "PG stale child", env.memberA, env.leadA)}, steps, false), http.StatusOK)
		current, gerr := stories.GetByID(ctx, staleStory.ID)
		if gerr != nil {
			t.Fatalf("reload stale story: %+v", gerr)
		}
		if _, aerr := stories.ApplyLinks(ctx, req.Scope.TenantID, staleStory.ID, current.Rev,
			StoryLinkMutation{SetIssue: true, IssueID: uuid.NewString(), Primary: true}, env.adminA, time.Now().UTC()); aerr != nil {
			t.Fatalf("replace stale primary: %+v", aerr)
		}
		rec := env.confirmBatch(t, humanP(env.memberA), staleReview, uuid.NewString(), staleReview.TreeHash, staleReview.SnapshotHash, staleReview.Rev)
		assertError(t, rec, http.StatusConflict, "BASELINE_CHANGED")
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title = $1::text`, schema), "PG stale child"); got != 0 {
			t.Fatalf("stale append created %d issue rows", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantA, staleBatch.ID); got != 0 {
			t.Fatalf("stale append wrote %d origins", got)
		}

		// Duplicate title against an existing appended child conflicts before write.
		dupOptions := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		dupBatch := splitB3BNewBatchFor(t, env, story.ID, dupOptions.SourceRev, dupOptions.SnapshotHash, steps, false, primaryItem.ID)
		dupReview := splitDecodeBatch(t, env.putTree(t, dupBatch, uuid.NewString(), []SplitNode{splitB3BSubIssueNode("u1", "", "PG append child one", env.memberA, env.leadA)}, steps, false), http.StatusOK)
		dupRec := env.confirmBatch(t, humanP(env.memberA), dupReview, uuid.NewString(), dupReview.TreeHash, dupReview.SnapshotHash, dupReview.Rev)
		assertError(t, dupRec, http.StatusConflict, "ALREADY_LINKED")
		if got := countPGTable(t, ctx, pool, fmt.Sprintf(`SELECT count(*) FROM %s.issue WHERE title LIKE 'PG append child%%'`, schema)); got != 2 {
			t.Fatalf("duplicate append left %d child rows, want 2", got)
		}
		if got := countPGTable(t, ctx, pool, `SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantA, dupBatch.ID); got != 0 {
			t.Fatalf("duplicate append wrote %d origins", got)
		}
	})
}
