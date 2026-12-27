package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newSyncPGHarness(t *testing.T) (*testHarness, *pgxpool.Pool, *PGPlanningStore, *PGSyncStore) {
	t.Helper()
	pool, _ := newPeoplePGPool(t)
	h := newHarness(t)
	ensurePlanningRequirementFixture(t, pool, h)
	policyStore := NewPGPolicyStore(pool)
	planningStore := NewPGPlanningStore(pool)
	syncStore := NewPGSyncStore(pool)
	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:      h.dir,
		Policies:       policyStore,
		PolicyAdmin:    policyStore,
		Idempotency:    h.idem,
		Audit:          h.audit,
		Requirements:   NewPGRequirementReader(pool),
		ReleaseContent: h.contents,
		Planning:       planningStore,
		Sync:           syncStore,
	})
	h.rt.RegisterPolicyRoutes()
	h.rt.RegisterPlanningRoutes()
	h.rt.RegisterSyncRoutes()
	return h, pool, planningStore, syncStore
}

func syncRecordForEvent(t *testing.T, store *PGSyncStore, eventID string) SyncRecord {
	t.Helper()
	rec, aerr := store.GetSyncRecordByEvent(context.Background(), mustUUID(t, eventID))
	if aerr != nil {
		t.Fatalf("get sync record %s: %+v", eventID, aerr)
	}
	return rec
}

func runSyncIdle(t *testing.T, w *SyncWorker) int {
	t.Helper()
	count := 0
	for {
		did, aerr := w.RunOnce(context.Background())
		if aerr != nil {
			t.Fatalf("sync worker RunOnce: %+v", aerr)
		}
		if !did {
			return count
		}
		count++
		if count > 64 {
			t.Fatalf("sync worker did not become idle")
		}
	}
}

type pgIterationProjectionState struct {
	Name, Goal, State, SyncStatus, StaleReason, Local string
	RequirementIDs                                    string
	SourceVersion, AppliedVersion, AppliedSeq         int64
	ObservedVersion, Rev                              int64
	ArchivedAt                                        string
	PendingEventID                                    string
}

func loadIterationProjection(t *testing.T, pool *pgxpool.Pool, tenantID, iterID string) pgIterationProjectionState {
	t.Helper()
	var st pgIterationProjectionState
	err := pool.QueryRow(context.Background(), `
		SELECT name, goal, state, sync_status, COALESCE(stale_reason, ''), local::text, requirement_ids::text,
		       source_version, applied_source_version, applied_seq, observed_source_version, rev,
		       COALESCE(archived_at::text, ''), COALESCE(pending_event_id::text, '')
		FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, iterID).
		Scan(&st.Name, &st.Goal, &st.State, &st.SyncStatus, &st.StaleReason, &st.Local, &st.RequirementIDs,
			&st.SourceVersion, &st.AppliedVersion, &st.AppliedSeq, &st.ObservedVersion, &st.Rev, &st.ArchivedAt, &st.PendingEventID)
	if err != nil {
		t.Fatalf("load iteration projection %s: %v", iterID, err)
	}
	return st
}

type pgReleaseProjectionState struct {
	Number, Name, Kind, ParentID, State, SyncStatus, StaleReason, Local, Content string
	PublishedAt, ClosedAt, ArchivedAt                                            string
	SourceVersion, AppliedVersion, AppliedSeq, ObservedVersion, Rev              int64
	PendingEventID                                                               string
}

func loadReleaseProjection(t *testing.T, pool *pgxpool.Pool, tenantID, relID string) pgReleaseProjectionState {
	t.Helper()
	var st pgReleaseProjectionState
	err := pool.QueryRow(context.Background(), `
		SELECT number, name, kind, COALESCE(parent_id::text, ''), state, sync_status, COALESCE(stale_reason, ''),
		       local::text, content::text, COALESCE(published_at::text, ''), COALESCE(closed_at::text, ''),
		       COALESCE(archived_at::text, ''), source_version, applied_source_version, applied_seq,
		       observed_source_version, rev, COALESCE(pending_event_id::text, '')
		FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenantID, relID).
		Scan(&st.Number, &st.Name, &st.Kind, &st.ParentID, &st.State, &st.SyncStatus, &st.StaleReason,
			&st.Local, &st.Content, &st.PublishedAt, &st.ClosedAt, &st.ArchivedAt,
			&st.SourceVersion, &st.AppliedVersion, &st.AppliedSeq, &st.ObservedVersion, &st.Rev, &st.PendingEventID)
	if err != nil {
		t.Fatalf("load release projection %s: %v", relID, err)
	}
	return st
}

func pgTimestamp(t *testing.T, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	var value string
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&value); err != nil {
		t.Fatalf("timestamp query %q: %v", query, err)
	}
	return value
}

func loadPlanningEventRecord(t *testing.T, pool *pgxpool.Pool, eventID string) planningEventRecord {
	t.Helper()
	var (
		rec                                        planningEventRecord
		id, tenant, scopeKind, ws, proj, createdBy string
		scopeKey                                   string
	)
	if err := pool.QueryRow(context.Background(), `
		SELECT id::text, tenant_id::text, scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''),
		       scope_key::text, stream, source, seq, type, actor, refs, payload, at, COALESCE(trace_id, ''), created_by::text
		FROM collab.event WHERE id = $1::uuid`, eventID).
		Scan(&id, &tenant, &scopeKind, &ws, &proj, &scopeKey, &rec.Stream, &rec.Source, &rec.Seq, &rec.Type,
			&rec.Actor, &rec.Refs, &rec.Payload, &rec.At, &rec.TraceID, &createdBy); err != nil {
		t.Fatalf("load event %s: %v", eventID, err)
	}
	rec.ID = mustUUID(t, id)
	rec.TenantID = mustUUID(t, tenant)
	rec.CreatedBy = mustUUID(t, createdBy)
	sharedScope, err := scannedSharedScope(tenant, scopeKind, ws, proj, scopeKey)
	if err != nil {
		t.Fatalf("scan event scope: %v", err)
	}
	rec.Scope = sharedScope
	objectType, rawObjectID, ok := strings.Cut(rec.Stream, ":")
	if !ok {
		t.Fatalf("stream %q has no object id", rec.Stream)
	}
	rec.ObjectType = objectType
	rec.ObjectID = mustUUID(t, rawObjectID)
	var payload struct {
		Master struct {
			SourceVersion int64 `json:"source_version"`
		} `json:"master"`
	}
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		t.Fatalf("decode event payload: %v", err)
	}
	rec.SourceVersion = payload.Master.SourceVersion
	return rec
}

func mutateEventPayload(t *testing.T, raw []byte, fn func(map[string]any)) []byte {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	fn(payload)
	out, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	return out
}

func insertSyncEventRecord(t *testing.T, pool *pgxpool.Pool, rec planningEventRecord) {
	t.Helper()
	if aerr := appendPlanningEventTx(context.Background(), pool, rec); aerr != nil {
		t.Fatalf("insert sync event %s: %+v", rec.ID, aerr)
	}
}

