package collabv1

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type templateHarness struct {
	t *testing.T

	router   chi.Router
	rt       *Router
	svc      *TemplateService
	dir      *MemoryDirectory
	policies *MemoryPolicyStore
	idem     *MemoryIdempotencyStore
	audit    *MemoryAuditSink
	store    *MemoryTemplateStore

	tenantA, tenantB       string
	wsA1, wsA2, wsB1       string
	projA1, projA2, projB  string
	adminA, leadA, memberA string
	guestA, adminB         string
	keySeq                 int
}

func newTemplateHarness(t *testing.T) *templateHarness {
	t.Helper()
	h := &templateHarness{
		t:       t,
		tenantA: testUUID(t, 1),
		tenantB: testUUID(t, 2),
		wsA1:    testUUID(t, 10),
		wsA2:    testUUID(t, 11),
		wsB1:    testUUID(t, 12),
		projA1:  testUUID(t, 20),
		projA2:  testUUID(t, 21),
		projB:   testUUID(t, 22),
		adminA:  testUUID(t, 30),
		leadA:   testUUID(t, 31),
		memberA: testUUID(t, 32),
		guestA:  testUUID(t, 33),
		adminB:  testUUID(t, 34),
	}
	h.dir = NewMemoryDirectory()
	h.policies = NewMemoryPolicyStore()
	h.idem = NewMemoryIdempotencyStore()
	h.audit = NewMemoryAuditSink()
	h.store = NewMemoryTemplateStore()

	h.dir.AddTenant(TenantRecord{ID: h.tenantA})
	h.dir.AddTenant(TenantRecord{ID: h.tenantB})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.adminA, Role: "admin"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.leadA, Role: "member"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.memberA, Role: "member"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.guestA, Role: "guest"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: h.adminB, Role: "admin"})
	for _, u := range []string{h.adminA, h.leadA, h.memberA, h.guestA} {
		h.dir.AddUserEpoch(u, 1)
	}
	h.dir.AddUserEpoch(h.adminB, 1)

	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsA1, TenantID: h.tenantA})
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsA2, TenantID: h.tenantA})
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsB1, TenantID: h.tenantB})
	h.dir.AddWorkspaceMember(h.wsA1, h.adminA, "owner")
	h.dir.AddWorkspaceMember(h.wsA1, h.leadA, "member")
	h.dir.AddWorkspaceMember(h.wsA1, h.memberA, "member")
	h.dir.AddWorkspaceMember(h.wsA1, h.guestA, "guest")
	h.dir.AddWorkspaceMember(h.wsA2, h.adminA, "admin")
	h.dir.AddWorkspaceMember(h.wsB1, h.adminB, "owner")

	h.dir.AddProject(ProjectRecord{ID: h.projA1, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.leadA})
	h.dir.AddProject(ProjectRecord{ID: h.projA2, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.leadA})
	h.dir.AddProject(ProjectRecord{ID: h.projB, WorkspaceID: h.wsB1, TenantID: h.tenantB, Visibility: "members", LeadUserID: h.adminB})
	for _, p := range []string{h.projA1, h.projA2} {
		for _, u := range []string{h.adminA, h.leadA, h.memberA, h.guestA} {
			h.dir.AddProjectMember(p, u)
		}
	}
	h.dir.AddProjectMember(h.projB, h.adminB)

	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:   h.dir,
		Policies:    h.policies,
		Idempotency: h.idem,
		Audit:       h.audit,
	})
	h.svc = RegisterTemplateRoutes(h.rt, h.store)
	base := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	tick := 0
	h.svc.Now = func() time.Time {
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	return h
}

func (h *templateHarness) scope(kind ScopeKind, tenant, workspace, project string) Scope {
	return Scope{Kind: kind, TenantID: tenant, WorkspaceID: workspace, ProjectID: project}
}

func (h *templateHarness) tenantScope() Scope {
	return Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
}
func (h *templateHarness) ws1Scope() Scope {
	return h.scope(ScopeKindWorkspace, h.tenantA, h.wsA1, "")
}
func (h *templateHarness) ws2Scope() Scope {
	return h.scope(ScopeKindWorkspace, h.tenantA, h.wsA2, "")
}
func (h *templateHarness) proj1Scope() Scope {
	return h.scope(ScopeKindProject, h.tenantA, h.wsA1, h.projA1)
}
func (h *templateHarness) proj2Scope() Scope {
	return h.scope(ScopeKindProject, h.tenantA, h.wsA1, h.projA2)
}

func (h *templateHarness) scopeQuery(scope Scope) string {
	q := fmt.Sprintf("scope_kind=%s&tenant_id=%s", scope.Kind, scope.TenantID)
	if scope.WorkspaceID != "" {
		q += "&workspace_id=" + scope.WorkspaceID
	}
	if scope.ProjectID != "" {
		q += "&project_id=" + scope.ProjectID
	}
	return q
}

func (h *templateHarness) nextKey(prefix string) string {
	h.keySeq++
	return fmt.Sprintf("%s-%d", prefix, h.keySeq)
}

func (h *templateHarness) do(method, path, userID, body string, headers map[string]string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	req = req.WithContext(middleware.WithPrincipal(req.Context(), *humanP(userID)))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func (h *templateHarness) createBody(scope Scope, typ, name string, cfg TemplateConfig) string {
	return jsonBody(map[string]any{
		"scope":       scope,
		"type":        typ,
		"name":        name,
		"fields":      cfg.Fields,
		"states":      cfg.States,
		"edges":       cfg.Edges,
		"gates":       cfg.Gates,
		"acceptances": cfg.Acceptances,
	})
}

func templateData(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("response data is not an object: %#v", body)
	}
	return data
}

func templateActions(t *testing.T, body map[string]any) []string {
	t.Helper()
	raw, ok := body["allowed_actions"].([]any)
	if !ok {
		t.Fatalf("allowed_actions is not an array: %#v", body["allowed_actions"])
	}
	out := make([]string, len(raw))
	for i, v := range raw {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("allowed_actions[%d] is not a string: %#v", i, v)
		}
		out[i] = s
	}
	return out
}

func (h *templateHarness) createViaHTTP(t *testing.T, user string, scope Scope, typ, name string, cfg TemplateConfig) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/templates", user,
		h.createBody(scope, typ, name, cfg),
		map[string]string{HeaderIdempotencyKey: h.nextKey("create")})
	body := decodeSuccess(t, rec, http.StatusCreated)
	return templateData(t, body)
}

func (h *templateHarness) activateViaHTTP(t *testing.T, user, id string, rev int64) map[string]any {
	t.Helper()
	rec := h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", user, "",
		map[string]string{
			HeaderIdempotencyKey: h.nextKey("activate"),
			HeaderIfMatch:        fmt.Sprint(rev),
		})
	body := decodeSuccess(t, rec, http.StatusOK)
	return templateData(t, body)
}

