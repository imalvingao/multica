package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newSplitSchedulerPGEnv(t *testing.T, pool *pgxpool.Pool, configure ...func(*SplitDeps)) *splitSchedulerEnv {
	t.Helper()
	start := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	clock := start
	tasks := &splitFakeSchedulerTasks{}
	var sched *SplitScheduler
	var pgStore *PGSplitBatchStore
	env := newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		batches := NewPGSplitBatchStoreWithTx(pool, pool)
		pgStore = batches
		deps.Batches = batches
		deps.Now = func() time.Time { return clock }
		sched = NewSplitScheduler(SplitSchedulerDeps{
			Batches: batches,
			Queue:   NewPGSplitLayerQueue(pool),
			Tasks:   tasks,
			Now:     func() time.Time { return clock },
		})
		deps.Generator = sched
		for _, fn := range configure {
			fn(deps)
		}
	})
	env.svc.Now = func() time.Time { return clock }
	se := &splitSchedulerEnv{splitBatchTestEnv: env, sched: sched, tasks: tasks, clock: &clock, batches: pgStore}
	sched.Audit = env.audit
	env.now = start
	se.addAgentForLayer(t, env.agentA, "PG epic builder")
	se.addAgentForLayer(t, testUUID(t, 99102), "PG story builder")
	se.addAgentForLayer(t, testUUID(t, 99103), "PG issue builder")
	return se
}

func TestPGSplitSchedulerIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)

	t.Run("layered pipeline persists outbox attempts nodes and confirm", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		storyAgent := testUUID(t, 99102)
		issueAgent := testUUID(t, 99103)
		steps := []SplitStep{
			splitAgentStep(SplitKindEpic, env.agentA),
			splitAgentStep(SplitKindStory, storyAgent),
			splitAgentStep(SplitKindIssue, issueAgent),
		}
		created, _ := env.createBatch(t, steps, http.StatusAccepted)
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND stream=$2 AND type=$3 AND source='split' AND (payload->>'step')='epic' AND (payload->>'attempt')::int=1`, env.tenantA, SplitLayerStreamPrefix+created.ID, SplitLayerEventRequested); got != 1 {
			t.Fatalf("requested event rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='pending' AND o.attempt=0`, env.tenantA, SplitLayerStreamPrefix+created.ID, SplitGenerateOutboxDestination); got != 1 {
			t.Fatalf("pending outbox rows = %d, want 1", got)
		}

		epicReq := env.dispatchOne(t)
		if epicReq.Step != SplitKindEpic || epicReq.Attempt != 1 {
			t.Fatalf("epic dispatch request = %+v", epicReq)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND (e.payload->>'step')='epic' AND o.status='sent' AND o.attempt=1`, env.tenantA, SplitLayerStreamPrefix+created.ID); got != 1 {
			t.Fatalf("sent epic outbox rows = %d, want 1", got)
		}
		before := env.getBatch(t, created.ID)
		if len(before.Attempts) != 1 || before.Attempts[0].Status != SplitAttemptStatusRunning || before.Attempts[0].TaskID == "" || before.Attempts[0].RunID == "" {
			t.Fatalf("running epic attempt = %+v", before.Attempts)
		}

		epicOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Epic One"),
			splitCandidateItem(SplitOrphanSource, "PG Epic Two"),
		})
		saved, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || saved.Disposition != SplitLayerDispositionSaved || saved.NextStep != SplitKindStory || saved.LayerNodes != 2 {
			t.Fatalf("epic result = %+v err=%+v", saved, aerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='epic' AND attempt=1 AND status='succeeded' AND output_hash IS NOT NULL`, created.ID); got != 1 {
			t.Fatalf("succeeded epic attempt rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid AND kind='epic'`, created.ID); got != 2 {
			t.Fatalf("epic node rows = %d, want 2", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND (e.payload->>'step')='story' AND o.status='pending'`, env.tenantA, SplitLayerStreamPrefix+created.ID); got != 1 {
			t.Fatalf("pending story outbox rows = %d, want 1", got)
		}

		storyReq := env.dispatchOne(t)
		if storyReq.Step != SplitKindStory || storyReq.AgentID != storyAgent {
			t.Fatalf("story dispatch request = %+v", storyReq)
		}
		storyOut := splitCandidateJSON(t, SplitKindStory, []map[string]any{
			splitCandidateItem("e1", "PG Story One"),
			splitCandidateItem("e1", "PG Story Two"),
			splitCandidateItem("e2", "PG Story Three"),
		})
		if res, err := env.applyOutput(t, created.ID, SplitKindStory, 1, "succeeded", storyOut, "", false); err != nil || res.Disposition != SplitLayerDispositionSaved || res.NextStep != SplitKindIssue {
			t.Fatalf("story result = %+v err=%+v", res, err)
		}

		issueReq := env.dispatchOne(t)
		if issueReq.Step != SplitKindIssue || issueReq.AgentID != issueAgent {
			t.Fatalf("issue dispatch request = %+v", issueReq)
		}
		issueOut := splitCandidateJSON(t, SplitKindIssue, []map[string]any{
			splitCandidateItem("s1", "PG Issue One"),
			splitCandidateItem("s2", "PG Issue Two"),
			splitCandidateItem("s3", "PG Issue Three"),
		})
		finalRes, aerr := env.applyOutput(t, created.ID, SplitKindIssue, 1, "succeeded", issueOut, "", false)
		if aerr != nil || finalRes.Disposition != SplitLayerDispositionSaved || finalRes.NextStep != "" {
			t.Fatalf("issue result = %+v err=%+v", finalRes, aerr)
		}

		final := env.getBatch(t, created.ID)
		if final.Status != SplitBatchStatusReview || len(final.Nodes) != 8 {
			t.Fatalf("PG batch after layered generation = status:%s nodes:%d", final.Status, len(final.Nodes))
		}
		if env.writerCalls() != 0 {
			t.Fatalf("PG layered generation wrote business objects before confirm")
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='sent'`, env.tenantA, SplitLayerStreamPrefix+created.ID); got != 3 {
			t.Fatalf("sent layer outbox rows = %d, want 3", got)
		}

		finalBatch := final.Contract()
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), finalBatch, uuid.NewString(), finalBatch.TreeHash, finalBatch.SnapshotHash, finalBatch.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 8 || env.writerCalls() != 8 {
			t.Fatalf("PG confirm = status:%s results:%d writerCalls:%d", committed.Status, len(committed.Result), env.writerCalls())
		}
	})

	t.Run("timeout sweep and late result audit persist without nodes", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.dispatchOne(t)
		env.advance(SplitLayerTimeout + time.Second)
		expired, eerr := env.sched.ExpireLayers(context.Background(), 10)
		if eerr != nil || expired != 1 {
			t.Fatalf("expire layers = %d err=%+v", expired, eerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, created.ID); got != 1 {
			t.Fatalf("failed batch row = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='epic' AND attempt=1 AND status='failed' AND error_code=$2`, created.ID, SplitAttemptErrorTimeout); got != 1 {
			t.Fatalf("timed out attempt rows = %d, want 1", got)
		}
		lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late PG Epic")})
		late, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
		if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
			t.Fatalf("late result = %+v err=%+v", late, aerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, created.ID); got != 0 {
			t.Fatalf("late result node rows = %d, want 0", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, created.ID); got != 1 {
			t.Fatalf("failed batch row after late result = %d, want 1", got)
		}
	})

	t.Run("expired pending job times out before dispatch after downtime", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.advance(SplitLayerTimeout + time.Second)
		n, derr := env.sched.DispatchPending(context.Background(), 10)
		if derr != nil || n != 0 {
			t.Fatalf("expired PG dispatch = %d err=%+v, want 0", n, derr)
		}
		if calls := env.tasks.Calls(); len(calls) != 0 {
			t.Fatalf("expired PG job dispatched tasks: %+v", calls)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, created.ID); got != 1 {
			t.Fatalf("failed batch rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='epic' AND attempt=1 AND status='failed' AND error_code=$2`, created.ID, SplitAttemptErrorTimeout); got != 1 {
			t.Fatalf("timed out attempt rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='sent'`, env.tenantA, SplitLayerStreamPrefix+created.ID); got != 1 {
			t.Fatalf("sent outbox rows = %d, want 1", got)
		}
		lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late After Downtime Epic")})
		late, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
		if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
			t.Fatalf("late PG result = %+v err=%+v", late, aerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, created.ID); got != 0 {
			t.Fatalf("late PG result node rows = %d, want 0", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, created.ID); got != 1 {
			t.Fatalf("failed batch rows after late result = %d, want 1", got)
		}
	})

	t.Run("transient retry enqueues a second durable job with prior nodes preserved", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		storyAgent := testUUID(t, 99102)
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitAgentStep(SplitKindStory, storyAgent)}
		req, _ := env.eligibleRequirement("PG retry source", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusCreated)
		nodes := []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Reviewed PG Epic")}
		review := splitDecodeBatch(t, env.putTree(t, created, uuid.NewString(), nodes, steps, false), http.StatusOK)
		batch := splitDecodeBatch(t, env.do(http.MethodPost, splitBatchPath(created.ID)+"/generate", humanP(env.memberA), jsonBody(map[string]any{"step": SplitKindStory}), writeHeaders(uuid.NewString(), fmt.Sprintf("%d", review.Rev))), http.StatusAccepted)
		if review.Rev != 2 || batch.Status != SplitBatchStatusGenerating {
			t.Fatalf("generated PG batch = %+v", batch)
		}
		env.dispatchOne(t)
		failed, aerr := env.applyOutput(t, batch.ID, SplitKindStory, 1, "failed", "", "agent_error.provider_network", true)
		if aerr != nil || failed.Disposition != SplitLayerDispositionRetried || failed.NextStep != SplitKindStory {
			t.Fatalf("transient failure = %+v err=%+v", failed, aerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='story' AND status='pending' AND attempt=2`, batch.ID); got != 1 {
			t.Fatalf("pending retry attempt rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='e1'`, batch.ID); got != 1 {
			t.Fatalf("reviewed node rows after retry = %d, want 1", got)
		}
		var status string
		var payloadRaw []byte
		if err := pool.QueryRow(ctx, `SELECT o.status, e.payload FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND (e.payload->>'step')='story' AND (e.payload->>'attempt')::int=2`, env.tenantA, SplitLayerStreamPrefix+batch.ID).Scan(&status, &payloadRaw); err != nil {
			t.Fatalf("load retry outbox row: %v", err)
		}
		if status != "pending" {
			t.Fatalf("retry outbox status = %s, want pending", status)
		}
		var payload map[string]any
		if err := json.Unmarshal(payloadRaw, &payload); err != nil || payload["agent_id"] != storyAgent {
			t.Fatalf("retry event payload agent = %v err=%v", payload["agent_id"], err)
		}
		retryReq := env.dispatchOne(t)
		if retryReq.Step != SplitKindStory || retryReq.Attempt != 2 || retryReq.AgentID != storyAgent {
			t.Fatalf("retry dispatch request = %+v", retryReq)
		}
		retryOut := splitCandidateJSON(t, SplitKindStory, []map[string]any{splitCandidateItem("e1", "PG Story After Retry")})
		if res, err := env.applyOutput(t, batch.ID, SplitKindStory, 2, "succeeded", retryOut, "", false); err != nil || res.Disposition != SplitLayerDispositionSaved {
			t.Fatalf("retry success = %+v err=%+v", res, err)
		}
		final := env.getBatch(t, batch.ID)
		if final.Status != SplitBatchStatusReview || len(final.Nodes) != 2 || final.Nodes[0].Fields.Title != "Reviewed PG Epic" {
			t.Fatalf("final PG retry batch = status:%s nodes:%+v", final.Status, final.Nodes)
		}
		if env.writerCalls() != 0 {
			t.Fatalf("PG retry flow wrote business objects before confirm")
		}
	})

	t.Run("dispatch authorization clock advance times out before task creation", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		first, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		second, _ := env.createBatchTitled(t, "PG layered split source late job", []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		env.advance(SplitLayerTimeout - time.Second)
		authorizes := 0
		env.sched.AuthorizeDispatch = func(context.Context, SplitLayerJob) *Error {
			authorizes++
			env.advance(2 * time.Second)
			return nil
		}
		n, derr := env.sched.DispatchPending(context.Background(), 10)
		if derr != nil || n != 0 {
			t.Fatalf("PG authorization clock dispatch = %d err=%+v, want 0", n, derr)
		}
		if authorizes != 1 {
			t.Fatalf("PG authorization calls = %d, want 1; expired second job must not authorize", authorizes)
		}
		if calls := env.tasks.Calls(); len(calls) != 0 {
			t.Fatalf("PG expired authorization dispatched tasks: %+v", calls)
		}
		for _, created := range []SplitBatch{first, second} {
			if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, created.ID); got != 1 {
				t.Fatalf("PG batch %s status rows = %d, want failed", created.ID, got)
			}
			if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='epic' AND attempt=1 AND status='failed' AND error_code=$2`, created.ID, SplitAttemptErrorTimeout); got != 1 {
				t.Fatalf("PG batch %s timed out attempt rows = %d, want 1", created.ID, got)
			}
			if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, created.ID); got != 0 {
				t.Fatalf("PG batch %s node rows = %d, want 0", created.ID, got)
			}
			if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='sent'`, env.tenantA, SplitLayerStreamPrefix+created.ID); got != 1 {
				t.Fatalf("PG batch %s sent outbox rows = %d, want 1", created.ID, got)
			}
		}
		lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Late After Authorization Epic")})
		late, aerr := env.applyOutput(t, second.ID, SplitKindEpic, 1, "succeeded", lateOut, "", false)
		if aerr != nil || late.Disposition != SplitLayerDispositionDroppedLate {
			t.Fatalf("late PG authorization result = %+v err=%+v", late, aerr)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, second.ID); got != 0 {
			t.Fatalf("late PG authorization node rows = %d, want 0", got)
		}
		if env.writerCalls() != 0 {
			t.Fatalf("PG authorization clock flow wrote business objects")
		}
	})
}

