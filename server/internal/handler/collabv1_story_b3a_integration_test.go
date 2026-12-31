package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// collabStoryIntegrationEnv exercises the production RegisterCollabV1Routes
// wiring against the isolated PostgreSQL test database. Tests build the
// handler through New and only swap the specific production dependency under
// test (for example IssueService=nil to model a missing port); they never
// patch StoryService fields directly.
type collabStoryIntegrationEnv struct {
	t              *testing.T
	h              *Handler
	router         http.Handler
	tenantID       string
	workspaceID    string
	projectID      string
	otherProjectID string
	templateID     string
	requirementID  string
	baselineID     string
	epicID         string
	storyID        string
}

func newCollabStoryIntegrationEnv(t *testing.T, mutate func(*Handler)) *collabStoryIntegrationEnv {
	t.Helper()
	return newCollabStoryIntegrationEnvWithStarter(t, nil, mutate)
}

func newCollabStoryIntegrationEnvWithStarter(t *testing.T, starter txStarter, mutate func(*Handler)) *collabStoryIntegrationEnv {
	t.Helper()
	if testHandler == nil || testPool == nil || testHandler.IssueService == nil {
		t.Skip("handler test database is not configured")
	}
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	ctx := context.Background()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	env := &collabStoryIntegrationEnv{
		t:              t,
		tenantID:       uuid.NewString(),
		workspaceID:    uuid.NewString(),
		projectID:      uuid.NewString(),
		otherProjectID: uuid.NewString(),
		templateID:     uuid.NewString(),
		requirementID:  uuid.NewString(),
		baselineID:     uuid.NewString(),
		epicID:         uuid.NewString(),
		storyID:        uuid.NewString(),
	}
	mustExec := func(query string, args ...any) {
		t.Helper()
		if _, err := testPool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("fixture exec %q: %v", query, err)
		}
	}
	mustExec(`INSERT INTO tenant (id, name, status, source, activated_at)
		VALUES ($1::uuid, $2, 'active', 'platform', now())`, env.tenantID, "B3a story tenant "+suffix)
	mustExec(`INSERT INTO workspace (id, name, slug, description, issue_prefix, tenant_id)
		VALUES ($1::uuid, $2, $3, '', 'B3A', $4::uuid)`,
		env.workspaceID, "B3a story workspace "+suffix, "b3a-story-"+suffix, env.tenantID)
	mustExec(`INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'owner')`,
		env.workspaceID, testUserID)
	mustExec(`INSERT INTO tenant_membership (tenant_id, user_id, role, status)
		VALUES ($1::uuid, $2::uuid, 'admin', 'active')`, env.tenantID, testUserID)
	for i, projectID := range []string{env.projectID, env.otherProjectID} {
		mustExec(`INSERT INTO project (id, workspace_id, title, visibility, legacy_access)
			VALUES ($1::uuid, $2::uuid, $3, 'workspace', true)`,
			projectID, env.workspaceID, fmt.Sprintf("B3a project %d %s", i+1, suffix))
	}
	mustExec(`INSERT INTO collab.template (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			type, name, version, state, fields_json, states_json, edges_json, gates_json, acceptances_json
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1,
			$5::uuid, $5::uuid, now(), now(),
			'requirement', $6, 1, 'active', '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb, '[]'::jsonb)`,
		env.templateID, env.tenantID, env.workspaceID, env.projectID, testUserID, "B3a integration template "+suffix)
	mustExec(`INSERT INTO collab.requirement (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			type, template_id, template_version, template_rev, title, state, current_baseline
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2,
			$5::uuid, $5::uuid, now(), now(),
			'requirement', $6::uuid, 1, 1, $7, 'baseline_confirmed', $8::uuid)`,
		env.requirementID, env.tenantID, env.workspaceID, env.projectID, testUserID,
		env.templateID, "B3a requirement "+suffix, env.baselineID)
	mustExec(`INSERT INTO collab.baseline (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			requirement_id, no, state, title, snapshot, target, confirmed_by, confirmed_at
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 2,
			$5::uuid, $5::uuid, now(), now(),
			$6::uuid, 1, 'confirmed', $7,
			'{"title":"B3a baseline","acceptance_criteria":["AC3"],"priority":"high"}'::jsonb,
			'baseline_confirmed', $5::uuid, now())`,
		env.baselineID, env.tenantID, env.workspaceID, env.projectID, testUserID,
		env.requirementID, "B3a baseline "+suffix)
	mustExec(`INSERT INTO collab.epic (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			code, title, state, baseline_id, requirement_id
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1,
			$5::uuid, $5::uuid, now(), now(),
			$6, $7, 'in_development', $8::uuid, $9::uuid)`,
		env.epicID, env.tenantID, env.workspaceID, env.projectID, testUserID,
		"E-B3A-"+suffix, "B3a epic "+suffix, env.baselineID, env.requirementID)
	mustExec(`INSERT INTO collab.story (
			id, tenant_id, scope_kind, workspace_id, project_id, scope_key, rev,
			created_by, updated_by, created_at, updated_at,
			epic_id, type, title, state, baseline_id, description, criteria_json
		) VALUES ($1::uuid, $2::uuid, 'project', $3::uuid, $4::uuid, $4::uuid, 1,
			$5::uuid, $5::uuid, now(), now(),
			$6::uuid, 'user_story', $7, 'in_development', $8::uuid, '', '[]'::jsonb)`,
		env.storyID, env.tenantID, env.workspaceID, env.projectID, testUserID,
		env.epicID, "B3a story "+suffix, env.baselineID)

	t.Cleanup(func() {
		cleanupCtx := context.Background()
		for _, query := range []string{
			`DELETE FROM collab.work_link WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.evidence WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.request_key WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.story WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.epic WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.baseline WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.requirement WHERE tenant_id = $1::uuid`,
			`DELETE FROM collab.template WHERE tenant_id = $1::uuid`,
		} {
			_, _ = testPool.Exec(cleanupCtx, query, env.tenantID)
		}
		_, _ = testPool.Exec(cleanupCtx, `DELETE FROM tenant_membership WHERE tenant_id = $1::uuid`, env.tenantID)
		_, _ = testPool.Exec(cleanupCtx, testutil.DeleteWorkspaceByID, env.workspaceID)
		_, _ = testPool.Exec(cleanupCtx, `DELETE FROM tenant WHERE id = $1::uuid`, env.tenantID)
	})

	starterArg := testHandler.TxStarter
	if starter != nil {
		starterArg = starter
	}
	h := New(testHandler.Queries, starterArg, testHandler.Hub, testHandler.Bus, testHandler.EmailService, nil, nil, analytics.NoopClient{}, Config{AllowSignup: true})
	if mutate != nil {
		mutate(h)
	}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := middleware.WithPrincipal(req.Context(), middleware.Principal{
				UserID:         testUserID,
				CredentialType: middleware.CredentialSessionBearer,
			})
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	})
	h.RegisterCollabV1Routes(r)
	if h.CollabV1 == nil {
		t.Fatal("RegisterCollabV1Routes did not mount the collabv1 router")
	}
	env.h = h
	env.router = r
	return env
}

