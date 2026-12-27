package collabv1

import (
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
	"github.com/multica-ai/multica/server/internal/middleware"
)

type testCreateBody struct {
	Scope *Scope `json:"scope"`
	Title string `json:"title"`
}

func (b *testCreateBody) RequestScope() *Scope { return b.Scope }

type testPatchBody struct {
	Title string `json:"title"`
}

type testVoteBody struct {
	Vote string `json:"vote"`
}

type testDecisionBody struct {
	Result string `json:"result"`
}

type testHarness struct {
	t *testing.T

	router   chi.Router
	rt       *Router
	dir      *MemoryDirectory
	policies *MemoryPolicyStore
	idem     *MemoryIdempotencyStore
	audit    *MemoryAuditSink

	mu         sync.Mutex
	calls      map[string]int
	resources  map[string]*ResourceMeta
	cursorNext string

	tenantA, tenantB, tenantS             string
	wsA1, wsA2, wsB1                      string
	projA, projA2, projPriv, projB        string
	adminA, memberA, guestA, leadA        string
	restrictedGuestA, outsiderB           string
	nonMemberA, platformAdmin, suspUser   string
	agentA, agentTenant, agentInactive    string
	agentPersonal, agentGuest             string
	taskA, taskRevoked, taskExpired       string
	taskStale, taskInactive, taskPersonal string
	taskGuest, taskTenant                 string
	reqA, reqPriv, reqB, reqA2            string
	gateA, accStage, accFinal             string
	syncEvent, attachA                    string
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	h := &testHarness{
		t:                t,
		dir:              NewMemoryDirectory(),
		policies:         NewMemoryPolicyStore(),
		idem:             NewMemoryIdempotencyStore(),
		audit:            NewMemoryAuditSink(),
		calls:            map[string]int{},
		resources:        map[string]*ResourceMeta{},
		cursorNext:       testUUID(t, 200),
		tenantA:          testUUID(t, 1),
		tenantB:          testUUID(t, 2),
		tenantS:          testUUID(t, 3),
		wsA1:             testUUID(t, 10),
		wsA2:             testUUID(t, 11),
		wsB1:             testUUID(t, 12),
		projA:            testUUID(t, 20),
		projA2:           testUUID(t, 21),
		projPriv:         testUUID(t, 22),
		projB:            testUUID(t, 23),
		adminA:           testUUID(t, 30),
		memberA:          testUUID(t, 31),
		guestA:           testUUID(t, 32),
		leadA:            testUUID(t, 33),
		outsiderB:        testUUID(t, 34),
		nonMemberA:       testUUID(t, 35),
		platformAdmin:    testUUID(t, 36),
		suspUser:         testUUID(t, 37),
		restrictedGuestA: testUUID(t, 38),
		agentA:           testUUID(t, 40),
		agentTenant:      testUUID(t, 41),
		agentInactive:    testUUID(t, 42),
		agentPersonal:    testUUID(t, 43),
		agentGuest:       testUUID(t, 44),
		taskA:            testUUID(t, 50),
		taskRevoked:      testUUID(t, 51),
		taskExpired:      testUUID(t, 52),
		taskStale:        testUUID(t, 53),
		taskInactive:     testUUID(t, 54),
		taskPersonal:     testUUID(t, 55),
		taskGuest:        testUUID(t, 56),
		taskTenant:       testUUID(t, 57),
		reqA:             testUUID(t, 100),
		reqPriv:          testUUID(t, 101),
		reqB:             testUUID(t, 102),
		reqA2:            testUUID(t, 103),
		gateA:            testUUID(t, 110),
		accStage:         testUUID(t, 111),
		accFinal:         testUUID(t, 112),
		syncEvent:        testUUID(t, 113),
		attachA:          testUUID(t, 114),
	}

	future := time.Now().Add(24 * time.Hour)
	past := time.Now().Add(-time.Hour)

	// Tenants and memberships.
	h.dir.AddTenant(TenantRecord{ID: h.tenantA})
	h.dir.AddTenant(TenantRecord{ID: h.tenantB})
	h.dir.AddTenant(TenantRecord{ID: h.tenantS, Status: "suspended"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.adminA, Role: "admin"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.memberA, Role: "member"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.guestA, Role: "guest"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.leadA, Role: "member"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantA, UserID: h.restrictedGuestA, Role: "guest", Status: "restricted"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: h.outsiderB, Role: "member"})
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantS, UserID: h.suspUser, Role: "member"})
	h.dir.AddUserEpoch(h.memberA, 1)
	h.dir.AddUserEpoch(h.leadA, 2)
	h.dir.AddUserEpoch(h.guestA, 1)
	h.dir.AddPlatformAdmin(h.platformAdmin)

	// Workspaces.
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsA1, TenantID: h.tenantA})
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsA2, TenantID: h.tenantA})
	h.dir.AddWorkspace(WorkspaceRecord{ID: h.wsB1, TenantID: h.tenantB})
	h.dir.AddWorkspaceMember(h.wsA1, h.adminA, "owner")
	h.dir.AddWorkspaceMember(h.wsA1, h.memberA, "member")
	h.dir.AddWorkspaceMember(h.wsA1, h.leadA, "member")
	h.dir.AddWorkspaceMember(h.wsA1, h.guestA, "guest")
	h.dir.AddWorkspaceMember(h.wsA1, h.restrictedGuestA, "guest")
	h.dir.AddWorkspaceMember(h.wsA2, h.adminA, "admin")
	h.dir.AddWorkspaceMember(h.wsA2, h.memberA, "member")
	h.dir.AddWorkspaceMember(h.wsA2, h.leadA, "member")
	h.dir.AddWorkspaceMember(h.wsB1, h.outsiderB, "owner")

	// Projects.
	h.dir.AddProject(ProjectRecord{ID: h.projA, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.leadA})
	h.dir.AddProject(ProjectRecord{ID: h.projA2, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.leadA})
	h.dir.AddProject(ProjectRecord{ID: h.projPriv, WorkspaceID: h.wsA1, TenantID: h.tenantA, Visibility: "members", LeadUserID: h.adminA})
	h.dir.AddProject(ProjectRecord{ID: h.projB, WorkspaceID: h.wsB1, TenantID: h.tenantB, Visibility: "members", LeadUserID: h.outsiderB})
	for _, u := range []string{h.adminA, h.memberA, h.leadA, h.guestA} {
		h.dir.AddProjectMember(h.projA, u)
	}
	for _, u := range []string{h.adminA, h.memberA, h.leadA} {
		h.dir.AddProjectMember(h.projA2, u)
	}
	h.dir.AddProjectMember(h.projPriv, h.adminA)
	h.dir.AddProjectMember(h.projB, h.outsiderB)

	// Agents and task bindings.
	h.dir.AddAgent(AgentRecord{ID: h.agentA, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA, ManagerUserID: h.memberA})
	h.dir.AddAgent(AgentRecord{ID: h.agentTenant, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "tenant", ScopeID: h.tenantA, ManagerUserID: h.adminA})
	h.dir.AddAgent(AgentRecord{ID: h.agentInactive, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA, LifecycleStatus: "archived", ManagerUserID: h.memberA})
	h.dir.AddAgent(AgentRecord{ID: h.agentPersonal, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "personal", ScopeID: h.memberA, ManagerUserID: h.memberA})
	h.dir.AddAgent(AgentRecord{ID: h.agentGuest, TenantID: h.tenantA, WorkspaceID: h.wsA1, ScopeType: "project", ScopeID: h.projA, ManagerUserID: h.guestA})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskA, AgentID: h.agentA, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskRevoked, AgentID: h.agentA, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, Revoked: true, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskExpired, AgentID: h.agentA, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: past})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskStale, AgentID: h.agentA, UserID: h.leadA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskInactive, AgentID: h.agentInactive, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskPersonal, AgentID: h.agentPersonal, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskGuest, AgentID: h.agentGuest, UserID: h.guestA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: h.taskTenant, AgentID: h.agentTenant, UserID: h.adminA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})

	// Resources loaded by object routes.
	projAScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA}
	projPrivScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	projBScope := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	h.resources[h.reqA] = &ResourceMeta{ID: h.reqA, Kind: "requirement", Subtype: "requirement", Scope: projAScope, State: "draft", Rev: 3, AllowedActions: []string{"requirement.update", "requirement.archive"}}
	h.resources[h.reqPriv] = &ResourceMeta{ID: h.reqPriv, Kind: "requirement", Subtype: "requirement", Scope: projPrivScope, State: "draft", Rev: 1}
	h.resources[h.reqB] = &ResourceMeta{ID: h.reqB, Kind: "requirement", Subtype: "requirement", Scope: projBScope, State: "draft", Rev: 1}
	h.resources[h.reqA2] = &ResourceMeta{ID: h.reqA2, Kind: "requirement", Subtype: "requirement", Scope: Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}, State: "draft", Rev: 2}
	h.resources[h.gateA] = &ResourceMeta{ID: h.gateA, Kind: "gate", Scope: projAScope, State: "pending", Rev: 5, AllowedActions: []string{"gate.vote"}}
	h.resources[h.accStage] = &ResourceMeta{ID: h.accStage, Kind: "acceptance", Subtype: AcceptanceKindStage, Scope: projAScope, State: "pending", Rev: 1, AllowedActions: []string{"acceptance.decide"}}
	h.resources[h.accFinal] = &ResourceMeta{ID: h.accFinal, Kind: "acceptance", Subtype: AcceptanceKindUserFinal, Scope: projAScope, State: "pending", Rev: 1, AllowedActions: []string{"acceptance.user_confirm"}}
	h.resources[h.syncEvent] = &ResourceMeta{ID: h.syncEvent, Kind: "sync_event", Scope: projAScope, State: "pending", Rev: 0}
	h.resources[h.attachA] = &ResourceMeta{ID: h.attachA, Kind: "attachment", Scope: projAScope, Rev: 1}

	h.router = chi.NewRouter()
	h.rt = Mount(h.router, Deps{
		Directory:   h.dir,
		Policies:    h.policies,
		Idempotency: h.idem,
		Audit:       h.audit,
	})
	h.registerRoutes()
	return h
}

