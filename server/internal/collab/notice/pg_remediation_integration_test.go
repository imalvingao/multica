package notice

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

type testClock struct {
	mu sync.Mutex
	at time.Time
}

func newTestClock(at time.Time) *testClock { return &testClock{at: at} }

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *testClock) Set(at time.Time) {
	c.mu.Lock()
	c.at = at
	c.mu.Unlock()
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

func waitForCondition(t *testing.T, description string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if cond() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", description)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// installOutboxFaultTrigger injects a failure for one fixture destination so
// transactional rollback can be verified without touching other rows.
func installOutboxFaultTrigger(t *testing.T, p *pgNoticeFixture, destination string) func() {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	fn := "notice_fault_fn_" + suffix
	trig := "notice_fault_trg_" + suffix
	if _, err := p.pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION collab.%s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected notice outbox failure';
		END;
		$$`, fn)); err != nil {
		t.Fatalf("create fault function: %v", err)
	}
	if _, err := p.pool.Exec(ctx, fmt.Sprintf(`
		CREATE TRIGGER %s
			BEFORE INSERT ON collab.outbox
			FOR EACH ROW
			WHEN (NEW.destination = '%s')
			EXECUTE FUNCTION collab.%s()`, trig, destination, fn)); err != nil {
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fn))
		t.Fatalf("create fault trigger: %v", err)
	}
	cleaned := false
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON collab.outbox`, trig))
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fn))
	}
	t.Cleanup(cleanup)
	return cleanup
}