func (e *collabStoryIntegrationEnv) request(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			e.t.Fatalf("encode request body: %v", err)
		}
	}
	req := httptest.NewRequest(method, collabv1.APIPrefix+path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tenant-ID", e.tenantID)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

type collabErrorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Field   string `json:"field"`
}

func decodeCollabError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) collabErrorBody {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var body collabErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v; body=%s", err, rec.Body.String())
	}
	if body.Code != wantCode {
		t.Fatalf("error code = %q, want %q; body=%s", body.Code, wantCode, rec.Body.String())
	}
	return body
}

func decodeCollabData(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) map[string]any {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response body: %v; body=%s", err, rec.Body.String())
	}
	if envelope.Data == nil {
		t.Fatalf("response data is missing; body=%s", rec.Body.String())
	}
	return envelope.Data
}

func collabStoryLinkIDs(t *testing.T, data map[string]any) []map[string]any {
	t.Helper()
	raw, ok := data["links"].([]any)
	if !ok {
		t.Fatalf("links is not an array: %#v", data["links"])
	}
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		link, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("link item is not an object: %#v", item)
		}
		out = append(out, link)
	}
	return out
}

func (e *collabStoryIntegrationEnv) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatalf("count query %q: %v", query, err)
	}
	return n
}

type collabStorySideEffects struct {
	issues       int
	subscribers  int
	links        int
	tasks        int
	events       int
	outbox       int
	audits       int
	receipts     int
	issueCounter int32
	storyRev     int64
}