func (h *testHarness) registerRoutes() {
	h.rt.RegisterEndpoint(http.MethodGet, "/templates", nil, nil, h.handleList("listTemplates"))
	h.rt.RegisterEndpoint(http.MethodGet, "/attachments", nil, nil, h.handleList("listAttachments"))
	h.rt.RegisterEndpoint(http.MethodGet, "/attachments/{id}", h.load, nil, h.handleGet("getAttachment"))
	h.rt.RegisterEndpoint(http.MethodPost, "/requirements", nil, func() any { return &testCreateBody{} }, h.handleCreateRequirement)
	h.rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}", h.load, nil, h.handleGet("getRequirement"))
	h.rt.RegisterEndpoint(http.MethodPatch, "/requirements/{id}", h.load, func() any { return &testPatchBody{} }, h.handlePatchRequirement)
	h.rt.RegisterEndpoint(http.MethodPost, "/gates/{id}/vote", h.load, func() any { return &testVoteBody{} }, h.handleVote)
	h.rt.RegisterEndpoint(http.MethodPost, "/acceptances/{id}/decide", h.load, func() any { return &testDecisionBody{} }, h.handleDecide)
	h.rt.RegisterEndpoint(http.MethodPost, "/sync/{event}/retry", h.loadSyncEvent, nil, h.handleSyncRetry)
}

