package collabv1

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNormalizeSyncSnapshot(t *testing.T) {
	cases := []struct {
		name       string
		eventType  string
		objectType string
		rawAction  string
		state      string
		wantAction string
		wantState  string
	}{
		{"iteration created", PlanningEventIterationChanged, "iteration", PlanningActionCreated, IterationStatusPlan, SyncActionCreate, IterationStatusPlan},
		{"iteration updated", PlanningEventIterationChanged, "iteration", PlanningActionUpdated, IterationStatusInProgress, SyncActionChange, IterationStatusInProgress},
		{"iteration scope changed", PlanningEventIterationChanged, "iteration", PlanningActionScopeChanged, IterationStatusPlan, SyncActionChange, IterationStatusPlan},
		{"iteration in progress", PlanningEventIterationChanged, "iteration", PlanningActionStateChanged, IterationStatusInProgress, SyncActionChange, IterationStatusInProgress},
		{"iteration completed", PlanningEventIterationChanged, "iteration", PlanningActionStateChanged, IterationStatusCompleted, SyncActionComplete, IterationStatusCompleted},
		{"iteration cancelled", PlanningEventIterationChanged, "iteration", PlanningActionStateChanged, IterationStatusCancelled, SyncActionCancel, IterationStatusCancelled},
		{"iteration archived", PlanningEventIterationChanged, "iteration", PlanningActionArchived, IterationStatusCompleted, SyncActionArchive, IterationStatusCompleted},
		{"release created", PlanningEventReleaseChanged, "release", PlanningActionCreated, ReleaseStatusPlan, SyncActionCreate, ReleaseStatusPlan},
		{"release published", PlanningEventReleaseChanged, "release", PlanningActionStateChanged, ReleaseStatusPublished, SyncActionChange, ReleaseStatusPublished},
		{"release closed", PlanningEventReleaseChanged, "release", PlanningActionStateChanged, ReleaseStatusClosed, SyncActionComplete, ReleaseStatusClosed},
		{"release cancelled", PlanningEventReleaseChanged, "release", PlanningActionStateChanged, ReleaseStatusCancelled, SyncActionCancel, ReleaseStatusCancelled},
		{"release archived", PlanningEventReleaseChanged, "release", PlanningActionArchived, ReleaseStatusPlan, SyncActionArchive, ReleaseStatusPlan},
		{"state changed without state", PlanningEventIterationChanged, "iteration", PlanningActionStateChanged, "", "", ""},
		{"unknown raw action", PlanningEventIterationChanged, "iteration", "deleted", IterationStatusPlan, "", ""},
		{"unknown event type", "planning.other.changed", "iteration", PlanningActionCreated, IterationStatusPlan, "", ""},
		{"object type mismatch", PlanningEventIterationChanged, "release", PlanningActionCreated, IterationStatusPlan, "", ""},
		{"empty snapshot", PlanningEventIterationChanged, "iteration", "", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action, state := normalizeSyncSnapshot(tc.eventType, tc.objectType, tc.rawAction, tc.state)
			if action != tc.wantAction || state != tc.wantState {
				t.Fatalf("normalizeSyncSnapshot() = (%q, %q), want (%q, %q)", action, state, tc.wantAction, tc.wantState)
			}
		})
	}
}

func listSyncItemsByEvent(t *testing.T, h *testHarness, query string) map[string]map[string]any {
	t.Helper()
	rec := h.do(http.MethodGet, APIPrefix+"/sync?"+query, humanP(h.memberA), "", nil)
	list := decodeSuccess(t, rec, http.StatusOK)
	out := map[string]map[string]any{}
	for _, raw := range list["items"].([]any) {
		item := raw.(map[string]any)
		out[item["event_id"].(string)] = item
	}
	return out
}

func assertSyncAction(t *testing.T, eventID string, item map[string]any, wantAction, wantState string) {
	t.Helper()
	if item == nil {
		t.Fatalf("sync record %s is missing from list", eventID)
	}
	if wantAction == "" {
		if _, present := item["action"]; present {
			t.Fatalf("sync record %s action present = %#v, want omitted", eventID, item["action"])
		}
		if _, present := item["target_state"]; present {
			t.Fatalf("sync record %s target_state present = %#v, want omitted", eventID, item["target_state"])
		}
		return
	}
	if item["action"] != wantAction || item["target_state"] != wantState {
		t.Fatalf("sync record %s action/target_state = (%#v, %#v), want (%q, %q); item=%#v",
			eventID, item["action"], item["target_state"], wantAction, wantState, item)
	}
}

