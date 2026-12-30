package collabv1

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
)

// TestSyncPermissionsIntegrationPG verifies the effective sync permission
// metadata against policies persisted in PostgreSQL: the GET /sync metadata
// and the retry enforcement must change together after grants, denies,
// revocations, restores, and agent delegation policies are written through
// the public policy API.
func TestSyncPermissionsIntegrationPG(t *testing.T) {
	h, pool, _, syncStore := newSyncPGHarness(t)
	projA := h.projAScope()
	projQuery := h.scopeQuery(projA)
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projA2Query := h.scopeQuery(projA2)
	wsA1 := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	wsA1Query := h.scopeQuery(wsA1)
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}

	rec := h.do(http.MethodPost, APIPrefix+"/iterations", humanP(h.adminA), peopleJSON(t, map[string]any{
		"scope": projA, "name": "Permissions PG Sprint", "start_at": "2027-07-01T00:00:00Z",
	}), writeHeaders("sync-perm-pg-iter", ""))
	iterData := decodeSuccess(t, rec, http.StatusCreated)["data"].(map[string]any)
	iterID := iterData["id"].(string)
	eventID := iterData["sync_event_id"].(string)
	sr := syncRecordForEvent(t, syncStore, eventID)
	if sr.Status != SyncStatusPending || sr.Attempt != 0 || sr.Rev != 1 {
		t.Fatalf("initial persisted sync record = %+v", sr)
	}

	// A successful read returns authoritative metadata without writing audit
	// records and leaves the existing list shape intact.
	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	if len(body) != 4 {
		t.Fatalf("GET /sync response keys = %#v, want items/next_cursor/trace_id/permissions", body)
	}
	requireSyncPermissions(t, body, true, false)
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("sync items = %d, want 1", len(items))
	}
	item := items[0].(map[string]any)
	if item["event_id"] != eventID || item["object_id"] != iterID || item["rev"] != float64(1) || item["attempt"] != float64(0) {
		t.Fatalf("sync item = %#v", item)
	}
	if records := h.audit.Records(); len(records) != 0 {
		t.Fatalf("successful GET /sync metadata evaluation wrote audit records: %+v", records)
	}

	createPolicy := func(idem string, body map[string]any) (string, int64) {
		t.Helper()
		policyRec := h.do(http.MethodPost, APIPrefix+"/policies", humanP(h.adminA), peopleJSON(t, body), writeHeaders(idem, ""))
		data := decodeSuccess(t, policyRec, http.StatusCreated)["data"].(map[string]any)
		return data["id"].(string), int64(data["rev"].(float64))
	}
	deletePolicy := func(id, idem string, rev int64) {
		t.Helper()
		policyRec := h.do(http.MethodDelete, APIPrefix+"/policies/"+id, humanP(h.adminA), "", writeHeaders(idem, strconv.FormatInt(rev, 10)))
		decodeSuccess(t, policyRec, http.StatusOK)
	}
	syncState := func(principal *middleware.Principal) (map[string]any, map[string]any) {
		t.Helper()
		listRec := h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, principal, "", nil)
		listBody := decodeSuccess(t, listRec, http.StatusOK)
		rawItems := listBody["items"].([]any)
		if len(rawItems) != 1 {
			t.Fatalf("sync items = %#v, want 1", rawItems)
		}
		return listBody, rawItems[0].(map[string]any)
	}
	retry := func(principal *middleware.Principal, idem, reason string, rev int64, wantAttempt int) {
		t.Helper()
		retryRec := h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", principal,
			peopleJSON(t, map[string]any{"reason": reason}),
			writeHeaders(idem, strconv.FormatInt(rev, 10)))
		retryBody := decodeSuccess(t, retryRec, http.StatusAccepted)
		if len(retryBody) != 3 {
			t.Fatalf("retry response keys = %#v, want data/allowed_actions/trace_id", retryBody)
		}
		retryData := retryBody["data"].(map[string]any)
		if retryData["event_id"] != eventID || retryData["original_event_id"] != eventID ||
			retryData["attempt"] != float64(wantAttempt) || retryData["status"] != SyncStatusPending {
			t.Fatalf("retry response data = %#v, want attempt %d", retryData, wantAttempt)
		}
	}

	// Denied and hidden reads keep the existing errors and expose no
	// permissions object.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	for _, tc := range []struct {
		name   string
		path   string
		status int
		code   string
	}{
		{"cross-tenant project", h.scopeQuery(projB), http.StatusNotFound, CodeNotFound},
		{"cross-tenant workspace", h.scopeQuery(Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsB1}), http.StatusNotFound, CodeNotFound},
		{"private project", h.scopeQuery(Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}), http.StatusNotFound, CodeNotFound},
	} {
		rec = h.do(http.MethodGet, APIPrefix+"/sync?"+tc.path, humanP(h.memberA), "", nil)
		assertError(t, rec, tc.status, tc.code)
		requireNoSyncPermissions(t, rec)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	requireNoSyncPermissions(t, rec)

	// Retry is denied before the grant and leaves the persisted record alone.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA),
		peopleJSON(t, map[string]any{"reason": "Retry before grant"}), writeHeaders("sync-perm-pg-retry-denied", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 0 || sr.Rev != 1 {
		t.Fatalf("denied retry changed persisted sync record: %+v", sr)
	}

	// Grant retry through the policy API; the persisted policy updates both
	// metadata and enforcement, without leaking into sibling scopes.
	allowRetryID, allowRetryRev := createPolicy("sync-perm-pg-allow-retry", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "user", "subject_id": h.memberA, "effect": "allow",
	})
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND tenant_id = $2::uuid AND subject_id = $3 AND effect = 'allow' AND rev = 1`,
		allowRetryID, h.tenantA, h.memberA); n != 1 {
		t.Fatalf("allow retry policy persisted rows = %d, want 1 (rev %d)", n, allowRetryRev)
	}
	listBody, item := syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	retry(humanP(h.memberA), "sync-perm-pg-retry-allow", "Retry after grant", int64(item["rev"].(float64)), 1)
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 1 || sr.Rev != 2 || sr.RetryReason == nil || *sr.RetryReason != "Retry after grant" {
		t.Fatalf("persisted sync record after allowed retry = %+v", sr)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projA2Query, humanP(h.memberA), "", nil)
	projA2Body := decodeSuccess(t, rec, http.StatusOK)
	requireSyncPermissions(t, projA2Body, true, false)
	if len(projA2Body["items"].([]any)) != 0 {
		t.Fatalf("projA2 items = %#v, want empty", projA2Body["items"])
	}

	// A role deny persisted in PostgreSQL wins over the explicit allow for
	// both metadata and retry.
	denyRetryID, denyRetryRev := createPolicy("sync-perm-pg-deny-retry", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "role", "subject_id": "member", "effect": "deny",
	})
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND subject_kind = 'role' AND subject_id = 'member' AND effect = 'deny'`, denyRetryID); n != 1 {
		t.Fatalf("deny retry policy persisted rows = %d, want 1", n)
	}
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, false)
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", humanP(h.memberA),
		peopleJSON(t, map[string]any{"reason": "Retry while denied"}),
		writeHeaders("sync-perm-pg-retry-denied-role", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.Action != string(PermSyncRetry) || last.ReasonCode != CodeDenied {
		t.Errorf("denied retry audit = %+v", last)
	}
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 1 || sr.Rev != 2 {
		t.Fatalf("denied role retry changed persisted sync record: %+v", sr)
	}

	// Deleting the deny restores the allow decision and retry.
	deletePolicy(denyRetryID, "sync-perm-pg-delete-deny-retry", denyRetryRev)
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	retry(humanP(h.memberA), "sync-perm-pg-retry-restored", "Retry after restore", int64(item["rev"].(float64)), 2)
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 2 || sr.Rev != 3 {
		t.Fatalf("persisted sync record after restored retry = %+v", sr)
	}

	// Revoking sync.read blocks the list endpoint and exposes no metadata;
	// deleting the deny restores read and retry.
	denyReadID, denyReadRev := createPolicy("sync-perm-pg-deny-read", map[string]any{
		"scope": projA, "action": "sync.read", "subject_kind": "user", "subject_id": h.memberA, "effect": "deny",
	})
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	deletePolicy(denyReadID, "sync-perm-pg-delete-deny-read", denyReadRev)
	listBody, item = syncState(humanP(h.memberA))
	requireSyncPermissions(t, listBody, true, true)
	if item["attempt"] != float64(2) || item["rev"] != float64(3) {
		t.Fatalf("sync item after read restore = %#v", item)
	}

	// Scope admins keep retry; workspace scope is readable but does not
	// inherit project-scoped retry policy.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, humanP(h.adminA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, true)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+wsA1Query, humanP(h.memberA), "", nil)
	requireSyncPermissions(t, decodeSuccess(t, rec, http.StatusOK), true, false)

	// Execution list responses stay unchanged and never carry permissions.
	rec = h.do(http.MethodGet, APIPrefix+"/execution/iterations?"+projQuery, humanP(h.memberA), "", nil)
	projBody := decodeSuccess(t, rec, http.StatusOK)
	if len(projBody) != 3 {
		t.Fatalf("execution list response keys = %#v, want items/next_cursor/trace_id", projBody)
	}

	// Agent metadata and enforcement require both an explicit agent grant
	// persisted in PostgreSQL and the effective user's decision.
	agentP := taskP(h.agentA, h.taskA, h.memberA)
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+projQuery, agentP, "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
	agentReadID, agentReadRev := createPolicy("sync-perm-pg-agent-read", map[string]any{
		"scope": projA, "action": "sync.read", "subject_kind": "agent", "subject_id": h.agentA, "effect": "allow",
	})
	if n := pgCount(t, pool, `SELECT count(*) FROM collab.policy WHERE id = $1::uuid AND subject_kind = 'agent' AND subject_id = $2 AND effect = 'allow'`, agentReadID, h.agentA); n != 1 {
		t.Fatalf("agent read policy persisted rows = %d, want 1 (rev %d)", n, agentReadRev)
	}
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, false)
	agentRetryID, agentRetryRev := createPolicy("sync-perm-pg-agent-retry", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "agent", "subject_id": h.agentA, "effect": "allow",
	})
	_ = agentRetryID
	_ = agentRetryRev
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, true)
	retry(agentP, "sync-perm-pg-agent-retry-ok", "Agent retry", int64(item["rev"].(float64)), 3)
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 3 || sr.Rev != 4 || sr.RetriedBy == nil || *sr.RetriedBy != mustUUID(t, h.agentA) {
		t.Fatalf("persisted sync record after agent retry = %+v", sr)
	}

	// Denying the effective user's retry overrides the explicit agent grant.
	denyAgentUserID, denyAgentUserRev := createPolicy("sync-perm-pg-agent-user-deny", map[string]any{
		"scope": projA, "action": "sync.retry", "subject_kind": "user", "subject_id": h.memberA, "effect": "deny",
	})
	listBody, item = syncState(agentP)
	requireSyncPermissions(t, listBody, true, false)
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+eventID+"/retry", agentP,
		peopleJSON(t, map[string]any{"reason": "Agent retry while user denied"}),
		writeHeaders("sync-perm-pg-agent-retry-denied", strconv.FormatInt(int64(item["rev"].(float64)), 10)))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	sr = syncRecordForEvent(t, syncStore, eventID)
	if sr.Attempt != 3 || sr.Rev != 4 {
		t.Fatalf("denied agent retry changed persisted sync record: %+v", sr)
	}
	deletePolicy(denyAgentUserID, "sync-perm-pg-delete-agent-user-deny", denyAgentUserRev)

	// The agent's delegation scope covers only projA; other scopes deny
	// without metadata.
	rec = h.do(http.MethodGet, APIPrefix+"/sync?"+wsA1Query, agentP, "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	requireNoSyncPermissions(t, rec)
}
