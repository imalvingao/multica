package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

// splitMemoryStoryWriter is the in-memory SplitTargetWriter for story nodes.
// It mirrors the PostgreSQL writer's validation and solution version pinning
// so HTTP lifecycle tests can run the real split routes without a database.
// The production writer is covered by TestPGSplitB2StoryWriterIntegration.
type splitMemoryStoryWriter struct {
	stories   *MemoryStoryStore
	epics     *MemoryEpicStore
	solutions *MemorySolutionStore
	mu        sync.Mutex
	calls     []SplitTargetWriteRequest
}

func (w *splitMemoryStoryWriter) Calls() []SplitTargetWriteRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]SplitTargetWriteRequest{}, w.calls...)
}

func (w *splitMemoryStoryWriter) CreateSplitTarget(ctx context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	w.mu.Unlock()
	plan, perr := splitPlanStoryWrite(req)
	if perr != nil {
		return SplitTargetWriteResult{}, perr
	}
	epic, gerr := w.epics.GetByID(ctx, plan.EpicID)
	if gerr != nil {
		if gerr.Code == CodeNotFound {
			return SplitTargetWriteResult{}, withEpicNotFoundField(ErrNotFound())
		}
		return SplitTargetWriteResult{}, gerr
	}
	if epic.Scope.TenantID != req.Scope.TenantID {
		return SplitTargetWriteResult{}, withEpicNotFoundField(ErrNotFound())
	}
	if epic.Archived() {
		return SplitTargetWriteResult{}, epicArchivedError()
	}
	if plan.ExpectedRequirementID != "" && epic.RequirementID != plan.ExpectedRequirementID {
		return SplitTargetWriteResult{}, ErrInvalidField("nodes["+req.Node.LocalID+"].parent_local_id", "parent epic does not belong to the split source")
	}
	solutions, lerr := w.solutions.List(ctx, req.Scope.TenantID, req.Scope, SolutionFilter{EpicID: plan.EpicID, IncludeArchive: true})
	if lerr != nil {
		return SplitTargetWriteResult{}, lerr
	}
	activeIDs := []string{}
	for _, solution := range solutions {
		if solution.Active && !solution.Archived() {
			activeIDs = append(activeIDs, solution.ID)
		}
	}
	refs, pinErr := splitPinStorySolutionRefs(activeIDs, req.Node.Fields.SolutionRefs, req.TemplateRequiresSolution, req.Node)
	if pinErr != nil {
		return SplitTargetWriteResult{}, pinErr
	}
	values := plan.Values
	created, cerr := w.stories.Create(ctx, StoryRecord{
		Scope:        req.Scope,
		EpicID:       plan.EpicID,
		Type:         values.Type,
		Title:        values.Title,
		Description:  values.Description,
		State:        EpicStateDraft,
		OwnerType:    values.OwnerType,
		OwnerID:      values.OwnerID,
		Followers:    values.Followers,
		SolutionRefs: refs,
		Criteria:     values.Criteria,
		Custom:       values.Custom,
		BaselineID:   req.BaselineID,
	}, plan.Actor, time.Now().UTC())
	if cerr != nil {
		return SplitTargetWriteResult{}, cerr
	}
	return SplitTargetWriteResult{ID: created.ID, Code: storyCodeForID(created.ID)}, nil
}

type splitB2TestEnv struct {
	*splitBatchTestEnv
	storyWriter *splitMemoryStoryWriter
	epicWriter  *splitMemoryEpicWriter
}

func splitB2TemplateConfig() TemplateConfig {
	cfg := splitTestTemplateConfig()
	cfg.Fields = []FieldDef{
		{Key: "note", Label: "Note", Type: FieldTypeText},
		{Key: "estimate", Label: "Estimate", Type: FieldTypeNumber},
		{Key: "channel", Label: "Channel", Type: FieldTypeSelect, Options: []string{"web", "api"}},
		{Key: "ratio", Label: "Ratio", Type: FieldTypeNumber},
	}
	return cfg
}

// splitB2UseFieldTemplate replaces the fixture template with one that defines
// custom fields used by story split tests.
func splitB2UseFieldTemplate(t *testing.T, env *splitBatchTestEnv) {
	t.Helper()
	env.template = env.seedTemplate("split workflow with custom fields", splitB2TemplateConfig())
}

func newSplitB2Env(t *testing.T) *splitB2TestEnv {
	t.Helper()
	storyWriter := &splitMemoryStoryWriter{}
	epicWriter := &splitMemoryEpicWriter{}
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Writers[SplitKindStory] = storyWriter
		deps.Writers[SplitKindEpic] = epicWriter
	})
	splitB2UseFieldTemplate(t, env)
	storyWriter.stories = env.stories
	storyWriter.epics = env.epics
	storyWriter.solutions = env.solutions
	epicWriter.store = env.epics
	return &splitB2TestEnv{
		splitBatchTestEnv: env,
		storyWriter:       storyWriter,
		epicWriter:        epicWriter,
	}
}

func splitB2NewBatch(t *testing.T, env *splitBatchTestEnv, kind, id string, rev int64, snapshot string, steps []SplitStep, wantStatus int) SplitBatch {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": kind, "id": id, "rev": rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": false,
	}
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	return splitDecodeBatch(t, rec, wantStatus)
}

func splitB2SortedCopy(in []string) []string {
	out := append([]string{}, in...)
	sort.Strings(out)
	return out
}

func splitB2PrefillRefs(t *testing.T, options SplitOptionsResponse) []string {
	t.Helper()
	raw, ok := options.Prefill["solution_refs"]
	if !ok {
		t.Fatalf("options prefill missing solution_refs: %+v", options.Prefill)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("marshal prefill solution_refs: %v", err)
	}
	var refs []string
	if err := json.Unmarshal(encoded, &refs); err != nil {
		t.Fatalf("decode prefill solution_refs: %v raw=%s", err, encoded)
	}
	return splitB2SortedCopy(refs)
}

func splitB2StoryNodes(t *testing.T, ownerID, followerID string) []SplitNode {
	user := splitTestNode("s1", "", SplitKindStory, "User checks out")
	user.Fields.Type = SplitKindStoryTypeUser
	user.Fields.Description = "As a shopper I can pay with a saved card"
	user.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: ownerID}
	user.Fields.Followers = []string{followerID}
	user.Fields.Criteria = []string{"Saved card can be selected at checkout"}
	user.Fields.Custom = map[string]any{"note": "keep"}

	enabler := splitTestNode("s2", "", SplitKindStory, "Payment provider adapter")
	enabler.Fields.Type = SplitKindStoryTypeEnabler
	enabler.Fields.Description = "Adapter retries provider webhooks idempotently"
	enabler.Fields.Criteria = []string{"Duplicate webhook deliveries are ignored"}
	return []SplitNode{user, enabler}
}

func TestSplitStoryWriterValidation(t *testing.T) {
	writer := NewSplitStoryWriter(&noTxPGExecutor{})
	ident := Identity{TenantID: testUUID(t, 2), UserID: testUUID(t, 1), EffectiveUserID: testUUID(t, 1)}
	scope := Scope{Kind: ScopeKindProject, TenantID: testUUID(t, 2), WorkspaceID: testUUID(t, 3), ProjectID: testUUID(t, 4)}
	base := SplitTargetWriteRequest{
		Identity: ident, Scope: scope, SourceKind: SplitSourceEpic,
		SourceID: testUUID(t, 5), BaselineID: testUUID(t, 6),
		TemplateFields: []FieldDef{
			{Key: "estimate", Label: "Estimate", Type: FieldTypeNumber},
			{Key: "note", Label: "Note", Type: FieldTypeText},
		},
		Node: SplitNode{LocalID: "s1", Kind: SplitKindStory, Fields: SplitNodeFields{
			Title: "Valid story", Description: "Story description", Type: SplitKindStoryTypeUser,
			Criteria: []string{"criterion"},
		}},
	}
	mutate := func(fn func(*SplitTargetWriteRequest)) SplitTargetWriteRequest {
		out := base
		out.Node = base.Node
		out.Node.Fields = base.Node.Fields
		out.Node.Fields.Criteria = append([]string{}, base.Node.Fields.Criteria...)
		out.Node.Fields.Followers = nil
		out.Node.Fields.SolutionRefs = nil
		out.Node.Fields.Owner = nil
		out.Node.Fields.Custom = nil
		fn(&out)
		return out
	}
	childParent := "e1"
	cases := []struct {
		name   string
		req    SplitTargetWriteRequest
		status int
		code   string
		field  string
	}{
		{"wrong kind", mutate(func(r *SplitTargetWriteRequest) { r.Node.Kind = SplitKindEpic }), http.StatusBadRequest, CodeInvalidField, ""},
		{"root story for requirement source", mutate(func(r *SplitTargetWriteRequest) { r.SourceKind = SplitSourceRequirement }), http.StatusBadRequest, CodeInvalidField, ""},
		{"child story without created epic", mutate(func(r *SplitTargetWriteRequest) {
			r.SourceKind = SplitSourceRequirement
			r.Node.ParentLocalID = &childParent
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"child story with non-epic parent", mutate(func(r *SplitTargetWriteRequest) {
			r.SourceKind = SplitSourceRequirement
			r.Node.ParentLocalID = &childParent
			r.Parent = &SplitCreatedTarget{Kind: SplitKindStory, ID: testUUID(t, 7)}
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"child story without local parent", mutate(func(r *SplitTargetWriteRequest) {
			r.SourceKind = SplitSourceRequirement
			r.Parent = &SplitCreatedTarget{Kind: SplitKindEpic, ID: testUUID(t, 7)}
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"invalid scope", mutate(func(r *SplitTargetWriteRequest) { r.Scope = Scope{} }), http.StatusBadRequest, CodeInvalidField, ""},
		{"invalid source id", mutate(func(r *SplitTargetWriteRequest) { r.SourceID = "not-a-uuid" }), http.StatusBadRequest, CodeInvalidField, ""},
		{"invalid baseline", mutate(func(r *SplitTargetWriteRequest) { r.BaselineID = "not-a-uuid" }), http.StatusBadRequest, CodeInvalidField, ""},
		{"agent actor", mutate(func(r *SplitTargetWriteRequest) { r.Identity.UserID = "" }), http.StatusForbidden, CodeHumanRequired, ""},
		{"blank title", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Title = "  " }), http.StatusBadRequest, CodeInvalidField, ""},
		{"invalid story type", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Type = "epic" }), http.StatusBadRequest, CodeInvalidField, ""},
		{"invalid owner type", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: "team", ID: testUUID(t, 8)}
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"bad owner id", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: "bad"}
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"bad follower", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Followers = []string{"bad"} }), http.StatusBadRequest, CodeInvalidField, ""},
		{"blank criterion", mutate(func(r *SplitTargetWriteRequest) { r.Node.Fields.Criteria = []string{"  "} }), http.StatusBadRequest, CodeInvalidField, ""},
		{"oversized custom key", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{strings.Repeat("k", 129): "v"}
		}), http.StatusBadRequest, CodeInvalidField, ""},
		{"number custom object", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{"estimate": map[string]any{"bad": true}}
		}), http.StatusBadRequest, CodeInvalidField, "nodes[s1].fields.custom.estimate"},
		{"number custom string", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{"estimate": "three"}
		}), http.StatusBadRequest, CodeInvalidField, "nodes[s1].fields.custom.estimate"},
		{"unknown custom field", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{"undeclared": "value"}
		}), http.StatusBadRequest, CodeInvalidField, "nodes[s1].fields.custom.undeclared"},
		{"valid custom fields reach transaction", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Custom = map[string]any{"estimate": 3, "note": "keep"}
		}), http.StatusInternalServerError, CodeInternal, ""},
		{"missing transaction", mutate(func(r *SplitTargetWriteRequest) {}), http.StatusInternalServerError, CodeInternal, ""},
		{"agent owner reaches transaction", mutate(func(r *SplitTargetWriteRequest) {
			r.Node.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeAgent, ID: testUUID(t, 9)}
		}), http.StatusInternalServerError, CodeInternal, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := writer.CreateSplitTarget(context.Background(), nil, tc.req)
			if err == nil {
				t.Fatalf("expected error %d %s, got nil", tc.status, tc.code)
			}
			if err.Status != tc.status || err.Code != tc.code {
				t.Fatalf("error = %d %s (%s), want %d %s", err.Status, err.Code, err.Message, tc.status, tc.code)
			}
			if tc.field != "" && err.Field != tc.field {
				t.Fatalf("error field = %q, want %q", err.Field, tc.field)
			}
		})
	}
	nilWriter := NewSplitStoryWriter(nil)
	if _, err := nilWriter.CreateSplitTarget(context.Background(), nil, base); err == nil || err.Code != CodeInternal {
		t.Fatalf("nil writer error = %+v", err)
	}
}

