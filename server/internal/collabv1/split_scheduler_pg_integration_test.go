package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newSplitSchedulerPGEnv(t *testing.T, pool *pgxpool.Pool) *splitSchedulerEnv {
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
}
