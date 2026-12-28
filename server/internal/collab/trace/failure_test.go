package trace

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

type recordingNotifier struct {
	mu    sync.Mutex
	notes []FailureNotification
	err   error
}

func (n *recordingNotifier) NotifyFailure(_ context.Context, note FailureNotification) error {
	n.mu.Lock()
	n.notes = append(n.notes, note)
	n.mu.Unlock()
	return n.err
}

func (n *recordingNotifier) snapshot() []FailureNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]FailureNotification(nil), n.notes...)
}

func TestReportFailurePersistsObservableEventsAndNotifies(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	notifier := &recordingNotifier{}
	f.svc.Notifier = notifier

	traceID := traceUUID(800)
	for i, kind := range FailureKinds() {
		wantType, ok := FailureEventType(kind)
		if !ok {
			t.Fatalf("kind %s has no event type", kind)
		}
		ev, err := f.svc.ReportFailure(ctx, FailureReport{
			Kind:         kind,
			Source:       SourceExecution,
			Scope:        f.scopeProjectA(),
			Actor:        UserActor(f.memberA),
			EntityType:   "requirement",
			EntityID:     f.reqA,
			TaskID:       f.taskA,
			Reason:       "failure reason " + kind,
			ErrorCode:    "E_" + strings.ToUpper(kind),
			Retryable:    i%2 == 0,
			TraceID:      traceID,
			OccurredAt:   traceBaseTime.Add(time.Duration(i+1) * time.Minute),
			Refs:         map[string]any{"requirement_id": f.reqA, "attachment_id": f.evidenceA},
			Payload:      map[string]any{"attempt": i + 1},
			BeforeRefs:   []string{f.reqA},
			AfterRefs:    []string{},
			EvidenceRefs: []string{f.evidenceA},
		})
		if err != nil {
			t.Fatalf("ReportFailure(%s) error = %v", kind, err)
		}
		if ev.Type != wantType {
			t.Errorf("%s: type = %q, want %q", kind, ev.Type, wantType)
		}
		if ev.Source != SourceExecution || ev.TraceID != traceID || ev.StreamID != "requirement:"+f.reqA {
			t.Errorf("%s: envelope fields = %+v", kind, ev)
		}
		if ev.Payload["failure_kind"] != kind || ev.Payload["reason"] != "failure reason "+kind ||
			ev.Payload["error_code"] != "E_"+strings.ToUpper(kind) ||
			ev.Payload["retryable"] != (i%2 == 0) || ev.Payload["task_id"] != f.taskA ||
			ev.Payload["attempt"] != float64(i+1) {
			t.Errorf("%s: payload = %+v", kind, ev.Payload)
		}
		if ev.Refs["task_id"] != f.taskA || ev.Refs["requirement_id"] != f.reqA || ev.Refs["attachment_id"] != f.evidenceA {
			t.Errorf("%s: refs = %+v", kind, ev.Refs)
		}
		if ev.Actor.Type != "user" || ev.Actor.ID == nil || *ev.Actor.ID != f.memberA {
			t.Errorf("%s: actor = %+v", kind, ev.Actor)
		}

		found, more, err := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), kind, "", "", 10)
		if err != nil {
			t.Fatalf("QueryFailures(%s) error = %v", kind, err)
		}
		if more || len(found) != 1 || found[0].EventID != ev.EventID {
			t.Errorf("QueryFailures(%s) = %+v more=%v, want the reported event", kind, found, more)
		}
	}
	notes := notifier.snapshot()
	if len(notes) != len(FailureKinds()) {
		t.Fatalf("notifications = %d, want %d", len(notes), len(FailureKinds()))
	}
	for i, kind := range FailureKinds() {
		note := notes[i]
		wantType, _ := FailureEventType(kind)
		if note.Kind != kind || note.Type != wantType || note.Reason != "failure reason "+kind ||
			note.ErrorCode != "E_"+strings.ToUpper(kind) || note.TaskID != f.taskA ||
			note.TenantID != f.tenantA || note.Scope != f.scopeProjectA() || note.EventID == "" || note.OccurredAt == "" {
			t.Errorf("notification[%d] = %+v", i, note)
		}
	}

	if _, _, err := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), "unknown", "", "", 10); err == nil {
		t.Error("QueryFailures must reject unknown kind")
	}
	all, _, err := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), "", "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(all) error = %v", err)
	}
	if len(all) != len(FailureKinds()) {
		t.Errorf("QueryFailures(all) len = %d, want %d", len(all), len(FailureKinds()))
	}
}

