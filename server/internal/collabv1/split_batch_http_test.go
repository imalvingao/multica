package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// splitFakeWriter is a deterministic transactional test writer. It returns a
// stable UUID per (kind, local_id) so retries converge on one set of IDs and
// records every call for assertions.
type splitFakeWriter struct {
	kind      string
	mu        sync.Mutex
	calls     []SplitTargetWriteRequest
	failLocal map[string]bool
}

func newSplitFakeWriter(kind string) *splitFakeWriter {
	return &splitFakeWriter{kind: kind, failLocal: map[string]bool{}}
}

func (w *splitFakeWriter) FailOn(localID string) {
	w.mu.Lock()
	w.failLocal[localID] = true
	w.mu.Unlock()
}

func (w *splitFakeWriter) ClearFailures() {
	w.mu.Lock()
	w.failLocal = map[string]bool{}
	w.mu.Unlock()
}

func (w *splitFakeWriter) Calls() []SplitTargetWriteRequest {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]SplitTargetWriteRequest{}, w.calls...)
}

func (w *splitFakeWriter) CreateSplitTarget(_ context.Context, _ SplitTx, req SplitTargetWriteRequest) (SplitTargetWriteResult, *Error) {
	w.mu.Lock()
	w.calls = append(w.calls, req)
	fail := w.failLocal[req.Node.LocalID]
	w.mu.Unlock()
	if fail {
		return SplitTargetWriteResult{}, newError(http.StatusServiceUnavailable, "WRITER_FAILED", "simulated write failure", req.Node.LocalID)
	}
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte("split-test:"+w.kind+":"+req.Node.LocalID)).String()
	return SplitTargetWriteResult{ID: id, Code: strings.ToUpper(w.kind) + "-" + req.Node.LocalID}, nil
}

// splitFakeGenerator starts deterministic task/run ids for generation attempts.
type splitFakeGenerator struct {
	mu    sync.Mutex
	calls []SplitGenerationRequest
}

func (g *splitFakeGenerator) Calls() []SplitGenerationRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]SplitGenerationRequest{}, g.calls...)
}

func (g *splitFakeGenerator) StartSplitGeneration(_ context.Context, req SplitGenerationRequest) (SplitGenerationStart, *Error) {
	g.mu.Lock()
	g.calls = append(g.calls, req)
	n := len(g.calls)
	g.mu.Unlock()
	// External attempts never link a local task or run; their outbox handling
	// is covered by the real scheduler tests.
	if splitExecutorOrDefault(req.Batch.Executor) == SplitExecutorExternal {
		return SplitGenerationStart{}, nil
	}
	return SplitGenerationStart{
		TaskID: uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("split-test-task:%s:%d", req.BatchID, n))).String(),
		RunID:  uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("split-test-run:%s:%d", req.BatchID, n))).String(),
	}, nil
}

type splitBatchTestEnv struct {
	*splitFixture
	store   *MemorySplitStore
	faults  *MemorySplitFaultInjector
	gen     *splitFakeGenerator
	writers map[string]*splitFakeWriter
}

func newSplitBatchTestEnv(t *testing.T, configure func(*SplitDeps)) *splitBatchTestEnv {
	t.Helper()
	env := &splitBatchTestEnv{
		store:   NewMemorySplitStore(),
		faults:  &MemorySplitFaultInjector{},
		gen:     &splitFakeGenerator{},
		writers: map[string]*splitFakeWriter{},
	}
	for _, kind := range []string{SplitKindEpic, SplitKindStory, SplitKindIssue, SplitKindSubIssue} {
		env.writers[kind] = newSplitFakeWriter(kind)
	}
	env.splitFixture = newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.Batches = env.store
		deps.Faults = env.faults
		deps.Generator = env.gen
		deps.IssueSupported = func() bool { return true }
		writers := make(map[string]SplitTargetWriter, len(env.writers))
		for kind, writer := range env.writers {
			writers[kind] = writer
		}
		deps.Writers = writers
		if configure != nil {
			configure(deps)
		}
	})
	return env
}

func splitBatchPath(id string) string {
	return APIPrefix + "/split/batches/" + id
}

func splitDecodeBatch(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) SplitBatch {
	t.Helper()
	body := decodeSuccess(t, rec, wantStatus)
	raw, err := json.Marshal(body["data"])
	if err != nil {
		t.Fatalf("marshal batch data: %v", err)
	}
	var batch SplitBatch
	if err := json.Unmarshal(raw, &batch); err != nil {
		t.Fatalf("decode batch: %v body=%s", err, raw)
	}
	return batch
}

// optionsSnapshot returns the current snapshot hash for a source through the
// public options endpoint so tests exercise the same header as clients.
func (e *splitBatchTestEnv) optionsSnapshot(t *testing.T, kind, id string, p *middleware.Principal) SplitOptionsResponse {
	t.Helper()
	rec := e.do(http.MethodGet, splitOptionsPath(kind, id, nil), p, "", nil)
	return splitDecodeOptionsData(t, rec)
}

func splitManualStep(kind string) SplitStep {
	return SplitStep{Kind: kind}
}

func splitAgentStep(kind, agentID string) SplitStep {
	id := agentID
	return SplitStep{Kind: kind, AgentID: &id}
}

func splitTestNode(localID, parent, kind, title string) SplitNode {
	var parentPtr *string
	if parent != "" {
		p := parent
		parentPtr = &p
	}
	fields := SplitNodeFields{Title: title, Description: title + " description", Criteria: []string{"Criterion " + localID}}
	if kind == SplitKindStory {
		fields.Type = SplitKindStoryTypeUser
	}
	return SplitNode{LocalID: localID, ParentLocalID: parentPtr, Kind: kind, Reason: "test reason", Fields: fields}
}

func splitTestTreeEpicStory() []SplitNode {
	return []SplitNode{
		splitTestNode("e1", "", SplitKindEpic, "Epic one"),
		splitTestNode("s1", "e1", SplitKindStory, "Story one"),
		splitTestNode("s2", "e1", SplitKindStory, "Story two"),
	}
}

func splitTestTreeEpicStoryIssue() []SplitNode {
	return []SplitNode{
		splitTestNode("e1", "", SplitKindEpic, "Epic one"),
		splitTestNode("s1", "e1", SplitKindStory, "Story one"),
		splitTestNode("i1", "s1", SplitKindIssue, "Issue one"),
	}
}

func splitBatchFindAudit(records []AuditRecord, batchID, result, operation string) []AuditRecord {
	out := []AuditRecord{}
	for _, rec := range records {
		if batchID != "" && rec.TargetID != batchID {
			continue
		}
		if result != "" && rec.Result != result {
			continue
		}
		if operation != "" {
			if op, _ := rec.Metadata["operation"].(string); op != operation {
				continue
			}
		}
		out = append(out, rec)
	}
	return out
}

// seedManualBatch creates a manual review batch and returns it.
func (e *splitBatchTestEnv) seedManualBatch(t *testing.T, kind, sourceID string, rev int64, snapshot string, steps []SplitStep, includeChildren bool) SplitBatch {
	t.Helper()
	body := map[string]any{
		"source":           map[string]any{"kind": kind, "id": sourceID, "rev": rev},
		"snapshot_hash":    snapshot,
		"steps":            steps,
		"include_children": includeChildren,
	}
	rec := e.do(http.MethodPost, APIPrefix+"/split/batches", humanP(e.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	return splitDecodeBatch(t, rec, http.StatusCreated)
}

func (e *splitBatchTestEnv) putTree(t *testing.T, batch SplitBatch, key string, nodes []SplitNode, steps []SplitStep, includeChildren bool) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"nodes": nodes, "steps": steps, "include_children": includeChildren}
	return e.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(e.memberA), jsonBody(body), writeHeaders(key, fmt.Sprintf("%d", batch.Rev)))
}

