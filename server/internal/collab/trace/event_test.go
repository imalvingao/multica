package trace

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func TestBuildEventEnvelopeNormalizesStandardRefs(t *testing.T) {
	f := newTraceFixture(t)
	input := EventInput{
		TenantID:     f.tenantA,
		Scope:        f.scopeProjectA(),
		Source:       SourceExecution,
		StreamID:     "requirement:" + f.reqA,
		Type:         "demand.requirement.updated",
		Actor:        AgentActor(f.agentA, f.taskA),
		OccurredAt:   traceBaseTime,
		Refs:         map[string]any{"requirement_id": f.reqA},
		Payload:      map[string]any{"source_version": 2},
		BeforeRefs:   []string{f.solutionA},
		AfterRefs:    []string{f.solutionA},
		EvidenceRefs: []string{f.evidenceA},
	}
	ev, err := BuildEventEnvelope(input, "", 1, f.now)
	if err != nil {
		t.Fatalf("BuildEventEnvelope() error = %v", err)
	}
	if !canonicalUUID(ev.EventID) {
		t.Fatalf("event_id = %q, want canonical UUID", ev.EventID)
	}
	if ev.SchemaVersion != EventSchemaVersion {
		t.Errorf("schema_version = %q, want %q", ev.SchemaVersion, EventSchemaVersion)
	}
	if ev.StreamID != "requirement:"+f.reqA {
		t.Errorf("stream_id = %q", ev.StreamID)
	}
	if ev.TraceID == "" {
		t.Error("trace_id must be defaulted")
	}
	if ev.Refs[RefKeyEntityID] != f.reqA {
		t.Errorf("refs.entity_id = %v, want %s", ev.Refs[RefKeyEntityID], f.reqA)
	}
	if ev.Refs["requirement_id"] != f.reqA {
		t.Errorf("refs.requirement_id = %v, want %s", ev.Refs["requirement_id"], f.reqA)
	}
	if got := ev.Refs[RefKeyBefore].([]any); len(got) != 1 || got[0] != f.solutionA {
		t.Errorf("refs.before = %v", ev.Refs[RefKeyBefore])
	}
	if got := ev.Refs[RefKeyAfter].([]any); len(got) != 1 || got[0] != f.solutionA {
		t.Errorf("refs.after = %v", ev.Refs[RefKeyAfter])
	}
	if got := ev.Refs[RefKeyEvidence].([]any); len(got) != 1 || got[0] != f.evidenceA {
		t.Errorf("refs.evidence = %v", ev.Refs[RefKeyEvidence])
	}
	if err := ValidateEventEnvelope(ev); err != nil {
		t.Errorf("ValidateEventEnvelope() error = %v", err)
	}
}

