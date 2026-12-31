package collabv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

type splitExternalBridgeEnv struct {
	*splitExternalRealEnv
	sched  *SplitScheduler
	bridge *SplitExternalWorkerBridge
}

func newSplitExternalBridgeEnv(t *testing.T) *splitExternalBridgeEnv {
	t.Helper()
	return newSplitExternalBridgeEnvWithOptions(t)
}

func newSplitExternalBridgeEnvWithOptions(t *testing.T, opts ...splitExternalRealOptions) *splitExternalBridgeEnv {
	t.Helper()
	env := newSplitExternalRealEnv(t, opts...)
	env.svc.Now = func() time.Time { return env.now }
	sched := NewSplitScheduler(SplitSchedulerDeps{
		Batches: env.store,
		Queue:   env.store,
		Tasks:   &splitFakeSchedulerTasks{},
		Now:     func() time.Time { return env.now },
		Audit:   env.audit,
	})
	env.svc.Generator = sched
	bridge := NewSplitExternalWorkerBridge(sched, env.store, env.store)
	bridge.Now = func() time.Time { return env.now }
	return &splitExternalBridgeEnv{splitExternalRealEnv: env, sched: sched, bridge: bridge}
}

func (e *splitExternalBridgeEnv) newBridgeWorker(invoker splitllm.Invoker) *splitllm.Worker {
	localCfg := &e.localCfg
	return splitllm.NewWorker(splitllm.WorkerOptions{
		LocalConfig: func() (splitllm.Config, error) {
			if e.localErr != nil {
				return splitllm.Config{}, e.localErr
			}
			return **localCfg, nil
		},
		State:   e.state,
		Secrets: splitExtFakeSecrets{value: "provider-secret"},
		Now:     func() time.Time { return e.now },
		Guard: splitllm.Guard{
			AuthorizeSend: func(ctx context.Context, job splitllm.Job) error {
				if err := e.adapter.RevalidateSplitExternalCall(ctx, splitExtFacts(job), "send"); err != nil {
					return fmt.Errorf("send denied: %s", err.Code)
				}
				return nil
			},
			AuthorizeWriteBack: func(ctx context.Context, job splitllm.Job) error {
				if err := e.adapter.RevalidateSplitExternalCall(ctx, splitExtFacts(job), "writeback"); err != nil {
					return fmt.Errorf("writeback denied: %s", err.Code)
				}
				return nil
			},
		},
		Invoker: invoker,
		Writer:  e.bridge,
		Source:  e.bridge,
		Locker:  e.bridge,
		Acker:   e.bridge,
	})
}

func (e *splitExternalBridgeEnv) createLayered(t *testing.T, title string, layers int) SplitBatch {
	t.Helper()
	steps := []map[string]any{}
	if layers >= 1 {
		steps = append(steps, splitExternalStepJSON(SplitKindEpic, "p1", e.agent1))
	}
	if layers >= 2 {
		steps = append(steps, splitExternalStepJSON(SplitKindStory, "p2", e.agent2))
	}
	if layers >= 3 {
		steps = append(steps, splitExternalStepJSON(SplitKindIssue, "p3", e.agent3))
	}
	req, _ := e.eligibleRequirement(title, nil)
	options := e.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(e.memberA))
	rec := e.createExternalRec(req, options.SnapshotHash, steps, humanP(e.memberA))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create external batch status = %d body=%s", rec.Code, rec.Body.String())
	}
	return splitDecodeBatch(t, rec, http.StatusAccepted)
}

func (e *splitExternalBridgeEnv) rec(t *testing.T, batchID string) SplitBatchRecord {
	t.Helper()
	rec, err := e.store.GetBatch(e.ctx, e.tenantA, batchID)
	if err != nil {
		t.Fatalf("get batch %s: %+v", batchID, err)
	}
	return rec
}

func (e *splitExternalBridgeEnv) writerCalls() int {
	total := 0
	for _, w := range e.writers {
		total += len(w.Calls())
	}
	return total
}

func (e *splitExternalBridgeEnv) generate(t *testing.T, batchID, step string, retryOf *int) SplitBatch {
	t.Helper()
	rec := e.rec(t, batchID)
	body := map[string]any{"step": step}
	if retryOf != nil {
		body["retry_of"] = *retryOf
	}
	genRec := e.do(http.MethodPost, splitBatchPath(batchID)+"/generate", humanP(e.memberA),
		jsonBody(body), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", rec.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("manual retry %s status = %d body=%s", step, genRec.Code, genRec.Body.String())
	}
	return splitDecodeBatch(t, genRec, http.StatusAccepted)
}

func (e *splitExternalBridgeEnv) claim(t *testing.T) *splitllm.Job {
	t.Helper()
	job, err := e.bridge.Claim(e.ctx)
	if err != nil {
		t.Fatalf("claim external job: %v", err)
	}
	if job == nil {
		t.Fatal("claim external job returned nil")
	}
	return job
}

func (e *splitExternalBridgeEnv) advance(d time.Duration) {
	e.now = e.now.Add(d)
}

func splitExtHasAttempt(rec SplitBatchRecord, step string, attempt int) bool {
	return splitFindAttemptIndex(rec.Attempts, step, attempt) >= 0
}

func splitExtAttemptRec(t *testing.T, rec SplitBatchRecord, step string, attempt int) SplitAttemptRecord {
	t.Helper()
	idx := splitFindAttemptIndex(rec.Attempts, step, attempt)
	if idx < 0 {
		t.Fatalf("attempt %s#%d not found in %+v", step, attempt, rec.Attempts)
	}
	return rec.Attempts[idx]
}

func splitExtJobCounts(store *MemorySplitStore) (external, local, externalPending int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, job := range store.state.jobs {
		if job.destination == SplitExternalGenerateOutboxDestination {
			external++
			if job.status == "pending" || job.status == "" {
				externalPending++
			}
			continue
		}
		local++
	}
	return external, local, externalPending
}

func splitExtJobState(store *MemorySplitStore, jobID string) (destination, status string, tries int, found bool) {
	store.mu.Lock()
	defer store.mu.Unlock()
	job, ok := store.state.jobs[jobID]
	if !ok {
		return "", "", 0, false
	}
	return job.destination, job.status, job.tries, true
}

func splitExtAuditDrops(records []AuditRecord, batchID, disposition, code string) int {
	n := 0
	for _, rec := range records {
		if rec.TargetID != batchID {
			continue
		}
		if op, _ := rec.Metadata["operation"].(string); op != "split_layer" {
			continue
		}
		if ev, _ := rec.Metadata["event"].(string); ev != SplitAuditLayerDropped {
			continue
		}
		if disposition != "" {
			if got, _ := rec.Metadata["disposition"].(string); got != disposition {
				continue
			}
		}
		if code != "" {
			if got, _ := rec.Metadata["code"].(string); got != code {
				continue
			}
		}
		n++
	}
	return n
}