func (e *splitBatchTestEnv) confirmBatch(t *testing.T, p *middleware.Principal, batch SplitBatch, key, treeHash, snapshotHash string, rev int64) *httptest.ResponseRecorder {
	t.Helper()
	body := map[string]any{"tree_hash": treeHash, "snapshot_hash": snapshotHash}
	return e.do(http.MethodPost, splitBatchPath(batch.ID)+"/confirm", p, jsonBody(body), writeHeaders(key, fmt.Sprintf("%d", rev)))
}

func TestSplitBatchManualLifecycleEditAndConfirm(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, _ := env.eligibleRequirement("Add project filter", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}

	createBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	key := uuid.NewString()
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(key, ""))
	batch := splitDecodeBatch(t, rec, http.StatusCreated)
	if batch.Status != SplitBatchStatusReview || batch.Rev != 1 || batch.TreeHash != "" || batch.Result != nil {
		t.Fatalf("created batch = %+v", batch)
	}
	if batch.Nodes == nil || batch.Attempts == nil || batch.Violations == nil || batch.Steps == nil {
		t.Fatalf("created batch arrays must not be null: %s", rec.Body.String())
	}
	if len(batch.Nodes) != 0 || batch.Source.ID != req.ID || batch.SnapshotHash != options.SnapshotHash {
		t.Fatalf("created batch header = %+v", batch)
	}

	t.Run("same key same payload replays", func(t *testing.T) {
		replayRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(key, ""))
		replay := splitDecodeBatch(t, replayRec, http.StatusCreated)
		if replay.ID != batch.ID || replay.Rev != batch.Rev {
			t.Fatalf("replay = %+v, want %s rev %d", replay, batch.ID, batch.Rev)
		}
		if replayRec.Header().Get(HeaderReplayed) != "true" {
			t.Fatalf("replay header = %q, want true", replayRec.Header().Get(HeaderReplayed))
		}
	})
	t.Run("same key different payload conflicts", func(t *testing.T) {
		other := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            []SplitStep{splitManualStep(SplitKindEpic)},
			"include_children": false,
		}
		conflict := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(other), writeHeaders(key, ""))
		assertError(t, conflict, http.StatusConflict, CodeKeyReused)
	})

	// Save an edited tree as the initial preview: delete the branch s2 and add
	// s3 under e1 with a changed title on s1.
	treeKey := uuid.NewString()
	initialTree := splitTestTreeEpicStory()
	treeRec := env.putTree(t, batch, treeKey, initialTree, steps, false)
	edited := splitDecodeBatch(t, treeRec, http.StatusOK)
	if edited.Rev != 2 || edited.Status != SplitBatchStatusReview || edited.TreeHash == "" {
		t.Fatalf("tree update = %+v", edited)
	}
	if len(edited.Nodes) != 3 || len(edited.Violations) != 0 {
		t.Fatalf("tree nodes=%+v violations=%+v", edited.Nodes, edited.Violations)
	}
	// Topological order: parent before children.
	if edited.Nodes[0].LocalID != "e1" {
		t.Fatalf("nodes not parent-first: %+v", edited.Nodes)
	}
	// Replay the tree key.
	treeReplay := env.putTree(t, batch, treeKey, initialTree, steps, false)
	replayedTree := splitDecodeBatch(t, treeReplay, http.StatusOK)
	if treeReplay.Header().Get(HeaderReplayed) != "true" || replayedTree.TreeHash != edited.TreeHash || replayedTree.Rev != edited.Rev {
		t.Fatalf("tree replay header=%q batch=%+v", treeReplay.Header().Get(HeaderReplayed), replayedTree)
	}

	// Edit fields, delete branch s2, add sibling s3 in one replace.
	nodes := splitTestTreeEpicStory()
	nodes[1].Fields.Title = "Story one edited"
	nodes = append(nodes[:2], splitTestNode("s3", "e1", SplitKindStory, "Story three"))
	secondRec := env.putTree(t, edited, uuid.NewString(), nodes, steps, false)
	second := splitDecodeBatch(t, secondRec, http.StatusOK)
	if second.Rev != 3 || second.TreeHash == edited.TreeHash || len(second.Nodes) != 3 {
		t.Fatalf("second tree = %+v", second)
	}
	localIDs := []string{}
	for _, node := range second.Nodes {
		localIDs = append(localIDs, node.LocalID)
	}
	if strings.Join(localIDs, ",") != "e1,s1,s3" {
		t.Fatalf("edited tree local ids = %v, want e1,s1,s3", localIDs)
	}
	// Internal audit metadata records the human edit and diff.
	stored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if err != nil {
		t.Fatalf("load stored batch: %+v", err)
	}
	byLocal := map[string]SplitNodeRecord{}
	for _, node := range stored.Nodes {
		byLocal[node.LocalID] = node
	}
	if !byLocal["s1"].Edited || len(byLocal["s1"].Diff) == 0 || byLocal["s1"].OriginalFields.Title != "Story one" {
		t.Fatalf("s1 edit metadata = %+v", byLocal["s1"])
	}
	if byLocal["s3"].Origin != SplitNodeOriginManual || byLocal["s3"].Edited {
		t.Fatalf("s3 metadata = %+v", byLocal["s3"])
	}
	if _, exists := byLocal["s2"]; exists {
		t.Fatalf("deleted node s2 persisted: %+v", stored.Nodes)
	}

	confirmKey := uuid.NewString()
	confirmRec := env.confirmBatch(t, humanP(env.memberA), second, confirmKey, second.TreeHash, second.SnapshotHash, second.Rev)
	committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || committed.Rev != 4 || committed.Result == nil {
		t.Fatalf("committed = %+v", committed)
	}
	if len(committed.Result) != 3 {
		t.Fatalf("result = %+v, want 3 items", committed.Result)
	}
	for i, item := range committed.Result {
		if !validUUID(item.ID) || item.Code == "" {
			t.Fatalf("result[%d] = %+v", i, item)
		}
	}
	// Only the preview tree nodes were committed, in topological order.
	if committed.Result[0].LocalID != "e1" || committed.Result[1].LocalID != "s1" || committed.Result[2].LocalID != "s3" {
		t.Fatalf("result order = %+v", committed.Result)
	}
	if committed.Result[0].ParentID != nil || committed.Result[1].ParentID == nil || *committed.Result[1].ParentID != committed.Result[0].ID || committed.Result[2].ParentID == nil || *committed.Result[2].ParentID != committed.Result[0].ID {
		t.Fatalf("result parent links = %+v", committed.Result)
	}
	if got := len(env.store.Targets()); got != 3 {
		t.Fatalf("recorded targets = %d, want 3", got)
	}
	if got := len(env.store.Origins()); got != 3 {
		t.Fatalf("recorded origins = %d, want 3", got)
	}
	events := env.store.Events()
	if len(events) != 1 || events[0].ConfirmedBy != env.memberA || events[0].BatchID != batch.ID || len(events[0].Result) != 3 {
		t.Fatalf("confirmation events = %+v", events)
	}
	if env.writers[SplitKindEpic].Calls() == nil || len(env.writers[SplitKindEpic].Calls()) != 1 || len(env.writers[SplitKindStory].Calls()) != 2 {
		t.Fatalf("writer calls epic=%d story=%d", len(env.writers[SplitKindEpic].Calls()), len(env.writers[SplitKindStory].Calls()))
	}
	audits := splitBatchFindAudit(env.audit.Records(), batch.ID, "success", "confirm")
	if len(audits) == 0 {
		t.Fatalf("missing confirm success audit: %+v", env.audit.Records())
	}
	confirmAudit := audits[len(audits)-1]
	if confirmAudit.ActorID != env.memberA || confirmAudit.Metadata["confirmed_by"] != env.memberA {
		t.Fatalf("confirm audit actor=%q metadata=%+v", confirmAudit.ActorID, confirmAudit.Metadata)
	}
	if _, ok := confirmAudit.Metadata["run_ids"]; !ok {
		t.Fatalf("confirm audit missing run_ids: %+v", confirmAudit.Metadata)
	}

	t.Run("same key content replays frozen result", func(t *testing.T) {
		replay := env.confirmBatch(t, humanP(env.memberA), second, confirmKey, second.TreeHash, second.SnapshotHash, second.Rev)
		replayed := splitDecodeBatch(t, replay, http.StatusOK)
		if replay.Header().Get(HeaderReplayed) != "true" || len(replayed.Result) != 3 || replayed.Result[0].ID != committed.Result[0].ID {
			t.Fatalf("confirm replay header=%q batch=%+v", replay.Header().Get(HeaderReplayed), replayed)
		}
	})
	t.Run("different key same committed tree returns frozen result without duplicates", func(t *testing.T) {
		before := len(env.store.Targets())
		otherKey := uuid.NewString()
		frozenRec := env.confirmBatch(t, humanP(env.memberA), committed, otherKey, committed.TreeHash, committed.SnapshotHash, committed.Rev)
		frozen := splitDecodeBatch(t, frozenRec, http.StatusOK)
		if frozenRec.Header().Get(HeaderReplayed) == "true" {
			t.Fatalf("frozen path should not be marked replayed")
		}
		if len(frozen.Result) != 3 || frozen.Result[0].ID != committed.Result[0].ID || frozen.Result[2].ID != committed.Result[2].ID {
			t.Fatalf("frozen result = %+v, want same ids %+v", frozen.Result, committed.Result)
		}
		if got := len(env.store.Targets()); got != before {
			t.Fatalf("frozen confirm wrote targets: %d -> %d", before, got)
		}
		if got := len(env.writers[SplitKindStory].Calls()); got != 2 {
			t.Fatalf("frozen confirm called writers: story calls=%d", got)
		}
		// Replaying the new key now returns its receipt.
		again := env.confirmBatch(t, humanP(env.memberA), committed, otherKey, committed.TreeHash, committed.SnapshotHash, committed.Rev)
		if again.Header().Get(HeaderReplayed) != "true" {
			t.Fatalf("new key receipt replay header = %q", again.Header().Get(HeaderReplayed))
		}
		// A new key with a different tree hash conflicts.
		conflict := env.confirmBatch(t, humanP(env.memberA), committed, uuid.NewString(), strings.Repeat("a", 64), committed.SnapshotHash, committed.Rev)
		assertError(t, conflict, http.StatusConflict, CodeRevConflict)
	})
	t.Run("committed batch is frozen for edits", func(t *testing.T) {
		rec := env.putTree(t, committed, uuid.NewString(), initialTree, steps, false)
		assertError(t, rec, http.StatusConflict, CodeRevConflict)
		getRec := env.do(http.MethodGet, splitBatchPath(committed.ID), humanP(env.memberA), "", nil)
		got := splitDecodeBatch(t, getRec, http.StatusOK)
		if got.Status != SplitBatchStatusCommitted || len(got.Result) != 3 {
			t.Fatalf("GET committed = %+v", got)
		}
	})
}