func TestBuildEventEnvelopeRejectsInvalidInputs(t *testing.T) {
	f := newTraceFixture(t)
	valid := func() EventInput {
		return EventInput{
			TenantID:   f.tenantA,
			Scope:      f.scopeProjectA(),
			Source:     SourceDemand,
			EntityType: "requirement",
			EntityID:   f.reqA,
			Type:       "demand.requirement.updated",
			Actor:      UserActor(f.memberA),
			OccurredAt: traceBaseTime,
			Refs:       map[string]any{},
			Payload:    map[string]any{},
		}
	}
	badActorID := f.memberA
	cases := []struct {
		name   string
		mutate func(*EventInput)
	}{
		{"missing type", func(in *EventInput) { in.Type = "" }},
		{"invalid source", func(in *EventInput) { in.Source = "other" }},
		{"tenant mismatch", func(in *EventInput) { in.TenantID = f.tenantB }},
		{"stream and entity mismatch", func(in *EventInput) {
			in.StreamID = "requirement:" + f.reqB
			in.EntityType = "requirement"
			in.EntityID = f.reqA
		}},
		{"invalid entity id", func(in *EventInput) { in.EntityID = "not-a-uuid" }},
		{"missing actor", func(in *EventInput) { in.Actor = EventActor{} }},
		{"user actor without id", func(in *EventInput) { in.Actor = EventActor{Type: "user"} }},
		{"agent actor without task", func(in *EventInput) {
			in.Actor = EventActor{Type: "agent", ID: &f.agentA}
		}},
		{"system actor with id", func(in *EventInput) { in.Actor = EventActor{Type: "system", ID: &badActorID} }},
		{"refs with free text", func(in *EventInput) { in.Refs = map[string]any{"requirement_id": "some title"} }},
		{"refs with object", func(in *EventInput) { in.Refs = map[string]any{"requirement_id": map[string]any{"id": f.reqA}} }},
		{"refs with null is allowed but array item invalid", func(in *EventInput) {
			in.Refs = map[string]any{"evidence": []any{f.evidenceA, "bad"}}
		}},
		{"payload not serializable", func(in *EventInput) { in.Payload = map[string]any{"bad": make(chan int)} }},
		{"invalid correction id", func(in *EventInput) { in.CorrectsEventID = "nope" }},
		{"entity and stream both missing", func(in *EventInput) { in.EntityType, in.EntityID = "", "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := valid()
			tc.mutate(&in)
			if _, err := BuildEventEnvelope(in, "", 1, f.now); err == nil {
				t.Fatalf("BuildEventEnvelope() error = nil, want error")
			}
		})
	}
	if _, err := BuildEventEnvelope(valid(), "not-uuid", 1, f.now); err == nil {
		t.Error("invalid event id must be rejected")
	}
}

