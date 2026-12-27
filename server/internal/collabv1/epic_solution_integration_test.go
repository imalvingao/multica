package collabv1

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type pgEpicHarness struct {
	*epicHarness
	pool         *pgxpool.Pool
	ctx          context.Context
	baselines    *PGBaselineStore
	requirements *PGRequirementStore
	attachments  *PGAttachmentStore
}

func newPGEpicHarness(t *testing.T) *pgEpicHarness {
	t.Helper()
	pool, ctx := newTemplateIntegrationPool(t)
	base := newTemplateHarness(t)
	baseSvc := RegisterTemplateRoutes(base.rt, NewPGTemplateStore(pool))
	baseSvc.Now = func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) }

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
	var tick int
	now := func() time.Time {
		tick++
		return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC).Add(time.Duration(tick) * time.Second)
	}
	_ = epicSvc
	_ = solSvc
	_ = storySvc
	base.svc.Now = now
	h := &pgEpicHarness{
		epicHarness:  &epicHarness{reqHarness: &reqHarness{templateHarness: base}},
		pool:         pool,
		ctx:          ctx,
		baselines:    baseStore,
		requirements: reqStore,
		attachments:  attStore,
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
	story, err := NewPGStoryStore(h.pool).Create(h.ctx, StoryRecord{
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

	// Referenced versions cannot be archived; unreferenced ones can.
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v1["id"].(string), h.adminA, "", writeHeaders(h.nextKey("pg-del"), "3"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	rec = h.do(http.MethodDelete, APIPrefix+"/solutions/"+v2["id"].(string), h.adminA, "", writeHeaders(h.nextKey("pg-del"), "2"))
	if archived := requirementData(t, decodeSuccess(t, rec, http.StatusOK)); archived["state"] != "archived" {
		t.Errorf("PG archived v2 = %#v", archived)
	}

	// Epic detail lists both solution and story IDs from PostgreSQL.
	rec = h.do(http.MethodGet, APIPrefix+"/epics/"+epicID, h.memberA, "", nil)
	detail := requirementData(t, decodeSuccess(t, rec, http.StatusOK))
	sols, _ := detail["solutions"].([]any)
	stories, _ := detail["stories"].([]any)
	if len(sols) != 1 || sols[0] != v1["id"] || len(stories) != 1 || stories[0] != story.ID {
		t.Errorf("PG epic detail solutions=%#v stories=%#v", detail["solutions"], detail["stories"])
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

	store := NewPGSolutionStoreWithTx(h.pool, nil)
	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)
	ids := make([]string, 2)
	for i, no := range []string{"v1", "v2"} {
		created, err := store.Create(h.ctx, SolutionRecord{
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
			_, err := store.Activate(context.Background(), SolutionActivateInput{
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
