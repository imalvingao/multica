package collabv1

import (
	"context"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func ensurePlanningRequirementFixture(t *testing.T, pool *pgxpool.Pool, h *testHarness) {
	t.Helper()
	ctx := context.Background()
	// Integration branch fixture: T-01 owns this table in the integrated
	// schema; creating it when absent keeps isolated planning runs using the
	// authoritative PG requirement reader instead of an in-memory stub.
	if _, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS collab.requirement (
			id UUID NOT NULL DEFAULT gen_random_uuid(),
			tenant_id UUID NOT NULL,
			scope_kind TEXT NOT NULL,
			workspace_id UUID,
			project_id UUID,
			scope_key UUID NOT NULL,
			rev BIGINT NOT NULL DEFAULT 1,
			created_by UUID NOT NULL,
			updated_by UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			type TEXT NOT NULL,
			template_id UUID NOT NULL,
			template_version BIGINT NOT NULL,
			template_rev BIGINT NOT NULL,
			title TEXT NOT NULL,
			owner UUID,
			priority TEXT,
			values_json JSONB NOT NULL DEFAULT '{}'::jsonb,
			roles_json JSONB NOT NULL DEFAULT '[]'::jsonb,
			state TEXT NOT NULL,
			handover_lock_id UUID,
			archived_at TIMESTAMPTZ,
			archived_by UUID,
			CONSTRAINT requirement_pkey PRIMARY KEY (id),
			CONSTRAINT requirement_tenant_id_id_key UNIQUE (tenant_id, id),
			CONSTRAINT requirement_scope_check CHECK (
				(scope_kind = 'tenant' AND workspace_id IS NULL AND project_id IS NULL AND scope_key = tenant_id)
				OR (scope_kind = 'workspace' AND workspace_id IS NOT NULL AND project_id IS NULL AND scope_key = workspace_id)
				OR (scope_kind = 'project' AND workspace_id IS NOT NULL AND project_id IS NOT NULL AND scope_key = project_id)
			),
			CONSTRAINT requirement_rev_check CHECK (rev >= 1),
			CONSTRAINT requirement_type_format_check CHECK (type ~ '^[a-z][a-z0-9_-]{0,63}$'),
			CONSTRAINT requirement_template_version_positive_check CHECK (template_version >= 1),
			CONSTRAINT requirement_template_rev_positive_check CHECK (template_rev >= 1),
			CONSTRAINT requirement_title_non_empty_check CHECK (btrim(title) <> ''),
			CONSTRAINT requirement_priority_non_empty_check CHECK (priority IS NULL OR btrim(priority) <> ''),
			CONSTRAINT requirement_state_format_check CHECK (state ~ '^[a-z][a-z0-9_-]{0,63}$'),
			CONSTRAINT requirement_values_object_check CHECK (jsonb_typeof(values_json) = 'object'),
			CONSTRAINT requirement_roles_array_check CHECK (jsonb_typeof(roles_json) = 'array'),
			CONSTRAINT requirement_archive_pair_check CHECK ((archived_at IS NULL) = (archived_by IS NULL))
		)`); err != nil {
		t.Fatalf("create requirement fixture table: %v", err)
	}
	rows := []struct {
		id                        string
		tenantID, wsID, projectID string
		scopeKind, scopeKey       string
		rev                       int64
		archived                  bool
	}{
		{h.reqA, h.tenantA, h.wsA1, h.projA, "project", h.projA, 3, false},
		{h.reqPriv, h.tenantA, h.wsA1, h.projPriv, "project", h.projPriv, 1, false},
		{h.reqB, h.tenantB, h.wsB1, h.projB, "project", h.projB, 1, false},
		{h.reqA2, h.tenantA, h.wsA1, h.projA2, "project", h.projA2, 2, false},
	}
	for _, row := range rows {
		var archivedAt, archivedBy any
		if row.archived {
			archivedAt = "2026-01-01T00:00:00Z"
			archivedBy = h.adminA
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO collab.requirement (id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, type, template_id, template_version, template_rev, title, state,
				archived_at, archived_by)
			VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5::uuid, $6::uuid, $7, $8::uuid, $8::uuid,
				'requirement', $9::uuid, 1, 1, $10, 'draft', $11, $12::uuid)`,
			row.id, row.tenantID, row.scopeKind, row.wsID, row.projectID, row.scopeKey, row.rev,
			h.adminA, h.tenantTemplate, "Requirement "+row.id, archivedAt, archivedBy); err != nil {
			t.Fatalf("seed requirement fixture row %s: %v", row.id, err)
		}
	}
}

