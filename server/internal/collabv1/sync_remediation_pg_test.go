package collabv1

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type completeFaultIdemStore struct {
	*PGIdempotencyStore
	failNext atomic.Bool
}

func (s *completeFaultIdemStore) Complete(ctx context.Context, namespace, key, fingerprint string, status int, contentType string, body []byte) *Error {
	if s.failNext.Swap(false) {
		return ErrInternal()
	}
	return s.PGIdempotencyStore.Complete(ctx, namespace, key, fingerprint, status, contentType, body)
}

func mountPGSyncTestRouter(t *testing.T, h *testHarness, pool *pgxpool.Pool, planningStore *PGPlanningStore, syncStore *PGSyncStore, idem IdempotencyStore, auditSink AuditSink) chi.Router {
	t.Helper()
	r := chi.NewRouter()
	policyStore := NewPGPolicyStore(pool)
	rt := Mount(r, Deps{
		Directory:      h.dir,
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    idem,
		Audit:          auditSink,
		Requirements:   NewPGRequirementReader(pool),
		ReleaseContent: h.contents,
		Planning:       planningStore,
		Sync:           syncStore,
	})
	rt.RegisterPolicyRoutes()
	rt.RegisterPlanningRoutes()
	rt.RegisterSyncRoutes()
	return r
}

func pgAuditCount(t *testing.T, pool *pgxpool.Pool, tenantID, action, result string) int {
	t.Helper()
	return pgCount(t, pool, `
		SELECT count(*) FROM public.audit_event
		WHERE tenant_id = $1::uuid AND action = $2 AND result = $3`, tenantID, action, result)
}

func loadOutboxState(t *testing.T, pool *pgxpool.Pool, eventID string) (string, int, int64, *time.Time) {
	t.Helper()
	var (
		status  string
		attempt int
		rev     int64
		lease   *time.Time
	)
	if err := pool.QueryRow(context.Background(), `
		SELECT status, attempt, rev, lease
		FROM collab.outbox
		WHERE event_id = $1::uuid AND destination = 'execution'`, eventID).
		Scan(&status, &attempt, &rev, &lease); err != nil {
		t.Fatalf("load outbox state for %s: %v", eventID, err)
	}
	return status, attempt, rev, lease
}

// Inner store transactions executed under the middleware request transaction
// must use savepoints: a failed inner operation rolls back only its own partial
// writes while a later audit/abort can still commit in the outer transaction.
func TestContextTxNestedRollbackUsesSavepoints(t *testing.T) {
	pool, _ := newPeoplePGPool(t)
	ctx := context.Background()
	tenantID := uuid.NewString()
	actorID := uuid.NewString()
	outer, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin outer request tx: %v", err)
	}
	txCtx := withContextTx(ctx, outer)
	bound := bindTxDB(pool)
	insertKey := func(tx pgx.Tx, key string) *Error {
		_, execErr := tx.Exec(txCtx, `
			INSERT INTO collab.request_key (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, created_at, updated_at, actor, key, hash, result
			) VALUES (gen_random_uuid(), $1::uuid, 'tenant', NULL, NULL, $1::uuid, 1,
				$2::uuid, $2::uuid, now(), now(), $2::uuid, $3, 'hash', '{}'::jsonb)`,
			tenantID, actorID, key)
		if execErr != nil {
			return ErrInternal()
		}
		return nil
	}
	if aerr := pgSyncWithTx(txCtx, bound, func(tx pgx.Tx) *Error {
		if aerr := insertKey(tx, "rolled-back"); aerr != nil {
			return aerr
		}
		return ErrInternal()
	}); aerr == nil {
		t.Fatalf("failed inner transaction returned nil error")
	}
	if aerr := pgSyncWithTx(txCtx, bound, func(tx pgx.Tx) *Error {
		return insertKey(tx, "committed")
	}); aerr != nil {
		t.Fatalf("successful inner transaction error = %+v", aerr)
	}
	if err := outer.Commit(ctx); err != nil {
		t.Fatalf("commit outer request tx: %v", err)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid AND key = 'rolled-back'`, tenantID); n != 0 {
		t.Fatalf("rolled-back inner write rows = %d, want 0", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid AND key = 'committed'`, tenantID); n != 1 {
		t.Fatalf("committed inner write rows = %d, want 1", n)
	}
}