func TestSplitPinStorySolutionRefs(t *testing.T) {
	activeA := testUUID(t, 73001)
	activeB := testUUID(t, 73002)
	stale := testUUID(t, 73003)
	node := SplitNode{LocalID: "s1", Kind: SplitKindStory}

	got, err := splitPinStorySolutionRefs([]string{activeB, activeA}, nil, false, node)
	if err != nil || !reflect.DeepEqual(got, splitB2SortedCopy([]string{activeA, activeB})) {
		t.Fatalf("auto pin = %v err=%+v", got, err)
	}
	got, err = splitPinStorySolutionRefs([]string{activeB, activeA}, []string{activeB, activeA}, true, node)
	if err != nil || !reflect.DeepEqual(got, splitB2SortedCopy([]string{activeA, activeB})) {
		t.Fatalf("explicit current refs = %v err=%+v", got, err)
	}
	got, err = splitPinStorySolutionRefs(nil, nil, false, node)
	if err != nil || len(got) != 0 || got == nil {
		t.Fatalf("optional empty refs = %#v err=%+v", got, err)
	}
	if _, err := splitPinStorySolutionRefs(nil, nil, true, node); err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != "SOLUTION_REQUIRED" || err.Field != "nodes[s1].fields.solution_refs" {
		t.Fatalf("required missing solution error = %+v", err)
	}
	for _, refs := range [][]string{
		{activeA},
		{activeA, stale},
		{stale},
		{activeA, activeA},
	} {
		if _, err := splitPinStorySolutionRefs([]string{activeA, activeB}, refs, false, node); err == nil || err.Status != http.StatusUnprocessableEntity || err.Code != "SOLUTION_REQUIRED" {
			t.Fatalf("stale refs %v error = %+v", refs, err)
		}
	}
	if _, err := splitPinStorySolutionRefs([]string{activeA}, []string{activeA}, false, node); err != nil {
		t.Fatalf("matching explicit refs error = %+v", err)
	}
}

func TestSplitB2CreateUserAndEnablerStoriesForEpic(t *testing.T) {
	env := newSplitB2Env(t)
	req, baseline := env.eligibleRequirement("Story split source", nil)
	epic := env.seedEpic(req, baseline.ID, "Checkout epic", TemplateStateInDevelopment)
	prod := env.seedSolution(epic, SolutionTypeProduct, "1", true, false)
	tech := env.seedSolution(epic, SolutionTypeTech, "1", true, false)
	activeRefs := splitB2SortedCopy([]string{prod.ID, tech.ID})

	options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if !options.Allowed {
		t.Fatalf("epic options blocked: %+v", options.Blockers)
	}
	if !reflect.DeepEqual(splitB2PrefillRefs(t, options), activeRefs) {
		t.Fatalf("epic prefill solution_refs = %v, want %v", splitB2PrefillRefs(t, options), activeRefs)
	}
	steps := []SplitStep{splitManualStep(SplitKindStory)}
	batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
	nodes := splitB2StoryNodes(t, env.memberA, env.leadA)
	nodes[0].Fields.SolutionRefs = append([]string{}, prod.ID, tech.ID)
	updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("committed = %+v", committed)
	}
	resultByLocal := map[string]SplitResultItem{}
	for _, item := range committed.Result {
		resultByLocal[item.LocalID] = item
		if !strings.HasPrefix(item.Code, "ST-") {
			t.Fatalf("story result code = %+v", item)
		}
	}
	calls := env.storyWriter.Calls()
	if len(calls) != 2 {
		t.Fatalf("story writer calls = %d, want 2", len(calls))
	}
	for _, call := range calls {
		if call.TemplateRequiresSolution {
			t.Fatalf("story writer template flag unexpectedly true: %+v", call)
		}
		if call.SourceKind != SplitSourceEpic || call.SourceID != epic.ID || call.BaselineID != baseline.ID {
			t.Fatalf("story writer request = %+v", call)
		}
	}

	stories, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{EpicID: epic.ID})
	if lerr != nil || len(stories) != 2 {
		t.Fatalf("stored stories = %+v err=%+v", stories, lerr)
	}
	userStory := findStoryByID(t, stories, resultByLocal["s1"].ID)
	enablerStory := findStoryByID(t, stories, resultByLocal["s2"].ID)
	for _, story := range []StoryRecord{userStory, enablerStory} {
		if story.EpicID != epic.ID || story.BaselineID != baseline.ID || story.State != EpicStateDraft || story.Rev != 1 {
			t.Fatalf("story base fields = %+v", story)
		}
		if story.CreatedBy != env.memberA || story.UpdatedBy != env.memberA {
			t.Fatalf("story audit fields = %+v", story)
		}
		if !reflect.DeepEqual(splitB2SortedCopy(story.SolutionRefs), activeRefs) {
			t.Fatalf("story solution refs = %v, want %v", story.SolutionRefs, activeRefs)
		}
	}
	if userStory.Type != StoryTypeUser || userStory.Title != "User checks out" ||
		userStory.Description != "As a shopper I can pay with a saved card" ||
		userStory.OwnerType != SplitOwnerTypeUser || userStory.OwnerID != env.memberA ||
		!reflect.DeepEqual(userStory.Followers, []string{env.leadA}) ||
		!reflect.DeepEqual(userStory.Criteria, []string{"Saved card can be selected at checkout"}) ||
		userStory.Custom["note"] != "keep" {
		t.Fatalf("user story fields = %+v", userStory)
	}
	if enablerStory.Type != StoryTypeEnabler || enablerStory.Title != "Payment provider adapter" ||
		enablerStory.Description != "Adapter retries provider webhooks idempotently" ||
		enablerStory.OwnerType != "" || enablerStory.OwnerID != "" ||
		!reflect.DeepEqual(enablerStory.Criteria, []string{"Duplicate webhook deliveries are ignored"}) {
		t.Fatalf("enabler story fields = %+v", enablerStory)
	}

	origins := env.store.Origins()
	if len(origins) != 2 {
		t.Fatalf("origins = %+v, want 2", origins)
	}
	for _, origin := range origins {
		if origin.Kind != SplitKindStory || origin.ParentKind != SplitKindEpic || origin.ParentID != epic.ID || origin.BaselineID != baseline.ID || origin.BatchID != committed.ID {
			t.Fatalf("origin = %+v", origin)
		}
		if origin.TargetID != userStory.ID && origin.TargetID != enablerStory.ID {
			t.Fatalf("origin target = %+v", origin)
		}
	}

	// Epic trace returns the epic, its requirement and both stories with
	// story -> epic and epic -> requirement edges.
	epicTrace := env.getTrace(t, humanP(env.memberA), SplitKindEpic, epic.ID)
	if len(epicTrace.Nodes) != 4 || len(epicTrace.Edges) != 3 {
		t.Fatalf("epic trace nodes=%+v edges=%+v", epicTrace.Nodes, epicTrace.Edges)
	}
	assertTraceNode(t, epicTrace, SplitKindEpic, epic.ID, epic.Title, epic.Code)
	assertTraceNode(t, epicTrace, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	assertTraceNode(t, epicTrace, SplitKindStory, userStory.ID, userStory.Title, storyCodeForID(userStory.ID))
	assertTraceNode(t, epicTrace, SplitKindStory, enablerStory.ID, enablerStory.Title, storyCodeForID(enablerStory.ID))
	assertTraceEdge(t, epicTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, userStory.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})
	assertTraceEdge(t, epicTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, enablerStory.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})
	assertTraceEdge(t, epicTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindEpic, epic.ID), To: splitTraceNodeKey(SplitSourceRequirement, req.ID), Type: "requirement_epic", Primary: true})

	reqTrace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(reqTrace.Nodes) != 4 || len(reqTrace.Edges) != 3 {
		t.Fatalf("requirement trace nodes=%+v edges=%+v", reqTrace.Nodes, reqTrace.Edges)
	}
	for _, id := range []string{userStory.ID, enablerStory.ID} {
		assertTraceEdge(t, reqTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, id), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})
	}

	storyTrace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, userStory.ID)
	if len(storyTrace.Nodes) != 4 || len(storyTrace.Edges) != 3 {
		t.Fatalf("story trace nodes=%+v edges=%+v", storyTrace.Nodes, storyTrace.Edges)
	}
	assertTraceNode(t, storyTrace, SplitKindStory, userStory.ID, userStory.Title, storyCodeForID(userStory.ID))
	assertTraceNode(t, storyTrace, SplitKindStory, enablerStory.ID, enablerStory.Title, storyCodeForID(enablerStory.ID))
	assertTraceNode(t, storyTrace, SplitKindEpic, epic.ID, epic.Title, epic.Code)
	assertTraceNode(t, storyTrace, SplitSourceRequirement, req.ID, req.Title, splitRequirementCodeForID(req.ID))
	assertTraceEdge(t, storyTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, userStory.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})
	assertTraceEdge(t, storyTrace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, enablerStory.ID), To: splitTraceNodeKey(SplitKindEpic, epic.ID), Type: "epic_story", Primary: true})

	// Paged traversal keeps every node and cross-page edge intact.
	for _, limit := range []int{1, 2} {
		for _, source := range []struct{ kind, id string }{
			{SplitSourceRequirement, req.ID},
			{SplitKindEpic, epic.ID},
			{SplitSourceStory, userStory.ID},
		} {
			traceNodes, traceEdges, pages := splitCollectTrace(t, env.splitBatchTestEnv, humanP(env.memberA), source.kind, source.id, limit)
			if pages < 2 || len(traceNodes) != 4 || len(traceEdges) != 3 {
				t.Fatalf("paged trace kind=%s limit=%d pages=%d nodes=%+v edges=%+v", source.kind, limit, pages, traceNodes, traceEdges)
			}
		}
	}

	afterOptions := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if len(afterOptions.Existing) != 2 {
		t.Fatalf("options existing after commit = %+v", afterOptions.Existing)
	}
	existingIDs := map[string]bool{}
	for _, existing := range afterOptions.Existing {
		if existing.Kind != SplitKindStory {
			t.Fatalf("existing kind = %+v", existing)
		}
		existingIDs[existing.ID] = true
	}
	if !existingIDs[userStory.ID] || !existingIDs[enablerStory.ID] {
		t.Fatalf("existing story ids = %+v", existingIDs)
	}
}

