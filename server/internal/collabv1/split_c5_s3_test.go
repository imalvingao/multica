package collabv1

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

func splitC5EpicOutput(t *testing.T) string {
	t.Helper()
	return splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "C5 Epic Alpha"),
		splitCandidateItem(SplitOrphanSource, "C5 Epic Beta"),
	})
}

func splitC5StoryOutput(t *testing.T) string {
	t.Helper()
	return splitCandidateJSON(t, SplitKindStory, []map[string]any{
		splitCandidateItem("e1", "C5 Story Alpha One"),
		splitCandidateItem("e1", "C5 Story Alpha Two"),
		splitCandidateItem("e2", "C5 Story Beta One"),
		splitCandidateItem("e2", "C5 Story Beta Two"),
	})
}

func splitC5IssueOutput(t *testing.T) string {
	t.Helper()
	return splitCandidateJSON(t, SplitKindIssue, []map[string]any{
		splitCandidateItem("s1", "C5 Issue Alpha One"),
		splitCandidateItem("s2", "C5 Issue Alpha Two"),
		splitCandidateItem("s3", "C5 Issue Beta One"),
		splitCandidateItem("s4", "C5 Issue Beta Two"),
	})
}

func splitC5KindCounts(nodes []SplitNodeRecord) map[string]int {
	out := map[string]int{}
	for _, node := range nodes {
		out[node.Kind]++
	}
	return out
}

func splitC5AssertKindCounts(t *testing.T, label string, nodes []SplitNodeRecord, want map[string]int) {
	t.Helper()
	got := splitC5KindCounts(nodes)
	for kind, count := range want {
		if got[kind] != count {
			t.Fatalf("%s %s count = %d, want %d (all=%v)", label, kind, got[kind], count, got)
		}
	}
}

func splitC5EpicSnapshot(nodes []SplitNodeRecord) []SplitNode {
	out := []SplitNode{}
	for _, node := range nodes {
		if node.Kind == SplitKindEpic {
			out = append(out, cloneSplitNode(node.SplitNode))
		}
	}
	return out
}

func splitC5AssertNodesEqual(t *testing.T, label string, got, want []SplitNode) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s nodes = %d, want %d", label, len(got), len(want))
	}
	for i := range want {
		gb, _ := json.Marshal(got[i])
		wb, _ := json.Marshal(want[i])
		if string(gb) != string(wb) {
			t.Fatalf("%s node[%d] changed:\n got=%s\nwant=%s", label, i, gb, wb)
		}
	}
}

