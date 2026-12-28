package trace

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

func pgTestDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run trace persistence integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing trace integration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

// ensurePGTestAuditSchema creates the upstream audit_event table in an empty
// isolated test database. When the database already carries the table (for
// example created by another package's test helper), the table is reused and
// the append-only trigger is ensured in place.
func ensurePGTestAuditSchema(t *testing.T, pool *pgxpool.Pool) func() {
	t.Helper()
	ctx := context.Background()
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('public.audit_event') IS NOT NULL`).Scan(&exists); err != nil {
		t.Fatalf("check audit_event table: %v", err)
	}
	triggerStmts := []string{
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
	if exists {
		for i, stmt := range triggerStmts {
			if _, err := pool.Exec(ctx, stmt); err != nil {
				t.Fatalf("ensure test audit_event trigger statement %d: %v", i, err)
			}
		}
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
	}
	stmts = append(stmts, triggerStmts...)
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

type pgTraceFixture struct {
	*traceFixture
	pool       *pgxpool.Pool
	events     *PGEventStore
	relations  *PGRelationStore
	auditQuery *PGAuditQuery
	auditSink  collabv1.AuditSink
}

func newPGTraceFixture(t *testing.T) *pgTraceFixture {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, pgTestDatabaseURL(t))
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
	t.Cleanup(ensurePGTestAuditSchema(t, pool))
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("apply collab migrations: %v", err)
	}

	f := newTraceFixture(t)
	pgEvents := NewPGEventStore(pool, pool)
	pgEvents.Now = func() time.Time { return f.now }
	pgRelations := NewPGRelationStore(pool)
	pgRelations.Now = func() time.Time { return f.now }
	pgAudit := NewPGAuditQuery(pool)
	sink := collabv1.NewDBAuditSink(pool)
	f.authorizer.Audit = sink
	svc := NewService(pgEvents, pgRelations, pgAudit, sink, f.authorizer)
	svc.Now = func() time.Time { return f.now }
	f.svc = svc

	return &pgTraceFixture{
		traceFixture: f,
		pool:         pool,
		events:       pgEvents,
		relations:    pgRelations,
		auditQuery:   pgAudit,
		auditSink:    sink,
	}
}

func pgEventIDs(events []EventEnvelope) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.EventID)
	}
	return out
}

func assertEventIDs(t *testing.T, label string, events []EventEnvelope, want ...string) {
	t.Helper()
	if len(events) != len(want) {
		t.Fatalf("%s: got %d events %v, want %d %v", label, len(events), pgEventIDs(events), len(want), want)
	}
	for i := range want {
		if events[i].EventID != want[i] {
			t.Errorf("%s: event[%d] = %s, want %s", label, i, events[i].EventID, want[i])
		}
	}
}

func TestPGEventStoreAppendCorrectionAndAppendOnly(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	e1ID := traceUUID(2101)
	in1 := EventInput{
		EventID:    e1ID,
		TenantID:   pg.tenantA,
		Scope:      pg.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   pg.reqA,
		Type:       "demand.requirement.updated",
		Actor:      UserActor(pg.memberA),
		OccurredAt: base.Add(time.Minute),
		TraceID:    traceUUID(2110),
		Refs:       map[string]any{"requirement_id": pg.reqA, "task_id": pg.taskA},
		Payload:    map[string]any{"version": 1},
	}
	e1, err := pg.events.Append(ctx, in1)
	if err != nil {
		t.Fatalf("Append(e1) error = %v", err)
	}
	if e1.EventID != e1ID || e1.Seq != 1 || e1.SchemaVersion != EventSchemaVersion ||
		e1.TraceID != traceUUID(2110) || e1.StreamID != "requirement:"+pg.reqA ||
		e1.Scope != pg.scopeProjectA() || e1.OccurredAt != formatTime(base.Add(time.Minute)) ||
		e1.Actor.Type != "user" || e1.Actor.ID == nil || *e1.Actor.ID != pg.memberA {
		t.Fatalf("stored event = %+v", e1)
	}
	if e1.Refs["requirement_id"] != pg.reqA || e1.Refs["task_id"] != pg.taskA ||
		e1.Refs[RefKeyEntityID] != pg.reqA || e1.Payload["version"] != float64(1) {
		t.Fatalf("stored refs/payload = %+v / %+v", e1.Refs, e1.Payload)
	}

	// Retrying the same event_id is idempotent and never mutates the stored row.
	retryInput := in1
	retryInput.Payload = map[string]any{"version": 2}
	retry, err := pg.events.Append(ctx, retryInput)
	if err != nil {
		t.Fatalf("Append(retry) error = %v", err)
	}
	if retry.EventID != e1.EventID || retry.Seq != e1.Seq || retry.OccurredAt != e1.OccurredAt ||
		retry.TraceID != e1.TraceID || retry.Payload["version"] != float64(1) {
		t.Fatalf("idempotent retry = %+v, want original %+v", retry, e1)
	}

	// The same event id cannot be reused by another tenant.
	cross := in1
	cross.TenantID = pg.tenantB
	cross.Scope = pg.scopeProjectB()
	cross.EntityType = "requirement"
	cross.EntityID = pg.reqB
	cross.StreamID = ""
	cross.Refs = map[string]any{"requirement_id": pg.reqB}
	if _, err := pg.events.Append(ctx, cross); err == nil {
		t.Error("cross-tenant reuse of an event id must fail")
	}

	// Corrections are appended events; the original row stays unchanged.
	corr, err := pg.svc.AppendCorrection(ctx, EventInput{
		TenantID:   pg.tenantA,
		Scope:      pg.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   pg.reqA,
		Actor:      UserActor(pg.memberA),
		OccurredAt: base.Add(2 * time.Minute),
		TraceID:    traceUUID(2111),
		Refs:       map[string]any{"requirement_id": pg.reqA},
		Payload:    map[string]any{"acceptance": "confirmed"},
	}, e1ID, "corrected acceptance")
	if err != nil {
		t.Fatalf("AppendCorrection() error = %v", err)
	}
	if corr.Type != EventTypeCorrection || corr.Seq != 2 || corr.EventID == e1ID ||
		corr.Refs[RefKeyCorrectsEventID] != e1ID || corr.Payload[RefKeyCorrectsEventID] != e1ID ||
		corr.Payload["reason"] != "corrected acceptance" {
		t.Fatalf("correction event = %+v", corr)
	}
	listed, more, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA, EntityType: "requirement", EntityID: pg.reqA}, "", "", 10)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	if more {
		t.Error("ListEvents() hasMore = true, want false")
	}
	assertEventIDs(t, "e1 + correction", listed, e1ID, corr.EventID)
	if listed[0].Payload["version"] != float64(1) || listed[0].Payload["acceptance"] != nil ||
		listed[0].TraceID != traceUUID(2110) || listed[1].TraceID != traceUUID(2111) {
		t.Errorf("listed events = %+v", listed)
	}

	// Database trigger rejects UPDATE and DELETE on collab.event.
	if _, err := pg.pool.Exec(ctx, `UPDATE collab.event SET payload = '{}'::jsonb WHERE id = $1::uuid`, e1ID); err == nil {
		t.Error("UPDATE collab.event succeeded; append-only trigger is missing")
	}
	if _, err := pg.pool.Exec(ctx, `DELETE FROM collab.event WHERE id = $1::uuid`, e1ID); err == nil {
		t.Error("DELETE collab.event succeeded; append-only trigger is missing")
	}
	var count int
	if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, pg.tenantA).Scan(&count); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if count != 2 {
		t.Fatalf("event count = %d, want 2 after rejected mutation", count)
	}

	// AppendTx rolls back with the caller transaction and commits atomically.
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	abortedID := traceUUID(2120)
	abortedInput := EventInput{
		EventID: abortedID, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.draft",
		Actor: SystemActor(), OccurredAt: base.Add(3 * time.Minute),
		Refs: map[string]any{}, Payload: map[string]any{},
	}
	if _, err := pg.events.AppendTx(ctx, tx, abortedInput); err != nil {
		t.Fatalf("AppendTx(rollback) error = %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	drafts, _, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA, Types: []string{"demand.requirement.draft"}}, "", "", 10)
	if err != nil {
		t.Fatalf("list rolled back drafts: %v", err)
	}
	if len(drafts) != 0 {
		t.Fatalf("rolled back event is visible: %+v", drafts)
	}

	tx2, err := pg.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin commit tx: %v", err)
	}
	committedInput := abortedInput
	committedInput.EventID = traceUUID(2121)
	committed, err := pg.events.AppendTx(ctx, tx2, committedInput)
	if err != nil {
		_ = tx2.Rollback(ctx)
		t.Fatalf("AppendTx(commit) error = %v", err)
	}
	if err := tx2.Commit(ctx); err != nil {
		t.Fatalf("commit tx: %v", err)
	}
	if committed.Seq != 3 {
		t.Errorf("seq after rollback = %d, want 3 (no gap from rolled-back allocation)", committed.Seq)
	}
	drafts, _, err = pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA, Types: []string{"demand.requirement.draft"}}, "", "", 10)
	if err != nil {
		t.Fatalf("list committed drafts: %v", err)
	}
	assertEventIDs(t, "committed draft", drafts, committed.EventID)

	// Invalid input is rejected before sequence allocation.
	if _, err := pg.events.Append(ctx, EventInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "",
		Actor: SystemActor(), OccurredAt: base.Add(4 * time.Minute),
		Refs: map[string]any{}, Payload: map[string]any{},
	}); err == nil {
		t.Error("event without type was accepted")
	}
	afterReject, err := pg.events.Append(ctx, EventInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.updated",
		Actor: SystemActor(), OccurredAt: base.Add(4 * time.Minute),
		Refs: map[string]any{}, Payload: map[string]any{},
	})
	if err != nil {
		t.Fatalf("Append(after reject) error = %v", err)
	}
	if afterReject.Seq != 4 {
		t.Errorf("seq after rejected append = %d, want 4", afterReject.Seq)
	}
}

func TestPGEventStoreConcurrentSequenceAllocation(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	const workers = 16
	var wg sync.WaitGroup
	seqs := make([]int64, workers)
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ev, err := pg.events.Append(ctx, EventInput{
				EventID:    traceUUID(2200 + i),
				TenantID:   pg.tenantA,
				Scope:      pg.scopeProjectA(),
				Source:     SourceExecution,
				EntityType: "story",
				EntityID:   pg.storyA,
				Type:       "execution.story.dispatched",
				Actor:      SystemActor(),
				OccurredAt: traceBaseTime,
				TraceID:    traceUUID(2300 + i),
				Refs:       map[string]any{},
				Payload:    map[string]any{"index": i},
			})
			if err != nil {
				errs <- err
				return
			}
			seqs[i] = ev.Seq
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Append() error = %v", err)
	}
	seen := map[int64]bool{}
	for _, seq := range seqs {
		if seq < 1 || seq > workers || seen[seq] {
			t.Fatalf("concurrent sequences = %v, want unique 1..%d", seqs, workers)
		}
		seen[seq] = true
	}
	listed, more, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA, EntityType: "story", EntityID: pg.storyA}, "", "", workers+1)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	if more || len(listed) != workers {
		t.Fatalf("listed %d more=%v, want %d", len(listed), more, workers)
	}
	listedSeqs := map[int64]bool{}
	for _, ev := range listed {
		if ev.Seq < 1 || ev.Seq > workers || listedSeqs[ev.Seq] {
			t.Fatalf("stored sequences contain duplicate/out-of-range value: %+v", listed)
		}
		if ev.StreamID != "story:"+pg.storyA {
			t.Errorf("stream = %q", ev.StreamID)
		}
		listedSeqs[ev.Seq] = true
	}
}

func TestPGEventStoreMixedSourceSequencesAreContiguous(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	appendEv := func(n int, source string, at time.Time) EventEnvelope {
		t.Helper()
		ev, err := pg.events.Append(ctx, EventInput{
			EventID:    traceUUID(2250 + n),
			TenantID:   pg.tenantA,
			Scope:      pg.scopeProjectA(),
			Source:     source,
			EntityType: "release",
			EntityID:   pg.releaseA,
			Type:       "planning.release.changed",
			Actor:      SystemActor(),
			OccurredAt: at,
			TraceID:    traceUUID(2350 + n),
			Refs:       map[string]any{},
			Payload:    map[string]any{"n": n},
		})
		if err != nil {
			t.Fatalf("Append(%s) error = %v", source, err)
		}
		return ev
	}

	d1 := appendEv(1, SourceDemand, base)
	x1 := appendEv(2, SourceExecution, base)
	d2 := appendEv(3, SourceDemand, base)
	x2 := appendEv(4, SourceExecution, base)
	if d1.Seq != 1 || x1.Seq != 1 || d2.Seq != 2 || x2.Seq != 2 {
		t.Fatalf("mixed-source seqs = demand %d,%d execution %d,%d; want demand 1,2 execution 1,2",
			d1.Seq, d2.Seq, x1.Seq, x2.Seq)
	}
	// Each source consumer sees a contiguous sequence with no cross-source gaps.
	for _, tc := range []struct {
		source string
		want   []string
	}{
		{SourceDemand, []string{d1.EventID, d2.EventID}},
		{SourceExecution, []string{x1.EventID, x2.EventID}},
	} {
		listed, more, err := pg.events.ListEvents(ctx, EventFilter{
			TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectA()), Source: tc.source,
		}, "", "", 10)
		if err != nil {
			t.Fatalf("ListEvents(%s) error = %v", tc.source, err)
		}
		if more {
			t.Errorf("ListEvents(%s) hasMore = true", tc.source)
		}
		assertEventIDs(t, tc.source, listed, tc.want...)
		for i, ev := range listed {
			if ev.Seq != int64(i+1) {
				t.Errorf("%s consumer seq[%d] = %d, want %d", tc.source, i, ev.Seq, i+1)
			}
		}
	}

	// Re-delivering the same event_id returns the stored sequence and does not
	// advance either source's sequence.
	retry, err := pg.events.Append(ctx, EventInput{
		EventID: d1.EventID, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "release", EntityID: pg.releaseA, Type: "planning.release.changed",
		Actor: SystemActor(), OccurredAt: base, Payload: map[string]any{"n": 99},
	})
	if err != nil {
		t.Fatalf("idempotent Append error = %v", err)
	}
	if retry.Seq != d1.Seq || retry.Payload["n"] != float64(1) {
		t.Fatalf("idempotent retry = %+v, want original seq %d payload", retry, d1.Seq)
	}

	// A rolled-back transaction on a source stream does not consume its seq.
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rollback tx: %v", err)
	}
	if _, err := pg.events.AppendTx(ctx, tx, EventInput{
		EventID: traceUUID(2260), TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "release", EntityID: pg.releaseA, Type: "planning.release.changed",
		Actor: SystemActor(), OccurredAt: base, Refs: map[string]any{}, Payload: map[string]any{},
	}); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("AppendTx(rollback) error = %v", err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatalf("rollback tx: %v", err)
	}
	d3 := appendEv(5, SourceDemand, base)
	if d3.Seq != 3 {
		t.Errorf("demand seq after rollback = %d, want 3 (no consumed gap)", d3.Seq)
	}

	// Concurrent mixed-source writers still allocate unique contiguous per-source
	// sequences on the same stream.
	const perSource = 8
	var wg sync.WaitGroup
	type result struct {
		source string
		seq    int64
	}
	results := make(chan result, perSource*2)
	errs := make(chan error, perSource*2)
	for i := 0; i < perSource*2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			source := SourceDemand
			if i%2 == 1 {
				source = SourceExecution
			}
			ev, err := pg.events.Append(ctx, EventInput{
				EventID: traceUUID(2270 + i), TenantID: pg.tenantA, Scope: pg.scopeProjectA(),
				Source: source, EntityType: "story", EntityID: pg.storyA,
				Type: "delivery.progress.changed", Actor: SystemActor(), OccurredAt: base,
				Refs: map[string]any{}, Payload: map[string]any{"i": i},
			})
			if err != nil {
				errs <- err
				return
			}
			results <- result{source: source, seq: ev.Seq}
		}(i)
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent mixed-source Append error = %v", err)
	}
	seen := map[string]map[int64]bool{SourceDemand: {}, SourceExecution: {}}
	for res := range results {
		if res.seq < 1 || res.seq > perSource || seen[res.source][res.seq] {
			t.Fatalf("concurrent %s seq = %d, want unique 1..%d", res.source, res.seq, perSource)
		}
		seen[res.source][res.seq] = true
	}
}

func TestPGEventStoreFiltersPaginationAndServicePrefilter(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	e1 := traceUUID(2301)
	e2 := traceUUID(2302)
	e3 := traceUUID(2303)
	e4 := traceUUID(2304)
	e5 := traceUUID(2305)
	pg.appendEvent(EventInput{
		EventID: e1, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.updated",
		Actor: UserActor(pg.memberA), OccurredAt: base.Add(1 * time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqA, "task_id": pg.taskA}, Payload: map[string]any{},
	})
	pg.appendEvent(EventInput{
		EventID: e2, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceExecution,
		EntityType: "solution", EntityID: pg.solutionA, Type: "execution.solution.activated",
		Actor: AgentActor(pg.agentA, pg.taskA), OccurredAt: base.Add(2 * time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqA, "story_id": pg.storyA}, Payload: map[string]any{},
	})
	pg.appendEvent(EventInput{
		EventID: e3, TenantID: pg.tenantA, Scope: pg.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqPriv, Type: "demand.requirement.transitioned",
		Actor: UserActor(pg.memberA), OccurredAt: base.Add(3 * time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqPriv}, Payload: map[string]any{},
	})
	pg.appendEvent(EventInput{
		EventID: e4, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: EventTypeSyncFailed,
		Actor: SystemActor(), OccurredAt: base.Add(4 * time.Minute),
		Refs:    map[string]any{"requirement_id": pg.reqA},
		Payload: map[string]any{"failure_kind": FailureSyncFailed, "task_id": pg.taskA},
	})
	pg.appendEvent(EventInput{
		EventID: e5, TenantID: pg.tenantB, Scope: pg.scopeProjectB(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqB, Type: "demand.requirement.created",
		Actor: UserActor(pg.outsiderB), OccurredAt: base.Add(5 * time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqB}, Payload: map[string]any{},
	})

	list := func(filter EventFilter) []EventEnvelope {
		t.Helper()
		got, _, err := pg.events.ListEvents(ctx, filter, "", "", 20)
		if err != nil {
			t.Fatalf("ListEvents(%+v) error = %v", filter, err)
		}
		return got
	}
	run := func(name string, filter EventFilter, want ...string) {
		t.Helper()
		assertEventIDs(t, name, list(filter), want...)
	}
	run("tenant", EventFilter{TenantID: pg.tenantA}, e1, e2, e3, e4)
	run("project scope", EventFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectA())}, e1, e2, e4)
	run("workspace scope", EventFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeWorkspaceA())}, e1, e2, e3, e4)
	run("private project scope", EventFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectPriv())}, e3)
	run("tenant B", EventFilter{TenantID: pg.tenantB}, e5)
	run("entity stream", EventFilter{TenantID: pg.tenantA, EntityType: "requirement", EntityID: pg.reqA}, e1, e2, e4)
	run("entity via refs", EventFilter{TenantID: pg.tenantA, EntityType: "story", EntityID: pg.storyA}, e2)
	run("entity id ref only", EventFilter{TenantID: pg.tenantA, EntityID: pg.reqA}, e1, e2, e4)
	run("types", EventFilter{TenantID: pg.tenantA, Types: []string{"demand.requirement.updated", EventTypeSyncFailed}}, e1, e4)
	run("source", EventFilter{TenantID: pg.tenantA, Source: SourceExecution}, e2)
	run("actor type", EventFilter{TenantID: pg.tenantA, ActorType: "agent"}, e2)
	run("actor id", EventFilter{TenantID: pg.tenantA, ActorID: pg.memberA}, e1, e3)
	run("actor system", EventFilter{TenantID: pg.tenantA, ActorType: "system"}, e4)
	run("task actor and refs", EventFilter{TenantID: pg.tenantA, TaskID: pg.taskA}, e1, e2, e4)
	run("failure kind", EventFilter{TenantID: pg.tenantA, FailureKind: FailureSyncFailed}, e4)
	run("since inclusive", EventFilter{TenantID: pg.tenantA, Since: base.Add(2 * time.Minute)}, e2, e3, e4)
	run("until inclusive", EventFilter{TenantID: pg.tenantA, Until: base.Add(2 * time.Minute)}, e1, e2)
	run("window", EventFilter{TenantID: pg.tenantA, Since: base.Add(2 * time.Minute), Until: base.Add(3 * time.Minute)}, e2, e3)

	// Cursor pagination over the database ordering.
	page1, more, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA}, "", "", 2)
	if err != nil {
		t.Fatalf("page1 error = %v", err)
	}
	if !more {
		t.Fatal("page1 hasMore = false, want true")
	}
	assertEventIDs(t, "page1", page1, e1, e2)
	page2, more, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA}, page1[1].OccurredAt, page1[1].EventID, 2)
	if err != nil {
		t.Fatalf("page2 error = %v", err)
	}
	if more {
		t.Fatal("page2 hasMore = true, want false")
	}
	assertEventIDs(t, "page2", page2, e3, e4)
	page3, more, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA}, page2[1].OccurredAt, page2[1].EventID, 2)
	if err != nil {
		t.Fatalf("page3 error = %v", err)
	}
	if more || len(page3) != 0 {
		t.Fatalf("page3 len=%d more=%v, want empty/false", len(page3), more)
	}
	if _, _, err := pg.events.ListEvents(ctx, EventFilter{}, "", "", 10); err == nil {
		t.Error("ListEvents without tenant accepted")
	}
	if _, _, err := pg.events.ListEvents(ctx, EventFilter{TenantID: pg.tenantA}, "not-a-time", e1, 10); err == nil {
		t.Error("ListEvents with invalid cursor time accepted")
	}

	// Service prefilter runs before pagination and never widens visibility.
	memberPage1, more, err := pg.svc.ListAuthorizedEvents(ctx, pg.idMemberA, pg.scopeTenantA(), EventFilter{}, "", "", 2)
	if err != nil {
		t.Fatalf("member ListAuthorizedEvents page1 error = %v", err)
	}
	if !more {
		t.Fatal("member page1 hasMore = false, want true (e4 remains)")
	}
	assertEventIDs(t, "member page1", memberPage1, e1, e2)
	memberPage2, more, err := pg.svc.ListAuthorizedEvents(ctx, pg.idMemberA, pg.scopeTenantA(), EventFilter{}, memberPage1[1].OccurredAt, memberPage1[1].EventID, 2)
	if err != nil {
		t.Fatalf("member ListAuthorizedEvents page2 error = %v", err)
	}
	if more {
		t.Fatal("member page2 hasMore = true, want false")
	}
	assertEventIDs(t, "member page2", memberPage2, e4)

	memberAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idMemberA, pg.scopeTenantA(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("member ListAuthorizedEvents error = %v", err)
	}
	assertEventIDs(t, "member tenant", memberAll, e1, e2, e4)
	adminAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idAdminA, pg.scopeTenantA(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("admin ListAuthorizedEvents error = %v", err)
	}
	assertEventIDs(t, "admin tenant", adminAll, e1, e2, e3, e4)
	guestAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idGuestA, pg.scopeTenantA(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("guest ListAuthorizedEvents error = %v", err)
	}
	assertEventIDs(t, "guest tenant", guestAll, e1, e2, e4)
	restrictedAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idRestricted, pg.scopeTenantA(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("restricted ListAuthorizedEvents error = %v", err)
	}
	if len(restrictedAll) != 0 {
		t.Errorf("restricted events = %v, want empty", pgEventIDs(restrictedAll))
	}
	platformAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idPlatform, pg.scopeTenantA(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("platform ListAuthorizedEvents error = %v", err)
	}
	if len(platformAll) != 0 {
		t.Errorf("platform events = %v, want empty", pgEventIDs(platformAll))
	}
	privAll, _, err := pg.svc.ListAuthorizedEvents(ctx, pg.idMemberA, pg.scopeProjectPriv(), EventFilter{}, "", "", 20)
	if err != nil {
		t.Fatalf("private scope ListAuthorizedEvents error = %v", err)
	}
	if len(privAll) != 0 {
		t.Errorf("member private scope events = %v, want empty", pgEventIDs(privAll))
	}

	// FDM read sample: demand + execution under the same tenant and permissions.
	fdm, apiErr := pg.svc.ReadFDM(ctx, pg.idMemberA, pg.scopeProjectA(), EventFilter{}, 50)
	if apiErr != nil {
		t.Fatalf("ReadFDM(project A) error = %v", apiErr)
	}
	assertEventIDs(t, "fdm project demand", fdm.Demand, e1, e4)
	assertEventIDs(t, "fdm project execution", fdm.Execution, e2)
	if fdm.TenantID != pg.tenantA || fdm.Scope != pg.scopeProjectA() ||
		fdm.Counts[SourceDemand] != 2 || fdm.Counts[SourceExecution] != 1 {
		t.Errorf("fdm project = %+v", fdm)
	}
	fdmTenant, apiErr := pg.svc.ReadFDM(ctx, pg.idMemberA, pg.scopeTenantA(), EventFilter{}, 50)
	if apiErr != nil {
		t.Fatalf("ReadFDM(tenant) error = %v", apiErr)
	}
	assertEventIDs(t, "fdm tenant demand", fdmTenant.Demand, e1, e4)
	assertEventIDs(t, "fdm tenant execution", fdmTenant.Execution, e2)
	if fdmTenant.Counts[SourceDemand] != 2 || fdmTenant.Counts[SourceExecution] != 1 {
		t.Errorf("fdm tenant counts = %+v", fdmTenant.Counts)
	}
	if _, apiErr := pg.svc.ReadFDM(ctx, pg.idMemberA, pg.scopeProjectPriv(), EventFilter{}, 50); apiErr == nil {
		t.Error("ReadFDM on unauthorized private scope must fail")
	}
	if _, apiErr := pg.svc.ReadFDM(ctx, pg.idPlatform, pg.scopeTenantA(), EventFilter{}, 50); apiErr == nil {
		t.Error("ReadFDM request did not permit platform administrator event read")
	}

	// Failure observability persists, queries, and notifies.
	notifier := &recordingNotifier{}
	pg.svc.Notifier = notifier
	failureEv, err := pg.svc.ReportFailure(ctx, FailureReport{
		Kind:       FailureRoleUnmapped,
		Source:     SourceExecution,
		Scope:      pg.scopeProjectA(),
		Actor:      UserActor(pg.memberA),
		TaskID:     pg.taskA,
		Reason:     "no mapped role",
		ErrorCode:  "ROLE_UNMAPPED",
		Retryable:  true,
		TraceID:    traceUUID(2398),
		OccurredAt: base.Add(6 * time.Minute),
		Refs:       map[string]any{"requirement_id": pg.reqA},
		Payload:    map[string]any{"role": "reviewer"},
	})
	if err != nil {
		t.Fatalf("ReportFailure() error = %v", err)
	}
	if failureEv.Type != "blocking.role_unmapped" || failureEv.Payload["failure_kind"] != FailureRoleUnmapped ||
		failureEv.Payload["reason"] != "no mapped role" || failureEv.Payload["error_code"] != "ROLE_UNMAPPED" ||
		failureEv.Payload["retryable"] != true || failureEv.Payload["task_id"] != pg.taskA ||
		failureEv.Payload["role"] != "reviewer" || failureEv.Refs["task_id"] != pg.taskA ||
		failureEv.TraceID != traceUUID(2398) {
		t.Errorf("failure event = %+v", failureEv)
	}
	failures, more, err := pg.svc.QueryFailures(ctx, pg.idMemberA, pg.scopeProjectA(), FailureRoleUnmapped, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(member) error = %v", err)
	}
	if more {
		t.Error("QueryFailures(member) hasMore = true")
	}
	assertEventIDs(t, "failures member", failures, failureEv.EventID)
	adminFailures, _, err := pg.svc.QueryFailures(ctx, pg.idAdminA, pg.scopeTenantA(), FailureRoleUnmapped, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(admin) error = %v", err)
	}
	assertEventIDs(t, "failures admin", adminFailures, failureEv.EventID)
	otherFailures, _, err := pg.svc.QueryFailures(ctx, pg.idAdminA, pg.scopeTenantA(), FailureAgentFailed, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(other kind) error = %v", err)
	}
	if len(otherFailures) != 0 {
		t.Errorf("unrelated failure kind returned %v", pgEventIDs(otherFailures))
	}
	if _, _, err := pg.svc.QueryFailures(ctx, pg.idAdminA, pg.scopeTenantA(), "unknown", "", "", 10); err == nil {
		t.Error("QueryFailures(unknown kind) accepted")
	}
	notes := notifier.snapshot()
	if len(notes) != 1 || notes[0].EventID != failureEv.EventID || notes[0].Kind != FailureRoleUnmapped ||
		notes[0].Type != "blocking.role_unmapped" || notes[0].TaskID != pg.taskA ||
		notes[0].Reason != "no mapped role" || notes[0].Scope != pg.scopeProjectA() ||
		notes[0].OccurredAt != failureEv.OccurredAt {
		t.Errorf("failure notifications = %+v", notes)
	}
}

func TestPGEventStoreContextPackWithExplicitRelations(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	visibleActor := UserActor(pg.memberA)
	visibleActor.TaskID = pg.taskA
	e1 := traceUUID(2401)
	pg.appendEvent(EventInput{
		EventID: e1, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.updated",
		Actor: visibleActor, OccurredAt: base,
		Refs: map[string]any{"task_id": pg.taskA, "requirement_id": pg.reqA}, Payload: map[string]any{},
	})
	e2 := traceUUID(2402)
	pg.appendEvent(EventInput{
		EventID: e2, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceExecution,
		EntityType: "solution", EntityID: pg.solutionA, Type: "execution.solution.activated",
		Actor: AgentActor(pg.agentA, pg.taskA), OccurredAt: base.Add(time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqA, "solution_id": pg.solutionA}, Payload: map[string]any{},
	})
	// Same task id in a hidden private project must not leak into the pack.
	hiddenActor := UserActor(pg.memberA)
	hiddenActor.TaskID = pg.taskA
	pg.appendEvent(EventInput{
		EventID: traceUUID(2403), TenantID: pg.tenantA, Scope: pg.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqPriv, Type: "demand.requirement.updated",
		Actor: hiddenActor, OccurredAt: base.Add(2 * time.Minute),
		Refs: map[string]any{"task_id": pg.taskA, "requirement_id": pg.reqPriv}, Payload: map[string]any{},
	})
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "solution", DstID: pg.solutionA,
		Kind: "implemented_by", ValidFrom: base.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("add visible relation: %v", err)
	}
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "requirement", DstID: pg.reqPriv,
		Kind: "depends_on", ValidFrom: base.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("add hidden endpoint relation: %v", err)
	}
	expiredTo := base.Add(-30 * time.Minute)
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA,
		Kind: "expired", ValidFrom: base.Add(-time.Hour), ValidTo: &expiredTo,
	}); err != nil {
		t.Fatalf("add expired relation: %v", err)
	}

	asOf := base.Add(5 * time.Minute)
	pack, apiErr := pg.svc.ContextPack(ctx, pg.idMemberA, pg.scopeProjectA(), pg.taskA, asOf)
	if apiErr != nil {
		t.Fatalf("ContextPack() error = %v", apiErr)
	}
	if pack.ValidAt != formatTime(asOf) || pack.Principal.UserID != pg.memberA ||
		pack.Principal.TenantID != pg.tenantA || pack.Principal.ActorType != "user" {
		t.Errorf("pack principal/valid_at = %+v / %q", pack.Principal, pack.ValidAt)
	}
	if len(pack.Refs) != 2 {
		t.Fatalf("pack refs = %+v, want requirement and solution refs", pack.Refs)
	}
	refIDs := map[string]string{}
	for _, ref := range pack.Refs {
		refIDs[ref.ID] = ref.Kind
		if ref.ID == pg.reqPriv || ref.Scope == pg.scopeProjectPriv() {
			t.Errorf("pack leaked private ref: %+v", ref)
		}
	}
	if refIDs[pg.reqA] != ContextKindRequirementBackground || refIDs[pg.solutionA] != ContextKindSolutionVersion {
		t.Errorf("pack ref kinds = %+v", refIDs)
	}
	if len(pack.Relations) != 1 || pack.Relations[0].SrcID != pg.reqA ||
		pack.Relations[0].DstID != pg.solutionA || pack.Relations[0].Kind != "implemented_by" {
		t.Errorf("pack relations = %+v", pack.Relations)
	}
}

func TestPGHTTPContextPackAsOfExcludesFutureRefsAndRelations(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime
	t1 := base.Add(5 * time.Minute)
	t2 := base.Add(15 * time.Minute)
	ev1Ref := traceUUID(2905)
	ev2Ref := traceUUID(2906)

	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory: pg.dir,
		Policies:  pg.policies,
		Audit:     pg.auditSink,
		Now:       func() time.Time { return pg.now },
	})
	pg.svc.Authorizer = rt.Authorizer()
	RegisterHandlers(rt, pg.svc)
	h := &httpHarness{traceFixture: pg.traceFixture, router: router, rt: rt}

	taskActor := UserActor(pg.memberA)
	taskActor.TaskID = pg.taskA
	e1 := traceUUID(2901)
	pg.appendEvent(EventInput{
		EventID: e1, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.updated",
		Actor: taskActor, OccurredAt: base.Add(time.Minute),
		Refs: map[string]any{
			"task_id": pg.taskA, "requirement_id": pg.reqA, "evidence": []any{ev1Ref},
		},
		Payload: map[string]any{},
	})
	e2 := traceUUID(2902)
	pg.appendEvent(EventInput{
		EventID: e2, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceExecution,
		EntityType: "solution", EntityID: pg.solutionA, Type: "execution.solution.activated",
		Actor: AgentActor(pg.agentA, pg.taskA), OccurredAt: base.Add(10 * time.Minute),
		Refs: map[string]any{
			"task_id": pg.taskA, "solution_id": pg.solutionA, "evidence": []any{ev2Ref},
		},
		Payload: map[string]any{},
	})
	hiddenActor := UserActor(pg.memberA)
	hiddenActor.TaskID = pg.taskA
	pg.appendEvent(EventInput{
		EventID: traceUUID(2903), TenantID: pg.tenantA, Scope: pg.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqPriv, Type: "demand.requirement.updated",
		Actor: hiddenActor, OccurredAt: base.Add(2 * time.Minute),
		Refs: map[string]any{"task_id": pg.taskA, "requirement_id": pg.reqPriv}, Payload: map[string]any{},
	})

	// Relation valid only from base+8m: hidden at t1, visible at t2.
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "solution", DstID: pg.solutionA,
		Kind: "implemented_by", ValidFrom: base.Add(8 * time.Minute),
	}); err != nil {
		t.Fatalf("add future-valid relation: %v", err)
	}
	// Expired relation: never visible at t1 or t2 even once both endpoints exist.
	expiredTo := base.Add(2 * time.Minute)
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "solution", DstID: pg.solutionA,
		Kind: "expired_edge", ValidFrom: base.Add(-time.Hour), ValidTo: &expiredTo,
	}); err != nil {
		t.Fatalf("add expired relation: %v", err)
	}
	// Unauthorized relation scope: endpoints are visible at t2 but the relation
	// scope is the private project the caller cannot read.
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectPriv(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "solution", DstID: pg.solutionA,
		Kind: "hidden_scope_edge", ValidFrom: base.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("add hidden-scope relation: %v", err)
	}

	fetch := func(asOf time.Time) ContextPack {
		t.Helper()
		path := "/api/collab/v1/context?task_id=" + pg.taskA + "&as_of=" + url.QueryEscape(formatTime(asOf))
		rec := h.do(http.MethodGet, path, httpHuman(pg.memberA), nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("context status = %d body=%s", rec.Code, rec.Body.String())
		}
		var env dataEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode context envelope: %v body=%s", err, rec.Body.String())
		}
		var pack ContextPack
		if err := json.Unmarshal(env.Data, &pack); err != nil {
			t.Fatalf("decode context pack: %v body=%s", err, string(env.Data))
		}
		return pack
	}
	refKinds := func(pack ContextPack) map[string]bool {
		out := map[string]bool{}
		for _, ref := range pack.Refs {
			out[ref.ID+"|"+ref.Kind] = true
		}
		return out
	}

	early := fetch(t1)
	if early.ValidAt != formatTime(t1) {
		t.Errorf("t1 valid_at = %q, want %q", early.ValidAt, formatTime(t1))
	}
	earlyRefs := refKinds(early)
	if !earlyRefs[pg.reqA+"|"+ContextKindRequirementBackground] || !earlyRefs[ev1Ref+"|"+ContextKindEvidence] {
		t.Errorf("t1 missing first evidence refs: %+v", early.Refs)
	}
	for id := range map[string]bool{pg.solutionA: true, ev2Ref: true, pg.reqPriv: true} {
		for key := range earlyRefs {
			if strings.HasPrefix(key, id+"|") {
				t.Errorf("t1 leaked future or hidden ref %s: %+v", key, early.Refs)
			}
		}
	}
	if len(early.Relations) != 0 {
		t.Errorf("t1 relations = %+v, want none (future/expired/unauthorized)", early.Relations)
	}

	late := fetch(t2)
	if late.ValidAt != formatTime(t2) {
		t.Errorf("t2 valid_at = %q, want %q", late.ValidAt, formatTime(t2))
	}
	lateRefs := refKinds(late)
	for _, key := range []string{
		pg.reqA + "|" + ContextKindRequirementBackground,
		pg.solutionA + "|" + ContextKindSolutionVersion,
		ev1Ref + "|" + ContextKindEvidence,
		ev2Ref + "|" + ContextKindEvidence,
	} {
		if !lateRefs[key] {
			t.Errorf("t2 missing ref %s: %+v", key, late.Refs)
		}
	}
	for key := range lateRefs {
		if strings.HasPrefix(key, pg.reqPriv+"|") || strings.HasPrefix(key, ev2Ref+"|"+ContextKindRequirementBackground) {
			t.Errorf("t2 leaked hidden ref %s: %+v", key, late.Refs)
		}
	}
	if len(late.Relations) != 1 || late.Relations[0].Kind != "implemented_by" ||
		late.Relations[0].SrcID != pg.reqA || late.Relations[0].DstID != pg.solutionA {
		t.Errorf("t2 relations = %+v, want only implemented_by", late.Relations)
	}
}

func TestPGRelationStoreExplicitWritesValidityAndConstraints(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime
	from := base.Add(-time.Hour)
	to := base.Add(time.Hour)

	rel, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA,
		Kind: "implemented_by", ValidFrom: from, ValidTo: &to,
	})
	if err != nil {
		t.Fatalf("Add(closed) error = %v", err)
	}
	if rel.Rev != 1 || rel.CreatedBy != pg.adminA || rel.Scope != pg.scopeProjectA() ||
		rel.ValidFrom != formatTime(from) || rel.ValidTo == nil || *rel.ValidTo != formatTime(to) {
		t.Fatalf("closed relation = %+v", rel)
	}
	open, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA,
		Kind: "implemented_by", ValidFrom: from,
	})
	if err != nil {
		t.Fatalf("Add(open) error = %v", err)
	}
	if open.ValidTo != nil || open.Rev != 1 {
		t.Fatalf("open relation = %+v", open)
	}
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA,
		Kind: "implemented_by", ValidFrom: from,
	}); !errors.Is(err, ErrRelationConflict) {
		t.Errorf("duplicate open edge error = %v, want ErrRelationConflict", err)
	}

	closed, err := pg.relations.Close(ctx, pg.tenantA, open.ID, pg.adminA, base)
	if err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if closed.Rev != 2 || closed.ValidTo == nil || *closed.ValidTo != formatTime(base) || closed.CreatedBy != pg.adminA {
		t.Errorf("closed relation = %+v", closed)
	}
	if _, err := pg.relations.Close(ctx, pg.tenantA, open.ID, pg.adminA, base.Add(time.Minute)); !errors.Is(err, ErrRelationNotFound) {
		t.Errorf("close closed relation error = %v, want ErrRelationNotFound", err)
	}
	reopened, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA,
		Kind: "implemented_by", ValidFrom: base,
	})
	if err != nil {
		t.Fatalf("Add(reopened) error = %v", err)
	}

	listAt := func(at time.Time) []Relation {
		t.Helper()
		out, err := pg.relations.List(ctx, RelationFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectA()), At: at})
		if err != nil {
			t.Fatalf("List(at=%s) error = %v", formatTime(at), err)
		}
		return out
	}
	if got := listAt(from); len(got) != 2 {
		t.Fatalf("relations at valid_from = %d, want 2: %+v", len(got), got)
	}
	atBase := listAt(base)
	if len(atBase) != 2 {
		t.Fatalf("relations at base = %d, want 2: %+v", len(atBase), atBase)
	}
	for _, r := range atBase {
		if r.ID == open.ID {
			t.Errorf("relation with valid_to == at must be excluded: %+v", r)
		}
	}
	if got := listAt(to); len(got) != 1 || got[0].ID != reopened.ID {
		t.Errorf("relations at valid_to = %+v, want reopened relation only", got)
	}
	validOnly, err := pg.relations.List(ctx, RelationFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectA()), ValidOnly: true})
	if err != nil {
		t.Fatalf("List(validOnly) error = %v", err)
	}
	if len(validOnly) != 1 || validOnly[0].ID != reopened.ID {
		t.Errorf("validOnly relations = %+v", validOnly)
	}
	filtered, err := pg.relations.List(ctx, RelationFilter{
		TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectA()),
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA, Kind: "implemented_by",
	})
	if err != nil {
		t.Fatalf("List(filtered) error = %v", err)
	}
	if len(filtered) != 3 {
		t.Errorf("filtered relations = %d, want 3 edge versions", len(filtered))
	}
	if got, _ := pg.relations.List(ctx, RelationFilter{TenantID: pg.tenantA, Scope: ptrScope(pg.scopeProjectPriv())}); len(got) != 0 {
		t.Errorf("private project leaked relations: %+v", got)
	}
	if got, _ := pg.relations.List(ctx, RelationFilter{TenantID: pg.tenantB}); len(got) != 0 {
		t.Errorf("tenant B leaked relations: %+v", got)
	}
	if _, err := pg.relations.List(ctx, RelationFilter{}); err == nil {
		t.Error("List without tenant accepted")
	}

	invalid := []RelationInput{
		{TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA, SrcKind: "requirement", SrcID: pg.reqA, DstKind: "requirement", DstID: pg.reqA, Kind: "self"},
		{TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA, SrcKind: "requirement", SrcID: "bad", DstKind: "story", DstID: pg.storyA, Kind: "k"},
		{TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: "", SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA, Kind: "k"},
		{TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA, SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA, Kind: "k", ValidFrom: base, ValidTo: &base},
		{TenantID: pg.tenantA, Scope: pg.scopeProjectB(), ActorID: pg.adminA, SrcKind: "requirement", SrcID: pg.reqA, DstKind: "story", DstID: pg.storyA, Kind: "k"},
	}
	for i, in := range invalid {
		if _, err := pg.relations.Add(ctx, in); !errors.Is(err, ErrInvalidRelation) {
			t.Errorf("invalid relation case %d error = %v, want ErrInvalidRelation", i, err)
		}
	}
	if _, err := pg.relations.Close(ctx, pg.tenantA, "bad", pg.adminA, base); !errors.Is(err, ErrInvalidRelation) {
		t.Errorf("invalid close id error = %v, want ErrInvalidRelation", err)
	}
	if _, err := pg.relations.Close(ctx, pg.tenantA, traceUUID(2499), pg.adminA, base); !errors.Is(err, ErrRelationNotFound) {
		t.Errorf("missing close error = %v, want ErrRelationNotFound", err)
	}
}

func TestPGAuditQueryExportAndAppendOnly(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	record := func(at time.Time, rec collabv1.AuditRecord) {
		t.Helper()
		rec.OccurredAt = at
		if rec.TenantID == "" {
			rec.TenantID = pg.tenantA
		}
		if rec.Category == "" {
			rec.Category = collabv1.AuditCategoryCollab
		}
		if rec.ActorType == "" {
			rec.ActorType = "user"
		}
		if rec.Result == "" {
			rec.Result = "success"
		}
		if rec.Metadata == nil {
			rec.Metadata = map[string]any{}
		}
		pg.auditSink.Record(ctx, rec)
	}
	record(base.Add(1*time.Minute), collabv1.AuditRecord{
		WorkspaceID: pg.wsA1, ProjectID: pg.projA, Action: "requirement.transition", ActorID: pg.memberA,
		TargetType: "requirement", TargetID: pg.reqA, RequestID: traceUUID(3701),
		Metadata: map[string]any{"from": "draft", "to": "review"},
	})
	record(base.Add(2*time.Minute), collabv1.AuditRecord{
		WorkspaceID: pg.wsA1, ProjectID: pg.projA, Action: "template.update", ActorID: pg.adminA,
		TargetType: "template", TargetID: pg.gateA,
	})
	record(base.Add(3*time.Minute), collabv1.AuditRecord{
		WorkspaceID: pg.wsA1, ProjectID: pg.projPriv, Action: "policy.manage", ActorID: pg.adminA,
		TargetType: "policy", TargetID: traceUUID(3702),
	})
	record(base.Add(4*time.Minute), collabv1.AuditRecord{
		WorkspaceID: pg.wsA1, ProjectID: pg.projA, Action: "sync.failed", ActorType: "system",
		TargetType: "sync_event", TargetID: pg.reqA, Result: "failure", ReasonCode: "SYNC_UNAVAILABLE",
	})
	record(base.Add(5*time.Minute), collabv1.AuditRecord{
		WorkspaceID: pg.wsA1, ProjectID: pg.projA, Action: "requirement.read", ActorID: pg.memberA,
		TargetType: "requirement", TargetID: pg.reqA, Result: "denied", ReasonCode: collabv1.CodeDenied,
		Metadata: map[string]any{"method": "GET"},
	})
	record(base.Add(6*time.Minute), collabv1.AuditRecord{
		TenantID: pg.tenantB, WorkspaceID: pg.wsB1, ProjectID: pg.projB, Action: "requirement.transition",
		ActorID: pg.outsiderB, TargetType: "requirement", TargetID: pg.reqB,
	})
	// Platform security rows without trusted tenant must not appear in tenant queries.
	pg.auditSink.Record(ctx, collabv1.AuditRecord{
		OccurredAt: base.Add(7 * time.Minute), Category: collabv1.AuditCategoryCollabSecurity,
		Action: "collab.identity.resolve", ActorType: "system", TargetType: "tenant_context",
		Result: "denied", ReasonCode: "tenant_unresolved",
	})

	actions := func(entries []AuditEntry) []string {
		out := make([]string, 0, len(entries))
		for _, e := range entries {
			out = append(out, e.Action)
		}
		return out
	}
	list := func(scope collabv1.Scope, filter AuditFilter, afterKey, afterID string, limit int) ([]AuditEntry, bool) {
		t.Helper()
		got, more, err := pg.svc.ListAudit(ctx, scope, filter, afterKey, afterID, limit)
		if err != nil {
			t.Fatalf("ListAudit(%+v) error = %v", filter, err)
		}
		return got, more
	}

	page1, more := list(pg.scopeTenantA(), AuditFilter{}, "", "", 2)
	if !more || len(page1) != 2 || page1[0].Action != "requirement.read" || page1[1].Action != "sync.failed" {
		t.Fatalf("page1 = %v more=%v", actions(page1), more)
	}
	page2, more := list(pg.scopeTenantA(), AuditFilter{}, page1[1].OccurredAt, page1[1].ID, 2)
	if !more || len(page2) != 2 || page2[0].Action != "policy.manage" || page2[1].Action != "template.update" {
		t.Fatalf("page2 = %v more=%v", actions(page2), more)
	}
	page3, more := list(pg.scopeTenantA(), AuditFilter{}, page2[1].OccurredAt, page2[1].ID, 2)
	if more || len(page3) != 1 || page3[0].Action != "requirement.transition" {
		t.Fatalf("page3 = %v more=%v", actions(page3), more)
	}
	for _, e := range append(append(page1, page2...), page3...) {
		if e.TenantID != pg.tenantA {
			t.Errorf("tenant A query leaked tenant %q", e.TenantID)
		}
	}
	if page3[0].Metadata["from"] != "draft" || page3[0].Metadata["to"] != "review" || page3[0].RequestID != traceUUID(3701) {
		t.Errorf("requirement.transition audit metadata = %+v request_id=%q", page3[0].Metadata, page3[0].RequestID)
	}

	projectEntries, _ := list(pg.scopeProjectA(), AuditFilter{}, "", "", 20)
	if got := actions(projectEntries); len(got) != 4 ||
		got[0] != "requirement.read" || got[1] != "sync.failed" || got[2] != "template.update" || got[3] != "requirement.transition" {
		t.Fatalf("project A audit = %v, want 4 entries", got)
	}
	for _, e := range projectEntries {
		if e.ProjectID != pg.projA || e.WorkspaceID != pg.wsA1 {
			t.Errorf("project scope leaked entry %+v", e)
		}
	}
	workspaceEntries, _ := list(pg.scopeWorkspaceA(), AuditFilter{}, "", "", 20)
	if len(workspaceEntries) != 5 {
		t.Fatalf("workspace A audit len=%d, want 5", len(workspaceEntries))
	}
	tenantBEntries, _ := list(pg.scopeTenantB(), AuditFilter{}, "", "", 20)
	if got := actions(tenantBEntries); len(got) != 1 || got[0] != "requirement.transition" {
		t.Fatalf("tenant B audit = %v", got)
	}

	filterCases := []struct {
		name   string
		filter AuditFilter
		want   []string
	}{
		{"action", AuditFilter{Action: "requirement.transition"}, []string{"requirement.transition"}},
		{"action prefix", AuditFilter{ActionPrefix: "requirement."}, []string{"requirement.read", "requirement.transition"}},
		{"actor type", AuditFilter{ActorType: "system"}, []string{"sync.failed"}},
		{"actor id", AuditFilter{ActorID: pg.memberA}, []string{"requirement.read", "requirement.transition"}},
		{"target type", AuditFilter{TargetType: "policy"}, []string{"policy.manage"}},
		{"target id", AuditFilter{TargetID: pg.reqA}, []string{"requirement.read", "sync.failed", "requirement.transition"}},
		{"result", AuditFilter{Result: "denied"}, []string{"requirement.read"}},
		{"reason", AuditFilter{ReasonCode: collabv1.CodeDenied}, []string{"requirement.read"}},
		{"from", AuditFilter{From: base.Add(3 * time.Minute)}, []string{"requirement.read", "sync.failed", "policy.manage"}},
		{"to", AuditFilter{To: base.Add(3 * time.Minute)}, []string{"policy.manage", "template.update", "requirement.transition"}},
		{"category security in tenant", AuditFilter{Category: collabv1.AuditCategoryCollabSecurity}, nil},
	}
	for _, tc := range filterCases {
		got, _ := list(pg.scopeTenantA(), tc.filter, "", "", 20)
		if len(got) != len(tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, actions(got), tc.want)
			continue
		}
		for i := range tc.want {
			if got[i].Action != tc.want[i] {
				t.Errorf("%s: got %v, want %v", tc.name, actions(got), tc.want)
				break
			}
		}
	}

	exported, truncated, err := pg.svc.ExportAudit(ctx, pg.scopeTenantA(), AuditFilter{}, 2)
	if err != nil {
		t.Fatalf("ExportAudit(max=2) error = %v", err)
	}
	if !truncated || len(exported) != 2 || exported[0].Action != "requirement.read" || exported[1].Action != "sync.failed" {
		t.Fatalf("exported(max=2) = %v truncated=%v", actions(exported), truncated)
	}
	exportedAll, truncated, err := pg.svc.ExportAudit(ctx, pg.scopeTenantA(), AuditFilter{}, 20)
	if err != nil {
		t.Fatalf("ExportAudit(max=20) error = %v", err)
	}
	if truncated || len(exportedAll) != 5 {
		t.Fatalf("exported(max=20) len=%d truncated=%v, want 5/false", len(exportedAll), truncated)
	}
	exportedFiltered, truncated, err := pg.svc.ExportAudit(ctx, pg.scopeProjectA(), AuditFilter{Action: "requirement.transition"}, 20)
	if err != nil {
		t.Fatalf("ExportAudit(filtered) error = %v", err)
	}
	if truncated || len(exportedFiltered) != 1 || exportedFiltered[0].ActorID != pg.memberA {
		t.Fatalf("exported(filtered) = %+v truncated=%v", exportedFiltered, truncated)
	}
	if _, _, err := pg.svc.ListAudit(ctx, pg.scopeTenantA(), AuditFilter{}, "not-a-time", page1[0].ID, 10); err == nil {
		t.Error("ListAudit with invalid cursor time accepted")
	}

	exportTrace := traceUUID(3750)
	pg.svc.RecordAuditExport(ctx, pg.idAdminA, pg.scopeProjectA(), exportTrace)
	exportRecords, _ := list(pg.scopeTenantA(), AuditFilter{Action: string(collabv1.PermAuditExport)}, "", "", 10)
	if len(exportRecords) != 1 {
		t.Fatalf("export completion audit records = %d, want 1", len(exportRecords))
	}
	completion := exportRecords[0]
	if completion.TenantID != pg.tenantA || completion.WorkspaceID != pg.wsA1 || completion.ProjectID != pg.projA ||
		completion.Action != string(collabv1.PermAuditExport) || completion.ActorType != "user" ||
		completion.ActorID != pg.adminA || completion.TargetType != "scope" || completion.TargetID != pg.projA ||
		completion.Result != "success" || completion.RequestID != exportTrace ||
		completion.Metadata["scope_kind"] != "project" || completion.Metadata["method"] != "GET" ||
		completion.Metadata["path"] != "/api/collab/v1/audit/export" || completion.Metadata["phase"] != "completed" {
		t.Errorf("export completion record = %+v", completion)
	}

	// audit_event trigger rejects UPDATE and DELETE.
	updateSQL := `UPDATE audit_event SET result = 'failure' WHERE tenant_id = $1::uuid AND project_id = $2::uuid AND action = 'requirement.transition'`
	if _, err := pg.pool.Exec(ctx, updateSQL, pg.tenantA, pg.projA); err == nil {
		t.Error("UPDATE audit_event succeeded; append-only trigger is missing")
	}
	deleteSQL := `DELETE FROM audit_event WHERE tenant_id = $1::uuid AND project_id = $2::uuid AND action = 'requirement.transition'`
	if _, err := pg.pool.Exec(ctx, deleteSQL, pg.tenantA, pg.projA); err == nil {
		t.Error("DELETE audit_event succeeded; append-only trigger is missing")
	}
	afterMutation, _ := list(pg.scopeProjectA(), AuditFilter{Action: "requirement.transition"}, "", "", 10)
	if len(afterMutation) != 1 || afterMutation[0].Result != "success" {
		t.Errorf("audit row changed after rejected mutation: %+v", afterMutation)
	}
}

func TestPGHTTPTraceEndpoints(t *testing.T) {
	pg := newPGTraceFixture(t)
	ctx := context.Background()
	base := traceBaseTime

	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory: pg.dir,
		Policies:  pg.policies,
		Audit:     pg.auditSink,
		Now:       func() time.Time { return pg.now },
	})
	pg.svc.Authorizer = rt.Authorizer()
	RegisterHandlers(rt, pg.svc)
	h := &httpHarness{traceFixture: pg.traceFixture, router: router, rt: rt}

	// Visible task-related events, one hidden private-project event, and one
	// explicit relation between visible refs.
	taskActor := UserActor(pg.memberA)
	taskActor.TaskID = pg.taskA
	e1 := traceUUID(2801)
	pg.appendEvent(EventInput{
		EventID: e1, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqA, Type: "demand.requirement.updated",
		Actor: taskActor, OccurredAt: base.Add(1 * time.Minute),
		Refs: map[string]any{"task_id": pg.taskA, "requirement_id": pg.reqA}, Payload: map[string]any{},
	})
	e2 := traceUUID(2802)
	pg.appendEvent(EventInput{
		EventID: e2, TenantID: pg.tenantA, Scope: pg.scopeProjectA(), Source: SourceExecution,
		EntityType: "solution", EntityID: pg.solutionA, Type: "execution.solution.activated",
		Actor: AgentActor(pg.agentA, pg.taskA), OccurredAt: base.Add(2 * time.Minute),
		Refs: map[string]any{"requirement_id": pg.reqA, "solution_id": pg.solutionA}, Payload: map[string]any{},
	})
	hiddenActor := UserActor(pg.memberA)
	hiddenActor.TaskID = pg.taskA
	hidden := traceUUID(2803)
	pg.appendEvent(EventInput{
		EventID: hidden, TenantID: pg.tenantA, Scope: pg.scopeProjectPriv(), Source: SourceDemand,
		EntityType: "requirement", EntityID: pg.reqPriv, Type: "demand.requirement.updated",
		Actor: hiddenActor, OccurredAt: base.Add(3 * time.Minute),
		Refs: map[string]any{"task_id": pg.taskA, "requirement_id": pg.reqPriv}, Payload: map[string]any{"secret": "hidden-secret"},
	})
	if _, err := pg.relations.Add(ctx, RelationInput{
		TenantID: pg.tenantA, Scope: pg.scopeProjectA(), ActorID: pg.adminA,
		SrcKind: "requirement", SrcID: pg.reqA, DstKind: "solution", DstID: pg.solutionA,
		Kind: "implemented_by", ValidFrom: base.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("add relation: %v", err)
	}
	// Seed one project audit record and one hidden tenant audit record.
	pg.auditSink.Record(ctx, collabv1.AuditRecord{
		OccurredAt: base.Add(4 * time.Minute), TenantID: pg.tenantA, WorkspaceID: pg.wsA1, ProjectID: pg.projA,
		Category: collabv1.AuditCategoryCollab, Action: "requirement.transition", ActorType: "user",
		ActorID: pg.memberA, TargetType: "requirement", TargetID: pg.reqA, Result: "success",
		Metadata: map[string]any{"from": "draft", "to": "review"},
	})
	pg.auditSink.Record(ctx, collabv1.AuditRecord{
		OccurredAt: base.Add(5 * time.Minute), TenantID: pg.tenantB, WorkspaceID: pg.wsB1, ProjectID: pg.projB,
		Category: collabv1.AuditCategoryCollab, Action: "requirement.transition", ActorType: "user",
		ActorID: pg.outsiderB, TargetType: "requirement", TargetID: pg.reqB, Result: "success",
	})

	api := "/api/collab/v1"

	// Events list and CSV export are permission-filtered and hide private rows.
	rec := h.do(http.MethodGet, api+"/events?entity=solution:"+pg.solutionA, httpHuman(pg.memberA), nil)
	_, events := h.decodeEventList(rec)
	assertEventIDs(t, "http entity=solution", events, e2)
	rec = h.do(http.MethodGet, api+"/events", httpHuman(pg.memberA), nil)
	_, events = h.decodeEventList(rec)
	assertEventIDs(t, "http events member", events, e1, e2)
	rec = h.do(http.MethodGet, api+"/events?format=csv", httpHuman(pg.memberA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("events csv status = %d body=%s", rec.Code, rec.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse events csv: %v", err)
	}
	if len(rows) != 3 || strings.Join(rows[0], ",") != "event_id,tenant_id,scope_kind,workspace_id,project_id,source,stream_id,seq,schema_version,type,actor_type,actor_id,actor_task_id,occurred_at,trace_id,refs,payload" {
		t.Fatalf("events csv rows = %d header=%v", len(rows), rows[0])
	}
	if strings.Contains(rec.Body.String(), hidden) || strings.Contains(rec.Body.String(), "hidden-secret") {
		t.Error("events csv leaked hidden project event")
	}

	// Context pack is built from DB events plus explicit relations only.
	asOf := formatTime(base.Add(10 * time.Minute))
	rec = h.do(http.MethodGet, api+"/context?task_id="+pg.taskA+"&as_of="+url.QueryEscape(asOf), httpHuman(pg.memberA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("context status = %d body=%s", rec.Code, rec.Body.String())
	}
	var packEnv dataEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &packEnv); err != nil {
		t.Fatalf("decode context envelope: %v", err)
	}
	var pack ContextPack
	if err := json.Unmarshal(packEnv.Data, &pack); err != nil {
		t.Fatalf("decode context pack: %v body=%s", err, string(packEnv.Data))
	}
	if pack.ValidAt != asOf || pack.Principal.UserID != pg.memberA || pack.Principal.TenantID != pg.tenantA {
		t.Errorf("context principal/valid_at = %+v / %q", pack.Principal, pack.ValidAt)
	}
	if len(pack.Refs) != 2 || len(pack.Relations) != 1 || pack.Relations[0].Kind != "implemented_by" {
		t.Errorf("context refs=%+v relations=%+v", pack.Refs, pack.Relations)
	}
	for _, ref := range pack.Refs {
		if ref.ID == pg.reqPriv {
			t.Errorf("context pack leaked private ref: %+v", ref)
		}
	}
	if strings.Contains(string(packEnv.Data), `"permission"`) {
		t.Error("context pack response exposes internal permission field")
	}

	// Member audit query is denied and the denial is written to audit_event.
	assertHTTPError(t, h.do(http.MethodGet, api+"/audit", httpHuman(pg.memberA), nil), http.StatusForbidden, collabv1.CodeDenied)
	var denialCount int
	if err := pg.pool.QueryRow(ctx, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = 'audit.read' AND result = 'denied' AND actor_id = $2::uuid`, pg.tenantA, pg.memberA).Scan(&denialCount); err != nil {
		t.Fatalf("count audit denial: %v", err)
	}
	if denialCount != 1 {
		t.Fatalf("audit.read denial rows = %d, want 1", denialCount)
	}
	rec = h.do(http.MethodGet, api+"/audit", httpHuman(pg.adminA), nil)
	_, allAudit := h.decodeAuditList(rec)
	foundDenial, foundTransition := false, false
	for _, entry := range allAudit {
		switch entry.Action {
		case "audit.read":
			if entry.Result == "denied" && entry.ActorID == pg.memberA {
				foundDenial = true
			}
		case "requirement.transition":
			if entry.TenantID == pg.tenantA && entry.ProjectID == pg.projA && entry.Metadata["to"] == "review" {
				foundTransition = true
			}
		}
		if entry.TenantID == pg.tenantB {
			t.Errorf("tenant A audit query leaked tenant B row: %+v", entry)
		}
	}
	if !foundDenial || !foundTransition {
		t.Errorf("admin audit query missing expected rows: denial=%v transition=%v entries=%+v", foundDenial, foundTransition, allAudit)
	}

	// Admin export returns CSV, records completion audit, and that completion
	// record is queryable with the response trace id.
	projectQuery := "scope_kind=project&workspace_id=" + pg.wsA1 + "&project_id=" + pg.projA
	rec = h.do(http.MethodGet, api+"/audit/export?"+projectQuery, httpHuman(pg.adminA), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("audit export status = %d body=%s", rec.Code, rec.Body.String())
	}
	traceHeader := rec.Header().Get(collabv1.HeaderTraceID)
	if traceHeader == "" {
		t.Error("audit export missing trace header")
	}
	rows, err = csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse audit csv: %v", err)
	}
	if len(rows) != 2 || rows[0][0] != "id" || rows[1][6] != "requirement.transition" {
		t.Fatalf("audit csv rows = %v", rows)
	}
	rec = h.do(http.MethodGet, api+"/audit?"+projectQuery+"&action=audit.export", httpHuman(pg.adminA), nil)
	_, exportAudit := h.decodeAuditList(rec)
	if len(exportAudit) != 1 {
		t.Fatalf("audit.export records = %+v, want 1", exportAudit)
	}
	completion := exportAudit[0]
	if completion.TenantID != pg.tenantA || completion.ProjectID != pg.projA || completion.Result != "success" ||
		completion.ActorID != pg.adminA || completion.RequestID != traceHeader ||
		completion.Metadata["phase"] != "completed" || completion.Metadata["path"] != "/api/collab/v1/audit/export" {
		t.Errorf("audit.export completion = %+v traceHeader=%q", completion, traceHeader)
	}
}