func TestSplitB2RequirementNestedEpicStoryCommit(t *testing.T) {
	env := newSplitB2Env(t)
	req, baseline := env.eligibleRequirement("Nested requirement story split", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if !options.Allowed {
		t.Fatalf("requirement options blocked: %+v", options.Blockers)
	}
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
	batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceRequirement, req.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
	epicNode := splitTestNode("e1", "", SplitKindEpic, "Nested epic")
	storyNode := splitTestNode("s1", "e1", SplitKindStory, "Nested story")
	storyNode.Fields.Type = SplitKindStoryTypeEnabler
	updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{epicNode, storyNode}, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("nested commit = %+v", committed)
	}
	resultByLocal := map[string]SplitResultItem{}
	for _, item := range committed.Result {
		resultByLocal[item.LocalID] = item
	}
	epicResult := resultByLocal["e1"]
	storyResult := resultByLocal["s1"]
	if epicResult.ID == "" || storyResult.ID == "" || storyResult.ParentID == nil || *storyResult.ParentID != epicResult.ID {
		t.Fatalf("nested results = %+v", committed.Result)
	}
	stories, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{EpicID: epicResult.ID})
	if lerr != nil || len(stories) != 1 || stories[0].ID != storyResult.ID {
		t.Fatalf("nested stories = %+v err=%+v", stories, lerr)
	}
	story := stories[0]
	if story.Type != StoryTypeEnabler || story.Title != "Nested story" || story.BaselineID != baseline.ID || story.EpicID != epicResult.ID {
		t.Fatalf("nested story = %+v", story)
	}
	if len(story.SolutionRefs) != 0 {
		t.Fatalf("nested story solution refs = %+v, want none", story.SolutionRefs)
	}
	origins := env.store.Origins()
	if len(origins) != 2 {
		t.Fatalf("nested origins = %+v, want 2", origins)
	}
	var storyOrigin *SplitOriginRecord
	for i := range origins {
		if origins[i].Kind == SplitKindStory {
			storyOrigin = &origins[i]
		}
	}
	if storyOrigin == nil || storyOrigin.ParentKind != SplitKindEpic || storyOrigin.ParentID != epicResult.ID || storyOrigin.TargetID != storyResult.ID || storyOrigin.BaselineID != baseline.ID {
		t.Fatalf("nested story origin = %+v", storyOrigin)
	}
	trace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(trace.Nodes) != 3 || len(trace.Edges) != 2 {
		t.Fatalf("nested requirement trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
	}
	assertTraceEdge(t, trace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindStory, storyResult.ID), To: splitTraceNodeKey(SplitKindEpic, epicResult.ID), Type: "epic_story", Primary: true})
	assertTraceEdge(t, trace, SplitTraceEdge{From: splitTraceNodeKey(SplitKindEpic, epicResult.ID), To: splitTraceNodeKey(SplitSourceRequirement, req.ID), Type: "requirement_epic", Primary: true})
}

func TestSplitB2TemplateCustomFieldPrefillAndWrite(t *testing.T) {
	env := newSplitB2Env(t)
	tpl := env.template
	req := env.seedRequirement("Custom field requirement", tpl, TemplateStateInDevelopment, nil)
	env.updateRequirement(req.ID, func(rec *RequirementRecord) {
		rec.Values["estimate"] = 3
		rec.Values["note"] = "source note"
		rec.Values["channel"] = "web"
		rec.Values["legacy_extra"] = "only in snapshot"
		rec.Values["ratio"] = map[string]any{"bad": true}
	})
	env.passReview(req)
	baseline := env.confirmBaseline(req)
	fresh, err := env.reqs.GetByID(env.ctx, req.ID)
	if err != nil {
		t.Fatalf("reload requirement: %+v", err)
	}

	options := env.optionsSnapshot(t, SplitSourceRequirement, fresh.ID, humanP(env.memberA))
	if !options.Allowed {
		t.Fatalf("requirement options blocked: %+v", options.Blockers)
	}
	custom, _ := options.Prefill["custom"].(map[string]any)
	if custom["estimate"] != float64(3) || custom["note"] != "source note" || custom["channel"] != "web" {
		t.Fatalf("mapped prefill custom fields = %#v", custom)
	}
	if _, ok := custom["legacy_extra"]; ok {
		t.Fatalf("undefined source custom field was mapped: %#v", custom)
	}
	if _, ok := custom["ratio"]; ok {
		t.Fatalf("type-mismatched source custom field was mapped: %#v", custom)
	}
	unmapped, _ := options.Prefill["unmapped_fields"].([]any)
	if len(unmapped) != 2 || unmapped[0] != "legacy_extra" || unmapped[1] != "ratio" {
		t.Fatalf("unmapped_fields = %#v, want [legacy_extra ratio]", options.Prefill["unmapped_fields"])
	}
	src := env.resolve(SplitSourceRequirement, fresh.ID)
	if src.Snapshot.CustomFields["legacy_extra"] != "only in snapshot" {
		t.Fatalf("controlled snapshot lost unmapped source field: %#v", src.Snapshot.CustomFields)
	}
	if _, ok := src.Snapshot.CustomFields["ratio"].(map[string]any); !ok {
		t.Fatalf("controlled snapshot lost type-mismatched source field: %#v", src.Snapshot.CustomFields)
	}
	if len(src.UnmappedFields) != 2 || src.UnmappedFields[0] != "legacy_extra" || src.UnmappedFields[1] != "ratio" {
		t.Fatalf("resolved unmapped fields = %#v", src.UnmappedFields)
	}

	epic := env.seedEpic(fresh, baseline.ID, "Custom field epic", TemplateStateInDevelopment)
	epicOptions := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if !epicOptions.Allowed {
		t.Fatalf("epic options blocked: %+v", epicOptions.Blockers)
	}
	epicCustom, _ := epicOptions.Prefill["custom"].(map[string]any)
	if epicCustom["estimate"] != float64(3) || epicCustom["note"] != "source note" || epicCustom["channel"] != "web" {
		t.Fatalf("epic prefill custom fields = %#v", epicCustom)
	}
	if _, ok := epicCustom["legacy_extra"]; ok {
		t.Fatalf("epic prefill leaked unmapped field: %#v", epicCustom)
	}
	epicUnmapped, _ := epicOptions.Prefill["unmapped_fields"].([]any)
	if len(epicUnmapped) != 2 {
		t.Fatalf("epic unmapped_fields = %#v", epicOptions.Prefill["unmapped_fields"])
	}

	steps := []SplitStep{splitManualStep(SplitKindStory)}
	batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, epicOptions.SourceRev, epicOptions.SnapshotHash, steps, http.StatusCreated)
	badNode := splitTestNode("s1", "", SplitKindStory, "Bad custom story")
	badNode.Fields.Type = SplitKindStoryTypeUser
	badNode.Fields.Custom = map[string]any{"estimate": map[string]any{"bad": true}}
	updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{badNode}, steps, false), http.StatusOK)
	confirmKey := uuid.NewString()
	confirmBody := map[string]any{"tree_hash": updated.TreeHash, "snapshot_hash": updated.SnapshotHash}
	rec := env.do(http.MethodPost, splitBatchPath(updated.ID)+"/confirm", humanP(env.memberA), jsonBody(confirmBody), writeHeaders(confirmKey, fmt.Sprintf("%d", updated.Rev)))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	var apiErr Error
	if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil {
		t.Fatalf("decode confirm error: %v body=%s", err, rec.Body.String())
	}
	if apiErr.Field != "nodes[s1].fields.custom.estimate" {
		t.Fatalf("confirm error field = %q, want nodes[s1].fields.custom.estimate", apiErr.Field)
	}
	stories, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{EpicID: epic.ID})
	if lerr != nil || len(stories) != 0 {
		t.Fatalf("stories after custom validation failure = %+v err=%+v", stories, lerr)
	}
	if got := len(env.store.Origins()); got != 0 {
		t.Fatalf("origins after custom validation failure = %d, want 0", got)
	}
	if _, found, rerr := env.store.GetReceipt(env.ctx, fresh.Scope, env.memberA, SplitReceiptOperationConfirmPrefix+updated.ID, confirmKey); rerr != nil || found {
		t.Fatalf("confirm receipt after custom validation failure found=%v err=%+v", found, rerr)
	}
	storedBatch, gerr := env.store.GetBatch(env.ctx, env.tenantA, updated.ID)
	if gerr != nil || storedBatch.Status != SplitBatchStatusReview || storedBatch.Rev != updated.Rev {
		t.Fatalf("batch after custom validation failure = %+v err=%+v", storedBatch, gerr)
	}

	// A corrected tree with template-defined fields of matching types writes
	// the custom values.
	goodNode := splitTestNode("s1", "", SplitKindStory, "Good custom story")
	goodNode.Fields.Type = SplitKindStoryTypeUser
	goodNode.Fields.Custom = map[string]any{"estimate": 3, "note": "valid note", "channel": "api"}
	updated2 := splitDecodeBatch(t, env.putTree(t, updated, uuid.NewString(), []SplitNode{goodNode}, steps, false), http.StatusOK)
	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated2, uuid.NewString(), updated2.TreeHash, updated2.SnapshotHash, updated2.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
		t.Fatalf("committed = %+v", committed)
	}
	story, serr := env.stories.GetByID(env.ctx, committed.Result[0].ID)
	if serr != nil {
		t.Fatalf("load story: %+v", serr)
	}
	if story.Custom["estimate"] != float64(3) || story.Custom["note"] != "valid note" || story.Custom["channel"] != "api" {
		t.Fatalf("written custom fields = %#v", story.Custom)
	}
}