func (h *templateHarness) archiveViaHTTP(t *testing.T, user, id string, rev int64) map[string]any {
	t.Helper()
	rec := h.do(http.MethodDelete, APIPrefix+"/templates/"+id, user, "",
		map[string]string{
			HeaderIdempotencyKey: h.nextKey("archive"),
			HeaderIfMatch:        fmt.Sprint(rev),
		})
	body := decodeSuccess(t, rec, http.StatusOK)
	return templateData(t, body)
}

func (h *templateHarness) createActiveViaHTTP(t *testing.T, user string, scope Scope, typ, name string) map[string]any {
	t.Helper()
	created := h.createViaHTTP(t, user, scope, typ, name, validTemplateConfig(t))
	id, _ := created["id"].(string)
	rev, _ := created["rev"].(float64)
	active := h.activateViaHTTP(t, user, id, int64(rev))
	if active["state"] != TemplateVersionActive {
		t.Fatalf("activated template state = %v", active["state"])
	}
	return active
}

func (h *templateHarness) list(t *testing.T, user string, scope Scope, extra string) map[string]any {
	t.Helper()
	path := APIPrefix + "/templates?" + h.scopeQuery(scope)
	if extra != "" {
		path += "&" + extra
	}
	rec := h.do(http.MethodGet, path, user, "", nil)
	return decodeSuccess(t, rec, http.StatusOK)
}

func TestTemplateHTTPValidationAndLifecycle(t *testing.T) {
	h := newTemplateHarness(t)
	cfg := validTemplateConfig(t)
	requestBody := h.createBody(h.proj1Scope(), "requirement", "Default requirement workflow", cfg)
	key := "create-primary"

	// Create draft version.
	rec := h.do(http.MethodPost, APIPrefix+"/templates", h.adminA, requestBody,
		map[string]string{HeaderIdempotencyKey: key})
	body := decodeSuccess(t, rec, http.StatusCreated)
	if got := templateActions(t, body); strings.Join(got, ",") != "update,activate,archive" {
		t.Errorf("draft allowed_actions = %v", got)
	}
	created := templateData(t, body)
	id, _ := created["id"].(string)
	if !ValidUUID(id) {
		t.Fatalf("created id %q is not a UUID", id)
	}
	if created["type"] != "requirement" || created["name"] != "Default requirement workflow" {
		t.Errorf("created identity = %#v", created)
	}
	if created["version"] != float64(1) || created["state"] != TemplateVersionDraft || created["rev"] != float64(1) {
		t.Errorf("created version/state/rev = %#v", created)
	}
	if created["created_by"] != h.adminA || created["updated_by"] != h.adminA {
		t.Errorf("creator metadata = %#v", created)
	}
	if _, err := time.Parse(RFC3339, created["created_at"].(string)); err != nil {
		t.Errorf("created_at = %v: %v", created["created_at"], err)
	}
	if _, err := time.Parse(RFC3339, created["updated_at"].(string)); err != nil {
		t.Errorf("updated_at = %v: %v", created["updated_at"], err)
	}
	for _, field := range []string{"fields", "states", "edges", "gates", "acceptances"} {
		if _, ok := created[field].([]any); !ok {
			t.Errorf("%s is not an array in response: %#v", field, created[field])
		}
	}

	// Same key and identical body replays the stored response without a second write.
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminA, requestBody,
		map[string]string{HeaderIdempotencyKey: key})
	replayed := decodeSuccess(t, rec, http.StatusCreated)
	if rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("replay header = %q, want true", rec.Header().Get(HeaderReplayed))
	}
	if templateData(t, replayed)["id"] != id {
		t.Errorf("replay id = %v, want %s", templateData(t, replayed)["id"], id)
	}
	if n := len(h.store.records); n != 1 {
		t.Errorf("store records after replay = %d, want 1", n)
	}

	// Same key with a different body is rejected.
	otherBody := h.createBody(h.proj1Scope(), "requirement", "Different name", cfg)
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminA, otherBody,
		map[string]string{HeaderIdempotencyKey: key})
	assertError(t, rec, http.StatusConflict, CodeKeyReused)

	// Missing Idempotency-Key on a write is rejected.
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminA, otherBody, nil)
	recBody := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if recBody.Field != HeaderIdempotencyKey {
		t.Errorf("missing key field = %q", recBody.Field)
	}

	// Invalid configuration is rejected with an addressed field and not persisted.
	badCfg := validTemplateConfig(t)
	badCfg.Edges[0].From = "missing_state"
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminA,
		h.createBody(h.proj1Scope(), "requirement", "Invalid", badCfg),
		map[string]string{HeaderIdempotencyKey: h.nextKey("invalid")})
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "edges[0].from" {
		t.Errorf("invalid config field = %q, want edges[0].from", e.Field)
	}
	if n := len(h.store.records); n != 1 {
		t.Errorf("invalid create persisted a row: records = %d", n)
	}

	// Read access: guest can read in-project template but receives no write
	// actions because effective permission is empty; foreign tenant sees 404.
	rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.guestA, "", nil)
	guestBody := decodeSuccess(t, rec, http.StatusOK)
	if got := templateActions(t, guestBody); len(got) != 0 {
		t.Errorf("GET draft guest allowed_actions = %v, want empty", got)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/templates/"+testUUID(t, 998), h.adminA, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Draft PATCH requires If-Match and template.update permission.
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"No precondition"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch")})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.memberA, `{"name":"Member edit"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Strict","bogus":true}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Partial PATCH revalidates the full merged configuration.
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"gates":[]}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "acceptances[0].return_to" {
		t.Errorf("merged validation field = %q, want acceptances[0].return_to", e.Field)
	}

	// Admin PATCH succeeds and increments rev.
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Updated requirement"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
	patched := templateData(t, decodeSuccess(t, rec, http.StatusOK))
	if patched["name"] != "Updated requirement" || patched["rev"] != float64(2) || patched["state"] != TemplateVersionDraft {
		t.Errorf("patched = %#v", patched)
	}
	// Stale If-Match is a rev conflict.
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Stale"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusConflict, CodeRevConflict)

	// Project lead is a scope admin for the project scope and may edit drafts.
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.leadA, `{"name":"Lead updated"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "2"})
	leadPatched := templateData(t, decodeSuccess(t, rec, http.StatusOK))
	if leadPatched["rev"] != float64(3) || leadPatched["updated_by"] != h.leadA {
		t.Errorf("lead patched = %#v", leadPatched)
	}

	// Activation requires template.update; members are denied.
	rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.memberA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "3"})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	// Non-empty unknown body is rejected on activation.
	rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, `{"force":true}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "3"})
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)

	// Activate draft -> active.
	rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "3"})
	body = decodeSuccess(t, rec, http.StatusOK)
	activated := templateData(t, body)
	if activated["state"] != TemplateVersionActive || activated["rev"] != float64(4) {
		t.Errorf("activated = %#v", activated)
	}
	if got := strings.Join(templateActions(t, body), ","); got != "archive" {
		t.Errorf("active allowed_actions = [%s], want [archive]", got)
	}

	// Active versions are immutable: activation again, PATCH, and DELETE fail.
	rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "4"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, `state "active"`) {
		t.Errorf("re-activate message = %q", e.Message)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Too late"}`,
		map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "4"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "cannot be modified") {
		t.Errorf("active patch message = %q", e.Message)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.adminA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "4"})
	e = assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
	if !strings.Contains(e.Message, "cannot be archived") {
		t.Errorf("active archive message = %q", e.Message)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
	readActive := decodeSuccess(t, rec, http.StatusOK)
	if readActive["data"].(map[string]any)["state"] != TemplateVersionActive {
		t.Errorf("active state changed after rejected writes: %#v", readActive["data"])
	}

	// Second draft version gets version 2 and can be archived.
	second := h.createViaHTTP(t, h.adminA, h.proj1Scope(), "requirement", "Second draft", validTemplateConfig(t))
	if second["version"] != float64(2) || second["state"] != TemplateVersionDraft {
		t.Fatalf("second version = %#v", second)
	}
	secondID := second["id"].(string)
	rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+secondID, h.memberA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+secondID, h.adminA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
	body = decodeSuccess(t, rec, http.StatusOK)
	archived := templateData(t, body)
	if archived["state"] != TemplateVersionArchived || archived["rev"] != float64(2) {
		t.Errorf("archived = %#v", archived)
	}
	if got := templateActions(t, body); len(got) != 0 {
		t.Errorf("archived allowed_actions = %v, want empty", got)
	}
	rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+secondID, h.adminA, "",
		map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "2"})
	assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)

	// Successful handler writes left one audit record per action; failed writes
	// and authorization denials are not recorded as successful config writes.
	byAction := map[string][]AuditRecord{}
	for _, rec := range h.audit.Records() {
		if rec.Result == "success" && strings.HasPrefix(rec.Action, "template.") {
			byAction[rec.Action] = append(byAction[rec.Action], rec)
		}
	}
	for action, want := range map[string]int{
		"template.create":   2,
		"template.update":   2,
		"template.activate": 1,
		"template.archive":  1,
	} {
		if got := len(byAction[action]); got != want {
			t.Errorf("successful audit %s count = %d, want %d", action, got, want)
		}
	}
	var activateAudit AuditRecord
	for _, rec := range byAction["template.activate"] {
		if rec.TargetID == id {
			activateAudit = rec
		}
	}
	if activateAudit.TargetType != "template" || activateAudit.Category != AuditCategoryCollab ||
		activateAudit.TenantID != h.tenantA || activateAudit.WorkspaceID != h.wsA1 || activateAudit.ProjectID != h.projA1 {
		t.Errorf("activate audit target/scope = %+v", activateAudit)
	}
	if activateAudit.Metadata["from_state"] != TemplateVersionDraft ||
		activateAudit.Metadata["to_state"] != TemplateVersionActive ||
		activateAudit.Metadata["state"] != TemplateVersionActive ||
		activateAudit.Metadata["type"] != "requirement" ||
		fmt.Sprint(activateAudit.Metadata["version"]) != "1" ||
		fmt.Sprint(activateAudit.Metadata["rev"]) != "4" {
		t.Errorf("activate audit metadata = %#v", activateAudit.Metadata)
	}
	for _, rec := range byAction["template.archive"] {
		if rec.TargetID != secondID {
			continue
		}
		if rec.Metadata["from_state"] != TemplateVersionDraft || rec.Metadata["to_state"] != TemplateVersionArchived ||
			rec.Metadata["state"] != TemplateVersionArchived {
			t.Errorf("archive audit metadata = %#v", rec.Metadata)
		}
	}
}

