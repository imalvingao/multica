package collabv1

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/shared"
)

func pgCreateIterationHTTP(t *testing.T, h *testHarness, actor string, scope Scope, name, idem string, reqIDs []string) map[string]any {
	t.Helper()
	body := map[string]any{
		"scope":    scope,
		"name":     name,
		"start_at": "2027-01-04T00:00:00Z",
	}
	if reqIDs != nil {
		body["requirement_ids"] = reqIDs
	}
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(actor), peopleJSON(t, body), writeHeaders(idem, ""))
	return decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
}

func pgCreateReleaseHTTP(t *testing.T, h *testHarness, actor string, scope Scope, number, kind, idem string, extra map[string]any, content []map[string]any) map[string]any {
	t.Helper()
	body := map[string]any{
		"scope":   scope,
		"number":  number,
		"kind":    kind,
		"main":    "main",
		"target":  "release/" + number,
		"content": content,
	}
	for key, value := range extra {
		body[key] = value
	}
	rec := h.do(http.MethodPost, APIPrefix+"/releases", humanP(actor), peopleJSON(t, body), writeHeaders(idem, ""))
	return decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
}

func pgTenantEventCount(t *testing.T, pool *pgxpool.Pool, tenant string) (events, outbox int) {
	t.Helper()
	events = pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`, tenant)
	outbox = pgCount(t, pool, `SELECT count(*) FROM collab.outbox WHERE tenant_id = $1::uuid`, tenant)
	return events, outbox
}

func pgEventTraceCount(t *testing.T, pool *pgxpool.Pool, trace string) int {
	t.Helper()
	return pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE trace_id = $1`, trace)
}

func pgResponseTrace(t *testing.T, rec *httptest.ResponseRecorder, body map[string]any) string {
	t.Helper()
	header := rec.Header().Get(HeaderTraceID)
	if header == "" {
		t.Fatalf("response missing %s header", HeaderTraceID)
	}
	if body["trace_id"] != header {
		t.Fatalf("response trace_id = %v, header = %q", body["trace_id"], header)
	}
	return header
}

func pgSourceSequences(t *testing.T, pool *pgxpool.Pool, tenant, stream string) map[string][]int64 {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT source, seq FROM collab.event WHERE tenant_id = $1::uuid AND stream = $2 ORDER BY source ASC, seq ASC`, tenant, stream)
	if err != nil {
		t.Fatalf("query source sequences: %v", err)
	}
	defer rows.Close()
	out := map[string][]int64{}
	for rows.Next() {
		var source string
		var seq int64
		if err := rows.Scan(&source, &seq); err != nil {
			t.Fatalf("scan source sequence: %v", err)
		}
		out[source] = append(out[source], seq)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate source sequences: %v", err)
	}
	return out
}

func assertContiguousSequences(t *testing.T, source string, got []int64, want int) {
	t.Helper()
	if len(got) != want {
		t.Fatalf("source %s sequence count = %d, want %d: %v", source, len(got), want, got)
	}
	for i, seq := range got {
		if seq != int64(i+1) {
			t.Fatalf("source %s sequence[%d] = %d, want %d: %v", source, i, seq, i+1, got)
		}
	}
}

func waitForAdvisoryWaiter(t *testing.T, pool *pgxpool.Pool, onTimeout func()) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if pgCount(t, pool, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted`) > 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	onTimeout()
	t.Fatal("timed out waiting for advisory lock waiter")
}

