package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// splitFakeSchedulerTasks records restricted task dispatches and returns
// deterministic task/run ids without touching the task service.
type splitFakeSchedulerTasks struct {
	mu    sync.Mutex
	calls []SplitCandidateTaskRequest
}

func (f *splitFakeSchedulerTasks) DispatchSplitCandidateTask(_ context.Context, req SplitCandidateTaskRequest) (SplitGenerationStart, *Error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	n := len(f.calls)
	f.mu.Unlock()
	id := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("scheduler-task:%s:%s:%d", req.BatchID, req.Step, n))).String()
	return SplitGenerationStart{TaskID: id, RunID: id}, nil
}

func (f *splitFakeSchedulerTasks) Calls() []SplitCandidateTaskRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]SplitCandidateTaskRequest{}, f.calls...)
}

type splitSchedulerEnv struct {
	*splitBatchTestEnv
	sched   *SplitScheduler
	tasks   *splitFakeSchedulerTasks
	clock   *time.Time
	batches SplitBatchStore
}

// newSplitSchedulerEnv wires the layered scheduler behind the split service so
// tests exercise the batch transaction, durable outbox, strict validation,
// audit and confirm writer boundary together.
func newSplitSchedulerEnv(t *testing.T, configure ...func(*SplitDeps)) *splitSchedulerEnv {
	t.Helper()
	start := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	clock := start
	tasks := &splitFakeSchedulerTasks{}
	var sched *SplitScheduler
	var mem *MemorySplitStore
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		var ok bool
		mem, ok = deps.Batches.(*MemorySplitStore)
		if !ok {
			t.Fatalf("scheduler env requires the memory batch store, got %T", deps.Batches)
		}
		deps.Now = func() time.Time { return clock }
		sched = NewSplitScheduler(SplitSchedulerDeps{
			Batches: mem,
			Queue:   mem,
			Tasks:   tasks,
			Now:     func() time.Time { return clock },
		})
		deps.Generator = sched
		for _, fn := range configure {
			fn(deps)
		}
	})
	env.svc.Now = func() time.Time { return clock }
	se := &splitSchedulerEnv{splitBatchTestEnv: env, sched: sched, tasks: tasks, clock: &clock, batches: mem}
	sched.Audit = env.audit
	env.now = start
	se.addAgentForLayer(t, env.agentA, "Epic builder")
	se.addAgentForLayer(t, testUUID(t, 99002), "Story builder")
	se.addAgentForLayer(t, testUUID(t, 99003), "Issue builder")
	return se
}

func (e *splitSchedulerEnv) addAgentForLayer(t *testing.T, agentID, name string) {
	t.Helper()
	e.testBatchEnv().addAgent(SplitAgentCandidate{
		ID: agentID, Name: name, TenantID: e.tenantA, WorkspaceID: e.wsA1,
		ScopeType: "workspace", ScopeID: e.wsA1, LifecycleStatus: "active",
		Visibility: "workspace", RestrictedCapable: true,
	})
}

func (e *splitSchedulerEnv) testBatchEnv() *splitBatchTestEnv { return e.splitBatchTestEnv }

func (e *splitSchedulerEnv) advance(d time.Duration) {
	*e.clock = e.clock.Add(d)
	e.now = *e.clock
}

func (e *splitSchedulerEnv) createBatch(t *testing.T, steps []SplitStep, wantStatus int) (SplitBatch, RequirementRecord) {
	t.Helper()
	return e.createBatchTitled(t, "Layered split source", steps, wantStatus)
}

func (e *splitSchedulerEnv) createBatchTitled(t *testing.T, title string, steps []SplitStep, wantStatus int) (SplitBatch, RequirementRecord) {
	t.Helper()
	req, _ := e.eligibleRequirement(title, nil)
	options := e.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(e.memberA))
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	rec := e.do(http.MethodPost, APIPrefix+"/split/batches", humanP(e.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	return splitDecodeBatch(t, rec, wantStatus), req
}

func (e *splitSchedulerEnv) getBatch(t *testing.T, batchID string) SplitBatchRecord {
	t.Helper()
	rec, err := e.batches.GetBatch(context.Background(), e.tenantA, batchID)
	if err != nil {
		t.Fatalf("get batch: %+v", err)
	}
	return rec
}

func (e *splitSchedulerEnv) dispatchOne(t *testing.T) SplitCandidateTaskRequest {
	t.Helper()
	before := len(e.tasks.Calls())
	n, derr := e.sched.DispatchPending(context.Background(), 10)
	if derr != nil {
		t.Fatalf("dispatch pending: %+v", derr)
	}
	if n != 1 {
		t.Fatalf("dispatched %d jobs, want 1", n)
	}
	calls := e.tasks.Calls()
	if len(calls) != before+1 {
		t.Fatalf("task dispatches = %d, want %d", len(calls), before+1)
	}
	return calls[len(calls)-1]
}

func (e *splitSchedulerEnv) applyOutput(t *testing.T, batchID, step string, attemptNo int, status, output, errorCode string, transient bool) (*SplitLayerApplyResult, *Error) {
	t.Helper()
	batch := e.getBatch(t, batchID)
	idx := splitFindAttemptIndex(batch.Attempts, step, attemptNo)
	if idx < 0 {
		t.Fatalf("attempt %s#%d not found in %+v", step, attemptNo, batch.Attempts)
	}
	attempt := batch.Attempts[idx]
	return e.sched.ApplyLayerResult(context.Background(), SplitLayerResultInput{
		TenantID:  e.tenantA,
		BatchID:   batchID,
		Step:      step,
		Attempt:   attemptNo,
		AttemptID: attempt.ID,
		TaskID:    attempt.TaskID,
		RunID:     attempt.RunID,
		Status:    status,
		Output:    []byte(output),
		ErrorCode: errorCode,
		Transient: transient,
		At:        *e.clock,
	})
}

func (e *splitSchedulerEnv) writerCalls() int {
	total := 0
	for _, w := range e.writers {
		total += len(w.Calls())
	}
	return total
}

func splitFindLayerAudit(records []AuditRecord, batchID, event, disposition string) int {
	found := 0
	for _, rec := range records {
		if rec.TargetID != batchID {
			continue
		}
		if op, _ := rec.Metadata["operation"].(string); op != "split_layer" {
			continue
		}
		if event != "" {
			if got, _ := rec.Metadata["event"].(string); got != event {
				continue
			}
		}
		if disposition != "" {
			if got, _ := rec.Metadata["disposition"].(string); got != disposition {
				continue
			}
		}
		found++
	}
	return found
}

func splitCandidateJSON(t *testing.T, step string, items []map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{
		"schema": SplitSchemaV1,
		"step":   step,
		"items":  items,
	})
	if err != nil {
		t.Fatalf("marshal candidate: %v", err)
	}
	return string(raw)
}

func splitCandidateItem(parent, title string) map[string]any {
	return map[string]any{
		"parent": parent,
		"fields": map[string]any{
			"title":       title,
			"description": title + " description",
			"criteria":    []string{"Criterion for " + title},
		},
		"reason": "test reason",
	}
}

