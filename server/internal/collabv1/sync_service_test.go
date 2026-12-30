package collabv1

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func testSyncIterationRow(t *testing.T, h *testHarness, iterID uuid.UUID, version int64, state, action string, archivedAt *time.Time) SyncEventRow {
	t.Helper()
	now := time.Date(2027, 1, 4, 5, 6, 7, 0, time.UTC)
	tenantUUID := mustUUID(t, h.tenantA)
	wsUUID := mustUUID(t, h.wsA1)
	projUUID := mustUUID(t, h.projA)
	actorUUID := mustUUID(t, h.adminA)
	meta := shared.RecordMeta{
		ID:          iterID,
		TenantID:    tenantUUID,
		ScopeKind:   shared.ScopeWorkspace,
		WorkspaceID: &wsUUID,
		ProjectID:   &projUUID,
		ScopeKey:    wsUUID,
		Rev:         version,
		CreatedBy:   actorUUID,
		UpdatedBy:   actorUUID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	// Keep the scope shape coherent with the fixture: a project scope.
	meta.ScopeKind = shared.ScopeProject
	meta.ScopeKey = projUUID
	iter := Iteration{
		RecordMeta:     meta,
		Name:           "Sprint 12",
		Goal:           "Ship sync",
		StartAt:        time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC),
		EndAt:          time.Date(2027, 1, 25, 0, 0, 0, 0, time.UTC),
		State:          state,
		RequirementIDs: []uuid.UUID{},
		SourceVersion:  version,
		ArchivedAt:     archivedAt,
	}
	spec := PlanningEventSpec{Action: action, Actor: EventActor{Type: "user", ID: actorUUID}, TraceID: "trace-sync"}
	record, aerr := newIterationEventRecord(iter, spec, version)
	if aerr != nil {
		t.Fatalf("newIterationEventRecord: %v", aerr)
	}
	return SyncEventRow{
		ID:        record.ID,
		TenantID:  record.TenantID,
		Scope:     record.Scope,
		Stream:    record.Stream,
		Seq:       record.Seq,
		Type:      record.Type,
		Source:    record.Source,
		Actor:     record.Actor,
		Refs:      record.Refs,
		Payload:   record.Payload,
		At:        record.At,
		TraceID:   record.TraceID,
		CreatedBy: record.CreatedBy,
	}
}