func TestSyncHTTPActionSnapshotMemory(t *testing.T) {
	h, _, syncStore := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)

	// Iteration lifecycle: create, update, transition to completed, archive.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Action Sprint", "goal": "Ship actions", "start_at": "2027-01-04T00:00:00Z",
	}), writeHeaders("sync-action-iter-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	iterCreateEvent := iterData["sync_event_id"].(string)

	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Action Sprint v2",
	}), writeHeaders("sync-action-iter-update", "1"))
	iterUpdate := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterUpdateEvent := iterUpdate["sync_event_id"].(string)

	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": IterationStatusInProgress,
	}), writeHeaders("sync-action-iter-inprog", "2"))
	iterInProg := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterInProgEvent := iterInProg["sync_event_id"].(string)

	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": IterationStatusCompleted,
	}), writeHeaders("sync-action-iter-complete", "3"))
	iterComplete := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterCompleteEvent := iterComplete["sync_event_id"].(string)

	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), "", writeHeaders("sync-action-iter-archive", "4"))
	iterArchived := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	iterArchiveEvent := iterArchived["sync_event_id"].(string)

	// Cancelled iteration archive: cancel is distinguishable from a normal
	// change and archive keeps the cancelled target state.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Cancel Sprint", "start_at": "2027-02-01T00:00:00Z",
	}), writeHeaders("sync-action-cancel-create", ""))
	cancelData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	cancelID := cancelData["id"].(string)
	cancelCreateEvent := cancelData["sync_event_id"].(string)

	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+cancelID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{
		"to": IterationStatusCancelled,
	}), writeHeaders("sync-action-cancel-tr", "1"))
	cancelData = decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	cancelEvent := cancelData["sync_event_id"].(string)

	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+cancelID, humanP(h.adminA), "", writeHeaders("sync-action-cancel-archive", "2"))
	cancelArchived := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	cancelArchiveEvent := cancelArchived["sync_event_id"].(string)

	// Earlier rows keep the event-time snapshot even though the current master
	// is archived (iterID) or cancelled and archived (cancelID).
	items := listSyncItemsByEvent(t, h, projQuery+"&object_id="+iterID)
	assertSyncAction(t, iterCreateEvent, items[iterCreateEvent], SyncActionCreate, IterationStatusPlan)
	assertSyncAction(t, iterUpdateEvent, items[iterUpdateEvent], SyncActionChange, IterationStatusPlan)
	assertSyncAction(t, iterInProgEvent, items[iterInProgEvent], SyncActionChange, IterationStatusInProgress)
	assertSyncAction(t, iterCompleteEvent, items[iterCompleteEvent], SyncActionComplete, IterationStatusCompleted)
	assertSyncAction(t, iterArchiveEvent, items[iterArchiveEvent], SyncActionArchive, IterationStatusCompleted)
	for eventID, item := range items {
		if item["event_type"] != PlanningEventIterationChanged || item["object_type"] != "iteration" || item["object_id"] != iterID {
			t.Fatalf("sync item %s compat fields = %#v", eventID, item)
		}
	}

	cancelItems := listSyncItemsByEvent(t, h, projQuery+"&object_id="+cancelID)
	assertSyncAction(t, cancelCreateEvent, cancelItems[cancelCreateEvent], SyncActionCreate, IterationStatusPlan)
	assertSyncAction(t, cancelEvent, cancelItems[cancelEvent], SyncActionCancel, IterationStatusCancelled)
	assertSyncAction(t, cancelArchiveEvent, cancelItems[cancelArchiveEvent], SyncActionArchive, IterationStatusCancelled)

	// Legacy or unresolvable records omit action and target_state without
	// breaking the rest of the list contract.
	legacyID := uuid.New()
	unknownStateID := uuid.New()
	scopeShared, aerr := sharedScopeFromContract(projA)
	if aerr != nil {
		t.Fatalf("shared scope: %+v", aerr)
	}
	tenantUUID := mustUUID(t, h.tenantA)
	iterUUID := mustUUID(t, iterID)
	syncStore.PutSyncRecord(SyncRecord{
		EventID: legacyID, TenantID: tenantUUID, Scope: scopeShared, Rev: 1,
		ObjectType: "iteration", ObjectID: iterUUID, EventType: PlanningEventIterationChanged,
		SourceVersion: 99, Status: SyncStatusSuccess, UpdatedAt: now, ScheduledAt: now,
	})
	syncStore.PutSyncRecord(SyncRecord{
		EventID: unknownStateID, TenantID: tenantUUID, Scope: scopeShared, Rev: 1,
		ObjectType: "iteration", ObjectID: iterUUID, EventType: PlanningEventIterationChanged,
		SnapshotAction: PlanningActionStateChanged, SnapshotState: "",
		SourceVersion: 100, Status: SyncStatusSuccess, UpdatedAt: now, ScheduledAt: now,
	})
	legacyItems := listSyncItemsByEvent(t, h, projQuery+"&object_id="+iterID)
	assertSyncAction(t, legacyID.String(), legacyItems[legacyID.String()], "", "")
	assertSyncAction(t, unknownStateID.String(), legacyItems[unknownStateID.String()], "", "")
	if legacyItems[legacyID.String()]["event_type"] != PlanningEventIterationChanged || legacyItems[legacyID.String()]["status"] != SyncStatusSuccess {
		t.Fatalf("legacy sync item compat fields = %#v", legacyItems[legacyID.String()])
	}
}
