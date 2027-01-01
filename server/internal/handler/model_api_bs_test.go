package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func newTenantModelAPIStateReq(t *testing.T, opts modelAPIRequestOptions) *http.Request {
	t.Helper()
	path := "/api/tenants/" + opts.tenantID + "/model-api/state"
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(opts.body))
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

func bsStateBody(enabled bool) []byte {
	if enabled {
		return []byte(`{"enabled":true}`)
	}
	return []byte(`{"enabled":false}`)
}

// bsTenantPayload decodes a JSON payload, applies mutate and re-encodes it.
func bsTenantPayload(t *testing.T, base []byte, mutate func(map[string]any)) []byte {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(base, &obj); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	mutate(obj)
	raw, err := json.Marshal(obj)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}
	return raw
}

func bsSaveTenant(t *testing.T, tenantID, adminID string, body []byte, ifMatch, key string) (modelapi.TenantConfigResponse, *testutil.Response) {
	t.Helper()
	resp := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: ifMatch, idemKey: key,
	})).Want(http.StatusOK)
	var out modelapi.TenantConfigResponse
	resp.JSON(&out)
	if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
		t.Fatalf("PUT T projection invalid: %v", err)
	}
	return out, resp
}

func bsPutState(t *testing.T, tenantID, adminID string, enabled bool, ifMatch, key string) (modelapi.TenantConfigResponse, *testutil.Response) {
	t.Helper()
	resp := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(enabled), ifMatch: ifMatch, idemKey: key,
	})).Want(http.StatusOK)
	var out modelapi.TenantConfigResponse
	resp.JSON(&out)
	if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
		t.Fatalf("PUT T/state projection invalid: %v", err)
	}
	return out, resp
}

func bsReadTenant(t *testing.T, tenantID, adminID, wantETag string) (modelapi.TenantConfigResponse, *testutil.Response) {
	t.Helper()
	resp := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, resp, wantETag)
	var out modelapi.TenantConfigResponse
	resp.JSON(&out)
	if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
		t.Fatalf("GET T projection invalid: %v", err)
	}
	return out, resp
}

func bsAuditRows(t *testing.T, tenantID, action, result string) []bsAuditRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT action, result, COALESCE(reason_code,''), metadata::text,
		       actor_type, COALESCE(actor_id::text,''), target_type, COALESCE(target_id::text,''),
		       COALESCE(request_id,''), occurred_at
		FROM audit_event
		WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result=$3
		ORDER BY occurred_at, id
	`, tenantID, action, result)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var out []bsAuditRow
	for rows.Next() {
		var row bsAuditRow
		if err := rows.Scan(&row.Action, &row.Result, &row.ReasonCode, &row.Metadata,
			&row.ActorType, &row.ActorID, &row.TargetType, &row.TargetID, &row.RequestID,
			&row.OccurredAt); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit rows: %v", err)
	}
	return out
}

func bsAllAuditRows(t *testing.T, tenantID string) []bsAuditRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT action, result, COALESCE(reason_code,''), metadata::text,
		       actor_type, COALESCE(actor_id::text,''), target_type, COALESCE(target_id::text,''),
		       COALESCE(request_id,''), occurred_at
		FROM audit_event
		WHERE tenant_id=$1::uuid AND category='model_api'
		ORDER BY occurred_at, id
	`, tenantID)
	if err != nil {
		t.Fatalf("query all model api audit rows: %v", err)
	}
	defer rows.Close()
	var out []bsAuditRow
	for rows.Next() {
		var row bsAuditRow
		if err := rows.Scan(&row.Action, &row.Result, &row.ReasonCode, &row.Metadata,
			&row.ActorType, &row.ActorID, &row.TargetType, &row.TargetID, &row.RequestID,
			&row.OccurredAt); err != nil {
			t.Fatalf("scan model api audit row: %v", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate model api audit rows: %v", err)
	}
	return out
}

type bsAuditRow struct {
	Action     string
	Result     string
	ReasonCode string
	Metadata   string
	ActorType  string
	ActorID    string
	TargetType string
	TargetID   string
	RequestID  string
	OccurredAt time.Time
}

func bsAuditPair(actorType, actorID string) string {
	return actorType + "/" + actorID
}

type bsCountingRoundTripper struct {
	next  http.RoundTripper
	calls *atomic.Int64
}

func (rt bsCountingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rt.calls.Add(1)
	return rt.next.RoundTrip(req)
}

// bsCountOutboundHTTP records every outbound HTTP request sent through the
// default transport while the test runs.
func bsCountOutboundHTTP(t *testing.T) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	prev := http.DefaultTransport
	http.DefaultTransport = bsCountingRoundTripper{next: prev, calls: &calls}
	t.Cleanup(func() { http.DefaultTransport = prev })
	return &calls
}

// bsAssertAuditSweep checks every model-api audit row of the tenant against the
// shared envelope contract: actor, timestamp, scope, target, request id,
// result, change summary and version summary.
func bsAssertAuditSweep(t *testing.T, tenantID string, startedAt time.Time, wantCount int, allowedActors ...string) []bsAuditRow {
	t.Helper()
	rows := bsAllAuditRows(t, tenantID)
	if len(rows) != wantCount {
		t.Fatalf("model api audit rows = %d, want %d: %+v", len(rows), wantCount, rows)
	}
	allowed := make(map[string]bool, len(allowedActors))
	for _, pair := range allowedActors {
		allowed[pair] = true
	}
	nowUpper := time.Now().Add(5 * time.Second)
	for i, row := range rows {
		if row.Action == "" {
			t.Fatalf("audit row %d has empty action: %+v", i, row)
		}
		switch row.Result {
		case audit.ResultSuccess, audit.ResultDenied, audit.ResultFailure:
		default:
			t.Fatalf("audit row %d has invalid result %q: %+v", i, row.Result, row)
		}
		if row.ActorType == "" || !allowed[bsAuditPair(row.ActorType, row.ActorID)] {
			t.Fatalf("audit row %d actor %s/%s is not allowed %v: %+v", i, row.ActorType, row.ActorID, allowedActors, row)
		}
		if row.OccurredAt.IsZero() || row.OccurredAt.Before(startedAt.Add(-time.Second)) || row.OccurredAt.After(nowUpper) {
			t.Fatalf("audit row %d occurred_at %s outside [%s, %s]", i, row.OccurredAt, startedAt, nowUpper)
		}
		if strings.TrimSpace(row.RequestID) == "" {
			t.Fatalf("audit row %d has empty request_id: %+v", i, row)
		}
		if row.TargetType != modelAPITargetTenantConfig || row.TargetID != tenantID {
			t.Fatalf("audit row %d target = %s/%s, want %s/%s", i, row.TargetType, row.TargetID, modelAPITargetTenantConfig, tenantID)
		}
		meta := bsAuditMeta(t, row)
		if meta["scope"] != "tenant" {
			t.Fatalf("audit row %d scope = %v, want tenant", i, meta["scope"])
		}
		if meta["target"] != modelAPITargetTenantConfig {
			t.Fatalf("audit row %d metadata target = %v, want %s", i, meta["target"], modelAPITargetTenantConfig)
		}
		fields := bsMetaStrings(t, meta, "changed_fields")
		if got := bsMetaInt(t, meta, "changed_count"); got != int64(len(fields)) {
			t.Fatalf("audit row %d changed_count = %d, changed_fields = %v", i, got, fields)
		}
		before := bsMetaInt(t, meta, "before_version")
		switch row.Result {
		case audit.ResultSuccess:
			if row.ReasonCode != "" {
				t.Fatalf("audit row %d success has reason_code %q", i, row.ReasonCode)
			}
			if _, ok := meta["error_code"]; ok {
				t.Fatalf("audit row %d success has error_code: %s", i, row.Metadata)
			}
			afterRaw, ok := meta["after_version"].(float64)
			if !ok {
				t.Fatalf("audit row %d success after_version = %v, want number", i, meta["after_version"])
			}
			after := int64(afterRaw)
			switch row.Action {
			case modelAPIActionNoop:
				if len(fields) != 0 || before != after {
					t.Fatalf("audit row %d noop changed=%v before=%d after=%d", i, fields, before, after)
				}
			case modelAPIActionCreated, modelAPIActionUpdated, modelAPIActionStateUpdated, modelAPIActionSecretBound:
				if len(fields) == 0 || after <= before {
					t.Fatalf("audit row %d %s changed=%v before=%d after=%d", i, row.Action, fields, before, after)
				}
			case modelAPIActionTestDispatched, modelAPIActionTestSucceeded:
				if len(fields) != 0 || before != after {
					t.Fatalf("audit row %d %s changed=%v before=%d after=%d", i, row.Action, fields, before, after)
				}
			default:
				t.Fatalf("audit row %d unexpected success action %q", i, row.Action)
			}
		case audit.ResultDenied, audit.ResultFailure:
			if row.ReasonCode == "" {
				t.Fatalf("audit row %d %s missing reason_code: %+v", i, row.Result, row)
			}
			if len(fields) != 0 {
				t.Fatalf("audit row %d %s has changed_fields %v", i, row.Result, fields)
			}
			if got := meta["error_code"]; got != row.ReasonCode {
				t.Fatalf("audit row %d error_code = %v, want reason_code %q", i, got, row.ReasonCode)
			}
			if _, ok := meta["after_version"]; !ok {
				t.Fatalf("audit row %d missing after_version metadata: %s", i, row.Metadata)
			}
		}
	}
	return rows
}

func bsAuditMeta(t *testing.T, row bsAuditRow) map[string]any {
	t.Helper()
	var meta map[string]any
	if err := json.Unmarshal([]byte(row.Metadata), &meta); err != nil {
		t.Fatalf("decode audit metadata %q: %v", row.Metadata, err)
	}
	return meta
}

func bsMetaInt(t *testing.T, meta map[string]any, key string) int64 {
	t.Helper()
	v, ok := meta[key].(float64)
	if !ok {
		t.Fatalf("audit metadata %s = %v, want number", key, meta[key])
	}
	return int64(v)
}

func bsMetaStrings(t *testing.T, meta map[string]any, key string) []string {
	t.Helper()
	raw, ok := meta[key].([]any)
	if !ok {
		t.Fatalf("audit metadata %s = %v, want array", key, meta[key])
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("audit metadata %s contains non-string %v", key, item)
		}
		out = append(out, s)
	}
	return out
}

func bsSingleAudit(t *testing.T, tenantID, action, result string) bsAuditRow {
	t.Helper()
	rows := bsAuditRows(t, tenantID, action, result)
	if len(rows) != 1 {
		t.Fatalf("audit rows action=%s result=%s = %d, want 1", action, result, len(rows))
	}
	return rows[0]
}

func bsAssertChanged(t *testing.T, row bsAuditRow, before, after int64, wantFields []string) {
	t.Helper()
	meta := bsAuditMeta(t, row)
	if got := bsMetaInt(t, meta, "before_version"); got != before {
		t.Fatalf("audit before_version = %d, want %d (metadata %s)", got, before, row.Metadata)
	}
	if got := bsMetaInt(t, meta, "after_version"); got != after {
		t.Fatalf("audit after_version = %d, want %d (metadata %s)", got, after, row.Metadata)
	}
	fields := bsMetaStrings(t, meta, "changed_fields")
	if !reflect.DeepEqual(fields, wantFields) {
		t.Fatalf("audit changed_fields = %v, want %v (metadata %s)", fields, wantFields, row.Metadata)
	}
	if got := bsMetaInt(t, meta, "changed_count"); got != int64(len(wantFields)) {
		t.Fatalf("audit changed_count = %d, want %d", got, len(wantFields))
	}
}

func bsAssertRejectionMeta(t *testing.T, row bsAuditRow, errorCode, field string, before int64) {
	t.Helper()
	if row.ReasonCode != errorCode {
		t.Fatalf("rejection reason_code = %q, want %q", row.ReasonCode, errorCode)
	}
	meta := bsAuditMeta(t, row)
	if got := meta["error_code"]; got != errorCode {
		t.Fatalf("rejection metadata error_code = %v, want %q", got, errorCode)
	}
	if got := bsMetaInt(t, meta, "before_version"); got != before {
		t.Fatalf("rejection metadata before_version = %d, want %d", got, before)
	}
	if field != "" {
		if got := meta["field"]; got != field {
			t.Fatalf("rejection metadata field = %v, want %q", got, field)
		}
	}
	if got := bsMetaInt(t, meta, "changed_count"); got != 0 {
		t.Fatalf("rejection metadata changed_count = %d, want 0", got)
	}
}