// TestSplitSchedulerLayeredPipelineProducesReviewTreeAndConfirms covers AC4:
// three optional different Agents produce two epics, two stories under each
// epic and exactly one primary issue under each story, with zero business
// objects created before confirmation.
func TestSplitSchedulerLayeredPipelineProducesReviewTreeAndConfirms(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	storyAgent := testUUID(t, 99002)
	issueAgent := testUUID(t, 99003)
	steps := []SplitStep{
		splitAgentStep(SplitKindEpic, env.agentA),
		splitAgentStep(SplitKindStory, storyAgent),
		splitAgentStep(SplitKindIssue, issueAgent),
	}
	created, req := env.createBatch(t, steps, http.StatusAccepted)
	if created.Status != SplitBatchStatusGenerating || len(created.Attempts) != 1 {
		t.Fatalf("created batch = %+v", created)
	}
	if created.Attempts[0].Step != SplitKindEpic || created.Attempts[0].Status != SplitAttemptStatusPending {
		t.Fatalf("initial attempt should wait for the outbox consumer: %+v", created.Attempts[0])
	}
	if len(env.tasks.Calls()) != 0 || env.writerCalls() != 0 {
		t.Fatalf("work started before outbox dispatch: dispatches=%d writes=%d", len(env.tasks.Calls()), env.writerCalls())
	}

	// Layer 1: epics.
	epicReq := env.dispatchOne(t)
	if epicReq.Step != SplitKindEpic || epicReq.AgentID != env.agentA || epicReq.BatchID != created.ID {
		t.Fatalf("epic dispatch = %+v", epicReq)
	}
	var epicInput SplitLayerInput
	if err := json.Unmarshal(epicReq.Input, &epicInput); err != nil {
		t.Fatalf("decode epic input: %v", err)
	}
	if epicInput.Schema != SplitSchemaV1 || len(epicInput.Parents) != 1 || epicInput.Parents[0].Key != SplitOrphanSource ||
		epicInput.Parents[0].Title != req.Title || epicInput.RemainingQuota != SplitMaxNodes {
		t.Fatalf("epic input = %+v", epicInput)
	}
	epicOutput := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Epic Alpha"),
		splitCandidateItem(SplitOrphanSource, "Epic Beta"),
	})
	epicResult, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOutput, "", false)
	if aerr != nil || epicResult.Disposition != SplitLayerDispositionSaved || epicResult.LayerNodes != 2 || epicResult.NextStep != SplitKindStory {
		t.Fatalf("epic result = %+v err=%+v", epicResult, aerr)
	}
	if env.writerCalls() != 0 {
		t.Fatalf("epic layer wrote business objects before confirm")
	}
	if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerSaved, SplitLayerDispositionSaved) == 0 {
		t.Fatalf("missing layer_saved audit")
	}

	// A duplicate result for the saved attempt is audited only.
	dupResult, dupErr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOutput, "", false)
	if dupErr != nil || dupResult.Disposition != SplitLayerDispositionDroppedDuplicate {
		t.Fatalf("duplicate result = %+v err=%+v", dupResult, dupErr)
	}
	if got := env.getBatch(t, created.ID); len(got.Nodes) != 2 {
		t.Fatalf("duplicate result changed nodes: %+v", got.Nodes)
	}

	// Layer 2: stories, two per epic.
	storyReq := env.dispatchOne(t)
	if storyReq.Step != SplitKindStory || storyReq.AgentID != storyAgent {
		t.Fatalf("story dispatch = %+v", storyReq)
	}
	var storyInput SplitLayerInput
	if err := json.Unmarshal(storyReq.Input, &storyInput); err != nil {
		t.Fatalf("decode story input: %v", err)
	}
	if len(storyInput.Parents) != 2 || storyInput.Parents[0].Key != "e1" || storyInput.Parents[1].Key != "e2" ||
		storyInput.Parents[0].Title != "Epic Alpha" || storyInput.Parents[1].Title != "Epic Beta" {
		t.Fatalf("story input parents = %+v", storyInput.Parents)
	}
	storyOutput := splitCandidateJSON(t, SplitKindStory, []map[string]any{
		splitCandidateItem("e1", "Story Alpha One"),
		splitCandidateItem("e1", "Story Alpha Two"),
		splitCandidateItem("e2", "Story Beta One"),
		splitCandidateItem("e2", "Story Beta Two"),
	})
	storyResult, aerr := env.applyOutput(t, created.ID, SplitKindStory, 1, "succeeded", storyOutput, "", false)
	if aerr != nil || storyResult.Disposition != SplitLayerDispositionSaved || storyResult.LayerNodes != 4 || storyResult.NextStep != SplitKindIssue {
		t.Fatalf("story result = %+v err=%+v", storyResult, aerr)
	}
	if env.writerCalls() != 0 {
		t.Fatalf("story layer wrote business objects before confirm")
	}

	// Layer 3: exactly one primary issue per story.
	issueReq := env.dispatchOne(t)
	if issueReq.Step != SplitKindIssue || issueReq.AgentID != issueAgent {
		t.Fatalf("issue dispatch = %+v", issueReq)
	}
	var issueInput SplitLayerInput
	if err := json.Unmarshal(issueReq.Input, &issueInput); err != nil {
		t.Fatalf("decode issue input: %v", err)
	}
	if len(issueInput.Parents) != 4 {
		t.Fatalf("issue input parents = %+v (want 4 stories)", issueInput.Parents)
	}
	issueOutput := splitCandidateJSON(t, SplitKindIssue, []map[string]any{
		splitCandidateItem("s1", "Issue Alpha One"),
		splitCandidateItem("s2", "Issue Alpha Two"),
		splitCandidateItem("s3", "Issue Beta One"),
		splitCandidateItem("s4", "Issue Beta Two"),
	})
	issueResult, aerr := env.applyOutput(t, created.ID, SplitKindIssue, 1, "succeeded", issueOutput, "", false)
	if aerr != nil || issueResult.Disposition != SplitLayerDispositionSaved || issueResult.LayerNodes != 4 || issueResult.NextStep != "" {
		t.Fatalf("issue result = %+v err=%+v", issueResult, aerr)
	}

	final := env.getBatch(t, created.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 10 || final.TreeHash == "" {
		t.Fatalf("final batch = status:%s nodes:%d hash:%q", final.Status, len(final.Nodes), final.TreeHash)
	}
	byKind := map[string]int{}
	for _, node := range final.Nodes {
		byKind[node.Kind]++
		if node.Origin != SplitNodeOriginAgent || node.AttemptID == "" {
			t.Fatalf("node origin/attempt = %+v", node)
		}
	}
	if byKind[SplitKindEpic] != 2 || byKind[SplitKindStory] != 4 || byKind[SplitKindIssue] != 4 {
		t.Fatalf("node kind counts = %+v", byKind)
	}
	for _, node := range final.Nodes {
		if node.Kind == SplitKindIssue {
			primary := 0
			for _, other := range final.Nodes {
				if other.Kind == SplitKindIssue && other.ParentLocalID != nil && node.ParentLocalID != nil && *other.ParentLocalID == *node.ParentLocalID {
					primary++
				}
			}
			if primary != 1 {
				t.Fatalf("story %v has %d primary issues", node.ParentLocalID, primary)
			}
		}
	}
	if env.writerCalls() != 0 {
		t.Fatalf("business objects written before confirm: %d", env.writerCalls())
	}

	confirmRec := env.confirmBatch(t, humanP(env.memberA), SplitBatch{
		ID: final.ID, Rev: final.Rev, TreeHash: final.TreeHash, SnapshotHash: final.SnapshotHash,
	}, uuid.NewString(), final.TreeHash, final.SnapshotHash, final.Rev)
	committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || committed.Result == nil {
		t.Fatalf("committed = %+v", committed)
	}
	if len(env.writers[SplitKindEpic].Calls()) != 2 || len(env.writers[SplitKindStory].Calls()) != 4 || len(env.writers[SplitKindIssue].Calls()) != 4 {
		t.Fatalf("writer calls epic=%d story=%d issue=%d",
			len(env.writers[SplitKindEpic].Calls()), len(env.writers[SplitKindStory].Calls()), len(env.writers[SplitKindIssue].Calls()))
	}
}