func TestSplitB2TraceHidesUnauthorizedStories(t *testing.T) {
	env := newSplitB2Env(t)
	req, baseline := env.eligibleRequirement("Trace story permissions", nil)
	epic := env.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
	env.seedSolution(epic, SolutionTypeProduct, "1", true, false)
	env.seedStory(epic, baseline.ID, "Visible story", TemplateStateInDevelopment, nil)
	env.seedStory(epic, baseline.ID, "Hidden story", TemplateStateInDevelopment, nil)

	allowed := env.getTrace(t, humanP(env.memberA), SplitKindEpic, epic.ID)
	if len(allowed.Nodes) != 4 || len(allowed.Edges) != 3 {
		t.Fatalf("memberA epic trace nodes=%+v edges=%+v", allowed.Nodes, allowed.Edges)
	}
	// Hiding story reads removes story nodes and their edges while keeping the
	// epic and its requirement visible.
	env.policies.Add(Policy{
		ID: testUUID(t, 9812), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermStoryRead, SubjectKind: SubjectUser, SubjectID: env.memberA, Effect: EffectDeny,
	})
	hidden := env.getTrace(t, humanP(env.memberA), SplitKindEpic, epic.ID)
	if len(hidden.Nodes) != 2 || len(hidden.Edges) != 1 {
		t.Fatalf("hidden story trace nodes=%+v edges=%+v", hidden.Nodes, hidden.Edges)
	}
	for _, node := range hidden.Nodes {
		if node.Kind == SplitKindStory {
			t.Fatalf("unauthorized story leaked: %+v", node)
		}
	}
	// Hiding epic reads also removes the epic and its stories from the
	// requirement trace.
	env.policies.Add(Policy{
		ID: testUUID(t, 9813), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermEpicRead, SubjectKind: SubjectUser, SubjectID: env.memberA, Effect: EffectDeny,
	})
	reqTrace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
	if len(reqTrace.Nodes) != 1 || reqTrace.Nodes[0].Kind != SplitSourceRequirement || len(reqTrace.Edges) != 0 {
		t.Fatalf("hidden epic trace leaked: nodes=%+v edges=%+v", reqTrace.Nodes, reqTrace.Edges)
	}
}

func TestSplitB2SolutionSwitchConflictsOldDraftAndKeepsOldRefsReadable(t *testing.T) {
	env := newSplitB2Env(t)
	req, baseline := env.eligibleRequirement("Solution switch epic source", nil)
	epic := env.seedEpic(req, baseline.ID, "Checkout epic", TemplateStateInDevelopment)
	prodV1 := env.seedSolution(epic, SolutionTypeProduct, "1", true, false)
	techV1 := env.seedSolution(epic, SolutionTypeTech, "1", true, false)
	prodV2 := env.seedSolution(epic, SolutionTypeProduct, "2", false, false)
	oldRefs := splitB2SortedCopy([]string{prodV1.ID, techV1.ID})
	newRefs := splitB2SortedCopy([]string{prodV2.ID, techV1.ID})

	// First story pins the current active versions.
	optionsV1 := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if !optionsV1.Allowed {
		t.Fatalf("options v1 blocked: %+v", optionsV1.Blockers)
	}
	steps := []SplitStep{splitManualStep(SplitKindStory)}
	batch1 := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, optionsV1.SourceRev, optionsV1.SnapshotHash, steps, http.StatusCreated)
	firstNode := splitB2StoryNodes(t, env.memberA, env.leadA)[0]
	firstNode.LocalID = "s1"
	updated1 := splitDecodeBatch(t, env.putTree(t, batch1, uuid.NewString(), []SplitNode{firstNode}, steps, false), http.StatusOK)
	committed1 := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated1, uuid.NewString(), updated1.TreeHash, updated1.SnapshotHash, updated1.Rev), http.StatusOK)
	if committed1.Status != SplitBatchStatusCommitted || len(committed1.Result) != 1 {
		t.Fatalf("first commit = %+v", committed1)
	}
	oldStoryID := committed1.Result[0].ID
	oldStory, gerr := env.stories.GetByID(env.ctx, oldStoryID)
	if gerr != nil || !reflect.DeepEqual(splitB2SortedCopy(oldStory.SolutionRefs), oldRefs) {
		t.Fatalf("first story = %+v err=%+v", oldStory, gerr)
	}
	oldStoryOptions := env.optionsSnapshot(t, SplitSourceStory, oldStoryID, humanP(env.memberA))
	if !oldStoryOptions.Allowed || !reflect.DeepEqual(splitB2PrefillRefs(t, oldStoryOptions), oldRefs) {
		t.Fatalf("old story options before switch = %+v", oldStoryOptions)
	}

	// A draft batch prepared under v1 (after the first confirmed story updated
	// the epic projection) stays unconfirmed across the switch.
	preSwitch := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if !preSwitch.Allowed || preSwitch.SourceRev == optionsV1.SourceRev {
		t.Fatalf("pre-switch epic options = %+v (v1 rev %d)", preSwitch, optionsV1.SourceRev)
	}
	draft := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, preSwitch.SourceRev, preSwitch.SnapshotHash, steps, http.StatusCreated)
	draftNode := splitTestNode("s1", "", SplitKindStory, "Pre-switch draft story")
	draftNode.Fields.Type = SplitKindStoryTypeUser
	draftUpdated := splitDecodeBatch(t, env.putTree(t, draft, uuid.NewString(), []SplitNode{draftNode}, steps, false), http.StatusOK)

	activated, aerr := env.solutions.Activate(env.ctx, SolutionActivateInput{
		TenantID: env.tenantA, SolutionID: prodV2.ID, ExpectedRev: prodV2.Rev,
		Reason: "switch product approach", ActorID: env.adminA, Now: env.nextNow(),
	})
	if aerr != nil || !activated.Solution.Active || len(activated.Deactivated) != 1 || activated.Deactivated[0].ID != prodV1.ID {
		t.Fatalf("activate v2 = %+v err=%+v", activated, aerr)
	}
	oldProd, oldProdErr := env.solutions.GetByID(env.ctx, prodV1.ID)
	if oldProdErr != nil || oldProd.Archived() || oldProd.Active {
		t.Fatalf("old product version after switch = %+v err=%+v", oldProd, oldProdErr)
	}
	if oldProd.Rev == prodV1.Rev {
		t.Fatalf("old product rev did not advance after deactivation: %+v", oldProd)
	}

	optionsV2 := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	if !optionsV2.Allowed || optionsV2.SnapshotHash == optionsV1.SnapshotHash {
		t.Fatalf("options v2 = %+v (v1 hash %s)", optionsV2, optionsV1.SnapshotHash)
	}
	if !reflect.DeepEqual(splitB2PrefillRefs(t, optionsV2), newRefs) {
		t.Fatalf("options v2 prefill refs = %v, want %v", splitB2PrefillRefs(t, optionsV2), newRefs)
	}

	// Confirming the old draft is rejected as stale and creates nothing.
	confirmRec := env.confirmBatch(t, humanP(env.memberA), draftUpdated, uuid.NewString(), draftUpdated.TreeHash, draftUpdated.SnapshotHash, draftUpdated.Rev)
	assertError(t, confirmRec, http.StatusConflict, "BASELINE_CHANGED")
	storiesAfterConflict, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{EpicID: epic.ID})
	if lerr != nil || len(storiesAfterConflict) != 1 {
		t.Fatalf("stories after stale confirm = %+v err=%+v", storiesAfterConflict, lerr)
	}
	if got := len(env.store.Origins()); got != 1 {
		t.Fatalf("origins after stale confirm = %d, want 1", got)
	}

	// A fresh batch pins the new active versions while the old story keeps
	// reading its original references.
	fresh := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, optionsV2.SourceRev, optionsV2.SnapshotHash, steps, http.StatusCreated)
	freshNode := splitB2StoryNodes(t, env.memberA, env.leadA)[1]
	freshNode.LocalID = "s1"
	freshNode.Fields.SolutionRefs = append([]string{}, prodV2.ID, techV1.ID)
	freshUpdated := splitDecodeBatch(t, env.putTree(t, fresh, uuid.NewString(), []SplitNode{freshNode}, steps, false), http.StatusOK)
	freshCommitted := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), freshUpdated, uuid.NewString(), freshUpdated.TreeHash, freshUpdated.SnapshotHash, freshUpdated.Rev), http.StatusOK)
	if freshCommitted.Status != SplitBatchStatusCommitted || len(freshCommitted.Result) != 1 {
		t.Fatalf("fresh commit = %+v", freshCommitted)
	}
	newStory, nerr := env.stories.GetByID(env.ctx, freshCommitted.Result[0].ID)
	if nerr != nil || !reflect.DeepEqual(splitB2SortedCopy(newStory.SolutionRefs), newRefs) {
		t.Fatalf("fresh story = %+v err=%+v", newStory, nerr)
	}
	oldStoryAgain, gerr := env.stories.GetByID(env.ctx, oldStoryID)
	if gerr != nil || !reflect.DeepEqual(splitB2SortedCopy(oldStoryAgain.SolutionRefs), oldRefs) {
		t.Fatalf("old story after switch = %+v err=%+v", oldStoryAgain, gerr)
	}
	if oldStoryAgain.Archived() {
		t.Fatalf("old story must stay readable: %+v", oldStoryAgain)
	}

	oldStoryOptionsAfter := env.optionsSnapshot(t, SplitSourceStory, oldStoryID, humanP(env.memberA))
	if !oldStoryOptionsAfter.Allowed && !splitHasBlocker(oldStoryOptionsAfter.Blockers, SplitBlockerBaselineChanged, "baseline") {
		t.Fatalf("old story options after switch = %+v", oldStoryOptionsAfter)
	}
	if !reflect.DeepEqual(splitB2PrefillRefs(t, oldStoryOptionsAfter), oldRefs) {
		t.Fatalf("old story prefill refs after switch = %v, want %v", splitB2PrefillRefs(t, oldStoryOptionsAfter), oldRefs)
	}
	if oldStoryOptionsAfter.SnapshotHash == oldStoryOptions.SnapshotHash {
		t.Fatalf("story snapshot hash did not change after solution switch")
	}
	oldTrace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, oldStoryID)
	assertTraceNode(t, oldTrace, SplitKindStory, oldStoryID, oldStory.Title, storyCodeForID(oldStoryID))
	assertTraceNode(t, oldTrace, SplitKindStory, newStory.ID, newStory.Title, storyCodeForID(newStory.ID))
	assertTraceNode(t, oldTrace, SplitKindEpic, epic.ID, epic.Title, epic.Code)
}