type bsPutResult struct {
	status        int
	etag          string
	resultVersion string
	body          []byte
}

func bsRunConcurrent(reqs []*http.Request, call func(http.ResponseWriter, *http.Request)) []bsPutResult {
	results := make([]bsPutResult, len(reqs))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, req := range reqs {
		wg.Add(1)
		go func(i int, req *http.Request) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			<-start
			call(rec, req)
			results[i] = bsPutResult{
				status:        rec.Code,
				etag:          rec.Header().Get("ETag"),
				resultVersion: rec.Header().Get(modelAPIIdempotencyResultVersionHeader),
				body:          rec.Body.Bytes(),
			}
		}(i, req)
	}
	close(start)
	wg.Wait()
	return results
}

func bsDecodeRecorder(t *testing.T, body []byte) (modelapi.TenantConfigResponse, modelapi.ErrorResponse) {
	t.Helper()
	var cfg modelapi.TenantConfigResponse
	if err := json.Unmarshal(body, &cfg); err == nil && cfg.Configured {
		if verr := modelapi.ValidateTenantConfigResponse(cfg); verr != nil {
			t.Fatalf("invalid success projection: %v: %s", verr, string(body))
		}
		return cfg, modelapi.ErrorResponse{}
	}
	var errResp modelapi.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err != nil {
		t.Fatalf("decode response body: %v: %s", err, string(body))
	}
	if err := modelapi.ValidateErrorResponse(errResp); err != nil {
		t.Fatalf("invalid error envelope: %v: %s", err, string(body))
	}
	return modelapi.TenantConfigResponse{}, errResp
}