func splitC5AssertNoWrites(t *testing.T, label string, env *splitExternalBridgeEnv) {
	t.Helper()
	if len(env.store.Targets()) != 0 || len(env.store.Origins()) != 0 || len(env.store.Events()) != 0 {
		t.Fatalf("%s created business objects: targets=%d origins=%d events=%d", label,
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}
}

// TestSplitC5S3K6SimulatedFaultRecoveryIdempotentConfirmAndAssociations covers
// K6 with the real adapter, worker, bridge, scheduler, memory stores and
// controlled provider fixtures (no real external API). A story-layer fault
// leaves reviewed epics intact, writes zero business objects, a same-key retry
// adds exactly one attempt/call and replays once, generation recovers to a
// 2/4/4 reviewed tree, human edit + confirm writes 2 epics, 4 stories and 4
// issues, confirm replay is frozen, origins trace both directions through the
// application trace endpoint, and the manual path still works in the same
// service instance.
func TestSplitC5S3K6SimulatedFaultRecoveryIdempotentConfirmAndAssociations(t *testing.T) {
	sourceSentinel := "C5-K6-SOURCE-SENTINEL-4e2a"
	providerSentinel := "C5-K6-PROVIDER-BODY-9b61"
	env := newSplitExternalBridgeEnv(t)
	writerCounts := func() (int, int, int) {
		return len(env.writers[SplitKindEpic].Calls()), len(env.writers[SplitKindStory].Calls()), len(env.writers[SplitKindIssue].Calls())
	}
	assertNoWriterCalls := func(label string) {
		t.Helper()
		e, st, i := writerCounts()
		if e != 0 || st != 0 || i != 0 {
			t.Fatalf("%s writers called: epic=%d story=%d issue=%d", label, e, st, i)
		}
	}
	assertWriters := func(label string, wantE, wantS, wantI int) {
		t.Helper()
		e, st, i := writerCounts()
		if e != wantE || st != wantS || i != wantI {
			t.Fatalf("%s writers epic=%d story=%d issue=%d, want %d/%d/%d", label, e, st, i, wantE, wantS, wantI)
		}
	}

	epicOut := splitC5EpicOutput(t)
	storyOut := splitC5StoryOutput(t)
	issueOut := splitC5IssueOutput(t)
	provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
		content := issueOut
		switch n {
		case 1:
			content = epicOut
		case 2:
			content = `{"schema":"split.v1","step":"story","items":[`
		case 3:
			content = storyOut
		case 4:
			content = issueOut
		}
		body := splitProviderCompletionBody("model-two", map[string]any{"role": "assistant", "content": content}, map[string]any{
			"x_c5_sentinel": providerSentinel,
		})
		return splitProviderJSON(req, http.StatusOK, nil, body, true), nil
	}}
	adapter := splitFaultAdapter(env, provider, 0)
	worker := env.newBridgeWorker(adapter)

	batch := env.createLayered(t, "C5 K6 recovery "+sourceSentinel, 3)
	req := env.rec(t, batch.ID).Source

	/* Layer 1: epics succeed and are reviewed. */
	epicJob := env.claim(t)
	if err := worker.Process(env.ctx, *epicJob); err != nil {
		t.Fatalf("process epic: %v", err)
	}
	afterEpic := env.rec(t, batch.ID)
	if afterEpic.Status != SplitBatchStatusGenerating || len(afterEpic.Nodes) != 2 || provider.count() != 1 {
		t.Fatalf("after epic status=%s nodes=%d provider=%d", afterEpic.Status, len(afterEpic.Nodes), provider.count())
	}
	epicSnapshot := splitC5EpicSnapshot(afterEpic.Nodes)

	/* Layer 2 attempt 1: simulated invalid output fault, zero automatic rerun. */
	storyJob := env.claim(t)
	if storyJob.Step != SplitKindStory || storyJob.Attempt != 1 {
		t.Fatalf("claimed story job = %+v", storyJob)
	}
	if err := worker.Process(env.ctx, *storyJob); err != nil {
		t.Fatalf("process failing story: %v", err)
	}
	failed := env.rec(t, batch.ID)
	storyAttempt1 := splitExtAttemptRec(t, failed, SplitKindStory, 1)
	if failed.Status != SplitBatchStatusFailed || storyAttempt1.Status != SplitAttemptStatusFailed ||
		storyAttempt1.ErrorCode != SplitAttemptErrorInvalidOutput {
		t.Fatalf("after story fault status=%s attempt=%+v", failed.Status, storyAttempt1)
	}
	if provider.count() != 2 {
		t.Fatalf("provider calls after fault = %d, want 2 (no auto retry)", provider.count())
	}
	if len(failed.Nodes) != 2 {
		t.Fatalf("story fault changed reviewed epic nodes: %d", len(failed.Nodes))
	}
	splitC5AssertNodesEqual(t, "reviewed epics after failure", splitC5EpicSnapshot(failed.Nodes), epicSnapshot)
	splitC5AssertNoWrites(t, "after fault", env)
	assertNoWriterCalls("after fault")
	if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
		t.Fatalf("unexpected automatic retry after fault: %+v err=%v", next, err)
	}
	extJobsAfterFault, _, extPendingAfterFault := splitExtJobCounts(env.store)
	if extJobsAfterFault != 2 || extPendingAfterFault != 0 {
		t.Fatalf("outbox after fault = external:%d pending:%d, want 2/0", extJobsAfterFault, extPendingAfterFault)
	}

	/* Manual retry with a single idempotency key: new attempt/call once. */
	retryKey := uuid.NewString()
	retryBody := map[string]any{"step": SplitKindStory, "retry_of": 1}
	retryRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(retryBody), writeHeaders(retryKey, fmt.Sprintf("%d", failed.Rev)))
	retried := splitDecodeBatch(t, retryRec, http.StatusAccepted)
	if retried.Status != SplitBatchStatusGenerating || len(retried.Attempts) != 3 {
		t.Fatalf("retry response = %+v", retried)
	}
	attempt2 := splitExtAttemptRec(t, env.rec(t, batch.ID), SplitKindStory, 2)
	if attempt2.Status != SplitAttemptStatusPending || attempt2.CallID == "" || attempt2.CallID == storyAttempt1.CallID {
		t.Fatalf("story retry attempt = %+v", attempt2)
	}
	if provider.count() != 2 {
		t.Fatalf("generate retry called provider before dispatch: %d", provider.count())
	}
	extJobsAfterRetry, _, extPendingAfterRetry := splitExtJobCounts(env.store)
	if extJobsAfterRetry != 3 || extPendingAfterRetry != 1 {
		t.Fatalf("outbox after retry = external:%d pending:%d, want 3/1", extJobsAfterRetry, extPendingAfterRetry)
	}

	/* Same key + same body replays the accepted response and adds nothing. */
	replayRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(retryBody), writeHeaders(retryKey, fmt.Sprintf("%d", failed.Rev)))
	replayed := splitDecodeBatch(t, replayRec, http.StatusAccepted)
	if replayed.Rev != retried.Rev || len(replayed.Attempts) != 3 ||
		replayed.Attempts[2].CallID == nil || *replayed.Attempts[2].CallID != attempt2.CallID {
		t.Fatalf("retry replay = %+v, want call %s", replayed, attempt2.CallID)
	}
	if got := len(env.rec(t, batch.ID).Attempts); got != 3 {
		t.Fatalf("retry replay added attempts: %d", got)
	}
	if extJobs, _, pending := splitExtJobCounts(env.store); extJobs != 3 || pending != 1 {
		t.Fatalf("retry replay changed outbox: external:%d pending:%d", extJobs, pending)
	}
	if provider.count() != 2 {
		t.Fatalf("retry replay called provider: %d", provider.count())
	}

	/* Same key with a different body is 409 KEY_REUSED and writes nothing. */
	diffBody := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": "p2",
			"agent_id":   env.agent2,
			"generation": 3,
		},
	}
	reuseRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(diffBody), writeHeaders(retryKey, fmt.Sprintf("%d", failed.Rev)))
	if reuseRec.Code != http.StatusConflict || !strings.Contains(reuseRec.Body.String(), "KEY_REUSED") {
		t.Fatalf("same key different body = %d body=%s, want 409 KEY_REUSED", reuseRec.Code, reuseRec.Body.String())
	}
	if got := len(env.rec(t, batch.ID).Attempts); got != 3 {
		t.Fatalf("reused key added attempts: %d", got)
	}
	if extJobs, _, pending := splitExtJobCounts(env.store); extJobs != 3 || pending != 1 {
		t.Fatalf("reused key changed outbox: external:%d pending:%d", extJobs, pending)
	}

	/* Retry attempt succeeds with 4 stories and auto-advances to the issue layer. */
	retryJob := env.claim(t)
	if retryJob.Step != SplitKindStory || retryJob.Attempt != 2 || retryJob.CallID != attempt2.CallID {
		t.Fatalf("claimed retry job = %+v, want story#2 call %s", retryJob, attempt2.CallID)
	}
	if err := worker.Process(env.ctx, *retryJob); err != nil {
		t.Fatalf("process story retry: %v", err)
	}
	afterStory := env.rec(t, batch.ID)
	if afterStory.Status != SplitBatchStatusGenerating || len(afterStory.Nodes) != 6 || provider.count() != 3 {
		t.Fatalf("after story retry status=%s nodes=%d provider=%d", afterStory.Status, len(afterStory.Nodes), provider.count())
	}
	splitC5AssertNodesEqual(t, "reviewed epics after story recovery", splitC5EpicSnapshot(afterStory.Nodes), epicSnapshot)
	splitC5AssertKindCounts(t, "after story", afterStory.Nodes, map[string]int{SplitKindEpic: 2, SplitKindStory: 4})
	splitC5AssertNoWrites(t, "after story recovery", env)
	assertNoWriterCalls("after story recovery")
	extJobsAfterStory, _, extPendingAfterStory := splitExtJobCounts(env.store)
	if extJobsAfterStory != 4 || extPendingAfterStory != 1 {
		t.Fatalf("outbox after story success = external:%d pending:%d, want 4/1", extJobsAfterStory, extPendingAfterStory)
	}

	/* Layer 3: issue succeeds, tree rests in review with 2/4/4 nodes. */
	issueJob := env.claim(t)
	if issueJob.Step != SplitKindIssue || issueJob.Attempt != 1 {
		t.Fatalf("claimed issue job = %+v", issueJob)
	}
	if err := worker.Process(env.ctx, *issueJob); err != nil {
		t.Fatalf("process issue: %v", err)
	}
	reviewRec := env.rec(t, batch.ID)
	if reviewRec.Status != SplitBatchStatusReview || len(reviewRec.Nodes) != 10 || provider.count() != 4 {
		t.Fatalf("after issue status=%s nodes=%d provider=%d", reviewRec.Status, len(reviewRec.Nodes), provider.count())
	}
	splitC5AssertKindCounts(t, "review tree", reviewRec.Nodes, map[string]int{SplitKindEpic: 2, SplitKindStory: 4, SplitKindIssue: 4})
	splitC5AssertNodesEqual(t, "reviewed epics after issue", splitC5EpicSnapshot(reviewRec.Nodes), epicSnapshot)
	splitC5AssertNoWrites(t, "before confirm", env)
	assertNoWriterCalls("before confirm")
	// Sentinel scan of the stored batch response.
	reviewContract := reviewRec.Contract()
	batchJSON, _ := json.Marshal(reviewContract)
	splitAssertNoSentinel(t, "review batch", string(batchJSON), []string{sourceSentinel, providerSentinel, "provider-secret", splitExtTemplateOne})

	/* Human edit + confirm writes exactly 2/4/4 targets. */
	editedNodes := append([]SplitNode{}, reviewContract.Nodes...)
	editedNodes[0].Fields.Title = editedNodes[0].Fields.Title + " edited"
	editRec := env.putTree(t, SplitBatch{ID: reviewContract.ID, Rev: reviewContract.Rev}, uuid.NewString(),
		editedNodes, reviewContract.Steps, reviewContract.IncludeChildren)
	edited := splitDecodeBatch(t, editRec, http.StatusOK)
	if edited.TreeHash == reviewRec.TreeHash || len(edited.Nodes) != 10 {
		t.Fatalf("edited tree hash=%s nodes=%d", edited.TreeHash, len(edited.Nodes))
	}
	splitC5AssertNoWrites(t, "after edit", env)

	confirmKey := uuid.NewString()
	confirmRec := env.confirmBatch(t, humanP(env.memberA), edited, confirmKey, edited.TreeHash, edited.SnapshotHash, edited.Rev)
	committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 10 {
		t.Fatalf("committed = status:%s results:%d", committed.Status, len(committed.Result))
	}
	resultCounts := map[string]int{}
	for _, item := range committed.Result {
		resultCounts[item.Kind]++
	}
	if resultCounts[SplitKindEpic] != 2 || resultCounts[SplitKindStory] != 4 || resultCounts[SplitKindIssue] != 4 {
		t.Fatalf("confirm result counts = %v, want 2/4/4", resultCounts)
	}
	assertWriters("confirm", 2, 4, 4)
	if len(env.store.Targets()) != 10 || len(env.store.Origins()) != 10 || len(env.store.Events()) != 1 {
		t.Fatalf("confirm state targets=%d origins=%d events=%d, want 10/10/1",
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}

	/* Confirm replay (same key and frozen committed tree) writes nothing. */
	replayConfirmRec := env.confirmBatch(t, humanP(env.memberA), edited, confirmKey, edited.TreeHash, edited.SnapshotHash, edited.Rev)
	replayedConfirm := splitDecodeBatch(t, replayConfirmRec, http.StatusOK)
	if replayConfirmRec.Header().Get(HeaderReplayed) != "true" || len(replayedConfirm.Result) != 10 ||
		replayedConfirm.Result[0].ID != committed.Result[0].ID || replayedConfirm.Result[9].ID != committed.Result[9].ID {
		t.Fatalf("confirm replay = header:%q results:%d", replayConfirmRec.Header().Get(HeaderReplayed), len(replayedConfirm.Result))
	}
	frozenRec := env.confirmBatch(t, humanP(env.memberA), committed, uuid.NewString(), committed.TreeHash, committed.SnapshotHash, committed.Rev)
	frozen := splitDecodeBatch(t, frozenRec, http.StatusOK)
	if len(frozen.Result) != 10 || frozen.Result[0].ID != committed.Result[0].ID {
		t.Fatalf("frozen confirm result = %+v", frozen.Result)
	}
	if len(env.store.Targets()) != 10 || len(env.store.Origins()) != 10 || len(env.store.Events()) != 1 {
		t.Fatalf("confirm replay duplicated writes: targets=%d origins=%d events=%d",
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}
	assertWriters("confirm replay", 2, 4, 4)

	/* Bidirectional associations: result parent links and origin queries both ways. */
	resultByLocal := map[string]SplitResultItem{}
	for _, item := range committed.Result {
		resultByLocal[item.LocalID] = item
	}
	for _, item := range committed.Result {
		origins, oerr := env.store.ListOrigins(env.ctx, SplitOriginQuery{
			Scope: reviewRec.Scope, TargetID: item.ID, Kind: item.Kind,
		})
		if oerr != nil || len(origins) != 1 {
			t.Fatalf("origin lookup by target %s = %+v err=%+v", item.ID, origins, oerr)
		}
		origin := origins[0]
		if origin.TargetID != item.ID || origin.LocalID != item.LocalID || origin.BatchID != batch.ID {
			t.Fatalf("origin %s mismatch: %+v item=%+v", item.LocalID, origin, item)
		}
		if item.ParentID == nil {
			if origin.ParentKind != SplitSourceRequirement || origin.ParentID != req.ID {
				t.Fatalf("root origin parent = %s/%s, want requirement/%s", origin.ParentKind, origin.ParentID, req.ID)
			}
		} else {
			if origin.ParentID != *item.ParentID {
				t.Fatalf("origin %s parent = %s, want result parent %s", item.LocalID, origin.ParentID, *item.ParentID)
			}
			back, berr := env.store.ListOrigins(env.ctx, SplitOriginQuery{
				Scope: reviewRec.Scope, ParentID: *item.ParentID,
			})
			if berr != nil || len(back) == 0 {
				t.Fatalf("reverse origin lookup for parent %s = %+v err=%+v", *item.ParentID, back, berr)
			}
			found := false
			for _, candidate := range back {
				if candidate.TargetID == item.ID {
					found = true
				}
			}
			if !found {
				t.Fatalf("parent %s does not list child %s", *item.ParentID, item.ID)
			}
		}
	}
	if resultByLocal["s1"].ParentID == nil || *resultByLocal["s1"].ParentID != resultByLocal["e1"].ID ||
		resultByLocal["i1"].ParentID == nil || *resultByLocal["i1"].ParentID != resultByLocal["s1"].ID {
		t.Fatalf("result parent chain mismatch: %+v", committed.Result)
	}

	/* Manual path remains available in the same service: create, confirm 1/1. */
	manualReq, _ := env.eligibleRequirement("C5 K6 manual path", nil)
	manualOptions := env.optionsSnapshot(t, SplitSourceRequirement, manualReq.ID, humanP(env.memberA))
	manualSteps := []map[string]any{{"kind": SplitKindEpic}, {"kind": SplitKindStory}}
	manualBody := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": manualReq.ID, "rev": manualReq.Rev},
		"snapshot_hash":    manualOptions.SnapshotHash,
		"steps":            manualSteps,
		"include_children": false,
	}
	manualRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA),
		jsonBody(manualBody), writeHeaders(uuid.NewString(), ""))
	manual := splitDecodeBatch(t, manualRec, http.StatusCreated)
	if manual.Executor != SplitExecutorLocal {
		t.Fatalf("manual batch executor = %s, want local", manual.Executor)
	}
	manualTree := []SplitNode{
		splitTestNode("e1", "", SplitKindEpic, "Manual K6 Epic"),
		splitTestNode("s1", "e1", SplitKindStory, "Manual K6 Story"),
	}
	manualTreeRec := env.putTree(t, manual, uuid.NewString(), manualTree,
		[]SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}, false)
	manualReview := splitDecodeBatch(t, manualTreeRec, http.StatusOK)
	manualConfirmRec := env.confirmBatch(t, humanP(env.memberA), manualReview, uuid.NewString(),
		manualReview.TreeHash, manualReview.SnapshotHash, manualReview.Rev)
	manualCommitted := splitDecodeBatch(t, manualConfirmRec, http.StatusOK)
	if manualCommitted.Status != SplitBatchStatusCommitted || len(manualCommitted.Result) != 2 {
		t.Fatalf("manual commit = status:%s results:%d", manualCommitted.Status, len(manualCommitted.Result))
	}
	if len(env.store.Targets()) != 12 || len(env.store.Origins()) != 12 || len(env.store.Events()) != 2 {
		t.Fatalf("after manual path targets=%d origins=%d events=%d, want 12/12/2",
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}
	assertWriters("manual path", 3, 5, 4)
	if provider.count() != 4 {
		t.Fatalf("manual path called external provider: %d", provider.count())
	}
}