func (h *testHarness) bump(name string) {
	h.mu.Lock()
	h.calls[name]++
	h.mu.Unlock()
}

func (h *testHarness) callsFor(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.calls[name]
}

func (h *testHarness) load(_ context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	res, ok := h.resources[id]
	if !ok {
		return nil, ErrNotFound()
	}
	cp := *res
	cp.AllowedActions = append([]string(nil), res.AllowedActions...)
	return &cp, nil
}

func (h *testHarness) loadSyncEvent(ctx context.Context, r *http.Request, id string) (*ResourceMeta, *Error) {
	if chi.URLParam(r, "event") != id {
		return nil, ErrNotFound()
	}
	return h.load(ctx, r, id)
}

func (h *testHarness) handleList(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.bump(name)
		page, err := PageFromRequest(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		scope, ok := ScopeFromContext(r.Context())
		if !ok {
			WriteError(w, r, ErrInternal())
			return
		}
		id, ok := IdentityFromContext(r.Context())
		if !ok {
			WriteError(w, r, ErrInternal())
			return
		}
		items := []map[string]any{{
			"actor":      id.ActorID(),
			"scope_kind": string(scope.Kind),
			"scope_key":  scope.ScopeKey(),
			"limit":      page.Limit,
			"after_id":   page.AfterID,
		}}
		WriteList(w, r, items, EncodeCursor(r, "2026-12-27T10:00:00Z", h.cursorNext))
	}
}

func (h *testHarness) handleCreateRequirement(w http.ResponseWriter, r *http.Request) {
	h.bump("createRequirement")
	body := &testCreateBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	if body.Title == "fail" {
		WriteError(w, r, ErrInternal())
		return
	}
	id, _ := IdentityFromContext(r.Context())
	WriteData(w, r, http.StatusCreated, map[string]any{
		"title": body.Title,
		"scope": body.Scope.ScopeKey(),
		"actor": id.ActorID(),
	}, []string{"requirement.update"})
}

func (h *testHarness) handleGet(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h.bump(name)
		res, ok := ResourceFromContext(r.Context())
		if !ok {
			WriteError(w, r, ErrInternal())
			return
		}
		WriteData(w, r, http.StatusOK, map[string]any{
			"id": res.ID, "rev": res.Rev, "state": res.State,
		}, res.AllowedActions)
	}
}

func (h *testHarness) handlePatchRequirement(w http.ResponseWriter, r *http.Request) {
	h.bump("patchRequirement")
	res, _ := ResourceFromContext(r.Context())
	body := &testPatchBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	h.mu.Lock()
	cur := h.resources[res.ID]
	cur.Rev++
	newRev := cur.Rev
	h.mu.Unlock()
	WriteData(w, r, http.StatusOK, map[string]any{
		"id": res.ID, "title": body.Title, "rev": newRev,
	}, res.AllowedActions)
}

func (h *testHarness) handleVote(w http.ResponseWriter, r *http.Request) {
	h.bump("vote")
	body := &testVoteBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, map[string]any{"vote": body.Vote}, []string{})
}

func (h *testHarness) handleDecide(w http.ResponseWriter, r *http.Request) {
	res, _ := ResourceFromContext(r.Context())
	name := "decideStage"
	if res.Subtype == AcceptanceKindUserFinal {
		name = "decideFinal"
	}
	h.bump(name)
	body := &testDecisionBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, map[string]any{"id": res.ID, "result": body.Result}, []string{})
}

func (h *testHarness) handleSyncRetry(w http.ResponseWriter, r *http.Request) {
	h.bump("syncRetry")
	res, _ := ResourceFromContext(r.Context())
	WriteData(w, r, http.StatusAccepted, map[string]any{"event_id": res.ID}, []string{})
}

func (h *testHarness) do(method, path string, p *middleware.Principal, body string, headers map[string]string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
	}
	if p != nil {
		req = req.WithContext(middleware.WithPrincipal(req.Context(), *p))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	return rec
}

func humanP(userID string) *middleware.Principal {
	return &middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}
}

func patP(userID string) *middleware.Principal {
	return &middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: userID}
}

func taskP(agentID, taskID, userID string) *middleware.Principal {
	return &middleware.Principal{
		CredentialType: middleware.CredentialTaskToken,
		CredentialRef:  taskID,
		UserID:         userID,
		AgentID:        agentID,
		TaskID:         taskID,
	}
}

