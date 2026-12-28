package notice

import (
	"context"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

func pgNoticeDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run notice persistence integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing notice integration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

// ensureNoticeTestAuditSchema creates the upstream audit_event table in an
// empty isolated test database, matching the trace integration fixture.
func ensureNoticeTestAuditSchema(t *testing.T, pool *pgxpool.Pool) func() {
	t.Helper()
	ctx := context.Background()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.audit_event') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check audit_event table: %v", err)
	}
	if exists {
		return func() {}
	}
	stmts := []string{
		`CREATE TABLE audit_event (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			tenant_id UUID,
			workspace_id UUID,
			project_id UUID,
			category TEXT NOT NULL,
			action TEXT NOT NULL,
			actor_type TEXT NOT NULL CHECK (actor_type IN ('user','agent','system','platform_admin')),
			actor_id UUID,
			target_type TEXT NOT NULL,
			target_id UUID,
			result TEXT NOT NULL CHECK (result IN ('success','denied','failure')),
			reason_code TEXT,
			metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
			request_id TEXT,
			ip TEXT
		)`,
		`CREATE OR REPLACE FUNCTION audit_event_append_only() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'audit_event is append-only';
		END;
		$$ LANGUAGE plpgsql`,
		`DROP TRIGGER IF EXISTS trg_audit_event_append_only ON audit_event`,
		`CREATE TRIGGER trg_audit_event_append_only
			BEFORE UPDATE OR DELETE ON audit_event
			FOR EACH ROW EXECUTE FUNCTION audit_event_append_only()`,
	}
	for i, stmt := range stmts {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("create test audit_event schema statement %d: %v", i, err)
		}
	}
	return func() {
		cleanupCtx := context.Background()
		_, _ = pool.Exec(cleanupCtx, `DROP TABLE IF EXISTS audit_event`)
		_, _ = pool.Exec(cleanupCtx, `DROP FUNCTION IF EXISTS audit_event_append_only()`)
	}
}

type pgNoticeFixture struct {
	*noticeFixture
	pool     *pgxpool.Pool
	pgStore  *PGStore
	pgEvents *trace.PGEventStore
	traceSvc *trace.Service
	sink     collabv1.AuditSink
}

func newPGNoticeFixture(t *testing.T) *pgNoticeFixture {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgNoticeDatabaseURL(t))
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS collab CASCADE`); err != nil {
		t.Fatalf("drop collab schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS collab CASCADE`)
	})
	t.Cleanup(ensureNoticeTestAuditSchema(t, pool))
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("apply collab migrations: %v", err)
	}

	f := newNoticeFixture(t)
	sink := collabv1.NewDBAuditSink(pool)
	f.authorizer.Audit = sink
	pgStore := NewPGStore(pool)
	pgEvents := trace.NewPGEventStore(pool, pool)
	pgEvents.Now = func() time.Time { return f.now }
	svc := NewService(pgStore, pgEvents, f.authorizer, sink)
	svc.Now = func() time.Time { return f.now }
	traceSvc := trace.NewService(pgEvents, trace.NewPGRelationStore(pool), trace.NewPGAuditQuery(pool), sink, f.authorizer)
	traceSvc.Now = func() time.Time { return f.now }
	traceSvc.Tx = pool
	traceSvc.Subscriber = svc
	f.svc = svc
	return &pgNoticeFixture{
		noticeFixture: f,
		pool:          pool,
		pgStore:       pgStore,
		pgEvents:      pgEvents,
		traceSvc:      traceSvc,
		sink:          sink,
	}
}

func (p *pgNoticeFixture) auditCount(t *testing.T, query string, args ...any) int {
	t.Helper()
	var count int
	if err := p.pool.QueryRow(context.Background(), query, args...).Scan(&count); err != nil {
		t.Fatalf("audit count query failed: %v", err)
	}
	return count
}