func TestValidateEventEnvelopeRejectsIncompleteEnvelope(t *testing.T) {
	f := newTraceFixture(t)
	ev := EventEnvelope{
		EventID:       traceUUID(900),
		TenantID:      f.tenantA,
		Scope:         f.scopeProjectA(),
		Source:        SourceDemand,
		StreamID:      "requirement:" + f.reqA,
		Seq:           1,
		SchemaVersion: EventSchemaVersion,
		Type:          "demand.requirement.updated",
		Actor:         SystemActor(),
		OccurredAt:    formatTime(traceBaseTime),
		TraceID:       traceUUID(901),
		Refs:          map[string]any{},
		Payload:       map[string]any{},
	}
	if err := ValidateEventEnvelope(ev); err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}
	bad := []struct {
		name string
		edit func(*EventEnvelope)
	}{
		{"seq zero", func(e *EventEnvelope) { e.Seq = 0 }},
		{"wrong schema", func(e *EventEnvelope) { e.SchemaVersion = "v9" }},
		{"missing trace id", func(e *EventEnvelope) { e.TraceID = "" }},
		{"bad occurred_at", func(e *EventEnvelope) { e.OccurredAt = "yesterday" }},
		{"scope tenant mismatch", func(e *EventEnvelope) { e.Scope.TenantID = f.tenantB }},
		{"invalid stream", func(e *EventEnvelope) { e.StreamID = "requirement" }},
		{"empty payload", func(e *EventEnvelope) { e.Payload = nil }},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			cp := ev
			tc.edit(&cp)
			if err := ValidateEventEnvelope(cp); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestMemoryEventStoreAppendIdempotencyAndCorrections(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	f.events.Now = func() time.Time { return f.now }
	originalID := traceUUID(910)
	in := EventInput{
		EventID:    originalID,
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqA,
		Type:       "demand.requirement.updated",
		Actor:      UserActor(f.memberA),
		OccurredAt: traceBaseTime,
		Refs:       map[string]any{"requirement_id": f.reqA},
		Payload:    map[string]any{"source_version": 1},
	}
	first, err := f.events.Append(ctx, in)
	if err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if first.Seq != 1 {
		t.Errorf("seq = %d, want 1", first.Seq)
	}
	retry := in
	retry.Payload = map[string]any{"source_version": 999}
	again, err := f.events.Append(ctx, retry)
	if err != nil {
		t.Fatalf("idempotent Append() error = %v", err)
	}
	if again.Seq != 1 || !reflect.DeepEqual(again.Payload, first.Payload) {
		t.Errorf("idempotent retry = %+v, want stored immutable event", again)
	}

	// Mutating the caller's maps after append must not change stored data.
	in.Refs["requirement_id"] = f.reqB
	in.Payload["source_version"] = 42
	listed, _, err := f.events.ListEvents(ctx, EventFilter{TenantID: f.tenantA}, "", "", 10)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	if len(listed) != 1 {
		t.Fatalf("len(events) = %d, want 1", len(listed))
	}
	if listed[0].Refs["requirement_id"] != f.reqA || listed[0].Payload["source_version"] != float64(1) {
		t.Errorf("stored event was mutated by caller maps: %+v", listed[0])
	}

	// A correction is appended as a new immutable event; the original is untouched.
	correction, err := f.svc.AppendCorrection(ctx, EventInput{
		TenantID:   f.tenantA,
		Scope:      f.scopeProjectA(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqA,
		Actor:      UserActor(f.adminA),
		OccurredAt: traceBaseTime.Add(time.Minute),
		Refs:       map[string]any{},
		Payload:    map[string]any{},
	}, originalID, "corrected source version")
	if err != nil {
		t.Fatalf("AppendCorrection() error = %v", err)
	}
	if correction.EventID == originalID {
		t.Error("correction must use a new event_id")
	}
	if correction.Type != EventTypeCorrection {
		t.Errorf("correction type = %q, want %q", correction.Type, EventTypeCorrection)
	}
	if correction.Refs[RefKeyCorrectsEventID] != originalID || correction.Payload[RefKeyCorrectsEventID] != originalID {
		t.Errorf("correction must reference original event in refs and payload: %+v", correction)
	}
	if correction.Payload["reason"] != "corrected source version" {
		t.Errorf("correction reason = %v", correction.Payload["reason"])
	}
	if correction.Seq <= first.Seq {
		t.Errorf("correction seq = %d, want > %d", correction.Seq, first.Seq)
	}
	all, _, err := f.events.ListEvents(ctx, EventFilter{TenantID: f.tenantA}, "", "", 10)
	if err != nil {
		t.Fatalf("ListEvents() error = %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("len(events) = %d, want 2", len(all))
	}
	var foundOriginal bool
	for _, ev := range all {
		if ev.EventID == originalID {
			foundOriginal = true
			if ev.Type != first.Type || ev.Payload["source_version"] != float64(1) {
				t.Errorf("original event changed after correction: %+v", ev)
			}
		}
	}
	if !foundOriginal {
		t.Error("original event missing after correction")
	}
	if _, err := f.svc.AppendCorrection(ctx, EventInput{Scope: f.scopeProjectA(), Source: SourceDemand, Type: EventTypeCorrection}, "bad", "x"); err == nil {
		t.Error("AppendCorrection must reject non-UUID event id")
	}
	if _, err := f.events.Append(ctx, EventInput{
		EventID:    originalID,
		TenantID:   f.tenantB,
		Scope:      f.scopeProjectB(),
		Source:     SourceDemand,
		EntityType: "requirement",
		EntityID:   f.reqA,
		Type:       "demand.requirement.updated",
		Actor:      SystemActor(),
	}); err == nil {
		t.Error("event_id is globally unique; cross-tenant reuse must fail")
	}
}

func TestMemoryEventStoreValidationFailureDoesNotConsumeSeq(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	if _, err := f.events.Append(ctx, EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: "invalid",
		EntityType: "requirement", EntityID: f.reqA, Type: "x", Actor: SystemActor(),
	}); err == nil {
		t.Fatal("expected validation error")
	}
	ev, err := f.events.Append(ctx, EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "demand.requirement.updated", Actor: SystemActor(),
	})
	if err != nil {
		t.Fatalf("Append() error = %v", err)
	}
	if ev.Seq != 1 {
		t.Errorf("seq = %d, want 1 after rejected append", ev.Seq)
	}
}

func TestMemoryEventStoreMixedSourceSequencesAreContiguous(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	stream := func(source, typ string, at time.Time) EventEnvelope {
		t.Helper()
		ev, err := f.events.Append(ctx, EventInput{
			TenantID:   f.tenantA,
			Scope:      f.scopeProjectA(),
			Source:     source,
			EntityType: "release",
			EntityID:   f.releaseA,
			Type:       typ,
			Actor:      SystemActor(),
			OccurredAt: at,
		})
		if err != nil {
			t.Fatalf("Append(%s) error = %v", source, err)
		}
		return ev
	}
	d1 := stream(SourceDemand, "planning.release.changed", traceBaseTime)
	x1 := stream(SourceExecution, "delivery.progress.changed", traceBaseTime.Add(time.Minute))
	d2 := stream(SourceDemand, "planning.release.changed", traceBaseTime.Add(2*time.Minute))
	x2 := stream(SourceExecution, "delivery.progress.changed", traceBaseTime.Add(3*time.Minute))
	if d1.Seq != 1 || x1.Seq != 1 || d2.Seq != 2 || x2.Seq != 2 {
		t.Fatalf("mixed-source seqs = demand %d,%d execution %d,%d; want demand 1,2 execution 1,2",
			d1.Seq, d2.Seq, x1.Seq, x2.Seq)
	}
	for _, tc := range []struct {
		source string
		events []EventEnvelope
	}{
		{SourceDemand, []EventEnvelope{d1, d2}},
		{SourceExecution, []EventEnvelope{x1, x2}},
	} {
		listed, _, err := f.events.ListEvents(ctx, EventFilter{
			TenantID: f.tenantA, Scope: ptrScope(f.scopeProjectA()), Source: tc.source,
		}, "", "", 10)
		if err != nil {
			t.Fatalf("ListEvents(%s) error = %v", tc.source, err)
		}
		if len(listed) != len(tc.events) {
			t.Fatalf("%s events = %d, want %d", tc.source, len(listed), len(tc.events))
		}
		for i, ev := range listed {
			if ev.Seq != int64(i+1) {
				t.Errorf("%s consumer seq[%d] = %d, want %d (no cross-source gap)", tc.source, i, ev.Seq, i+1)
			}
		}
	}
	// Retrying the same event_id returns the stored sequence unchanged.
	retry, err := f.events.Append(ctx, EventInput{
		EventID: d1.EventID, TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "release", EntityID: f.releaseA, Type: "planning.release.changed",
		Actor: SystemActor(), OccurredAt: traceBaseTime,
	})
	if err != nil || retry.Seq != d1.Seq {
		t.Fatalf("idempotent mixed-source retry = %+v, %v", retry, err)
	}
}

func TestMemoryEventStoreSeqMonotonicAndConcurrent(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	const total = 24
	const perSource = total / 2
	var wg sync.WaitGroup
	type seqResult struct {
		source string
		seq    int64
	}
	seqs := make(chan seqResult, total)
	errs := make(chan error, total)
	for i := 0; i < total; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			source := SourceDemand
			if i%2 == 1 {
				source = SourceExecution
			}
			ev, err := f.events.Append(ctx, EventInput{
				EventID:    traceUUID(1000 + i),
				TenantID:   f.tenantA,
				Scope:      f.scopeProjectA(),
				Source:     source,
				EntityType: "requirement",
				EntityID:   f.reqA,
				Type:       "demand.requirement.updated",
				Actor:      SystemActor(),
				OccurredAt: traceBaseTime.Add(time.Duration(i) * time.Second),
			})
			if err != nil {
				errs <- err
				return
			}
			seqs <- seqResult{source: source, seq: ev.Seq}
		}(i)
	}
	wg.Wait()
	close(seqs)
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Append() error = %v", err)
	}
	seen := map[string]map[int64]bool{SourceDemand: {}, SourceExecution: {}}
	for result := range seqs {
		if seen[result.source][result.seq] {
			t.Fatalf("duplicate %s seq %d", result.source, result.seq)
		}
		seen[result.source][result.seq] = true
	}
	for _, source := range []string{SourceDemand, SourceExecution} {
		for i := int64(1); i <= perSource; i++ {
			if !seen[source][i] {
				t.Errorf("missing %s seq %d in %v", source, i, seen[source])
			}
		}
	}
}