// TestModelAPITenantSaveProfilesDiffAndReadBack covers MAP-03 C01SB and the
// write-side parts of MAP-10 C05SB for full-save profile diffing.
func TestModelAPITenantSaveProfilesDiffAndReadBack(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")

	created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())
	if created.Rev != 1 {
		t.Fatalf("created rev = %d, want 1", created.Rev)
	}
	for _, p := range created.Profiles {
		switch p.ID {
		case "p1":
			if p.Label != "Epic and story drafting" || p.Model != "model-a" ||
				!reflect.DeepEqual(p.Steps, []string{"epic", "story"}) ||
				p.MaxInputBytes != 200000 || p.MaxOutputTokens != 4096 || p.MaxCostPerCallMicros != 20000 {
				t.Fatalf("created p1 = %+v", p)
			}
		case "p2":
			if p.Label != "Issue drafting" || p.Model != "model-b" ||
				!reflect.DeepEqual(p.Steps, []string{"issue"}) ||
				p.MaxInputBytes != 100000 || p.MaxOutputTokens != 2048 || p.MaxCostPerCallMicros != 10000 {
				t.Fatalf("created p2 = %+v", p)
			}
		default:
			t.Fatalf("unexpected created profile %+v", p)
		}
	}
	if len(created.Profiles) != 2 || created.Limits == nil ||
		created.Limits.MaxConcurrency != 8 || created.Limits.MaxRequestsPerMinute != 120 || created.Limits.MaxCostPerCallMicros != 50000 {
		t.Fatalf("created limits/profiles = %+v / %+v", created.Limits, created.Profiles)
	}
	gotCreated, _ := bsReadTenant(t, tenantID, adminID, `"1"`)
	if !reflect.DeepEqual(gotCreated, created) {
		t.Fatalf("GET T after create = %+v, want %+v", gotCreated, created)
	}

	// Full save: modify p1, add p3, omit p2 (soft-deleted), change limits and
	// reverse p1 step order to check canonical ordering.
	updateBody := bsTenantPayload(t, firstBody, func(obj map[string]any) {
		obj["limits"] = map[string]any{
			"max_concurrency": 10, "max_requests_per_minute": 240, "max_cost_per_call_micros": 60000,
		}
		obj["profiles"] = []any{
			map[string]any{
				"id": "p1", "label": "Epic drafting v2", "model": "model-a2",
				"steps": []string{"story", "epic"}, "enabled": false,
				"max_input_bytes": 180000, "max_output_tokens": 8192, "max_cost_per_call_micros": 30000,
			},
			map[string]any{
				"id": "p3", "label": "Issue drafting v2", "model": "model-c",
				"steps": []string{"issue"}, "enabled": false,
				"max_input_bytes": 90000, "max_output_tokens": 3072, "max_cost_per_call_micros": 15000,
			},
		}
	})
	updated, updatedResp := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	assertModelAPIHeaders(t, updatedResp, `"2"`)
	assertModelAPIResultVersion(t, updatedResp, "2")
	if updated.Rev != 2 || updated.Generation <= created.Generation {
		t.Fatalf("updated versions rev=%d gen=%d, created gen=%d", updated.Rev, updated.Generation, created.Generation)
	}
	if updated.Limits == nil || updated.Limits.MaxConcurrency != 10 || updated.Limits.MaxRequestsPerMinute != 240 || updated.Limits.MaxCostPerCallMicros != 60000 {
		t.Fatalf("updated limits = %+v", updated.Limits)
	}
	if len(updated.Profiles) != 2 || updated.Profiles[0].ID != "p1" || updated.Profiles[1].ID != "p3" {
		t.Fatalf("updated profiles = %+v", updated.Profiles)
	}
	p1 := updated.Profiles[0]
	if p1.Label != "Epic drafting v2" || p1.Model != "model-a2" ||
		!reflect.DeepEqual(p1.Steps, []string{"epic", "story"}) ||
		p1.MaxInputBytes != 180000 || p1.MaxOutputTokens != 8192 || p1.MaxCostPerCallMicros != 30000 {
		t.Fatalf("updated p1 = %+v", p1)
	}
	p3 := updated.Profiles[1]
	if p3.Label != "Issue drafting v2" || p3.Model != "model-c" ||
		!reflect.DeepEqual(p3.Steps, []string{"issue"}) ||
		p3.MaxInputBytes != 90000 || p3.MaxOutputTokens != 3072 || p3.MaxCostPerCallMicros != 15000 {
		t.Fatalf("updated p3 = %+v", p3)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid AND deleted_at IS NOT NULL AND id='p2'`, tenantID); got != 1 {
		t.Fatalf("soft-deleted p2 rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_profile WHERE tenant_id=$1::uuid AND deleted_at IS NULL`, tenantID); got != 2 {
		t.Fatalf("active profile rows = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope='tenant' AND rev=2 AND kind=$2`, tenantID, modelAPIOutboxKindUpdated); got != 1 {
		t.Fatalf("update outbox rows = %d, want 1", got)
	}
	updateAudit := bsSingleAudit(t, tenantID, modelAPIActionUpdated, "success")
	bsAssertChanged(t, updateAudit, 1, 2, []string{"limits", "profiles"})
	if updateAudit.ActorID != adminID || updateAudit.TargetType != modelAPITargetTenantConfig || updateAudit.TargetID != tenantID || updateAudit.RequestID == "" {
		t.Fatalf("unexpected update audit row %+v", updateAudit)
	}

	gotUpdated, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
	if !reflect.DeepEqual(gotUpdated, updated) {
		t.Fatalf("GET T after update = %+v, want %+v", gotUpdated, updated)
	}

	// Reusing a soft-deleted profile id is rejected with zero side effects.
	reuseBody := bsTenantPayload(t, firstBody, func(obj map[string]any) {
		obj["limits"] = map[string]any{
			"max_concurrency": 10, "max_requests_per_minute": 240, "max_cost_per_call_micros": 60000,
		}
		obj["profiles"] = []any{
			map[string]any{
				"id": "p1", "label": "Epic drafting v2", "model": "model-a2",
				"steps": []string{"epic", "story"}, "enabled": false,
				"max_input_bytes": 180000, "max_output_tokens": 8192, "max_cost_per_call_micros": 30000,
			},
			map[string]any{
				"id": "p2", "label": "Issue drafting", "model": "model-b",
				"steps": []string{"issue"}, "enabled": false,
				"max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000,
			},
		}
	})
	beforeRev := updated.Rev
	beforeGen := updated.Generation
	reused := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: reuseBody, ifMatch: `"2"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	assertModelAPIHeaders(t, reused, "")
	if ce := decodeModelAPIError(t, reused); ce.Code != modelapi.CodeInvalidProfile || ce.Field != "profiles" || ce.Reason == nil || *ce.Reason != modelapi.ReasonInvalid {
		t.Fatalf("reused deleted id error = %+v", ce)
	}
	afterReuse, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
	if afterReuse.Rev != beforeRev || afterReuse.Generation != beforeGen || !reflect.DeepEqual(afterReuse.Profiles, updated.Profiles) {
		t.Fatalf("rejected reuse changed state: %+v", afterReuse)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
		t.Fatalf("outbox rows after rejected reuse = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
		t.Fatalf("command rows after rejected reuse = %d, want 2", got)
	}
	rejected := bsSingleAudit(t, tenantID, modelAPIActionPutRejected, "denied")
	bsAssertRejectionMeta(t, rejected, string(modelapi.CodeInvalidProfile), "profiles", 2)

	// Saving the identical payload is a noop: same rev/generation, no outbox
	// bump, one noop audit and an idempotent command result.
	noopKey := uuid.NewString()
	noopCfg, noopResp := bsSaveTenant(t, tenantID, adminID, updateBody, `"2"`, noopKey)
	assertModelAPIHeaders(t, noopResp, `"2"`)
	assertModelAPIResultVersion(t, noopResp, "2")
	if noopCfg.Rev != beforeRev || noopCfg.Generation != beforeGen || !reflect.DeepEqual(noopCfg.Profiles, updated.Profiles) {
		t.Fatalf("noop changed state: %+v", noopCfg)
	}
	noopAudit := bsSingleAudit(t, tenantID, modelAPIActionNoop, "success")
	bsAssertChanged(t, noopAudit, 2, 2, []string{})
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
		t.Fatalf("outbox rows after noop = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=2`, tenantID, adminID, modelAPITenantRouteScope, noopKey); got != 1 {
		t.Fatalf("noop command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 3 {
		t.Fatalf("success audit rows = %d, want 3 (created, updated, noop)", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 4, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIProfileCostLimitChangeOrdering verifies that profile and root
// cost limits can be raised or lowered together without violating the
// database guard triggers, while a profile above the new root limit is
// rejected before any write.
func TestModelAPIProfileCostLimitChangeOrdering(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")

	created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())

	// Raise root limit and profile p1 above the old root limit in one save.
	raised := bsTenantPayload(t, firstBody, func(obj map[string]any) {
		obj["limits"] = map[string]any{
			"max_concurrency": 8, "max_requests_per_minute": 120, "max_cost_per_call_micros": 100000,
		}
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["max_cost_per_call_micros"] = 80000
		obj["profiles"] = profiles
	})
	rev2, _ := bsSaveTenant(t, tenantID, adminID, raised, `"1"`, uuid.NewString())
	if rev2.Rev != 2 || rev2.Generation <= created.Generation || rev2.Limits.MaxCostPerCallMicros != 100000 || rev2.Profiles[0].MaxCostPerCallMicros != 80000 {
		t.Fatalf("raised cost limits config = %+v", rev2)
	}

	// Lower root limit and profile p1 below the old root limit in one save.
	lowered := bsTenantPayload(t, raised, func(obj map[string]any) {
		obj["limits"] = map[string]any{
			"max_concurrency": 8, "max_requests_per_minute": 120, "max_cost_per_call_micros": 60000,
		}
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["max_cost_per_call_micros"] = 40000
		obj["profiles"] = profiles
	})
	rev3, _ := bsSaveTenant(t, tenantID, adminID, lowered, `"2"`, uuid.NewString())
	if rev3.Rev != 3 || rev3.Generation <= rev2.Generation || rev3.Limits.MaxCostPerCallMicros != 60000 || rev3.Profiles[0].MaxCostPerCallMicros != 40000 {
		t.Fatalf("lowered cost limits config = %+v", rev3)
	}

	// A profile above the new root limit is rejected with no side effects.
	tooHigh := bsTenantPayload(t, lowered, func(obj map[string]any) {
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["max_cost_per_call_micros"] = 70000
		obj["profiles"] = profiles
	})
	rejected := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: tooHigh, ifMatch: `"3"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, rejected); ce.Code != modelapi.CodeInvalidProfile || ce.Field != "profiles" || ce.Reason == nil || *ce.Reason != modelapi.ReasonInvalid {
		t.Fatalf("profile above root limit error = %+v", ce)
	}
	stale := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: lowered, ifMatch: `"2"`, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionFailed)
	if ce := decodeModelAPIError(t, stale); ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale update error = %+v", ce)
	}
	missing := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: lowered, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionRequired)
	if ce := decodeModelAPIError(t, missing); ce.Code != modelapi.CodePreconditionRequired {
		t.Fatalf("missing update precondition error = %+v", ce)
	}
	after, _ := bsReadTenant(t, tenantID, adminID, `"3"`)
	if !reflect.DeepEqual(after, rev3) {
		t.Fatalf("rejected updates changed config: %+v, want %+v", after, rev3)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("outbox rows = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("command rows = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 3 {
		t.Fatalf("rejected update audits = %d, want 3", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 6, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIStateEnableDisableGuardsAndAudit covers MAP-12 C06S1 and the
// state transition parts of MAP-10 C05SB.
func TestModelAPIStateEnableDisableGuardsAndAudit(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	outboundCalls := bsCountOutboundHTTP(t)
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())
	if created.Enabled || created.Rev != 1 {
		t.Fatalf("created config = %+v", created)
	}
	baseGen := created.Generation

	// MAP-12 C06S1: enabling without egress permit is rejected with zero sends
	// and zero state change.
	deniedEnable := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	assertModelAPIHeaders(t, deniedEnable, "")
	if ce := decodeModelAPIError(t, deniedEnable); ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonPolicyDenied || ce.Field != "enabled" {
		t.Fatalf("enable without permit error = %+v", ce)
	}
	if got := outboundCalls.Load(); got != 0 {
		t.Fatalf("outbound HTTP calls after rejected enable = %d, want 0", got)
	}
	afterDenied, _ := bsReadTenant(t, tenantID, adminID, `"1"`)
	if afterDenied.Enabled || afterDenied.Rev != 1 || afterDenied.Generation != baseGen || afterDenied.EgressPermit {
		t.Fatalf("rejected enable changed config: %+v", afterDenied)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("outbox rows after rejected enable = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("command rows after rejected enable = %d, want 1", got)
	}
	deniedRow := bsSingleAudit(t, tenantID, modelAPIActionStateRejected, "denied")
	bsAssertRejectionMeta(t, deniedRow, string(modelapi.CodeInvalidConfig), "enabled", 1)

	// PUT T update enables egress and completes defaults; the config stays
	// disabled because PUT T never changes the enabled state.
	rev2, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	if rev2.Rev != 2 || rev2.Generation <= baseGen || rev2.Enabled || !rev2.EgressPermit {
		t.Fatalf("rev2 config = %+v", rev2)
	}
	if rev2.Reason == nil || *rev2.Reason != modelapi.ReasonDisabled {
		t.Fatalf("rev2 reason = %v, want DISABLED", rev2.Reason)
	}
	updateAudit := bsSingleAudit(t, tenantID, modelAPIActionUpdated, "success")
	bsAssertChanged(t, updateAudit, 1, 2, []string{"egress_permit", "default_profiles", "profiles"})

	// Enabling now succeeds; without a secret the config reports NO_SECRET.
	enableKey := uuid.NewString()
	rev3, enableResp := bsPutState(t, tenantID, adminID, true, `"2"`, enableKey)
	assertModelAPIHeaders(t, enableResp, `"3"`)
	assertModelAPIResultVersion(t, enableResp, "3")
	if rev3.Rev != 3 || rev3.Generation <= rev2.Generation || !rev3.Enabled || !rev3.EgressPermit || rev3.SecretConfigured || rev3.Available {
		t.Fatalf("enabled config = %+v", rev3)
	}
	if rev3.Reason == nil || *rev3.Reason != modelapi.ReasonNoSecret {
		t.Fatalf("enabled reason = %v, want NO_SECRET", rev3.Reason)
	}
	stateAudit := bsSingleAudit(t, tenantID, modelAPIActionStateUpdated, "success")
	bsAssertChanged(t, stateAudit, 2, 3, []string{"enabled"})
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND rev=3 AND kind=$2`, tenantID, modelAPIOutboxKindUpdated); got != 1 {
		t.Fatalf("state outbox rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=3`, tenantID, adminID, modelAPITenantStateRouteScope, enableKey); got != 1 {
		t.Fatalf("state command rows = %d, want 1", got)
	}

	// Repeating the same enabled state is a noop.
	noopKey := uuid.NewString()
	noopCfg, noopResp := bsPutState(t, tenantID, adminID, true, `"3"`, noopKey)
	assertModelAPIHeaders(t, noopResp, `"3"`)
	assertModelAPIResultVersion(t, noopResp, "3")
	if noopCfg.Rev != 3 || noopCfg.Generation != rev3.Generation || !noopCfg.Enabled {
		t.Fatalf("state noop changed config: %+v", noopCfg)
	}
	noopAudit := bsSingleAudit(t, tenantID, modelAPIActionNoop, "success")
	bsAssertChanged(t, noopAudit, 3, 3, []string{})
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("outbox rows after state noop = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=3`, tenantID, adminID, modelAPITenantStateRouteScope, noopKey); got != 1 {
		t.Fatalf("state noop command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 1 {
		t.Fatalf("state_updated success audits after noop = %d, want 1", got)
	}

	// Disabling works without any secret configured.
	rev4, disableResp := bsPutState(t, tenantID, adminID, false, `"3"`, uuid.NewString())
	assertModelAPIHeaders(t, disableResp, `"4"`)
	assertModelAPIResultVersion(t, disableResp, "4")
	if rev4.Rev != 4 || rev4.Generation <= rev3.Generation || rev4.Enabled {
		t.Fatalf("disabled config = %+v", rev4)
	}
	if rev4.Reason == nil || *rev4.Reason != modelapi.ReasonDisabled {
		t.Fatalf("disabled reason = %v, want DISABLED", rev4.Reason)
	}
	disableAudits := bsAuditRows(t, tenantID, modelAPIActionStateUpdated, "success")
	if len(disableAudits) != 2 {
		t.Fatalf("state_updated success audits = %d, want 2", len(disableAudits))
	}
	foundDisable := false
	for _, row := range disableAudits {
		meta := bsAuditMeta(t, row)
		if bsMetaInt(t, meta, "before_version") == 3 && bsMetaInt(t, meta, "after_version") == 4 {
			foundDisable = true
			bsAssertChanged(t, row, 3, 4, []string{"enabled"})
		}
	}
	if !foundDisable {
		t.Fatal("missing disable state_updated audit row 3->4")
	}

	// Partial defaults are allowed while disabled (PUT T) but refuse a later
	// enable with INVALID_CONFIG/default_profiles.
	partialBody := bsTenantPayload(t, updateBody, func(obj map[string]any) {
		obj["default_profiles"] = map[string]any{"epic": "p1"}
	})
	rev5, _ := bsSaveTenant(t, tenantID, adminID, partialBody, `"4"`, uuid.NewString())
	if rev5.Rev != 5 || rev5.Generation <= rev4.Generation || rev5.Enabled {
		t.Fatalf("partial-default config = %+v", rev5)
	}
	partialAuditRows := bsAuditRows(t, tenantID, modelAPIActionUpdated, "success")
	if len(partialAuditRows) != 2 {
		t.Fatalf("updated success audits = %d, want 2", len(partialAuditRows))
	}
	foundPartial := false
	for _, row := range partialAuditRows {
		meta := bsAuditMeta(t, row)
		if bsMetaInt(t, meta, "after_version") == 5 {
			foundPartial = true
			bsAssertChanged(t, row, 4, 5, []string{"default_profiles"})
		}
	}
	if !foundPartial {
		t.Fatal("missing update audit row 4->5")
	}
	outboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID)
	commandBefore := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	incomplete := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"5"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, incomplete); ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonInvalid || ce.Field != "default_profiles" {
		t.Fatalf("enable with incomplete defaults error = %+v", ce)
	}
	afterIncomplete, _ := bsReadTenant(t, tenantID, adminID, `"5"`)
	if afterIncomplete.Rev != 5 || afterIncomplete.Generation != rev5.Generation || afterIncomplete.Enabled {
		t.Fatalf("incomplete enable changed config: %+v", afterIncomplete)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore {
		t.Fatalf("outbox rows after incomplete enable = %d, want %d", got, outboxBefore)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore {
		t.Fatalf("command rows after incomplete enable = %d, want %d", got, commandBefore)
	}
	stateRejectedRows := bsAuditRows(t, tenantID, modelAPIActionStateRejected, "denied")
	if len(stateRejectedRows) != 2 {
		t.Fatalf("state_rejected denied audits = %d, want 2", len(stateRejectedRows))
	}
	rejectedIncomplete := stateRejectedRows[0]
	if stateRejectedRows[1].ReasonCode == string(modelapi.CodeInvalidConfig) && bsMetaInt(t, bsAuditMeta(t, stateRejectedRows[1]), "before_version") == 5 {
		rejectedIncomplete = stateRejectedRows[1]
	}
	bsAssertRejectionMeta(t, rejectedIncomplete, string(modelapi.CodeInvalidConfig), "default_profiles", 5)

	// Restoring complete defaults while disabled allows enable again.
	rev6, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"5"`, uuid.NewString())
	if rev6.Rev != 6 || rev6.Generation <= rev5.Generation || rev6.Enabled {
		t.Fatalf("restored config = %+v", rev6)
	}
	rev7, _ := bsPutState(t, tenantID, adminID, true, `"6"`, uuid.NewString())
	if rev7.Rev != 7 || rev7.Generation <= rev6.Generation || !rev7.Enabled {
		t.Fatalf("re-enabled config = %+v", rev7)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 3 {
		t.Fatalf("state_updated success audits = %d, want 3", got)
	}

	// Revoking the egress permit through PUT T disables the config in the same
	// revision and records both changed fields.
	revokeBody := bsTenantPayload(t, updateBody, func(obj map[string]any) {
		obj["egress_permit"] = false
	})
	rev8, revokeResp := bsSaveTenant(t, tenantID, adminID, revokeBody, `"7"`, uuid.NewString())
	assertModelAPIHeaders(t, revokeResp, `"8"`)
	if rev8.Rev != 8 || rev8.Generation <= rev7.Generation || rev8.Enabled || rev8.EgressPermit {
		t.Fatalf("revoked config = %+v", rev8)
	}
	if rev8.Reason == nil || *rev8.Reason != modelapi.ReasonDisabled {
		t.Fatalf("revoked reason = %v, want DISABLED", rev8.Reason)
	}
	revokeAudits := bsAuditRows(t, tenantID, modelAPIActionUpdated, "success")
	if len(revokeAudits) != 4 {
		t.Fatalf("updated success audits = %d, want 4", len(revokeAudits))
	}
	foundRevoke := false
	for _, row := range revokeAudits {
		if bsMetaInt(t, bsAuditMeta(t, row), "after_version") == 8 {
			foundRevoke = true
			bsAssertChanged(t, row, 7, 8, []string{"egress_permit", "enabled"})
		}
	}
	if !foundRevoke {
		t.Fatal("missing revoke update audit row 7->8")
	}

	// Missing precondition, stale precondition, invalid body and missing
	// idempotency key are rejected with the frozen error codes.
	missingIfMatch := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionRequired)
	if ce := decodeModelAPIError(t, missingIfMatch); ce.Code != modelapi.CodePreconditionRequired || ce.Reason != nil {
		t.Fatalf("missing state precondition error = %+v", ce)
	}
	stale := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionFailed)
	if ce := decodeModelAPIError(t, stale); ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale state precondition error = %+v", ce)
	}
	badBody := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: []byte(`{"enabled":"yes"}`), ifMatch: `"8"`, idemKey: uuid.NewString(),
	})).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, badBody); ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("invalid state body error = %+v", ce)
	}
	badKey := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"8"`,
	})).Want(http.StatusBadRequest)
	if ce := decodeModelAPIError(t, badKey); ce.Code != modelapi.CodeInvalidBody {
		t.Fatalf("missing state idempotency key error = %+v", ce)
	}
	afterErrors, _ := bsReadTenant(t, tenantID, adminID, `"8"`)
	if afterErrors.Rev != 8 || afterErrors.Enabled {
		t.Fatalf("rejected state requests changed config: %+v", afterErrors)
	}

	// PUT T/state on an unconfigured tenant rejects as MISSING after the
	// precondition checks.
	freshTenant, freshAdmin := newModelAPITenant(t)
	unconfigured := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: freshAdmin, tenantID: freshTenant, body: bsStateBody(true), ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, unconfigured); ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil || *ce.Reason != modelapi.ReasonMissing || ce.Field != "enabled" {
		t.Fatalf("unconfigured state error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, freshTenant); got != 0 {
		t.Fatalf("unconfigured state wrote config rows: %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, freshTenant, modelAPIActionStateRejected); got != 1 {
		t.Fatalf("unconfigured state denial audits = %d, want 1", got)
	}
	if got := outboundCalls.Load(); got != 0 {
		t.Fatalf("outbound HTTP calls during state test = %d, want 0", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 15, bsAuditPair(audit.ActorUser, adminID))
	bsAssertAuditSweep(t, freshTenant, startedAt, 1, bsAuditPair(audit.ActorUser, freshAdmin))
}

// TestModelAPITenantUpdateAndStatePermissionMatrix covers MAP-04 C03SB: only a
// tenant admin can update or change state through T and T/state.
func TestModelAPITenantUpdateAndStatePermissionMatrix(t *testing.T) {
	firstBody := modelAPISample(t, "positive/put_tenant_request.json")
	updateBody := bsTenantPayload(t, firstBody, func(obj map[string]any) {
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["label"] = "Updated label"
		obj["profiles"] = profiles
	})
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
		wantUpdate    int
		wantState     int
	}{
		{name: "tenant_admin_without_workspace", targetRole: "admin", targetStatus: "active", wantUpdate: 200, wantState: 200},
		{name: "tenant_admin_with_workspace", targetRole: "admin", targetStatus: "active", withWorkspace: true, wantUpdate: 200, wantState: 200},
		{name: "tenant_member", targetRole: "member", targetStatus: "active", wantUpdate: 403, wantState: 403},
		{name: "tenant_guest", targetRole: "guest", targetStatus: "active", wantUpdate: 403, wantState: 403},
		{name: "restricted_admin", targetRole: "admin", targetStatus: "restricted", wantUpdate: 403, wantState: 403},
		{name: "removed_admin", targetRole: "admin", targetStatus: "removed", wantUpdate: 403, wantState: 403},
		{name: "workspace_owner_without_tenant_admin", targetRole: "member", targetStatus: "active", workspaceRole: "owner", wantUpdate: 403, wantState: 403},
		{name: "workspace_admin_without_tenant_admin", targetRole: "member", targetStatus: "active", workspaceRole: "admin", wantUpdate: 403, wantState: 403},
		{name: "platform_admin_only", platform: true, wantUpdate: 404, wantState: 404},
		{name: "agent", targetRole: "member", targetStatus: "active", agent: true, wantUpdate: 403, wantState: 403},
		{name: "cross_tenant_outsider", outsider: true, wantUpdate: 404, wantState: 404},
		{name: "tenant_hint_mismatch", targetRole: "admin", targetStatus: "active", hintMismatch: true, wantUpdate: 403, wantState: 403},
		{name: "unauthenticated", noAuth: true, wantUpdate: 401, wantState: 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tenantID, adminID := newModelAPITenant(t)
			startedAt := time.Now()
			// Seed a valid configured tenant as its admin.
			seed, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())
			if seed.Rev != 1 || seed.Enabled {
				t.Fatalf("seed config = %+v", seed)
			}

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
				newModelAPIWorkspace(t, tenantID, "ws-perm-admin", map[string]string{targetID: "owner"})
			}
			if tc.workspaceRole != "" {
				newModelAPIWorkspace(t, tenantID, "ws-perm-role", map[string]string{targetID: tc.workspaceRole})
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

			updateResp := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, body: updateBody, ifMatch: `"1"`, idemKey: uuid.NewString(),
				headers: headers, noAuth: tc.noAuth,
			})).Want(tc.wantUpdate)
			assertModelAPIHeaders(t, updateResp, "")
			stateIfMatch := `"1"`
			if tc.wantUpdate == 200 {
				assertModelAPIHeaders(t, updateResp, `"2"`)
				assertModelAPIResultVersion(t, updateResp, "2")
				var out modelapi.TenantConfigResponse
				updateResp.JSON(&out)
				if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
					t.Fatalf("allowed update projection invalid: %v", err)
				}
				if out.Rev != 2 || out.Profiles[0].Label != "Updated label" {
					t.Fatalf("allowed update projection = %+v", out)
				}
				stateIfMatch = `"2"`
			} else {
				ce := decodeModelAPIError(t, updateResp)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.wantUpdate {
					t.Fatalf("update error code %s does not map to status %d", ce.Code, tc.wantUpdate)
				}
			}

			stateResp := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
				userID: targetID, tenantID: tenantID, body: bsStateBody(true), ifMatch: stateIfMatch, idemKey: uuid.NewString(),
				headers: headers, noAuth: tc.noAuth,
			})).Want(tc.wantState)
			assertModelAPIHeaders(t, stateResp, "")
			if tc.wantState == 200 {
				assertModelAPIHeaders(t, stateResp, `"3"`)
				assertModelAPIResultVersion(t, stateResp, "3")
				var out modelapi.TenantConfigResponse
				stateResp.JSON(&out)
				if err := modelapi.ValidateTenantConfigResponse(out); err != nil {
					t.Fatalf("allowed state projection invalid: %v", err)
				}
				if out.Rev != 3 || !out.Enabled {
					t.Fatalf("allowed state projection = %+v", out)
				}
			} else {
				ce := decodeModelAPIError(t, stateResp)
				if int(modelapi.ErrorStatus(ce.Code)) != tc.wantState {
					t.Fatalf("state error code %s does not map to status %d", ce.Code, tc.wantState)
				}
			}

			if tc.wantUpdate == 200 && tc.wantState == 200 {
				if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND rev=3 AND enabled=true`, tenantID); got != 1 {
					t.Fatalf("allowed admin final config rows = %d, want 1", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
					t.Fatalf("allowed admin command rows = %d, want 3", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
					t.Fatalf("allowed admin outbox rows = %d, want 3", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 3 {
					t.Fatalf("allowed admin success audit rows = %d, want 3", got)
				}
				if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='denied' AND action IN ($2,$3)`, tenantID, modelAPIActionPutRejected, modelAPIActionStateRejected); got != 0 {
					t.Fatalf("allowed admin denied audit rows = %d, want 0", got)
				}
				bsAssertAuditSweep(t, tenantID, startedAt, 3, seedActor, allowedActor)
				return
			}

			// Denied callers leave the seeded config untouched and write one
			// rejection audit for each attempt.
			after, _ := bsReadTenant(t, tenantID, adminID, `"1"`)
			if after.Rev != 1 || after.Enabled || after.Profiles[0].Label != "Epic and story drafting" {
				t.Fatalf("denied caller changed config: %+v", after)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
				t.Fatalf("denied caller command rows = %d, want 1", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
				t.Fatalf("denied caller outbox rows = %d, want 1", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND result='success'`, tenantID); got != 1 {
				t.Fatalf("denied caller success audit rows = %d, want 1", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
				t.Fatalf("denied update audit rows = %d, want 1", got)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionStateRejected); got != 1 {
				t.Fatalf("denied state audit rows = %d, want 1", got)
			}
			bsAssertAuditSweep(t, tenantID, startedAt, 3, seedActor, allowedActor)
		})
	}
}

// TestModelAPIConcurrentUpdateAndStateConflictSingleWinner covers MAP-09 C05S
// for concurrent updates, state transitions, replay after later revisions and
// stuck idempotency records.
func TestModelAPIConcurrentUpdateAndStateConflictSingleWinner(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	if created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString()); created.Rev != 1 {
		t.Fatalf("created rev = %d, want 1", created.Rev)
	}
	rev2, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	if rev2.Rev != 2 || rev2.Generation < 1 {
		t.Fatalf("baseline update config = %+v", rev2)
	}

	buildUpdate := func(label string) []byte {
		return bsTenantPayload(t, updateBody, func(obj map[string]any) {
			profiles := obj["profiles"].([]any)
			profiles[0].(map[string]any)["label"] = label
			obj["profiles"] = profiles
		})
	}
	reqs := []*http.Request{
		newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: buildUpdate("Concurrent B"), ifMatch: `"2"`, idemKey: uuid.NewString(),
		}),
		newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: buildUpdate("Concurrent C"), ifMatch: `"2"`, idemKey: uuid.NewString(),
		}),
	}
	results := bsRunConcurrent(reqs, testHandler.PutTenantModelAPI)
	statuses := []int{results[0].status, results[1].status}
	sort.Ints(statuses)
	if statuses[0] != http.StatusOK || statuses[1] != http.StatusPreconditionFailed {
		t.Fatalf("concurrent update statuses = %v, want [200 412]; bodies: %s | %s", statuses, results[0].body, results[1].body)
	}
	winner := 0
	if results[1].status == http.StatusOK {
		winner = 1
	}
	loser := 1 - winner
	if results[winner].etag != `"3"` || results[winner].resultVersion != "3" {
		t.Fatalf("update winner headers etag=%q result=%q, want \"3\"/3", results[winner].etag, results[winner].resultVersion)
	}
	winCfg, _ := bsDecodeRecorder(t, results[winner].body)
	wantLabel := "Concurrent B"
	if winner == 1 {
		wantLabel = "Concurrent C"
	}
	if winCfg.Rev != 3 || winCfg.Generation <= rev2.Generation || winCfg.Profiles[0].Label != wantLabel {
		t.Fatalf("update winner projection = %+v, want label %q", winCfg, wantLabel)
	}
	_, loseErr := bsDecodeRecorder(t, results[loser].body)
	if loseErr.Code != modelapi.CodeRevConflict || loseErr.Reason == nil || *loseErr.Reason != modelapi.ReasonStale {
		t.Fatalf("update loser error = %+v", loseErr)
	}
	updatedAudits := bsAuditRows(t, tenantID, modelAPIActionUpdated, "success")
	if len(updatedAudits) != 2 {
		t.Fatalf("updated success audits = %d, want 2 (baseline + winner)", len(updatedAudits))
	}
	for _, row := range updatedAudits {
		if bsMetaInt(t, bsAuditMeta(t, row), "after_version") == 3 {
			bsAssertChanged(t, row, 2, 3, []string{"profiles"})
		}
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND rev=3 AND kind=$2`, tenantID, modelAPIOutboxKindUpdated); got != 1 {
		t.Fatalf("outbox rows at rev3 = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 3 {
		t.Fatalf("command rows after update race = %d, want 3", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionPutRejected); got != 1 {
		t.Fatalf("update loser denied audits = %d, want 1", got)
	}

	// Concurrent identical enable state requests: one wins, one gets 412.
	enableReqs := []*http.Request{
		newTenantModelAPIStateReq(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"3"`, idemKey: uuid.NewString(),
		}),
		newTenantModelAPIStateReq(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"3"`, idemKey: uuid.NewString(),
		}),
	}
	enableKeys := []string{enableReqs[0].Header.Get("Idempotency-Key"), enableReqs[1].Header.Get("Idempotency-Key")}
	enableResults := bsRunConcurrent(enableReqs, testHandler.PutTenantModelAPIState)
	enableStatuses := []int{enableResults[0].status, enableResults[1].status}
	sort.Ints(enableStatuses)
	if enableStatuses[0] != http.StatusOK || enableStatuses[1] != http.StatusPreconditionFailed {
		t.Fatalf("concurrent state statuses = %v, want [200 412]; bodies: %s | %s", enableStatuses, enableResults[0].body, enableResults[1].body)
	}
	stateWinner := 0
	if enableResults[1].status == http.StatusOK {
		stateWinner = 1
	}
	stateLoser := 1 - stateWinner
	if enableResults[stateWinner].etag != `"4"` || enableResults[stateWinner].resultVersion != "4" {
		t.Fatalf("state winner headers etag=%q result=%q, want \"4\"/4", enableResults[stateWinner].etag, enableResults[stateWinner].resultVersion)
	}
	stateCfg, _ := bsDecodeRecorder(t, enableResults[stateWinner].body)
	if stateCfg.Rev != 4 || !stateCfg.Enabled || stateCfg.Generation <= winCfg.Generation {
		t.Fatalf("state winner projection = %+v", stateCfg)
	}
	_, stateLoseErr := bsDecodeRecorder(t, enableResults[stateLoser].body)
	if stateLoseErr.Code != modelapi.CodeRevConflict || stateLoseErr.Reason == nil || *stateLoseErr.Reason != modelapi.ReasonStale {
		t.Fatalf("state loser error = %+v", stateLoseErr)
	}
	if audits := bsAuditRows(t, tenantID, modelAPIActionStateUpdated, "success"); len(audits) != 1 {
		t.Fatalf("state_updated success audits = %d, want 1", len(audits))
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionStateRejected); got != 1 {
		t.Fatalf("state loser denied audits = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND rev=4 AND kind=$2`, tenantID, modelAPIOutboxKindUpdated); got != 1 {
		t.Fatalf("outbox rows at rev4 = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND status='succeeded' AND result_version=4`, tenantID, modelAPITenantStateRouteScope); got != 1 {
		t.Fatalf("state command rows result 4 = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND key=$3::uuid`, tenantID, modelAPITenantStateRouteScope, enableKeys[stateLoser]); got != 0 {
		t.Fatalf("state loser wrote command rows = %d, want 0", got)
	}

	// Advance to rev 5, then replay the winning enable key: the body and ETag
	// describe the current rev 5 projection while the result version stays 4.
	rev5, _ := bsPutState(t, tenantID, adminID, false, `"4"`, uuid.NewString())
	if rev5.Rev != 5 || rev5.Enabled {
		t.Fatalf("rev5 config = %+v", rev5)
	}
	replayReq := newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"3"`, idemKey: enableKeys[stateWinner],
	})
	replayResp := testutil.Call(t, testHandler.PutTenantModelAPIState, replayReq).Want(http.StatusOK)
	assertModelAPIHeaders(t, replayResp, `"5"`)
	assertModelAPIResultVersion(t, replayResp, "4")
	var replayCfg modelapi.TenantConfigResponse
	replayResp.JSON(&replayCfg)
	if err := modelapi.ValidateTenantConfigResponse(replayCfg); err != nil {
		t.Fatalf("replayed state projection invalid: %v", err)
	}
	if replayCfg.Rev != 5 || replayCfg.Enabled || replayCfg.Generation != rev5.Generation {
		t.Fatalf("replayed projection = %+v, want current rev5 %+v", replayCfg, rev5)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 5 {
		t.Fatalf("outbox rows after replay = %d, want 5", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 2 {
		t.Fatalf("state_updated success audits after replay = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND key=$3::uuid AND status='succeeded' AND result_version=4`, tenantID, modelAPITenantStateRouteScope, enableKeys[stateWinner]); got != 1 {
		t.Fatalf("replayed command result_version changed, matching rows = %d", got)
	}

	// Same key with a different state body is KEY_REUSED.
	reuseResp := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(false), ifMatch: `"3"`, idemKey: enableKeys[stateWinner],
	})).Want(http.StatusConflict)
	if ce := decodeModelAPIError(t, reuseResp); ce.Code != modelapi.CodeKeyReused {
		t.Fatalf("state key reuse error = %+v", ce)
	}

	// An active in-progress record with the matching digest yields IN_PROGRESS.
	inProgressKey := uuid.NewString()
	inProgressDigest := modelAPIStateRequestDigest(modelapi.PutStateRequest{Enabled: true}, `"5"`)
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, 'in_progress', now() + interval '1 hour')
	`, tenantID, adminID, modelAPITenantStateRouteScope, inProgressKey, inProgressDigest); err != nil {
		t.Fatalf("insert in-progress state command: %v", err)
	}
	inProgress := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"5"`, idemKey: inProgressKey,
	})).Want(http.StatusConflict)
	if ce := decodeModelAPIError(t, inProgress); ce.Code != modelapi.CodeInProgress || ce.Reason != nil {
		t.Fatalf("in-progress state error = %+v", ce)
	}

	// A succeeded record without result_version fails closed with 503.
	missingVersionKey := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO model_command (tenant_id, actor_id, route_scope, key, request_digest, status, result_version, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4::uuid, $5, 'succeeded', NULL, now() + interval '1 hour')
	`, tenantID, adminID, modelAPITenantStateRouteScope, missingVersionKey, inProgressDigest); err != nil {
		t.Fatalf("insert missing-version state command: %v", err)
	}
	missingVersion := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"5"`, idemKey: missingVersionKey,
	})).Want(http.StatusServiceUnavailable)
	if ce := decodeModelAPIError(t, missingVersion); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("missing result version error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionStateFailed); got != 1 {
		t.Fatalf("state_failed failure audits = %d, want 1", got)
	}
	afterAll, _ := bsReadTenant(t, tenantID, adminID, `"5"`)
	if afterAll.Rev != 5 || afterAll.Enabled || afterAll.Generation != rev5.Generation {
		t.Fatalf("stuck/idempotent state errors changed config: %+v", afterAll)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 10, bsAuditPair(audit.ActorUser, adminID))
}