// splitPGLinkingTasks emulates the SQL linking contract of
// service.EnqueueSplitCandidateTask: it binds the attempt row to a new
// task/run id only when the attempt is still unbound and active. It lets the
// PG tests reproduce the crash window between task commit and outbox sent.
type splitPGLinkingTasks struct {
	pool             *pgxpool.Pool
	mu               sync.Mutex
	bound            []string
	dispatchCalls    int
	bindThenConflict bool
}

func (f *splitPGLinkingTasks) DispatchSplitCandidateTask(ctx context.Context, req SplitCandidateTaskRequest) (SplitGenerationStart, *Error) {
	f.mu.Lock()
	f.dispatchCalls++
	conflict := f.bindThenConflict
	f.mu.Unlock()
	taskID := uuid.NewString()
	tag, err := f.pool.Exec(ctx, `UPDATE collab.split_attempt
		SET task_id = $1::uuid, run_id = $1::uuid, rev = rev + 1, updated_at = now()
		WHERE id = $2::uuid AND tenant_id = $3::uuid AND batch_id = $4::uuid
		  AND step = $5 AND attempt = $6 AND task_id IS NULL AND status IN ('pending', 'running')`,
		taskID, req.AttemptID, req.TenantID, req.BatchID, req.Step, req.Attempt)
	if err != nil {
		return SplitGenerationStart{}, ErrInternal()
	}
	if tag.RowsAffected() != 1 {
		return SplitGenerationStart{}, newError(http.StatusConflict, CodeRevConflict, "split attempt is no longer linkable", "")
	}
	f.mu.Lock()
	f.bound = append(f.bound, taskID)
	f.mu.Unlock()
	if conflict {
		return SplitGenerationStart{}, newError(http.StatusConflict, CodeRevConflict, "split attempt is no longer linkable", "")
	}
	return SplitGenerationStart{TaskID: taskID, RunID: taskID}, nil
}