func TestSplitSchedulerStrictValidationRejectsInvalidFirstLayerOutputs(t *testing.T) {
	cases := []struct {
		name   string
		output func(t *testing.T) string
	}{
		{
			name:   "invalid json",
			output: func(t *testing.T) string { return `{"schema":"split.v1","step":"epic","items":[` },
		},
		{
			name: "unknown key",
			output: func(t *testing.T) string {
				return splitCandidateJSON(t, SplitKindEpic, []map[string]any{{
					"parent": SplitOrphanSource,
					"fields": map[string]any{"title": "Epic", "unexpected": "value"},
				}})
			},
		},
		{
			name: "empty result",
			output: func(t *testing.T) string {
				return splitCandidateJSON(t, SplitKindEpic, []map[string]any{})
			},
		},
		{
			name: "duplicate title under parent",
			output: func(t *testing.T) string {
				return splitCandidateJSON(t, SplitKindEpic, []map[string]any{
					splitCandidateItem(SplitOrphanSource, "Same Epic"),
					splitCandidateItem(SplitOrphanSource, "  Same Epic "),
				})
			},
		},
		{
			name: "quota exceeded",
			output: func(t *testing.T) string {
				items := make([]map[string]any, 0, SplitMaxNodes+1)
				for i := 0; i <= SplitMaxNodes; i++ {
					items = append(items, splitCandidateItem(SplitOrphanSource, fmt.Sprintf("Epic %d", i)))
				}
				return splitCandidateJSON(t, SplitKindEpic, items)
			},
		},
		{
			name: "wrong step",
			output: func(t *testing.T) string {
				return splitCandidateJSON(t, SplitKindStory, []map[string]any{splitCandidateItem(SplitOrphanSource, "Story")})
			},
		},
		{
			name: "out of range parent",
			output: func(t *testing.T) string {
				return splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem("e99", "Epic")})
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSplitSchedulerEnv(t)
			created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
			env.dispatchOne(t)
			res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", tc.output(t), "", false)
			if aerr != nil {
				t.Fatalf("apply result error: %+v", aerr)
			}
			if res.Disposition != SplitLayerDispositionFailed || res.Code != SplitAttemptErrorInvalidOutput {
				t.Fatalf("result = %+v, want failed AGENT_INVALID_OUTPUT", res)
			}
			batch := env.getBatch(t, created.ID)
			if batch.Status != SplitBatchStatusFailed || len(batch.Nodes) != 0 || len(batch.Attempts) != 1 ||
				batch.Attempts[0].Status != SplitAttemptStatusFailed || batch.Attempts[0].ErrorCode != SplitAttemptErrorInvalidOutput {
				t.Fatalf("batch after invalid output = status:%s nodes:%d attempts:%+v", batch.Status, len(batch.Nodes), batch.Attempts)
			}
			if env.writerCalls() != 0 {
				t.Fatalf("invalid output wrote business objects")
			}
			if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerFailed, SplitLayerDispositionFailed) == 0 {
				t.Fatalf("missing layer_failed audit for invalid output")
			}
		})
	}
}

// TestSplitSchedulerFailedInvalidOutputIsTerminal verifies that a worker-side
// invalid-output failure is recorded as AGENT_INVALID_OUTPUT and never retried,
// even if the scheduler input accidentally flags it transient.
func TestSplitSchedulerFailedInvalidOutputIsTerminal(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	env.dispatchOne(t)
	batch := env.getBatch(t, created.ID)
	if len(batch.Attempts) != 1 {
		t.Fatalf("initial attempts = %+v", batch.Attempts)
	}
	attempt := batch.Attempts[0]
	res, aerr := env.sched.ApplyLayerResult(context.Background(), SplitLayerResultInput{
		TenantID:      env.tenantA,
		BatchID:       created.ID,
		Step:          SplitKindEpic,
		Attempt:       attempt.Attempt,
		AttemptID:     attempt.ID,
		TaskID:        attempt.TaskID,
		RunID:         attempt.RunID,
		Status:        "failed",
		ErrorCode:     string(taskfailure.ReasonAgentEmptyOrUnparseableOutput),
		Transient:     true,
		InvalidOutput: true,
		At:            *env.clock,
	})
	if aerr != nil {
		t.Fatalf("apply invalid output failure: %+v", aerr)
	}
	if res.Disposition != SplitLayerDispositionFailed || res.Code != SplitAttemptErrorInvalidOutput {
		t.Fatalf("result = %+v, want failed AGENT_INVALID_OUTPUT", res)
	}
	got := env.getBatch(t, created.ID)
	if got.Status != SplitBatchStatusFailed || len(got.Attempts) != 1 ||
		got.Attempts[0].Status != SplitAttemptStatusFailed ||
		got.Attempts[0].ErrorCode != SplitAttemptErrorInvalidOutput {
		t.Fatalf("batch after invalid output failure = status:%s attempts:%+v", got.Status, got.Attempts)
	}
	if len(env.tasks.Calls()) != 1 {
		t.Fatalf("invalid output failure retried or dispatched extra tasks: %d", len(env.tasks.Calls()))
	}
	if env.writerCalls() != 0 {
		t.Fatalf("invalid output failure wrote business objects")
	}
	if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerFailed, SplitLayerDispositionFailed) == 0 {
		t.Fatalf("missing layer_failed audit for invalid output failure")
	}
}