func bsInstallAuditFailTrigger(t *testing.T, tenantID string) func() {
	t.Helper()
	fn := "test_model_api_audit_fail_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:10]
	dbfx.Exec(t, `CREATE OR REPLACE FUNCTION `+fn+`() RETURNS trigger AS $$ BEGIN IF NEW.tenant_id='`+tenantID+`'::uuid AND NEW.category='model_api' THEN RAISE EXCEPTION 'injected model api audit failure'; END IF; RETURN NEW; END $$ LANGUAGE plpgsql`)
	if err := testutil.ExecDDL(context.Background(), testPool, `CREATE TRIGGER `+fn+` BEFORE INSERT ON audit_event FOR EACH ROW EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatalf("install audit failure trigger: %v", err)
	}
	dropped := false
	drop := func() {
		if dropped {
			return
		}
		dropped = true
		if err := testutil.ExecDDL(context.Background(), testPool, `DROP TRIGGER IF EXISTS `+fn+` ON audit_event`); err != nil {
			t.Errorf("drop audit failure trigger %s: %v", fn, err)
		}
		if _, err := testPool.Exec(context.Background(), `DROP FUNCTION IF EXISTS `+fn+`()`); err != nil {
			t.Errorf("drop audit failure function %s: %v", fn, err)
		}
	}
	t.Cleanup(drop)
	return drop
}

// TestModelAPIPutAndStateAuditFailureRollsBack covers the audit write failure
// rollback requirement of MAP-09 C05S.
func TestModelAPIPutAndStateAuditFailureRollsBack(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	// First-create with a failing audit insert rolls back every row.
	drop := bsInstallAuditFailTrigger(t, tenantID)
	firstKey := uuid.NewString()
	createFail := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: firstBody, ifMatch: `"0"`, idemKey: firstKey,
	})).Want(http.StatusServiceUnavailable)
	assertModelAPIHeaders(t, createFail, "")
	if ce := decodeModelAPIError(t, createFail); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("create audit failure error = %+v", ce)
	}
	for _, table := range []string{"tenant_model_config", "tenant_model_profile", "model_command", "model_change_outbox"} {
		if got := modelAPICount(t, `SELECT count(*) FROM `+table+` WHERE tenant_id=$1::uuid`, tenantID); got != 0 {
			t.Fatalf("%s rows after failed create = %d, want 0", table, got)
		}
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 0 {
		t.Fatalf("audit rows after failed create = %d, want 0", got)
	}
	drop()

	created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())
	if created.Rev != 1 {
		t.Fatalf("created rev = %d, want 1", created.Rev)
	}
	createdGen := created.Generation

	// Update with a failing audit insert rolls back root, profiles, outbox and
	// command rows.
	drop = bsInstallAuditFailTrigger(t, tenantID)
	updateKey := uuid.NewString()
	updateFail := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: updateBody, ifMatch: `"1"`, idemKey: updateKey,
	})).Want(http.StatusServiceUnavailable)
	if ce := decodeModelAPIError(t, updateFail); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("update audit failure error = %+v", ce)
	}
	afterFail, _ := bsReadTenant(t, tenantID, adminID, `"1"`)
	if afterFail.Rev != 1 || afterFail.Generation != createdGen || afterFail.EgressPermit || !reflect.DeepEqual(afterFail.Profiles, created.Profiles) {
		t.Fatalf("failed update changed config: %+v", afterFail)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("outbox rows after failed update = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 1 {
		t.Fatalf("command rows after failed update = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND key=$2::uuid`, tenantID, updateKey); got != 0 {
		t.Fatalf("failed update left command rows: %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 1 {
		t.Fatalf("audit rows after failed update = %d, want 1", got)
	}
	drop()

	if rev2, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString()); rev2.Rev != 2 || rev2.Generation <= createdGen {
		t.Fatalf("retry update config = %+v", rev2)
	}
	rev2, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
	if rev2.Enabled {
		t.Fatalf("rev2 must be disabled: %+v", rev2)
	}

	// State change with a failing audit insert rolls back the revision and
	// outbox row and leaves no command for the key.
	drop = bsInstallAuditFailTrigger(t, tenantID)
	stateKey := uuid.NewString()
	stateFail := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: `"2"`, idemKey: stateKey,
	})).Want(http.StatusServiceUnavailable)
	if ce := decodeModelAPIError(t, stateFail); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("state audit failure error = %+v", ce)
	}
	afterStateFail, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
	if afterStateFail.Rev != 2 || afterStateFail.Generation != rev2.Generation || afterStateFail.Enabled {
		t.Fatalf("failed state changed config: %+v", afterStateFail)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
		t.Fatalf("outbox rows after failed state = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != 2 {
		t.Fatalf("command rows after failed state = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND key=$3::uuid`, tenantID, modelAPITenantStateRouteScope, stateKey); got != 0 {
		t.Fatalf("failed state left command rows: %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 2 {
		t.Fatalf("audit rows after failed state = %d, want 2", got)
	}
	drop()

	rev3, _ := bsPutState(t, tenantID, adminID, true, `"2"`, uuid.NewString())
	if rev3.Rev != 3 || rev3.Generation <= rev2.Generation || !rev3.Enabled {
		t.Fatalf("retry state config = %+v", rev3)
	}

	// Noop update with a failing audit insert must not record the command.
	drop = bsInstallAuditFailTrigger(t, tenantID)
	noopKey := uuid.NewString()
	noopFail := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: updateBody, ifMatch: `"3"`, idemKey: noopKey,
	})).Want(http.StatusServiceUnavailable)
	if ce := decodeModelAPIError(t, noopFail); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("noop audit failure error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2 AND key=$3::uuid`, tenantID, modelAPITenantRouteScope, noopKey); got != 0 {
		t.Fatalf("failed noop left command rows: %d", got)
	}
	afterNoopFail, _ := bsReadTenant(t, tenantID, adminID, `"3"`)
	if afterNoopFail.Rev != 3 || afterNoopFail.Generation != rev3.Generation || !afterNoopFail.Enabled {
		t.Fatalf("failed noop changed config: %+v", afterNoopFail)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api'`, tenantID); got != 3 {
		t.Fatalf("audit rows after failed noop = %d, want 3", got)
	}
	drop()

	noopCfg, noopResp := bsSaveTenant(t, tenantID, adminID, updateBody, `"3"`, noopKey)
	assertModelAPIHeaders(t, noopResp, `"3"`)
	assertModelAPIResultVersion(t, noopResp, "3")
	if noopCfg.Rev != 3 || noopCfg.Generation != rev3.Generation || !noopCfg.Enabled {
		t.Fatalf("retried noop changed config: %+v", noopCfg)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionNoop); got != 1 {
		t.Fatalf("noop success audits = %d, want 1", got)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 4, bsAuditPair(audit.ActorUser, adminID))
}