func splitExtAuditCount(records []AuditRecord, batchID, event string) int {
	n := 0
	for _, rec := range records {
		if rec.TargetID != batchID {
			continue
		}
		if ev, _ := rec.Metadata["event"].(string); ev == event {
			n++
		}
	}
	return n
}

func splitExtResultInput(job *splitllm.Job, status, output, errorCode string, at time.Time) SplitExternalLayerResultInput {
	return SplitExternalLayerResultInput{
		TenantID:   job.TenantID,
		BatchID:    job.BatchID,
		Step:       job.Step,
		Attempt:    job.Attempt,
		AttemptID:  job.AttemptID,
		CallID:     job.CallID,
		AttemptRev: job.AttemptRev,
		Generation: job.Generation,
		PolicyRev:  job.PolicyRev,
		Status:     status,
		Output:     []byte(output),
		ErrorCode:  errorCode,
		At:         at,
	}
}

func TestSplitExternalBridgeMemoryLayeredSuccessAndRedeliveryNoDuplicateCall(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "external layered success", 3)

	initial := env.rec(t, batch.ID)
	if initial.Executor != SplitExecutorExternal || initial.Generation != 3 || initial.Status != SplitBatchStatusGenerating {
		t.Fatalf("initial batch = %+v", initial)
	}
	epic1 := splitExtAttemptRec(t, initial, SplitKindEpic, 1)
	if epic1.Status != SplitAttemptStatusPending || epic1.Executor != SplitExecutorExternal ||
		epic1.ProfileID != "p1" || epic1.Generation != 3 || epic1.PolicyRev != 4 ||
		epic1.CallID == "" || epic1.TaskID != "" || epic1.RunID != "" ||
		!epic1.Deadline.Equal(env.now.Add(SplitLayerTimeout)) {
		t.Fatalf("initial epic attempt = %+v deadline=%s now=%s", epic1, epic1.Deadline, env.now)
	}
	if epic1.Rev != 1 {
		t.Fatalf("initial epic attempt rev = %d, want 1", epic1.Rev)
	}
	extJobs, localJobs, extPending := splitExtJobCounts(env.store)
	if extJobs != 1 || extPending != 1 || localJobs != 0 {
		t.Fatalf("initial external outbox = external:%d pending:%d local:%d", extJobs, extPending, localJobs)
	}

	job1 := env.claim(t)
	if job1.ID == "" || job1.CallID != epic1.CallID || job1.AttemptID != epic1.ID || job1.AttemptRev != 1 ||
		job1.QueueTries != 1 || !job1.Deadline.Equal(epic1.Deadline) {
		t.Fatalf("claimed epic job = %+v, attempt=%+v", job1, epic1)
	}
	if n, err := env.bridge.Claim(env.ctx); err != nil || n != nil {
		t.Fatalf("second claim before write-back = %+v err=%v, want idle", n, err)
	}

	var calls int
	invoker := &splitExtFakeInvoker{invoke: func(_ context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		calls++
		switch inv.Job.Step {
		case SplitKindEpic:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "External Epic One"),
				splitCandidateItem(SplitOrphanSource, "External Epic Two"),
			})), UsageKnown: true, CostMicros: 1}, nil
		case SplitKindStory:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindStory, []map[string]any{
				splitCandidateItem("e1", "External Story One"),
				splitCandidateItem("e1", "External Story Two"),
				splitCandidateItem("e2", "External Story Three"),
			})), UsageKnown: true, CostMicros: 1}, nil
		default:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindIssue, []map[string]any{
				splitCandidateItem("s1", "External Issue One"),
				splitCandidateItem("s2", "External Issue Two"),
				splitCandidateItem("s3", "External Issue Three"),
			})), UsageKnown: true, CostMicros: 1}, nil
		}
	}}
	worker := env.newBridgeWorker(invoker)
	env.advance(15 * time.Second)
	if err := worker.Process(env.ctx, *job1); err != nil {
		t.Fatalf("process epic: %v", err)
	}
	if invoker.count() != 1 || calls != 1 {
		t.Fatalf("epic provider calls = %d/%d, want 1", invoker.count(), calls)
	}
	_, status, tries, found := splitExtJobState(env.store, job1.ID)
	if !found || status != "sent" || tries != 1 {
		t.Fatalf("epic outbox after success = status:%s tries:%d found:%v", status, tries, found)
	}
	afterEpic := env.rec(t, batch.ID)
	storedEpic := splitExtAttemptRec(t, afterEpic, SplitKindEpic, 1)
	if storedEpic.Status != SplitAttemptStatusSucceeded || storedEpic.OutputHash == "" ||
		storedEpic.Rev <= epic1.Rev || afterEpic.Status != SplitBatchStatusGenerating || len(afterEpic.Nodes) != 2 {
		t.Fatalf("epic result state = attempt:%+v batch:%s nodes:%d", storedEpic, afterEpic.Status, len(afterEpic.Nodes))
	}
	story1 := splitExtAttemptRec(t, afterEpic, SplitKindStory, 1)
	if story1.Status != SplitAttemptStatusPending || story1.Executor != SplitExecutorExternal ||
		story1.ProfileID != "p2" || story1.CallID == "" || story1.CallID == epic1.CallID ||
		!story1.Deadline.Equal(env.now.Add(SplitLayerTimeout)) || story1.Rev != 1 {
		t.Fatalf("story attempt after epic = %+v expectedDeadline=%s", story1, env.now.Add(SplitLayerTimeout))
	}
	extJobs, localJobs, extPending = splitExtJobCounts(env.store)
	if extJobs != 2 || extPending != 1 || localJobs != 0 {
		t.Fatalf("outbox after epic = external:%d pending:%d local:%d", extJobs, extPending, localJobs)
	}

	// Replaying the already-claimed epic job must not call the provider again.
	if err := worker.Process(env.ctx, *job1); err == nil {
		t.Fatal("replayed epic job succeeded, want duplicate/denial error")
	}
	if invoker.count() != 1 {
		t.Fatalf("provider calls after epic replay = %d, want still 1", invoker.count())
	}

	job2 := env.claim(t)
	if job2.CallID != story1.CallID || job2.ID == job1.ID || job2.AttemptRev != 1 {
		t.Fatalf("claimed story job = %+v, want call %s", job2, story1.CallID)
	}
	if err := worker.Process(env.ctx, *job2); err != nil {
		t.Fatalf("process story: %v", err)
	}
	afterStory := env.rec(t, batch.ID)
	if len(afterStory.Nodes) != 5 || afterStory.Status != SplitBatchStatusGenerating {
		t.Fatalf("after story nodes=%d status=%s", len(afterStory.Nodes), afterStory.Status)
	}
	issue1 := splitExtAttemptRec(t, afterStory, SplitKindIssue, 1)
	if issue1.Status != SplitAttemptStatusPending || issue1.CallID == "" ||
		issue1.CallID == epic1.CallID || issue1.CallID == story1.CallID || issue1.ProfileID != "p3" {
		t.Fatalf("issue attempt after story = %+v", issue1)
	}
	job3 := env.claim(t)
	if job3.CallID != issue1.CallID {
		t.Fatalf("claimed issue call = %s, want %s", job3.CallID, issue1.CallID)
	}
	if err := worker.Process(env.ctx, *job3); err != nil {
		t.Fatalf("process issue: %v", err)
	}
	final := env.rec(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 8 || invoker.count() != 3 {
		t.Fatalf("final batch status=%s nodes=%d providerCalls=%d", final.Status, len(final.Nodes), invoker.count())
	}
	callIDs := map[string]bool{}
	for _, step := range []string{SplitKindEpic, SplitKindStory, SplitKindIssue} {
		attempt := splitExtAttemptRec(t, final, step, 1)
		if attempt.Status != SplitAttemptStatusSucceeded || attempt.CallID == "" || callIDs[attempt.CallID] {
			t.Fatalf("final %s attempt = %+v", step, attempt)
		}
		callIDs[attempt.CallID] = true
	}
	extJobs, localJobs, extPending = splitExtJobCounts(env.store)
	if extJobs != 3 || extPending != 0 || localJobs != 0 {
		t.Fatalf("final outbox = external:%d pending:%d local:%d", extJobs, extPending, localJobs)
	}
	if got := env.writerCalls(); got != 0 {
		t.Fatalf("external generation wrote confirm targets before confirm: %d", got)
	}
}