// TestSplitSchedulerStrictValidationPerParentRules verifies story and issue
// layer rules: at least one item per allowed parent and exactly one primary
// issue per story.
func TestSplitSchedulerStrictValidationPerParentRules(t *testing.T) {
	prepareStoryLayer := func(t *testing.T) (*splitSchedulerEnv, SplitBatch) {
		t.Helper()
		env := newSplitSchedulerEnv(t)
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitAgentStep(SplitKindStory, testUUID(t, 99002))}
		req, _ := env.eligibleRequirement("Manual source", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		if created.Status != SplitBatchStatusReview {
			t.Fatalf("manual first layer batch = %+v", created)
		}
		nodes := []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Epic one"),
			splitTestNode("e2", "", SplitKindEpic, "Epic two"),
		}
		review := splitDecodeBatch(t, env.putTree(t, created, uuid.NewString(), nodes, steps, false), http.StatusOK)
		genRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindStory}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev)))
		generating := splitDecodeBatch(t, genRec, http.StatusAccepted)
		env.dispatchOne(t)
		return env, generating
	}
	t.Run("story missing a parent", func(t *testing.T) {
		env, batch := prepareStoryLayer(t)
		output := splitCandidateJSON(t, SplitKindStory, []map[string]any{
			splitCandidateItem("e1", "Story one"),
		})
		res, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 1, "succeeded", output, "", false)
		if aerr != nil || res.Code != SplitAttemptErrorInvalidOutput || res.Disposition != SplitLayerDispositionFailed {
			t.Fatalf("result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, batch.ID)
		if got.Status != SplitBatchStatusFailed || len(got.Nodes) != 2 {
			t.Fatalf("batch after missing parent = status:%s nodes:%d", got.Status, len(got.Nodes))
		}
		if env.writerCalls() != 0 {
			t.Fatalf("invalid story output wrote business objects")
		}
	})
	t.Run("story duplicate title under one parent", func(t *testing.T) {
		env, batch := prepareStoryLayer(t)
		output := splitCandidateJSON(t, SplitKindStory, []map[string]any{
			splitCandidateItem("e1", "Story same"),
			splitCandidateItem("e1", "story same"),
			splitCandidateItem("e2", "Story other"),
		})
		res, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 1, "succeeded", output, "", false)
		if aerr != nil || res.Code != SplitAttemptErrorInvalidOutput {
			t.Fatalf("result = %+v err=%+v", res, aerr)
		}
	})

	// Issue layer with two manual stories under one epic, verifying exactly one
	// issue per allowed story parent.
	prepareIssueLayer := func(t *testing.T) (*splitSchedulerEnv, SplitBatch) {
		t.Helper()
		env := newSplitSchedulerEnv(t)
		steps := []SplitStep{
			splitManualStep(SplitKindEpic),
			splitManualStep(SplitKindStory),
			splitAgentStep(SplitKindIssue, testUUID(t, 99003)),
		}
		req, _ := env.eligibleRequirement("Manual issue source", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": true,
		}
		created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		nodes := []SplitNode{
			splitTestNode("e1", "", SplitKindEpic, "Epic one"),
			splitTestNode("s1", "e1", SplitKindStory, "Story one"),
			splitTestNode("s2", "e1", SplitKindStory, "Story two"),
		}
		review := splitDecodeBatch(t, env.putTree(t, created, uuid.NewString(), nodes, steps, true), http.StatusOK)
		genRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindIssue}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev)))
		generating := splitDecodeBatch(t, genRec, http.StatusAccepted)
		env.dispatchOne(t)
		return env, generating
	}
	t.Run("issue step allows exactly one item per parent", func(t *testing.T) {
		env, batch := prepareIssueLayer(t)
		output := splitCandidateJSON(t, SplitKindIssue, []map[string]any{
			splitCandidateItem("s1", "Issue one"),
			splitCandidateItem("s1", "Issue two"),
			splitCandidateItem("s2", "Issue three"),
		})
		res, aerr := env.applyOutput(t, batch.ID, SplitKindIssue, 1, "succeeded", output, "", false)
		if aerr != nil || res.Code != SplitAttemptErrorInvalidOutput || res.Disposition != SplitLayerDispositionFailed {
			t.Fatalf("result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, batch.ID)
		if got.Status != SplitBatchStatusFailed || len(got.Nodes) != 3 {
			t.Fatalf("batch after issue rule violation = status:%s nodes:%d", got.Status, len(got.Nodes))
		}
		if env.writerCalls() != 0 {
			t.Fatalf("invalid issue output wrote business objects")
		}
	})
}

func TestSplitSchedulerTimeoutAndLateResultAudit(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	env.dispatchOne(t)

	beforeTimeout := env.getBatch(t, created.ID)
	deadline := beforeTimeout.Attempts[0].Deadline
	if deadline.Sub(beforeTimeout.CreatedAt) != SplitLayerTimeout {
		t.Fatalf("attempt deadline = %v, want %v", deadline.Sub(beforeTimeout.CreatedAt), SplitLayerTimeout)
	}
	// Just before the deadline nothing expires.
	expired, eerr := env.sched.ExpireLayers(context.Background(), 10)
	if eerr != nil || expired != 0 {
		t.Fatalf("expire before deadline = %d err=%+v", expired, eerr)
	}
	env.advance(SplitLayerTimeout + time.Second)
	expired, eerr = env.sched.ExpireLayers(context.Background(), 10)
	if eerr != nil || expired != 1 {
		t.Fatalf("expire after deadline = %d err=%+v", expired, eerr)
	}
	after := env.getBatch(t, created.ID)
	if after.Status != SplitBatchStatusFailed || len(after.Attempts) != 1 || after.Attempts[0].Status != SplitAttemptStatusFailed || after.Attempts[0].ErrorCode != SplitAttemptErrorTimeout {
		t.Fatalf("batch after timeout = status:%s attempts:%+v", after.Status, after.Attempts)
	}
	timeoutAudits := []AuditRecord{}
	for _, rec := range env.audit.Records() {
		if rec.TargetID == created.ID && rec.Metadata["event"] == SplitAuditLayerTimeout {
			timeoutAudits = append(timeoutAudits, rec)
		}
	}
	if len(timeoutAudits) != 1 || timeoutAudits[0].Metadata["notify_user_id"] != env.memberA || timeoutAudits[0].ReasonCode != SplitAttemptErrorTimeout {
		t.Fatalf("timeout audits = %+v", timeoutAudits)
	}

	// A late success arrives after the deadline: it must be audited only and
	// never append nodes or create business objects.
	lateOutput := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late Epic")})
	lateRes, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", lateOutput, "", false)
	if aerr != nil || lateRes.Disposition != SplitLayerDispositionDroppedLate || lateRes.Code != "ATTEMPT_TIMED_OUT" {
		t.Fatalf("late result = %+v err=%+v", lateRes, aerr)
	}
	got := env.getBatch(t, created.ID)
	if got.Status != SplitBatchStatusFailed || len(got.Nodes) != 0 {
		t.Fatalf("late result mutated batch: status:%s nodes:%d", got.Status, len(got.Nodes))
	}
	if env.writerCalls() != 0 {
		t.Fatalf("late result wrote business objects")
	}
	if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerDropped, SplitLayerDispositionDroppedLate) == 0 {
		t.Fatalf("missing dropped_late audit")
	}
}