func bsStringPtrContains(ptr *modelapi.Reason, want modelapi.Reason) bool {
	return ptr != nil && *ptr == want
}

// TestModelAPIPutErrorsAndAuditContainNoSecretOrReference covers MAP-07 C04SB.
func TestModelAPIPutErrorsAndAuditContainNoSecretOrReference(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")
	fakeSecret := "sk-fake-bs-secret-value-" + uuid.NewString()[:8]
	fakeVersion := uuid.NewString()

	var bodies []string
	collect := func(resp *testutil.Response) *testutil.Response {
		bodies = append(bodies, resp.Text())
		return resp
	}

	seed, seedResp := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString())
	collect(seedResp)
	if seed.Rev != 1 {
		t.Fatalf("seed rev = %d, want 1", seed.Rev)
	}
	rev2, updateResp := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	collect(updateResp)
	if rev2.Rev != 2 {
		t.Fatalf("rev2 = %d, want 2", rev2.Rev)
	}

	// Simulate a stored secret reference directly; PUT T/state must not return
	// the version identifier or secret value.
	if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET secret_version=$2::uuid WHERE tenant_id=$1::uuid`, tenantID, fakeVersion); err != nil {
		t.Fatalf("set secret version: %v", err)
	}
	readWithSecret, readResp := bsReadTenant(t, tenantID, adminID, `"2"`)
	collect(readResp)
	if !readWithSecret.SecretConfigured || readWithSecret.Enabled {
		t.Fatalf("read with secret = %+v", readWithSecret)
	}

	// Enable with a stored secret: available and no secret leakage.
	rev3, enableResp := bsPutState(t, tenantID, adminID, true, `"2"`, uuid.NewString())
	collect(enableResp)
	if rev3.Rev != 3 || !rev3.Enabled || !rev3.SecretConfigured || !rev3.Available || rev3.Reason != nil {
		t.Fatalf("enabled with secret = %+v", rev3)
	}

	// Workspace projection omits secret fields entirely.
	wsID := newModelAPIWorkspace(t, tenantID, "ws-secret", map[string]string{adminID: "owner"})
	readW := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: adminID, workspace: wsID,
	})).Want(http.StatusOK)
	collect(readW)
	var wCfg modelapi.WorkspaceConfigResponse
	readW.JSON(&wCfg)
	if err := modelapi.ValidateWorkspaceConfigResponse(wCfg); err != nil {
		t.Fatalf("W projection invalid: %v", err)
	}
	if !wCfg.Available || wCfg.Rev != 3 {
		t.Fatalf("W projection = %+v", wCfg)
	}
	rawW := readW.Map()
	for _, forbidden := range []string{"secret_configured", "egress_permit", "secret_version"} {
		if _, ok := rawW[forbidden]; ok {
			t.Fatalf("W projection leaked %q", forbidden)
		}
	}

	// Profile-only update while enabled preserves the secret and stays enabled.
	profileBody := bsTenantPayload(t, updateBody, func(obj map[string]any) {
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["label"] = "Epic drafting v2"
		obj["profiles"] = profiles
	})
	rev4, profileResp := bsSaveTenant(t, tenantID, adminID, profileBody, `"3"`, uuid.NewString())
	collect(profileResp)
	if rev4.Rev != 4 || !rev4.Enabled || !rev4.SecretConfigured || !rev4.Available {
		t.Fatalf("profile-only update config = %+v", rev4)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND secret_version=$2::uuid`, tenantID, fakeVersion); got != 1 {
		t.Fatalf("profile-only update lost secret_version, matching rows = %d", got)
	}
	profileAuditRows := bsAuditRows(t, tenantID, modelAPIActionUpdated, "success")
	if len(profileAuditRows) != 2 {
		t.Fatalf("updated success audits = %d, want 2", len(profileAuditRows))
	}
	foundProfileUpdate := false
	for _, row := range profileAuditRows {
		if bsMetaInt(t, bsAuditMeta(t, row), "after_version") == 4 {
			foundProfileUpdate = true
			bsAssertChanged(t, row, 3, 4, []string{"profiles"})
		}
	}
	if !foundProfileUpdate {
		t.Fatal("missing profile update audit row 3->4")
	}

	// Environment change while enabled clears the secret and disables.
	envBody := bsTenantPayload(t, profileBody, func(obj map[string]any) {
		obj["environment"] = "staging"
	})
	rev5, envResp := bsSaveTenant(t, tenantID, adminID, envBody, `"4"`, uuid.NewString())
	collect(envResp)
	if rev5.Rev != 5 || rev5.Enabled || rev5.SecretConfigured {
		t.Fatalf("environment change config = %+v", rev5)
	}
	if !bsStringPtrContains(rev5.Reason, modelapi.ReasonDisabled) {
		t.Fatalf("environment change reason = %v, want DISABLED", rev5.Reason)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND secret_version IS NULL`, tenantID); got != 1 {
		t.Fatalf("environment change did not clear secret_version, matching rows = %d", got)
	}
	foundEnvUpdate := false
	for _, row := range bsAuditRows(t, tenantID, modelAPIActionUpdated, "success") {
		meta := bsAuditMeta(t, row)
		if bsMetaInt(t, meta, "after_version") == 5 {
			foundEnvUpdate = true
			bsAssertChanged(t, row, 4, 5, []string{"environment", "enabled"})
		}
	}
	if !foundEnvUpdate {
		t.Fatal("missing environment update audit row 4->5")
	}

	// Re-enable without a secret reports NO_SECRET, then storing a secret and
	// changing base_url while enabled clears it and disables again.
	rev6, reEnableResp := bsPutState(t, tenantID, adminID, true, `"5"`, uuid.NewString())
	collect(reEnableResp)
	if rev6.Rev != 6 || !rev6.Enabled || rev6.SecretConfigured || !bsStringPtrContains(rev6.Reason, modelapi.ReasonNoSecret) {
		t.Fatalf("re-enabled without secret = %+v", rev6)
	}
	if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET secret_version=$2::uuid WHERE tenant_id=$1::uuid`, tenantID, fakeVersion); err != nil {
		t.Fatalf("restore secret version: %v", err)
	}
	baseBody := bsTenantPayload(t, envBody, func(obj map[string]any) {
		obj["base_url"] = "https://models2.example.com/v1"
	})
	rev7, baseResp := bsSaveTenant(t, tenantID, adminID, baseBody, `"6"`, uuid.NewString())
	collect(baseResp)
	if rev7.Rev != 7 || rev7.Enabled || rev7.SecretConfigured {
		t.Fatalf("base_url change config = %+v", rev7)
	}
	if !bsStringPtrContains(rev7.Reason, modelapi.ReasonDisabled) {
		t.Fatalf("base_url change reason = %v, want DISABLED", rev7.Reason)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND secret_version IS NULL`, tenantID); got != 1 {
		t.Fatalf("base_url change did not clear secret_version, matching rows = %d", got)
	}
	foundBaseUpdate := false
	for _, row := range bsAuditRows(t, tenantID, modelAPIActionUpdated, "success") {
		meta := bsAuditMeta(t, row)
		if bsMetaInt(t, meta, "after_version") == 7 {
			foundBaseUpdate = true
			bsAssertChanged(t, row, 6, 7, []string{"base_url", "enabled"})
		}
	}
	if !foundBaseUpdate {
		t.Fatal("missing base_url update audit row 6->7")
	}

	// Invalid requests carrying fake secret material must never echo it in the
	// error envelope or rejection audit.
	invalidRequests := []struct {
		name   string
		body   []byte
		code   modelapi.ErrorCode
		field  string
		reason modelapi.Reason
	}{
		{
			name: "base_url_userinfo",
			body: bsTenantPayload(t, baseBody, func(obj map[string]any) {
				obj["base_url"] = "https://user:" + fakeSecret + "@models.example.com/v1"
			}),
			code:   modelapi.CodeUnsafeEndpoint,
			field:  "base_url",
			reason: modelapi.ReasonInvalid,
		},
		{
			name: "environment_control_and_secret",
			body: bsTenantPayload(t, baseBody, func(obj map[string]any) {
				obj["environment"] = "prod\n" + fakeSecret
			}),
			code:   modelapi.CodeInvalidConfig,
			field:  "environment",
			reason: modelapi.ReasonInvalid,
		},
		{
			name: "default_profiles_secret_key",
			body: bsTenantPayload(t, baseBody, func(obj map[string]any) {
				obj["default_profiles"] = map[string]any{"epic": "p1", fakeSecret: "p1"}
			}),
			code:   modelapi.CodeInvalidConfig,
			field:  "default_profiles",
			reason: modelapi.ReasonInvalid,
		},
		{
			name: "profile_id_secret",
			body: bsTenantPayload(t, baseBody, func(obj map[string]any) {
				profiles := obj["profiles"].([]any)
				profiles[0].(map[string]any)["id"] = "bad id " + fakeSecret
				obj["profiles"] = profiles
			}),
			code:   modelapi.CodeInvalidProfile,
			field:  "profiles",
			reason: modelapi.ReasonInvalid,
		},
	}
	for _, tc := range invalidRequests {
		resp := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: tc.body, ifMatch: `"7"`, idemKey: uuid.NewString(),
		})).Want(http.StatusUnprocessableEntity)
		collect(resp)
		ce := decodeModelAPIError(t, resp)
		if ce.Code != tc.code || ce.Field != tc.field || ce.Reason == nil || *ce.Reason != tc.reason {
			t.Fatalf("%s error = %+v", tc.name, ce)
		}
	}
	afterInvalid, _ := bsReadTenant(t, tenantID, adminID, `"7"`)
	if afterInvalid.Rev != 7 || afterInvalid.Enabled {
		t.Fatalf("invalid secret-bearing requests changed config: %+v", afterInvalid)
	}
	rejectedRows := bsAuditRows(t, tenantID, modelAPIActionPutRejected, "denied")
	if len(rejectedRows) != len(invalidRequests) {
		t.Fatalf("rejected put audit rows = %d, want %d", len(rejectedRows), len(invalidRequests))
	}

	// Scan every captured response body and every audit row of the tenant for
	// secret values or version references.
	for i, body := range bodies {
		for _, forbidden := range []string{fakeSecret, fakeVersion, "secret_version", "user:"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("response body %d leaked %q: %s", i, forbidden, body)
			}
		}
	}
	rows, err := testPool.Query(context.Background(), `
		SELECT action, COALESCE(reason_code,''), metadata::text
		FROM audit_event
		WHERE tenant_id=$1::uuid AND category='model_api'
	`, tenantID)
	if err != nil {
		t.Fatalf("scan audit rows: %v", err)
	}
	defer rows.Close()
	scanned := 0
	for rows.Next() {
		var action, reasonCode, metadata string
		if err := rows.Scan(&action, &reasonCode, &metadata); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		scanned++
		combined := action + " " + reasonCode + " " + metadata
		for _, forbidden := range []string{fakeSecret, fakeVersion, "secret_version", "user:"} {
			if strings.Contains(combined, forbidden) {
				t.Fatalf("audit row leaked %q: %s", forbidden, combined)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit rows: %v", err)
	}
	if scanned < 8 {
		t.Fatalf("scanned only %d audit rows, expected success and rejection coverage", scanned)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 11, bsAuditPair(audit.ActorUser, adminID))
}

type bsSnapshotHook struct {
	once  sync.Once
	after func() error
	hits  atomic.Int64
	err   error
}

func (h *bsSnapshotHook) run() error {
	h.hits.Add(1)
	h.err = h.after()
	return h.err
}

type bsHookTxStarter struct {
	inner txStarter
	hook  *bsSnapshotHook
}

func (s *bsHookTxStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &bsHookTx{Tx: tx, hook: s.hook}, nil
}

type bsHookTx struct {
	pgx.Tx
	hook *bsSnapshotHook
}

func (tx *bsHookTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := tx.Tx.QueryRow(ctx, sql, args...)
	if strings.Contains(sql, "SELECT base_url, environment, egress_permit, enabled, limits, default_profiles,") &&
		strings.Contains(sql, "FROM tenant_model_config") {
		return &bsHookRow{inner: row, hook: tx.hook}
	}
	return row
}

type bsHookRow struct {
	inner pgx.Row
	hook  *bsSnapshotHook
}

func (r *bsHookRow) Scan(dest ...any) error {
	if err := r.inner.Scan(dest...); err != nil {
		return err
	}
	var hookErr error
	r.hook.once.Do(func() { hookErr = r.hook.run() })
	return hookErr
}

func bsSnapshotHandler(after func() error) (*Handler, *bsSnapshotHook) {
	hook := &bsSnapshotHook{after: after}
	h := *testHandler
	h.TxStarter = &bsHookTxStarter{inner: testHandler.TxStarter, hook: hook}
	return &h, hook
}

func bsSnapshotSideTx(after func(ctx context.Context, tx pgx.Tx) error) func() error {
	return func() error {
		ctx := context.Background()
		tx, err := testPool.Begin(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := after(ctx, tx); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
}

// TestModelAPIGetSnapshotsUseSingleVersion blocks the read snapshot after the
// root row is read, commits a later version from another transaction, and
// verifies the response is still one committed version with no mixed fields.
func TestModelAPIGetSnapshotsUseSingleVersion(t *testing.T) {
	t.Run("tenant", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		body := modelAPISample(t, "positive/put_tenant_request.json")
		seed, _ := bsSaveTenant(t, tenantID, adminID, body, `"0"`, uuid.NewString())
		if seed.Rev != 1 {
			t.Fatalf("seed rev = %d, want 1", seed.Rev)
		}
		hook, hookState := bsSnapshotHandler(bsSnapshotSideTx(func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_config SET
					rev=2, generation=nextval('tenant_model_generation_seq'),
					base_url='https://models2.example.com/v1', environment='staging',
					limits=$2::jsonb, default_profiles=$3::jsonb, updated_at=now()
				WHERE tenant_id=$1::uuid
			`, tenantID,
				`{"max_concurrency":9,"max_requests_per_minute":130,"max_cost_per_call_micros":60000}`,
				`{"epic":"p1","story":"p1","issue":"p1"}`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_profile SET label='Epic drafting rev2', steps=ARRAY['epic','story','issue']::text[]
				WHERE tenant_id=$1::uuid AND id='p1'
			`, tenantID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `
				UPDATE tenant_model_profile SET label='Issue drafting rev2'
				WHERE tenant_id=$1::uuid AND id='p2'
			`, tenantID)
			return err
		}))
		snapResp := testutil.Call(t, hook.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, snapResp, `"1"`)
		var snap modelapi.TenantConfigResponse
		snapResp.JSON(&snap)
		if err := modelapi.ValidateTenantConfigResponse(snap); err != nil {
			t.Fatalf("snapshot T projection invalid: %v", err)
		}
		if hookState.err != nil || hookState.hits.Load() != 1 {
			t.Fatalf("snapshot hook err=%v hits=%d, want nil/1", hookState.err, hookState.hits.Load())
		}
		if !reflect.DeepEqual(snap, seed) {
			t.Fatalf("snapshot T mixed versions: got %+v, want %+v", snap, seed)
		}
		newCfg, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
		if newCfg.Rev != 2 || newCfg.Generation <= seed.Generation ||
			newCfg.BaseURL != "https://models2.example.com/v1" || newCfg.Environment != "staging" ||
			newCfg.Limits == nil || newCfg.Limits.MaxConcurrency != 9 || newCfg.Limits.MaxRequestsPerMinute != 130 ||
			!reflect.DeepEqual(newCfg.DefaultProfiles, map[string]string{"epic": "p1", "story": "p1", "issue": "p1"}) {
			t.Fatalf("post-snapshot T projection = %+v", newCfg)
		}
		if len(newCfg.Profiles) != 2 || newCfg.Profiles[0].Label != "Epic drafting rev2" ||
			!reflect.DeepEqual(newCfg.Profiles[0].Steps, []string{"epic", "story", "issue"}) ||
			newCfg.Profiles[1].Label != "Issue drafting rev2" {
			t.Fatalf("post-snapshot T profiles = %+v", newCfg.Profiles)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 1, bsAuditPair(audit.ActorUser, adminID))
	})

	t.Run("workspace", func(t *testing.T) {
		tenantID, adminID := newModelAPITenant(t)
		startedAt := time.Now()
		body := modelAPISample(t, "positive/put_tenant_request.json")
		if seed, _ := bsSaveTenant(t, tenantID, adminID, body, `"0"`, uuid.NewString()); seed.Rev != 1 {
			t.Fatalf("seed rev = %d, want 1", seed.Rev)
		}
		wsID := newModelAPIWorkspace(t, tenantID, "ws-snapshot", map[string]string{adminID: "owner"})
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO workspace_model_choice (tenant_id, workspace_id, choice_rev, updated_by)
			VALUES ($1::uuid, $2::uuid, 1, $3::uuid)
		`, tenantID, wsID, adminID); err != nil {
			t.Fatalf("insert workspace choice header: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
			VALUES ($1::uuid, $2::uuid, 'epic', 'p1'),
			       ($1::uuid, $2::uuid, 'story', 'p1'),
			       ($1::uuid, $2::uuid, 'issue', 'p2')
		`, tenantID, wsID); err != nil {
			t.Fatalf("insert workspace choice items: %v", err)
		}
		baselineResp := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
			userID: adminID, workspace: wsID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, baselineResp, `"1-1"`)
		var baseline modelapi.WorkspaceConfigResponse
		baselineResp.JSON(&baseline)
		if err := modelapi.ValidateWorkspaceConfigResponse(baseline); err != nil {
			t.Fatalf("baseline W projection invalid: %v", err)
		}
		if baseline.ChoiceRev != 1 || len(baseline.InvalidSteps) != 0 ||
			!reflect.DeepEqual(baseline.Choices, map[string]string{"epic": "p1", "story": "p1", "issue": "p2"}) {
			t.Fatalf("baseline W choices = %+v", baseline)
		}

		hook, hookState := bsSnapshotHandler(bsSnapshotSideTx(func(ctx context.Context, tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_config SET
					rev=2, generation=nextval('tenant_model_generation_seq'),
					base_url='https://models2.example.com/v1', environment='staging',
					limits=$2::jsonb, default_profiles=$3::jsonb, updated_at=now()
				WHERE tenant_id=$1::uuid
			`, tenantID,
				`{"max_concurrency":9,"max_requests_per_minute":130,"max_cost_per_call_micros":60000}`,
				`{"epic":"p1","story":"p1","issue":"p1"}`); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_profile SET label='Epic drafting rev2', steps=ARRAY['epic','story','issue']::text[]
				WHERE tenant_id=$1::uuid AND id='p1'
			`, tenantID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE tenant_model_profile SET label='Issue drafting rev2'
				WHERE tenant_id=$1::uuid AND id='p2'
			`, tenantID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE workspace_model_choice SET choice_rev=2, updated_at=now()
				WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
			`, tenantID, wsID); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				UPDATE workspace_model_choice_item SET profile_id='p2'
				WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND step='epic'
			`, tenantID, wsID); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `
				UPDATE workspace_model_choice_item SET profile_id='p1'
				WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND step='issue'
			`, tenantID, wsID)
			return err
		}))
		snapResp := testutil.Call(t, hook.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
			userID: adminID, workspace: wsID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, snapResp, `"1-1"`)
		var snap modelapi.WorkspaceConfigResponse
		snapResp.JSON(&snap)
		if err := modelapi.ValidateWorkspaceConfigResponse(snap); err != nil {
			t.Fatalf("snapshot W projection invalid: %v", err)
		}
		if hookState.err != nil || hookState.hits.Load() != 1 {
			t.Fatalf("snapshot hook err=%v hits=%d, want nil/1", hookState.err, hookState.hits.Load())
		}
		if !reflect.DeepEqual(snap, baseline) {
			t.Fatalf("snapshot W mixed versions: got %+v, want %+v", snap, baseline)
		}

		newResp := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
			userID: adminID, workspace: wsID,
		})).Want(http.StatusOK)
		assertModelAPIHeaders(t, newResp, `"2-2"`)
		var newCfg modelapi.WorkspaceConfigResponse
		newResp.JSON(&newCfg)
		if err := modelapi.ValidateWorkspaceConfigResponse(newCfg); err != nil {
			t.Fatalf("post-snapshot W projection invalid: %v", err)
		}
		if newCfg.Rev != 2 || newCfg.Generation <= baseline.Generation || newCfg.ChoiceRev != 2 ||
			newCfg.BaseURL != "https://models2.example.com/v1" || newCfg.Environment != "staging" ||
			newCfg.Limits == nil || newCfg.Limits.MaxConcurrency != 9 ||
			!reflect.DeepEqual(newCfg.Choices, map[string]string{"epic": "p2", "story": "p1", "issue": "p1"}) ||
			!reflect.DeepEqual(newCfg.InvalidSteps, []string{"epic"}) {
			t.Fatalf("post-snapshot W projection = %+v", newCfg)
		}
		if len(newCfg.Profiles) != 2 || newCfg.Profiles[0].Label != "Epic drafting rev2" ||
			!reflect.DeepEqual(newCfg.Profiles[0].Steps, []string{"epic", "story", "issue"}) ||
			newCfg.Profiles[1].Label != "Issue drafting rev2" {
			t.Fatalf("post-snapshot W profiles = %+v", newCfg.Profiles)
		}
		bsAssertAuditSweep(t, tenantID, startedAt, 1, bsAuditPair(audit.ActorUser, adminID))
	})
}

