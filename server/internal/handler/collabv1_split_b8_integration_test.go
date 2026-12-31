package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func splitB8Node(localID, parentID, kind, title, actor string) collabv1.SplitNode {
	var parent *string
	if parentID != "" {
		p := parentID
		parent = &p
	}
	return collabv1.SplitNode{
		LocalID: localID, ParentLocalID: parent, Kind: kind, Reason: "B8 replay real route test",
		Fields: collabv1.SplitNodeFields{
			Title:       title,
			Description: "Description for " + title,
			Criteria:    []string{"Criterion for " + localID},
			Priority:    "high",
			Owner:       &collabv1.SplitOwner{Type: collabv1.SplitOwnerTypeUser, ID: actor},
			Followers:   []string{actor},
		},
	}
}

func installSplitB8InboxFailureTrigger(t *testing.T, tenantID, consumer, eventID string) func() {
	t.Helper()
	ctx := context.Background()
	suffix := strings.ReplaceAll(eventID, "-", "")
	fn := "split_b8_test_fail_inbox_" + suffix
	trg := "split_b8_test_fail_inbox_" + suffix
	query := `CREATE FUNCTION ` + fn + `() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF NEW.tenant_id = '` + tenantID + `'::uuid AND NEW.consumer = '` + consumer + `' AND NEW.event_id = '` + eventID + `'::uuid THEN
    RAISE EXCEPTION 'injected split replay inbox failure';
  END IF;
  RETURN NEW;
END $$`
	if _, err := testPool.Exec(ctx, query); err != nil {
		t.Fatalf("create split B8 inbox trigger function: %v", err)
	}
	if _, err := testPool.Exec(ctx, `CREATE TRIGGER `+trg+` BEFORE INSERT ON collab.inbox_event FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatalf("create split B8 inbox trigger: %v", err)
	}
	removed := false
	remove := func() {
		if removed {
			return
		}
		removed = true
		_, _ = testPool.Exec(context.Background(), `DROP TRIGGER IF EXISTS `+trg+` ON collab.inbox_event`)
		_, _ = testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`)
	}
	t.Cleanup(remove)
	return remove
}