func jsonBody(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func writeHeaders(idem, ifMatch string) map[string]string {
	headers := map[string]string{}
	if idem != "" {
		headers[HeaderIdempotencyKey] = idem
	}
	if ifMatch != "" {
		headers[HeaderIfMatch] = ifMatch
	}
	return headers
}

func assertError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) Error {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, status, rec.Body.String())
	}
	var e Error
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("error body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if e.Code != code {
		t.Fatalf("error code = %q, want %q; body=%s", e.Code, code, rec.Body.String())
	}
	if e.TraceID == "" {
		t.Errorf("error body has empty trace_id: %s", rec.Body.String())
	}
	if rec.Header().Get(HeaderTraceID) == "" {
		t.Errorf("response missing %s header", HeaderTraceID)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	return e
}

func decodeSuccess(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int) map[string]any {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body is not JSON: %v body=%s", err, rec.Body.String())
	}
	if body["trace_id"] == "" || body["trace_id"] == nil {
		t.Errorf("response missing trace_id: %s", rec.Body.String())
	}
	return body
}

func (h *testHarness) scopeQuery(scope Scope) string {
	kind := string(scope.Kind)
	q := fmt.Sprintf("scope_kind=%s&tenant_id=%s", kind, scope.TenantID)
	if scope.WorkspaceID != "" {
		q += "&workspace_id=" + scope.WorkspaceID
	}
	if scope.ProjectID != "" {
		q += "&project_id=" + scope.ProjectID
	}
	return q
}

func (h *testHarness) projAScope() Scope {
	return Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA}
}

func TestHTTPUnauthenticatedAndCredentialFailures(t *testing.T) {
	h := newHarness(t)
	tenant := h.tenantA
	path := APIPrefix + "/requirements?" + h.scopeQuery(h.projAScope())

	cases := []struct {
		name string
		p    *middleware.Principal
	}{
		{"no principal", nil},
		{"empty principal", &middleware.Principal{}},
		{"principal without user", &middleware.Principal{CredentialType: middleware.CredentialSessionBearer}},
		{"unsupported credential", &middleware.Principal{CredentialType: middleware.CredentialDaemonToken, UserID: h.memberA}},
		{"unknown task binding", taskP(h.agentA, testUUID(t, 999), h.memberA)},
		{"revoked task token", taskP(h.agentA, h.taskRevoked, h.memberA)},
		{"expired task token", taskP(h.agentA, h.taskExpired, h.memberA)},
		{"stale epoch task token", taskP(h.agentA, h.taskStale, h.leadA)},
		{"binding user mismatch", taskP(h.agentA, h.taskA, h.leadA)},
		{"binding agent mismatch", taskP(h.agentInactive, h.taskA, h.memberA)},
		{"task credential missing ids", &middleware.Principal{CredentialType: middleware.CredentialTaskToken, UserID: h.memberA}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := h.do(http.MethodGet, path, tc.p, "", map[string]string{HeaderTenantID: tenant})
			e := assertError(t, rec, http.StatusUnauthorized, CodeUnauthenticated)
			if e.Retryable {
				t.Error("UNAUTHENTICATED must not be retryable")
			}
			if !strings.Contains(e.Message, "authentication required") &&
				!strings.Contains(e.Message, "credential") &&
				!strings.Contains(e.Message, "task") &&
				!strings.Contains(e.Message, "binding") &&
				!strings.Contains(e.Message, "agent") {
				t.Logf("unauthorized message: %s", e.Message)
			}
		})
	}
	if calls := h.callsFor("listTemplates"); calls != 0 {
		t.Errorf("list handler called %d times for unauthenticated requests", calls)
	}
}