func TestSplitSchedulerTransientRetryPreservesReviewedContent(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	storyAgent := testUUID(t, 99002)
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitAgentStep(SplitKindStory, storyAgent)}
	req, _ := env.eligibleRequirement("Retry source", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
	reviewed := []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Reviewed Epic")}
	review := splitDecodeBatch(t, env.putTree(t, created, uuid.NewString(), reviewed, steps, false), http.StatusOK)
	genRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindStory}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev)))
	batch := splitDecodeBatch(t, genRec, http.StatusAccepted)
	env.dispatchOne(t)

	failed, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 1, "failed", "", "agent_error.provider_network", true)
	if aerr != nil || failed.Disposition != SplitLayerDispositionRetried || failed.NextStep != SplitKindStory {
		t.Fatalf("transient failure result = %+v err=%+v", failed, aerr)
	}
	afterFail := env.getBatch(t, batch.ID)
	if afterFail.Status != SplitBatchStatusGenerating || len(afterFail.Attempts) != 2 {
		t.Fatalf("batch after transient failure = status:%s attempts:%+v", afterFail.Status, afterFail.Attempts)
	}
	first, second := afterFail.Attempts[0], afterFail.Attempts[1]
	if first.Status != SplitAttemptStatusFailed || second.Status != SplitAttemptStatusPending || second.Attempt != 2 ||
		second.Step != SplitKindStory || second.AgentID != storyAgent || second.InputHash != first.InputHash {
		t.Fatalf("retry attempts = first:%+v second:%+v", first, second)
	}
	if len(afterFail.Nodes) != 1 || afterFail.Nodes[0].Fields.Title != "Reviewed Epic" {
		t.Fatalf("transient retry dropped reviewed content: %+v", afterFail.Nodes)
	}
	if splitFindLayerAudit(env.audit.Records(), batch.ID, SplitAuditLayerRetried, SplitLayerDispositionRetried) == 0 {
		t.Fatalf("missing layer_retried audit")
	}

	retryReq := env.dispatchOne(t)
	if retryReq.Step != SplitKindStory || retryReq.Attempt != 2 || retryReq.AgentID != storyAgent {
		t.Fatalf("retry dispatch = %+v", retryReq)
	}
	retryOutput := splitCandidateJSON(t, SplitKindStory, []map[string]any{
		splitCandidateItem("e1", "Story after retry"),
	})
	saved, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 2, "succeeded", retryOutput, "", false)
	if aerr != nil || saved.Disposition != SplitLayerDispositionSaved || saved.LayerNodes != 1 {
		t.Fatalf("retry success = %+v err=%+v", saved, aerr)
	}
	final := env.getBatch(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 2 || final.Nodes[0].Fields.Title != "Reviewed Epic" ||
		final.Nodes[1].Fields.Title != "Story after retry" || final.Nodes[1].Origin != SplitNodeOriginAgent {
		t.Fatalf("final batch after retry = status:%s nodes:%+v", final.Status, final.Nodes)
	}
	if env.writerCalls() != 0 {
		t.Fatalf("retry flow wrote business objects before confirm")
	}
}

func TestSplitSchedulerSecondTransientFailureIsTerminalAndPreservesNodes(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	steps := []SplitStep{splitManualStep(SplitKindEpic), splitAgentStep(SplitKindStory, testUUID(t, 99002))}
	req, _ := env.eligibleRequirement("Terminal failure source", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
	}
	created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
	nodes := []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Reviewed Epic")}
	review := splitDecodeBatch(t, env.putTree(t, created, uuid.NewString(), nodes, steps, false), http.StatusOK)
	batch := splitDecodeBatch(t, env.do(http.MethodPost, splitBatchPath(created.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindStory}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev))), http.StatusAccepted)
	env.dispatchOne(t)
	if _, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 1, "failed", "", "agent_error.provider_network", true); aerr != nil {
		t.Fatalf("first transient failure: %+v", aerr)
	}
	env.dispatchOne(t)
	res, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 2, "failed", "", "agent_error.provider_network", true)
	if aerr != nil || res.Disposition != SplitLayerDispositionFailed || res.Code != SplitAttemptErrorFailed {
		t.Fatalf("second failure = %+v err=%+v", res, aerr)
	}
	final := env.getBatch(t, batch.ID)
	if final.Status != SplitBatchStatusFailed || len(final.Attempts) != 2 || len(final.Nodes) != 1 || final.Nodes[0].Fields.Title != "Reviewed Epic" {
		t.Fatalf("batch after terminal failure = status:%s attempts:%d nodes:%+v", final.Status, len(final.Attempts), final.Nodes)
	}
	if env.writerCalls() != 0 {
		t.Fatalf("terminal failure wrote business objects")
	}
}

