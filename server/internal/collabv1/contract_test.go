package collabv1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/authz"
)

func testUUID(t *testing.T, n int) string {
	t.Helper()
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func TestScopeValidate(t *testing.T) {
	tenant := testUUID(t, 1)
	ws := testUUID(t, 2)
	proj := testUUID(t, 3)
	valid := []Scope{
		{Kind: ScopeKindTenant, TenantID: tenant},
		{Kind: ScopeKindWorkspace, TenantID: tenant, WorkspaceID: ws},
		{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: proj},
	}
	for _, s := range valid {
		if err := s.Validate(); err != nil {
			t.Errorf("valid scope %+v rejected: %v", s, err)
		}
		if s.ScopeKey() == "" {
			t.Errorf("scope %+v has empty key", s)
		}
	}
	invalid := []struct {
		name  string
		scope Scope
		field string
	}{
		{"unknown kind", Scope{Kind: "org", TenantID: tenant}, "scope.kind"},
		{"empty kind", Scope{TenantID: tenant}, "scope.kind"},
		{"bad tenant", Scope{Kind: ScopeKindTenant, TenantID: "not-a-uuid"}, "scope.tenant_id"},
		{"tenant with workspace", Scope{Kind: ScopeKindTenant, TenantID: tenant, WorkspaceID: ws}, "scope"},
		{"tenant with project", Scope{Kind: ScopeKindTenant, TenantID: tenant, ProjectID: proj}, "scope"},
		{"workspace missing ws", Scope{Kind: ScopeKindWorkspace, TenantID: tenant}, "scope.workspace_id"},
		{"workspace bad ws", Scope{Kind: ScopeKindWorkspace, TenantID: tenant, WorkspaceID: "x"}, "scope.workspace_id"},
		{"workspace with project", Scope{Kind: ScopeKindWorkspace, TenantID: tenant, WorkspaceID: ws, ProjectID: proj}, "scope.project_id"},
		{"project missing project", Scope{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: ws}, "scope.project_id"},
		{"project bad project", Scope{Kind: ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: "x"}, "scope.project_id"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.scope.Validate()
			if err == nil {
				t.Fatalf("invalid scope accepted: %+v", tc.scope)
			}
			if err.Status != http.StatusBadRequest || err.Code != CodeInvalidField || err.Field != tc.field {
				t.Errorf("got %d/%s field=%q, want 400/INVALID_FIELD field=%q", err.Status, err.Code, err.Field, tc.field)
			}
		})
	}
}

func TestScopeCovers(t *testing.T) {
	t1, t2 := testUUID(t, 1), testUUID(t, 2)
	w1, w2 := testUUID(t, 3), testUUID(t, 4)
	p1, p2 := testUUID(t, 5), testUUID(t, 6)
	tenant1 := Scope{Kind: ScopeKindTenant, TenantID: t1}
	tenant2 := Scope{Kind: ScopeKindTenant, TenantID: t2}
	ws1 := Scope{Kind: ScopeKindWorkspace, TenantID: t1, WorkspaceID: w1}
	ws2 := Scope{Kind: ScopeKindWorkspace, TenantID: t1, WorkspaceID: w2}
	proj1 := Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w1, ProjectID: p1}
	proj2 := Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w1, ProjectID: p2}
	projWs2 := Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w2, ProjectID: p1}

	cases := []struct {
		name         string
		outer, inner Scope
		want         bool
	}{
		{"tenant covers self", tenant1, tenant1, true},
		{"tenant covers ws", tenant1, ws1, true},
		{"tenant covers project", tenant1, proj1, true},
		{"tenant does not cover other tenant", tenant1, tenant2, false},
		{"ws covers project same ws", ws1, proj1, true},
		{"ws covers self", ws1, ws1, true},
		{"ws does not cover other ws", ws2, ws1, false},
		{"ws does not cover other tenant", ws1, Scope{Kind: ScopeKindTenant, TenantID: t1}, false},
		{"ws does not cover tenant scope", ws1, tenant1, false},
		{"project covers self", proj1, proj1, true},
		{"project does not cover sibling", proj1, proj2, false},
		{"project does not cover ws", proj1, ws1, false},
		{"project requires matching ws", proj1, projWs2, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ScopeCovers(tc.outer, tc.inner); got != tc.want {
				t.Errorf("ScopeCovers(%+v, %+v) = %v, want %v", tc.outer, tc.inner, got, tc.want)
			}
		})
	}
}