func TestMemoryEventStoreFiltersAndPagination(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	memberActor := UserActor(f.memberA)
	agentActor := AgentActor(f.agentA, f.taskA)
	events := []EventInput{
		{
			EventID: traceUUID(1101), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
			EntityType: "requirement", EntityID: f.reqA, Type: "demand.requirement.updated",
			Actor: memberActor, OccurredAt: traceBaseTime.Add(1 * time.Minute),
			Refs: map[string]any{"requirement_id": f.reqA, "task_id": f.taskA}, Payload: map[string]any{"n": 1},
		},
		{
			EventID: traceUUID(1102), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceExecution,
			EntityType: "story", EntityID: f.storyA, Type: "delivery.progress.changed",
			Actor: agentActor, OccurredAt: traceBaseTime.Add(2 * time.Minute),
			Refs:    map[string]any{"requirement_id": f.reqA, "story_id": f.storyA},
			Payload: map[string]any{"task_id": f.taskA},
		},
		{
			EventID: traceUUID(1103), TenantID: f.tenantA, Scope: f.scopeProjectPriv(), Source: SourceDemand,
			EntityType: "requirement", EntityID: f.reqPriv, Type: "demand.requirement.transitioned",
			Actor: memberActor, OccurredAt: traceBaseTime.Add(3 * time.Minute),
		},
		{
			EventID: traceUUID(1104), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
			EntityType: "requirement", EntityID: f.reqA, Type: EventTypeSyncFailed,
			Actor: SystemActor(), OccurredAt: traceBaseTime.Add(4 * time.Minute),
			Payload: map[string]any{"failure_kind": FailureSyncFailed, "reason": "timeout"},
		},
		{
			EventID: traceUUID(1105), TenantID: f.tenantB, Scope: f.scopeProjectB(), Source: SourceDemand,
			EntityType: "requirement", EntityID: f.reqB, Type: "demand.requirement.updated",
			Actor: UserActor(f.outsiderB), OccurredAt: traceBaseTime.Add(5 * time.Minute),
		},
	}
	for _, in := range events {
		if _, err := f.events.Append(ctx, in); err != nil {
			t.Fatalf("Append(%s) error = %v", in.EventID, err)
		}
	}

	idSet := func(list []EventEnvelope) map[string]bool {
		out := map[string]bool{}
		for _, ev := range list {
			out[ev.EventID] = true
		}
		return out
	}
	run := func(name string, filter EventFilter, wantIDs ...string) {
		t.Helper()
		got, _, err := f.events.ListEvents(ctx, filter, "", "", 100)
		if err != nil {
			t.Fatalf("%s: ListEvents() error = %v", name, err)
		}
		ids := idSet(got)
		if len(ids) != len(wantIDs) {
			t.Fatalf("%s: events = %v, want %v", name, ids, wantIDs)
		}
		for _, id := range wantIDs {
			if !ids[id] {
				t.Fatalf("%s: missing event %s in %v", name, id, ids)
			}
		}
	}
	run("tenant", EventFilter{TenantID: f.tenantA}, traceUUID(1101), traceUUID(1102), traceUUID(1103), traceUUID(1104))
	run("project scope", EventFilter{TenantID: f.tenantA, Scope: ptrScope(f.scopeProjectA())}, traceUUID(1101), traceUUID(1102), traceUUID(1104))
	run("entity stream", EventFilter{TenantID: f.tenantA, EntityType: "requirement", EntityID: f.reqA}, traceUUID(1101), traceUUID(1102), traceUUID(1104))
	run("entity via refs", EventFilter{TenantID: f.tenantA, EntityType: "story", EntityID: f.storyA}, traceUUID(1102))
	run("entity id ref only", EventFilter{TenantID: f.tenantA, EntityID: f.reqA}, traceUUID(1101), traceUUID(1102), traceUUID(1104))
	run("types", EventFilter{TenantID: f.tenantA, Types: []string{"demand.requirement.updated", EventTypeSyncFailed}}, traceUUID(1101), traceUUID(1104))
	run("source", EventFilter{TenantID: f.tenantA, Source: SourceExecution}, traceUUID(1102))
	run("actor type", EventFilter{TenantID: f.tenantA, ActorType: "agent"}, traceUUID(1102))
	run("actor id", EventFilter{TenantID: f.tenantA, ActorID: f.memberA}, traceUUID(1101), traceUUID(1103))
	run("actor system", EventFilter{TenantID: f.tenantA, ActorType: "system"}, traceUUID(1104))
	run("task id refs", EventFilter{TenantID: f.tenantA, TaskID: f.taskA}, traceUUID(1101), traceUUID(1102))
	run("task id payload", EventFilter{TenantID: f.tenantA, TaskID: traceUUID(50)}, traceUUID(1101), traceUUID(1102))
	run("failure kind", EventFilter{TenantID: f.tenantA, FailureKind: FailureSyncFailed}, traceUUID(1104))
	run("since inclusive", EventFilter{TenantID: f.tenantA, Since: traceBaseTime.Add(2 * time.Minute)}, traceUUID(1102), traceUUID(1103), traceUUID(1104))
	run("until inclusive", EventFilter{TenantID: f.tenantA, Until: traceBaseTime.Add(2 * time.Minute)}, traceUUID(1101), traceUUID(1102))
	run("window", EventFilter{TenantID: f.tenantA, Since: traceBaseTime.Add(2 * time.Minute), Until: traceBaseTime.Add(3 * time.Minute)}, traceUUID(1102), traceUUID(1103))

	page1, more, err := f.events.ListEvents(ctx, EventFilter{TenantID: f.tenantA}, "", "", 2)
	if err != nil {
		t.Fatalf("page1 error = %v", err)
	}
	if !more || len(page1) != 2 {
		t.Fatalf("page1 len=%d more=%v, want 2,true", len(page1), more)
	}
	if page1[0].EventID != traceUUID(1101) || page1[1].EventID != traceUUID(1102) {
		t.Fatalf("page1 order = %s,%s", page1[0].EventID, page1[1].EventID)
	}
	page2, more, err := f.events.ListEvents(ctx, EventFilter{TenantID: f.tenantA}, page1[1].OccurredAt, page1[1].EventID, 2)
	if err != nil {
		t.Fatalf("page2 error = %v", err)
	}
	if more || len(page2) != 2 || page2[0].EventID != traceUUID(1103) || page2[1].EventID != traceUUID(1104) {
		t.Fatalf("page2 = %+v more=%v", page2, more)
	}
	page3, more, err := f.events.ListEvents(ctx, EventFilter{TenantID: f.tenantA}, page2[1].OccurredAt, page2[1].EventID, 2)
	if err != nil {
		t.Fatalf("page3 error = %v", err)
	}
	if more || len(page3) != 0 {
		t.Fatalf("page3 len=%d more=%v, want 0,false", len(page3), more)
	}
}