func TestHTTPHumanAuthorizationAndObjectHiding(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}

	// Member list at tenant scope.
	rec := h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), humanP(h.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	items, ok := body["items"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("list items = %#v", body["items"])
	}
	item := items[0].(map[string]any)
	if item["actor"] != h.memberA || item["scope_kind"] != "tenant" || item["limit"] != float64(DefaultPageSize) {
		t.Errorf("list item = %#v", item)
	}
	if body["next_cursor"] == "" {
		t.Errorf("expected next_cursor, got %#v", body["next_cursor"])
	}

	// Guest reads at workspace scope; restricted guest cannot read tenant scope.
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(wsScope), humanP(h.guestA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["actor"] != h.guestA {
		t.Errorf("guest actor not propagated: %#v", body)
	}
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(wsScope), humanP(h.restrictedGuestA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), humanP(h.restrictedGuestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Member creates a requirement in a project they belong to.
	createBody := jsonBody(map[string]any{"scope": projA, "title": "member create"})
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, writeHeaders("create-1", ""))
	body = decodeSuccess(t, rec, http.StatusCreated)
	data := body["data"].(map[string]any)
	if data["title"] != "member create" || data["scope"] != h.projA || data["actor"] != h.memberA {
		t.Errorf("create data = %#v", data)
	}
	actions, ok := body["allowed_actions"].([]any)
	if !ok || len(actions) != 1 || actions[0] != "requirement.update" {
		t.Errorf("allowed_actions = %#v", body["allowed_actions"])
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("create handler calls = %d", h.callsFor("createRequirement"))
	}

	// Guest cannot create; handler must not run and the denial must be audited.
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.guestA), jsonBody(map[string]any{"scope": projA, "title": "secret-body-should-not-leak"}), writeHeaders("guest-create", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("create handler ran for guest: calls = %d", h.callsFor("createRequirement"))
	}
	records := h.audit.Records()
	if len(records) == 0 {
		t.Fatal("denied request produced no audit record")
	}
	last := records[len(records)-1]
	if last.Result != "denied" || last.ReasonCode != CodeDenied || last.Action != string(PermRequirementCreate) || last.ActorID != h.guestA || last.TenantID != h.tenantA {
		t.Errorf("audit record = %+v", last)
	}
	_, hasTitle := last.Metadata["title"]
	_, hasBody := last.Metadata["body"]
	if hasTitle || hasBody {
		t.Errorf("audit metadata leaked request body: %#v", last.Metadata)
	}
	if last.RequestID == "" {
		t.Error("audit record missing request id/trace id")
	}

	// PAT human credential resolves the same way as a session credential.
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(wsScope), patP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)

	// Object access: member can read own project requirement.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["id"] != h.reqA {
		t.Errorf("get data = %#v", body["data"])
	}
	getsBefore := h.callsFor("getRequirement")

	// Project without membership hides the object with 404.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqPriv, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Another tenant's resource and members also hide with 404.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqB, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), humanP(h.nonMemberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Missing resource -> 404.
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+testUUID(t, 900), humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if got := h.callsFor("getRequirement"); got != getsBefore {
		t.Errorf("get handler ran for hidden resources: calls before=%d after=%d", getsBefore, got)
	}
	// Restricted tenant scope for a non-member tenant returns 404; own tenant works.
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(Scope{Kind: ScopeKindTenant, TenantID: h.tenantB}), humanP(h.outsiderB), "", nil)
	decodeSuccess(t, rec, http.StatusOK)

	// Suspended tenant is denied.
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(Scope{Kind: ScopeKindTenant, TenantID: h.tenantS}), humanP(h.suspUser), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Validation failures.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"title": "no scope"}), writeHeaders("v-1", ""))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "scope" {
		t.Errorf("missing scope field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), `{"scope":{"kind":"project","tenant_id":"`+h.tenantA+`","workspace_id":"`+h.wsA1+`","project_id":"`+h.projA+`"},"title":"x","bogus":true}`, writeHeaders("v-2", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "bogus" {
		t.Errorf("unknown field = %q, want bogus", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"scope": map[string]any{"kind": "workspace", "tenant_id": h.tenantA}, "title": "x"}), writeHeaders("v-3", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "scope.workspace_id" {
		t.Errorf("invalid scope field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, nil)
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("missing idempotency field = %q", e.Field)
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), "", writeHeaders("v-4", ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), `{"scope":`, writeHeaders("v-5", ""))
	assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("create handler calls after validation failures = %d, want 1", h.callsFor("createRequirement"))
	}
}