func TestValidateAssociationScopes(t *testing.T) {
	t1, t2 := testUUID(t, 1), testUUID(t, 2)
	w1, w2 := testUUID(t, 3), testUUID(t, 4)
	p1, p2 := testUUID(t, 5), testUUID(t, 6)
	plan := Scope{Kind: ScopeKindWorkspace, TenantID: t1, WorkspaceID: w1}
	good := Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w1, ProjectID: p1}
	if err := ValidateAssociationScopes(plan, good); err != nil {
		t.Fatalf("valid association rejected: %v", err)
	}
	otherTenant := Scope{Kind: ScopeKindProject, TenantID: t2, WorkspaceID: w2, ProjectID: p2}
	if err := ValidateAssociationScopes(plan, otherTenant); err == nil || err.Code != CodeNotFound || err.Status != 404 {
		t.Errorf("cross-tenant association = %+v, want 404 NOT_FOUND", err)
	}
	otherProject := Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w1, ProjectID: p2}
	if err := ValidateAssociationScopes(Scope{Kind: ScopeKindProject, TenantID: t1, WorkspaceID: w1, ProjectID: p1}, otherProject); err == nil || err.Code != CodeScopeMismatch || err.Status != 422 {
		t.Errorf("uncovered association = %+v, want 422 SCOPE_MISMATCH", err)
	}
	if err := ValidateAssociationScopes(plan, Scope{Kind: ScopeKindTenant, TenantID: t1}); err == nil || err.Code != CodeScopeMismatch {
		t.Errorf("finer-to-coarser association = %+v, want 422 SCOPE_MISMATCH", err)
	}
	if err := ValidateAssociationScopes(Scope{Kind: "bad"}, good); err == nil || err.Code != CodeScopeMismatch {
		t.Errorf("invalid scope shape = %+v, want 422 SCOPE_MISMATCH", err)
	}
}

func TestDecodeStrict(t *testing.T) {
	type payload struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	var p payload
	if err := DecodeStrict([]byte(`{"name":"n","count":2}`), &p); err != nil {
		t.Fatalf("valid payload rejected: %v", err)
	}
	if p.Name != "n" || p.Count != 2 {
		t.Fatalf("decoded payload = %+v", p)
	}
	if err := DecodeStrict([]byte(`{"name":"n","extra":1}`), &payload{}); err == nil || err.Code != CodeInvalidField || err.Field != "extra" {
		t.Errorf("unknown field = %+v, want 400 INVALID_FIELD field=extra", err)
	}
	if err := DecodeStrict([]byte(`{"name":"n"}{"name":"m"}`), &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("trailing JSON = %+v, want 400 INVALID_FIELD", err)
	}
	if err := DecodeStrict([]byte(`{"count":"two"}`), &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("type mismatch = %+v, want 400 INVALID_FIELD", err)
	}
	if err := DecodeStrict([]byte(`[]`), &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("array body = %+v, want 400 INVALID_FIELD", err)
	}
	if err := DecodeStrict([]byte(`null`), &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("null body = %+v, want 400 INVALID_FIELD", err)
	}
	if err := DecodeStrict([]byte("  \n\t"), &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("empty body = %+v, want 400 INVALID_FIELD", err)
	}
	if err := DecodeStrict([]byte("{\"name\":\"n\"}\n\t "), &payload{}); err != nil {
		t.Errorf("trailing whitespace rejected: %v", err)
	}
	type nestedPayload struct {
		Scope Scope `json:"scope"`
	}
	tenant := testUUID(t, 1)
	if err := DecodeStrict([]byte(`{"scope":{"kind":"tenant","tenant_id":"`+tenant+`","extra":1}}`), &nestedPayload{}); err == nil || err.Code != CodeInvalidField || err.Field != "extra" {
		t.Errorf("nested unknown field = %+v, want 400 INVALID_FIELD field=extra", err)
	}
}

