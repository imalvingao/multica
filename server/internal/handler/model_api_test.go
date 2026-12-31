package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func modelAPISample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "modelapi", "testdata", "contracts", "v1", name))
	if err != nil {
		t.Fatalf("read modelapi sample %s: %v", name, err)
	}
	return raw
}

// newModelAPITenant creates an active tenant with one tenant admin who holds no
// workspace membership. Every model API row created for the tenant is removed
// on cleanup before the tenant row itself.
func newModelAPITenant(t *testing.T) (tenantID, adminID string) {
	t.Helper()
	t.Setenv("MULTICA_TENANT_MODE", "tenant")
	suffix := uuid.NewString()[:8]
	tenantID = dbfx.Insert(t, "tenant", testutil.Cols{
		"name": "Model API Tenant " + suffix, "status": "active", "source": "platform",
	})
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM model_api_rate_limit_window WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace_model_choice_item WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM workspace_model_choice WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM tenant_model_profile WHERE tenant_id=$1::uuid`, tenantID)
		_, _ = testPool.Exec(ctx, `DELETE FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID)
	})
	adminID = dbfx.User(t, "Model Admin "+suffix, "model-admin-"+suffix+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": adminID, "role": "admin", "status": "active",
	})
	return tenantID, adminID
}

func newModelAPIUserWithTenantRole(t *testing.T, tenantID, role, status string) string {
	t.Helper()
	suffix := uuid.NewString()[:8]
	userID := dbfx.User(t, "Model Member "+suffix, "model-member-"+suffix+"@example.test")
	dbfx.Insert(t, "tenant_membership", testutil.Cols{
		"tenant_id": tenantID, "user_id": userID, "role": role, "status": status,
	})
	return userID
}

func newModelAPIWorkspace(t *testing.T, tenantID, prefix string, members map[string]string) string {
	t.Helper()
	suffix := uuid.NewString()[:8]
	wsID := dbfx.Workspace(t, prefix+" "+suffix, prefix+"-"+suffix, testutil.Cols{"tenant_id": tenantID})
	for userID, role := range members {
		dbfx.Member(t, wsID, userID, role)
	}
	return wsID
}

func newModelAPIPlatformAdmin(t *testing.T) string {
	t.Helper()
	suffix := uuid.NewString()[:8]
	userID := dbfx.User(t, "Model Platform "+suffix, "model-platform-"+suffix+"@example.test")
	if _, err := testPool.Exec(context.Background(), `INSERT INTO platform_admin (user_id, role) VALUES ($1::uuid, 'super_admin')`, userID); err != nil {
		t.Fatalf("insert platform_admin: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM platform_admin WHERE user_id=$1::uuid`, userID)
	})
	return userID
}

type modelAPIRequestOptions struct {
	userID    string
	tenantID  string
	workspace string
	body      []byte
	ifMatch   string
	idemKey   string
	headers   map[string]string
	noAuth    bool
}

func newTenantModelAPIReq(t *testing.T, method string, opts modelAPIRequestOptions) *http.Request {
	t.Helper()
	path := "/api/tenants/" + opts.tenantID + "/model-api"
	var req *http.Request
	if method == http.MethodPut {
		req = httptest.NewRequest(method, path, bytes.NewReader(opts.body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Content-Type", "application/json")
	if !opts.noAuth {
		req.Header.Set("X-User-ID", opts.userID)
	}
	if method == http.MethodPut {
		if opts.ifMatch != "" {
			req.Header.Set("If-Match", opts.ifMatch)
		}
		if opts.idemKey != "" {
			req.Header.Set("Idempotency-Key", opts.idemKey)
		}
	}
	for k, v := range opts.headers {
		req.Header.Set(k, v)
	}
	return withURLParams(req, "tid", opts.tenantID)
}

func newWorkspaceModelAPIReq(t *testing.T, opts modelAPIRequestOptions) *http.Request {
	t.Helper()
	path := "/api/workspaces/" + opts.workspace + "/model-api"
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if !opts.noAuth {
		req.Header.Set("X-User-ID", opts.userID)
	}
	for k, v := range opts.headers {
		req.Header.Set(k, v)
	}
	return withURLParams(req, "id", opts.workspace)
}

func decodeModelAPIError(t *testing.T, resp *testutil.Response) modelapi.ErrorResponse {
	t.Helper()
	var out modelapi.ErrorResponse
	resp.JSON(&out)
	if err := modelapi.ValidateErrorResponse(out); err != nil {
		t.Fatalf("invalid error envelope: %v: %s", err, resp.Text())
	}
	return out
}

func modelAPICount(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count query failed: %v\nSQL: %s", err, sql)
	}
	return n
}

func assertModelAPIHeaders(t *testing.T, resp *testutil.Response, wantETag string) {
	t.Helper()
	if got := resp.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}
	if wantETag != "" {
		if got := resp.Header().Get("ETag"); got != wantETag {
			t.Errorf("ETag = %q, want %q", got, wantETag)
		}
	}
}

func assertModelAPIResultVersion(t *testing.T, resp *testutil.Response, want string) {
	t.Helper()
	if got := resp.Header().Get(modelAPIIdempotencyResultVersionHeader); got != want {
		t.Errorf("%s = %q, want %q", modelAPIIdempotencyResultVersionHeader, got, want)
	}
}

// beginModelAPIPut starts a PUT T request in a goroutine. Tests use it when
// the request must block on a row lock while another transaction commits a
// revocation or suspension.
func beginModelAPIPut(t *testing.T, opts modelAPIRequestOptions) <-chan *httptest.ResponseRecorder {
	t.Helper()
	req := newTenantModelAPIReq(t, http.MethodPut, opts)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		rec := httptest.NewRecorder()
		testHandler.PutTenantModelAPI(rec, req)
		done <- rec
	}()
	return done
}

func awaitModelAPIPut(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-done:
		return rec
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for concurrent PUT T result")
		return nil
	}
}

func waitForModelAPILockWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		var waiters int
		err := testPool.QueryRow(context.Background(), `
			SELECT count(*)
			FROM pg_stat_activity
			WHERE datname = current_database()
			  AND state = 'active'
			  AND wait_event_type = 'Lock'
			  AND query ILIKE '%from tenant where id%for update%'
		`).Scan(&waiters)
		if err == nil && waiters > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for PUT T to block on the tenant row lock")
}

func decodeModelAPIRecorderError(t *testing.T, rec *httptest.ResponseRecorder) modelapi.ErrorResponse {
	t.Helper()
	var out modelapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode error envelope: %v: %s", err, rec.Body.String())
	}
	if err := modelapi.ValidateErrorResponse(out); err != nil {
		t.Fatalf("invalid error envelope: %v: %s", err, rec.Body.String())
	}
	return out
}

