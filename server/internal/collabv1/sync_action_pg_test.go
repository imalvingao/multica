package collabv1

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSyncIntegrationPGSyncActionSnapshot(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := syncTestNow().Add(time.Minute)
	worker := NewSyncWorker(syncStore, h.audit, func() time.Time { return now })

	// Iteration lifecycle: create, update, in_progress, completed, archive.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Action Iteration", "goal": "Verify action snapshots", "start_at": "2027-06-01T00:00:00Z",
	}), writeHeaders("sync-action-pg-iter-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	iterCreateEvent := iterData["sync_event_id"].(string)

	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Action Iteration v2",
	}), writeHeaders("sync-action-pg-iter-update", "1"))
	iterUpdate := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterUpdateEvent := iterUpdate["sync_event_id"].(string)

	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": IterationStatusInProgress,
	}), writeHeaders("sync-action-pg-iter-inprog", "2"))
	iterInProg := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterInProgEvent := iterInProg["sync_event_id"].(string)

	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": IterationStatusCompleted,
	}), writeHeaders("sync-action-pg-iter-complete", "3"))
	iterComplete := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterCompleteEvent := iterComplete["sync_event_id"].(string)

	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), "", writeHeaders("sync-action-pg-iter-archive", "4"))
	iterArchived := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterArchiveEvent := iterArchived["sync_event_id"].(string)

	// Release lifecycle: create, in_development, pending_publish, published,
	// closed; publication is a normal change with target_state=published, close
	// is a completion.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.7.0", "name": "Action Release", "kind": "major",
		"main": "main", "target": "release/9.7.0", "must_merge": false, "content": []any{},
	}), writeHeaders("sync-action-pg-rel-create", ""))
	relData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	relID := relData["id"].(string)
	relCreateEvent := relData["sync_event_id"].(string)
	relEvents := map[string]string{"create": relCreateEvent}
	rev := "1"
	for i, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished, ReleaseStatusClosed} {
		rec = h.do(http.MethodPost, APIPrefix+"/releases/"+relID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
			"to": to,
		}), writeHeaders("sync-action-pg-rel-tr-"+to, rev))
		view := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
		relEvents[to] = view["sync_event_id"].(string)
		rev = fmtInt(float64(2 + i))
	}

	// Cancelled release: state_changed to cancelled normalizes to cancel.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "9.7.1", "name": "Cancel Release", "kind": "patch", "parent": relID,
		"main": "main", "target": "release/9.7.1", "must_merge": false, "content": []any{},
	}), writeHeaders("sync-action-pg-rel-cancel-create", ""))
	cancelRelData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	cancelRelID := cancelRelData["id"].(string)
	cancelRelCreateEvent := cancelRelData["sync_event_id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+cancelRelID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": ReleaseStatusCancelled,
	}), writeHeaders("sync-action-pg-rel-cancel-tr", "1"))
	cancelRelView := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	cancelRelEvent := cancelRelView["sync_event_id"].(string)

	// Normal worker consumption is unaffected by the read-only action fields.
	if n := runSyncIdle(t, worker); n != 12 {
		t.Fatalf("sync worker drain processed %d records, want 12", n)
	}

	iterItems := listSyncItemsByEvent(t, h, projQuery+"&object_type=iteration&object_id="+iterID)
	assertSyncAction(t, iterCreateEvent, iterItems[iterCreateEvent], SyncActionCreate, IterationStatusPlan)
	assertSyncAction(t, iterUpdateEvent, iterItems[iterUpdateEvent], SyncActionChange, IterationStatusPlan)
	assertSyncAction(t, iterInProgEvent, iterItems[iterInProgEvent], SyncActionChange, IterationStatusInProgress)
	assertSyncAction(t, iterCompleteEvent, iterItems[iterCompleteEvent], SyncActionComplete, IterationStatusCompleted)
	assertSyncAction(t, iterArchiveEvent, iterItems[iterArchiveEvent], SyncActionArchive, IterationStatusCompleted)

	relItems := listSyncItemsByEvent(t, h, projQuery+"&object_type=release&object_id="+relID)
	assertSyncAction(t, relCreateEvent, relItems[relCreateEvent], SyncActionCreate, ReleaseStatusPlan)
	assertSyncAction(t, relEvents[ReleaseStatusInDevelopment], relItems[relEvents[ReleaseStatusInDevelopment]], SyncActionChange, ReleaseStatusInDevelopment)
	assertSyncAction(t, relEvents[ReleaseStatusPendingPublish], relItems[relEvents[ReleaseStatusPendingPublish]], SyncActionChange, ReleaseStatusPendingPublish)
	assertSyncAction(t, relEvents[ReleaseStatusPublished], relItems[relEvents[ReleaseStatusPublished]], SyncActionChange, ReleaseStatusPublished)
	assertSyncAction(t, relEvents[ReleaseStatusClosed], relItems[relEvents[ReleaseStatusClosed]], SyncActionComplete, ReleaseStatusClosed)

	cancelRelItems := listSyncItemsByEvent(t, h, projQuery+"&object_type=release&object_id="+cancelRelID)
	assertSyncAction(t, cancelRelCreateEvent, cancelRelItems[cancelRelCreateEvent], SyncActionCreate, ReleaseStatusPlan)
	assertSyncAction(t, cancelRelEvent, cancelRelItems[cancelRelEvent], SyncActionCancel, ReleaseStatusCancelled)

	// Legacy sync record with no resolvable event snapshot omits both fields.
	legacyEventID := uuid.New()
	legacyIterID := uuid.New()
	if _, err := pool.Exec(t.Context(), `
		INSERT INTO collab.sync_record (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			event_id, object_type, object_id, event_type, source_version, status, attempt, attempt_offset, scheduled_at
		) VALUES (gen_random_uuid(), $1::uuid, 'project', $2::uuid, $3::uuid, $3::uuid, 1,
			$4::uuid, $4::uuid, $5, $5,
			$6::uuid, 'iteration', $7::uuid, $8, 1, 'success', 1, 0, $5)`,
		h.tenantA, h.wsA1, h.projA, h.adminA, now, legacyEventID, legacyIterID, PlanningEventIterationChanged); err != nil {
		t.Fatalf("insert legacy sync record: %v", err)
	}
	legacyItems := listSyncItemsByEvent(t, h, projQuery+"&object_type=iteration&object_id="+legacyIterID.String())
	assertSyncAction(t, legacyEventID.String(), legacyItems[legacyEventID.String()], "", "")
	if item := legacyItems[legacyEventID.String()]; item["event_type"] != PlanningEventIterationChanged || item["status"] != SyncStatusSuccess {
		t.Fatalf("legacy PG sync item = %#v", item)
	}

	// The projection remains the current master; earlier sync snapshots stayed
	// historical and were not recomputed from current master state.
	proj := loadIterationProjection(t, pool, h.tenantA, iterID)
	if proj.State != IterationStatusCompleted || proj.ArchivedAt == "" || proj.SyncStatus != SyncStatusSuccess {
		t.Fatalf("iteration projection after lifecycle = %+v", proj)
	}
	after := listSyncItemsByEvent(t, h, projQuery+"&object_type=iteration&object_id="+iterID)
	assertSyncAction(t, iterCreateEvent, after[iterCreateEvent], SyncActionCreate, IterationStatusPlan)
}