func TestPGTransactionalFanOutRollbackRestartRecoveryAndReplay(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()

	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE notice_source_probe (id UUID PRIMARY KEY, note TEXT) ON COMMIT PRESERVE ROWS`); err != nil {
		t.Fatalf("create temp source probe table: %v", err)
	}
	countProbe := func() int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM notice_source_probe`).Scan(&n); err != nil {
			t.Fatalf("count source probe: %v", err)
		}
		return n
	}

	eventID := uuid.NewString()
	handoverID := uuid.NewString()
	sourceID := uuid.NewString()
	input := trace.EventInput{
		EventID:    eventID,
		TenantID:   f.tenantA,
		Scope:      scope,
		Source:     trace.SourceExecution,
		EntityType: "handover",
		EntityID:   handoverID,
		Type:       "handover.created",
		Actor:      trace.UserActor(f.memberA),
		OccurredAt: f.now,
		TraceID:    uuid.NewString(),
		Refs:       map[string]any{"recipient_ids": []any{f.memberA, f.memberB}},
		Payload:    map[string]any{"handover_id": handoverID},
	}
	cleanupFault := installOutboxFaultTrigger(t, p, NoticeDestinationPrefix+f.memberB)

	// Source write + event + second recipient outbox failure rolls back all.
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notice_source_probe (id, note) VALUES ($1::uuid, $2)`, sourceID, "source write"); err != nil {
		t.Fatalf("insert source probe: %v", err)
	}
	if _, err := p.traceSvc.AppendEventTx(ctx, tx, input); err == nil {
		t.Fatal("AppendEventTx with injected second-recipient failure must fail")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback failed transaction: %v", err)
	}
	if got := countProbe(); got != 0 {
		t.Fatalf("source write rows after rollback = %d, want 0", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID); got != 0 {
		t.Fatalf("event rows after rollback = %d, want 0", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
		t.Fatalf("outbox rows after rollback = %d, want 0", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
		t.Fatalf("inbox consumer markers after rollback = %d, want 0", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND request_id=$2`, f.tenantA, input.TraceID); got != 0 {
		t.Fatalf("notice delivery audits after rollback = %d, want 0", got)
	}

	// Service-owned transaction also rolls back the event and fan-out on the
	// same injected failure.
	if _, err := p.traceSvc.AppendEvent(ctx, input); err == nil {
		t.Fatal("AppendEvent with injected outbox failure must fail")
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID); got != 0 {
		t.Fatalf("event rows after service rollback = %d, want 0", got)
	}
	cleanupFault()

	// After removing the fault, the same event commits source, event, consumer
	// marker and both outbox rows atomically. Simulate process shutdown right
	// after commit by not running the immediate delivery hook.
	tx, err = conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin committed transaction: %v", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO notice_source_probe (id, note) VALUES ($1::uuid, $2)`, sourceID, "committed source"); err != nil {
		t.Fatalf("insert committed source probe: %v", err)
	}
	ev, err := p.traceSvc.AppendEventTx(ctx, tx, input)
	if err != nil {
		t.Fatalf("AppendEventTx after fault removal: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit source transaction: %v", err)
	}
	if ev.EventID != eventID || countProbe() != 1 {
		t.Fatalf("committed event/source mismatch: event=%s sourceRows=%d", ev.EventID, countProbe())
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND status='pending' AND attempt=0`, f.tenantA, eventID); got != 2 {
		t.Fatalf("pending outbox rows after commit = %d, want 2", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
		t.Fatalf("notice rows before worker recovery = %d, want 0", got)
	}

	// Restart: a fresh service/worker recovers every recipient from durable
	// outbox rows without calling ProcessDue manually.
	clock := newTestClock(f.now)
	worker := NewService(p.pgStore, p.pgEvents, f.authorizer, p.sink)
	worker.Now = clock.Now
	worker.PollInterval = 5 * time.Millisecond
	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		worker.Run(workCtx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitForCondition(t, "restarted worker delivers both recipients", func() bool {
		var sent, notices, distinctUsers int
		_ = p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND status='sent' AND attempt=1`, f.tenantA, eventID).Scan(&sent)
		_ = p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID).Scan(&notices)
		_ = p.pool.QueryRow(ctx, `SELECT count(DISTINCT user_id) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID).Scan(&distinctUsers)
		return sent == 2 && notices == 2 && distinctUsers == 2
	})
	for _, user := range []string{f.memberA, f.memberB} {
		if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND user_id=$3::uuid`, f.tenantA, eventID, user); got != 1 {
			t.Fatalf("recipient %s notices = %d, want 1", user, got)
		}
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='success' AND target_type='notice_outbox' AND target_id IN (SELECT id FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid)`, f.tenantA, eventID); got != 2 {
		t.Fatalf("delivery success audits after recovery = %d, want 2", got)
	}

	// Replaying the same event ID after recovery is idempotent and emits no
	// duplicate notices, outbox rows or delivery audits.
	replayed, err := p.traceSvc.AppendEvent(ctx, input)
	if err != nil {
		t.Fatalf("AppendEvent replay error = %v", err)
	}
	if replayed.EventID != eventID {
		t.Fatalf("replayed event id = %s, want %s", replayed.EventID, eventID)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 2 {
		t.Fatalf("notice rows after replay = %d, want 2", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 2 {
		t.Fatalf("outbox rows after replay = %d, want 2", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND consumer='notice'`, f.tenantA, eventID); got != 1 {
		t.Fatalf("consumer markers after replay = %d, want 1", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='success' AND target_type='notice_outbox' AND target_id IN (SELECT id FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid)`, f.tenantA, eventID); got != 2 {
		t.Fatalf("delivery success audits after replay = %d, want 2", got)
	}
}

func TestPGRetryIsolationAuthorizationAndFencing(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()
	admin := f.identity(f.adminA)
	member := f.identity(f.memberB)

	ev, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append event: %v", err)
	}
	enqueue := func(destination, status string) OutboxRecord {
		t.Helper()
		rec, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
			TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
			CreatedAt: f.now, UpdatedAt: f.now, EventID: ev.EventID,
			Destination: destination, NextAt: f.now, Status: status,
		})
		if err != nil {
			t.Fatalf("EnqueueOutbox(%s,%s) error = %v", destination, status, err)
		}
		return rec
	}

	// Non-notice rows are never touched by notice retry.
	other := enqueue("webhook:consumer", OutboxFailed)
	if rec, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, other.ID, "retry"); err != nil || changed {
		t.Fatalf("non-notice retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantA, other.ID); stored.Status != OutboxFailed || stored.Attempt != 0 {
		t.Fatalf("non-notice row mutated: %+v", stored)
	}

	// Leased rows are never touched by manual retry.
	leasedRow := enqueue(NoticeDestinationPrefix+f.memberB, OutboxPending)
	claimed, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: ev.EventID, Limit: 10}, f.now, f.now.Add(time.Minute))
	if err != nil || len(claimed) != 1 || claimed[0].ID != leasedRow.ID {
		t.Fatalf("claim leased row = %+v, %v", claimed, err)
	}
	if rec, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, leasedRow.ID, "retry"); err != nil || changed {
		t.Fatalf("leased retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantA, leasedRow.ID); stored.Status != OutboxLeased || stored.Attempt != 1 || stored.Lease == nil {
		t.Fatalf("leased row mutated: %+v", stored)
	}

	// Create a separate event for the sent and failed rows to keep claims
	// isolated from the leased fixture row.
	ev2, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append event 2: %v", err)
	}
	enqueue2 := func(destination, status string) OutboxRecord {
		t.Helper()
		rec, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
			TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
			CreatedAt: f.now, UpdatedAt: f.now, EventID: ev2.EventID,
			Destination: destination, NextAt: f.now, Status: status,
		})
		if err != nil {
			t.Fatalf("EnqueueOutbox2(%s,%s) error = %v", destination, status, err)
		}
		return rec
	}
	toSend := enqueue2(NoticeDestinationPrefix+f.memberB, OutboxPending)
	claimedSend, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: ev2.EventID, Limit: 1}, f.now, f.now.Add(time.Minute))
	if err != nil || len(claimedSend) != 1 || claimedSend[0].ID != toSend.ID {
		t.Fatalf("claim send row = %+v, %v", claimedSend, err)
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, toSend.ID, claimedSend[0].Attempt, claimedSend[0].Rev, OutboxSent, f.now, nil, f.now, f.memberA); err != nil {
		t.Fatalf("complete sent row error = %v", err)
	}
	if rec, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, toSend.ID, "retry"); err != nil || changed {
		t.Fatalf("sent retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}

	// Failed notice row requires admin permission; member is denied and the row
	// stays unchanged, then admin retry preserves identity.
	failedRow := enqueue2(NoticeDestinationPrefix+f.memberA, OutboxFailed)
	if _, changed, err := p.svc.RetryOutbox(ctx, member, f.tenantA, failedRow.ID, "retry"); err == nil || changed {
		t.Fatalf("member retry changed=%v err=%v; want denied", changed, err)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantA, failedRow.ID); stored.Status != OutboxFailed || stored.Attempt != 0 {
		t.Fatalf("denied retry mutated row: %+v", stored)
	}
	p.svc.Now = func() time.Time { return f.now }
	retried, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, failedRow.ID, "manual retry")
	if err != nil || !changed {
		t.Fatalf("admin retry = %+v, %v, %v", retried, changed, err)
	}
	if retried.ID != failedRow.ID || retried.EventID != failedRow.EventID || retried.Destination != failedRow.Destination ||
		retried.Status != OutboxPending || retried.Attempt != 0 || retried.Lease != nil {
		t.Fatalf("retried row identity/status = %+v", retried)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.outbox.retry' AND result='success' AND target_id=$2::uuid`, f.tenantA, failedRow.ID); got != 1 {
		t.Fatalf("retry success audits = %d, want 1", got)
	}
	if rec, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, failedRow.ID, "retry pending"); err != nil || changed {
		t.Fatalf("pending retry = %+v, %v, %v; want unchanged", rec, changed, err)
	}
	// A pending non-leased row cannot be completed.
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, failedRow.ID, 0, retried.Rev, OutboxSent, f.now, nil, f.now, f.memberA); err == nil {
		t.Fatal("CompleteOutbox on pending row must fail")
	}

	// Cross-tenant row is untouched even for a tenant A admin.
	scopeB := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: f.tenantB, WorkspaceID: f.wsB, ProjectID: f.projB}
	evB, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantB, Scope: scopeB, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.outsiderB), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.outsiderB}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append tenant B event: %v", err)
	}
	rowB, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantB, Scope: scopeB, CreatedBy: f.outsiderB, UpdatedBy: f.outsiderB,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: evB.EventID,
		Destination: NoticeDestinationPrefix + f.outsiderB, NextAt: f.now, Status: OutboxFailed,
	})
	if err != nil {
		t.Fatalf("enqueue tenant B row: %v", err)
	}
	if _, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantB, rowB.ID, "cross tenant"); err == nil || changed {
		t.Fatalf("cross-tenant retry changed=%v err=%v; want rejected", changed, err)
	}
	rowBPending, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantB, Scope: scopeB, CreatedBy: f.outsiderB, UpdatedBy: f.outsiderB,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: evB.EventID,
		Destination: NoticeDestinationPrefix + uuid.NewString(), NextAt: f.now, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("enqueue tenant B pending row: %v", err)
	}
	if rec, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantB, rowBPending.ID, "cross tenant pending"); err == nil || changed || rec.ID != "" {
		t.Fatalf("cross-tenant pending retry = %+v, changed=%v err=%v; want rejected without row data", rec, changed, err)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantB, rowBPending.ID); stored.Status != OutboxPending || stored.Attempt != 0 {
		t.Fatalf("cross-tenant pending row mutated: %+v", stored)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantB, rowB.ID); stored.Status != OutboxFailed || stored.Attempt != 0 {
		t.Fatalf("cross-tenant row mutated: %+v", stored)
	}
	if _, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, rowB.ID, "wrong tenant id"); err != nil || changed {
		t.Fatalf("wrong tenant row lookup changed=%v err=%v; want unchanged", changed, err)
	}

	// Old lease holder cannot complete after manual reset and re-claim because
	// claim rev is non-reusable even when attempt numbers repeat.
	evFence, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append fence event: %v", err)
	}
	rowFence, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: evFence.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, NextAt: f.now, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("enqueue fence row: %v", err)
	}
	claimA, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: evFence.EventID, Limit: 1}, f.now, f.now.Add(time.Minute))
	if err != nil || len(claimA) != 1 || claimA[0].Attempt != 1 {
		t.Fatalf("claim A = %+v, %v", claimA, err)
	}
	claimB, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: evFence.EventID, Limit: 1}, f.now.Add(2*time.Minute), f.now.Add(3*time.Minute))
	if err != nil || len(claimB) != 1 || claimB[0].Attempt != 2 || claimB[0].Rev <= claimA[0].Rev {
		t.Fatalf("claim B = %+v, %v", claimB, err)
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, rowFence.ID, claimB[0].Attempt, claimB[0].Rev, OutboxDead, f.now.Add(2*time.Minute), nil, f.now.Add(2*time.Minute), f.memberA); err != nil {
		t.Fatalf("complete dead fence row error = %v", err)
	}
	f.now = f.now.Add(2 * time.Minute)
	if _, changed, err := p.svc.RetryOutbox(ctx, admin, f.tenantA, rowFence.ID, "reset"); err != nil || !changed {
		t.Fatalf("reset fence retry changed=%v err=%v", changed, err)
	}
	claimC, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: evFence.EventID, Limit: 1}, f.now, f.now.Add(time.Minute))
	if err != nil || len(claimC) != 1 || claimC[0].Attempt != 1 || claimC[0].Rev <= claimA[0].Rev {
		t.Fatalf("claim C = %+v, %v", claimC, err)
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, rowFence.ID, claimA[0].Attempt, claimA[0].Rev, OutboxSent, f.now, nil, f.now, f.memberA); err == nil {
		t.Fatal("stale lease holder A must not complete after reset and re-claim")
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, rowFence.ID, claimB[0].Attempt, claimB[0].Rev, OutboxSent, f.now, nil, f.now, f.memberA); err == nil {
		t.Fatal("stale lease holder B must not complete after reset and re-claim")
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, rowFence.ID, claimC[0].Attempt, claimC[0].Rev, OutboxSent, f.now, nil, f.now, f.memberA); err != nil {
		t.Fatalf("current lease holder C complete error = %v", err)
	}
}

