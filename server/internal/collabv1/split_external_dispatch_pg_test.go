package collabv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

type splitExternalPGBridgeEnv struct {
	*splitSchedulerEnv
	pool     *pgxpool.Pool
	pgctx    context.Context
	localCfg *splitllm.Config
	state    *splitllm.MemoryStateStore
	recorder *splitllm.MemoryChangeRecorder
	adapter  *SplitExternalConfigAdapter
	bridge   *SplitExternalWorkerBridge
	extQueue *PGSplitLayerQueue
	agent1   string
	agent2   string
	agent3   string
	clockMu  sync.Mutex
}

func (e *splitExternalPGBridgeEnv) nowTime() time.Time {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	return e.now
}

func newSplitExternalPGBridgeEnv(t *testing.T, pool *pgxpool.Pool, ctx context.Context) *splitExternalPGBridgeEnv {
	t.Helper()
	wsConfig := NewMemorySplitWorkspaceConfigReader()
	se := newSplitSchedulerPGEnv(t, pool, func(deps *SplitDeps) {
		deps.WorkspaceConfig = wsConfig
	})
	env := &splitExternalPGBridgeEnv{splitSchedulerEnv: se}
	env.agent1 = testUUID(t, 42001)
	env.agent2 = testUUID(t, 42002)
	env.agent3 = testUUID(t, 42003)
	for _, tc := range []struct {
		id, name string
	}{
		{env.agent1, "PG External One"},
		{env.agent2, "PG External Two"},
		{env.agent3, "PG External Three"},
	} {
		env.agents.AddAgent(SplitAgentCandidate{
			ID: tc.id, Name: tc.name, TenantID: env.tenantA, WorkspaceID: env.wsA1,
			ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active",
			Visibility: "workspace", RestrictedCapable: true,
		})
		env.dir.AddAgent(AgentRecord{
			ID: tc.id, TenantID: env.tenantA, WorkspaceID: env.wsA1,
			ScopeType: "workspace", ScopeID: env.wsA1, ManagerUserID: env.memberA,
		})
		for _, action := range []Permission{PermEpicCreate, PermStoryCreate, PermStoryDispatch} {
			env.policies.Add(Policy{
				ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
				Action: action, SubjectKind: SubjectAgent, SubjectID: tc.id, Effect: EffectAllow,
			})
		}
	}
	wsConfig.SetConfig(env.tenantA, env.wsA1, splitExternalDefaultWorkspaceConfig(env.agent1, env.agent2, env.agent3))
	cfg := splitExternalTestConfig(t, env.tenantA, env.wsA1)
	env.localCfg = &cfg
	env.recorder = &splitllm.MemoryChangeRecorder{}
	env.state = splitllm.NewMemoryStateStore(splitllm.SharedState{
		Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4,
	}, env.recorder)
	localCfg := &env.localCfg
	env.adapter = NewSplitExternalConfigAdapter(SplitExternalConfigAdapter{
		LocalConfig: func() (splitllm.Config, error) {
			return **localCfg, nil
		},
		State:          env.state,
		Authz:          env.rt.Authorizer(),
		Resolver:       env.svc.Resolver(),
		Guard:          env.svc.Guard(),
		Config:         wsConfig,
		Directory:      env.agents,
		IssueSupported: func() bool { return true },
		BannedAgents:   []string{testUUID(t, 47001), testUUID(t, 47002)},
		BannedGroups:   []string{testUUID(t, 47003)},
		Batches:        env.batches,
		Now:            func() time.Time { return env.nowTime() },
	})
	env.svc.ExternalConfig = env.adapter
	env.svc.ExternalOptions = env.adapter
	env.svc.ExternalBindings = env.adapter
	env.extQueue = NewPGSplitExternalLayerQueue(pool)
	env.sched.ExternalQueue = env.extQueue
	env.sched.Now = func() time.Time { return env.nowTime() }
	env.svc.Now = func() time.Time { return env.nowTime() }
	env.bridge = NewSplitExternalWorkerBridge(env.sched, env.batches, env.extQueue)
	env.bridge.Now = func() time.Time { return env.nowTime() }
	return env
}

func (e *splitExternalPGBridgeEnv) advance(d time.Duration) {
	e.clockMu.Lock()
	defer e.clockMu.Unlock()
	e.now = e.now.Add(d)
	if e.clock != nil {
		*e.clock = e.now
	}
}