func (e *collabStoryIntegrationEnv) sideEffects() collabStorySideEffects {
	e.t.Helper()
	var s collabStorySideEffects
	if err := testPool.QueryRow(context.Background(), `
		SELECT
			(SELECT count(*) FROM issue WHERE workspace_id = $1::uuid),
			(SELECT count(*) FROM issue_subscriber isub JOIN issue i ON i.id = isub.issue_id WHERE i.workspace_id = $1::uuid),
			(SELECT count(*) FROM collab.work_link WHERE tenant_id = $2::uuid AND story_id = $3::uuid),
			(SELECT count(*) FROM agent_task_queue q JOIN issue i ON i.id = q.issue_id WHERE i.workspace_id = $1::uuid),
			(SELECT count(*) FROM collab.event WHERE tenant_id = $2::uuid),
			(SELECT count(*) FROM collab.outbox WHERE tenant_id = $2::uuid),
			(SELECT count(*) FROM audit_event WHERE tenant_id = $2::uuid),
			(SELECT count(*) FROM collab.request_key WHERE tenant_id = $2::uuid),
			(SELECT issue_counter FROM workspace WHERE id = $1::uuid),
			(SELECT rev FROM collab.story WHERE id = $3::uuid AND tenant_id = $2::uuid)
	`, e.workspaceID, e.tenantID, e.storyID).Scan(
		&s.issues, &s.subscribers, &s.links, &s.tasks, &s.events, &s.outbox,
		&s.audits, &s.receipts, &s.issueCounter, &s.storyRev,
	); err != nil {
		e.t.Fatalf("load side effects: %v", err)
	}
	return s
}

func collabStoryHeaders(key, ifMatch string) map[string]string {
	return map[string]string{
		collabv1.HeaderIdempotencyKey: key,
		"If-Match":                    `"` + ifMatch + `"`,
	}
}

