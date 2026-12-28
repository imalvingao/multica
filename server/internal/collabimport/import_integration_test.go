package collabimport

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
)

func importTestDatabaseURL(t *testing.T) string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("COLLAB_TEST_DATABASE_URL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if raw == "" {
		t.Skip("set COLLAB_TEST_DATABASE_URL (or DATABASE_URL) to an isolated collab_*_test database to run collab import integration tests")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse test database URL: %v", err)
	}
	dbName := strings.TrimPrefix(parsed.Path, "/")
	if !strings.HasPrefix(dbName, "collab_") || !strings.HasSuffix(dbName, "_test") {
		t.Fatalf("refusing import integration test against database %q: name must match collab_*_test", dbName)
	}
	return raw
}

func setupImportDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, importTestDatabaseURL(t))
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping isolated test database: %v", err)
	}
	var currentDB string
	if err := pool.QueryRow(ctx, "SELECT current_database()").Scan(&currentDB); err != nil {
		t.Fatalf("check current_database: %v", err)
	}
	if !strings.HasPrefix(currentDB, "collab_") || !strings.HasSuffix(currentDB, "_test") {
		t.Fatalf("connected database %q is not an isolated collab_*_test database", currentDB)
	}

	// Reset the isolated schema and recreate the minimal upstream master-data
	// tables the preflight reads. Upstream production schema is not required
	// because the tenantmigrate conflict checker is injected.
	reset := []string{
		`DROP SCHEMA IF EXISTS collab CASCADE`,
		`DROP TABLE IF EXISTS audit_event CASCADE`,
		`DROP TABLE IF EXISTS tenant_membership CASCADE`,
		`DROP TABLE IF EXISTS project CASCADE`,
		`DROP TABLE IF EXISTS workspace CASCADE`,
		`DROP TABLE IF EXISTS tenant CASCADE`,
		`DROP TABLE IF EXISTS "user" CASCADE`,
	}
	for i, stmt := range reset {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("reset isolated test database statement %d: %v", i, err)
		}
	}
	upstream := []string{
		`CREATE TABLE tenant (id UUID PRIMARY KEY, status TEXT NOT NULL)`,
		`CREATE TABLE "user" (id UUID PRIMARY KEY, email TEXT NOT NULL, deleted_at TIMESTAMPTZ)`,
		`CREATE TABLE tenant_membership (
			tenant_id UUID NOT NULL,
			user_id UUID NOT NULL,
			role TEXT NOT NULL,
			status TEXT NOT NULL,
			PRIMARY KEY (tenant_id, user_id)
		)`,
		`CREATE TABLE workspace (id UUID PRIMARY KEY, slug TEXT NOT NULL, tenant_id UUID)`,
		`CREATE TABLE project (
			id UUID PRIMARY KEY,
			workspace_id UUID NOT NULL,
			title TEXT NOT NULL,
			visibility TEXT NOT NULL DEFAULT 'workspace',
			legacy_access BOOLEAN NOT NULL DEFAULT false
		)`,
		`CREATE TABLE audit_event (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			occurred_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			tenant_id UUID,
			workspace_id UUID,
			project_id UUID,
			category TEXT NOT NULL,
			action TEXT NOT NULL,
			actor_type TEXT NOT NULL CHECK (actor_type IN ('user','agent','system','platform_admin')),
			actor_id UUID,
			target_type TEXT NOT NULL,
			target_id UUID,
			result TEXT NOT NULL CHECK (result IN ('success','denied','failure')),
			reason_code TEXT,
			metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
			request_id TEXT,
			ip TEXT
		)`,
		`CREATE OR REPLACE FUNCTION audit_event_append_only() RETURNS trigger AS $$
		BEGIN
			RAISE EXCEPTION 'audit_event is append-only';
		END;
		$$ LANGUAGE plpgsql`,
		`CREATE TRIGGER trg_audit_event_append_only
			BEFORE UPDATE OR DELETE ON audit_event
			FOR EACH ROW EXECUTE FUNCTION audit_event_append_only()`,
	}
	for i, stmt := range upstream {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("create upstream test schema statement %d: %v", i, err)
		}
	}
	if _, err := migrations.Run(ctx, pool, migrations.Options{Direction: migrations.Up}); err != nil {
		t.Fatalf("apply collab migrations: %v", err)
	}
	return pool
}

type fakeConflictChecker struct {
	ids    []string
	byType map[string]int
	ready  bool
	err    error
	calls  int
}

func (f *fakeConflictChecker) PendingConflicts(_ context.Context, _ *pgxpool.Pool, _ string) ([]string, map[string]int, bool, error) {
	f.calls++
	if f.err != nil {
		return nil, nil, false, f.err
	}
	ids := append([]string{}, f.ids...)
	byType := map[string]int{}
	for k, v := range f.byType {
		byType[k] = v
	}
	return ids, byType, f.ready, nil
}

func passingConflicts() *fakeConflictChecker {
	return &fakeConflictChecker{ids: []string{}, byType: map[string]int{}, ready: true}
}

type testClock struct{ t time.Time }

func (c *testClock) now() time.Time          { return c.t }
func (c *testClock) advance(d time.Duration) { c.t = c.t.Add(d) }

func newImportService(pool *pgxpool.Pool, clock *testClock, conflicts ConflictChecker) *Service {
	return &Service{
		Pool:      pool,
		Now:       clock.now,
		BuildSHA:  "t17-test-build-sha",
		Conflicts: conflicts,
	}
}