func TestSplitBatchConsecutiveEditRevertAndConfirmKeepsNetDiff(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, _ := env.eligibleRequirement("Revert split edits", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
	batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
	original := splitTestTreeEpicStory()
	review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), original, steps, false), http.StatusOK)

	editNode := func(title, reason string) []SplitNode {
		nodes := splitTestTreeEpicStory()
		nodes[1].Fields.Title = title
		nodes[1].Fields.Description = title + " description"
		nodes[1].Reason = reason
		return nodes
	}
	first := splitDecodeBatch(t, env.putTree(t, review, uuid.NewString(), editNode("Story B", "reason B"), steps, false), http.StatusOK)
	firstStored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if err != nil {
		t.Fatalf("load after first edit: %+v", err)
	}
	firstS1 := splitNodeRecordByLocal(t, firstStored, "s1")
	if !firstS1.Edited || firstS1.OriginalFields.Title != "Story one" {
		t.Fatalf("first edit metadata = %+v", firstS1)
	}
	firstReason, _ := firstS1.Diff["reason"].(map[string]any)
	if firstReason["from"] != "test reason" || firstReason["to"] != "reason B" {
		t.Fatalf("first reason diff = %+v", firstS1.Diff)
	}

	second := splitDecodeBatch(t, env.putTree(t, first, uuid.NewString(), editNode("Story C", "reason C"), steps, false), http.StatusOK)
	secondStored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if err != nil {
		t.Fatalf("load after second edit: %+v", err)
	}
	secondS1 := splitNodeRecordByLocal(t, secondStored, "s1")
	secondTitle, _ := secondS1.Diff["title"].(map[string]any)
	secondReason, _ := secondS1.Diff["reason"].(map[string]any)
	if !secondS1.Edited || secondTitle["from"] != "Story one" || secondTitle["to"] != "Story C" || secondReason["from"] != "test reason" || secondReason["to"] != "reason C" {
		t.Fatalf("consecutive edit diff = %+v", secondS1.Diff)
	}

	reverted := splitDecodeBatch(t, env.putTree(t, second, uuid.NewString(), original, steps, false), http.StatusOK)
	revertedStored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if err != nil {
		t.Fatalf("load after revert: %+v", err)
	}
	revertedS1 := splitNodeRecordByLocal(t, revertedStored, "s1")
	if !revertedS1.Edited || len(revertedS1.Diff) != 0 || revertedS1.OriginalFields.Title != "Story one" || revertedS1.Reason != "test reason" {
		t.Fatalf("reverted metadata = %+v", revertedS1)
	}

	committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), reverted, uuid.NewString(), reverted.TreeHash, reverted.SnapshotHash, reverted.Rev), http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
		t.Fatalf("committed after revert = %+v", committed)
	}
	var storyCall *SplitTargetWriteRequest
	for _, call := range env.writers[SplitKindStory].Calls() {
		if call.Node.LocalID == "s1" {
			c := call
			storyCall = &c
			break
		}
	}
	if storyCall == nil || !storyCall.Edited || storyCall.Reason != "test reason" || storyCall.Node.Fields.Title != "Story one" {
		t.Fatalf("story writer request after revert = %+v", storyCall)
	}
	stored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
	if err != nil {
		t.Fatalf("load after confirm: %+v", err)
	}
	committedS1 := splitNodeRecordByLocal(t, stored, "s1")
	if !committedS1.Edited || len(committedS1.Diff) != 0 {
		t.Fatalf("committed s1 metadata = %+v", committedS1)
	}
}

func splitNodeRecordByLocal(t *testing.T, batch SplitBatchRecord, localID string) SplitNodeRecord {
	t.Helper()
	for _, node := range batch.Nodes {
		if node.LocalID == localID {
			return node
		}
	}
	t.Fatalf("batch %s has no node %s: %+v", batch.ID, localID, batch.Nodes)
	return SplitNodeRecord{}
}

type splitCommitUnknownStore struct {
	*MemorySplitStore
}

func (s *splitCommitUnknownStore) RunSplitTx(ctx context.Context, scope Scope, lockKeys []string, fn func(context.Context, SplitTx) *Error) *Error {
	if err := s.MemorySplitStore.RunSplitTx(ctx, scope, lockKeys, fn); err != nil {
		return err
	}
	return splitErrCommitUnknown()
}