func TestModelAPIFirstCreateReadReplayAndAudit(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")

	// MAP-02 C01ST: a tenant admin with no workspace membership reads T.
	read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{userID: adminID, tenantID: tenantID})).Want(http.StatusOK)
	assertModelAPIHeaders(t, read, `"0"`)
	var unconfigured modelapi.TenantConfigResponse
	read.JSON(&unconfigured)
	if err := modelapi.ValidateTenantConfigResponse(unconfigured); err != nil {
		t.Fatalf("unconfigured T projection invalid: %v", err)
	}
	if !reflect.DeepEqual(unconfigured, modelapi.UnconfiguredTenantResponse()) {
		t.Fatalf("unconfigured T = %+v, want %+v", unconfigured, modelapi.UnconfiguredTenantResponse())
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionTenantReadDeny); got != 0 {
		t.Fatalf("unexpected denied audit rows after allowed read: %d", got)
	}

	// First-create with If-Match "0" and a fresh idempotency key.
	key := uuid.NewString()
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, created, `"1"`)
	assertModelAPIResultVersion(t, created, "1")
	var createdResp modelapi.TenantConfigResponse
	created.JSON(&createdResp)
	if err := modelapi.ValidateTenantConfigResponse(createdResp); err != nil {
		t.Fatalf("created T projection invalid: %v", err)
	}
	if !createdResp.Configured || createdResp.Rev != 1 || createdResp.Generation < 1 {
		t.Fatalf("created projection versions = %+v", createdResp)
	}
	if createdResp.Enabled || createdResp.Available || createdResp.Reason == nil || *createdResp.Reason != modelapi.ReasonDisabled {
		t.Fatalf("new config must be created disabled with DISABLED reason: %+v", createdResp)
	}
	if createdResp.EgressPermit || createdResp.SecretConfigured {
		t.Fatalf("first-create sample must have egress false and secret false: %+v", createdResp)
	}
	if len(createdResp.Profiles) != 2 || createdResp.Profiles[0].ID != "p1" || createdResp.Profiles[1].ID != "p2" {
		t.Fatalf("created profiles = %+v", createdResp.Profiles)
	}
	if len(createdResp.DefaultProfiles) != 0 {
		t.Fatalf("created defaults = %+v, want empty", createdResp.DefaultProfiles)
	}

	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("tenant_model_config rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid AND deleted_at IS NULL`, tenantID); got != 2 {
		t.Fatalf("active profile rows = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope='tenant' AND rev=1 AND kind=$2`, tenantID, modelAPIOutboxKindCreated); got != 1 {
		t.Fatalf("outbox rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=1`, tenantID, adminID, modelAPITenantRouteScope, key); got != 1 {
		t.Fatalf("command rows = %d, want 1", got)
	}

	// MAP-10 C05SA: exactly one success audit for the first create, with no
	// input values in metadata.
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 1 {
		t.Fatalf("success audit rows = %d, want 1", got)
	}
	var action, actorType, actorID, targetType, targetID, result, requestID, metaRaw string
	err := testPool.QueryRow(context.Background(), `
		SELECT action, actor_type, COALESCE(actor_id::text,''), target_type, COALESCE(target_id::text,''), result, COALESCE(request_id,''), metadata::text
		FROM audit_event
		WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'
	`, tenantID).Scan(&action, &actorType, &actorID, &targetType, &targetID, &result, &requestID, &metaRaw)
	if err != nil {
		t.Fatalf("read success audit: %v", err)
	}
	if action != modelAPIActionCreated || actorType != audit.ActorUser || actorID != adminID || targetType != modelAPITargetTenantConfig || targetID != tenantID || result != audit.ResultSuccess || requestID == "" {
		t.Fatalf("unexpected success audit row action=%q actor=%q/%q target=%q/%q result=%q request=%q", action, actorType, actorID, targetType, targetID, result, requestID)
	}
	var meta map[string]any
	if err := json.Unmarshal([]byte(metaRaw), &meta); err != nil {
		t.Fatalf("decode audit metadata: %v", err)
	}
	if meta["scope"] != "tenant" || meta["target"] != modelAPITargetTenantConfig {
		t.Fatalf("audit metadata scope/target = %v", meta)
	}
	if before, _ := meta["before_version"].(float64); before != 0 {
		t.Fatalf("audit before_version = %v, want 0", meta["before_version"])
	}
	if after, _ := meta["after_version"].(float64); after != 1 {
		t.Fatalf("audit after_version = %v, want 1", meta["after_version"])
	}
	if count, _ := meta["changed_count"].(float64); count != 6 {
		t.Fatalf("audit changed_count = %v, want 6", meta["changed_count"])
	}
	for _, sensitive := range []string{"models.example.com", "Epic and story drafting", "model-a", "production"} {
		if strings.Contains(metaRaw, sensitive) {
			t.Fatalf("audit metadata leaked input value %q: %s", sensitive, metaRaw)
		}
	}

	// GET T returns the same projection and version.
	again := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{userID: adminID, tenantID: tenantID})).Want(http.StatusOK)
	assertModelAPIHeaders(t, again, `"1"`)
	var againResp modelapi.TenantConfigResponse
	again.JSON(&againResp)
	if !reflect.DeepEqual(againResp, createdResp) {
		t.Fatalf("GET after create = %+v, want %+v", againResp, createdResp)
	}

	// Same key, body and precondition replays without side effects.
	replay := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, replay, `"1"`)
	assertModelAPIResultVersion(t, replay, "1")
	var replayResp modelapi.TenantConfigResponse
	replay.JSON(&replayResp)
	if !reflect.DeepEqual(replayResp, createdResp) {
		t.Fatalf("replay projection = %+v, want %+v", replayResp, createdResp)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 1 {
		t.Fatalf("replay added audit rows: %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("replay changed root rows: %d", got)
	}

	// Same key with a different body is KEY_REUSED and writes nothing.
	var otherBody map[string]any
	if err := json.Unmarshal(body, &otherBody); err != nil {
		t.Fatal(err)
	}
	otherBody["environment"] = "staging"
	otherRaw, _ := json.Marshal(otherBody)
	reused := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: otherRaw, ifMatch: `"0"`, idemKey: key,
	})).Want(http.StatusConflict)
	assertModelAPIHeaders(t, reused, "")
	if ce := decodeModelAPIError(t, reused); ce.Code != modelapi.CodeKeyReused {
		t.Fatalf("reused key code = %s, want KEY_REUSED", ce.Code)
	}

	// Stale precondition and missing precondition are rejected without writes.
	stale := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionFailed)
	assertModelAPIHeaders(t, stale, "")
	if ce := decodeModelAPIError(t, stale); ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale precondition error = %+v", ce)
	}
	missing := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionRequired)
	if ce := decodeModelAPIError(t, missing); ce.Code != modelapi.CodePreconditionRequired || ce.Reason != nil {
		t.Fatalf("missing precondition error = %+v", ce)
	}

	// Decode and semantic validation rejections use the frozen error envelope.
	badBody := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: modelSample(t, "negative/put_tenant_missing_field.json"), ifMatch: `"1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, badBody); ce.Code != modelapi.CodeInvalidBody || ce.Field != "limits" || ce.Reason == nil || *ce.Reason != modelapi.ReasonInvalid {
		t.Fatalf("decode error = %+v", ce)
	}
	badProfile := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: modelSample(t, "negative/put_tenant_invalid_profile_id.json"), ifMatch: `"1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, badProfile); ce.Code != modelapi.CodeInvalidProfile || ce.Field != "profiles" || ce.Reason == nil || *ce.Reason != modelapi.ReasonInvalid {
		t.Fatalf("profile validation error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND rev=1`, tenantID); got != 1 {
		t.Fatalf("rejected puts changed config: %d", got)
	}

	// Rejections are recorded separately from the single success.
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2`, tenantID, modelAPIActionPutRejected); got != 5 {
		t.Fatalf("put rejection audit rows = %d, want 5", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 5 {
		t.Fatalf("denied put audit rows = %d, want 5", got)
	}
}

// modelSample keeps the sample path explicit at call sites where modelname is
// already taken by a loop variable.
func modelSample(t *testing.T, name string) []byte {
	t.Helper()
	return modelAPISample(t, name)
}

func TestModelAPIIdempotencyRecordStates(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	req, ce := modelapi.DecodePutTenantRequest(body)
	if ce != nil {
		t.Fatalf("decode sample: %v", ce)
	}
	digest := modelAPIRequestDigest(normalizePutTenantRequest(req), `"0"`)
	key := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, 'in_progress', now() + interval '1 hour')
	`, tenantID, adminID, modelAPITenantRouteScope, key, digest); err != nil {
		t.Fatalf("insert in-progress command: %v", err)
	}
	opts := modelAPIRequestOptions{userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key}

	inProgress := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, opts)).Want(http.StatusConflict)
	if errResp := decodeModelAPIError(t, inProgress); errResp.Code != modelapi.CodeInProgress || errResp.Reason != nil {
		t.Fatalf("in-progress error = %+v", errResp)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
		t.Fatalf("tenant_model_config rows after in-progress = %d, want 0", got)
	}

	// Once the 24h record expires it no longer blocks a fresh execution.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE model_command SET expires_at = now() - interval '1 hour'
		WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid
	`, tenantID, adminID, modelAPITenantRouteScope, key); err != nil {
		t.Fatalf("expire command: %v", err)
	}
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, opts)).Want(http.StatusOK)
	assertModelAPIHeaders(t, created, `"1"`)
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=1`, tenantID, adminID, modelAPITenantRouteScope, key); got != 1 {
		t.Fatalf("succeeded command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
		t.Fatalf("rejection audit rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionCreated); got != 1 {
		t.Fatalf("success audit rows = %d, want 1", got)
	}
}

func TestModelAPIConcurrentFirstCreateSingleWinner(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")

	type result struct {
		status        int
		etag          string
		resultVersion string
		body          []byte
	}
	keys := []string{uuid.NewString(), uuid.NewString()}
	results := make([]result, len(keys))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, key := range keys {
		wg.Add(1)
		go func(i int, key string) {
			defer wg.Done()
			req := newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
				userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key,
			})
			rec := httptest.NewRecorder()
			<-start
			testHandler.PutTenantModelAPI(rec, req)
			results[i] = result{
				status:        rec.Code,
				etag:          rec.Header().Get("ETag"),
				resultVersion: rec.Header().Get(modelAPIIdempotencyResultVersionHeader),
				body:          rec.Body.Bytes(),
			}
		}(i, key)
	}
	close(start)
	wg.Wait()

	statuses := []int{results[0].status, results[1].status}
	sort.Ints(statuses)
	if statuses[0] != http.StatusOK || statuses[1] != http.StatusPreconditionFailed {
		t.Fatalf("concurrent first-create statuses = %v, want [200 412]; bodies: %s | %s", statuses, results[0].body, results[1].body)
	}
	winnerIndex := 0
	if results[1].status == http.StatusOK {
		winnerIndex = 1
	}
	if results[winnerIndex].etag != `"1"` {
		t.Fatalf("winner ETag = %q, want \"1\"", results[winnerIndex].etag)
	}
	if results[winnerIndex].resultVersion != "1" {
		t.Fatalf("winner %s = %q, want 1", modelAPIIdempotencyResultVersionHeader, results[winnerIndex].resultVersion)
	}
	var winner modelapi.TenantConfigResponse
	if err := json.Unmarshal(results[winnerIndex].body, &winner); err != nil {
		t.Fatalf("decode winner: %v", err)
	}
	if err := modelapi.ValidateTenantConfigResponse(winner); err != nil {
		t.Fatalf("winner projection invalid: %v", err)
	}
	loser := results[1-winnerIndex]
	var loserErr modelapi.ErrorResponse
	if err := json.Unmarshal(loser.body, &loserErr); err != nil {
		t.Fatalf("decode loser: %v", err)
	}
	if err := modelapi.ValidateErrorResponse(loserErr); err != nil {
		t.Fatalf("loser error envelope invalid: %v", err)
	}
	if loserErr.Code != modelapi.CodeRevConflict || loserErr.Reason == nil || *loserErr.Reason != modelapi.ReasonStale {
		t.Fatalf("loser error = %+v", loserErr)
	}

	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("root rows after concurrent create = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid AND deleted_at IS NULL`, tenantID); got != 2 {
		t.Fatalf("profile rows after concurrent create = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionCreated); got != 1 {
		t.Fatalf("success audit rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
		t.Fatalf("rejected audit rows = %d, want 1", got)
	}
}

func TestModelAPITenantPermissionMatrix(t *testing.T) {
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	cases := []struct {
		name       string
		targetRole string
		targetStat string
		platform   bool
		agent      bool
		outsider   bool
		noAuth     bool
		wantGet    int
		wantPut    int
	}{
		{name: "tenant_admin_without_workspace", targetRole: "admin", targetStat: "active", wantGet: 200, wantPut: 200},
		{name: "tenant_member", targetRole: "member", targetStat: "active", wantGet: 403, wantPut: 403},
		{name: "tenant_guest", targetRole: "guest", targetStat: "active", wantGet: 403, wantPut: 403},
		{name: "restricted_admin", targetRole: "admin", targetStat: "restricted", wantGet: 403, wantPut: 403},
		{name: "removed_admin", targetRole: "admin", targetStat: "removed", wantGet: 403, wantPut: 403},
		{name: "platform_admin_only", platform: true, wantGet: 404, wantPut: 404},
		{name: "agent", agent: true, wantGet: 403, wantPut: 403},
		{name: "cross_tenant_outsider", outsider: true, wantGet: 404, wantPut: 404},
		{name: "unauthenticated", noAuth: true, wantGet: 401, wantPut: 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tenantID, adminID := newModelAPITenant(t)
			targetID := adminID
			switch {
			case tc.platform:
				targetID = newModelAPIPlatformAdmin(t)
			case tc.outsider:
				_, targetID = newModelAPITenant(t)
			case tc.targetRole != "":
				targetID = newModelAPIUserWithTenantRole(t, tenantID, tc.targetRole, tc.targetStat)
			}
			headers := map[string]string{}
			if tc.agent {
				headers["X-Actor-Source"] = "task_token"
				headers["X-Agent-ID"] = uuid.NewString()
			}

			read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, headers: headers, noAuth: tc.noAuth,
			})).Want(tc.wantGet)
			assertModelAPIHeaders(t, read, "")
			if tc.wantGet == 200 {
				var out modelapi.TenantConfigResponse
				read.JSON(&out)
				if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
					t.Fatalf("allowed GET T invalid: %v", err)
				}
			} else {
				ce := decodeModelAPIError(t, read)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.wantGet {
					t.Fatalf("error code %s does not map to status %d", ce.Code, tc.wantGet)
				}
			}

			put := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
				headers: headers, noAuth: tc.noAuth,
			})).Want(tc.wantPut)
			assertModelAPIHeaders(t, put, "")
			if tc.wantPut == 200 {
				assertModelAPIResultVersion(t, put, "1")
			}
			if tc.wantPut == 200 {
				var out modelapi.TenantConfigResponse
				put.JSON(&out)
				if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
					t.Fatalf("allowed PUT T invalid: %v", err)
				}
			} else {
				ce := decodeModelAPIError(t, put)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.wantPut {
					t.Fatalf("error code %s does not map to status %d", ce.Code, tc.wantPut)
				}
			}

			if tc.wantPut == 200 {
				if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
					t.Fatalf("authorized create root rows = %d, want 1", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionCreated); got != 1 {
					t.Fatalf("authorized create audit rows = %d, want 1", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2`, tenantID, modelAPIActionPutRejected); got != 0 {
					t.Fatalf("authorized create produced rejected audit rows = %d", got)
				}
			} else {
				if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
					t.Fatalf("unauthorized create wrote root rows = %d", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
					t.Fatalf("unauthorized create wrote profiles = %d", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
					t.Fatalf("unauthorized create wrote commands = %d", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
					t.Fatalf("unauthorized create wrote outbox = %d", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
					t.Fatalf("unauthorized create denied audit rows = %d, want 1", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 0 {
					t.Fatalf("unauthorized create wrote success audit rows = %d", got)
				}
			}
		})
	}

	t.Run("tenant_hint_mismatch", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		headers := map[string]string{"X-Tenant-ID": uuid.NewString()}
		read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, headers: headers,
		})).Want(http.StatusForbidden)
		if ce := decodeModelAPIError(t, read); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("GET T mismatch error = %+v", ce)
		}
		put := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(), headers: headers,
		})).Want(http.StatusForbidden)
		if ce := decodeModelAPIError(t, put); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("PUT T mismatch error = %+v", ce)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("mismatch wrote root rows = %d", got)
		}
	})

	t.Run("workspace_owner_admin_without_tenant_admin_direct_T", func(t *testing.T) {
		tenantID, _ := newModelAPITenant(t)
		owner := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
		wsAdmin := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
		wsID := newModelAPIWorkspace(t, tenantID, "ws-t-matrix", map[string]string{
			owner:   "owner",
			wsAdmin: "admin",
		})
		for _, tc := range []struct {
			name   string
			userID string
		}{
			{name: "workspace_owner", userID: owner},
			{name: "workspace_admin", userID: wsAdmin},
		} {
			t.Run(tc.name, func(t *testing.T) {
				// The caller has W read access but no tenant admin role.
				w := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
					userID: tc.userID, workspace: wsID,
				})).Want(http.StatusOK)
				assertModelAPIHeaders(t, w, `"0-0"`)
				readT := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
					userID: tc.userID, tenantID: tenantID,
				})).Want(http.StatusForbidden)
				if ce := decodeModelAPIError(t, readT); ce.Code != modelapi.CodeForbidden {
					t.Fatalf("GET T error = %+v", ce)
				}
				putT := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
					userID: tc.userID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
				})).Want(http.StatusForbidden)
				if ce := decodeModelAPIError(t, putT); ce.Code != modelapi.CodeForbidden {
					t.Fatalf("PUT T error = %+v", ce)
				}
			})
		}
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("workspace admin direct T wrote root rows = %d", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("workspace admin direct T wrote profiles = %d", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("workspace admin direct T wrote commands = %d", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("workspace admin direct T wrote outbox = %d", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 2 {
			t.Fatalf("workspace admin direct T put denials = %d, want 2", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionTenantReadDeny); got != 2 {
			t.Fatalf("workspace admin direct T read denials = %d, want 2", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 0 {
			t.Fatalf("workspace admin direct T success audits = %d, want 0", got)
		}
	})
}

func TestModelAPIWorkspacePermissionMatrix(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	owner := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsAdminUser := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsMember := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsGuest := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	guestOwner := newModelAPIUserWithTenantRole(t, tenantID, "guest", "active")
	restrictedOwner := newModelAPIUserWithTenantRole(t, tenantID, "member", "restricted")
	platformAdmin := newModelAPIPlatformAdmin(t)
	_, outsider := newModelAPITenant(t)

	wsID := newModelAPIWorkspace(t, tenantID, "ws-matrix", map[string]string{
		owner:           "owner",
		wsAdminUser:     "admin",
		wsMember:        "member",
		wsGuest:         "guest",
		guestOwner:      "owner",
		restrictedOwner: "owner",
		outsider:        "owner", // cross-tenant member row without tenant membership
	})

	cases := []struct {
		name    string
		userID  string
		want    int
		headers map[string]string
		auth    bool
	}{
		{name: "workspace_owner_tenant_member", userID: owner, want: 200, auth: true},
		{name: "workspace_admin_tenant_member", userID: wsAdminUser, want: 200, auth: true},
		{name: "tenant_admin_no_workspace", userID: adminID, want: 403, auth: true},
		{name: "tenant_guest_workspace_owner", userID: guestOwner, want: 403, auth: true},
		{name: "workspace_member", userID: wsMember, want: 403, auth: true},
		{name: "workspace_guest", userID: wsGuest, want: 403, auth: true},
		{name: "restricted_tenant_member_owner", userID: restrictedOwner, want: 403, auth: true},
		{name: "cross_tenant_outsider", userID: outsider, want: 404, auth: true},
		{name: "platform_admin_only", userID: platformAdmin, want: 404, auth: true},
		{name: "agent_actor", userID: owner, want: 403, auth: true, headers: map[string]string{"X-Actor-Source": "task_token", "X-Agent-ID": uuid.NewString()}},
		{name: "tenant_hint_mismatch", userID: owner, want: 403, auth: true, headers: map[string]string{"X-Tenant-ID": uuid.NewString()}},
		{name: "unauthenticated", userID: "", want: 401, auth: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
				userID: tc.userID, workspace: wsID, headers: tc.headers, noAuth: !tc.auth,
			})).Want(tc.want)
			assertModelAPIHeaders(t, resp, "")
			if tc.want == 200 {
				assertModelAPIHeaders(t, resp, `"0-0"`)
				var out modelapi.WorkspaceConfigResponse
				resp.JSON(&out)
				if err := modelapi.ValidateWorkspaceConfigResponse(out); err != nil {
					t.Fatalf("allowed GET W invalid: %v", err)
				}
				if !reflect.DeepEqual(out, modelapi.UnconfiguredWorkspaceResponse()) {
					t.Fatalf("unconfigured W = %+v, want %+v", out, modelapi.UnconfiguredWorkspaceResponse())
				}
				raw := resp.Map()
				if _, ok := raw["secret_configured"]; ok {
					t.Fatal("W projection must omit secret_configured")
				}
				if _, ok := raw["egress_permit"]; ok {
					t.Fatal("W projection must omit egress_permit")
				}
			} else {
				ce := decodeModelAPIError(t, resp)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.want {
					t.Fatalf("error code %s does not map to status %d", ce.Code, tc.want)
				}
			}
		})
	}
	// Matching X-Tenant-ID header remains allowed.
	matching := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, headers: map[string]string{"X-Tenant-ID": tenantID},
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, matching, `"0-0"`)
	// The denied workspace reads are recorded as model_api denials.
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionWSReadDenied); got < 8 {
		t.Fatalf("workspace read denied audit rows = %d, want at least 8", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 0 {
		t.Fatalf("unexpected success audit rows = %d", got)
	}
}

func TestModelAPIIdempotentReplayPreservesOriginalResultVersion(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	createBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	createKey := uuid.NewString()
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: createBody, ifMatch: `"0"`, idemKey: createKey,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, created, `"1"`)
	assertModelAPIResultVersion(t, created, "1")
	var createdResp modelapi.TenantConfigResponse
	created.JSON(&createdResp)
	if err := modelapi.ValidateTenantConfigResponse(createdResp); err != nil {
		t.Fatalf("created projection invalid: %v", err)
	}
	if createdResp.Rev != 1 || createdResp.Generation < 1 {
		t.Fatalf("created versions = %+v", createdResp)
	}

	updateKey := uuid.NewString()
	updated := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: updateBody, ifMatch: `"1"`, idemKey: updateKey,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, updated, `"2"`)
	assertModelAPIResultVersion(t, updated, "2")
	var updatedResp modelapi.TenantConfigResponse
	updated.JSON(&updatedResp)
	if err := modelapi.ValidateTenantConfigResponse(updatedResp); err != nil {
		t.Fatalf("updated projection invalid: %v", err)
	}
	if updatedResp.Rev != 2 || updatedResp.Generation <= createdResp.Generation {
		t.Fatalf("updated versions = %+v, created generation = %d", updatedResp, createdResp.Generation)
	}

	var updatedAtBefore string
	if err := testPool.QueryRow(context.Background(), `SELECT updated_at::text FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&updatedAtBefore); err != nil {
		t.Fatalf("read updated_at: %v", err)
	}
	successAuditBefore := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID)
	modelAuditBefore := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID)
	outboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID)
	commandBefore := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	if successAuditBefore != 2 || modelAuditBefore != 2 || outboxBefore != 2 || commandBefore != 2 {
		t.Fatalf("unexpected baseline audit=%d/%d outbox=%d commands=%d, want 2 each", successAuditBefore, modelAuditBefore, outboxBefore, commandBefore)
	}

	// Replay the original first-create key, body and precondition after the
	// config advanced to rev 2. The body and ETag describe the current rev 2
	// projection, while the header carries the original command result version 1.
	replay := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: createBody, ifMatch: `"0"`, idemKey: createKey,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, replay, `"2"`)
	assertModelAPIResultVersion(t, replay, "1")
	var replayResp modelapi.TenantConfigResponse
	replay.JSON(&replayResp)
	if err := modelapi.ValidateTenantConfigResponse(replayResp); err != nil {
		t.Fatalf("replayed projection invalid: %v", err)
	}
	if replayResp.Rev != 2 || replayResp.Generation != updatedResp.Generation {
		t.Fatalf("replayed projection versions = rev %d gen %d, want rev 2 gen %d", replayResp.Rev, replayResp.Generation, updatedResp.Generation)
	}
	if !reflect.DeepEqual(replayResp, updatedResp) {
		t.Fatalf("replay projection = %+v, want current projection %+v", replayResp, updatedResp)
	}

	var updatedAtAfter string
	if err := testPool.QueryRow(context.Background(), `SELECT updated_at::text FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&updatedAtAfter); err != nil {
		t.Fatalf("read updated_at after replay: %v", err)
	}
	if updatedAtAfter != updatedAtBefore {
		t.Fatalf("replay changed config updated_at: %q -> %q", updatedAtBefore, updatedAtAfter)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != successAuditBefore {
		t.Fatalf("replay changed success audits: %d -> %d", successAuditBefore, got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != modelAuditBefore {
		t.Fatalf("replay added audit rows: %d -> %d", modelAuditBefore, got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2`, tenantID, modelAPIActionNoop); got != 0 {
		t.Fatalf("replay wrote noop audit rows = %d, want 0", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore {
		t.Fatalf("replay changed outbox rows: %d -> %d", outboxBefore, got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore {
		t.Fatalf("replay changed command rows: %d -> %d", commandBefore, got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=1`, tenantID, adminID, modelAPITenantRouteScope, createKey); got != 1 {
		t.Fatalf("original command result_version changed, rows matching = %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND rev=2`, tenantID); got != 1 {
		t.Fatalf("replay changed root rev: %d", got)
	}
}

func TestModelAPIPutRechecksAuthorizationUnderLock(t *testing.T) {
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	ctx := context.Background()

	assertNoModelAPIBusinessWrites := func(t *testing.T, tenantID string) {
		t.Helper()
		for _, q := range []struct {
			name string
			sql  string
		}{
			{"tenant_model_config", `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`},
			{"tenant_model_profile", `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid`},
			{"model_command", `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`},
			{"model_change_outbox", `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`},
		} {
			if got := modelAPICount(t, q.sql, tenantID); got != 0 {
				t.Fatalf("%s rows = %d, want 0", q.name, got)
			}
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 0 {
			t.Fatalf("success audit rows = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
			t.Fatalf("put rejection audit rows = %d, want 1", got)
		}
	}

	lockHeldBy := func(t *testing.T, tenantID string) pgx.Tx {
		t.Helper()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin lock holder: %v", err)
		}
		t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
		var lockedID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&lockedID); err != nil {
			t.Fatalf("lock tenant row: %v", err)
		}
		return tx
	}

	t.Run("first_create_revoked_while_waiting_for_lock", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, read, `"0"`)

		lockTx := lockHeldBy(t, tenantID)
		done := beginModelAPIPut(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
		})
		waitForModelAPILockWaiter(t)
		if _, err := lockTx.Exec(ctx, `
			UPDATE tenant_membership SET status='removed', left_at=now(), updated_at=now()
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, tenantID, adminID); err != nil {
			t.Fatalf("revoke tenant admin while PUT waits: %v", err)
		}
		if err := lockTx.Commit(ctx); err != nil {
			t.Fatalf("commit revocation: %v", err)
		}
		rec := awaitModelAPIPut(t, done)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("PUT after waited revocation = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		if got := rec.Header().Get("ETag"); got != "" {
			t.Errorf("ETag = %q, want empty on rejection", got)
		}
		if got := rec.Header().Get(modelAPIIdempotencyResultVersionHeader); got != "" {
			t.Errorf("%s = %q, want empty on rejection", modelAPIIdempotencyResultVersionHeader, got)
		}
		if ce := decodeModelAPIRecorderError(t, rec); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("error = %+v, want FORBIDDEN", ce)
		}
		assertNoModelAPIBusinessWrites(t, tenantID)
	})

	t.Run("first_create_suspended_while_waiting_for_lock", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, read, `"0"`)

		lockTx := lockHeldBy(t, tenantID)
		done := beginModelAPIPut(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
		})
		waitForModelAPILockWaiter(t)
		if _, err := lockTx.Exec(ctx, `
			UPDATE tenant SET status='suspended', suspended_at=now(), updated_at=now()
			WHERE id=$1::uuid
		`, tenantID); err != nil {
			t.Fatalf("suspend tenant while PUT waits: %v", err)
		}
		if err := lockTx.Commit(ctx); err != nil {
			t.Fatalf("commit suspension: %v", err)
		}
		rec := awaitModelAPIPut(t, done)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("PUT after waited suspension = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if ce := decodeModelAPIRecorderError(t, rec); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("error = %+v, want FORBIDDEN", ce)
		}
		assertNoModelAPIBusinessWrites(t, tenantID)
	})

	t.Run("replay_revoked_while_waiting_for_lock", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		key := uuid.NewString()
		created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, created, `"1"`)
		assertModelAPIResultVersion(t, created, "1")

		lockTx := lockHeldBy(t, tenantID)
		done := beginModelAPIPut(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: key,
		})
		waitForModelAPILockWaiter(t)
		if _, err := lockTx.Exec(ctx, `
			UPDATE tenant_membership SET role='member', updated_at=now()
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, tenantID, adminID); err != nil {
			t.Fatalf("demote tenant admin while replay waits: %v", err)
		}
		if err := lockTx.Commit(ctx); err != nil {
			t.Fatalf("commit demotion: %v", err)
		}
		rec := awaitModelAPIPut(t, done)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("replay after waited revocation = %d %s, want 403", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("ETag"); got != "" {
			t.Errorf("ETag = %q, want empty on rejection", got)
		}
		if ce := decodeModelAPIRecorderError(t, rec); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("error = %+v, want FORBIDDEN", ce)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND rev=1`, tenantID); got != 1 {
			t.Fatalf("replay rejection changed config root rows = %d, want 1", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid AND deleted_at IS NULL`, tenantID); got != 2 {
			t.Fatalf("replay rejection changed profiles = %d, want 2", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND status='succeeded' AND result_version=1`, tenantID); got != 1 {
			t.Fatalf("replay rejection changed command rows = %d, want 1", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
			t.Fatalf("replay rejection changed outbox rows = %d, want 1", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionCreated); got != 1 {
			t.Fatalf("creation success audit rows = %d, want 1", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2`, tenantID, modelAPIActionNoop); got != 0 {
			t.Fatalf("replay rejection wrote noop audits = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
			t.Fatalf("replay rejection audit rows = %d, want 1", got)
		}
	})

	t.Run("read_then_revoke_rejects_old_session", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		read := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, read, `"0"`)
		if _, err := testPool.Exec(ctx, `
			UPDATE tenant_membership SET status='removed', left_at=now(), updated_at=now()
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, tenantID, adminID); err != nil {
			t.Fatalf("revoke tenant admin after read: %v", err)
		}
		put := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
		})).Want(http.StatusForbidden)
		if ce := decodeModelAPIError(t, put); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("PUT after read+revoke error = %+v", ce)
		}
		readAfter := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusForbidden)
		if ce := decodeModelAPIError(t, readAfter); ce.Code != modelapi.CodeForbidden {
			t.Fatalf("GET after read+revoke error = %+v", ce)
		}
		assertNoModelAPIBusinessWrites(t, tenantID)
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionTenantReadDeny); got != 1 {
			t.Fatalf("tenant read denial audit rows = %d, want 1", got)
		}
	})

	t.Run("workspace_management_revoked_reread_denied", func(t *testing.T) {
		for _, initialRole := range []string{"owner", "admin"} {
			t.Run(initialRole, func(t *testing.T) {
				tenantID, _ := newModelAPITenant(t)
				userID := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
				wsID := newModelAPIWorkspace(t, tenantID, "ws-revoke-"+initialRole, map[string]string{userID: initialRole})
				before := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
					userID: userID, workspace: wsID,
				})).Want(http.StatusOK)
				assertModelAPIHeaders(t, before, `"0-0"`)
				if _, err := testPool.Exec(ctx, `
					UPDATE member SET role='member' WHERE workspace_id=$1::uuid AND user_id=$2::uuid
				`, wsID, userID); err != nil {
					t.Fatalf("demote workspace manager: %v", err)
				}
				after := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
					userID: userID, workspace: wsID,
				})).Want(http.StatusForbidden)
				assertModelAPIHeaders(t, after, "")
				if ce := decodeModelAPIError(t, after); ce.Code != modelapi.CodeForbidden {
					t.Fatalf("GET W after workspace demotion error = %+v", ce)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionWSReadDenied); got != 1 {
					t.Fatalf("workspace read denial audit rows = %d, want 1", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 0 {
					t.Fatalf("workspace read success audit rows = %d, want 0", got)
				}
			})
		}
	})
}

func TestModelAPITenantAdminWithoutWorkspaceLacksProjectAccess(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	owner := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, "ws-project-access", map[string]string{owner: "owner"})
	membersProject := dbfx.Project(t, "model api members project "+uuid.NewString()[:6], testutil.Cols{
		"workspace_id": wsID,
		"visibility":   "members",
	})
	workspaceProject := dbfx.Project(t, "model api workspace project "+uuid.NewString()[:6], testutil.Cols{
		"workspace_id": wsID,
	})

	readMembersProject := func() int {
		req := newRequest(http.MethodGet, "/api/projects/"+membersProject, nil)
		req.Header.Set("X-User-ID", adminID)
		req.Header.Set("X-Workspace-ID", wsID)
		req.Header.Set("X-Tenant-ID", tenantID)
		req = withURLParam(req, "id", membersProject)
		rec := httptest.NewRecorder()
		testHandler.GetProject(rec, req)
		return rec.Code
	}
	canAccessWorkspaceProject := func() bool {
		ctx := context.Background()
		var tenantStatus, tenantRole, membershipStatus, wsRole, visibility string
		var legacy bool
		err := testPool.QueryRow(ctx, `
			SELECT t.status, tm.role, tm.status,
			       COALESCE((SELECT m.role FROM member m WHERE m.workspace_id=$2::uuid AND m.user_id=$3::uuid), ''),
			       p.visibility, p.legacy_access
			FROM tenant t
			JOIN tenant_membership tm ON tm.tenant_id = t.id AND tm.user_id = $3::uuid
			JOIN project p ON p.id = $4::uuid AND p.workspace_id = $2::uuid
			WHERE t.id = $1::uuid
		`, tenantID, wsID, adminID, workspaceProject).Scan(&tenantStatus, &tenantRole, &membershipStatus, &wsRole, &visibility, &legacy)
		if err != nil {
			t.Fatalf("load project access facts: %v", err)
		}
		return authz.CanAccessProject(
			authz.Actor{UserID: adminID, ActorType: authz.ActorUser},
			authz.TenantScope{TenantID: tenantID, Status: tenantStatus, Role: tenantRole, MembershipStatus: membershipStatus},
			authz.WorkspaceScope{WorkspaceID: wsID, Role: wsRole},
			authz.ProjectScope{ProjectID: workspaceProject, WorkspaceID: wsID, Visibility: visibility, LegacyAccess: legacy},
		)
	}
	assertNoProjectAccess := func(stage string) {
		t.Helper()
		if got := readMembersProject(); got != http.StatusNotFound {
			t.Fatalf("%s: GET members project = %d, want 404", stage, got)
		}
		if canAccessWorkspaceProject() {
			t.Fatalf("%s: tenant admin without workspace can access workspace project", stage)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, wsID, adminID); got != 0 {
			t.Fatalf("%s: tenant admin gained workspace membership rows = %d", stage, got)
		}
	}

	assertNoProjectAccess("before first create")
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertNoProjectAccess("after first create")
}

func TestModelAPIFourProjectsShareGenerationAndOtherTenantUnchanged(t *testing.T) {
	// Tenant U has its own configured root; tenant T's first create must not
	// change it.
	tenantU, adminU := newModelAPITenant(t)
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	createdU := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminU, tenantID: tenantU, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	var beforeU modelapi.TenantConfigResponse
	createdU.JSON(&beforeU)

	tenantT, adminT := newModelAPITenant(t)
	owner := newModelAPIUserWithTenantRole(t, tenantT, "member", "active")
	workspaces := make([]string, 0, 4)
	for _, prefix := range []string{"ws-a", "ws-b", "ws-c", "ws-d"} {
		wsID := newModelAPIWorkspace(t, tenantT, prefix, map[string]string{owner: "owner"})
		workspaces = append(workspaces, wsID)
		dbfx.Project(t, prefix+" project "+uuid.NewString()[:6], testutil.Cols{"workspace_id": wsID})
	}
	var projectWorkspaces []string
	rows, err := testPool.Query(context.Background(), `
		SELECT w.id::text
		FROM project p
		JOIN workspace w ON w.id = p.workspace_id
		WHERE p.workspace_id = ANY($1::uuid[])
		ORDER BY w.id
	`, workspaces)
	if err != nil {
		t.Fatalf("list projects: %v", err)
	}
	for rows.Next() {
		var wid string
		if err := rows.Scan(&wid); err != nil {
			t.Fatalf("scan project workspace: %v", err)
		}
		projectWorkspaces = append(projectWorkspaces, wid)
	}
	rows.Close()
	if len(projectWorkspaces) != 4 {
		t.Fatalf("project rows = %d, want 4", len(projectWorkspaces))
	}

	createdT := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminT, tenantID: tenantT, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	var createdTResp modelapi.TenantConfigResponse
	createdT.JSON(&createdTResp)
	if createdTResp.Generation < 1 {
		t.Fatalf("tenant T generation = %d, want positive", createdTResp.Generation)
	}

	for i, wid := range projectWorkspaces {
		resp := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
			userID: owner, workspace: wid,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, resp, `"1-0"`)
		var out modelapi.WorkspaceConfigResponse
		resp.JSON(&out)
		if err := modelapi.ValidateWorkspaceConfigResponse(out); err != nil {
			t.Fatalf("project %d W projection invalid: %v", i, err)
		}
		if !out.Configured || out.Rev != 1 || out.Generation != createdTResp.Generation {
			t.Fatalf("project %d W version = rev %d gen %d, want rev 1 gen %d", i, out.Rev, out.Generation, createdTResp.Generation)
		}
		if out.Enabled || out.Available || out.Reason == nil || *out.Reason != modelapi.ReasonDisabled {
			t.Fatalf("project %d W state = %+v, want created disabled", i, out)
		}
		if out.ChoiceRev != 0 || len(out.Choices) != 0 || len(out.InvalidSteps) != 0 {
			t.Fatalf("project %d W initial choices = %+v", i, out)
		}
	}

	// Tenant U's projection is unchanged.
	afterU := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminU, tenantID: tenantU,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, afterU, `"1"`)
	var afterUResp modelapi.TenantConfigResponse
	afterU.JSON(&afterUResp)
	if !reflect.DeepEqual(afterUResp, beforeU) {
		t.Fatalf("tenant U projection changed: %+v -> %+v", beforeU, afterUResp)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantU); got != 1 {
		t.Fatalf("tenant U root rows = %d, want 1", got)
	}
}

func TestModelAPIWorkspaceProjectionFiltersAndInvalidChoice(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	owner := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, "ws-proj", map[string]string{owner: "owner"})

	payload := map[string]any{
		"base_url":      "https://models.example.com/v1",
		"environment":   "production",
		"egress_permit": true,
		"limits": map[string]any{
			"max_concurrency": 8, "max_requests_per_minute": 120, "max_cost_per_call_micros": 50000,
		},
		"default_profiles": map[string]any{"epic": "p1", "story": "p1", "issue": "p2"},
		"profiles": []any{
			map[string]any{"id": "p1", "label": "Epic and story", "model": "model-a", "steps": []string{"epic", "story"}, "enabled": true, "max_input_bytes": 200000, "max_output_tokens": 4096, "max_cost_per_call_micros": 20000},
			map[string]any{"id": "p2", "label": "Issue", "model": "model-b", "steps": []string{"issue"}, "enabled": true, "max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000},
			map[string]any{"id": "p3", "label": "Disabled", "model": "model-c", "steps": []string{"issue"}, "enabled": false, "max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000},
		},
	}
	body, _ := json.Marshal(payload)
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	var createdResp modelapi.TenantConfigResponse
	created.JSON(&createdResp)
	if createdResp.Enabled || createdResp.Available || createdResp.Reason == nil || *createdResp.Reason != modelapi.ReasonDisabled {
		t.Fatalf("created projection should be disabled: %+v", createdResp)
	}
	if len(createdResp.Profiles) != 3 {
		t.Fatalf("T profiles = %d, want 3", len(createdResp.Profiles))
	}

	// Simulate an enabled saved state with a credential version and a workspace
	// explicit choice that points at an enabled profile not supporting the step.
	secretVersion := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET enabled=true, secret_version=$2::uuid WHERE tenant_id=$1::uuid
	`, tenantID, secretVersion); err != nil {
		t.Fatalf("enable tenant config: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO workspace_model_choice (tenant_id, workspace_id, choice_rev, updated_by)
		VALUES ($1::uuid, $2::uuid, 3, $3::uuid)
	`, tenantID, wsID, adminID); err != nil {
		t.Fatalf("insert workspace choice header: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
		VALUES ($1::uuid, $2::uuid, 'epic', 'p2')
	`, tenantID, wsID); err != nil {
		t.Fatalf("insert workspace choice item: %v", err)
	}

	tenantResp := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, tenantResp, `"1"`)
	var tOut modelapi.TenantConfigResponse
	tenantResp.JSON(&tOut)
	if err := modelapi.ValidateTenantConfigResponse(tOut); err != nil {
		t.Fatalf("configured T projection invalid: %v", err)
	}
	if !tOut.Enabled || !tOut.Available || tOut.Reason != nil || !tOut.EgressPermit || !tOut.SecretConfigured {
		t.Fatalf("configured T state = %+v", tOut)
	}

	wsResp := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, wsResp, `"1-3"`)
	var wOut modelapi.WorkspaceConfigResponse
	wsResp.JSON(&wOut)
	if err := modelapi.ValidateWorkspaceConfigResponse(wOut); err != nil {
		t.Fatalf("configured W projection invalid: %v", err)
	}
	if !wOut.Configured || !wOut.Enabled || !wOut.Available || wOut.Reason != nil {
		t.Fatalf("configured W state = %+v", wOut)
	}
	if wOut.Rev != 1 || wOut.Generation != createdResp.Generation || wOut.ChoiceRev != 3 {
		t.Fatalf("configured W versions = rev %d gen %d choice %d", wOut.Rev, wOut.Generation, wOut.ChoiceRev)
	}
	if len(wOut.Profiles) != 2 || wOut.Profiles[0].ID != "p1" || wOut.Profiles[1].ID != "p2" {
		t.Fatalf("W profiles must list only enabled profiles: %+v", wOut.Profiles)
	}
	if len(wOut.Choices) != 1 || wOut.Choices["epic"] != "p2" {
		t.Fatalf("W choices = %+v, want epic->p2", wOut.Choices)
	}
	if !reflect.DeepEqual(wOut.InvalidSteps, []string{"epic"}) {
		t.Fatalf("W invalid_steps = %v, want [epic]", wOut.InvalidSteps)
	}
	rawW := wsResp.Map()
	for _, forbidden := range []string{"secret_configured", "egress_permit"} {
		if _, ok := rawW[forbidden]; ok {
			t.Fatalf("W projection leaked management field %q", forbidden)
		}
	}
	if _, leaked := rawW["secret_version"]; leaked {
		t.Fatal("W projection leaked secret_version")
	}
}

func TestModelAPIConfiguredAvailabilityReasons(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	payload := map[string]any{
		"base_url":      "https://models.example.com/v1",
		"environment":   "production",
		"egress_permit": true,
		"limits": map[string]any{
			"max_concurrency": 8, "max_requests_per_minute": 120, "max_cost_per_call_micros": 50000,
		},
		"default_profiles": map[string]any{"epic": "p1", "story": "p1", "issue": "p1"},
		"profiles": []any{
			map[string]any{"id": "p1", "label": "All", "model": "model-a", "steps": []string{"epic", "story", "issue"}, "enabled": true, "max_input_bytes": 200000, "max_output_tokens": 4096, "max_cost_per_call_micros": 20000},
		},
	}
	body, _ := json.Marshal(payload)
	testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)

	readT := func() modelapi.TenantConfigResponse {
		t.Helper()
		resp := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusOK)
		var out modelapi.TenantConfigResponse
		resp.JSON(&out)
		if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
			t.Fatalf("T projection invalid: %v", err)
		}
		return out
	}

	// Enabled with egress but no secret -> NO_SECRET.
	if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET enabled=true WHERE tenant_id=$1::uuid`, tenantID); err != nil {
		t.Fatal(err)
	}
	if out := readT(); out.Available || out.Reason == nil || *out.Reason != modelapi.ReasonNoSecret {
		t.Fatalf("no-secret state = %+v", out)
	}
	// Enabled and secret configured but egress revoked -> POLICY_DENIED.
	secretVersion := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET egress_permit=false, secret_version=$2::uuid WHERE tenant_id=$1::uuid
	`, tenantID, secretVersion); err != nil {
		t.Fatal(err)
	}
	if out := readT(); out.Available || out.Reason == nil || *out.Reason != modelapi.ReasonPolicyDenied {
		t.Fatalf("policy-denied state = %+v", out)
	}
	// Enabled with permit and secret -> available.
	if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET egress_permit=true WHERE tenant_id=$1::uuid`, tenantID); err != nil {
		t.Fatal(err)
	}
	if out := readT(); !out.Available || out.Reason != nil {
		t.Fatalf("available state = %+v", out)
	}
	// Disabled takes precedence over missing secret and permit.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET enabled=false, egress_permit=false, secret_version=NULL WHERE tenant_id=$1::uuid
	`, tenantID); err != nil {
		t.Fatal(err)
	}
	if out := readT(); out.Available || out.Reason == nil || *out.Reason != modelapi.ReasonDisabled {
		t.Fatalf("disabled state = %+v", out)
	}
}