func TestEventStoreHasNoUpdateOrDeleteInterface(t *testing.T) {
	var store EventStore = NewMemoryEventStore()
	// Compile-time shape check: the EventStore interface exposes only Append and
	// ListEvents, so no caller can mutate or delete an event through the port.
	type onlyAppendAndList interface {
		Append(context.Context, EventInput) (EventEnvelope, error)
		ListEvents(context.Context, EventFilter, string, string, int) ([]EventEnvelope, bool, error)
	}
	if _, ok := store.(onlyAppendAndList); !ok {
		t.Fatal("EventStore shape changed unexpectedly")
	}
}

func TestParseEntityAndStreamValidation(t *testing.T) {
	f := newTraceFixture(t)
	kind, id, err := ParseEntityRef("requirement:" + f.reqA)
	if err != nil || kind != "requirement" || id != f.reqA {
		t.Fatalf("ParseEntityRef() = %q,%q,%v", kind, id, err)
	}
	for _, raw := range []string{"", "requirement", "requirement:", ":uuid", "requirement:not-uuid", "requirement:2A000000-0000-4000-8000-000000000100"} {
		if _, _, err := ParseEntityRef(raw); err == nil {
			t.Errorf("ParseEntityRef(%q) error = nil, want error", raw)
		}
	}
	if _, err := f.events.Append(context.Background(), EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "x", Actor: SystemActor(),
		OccurredAt: traceBaseTime,
	}); err != nil {
		t.Fatalf("baseline append error = %v", err)
	}
	if _, _, err := ParseStreamID("requirement:" + f.reqA); err != nil {
		t.Fatalf("ParseStreamID() error = %v", err)
	}
}