func TestTemplateHTTPInheritanceListsAndAuthorization(t *testing.T) {
	h := newTemplateHarness(t)
	ctx := h.tenantScope()
	proj1 := h.proj1Scope()
	proj2 := h.proj2Scope()
	ws1 := h.ws1Scope()

	// Tenant templates: requirement v1/v2 active, bug active, feature active,
	// epic draft (must not resolve).
	h.createActiveViaHTTP(t, h.adminA, ctx, "requirement", "Tenant requirement v1")
	tenantReq2 := h.createActiveViaHTTP(t, h.adminA, ctx, "requirement", "Tenant requirement v2")
	h.createActiveViaHTTP(t, h.adminA, ctx, "bug", "Tenant bug v1")
	h.createActiveViaHTTP(t, h.adminA, ctx, "feature", "Tenant feature v1")
	epicDraft := h.createViaHTTP(t, h.adminA, ctx, "epic", "Tenant epic draft", validTemplateConfig(t))
	if epicDraft["state"] != TemplateVersionDraft {
		t.Fatalf("epic draft state = %v", epicDraft["state"])
	}

	// Workspace templates: ws1 and ws2 overrides stay isolated.
	ws1Req := h.createActiveViaHTTP(t, h.adminA, ws1, "requirement", "Workspace1 requirement v1")
	ws2Req := h.createActiveViaHTTP(t, h.adminA, h.ws2Scope(), "requirement", "Workspace2 requirement v1")

	// Project1 override (leadA is project lead) plus a draft version that must
	// not affect resolution and an archived bug template that must not resolve.
	proj1Req := h.createActiveViaHTTP(t, h.leadA, proj1, "requirement", "Project1 requirement v1")
	proj1Draft := h.createViaHTTP(t, h.leadA, proj1, "requirement", "Project1 requirement v2 draft", validTemplateConfig(t))
	if proj1Draft["version"] != float64(2) || proj1Draft["state"] != TemplateVersionDraft {
		t.Fatalf("project1 draft = %#v", proj1Draft)
	}
	proj1Bug := h.createViaHTTP(t, h.leadA, proj1, "bug", "Project1 archived bug", validTemplateConfig(t))
	h.archiveViaHTTP(t, h.leadA, proj1Bug["id"].(string), 1)

	// Project1 effective: own requirement override, inherited tenant bug, and
	// shadowed wider scopes nearest-first; drafts and archived versions excluded.
	body := h.list(t, h.guestA, proj1, "")
	if body["next_cursor"] != "" {
		t.Errorf("project1 next_cursor = %v, want empty", body["next_cursor"])
	}
	items := body["items"].([]any)
	if len(items) != 3 {
		t.Fatalf("project1 effective items = %d, want 3 (bug, feature, requirement): %#v", len(items), items)
	}
	bugEff := items[0].(map[string]any)
	featureEff := items[1].(map[string]any)
	reqEff := items[2].(map[string]any)
	if bugEff["type"] != "bug" || featureEff["type"] != "feature" || reqEff["type"] != "requirement" {
		t.Errorf("effective order = %v, %v, %v", bugEff["type"], featureEff["type"], reqEff["type"])
	}
	if bugEff["inherited"] != true || bugEff["type"] != "bug" || len(bugEff["shadowed"].([]any)) != 0 {
		t.Errorf("project1 bug effective = %#v", bugEff)
	}
	if featureEff["inherited"] != true || len(featureEff["shadowed"].([]any)) != 0 {
		t.Errorf("project1 feature effective = %#v", featureEff)
	}
	if reqEff["id"] != proj1Req["id"] || reqEff["version"] != float64(1) || reqEff["inherited"] != false {
		t.Errorf("project1 requirement effective = %#v", reqEff)
	}
	sourceScope := reqEff["source_scope"].(map[string]any)
	if sourceScope["kind"] != "project" || sourceScope["project_id"] != h.projA1 {
		t.Errorf("project1 source_scope = %#v", sourceScope)
	}
	shadowed := reqEff["shadowed"].([]any)
	if len(shadowed) != 2 {
		t.Fatalf("project1 shadowed = %#v, want 2 entries", shadowed)
	}
	shadowWS := shadowed[0].(map[string]any)
	shadowTenant := shadowed[1].(map[string]any)
	if shadowWS["scope"].(map[string]any)["kind"] != "workspace" || shadowWS["version"] != float64(1) || shadowWS["template_id"] != ws1Req["id"] {
		t.Errorf("project1 first shadowed = %#v", shadowWS)
	}
	if shadowTenant["scope"].(map[string]any)["kind"] != "tenant" || shadowTenant["version"] != float64(2) || shadowTenant["template_id"] != tenantReq2["id"] {
		t.Errorf("project1 second shadowed = %#v", shadowTenant)
	}

	// Sibling project2 inherits workspace1 override and shadows tenant v2.
	body = h.list(t, h.guestA, proj2, "")
	items2 := body["items"].([]any)
	if len(items2) != 3 {
		t.Fatalf("project2 effective items = %d, want 3", len(items2))
	}
	reqEff2 := items2[2].(map[string]any)
	if reqEff2["id"] != ws1Req["id"] || reqEff2["inherited"] != true || reqEff2["source_scope"].(map[string]any)["kind"] != "workspace" {
		t.Errorf("project2 requirement effective = %#v", reqEff2)
	}
	shadowed2 := reqEff2["shadowed"].([]any)
	if len(shadowed2) != 1 || shadowed2[0].(map[string]any)["scope"].(map[string]any)["kind"] != "tenant" || shadowed2[0].(map[string]any)["version"] != float64(2) {
		t.Errorf("project2 shadowed = %#v", shadowed2)
	}

	// Workspace1 scope resolves workspace1 -> tenant, ignoring child projects.
	body = h.list(t, h.memberA, ws1, "")
	itemsWS := body["items"].([]any)
	if len(itemsWS) != 3 {
		t.Fatalf("workspace1 effective items = %d, want 3", len(itemsWS))
	}
	wsReqEff := itemsWS[2].(map[string]any)
	if wsReqEff["id"] != ws1Req["id"] || wsReqEff["inherited"] != false || wsReqEff["source_scope"].(map[string]any)["kind"] != "workspace" {
		t.Errorf("workspace1 requirement effective = %#v", wsReqEff)
	}
	if len(wsReqEff["shadowed"].([]any)) != 1 || wsReqEff["shadowed"].([]any)[0].(map[string]any)["version"] != float64(2) {
		t.Errorf("workspace1 shadowed = %#v", wsReqEff["shadowed"])
	}

	// Workspace2 resolves its own override, never workspace1 or project1.
	body = h.list(t, h.adminA, h.ws2Scope(), "")
	ws2Items := body["items"].([]any)
	ws2ReqEff := ws2Items[2].(map[string]any)
	if ws2ReqEff["id"] != ws2Req["id"] || ws2ReqEff["inherited"] != false {
		t.Errorf("workspace2 requirement effective = %#v", ws2ReqEff)
	}

	// Tenant scope resolves only tenant active versions; v2 wins over v1 and the
	// epic draft is absent.
	body = h.list(t, h.memberA, ctx, "")
	tenantItems := body["items"].([]any)
	if len(tenantItems) != 3 {
		t.Fatalf("tenant effective items = %d, want 3", len(tenantItems))
	}
	tenantReqEff := tenantItems[2].(map[string]any)
	if tenantReqEff["id"] != tenantReq2["id"] || tenantReqEff["version"] != float64(2) || tenantReqEff["inherited"] != false || len(tenantReqEff["shadowed"].([]any)) != 0 {
		t.Errorf("tenant requirement effective = %#v", tenantReqEff)
	}

	// Type filter and versions view for one exact scope.
	body = h.list(t, h.memberA, proj1, "type=bug")
	if items := body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["type"] != "bug" || items[0].(map[string]any)["inherited"] != true {
		t.Errorf("project1 effective bug filter = %#v", body["items"])
	}
	body = h.list(t, h.memberA, proj1, "view=versions&type=requirement")
	versions := body["items"].([]any)
	if len(versions) != 2 {
		t.Fatalf("project1 requirement versions = %d, want 2", len(versions))
	}
	if versions[0].(map[string]any)["version"] != float64(2) || versions[0].(map[string]any)["state"] != TemplateVersionDraft {
		t.Errorf("versions[0] = %#v", versions[0])
	}
	if versions[1].(map[string]any)["version"] != float64(1) || versions[1].(map[string]any)["state"] != TemplateVersionActive {
		t.Errorf("versions[1] = %#v", versions[1])
	}
	body = h.list(t, h.memberA, proj1, "view=versions&type=requirement&state=draft")
	if versions := body["items"].([]any); len(versions) != 1 || versions[0].(map[string]any)["version"] != float64(2) {
		t.Errorf("draft version filter = %#v", body["items"])
	}
	body = h.list(t, h.memberA, proj1, "view=versions&type=requirement&state=active")
	if versions := body["items"].([]any); len(versions) != 1 || versions[0].(map[string]any)["version"] != float64(1) {
		t.Errorf("active version filter = %#v", body["items"])
	}
	body = h.list(t, h.memberA, proj1, "view=versions&type=bug")
	if versions := body["items"].([]any); len(versions) != 1 || versions[0].(map[string]any)["state"] != TemplateVersionArchived {
		t.Errorf("archived version list = %#v", body["items"])
	}

	// Pagination over effective and version views; cursors are filter-bound.
	pagePath := APIPrefix + "/templates?" + h.scopeQuery(proj1) + "&limit=2"
	rec := h.do(http.MethodGet, pagePath, h.memberA, "", nil)
	page1 := decodeSuccess(t, rec, http.StatusOK)
	page1Items := page1["items"].([]any)
	if len(page1Items) != 2 || page1Items[0].(map[string]any)["type"] != "bug" || page1Items[1].(map[string]any)["type"] != "feature" {
		t.Fatalf("page1 effective = %#v", page1)
	}
	cursor, _ := page1["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("page1 next_cursor is empty")
	}
	rec = h.do(http.MethodGet, pagePath+"&cursor="+url.QueryEscape(cursor), h.memberA, "", nil)
	page2 := decodeSuccess(t, rec, http.StatusOK)
	page2Items := page2["items"].([]any)
	if len(page2Items) != 1 || page2Items[0].(map[string]any)["type"] != "requirement" || page2["next_cursor"] != "" {
		t.Fatalf("page2 effective = %#v", page2)
	}
	// Cursor reused with a changed filter or scope is rejected.
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(proj1)+"&type=requirement&limit=2&cursor="+url.QueryEscape(cursor), h.memberA, "", nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Errorf("changed filter cursor field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(proj2)+"&limit=2&cursor="+url.QueryEscape(cursor), h.memberA, "", nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Errorf("changed scope cursor field = %q", e.Field)
	}
	vpath := APIPrefix + "/templates?" + h.scopeQuery(proj1) + "&view=versions&type=requirement&limit=1"
	rec = h.do(http.MethodGet, vpath, h.memberA, "", nil)
	vpage1 := decodeSuccess(t, rec, http.StatusOK)
	if vpage1["items"].([]any)[0].(map[string]any)["version"] != float64(2) || vpage1["next_cursor"] == "" {
		t.Fatalf("versions page1 = %#v", vpage1)
	}
	vcursor := vpage1["next_cursor"].(string)
	rec = h.do(http.MethodGet, vpath+"&cursor="+url.QueryEscape(vcursor), h.memberA, "", nil)
	vpage2 := decodeSuccess(t, rec, http.StatusOK)
	if len(vpage2["items"].([]any)) != 1 || vpage2["items"].([]any)[0].(map[string]any)["version"] != float64(1) || vpage2["next_cursor"] != "" {
		t.Fatalf("versions page2 = %#v", vpage2)
	}

	// Query validation failures.
	for _, tc := range []struct {
		name  string
		query string
		field string
	}{
		{"effective view rejects state filter", "view=effective&state=active", "state"},
		{"unknown view", "view=bogus", "view"},
		{"invalid type slug", "type=Bad!", "type"},
		{"unknown version state", "view=versions&state=pending", "state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(proj1)+"&"+tc.query, h.memberA, "", nil)
			e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
			if e.Field != tc.field {
				t.Errorf("field = %q, want %q", e.Field, tc.field)
			}
		})
	}

	// Unauthorized or foreign overrides are rejected without persisting.
	before, _ := h.store.List(h.t.Context(), h.tenantA, nil, "", nil)
	createCfg := validTemplateConfig(t)
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.memberA,
		h.createBody(proj1, "requirement", "Member override", createCfg),
		map[string]string{HeaderIdempotencyKey: h.nextKey("denied")})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.leadA,
		h.createBody(ctx, "requirement", "Lead tenant override", createCfg),
		map[string]string{HeaderIdempotencyKey: h.nextKey("denied")})
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminB,
		h.createBody(proj1, "requirement", "Foreign override", createCfg),
		map[string]string{HeaderIdempotencyKey: h.nextKey("denied")})
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	after, _ := h.store.List(h.t.Context(), h.tenantA, nil, "", nil)
	if len(after) != len(before) {
		t.Fatalf("rejected override changed record count: before=%d after=%d", len(before), len(after))
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(proj1), h.adminB, "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Authorized leadA override on project2 is confined to project2.
	proj2Override := h.createActiveViaHTTP(t, h.leadA, proj2, "requirement", "Project2 requirement v1")
	body = h.list(t, h.guestA, proj2, "type=requirement")
	proj2ReqEff := body["items"].([]any)[0].(map[string]any)
	if proj2ReqEff["id"] != proj2Override["id"] || proj2ReqEff["inherited"] != false || len(proj2ReqEff["shadowed"].([]any)) != 2 {
		t.Errorf("project2 override effective = %#v", proj2ReqEff)
	}
	// Project1 remains unaffected by project2's override.
	body = h.list(t, h.guestA, proj1, "type=requirement")
	if body["items"].([]any)[0].(map[string]any)["id"] != proj1Req["id"] {
		t.Errorf("project1 changed after sibling override: %#v", body["items"])
	}
	// Project2 version list sees only its own exact-scope versions.
	body = h.list(t, h.guestA, proj2, "view=versions&type=requirement")
	proj2Versions := body["items"].([]any)
	if len(proj2Versions) != 1 || proj2Versions[0].(map[string]any)["id"] != proj2Override["id"] {
		t.Errorf("project2 versions = %#v", proj2Versions)
	}
}