func TestReportFailureDefaultEntityAndNotifierFailure(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	notifier := &recordingNotifier{}
	f.svc.Notifier = notifier

	ev, err := f.svc.ReportFailure(ctx, FailureReport{
		Kind:   FailureRoleUnmapped,
		Scope:  f.scopeProjectA(),
		Reason: "no assignee",
	})
	if err != nil {
		t.Fatalf("ReportFailure() error = %v", err)
	}
	if ev.Actor.Type != "system" || ev.Actor.ID != nil {
		t.Errorf("default actor = %+v, want system actor with nil id", ev.Actor)
	}
	entityType, entityID, err := EventEntity(ev)
	if err != nil || entityType != "failure" || entityID != ev.EventID {
		t.Errorf("default failure entity = %q:%q,%v, want failure:<event_id>", entityType, entityID, err)
	}
	if ev.StreamID != "failure:"+ev.EventID {
		t.Errorf("stream_id = %q", ev.StreamID)
	}

	notifier.err = errors.New("notification channel down")
	ev2, err := f.svc.ReportFailure(ctx, FailureReport{
		Kind: FailureAgentFailed, Scope: f.scopeProjectA(), TaskID: f.taskA, Reason: "agent crashed",
	})
	if err == nil || !strings.Contains(err.Error(), "notify failure") {
		t.Fatalf("ReportFailure() error = %v, want notify failure", err)
	}
	if ev2.EventID == "" || ev2.Type != EventTypeAgentFailed {
		t.Fatalf("persisted event = %+v", ev2)
	}
	found, _, queryErr := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), FailureAgentFailed, "", "", 10)
	if queryErr != nil {
		t.Fatalf("QueryFailures() error = %v", queryErr)
	}
	if len(found) != 1 || found[0].EventID != ev2.EventID {
		t.Errorf("failure event must remain queryable after notification failure: %+v", found)
	}
	if len(notifier.snapshot()) != 2 {
		t.Errorf("notifier should be called for both failures")
	}
}

func TestReportFailureValidationAndQueryAuthorization(t *testing.T) {
	f := newTraceFixture(t)
	ctx := context.Background()
	invalid := []FailureReport{
		{Kind: "bogus", Scope: f.scopeProjectA()},
		{Kind: FailureSyncFailed, Scope: collabv1.Scope{}},
		{Kind: FailureSyncFailed, Scope: f.scopeProjectA(), TaskID: "not-uuid"},
		{Kind: FailureSyncFailed, Scope: f.scopeProjectA(), Actor: EventActor{Type: "user"}},
		{Kind: FailureSyncFailed, Scope: f.scopeProjectA(), EntityType: "requirement", EntityID: "bad"},
	}
	for i, report := range invalid {
		if _, err := f.svc.ReportFailure(ctx, report); err == nil {
			t.Errorf("invalid report %d accepted", i)
		}
	}

	visible := f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectA(), Source: SourceExecution,
		EntityType: "requirement", EntityID: f.reqA, Type: EventTypeSyncFailed,
		Actor: SystemActor(), OccurredAt: traceBaseTime,
		Payload: map[string]any{"failure_kind": FailureSyncFailed},
	})
	hidden := f.appendEvent(EventInput{
		TenantID: f.tenantA, Scope: f.scopeProjectPriv(), Source: SourceExecution,
		EntityType: "requirement", EntityID: f.reqPriv, Type: EventTypeSyncFailed,
		Actor: SystemActor(), OccurredAt: traceBaseTime.Add(time.Minute),
		Payload: map[string]any{"failure_kind": FailureSyncFailed},
	})
	otherTenant := f.appendEvent(EventInput{
		TenantID: f.tenantB, Scope: f.scopeProjectB(), Source: SourceExecution,
		EntityType: "requirement", EntityID: f.reqB, Type: EventTypeSyncFailed,
		Actor: SystemActor(), OccurredAt: traceBaseTime.Add(2 * time.Minute),
		Payload: map[string]any{"failure_kind": FailureSyncFailed},
	})

	memberEvents, _, err := f.svc.QueryFailures(ctx, f.idMemberA, f.scopeTenantA(), FailureSyncFailed, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(member) error = %v", err)
	}
	if len(memberEvents) != 1 || memberEvents[0].EventID != visible.EventID {
		t.Fatalf("member failure query = %+v, want only visible project event", memberEvents)
	}
	adminEvents, _, err := f.svc.QueryFailures(ctx, f.idAdminA, f.scopeTenantA(), FailureSyncFailed, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(admin) error = %v", err)
	}
	if len(adminEvents) != 2 {
		t.Fatalf("admin failure query len = %d, want 2 tenant A events", len(adminEvents))
	}
	for _, ev := range adminEvents {
		if ev.EventID == otherTenant.EventID {
			t.Error("admin failure query leaked tenant B event")
		}
		if ev.EventID == hidden.EventID {
			continue
		}
		if ev.EventID != visible.EventID {
			t.Errorf("unexpected event %s", ev.EventID)
		}
	}
	outside, _, err := f.svc.QueryFailures(ctx, f.idOutsiderB, f.scopeTenantB(), FailureSyncFailed, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(outsider) error = %v", err)
	}
	if len(outside) != 1 || outside[0].EventID != otherTenant.EventID {
		t.Errorf("tenant B query = %+v", outside)
	}
	// Query scope narrower than a hidden project yields no leak.
	memberPriv, _, err := f.svc.QueryFailures(ctx, f.idMemberA, f.scopeProjectPriv(), FailureSyncFailed, "", "", 10)
	if err != nil {
		t.Fatalf("QueryFailures(member priv) error = %v", err)
	}
	if len(memberPriv) != 0 {
		t.Errorf("member must not read private project failure: %+v", memberPriv)
	}
}