// TestSplitC5S3GenerationSwitchPausesAutoAdvanceAndRequiresPerLayerReconfirm
// verifies that switching the story binding to generation 4 keeps reviewed
// epics intact, moves the story layer to generation 4, pauses auto-advance for
// the stale issue layer, rejects an omitted binding with 409, and accepts the
// explicit per-layer reconfirmation.
func TestSplitC5S3GenerationSwitchPausesAutoAdvanceAndRequiresPerLayerReconfirm(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	epicOut := splitC5EpicOutput(t)
	storyOut := splitC5StoryOutput(t)
	issueOut := splitC5IssueOutput(t)
	provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
		content := issueOut
		switch n {
		case 1:
			content = epicOut
		case 2:
			content = `{"schema":"split.v1","step":"story","items":[`
		case 3:
			content = storyOut
		case 4:
			content = issueOut
		}
		return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", content), true), nil
	}}
	worker := env.newBridgeWorker(splitFaultAdapter(env, provider, 0))
	batch := env.createLayered(t, "C5 generation switch reconfirm", 3)

	epicJob := env.claim(t)
	if err := worker.Process(env.ctx, *epicJob); err != nil {
		t.Fatalf("process epic: %v", err)
	}
	afterEpic := env.rec(t, batch.ID)
	epicSnapshot := splitC5EpicSnapshot(afterEpic.Nodes)
	if len(epicSnapshot) != 2 {
		t.Fatalf("epic nodes = %d, want 2", len(epicSnapshot))
	}
	storyJob := env.claim(t)
	if err := worker.Process(env.ctx, *storyJob); err != nil {
		t.Fatalf("process failing story: %v", err)
	}
	failed := env.rec(t, batch.ID)
	if failed.Status != SplitBatchStatusFailed {
		t.Fatalf("batch status after story fault = %s, want failed", failed.Status)
	}
	splitC5AssertNodesEqual(t, "epics after failure", splitC5EpicSnapshot(failed.Nodes), epicSnapshot)

	/* Switch the configuration generation to 4 and publish matching state. */
	cfg4 := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	cfg4.Generation = 4
	cfg4.Normalize()
	if err := cfg4.Validate(); err != nil {
		t.Fatalf("cfg4 invalid: %v", err)
	}
	*env.localCfg = cfg4
	if _, err := env.state.Publish(env.ctx, splitllm.PublishRequest{
		Operator: "ops", ChangeSummary: "rotate generation 4", Enabled: true,
		Generation: 4, Digest: cfg4.Digest(),
	}); err != nil {
		t.Fatalf("publish generation 4: %v", err)
	}

	/* Story retry switches its binding to generation 4; epics keep generation 3. */
	switchKey := uuid.NewString()
	switchBody := map[string]any{
		"step":     SplitKindStory,
		"retry_of": 1,
		"binding": map[string]any{
			"profile_id": "p2",
			"agent_id":   env.agent2,
			"generation": 4,
		},
	}
	switchRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(switchBody), writeHeaders(switchKey, fmt.Sprintf("%d", failed.Rev)))
	switched := splitDecodeBatch(t, switchRec, http.StatusAccepted)
	if switched.Generation != 4 || len(switched.Attempts) != 3 {
		t.Fatalf("switched batch generation=%d attempts=%d", switched.Generation, len(switched.Attempts))
	}
	switchedRec := env.rec(t, batch.ID)
	if switchedRec.Steps[0].Generation != 3 || *switchedRec.Steps[0].ProfileID != "p1" {
		t.Fatalf("epic step snapshot changed: %+v", switchedRec.Steps[0])
	}
	if switchedRec.Steps[1].Generation != 4 || *switchedRec.Steps[1].ProfileID != "p2" {
		t.Fatalf("story step snapshot = %+v", switchedRec.Steps[1])
	}
	if switchedRec.Steps[2].Generation != 3 {
		t.Fatalf("unrun issue step snapshot generation = %d, want stale 3", switchedRec.Steps[2].Generation)
	}
	splitC5AssertNodesEqual(t, "epics after binding switch", splitC5EpicSnapshot(switchedRec.Nodes), epicSnapshot)

	/* Story generation 4 succeeds, but the stale issue layer must not auto-start. */
	storyRetryJob := env.claim(t)
	if storyRetryJob.Step != SplitKindStory || storyRetryJob.Attempt != 2 {
		t.Fatalf("claimed story retry job = %+v", storyRetryJob)
	}
	if err := worker.Process(env.ctx, *storyRetryJob); err != nil {
		t.Fatalf("process story generation 4: %v", err)
	}
	paused := env.rec(t, batch.ID)
	if paused.Status != SplitBatchStatusReview || len(paused.Nodes) != 6 {
		t.Fatalf("after story generation 4 status=%s nodes=%d, want review/6", paused.Status, len(paused.Nodes))
	}
	if splitExtHasAttempt(paused, SplitKindIssue, 1) {
		t.Fatalf("stale issue layer auto-started: %+v", paused.Attempts)
	}
	if provider.count() != 3 {
		t.Fatalf("provider calls after paused auto-advance = %d, want 3", provider.count())
	}
	extJobs, _, extPending := splitExtJobCounts(env.store)
	if extJobs != 3 || extPending != 0 {
		t.Fatalf("outbox after paused auto-advance = external:%d pending:%d, want 3/0", extJobs, extPending)
	}
	splitC5AssertNodesEqual(t, "epics after story generation 4", splitC5EpicSnapshot(paused.Nodes), epicSnapshot)

	/* Omitting the binding for the stale issue layer is 409 and writes nothing. */
	omitRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindIssue}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", paused.Rev)))
	e := assertError(t, omitRec, http.StatusConflict, CodeRevConflict)
	if e.Field != "binding.generation" {
		t.Fatalf("stale issue generate field = %q, want binding.generation", e.Field)
	}
	if got := len(env.rec(t, batch.ID).Attempts); got != 3 {
		t.Fatalf("rejected stale issue generate added attempts: %d", got)
	}
	if extJobs, _, pending := splitExtJobCounts(env.store); extJobs != 3 || pending != 0 {
		t.Fatalf("rejected stale issue generate changed outbox: external:%d pending:%d", extJobs, pending)
	}

	/* Explicit per-layer reconfirmation for the issue layer succeeds. */
	issueKey := uuid.NewString()
	issueBody := map[string]any{
		"step": SplitKindIssue,
		"binding": map[string]any{
			"profile_id": "p3",
			"agent_id":   env.agent3,
			"generation": 4,
		},
	}
	issueGenRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(issueBody), writeHeaders(issueKey, fmt.Sprintf("%d", paused.Rev)))
	confirmed := splitDecodeBatch(t, issueGenRec, http.StatusAccepted)
	if confirmed.Generation != 4 || len(confirmed.Attempts) != 4 ||
		confirmed.Attempts[3].Step != SplitKindIssue || confirmed.Attempts[3].CallID == nil {
		t.Fatalf("issue reconfirmation = %+v", confirmed)
	}
	confirmedRec := env.rec(t, batch.ID)
	if confirmedRec.Steps[2].Generation != 4 || *confirmedRec.Steps[2].ProfileID != "p3" {
		t.Fatalf("issue step snapshot = %+v", confirmedRec.Steps[2])
	}
	issueJob := env.claim(t)
	if issueJob.Step != SplitKindIssue || issueJob.Attempt != 1 {
		t.Fatalf("claimed issue job = %+v", issueJob)
	}
	if err := worker.Process(env.ctx, *issueJob); err != nil {
		t.Fatalf("process issue generation 4: %v", err)
	}
	final := env.rec(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 10 || provider.count() != 4 {
		t.Fatalf("final batch status=%s nodes=%d provider=%d", final.Status, len(final.Nodes), provider.count())
	}
	splitC5AssertKindCounts(t, "final", final.Nodes, map[string]int{SplitKindEpic: 2, SplitKindStory: 4, SplitKindIssue: 4})
	splitC5AssertNodesEqual(t, "epics after full reconfirm", splitC5EpicSnapshot(final.Nodes), epicSnapshot)
	splitC5AssertNoWrites(t, "generation switch flow", env)

	// Same key replay for the issue reconfirmation adds no attempt or job.
	replayRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(issueBody), writeHeaders(issueKey, fmt.Sprintf("%d", paused.Rev)))
	replayed := splitDecodeBatch(t, replayRec, http.StatusAccepted)
	if replayed.Rev != confirmed.Rev || len(replayed.Attempts) != 4 ||
		replayed.Attempts[3].CallID == nil || *replayed.Attempts[3].CallID != *confirmed.Attempts[3].CallID {
		t.Fatalf("issue reconfirm replay = %+v", replayed)
	}
	if got := len(env.rec(t, batch.ID).Attempts); got != 4 {
		t.Fatalf("issue replay added attempts: %d", got)
	}
}