func newPlanningPGHarness(t *testing.T) (*testHarness, *pgxpool.Pool, *PGPlanningStore, *PGPolicyStore) {
	t.Helper()
	pool, _ := newPeoplePGPool(t)
	h := newHarness(t)
	ensurePlanningRequirementFixture(t, pool, h)
	policyStore := NewPGPolicyStore(pool)
	planningStore := NewPGPlanningStore(pool)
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
	})
	h.rt.RegisterPolicyRoutes()
	h.rt.RegisterPlanningRoutes()
	return h, pool, planningStore, policyStore
}

func pgCount(t *testing.T, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

func TestPlanningIntegrationPGIterationReleaseScopeAndEvents(t *testing.T) {
	h, pool, _, _ := newPlanningPGHarness(t)
	ctx := context.Background()
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	projQuery := h.scopeQuery(projA)

	// Create iteration with goal and ordered requirement associations; master,
	// association rows, event and outbox row are committed together.
	createBody := peopleJSON(t, map[string]any{
		"scope":           wsScope,
		"name":            "Sprint 12",
		"goal":            "Ship durable planning",
		"requirement_ids": []string{h.reqA},
		"start_at":        "2027-01-04T00:00:00Z",
	})
	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), createBody, writeHeaders("pg-iter-create", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	if iterData["goal"] != "Ship durable planning" || iterData["end_at"] != "2027-01-25T00:00:00Z" {
		t.Fatalf("created iteration = %#v", iterData)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND goal = 'Ship durable planning' AND scope_kind = 'workspace'`, iterID); n != 1 {
		t.Fatalf("iteration row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND requirement_id = $2::uuid AND position = 0 AND scope_kind = 'workspace'`, iterID, h.reqA); n != 1 {
		t.Fatalf("iteration_requirement row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 1 AND type = 'planning.iteration.changed' AND payload->'master'->>'goal' = 'Ship durable planning'`, "iteration:"+iterID); n != 1 {
		t.Fatalf("iteration event row count = %d", n)
	}
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id = o.event_id WHERE e.stream = $1 AND o.destination = 'execution'`, "iteration:"+iterID); n != 1 {
		t.Fatalf("iteration outbox row count = %d", n)
	}

	// Duplicate IDs are rejected before any write, and a failed replacement
	// rolls back association rows, rev and event sequence.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA, h.reqA2}}), writeHeaders("pg-iter-replace", "1"))
	replaced := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if replaced["rev"] != float64(2) || len(replaced["requirement_ids"].([]any)) != 2 {
		t.Fatalf("replaced iteration = %#v", replaced)
	}
	if replaced["requirement_ids"].([]any)[0] != h.reqA || replaced["requirement_ids"].([]any)[1] != h.reqA2 {
		t.Fatalf("requirement order = %#v", replaced["requirement_ids"])
	}
	beforeEvents := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iterID)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA, h.reqB}}), writeHeaders("pg-iter-replace-fail", "2"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iterID); got != beforeEvents {
		t.Fatalf("failed replace events = %d, want %d", got, beforeEvents)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid`, iterID); got != 2 {
		t.Fatalf("failed replace association rows = %d, want 2", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 2`, iterID); got != 1 {
		t.Fatalf("failed replace mutated iteration rev")
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.outbox o JOIN collab.event e ON e.id = o.event_id WHERE e.stream = $1`, "iteration:"+iterID); got != beforeEvents {
		t.Fatalf("failed replace outbox rows = %d, want %d", got, beforeEvents)
	}

	// Scope change is rejected while existing refs are outside the new scope;
	// after clearing refs and assigning a covered requirement it succeeds and
	// rewrites child association scope columns in the same transaction.
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-iter-scope-mismatch", "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 2 AND scope_kind = 'workspace'`, iterID); got != 1 {
		t.Fatalf("mismatch scope mutated iteration")
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{}}), writeHeaders("pg-iter-clear", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"requirement_ids": []string{h.reqA}}), writeHeaders("pg-iter-set", "3"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-iter-scope", "4"))
	scoped := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if scoped["scope"].(map[string]any)["project_id"] != h.projA || scoped["rev"] != float64(5) || len(scoped["requirement_ids"].([]any)) != 1 {
		t.Fatalf("scoped iteration = %#v", scoped)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration_requirement WHERE iteration_id = $1::uuid AND scope_kind = 'project' AND project_id = $2::uuid AND scope_key = $2::uuid AND requirement_id = $3::uuid`, iterID, h.projA, h.reqA); got != 1 {
		t.Fatalf("child association scope not updated, count=%d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 5 AND payload->>'action' = 'scope_changed' AND payload->'master'->'scope'->>'project_id' = $2`, "iteration:"+iterID, h.projA); got != 1 {
		t.Fatalf("scope change event count = %d", got)
	}

	// Once synced_at is set, scope PATCH is rejected for an authorized caller
	// without mutating the row or emitting a sync event.
	if _, err := pool.Exec(ctx, `UPDATE collab.iteration SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, iterID); err != nil {
		t.Fatalf("set synced_at: %v", err)
	}
	beforeEvents = pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iterID)
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+iterID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsScope}), writeHeaders("pg-iter-scope-locked", "5"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("locked scope field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.iteration WHERE id = $1::uuid AND rev = 5 AND scope_kind = 'project' AND project_id = $2::uuid AND synced_at IS NOT NULL`, iterID, h.projA); got != 1 {
		t.Fatalf("locked scope mutated iteration")
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "iteration:"+iterID); got != beforeEvents {
		t.Fatalf("locked scope emitted events = %d, want %d", got, beforeEvents)
	}
	// Rejection audit is recorded with desensitized locked metadata.
	var lockedAudit bool
	for _, a := range h.audit.Records() {
		if a.Action == string(PermIterationScopeChange) && a.Result == "denied" && a.Metadata["locked"] == true && a.Metadata["synced"] == true {
			lockedAudit = true
		}
	}
	if !lockedAudit {
		t.Errorf("locked scope audit missing: %#v", h.audit.Records())
	}

	// Iteration lifecycle persists transitions and archive through PG; list
	// filters state and include_archived, and duplicate release number update
	// conflicts without a write.
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Lifecycle", "start_at": "2027-02-01T00:00:00Z",
	}), writeHeaders("pg-iter-life", ""))
	life := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	lifeID := life["id"].(string)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+lifeID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": IterationStatusInProgress}), writeHeaders("pg-iter-life-tr", "1"))
	lifeView := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if lifeView["state"] != IterationStatusInProgress || lifeView["rev"] != float64(2) {
		t.Fatalf("lifecycle transition = %#v", lifeView)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery+"&state=in_progress", humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 1 || items[0].(map[string]any)["id"] != lifeID {
		t.Fatalf("state-filtered iteration list = %#v", items)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/iterations/"+lifeID, humanP(h.adminA), "", writeHeaders("pg-iter-life-arch", "2"))
	if decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["rev"] != float64(3) {
		t.Fatalf("lifecycle archive rev mismatch")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery, humanP(h.adminA), "", nil)
	for _, item := range decodeSuccess(t, rec, http.StatusOK)["items"].([]any) {
		if item.(map[string]any)["id"] == lifeID {
			t.Fatalf("archived iteration in default list")
		}
	}
	rec = h.do(http.MethodGet, APIPrefix+"/iterations?"+projQuery+"&include_archived=true", humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 2 {
		t.Fatalf("archived iteration list = %#v", items)
	}

	// Release master: name, parent, content, uniqueness, cycle, transitions and
	// scope change all persist through the PG store.
	majorBody := peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.0", "name": "General availability", "kind": "major",
		"main": "main", "target": "release/1.0.0", "content": []any{},
	})
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), majorBody, writeHeaders("pg-rel-major", ""))
	major := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	majorID := major["id"].(string)
	if major["name"] != "General availability" || major["must_merge"] != false || major["parent"] != nil {
		t.Fatalf("major release = %#v", major)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND name = 'General availability' AND parent_id IS NULL AND must_merge = false`, majorID); got != 1 {
		t.Fatalf("major row count = %d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), majorBody, writeHeaders("pg-rel-major-dup", ""))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "number" {
		t.Errorf("duplicate number field = %q", e.Field)
	}
	patchBody := peopleJSON(t, map[string]any{
		"scope": projA, "number": "1.0.1", "name": "Hotfix", "kind": "patch", "parent": majorID,
		"main": "main", "target": "release/1.0.1",
		"content": []map[string]any{{"kind": "iteration", "id": iterID}, {"kind": "change", "id": h.reqA}},
	})
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), patchBody, writeHeaders("pg-rel-patch", ""))
	patchRel := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	patchID := patchRel["id"].(string)
	if patchRel["name"] != "Hotfix" || patchRel["must_merge"] != true || patchRel["parent"] != majorID {
		t.Fatalf("patch release = %#v", patchRel)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release_content WHERE release_id = $1::uuid AND kind = 'iteration' AND ref_id = $2::uuid AND position = 0`, patchID, iterID); got != 1 {
		t.Fatalf("release_content iteration row count = %d", got)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 1 AND payload->'master'->>'name' = 'Hotfix' AND payload->'parent_refs'->>'release' = $2`, "release:"+patchID, majorID); got != 1 {
		t.Fatalf("release event row count = %d", got)
	}
	// Duplicate number failure leaves no row/event behind.
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE number = '1.0.0'`); got != 1 {
		t.Fatalf("duplicate number rows = %d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+majorID, humanP(h.adminA), peopleJSON(t, map[string]any{"parent": patchID}), writeHeaders("pg-rel-cycle", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "parent" {
		t.Errorf("cycle field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND parent_id IS NULL`, majorID); got != 1 {
		t.Fatalf("cycle request mutated major")
	}
	// Published and closed timestamps persist; merge-required blocks close.
	rev := "1"
	for i, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished} {
		rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": to}), writeHeaders("pg-rel-tr-"+string(rune('a'+i)), rev))
		decodeSuccess(t, rec, http.StatusOK)
		rev = jsonNumberString(int64(2 + i))
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND state = 'published' AND published_at IS NOT NULL AND closed_at IS NULL`, patchID); got != 1 {
		t.Fatalf("published state row count = %d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+patchID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": ReleaseStatusClosed}), writeHeaders("pg-rel-close-blocked", rev))
	assertError(t, rec, http.StatusConflict, CodeMergeRequired)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND state = 'published' AND closed_at IS NULL`, patchID); got != 1 {
		t.Fatalf("blocked close mutated release")
	}
	// Major release closes with timestamps.
	rev = "1"
	for i, to := range []string{ReleaseStatusInDevelopment, ReleaseStatusPendingPublish, ReleaseStatusPublished, ReleaseStatusClosed} {
		rec = h.do(http.MethodPost, APIPrefix+"/releases/"+majorID+"/transition", humanP(h.adminA), peopleJSON(t, map[string]any{"to": to}), writeHeaders("pg-rel-major-tr-"+string(rune('a'+i)), rev))
		decodeSuccess(t, rec, http.StatusOK)
		rev = jsonNumberString(int64(2 + i))
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND state = 'closed' AND published_at IS NOT NULL AND closed_at IS NOT NULL`, majorID); got != 1 {
		t.Fatalf("closed major state row count = %d", got)
	}
	// Release scope change with an associated iteration edge in the old scope
	// is rejected; a release without edges moves and updates its child row
	// scopes, then locks after sync.
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+patchID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA2}), writeHeaders("pg-rel-scope-edge", rev))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "2.0.0", "name": "Next", "kind": "major", "main": "main", "target": "release/2.0.0", "content": []any{},
	}), writeHeaders("pg-rel-major2", ""))
	major2 := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	major2ID := major2["id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+major2ID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsScope}), writeHeaders("pg-rel-scope-move", "1"))
	moved := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if moved["scope"].(map[string]any)["kind"] != "workspace" || moved["rev"] != float64(2) {
		t.Fatalf("moved release = %#v", moved)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1 AND seq = 2 AND payload->>'action' = 'scope_changed'`, "release:"+major2ID); got != 1 {
		t.Fatalf("release scope event count = %d", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE collab.release SET synced_at = now(), sync_status = 'success' WHERE id = $1::uuid`, major2ID); err != nil {
		t.Fatalf("set release synced_at: %v", err)
	}
	beforeEvents = pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "release:"+major2ID)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+major2ID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projA}), writeHeaders("pg-rel-scope-locked", "2"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "scope" {
		t.Errorf("locked release scope field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 2 AND scope_kind = 'workspace' AND synced_at IS NOT NULL`, major2ID); got != 1 {
		t.Fatalf("locked release scope mutated release")
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "release:"+major2ID); got != beforeEvents {
		t.Fatalf("locked release scope events = %d, want %d", got, beforeEvents)
	}
	// Update conflict on duplicate number maps to INVALID_FIELD(number) without
	// writes; archive is idempotent with persisted archived_at.
	rec = h.do(http.MethodPost, APIPrefix+"/releases", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "number": "3.0.0", "name": "Third", "kind": "major", "main": "main", "target": "release/3.0.0", "content": []any{},
	}), writeHeaders("pg-rel-major3", ""))
	major3 := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	major3ID := major3["id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+major3ID, humanP(h.adminA), peopleJSON(t, map[string]any{"number": "1.0.0"}), writeHeaders("pg-rel-dup-update", "1"))
	if e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField); e.Field != "number" {
		t.Errorf("duplicate update number field = %q", e.Field)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND rev = 1 AND number = '3.0.0'`, major3ID); got != 1 {
		t.Fatalf("duplicate update mutated release")
	}
	beforeEvents = pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "release:"+major2ID)
	rec = h.do(http.MethodDelete, APIPrefix+"/releases/"+major2ID, humanP(h.adminA), "", writeHeaders("pg-rel-arch", "2"))
	archivedRel := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if archivedRel["rev"] != float64(3) {
		t.Fatalf("archived release rev = %#v", archivedRel["rev"])
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.release WHERE id = $1::uuid AND archived_at IS NOT NULL AND rev = 3`, major2ID); got != 1 {
		t.Fatalf("archived release row count = %d", got)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/releases/"+major2ID, humanP(h.adminA), "", writeHeaders("pg-rel-arch-again", "3"))
	if decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)["rev"] != float64(3) || pgCount(t, pool, `SELECT count(*) FROM collab.event WHERE stream = $1`, "release:"+major2ID) != beforeEvents+1 {
		t.Fatalf("idempotent release archive mutated state")
	}
	// List details return the new fields from PG-backed reads.
	rec = h.do(http.MethodGet, APIPrefix+"/releases?"+projQuery, humanP(h.memberA), "", nil)
	items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("release list len = %d, want 3", len(items))
	}
}