func TestSyncParsePlanningEventValidation(t *testing.T) {
	h := newHarness(t)
	iterID := mustUUID(t, testUUID(t, 900))
	row := testSyncIterationRow(t, h, iterID, 2, IterationStatusPlan, PlanningActionUpdated, nil)
	parsed, reject := parsePlanningSyncEvent(row)
	if reject != nil {
		t.Fatalf("valid event rejected: %+v", reject)
	}
	if parsed.ObjectType != "iteration" || parsed.ObjectID != iterID || parsed.SourceVersion != 2 || parsed.Iteration == nil {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed.Iteration.Name != "Sprint 12" || parsed.Iteration.Goal != "Ship sync" || parsed.Action != PlanningActionUpdated {
		t.Fatalf("parsed master = %+v", parsed.Iteration)
	}

	mutatePayload := func(fn func(map[string]any)) SyncEventRow {
		out := row
		var payload map[string]any
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		fn(payload)
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		out.Payload = raw
		return out
	}

	cases := []struct {
		name          string
		event         SyncEventRow
		wantCross     bool
		wantScopeDiff bool
	}{
		{
			name: "unsupported schema version",
			event: mutatePayload(func(p map[string]any) {
				p["schema_version"] = "v9.9"
			}),
		},
		{
			name: "unsupported action",
			event: mutatePayload(func(p map[string]any) {
				p["action"] = "deleted"
			}),
		},
		{
			name: "untrusted source",
			event: func() SyncEventRow {
				out := row
				out.Source = "execution"
				return out
			}(),
		},
		{
			name: "stream type mismatch",
			event: func() SyncEventRow {
				out := row
				out.Type = PlanningEventReleaseChanged
				return out
			}(),
		},
		{
			name: "cross tenant master scope",
			event: mutatePayload(func(p map[string]any) {
				master := p["master"].(map[string]any)
				scope := master["scope"].(map[string]any)
				scope["tenant_id"] = h.tenantB
				scope["scope_key"] = h.projB
			}),
			wantCross:     true,
			wantScopeDiff: true,
		},
		{
			name: "scope mismatch",
			event: mutatePayload(func(p map[string]any) {
				master := p["master"].(map[string]any)
				scope := master["scope"].(map[string]any)
				scope["kind"] = "workspace"
				scope["project_id"] = nil
				scope["scope_key"] = h.wsA1
			}),
			wantScopeDiff: true,
		},
		{
			name: "duplicate requirement ids",
			event: mutatePayload(func(p map[string]any) {
				master := p["master"].(map[string]any)
				master["requirement_ids"] = []string{h.reqA, h.reqA}
			}),
		},
		{
			name: "invalid enum and time range",
			event: mutatePayload(func(p map[string]any) {
				master := p["master"].(map[string]any)
				master["end_at"] = master["start_at"]
			}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, rej := parsePlanningSyncEvent(tc.event)
			if rej == nil {
				t.Fatalf("expected rejection")
			}
			if rej.ReasonCode == "" || rej.Reason == "" {
				t.Fatalf("reject missing reason/code: %+v", rej)
			}
			if rej.CrossTenant != tc.wantCross || rej.ScopeMismatch != tc.wantScopeDiff {
				t.Fatalf("cross=%v scope=%v, want cross=%v scope=%v (%+v)", rej.CrossTenant, rej.ScopeMismatch, tc.wantCross, tc.wantScopeDiff, rej)
			}
		})
	}
}

func TestSyncParseReleaseEventValidation(t *testing.T) {
	h := newHarness(t)
	parentID := uuid.New()
	relID := uuid.New()
	now := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	tenantUUID := mustUUID(t, h.tenantA)
	wsUUID := mustUUID(t, h.wsA1)
	projUUID := mustUUID(t, h.projA)
	actorUUID := mustUUID(t, h.adminA)
	meta := shared.RecordMeta{ID: relID, TenantID: tenantUUID, ScopeKind: shared.ScopeProject, WorkspaceID: &wsUUID, ProjectID: &projUUID, ScopeKey: projUUID, CreatedBy: actorUUID, UpdatedBy: actorUUID, UpdatedAt: now}
	rel := Release{
		RecordMeta: meta, Number: "1.2.0", Name: "Patch", Kind: ReleaseKindPatch, ParentID: &parentID,
		Main: "main", Target: "release/1.2", MustMerge: true, Content: []ReleaseContent{}, State: ReleaseStatusPlan,
		SourceVersion: 3,
	}
	record, aerr := newReleaseEventRecord(rel, PlanningEventSpec{Action: PlanningActionCreated, Actor: EventActor{Type: "user", ID: actorUUID}}, 1)
	if aerr != nil {
		t.Fatalf("newReleaseEventRecord: %v", aerr)
	}
	row := SyncEventRow{ID: record.ID, TenantID: record.TenantID, Scope: record.Scope, Stream: record.Stream, Seq: record.Seq, Type: record.Type, Source: record.Source, Actor: record.Actor, Refs: record.Refs, Payload: record.Payload, At: record.At, TraceID: record.TraceID, CreatedBy: record.CreatedBy}
	parsed, reject := parsePlanningSyncEvent(row)
	if reject != nil {
		t.Fatalf("valid release event rejected: %+v", reject)
	}
	if parsed.Release == nil || parsed.Release.ParentID == nil || *parsed.Release.ParentID != parentID || !parsed.Release.MustMerge || parsed.Release.Kind != ReleaseKindPatch {
		t.Fatalf("parsed release = %+v", parsed.Release)
	}

	rel.ParentID = nil
	badRecord, _ := newReleaseEventRecord(rel, PlanningEventSpec{Action: PlanningActionCreated, Actor: EventActor{Type: "user", ID: actorUUID}}, 2)
	badRow := row
	badRow.Payload = badRecord.Payload
	if _, rej := parsePlanningSyncEvent(badRow); rej == nil {
		t.Fatalf("patch release without parent must be rejected")
	}
}

func TestSyncBackoffStaleAndTruncate(t *testing.T) {
	want := []time.Duration{1, 2, 4, 8, 16, 16, 16}
	for i, sec := range want {
		if got := syncBackoffDelay(i + 1); got != sec*time.Second {
			t.Fatalf("attempt %d delay = %v, want %v", i+1, got, sec*time.Second)
		}
	}
	if got := syncBackoffDelay(0); got != time.Second {
		t.Fatalf("attempt 0 delay = %v", got)
	}
	reason := "missing"
	if !syncProjectionStale(&reason, 2, 2) {
		t.Fatalf("stale reason must mark stale")
	}
	if syncProjectionStale(nil, 2, 2) || !syncProjectionStale(nil, 1, 2) {
		t.Fatalf("stale comparison wrong")
	}
	truncated := truncateSyncError("reason")
	if truncated != "reason" {
		t.Fatalf("truncate short = %q", truncated)
	}
	big := ""
	for i := 0; i < syncErrorMaxLength+10; i++ {
		big += "x"
	}
	if len([]rune(truncateSyncError(big))) != syncErrorMaxLength {
		t.Fatalf("truncate long rune length = %d", len([]rune(truncateSyncError(big))))
	}
}

func newSyncMemoryHarness(t *testing.T) (*testHarness, *MemoryPlanningStore, *MemorySyncStore) {
	t.Helper()
	h := newHarness(t)
	planning := NewMemoryPlanningStore()
	syncStore := planning.SyncStore().(*MemorySyncStore)
	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:      h.dir,
		Policies:       h.policies,
		PolicyAdmin:    h.policies,
		Idempotency:    h.idem,
		Audit:          h.audit,
		Requirements:   h.reqs,
		ReleaseContent: h.contents,
		Planning:       planning,
		Sync:           syncStore,
	})
	h.rt.RegisterPolicyRoutes()
	h.rt.RegisterPlanningRoutes()
	h.rt.RegisterSyncRoutes()
	return h, planning, syncStore
}