func TestSplitExternalBridgeMemoryCrashRecoveryTimeoutAndManualRetry(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "external crash recovery", 1)
	job1 := env.claim(t)
	if err := env.bridge.BeginCall(env.ctx, job1); err != nil {
		t.Fatalf("first BeginCall: %v", err)
	}
	if job1.AttemptRev != 2 {
		t.Fatalf("AttemptRev after BeginCall = %d, want 2", job1.AttemptRev)
	}
	running := env.rec(t, batch.ID)
	attempt := splitExtAttemptRec(t, running, SplitKindEpic, 1)
	if attempt.Status != SplitAttemptStatusRunning || running.Rev != 2 {
		t.Fatalf("running state after BeginCall = batchRev:%d attempt:%+v", running.Rev, attempt)
	}
	_, status, tries, found := splitExtJobState(env.store, job1.ID)
	if status != "leased" || tries != 1 || !found {
		t.Fatalf("leased outbox after crash = status:%s tries:%d found:%v", status, tries, found)
	}

	// Simulate a crash before acknowledgement: the lease expires and the same
	// outbox row is delivered to a fresh bridge.
	env.advance(61 * time.Second)
	job2 := env.claim(t)
	if job2.ID != job1.ID || job2.CallID != job1.CallID || job2.AttemptRev != 2 || job2.QueueTries != 2 {
		t.Fatalf("redelivered job = %+v, want id=%s rev=2 tries=2", job2, job1.ID)
	}
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Should Not Send On Redelivery"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	worker := env.newBridgeWorker(invoker)
	err := worker.Process(env.ctx, *job2)
	if !errors.Is(err, splitllm.ErrCallAlreadyClaimed) {
		t.Fatalf("redelivery Process = %v, want ErrCallAlreadyClaimed", err)
	}
	if invoker.count() != 0 {
		t.Fatalf("provider calls on redelivery = %d, want 0", invoker.count())
	}
	_, status, tries, found = splitExtJobState(env.store, job1.ID)
	if status != "sent" || tries != 2 || !found {
		t.Fatalf("outbox after redelivery = status:%s tries:%d, want sent/2", status, tries)
	}
	stillRunning := env.rec(t, batch.ID)
	if got := splitExtAttemptRec(t, stillRunning, SplitKindEpic, 1); got.Status != SplitAttemptStatusRunning || len(stillRunning.Nodes) != 0 {
		t.Fatalf("state after redelivery = attempt:%+v nodes:%d", got, len(stillRunning.Nodes))
	}

	// The unknown in-flight call expires at the layer deadline and terminates.
	env.advance(60 * time.Second)
	expired, eerr := env.sched.ExpireExternalLayers(env.ctx, 10)
	if eerr != nil || expired != 1 {
		t.Fatalf("ExpireExternalLayers = %d err=%+v, want 1", expired, eerr)
	}
	timedOut := env.rec(t, batch.ID)
	timedAttempt := splitExtAttemptRec(t, timedOut, SplitKindEpic, 1)
	if timedOut.Status != SplitBatchStatusFailed || timedAttempt.Status != SplitAttemptStatusFailed ||
		timedAttempt.ErrorCode != SplitAttemptErrorTimeout {
		t.Fatalf("timed out state = batch:%s attempt:%+v", timedOut.Status, timedAttempt)
	}
	if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
		t.Fatal("timeout audit was not recorded")
	}

	staleOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Late External Epic"),
	})
	if derr := env.bridge.WriteBack(env.ctx, *job2, splitllm.Result{ProviderStatus: 200, Output: []byte(staleOut)}); derr != nil {
		t.Fatalf("stale write-back after timeout returned error: %v", derr)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedLate, "ATTEMPT_TIMED_OUT"); got != 1 {
		t.Fatalf("late timeout drop audits = %d, want 1", got)
	}
	afterLate := env.rec(t, batch.ID)
	if afterLate.Status != SplitBatchStatusFailed || len(afterLate.Nodes) != 0 || afterLate.Rev != timedOut.Rev {
		t.Fatalf("late response mutated timed out batch: rev:%d->%d status:%s nodes:%d", timedOut.Rev, afterLate.Rev, afterLate.Status, len(afterLate.Nodes))
	}

	// Manual retry creates a fresh external attempt and call id; the stale
	// response is still dropped and cannot contaminate the retried attempt.
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic, "retry_of": 1}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", afterLate.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("manual retry status = %d body=%s", genRec.Code, genRec.Body.String())
	}
	retried := splitDecodeBatch(t, genRec, http.StatusAccepted)
	retryAttempt := splitExtAttemptRec(t, env.rec(t, batch.ID), SplitKindEpic, 2)
	if retried.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == attempt.CallID || retryAttempt.Executor != SplitExecutorExternal ||
		!retryAttempt.Deadline.Equal(env.now.Add(SplitLayerTimeout)) {
		t.Fatalf("retry attempt = %+v batch=%s", retryAttempt, retried.Status)
	}
	if err := env.bridge.WriteBack(env.ctx, *job2, splitllm.Result{ProviderStatus: 200, Output: []byte(staleOut)}); err != nil {
		t.Fatalf("stale write-back after retry: %v", err)
	}
	afterRetryDrop := env.rec(t, batch.ID)
	if afterRetryDrop.Status != SplitBatchStatusGenerating || len(afterRetryDrop.Nodes) != 0 || afterRetryDrop.Rev != retried.Rev {
		t.Fatalf("stale response after retry mutated batch: rev:%d->%d status:%s nodes:%d", retried.Rev, afterRetryDrop.Rev, afterRetryDrop.Status, len(afterRetryDrop.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedLate, "ATTEMPT_TIMED_OUT"); got != 2 {
		t.Fatalf("late drop audits after retry = %d, want 2", got)
	}

	job3 := env.claim(t)
	if job3.CallID != retryAttempt.CallID || job3.Attempt != 2 || job3.AttemptRev != 1 {
		t.Fatalf("claimed retry job = %+v, want call %s", job3, retryAttempt.CallID)
	}
	retryInvoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Retried External Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	retryWorker := env.newBridgeWorker(retryInvoker)
	if err := retryWorker.Process(env.ctx, *job3); err != nil {
		t.Fatalf("process manual retry: %v", err)
	}
	recovered := env.rec(t, batch.ID)
	if recovered.Status != SplitBatchStatusReview || len(recovered.Nodes) != 1 ||
		splitExtAttemptRec(t, recovered, SplitKindEpic, 2).Status != SplitAttemptStatusSucceeded || retryInvoker.count() != 1 {
		t.Fatalf("after retry success = batch:%s nodes:%d invoker:%d", recovered.Status, len(recovered.Nodes), retryInvoker.count())
	}
}

func TestSplitExternalBridgeMemoryCancelInFlightAndManualRetry(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "external cancel in flight", 1)
	job := env.claim(t)
	if err := env.bridge.BeginCall(env.ctx, job); err != nil {
		t.Fatalf("BeginCall: %v", err)
	}
	running := env.rec(t, batch.ID)
	firstCallID := splitExtAttemptRec(t, running, SplitKindEpic, 1).CallID
	cancelRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/cancel", humanP(env.memberA), "{}",
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", running.Rev)))
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("cancel status = %d body=%s", cancelRec.Code, cancelRec.Body.String())
	}
	cancelled := env.rec(t, batch.ID)
	cancelledAttempt := splitExtAttemptRec(t, cancelled, SplitKindEpic, 1)
	if cancelled.Status != SplitBatchStatusReview || cancelledAttempt.Status != SplitAttemptStatusCancelled {
		t.Fatalf("cancelled state = batch:%s attempt:%+v", cancelled.Status, cancelledAttempt)
	}

	// The already-sent request cannot be recalled; its late response is
	// audited as a dropped cancelled result and mutates nothing.
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Cancelled In-flight Epic"),
	})
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("late cancelled write-back: %v", err)
	}
	afterDrop := env.rec(t, batch.ID)
	if afterDrop.Rev != cancelled.Rev || afterDrop.Status != SplitBatchStatusReview || len(afterDrop.Nodes) != 0 {
		t.Fatalf("cancelled late response mutated batch: rev:%d->%d status:%s nodes:%d", cancelled.Rev, afterDrop.Rev, afterDrop.Status, len(afterDrop.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedCancelled, "ATTEMPT_CANCELLED"); got != 1 {
		t.Fatalf("cancelled drop audits = %d, want 1", got)
	}

	retryInvoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Retried After Cancel Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}

	// Switching binding after the request was already claimed/sent is refused:
	// a cancelled dispatched attempt is neither unexecuted nor failed.
	beforeSwitch := env.rec(t, batch.ID)
	extJobsBefore, localJobsBefore, pendingBefore := splitExtJobCounts(env.store)
	_, jobStatusBefore, jobTriesBefore, jobFoundBefore := splitExtJobState(env.store, job.ID)
	switchRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step": SplitKindEpic,
			"binding": map[string]any{
				"profile_id": "p2",
				"agent_id":   env.agent2,
				"generation": 3,
			},
		}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", beforeSwitch.Rev)))
	if e := assertError(t, switchRec, http.StatusConflict, CodeRevConflict); e.Field != "binding" {
		t.Fatalf("switch after dispatched cancel field = %q, want binding", e.Field)
	}
	afterSwitch := env.rec(t, batch.ID)
	if afterSwitch.Rev != beforeSwitch.Rev || len(afterSwitch.Attempts) != len(beforeSwitch.Attempts) {
		t.Fatalf("switch after dispatched cancel mutated batch rev:%d->%d attempts:%d->%d",
			beforeSwitch.Rev, afterSwitch.Rev, len(beforeSwitch.Attempts), len(afterSwitch.Attempts))
	}
	switchedAttempt := splitExtAttemptRec(t, afterSwitch, SplitKindEpic, 1)
	firstAttempt := splitExtAttemptRec(t, beforeSwitch, SplitKindEpic, 1)
	if switchedAttempt.ID != firstAttempt.ID || switchedAttempt.CallID != firstAttempt.CallID ||
		switchedAttempt.Status != SplitAttemptStatusCancelled || switchedAttempt.ProfileID != "p1" ||
		switchedAttempt.AgentID != env.agent1 || switchedAttempt.Generation != 3 {
		t.Fatalf("switch after dispatched cancel changed attempt: %+v", switchedAttempt)
	}
	if step := afterSwitch.Steps[0]; step.ProfileID == nil || *step.ProfileID != "p1" ||
		step.AgentID == nil || *step.AgentID != env.agent1 || step.Generation != 3 {
		t.Fatalf("switch after dispatched cancel changed step binding: %+v", step)
	}
	if gotExt, gotLocal, gotPending := splitExtJobCounts(env.store); gotExt != extJobsBefore || gotLocal != localJobsBefore || gotPending != pendingBefore {
		t.Fatalf("switch after dispatched cancel changed outbox: ext %d->%d local %d->%d pending %d->%d",
			extJobsBefore, gotExt, localJobsBefore, gotLocal, pendingBefore, gotPending)
	}
	if _, gotStatus, gotTries, gotFound := splitExtJobState(env.store, job.ID); gotStatus != jobStatusBefore || gotTries != jobTriesBefore || gotFound != jobFoundBefore {
		t.Fatalf("switch after dispatched cancel changed job state: %s/%d/%v -> %s/%d/%v",
			jobStatusBefore, jobTriesBefore, jobFoundBefore, gotStatus, gotTries, gotFound)
	}
	if retryInvoker.count() != 0 {
		t.Fatalf("switch after dispatched cancel invoked provider %d times", retryInvoker.count())
	}

	// A manual retry after cancellation starts a fresh attempt and call id.
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", afterDrop.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("retry after cancel status = %d body=%s", genRec.Code, genRec.Body.String())
	}
	retried := splitDecodeBatch(t, genRec, http.StatusAccepted)
	retryAttempt := splitExtAttemptRec(t, env.rec(t, batch.ID), SplitKindEpic, 2)
	if retried.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == firstCallID || retryAttempt.Executor != SplitExecutorExternal {
		t.Fatalf("retry after cancel attempt = %+v batch=%s", retryAttempt, retried.Status)
	}

	// The old response stays dropped after the retry.
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("old response after retry: %v", err)
	}
	afterRetryDrop := env.rec(t, batch.ID)
	if afterRetryDrop.Rev != retried.Rev || afterRetryDrop.Status != SplitBatchStatusGenerating || len(afterRetryDrop.Nodes) != 0 {
		t.Fatalf("old response mutated retry batch: rev:%d->%d status:%s nodes:%d", retried.Rev, afterRetryDrop.Rev, afterRetryDrop.Status, len(afterRetryDrop.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedCancelled, "ATTEMPT_CANCELLED"); got != 2 {
		t.Fatalf("cancelled drop audits after retry = %d, want 2", got)
	}

	// The retried job succeeds.
	job2 := env.claim(t)
	if job2.CallID != retryAttempt.CallID || job2.ID == job.ID {
		t.Fatalf("claimed retry job = %+v, want call %s", job2, retryAttempt.CallID)
	}
	worker := env.newBridgeWorker(retryInvoker)
	if err := worker.Process(env.ctx, *job2); err != nil {
		t.Fatalf("process retry after cancel: %v", err)
	}
	final := env.rec(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 1 || retryInvoker.count() != 1 {
		t.Fatalf("after retry cancel success = batch:%s nodes:%d invoker:%d", final.Status, len(final.Nodes), retryInvoker.count())
	}

	// Once the abandoned outbox lease expires, its cancelled attempt is
	// completed without invoking the provider.
	env.advance(61 * time.Second)
	orphan := env.claim(t)
	if orphan.CallID != firstCallID || orphan.ID != job.ID {
		t.Fatalf("orphan claim = %+v, want old call %s", orphan, firstCallID)
	}
	if err := env.bridge.BeginCall(env.ctx, orphan); !errors.Is(err, splitllm.ErrCallNotActive) {
		t.Fatalf("orphan BeginCall = %v, want ErrCallNotActive", err)
	}
	if err := env.bridge.Ack(env.ctx, *orphan, splitllm.ErrCallNotActive); err != nil {
		t.Fatalf("orphan Ack: %v", err)
	}
	if retryInvoker.count() != 1 {
		t.Fatalf("provider calls after orphan claim = %d, want still 1", retryInvoker.count())
	}
	if _, status, tries, found := splitExtJobState(env.store, job.ID); !found || status != "sent" || tries != 2 {
		t.Fatalf("orphan outbox state = status:%s tries:%d found:%v, want sent/2", status, tries, found)
	}

	// A genuinely failed layer remains switchable to another legal binding.
	failedBatch := env.createLayered(t, "external failed binding switch", 1)
	failJob := env.claim(t)
	failInvoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"schema":"split.v1","step":"epic","items":[`), UsageKnown: true, CostMicros: 1}, nil
	}}
	if err := env.newBridgeWorker(failInvoker).Process(env.ctx, *failJob); err != nil {
		t.Fatalf("process failed layer: %v", err)
	}
	failedRec := env.rec(t, failedBatch.ID)
	failedAttempt := splitExtAttemptRec(t, failedRec, SplitKindEpic, 1)
	if failedRec.Status != SplitBatchStatusFailed || failedAttempt.Status != SplitAttemptStatusFailed ||
		failedAttempt.ErrorCode != SplitAttemptErrorInvalidOutput {
		t.Fatalf("failed layer state = batch:%s attempt:%+v", failedRec.Status, failedAttempt)
	}
	switchRec = env.do(http.MethodPost, splitBatchPath(failedBatch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{
			"step":     SplitKindEpic,
			"retry_of": 1,
			"binding": map[string]any{
				"profile_id": "p2",
				"agent_id":   env.agent2,
				"generation": 3,
			},
		}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", failedRec.Rev)))
	if switchRec.Code != http.StatusAccepted {
		t.Fatalf("failed layer binding switch status = %d body=%s", switchRec.Code, switchRec.Body.String())
	}
	switchedFailed := splitDecodeBatch(t, switchRec, http.StatusAccepted)
	switchedFailedAttempt := splitExtAttemptRec(t, env.rec(t, failedBatch.ID), SplitKindEpic, 2)
	if switchedFailed.Status != SplitBatchStatusGenerating || switchedFailedAttempt.Status != SplitAttemptStatusPending ||
		switchedFailedAttempt.ProfileID != "p2" || switchedFailedAttempt.AgentID != env.agent2 ||
		switchedFailedAttempt.Generation != 3 || switchedFailedAttempt.CallID == "" ||
		switchedFailedAttempt.CallID == failedAttempt.CallID {
		t.Fatalf("failed layer binding switch = batch:%s attempt:%+v", switchedFailed.Status, switchedFailedAttempt)
	}
}

func TestSplitExternalBridgeMemoryMismatchDropsAuditOnly(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "external mismatch drops", 1)
	job := env.claim(t)
	if err := env.bridge.BeginCall(env.ctx, job); err != nil {
		t.Fatalf("BeginCall: %v", err)
	}
	if job.AttemptRev != 2 || job.Deadline.IsZero() || !job.Deadline.After(env.now) {
		t.Fatalf("running job = %+v", job)
	}
	validOutput := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Valid After Drops"),
	})
	before := env.rec(t, batch.ID)
	beforeAudit := len(env.audit.Records())

	cases := []struct {
		name        string
		mutate      func(*SplitExternalLayerResultInput)
		disposition string
		code        string
	}{
		{"attempt id mismatch", func(in *SplitExternalLayerResultInput) { in.AttemptID = uuid.NewString() }, SplitLayerDispositionDroppedMismatch, "IDENTITY_MISMATCH"},
		{"call id mismatch", func(in *SplitExternalLayerResultInput) { in.CallID = uuid.NewString() }, SplitLayerDispositionDroppedMismatch, "IDENTITY_MISMATCH"},
		{"step mismatch", func(in *SplitExternalLayerResultInput) { in.Step = SplitKindStory }, SplitLayerDispositionDroppedMismatch, "ATTEMPT_NOT_FOUND"},
		{"attempt number mismatch", func(in *SplitExternalLayerResultInput) { in.Attempt = 2 }, SplitLayerDispositionDroppedMismatch, "ATTEMPT_NOT_FOUND"},
		{"rev mismatch", func(in *SplitExternalLayerResultInput) { in.AttemptRev = 1 }, SplitLayerDispositionDroppedMismatch, "REV_MISMATCH"},
		{"generation mismatch", func(in *SplitExternalLayerResultInput) { in.Generation = 4 }, SplitLayerDispositionDroppedMismatch, "GENERATION_MISMATCH"},
		{"policy rev mismatch", func(in *SplitExternalLayerResultInput) { in.PolicyRev = 3 }, SplitLayerDispositionDroppedMismatch, "POLICY_REV_MISMATCH"},
	}
	for _, tc := range cases {
		beforeDropAudits := splitExtAuditDrops(env.audit.Records(), batch.ID, tc.disposition, tc.code)
		in := splitExtResultInput(job, "succeeded", validOutput, "", env.now)
		tc.mutate(&in)
		res, err := env.sched.ApplyExternalLayerResult(env.ctx, in)
		if err != nil {
			t.Fatalf("%s: unexpected error %+v", tc.name, err)
		}
		if res.Disposition != tc.disposition || res.Code != tc.code {
			t.Fatalf("%s: result = %+v, want %s/%s", tc.name, res, tc.disposition, tc.code)
		}
		after := env.rec(t, batch.ID)
		if after.Rev != before.Rev || after.Status != SplitBatchStatusGenerating || len(after.Nodes) != 0 {
			t.Fatalf("%s: mutated batch rev:%d->%d status:%s nodes:%d", tc.name, before.Rev, after.Rev, after.Status, len(after.Nodes))
		}
		if got := splitExtAttemptRec(t, after, SplitKindEpic, 1); got.Status != SplitAttemptStatusRunning || got.Rev != before.Attempts[0].Rev {
			t.Fatalf("%s: mutated attempt %+v", tc.name, got)
		}
		if got := splitExtAuditDrops(env.audit.Records(), batch.ID, tc.disposition, tc.code); got != beforeDropAudits+1 {
			t.Fatalf("%s: drop audit count = %d, want %d", tc.name, got, beforeDropAudits+1)
		}
	}
	if len(env.audit.Records()) <= beforeAudit {
		t.Fatal("mismatch drops produced no audit records")
	}

	// A wrong tenant cannot locate the batch: it errors without mutation.
	wrong := splitExtResultInput(job, "succeeded", validOutput, "", env.now)
	wrong.TenantID = testUUID(t, 49999)
	if _, err := env.sched.ApplyExternalLayerResult(env.ctx, wrong); err == nil {
		t.Fatal("wrong tenant result unexpectedly succeeded")
	}
	if after := env.rec(t, batch.ID); after.Rev != before.Rev || len(after.Nodes) != 0 {
		t.Fatalf("wrong tenant mutated batch: rev:%d nodes:%d", after.Rev, len(after.Nodes))
	}

	// A transient write-back rejection drops with audit and leaves the running
	// attempt untouched so the same unmodified attempt can apply once it clears.
	env.bridge.RevalidateWriteBack = func(context.Context, SplitExternalCallFacts) *Error {
		return newError(http.StatusServiceUnavailable, "SPLIT_LLM_UNAVAILABLE", "write-back temporarily unavailable", "executor")
	}
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("temporarily rejected write-back: %v", err)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedMismatch, "SPLIT_LLM_UNAVAILABLE"); got != 1 {
		t.Fatalf("transient drop audits = %d, want 1", got)
	}
	afterDenied := env.rec(t, batch.ID)
	if afterDenied.Rev != before.Rev || len(afterDenied.Nodes) != 0 ||
		splitExtAttemptRec(t, afterDenied, SplitKindEpic, 1).Status != SplitAttemptStatusRunning {
		t.Fatalf("transient rejection mutated batch/attempt: %+v", afterDenied)
	}

	// Clearing the transient rejection lets the same unmodified attempt apply
	// exactly once; a duplicate replay is audited as already terminal.
	env.bridge.RevalidateWriteBack = nil
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("valid write-back after drops: %v", err)
	}
	applied := env.rec(t, batch.ID)
	if applied.Status != SplitBatchStatusReview || len(applied.Nodes) != 1 {
		t.Fatalf("applied state = status:%s nodes:%d", applied.Status, len(applied.Nodes))
	}
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("duplicate write-back: %v", err)
	}
	afterDup := env.rec(t, batch.ID)
	if afterDup.Rev != applied.Rev || len(afterDup.Nodes) != 1 {
		t.Fatalf("duplicate write-back mutated batch: rev:%d->%d nodes:%d", applied.Rev, afterDup.Rev, len(afterDup.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
		t.Fatalf("duplicate drop audits = %d, want 1", got)
	}
}

func TestSplitExternalBridgeMemoryInvalidOutputTimeoutAndExpiredResult(t *testing.T) {
	t.Run("invalid provider output fails attempt once", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external invalid output", 1)
		job := env.claim(t)
		if err := env.bridge.BeginCall(env.ctx, job); err != nil {
			t.Fatalf("BeginCall: %v", err)
		}
		bad := `{"schema":"wrong","step":"epic","items":[]}`
		if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(bad)}); err != nil {
			t.Fatalf("invalid output write-back: %v", err)
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorInvalidOutput || len(rec.Nodes) != 0 {
			t.Fatalf("invalid output state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
		}
		beforeDup := rec.Rev
		if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(bad)}); err != nil {
			t.Fatalf("duplicate invalid output write-back: %v", err)
		}
		afterDup := env.rec(t, batch.ID)
		if afterDup.Rev != beforeDup || len(afterDup.Nodes) != 0 {
			t.Fatalf("duplicate invalid output mutated batch: rev:%d->%d nodes:%d", beforeDup, afterDup.Rev, len(afterDup.Nodes))
		}
		if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
			t.Fatalf("duplicate invalid output drop audits = %d, want 1", got)
		}
	})

	t.Run("provider timeout result fails attempt", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external provider timeout", 1)
		job := env.claim(t)
		if err := env.bridge.BeginCall(env.ctx, job); err != nil {
			t.Fatalf("BeginCall: %v", err)
		}
		if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 504, ErrorCode: "AGENT_TIMEOUT"}); err != nil {
			t.Fatalf("timeout result write-back: %v", err)
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 {
			t.Fatalf("provider timeout state = batch:%s attempt:%+v", rec.Status, attempt)
		}
	})

	t.Run("expired running result times out inside result transaction", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external expired result", 1)
		job := env.claim(t)
		if err := env.bridge.BeginCall(env.ctx, job); err != nil {
			t.Fatalf("BeginCall: %v", err)
		}
		env.advance(SplitLayerTimeout + time.Second)
		out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Expired Epic"),
		})
		in := splitExtResultInput(job, "succeeded", out, "", env.now)
		res, err := env.sched.ApplyExternalLayerResult(env.ctx, in)
		if err != nil || res.Disposition != SplitLayerDispositionDroppedLate || res.Code != SplitAttemptErrorTimeout {
			t.Fatalf("expired result = %+v err=%+v", res, err)
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 {
			t.Fatalf("expired result state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
		}
		if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
			t.Fatal("expired result timeout audit missing")
		}
		if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedLate, "ATTEMPT_TIMED_OUT"); got != 0 {
			t.Fatalf("expired result produced late drop audit before timeout: %d", got)
		}
	})

	t.Run("BeginCall after deadline times out without send", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external begin expired", 1)
		job := env.claim(t)
		env.advance(SplitLayerTimeout + time.Second)
		if err := env.bridge.BeginCall(env.ctx, job); !errors.Is(err, splitllm.ErrDeadline) {
			t.Fatalf("expired BeginCall = %v, want ErrDeadline", err)
		}
		if job.AttemptRev != 1 {
			t.Fatalf("expired BeginCall advanced AttemptRev to %d, want 1", job.AttemptRev)
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 || attempt.CallID != job.CallID {
			t.Fatalf("expired BeginCall state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
		}
		if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
			t.Fatal("expired BeginCall timeout audit missing")
		}
	})
}

func TestSplitExternalBridgeMemoryInvalidatesAttemptOnDenialAndDeadline(t *testing.T) {
	t.Run("send permission revoked while queued invalidates pending attempt", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external queued revocation", 1)
		job := env.claim(t)
		env.policies.Add(Policy{
			ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
			Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
		})
		invoker := &splitExtFakeInvoker{}
		worker := env.newBridgeWorker(invoker)
		if err := worker.Process(env.ctx, *job); !errors.Is(err, splitllm.ErrSendDenied) {
			t.Fatalf("Process = %v, want ErrSendDenied", err)
		}
		if invoker.count() != 0 {
			t.Fatalf("revoked queued call provider invocations = %d, want 0", invoker.count())
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorFailed || len(rec.Nodes) != 0 {
			t.Fatalf("revoked queued state = batch:%s attempt:%+v", rec.Status, attempt)
		}
		if _, status, tries, found := splitExtJobState(env.store, job.ID); !found || status != "sent" || tries != 1 {
			t.Fatalf("revoked queued outbox = status:%s tries:%d found:%v", status, tries, found)
		}
		out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Revoked Late Epic"),
		})
		if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
			t.Fatalf("revoked late write-back: %v", err)
		}
		after := env.rec(t, batch.ID)
		if after.Status != SplitBatchStatusFailed || after.Rev != rec.Rev || len(after.Nodes) != 0 {
			t.Fatalf("revoked late response mutated batch rev:%d->%d status:%s nodes:%d", rec.Rev, after.Rev, after.Status, len(after.Nodes))
		}
	})

	t.Run("permission revoked before writeback invalidates running attempt", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external writeback revocation", 1)
		job := env.claim(t)
		invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
			env.policies.Add(Policy{
				ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
				Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
			})
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "Revoked In-flight Epic"),
			})), UsageKnown: true, CostMicros: 1}, nil
		}}
		worker := env.newBridgeWorker(invoker)
		if err := worker.Process(env.ctx, *job); !errors.Is(err, splitllm.ErrWriteBackDenied) {
			t.Fatalf("Process = %v, want ErrWriteBackDenied", err)
		}
		if invoker.count() != 1 {
			t.Fatalf("provider invocations = %d, want 1", invoker.count())
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorFailed || len(rec.Nodes) != 0 {
			t.Fatalf("writeback revoked state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
		}
		// The old provider response remains dropped and cannot revive it.
		out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Revoked Writeback Epic"),
		})
		if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
			t.Fatalf("revoked writeback late result: %v", err)
		}
		after := env.rec(t, batch.ID)
		if after.Status != SplitBatchStatusFailed || after.Rev != rec.Rev || len(after.Nodes) != 0 {
			t.Fatalf("revoked writeback late response mutated batch rev:%d->%d status:%s nodes:%d", rec.Rev, after.Rev, after.Status, len(after.Nodes))
		}
	})

	t.Run("deadline observed by worker terminates attempt as timeout", func(t *testing.T) {
		env := newSplitExternalBridgeEnv(t)
		batch := env.createLayered(t, "external worker deadline", 1)
		job := env.claim(t)
		env.advance(SplitLayerTimeout + time.Second)
		invoker := &splitExtFakeInvoker{}
		worker := env.newBridgeWorker(invoker)
		if err := worker.Process(env.ctx, *job); !errors.Is(err, splitllm.ErrDeadline) {
			t.Fatalf("Process = %v, want ErrDeadline", err)
		}
		if invoker.count() != 0 {
			t.Fatalf("expired worker provider invocations = %d, want 0", invoker.count())
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 {
			t.Fatalf("worker deadline state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
		}
		if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
			t.Fatal("worker deadline timeout audit missing")
		}
	})
}

func TestSplitExternalBridgeMemoryWriteBackDeadlineBoundary(t *testing.T) {
	cases := []struct {
		name         string
		beforeReview time.Duration
		duringReview time.Duration
	}{
		{"verify review reaches exact deadline", 119 * time.Second, time.Second},
		{"verify review passes deadline by two seconds", 119 * time.Second, 2 * time.Second},
		{"verify review advances 121s from start", 0, SplitLayerTimeout + time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newSplitExternalBridgeEnv(t)
			// Keep the original outbox row leased past the deadline so the
			// manual retry's fresh row is the only claimable job.
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "external deadline boundary "+tc.name, 2)
			job := env.claim(t)
			if err := env.bridge.BeginCall(env.ctx, job); err != nil {
				t.Fatalf("BeginCall: %v", err)
			}
			env.advance(tc.beforeReview)
			env.bridge.RevalidateWriteBack = func(context.Context, SplitExternalCallFacts) *Error {
				env.advance(tc.duringReview)
				return nil
			}
			out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "Crossed Deadline Epic"),
			})
			if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("cross-deadline write-back: %v", err)
			}
			env.bridge.RevalidateWriteBack = nil
			rec := env.rec(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 {
				t.Fatalf("cross-deadline state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
			}
			if splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("cross-deadline result enqueued next layer attempt: %+v", rec.Attempts)
			}
			extJobs, _, extPending := splitExtJobCounts(env.store)
			if extJobs != 1 || extPending != 0 {
				t.Fatalf("cross-deadline outbox = jobs:%d pending:%d, want original only", extJobs, extPending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("cross-deadline timeout audit missing")
			}
			beforeStale := rec.Rev
			if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("stale cross-deadline replay: %v", err)
			}
			afterStale := env.rec(t, batch.ID)
			if afterStale.Rev != beforeStale || afterStale.Status != SplitBatchStatusFailed || len(afterStale.Nodes) != 0 {
				t.Fatalf("stale replay mutated timed out batch rev:%d->%d status:%s nodes:%d", beforeStale, afterStale.Rev, afterStale.Status, len(afterStale.Nodes))
			}

			retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
			retryRec := env.rec(t, batch.ID)
			retryAttempt := splitExtAttemptRec(t, retryRec, SplitKindEpic, 2)
			if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
				retryAttempt.CallID == "" || retryAttempt.CallID == job.CallID ||
				!retryAttempt.Deadline.Equal(env.now.Add(SplitLayerTimeout)) {
				t.Fatalf("manual retry attempt = %+v batch=%s", retryAttempt, retry.Status)
			}
			if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("stale replay after manual retry: %v", err)
			}
			afterRetryStale := env.rec(t, batch.ID)
			if afterRetryStale.Rev != retryRec.Rev || afterRetryStale.Status != SplitBatchStatusGenerating || len(afterRetryStale.Nodes) != 0 {
				t.Fatalf("stale replay after retry mutated batch rev:%d->%d status:%s nodes:%d",
					retryRec.Rev, afterRetryStale.Rev, afterRetryStale.Status, len(afterRetryStale.Nodes))
			}

			job2 := env.claim(t)
			if job2.CallID != retryAttempt.CallID || job2.Attempt != 2 || job2.AttemptRev != 1 {
				t.Fatalf("claimed manual retry job = %+v, want call %s", job2, retryAttempt.CallID)
			}
			invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
				return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
					splitCandidateItem(SplitOrphanSource, "Manual Retry Epic"),
				})), UsageKnown: true, CostMicros: 1}, nil
			}}
			worker := env.newBridgeWorker(invoker)
			if err := worker.Process(env.ctx, *job2); err != nil {
				t.Fatalf("process manual retry: %v", err)
			}
			recovered := env.rec(t, batch.ID)
			if invoker.count() != 1 || recovered.Status != SplitBatchStatusGenerating || len(recovered.Nodes) != 1 ||
				!splitExtHasAttempt(recovered, SplitKindStory, 1) {
				t.Fatalf("manual retry result = batch:%s nodes:%d invoker:%d attempts:%+v",
					recovered.Status, len(recovered.Nodes), invoker.count(), recovered.Attempts)
			}
		})
	}

	for _, lw := range []struct {
		name    string
		advance time.Duration
	}{
		{"reaches exact deadline", SplitLayerTimeout},
		{"crosses deadline", SplitLayerTimeout + time.Second},
	} {
		t.Run("lock wait "+lw.name+" during BeginCall", func(t *testing.T) {
			env := newSplitExternalBridgeEnv(t)
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "external lock wait begin call", 1)
			job := env.claim(t)
			env.store.mu.Lock()
			done := make(chan error, 1)
			go func() { done <- env.bridge.BeginCall(env.ctx, job) }()
			env.advance(lw.advance)
			env.store.mu.Unlock()
			err := <-done
			if !errors.Is(err, splitllm.ErrDeadline) {
				t.Fatalf("lock-wait BeginCall = %v, want ErrDeadline", err)
			}
			if job.AttemptRev != 1 {
				t.Fatalf("lock-wait BeginCall advanced AttemptRev to %d, want 1", job.AttemptRev)
			}
			rec := env.rec(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 ||
				splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("lock-wait BeginCall state = batch:%s attempt:%+v", rec.Status, attempt)
			}
			if extJobs, _, extPending := splitExtJobCounts(env.store); extJobs != 1 || extPending != 0 {
				t.Fatalf("lock-wait BeginCall outbox = jobs:%d pending:%d, want original only", extJobs, extPending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("lock-wait BeginCall timeout audit missing")
			}
		})

		t.Run("lock wait "+lw.name+" during write-back", func(t *testing.T) {
			env := newSplitExternalBridgeEnv(t)
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "external lock wait write-back", 2)
			job := env.claim(t)
			if err := env.bridge.BeginCall(env.ctx, job); err != nil {
				t.Fatalf("BeginCall: %v", err)
			}
			out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "Lock Wait Late Epic"),
			})
			in := splitExtResultInput(job, "succeeded", out, "", time.Time{})
			env.store.mu.Lock()
			done := make(chan *SplitLayerApplyResult, 1)
			errs := make(chan *Error, 1)
			go func() {
				res, err := env.sched.ApplyExternalLayerResult(env.ctx, in)
				done <- res
				errs <- err
			}()
			env.advance(lw.advance)
			env.store.mu.Unlock()
			res, err := <-done, <-errs
			if err != nil || res.Disposition != SplitLayerDispositionDroppedLate || res.Code != SplitAttemptErrorTimeout {
				t.Fatalf("lock-wait write-back = %+v err=%+v", res, err)
			}
			rec := env.rec(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 ||
				splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("lock-wait write-back state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
			}
			if extJobs, _, extPending := splitExtJobCounts(env.store); extJobs != 1 || extPending != 0 {
				t.Fatalf("lock-wait write-back outbox = jobs:%d pending:%d, want original only", extJobs, extPending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("lock-wait write-back timeout audit missing")
			}
		})
	}
}

func splitExtIntPtr(v int) *int { return &v }

func TestSplitExternalBridgeMemoryDefinitiveRevocationCannotReuseOldResult(t *testing.T) {
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "external definitive revocation", 1)
	job := env.claim(t)
	if err := env.bridge.BeginCall(env.ctx, job); err != nil {
		t.Fatalf("BeginCall: %v", err)
	}
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Revoked Old Result Epic"),
	})
	env.bridge.RevalidateWriteBack = func(context.Context, SplitExternalCallFacts) *Error {
		return newError(http.StatusForbidden, CodeDenied, "write-back permission revoked", "batch")
	}
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("definitive revoked write-back: %v", err)
	}
	revoked := env.rec(t, batch.ID)
	attempt := splitExtAttemptRec(t, revoked, SplitKindEpic, 1)
	if revoked.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
		attempt.ErrorCode != SplitAttemptErrorFailed || len(revoked.Nodes) != 0 {
		t.Fatalf("definitive revocation state = batch:%s attempt:%+v nodes:%d", revoked.Status, attempt, len(revoked.Nodes))
	}
	if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerFailed) != 1 {
		t.Fatal("definitive revocation failure audit missing")
	}
	// Permission is restored, but the old provider result must not revive the
	// invalidated attempt.
	env.bridge.RevalidateWriteBack = nil
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("restored permission old result: %v", err)
	}
	afterRestored := env.rec(t, batch.ID)
	if afterRestored.Rev != revoked.Rev || afterRestored.Status != SplitBatchStatusFailed || len(afterRestored.Nodes) != 0 {
		t.Fatalf("restored permission revived old result: rev:%d->%d status:%s nodes:%d",
			revoked.Rev, afterRestored.Rev, afterRestored.Status, len(afterRestored.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
		t.Fatalf("old result after restore drop audits = %d, want 1", got)
	}
	// Only a manual retry starts a fresh attempt and call id.
	retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
	retryAttempt := splitExtAttemptRec(t, env.rec(t, batch.ID), SplitKindEpic, 2)
	if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == job.CallID {
		t.Fatalf("manual retry after revocation = attempt:%+v batch:%s", retryAttempt, retry.Status)
	}
	job2 := env.claim(t)
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Manual Retry After Revocation Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	worker := env.newBridgeWorker(invoker)
	if err := worker.Process(env.ctx, *job2); err != nil {
		t.Fatalf("process manual retry after revocation: %v", err)
	}
	final := env.rec(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 1 || invoker.count() != 1 {
		t.Fatalf("manual retry after revocation result = status:%s nodes:%d invoker:%d", final.Status, len(final.Nodes), invoker.count())
	}
}
