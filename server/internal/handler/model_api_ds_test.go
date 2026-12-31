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
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func dsTenantConfigBody(t *testing.T, tenantID string) []byte {
	t.Helper()
	body := map[string]any{
		"base_url":      "https://models.example.com/v1",
		"environment":   "production",
		"egress_permit": true,
		"limits": map[string]any{
			"max_concurrency":          8,
			"max_requests_per_minute":  120,
			"max_cost_per_call_micros": 50000,
		},
		"default_profiles": map[string]string{"epic": "p1", "story": "p1", "issue": "p2"},
		"profiles": []map[string]any{
			{
				"id": "p1", "label": "Epic and story", "model": "model-a",
				"steps": []string{"epic", "story"}, "enabled": true,
				"max_input_bytes": 200000, "max_output_tokens": 4096, "max_cost_per_call_micros": 20000,
			},
			{
				"id": "p2", "label": "Issue", "model": "model-b",
				"steps": []string{"issue"}, "enabled": true,
				"max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000,
			},
			{
				"id": "p3", "label": "Disabled epic", "model": "model-c",
				"steps": []string{"epic"}, "enabled": false,
				"max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000,
			},
			{
				"id": "p4", "label": "Story only", "model": "model-d",
				"steps": []string{"story"}, "enabled": true,
				"max_input_bytes": 100000, "max_output_tokens": 2048, "max_cost_per_call_micros": 10000,
			},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal tenant config body: %v", err)
	}
	_ = tenantID
	return raw
}

func dsChoicesBody(t *testing.T, choices map[string]string) []byte {
	t.Helper()
	if choices == nil {
		choices = map[string]string{}
	}
	raw, err := json.Marshal(map[string]any{"choices": choices})
	if err != nil {
		t.Fatalf("marshal choices body: %v", err)
	}
	return raw
}

func dsRawChoicesBody(t *testing.T, payload map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal raw body: %v", err)
	}
	return raw
}

func newWorkspaceChoicesReq(t *testing.T, opts modelAPIRequestOptions) *http.Request {
	t.Helper()
	path := "/api/workspaces/" + opts.workspace + "/model-api/choices"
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
	return withURLParams(req, "id", opts.workspace)
}

// dsSetupConfiguredTenant creates an active tenant with one enabled tenant
// config (rev 1) and a workspace owned by a separate non-guest member.
func dsSetupConfiguredTenant(t *testing.T, prefix string) (tenantID, adminID, workspaceID, ownerID string) {
	t.Helper()
	tenantID, adminID = newModelAPITenant(t)
	body := dsTenantConfigBody(t, tenantID)
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: adminID, tenantID: tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, created, `"1"`)
	ownerID = newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	workspaceID = newModelAPIWorkspace(t, tenantID, prefix, map[string]string{ownerID: "owner"})
	return tenantID, adminID, workspaceID, ownerID
}

func dsWorkspaceState(t *testing.T, tenantID, workspaceID string) (choiceRev int64, exists bool, choices map[string]string) {
	t.Helper()
	ctx := context.Background()
	err := testPool.QueryRow(ctx, `
		SELECT choice_rev FROM workspace_model_choice
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID).Scan(&choiceRev)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return 0, false, map[string]string{}
		}
		t.Fatalf("read choice header: %v", err)
	}
	rows, err := testPool.Query(ctx, `
		SELECT step, profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID)
	if err != nil {
		t.Fatalf("read choice items: %v", err)
	}
	defer rows.Close()
	choices = map[string]string{}
	for rows.Next() {
		var step, profileID string
		if err := rows.Scan(&step, &profileID); err != nil {
			t.Fatalf("scan choice item: %v", err)
		}
		choices[step] = profileID
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("choice items rows: %v", err)
	}
	return choiceRev, true, choices
}

// dsWorkspaceMutationSnapshot captures every row a workspace settings or
// choices write could touch: the complete workspace.settings JSON, the choice
// header and item rows, the tenant model config version/generation, and all
// model change outbox rows for the tenant.
func dsWorkspaceMutationSnapshot(t *testing.T, tenantID, workspaceID string) string {
	t.Helper()
	ctx := context.Background()
	queries := []struct {
		name string
		sql  string
		args []any
	}{
		{"settings", `SELECT COALESCE((SELECT settings::text FROM workspace WHERE id=$1::uuid), '')`, []any{workspaceID}},
		{"choice_header", `SELECT COALESCE((SELECT choice_rev::text || '|' || updated_at::text || '|' || COALESCE(updated_by::text, '') FROM workspace_model_choice WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid), '')`, []any{tenantID, workspaceID}},
		{"choice_items", `SELECT COALESCE((SELECT jsonb_agg(jsonb_build_array(step, profile_id) ORDER BY step)::text FROM workspace_model_choice_item WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid), '[]')`, []any{tenantID, workspaceID}},
		{"tenant_config", `SELECT COALESCE((SELECT rev::text || '|' || generation::text FROM tenant_model_config WHERE tenant_id=$1::uuid), '')`, []any{tenantID}},
		{"outbox", `SELECT COALESCE((SELECT jsonb_agg(jsonb_build_array(workspace_scope, rev, kind) ORDER BY workspace_scope, rev, kind)::text FROM model_change_outbox WHERE tenant_id=$1::uuid), '[]')`, []any{tenantID}},
	}
	parts := make([]string, 0, len(queries))
	for _, q := range queries {
		var value string
		if err := testPool.QueryRow(ctx, q.sql, q.args...).Scan(&value); err != nil {
			t.Fatalf("snapshot %s: %v", q.name, err)
		}
		parts = append(parts, q.name+"="+value)
	}
	return strings.Join(parts, "\n")
}