func (f *splitPGLinkingTasks) Bound() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.bound...)
}

func (f *splitPGLinkingTasks) setBindThenConflict(v bool) {
	f.mu.Lock()
	f.bindThenConflict = v
	f.mu.Unlock()
}

func splitPGOutboxState(t *testing.T, pool *pgxpool.Pool, ctx context.Context, jobID string) (status string, attempt int) {
	t.Helper()
	if err := pool.QueryRow(ctx, `SELECT status, attempt FROM collab.outbox WHERE id=$1::uuid AND destination=$2`, jobID, SplitGenerateOutboxDestination).Scan(&status, &attempt); err != nil {
		t.Fatalf("load outbox state: %v", err)
	}
	return status, attempt
}

func TestPGSplitSchedulerLeaseRecoveryIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)

	t.Run("lease redelivery recovers bound task without duplicate task or duplicate result", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		pgTasks := &splitPGLinkingTasks{pool: pool}
		env.sched.Tasks = pgTasks
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)

		n, derr := env.sched.DispatchPending(ctx, 10)
		if derr != nil || n != 1 {
			t.Fatalf("first dispatch = %d err=%+v", n, derr)
		}
		if got := pgTasks.Bound(); len(got) != 1 {
			t.Fatalf("first dispatch bound tasks = %v, want 1", got)
		}
		first := env.getBatch(t, created.ID)
		attempt := first.Attempts[0]
		if attempt.TaskID == "" || attempt.RunID == "" || attempt.Status != SplitAttemptStatusRunning {
			t.Fatalf("first attempt = %+v", attempt)
		}
		// Simulate a crash after task/run commit but before outbox was marked
		// sent: the outbox is still leased (expired) and the attempt row is
		// pending with task_id/run_id already bound.
		if _, err := pool.Exec(ctx, `UPDATE collab.outbox o
			SET status='leased', lease=$1, attempt=1, rev=o.rev+1
			FROM collab.event e
			WHERE e.id=o.event_id AND e.tenant_id=$2::uuid AND e.stream=$3`,
			env.clock.Add(-time.Second), env.tenantA, SplitLayerStreamPrefix+created.ID); err != nil {
			t.Fatalf("reset outbox for redelivery: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE collab.split_attempt SET status='pending', updated_at=now() WHERE batch_id=$1::uuid AND step='epic' AND attempt=1`, created.ID); err != nil {
			t.Fatalf("reset attempt pending: %v", err)
		}
		var outboxID string
		if err := pool.QueryRow(ctx, `SELECT o.id::text FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
			WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND e.payload->>'step'='epic' AND (e.payload->>'attempt')::int=1`,
			env.tenantA, SplitLayerStreamPrefix+created.ID).Scan(&outboxID); err != nil {
			t.Fatalf("load outbox id: %v", err)
		}

		n, derr = env.sched.DispatchPending(ctx, 10)
		if derr != nil || n != 0 {
			t.Fatalf("redelivery dispatch = %d err=%+v, want 0 new task dispatches", n, derr)
		}
		if got := pgTasks.Bound(); len(got) != 1 || got[0] != attempt.TaskID {
			t.Fatalf("redelivery bound tasks = %v, want only %s", got, attempt.TaskID)
		}
		if status, tries := splitPGOutboxState(t, pool, ctx, outboxID); status != "sent" || tries != 2 {
			t.Fatalf("outbox after redelivery = status:%s attempt:%d, want sent/2", status, tries)
		}
		after := env.getBatch(t, created.ID)
		if after.Status != SplitBatchStatusGenerating || after.Attempts[0].Status != SplitAttemptStatusRunning ||
			after.Attempts[0].TaskID != attempt.TaskID || len(after.Attempts) != 1 {
			t.Fatalf("batch after redelivery = status:%s attempts:%+v", after.Status, after.Attempts)
		}

		epicOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Recovered Epic One"),
			splitCandidateItem(SplitOrphanSource, "Recovered Epic Two"),
		})
		saved, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || saved.Disposition != SplitLayerDispositionSaved || saved.LayerNodes != 2 {
			t.Fatalf("first result = %+v err=%+v", saved, aerr)
		}
		dup, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || dup.Disposition != SplitLayerDispositionDroppedDuplicate {
			t.Fatalf("duplicate result = %+v err=%+v", dup, aerr)
		}
		final := env.getBatch(t, created.ID)
		if final.Status != SplitBatchStatusReview || len(final.Nodes) != 2 || env.writerCalls() != 0 {
			t.Fatalf("final batch = status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, created.ID); got != 2 {
			t.Fatalf("persisted node rows = %d, want 2", got)
		}
	})

	t.Run("double consumer out of order honors lease fence and adopts result once", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		pgTasks := &splitPGLinkingTasks{pool: pool}
		env.sched.Tasks = pgTasks
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		queue := NewPGSplitLayerQueue(pool)
		t0 := *env.clock
		jobs1, qerr := queue.ClaimSplitLayers(ctx, t0, time.Minute, 10)
		if qerr != nil || len(jobs1) != 1 || jobs1[0].QueueTries != 1 {
			t.Fatalf("first claim = %+v err=%+v", jobs1, qerr)
		}
		job1 := jobs1[0]
		env.advance(61 * time.Second)
		t1 := *env.clock
		jobs2, qerr := queue.ClaimSplitLayers(ctx, t1, time.Minute, 10)
		if qerr != nil || len(jobs2) != 1 || jobs2[0].ID != job1.ID || jobs2[0].QueueTries != 2 {
			t.Fatalf("second claim = %+v err=%+v", jobs2, qerr)
		}
		job2 := jobs2[0]
		// Stale consumer 1 finishes dispatch after consumer 2 took the lease.
		env.sched.dispatchJob(ctx, job1)
		if got := pgTasks.Bound(); len(got) != 1 {
			t.Fatalf("stale dispatch bound tasks = %v, want 1", got)
		}
		taskID := pgTasks.Bound()[0]
		// Old callbacks for lease version 1 must be rejected and must not alter
		// the row still leased by version 2.
		if cerr := queue.CompleteSplitLayer(ctx, job1.ID, 1); cerr == nil {
			t.Fatalf("stale complete succeeded")
		}
		if ferr := queue.FailSplitLayer(ctx, job1.ID, "STALE", time.Time{}, 1); ferr == nil {
			t.Fatalf("stale fail succeeded")
		}
		if status, tries := splitPGOutboxState(t, pool, ctx, job1.ID); status != "leased" || tries != 2 {
			t.Fatalf("outbox after stale callbacks = status:%s attempt:%d, want leased/2", status, tries)
		}
		// Current consumer 2 recovers the task bound by consumer 1 instead of
		// enqueueing a second one, and completes its own lease.
		env.sched.dispatchJob(ctx, job2)
		if got := pgTasks.Bound(); len(got) != 1 || got[0] != taskID {
			t.Fatalf("current consumer bound tasks = %v, want only %s", got, taskID)
		}
		if status, tries := splitPGOutboxState(t, pool, ctx, job2.ID); status != "sent" || tries != 2 {
			t.Fatalf("outbox after current consumer = status:%s attempt:%d, want sent/2", status, tries)
		}
		current := env.getBatch(t, created.ID)
		if current.Status != SplitBatchStatusGenerating || current.Attempts[0].TaskID != taskID ||
			current.Attempts[0].Status != SplitAttemptStatusRunning {
			t.Fatalf("batch after out-of-order dispatch = status:%s attempts:%+v", current.Status, current.Attempts)
		}

		epicOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "One Result Epic"),
		})
		saved, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || saved.Disposition != SplitLayerDispositionSaved || saved.LayerNodes != 1 {
			t.Fatalf("result = %+v err=%+v", saved, aerr)
		}
		dup, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || dup.Disposition != SplitLayerDispositionDroppedDuplicate {
			t.Fatalf("duplicate result = %+v err=%+v", dup, aerr)
		}
		final := env.getBatch(t, created.ID)
		if final.Status != SplitBatchStatusReview || len(final.Nodes) != 1 || env.writerCalls() != 0 {
			t.Fatalf("final batch = status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
		}
	})

	t.Run("dispatch link conflict reconciles a task bound by another worker", func(t *testing.T) {
		env := newSplitSchedulerPGEnv(t, pool)
		pgTasks := &splitPGLinkingTasks{pool: pool}
		env.sched.Tasks = pgTasks
		created, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
		queue := NewPGSplitLayerQueue(pool)
		env.advance(61 * time.Second)
		jobs, qerr := queue.ClaimSplitLayers(ctx, *env.clock, time.Minute, 10)
		if qerr != nil || len(jobs) != 1 {
			t.Fatalf("claim = %+v err=%+v", jobs, qerr)
		}
		pgTasks.setBindThenConflict(true)
		env.sched.dispatchJob(ctx, jobs[0])
		if got := pgTasks.Bound(); len(got) != 1 {
			t.Fatalf("conflicting dispatch bound tasks = %v, want 1", got)
		}
		current := env.getBatch(t, created.ID)
		if current.Status != SplitBatchStatusGenerating || len(current.Attempts) != 1 ||
			current.Attempts[0].Status != SplitAttemptStatusRunning || current.Attempts[0].TaskID != pgTasks.Bound()[0] {
			t.Fatalf("batch after link conflict = status:%s attempts:%+v", current.Status, current.Attempts)
		}
		if status, _ := splitPGOutboxState(t, pool, ctx, jobs[0].ID); status != "dead" {
			t.Fatalf("outbox after link conflict = %s, want dead", status)
		}
		epicOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "Bound By Peer Epic"),
		})
		saved, aerr := env.applyOutput(t, created.ID, SplitKindEpic, 1, "succeeded", epicOut, "", false)
		if aerr != nil || saved.Disposition != SplitLayerDispositionSaved || saved.LayerNodes != 1 {
			t.Fatalf("result after link conflict = %+v err=%+v", saved, aerr)
		}
		final := env.getBatch(t, created.ID)
		if final.Status != SplitBatchStatusReview || len(final.Nodes) != 1 || env.writerCalls() != 0 {
			t.Fatalf("final batch after link conflict = status:%s nodes:%d writes:%d", final.Status, len(final.Nodes), env.writerCalls())
		}
	})
}