func (e *splitExternalPGBridgeEnv) newBridgeWorker(invoker splitllm.Invoker) *splitllm.Worker {
	localCfg := &e.localCfg
	return splitllm.NewWorker(splitllm.WorkerOptions{
		LocalConfig: func() (splitllm.Config, error) { return **localCfg, nil },
		State:       e.state,
		Secrets:     splitExtFakeSecrets{value: "provider-secret"},
		Now:         func() time.Time { return e.nowTime() },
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

func (e *splitExternalPGBridgeEnv) createLayered(t *testing.T, title string, layers int) SplitBatch {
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
	body := map[string]any{
		"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
		"snapshot_hash":    options.SnapshotHash,
		"steps":            steps,
		"include_children": false,
		"executor":         SplitExecutorExternal,
		"generation":       e.localCfg.Generation,
	}
	rec := e.do(http.MethodPost, APIPrefix+"/split/batches", humanP(e.memberA), jsonBody(body), writeHeaders(uuid.NewString(), ""))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("create PG external batch status = %d body=%s", rec.Code, rec.Body.String())
	}
	return splitDecodeBatch(t, rec, http.StatusAccepted)
}

func (e *splitExternalPGBridgeEnv) claim(t *testing.T) *splitllm.Job {
	t.Helper()
	job, err := e.bridge.Claim(e.ctx)
	if err != nil {
		t.Fatalf("claim external PG job: %v", err)
	}
	if job == nil {
		t.Fatal("claim external PG job returned nil")
	}
	return job
}

func (e *splitExternalPGBridgeEnv) generate(t *testing.T, batchID, step string, retryOf *int) SplitBatch {
	t.Helper()
	rec := e.getBatch(t, batchID)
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

func splitPGOutboxCounts(t *testing.T, pool *pgxpool.Pool, ctx context.Context, tenantID, batchID string) (total, pending int) {
	t.Helper()
	row := pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE o.status='pending')
		FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3`,
		tenantID, SplitLayerStreamPrefix+batchID, SplitExternalGenerateOutboxDestination)
	if err := row.Scan(&total, &pending); err != nil {
		t.Fatalf("count PG external outbox: %v", err)
	}
	return total, pending
}

func splitPGExternalOutboxState(t *testing.T, pool *pgxpool.Pool, ctx context.Context, outboxID string) (status string, attempt int) {
	t.Helper()
	if err := pool.QueryRow(ctx, `SELECT status, attempt FROM collab.outbox WHERE id=$1::uuid AND destination=$2`,
		outboxID, SplitExternalGenerateOutboxDestination).Scan(&status, &attempt); err != nil {
		t.Fatalf("load PG external outbox state: %v", err)
	}
	return status, attempt
}

func splitPGWaitAdvisoryWaiter(t *testing.T, pool *pgxpool.Pool, ctx context.Context) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var waiting int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_locks
			WHERE locktype='advisory' AND NOT granted`).Scan(&waiting); err != nil {
			t.Fatalf("poll PG advisory lock waiter: %v", err)
		}
		if waiting > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for PG advisory lock waiter")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPGSplitExternalBridgeLayeredSuccessAndDuplicateDrop(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	env := newSplitExternalPGBridgeEnv(t, pool, ctx)
	batch := env.createLayered(t, "PG external layered success", 3)

	initial := env.getBatch(t, batch.ID)
	if initial.Executor != SplitExecutorExternal || initial.Generation != 3 || initial.Status != SplitBatchStatusGenerating {
		t.Fatalf("initial PG external batch = %+v", initial)
	}
	epic1 := splitExtAttemptRec(t, initial, SplitKindEpic, 1)
	if epic1.Status != SplitAttemptStatusPending || epic1.CallID == "" || epic1.Rev != 1 ||
		!epic1.Deadline.Equal(env.now.Add(SplitLayerTimeout)) || epic1.TaskID != "" || epic1.RunID != "" {
		t.Fatalf("initial PG epic attempt = %+v", epic1)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='pending' AND o.destination=$3 AND (e.payload->>'call_id')=$4`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination, epic1.CallID); got != 1 {
		t.Fatalf("pending external PG outbox rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitGenerateOutboxDestination); got != 0 {
		t.Fatalf("local PG outbox rows for external batch = %d, want 0", got)
	}

	job1 := env.claim(t)
	if job1.CallID != epic1.CallID || job1.AttemptRev != 1 || job1.QueueTries != 1 {
		t.Fatalf("claimed PG epic job = %+v", job1)
	}
	var providerCalls int
	invoker := &splitExtFakeInvoker{invoke: func(_ context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		providerCalls++
		switch inv.Job.Step {
		case SplitKindEpic:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "PG External Epic One"),
				splitCandidateItem(SplitOrphanSource, "PG External Epic Two"),
			})), UsageKnown: true, CostMicros: 1}, nil
		case SplitKindStory:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindStory, []map[string]any{
				splitCandidateItem("e1", "PG External Story One"),
				splitCandidateItem("e1", "PG External Story Two"),
				splitCandidateItem("e2", "PG External Story Three"),
			})), UsageKnown: true, CostMicros: 1}, nil
		default:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindIssue, []map[string]any{
				splitCandidateItem("s1", "PG External Issue One"),
				splitCandidateItem("s2", "PG External Issue Two"),
				splitCandidateItem("s3", "PG External Issue Three"),
			})), UsageKnown: true, CostMicros: 1}, nil
		}
	}}
	worker := env.newBridgeWorker(invoker)
	env.advance(10 * time.Second)
	if err := worker.Process(env.ctx, *job1); err != nil {
		t.Fatalf("process PG epic: %v", err)
	}
	if providerCalls != 1 || invoker.count() != 1 {
		t.Fatalf("PG epic provider calls = %d/%d, want 1", providerCalls, invoker.count())
	}
	afterEpic := env.getBatch(t, batch.ID)
	if len(afterEpic.Nodes) != 2 || afterEpic.Status != SplitBatchStatusGenerating ||
		splitExtAttemptRec(t, afterEpic, SplitKindEpic, 1).Status != SplitAttemptStatusSucceeded {
		t.Fatalf("PG after epic = status:%s nodes:%d", afterEpic.Status, len(afterEpic.Nodes))
	}
	story1 := splitExtAttemptRec(t, afterEpic, SplitKindStory, 1)
	if story1.Status != SplitAttemptStatusPending || story1.Executor != SplitExecutorExternal ||
		story1.ProfileID != "p2" || story1.CallID == "" || story1.CallID == epic1.CallID ||
		!story1.Deadline.Equal(env.now.Add(SplitLayerTimeout)) {
		t.Fatalf("PG story attempt after epic = %+v deadline=%s want=%s", story1, story1.Deadline, env.now.Add(SplitLayerTimeout))
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='pending' AND o.destination=$3
		  AND (e.payload->>'step')='story' AND (e.payload->>'attempt')::int=1
		  AND (e.payload->>'call_id')=$4 AND (e.payload->>'executor')='external'`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination, story1.CallID); got != 1 {
		t.Fatalf("PG pending story outbox rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='sent' AND o.attempt=1 AND o.destination=$3
		  AND (e.payload->>'step')='epic' AND (e.payload->>'call_id')=$4`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination, epic1.CallID); got != 1 {
		t.Fatalf("PG sent epic outbox rows = %d, want 1", got)
	}

	// Replaying the completed epic job must not call the provider or apply
	// again; the transaction audits a duplicate drop.
	if err := worker.Process(env.ctx, *job1); err == nil {
		t.Fatal("PG replayed epic job succeeded, want denial/duplicate error")
	}
	if providerCalls != 1 {
		t.Fatalf("PG provider calls after replay = %d, want 1", providerCalls)
	}
	dupOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Duplicate Epic"),
	})
	if err := env.bridge.WriteBack(env.ctx, *job1, splitllm.Result{ProviderStatus: 200, Output: []byte(dupOut)}); err != nil {
		t.Fatalf("PG duplicate write-back: %v", err)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
		t.Fatalf("PG duplicate drop audits = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 2 {
		t.Fatalf("PG node rows after duplicate = %d, want 2", got)
	}

	job2 := env.claim(t)
	if job2.CallID != story1.CallID || job2.AttemptRev != 1 {
		t.Fatalf("claimed PG story job = %+v, want call %s", job2, story1.CallID)
	}
	if err := worker.Process(env.ctx, *job2); err != nil {
		t.Fatalf("process PG story: %v", err)
	}
	afterStory := env.getBatch(t, batch.ID)
	if len(afterStory.Nodes) != 5 || afterStory.Status != SplitBatchStatusGenerating {
		t.Fatalf("PG after story status=%s nodes=%d", afterStory.Status, len(afterStory.Nodes))
	}
	issue1 := splitExtAttemptRec(t, afterStory, SplitKindIssue, 1)
	if issue1.Status != SplitAttemptStatusPending || issue1.CallID == "" ||
		issue1.CallID == epic1.CallID || issue1.CallID == story1.CallID {
		t.Fatalf("PG issue attempt = %+v", issue1)
	}
	job3 := env.claim(t)
	if job3.CallID != issue1.CallID {
		t.Fatalf("claimed PG issue call = %s, want %s", job3.CallID, issue1.CallID)
	}
	if err := worker.Process(env.ctx, *job3); err != nil {
		t.Fatalf("process PG issue: %v", err)
	}
	final := env.getBatch(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 8 || providerCalls != 3 {
		t.Fatalf("PG final batch status=%s nodes=%d providerCalls=%d", final.Status, len(final.Nodes), providerCalls)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt
		WHERE batch_id=$1::uuid AND status='succeeded' AND executor='external' AND output_hash IS NOT NULL`, batch.ID); got != 3 {
		t.Fatalf("PG succeeded external attempt rows = %d, want 3", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(DISTINCT call_id) FROM collab.split_attempt WHERE batch_id=$1::uuid AND call_id IS NOT NULL`, batch.ID); got != 3 {
		t.Fatalf("PG distinct call_id rows = %d, want 3", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='sent' AND o.attempt=1`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination); got != 3 {
		t.Fatalf("PG sent external outbox rows = %d, want 3", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 8 {
		t.Fatalf("PG final node rows = %d, want 8", got)
	}
}

func TestPGSplitExternalBridgeConcurrentBeginCallCrashTimeoutRetry(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	env := newSplitExternalPGBridgeEnv(t, pool, ctx)
	batch := env.createLayered(t, "PG external concurrent crash", 1)
	job := env.claim(t)

	// Two concurrent BeginCall attempts for the same pending attempt: exactly
	// one wins pending->running and the other is refused without a provider call.
	jobA, jobB := *job, *job
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, copyJob := range []*splitllm.Job{&jobA, &jobB} {
		wg.Add(1)
		go func(j *splitllm.Job) {
			defer wg.Done()
			errs <- env.bridge.BeginCall(ctx, j)
		}(copyJob)
	}
	wg.Wait()
	close(errs)
	var wins, claimedErrs int
	for err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, splitllm.ErrCallAlreadyClaimed):
			claimedErrs++
		default:
			t.Fatalf("concurrent BeginCall unexpected error: %v", err)
		}
	}
	if wins != 1 || claimedErrs != 1 {
		t.Fatalf("concurrent BeginCall results wins=%d claimed=%d, want 1/1", wins, claimedErrs)
	}
	running := env.getBatch(t, batch.ID)
	attempt := splitExtAttemptRec(t, running, SplitKindEpic, 1)
	if running.Rev != 2 || attempt.Status != SplitAttemptStatusRunning || attempt.Rev != 2 {
		t.Fatalf("state after concurrent BeginCall = batchRev:%d attempt:%+v", running.Rev, attempt)
	}

	// Crash without acknowledgement: lease expiry redelivers the same outbox
	// row, but the running attempt refuses the second send.
	env.advance(61 * time.Second)
	job2 := env.claim(t)
	if job2.ID != job.ID || job2.CallID != job.CallID || job2.AttemptRev != 2 || job2.QueueTries != 2 {
		t.Fatalf("PG redelivered job = %+v, want id=%s rev=2 tries=2", job2, job.ID)
	}
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Redelivery Should Not Send"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	worker := env.newBridgeWorker(invoker)
	if err := worker.Process(env.ctx, *job2); !errors.Is(err, splitllm.ErrCallAlreadyClaimed) {
		t.Fatalf("PG redelivery Process = %v, want ErrCallAlreadyClaimed", err)
	}
	if invoker.count() != 0 {
		t.Fatalf("PG provider calls on redelivery = %d, want 0", invoker.count())
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='sent' AND o.attempt=2`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination); got != 1 {
		t.Fatalf("PG sent redelivered outbox rows = %d, want 1", got)
	}
	nodesBefore := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID)
	if nodesBefore != 0 {
		t.Fatalf("PG redelivery node rows = %d, want 0", nodesBefore)
	}

	// Deadline expiry terminates the unknown call; the late provider response
	// is audited as dropped and mutates nothing.
	env.advance(60 * time.Second)
	expired, eerr := env.sched.ExpireExternalLayers(ctx, 10)
	if eerr != nil || expired != 1 {
		t.Fatalf("PG ExpireExternalLayers = %d err=%+v, want 1", expired, eerr)
	}
	timedOut := env.getBatch(t, batch.ID)
	timedAttempt := splitExtAttemptRec(t, timedOut, SplitKindEpic, 1)
	if timedOut.Status != SplitBatchStatusFailed || timedAttempt.Status != SplitAttemptStatusFailed ||
		timedAttempt.ErrorCode != SplitAttemptErrorTimeout {
		t.Fatalf("PG timed out state = batch:%s attempt:%+v", timedOut.Status, timedAttempt)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND status='failed' AND error_code=$2`,
		batch.ID, SplitAttemptErrorTimeout); got != 1 {
		t.Fatalf("PG timed out attempt rows = %d, want 1", got)
	}
	lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Late Epic"),
	})
	if err := env.bridge.WriteBack(env.ctx, *job2, splitllm.Result{ProviderStatus: 200, Output: []byte(lateOut)}); err != nil {
		t.Fatalf("PG late write-back: %v", err)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedLate, "ATTEMPT_TIMED_OUT"); got != 1 {
		t.Fatalf("PG late timeout drop audits = %d, want 1", got)
	}
	afterLate := env.getBatch(t, batch.ID)
	if afterLate.Rev != timedOut.Rev || afterLate.Status != SplitBatchStatusFailed ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 0 {
		t.Fatalf("PG late response mutated timed out batch rev:%d->%d status:%s", timedOut.Rev, afterLate.Rev, afterLate.Status)
	}

	// Manual retry opens attempt 2 with a fresh call id and outbox job; the
	// stale response remains dropped after the retry.
	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic, "retry_of": 1}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", afterLate.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("PG manual retry status = %d body=%s", genRec.Code, genRec.Body.String())
	}
	retried := splitDecodeBatch(t, genRec, http.StatusAccepted)
	retryAttempt := splitExtAttemptRec(t, env.getBatch(t, batch.ID), SplitKindEpic, 2)
	if retried.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == attempt.CallID ||
		retryAttempt.Executor != SplitExecutorExternal || retryAttempt.Rev != 1 ||
		!retryAttempt.Deadline.Equal(env.now.Add(SplitLayerTimeout)) {
		t.Fatalf("PG retry attempt = %+v batch=%s", retryAttempt, retried.Status)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.status='pending' AND o.destination=$3
		  AND (e.payload->>'attempt')::int=2 AND (e.payload->>'call_id')=$4`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination, retryAttempt.CallID); got != 1 {
		t.Fatalf("PG pending retry outbox rows = %d, want 1", got)
	}
	if err := env.bridge.WriteBack(env.ctx, *job2, splitllm.Result{ProviderStatus: 200, Output: []byte(lateOut)}); err != nil {
		t.Fatalf("PG late write-back after retry: %v", err)
	}
	afterRetryDrop := env.getBatch(t, batch.ID)
	if afterRetryDrop.Rev != retried.Rev || afterRetryDrop.Status != SplitBatchStatusGenerating ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 0 {
		t.Fatalf("PG stale response mutated retry batch rev:%d->%d status:%s", retried.Rev, afterRetryDrop.Rev, afterRetryDrop.Status)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedLate, "ATTEMPT_TIMED_OUT"); got != 2 {
		t.Fatalf("PG late drop audits after retry = %d, want 2", got)
	}

	job3 := env.claim(t)
	if job3.CallID != retryAttempt.CallID || job3.Attempt != 2 || job3.AttemptRev != 1 {
		t.Fatalf("claimed PG retry job = %+v, want call %s", job3, retryAttempt.CallID)
	}
	retryInvoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Retried Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	retryWorker := env.newBridgeWorker(retryInvoker)
	if err := retryWorker.Process(env.ctx, *job3); err != nil {
		t.Fatalf("process PG retry: %v", err)
	}
	recovered := env.getBatch(t, batch.ID)
	if recovered.Status != SplitBatchStatusReview ||
		splitExtAttemptRec(t, recovered, SplitKindEpic, 2).Status != SplitAttemptStatusSucceeded ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 1 ||
		retryInvoker.count() != 1 {
		t.Fatalf("PG retry success state = batch:%s nodes:%d invoker:%d", recovered.Status,
			splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID), retryInvoker.count())
	}
}

func TestPGSplitExternalBridgeCancelInFlightAndOrphanRedelivery(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	env := newSplitExternalPGBridgeEnv(t, pool, ctx)
	batch := env.createLayered(t, "PG external cancel", 1)
	job := env.claim(t)
	if err := env.bridge.BeginCall(ctx, job); err != nil {
		t.Fatalf("PG BeginCall: %v", err)
	}
	running := env.getBatch(t, batch.ID)
	firstCall := splitExtAttemptRec(t, running, SplitKindEpic, 1).CallID
	cancelRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/cancel", humanP(env.memberA), "{}",
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", running.Rev)))
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("PG cancel status = %d body=%s", cancelRec.Code, cancelRec.Body.String())
	}
	cancelled := env.getBatch(t, batch.ID)
	if cancelled.Status != SplitBatchStatusReview ||
		splitExtAttemptRec(t, cancelled, SplitKindEpic, 1).Status != SplitAttemptStatusCancelled {
		t.Fatalf("PG cancelled state = batch:%s attempts:%+v", cancelled.Status, cancelled.Attempts)
	}
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Cancelled In-flight Epic"),
	})
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("PG cancelled late write-back: %v", err)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedCancelled, "ATTEMPT_CANCELLED"); got != 1 {
		t.Fatalf("PG cancelled drop audits = %d, want 1", got)
	}
	afterDrop := env.getBatch(t, batch.ID)
	if afterDrop.Rev != cancelled.Rev || afterDrop.Status != SplitBatchStatusReview ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 0 {
		t.Fatalf("PG cancelled late response mutated batch rev:%d->%d status:%s", cancelled.Rev, afterDrop.Rev, afterDrop.Status)
	}

	// A cancelled attempt whose request was already dispatched is neither
	// unexecuted nor failed, so switching its binding must be rejected.
	beforeSwitch := afterDrop
	switchAttempt := splitExtAttemptRec(t, beforeSwitch, SplitKindEpic, 1)
	extBefore, pendingBefore := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID)
	jobStateBefore, jobTriesBefore := splitPGExternalOutboxState(t, pool, ctx, job.ID)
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
		t.Fatalf("PG switch after dispatched cancel field = %q, want binding", e.Field)
	}
	afterSwitch := env.getBatch(t, batch.ID)
	if afterSwitch.Rev != beforeSwitch.Rev || len(afterSwitch.Attempts) != len(beforeSwitch.Attempts) {
		t.Fatalf("PG switch after dispatched cancel mutated batch rev:%d->%d attempts:%d->%d",
			beforeSwitch.Rev, afterSwitch.Rev, len(beforeSwitch.Attempts), len(afterSwitch.Attempts))
	}
	switchedAttempt := splitExtAttemptRec(t, afterSwitch, SplitKindEpic, 1)
	if switchedAttempt.ID != switchAttempt.ID || switchedAttempt.CallID != switchAttempt.CallID ||
		switchedAttempt.Status != SplitAttemptStatusCancelled || switchedAttempt.ProfileID != "p1" ||
		switchedAttempt.AgentID != env.agent1 || switchedAttempt.Generation != 3 {
		t.Fatalf("PG switch after dispatched cancel changed attempt: %+v", switchedAttempt)
	}
	if step := afterSwitch.Steps[0]; step.ProfileID == nil || *step.ProfileID != "p1" ||
		step.AgentID == nil || *step.AgentID != env.agent1 || step.Generation != 3 {
		t.Fatalf("PG switch after dispatched cancel changed step binding: %+v", step)
	}
	if extAfter, pendingAfter := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID); extAfter != extBefore || pendingAfter != pendingBefore {
		t.Fatalf("PG switch after dispatched cancel changed outbox: ext %d->%d pending %d->%d",
			extBefore, extAfter, pendingBefore, pendingAfter)
	}
	if stateAfter, triesAfter := splitPGExternalOutboxState(t, pool, ctx, job.ID); stateAfter != jobStateBefore || triesAfter != jobTriesBefore {
		t.Fatalf("PG switch after dispatched cancel changed job state: %s/%d -> %s/%d",
			jobStateBefore, jobTriesBefore, stateAfter, triesAfter)
	}

	genRec := env.do(http.MethodPost, splitBatchPath(batch.ID)+"/generate", humanP(env.memberA),
		jsonBody(map[string]any{"step": SplitKindEpic}),
		writeHeaders(uuid.NewString(), fmt.Sprintf("%d", afterDrop.Rev)))
	if genRec.Code != http.StatusAccepted {
		t.Fatalf("PG retry after cancel status = %d body=%s", genRec.Code, genRec.Body.String())
	}
	retried := splitDecodeBatch(t, genRec, http.StatusAccepted)
	retryAttempt := splitExtAttemptRec(t, env.getBatch(t, batch.ID), SplitKindEpic, 2)
	if retried.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == firstCall || retryAttempt.Executor != SplitExecutorExternal {
		t.Fatalf("PG retry after cancel attempt = %+v batch=%s", retryAttempt, retried.Status)
	}
	if err := env.bridge.WriteBack(env.ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("PG old response after retry: %v", err)
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedCancelled, "ATTEMPT_CANCELLED"); got != 2 {
		t.Fatalf("PG cancelled drop audits after retry = %d, want 2", got)
	}
	afterRetryDrop := env.getBatch(t, batch.ID)
	if afterRetryDrop.Rev != retried.Rev || afterRetryDrop.Status != SplitBatchStatusGenerating ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 0 {
		t.Fatalf("PG old response mutated retry batch rev:%d->%d status:%s", retried.Rev, afterRetryDrop.Rev, afterRetryDrop.Status)
	}

	job2 := env.claim(t)
	if job2.CallID != retryAttempt.CallID || job2.ID == job.ID {
		t.Fatalf("claimed PG retry job = %+v, want call %s", job2, retryAttempt.CallID)
	}
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Retried After Cancel Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	worker := env.newBridgeWorker(invoker)
	if err := worker.Process(env.ctx, *job2); err != nil {
		t.Fatalf("process PG retry after cancel: %v", err)
	}
	final := env.getBatch(t, batch.ID)
	if final.Status != SplitBatchStatusReview ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 1 ||
		invoker.count() != 1 {
		t.Fatalf("PG retry after cancel final = batch:%s nodes:%d invoker:%d", final.Status,
			splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID), invoker.count())
	}

	// The abandoned old lease is reclaimed after expiry and completed without
	// sending because its attempt is cancelled.
	env.advance(61 * time.Second)
	orphan := env.claim(t)
	if orphan.ID != job.ID || orphan.CallID != firstCall || orphan.QueueTries != 2 {
		t.Fatalf("PG orphan claim = %+v, want old call %s tries 2", orphan, firstCall)
	}
	if err := env.bridge.BeginCall(ctx, orphan); !errors.Is(err, splitllm.ErrCallNotActive) {
		t.Fatalf("PG orphan BeginCall = %v, want ErrCallNotActive", err)
	}
	if err := env.bridge.Ack(ctx, *orphan, splitllm.ErrCallNotActive); err != nil {
		t.Fatalf("PG orphan Ack: %v", err)
	}
	if invoker.count() != 1 {
		t.Fatalf("PG provider calls after orphan = %d, want 1", invoker.count())
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox WHERE id=$1::uuid AND status='sent' AND attempt=2`, job.ID); got != 1 {
		t.Fatalf("PG orphan outbox rows sent/2 = %d, want 1", got)
	}
}