func TestModelAPIWorkspaceChoicesPermissionMatrix(t *testing.T) {
	tenantID, adminID, wsID, owner := dsSetupConfiguredTenant(t, "ws-ds-matrix")
	wsAdminUser := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsMember := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsGuest := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	guestOwner := newModelAPIUserWithTenantRole(t, tenantID, "guest", "active")
	restrictedOwner := newModelAPIUserWithTenantRole(t, tenantID, "member", "restricted")
	platformAdmin := newModelAPIPlatformAdmin(t)
	otherTenantID, outsider := newModelAPITenant(t)
	// Add the matrix members to wsID as well.
	for userID, role := range map[string]string{
		wsAdminUser: "admin", wsMember: "member", wsGuest: "guest",
		guestOwner: "owner", restrictedOwner: "owner",
	} {
		if _, err := testPool.Exec(context.Background(), `INSERT INTO member (workspace_id, user_id, role) VALUES ($1::uuid, $2::uuid, $3)`, wsID, userID, role); err != nil {
			t.Fatalf("insert member: %v", err)
		}
	}
	otherWs := newModelAPIWorkspace(t, otherTenantID, "ws-ds-other", map[string]string{outsider: "owner"})

	beforeDenied := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionWSChoicesRejected)

	cases := []struct {
		name    string
		userID  string
		ws      string
		ifMatch string
		want    int
		code    modelapi.ErrorCode
		headers map[string]string
		auth    bool
		idemKey string
	}{
		{name: "tenant_admin_no_workspace", userID: adminID, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true},
		{name: "workspace_member", userID: wsMember, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true},
		{name: "workspace_guest", userID: wsGuest, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true},
		{name: "tenant_guest_workspace_owner", userID: guestOwner, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true},
		{name: "restricted_tenant_member_owner", userID: restrictedOwner, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true},
		{name: "cross_tenant_outsider", userID: outsider, ws: wsID, ifMatch: `"1-0"`, want: 404, code: modelapi.CodeNotFound, auth: true},
		{name: "cross_tenant_workspace", userID: owner, ws: otherWs, ifMatch: `"1-0"`, want: 404, code: modelapi.CodeNotFound, auth: true},
		{name: "platform_admin_only", userID: platformAdmin, ws: wsID, ifMatch: `"1-0"`, want: 404, code: modelapi.CodeNotFound, auth: true},
		{name: "agent_actor", userID: owner, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true, headers: map[string]string{"X-Actor-Source": "task_token", "X-Agent-ID": uuid.NewString()}},
		{name: "tenant_hint_mismatch", userID: owner, ws: wsID, ifMatch: `"1-0"`, want: 403, code: modelapi.CodeForbidden, auth: true, headers: map[string]string{"X-Tenant-ID": uuid.NewString()}},
		{name: "unauthenticated", userID: "", ws: wsID, ifMatch: `"1-0"`, want: 401, code: modelapi.CodeUnauthenticated, auth: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
				userID: tc.userID, workspace: tc.ws, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
				ifMatch: tc.ifMatch, idemKey: uuid.NewString(), headers: tc.headers, noAuth: !tc.auth,
			})).Want(tc.want)
			assertModelAPIHeaders(t, resp, "")
			if got := resp.Header().Get(modelAPIIdempotencyResultVersionHeader); got != "" {
				t.Errorf("rejection %s = %q, want empty", modelAPIIdempotencyResultVersionHeader, got)
			}
			ce := decodeModelAPIError(t, resp)
			if ce.Code != tc.code {
				t.Fatalf("error code = %s, want %s", ce.Code, tc.code)
			}
			if rev, exists, choices := dsWorkspaceState(t, tenantID, wsID); exists || rev != 0 || len(choices) != 0 {
				t.Fatalf("rejected write changed DB: rev=%d exists=%v choices=%v", rev, exists, choices)
			}
		})
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPIWorkspaceChoicesRouteScope(wsID)); got != 0 {
		t.Fatalf("rejected writes recorded model_command rows = %d, want 0", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND category='model_api' AND action=$2 AND result='denied'`, tenantID, modelAPIActionWSChoicesRejected); got <= beforeDenied || got-beforeDenied < 8 {
		t.Fatalf("rejected audit delta = %d (before %d), want at least 8", got-beforeDenied, beforeDenied)
	}

	// Matching X-Tenant-ID plus workspace owner and workspace admin succeed.
	ownerResp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
		ifMatch: `"1-0"`, idemKey: uuid.NewString(), headers: map[string]string{"X-Tenant-ID": tenantID},
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, ownerResp, `"1-1"`)
	assertModelAPIResultVersion(t, ownerResp, "2")

	adminResp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: wsAdminUser, workspace: wsID, body: dsChoicesBody(t, map[string]string{"epic": "p1", "issue": "p2"}),
		ifMatch: `"1-1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, adminResp, `"1-2"`)
	assertModelAPIResultVersion(t, adminResp, "3")

	// Tenant admin still cannot write workspace choices after the workspace has
	// a configured choice.
	deniedAfter := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: adminID, workspace: wsID, body: dsChoicesBody(t, map[string]string{}),
		ifMatch: `"1-2"`, idemKey: uuid.NewString(),
	})).Want(http.StatusForbidden)
	if ce := decodeModelAPIError(t, deniedAfter); ce.Code != modelapi.CodeForbidden {
		t.Fatalf("tenant admin denied code = %s", ce.Code)
	}
	if rev, exists, choices := dsWorkspaceState(t, tenantID, wsID); !exists || rev != 2 || !reflect.DeepEqual(choices, map[string]string{"epic": "p1", "issue": "p2"}) {
		t.Fatalf("choices after matrix = rev=%d exists=%v choices=%v", rev, exists, choices)
	}
}