func TestHTTPAgentAuthorization(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	listPath := APIPrefix + "/templates?" + h.scopeQuery(projA)
	createBody := jsonBody(map[string]any{"scope": projA, "title": "agent create"})

	// Agent has no default permissions even though its effective user is a member.
	rec := h.do(http.MethodGet, listPath, taskP(h.agentA, h.taskA, h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("listTemplates") != 0 {
		t.Fatalf("list handler ran for ungranted agent")
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", taskP(h.agentA, h.taskA, h.memberA), createBody, writeHeaders("agent-c1", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("createRequirement") != 0 {
		t.Fatalf("create handler ran for ungranted agent")
	}

	// Explicit agent grant + effective-user default allows reads.
	h.policies.Add(Policy{ID: testUUID(t, 301), TenantID: h.tenantA, Scope: projA, Action: PermTemplateRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	rec = h.do(http.MethodGet, listPath, taskP(h.agentA, h.taskA, h.memberA), "", nil)
	body := decodeSuccess(t, rec, http.StatusOK)
	item := body["items"].([]any)[0].(map[string]any)
	if item["actor"] != h.agentA {
		t.Errorf("agent actor = %#v, want agent id", item["actor"])
	}

	// Explicit agent grant for create succeeds and records the agent as actor.
	h.policies.Add(Policy{ID: testUUID(t, 302), TenantID: h.tenantA, Scope: projA, Action: PermRequirementCreate, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", taskP(h.agentA, h.taskA, h.memberA), createBody, writeHeaders("agent-c2", ""))
	body = decodeSuccess(t, rec, http.StatusCreated)
	if body["data"].(map[string]any)["actor"] != h.agentA {
		t.Errorf("agent create data = %#v", body["data"])
	}

	// Deny-wins and effective-user check: a user-level deny blocks the agent.
	h.policies.Add(Policy{ID: testUUID(t, 303), TenantID: h.tenantA, Scope: tenantScope, Action: PermRequirementCreate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", taskP(h.agentA, h.taskA, h.memberA), jsonBody(map[string]any{"scope": projA, "title": "agent denied"}), writeHeaders("agent-c3", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("create handler calls = %d, want 1", h.callsFor("createRequirement"))
	}
	h.policies.Replace(nil)

	// Effective user without the default (guest) cannot be widened by an agent grant.
	h.policies.Add(Policy{ID: testUUID(t, 304), TenantID: h.tenantA, Scope: projA, Action: PermRequirementCreate, SubjectKind: SubjectAgent, SubjectID: h.agentGuest, Effect: EffectAllow})
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", taskP(h.agentGuest, h.taskGuest, h.guestA), createBody, writeHeaders("agent-c4", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("create handler calls for guest-effective agent = %d, want 1", h.callsFor("createRequirement"))
	}

	// Inactive agent and personal-scope agent are blocked even with grants.
	h.policies.Add(Policy{ID: testUUID(t, 305), TenantID: h.tenantA, Scope: projA, Action: PermTemplateRead, SubjectKind: SubjectAgent, SubjectID: h.agentInactive, Effect: EffectAllow})
	rec = h.do(http.MethodGet, listPath, taskP(h.agentInactive, h.taskInactive, h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	h.policies.Add(Policy{ID: testUUID(t, 306), TenantID: h.tenantA, Scope: projA, Action: PermTemplateRead, SubjectKind: SubjectAgent, SubjectID: h.agentPersonal, Effect: EffectAllow})
	rec = h.do(http.MethodGet, listPath, taskP(h.agentPersonal, h.taskPersonal, h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// Project-scoped agent cannot exercise a grant at tenant scope.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 307), TenantID: h.tenantA, Scope: tenantScope, Action: PermTemplateRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), taskP(h.agentA, h.taskA, h.memberA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)

	// A tenant-scoped agent with a tenant-scope grant succeeds.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 308), TenantID: h.tenantA, Scope: tenantScope, Action: PermTemplateRead, SubjectKind: SubjectAgent, SubjectID: h.agentTenant, Effect: EffectAllow},
	})
	rec = h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), taskP(h.agentTenant, h.taskTenant, h.adminA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["actor"] != h.agentTenant {
		t.Errorf("tenant agent actor = %#v", body)
	}

	// Human-only operations reject agents even with an explicit grant.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 309), TenantID: h.tenantA, Scope: projA, Action: PermGateVote, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+h.gateA+"/vote", taskP(h.agentA, h.taskA, h.memberA), `{"vote":"pass"}`, writeHeaders("vote-agent", "5"))
	e := assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	if !strings.Contains(e.Message, "requires a human principal") {
		t.Errorf("HUMAN_REQUIRED message = %q", e.Message)
	}
	if h.callsFor("vote") != 0 {
		t.Error("vote handler ran for agent")
	}
	records := h.audit.Records()
	if len(records) == 0 {
		t.Fatal("HUMAN_REQUIRED denial was not audited")
	}
	last := records[len(records)-1]
	if last.Result != "denied" || last.ReasonCode != CodeHumanRequired || last.Action != string(PermGateVote) || last.ActorID != h.agentA {
		t.Errorf("human-required audit = %+v", last)
	}
	if last.ActorType != "agent" {
		t.Errorf("audit actor_type = %q, want agent", last.ActorType)
	}
}

func TestHTTPIdempotencyAndVersionPrecedence(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	createBody := jsonBody(map[string]any{"scope": projA, "title": "idem"})
	headers := writeHeaders("idem-key-1", "")

	rec := h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, headers)
	firstBody := rec.Body.String()
	body := decodeSuccess(t, rec, http.StatusCreated)
	if body["data"].(map[string]any)["title"] != "idem" {
		t.Fatalf("create data = %#v", body["data"])
	}
	if h.callsFor("createRequirement") != 1 {
		t.Fatalf("create calls = %d", h.callsFor("createRequirement"))
	}

	// Same key + same body replays the stored response without running the handler.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201", rec.Code)
	}
	if rec.Body.String() != firstBody {
		t.Errorf("replay body differs\nfirst=%s\nreplay=%s", firstBody, rec.Body.String())
	}
	if rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("replay header = %q, want true", rec.Header().Get(HeaderReplayed))
	}
	if rec.Header().Get(HeaderTraceID) == "" {
		t.Error("replay missing trace header")
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("handler re-ran on replay: calls = %d", h.callsFor("createRequirement"))
	}

	// Same key + different body -> 409 KEY_REUSED.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"scope": projA, "title": "different"}), headers)
	e := assertError(t, rec, http.StatusConflict, CodeKeyReused)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("KEY_REUSED field = %q", e.Field)
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("handler ran on key reuse: calls = %d", h.callsFor("createRequirement"))
	}

	// Authorization runs before replay: once the caller loses permission,
	// the previously stored key does not replay.
	h.policies.Add(Policy{ID: testUUID(t, 401), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermRequirementCreate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, headers)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("denied request must not replay a stored result")
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("handler ran for denied replay: calls = %d", h.callsFor("createRequirement"))
	}
	h.policies.Replace(nil)

	// A failed write releases the key so the retry executes again.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"scope": projA, "title": "fail"}), writeHeaders("idem-key-fail", ""))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if h.callsFor("createRequirement") != 2 {
		t.Fatalf("failed create calls = %d, want 2", h.callsFor("createRequirement"))
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"scope": projA, "title": "ok"}), writeHeaders("idem-key-fail", ""))
	decodeSuccess(t, rec, http.StatusCreated)
	if h.callsFor("createRequirement") != 3 {
		t.Errorf("retry after failure calls = %d, want 3", h.callsFor("createRequirement"))
	}

	// PATCH: version checks run after authorization and replay.
	patchBody := `{"title":"patched"}`
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), patchBody, writeHeaders("patch-key-1", "3"))
	firstPatchBody := rec.Body.String()
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["rev"] != float64(4) {
		t.Errorf("patched rev = %#v", body["data"])
	}
	if h.callsFor("patchRequirement") != 1 {
		t.Fatalf("patch calls = %d", h.callsFor("patchRequirement"))
	}

	// Replaying the same key/body with the old If-Match still returns the
	// original result even though the rev advanced to 4.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), patchBody, writeHeaders("patch-key-1", "3"))
	if rec.Code != http.StatusOK || rec.Body.String() != firstPatchBody {
		t.Errorf("patch replay status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("patch replay header = %q", rec.Header().Get(HeaderReplayed))
	}
	if h.callsFor("patchRequirement") != 1 {
		t.Errorf("patch handler re-ran on replay: calls = %d", h.callsFor("patchRequirement"))
	}
	// Same key, different body -> KEY_REUSED even if If-Match is current.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"other"}`, writeHeaders("patch-key-1", "4"))
	assertError(t, rec, http.StatusConflict, CodeKeyReused)

	// Missing If-Match -> 400 and the key is released for a corrected retry.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"patched-2"}`, writeHeaders("patch-key-2", ""))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("missing If-Match field = %q", e.Field)
	}
	if h.callsFor("patchRequirement") != 1 {
		t.Errorf("patch handler ran without If-Match")
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"patched-2"}`, writeHeaders("patch-key-2", "4"))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["rev"] != float64(5) {
		t.Errorf("retry after If-Match error rev = %#v", body["data"])
	}

	// Stale If-Match -> 409 REV_CONFLICT and the key is released.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"patched-3"}`, writeHeaders("patch-key-3", "1"))
	e = assertError(t, rec, http.StatusConflict, CodeRevConflict)
	if e.Message == "" {
		t.Error("REV_CONFLICT message is empty")
	}
	if h.callsFor("patchRequirement") != 2 {
		t.Errorf("patch handler ran on rev conflict: calls = %d", h.callsFor("patchRequirement"))
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"patched-3"}`, writeHeaders("patch-key-3", `"5"`))
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["rev"] != float64(6) {
		t.Errorf("quoted If-Match retry rev = %#v", body["data"])
	}

	// Non-numeric If-Match -> 400.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"x"}`, writeHeaders("patch-key-4", "abc"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("invalid If-Match field = %q", e.Field)
	}

	// Authorization precedes If-Match: guest gets DENIED, not INVALID_FIELD,
	// and the handler never runs.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.guestA), `{"title":"guest"}`, writeHeaders("patch-key-5", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("patchRequirement") != 3 {
		t.Errorf("patch calls after unauthorized patch = %d, want 3", h.callsFor("patchRequirement"))
	}
	// Missing Idempotency-Key on an authorized PATCH -> 400.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"x"}`, map[string]string{HeaderIfMatch: "6"})
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIdempotencyKey {
		t.Errorf("missing key field = %q", e.Field)
	}
}