// TestPGSplitD7ExternalOutboxIntegration verifies PostgreSQL persistence of an
// external batch/attempt and its separate outbox destination, and that the
// local scheduler queue, timeout sweep and callback path leave external work
// alone while still dispatching local work.
func TestPGSplitD7ExternalOutboxIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	fake := newSplitFakeExternalReady(SplitExternalConfig{Enabled: true, Generation: 3, PolicyRev: 4})
	env := newSplitSchedulerPGEnv(t, pool, func(deps *SplitDeps) {
		deps.ExternalConfig = fake
		deps.ExternalOptions = fake
		deps.ExternalBindings = fake
	})

	req, _ := env.eligibleRequirement("PG external outbox isolation", nil)
	options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
	if options.Executor != SplitExecutorExternal || options.Generation != 3 {
		t.Fatalf("external options executor/generation = %s/%d", options.Executor, options.Generation)
	}
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"executor":         SplitExecutorExternal,
		"generation":       3,
		"steps":            []map[string]any{splitStepJSON(SplitKindEpic, "p1", "30000000-0000-4000-8000-000000000001")},
		"include_children": false,
	}
	createRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	batch := splitDecodeBatch(t, createRec, http.StatusAccepted)
	if batch.Executor != SplitExecutorExternal || batch.Generation != 3 || len(batch.Attempts) != 1 ||
		batch.Attempts[0].CallID == nil || !validUUID(*batch.Attempts[0].CallID) ||
		batch.Attempts[0].RunID != nil {
		t.Fatalf("PG external create = %+v", batch)
	}
	callID := *batch.Attempts[0].CallID
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.split_batch
		WHERE id=$1::uuid AND executor='external' AND generation=3
		  AND (steps->0->>'profile_id')='p1' AND (steps->0->>'generation')::bigint=3
		  AND (steps->0->>'model')='model-epic' AND (steps->0->>'template_digest')='digest-epic-2'
		  AND (steps->0->>'policy_rev')::bigint=4
	`, batch.ID); got != 1 {
		t.Fatalf("external batch snapshot row count = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.split_attempt
		WHERE batch_id=$1::uuid AND step='epic' AND attempt=1
		  AND executor='external' AND profile_id='p1' AND generation=3
		  AND model='model-epic' AND template_digest='digest-epic-2' AND policy_rev=4
		  AND call_id=$2::uuid AND task_id IS NULL AND run_id IS NULL AND status='pending'
	`, batch.ID, callID); got != 1 {
		t.Fatalf("external attempt snapshot row count = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='pending'
		  AND o.destination=$3 AND (e.payload->>'executor')='external'
		  AND (e.payload->>'profile_id')='p1' AND (e.payload->>'generation')::bigint=3
		  AND (e.payload->>'model')='model-epic' AND (e.payload->>'template_digest')='digest-epic-2'
		  AND (e.payload->>'policy_rev')::bigint=4 AND (e.payload->>'call_id')=$4
	`, env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination, callID); got != 1 {
		t.Fatalf("external outbox rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3
	`, env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitGenerateOutboxDestination); got != 0 {
		t.Fatalf("external batch local outbox rows = %d, want 0", got)
	}

	// The PostgreSQL local queue and scheduler never claim external jobs.
	queue := NewPGSplitLayerQueue(pool)
	if claimed, cerr := queue.ClaimSplitLayers(ctx, env.now, time.Minute, 10); cerr != nil || len(claimed) != 0 {
		t.Fatalf("PG local claim of external job = %+v err=%+v", claimed, cerr)
	}
	if n, derr := env.sched.DispatchPending(ctx, 10); derr != nil || n != 0 {
		t.Fatalf("PG dispatch external job = %d err=%+v", n, derr)
	}
	if calls := env.tasks.Calls(); len(calls) != 0 {
		t.Fatalf("PG external job dispatched local tasks: %+v", calls)
	}
	if _, found, gerr := queue.GetSplitLayerJob(ctx, env.tenantA, batch.ID, SplitKindEpic, 1); gerr != nil || found {
		t.Fatalf("PG GetSplitLayerJob found external job=%v err=%+v", found, gerr)
	}

	// The timeout sweep ignores the external attempt and leaves it pending.
	env.advance(SplitLayerTimeout + time.Minute)
	if expired, eerr := env.sched.ExpireLayers(ctx, 10); eerr != nil || expired != 0 {
		t.Fatalf("PG expire external attempt = %d err=%+v, want 0", expired, eerr)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='generating'`, batch.ID); got != 1 {
		t.Fatalf("external batch status after local sweep = %d, want generating", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND status='pending'`, batch.ID); got != 1 {
		t.Fatalf("external attempt status after local sweep = %d, want pending", got)
	}

	// A late local callback for the external attempt is dropped without
	// mutating the batch or nodes.
	before := env.getBatch(t, batch.ID)
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{splitCandidateItem(SplitOrphanSource, "Should not apply")})
	res, aerr := env.sched.ApplyLayerResult(ctx, SplitLayerResultInput{
		TenantID:  env.tenantA,
		BatchID:   batch.ID,
		Step:      SplitKindEpic,
		Attempt:   1,
		AttemptID: before.Attempts[0].ID,
		Status:    "succeeded",
		Output:    []byte(out),
		At:        *env.clock,
	})
	if aerr != nil || res.Disposition != SplitLayerDispositionDroppedMismatch || res.Code != "EXTERNAL_ATTEMPT" {
		t.Fatalf("PG external callback = %+v err=%+v", res, aerr)
	}
	after := env.getBatch(t, batch.ID)
	if after.Rev != before.Rev || after.Status != SplitBatchStatusGenerating ||
		after.Attempts[0].Status != SplitAttemptStatusPending || len(after.Nodes) != 0 {
		t.Fatalf("PG external callback mutated batch: %+v", after)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 0 {
		t.Fatalf("PG external callback node rows = %d, want 0", got)
	}

	// Local work still dispatches while the external job remains pending.
	fake.cfg.Enabled = false
	local, _ := env.createBatch(t, []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}, http.StatusAccepted)
	if local.Executor != SplitExecutorLocal || local.Generation != 0 {
		t.Fatalf("PG local batch executor/generation = %s/%d", local.Executor, local.Generation)
	}
	dispatched, derr := env.sched.DispatchPending(ctx, 10)
	if derr != nil || dispatched != 1 {
		t.Fatalf("PG local dispatch = %d err=%+v, want 1", dispatched, derr)
	}
	calls := env.tasks.Calls()
	if len(calls) != 1 || calls[0].BatchID != local.ID {
		t.Fatalf("PG local task dispatches = %+v, want only %s", calls, local.ID)
	}
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='sent'
	`, env.tenantA, SplitLayerStreamPrefix+local.ID, SplitGenerateOutboxDestination); got != 1 {
		t.Fatalf("local sent outbox rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `
		SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='pending'
	`, env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination); got != 1 {
		t.Fatalf("external pending outbox rows after local dispatch = %d, want 1", got)
	}
}