func TestModelAPIWorkspaceChoicesWriteFlowIsolationAndAudit(t *testing.T) {
	tenantID, adminID, wsA, ownerA := dsSetupConfiguredTenant(t, "ws-ds-flow-a")
	ownerB := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsB := newModelAPIWorkspace(t, tenantID, "ws-ds-flow-b", map[string]string{ownerB: "owner"})
	ctx := context.Background()

	var genBefore int64
	var revBefore int64
	if err := testPool.QueryRow(ctx, `SELECT rev, generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&revBefore, &genBefore); err != nil {
		t.Fatalf("read tenant config versions: %v", err)
	}
	tenantOutboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope='tenant'`, tenantID)
	wsBOutboxBefore := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsB)

	key1 := uuid.NewString()
	first := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
		ifMatch: `"1-0"`, idemKey: key1,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, first, `"1-1"`)
	assertModelAPIResultVersion(t, first, "2")
	var firstResp modelapi.WorkspaceConfigResponse
	first.JSON(&firstResp)
	if err := modelapi.ValidateWorkspaceConfigResponse(firstResp); err != nil {
		t.Fatalf("saved W projection invalid: %v", err)
	}
	if !firstResp.Configured || firstResp.Rev != revBefore || firstResp.Generation != genBefore ||
		firstResp.ChoiceRev != 1 || !reflect.DeepEqual(firstResp.Choices, map[string]string{"epic": "p1"}) ||
		len(firstResp.InvalidSteps) != 0 {
		t.Fatalf("first response = %+v", firstResp)
	}
	if !reflect.DeepEqual(firstResp.DefaultProfiles, map[string]string{"epic": "p1", "story": "p1", "issue": "p2"}) {
		t.Fatalf("default_profiles changed: %+v", firstResp.DefaultProfiles)
	}
	if len(firstResp.Profiles) != 3 {
		t.Fatalf("enabled profiles count = %d, want 3 (p1,p2,p4)", len(firstResp.Profiles))
	}
	raw := first.Map()
	for _, leaked := range []string{"secret_configured", "egress_permit"} {
		if _, ok := raw[leaked]; ok {
			t.Fatalf("W response leaked %s", leaked)
		}
	}
	if rev, exists, choices := dsWorkspaceState(t, tenantID, wsA); !exists || rev != 1 || !reflect.DeepEqual(choices, map[string]string{"epic": "p1"}) {
		t.Fatalf("wsA choice state = rev=%d exists=%v choices=%v", rev, exists, choices)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2 AND rev=1 AND kind=$3`, tenantID, wsA, modelAPIOutboxKindWSChoiceUpdated); got != 1 {
		t.Fatalf("wsA outbox rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND actor_id=$2::uuid AND route_scope=$3 AND key=$4::uuid AND status='succeeded' AND result_version=2`, tenantID, ownerA, modelAPIWorkspaceChoicesRouteScope(wsA), key1); got != 1 {
		t.Fatalf("succeeded command rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='success' AND metadata->>'policy_rev_before'='1' AND metadata->>'policy_rev_after'='2'`, tenantID, wsA, modelAPIActionWSChoicesUpdated); got != 1 {
		t.Fatalf("choices_updated audit rows = %d, want 1", got)
	}
	// Tenant config versions and tenant-scoped outbox are untouched, and wsB
	// keeps its own independent (empty) choice revision.
	if err := testPool.QueryRow(ctx, `SELECT rev, generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, tenantID).Scan(&revBefore, &genBefore); err != nil {
		t.Fatalf("reread tenant config versions: %v", err)
	}
	if revBefore != 1 || genBefore < 1 {
		t.Fatalf("tenant config versions changed: rev=%d gen=%d", revBefore, genBefore)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope='tenant'`, tenantID); got != tenantOutboxBefore {
		t.Fatalf("tenant outbox count = %d, want %d", got, tenantOutboxBefore)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsB); got != wsBOutboxBefore {
		t.Fatalf("wsB outbox count = %d, want %d", got, wsBOutboxBefore)
	}
	wsBRead := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: ownerB, workspace: wsB,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, wsBRead, `"1-0"`)
	var wsBResp modelapi.WorkspaceConfigResponse
	wsBRead.JSON(&wsBResp)
	if wsBResp.ChoiceRev != 0 || len(wsBResp.Choices) != 0 {
		t.Fatalf("wsB choices = %+v", wsBResp)
	}

	// Same key + same request replays the original result version without new
	// state, outbox, command or success audit rows.
	outboxAfterFirst := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsA)
	updatedAuditAfterFirst := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='success'`, tenantID, wsA, modelAPIActionWSChoicesUpdated)
	commandCountAfterFirst := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPIWorkspaceChoicesRouteScope(wsA))
	replay := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
		ifMatch: `"1-0"`, idemKey: key1,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, replay, `"1-1"`)
	assertModelAPIResultVersion(t, replay, "2")
	var replayResp modelapi.WorkspaceConfigResponse
	replay.JSON(&replayResp)
	if err := modelapi.ValidateWorkspaceConfigResponse(replayResp); err != nil {
		t.Fatalf("replayed W projection invalid: %v", err)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsA); got != outboxAfterFirst {
		t.Fatalf("replay outbox = %d, want %d", got, outboxAfterFirst)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='success'`, tenantID, wsA, modelAPIActionWSChoicesUpdated); got != updatedAuditAfterFirst {
		t.Fatalf("replay success audit = %d, want %d", got, updatedAuditAfterFirst)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_command WHERE tenant_id=$1::uuid AND route_scope=$2`, tenantID, modelAPIWorkspaceChoicesRouteScope(wsA)); got != commandCountAfterFirst {
		t.Fatalf("replay command rows = %d, want %d", got, commandCountAfterFirst)
	}

	// Same key with a different body conflicts with KEY_REUSED and leaves DB.
	reused := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"epic": "p1", "issue": "p2"}),
		ifMatch: `"1-0"`, idemKey: key1,
	})).Want(http.StatusConflict)
	if ce := decodeModelAPIError(t, reused); ce.Code != modelapi.CodeKeyReused {
		t.Fatalf("reused key code = %s", ce.Code)
	}

	// Stale If-Match and missing If-Match are rejected without state change.
	stale := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"epic": "p1", "issue": "p2"}),
		ifMatch: `"1-0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionFailed)
	if ce := decodeModelAPIError(t, stale); ce.Code != modelapi.CodeRevConflict || ce.Reason == nil || *ce.Reason != modelapi.ReasonStale {
		t.Fatalf("stale response = %+v", ce)
	}
	missing := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{}),
		idemKey: uuid.NewString(),
	})).Want(http.StatusPreconditionRequired)
	if ce := decodeModelAPIError(t, missing); ce.Code != modelapi.CodePreconditionRequired {
		t.Fatalf("missing If-Match code = %s", ce.Code)
	}

	// Next accepted change advances choice_rev and policy rev again.
	second := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"epic": "p1", "issue": "p2"}),
		ifMatch: `"1-1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, second, `"1-2"`)
	assertModelAPIResultVersion(t, second, "3")
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2 AND rev=2 AND kind=$3`, tenantID, wsA, modelAPIOutboxKindWSChoiceUpdated); got != 1 {
		t.Fatalf("wsA rev=2 outbox rows = %d, want 1", got)
	}

	// Noop: same choices with a new key does not advance choice_rev, outbox or
	// choices_updated audit, and still records a succeeded command.
	third := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"issue": "p2", "epic": "p1"}),
		ifMatch: `"1-2"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, third, `"1-2"`)
	assertModelAPIResultVersion(t, third, "3")
	if rev, _, _ := dsWorkspaceState(t, tenantID, wsA); rev != 2 {
		t.Fatalf("noop advanced choice_rev to %d", rev)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsA); got != 2 {
		t.Fatalf("wsA outbox rows after noop = %d, want 2", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='success'`, tenantID, wsA, modelAPIActionWSChoicesNoop); got != 1 {
		t.Fatalf("noop audit rows = %d, want 1", got)
	}

	// Full replace keeps only supplied steps (canonical step order not required
	// in response map) and clearing restores empty choices while keeping the
	// header revision.
	replaceResp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{"story": "p4"}),
		ifMatch: `"1-2"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, replaceResp, `"1-3"`)
	assertModelAPIResultVersion(t, replaceResp, "4")
	var replaceOut modelapi.WorkspaceConfigResponse
	replaceResp.JSON(&replaceOut)
	if !reflect.DeepEqual(replaceOut.Choices, map[string]string{"story": "p4"}) {
		t.Fatalf("replace choices = %+v", replaceOut.Choices)
	}
	clearResp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{}),
		ifMatch: `"1-3"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, clearResp, `"1-4"`)
	assertModelAPIResultVersion(t, clearResp, "5")
	var clearOut modelapi.WorkspaceConfigResponse
	clearResp.JSON(&clearOut)
	if err := modelapi.ValidateWorkspaceConfigResponse(clearOut); err != nil {
		t.Fatalf("cleared W projection invalid: %v", err)
	}
	if clearOut.ChoiceRev != 4 || len(clearOut.Choices) != 0 || len(clearOut.InvalidSteps) != 0 {
		t.Fatalf("cleared response = %+v", clearOut)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2 AND rev=4 AND kind=$3`, tenantID, wsA, modelAPIOutboxKindWSChoiceUpdated); got != 1 {
		t.Fatalf("wsA rev=4 outbox rows = %d, want 1", got)
	}
	// Clearing again is a noop and keeps ETag/choice_rev stable.
	clearAgain := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: ownerA, workspace: wsA, body: dsChoicesBody(t, map[string]string{}),
		ifMatch: `"1-4"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, clearAgain, `"1-4"`)
	assertModelAPIResultVersion(t, clearAgain, "5")
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsA); got != 4 {
		t.Fatalf("wsA outbox rows after clear noop = %d, want 4", got)
	}
	_ = adminID
}