func TestPlanningIntegrationPGSyncLockPersistenceAndConcurrency(t *testing.T) {
	h, pool, _, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}

	// Iteration: sync fact is preserved across rename and transition while
	// pending sync is tracked separately; scope change stays rejected.
	iter := pgCreateIterationHTTP(t, h, h.adminA, wsScope, "Sync locked iteration", "pg-sync-iter-create", []string{h.reqA})
	iterID := iter["id"].(string)
	if _, err := pool.Exec(ctx, `UPDATE collab.iteration SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, iterID); err != nil {
		t.Fatalf("mark iteration synced: %v", err)
	}
	var iterSyncedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT synced_at FROM collab.iteration WHERE id = $1::uuid`, iterID).Scan(&iterSyncedAt); err != nil {
		t.Fatalf("read iteration synced_at: %v", err)
	}
	rec := h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Renamed after sync"}), writeHeaders("pg-sync-iter-rename", "1"))
	renamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if renamed["rev"] != float64(2) || renamed["name"] != "Renamed after sync" {
		t.Fatalf("iteration rename response = %#v", renamed)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 2 AND name = 'Renamed after sync' AND synced_at = $2 AND sync_status = 'pending'`, iterID, iterSyncedAt); got != 1 {
		t.Fatalf("iteration after rename lost sync fact, count=%d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress}), writeHeaders("pg-sync-iter-transition", "2"))
	transitioned := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if transitioned["rev"] != float64(3) || transitioned["state"] != IterationStatusInProgress {
		t.Fatalf("iteration transition response = %#v", transitioned)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 3 AND state = 'in_progress' AND synced_at = $2 AND sync_status = 'pending'`, iterID, iterSyncedAt); got != 1 {
		t.Fatalf("iteration after transition lost sync fact, count=%d", got)
	}
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": tenantScope}), writeHeaders("pg-sync-iter-scope", "3"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("iteration locked scope field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 3 AND scope_kind = 'workspace' AND workspace_id = $2::uuid AND project_id IS NULL AND synced_at = $3 AND sync_status = 'pending'`, iterID, h.wsA1, iterSyncedAt); got != 1 {
		t.Fatalf("iteration after locked scope rejection changed, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND scope_kind = 'workspace' AND workspace_id = $2::uuid AND requirement_id = $3::uuid`, iterID, h.wsA1, h.reqA); got != 1 {
		t.Fatalf("iteration requirement edge changed after locked scope rejection, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("locked iteration scope emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Release: same sync/rename/transition/scope sequence with stored content.
	rel := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "1.0.0", "major", "pg-sync-rel-create", map[string]any{"name": "Sync locked release"}, []map[string]any{{"kind": "change", "id": h.reqA}})
	relID := rel["id"].(string)
	if _, err := pool.Exec(ctx, `UPDATE collab.release SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, relID); err != nil {
		t.Fatalf("mark release synced: %v", err)
	}
	var relSyncedAt time.Time
	if err := pool.QueryRow(ctx, `SELECT synced_at FROM collab.release WHERE id = $1::uuid`, relID).Scan(&relSyncedAt); err != nil {
		t.Fatalf("read release synced_at: %v", err)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+relID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Renamed release after sync"}), writeHeaders("pg-sync-rel-rename", "1"))
	relRenamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if relRenamed["rev"] != float64(2) || relRenamed["name"] != "Renamed release after sync" {
		t.Fatalf("release rename response = %#v", relRenamed)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 2 AND name = 'Renamed release after sync' AND synced_at = $2 AND sync_status = 'pending'`, relID, relSyncedAt); got != 1 {
		t.Fatalf("release after rename lost sync fact, count=%d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+relID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": ReleaseStatusInDevelopment}), writeHeaders("pg-sync-rel-transition", "2"))
	relTransitioned := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if relTransitioned["rev"] != float64(3) || relTransitioned["state"] != ReleaseStatusInDevelopment {
		t.Fatalf("release transition response = %#v", relTransitioned)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 3 AND state = 'in_development' AND synced_at = $2 AND sync_status = 'pending'`, relID, relSyncedAt); got != 1 {
		t.Fatalf("release after transition lost sync fact, count=%d", got)
	}
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+relID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": tenantScope}), writeHeaders("pg-sync-rel-scope", "3"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("release locked scope field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 3 AND scope_kind = 'workspace' AND workspace_id = $2::uuid AND project_id IS NULL AND synced_at = $3 AND sync_status = 'pending'`, relID, h.wsA1, relSyncedAt); got != 1 {
		t.Fatalf("release after locked scope rejection changed, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid AND kind = 'change' AND ref_id = $2::uuid AND scope_kind = 'workspace' AND workspace_id = $3::uuid`, relID, h.reqA, h.wsA1); got != 1 {
		t.Fatalf("release content edge changed after locked scope rejection, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("locked release scope emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Sync-vs-PATCH race: an external transaction sets synced_at while holding
	// the planning advisory lock. The PATCH passes its pre-lock snapshot, waits
	// for the lock, then rechecks synced_at under the row lock and rejects.
	raceIter := pgCreateIterationHTTP(t, h, h.adminA, wsScope, "Concurrent sync iteration", "pg-race-iter-create", nil)
	raceIterID := raceIter["id"].(string)
	iterUUID := mustUUID(t, raceIterID)
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin external sync tx: %v", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('collab.planning.iteration:' || $1::text, 0))`, iterUUID.String()); err != nil {
		t.Fatalf("lock iteration planning advisory: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE collab.iteration SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, raceIterID); err != nil {
		t.Fatalf("uncommitted synced_at update: %v", err)
	}
	scopeRaw := planningRawJSON(t, tenantScope)
	type patchOutcome struct {
		view IterationView
		aerr *Error
	}
	done := make(chan patchOutcome, 1)
	go func() {
		view, aerr := h.rt.planning.PatchIteration(context.Background(), planningUser(h.tenantA, h.adminA), wsScope, iterUUID, IterationPatchRequest{Scope: scopeRaw}, 1)
		done <- patchOutcome{view: view, aerr: aerr}
	}()
	waitForAdvisoryWaiter(t, pool, func() { _ = tx.Rollback(ctx) })
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit external sync tx: %v", err)
	}
	committed = true
	var outcome patchOutcome
	select {
	case outcome = <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent iteration PATCH did not return after sync commit")
	}
	if outcome.aerr == nil || outcome.aerr.Status != http.StatusBadRequest || outcome.aerr.Code != CodeInvalidField || outcome.aerr.Field != "scope" {
		t.Fatalf("concurrent iteration scope PATCH = %+v, want 400 INVALID_FIELD(field=scope)", outcome.aerr)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace' AND synced_at IS NOT NULL AND sync_status = 'success'`, raceIterID); got != 1 {
		t.Fatalf("concurrent iteration scope PATCH mutated row, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("concurrent iteration scope PATCH emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	raceRel := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "1.1.0", "major", "pg-race-rel-create", nil, []map[string]any{})
	raceRelID := raceRel["id"].(string)
	relUUID := mustUUID(t, raceRelID)
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	tx2, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin external release sync tx: %v", err)
	}
	committed2 := false
	defer func() {
		if !committed2 {
			_ = tx2.Rollback(ctx)
		}
	}()
	if _, err := tx2.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('collab.release.parent:' || $1::text, 0))`, h.tenantA); err != nil {
		t.Fatalf("lock release parent advisory: %v", err)
	}
	if _, err := tx2.Exec(ctx, `UPDATE collab.release SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, raceRelID); err != nil {
		t.Fatalf("uncommitted release synced_at update: %v", err)
	}
	type releasePatchOutcome struct {
		view ReleaseView
		aerr *Error
	}
	relDone := make(chan releasePatchOutcome, 1)
	relScopeRaw := planningRawJSON(t, tenantScope)
	go func() {
		view, aerr := h.rt.planning.PatchRelease(context.Background(), planningUser(h.tenantA, h.adminA), wsScope, relUUID, ReleasePatchRequest{Scope: relScopeRaw}, 1)
		relDone <- releasePatchOutcome{view: view, aerr: aerr}
	}()
	waitForAdvisoryWaiter(t, pool, func() { _ = tx2.Rollback(ctx) })
	if err := tx2.Commit(ctx); err != nil {
		t.Fatalf("commit external release sync tx: %v", err)
	}
	committed2 = true
	var relOutcome releasePatchOutcome
	select {
	case relOutcome = <-relDone:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent release PATCH did not return after sync commit")
	}
	if relOutcome.aerr == nil || relOutcome.aerr.Status != http.StatusBadRequest || relOutcome.aerr.Code != CodeInvalidField || relOutcome.aerr.Field != "scope" {
		t.Fatalf("concurrent release scope PATCH = %+v, want 400 INVALID_FIELD(field=scope)", relOutcome.aerr)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace' AND synced_at IS NOT NULL AND sync_status = 'success'`, raceRelID); got != 1 {
		t.Fatalf("concurrent release scope PATCH mutated row, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("concurrent release scope PATCH emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
}

func TestPlanningIntegrationPGAssociationValidationAndReverseEdges(t *testing.T) {
	h, pool, _, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}

	// Real PG requirement reader resolves non-empty associations into the
	// committed master, association row and event payload.
	iter := pgCreateIterationHTTP(t, h, h.adminA, wsScope, "Association iteration", "pg-assoc-iter-create", []string{h.reqA})
	iterID := iter["id"].(string)
	if ids := iter["requirement_ids"].([]any); len(ids) != 1 || ids[0] != h.reqA {
		t.Fatalf("iteration requirement_ids = %#v", iter["requirement_ids"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid AND scope_kind = 'workspace' AND workspace_id = $3::uuid`, iterID, h.reqA, h.wsA1); got != 1 {
		t.Fatalf("iteration requirement row count = %d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 1 AND payload->'master'->'requirement_ids'->>0 = $2`, "iteration:"+iterID, h.reqA); got != 1 {
		t.Fatalf("iteration event requirement_ids count = %d", got)
	}
	if got := h.reqs.callCount(); got != 0 {
		t.Fatalf("PG harness stub requirement reader calls = %d, want 0 (real reader required)", got)
	}

	// Cross-tenant requirement references are hidden with 404 and leave no rows.
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "name": "Cross tenant requirement", "start_at": "2027-01-04T00:00:00Z",
		"requirement_ids": []string{h.reqB},
	}), writeHeaders("pg-assoc-iter-xtenant", ""))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE name = 'Cross tenant requirement'`); got != 0 {
		t.Fatalf("cross-tenant requirement created iteration rows = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("cross-tenant requirement emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Removing an associated requirement after the association leaves the
	// stored set visible to replacement attempts only as a denied mutation.
	stored := pgCreateIterationHTTP(t, h, h.adminA, wsScope, "Stored requirement iteration", "pg-assoc-iter-stored", []string{h.reqA2})
	storedID := stored["id"].(string)
	if _, err := pool.Exec(ctx, `DELETE FROM collab.requirement WHERE id = $1::uuid`, h.reqA2); err != nil {
		t.Fatalf("delete associated requirement fixture: %v", err)
	}
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "name": "Deleted requirement create", "start_at": "2027-01-04T00:00:00Z",
		"requirement_ids": []string{h.reqA2},
	}), writeHeaders("pg-assoc-iter-deleted-create", ""))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+storedID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA}}), writeHeaders("pg-assoc-iter-deleted-replace", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1`, storedID); got != 1 {
		t.Fatalf("denied replacement mutated stored iteration rev, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, storedID, h.reqA2); got != 1 {
		t.Fatalf("denied replacement dropped hidden stored requirement, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE name = 'Deleted requirement create'`); got != 0 {
		t.Fatalf("deleted requirement create left rows = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("deleted requirement writes emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Release referencing an iteration: stored content and reverse release edge
	// both block iteration/release scope changes inside the transaction.
	release := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "1.0.0", "major", "pg-assoc-rel-create", nil, []map[string]any{{"kind": "iteration", "id": iterID}})
	releaseID := release["id"].(string)
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+releaseID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-assoc-rel-scope", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace'`, releaseID); got != 1 {
		t.Fatalf("release scope mismatch mutated master, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid AND kind = 'iteration' AND ref_id = $2::uuid AND scope_kind = 'workspace'`, releaseID, iterID); got != 1 {
		t.Fatalf("release scope mismatch mutated content edge, count=%d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-assoc-iter-reverse-scope", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace'`, iterID); got != 1 {
		t.Fatalf("iteration scope mismatch mutated master, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND scope_kind = 'workspace'`, iterID); got != 1 {
		t.Fatalf("iteration scope mismatch rewrote stored requirement scope, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace'`, releaseID); got != 1 {
		t.Fatalf("iteration scope mismatch mutated referencing release, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("rejected reverse-edge scope changes emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Parent release scope change is blocked by a child release edge inside the
	// transaction, with no partial writes.
	parent := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "2.0.0", "major", "pg-assoc-parent-create", nil, []map[string]any{})
	parentID := parent["id"].(string)
	child := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "2.0.1", "patch", "pg-assoc-child-create", map[string]any{"parent": parentID}, []map[string]any{})
	childID := child["id"].(string)
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+parentID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-assoc-parent-scope", "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace' AND parent_id IS NULL`, parentID); got != 1 {
		t.Fatalf("parent scope mismatch mutated parent, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_kind = 'workspace' AND parent_id = $2::uuid`, childID, parentID); got != 1 {
		t.Fatalf("parent scope mismatch mutated child, count=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("rejected parent scope change emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
}

func TestPlanningIntegrationPGReleaseContentIsolationAndFiltering(t *testing.T) {
	h, pool, planningStore, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	projA := h.projAScope()
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}

	baseA := testUUID(t, 301)
	storyA := testUUID(t, 303)
	fixA := testUUID(t, 304)
	basePriv := testUUID(t, 305)
	h.contents.add("baseline", mustUUID(t, baseA), projA, "draft", 3, PermBaselineRead)
	h.contents.add("story", mustUUID(t, storyA), projA, "draft", 3, PermStoryRead)
	h.contents.add("fix", mustUUID(t, fixA), projA, "draft", 3, PermRequirementRead)
	h.contents.add("baseline", mustUUID(t, basePriv), projPriv, "active", 2, PermBaselineRead)

	iterProj := pgCreateIterationHTTP(t, h, h.adminA, projA, "Content iteration", "pg-content-iter-create", nil)
	iterProjID := iterProj["id"].(string)

	allKinds := pgCreateReleaseHTTP(t, h, h.adminA, projA, "10.0.0", "major", "pg-content-all-kinds", nil, []map[string]any{
		{"kind": "baseline", "id": baseA},
		{"kind": "change", "id": h.reqA},
		{"kind": "story", "id": storyA},
		{"kind": "fix", "id": fixA},
		{"kind": "iteration", "id": iterProjID},
	})
	allID := allKinds["id"].(string)
	if items := allKinds["content"].([]any); len(items) != 5 {
		t.Fatalf("all content kinds response = %#v", allKinds["content"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, allID); got != 5 {
		t.Fatalf("all content kinds persisted rows = %d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 1 AND payload->'parent_refs'->'baselines'->>0 = $2 AND payload->'parent_refs'->'changes'->>0 = $3 AND payload->'parent_refs'->'stories'->>0 = $4 AND payload->'parent_refs'->'iterations'->>0 = $5`, "release:"+allID, baseA, h.reqA, storyA, iterProjID); got != 1 {
		t.Fatalf("all content kinds event parent_refs count = %d", got)
	}

	// Cross-tenant and out-of-scope content are rejected inside the create
	// transaction without leaving rows, events or outbox records.
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	rec := h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "10.0.1", "kind": "major", "main": "main", "target": "release/10.0.1",
		"content": []map[string]any{{"kind": "change", "id": h.reqB}},
	}), writeHeaders("pg-content-xtenant", ""))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "10.0.2", "kind": "major", "main": "main", "target": "release/10.0.2",
		"content": []map[string]any{{"kind": "baseline", "id": basePriv}},
	}), writeHeaders("pg-content-scope-mismatch", ""))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE number IN ('10.0.1', '10.0.2')`); got != 0 {
		t.Fatalf("rejected content releases left rows = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("rejected content releases emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// Workspace release with a readable and a private content reference: lead
	// filters hidden content on detail, list and write responses; stored rows
	// stay intact and replacement of the hidden set is denied.
	wsRelease := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "11.0.0", "major", "pg-content-ws-create", map[string]any{"name": "Filtered release"}, []map[string]any{
		{"kind": "change", "id": h.reqA},
		{"kind": "change", "id": h.reqPriv},
	})
	wsReleaseID := wsRelease["id"].(string)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, wsReleaseID); got != 2 {
		t.Fatalf("workspace release stored content rows = %d", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsReleaseID, humanP(h.leadA), "", nil)
	leadDetail := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := leadDetail["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
		t.Fatalf("lead release detail content = %#v", leadDetail["content"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsReleaseID, humanP(h.adminA), "", nil)
	adminDetail := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := adminDetail["content"].([]any); len(items) != 2 {
		t.Fatalf("admin release detail content = %#v", adminDetail["content"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(wsScope), humanP(h.leadA), "", nil)
	foundLead := false
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == wsReleaseID {
			foundLead = true
			if items := item["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
				t.Errorf("lead release list content = %#v", item["content"])
			}
		}
	}
	if !foundLead {
		t.Fatalf("lead release list missing workspace release")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(wsScope), humanP(h.adminA), "", nil)
	foundAdmin := false
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == wsReleaseID {
			foundAdmin = true
			if items := item["content"].([]any); len(items) != 2 {
				t.Errorf("admin release list content = %#v", item["content"])
			}
		}
	}
	if !foundAdmin {
		t.Fatalf("admin release list missing workspace release")
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsReleaseID, humanP(h.leadA), peopleJSON(t, map[string]any{"name": "Lead rename"}), writeHeaders("pg-content-lead-rename", "1"))
	leadRenamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := leadRenamed["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
		t.Fatalf("lead write response content = %#v", leadRenamed["content"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 2 AND name = 'Lead rename'`, wsReleaseID); got != 1 {
		t.Fatalf("lead rename release row count = %d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, wsReleaseID); got != 2 {
		t.Fatalf("lead rename dropped hidden stored content, rows=%d", got)
	}
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsReleaseID, humanP(h.leadA), peopleJSON(t, map[string]any{
		"content": []map[string]any{{"kind": "change", "id": h.reqA}},
	}), writeHeaders("pg-content-lead-replace", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 2`, wsReleaseID); got != 1 {
		t.Fatalf("denied lead replacement mutated release, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, wsReleaseID); got != 2 {
		t.Fatalf("denied lead replacement changed stored content, rows=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("denied lead replacement emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsReleaseID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Admin rename"}), writeHeaders("pg-content-admin-rename", "2"))
	adminRenamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := adminRenamed["content"].([]any); len(items) != 2 {
		t.Fatalf("admin write response content = %#v", adminRenamed["content"])
	}

	// Losing verification for a stored reference hides it from every read and
	// blocks replacement until the reader can verify the stored set again.
	h.contents.remove("change", mustUUID(t, h.reqA))
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsReleaseID, humanP(h.leadA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["content"].([]any); len(items) != 0 {
		t.Fatalf("lead detail exposed unverifiable content = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsReleaseID, humanP(h.adminA), "", nil)
	adminRevoked := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := adminRevoked["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqPriv {
		t.Fatalf("admin detail after reader revocation = %#v", adminRevoked["content"])
	}
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsReleaseID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"content": []map[string]any{{"kind": "change", "id": h.reqPriv}},
	}), writeHeaders("pg-content-admin-replace-unverified", "3"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 3`, wsReleaseID); got != 1 {
		t.Fatalf("unverified stored set replacement mutated release, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, wsReleaseID); got != 2 {
		t.Fatalf("unverified stored set replacement deleted content, rows=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("unverified stored set replacement emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
	h.contents.add("change", mustUUID(t, h.reqA), projA, "draft", 3, PermChangeRead)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsReleaseID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"content": []map[string]any{{"kind": "change", "id": h.reqPriv}},
	}), writeHeaders("pg-content-admin-replace", "3"))
	adminReplaced := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if items := adminReplaced["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqPriv {
		t.Fatalf("admin replacement content = %#v", adminReplaced["content"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid AND kind = 'change' AND ref_id = $2::uuid`, wsReleaseID, h.reqPriv); got != 1 {
		t.Fatalf("admin replacement persisted content count = %d", got)
	}

	// Parent references are filtered on read list/detail and write responses,
	// while the stored relationship is preserved.
	privateParent := pgCreateReleaseHTTP(t, h, h.adminA, projPriv, "13.0.0", "major", "pg-content-private-parent", nil, []map[string]any{})
	privateParentID := privateParent["id"].(string)
	wsChild := pgCreateReleaseHTTP(t, h, h.adminA, wsScope, "13.0.1", "temp", "pg-content-ws-child", map[string]any{"parent": privateParentID}, []map[string]any{{"kind": "change", "id": h.reqA}})
	wsChildID := wsChild["id"].(string)
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsChildID, humanP(h.leadA), "", nil)
	leadChild := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if leadChild["parent"] != nil {
		t.Fatalf("lead child detail exposed unreadable parent = %v", leadChild["parent"])
	}
	if items := leadChild["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
		t.Fatalf("lead child detail content = %#v", leadChild["content"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases/"+wsChildID, humanP(h.adminA), "", nil)
	adminChild := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if adminChild["parent"] != privateParentID {
		t.Fatalf("admin child detail parent = %v, want %s", adminChild["parent"], privateParentID)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+h.scopeQuery(wsScope), humanP(h.leadA), "", nil)
	foundChild := false
	for _, raw := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		item := raw.(map[string]any)
		if item["id"] == wsChildID {
			foundChild = true
			if item["parent"] != nil {
				t.Errorf("lead child list exposed unreadable parent = %v", item["parent"])
			}
			if items := item["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
				t.Errorf("lead child list content = %#v", item["content"])
			}
		}
	}
	if !foundChild {
		t.Fatalf("lead release list missing workspace child")
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsChildID, humanP(h.leadA), peopleJSON(t, map[string]any{"name": "Lead child rename"}), writeHeaders("pg-content-lead-child-rename", "1"))
	leadChildRenamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if leadChildRenamed["parent"] != nil {
		t.Fatalf("lead child write response exposed unreadable parent = %v", leadChildRenamed["parent"])
	}
	if items := leadChildRenamed["content"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != h.reqA {
		t.Fatalf("lead child write response content = %#v", leadChildRenamed["content"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND parent_id = $2::uuid`, wsChildID, privateParentID); got != 1 {
		t.Fatalf("lead child rename cleared stored parent, count=%d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+wsChildID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Admin child rename"}), writeHeaders("pg-content-admin-child-rename", "2"))
	adminChildRenamed := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if adminChildRenamed["parent"] != privateParentID {
		t.Fatalf("admin child write response parent = %v, want %s", adminChildRenamed["parent"], privateParentID)
	}

	// A missing external content reader fails closed inside the PG transaction
	// for unverified external writes while local iteration references stay valid.
	nilReaderService := NewPlanningService(h.rt.Authorizer(), planningStore, NewPGRequirementReader(pool), nil, func() time.Time { return time.Now().UTC() })
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	_, aerr := nilReaderService.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "14.0.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/14.0.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	})
	if aerr == nil || aerr.Status != http.StatusInternalServerError || aerr.Code != CodeInternal {
		t.Fatalf("nil content reader release create = %+v, want 500 INTERNAL", aerr)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE number = '14.0.0'`); got != 0 {
		t.Fatalf("nil content reader create left rows = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("nil content reader create emitted events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
	if _, aerr := nilReaderService.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope:   &projA,
		Number:  planningRawJSON(t, "14.1.0"),
		Kind:    planningRawJSON(t, "major"),
		Main:    planningRawJSON(t, "main"),
		Target:  planningRawJSON(t, "release/14.1.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "iteration", "id": iterProjID}}),
	}); aerr != nil {
		t.Fatalf("nil content reader iteration-only release = %+v", aerr)
	}
}

func TestPlanningIntegrationPGEventSequencesTraceAndOutboxRollback(t *testing.T) {
	h, pool, planningStore, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	tenantUUID := mustUUID(t, h.tenantA)

	// Every planning write response trace is persisted on its event and is
	// retrievable by trace_id. Iteration stream demand sequence stays contiguous.
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "name": "Trace iteration", "start_at": "2027-01-04T00:00:00Z", "requirement_ids": []string{h.reqA},
	}), writeHeaders("pg-event-iter-create", ""))
	iterCreated := decodeSuccess(t, rec, http.StatusCreated)
	iterTrace := pgResponseTrace(t, rec, iterCreated)
	iterID := iterCreated["data"].(map[string]any)["id"].(string)
	if got := pgEventTraceCount(t, pool, iterTrace); got != 1 {
		t.Fatalf("iteration create trace event count = %d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Trace iteration renamed"}), writeHeaders("pg-event-iter-patch", "1"))
	iterPatched := decodeSuccess(t, rec, http.StatusOK)
	iterPatchTrace := pgResponseTrace(t, rec, iterPatched)
	if got := pgEventTraceCount(t, pool, iterPatchTrace); got != 1 {
		t.Fatalf("iteration patch trace event count = %d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+iterID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress}), writeHeaders("pg-event-iter-transition", "2"))
	iterTransitioned := decodeSuccess(t, rec, http.StatusOK)
	iterTransitionTrace := pgResponseTrace(t, rec, iterTransitioned)
	if got := pgEventTraceCount(t, pool, iterTransitionTrace); got != 1 {
		t.Fatalf("iteration transition trace event count = %d", got)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), "", writeHeaders("pg-event-iter-archive", "3"))
	iterArchived := decodeSuccess(t, rec, http.StatusOK)
	iterArchiveTrace := pgResponseTrace(t, rec, iterArchived)
	if got := pgEventTraceCount(t, pool, iterArchiveTrace); got != 1 {
		t.Fatalf("iteration archive trace event count = %d", got)
	}

	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "number": "20.0.0", "name": "Trace release", "kind": "major", "main": "main", "target": "release/20.0.0", "content": []map[string]any{},
	}), writeHeaders("pg-event-rel-create", ""))
	relCreated := decodeSuccess(t, rec, http.StatusCreated)
	relTrace := pgResponseTrace(t, rec, relCreated)
	relID := relCreated["data"].(map[string]any)["id"].(string)
	if got := pgEventTraceCount(t, pool, relTrace); got != 1 {
		t.Fatalf("release create trace event count = %d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+relID, humanP(h.adminA), peopleJSON(t, map[string]any{"name": "Trace release renamed"}), writeHeaders("pg-event-rel-patch", "1"))
	relPatched := decodeSuccess(t, rec, http.StatusOK)
	relPatchTrace := pgResponseTrace(t, rec, relPatched)
	if got := pgEventTraceCount(t, pool, relPatchTrace); got != 1 {
		t.Fatalf("release patch trace event count = %d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+relID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": ReleaseStatusInDevelopment}), writeHeaders("pg-event-rel-transition", "2"))
	relTransitioned := decodeSuccess(t, rec, http.StatusOK)
	relTransitionTrace := pgResponseTrace(t, rec, relTransitioned)
	if got := pgEventTraceCount(t, pool, relTransitionTrace); got != 1 {
		t.Fatalf("release transition trace event count = %d", got)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/releases/"+relID, humanP(h.adminA), "", writeHeaders("pg-event-rel-archive", "3"))
	relArchived := decodeSuccess(t, rec, http.StatusOK)
	relArchiveTrace := pgResponseTrace(t, rec, relArchived)
	if got := pgEventTraceCount(t, pool, relArchiveTrace); got != 1 {
		t.Fatalf("release archive trace event count = %d", got)
	}

	iterStream := "iteration:" + iterID
	seqs := pgSourceSequences(t, pool, h.tenantA, iterStream)
	assertContiguousSequences(t, "demand", seqs["demand"], 4)
	// Same stream, second producer source: execution sequences are independent
	// and start at 1 while demand stays contiguous.
	adminUUID := mustUUID(t, h.adminA)
	tenantScope := shared.Scope{Kind: shared.ScopeTenant, TenantID: tenantUUID, ScopeKey: tenantUUID}
	for i := 0; i < 2; i++ {
		execSeq := int64(i + 1)
		execTrace := fmt.Sprintf("exec-trace-%d", execSeq)
		aerr := planningStore.withTx(ctx, func(tx pgx.Tx) *Error {
			seq, aerr := nextStreamSeq(ctx, tx, tenantUUID, "execution", iterStream)
			if aerr != nil {
				return aerr
			}
			if seq != execSeq {
				return ErrInternal()
			}
			return insertPlanningEvent(ctx, tx, planningEventRecord{
				ID: uuid.New(), TenantID: tenantUUID, Scope: tenantScope, Stream: iterStream, Seq: seq,
				Type: "planning.synthetic", Actor: []byte(`{"kind":"agent"}`), Refs: []byte(`{"iterations":[]}`),
				Payload: []byte(`{}`), At: time.Now().UTC(), CreatedBy: adminUUID, TraceID: execTrace, Source: "execution",
			})
		})
		if aerr != nil {
			t.Fatalf("insert synthetic execution event %d: %+v", execSeq, aerr)
		}
	}
	seqs = pgSourceSequences(t, pool, h.tenantA, iterStream)
	assertContiguousSequences(t, "demand", seqs["demand"], 4)
	assertContiguousSequences(t, "execution", seqs["execution"], 2)
	if got := pgEventTraceCount(t, pool, "exec-trace-2"); got != 1 {
		t.Fatalf("execution trace lookup count = %d", got)
	}

	// Concurrent transactions allocate per-source sequences without duplicates
	// or gaps on one shared stream.
	concurrentStream := "concurrent:" + uuid.NewString()
	const goroutinesPerSource = 6
	const roundsPerGoroutine = 4
	type allocError struct {
		source string
		err    string
	}
	errCh := make(chan allocError, goroutinesPerSource*2*roundsPerGoroutine)
	var wg sync.WaitGroup
	for g := 0; g < goroutinesPerSource*2; g++ {
		source := PlanningSourceDemand
		if g%2 == 1 {
			source = "execution"
		}
		wg.Add(1)
		go func(source string) {
			defer wg.Done()
			for i := 0; i < roundsPerGoroutine; i++ {
				aerr := planningStore.withTx(ctx, func(tx pgx.Tx) *Error {
					seq, aerr := nextStreamSeq(ctx, tx, tenantUUID, source, concurrentStream)
					if aerr != nil {
						return aerr
					}
					return insertPlanningEvent(ctx, tx, planningEventRecord{
						ID: uuid.New(), TenantID: tenantUUID, Scope: tenantScope, Stream: concurrentStream, Seq: seq,
						Type: "planning.synthetic", Actor: []byte(`{"kind":"agent"}`), Refs: []byte(`{"iterations":[]}`),
						Payload: []byte(`{}`), At: time.Now().UTC(), CreatedBy: adminUUID, Source: source,
						TraceID: fmt.Sprintf("concurrent-%s-%d", source, seq),
					})
				})
				if aerr != nil {
					errCh <- allocError{source: source, err: fmt.Sprintf("%d/%s: %s", aerr.Status, aerr.Code, aerr.Message)}
					return
				}
			}
		}(source)
	}
	wg.Wait()
	close(errCh)
	for allocErr := range errCh {
		t.Fatalf("concurrent allocator %s failed: %s", allocErr.source, allocErr.err)
	}
	concurrentSeqs := pgSourceSequences(t, pool, h.tenantA, concurrentStream)
	wantPerSource := goroutinesPerSource * roundsPerGoroutine
	assertContiguousSequences(t, "demand", concurrentSeqs["demand"], wantPerSource)
	assertContiguousSequences(t, "execution", concurrentSeqs["execution"], wantPerSource)
	if len(concurrentSeqs) != 2 {
		t.Fatalf("concurrent stream sources = %#v", concurrentSeqs)
	}
	if got := pgEventTraceCount(t, pool, "concurrent-demand-1"); got != 1 {
		t.Fatalf("concurrent trace lookup count = %d", got)
	}

	// Outbox insert failure rolls back master, association rows, rev, event and
	// outbox writes together. The trigger is scoped to this fixture tenant.
	rollbackIter := pgCreateIterationHTTP(t, h, h.adminA, wsScope, "Rollback target", "pg-event-rollback-create", []string{h.reqA})
	rollbackID := rollbackIter["id"].(string)
	suffix := strings.ReplaceAll(h.tenantA, "-", "")
	fnName := "t05a_fail_outbox_" + suffix
	trgName := "t05a_fail_outbox_trg_" + suffix
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE OR REPLACE FUNCTION collab.%s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.tenant_id = '%s'::uuid THEN
				RAISE EXCEPTION 'injected outbox failure';
			END IF;
			RETURN NEW;
		END;
		$$`, fnName, h.tenantA)); err != nil {
		t.Fatalf("create outbox failure function: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`CREATE TRIGGER %s BEFORE INSERT ON collab.outbox FOR EACH ROW EXECUTE FUNCTION collab.%s()`, trgName, fnName)); err != nil {
		t.Fatalf("create outbox failure trigger: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON collab.outbox`, trgName))
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fnName))
	})
	iterBefore := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA)
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsScope, "name": "Outbox failure create", "start_at": "2027-01-04T00:00:00Z", "requirement_ids": []string{h.reqA},
	}), writeHeaders("pg-event-outbox-create-fail", ""))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != iterBefore {
		t.Fatalf("outbox failure create left iteration rows: %d, want %d", got, iterBefore)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE name = 'Outbox failure create'`); got != 0 {
		t.Fatalf("outbox failure create left named row = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("outbox failure create left events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+rollbackID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Outbox failure patch", "requirement_ids": []string{h.reqA2},
	}), writeHeaders("pg-event-outbox-patch-fail", "1"))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND name = 'Rollback target'`, rollbackID); got != 1 {
		t.Fatalf("outbox failure patch mutated iteration, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, rollbackID, h.reqA); got != 1 {
		t.Fatalf("outbox failure patch changed association rows: reqA count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, rollbackID, h.reqA2); got != 0 {
		t.Fatalf("outbox failure patch left replacement association rows = %d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("outbox failure patch left events/outbox: %d/%d, want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON collab.outbox`, trgName)); err != nil {
		t.Fatalf("drop outbox failure trigger: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS collab.%s()`, fnName)); err != nil {
		t.Fatalf("drop outbox failure function: %v", err)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+rollbackID, humanP(h.adminA), peopleJSON(t, map[string]any{
		"name": "Outbox recovered patch", "requirement_ids": []string{h.reqA2},
	}), writeHeaders("pg-event-outbox-recovered", "1"))
	recovered := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if recovered["rev"] != float64(2) || len(recovered["requirement_ids"].([]any)) != 1 || recovered["requirement_ids"].([]any)[0] != h.reqA2 {
		t.Fatalf("recovered patch response = %#v", recovered)
	}
}

func TestPlanningIntegrationPGPolicyScopeCoverage(t *testing.T) {
	h, pool, _, _ := newPlanningPGHarness(t)
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	projA := h.projAScope()
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}

	rec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": wsA1, "action": "iteration.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}), writeHeaders("pg-pol-scope-ws", ""))
	wsPolicy := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	wsPolicyID := wsPolicy["id"].(string)

	requirePGDenied := func(id, idem string, wantStatus int, wantCode string, oldScope, newScope Scope, rev int) {
		t.Helper()
		h.audit.Reset()
		rec := h.do(http.MethodPatch, APIPrefix+"/policies/"+id, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": newScope}), writeHeaders(idem, fmt.Sprintf("%d", rev)))
		assertError(t, rec, wantStatus, wantCode)
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND tenant_id = $2::uuid AND rev = $3 AND scope_kind = $4 AND workspace_id IS NOT DISTINCT FROM $5::uuid AND project_id IS NOT DISTINCT FROM $6::uuid`,
			id, h.tenantA, rev, string(oldScope.Kind), nullableUUIDArg(oldScope.WorkspaceID), nullableUUIDArg(oldScope.ProjectID)); got != 1 {
			t.Fatalf("denied scope update mutated policy row, matching rows=%d", got)
		}
		for _, a := range h.audit.Records() {
			if a.Action == string(PermPolicyManage) && a.Result == "success" && a.TargetID == id {
				t.Errorf("denied PG scope update wrote success audit: %#v", a)
			}
		}
		if wantCode == CodeScopeMismatch {
			var denied bool
			for _, a := range h.audit.Records() {
				if a.Action == string(PermPolicyManage) && a.Result == "denied" && a.ReasonCode == CodeScopeMismatch && a.TargetID == id {
					denied = true
					if a.Metadata["old_scope"] != oldScope.ScopeKey() || a.Metadata["new_scope"] != newScope.ScopeKey() {
						t.Errorf("PG scope denial audit metadata = %#v", a.Metadata)
					}
				}
			}
			if !denied {
				t.Errorf("PG scope denial audit missing: %#v", h.audit.Records())
			}
		}
	}

	// Workspace -> project narrowing and cross-workspace moves are rejected
	// with SCOPE_MISMATCH before any PG update; the row and rev stay intact.
	requirePGDenied(wsPolicyID, "pg-pol-scope-narrow", http.StatusUnprocessableEntity, CodeScopeMismatch, wsA1, projA, 1)
	requirePGDenied(wsPolicyID, "pg-pol-scope-cross-ws", http.StatusUnprocessableEntity, CodeScopeMismatch, wsA1, wsA2, 1)
	// Missing project and cross-tenant scopes stay hidden as 404.
	missingProject := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: testUUID(t, 8802)}
	requirePGDenied(wsPolicyID, "pg-pol-scope-missing", http.StatusNotFound, CodeNotFound, wsA1, missingProject, 1)
	requirePGDenied(wsPolicyID, "pg-pol-scope-cross-tenant", http.StatusNotFound, CodeNotFound, wsA1, projB, 1)

	// Same scope update succeeds and bumps rev.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+wsPolicyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsA1}), writeHeaders("pg-pol-scope-same", "1"))
	same := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if same["rev"] != float64(2) {
		t.Fatalf("PG same-scope update = %#v", same)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND rev = 2 AND scope_kind = 'workspace' AND workspace_id = $2::uuid`, wsPolicyID, h.wsA1); got != 1 {
		t.Fatalf("PG same-scope persisted rows=%d", got)
	}

	// Project -> workspace widening succeeds, bumps rev and audits old/new.
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "action": "release.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	}), writeHeaders("pg-pol-scope-proj", ""))
	projPolicy := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	projPolicyID := projPolicy["id"].(string)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+projPolicyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsA1}), writeHeaders("pg-pol-scope-widen", "1"))
	widened := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if widened["rev"] != float64(2) || widened["scope"].(map[string]any)["kind"] != "workspace" {
		t.Fatalf("PG widened policy = %#v", widened)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND rev = 2 AND scope_kind = 'workspace' AND workspace_id = $2::uuid AND project_id IS NULL`, projPolicyID, h.wsA1); got != 1 {
		t.Fatalf("PG widened persisted rows=%d", got)
	}
	var widenAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermPolicyManage) && a.Result == "success" && a.TargetID == projPolicyID && a.Metadata["action"] == "updated" {
			widenAudit = true
			if a.Metadata["old_scope"] != projA.ScopeKey() || a.Metadata["new_scope"] != wsA1.ScopeKey() {
				t.Errorf("PG widen audit metadata = %#v", a.Metadata)
			}
		}
	}
	if !widenAudit {
		t.Errorf("PG widen success audit missing: %#v", h.audit.Records())
	}
}

// blockingRequirementReader wraps the real PG requirement reader and pauses
// inside LoadRequirementTx after the row lock is acquired. Tests use it to
// run competing requirement updates against the held transaction.
type blockingRequirementReader struct {
	base    *PGRequirementReader
	target  uuid.UUID
	loaded  chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingRequirementReader) LoadRequirement(ctx context.Context, id uuid.UUID) (RequirementInfo, *Error) {
	return r.base.LoadRequirement(ctx, id)
}

func (r *blockingRequirementReader) LoadRequirementTx(ctx context.Context, q RequirementQueryer, id uuid.UUID) (RequirementInfo, *Error) {
	info, aerr := r.base.LoadRequirementTx(ctx, q, id)
	if aerr != nil || id != r.target {
		return info, aerr
	}
	r.once.Do(func() { close(r.loaded) })
	select {
	case <-r.release:
		return info, nil
	case <-ctx.Done():
		return RequirementInfo{}, ErrInternal()
	}
}

// requirementReaderWithoutTx exposes only RequirementReader, modelling a
// reader without transaction locking capability.
type requirementReaderWithoutTx struct {
	RequirementReader
}

// releaseContentReaderWithoutTx exposes only ReleaseContentReader, modelling
// an external content adapter without transaction locking capability.
type releaseContentReaderWithoutTx struct {
	ReleaseContentReader
}

func pgIsLockTimeout(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "55P03"
}

func pgTryRequirementMutation(pool *pgxpool.Pool, ctx context.Context, tenant, id, actor string, moveScope *Scope) error {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
		return err
	}
	if moveScope == nil {
		_, err = tx.Exec(ctx, `UPDATE collab.requirement
			SET archived_at = now(), archived_by = $1::uuid, rev = rev + 1, updated_by = $1::uuid, updated_at = now()
			WHERE tenant_id = $2::uuid AND id = $3::uuid AND archived_at IS NULL`, actor, tenant, id)
	} else {
		_, err = tx.Exec(ctx, `UPDATE collab.requirement
			SET scope_kind = $1, workspace_id = $2::uuid, project_id = $3::uuid, scope_key = $4::uuid,
			    rev = rev + 1, updated_by = $5::uuid, updated_at = now()
			WHERE tenant_id = $6::uuid AND id = $7::uuid`,
			string(moveScope.Kind), nullableUUIDArg(moveScope.WorkspaceID), nullableUUIDArg(moveScope.ProjectID),
			moveScope.ScopeKey(), actor, tenant, id)
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func pgRequirementArchived(t *testing.T, pool *pgxpool.Pool, tenant, id string) bool {
	t.Helper()
	return pgCount(t, pool, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid AND archived_at IS NOT NULL`, tenant, id) == 1
}

