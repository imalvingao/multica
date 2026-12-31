package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

type splitReplayOutboxState struct {
	Status  string
	Attempt int
	Rev     int64
	NextAt  time.Time
	Lease   *time.Time
}

func splitReplaySeedConfirmation(t *testing.T, h *pgStoryHarness, scope Scope, batchID, sourceKind, sourceID, eventType string, at time.Time) (string, string) {
	t.Helper()
	eventID := uuid.NewString()
	actor, _ := json.Marshal(map[string]any{"type": "user", "id": h.memberA})
	refs, _ := json.Marshal(map[string]any{
		"batch_id": batchID, "source_kind": sourceKind, "source_id": sourceID,
		"baseline_id": uuid.NewString(), "tree_hash": "tree", "snapshot_hash": "snapshot",
	})
	payload, _ := json.Marshal(map[string]any{
		"batch_id": batchID, "confirmed_by": h.memberA, "result": []any{}, "run_ids": []any{},
	})
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.event (
		id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		stream, seq, type, actor, source, refs, at, payload
	) VALUES ($1::uuid, $2::uuid, $3::text, $4::uuid, $5::uuid, $6::uuid, 1,
		$7::uuid, $7::uuid, $8, $8, $9::text, 1, $10::text, $11::jsonb, 'split', $12::jsonb, $8, $13::jsonb)`,
		eventID, scope.TenantID, string(scope.Kind), nullableScopeUUID(scope.WorkspaceID), nullableScopeUUID(scope.ProjectID), scope.ScopeKey(),
		h.memberA, at.UTC(), "split:"+batchID, eventType, actor, refs, payload); err != nil {
		t.Fatalf("seed split event: %v", err)
	}
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.outbox (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at,
		event_id, destination, attempt, next_at, lease, status
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7, $7, $8::uuid, $9::text, 0, $7, NULL, 'pending')`,
		scope.TenantID, string(scope.Kind), nullableScopeUUID(scope.WorkspaceID), nullableScopeUUID(scope.ProjectID), scope.ScopeKey(),
		h.memberA, at.UTC(), eventID, SplitReplayConsumer); err != nil {
		t.Fatalf("seed split outbox: %v", err)
	}
	return eventID, batchID
}

func splitReplayInstallInboxFailureTrigger(t *testing.T, h *pgStoryHarness, eventID string) func() {
	t.Helper()
	suffix := strings.ReplaceAll(eventID, "-", "")
	fn := "split_replay_test_fail_inbox_" + suffix
	trg := "split_replay_test_fail_inbox_" + suffix
	if _, err := h.pool.Exec(h.ctx, `CREATE FUNCTION `+fn+`() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.tenant_id = '`+h.tenantA+`'::uuid AND NEW.consumer = '`+SplitReplayConsumer+`' AND NEW.event_id = '`+eventID+`'::uuid THEN
    RAISE EXCEPTION 'injected split replay inbox failure';
  END IF;
  RETURN NEW;
END $$`); err != nil {
		t.Fatalf("create inbox failure trigger function: %v", err)
	}
	if _, err := h.pool.Exec(h.ctx, `CREATE TRIGGER `+trg+` BEFORE INSERT ON collab.inbox_event FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatalf("create inbox failure trigger: %v", err)
	}
	removed := false
	remove := func() {
		if removed {
			return
		}
		removed = true
		if _, err := h.pool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+trg+` ON collab.inbox_event`); err != nil {
			t.Errorf("drop inbox failure trigger: %v", err)
		}
		if _, err := h.pool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`); err != nil {
			t.Errorf("drop inbox failure trigger function: %v", err)
		}
	}
	t.Cleanup(remove)
	return remove
}

func splitReplayLoadOutbox(t *testing.T, h *pgStoryHarness, eventID string) splitReplayOutboxState {
	t.Helper()
	var (
		st     splitReplayOutboxState
		nextAt time.Time
		lease  pgtype.Timestamptz
	)
	if err := h.pool.QueryRow(h.ctx, `SELECT status, attempt, rev, next_at, lease FROM collab.outbox
		WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3`,
		h.tenantA, eventID, SplitReplayConsumer).Scan(&st.Status, &st.Attempt, &st.Rev, &nextAt, &lease); err != nil {
		t.Fatalf("load split outbox: %v", err)
	}
	st.NextAt = nextAt.UTC()
	if lease.Valid {
		v := lease.Time.UTC()
		st.Lease = &v
	}
	return st
}