// F: the idempotency reservation/result and all business writes share one
// transaction. A failure before Complete rolls back both, and replaying the
// same key/body/original If-Match executes once and then returns the stored
// response from another instance without KEY_REUSED or duplicate audit.
func TestSyncIntegrationPGIdempotencyCrashRecoveryAndSharedRoutes(t *testing.T) {
	h, pool, planningStore, syncStore := newSyncPGHarness(t)
	ensurePeoplePGAuditEventTable(t, pool)
	ctx := context.Background()
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Crash Recovery Target", "start_at": "2027-10-15T00:00:00Z",
	}), writeHeaders("sync-pg-f-target-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	eventID := iterData["sync_event_id"].(string)

	faultA := &completeFaultIdemStore{PGIdempotencyStore: NewPGIdempotencyStore(pool)}
	routerA := mountPGSyncTestRouter(t, h, pool, planningStore, syncStore, faultA, NewDBAuditSink(pool))
	faultB := &completeFaultIdemStore{PGIdempotencyStore: NewPGIdempotencyStore(pool)}
	routerB := mountPGSyncTestRouter(t, h, pool, planningStore, syncStore, faultB, NewDBAuditSink(pool))

	retryReason := "crash before response persistence"
	retryBody := peopleJSON(t, map[string]any{"reason": retryReason})
	retryHeaders := writeHeaders("sync-pg-f-retry", "1")
	auditBefore := pgAuditCount(t, pool, h.tenantA, string(PermSyncRetry), "success")
	keysBefore := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA)

	// Instance A fails while persisting the stored response after the handler
	// ran. The whole request transaction must roll back atomically.
	h.router = routerA
	faultA.failNext.Store(true)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry?"+projQuery, humanP(h.adminA), retryBody, retryHeaders)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if rec.Header().Get(HeaderReplayed) != "" {
		t.Fatalf("failed completion must not be marked replayed")
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusPending || sr.Attempt != 0 || sr.Rev != 1 || sr.LastError != nil {
		t.Fatalf("sync record after failed completion = %+v", sr)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "pending" || attempt != 0 || rev != 1 || lease != nil {
		t.Fatalf("outbox after failed completion = status:%s attempt:%d rev:%d lease:%v", status, attempt, rev, lease)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA); got != keysBefore {
		t.Fatalf("request_key rows after failed completion = %d, want %d", got, keysBefore)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermSyncRetry), "success"); got != auditBefore {
		t.Fatalf("retry success audit after failed completion = %d, want %d", got, auditBefore)
	}

	// Replaying the same key/body with the original If-Match executes once and
	// returns 202; no empty reservation is left behind to cause KEY_REUSED.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry?"+projQuery, humanP(h.adminA), retryBody, retryHeaders)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Fatalf("first successful retry after rollback must not be a replay")
	}
	first := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if first["event_id"] != eventID || first["attempt"] != float64(1) || first["scheduled_at"] == nil {
		t.Fatalf("first successful retry = %#v", first)
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusPending || sr.Attempt != 1 || sr.Rev != 2 {
		t.Fatalf("sync record after first successful retry = %+v", sr)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "pending" || attempt != 0 || rev != 2 || lease != nil {
		t.Fatalf("outbox after first successful retry = status:%s attempt:%d rev:%d lease:%v", status, attempt, rev, lease)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA); got != keysBefore+1 {
		t.Fatalf("request_key rows after success = %d, want %d", got, keysBefore+1)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermSyncRetry), "success"); got != auditBefore+1 {
		t.Fatalf("retry success audit after success = %d, want %d", got, auditBefore+1)
	}

	// Instance B replays the committed result after the request boundary,
	// proving the successful 202 is recoverable instead of KEY_REUSED.
	h.router = routerB
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry?"+projQuery, humanP(h.adminA), retryBody, retryHeaders)
	if rec.Code != http.StatusAccepted || rec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("cross-instance replay status=%d replayed=%q body=%s", rec.Code, rec.Header().Get(HeaderReplayed), rec.Body.String())
	}
	replayed := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if replayed["event_id"] != first["event_id"] || replayed["attempt"] != first["attempt"] || replayed["scheduled_at"] != first["scheduled_at"] {
		t.Fatalf("cross-instance replay data = %#v, first = %#v", replayed, first)
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Attempt != 1 || sr.Rev != 2 {
		t.Fatalf("replay mutated sync record = %+v", sr)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "pending" || attempt != 0 || rev != 2 || lease != nil {
		t.Fatalf("replay mutated outbox = status:%s attempt:%d rev:%d lease:%v", status, attempt, rev, lease)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA); got != keysBefore+1 {
		t.Fatalf("replay request_key rows = %d, want %d", got, keysBefore+1)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermSyncRetry), "success"); got != auditBefore+1 {
		t.Fatalf("replay audit count = %d, want %d", got, auditBefore+1)
	}

	// A shared non-sync write route uses the same outer transaction wiring:
	// nested store transactions join it and a failure before Complete leaves
	// no iteration, event, outbox, request_key, or audit rows behind.
	createBody := peopleJSON(t, map[string]any{
		"scope": projA, "name": "Shared Route Transaction Sprint", "start_at": "2027-11-01T00:00:00Z",
	})
	createHeaders := writeHeaders("sync-pg-f-shared-create", "")
	iterBefore := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA)
	eventBefore := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, h.tenantA)
	outboxBefore := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA)
	keyRowsBefore := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA)
	createAuditBefore := pgAuditCount(t, pool, h.tenantA, string(PermIterationCreate), "success")

	h.router = routerB
	faultB.failNext.Store(true)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), createBody, createHeaders)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != iterBefore {
		t.Fatalf("iteration rows after failed create = %d, want %d", got, iterBefore)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, h.tenantA); got != eventBefore {
		t.Fatalf("event rows after failed create = %d, want %d", got, eventBefore)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA); got != outboxBefore {
		t.Fatalf("outbox rows after failed create = %d, want %d", got, outboxBefore)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA); got != keyRowsBefore {
		t.Fatalf("request_key rows after failed create = %d, want %d", got, keyRowsBefore)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermIterationCreate), "success"); got != createAuditBefore {
		t.Fatalf("create success audit after failed create = %d, want %d", got, createAuditBefore)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid AND name = 'Shared Route Transaction Sprint'`, h.tenantA); got != 0 {
		t.Fatalf("failed create left iteration row: %d", got)
	}

	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), createBody, createHeaders)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Fatalf("first shared-route success after rollback must not be a replay")
	}
	created := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	createdIterID := created["id"].(string)
	createdEventID := created["sync_event_id"].(string)
	if createdIterID == "" || createdEventID == "" {
		t.Fatalf("shared-route create response = %#v", created)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != iterBefore+1 {
		t.Fatalf("iteration rows after successful create = %d, want %d", got, iterBefore+1)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, h.tenantA); got != eventBefore+1 {
		t.Fatalf("event rows after successful create = %d, want %d", got, eventBefore+1)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA); got != outboxBefore+1 {
		t.Fatalf("outbox rows after successful create = %d, want %d", got, outboxBefore+1)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, h.tenantA); got != keyRowsBefore+1 {
		t.Fatalf("request_key rows after successful create = %d, want %d", got, keyRowsBefore+1)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermIterationCreate), "success"); got != createAuditBefore+1 {
		t.Fatalf("create success audit after successful create = %d, want %d", got, createAuditBefore+1)
	}

	h.router = routerA
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), createBody, createHeaders)
	if rec.Code != http.StatusCreated || rec.Header().Get(HeaderReplayed) != "true" {
		t.Fatalf("cross-instance create replay status=%d replayed=%q body=%s", rec.Code, rec.Header().Get(HeaderReplayed), rec.Body.String())
	}
	replayedCreate := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	if replayedCreate["id"] != createdIterID || replayedCreate["sync_event_id"] != createdEventID {
		t.Fatalf("cross-instance create replay = %#v, first = %#v", replayedCreate, created)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != iterBefore+1 {
		t.Fatalf("create replay mutated iteration rows = %d, want %d", got, iterBefore+1)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, h.tenantA); got != eventBefore+1 {
		t.Fatalf("create replay mutated event rows = %d, want %d", got, eventBefore+1)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, h.tenantA); got != outboxBefore+1 {
		t.Fatalf("create replay mutated outbox rows = %d, want %d", got, outboxBefore+1)
	}
	if got := pgAuditCount(t, pool, h.tenantA, string(PermIterationCreate), "success"); got != createAuditBefore+1 {
		t.Fatalf("create replay audit count = %d, want %d", got, createAuditBefore+1)
	}
	// The target event retry is still the only retry audit and its record.
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusPending || sr.Attempt != 1 || sr.Rev != 2 {
		t.Fatalf("target retry record changed by shared-route test = %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); n != 0 {
		t.Fatalf("target projection rows = %d, want 0", n)
	}
	_ = ctx
}

// G: a manual retry resets attempt to 0, then a new worker claims attempt 1
// again. The outbox rev token is monotonic and never reset, so every stale
// commit path of the old holder is fenced out before it can revoke the new
// lease, downgrade success, or emit a notice.
func TestSyncIntegrationPGManualRetryFencingAndStaleCommitPaths(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := syncTestNow().Add(time.Minute)
	workerA := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })
	workerB := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Retry Reset Fencing Sprint", "start_at": "2027-12-01T00:00:00Z",
	}), writeHeaders("sync-pg-g-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	eventID := iterData["sync_event_id"].(string)

	workA, claimed, aerr := workerA.claim(ctx, now)
	if aerr != nil || !claimed || workA.eventID.String() != eventID {
		t.Fatalf("worker A claim = (%+v, %v, %+v)", workA, claimed, aerr)
	}
	if workA.outboxAttempt != 1 {
		t.Fatalf("worker A attempt = %d, want 1", workA.outboxAttempt)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "leased" || attempt != 1 || rev != workA.outboxRev || lease == nil {
		t.Fatalf("outbox after A claim = status:%s attempt:%d rev:%d lease:%v (work rev %d)", status, attempt, rev, lease, workA.outboxRev)
	}

	// Admin retry resets the retry-cycle attempt counter but advances rev.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry?"+projQuery, humanP(h.adminA),
		peopleJSON(t, map[string]any{"reason": "manual requeue while old holder stalled"}), writeHeaders("sync-pg-g-retry", "1"))
	retryData := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if retryData["event_id"] != eventID || retryData["attempt"] != float64(2) {
		t.Fatalf("admin retry response = %#v", retryData)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "pending" || attempt != 0 || rev <= workA.outboxRev || lease != nil {
		t.Fatalf("outbox after admin retry = status:%s attempt:%d rev:%d lease:%v (old rev %d)", status, attempt, rev, lease, workA.outboxRev)
	}

	// Worker B claims the new cycle at attempt 1 again; only rev distinguishes
	// its lease from the stalled holder A.
	workB, claimed, aerr := workerB.claim(ctx, now)
	if aerr != nil || !claimed || workB.eventID.String() != eventID {
		t.Fatalf("worker B claim = (%+v, %v, %+v)", workB, claimed, aerr)
	}
	if workB.outboxAttempt != 1 || workA.outboxAttempt != 1 || workB.outboxRev <= workA.outboxRev {
		t.Fatalf("claim tokens must share attempt 1 and differ in rev: A=%+v B=%+v", workA, workB)
	}
	eventRow, aerr := workerA.loadEvent(ctx, workA.eventID)
	if aerr != nil {
		t.Fatalf("load event for stale holder: %+v", aerr)
	}

	// Old holder A exercises every commit path before B processes. None may
	// change B's lease, sync/outbox state, notices, or projection.
	if failErr := workerA.recordTransientFailure(ctx, workA, &eventRow, now, "stale transient failure after retry reset"); failErr != nil {
		t.Fatalf("stale transient failure path = %+v", failErr)
	}
	staleExhausted := workA
	staleExhausted.outboxAttempt = syncMaxAttempts
	if failErr := workerA.recordTransientFailure(ctx, staleExhausted, &eventRow, now, "stale exhausted failure after retry reset"); failErr != nil {
		t.Fatalf("stale exhausted failure path = %+v", failErr)
	}
	if _, procErr := workerA.process(ctx, workA, eventRow, now); !errors.Is(procErr, errSyncClaimLost) {
		t.Fatalf("stale success path error = %v, want errSyncClaimLost", procErr)
	}
	malformedEvent := eventRow
	malformedEvent.Payload = []byte(`{not valid json`)
	if _, procErr := workerA.process(ctx, workA, malformedEvent, now); !errors.Is(procErr, errSyncClaimLost) {
		t.Fatalf("stale reject path error = %v, want errSyncClaimLost", procErr)
	}

	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "leased" || attempt != 1 || rev != workB.outboxRev || lease == nil || !lease.UTC().Equal(now.Add(syncDefaultLease)) {
		t.Fatalf("outbox after stale A paths = status:%s attempt:%d rev:%d lease:%v (B rev %d)", status, attempt, rev, lease, workB.outboxRev)
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusPending || sr.Attempt != 2 || sr.LastError != nil || sr.BlockedOn != nil {
		t.Fatalf("sync record after stale A paths = %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, eventID); n != 0 {
		t.Fatalf("stale A paths emitted notice = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); n != 0 {
		t.Fatalf("stale A paths created projection rows = %d", n)
	}

	outcome, procErr := workerB.process(ctx, workB, eventRow, now)
	if procErr != nil || !outcome.applied {
		t.Fatalf("worker B process = (%+v, %+v)", outcome, procErr)
	}
	if proj := loadIterationProjection(t, pool, h.tenantA, iterID); proj.Name != "Retry Reset Fencing Sprint" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("projection after B success = %+v", proj)
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusSuccess || sr.Attempt != 2 || sr.LastError != nil || sr.SyncedAt == nil {
		t.Fatalf("sync record after B success = %+v", sr)
	}
	if status, attempt, rev, lease := loadOutboxState(t, pool, eventID); status != "sent" || attempt != 1 || rev <= workB.outboxRev || lease != nil {
		t.Fatalf("outbox after B success = status:%s attempt:%d rev:%d lease:%v", status, attempt, rev, lease)
	}

	// Even after B commits, stale holder A cannot downgrade state or emit.
	if failErr := workerA.recordTransientFailure(ctx, workA, &eventRow, now, "stale failure after B success"); failErr != nil {
		t.Fatalf("post-success stale failure path = %+v", failErr)
	}
	if _, procErr := workerA.process(ctx, workA, eventRow, now); !errors.Is(procErr, errSyncClaimLost) {
		t.Fatalf("post-success stale process error = %v, want errSyncClaimLost", procErr)
	}
	if _, procErr := workerA.process(ctx, workA, malformedEvent, now); !errors.Is(procErr, errSyncClaimLost) {
		t.Fatalf("post-success stale reject error = %v, want errSyncClaimLost", procErr)
	}
	if sr := syncRecordForEvent(t, syncStore, eventID); sr.Status != SyncStatusSuccess || sr.Attempt != 2 || sr.LastError != nil {
		t.Fatalf("post-success stale paths mutated sync record = %+v", sr)
	}
	if proj := loadIterationProjection(t, pool, h.tenantA, iterID); proj.Name != "Retry Reset Fencing Sprint" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("post-success stale paths mutated projection = %+v", proj)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, eventID); n != 0 {
		t.Fatalf("post-success stale paths emitted notice = %d", n)
	}
}

// H: an out-of-order first delivery for a new object must validate every
// reference before writing a placeholder. Invalid requirement, parent, or
// content references are rejected on the first consume with no projection row
// (and therefore no dirty requirement_ids, parent_id, or content) and an
// immediate denial audit.
func TestSyncIntegrationPGOutOfOrderRejectsUnverifiedReferences(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	now := syncTestNow().Add(time.Minute)
	worker := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Reference Template Iteration", "requirement_ids": []string{h.reqA},
		"start_at": "2027-08-15T00:00:00Z",
	}), writeHeaders("sync-pg-h-template-iter", ""))
	iterTemplateEvent := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["sync_event_id"].(string)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("iteration template drain processed %d, want 1", n)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "8.0.0", "name": "Reference Template Release", "kind": "major",
		"main": "main", "target": "release/8.0.0", "content": []any{},
	}), writeHeaders("sync-pg-h-template-release", ""))
	releaseTemplateEvent := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)["sync_event_id"].(string)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("release template drain processed %d, want 1", n)
	}

	unbaselinedID := insertUnbaselinedRequirement(t, pool, h)
	cases := []struct {
		name          string
		templateEvent string
		mutate        func(map[string]any)
		wantErr       string
		wantCode      string
		crossTenant   bool
		scopeMismatch bool
	}{
		{
			name:          "iteration_cross_tenant_requirement",
			templateEvent: iterTemplateEvent,
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["requirement_ids"] = []any{h.reqB}
			},
			wantErr:       "requirement reference tenant mismatch",
			wantCode:      CodeDenied,
			crossTenant:   true,
			scopeMismatch: true,
		},
		{
			name:          "iteration_unbaselined_requirement",
			templateEvent: iterTemplateEvent,
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["requirement_ids"] = []any{unbaselinedID}
			},
			wantErr:  "has no confirmed current baseline",
			wantCode: CodeBaselineRequired,
		},
		{
			name:          "release_unverifiable_story_content",
			templateEvent: releaseTemplateEvent,
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["content"] = []any{
					map[string]any{"kind": "story", "id": uuid.NewString()},
				}
			},
			wantErr:  "ownership cannot be verified",
			wantCode: CodeDenied,
		},
		{
			name:          "release_unverifiable_fix_content",
			templateEvent: releaseTemplateEvent,
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["content"] = []any{
					map[string]any{"kind": "fix", "id": h.reqB},
				}
			},
			wantErr:  "ownership cannot be verified",
			wantCode: CodeDenied,
		},
		{
			name:          "release_missing_parent",
			templateEvent: releaseTemplateEvent,
			mutate: func(payload map[string]any) {
				master := payload["master"].(map[string]any)
				master["kind"] = "patch"
				master["parent"] = uuid.NewString()
			},
			wantErr:  "parent release reference not found",
			wantCode: CodeInvalidField,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h.audit.Reset()
			newID := uuid.New()
			delayedSeq1 := cloneEventForNewObject(t, pool, tc.templateEvent, newID, 1, 1, nil)
			insertSyncEventRecord(t, pool, delayedSeq1)
			badSeq2 := cloneEventForNewObject(t, pool, tc.templateEvent, newID, 2, 2, tc.mutate)
			insertSyncEventRecord(t, pool, badSeq2)
			// Hold the predecessor seq 1 delivery so the anomalous seq 2 event
			// is the first event consumed for this new object.
			if _, err := pool.Exec(ctx, `
				UPDATE collab.outbox SET next_at = $1
				WHERE event_id = $2::uuid AND destination = 'execution'`,
				now.Add(time.Hour), delayedSeq1.ID.String()); err != nil {
				t.Fatalf("defer delayed seq1 outbox: %v", err)
			}

			did, aerr := worker.RunOnce(ctx)
			if aerr != nil || !did {
				t.Fatalf("first consume RunOnce = (%v, %+v)", did, aerr)
			}
			badSync := syncRecordForEvent(t, syncStore, badSeq2.ID.String())
			if badSync.Status != SyncStatusFailed || badSync.Attempt != 1 || badSync.BlockedOn != nil ||
				badSync.LastError == nil || !strings.Contains(*badSync.LastError, tc.wantErr) {
				t.Fatalf("out-of-order bad seq2 sync record = %+v, want error %q", badSync, tc.wantErr)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'dead'`, badSeq2.ID.String()); n != 1 {
				t.Fatalf("out-of-order bad seq2 outbox dead count = %d, want 1", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, newID.String()); n != 0 {
				t.Fatalf("out-of-order rejected iteration projection rows = %d, want 0", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, newID.String()); n != 0 {
				t.Fatalf("out-of-order rejected release projection rows = %d, want 0", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.projection WHERE tenant_id = $1::uuid AND id_ref = $2::uuid`, h.tenantA, newID.String()); n != 0 {
				t.Fatalf("out-of-order rejected cursor rows = %d, want 0", n)
			}
			status, attempt, _, lease := loadOutboxState(t, pool, delayedSeq1.ID.String())
			if status != "pending" || attempt != 0 || lease != nil {
				t.Fatalf("delayed seq1 outbox changed = status:%s attempt:%d lease:%v", status, attempt, lease)
			}

			foundDenied := false
			foundSuccess := false
			for _, a := range h.audit.Records() {
				if a.Action != "sync.consume" || a.TargetID != badSeq2.ID.String() {
					continue
				}
				if a.Result == "success" {
					foundSuccess = true
				}
				if a.Result == "denied" {
					foundDenied = true
					if a.ReasonCode != tc.wantCode || a.ActorType != "system" {
						t.Fatalf("out-of-order rejection audit = %+v", a)
					}
					if reason, _ := a.Metadata["reason"].(string); !strings.Contains(reason, tc.wantErr) {
						t.Fatalf("out-of-order rejection audit reason = %q, want %q", reason, tc.wantErr)
					}
					if got, _ := a.Metadata["cross_tenant"].(bool); got != tc.crossTenant {
						t.Fatalf("out-of-order audit cross_tenant = %v, want %v; metadata=%#v", got, tc.crossTenant, a.Metadata)
					}
					if got, _ := a.Metadata["scope_mismatch"].(bool); got != tc.scopeMismatch {
						t.Fatalf("out-of-order audit scope_mismatch = %v, want %v; metadata=%#v", got, tc.scopeMismatch, a.Metadata)
					}
					if a.Metadata["event_id"] != badSeq2.ID.String() || a.Metadata["object_id"] != newID.String() {
						t.Fatalf("out-of-order rejection audit metadata = %#v", a.Metadata)
					}
				}
			}
			if !foundDenied {
				t.Fatalf("missing immediate denial audit for out-of-order event: %#v", h.audit.Records())
			}
			if foundSuccess {
				t.Fatalf("out-of-order rejected event recorded success audit")
			}
			if did, aerr := worker.RunOnce(ctx); aerr != nil || did {
				t.Fatalf("out-of-order drain had extra due work = (%v, %+v)", did, aerr)
			}
		})
	}
}

// P3-A: when a pending missing_event/missing_parent delivery exhausts its
// retry cycle, the matching demand master mirrors sync_status=failed, limited
// to the current sync_event_id so a newer mutation is not clobbered.
func TestSyncIntegrationPGPendingExhaustionUpdatesMasterStatus(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	now := syncTestNow().Add(time.Minute)
	worker := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })

	loadOutboxSchedule := func(eventID string) (string, int, time.Time, *time.Time) {
		t.Helper()
		var (
			status  string
			attempt int
			nextAt  time.Time
			lease   *time.Time
		)
		if err := pool.QueryRow(ctx, `
			SELECT status, attempt, next_at, lease
			FROM collab.outbox
			WHERE event_id = $1::uuid AND destination = 'execution'`, eventID).
			Scan(&status, &attempt, &nextAt, &lease); err != nil {
			t.Fatalf("load outbox schedule for %s: %v", eventID, err)
		}
		return status, attempt, nextAt.UTC(), lease
	}
	loadIterationMaster := func(iterID string) (string, string) {
		t.Helper()
		var status, eventID string
		if err := pool.QueryRow(ctx, `
			SELECT sync_status, sync_event_id::text
			FROM collab.iteration
			WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID).Scan(&status, &eventID); err != nil {
			t.Fatalf("load iteration master %s: %v", iterID, err)
		}
		return status, eventID
	}
	loadReleaseMaster := func(releaseID string) (string, string) {
		t.Helper()
		var status, eventID string
		if err := pool.QueryRow(ctx, `
			SELECT sync_status, sync_event_id::text
			FROM collab.release
			WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, releaseID).Scan(&status, &eventID); err != nil {
			t.Fatalf("load release master %s: %v", releaseID, err)
		}
		return status, eventID
	}
	holdOutboxLeased := func(eventID string, lease time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'leased', attempt = 1, next_at = $1, lease = $1, updated_at = $2, rev = rev + 1
			WHERE event_id = $3::uuid AND destination = 'execution'`, lease, now, eventID); err != nil {
			t.Fatalf("hold outbox %s leased: %v", eventID, err)
		}
	}
	scheduleOutbox := func(eventID string, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'pending', attempt = 0, next_at = $1, lease = NULL, updated_at = $2
			WHERE event_id = $3::uuid AND destination = 'execution'`, at, now, eventID); err != nil {
			t.Fatalf("schedule outbox %s: %v", eventID, err)
		}
	}

	// Missing predecessor: seq2 stays pending with its seq1 delivery still
	// leased, then quarantines after the sixth attempt.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Pending Exhaustion v1", "start_at": "2027-09-01T00:00:00Z",
	}), writeHeaders("sync-pg-p3a-iter-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	iterEvent1 := iterData["sync_event_id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Pending Exhaustion v2",
	}), writeHeaders("sync-pg-p3a-iter-update", "1"))
	iterData = decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterEvent2 := iterData["sync_event_id"].(string)
	holdOutboxLeased(iterEvent1, now.Add(24*time.Hour))
	scheduleOutbox(iterEvent2, now)

	for attempt := 1; attempt <= syncMaxAttempts; attempt++ {
		did, aerr := worker.RunOnce(ctx)
		if aerr != nil || !did {
			t.Fatalf("iteration pending attempt %d RunOnce = (%v, %+v)", attempt, did, aerr)
		}
		sr := syncRecordForEvent(t, syncStore, iterEvent2)
		outboxStatus, outboxAttempt, nextAt, lease := loadOutboxSchedule(iterEvent2)
		masterStatus, masterEvent := loadIterationMaster(iterID)
		if attempt < syncMaxAttempts {
			if sr.Status != SyncStatusPending || sr.Attempt != attempt || sr.LastError == nil ||
				!strings.Contains(*sr.LastError, "missing event seq 1") {
				t.Fatalf("iteration pending attempt %d sync record = %+v", attempt, sr)
			}
			if outboxStatus != "pending" || outboxAttempt != attempt || lease != nil {
				t.Fatalf("iteration pending attempt %d outbox = status:%s attempt:%d next:%v lease:%v", attempt, outboxStatus, outboxAttempt, nextAt, lease)
			}
			if masterStatus != SyncStatusPending || masterEvent != iterEvent2 {
				t.Fatalf("iteration pending attempt %d master = status:%s event:%s", attempt, masterStatus, masterEvent)
			}
			now = nextAt
			continue
		}
		if sr.Status != SyncStatusFailed || sr.Attempt != syncMaxAttempts || sr.LastError == nil ||
			!strings.Contains(*sr.LastError, "quarantined after 6 attempts") ||
			!strings.Contains(*sr.LastError, "missing event seq 1") {
			t.Fatalf("iteration quarantined sync record = %+v", sr)
		}
		if outboxStatus != "dead" || outboxAttempt != syncMaxAttempts || lease != nil {
			t.Fatalf("iteration quarantined outbox = status:%s attempt:%d next:%v lease:%v", outboxStatus, outboxAttempt, nextAt, lease)
		}
		if masterStatus != SyncStatusFailed || masterEvent != iterEvent2 {
			t.Fatalf("iteration quarantined master = status:%s event:%s, want failed/%s", masterStatus, masterEvent, iterEvent2)
		}
	}
	if proj := loadIterationProjection(t, pool, h.tenantA, iterID); proj.Name != "Pending Exhaustion v2" ||
		proj.AppliedVersion != 0 || proj.ObservedVersion != 2 || proj.SyncStatus != SyncStatusFailed ||
		proj.StaleReason != SyncStaleMissingEvent || proj.PendingEventID != iterEvent2 {
		t.Fatalf("iteration quarantined projection = %+v", proj)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, iterEvent2); n != 1 {
		t.Fatalf("iteration quarantine notice count = %d, want 1", n)
	}
	if did, aerr := worker.RunOnce(ctx); aerr != nil || did {
		t.Fatalf("iteration quarantine drain had extra due work = (%v, %+v)", did, aerr)
	}

	// Missing parent: a child patch waits for its deferred parent projection and
	// mirrors failure onto the release master row when quarantined.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.0.0", "name": "Pending Parent Release", "kind": "major",
		"main": "main", "target": "release/9.0.0", "content": []any{},
	}), writeHeaders("sync-pg-p3a-rel-parent", ""))
	parentData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	parentID := parentData["id"].(string)
	parentEvent := parentData["sync_event_id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.0.1", "name": "Pending Child Release", "kind": "patch", "parent": parentID,
		"main": "main", "target": "release/9.0.1", "content": []any{},
	}), writeHeaders("sync-pg-p3a-rel-child", ""))
	childData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	childID := childData["id"].(string)
	childEvent := childData["sync_event_id"].(string)
	holdOutboxLeased(parentEvent, now.Add(24*time.Hour))
	scheduleOutbox(childEvent, now)

	for attempt := 1; attempt <= syncMaxAttempts; attempt++ {
		did, aerr := worker.RunOnce(ctx)
		if aerr != nil || !did {
			t.Fatalf("release pending attempt %d RunOnce = (%v, %+v)", attempt, did, aerr)
		}
		sr := syncRecordForEvent(t, syncStore, childEvent)
		outboxStatus, outboxAttempt, nextAt, lease := loadOutboxSchedule(childEvent)
		masterStatus, masterEvent := loadReleaseMaster(childID)
		if attempt < syncMaxAttempts {
			if sr.Status != SyncStatusPending || sr.Attempt != attempt || sr.LastError == nil ||
				!strings.Contains(*sr.LastError, "parent release "+parentID+" is not projected yet") {
				t.Fatalf("release pending attempt %d sync record = %+v", attempt, sr)
			}
			if outboxStatus != "pending" || outboxAttempt != attempt || lease != nil {
				t.Fatalf("release pending attempt %d outbox = status:%s attempt:%d next:%v lease:%v", attempt, outboxStatus, outboxAttempt, nextAt, lease)
			}
			if masterStatus != SyncStatusPending || masterEvent != childEvent {
				t.Fatalf("release pending attempt %d master = status:%s event:%s", attempt, masterStatus, masterEvent)
			}
			now = nextAt
			continue
		}
		if sr.Status != SyncStatusFailed || sr.Attempt != syncMaxAttempts || sr.LastError == nil ||
			!strings.Contains(*sr.LastError, "quarantined after 6 attempts") ||
			!strings.Contains(*sr.LastError, "parent release "+parentID+" is not projected yet") {
			t.Fatalf("release quarantined sync record = %+v", sr)
		}
		if outboxStatus != "dead" || outboxAttempt != syncMaxAttempts || lease != nil {
			t.Fatalf("release quarantined outbox = status:%s attempt:%d next:%v lease:%v", outboxStatus, outboxAttempt, nextAt, lease)
		}
		if masterStatus != SyncStatusFailed || masterEvent != childEvent {
			t.Fatalf("release quarantined master = status:%s event:%s, want failed/%s", masterStatus, masterEvent, childEvent)
		}
	}
	if proj := loadReleaseProjection(t, pool, h.tenantA, childID); proj.Name != "Pending Child Release" ||
		proj.AppliedVersion != 0 || proj.ObservedVersion != 1 || proj.SyncStatus != SyncStatusFailed ||
		proj.StaleReason != SyncStaleMissingParent || proj.PendingEventID != childEvent {
		t.Fatalf("release quarantined projection = %+v", proj)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, childEvent); n != 1 {
		t.Fatalf("release quarantine notice count = %d, want 1", n)
	}

	// A quarantined event that is no longer the master's current sync_event_id
	// must not overwrite a newer mutation's pending marker.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Pending Guard v1", "start_at": "2027-09-15T00:00:00Z",
	}), writeHeaders("sync-pg-p3a-guard-create", ""))
	guardData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	guardID := guardData["id"].(string)
	guardEvent1 := guardData["sync_event_id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+guardID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Pending Guard v2",
	}), writeHeaders("sync-pg-p3a-guard-update1", "1"))
	guardData = decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	guardEvent2 := guardData["sync_event_id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+guardID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Pending Guard v3",
	}), writeHeaders("sync-pg-p3a-guard-update2", "2"))
	guardData = decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	guardEvent3 := guardData["sync_event_id"].(string)
	holdOutboxLeased(guardEvent1, now.Add(24*time.Hour))
	scheduleOutbox(guardEvent2, now)
	scheduleOutbox(guardEvent3, now.Add(24*time.Hour))

	for attempt := 1; attempt <= syncMaxAttempts; attempt++ {
		did, aerr := worker.RunOnce(ctx)
		if aerr != nil || !did {
			t.Fatalf("guard pending attempt %d RunOnce = (%v, %+v)", attempt, did, aerr)
		}
		if attempt == syncMaxAttempts {
			if sr := syncRecordForEvent(t, syncStore, guardEvent2); sr.Status != SyncStatusFailed || sr.LastError == nil ||
				!strings.Contains(*sr.LastError, "quarantined after 6 attempts") {
				t.Fatalf("guard quarantined sync record = %+v", sr)
			}
			if outboxStatus, outboxAttempt, nextAt, lease := loadOutboxSchedule(guardEvent2); outboxStatus != "dead" || outboxAttempt != syncMaxAttempts || lease != nil {
				t.Fatalf("guard quarantined outbox = status:%s attempt:%d next:%v lease:%v", outboxStatus, outboxAttempt, nextAt, lease)
			}
			if masterStatus, masterEvent := loadIterationMaster(guardID); masterStatus != SyncStatusPending || masterEvent != guardEvent3 {
				t.Fatalf("guard quarantined master = status:%s event:%s, want pending/%s", masterStatus, masterEvent, guardEvent3)
			}
			continue
		}
		_, _, nextAt, _ := loadOutboxSchedule(guardEvent2)
		now = nextAt
	}
	if did, aerr := worker.RunOnce(ctx); aerr != nil || did {
		t.Fatalf("guard quarantine drain had extra due work = (%v, %+v)", did, aerr)
	}
}

// A: a stale old-version snapshot that arrives across a sequence gap must not
// advance the contiguous stream cursor past the missing legal mutation. The
// stale event waits for the missing predecessor, is acknowledged as
// skipped_stale only once its sequence is contiguous, and leaves the newer
// applied master and subsequent events reachable.
func TestSyncIntegrationPGStaleOutOfOrderPreservesContiguousCursor(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	now := syncTestNow().Add(time.Minute)
	worker := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })

	// seq=1, source_version=1, name=A applies normally.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Ordered A", "start_at": "2027-06-01T00:00:00Z",
	}), writeHeaders("sync-pg-a-stale-oo-create", ""))
	created := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := created["id"].(string)
	event1 := created["sync_event_id"].(string)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("seq1 drain processed %d, want 1", n)
	}
	proj := loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Ordered A" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 {
		t.Fatalf("projection after seq1 = %+v", proj)
	}
	if cursor := pgCount(t, pool, `SELECT last_seq FROM collab.projection WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid`, h.tenantA, syncCursorSourceIteration, iterID); cursor != 1 {
		t.Fatalf("contiguous cursor after seq1 = %d, want 1", cursor)
	}

	// The legal seq=2, source_version=2, name=B mutation exists but its
	// delivery is deferred.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Ordered B",
	}), writeHeaders("sync-pg-a-stale-oo-update", "1"))
	updated := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	event2 := updated["sync_event_id"].(string)
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), event2); err != nil {
		t.Fatalf("defer seq2 outbox: %v", err)
	}

	// Deliver an independent event ID carrying the old seq=3,
	// source_version=1, name=A snapshot before seq2 arrives.
	staleBase := loadPlanningEventRecord(t, pool, event1)
	staleRec := staleBase
	staleRec.ID = uuid.New()
	staleRec.Seq = 3
	staleRec.SourceVersion = 1
	staleRec.At = now
	staleRec.Payload = mutateEventPayload(t, staleBase.Payload, func(payload map[string]any) {
		master := payload["master"].(map[string]any)
		master["source_version"] = int64(1)
		master["name"] = "Ordered A"
	})
	insertSyncEventRecord(t, pool, staleRec)
	// Inserting the event pulls earlier pending deliveries for the same object
	// forward in the same transaction; keep the legal seq2 deferred so seq3 is
	// the only due delivery.
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), event2); err != nil {
		t.Fatalf("re-defer seq2 outbox after seq3 insert: %v", err)
	}

	if did, aerr := worker.RunOnce(ctx); aerr != nil || !did {
		t.Fatalf("first stale seq3 RunOnce = (%v, %+v)", did, aerr)
	}
	if cursor := pgCount(t, pool, `SELECT last_seq FROM collab.projection WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid`, h.tenantA, syncCursorSourceIteration, iterID); cursor != 1 {
		t.Fatalf("contiguous cursor after out-of-order stale seq3 = %d, want 1", cursor)
	}
	sr3 := syncRecordForEvent(t, syncStore, staleRec.ID.String())
	if sr3.Status != SyncStatusPending || sr3.LastError == nil || !strings.Contains(*sr3.LastError, "missing event seq 2") ||
		sr3.BlockedOn == nil || sr3.BlockedOn.String() != event2 {
		t.Fatalf("out-of-order stale seq3 sync record = %+v", sr3)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Ordered A" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 {
		t.Fatalf("projection while stale seq3 waits = %+v", proj)
	}

	// Delivering the missing legal seq2 applies B and requeues the contiguous
	// stale seq3, which advances the cursor to 3 without overwriting B.
	if n := runSyncIdle(t, worker); n != 2 {
		t.Fatalf("seq2 and stale seq3 drain processed %d, want 2", n)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Ordered B" || proj.AppliedVersion != 2 || proj.AppliedSeq != 2 ||
		proj.ObservedVersion != 2 || proj.SyncStatus != SyncStatusSuccess || proj.StaleReason != "" {
		t.Fatalf("projection after seq2 and stale seq3 = %+v", proj)
	}
	if sr2 := syncRecordForEvent(t, syncStore, event2); sr2.Status != SyncStatusSuccess {
		t.Fatalf("seq2 sync record = %+v", sr2)
	}
	sr3 = syncRecordForEvent(t, syncStore, staleRec.ID.String())
	if sr3.Status != SyncStatusSkipped || sr3.LastError == nil || !strings.Contains(*sr3.LastError, "stale event skipped") || sr3.BlockedOn != nil {
		t.Fatalf("stale seq3 sync record after catch-up = %+v", sr3)
	}
	if cursor := pgCount(t, pool, `SELECT last_seq FROM collab.projection WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid`, h.tenantA, syncCursorSourceIteration, iterID); cursor != 3 {
		t.Fatalf("contiguous cursor after seq2 and stale seq3 = %d, want 3", cursor)
	}

	// A subsequent seq4 with a newer source_version applies normally.
	newerRec := loadPlanningEventRecord(t, pool, event2)
	newerRec.ID = uuid.New()
	newerRec.Seq = 4
	newerRec.SourceVersion = 3
	newerRec.At = now
	newerRec.Payload = mutateEventPayload(t, newerRec.Payload, func(payload map[string]any) {
		master := payload["master"].(map[string]any)
		master["source_version"] = int64(3)
		master["name"] = "Ordered C"
	})
	insertSyncEventRecord(t, pool, newerRec)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("seq4 drain processed %d, want 1", n)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Ordered C" || proj.AppliedVersion != 3 || proj.AppliedSeq != 4 ||
		proj.ObservedVersion != 3 || proj.SyncStatus != SyncStatusSuccess || proj.StaleReason != "" {
		t.Fatalf("projection after seq4 = %+v", proj)
	}
	if cursor := pgCount(t, pool, `SELECT last_seq FROM collab.projection WHERE tenant_id = $1::uuid AND source = $2 AND id_ref = $3::uuid`, h.tenantA, syncCursorSourceIteration, iterID); cursor != 4 {
		t.Fatalf("contiguous cursor after seq4 = %d, want 4", cursor)
	}
	if sr4 := syncRecordForEvent(t, syncStore, newerRec.ID.String()); sr4.Status != SyncStatusSuccess {
		t.Fatalf("seq4 sync record = %+v", sr4)
	}
}
