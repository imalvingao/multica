package collabv1

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func peopleJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal people body: %v", err)
	}
	return string(b)
}

func TestPeopleHTTPContractAuthAndOrgLifecycle(t *testing.T) {
	h := newHarness(t)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	tenantQuery := h.scopeQuery(Scope{Kind: ScopeKindTenant, TenantID: h.tenantA})
	projQuery := h.scopeQuery(projScope)

	// Unauthenticated request is rejected before any validation.
	rec := h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery, nil, "", nil)
	assertError(t, rec, http.StatusUnauthorized, CodeUnauthenticated)

	createBody := peopleJSON(t, map[string]any{"scope": projScope, "name": "Platform Team"})

	// Default role permissions: member cannot create, guest cannot read.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.memberA), createBody, writeHeaders("org-member-denied", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+tenantQuery, humanP(h.nonMemberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Writes require Idempotency-Key and strict request bodies.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA), createBody, nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("missing idempotency field = %q", e.Field)
	}
	unknownBody := `{"scope":{"kind":"project","tenant_id":"` + h.tenantA + `","workspace_id":"` + h.wsA1 + `","project_id":"` + h.projA + `"},"name":"x","bogus":true}`
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA), unknownBody, writeHeaders("org-unknown", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "bogus" {
		t.Errorf("unknown field = %q, want bogus", e.Field)
	}

	// Create with idempotency: 201, replay returns the stored response.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA), createBody, writeHeaders("org-create-1", ""))
	body := decodeSuccess(t, rec, http.StatusCreated)
	firstCreateBody := rec.Body.String()
	data := body["data"].(map[string]any)
	orgID, _ := data["id"].(string)
	if orgID == "" || data["name"] != "Platform Team" || data["state"] != "active" || data["rev"] != float64(1) {
		t.Fatalf("created org = %#v", data)
	}
	if scope, _ := data["scope"].(map[string]any); scope["kind"] != "project" || scope["project_id"] != h.projA {
		t.Errorf("created org scope = %#v", data["scope"])
	}
	if actions, ok := body["allowed_actions"].([]any); !ok || len(actions) != 0 {
		t.Errorf("allowed_actions = %#v, want empty array", body["allowed_actions"])
	}
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA), createBody, writeHeaders("org-create-1", ""))
	if rec.Code != http.StatusCreated || rec.Body.String() != firstCreateBody {
		t.Fatalf("replay status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("replay header = %q", rec.Header().Get(HeaderReplayed))
	}
	rec = h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA), peopleJSON(t, map[string]any{"scope": projScope, "name": "Other"}), writeHeaders("org-create-1", ""))
	assertError(t, rec, http.StatusConflict, CodeKeyReused)

	// Read access: member sees the org, cross-tenant and non-member do not.
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["id"] != orgID {
		t.Errorf("get org data = %#v", body["data"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID, humanP(h.nonMemberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 1 {
		t.Errorf("list orgs items = %#v", body["items"])
	}
	if next, ok := body["next_cursor"].(string); !ok || next != "" {
		t.Errorf("next_cursor = %#v, want empty string", body["next_cursor"])
	}

	// PATCH requires Idempotency-Key and If-Match and enforces CAS.
	patchBody := peopleJSON(t, map[string]any{"name": "Core Platform"})
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), patchBody, writeHeaders("org-patch-nomatch", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), patchBody, writeHeaders("org-patch-stale", "9"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), patchBody, writeHeaders("org-patch-1", "1"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["name"] != "Core Platform" || body["data"].(map[string]any)["rev"] != float64(2) {
		t.Errorf("patched org = %#v", body["data"])
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), patchBody, writeHeaders("org-patch-1", "1"))
	if rec.Code != http.StatusOK || rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("patch replay status=%d header=%q", rec.Code, rec.Header().Get(HeaderReplayed))
	}

	// Member item routes authorize on the organization scope.
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID, humanP(h.memberA), patchBody, writeHeaders("org-patch-member", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodDelete, APIPrefix+"/orgs/"+orgID, humanP(h.outsiderB), "", writeHeaders("org-del-other", "2"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
}

func TestPeopleHTTPMembersBindingsAndResolve(t *testing.T) {
	h := newHarness(t)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	projQuery := h.scopeQuery(projScope)

	// Seed an organization as admin through the HTTP API.
	rec := h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "name": "Delivery Org"}), writeHeaders("m-org", ""))
	body := decodeSuccess(t, rec, http.StatusCreated)
	orgID := body["data"].(map[string]any)["id"].(string)
	if body["data"].(map[string]any)["rev"] != float64(1) {
		t.Fatalf("org rev = %#v", body["data"])
	}

	// Member management: permission, If-Match CAS and mapping validation.
	// memberA lacks org.member_manage.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.memberA),
		peopleJSON(t, map[string]any{"user": h.leadA, "role": "reviewer"}), writeHeaders("m-denied", "1"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// Missing If-Match.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.leadA, "role": "reviewer"}), writeHeaders("m-nomatch", ""))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("member missing If-Match field = %q", e.Field)
	}
	// Stale If-Match.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.leadA, "role": "reviewer"}), writeHeaders("m-stale", "99"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	// A non-tenant-member cannot be added.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.nonMemberA, "role": "reviewer"}), writeHeaders("m-nonmember", "1"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "user" {
		t.Errorf("non-member field = %q", e.Field)
	}
	// Add memberA (primary tech_manager) -> org rev 2, then guestA -> org rev 3.
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.memberA, "role": "tech_manager", "rank": 1, "primary": true}), writeHeaders("m-add-1", "1"))
	body = decodeSuccess(t, rec, http.StatusCreated)
	memberRow := body["data"].(map[string]any)
	if memberRow["user"] != h.memberA || memberRow["role"] != "tech_manager" || memberRow["primary"] != true || memberRow["rev"] != float64(2) {
		t.Fatalf("added member = %#v", memberRow)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.adminA),
		peopleJSON(t, map[string]any{"user": h.guestA, "role": "tech_manager", "rank": 2}), writeHeaders("m-add-2", "2"))
	decodeSuccess(t, rec, http.StatusCreated)

	// List, filter and cursor-binding.
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 2 {
		t.Fatalf("members list = %#v", body["items"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID+"/members?role=tech_manager", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 2 {
		t.Errorf("filtered members = %#v", body["items"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID+"/members?role=missing", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("empty members = %#v", body["items"])
	}

	// PATCH member row (rank) -> org rev 4.
	rec = h.do(http.MethodPatch, APIPrefix+"/orgs/"+orgID+"/members/"+h.memberA+"?role=tech_manager", humanP(h.adminA),
		peopleJSON(t, map[string]any{"rank": 5}), writeHeaders("m-patch-1", "3"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["rank"] != float64(5) || body["data"].(map[string]any)["rev"] != float64(4) {
		t.Errorf("patched member = %#v", body["data"])
	}
	// Cross-tenant member route is hidden with 404.
	rec = h.do(http.MethodGet, APIPrefix+"/orgs/"+orgID+"/members", humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Bindings: create requires correct scope containment and admin permission.
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "org": orgID, "role": "tech_manager"}), writeHeaders("b-member-denied", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "org": orgID, "role": "tech_manager"}), nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("binding missing idempotency field = %q", e.Field)
	}
	// A project-scoped organization cannot back a workspace-scoped binding.
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": wsScope, "org": orgID, "role": "tech_manager"}), writeHeaders("b-mismatch", ""))
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if e.Message == "" {
		t.Error("scope mismatch message is empty")
	}
	// Create binding in the project scope with default mode all.
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "org": orgID, "role": "tech_manager"}), writeHeaders("b-create-1", ""))
	body = decodeSuccess(t, rec, http.StatusCreated)
	binding := body["data"].(map[string]any)
	bindingID := binding["id"].(string)
	if binding["mode"] != "all" || binding["state"] != "active" || binding["rev"] != float64(1) || binding["org"] != orgID {
		t.Fatalf("created binding = %#v", binding)
	}
	// Duplicate active scope+role is rejected.
	rec = h.do(http.MethodPost, APIPrefix+"/bindings", humanP(h.adminA),
		peopleJSON(t, map[string]any{"scope": projScope, "org": orgID, "role": "tech_manager"}), writeHeaders("b-dup", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "role" {
		t.Errorf("duplicate binding field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/bindings?"+projQuery+"&role=tech_manager", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 1 {
		t.Errorf("list bindings = %#v", body["items"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/bindings?"+projQuery, humanP(h.guestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/bindings/"+bindingID, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Resolve is read-only: no Idempotency-Key/If-Match required, and request
	// fields are strict (no client-supplied exempt or permission override).
	resolveBody := peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA, "stage": "S2", "role": "tech_manager"})
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBody, nil)
	// Both candidates (memberA and guestA) are returned, but guestA lacks
	// gate.vote, so the joint RBAC check blocks the whole resolution.
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleForbidden)
	if !strings.Contains(e.Message, "候选人员无权限") {
		t.Errorf("forbidden message = %q", e.Message)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), strings.TrimSuffix(resolveBody, "}")+`,"exempt":true}`, nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "exempt" {
		t.Errorf("resolve unknown field = %q, want exempt", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), strings.TrimSuffix(resolveBody, "}")+`,"permission":"binding.create"}`, nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "permission" {
		t.Errorf("resolve unknown field = %q, want permission", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA),
		peopleJSON(t, map[string]any{"scope": projScope, "req": h.reqA, "stage": "S2", "role": "unmapped_role"}), nil)
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped message = %q", e.Message)
	}

	// Remove guestA from the organization -> org rev 5, resolution now passes.
	rec = h.do(http.MethodDelete, APIPrefix+"/orgs/"+orgID+"/members/"+h.guestA+"?role=tech_manager", humanP(h.adminA), "", writeHeaders("m-del-guest", "4"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["rev"] != float64(5) {
		t.Errorf("org rev after member delete = %#v", body["data"])
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBody, nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	resolved := body["data"].(map[string]any)
	if users, ok := resolved["users"].([]any); !ok || len(users) != 1 || users[0] != h.memberA {
		t.Fatalf("resolved users = %#v", resolved["users"])
	}
	if resolved["source"] != "project" || resolved["mode"] != "all" || resolved["allow_basis"] != "resolved" || resolved["exempt"] != false {
		t.Errorf("resolved view = %#v", resolved)
	}
	if resolved["blocked_reason"] != nil {
		t.Errorf("blocked_reason = %#v, want null", resolved["blocked_reason"])
	}
	if _, ok := resolved["policy_rev"].(float64); !ok {
		t.Errorf("policy_rev = %#v", resolved["policy_rev"])
	}

	// PATCH binding mode requires If-Match and advances rev.
	rec = h.do(http.MethodPatch, APIPrefix+"/bindings/"+bindingID, humanP(h.adminA),
		peopleJSON(t, map[string]any{"mode": "sequential"}), writeHeaders("b-patch-nomatch", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("binding missing If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/bindings/"+bindingID, humanP(h.adminA),
		peopleJSON(t, map[string]any{"mode": "sequential"}), writeHeaders("b-patch-1", "1"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["mode"] != "sequential" || body["data"].(map[string]any)["rev"] != float64(2) {
		t.Errorf("patched binding = %#v", body["data"])
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBody, nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["mode"] != "sequential" {
		t.Errorf("resolved mode = %#v", body["data"])
	}

	// Archive binding -> active binding disappears and resolve is unmapped.
	rec = h.do(http.MethodDelete, APIPrefix+"/bindings/"+bindingID, humanP(h.adminA), "", writeHeaders("b-del-1", "2"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["state"] != "archived" || body["data"].(map[string]any)["rev"] != float64(3) {
		t.Errorf("archived binding = %#v", body["data"])
	}
	rec = h.do(http.MethodPost, APIPrefix+"/resolve", humanP(h.memberA), resolveBody, nil)
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeRoleUnmapped)
	if !strings.Contains(e.Message, "角色未分配") {
		t.Errorf("unmapped after archive message = %q", e.Message)
	}

	// Archive organization with stale/current If-Match and idempotency.
	rec = h.do(http.MethodDelete, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), "", writeHeaders("m-org-del-stale", "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	rec = h.do(http.MethodDelete, APIPrefix+"/orgs/"+orgID, humanP(h.adminA), "", writeHeaders("m-org-del-1", "5"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["state"] != "archived" {
		t.Errorf("archived org = %#v", body["data"])
	}
	// Archived organization default list is empty, state=archived returns it.
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 0 {
		t.Errorf("active orgs after archive = %#v", body["items"])
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&state=archived", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if items, ok := body["items"].([]any); !ok || len(items) != 1 {
		t.Errorf("archived orgs = %#v", body["items"])
	}
}

func TestPeopleHTTPListPaginationAndCursorBinding(t *testing.T) {
	h := newHarness(t)
	h.rt.RegisterPeopleRoutes()
	projScope := h.projAScope()
	projQuery := h.scopeQuery(projScope)

	for i, name := range []string{"Org One", "Org Two"} {
		rec := h.do(http.MethodPost, APIPrefix+"/orgs", humanP(h.adminA),
			peopleJSON(t, map[string]any{"scope": projScope, "name": name}), writeHeaders("page-org-"+name, ""))
		decodeSuccess(t, rec, http.StatusCreated)
		_ = i
	}

	rec := h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&limit=1", humanP(h.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	items := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("page1 items = %d, want 1", len(items))
	}
	next, _ := body["next_cursor"].(string)
	if next == "" {
		t.Fatal("page1 next_cursor is empty")
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&limit=1&cursor="+next, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	page2 := body["items"].([]any)
	if len(page2) != 1 || page2[0].(map[string]any)["id"] == items[0].(map[string]any)["id"] {
		t.Errorf("page2 items = %#v", page2)
	}

	// Reusing the cursor with different filters is rejected.
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&limit=1&state=archived&cursor="+next, humanP(h.memberA), "", nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Errorf("cursor filter mismatch field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&limit=0", humanP(h.memberA), "", nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "limit" {
		t.Errorf("invalid limit field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/orgs?"+projQuery+"&state=bogus", humanP(h.memberA), "", nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "state" {
		t.Errorf("invalid state field = %q", e.Field)
	}
}