func TestSyncHTTPContractMemory(t *testing.T) {
	h, planning, syncStore := newSyncMemoryHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	now := time.Date(2027, 3, 4, 5, 6, 7, 0, time.UTC)

	// Demand-side master creation stays on /iterations; execution-side create
	// entry points are absent.
	body := peopleJSON(t, map[string]any{
		"scope": projA, "name": "Sprint 12", "goal": "Ship sync", "start_at": "2027-01-04T00:00:00Z",
	})
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), body, writeHeaders("sync-iter-denied", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), body, writeHeaders("sync-iter-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)

	events := planning.Events()
	if len(events) != 1 {
		t.Fatalf("planning events = %d, want 1", len(events))
	}
	eventID := events[0].ID.String()
	record, aerr := syncStore.GetSyncRecordByEvent(context.Background(), events[0].ID)
	if aerr != nil {
		t.Fatalf("sync record missing after publish: %+v", aerr)
	}
	if record.Status != SyncStatusPending || record.EventID.String() != eventID || record.ObjectType != "iteration" || record.ObjectID.String() != iterID || record.SourceVersion != 1 {
		t.Fatalf("published sync record = %+v", record)
	}

	// GET /sync is member-readable for the exact scope and returns the
	// contract fields.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	list := decodeSuccess(t, rec, http.StatusOK)
	items := list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("sync list items = %d, want 1", len(items))
	}
	item := items[0].(map[string]any)
	for _, key := range []string{"event_id", "rev", "object_type", "object_id", "event_type", "source_version", "status", "attempt", "last_error", "updated_at"} {
		if _, ok := item[key]; !ok {
			t.Fatalf("sync item missing %q: %#v", key, item)
		}
	}
	if item["event_id"] != eventID || item["rev"] != float64(1) || item["status"] != SyncStatusPending || item["source_version"] != float64(1) {
		t.Fatalf("sync item = %#v", item)
	}
	// Bad filters fail closed.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery+"&status=weird", humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	// Cross-tenant scope is hidden and audited.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}), humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Guest lacks sync.read.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Retry requires permission, headers, and a reason. Member is denied;
	// reason validation happens after permission succeeds.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA), peopleJSON(t, map[string]any{"reason": "resend"}), writeHeaders("sync-retry-member", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "resend"}), map[string]string{})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "  "}), writeHeaders("sync-retry-blank", "1"))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "resend"}), writeHeaders("sync-retry-ifmatch", "2"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "resend after fix"}), writeHeaders("sync-retry-ok", "1"))
	retry := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if retry["event_id"] != eventID || retry["original_event_id"] != eventID || retry["status"] != SyncStatusPending || retry["reason"] != "resend after fix" {
		t.Fatalf("retry response = %#v", retry)
	}
	if retry["attempt"] != float64(1) || retry["scheduled_at"] == "" {
		t.Fatalf("retry response attempt/scheduled = %#v", retry)
	}
	updated, _ := syncStore.GetSyncRecordByEvent(context.Background(), events[0].ID)
	if updated.Attempt != 1 || updated.Rev != 2 || updated.Status != SyncStatusPending || updated.RetryReason == nil || *updated.RetryReason != "resend after fix" {
		t.Fatalf("retried record = %+v", updated)
	}

	// Idempotent retry replay with the same key does not increment attempt.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "resend after fix"}), writeHeaders("sync-retry-ok", "1"))
	replay := decodeSuccess(t, rec, http.StatusAccepted)["data"].(map[string]any)
	if replay["attempt"] != float64(1) {
		t.Fatalf("replayed retry attempt = %#v", replay["attempt"])
	}
	updated, _ = syncStore.GetSyncRecordByEvent(context.Background(), events[0].ID)
	if updated.Attempt != 1 || updated.Rev != 2 {
		t.Fatalf("replayed retry mutated record: %+v", updated)
	}
	// Reusing the old If-Match version with a new key conflicts and advances
	// neither the attempt count nor the record revision.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "stale rev retry"}), writeHeaders("sync-retry-stale-rev", "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	updated, _ = syncStore.GetSyncRecordByEvent(context.Background(), events[0].ID)
	if updated.Attempt != 1 || updated.Rev != 2 {
		t.Fatalf("stale retry mutated record: %+v", updated)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	list = decodeSuccess(t, rec, http.StatusOK)
	if list["items"].([]any)[0].(map[string]any)["rev"] != float64(2) {
		t.Fatalf("sync list after retry = %#v", list["items"])
	}

	// Another tenant cannot retry the event: hidden as 404.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.outsiderB), peopleJSON(t, map[string]any{"reason": "cross tenant"}), writeHeaders("sync-retry-other-tenant", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Unknown event is 404.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+uuid.NewString()+"/retry", humanP(h.adminA), peopleJSON(t, map[string]any{"reason": "missing"}), writeHeaders("sync-retry-missing", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Execution-side projection endpoints are read-only: no create or PATCH
	// route exists on the execution paths.
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		rec = h.do(method, APIPrefix+"/execution/iterations", humanP(h.adminA), "{}", writeHeaders("exec-write-iter-"+method, ""))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /execution/iterations status = %d, want 404/405; body=%s", method, rec.Code, rec.Body.String())
		}
		rec = h.do(method, APIPrefix+"/execution/releases", humanP(h.adminA), "{}", writeHeaders("exec-write-rel-"+method, ""))
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /execution/releases status = %d, want 404/405; body=%s", method, rec.Code, rec.Body.String())
		}
	}

	// Seed projections directly in the memory store to validate view shaping,
	// local defaults, stale markers, scope isolation and archived filtering.
	scopeShared, aerr := sharedScopeFromContract(projA)
	if aerr != nil {
		t.Fatalf("shared scope: %+v", aerr)
	}
	staleReason := SyncStaleMissingParent
	storyID := uuid.NewString()
	syncStore.PutIterationProjection(IterationProjection{
		ID: mustUUID(t, iterID), TenantID: mustUUID(t, h.tenantA), Scope: scopeShared, Rev: 1,
		Name: "Sprint 12", Goal: "Ship sync", RequirementIDs: []uuid.UUID{mustUUID(t, h.reqA)},
		StartAt: time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC), EndAt: time.Date(2027, 1, 25, 0, 0, 0, 0, time.UTC),
		State: IterationStatusPlan, SourceVersion: 1, SourceUpdatedAt: now, SyncStatus: SyncStatusPending,
		AppliedSourceVersion: 0, AppliedSeq: 0, ObservedSourceVersion: 1, StaleReason: &staleReason,
		Local:     map[string]any{"story_ids": []any{storyID}, "progress": map[string]any{"total": 3, "done": 1}},
		UpdatedAt: now,
	})
	archived := now
	archivedID := uuid.New()
	syncStore.PutIterationProjection(IterationProjection{
		ID: archivedID, TenantID: mustUUID(t, h.tenantA), Scope: scopeShared, Rev: 1,
		Name: "Archived", Goal: "", RequirementIDs: []uuid.UUID{},
		StartAt: time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC), EndAt: time.Date(2027, 1, 25, 0, 0, 0, 0, time.UTC),
		State: IterationStatusCompleted, SourceVersion: 4, SourceUpdatedAt: now, ArchivedAt: &archived,
		SyncStatus: SyncStatusSuccess, AppliedSourceVersion: 4, AppliedSeq: 4, ObservedSourceVersion: 4, UpdatedAt: now,
	})

	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	list = decodeSuccess(t, rec, http.StatusOK)
	items = list["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("execution iteration list = %d items, want 1 (archived hidden): %s", len(items), rec.Body.String())
	}
	execItem := items[0].(map[string]any)
	for _, key := range []string{"id", "scope", "master", "local", "stale", "stale_reason", "sync_status"} {
		if _, ok := execItem[key]; !ok {
			t.Fatalf("execution item missing %q: %#v", key, execItem)
		}
	}
	if execItem["id"] != iterID || execItem["stale"] != true || execItem["stale_reason"] != SyncStaleMissingParent || execItem["sync_status"] != SyncStatusPending {
		t.Fatalf("execution item = %#v", execItem)
	}
	master := execItem["master"].(map[string]any)
	if master["name"] != "Sprint 12" || master["goal"] != "Ship sync" || master["state"] != IterationStatusPlan || master["source_version"] != float64(1) {
		t.Fatalf("execution master = %#v", master)
	}
	if reqIDs := master["requirement_ids"].([]any); len(reqIDs) != 1 || reqIDs[0] != h.reqA {
		t.Fatalf("execution requirement_ids = %#v", reqIDs)
	}
	local := execItem["local"].(map[string]any)
	if len(local["story_ids"].([]any)) != 1 || local["story_ids"].([]any)[0] != storyID {
		t.Fatalf("local story_ids = %#v", local["story_ids"])
	}
	progress := local["progress"].(map[string]any)
	if progress["total"] != float64(3) || progress["done"] != float64(1) {
		t.Fatalf("local progress = %#v", progress)
	}
	// include_archived=true keeps history visible.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery+"&include_archived=true", humanP(h.memberA), "", nil)
	list = decodeSuccess(t, rec, http.StatusOK)
	if len(list["items"].([]any)) != 2 {
		t.Fatalf("include_archived execution iteration list = %d, want 2", len(list["items"].([]any)))
	}

	// Default local payloads when no execution-owned data exists.
	emptyID := uuid.New()
	syncStore.PutReleaseProjection(ReleaseProjection{
		ID: emptyID, TenantID: mustUUID(t, h.tenantA), Scope: scopeShared, Rev: 1,
		Number: "1.0.0", Name: "Release 1", Kind: ReleaseKindPatch, ParentID: func() *uuid.UUID { v := uuid.New(); return &v }(),
		Main: "main", Target: "release/1.0", MustMerge: true, Content: []ReleaseContent{}, State: ReleaseStatusPlan,
		SourceVersion: 2, SourceUpdatedAt: now, SyncStatus: SyncStatusSuccess, AppliedSourceVersion: 2, AppliedSeq: 2, ObservedSourceVersion: 2,
		Local: nil, UpdatedAt: now,
	})
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+projQuery, humanP(h.memberA), "", nil)
	relList := decodeSuccess(t, rec, http.StatusOK)
	relItems := relList["items"].([]any)
	if len(relItems) != 1 {
		t.Fatalf("execution release list = %d, want 1; body=%s", len(relItems), rec.Body.String())
	}
	relItem := relItems[0].(map[string]any)
	relMaster := relItem["master"].(map[string]any)
	if relMaster["number"] != "1.0.0" || relMaster["must_merge"] != true || relMaster["source_version"] != float64(2) {
		t.Fatalf("release master = %#v", relMaster)
	}
	if relMaster["parent"] != nil {
		t.Fatalf("unreadable parent should be hidden, got %#v", relMaster["parent"])
	}
	relLocal := relItem["local"].(map[string]any)
	if len(relLocal["story_ids"].([]any)) != 0 {
		t.Fatalf("release default story_ids = %#v", relLocal["story_ids"])
	}
	acceptance := relLocal["acceptance_summary"].(map[string]any)
	if acceptance["result"] != AcceptanceResultPending || acceptance["round"] != float64(1) || acceptance["updated_at"] != now.Format(RFC3339) {
		t.Fatalf("release default acceptance_summary = %#v", acceptance)
	}
	mergeBack := relLocal["merge_back"].(map[string]any)
	if mergeBack["status"] != MergeBackStatusPending || mergeBack["source"] != "release/1.0" || mergeBack["target"] != "main" || mergeBack["commit"] != nil || mergeBack["pr"] != nil || mergeBack["proof"] != nil || mergeBack["updated_at"] != nil {
		t.Fatalf("release default merge_back = %#v", mergeBack)
	}
	if relItem["stale"] != false || relItem["stale_reason"] != nil {
		t.Fatalf("fresh release stale markers = %#v", relItem)
	}
	// Cross-tenant execution scope stays hidden.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/releases?"+h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}), humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
}