// TestModelAPIDisableSurvivesCorruptedProjection verifies that disabling reads
// only minimal root fields, commits atomically even when the old projection is
// unreadable, returns a safe response, and replays without duplicate effects.
func TestModelAPIDisableSurvivesCorruptedProjection(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	if created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString()); created.Rev != 1 {
		t.Fatalf("created rev = %d, want 1", created.Rev)
	}
	rev2, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	rev3, _ := bsPutState(t, tenantID, adminID, true, `"2"`, uuid.NewString())
	if rev3.Rev != 3 || !rev3.Enabled || rev3.Generation <= rev2.Generation {
		t.Fatalf("enabled seed config = %+v", rev3)
	}

	// Corrupt the stored defaults with a non-string value while keeping the
	// JSONB object satisfied and the legacy projection semantically invalid.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config
		SET default_profiles='{"epic":{"bad":1},"story":"p1","issue":"p2"}'::jsonb
		WHERE tenant_id=$1::uuid
	`, tenantID); err != nil {
		t.Fatalf("corrupt default_profiles: %v", err)
	}
	corruptRead := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID,
	})).Want(http.StatusServiceUnavailable)
	assertModelAPIHeaders(t, corruptRead, "")
	if strings.Contains(corruptRead.Text(), `"configured"`) {
		t.Fatalf("corrupted GET fabricated a config: %s", corruptRead.Text())
	}
	if ce := decodeModelAPIError(t, corruptRead); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("corrupted GET error = %+v", ce)
	}

	outboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID)
	commandBefore := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	genBefore := rev3.Generation
	disableKey := uuid.NewString()
	disableReq := func() *http.Request {
		return newTenantModelAPIStateReq(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: bsStateBody(false), ifMatch: `"3"`, idemKey: disableKey,
		})
	}
	disableResp := testutil.Call(t, testHandler.PutTenantModelAPIState, disableReq()).Want(http.StatusServiceUnavailable)
	assertModelAPIHeaders(t, disableResp, "")
	if strings.Contains(disableResp.Text(), `"configured"`) {
		t.Fatalf("corrupted disable fabricated a config: %s", disableResp.Text())
	}
	if ce := decodeModelAPIError(t, disableResp); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("corrupted disable error = %+v", ce)
	}

	var enabled bool
	var rev, generation int64
	var rotationPending bool
	if err := testPool.QueryRow(context.Background(), `
		SELECT enabled, rev, generation, rotation_pending
		FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, tenantID).Scan(&enabled, &rev, &generation, &rotationPending); err != nil {
		t.Fatalf("query disabled config row: %v", err)
	}
	if enabled || rev != 4 || generation <= genBefore || rotationPending {
		t.Fatalf("disabled row enabled=%v rev=%d gen=%d (was %d) pending=%v", enabled, rev, generation, genBefore, rotationPending)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore+1 {
		t.Fatalf("outbox rows after disable = %d, want %d", got, outboxBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope='tenant' AND rev=4 AND kind=$2`, tenantID, modelAPIOutboxKindUpdated); got != 1 {
		t.Fatalf("disable outbox rows at rev4 = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore+1 {
		t.Fatalf("command rows after disable = %d, want %d", got, commandBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=4`, tenantID, adminID, modelAPITenantStateRouteScope, disableKey); got != 1 {
		t.Fatalf("disable command rows = %d, want 1", got)
	}
	stateSuccess := bsAuditRows(t, tenantID, modelAPIActionStateUpdated, "success")
	if len(stateSuccess) != 2 {
		t.Fatalf("state_updated success audits = %d, want 2 (enable + disable)", len(stateSuccess))
	}
	foundDisable := false
	for _, row := range stateSuccess {
		meta := bsAuditMeta(t, row)
		if bsMetaInt(t, meta, "before_version") == 3 && bsMetaInt(t, meta, "after_version") == 4 {
			foundDisable = true
			bsAssertChanged(t, row, 3, 4, []string{"enabled"})
		}
	}
	if !foundDisable {
		t.Fatal("missing corrupted-disable state_updated audit row 3->4")
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='failure'`, tenantID, modelAPIActionStateFailed); got != 0 {
		t.Fatalf("state_failed audits after committed disable = %d, want 0", got)
	}

	// Replaying the same key returns the same safe failure without any
	// duplicate revision, generation, outbox, command or audit row.
	replayResp := testutil.Call(t, testHandler.PutTenantModelAPIState, disableReq()).Want(http.StatusServiceUnavailable)
	assertModelAPIHeaders(t, replayResp, "")
	if ce := decodeModelAPIError(t, replayResp); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("corrupted disable replay error = %+v", ce)
	}
	var replayEnabled bool
	var replayRev, replayGen int64
	if err := testPool.QueryRow(context.Background(), `
		SELECT enabled, rev, generation FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, tenantID).Scan(&replayEnabled, &replayRev, &replayGen); err != nil {
		t.Fatalf("query config after replay: %v", err)
	}
	if replayEnabled || replayRev != 4 || replayGen != generation {
		t.Fatalf("replay changed disabled row: enabled=%v rev=%d gen=%d want gen %d", replayEnabled, replayRev, replayGen, generation)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore+1 {
		t.Fatalf("outbox rows after replay = %d, want %d", got, outboxBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore+1 {
		t.Fatalf("command rows after replay = %d, want %d", got, commandBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 2 {
		t.Fatalf("state_updated success audits after replay = %d, want 2", got)
	}

	// A new key with the old If-Match sees the committed rev4 and is rejected
	// as stale without mutating anything.
	staleResp := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: bsStateBody(false), ifMatch: `"3"`, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionFailed)
	if ce := decodeModelAPIError(t, staleResp); ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale disable error = %+v", ce)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionStateRejected); got != 1 {
		t.Fatalf("state_rejected denied audits = %d, want 1", got)
	}

	afterRead := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID,
	})).Want(http.StatusServiceUnavailable)
	assertModelAPIHeaders(t, afterRead, "")
	if strings.Contains(afterRead.Text(), `"configured"`) {
		t.Fatalf("post-disable GET fabricated a config: %s", afterRead.Text())
	}
	if ce := decodeModelAPIError(t, afterRead); ce.Code != modelapi.CodeDependencyUnavailable {
		t.Fatalf("post-disable GET error = %+v", ce)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 7, bsAuditPair(audit.ActorUser, adminID))
}

// TestModelAPIEnableBlockedWhileRotationPending verifies that pending key
// rotation blocks enabling under the write lock, ordinary saves preserve the
// pending marker, and projections report the config unavailable.
func TestModelAPIEnableBlockedWhileRotationPending(t *testing.T) {
	tenantID, adminID := newModelAPITenant(t)
	startedAt := time.Now()
	firstBody := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	updateBody := modelAPISample(t, "positive/put_tenant_request.json")

	if created, _ := bsSaveTenant(t, tenantID, adminID, firstBody, `"0"`, uuid.NewString()); created.Rev != 1 {
		t.Fatalf("created rev = %d, want 1", created.Rev)
	}
	rev2, _ := bsSaveTenant(t, tenantID, adminID, updateBody, `"1"`, uuid.NewString())
	if rev2.Rev != 2 || rev2.Enabled || !rev2.EgressPermit {
		t.Fatalf("disabled fixture config = %+v", rev2)
	}
	oldVersion := uuid.NewString()
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET secret_version=$2::uuid, rotation_pending=true
		WHERE tenant_id=$1::uuid
	`, tenantID, oldVersion); err != nil {
		t.Fatalf("set pending rotation fixture: %v", err)
	}

	disabledCfg, _ := bsReadTenant(t, tenantID, adminID, `"2"`)
	if disabledCfg.Enabled || disabledCfg.Available || !disabledCfg.SecretConfigured ||
		!bsStringPtrContains(disabledCfg.Reason, modelapi.ReasonDisabled) {
		t.Fatalf("pending disabled projection = %+v", disabledCfg)
	}
	outboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID)
	commandBefore := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID)
	assertPendingFixture := func(wantRev int64, wantGen int64) {
		t.Helper()
		var enabled, pending bool
		var rev, generation int64
		var secretVersion string
		if err := testPool.QueryRow(context.Background(), `
			SELECT enabled, rev, generation, rotation_pending, COALESCE(secret_version::text,'')
			FROM tenant_model_config WHERE tenant_id=$1::uuid
		`, tenantID).Scan(&enabled, &rev, &generation, &pending, &secretVersion); err != nil {
			t.Fatalf("query pending fixture: %v", err)
		}
		if enabled || rev != wantRev || generation != wantGen || !pending || secretVersion != oldVersion {
			t.Fatalf("pending fixture enabled=%v rev=%d gen=%d wantGen=%d pending=%v secret=%q want=%q",
				enabled, rev, generation, wantGen, pending, secretVersion, oldVersion)
		}
	}
	assertPendingFixture(2, rev2.Generation)

	enableReq := func(ifMatch, key string) *http.Request {
		return newTenantModelAPIStateReq(t, modelAPIRequestOptions{
			userID: adminID, tenantID: tenantID, body: bsStateBody(true), ifMatch: ifMatch, idemKey: key,
		})
	}
	blocked := testutil.Call(t, testHandler.PutTenantModelAPIState, enableReq(`"2"`, uuid.NewString())).Want(http.StatusUnprocessableEntity)
	assertModelAPIHeaders(t, blocked, "")
	if ce := decodeModelAPIError(t, blocked); ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil ||
		*ce.Reason != modelapi.ReasonPolicyDenied || ce.Field != "enabled" {
		t.Fatalf("pending enable error = %+v", ce)
	}
	assertPendingFixture(2, rev2.Generation)
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore {
		t.Fatalf("outbox rows after blocked enable = %d, want %d", got, outboxBefore)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore {
		t.Fatalf("command rows after blocked enable = %d, want %d", got, commandBefore)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 0 {
		t.Fatalf("state_updated success audits after blocked enable = %d, want 0", got)
	}
	rejectedRows := bsAuditRows(t, tenantID, modelAPIActionStateRejected, "denied")
	if len(rejectedRows) != 1 {
		t.Fatalf("state_rejected denied audits = %d, want 1", len(rejectedRows))
	}
	bsAssertRejectionMeta(t, rejectedRows[0], string(modelapi.CodeInvalidConfig), "enabled", 2)

	// An ordinary profile-label save must preserve rotation_pending and the old
	// secret reference.
	profileBody := bsTenantPayload(t, updateBody, func(obj map[string]any) {
		profiles := obj["profiles"].([]any)
		profiles[0].(map[string]any)["label"] = "Epic drafting pending rotation"
		obj["profiles"] = profiles
	})
	rev3, _ := bsSaveTenant(t, tenantID, adminID, profileBody, `"2"`, uuid.NewString())
	if rev3.Rev != 3 || rev3.Enabled || !rev3.SecretConfigured || rev3.Available ||
		!bsStringPtrContains(rev3.Reason, modelapi.ReasonDisabled) {
		t.Fatalf("ordinary save under pending rotation = %+v", rev3)
	}
	assertPendingFixture(3, rev3.Generation)

	stillBlocked := testutil.Call(t, testHandler.PutTenantModelAPIState, enableReq(`"3"`, uuid.NewString())).Want(http.StatusUnprocessableEntity)
	assertModelAPIHeaders(t, stillBlocked, "")
	if ce := decodeModelAPIError(t, stillBlocked); ce.Code != modelapi.CodeInvalidConfig || ce.Reason == nil ||
		*ce.Reason != modelapi.ReasonPolicyDenied || ce.Field != "enabled" {
		t.Fatalf("pending enable after save error = %+v", ce)
	}
	assertPendingFixture(3, rev3.Generation)
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid`, tenantID); got != outboxBefore+1 {
		t.Fatalf("outbox rows after save/blocked enable = %d, want %d", got, outboxBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid`, tenantID); got != commandBefore+1 {
		t.Fatalf("command rows after save/blocked enable = %d, want %d", got, commandBefore+1)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='success'`, tenantID, modelAPIActionStateUpdated); got != 0 {
		t.Fatalf("state_updated success audits after save/blocked enable = %d, want 0", got)
	}
	rejectedRows = bsAuditRows(t, tenantID, modelAPIActionStateRejected, "denied")
	if len(rejectedRows) != 2 {
		t.Fatalf("state_rejected denied audits = %d, want 2", len(rejectedRows))
	}
	bsAssertRejectionMeta(t, rejectedRows[1], string(modelapi.CodeInvalidConfig), "enabled", 3)

	// Temporarily prove the projection itself is unavailable while enabled and
	// pending (for both T and W), without fabricating a usable config.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET enabled=true WHERE tenant_id=$1::uuid
	`, tenantID); err != nil {
		t.Fatalf("probe enabled pending state: %v", err)
	}
	probeT := testutil.Call(t, testHandler.GetTenantModelAPI, newTenantModelAPIReq(t, http.MethodGet, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, probeT, `"3"`)
	var probeTCfg modelapi.TenantConfigResponse
	probeT.JSON(&probeTCfg)
	if err := modelapi.ValidateTenantConfigResponse(probeTCfg); err != nil {
		t.Fatalf("pending enabled T projection invalid: %v", err)
	}
	if !probeTCfg.Enabled || probeTCfg.Available || !probeTCfg.SecretConfigured ||
		!bsStringPtrContains(probeTCfg.Reason, modelapi.ReasonPolicyDenied) {
		t.Fatalf("pending enabled T projection = %+v", probeTCfg)
	}
	wsID := newModelAPIWorkspace(t, tenantID, "ws-pending", map[string]string{adminID: "owner"})
	probeW := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: adminID, workspace: wsID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, probeW, `"3-0"`)
	var probeWCfg modelapi.WorkspaceConfigResponse
	probeW.JSON(&probeWCfg)
	if err := modelapi.ValidateWorkspaceConfigResponse(probeWCfg); err != nil {
		t.Fatalf("pending enabled W projection invalid: %v", err)
	}
	if !probeWCfg.Enabled || probeWCfg.Available ||
		!bsStringPtrContains(probeWCfg.Reason, modelapi.ReasonPolicyDenied) {
		t.Fatalf("pending enabled W projection = %+v", probeWCfg)
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_config SET enabled=false WHERE tenant_id=$1::uuid
	`, tenantID); err != nil {
		t.Fatalf("restore disabled pending fixture: %v", err)
	}
	bsAssertAuditSweep(t, tenantID, startedAt, 5, bsAuditPair(audit.ActorUser, adminID))
}
