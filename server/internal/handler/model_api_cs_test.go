package handler

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
	"github.com/multica-ai/multica/server/internal/testutil"
)

const (
	csBaseURL = "https://models.example.com/v1"
	csEnv     = "production"
)

type csFixture struct {
	t            *testing.T
	root         string
	manifestPath string
	versions     []map[string]any
	writeTime    time.Time
}

func newCSFixture(t *testing.T) *csFixture {
	t.Helper()
	root := t.TempDir()
	manifestPath := filepath.Join(t.TempDir(), "catalog.json")
	t.Setenv(modelapi.EnvModelAPISecretRoot, root)
	t.Setenv(modelapi.EnvModelAPISecretManifest, manifestPath)
	f := &csFixture{t: t, root: root, manifestPath: manifestPath, versions: []map[string]any{}}
	f.writeManifest()
	return f
}

func (f *csFixture) writeManifest() {
	f.t.Helper()
	raw, err := json.Marshal(map[string]any{"versions": f.versions})
	if err != nil {
		f.t.Fatalf("encode credential manifest: %v", err)
	}
	if err := os.WriteFile(f.manifestPath, raw, 0o600); err != nil {
		f.t.Fatalf("write credential manifest: %v", err)
	}
	// Keep manifest mtime monotonic so catalog fingerprint changes are
	// deterministic even when two writes happen within one filesystem tick.
	now := time.Now().UTC()
	if !now.After(f.writeTime) {
		now = f.writeTime.Add(time.Millisecond)
	}
	if err := os.Chtimes(f.manifestPath, now, now); err != nil {
		f.t.Fatalf("touch credential manifest: %v", err)
	}
	f.writeTime = now
}

func (f *csFixture) addVersion(tenantID, secret, baseURL, env string, expires time.Time, revoked bool) uuid.UUID {
	f.t.Helper()
	versionID := uuid.New()
	f.addVersionWithID(versionID, tenantID, secret, baseURL, env, expires, revoked)
	return versionID
}

func (f *csFixture) addVersionWithID(versionID uuid.UUID, tenantID, secret, baseURL, env string, expires time.Time, revoked bool) {
	f.t.Helper()
	if baseURL == "" {
		baseURL = csBaseURL
	}
	if env == "" {
		env = csEnv
	}
	if expires.IsZero() {
		expires = time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	}
	dir := filepath.Join(f.root, tenantID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatalf("mkdir tenant secret dir: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		f.t.Fatalf("chmod tenant secret dir: %v", err)
	}
	secretPath := filepath.Join(dir, versionID.String())
	if err := os.WriteFile(secretPath, []byte(secret+"\n"), 0o600); err != nil {
		f.t.Fatalf("write secret file: %v", err)
	}
	if err := os.Chmod(secretPath, 0o600); err != nil {
		f.t.Fatalf("chmod secret file: %v", err)
	}
	f.versions = append(f.versions, map[string]any{
		"version_id":  versionID.String(),
		"tenant_id":   tenantID,
		"base_url":    baseURL,
		"environment": env,
		"expires_at":  expires.UTC().Format(time.RFC3339),
		"revoked":     revoked,
	})
	f.writeManifest()
}

func (f *csFixture) updateVersion(versionID uuid.UUID, mutate func(map[string]any)) {
	f.t.Helper()
	for _, entry := range f.versions {
		if entry["version_id"] == versionID.String() {
			mutate(entry)
			f.writeManifest()
			return
		}
	}
	f.t.Fatalf("version %s not found in fixture manifest", versionID)
}

func (f *csFixture) setRevoked(versionID uuid.UUID, revoked bool) {
	f.updateVersion(versionID, func(entry map[string]any) { entry["revoked"] = revoked })
}

func (f *csFixture) secretPath(tenantID, versionID string) string {
	return filepath.Join(f.root, tenantID, versionID)
}

func csTLSState() *tls.ConnectionState {
	return &tls.ConnectionState{
		HandshakeComplete: true,
		VerifiedChains:    [][]*x509.Certificate{{&x509.Certificate{}}},
	}
}

func csJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		TLS:        csTLSState(),
	}
}

type csCapturedProbe struct {
	Method        string
	URL           string
	Authorization string
	ContentType   string
	Body          []byte
}

type csProbeRecorder struct {
	mu      sync.Mutex
	calls   []csCapturedProbe
	respond func(index int, call csCapturedProbe) (*http.Response, error)
}

func (rt *csProbeRecorder) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		_ = req.Body.Close()
	}
	call := csCapturedProbe{
		Method:        req.Method,
		URL:           req.URL.String(),
		Authorization: req.Header.Get("Authorization"),
		ContentType:   req.Header.Get("Content-Type"),
		Body:          append([]byte(nil), body...),
	}
	rt.mu.Lock()
	index := len(rt.calls)
	rt.calls = append(rt.calls, call)
	respond := rt.respond
	rt.mu.Unlock()
	if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.WroteRequest != nil {
		trace.WroteRequest(httptrace.WroteRequestInfo{})
	}
	if respond != nil {
		resp, err := respond(index, call)
		if err != nil {
			return nil, err
		}
		if resp != nil {
			if resp.TLS == nil {
				resp.TLS = csTLSState()
			}
			if resp.Header == nil {
				resp.Header = http.Header{}
			}
			return resp, nil
		}
	}
	return csJSONResponse(http.StatusOK, `{"id":"probe-ok","choices":[]}`), nil
}

func (rt *csProbeRecorder) snapshot() []csCapturedProbe {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([]csCapturedProbe(nil), rt.calls...)
}

func (rt *csProbeRecorder) count() int {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return len(rt.calls)
}

func csInstallProbeTransport(t *testing.T, respond func(index int, call csCapturedProbe) (*http.Response, error)) *csProbeRecorder {
	t.Helper()
	rec := &csProbeRecorder{respond: respond}
	prev := testHandler.ModelAPIEgress
	testHandler.ModelAPIEgress = splitllm.EgressOptions{BaseTransport: rec}
	t.Cleanup(func() { testHandler.ModelAPIEgress = prev })
	return rec
}

func newCSSecretReq(t *testing.T, opts modelAPIRequestOptions, versionID string) *http.Request {
	t.Helper()
	path := "/api/tenants/" + opts.tenantID + "/model-api/secret"
	body := opts.body
	if body == nil {
		body = []byte(`{"version_id":"` + versionID + `"}`)
	}
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if !opts.noAuth {
		req.Header.Set("X-User-ID", opts.userID)
	}
	if opts.ifMatch != "" {
		req.Header.Set("If-Match", opts.ifMatch)
	}
	if opts.idemKey != "" {
		req.Header.Set("Idempotency-Key", opts.idemKey)
	}
	for k, v := range opts.headers {
		req.Header.Set(k, v)
	}
	return withURLParams(req, "tid", opts.tenantID)
}

func newCSTestReq(t *testing.T, opts modelAPIRequestOptions, profileID string) *http.Request {
	t.Helper()
	path := "/api/tenants/" + opts.tenantID + "/model-api/test"
	body := opts.body
	if body == nil {
		body = []byte(`{"profile_id":"` + profileID + `"}`)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if !opts.noAuth {
		req.Header.Set("X-User-ID", opts.userID)
	}
	if opts.ifMatch != "" {
		req.Header.Set("If-Match", opts.ifMatch)
	}
	if opts.idemKey != "" {
		req.Header.Set("Idempotency-Key", opts.idemKey)
	}
	for k, v := range opts.headers {
		req.Header.Set(k, v)
	}
	return withURLParams(req, "tid", opts.tenantID)
}

func csBindReq(t *testing.T, tenantID, userID, versionID, ifMatch, key string) *http.Request {
	t.Helper()
	return newCSSecretReq(t, modelAPIRequestOptions{
		userID: userID, tenantID: tenantID, ifMatch: ifMatch, idemKey: key,
	}, versionID)
}

func csTestReq(t *testing.T, tenantID, userID, profileID, ifMatch, key string) *http.Request {
	t.Helper()
	return newCSTestReq(t, modelAPIRequestOptions{
		userID: userID, tenantID: tenantID, ifMatch: ifMatch, idemKey: key,
	}, profileID)
}

func csBind(t *testing.T, tenantID, userID, versionID, ifMatch, key string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.PutTenantModelAPISecret, csBindReq(t, tenantID, userID, versionID, ifMatch, key))
}

func csTest(t *testing.T, tenantID, userID, profileID, ifMatch, key string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.TestTenantModelAPI, csTestReq(t, tenantID, userID, profileID, ifMatch, key))
}

func csDecodeTenant(t *testing.T, resp *testutil.Response) modelapi.TenantConfigResponse {
	t.Helper()
	var out modelapi.TenantConfigResponse
	resp.JSON(&out)
	if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
		t.Fatalf("invalid tenant projection: %v: %s", err, resp.Text())
	}
	return out
}

func csDecodeTestResponse(t *testing.T, resp *testutil.Response) modelapi.TestResponse {
	t.Helper()
	var out modelapi.TestResponse
	resp.JSON(&out)
	if err := modelapi.ValidateTestResponse(out); err != nil {
		t.Fatalf("invalid test response: %v: %s", err, resp.Text())
	}
	return out
}

func csWantError(t *testing.T, resp *testutil.Response, status int, code modelapi.ErrorCode, reason modelapi.Reason, field string) modelapi.ErrorResponse {
	t.Helper()
	resp.Want(status)
	ce := decodeModelAPIError(t, resp)
	if ce.Code != code {
		t.Fatalf("error code = %s, want %s: %s", ce.Code, code, resp.Text())
	}
	if reason != "" {
		if ce.Reason == nil || *ce.Reason != reason {
			t.Fatalf("error reason = %v, want %s: %s", ce.Reason, reason, resp.Text())
		}
	}
	if field != "" && ce.Field != field {
		t.Fatalf("error field = %q, want %q: %s", ce.Field, field, resp.Text())
	}
	if got := resp.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("error Cache-Control = %q, want no-store", got)
	}
	return ce
}

// csSeedFull seeds a tenant config with enabled profiles, egress permit and
// complete default profiles (rev 2, disabled). It follows the same two-step
// save used by the BS tests: first create rev 1, then full update rev 2.
func csSeedFull(t *testing.T, tenantID, adminID string) modelapi.TenantConfigResponse {
	t.Helper()
	first := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	seed, _ := bsSaveTenant(t, tenantID, adminID, first, `"0"`, uuid.NewString())
	if seed.Rev != 1 {
		t.Fatalf("seed rev = %d, want 1", seed.Rev)
	}
	full := modelAPISample(t, "positive/put_tenant_request.json")
	out, _ := bsSaveTenant(t, tenantID, adminID, full, `"1"`, uuid.NewString())
	if out.Rev != 2 || out.Enabled {
		t.Fatalf("full seed = rev %d enabled %v, want rev 2 disabled", out.Rev, out.Enabled)
	}
	return out
}

type csConfigRow struct {
	Rev             int64
	Generation      int64
	SecretVersion   string
	BaseURL         string
	Enabled         bool
	RotationPending bool
}

