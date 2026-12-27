package collabv1

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgEpicHarness struct {
	*epicHarness
	pool         *pgxpool.Pool
	ctx          context.Context
	baselines    *PGBaselineStore
	requirements *PGRequirementStore
	attachments  *PGAttachmentStore
	epicStore    *PGEpicStore
	solStore     *PGSolutionStore
	storyStore   *PGStoryStore
	epicSvc      *EpicService
	solSvc       *SolutionService
	storySvc     *StoryQueryService
}

func newPGEpicHarness(t *testing.T) *pgEpicHarness {
	t.Helper()
	pool, ctx := newTemplateIntegrationPool(t)
	base := newTemplateHarness(t)
	var tick atomic.Int64
	now := func() time.Time {
		return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC).Add(time.Duration(tick.Add(1)) * time.Second)
	}
	baseSvc := RegisterTemplateRoutes(base.rt, NewPGTemplateStore(pool))
	baseSvc.Now = now

	reqStore := NewPGRequirementStore(pool)
	baseStore := NewPGBaselineStore(pool)
	attStore := NewPGAttachmentStore(pool)
	epicStore := NewPGEpicStore(pool)
	solStore := NewPGSolutionStoreWithTx(pool, nil)
	storyStore := NewPGStoryStore(pool)
	_ = RegisterRequirementRoutes(base.rt, RequirementDeps{Requirements: reqStore, Templates: NewPGTemplateStore(pool), Notes: NewPGNoteStore(pool), Attachments: attStore, Reviews: NewPGReviewStore(pool), Baselines: baseStore})
	_ = RegisterBaselineRoutes(base.rt, BaselineDeps{Requirements: reqStore, Baselines: baseStore, Reviews: NewPGReviewStore(pool), Templates: NewPGTemplateStore(pool)})
	epicSvc := RegisterEpicRoutes(base.rt, EpicDeps{Epics: epicStore, Baselines: baseStore, Requirements: reqStore, Solutions: solStore, Stories: storyStore})
	solSvc := RegisterSolutionRoutes(base.rt, SolutionDeps{Solutions: solStore, Epics: epicStore, Attachments: attStore, Stories: storyStore})
	storySvc := RegisterStoryQueryRoutes(base.rt, StoryQueryDeps{Stories: storyStore, Solutions: solStore})
	epicSvc.Now = now
	solSvc.Now = now
	storySvc.Now = now
	base.svc.Now = now
	h := &pgEpicHarness{
		epicHarness:  &epicHarness{reqHarness: &reqHarness{templateHarness: base}},
		pool:         pool,
		ctx:          ctx,
		baselines:    baseStore,
		requirements: reqStore,
		attachments:  attStore,
		epicStore:    epicStore,
		solStore:     solStore,
		storyStore:   storyStore,
		epicSvc:      epicSvc,
		solSvc:       solSvc,
		storySvc:     storySvc,
	}
	return h
}

