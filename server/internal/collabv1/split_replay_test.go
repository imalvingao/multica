package collabv1

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

type fakeSplitReplayStore struct {
	claims       []SplitReplayWork
	events       map[string]SplitReplayEvent
	sent         []SplitReplayWork
	failCalls    []fakeSplitReplayFail
	retryCalls   []string
	markStale    bool
	markDup      bool
	failDead     bool
	failApplied  bool
	retryView    SplitEventRetryView
	retryErr     *Error
	loadErr      *Error
	claimErr     *Error
	failErr      *Error
	markErr      *Error
	nextClaimIdx int
}

type fakeSplitReplayFail struct {
	work      SplitReplayWork
	reason    string
	permanent bool
	now       time.Time
}

func (f *fakeSplitReplayStore) ClaimSplitReplay(_ context.Context, _ time.Time, _ time.Duration, _ string) (SplitReplayWork, bool, *Error) {
	if f.claimErr != nil {
		return SplitReplayWork{}, false, f.claimErr
	}
	if f.nextClaimIdx >= len(f.claims) {
		return SplitReplayWork{}, false, nil
	}
	work := f.claims[f.nextClaimIdx]
	f.nextClaimIdx++
	return work, true, nil
}

func (f *fakeSplitReplayStore) LoadSplitReplayEvent(_ context.Context, tenantID, eventID string) (SplitReplayEvent, bool, *Error) {
	if f.loadErr != nil {
		return SplitReplayEvent{}, false, f.loadErr
	}
	ev, ok := f.events[tenantID+":"+eventID]
	return ev, ok, nil
}

func (f *fakeSplitReplayStore) MarkSplitReplaySent(_ context.Context, work SplitReplayWork, _ time.Time) (bool, bool, *Error) {
	if f.markErr != nil {
		return false, false, f.markErr
	}
	if f.markStale {
		return false, false, nil
	}
	f.sent = append(f.sent, work)
	return true, f.markDup, nil
}

func (f *fakeSplitReplayStore) FailSplitReplay(_ context.Context, work SplitReplayWork, now time.Time, reason string, permanent bool) (bool, bool, *Error) {
	if f.failErr != nil {
		return false, false, f.failErr
	}
	f.failCalls = append(f.failCalls, fakeSplitReplayFail{work: work, reason: reason, permanent: permanent, now: now})
	applied := f.failApplied
	if !f.failApplied {
		applied = true
	}
	return applied, f.failDead, nil
}

func (f *fakeSplitReplayStore) RetrySplitReplayEvent(_ context.Context, _, eventID, actor string, _ time.Time) (SplitEventRetryView, *Error) {
	f.retryCalls = append(f.retryCalls, actor)
	if f.retryErr != nil {
		return SplitEventRetryView{}, f.retryErr
	}
	if f.retryView.EventID != "" {
		return f.retryView, nil
	}
	return SplitEventRetryView{EventID: eventID, Status: SplitReplayStatusQueued}, nil
}

func replayTestEvent(tenantID, eventID, batchID, sourceKind, sourceID, confirmedBy string) SplitReplayEvent {
	scope := Scope{Kind: ScopeKindProject, TenantID: tenantID, WorkspaceID: "ws-1", ProjectID: "proj-1"}
	if !ValidUUID(scope.WorkspaceID) {
		scope = Scope{Kind: ScopeKindTenant, TenantID: tenantID}
	}
	return SplitReplayEvent{
		EventID:   eventID,
		TenantID:  tenantID,
		Scope:     scope,
		Stream:    "split:" + batchID,
		Type:      SplitReplayEventConfirmed,
		Source:    "split",
		CreatedBy: confirmedBy,
		At:        time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC),
		Refs: map[string]any{
			"batch_id":    batchID,
			"source_kind": sourceKind,
			"source_id":   sourceID,
		},
		Payload: map[string]any{
			"batch_id":     batchID,
			"confirmed_by": confirmedBy,
		},
	}
}

func TestSplitReplayRetryDelaySchedule(t *testing.T) {
	if got := SplitReplayRetryDelay(0); got != 0 {
		t.Fatalf("delay(0) = %v, want 0", got)
	}
	for attempt, want := range map[int]time.Duration{1: time.Second, 2: 5 * time.Second, 3: 20 * time.Second} {
		if got := SplitReplayRetryDelay(attempt); got != want {
			t.Fatalf("delay(%d) = %v, want %v", attempt, got, want)
		}
	}
	if got := SplitReplayRetryDelay(SplitReplayMaxAttempts); got != 0 {
		t.Fatalf("delay(max) = %v, want 0", got)
	}
	if len(SplitReplayRetryDelays) != 3 || SplitReplayRetryDelays[0] != time.Second || SplitReplayRetryDelays[1] != 5*time.Second || SplitReplayRetryDelays[2] != 20*time.Second {
		t.Fatalf("retry delay table = %v", SplitReplayRetryDelays)
	}
}