func TestSplitB2StoryRejectsInactiveAndForeignSolutionRefs(t *testing.T) {
	setup := func(t *testing.T) (*splitB2TestEnv, RequirementRecord, EpicRecord, SolutionRecord, SolutionRecord, SolutionRecord, SolutionRecord, SolutionRecord) {
		t.Helper()
		env := newSplitB2Env(t)
		req, baseline := env.eligibleRequirement("Invalid solution refs source", nil)
		epic := env.seedEpic(req, baseline.ID, "Target epic", TemplateStateInDevelopment)
		prod := env.seedSolution(epic, SolutionTypeProduct, "1", true, false)
		tech := env.seedSolution(epic, SolutionTypeTech, "1", true, false)
		inactiveProd := env.seedSolution(epic, SolutionTypeProduct, "2", false, false)
		archivedTech := env.seedSolution(epic, SolutionTypeTech, "9", false, true)
		foreignEpic := env.seedEpic(req, baseline.ID, "Foreign epic", TemplateStateInDevelopment)
		foreignSol := env.seedSolution(foreignEpic, SolutionTypeProduct, "1", true, false)
		return env, req, epic, prod, tech, inactiveProd, archivedTech, foreignSol
	}

	t.Run("explicit refs must equal the current active solution set", func(t *testing.T) {
		env, _, epic, prod, tech, inactiveProd, archivedTech, foreignSol := setup(t)
		options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindStory)}
		cases := []struct {
			name string
			refs []string
		}{
			{"inactive draft version", []string{prod.ID, inactiveProd.ID}},
			{"missing active type", []string{prod.ID}},
			{"foreign epic solution", []string{prod.ID, foreignSol.ID}},
			{"archived solution", []string{prod.ID, archivedTech.ID}},
			{"unknown solution", []string{prod.ID, testUUID(t, 74001)}},
			{"stale extra ref", []string{prod.ID, tech.ID, inactiveProd.ID}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
				node := splitTestNode("s1", "", SplitKindStory, "Rejected story")
				node.Fields.Type = SplitKindStoryTypeUser
				node.Fields.SolutionRefs = append([]string{}, tc.refs...)
				updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{node}, steps, false), http.StatusOK)
				rec := env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev)
				assertError(t, rec, http.StatusUnprocessableEntity, "SOLUTION_REQUIRED")
				stories, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{EpicID: epic.ID})
				if lerr != nil || len(stories) != 0 {
					t.Fatalf("stories after rejected refs = %+v err=%+v", stories, lerr)
				}
				if got := len(env.store.Origins()); got != 0 {
					t.Fatalf("origins after rejected refs = %d, want 0", got)
				}
				got, gerr := env.store.GetBatch(env.ctx, env.tenantA, updated.ID)
				if gerr != nil || got.Status != SplitBatchStatusReview || got.Rev != updated.Rev {
					t.Fatalf("batch after rejected refs = %+v err=%+v", got, gerr)
				}
			})
		}
	})

	t.Run("required solution template blocks story write when epic has no active solution", func(t *testing.T) {
		env := newSplitB2Env(t)
		requiredCfg := splitTestTemplateConfig()
		requiredCfg.Fields = []FieldDef{{Key: "Solution", Label: "Solution", Type: "text", Required: true}}
		tpl := env.seedTemplate("solution required workflow", requiredCfg)
		req, _ := env.eligibleOn(tpl, "Template requires solution", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		if !options.Allowed {
			t.Fatalf("requirement options blocked: %+v", options.Blockers)
		}
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceRequirement, req.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		epicNode := splitTestNode("e1", "", SplitKindEpic, "Solution-less epic")
		storyNode := splitTestNode("s1", "e1", SplitKindStory, "Story under solution-less epic")
		storyNode.Fields.Type = SplitKindStoryTypeUser
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{epicNode, storyNode}, steps, false), http.StatusOK)
		rec := env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev)
		assertError(t, rec, http.StatusUnprocessableEntity, "SOLUTION_REQUIRED")
		calls := env.storyWriter.Calls()
		if len(calls) != 1 || !calls[0].TemplateRequiresSolution {
			t.Fatalf("story writer calls = %+v", calls)
		}
		stories, lerr := env.stories.List(env.ctx, env.tenantA, env.projAScope(), StoryFilter{})
		if lerr != nil || len(stories) != 0 {
			t.Fatalf("stories after template rejection = %+v err=%+v", stories, lerr)
		}
		if got := len(env.store.Origins()); got != 0 {
			t.Fatalf("origins after template rejection = %d, want 0", got)
		}
		got, gerr := env.store.GetBatch(env.ctx, env.tenantA, updated.ID)
		if gerr != nil || got.Status != SplitBatchStatusReview {
			t.Fatalf("batch after template rejection = %+v err=%+v", got, gerr)
		}
	})
}