func seedImportFixture(t *testing.T, pool *pgxpool.Pool, ids fixtureIDs) {
	t.Helper()
	ctx := context.Background()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO tenant (id, status) VALUES ($1::uuid, 'active')`, []any{ids.TenantID}},
		{`INSERT INTO "user" (id, email) VALUES ($1::uuid, $2)`, []any{ids.User1, "synthetic-u1@example.test"}},
		{`INSERT INTO "user" (id, email) VALUES ($1::uuid, $2)`, []any{ids.User2, "synthetic-u2@example.test"}},
		{`INSERT INTO "user" (id, email) VALUES ($1::uuid, $2)`, []any{ids.User3, "synthetic-u3@example.test"}},
		{`INSERT INTO "user" (id, email) VALUES ($1::uuid, $2)`, []any{ids.User4, "synthetic-u4@example.test"}},
		{`INSERT INTO tenant_membership (tenant_id, user_id, role, status) VALUES ($1::uuid, $2::uuid, 'admin', 'active')`, []any{ids.TenantID, ids.OperatorID}},
		{`INSERT INTO tenant_membership (tenant_id, user_id, role, status) VALUES ($1::uuid, $2::uuid, 'member', 'active')`, []any{ids.TenantID, ids.User1}},
		{`INSERT INTO tenant_membership (tenant_id, user_id, role, status) VALUES ($1::uuid, $2::uuid, 'member', 'active')`, []any{ids.TenantID, ids.User2}},
		{`INSERT INTO tenant_membership (tenant_id, user_id, role, status) VALUES ($1::uuid, $2::uuid, 'member', 'active')`, []any{ids.TenantID, ids.User3}},
		{`INSERT INTO workspace (id, slug, tenant_id) VALUES ($1::uuid, $2, $3::uuid)`, []any{ids.WorkspaceID, "synthetic-ws-" + ids.WorkspaceID[:8], ids.TenantID}},
		{`INSERT INTO project (id, workspace_id, title, visibility) VALUES ($1::uuid, $2::uuid, 'Synthetic Project One', 'workspace')`, []any{ids.ProjectID, ids.WorkspaceID}},
		{`INSERT INTO project (id, workspace_id, title, visibility) VALUES ($1::uuid, $2::uuid, 'Synthetic Project Two', 'private')`, []any{ids.Project2ID, ids.WorkspaceID}},
	}
	for i, st := range stmts {
		if _, err := pool.Exec(ctx, st.sql, st.args...); err != nil {
			t.Fatalf("seed upstream fixture statement %d: %v", i, err)
		}
	}
	templateID := uuid.NewSHA1(uuid.NameSpaceURL, []byte("collab-import-test/"+ids.TenantID+"/template")).String()
	_, err := pool.Exec(ctx, `
		INSERT INTO collab.template (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key,
			created_by, updated_by, type, name, version, state, states_json
		) VALUES (
			$1::uuid, $2::uuid, 'tenant', NULL, NULL, $2::uuid,
			$3::uuid, $3::uuid, 'story', 'Synthetic Story Workflow', 1, 'active',
			'[{"code":"draft"},{"code":"in_progress"},{"code":"done"}]'::jsonb
		)
	`, templateID, ids.TenantID, ids.OperatorID)
	if err != nil {
		t.Fatalf("seed template fixture: %v", err)
	}
}

type dbSnapshot struct {
	Org, OrgMember, Binding, Requirement, Note, Review, Baseline, ChangeReq, Relation, Attachment int
	ImportMap, Projection, Event, Audit                                                           int
}

func snapshotTenant(t *testing.T, pool *pgxpool.Pool, tenantID string) dbSnapshot {
	t.Helper()
	ctx := context.Background()
	count := func(sql string) int {
		var n int
		if err := pool.QueryRow(ctx, sql, tenantID).Scan(&n); err != nil {
			t.Fatalf("snapshot query %q: %v", sql, err)
		}
		return n
	}
	return dbSnapshot{
		Org:         count(`SELECT count(*) FROM collab.org WHERE tenant_id = $1::uuid`),
		OrgMember:   count(`SELECT count(*) FROM collab.org_member WHERE tenant_id = $1::uuid`),
		Binding:     count(`SELECT count(*) FROM collab.binding WHERE tenant_id = $1::uuid`),
		Requirement: count(`SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`),
		Note:        count(`SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid`),
		Review:      count(`SELECT count(*) FROM collab.review WHERE tenant_id = $1::uuid`),
		Baseline:    count(`SELECT count(*) FROM collab.baseline WHERE tenant_id = $1::uuid`),
		ChangeReq:   count(`SELECT count(*) FROM collab.change_req WHERE tenant_id = $1::uuid`),
		Relation:    count(`SELECT count(*) FROM collab.relation WHERE tenant_id = $1::uuid`),
		Attachment:  count(`SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`),
		ImportMap:   count(`SELECT count(*) FROM collab.import_map WHERE tenant_id = $1::uuid`),
		Projection:  count(`SELECT count(*) FROM collab.projection WHERE tenant_id = $1::uuid`),
		Event:       count(`SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid`),
		Audit:       count(`SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid`),
	}
}

func countTenantSQL(t *testing.T, pool *pgxpool.Pool, tenantID, sql string, extra ...any) int {
	t.Helper()
	args := append([]any{tenantID}, extra...)
	var n int
	if err := pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", sql, err)
	}
	return n
}

func mustSucceed(t *testing.T, rep *Report, err error) *Report {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep == nil {
		t.Fatalf("nil report")
	}
	return rep
}

func wantStatus(t *testing.T, want string, fn func() (*Report, error)) *Report {
	t.Helper()
	rep, err := fn()
	return mustStatus(t, rep, err, want)
}

func mustStatus(t *testing.T, rep *Report, err error, want string) *Report {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rep == nil {
		t.Fatalf("nil report")
	}
	if rep.Status != want {
		t.Fatalf("status = %q, want %q (blocking=%v checks=%+v)", rep.Status, want, rep.BlockingIssues, rep.Checks)
	}
	return rep
}

func assertSnapshot(t *testing.T, label string, got, want dbSnapshot) {
	t.Helper()
	if got != want {
		t.Fatalf("%s snapshot mismatch:\n got  %+v\n want %+v", label, got, want)
	}
}

func findQuarantine(rep *Report, kind, oldID string) *QuarantineItem {
	for i := range rep.Quarantined {
		if rep.Quarantined[i].Kind == kind && rep.Quarantined[i].OldID == oldID {
			return &rep.Quarantined[i]
		}
	}
	return nil
}

func TestImportIntegration(t *testing.T) {
	pool := setupImportDatabase(t)
	ctx := context.Background()

	t.Run("missing sample pauses without any database write", func(t *testing.T) {
		ids := newFixtureIDs("it-pause")
		clock := &testClock{t: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		sample := baseSample()
		manifest := baseManifest(ids)
		manifest.SampleSHA256 = ""
		manifestBytes := rawManifestBytes(t, manifest)
		sampleBytes := rawSampleBytes(t, sample)

		missingSample := ParseInputs(manifestBytes, nil, true, false)
		if !missingSample.Paused || missingSample.PauseReason != PauseMissingSample {
			t.Fatalf("missing sample input paused=%v reason=%q", missingSample.Paused, missingSample.PauseReason)
		}
		for _, call := range []struct {
			name string
			fn   func() (*Report, error)
		}{
			{"plan", func() (*Report, error) { return svc.Plan(ctx, missingSample) }},
			{"apply", func() (*Report, error) { return svc.Apply(ctx, missingSample) }},
			{"reconcile", func() (*Report, error) { return svc.Reconcile(ctx, missingSample) }},
		} {
			got, err := call.fn()
			rep := mustStatus(t, got, err, StatusPaused)
			if rep.PauseReason != PauseMissingSample {
				t.Fatalf("%s pause reason = %q", call.name, rep.PauseReason)
			}
		}
		assertSnapshot(t, "after paused calls", snapshotTenant(t, pool, ids.TenantID), dbSnapshot{})

		missingManifest := ParseInputs(nil, sampleBytes, false, true)
		rep := wantStatus(t, StatusPaused, func() (*Report, error) { return svc.Apply(ctx, missingManifest) })
		if rep.PauseReason != PauseMissingManifest {
			t.Fatalf("missing manifest pause reason = %q", rep.PauseReason)
		}

		// A validation error is blocked (not paused) and also writes nothing.
		blocked := ParseInputs([]byte(`{"format":"collab_import_authorization_v1","unexpected":true}`), sampleBytes, true, true)
		rep = wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Apply(ctx, blocked) })
		if len(rep.BlockingIssues) == 0 {
			t.Fatalf("blocked report must list blocking issues")
		}
		assertSnapshot(t, "after paused/blocked calls", snapshotTenant(t, pool, ids.TenantID), dbSnapshot{})
	})

	t.Run("plan apply rerun and reconcile", func(t *testing.T) {
		ids := newFixtureIDs("it-core")
		seedImportFixture(t, pool, ids)
		in := newTestInputs(t, ids, nil, nil)
		clock := &testClock{t: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
		conflicts := passingConflicts()
		svc := newImportService(pool, clock, conflicts)
		runID := RunID(ids.TenantID, testSource, testBatch)

		// Plan: read-only mapping preview and preflight.
		plan := wantStatus(t, StatusPlanned, func() (*Report, error) { return svc.Plan(ctx, in) })
		if !plan.Checks.Passed || !plan.Checks.SourceAccounting || !plan.Checks.AuthorizedSet || !plan.Checks.NoPrivilegeEscalation || !plan.Checks.OrphanZero || !plan.Checks.TenantPreflight {
			t.Fatalf("plan checks not passing: %+v", plan.Checks)
		}
		if plan.Totals.SourceTotal != 17 || plan.Totals.AuthorizedTotal != 15 || plan.Totals.Success != 15 || plan.Totals.Created != 15 || plan.Totals.Quarantined != 0 || plan.Totals.UnauthorizedSkipped != 1 || plan.Totals.Excluded != 1 {
			t.Fatalf("plan totals mismatch: %+v", plan.Totals)
		}
		if plan.Authorization.ExpectedGrants != 5 || plan.Authorization.ActualGrants != 5 || plan.Authorization.Diff != 0 || !plan.Authorization.Passed {
			t.Fatalf("plan authorization diff mismatch: %+v", plan.Authorization)
		}
		if !plan.TenantPreflight.TargetIDsVerified || plan.TenantPreflight.VerifiedUsers != 3 || plan.TenantPreflight.PendingConflicts != 0 {
			t.Fatalf("plan tenant preflight mismatch: %+v", plan.TenantPreflight)
		}
		if plan.RunID != runID || len(plan.DB.ImportedIDs) != 0 {
			t.Fatalf("plan run id/db window mismatch: run=%q db=%+v", plan.RunID, plan.DB)
		}
		assertSnapshot(t, "after plan", snapshotTenant(t, pool, ids.TenantID), dbSnapshot{})
		if conflicts.calls == 0 {
			t.Fatalf("tenantmigrate conflict checker was not invoked")
		}

		// Apply: staged transactional import + reconciliation.
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !apply.Checks.Passed {
			t.Fatalf("apply checks failed: %+v blocking=%v", apply.Checks, apply.BlockingIssues)
		}
		if apply.Totals.SourceTotal != 17 || apply.Totals.AuthorizedTotal != 15 || apply.Totals.Success != 15 || apply.Totals.Created != 15 || apply.Totals.Existing != 0 || apply.Totals.Quarantined != 0 || apply.Totals.UnauthorizedSkipped != 1 || apply.Totals.Excluded != 1 {
			t.Fatalf("apply totals mismatch: %+v", apply.Totals)
		}
		if apply.Authorization.ExpectedGrants != 5 || apply.Authorization.ActualGrants != 5 || apply.Authorization.Diff != 0 || len(apply.Authorization.Extra) != 0 || len(apply.Authorization.Missing) != 0 {
			t.Fatalf("apply authorization diff mismatch: %+v", apply.Authorization)
		}
		if apply.Orphans.Count != 0 || apply.SampleDownload.Checked != 1 || apply.SampleDownload.Passed != 1 || apply.SampleDownload.Failed != 0 {
			t.Fatalf("apply orphans/download mismatch: orphans=%+v download=%+v", apply.Orphans, apply.SampleDownload)
		}
		if apply.Rerun.PriorRunFound || apply.Rerun.Created != 15 || apply.Rerun.NewOnRerun != 0 || !apply.Rerun.Passed {
			t.Fatalf("first apply rerun block mismatch: %+v", apply.Rerun)
		}
		if len(apply.DB.EventIDs) != 1 || apply.DB.AppliedAt != clock.t.Format(time.RFC3339Nano) {
			t.Fatalf("apply DB window mismatch: %+v", apply.DB)
		}
		if apply.DB.RowsByKind[KindTeam] != 1 || apply.DB.RowsByKind[KindMember] != 4 || apply.DB.RowsByKind[KindBinding] != 1 ||
			apply.DB.RowsByKind[KindRequirement] != 2 || apply.DB.RowsByKind[KindNote] != 1 || apply.DB.RowsByKind[KindReview] != 1 ||
			apply.DB.RowsByKind[KindBaseline] != 2 || apply.DB.RowsByKind[KindChange] != 1 || apply.DB.RowsByKind[KindEdge] != 1 || apply.DB.RowsByKind[KindFile] != 1 {
			t.Fatalf("apply rows_by_kind mismatch: %+v", apply.DB.RowsByKind)
		}
		afterApply := snapshotTenant(t, pool, ids.TenantID)
		wantAfterApply := dbSnapshot{Org: 1, OrgMember: 4, Binding: 1, Requirement: 2, Note: 1, Review: 1, Baseline: 2, ChangeReq: 1, Relation: 1, Attachment: 1, ImportMap: 15, Projection: 1, Event: 1, Audit: 1}
		assertSnapshot(t, "after apply", afterApply, wantAfterApply)

		// Verify actual persisted data and mappings.
		teamID := ObjectID(ids.TenantID, testSource, KindTeam, "legacy-team-1")
		req1ID := ObjectID(ids.TenantID, testSource, KindRequirement, "legacy-req-1")
		req2ID := ObjectID(ids.TenantID, testSource, KindRequirement, "legacy-req-2")
		noteID := ObjectID(ids.TenantID, testSource, KindNote, "legacy-note-1")
		baseline2ID := ObjectID(ids.TenantID, testSource, KindBaseline, "legacy-baseline-2")
		changeID := ObjectID(ids.TenantID, testSource, KindChange, "legacy-change-1")
		edgeID := ObjectID(ids.TenantID, testSource, KindEdge, "legacy-edge-1")
		fileID := ObjectID(ids.TenantID, testSource, KindFile, "legacy-file-1")

		roleCounts := map[string]int{}
		rows, err := pool.Query(ctx, `SELECT role FROM collab.org_member WHERE tenant_id = $1::uuid AND org_id = $2::uuid`, ids.TenantID, teamID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var role string
			if err := rows.Scan(&role); err != nil {
				t.Fatal(err)
			}
			roleCounts[role]++
		}
		rows.Close()
		wantRoles := map[string]int{"product_manager": 1, "tech_manager": 1, "developer": 1, "tester": 1}
		if len(roleCounts) != len(wantRoles) {
			t.Fatalf("org_member roles = %v, want %v", roleCounts, wantRoles)
		}
		for role, n := range wantRoles {
			if roleCounts[role] != n {
				t.Fatalf("org_member roles = %v, want %v", roleCounts, wantRoles)
			}
		}

		var currentBaseline, reqTitle, reqOwner, reqState string
		if err := pool.QueryRow(ctx, `SELECT current_baseline::text, title, owner::text, state FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, req1ID).Scan(&currentBaseline, &reqTitle, &reqOwner, &reqState); err != nil {
			t.Fatalf("read requirement 1: %v", err)
		}
		if currentBaseline != baseline2ID || reqTitle != "Synthetic authorized requirement one" || reqOwner != ids.User1 || reqState != "draft" {
			t.Fatalf("requirement 1 mismatch: baseline=%s title=%q owner=%s state=%s", currentBaseline, reqTitle, reqOwner, reqState)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid AND id::text = ANY($2::text[])`, []string{req1ID, req2ID, ObjectID(ids.TenantID, testSource, KindRequirement, "legacy-req-3"), ObjectID(ids.TenantID, testSource, KindRequirement, "legacy-req-4")}); n != 2 {
			t.Fatalf("unauthorized/excluded requirements must not be imported, got %d among expected 2", n)
		}

		var filename, contentType, sha string
		var size int64
		var content []byte
		if err := pool.QueryRow(ctx, `SELECT filename, content_type, size_bytes, sha256, content FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, fileID).Scan(&filename, &contentType, &size, &sha, &content); err != nil {
			t.Fatalf("read attachment: %v", err)
		}
		wantContent := []byte("Synthetic legacy requirement attachment.\n")
		wantSum := sha256.Sum256(wantContent)
		if filename != "legacy-spec.txt" || contentType != "text/plain" || int(size) != len(wantContent) || sha != hex.EncodeToString(wantSum[:]) || string(content) != string(wantContent) {
			t.Fatalf("attachment mismatch: filename=%q type=%q size=%d sha=%s content=%q", filename, contentType, size, sha, content)
		}

		var relSrc, relDst, relKind string
		if err := pool.QueryRow(ctx, `SELECT src_id::text, dst_id::text, kind FROM collab.relation WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, edgeID).Scan(&relSrc, &relDst, &relKind); err != nil {
			t.Fatalf("read relation: %v", err)
		}
		if relSrc != req1ID || relDst != req2ID || relKind != "depends_on" {
			t.Fatalf("relation mismatch: src=%s dst=%s kind=%s", relSrc, relDst, relKind)
		}

		var changeReq, changeFrom, changeTo, changeState string
		if err := pool.QueryRow(ctx, `SELECT requirement_id::text, from_id::text, to_id::text, state FROM collab.change_req WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, changeID).Scan(&changeReq, &changeFrom, &changeTo, &changeState); err != nil {
			t.Fatalf("read change: %v", err)
		}
		if changeReq != req1ID || changeFrom != ObjectID(ids.TenantID, testSource, KindBaseline, "legacy-baseline-1") || changeTo != baseline2ID || changeState != "confirmed" {
			t.Fatalf("change mismatch: req=%s from=%s to=%s state=%s", changeReq, changeFrom, changeTo, changeState)
		}

		var mappedNewID string
		if err := pool.QueryRow(ctx, `SELECT new_id::text FROM collab.import_map WHERE tenant_id = $1::uuid AND source = $2 AND old_id = 'requirement:legacy-req-1'`, ids.TenantID, testSource).Scan(&mappedNewID); err != nil {
			t.Fatalf("read import_map: %v", err)
		}
		if mappedNewID != req1ID {
			t.Fatalf("import_map requirement mapping = %s, want %s", mappedNewID, req1ID)
		}
		var noteMappedParent, noteMappedAuthor string
		if err := pool.QueryRow(ctx, `SELECT requirement_id::text, created_by::text FROM collab.note WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, noteID).Scan(&noteMappedParent, &noteMappedAuthor); err != nil {
			t.Fatalf("read note: %v", err)
		}
		if noteMappedParent != req1ID || noteMappedAuthor != ids.User1 {
			t.Fatalf("note mismatch: parent=%s author=%s", noteMappedParent, noteMappedAuthor)
		}

		// Verify trace event, audit record and stored projection state.
		var eventType, eventStream string
		var eventPayload []byte
		if err := pool.QueryRow(ctx, `SELECT type, stream, payload FROM collab.event WHERE tenant_id = $1::uuid AND type = $2`, ids.TenantID, EventTypeApplied).Scan(&eventType, &eventStream, &eventPayload); err != nil {
			t.Fatalf("read applied event: %v", err)
		}
		var eventPayloadMap map[string]any
		if err := json.Unmarshal(eventPayload, &eventPayloadMap); err != nil {
			t.Fatalf("decode event payload: %v", err)
		}
		if eventStream != "collab_import_run:"+runID || eventPayloadMap["status"] != StatusApplied || eventPayloadMap["build_sha"] != "t17-test-build-sha" || eventPayloadMap["checks_passed"] != true {
			t.Fatalf("applied event mismatch: stream=%s payload=%s", eventStream, eventPayload)
		}
		var auditResult, auditAction, auditReason string
		if err := pool.QueryRow(ctx, `SELECT result, action, COALESCE(reason_code, '') FROM audit_event WHERE tenant_id = $1::uuid AND target_id = $2::uuid`, ids.TenantID, runID).Scan(&auditResult, &auditAction, &auditReason); err != nil {
			t.Fatalf("read apply audit: %v", err)
		}
		if auditResult != "success" || auditAction != EventTypeApplied || auditReason != "" {
			t.Fatalf("apply audit mismatch: result=%s action=%s reason=%s", auditResult, auditAction, auditReason)
		}
		stored, cutover, err := svc.LoadState(ctx, ids.TenantID, testSource, testBatch)
		if err != nil || stored == nil || stored.Status != StatusApplied || cutover.State != CutoverOldRead || cutover.ReadPath != "old" {
			t.Fatalf("stored state mismatch: rep=%v cutover=%+v err=%v", stored, cutover, err)
		}

		// Re-run the same batch: zero new rows, rerun_zero_new passes.
		clock.advance(time.Minute)
		rerun := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !rerun.Checks.Passed || !rerun.Checks.RerunZeroNew {
			t.Fatalf("rerun checks failed: %+v blocking=%v", rerun.Checks, rerun.BlockingIssues)
		}
		if rerun.Totals.Created != 0 || rerun.Totals.Existing != 15 || rerun.Totals.Success != 15 {
			t.Fatalf("rerun totals mismatch: %+v", rerun.Totals)
		}
		if !rerun.Rerun.PriorRunFound || rerun.Rerun.Created != 0 || rerun.Rerun.NewOnRerun != 0 || !rerun.Rerun.Passed || rerun.Rerun.Existing != 15 {
			t.Fatalf("rerun report mismatch: %+v", rerun.Rerun)
		}
		if rerun.Authorization.Diff != 0 || rerun.Orphans.Count != 0 || rerun.SampleDownload.Checked != 1 || rerun.SampleDownload.Passed != 1 {
			t.Fatalf("rerun reconciliation mismatch: auth=%+v orphans=%+v download=%+v", rerun.Authorization, rerun.Orphans, rerun.SampleDownload)
		}
		afterRerun := snapshotTenant(t, pool, ids.TenantID)
		wantAfterRerun := afterApply
		wantAfterRerun.Event = 2
		wantAfterRerun.Audit = 2
		assertSnapshot(t, "after rerun", afterRerun, wantAfterRerun)

		// Read-only reconcile: no new rows, still passes with DB consistency.
		clock.advance(time.Minute)
		reconcile := wantStatus(t, StatusReconciled, func() (*Report, error) { return svc.Reconcile(ctx, in) })
		if !reconcile.Checks.Passed || !reconcile.Checks.DBConsistent || reconcile.Totals.Created != 0 || reconcile.Totals.Existing != 15 {
			t.Fatalf("reconcile report mismatch: checks=%+v totals=%+v", reconcile.Checks, reconcile.Totals)
		}
		if !reconcile.Rerun.PriorRunFound || reconcile.Rerun.NewOnRerun != 0 || !reconcile.Rerun.Passed {
			t.Fatalf("reconcile rerun mismatch: %+v", reconcile.Rerun)
		}
		if reconcile.SampleDownload.Checked != 1 || reconcile.SampleDownload.Passed != 1 || reconcile.SampleDownload.Failed != 0 || reconcile.Authorization.Diff != 0 || reconcile.Orphans.Count != 0 {
			t.Fatalf("reconcile verification mismatch: download=%+v auth=%+v orphans=%+v", reconcile.SampleDownload, reconcile.Authorization, reconcile.Orphans)
		}
		afterReconcile := snapshotTenant(t, pool, ids.TenantID)
		wantAfterReconcile := wantAfterRerun
		wantAfterReconcile.Event = 3
		wantAfterReconcile.Audit = 3
		assertSnapshot(t, "after reconcile", afterReconcile, wantAfterReconcile)

		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = $2`, EventTypeReconciled); n != 1 {
			t.Fatalf("reconciled event count = %d", n)
		}
	})

	t.Run("quarantine grants nothing and extra grant is detected", func(t *testing.T) {
		// Seeded quarantine issues: unknown roles and SVG file.
		ids := newFixtureIDs("it-quarantine")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		addSeededIssues(sample, manifest)
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("seeded input invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if apply.Checks.Passed || apply.Checks.QuarantineZero {
			t.Fatalf("quarantined batch must not pass checks: %+v", apply.Checks)
		}
		if !apply.Checks.SourceAccounting || !apply.Checks.AuthorizedSet || !apply.Checks.NoPrivilegeEscalation || !apply.Checks.OrphanZero || !apply.Checks.SampleDownload {
			t.Fatalf("non-quarantine checks should still pass: %+v", apply.Checks)
		}
		if len(apply.Quarantined) != 3 {
			t.Fatalf("quarantined = %+v, want 3", apply.Quarantined)
		}
		for _, expected := range []struct {
			kind, oldID, reason string
		}{
			{KindMember, "legacy-member-unknown", QuarantineRoleUnmapped},
			{KindBinding, "legacy-binding-unknown", QuarantineRoleUnmapped},
			{KindFile, "legacy-file-svg", QuarantineFileRejected},
		} {
			item := findQuarantine(apply, expected.kind, expected.oldID)
			if item == nil || item.Reason != expected.reason {
				t.Fatalf("quarantine %s:%s = %+v, want reason %s", expected.kind, expected.oldID, item, expected.reason)
			}
		}
		if apply.Totals.SourceTotal != 20 || apply.Totals.AuthorizedTotal != 18 || apply.Totals.Success != 15 || apply.Totals.Quarantined != 3 || apply.Totals.UnauthorizedSkipped != 1 || apply.Totals.Excluded != 1 {
			t.Fatalf("quarantine totals mismatch: %+v", apply.Totals)
		}
		if apply.Authorization.ExpectedGrants != 5 || apply.Authorization.ActualGrants != 5 || apply.Authorization.Diff != 0 {
			t.Fatalf("unknown roles must not grant: %+v", apply.Authorization)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.org_member WHERE tenant_id = $1::uuid`); n != 4 {
			t.Fatalf("org_member rows = %d, want 4", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.binding WHERE tenant_id = $1::uuid`); n != 1 {
			t.Fatalf("binding rows = %d, want 1", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`); n != 1 {
			t.Fatalf("attachment rows = %d, want 1", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.org_member WHERE tenant_id = $1::uuid AND role = 'legacy_mystery'`); n != 0 {
			t.Fatalf("unknown legacy role must never be granted, found %d", n)
		}

		clock.advance(time.Minute)
		reconcile := wantStatus(t, StatusReconcileFailed, func() (*Report, error) { return svc.Reconcile(ctx, in) })
		if reconcile.Checks.QuarantineZero || !strings.Contains(strings.Join(reconcile.BlockingIssues, "; "), "quarantine_zero") {
			t.Fatalf("reconcile must flag unresolved quarantine: checks=%+v blocking=%v", reconcile.Checks, reconcile.BlockingIssues)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'failure' AND reason_code = 'reconcile_checks_failed'`, EventTypeReconciled); n != 1 {
			t.Fatalf("failed reconcile audit count = %d", n)
		}

		// Clean fixture, then inject an out-of-band grant and verify reconcile catches it.
		ids2 := newFixtureIDs("it-escalation")
		seedImportFixture(t, pool, ids2)
		in2 := newTestInputs(t, ids2, nil, nil)
		clock2 := &testClock{t: time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)}
		svc2 := newImportService(pool, clock2, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc2.Apply(ctx, in2) })

		clock2.advance(time.Minute)
		teamID := ObjectID(ids2.TenantID, testSource, KindTeam, "legacy-team-1")
		extraID := uuid.NewString()
		if _, err := pool.Exec(ctx, `
			INSERT INTO collab.org_member (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, created_at, updated_at, org_id, user_id, role, rank, is_primary
			) VALUES ($1::uuid, $2::uuid, 'tenant', NULL, NULL, $2::uuid, 1,
				$3::uuid, $3::uuid, $4, $4, $5::uuid, $6::uuid, 'developer', 9, false)
		`, extraID, ids2.TenantID, ids2.OperatorID, clock2.t, teamID, ids2.User4); err != nil {
			t.Fatalf("inject extra grant: %v", err)
		}
		reconcile2 := wantStatus(t, StatusReconcileFailed, func() (*Report, error) { return svc2.Reconcile(ctx, in2) })
		if reconcile2.Checks.NoPrivilegeEscalation || reconcile2.Checks.Passed {
			t.Fatalf("extra grant must fail no_privilege_escalation: %+v", reconcile2.Checks)
		}
		wantExtra := "member:" + teamID + ":" + ids2.TenantID + ":developer:" + ids2.User4
		if len(reconcile2.Authorization.Extra) != 1 || reconcile2.Authorization.Extra[0] != wantExtra || reconcile2.Authorization.Diff != 1 {
			t.Fatalf("authorization extra mismatch: %+v want %q", reconcile2.Authorization, wantExtra)
		}
		if len(reconcile2.Authorization.Missing) != 0 || reconcile2.Authorization.ActualGrants != 6 || reconcile2.Authorization.ExpectedGrants != 5 {
			t.Fatalf("authorization diff details mismatch: %+v", reconcile2.Authorization)
		}
		if !strings.Contains(strings.Join(reconcile2.BlockingIssues, "; "), "no_privilege_escalation") {
			t.Fatalf("blocking issues missing no_privilege_escalation: %v", reconcile2.BlockingIssues)
		}
	})

	t.Run("ambiguous mapping quarantines until administrator resolution", func(t *testing.T) {
		// Unresolved duplicate project mapping: requirements and dependants quarantine.
		ids := newFixtureIDs("it-ambiguous")
		seedImportFixture(t, pool, ids)
		in := newTestInputs(t, ids, nil, func(m *AuthorizationManifest) {
			m.Target.Projects = append(m.Target.Projects, ProjectMapping{OldID: testProjectOldID, WorkspaceOldID: testWorkspaceOldID, ProjectID: ids.Project2ID})
		})
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if apply.Checks.Passed || apply.Checks.QuarantineZero {
			t.Fatalf("ambiguous mapping should quarantine: %+v", apply.Checks)
		}
		for _, oldID := range []string{"legacy-req-1", "legacy-req-2"} {
			item := findQuarantine(apply, KindRequirement, oldID)
			if item == nil || item.Reason != QuarantineScopeAmbiguous {
				t.Fatalf("requirement %s quarantine = %+v, want scope_ambiguous", oldID, item)
			}
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`); n != 0 {
			t.Fatalf("ambiguous requirements must not be imported, found %d", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.note WHERE tenant_id = $1::uuid`); n != 0 {
			t.Fatalf("children of ambiguous requirements must not be imported, found %d", n)
		}

		// Same duplicate mapping plus administrator resolution mapping to Project One.
		ids2 := newFixtureIDs("it-resolved")
		seedImportFixture(t, pool, ids2)
		in2 := newTestInputs(t, ids2, nil, func(m *AuthorizationManifest) {
			m.Target.Projects = append(m.Target.Projects, ProjectMapping{OldID: testProjectOldID, WorkspaceOldID: testWorkspaceOldID, ProjectID: ids2.Project2ID})
			m.Resolutions = append(m.Resolutions, Resolution{Kind: "project", OldID: testProjectOldID, Action: "map", ProjectID: ids2.ProjectID})
		})
		clock2 := &testClock{t: time.Date(2026, 12, 27, 15, 10, 0, 0, time.UTC)}
		svc2 := newImportService(pool, clock2, passingConflicts())
		apply2 := wantStatus(t, StatusApplied, func() (*Report, error) { return svc2.Apply(ctx, in2) })
		if !apply2.Checks.Passed || len(apply2.Quarantined) != 0 {
			t.Fatalf("resolved mapping should pass: checks=%+v quarantined=%+v", apply2.Checks, apply2.Quarantined)
		}
		req1ID := ObjectID(ids2.TenantID, testSource, KindRequirement, "legacy-req-1")
		var projectID, workspaceID string
		if err := pool.QueryRow(ctx, `SELECT project_id::text, workspace_id::text FROM collab.requirement WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids2.TenantID, req1ID).Scan(&projectID, &workspaceID); err != nil {
			t.Fatalf("read resolved requirement scope: %v", err)
		}
		if projectID != ids2.ProjectID || workspaceID != ids2.WorkspaceID {
			t.Fatalf("resolved requirement scope project=%s workspace=%s, want %s/%s", projectID, workspaceID, ids2.ProjectID, ids2.WorkspaceID)
		}
	})

	t.Run("binding without scope_ref inherits workspace and project team scope", func(t *testing.T) {
		ids := newFixtureIDs("it-binding-scope")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		sample.Teams = append(sample.Teams,
			SourceTeam{
				OldID:    "legacy-team-ws",
				Name:     "Legacy Workspace Team",
				ScopeRef: &SourceScopeRef{Kind: "workspace", WorkspaceOldID: testWorkspaceOldID},
				Members: []SourceMember{
					{OldID: "legacy-member-ws", UserRef: "legacy-user-1", LegacyRole: "legacy_dev", Rank: 1, Primary: true},
				},
				Bindings: []SourceBinding{
					{OldID: "legacy-binding-ws", LegacyRole: "legacy_tech", Mode: "all"},
				},
			},
			SourceTeam{
				OldID:    "legacy-team-proj",
				Name:     "Legacy Project Team",
				ScopeRef: &SourceScopeRef{Kind: "project", ProjectOldID: testProjectOldID},
				Members: []SourceMember{
					{OldID: "legacy-member-proj", UserRef: "legacy-user-2", LegacyRole: "legacy_dev", Rank: 1, Primary: true},
				},
				Bindings: []SourceBinding{
					{OldID: "legacy-binding-proj", LegacyRole: "legacy_dev", Mode: "all"},
				},
			},
		)
		manifest.Authorized = append(manifest.Authorized,
			ObjectRef{Kind: KindTeam, OldID: "legacy-team-ws"},
			ObjectRef{Kind: KindMember, OldID: "legacy-member-ws"},
			ObjectRef{Kind: KindBinding, OldID: "legacy-binding-ws"},
			ObjectRef{Kind: KindTeam, OldID: "legacy-team-proj"},
			ObjectRef{Kind: KindMember, OldID: "legacy-member-proj"},
			ObjectRef{Kind: KindBinding, OldID: "legacy-binding-proj"},
		)
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("scope fixture invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 30, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !apply.Checks.Passed || !apply.Checks.AuthorizedSet || !apply.Checks.NoPrivilegeEscalation {
			t.Fatalf("scoped binding import must pass authorization checks: checks=%+v auth=%+v", apply.Checks, apply.Authorization)
		}
		if apply.Authorization.ExpectedGrants != 9 || apply.Authorization.ActualGrants != 9 || apply.Authorization.Diff != 0 {
			t.Fatalf("scoped binding authorization mismatch: %+v", apply.Authorization)
		}
		type scopeRow struct {
			kind, workspaceID, projectID, scopeKey string
		}
		readScope := func(table, kind, oldID string) scopeRow {
			t.Helper()
			id := ObjectID(ids.TenantID, testSource, kind, oldID)
			var row scopeRow
			query := fmt.Sprintf(`
				SELECT scope_kind, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), scope_key::text
				  FROM collab.%s
				 WHERE tenant_id = $1::uuid AND id = $2::uuid
			`, table)
			if err := pool.QueryRow(ctx, query, ids.TenantID, id).Scan(&row.kind, &row.workspaceID, &row.projectID, &row.scopeKey); err != nil {
				t.Fatalf("read %s %s scope: %v", table, oldID, err)
			}
			return row
		}
		wsBinding := readScope("binding", KindBinding, "legacy-binding-ws")
		if wsBinding.kind != "workspace" || wsBinding.workspaceID != ids.WorkspaceID || wsBinding.projectID != "" || wsBinding.scopeKey != ids.WorkspaceID {
			t.Fatalf("workspace team binding scope widened or mismatched: %+v", wsBinding)
		}
		projBinding := readScope("binding", KindBinding, "legacy-binding-proj")
		if projBinding.kind != "project" || projBinding.workspaceID != ids.WorkspaceID || projBinding.projectID != ids.ProjectID || projBinding.scopeKey != ids.ProjectID {
			t.Fatalf("project team binding scope widened or mismatched: %+v", projBinding)
		}
		wsMember := readScope("org_member", KindMember, "legacy-member-ws")
		if wsMember.kind != "workspace" || wsMember.workspaceID != ids.WorkspaceID || wsMember.scopeKey != ids.WorkspaceID {
			t.Fatalf("workspace team member scope mismatch: %+v", wsMember)
		}
		projMember := readScope("org_member", KindMember, "legacy-member-proj")
		if projMember.kind != "project" || projMember.workspaceID != ids.WorkspaceID || projMember.projectID != ids.ProjectID || projMember.scopeKey != ids.ProjectID {
			t.Fatalf("project team member scope mismatch: %+v", projMember)
		}
		wsOrgID := ObjectID(ids.TenantID, testSource, KindTeam, "legacy-team-ws")
		projOrgID := ObjectID(ids.TenantID, testSource, KindTeam, "legacy-team-proj")
		if n := countTenantSQL(t, pool, ids.TenantID, `
			SELECT count(*) FROM collab.binding
			 WHERE tenant_id = $1::uuid AND scope_kind = 'tenant' AND org_id::text = ANY($2::text[])
		`, []string{wsOrgID, projOrgID}); n != 0 {
			t.Fatalf("scoped bindings must not widen to tenant scope, found %d", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `
			SELECT count(*) FROM collab.org_member
			 WHERE tenant_id = $1::uuid AND scope_kind = 'tenant' AND org_id::text = ANY($2::text[])
		`, []string{wsOrgID, projOrgID}); n != 0 {
			t.Fatalf("scoped members must not widen to tenant scope, found %d", n)
		}

		clock.advance(time.Minute)
		rerun := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !rerun.Checks.Passed || !rerun.Checks.RerunZeroNew || rerun.Totals.Created != 0 {
			t.Fatalf("scoped binding rerun mismatch: checks=%+v totals=%+v", rerun.Checks, rerun.Totals)
		}
		clock.advance(time.Minute)
		reconcile := wantStatus(t, StatusReconciled, func() (*Report, error) { return svc.Reconcile(ctx, in) })
		if !reconcile.Checks.Passed || reconcile.Authorization.Diff != 0 || reconcile.Authorization.ExpectedGrants != 9 || reconcile.Authorization.ActualGrants != 9 {
			t.Fatalf("scoped binding reconcile mismatch: checks=%+v auth=%+v", reconcile.Checks, reconcile.Authorization)
		}
	})

	t.Run("disguised SVG content is rejected regardless of declared type", func(t *testing.T) {
		ids := newFixtureIDs("it-svg-disguise")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		svgText := `<?xml version="1.0" encoding="UTF-16"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
		disguised := []SourceFile{
			{
				OldID:          "legacy-file-octet-dat",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram.dat",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)),
			},
			{
				OldID:          "legacy-file-octet-xml",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram.xml",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0"?><svg xmlns="http://www.w3.org/2000/svg"></svg>`)),
			},
			{
				OldID:          "legacy-file-octet-prefixed",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-vector.bin",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString([]byte(`<?xml version="1.0"?><svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:script>alert(1)</svg:script></svg:svg>`)),
			},
			{
				OldID:          "legacy-file-declared-param",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-icon.txt",
				ContentType:    "image/svg+xml; charset=utf-8",
				ContentBase64:  base64.StdEncoding.EncodeToString([]byte("not really svg")),
			},
			{
				OldID:          "legacy-file-utf16le-octet",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram-utf16.bin",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString(encodeUTF16(svgText, binary.LittleEndian, true)),
			},
			{
				OldID:          "legacy-file-utf16be-text",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram-utf16be.txt",
				ContentType:    "text/plain",
				ContentBase64:  base64.StdEncoding.EncodeToString(encodeUTF16(svgText, binary.BigEndian, true)),
			},
			{
				OldID:          "legacy-file-utf16le-text-nobom",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram-utf16le.txt",
				ContentType:    "text/plain",
				ContentBase64:  base64.StdEncoding.EncodeToString(encodeUTF16(svgText, binary.LittleEndian, false)),
			},
			{
				OldID:          "legacy-file-utf32le-octet",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram-utf32.bin",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString(encodeUTF32(svgText, binary.LittleEndian, true)),
			},
			{
				OldID:          "legacy-file-utf32be-octet",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-diagram-utf32be.dat",
				ContentType:    "application/octet-stream",
				ContentBase64:  base64.StdEncoding.EncodeToString(encodeUTF32(svgText, binary.BigEndian, true)),
			},
		}
		sample.Files = append(sample.Files, disguised...)
		for _, f := range disguised {
			manifest.Authorized = append(manifest.Authorized, ObjectRef{Kind: KindFile, OldID: f.OldID})
		}
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("disguised svg fixture invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 40, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if apply.Checks.Passed || apply.Checks.QuarantineZero {
			t.Fatalf("disguised SVG files must not pass checks: %+v", apply.Checks)
		}
		if apply.Totals.Quarantined != len(disguised) {
			t.Fatalf("disguised SVG quarantined = %d, want %d (%+v)", apply.Totals.Quarantined, len(disguised), apply.Quarantined)
		}
		for _, f := range disguised {
			item := findQuarantine(apply, KindFile, f.OldID)
			if item == nil || item.Reason != QuarantineFileRejected {
				t.Fatalf("file %s quarantine = %+v, want file_rejected", f.OldID, item)
			}
			fileID := ObjectID(ids.TenantID, testSource, KindFile, f.OldID)
			if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, fileID); n != 0 {
				t.Fatalf("disguised SVG %s must not be written to collab.attachment", f.OldID)
			}
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`); n != 1 {
			t.Fatalf("attachment rows = %d, want only the authorized plain-text file", n)
		}
	})

	t.Run("long-prefix Unicode SVG content is rejected regardless of declared type", func(t *testing.T) {
		ids := newFixtureIDs("it-svg-long-prefix")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		encoders := []struct {
			name   string
			encode func(string, bool) []byte
		}{
			{"utf16le", func(s string, bom bool) []byte { return encodeUTF16(s, binary.LittleEndian, bom) }},
			{"utf16be", func(s string, bom bool) []byte { return encodeUTF16(s, binary.BigEndian, bom) }},
			{"utf32le", func(s string, bom bool) []byte { return encodeUTF32(s, binary.LittleEndian, bom) }},
			{"utf32be", func(s string, bom bool) []byte { return encodeUTF32(s, binary.BigEndian, bom) }},
		}
		prefixes := []struct {
			name string
			text string
		}{
			{"long-comment", `<?xml version="1.0" encoding="UTF-16"?><!--` + strings.Repeat("A", 5000) + `--><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
			{"long-whitespace", `<?xml version="1.0" encoding="UTF-16"?>` + strings.Repeat(" \n", 3000) + `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		}
		mimes := []struct {
			name  string
			value string
		}{
			{"octet", "application/octet-stream"},
			{"text", "text/plain"},
		}
		var disguised []SourceFile
		for _, enc := range encoders {
			for _, bom := range []bool{false, true} {
				bomLabel := "nobom"
				if bom {
					bomLabel = "bom"
				}
				for _, prefix := range prefixes {
					for _, mime := range mimes {
						oldID := fmt.Sprintf("legacy-long-svg-%s-%s-%s-%s", enc.name, bomLabel, prefix.name, mime.name)
						data := enc.encode(prefix.text, bom)
						if len(data) <= 8192 {
							t.Fatalf("%s fixture must exceed the old 8192-byte window, got %d", oldID, len(data))
						}
						disguised = append(disguised, SourceFile{
							OldID:          oldID,
							RequirementRef: "legacy-req-1",
							Filename:       oldID + ".bin",
							ContentType:    mime.value,
							ContentBase64:  base64.StdEncoding.EncodeToString(data),
						})
					}
				}
			}
		}
		sample.Files = append(sample.Files, disguised...)
		for _, f := range disguised {
			manifest.Authorized = append(manifest.Authorized, ObjectRef{Kind: KindFile, OldID: f.OldID})
		}
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("long-prefix SVG fixture invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 50, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if apply.Checks.Passed || apply.Checks.QuarantineZero {
			t.Fatalf("long-prefix SVG files must not pass checks: %+v", apply.Checks)
		}
		if apply.Totals.Quarantined != len(disguised) {
			t.Fatalf("long-prefix SVG quarantined = %d, want %d", apply.Totals.Quarantined, len(disguised))
		}
		for _, f := range disguised {
			item := findQuarantine(apply, KindFile, f.OldID)
			if item == nil || item.Reason != QuarantineFileRejected || item.Field != "content" {
				t.Fatalf("file %s quarantine = %+v, want file_rejected content", f.OldID, item)
			}
			fileID := ObjectID(ids.TenantID, testSource, KindFile, f.OldID)
			if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, fileID); n != 0 {
				t.Fatalf("long-prefix SVG %s must not be written to collab.attachment", f.OldID)
			}
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`); n != 1 {
			t.Fatalf("attachment rows = %d, want only the authorized plain-text file", n)
		}
	})

	t.Run("Unicode plain text attachments import for octet-stream and text/plain", func(t *testing.T) {
		ids := newFixtureIDs("it-unicode-text")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		text := "普通文本 sample 123\n"
		encoders := []struct {
			name   string
			encode func(string, bool) []byte
		}{
			{"utf16le", func(s string, bom bool) []byte { return encodeUTF16(s, binary.LittleEndian, bom) }},
			{"utf16be", func(s string, bom bool) []byte { return encodeUTF16(s, binary.BigEndian, bom) }},
			{"utf32le", func(s string, bom bool) []byte { return encodeUTF32(s, binary.LittleEndian, bom) }},
			{"utf32be", func(s string, bom bool) []byte { return encodeUTF32(s, binary.BigEndian, bom) }},
		}
		mimes := []struct {
			name  string
			value string
		}{
			{"octet", "application/octet-stream"},
			{"text", "text/plain"},
		}
		var files []SourceFile
		expected := make(map[string]struct {
			contentType string
			content     []byte
		})
		for _, enc := range encoders {
			for _, bom := range []bool{false, true} {
				bomLabel := "nobom"
				if bom {
					bomLabel = "bom"
				}
				for _, mime := range mimes {
					oldID := fmt.Sprintf("legacy-unicode-text-%s-%s-%s", enc.name, bomLabel, mime.name)
					data := enc.encode(text, bom)
					files = append(files, SourceFile{
						OldID:          oldID,
						RequirementRef: "legacy-req-1",
						Filename:       oldID + ".bin",
						ContentType:    mime.value,
						ContentBase64:  base64.StdEncoding.EncodeToString(data),
					})
					expected[oldID] = struct {
						contentType string
						content     []byte
					}{contentType: mime.value, content: data}
				}
			}
		}
		sample.Files = append(sample.Files, files...)
		for _, f := range files {
			manifest.Authorized = append(manifest.Authorized, ObjectRef{Kind: KindFile, OldID: f.OldID})
		}
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("Unicode text fixture invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 55, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !apply.Checks.Passed || !apply.Checks.QuarantineZero {
			t.Fatalf("Unicode text imports must pass checks: checks=%+v quarantined=%+v", apply.Checks, apply.Quarantined)
		}
		if apply.Totals.Quarantined != 0 {
			t.Fatalf("Unicode text quarantined = %d, want 0 (%+v)", apply.Totals.Quarantined, apply.Quarantined)
		}
		if apply.Totals.Created != 15+len(files) {
			t.Fatalf("Unicode text created = %d, want %d", apply.Totals.Created, 15+len(files))
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`); n != 1+len(files) {
			t.Fatalf("attachment rows = %d, want %d", n, 1+len(files))
		}
		for _, f := range files {
			fileID := ObjectID(ids.TenantID, testSource, KindFile, f.OldID)
			var filename, contentType string
			var content []byte
			if err := pool.QueryRow(ctx, `SELECT filename, content_type, content FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, ids.TenantID, fileID).Scan(&filename, &contentType, &content); err != nil {
				t.Fatalf("read Unicode text attachment %s: %v", f.OldID, err)
			}
			want := expected[f.OldID]
			if filename != f.Filename || contentType != want.contentType || string(content) != string(want.content) {
				t.Fatalf("Unicode text attachment %s mismatch: filename=%q contentType=%q bytes=%d", f.OldID, filename, contentType, len(content))
			}
		}
	})

	t.Run("binary content declared as text remains rejected", func(t *testing.T) {
		ids := newFixtureIDs("it-binary-mismatch")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		pngBytes := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
		binaryBytes := []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}
		extra := []SourceFile{
			{
				OldID:          "legacy-file-png-as-text",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-image-as-text.bin",
				ContentType:    "text/plain",
				ContentBase64:  base64.StdEncoding.EncodeToString(pngBytes),
			},
			{
				OldID:          "legacy-file-binary-as-text",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-binary-as-text.bin",
				ContentType:    "text/plain",
				ContentBase64:  base64.StdEncoding.EncodeToString(binaryBytes),
			},
			{
				OldID:          "legacy-file-png-ok",
				RequirementRef: "legacy-req-1",
				Filename:       "legacy-image.png",
				ContentType:    "image/png",
				ContentBase64:  base64.StdEncoding.EncodeToString(pngBytes),
			},
		}
		sample.Files = append(sample.Files, extra...)
		for _, f := range extra {
			manifest.Authorized = append(manifest.Authorized, ObjectRef{Kind: KindFile, OldID: f.OldID})
		}
		in := marshalInputs(t, sample, manifest)
		if in.Paused || len(in.Blocking) > 0 {
			t.Fatalf("binary mismatch fixture invalid: paused=%v blocking=%v", in.Paused, in.Blocking)
		}
		clock := &testClock{t: time.Date(2026, 12, 27, 15, 58, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		apply := wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		if apply.Checks.Passed || apply.Checks.QuarantineZero {
			t.Fatalf("binary mismatches must not pass checks: %+v", apply.Checks)
		}
		if apply.Totals.Quarantined != 2 {
			t.Fatalf("binary mismatch quarantined = %d, want 2 (%+v)", apply.Totals.Quarantined, apply.Quarantined)
		}
		for _, oldID := range []string{"legacy-file-png-as-text", "legacy-file-binary-as-text"} {
			item := findQuarantine(apply, KindFile, oldID)
			if item == nil || item.Reason != QuarantineFileRejected || item.Field != "content_type" {
				t.Fatalf("file %s quarantine = %+v, want file_rejected content_type", oldID, item)
			}
			fileID := ObjectID(ids.TenantID, testSource, KindFile, oldID)
			if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, fileID); n != 0 {
				t.Fatalf("mismatched binary %s must not be written to collab.attachment", oldID)
			}
		}
		okID := ObjectID(ids.TenantID, testSource, KindFile, "legacy-file-png-ok")
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid AND id = $2::uuid`, okID); n != 1 {
			t.Fatalf("matching png attachment count = %d, want 1", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.attachment WHERE tenant_id = $1::uuid`); n != 2 {
			t.Fatalf("attachment rows = %d, want baseline plus matching png", n)
		}
	})

	t.Run("cutover close writes and switch to new read path", func(t *testing.T) {
		ids := newFixtureIDs("it-cutover")
		seedImportFixture(t, pool, ids)
		in := newTestInputs(t, ids, nil, nil)
		clock := &testClock{t: time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		afterApply := snapshotTenant(t, pool, ids.TenantID)

		// Switch before closing writes is refused.
		refused := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Cutover(ctx, in, false, true) })
		if !strings.Contains(strings.Join(refused.BlockingIssues, "; "), "close writes before switching") {
			t.Fatalf("switch-before-close issue missing: %v", refused.BlockingIssues)
		}

		clock.advance(time.Minute)
		closed := wantStatus(t, StatusWritesClosed, func() (*Report, error) { return svc.Cutover(ctx, in, true, false) })
		if closed.Cutover.State != StatusWritesClosed || !closed.Cutover.WritesClosed || closed.Cutover.QueueFrozen || closed.Cutover.ReadPath != "old" {
			t.Fatalf("close writes cutover mismatch: %+v", closed.Cutover)
		}
		afterClose := snapshotTenant(t, pool, ids.TenantID)
		wantAfterClose := afterApply
		wantAfterClose.Event = 2
		wantAfterClose.Audit = 2
		assertSnapshot(t, "after close writes", afterClose, wantAfterClose)

		// Idempotent close does not add events.
		closedAgain := wantStatus(t, StatusWritesClosed, func() (*Report, error) { return svc.Cutover(ctx, in, true, false) })
		if !closedAgain.Cutover.WritesClosed || closedAgain.Cutover.ReadPath != "old" {
			t.Fatalf("idempotent close mismatch: %+v", closedAgain.Cutover)
		}
		assertSnapshot(t, "after idempotent close", snapshotTenant(t, pool, ids.TenantID), afterClose)

		// Apply is refused while writes are closed.
		clock.advance(time.Minute)
		applyBlocked := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !strings.Contains(strings.Join(applyBlocked.BlockingIssues, "; "), "apply refused") {
			t.Fatalf("apply-while-closed issue missing: %v", applyBlocked.BlockingIssues)
		}
		assertSnapshot(t, "after blocked apply", snapshotTenant(t, pool, ids.TenantID), afterClose)

		// Incremental reconcile then switch.
		clock.advance(time.Minute)
		switched := wantStatus(t, StatusSwitched, func() (*Report, error) { return svc.Cutover(ctx, in, false, true) })
		if switched.Cutover.State != CutoverNewRead || switched.Cutover.WritesClosed || switched.Cutover.QueueFrozen || switched.Cutover.ReadPath != "new" {
			t.Fatalf("switch cutover mismatch: %+v", switched.Cutover)
		}
		if !switched.Checks.Passed || switched.Totals.Created != 0 || switched.Totals.Existing != 15 || switched.Rerun.NewOnRerun != 0 {
			t.Fatalf("switch report mismatch: checks=%+v totals=%+v rerun=%+v", switched.Checks, switched.Totals, switched.Rerun)
		}
		afterSwitch := snapshotTenant(t, pool, ids.TenantID)
		wantAfterSwitch := afterClose
		wantAfterSwitch.Event = 3
		wantAfterSwitch.Audit = 3
		assertSnapshot(t, "after switch", afterSwitch, wantAfterSwitch)

		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = $2 AND payload->>'status' = $3`, EventTypeCutover, StatusSwitched); n != 1 {
			t.Fatalf("switched event count = %d", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'success' AND reason_code = 'switched_new_read'`, EventTypeCutover); n != 1 {
			t.Fatalf("switched audit count = %d", n)
		}
		stored, cutover, err := svc.LoadState(ctx, ids.TenantID, testSource, testBatch)
		if err != nil || stored == nil || cutover.State != CutoverNewRead || cutover.ReadPath != "new" {
			t.Fatalf("stored cutover state mismatch: cutover=%+v err=%v", cutover, err)
		}

		// New read path refuses further apply, close-writes and switch.
		for _, call := range []struct {
			name string
			fn   func() (*Report, error)
		}{
			{"apply", func() (*Report, error) { return svc.Apply(ctx, in) }},
			{"close-writes", func() (*Report, error) { return svc.Cutover(ctx, in, true, false) }},
			{"switch", func() (*Report, error) { return svc.Cutover(ctx, in, false, true) }},
		} {
			got, err := call.fn()
			rep := mustStatus(t, got, err, StatusBlocked)
			if len(rep.BlockingIssues) == 0 {
				t.Fatalf("%s after switch must report blocking issue", call.name)
			}
		}
		assertSnapshot(t, "after refused new-read operations", snapshotTenant(t, pool, ids.TenantID), afterSwitch)

		// Rollback is refused while new read path is active.
		rollbackBlocked := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Rollback(ctx, in, RollbackOptions{IsolatedDB: true}) })
		if !strings.Contains(strings.Join(rollbackBlocked.BlockingIssues, "; "), "new read path is active") {
			t.Fatalf("rollback-on-new-read issue missing: %v", rollbackBlocked.BlockingIssues)
		}
		assertSnapshot(t, "after refused rollback", snapshotTenant(t, pool, ids.TenantID), afterSwitch)
	})

	t.Run("cutover failure falls back with writes closed queue frozen and data preserved", func(t *testing.T) {
		ids := newFixtureIDs("it-fallback")
		seedImportFixture(t, pool, ids)
		sample := baseSample()
		manifest := baseManifest(ids)
		addSeededIssues(sample, manifest)
		in := marshalInputs(t, sample, manifest)
		clock := &testClock{t: time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		clock.advance(time.Minute)
		wantStatus(t, StatusWritesClosed, func() (*Report, error) { return svc.Cutover(ctx, in, true, false) })
		beforeSwitch := snapshotTenant(t, pool, ids.TenantID)

		clock.advance(time.Minute)
		fallback := wantStatus(t, StatusFallbackOldRead, func() (*Report, error) { return svc.Cutover(ctx, in, false, true) })
		if fallback.Cutover.State != CutoverFallback || !fallback.Cutover.WritesClosed || !fallback.Cutover.QueueFrozen ||
			fallback.Cutover.ReadPath != "old" || !fallback.Cutover.NewWritesPreserved || !fallback.Cutover.ReplayRequired {
			t.Fatalf("fallback cutover mismatch: %+v", fallback.Cutover)
		}
		if fallback.Checks.Passed || !strings.Contains(strings.Join(fallback.BlockingIssues, "; "), "quarantine_zero") {
			t.Fatalf("fallback blocking issues mismatch: checks=%+v blocking=%v", fallback.Checks, fallback.BlockingIssues)
		}
		afterFallback := snapshotTenant(t, pool, ids.TenantID)
		wantAfterFallback := beforeSwitch
		wantAfterFallback.Event = 3
		wantAfterFallback.Audit = 3
		assertSnapshot(t, "after fallback switch", afterFallback, wantAfterFallback)
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = $2 AND payload->>'status' = $3`, EventTypeFallback, StatusFallbackOldRead); n != 1 {
			t.Fatalf("fallback event count = %d", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'failure' AND reason_code = 'cutover_checks_failed'`, EventTypeFallback); n != 1 {
			t.Fatalf("fallback audit count = %d", n)
		}
		if n := countTenantSQL(t, pool, ids.TenantID, `SELECT count(*) FROM collab.requirement WHERE tenant_id = $1::uuid`); n != 2 {
			t.Fatalf("existing imported requirements must be preserved, found %d", n)
		}
		// Writes remain closed after fallback.
		applyBlocked := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !strings.Contains(strings.Join(applyBlocked.BlockingIssues, "; "), "apply refused") {
			t.Fatalf("apply after fallback should be refused: %v", applyBlocked.BlockingIssues)
		}
		stored, cutover, err := svc.LoadState(ctx, ids.TenantID, testSource, testBatch)
		if err != nil || stored == nil || cutover.State != CutoverFallback || !cutover.QueueFrozen || cutover.ReadPath != "old" {
			t.Fatalf("stored fallback state mismatch: cutover=%+v err=%v", cutover, err)
		}

		// Forced fallback from a clean applied import also preserves writes and audit.
		ids2 := newFixtureIDs("it-forced-fallback")
		seedImportFixture(t, pool, ids2)
		in2 := newTestInputs(t, ids2, nil, nil)
		clock2 := &testClock{t: time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)}
		svc2 := newImportService(pool, clock2, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc2.Apply(ctx, in2) })
		beforeForced := snapshotTenant(t, pool, ids2.TenantID)
		clock2.advance(time.Minute)
		forced := wantStatus(t, StatusFallbackOldRead, func() (*Report, error) { return svc2.Fallback(ctx, in2) })
		if !forced.Cutover.WritesClosed || !forced.Cutover.QueueFrozen || forced.Cutover.ReadPath != "old" || !forced.Cutover.NewWritesPreserved || !forced.Cutover.ReplayRequired {
			t.Fatalf("forced fallback cutover mismatch: %+v", forced.Cutover)
		}
		afterForced := snapshotTenant(t, pool, ids2.TenantID)
		wantForced := beforeForced
		wantForced.Event = 2
		wantForced.Audit = 2
		assertSnapshot(t, "after forced fallback", afterForced, wantForced)
		if n := countTenantSQL(t, pool, ids2.TenantID, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'failure' AND reason_code = 'forced_fallback'`, EventTypeFallback); n != 1 {
			t.Fatalf("forced fallback audit count = %d", n)
		}
	})

	t.Run("rollback requires safety assertion and preserves upstream events and audit", func(t *testing.T) {
		// No safety assertion: refused before any delete.
		ids := newFixtureIDs("it-rollback-nosafety")
		seedImportFixture(t, pool, ids)
		in := newTestInputs(t, ids, nil, nil)
		clock := &testClock{t: time.Date(2026, 12, 27, 19, 0, 0, 0, time.UTC)}
		svc := newImportService(pool, clock, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc.Apply(ctx, in) })
		before := snapshotTenant(t, pool, ids.TenantID)
		refused := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Rollback(ctx, in, RollbackOptions{}) })
		if !strings.Contains(strings.Join(refused.BlockingIssues, "; "), "requires an isolated database") {
			t.Fatalf("rollback without safety assertion issue missing: %v", refused.BlockingIssues)
		}
		assertSnapshot(t, "after refused rollback without safety", snapshotTenant(t, pool, ids.TenantID), before)

		// New write after apply: rollback refused and everything preserved.
		ids2 := newFixtureIDs("it-rollback-newwrite")
		seedImportFixture(t, pool, ids2)
		in2 := newTestInputs(t, ids2, nil, nil)
		clock2 := &testClock{t: time.Date(2026, 12, 27, 19, 10, 0, 0, time.UTC)}
		svc2 := newImportService(pool, clock2, passingConflicts())
		wantStatus(t, StatusApplied, func() (*Report, error) { return svc2.Apply(ctx, in2) })
		before2 := snapshotTenant(t, pool, ids2.TenantID)
		clock2.advance(time.Minute)
		req1ID := ObjectID(ids2.TenantID, testSource, KindRequirement, "legacy-req-1")
		if _, err := pool.Exec(ctx, `
			INSERT INTO collab.note (
				id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
				created_by, updated_by, created_at, updated_at,
				requirement_id, kind, body, file_refs_json
			) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1,
				$5::uuid, $5::uuid, $6, $6, $7::uuid, 'comment', 'Synthetic post-import user write', '[]'::jsonb)
		`, uuid.NewString(), ids2.TenantID, ids2.WorkspaceID, ids2.ProjectID, ids2.OperatorID, clock2.t, req1ID); err != nil {
			t.Fatalf("insert post-import write: %v", err)
		}
		beforeRefusal := snapshotTenant(t, pool, ids2.TenantID)
		blocked := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc2.Rollback(ctx, in2, RollbackOptions{IsolatedDB: true}) })
		if !strings.Contains(strings.Join(blocked.BlockingIssues, "; "), "new write(s) after applied_at") {
			t.Fatalf("rollback with new writes issue missing: %v", blocked.BlockingIssues)
		}
		assertSnapshot(t, "after rollback refused for new writes", snapshotTenant(t, pool, ids2.TenantID), beforeRefusal)
		if before2.Note != 1 || beforeRefusal.Note != 2 {
			t.Fatalf("expected applied note 1 then post-import note 2, got %d/%d", before2.Note, beforeRefusal.Note)
		}
		if n := countTenantSQL(t, pool, ids2.TenantID, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = $2`, EventTypeRolledBack); n != 0 {
			t.Fatalf("refused rollback must not emit rolled_back event, found %d", n)
		}

		// Clean isolated rollback: reverse dependency cleanup, preserve upstream/events/audit.
		ids3 := newFixtureIDs("it-rollback-ok")
		seedImportFixture(t, pool, ids3)
		in3 := newTestInputs(t, ids3, nil, nil)
		clock3 := &testClock{t: time.Date(2026, 12, 27, 19, 20, 0, 0, time.UTC)}
		svc3 := newImportService(pool, clock3, passingConflicts())
		apply3 := wantStatus(t, StatusApplied, func() (*Report, error) { return svc3.Apply(ctx, in3) })
		if len(apply3.DB.EventIDs) != 1 {
			t.Fatalf("apply3 event ids = %v", apply3.DB.EventIDs)
		}
		clock3.advance(time.Minute)
		rollback := wantStatus(t, StatusRolledBack, func() (*Report, error) { return svc3.Rollback(ctx, in3, RollbackOptions{IsolatedDB: true}) })
		if rollback.Cutover.State != CutoverRolledBack || rollback.Cutover.ReadPath != "old" {
			t.Fatalf("rollback cutover mismatch: %+v", rollback.Cutover)
		}
		wantDeleted := map[string]int{
			KindFile: 1, KindEdge: 1, KindChange: 1, KindReview: 1, KindNote: 1, KindBaseline: 2,
			KindRequirement: 2, KindBinding: 1, KindMember: 4, KindTeam: 1, "import_map": 15,
		}
		for kind, want := range wantDeleted {
			if rollback.DB.RowsByKind[kind] != want {
				t.Fatalf("rollback deleted[%s] = %d, want %d (all=%v)", kind, rollback.DB.RowsByKind[kind], want, rollback.DB.RowsByKind)
			}
		}
		if len(rollback.DB.ImportedIDs) != 0 {
			t.Fatalf("rollback imported ids should be empty: %+v", rollback.DB.ImportedIDs)
		}
		afterRollback := snapshotTenant(t, pool, ids3.TenantID)
		wantAfterRollback := dbSnapshot{Projection: 1, Event: 2, Audit: 2}
		assertSnapshot(t, "after rollback", afterRollback, wantAfterRollback)
		if n := countTenantSQL(t, pool, ids3.TenantID, `SELECT count(*) FROM collab.event WHERE tenant_id = $1::uuid AND type = $2`, EventTypeRolledBack); n != 1 {
			t.Fatalf("rolled_back event count = %d", n)
		}
		if n := countTenantSQL(t, pool, ids3.TenantID, `SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid AND action = $2 AND result = 'success' AND reason_code = 'rolled_back'`, EventTypeRolledBack); n != 1 {
			t.Fatalf("rolled_back audit count = %d", n)
		}
		// Upstream master data untouched.
		if n := countTenantSQL(t, pool, ids3.TenantID, `SELECT count(*) FROM tenant WHERE id = $1::uuid`); n != 1 {
			t.Fatalf("upstream tenant modified")
		}
		if n := countTenantSQL(t, pool, ids3.TenantID, `SELECT count(*) FROM workspace WHERE tenant_id = $1::uuid`); n != 1 {
			t.Fatalf("upstream workspace modified")
		}
		var projectCount int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM project WHERE id::text = ANY($1::text[])`, []string{ids3.ProjectID, ids3.Project2ID}).Scan(&projectCount); err != nil {
			t.Fatalf("query upstream projects: %v", err)
		}
		if projectCount != 2 {
			t.Fatalf("upstream project modified, count=%d", projectCount)
		}
		stored, cutover, err := svc3.LoadState(ctx, ids3.TenantID, testSource, testBatch)
		if err != nil || stored == nil || cutover.State != CutoverRolledBack || cutover.ReadPath != "old" {
			t.Fatalf("stored rollback state mismatch: cutover=%+v err=%v", cutover, err)
		}
		// Rollback again is refused because the import is no longer applied.
		again := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc3.Rollback(ctx, in3, RollbackOptions{IsolatedDB: true}) })
		if !strings.Contains(strings.Join(again.BlockingIssues, "; "), "no applied import exists") {
			t.Fatalf("second rollback issue missing: %v", again.BlockingIssues)
		}
	})

	t.Run("preflight conflicts and non-admin operator block before writes", func(t *testing.T) {
		ids := newFixtureIDs("it-conflicts")
		seedImportFixture(t, pool, ids)
		in := newTestInputs(t, ids, nil, nil)
		clock := &testClock{t: time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)}
		checker := &fakeConflictChecker{
			ids:    []string{"guest:" + ids.User1 + ":" + ids.WorkspaceID},
			byType: map[string]int{"guest_membership": 1},
			ready:  false,
		}
		svc := newImportService(pool, clock, checker)
		plan := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Plan(ctx, in) })
		if plan.TenantPreflight.PendingConflicts != 1 || len(plan.TenantPreflight.ConflictIDs) != 1 || plan.TenantPreflight.ConflictsByType["guest_membership"] != 1 {
			t.Fatalf("conflict preflight mismatch: %+v", plan.TenantPreflight)
		}
		if !strings.Contains(strings.Join(plan.BlockingIssues, "; "), "unresolved conflict") {
			t.Fatalf("conflict blocking issue missing: %v", plan.BlockingIssues)
		}
		assertSnapshot(t, "after conflict-blocked plan", snapshotTenant(t, pool, ids.TenantID), dbSnapshot{})
		apply := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc.Apply(ctx, in) })
		if !strings.Contains(strings.Join(apply.BlockingIssues, "; "), "unresolved conflict") {
			t.Fatalf("conflict apply blocking issue missing: %v", apply.BlockingIssues)
		}
		assertSnapshot(t, "after conflict-blocked apply", snapshotTenant(t, pool, ids.TenantID), dbSnapshot{})

		// Non-admin operator is refused by preflight.
		ids2 := newFixtureIDs("it-nonadmin")
		seedImportFixture(t, pool, ids2)
		if _, err := pool.Exec(ctx, `UPDATE tenant_membership SET role = 'member' WHERE tenant_id = $1::uuid AND user_id = $2::uuid`, ids2.TenantID, ids2.OperatorID); err != nil {
			t.Fatalf("downgrade operator: %v", err)
		}
		in2 := newTestInputs(t, ids2, nil, nil)
		clock2 := &testClock{t: time.Date(2026, 12, 27, 20, 10, 0, 0, time.UTC)}
		svc2 := newImportService(pool, clock2, passingConflicts())
		blocked := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc2.Apply(ctx, in2) })
		if !strings.Contains(strings.Join(blocked.BlockingIssues, "; "), "must be an active tenant admin") {
			t.Fatalf("non-admin blocking issue missing: %v", blocked.BlockingIssues)
		}
		assertSnapshot(t, "after non-admin apply", snapshotTenant(t, pool, ids2.TenantID), dbSnapshot{})

		// Unknown real target IDs are blocked before writes.
		ids3 := newFixtureIDs("it-badtarget")
		seedImportFixture(t, pool, ids3)
		in3 := newTestInputs(t, ids3, nil, func(m *AuthorizationManifest) {
			m.Target.Projects[0].ProjectID = uuid.NewString()
		})
		clock3 := &testClock{t: time.Date(2026, 12, 27, 20, 20, 0, 0, time.UTC)}
		svc3 := newImportService(pool, clock3, passingConflicts())
		bad := wantStatus(t, StatusBlocked, func() (*Report, error) { return svc3.Apply(ctx, in3) })
		if !strings.Contains(strings.Join(bad.BlockingIssues, "; "), "project does not exist") {
			t.Fatalf("missing project blocking issue missing: %v", bad.BlockingIssues)
		}
		assertSnapshot(t, "after bad target apply", snapshotTenant(t, pool, ids3.TenantID), dbSnapshot{})
	})
}

func TestImportReportContainsEvidenceDigests(t *testing.T) {
	ids := newFixtureIDs("it-report")
	sample := baseSample()
	manifest := baseManifest(ids)
	manifest.SampleSHA256 = ""
	sampleBytes := rawSampleBytes(t, sample)
	sum := sha256.Sum256(sampleBytes)
	manifest.SampleSHA256 = hex.EncodeToString(sum[:])
	manifestBytes := rawManifestBytes(t, manifest)
	in := ParseInputs(manifestBytes, sampleBytes, true, true)
	rep := newBaseReport(&Service{BuildSHA: "sha-evidence"}, in)
	rep.Status = StatusPaused
	rep.PauseReason = PauseMissingSample
	if rep.SampleSHA256 != manifest.SampleSHA256 || rep.ManifestSHA256 == "" || rep.BuildSHA != "sha-evidence" {
		t.Fatalf("report digests mismatch: %+v", rep)
	}
	if !strings.Contains(RenderMarkdown(rep), manifest.SampleSHA256) {
		t.Fatalf("markdown report missing sample digest")
	}
	_ = fmt.Sprintf("%s", manifest.Source)
}