func TestTemplateHTTPAllowedActionsAndPermissionSeparation(t *testing.T) {
	policySeq := 700
	addPolicy := func(t *testing.T, h *templateHarness, scope Scope, action Permission, user string, effect Effect) {
		t.Helper()
		policySeq++
		h.policies.Add(Policy{
			ID:          testUUID(t, policySeq),
			TenantID:    h.tenantA,
			Scope:       scope,
			Action:      action,
			SubjectKind: SubjectUser,
			SubjectID:   user,
			Effect:      effect,
		})
	}
	expectActions := func(t *testing.T, body map[string]any, want string) {
		t.Helper()
		if got := strings.Join(templateActions(t, body), ","); got != want {
			t.Errorf("allowed_actions = [%s], want [%s]", got, want)
		}
	}
	assertUnchanged := func(t *testing.T, h *templateHarness, id string, wantState string, wantRev int64) {
		t.Helper()
		rec, err := h.store.GetByID(t.Context(), id)
		if err != nil {
			t.Fatalf("reload template: %v", err)
		}
		if rec.State != wantState || rec.Rev != wantRev {
			t.Errorf("stored template changed: state=%s rev=%d, want state=%s rev=%d", rec.State, rec.Rev, wantState, wantRev)
		}
	}

	t.Run("read-only member and guest receive empty actions for every state", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		draft := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Draft", validTemplateConfig(t))
		active := h.createActiveViaHTTP(t, h.adminA, proj1, "requirement", "Active")
		archived := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Archived", validTemplateConfig(t))
		h.archiveViaHTTP(t, h.adminA, archived["id"].(string), 1)
		for _, caller := range []struct {
			name string
			id   string
		}{{"member", h.memberA}, {"guest", h.guestA}} {
			for _, tc := range []struct {
				state string
				id    string
			}{
				{TemplateVersionDraft, draft["id"].(string)},
				{TemplateVersionActive, active["id"].(string)},
				{TemplateVersionArchived, archived["id"].(string)},
			} {
				rec := h.do(http.MethodGet, APIPrefix+"/templates/"+tc.id, caller.id, "", nil)
				body := decodeSuccess(t, rec, http.StatusOK)
				if got := templateData(t, body)["state"]; got != tc.state {
					t.Errorf("%s read %s state = %v", caller.name, tc.state, got)
				}
				expectActions(t, body, "")
			}
		}
	})

	t.Run("create-only caller receives empty actions", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		addPolicy(t, h, proj1, PermTemplateCreate, h.memberA, EffectAllow)
		rec := h.do(http.MethodPost, APIPrefix+"/templates", h.memberA,
			h.createBody(proj1, "requirement", "Member created", validTemplateConfig(t)),
			map[string]string{HeaderIdempotencyKey: h.nextKey("create")})
		body := decodeSuccess(t, rec, http.StatusCreated)
		expectActions(t, body, "")
		id := templateData(t, body)["id"].(string)

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.memberA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")

		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.memberA, `{"name":"No update"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertUnchanged(t, h, id, TemplateVersionDraft, 1)
	})

	t.Run("update grant yields update and activate only", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		addPolicy(t, h, proj1, PermTemplateUpdate, h.memberA, EffectAllow)
		draft := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Draft", validTemplateConfig(t))
		id := draft["id"].(string)

		rec := h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.memberA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "update,activate")

		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.memberA, `{"name":"Member updated"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "update,activate")
		assertUnchanged(t, h, id, TemplateVersionDraft, 2)

		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "2"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
		assertUnchanged(t, h, id, TemplateVersionActive, 3)

		other := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Cannot archive", validTemplateConfig(t))
		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+other["id"].(string), h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertUnchanged(t, h, other["id"].(string), TemplateVersionDraft, 1)
	})

	t.Run("archive grant yields archive only and blocks update and activate", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		addPolicy(t, h, proj1, PermTemplateArchive, h.memberA, EffectAllow)
		draft := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Draft", validTemplateConfig(t))
		id := draft["id"].(string)

		rec := h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.memberA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "archive")

		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.memberA, `{"name":"No update"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertUnchanged(t, h, id, TemplateVersionDraft, 1)

		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
		assertUnchanged(t, h, id, TemplateVersionArchived, 2)

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.memberA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
	})

	t.Run("full manager sees all draft actions and none after lifecycle", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		rec := h.do(http.MethodPost, APIPrefix+"/templates", h.adminA,
			h.createBody(proj1, "requirement", "Admin draft", validTemplateConfig(t)),
			map[string]string{HeaderIdempotencyKey: h.nextKey("create")})
		body := decodeSuccess(t, rec, http.StatusCreated)
		expectActions(t, body, "update,activate,archive")
		id := templateData(t, body)["id"].(string)

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "update,activate,archive")

		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Admin updated"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "update,activate,archive")

		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "2"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "archive")

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "archive")

		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-active"), HeaderIfMatch: "3"})
		archivedBody := decodeSuccess(t, rec, http.StatusOK)
		expectActions(t, archivedBody, "")
		if state := templateData(t, archivedBody)["state"]; state != TemplateVersionArchived {
			t.Errorf("active archive state = %v", state)
		}

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
	})

	t.Run("explicit archive deny wins over admin default and leaves record unchanged", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		addPolicy(t, h, h.tenantScope(), PermTemplateArchive, h.adminA, EffectDeny)
		rec := h.do(http.MethodPost, APIPrefix+"/templates", h.adminA,
			h.createBody(proj1, "requirement", "Denied archive", validTemplateConfig(t)),
			map[string]string{HeaderIdempotencyKey: h.nextKey("create")})
		body := decodeSuccess(t, rec, http.StatusCreated)
		expectActions(t, body, "update,activate")
		id := templateData(t, body)["id"].(string)

		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "update,activate")

		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertUnchanged(t, h, id, TemplateVersionDraft, 1)
		if n := len(h.store.records); n != 1 {
			t.Errorf("store records after denied archive = %d, want 1", n)
		}
	})

	t.Run("explicit update deny blocks update and activate while archive remains allowed", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		addPolicy(t, h, h.tenantScope(), PermTemplateUpdate, h.adminA, EffectDeny)
		rec := h.do(http.MethodPost, APIPrefix+"/templates", h.adminA,
			h.createBody(proj1, "requirement", "Denied update", validTemplateConfig(t)),
			map[string]string{HeaderIdempotencyKey: h.nextKey("create")})
		body := decodeSuccess(t, rec, http.StatusCreated)
		expectActions(t, body, "archive")
		id := templateData(t, body)["id"].(string)

		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Blocked"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertUnchanged(t, h, id, TemplateVersionDraft, 1)

		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive"), HeaderIfMatch: "1"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
		assertUnchanged(t, h, id, TemplateVersionArchived, 2)
	})
}

func TestTemplateHTTPActiveArchivePermissionsFallbackAndErrors(t *testing.T) {
	expectActions := func(t *testing.T, body map[string]any, want string) {
		t.Helper()
		if got := strings.Join(templateActions(t, body), ","); got != want {
			t.Errorf("allowed_actions = [%s], want [%s]", got, want)
		}
	}
	assertState := func(t *testing.T, h *templateHarness, id, wantState string, wantRev int64) {
		t.Helper()
		rec, err := h.store.GetByID(t.Context(), id)
		if err != nil {
			t.Fatalf("reload template: %v", err)
		}
		if rec.State != wantState || rec.Rev != wantRev {
			t.Errorf("stored template = state %s rev %d, want state %s rev %d", rec.State, rec.Rev, wantState, wantRev)
		}
	}
	policySeq := 760
	addPolicy := func(t *testing.T, h *templateHarness, scope Scope, action Permission, user string, effect Effect) {
		t.Helper()
		policySeq++
		h.policies.Add(Policy{
			ID:          testUUID(t, policySeq),
			TenantID:    h.tenantA,
			Scope:       scope,
			Action:      action,
			SubjectKind: SubjectUser,
			SubjectID:   user,
			Effect:      effect,
		})
	}

	t.Run("active archive lifecycle audit replay and wrong-state errors", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		draft := h.createViaHTTP(t, h.adminA, proj1, "requirement", "Workflow", validTemplateConfig(t))
		id := draft["id"].(string)

		// Active archive rejects draft versions without writes.
		rec := h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-draft"), HeaderIfMatch: "1"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		assertState(t, h, id, TemplateVersionDraft, 1)

		// Archive writes still require Idempotency-Key and If-Match.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIfMatch: "1"})
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderIdempotencyKey {
			t.Errorf("missing key field = %q", e.Field)
		}
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-no-if-match")})
		e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderIfMatch {
			t.Errorf("missing If-Match field = %q", e.Field)
		}

		// Activate to rev 2.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate"), HeaderIfMatch: "1"})
		activated := decodeSuccess(t, rec, http.StatusOK)
		expectActions(t, activated, "archive")
		if templateData(t, activated)["state"] != TemplateVersionActive {
			t.Fatalf("activated = %#v", activated)
		}
		assertState(t, h, id, TemplateVersionActive, 2)

		// Non-empty unknown body is rejected on active archive.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, `{"force":true}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-unknown"), HeaderIfMatch: "2"})
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		assertState(t, h, id, TemplateVersionActive, 2)

		// Archive active -> archived at rev 3.
		archiveKey := "archive-active-primary"
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: archiveKey, HeaderIfMatch: "2"})
		archived := decodeSuccess(t, rec, http.StatusOK)
		expectActions(t, archived, "")
		if data := templateData(t, archived); data["state"] != TemplateVersionArchived || data["rev"] != float64(3) {
			t.Fatalf("archived active = %#v", data)
		}
		assertState(t, h, id, TemplateVersionArchived, 3)

		// The same key and body replay the stored response without a new write or audit.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: archiveKey, HeaderIfMatch: "2"})
		replayed := decodeSuccess(t, rec, http.StatusOK)
		if rec.Header().Get(HeaderReplayed) != "true" {
			t.Errorf("replay header = %q, want true", rec.Header().Get(HeaderReplayed))
		}
		if templateData(t, replayed)["state"] != TemplateVersionArchived {
			t.Errorf("replayed state = %#v", replayed["data"])
		}
		assertState(t, h, id, TemplateVersionArchived, 3)

		var archiveAudits []AuditRecord
		for _, a := range h.audit.Records() {
			if a.Result == "success" && a.Action == "template.archive" && a.TargetID == id {
				archiveAudits = append(archiveAudits, a)
			}
		}
		if len(archiveAudits) != 1 {
			t.Fatalf("active archive audit count = %d, want 1", len(archiveAudits))
		}
		audit := archiveAudits[0]
		if audit.TargetType != "template" || audit.Category != AuditCategoryCollab ||
			audit.TenantID != h.tenantA || audit.WorkspaceID != h.wsA1 || audit.ProjectID != h.projA1 {
			t.Errorf("active archive audit target/scope = %+v", audit)
		}
		if audit.Metadata["from_state"] != TemplateVersionActive ||
			audit.Metadata["to_state"] != TemplateVersionArchived ||
			audit.Metadata["state"] != TemplateVersionArchived ||
			audit.Metadata["type"] != "requirement" ||
			fmt.Sprint(audit.Metadata["version"]) != "1" ||
			fmt.Sprint(audit.Metadata["rev"]) != "3" {
			t.Errorf("active archive audit metadata = %#v", audit.Metadata)
		}

		// Repeated archive and every write on archived return 422 INVALID_EDGE.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-repeat"), HeaderIfMatch: "3"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+id, h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("delete-archived"), HeaderIfMatch: "3"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, `{"name":"Too late"}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("patch-archived"), HeaderIfMatch: "3"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/activate", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("activate-archived"), HeaderIfMatch: "3"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		assertState(t, h, id, TemplateVersionArchived, 3)

		// DELETE on an active version still rejects draft-only archiving.
		second := h.createActiveViaHTTP(t, h.adminA, proj1, "requirement", "Active two")
		rec = h.do(http.MethodDelete, APIPrefix+"/templates/"+second["id"].(string), h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("delete-active"), HeaderIfMatch: "2"})
		assertError(t, rec, http.StatusUnprocessableEntity, CodeInvalidEdge)
		assertState(t, h, second["id"].(string), TemplateVersionActive, 2)

		// POST archive also accepts an empty JSON object body.
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+second["id"].(string)+"/archive", h.adminA, `{}`,
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-empty-object"), HeaderIfMatch: "2"})
		archivedSecond := decodeSuccess(t, rec, http.StatusOK)
		if templateData(t, archivedSecond)["state"] != TemplateVersionArchived {
			t.Errorf("empty-object archive state = %#v", archivedSecond["data"])
		}
		assertState(t, h, second["id"].(string), TemplateVersionArchived, 3)
	})

	t.Run("active archive permissions and explicit deny", func(t *testing.T) {
		h := newTemplateHarness(t)
		proj1 := h.proj1Scope()
		active := h.createActiveViaHTTP(t, h.adminA, proj1, "requirement", "Active")
		id := active["id"].(string)

		// Read-only callers cannot archive and see no actions.
		for _, caller := range []string{h.memberA, h.guestA} {
			rec := h.do(http.MethodGet, APIPrefix+"/templates/"+id, caller, "", nil)
			expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
			rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", caller, "",
				map[string]string{HeaderIdempotencyKey: h.nextKey("archive-denied"), HeaderIfMatch: "2"})
			assertError(t, rec, http.StatusForbidden, CodeDenied)
			assertState(t, h, id, TemplateVersionActive, 2)
		}

		// Granting only template.archive exposes and permits archive.
		addPolicy(t, h, proj1, PermTemplateArchive, h.memberA, EffectAllow)
		rec := h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.memberA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "archive")
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+id+"/archive", h.memberA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-member"), HeaderIfMatch: "2"})
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
		assertState(t, h, id, TemplateVersionArchived, 3)

		// Explicit deny wins over admin defaults for active versions too.
		denied := h.createActiveViaHTTP(t, h.adminA, proj1, "bug", "Denied active")
		deniedID := denied["id"].(string)
		addPolicy(t, h, h.tenantScope(), PermTemplateArchive, h.adminA, EffectDeny)
		rec = h.do(http.MethodGet, APIPrefix+"/templates/"+deniedID, h.adminA, "", nil)
		expectActions(t, decodeSuccess(t, rec, http.StatusOK), "")
		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+deniedID+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-explicit-deny"), HeaderIfMatch: "2"})
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		assertState(t, h, deniedID, TemplateVersionActive, 2)
	})

	t.Run("archiving effective version falls back to older same-scope version", func(t *testing.T) {
		h := newTemplateHarness(t)
		tenant := h.tenantScope()
		v1 := h.createActiveViaHTTP(t, h.adminA, tenant, "requirement", "Tenant v1")
		v2 := h.createActiveViaHTTP(t, h.adminA, tenant, "requirement", "Tenant v2")

		body := h.list(t, h.memberA, tenant, "type=requirement")
		items := body["items"].([]any)
		if len(items) != 1 || items[0].(map[string]any)["id"] != v2["id"] || items[0].(map[string]any)["version"] != float64(2) {
			t.Fatalf("before archive effective = %#v", items)
		}

		rec := h.do(http.MethodPost, APIPrefix+"/templates/"+v2["id"].(string)+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-v2"), HeaderIfMatch: "2"})
		decodeSuccess(t, rec, http.StatusOK)

		body = h.list(t, h.memberA, tenant, "type=requirement")
		items = body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("after archive effective items = %#v", items)
		}
		eff := items[0].(map[string]any)
		if eff["id"] != v1["id"] || eff["version"] != float64(1) || eff["inherited"] != false || len(eff["shadowed"].([]any)) != 0 {
			t.Errorf("fallback effective = %#v", eff)
		}
		if scope := eff["source_scope"].(map[string]any); scope["kind"] != "tenant" || scope["tenant_id"] != h.tenantA {
			t.Errorf("fallback source_scope = %#v", scope)
		}

		// Archived version remains visible in the exact-scope version history.
		body = h.list(t, h.memberA, tenant, "view=versions&type=requirement&state=archived")
		archivedItems := body["items"].([]any)
		if len(archivedItems) != 1 || archivedItems[0].(map[string]any)["id"] != v2["id"] {
			t.Errorf("archived versions list = %#v", archivedItems)
		}
	})

	t.Run("archiving project override falls back to workspace then tenant", func(t *testing.T) {
		h := newTemplateHarness(t)
		tenant := h.tenantScope()
		ws1 := h.ws1Scope()
		proj1 := h.proj1Scope()
		tenantReq := h.createActiveViaHTTP(t, h.adminA, tenant, "requirement", "Tenant requirement")
		wsReq := h.createActiveViaHTTP(t, h.adminA, ws1, "requirement", "Workspace requirement")
		projReq := h.createActiveViaHTTP(t, h.leadA, proj1, "requirement", "Project requirement")

		body := h.list(t, h.guestA, proj1, "type=requirement")
		eff := body["items"].([]any)[0].(map[string]any)
		if eff["id"] != projReq["id"] || eff["inherited"] != false || len(eff["shadowed"].([]any)) != 2 {
			t.Fatalf("project override effective = %#v", eff)
		}

		rec := h.do(http.MethodPost, APIPrefix+"/templates/"+projReq["id"].(string)+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-project"), HeaderIfMatch: "2"})
		decodeSuccess(t, rec, http.StatusOK)

		body = h.list(t, h.guestA, proj1, "type=requirement")
		eff = body["items"].([]any)[0].(map[string]any)
		if eff["id"] != wsReq["id"] || eff["inherited"] != true ||
			eff["source_scope"].(map[string]any)["kind"] != "workspace" ||
			eff["source_scope"].(map[string]any)["workspace_id"] != h.wsA1 {
			t.Errorf("fallback to workspace = %#v", eff)
		}
		shadowed := eff["shadowed"].([]any)
		if len(shadowed) != 1 || shadowed[0].(map[string]any)["template_id"] != tenantReq["id"] ||
			shadowed[0].(map[string]any)["scope"].(map[string]any)["kind"] != "tenant" {
			t.Errorf("workspace fallback shadowed = %#v", shadowed)
		}

		// Archived project version stays in exact-scope history but never resolves.
		body = h.list(t, h.memberA, proj1, "view=versions&type=requirement&state=archived")
		archived := body["items"].([]any)
		if len(archived) != 1 || archived[0].(map[string]any)["id"] != projReq["id"] {
			t.Errorf("project archived versions = %#v", archived)
		}

		rec = h.do(http.MethodPost, APIPrefix+"/templates/"+wsReq["id"].(string)+"/archive", h.adminA, "",
			map[string]string{HeaderIdempotencyKey: h.nextKey("archive-workspace"), HeaderIfMatch: "2"})
		decodeSuccess(t, rec, http.StatusOK)

		body = h.list(t, h.guestA, proj1, "type=requirement")
		eff = body["items"].([]any)[0].(map[string]any)
		if eff["id"] != tenantReq["id"] || eff["inherited"] != true ||
			eff["source_scope"].(map[string]any)["kind"] != "tenant" ||
			len(eff["shadowed"].([]any)) != 0 {
			t.Errorf("fallback to tenant = %#v", eff)
		}
	})
}