func TestDecodeBodyPaths(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	var p payload
	r := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"name":"direct"}`))
	if err := DecodeBody(r, &p); err != nil || p.Name != "direct" {
		t.Fatalf("direct DecodeBody = %+v, %v", p, err)
	}

	p = payload{}
	r = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"name":"stale","unknown":1}`))
	r = r.WithContext(withBody(r.Context(), []byte(`{"name":"buffered"}`)))
	if err := DecodeBody(r, &p); err != nil || p.Name != "buffered" {
		t.Fatalf("buffered DecodeBody = %+v, %v", p, err)
	}

	r = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"name":"x"}`))
	r = r.WithContext(withBody(r.Context(), []byte("   \n")))
	if err := DecodeBody(r, &payload{}); err == nil || err.Code != CodeInvalidField {
		t.Errorf("empty buffered body = %+v, want 400 INVALID_FIELD", err)
	}

	r = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"unknown":1}`))
	if err := DecodeBody(r, &payload{}); err == nil || err.Code != CodeInvalidField || err.Field != "unknown" {
		t.Errorf("unknown field = %+v, want 400 INVALID_FIELD field=unknown", err)
	}

	large := `{"name":"` + strings.Repeat("a", MaxBodyBytes) + `"}`
	r = httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(large))
	if err := DecodeBody(r, &payload{}); err == nil || err.Code != CodeInvalidField || !strings.Contains(err.Message, "too large") {
		t.Errorf("oversized body = %+v, want 400 INVALID_FIELD too large", err)
	}
}

func TestRouteRegistrationConstraints(t *testing.T) {
	handler := func(http.ResponseWriter, *http.Request) {}
	expectPanic := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s did not panic", name)
			}
		}()
		fn()
	}

	expectPanic("missing directory", func() { Mount(chi.NewRouter(), Deps{}) })
	var unmounted Router
	expectPanic("unmounted router", func() {
		unmounted.RegisterEndpoint(http.MethodGet, "/templates", nil, nil, handler)
	})

	mounted := Mount(chi.NewRouter(), Deps{Directory: NewMemoryDirectory()})
	expectPanic("unknown endpoint", func() {
		mounted.RegisterEndpoint(http.MethodGet, "/not-in-catalog", nil, nil, handler)
	})
	badEndpoint := Endpoint{
		Method:     http.MethodGet,
		Path:       "/requirements/{id}",
		Permission: PermRequirementRead,
		ScopeFrom:  ScopeFromResource,
	}
	expectPanic("metadata mismatch", func() {
		mounted.Register(badEndpoint, func(context.Context, *http.Request, string) (*ResourceMeta, *Error) {
			return nil, ErrNotFound()
		}, nil, handler)
	})
	expectPanic("missing loader", func() {
		mounted.RegisterEndpoint(http.MethodGet, "/requirements/{id}", nil, nil, handler)
	})
	expectPanic("missing body prototype", func() {
		mounted.RegisterEndpoint(http.MethodPost, "/requirements", nil, nil, handler)
	})
}

func TestCursorTenantBinding(t *testing.T) {
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	scopeA := Scope{Kind: ScopeKindTenant, TenantID: tenantA}
	scopeB := Scope{Kind: ScopeKindTenant, TenantID: tenantB}
	base := "http://example.test/api/collab/v1/requirements?scope_kind=tenant&limit=25"

	reqA := httptest.NewRequest(http.MethodGet, base, nil)
	reqA = reqA.WithContext(withScope(reqA.Context(), scopeA))
	cursor := EncodeCursor(reqA, "2026-12-27T10:00:00Z", testUUID(t, 7))

	same := httptest.NewRequest(http.MethodGet, base+"&cursor="+url.QueryEscape(cursor), nil)
	same = same.WithContext(withScope(same.Context(), scopeA))
	if _, err := ParsePage(same); err != nil {
		t.Fatalf("cursor rejected in same tenant context: %v", err)
	}

	otherScope := httptest.NewRequest(http.MethodGet, base+"&cursor="+url.QueryEscape(cursor), nil)
	otherScope = otherScope.WithContext(withScope(otherScope.Context(), scopeB))
	if _, err := ParsePage(otherScope); err == nil || err.Code != CodeInvalidField || err.Field != "cursor" {
		t.Errorf("cursor under switched scope tenant = %+v, want 400 INVALID_FIELD field=cursor", err)
	}

	// Identity tenant is used when no authorized scope is present.
	idReqA := httptest.NewRequest(http.MethodGet, base, nil)
	idReqA = idReqA.WithContext(withIdentity(idReqA.Context(), Identity{TenantID: tenantA, UserID: testUUID(t, 9), ActorType: authz.ActorUser}))
	idCursor := EncodeCursor(idReqA, "2026-12-27T10:00:00Z", testUUID(t, 7))
	otherIdentity := httptest.NewRequest(http.MethodGet, base+"&cursor="+url.QueryEscape(idCursor), nil)
	otherIdentity = otherIdentity.WithContext(withIdentity(otherIdentity.Context(), Identity{TenantID: tenantB, UserID: testUUID(t, 9), ActorType: authz.ActorUser}))
	if _, err := ParsePage(otherIdentity); err == nil || err.Code != CodeInvalidField || err.Field != "cursor" {
		t.Errorf("cursor under switched identity tenant = %+v, want 400 INVALID_FIELD field=cursor", err)
	}
}