func TestPGWorkerRuntimeDrainsBacklogAndRecoversExpiredLease(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()
	clock := newTestClock(f.now)

	worker := NewService(p.pgStore, p.pgEvents, f.authorizer, p.sink)
	worker.Now = clock.Now
	worker.PollInterval = 5 * time.Millisecond
	traceSvc := trace.NewService(p.pgEvents, trace.NewPGRelationStore(p.pool), trace.NewPGAuditQuery(p.pool), p.sink, f.authorizer)
	traceSvc.Now = clock.Now
	traceSvc.Tx = p.pool
	traceSvc.Subscriber = worker

	recipients := make([]any, 0, 101)
	for i := 0; i < 101; i++ {
		userID := fmt.Sprintf("00000000-0000-4000-8000-%012d", 5000+i)
		f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantA, UserID: userID, Role: "member"})
		f.dir.AddUserEpoch(userID, 1)
		f.dir.AddWorkspaceMember(f.wsA, userID, "member")
		f.dir.AddProjectMember(f.projA, userID)
		recipients = append(recipients, userID)
	}
	handoverID := uuid.NewString()
	eventID := uuid.NewString()
	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin backlog tx: %v", err)
	}
	ev, err := traceSvc.AppendEventTx(ctx, tx, trace.EventInput{
		EventID: eventID, TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: handoverID, Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: clock.Now(), TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_ids": recipients}, Payload: map[string]any{"handover_id": handoverID},
	})
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("AppendEventTx backlog: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit backlog tx: %v", err)
	}
	if ev.EventID != eventID {
		t.Fatalf("backlog event id = %s", ev.EventID)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND status='pending'`, f.tenantA, eventID); got != 101 {
		t.Fatalf("pending backlog rows = %d, want 101", got)
	}

	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		worker.Run(workCtx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitForCondition(t, "worker drains 101-row backlog without manual ProcessDue", func() bool {
		var sent, notices int
		_ = p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND status='sent' AND attempt=1`, f.tenantA, eventID).Scan(&sent)
		_ = p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID).Scan(&notices)
		return sent == 101 && notices == 101
	})

	// Expired lease is recovered by the same running worker.
	leaseEvent, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: clock.Now(), TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append lease event: %v", err)
	}
	claimAt := clock.Now().Add(10 * time.Minute)
	leaseRow, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: clock.Now(), UpdatedAt: clock.Now(), EventID: leaseEvent.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, NextAt: claimAt, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("enqueue lease row: %v", err)
	}
	claims, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: leaseEvent.EventID, Limit: 1}, claimAt, claimAt.Add(30*time.Second))
	if err != nil || len(claims) != 1 || claims[0].ID != leaseRow.ID || claims[0].Status != OutboxLeased {
		t.Fatalf("manual claim lease row = %+v, %v", claims, err)
	}
	clock.Set(claimAt.Add(31 * time.Second))
	waitForCondition(t, "worker reclaims expired lease", func() bool {
		stored, found, err := p.pgStore.GetOutbox(ctx, f.tenantA, leaseRow.ID)
		return err == nil && found && stored.Status == OutboxSent && stored.Attempt == 2 && stored.Lease == nil
	})
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND user_id=$3::uuid`, f.tenantA, leaseEvent.EventID, f.memberA); got != 1 {
		t.Fatalf("lease recovered notices = %d, want 1", got)
	}
}

type selectiveFlakyReader struct {
	inner      trace.EventReader
	mu         sync.Mutex
	failEvent  string
	failureCnt int
}

func (r *selectiveFlakyReader) GetEvent(ctx context.Context, tenantID, eventID string) (trace.EventEnvelope, bool, error) {
	r.mu.Lock()
	if eventID == r.failEvent && r.failureCnt > 0 {
		r.failureCnt--
		r.mu.Unlock()
		return trace.EventEnvelope{}, false, errors.New("injected transient event read failure")
	}
	r.mu.Unlock()
	return r.inner.GetEvent(ctx, tenantID, eventID)
}

func TestPGWorkerRuntimeBackoffDeadAndPermissionNoAutoRetry(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()
	clock := newTestClock(f.now)

	targetEvent, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: clock.Now(), TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append target event: %v", err)
	}
	reader := &selectiveFlakyReader{inner: p.pgEvents, failEvent: targetEvent.EventID, failureCnt: 100}
	worker := NewService(p.pgStore, reader, f.authorizer, p.sink)
	worker.Now = clock.Now
	worker.PollInterval = 5 * time.Millisecond
	worker.MaxAttempts = 6
	workCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		worker.Run(workCtx)
		close(done)
	}()
	defer func() {
		cancel()
		<-done
	}()

	row, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: clock.Now(), UpdatedAt: clock.Now(), EventID: targetEvent.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, NextAt: clock.Now(), Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("enqueue target row: %v", err)
	}
	start := clock.Now()
	expectPending := func(attempt int, nextAt time.Time) {
		t.Helper()
		waitForCondition(t, fmt.Sprintf("attempt %d pending next_at %s", attempt, nextAt), func() bool {
			stored, found, err := p.pgStore.GetOutbox(ctx, f.tenantA, row.ID)
			return err == nil && found && stored.Status == OutboxPending && stored.Attempt == attempt && stored.NextAt.Equal(nextAt)
		})
	}
	expectPending(1, start.Add(time.Second))
	clock.Set(start.Add(time.Second))
	expectPending(2, start.Add(3*time.Second))
	clock.Set(start.Add(3 * time.Second))
	expectPending(3, start.Add(7*time.Second))
	clock.Set(start.Add(7 * time.Second))
	expectPending(4, start.Add(15*time.Second))
	clock.Set(start.Add(15 * time.Second))
	expectPending(5, start.Add(31*time.Second))
	clock.Set(start.Add(31 * time.Second))
	waitForCondition(t, "sixth attempt dead", func() bool {
		stored, found, err := p.pgStore.GetOutbox(ctx, f.tenantA, row.ID)
		return err == nil && found && stored.Status == OutboxDead && stored.Attempt == 6 && stored.Lease == nil
	})
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='max_attempts_exhausted' AND target_id=$2::uuid`, f.tenantA, row.ID); got != 1 {
		t.Fatalf("dead-letter audits = %d, want 1", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='delivery_error' AND target_id=$2::uuid`, f.tenantA, row.ID); got != 5 {
		t.Fatalf("retryable delivery audits = %d, want 5", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, targetEvent.EventID); got != 0 {
		t.Fatalf("notices after dead letter = %d, want 0", got)
	}

	// Permission failure marks failed on first attempt and is never auto-retried.
	permEvent, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: clock.Now(), TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.noAccessA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append permission event: %v", err)
	}
	permRow, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: clock.Now(), UpdatedAt: clock.Now(), EventID: permEvent.EventID,
		Destination: NoticeDestinationPrefix + f.noAccessA, NextAt: clock.Now(), Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("enqueue permission row: %v", err)
	}
	waitForCondition(t, "permission failure marked failed", func() bool {
		stored, found, err := p.pgStore.GetOutbox(ctx, f.tenantA, permRow.ID)
		return err == nil && found && stored.Status == OutboxFailed && stored.Attempt == 1 && stored.Lease == nil
	})
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='permission_denied' AND target_id=$2::uuid`, f.tenantA, permRow.ID); got != 1 {
		t.Fatalf("permission denial audits = %d, want 1", got)
	}

	// Advancing time must not re-claim dead or permission-failed rows.
	clock.Advance(time.Hour)
	time.Sleep(60 * time.Millisecond)
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantA, row.ID); stored.Status != OutboxDead || stored.Attempt != 6 {
		t.Fatalf("dead row changed after time advance: %+v", stored)
	}
	if stored, _, _ := p.pgStore.GetOutbox(ctx, f.tenantA, permRow.ID); stored.Status != OutboxFailed || stored.Attempt != 1 {
		t.Fatalf("permission-failed row auto-retried: %+v", stored)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='permission_denied' AND target_id=$2::uuid`, f.tenantA, permRow.ID); got != 1 {
		t.Fatalf("permission denial audits after advance = %d, want 1", got)
	}
}

// installAuditFailureTrigger injects a failure for one fixture event's
// notice.deliver diagnostic so audit write failures can be verified without
// touching other audit rows.
func installAuditFailureTrigger(t *testing.T, p *pgNoticeFixture, eventID string) func() {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")
	fn := "notice_audit_fault_fn_" + suffix
	trig := "notice_audit_fault_trg_" + suffix
	if _, err := p.pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION collab.%s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected notice audit failure';
		END;
		$$`, fn)); err != nil {
		t.Fatalf("create audit fault function: %v", err)
	}
	if _, err := p.pool.Exec(ctx, fmt.Sprintf(`
		CREATE TRIGGER %s
			BEFORE INSERT ON audit_event
			FOR EACH ROW
			WHEN (NEW.action = 'notice.deliver' AND NEW.target_id = '%s'::uuid)
			EXECUTE FUNCTION collab.%s()`, trig, eventID, fn)); err != nil {
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fn))
		t.Fatalf("create audit fault trigger: %v", err)
	}
	cleaned := false
	cleanup := func() {
		if cleaned {
			return
		}
		cleaned = true
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON audit_event`, trig))
		_, _ = p.pool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fn))
	}
	t.Cleanup(cleanup)
	return cleanup
}

func TestPGMissingRecipientDiagnosticsRollbackCommitAndReplay(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()

	conn, err := p.pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE notice_diag_source_probe (id UUID PRIMARY KEY, note TEXT) ON COMMIT PRESERVE ROWS`); err != nil {
		t.Fatalf("create diagnostic source probe table: %v", err)
	}
	sourceRows := func(id string) int {
		t.Helper()
		var n int
		if err := conn.QueryRow(ctx, `SELECT count(*) FROM notice_diag_source_probe WHERE id=$1::uuid`, id).Scan(&n); err != nil {
			t.Fatalf("count diagnostic source probe: %v", err)
		}
		return n
	}
	auditRows := func(eventID string) int {
		t.Helper()
		return p.auditCount(t, `
			SELECT count(*) FROM audit_event
			 WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure'
			   AND target_type='event' AND target_id=$2::uuid`, f.tenantA, eventID)
	}

	agentID := uuid.NewString()
	cases := []struct {
		name       string
		wantReason string
		payload    func(requirementID string) map[string]any
		refs       func() map[string]any
	}{
		{
			name:       "pending without explicit recipient fields",
			wantReason: RecipientReasonMissing,
			payload: func(requirementID string) map[string]any {
				return map[string]any{"requirement_id": requirementID}
			},
			refs: func() map[string]any { return map[string]any{} },
		},
		{
			name:       "agent-only explicit recipients",
			wantReason: RecipientReasonAgentOnly,
			payload: func(requirementID string) map[string]any {
				return map[string]any{
					"requirement_id": requirementID,
					"recipient_ids":  []any{map[string]any{"kind": "agent", "id": agentID}},
				}
			},
			refs: func() map[string]any { return map[string]any{} },
		},
		{
			name:       "invalid explicit recipients",
			wantReason: RecipientReasonInvalid,
			payload: func(requirementID string) map[string]any {
				return map[string]any{
					"requirement_id": requirementID,
					"recipient_ids":  []any{"not-a-uuid"},
				}
			},
			refs: func() map[string]any { return map[string]any{} },
		},
		{
			name:       "empty explicit recipient list",
			wantReason: RecipientReasonEmpty,
			payload: func(requirementID string) map[string]any {
				return map[string]any{"requirement_id": requirementID, "recipient_ids": []any{}}
			},
			refs: func() map[string]any { return map[string]any{} },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			requirementID := uuid.NewString()
			eventID := uuid.NewString()
			traceID := uuid.NewString()
			input := trace.EventInput{
				EventID:    eventID,
				TenantID:   f.tenantA,
				Scope:      scope,
				Source:     trace.SourceExecution,
				EntityType: "requirement",
				EntityID:   requirementID,
				Type:       "review.requested",
				Actor:      trace.UserActor(f.memberA),
				OccurredAt: f.now,
				TraceID:    traceID,
				Refs:       tc.refs(),
				Payload:    tc.payload(requirementID),
			}

			// Caller-owned source transaction rolls back together with the
			// notice diagnostic; no ghost audit row survives.
			rollbackSourceID := uuid.NewString()
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatalf("begin rollback transaction: %v", err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO notice_diag_source_probe (id, note) VALUES ($1::uuid, $2)`, rollbackSourceID, "rolled back source"); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("insert rollback source probe: %v", err)
			}
			ev, err := p.traceSvc.AppendEventTx(ctx, tx, input)
			if err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("AppendEventTx missing-recipient event: %v", err)
			}
			if ev.EventID != eventID {
				_ = tx.Rollback(ctx)
				t.Fatalf("event id = %s, want %s", ev.EventID, eventID)
			}
			if err := tx.Rollback(ctx); err != nil {
				t.Fatalf("rollback missing-recipient transaction: %v", err)
			}
			if got := sourceRows(rollbackSourceID); got != 0 {
				t.Fatalf("source write rows after rollback = %d, want 0", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("event rows after rollback = %d, want 0", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("inbox consumer markers after rollback = %d, want 0", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("outbox rows after rollback = %d, want 0", got)
			}
			if got := auditRows(eventID); got != 0 {
				t.Fatalf("missing-recipient diagnostic audits after rollback = %d, want 0", got)
			}

			// Commit path without running the post-commit delivery hook still
			// persists one desensitized diagnostic and zero delivery work.
			commitSourceID := uuid.NewString()
			tx, err = conn.Begin(ctx)
			if err != nil {
				t.Fatalf("begin commit transaction: %v", err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO notice_diag_source_probe (id, note) VALUES ($1::uuid, $2)`, commitSourceID, "committed source"); err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("insert commit source probe: %v", err)
			}
			ev, err = p.traceSvc.AppendEventTx(ctx, tx, input)
			if err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("AppendEventTx committed missing-recipient event: %v", err)
			}
			if ev.EventID != eventID {
				_ = tx.Rollback(ctx)
				t.Fatalf("committed event id = %s, want %s", ev.EventID, eventID)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatalf("commit missing-recipient transaction: %v", err)
			}
			if got := sourceRows(commitSourceID); got != 1 {
				t.Fatalf("source write rows after commit = %d, want 1", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID); got != 1 {
				t.Fatalf("event rows after commit = %d, want 1", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND consumer='notice'`, f.tenantA, eventID); got != 1 {
				t.Fatalf("inbox consumer markers after commit = %d, want 1", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("outbox rows after commit = %d, want 0", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("notice rows after commit = %d, want 0", got)
			}
			if got := auditRows(eventID); got != 1 {
				t.Fatalf("missing-recipient diagnostic audits after commit = %d, want 1", got)
			}
			var reason, metaEventType, metaNoticeType, tenantID, workspaceID, projectID, requestID, actorType, actorID string
			var metaKeys int
			if err := p.pool.QueryRow(ctx, `
				SELECT reason_code, metadata->>'event_type', metadata->>'notice_type',
				       (SELECT count(*) FROM jsonb_object_keys(metadata)),
				       tenant_id::text, workspace_id::text, project_id::text,
				       request_id, actor_type, actor_id::text
				  FROM audit_event
				 WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure'
				   AND target_type='event' AND target_id=$2::uuid`, f.tenantA, eventID).Scan(
				&reason, &metaEventType, &metaNoticeType, &metaKeys,
				&tenantID, &workspaceID, &projectID, &requestID, &actorType, &actorID,
			); err != nil {
				t.Fatalf("load missing-recipient diagnostic audit: %v", err)
			}
			if reason != tc.wantReason || metaEventType != "review.requested" || metaNoticeType != string(TypeReviewPending) || metaKeys != 2 {
				t.Fatalf("diagnostic audit = reason %q event_type %q notice_type %q metadata_keys %d, want %q/review.requested/%s/2",
					reason, metaEventType, metaNoticeType, metaKeys, tc.wantReason, TypeReviewPending)
			}
			if tenantID != f.tenantA || workspaceID != f.wsA || projectID != f.projA || requestID != traceID || actorType != "user" || actorID != f.memberA {
				t.Fatalf("diagnostic audit attribution = tenant %q workspace %q project %q request %q actor %q/%q",
					tenantID, workspaceID, projectID, requestID, actorType, actorID)
			}

			// Replaying the same event in a new transaction finds the consumer
			// marker and adds no event, outbox, notice or audit row.
			tx, err = conn.Begin(ctx)
			if err != nil {
				t.Fatalf("begin replay transaction: %v", err)
			}
			replayed, err := p.traceSvc.AppendEventTx(ctx, tx, input)
			if err != nil {
				_ = tx.Rollback(ctx)
				t.Fatalf("AppendEventTx replay: %v", err)
			}
			if replayed.EventID != eventID {
				_ = tx.Rollback(ctx)
				t.Fatalf("replayed event id = %s, want %s", replayed.EventID, eventID)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatalf("commit replay transaction: %v", err)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID); got != 1 {
				t.Fatalf("event rows after replay = %d, want 1", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND consumer='notice'`, f.tenantA, eventID); got != 1 {
				t.Fatalf("inbox consumer markers after replay = %d, want 1", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("outbox rows after replay = %d, want 0", got)
			}
			if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID); got != 0 {
				t.Fatalf("notice rows after replay = %d, want 0", got)
			}
			if got := auditRows(eventID); got != 1 {
				t.Fatalf("missing-recipient diagnostic audits after replay = %d, want 1", got)
			}
		})
	}
}