func TestPGSplitReplayRetryScheduleDeadAndManualReplayIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	base := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	batchID := uuid.NewString()
	sourceID := uuid.NewString()
	eventID, _ := splitReplaySeedConfirmation(t, h, scope, batchID, SplitSourceRequirement, sourceID, SplitReplayEventConfirmed, base)
	store := NewPGSplitReplayStore(h.pool, h.pool)

	now := base
	var failures []SplitReplayFailure
	w := NewSplitReplayWorker(store, nil, func() time.Time { return now })
	w.TenantID = h.tenantA
	removeInboxTrigger := splitReplayInstallInboxFailureTrigger(t, h, eventID)
	w.NotifyFailure = func(_ context.Context, f SplitReplayFailure) error {
		failures = append(failures, f)
		return nil
	}

	// Attempt 1 fails and schedules a +1s retry.
	did, aerr := w.RunOnce(h.ctx)
	if aerr != nil || !did {
		t.Fatalf("attempt 1 RunOnce did=%v err=%+v", did, aerr)
	}
	st := splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "pending" || st.Attempt != 1 || !st.NextAt.Equal(base.Add(time.Second)) || st.Lease != nil {
		t.Fatalf("after attempt 1 outbox = %+v", st)
	}
	// Before the due time no claim happens.
	now = base.Add(999 * time.Millisecond)
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || did {
		t.Fatalf("not-due RunOnce did=%v err=%+v", did, aerr)
	}
	// Attempt 2 fails and schedules a +5s retry.
	now = base.Add(time.Second)
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("attempt 2 RunOnce did=%v err=%+v", did, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "pending" || st.Attempt != 2 || !st.NextAt.Equal(now.Add(5*time.Second)) {
		t.Fatalf("after attempt 2 outbox = %+v", st)
	}
	// Attempt 3 fails and schedules a +20s retry.
	now = now.Add(5 * time.Second)
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("attempt 3 RunOnce did=%v err=%+v", did, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "pending" || st.Attempt != 3 || !st.NextAt.Equal(now.Add(20*time.Second)) {
		t.Fatalf("after attempt 3 outbox = %+v", st)
	}
	// Attempt 4 exhausts the budget, marks dead and notifies exactly once.
	now = now.Add(20 * time.Second)
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("attempt 4 RunOnce did=%v err=%+v", did, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "dead" || st.Attempt != SplitReplayMaxAttempts || st.Lease != nil {
		t.Fatalf("after attempt 4 outbox = %+v", st)
	}
	if len(failures) != 0 {
		t.Fatalf("failure notifications immediately after dead = %d, want 0 before notice delivery", len(failures))
	}
	// The durable notification intent committed with the dead transition is
	// claimed and delivered by the next worker pass.
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("notice RunOnce did=%v err=%+v", did, aerr)
	}
	if len(failures) != 1 {
		t.Fatalf("failure notifications = %d, want 1", len(failures))
	}
	f := failures[0]
	if f.EventID != eventID || f.BatchID != batchID || f.SourceKind != SplitSourceRequirement || f.SourceID != sourceID || f.RecipientID != h.memberA || f.Attempt != SplitReplayMaxAttempts || f.Round != 9 || !f.Retryable || !strings.Contains(f.Reason, "mark split event sent") {
		t.Fatalf("failure notification = %+v", f)
	}
	var eventCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2`, h.tenantA, "split:"+batchID).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Fatalf("event count before replay = %d err=%v", eventCount, err)
	}

	// Register the retry route on the real router and require sync.retry.
	splitSvc := RegisterSplitRoutes(h.rt, SplitDeps{Replay: store})
	splitSvc.Now = func() time.Time { return now }
	h.policies.Add(Policy{ID: uuid.NewString(), TenantID: h.tenantA, Scope: scope, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny})
	denied := h.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", h.leadA, "{}", nil)
	assertError(t, denied, http.StatusForbidden, CodeDenied)
	h.policies.Add(Policy{ID: uuid.NewString(), TenantID: h.tenantA, Scope: scope, Action: PermSyncRetry, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow})
	h.audit.Reset()
	retryRec := h.do(http.MethodPost, APIPrefix+"/split/events/"+eventID+"/retry", h.memberA, "{}", nil)
	retryBody := decodeSuccess(t, retryRec, http.StatusAccepted)
	retryData := retryBody["data"].(map[string]any)
	if retryData["event_id"] != eventID || retryData["status"] != SplitReplayStatusQueued || len(retryData) != 2 {
		t.Fatalf("retry response = %#v", retryData)
	}
	last := lastAudit(t, h.audit)
	if last.Action != string(PermSyncRetry) || last.Result != "success" || last.Metadata["operation"] != "split.event.retry" || last.Metadata["event_id"] != eventID {
		t.Fatalf("retry audit = %+v", last)
	}
	st = splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "pending" || st.Attempt != 0 || st.Rev != 10 || st.Lease != nil || !st.NextAt.Equal(now) {
		t.Fatalf("after manual retry outbox = %+v", st)
	}
	// Manual replay must not create events or objects.
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2`, h.tenantA, "split:"+batchID).Scan(&eventCount); err != nil || eventCount != 1 {
		t.Fatalf("event count after replay = %d err=%v", eventCount, err)
	}

	// Restart the consumer: the requeued original event is delivered once.
	removeInboxTrigger()
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("replay delivery RunOnce did=%v err=%+v", did, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "sent" || st.Attempt != 1 || st.Lease != nil {
		t.Fatalf("after replay delivery outbox = %+v", st)
	}
	var inbox int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid`,
		h.tenantA, SplitReplayConsumer, eventID).Scan(&inbox); err != nil || inbox != 1 {
		t.Fatalf("inbox_event rows = %d err=%v", inbox, err)
	}
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || did {
		t.Fatalf("second delivery RunOnce did=%v err=%+v", did, aerr)
	}
}

func TestPGSplitReplayLeaseTakeoverAndEventIDDedupIntegration(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	base := time.Date(2026, 12, 31, 11, 0, 0, 0, time.UTC)
	store := NewPGSplitReplayStore(h.pool, h.pool)

	batchA := uuid.NewString()
	eventA, _ := splitReplaySeedConfirmation(t, h, scope, batchA, SplitSourceRequirement, uuid.NewString(), SplitReplayEventConfirmed, base)
	workA, claimed, aerr := store.ClaimSplitReplay(h.ctx, base, 30*time.Second, scope.TenantID)
	if aerr != nil || !claimed {
		t.Fatalf("claim A claimed=%v err=%+v", claimed, aerr)
	}
	if workA.EventID != eventA || workA.Attempt != 1 || workA.Rev != 2 {
		t.Fatalf("work A = %+v", workA)
	}
	st := splitReplayLoadOutbox(t, h, eventA)
	if st.Status != "leased" || st.Attempt != 1 || st.Rev != 2 || st.Lease == nil || !st.Lease.Equal(base.Add(30*time.Second)) {
		t.Fatalf("leased outbox = %+v", st)
	}
	// Before lease expiry there is no takeover candidate.
	if _, ok, aerr := store.ClaimSplitReplay(h.ctx, base.Add(29*time.Second), 30*time.Second, scope.TenantID); aerr != nil || ok {
		t.Fatalf("claim before expiry ok=%v err=%+v", ok, aerr)
	}
	// At expiry a new worker takes over with a higher fencing revision.
	takeoverAt := base.Add(30 * time.Second)
	workB, claimed, aerr := store.ClaimSplitReplay(h.ctx, takeoverAt, 30*time.Second, scope.TenantID)
	if aerr != nil || !claimed {
		t.Fatalf("takeover claim claimed=%v err=%+v", claimed, aerr)
	}
	if workB.EventID != eventA || workB.Attempt != 2 || workB.Rev != 3 {
		t.Fatalf("work B = %+v", workB)
	}
	// The stale holder cannot send or reschedule the row.
	if applied, _, aerr := store.MarkSplitReplaySent(h.ctx, workA, takeoverAt); aerr != nil || applied {
		t.Fatalf("stale MarkSent applied=%v err=%+v", applied, aerr)
	}
	if applied, dead, aerr := store.FailSplitReplay(h.ctx, workA, takeoverAt, SplitReplayFailure{EventID: eventA, TenantID: scope.TenantID, Attempt: workA.Attempt, Reason: "stale"}, false); aerr != nil || applied || dead {
		t.Fatalf("stale Fail applied=%v dead=%v err=%+v", applied, dead, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventA)
	if st.Status != "leased" || st.Attempt != 2 || st.Rev != 3 || st.Lease == nil || !st.Lease.Equal(takeoverAt.Add(30*time.Second)) {
		t.Fatalf("after stale attempts outbox = %+v", st)
	}
	// The new holder acknowledges delivery once.
	applied, duplicate, aerr := store.MarkSplitReplaySent(h.ctx, workB, takeoverAt)
	if aerr != nil || !applied || duplicate {
		t.Fatalf("work B MarkSent applied=%v duplicate=%v err=%+v", applied, duplicate, aerr)
	}
	st = splitReplayLoadOutbox(t, h, eventA)
	if st.Status != "sent" || st.Lease != nil {
		t.Fatalf("after work B sent outbox = %+v", st)
	}
	var inbox int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid`,
		h.tenantA, SplitReplayConsumer, eventA).Scan(&inbox); err != nil || inbox != 1 {
		t.Fatalf("inbox rows after takeover = %d err=%v", inbox, err)
	}

	// A duplicate delivery for the same event ID is acknowledged without a second marker.
	batchB := uuid.NewString()
	eventB, _ := splitReplaySeedConfirmation(t, h, scope, batchB, SplitSourceRequirement, uuid.NewString(), SplitReplayEventConfirmed, base)
	if _, err := h.pool.Exec(h.ctx, `INSERT INTO collab.inbox_event (
		tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
		created_by, updated_by, created_at, updated_at, consumer, event_id
	) VALUES ($1::uuid, $2::text, $3::uuid, $4::uuid, $5::uuid, 1,
		$6::uuid, $6::uuid, $7, $7, $8::text, $9::uuid)`,
		scope.TenantID, string(scope.Kind), nullableScopeUUID(scope.WorkspaceID), nullableScopeUUID(scope.ProjectID), scope.ScopeKey(),
		h.memberA, base, SplitReplayConsumer, eventB); err != nil {
		t.Fatalf("seed duplicate inbox event: %v", err)
	}
	workB2, claimed, aerr := store.ClaimSplitReplay(h.ctx, base.Add(2*time.Minute), 30*time.Second, scope.TenantID)
	if aerr != nil || !claimed || workB2.EventID != eventB {
		t.Fatalf("claim duplicate claimed=%v work=%+v err=%+v", claimed, workB2, aerr)
	}
	applied, duplicate, aerr = store.MarkSplitReplaySent(h.ctx, workB2, base.Add(2*time.Minute))
	if aerr != nil || !applied || !duplicate {
		t.Fatalf("duplicate MarkSent applied=%v duplicate=%v err=%+v", applied, duplicate, aerr)
	}
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid`,
		h.tenantA, SplitReplayConsumer, eventB).Scan(&inbox); err != nil || inbox != 1 {
		t.Fatalf("duplicate inbox rows = %d err=%v", inbox, err)
	}
	if st := splitReplayLoadOutbox(t, h, eventB); st.Status != "sent" {
		t.Fatalf("duplicate outbox status = %+v", st)
	}
}

type splitReplayLoadFaultStore struct {
	*PGSplitReplayStore
	loadErr error
}

func (s *splitReplayLoadFaultStore) LoadSplitReplayEvent(ctx context.Context, tenantID, eventID string) (SplitReplayEvent, bool, *Error) {
	if s.loadErr != nil {
		return SplitReplayEvent{}, false, ErrInternal()
	}
	return s.PGSplitReplayStore.LoadSplitReplayEvent(ctx, tenantID, eventID)
}

type splitReplayResponseLossStore struct {
	*PGSplitReplayStore
	loseMarkResponse bool
}

func (s *splitReplayResponseLossStore) MarkSplitReplaySent(ctx context.Context, work SplitReplayWork, now time.Time) (bool, bool, *Error) {
	applied, duplicate, aerr := s.PGSplitReplayStore.MarkSplitReplaySent(ctx, work, now)
	if aerr == nil && s.loseMarkResponse {
		return false, false, ErrInternal()
	}
	return applied, duplicate, aerr
}

func splitReplayLoadNoticeRows(t *testing.T, h *pgStoryHarness, eventID string) []splitReplayOutboxState {
	t.Helper()
	rows, err := h.pool.Query(h.ctx, `SELECT status, attempt, rev, next_at FROM collab.outbox
		WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3
		ORDER BY destination`, h.tenantA, eventID, SplitReplayFailureNoticePrefix+"%")
	if err != nil {
		t.Fatalf("load failure notice rows: %v", err)
	}
	defer rows.Close()
	var out []splitReplayOutboxState
	for rows.Next() {
		var st splitReplayOutboxState
		var nextAt time.Time
		if err := rows.Scan(&st.Status, &st.Attempt, &st.Rev, &nextAt); err != nil {
			t.Fatalf("scan failure notice row: %v", err)
		}
		st.NextAt = nextAt.UTC()
		out = append(out, st)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate failure notice rows: %v", err)
	}
	return out
}

func TestPGSplitReplayLoadFailureConsumesBudgetAndDeliversDurableNotice(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	base := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	batchID := uuid.NewString()
	sourceID := uuid.NewString()
	eventID, _ := splitReplaySeedConfirmation(t, h, scope, batchID, SplitSourceRequirement, sourceID, SplitReplayEventConfirmed, base)
	baseStore := NewPGSplitReplayStore(h.pool, h.pool)
	store := &splitReplayLoadFaultStore{PGSplitReplayStore: baseStore, loadErr: errors.New("read unavailable")}
	now := base
	var failures []SplitReplayFailure
	w := NewSplitReplayWorker(store, nil, func() time.Time { return now })
	w.TenantID = h.tenantA
	w.NotifyFailure = func(_ context.Context, f SplitReplayFailure) error {
		failures = append(failures, f)
		return nil
	}

	for i, delay := range []time.Duration{time.Second, 5 * time.Second, 20 * time.Second} {
		if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
			t.Fatalf("attempt %d RunOnce did=%v err=%+v", i+1, did, aerr)
		}
		st := splitReplayLoadOutbox(t, h, eventID)
		if st.Status != "pending" || st.Attempt != i+1 || !st.NextAt.Equal(now.Add(delay)) || st.Lease != nil {
			t.Fatalf("after load failure %d outbox = %+v", i+1, st)
		}
		now = now.Add(delay)
	}
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("attempt 4 RunOnce did=%v err=%+v", did, aerr)
	}
	st := splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "dead" || st.Attempt != SplitReplayMaxAttempts || st.Lease != nil {
		t.Fatalf("after exhausted load failures outbox = %+v", st)
	}
	if len(failures) != 0 {
		t.Fatalf("notifications before durable notice delivery = %d", len(failures))
	}
	notices := splitReplayLoadNoticeRows(t, h, eventID)
	if len(notices) != 1 || notices[0].Status != "pending" {
		t.Fatalf("failure notice outbox rows = %+v", notices)
	}
	// Recover reads; the pending durable notice is delivered once and replay
	// stays stopped because the delivery row is dead.
	store.loadErr = nil
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("notice delivery RunOnce did=%v err=%+v", did, aerr)
	}
	if len(failures) != 1 {
		t.Fatalf("failure notifications = %d, want 1", len(failures))
	}
	f := failures[0]
	if f.EventID != eventID || f.BatchID != batchID || f.SourceKind != SplitSourceRequirement || f.SourceID != sourceID || f.RecipientID != h.memberA || f.Attempt != SplitReplayMaxAttempts || f.Round != 9 || !f.Retryable || !strings.Contains(f.Reason, "load split event") {
		t.Fatalf("failure notification = %+v", f)
	}
	notices = splitReplayLoadNoticeRows(t, h, eventID)
	if len(notices) != 1 || notices[0].Status != "sent" || notices[0].Lease != nil {
		t.Fatalf("failure notice outbox rows after delivery = %+v", notices)
	}
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || did {
		t.Fatalf("post-notification RunOnce did=%v err=%+v", did, aerr)
	}
}

func TestPGSplitReplayLostMarkResponseReconcilesSentWithoutFailure(t *testing.T) {
	h := newPGStoryHarness(t)
	scope := h.proj1Scope()
	base := time.Date(2026, 12, 31, 12, 30, 0, 0, time.UTC)
	batchID := uuid.NewString()
	eventID, _ := splitReplaySeedConfirmation(t, h, scope, batchID, SplitSourceRequirement, uuid.NewString(), SplitReplayEventConfirmed, base)
	baseStore := NewPGSplitReplayStore(h.pool, h.pool)
	store := &splitReplayResponseLossStore{PGSplitReplayStore: baseStore, loseMarkResponse: true}
	now := base
	var failures []SplitReplayFailure
	w := NewSplitReplayWorker(store, nil, func() time.Time { return now })
	w.TenantID = h.tenantA
	w.NotifyFailure = func(_ context.Context, f SplitReplayFailure) error {
		failures = append(failures, f)
		return nil
	}
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || !did {
		t.Fatalf("lost-response RunOnce did=%v err=%+v", did, aerr)
	}
	st := splitReplayLoadOutbox(t, h, eventID)
	if st.Status != "sent" || st.Attempt != 1 || st.Lease != nil {
		t.Fatalf("outbox after lost response = %+v", st)
	}
	var inbox int
	if err := h.pool.QueryRow(h.ctx, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid`,
		h.tenantA, SplitReplayConsumer, eventID).Scan(&inbox); err != nil || inbox != 1 {
		t.Fatalf("inbox rows after lost response = %d err=%v", inbox, err)
	}
	if len(failures) != 0 {
		t.Fatalf("false failure notifications = %+v", failures)
	}
	if notices := splitReplayLoadNoticeRows(t, h, eventID); len(notices) != 0 {
		t.Fatalf("unexpected durable failure notices = %+v", notices)
	}
	if did, aerr := w.RunOnce(h.ctx); aerr != nil || did {
		t.Fatalf("second RunOnce did=%v err=%+v", did, aerr)
	}
}