func (h *pgEpicHarness) seedRequirementAndConfirmedBaseline(t *testing.T, title string) (string, string) {
	t.Helper()
	scope := h.proj1Scope()
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	reqID := uuid.NewString()
	baselineID := uuid.NewString()
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, type, template_id, template_version, template_rev, title, state)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, 'requirement', $7::uuid, 1, 1, $8::text, 'draft')`,
		reqID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, uuid.NewString(), title); err != nil {
		t.Fatalf("seed PG requirement: %v", err)
	}
	if _, err := h.pool.Exec(h.ctx, `
		INSERT INTO collab.baseline (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev, created_by, updated_by, created_at, updated_at, requirement_id, no, state, title, snapshot, target, proof, acceptance_refs_json, confirmed_by, confirmed_at)
		VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2, $5::uuid, $5::uuid, $6::timestamptz, $6::timestamptz, $7::uuid, 1, 'confirmed', $8::text, jsonb_build_object('title', $8::text), 'baseline_confirmed', '{}'::jsonb, '[]'::jsonb, $5::uuid, $6::timestamptz)`,
		baselineID, scope.TenantID, scope.WorkspaceID, scope.ProjectID, h.memberA, now, reqID, title); err != nil {
		t.Fatalf("seed PG baseline: %v", err)
	}
	return reqID, baselineID
}

func (h *pgEpicHarness) seedAttachmentRow(t *testing.T, reqID, filename string, size int64) string {
	t.Helper()
	rec, err := h.attachments.Create(h.ctx, AttachmentRecord{
		Scope: h.proj1Scope(), RequirementID: reqID, Filename: filename, ContentType: "application/pdf",
		SizeBytes: size, SHA256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Content: []byte("%PDF-1.4"),
	}, h.memberA, time.Date(2026, 12, 27, 11, 30, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("seed PG attachment: %+v", err)
	}
	return rec.ID
}

func TestEpicSolutionPostgresHTTPIntegration(t *testing.T) {
	h := newPGEpicHarness(t)
	scope := h.proj1Scope()
	reqID, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG audit export")

	// Epic create persists and pins the confirmed baseline.
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG audit epic", "baseline": baselineID,
		"owner": h.memberA, "followers": []string{h.leadA}, "progress": 10,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-epic")})
	epicBody := decodeSuccess(t, rec, http.StatusCreated)
	epic := requirementData(t, epicBody)
	epicID := epic["id"].(string)
	if epic["baseline_id"] != baselineID || epic["requirement_id"] != reqID || epic["requirement_title"] != "PG audit export" {
		t.Fatalf("PG epic = %#v", epic)
	}
	// Unconfirmed baseline is refused before persistence.
	rec = h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "Bad baseline epic", "baseline": uuid.NewString(),
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-epic-bad")})
	assertError(t, rec, http.StatusConflict, CodeBaselineRequired)
	var epicCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.epic WHERE tenant_id = $1::uuid`, scope.TenantID).Scan(&epicCount); err != nil || epicCount != 1 {
		t.Fatalf("persisted epic count = %d, %v", epicCount, err)
	}

	// Solution versions persist, enforce attachment rules and activate atomically.
	fileID := h.seedAttachmentRow(t, reqID, "pg-solution.pdf", 4096)
	createSolution := func(no string) map[string]any {
		rec := h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
			"scope": scope, "epic": epicID, "type": "product", "no": no, "tag": "Tag " + no,
			"reason": "Reason " + no, "file": fileID,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-sol")})
		return requirementData(t, decodeSuccess(t, rec, http.StatusCreated))
	}
	v1 := createSolution("v1")
	v2 := createSolution("v2")
	if v1["file_id"] != fileID || v1["file_name"] != "pg-solution.pdf" || v1["file_size"] != float64(4096) {
		t.Errorf("PG solution file metadata = %#v", v1)
	}
	activate := func(id, rev, reason string) map[string]any {
		rec := h.do(http.MethodPost, APIPrefix+"/solutions/"+id+"/activate", h.memberA,
			jsonBody(map[string]any{"reason": reason}), writeHeaders(h.nextKey("pg-act"), rev))
		return requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	}
	if active := activate(v1["id"].(string), "1", "Initial PG product"); active["active"] != true {
		t.Errorf("PG activated v1 = %#v", active)
	}

	// A story reference keeps the fixed version; switching active makes it stale.
	story, err := h.storyStore.Create(h.ctx, StoryRecord{
		Scope: scope, EpicID: epicID, Type: StoryTypeUser, Title: "PG story", State: "draft",
		OwnerType: "user", OwnerID: h.memberA, SolutionRefs: []string{v1["id"].(string)},
	}, h.memberA, time.Date(2026, 12, 27, 11, 45, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("create PG story: %+v", err)
	}
	if active := activate(v2["id"].(string), "1", "Switch PG product"); active["active"] != true {
		t.Errorf("PG activated v2 = %#v", active)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/solutions/"+v1["id"].(string), h.memberA, "", nil)
	v1View := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if v1View["active"] != false || v1View["stale"] != true || v1View["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("PG v1 stale view = %#v", v1View)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/stories?"+h.scopeQuery(scope)+"&epic="+epicID, h.memberA, "", nil)
	items := listItems(t, decodeSuccess(t, rec, http.StatusOK))
	if len(items) != 1 || items[0]["id"] != story.ID || items[0]["stale"] != true || items[0]["stale_reason"] != StaleReasonNonCurrentReference {
		t.Errorf("PG stale stories = %#v", items)
	}
	refs, _ := items[0]["solution_refs"].([]any)
	if len(refs) != 1 || refs[0] != v1["id"] {
		t.Errorf("PG story refs rewritten: %#v", refs)
	}

	// The partial unique index rejects a second active version for the same
	// epic and type, even when written directly.
	if _, err := h.pool.Exec(h.ctx, `UPDATE collab.solution SET active = TRUE WHERE id = $1::uuid`, v1["id"]); err == nil {
		t.Error("expected solution_active_unique to reject a second active version")
	} else if !isUniqueViolation(err) {
		t.Errorf("second active version error = %v, want unique violation", err)
	}

	// Archive boundary: active and previously activated versions are rejected
	// without changing state, and referenced drafts are rejected as well.
	v1ID := v1["id"].(string)
	v2ID := v2["id"].(string)
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v1ID, h.adminA, "", writeHeaders(h.nextKey("pg-del"), "3"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	storedV1, gerr := h.solStore.GetByID(h.ctx, v1ID)
	if gerr != nil || storedV1.Rev != 3 || storedV1.Active || storedV1.Archived() || storedV1.ActivatedAt == nil || storedV1.ActivatedBy != h.memberA {
		t.Errorf("v1 changed after archive rejection = %#v err=%+v", storedV1, gerr)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v2ID, h.adminA, "", writeHeaders(h.nextKey("pg-del"), "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	storedV2, gerr := h.solStore.GetByID(h.ctx, v2ID)
	if gerr != nil || storedV2.Rev != 2 || !storedV2.Active || storedV2.Archived() || storedV2.ActivatedAt == nil {
		t.Errorf("v2 changed after archive rejection = %#v err=%+v", storedV2, gerr)
	}

	// An unreferenced draft can be archived.
	v3 := createSolution("v3")
	v3ID := v3["id"].(string)
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v3ID, h.adminA, "", writeHeaders(h.nextKey("pg-del"), "1"))
	archivedV3 := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archivedV3["state"] != "archived" || archivedV3["active"] != false || archivedV3["rev"] != float64(2) {
		t.Errorf("PG archived v3 = %#v", archivedV3)
	}
	storedV3, gerr := h.solStore.GetByID(h.ctx, v3ID)
	if gerr != nil || storedV3.Rev != 2 || storedV3.Active || !storedV3.Archived() || storedV3.ArchivedBy != h.adminA {
		t.Errorf("PG v3 after archive = %#v err=%+v", storedV3, gerr)
	}

	// A draft referenced by a story cannot be archived.
	v4 := createSolution("v4")
	v4ID := v4["id"].(string)
	story2, err := h.storyStore.Create(h.ctx, StoryRecord{
		Scope: scope, EpicID: epicID, Type: StoryTypeUser, Title: "PG draft story", State: "draft",
		OwnerType: "user", OwnerID: h.memberA, SolutionRefs: []string{v4ID},
	}, h.memberA, time.Date(2026, 12, 27, 11, 50, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("create second PG story: %+v", err)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v4ID, h.adminA, "", writeHeaders(h.nextKey("pg-del"), "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	storedV4, gerr := h.solStore.GetByID(h.ctx, v4ID)
	if gerr != nil || storedV4.Rev != 1 || storedV4.Active || storedV4.Archived() {
		t.Errorf("v4 changed after archive rejection = %#v err=%+v", storedV4, gerr)
	}

	// An epic with unarchived children cannot be archived and keeps its state.
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(h.nextKey("pg-epic-del"), "1"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	storedEpic, gerr := h.epicStore.GetByID(h.ctx, epicID)
	if gerr != nil || storedEpic.Rev != 1 || storedEpic.Archived() {
		t.Errorf("epic changed after rejected archive = %#v err=%+v", storedEpic, gerr)
	}

	// Epic detail lists the unarchived solution versions and both stories from
	// PostgreSQL, excluding the archived draft.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.memberA, "", nil)
	detail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	sols := reworkStringSet(t, detail["solutions"])
	if len(sols) != 3 || !sols[v1ID] || !sols[v2ID] || !sols[v4ID] || sols[v3ID] {
		t.Errorf("PG epic detail solutions = %#v", detail["solutions"])
	}
	stories := reworkStringSet(t, detail["stories"])
	if len(stories) != 2 || !stories[story.ID] || !stories[story2.ID] {
		t.Errorf("PG epic detail stories = %#v", detail["stories"])
	}

	// An empty epic archives, and the archived epic rejects mutations.
	rec = h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG empty epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-empty-epic")})
	emptyID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+emptyID, h.adminA, "", writeHeaders(h.nextKey("pg-empty-del"), "1"))
	archivedEpic := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	if archivedEpic["archived_at"] == nil || archivedEpic["rev"] != float64(2) {
		t.Errorf("PG archived empty epic = %#v", archivedEpic)
	}
	storedEmpty, gerr := h.epicStore.GetByID(h.ctx, emptyID)
	if gerr != nil || storedEmpty.Rev != 2 || !storedEmpty.Archived() || storedEmpty.ArchivedBy != h.adminA {
		t.Errorf("PG empty epic after archive = %#v err=%+v", storedEmpty, gerr)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/epics/"+emptyID, h.adminA, "", writeHeaders(h.nextKey("pg-empty-del"), "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodPatch, APIPrefix+"/epics/"+emptyID, h.memberA, jsonBody(map[string]any{"progress": 20}), writeHeaders(h.nextKey("pg-empty-patch"), "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
		"scope": scope, "epic": emptyID, "type": "product", "no": "v1", "tag": "Tag v1", "reason": "Reason v1",
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-empty-sol")})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	storedEmpty, gerr = h.epicStore.GetByID(h.ctx, emptyID)
	if gerr != nil || storedEmpty.Rev != 2 || !storedEmpty.Archived() {
		t.Errorf("archived empty epic changed = %#v err=%+v", storedEmpty, gerr)
	}
}

func TestSolutionPostgresActivateConcurrency(t *testing.T) {
	h := newPGEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG concurrency")
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG concurrency epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-epic")})
	epicID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)

	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	ids := make([]string, 2)
	for i, no := range []string{"v1", "v2"} {
		created, err := h.solStore.Create(h.ctx, SolutionRecord{
			Scope: scope, EpicID: epicID, Type: "product", No: no, Tag: "Tag " + no, Reason: "Reason " + no,
		}, h.memberA, now.Add(time.Duration(i)*time.Second))
		if err != nil {
			t.Fatalf("create solution %s: %+v", no, err)
		}
		ids[i] = created.ID
	}
	var wg sync.WaitGroup
	errs := make([]*Error, 2)
	for i, id := range ids {
		wg.Add(1)
		go func(idx int, solID string) {
			defer wg.Done()
			_, err := h.solStore.Activate(context.Background(), SolutionActivateInput{
				TenantID: scope.TenantID, SolutionID: solID, ExpectedRev: 1,
				Reason: fmt.Sprintf("Concurrent activation %d", idx), ActorID: h.memberA, Now: now.Add(10 * time.Second),
			})
			errs[idx] = err
		}(i, id)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent activation %d failed: %+v", i, err)
		}
	}
	var activeCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.solution WHERE epic_id = $1::uuid AND type = 'product' AND active AND archived_at IS NULL`, epicID).Scan(&activeCount); err != nil || activeCount != 1 {
		t.Fatalf("active versions after concurrent activation = %d, %v; want 1", activeCount, err)
	}
}

type barrierTxBeginner struct {
	pool    *pgxpool.Pool
	release chan struct{}
	mu      sync.Mutex
	arrived int
	parties int
	begins  atomic.Int64
}

func newBarrierTxBeginner(pool *pgxpool.Pool, parties int) *barrierTxBeginner {
	return &barrierTxBeginner{pool: pool, release: make(chan struct{}), parties: parties}
}

func (b *barrierTxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	b.begins.Add(1)
	b.mu.Lock()
	b.arrived++
	if b.arrived >= b.parties {
		close(b.release)
	}
	b.mu.Unlock()
	select {
	case <-b.release:
		return tx, nil
	case <-ctx.Done():
		_ = tx.Rollback(ctx)
		return nil, ctx.Err()
	case <-time.After(30 * time.Second):
		_ = tx.Rollback(ctx)
		return nil, context.DeadlineExceeded
	}
}

func TestSolutionPostgresSameTargetActivationConcurrency(t *testing.T) {
	h := newPGEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG same target concurrency")
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG same target epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-same-epic")})
	epicID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)

	now := time.Date(2026, 12, 27, 13, 10, 0, 0, time.UTC)
	target, createErr := h.solStore.Create(h.ctx, SolutionRecord{
		Scope: scope, EpicID: epicID, Type: "product", No: "v1", Tag: "Tag v1", Reason: "Reason v1",
	}, h.memberA, now)
	if createErr != nil {
		t.Fatalf("create target solution: %+v", createErr)
	}
	barrier := newBarrierTxBeginner(h.pool, 2)
	h.solStore.tx = barrier
	h.audit.Reset()

	keys := []string{h.nextKey("pg-same-act"), h.nextKey("pg-same-act")}
	recorders := make([]*httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			recorders[idx] = h.do(http.MethodPost, APIPrefix+"/solutions/"+target.ID+"/activate", h.memberA,
				jsonBody(map[string]any{"reason": fmt.Sprintf("Same target activation %d", idx)}),
				writeHeaders(keys[idx], "1"))
		}(i)
	}
	wg.Wait()
	if got := barrier.begins.Load(); got != 2 {
		t.Fatalf("barrier begins = %d, want 2", got)
	}
	successes, conflicts := 0, 0
	for i, rr := range recorders {
		switch rr.Code {
		case http.StatusOK:
			successes++
			data := requirementData(t, decodeSuccess(t, rr, http.StatusOK))
			if data["id"] != target.ID || data["active"] != true || data["rev"] != float64(2) {
				t.Errorf("activation %d success view = %#v", i, data)
			}
			if reason, _ := data["activation_reason"].(string); !strings.HasPrefix(reason, "Same target activation ") {
				t.Errorf("activation %d reason = %#v", i, data["activation_reason"])
			}
		case http.StatusConflict:
			conflicts++
			assertError(t, rr, http.StatusConflict, CodeRevConflict)
		default:
			t.Errorf("activation %d status = %d body = %s", i, rr.Code, rr.Body.String())
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("same-target concurrent results: successes=%d conflicts=%d, want 1 and 1", successes, conflicts)
	}
	stored, getErr := h.solStore.GetByID(h.ctx, target.ID)
	if getErr != nil || !stored.Active || stored.Rev != 2 || stored.ActivatedAt == nil || stored.ActivatedBy != h.memberA ||
		!strings.HasPrefix(stored.ActivationReason, "Same target activation ") {
		t.Errorf("same-target stored solution = %#v err=%+v", stored, getErr)
	}
	var activeCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.solution WHERE epic_id = $1::uuid AND type = 'product' AND active AND archived_at IS NULL`, epicID).Scan(&activeCount); err != nil || activeCount != 1 {
		t.Errorf("active versions after same-target activation = %d, %v; want 1", activeCount, err)
	}
	audits := reworkSuccessAudits(h.audit.Records(), "solution.activate")
	if len(audits) != 1 || audits[0].TargetID != target.ID || audits[0].ActorID != h.memberA {
		t.Errorf("same-target success audits = %#v", audits)
	}
}

func TestSolutionPostgresActivateRollbackAndTxRequirement(t *testing.T) {
	h := newPGEpicHarness(t)
	scope := h.proj1Scope()
	_, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG rollback")
	rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
		"scope": scope, "title": "PG rollback epic", "baseline": baselineID,
	}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-rollback-epic")})
	epicID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)

	now := time.Date(2026, 12, 27, 13, 20, 0, 0, time.UTC)
	v1, createErr := h.solStore.Create(h.ctx, SolutionRecord{
		Scope: scope, EpicID: epicID, Type: "product", No: "v1", Tag: "Tag v1", Reason: "Reason v1",
	}, h.memberA, now)
	if createErr != nil {
		t.Fatalf("create v1: %+v", createErr)
	}
	v2, createErr := h.solStore.Create(h.ctx, SolutionRecord{
		Scope: scope, EpicID: epicID, Type: "product", No: "v2", Tag: "Tag v2", Reason: "Reason v2",
	}, h.memberA, now.Add(time.Second))
	if createErr != nil {
		t.Fatalf("create v2: %+v", createErr)
	}
	if _, actErr := h.solStore.Activate(h.ctx, SolutionActivateInput{
		TenantID: scope.TenantID, SolutionID: v1.ID, ExpectedRev: 1,
		Reason: "Initial activation", ActorID: h.memberA, Now: now.Add(2 * time.Second),
	}); actErr != nil {
		t.Fatalf("activate v1: %+v", actErr)
	}

	// Fail the target activation update after the deactivation update ran; the
	// whole transaction must roll back.
	faulty := &faultyActivationDB{pool: h.pool, failContains: "active = TRUE"}
	faultyStore := NewPGSolutionStoreWithTx(faulty, faulty)
	_, rollbackErr := faultyStore.Activate(h.ctx, SolutionActivateInput{
		TenantID: scope.TenantID, SolutionID: v2.ID, ExpectedRev: 1,
		Reason: "Should roll back", ActorID: h.memberA, Now: now.Add(3 * time.Second),
	})
	if rollbackErr == nil || rollbackErr.Status != http.StatusInternalServerError || rollbackErr.Code != CodeInternal {
		t.Fatalf("fault-injected activate error = %+v", rollbackErr)
	}
	if !faulty.triggered {
		t.Fatal("fault-injected target update was not triggered")
	}
	storedV1, getErr := h.solStore.GetByID(h.ctx, v1.ID)
	if getErr != nil || !storedV1.Active || storedV1.Rev != 2 || storedV1.ActivatedAt == nil ||
		storedV1.ActivatedBy != h.memberA || storedV1.ActivationReason != "Initial activation" {
		t.Errorf("v1 after rollback = %#v err=%+v", storedV1, getErr)
	}
	storedV2, getErr := h.solStore.GetByID(h.ctx, v2.ID)
	if getErr != nil || storedV2.Active || storedV2.Rev != 1 || storedV2.ActivatedAt != nil ||
		storedV2.ActivatedBy != "" || storedV2.ActivationReason != "" {
		t.Errorf("v2 after rollback = %#v err=%+v", storedV2, getErr)
	}
	var activeCount int
	if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.solution WHERE epic_id = $1::uuid AND type = 'product' AND active AND archived_at IS NULL`, epicID).Scan(&activeCount); err != nil || activeCount != 1 {
		t.Errorf("active versions after rollback = %d, %v; want 1", activeCount, err)
	}

	// Activation requires a transaction-capable executor and never falls back
	// to running statements directly on the database executor.
	txless := NewPGSolutionStoreWithTx(&noTxPGExecutor{pool: h.pool}, nil)
	if txless.tx != nil {
		t.Fatal("transaction-less executor unexpectedly resolved a transaction beginner")
	}
	_, txErr := txless.Activate(h.ctx, SolutionActivateInput{
		TenantID: scope.TenantID, SolutionID: v2.ID, ExpectedRev: 1,
		Reason: "Must fail without transaction", ActorID: h.memberA, Now: now.Add(4 * time.Second),
	})
	if txErr == nil || txErr.Status != http.StatusInternalServerError || txErr.Code != CodeInternal {
		t.Fatalf("txless activate error = %+v", txErr)
	}
	_, archiveErr := txless.Archive(h.ctx, scope.TenantID, v2.ID, 1, h.adminA, now.Add(5*time.Second))
	if archiveErr == nil || archiveErr.Status != http.StatusInternalServerError || archiveErr.Code != CodeInternal {
		t.Fatalf("txless archive error = %+v", archiveErr)
	}
	_, createErr = txless.Create(h.ctx, SolutionRecord{
		Scope: scope, EpicID: epicID, Type: "product", No: "v3", Tag: "Tag v3", Reason: "Reason v3",
	}, h.memberA, now.Add(6*time.Second))
	if createErr == nil || createErr.Status != http.StatusInternalServerError || createErr.Code != CodeInternal {
		t.Fatalf("txless create error = %+v", createErr)
	}
	storedV2, getErr = h.solStore.GetByID(h.ctx, v2.ID)
	if getErr != nil || storedV2.Active || storedV2.Rev != 1 || storedV2.Archived() || storedV2.ActivatedAt != nil {
		t.Errorf("v2 after txless calls = %#v err=%+v", storedV2, getErr)
	}
	storedV1, getErr = h.solStore.GetByID(h.ctx, v1.ID)
	if getErr != nil || !storedV1.Active || storedV1.Rev != 2 {
		t.Errorf("v1 after txless calls = %#v err=%+v", storedV1, getErr)
	}
}

type faultyActivationDB struct {
	pool         *pgxpool.Pool
	failContains string
	triggered    bool
}

type failedActivationRow struct{ err error }

func (r failedActivationRow) Scan(...any) error { return r.err }

func (f *faultyActivationDB) shouldFail(sql string) bool {
	if f.failContains != "" && strings.Contains(sql, f.failContains) {
		f.triggered = true
		return true
	}
	return false
}

func (f *faultyActivationDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if f.shouldFail(sql) {
		return pgconn.CommandTag{}, errors.New("injected activation failure")
	}
	return f.pool.Exec(ctx, sql, args...)
}

func (f *faultyActivationDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if f.shouldFail(sql) {
		return nil, errors.New("injected activation failure")
	}
	return f.pool.Query(ctx, sql, args...)
}

func (f *faultyActivationDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if f.shouldFail(sql) {
		return failedActivationRow{err: errors.New("injected activation failure")}
	}
	return f.pool.QueryRow(ctx, sql, args...)
}

func (f *faultyActivationDB) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &faultyActivationTx{Tx: tx, db: f}, nil
}

type faultyActivationTx struct {
	pgx.Tx
	db *faultyActivationDB
}

func (t *faultyActivationTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if t.db.shouldFail(sql) {
		return pgconn.CommandTag{}, errors.New("injected activation failure")
	}
	return t.Tx.Exec(ctx, sql, args...)
}

func (t *faultyActivationTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if t.db.shouldFail(sql) {
		return nil, errors.New("injected activation failure")
	}
	return t.Tx.Query(ctx, sql, args...)
}

func (t *faultyActivationTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if t.db.shouldFail(sql) {
		return failedActivationRow{err: errors.New("injected activation failure")}
	}
	return t.Tx.QueryRow(ctx, sql, args...)
}

type noTxPGExecutor struct {
	pool *pgxpool.Pool
}

func (n *noTxPGExecutor) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return n.pool.Exec(ctx, sql, args...)
}

func (n *noTxPGExecutor) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return n.pool.Query(ctx, sql, args...)
}

func (n *noTxPGExecutor) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return n.pool.QueryRow(ctx, sql, args...)
}

type gatedCommitTx struct {
	pgx.Tx
	entered chan struct{}
	release chan struct{}
}

func (t *gatedCommitTx) Commit(ctx context.Context) error {
	if t.entered != nil {
		close(t.entered)
	}
	if t.release != nil {
		select {
		case <-t.release:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
			return context.DeadlineExceeded
		}
	}
	return t.Tx.Commit(ctx)
}

type gatedTxBeginner struct {
	pool         *pgxpool.Pool
	entered      chan struct{}
	release      chan struct{}
	beginEntered chan struct{}
	beginOnce    sync.Once
}

func (g *gatedTxBeginner) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := g.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	if g.beginEntered != nil {
		g.beginOnce.Do(func() { close(g.beginEntered) })
	}
	return &gatedCommitTx{Tx: tx, entered: g.entered, release: g.release}, nil
}

func waitForGate(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(30 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func TestSolutionPostgresCreateArchiveOrdering(t *testing.T) {
	t.Run("archive first rejects create", func(t *testing.T) {
		h := newPGEpicHarness(t)
		scope := h.proj1Scope()
		_, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG archive create order")
		rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
			"scope": scope, "title": "PG archive first epic", "baseline": baselineID,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-order-epic")})
		epicID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)

		archiveEntered := make(chan struct{})
		archiveRelease := make(chan struct{})
		h.epicStore.tx = &gatedTxBeginner{pool: h.pool, entered: archiveEntered, release: archiveRelease}
		archiveKey := h.nextKey("pg-order-archive")
		archiveResult := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			archiveResult <- h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(archiveKey, "1"))
		}()
		waitForGate(t, archiveEntered, "archive commit gate")

		createBegun := make(chan struct{})
		h.solStore.tx = &gatedTxBeginner{pool: h.pool, beginEntered: createBegun}
		createKey := h.nextKey("pg-order-create")
		createResult := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			createResult <- h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
				"scope": scope, "epic": epicID, "type": "product", "no": "v1", "tag": "Tag v1", "reason": "Reason v1",
			}), map[string]string{HeaderIdempotencyKey: createKey})
		}()
		waitForGate(t, createBegun, "solution create begin")
		close(archiveRelease)

		archiveRes := <-archiveResult
		createRes := <-createResult
		archived := requirementData(t, decodeSuccess(t, archiveRes, http.StatusOK))
		if archived["archived_at"] == nil || archived["rev"] != float64(2) {
			t.Errorf("archive-first response = %#v", archived)
		}
		assertError(t, createRes, http.StatusUnprocessableEntity, CodeInvalidEdge)
		var solutionCount int
		if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.solution WHERE epic_id = $1::uuid`, epicID).Scan(&solutionCount); err != nil || solutionCount != 0 {
			t.Errorf("solutions after archive-first create = %d, %v; want 0", solutionCount, err)
		}
		storedEpic, getErr := h.epicStore.GetByID(h.ctx, epicID)
		if getErr != nil || storedEpic.Rev != 2 || !storedEpic.Archived() || storedEpic.ArchivedBy != h.adminA {
			t.Errorf("epic after archive-first create = %#v err=%+v", storedEpic, getErr)
		}
	})

	t.Run("create first rejects archive", func(t *testing.T) {
		h := newPGEpicHarness(t)
		scope := h.proj1Scope()
		_, baselineID := h.seedRequirementAndConfirmedBaseline(t, "PG create archive order")
		rec := h.do(http.MethodPost, APIPrefix+"/epics", h.memberA, jsonBody(map[string]any{
			"scope": scope, "title": "PG create first epic", "baseline": baselineID,
		}), map[string]string{HeaderIdempotencyKey: h.nextKey("pg-order-epic")})
		epicID := requirementData(t, decodeSuccess(t, rec, http.StatusCreated))["id"].(string)

		createEntered := make(chan struct{})
		createRelease := make(chan struct{})
		createBegun := make(chan struct{})
		h.solStore.tx = &gatedTxBeginner{pool: h.pool, entered: createEntered, release: createRelease, beginEntered: createBegun}
		createKey := h.nextKey("pg-order-create")
		createResult := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			createResult <- h.do(http.MethodPost, APIPrefix+"/solutions", h.memberA, jsonBody(map[string]any{
				"scope": scope, "epic": epicID, "type": "product", "no": "v1", "tag": "Tag v1", "reason": "Reason v1",
			}), map[string]string{HeaderIdempotencyKey: createKey})
		}()
		waitForGate(t, createEntered, "solution create commit gate")

		archiveBegun := make(chan struct{})
		h.epicStore.tx = &gatedTxBeginner{pool: h.pool, beginEntered: archiveBegun}
		archiveKey := h.nextKey("pg-order-archive")
		archiveResult := make(chan *httptest.ResponseRecorder, 1)
		go func() {
			archiveResult <- h.do(http.MethodDelete, APIPrefix+"/epics/"+epicID, h.adminA, "", writeHeaders(archiveKey, "1"))
		}()
		waitForGate(t, archiveBegun, "epic archive begin")
		close(createRelease)

		createRes := <-createResult
		archiveRes := <-archiveResult
		created := requirementData(t, decodeSuccess(t, createRes, http.StatusCreated))
		if created["epic"] != epicID || created["no"] != "v1" {
			t.Errorf("create-first response = %#v", created)
		}
		assertError(t, archiveRes, http.StatusUnprocessableEntity, CodeInvalidEdge)
		var solutionCount int
		if err := h.pool.QueryRow(h.ctx, `SELECT COUNT(*) FROM collab.solution WHERE epic_id = $1::uuid`, epicID).Scan(&solutionCount); err != nil || solutionCount != 1 {
			t.Errorf("solutions after create-first archive = %d, %v; want 1", solutionCount, err)
		}
		storedEpic, getErr := h.epicStore.GetByID(h.ctx, epicID)
		if getErr != nil || storedEpic.Rev != 1 || storedEpic.Archived() {
			t.Errorf("epic after create-first archive = %#v err=%+v", storedEpic, getErr)
		}
	})
}