func pgRequirementScope(t *testing.T, pool *pgxpool.Pool, tenant, id string) Scope {
	t.Helper()
	var kind, ws, proj string
	if err := pool.QueryRow(context.Background(), `SELECT scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, tenant, id).Scan(&kind, &ws, &proj); err != nil {
		t.Fatalf("read requirement scope: %v", err)
	}
	return Scope{Kind: ScopeKind(kind), TenantID: tenant, WorkspaceID: ws, ProjectID: proj}
}

func pgWaitBlocked(t *testing.T, ctx context.Context, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", label, ctx.Err())
	}
}

type planningWriteResult struct {
	iter IterationView
	err  *Error
}

func TestPlanningIntegrationPGScopeChangeReplacementOldEdges(t *testing.T) {
	h, pool, store, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
	projA := h.projAScope()
	svc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
	start := time.Date(2027, 5, 1, 0, 0, 0, 0, time.UTC)

	iter, aerr := svc.CreateIteration(ctx, admin, wsA1, IterationCreateRequest{
		Scope:          &wsA1,
		Name:           planningRawJSON(t, "PG old requirement edge"),
		RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		StartAt:        planningRawJSON(t, start.Format(time.RFC3339)),
	})
	requireNoServiceError(t, aerr)
	iterID := iter.ID
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	_, aerr = svc.PatchIteration(ctx, admin, wsA1, mustUUID(t, iterID), IterationPatchRequest{
		Scope:          planningRawJSON(t, wsA2),
		RequirementIDs: json.RawMessage(`[]`),
	}, 1)
	requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1 AND scope_key = $2::uuid AND name = 'PG old requirement edge'`, iterID, h.wsA1); got != 1 {
		t.Fatalf("PG iteration changed after rejected old requirement edge, matching rows=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iterID, h.reqA); got != 1 {
		t.Fatalf("PG iteration association count=%d, want 1", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("PG rejected iteration old edge emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	rel, aerr := svc.CreateRelease(ctx, admin, wsA1, ReleaseCreateRequest{
		Scope: &wsA1, Number: planningRawJSON(t, "8.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/8.0.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	})
	requireNoServiceError(t, aerr)
	relID := rel.ID
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	_, aerr = svc.PatchRelease(ctx, admin, wsA1, mustUUID(t, relID), ReleasePatchRequest{
		Scope:   planningRawJSON(t, wsA2),
		Content: json.RawMessage(`[]`),
	}, 1)
	requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_key = $2::uuid AND number = '8.0.0'`, relID, h.wsA1); got != 1 {
		t.Fatalf("PG release changed after rejected old content edge, matching rows=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid AND kind = 'change' AND ref_id = $2::uuid`, relID, h.reqA); got != 1 {
		t.Fatalf("PG release content count=%d, want 1", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("PG rejected release old edge emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	oldParent, aerr := svc.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope: &projA, Number: planningRawJSON(t, "9.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/9.0.0"), Content: json.RawMessage(`[]`),
	})
	requireNoServiceError(t, aerr)
	newParent, aerr := svc.CreateRelease(ctx, admin, wsA2, ReleaseCreateRequest{
		Scope: &wsA2, Number: planningRawJSON(t, "10.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/10.0.0"), Content: json.RawMessage(`[]`),
	})
	requireNoServiceError(t, aerr)
	child, aerr := svc.CreateRelease(ctx, admin, wsA1, ReleaseCreateRequest{
		Scope: &wsA1, Number: planningRawJSON(t, "9.0.1"), Kind: planningRawJSON(t, "patch"),
		Parent: planningRawJSON(t, oldParent.ID), Main: planningRawJSON(t, "main"),
		Target: planningRawJSON(t, "release/9.0.1"), Content: json.RawMessage(`[]`),
	})
	requireNoServiceError(t, aerr)
	childID := child.ID
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	_, aerr = svc.PatchRelease(ctx, admin, wsA1, mustUUID(t, childID), ReleasePatchRequest{
		Scope: planningRawJSON(t, wsA2), Parent: planningRawJSON(t, newParent.ID), Content: json.RawMessage(`[]`),
	}, 1)
	requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND scope_key = $2::uuid AND parent_id = $3::uuid`, childID, h.wsA1, oldParent.ID); got != 1 {
		t.Fatalf("PG child release changed after rejected old parent edge, matching rows=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid`, childID); got != 0 {
		t.Fatalf("PG child release content rows=%d, want 0", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("PG rejected old parent emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
}

func TestPlanningIntegrationPGFailClosedReferenceReaders(t *testing.T) {
	h, pool, store, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	admin := planningUser(h.tenantA, h.adminA)
	projA := h.projAScope()
	start := "2027-06-01T00:00:00Z"

	// A durable transaction requires the requirement reader to implement the
	// transaction locking contract; otherwise the write fails closed instead of
	// silently reading from the pool.
	reqReaderOnly := requirementReaderWithoutTx{RequirementReader: NewPGRequirementReader(pool)}
	svcReq := NewPlanningService(h.rt.Authorizer(), store, reqReaderOnly, h.contents, func() time.Time { return time.Now().UTC() })
	eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
	_, aerr := svcReq.CreateIteration(ctx, admin, projA, IterationCreateRequest{
		Scope: &projA, Name: planningRawJSON(t, "No tx requirement reader"), StartAt: planningRawJSON(t, start),
		RequirementIDs: planningRawJSON(t, []string{h.reqA}),
	})
	requireServiceError(t, aerr, http.StatusInternalServerError, CodeInternal)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != 0 {
		t.Fatalf("non-transaction requirement reader left iterations=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("non-transaction requirement reader emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}

	// The same fail-closed rule applies to external release content readers
	// without transaction locking capability.
	contentReaderOnly := releaseContentReaderWithoutTx{ReleaseContentReader: h.contents}
	svcContent := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), contentReaderOnly, func() time.Time { return time.Now().UTC() })
	eventsBefore, outboxBefore = pgTenantEventCount(t, pool, h.tenantA)
	_, aerr = svcContent.CreateRelease(ctx, admin, projA, ReleaseCreateRequest{
		Scope: &projA, Number: planningRawJSON(t, "11.0.0"), Kind: planningRawJSON(t, "major"),
		Main: planningRawJSON(t, "main"), Target: planningRawJSON(t, "release/11.0.0"),
		Content: planningRawJSON(t, []map[string]any{{"kind": "change", "id": h.reqA}}),
	})
	requireServiceError(t, aerr, http.StatusInternalServerError, CodeInternal)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE tenant_id = $1::uuid`, h.tenantA); got != 0 {
		t.Fatalf("non-transaction content reader left releases=%d", got)
	}
	if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
		t.Fatalf("non-transaction content reader emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
	}
}

func TestPlanningIntegrationPGRequirementArchiveBeforeWriteRejected(t *testing.T) {
	ctx := context.Background()
	start := "2027-07-01T00:00:00Z"

	t.Run("create_archive_committed_first", func(t *testing.T) {
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA, h.adminA, nil); err != nil {
			t.Fatalf("archive requirement first: %v", err)
		}
		svc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
		eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
		_, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
			Scope: &projA, Name: planningRawJSON(t, "Archived create"), StartAt: planningRawJSON(t, start),
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		})
		requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != 0 {
			t.Fatalf("archived create left iterations=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement cr JOIN collab.iteration i ON i.id = cr.iteration_id WHERE i.tenant_id = $1::uuid`, h.tenantA); got != 0 {
			t.Fatalf("archived create left associations=%d", got)
		}
		if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
			t.Fatalf("archived create emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
		}
	})

	t.Run("create_scope_committed_first", func(t *testing.T) {
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA, h.adminA, &projA2); err != nil {
			t.Fatalf("move requirement first: %v", err)
		}
		svc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
		eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
		_, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
			Scope: &projA, Name: planningRawJSON(t, "Moved create"), StartAt: planningRawJSON(t, start),
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		})
		requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeScopeMismatch)
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE tenant_id = $1::uuid`, h.tenantA); got != 0 {
			t.Fatalf("moved create left iterations=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement cr JOIN collab.iteration i ON i.id = cr.iteration_id WHERE i.tenant_id = $1::uuid`, h.tenantA); got != 0 {
			t.Fatalf("moved create left associations=%d", got)
		}
		if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
			t.Fatalf("moved create emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
		}
	})

	t.Run("replace_archive_committed_first", func(t *testing.T) {
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
		svc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
		iter, aerr := svc.CreateIteration(ctx, admin, wsA1, IterationCreateRequest{
			Scope: &wsA1, Name: planningRawJSON(t, "Archived replace"), StartAt: planningRawJSON(t, start),
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		})
		requireNoServiceError(t, aerr)
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA2, h.adminA, nil); err != nil {
			t.Fatalf("archive replacement requirement first: %v", err)
		}
		eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
		_, aerr = svc.PatchIteration(ctx, admin, wsA1, mustUUID(t, iter.ID), IterationPatchRequest{
			RequirementIDs: planningRawJSON(t, []string{h.reqA2}),
		}, 1)
		requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeInvalidEdge)
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1`, iter.ID); got != 1 {
			t.Fatalf("archived replace mutated iteration=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iter.ID, h.reqA); got != 1 {
			t.Fatalf("archived replace lost old association=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iter.ID, h.reqA2); got != 0 {
			t.Fatalf("archived replace added new association=%d", got)
		}
		if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
			t.Fatalf("archived replace emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
		}
	})

	t.Run("replace_scope_committed_first", func(t *testing.T) {
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
		wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA2}
		svc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
		iter, aerr := svc.CreateIteration(ctx, admin, wsA1, IterationCreateRequest{
			Scope: &wsA1, Name: planningRawJSON(t, "Moved replace"), StartAt: planningRawJSON(t, start),
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		})
		requireNoServiceError(t, aerr)
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA2, h.adminA, &wsA2); err != nil {
			t.Fatalf("move replacement requirement first: %v", err)
		}
		eventsBefore, outboxBefore := pgTenantEventCount(t, pool, h.tenantA)
		_, aerr = svc.PatchIteration(ctx, admin, wsA1, mustUUID(t, iter.ID), IterationPatchRequest{
			RequirementIDs: planningRawJSON(t, []string{h.reqA2}),
		}, 1)
		requireServiceError(t, aerr, http.StatusUnprocessableEntity, CodeScopeMismatch)
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 1`, iter.ID); got != 1 {
			t.Fatalf("moved replace mutated iteration=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iter.ID, h.reqA); got != 1 {
			t.Fatalf("moved replace lost old association=%d", got)
		}
		if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid`, iter.ID, h.reqA2); got != 0 {
			t.Fatalf("moved replace added new association=%d", got)
		}
		if events, outbox := pgTenantEventCount(t, pool, h.tenantA); events != eventsBefore || outbox != outboxBefore {
			t.Fatalf("moved replace emitted events/outbox: %d/%d want %d/%d", events, outbox, eventsBefore, outboxBefore)
		}
	})
}

func TestPlanningIntegrationPGRequirementLockWaitsOrConflicts(t *testing.T) {
	start := "2027-08-01T00:00:00Z"

	runCreateDuring := func(t *testing.T, moveScope *Scope) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		projA := h.projAScope()
		targetID := mustUUID(t, h.reqA)
		reader := &blockingRequirementReader{
			base: NewPGRequirementReader(pool), target: targetID,
			loaded: make(chan struct{}), release: make(chan struct{}),
		}
		releaseOnce := sync.Once{}
		release := func() { releaseOnce.Do(func() { close(reader.release) }) }
		defer release()
		svc := NewPlanningService(h.rt.Authorizer(), store, reader, h.contents, func() time.Time { return time.Now().UTC() })
		done := make(chan planningWriteResult, 1)
		go func() {
			view, aerr := svc.CreateIteration(ctx, admin, projA, IterationCreateRequest{
				Scope: &projA, Name: planningRawJSON(t, "Held create"), StartAt: planningRawJSON(t, start),
				RequirementIDs: planningRawJSON(t, []string{h.reqA}),
			})
			done <- planningWriteResult{iter: view, err: aerr}
		}()
		pgWaitBlocked(t, ctx, reader.loaded, "create requirement lock")
		mutateErr := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA, h.adminA, moveScope)
		if !pgIsLockTimeout(mutateErr) {
			release()
			t.Fatalf("competing requirement mutation during create validation error = %v, want lock timeout", mutateErr)
		}
		release()
		res := <-done
		requireNoServiceError(t, res.err)
		if res.iter.ID == "" {
			t.Fatal("create during lock returned empty iteration ID")
		}
		if moveScope == nil {
			if pgRequirementArchived(t, pool, h.tenantA, h.reqA) {
				t.Fatal("requirement was archived during create transaction")
			}
		} else if got := pgRequirementScope(t, pool, h.tenantA, h.reqA); !sameContractScope(got, projA) {
			t.Fatalf("requirement scope changed during create transaction: %#v", got)
		}
		// After commit, the competing mutation can proceed normally.
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA, h.adminA, moveScope); err != nil {
			t.Fatalf("post-commit requirement mutation failed: %v", err)
		}
		if moveScope == nil {
			if !pgRequirementArchived(t, pool, h.tenantA, h.reqA) {
				t.Fatal("post-commit archive did not persist")
			}
		} else if got := pgRequirementScope(t, pool, h.tenantA, h.reqA); !sameContractScope(got, *moveScope) {
			t.Fatalf("post-commit requirement scope = %#v, want %#v", got, *moveScope)
		}
	}

	t.Run("create_archive_during", func(t *testing.T) { runCreateDuring(t, nil) })
	t.Run("create_scope_during", func(t *testing.T) {
		projA2 := Scope{Kind: ScopeKindProject, TenantID: testUUID(t, 1), WorkspaceID: testUUID(t, 10), ProjectID: testUUID(t, 21)}
		runCreateDuring(t, &projA2)
	})

	runReplaceDuring := func(t *testing.T, moveScope *Scope) {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h, pool, store, _ := newPlanningPGHarness(t)
		admin := planningUser(h.tenantA, h.adminA)
		wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
		projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
		baseSvc := NewPlanningService(h.rt.Authorizer(), store, NewPGRequirementReader(pool), h.contents, func() time.Time { return time.Now().UTC() })
		iter, aerr := baseSvc.CreateIteration(ctx, admin, wsA1, IterationCreateRequest{
			Scope: &wsA1, Name: planningRawJSON(t, "Held replace"), StartAt: planningRawJSON(t, start),
			RequirementIDs: planningRawJSON(t, []string{h.reqA}),
		})
		requireNoServiceError(t, aerr)
		targetID := mustUUID(t, h.reqA2)
		reader := &blockingRequirementReader{
			base: NewPGRequirementReader(pool), target: targetID,
			loaded: make(chan struct{}), release: make(chan struct{}),
		}
		releaseOnce := sync.Once{}
		release := func() { releaseOnce.Do(func() { close(reader.release) }) }
		defer release()
		svc := NewPlanningService(h.rt.Authorizer(), store, reader, h.contents, func() time.Time { return time.Now().UTC() })
		done := make(chan planningWriteResult, 1)
		go func() {
			view, aerr := svc.PatchIteration(ctx, admin, wsA1, mustUUID(t, iter.ID), IterationPatchRequest{
				RequirementIDs: planningRawJSON(t, []string{h.reqA2}),
			}, 1)
			done <- planningWriteResult{iter: view, err: aerr}
		}()
		pgWaitBlocked(t, ctx, reader.loaded, "replace requirement lock")
		mutateErr := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA2, h.adminA, moveScope)
		if !pgIsLockTimeout(mutateErr) {
			release()
			t.Fatalf("competing requirement mutation during replace validation error = %v, want lock timeout", mutateErr)
		}
		release()
		res := <-done
		requireNoServiceError(t, res.err)
		if res.iter.Rev != 2 || len(res.iter.RequirementIDs) != 1 || res.iter.RequirementIDs[0] != h.reqA2 {
			t.Fatalf("replace during lock result = %#v", res.iter)
		}
		if moveScope == nil {
			if pgRequirementArchived(t, pool, h.tenantA, h.reqA2) {
				t.Fatal("replacement requirement was archived during replace transaction")
			}
		} else if got := pgRequirementScope(t, pool, h.tenantA, h.reqA2); !sameContractScope(got, projA2) {
			t.Fatalf("replacement requirement scope changed during replace transaction: %#v", got)
		}
		if err := pgTryRequirementMutation(pool, ctx, h.tenantA, h.reqA2, h.adminA, moveScope); err != nil {
			t.Fatalf("post-commit replacement requirement mutation failed: %v", err)
		}
		if moveScope == nil {
			if !pgRequirementArchived(t, pool, h.tenantA, h.reqA2) {
				t.Fatal("post-commit replacement archive did not persist")
			}
		} else if got := pgRequirementScope(t, pool, h.tenantA, h.reqA2); !sameContractScope(got, *moveScope) {
			t.Fatalf("post-commit replacement requirement scope = %#v, want %#v", got, *moveScope)
		}
	}

	t.Run("replace_archive_during", func(t *testing.T) { runReplaceDuring(t, nil) })
	t.Run("replace_scope_during", func(t *testing.T) {
		wsA2 := Scope{Kind: ScopeKindWorkspace, TenantID: testUUID(t, 1), WorkspaceID: testUUID(t, 11)}
		runReplaceDuring(t, &wsA2)
	})
}