func TestSplitBatchConfirmAuditDistinguishesRejectionRollbackAndCommitUnknown(t *testing.T) {
	t.Run("preflight rejection is not reported as rollback", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Audit rejection", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)
		receipts := env.receiptCount()

		rec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), strings.Repeat("a", 64), review.SnapshotHash, review.Rev)
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidTree)
		audits := splitBatchFindAudit(env.audit.Records(), batch.ID, "failed", "confirm")
		if len(audits) == 0 {
			t.Fatalf("missing confirm rejection audit: %+v", env.audit.Records())
		}
		last := audits[len(audits)-1]
		if last.Metadata["rollback"] != false || last.Metadata["outcome"] != splitConfirmAuditRejected || last.Metadata["code"] != CodeInvalidTree {
			t.Fatalf("rejection audit metadata = %+v", last.Metadata)
		}
		if got := len(env.store.Targets()); got != 0 {
			t.Fatalf("rejection wrote targets: %+v", env.store.Targets())
		}
		if got := env.receiptCount(); got != receipts {
			t.Fatalf("rejection wrote receipt: %d -> %d", receipts, got)
		}
	})

	t.Run("commit result unknown is not reported as rollback", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Audit commit unknown", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)
		env.svc.Batches = &splitCommitUnknownStore{MemorySplitStore: env.store}

		confirmKey := uuid.NewString()
		rec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, rec, http.StatusInternalServerError, CodeInternal)
		audits := splitBatchFindAudit(env.audit.Records(), batch.ID, "failed", "confirm")
		if len(audits) == 0 {
			t.Fatalf("missing commit unknown audit: %+v", env.audit.Records())
		}
		last := audits[len(audits)-1]
		if last.Metadata["rollback"] != false || last.Metadata["outcome"] != splitConfirmAuditCommitUnknown || last.Metadata["code"] != CodeInternal {
			t.Fatalf("commit unknown audit metadata = %+v", last.Metadata)
		}

		// The transaction actually committed: GET observes it and the same
		// key replays the receipt without creating another set.
		getRec := env.do(http.MethodGet, splitBatchPath(batch.ID), humanP(env.memberA), "", nil)
		got := splitDecodeBatch(t, getRec, http.StatusOK)
		if got.Status != SplitBatchStatusCommitted || len(got.Result) != 3 {
			t.Fatalf("GET after commit unknown = %+v", got)
		}
		targets := len(env.store.Targets())
		replayRec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
		replayed := splitDecodeBatch(t, replayRec, http.StatusOK)
		if replayRec.Header().Get(HeaderReplayed) != "true" || len(replayed.Result) != 3 {
			t.Fatalf("replay after commit unknown = %+v", replayed)
		}
		if len(env.store.Targets()) != targets {
			t.Fatalf("replay created extra targets: %d -> %d", targets, len(env.store.Targets()))
		}

		// A frozen mismatch with a different hash is also a preflight
		// rejection, not a rollback.
		frozenBad := env.confirmBatch(t, humanP(env.memberA), got, uuid.NewString(), strings.Repeat("b", 64), got.SnapshotHash, got.Rev)
		assertError(t, frozenBad, http.StatusConflict, CodeRevConflict)
		audits = splitBatchFindAudit(env.audit.Records(), batch.ID, "failed", "confirm")
		last = audits[len(audits)-1]
		if last.Metadata["rollback"] != false || last.Metadata["outcome"] != splitConfirmAuditRejected || last.Metadata["code"] != CodeRevConflict {
			t.Fatalf("frozen rejection audit metadata = %+v", last.Metadata)
		}
	})
}

func (e *splitBatchTestEnv) receiptCount() int {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	return len(e.store.state.receipts)
}

func (e *splitBatchTestEnv) batchCount() int {
	e.store.mu.Lock()
	defer e.store.mu.Unlock()
	return len(e.store.state.batches)
}

func TestSplitBatchConfirmLastNodeFailureRollsBackAndRetryCreatesOneSet(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, _ := env.eligibleRequirement("Atomic split", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory), splitManualStep(SplitKindIssue)}
	batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
	treeRec := env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStoryIssue(), steps, false)
	review := splitDecodeBatch(t, treeRec, http.StatusOK)
	receiptsBefore := env.receiptCount()

	// Fail the final node (the issue link) after epic and story writes ran.
	env.writers[SplitKindIssue].FailOn("i1")
	confirmKey := uuid.NewString()
	failedRec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
	failedErr := assertError(t, failedRec, http.StatusServiceUnavailable, "WRITER_FAILED")
	if failedErr.Field != "i1" {
		t.Fatalf("failure field = %q, want i1", failedErr.Field)
	}
	if got := len(env.store.Targets()); got != 0 {
		t.Fatalf("rollback left targets: %+v", env.store.Targets())
	}
	if got := len(env.store.Origins()); got != 0 {
		t.Fatalf("rollback left origins: %+v", env.store.Origins())
	}
	if got := len(env.store.Events()); got != 0 {
		t.Fatalf("rollback left events: %+v", env.store.Events())
	}
	if got := env.receiptCount(); got != receiptsBefore {
		t.Fatalf("rollback wrote receipt: %d -> %d", receiptsBefore, got)
	}
	stored, err := env.store.GetBatch(env.ctx, env.tenantA, review.ID)
	if err != nil {
		t.Fatalf("load batch after rollback: %+v", err)
	}
	if stored.Status != SplitBatchStatusReview || stored.Rev != review.Rev || stored.TreeHash != review.TreeHash || len(stored.Result) != 0 {
		t.Fatalf("batch mutated after rollback: %+v", stored)
	}
	failureAudits := splitBatchFindAudit(env.audit.Records(), review.ID, "failed", "confirm")
	if len(failureAudits) == 0 {
		t.Fatalf("missing confirm failure audit: %+v", env.audit.Records())
	}
	lastFailure := failureAudits[len(failureAudits)-1]
	if lastFailure.Metadata["rollback"] != true || lastFailure.Metadata["outcome"] != splitConfirmAuditRolledBack || lastFailure.Metadata["code"] != "WRITER_FAILED" {
		t.Fatalf("failure audit metadata = %+v", lastFailure.Metadata)
	}

	// Retry with the same key and payload succeeds once and creates one set.
	env.writers[SplitKindIssue].ClearFailures()
	retryRec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
	committed := splitDecodeBatch(t, retryRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
		t.Fatalf("retry commit = %+v", committed)
	}
	if retryRec.Header().Get(HeaderReplayed) == "true" {
		t.Fatalf("first successful commit must not be marked replayed")
	}
	if got := len(env.store.Targets()); got != 3 {
		t.Fatalf("retry targets = %d, want 3", got)
	}
	if got := len(env.store.Origins()); got != 3 {
		t.Fatalf("retry origins = %d, want 3", got)
	}
	if got := len(env.store.Events()); got != 1 {
		t.Fatalf("retry events = %d, want 1", got)
	}
	// Replaying the same key does not execute writers again.
	epicCalls := len(env.writers[SplitKindEpic].Calls())
	storyCalls := len(env.writers[SplitKindStory].Calls())
	issueCalls := len(env.writers[SplitKindIssue].Calls())
	replay := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
	replayed := splitDecodeBatch(t, replay, http.StatusOK)
	if replay.Header().Get(HeaderReplayed) != "true" || len(replayed.Result) != 3 {
		t.Fatalf("replay after retry = %+v", replayed)
	}
	if len(env.writers[SplitKindEpic].Calls()) != epicCalls || len(env.writers[SplitKindStory].Calls()) != storyCalls || len(env.writers[SplitKindIssue].Calls()) != issueCalls {
		t.Fatalf("replay re-invoked writers")
	}
}