func TestPGNoticeDeliveryDedupeListPaginationAndMarkRead(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()

	handoverID1 := uuid.NewString()
	eventID1 := uuid.NewString()
	traceID1 := uuid.NewString()
	input1 := trace.EventInput{
		EventID:    eventID1,
		TenantID:   f.tenantA,
		Scope:      scope,
		Source:     trace.SourceExecution,
		EntityType: "handover",
		EntityID:   handoverID1,
		Type:       "handover.created",
		Actor:      trace.UserActor(f.memberA),
		OccurredAt: f.now,
		TraceID:    traceID1,
		Refs:       map[string]any{"recipient_ids": []any{f.memberA, f.memberB, f.memberA}},
		Payload:    map[string]any{"handover_id": handoverID1},
	}
	ev1, err := p.traceSvc.AppendEvent(ctx, input1)
	if err != nil {
		t.Fatalf("AppendEvent(1) error = %v", err)
	}
	if ev1.EventID != eventID1 {
		t.Fatalf("event id = %s, want %s", ev1.EventID, eventID1)
	}
	// Replaying the same event id must not duplicate notices or outbox rows.
	if _, err := p.traceSvc.AppendEvent(ctx, input1); err != nil {
		t.Fatalf("AppendEvent(1 replay) error = %v", err)
	}
	var noticeCount, outboxCount int
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, eventID1).Scan(&noticeCount); err != nil {
		t.Fatalf("count notices: %v", err)
	}
	if noticeCount != 2 {
		t.Fatalf("notice rows after replay = %d, want 2", noticeCount)
	}
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND status='sent' AND attempt=1`, f.tenantA, eventID1).Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 2 {
		t.Fatalf("sent outbox rows = %d, want 2", outboxCount)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='success' AND target_type='notice_outbox' AND target_id IN (SELECT id FROM collab.outbox WHERE tenant_id=$1::uuid AND event_id=$2::uuid)`, f.tenantA, eventID1); got != 2 {
		t.Fatalf("delivery success audit rows = %d, want 2", got)
	}

	// Two more events for memberA only, advancing created_at.
	var handoverIDs []string
	handoverIDs = append(handoverIDs, handoverID1)
	for i := 0; i < 2; i++ {
		f.advance(time.Second)
		handoverID := uuid.NewString()
		handoverIDs = append(handoverIDs, handoverID)
		if _, err := p.traceSvc.AppendEvent(ctx, trace.EventInput{
			TenantID:   f.tenantA,
			Scope:      scope,
			Source:     trace.SourceExecution,
			EntityType: "handover",
			EntityID:   handoverID,
			Type:       "handover.created",
			Actor:      trace.UserActor(f.memberA),
			OccurredAt: f.now,
			Refs:       map[string]any{"recipient_id": f.memberA},
			Payload:    map[string]any{"handover_id": handoverID},
		}); err != nil {
			t.Fatalf("AppendEvent(%d) error = %v", i+2, err)
		}
	}

	// Cursor pagination over persistent notices: 1 item per page, 3 items.
	identityA := f.identity(f.memberA)
	seen := map[string]bool{}
	var cursorTime time.Time
	cursorID := ""
	var ordered []NoticeView
	for pageNo := 0; pageNo < 5; pageNo++ {
		page := collabv1.Page{Limit: 1, AfterKey: "", AfterID: ""}
		if !cursorTime.IsZero() {
			page.AfterKey = cursorTime.Format(time.RFC3339Nano)
			page.AfterID = cursorID
		}
		res, listErr := p.svc.List(ctx, identityA, f.scopeTenantA(), ListOptions{}, page, uuid.NewString())
		if listErr != nil {
			t.Fatalf("List page %d error = %v", pageNo, listErr)
		}
		if len(res.Items) == 0 {
			break
		}
		item := res.Items[0]
		if seen[item.ID] {
			t.Fatalf("duplicate notice %s across pages", item.ID)
		}
		seen[item.ID] = true
		ordered = append(ordered, item)
		if !res.HasMore {
			break
		}
		parsed, err := time.Parse(time.RFC3339Nano, res.NextSortKey)
		if err != nil {
			t.Fatalf("parse next sort key: %v", err)
		}
		cursorTime, cursorID = parsed, res.NextID
	}
	if len(ordered) != 3 {
		t.Fatalf("paginated notices = %d, want 3", len(ordered))
	}
	if ordered[0].JumpLink != "/collab/handovers/"+handoverIDs[2] ||
		ordered[1].JumpLink != "/collab/handovers/"+handoverIDs[1] ||
		ordered[2].JumpLink != "/collab/handovers/"+handoverIDs[0] {
		t.Fatalf("pagination order = %s, %s, %s", ordered[0].JumpLink, ordered[1].JumpLink, ordered[2].JumpLink)
	}
	if ordered[0].State != NoticeStateUnread || ordered[2].EventID != eventID1 {
		t.Errorf("first/last page fields unexpected: %+v / %+v", ordered[0], ordered[2])
	}

	// memberB only sees their own notice (from event1).
	resB, listErr := p.svc.List(ctx, f.identity(f.memberB), f.scopeTenantA(), ListOptions{}, collabv1.Page{Limit: 50}, uuid.NewString())
	if listErr != nil || len(resB.Items) != 1 || resB.Items[0].EventID != eventID1 {
		t.Fatalf("memberB notices = %+v, %v", resB, listErr)
	}

	// Mark read persists rev/read_at and audits once; mark more than one row
	// then page rendered correctly.
	target := ordered[0]
	readReq := uuid.NewString()
	view, markErr := p.svc.MarkRead(ctx, identityA, target.ID, target.Rev, readReq)
	if markErr != nil {
		t.Fatalf("MarkRead() error = %v", markErr)
	}
	if view.State != NoticeStateRead || view.Rev != 2 || view.ReadAt == nil {
		t.Fatalf("MarkRead() view = %+v", view)
	}
	var dbRev int64
	var dbReadAt *time.Time
	if err := p.pool.QueryRow(ctx, `SELECT rev, read_at FROM collab.notice WHERE tenant_id=$1::uuid AND id=$2::uuid`, f.tenantA, target.ID).Scan(&dbRev, &dbReadAt); err != nil {
		t.Fatalf("load notice row: %v", err)
	}
	if dbRev != 2 || dbReadAt == nil {
		t.Fatalf("persisted notice rev=%d read_at=%v, want rev 2 and non-null read_at", dbRev, dbReadAt)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.read' AND result='success' AND target_id=$2::uuid AND request_id=$3`, f.tenantA, target.ID, readReq); got != 1 {
		t.Fatalf("read success audit rows = %d, want 1", got)
	}
	// Idempotent replay with current rev produces no new audit.
	if _, err := p.svc.MarkRead(ctx, identityA, target.ID, view.Rev, uuid.NewString()); err != nil {
		t.Fatalf("MarkRead() replay error = %v", err)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.read' AND result='success' AND target_id=$2::uuid`, f.tenantA, target.ID); got != 1 {
		t.Fatalf("read audit rows after replay = %d, want 1", got)
	}
	if res, listErr := p.svc.List(ctx, identityA, f.scopeTenantA(), ListOptions{State: NoticeStateRead}, collabv1.Page{Limit: 50}, uuid.NewString()); listErr != nil || len(res.Items) != 1 || res.Items[0].ID != target.ID {
		t.Fatalf("state=read list = %+v, %v", res, listErr)
	}
	if res, listErr := p.svc.List(ctx, identityA, f.scopeTenantA(), ListOptions{State: NoticeStateUnread}, collabv1.Page{Limit: 50}, uuid.NewString()); listErr != nil || len(res.Items) != 2 {
		t.Fatalf("state=unread list = %+v, %v", res, listErr)
	}
	if _, err := p.svc.MarkRead(ctx, f.identity(f.memberB), target.ID, view.Rev, uuid.NewString()); err == nil || err.Code != collabv1.CodeNotFound {
		t.Fatalf("other user MarkRead error = %v, want NOT_FOUND", err)
	}

	// Failure reporting via the trace service writes a failure notice.
	reportReqID := uuid.NewString()
	failureKey := uuid.NewString()
	failEv, err := p.traceSvc.ReportFailure(ctx, trace.FailureReport{
		Kind:       trace.FailureAgentBlocked,
		Source:     trace.SourceExecution,
		Scope:      scope,
		Actor:      trace.UserActor(f.memberA),
		EntityType: "handover",
		EntityID:   handoverIDs[0],
		TaskID:     uuid.NewString(),
		Reason:     "agent blocked on pending decision",
		ErrorCode:  "E_BLOCKED",
		TraceID:    reportReqID,
		OccurredAt: f.now,
		Refs:       map[string]any{"owner_id": f.memberA},
		Payload:    map[string]any{"handover_id": handoverIDs[0]},
	})
	if err != nil {
		t.Fatalf("ReportFailure() error = %v", err)
	}
	if failEv.Type != trace.EventTypeAgentBlocked {
		t.Fatalf("failure event type = %s", failEv.Type)
	}
	resBlocked, listErr := p.svc.List(ctx, identityA, f.scopeTenantA(), ListOptions{Types: []string{string(TypeAgentBlocked)}}, collabv1.Page{Limit: 50}, uuid.NewString())
	if listErr != nil || len(resBlocked.Items) != 1 || resBlocked.Items[0].EventID != failEv.EventID || !strings.HasPrefix(resBlocked.Items[0].JumpLink, "/collab/history?event=") {
		t.Fatalf("agent_blocked list = %+v, %v", resBlocked, listErr)
	}
	if failEv.EventID != "" {
		if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND user_id=$3::uuid`, f.tenantA, failEv.EventID, f.memberA); got != 1 {
			t.Fatalf("failure notice rows = %d, want 1", got)
		}
	}
	_ = failureKey
}

func TestPGNoticeOutboxClaimLeaseRetryDeadAndPermission(t *testing.T) {
	p := newPGNoticeFixture(t)
	ctx := context.Background()
	f := p.noticeFixture
	scope := f.scopeProjA()

	// --- Claim concurrency: two workers race for one due row; SKIP LOCKED
	// grants it to exactly one and increments attempt once.
	ev1, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append event 1: %v", err)
	}
	row1, created, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: ev1.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, NextAt: f.now, Status: OutboxPending,
	})
	if err != nil || !created {
		t.Fatalf("EnqueueOutbox(row1) = %+v, %v, %v", row1, created, err)
	}
	if dup, created, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, EventID: ev1.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, Status: OutboxPending,
	}); err != nil || created || dup.ID != row1.ID {
		t.Fatalf("duplicate EnqueueOutbox(row1) = %+v, %v, %v", dup, created, err)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([][]OutboxRecord, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: ev1.EventID, Limit: 1}, f.now, f.now.Add(30*time.Second))
		}(i)
	}
	close(start)
	wg.Wait()
	var claimedRows []OutboxRecord
	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent ClaimOutbox[%d] error = %v", i, errs[i])
		}
		claimedRows = append(claimedRows, results[i]...)
	}
	if len(claimedRows) != 1 {
		t.Fatalf("concurrent claim returned %d rows, want 1 (SKIP LOCKED)", len(claimedRows))
	}
	if claimedRows[0].Attempt != 1 || claimedRows[0].Status != OutboxLeased || claimedRows[0].Lease == nil || claimedRows[0].Rev <= row1.Rev {
		t.Fatalf("claimed row = %+v, want leased attempt 1", claimedRows[0])
	}
	// Active lease hides the row from another claim.
	if again, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: ev1.EventID, Limit: 1}, f.now.Add(time.Second), f.now.Add(time.Minute)); err != nil || len(again) != 0 {
		t.Fatalf("claim during lease = %+v, %v; want 0", again, err)
	}
	// Expired lease is reclaimable with attempt incremented.
	expiredAt := f.now.Add(31 * time.Second)
	reclaimed, err := p.pgStore.ClaimOutbox(ctx, OutboxClaimFilter{TenantID: f.tenantA, EventID: ev1.EventID, Limit: 1}, expiredAt, expiredAt.Add(30*time.Second))
	if err != nil || len(reclaimed) != 1 || reclaimed[0].Attempt != 2 {
		t.Fatalf("claim after lease expiry = %+v, %v", reclaimed, err)
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, row1.ID, 1, claimedRows[0].Rev, OutboxSent, expiredAt, nil, expiredAt, f.memberA); err == nil {
		t.Fatal("stale attempt 1 completion must fail")
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, row1.ID, 2, claimedRows[0].Rev, OutboxSent, expiredAt, nil, expiredAt, f.memberA); err == nil {
		t.Fatal("stale claim rev completion must fail")
	}
	if err := p.pgStore.CompleteOutbox(ctx, f.tenantA, row1.ID, 2, reclaimed[0].Rev, OutboxSent, expiredAt, nil, expiredAt, f.memberA); err != nil {
		t.Fatalf("complete reclaimed row error = %v", err)
	}

	// --- Retryable failures back off then dead-letter; manual retry reuses the
	// same row and succeeds with a healthy event reader.
	ev2, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.memberA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append event 2: %v", err)
	}
	row2, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: ev2.EventID,
		Destination: NoticeDestinationPrefix + f.memberA, NextAt: f.now, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(row2) error = %v", err)
	}
	reader := &flakyReader{inner: p.pgEvents, failures: 100}
	svc := NewService(p.pgStore, reader, f.authorizer, p.sink)
	svc.MaxAttempts = 3
	svc.Now = func() time.Time { return f.now }
	if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue attempt 1 = %d, %v", processed, procErr)
	}
	dbRow, found, err := p.pgStore.GetOutbox(ctx, f.tenantA, row2.ID)
	if err != nil || !found {
		t.Fatalf("GetOutbox(row2) = %+v, %v, %v", dbRow, found, err)
	}
	if dbRow.Status != OutboxPending || dbRow.Attempt != 1 || dbRow.Lease != nil || !dbRow.NextAt.Equal(f.now.Add(time.Second)) {
		t.Fatalf("row2 after attempt 1 = %+v", dbRow)
	}
	// Attempt 2 after 1s, then attempt 3 after 2s goes dead.
	for attempt := 2; attempt <= 3; attempt++ {
		f.now = dbRow.NextAt
		if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 1 {
			t.Fatalf("ProcessDue attempt %d = %d, %v", attempt, processed, procErr)
		}
		dbRow, _, err = p.pgStore.GetOutbox(ctx, f.tenantA, row2.ID)
		if err != nil {
			t.Fatalf("GetOutbox attempt %d: %v", attempt, err)
		}
		if dbRow.Attempt != attempt {
			t.Fatalf("attempt = %d, want %d", dbRow.Attempt, attempt)
		}
	}
	if dbRow.Status != OutboxDead || dbRow.Attempt != 3 || dbRow.Lease != nil {
		t.Fatalf("row2 after exhausting attempts = %+v, want dead", dbRow)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='max_attempts_exhausted' AND target_id=$2::uuid`, f.tenantA, row2.ID); got != 1 {
		t.Fatalf("dead-letter audit rows = %d, want 1", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, ev2.EventID); got != 0 {
		t.Fatalf("notices after dead letter = %d, want 0", got)
	}
	reader.mu.Lock()
	reader.failures = 0
	reader.mu.Unlock()
	revBeforeRetry := dbRow.Rev
	retried, changed, err := svc.RetryOutbox(ctx, f.identity(f.adminA), f.tenantA, row2.ID, "manual retry")
	if err != nil || !changed {
		t.Fatalf("RetryOutbox(row2) = %+v, %v, %v", retried, changed, err)
	}
	if retried.ID != row2.ID || retried.EventID != ev2.EventID || retried.Destination != row2.Destination ||
		retried.Status != OutboxPending || retried.Attempt != 0 || retried.Lease != nil || retried.Rev != revBeforeRetry+1 {
		t.Fatalf("retried row2 = %+v, original = %+v, revBeforeRetry=%d", retried, row2, revBeforeRetry)
	}
	if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue after manual retry = %d, %v", processed, procErr)
	}
	finalRow, _, err := p.pgStore.GetOutbox(ctx, f.tenantA, row2.ID)
	if err != nil || finalRow.Status != OutboxSent || finalRow.Attempt != 1 || finalRow.ID != row2.ID {
		t.Fatalf("row2 after manual retry = %+v, %v", finalRow, err)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid AND user_id=$3::uuid`, f.tenantA, ev2.EventID, f.memberA); got != 1 {
		t.Fatalf("notice after manual retry = %d, want 1", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.outbox.retry' AND result='success' AND target_id=$2::uuid`, f.tenantA, row2.ID); got != 1 {
		t.Fatalf("manual retry audit rows = %d, want 1", got)
	}

	// --- Permission failure marks failed and is never auto-retried.
	ev3, err := p.pgEvents.Append(ctx, trace.EventInput{
		TenantID: f.tenantA, Scope: scope, Source: trace.SourceExecution,
		EntityType: "handover", EntityID: uuid.NewString(), Type: "handover.created",
		Actor: trace.UserActor(f.memberA), OccurredAt: f.now, TraceID: uuid.NewString(),
		Refs: map[string]any{"recipient_id": f.noAccessA}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("append event 3: %v", err)
	}
	row3, _, err := p.pgStore.EnqueueOutbox(ctx, OutboxRecord{
		TenantID: f.tenantA, Scope: scope, CreatedBy: f.memberA, UpdatedBy: f.memberA,
		CreatedAt: f.now, UpdatedAt: f.now, EventID: ev3.EventID,
		Destination: NoticeDestinationPrefix + f.noAccessA, NextAt: f.now, Status: OutboxPending,
	})
	if err != nil {
		t.Fatalf("EnqueueOutbox(row3) error = %v", err)
	}
	if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue permission run = %d, %v", processed, procErr)
	}
	deniedRow, _, err := p.pgStore.GetOutbox(ctx, f.tenantA, row3.ID)
	if err != nil || deniedRow.Status != OutboxFailed || deniedRow.Attempt != 1 || deniedRow.Lease != nil {
		t.Fatalf("permission-denied row = %+v, %v", deniedRow, err)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND action='notice.deliver' AND result='failure' AND reason_code='permission_denied' AND target_id=$2::uuid`, f.tenantA, row3.ID); got != 1 {
		t.Fatalf("permission denial audit rows = %d, want 1", got)
	}
	if got := p.auditCount(t, `SELECT count(*) FROM collab.notice WHERE tenant_id=$1::uuid AND event_id=$2::uuid`, f.tenantA, ev3.EventID); got != 0 {
		t.Fatalf("permission-denied notice rows = %d, want 0", got)
	}
	f.now = f.now.Add(time.Hour)
	if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 0 {
		t.Fatalf("ProcessDue after permission failure = %d, %v; want 0 auto retry", processed, procErr)
	}
	// Manual retry is allowed but permission is still denied, so it fails again.
	if _, changed, err := svc.RetryOutbox(ctx, f.identity(f.adminA), f.tenantA, row3.ID, "manual retry"); err != nil || !changed {
		t.Fatalf("manual retry permission row = changed %v err %v", changed, err)
	}
	if processed, procErr := svc.ProcessDue(ctx, 10); procErr != nil || processed != 1 {
		t.Fatalf("ProcessDue manual permission retry = %d, %v", processed, procErr)
	}
	deniedRow, _, err = p.pgStore.GetOutbox(ctx, f.tenantA, row3.ID)
	if err != nil || deniedRow.Status != OutboxFailed {
		t.Fatalf("permission-denied row after manual retry = %+v, %v", deniedRow, err)
	}

	// Cross-tenant reads cannot observe any of the fixture's notices.
	if res, listErr := p.svc.List(ctx, collabv1.Identity{TenantID: f.tenantB, UserID: f.outsiderB, EffectiveUserID: f.outsiderB, ActorType: "user", Source: "jwt"}, collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: f.tenantB}, ListOptions{}, collabv1.Page{Limit: 50}, uuid.NewString()); listErr != nil || len(res.Items) != 0 {
		t.Fatalf("tenant B list = %+v, %v; want empty", res, listErr)
	}
}