func TestSplitSchedulerDropsCancelledSupersededAndMismatchedResults(t *testing.T) {
	t.Run("cancelled batch result", func(t *testing.T) {
		env := newSplitSchedulerEnv(t)
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.dispatchOne(t)
		current := env.getBatch(t, created.ID)
		cancelRec := env.do(http.MethodPost, splitBatchPath(created.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(uuid.NewString(), fmt.Sprintf("%d", current.Rev)))
		cancelled := splitDecodeBatch(t, cancelRec, http.StatusOK)
		if cancelled.Status != SplitBatchStatusReview || cancelled.Attempts[0].Status != SplitAttemptStatusCancelled {
			t.Fatalf("cancelled batch = %+v", cancelled)
		}
		output := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late Epic")})
		res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", output, "", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionDroppedCancelled {
			t.Fatalf("cancelled result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusReview || len(got.Nodes) != 0 || env.writerCalls() != 0 {
			t.Fatalf("cancelled result mutated batch: status:%s nodes:%d", got.Status, len(got.Nodes))
		}
		if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerDropped, SplitLayerDispositionDroppedCancelled) == 0 {
			t.Fatalf("missing dropped_cancelled audit")
		}
	})

	t.Run("superseded result after tree edit", func(t *testing.T) {
		env := newSplitSchedulerEnv(t)
		steps := []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}
		created, _ := env.createBatch(t, steps, http.StatusAccepted)
		env.dispatchOne(t)
		current := env.getBatch(t, created.ID)
		// A concurrent edit can reach the review state while a dispatched
		// attempt is still marked active; the edit supersedes that attempt.
		if txErr := env.store.RunSplitTx(context.Background(), current.Scope, nil, func(txCtx context.Context, tx SplitTx) *Error {
			batch, err := tx.LockBatch(txCtx, current.Scope.TenantID, current.ID)
			if err != nil {
				return err
			}
			batch.Status = SplitBatchStatusReview
			batch.Rev++
			return tx.UpdateBatch(txCtx, batch)
		}); txErr != nil {
			t.Fatalf("prepare editable batch: %+v", txErr)
		}
		edited := []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Manual Epic")}
		review := splitDecodeBatch(t, env.putTree(t, SplitBatch{ID: created.ID, Rev: current.Rev + 1}, uuid.NewString(), edited, steps, false), http.StatusOK)
		if review.Status != SplitBatchStatusReview || review.Attempts[0].Status != SplitAttemptStatusSuperseded {
			t.Fatalf("edited batch = %+v", review)
		}
		output := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Agent Epic")})
		res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", output, "", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionDroppedSuperseded {
			t.Fatalf("superseded result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if len(got.Nodes) != 1 || got.Nodes[0].Fields.Title != "Manual Epic" || env.writerCalls() != 0 {
			t.Fatalf("superseded result mutated nodes: %+v", got.Nodes)
		}
		if splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerDropped, SplitLayerDispositionDroppedSuperseded) == 0 {
			t.Fatalf("missing dropped_superseded audit")
		}
	})

	t.Run("mismatched task identity", func(t *testing.T) {
		env := newSplitSchedulerEnv(t)
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.dispatchOne(t)
		current := env.getBatch(t, created.ID)
		attempt := current.Attempts[0]
		output := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Epic")})
		res, aerr := env.sched.ApplyLayerResult(context.Background(), SplitLayerResultInput{
			TenantID:  env.tenantA,
			BatchID:   created.ID,
			Step:      SplitKindEpic,
			Attempt:   1,
			AttemptID: attempt.ID,
			TaskID:    uuid.NewString(),
			RunID:     attempt.RunID,
			Status:    "succeeded",
			Output:    []byte(output),
			At:        *env.clock,
		})
		if aerr != nil || res.Disposition != SplitLayerDispositionDroppedMismatch {
			t.Fatalf("mismatch result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusGenerating || len(got.Nodes) != 0 || env.writerCalls() != 0 {
			t.Fatalf("mismatched result mutated batch: status:%s nodes:%d", got.Status, len(got.Nodes))
		}
	})

	t.Run("non transient daemon failure is terminal", func(t *testing.T) {
		env := newSplitSchedulerEnv(t)
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.dispatchOne(t)
		res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "failed", "", "agent_error.auth", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionFailed || res.Code != SplitAttemptErrorFailed {
			t.Fatalf("non transient failure = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusFailed || len(got.Attempts) != 1 || len(got.Nodes) != 0 {
			t.Fatalf("batch after non transient failure = status:%s attempts:%d nodes:%d", got.Status, len(got.Attempts), len(got.Nodes))
		}
		if env.writerCalls() != 0 {
			t.Fatalf("failure wrote business objects")
		}
	})

	t.Run("dispatch authorization denial fails attempt", func(t *testing.T) {
		env := newSplitSchedulerEnv(t)
		env.sched.AuthorizeDispatch = func(context.Context, SplitLayerJob) *Error {
			return ErrDenied("permission revoked")
		}
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		n, derr := env.sched.DispatchPending(context.Background(), 10)
		if derr != nil || n != 0 {
			t.Fatalf("dispatch denied = %d err=%+v, want 0 dispatches", n, derr)
		}
		if len(env.tasks.Calls()) != 0 {
			t.Fatalf("revoked layer dispatched a task: %+v", env.tasks.Calls())
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusFailed || got.Attempts[0].Status != SplitAttemptStatusFailed || len(got.Nodes) != 0 {
			t.Fatalf("batch after dispatch denial = status:%s attempts:%+v nodes:%d", got.Status, got.Attempts, len(got.Nodes))
		}
		if env.writerCalls() != 0 {
			t.Fatalf("dispatch denial wrote business objects")
		}
		for _, rec := range env.audit.Records() {
			if rec.TargetID == created.ID && rec.Metadata["event"] == SplitAuditLayerFailed && rec.Metadata["disposition"] == SplitLayerDispositionFailed {
				if !strings.Contains(fmt.Sprint(rec.Metadata["code"]), "DENIED") {
					t.Fatalf("dispatch denial audit code = %v", rec.Metadata["code"])
				}
				return
			}
		}
		t.Fatalf("missing dispatch denial audit")
	})
}

func TestSplitSchedulerOutboxEnqueueRollsBackWithBatch(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	req, _ := env.eligibleRequirement("Rollback source", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	// Inject a fault after batch creation; the batch receipt/insert and its
	// outbox job must roll back together and leave no pending job behind.
	env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultCreateAfterBatch}, nil)
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)},
		"include_children": false,
	}
	rec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	if rec.Code < 400 {
		t.Fatalf("faulted create status = %d body=%s", rec.Code, rec.Body.String())
	}
	if claims, _ := env.store.ClaimSplitLayers(context.Background(), time.Now().Add(time.Hour), time.Minute, 10); len(claims) != 0 {
		t.Fatalf("failed batch left outbox jobs behind: %+v", claims)
	}
}

func TestSplitSchedulerExpiredJobTimesOutBeforeDispatch(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)

	// Simulate downtime past the per-layer deadline without running the
	// expiry sweep first: the pending outbox job must time out, not dispatch.
	env.advance(SplitLayerTimeout + time.Second)
	n, derr := env.sched.DispatchPending(context.Background(), 10)
	if derr != nil || n != 0 {
		t.Fatalf("expired dispatch = %d err=%+v, want 0 dispatches", n, derr)
	}
	if calls := env.tasks.Calls(); len(calls) != 0 {
		t.Fatalf("expired job dispatched tasks: %+v", calls)
	}
	got := env.getBatch(t, created.ID)
	if got.Status != SplitBatchStatusFailed || len(got.Attempts) != 1 || got.Attempts[0].Status != SplitAttemptStatusFailed ||
		got.Attempts[0].ErrorCode != SplitAttemptErrorTimeout || len(got.Nodes) != 0 {
		t.Fatalf("batch after expired dispatch = status:%s attempts:%+v nodes:%d", got.Status, got.Attempts, len(got.Nodes))
	}
	if len(env.audit.Records()) == 0 {
		t.Fatalf("missing timeout audit")
	}
	foundTimeout := false
	for _, rec := range env.audit.Records() {
		if rec.TargetID == created.ID && rec.Metadata["event"] == SplitAuditLayerTimeout {
			foundTimeout = true
		}
	}
	if !foundTimeout {
		t.Fatalf("missing layer_timeout audit for expired dispatch")
	}
	if got := env.store.state.jobs; len(got) != 1 {
		t.Fatalf("outbox jobs = %d, want 1", len(got))
	} else {
		for _, j := range got {
			if j.status != "sent" {
				t.Fatalf("expired outbox job status = %s, want sent", j.status)
			}
		}
	}

	lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late Epic")})
	late, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
	if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
		t.Fatalf("late result after expired dispatch = %+v err=%+v", late, aerr)
	}
	final := env.getBatch(t, created.ID)
	if final.Status != SplitBatchStatusFailed || len(final.Nodes) != 0 || env.writerCalls() != 0 {
		t.Fatalf("late result mutated batch: status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
	}
}

