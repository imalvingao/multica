package trace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestMemoryEventStoreGetEventAndBatchReader(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	evA := f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "demand.requirement.transitioned",
		Actor: UserActor(f.memberA), OccurredAt: f.now,
		Payload: map[string]any{"to_state": "reviewing"},
	})
	evB := f.appendEvent(EventInput{
		TenantID: f.tenantB, Scope: f.scopeProjectB(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqB, Type: "demand.requirement.transitioned",
		Actor: UserActor(f.outsiderB), OccurredAt: f.now,
	})

	got, found, err := f.events.GetEvent(ctx, f.tenantA, evA.EventID)
	if err != nil || !found || got.EventID != evA.EventID || got.TenantID != f.tenantA {
		t.Fatalf("GetEvent(A) = %+v, %v, %v", got, found, err)
	}
	if _, found, err := f.events.GetEvent(ctx, f.tenantA, evB.EventID); err != nil || found {
		t.Fatalf("cross-tenant GetEvent found=%v err=%v, want not found", found, err)
	}
	if _, found, err := f.events.GetEvent(ctx, f.tenantA, "00000000-0000-4000-8000-000000000999"); err != nil || found {
		t.Fatalf("missing GetEvent found=%v err=%v", found, err)
	}
	if _, found, err := f.events.GetEvent(ctx, "not-a-uuid", evA.EventID); err != nil || found {
		t.Fatalf("invalid tenant GetEvent found=%v err=%v", found, err)
	}
	batch, err := f.events.GetEvents(ctx, f.tenantA, []string{evA.EventID, evA.EventID, evB.EventID, "missing"})
	if err != nil {
		t.Fatalf("GetEvents() error = %v", err)
	}
	if len(batch) != 1 || batch[evA.EventID].EventID != evA.EventID {
		t.Fatalf("GetEvents() = %+v, want only tenant A event", batch)
	}
	if empty, err := f.events.GetEvents(ctx, f.tenantA, nil); err != nil || len(empty) != 0 {
		t.Fatalf("GetEvents(nil) = %+v, %v", empty, err)
	}
}

type recordingSubscriber struct {
	mu     sync.Mutex
	events []EventEnvelope
	err    error
}

func (s *recordingSubscriber) HandleEvent(_ context.Context, ev EventEnvelope) error {
	s.mu.Lock()
	s.events = append(s.events, ev)
	err := s.err
	s.mu.Unlock()
	return err
}

func (s *recordingSubscriber) snapshot() []EventEnvelope {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]EventEnvelope(nil), s.events...)
}

func TestAppendEventSubscriberAndFailureDeliveryPrecedence(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	sub := &recordingSubscriber{}
	f.svc.Subscriber = sub

	ev := f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "review.requested",
		Actor: UserActor(f.memberA), OccurredAt: f.now,
		Payload: map[string]any{"requirement_id": f.reqA},
	})
	got := sub.snapshot()
	if len(got) != 1 || got[0].EventID != ev.EventID {
		t.Fatalf("subscriber events = %+v, want %s", got, ev.EventID)
	}

	// A subscriber error is returned alongside the persisted event.
	sub.err = errors.New("subscriber down")
	failed, err := f.svc.AppendEvent(ctx, EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceDemand,
		EntityType: "requirement", EntityID: f.reqA, Type: "review.requested",
		Actor: UserActor(f.memberA), OccurredAt: f.now,
		TraceID: traceUUID(990),
		Payload: map[string]any{"requirement_id": f.reqA},
	})
	if err == nil || !strings.Contains(err.Error(), "notify subscriber") {
		t.Fatalf("AppendEvent subscriber error = %v", err)
	}
	if failed.EventID == "" {
		t.Fatal("AppendEvent must return persisted event with subscriber error")
	}
	stored, found, getErr := f.events.GetEvent(ctx, f.tenantA, failed.EventID)
	if getErr != nil || !found || stored.EventID != failed.EventID {
		t.Fatalf("persisted event after subscriber error = %+v, %v, %v", stored, found, getErr)
	}

	// ReportFailure with Subscriber only delivers once to the subscriber.
	sub.err = nil
	before := len(sub.snapshot())
	failEv, err := f.svc.ReportFailure(ctx, FailureReport{
		Kind: FailureAgentFailed, Scope: f.scopeProjectA(), Actor: UserActor(f.memberA),
		Reason: "agent failed", OccurredAt: f.now,
	})
	if err != nil {
		t.Fatalf("ReportFailure(subscriber only) error = %v", err)
	}
	if after := len(sub.snapshot()); after != before+1 {
		t.Fatalf("subscriber deliveries = %d, want %d", after, before+1)
	}
	if got := sub.snapshot()[before]; got.EventID != failEv.EventID {
		t.Errorf("subscriber failure event = %s, want %s", got.EventID, failEv.EventID)
	}

	// When Notifier is also configured, failures go to Notifier only.
	notifier := &recordingNotifier{}
	f.svc.Notifier = notifier
	beforeSub := len(sub.snapshot())
	if _, err := f.svc.ReportFailure(ctx, FailureReport{
		Kind: FailureSyncFailed, Scope: f.scopeProjectA(), Actor: UserActor(f.memberA),
		Reason: "sync failed", OccurredAt: f.now,
	}); err != nil {
		t.Fatalf("ReportFailure(notifier+subscriber) error = %v", err)
	}
	if len(notifier.snapshot()) != 1 {
		t.Fatalf("notifier deliveries = %d, want 1", len(notifier.snapshot()))
	}
	if len(sub.snapshot()) != beforeSub {
		t.Fatalf("subscriber received failure despite Notifier precedence")
	}

	// Subscriber-only failure error is surfaced with persisted event.
	sub.err = errors.New("notice store unavailable")
	f.svc.Notifier = nil
	failErrEv, err := f.svc.ReportFailure(ctx, FailureReport{
		Kind: FailureAgentBlocked, Scope: f.scopeProjectA(), Actor: UserActor(f.memberA),
		Reason: "blocked", OccurredAt: f.now,
	})
	if err == nil || !strings.Contains(err.Error(), "notify subscriber") {
		t.Fatalf("ReportFailure subscriber error = %v", err)
	}
	if failErrEv.EventID == "" {
		t.Fatal("ReportFailure must return persisted event")
	}
	if _, found, getErr := f.events.GetEvent(ctx, f.tenantA, failErrEv.EventID); getErr != nil || !found {
		t.Fatalf("failure event after subscriber error not persisted: found=%v err=%v", found, getErr)
	}
	// Failure event is still visible through the normal query port.
	foundFailures, _, queryErr := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), FailureAgentBlocked, "", "", 10)
	if queryErr != nil || len(foundFailures) != 1 || foundFailures[0].EventID != failErrEv.EventID {
		t.Fatalf("QueryFailures() = %+v, %v", foundFailures, queryErr)
	}
}