func TestSplitBatchConfirmFaultInjectionPhasesRollBack(t *testing.T) {
	phases := []SplitFaultPoint{
		{Phase: SplitFaultConfirmAfterLock},
		{Phase: SplitFaultConfirmWriteNode, LocalID: "i1", Kind: SplitKindIssue},
		{Phase: SplitFaultConfirmAfterNode, LocalID: "i1", Kind: SplitKindIssue},
		{Phase: SplitFaultConfirmBeforeCommit},
	}
	for _, point := range phases {
		t.Run(point.Phase, func(t *testing.T) {
			env := newSplitBatchTestEnv(t, nil)
			req, _ := env.eligibleRequirement("Fault split", nil)
			options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
			steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory), splitManualStep(SplitKindIssue)}
			batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
			review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStoryIssue(), steps, false), http.StatusOK)
			receiptsBefore := env.receiptCount()

			env.faults.FailSplitAt(point, nil)
			confirmKey := uuid.NewString()
			failedRec := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
			assertError(t, failedRec, http.StatusServiceUnavailable, "FAULT_INJECTED")
			if len(env.store.Targets()) != 0 || len(env.store.Origins()) != 0 || len(env.store.Events()) != 0 {
				t.Fatalf("fault %s left split state: targets=%+v origins=%+v events=%+v", point.Phase, env.store.Targets(), env.store.Origins(), env.store.Events())
			}
			if env.receiptCount() != receiptsBefore {
				t.Fatalf("fault %s wrote a receipt", point.Phase)
			}
			stored, err := env.store.GetBatch(env.ctx, env.tenantA, review.ID)
			if err != nil {
				t.Fatalf("load batch: %+v", err)
			}
			if stored.Status != SplitBatchStatusReview || stored.Rev != review.Rev {
				t.Fatalf("fault %s mutated batch: status=%s rev=%d", point.Phase, stored.Status, stored.Rev)
			}
			env.faults.Clear()
			committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
			if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
				t.Fatalf("retry after %s = %+v", point.Phase, committed)
			}
		})
	}
}

func TestSplitBatchCreateAndTreeFaultsRollBack(t *testing.T) {
	t.Run("create after batch rolls back batch and receipt", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Create fault", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultCreateAfterBatch}, nil)
		key := uuid.NewString()
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            []SplitStep{splitManualStep(SplitKindEpic)},
			"include_children": false,
		}
		failed := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(key, ""))
		assertError(t, failed, http.StatusServiceUnavailable, "FAULT_INJECTED")
		if env.batchCount() != 0 || env.receiptCount() != 0 {
			t.Fatalf("create fault persisted state: batches=%d receipts=%d", env.batchCount(), env.receiptCount())
		}
		env.faults.Clear()
		created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(key, "")), http.StatusCreated)
		if env.batchCount() != 1 || env.receiptCount() != 1 || created.Rev != 1 {
			t.Fatalf("create retry batches=%d receipts=%d batch=%+v", env.batchCount(), env.receiptCount(), created)
		}
	})

	t.Run("tree after update rolls back update and receipt", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Tree fault", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		receiptsBefore := env.receiptCount()
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultTreeAfterUpdate}, nil)
		key := uuid.NewString()
		failed := env.putTree(t, batch, key, splitTestTreeEpicStory(), steps, false)
		assertError(t, failed, http.StatusServiceUnavailable, "FAULT_INJECTED")
		stored, err := env.store.GetBatch(env.ctx, env.tenantA, batch.ID)
		if err != nil {
			t.Fatalf("load batch: %+v", err)
		}
		if stored.Rev != 1 || stored.TreeHash != "" || len(stored.Nodes) != 0 || env.receiptCount() != receiptsBefore {
			t.Fatalf("tree fault persisted state: rev=%d hash=%q nodes=%d receipts=%d/%d", stored.Rev, stored.TreeHash, len(stored.Nodes), env.receiptCount(), receiptsBefore)
		}
		env.faults.Clear()
		updated := splitDecodeBatch(t, env.putTree(t, batch, key, splitTestTreeEpicStory(), steps, false), http.StatusOK)
		if updated.Rev != 2 || updated.TreeHash == "" || len(updated.Nodes) != 3 {
			t.Fatalf("tree retry = %+v", updated)
		}
	})
}