func TestSplitSchedulerDispatchAuthorizationClockAdvancesPastDeadline(t *testing.T) {
	for _, delta := range []time.Duration{time.Second, 2 * time.Second} {
		t.Run(fmt.Sprintf("authorization advances past deadline by %s", delta), func(t *testing.T) {
			env := newSplitSchedulerEnv(t)
			start := *env.clock
			created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
			// Reach the last second before the per-layer deadline, then let
			// authorization run across the deadline before returning success.
			env.advance(SplitLayerTimeout - time.Second)
			authorizes := 0
			env.sched.AuthorizeDispatch = func(context.Context, SplitLayerJob) *Error {
				authorizes++
				env.advance(delta)
				return nil
			}
			n, derr := env.sched.DispatchPending(context.Background(), 10)
			if derr != nil || n != 0 {
				t.Fatalf("dispatch after authorization clock advance = %d err=%+v, want 0", n, derr)
			}
			if authorizes != 1 {
				t.Fatalf("authorization calls = %d, want 1", authorizes)
			}
			if calls := env.tasks.Calls(); len(calls) != 0 {
				t.Fatalf("expired after authorization dispatched tasks: %+v", calls)
			}
			got := env.getBatch(t, created.ID)
			if got.Status != SplitBatchStatusFailed || len(got.Attempts) != 1 || got.Attempts[0].Status != SplitAttemptStatusFailed ||
				got.Attempts[0].ErrorCode != SplitAttemptErrorTimeout || len(got.Nodes) != 0 {
				t.Fatalf("batch after authorization expiry = status:%s attempts:%+v nodes:%d", got.Status, got.Attempts, len(got.Nodes))
			}
			expectedAt := start.Add(SplitLayerTimeout - time.Second + delta)
			foundTimeout := false
			for _, rec := range env.audit.Records() {
				if rec.TargetID == created.ID && rec.Metadata["event"] == SplitAuditLayerTimeout {
					foundTimeout = true
					if !rec.OccurredAt.Equal(expectedAt) {
						t.Fatalf("timeout audit time = %s, want %s", rec.OccurredAt, expectedAt)
					}
				}
			}
			if !foundTimeout {
				t.Fatalf("missing layer_timeout audit for authorization expiry")
			}
			if jobs := env.store.state.jobs; len(jobs) != 1 {
				t.Fatalf("outbox jobs = %d, want 1", len(jobs))
			} else {
				for _, j := range jobs {
					if j.status != "sent" {
						t.Fatalf("expired outbox job status = %s, want sent", j.status)
					}
				}
			}
			lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late After Authorization Epic")})
			late, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
			if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
				t.Fatalf("late result after authorization expiry = %+v err=%+v", late, aerr)
			}
			final := env.getBatch(t, created.ID)
			if final.Status != SplitBatchStatusFailed || len(final.Nodes) != 0 || env.writerCalls() != 0 {
				t.Fatalf("late result mutated expired batch: status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
			}
		})
	}
}