func TestSplitB2GeneratingBatchRejectsTreeEdit(t *testing.T) {
	env := newSplitB2Env(t)
	req, baseline := env.eligibleRequirement("Generating story batch", nil)
	epic := env.seedEpic(req, baseline.ID, "Checkout epic", TemplateStateInDevelopment)
	env.seedSolution(epic, SolutionTypeProduct, "1", true, false)
	env.addAgent(SplitAgentCandidate{
		ID: env.agentA, Name: "Story builder", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active",
		Visibility: "workspace", RestrictedCapable: true,
	})
	options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
	steps := []SplitStep{splitAgentStep(SplitKindStory, env.agentA)}
	batch := splitB2NewBatch(t, env.splitBatchTestEnv, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusAccepted)
	if batch.Status != SplitBatchStatusGenerating || len(batch.Attempts) != 1 {
		t.Fatalf("agent batch = %+v", batch)
	}
	nodes := []SplitNode{splitB2StoryNodes(t, env.memberA, env.leadA)[0]}
	treeRec := env.putTree(t, batch, uuid.NewString(), nodes, steps, false)
	assertError(t, treeRec, http.StatusConflict, CodeRevConflict)
	if !strings.Contains(treeRec.Body.String(), "batch is not editable in status generating") {
		t.Fatalf("generating tree edit body = %s", treeRec.Body.String())
	}
	// Cancelling returns the batch to review, after which the manual tree
	// edit and confirmation work against the same draft.
	cancelled := splitDecodeBatch(t, env.do(http.MethodPost, splitBatchPath(batch.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(uuid.NewString(), "1")), http.StatusOK)
	if cancelled.Status != SplitBatchStatusReview || len(cancelled.Attempts) != 1 || cancelled.Attempts[0].Status != SplitAttemptStatusCancelled {
		t.Fatalf("cancelled batch = %+v", cancelled)
	}
	edited := splitDecodeBatch(t, env.putTree(t, cancelled, uuid.NewString(), nodes, []SplitStep{splitManualStep(SplitKindStory)}, false), http.StatusOK)
	if edited.Status != SplitBatchStatusReview || len(edited.Nodes) != 1 || edited.TreeHash == "" {
		t.Fatalf("edited batch = %+v", edited)
	}
}

func findStoryByID(t *testing.T, stories []StoryRecord, id string) StoryRecord {
	t.Helper()
	for _, story := range stories {
		if story.ID == id {
			return story
		}
	}
	t.Fatalf("story %s not found in %+v", id, stories)
	return StoryRecord{}
}

func assertTraceNode(t *testing.T, trace SplitTraceResponse, kind, id, title, code string) {
	t.Helper()
	for _, node := range trace.Nodes {
		if node.Kind == kind && node.ID == id {
			if node.Title != title || node.Code != code {
				t.Fatalf("trace node = %+v, want title=%q code=%q", node, title, code)
			}
			return
		}
	}
	t.Fatalf("trace missing node %s/%s in %+v", kind, id, trace.Nodes)
}

func assertTraceEdge(t *testing.T, trace SplitTraceResponse, want SplitTraceEdge) {
	t.Helper()
	for _, edge := range trace.Edges {
		if edge == want {
			return
		}
	}
	t.Fatalf("trace missing edge %+v in %+v", want, trace.Edges)
}

func TestPGSplitB2StoryWriterIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	type pgB2Env struct {
		env       *splitBatchTestEnv
		epics     *PGEpicStore
		solutions *PGSolutionStore
		stories   *PGStoryStore
	}
	newEnv := func(t *testing.T) *pgB2Env {
		epics := NewPGEpicStoreWithTx(pool, pool)
		solutions := NewPGSolutionStoreWithTx(pool, pool)
		stories := NewPGStoryStoreWithTx(pool, pool)
		env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.Epics = epics
			deps.Solutions = solutions
			deps.Stories = stories
			deps.Batches = NewPGSplitBatchStoreWithTx(pool, pool)
			deps.SourceLocker = NewPGSplitSourceLocker(pool)
			deps.Writers[SplitKindEpic] = NewSplitEpicWriter(pool)
			deps.Writers[SplitKindStory] = NewSplitStoryWriter(pool)
		})
		splitB2UseFieldTemplate(t, env)
		return &pgB2Env{env: env, epics: epics, solutions: solutions, stories: stories}
	}
	seedEpic := func(t *testing.T, e *pgB2Env, req RequirementRecord, baselineID, title string) EpicRecord {
		t.Helper()
		epic, err := e.epics.Create(ctx, EpicRecord{
			Scope: req.Scope, Title: title, State: TemplateStateInDevelopment,
			BaselineID: baselineID, RequirementID: req.ID, OwnerID: e.env.memberA,
		}, e.env.adminA, time.Now().UTC())
		if err != nil {
			t.Fatalf("create PG epic: %+v", err)
		}
		return epic
	}
	seedSolution := func(t *testing.T, e *pgB2Env, scope Scope, epicID, typ, no string, active bool) SolutionRecord {
		t.Helper()
		solution, err := e.solutions.Create(ctx, SolutionRecord{
			Scope: scope, EpicID: epicID, Type: typ, No: no, Tag: typ + "-" + no, Reason: "initial solution", Active: active,
		}, e.env.adminA, time.Now().UTC())
		if err != nil {
			t.Fatalf("create PG solution: %+v", err)
		}
		return solution
	}
	countStories := func(epicID string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.story WHERE epic_id = $1::uuid`, epicID).Scan(&n); err != nil {
			t.Fatalf("count PG stories: %v", err)
		}
		return n
	}

	t.Run("two story roots commit atomically with pinned solutions and trace", func(t *testing.T) {
		e := newEnv(t)
		env := e.env
		req, baseline := env.eligibleRequirement("PG B2 story split", nil)
		epic := seedEpic(t, e, req, baseline.ID, "PG checkout epic")
		prod := seedSolution(t, e, req.Scope, epic.ID, SolutionTypeProduct, "1", true)
		tech := seedSolution(t, e, req.Scope, epic.ID, SolutionTypeTech, "1", true)
		activeRefs := splitB2SortedCopy([]string{prod.ID, tech.ID})

		options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		if !options.Allowed || !reflect.DeepEqual(splitB2PrefillRefs(t, options), activeRefs) {
			t.Fatalf("PG epic options = %+v", options)
		}
		steps := []SplitStep{splitManualStep(SplitKindStory)}
		batch := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		nodes := splitB2StoryNodes(t, env.memberA, env.leadA)
		nodes[0].Fields.SolutionRefs = append([]string{}, prod.ID, tech.ID)
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
			t.Fatalf("PG story commit = %+v", committed)
		}
		seeder := &splitPGSeeder{pool: pool, env: env, t: t}
		if got := seeder.countOriginsForBatch(committed.ID); got != 2 {
			t.Fatalf("PG story origins = %d, want 2", got)
		}
		if got := seeder.countStreamEvents(committed.ID); got != 1 {
			t.Fatalf("PG split events = %d, want 1", got)
		}

		rows, err := pool.Query(ctx, `SELECT id::text, epic_id::text, type, title, description, state, baseline_id::text,
			COALESCE(owner_type, ''), COALESCE(owner_id::text, ''), followers_json, solution_refs_json, criteria_json,
			custom_json, state_linkage_json, rev, progress, created_by::text, updated_by::text,
			COALESCE(dispatch_assignee_type, ''), COALESCE(dispatch_assignee_id::text, ''), COALESCE(dispatch_stage, '')
			FROM collab.story WHERE epic_id = $1::uuid ORDER BY title ASC`, epic.ID)
		if err != nil {
			t.Fatalf("query PG stories: %v", err)
		}
		defer rows.Close()
		type pgStoryRow struct {
			id, epicID, storyType, title, description, state, baselineID, ownerType, ownerID string
			followers, refs, criteria, custom, linkage                                       []byte
			rev                                                                              int64
			progress                                                                         int
			createdBy, updatedBy, dispatchType, dispatchID, dispatchStage                    string
		}
		var gotRows []pgStoryRow
		for rows.Next() {
			var row pgStoryRow
			if serr := rows.Scan(&row.id, &row.epicID, &row.storyType, &row.title, &row.description, &row.state, &row.baselineID,
				&row.ownerType, &row.ownerID, &row.followers, &row.refs, &row.criteria, &row.custom, &row.linkage,
				&row.rev, &row.progress, &row.createdBy, &row.updatedBy, &row.dispatchType, &row.dispatchID, &row.dispatchStage); serr != nil {
				t.Fatalf("scan PG story: %v", serr)
			}
			gotRows = append(gotRows, row)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate PG stories: %v", err)
		}
		if len(gotRows) != 2 || gotRows[0].title != "Payment provider adapter" || gotRows[1].title != "User checks out" {
			t.Fatalf("PG story rows = %+v", gotRows)
		}
		resultByID := map[string]SplitResultItem{}
		for _, item := range committed.Result {
			resultByID[item.ID] = item
		}
		for _, row := range gotRows {
			item, ok := resultByID[row.id]
			if !ok || item.Code != storyCodeForID(row.id) || !strings.HasPrefix(item.Code, "ST-") {
				t.Fatalf("PG story result/code mismatch row=%+v item=%+v", row, item)
			}
			if row.epicID != epic.ID || row.baselineID != baseline.ID || row.state != EpicStateDraft || row.rev != 1 || row.progress != 0 {
				t.Fatalf("PG story base fields = %+v", row)
			}
			if row.createdBy != env.memberA || row.updatedBy != env.memberA {
				t.Fatalf("PG story audit = %+v", row)
			}
			if row.dispatchType != "" || row.dispatchID != "" || row.dispatchStage != "" {
				t.Fatalf("PG story dispatch fields = %+v", row)
			}
			var refs []string
			if jerr := json.Unmarshal(row.refs, &refs); jerr != nil || !reflect.DeepEqual(splitB2SortedCopy(refs), activeRefs) {
				t.Fatalf("PG story solution refs = %v err=%v want %v", refs, jerr, activeRefs)
			}
			var linkage map[string]string
			if jerr := json.Unmarshal(row.linkage, &linkage); jerr != nil || len(linkage) != 0 {
				t.Fatalf("PG story state linkage = %v err=%v", linkage, jerr)
			}
			if row.title == "User checks out" {
				if row.storyType != StoryTypeUser || row.ownerType != SplitOwnerTypeUser || row.ownerID != env.memberA ||
					row.description != "As a shopper I can pay with a saved card" {
					t.Fatalf("PG user story = %+v", row)
				}
				var followers, criteria []string
				var custom map[string]any
				_ = json.Unmarshal(row.followers, &followers)
				_ = json.Unmarshal(row.criteria, &criteria)
				_ = json.Unmarshal(row.custom, &custom)
				if !reflect.DeepEqual(followers, []string{env.leadA}) || !reflect.DeepEqual(criteria, []string{"Saved card can be selected at checkout"}) || custom["note"] != "keep" {
					t.Fatalf("PG user story detail = %+v", row)
				}
			}
			if row.title == "Payment provider adapter" {
				if row.storyType != StoryTypeEnabler || row.ownerType != "" || row.ownerID != "" || row.description != "Adapter retries provider webhooks idempotently" {
					t.Fatalf("PG enabler story = %+v", row)
				}
			}
		}

		pgStore := NewPGSplitBatchStore(pool)
		origins, lerr := pgStore.ListOrigins(ctx, SplitOriginQuery{
			Scope: req.Scope, ParentKind: SplitKindEpic, ParentID: epic.ID, Kind: SplitKindStory,
		})
		if lerr != nil || len(origins) != 2 {
			t.Fatalf("PG ListOrigins stories = %+v err=%+v", origins, lerr)
		}
		for _, origin := range origins {
			if origin.BaselineID != baseline.ID || origin.BatchID != committed.ID {
				t.Fatalf("PG story origin = %+v", origin)
			}
			if _, ok := resultByID[origin.TargetID]; !ok {
				t.Fatalf("PG story origin target = %+v", origin)
			}
		}

		trace := env.getTrace(t, humanP(env.memberA), SplitKindEpic, epic.ID)
		if len(trace.Nodes) != 4 || len(trace.Edges) != 3 {
			t.Fatalf("PG epic trace nodes=%+v edges=%+v", trace.Nodes, trace.Edges)
		}
		wantTitles := map[string]string{"s1": "User checks out", "s2": "Payment provider adapter"}
		for _, item := range committed.Result {
			assertTraceNode(t, trace, SplitKindStory, item.ID, wantTitles[item.LocalID], item.Code)
		}
		reqTrace := env.getTrace(t, humanP(env.memberA), SplitSourceRequirement, req.ID)
		if len(reqTrace.Nodes) != 4 || len(reqTrace.Edges) != 3 {
			t.Fatalf("PG requirement trace nodes=%+v edges=%+v", reqTrace.Nodes, reqTrace.Edges)
		}
		for _, item := range committed.Result {
			storyTrace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, item.ID)
			assertTraceNode(t, storyTrace, SplitKindStory, item.ID, wantTitles[item.LocalID], item.Code)
			if len(storyTrace.Nodes) != 4 || len(storyTrace.Edges) != 3 {
				t.Fatalf("PG story trace nodes=%+v edges=%+v", storyTrace.Nodes, storyTrace.Edges)
			}
		}
	})
	t.Run("solution switch conflicts old draft and keeps old refs readable", func(t *testing.T) {
		e := newEnv(t)
		env := e.env
		req, baseline := env.eligibleRequirement("PG B2 solution switch", nil)
		epic := seedEpic(t, e, req, baseline.ID, "PG switch epic")
		prodV1 := seedSolution(t, e, req.Scope, epic.ID, SolutionTypeProduct, "1", true)
		techV1 := seedSolution(t, e, req.Scope, epic.ID, SolutionTypeTech, "1", true)
		prodV2 := seedSolution(t, e, req.Scope, epic.ID, SolutionTypeProduct, "2", false)
		oldRefs := splitB2SortedCopy([]string{prodV1.ID, techV1.ID})
		newRefs := splitB2SortedCopy([]string{prodV2.ID, techV1.ID})

		optionsV1 := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		if !optionsV1.Allowed || !reflect.DeepEqual(splitB2PrefillRefs(t, optionsV1), oldRefs) {
			t.Fatalf("PG options v1 = %+v", optionsV1)
		}
		steps := []SplitStep{splitManualStep(SplitKindStory)}
		batch1 := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, optionsV1.SourceRev, optionsV1.SnapshotHash, steps, http.StatusCreated)
		firstNode := splitB2StoryNodes(t, env.memberA, env.leadA)[0]
		firstNode.LocalID = "s1"
		updated1 := splitDecodeBatch(t, env.putTree(t, batch1, uuid.NewString(), []SplitNode{firstNode}, steps, false), http.StatusOK)
		committed1 := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated1, uuid.NewString(), updated1.TreeHash, updated1.SnapshotHash, updated1.Rev), http.StatusOK)
		if committed1.Status != SplitBatchStatusCommitted || len(committed1.Result) != 1 {
			t.Fatalf("PG first story commit = %+v", committed1)
		}
		oldStoryID := committed1.Result[0].ID
		oldStoryOptions := env.optionsSnapshot(t, SplitSourceStory, oldStoryID, humanP(env.memberA))
		if !oldStoryOptions.Allowed || !reflect.DeepEqual(splitB2PrefillRefs(t, oldStoryOptions), oldRefs) {
			t.Fatalf("PG old story options before switch = %+v", oldStoryOptions)
		}

		preSwitch := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		if !preSwitch.Allowed || preSwitch.SourceRev == optionsV1.SourceRev {
			t.Fatalf("PG pre-switch epic options = %+v (v1 rev %d)", preSwitch, optionsV1.SourceRev)
		}
		draft := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, preSwitch.SourceRev, preSwitch.SnapshotHash, steps, http.StatusCreated)
		draftNode := splitTestNode("s1", "", SplitKindStory, "PG pre-switch draft")
		draftNode.Fields.Type = SplitKindStoryTypeUser
		draftUpdated := splitDecodeBatch(t, env.putTree(t, draft, uuid.NewString(), []SplitNode{draftNode}, steps, false), http.StatusOK)

		activated, aerr := e.solutions.Activate(ctx, SolutionActivateInput{
			TenantID: env.tenantA, SolutionID: prodV2.ID, ExpectedRev: prodV2.Rev,
			Reason: "switch product approach", ActorID: env.adminA, Now: time.Now().UTC(),
		})
		if aerr != nil || !activated.Solution.Active || len(activated.Deactivated) != 1 || activated.Deactivated[0].ID != prodV1.ID {
			t.Fatalf("PG activate v2 = %+v err=%+v", activated, aerr)
		}
		oldProd, oldProdErr := e.solutions.GetByID(ctx, prodV1.ID)
		if oldProdErr != nil || oldProd.Archived() || oldProd.Active {
			t.Fatalf("PG old product version after switch = %+v err=%+v", oldProd, oldProdErr)
		}

		optionsV2 := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		if !optionsV2.Allowed || optionsV2.SnapshotHash == optionsV1.SnapshotHash {
			t.Fatalf("PG options v2 = %+v (v1 hash %s)", optionsV2, optionsV1.SnapshotHash)
		}
		if !reflect.DeepEqual(splitB2PrefillRefs(t, optionsV2), newRefs) {
			t.Fatalf("PG options v2 prefill refs = %v, want %v", splitB2PrefillRefs(t, optionsV2), newRefs)
		}
		confirmRec := env.confirmBatch(t, humanP(env.memberA), draftUpdated, uuid.NewString(), draftUpdated.TreeHash, draftUpdated.SnapshotHash, draftUpdated.Rev)
		assertError(t, confirmRec, http.StatusConflict, "BASELINE_CHANGED")
		if got := countStories(epic.ID); got != 1 {
			t.Fatalf("PG stories after stale confirm = %d, want 1", got)
		}
		pgStore := NewPGSplitBatchStore(pool)
		if origins, oerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: req.Scope, BatchID: draft.ID}); oerr != nil || len(origins) != 0 {
			t.Fatalf("PG origins after stale confirm = %+v err=%+v", origins, oerr)
		}

		fresh := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, optionsV2.SourceRev, optionsV2.SnapshotHash, steps, http.StatusCreated)
		freshNode := splitB2StoryNodes(t, env.memberA, env.leadA)[1]
		freshNode.LocalID = "s1"
		freshNode.Fields.SolutionRefs = append([]string{}, prodV2.ID, techV1.ID)
		freshUpdated := splitDecodeBatch(t, env.putTree(t, fresh, uuid.NewString(), []SplitNode{freshNode}, steps, false), http.StatusOK)
		freshCommitted := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), freshUpdated, uuid.NewString(), freshUpdated.TreeHash, freshUpdated.SnapshotHash, freshUpdated.Rev), http.StatusOK)
		if freshCommitted.Status != SplitBatchStatusCommitted || len(freshCommitted.Result) != 1 {
			t.Fatalf("PG fresh story commit = %+v", freshCommitted)
		}
		newStoryID := freshCommitted.Result[0].ID
		if got := countStories(epic.ID); got != 2 {
			t.Fatalf("PG stories after fresh confirm = %d, want 2", got)
		}

		storyRefs := func(storyID string) []string {
			t.Helper()
			var raw []byte
			if err := pool.QueryRow(ctx, `SELECT solution_refs_json FROM collab.story WHERE id = $1::uuid`, storyID).Scan(&raw); err != nil {
				t.Fatalf("query PG story refs: %v", err)
			}
			var refs []string
			if err := json.Unmarshal(raw, &refs); err != nil {
				t.Fatalf("decode PG story refs: %v", err)
			}
			return splitB2SortedCopy(refs)
		}
		if !reflect.DeepEqual(storyRefs(oldStoryID), oldRefs) {
			t.Fatalf("PG old story refs = %v, want %v", storyRefs(oldStoryID), oldRefs)
		}
		if !reflect.DeepEqual(storyRefs(newStoryID), newRefs) {
			t.Fatalf("PG fresh story refs = %v, want %v", storyRefs(newStoryID), newRefs)
		}
		oldStory, gerr := e.stories.GetByID(ctx, oldStoryID)
		if gerr != nil || oldStory.Archived() || !reflect.DeepEqual(splitB2SortedCopy(oldStory.SolutionRefs), oldRefs) {
			t.Fatalf("PG old story after switch = %+v err=%+v", oldStory, gerr)
		}
		newStory, nerr := e.stories.GetByID(ctx, newStoryID)
		if nerr != nil || !reflect.DeepEqual(splitB2SortedCopy(newStory.SolutionRefs), newRefs) {
			t.Fatalf("PG fresh story = %+v err=%+v", newStory, nerr)
		}
		oldStoryOptionsAfter := env.optionsSnapshot(t, SplitSourceStory, oldStoryID, humanP(env.memberA))
		if !reflect.DeepEqual(splitB2PrefillRefs(t, oldStoryOptionsAfter), oldRefs) {
			t.Fatalf("PG old story prefill refs after switch = %v, want %v", splitB2PrefillRefs(t, oldStoryOptionsAfter), oldRefs)
		}
		if oldStoryOptionsAfter.SnapshotHash == oldStoryOptions.SnapshotHash {
			t.Fatalf("PG story snapshot hash did not change after solution switch")
		}
		oldTrace := env.getTrace(t, humanP(env.memberA), SplitSourceStory, oldStoryID)
		if len(oldTrace.Nodes) != 4 || len(oldTrace.Edges) != 3 {
			t.Fatalf("PG old story trace nodes=%+v edges=%+v", oldTrace.Nodes, oldTrace.Edges)
		}
		assertTraceNode(t, oldTrace, SplitKindStory, oldStoryID, oldStory.Title, storyCodeForID(oldStoryID))
		assertTraceNode(t, oldTrace, SplitKindStory, newStoryID, newStory.Title, storyCodeForID(newStoryID))
	})

	t.Run("template custom field validation rejects wrong type atomically", func(t *testing.T) {
		e := newEnv(t)
		env := e.env
		tpl := env.seedTemplate("PG custom fields workflow", splitB2TemplateConfig())
		req := env.seedRequirement("PG custom field source", tpl, TemplateStateInDevelopment, nil)
		env.updateRequirement(req.ID, func(rec *RequirementRecord) {
			rec.Values["estimate"] = 5
			rec.Values["note"] = "source note"
			rec.Values["legacy_extra"] = "only in snapshot"
			rec.Values["ratio"] = map[string]any{"bad": true}
		})
		env.passReview(req)
		baseline := env.confirmBaseline(req)
		fresh, rerr := env.reqs.GetByID(env.ctx, req.ID)
		if rerr != nil {
			t.Fatalf("reload requirement: %+v", rerr)
		}
		epic := seedEpic(t, e, fresh, baseline.ID, "PG custom epic")
		seedSolution(t, e, fresh.Scope, epic.ID, SolutionTypeProduct, "1", true)
		seedSolution(t, e, fresh.Scope, epic.ID, SolutionTypeTech, "1", true)

		options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		if !options.Allowed {
			t.Fatalf("PG epic options blocked: %+v", options.Blockers)
		}
		custom, _ := options.Prefill["custom"].(map[string]any)
		if custom["estimate"] != float64(5) || custom["note"] != "source note" {
			t.Fatalf("PG mapped prefill custom = %#v", custom)
		}
		if _, ok := custom["legacy_extra"]; ok {
			t.Fatalf("PG prefill mapped undefined custom: %#v", custom)
		}
		if _, ok := custom["ratio"]; ok {
			t.Fatalf("PG prefill mapped type-mismatched custom: %#v", custom)
		}
		unmapped, _ := options.Prefill["unmapped_fields"].([]any)
		if len(unmapped) != 2 || unmapped[0] != "legacy_extra" || unmapped[1] != "ratio" {
			t.Fatalf("PG unmapped_fields = %#v", options.Prefill["unmapped_fields"])
		}

		steps := []SplitStep{splitManualStep(SplitKindStory)}
		batch := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		badNode := splitTestNode("s1", "", SplitKindStory, "PG bad custom story")
		badNode.Fields.Type = SplitKindStoryTypeUser
		badNode.Fields.Custom = map[string]any{"estimate": map[string]any{"bad": true}}
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), []SplitNode{badNode}, steps, false), http.StatusOK)
		confirmKey := uuid.NewString()
		confirmBody := map[string]any{"tree_hash": updated.TreeHash, "snapshot_hash": updated.SnapshotHash}
		rec := env.do(http.MethodPost, splitBatchPath(updated.ID)+"/confirm", humanP(env.memberA), jsonBody(confirmBody), writeHeaders(confirmKey, fmt.Sprintf("%d", updated.Rev)))
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		var apiErr Error
		if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil {
			t.Fatalf("decode PG confirm error: %v body=%s", err, rec.Body.String())
		}
		if apiErr.Field != "nodes[s1].fields.custom.estimate" {
			t.Fatalf("PG confirm error field = %q", apiErr.Field)
		}
		if got := countStories(epic.ID); got != 0 {
			t.Fatalf("PG stories after custom validation failure = %d, want 0", got)
		}
		pgStore := NewPGSplitBatchStore(pool)
		if origins, oerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: fresh.Scope, BatchID: updated.ID}); oerr != nil || len(origins) != 0 {
			t.Fatalf("PG origins after custom validation failure = %+v err=%+v", origins, oerr)
		}
		var receipts int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_receipt WHERE batch_id = $1::uuid AND operation = $2 AND key = $3`,
			updated.ID, SplitReceiptOperationConfirmPrefix+updated.ID, confirmKey).Scan(&receipts); err != nil {
			t.Fatalf("count PG confirm receipts: %v", err)
		}
		if receipts != 0 {
			t.Fatalf("PG confirm receipts after custom validation failure = %d, want 0", receipts)
		}
		stored, gerr := pgStore.GetBatch(ctx, env.tenantA, updated.ID)
		if gerr != nil || stored.Status != SplitBatchStatusReview || stored.Rev != updated.Rev {
			t.Fatalf("PG batch after custom validation failure = %+v err=%+v", stored, gerr)
		}

		goodNode := splitTestNode("s1", "", SplitKindStory, "PG good custom story")
		goodNode.Fields.Type = SplitKindStoryTypeUser
		goodNode.Fields.Custom = map[string]any{"estimate": 3, "note": "valid note", "channel": "api"}
		updated2 := splitDecodeBatch(t, env.putTree(t, updated, uuid.NewString(), []SplitNode{goodNode}, steps, false), http.StatusOK)
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated2, uuid.NewString(), updated2.TreeHash, updated2.SnapshotHash, updated2.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
			t.Fatalf("PG good custom commit = %+v", committed)
		}
		var rawCustom []byte
		if err := pool.QueryRow(ctx, `SELECT custom_json FROM collab.story WHERE id = $1::uuid`, committed.Result[0].ID).Scan(&rawCustom); err != nil {
			t.Fatalf("query PG story custom: %v", err)
		}
		var storedCustom map[string]any
		if err := json.Unmarshal(rawCustom, &storedCustom); err != nil {
			t.Fatalf("decode PG story custom: %v", err)
		}
		if storedCustom["estimate"] != float64(3) || storedCustom["note"] != "valid note" || storedCustom["channel"] != "api" {
			t.Fatalf("PG stored custom = %#v", storedCustom)
		}
		if got := countStories(epic.ID); got != 1 {
			t.Fatalf("PG stories after valid custom commit = %d, want 1", got)
		}
		seeder := &splitPGSeeder{pool: pool, env: env, t: t}
		if got := seeder.countOriginsForBatch(committed.ID); got != 1 {
			t.Fatalf("PG origins after valid custom commit = %d, want 1", got)
		}
	})

	t.Run("story failure rolls back stories origins receipts and events", func(t *testing.T) {
		e := newEnv(t)
		env := e.env
		req, baseline := env.eligibleRequirement("PG B2 rollback", nil)
		epic := seedEpic(t, e, req, baseline.ID, "PG rollback epic")
		seedSolution(t, e, req.Scope, epic.ID, SolutionTypeProduct, "1", true)
		seedSolution(t, e, req.Scope, epic.ID, SolutionTypeTech, "1", true)
		options := env.optionsSnapshot(t, SplitSourceEpic, epic.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindStory)}
		batch := splitB2NewBatch(t, env, SplitSourceEpic, epic.ID, options.SourceRev, options.SnapshotHash, steps, http.StatusCreated)
		nodes := splitB2StoryNodes(t, env.memberA, env.leadA)
		updated := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmAfterNode, BatchID: batch.ID, LocalID: "s1", Kind: SplitKindStory, Index: 0}, nil)
		confirmRec := env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev)
		assertError(t, confirmRec, http.StatusServiceUnavailable, "FAULT_INJECTED")
		if got := countStories(epic.ID); got != 0 {
			t.Fatalf("PG story rows after rollback = %d, want 0", got)
		}
		pgStore := NewPGSplitBatchStore(pool)
		if origins, oerr := pgStore.ListOrigins(ctx, SplitOriginQuery{Scope: req.Scope, BatchID: batch.ID}); oerr != nil || len(origins) != 0 {
			t.Fatalf("PG story origins after rollback = %+v err=%+v", origins, oerr)
		}
		seeder := &splitPGSeeder{pool: pool, env: env, t: t}
		if got := seeder.countStreamEvents(batch.ID); got != 0 {
			t.Fatalf("PG split events after rollback = %d, want 0", got)
		}
		var confirmReceipts int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM collab.split_receipt WHERE batch_id = $1::uuid AND operation LIKE '%confirm%'`, batch.ID).Scan(&confirmReceipts); err != nil {
			t.Fatalf("count confirm receipts: %v", err)
		}
		if confirmReceipts != 0 {
			t.Fatalf("confirm receipts after rollback = %d, want 0", confirmReceipts)
		}
		var status string
		var rev int64
		if err := pool.QueryRow(ctx, `SELECT status, rev FROM collab.split_batch WHERE id = $1::uuid`, batch.ID).Scan(&status, &rev); err != nil {
			t.Fatalf("load batch after rollback: %v", err)
		}
		if status != SplitBatchStatusReview || rev != updated.Rev {
			t.Fatalf("batch after rollback status=%s rev=%d want review/%d", status, rev, updated.Rev)
		}

		env.faults.Clear()
		retry := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), updated, uuid.NewString(), updated.TreeHash, updated.SnapshotHash, updated.Rev), http.StatusOK)
		if retry.Status != SplitBatchStatusCommitted || len(retry.Result) != 2 {
			t.Fatalf("PG story retry = %+v", retry)
		}
		if got := countStories(epic.ID); got != 2 {
			t.Fatalf("PG story rows after retry = %d, want 2", got)
		}
		if got := seeder.countOriginsForBatch(batch.ID); got != 2 {
			t.Fatalf("PG story origins after retry = %d, want 2", got)
		}
		if got := seeder.countStreamEvents(batch.ID); got != 1 {
			t.Fatalf("PG split events after retry = %d, want 1", got)
		}
	})

}