func TestSplitReplayWorkerAcknowledgesOnceAndFencesStaleClaims(t *testing.T) {
	tenantID := testUUID(t, 1)
	eventID := testUUID(t, 2)
	batchID := testUUID(t, 3)
	sourceID := testUUID(t, 4)
	userID := testUUID(t, 5)
	store := &fakeSplitReplayStore{
		claims: []SplitReplayWork{{OutboxID: testUUID(t, 6), TenantID: tenantID, EventID: eventID, Attempt: 1, Rev: 2, Scope: Scope{Kind: ScopeKindTenant, TenantID: tenantID}, CreatedBy: userID}},
		events: map[string]SplitReplayEvent{
			tenantID + ":" + eventID: replayTestEvent(tenantID, eventID, batchID, SplitSourceRequirement, sourceID, userID),
		},
	}
	w := NewSplitReplayWorker(store, nil, func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) })
	did, aerr := w.RunOnce(context.Background())
	if aerr != nil || !did {
		t.Fatalf("RunOnce success did=%v err=%+v", did, aerr)
	}
	if len(store.sent) != 1 || store.sent[0].EventID != eventID {
		t.Fatalf("sent work = %+v", store.sent)
	}
	if len(store.failCalls) != 0 {
		t.Fatalf("unexpected failure calls: %+v", store.failCalls)
	}

	// A stale holder whose lease was taken over receives applied=false and must
	// not report a failure or overwrite delivery state.
	stale := &fakeSplitReplayStore{
		claims:    []SplitReplayWork{{OutboxID: testUUID(t, 6), TenantID: tenantID, EventID: eventID, Attempt: 1, Rev: 2}},
		events:    store.events,
		markStale: true,
	}
	notified := 0
	wStale := NewSplitReplayWorker(stale, nil, nil)
	wStale.NotifyFailure = func(context.Context, SplitReplayFailure) error { notified++; return nil }
	if did, aerr := wStale.RunOnce(context.Background()); aerr != nil || !did {
		t.Fatalf("stale RunOnce did=%v err=%+v", did, aerr)
	}
	if len(stale.failCalls) != 0 || notified != 0 {
		t.Fatalf("stale claim produced failCalls=%+v notified=%d", stale.failCalls, notified)
	}
}

func TestSplitReplayWorkerRetriesTransientThenNotifiesWhenDead(t *testing.T) {
	tenantID := testUUID(t, 11)
	eventID := testUUID(t, 12)
	batchID := testUUID(t, 13)
	sourceID := testUUID(t, 14)
	userID := testUUID(t, 15)
	work := SplitReplayWork{OutboxID: testUUID(t, 16), TenantID: tenantID, EventID: eventID, Attempt: 4, Rev: 9, Scope: Scope{Kind: ScopeKindTenant, TenantID: tenantID}, CreatedBy: userID}
	store := &fakeSplitReplayStore{
		claims:   []SplitReplayWork{work},
		events:   map[string]SplitReplayEvent{tenantID + ":" + eventID: replayTestEvent(tenantID, eventID, batchID, SplitSourceStory, sourceID, userID)},
		failDead: true,
	}
	var failures []SplitReplayFailure
	now := time.Date(2026, 12, 31, 12, 30, 0, 0, time.UTC)
	w := NewSplitReplayWorker(store, nil, func() time.Time { return now })
	w.Fault = func(context.Context, string) error { return errors.New("consumer stopped") }
	w.NotifyFailure = func(_ context.Context, f SplitReplayFailure) error {
		failures = append(failures, f)
		return nil
	}
	did, aerr := w.RunOnce(context.Background())
	if aerr != nil || !did {
		t.Fatalf("RunOnce did=%v err=%+v", did, aerr)
	}
	if len(store.failCalls) != 1 || store.failCalls[0].permanent || store.failCalls[0].reason != "consumer stopped" {
		t.Fatalf("fail calls = %+v", store.failCalls)
	}
	if len(failures) != 1 {
		t.Fatalf("failure notifications = %d, want 1", len(failures))
	}
	got := failures[0]
	if got.EventID != eventID || got.BatchID != batchID || got.SourceKind != SplitSourceStory || got.SourceID != sourceID || got.RecipientID != userID || got.Attempt != 4 || got.ErrorCode != SplitReplayErrorCode || !got.At.Equal(now) {
		t.Fatalf("failure payload = %+v", got)
	}
}

func TestSplitReplayWorkerPermanentFailureForMissingOrUnexpectedEvent(t *testing.T) {
	tenantID := testUUID(t, 21)
	eventID := testUUID(t, 22)
	work := SplitReplayWork{OutboxID: testUUID(t, 23), TenantID: tenantID, EventID: eventID, Attempt: 1, Rev: 2}
	for _, tc := range []struct {
		name   string
		events map[string]SplitReplayEvent
		reason string
	}{
		{name: "missing event", events: map[string]SplitReplayEvent{}, reason: "not found"},
		{name: "wrong type", events: map[string]SplitReplayEvent{tenantID + ":" + eventID: func() SplitReplayEvent {
			ev := replayTestEvent(tenantID, eventID, testUUID(t, 24), SplitSourceRequirement, testUUID(t, 25), testUUID(t, 26))
			ev.Type = "split.other"
			return ev
		}()}, reason: "unexpected split outbox event type"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeSplitReplayStore{claims: []SplitReplayWork{work}, events: tc.events}
			w := NewSplitReplayWorker(store, nil, nil)
			if _, aerr := w.RunOnce(context.Background()); aerr != nil {
				t.Fatalf("RunOnce error: %+v", aerr)
			}
			if len(store.failCalls) != 1 || !store.failCalls[0].permanent || !strings.Contains(store.failCalls[0].reason, tc.reason) {
				t.Fatalf("fail calls = %+v", store.failCalls)
			}
		})
	}
}