func TestPGSplitExternalBridgeConditionalUpdatePermissionAndDeadline(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)

	t.Run("conditional update matches once and zero matches leave row untouched", func(t *testing.T) {
		env := newSplitExternalPGBridgeEnv(t, pool, ctx)
		batch := env.createLayered(t, "PG conditional update", 1)
		job := env.claim(t)
		if err := env.bridge.BeginCall(ctx, job); err != nil {
			t.Fatalf("BeginCall: %v", err)
		}
		before := env.getBatch(t, batch.ID)
		attempt := splitExtAttemptRec(t, before, SplitKindEpic, 1)
		update := ConditionalExternalAttemptUpdate{
			TenantID: env.tenantA, BatchID: batch.ID, Step: SplitKindEpic, Attempt: 1,
			AttemptID: attempt.ID, CallID: attempt.CallID, ExpectedRev: attempt.Rev,
			Generation: 3, At: env.now, Status: SplitAttemptStatusFailed,
			ErrorCode: SplitAttemptErrorFailed, UpdatedBy: before.CreatedBy, UpdatedAt: env.now,
		}
		var matched bool
		if err := env.batches.RunSplitTx(ctx, before.Scope, nil, func(txCtx context.Context, tx SplitTx) *Error {
			var cerr *Error
			matched, cerr = tx.ConditionalUpdateAttempt(txCtx, update)
			return cerr
		}); err != nil {
			t.Fatalf("conditional update tx: %+v", err)
		}
		if !matched {
			t.Fatal("first conditional update did not match")
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE id=$1::uuid AND status='failed' AND error_code=$2 AND rev=$3`,
			attempt.ID, SplitAttemptErrorFailed, attempt.Rev+1); got != 1 {
			t.Fatalf("conditional update row matches = %d, want 1", got)
		}
		// Replaying the same expected revision must not match again.
		if err := env.batches.RunSplitTx(ctx, before.Scope, nil, func(txCtx context.Context, tx SplitTx) *Error {
			var cerr *Error
			matched, cerr = tx.ConditionalUpdateAttempt(txCtx, update)
			return cerr
		}); err != nil {
			t.Fatalf("second conditional update tx: %+v", err)
		}
		if matched {
			t.Fatal("second conditional update matched stale revision")
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE id=$1::uuid AND rev=$2 AND status='failed'`,
			attempt.ID, attempt.Rev+1); got != 1 {
			t.Fatalf("row changed after zero-match update = %d, want unchanged rev %d", got, attempt.Rev+1)
		}
		// Wrong call id or generation never matches.
		for _, mutate := range []func(*ConditionalExternalAttemptUpdate){
			func(u *ConditionalExternalAttemptUpdate) { u.CallID = uuid.NewString() },
			func(u *ConditionalExternalAttemptUpdate) { u.Generation = 4 },
			func(u *ConditionalExternalAttemptUpdate) { u.At = env.now.Add(SplitLayerTimeout + time.Second) },
		} {
			bad := update
			bad.ExpectedRev = attempt.Rev + 1
			bad.Status = SplitAttemptStatusSucceeded
			bad.ErrorCode = ""
			mutate(&bad)
			if err := env.batches.RunSplitTx(ctx, before.Scope, nil, func(txCtx context.Context, tx SplitTx) *Error {
				var cerr *Error
				matched, cerr = tx.ConditionalUpdateAttempt(txCtx, bad)
				return cerr
			}); err != nil {
				t.Fatalf("mismatched conditional update tx: %+v", err)
			}
			if matched {
				t.Fatalf("mismatched conditional update matched: %+v", bad)
			}
		}
	})

	t.Run("transient write-back denial drops then unmodified attempt applies once", func(t *testing.T) {
		env := newSplitExternalPGBridgeEnv(t, pool, ctx)
		batch := env.createLayered(t, "PG permission drop", 1)
		job := env.claim(t)
		if err := env.bridge.BeginCall(ctx, job); err != nil {
			t.Fatalf("BeginCall: %v", err)
		}
		before := env.getBatch(t, batch.ID)
		validOutput := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Applied After Permission"),
		})
		env.bridge.RevalidateWriteBack = func(context.Context, SplitExternalCallFacts) *Error {
			return newError(http.StatusServiceUnavailable, "SPLIT_LLM_UNAVAILABLE", "write-back temporarily unavailable", "executor")
		}
		if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
			t.Fatalf("transient denied PG write-back: %v", err)
		}
		if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedMismatch, "SPLIT_LLM_UNAVAILABLE"); got != 1 {
			t.Fatalf("PG transient permission drop audits = %d, want 1", got)
		}
		afterDenied := env.getBatch(t, batch.ID)
		if afterDenied.Rev != before.Rev || len(afterDenied.Nodes) != 0 ||
			splitExtAttemptRec(t, afterDenied, SplitKindEpic, 1).Status != SplitAttemptStatusRunning {
			t.Fatalf("PG permission denial mutated batch/attempt: %+v", afterDenied)
		}
		env.bridge.RevalidateWriteBack = nil
		if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
			t.Fatalf("valid PG write-back: %v", err)
		}
		applied := env.getBatch(t, batch.ID)
		if applied.Status != SplitBatchStatusReview || len(applied.Nodes) != 1 ||
			splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 1 {
			t.Fatalf("PG applied state = status:%s nodes:%d", applied.Status, len(applied.Nodes))
		}
		if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(validOutput), UsageKnown: true, CostMicros: 1}); err != nil {
			t.Fatalf("duplicate PG write-back: %v", err)
		}
		afterDup := env.getBatch(t, batch.ID)
		if afterDup.Rev != applied.Rev ||
			splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 1 {
			t.Fatalf("duplicate PG write-back mutated batch rev:%d->%d", applied.Rev, afterDup.Rev)
		}
		if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
			t.Fatalf("PG duplicate drop audits = %d, want 1", got)
		}
	})

	t.Run("BeginCall after deadline times out without send", func(t *testing.T) {
		env := newSplitExternalPGBridgeEnv(t, pool, ctx)
		batch := env.createLayered(t, "PG begin expired", 1)
		job := env.claim(t)
		env.advance(SplitLayerTimeout + time.Second)
		if err := env.bridge.BeginCall(ctx, job); !errors.Is(err, splitllm.ErrDeadline) {
			t.Fatalf("expired PG BeginCall = %v, want ErrDeadline", err)
		}
		if job.AttemptRev != 1 {
			t.Fatalf("expired PG BeginCall advanced AttemptRev = %d, want 1", job.AttemptRev)
		}
		if err := env.bridge.Ack(ctx, *job, splitllm.ErrDeadline); err != nil {
			t.Fatalf("expired PG Ack: %v", err)
		}
		rec := env.getBatch(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
			attempt.ErrorCode != SplitAttemptErrorTimeout ||
			splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 0 {
			t.Fatalf("expired PG BeginCall state = batch:%s attempt:%+v", rec.Status, attempt)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox WHERE id=$1::uuid AND status='sent' AND attempt=1`, job.ID); got != 1 {
			t.Fatalf("expired PG outbox sent rows = %d, want 1", got)
		}
	})
}

func TestPGSplitExternalBridgeRevocationInvalidatesAttempt(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	env := newSplitExternalPGBridgeEnv(t, pool, ctx)
	batch := env.createLayered(t, "PG external revocation invalidation", 1)
	job := env.claim(t)
	env.policies.Add(Policy{
		ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
	})
	invoker := &splitExtFakeInvoker{}
	worker := env.newBridgeWorker(invoker)
	if err := worker.Process(ctx, *job); !errors.Is(err, splitllm.ErrSendDenied) {
		t.Fatalf("Process = %v, want ErrSendDenied", err)
	}
	if invoker.count() != 0 {
		t.Fatalf("provider invocations = %d, want 0", invoker.count())
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='failed'`, batch.ID); got != 1 {
		t.Fatalf("failed batch rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND step='epic' AND attempt=1 AND status='failed' AND error_code=$2`,
		batch.ID, SplitAttemptErrorFailed); got != 1 {
		t.Fatalf("failed attempt rows = %d, want 1", got)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id=o.event_id
		WHERE e.tenant_id=$1::uuid AND e.stream=$2 AND o.destination=$3 AND o.status='sent' AND o.attempt=1`,
		env.tenantA, SplitLayerStreamPrefix+batch.ID, SplitExternalGenerateOutboxDestination); got != 1 {
		t.Fatalf("sent revoked outbox rows = %d, want 1", got)
	}
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Revoked Late Epic"),
	})
	if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("revoked late write-back: %v", err)
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 0 {
		t.Fatalf("late revoked node rows = %d, want 0", got)
	}
}

func TestPGSplitExternalBridgeDefinitiveRevocationCannotReuseOldResult(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)
	env := newSplitExternalPGBridgeEnv(t, pool, ctx)
	batch := env.createLayered(t, "PG external definitive revocation", 1)
	job := env.claim(t)
	if err := env.bridge.BeginCall(ctx, job); err != nil {
		t.Fatalf("BeginCall: %v", err)
	}
	savedPolicies, err := env.policies.ListByTenant(ctx, env.tenantA)
	if err != nil {
		t.Fatalf("save policies: %v", err)
	}
	env.policies.Add(Policy{
		ID: uuid.NewString(), TenantID: env.tenantA, Scope: env.projAScope(),
		Action: PermEpicCreate, SubjectKind: SubjectAgent, SubjectID: env.agent1, Effect: EffectDeny,
	})
	env.bridge.RevalidateWriteBack = func(ctx context.Context, facts SplitExternalCallFacts) *Error {
		return env.adapter.RevalidateSplitExternalCall(ctx, facts, "writeback")
	}
	out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "PG Revoked Old Result Epic"),
	})
	if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("definitive revoked PG write-back: %v", err)
	}
	revoked := env.getBatch(t, batch.ID)
	attempt := splitExtAttemptRec(t, revoked, SplitKindEpic, 1)
	if revoked.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
		attempt.ErrorCode != SplitAttemptErrorFailed || len(revoked.Nodes) != 0 {
		t.Fatalf("definitive revocation state = batch:%s attempt:%+v nodes:%d", revoked.Status, attempt, len(revoked.Nodes))
	}
	if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 0 {
		t.Fatalf("revoked PG node rows = %d, want 0", got)
	}
	if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerFailed) != 1 {
		t.Fatal("definitive revocation failure audit missing")
	}

	// Restoring the permission must not revive the invalidated attempt or let
	// the old provider result apply.
	env.policies.Replace(savedPolicies)
	if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
		t.Fatalf("old result after permission restore: %v", err)
	}
	afterRestore := env.getBatch(t, batch.ID)
	afterRestoreAttempt := splitExtAttemptRec(t, afterRestore, SplitKindEpic, 1)
	if afterRestore.Rev != revoked.Rev || afterRestore.Status != SplitBatchStatusFailed ||
		afterRestoreAttempt.Status != SplitAttemptStatusFailed ||
		afterRestoreAttempt.CallID != job.CallID || len(afterRestore.Nodes) != 0 {
		t.Fatalf("restored permission reused old result: rev:%d->%d status:%s attempt:%+v nodes:%d",
			revoked.Rev, afterRestore.Rev, afterRestore.Status, afterRestoreAttempt, len(afterRestore.Nodes))
	}
	if got := splitExtAuditDrops(env.audit.Records(), batch.ID, SplitLayerDispositionDroppedDuplicate, "ATTEMPT_ALREADY_TERMINAL"); got != 1 {
		t.Fatalf("old result after restore drop audits = %d, want 1", got)
	}

	// Only a manual retry creates a fresh attempt and call id.
	retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
	retryRec := env.getBatch(t, batch.ID)
	retryAttempt := splitExtAttemptRec(t, retryRec, SplitKindEpic, 2)
	if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
		retryAttempt.CallID == "" || retryAttempt.CallID == job.CallID ||
		!retryAttempt.Deadline.Equal(env.nowTime().Add(SplitLayerTimeout)) {
		t.Fatalf("manual retry after PG revocation = attempt:%+v batch=%s", retryAttempt, retry.Status)
	}
	job2 := env.claim(t)
	if job2.CallID != retryAttempt.CallID || job2.Attempt != 2 || job2.AttemptRev != 1 {
		t.Fatalf("claimed manual retry job = %+v, want call %s", job2, retryAttempt.CallID)
	}
	invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
		return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
			splitCandidateItem(SplitOrphanSource, "PG Manual Retry After Revocation Epic"),
		})), UsageKnown: true, CostMicros: 1}, nil
	}}
	worker := env.newBridgeWorker(invoker)
	if err := worker.Process(ctx, *job2); err != nil {
		t.Fatalf("process PG manual retry after revocation: %v", err)
	}
	final := env.getBatch(t, batch.ID)
	if final.Status != SplitBatchStatusReview || len(final.Nodes) != 1 ||
		splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID) != 1 ||
		invoker.count() != 1 {
		t.Fatalf("PG manual retry after revocation result = status:%s nodes:%d invoker:%d",
			final.Status, len(final.Nodes), invoker.count())
	}
}

func TestPGSplitExternalBridgeWriteBackDeadlineBoundary(t *testing.T) {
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
			pool, ctx := newTemplateIntegrationPool(t)
			env := newSplitExternalPGBridgeEnv(t, pool, ctx)
			// Keep the original outbox row leased past the deadline so the
			// manual retry's fresh row is the only claimable job.
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "PG external deadline boundary "+tc.name, 2)
			job := env.claim(t)
			if err := env.bridge.BeginCall(ctx, job); err != nil {
				t.Fatalf("BeginCall: %v", err)
			}
			env.advance(tc.beforeReview)
			env.bridge.RevalidateWriteBack = func(context.Context, SplitExternalCallFacts) *Error {
				env.advance(tc.duringReview)
				return nil
			}
			out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "PG Crossed Deadline Epic"),
			})
			if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("cross-deadline PG write-back: %v", err)
			}
			env.bridge.RevalidateWriteBack = nil
			rec := env.getBatch(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 {
				t.Fatalf("cross-deadline state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
			}
			if splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("cross-deadline result created next layer attempt: %+v", rec.Attempts)
			}
			if total, pending := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID); total != 1 || pending != 0 {
				t.Fatalf("cross-deadline outbox = total:%d pending:%d, want original only", total, pending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("cross-deadline timeout audit missing")
			}
			beforeStale := rec.Rev
			if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("stale cross-deadline replay: %v", err)
			}
			afterStale := env.getBatch(t, batch.ID)
			if afterStale.Rev != beforeStale || afterStale.Status != SplitBatchStatusFailed || len(afterStale.Nodes) != 0 {
				t.Fatalf("stale replay mutated timed out batch rev:%d->%d status:%s nodes:%d",
					beforeStale, afterStale.Rev, afterStale.Status, len(afterStale.Nodes))
			}

			retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
			retryRec := env.getBatch(t, batch.ID)
			retryAttempt := splitExtAttemptRec(t, retryRec, SplitKindEpic, 2)
			if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
				retryAttempt.CallID == "" || retryAttempt.CallID == job.CallID ||
				!retryAttempt.Deadline.Equal(env.nowTime().Add(SplitLayerTimeout)) {
				t.Fatalf("manual retry attempt = %+v batch=%s", retryAttempt, retry.Status)
			}
			if total, pending := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID); total != 2 || pending != 1 {
				t.Fatalf("manual retry outbox = total:%d pending:%d, want new retry row", total, pending)
			}
			if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("stale replay after manual retry: %v", err)
			}
			afterRetryStale := env.getBatch(t, batch.ID)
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
					splitCandidateItem(SplitOrphanSource, "PG Manual Retry Epic"),
				})), UsageKnown: true, CostMicros: 1}, nil
			}}
			worker := env.newBridgeWorker(invoker)
			if err := worker.Process(ctx, *job2); err != nil {
				t.Fatalf("process PG manual retry: %v", err)
			}
			recovered := env.getBatch(t, batch.ID)
			if invoker.count() != 1 || recovered.Status != SplitBatchStatusGenerating || len(recovered.Nodes) != 1 ||
				!splitExtHasAttempt(recovered, SplitKindStory, 1) {
				t.Fatalf("manual retry result = batch:%s nodes:%d invoker:%d attempts:%+v",
					recovered.Status, len(recovered.Nodes), invoker.count(), recovered.Attempts)
			}
		})
	}
}

func TestPGSplitExternalBridgeLockWaitDeadlineBoundary(t *testing.T) {
	cases := []struct {
		name    string
		advance time.Duration
	}{
		{"exact deadline", SplitLayerTimeout},
		{"past deadline", SplitLayerTimeout + time.Second},
	}
	for _, tc := range cases {
		t.Run("BeginCall lock wait "+tc.name, func(t *testing.T) {
			pool, ctx := newTemplateIntegrationPool(t)
			env := newSplitExternalPGBridgeEnv(t, pool, ctx)
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "PG lock wait BeginCall "+tc.name, 1)
			job := env.claim(t)
			lockTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin lock tx: %v", err)
			}
			if _, err := lockTx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
				splitBatchLockKey(env.tenantA, batch.ID)); err != nil {
				_ = lockTx.Rollback(ctx)
				t.Fatalf("acquire split batch lock: %v", err)
			}
			done := make(chan error, 1)
			go func() { done <- env.bridge.BeginCall(ctx, job) }()
			splitPGWaitAdvisoryWaiter(t, pool, ctx)
			env.advance(tc.advance)
			if err := lockTx.Rollback(ctx); err != nil {
				t.Fatalf("release split batch lock: %v", err)
			}
			beginErr := <-done
			if !errors.Is(beginErr, splitllm.ErrDeadline) {
				t.Fatalf("lock-wait BeginCall = %v, want ErrDeadline", beginErr)
			}
			if job.AttemptRev != 1 {
				t.Fatalf("lock-wait BeginCall advanced AttemptRev to %d, want 1", job.AttemptRev)
			}
			rec := env.getBatch(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 ||
				splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("lock-wait BeginCall state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
			}
			if total, pending := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID); total != 1 || pending != 0 {
				t.Fatalf("lock-wait BeginCall outbox = total:%d pending:%d, want original only", total, pending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("lock-wait BeginCall timeout audit missing")
			}
			retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
			retryAttempt := splitExtAttemptRec(t, env.getBatch(t, batch.ID), SplitKindEpic, 2)
			if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
				retryAttempt.CallID == job.CallID {
				t.Fatalf("manual retry after lock-wait timeout = attempt:%+v batch=%s", retryAttempt, retry.Status)
			}
		})

		t.Run("write-back lock wait "+tc.name, func(t *testing.T) {
			pool, ctx := newTemplateIntegrationPool(t)
			env := newSplitExternalPGBridgeEnv(t, pool, ctx)
			env.bridge.Lease = 10 * time.Minute
			batch := env.createLayered(t, "PG lock wait write-back "+tc.name, 2)
			job := env.claim(t)
			if err := env.bridge.BeginCall(ctx, job); err != nil {
				t.Fatalf("BeginCall: %v", err)
			}
			out := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
				splitCandidateItem(SplitOrphanSource, "PG Lock Wait Late Epic"),
			})
			in := splitExtResultInput(job, "succeeded", out, "", time.Time{})
			lockTx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin lock tx: %v", err)
			}
			if _, err := lockTx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
				splitBatchLockKey(env.tenantA, batch.ID)); err != nil {
				_ = lockTx.Rollback(ctx)
				t.Fatalf("acquire split batch lock: %v", err)
			}
			type applyOutcome struct {
				res *SplitLayerApplyResult
				err *Error
			}
			done := make(chan applyOutcome, 1)
			go func() {
				res, applyErr := env.sched.ApplyExternalLayerResult(ctx, in)
				done <- applyOutcome{res: res, err: applyErr}
			}()
			splitPGWaitAdvisoryWaiter(t, pool, ctx)
			env.advance(tc.advance)
			if err := lockTx.Rollback(ctx); err != nil {
				t.Fatalf("release split batch lock: %v", err)
			}
			got := <-done
			if got.err != nil || got.res == nil || got.res.Disposition != SplitLayerDispositionDroppedLate ||
				got.res.Code != SplitAttemptErrorTimeout {
				t.Fatalf("lock-wait write-back = %+v err=%+v", got.res, got.err)
			}
			rec := env.getBatch(t, batch.ID)
			attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
			if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed ||
				attempt.ErrorCode != SplitAttemptErrorTimeout || len(rec.Nodes) != 0 ||
				splitExtHasAttempt(rec, SplitKindStory, 1) {
				t.Fatalf("lock-wait write-back state = batch:%s attempt:%+v nodes:%d", rec.Status, attempt, len(rec.Nodes))
			}
			if total, pending := splitPGOutboxCounts(t, pool, ctx, env.tenantA, batch.ID); total != 1 || pending != 0 {
				t.Fatalf("lock-wait write-back outbox = total:%d pending:%d, want original only", total, pending)
			}
			if splitExtAuditCount(env.audit.Records(), batch.ID, SplitAuditLayerTimeout) != 1 {
				t.Fatal("lock-wait write-back timeout audit missing")
			}
			beforeStale := rec.Rev
			if err := env.bridge.WriteBack(ctx, *job, splitllm.Result{ProviderStatus: 200, Output: []byte(out), UsageKnown: true, CostMicros: 1}); err != nil {
				t.Fatalf("stale lock-wait replay: %v", err)
			}
			afterStale := env.getBatch(t, batch.ID)
			if afterStale.Rev != beforeStale || afterStale.Status != SplitBatchStatusFailed || len(afterStale.Nodes) != 0 {
				t.Fatalf("stale replay mutated timed out batch rev:%d->%d status:%s nodes:%d",
					beforeStale, afterStale.Rev, afterStale.Status, len(afterStale.Nodes))
			}
			retry := env.generate(t, batch.ID, SplitKindEpic, splitExtIntPtr(1))
			retryAttempt := splitExtAttemptRec(t, env.getBatch(t, batch.ID), SplitKindEpic, 2)
			if retry.Status != SplitBatchStatusGenerating || retryAttempt.Status != SplitAttemptStatusPending ||
				retryAttempt.CallID == "" || retryAttempt.CallID == job.CallID {
				t.Fatalf("manual retry after lock-wait write-back = attempt:%+v batch=%s", retryAttempt, retry.Status)
			}
			job2 := env.claim(t)
			if job2.CallID != retryAttempt.CallID || job2.Attempt != 2 || job2.AttemptRev != 1 {
				t.Fatalf("claimed manual retry job = %+v, want call %s", job2, retryAttempt.CallID)
			}
			invoker := &splitExtFakeInvoker{invoke: func(context.Context, splitllm.Invocation) (splitllm.Result, error) {
				return splitllm.Result{ProviderStatus: 200, Output: []byte(splitCandidateJSON(t, SplitKindEpic, []map[string]any{
					splitCandidateItem(SplitOrphanSource, "PG Lock Wait Retry Epic"),
				})), UsageKnown: true, CostMicros: 1}, nil
			}}
			worker := env.newBridgeWorker(invoker)
			if err := worker.Process(ctx, *job2); err != nil {
				t.Fatalf("process manual retry after lock-wait write-back: %v", err)
			}
			recovered := env.getBatch(t, batch.ID)
			if invoker.count() != 1 || recovered.Status != SplitBatchStatusGenerating || len(recovered.Nodes) != 1 ||
				!splitExtHasAttempt(recovered, SplitKindStory, 1) {
				t.Fatalf("manual retry result = batch:%s nodes:%d invoker:%d attempts:%+v",
					recovered.Status, len(recovered.Nodes), invoker.count(), recovered.Attempts)
			}
		})
	}
}