func collabStoryCode(id string) string {
	clean := strings.ToUpper(strings.ReplaceAll(id, "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "ST-" + clean
}

func collabRequirementCode(id string) string {
	clean := strings.ToUpper(strings.ReplaceAll(id, "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "REQ-" + clean
}

// collabStoryTxStarter delegates SQL to the test pool and optionally wraps the
// request transaction so a test can force the outer request transaction to
// roll back after a successful handler response without patching any service
// fields.
type collabStoryTxStarter struct {
	pool *pgxpool.Pool
	mu   sync.Mutex
	wrap func(pgx.Tx) pgx.Tx
}

func (s *collabStoryTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	wrap := s.wrap
	s.mu.Unlock()
	if wrap != nil {
		return wrap(tx), nil
	}
	return tx, nil
}

func (s *collabStoryTxStarter) setWrap(wrap func(pgx.Tx) pgx.Tx) {
	s.mu.Lock()
	s.wrap = wrap
	s.mu.Unlock()
}

func (s *collabStoryTxStarter) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return s.pool.Exec(ctx, sql, args...)
}

func (s *collabStoryTxStarter) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return s.pool.Query(ctx, sql, args...)
}

func (s *collabStoryTxStarter) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return s.pool.QueryRow(ctx, sql, args...)
}

type collabRollbackCommitTx struct {
	pgx.Tx
}

func (t *collabRollbackCommitTx) Commit(ctx context.Context) error {
	return t.Tx.Rollback(ctx)
}

// TestCollabStoryLegacyGenerateIssueRealRoute verifies legacy generate_issue
// through the real handler routes and PostgreSQL: one primary issue, one
// primary work_link, zero runs/subscribers, and a controlled description
// carrying the fixed baseline chain.
func TestCollabStoryLegacyGenerateIssueRealRoute(t *testing.T) {
	env := newCollabStoryIntegrationEnv(t, nil)
	before := env.sideEffects()
	title := "B3a generated issue " + uuid.NewString()
	key := "b3a-normal-" + uuid.NewString()
	rec := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", map[string]any{
		"generate_issue": true,
		"title":          title,
		"description":    "Legacy generate issue body",
	}, collabStoryHeaders(key, "1"))
	data := decodeCollabData(t, rec, http.StatusOK)
	links := collabStoryLinkIDs(t, data)
	if len(links) != 1 || links[0]["primary"] != true {
		t.Fatalf("dispatch links = %#v, want one primary issue", links)
	}
	issueID, _ := links[0]["issue_id"].(string)
	if !collabv1.ValidUUID(issueID) {
		t.Fatalf("generated issue id = %q", issueID)
	}

	after := env.sideEffects()
	if after.issues != before.issues+1 || after.links != before.links+1 || after.receipts != before.receipts+1 {
		t.Fatalf("side effects after generate = %+v, before=%+v", after, before)
	}
	if after.subscribers != before.subscribers || after.tasks != before.tasks {
		t.Fatalf("generated issue wrote subscribers/tasks: after=%+v before=%+v", after, before)
	}
	if after.issueCounter != before.issueCounter+1 || after.storyRev != before.storyRev+1 {
		t.Fatalf("counter/story rev after generate = %+v, before=%+v", after, before)
	}
	if after.events != before.events || after.outbox != before.outbox {
		t.Fatalf("generated issue wrote events/outbox: after=%+v before=%+v", after, before)
	}
	if after.audits != before.audits+1 {
		t.Fatalf("story.dispatch audit rows = %d, want %d", after.audits, before.audits+1)
	}

	var dbTitle, dbDescription, dbStatus, dbPriority, dbCreatorType, dbProjectID, dbCreatorID string
	var dbNumber, dbCounter int32
	if err := testPool.QueryRow(context.Background(), `
		SELECT i.title, COALESCE(i.description, ''), i.status, i.priority, i.creator_type,
		       COALESCE(i.project_id::text, ''), i.creator_id::text, i.number, w.issue_counter
		FROM issue i JOIN workspace w ON w.id = i.workspace_id
		WHERE i.id = $1::uuid AND i.workspace_id = $2::uuid
	`, issueID, env.workspaceID).Scan(
		&dbTitle, &dbDescription, &dbStatus, &dbPriority, &dbCreatorType, &dbProjectID, &dbCreatorID, &dbNumber, &dbCounter,
	); err != nil {
		t.Fatalf("load generated issue: %v", err)
	}
	if dbTitle != title || dbStatus != "todo" || dbPriority != "none" || dbCreatorType != "member" || dbCreatorID != testUserID || dbProjectID != env.projectID {
		t.Fatalf("generated issue row = title=%q status=%q priority=%q creator=%q/%q project=%q", dbTitle, dbStatus, dbPriority, dbCreatorType, dbCreatorID, dbProjectID)
	}
	if dbNumber != before.issueCounter+1 || dbCounter != dbNumber {
		t.Fatalf("generated issue number=%d counter=%d, want %d", dbNumber, dbCounter, before.issueCounter+1)
	}
	for _, want := range []string{
		"## 受控链接", "Legacy generate issue body", collabStoryCode(env.storyID),
		collabRequirementCode(env.requirementID), env.baselineID, "B3a baseline ",
		"/collab/stories/" + env.storyID, "/collab/requirements/" + env.requirementID,
	} {
		if !strings.Contains(dbDescription, want) {
			t.Fatalf("generated description missing %q:\n%s", want, dbDescription)
		}
	}
	linkCount := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid AND issue_id = $3::uuid AND is_primary`, env.tenantID, env.storyID, issueID)
	if linkCount != 1 {
		t.Fatalf("primary work_link rows = %d, want 1", linkCount)
	}

	// Replaying the successful key returns the stored response without creating
	// another issue or link.
	replay := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", map[string]any{
		"generate_issue": true,
		"title":          title,
		"description":    "Legacy generate issue body",
	}, collabStoryHeaders(key, "1"))
	if replay.Code != http.StatusOK {
		t.Fatalf("replay status = %d body=%s", replay.Code, replay.Body.String())
	}
	if replay.Header().Get(collabv1.HeaderReplayed) != "true" {
		t.Fatalf("replay missing replayed header: %v", replay.Header())
	}
	replayed := env.sideEffects()
	if replayed != after {
		t.Fatalf("replay changed side effects: after=%+v replay=%+v", after, replayed)
	}
}

// TestCollabStoryLegacyGenerateIssueRollsBackOnDispatchConflict verifies the
// generated issue, number allocation, subscriber, edge, event/audit and
// idempotency receipt leave no residue when the following dispatch write
// conflicts, and that retrying the same key creates exactly one set.
func TestCollabStoryLegacyGenerateIssueRollsBackOnDispatchConflict(t *testing.T) {
	env := newCollabStoryIntegrationEnv(t, nil)
	before := env.sideEffects()
	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	funcName := "b3a_conflict_" + suffix
	triggerName := "trg_" + funcName
	issueTitle := "B3a conflict issue " + suffix
	if _, err := testPool.Exec(context.Background(), fmt.Sprintf(`
		CREATE OR REPLACE FUNCTION %s() RETURNS trigger AS $$
		BEGIN
			IF NEW.workspace_id = '%s'::uuid AND NEW.title = '%s' THEN
				UPDATE collab.story SET rev = rev + 1
				WHERE id = '%s'::uuid AND tenant_id = '%s'::uuid;
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql;
		CREATE TRIGGER %s AFTER INSERT ON public.issue
		FOR EACH ROW EXECUTE FUNCTION %s();
	`, funcName, env.workspaceID, strings.ReplaceAll(issueTitle, "'", "''"), env.storyID, env.tenantID, triggerName, funcName)); err != nil {
		t.Fatalf("install dispatch conflict trigger: %v", err)
	}
	dropTrigger := func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s ON public.issue`, triggerName))
		_, _ = testPool.Exec(ctx, fmt.Sprintf(`DROP FUNCTION IF EXISTS %s()`, funcName))
	}
	t.Cleanup(dropTrigger)

	key := "b3a-conflict-" + suffix
	body := map[string]any{
		"generate_issue": true,
		"title":          issueTitle,
		"description":    "Must roll back with dispatch conflict",
	}
	rec := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", body, collabStoryHeaders(key, "1"))
	conflict := decodeCollabError(t, rec, http.StatusConflict, collabv1.CodeRevConflict)
	if conflict.Code != collabv1.CodeRevConflict {
		t.Fatalf("conflict error = %+v", conflict)
	}
	afterFailure := env.sideEffects()
	if afterFailure != before {
		t.Fatalf("failed dispatch left residue: before=%+v after=%+v", before, afterFailure)
	}
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid AND title = $2`, env.workspaceID, issueTitle); got != 0 {
		t.Fatalf("failed dispatch left %d issue rows", got)
	}

	// Clear the injected fault and retry with the same idempotency key.
	dropTrigger()
	retry := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", body, collabStoryHeaders(key, "1"))
	data := decodeCollabData(t, retry, http.StatusOK)
	links := collabStoryLinkIDs(t, data)
	if len(links) != 1 || links[0]["primary"] != true {
		t.Fatalf("retry links = %#v, want one primary issue", links)
	}
	issueID, _ := links[0]["issue_id"].(string)
	if !collabv1.ValidUUID(issueID) {
		t.Fatalf("retry issue id = %q", issueID)
	}
	afterRetry := env.sideEffects()
	if afterRetry.issues != before.issues+1 || afterRetry.links != before.links+1 || afterRetry.receipts != before.receipts+1 {
		t.Fatalf("retry side effects = %+v, want one issue/link/receipt over before=%+v", afterRetry, before)
	}
	if afterRetry.subscribers != before.subscribers || afterRetry.tasks != before.tasks || afterRetry.events != before.events || afterRetry.outbox != before.outbox {
		t.Fatalf("retry wrote unexpected side effects: after=%+v before=%+v", afterRetry, before)
	}
	if afterRetry.audits != before.audits+1 || afterRetry.issueCounter != before.issueCounter+1 || afterRetry.storyRev != before.storyRev+1 {
		t.Fatalf("retry counter/audit/rev = %+v, before=%+v", afterRetry, before)
	}
	var number int32
	var title string
	if err := testPool.QueryRow(context.Background(), `SELECT number, title FROM issue WHERE id = $1::uuid AND workspace_id = $2::uuid`, issueID, env.workspaceID).Scan(&number, &title); err != nil {
		t.Fatalf("load retry issue: %v", err)
	}
	if title != issueTitle || number != before.issueCounter+1 {
		t.Fatalf("retry issue = title=%q number=%d, want title=%q number=%d", title, number, issueTitle, before.issueCounter+1)
	}
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid AND title = $2`, env.workspaceID, issueTitle); got != 1 {
		t.Fatalf("retry issue rows = %d, want 1", got)
	}
}