func TestSplitBatchConcurrentConfirmSameKeyAndDifferentKeys(t *testing.T) {
	t.Run("concurrent same key returns one group of ids", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Concurrent split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)

		const workers = 8
		key := uuid.NewString()
		type outcome struct {
			status   int
			replayed string
			batch    SplitBatch
			body     string
		}
		outcomes := make([]outcome, workers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				rec := env.confirmBatch(t, humanP(env.memberA), review, key, review.TreeHash, review.SnapshotHash, review.Rev)
				out := outcome{status: rec.Code, replayed: rec.Header().Get(HeaderReplayed), body: rec.Body.String()}
				if rec.Code == http.StatusOK {
					body := map[string]any{}
					if err := json.Unmarshal(rec.Body.Bytes(), &body); err == nil {
						if raw, err := json.Marshal(body["data"]); err == nil {
							_ = json.Unmarshal(raw, &out.batch)
						}
					}
				}
				outcomes[idx] = out
			}(i)
		}
		close(start)
		wg.Wait()

		var first []SplitResultItem
		nonReplayed := 0
		for i, out := range outcomes {
			if out.status != http.StatusOK {
				t.Fatalf("worker %d status=%d body=%s", i, out.status, out.body)
			}
			if len(out.batch.Result) != 3 {
				t.Fatalf("worker %d result=%+v", i, out.batch.Result)
			}
			if out.replayed != "true" {
				nonReplayed++
			}
			if first == nil {
				first = out.batch.Result
			} else {
				for j := range first {
					if out.batch.Result[j].ID != first[j].ID || out.batch.Result[j].LocalID != first[j].LocalID {
						t.Fatalf("worker %d ids %+v differ from %+v", i, out.batch.Result, first)
					}
				}
			}
		}
		if nonReplayed != 1 {
			t.Fatalf("non-replayed responses = %d, want 1", nonReplayed)
		}
		if got := len(env.store.Targets()); got != 3 {
			t.Fatalf("targets = %d, want 3", got)
		}
		if got := len(env.store.Origins()); got != 3 {
			t.Fatalf("origins = %d, want 3", got)
		}
		if got := len(env.store.Events()); got != 1 {
			t.Fatalf("events = %d, want 1", got)
		}
		if got := len(env.writers[SplitKindEpic].Calls()); got != 1 {
			t.Fatalf("epic writer calls = %d, want 1", got)
		}
		if got := len(env.writers[SplitKindStory].Calls()); got != 2 {
			t.Fatalf("story writer calls = %d, want 2", got)
		}
	})

	t.Run("concurrent different keys same tree commits once and returns frozen ids", func(t *testing.T) {
		env := newSplitBatchTestEnv(t, nil)
		req, _ := env.eligibleRequirement("Concurrent frozen split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)

		keys := []string{uuid.NewString(), uuid.NewString()}
		results := make([][]SplitResultItem, len(keys))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i, key := range keys {
			wg.Add(1)
			go func(idx int, k string) {
				defer wg.Done()
				<-start
				rec := env.confirmBatch(t, humanP(env.memberA), review, k, review.TreeHash, review.SnapshotHash, review.Rev)
				if rec.Code != http.StatusOK {
					t.Errorf("key %d status=%d body=%s", idx, rec.Code, rec.Body.String())
					return
				}
				body := map[string]any{}
				_ = json.Unmarshal(rec.Body.Bytes(), &body)
				raw, _ := json.Marshal(body["data"])
				var b SplitBatch
				_ = json.Unmarshal(raw, &b)
				results[idx] = b.Result
			}(i, key)
		}
		close(start)
		wg.Wait()
		if len(results[0]) != 3 || len(results[1]) != 3 {
			t.Fatalf("results = %+v / %+v", results[0], results[1])
		}
		for i := range results[0] {
			if results[0][i].ID != results[1][i].ID {
				t.Fatalf("different keys produced different ids: %+v vs %+v", results[0], results[1])
			}
		}
		if len(env.store.Targets()) != 3 || len(env.store.Origins()) != 3 || len(env.store.Events()) != 1 {
			t.Fatalf("state targets=%d origins=%d events=%d", len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
		}
		if len(env.writers[SplitKindEpic].Calls()) != 1 || len(env.writers[SplitKindStory].Calls()) != 2 {
			t.Fatalf("writers called more than once: epic=%d story=%d", len(env.writers[SplitKindEpic].Calls()), len(env.writers[SplitKindStory].Calls()))
		}
	})
}

func (e *splitBatchTestEnv) markLatestAttemptFailed(t *testing.T, batchID, step string) SplitBatchRecord {
	t.Helper()
	var updated SplitBatchRecord
	txErr := e.store.RunSplitTx(e.ctx, Scope{}, nil, func(ctx context.Context, tx SplitTx) *Error {
		rec, err := tx.LockBatch(ctx, e.tenantA, batchID)
		if err != nil {
			return err
		}
		found := false
		latestIdx := -1
		for i := range rec.Attempts {
			if rec.Attempts[i].Step == step && (latestIdx < 0 || rec.Attempts[i].Attempt > rec.Attempts[latestIdx].Attempt) {
				latestIdx = i
			}
		}
		if latestIdx >= 0 {
			rec.Attempts[latestIdx].Status = SplitAttemptStatusFailed
			rec.Attempts[latestIdx].ErrorCode = "AGENT_FAILED"
			rec.Status = SplitBatchStatusFailed
			found = true
		}
		if !found {
			return ErrInternal()
		}
		rec.Rev++
		rec.UpdatedAt = rec.UpdatedAt.Add(time.Second)
		if err := tx.UpdateBatch(ctx, rec); err != nil {
			return err
		}
		updated = rec
		return nil
	})
	if txErr != nil {
		t.Fatalf("mark attempt failed: %+v", txErr)
	}
	return updated
}

func splitAuditStringList(v any) []string {
	switch typed := v.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func TestSplitBatchAgentCreateCancelGenerateAndAuditRun(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, _ := env.eligibleRequirement("Agent split", nil)
	env.addAgent(SplitAgentCandidate{
		ID: env.agentA, Name: "Epic builder", TenantID: env.tenantA, WorkspaceID: env.wsA1,
		ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active",
		Visibility: "workspace", RestrictedCapable: true,
	})
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	steps := []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}

	createBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	createKey := uuid.NewString()
	createdRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(createKey, ""))
	created := splitDecodeBatch(t, createdRec, http.StatusAccepted)
	if created.Status != SplitBatchStatusGenerating || created.Rev != 1 || len(created.Attempts) != 1 {
		t.Fatalf("agent create = %+v", created)
	}
	attempt := created.Attempts[0]
	if attempt.Step != SplitKindEpic || attempt.Attempt != 1 || attempt.Status != SplitAttemptStatusRunning || attempt.RunID == nil || !validUUID(*attempt.RunID) {
		t.Fatalf("initial attempt = %+v", attempt)
	}
	genCalls := env.gen.Calls()
	if len(genCalls) != 1 || genCalls[0].BatchID != created.ID || genCalls[0].AgentID != env.agentA || genCalls[0].Step != SplitKindEpic || genCalls[0].Attempt != 1 {
		t.Fatalf("generator calls = %+v", genCalls)
	}
	firstRunID := *attempt.RunID
	replayRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(createKey, ""))
	replay := splitDecodeBatch(t, replayRec, http.StatusAccepted)
	if replayRec.Header().Get(HeaderReplayed) != "true" || replay.ID != created.ID || len(env.gen.Calls()) != 1 {
		t.Fatalf("create replay header=%q batch=%+v generator calls=%d", replayRec.Header().Get(HeaderReplayed), replay, len(env.gen.Calls()))
	}

	cancelKey := uuid.NewString()
	cancelRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(cancelKey, "1"))
	cancelled := splitDecodeBatch(t, cancelRec, http.StatusOK)
	if cancelled.Status != SplitBatchStatusReview || cancelled.Rev != 2 || len(cancelled.Attempts) != 1 || cancelled.Attempts[0].Status != SplitAttemptStatusCancelled {
		t.Fatalf("cancel = %+v", cancelled)
	}
	cancelReplayRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(cancelKey, "1"))
	if cancelReplayRec.Code != http.StatusOK || cancelReplayRec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("cancel replay status=%d header=%q", cancelReplayRec.Code, cancelReplayRec.Header().Get(HeaderReplayed))
	}
	staleCancel := env.do(http.MethodPost, splitBatchPath(created.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(uuid.NewString(), "1"))
	assertError(t, staleCancel, http.StatusConflict, CodeRevConflict)

	// Edit the tree and confirm: audit and event record the cancelled run.
	treeRec := env.putTree(t, cancelled, uuid.NewString(), []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic one")}, steps, false)
	review := splitDecodeBatch(t, treeRec, http.StatusOK)
	if review.Status != SplitBatchStatusReview || review.Rev != 3 || len(review.Nodes) != 1 {
		t.Fatalf("review = %+v", review)
	}
	confirmRec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
	committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
		t.Fatalf("committed = %+v", committed)
	}
	events := env.store.Events()
	if len(events) != 1 || len(events[0].RunIDs) != 1 || events[0].RunIDs[0] != firstRunID {
		t.Fatalf("confirmation event run ids = %+v, want %s", events, firstRunID)
	}
	audits := splitBatchFindAudit(env.audit.Records(), created.ID, "success", "confirm")
	if len(audits) == 0 || audits[len(audits)-1].ActorID != env.memberA {
		t.Fatalf("confirm audits = %+v", audits)
	}
	runIDs := splitAuditStringList(audits[len(audits)-1].Metadata["run_ids"])
	if len(runIDs) != 1 || runIDs[0] != firstRunID {
		t.Fatalf("audit run_ids = %v, want %s", runIDs, firstRunID)
	}

	// Generate lifecycle on a fresh agent batch: first continue, retry_of
	// validation, active attempt conflict and replay.
	secondRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(uuid.NewString(), ""))
	second := splitDecodeBatch(t, secondRec, http.StatusAccepted)
	cancelSecond := splitDecodeBatch(t, env.do(http.MethodPost, splitBatchPath(second.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(uuid.NewString(), "1")), http.StatusOK)
	if cancelSecond.Rev != 2 {
		t.Fatalf("second cancel = %+v", cancelSecond)
	}
	genKey := uuid.NewString()
	genBody := map[string]any{"step": SplitKindEpic}
	genRec := env.do(http.MethodPost, splitBatchPath(second.ID)+"/generate", humanP(env.memberA), jsonBody(genBody), writeHeaders(genKey, "2"))
	generating := splitDecodeBatch(t, genRec, http.StatusAccepted)
	if generating.Status != SplitBatchStatusGenerating || generating.Rev != 3 || len(generating.Attempts) != 2 {
		t.Fatalf("generate = %+v", generating)
	}
	if generating.Attempts[1].Attempt != 2 || generating.Attempts[1].Status != SplitAttemptStatusRunning || generating.Attempts[1].RunID == nil {
		t.Fatalf("generated attempt = %+v", generating.Attempts)
	}
	genReplayRec := env.do(http.MethodPost, splitBatchPath(second.ID)+"/generate", humanP(env.memberA), jsonBody(genBody), writeHeaders(genKey, "2"))
	if genReplayRec.Code != http.StatusAccepted || genReplayRec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("generate replay status=%d header=%q", genReplayRec.Code, genReplayRec.Header().Get(HeaderReplayed))
	}
	activeConflict := env.do(http.MethodPost, splitBatchPath(second.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindEpic}), writeHeaders(uuid.NewString(), "3"))
	assertError(t, activeConflict, http.StatusConflict, CodeRevConflict)

	failedBatch := env.markLatestAttemptFailed(t, second.ID, SplitKindEpic)
	if failedBatch.Status != SplitBatchStatusFailed || failedBatch.Rev != 4 {
		t.Fatalf("failed batch = %+v", failedBatch)
	}
	badRetry := env.do(http.MethodPost, splitBatchPath(second.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindEpic, "retry_of": 1}), writeHeaders(uuid.NewString(), "4"))
	assertError(t, badRetry, http.StatusBadRequest, CodeInvalidField)
	retryRec := env.do(http.MethodPost, splitBatchPath(second.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindEpic, "retry_of": 2}), writeHeaders(uuid.NewString(), "4"))
	retried := splitDecodeBatch(t, retryRec, http.StatusAccepted)
	if retried.Status != SplitBatchStatusGenerating || retried.Rev != 5 || len(retried.Attempts) != 3 || retried.Attempts[2].Attempt != 3 || retried.Attempts[2].RunID == nil {
		t.Fatalf("retry generate = %+v", retried)
	}
	if *retried.Attempts[0].RunID == *retried.Attempts[2].RunID {
		t.Fatalf("retry reused run id %s", *retried.Attempts[2].RunID)
	}

	// Manual steps cannot be generated.
	manualOpts := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	manualSteps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
	manualBatch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, manualOpts.SnapshotHash, manualSteps, false)
	manualGen := env.do(http.MethodPost, splitBatchPath(manualBatch.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindStory}), writeHeaders(uuid.NewString(), "1"))
	assertError(t, manualGen, http.StatusBadRequest, CodeInvalidField)

	// A manual first layer prefills and pauses; later agent layers are not
	// started until explicitly generated.
	mixedSteps := []SplitStep{splitManualStep(SplitKindEpic), splitAgentStep(SplitKindStory, env.agentA)}
	mixedBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    manualOpts.SnapshotHash,
		"steps":            mixedSteps,
		"include_children": false,
	}
	callsBefore := len(env.gen.Calls())
	mixed := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(mixedBody), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
	if mixed.Status != SplitBatchStatusReview || len(mixed.Attempts) != 0 || mixed.Rev != 1 {
		t.Fatalf("mixed manual-first batch = %+v", mixed)
	}
	if len(env.gen.Calls()) != callsBefore {
		t.Fatalf("manual-first create started generation: calls=%d", len(env.gen.Calls())-callsBefore)
	}
}