func TestParseQueryScope(t *testing.T) {
	tenant := testUUID(t, 1)
	ws := testUUID(t, 2)
	proj := testUUID(t, 3)

	r := httptest.NewRequest(http.MethodGet, "/requirements", nil)
	s, err := ParseQueryScope(r, tenant)
	if err != nil || s.Kind != ScopeKindTenant || s.TenantID != tenant {
		t.Fatalf("default scope = %+v, %v", s, err)
	}

	r = httptest.NewRequest(http.MethodGet, "/requirements?scope_kind=project&workspace_id="+ws+"&project_id="+proj, nil)
	r.Header.Set(HeaderTenantID, tenant)
	s, err = ParseQueryScope(r, testUUID(t, 9))
	if err != nil || s.Kind != ScopeKindProject || s.TenantID != tenant || s.WorkspaceID != ws || s.ProjectID != proj {
		t.Fatalf("header/query scope = %+v, %v", s, err)
	}

	r = httptest.NewRequest(http.MethodGet, "/requirements?tenant_id="+tenant+"&scope_kind=workspace&workspace_id="+ws, nil)
	s, err = ParseQueryScope(r, "")
	if err != nil || s.TenantID != tenant || s.WorkspaceID != ws {
		t.Fatalf("explicit scope = %+v, %v", s, err)
	}

	r = httptest.NewRequest(http.MethodGet, "/requirements?scope_kind=workspace", nil)
	if _, err := ParseQueryScope(r, tenant); err == nil || err.Code != CodeInvalidField || err.Field != "scope.workspace_id" {
		t.Errorf("missing workspace_id = %+v", err)
	}
}

func TestParseIfMatch(t *testing.T) {
	cases := []struct {
		header string
		rev    int64
		wantOK bool
	}{
		{"0", 0, true},
		{"12", 12, true},
		{`"12"`, 12, true},
		{`W/"7"`, 0, false},
		{`W/7`, 0, false},
		{"", 0, false},
		{"-1", 0, false},
		{"abc", 0, false},
		{"1.5", 0, false},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodPatch, "/requirements/x", nil)
		if tc.header != "" {
			r.Header.Set(HeaderIfMatch, tc.header)
		}
		rev, err := ParseIfMatch(r)
		if tc.wantOK {
			if err != nil || rev != tc.rev {
				t.Errorf("If-Match %q = %d, %v; want %d", tc.header, rev, err, tc.rev)
			}
			continue
		}
		if err == nil || err.Code != CodeInvalidField || err.Field != HeaderIfMatch {
			t.Errorf("If-Match %q = %v, want 400 INVALID_FIELD field=If-Match", tc.header, err)
		}
	}
}