// TestCollabStoryLegacyGenerateIssueRequiresTransactionalPort verifies a
// missing issue-creation port or transaction capability returns 503
// PORT_UNAVAILABLE before any write.
func TestCollabStoryLegacyGenerateIssueRequiresTransactionalPort(t *testing.T) {
	t.Run("missing issue port", func(t *testing.T) {
		env := newCollabStoryIntegrationEnv(t, func(h *Handler) {
			h.IssueService = nil
		})
		assertNoWriteOnUnavailablePort(t, env)
	})
	t.Run("missing transaction starter", func(t *testing.T) {
		env := newCollabStoryIntegrationEnv(t, func(h *Handler) {
			h.TxStarter = nil
		})
		assertNoWriteOnUnavailablePort(t, env)
	})
}

func assertNoWriteOnUnavailablePort(t *testing.T, env *collabStoryIntegrationEnv) {
	t.Helper()
	before := env.sideEffects()
	rec := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", map[string]any{
		"generate_issue": true,
		"title":          "B3a unavailable port " + uuid.NewString(),
		"description":    "Must not write",
	}, collabStoryHeaders("b3a-unavailable-"+uuid.NewString(), "1"))
	body := decodeCollabError(t, rec, http.StatusServiceUnavailable, "PORT_UNAVAILABLE")
	if body.Field != "issue" {
		t.Fatalf("PORT_UNAVAILABLE field = %q, want issue", body.Field)
	}
	after := env.sideEffects()
	if after != before {
		t.Fatalf("unavailable port changed side effects: before=%+v after=%+v", before, after)
	}
}