// TestSplitC5S3GenerateErrorMatrixZeroOutbound covers 400/403/409/503 generate
// failures against the real external config adapter/scheduler store. Every
// error leaves attempts, outbox jobs, batch revision and provider calls
// unchanged.
func TestSplitC5S3GenerateErrorMatrixZeroOutbound(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	provider := &splitProviderStub{}
	batch := env.createLayered(t, "C5 generate error matrix", 2)
	// Seed a draft-editable failed state with a pending epic attempt so version,
	// binding, active-attempt and reviewed-downstream branches are reachable.
	seeded := splitUpdateStoredBatch(t, env.splitBatchTestEnv, batch.ID, func(rec *SplitBatchRecord) {
		rec.Status = SplitBatchStatusFailed
	})
	seedUpdate := func(mutate func(*SplitBatchRecord)) SplitBatchRecord {
		return splitUpdateStoredBatch(t, env.splitBatchTestEnv, batch.ID, mutate)
	}
	assertNoOutbound := func(label string, wantRev int64) {
		t.Helper()
		rec := env.rec(t, batch.ID)
		if rec.Rev != wantRev {
			t.Fatalf("%s changed batch rev %d -> %d", label, wantRev, rec.Rev)
		}
		if len(rec.Attempts) != len(seeded.Attempts) {
			t.Fatalf("%s changed attempts: %d -> %d", label, len(seeded.Attempts), len(rec.Attempts))
		}
		extJobs, localJobs, pending := splitExtJobCounts(env.store)
		if extJobs != 1 || localJobs != 0 || pending != 1 {
			t.Fatalf("%s changed outbox: external=%d local=%d pending=%d", label, extJobs, localJobs, pending)
		}
		if provider.count() != 0 {
			t.Fatalf("%s called provider %d times", label, provider.count())
		}
	}
	rev := seeded.Rev

	/* 400 malformed requests. */
	for _, tc := range []struct {
		name string
		body map[string]any
	}{
		{"invalid step", map[string]any{"step": "unknown"}},
		{"invalid retry_of", map[string]any{"step": SplitKindEpic, "retry_of": 0}},
		{"invalid binding", map[string]any{"step": SplitKindEpic, "binding": map[string]any{"profile_id": "", "agent_id": "x", "generation": 0}}},
	} {
		rec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
			jsonBody(tc.body), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		assertNoOutbound(tc.name, rev)
	}

	/* 403 forbidden binding: profile p1 is bound to agent1, not agent2. */
	forbidden := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step": SplitKindEpic,
			"binding": map[string]any{
				"profile_id": "p1", "agent_id": env.agent2, "generation": 3,
			},
		}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	e := assertError(t, forbidden, http.StatusForbidden, CodeRoleForbidden)
	if e.Field != "binding" {
		t.Fatalf("forbidden field = %q, want binding", e.Field)
	}
	assertNoOutbound("forbidden binding", rev)

	/* 409 status conflict: generating status is not editable. */
	statusRec := seedUpdate(func(rec *SplitBatchRecord) { rec.Status = SplitBatchStatusGenerating })
	rev = statusRec.Rev
	statusConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	e = assertError(t, statusConflict, http.StatusConflict, CodeRevConflict)
	if e.Field != "status" {
		t.Fatalf("status conflict field = %q, want status", e.Field)
	}
	assertNoOutbound("status conflict", rev)
	editable := seedUpdate(func(rec *SplitBatchRecord) { rec.Status = SplitBatchStatusFailed })
	rev = editable.Rev

	/* 409 version conflict: stale If-Match. */
	versionConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev+1)))
	assertError(t, versionConflict, http.StatusConflict, CodeRevConflict)
	assertNoOutbound("version conflict", rev)

	/* 409 binding generation conflict. */
	genConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step": SplitKindEpic,
			"binding": map[string]any{
				"profile_id": "p1", "agent_id": env.agent1, "generation": 2,
			},
		}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	e = assertError(t, genConflict, http.StatusConflict, CodeRevConflict)
	if e.Field != "binding.generation" {
		t.Fatalf("binding generation conflict field = %q, want binding.generation", e.Field)
	}
	assertNoOutbound("binding generation conflict", rev)

	/* 409 active attempt cannot be replaced. */
	activeConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	assertError(t, activeConflict, http.StatusConflict, CodeRevConflict)
	assertNoOutbound("active attempt conflict", rev)

	/* 409 reviewed downstream nodes block a binding switch. */
	downstream := seedUpdate(func(rec *SplitBatchRecord) {
		rec.Attempts[0].Status = SplitAttemptStatusSucceeded
		rec.Nodes = []SplitNodeRecord{
			{SplitNode: splitTestNode("e1", "", SplitKindEpic, "Reviewed epic")},
			{SplitNode: splitTestNode("s1", "e1", SplitKindStory, "Reviewed story")},
		}
		rec.Attempts = append(rec.Attempts, SplitAttemptRecord{
			ID: uuid.NewString(), Step: SplitKindStory, Attempt: 1, AgentID: env.agent2,
			Executor: SplitExecutorExternal, ProfileID: "p2", Generation: 3, Model: "model-two",
			TemplateDigest: splitllm.TemplateBodyDigest(splitExtTemplateTwo), PolicyRev: 4,
			CallID: uuid.NewString(), InputHash: "matrix-story-1", Status: SplitAttemptStatusFailed,
			Deadline: env.now.Add(SplitLayerTimeout), ErrorCode: SplitAttemptErrorFailed,
		})
		rec.Status = SplitBatchStatusFailed
	})
	rev = downstream.Rev
	beforeJobs := func() (int, int, int) { return splitExtJobCounts(env.store) }
	jobsBefore, localBefore, pendingBefore := beforeJobs()
	downstreamConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step": SplitKindStory, "retry_of": 1,
			"binding": map[string]any{
				"profile_id": "p1", "agent_id": env.agent1, "generation": 3,
			},
		}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	e = assertError(t, downstreamConflict, http.StatusConflict, CodeRevConflict)
	if e.Field != "binding" {
		t.Fatalf("reviewed downstream conflict field = %q, want binding", e.Field)
	}
	if got := env.rec(t, batch.ID).Rev; got != rev {
		t.Fatalf("downstream conflict changed rev %d -> %d", rev, got)
	}
	if gotExt, gotLocal, gotPending := beforeJobs(); gotExt != jobsBefore || gotLocal != localBefore || gotPending != pendingBefore {
		t.Fatalf("downstream conflict changed outbox")
	}
	if provider.count() != 0 {
		t.Fatalf("downstream conflict called provider: %d", provider.count())
	}

	/* 409 succeeded layer cannot switch binding even after its nodes are discarded. */
	succeeded := seedUpdate(func(rec *SplitBatchRecord) {
		rec.Nodes = []SplitNodeRecord{}
		rec.Attempts = rec.Attempts[:1]
		rec.Status = SplitBatchStatusReview
	})
	rev = succeeded.Rev
	succeededConflict := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step": SplitKindEpic,
			"binding": map[string]any{
				"profile_id": "p2", "agent_id": env.agent2, "generation": 3,
			},
		}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	assertError(t, succeededConflict, http.StatusConflict, CodeRevConflict)
	if got := env.rec(t, batch.ID).Rev; got != rev {
		t.Fatalf("succeeded layer conflict changed rev %d -> %d", rev, got)
	}
	if gotExt, _, _ := beforeJobs(); gotExt != jobsBefore {
		t.Fatalf("succeeded layer conflict changed outbox: %d -> %d", jobsBefore, gotExt)
	}

	/* 503 disabled external configuration fails closed before any outbound. */
	env.localCfg.Enabled = false
	disabled := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rev)))
	assertError(t, disabled, http.StatusServiceUnavailable, SplitCodeLLMUnavailable)
	if got := env.rec(t, batch.ID).Rev; got != rev {
		t.Fatalf("disabled config changed rev %d -> %d", rev, got)
	}
	if gotExt, _, _ := beforeJobs(); gotExt != jobsBefore {
		t.Fatalf("disabled config changed outbox: %d -> %d", jobsBefore, gotExt)
	}
	if provider.count() != 0 {
		t.Fatalf("disabled config called provider: %d", provider.count())
	}
}