func TestTemplateHTTPStoryStateLinkageValidation(t *testing.T) {
	h := newTemplateHarness(t)
	cfg := validTemplateConfig(t)
	bodyFor := func(linkage map[string]any) map[string]any {
		return map[string]any{
			"scope": h.proj1Scope(), "type": "requirement", "name": "Linkage template",
			"fields": cfg.Fields, "states": cfg.States, "edges": cfg.Edges,
			"gates": cfg.Gates, "acceptances": cfg.Acceptances,
			"story_state_linkage": linkage,
		}
	}
	overLimit := map[string]any{}
	for i := 0; i <= maxStoryStateLinks; i++ {
		overLimit[fmt.Sprintf("s%d", i)] = "done"
	}
	rec := h.do(http.MethodPost, APIPrefix+"/templates", h.adminA, jsonBody(bodyFor(overLimit)),
		map[string]string{HeaderIdempotencyKey: h.nextKey("linkage-create-over")})
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "story_state_linkage" {
		t.Errorf("create over-limit field = %q", e.Field)
	}

	rec = h.do(http.MethodPost, APIPrefix+"/templates", h.adminA,
		jsonBody(bodyFor(map[string]any{" done ": " active ", "in_progress": "active"})),
		map[string]string{HeaderIdempotencyKey: h.nextKey("linkage-create")})
	created := templateData(t, decodeSuccess(t, rec, http.StatusCreated))
	id := created["id"].(string)
	linkage, _ := created["story_state_linkage"].(map[string]any)
	if len(linkage) != 2 || linkage["done"] != "active" || linkage["in_progress"] != "active" {
		t.Errorf("created linkage = %#v", created["story_state_linkage"])
	}
	if _, dirty := linkage[" done "]; dirty {
		t.Errorf("created linkage kept dirty key: %#v", linkage)
	}

	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA, jsonBody(map[string]any{"story_state_linkage": overLimit}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("linkage-patch-over"), HeaderIfMatch: "1"})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "story_state_linkage" {
		t.Errorf("patch over-limit field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA,
		jsonBody(map[string]any{"story_state_linkage": map[string]any{"done": "active", " done ": "planned"}}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("linkage-patch-dup"), HeaderIfMatch: "1"})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "story_state_linkage" {
		t.Errorf("patch duplicate field = %q", e.Field)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates/"+id, h.adminA, "", nil)
	unchanged := templateData(t, decodeSuccess(t, rec, http.StatusOK))
	if unchanged["rev"] != float64(1) {
		t.Errorf("rejected linkage patches changed rev: %#v", unchanged["rev"])
	}

	rec = h.do(http.MethodPatch, APIPrefix+"/templates/"+id, h.adminA,
		jsonBody(map[string]any{"story_state_linkage": map[string]any{" done ": " closed "}}),
		map[string]string{HeaderIdempotencyKey: h.nextKey("linkage-patch"), HeaderIfMatch: "1"})
	patched := templateData(t, decodeSuccess(t, rec, http.StatusOK))
	patchedLinkage, _ := patched["story_state_linkage"].(map[string]any)
	if patched["rev"] != float64(2) || len(patchedLinkage) != 1 || patchedLinkage["done"] != "closed" {
		t.Errorf("patched linkage = %#v rev=%#v", patched["story_state_linkage"], patched["rev"])
	}
}