func TestParsePage(t *testing.T) {
	base := "http://example.test/api/collab/v1/requirements?scope_kind=project&limit="
	r := httptest.NewRequest(http.MethodGet, "http://example.test/api/collab/v1/requirements?scope_kind=project", nil)
	page, err := ParsePage(r)
	if err != nil || page.Limit != DefaultPageSize || page.Cursor != "" || page.Fingerprint == "" {
		t.Fatalf("default page = %+v, %v", page, err)
	}
	if DefaultPageSize != 50 || MaxPageSize != 500 {
		t.Fatalf("pagination constants default=%d max=%d", DefaultPageSize, MaxPageSize)
	}

	r = httptest.NewRequest(http.MethodGet, base+"500", nil)
	page, err = ParsePage(r)
	if err != nil || page.Limit != 500 {
		t.Fatalf("limit 500 = %+v, %v", page, err)
	}
	for _, raw := range []string{"0", "-1", "501", "abc"} {
		r = httptest.NewRequest(http.MethodGet, base+raw, nil)
		if _, err := ParsePage(r); err == nil || err.Code != CodeInvalidField || err.Field != "limit" {
			t.Errorf("limit %s = %+v, want 400 INVALID_FIELD field=limit", raw, err)
		}
	}
	// limit is excluded from the fingerprint so paging does not break it.
	r500 := httptest.NewRequest(http.MethodGet, base+"500", nil)
	r25 := httptest.NewRequest(http.MethodGet, base+"25", nil)
	if FilterFingerprint(r500) != FilterFingerprint(r25) {
		t.Error("limit must not change the filter fingerprint")
	}

	r = httptest.NewRequest(http.MethodGet, base+"25", nil)
	cursor := EncodeCursor(r, "2026-12-27T10:00:00Z", testUUID(t, 7))
	r = httptest.NewRequest(http.MethodGet, base+"25&cursor="+url.QueryEscape(cursor), nil)
	page, err = ParsePage(r)
	if err != nil || page.Cursor != cursor || page.AfterKey != "2026-12-27T10:00:00Z" || page.AfterID != testUUID(t, 7) {
		t.Fatalf("cursor roundtrip = %+v, %v", page, err)
	}

	rOther := httptest.NewRequest(http.MethodGet, "http://example.test/api/collab/v1/requirements?scope_kind=tenant&limit=25&cursor="+url.QueryEscape(cursor), nil)
	if _, err := ParsePage(rOther); err == nil || err.Code != CodeInvalidField || err.Field != "cursor" {
		t.Errorf("cursor with changed filter = %+v, want 400 INVALID_FIELD field=cursor", err)
	}
	rBad := httptest.NewRequest(http.MethodGet, base+"25&cursor=not-base64!", nil)
	if _, err := ParsePage(rBad); err == nil || err.Code != CodeInvalidField || err.Field != "cursor" {
		t.Errorf("malformed cursor = %+v", err)
	}
}

func TestResponseEnvelopes(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/templates", nil)
	WriteData(w, r, http.StatusCreated, map[string]string{"id": "x"}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content type = %q", ct)
	}
	if w.Header().Get(HeaderTraceID) == "" {
		t.Error("missing X-Trace-ID header")
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("envelope JSON: %v", err)
	}
	if _, ok := env["allowed_actions"].([]any); !ok {
		t.Errorf("allowed_actions must be an array, got %#v", env["allowed_actions"])
	}
	if env["trace_id"] == "" || env["trace_id"] == nil {
		t.Errorf("trace_id missing: %#v", env)
	}
	if d, ok := env["data"].(map[string]any); !ok || d["id"] != "x" {
		t.Errorf("data = %#v", env["data"])
	}

	w = httptest.NewRecorder()
	WriteList(w, r, nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), `"items":[]`) {
		t.Errorf("nil list items must encode as []: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"next_cursor":""`) {
		t.Errorf("list must include next_cursor: %s", w.Body.String())
	}

	w = httptest.NewRecorder()
	WriteError(w, r, ErrScopeMismatch("bad scope"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("error status = %d", w.Code)
	}
	var got Error
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("error JSON: %v", err)
	}
	if got.Code != CodeScopeMismatch || got.Retryable || got.TraceID == "" {
		t.Errorf("error body = %+v", got)
	}
	if !strings.Contains(w.Body.String(), `"code":"SCOPE_MISMATCH"`) || !strings.Contains(w.Body.String(), `"trace_id"`) {
		t.Errorf("unexpected error body: %s", w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"retryable":false`) {
		t.Errorf("non-retryable error body: %s", w.Body.String())
	}
}