func TestModelAPIRoutesRespectControlPlaneMode(t *testing.T) {
	mount := func() http.Handler {
		h := testHandler
		r := chi.NewRouter()
		h.RegisterTenantSaaSRoutes(r)
		r.Route("/api/workspaces", func(r chi.Router) {
			r.Route("/{id}", func(r chi.Router) {
				h.RegisterTenantWorkspaceRoutes(r)
			})
		})
		return r
	}
	do := func(mode, method, path string) *httptest.ResponseRecorder {
		t.Setenv("MULTICA_TENANT_MODE", mode)
		rec := httptest.NewRecorder()
		mount().ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	tenantPath := "/api/tenants/" + uuid.NewString() + "/model-api"
	tenantStatePath := tenantPath + "/state"
	tenantSecretPath := tenantPath + "/secret"
	tenantTestPath := tenantPath + "/test"
	workspacePath := "/api/workspaces/" + uuid.NewString() + "/model-api"
	workspaceChoicesPath := workspacePath + "/choices"

	// Tenant mode: both routes reach the handler (401 without X-User-ID).
	if rec := do("tenant", http.MethodGet, tenantPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant GET T = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodPut, tenantPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant PUT T = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodPut, tenantStatePath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant PUT T/state = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodPut, tenantSecretPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant PUT T/secret = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodPost, tenantTestPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant POST T/test = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodGet, workspacePath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant GET W = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("tenant", http.MethodPut, workspaceChoicesPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("tenant PUT W/choices = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	// Dual mode: reads reach the handler; PUT is refused by the control-plane guard.
	if rec := do("dual", http.MethodGet, tenantPath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("dual GET T = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodGet, workspacePath); rec.Code != http.StatusUnauthorized {
		t.Fatalf("dual GET W = %d %s, want 401 from handler", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodPut, tenantPath); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tenant_mode_unavailable") {
		t.Fatalf("dual PUT T = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodPut, tenantStatePath); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tenant_mode_unavailable") {
		t.Fatalf("dual PUT T/state = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodPut, tenantSecretPath); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tenant_mode_unavailable") {
		t.Fatalf("dual PUT T/secret = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodPut, workspaceChoicesPath); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tenant_mode_unavailable") {
		t.Fatalf("dual PUT W/choices = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
	}
	if rec := do("dual", http.MethodPost, tenantTestPath); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "tenant_mode_unavailable") {
		t.Fatalf("dual POST T/test = %d %s, want 403 tenant_mode_unavailable", rec.Code, rec.Body.String())
	}
	// Legacy hides both route families.
	if rec := do("legacy", http.MethodGet, tenantPath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy GET T = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := do("legacy", http.MethodPut, tenantStatePath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy PUT T/state = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := do("legacy", http.MethodPut, tenantSecretPath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy PUT T/secret = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := do("legacy", http.MethodPost, tenantTestPath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy POST T/test = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := do("legacy", http.MethodGet, workspacePath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy GET W = %d %s, want 404", rec.Code, rec.Body.String())
	}
	if rec := do("legacy", http.MethodPut, workspaceChoicesPath); rec.Code != http.StatusNotFound {
		t.Fatalf("legacy PUT W/choices = %d %s, want 404", rec.Code, rec.Body.String())
	}
}

func TestModelAPIAvailabilityHelper(t *testing.T) {
	if available, reason := (&modelConfigState{}).availability(); available || reason == nil || *reason != modelapi.ReasonMissing {
		t.Fatalf("missing state = %v %v", available, reason)
	}
	root := &modelConfigRoot{Enabled: false}
	state := &modelConfigState{root: root}
	if available, reason := state.availability(); available || reason == nil || *reason != modelapi.ReasonDisabled {
		t.Fatalf("disabled state = %v %v", available, reason)
	}
	root.Enabled = true
	if available, reason := state.availability(); available || reason == nil || *reason != modelapi.ReasonPolicyDenied {
		t.Fatalf("no-egress state = %v %v", available, reason)
	}
	root.EgressPermit = true
	if available, reason := state.availability(); available || reason == nil || *reason != modelapi.ReasonNoSecret {
		t.Fatalf("no-secret state = %v %v", available, reason)
	}
	root.SecretConfigured = true
	if available, reason := state.availability(); available || reason == nil || *reason != modelapi.ReasonInvalid {
		t.Fatalf("invalid-defaults state = %v %v", available, reason)
	}
	state.profiles = []modelapi.Profile{{
		ID: "p1", Enabled: true, Steps: []string{"epic", "story", "issue"},
	}}
	root.DefaultProfiles = map[string]string{"epic": "p1", "story": "p1", "issue": "p1"}
	if available, reason := state.availability(); !available || reason != nil {
		t.Fatalf("available state = %v %v", available, reason)
	}
}

func TestModelAPIRequestNormalizationAndDigest(t *testing.T) {
	rawA := modelAPISample(t, "positive/put_tenant_request.json")
	reqA, ce := modelapi.DecodePutTenantRequest(rawA)
	if ce != nil {
		t.Fatalf("decode sample A: %v", ce)
	}
	var generic map[string]any
	if err := json.Unmarshal(rawA, &generic); err != nil {
		t.Fatal(err)
	}
	profiles := generic["profiles"].([]any)
	// Reverse profile order and each profile's step order without changing
	// semantics.
	for i, j := 0, len(profiles)-1; i < j; i, j = i+1, j-1 {
		profiles[i], profiles[j] = profiles[j], profiles[i]
	}
	for _, p := range profiles {
		pm := p.(map[string]any)
		steps := pm["steps"].([]any)
		for i, j := 0, len(steps)-1; i < j; i, j = i+1, j-1 {
			steps[i], steps[j] = steps[j], steps[i]
		}
	}
	rawB, _ := json.Marshal(generic)
	reqB, ce := modelapi.DecodePutTenantRequest(rawB)
	if ce != nil {
		t.Fatalf("decode sample B: %v", ce)
	}
	normA := normalizePutTenantRequest(reqA)
	normB := normalizePutTenantRequest(reqB)
	if !reflect.DeepEqual(normA, normB) {
		t.Fatalf("normalization did not canonicalize order:\nA=%+v\nB=%+v", normA, normB)
	}
	if got := modelAPIRequestDigest(normA, `"0"`); got != modelAPIRequestDigest(normB, `"0"`) {
		t.Fatal("digest must be stable across semantically equal requests")
	}
	if got := modelAPIRequestDigest(normA, `"0"`); got == modelAPIRequestDigest(normA, `"1"`) {
		t.Fatal("digest must include the If-Match precondition")
	}
	// Normalization must not collapse duplicates that validation has to reject.
	dupReq := modelapi.PutTenantRequest{
		Profiles: []modelapi.Profile{{
			ID: "p1", Steps: []string{"issue", "epic", "issue"},
		}},
	}
	dupNorm := normalizePutTenantRequest(dupReq)
	if !reflect.DeepEqual(dupNorm.Profiles[0].Steps, []string{"epic", "issue", "issue"}) {
		t.Fatalf("normalize collapsed duplicates: %v", dupNorm.Profiles[0].Steps)
	}
}