// TestCollabStoryManualLinkRevalidatesMovedIssueInTransaction verifies the
// precheck passes while the target issue is in scope, then the issue moves
// out of scope while the story transaction waits for its lock. The in-tx
// revalidation through the explicitly wired PG upstream port must reject the
// link with 422 SCOPE_MISMATCH and leave no work_link behind.
func TestCollabStoryManualLinkRevalidatesMovedIssueInTransaction(t *testing.T) {
	env := newCollabStoryIntegrationEnv(t, nil)
	issueID := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO issue (id, workspace_id, project_id, title, description, status, priority, creator_type, creator_id, number)
		VALUES ($1::uuid, $2::uuid, $3::uuid, $4, 'Manual link target', 'todo', 'none', 'member', $5::uuid, 1)
	`, issueID, env.workspaceID, env.projectID, "B3a manual link issue "+uuid.NewString(), testUserID); err != nil {
		t.Fatalf("seed manual link issue: %v", err)
	}

	lockTx, err := testPool.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin epic lock tx: %v", err)
	}
	defer func() { _ = lockTx.Rollback(context.Background()) }()
	var blockerPID int
	if err := lockTx.QueryRow(context.Background(), `SELECT pg_backend_pid()`).Scan(&blockerPID); err != nil {
		t.Fatalf("load blocker pid: %v", err)
	}
	var lockedEpic string
	if err := lockTx.QueryRow(context.Background(), `SELECT id::text FROM collab.epic WHERE id = $1::uuid FOR UPDATE`, env.epicID).Scan(&lockedEpic); err != nil {
		t.Fatalf("lock epic row: %v", err)
	}

	key := "b3a-link-race-" + uuid.NewString()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- env.request(http.MethodPost, "/stories/"+env.storyID+"/links", map[string]any{
			"issue":   issueID,
			"primary": true,
		}, collabStoryHeaders(key, "1"))
	}()

	waitBlocked := func() bool {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			var waiting int
			if err := testPool.QueryRow(context.Background(), `
				SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database()
				  AND state = 'active'
				  AND wait_event_type = 'Lock'
				  AND $1::int = ANY(pg_blocking_pids(pid))
			`, blockerPID).Scan(&waiting); err == nil && waiting > 0 {
				return true
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	if !waitBlocked() {
		_ = lockTx.Rollback(context.Background())
		t.Fatalf("manual link request did not wait on the epic lock after precheck")
	}
	// The precheck already read the issue as in scope; move it to another
	// project before releasing the transaction that will revalidate it.
	if _, err := testPool.Exec(context.Background(), `UPDATE issue SET project_id = $2::uuid WHERE id = $1::uuid`, issueID, env.otherProjectID); err != nil {
		_ = lockTx.Rollback(context.Background())
		t.Fatalf("move issue out of story scope: %v", err)
	}
	if err := lockTx.Rollback(context.Background()); err != nil {
		t.Fatalf("release epic lock: %v", err)
	}

	var rec *httptest.ResponseRecorder
	select {
	case rec = <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("manual link request did not finish after releasing the epic lock")
	}
	body := decodeCollabError(t, rec, http.StatusUnprocessableEntity, collabv1.CodeScopeMismatch)
	if body.Field != "issue" {
		t.Fatalf("scope mismatch field = %q, want issue", body.Field)
	}
	if got := env.count(`SELECT count(*) FROM collab.work_link WHERE tenant_id = $1::uuid AND story_id = $2::uuid`, env.tenantID, env.storyID); got != 0 {
		t.Fatalf("rejected manual link left %d work_link rows", got)
	}
	if got := env.count(`SELECT rev FROM collab.story WHERE id = $1::uuid AND tenant_id = $2::uuid`, env.storyID, env.tenantID); got != 1 {
		t.Fatalf("rejected manual link changed story rev to %d", got)
	}
	if got := env.count(`SELECT count(*) FROM collab.request_key WHERE tenant_id = $1::uuid`, env.tenantID); got != 0 {
		t.Fatalf("rejected manual link left %d idempotency receipts", got)
	}
	if got := env.count(`SELECT count(*) FROM audit_event WHERE tenant_id = $1::uuid`, env.tenantID); got != 0 {
		t.Fatalf("rejected manual link left %d audit events", got)
	}
}

// TestCollabStoryLegacyGenerateIssueRollsBackWithOuterRequestTx forces the
// outer request transaction to roll back after the handler reports success.
// The generated issue, counter increment, subscription/link, audit event and
// idempotency receipt must all roll back together; retrying the same key after
// restoring the normal transaction creates exactly one set.
func TestCollabStoryLegacyGenerateIssueRollsBackWithOuterRequestTx(t *testing.T) {
	starter := &collabStoryTxStarter{
		pool: testPool,
		wrap: func(tx pgx.Tx) pgx.Tx { return &collabRollbackCommitTx{Tx: tx} },
	}
	env := newCollabStoryIntegrationEnvWithStarter(t, starter, nil)
	before := env.sideEffects()
	title := "B3a outer rollback issue " + uuid.NewString()
	key := "b3a-outer-rollback-" + uuid.NewString()
	body := map[string]any{
		"generate_issue": true,
		"title":          title,
		"description":    "Outer request transaction rolls back",
	}
	rec := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", body, collabStoryHeaders(key, "1"))
	decodeCollabData(t, rec, http.StatusOK)
	afterRollback := env.sideEffects()
	if afterRollback != before {
		t.Fatalf("outer rollback left residue: before=%+v after=%+v", before, afterRollback)
	}
	if got := env.count(`SELECT count(*) FROM issue WHERE workspace_id = $1::uuid AND title = $2`, env.workspaceID, title); got != 0 {
		t.Fatalf("outer rollback left %d issue rows", got)
	}

	starter.setWrap(nil)
	retry := env.request(http.MethodPost, "/stories/"+env.storyID+"/dispatch", body, collabStoryHeaders(key, "1"))
	data := decodeCollabData(t, retry, http.StatusOK)
	links := collabStoryLinkIDs(t, data)
	if len(links) != 1 || links[0]["primary"] != true {
		t.Fatalf("retry links = %#v, want one primary issue", links)
	}
	afterRetry := env.sideEffects()
	if afterRetry.issues != before.issues+1 || afterRetry.links != before.links+1 || afterRetry.receipts != before.receipts+1 {
		t.Fatalf("retry side effects = %+v, before=%+v", afterRetry, before)
	}
	if afterRetry.subscribers != before.subscribers || afterRetry.tasks != before.tasks || afterRetry.events != before.events || afterRetry.outbox != before.outbox {
		t.Fatalf("retry wrote unexpected side effects: after=%+v before=%+v", afterRetry, before)
	}
	if afterRetry.audits != before.audits+1 || afterRetry.issueCounter != before.issueCounter+1 || afterRetry.storyRev != before.storyRev+1 {
		t.Fatalf("retry counter/audit/rev = %+v, before=%+v", afterRetry, before)
	}
}