func cloneEventForNewObject(t *testing.T, pool *pgxpool.Pool, templateEventID string, newObjectID uuid.UUID, seq int64, version int64, mutate func(map[string]any)) planningEventRecord {
	t.Helper()
	rec := loadPlanningEventRecord(t, pool, templateEventID)
	rec.ID = uuid.New()
	rec.Seq = seq
	rec.Stream = rec.ObjectType + ":" + newObjectID.String()
	rec.ObjectID = newObjectID
	rec.SourceVersion = version
	rec.Payload = mutateEventPayload(t, rec.Payload, func(payload map[string]any) {
		payload["action"] = PlanningActionCreated
		master := payload["master"].(map[string]any)
		master["id"] = newObjectID.String()
		master["source_version"] = version
		if mutate != nil {
			mutate(payload)
		}
	})
	if rec.ObjectType == "iteration" {
		rec.Refs = []byte(`{"iteration_id":"` + newObjectID.String() + `"}`)
	} else {
		rec.Refs = []byte(`{"release_id":"` + newObjectID.String() + `","parent_release_id":null}`)
	}
	return rec
}

func TestSyncIntegrationPGFlowOutOfOrderAndLifecycle(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := time.Now().UTC().Add(time.Minute)
	clock := func() time.Time { return now }
	worker := NewSyncWorker(syncStore, h.audit, clock)

	// T-06-C01/C02: create, idempotent apply and read-only execution view.
	body := peopleJSON(t, map[string]any{
		"scope": projA, "name": "Sprint Sync", "goal": "Ship the projection",
		"requirement_ids": []string{h.reqA}, "start_at": "2027-01-04T00:00:00Z",
	})
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), body, writeHeaders("sync-pg-iter1", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	event1 := iterData["sync_event_id"].(string)
	if event1 == "" || syncRecordForEvent(t, syncStore, event1).Status != SyncStatusPending {
		t.Fatalf("published sync record missing: %#v", iterData)
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("first drain processed %d, want 1", n)
	}
	proj := loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Sprint Sync" || proj.Goal != "Ship the projection" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 ||
		proj.ObservedVersion != 1 || proj.SyncStatus != SyncStatusSuccess || proj.StaleReason != "" || proj.ArchivedAt != "" {
		t.Fatalf("iteration projection state = %+v", proj)
	}
	if !strings.Contains(proj.RequirementIDs, h.reqA) {
		t.Fatalf("projection requirement_ids = %s", proj.RequirementIDs)
	}
	sr1 := syncRecordForEvent(t, syncStore, event1)
	if sr1.Status != SyncStatusSuccess || sr1.Attempt != 1 || sr1.LastError != nil || sr1.SyncedAt == nil {
		t.Fatalf("sync record after apply = %+v", sr1)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = 'execution' AND event_id = $2::uuid`, h.tenantA, event1); n != 1 {
		t.Fatalf("inbox row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'sent' AND lease IS NULL`, event1); n != 1 {
		t.Fatalf("outbox sent row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND sync_status = 'success' AND synced_at IS NOT NULL AND sync_event_id = $2::uuid`, iterID, event1); n != 1 {
		t.Fatalf("demand master sync marker count = %d", n)
	}
	firstSyncedAt := pgTimestamp(t, pool, `SELECT synced_at::text FROM collab.iteration WHERE id = $1::uuid`, iterID)

	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("execution iteration items = %d, want 1", len(items))
	}
	item := items[0].(map[string]any)
	master := item["master"].(map[string]any)
	local := item["local"].(map[string]any)
	if item["id"] != iterID || item["stale"] != false || item["stale_reason"] != nil || item["sync_status"] != SyncStatusSuccess {
		t.Fatalf("execution iteration item = %#v", item)
	}
	if master["name"] != "Sprint Sync" || master["goal"] != "Ship the projection" || master["source_version"] != float64(1) {
		t.Fatalf("execution iteration master = %#v", master)
	}
	if reqs := master["requirement_ids"].([]any); len(reqs) != 1 || reqs[0] != h.reqA {
		t.Fatalf("execution iteration requirement_ids = %#v", master["requirement_ids"])
	}
	if len(local["story_ids"].([]any)) != 0 || local["progress"].(map[string]any)["total"] != float64(0) || local["progress"].(map[string]any)["done"] != float64(0) {
		t.Fatalf("execution iteration local defaults = %#v", local)
	}

	// Update applies a new master version while preserving execution-owned
	// local data and the first synced_at value.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Sprint Sync v2"}), writeHeaders("sync-pg-iter1-upd", "1"))
	updated := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	event2 := updated["sync_event_id"].(string)
	if event2 == event1 || updated["rev"] != float64(2) || updated["source_version"] != float64(2) {
		t.Fatalf("updated iteration = %#v", updated)
	}
	storyID := testUUID(t, 701)
	if _, err := pool.Exec(ctx, `UPDATE collab.execution_iteration_projection SET local = $1::jsonb WHERE tenant_id = $2::uuid AND id = $3::uuid`,
		`{"story_ids":["`+storyID+`"],"progress":{"total":2,"done":1}}`, h.tenantA, iterID); err != nil {
		t.Fatalf("seed iteration local: %v", err)
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("update drain processed %d, want 1", n)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Sprint Sync v2" || proj.AppliedVersion != 2 || proj.AppliedSeq != 2 || proj.ObservedVersion != 2 || proj.SyncStatus != SyncStatusSuccess || proj.StaleReason != "" {
		t.Fatalf("updated projection state = %+v", proj)
	}
	var localJSON map[string]any
	if err := json.Unmarshal([]byte(proj.Local), &localJSON); err != nil {
		t.Fatalf("decode local json: %v", err)
	}
	if got := localJSON["story_ids"].([]any); len(got) != 1 || got[0] != storyID {
		t.Fatalf("projection local lost story_ids: %s", proj.Local)
	}
	if progress := localJSON["progress"].(map[string]any); progress["total"] != float64(2) || progress["done"] != float64(1) {
		t.Fatalf("projection local progress = %#v", progress)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND name = 'Sprint Sync v2'`, iterID); n != 1 {
		t.Fatalf("demand master update count = %d", n)
	}
	if again := pgTimestamp(t, pool, `SELECT synced_at::text FROM collab.iteration WHERE id = $1::uuid`, iterID); again != firstSyncedAt {
		t.Fatalf("synced_at changed from %q to %q", firstSyncedAt, again)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	item = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)[0].(map[string]any)
	local = item["local"].(map[string]any)
	if local["story_ids"].([]any)[0] != storyID || local["progress"].(map[string]any)["done"] != float64(1) {
		t.Fatalf("execution iteration local after update = %#v", local)
	}
	if item["master"].(map[string]any)["name"] != "Sprint Sync v2" {
		t.Fatalf("execution iteration master after update = %#v", item["master"])
	}

	// Complete, cancel and archive are state/action events on the same object;
	// there is no physical delete and history remains queryable.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress}), writeHeaders("sync-pg-iter1-tr1", "2"))
	tr := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	event3 := tr["sync_event_id"].(string)
	runSyncIdle(t, worker)
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.State != IterationStatusInProgress || proj.AppliedVersion != 3 || proj.AppliedSeq != 3 {
		t.Fatalf("in_progress projection = %+v", proj)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusCompleted}), writeHeaders("sync-pg-iter1-tr2", "3"))
	tr = decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	event4 := tr["sync_event_id"].(string)
	runSyncIdle(t, worker)
	proj = loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.State != IterationStatusCompleted || proj.AppliedVersion != 4 || proj.AppliedSeq != 4 {
		t.Fatalf("completed projection = %+v", proj)
	}
	for _, ev := range []string{event3, event4} {
		if sr := syncRecordForEvent(t, syncStore, ev); sr.Status != SyncStatusSuccess {
			t.Fatalf("transition sync record %s = %+v", ev, sr)
		}
	}

	// Cancelled iteration plus archive: archive carries archived_at, is hidden
	// from the default execution list and retained in history.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Cancel Archive", "start_at": "2027-02-01T00:00:00Z",
	}), writeHeaders("sync-pg-iter2", ""))
	iter2Data := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iter2ID := iter2Data["id"].(string)
	runSyncIdle(t, worker)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iter2ID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusCancelled}), writeHeaders("sync-pg-iter2-tr", "1"))
	tr2 := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	cancelEvent := tr2["sync_event_id"].(string)
	runSyncIdle(t, worker)
	proj = loadIterationProjection(t, pool, h.tenantA, iter2ID)
	if proj.State != IterationStatusCancelled || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("cancelled projection = %+v", proj)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iter2ID, humanP(h.adminA), "", writeHeaders("sync-pg-iter2-arch", "2"))
	archData := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	archEvent := archData["sync_event_id"].(string)
	if archEvent == cancelEvent {
		t.Fatalf("archive did not emit a new event")
	}
	runSyncIdle(t, worker)
	proj = loadIterationProjection(t, pool, h.tenantA, iter2ID)
	if proj.State != IterationStatusCancelled || proj.AppliedVersion != 3 || proj.ArchivedAt == "" || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("archived projection = %+v", proj)
	}
	if sr := syncRecordForEvent(t, syncStore, archEvent); sr.Status != SyncStatusSuccess || sr.EventType != PlanningEventIterationChanged {
		t.Fatalf("archive sync record = %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND archived_at IS NOT NULL`, iter2ID); n != 1 {
		t.Fatalf("demand archived row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iter2ID); n != 3 {
		t.Fatalf("archived stream history count = %d, want 3", n)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != iterID {
		t.Fatalf("default execution list after archive = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery+"&include_archived=true", humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("include_archived execution list = %d, want 2", len(items))
	}

	// Out-of-order delivery: seq 2 arrives before seq 1. The projection stays
	// pending/stale missing_event until seq 1 is applied, then requeues and
	// applies seq 2.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Ordered v1", "start_at": "2027-03-01T00:00:00Z",
	}), writeHeaders("sync-pg-oo-create", ""))
	ooData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	ooID := ooData["id"].(string)
	ooEvent1 := ooData["sync_event_id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+ooID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Ordered v2"}), writeHeaders("sync-pg-oo-upd", "1"))
	ooUpdated := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	ooEvent2 := ooUpdated["sync_event_id"].(string)
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), ooEvent1); err != nil {
		t.Fatalf("defer seq1 outbox: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(-time.Minute), ooEvent2); err != nil {
		t.Fatalf("advance seq2 outbox: %v", err)
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("out-of-order first drain processed %d, want 1", n)
	}
	sr2 := syncRecordForEvent(t, syncStore, ooEvent2)
	if sr2.Status != SyncStatusPending || sr2.LastError == nil || !strings.Contains(*sr2.LastError, "missing event seq 1") || sr2.BlockedOn == nil || sr2.BlockedOn.String() != ooEvent1 {
		t.Fatalf("blocked seq2 sync record = %+v", sr2)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, ooID)
	if proj.AppliedVersion != 0 || proj.AppliedSeq != 0 || proj.ObservedVersion != 2 || proj.StaleReason != SyncStaleMissingEvent || proj.SyncStatus != SyncStatusPending {
		t.Fatalf("placeholder projection = %+v", proj)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	var staleItem map[string]any
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == ooID {
			staleItem = item
		}
	}
	if staleItem == nil || staleItem["stale"] != true || staleItem["stale_reason"] != SyncStaleMissingEvent || staleItem["sync_status"] != SyncStatusPending {
		t.Fatalf("stale execution item = %#v", staleItem)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(-time.Minute), ooEvent1); err != nil {
		t.Fatalf("advance seq1 outbox: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), ooEvent2); err != nil {
		t.Fatalf("defer seq2 outbox: %v", err)
	}
	// Applying seq 1 requeues the blocked seq 2 inside the same drain, so the
	// worker processes both events and converges on v2 without manual retry.
	if n := runSyncIdle(t, worker); n != 2 {
		t.Fatalf("seq1 drain processed %d, want 2", n)
	}
	if sr1 := syncRecordForEvent(t, syncStore, ooEvent1); sr1.Status != SyncStatusSuccess {
		t.Fatalf("seq1 sync record = %+v", sr1)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, ooID)
	if proj.Name != "Ordered v2" || proj.AppliedVersion != 2 || proj.AppliedSeq != 2 || proj.ObservedVersion != 2 || proj.StaleReason != "" || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("projection after seq2 requeue = %+v", proj)
	}
	if sr2 = syncRecordForEvent(t, syncStore, ooEvent2); sr2.Status != SyncStatusSuccess || sr2.Attempt != 2 || sr2.BlockedOn != nil {
		t.Fatalf("seq2 sync record after requeue = %+v", sr2)
	}

	// A lower source_version on a later sequence is acknowledged as
	// skipped_stale without overwriting the newer applied master.
	staleBase := loadPlanningEventRecord(t, pool, ooEvent2)
	staleRec := staleBase
	staleRec.ID = uuid.New()
	staleRec.Seq = 3
	staleRec.SourceVersion = 1
	staleRec.Payload = mutateEventPayload(t, staleBase.Payload, func(payload map[string]any) {
		master := payload["master"].(map[string]any)
		master["source_version"] = int64(1)
		master["name"] = "Stale Older Master"
	})
	insertSyncEventRecord(t, pool, staleRec)
	beforeRev := loadIterationProjection(t, pool, h.tenantA, ooID).Rev
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("stale event drain processed %d, want 1", n)
	}
	proj = loadIterationProjection(t, pool, h.tenantA, ooID)
	if proj.Name != "Ordered v2" || proj.AppliedVersion != 2 || proj.AppliedSeq != 2 || proj.Rev != beforeRev {
		t.Fatalf("stale event overwrote projection: %+v", proj)
	}
	srStale := syncRecordForEvent(t, syncStore, staleRec.ID.String())
	if srStale.Status != SyncStatusSkipped || srStale.LastError == nil || !strings.Contains(*srStale.LastError, "stale event skipped") {
		t.Fatalf("stale sync record = %+v", srStale)
	}

	// Duplicate delivery of an already applied event is acknowledged without
	// overwriting state and marked skipped_stale.
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET status = 'pending', attempt = 0, next_at = $1, lease = NULL WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(-time.Minute), event1); err != nil {
		t.Fatalf("reset applied outbox for duplicate delivery: %v", err)
	}
	beforeDup := loadIterationProjection(t, pool, h.tenantA, iterID)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("duplicate delivery drain processed %d, want 1", n)
	}
	afterDup := loadIterationProjection(t, pool, h.tenantA, iterID)
	if afterDup.Rev != beforeDup.Rev || afterDup.Name != beforeDup.Name || afterDup.AppliedVersion != beforeDup.AppliedVersion {
		t.Fatalf("duplicate delivery mutated projection: before=%+v after=%+v", beforeDup, afterDup)
	}
	if srDup := syncRecordForEvent(t, syncStore, event1); srDup.Status != SyncStatusSkipped || srDup.LastError == nil || !strings.Contains(*srDup.LastError, "duplicate event delivery") {
		t.Fatalf("duplicate sync record = %+v", srDup)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = 'execution' AND event_id = $2::uuid`, h.tenantA, event1); n != 1 {
		t.Fatalf("duplicate inbox rows = %d", n)
	}

	// Execution-side create/update/delete entry points do not exist.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, APIPrefix + "/execution/iterations"},
		{http.MethodPatch, APIPrefix + "/execution/iterations/" + iterID},
		{http.MethodDelete, APIPrefix + "/execution/iterations/" + iterID},
		{http.MethodPost, APIPrefix + "/execution/releases"},
		{http.MethodPatch, APIPrefix + "/execution/releases/" + testUUID(t, 700)},
		{http.MethodDelete, APIPrefix + "/execution/releases/" + testUUID(t, 700)},
	} {
		rec = h.do(tc.method, tc.path+"?"+projQuery, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "nope"}), writeHeaders("sync-pg-readonly-"+tc.method, "1"))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s status = %d, want 404/405; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// Requirement visibility filtering on execution reads: member only sees
	// readable requirements while admin sees both.
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsQuery := h.scopeQuery(wsScope)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "name": "Visibility Sprint", "requirement_ids": []string{h.reqA, h.reqPriv},
		"start_at": "2027-04-01T00:00:00Z",
	}), writeHeaders("sync-pg-vis", ""))
	visData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	visID := visData["id"].(string)
	runSyncIdle(t, worker)
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+wsQuery, humanP(h.memberA), "", nil)
	var visItem map[string]any
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == visID {
			visItem = item
		}
	}
	if visItem == nil {
		t.Fatalf("visibility iteration missing for member")
	}
	memberReqs := visItem["master"].(map[string]any)["requirement_ids"].([]any)
	if len(memberReqs) != 1 || memberReqs[0] != h.reqA {
		t.Fatalf("member requirement_ids = %#v, want only reqA", memberReqs)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+wsQuery, humanP(h.adminA), "", nil)
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == visID {
			if reqs := item["master"].(map[string]any)["requirement_ids"].([]any); len(reqs) != 2 {
				t.Fatalf("admin requirement_ids = %#v, want 2", reqs)
			}
		}
	}

	// Authorization on execution lists: guest retains default read access,
	// cross-tenant scopes are hidden.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.guestA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+h.scopeQuery(projB), humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("execution releases should be empty, got %#v", items)
	}
}

func findListItemByID(items []any, id string) map[string]any {
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if ok && item["id"] == id {
			return item
		}
	}
	return nil
}

func TestSyncIntegrationPGReleaseProjectionAndParentOrder(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := time.Now().UTC().Add(time.Minute)
	clock := func() time.Time { return now }
	worker := NewSyncWorker(syncStore, h.audit, clock)

	// Content iteration needed to build a release with a content reference.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Release Content Iteration", "start_at": "2027-05-01T00:00:00Z",
	}), writeHeaders("sync-pg-rel-iter", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("content iteration drain processed %d, want 1", n)
	}

	// Major release: defer its outbox so the child patch arrives first.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.0", "name": "General Availability", "kind": "major",
		"main": "main", "target": "release/1.0.0", "content": []any{},
	}), writeHeaders("sync-pg-rel-major", ""))
	majorData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	majorID := majorData["id"].(string)
	majorEvent := majorData["sync_event_id"].(string)
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), majorEvent); err != nil {
		t.Fatalf("defer major outbox: %v", err)
	}

	// Patch release referencing the major parent and the iteration content.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.1", "name": "Hotfix", "kind": "patch", "parent": majorID,
		"main": "main", "target": "release/1.0.1",
		"content": []map[string]any{{"kind": "iteration", "id": iterID}},
	}), writeHeaders("sync-pg-rel-patch", ""))
	patchData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	patchID := patchData["id"].(string)
	patchEvent := patchData["sync_event_id"].(string)

	// Patch arrives before its parent projection: placeholder stays pending and
	// stale missing_parent until the parent applies.
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("child-only drain processed %d, want 1", n)
	}
	srPatch := syncRecordForEvent(t, syncStore, patchEvent)
	if srPatch.Status != SyncStatusPending || srPatch.BlockedOn == nil || srPatch.BlockedOn.String() != majorID ||
		srPatch.LastError == nil || !strings.Contains(*srPatch.LastError, "parent release") {
		t.Fatalf("blocked child sync record = %+v", srPatch)
	}
	projPatch := loadReleaseProjection(t, pool, h.tenantA, patchID)
	if projPatch.Number != "1.0.1" || projPatch.Kind != "patch" || projPatch.ParentID != majorID ||
		projPatch.AppliedVersion != 0 || projPatch.AppliedSeq != 0 || projPatch.ObservedVersion != 1 ||
		projPatch.StaleReason != SyncStaleMissingParent || projPatch.SyncStatus != SyncStatusPending {
		t.Fatalf("child placeholder projection = %+v", projPatch)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, majorID); n != 0 {
		t.Fatalf("parent projection appeared before parent event applied: %d", n)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("execution releases before parent = %d, want 1", len(items))
	}
	staleRelease := items[0].(map[string]any)
	if staleRelease["id"] != patchID || staleRelease["stale"] != true ||
		staleRelease["stale_reason"] != SyncStaleMissingParent || staleRelease["sync_status"] != SyncStatusPending {
		t.Fatalf("stale child release item = %#v", staleRelease)
	}

	// Release the parent event; applying it also requeues and applies the child.
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(-time.Minute), majorEvent); err != nil {
		t.Fatalf("advance major outbox: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.outbox SET next_at = $1 WHERE event_id = $2::uuid AND destination = 'execution'`, now.Add(time.Hour), patchEvent); err != nil {
		t.Fatalf("defer child outbox: %v", err)
	}
	if n := runSyncIdle(t, worker); n != 2 {
		t.Fatalf("parent and child drain processed %d, want 2", n)
	}
	projMajor := loadReleaseProjection(t, pool, h.tenantA, majorID)
	if projMajor.Number != "1.0.0" || projMajor.Name != "General Availability" || projMajor.Kind != "major" ||
		projMajor.ParentID != "" || projMajor.State != ReleaseStatusPlan || projMajor.AppliedVersion != 1 ||
		projMajor.AppliedSeq != 1 || projMajor.ObservedVersion != 1 || projMajor.SyncStatus != SyncStatusSuccess || projMajor.StaleReason != "" {
		t.Fatalf("major projection = %+v", projMajor)
	}
	projPatch = loadReleaseProjection(t, pool, h.tenantA, patchID)
	if projPatch.Number != "1.0.1" || projPatch.Name != "Hotfix" || projPatch.Kind != "patch" ||
		projPatch.ParentID != majorID || projPatch.AppliedVersion != 1 || projPatch.AppliedSeq != 1 ||
		projPatch.ObservedVersion != 1 || projPatch.SyncStatus != SyncStatusSuccess || projPatch.StaleReason != "" {
		t.Fatalf("child projection = %+v", projPatch)
	}
	var contentRefs []ReleaseContentView
	if err := json.Unmarshal([]byte(projPatch.Content), &contentRefs); err != nil {
		t.Fatalf("decode child content: %v (%s)", err, projPatch.Content)
	}
	if len(contentRefs) != 1 || contentRefs[0].Kind != "iteration" || contentRefs[0].ID != iterID {
		t.Fatalf("child content = %#v", contentRefs)
	}
	if srPatch = syncRecordForEvent(t, syncStore, patchEvent); srPatch.Status != SyncStatusSuccess || srPatch.Attempt != 2 {
		t.Fatalf("child sync record after parent = %+v", srPatch)
	}

	// Execution release default local shape and read-only master fields.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("execution releases after parent = %d, want 2", len(items))
	}
	majorItem := findListItemByID(items, majorID)
	patchItem := findListItemByID(items, patchID)
	if majorItem == nil || patchItem == nil {
		t.Fatalf("execution release items missing: %#v", items)
	}
	majorMaster := majorItem["master"].(map[string]any)
	majorLocal := majorItem["local"].(map[string]any)
	if majorMaster["number"] != "1.0.0" || majorMaster["kind"] != "major" || majorMaster["parent"] != nil ||
		majorMaster["must_merge"] != false || majorMaster["source_version"] != float64(1) ||
		majorMaster["published_at"] != nil || majorMaster["closed_at"] != nil {
		t.Fatalf("major execution master = %#v", majorMaster)
	}
	defaultSummary := majorLocal["acceptance_summary"].(map[string]any)
	if defaultSummary["result"] != "pending" || defaultSummary["round"] != float64(1) ||
		defaultSummary["updated_at"] != majorMaster["updated_at"] {
		t.Fatalf("major default acceptance_summary = %#v (master updated_at=%v)", defaultSummary, majorMaster["updated_at"])
	}
	defaultMerge := majorLocal["merge_back"].(map[string]any)
	if defaultMerge["status"] != "pending" || defaultMerge["source"] != "release/1.0.0" || defaultMerge["target"] != "main" ||
		defaultMerge["commit"] != nil || defaultMerge["pr"] != nil || defaultMerge["proof"] != nil || defaultMerge["updated_at"] != nil {
		t.Fatalf("major default merge_back = %#v", defaultMerge)
	}
	if len(majorLocal["story_ids"].([]any)) != 0 || majorLocal["progress"].(map[string]any)["total"] != float64(0) {
		t.Fatalf("major default local = %#v", majorLocal)
	}
	patchMaster := patchItem["master"].(map[string]any)
	if patchMaster["number"] != "1.0.1" || patchMaster["kind"] != "patch" || patchMaster["parent"] != majorID ||
		patchMaster["must_merge"] != true || patchMaster["main"] != "main" || patchMaster["target"] != "release/1.0.1" ||
		patchMaster["state"] != ReleaseStatusPlan || patchMaster["source_version"] != float64(1) {
		t.Fatalf("patch execution master = %#v", patchMaster)
	}
	patchContent := patchMaster["content"].([]any)
	if len(patchContent) != 1 || patchContent[0].(map[string]any)["kind"] != "iteration" || patchContent[0].(map[string]any)["id"] != iterID {
		t.Fatalf("patch execution content = %#v", patchContent)
	}
	if patchItem["stale"] != false || patchItem["stale_reason"] != nil || patchItem["sync_status"] != SyncStatusSuccess {
		t.Fatalf("patch execution stale fields = %#v", patchItem)
	}

	// Execution-owned local data survives subsequent master updates and is
	// returned merged with defaults.
	storyID := testUUID(t, 750)
	customLocal := map[string]any{
		"story_ids": []string{storyID},
		"progress":  map[string]any{"total": 3, "done": 1},
		"acceptance_summary": map[string]any{
			"result": "passed", "round": 2, "updated_at": "2027-02-01T00:00:00Z",
		},
		"merge_back": map[string]any{
			"status": "merged", "source": "release/1.0.1", "target": "main",
			"commit": "abc123def", "pr": nil, "proof": map[string]any{"checks": 2},
			"updated_at": "2027-02-02T00:00:00Z",
		},
	}
	localBytes, err := json.Marshal(customLocal)
	if err != nil {
		t.Fatalf("marshal custom local: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.execution_release_projection SET local = $1::jsonb WHERE tenant_id = $2::uuid AND id = $3::uuid`, string(localBytes), h.tenantA, patchID); err != nil {
		t.Fatalf("set release local: %v", err)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+patchID+"?"+projQuery, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Hotfix v2"}), writeHeaders("sync-pg-rel-patch-upd", "1"))
	updData := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if updData["rev"] != float64(2) {
		t.Fatalf("patch update rev = %v", updData["rev"])
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("patch update drain processed %d, want 1", n)
	}
	projPatch = loadReleaseProjection(t, pool, h.tenantA, patchID)
	if projPatch.Name != "Hotfix v2" || projPatch.SourceVersion != 2 || projPatch.AppliedVersion != 2 || projPatch.AppliedSeq != 2 {
		t.Fatalf("patch projection after update = %+v", projPatch)
	}
	var storedLocal map[string]any
	if err := json.Unmarshal([]byte(projPatch.Local), &storedLocal); err != nil {
		t.Fatalf("decode stored local: %v", err)
	}
	if storedLocal["progress"].(map[string]any)["total"] != float64(3) || storedLocal["progress"].(map[string]any)["done"] != float64(1) {
		t.Fatalf("stored local lost after master update: %s", projPatch.Local)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	patchItem = findListItemByID(items, patchID)
	if patchItem == nil {
		t.Fatalf("updated patch release missing")
	}
	patchLocal := patchItem["local"].(map[string]any)
	if stories := patchLocal["story_ids"].([]any); len(stories) != 1 || stories[0] != storyID {
		t.Fatalf("patch local story_ids = %#v", patchLocal["story_ids"])
	}
	if progress := patchLocal["progress"].(map[string]any); progress["total"] != float64(3) || progress["done"] != float64(1) {
		t.Fatalf("patch local progress = %#v", progress)
	}
	summary := patchLocal["acceptance_summary"].(map[string]any)
	if summary["result"] != "passed" || summary["round"] != float64(2) || summary["updated_at"] != "2027-02-01T00:00:00Z" {
		t.Fatalf("patch local acceptance_summary = %#v", summary)
	}
	mergeBack := patchLocal["merge_back"].(map[string]any)
	if mergeBack["status"] != "merged" || mergeBack["source"] != "release/1.0.1" || mergeBack["target"] != "main" ||
		mergeBack["commit"] != "abc123def" || mergeBack["pr"] != nil || mergeBack["updated_at"] != "2027-02-02T00:00:00Z" {
		t.Fatalf("patch local merge_back = %#v", mergeBack)
	}
	if proof, ok := mergeBack["proof"].(map[string]any); !ok || proof["checks"] != float64(2) {
		t.Fatalf("patch local merge_back proof = %#v", mergeBack["proof"])
	}

	// Major release lifecycle transitions project published_at and closed_at.
	rev := int64(1)
	for i, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished, ReleaseStatusClosed} {
		rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA),
			peopleJSON(t, map[string]any{"to": to}), writeHeaders("sync-pg-rel-major-tr-"+strconv.Itoa(i), strconv.FormatInt(rev, 10)))
		trData := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
		rev++
		evID := trData["sync_event_id"].(string)
		if n := runSyncIdle(t, worker); n != 1 {
			t.Fatalf("major transition %s drain processed %d, want 1", to, n)
		}
		projMajor = loadReleaseProjection(t, pool, h.tenantA, majorID)
		wantVersion := int64(i + 2)
		if projMajor.State != to || projMajor.SourceVersion != wantVersion || projMajor.AppliedVersion != wantVersion ||
			projMajor.AppliedSeq != wantVersion || projMajor.SyncStatus != SyncStatusSuccess {
			t.Fatalf("major projection after %s = %+v", to, projMajor)
		}
		if to == ReleaseStatusPublished && (projMajor.PublishedAt == "" || projMajor.ClosedAt != "") {
			t.Fatalf("major published stage timestamps = %+v", projMajor)
		}
		if to == ReleaseStatusClosed && (projMajor.PublishedAt == "" || projMajor.ClosedAt == "") {
			t.Fatalf("major closed stage timestamps = %+v", projMajor)
		}
		if sr := syncRecordForEvent(t, syncStore, evID); sr.Status != SyncStatusSuccess {
			t.Fatalf("major transition sync record = %+v", sr)
		}
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	majorItem = findListItemByID(items, majorID)
	if majorItem == nil {
		t.Fatalf("major release missing after transitions")
	}
	majorMaster = majorItem["master"].(map[string]any)
	if majorMaster["state"] != ReleaseStatusClosed || majorMaster["published_at"] == nil || majorMaster["closed_at"] == nil ||
		majorMaster["source_version"] != float64(5) {
		t.Fatalf("major execution master after close = %#v", majorMaster)
	}

	// Archiving keeps history and the projection row; default list hides it.
	rec = h.do(http.MethodDelete, APIPrefix+"/releases/"+patchID+"?"+projQuery, humanP(h.adminA), "", writeHeaders("sync-pg-rel-arch", "2"))
	archData := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	archEvent := archData["sync_event_id"].(string)
	if archData["rev"] != float64(3) {
		t.Fatalf("patch archive rev = %v", archData["rev"])
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("patch archive drain processed %d, want 1", n)
	}
	projPatch = loadReleaseProjection(t, pool, h.tenantA, patchID)
	if projPatch.ArchivedAt == "" || projPatch.SyncStatus != SyncStatusSuccess || projPatch.StaleReason != "" {
		t.Fatalf("archived patch projection = %+v", projPatch)
	}
	if sr := syncRecordForEvent(t, syncStore, archEvent); sr.Status != SyncStatusSuccess {
		t.Fatalf("archive sync record = %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND archived_at IS NOT NULL`, patchID); n != 1 {
		t.Fatalf("archived demand release count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "release:"+patchID); n != 3 {
		t.Fatalf("release history event count = %d, want 3", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_release_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, patchID); n != 1 {
		t.Fatalf("archived projection row count = %d, want 1", n)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != majorID {
		t.Fatalf("default execution releases after archive = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery+"&include_archived=true", humanP(h.memberA), "", nil)
	items = decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 2 || findListItemByID(items, patchID) == nil {
		t.Fatalf("include_archived execution releases = %d, want 2", len(items))
	}

	// Sync record history for both objects is queryable and complete.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&object_type=release&object_id="+majorID, humanP(h.memberA), "", nil)
	syncItems := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(syncItems) != 5 {
		t.Fatalf("major sync record count = %d, want 5", len(syncItems))
	}
	for _, raw := range syncItems {
		item := raw.(map[string]any)
		if item["status"] != SyncStatusSuccess || item["object_type"] != "release" || item["object_id"] != majorID {
			t.Fatalf("major sync record item = %#v", item)
		}
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&object_type=release&object_id="+patchID, humanP(h.memberA), "", nil)
	if syncItems = decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(syncItems) != 3 {
		t.Fatalf("patch sync record count = %d, want 3", len(syncItems))
	}
}

func TestSyncIntegrationPGFailureRetryAndSecurity(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	now := time.Now().UTC().Add(time.Minute)
	clock := func() time.Time { return now }
	worker := NewSyncWorker(syncStore, h.audit, clock)

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Retry Sprint", "goal": "Consumer outage recovery", "start_at": "2027-06-01T00:00:00Z",
	}), writeHeaders("sync-pg-retry-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	event1 := iterData["sync_event_id"].(string)

	// Transient consumer failures record attempts, reason and exponential
	// backoff, then quarantine at attempt 6 with a notice.
	faultOn := true
	worker.Fault = func(ctx context.Context, eventID uuid.UUID) error {
		if faultOn {
			return errors.New("temporary projection outage")
		}
		return nil
	}
	expectedDelays := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second}
	for i := 1; i <= syncMaxAttempts; i++ {
		did, aerr := worker.RunOnce(ctx)
		if aerr != nil || !did {
			t.Fatalf("transient attempt %d RunOnce = (%v, %+v)", i, did, aerr)
		}
		sr := syncRecordForEvent(t, syncStore, event1)
		if sr.Status != SyncStatusFailed || sr.Attempt != i || sr.LastError == nil ||
			!strings.Contains(*sr.LastError, "temporary projection outage") {
			t.Fatalf("transient attempt %d sync record = %+v", i, sr)
		}
		var outboxStatus string
		var outboxAttempt int
		var nextAt time.Time
		var lease *time.Time
		if err := pool.QueryRow(ctx, `SELECT status, attempt, next_at, lease FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution'`, event1).
			Scan(&outboxStatus, &outboxAttempt, &nextAt, &lease); err != nil {
			t.Fatalf("load outbox attempt %d: %v", i, err)
		}
		if outboxAttempt != i {
			t.Fatalf("outbox attempt = %d, want %d", outboxAttempt, i)
		}
		if i < syncMaxAttempts {
			if outboxStatus != "pending" || lease != nil || !nextAt.UTC().Equal(now.Add(expectedDelays[i-1])) {
				t.Fatalf("outbox after attempt %d = status:%s next:%v lease:%v want next:%v", i, outboxStatus, nextAt, lease, now.Add(expectedDelays[i-1]))
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, event1); n != 0 {
				t.Fatalf("notice emitted before quarantine: %d", n)
			}
			now = nextAt.UTC()
		} else {
			if outboxStatus != "dead" || lease != nil || !strings.Contains(*sr.LastError, "quarantined after 6 attempts") {
				t.Fatalf("quarantined outbox/sync record = status:%s sr:%+v", outboxStatus, sr)
			}
		}
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid AND user_id = $3::uuid`, h.tenantA, event1, h.adminA); n != 1 {
		t.Fatalf("quarantine notice count = %d, want 1", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND sync_status = 'failed' AND sync_event_id = $2::uuid`, iterID, event1); n != 1 {
		t.Fatalf("demand master failure marker count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); n != 0 {
		t.Fatalf("failed event created projection rows = %d", n)
	}

	// GET /sync exposes the failure record, filters and scope authorization.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	syncItems := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(syncItems) != 1 {
		t.Fatalf("sync list items = %d, want 1", len(syncItems))
	}
	syncItem := syncItems[0].(map[string]any)
	if syncItem["event_id"] != event1 || syncItem["object_type"] != "iteration" || syncItem["object_id"] != iterID ||
		syncItem["status"] != SyncStatusFailed || syncItem["attempt"] != float64(6) ||
		syncItem["last_error"] == nil || !strings.Contains(syncItem["last_error"].(string), "quarantined after 6 attempts") {
		t.Fatalf("sync list failure item = %#v", syncItem)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=failed&object_type=iteration&object_id="+iterID, humanP(h.memberA), "", nil)
	if filtered := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(filtered) != 1 {
		t.Fatalf("filtered failed sync items = %d, want 1", len(filtered))
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=success", humanP(h.memberA), "", nil)
	if filtered := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(filtered) != 0 {
		t.Fatalf("success filter returned %d items, want 0", len(filtered))
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=bogus", humanP(h.memberA), "", nil)
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "status" {
		t.Fatalf("invalid status filter field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+h.scopeQuery(projB), humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Retry authorization and validation: member denied, guest denied,
	// cross-tenant hidden, blank reason rejected; nothing mutates on rejection.
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+projQuery, humanP(h.memberA),
		peopleJSON(t, map[string]any{"reason": "member cannot retry"}), writeHeaders("sync-pg-retry-member", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// A guest cannot read sync records, so the retry target is hidden.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+projQuery, humanP(h.guestA),
		peopleJSON(t, map[string]any{"reason": "guest cannot retry"}), writeHeaders("sync-pg-retry-guest", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+h.scopeQuery(projB), humanP(h.outsiderB),
		peopleJSON(t, map[string]any{"reason": "cross tenant retry"}), writeHeaders("sync-pg-retry-cross", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+projQuery, humanP(h.adminA),
		peopleJSON(t, map[string]any{"reason": "   "}), writeHeaders("sync-pg-retry-blank", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "reason" {
		t.Fatalf("blank retry reason field = %q", e.Field)
	}
	deniedAudits := 0
	for _, a := range h.audit.Records() {
		if a.Action == string(PermSyncRetry) && a.Result == "denied" {
			deniedAudits++
		}
	}
	if deniedAudits < 3 {
		t.Fatalf("denied retry audit count = %d, want at least 3; records=%#v", deniedAudits, h.audit.Records())
	}
	if sr := syncRecordForEvent(t, syncStore, event1); sr.Status != SyncStatusFailed || sr.Attempt != syncMaxAttempts {
		t.Fatalf("rejected retry mutated sync record: %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'dead'`, event1); n != 1 {
		t.Fatalf("rejected retry reset outbox: count=%d", n)
	}

	// Authorized retry with reason resends the original event ID with an
	// advanced attempt offset; replaying the same Idempotency-Key is a no-op.
	h.audit.Reset()
	retryReason := "requeue after consumer outage"
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+projQuery, humanP(h.adminA),
		peopleJSON(t, map[string]any{"reason": retryReason}), writeHeaders("sync-pg-retry-ok", "1"))
	retryData := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if retryData["event_id"] != event1 || retryData["original_event_id"] != event1 ||
		retryData["status"] != SyncStatusPending || retryData["attempt"] != float64(7) ||
		retryData["reason"] != retryReason || retryData["scheduled_at"] == nil {
		t.Fatalf("retry response = %#v", retryData)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+event1+"/retry?"+projQuery, humanP(h.adminA),
		peopleJSON(t, map[string]any{"reason": retryReason}), writeHeaders("sync-pg-retry-ok", "1"))
	replayData := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if replayData["event_id"] != event1 || replayData["attempt"] != float64(7) || replayData["scheduled_at"] != retryData["scheduled_at"] {
		t.Fatalf("retry replay response = %#v, first=%#v", replayData, retryData)
	}
	sr := syncRecordForEvent(t, syncStore, event1)
	if sr.Status != SyncStatusPending || sr.Attempt != 7 || sr.AttemptOffset != 6 || sr.BlockedOn != nil ||
		sr.RetryReason == nil || *sr.RetryReason != retryReason || sr.RetriedBy == nil || *sr.RetriedBy != mustUUID(t, h.adminA) ||
		sr.RetriedAt == nil || sr.ScheduledAt.IsZero() {
		t.Fatalf("sync record after retry = %+v", sr)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'pending' AND attempt = 0 AND lease IS NULL`, event1); n != 1 {
		t.Fatalf("retry outbox reset count = %d, want 1", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iterID); n != 1 {
		t.Fatalf("retry created extra events = %d, want 1", n)
	}
	successAudits := 0
	for _, a := range h.audit.Records() {
		if a.Action == string(PermSyncRetry) && a.Result == "success" {
			successAudits++
			if a.Metadata["event_id"] != event1 || a.Metadata["original_event_id"] != event1 || a.Metadata["reason"] != retryReason || a.Metadata["attempt"] != 7 {
				t.Fatalf("retry success audit metadata = %#v", a.Metadata)
			}
		}
	}
	if successAudits != 1 {
		t.Fatalf("retry success audit count = %d, want 1 (idempotent replay audited once)", successAudits)
	}

	// Consumer recovers: the retried event applies once with the original ID.
	faultOn = false
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("retry drain processed %d, want 1", n)
	}
	sr = syncRecordForEvent(t, syncStore, event1)
	if sr.Status != SyncStatusSuccess || sr.Attempt != 7 || sr.LastError != nil || sr.SyncedAt == nil {
		t.Fatalf("sync record after retry success = %+v", sr)
	}
	proj := loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.Name != "Retry Sprint" || proj.AppliedVersion != 1 || proj.AppliedSeq != 1 || proj.SyncStatus != SyncStatusSuccess || proj.StaleReason != "" {
		t.Fatalf("projection after retry success = %+v", proj)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.inbox_event WHERE tenant_id = $1::uuid AND consumer = 'execution' AND event_id = $2::uuid`, h.tenantA, event1); n != 1 {
		t.Fatalf("inbox rows after retry = %d, want 1", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, iterID); n != 1 {
		t.Fatalf("projection rows after retry = %d, want 1", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND sync_status = 'success' AND sync_event_id = $2::uuid AND synced_at IS NOT NULL`, iterID, event1); n != 1 {
		t.Fatalf("demand master success marker after retry = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'sent' AND lease IS NULL`, event1); n != 1 {
		t.Fatalf("outbox sent after retry = %d", n)
	}

	// Rejected injected events: cross-tenant master scope, cross-tenant
	// requirement reference, same-tenant scope mismatch, and invalid payload.
	// Each fails permanently, is audited, and leaves no dirty relations.
	templateEvent := loadPlanningEventRecord(t, pool, event1)
	_ = templateEvent
	injections := []struct {
		name          string
		mutate        func(map[string]any)
		wantErr       string
		wantAuditCode string
		crossTenant   bool
		scopeMismatch bool
	}{
		{
			name: "cross_tenant_master_scope",
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["scope"] = map[string]any{
					"kind": "project", "tenant_id": h.tenantB, "workspace_id": h.wsB1, "project_id": h.projB,
				}
			},
			wantErr:       "master scope tenant does not match event tenant",
			wantAuditCode: CodeDenied,
			crossTenant:   true,
			scopeMismatch: true,
		},
		{
			name: "cross_tenant_requirement_reference",
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["requirement_ids"] = []any{h.reqB}
			},
			wantErr:       "requirement reference tenant mismatch",
			wantAuditCode: CodeDenied,
			crossTenant:   true,
			scopeMismatch: true,
		},
		{
			name: "scope_mismatch_requirement_reference",
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["requirement_ids"] = []any{h.reqPriv}
			},
			wantErr:       "requirement reference scope is not covered by iteration scope",
			wantAuditCode: CodeDenied,
			scopeMismatch: true,
		},
		{
			name: "scope_mismatch_master_scope",
			mutate: func(payload map[string]any) {
				payload["master"].(map[string]any)["scope"] = map[string]any{
					"kind": "project", "tenant_id": h.tenantA, "workspace_id": h.wsA1, "project_id": h.projA2,
				}
			},
			wantErr:       "event master scope does not match event scope",
			wantAuditCode: CodeDenied,
			scopeMismatch: true,
		},
		{
			name: "unsupported_schema_version",
			mutate: func(payload map[string]any) {
				payload["schema_version"] = "v9.9"
			},
			wantErr:       "event payload schema_version is unsupported",
			wantAuditCode: CodeInvalidField,
		},
	}
	for _, tc := range injections {
		t.Run(tc.name, func(t *testing.T) {
			h.audit.Reset()
			newID := uuid.New()
			badRec := cloneEventForNewObject(t, pool, event1, newID, 1, 1, tc.mutate)
			insertSyncEventRecord(t, pool, badRec)
			if n := runSyncIdle(t, worker); n != 1 {
				t.Fatalf("injected event drain processed %d, want 1", n)
			}
			srBad := syncRecordForEvent(t, syncStore, badRec.ID.String())
			if srBad.Status != SyncStatusFailed || srBad.Attempt != 1 || srBad.LastError == nil ||
				!strings.Contains(*srBad.LastError, tc.wantErr) {
				t.Fatalf("injected sync record = %+v, want error %q", srBad, tc.wantErr)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'dead'`, badRec.ID.String()); n != 1 {
				t.Fatalf("injected outbox dead count = %d, want 1", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.execution_iteration_projection WHERE tenant_id = $1::uuid AND id = $2::uuid`, h.tenantA, newID.String()); n != 0 {
				t.Fatalf("injected projection rows = %d, want 0", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid`, newID.String()); n != 0 {
				t.Fatalf("injected demand master rows = %d, want 0", n)
			}
			if n := pgCount(t, pool, `SELECT count(*) FROM collab.notice WHERE tenant_id = $1::uuid AND event_id = $2::uuid`, h.tenantA, badRec.ID.String()); n != 1 {
				t.Fatalf("injected notice count = %d, want 1", n)
			}
			found := false
			for _, a := range h.audit.Records() {
				if a.Action == "sync.consume" && a.TargetID == badRec.ID.String() {
					found = true
					if a.Result != "denied" || a.ReasonCode != tc.wantAuditCode || a.ActorType != "system" {
						t.Fatalf("injected rejection audit = %+v", a)
					}
					if got, _ := a.Metadata["cross_tenant"].(bool); got != tc.crossTenant {
						t.Fatalf("audit cross_tenant = %v, want %v; metadata=%#v", got, tc.crossTenant, a.Metadata)
					}
					if got, _ := a.Metadata["scope_mismatch"].(bool); got != tc.scopeMismatch {
						t.Fatalf("audit scope_mismatch = %v, want %v; metadata=%#v", got, tc.scopeMismatch, a.Metadata)
					}
					if a.Metadata["event_id"] != badRec.ID.String() || a.Metadata["object_type"] != "iteration" || a.Metadata["object_id"] != newID.String() {
						t.Fatalf("audit metadata identities = %#v", a.Metadata)
					}
				}
			}
			if !found {
				t.Fatalf("missing sync.consume rejection audit: %#v", h.audit.Records())
			}
		})
	}

	// An expired lease from a crashed consumer is reclaimed and applied.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Lease Recovery Sprint", "start_at": "2027-07-01T00:00:00Z",
	}), writeHeaders("sync-pg-lease-create", ""))
	leaseData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	leaseIterID := leaseData["id"].(string)
	leaseEvent := leaseData["sync_event_id"].(string)
	if _, err := pool.Exec(ctx, `
		UPDATE collab.outbox
		SET status = 'leased', attempt = 2, lease = $1, next_at = $2
		WHERE event_id = $3::uuid AND destination = 'execution'`,
		now.Add(-time.Minute), now.Add(time.Hour), leaseEvent); err != nil {
		t.Fatalf("mark expired lease: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		UPDATE collab.sync_record
		SET attempt = 2, status = 'pending', last_attempt_at = $1
		WHERE tenant_id = $2::uuid AND event_id = $3::uuid`,
		now.Add(-time.Minute), h.tenantA, leaseEvent); err != nil {
		t.Fatalf("mark leased sync record: %v", err)
	}
	if n := runSyncIdle(t, worker); n != 1 {
		t.Fatalf("expired lease drain processed %d, want 1", n)
	}
	srLease := syncRecordForEvent(t, syncStore, leaseEvent)
	if srLease.Status != SyncStatusSuccess || srLease.Attempt != 3 || srLease.LastError != nil {
		t.Fatalf("expired lease sync record = %+v", srLease)
	}
	projLease := loadIterationProjection(t, pool, h.tenantA, leaseIterID)
	if projLease.Name != "Lease Recovery Sprint" || projLease.AppliedVersion != 1 || projLease.AppliedSeq != 1 || projLease.SyncStatus != SyncStatusSuccess {
		t.Fatalf("expired lease projection = %+v", projLease)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE event_id = $1::uuid AND destination = 'execution' AND status = 'sent' AND lease IS NULL AND attempt = 3`, leaseEvent); n != 1 {
		t.Fatalf("expired lease outbox = %d, want 1", n)
	}

	// GET /sync pagination across the accumulated records of this scope.
	pageOne := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=success&limit=1", humanP(h.memberA), "", nil), http.StatusOK)
	firstItems := pageOne["items"].([]any)
	cursor, _ := pageOne["next_cursor"].(string)
	if len(firstItems) != 0 && cursor == "" {
		t.Fatalf("expected next_cursor for paginated sync list")
	}
	if len(firstItems) == 1 && cursor != "" {
		pageTwo := decodeSuccess(t, h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=success&limit=1&cursor="+cursor, humanP(h.memberA), "", nil), http.StatusOK)
		secondItems := pageTwo["items"].([]any)
		if len(secondItems) != 1 || secondItems[0].(map[string]any)["event_id"] == firstItems[0].(map[string]any)["event_id"] {
			t.Fatalf("sync pagination second page = %#v", secondItems)
		}
	}
}