func csReadConfigRow(t *testing.T, tenantID string) csConfigRow {
	t.Helper()
	var row csConfigRow
	err := testPool.QueryRow(context.Background(), `
		SELECT rev, generation, COALESCE(secret_version::text,''), base_url, enabled, rotation_pending
		FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, tenantID).Scan(&row.Rev, &row.Generation, &row.SecretVersion, &row.BaseURL, &row.Enabled, &row.RotationPending)
	if err != nil {
		t.Fatalf("read tenant_model_config row: %v", err)
	}
	return row
}

func csCaptureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func csEnsureMinuteFresh(t *testing.T) {
	t.Helper()
	// Probe admission is budgeted per calendar minute. Avoid starting the
	// rate-limit flow in the last seconds of a minute so the fourth call is in
	// the same minute as the first three.
	if now := time.Now(); now.Second() >= 55 {
		time.Sleep(time.Until(now.Truncate(time.Minute).Add(time.Minute)) + 100*time.Millisecond)
	}
}

// TestModelAPISecretAndTestPermissionMatrix covers MAP-04 C03SC: direct calls
// to both new endpoints across the full permission matrix succeed only for an
// active tenant admin (with or without workspace membership).
func TestModelAPISecretAndTestPermissionMatrix(t *testing.T) {
	fixture := newCSFixture(t)
	cases := []struct {
		name          string
		targetRole    string
		targetStatus  string
		platform      bool
		outsider      bool
		agent         bool
		noAuth        bool
		withWorkspace bool
		workspaceRole string
		hintMismatch  bool
		want          int
	}{
		{name: "tenant_admin_without_workspace", targetRole: "admin", targetStatus: "active", want: 200},
		{name: "tenant_admin_with_workspace", targetRole: "admin", targetStatus: "active", withWorkspace: true, want: 200},
		{name: "tenant_member", targetRole: "member", targetStatus: "active", want: 403},
		{name: "tenant_guest", targetRole: "guest", targetStatus: "active", want: 403},
		{name: "restricted_admin", targetRole: "admin", targetStatus: "restricted", want: 403},
		{name: "removed_admin", targetRole: "admin", targetStatus: "removed", want: 403},
		{name: "workspace_owner_without_tenant_admin", targetRole: "member", targetStatus: "active", workspaceRole: "owner", want: 403},
		{name: "workspace_admin_without_tenant_admin", targetRole: "member", targetStatus: "active", workspaceRole: "admin", want: 403},
		{name: "platform_admin_only", platform: true, want: 404},
		{name: "agent", targetRole: "member", targetStatus: "active", agent: true, want: 403},
		{name: "cross_tenant_outsider", outsider: true, want: 404},
		{name: "tenant_hint_mismatch", targetRole: "admin", targetStatus: "active", hintMismatch: true, want: 403},
		{name: "unauthenticated", noAuth: true, want: 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tenantID, adminID := newModelAPITenant(t)
			startedAt := time.Now()
			seed := csSeedFull(t, tenantID, adminID)
			if seed.Rev != 2 {
				t.Fatalf("seed rev = %d, want 2", seed.Rev)
			}
			secret := "sk-perm-" + uuid.NewString()[:8]
			versionID := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
			calls := csInstallProbeTransport(t, nil)

			targetID := adminID
			switch {
			case tc.platform:
				targetID = newModelAPIPlatformAdmin(t)
			case tc.outsider:
				_, targetID = newModelAPITenant(t)
			case tc.targetRole != "":
				targetID = newModelAPIUserWithTenantRole(t, tenantID, tc.targetRole, tc.targetStatus)
			}
			if tc.withWorkspace {
				newModelAPIWorkspace(t, tenantID, "ws-cs-perm-admin", map[string]string{targetID: "owner"})
			}
			if tc.workspaceRole != "" {
				newModelAPIWorkspace(t, tenantID, "ws-cs-perm-role", map[string]string{targetID: tc.workspaceRole})
			}
			headers := map[string]string{}
			if tc.agent {
				headers["X-Actor-Source"] = "task_token"
				headers["X-Agent-ID"] = uuid.NewString()
			}
			if tc.hintMismatch {
				headers["X-Tenant-ID"] = uuid.NewString()
			}
			expectedActorType := audit.ActorUser
			expectedActorID := targetID
			if tc.agent {
				expectedActorType = audit.ActorAgent
			}
			if tc.noAuth {
				expectedActorID = ""
			}
			allowedActor := bsAuditPair(expectedActorType, expectedActorID)
			seedActor := bsAuditPair(audit.ActorUser, adminID)

			bindResp := testutil.Call(t, testHandler.PutTenantModelAPISecret, newCSSecretReq(t, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, ifMatch: `"2"`, idemKey: uuid.NewString(),
				headers: headers, noAuth: tc.noAuth,
			}, versionID.String())).Want(tc.want)
			assertModelAPIHeaders(t, bindResp, "")
			stateIfMatch := `"2"`
			if tc.want == 200 {
				if got := bindResp.Header().Get("ETag"); got != `"3"` {
					t.Fatalf("bind ETag = %q, want %q", got, `"3"`)
				}
				assertModelAPIResultVersion(t, bindResp, "3")
				out := csDecodeTenant(t, bindResp)
				if out.Rev != 3 || !out.SecretConfigured || out.Enabled {
					t.Fatalf("bind projection = %+v", out)
				}
				if strings.Contains(bindResp.Text(), secret) || strings.Contains(bindResp.Text(), versionID.String()) || strings.Contains(bindResp.Text(), "secret_version") {
					t.Fatalf("bind response leaked credential details: %s", bindResp.Text())
				}
				enabled, _ := bsPutState(t, tenantID, targetID, true, `"3"`, uuid.NewString())
				if enabled.Rev != 4 || !enabled.Enabled || !enabled.Available || enabled.Reason != nil {
					t.Fatalf("enabled projection = %+v", enabled)
				}
				stateIfMatch = `"4"`
			} else {
				ce := decodeModelAPIError(t, bindResp)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.want {
					t.Fatalf("bind error code %s does not map to status %d", ce.Code, tc.want)
				}
			}

			testResp := testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, ifMatch: stateIfMatch, idemKey: uuid.NewString(),
				headers: headers, noAuth: tc.noAuth,
			}, "p1")).Want(tc.want)
			assertModelAPIHeaders(t, testResp, "")
			if tc.want == 200 {
				if got := testResp.Header().Get("ETag"); got != "" {
					t.Fatalf("test ETag = %q, want empty", got)
				}
				assertModelAPIResultVersion(t, testResp, "4")
				out := csDecodeTestResponse(t, testResp)
				if !out.OK || out.RequestID == "" || out.LatencyMS < 0 {
					t.Fatalf("test response = %+v", out)
				}
				if calls.count() != 1 {
					t.Fatalf("probe outbound calls = %d, want 1", calls.count())
				}
				sent := calls.snapshot()[0]
				if sent.Authorization != "Bearer "+secret {
					t.Fatalf("probe Authorization header = %q, want bearer credential", sent.Authorization)
				}
				row := csReadConfigRow(t, tenantID)
				if row.Rev != 4 || row.SecretVersion != versionID.String() || row.RotationPending || !row.Enabled {
					t.Fatalf("config row after probe = %+v", row)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope IN ($2,$3)`, tenantID, modelAPITenantSecretRouteScope, modelAPITenantTestRouteScope); got != 2 {
					t.Fatalf("allowed secret/test command rows = %d, want 2", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 4 {
					t.Fatalf("allowed outbox rows = %d, want 4", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 6 {
					t.Fatalf("allowed success audit rows = %d, want 6", got)
				}
				bsAssertAuditSweep(t, tenantID, startedAt, 6, seedActor, allowedActor)
				return
			}

			ce := decodeModelAPIError(t, testResp)
			if int(modelapi.ErrorStatus(ce.Code)) != tc.want {
				t.Fatalf("test error code %s does not map to status %d", ce.Code, tc.want)
			}
			if calls.count() != 0 {
				t.Fatalf("denied caller sent %d outbound calls, want 0", calls.count())
			}
			row := csReadConfigRow(t, tenantID)
			if row.Rev != 2 || row.SecretVersion != "" || row.Enabled {
				t.Fatalf("denied caller changed config: %+v", row)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope IN ($2,$3)`, tenantID, modelAPITenantSecretRouteScope, modelAPITenantTestRouteScope); got != 0 {
				t.Fatalf("denied caller secret/test command rows = %d, want 0", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
				t.Fatalf("denied caller outbox rows = %d, want 2", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionSecretRejected); got != 1 {
				t.Fatalf("denied secret audit rows = %d, want 1", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionTestRejected); got != 1 {
				t.Fatalf("denied test audit rows = %d, want 1", got)
			}
			bsAssertAuditSweep(t, tenantID, startedAt, 4, seedActor, allowedActor)
		})
	}
}

// TestModelAPISecretBindingRotationNoopAndLeakage covers MAP-09 C05SC,
// MAP-07 C04S and the generation semantics: replacement increments generation
// exactly once, no-op binding and probe leave rev/generation untouched, failed
// rotation blocks the old version, and plaintext never appears in responses,
// audit rows, command payloads or logs.
func TestModelAPISecretBindingRotationNoopAndLeakage(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	seed := csSeedFull(t, tenantID, adminID)
	logs := csCaptureLogs(t)
	calls := csInstallProbeTransport(t, nil)

	secret1 := "sk-old-credential-" + uuid.NewString()[:8]
	version1 := fixture.addVersion(tenantID, secret1, csBaseURL, csEnv, time.Time{}, false)
	secret2 := "sk-new-credential-" + uuid.NewString()[:8]
	version2 := fixture.addVersion(tenantID, secret2, csBaseURL, csEnv, time.Time{}, false)

	var responses []string
	collect := func(resp *testutil.Response) *testutil.Response {
		responses = append(responses, resp.Text())
		return resp
	}

	// First binding: disabled config, rev 2 -> rev 3, generation +1.
	key1 := uuid.NewString()
	bindResp := collect(csBind(t, tenantID, adminID, version1.String(), `"2"`, key1).Want(http.StatusOK))
	assertModelAPIHeaders(t, bindResp, `"3"`)
	assertModelAPIResultVersion(t, bindResp, "3")
	bound := csDecodeTenant(t, bindResp)
	if bound.Rev != 3 || !bound.SecretConfigured || bound.Enabled || bound.Generation != seed.Generation+1 {
		t.Fatalf("bound projection = %+v (seed generation %d)", bound, seed.Generation)
	}
	row := csReadConfigRow(t, tenantID)
	if row.Rev != 3 || row.Generation != seed.Generation+1 || row.SecretVersion != version1.String() || row.RotationPending || row.Enabled {
		t.Fatalf("config row after first bind = %+v", row)
	}
	if strings.Contains(bindResp.Text(), secret1) || strings.Contains(bindResp.Text(), version1.String()) || strings.Contains(bindResp.Text(), "secret_version") {
		t.Fatalf("bind response leaked credential details: %s", bindResp.Text())
	}
	secretBound := bsSingleAudit(t, tenantID, modelAPIActionSecretBound, audit.ResultSuccess)
	bsAssertChanged(t, secretBound, 2, 3, []string{"secret_version"})
	if strings.Contains(secretBound.Metadata, secret1) || strings.Contains(secretBound.Metadata, version1.String()) {
		t.Fatalf("secret_bound audit metadata leaked credential details: %s", secretBound.Metadata)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("outbox rows after bind = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND status='succeeded' AND result_version=3`, tenantID, modelAPITenantSecretRouteScope); got != 1 {
		t.Fatalf("secret command rows = %d, want 1", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 3, bsAuditPair(audit.ActorUser, adminID))

	// Same key and body replays the original result without side effects.
	replayResp := collect(csBind(t, tenantID, adminID, version1.String(), `"2"`, key1).Want(http.StatusOK))
	assertModelAPIHeaders(t, replayResp, `"3"`)
	assertModelAPIResultVersion(t, replayResp, "3")
	replayCfg := csDecodeTenant(t, replayResp)
	if replayCfg.Rev != 3 || replayCfg.Generation != seed.Generation+1 {
		t.Fatalf("bind replay projection = %+v", replayCfg)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 1 {
		t.Fatalf("secret command rows after bind replay = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("outbox rows after bind replay = %d, want 3", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 3, bsAuditPair(audit.ActorUser, adminID))

	// Reusing the key with a different request body conflicts.
	reused := collect(csBind(t, tenantID, adminID, version2.String(), `"3"`, key1).Want(http.StatusConflict))
	ce := decodeModelAPIError(t, reused)
	if ce.Code != modelapi.CodeKeyReused {
		t.Fatalf("reused key error = %s, want KEY_REUSED", ce.Code)
	}
	row = csReadConfigRow(t, tenantID)
	if row.Rev != 3 || row.SecretVersion != version1.String() || row.RotationPending {
		t.Fatalf("key reuse changed config: %+v", row)
	}

	// Re-binding the same version is a no-op: rev and generation unchanged.
	noopResp := collect(csBind(t, tenantID, adminID, version1.String(), `"3"`, uuid.NewString()).Want(http.StatusOK))
	assertModelAPIHeaders(t, noopResp, `"3"`)
	assertModelAPIResultVersion(t, noopResp, "3")
	noop := csDecodeTenant(t, noopResp)
	if noop.Rev != 3 || noop.Generation != seed.Generation+1 {
		t.Fatalf("noop bind projection = %+v", noop)
	}
	row = csReadConfigRow(t, tenantID)
	if row.Rev != 3 || row.Generation != seed.Generation+1 {
		t.Fatalf("noop bind changed rev/generation: %+v", row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionNoop); got != 1 {
		t.Fatalf("bind noop audit rows = %d, want 1", got)
	}

	// Enabling while a credential is bound succeeds; binding while enabled is
	// refused with UNAVAILABLE and no writes.
	enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString())
	if enabled.Rev != 4 || !enabled.Enabled || !enabled.Available {
		t.Fatalf("enabled projection = %+v", enabled)
	}
	rowBefore := csReadConfigRow(t, tenantID)
	enabledReject := collect(csBind(t, tenantID, adminID, version2.String(), `"4"`, uuid.NewString()).Want(http.StatusConflict))
	ce = decodeModelAPIError(t, enabledReject)
	if ce.Code != modelapi.CodeUnavailable {
		t.Fatalf("bind while enabled error = %s, want UNAVAILABLE", ce.Code)
	}
	if rowAfter := csReadConfigRow(t, tenantID); rowAfter != rowBefore {
		t.Fatalf("bind while enabled changed config: before=%+v after=%+v", rowBefore, rowAfter)
	}

	// Disable, then attempt a replacement with an unregistered version. The
	// replacement marks rotation_pending before validation fails, blocking the
	// old version from being re-enabled or restored.
	disabled, _ := bsPutState(t, tenantID, adminID, false, `"4"`, uuid.NewString())
	if disabled.Rev != 5 || disabled.Enabled {
		t.Fatalf("disabled projection = %+v", disabled)
	}
	rowBefore = csReadConfigRow(t, tenantID)
	unknown := uuid.NewString()
	rotFail := collect(csBind(t, tenantID, adminID, unknown, `"5"`, uuid.NewString()).Want(http.StatusNotFound))
	ce = decodeModelAPIError(t, rotFail)
	if ce.Code != modelapi.CodeNotFound {
		t.Fatalf("unknown rotation error = %s, want NOT_FOUND", ce.Code)
	}
	row = csReadConfigRow(t, tenantID)
	if row.Rev != rowBefore.Rev || row.Generation != rowBefore.Generation || row.SecretVersion != version1.String() || !row.RotationPending || row.Enabled {
		t.Fatalf("failed rotation row = %+v, want pending at old rev/gen with old version", row)
	}

	enablePending := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"5"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	ce = decodeModelAPIError(t, enablePending)
	if ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonPolicyDenied {
		t.Fatalf("enable while rotation pending = %+v, want INVALID_CONFIG/POLICY_DENIED", ce)
	}

	probePending := collect(csTest(t, tenantID, adminID, "p1", `"5"`, uuid.NewString()).Want(http.StatusUnprocessableEntity))
	ce = decodeModelAPIError(t, probePending)
	if ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonDisabled {
		t.Fatalf("probe while rotation pending = %+v, want INVALID_CONFIG/DISABLED", ce)
	}
	if calls.count() != 0 {
		t.Fatalf("failed rotation allowed %d probe calls, want 0", calls.count())
	}

	// The old version cannot be restored while rotation is pending.
	restoreOld := collect(csBind(t, tenantID, adminID, version1.String(), `"5"`, uuid.NewString()).Want(http.StatusUnprocessableEntity))
	ce = decodeModelAPIError(t, restoreOld)
	if ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonPolicyDenied || ce.Field != "version_id" {
		t.Fatalf("restore old version error = %+v", ce)
	}
	row = csReadConfigRow(t, tenantID)
	if !row.RotationPending || row.SecretVersion != version1.String() || row.Rev != 5 || row.Generation != rowBefore.Generation {
		t.Fatalf("row after restoring old version = %+v, want pending unchanged", row)
	}

	// Completing rotation with the new version clears pending and increments
	// rev and generation exactly once; the replacement replaces the old one.
	rotOK := collect(csBind(t, tenantID, adminID, version2.String(), `"5"`, uuid.NewString()).Want(http.StatusOK))
	assertModelAPIHeaders(t, rotOK, `"6"`)
	assertModelAPIResultVersion(t, rotOK, "6")
	rotated := csDecodeTenant(t, rotOK)
	if rotated.Rev != 6 || rotated.Generation != rowBefore.Generation+1 || !rotated.SecretConfigured || rotated.Enabled {
		t.Fatalf("rotated projection = %+v (before gen %d)", rotated, rowBefore.Generation)
	}
	row = csReadConfigRow(t, tenantID)
	if row.Rev != 6 || row.Generation != rowBefore.Generation+1 || row.SecretVersion != version2.String() || row.RotationPending || row.Enabled {
		t.Fatalf("rotated row = %+v", row)
	}
	boundAudits := bsAuditRows(t, tenantID, modelAPIActionSecretBound, audit.ResultSuccess)
	if len(boundAudits) != 2 {
		t.Fatalf("secret_bound audits = %d, want 2", len(boundAudits))
	}
	bsAssertChanged(t, boundAudits[1], 5, 6, []string{"secret_version"})
	if strings.Contains(rotOK.Text(), secret2) || strings.Contains(rotOK.Text(), version2.String()) || strings.Contains(rotOK.Text(), "secret_version") {
		t.Fatalf("rotation response leaked credential details: %s", rotOK.Text())
	}

	// Enable again and probe: the outbound call uses only the new credential
	// and does not change rev or generation.
	enabled2, _ := bsPutState(t, tenantID, adminID, true, `"6"`, uuid.NewString())
	if enabled2.Rev != 7 || !enabled2.Enabled || !enabled2.Available || enabled2.Reason != nil {
		t.Fatalf("second enabled projection = %+v", enabled2)
	}
	genBeforeProbe := csReadConfigRow(t, tenantID).Generation
	probe1 := testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"7"`, idemKey: uuid.NewString(),
		headers: map[string]string{"X-Request-ID": "cs-probe-rotated"},
	}, "p1")).Want(http.StatusOK)
	collect(probe1)
	assertModelAPIHeaders(t, probe1, "")
	if got := probe1.Header().Get("ETag"); got != "" {
		t.Fatalf("probe ETag = %q, want empty", got)
	}
	assertModelAPIResultVersion(t, probe1, "7")
	testOut := csDecodeTestResponse(t, probe1)
	if !testOut.OK || testOut.RequestID != "cs-probe-rotated" || testOut.LatencyMS < 0 {
		t.Fatalf("probe response = %+v", testOut)
	}
	if calls.count() != 1 {
		t.Fatalf("probe outbound calls = %d, want 1", calls.count())
	}
	sent := calls.snapshot()[0]
	if sent.Authorization != "Bearer "+secret2 {
		t.Fatalf("probe Authorization = %q, want only rotated credential", sent.Authorization)
	}
	if strings.Contains(sent.Authorization, secret1) {
		t.Fatalf("probe used old credential after rotation")
	}
	if sent.Method != http.MethodPost || sent.URL != csBaseURL+"/chat/completions" {
		t.Fatalf("probe request = %s %s", sent.Method, sent.URL)
	}
	var probeBody map[string]any
	if err := json.Unmarshal(sent.Body, &probeBody); err != nil {
		t.Fatalf("decode probe body: %v: %s", err, sent.Body)
	}
	if probeBody["model"] != "model-a" || probeBody["stream"] != false || probeBody["store"] != false || probeBody["n"] != float64(1) || probeBody["max_completion_tokens"] != float64(16) {
		t.Fatalf("probe body = %s", sent.Body)
	}
	messages, ok := probeBody["messages"].([]any)
	if !ok || len(messages) != 2 {
		t.Fatalf("probe messages = %v, want fixed two-message prompt", probeBody["messages"])
	}
	if bytes.Contains(sent.Body, []byte(secret1)) || bytes.Contains(sent.Body, []byte(secret2)) {
		t.Fatalf("probe body contains credential material")
	}
	rowAfterProbe := csReadConfigRow(t, tenantID)
	if rowAfterProbe.Rev != 7 || rowAfterProbe.Generation != genBeforeProbe || rowAfterProbe.SecretVersion != version2.String() || !rowAfterProbe.Enabled {
		t.Fatalf("probe changed config row: %+v", rowAfterProbe)
	}

	// An old version revoked in the deployment catalog is rejected and stops
	// further sends; the failed attempt again leaves rotation pending.
	disabledForRevoke, _ := bsPutState(t, tenantID, adminID, false, `"7"`, uuid.NewString())
	if disabledForRevoke.Rev != 8 || disabledForRevoke.Enabled {
		t.Fatalf("disable before revoked old version bind = %+v", disabledForRevoke)
	}
	fixture.setRevoked(version1, true)
	callsBefore := calls.count()
	revokedOld := collect(csBind(t, tenantID, adminID, version1.String(), `"8"`, uuid.NewString()).Want(http.StatusUnprocessableEntity))
	ce = decodeModelAPIError(t, revokedOld)
	if ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonPolicyDenied || ce.Field != "version_id" {
		t.Fatalf("revoked old version bind error = %+v", ce)
	}
	row = csReadConfigRow(t, tenantID)
	if !row.RotationPending || row.SecretVersion != version2.String() || row.Rev != 8 {
		t.Fatalf("revoked old version bind row = %+v", row)
	}
	if calls.count() != callsBefore {
		t.Fatalf("revoked old version bind sent outbound calls: %d -> %d", callsBefore, calls.count())
	}

	// Cross-surface leakage sweep: plaintext credentials and version ids must
	// never appear in responses, audit rows, command payloads or logs.
	for _, body := range responses {
		for _, forbidden := range []string{secret1, secret2, version1.String(), version2.String()} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("response leaked %q: %s", forbidden, body)
			}
		}
	}
	auditRows := bsAllAuditRows(t, tenantID)
	for _, a := range auditRows {
		for _, forbidden := range []string{secret1, secret2, version1.String(), version2.String()} {
			if strings.Contains(a.Metadata, forbidden) || strings.Contains(a.ReasonCode, forbidden) {
				t.Fatalf("audit row leaked %q: %+v", forbidden, a)
			}
		}
	}
	cmdRows, err := testPool.Query(context.Background(), `SELECT request_digest, COALESCE(result_payload::text,'') FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	if err != nil {
		t.Fatalf("query commands: %v", err)
	}
	for cmdRows.Next() {
		var digest, payload string
		if err := cmdRows.Scan(&digest, &payload); err != nil {
			t.Fatalf("scan command: %v", err)
		}
		for _, forbidden := range []string{secret1, secret2, version1.String(), version2.String()} {
			if strings.Contains(digest, forbidden) || strings.Contains(payload, forbidden) {
				t.Fatalf("command row leaked %q: digest=%s payload=%s", forbidden, digest, payload)
			}
		}
	}
	cmdRows.Close()
	logText := logs.String()
	for _, forbidden := range []string{secret1, secret2, version1.String(), version2.String()} {
		if strings.Contains(logText, forbidden) {
			t.Fatalf("logs leaked %q: %s", forbidden, logText)
		}
	}

	// Final audit sweep: all rows conform to the shared envelope and actor.
	bsAssertAuditSweep(t, tenantID, startedAt, len(bsAllAuditRows(t, tenantID)), bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPISecretBindingErrors covers the binding rejection matrix and the
// "zero side effects on rejection" rule.
func TestModelAPISecretBindingErrors(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	secret := "sk-bind-err-" + uuid.NewString()[:8]
	version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)

	// Unconfigured tenant cannot bind a credential.
	unconfigured := csBind(t, tenantID, adminID, version.String(), `"0"`, uuid.NewString()).Want(http.StatusUnprocessableEntity)
	ce := decodeModelAPIError(t, unconfigured)
	if ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonMissing || ce.Field != "version_id" {
		t.Fatalf("unconfigured bind error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
		t.Fatalf("unconfigured bind created config rows = %d", got)
	}

	csSeedFull(t, tenantID, adminID)

	// Missing / stale preconditions.
	missingIfMatch := csBind(t, tenantID, adminID, version.String(), "", uuid.NewString()).Want(http.StatusPreconditionRequired)
	ce = decodeModelAPIError(t, missingIfMatch)
	if ce.Code != modelapi.CodePreconditionRequired {
		t.Fatalf("missing If-Match error = %s", ce.Code)
	}
	stale := csBind(t, tenantID, adminID, version.String(), `"1"`, uuid.NewString()).Want(http.StatusPreconditionFailed)
	ce = decodeModelAPIError(t, stale)
	if ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale If-Match error = %+v", ce)
	}

	// Missing / invalid Idempotency-Key and malformed body.
	noKey := testutil.Call(t, testHandler.PutTenantModelAPISecret, newCSSecretReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"2"`,
	}, version.String())).Want(http.StatusBadRequest)
	ce = decodeModelAPIError(t, noKey)
	if ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("missing Idempotency-Key error = %s", ce.Code)
	}
	badKey := testutil.Call(t, testHandler.PutTenantModelAPISecret, newCSSecretReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"2"`, idemKey: "not-a-uuid",
	}, version.String())).Want(http.StatusBadRequest)
	ce = decodeModelAPIError(t, badKey)
	if ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("invalid Idempotency-Key error = %s", ce.Code)
	}
	badBody := testutil.Call(t, testHandler.PutTenantModelAPISecret, newCSSecretReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"2"`, idemKey: uuid.NewString(),
		body: []byte(`{"version_id":"` + version.String() + `","extra":1}`),
	}, "")).Want(http.StatusBadRequest)
	ce = decodeModelAPIError(t, badBody)
	if ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("bad body error = %s", ce.Code)
	}

	// Unknown version, other tenant's version, endpoint/environment mismatch,
	// and an unreadable credential file are policy rejections; because the
	// tenant has no stored credential yet, none of them marks rotation pending.
	otherTenant, _ := newModelAPITenant(t)
	otherVersion := fixture.addVersion(otherTenant, "sk-other-"+uuid.NewString()[:8], csBaseURL, csEnv, time.Time{}, false)

	mismatchBase := fixture.addVersion(tenantID, "sk-mismatch-"+uuid.NewString()[:8], "https://other.example.com/v1", csEnv, time.Time{}, false)
	mismatchEnv := fixture.addVersion(tenantID, "sk-env-"+uuid.NewString()[:8], csBaseURL, "staging", time.Time{}, false)
	missingFile := fixture.addVersion(tenantID, "sk-missing-"+uuid.NewString()[:8], csBaseURL, csEnv, time.Time{}, false)
	if err := os.Remove(fixture.secretPath(tenantID, missingFile.String())); err != nil {
		t.Fatalf("remove credential file: %v", err)
	}

	rejectCases := []struct {
		name    string
		version string
		status  int
		code    modelapi.ErrorCode
		reason  modelapi.Reason
		field   string
	}{
		{name: "unknown_version", version: uuid.NewString(), status: http.StatusNotFound, code: modelapi.CodeNotFound},
		{name: "other_tenant_version", version: otherVersion.String(), status: http.StatusNotFound, code: modelapi.CodeNotFound},
		{name: "endpoint_mismatch", version: mismatchBase.String(), status: http.StatusUnprocessableEntity, code: modelapi.CodeInvalidConfig, reason: modelapi.ReasonPolicyDenied, field: "version_id"},
		{name: "environment_mismatch", version: mismatchEnv.String(), status: http.StatusUnprocessableEntity, code: modelapi.CodeInvalidConfig, reason: modelapi.ReasonPolicyDenied, field: "version_id"},
		{name: "unreadable_file", version: missingFile.String(), status: http.StatusUnprocessableEntity, code: modelapi.CodeInvalidConfig, reason: modelapi.ReasonNoSecret, field: "version_id"},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			resp := csBind(t, tenantID, adminID, tc.version, `"2"`, uuid.NewString())
			csWantError(t, resp, tc.status, tc.code, tc.reason, tc.field)
			row := csReadConfigRow(t, tenantID)
			if row.Rev != 2 || row.SecretVersion != "" || row.RotationPending || row.Enabled {
				t.Fatalf("rejected bind changed config: %+v", row)
			}
		})
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 0 {
		t.Fatalf("rejected binds created secret command rows = %d, want 0", got)
	}

	// Missing deployment catalog fails closed with 503 and zero writes.
	t.Setenv(modelapi.EnvModelAPISecretManifest, filepath.Join(t.TempDir(), "absent.json"))
	depUnavailable := csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusServiceUnavailable)
	ce = decodeModelAPIError(t, depUnavailable)
	if ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("missing catalog error = %s, want DEPENDENCY_UNAVAILABLE", ce.Code)
	}
	if row := csReadConfigRow(t, tenantID); row.Rev != 2 || row.SecretVersion != "" || row.RotationPending {
		t.Fatalf("missing catalog bind changed config: %+v", row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 0 {
		t.Fatalf("missing catalog created secret command rows = %d, want 0", got)
	}
	t.Setenv(modelapi.EnvModelAPISecretManifest, fixture.manifestPath)

	// Valid binding succeeds after all rejections.
	ok := csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	cfg := csDecodeTenant(t, ok)
	if cfg.Rev != 3 || !cfg.SecretConfigured {
		t.Fatalf("valid bind projection = %+v", cfg)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("outbox rows = %d, want 3", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, len(bsAllAuditRows(t, tenantID)), bsAuditPair(audit.ActorUser, adminID))
}

func csProbeHeaders(t *testing.T, tenantID, adminID, profileID, ifMatch, key string, headers map[string]string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: ifMatch, idemKey: key, headers: headers,
	}, profileID))
}

// TestModelAPIProbeRateLimitReplayAndCrash covers MAP-10 C05ST: three probes
// per minute are admitted and counted as outbound calls, the fourth gets 429
// with no send, replays return the stored safe result without re-sending, and
// a crash placeholder cannot be replayed into an automatic resend.
func TestModelAPIProbeRateLimitReplayAndCrash(t *testing.T) {
	csEnsureMinuteFresh(t)
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	csSeedFull(t, tenantID, adminID)
	secret := "sk-rate-" + uuid.NewString()[:8]
	version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
	bindResp := csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	bindCfg := csDecodeTenant(t, bindResp)
	if bindCfg.Rev != 3 {
		t.Fatalf("bind rev = %d, want 3", bindCfg.Rev)
	}
	if enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString()); enabled.Rev != 4 || !enabled.Enabled {
		t.Fatalf("enable projection = %+v", enabled)
	}
	genBefore := csReadConfigRow(t, tenantID).Generation
	calls := csInstallProbeTransport(t, nil)

	keys := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	var firstTest modelapi.TestResponse
	for i, key := range keys {
		reqID := fmt.Sprintf("cs-rate-%d", i+1)
		resp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key, map[string]string{"X-Request-ID": reqID}).Want(http.StatusOK)
		assertModelAPIHeaders(t, resp, "")
		if got := resp.Header().Get("ETag"); got != "" {
			t.Fatalf("probe %d ETag = %q, want empty", i+1, got)
		}
		assertModelAPIResultVersion(t, resp, "4")
		out := csDecodeTestResponse(t, resp)
		if !out.OK || out.RequestID != reqID {
			t.Fatalf("probe %d response = %+v", i+1, out)
		}
		if i == 0 {
			firstTest = out
		}
		if calls.count() != i+1 {
			t.Fatalf("outbound calls after probe %d = %d, want %d", i+1, calls.count(), i+1)
		}
	}
	for i, sent := range calls.snapshot() {
		if sent.Authorization != "Bearer "+secret {
			t.Fatalf("probe %d auth = %q", i, sent.Authorization)
		}
	}
	row := csReadConfigRow(t, tenantID)
	if row.Rev != 4 || row.Generation != genBefore || row.SecretVersion != version.String() || !row.Enabled {
		t.Fatalf("probes changed config: %+v", row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestDispatched); got != 3 {
		t.Fatalf("dispatched audit rows = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 3 {
		t.Fatalf("succeeded audit rows = %d, want 3", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 10, bsAuditPair(audit.ActorUser, adminID))

	// The fourth probe in the same minute is rate limited without sending.
	key4 := uuid.NewString()
	limited := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key4, map[string]string{"X-Request-ID": "cs-rate-4"})
	csWantError(t, limited, http.StatusTooManyRequests, modelapi.CodeRateLimited, modelapi.ReasonLimit, "")
	if calls.count() != 3 {
		t.Fatalf("rate-limited probe sent outbound calls: total %d, want 3", calls.count())
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND key=$2::uuid`, tenantID, key4); got != 0 {
		t.Fatalf("rate-limited probe persisted command rows = %d, want 0", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionTestRejected); got != 1 {
		t.Fatalf("rejected audit rows after 429 = %d, want 1", got)
	}

	// Replaying a successful probe returns the original stored result even
	// after the budget is exhausted, with no new send or audit.
	replay := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, keys[0], map[string]string{"X-Request-ID": "cs-rate-replay"}).Want(http.StatusOK)
	assertModelAPIHeaders(t, replay, "")
	assertModelAPIResultVersion(t, replay, "4")
	replayOut := csDecodeTestResponse(t, replay)
	if !replayOut.OK || replayOut.RequestID != firstTest.RequestID || replayOut.LatencyMS != firstTest.LatencyMS {
		t.Fatalf("probe replay = %+v, want original %+v", replayOut, firstTest)
	}
	if calls.count() != 3 {
		t.Fatalf("probe replay sent outbound calls: total %d", calls.count())
	}

	// Key reuse with a different body or operations header conflicts.
	reusedBody := csProbeHeaders(t, tenantID, adminID, "p2", `"4"`, keys[0], map[string]string{"X-Request-ID": "cs-rate-reuse-body"})
	csWantError(t, reusedBody, http.StatusConflict, modelapi.CodeKeyReused, "", "")
	reusedIfMatch := csProbeHeaders(t, tenantID, adminID, "p1", `"3"`, keys[0], map[string]string{"X-Request-ID": "cs-rate-reuse-pre"})
	csWantError(t, reusedIfMatch, http.StatusConflict, modelapi.CodeKeyReused, "", "")
	if calls.count() != 3 {
		t.Fatalf("key reuse sent outbound calls: total %d", calls.count())
	}

	// Missing / stale preconditions and an unknown profile are rejected before
	// egress and do not count as outbound calls.
	missingPre := csProbeHeaders(t, tenantID, adminID, "p1", "", uuid.NewString(), map[string]string{"X-Request-ID": "cs-rate-no-pre"})
	csWantError(t, missingPre, http.StatusPreconditionRequired, modelapi.CodePreconditionRequired, "", "")
	stalePre := csProbeHeaders(t, tenantID, adminID, "p1", `"3"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-rate-stale"})
	csWantError(t, stalePre, http.StatusPreconditionFailed, modelapi.CodeRevConflict, modelapi.ReasonStale, "")
	badProfile := csProbeHeaders(t, tenantID, adminID, "p999", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-rate-profile"})
	csWantError(t, badProfile, http.StatusUnprocessableEntity, modelapi.CodeInvalidProfile, modelapi.ReasonInvalid, "profile_id")

	// A crashed probe leaves its in_progress placeholder; replaying the same
	// key returns IN_PROGRESS and never re-sends automatically.
	crashKey := uuid.NewString()
	crashDigest := modelAPITestRequestDigest(modelapi.TestRequest{ProfileID: "p1"}, `"4"`)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, result_version, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, 'in_progress', 4, now() + interval '1 hour')
	`, tenantID, adminID, modelAPITenantTestRouteScope, crashKey, crashDigest); err != nil {
		t.Fatalf("insert crashed probe placeholder: %v", err)
	}
	crashResp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, crashKey, map[string]string{"X-Request-ID": "cs-rate-crash"})
	csWantError(t, crashResp, http.StatusConflict, modelapi.CodeInProgress, "", "")
	if calls.count() != 3 {
		t.Fatalf("crashed probe placeholder sent outbound calls: total %d", calls.count())
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantTestRouteScope); got != 4 {
		t.Fatalf("probe command rows = %d, want 4 (3 probes + crash placeholder)", got)
	}
	// 2 seed + bind + enable + 3*(dispatch+succeeded) + 7 rejections.
	bsAssertAuditSweep(t, tenantID, startedAt, 17, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIProbeAuditFailureBlocksEgress covers the MAP-10 C05ST rule:
// a failed audit pre-write blocks any outbound call and rolls back admission,
// and a failed binding audit rolls back credential binding.
func TestModelAPIProbeAuditFailureBlocksEgress(t *testing.T) {
	fixture := newCSFixture(t)
	t.Run("probe", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		csSeedFull(t, tenantID, adminID)
		secret := "sk-audit-probe-" + uuid.NewString()[:8]
		version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
		csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
		if enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString()); enabled.Rev != 4 || !enabled.Enabled {
			t.Fatalf("enable projection = %+v", enabled)
		}
		genBefore := csReadConfigRow(t, tenantID).Generation
		calls := csInstallProbeTransport(t, nil)

		drop := bsInstallAuditFailTrigger(t, tenantID)
		key := uuid.NewString()
		resp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key, map[string]string{"X-Request-ID": "cs-audit-fail"})
		csWantError(t, resp, http.StatusServiceUnavailable, modelapi.CodeDependencyUnavailable, "", "")
		if calls.count() != 0 {
			t.Fatalf("audit pre-write failure sent %d outbound calls, want 0", calls.count())
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantTestRouteScope); got != 0 {
			t.Fatalf("audit pre-write failure left %d probe command rows, want 0", got)
		}
		row := csReadConfigRow(t, tenantID)
		if row.Rev != 4 || row.Generation != genBefore || !row.Enabled {
			t.Fatalf("audit pre-write failure changed config: %+v", row)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 4 {
			t.Fatalf("audit rows while trigger installed = %d, want 4", got)
		}
		drop()
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 4 {
			t.Fatalf("audit rows after failed attempt = %d, want 4 (failure audit also blocked)", got)
		}

		// After the fault is cleared the same key is admitted once and audited.
		ok := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key, map[string]string{"X-Request-ID": "cs-audit-ok"}).Want(http.StatusOK)
		assertModelAPIHeaders(t, ok, "")
		assertModelAPIResultVersion(t, ok, "4")
		out := csDecodeTestResponse(t, ok)
		if !out.OK || out.RequestID != "cs-audit-ok" {
			t.Fatalf("probe after audit recovery = %+v", out)
		}
		if calls.count() != 1 {
			t.Fatalf("outbound calls after audit recovery = %d, want 1", calls.count())
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestDispatched); got != 1 {
			t.Fatalf("dispatch audit rows = %d, want 1", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 1 {
			t.Fatalf("succeeded audit rows = %d, want 1", got)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("binding", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		seed := csSeedFull(t, tenantID, adminID)
		secret := "sk-audit-bind-" + uuid.NewString()[:8]
		version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)

		drop := bsInstallAuditFailTrigger(t, tenantID)
		key := uuid.NewString()
		resp := csBind(t, tenantID, adminID, version.String(), `"2"`, key)
		csWantError(t, resp, http.StatusServiceUnavailable, modelapi.CodeDependencyUnavailable, "", "")
		row := csReadConfigRow(t, tenantID)
		if row.Rev != 2 || row.SecretVersion != "" || row.RotationPending || row.Generation != seed.Generation || row.Enabled {
			t.Fatalf("failed binding audit changed config: %+v", row)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 0 {
			t.Fatalf("failed binding audit left secret command rows = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
			t.Fatalf("failed binding audit left outbox rows = %d, want 2", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 2 {
			t.Fatalf("audit rows while bind trigger installed = %d, want 2", got)
		}
		drop()
		ok := csBind(t, tenantID, adminID, version.String(), `"2"`, key).Want(http.StatusOK)
		cfg := csDecodeTenant(t, ok)
		if cfg.Rev != 3 || !cfg.SecretConfigured {
			t.Fatalf("bind after audit recovery = %+v", cfg)
		}
		bound := bsSingleAudit(t, tenantID, modelAPIActionSecretBound, audit.ResultSuccess)
		bsAssertChanged(t, bound, 2, 3, []string{"secret_version"})
		bsAssertAuditSweep(t, tenantID, startedAt, 3, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("finalize_failure_returns_503_and_never_resends", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		csSeedFull(t, tenantID, adminID)
		secret := "sk-finalize-" + uuid.NewString()[:8]
		version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
		csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
		if enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString()); enabled.Rev != 4 || !enabled.Enabled {
			t.Fatalf("enable projection = %+v", enabled)
		}
		var dropTrigger func()
		installed := false
		calls := csInstallProbeTransport(t, func(index int, call csCapturedProbe) (*http.Response, error) {
			if !installed {
				installed = true
				dropTrigger = bsInstallAuditFailTrigger(t, tenantID)
			}
			return csJSONResponse(http.StatusOK, `{"id":"probe-ok","choices":[]}`), nil
		})
		key := uuid.NewString()
		resp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key, map[string]string{"X-Request-ID": "cs-finalize-fail"})
		csWantError(t, resp, http.StatusServiceUnavailable, modelapi.CodeDependencyUnavailable, "", "")
		if calls.count() != 1 {
			t.Fatalf("finalize failure outbound calls = %d, want 1", calls.count())
		}
		if dropTrigger == nil {
			t.Fatalf("transport did not install the finalize audit fault")
		}
		dropTrigger()
		var status string
		var payload *string
		if err := testPool.QueryRow(context.Background(), `SELECT status, result_payload::text FROM model_command WHERE tenant_id=$1::uuid AND key=$2::uuid`, tenantID, key).Scan(&status, &payload); err != nil {
			t.Fatalf("read probe command after finalize failure: %v", err)
		}
		if status != modelapi.CommandStatusInProgress || payload != nil {
			t.Fatalf("probe command after finalize failure = status %s payload %v, want in_progress/NULL", status, payload)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
			t.Fatalf("succeeded audit rows after finalize failure = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 0 {
			t.Fatalf("failed audit rows after finalize failure = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 5 {
			t.Fatalf("audit rows after finalize failure = %d, want 5 (setup 4 + dispatch)", got)
		}

		// With the outcome stuck in_progress, a replay returns IN_PROGRESS and
		// never re-sends automatically.
		replay := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key, map[string]string{"X-Request-ID": "cs-finalize-fail-replay"})
		csWantError(t, replay, http.StatusConflict, modelapi.CodeInProgress, "", "")
		if calls.count() != 1 {
			t.Fatalf("in_progress replay sent outbound calls: total %d, want 1", calls.count())
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
	})
}

// TestModelAPIProbeFailureTimeoutAndReplay covers provider failures, timeout,
// failure/success replay without resend, and the fourth-probe budget.
func TestModelAPIProbeFailureTimeoutAndReplay(t *testing.T) {
	csEnsureMinuteFresh(t)
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	csSeedFull(t, tenantID, adminID)
	secret := "sk-probe-fail-" + uuid.NewString()[:8]
	version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
	csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	if enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString()); enabled.Rev != 4 || !enabled.Enabled {
		t.Fatalf("enable projection = %+v", enabled)
	}
	genBefore := csReadConfigRow(t, tenantID).Generation
	calls := csInstallProbeTransport(t, func(index int, call csCapturedProbe) (*http.Response, error) {
		switch index {
		case 0:
			return csJSONResponse(http.StatusInternalServerError, `{"error":"upstream down"}`), nil
		case 1:
			return nil, context.DeadlineExceeded
		default:
			return csJSONResponse(http.StatusOK, `{"id":"probe-ok","choices":[]}`), nil
		}
	})
	var bodies []string
	collect := func(resp *testutil.Response) *testutil.Response {
		bodies = append(bodies, resp.Text())
		return resp
	}

	key1, key2, key3 := uuid.NewString(), uuid.NewString(), uuid.NewString()
	failResp := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key1, map[string]string{"X-Request-ID": "cs-fail-1"}))
	csWantError(t, failResp, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")
	if strings.Contains(failResp.Text(), "upstream down") {
		t.Fatalf("provider response body leaked to client: %s", failResp.Text())
	}
	if calls.count() != 1 {
		t.Fatalf("calls after provider failure = %d, want 1", calls.count())
	}
	var payload string
	if err := testPool.QueryRow(context.Background(), `SELECT result_payload::text FROM model_command WHERE tenant_id=$1::uuid AND key=$2::uuid`, tenantID, key1).Scan(&payload); err != nil {
		t.Fatalf("read failed probe payload: %v", err)
	}
	for _, forbidden := range []string{secret, version.String(), "upstream down", "echo"} {
		if strings.Contains(payload, forbidden) {
			t.Fatalf("failed probe payload leaked %q: %s", forbidden, payload)
		}
	}
	if !strings.Contains(payload, string(modelapi.CodeProviderFailed)) || !strings.Contains(payload, string(modelapi.ReasonUpstream)) {
		t.Fatalf("failed probe payload = %s, want frozen code/reason", payload)
	}

	timeoutResp := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key2, map[string]string{"X-Request-ID": "cs-fail-2"}))
	csWantError(t, timeoutResp, http.StatusGatewayTimeout, modelapi.CodeTimeout, modelapi.ReasonUpstream, "")
	if calls.count() != 2 {
		t.Fatalf("calls after timeout = %d, want 2", calls.count())
	}

	okResp := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key3, map[string]string{"X-Request-ID": "cs-fail-3"}).Want(http.StatusOK))
	assertModelAPIHeaders(t, okResp, "")
	assertModelAPIResultVersion(t, okResp, "4")
	firstOK := csDecodeTestResponse(t, okResp)
	if !firstOK.OK || firstOK.RequestID != "cs-fail-3" {
		t.Fatalf("successful probe = %+v", firstOK)
	}
	if calls.count() != 3 {
		t.Fatalf("calls after success = %d, want 3", calls.count())
	}

	// Replaying the failed and timed-out probes returns the original frozen
	// error classes without sending again or adding audit rows.
	replayFail := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key1, map[string]string{"X-Request-ID": "cs-fail-1-replay"}))
	csWantError(t, replayFail, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")
	replayTimeout := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key2, map[string]string{"X-Request-ID": "cs-fail-2-replay"}))
	csWantError(t, replayTimeout, http.StatusGatewayTimeout, modelapi.CodeTimeout, modelapi.ReasonUpstream, "")
	replayOK := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, key3, map[string]string{"X-Request-ID": "cs-fail-3-replay"}).Want(http.StatusOK))
	assertModelAPIHeaders(t, replayOK, "")
	assertModelAPIResultVersion(t, replayOK, "4")
	secondOK := csDecodeTestResponse(t, replayOK)
	if secondOK.RequestID != firstOK.RequestID || secondOK.LatencyMS != firstOK.LatencyMS {
		t.Fatalf("success replay = %+v, want original %+v", secondOK, firstOK)
	}
	if calls.count() != 3 {
		t.Fatalf("replays sent outbound calls: total %d, want 3", calls.count())
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 2 {
		t.Fatalf("failed probe audit rows after replays = %d, want 2", got)
	}
	row := csReadConfigRow(t, tenantID)
	if row.Rev != 4 || row.Generation != genBefore || !row.Enabled {
		t.Fatalf("probes changed config: %+v", row)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 10, bsAuditPair(audit.ActorUser, adminID))

	// The fourth fresh probe is rate limited.
	csWantError(t, csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-fail-4"}),
		http.StatusTooManyRequests, modelapi.CodeRateLimited, modelapi.ReasonLimit, "")
	if calls.count() != 3 {
		t.Fatalf("rate-limited probe sent outbound calls: total %d", calls.count())
	}
	for _, body := range bodies {
		if strings.Contains(body, secret) || strings.Contains(body, version.String()) {
			t.Fatalf("probe response leaked credential details: %s", body)
		}
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 11, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIProbeRequestValidationAndConfigGuards covers probe preconditions,
// body validation, profile availability, credential validity windows, file
// permissions and fail-closed deployment configuration.
func TestModelAPIProbeRequestValidationAndConfigGuards(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	calls := csInstallProbeTransport(t, nil)

	// Unconfigured tenant.
	unconfigured := csTest(t, tenantID, adminID, "p1", `"0"`, uuid.NewString())
	csWantError(t, unconfigured, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonMissing, "profile_id")

	csSeedFull(t, tenantID, adminID)
	// Disabled config with no credential.
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"2"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonDisabled, "profile_id")

	secret := "sk-guards-" + uuid.NewString()[:8]
	version := fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
	csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	// Disabled config with a bound credential.
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"3"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonDisabled, "profile_id")
	if enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString()); enabled.Rev != 4 || !enabled.Enabled {
		t.Fatalf("enable projection = %+v", enabled)
	}

	// Missing / invalid Idempotency-Key and malformed body.
	noKey := testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"4"`,
	}, "p1")).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, noKey); ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("missing Idempotency-Key error = %s", ce.Code)
	}
	badKey := testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"4"`, idemKey: "not-a-uuid",
	}, "p1")).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, badKey); ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("invalid Idempotency-Key error = %s", ce.Code)
	}
	badBody := testutil.Call(t, testHandler.TestTenantModelAPI, newCSTestReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, ifMatch: `"4"`, idemKey: uuid.NewString(),
		body: []byte(`{"profile_id":"p1","prompt":"business data"}`),
	}, "")).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, badBody); ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("bad body error = %s", ce.Code)
	}

	// Preconditions and profile availability.
	csWantError(t, csTest(t, tenantID, adminID, "p1", "", uuid.NewString()),
		http.StatusPreconditionRequired, modelapi.CodePreconditionRequired, "", "")
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"3"`, uuid.NewString()),
		http.StatusPreconditionFailed, modelapi.CodeRevConflict, modelapi.ReasonStale, "")
	csWantError(t, csTest(t, tenantID, adminID, "p999", `"4"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidProfile, modelapi.ReasonInvalid, "profile_id")

	// Disable profile p2 while keeping the config enabled; p2 must be refused.
	fullBody := modelAPISample(t, "positive/put_tenant_request.json")
	p2DisabledBody := bsTenantPayload(t, fullBody, func(obj map[string]any) {
		profiles := obj["profiles"].([]any)
		p1 := profiles[0].(map[string]any)
		p1["steps"] = []any{"epic", "story", "issue"}
		p2 := profiles[1].(map[string]any)
		p2["enabled"] = false
		obj["default_profiles"] = map[string]any{"epic": "p1", "story": "p1", "issue": "p1"}
	})
	updated, _ := bsSaveTenant(t, tenantID, adminID, p2DisabledBody, `"4"`, uuid.NewString())
	if updated.Rev != 5 || !updated.Enabled || !updated.Available {
		t.Fatalf("profile update projection = %+v", updated)
	}
	csWantError(t, csTest(t, tenantID, adminID, "p2", `"5"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidProfile, modelapi.ReasonInvalid, "profile_id")

	// Expired credential binding is refused before admission.
	fixture.updateVersion(version, func(entry map[string]any) {
		entry["expires_at"] = time.Now().UTC().Add(-time.Minute).Truncate(time.Second).Format(time.RFC3339)
	})
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"5"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonPolicyDenied, "profile_id")
	fixture.updateVersion(version, func(entry map[string]any) {
		entry["expires_at"] = time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	})

	// Broad file permissions make the credential unreadable.
	secretPath := fixture.secretPath(tenantID, version.String())
	if err := os.Chmod(secretPath, 0o644); err != nil {
		t.Fatalf("chmod secret file: %v", err)
	}
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"5"`, uuid.NewString()),
		http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonNoSecret, "profile_id")
	if err := os.Chmod(secretPath, 0o600); err != nil {
		t.Fatalf("restore secret file mode: %v", err)
	}

	// Missing deployment manifest fails closed.
	t.Setenv(modelapi.EnvModelAPISecretManifest, filepath.Join(t.TempDir(), "absent.json"))
	csWantError(t, csTest(t, tenantID, adminID, "p1", `"5"`, uuid.NewString()),
		http.StatusServiceUnavailable, modelapi.CodeDependencyUnavailable, "", "")
	if calls.count() != 0 {
		t.Fatalf("blocked validation probes sent %d outbound calls, want 0", calls.count())
	}
	t.Setenv(modelapi.EnvModelAPISecretManifest, fixture.manifestPath)

	genBefore := csReadConfigRow(t, tenantID).Generation
	okResp := csProbeHeaders(t, tenantID, adminID, "p1", `"5"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-guard-ok"}).Want(http.StatusOK)
	assertModelAPIHeaders(t, okResp, "")
	assertModelAPIResultVersion(t, okResp, "5")
	out := csDecodeTestResponse(t, okResp)
	if !out.OK || out.RequestID != "cs-guard-ok" || out.LatencyMS < 0 {
		t.Fatalf("probe response = %+v", out)
	}
	if calls.count() != 1 {
		t.Fatalf("outbound calls = %d, want 1", calls.count())
	}
	row := csReadConfigRow(t, tenantID)
	if row.Rev != 5 || row.Generation != genBefore || row.SecretVersion != version.String() || !row.Enabled {
		t.Fatalf("probe changed config: %+v", row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 1 {
		t.Fatalf("secret command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantTestRouteScope); got != 1 {
		t.Fatalf("probe command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 5 {
		t.Fatalf("outbox rows = %d, want 5", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestDispatched); got != 1 {
		t.Fatalf("dispatch audit rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 1 {
		t.Fatalf("succeeded audit rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 1 {
		t.Fatalf("missing-catalog failure audit rows = %d, want 1", got)
	}
	// 5 schema/state audits + 12 rejections + 1 failure + dispatch + success.
	bsAssertAuditSweep(t, tenantID, startedAt, 20, bsAuditPair(audit.ActorUser, adminID))
}

func csSetupProbeReady(t *testing.T, fixture *csFixture) (tenantID, adminID string, versionID uuid.UUID, secret string) {
	t.Helper()
	tenantID, adminID = newModelAPITenant(t)
	csSeedFull(t, tenantID, adminID)
	secret = "sk-ready-" + uuid.NewString()[:8]
	versionID = fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
	csBind(t, tenantID, adminID, versionID.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString())
	if enabled.Rev != 4 || !enabled.Enabled || !enabled.Available {
		t.Fatalf("ready tenant enable projection = %+v", enabled)
	}
	return tenantID, adminID, versionID, secret
}

type csFakeResolver struct {
	mu    sync.Mutex
	addrs []net.IPAddr
	calls int
}

func (r *csFakeResolver) set(ips ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.addrs = r.addrs[:0]
	for _, ip := range ips {
		r.addrs = append(r.addrs, net.IPAddr{IP: net.ParseIP(ip)})
	}
}

func (r *csFakeResolver) lookupCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *csFakeResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	return append([]net.IPAddr(nil), r.addrs...), nil
}

func csSwapEgressOptions(t *testing.T, opts splitllm.EgressOptions) {
	t.Helper()
	prev := testHandler.ModelAPIEgress
	testHandler.ModelAPIEgress = opts
	t.Cleanup(func() { testHandler.ModelAPIEgress = prev })
}

// TestModelAPIProbeEndpointSafetyAndDNS covers MAP-12 C06S2: private endpoints
// cannot be saved or probed, mixed DNS resolution, rebinding and failed key
// rotation all yield zero subsequent outbound sends.
func TestModelAPIProbeEndpointSafetyAndDNS(t *testing.T) {
	fixture := newCSFixture(t)

	t.Run("save_rejects_unsafe_endpoints", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		csSeedFull(t, tenantID, adminID)
		full := modelAPISample(t, "positive/put_tenant_request.json")
		unsafeEndpoints := []string{
			"https://10.0.0.5/v1",
			"https://127.0.0.1/v1",
			"https://169.254.169.254/latest",
			"https://[::1]/v1",
			"https://models.example.com/v1/",
			"http://models.example.com/v1",
			"https://localhost/v1",
		}
		for _, rawURL := range unsafeEndpoints {
			body := bsTenantPayload(t, full, func(obj map[string]any) { obj["base_url"] = rawURL })
			resp := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
				userID: adminID, tenantID: tenantID, body: body, ifMatch: `"2"`, idemKey: uuid.NewString(),
			}))
			csWantError(t, resp, http.StatusUnprocessableEntity, modelapi.CodeUnsafeEndpoint, modelapi.ReasonInvalid, "base_url")
			row := csReadConfigRow(t, tenantID)
			if row.Rev != 2 || row.BaseURL != csBaseURL || row.SecretVersion != "" || row.Enabled {
				t.Fatalf("unsafe endpoint %q changed config: %+v", rawURL, row)
			}
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPITenantSecretRouteScope); got != 0 {
			t.Fatalf("rejected unsafe endpoints created secret command rows = %d", got)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 2+len(unsafeEndpoints), bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("probe_rejects_db_injected_private_endpoint", func(t *testing.T) {
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		calls := csInstallProbeTransport(t, nil)
		if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET base_url=$2 WHERE tenant_id=$1::uuid`, tenantID, "https://127.0.0.1/v1"); err != nil {
			t.Fatalf("inject private base_url: %v", err)
		}
		genBefore := csReadConfigRow(t, tenantID).Generation
		resp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-private-probe"})
		csWantError(t, resp, http.StatusUnprocessableEntity, modelapi.CodeUnsafeEndpoint, modelapi.ReasonInvalid, "base_url")
		if calls.count() != 0 {
			t.Fatalf("private endpoint probe sent %d outbound calls, want 0", calls.count())
		}
		row := csReadConfigRow(t, tenantID)
		if row.Rev != 4 || row.Generation != genBefore || row.SecretVersion != version.String() || !row.Enabled {
			t.Fatalf("private endpoint probe changed config: %+v", row)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 5, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("probe_rejects_mixed_dns_resolution", func(t *testing.T) {
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		resolver := &csFakeResolver{}
		resolver.set("93.184.216.34", "10.0.0.5")
		var dials atomic.Int64
		csSwapEgressOptions(t, splitllm.EgressOptions{
			Resolver: resolver,
			DialFunc: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("dial must not happen for mixed DNS")
			},
		})
		resp := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-dns-mixed"})
		csWantError(t, resp, http.StatusUnprocessableEntity, modelapi.CodeUnsafeEndpoint, modelapi.ReasonInvalid, "base_url")
		if dials.Load() != 0 {
			t.Fatalf("mixed DNS resolution dialed %d times, want 0", dials.Load())
		}
		if resolver.lookupCount() == 0 {
			t.Fatalf("mixed DNS test never resolved the provider host")
		}
		row := csReadConfigRow(t, tenantID)
		if row.Rev != 4 || row.SecretVersion != version.String() {
			t.Fatalf("mixed DNS probe changed config: %+v", row)
		}
		failed := bsAuditRows(t, tenantID, modelAPIActionTestFailed, audit.ResultFailure)
		if len(failed) != 1 || failed[0].ReasonCode != string(modelapi.CodeUnsafeEndpoint) {
			t.Fatalf("mixed DNS failure audits = %+v", failed)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("probe_denies_dns_rebinding_without_new_connection", func(t *testing.T) {
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		resolver := &csFakeResolver{}
		resolver.set("93.184.216.34")
		var dials atomic.Int64
		csSwapEgressOptions(t, splitllm.EgressOptions{
			Resolver: resolver,
			DialFunc: func(ctx context.Context, network, addr string) (net.Conn, error) {
				dials.Add(1)
				return nil, errors.New("simulated dial failure")
			},
		})
		// First probe resolves publicly and attempts the pinned dial.
		first := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-dns-first"})
		csWantError(t, first, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")
		dialsAfterFirst := dials.Load()
		if dialsAfterFirst < 1 {
			t.Fatalf("first public probe dialed %d times, want at least 1", dialsAfterFirst)
		}
		lookupsAfterFirst := resolver.lookupCount()
		if lookupsAfterFirst < 1 {
			t.Fatalf("first public probe did not resolve")
		}

		// Rebind the hostname to a private address: the next probe is denied
		// before any new connection or send.
		resolver.set("10.0.0.5")
		second := csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-dns-rebind"})
		csWantError(t, second, http.StatusUnprocessableEntity, modelapi.CodeUnsafeEndpoint, modelapi.ReasonInvalid, "base_url")
		if dials.Load() != dialsAfterFirst {
			t.Fatalf("rebound hostname opened %d new connections, want 0", dials.Load()-dialsAfterFirst)
		}
		if resolver.lookupCount() <= lookupsAfterFirst {
			t.Fatalf("rebound probe did not re-resolve the hostname")
		}
		row := csReadConfigRow(t, tenantID)
		if row.Rev != 4 || row.SecretVersion != version.String() {
			t.Fatalf("rebinding probe changed config: %+v", row)
		}
		failed := bsAuditRows(t, tenantID, modelAPIActionTestFailed, audit.ResultFailure)
		if len(failed) != 2 || failed[1].ReasonCode != string(modelapi.CodeUnsafeEndpoint) {
			t.Fatalf("rebinding failure audits = %+v", failed)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 8, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("failed_key_rotation_blocks_all_subsequent_sends", func(t *testing.T) {
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		calls := csInstallProbeTransport(t, nil)
		secret2 := "sk-rotation-" + uuid.NewString()[:8]
		version2 := fixture.addVersion(tenantID, secret2, csBaseURL, csEnv, time.Time{}, false)

		if disabled, _ := bsPutState(t, tenantID, adminID, false, `"4"`, uuid.NewString()); disabled.Rev != 5 || disabled.Enabled {
			t.Fatalf("disable projection = %+v", disabled)
		}
		rotFail := csBind(t, tenantID, adminID, uuid.NewString(), `"5"`, uuid.NewString())
		csWantError(t, rotFail, http.StatusNotFound, modelapi.CodeNotFound, "", "")
		row := csReadConfigRow(t, tenantID)
		if !row.RotationPending || row.SecretVersion != version.String() || row.Rev != 5 {
			t.Fatalf("failed rotation row = %+v", row)
		}
		blocked := csProbeHeaders(t, tenantID, adminID, "p1", `"5"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-rot-blocked"})
		csWantError(t, blocked, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonDisabled, "profile_id")
		enablePending := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"5"`, idemKey: uuid.NewString(),
		}))
		csWantError(t, enablePending, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonPolicyDenied, "")
		if calls.count() != 0 {
			t.Fatalf("failed rotation allowed %d outbound calls, want 0", calls.count())
		}

		csBind(t, tenantID, adminID, version2.String(), `"5"`, uuid.NewString()).Want(http.StatusOK)
		enabled, _ := bsPutState(t, tenantID, adminID, true, `"6"`, uuid.NewString())
		if enabled.Rev != 7 || !enabled.Enabled || !enabled.Available {
			t.Fatalf("post-rotation enable projection = %+v", enabled)
		}
		ok := csProbeHeaders(t, tenantID, adminID, "p1", `"7"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-rot-ok"}).Want(http.StatusOK)
		assertModelAPIHeaders(t, ok, "")
		assertModelAPIResultVersion(t, ok, "7")
		if out := csDecodeTestResponse(t, ok); !out.OK || out.RequestID != "cs-rot-ok" {
			t.Fatalf("post-rotation probe = %+v", out)
		}
		if calls.count() != 1 {
			t.Fatalf("post-rotation probe outbound calls = %d, want 1", calls.count())
		}
		if sent := calls.snapshot()[0]; sent.Authorization != "Bearer "+secret2 {
			t.Fatalf("post-rotation probe auth = %q, want rotated credential", sent.Authorization)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, len(bsAllAuditRows(t, tenantID)), bsAuditPair(audit.ActorUser, adminID))
	})
}

// TestModelAPIProbeRejectsReflectedSecretWithoutLeak covers MAP-07 C04S:
// reflected credentials in provider bodies or headers fail the probe and never
// appear in responses, errors, audit rows, command payloads or logs.
func TestModelAPIProbeRejectsReflectedSecretWithoutLeak(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID, version, secret := csSetupProbeReady(t, fixture)
	startedAt := time.Now()
	logs := csCaptureLogs(t)
	calls := csInstallProbeTransport(t, func(index int, call csCapturedProbe) (*http.Response, error) {
		switch index {
		case 0:
			return csJSONResponse(http.StatusOK, `{"id":"reflected","choices":[],"echo":"`+secret+`"}`), nil
		case 1:
			resp := csJSONResponse(http.StatusOK, `{"id":"reflected-header","choices":[]}`)
			resp.Header.Set("X-Echo", secret)
			return resp, nil
		default:
			return csJSONResponse(http.StatusOK, `{"id":"probe-ok","choices":[]}`), nil
		}
	})
	var bodies []string
	collect := func(resp *testutil.Response) *testutil.Response {
		bodies = append(bodies, resp.Text())
		return resp
	}

	keyBody := uuid.NewString()
	bodyReflection := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, keyBody, map[string]string{"X-Request-ID": "cs-refl-body"}))
	csWantError(t, bodyReflection, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")
	if strings.Contains(bodyReflection.Text(), secret) {
		t.Fatalf("body reflection leaked credential: %s", bodyReflection.Text())
	}
	if calls.count() != 1 {
		t.Fatalf("outbound calls after body reflection = %d, want 1", calls.count())
	}
	// Replaying a reflected failure returns the same error without re-sending.
	bodyReplay := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, keyBody, map[string]string{"X-Request-ID": "cs-refl-body-replay"}))
	csWantError(t, bodyReplay, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")
	if calls.count() != 1 {
		t.Fatalf("replayed reflection sent outbound calls: total %d", calls.count())
	}

	headerReflection := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-refl-header"}))
	csWantError(t, headerReflection, http.StatusBadGateway, modelapi.CodeProviderFailed, modelapi.ReasonUpstream, "")

	okResp := collect(csProbeHeaders(t, tenantID, adminID, "p1", `"4"`, uuid.NewString(), map[string]string{"X-Request-ID": "cs-refl-ok"}).Want(http.StatusOK))
	assertModelAPIHeaders(t, okResp, "")
	assertModelAPIResultVersion(t, okResp, "4")
	if out := csDecodeTestResponse(t, okResp); !out.OK || out.RequestID != "cs-refl-ok" {
		t.Fatalf("post-reflection probe = %+v", out)
	}
	if calls.count() != 3 {
		t.Fatalf("outbound calls = %d, want 3", calls.count())
	}
	row := csReadConfigRow(t, tenantID)
	if row.Rev != 4 || row.SecretVersion != version.String() || !row.Enabled {
		t.Fatalf("reflection probes changed config: %+v", row)
	}

	// Reflection outcomes are audited as failures without any secret material.
	dispatched := bsAuditRows(t, tenantID, modelAPIActionTestDispatched, audit.ResultSuccess)
	if len(dispatched) != 3 {
		t.Fatalf("dispatch audits = %d, want 3", len(dispatched))
	}
	failed := bsAuditRows(t, tenantID, modelAPIActionTestFailed, audit.ResultFailure)
	if len(failed) != 2 {
		t.Fatalf("failure audits = %d, want 2", len(failed))
	}
	for _, a := range failed {
		if a.ReasonCode != string(modelapi.CodeProviderFailed) {
			t.Fatalf("reflection failure reason = %q, want PROVIDER_FAILED", a.ReasonCode)
		}
	}
	succeeded := bsAuditRows(t, tenantID, modelAPIActionTestSucceeded, audit.ResultSuccess)
	if len(succeeded) != 1 {
		t.Fatalf("success audits = %d, want 1", len(succeeded))
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 10, bsAuditPair(audit.ActorUser, adminID))

	for _, body := range bodies {
		for _, forbidden := range []string{secret, version.String()} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("response leaked %q: %s", forbidden, body)
			}
		}
	}
	for _, a := range bsAllAuditRows(t, tenantID) {
		for _, forbidden := range []string{secret, version.String()} {
			if strings.Contains(a.Metadata, forbidden) || strings.Contains(a.ReasonCode, forbidden) {
				t.Fatalf("audit row leaked %q: %+v", forbidden, a)
			}
		}
	}
	cmdRows, err := testPool.Query(context.Background(), `SELECT request_digest, COALESCE(result_payload::text,'') FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	if err != nil {
		t.Fatalf("query commands: %v", err)
	}
	for cmdRows.Next() {
		var digest, payload string
		if err := cmdRows.Scan(&digest, &payload); err != nil {
			t.Fatalf("scan command: %v", err)
		}
		for _, forbidden := range []string{secret, version.String(), "reflected", "echo"} {
			if strings.Contains(payload, forbidden) || strings.Contains(digest, forbidden) {
				t.Fatalf("command row leaked %q: digest=%s payload=%s", forbidden, digest, payload)
			}
		}
	}
	cmdRows.Close()
	logText := logs.String()
	for _, forbidden := range []string{secret, version.String()} {
		if strings.Contains(logText, forbidden) {
			t.Fatalf("logs leaked %q: %s", forbidden, logText)
		}
	}
}

type csCatalogTracker struct {
	mu       sync.Mutex
	catalogs []*modelapi.SecretCatalog
}

func csInstallCatalogTracker(t *testing.T) *csCatalogTracker {
	t.Helper()
	tracker := &csCatalogTracker{}
	prev := testHandler.ModelAPISecretCatalog
	testHandler.ModelAPISecretCatalog = func() (*modelapi.SecretCatalog, error) {
		catalog, err := modelapi.LoadSecretCatalogFromEnv()
		if err == nil && catalog != nil {
			tracker.mu.Lock()
			tracker.catalogs = append(tracker.catalogs, catalog)
			tracker.mu.Unlock()
		}
		return catalog, err
	}
	t.Cleanup(func() { testHandler.ModelAPISecretCatalog = prev })
	return tracker
}

func (tr *csCatalogTracker) totalReads() int64 {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	var total int64
	for _, catalog := range tr.catalogs {
		total += catalog.ReadCount()
	}
	return total
}

func csSeedFullWithLimit(t *testing.T, tenantID, adminID string, maxRequestsPerMinute int64) modelapi.TenantConfigResponse {
	t.Helper()
	mutate := func(obj map[string]any) {
		limits, ok := obj["limits"].(map[string]any)
		if !ok {
			t.Fatalf("seed payload missing limits object")
		}
		limits["max_requests_per_minute"] = float64(maxRequestsPerMinute)
	}
	first := bsTenantPayload(t, modelAPISample(t, "positive/put_tenant_first_create_request.json"), mutate)
	seed, _ := bsSaveTenant(t, tenantID, adminID, first, `"0"`, uuid.NewString())
	if seed.Rev != 1 {
		t.Fatalf("seed rev = %d, want 1", seed.Rev)
	}
	full := bsTenantPayload(t, modelAPISample(t, "positive/put_tenant_request.json"), mutate)
	out, _ := bsSaveTenant(t, tenantID, adminID, full, `"1"`, uuid.NewString())
	if out.Rev != 2 || out.Enabled || out.Limits == nil || out.Limits.MaxRequestsPerMinute != maxRequestsPerMinute {
		t.Fatalf("full seed = %+v, want rev 2 disabled with limit %d", out, maxRequestsPerMinute)
	}
	return out
}

func csSetupProbeReadyWithLimit(t *testing.T, fixture *csFixture, maxRequestsPerMinute int64) (tenantID, adminID string, versionID uuid.UUID, secret string) {
	t.Helper()
	tenantID, adminID = newModelAPITenant(t)
	csSeedFullWithLimit(t, tenantID, adminID, maxRequestsPerMinute)
	secret = "sk-limit-" + uuid.NewString()[:8]
	versionID = fixture.addVersion(tenantID, secret, csBaseURL, csEnv, time.Time{}, false)
	csBind(t, tenantID, adminID, versionID.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	enabled, _ := bsPutState(t, tenantID, adminID, true, `"3"`, uuid.NewString())
	if enabled.Rev != 4 || !enabled.Enabled || !enabled.Available {
		t.Fatalf("ready tenant enable projection = %+v", enabled)
	}
	return tenantID, adminID, versionID, secret
}

func csReserveShared(t *testing.T, tenantID string, class modelapi.RateLimitClass, sharedLimit, probeLimit int64) modelapi.RateLimitReservation {
	t.Helper()
	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin shared rate reservation: %v", err)
	}
	reservation, err := modelapi.ReserveRateLimit(ctx, tx, tenantID, class, sharedLimit, probeLimit)
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("ReserveRateLimit(%s): %v", class, err)
	}
	if !reservation.Allowed {
		_ = tx.Rollback(ctx)
		return reservation
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit shared rate reservation: %v", err)
	}
	return reservation
}

func csReadProbeCommand(t *testing.T, tenantID, key string) (string, *string) {
	t.Helper()
	var status string
	var payload *string
	if err := testPool.QueryRow(context.Background(), `
		SELECT status, result_payload::text FROM model_command
		WHERE tenant_id=$1::uuid AND route_scope=$2 AND key=$3::uuid
	`, tenantID, modelAPITenantTestRouteScope, key).Scan(&status, &payload); err != nil {
		t.Fatalf("read probe command %s: %v", key, err)
	}
	return status, payload
}

type csPausedProbe struct {
	admitted   chan struct{}
	resumeCh   chan struct{}
	resumeOnce sync.Once
	rec        *httptest.ResponseRecorder
	done       chan struct{}
	key        string
}

func csStartPausedProbe(t *testing.T, tenantID, adminID, profileID, ifMatch, requestID string) *csPausedProbe {
	t.Helper()
	p := &csPausedProbe{
		admitted: make(chan struct{}),
		resumeCh: make(chan struct{}),
		rec:      httptest.NewRecorder(),
		done:     make(chan struct{}),
		key:      uuid.NewString(),
	}
	prev := testHandler.ModelAPIProbeBeforeSend
	testHandler.ModelAPIProbeBeforeSend = func(context.Context) {
		close(p.admitted)
		<-p.resumeCh
	}
	req := csTestReq(t, tenantID, adminID, profileID, ifMatch, p.key)
	req.Header.Set("X-Request-ID", requestID)
	go func() {
		testHandler.TestTenantModelAPI(p.rec, req)
		close(p.done)
	}()
	t.Cleanup(func() {
		p.Resume()
		select {
		case <-p.done:
		case <-time.After(5 * time.Second):
		}
		testHandler.ModelAPIProbeBeforeSend = prev
	})
	return p
}

func (p *csPausedProbe) Resume() {
	p.resumeOnce.Do(func() { close(p.resumeCh) })
}

func (p *csPausedProbe) waitAdmitted(t *testing.T) {
	t.Helper()
	select {
	case <-p.admitted:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not reach the post-admission pause")
	}
}

func (p *csPausedProbe) waitDone(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not finish after resume")
	}
}

func csDecodeRecorderError(t *testing.T, rec *httptest.ResponseRecorder, status int, code modelapi.ErrorCode, reason modelapi.Reason, field string) modelapi.ErrorResponse {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var ce modelapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ce); err != nil {
		t.Fatalf("decode error envelope: %v: %s", err, rec.Body.String())
	}
	if err := modelapi.ValidateErrorResponse(ce); err != nil {
		t.Fatalf("invalid error envelope: %v: %s", err, rec.Body.String())
	}
	if ce.Code != code {
		t.Fatalf("error code = %s, want %s: %s", ce.Code, code, rec.Body.String())
	}
	if reason != "" && (ce.Reason == nil || *ce.Reason != reason) {
		t.Fatalf("error reason = %v, want %s: %s", ce.Reason, reason, rec.Body.String())
	}
	if field != "" && ce.Field != field {
		t.Fatalf("error field = %q, want %q: %s", ce.Field, field, rec.Body.String())
	}
	return ce
}

// TestModelAPISecretSameVersionRevalidatesCatalog covers the same-version noop
// binding path: a revoked or expired version must be rejected even when it is
// already bound, while a valid same-version re-bind remains a noop.
func TestModelAPISecretSameVersionRevalidatesCatalog(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	csSeedFull(t, tenantID, adminID)
	tracker := csInstallCatalogTracker(t)
	version := fixture.addVersion(tenantID, "sk-noop-"+uuid.NewString()[:8], csBaseURL, csEnv, time.Time{}, false)

	bind1 := csBind(t, tenantID, adminID, version.String(), `"2"`, uuid.NewString()).Want(http.StatusOK)
	if cfg := csDecodeTenant(t, bind1); cfg.Rev != 3 || !cfg.SecretConfigured {
		t.Fatalf("first bind projection = %+v", cfg)
	}
	rowBefore := csReadConfigRow(t, tenantID)

	// Revoked same-version binding must be rejected without changing rev,
	// generation, secret version or creating a noop audit.
	fixture.setRevoked(version, true)
	revokedNoop := csBind(t, tenantID, adminID, version.String(), `"3"`, uuid.NewString())
	csWantError(t, revokedNoop, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonPolicyDenied, "version_id")
	if row := csReadConfigRow(t, tenantID); row != rowBefore {
		t.Fatalf("revoked same-version bind changed config: before=%+v after=%+v", rowBefore, row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionNoop); got != 0 {
		t.Fatalf("revoked same-version bind wrote %d noop audits, want 0", got)
	}

	// Expired same-version binding is also rejected during revalidation.
	fixture.setRevoked(version, false)
	fixture.updateVersion(version, func(entry map[string]any) {
		entry["expires_at"] = time.Now().UTC().Add(-time.Minute).Truncate(time.Second).Format(time.RFC3339)
	})
	expiredNoop := csBind(t, tenantID, adminID, version.String(), `"3"`, uuid.NewString())
	csWantError(t, expiredNoop, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonPolicyDenied, "version_id")
	if row := csReadConfigRow(t, tenantID); row != rowBefore {
		t.Fatalf("expired same-version bind changed config: before=%+v after=%+v", rowBefore, row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionNoop); got != 0 {
		t.Fatalf("expired same-version bind wrote %d noop audits, want 0", got)
	}

	// Restore a valid window: the same-version bind succeeds as a noop.
	fixture.updateVersion(version, func(entry map[string]any) {
		entry["expires_at"] = time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second).Format(time.RFC3339)
	})
	ok := csBind(t, tenantID, adminID, version.String(), `"3"`, uuid.NewString()).Want(http.StatusOK)
	if cfg := csDecodeTenant(t, ok); cfg.Rev != 3 || cfg.Generation != rowBefore.Generation {
		t.Fatalf("valid same-version noop changed rev/generation: %+v", cfg)
	}
	if row := csReadConfigRow(t, tenantID); row != rowBefore {
		t.Fatalf("valid same-version noop changed config: before=%+v after=%+v", rowBefore, row)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionNoop); got != 1 {
		t.Fatalf("valid same-version noop audits = %d, want 1", got)
	}
	if reads := tracker.totalReads(); reads != 0 {
		t.Fatalf("binding/noop plaintext reads = %d, want 0", reads)
	}
	// Seed 2 + bind + revoked rejection + expired rejection + noop = 6.
	bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIProbeSharedRateLimit covers the shared per-tenant request meter:
// probe and inference reservations consume the same calendar-minute window in
// both directions, a shared-quota rejection is 429 with zero egress, and
// management/admission/limit-rejection paths never read credential plaintext.
func TestModelAPIProbeSharedRateLimit(t *testing.T) {
	csEnsureMinuteFresh(t)
	t.Run("shared_quota_exhausted_rejects_probe_without_plaintext_read", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, _, _ := csSetupProbeReadyWithLimit(t, fixture, 2)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)

		// Simulate two non-probe shared requests consuming the tenant's
		// max_requests_per_minute budget before the probe is admitted.
		for i := 0; i < 2; i++ {
			res := csReserveShared(t, tenantID, modelapi.RateLimitClassInference, 2, 0)
			if !res.Allowed || res.TotalUsed != int64(i+1) || res.ProbeUsed != 0 {
				t.Fatalf("inference reservation %d = %+v, want allowed total=%d probe=0", i+1, res, i+1)
			}
		}
		key := uuid.NewString()
		resp := csTest(t, tenantID, adminID, "p1", `"4"`, key)
		csWantError(t, resp, http.StatusTooManyRequests, modelapi.CodeRateLimited, modelapi.ReasonLimit, "")
		if calls.count() != 0 {
			t.Fatalf("shared-quota rejected probe sent %d outbound calls, want 0", calls.count())
		}
		if reads := tracker.totalReads(); reads != 0 {
			t.Fatalf("rate-limited probe admission plaintext reads = %d, want 0", reads)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND key=$2::uuid`, tenantID, key); got != 0 {
			t.Fatalf("rate-limited probe persisted %d command rows, want 0", got)
		}
		var totalUsed, probeUsed int64
		if err := testPool.QueryRow(context.Background(), `
			SELECT COALESCE(sum(total_used),0), COALESCE(sum(probe_used),0)
			FROM model_api_rate_limit_window
			WHERE tenant_id=$1::uuid AND window_start=date_trunc('minute', now())
		`, tenantID).Scan(&totalUsed, &probeUsed); err != nil {
			t.Fatalf("read rate window after probe rejection: %v", err)
		}
		if totalUsed != 2 || probeUsed != 0 {
			t.Fatalf("rate window after probe rejection = total %d probe %d, want 2/0", totalUsed, probeUsed)
		}
		further := csReserveShared(t, tenantID, modelapi.RateLimitClassInference, 2, 0)
		if further.Allowed {
			t.Fatalf("inference reservation after shared limit exhausted = %+v, want denied", further)
		}
		// Seed 2 + bind + enable + rejected probe = 5 audits.
		bsAssertAuditSweep(t, tenantID, startedAt, 5, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("probe_reservations_block_further_shared_requests", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, _, _ := csSetupProbeReadyWithLimit(t, fixture, 2)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)

		for i := 1; i <= 2; i++ {
			resp := csTest(t, tenantID, adminID, "p1", `"4"`, uuid.NewString()).Want(http.StatusOK)
			if out := csDecodeTestResponse(t, resp); !out.OK {
				t.Fatalf("probe %d response = %+v", i, out)
			}
		}
		if calls.count() != 2 {
			t.Fatalf("outbound calls after two allowed probes = %d, want 2", calls.count())
		}
		if reads := tracker.totalReads(); reads != 2 {
			t.Fatalf("plaintext reads after two authorized probes = %d, want 2 (one per send)", reads)
		}
		// Third probe is blocked by the shared tenant limit even though the
		// dedicated probe budget (3/min) still has one slot.
		third := csTest(t, tenantID, adminID, "p1", `"4"`, uuid.NewString())
		csWantError(t, third, http.StatusTooManyRequests, modelapi.CodeRateLimited, modelapi.ReasonLimit, "")
		if calls.count() != 2 {
			t.Fatalf("shared-quota rejected third probe sent outbound calls: total %d, want 2", calls.count())
		}
		if reads := tracker.totalReads(); reads != 2 {
			t.Fatalf("shared-quota rejected third probe read plaintext: total reads %d, want 2", reads)
		}
		var totalUsed, probeUsed int64
		if err := testPool.QueryRow(context.Background(), `
			SELECT COALESCE(sum(total_used),0), COALESCE(sum(probe_used),0)
			FROM model_api_rate_limit_window
			WHERE tenant_id=$1::uuid AND window_start=date_trunc('minute', now())
		`, tenantID).Scan(&totalUsed, &probeUsed); err != nil {
			t.Fatalf("read rate window after probes: %v", err)
		}
		if totalUsed != 2 || probeUsed != 2 {
			t.Fatalf("rate window after two probes = total %d probe %d, want 2/2", totalUsed, probeUsed)
		}
		// Probe consumption is visible to a subsequent shared inference
		// reservation: the tenant budget is exhausted.
		blocked := csReserveShared(t, tenantID, modelapi.RateLimitClassInference, 2, 0)
		if blocked.Allowed {
			t.Fatalf("inference reservation after probe quota consumed = %+v, want denied", blocked)
		}
		// Seed 2 + bind + enable + 2*(dispatch+succeeded) + rejected third = 9.
		bsAssertAuditSweep(t, tenantID, startedAt, 9, bsAuditPair(audit.ActorUser, adminID))
	})
}

// TestModelAPIProbeSendBoundaryConcurrency pauses after admission commit,
// completes a configuration or catalog change, then resumes the old request.
// The send-boundary fence must reject the old generation before any bytes are
// read from the credential or sent to the provider.
func TestModelAPIProbeSendBoundaryConcurrency(t *testing.T) {
	t.Run("disabled_after_admission", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, _, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)

		paused := csStartPausedProbe(t, tenantID, adminID, "p1", `"4"`, "cs-conc-disabled")
		paused.waitAdmitted(t)
		if calls.count() != 0 {
			t.Fatalf("paused probe sent before resume: %d", calls.count())
		}
		disabled, _ := bsPutState(t, tenantID, adminID, false, `"4"`, uuid.NewString())
		if disabled.Rev != 5 || disabled.Enabled {
			t.Fatalf("disable while probe paused = %+v", disabled)
		}
		paused.Resume()
		paused.waitDone(t)
		csDecodeRecorderError(t, paused.rec, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonDisabled, "profile_id")
		if calls.count() != 0 {
			t.Fatalf("disabled old probe sent %d outbound calls, want 0", calls.count())
		}
		if reads := tracker.totalReads(); reads != 0 {
			t.Fatalf("disabled old probe plaintext reads = %d, want 0", reads)
		}
		if status, _ := csReadProbeCommand(t, tenantID, paused.key); status != modelapi.CommandStatusFailed {
			t.Fatalf("disabled old probe command status = %s, want failed", status)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
			t.Fatalf("disabled old probe success audits = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 1 {
			t.Fatalf("disabled old probe failure audits = %d, want 1", got)
		}
		// Replaying the rejected key returns the frozen failure without sending.
		replay := csTest(t, tenantID, adminID, "p1", `"4"`, paused.key)
		csWantError(t, replay, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonDisabled, "profile_id")
		if calls.count() != 0 {
			t.Fatalf("replayed refused probe sent outbound calls: total %d", calls.count())
		}
		// Seed 2 + bind + enable + dispatch + disable + failed = 7.
		bsAssertAuditSweep(t, tenantID, startedAt, 7, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("rotated_after_admission", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, oldVersion, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)
		newVersion := fixture.addVersion(tenantID, "sk-new-conc-"+uuid.NewString()[:8], csBaseURL, csEnv, time.Time{}, false)

		paused := csStartPausedProbe(t, tenantID, adminID, "p1", `"4"`, "cs-conc-rotated")
		paused.waitAdmitted(t)
		disabled, _ := bsPutState(t, tenantID, adminID, false, `"4"`, uuid.NewString())
		if disabled.Rev != 5 || disabled.Enabled {
			t.Fatalf("disable before rotation = %+v", disabled)
		}
		bound := csBind(t, tenantID, adminID, newVersion.String(), `"5"`, uuid.NewString()).Want(http.StatusOK)
		if cfg := csDecodeTenant(t, bound); cfg.Rev != 6 || !cfg.SecretConfigured || cfg.Enabled {
			t.Fatalf("rotation projection = %+v, want rev 6 configured and disabled", cfg)
		}
		if row := csReadConfigRow(t, tenantID); row.Rev != 6 || row.SecretVersion != newVersion.String() || row.RotationPending {
			t.Fatalf("row after rotation = %+v", row)
		}
		enabled, _ := bsPutState(t, tenantID, adminID, true, `"6"`, uuid.NewString())
		if enabled.Rev != 7 || !enabled.Enabled || !enabled.Available {
			t.Fatalf("enable after rotation = %+v", enabled)
		}
		if oldVersion == newVersion {
			t.Fatal("fixture generated duplicate versions")
		}
		paused.Resume()
		paused.waitDone(t)
		csDecodeRecorderError(t, paused.rec, http.StatusPreconditionFailed, modelapi.CodeRevConflict, modelapi.ReasonStale, "")
		if calls.count() != 0 {
			t.Fatalf("rotated old probe sent %d outbound calls, want 0", calls.count())
		}
		if reads := tracker.totalReads(); reads != 0 {
			t.Fatalf("rotated old probe plaintext reads = %d, want 0", reads)
		}
		if status, _ := csReadProbeCommand(t, tenantID, paused.key); status != modelapi.CommandStatusFailed {
			t.Fatalf("rotated old probe command status = %s, want failed", status)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
			t.Fatalf("rotated old probe success audits = %d, want 0", got)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 1 {
			t.Fatalf("rotated old probe failure audits = %d, want 1", got)
		}
		// Seed 2 + bind + enable + disable + bind + enable + dispatch + failed = 9.
		bsAssertAuditSweep(t, tenantID, startedAt, 9, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("revoked_after_admission", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)

		paused := csStartPausedProbe(t, tenantID, adminID, "p1", `"4"`, "cs-conc-revoked")
		paused.waitAdmitted(t)
		fixture.setRevoked(version, true)
		paused.Resume()
		paused.waitDone(t)
		csDecodeRecorderError(t, paused.rec, http.StatusUnprocessableEntity, modelapi.CodeInvalidConfig, modelapi.ReasonPolicyDenied, "profile_id")
		if calls.count() != 0 {
			t.Fatalf("revoked old probe sent %d outbound calls, want 0", calls.count())
		}
		if reads := tracker.totalReads(); reads != 0 {
			t.Fatalf("revoked old probe plaintext reads = %d, want 0", reads)
		}
		if status, _ := csReadProbeCommand(t, tenantID, paused.key); status != modelapi.CommandStatusFailed {
			t.Fatalf("revoked old probe command status = %s, want failed", status)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
			t.Fatalf("revoked old probe success audits = %d, want 0", got)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("revoked_then_restored_after_admission", func(t *testing.T) {
		fixture := newCSFixture(t)
		tenantID, adminID, version, _ := csSetupProbeReady(t, fixture)
		startedAt := time.Now()
		tracker := csInstallCatalogTracker(t)
		calls := csInstallProbeTransport(t, nil)

		paused := csStartPausedProbe(t, tenantID, adminID, "p1", `"4"`, "cs-conc-revoked-restored")
		paused.waitAdmitted(t)
		fixture.setRevoked(version, true)
		fixture.setRevoked(version, false)
		paused.Resume()
		paused.waitDone(t)
		csDecodeRecorderError(t, paused.rec, http.StatusPreconditionFailed, modelapi.CodeRevConflict, modelapi.ReasonStale, "")
		if calls.count() != 0 {
			t.Fatalf("revoked-then-restored old probe sent %d outbound calls, want 0", calls.count())
		}
		if reads := tracker.totalReads(); reads != 0 {
			t.Fatalf("revoked-then-restored old probe plaintext reads = %d, want 0", reads)
		}
		if status, _ := csReadProbeCommand(t, tenantID, paused.key); status != modelapi.CommandStatusFailed {
			t.Fatalf("revoked-then-restored old probe command status = %s, want failed", status)
		}
		if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
			t.Fatalf("revoked-then-restored old probe success audits = %d, want 0", got)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
	})
}

// TestModelAPIProbeSendFenceReleasesBeforeResponse verifies that the shared
// send fence is released once request bytes are written: a writer can disable
// the config while the provider response is still pending, and the late
// success result is not written back as a success.
func TestModelAPIProbeSendFenceReleasesBeforeResponse(t *testing.T) {
	fixture := newCSFixture(t)
	tenantID, adminID, _, _ := csSetupProbeReady(t, fixture)
	startedAt := time.Now()
	tracker := csInstallCatalogTracker(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFn)
	calls := csInstallProbeTransport(t, func(index int, call csCapturedProbe) (*http.Response, error) {
		close(entered)
		<-release
		return csJSONResponse(http.StatusOK, `{"id":"probe-ok","choices":[]}`), nil
	})
	key := uuid.NewString()
	req := csTestReq(t, tenantID, adminID, "p1", `"4"`, key)
	req.Header.Set("X-Request-ID", "cs-fence-release")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		testHandler.TestTenantModelAPI(rec, req)
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("probe never reached the provider transport")
	}
	disableReq := newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(false), ifMatch: `"4"`, idemKey: uuid.NewString(),
	})
	disableRec := httptest.NewRecorder()
	disableDone := make(chan struct{})
	go func() {
		testHandler.PutTenantModelAPIState(disableRec, disableReq)
		close(disableDone)
	}()
	select {
	case <-disableDone:
	case <-time.After(2 * time.Second):
		t.Fatal("writer blocked while provider response was pending; send fence was not released after request write")
	}
	if disableRec.Code != http.StatusOK {
		t.Fatalf("disable while response pending status = %d: %s", disableRec.Code, disableRec.Body.String())
	}
	releaseFn()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not finish after response release")
	}
	csDecodeRecorderError(t, rec, http.StatusPreconditionFailed, modelapi.CodeRevConflict, modelapi.ReasonStale, "")
	if calls.count() != 1 {
		t.Fatalf("provider calls = %d, want 1 (bytes were sent before disable)", calls.count())
	}
	if reads := tracker.totalReads(); reads != 1 {
		t.Fatalf("plaintext reads = %d, want 1 (authorized send only)", reads)
	}
	if status, _ := csReadProbeCommand(t, tenantID, key); status != modelapi.CommandStatusFailed {
		t.Fatalf("late stale probe command status = %s, want failed", status)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionTestSucceeded); got != 0 {
		t.Fatalf("late stale probe success audits = %d, want 0", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionTestFailed); got != 1 {
		t.Fatalf("late stale probe failure audits = %d, want 1", got)
	}
	// Seed 2 + bind + enable + dispatch + disable + failed = 7.
	bsAssertAuditSweep(t, tenantID, startedAt, 7, bsAuditPair(audit.ActorUser, adminID))
}