func TestHTTPAcceptanceUserFinalMapping(t *testing.T) {
	h := newHarness(t)
	decide := func(id, key, ifMatch string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", humanP(h.memberA), `{"result":"passed"}`, writeHeaders(key, ifMatch))
	}

	// Member defaults allow both acceptance.decide and acceptance.user_confirm.
	rec := decide(h.accStage, "acc-stage-1", "1")
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("decideStage") != 1 {
		t.Fatalf("stage decide calls = %d", h.callsFor("decideStage"))
	}
	rec = decide(h.accFinal, "acc-final-1", "1")
	body := decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["id"] != h.accFinal {
		t.Errorf("final data = %#v", body["data"])
	}
	if h.callsFor("decideFinal") != 1 {
		t.Fatalf("final decide calls = %d", h.callsFor("decideFinal"))
	}

	// Denying acceptance.user_confirm blocks the user_final decision while a
	// stage acceptance still goes through acceptance.decide.
	h.policies.Add(Policy{ID: testUUID(t, 501), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermAcceptanceUserConfirm, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny})
	h.audit.Reset()
	rec = decide(h.accFinal, "acc-final-2", "1")
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("decideFinal") != 1 {
		t.Errorf("final decide handler ran on denied user_confirm: calls = %d", h.callsFor("decideFinal"))
	}
	records := h.audit.Records()
	if len(records) == 0 || records[len(records)-1].Action != string(PermAcceptanceUserConfirm) {
		t.Errorf("expected user_confirm denial audit, got %+v", records)
	}
	rec = decide(h.accStage, "acc-stage-2", "1")
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("decideStage") != 2 {
		t.Errorf("stage decide should not be affected by user_confirm deny: calls = %d", h.callsFor("decideStage"))
	}

	// Agents are rejected with HUMAN_REQUIRED for both acceptance kinds.
	h2 := newHarness(t)
	projA := h2.projAScope()
	h2.policies.Replace([]Policy{
		{ID: testUUID(t, 502), TenantID: h2.tenantA, Scope: projA, Action: PermAcceptanceDecide, SubjectKind: SubjectAgent, SubjectID: h2.agentA, Effect: EffectAllow},
		{ID: testUUID(t, 503), TenantID: h2.tenantA, Scope: projA, Action: PermAcceptanceUserConfirm, SubjectKind: SubjectAgent, SubjectID: h2.agentA, Effect: EffectAllow},
	})
	for _, id := range []string{h2.accStage, h2.accFinal} {
		rec = h2.do(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", taskP(h2.agentA, h2.taskA, h2.memberA), `{"result":"passed"}`, writeHeaders("agent-acc-"+id, "1"))
		assertError(t, rec, http.StatusForbidden, CodeHumanRequired)
	}
	if h2.callsFor("decideStage") != 0 || h2.callsFor("decideFinal") != 0 {
		t.Errorf("agent acceptance handlers ran: stage=%d final=%d", h2.callsFor("decideStage"), h2.callsFor("decideFinal"))
	}
}

func TestHTTPScopeMismatchSyncAttachmentsAndPagination(t *testing.T) {
	h := newHarness(t)

	// Requested scope that does not cover the resource -> 422 SCOPE_MISMATCH.
	badCover := fmt.Sprintf("scope_kind=project&tenant_id=%s&workspace_id=%s&project_id=%s", h.tenantA, h.wsA1, h.projA2)
	rec := h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA+"?"+badCover, humanP(h.memberA), `{"title":"x"}`, writeHeaders("scope-1", "3"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if h.callsFor("patchRequirement") != 0 {
		t.Error("patch handler ran on scope mismatch")
	}
	// Requested scope in another tenant -> 404 NOT_FOUND.
	otherTenant := fmt.Sprintf("scope_kind=tenant&tenant_id=%s", h.tenantB)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA+"?"+otherTenant, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	// Requested outer scope that covers the resource is accepted; the resource
	// scope remains authoritative for authorization.
	covering := fmt.Sprintf("scope_kind=tenant&tenant_id=%s", h.tenantA)
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA+"?"+covering, humanP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)

	// Sync retry: member lacks sync.retry (admin default), admin succeeds, and
	// the loader receives the {event} path param.
	retryPath := APIPrefix + "/sync/" + h.syncEvent + "/retry"
	rec = h.do(http.MethodPost, retryPath, humanP(h.memberA), `{}`, writeHeaders("sync-1", "0"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("syncRetry") != 0 {
		t.Error("sync retry handler ran for member")
	}
	rec = h.do(http.MethodPost, retryPath, humanP(h.adminA), `{}`, writeHeaders("sync-2", "0"))
	body := decodeSuccess(t, rec, http.StatusAccepted)
	if body["data"].(map[string]any)["event_id"] != h.syncEvent {
		t.Errorf("sync retry data = %#v", body["data"])
	}
	if h.callsFor("syncRetry") != 1 {
		t.Errorf("sync retry calls = %d", h.callsFor("syncRetry"))
	}
	// Unknown event id -> 404.
	rec = h.do(http.MethodPost, APIPrefix+"/sync/"+testUUID(t, 998)+"/retry", humanP(h.adminA), `{}`, writeHeaders("sync-3", "0"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)

	// Attachment list/detail entry checks.
	wsScope := Scope{Kind: ScopeKindWorkspace, TenantID: h.tenantA, WorkspaceID: h.wsA1}
	rec = h.do(http.MethodGet, APIPrefix+"/attachments?"+h.scopeQuery(wsScope), humanP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments?"+h.scopeQuery(wsScope), humanP(h.restrictedGuestA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments?"+h.scopeQuery(Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}), humanP(h.restrictedGuestA), "", nil)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+h.attachA, humanP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("getAttachment") != 1 {
		t.Fatalf("attachment detail calls = %d", h.callsFor("getAttachment"))
	}
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+h.attachA, humanP(h.outsiderB), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	rec = h.do(http.MethodGet, APIPrefix+"/attachments/"+h.attachA, humanP(h.restrictedGuestA), "", nil)
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	if h.callsFor("getAttachment") != 1 {
		t.Errorf("attachment detail ran for unauthorized callers: calls = %d", h.callsFor("getAttachment"))
	}

	// Pagination: default 50, max 500, cursor bound to filters.
	listPath := APIPrefix + "/templates?" + h.scopeQuery(h.projAScope())
	rec = h.do(http.MethodGet, listPath, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	item := body["items"].([]any)[0].(map[string]any)
	if item["limit"] != float64(50) || item["scope_kind"] != "project" || item["scope_key"] != h.projA || item["after_id"] != "" {
		t.Errorf("default page item = %#v", item)
	}
	cursor, _ := body["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("missing next_cursor")
	}

	rec = h.do(http.MethodGet, listPath+"&limit=10", humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["limit"] != float64(10) {
		t.Errorf("limit=10 not applied: %#v", body)
	}

	rec = h.do(http.MethodGet, listPath+"&limit=25&cursor="+cursor, humanP(h.memberA), "", nil)
	body = decodeSuccess(t, rec, http.StatusOK)
	item = body["items"].([]any)[0].(map[string]any)
	if item["limit"] != float64(25) || item["after_id"] != h.cursorNext {
		t.Errorf("second page item = %#v", item)
	}

	rec = h.do(http.MethodGet, listPath+"&limit=25&cursor="+cursor+"&view=all", humanP(h.memberA), "", nil)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Errorf("filter mismatch field = %q, want cursor", e.Field)
	}
	for _, raw := range []string{"limit=0", "limit=501", "limit=abc", "cursor=not-base64!"} {
		rec = h.do(http.MethodGet, listPath+"&"+raw, humanP(h.memberA), "", nil)
		assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	}
	rec = h.do(http.MethodGet, listPath+"&limit=500", humanP(h.memberA), "", nil)
	decodeSuccess(t, rec, http.StatusOK)
}