func TestPlanningIntegrationPGPolicyStoreAndAuthorization(t *testing.T) {
	h, pool, _, _ := newPlanningPGHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}

	// Create an explicit user allow policy; PG authorizer applies it to member.
	allowBody := peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	})
	rec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), allowBody, writeHeaders("pg-pol-allow", ""))
	allow := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	allowID := allow["id"].(string)
	if allow["created_by"] != h.adminA || allow["updated_by"] != h.adminA || allow["rev"] != float64(1) {
		t.Fatalf("created policy = %#v", allow)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND tenant_id = $2::uuid AND subject_id = $3 AND effect = 'allow'`, allowID, h.tenantA, h.memberA); got != 1 {
		t.Fatalf("policy row count = %d", got)
	}
	iterBody := peopleJSON(t, map[string]any{"scope": projA, "name": "Policy Sprint", "start_at": "2027-01-04T00:00:00Z"})
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), iterBody, writeHeaders("pg-pol-iter-allow", ""))
	decodeSuccess(t, rec, http.StatusCreated)

	// Role subject_id is stored as TEXT and a deny for role member wins over
	// the explicit user allow.
	denyBody := peopleJSON(t, map[string]any{
		"scope": projA, "action": "iteration.create", "subject_kind": "role", "subject_id": "member", "effect": "deny",
	})
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), denyBody, writeHeaders("pg-pol-deny", ""))
	deny := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	denyID := deny["id"].(string)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND subject_kind = 'role' AND subject_id = 'member' AND effect = 'deny'`, denyID); got != 1 {
		t.Fatalf("role policy row count = %d", got)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), iterBody, writeHeaders("pg-pol-iter-deny", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Policy list filters and exact-scope isolation read PG rows.
	rec = h.do(http.MethodGet, APIPrefix+"/policies?"+projQuery+"&action=iteration.create&subject_kind=role", humanP(h.adminA), "", nil)
	items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["id"] != denyID {
		t.Fatalf("filtered policy list = %#v", items)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/policies?"+h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}), humanP(h.adminA), "", nil)
	if items := decodeSuccess(t, rec, http.StatusOK)["items"].([]any); len(items) != 0 {
		t.Fatalf("policy list isolation = %#v", items)
	}

	// Policy scope move to a wider workspace scope requires manage on the new
	// scope, updates the row and bumps rev; stale If-Match conflicts.
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+denyID, humanP(h.adminA), peopleJSON(t, map[string]any{"scope": wsScope}), writeHeaders("pg-pol-move", "1"))
	moved := decodeSuccess(t, rec, http.StatusOK)["data"].(map[string]any)
	if moved["scope"].(map[string]any)["kind"] != "workspace" || moved["rev"] != float64(2) || moved["subject_id"] != "member" {
		t.Fatalf("moved policy = %#v", moved)
	}
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND scope_kind = 'workspace' AND workspace_id = $2::uuid AND scope_key = $2::uuid AND rev = 2`, denyID, h.wsA1); got != 1 {
		t.Fatalf("moved policy row count = %d", got)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+denyID, humanP(h.adminA), peopleJSON(t, map[string]any{"effect": "allow"}), writeHeaders("pg-pol-stale", "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	// Moved role deny still applies at project scope (workspace policy covers).
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), iterBody, writeHeaders("pg-pol-iter-deny2", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Cross-tenant isolation: another tenant's policy is hidden on item routes
	// and excluded from tenant-scoped lists.
	userB := testUUID(t, 777)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: userB, Role: "admin"})
	h.dir.AddWorkspaceMember(h.wsB1, userB, "owner")
	h.dir.AddProjectMember(h.projB, userB)
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	rec = h.do(http.MethodPost, APIPrefix+"/policies", humanP(userB), peopleJSON(t, map[string]any{
		"scope": projB, "action": "release.create", "subject_kind": "role", "subject_id": "member", "effect": "allow",
	}), writeHeaders("pg-pol-b", ""))
	policyB := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	policyBID := policyB["id"].(string)
	rec = h.do(http.MethodPatch, APIPrefix+"/policies/"+policyBID, humanP(h.adminA), peopleJSON(t, map[string]any{"effect": "deny"}), writeHeaders("pg-pol-cross", "1"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Delete uses rev CAS and removes the policy row; stale delete conflicts.
	rec = h.do(http.MethodDelete, APIPrefix+"/policies/"+allowID, humanP(h.adminA), "", writeHeaders("pg-pol-del-stale", "9"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodDelete, APIPrefix+"/policies/"+allowID, humanP(h.adminA), "", writeHeaders("pg-pol-del", "1"))
	decodeSuccess(t, rec, http.StatusOK)
	if got := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid`, allowID); got != 0 {
		t.Fatalf("deleted policy rows = %d", got)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/policies/"+denyID, humanP(h.adminA), "", writeHeaders("pg-pol-del-deny", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.memberA), iterBody, writeHeaders("pg-pol-iter-restored", ""))
	// After both tenant A policies are gone, role default still denies member
	// create (no policy grant remains).
	assertError(t, rec, http.StatusForbidden, CodeDenied)
}