func TestPGMissingRecipientDiagnosticAuditFailureRollsBackTransaction(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()

	requirementID := uuid.NewString()
	eventID := uuid.NewString()
	input := trace.EventInput{
		EventID:    eventID,
		TenantID:   f.tenantA,
		Scope:      scope,
		Source:     trace.SourceExecution,
		EntityType: "requirement",
		EntityID:   requirementID,
		Type:       "review.requested",
		Actor:      trace.UserActor(f.memberA),
		OccurredAt: f.now,
		TraceID:    uuid.NewString(),
		Refs:       map[string]any{},
		Payload:    map[string]any{"requirement_id": requirementID},
	}
	cleanupAuditFault := installAuditFailureTrigger(t, p, eventID)
	counts := func() (events, markers, outbox, notices, audits int) {
		t.Helper()
		events = p.auditCount(t, `SELECT count(*) FROM collab.event WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, eventID)
		markers = p.auditCount(t, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND consumer='notice'`, f.tenantA, eventID)
		outbox = p.auditCount(t, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID)
		notices = p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID)
		audits = p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND target_type='event' AND target_id=$2::uuid`, f.tenantA, eventID)
		return events, markers, outbox, notices, audits
	}
	assertZero := func(stage string) {
		t.Helper()
		events, markers, outbox, notices, audits := counts()
		if events != 0 || markers != 0 || outbox != 0 || notices != 0 || audits != 0 {
			t.Fatalf("%s rows = event:%d marker:%d outbox:%d notice:%d audit:%d, want all 0", stage, events, markers, outbox, notices, audits)
		}
	}

	// Caller-owned transaction fails when the diagnostic audit write fails, so
	// the event and marker roll back instead of committing without a diagnostic.
	tx, err := p.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin audit failure transaction: %v", err)
	}
	if _, err := p.traceSvc.AppendEventTx(ctx, tx, input); err == nil {
		_ = tx.Rollback(ctx)
		t.Fatal("AppendEventTx with injected diagnostic audit failure must fail")
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback audit failure transaction: %v", err)
	}
	assertZero("caller-owned rollback")

	// Service-owned AppendEvent uses the same transactional subscriber and
	// also leaves nothing behind.
	if _, err := p.traceSvc.AppendEvent(ctx, input); err == nil {
		t.Fatal("AppendEvent with injected diagnostic audit failure must fail")
	}
	assertZero("service-owned rollback")

	cleanupAuditFault()
	tx, err = p.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin audit recovery transaction: %v", err)
	}
	if _, err := p.traceSvc.AppendEventTx(ctx, tx, input); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("AppendEventTx after audit fault removal: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit audit recovery transaction: %v", err)
	}
	events, markers, outbox, notices, audits := counts()
	if events != 1 || markers != 1 || outbox != 0 || notices != 0 || audits != 1 {
		t.Fatalf("recovered rows = event:%d marker:%d outbox:%d notice:%d audit:%d, want 1/1/0/0/1",
			events, markers, outbox, notices, audits)
	}
}