func TestModelAPIWorkspaceChoicesValidationRejectsDatabaseUnchanged(t *testing.T) {
	tenantID, _, wsID, owner := dsSetupConfiguredTenant(t, "ws-ds-validation")
	initial := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
		ifMatch: `"1-0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, initial, `"1-1"`)

	// Cross-tenant profile id for the 404 probing rule.
	otherTenantID, _, _, _ := dsSetupConfiguredTenant(t, "ws-ds-other")
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1::uuid, 'other-p', 'Other tenant', 'model-x', ARRAY['epic'], true, 1000, 1000, 1000)
	`, otherTenantID); err != nil {
		t.Fatalf("insert other tenant profile: %v", err)
	}
	// Same-tenant soft-deleted profile.
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled,
			max_input_bytes, max_output_tokens, max_cost_per_call_micros, deleted_at
		) VALUES ($1::uuid, 'deleted-p', 'Deleted', 'model-y', ARRAY['issue'], true, 1000, 1000, 1000, now())
	`, tenantID); err != nil {
		t.Fatalf("insert deleted profile: %v", err)
	}

	beforeOutbox := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsID)
	beforeRejected := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='denied'`, tenantID, wsID, modelAPIActionWSChoicesRejected)

	cases := []struct {
		name    string
		body    []byte
		ifMatch string
		idemKey string
		want    int
		code    modelapi.ErrorCode
		reason  modelapi.Reason
		audited bool
	}{
		{
			name: "unknown_top_level_field", body: dsRawChoicesBody(t, map[string]any{"choices": map[string]string{"epic": "p1"}, "enabled": true}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "enterprise_field_injection", body: dsRawChoicesBody(t, map[string]any{"base_url": "https://evil.example.com", "choices": map[string]string{}}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "unsupported_step", body: dsRawChoicesBody(t, map[string]any{"choices": map[string]string{"sprint": "p1"}}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "bad_profile_id_format", body: dsRawChoicesBody(t, map[string]any{"choices": map[string]string{"epic": "bad id"}}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "malformed_json", body: []byte(`{"choices":`),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "disabled_profile", body: dsChoicesBody(t, map[string]string{"epic": "p3"}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 422, code: modelapi.CodeInvalidProfile, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "wrong_step_profile", body: dsChoicesBody(t, map[string]string{"epic": "p2"}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 422, code: modelapi.CodeInvalidProfile, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "unknown_same_tenant_profile", body: dsChoicesBody(t, map[string]string{"epic": "missing-p"}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 422, code: modelapi.CodeInvalidProfile, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "deleted_same_tenant_profile", body: dsChoicesBody(t, map[string]string{"issue": "deleted-p"}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 422, code: modelapi.CodeInvalidProfile, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "cross_tenant_profile", body: dsChoicesBody(t, map[string]string{"epic": "other-p"}),
			ifMatch: `"1-1"`, idemKey: uuid.NewString(), want: 404, code: modelapi.CodeNotFound, audited: true,
		},
		{
			name: "stale_if_match", body: dsChoicesBody(t, map[string]string{"issue": "p2"}),
			ifMatch: `"9-1"`, idemKey: uuid.NewString(), want: 412, code: modelapi.CodeRevConflict, reason: modelapi.ReasonStale, audited: true,
		},
		{
			name: "missing_if_match", body: dsChoicesBody(t, map[string]string{"issue": "p2"}),
			idemKey: uuid.NewString(), want: 428, code: modelapi.CodePreconditionRequired, audited: true,
		},
		{
			name: "missing_idempotency_key", body: dsChoicesBody(t, map[string]string{"issue": "p2"}),
			ifMatch: `"1-1"`, want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
		{
			name: "invalid_idempotency_key", body: dsChoicesBody(t, map[string]string{"issue": "p2"}),
			ifMatch: `"1-1"`, idemKey: "not-a-uuid", want: 400, code: modelapi.CodeInvalidBody, reason: modelapi.ReasonInvalid, audited: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
				userID: owner, workspace: wsID, body: tc.body, ifMatch: tc.ifMatch, idemKey: tc.idemKey,
			})).Want(tc.want)
			assertModelAPIHeaders(t, resp, "")
			if got := resp.Header().Get(modelAPIIdempotencyResultVersionHeader); got != "" {
				t.Errorf("rejection %s = %q, want empty", modelAPIIdempotencyResultVersionHeader, got)
			}
			ce := decodeModelAPIError(t, resp)
			if ce.Code != tc.code {
				t.Fatalf("error code = %s, want %s (%s)", ce.Code, tc.code, resp.Text())
			}
			if tc.reason != "" {
				if ce.Reason == nil || *ce.Reason != tc.reason {
					t.Fatalf("reason = %v, want %s", ce.Reason, tc.reason)
				}
			}
			if rev, exists, choices := dsWorkspaceState(t, tenantID, wsID); !exists || rev != 1 || !reflect.DeepEqual(choices, map[string]string{"epic": "p1"}) {
				t.Fatalf("rejected write changed DB: rev=%d exists=%v choices=%v", rev, exists, choices)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsID); got != beforeOutbox {
				t.Fatalf("outbox rows = %d, want %d", got, beforeOutbox)
			}
			if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='denied'`, tenantID, wsID, modelAPIActionWSChoicesRejected); got != beforeRejected+1 {
				t.Fatalf("rejected audit rows = %d, want %d", got, beforeRejected+1)
			}
			beforeRejected++
		})
	}

	// Seed a valid split_config with default_agents and bindings so rejection
	// cases can prove an existing non-empty workspace.settings stays intact.
	seedAgent := uuid.NewString()
	seedBindings := map[string]any{"epic": map[string]any{"p1": seedAgent}}
	seedDefaultAgents := map[string]any{"epic": seedAgent}
	seed := withURLParam(newRequestAs(owner, http.MethodPatch, "/api/workspaces/"+wsID, map[string]any{
		"settings": map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{
				"default_agents": seedDefaultAgents,
				"bindings":       seedBindings,
			},
		},
	}), "id", wsID)
	seedRec := httptest.NewRecorder()
	testHandler.UpdateWorkspace(seedRec, seed)
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed valid split_config status = %d body=%s, want 200", seedRec.Code, seedRec.Body.String())
	}
	baseline := dsWorkspaceMutationSnapshot(t, tenantID, wsID)

	// Direct generic settings writes cannot inject model API state or the
	// legacy default_profiles override. Case variants must not slip past the
	// write allowlist just because the historical read decoder folds JSON field
	// case; every rejection leaves settings, choices, tenant version and
	// outbox byte-for-byte unchanged.
	settingsCases := []struct {
		name     string
		settings map[string]any
	}{
		{name: "model_api", settings: map[string]any{"model_api": map[string]any{"base_url": "https://evil.example.com"}}},
		{name: "model_api_config", settings: map[string]any{"model_api_config": map[string]any{"choices": map[string]string{"epic": "p2"}}}},
		{name: "model_config", settings: map[string]any{"model_config": map[string]any{"enabled": true}}},
		{name: "tenant_model_config", settings: map[string]any{"tenant_model_config": map[string]any{"rev": 99}}},
		{name: "split_config_default_profiles", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"default_profiles": map[string]string{"epic": "p2"}},
		}},
		{name: "split_config_default_profiles_title_case", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"Default_Profiles": map[string]string{"epic": "p2"}},
		}},
		{name: "split_config_default_profiles_upper_case", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"DEFAULT_PROFILES": map[string]string{"epic": "p2"}},
		}},
		{name: "split_config_default_profiles_mixed_case", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"default_Profiles": map[string]string{"epic": "p2"}},
		}},
		{name: "split_config_legacy_with_valid_default_agents", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{
				"default_agents":   seedDefaultAgents,
				"default_profiles": map[string]string{"epic": "p2"},
			},
		}},
		{name: "split_config_legacy_case_variant_with_valid_bindings", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{
				"bindings":         seedBindings,
				"Default_Profiles": map[string]string{"epic": "p2"},
			},
		}},
		{name: "split_config_case_variant_allowed_bindings", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"Bindings": seedBindings},
		}},
		{name: "split_config_case_variant_allowed_default_agents", settings: map[string]any{
			collabv1.SplitWorkspaceConfigSettingKey: map[string]any{"Default_Agents": seedDefaultAgents},
		}},
	}
	for _, step := range settingsCases {
		t.Run("generic_settings_"+step.name, func(t *testing.T) {
			before := dsWorkspaceMutationSnapshot(t, tenantID, wsID)
			if before != baseline {
				t.Fatalf("snapshot drifted before %s: %s\nwant %s", step.name, before, baseline)
			}
			req := withURLParam(newRequestAs(owner, http.MethodPatch, "/api/workspaces/"+wsID, map[string]any{"settings": step.settings}), "id", wsID)
			w := httptest.NewRecorder()
			testHandler.UpdateWorkspace(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("generic settings %s status = %d body=%s, want 400", step.name, w.Code, w.Body.String())
			}
			after := dsWorkspaceMutationSnapshot(t, tenantID, wsID)
			if after != before {
				t.Fatalf("generic settings %s changed persisted state\nbefore: %s\nafter:  %s", step.name, before, after)
			}
			if rev, exists, choices := dsWorkspaceState(t, tenantID, wsID); !exists || rev != 1 || !reflect.DeepEqual(choices, map[string]string{"epic": "p1"}) {
				t.Fatalf("generic settings %s changed choices: rev=%d exists=%v choices=%v", step.name, rev, exists, choices)
			}
		})
	}
}

func TestModelAPIWorkspaceChoicesUnconfiguredTenant(t *testing.T) {
	tenantID, _ := newModelAPITenant(t)
	owner := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, "ws-ds-unconfigured", map[string]string{owner: "owner"})

	read := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, read, `"0-0"`)

	// Non-empty choices cannot reference any profile in an unconfigured tenant.
	nonEmpty := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{"epic": "p1"}),
		ifMatch: `"0-0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, nonEmpty); ce.Code != modelapi.CodeInvalidProfile {
		t.Fatalf("unconfigured non-empty code = %s", ce.Code)
	}

	cleared := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{}),
		ifMatch: `"0-0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, cleared, `"0-0"`)
	assertModelAPIResultVersion(t, cleared, "1")
	var out modelapi.WorkspaceConfigResponse
	cleared.JSON(&out)
	if err := modelapi.ValidateWorkspaceConfigResponse(out); err != nil {
		t.Fatalf("unconfigured clear projection invalid: %v", err)
	}
	if !reflect.DeepEqual(out, modelapi.UnconfiguredWorkspaceResponse()) {
		t.Fatalf("unconfigured clear response = %+v", out)
	}
	if _, exists, _ := dsWorkspaceState(t, tenantID, wsID); exists {
		t.Fatal("unconfigured clear created a workspace_model_choice header")
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsID); got != 0 {
		t.Fatalf("unconfigured clear outbox rows = %d, want 0", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND category='model_api' AND action=$3 AND result='success'`, tenantID, wsID, modelAPIActionWSChoicesNoop); got != 1 {
		t.Fatalf("unconfigured clear noop audit rows = %d, want 1", got)
	}
}

func TestModelAPIWorkspaceChoicesDeletedChosenProfileNeverAutoSelects(t *testing.T) {
	tenantID, _, wsID, owner := dsSetupConfiguredTenant(t, "ws-ds-deleted")
	chosen := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{"story": "p4"}),
		ifMatch: `"1-0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, chosen, `"1-1"`)

	// Deleting the chosen profile leaves the explicit choice untouched; the
	// projection reports it invalid rather than silently selecting another
	// enabled profile.
	if _, err := testPool.Exec(context.Background(), `
		UPDATE tenant_model_profile SET deleted_at = now()
		WHERE tenant_id=$1::uuid AND id='p4'
	`, tenantID); err != nil {
		t.Fatalf("soft delete p4: %v", err)
	}
	read := testutil.Call(t, testHandler.GetWorkspaceModelAPI, newWorkspaceModelAPIReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID,
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, read, `"1-1"`)
	var out modelapi.WorkspaceConfigResponse
	read.JSON(&out)
	if err := modelapi.ValidateWorkspaceConfigResponse(out); err != nil {
		t.Fatalf("deleted-choice projection invalid: %v", err)
	}
	if !reflect.DeepEqual(out.Choices, map[string]string{"story": "p4"}) {
		t.Fatalf("choices auto-selected after profile deletion: %+v", out.Choices)
	}
	if len(out.InvalidSteps) != 1 || out.InvalidSteps[0] != "story" {
		t.Fatalf("invalid_steps = %v, want [story]", out.InvalidSteps)
	}
	for _, p := range out.Profiles {
		if p.ID == "p4" {
			t.Fatalf("deleted profile p4 still projected: %+v", out.Profiles)
		}
	}
	// Re-selecting the deleted profile is rejected and leaves the choice using
	// the stale p4 selection unchanged.
	reject := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{"story": "p4"}),
		ifMatch: `"1-1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusUnprocessableEntity)
	if ce := decodeModelAPIError(t, reject); ce.Code != modelapi.CodeInvalidProfile {
		t.Fatalf("reselect deleted profile code = %s", ce.Code)
	}
	// Clearing is allowed and still does not select a fallback profile.
	clear := testutil.Call(t, testHandler.PutWorkspaceModelAPIChoices, newWorkspaceChoicesReq(t, modelAPIRequestOptions{
		userID: owner, workspace: wsID, body: dsChoicesBody(t, map[string]string{}),
		ifMatch: `"1-1"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	assertModelAPIHeaders(t, clear, `"1-2"`)
	var cleared modelapi.WorkspaceConfigResponse
	clear.JSON(&cleared)
	if len(cleared.Choices) != 0 || len(cleared.InvalidSteps) != 0 {
		t.Fatalf("cleared after deletion = choices=%+v invalid=%v", cleared.Choices, cleared.InvalidSteps)
	}
}

func TestModelAPIWorkspaceChoicesConcurrentWritersSingleWinner(t *testing.T) {
	tenantID, _, wsID, owner := dsSetupConfiguredTenant(t, "ws-ds-concurrent")
	type result struct {
		status        int
		etag          string
		resultVersion string
		body          []byte
	}
	keys := []string{uuid.NewString(), uuid.NewString()}
	bodies := [][]byte{
		dsChoicesBody(t, map[string]string{"epic": "p1"}),
		dsChoicesBody(t, map[string]string{"issue": "p2"}),
	}
	results := make([]result, len(keys))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range keys {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := newWorkspaceChoicesReq(t, modelAPIRequestOptions{
				userID: owner, workspace: wsID, body: bodies[i], ifMatch: `"1-0"`, idemKey: keys[i],
			})
			rec := httptest.NewRecorder()
			<-start
			testHandler.PutWorkspaceModelAPIChoices(rec, req)
			results[i] = result{
				status:        rec.Code,
				etag:          rec.Header().Get("ETag"),
				resultVersion: rec.Header().Get(modelAPIIdempotencyResultVersionHeader),
				body:          rec.Body.Bytes(),
			}
		}(i)
	}
	close(start)
	wg.Wait()

	statuses := []int{results[0].status, results[1].status}
	sort.Ints(statuses)
	if statuses[0] != http.StatusOK || statuses[1] != http.StatusPreconditionFailed {
		t.Fatalf("concurrent choices statuses = %v, want [200 412]; bodies: %s | %s", statuses, results[0].body, results[1].body)
	}
	winner := 0
	if results[1].status == http.StatusOK {
		winner = 1
	}
	if results[winner].etag != `"1-1"` || results[winner].resultVersion != "2" {
		t.Fatalf("winner etag/result = %q/%q, want \"1-1\"/2", results[winner].etag, results[winner].resultVersion)
	}
	var out modelapi.WorkspaceConfigResponse
	if err := json.Unmarshal(results[winner].body, &out); err != nil {
		t.Fatalf("decode winner: %v", err)
	}
	if err := modelapi.ValidateWorkspaceConfigResponse(out); err != nil {
		t.Fatalf("winner projection invalid: %v", err)
	}
	if rev, exists, _ := dsWorkspaceState(t, tenantID, wsID); !exists || rev != 1 {
		t.Fatalf("choice_rev after race = %d exists=%v, want 1 true", rev, exists)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM model_change_outbox WHERE tenant_id=$1::uuid AND workspace_scope=$2`, tenantID, wsID); got != 1 {
		t.Fatalf("outbox rows after race = %d, want 1", got)
	}
}