func TestSplitSchedulerClaimedBatchLaterJobReadsFreshClock(t *testing.T) {
	env := newSplitSchedulerEnv(t)
	first, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	second, _ := env.createBatchTitled(t, "Layered split source late job", []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	// Both jobs are claimed together at the start time. The first job's
	// authorization consumes longer than the per-layer deadline; the second
	// claimed job must read the current clock and time out before authorizing.
	authorizes := 0
	env.sched.AuthorizeDispatch = func(context.Context, SplitLayerJob) *Error {
		authorizes++
		env.advance(SplitLayerTimeout + time.Second)
		return nil
	}
	n, derr := env.sched.DispatchPending(context.Background(), 10)
	if derr != nil || n != 0 {
		t.Fatalf("claimed batch expired dispatch = %d err=%+v, want 0", n, derr)
	}
	if authorizes != 1 {
		t.Fatalf("authorization calls = %d, want 1; second claimed job must expire before authorization", authorizes)
	}
	if calls := env.tasks.Calls(); len(calls) != 0 {
		t.Fatalf("claimed batch expired jobs dispatched tasks: %+v", calls)
	}
	for _, created := range []SplitBatch{first, second} {
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusFailed || len(got.Attempts) != 1 || got.Attempts[0].Status != SplitAttemptStatusFailed ||
			got.Attempts[0].ErrorCode != SplitAttemptErrorTimeout || len(got.Nodes) != 0 {
			t.Fatalf("batch %s after claimed batch expiry = status:%s attempts:%+v nodes:%d", created.ID, got.Status, got.Attempts, len(got.Nodes))
		}
	}
	if len(env.audit.Records()) == 0 {
		t.Fatalf("missing timeout audits for claimed batch")
	}
	for _, created := range []SplitBatch{first, second} {
		if n := splitFindLayerAudit(env.audit.Records(), created.ID, SplitAuditLayerTimeout, SplitLayerDispositionFailed); n != 1 {
			t.Fatalf("batch %s timeout audits = %d, want 1", created.ID, n)
		}
	}
	if jobs := env.store.state.jobs; len(jobs) != 2 {
		t.Fatalf("outbox jobs = %d, want 2", len(jobs))
	} else {
		for _, j := range jobs {
			if j.status != "sent" {
				t.Fatalf("expired claimed batch outbox job status = %s, want sent", j.status)
			}
		}
	}
	lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late Claimed Batch Epic")})
	late, aerr := env.applyOutput(t, second.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
	if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
		t.Fatalf("late claimed batch result = %+v err=%+v", late, aerr)
	}
	final := env.getBatch(t, second.ID)
	if final.Status != SplitBatchStatusFailed || len(final.Nodes) != 0 || env.writerCalls() != 0 {
		t.Fatalf("late claimed batch result mutated batch: status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
	}
}

func TestSplitSchedulerMergedTreePayloadLimit(t *testing.T) {
	buildCandidates := func(kind string, count int, descLen int, parent func(i int) string, titlePrefix string) string {
		items := make([]map[string]any, 0, count)
		for i := 0; i < count; i++ {
			item := splitCandidateItem(parent(i), fmt.Sprintf("%s %02d", titlePrefix, i))
			fields := item["fields"].(map[string]any)
			fields["description"] = strings.Repeat("x", descLen)
			items = append(items, item)
		}
		return splitCandidateJSON(t, kind, items)
	}
	setup := func(t *testing.T) (*splitSchedulerEnv, SplitBatch) {
		t.Helper()
		env := newSplitSchedulerEnv(t)
		steps := []SplitStep{
			splitAgentStep(SplitKindEpic, env.agentA),
			splitAgentStep(SplitKindStory, testUUID(t, 99002)),
		}
		created, _ := env.createBatch(t, steps, http.StatusAccepted)
		env.dispatchOne(t)
		epicOut := buildCandidates(SplitKindEpic, 30, 19000, func(int) string { return SplitOrphanSource }, "Epic")
		res, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionSaved || res.LayerNodes != 30 || res.NextStep != SplitKindStory {
			t.Fatalf("first layer = %+v err=%+v", res, aerr)
		}
		env.dispatchOne(t)
		return env, created
	}

	t.Run("over limit rejects whole layer and preserves reviewed nodes", func(t *testing.T) {
		env, created := setup(t)
		storyOut := buildCandidates(SplitKindStory, 30, 19000, func(i int) string { return fmt.Sprintf("e%d", i+1) }, "Story")
		res, aerr := env.applyOutput(t, created.ID, SplitKindStory, 1, "succeeded", storyOut, "", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionFailed || res.Code != SplitAttemptErrorInvalidOutput {
			t.Fatalf("over-limit result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusFailed || len(got.Nodes) != 30 || len(got.Attempts) != 2 {
			t.Fatalf("batch after over-limit = status:%s nodes:%d attempts:%d", got.Status, len(got.Nodes), len(got.Attempts))
		}
		for _, node := range got.Nodes {
			if node.Kind != SplitKindEpic {
				t.Fatalf("over-limit layer mutated nodes: %+v", node)
			}
		}
		if got.Attempts[1].Status != SplitAttemptStatusFailed || got.Attempts[1].ErrorCode != SplitAttemptErrorInvalidOutput {
			t.Fatalf("story attempt after over-limit = %+v", got.Attempts[1])
		}
		if env.writerCalls() != 0 {
			t.Fatalf("over-limit layer wrote business objects")
		}
		if len(env.store.state.jobs) != 2 {
			t.Fatalf("over-limit layer enqueued extra jobs: %d", len(env.store.state.jobs))
		}
		if len(env.tasks.Calls()) != 2 {
			t.Fatalf("over-limit layer dispatched extra tasks: %d", len(env.tasks.Calls()))
		}
	})

	t.Run("under limit accepts merged tree", func(t *testing.T) {
		env, created := setup(t)
		storyOut := buildCandidates(SplitKindStory, 30, 10000, func(i int) string { return fmt.Sprintf("e%d", i+1) }, "Story")
		res, aerr := env.applyOutput(t, created.ID, SplitKindStory, 1, "succeeded", storyOut, "", false)
		if aerr != nil || res.Disposition != SplitLayerDispositionSaved || res.LayerNodes != 30 {
			t.Fatalf("under-limit result = %+v err=%+v", res, aerr)
		}
		got := env.getBatch(t, created.ID)
		if got.Status != SplitBatchStatusReview || len(got.Nodes) != 60 || env.writerCalls() != 0 {
			t.Fatalf("batch after under-limit = status:%s nodes:%d writes:%d", got.Status, len(got.Nodes), env.writerCalls())
		}
	})
}

// TestSplitD7ExternalOutboxIsolation verifies the local scheduler never claims
// external outbox jobs or expired external attempts, local callbacks cannot
// apply external attempts, and local jobs still dispatch while external jobs
// remain isolated in their separate destination.
func TestSplitD7ExternalOutboxIsolation(t *testing.T) {
	fake := newSplitFakeExternalReady(SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	env := newSplitSchedulerEnv(t, func(deps *SplitDeps) {
		deps.ExternalConfig = fake
		deps.ExternalOptions = fake
		deps.ExternalBindings = fake
	})
	req, _ := env.eligibleRequirement("External outbox isolation", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"executor":         SplitExecutorExternal,
		"generation":       3,
		"steps":            []map[string]any{splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001")},
		"include_children": false,
	}
	createRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	externalBatch := splitDecodeBatch(t, createRec, http.StatusAccepted)
	if externalBatch.Executor != SplitExecutorExternal || len(externalBatch.Attempts) != 1 ||
		externalBatch.Attempts[0].CallID == nil || externalBatch.Attempts[0].RunID != nil {
		t.Fatalf("external batch = %+v", externalBatch)
	}
	if calls := env.tasks.Calls(); len(calls) != 0 {
		t.Fatalf("external create dispatched local tasks: %+v", calls)
	}
	// Local queue claim ignores the external destination.
	mem := env.batches.(*MemorySplitStore)
	claimed, cerr := mem.ClaimSplitLayers(context.Background(), *env.clock, time.Minute, 10)
	if cerr != nil || len(claimed) != 0 {
		t.Fatalf("local claim of external job = %+v, err=%+v", claimed, cerr)
	}
	n, derr := env.sched.DispatchPending(context.Background(), 10)
	if derr != nil || n != 0 {
		t.Fatalf("dispatch external job = %d, err=%+v", n, derr)
	}
	if _, found, gerr := mem.GetSplitLayerJob(context.Background(), env.tenantA, externalBatch.ID, SplitKindEpic, 1); gerr != nil || found {
		t.Fatalf("local GetSplitLayerJob found external job=%v err=%+v", found, gerr)
	}
	// Expired external attempts are not listed for local timeout handling.
	env.advance(SplitLayerTimeout + time.Minute)
	expired, eerr := mem.ListExpiredSplitAttempts(context.Background(), env.now, 10)
	if eerr != nil {
		t.Fatalf("list expired: %+v", eerr)
	}
	for _, ref := range expired {
		if ref.BatchID == externalBatch.ID {
			t.Fatalf("external attempt listed as expired local work: %+v", ref)
		}
	}
	// A late local callback for the external attempt is dropped, never applied.
	rec := env.getBatch(t, externalBatch.ID)
	externalAttempt := rec.Attempts[0]
	res, aerr := env.sched.ApplyLayerResult(context.Background(), SplitLayerResultInput{
		TenantID:  env.tenantA,
		BatchID:   externalBatch.ID,
		Step:      SplitKindEpic,
		Attempt:   1,
		AttemptID: externalAttempt.ID,
		Status:    "succeeded",
		Output:    []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem("$source", "Should not apply")})),
		At:        *env.clock,
	})
	if aerr != nil {
		t.Fatalf("external callback error = %+v", aerr)
	}
	if res.Disposition != SplitLayerDispositionDroppedMismatch || res.Code != "EXTERNAL_ATTEMPT" {
		t.Fatalf("external callback result = %+v", res)
	}
	after := env.getBatch(t, externalBatch.ID)
	if len(after.Nodes) != 0 || after.Attempts[0].Status != SplitAttemptStatusPending || after.Rev != rec.Rev {
		t.Fatalf("external callback mutated batch: %+v", after)
	}
	if splitFindLayerAudit(env.audit.Records(), externalBatch.ID, SplitAuditLayerDropped, SplitLayerDispositionDroppedMismatch) == 0 {
		t.Fatal("external callback drop was not audited")
	}

	// While the external job stays pending, a local job still dispatches
	// normally through the same local worker.
	fake.cfg.Enabled = false
	localBatch, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	if localBatch.Executor != SplitExecutorLocal || localBatch.Generation != 0 {
		t.Fatalf("local batch executor/generation = %s/%d", localBatch.Executor, localBatch.Generation)
	}
	dispatched, derr := env.sched.DispatchPending(context.Background(), 10)
	if derr != nil || dispatched != 1 {
		t.Fatalf("local dispatch = %d, err=%+v", dispatched, derr)
	}
	calls := env.tasks.Calls()
	if len(calls) != 1 || calls[0].BatchID != localBatch.ID {
		t.Fatalf("local task dispatches = %+v, want only local batch %s", calls, localBatch.ID)
	}
}