func TestSplitBatchStoryAppendAndStorySplit(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, baseline := env.eligibleRequirement("Story split source", nil)
	epic := env.seedEpic(req, baseline.ID, "Epic", TemplateStateInDevelopment)
	story := env.seedStory(epic, baseline.ID, "Story", TemplateStateInDevelopment, nil)
	primaryIssue := env.seedIssue(env.projA, "Existing primary issue")
	if _, err := env.stories.ApplyLinks(env.ctx, env.tenantA, story.ID, story.Rev, StoryLinkMutation{SetIssue: true, IssueID: primaryIssue, Primary: true}, env.adminA, env.nextNow()); err != nil {
		t.Fatalf("link primary issue: %+v", err)
	}

	t.Run("append sub-issues under the locked existing primary", func(t *testing.T) {
		options := env.optionsSnapshot(t, SplitSourceStory, story.ID, humanP(env.memberA))
		if len(options.Steps) != 1 || options.Steps[0].Kind != SplitKindSubIssue || !options.Steps[0].ManualAllowed {
			t.Fatalf("story append options steps = %+v", options.Steps)
		}
		steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
		body := map[string]any{
			"source":              map[string]any{"kind": SplitSourceStory, "id": story.ID, "rev": options.SourceRev},
			"snapshot_hash":       options.SnapshotHash,
			"steps":               steps,
			"include_children":    false,
			"existing_primary_id": primaryIssue,
		}
		batch := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		if batch.Status != SplitBatchStatusReview || batch.Source.Kind != SplitSourceStory {
			t.Fatalf("append batch = %+v", batch)
		}
		nodes := []SplitNode{splitTestNode("u1", "", SplitKindSubIssue, "Sub-issue one")}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
		confirmRec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
		committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
			t.Fatalf("append committed = %+v", committed)
		}
		item := committed.Result[0]
		if item.Kind != SplitKindSubIssue || item.ParentID == nil || *item.ParentID != primaryIssue {
			t.Fatalf("append result item = %+v, want parent %s", item, primaryIssue)
		}
		writes := env.writers[SplitKindSubIssue].Calls()
		if len(writes) != 1 {
			t.Fatalf("sub_issue writer calls = %+v", writes)
		}
		write := writes[0]
		if write.ExistingPrimaryID != primaryIssue || write.Parent == nil || write.Parent.Kind != "issue" || write.Parent.ID != primaryIssue {
			t.Fatalf("sub_issue write request = %+v", write)
		}
		origins := env.store.Origins()
		if len(origins) != 1 || origins[0].ParentKind != "issue" || origins[0].ParentID != primaryIssue || origins[0].Kind != SplitKindSubIssue {
			t.Fatalf("append origins = %+v", origins)
		}
	})

	t.Run("append to story without primary conflicts", func(t *testing.T) {
		unlinked := env.seedStory(epic, baseline.ID, "Unlinked story", TemplateStateInDevelopment, nil)
		options := env.optionsSnapshot(t, SplitSourceStory, unlinked.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindSubIssue)}
		body := map[string]any{
			"source":              map[string]any{"kind": SplitSourceStory, "id": unlinked.ID, "rev": options.SourceRev},
			"snapshot_hash":       options.SnapshotHash,
			"steps":               steps,
			"include_children":    false,
			"existing_primary_id": primaryIssue,
		}
		rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
		assertError(t, rec, http.StatusConflict, "ALREADY_LINKED")
	})

	t.Run("unlinked story splits to a primary issue", func(t *testing.T) {
		unlinked := env.seedStory(epic, baseline.ID, "Normal story", TemplateStateInDevelopment, nil)
		options := env.optionsSnapshot(t, SplitSourceStory, unlinked.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindIssue)}
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceStory, "id": unlinked.ID, "rev": options.SourceRev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		batch := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		nodes := []SplitNode{splitTestNode("i1", "", SplitKindIssue, "Primary issue one")}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), nodes, steps, false), http.StatusOK)
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if len(committed.Result) != 1 || committed.Result[0].Kind != SplitKindIssue || committed.Result[0].ParentID != nil {
			t.Fatalf("story split result = %+v", committed.Result)
		}
		writes := env.writers[SplitKindIssue].Calls()
		if len(writes) != 1 || writes[0].SourceKind != SplitSourceStory || writes[0].Parent != nil {
			t.Fatalf("issue write requests = %+v", writes)
		}
	})
}