func TestCollabSplitB8ConfirmOutboxReplayNoticeAndRecovery(t *testing.T) {
	env := newCollabStoryIntegrationEnv(t, nil)
	env.makeSplitEligible(t)
	env.cleanupSplitRows(t)
	t.Cleanup(func() {
		ctx := context.Background()
		for _, query := range []string{
			`DELETE FROM collab.notice WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.inbox_event WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.outbox WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.event WHERE tenant_id = $1::uuid`,
		} {
			_, _ = testPool.Exec(ctx, query, env.tenantID)
		}
	})
	ctx := context.Background()

	// Drive a real split.v1 confirm so the split.confirmed event and its
	// split.confirm outbox row commit atomically with the created targets.
	optionsRec := env.request(http.MethodGet, "/split/options?kind=requirement&id="+env.requirementID, nil, nil)
	options := decodeCollabAs[collabv1.SplitOptionsResponse](t, optionsRec, http.StatusOK)
	if !options.Allowed || len(options.Blockers) != 0 {
		t.Fatalf("requirement options blockers = %+v, want eligible", options.Blockers)
	}
	steps := []collabv1.SplitStep{{Kind: collabv1.SplitKindEpic}, {Kind: collabv1.SplitKindStory}}
	createBody := map[string]any{
		"source":        map[string]any{"kind": collabv1.SplitSourceRequirement, "id": env.requirementID, "rev": options.SourceRev},
		"snapshot_hash": options.SnapshotHash,
		"steps":         steps,
	}
	createRec := env.request(http.MethodPost, "/split/batches", createBody, collabSplitRequestHeaders(uuid.NewString(), ""))
	batch := decodeCollabAs[collabv1.SplitBatch](t, createRec, http.StatusCreated)
	nodes := []collabv1.SplitNode{
		splitB8Node("e1", "", collabv1.SplitKindEpic, "B8 replay epic", testUserID),
		splitB8Node("s1", "e1", collabv1.SplitKindStory, "B8 replay story", testUserID),
	}
	treeRec := env.request(http.MethodPut, "/split/batches/"+batch.ID+"/tree", map[string]any{"nodes": nodes, "steps": steps}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(batch.Rev, 10)))
	review := decodeCollabAs[collabv1.SplitBatch](t, treeRec, http.StatusOK)
	if len(review.Violations) != 0 {
		t.Fatalf("tree violations = %+v", review.Violations)
	}
	confirmRec := env.request(http.MethodPost, "/split/batches/"+batch.ID+"/confirm", map[string]any{
		"tree_hash": review.TreeHash, "snapshot_hash": review.SnapshotHash,
	}, collabSplitRequestHeaders(uuid.NewString(), strconv.FormatInt(review.Rev, 10)))
	committed := decodeCollabAs[collabv1.SplitBatch](t, confirmRec, http.StatusOK)
	if committed.Status != collabv1.SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("committed batch = %+v", committed)
	}

	var eventID string
	if err := testPool.QueryRow(ctx, `SELECT id::text FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2 AND type = 'split.confirmed'`,
		env.tenantID, "split:"+batch.ID).Scan(&eventID); err != nil {
		t.Fatalf("load split.confirmed event: %v", err)
	}
	originCount := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, batch.ID)
	epicCount := env.count(`SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID)
	storyCount := env.count(`SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID)
	eventCountBefore := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, env.tenantID)
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3 AND status = 'pending'`,
		env.tenantID, eventID, collabv1.SplitReplayConsumer); got != 1 {
		t.Fatalf("pending split.confirm outbox = %d, want 1", got)
	}
	// The outbox row is still pending while no consumer runs: a stopped
	// consumer leaves durable work that resumes after restart.
	worker := env.h.CollabSplitReplayWorker
	if worker == nil {
		t.Fatal("CollabSplitReplayWorker is not wired")
	}
	worker.TenantID = env.tenantID
	realNotify := worker.NotifyFailure
	if realNotify == nil {
		t.Fatal("CollabSplitReplayWorker.NotifyFailure is not wired")
	}
	// Inject a confirmation transaction failure scoped to this event so the
	// worker observes a real MarkSplitReplaySent error, not a test hook.
	removeInboxTrigger := installSplitB8InboxFailureTrigger(t, env.tenantID, collabv1.SplitReplayConsumer, eventID)

	runFailedAttempts := func(w *collabv1.SplitReplayWorker) {
		t.Helper()
		for attempt := 1; attempt <= collabv1.SplitReplayMaxAttempts; attempt++ {
			if _, err := testPool.Exec(ctx, `UPDATE collab.outbox SET next_at = now() - interval '1 second' WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3`,
				env.tenantID, eventID, collabv1.SplitReplayConsumer); err != nil {
				t.Fatalf("force outbox due for attempt %d: %v", attempt, err)
			}
			did, aerr := w.RunOnce(ctx)
			if aerr != nil {
				t.Fatalf("worker RunOnce attempt %d: %+v", attempt, aerr)
			}
			if !did {
				t.Fatalf("worker RunOnce attempt %d did=false, want claimed", attempt)
			}
			if attempt < collabv1.SplitReplayMaxAttempts {
				var status string
				var attemptSeen int
				var nextAt time.Time
				if err := testPool.QueryRow(ctx, `SELECT status, attempt, next_at FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3`,
					env.tenantID, eventID, collabv1.SplitReplayConsumer).Scan(&status, &attemptSeen, &nextAt); err != nil {
					t.Fatalf("load outbox after attempt %d: %v", attempt, err)
				}
				wantDelay := collabv1.SplitReplayRetryDelay(attempt)
				delta := time.Until(nextAt)
				if status != "pending" || attemptSeen != attempt || delta < wantDelay-time.Second || delta > wantDelay+2*time.Second {
					t.Fatalf("outbox after attempt %d = status=%s attempt=%d next_in=%s want delay %s", attempt, status, attemptSeen, delta, wantDelay)
				}
			}
		}
	}

	// First failure round: four real confirmation transaction errors schedule
	// 1s, 5s, 20s retries and then mark the outbox dead with a durable notice.
	runFailedAttempts(worker)
	var outboxStatus string
	var outboxAttempt int
	if err := testPool.QueryRow(ctx, `SELECT status, attempt FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3`,
		env.tenantID, eventID, collabv1.SplitReplayConsumer).Scan(&outboxStatus, &outboxAttempt); err != nil {
		t.Fatalf("load dead outbox: %v", err)
	}
	if outboxStatus != "dead" || outboxAttempt != collabv1.SplitReplayMaxAttempts {
		t.Fatalf("outbox after retries = status=%s attempt=%d", outboxStatus, outboxAttempt)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2`, env.tenantID, batch.ID); got != 0 {
		t.Fatalf("sync.failed before notice delivery = %d, want 0", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3 AND status = 'pending'`,
		env.tenantID, eventID, collabv1.SplitReplayFailureNoticePrefix+"%"); got != 1 {
		t.Fatalf("durable failure notice outbox rows = %d, want 1", got)
	}

	// Simulate the first notification attempt failing before reaching trace;
	// the durable notice stays pending for retry instead of being dropped.
	firstNotifyAttempts := 0
	worker.NotifyFailure = func(ctx context.Context, failure collabv1.SplitReplayFailure) error {
		firstNotifyAttempts++
		return errors.New("injected first notification failure")
	}
	if did, aerr := worker.RunOnce(ctx); aerr != nil || !did {
		t.Fatalf("first notice delivery RunOnce did=%v err=%+v", did, aerr)
	}
	if firstNotifyAttempts != 1 {
		t.Fatalf("first notify attempts = %d, want 1", firstNotifyAttempts)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2`, env.tenantID, batch.ID); got != 0 {
		t.Fatalf("sync.failed after failed notice delivery = %d, want 0", got)
	}
	if _, err := testPool.Exec(ctx, `UPDATE collab.outbox SET next_at = now() - interval '1 second' WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3`,
		env.tenantID, eventID, collabv1.SplitReplayFailureNoticePrefix+"%"); err != nil {
		t.Fatalf("force failure notice due: %v", err)
	}

	// Restart after dead with a fresh worker/store. The first notification
	// commits the failure event and notice but loses its response; the next
	// restart retries the same durable intent and must not duplicate either.
	responseLoss := true
	lostNotify := func(ctx context.Context, failure collabv1.SplitReplayFailure) error {
		if err := realNotify(ctx, failure); err != nil {
			return err
		}
		if responseLoss {
			responseLoss = false
			return errors.New("injected notification response loss")
		}
		return nil
	}
	restarted := collabv1.NewSplitReplayWorker(collabv1.NewPGSplitReplayStore(env.h.DB, env.h.TxStarter), nil, nil)
	restarted.TenantID = env.tenantID
	restarted.NotifyFailure = lostNotify
	if did, aerr := restarted.RunOnce(ctx); aerr != nil || !did {
		t.Fatalf("restarted lost-response notice RunOnce did=%v err=%+v", did, aerr)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2`, env.tenantID, batch.ID); got != 1 {
		t.Fatalf("sync.failed after lost notice response = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3 AND status = 'pending'`,
		env.tenantID, eventID, collabv1.SplitReplayFailureNoticePrefix+"%"); got != 1 {
		t.Fatalf("pending failure notice after response loss = %d, want 1", got)
	}
	if _, err := testPool.Exec(ctx, `UPDATE collab.outbox SET next_at = now() - interval '1 second' WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3`,
		env.tenantID, eventID, collabv1.SplitReplayFailureNoticePrefix+"%"); err != nil {
		t.Fatalf("force failure notice due after response loss: %v", err)
	}
	restartedAgain := collabv1.NewSplitReplayWorker(collabv1.NewPGSplitReplayStore(env.h.DB, env.h.TxStarter), nil, nil)
	restartedAgain.TenantID = env.tenantID
	restartedAgain.NotifyFailure = realNotify
	if did, aerr := restartedAgain.RunOnce(ctx); aerr != nil || !did {
		t.Fatalf("restarted retry notice RunOnce did=%v err=%+v", did, aerr)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2`, env.tenantID, batch.ID); got != 1 {
		t.Fatalf("sync.failed after notice retry = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination LIKE $3 AND status = 'sent'`,
		env.tenantID, eventID, collabv1.SplitReplayFailureNoticePrefix+"%"); got != 1 {
		t.Fatalf("sent failure notice outbox rows = %d, want 1", got)
	}

	// Failure is queryable through the trace event API and creates exactly one
	// notice for the confirming user.
	var failureEventID, failurePayload string
	if err := testPool.QueryRow(ctx, `SELECT id::text, payload::text FROM collab.event
		WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2 ORDER BY at DESC LIMIT 1`,
		env.tenantID, batch.ID).Scan(&failureEventID, &failurePayload); err != nil {
		t.Fatalf("load split failure event: %v", err)
	}
	var failure map[string]any
	if err := json.Unmarshal([]byte(failurePayload), &failure); err != nil {
		t.Fatalf("decode failure payload: %v", err)
	}
	if failure["failure_kind"] != "sync_failed" || failure["batch_id"] != batch.ID || failure["event_id"] != eventID || failure["confirmed_by"] != testUserID || failure["retryable"] != true {
		t.Fatalf("failure payload = %+v", failure)
	}
	if got := env.count(`SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND user_id = $3::uuid`,
		env.tenantID, failureEventID, testUserID); got != 1 {
		t.Fatalf("failure notice rows = %d, want 1", got)
	}
	eventsRec := env.request(http.MethodGet, "/events?type=sync.failed&entity=split_batch:"+batch.ID, nil, map[string]string{"X-Tenant-ID": env.tenantID})
	if eventsRec.Code != http.StatusOK {
		t.Fatalf("GET /events failed status=%d body=%s", eventsRec.Code, eventsRec.Body.String())
	}
	var eventsEnvelope struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(eventsRec.Body.Bytes(), &eventsEnvelope); err != nil {
		t.Fatalf("decode events list: %v body=%s", err, eventsRec.Body.String())
	}
	foundFailure := false
	for _, item := range eventsEnvelope.Items {
		if item["event_id"] == failureEventID {
			foundFailure = true
			break
		}
	}
	if !foundFailure {
		t.Fatalf("GET /events missing failure event %s in %s", failureEventID, eventsRec.Body.String())
	}

	// Manual retry requires the failed state and returns the original event id.
	retryHeaders := map[string]string{"Content-Type": "application/json"}
	retryRec := env.request(http.MethodPost, "/split/events/"+eventID+"/retry", map[string]any{}, retryHeaders)
	if retryRec.Code != http.StatusAccepted {
		t.Fatalf("POST retry status=%d body=%s", retryRec.Code, retryRec.Body.String())
	}
	var retryEnvelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(retryRec.Body.Bytes(), &retryEnvelope); err != nil {
		t.Fatalf("decode retry response: %v", err)
	}
	if retryEnvelope.Data["event_id"] != eventID || retryEnvelope.Data["status"] != collabv1.SplitReplayStatusQueued || len(retryEnvelope.Data) != 2 {
		t.Fatalf("retry response data = %+v", retryEnvelope.Data)
	}
	if got := env.count(`SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3 AND status = 'pending' AND attempt = 0`,
		env.tenantID, eventID, collabv1.SplitReplayConsumer); got != 1 {
		t.Fatalf("manual retry requeued outbox rows = %d, want 1", got)
	}

	// Second failure round is a distinct round: it gets its own failure event
	// and notice while the same round stays deduplicated.
	restartedAgain.NotifyFailure = realNotify
	runFailedAttempts(restartedAgain)
	if did, aerr := restartedAgain.RunOnce(ctx); aerr != nil || !did {
		t.Fatalf("second round notice RunOnce did=%v err=%+v", did, aerr)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $2`, env.tenantID, batch.ID); got != 2 {
		t.Fatalf("sync.failed after second failure round = %d, want 2", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND user_id = $2::uuid AND event_id IN (SELECT id FROM collab.event WHERE tenant_id = $1::uuid AND type = 'sync.failed' AND payload->>'batch_id' = $3)`,
		env.tenantID, testUserID, batch.ID); got != 2 {
		t.Fatalf("failure notice rows after second round = %d, want 2", got)
	}

	// Requeue again and recover the consumer: the original event is delivered
	// once and no object or event is recreated by replay.
	retryRec = env.request(http.MethodPost, "/split/events/"+eventID+"/retry", map[string]any{}, retryHeaders)
	if retryRec.Code != http.StatusAccepted {
		t.Fatalf("second POST retry status=%d body=%s", retryRec.Code, retryRec.Body.String())
	}
	removeInboxTrigger()
	did, aerr := restartedAgain.RunOnce(ctx)
	if aerr != nil || !did {
		t.Fatalf("replay delivery RunOnce did=%v err=%+v", did, aerr)
	}
	if err := testPool.QueryRow(ctx, `SELECT status, attempt FROM collab.outbox WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND destination = $3`,
		env.tenantID, eventID, collabv1.SplitReplayConsumer).Scan(&outboxStatus, &outboxAttempt); err != nil {
		t.Fatalf("load sent outbox: %v", err)
	}
	if outboxStatus != "sent" || outboxAttempt != 1 {
		t.Fatalf("outbox after replay = status=%s attempt=%d", outboxStatus, outboxAttempt)
	}
	if got := env.count(`SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = $2 AND event_id = $3::uuid`,
		env.tenantID, collabv1.SplitReplayConsumer, eventID); got != 1 {
		t.Fatalf("split replay inbox rows = %d, want 1", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.split_origin WHERE tenant_id = $1::uuid AND batch_id = $2::uuid`, env.tenantID, batch.ID); got != originCount {
		t.Fatalf("split_origin rows = %d, want %d", got, originCount)
	}
	if got := env.count(`SELECT count(*) FROM collab.epic WHERE tenant_id = $1::uuid`, env.tenantID); got != epicCount {
		t.Fatalf("epic rows = %d, want %d", got, epicCount)
	}
	if got := env.count(`SELECT count(*) FROM collab.story WHERE tenant_id = $1::uuid`, env.tenantID); got != storyCount {
		t.Fatalf("story rows = %d, want %d", got, storyCount)
	}
	if got := env.count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, env.tenantID); got != eventCountBefore+2 {
		t.Fatalf("event rows = %d, want two failure events only (%d)", got, eventCountBefore+2)
	}
	// A delivered event cannot be retried again.
	againRec := env.request(http.MethodPost, "/split/events/"+eventID+"/retry", map[string]any{}, retryHeaders)
	decodeCollabError(t, againRec, http.StatusConflict, "EVENT_NOT_FAILED")
}