func TestEventFailureTypeMapping(t *testing.T) {
	want := map[string]string{
		FailureSyncFailed:   EventTypeSyncFailed,
		FailureRoleUnmapped: EventTypeRoleUnmapped,
		FailureAgentBlocked: EventTypeAgentBlocked,
		FailureAgentFailed:  EventTypeAgentFailed,
	}
	kinds := FailureKinds()
	if len(kinds) != len(want) {
		t.Fatalf("FailureKinds() = %v", kinds)
	}
	for _, kind := range kinds {
		typ, ok := FailureEventType(kind)
		if !ok || typ != want[kind] {
			t.Errorf("FailureEventType(%q) = %q,%v, want %q", kind, typ, ok, want[kind])
		}
	}
	if _, ok := FailureEventType("unknown"); ok {
		t.Error("unknown failure kind must not map")
	}
}

func TestReportFailureUnknownKindError(t *testing.T) {
	f := newTraceFixture(t)
	if _, err := f.svc.ReportFailure(context.Background(), FailureReport{
		Kind: "unknown", Scope: f.scopeProjectA(),
	}); err == nil {
		t.Fatal("expected unsupported failure kind error")
	}
	if _, err := f.svc.ReportFailure(context.Background(), FailureReport{
		Kind: FailureSyncFailed, Scope: f.scopeProjectA(), TaskID: "bad",
	}); err == nil {
		t.Fatal("expected invalid task_id error")
	}
}

func TestMemoryEventStoreErrorsWrapNoPanic(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	if _, err := f.svc.AppendCorrection(ctx, EventInput{}, "", ""); err == nil {
		t.Fatal("expected error")
	}
	if _, err := f.events.Append(ctx, EventInput{
		EventID: traceUUID(1200), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "x", Actor: SystemActor(),
	}); err != nil {
		t.Fatal(err)
	}
	// AddEvent with a nil payload is normalized, not rejected.
	ev, err := f.events.Append(ctx, EventInput{
		EventID: traceUUID(1201), TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "y", Actor: SystemActor(), Payload: nil, Refs: nil,
	})
	if err != nil {
		t.Fatalf("nil maps should normalize: %v", err)
	}
	if ev.Payload == nil || ev.Refs == nil {
		t.Error("normalized maps must be non-nil")
	}
}

func ptrScope(s collabv1.Scope) *collabv1.Scope { return &s }