func TestSplitBatchValidationAuthAndConflicts(t *testing.T) {
	env := newSplitBatchTestEnv(t, nil)
	req, _ := env.eligibleRequirement("Validation split", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
	createBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}

	t.Run("idempotency key and if-match validation", func(t *testing.T) {
		missingKey := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), nil)
		e := assertError(t, missingKey, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderIdempotencyKey {
			t.Fatalf("missing key field = %q", e.Field)
		}
		badKey := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders("not-a-uuid", ""))
		assertError(t, badKey, http.StatusBadRequest, CodeInvalidField)
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		noIfMatch := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(env.memberA), jsonBody(map[string]any{"nodes": splitTestTreeEpicStory(), "steps": steps, "include_children": false}), writeHeaders(uuid.NewString(), ""))
		e = assertError(t, noIfMatch, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderIfMatch {
			t.Fatalf("missing If-Match field = %q", e.Field)
		}
		stale := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(env.memberA), jsonBody(map[string]any{"nodes": []SplitNode{}, "steps": steps, "include_children": false}), writeHeaders(uuid.NewString(), "9"))
		assertError(t, stale, http.StatusConflict, CodeRevConflict)
		badBody := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), `{"unexpected":true}`, writeHeaders(uuid.NewString(), ""))
		assertError(t, badBody, http.StatusBadRequest, CodeInvalidField)
	})

	t.Run("unauthenticated and cross tenant access", func(t *testing.T) {
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		unauth := env.do(http.MethodGet, splitBatchPath(batch.ID), nil, "", nil)
		assertError(t, unauth, http.StatusUnauthorized, CodeUnauthenticated)
		cross := env.do(http.MethodGet, splitBatchPath(batch.ID), humanP(env.outsiderB), "", nil)
		assertError(t, cross, http.StatusNotFound, CodeNotFound)
		missing := env.do(http.MethodGet, splitBatchPath(uuid.NewString()), humanP(env.memberA), "", nil)
		assertError(t, missing, http.StatusNotFound, CodeNotFound)
		badID := env.do(http.MethodGet, splitBatchPath("not-a-uuid"), humanP(env.memberA), "", nil)
		assertError(t, badID, http.StatusNotFound, CodeNotFound)
	})

	t.Run("initiator and human-only rules", func(t *testing.T) {
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)
		scope := env.projAScope()
		env.policies.Add(Policy{ID: testUUID(t, 61101), TenantID: env.tenantA, Scope: scope, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: env.agentA, Effect: EffectAllow})
		env.policies.Add(Policy{ID: testUUID(t, 61102), TenantID: env.tenantA, Scope: scope, Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agentA, Effect: EffectAllow})
		agentCreate := env.do(http.MethodPost, APIPrefix+"/split/batches", taskP(env.agentA, env.taskA, env.memberA), jsonBody(createBody), writeHeaders(uuid.NewString(), ""))
		assertError(t, agentCreate, http.StatusForbidden, CodeHumanRequired)
		agentConfirm := env.confirmBatch(t, taskP(env.agentA, env.taskA, env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, agentConfirm, http.StatusForbidden, CodeHumanRequired)
		otherConfirm := env.confirmBatch(t, humanP(env.leadA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, otherConfirm, http.StatusForbidden, CodeDenied)
		otherEdit := env.do(http.MethodPut, splitBatchPath(batch.ID)+"/tree", humanP(env.leadA), jsonBody(map[string]any{"nodes": []SplitNode{}, "steps": steps, "include_children": false}), writeHeaders(uuid.NewString(), "2"))
		assertError(t, otherEdit, http.StatusForbidden, CodeDenied)
		// Read access still works for another member of the same tenant.
		readRec := env.do(http.MethodGet, splitBatchPath(batch.ID), humanP(env.leadA), "", nil)
		if got := splitDecodeBatch(t, readRec, http.StatusOK); got.ID != batch.ID {
			t.Fatalf("lead read batch = %+v", got)
		}
	})

	t.Run("source rev snapshot and snowflake conflicts", func(t *testing.T) {
		staleBody := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev - 1},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		assertError(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(staleBody), writeHeaders(uuid.NewString(), "")), http.StatusConflict, CodeRevConflict)
		badSnap := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    "wrong-snapshot",
			"steps":            steps,
			"include_children": false,
		}
		assertError(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(badSnap), writeHeaders(uuid.NewString(), "")), http.StatusConflict, "BASELINE_CHANGED")
	})

	t.Run("tree validation and unresolved violations", func(t *testing.T) {
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		wrongRoot := env.putTree(t, batch, uuid.NewString(), []SplitNode{splitTestNode("s1", "", SplitKindStory, "Wrong root")}, steps, false)
		assertError(t, wrongRoot, http.StatusUnprocessableEntity, CodeInvalidTree)
		dup := env.putTree(t, batch, uuid.NewString(), []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Epic one"),
			splitTestNode("e1", "", SplitKindEpic, "Epic two"),
		}, steps, false)
		assertError(t, dup, http.StatusUnprocessableEntity, CodeInvalidTree)
		unknownParent := env.putTree(t, batch, uuid.NewString(), []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Epic one"),
			splitTestNode("s1", "missing", SplitKindStory, "Story one"),
		}, steps, false)
		assertError(t, unknownParent, http.StatusUnprocessableEntity, CodeInvalidTree)
		blankTitleNode := splitTestNode("e1", "", SplitKindEpic, "Epic one")
		blankTitleNode.Fields.Title = " "
		blank := env.putTree(t, batch, uuid.NewString(), []SplitNode{blankTitleNode}, steps, false)
		assertError(t, blank, http.StatusUnprocessableEntity, CodeInvalidTree)

		// Missing story under epic is a violation and cannot be confirmed.
		incomplete := []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic one")}
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), incomplete, steps, false), http.StatusOK)
		if len(review.Violations) == 0 {
			t.Fatalf("incomplete tree violations = %+v, want at least one", review.Violations)
		}
		confirmRec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, confirmRec, http.StatusUnprocessableEntity, CodeInvalidTree)

		// Confirm rejects malformed hashes and forbidden client fields.
		wrongHash := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), strings.Repeat("b", 64), review.SnapshotHash, review.Rev)
		assertError(t, wrongHash, http.StatusUnprocessableEntity, CodeInvalidTree)
		extraField := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/confirm", humanP(env.memberA), jsonBody(map[string]any{"tree_hash": review.TreeHash, "snapshot_hash": review.SnapshotHash, "confirmed_by": env.leadA}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev)))
		assertError(t, extraField, http.StatusBadRequest, CodeInvalidField)
		snapshotMismatch := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, "another-snapshot", review.Rev)
		assertError(t, snapshotMismatch, http.StatusConflict, "BASELINE_CHANGED")
	})

	t.Run("source snapshot change after draft conflicts", func(t *testing.T) {
		freshReq, _ := env.eligibleRequirement("Snapshot drift", nil)
		freshOpts := env.optionsSnapshot(t, SplitSourceRequirement, freshReq.ID, humanP(env.memberA))
		batch := env.seedManualBatch(t, SplitSourceRequirement, freshReq.ID, freshReq.Rev, freshOpts.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)
		env.updateRequirement(freshReq.ID, func(rec *RequirementRecord) {
			rec.Title = "Snapshot drift changed"
		})
		rec := env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, rec, http.StatusConflict, "BASELINE_CHANGED")
		if len(env.store.Targets()) != 0 {
			t.Fatalf("changed snapshot wrote targets: %+v", env.store.Targets())
		}
	})

	t.Run("missing writer port rejects confirmation", func(t *testing.T) {
		noIssueWriter := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			writers := map[string]SplitTargetWriter{}
			for kind, writer := range deps.Writers {
				if kind == SplitKindIssue {
					continue
				}
				writers[kind] = writer
			}
			deps.Writers = writers
		})
		r, _ := noIssueWriter.eligibleRequirement("No issue writer", nil)
		o := noIssueWriter.optionsSnapshot(t, SplitSourceRequirement, r.ID, humanP(noIssueWriter.memberA))
		s := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory), splitManualStep(SplitKindIssue)}
		b := noIssueWriter.seedManualBatch(t, SplitSourceRequirement, r.ID, r.Rev, o.SnapshotHash, s, false)
		rv := splitDecodeBatch(t, noIssueWriter.putTree(t, b, uuid.NewString(), splitTestTreeEpicStoryIssue(), s, false), http.StatusOK)
		rec := noIssueWriter.confirmBatch(t, humanP(noIssueWriter.memberA), rv, uuid.NewString(), rv.TreeHash, rv.SnapshotHash, rv.Rev)
		assertError(t, rec, http.StatusServiceUnavailable, "PORT_UNAVAILABLE")
		if len(noIssueWriter.store.Targets()) != 0 || len(noIssueWriter.store.Events()) != 0 {
			t.Fatalf("missing writer wrote state")
		}
	})

	t.Run("generator unavailable rejects agent creation", func(t *testing.T) {
		noGen := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
			deps.Generator = nil
		})
		r, _ := noGen.eligibleRequirement("No generator", nil)
		noGen.addAgent(SplitAgentCandidate{
			ID: noGen.agentA, Name: "Epic builder", TenantID: noGen.tenantA, WorkspaceID: noGen.wsA1,
			ScopeType: "workspace", ScopeID: noGen.wsA1, LifecycleStatus: "active",
			Visibility: "workspace", RestrictedCapable: true,
		})
		o := noGen.optionsSnapshot(t, SplitSourceRequirement, r.ID, humanP(noGen.memberA))
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": r.ID, "rev": r.Rev},
			"snapshot_hash":    o.SnapshotHash,
			"steps":            []SplitStep{splitAgentStep(SplitKindEpic, noGen.agentA)},
			"include_children": false,
		}
		rec := noGen.do(http.MethodPost, APIPrefix+"/split/batches", humanP(noGen.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
		assertError(t, rec, http.StatusServiceUnavailable, "PORT_UNAVAILABLE")
	})
}