// TestSplitC5S3CallDetailExposesStatusReasonsAndNoContent covers the in-batch
// call detail endpoint: attempt status, rejection reason, discard reason,
// event history, whitelisted metadata, no content/credentials, single lookup
// by call_id or attempt_id, unknown identifiers, and cross-tenant/unauthenticated
// denial.
func TestSplitC5S3CallDetailExposesStatusReasonsAndNoContent(t *testing.T) {
	sourceSentinel := "C5-CALL-SOURCE-SENTINEL-5f1d"
	providerSentinel := "C5-CALL-PROVIDER-BODY-8c3e"
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "C5 call detail "+sourceSentinel, 2)
	epicOut := splitFaultEpicOutput(t)
	storyOut := splitFaultStoryOutput(t)
	provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
		content := storyOut
		if n == 1 {
			content = epicOut
		} else if n == 2 {
			content = `{"schema":"split.v1","step":"story","items":[`
		}
		body := splitProviderCompletionBody("model-two", map[string]any{"role": "assistant", "content": content}, map[string]any{
			"x_call_sentinel": providerSentinel,
		})
		return splitProviderJSON(req, http.StatusOK, nil, body, true), nil
	}}
	worker := env.newBridgeWorker(splitFaultAdapter(env, provider, 0))

	epicJob := env.claim(t)
	if err := worker.Process(env.ctx, *epicJob); err != nil {
		t.Fatalf("process epic: %v", err)
	}
	storyJob := env.claim(t)
	if err := worker.Process(env.ctx, *storyJob); err != nil {
		t.Fatalf("process failing story: %v", err)
	}
	storyAttempt := splitExtAttemptRec(t, env.rec(t, batch.ID), SplitKindStory, 1)
	if storyAttempt.Status != SplitAttemptStatusFailed || storyAttempt.ErrorCode != SplitAttemptErrorInvalidOutput {
		t.Fatalf("story attempt = %+v", storyAttempt)
	}
	// A duplicate late write-back for the failed attempt is rejected and audited
	// as a dropped duplicate; it must not mutate the batch.
	lateRec := env.rec(t, batch.ID)
	if err := env.bridge.WriteBack(env.ctx, *storyJob, splitllm.Result{
		ProviderStatus: 200, Output: []byte(storyOut), UsageKnown: true, CostMicros: 1,
		StatusClass: "2xx", InputDigest: "hmac-sha256:" + strings.Repeat("a", 64),
		ResultDigest: "hmac-sha256:" + strings.Repeat("b", 64),
	}); err != nil {
		t.Fatalf("duplicate write-back: %v", err)
	}
	if got := env.rec(t, batch.ID); got.Rev != lateRec.Rev || got.Status != lateRec.Status || len(got.Nodes) != 2 {
		t.Fatalf("duplicate write-back mutated batch: rev %d->%d status=%s nodes=%d", lateRec.Rev, got.Rev, got.Status, len(got.Nodes))
	}

	listRec := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls", humanP(env.memberA), "", nil)
	listBody := decodeSuccess(t, listRec, http.StatusOK)
	listRaw, _ := json.Marshal(listBody["data"])
	var list SplitCallList
	if err := json.Unmarshal(listRaw, &list); err != nil {
		t.Fatalf("decode call list: %v body=%s", err, listRaw)
	}
	if list.BatchID != batch.ID || len(list.Calls) != 2 {
		t.Fatalf("call list batch=%q calls=%d, want %s/2", list.BatchID, len(list.Calls), batch.ID)
	}
	byStep := map[string]SplitCallDetail{}
	for _, call := range list.Calls {
		byStep[call.Step] = call
	}
	epicCall := byStep[SplitKindEpic]
	if epicCall.Status != SplitAttemptStatusSucceeded || epicCall.CallID != epicJob.CallID ||
		epicCall.Executor != SplitExecutorExternal || epicCall.LastEvent != SplitAuditLayerSaved ||
		epicCall.Disposition != SplitLayerDispositionSaved || epicCall.RejectionReason != "" ||
		epicCall.DiscardReason != "" || epicCall.NodeCount != 2 || epicCall.NextStep != SplitKindStory {
		t.Fatalf("epic call detail = %+v", epicCall)
	}
	if epicCall.AgentID != env.agent1 || epicCall.ProfileID != "p1" || epicCall.Model != "model-one" ||
		epicCall.Generation != 3 || epicCall.PolicyRev != 4 || epicCall.Deadline == nil ||
		epicCall.TemplateDigest != splitllm.TemplateBodyDigest(splitExtTemplateOne) {
		t.Fatalf("epic call binding metadata = %+v", epicCall)
	}
	if !epicCall.UsageKnown || epicCall.InputTokens != 100 || epicCall.OutputTokens != 50 ||
		epicCall.CostMicros != 1 || epicCall.StatusClass != "2xx" || epicCall.ProviderStatus != 200 ||
		!strings.HasPrefix(epicCall.InputDigest, "hmac-sha256:") ||
		!strings.HasPrefix(epicCall.ResultDigest, "hmac-sha256:") || len(epicCall.Events) != 1 {
		t.Fatalf("epic call metrics/digests/events = %+v", epicCall)
	}
	if epicCall.Events[0].Event != SplitAuditLayerSaved || epicCall.Events[0].Result != "success" ||
		epicCall.Events[0].Disposition != SplitLayerDispositionSaved || epicCall.Events[0].NodeCount != 2 {
		t.Fatalf("epic first event = %+v", epicCall.Events[0])
	}

	storyCall := byStep[SplitKindStory]
	if storyCall.Status != SplitAttemptStatusFailed || storyCall.CallID != storyJob.CallID ||
		storyCall.ErrorCode != SplitAttemptErrorInvalidOutput ||
		storyCall.LastEvent != SplitAuditLayerDropped || storyCall.Disposition != SplitLayerDispositionDroppedDuplicate ||
		storyCall.DiscardReason != SplitLayerDispositionDroppedDuplicate ||
		storyCall.RejectionReason != "ATTEMPT_ALREADY_TERMINAL" ||
		storyCall.ReasonCode != "ATTEMPT_ALREADY_TERMINAL" {
		t.Fatalf("story call detail = %+v", storyCall)
	}
	if len(storyCall.Events) != 2 {
		t.Fatalf("story call events = %+v, want 2", storyCall.Events)
	}
	if storyCall.Events[0].Event != SplitAuditLayerFailed || storyCall.Events[0].Result != "failed" ||
		storyCall.Events[0].ReasonCode != SplitAttemptErrorInvalidOutput {
		t.Fatalf("story failure event = %+v", storyCall.Events[0])
	}
	if storyCall.Events[1].Event != SplitAuditLayerDropped || storyCall.Events[1].Result != "denied" ||
		storyCall.Events[1].DiscardReason != SplitLayerDispositionDroppedDuplicate ||
		storyCall.Events[1].ReasonCode != "ATTEMPT_ALREADY_TERMINAL" {
		t.Fatalf("story drop event = %+v", storyCall.Events[1])
	}
	if storyCall.AgentID != env.agent2 || storyCall.ProfileID != "p2" || storyCall.Model != "model-two" ||
		storyCall.Generation != 3 || storyCall.PolicyRev != 4 || storyCall.Deadline == nil {
		t.Fatalf("story call binding metadata = %+v", storyCall)
	}

	/* Single lookup by call_id and attempt_id returns the same detail. */
	for _, ref := range []string{epicJob.CallID, epicJob.AttemptID} {
		oneRec := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls/"+ref, humanP(env.memberA), "", nil)
		oneBody := decodeSuccess(t, oneRec, http.StatusOK)
		oneRaw, _ := json.Marshal(oneBody["data"])
		var one SplitCallDetail
		if err := json.Unmarshal(oneRaw, &one); err != nil {
			t.Fatalf("decode single call %s: %v", ref, err)
		}
		if one.AttemptID != epicJob.AttemptID || one.CallID != epicJob.CallID || one.Status != SplitAttemptStatusSucceeded {
			t.Fatalf("single call %s = %+v", ref, one)
		}
	}
	singleStoryRec := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls/"+storyJob.CallID, humanP(env.memberA), "", nil)
	singleStoryBody := decodeSuccess(t, singleStoryRec, http.StatusOK)
	singleStoryRaw, _ := json.Marshal(singleStoryBody["data"])
	var singleStory SplitCallDetail
	if err := json.Unmarshal(singleStoryRaw, &singleStory); err != nil {
		t.Fatalf("decode story call: %v", err)
	}
	if singleStory.Status != SplitAttemptStatusFailed || singleStory.DiscardReason != SplitLayerDispositionDroppedDuplicate {
		t.Fatalf("single story call = %+v", singleStory)
	}

	/* Unknown call reference is 404; cross-tenant and unauthenticated denied. */
	unknownRec := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls/"+uuid.NewString(), humanP(env.memberA), "", nil)
	assertError(t, unknownRec, http.StatusNotFound, CodeNotFound)
	unknownList := env.do(http.MethodGet, splitBatchPath(uuid.NewString())+"/calls", humanP(env.memberA), "", nil)
	assertError(t, unknownList, http.StatusNotFound, CodeNotFound)
	cross := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls", humanP(env.outsiderB), "", nil)
	assertError(t, cross, http.StatusNotFound, CodeNotFound)
	crossOne := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls/"+epicJob.CallID, humanP(env.outsiderB), "", nil)
	assertError(t, crossOne, http.StatusNotFound, CodeNotFound)
	unauth := env.do(http.MethodGet, splitBatchPath(batch.ID)+"/calls", nil, "", nil)
	assertError(t, unauth, http.StatusUnauthorized, CodeUnauthenticated)

	/* Sentinels and forbidden content keys never appear in call detail responses. */
	sentinels := []string{
		sourceSentinel, providerSentinel, "provider-secret", "SPLIT_EXTERNAL_TEST_KEY",
		splitExtTemplateOne, splitExtTemplateTwo, splitExtTemplateThree, "C5-CALL", "Fault Fixture Epic",
	}
	for label, raw := range map[string][]byte{
		"call list":    listRaw,
		"story detail": singleStoryRaw,
	} {
		splitAssertNoSentinel(t, label, string(raw), sentinels)
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %s json: %v", label, err)
		}
		splitC5AssertNoForbiddenKeys(t, label, decoded)
	}
}

func splitC5AssertNoForbiddenKeys(t *testing.T, label string, value any) {
	t.Helper()
	forbidden := map[string]bool{
		"body": true, "content": true, "title": true, "description": true, "prompt": true,
		"template": true, "template_body": true, "secret": true, "secret_ref": true,
		"credentials": true, "authorization": true, "headers": true, "raw_error": true,
		"message": true, "payload": true, "request_body": true, "response_body": true,
		"api_key": true,
	}
	var walk func(any)
	walk = func(v any) {
		switch typed := v.(type) {
		case map[string]any:
			for key, child := range typed {
				if forbidden[key] {
					t.Fatalf("%s contains forbidden key %q", label, key)
				}
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
}