func TestSplitReplayRetryEventEndpointAuthorizationAndState(t *testing.T) {
	eventID := testUUID(t, 3201)
	batchID := testUUID(t, 3202)
	store := &fakeSplitReplayStore{events: map[string]SplitReplayEvent{}}
	f := newSplitFixtureWith(t, func(deps *SplitDeps) { deps.Replay = store })
	ev := replayTestEvent(f.tenantA, eventID, batchID, SplitSourceRequirement, testUUID(t, 3203), f.memberA)
	ev.Scope = f.projAScope()
	ev.OutboxStatus = "dead"
	ev.OutboxAttempt = 4
	ev.OutboxRev = 8
	eventKey := f.tenantA + ":" + eventID
	store.events[eventKey] = ev

	// member can read sync state but lacks sync.retry until explicitly granted.
	denied := f.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", humanP(f.memberA), "{}", nil)
	assertError(t, denied, http.StatusForbidden, CodeDenied)
	if len(store.retryCalls) != 0 {
		t.Fatalf("denied request invoked retry: %v", store.retryCalls)
	}
	f.policies.Add(Policy{ID: testUUID(t, 3204), TenantID: f.tenantA, Scope: f.projAScope(), Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: f.memberA, Effect: EffectAllow})

	// Non-failed event is a conflict even for an authorized caller.
	evPending := ev
	evPending.OutboxStatus = "pending"
	store.events[eventKey] = evPending
	conflict := f.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", humanP(f.memberA), "{}", nil)
	assertError(t, conflict, http.StatusConflict, "EVENT_NOT_FAILED")

	// Failed event is requeued with the original event ID.
	store.events[eventKey] = ev
	f.audit.Reset()
	rec := f.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", humanP(f.memberA), "{}", nil)
	data := decodeSuccess(t, rec, http.StatusAccepted)
	item := data["data"].(map[string]any)
	if item["event_id"] != eventID || item["status"] != SplitReplayStatusQueued || len(item) != 2 {
		t.Fatalf("retry response data = %#v", item)
	}
	if len(store.retryCalls) != 1 || store.retryCalls[0] != f.memberA {
		t.Fatalf("retry actor calls = %v", store.retryCalls)
	}
	last := lastAudit(t, f.audit)
	if last.Action != string(PermSyncRetry) || last.Result != "success" || last.Metadata["operation"] != "split.event.retry" || last.Metadata["event_id"] != eventID || last.Metadata["reason"] != "manual_replay" {
		t.Fatalf("retry audit = %+v", last)
	}

	// Unknown and invalid event ids are hidden as 404.
	missing := f.do(http.MethodPost, APIPrefix+"/split/events/"+testUUID(t, 3205)+"/retry", humanP(f.memberA), "{}", nil)
	assertError(t, missing, http.StatusNotFound, CodeNotFound)
	invalid := f.do(http.MethodPost, APIPrefix+"/split/events/not-a-uuid/retry", humanP(f.memberA), "{}", nil)
	assertError(t, invalid, http.StatusNotFound, CodeNotFound)
	// Empty or malformed body is rejected before any state change.
	badBody := f.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", humanP(f.memberA), "{} extra", nil)
	if badBody.Code != http.StatusBadRequest {
		t.Fatalf("malformed body status = %d body=%s", badBody.Code, badBody.Body.String())
	}
}

func TestSplitReplayFailureFromEventFallsBackToStreamAndCreator(t *testing.T) {
	tenantID := testUUID(t, 51)
	eventID := testUUID(t, 52)
	batchID := testUUID(t, 53)
	userID := testUUID(t, 54)
	ev := SplitReplayEvent{
		EventID: eventID, TenantID: tenantID, Stream: "split:" + batchID,
		Scope: Scope{Kind: ScopeKindTenant, TenantID: tenantID}, CreatedBy: userID,
		Refs: map[string]any{}, Payload: map[string]any{},
	}
	now := time.Date(2026, 12, 31, 13, 0, 0, 0, time.UTC)
	work := SplitReplayWork{EventID: eventID, TenantID: tenantID, Attempt: 2, Scope: ev.Scope}
	f := splitReplayFailureFromEvent(work, ev, "reason", now)
	if f.BatchID != batchID || f.RecipientID != userID || f.Attempt != 2 || f.At != now || f.Reason != "reason" {
		t.Fatalf("failure fallback = %+v", f)
	}
}
