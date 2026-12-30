package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newSplitBatchPGEnv(t *testing.T, pool *pgxpool.Pool) *splitBatchTestEnv {
	t.Helper()
	return newSplitBatchTestEnv(t, func(deps *SplitDeps) {
		deps.Batches = NewPGSplitBatchStoreWithTx(pool, pool)
	})
}

func splitPGCount(t *testing.T, pool *pgxpool.Pool, ctx context.Context, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v\n%s", err, query)
	}
	return n
}

func TestPGSplitBatchStoreIntegration(t *testing.T) {
	pool, ctx := newTemplateIntegrationPool(t)

	t.Run("manual lifecycle persists edits receipts confirmation event and outbox", func(t *testing.T) {
		env := newSplitBatchPGEnv(t, pool)
		req, _ := env.eligibleRequirement("PG lifecycle split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		createBody := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		createKey := uuid.NewString()
		createRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(createKey, ""))
		batch := splitDecodeBatch(t, createRec, http.StatusCreated)
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE tenant_id=$1::uuid AND id=$2::uuid AND status='review' AND rev=1`, env.tenantA, batch.ID); got != 1 {
			t.Fatalf("split_batch row count = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE batch_id=$1::uuid AND key=$2`, batch.ID, createKey); got != 1 {
			t.Fatalf("create receipt rows = %d, want 1", got)
		}
		// Replay across a fresh service instance reads the persisted receipt.
		replayRec := env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(createBody), writeHeaders(createKey, ""))
		replay := splitDecodeBatch(t, replayRec, http.StatusCreated)
		if replayRec.Header().Get(HeaderReplayed) != "true" || replay.ID != batch.ID {
			t.Fatalf("PG create replay header=%q batch=%+v", replayRec.Header().Get(HeaderReplayed), replay)
		}

		initialTree := splitTestTreeEpicStory()
		treeKey := uuid.NewString()
		firstTree := splitDecodeBatch(t, env.putTree(t, batch, treeKey, initialTree, steps, false), http.StatusOK)
		if firstTree.Rev != 2 {
			t.Fatalf("first tree rev = %d", firstTree.Rev)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid`, batch.ID); got != 3 {
			t.Fatalf("node rows after first tree = %d, want 3", got)
		}
		treeReplay := splitDecodeBatch(t, env.putTree(t, batch, treeKey, initialTree, steps, false), http.StatusOK)
		if treeReplay.Rev != firstTree.Rev || treeReplay.TreeHash != firstTree.TreeHash {
			t.Fatalf("PG tree replay = %+v", treeReplay)
		}
		// Delete branch s2, edit s1 and add s3.
		nodes := splitTestTreeEpicStory()
		nodes[1].Fields.Title = "Story one edited"
		nodes = append(nodes[:2], splitTestNode("s3", "e1", SplitKindStory, "Story three"))
		edited := splitDecodeBatch(t, env.putTree(t, firstTree, uuid.NewString(), nodes, steps, false), http.StatusOK)
		if edited.Rev != 3 || len(edited.Nodes) != 3 {
			t.Fatalf("edited tree = %+v", edited)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s2'`, batch.ID); got != 0 {
			t.Fatalf("deleted node s2 rows = %d", got)
		}
		var editedFlag bool
		var origRaw, diffRaw []byte
		if err := pool.QueryRow(ctx, `SELECT edited, original_fields, diff FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s1'`, batch.ID).Scan(&editedFlag, &origRaw, &diffRaw); err != nil {
			t.Fatalf("load s1 node: %v", err)
		}
		var origFields SplitNodeFields
		if err := json.Unmarshal(origRaw, &origFields); err != nil || origFields.Title != "Story one" {
			t.Fatalf("s1 original_fields = %s err=%v", origRaw, err)
		}
		var diffMap map[string]any
		if err := json.Unmarshal(diffRaw, &diffMap); err != nil || len(diffMap) == 0 {
			t.Fatalf("s1 diff = %s err=%v", diffRaw, err)
		}
		if !editedFlag {
			t.Fatalf("s1 edited flag = false")
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s3'`, batch.ID); got != 1 {
			t.Fatalf("added node s3 rows = %d", got)
		}

		confirmKey := uuid.NewString()
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), edited, confirmKey, edited.TreeHash, edited.SnapshotHash, edited.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
			t.Fatalf("PG committed batch = %+v", committed)
		}
		var confirmedBy string
		var resultRaw []byte
		if err := pool.QueryRow(ctx, `SELECT confirmed_by::text, result FROM collab.split_batch WHERE id=$1::uuid AND status='committed'`, batch.ID).Scan(&confirmedBy, &resultRaw); err != nil {
			t.Fatalf("load committed row: %v", err)
		}
		if confirmedBy != env.memberA {
			t.Fatalf("confirmed_by = %s, want %s", confirmedBy, env.memberA)
		}
		var storedResult []SplitResultItem
		if err := json.Unmarshal(resultRaw, &storedResult); err != nil || len(storedResult) != 3 {
			t.Fatalf("stored result = %s err=%v", resultRaw, err)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE batch_id=$1::uuid`, batch.ID); got != 3 {
			t.Fatalf("origin rows = %d, want 3", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_node WHERE batch_id=$1::uuid AND target_id IS NOT NULL`, batch.ID); got != 3 {
			t.Fatalf("node target ids set = %d, want 3", got)
		}
		var eventID, stream, source, eventType string
		var payloadRaw []byte
		if err := pool.QueryRow(ctx, `SELECT id::text, stream, source, type, payload FROM collab.event WHERE tenant_id=$1::uuid AND stream=$2 AND source='split'`, env.tenantA, "split:"+batch.ID).Scan(&eventID, &stream, &source, &eventType, &payloadRaw); err != nil {
			t.Fatalf("load confirmation event: %v", err)
		}
		if eventType != "split.confirmed" {
			t.Fatalf("event type = %q", eventType)
		}
		var payload map[string]any
		if err := json.Unmarshal(payloadRaw, &payload); err != nil {
			t.Fatalf("decode event payload: %v", err)
		}
		if payload["confirmed_by"] != env.memberA {
			t.Fatalf("event confirmed_by = %v", payload["confirmed_by"])
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox WHERE event_id=$1::uuid AND destination=$2 AND status='pending' AND attempt=0`, eventID, SplitOutboxDestination); got != 1 {
			t.Fatalf("outbox rows = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE batch_id=$1::uuid AND operation=$2 AND key=$3`, batch.ID, SplitReceiptOperationConfirmPrefix+batch.ID, confirmKey); got != 1 {
			t.Fatalf("confirm receipt rows = %d", got)
		}

		// Replay and frozen new key return the persisted result without new rows.
		replayConfirm := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), edited, confirmKey, edited.TreeHash, edited.SnapshotHash, edited.Rev), http.StatusOK)
		if replayConfirm.Result[0].ID != committed.Result[0].ID {
			t.Fatalf("PG confirm replay = %+v", replayConfirm)
		}
		frozenKey := uuid.NewString()
		frozen := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), committed, frozenKey, committed.TreeHash, committed.SnapshotHash, committed.Rev), http.StatusOK)
		if frozen.Result[2].ID != committed.Result[2].ID {
			t.Fatalf("PG frozen confirm = %+v", frozen)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE batch_id=$1::uuid`, batch.ID); got != 3 {
			t.Fatalf("origin rows after frozen confirm = %d, want 3", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND stream=$2`, env.tenantA, "split:"+batch.ID); got != 1 {
			t.Fatalf("event rows after frozen confirm = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox WHERE event_id=$1::uuid`, eventID); got != 1 {
			t.Fatalf("outbox rows after frozen confirm = %d, want 1", got)
		}

		// The committed-node guard trigger freezes rows.
		if _, err := pool.Exec(ctx, `UPDATE collab.split_node SET fields = '{"title":"tampered"}'::jsonb WHERE batch_id=$1::uuid AND local_id='e1'`, batch.ID); err == nil {
			t.Fatalf("updating a committed split node succeeded")
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s1'`, batch.ID); err == nil {
			t.Fatalf("deleting a committed split node succeeded")
		}
	})

	t.Run("last node failure and fault injection roll back PG transaction", func(t *testing.T) {
		env := newSplitBatchPGEnv(t, pool)
		req, _ := env.eligibleRequirement("PG rollback split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory), splitManualStep(SplitKindIssue)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStoryIssue(), steps, false), http.StatusOK)
		originsBefore := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id=$1::uuid AND batch_id=$2::uuid`, env.tenantA, batch.ID)
		eventsBefore := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid`, env.tenantA)
		receiptsBefore := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE tenant_id=$1::uuid`, env.tenantA)

		env.writers[SplitKindIssue].FailOn("i1")
		confirmKey := uuid.NewString()
		failed := env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev)
		assertError(t, failed, http.StatusServiceUnavailable, "WRITER_FAILED")
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id=$1::uuid AND batch_id=$2::uuid`, env.tenantA, batch.ID); got != originsBefore {
			t.Fatalf("origins after PG rollback = %d, want %d", got, originsBefore)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid`, env.tenantA); got != eventsBefore {
			t.Fatalf("events after PG rollback = %d, want %d", got, eventsBefore)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE tenant_id=$1::uuid`, env.tenantA); got != receiptsBefore {
			t.Fatalf("receipts after PG rollback = %d, want %d", got, receiptsBefore)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_batch WHERE id=$1::uuid AND status='review' AND rev=$2`, batch.ID, review.Rev); got != 1 {
			t.Fatalf("batch row mutated after PG rollback")
		}
		pgFailureAudits := splitBatchFindAudit(env.audit.Records(), batch.ID, "failed", "confirm")
		if len(pgFailureAudits) == 0 {
			t.Fatalf("missing PG confirm failure audit: %+v", env.audit.Records())
		}
		pgLastFailure := pgFailureAudits[len(pgFailureAudits)-1]
		if pgLastFailure.Metadata["rollback"] != true || pgLastFailure.Metadata["outcome"] != splitConfirmAuditRolledBack || pgLastFailure.Metadata["code"] != "WRITER_FAILED" {
			t.Fatalf("PG failure audit metadata = %+v", pgLastFailure.Metadata)
		}
		env.writers[SplitKindIssue].ClearFailures()
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, confirmKey, review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
			t.Fatalf("PG retry commit = %+v", committed)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id=$1::uuid AND batch_id=$2::uuid`, env.tenantA, batch.ID); got != originsBefore+3 {
			t.Fatalf("origins after retry = %d, want %d", got, originsBefore+3)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid`, env.tenantA); got != eventsBefore+1 {
			t.Fatalf("events after retry = %d, want %d", got, eventsBefore+1)
		}

		// Fault injected before commit rolls back already created origins.
		req2, _ := env.eligibleRequirement("PG fault split", nil)
		options2 := env.optionsSnapshot(t, SplitSourceRequirement, req2.ID, humanP(env.memberA))
		batch2 := env.seedManualBatch(t, SplitSourceRequirement, req2.ID, req2.Rev, options2.SnapshotHash, steps, false)
		review2 := splitDecodeBatch(t, env.putTree(t, batch2, uuid.NewString(), splitTestTreeEpicStoryIssue(), steps, false), http.StatusOK)
		env.faults.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmBeforeCommit}, nil)
		faultKey := uuid.NewString()
		faulted := env.confirmBatch(t, humanP(env.memberA), review2, faultKey, review2.TreeHash, review2.SnapshotHash, review2.Rev)
		assertError(t, faulted, http.StatusServiceUnavailable, "FAULT_INJECTED")
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id=$1::uuid AND batch_id=$2::uuid`, env.tenantA, batch2.ID); got != 0 {
			t.Fatalf("origins after before_commit fault = %d, want 0", got)
		}
		env.faults.Clear()
		faultRetry := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review2, faultKey, review2.TreeHash, review2.SnapshotHash, review2.Rev), http.StatusOK)
		if faultRetry.Status != SplitBatchStatusCommitted || len(faultRetry.Result) != 3 {
			t.Fatalf("fault retry = %+v", faultRetry)
		}
	})

	t.Run("concurrent same key serializes through advisory locks", func(t *testing.T) {
		env := newSplitBatchPGEnv(t, pool)
		req, _ := env.eligibleRequirement("PG concurrent split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		review := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), splitTestTreeEpicStory(), steps, false), http.StatusOK)

		const workers = 6
		key := uuid.NewString()
		type result struct {
			status int
			batch  SplitBatch
			body   string
		}
		out := make([]result, workers)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				rec := env.confirmBatch(t, humanP(env.memberA), review, key, review.TreeHash, review.SnapshotHash, review.Rev)
				r := result{status: rec.Code, body: rec.Body.String()}
				if rec.Code == http.StatusOK {
					body := map[string]any{}
					_ = json.Unmarshal(rec.Body.Bytes(), &body)
					raw, _ := json.Marshal(body["data"])
					_ = json.Unmarshal(raw, &r.batch)
				}
				out[idx] = r
			}(i)
		}
		close(start)
		wg.Wait()
		var first []SplitResultItem
		for i, r := range out {
			if r.status != http.StatusOK || len(r.batch.Result) != 3 {
				t.Fatalf("worker %d status=%d body=%s", i, r.status, r.body)
			}
			if first == nil {
				first = r.batch.Result
			}
			for j := range first {
				if r.batch.Result[j].ID != first[j].ID {
					t.Fatalf("worker %d result %+v differs from %+v", i, r.batch.Result, first)
				}
			}
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_origin WHERE tenant_id=$1::uuid AND batch_id=$2::uuid`, env.tenantA, batch.ID); got != 3 {
			t.Fatalf("PG concurrent origins = %d, want 3", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND stream=$2`, env.tenantA, "split:"+batch.ID); got != 1 {
			t.Fatalf("PG concurrent events = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND destination=$2 AND event_id IN (SELECT id FROM collab.event WHERE stream=$3)`, env.tenantA, SplitOutboxDestination, "split:"+batch.ID); got != 1 {
			t.Fatalf("PG concurrent outbox = %d, want 1", got)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_receipt WHERE tenant_id=$1::uuid AND operation=$2 AND key=$3`, env.tenantA, SplitReceiptOperationConfirmPrefix+batch.ID, key); got != 1 {
			t.Fatalf("PG concurrent receipts = %d, want 1", got)
		}
		if len(env.writers[SplitKindEpic].Calls()) != 1 || len(env.writers[SplitKindStory].Calls()) != 2 {
			t.Fatalf("PG concurrent writer calls epic=%d story=%d", len(env.writers[SplitKindEpic].Calls()), len(env.writers[SplitKindStory].Calls()))
		}
	})

	t.Run("agent attempts persist and cancel and confirmation event carries run ids", func(t *testing.T) {
		env := newSplitBatchPGEnv(t, pool)
		req, _ := env.eligibleRequirement("PG agent split", nil)
		env.addAgent(SplitAgentCandidate{
			ID: env.agentA, Name: "Epic builder", TenantID: env.tenantA, WorkspaceID: env.wsA1,
			ScopeType: "workspace", ScopeID: env.wsA1, LifecycleStatus: "active",
			Visibility: "workspace", RestrictedCapable: true,
		})
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitAgentStep(SplitKindEpic, env.agentA)}
		body := map[string]any{
			"source":           map[string]any{"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev},
			"snapshot_hash":    options.SnapshotHash,
			"steps":            steps,
			"include_children": false,
		}
		created := splitDecodeBatch(t, env.do(http.MethodPost, APIPrefix+"/split/batches", humanP(env.memberA), jsonBody(body), writeHeaders(uuid.NewString(), "")), http.StatusAccepted)
		if created.Status != SplitBatchStatusGenerating || len(created.Attempts) != 1 || created.Attempts[0].RunID == nil {
			t.Fatalf("PG agent create = %+v", created)
		}
		runID := *created.Attempts[0].RunID
		var step, status, runIDCol string
		var attemptNo int
		if err := pool.QueryRow(ctx, `SELECT step, attempt, status, COALESCE(run_id::text,'') FROM collab.split_attempt WHERE batch_id=$1::uuid`, created.ID).Scan(&step, &attemptNo, &status, &runIDCol); err != nil {
			t.Fatalf("load PG attempt: %v", err)
		}
		if step != SplitKindEpic || attemptNo != 1 || status != SplitAttemptStatusRunning || runIDCol != runID {
			t.Fatalf("PG attempt row = step=%q attempt=%d status=%q run=%q", step, attemptNo, status, runIDCol)
		}
		cancelled := splitDecodeBatch(t, env.do(http.MethodPost, splitBatchPath(created.ID)+"/cancel", humanP(env.memberA), "{}", writeHeaders(uuid.NewString(), "1")), http.StatusOK)
		if cancelled.Status != SplitBatchStatusReview || cancelled.Rev != 2 || cancelled.Attempts[0].Status != SplitAttemptStatusCancelled {
			t.Fatalf("PG cancel = %+v", cancelled)
		}
		if got := splitPGCount(t, pool, ctx, `SELECT count(*) FROM collab.split_attempt WHERE batch_id=$1::uuid AND status='cancelled'`, created.ID); got != 1 {
			t.Fatalf("cancelled attempt rows = %d", got)
		}
		review := splitDecodeBatch(t, env.putTree(t, cancelled, uuid.NewString(), []SplitNode{splitTestNode("e1", "", SplitKindEpic, "Epic one")}, steps, false), http.StatusOK)
		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), review, uuid.NewString(), review.TreeHash, review.SnapshotHash, review.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 1 {
			t.Fatalf("PG agent commit = %+v", committed)
		}
		var payloadRaw []byte
		if err := pool.QueryRow(ctx, `SELECT payload FROM collab.event WHERE tenant_id=$1::uuid AND stream=$2`, env.tenantA, "split:"+created.ID).Scan(&payloadRaw); err != nil {
			t.Fatalf("load agent event: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(payloadRaw, &payload); err != nil {
			t.Fatalf("decode agent event: %v", err)
		}
		runs := splitAuditStringList(payload["run_ids"])
		if len(runs) != 1 || runs[0] != runID {
			t.Fatalf("PG event run_ids = %v, want %s", runs, runID)
		}
	})

	t.Run("consecutive edit revert confirm persist net diff and historical edited flag", func(t *testing.T) {
		env := newSplitBatchPGEnv(t, pool)
		req, _ := env.eligibleRequirement("PG revert split", nil)
		options := env.optionsSnapshot(t, SplitSourceRequirement, req.ID, humanP(env.memberA))
		steps := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
		batch := env.seedManualBatch(t, SplitSourceRequirement, req.ID, req.Rev, options.SnapshotHash, steps, false)
		original := splitTestTreeEpicStory()
		first := splitDecodeBatch(t, env.putTree(t, batch, uuid.NewString(), original, steps, false), http.StatusOK)
		editTree := func(title, reason string) []SplitNode {
			nodes := splitTestTreeEpicStory()
			nodes[1].Fields.Title = title
			nodes[1].Fields.Description = title + " description"
			nodes[1].Reason = reason
			return nodes
		}
		second := splitDecodeBatch(t, env.putTree(t, first, uuid.NewString(), editTree("Story B", "reason B"), steps, false), http.StatusOK)
		third := splitDecodeBatch(t, env.putTree(t, second, uuid.NewString(), editTree("Story C", "reason C"), steps, false), http.StatusOK)

		var editedFlag bool
		var reason string
		var fieldsRaw, origRaw, diffRaw []byte
		loadNode := func() {
			t.Helper()
			if err := pool.QueryRow(ctx, `SELECT edited, reason, fields, original_fields, diff FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s1'`, batch.ID).Scan(&editedFlag, &reason, &fieldsRaw, &origRaw, &diffRaw); err != nil {
				t.Fatalf("load s1 node: %v", err)
			}
		}
		loadNode()
		var fields SplitNodeFields
		var origFields SplitNodeFields
		var diffMap map[string]any
		if err := json.Unmarshal(fieldsRaw, &fields); err != nil || fields.Title != "Story C" {
			t.Fatalf("s1 fields after second edit = %s err=%v", fieldsRaw, err)
		}
		if err := json.Unmarshal(origRaw, &origFields); err != nil || origFields.Title != "Story one" {
			t.Fatalf("s1 original_fields after second edit = %s err=%v", origRaw, err)
		}
		if err := json.Unmarshal(diffRaw, &diffMap); err != nil {
			t.Fatalf("s1 diff after second edit = %s err=%v", diffRaw, err)
		}
		titleDiff, _ := diffMap["title"].(map[string]any)
		reasonDiff, _ := diffMap["reason"].(map[string]any)
		if !editedFlag || reason != "reason C" || titleDiff["from"] != "Story one" || titleDiff["to"] != "Story C" || reasonDiff["from"] != "test reason" || reasonDiff["to"] != "reason C" {
			t.Fatalf("PG consecutive edit metadata edited=%v reason=%q diff=%+v", editedFlag, reason, diffMap)
		}

		reverted := splitDecodeBatch(t, env.putTree(t, third, uuid.NewString(), original, steps, false), http.StatusOK)
		loadNode()
		diffMap = nil
		if err := json.Unmarshal(diffRaw, &diffMap); err != nil || len(diffMap) != 0 {
			t.Fatalf("PG reverted diff = %s err=%v", diffRaw, err)
		}
		if err := json.Unmarshal(fieldsRaw, &fields); err != nil || fields.Title != "Story one" {
			t.Fatalf("PG reverted fields = %s err=%v", fieldsRaw, err)
		}
		if !editedFlag || reason != "test reason" {
			t.Fatalf("PG reverted row edited=%v reason=%q", editedFlag, reason)
		}

		// A wrong tree hash is rejected before transaction start and must not
		// be audited as a rollback.
		badRec := env.confirmBatch(t, humanP(env.memberA), reverted, uuid.NewString(), strings.Repeat("a", 64), reverted.SnapshotHash, reverted.Rev)
		assertError(t, badRec, http.StatusUnprocessableEntity, CodeInvalidTree)
		audits := splitBatchFindAudit(env.audit.Records(), batch.ID, "failed", "confirm")
		if len(audits) == 0 {
			t.Fatalf("missing PG rejection audit: %+v", env.audit.Records())
		}
		last := audits[len(audits)-1]
		if last.Metadata["rollback"] != false || last.Metadata["outcome"] != splitConfirmAuditRejected || last.Metadata["code"] != CodeInvalidTree {
			t.Fatalf("PG rejection audit metadata = %+v", last.Metadata)
		}

		committed := splitDecodeBatch(t, env.confirmBatch(t, humanP(env.memberA), reverted, uuid.NewString(), reverted.TreeHash, reverted.SnapshotHash, reverted.Rev), http.StatusOK)
		if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 3 {
			t.Fatalf("PG revert commit = %+v", committed)
		}
		loadNode()
		diffMap = nil
		if err := json.Unmarshal(diffRaw, &diffMap); err != nil || len(diffMap) != 0 {
			t.Fatalf("PG committed diff = %s err=%v", diffRaw, err)
		}
		if err := json.Unmarshal(origRaw, &origFields); err != nil || origFields.Title != "Story one" {
			t.Fatalf("PG committed original_fields = %s err=%v", origRaw, err)
		}
		if !editedFlag || reason != "test reason" {
			t.Fatalf("PG committed metadata edited=%v reason=%q", editedFlag, reason)
		}
		var targetID string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(target_id::text,'') FROM collab.split_node WHERE batch_id=$1::uuid AND local_id='s1'`, batch.ID).Scan(&targetID); err != nil || targetID == "" {
			t.Fatalf("PG committed target_id = %q err=%v", targetID, err)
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
			t.Fatalf("PG story writer request after revert = %+v", storyCall)
		}
	})

	t.Run("source locker locks requirement chain in fixed order", func(t *testing.T) {
		tenant := pgActor(37901)
		workspace := pgActor(37902)
		project := pgActor(37903)
		actor := pgActor(37904)
		templateID := pgActor(37910)
		reqID := pgActor(37911)
		baselineID := pgActor(37912)
		epicID := pgActor(37913)
		solutionID := pgActor(37914)
		storyID := pgActor(37915)
		issueID := pgActor(37916)
		linkID := pgActor(37917)
		scopeCols := `tenant_id, scope_kind, workspace_id, project_id, scope_key, created_by, updated_by`
		scopeVals := `$1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, $4::uuid, $4::uuid`
		if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS public.issue (id UUID PRIMARY KEY)`); err != nil {
			t.Fatalf("create public.issue: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO public.issue (id) VALUES ($1::uuid)`, issueID); err != nil {
			t.Fatalf("insert public issue: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.template (
			id, `+scopeCols+`, rev, type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json
		) VALUES ($5::uuid, `+scopeVals+`, 1, 'requirement', 'locker template', 1, 'active', '[]', '[]', '[]', '[]', '[]')`,
			tenant, workspace, project, actor, templateID); err != nil {
			t.Fatalf("insert template: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.requirement (
			id, `+scopeCols+`, rev, type, template_id, template_version, template_rev, title, state
		) VALUES ($5::uuid, `+scopeVals+`, 1, 'requirement', $6::uuid, 1, 1, 'locker requirement', 'in_development')`,
			tenant, workspace, project, actor, reqID, templateID); err != nil {
			t.Fatalf("insert requirement: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.baseline (
			id, `+scopeCols+`, rev, requirement_id, no, state, title, snapshot, target, confirmed_by, confirmed_at
		) VALUES ($5::uuid, `+scopeVals+`, 1, $6::uuid, 1, 'confirmed', 'baseline', '{}'::jsonb, 'baseline_confirmed', $4::uuid, now())`,
			tenant, workspace, project, actor, baselineID, reqID); err != nil {
			t.Fatalf("insert baseline: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.epic (
			id, `+scopeCols+`, rev, code, title, state, baseline_id, requirement_id
		) VALUES ($5::uuid, `+scopeVals+`, 1, 'E-LOCK-1', 'locker epic', 'in_development', $6::uuid, $7::uuid)`,
			tenant, workspace, project, actor, epicID, baselineID, reqID); err != nil {
			t.Fatalf("insert epic: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.solution (
			id, `+scopeCols+`, rev, epic_id, type, no, tag, reason
		) VALUES ($5::uuid, `+scopeVals+`, 1, $6::uuid, 'product', '1', 'P-LOCK-1', 'locker solution')`,
			tenant, workspace, project, actor, solutionID, epicID); err != nil {
			t.Fatalf("insert solution: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.story (
			id, `+scopeCols+`, rev, epic_id, type, title, state, baseline_id
		) VALUES ($5::uuid, `+scopeVals+`, 1, $6::uuid, 'user_story', 'locker story', 'in_development', $7::uuid)`,
			tenant, workspace, project, actor, storyID, epicID, baselineID); err != nil {
			t.Fatalf("insert story: %v", err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO collab.work_link (
			id, `+scopeCols+`, rev, story_id, issue_id, is_primary
		) VALUES ($5::uuid, `+scopeVals+`, 1, $6::uuid, $7::uuid, true)`,
			tenant, workspace, project, actor, linkID, storyID, issueID); err != nil {
			t.Fatalf("insert work_link: %v", err)
		}

		locker := NewPGSplitSourceLocker(pool)
		store := NewPGSplitBatchStoreWithTx(pool, pool)
		scope := Scope{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: workspace, ProjectID: project}
		locked := false
		txErr := store.RunSplitTx(ctx, scope, nil, func(txCtx context.Context, _ SplitTx) *Error {
			if err := locker.LockSplitSource(txCtx, tenant, SplitSourceStory, storyID, baselineID); err != nil {
				return err
			}
			for _, q := range []struct {
				table string
				id    string
			}{
				{"public.issue", issueID},
				{"collab.work_link", linkID},
				{"collab.story", storyID},
				{"collab.solution", solutionID},
				{"collab.epic", epicID},
				{"collab.template", templateID},
				{"collab.baseline", baselineID},
				{"collab.requirement", reqID},
			} {
				query := fmt.Sprintf(`SELECT 1 FROM %s WHERE id = $1::uuid FOR UPDATE NOWAIT`, q.table)
				var one int
				if err := pool.QueryRow(txCtx, query, q.id).Scan(&one); err == nil {
					return newError(500, "LOCK_NOT_HELD", "expected lock on "+q.table, q.table)
				}
			}
			locked = true
			return nil
		})
		if txErr != nil {
			t.Fatalf("locker transaction: %+v", txErr)
		}
		if !locked {
			t.Fatalf("locker assertions did not run")
		}
		// After commit the rows are unlocked.
		var one int
		if err := pool.QueryRow(ctx, `SELECT 1 FROM collab.story WHERE id = $1::uuid FOR UPDATE NOWAIT`, storyID).Scan(&one); err != nil {
			t.Fatalf("story remained locked after commit: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.work_link WHERE id = $1::uuid`, linkID); err != nil {
			t.Fatalf("cleanup work_link: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.story WHERE id = $1::uuid`, storyID); err != nil {
			t.Fatalf("cleanup story: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.solution WHERE id = $1::uuid`, solutionID); err != nil {
			t.Fatalf("cleanup solution: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.epic WHERE id = $1::uuid`, epicID); err != nil {
			t.Fatalf("cleanup epic: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.baseline WHERE id = $1::uuid`, baselineID); err != nil {
			t.Fatalf("cleanup baseline: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.requirement WHERE id = $1::uuid`, reqID); err != nil {
			t.Fatalf("cleanup requirement: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM collab.template WHERE id = $1::uuid`, templateID); err != nil {
			t.Fatalf("cleanup template: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM public.issue WHERE id = $1::uuid`, issueID); err != nil {
			t.Fatalf("cleanup public issue: %v", err)
		}
	})
}
