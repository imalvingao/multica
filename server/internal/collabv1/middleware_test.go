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

type testScopePatchBody struct {
	Scope *Scope `json:"scope,omitempty"`
	Name  string `json:"name,omitempty"`
}

func (b *testScopePatchBody) RequestScope() *Scope { return b.Scope }

type testTransitionBody struct {
	To     string `json:"to"`
	Reason string `json:"reason,omitempty"`
}

func (b *testTransitionBody) TransitionTarget() string { return b.To }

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
	reqs     *stubRequirements
	contents *stubReleaseContent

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
	iterCompleted, iterCancelled          string
	iterPlan, iterRelated, iterSynced     string
	relPlan, tenantTemplate               string
}

func newHarness(t *testing.T) *testHarness {
	t.Helper()
	return newHarnessWith(t, nil, true)
}

// newHarnessWith mounts the same harness with an optional trusted gate config
// reader. withRequirements=false wires a nil RequirementReader to verify
// fail-closed behavior through the real Mount path.
func newHarnessWith(t *testing.T, gate GateConfigReader, withRequirements bool) *testHarness {
	t.Helper()
	h := &testHarness{
		t:                t,
		dir:              NewMemoryDirectory(),
		policies:         NewMemoryPolicyStore(),
		idem:             NewMemoryIdempotencyStore(),
		audit:            NewMemoryAuditSink(),
		reqs:             newStubRequirements(),
		contents:         newStubReleaseContent(),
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
		iterCompleted:    testUUID(t, 120),
		iterCancelled:    testUUID(t, 121),
		iterPlan:         testUUID(t, 122),
		iterRelated:      testUUID(t, 123),
		iterSynced:       testUUID(t, 124),
		relPlan:          testUUID(t, 125),
		tenantTemplate:   testUUID(t, 126),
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
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	h.resources[h.reqA] = &ResourceMeta{ID: h.reqA, Kind: "requirement", Subtype: "requirement", Scope: projAScope, State: "draft", Rev: 3, AllowedActions: []string{"requirement.update", "requirement.archive"}}
	h.resources[h.reqPriv] = &ResourceMeta{ID: h.reqPriv, Kind: "requirement", Subtype: "requirement", Scope: projPrivScope, State: "draft", Rev: 1}
	h.resources[h.reqB] = &ResourceMeta{ID: h.reqB, Kind: "requirement", Subtype: "requirement", Scope: projBScope, State: "draft", Rev: 1}
	h.resources[h.reqA2] = &ResourceMeta{ID: h.reqA2, Kind: "requirement", Subtype: "requirement", Scope: Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}, State: "draft", Rev: 2}
	h.resources[h.gateA] = &ResourceMeta{ID: h.gateA, Kind: "gate", Scope: projAScope, State: "pending", Rev: 5, AllowedActions: []string{"gate.vote"}}
	h.resources[h.accStage] = &ResourceMeta{ID: h.accStage, Kind: "acceptance", Subtype: AcceptanceKindStage, Scope: projAScope, State: "pending", Rev: 1, AllowedActions: []string{"acceptance.decide"}}
	h.resources[h.accFinal] = &ResourceMeta{ID: h.accFinal, Kind: "acceptance", Subtype: AcceptanceKindUserFinal, Scope: projAScope, State: "pending", Rev: 1, AllowedActions: []string{"acceptance.user_confirm"}}
	h.resources[h.syncEvent] = &ResourceMeta{ID: h.syncEvent, Kind: "sync_event", Scope: projAScope, State: "pending", Rev: 0}
	h.resources[h.attachA] = &ResourceMeta{ID: h.attachA, Kind: "attachment", Scope: projAScope, Rev: 1}
	h.resources[h.tenantTemplate] = &ResourceMeta{ID: h.tenantTemplate, Kind: "template", Scope: tenantScope, Rev: 1}
	h.resources[h.iterCompleted] = &ResourceMeta{ID: h.iterCompleted, Kind: "iteration", Scope: projAScope, State: IterationStatusCompleted, Rev: 4}
	h.resources[h.iterCancelled] = &ResourceMeta{ID: h.iterCancelled, Kind: "iteration", Scope: projAScope, State: IterationStatusCancelled, Rev: 2}
	h.resources[h.iterPlan] = &ResourceMeta{ID: h.iterPlan, Kind: "iteration", Scope: projAScope, State: IterationStatusPlan, Rev: 2}
	h.resources[h.iterRelated] = &ResourceMeta{ID: h.iterRelated, Kind: "iteration", Scope: projAScope, State: IterationStatusPlan, Rev: 2, RelatedScopes: []Scope{projPrivScope}}
	h.resources[h.iterSynced] = &ResourceMeta{ID: h.iterSynced, Kind: "iteration", Scope: projAScope, State: IterationStatusPlan, Rev: 2, Synced: true}
	h.resources[h.relPlan] = &ResourceMeta{ID: h.relPlan, Kind: "release", Scope: projAScope, State: ReleaseStatusPlan, Rev: 2}
	h.reqs.add(mustUUID(t, h.reqA), projAScope, "draft", 3, true)
	h.reqs.add(mustUUID(t, h.reqPriv), projPrivScope, "draft", 1, true)
	h.reqs.add(mustUUID(t, h.reqB), projBScope, "draft", 1, true)
	h.reqs.add(mustUUID(t, h.reqA2), Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}, "draft", 2, true)
	h.contents.add("change", mustUUID(t, h.reqA), projAScope, "draft", 3, PermChangeRead)
	h.contents.add("change", mustUUID(t, h.reqPriv), projPrivScope, "draft", 1, PermChangeRead)
	h.contents.add("change", mustUUID(t, h.reqB), projBScope, "draft", 1, PermChangeRead)
	h.contents.add("change", mustUUID(t, h.reqA2), Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}, "draft", 2, PermChangeRead)

	h.router = chi.NewRouter()
	var requirements RequirementReader
	if withRequirements {
		requirements = h.reqs
	}
	h.rt = Mount(h.router, Deps{
		Directory:      h.dir,
		Policies:       h.policies,
		Idempotency:    h.idem,
		Audit:          h.audit,
		GateConfig:     gate,
		Requirements:   requirements,
		ReleaseContent: h.contents,
	})
	h.registerRoutes()
	return h
}

func (h *testHarness) registerRoutes() {
	h.rt.RegisterEndpoint(http.MethodGet, "/templates", nil, nil, h.handleList("listTemplates"))
	h.rt.RegisterEndpoint(http.MethodGet, "/templates/{id}", h.load, nil, h.handleGet("getTemplate"))
	h.rt.RegisterEndpoint(http.MethodGet, "/attachments", nil, nil, h.handleList("listAttachments"))
	h.rt.RegisterEndpoint(http.MethodGet, "/attachments/{id}", h.load, nil, h.handleGet("getAttachment"))
	h.rt.RegisterEndpoint(http.MethodPost, "/requirements", nil, func() any { return &testCreateBody{} }, h.handleCreateRequirement)
	h.rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}", h.load, nil, h.handleGet("getRequirement"))
	h.rt.RegisterEndpoint(http.MethodPatch, "/requirements/{id}", h.load, func() any { return &testPatchBody{} }, h.handlePatchRequirement)
	h.rt.RegisterEndpoint(http.MethodPost, "/gates/{id}/vote", h.load, func() any { return &testVoteBody{} }, h.handleVote)
	h.rt.RegisterEndpoint(http.MethodPost, "/acceptances/{id}/decide", h.load, func() any { return &testDecisionBody{} }, h.handleDecide)
	h.rt.RegisterEndpoint(http.MethodPost, "/sync/{event}/retry", h.loadSyncEvent, nil, h.handleSyncRetry)
	h.rt.RegisterEndpoint(http.MethodPatch, "/iterations/{id}", h.load, func() any { return &testScopePatchBody{} }, h.handlePatchIteration)
	h.rt.RegisterEndpoint(http.MethodPost, "/iterations/{id}/transition", h.load, func() any { return &testTransitionBody{} }, h.handleIterationTransition)
	h.rt.RegisterEndpoint(http.MethodPatch, "/releases/{id}", h.load, func() any { return &testScopePatchBody{} }, h.handlePatchRelease)
	h.rt.RegisterEndpoint(http.MethodPost, "/releases/{id}/transition", h.load, func() any { return &testTransitionBody{} }, h.handleReleaseTransition)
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
	cp.RelatedScopes = append([]Scope(nil), res.RelatedScopes...)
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

func (h *testHarness) handlePatchIteration(w http.ResponseWriter, r *http.Request) {
	h.bump("patchIteration")
	res, _ := ResourceFromContext(r.Context())
	body := &testScopePatchBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	scopeKey := res.Scope.ScopeKey()
	if body.Scope != nil {
		scopeKey = body.Scope.ScopeKey()
	}
	WriteData(w, r, http.StatusOK, map[string]any{
		"id": res.ID, "name": body.Name, "scope": scopeKey, "rev": res.Rev,
	}, res.AllowedActions)
}

func (h *testHarness) handlePatchRelease(w http.ResponseWriter, r *http.Request) {
	h.bump("patchRelease")
	res, _ := ResourceFromContext(r.Context())
	body := &testScopePatchBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	scopeKey := res.Scope.ScopeKey()
	if body.Scope != nil {
		scopeKey = body.Scope.ScopeKey()
	}
	WriteData(w, r, http.StatusOK, map[string]any{
		"id": res.ID, "name": body.Name, "scope": scopeKey, "rev": res.Rev,
	}, res.AllowedActions)
}

func (h *testHarness) handleIterationTransition(w http.ResponseWriter, r *http.Request) {
	h.bump("transitionIteration")
	res, _ := ResourceFromContext(r.Context())
	body := &testTransitionBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, map[string]any{"id": res.ID, "state": body.To}, res.AllowedActions)
}

func (h *testHarness) handleReleaseTransition(w http.ResponseWriter, r *http.Request) {
	h.bump("transitionRelease")
	res, _ := ResourceFromContext(r.Context())
	body := &testTransitionBody{}
	if err := DecodeBody(r, body); err != nil {
		WriteError(w, r, err)
		return
	}
	WriteData(w, r, http.StatusOK, map[string]any{"id": res.ID, "state": body.To}, res.AllowedActions)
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
	assertError(t, rec, http.StatusForbidden, CodeDenied)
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

	// Without read permission a human-only object is hidden with 404 even when
	// the agent holds the human-only action grant.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 309), TenantID: h.tenantA, Scope: projA, Action: PermGateVote, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/gates/"+h.gateA+"/vote", taskP(h.agentA, h.taskA, h.memberA), `{"vote":"pass"}`, writeHeaders("vote-agent-no-read", "5"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	records := h.audit.Records()
	if len(records) == 0 || records[len(records)-1].ReasonCode != CodeNotFound || records[len(records)-1].Action != string(PermGateVote) {
		t.Errorf("no-read human-only audit = %+v", records)
	}
	if h.callsFor("vote") != 0 {
		t.Error("vote handler ran for agent without read permission")
	}

	// With read permission a human-only action rejects agents with 403 even
	// when explicitly granted.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 310), TenantID: h.tenantA, Scope: projA, Action: PermGateRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
		{ID: testUUID(t, 311), TenantID: h.tenantA, Scope: projA, Action: PermGateVote, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow},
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
	records = h.audit.Records()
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

	// Non-numeric and weak-prefix If-Match -> 400 INVALID_FIELD field=If-Match.
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"x"}`, writeHeaders("patch-key-4", "abc"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch {
		t.Errorf("invalid If-Match field = %q", e.Field)
	}
	rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), `{"title":"x"}`, writeHeaders("patch-key-weak", `W/"6"`))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != HeaderIfMatch || !strings.Contains(e.Message, "integer rev") {
		t.Errorf("weak If-Match error = %+v", e)
	}
	if h.callsFor("patchRequirement") != 3 {
		t.Errorf("weak If-Match ran handler: calls = %d", h.callsFor("patchRequirement"))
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

	// Without acceptance.read an agent sees 404 for both acceptance kinds; with
	// acceptance.read it is rejected with HUMAN_REQUIRED.
	h2 := newHarness(t)
	projA := h2.projAScope()
	h2.policies.Replace([]Policy{
		{ID: testUUID(t, 502), TenantID: h2.tenantA, Scope: projA, Action: PermAcceptanceDecide, SubjectKind: SubjectAgent, SubjectID: h2.agentA, Effect: EffectAllow},
		{ID: testUUID(t, 503), TenantID: h2.tenantA, Scope: projA, Action: PermAcceptanceUserConfirm, SubjectKind: SubjectAgent, SubjectID: h2.agentA, Effect: EffectAllow},
	})
	for _, id := range []string{h2.accStage, h2.accFinal} {
		rec = h2.do(http.MethodPost, APIPrefix+"/acceptances/"+id+"/decide", taskP(h2.agentA, h2.taskA, h2.memberA), `{"result":"passed"}`, writeHeaders("agent-acc-no-read-"+id, "1"))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
	}
	if h2.callsFor("decideStage") != 0 || h2.callsFor("decideFinal") != 0 {
		t.Errorf("agent acceptance handlers ran without read: stage=%d final=%d", h2.callsFor("decideStage"), h2.callsFor("decideFinal"))
	}
	h2.policies.Add(Policy{ID: testUUID(t, 504), TenantID: h2.tenantA, Scope: projA, Action: PermAcceptanceRead, SubjectKind: SubjectAgent, SubjectID: h2.agentA, Effect: EffectAllow})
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

func sameErrorShape(t *testing.T, a, b *httptest.ResponseRecorder) {
	t.Helper()
	var ea, eb Error
	if err := json.Unmarshal(a.Body.Bytes(), &ea); err != nil {
		t.Fatalf("decode error A: %v", err)
	}
	if err := json.Unmarshal(b.Body.Bytes(), &eb); err != nil {
		t.Fatalf("decode error B: %v", err)
	}
	if a.Code != b.Code || ea.Code != eb.Code || ea.Message != eb.Message || ea.Field != eb.Field || ea.Retryable != eb.Retryable {
		t.Errorf("responses differ:\nA: status=%d code=%s message=%q field=%q retryable=%v\nB: status=%d code=%s message=%q field=%q retryable=%v",
			a.Code, ea.Code, ea.Message, ea.Field, ea.Retryable,
			b.Code, eb.Code, eb.Message, eb.Field, eb.Retryable)
	}
}

func TestHTTPObjectVisibilityOrderingAndAudit(t *testing.T) {
	t.Run("no-read caller with mismatched scope returns 404 and audits", func(t *testing.T) {
		h := newHarness(t)
		h.policies.Add(Policy{ID: testUUID(t, 1001), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermRequirementRead, SubjectKind: SubjectUser, SubjectID: h.guestA, Effect: EffectDeny})
		badCover := fmt.Sprintf("scope_kind=project&tenant_id=%s&workspace_id=%s&project_id=%s", h.tenantA, h.wsA1, h.projA2)
		h.audit.Reset()
		rec := h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA+"?"+badCover, humanP(h.guestA), `{"title":"x"}`, writeHeaders("visibility-1", "3"))
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("patchRequirement") != 0 {
			t.Error("patch handler ran for caller without read permission")
		}
		last := lastAudit(t, h.audit)
		if last.Result != "denied" || last.ReasonCode != CodeNotFound || last.Action != string(PermRequirementUpdate) || last.TargetID != "" {
			t.Errorf("no-read mismatch audit = %+v", last)
		}
		if _, leaks := last.Metadata["requested_scope_kind"]; leaks {
			t.Errorf("no-read denial must not evaluate requested scope: %+v", last.Metadata)
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA+"?"+badCover, humanP(h.guestA), "", nil)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("getRequirement") != 0 {
			t.Error("get handler ran for caller without read permission")
		}
		last = lastAudit(t, h.audit)
		if last.Result != "denied" || last.ReasonCode != CodeNotFound || last.Action != string(PermRequirementRead) {
			t.Errorf("no-read GET audit = %+v", last)
		}
	})

	t.Run("visible object with mismatched scope returns 422 and audits", func(t *testing.T) {
		h := newHarness(t)
		badCover := fmt.Sprintf("scope_kind=project&tenant_id=%s&workspace_id=%s&project_id=%s", h.tenantA, h.wsA1, h.projA2)
		h.audit.Reset()
		rec := h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA+"?"+badCover, humanP(h.memberA), `{"title":"x"}`, writeHeaders("visibility-2", "3"))
		assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
		last := lastAudit(t, h.audit)
		if last.Result != "denied" || last.ReasonCode != CodeScopeMismatch || last.TargetID != h.reqA {
			t.Errorf("scope mismatch audit = %+v", last)
		}
		if last.Metadata["requested_scope_kind"] != string(ScopeKindProject) {
			t.Errorf("scope mismatch metadata = %+v", last.Metadata)
		}
	})

	t.Run("cross-tenant requested scope is audited under caller tenant", func(t *testing.T) {
		h := newHarness(t)
		headers := map[string]string{HeaderTenantID: h.tenantA}
		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA+"?scope_kind=tenant&tenant_id="+h.tenantB, humanP(h.memberA), "", headers)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last := lastAudit(t, h.audit)
		if last.TenantID != h.tenantA || last.Metadata["cross_tenant"] != true || last.ReasonCode != CodeNotFound {
			t.Errorf("cross-tenant object audit = %+v", last)
		}
		for k, v := range last.Metadata {
			if strings.Contains(fmt.Sprint(v), h.tenantB) {
				t.Errorf("audit metadata %q leaks foreign tenant identifier: %v", k, v)
			}
		}
		for _, r := range h.audit.Records() {
			if r.TenantID == h.tenantB {
				t.Errorf("record written under foreign tenant: %+v", r)
			}
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, APIPrefix+"/templates?scope_kind=tenant&tenant_id="+h.tenantB, humanP(h.memberA), "", headers)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("listTemplates") != 0 {
			t.Error("list handler ran for cross-tenant requested scope")
		}
		last = lastAudit(t, h.audit)
		if last.TenantID != h.tenantA || last.Metadata["cross_tenant"] != true || last.ReasonCode != CodeNotFound {
			t.Errorf("cross-tenant collection audit = %+v", last)
		}
	})

	t.Run("missing and hidden ids return identical responses and audits", func(t *testing.T) {
		h := newHarness(t)
		missingRequirement := testUUID(t, 1990)
		h.audit.Reset()
		hiddenRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, taskP(h.agentA, h.taskA, h.memberA), "", nil)
		hiddenLast := lastAudit(t, h.audit)
		h.audit.Reset()
		missingRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+missingRequirement, taskP(h.agentA, h.taskA, h.memberA), "", nil)
		missingLast := lastAudit(t, h.audit)
		assertError(t, hiddenRec, http.StatusNotFound, CodeNotFound)
		assertError(t, missingRec, http.StatusNotFound, CodeNotFound)
		sameErrorShape(t, hiddenRec, missingRec)
		for _, pair := range []struct {
			name      string
			hidden    AuditRecord
			missing   AuditRecord
			wantType  string
			wantActor string
		}{
			{"requirement", hiddenLast, missingLast, "requirement", h.agentA},
		} {
			if pair.hidden.TargetID != "" || pair.missing.TargetID != "" {
				t.Errorf("%s audit target ids must be desensitized: hidden=%q missing=%q", pair.name, pair.hidden.TargetID, pair.missing.TargetID)
			}
			if pair.hidden.TenantID != h.tenantA || pair.missing.TenantID != h.tenantA {
				t.Errorf("%s audit tenant hidden=%q missing=%q", pair.name, pair.hidden.TenantID, pair.missing.TenantID)
			}
			if pair.hidden.Result != "denied" || pair.missing.Result != "denied" ||
				pair.hidden.ReasonCode != CodeNotFound || pair.missing.ReasonCode != CodeNotFound ||
				pair.hidden.Action != string(PermRequirementRead) || pair.missing.Action != string(PermRequirementRead) ||
				pair.hidden.TargetType != pair.wantType || pair.missing.TargetType != pair.wantType ||
				pair.hidden.ActorID != pair.wantActor || pair.missing.ActorID != pair.wantActor {
				t.Errorf("%s audits differ in shape: hidden=%+v missing=%+v", pair.name, pair.hidden, pair.missing)
			}
			for _, key := range []string{"agent_id", "effective_user_id", "task_id"} {
				if pair.hidden.Metadata[key] != pair.missing.Metadata[key] {
					t.Errorf("%s metadata %q differs: hidden=%v missing=%v", pair.name, key, pair.hidden.Metadata[key], pair.missing.Metadata[key])
				}
			}
		}

		missingGate := testUUID(t, 1991)
		h.audit.Reset()
		hiddenGate := h.do(http.MethodPost, APIPrefix+"/gates/"+h.gateA+"/vote", taskP(h.agentA, h.taskA, h.memberA), `{"vote":"pass"}`, writeHeaders("visibility-gate-hidden", "5"))
		hiddenGateLast := lastAudit(t, h.audit)
		h.audit.Reset()
		missingGateRec := h.do(http.MethodPost, APIPrefix+"/gates/"+missingGate+"/vote", taskP(h.agentA, h.taskA, h.memberA), `{"vote":"pass"}`, writeHeaders("visibility-gate-missing", "5"))
		missingGateLast := lastAudit(t, h.audit)
		assertError(t, hiddenGate, http.StatusNotFound, CodeNotFound)
		assertError(t, missingGateRec, http.StatusNotFound, CodeNotFound)
		sameErrorShape(t, hiddenGate, missingGateRec)
		if h.callsFor("vote") != 0 {
			t.Error("vote handler ran for hidden or missing gate")
		}
		if hiddenGateLast.Action != string(PermGateVote) || missingGateLast.Action != string(PermGateVote) ||
			hiddenGateLast.ReasonCode != CodeNotFound || missingGateLast.ReasonCode != CodeNotFound ||
			hiddenGateLast.TargetType != "gate" || missingGateLast.TargetType != "gate" {
			t.Errorf("gate audits hidden=%+v missing=%+v", hiddenGateLast, missingGateLast)
		}
	})
}

func TestHTTPIterationTransitionDynamicAuthorization(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
	transition := func(id, key, ifMatch, to string) *httptest.ResponseRecorder {
		return h.do(http.MethodPost, APIPrefix+"/iterations/"+id+"/transition", humanP(h.memberA), jsonBody(map[string]any{"to": to, "reason": "workflow check"}), writeHeaders(key, ifMatch))
	}

	// A caller holding only iteration.update cannot reopen a terminal state.
	h.audit.Reset()
	rec := transition(h.iterCompleted, "reopen-update-only", "4", IterationStatusInProgress)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("transitionIteration") != 0 {
		t.Fatalf("transition handler ran for update-only member")
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeDenied || last.Action != string(PermIterationReopen) {
		t.Errorf("update-only reopen audit = %+v", last)
	}

	// The same rule applies to cancelled iterations.
	rec = transition(h.iterCancelled, "reopen-cancelled-update-only", "2", IterationStatusPlan)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("transitionIteration") != 0 {
		t.Fatalf("transition handler ran for cancelled update-only member")
	}

	// A caller with read + explicit reopen but no iteration.update enters the
	// handler because the guard replaces the static key before replay.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1500), TenantID: h.tenantA, Scope: tenantScope, Action: PermIterationUpdate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
		{ID: testUUID(t, 1501), TenantID: h.tenantA, Scope: projA, Action: PermIterationReopen, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = transition(h.iterCompleted, "reopen-read-only", "4", IterationStatusInProgress)
	body := decodeSuccess(t, rec, http.StatusOK)
	if body["data"].(map[string]any)["state"] != IterationStatusInProgress {
		t.Errorf("reopen response = %#v", body["data"])
	}
	if h.callsFor("transitionIteration") != 1 {
		t.Fatalf("reopen handler calls = %d, want 1", h.callsFor("transitionIteration"))
	}
	records := h.audit.Records()
	sawAuthorized, sawApplied := false, false
	for _, record := range records {
		if record.Action != string(PermIterationReopen) || record.Result != "success" {
			continue
		}
		switch record.Metadata["phase"] {
		case "authorized":
			sawAuthorized = true
			if _, hasReopen := record.Metadata["reopen"]; hasReopen {
				t.Errorf("authorization audit claimed reopen applied: %+v", record.Metadata)
			}
		case "applied":
			sawApplied = true
		}
	}
	if !sawAuthorized || !sawApplied {
		t.Errorf("reopen audit phases authorized=%v applied=%v records=%+v", sawAuthorized, sawApplied, records)
	}
	last = lastAudit(t, h.audit)
	if last.Result != "success" || last.Action != string(PermIterationReopen) || last.Metadata["phase"] != "applied" ||
		last.Metadata["from_state"] != IterationStatusCompleted || last.Metadata["to_state"] != IterationStatusInProgress || last.Metadata["reopen"] != true {
		t.Errorf("applied reopen audit = %+v", last)
	}

	// The original delegation still replays while authorized.
	rec = transition(h.iterCompleted, "reopen-read-only", "4", IterationStatusInProgress)
	decodeSuccess(t, rec, http.StatusOK)
	if rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("authorized replay header = %q, want true", rec.Header().Get(HeaderReplayed))
	}
	if h.callsFor("transitionIteration") != 1 {
		t.Errorf("authorized replay re-ran handler: calls = %d", h.callsFor("transitionIteration"))
	}

	// Explicit deny wins over the explicit allow even though the member still
	// has default iteration.update; revocation also blocks idempotency replay.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1501), TenantID: h.tenantA, Scope: projA, Action: PermIterationReopen, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
		{ID: testUUID(t, 1502), TenantID: h.tenantA, Scope: tenantScope, Action: PermIterationReopen, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
	})
	h.audit.Reset()
	rec = transition(h.iterCompleted, "reopen-deny", "4", IterationStatusInProgress)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("transitionIteration") != 1 {
		t.Errorf("deny-wins reopen ran handler: calls = %d", h.callsFor("transitionIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.Action != string(PermIterationReopen) || last.ReasonCode != CodeDenied {
		t.Errorf("deny-wins reopen audit = %+v", last)
	}
	rec = transition(h.iterCompleted, "reopen-read-only", "4", IterationStatusInProgress)
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("revoked reopen unexpectedly replayed cached response")
	}
	if h.callsFor("transitionIteration") != 1 {
		t.Errorf("revoked replay re-ran handler: calls = %d", h.callsFor("transitionIteration"))
	}

	// Admin defaults can reopen cancelled iterations too, with applied audit.
	h.policies.Replace(nil)
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+h.iterCancelled+"/transition", humanP(h.adminA), jsonBody(map[string]any{"to": IterationStatusPlan, "reason": "rollover"}), writeHeaders("reopen-admin-cancelled", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("transitionIteration") != 2 {
		t.Errorf("admin cancelled reopen calls = %d, want 2", h.callsFor("transitionIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Metadata["phase"] != "applied" || last.Metadata["from_state"] != IterationStatusCancelled || last.Metadata["to_state"] != IterationStatusPlan || last.Metadata["reopen"] != true {
		t.Errorf("cancelled applied reopen audit = %+v", last)
	}

	// Release transitions keep the static release.update key for member defaults.
	rec = h.do(http.MethodPost, APIPrefix+"/releases/"+h.relPlan+"/transition", humanP(h.memberA), jsonBody(map[string]any{"to": ReleaseStatusInDevelopment}), writeHeaders("release-transition-1", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("transitionRelease") != 1 {
		t.Errorf("release transition calls = %d, want 1", h.callsFor("transitionRelease"))
	}
}

func TestHTTPIterationReopenStaleRevIsNotApplied(t *testing.T) {
	h := newHarness(t)
	body := jsonBody(map[string]any{"to": IterationStatusInProgress, "reason": "stale rev"})
	headers := writeHeaders("reopen-stale-rev", "1")
	h.audit.Reset()
	rec := h.do(http.MethodPost, APIPrefix+"/iterations/"+h.iterCompleted+"/transition", humanP(h.adminA), body, headers)
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	if h.callsFor("transitionIteration") != 0 {
		t.Fatalf("stale rev transition handler calls = %d, want 0", h.callsFor("transitionIteration"))
	}
	records := h.audit.Records()
	sawAuthorized := false
	for _, record := range records {
		if record.Action != string(PermIterationReopen) || record.Result != "success" {
			continue
		}
		if record.Metadata["phase"] == "applied" || record.Metadata["reopen"] == true {
			t.Errorf("stale rev was recorded as an applied reopen: %+v", record)
		}
		if record.Metadata["phase"] == "authorized" {
			sawAuthorized = true
		}
	}
	if !sawAuthorized {
		t.Errorf("stale rev did not record authorization phase: %+v", records)
	}

	// The failed If-Match released the key, so retrying with the current rev
	// succeeds and records the applied reopen outcome.
	headers = writeHeaders("reopen-stale-rev", "4")
	rec = h.do(http.MethodPost, APIPrefix+"/iterations/"+h.iterCompleted+"/transition", humanP(h.adminA), body, headers)
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("transitionIteration") != 1 {
		t.Errorf("retry transition handler calls = %d, want 1", h.callsFor("transitionIteration"))
	}
	last := lastAudit(t, h.audit)
	if last.Result != "success" || last.Metadata["phase"] != "applied" || last.Metadata["reopen"] != true || last.Metadata["from_state"] != IterationStatusCompleted || last.Metadata["to_state"] != IterationStatusInProgress {
		t.Errorf("retry applied audit = %+v", last)
	}
}

func TestHTTPScopeChangeAuthorizationAndLock(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	projB := Scope{Kind: ScopeKindProject, TenantID: h.tenantB, WorkspaceID: h.wsB1, ProjectID: h.projB}
	body := jsonBody(map[string]any{"scope": projA2, "name": "moved"})

	// The PATCH body scope is the target new scope (even when the DTO also
	// implements ScopedRequest); a same-tenant project move succeeds for admin.
	h.audit.Reset()
	rec := h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.adminA), body, writeHeaders("scope-admin-iteration", "2"))
	bodyResp := decodeSuccess(t, rec, http.StatusOK)
	if bodyResp["data"].(map[string]any)["scope"] != projA2.ScopeKey() {
		t.Errorf("scope change response = %#v", bodyResp["data"])
	}
	if h.callsFor("patchIteration") != 1 {
		t.Fatalf("iteration patch calls = %d, want 1", h.callsFor("patchIteration"))
	}
	last := lastAudit(t, h.audit)
	if last.Result != "success" || last.Action != string(PermIterationScopeChange) || last.Metadata["phase"] != "applied" ||
		last.Metadata["old_scope"] != projA.ScopeKey() || last.Metadata["new_scope"] != projA2.ScopeKey() || last.Metadata["related_count"] != 0 {
		t.Errorf("applied iteration scope change audit = %+v", last)
	}
	sawAuthorized := false
	for _, record := range h.audit.Records() {
		if record.Action == string(PermIterationScopeChange) && record.Result == "success" && record.Metadata["phase"] == "authorized" {
			sawAuthorized = true
		}
	}
	if !sawAuthorized {
		t.Errorf("iteration scope change missing authorized audit: %+v", h.audit.Records())
	}

	// Release scope changes use release.scope_change through the same guard.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+h.relPlan, humanP(h.adminA), body, writeHeaders("scope-admin-release", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("patchRelease") != 1 {
		t.Fatalf("release patch calls = %d, want 1", h.callsFor("patchRelease"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermReleaseScopeChange) || last.Metadata["phase"] != "applied" || last.Metadata["old_scope"] != projA.ScopeKey() || last.Metadata["new_scope"] != projA2.ScopeKey() {
		t.Errorf("applied release scope change audit = %+v", last)
	}

	// Release scope changes also require release.scope_change on the new side.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1505), TenantID: h.tenantA, Scope: projA, Action: PermReleaseScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+h.relPlan, humanP(h.memberA), body, writeHeaders("scope-release-member-old-only", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("patchRelease") != 1 {
		t.Errorf("release missing new-side scope change ran handler: calls = %d", h.callsFor("patchRelease"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermReleaseScopeChange) || last.Result != "denied" {
		t.Errorf("release missing new-side audit = %+v", last)
	}
	h.policies.Replace(nil)

	// Release scope changes enforce edge coverage and the post-sync lock too.
	projPriv := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projPriv}
	h.resources[h.relPlan].RelatedScopes = []Scope{projPriv}
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+h.relPlan, humanP(h.adminA), body, writeHeaders("scope-release-edge", "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if h.callsFor("patchRelease") != 1 {
		t.Errorf("release uncovered-edge change ran handler: calls = %d", h.callsFor("patchRelease"))
	}
	h.resources[h.relPlan].RelatedScopes = nil
	h.resources[h.relPlan].Synced = true
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/releases/"+h.relPlan, humanP(h.adminA), body, writeHeaders("scope-release-synced", "2"))
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "scope" {
		t.Errorf("release synced lock field = %q, want scope", e.Field)
	}
	if h.callsFor("patchRelease") != 1 {
		t.Errorf("release synced scope change ran handler: calls = %d", h.callsFor("patchRelease"))
	}
	h.resources[h.relPlan].Synced = false

	// Scope change requires the primary iteration.update key in addition to
	// scope_change: denying update blocks even when both scope_change sides
	// are allowed.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1510), TenantID: h.tenantA, Scope: projA, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
		{ID: testUUID(t, 1511), TenantID: h.tenantA, Scope: projA2, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
		{ID: testUUID(t, 1513), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermIterationUpdate, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.memberA), body, writeHeaders("scope-member-no-update", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("patchIteration") != 1 {
		t.Errorf("no-update scope change ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationUpdate) || last.Result != "denied" || last.ReasonCode != CodeDenied {
		t.Errorf("no-update scope change audit = %+v", last)
	}

	// Missing either side of scope_change authorization is denied: old only,
	// then new only, then both sides allowed.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1510), TenantID: h.tenantA, Scope: projA, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.memberA), body, writeHeaders("scope-member-old-only", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("patchIteration") != 1 {
		t.Errorf("old-only scope change ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationScopeChange) || last.Result != "denied" || last.ReasonCode != CodeDenied {
		t.Errorf("old-only scope change audit = %+v", last)
	}

	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1511), TenantID: h.tenantA, Scope: projA2, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.memberA), body, writeHeaders("scope-member-new-only", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if h.callsFor("patchIteration") != 1 {
		t.Errorf("new-only scope change ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationScopeChange) || last.Result != "denied" || last.ReasonCode != CodeDenied {
		t.Errorf("new-only scope change audit = %+v", last)
	}

	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1510), TenantID: h.tenantA, Scope: projA, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
		{ID: testUUID(t, 1511), TenantID: h.tenantA, Scope: projA2, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectAllow},
	})
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.memberA), body, writeHeaders("scope-member-both", "2"))
	decodeSuccess(t, rec, http.StatusOK)
	if h.callsFor("patchIteration") != 2 {
		t.Fatalf("member scope change calls = %d, want 2", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationScopeChange) || last.Metadata["phase"] != "applied" {
		t.Errorf("member applied scope change audit = %+v", last)
	}

	// Authorization runs before replay: revoking scope_change rejects reuse of
	// the successful idempotency key instead of replaying the cached response.
	h.policies.Replace([]Policy{
		{ID: testUUID(t, 1512), TenantID: h.tenantA, Scope: projA, Action: PermIterationScopeChange, SubjectKind: SubjectUser, SubjectID: h.memberA, Effect: EffectDeny},
	})
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.memberA), body, writeHeaders("scope-member-both", "2"))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("revoked scope_change unexpectedly replayed cached response")
	}
	if h.callsFor("patchIteration") != 2 {
		t.Errorf("revoked scope change replay ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	h.policies.Replace(nil)

	// Associated edge scopes must remain covered by the new scope.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterRelated, humanP(h.adminA), body, writeHeaders("scope-related-uncovered", "2"))
	assertError(t, rec, http.StatusUnprocessableEntity, CodeScopeMismatch)
	if h.callsFor("patchIteration") != 2 {
		t.Errorf("uncovered-edge scope change ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationScopeChange) || last.ReasonCode != CodeScopeMismatch || last.Metadata["relation"] != "edge" {
		t.Errorf("uncovered-edge scope change audit = %+v", last)
	}

	// Synced records are locked after old-scope authorization and same-tenant
	// validation.
	h.audit.Reset()
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterSynced, humanP(h.adminA), body, writeHeaders("scope-synced", "2"))
	e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "scope" {
		t.Errorf("synced lock field = %q, want scope", e.Field)
	}
	if h.callsFor("patchIteration") != 2 {
		t.Errorf("synced scope change ran handler: calls = %d", h.callsFor("patchIteration"))
	}
	last = lastAudit(t, h.audit)
	if last.Action != string(PermIterationScopeChange) || last.ReasonCode != CodeInvalidField || last.Metadata["locked"] != true || last.Metadata["synced"] != true {
		t.Errorf("synced scope change audit = %+v", last)
	}

	// Same-tenant validation precedes the sync lock: a cross-tenant new scope
	// returns 404 and the audit contains no foreign identifiers.
	h.audit.Reset()
	crossBody := jsonBody(map[string]any{"scope": projB, "name": "cross"})
	rec = h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterSynced, humanP(h.adminA), crossBody, writeHeaders("scope-synced-cross", "2"))
	assertError(t, rec, http.StatusNotFound, CodeNotFound)
	last = lastAudit(t, h.audit)
	if last.TenantID != h.tenantA || last.Metadata["cross_tenant"] != true || last.ReasonCode != CodeNotFound {
		t.Errorf("cross-tenant scope change audit = %+v", last)
	}
	for k, v := range last.Metadata {
		s := fmt.Sprint(v)
		for _, foreign := range []string{h.tenantB, h.wsB1, h.projB} {
			if strings.Contains(s, foreign) {
				t.Errorf("cross-tenant scope change metadata %q leaks foreign identifier: %v", k, v)
			}
		}
	}
}

func TestHTTPScopeChangeStaleRevIsNotApplied(t *testing.T) {
	h := newHarness(t)
	projA2 := Scope{Kind: ScopeKindProject, TenantID: h.tenantA, WorkspaceID: h.wsA1, ProjectID: h.projA2}
	body := jsonBody(map[string]any{"scope": projA2, "name": "stale"})
	h.audit.Reset()
	rec := h.do(http.MethodPatch, APIPrefix+"/iterations/"+h.iterPlan, humanP(h.adminA), body, writeHeaders("scope-stale-rev", "1"))
	assertError(t, rec, http.StatusConflict, CodeRevConflict)
	if h.callsFor("patchIteration") != 0 {
		t.Fatalf("stale scope change handler calls = %d, want 0", h.callsFor("patchIteration"))
	}
	sawAuthorized := false
	for _, record := range h.audit.Records() {
		if record.Action != string(PermIterationScopeChange) || record.Result != "success" {
			continue
		}
		if record.Metadata["phase"] == "applied" {
			t.Errorf("stale scope change was recorded as applied: %+v", record)
		}
		if record.Metadata["phase"] == "authorized" {
			sawAuthorized = true
		}
	}
	if !sawAuthorized {
		t.Errorf("stale scope change missing authorized audit: %+v", h.audit.Records())
	}
}

func sameAuditShapeExceptTarget(t *testing.T, a, b AuditRecord) {
	t.Helper()
	if a.Category != b.Category || a.Action != b.Action || a.ActorType != b.ActorType || a.ActorID != b.ActorID ||
		a.TargetType != b.TargetType || a.Result != b.Result || a.ReasonCode != b.ReasonCode || a.TenantID != b.TenantID ||
		a.WorkspaceID != b.WorkspaceID || a.ProjectID != b.ProjectID || a.TargetID != b.TargetID {
		t.Errorf("audit records differ in shape:\nA=%+v\nB=%+v", a, b)
	}
	if len(a.Metadata) != len(b.Metadata) {
		t.Errorf("audit metadata keys differ: A=%+v B=%+v", a.Metadata, b.Metadata)
	}
	for k, av := range a.Metadata {
		bv, ok := b.Metadata[k]
		if !ok {
			t.Errorf("audit metadata key %q missing from second record: A=%+v B=%+v", k, a.Metadata, b.Metadata)
		}
		if fmt.Sprint(av) != fmt.Sprint(bv) {
			t.Errorf("audit metadata %q differs: A=%v B=%v", k, av, bv)
		}
	}
}

func TestHTTPObjectVisibilityDelegationAndRestrictedGuest(t *testing.T) {
	t.Run("delegation-limited agent missing and hidden ids return identical 404 and audits", func(t *testing.T) {
		h := newHarness(t)
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
		h.policies.Add(Policy{ID: testUUID(t, 1600), TenantID: h.tenantA, Scope: tenantScope, Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
		missingID := testUUID(t, 1992)
		agent := taskP(h.agentA, h.taskA, h.memberA)

		h.audit.Reset()
		hiddenRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA2, agent, "", nil)
		hiddenLast := lastAudit(t, h.audit)
		h.audit.Reset()
		missingRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+missingID, agent, "", nil)
		missingLast := lastAudit(t, h.audit)

		assertError(t, hiddenRec, http.StatusNotFound, CodeNotFound)
		assertError(t, missingRec, http.StatusNotFound, CodeNotFound)
		sameErrorShape(t, hiddenRec, missingRec)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("get handler ran for delegation-hidden or missing requirement: calls = %d", h.callsFor("getRequirement"))
		}
		if hiddenLast.TargetID != "" || missingLast.TargetID != "" {
			t.Errorf("audit target ids must be desensitized: hidden=%q missing=%q", hiddenLast.TargetID, missingLast.TargetID)
		}
		sameAuditShapeExceptTarget(t, hiddenLast, missingLast)
		if hiddenLast.Metadata["agent_id"] != h.agentA || hiddenLast.Metadata["effective_user_id"] != h.memberA || hiddenLast.Metadata["task_id"] != h.taskA {
			t.Errorf("delegation audit metadata = %+v", hiddenLast.Metadata)
		}
	})

	t.Run("restricted guest tenant-level missing and hidden ids return identical 404 and audits", func(t *testing.T) {
		h := newHarness(t)
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}
		missingID := testUUID(t, 1993)
		headers := map[string]string{HeaderTenantID: h.tenantA}

		h.audit.Reset()
		hiddenRec := h.do(http.MethodGet, APIPrefix+"/templates/"+h.tenantTemplate, humanP(h.restrictedGuestA), "", headers)
		hiddenLast := lastAudit(t, h.audit)
		h.audit.Reset()
		missingRec := h.do(http.MethodGet, APIPrefix+"/templates/"+missingID, humanP(h.restrictedGuestA), "", headers)
		missingLast := lastAudit(t, h.audit)

		assertError(t, hiddenRec, http.StatusNotFound, CodeNotFound)
		assertError(t, missingRec, http.StatusNotFound, CodeNotFound)
		sameErrorShape(t, hiddenRec, missingRec)
		if h.callsFor("getTemplate") != 0 {
			t.Errorf("template get handler ran for restricted guest: calls = %d", h.callsFor("getTemplate"))
		}
		if hiddenLast.TargetID != "" || missingLast.TargetID != "" {
			t.Errorf("template audit target ids must be desensitized: hidden=%q missing=%q", hiddenLast.TargetID, missingLast.TargetID)
		}
		sameAuditShapeExceptTarget(t, hiddenLast, missingLast)
		if hiddenLast.Action != string(PermTemplateRead) || hiddenLast.TargetType != "template" {
			t.Errorf("template hidden audit = %+v", hiddenLast)
		}

		// Collection-level restricted guest denial remains 403 DENIED.
		rec := h.do(http.MethodGet, APIPrefix+"/templates?"+h.scopeQuery(tenantScope), humanP(h.restrictedGuestA), "", nil)
		assertError(t, rec, http.StatusForbidden, CodeDenied)

		// A readable object whose caller lacks the action permission remains 403.
		h.audit.Reset()
		rec = h.do(http.MethodPatch, APIPrefix+"/requirements/"+h.reqA, humanP(h.guestA), `{"title":"guest update"}`, writeHeaders("guest-object-update", "3"))
		assertError(t, rec, http.StatusForbidden, CodeDenied)
		if h.callsFor("patchRequirement") != 0 {
			t.Errorf("guest object update ran handler: calls = %d", h.callsFor("patchRequirement"))
		}
		last := lastAudit(t, h.audit)
		if last.Result != "denied" || last.ReasonCode != CodeDenied || last.TargetID != h.reqA {
			t.Errorf("readable action denial audit = %+v", last)
		}
	})
}

func assertAuditHasNoIdentifiers(t *testing.T, rec AuditRecord, foreign ...string) {
	t.Helper()
	values := []string{rec.TenantID, rec.WorkspaceID, rec.ProjectID, rec.TargetID}
	for _, v := range rec.Metadata {
		values = append(values, fmt.Sprint(v))
	}
	for _, id := range foreign {
		for _, value := range values {
			if strings.Contains(value, id) {
				t.Errorf("audit record leaks identifier %q in %q: %+v", id, value, rec)
			}
		}
	}
}

func assertDesensitizedAudit(t *testing.T, rec AuditRecord, category, tenantID, action, reasonCode, method, route string) {
	t.Helper()
	if rec.Category != category || rec.TenantID != tenantID {
		t.Errorf("audit identity = category=%q tenant=%q, want %q/%q: %+v", rec.Category, rec.TenantID, category, tenantID, rec)
	}
	if rec.WorkspaceID != "" || rec.ProjectID != "" || rec.TargetID != "" {
		t.Errorf("audit carries target/scope identifiers: %+v", rec)
	}
	if rec.ActorID == "" || rec.Action != action || rec.Result != "denied" || rec.ReasonCode != reasonCode || rec.RequestID == "" {
		t.Errorf("audit core fields = %+v, want action=%q reason=%q denied with actor/request id", rec, action, reasonCode)
	}
	if rec.Metadata["method"] != method || rec.Metadata["path"] != route {
		t.Errorf("audit route metadata = method=%v path=%v, want %s %s", rec.Metadata["method"], rec.Metadata["path"], method, route)
	}
}

func TestMemoryDirectoryCallerTenantResolution(t *testing.T) {
	d := NewMemoryDirectory()
	tenantA := testUUID(t, 1)
	tenantB := testUUID(t, 2)
	tenantC := testUUID(t, 3)
	bothUser := testUUID(t, 20)
	onlyB := testUUID(t, 21)
	removedA := testUUID(t, 23)
	noTenant := testUUID(t, 22)
	platformAdmin := testUUID(t, 24)
	d.AddTenant(TenantRecord{ID: tenantA})
	d.AddTenant(TenantRecord{ID: tenantB})
	d.AddTenant(TenantRecord{ID: tenantC})
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: bothUser, Role: "member"})
	d.AddMembership(MembershipRecord{TenantID: tenantB, UserID: bothUser, Role: "member"})
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: onlyB, Role: "member", Status: "removed"})
	d.AddMembership(MembershipRecord{TenantID: tenantB, UserID: onlyB, Role: "member"})
	d.AddMembership(MembershipRecord{TenantID: tenantA, UserID: removedA, Role: "member", Status: "left"})
	d.AddPlatformAdmin(platformAdmin)

	resolve := func(userID, hint string) (Identity, *Error) {
		return d.ResolveIdentity(context.Background(), middleware.Principal{CredentialType: middleware.CredentialSessionBearer, UserID: userID}, hint)
	}

	// Multiple valid memberships without a verified hint are ambiguous: never
	// pick the first tenant.
	id, err := resolve(bothUser, "")
	if err == nil || err.Status != http.StatusBadRequest || err.Code != CodeInvalidField || err.Field != HeaderTenantID {
		t.Fatalf("multi-membership no hint = %+v, want 400 INVALID_FIELD field=X-Tenant-ID", err)
	}
	if err.resolution == nil || !err.resolution.security || err.resolution.reason != "tenant_ambiguous" || err.resolution.field != HeaderTenantID {
		t.Errorf("multi-membership ambiguity metadata = %+v", err.resolution)
	}
	if id.TenantID != "" || id.UserID != bothUser {
		t.Errorf("multi-membership no hint identity = %+v", id)
	}

	// A verified membership hint selects the caller's tenant.
	if id, err := resolve(bothUser, tenantB); err != nil || id.TenantID != tenantB {
		t.Errorf("valid membership hint = %+v, %+v; want tenant %q", id, err, tenantB)
	}
	// An unverified hint when multiple memberships exist is rejected without
	// picking a tenant.
	id, err = resolve(bothUser, tenantC)
	if err == nil || err.Status != http.StatusBadRequest || err.Code != CodeInvalidField || err.Field != HeaderTenantID {
		t.Fatalf("unverified hint with multiple memberships = %+v, want 400 INVALID_FIELD field=X-Tenant-ID", err)
	}
	if err.resolution == nil || !err.resolution.security || !err.resolution.unverifiedSelection || err.resolution.reason != "tenant_hint_unverified" || err.resolution.field != HeaderTenantID {
		t.Errorf("multi-membership unverified hint metadata = %+v", err.resolution)
	}
	if id.TenantID != "" {
		t.Errorf("unverified multi-membership hint tenant = %q, want empty", id.TenantID)
	}

	// Removed memberships do not participate: a unique active membership
	// resolves automatically, and a conflicting hint is a cross-tenant 404
	// under the known caller tenant.
	if id, err := resolve(onlyB, ""); err != nil || id.TenantID != tenantB {
		t.Errorf("unique active membership = %+v, %+v; want tenant %q", id, err, tenantB)
	}
	id, err = resolve(onlyB, tenantA)
	if err == nil || err.Status != http.StatusNotFound || err.Code != CodeNotFound {
		t.Fatalf("conflicting hint for unique caller = %+v, want 404 NOT_FOUND", err)
	}
	if id.TenantID != tenantB {
		t.Errorf("conflicting hint partial identity tenant = %q, want known caller %q", id.TenantID, tenantB)
	}
	if err.resolution == nil || !err.resolution.crossTenant || !err.resolution.unverifiedSelection || err.resolution.reason != "tenant_hint_unverified" || err.resolution.field != HeaderTenantID {
		t.Errorf("conflicting hint metadata = %+v", err.resolution)
	}

	// No valid membership is denied; no tenant is fabricated.
	id, err = resolve(removedA, "")
	if err == nil || err.Status != http.StatusForbidden || err.Code != CodeDenied {
		t.Fatalf("no active membership = %+v, want 403 DENIED", err)
	}
	if err.resolution == nil || !err.resolution.security || err.resolution.reason != "tenant_unresolved" {
		t.Errorf("unresolved membership metadata = %+v", err.resolution)
	}
	if id.TenantID != "" {
		t.Errorf("unresolved membership tenant = %q, want empty", id.TenantID)
	}
	id, err = resolve(noTenant, tenantA)
	if err == nil || err.Status != http.StatusForbidden || err.Code != CodeDenied {
		t.Fatalf("no membership with hint = %+v, want 403 DENIED", err)
	}
	if err.resolution == nil || !err.resolution.security || !err.resolution.unverifiedSelection || err.resolution.reason != "tenant_unresolved" || err.resolution.field != HeaderTenantID {
		t.Errorf("no membership with hint metadata = %+v", err.resolution)
	}
	if id.TenantID != "" {
		t.Errorf("no membership with hint tenant = %q, want empty", id.TenantID)
	}

	// A platform administrator without an active membership keeps an
	// independent audit identity and does not inherit a target tenant.
	id, err = resolve(platformAdmin, tenantA)
	if err != nil || !id.PlatformAdmin || id.TenantID != "" {
		t.Errorf("platform admin resolution = %+v, %+v; want platform admin with empty tenant", id, err)
	}
}

func TestHTTPTenantResolutionWithoutOrForgedHeader(t *testing.T) {
	t.Run("no header cross-tenant requested scope audits under caller tenant", func(t *testing.T) {
		h := newHarness(t)
		path := APIPrefix + "/requirements/" + h.reqA + "?scope_kind=tenant&tenant_id=" + h.tenantB
		h.audit.Reset()
		rec := h.do(http.MethodGet, path, humanP(h.memberA), "", nil)
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("get handler ran for cross-tenant requested scope: calls = %d", h.callsFor("getRequirement"))
		}
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true || last.Metadata["scope_kind"] != "tenant" {
			t.Errorf("cross-tenant requested scope audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("response trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB, h.reqA)
	})

	t.Run("no header cross-tenant human access audits under caller tenant", func(t *testing.T) {
		h := newHarness(t)
		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(h.outsiderB), "", nil)
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("get handler ran for cross-tenant caller: calls = %d", h.callsFor("getRequirement"))
		}
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantB, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true {
			t.Errorf("cross-tenant human audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("response trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantA, h.wsA1, h.projA, h.reqA)
	})

	t.Run("no header loader miss and hidden object share target desensitization", func(t *testing.T) {
		h := newHarness(t)
		missingID := testUUID(t, 1995)
		h.audit.Reset()
		hiddenRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqPriv, humanP(h.memberA), "", nil)
		hiddenLast := lastAudit(t, h.audit)
		h.audit.Reset()
		missingRec := h.do(http.MethodGet, APIPrefix+"/requirements/"+missingID, humanP(h.memberA), "", nil)
		missingLast := lastAudit(t, h.audit)
		e := assertError(t, hiddenRec, http.StatusNotFound, CodeNotFound)
		assertError(t, missingRec, http.StatusNotFound, CodeNotFound)
		sameErrorShape(t, hiddenRec, missingRec)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("get handler ran for hidden or missing requirement: calls = %d", h.callsFor("getRequirement"))
		}
		sameAuditShapeExceptTarget(t, hiddenLast, missingLast)
		assertDesensitizedAudit(t, hiddenLast, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		assertDesensitizedAudit(t, missingLast, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if hiddenLast.TargetID != "" || missingLast.TargetID != "" {
			t.Errorf("hidden/missing target ids must be empty: hidden=%q missing=%q", hiddenLast.TargetID, missingLast.TargetID)
		}
		if hiddenLast.Metadata["scope_kind"] != "tenant" || missingLast.Metadata["scope_kind"] != "tenant" {
			t.Errorf("hidden/missing scope metadata = hidden=%+v missing=%+v", hiddenLast.Metadata, missingLast.Metadata)
		}
		if e.TraceID != hiddenLast.RequestID {
			t.Errorf("hidden response trace_id %q != audit request_id %q", e.TraceID, hiddenLast.RequestID)
		}
		assertAuditHasNoIdentifiers(t, hiddenLast, h.reqPriv, missingID)
		assertAuditHasNoIdentifiers(t, missingLast, h.reqPriv, missingID)

		// An outsider loader miss keeps the caller's resolved tenant and no
		// cross_tenant guess from the missing id.
		outsiderMissing := testUUID(t, 1997)
		h.audit.Reset()
		rec := h.do(http.MethodGet, APIPrefix+"/requirements/"+outsiderMissing, humanP(h.outsiderB), "", nil)
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantB, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if _, cross := last.Metadata["cross_tenant"]; cross {
			t.Errorf("normal loader miss must not guess cross_tenant: %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, outsiderMissing, h.tenantA, h.wsA1, h.projA)
	})

	t.Run("multi membership requires verified hint", func(t *testing.T) {
		h := newHarness(t)
		h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: h.memberA, Role: "member"})
		path := APIPrefix + "/requirements/" + h.reqA

		h.audit.Reset()
		rec := h.do(http.MethodGet, path, humanP(h.memberA), "", nil)
		e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderTenantID {
			t.Errorf("ambiguity error field = %q, want %s", e.Field, HeaderTenantID)
		}
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("get handler ran for ambiguous membership: calls = %d", h.callsFor("getRequirement"))
		}
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollabSecurity, "", string(PermRequirementRead), "tenant_ambiguous", http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.TargetType != "tenant_context" || last.Metadata["reason"] != "tenant_ambiguous" || last.Metadata["error_code"] != CodeInvalidField || last.Metadata["field"] != HeaderTenantID || last.Metadata["scope_kind"] != "platform" {
			t.Errorf("ambiguity platform audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("ambiguity response trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantA, h.tenantB, h.wsA1, h.projA, h.reqA)

		// Verified membership hint selects the caller tenant.
		rec = h.do(http.MethodGet, path, humanP(h.memberA), "", map[string]string{HeaderTenantID: h.tenantA})
		decodeSuccess(t, rec, http.StatusOK)

		// A valid membership hint selects tenant B; accessing tenant A then
		// takes the normal cross-tenant denial path under tenant B.
		h.audit.Reset()
		rec = h.do(http.MethodGet, path, humanP(h.memberA), "", map[string]string{HeaderTenantID: h.tenantB})
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantB, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true {
			t.Errorf("tenant B hint audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantA, h.wsA1, h.projA, h.reqA)

		// An unverified hint with multiple memberships is ambiguous and
		// rejected with platform security audit, not silently selecting.
		h.audit.Reset()
		rec = h.do(http.MethodGet, path, humanP(h.memberA), "", map[string]string{HeaderTenantID: h.tenantS})
		e = assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
		if e.Field != HeaderTenantID {
			t.Errorf("multi invalid hint field = %q, want %s", e.Field, HeaderTenantID)
		}
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollabSecurity, "", string(PermRequirementRead), "tenant_hint_unverified", http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["unverified_selection"] != true || last.Metadata["selection_reason"] != "tenant_hint_unverified" || last.Metadata["field"] != HeaderTenantID || last.Metadata["error_code"] != CodeInvalidField {
			t.Errorf("multi invalid hint platform audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantS, h.tenantA, h.tenantB, h.wsA1, h.projA, h.reqA)
	})

	t.Run("unique membership forged hint is rejected with unverified selection audit", func(t *testing.T) {
		h := newHarness(t)
		path := APIPrefix + "/requirements/" + h.reqA

		h.audit.Reset()
		rec := h.do(http.MethodGet, path, humanP(h.memberA), "", map[string]string{HeaderTenantID: h.tenantB})
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("getRequirement") != 0 {
			t.Errorf("identifier resolution handler ran for forged hint: calls = %d", h.callsFor("getRequirement"))
		}
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true || last.Metadata["unverified_selection"] != true || last.Metadata["selection_reason"] != "tenant_hint_unverified" || last.Metadata["field"] != HeaderTenantID || last.Metadata["reason"] != "tenant_hint_unverified" {
			t.Errorf("memberA forged hint audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("forged response trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB, h.reqA)

		h.audit.Reset()
		rec = h.do(http.MethodGet, path, humanP(h.outsiderB), "", map[string]string{HeaderTenantID: h.tenantA})
		assertError(t, rec, http.StatusNotFound, CodeNotFound)
		last = lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantB, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["cross_tenant"] != true || last.Metadata["unverified_selection"] != true || last.Metadata["selection_reason"] != "tenant_hint_unverified" || last.Metadata["field"] != HeaderTenantID {
			t.Errorf("outsiderB forged hint audit = %+v", last)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantA, h.wsA1, h.projA, h.reqA)
	})

	t.Run("agent binding rejects conflicting hint", func(t *testing.T) {
		h := newHarness(t)
		h.policies.Add(Policy{ID: testUUID(t, 1700), TenantID: h.tenantA, Scope: h.projAScope(), Action: PermRequirementRead, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})
		path := APIPrefix + "/requirements/" + h.reqA
		agent := taskP(h.agentA, h.taskA, h.memberA)

		// No hint and a matching binding hint both use the verified binding.
		rec := h.do(http.MethodGet, path, agent, "", nil)
		decodeSuccess(t, rec, http.StatusOK)
		rec = h.do(http.MethodGet, path, agent, "", map[string]string{HeaderTenantID: h.tenantA})
		decodeSuccess(t, rec, http.StatusOK)
		calls := h.callsFor("getRequirement")
		if calls != 2 {
			t.Fatalf("agent get calls = %d, want 2", calls)
		}

		h.audit.Reset()
		rec = h.do(http.MethodGet, path, agent, "", map[string]string{HeaderTenantID: h.tenantB})
		e := assertError(t, rec, http.StatusNotFound, CodeNotFound)
		if h.callsFor("getRequirement") != calls {
			t.Errorf("agent handler ran for conflicting hint: calls = %d, want %d", h.callsFor("getRequirement"), calls)
		}
		last := lastAudit(t, h.audit)
		assertDesensitizedAudit(t, last, AuditCategoryCollab, h.tenantA, string(PermRequirementRead), CodeNotFound, http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.ActorType != "agent" || last.ActorID != h.agentA || last.Metadata["agent_id"] != h.agentA || last.Metadata["effective_user_id"] != h.memberA || last.Metadata["task_id"] != h.taskA {
			t.Errorf("agent conflict audit actor metadata = %+v", last)
		}
		if last.Metadata["cross_tenant"] != true || last.Metadata["unverified_selection"] != true || last.Metadata["selection_reason"] != "tenant_hint_conflicts_binding" || last.Metadata["field"] != HeaderTenantID {
			t.Errorf("agent conflict audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("agent conflict trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
		assertAuditHasNoIdentifiers(t, last, h.tenantB, h.wsB1, h.projB, h.reqA)
	})

	t.Run("no valid membership is denied 403 with platform security audit", func(t *testing.T) {
		h := newHarness(t)
		path := APIPrefix + "/requirements/" + h.reqA
		for _, headers := range []map[string]string{nil, {HeaderTenantID: h.tenantA}} {
			h.audit.Reset()
			rec := h.do(http.MethodGet, path, humanP(h.nonMemberA), "", headers)
			e := assertError(t, rec, http.StatusForbidden, CodeDenied)
			if h.callsFor("getRequirement") != 0 {
				t.Errorf("get handler ran for user without membership: calls = %d", h.callsFor("getRequirement"))
			}
			last := lastAudit(t, h.audit)
			assertDesensitizedAudit(t, last, AuditCategoryCollabSecurity, "", string(PermRequirementRead), "tenant_unresolved", http.MethodGet, APIPrefix+"/requirements/{id}")
			if last.ActorID != h.nonMemberA || last.TargetType != "tenant_context" || last.Metadata["reason"] != "tenant_unresolved" || last.Metadata["error_code"] != CodeDenied || last.Metadata["scope_kind"] != "platform" {
				t.Errorf("no membership platform audit = %+v", last)
			}
			if headers != nil {
				if last.Metadata["unverified_selection"] != true || last.Metadata["selection_reason"] != "tenant_unresolved" || last.Metadata["field"] != HeaderTenantID {
					t.Errorf("no membership forged hint audit = %+v", last)
				}
			} else if _, hasUnverified := last.Metadata["unverified_selection"]; hasUnverified {
				t.Errorf("no hint should not mark unverified selection: %+v", last)
			}
			if e.TraceID != last.RequestID {
				t.Errorf("no membership trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
			}
			assertAuditHasNoIdentifiers(t, last, h.tenantA, h.wsA1, h.projA, h.reqA)
		}
	})

	t.Run("membership lookup failure closes access with platform security audit", func(t *testing.T) {
		dir := &failingResolveDirectory{MemoryDirectory: NewMemoryDirectory()}
		auditSink := NewMemoryAuditSink()
		router := chi.NewRouter()
		rt := Mount(router, Deps{Directory: dir, Audit: auditSink})
		loaded := false
		rt.RegisterEndpoint(http.MethodGet, "/requirements/{id}", func(context.Context, *http.Request, string) (*ResourceMeta, *Error) {
			loaded = true
			return &ResourceMeta{ID: testUUID(t, 1998), Kind: "requirement", Scope: Scope{Kind: ScopeKindProject, TenantID: testUUID(t, 1), WorkspaceID: testUUID(t, 10), ProjectID: testUUID(t, 20)}, Rev: 1}, nil
		}, nil, func(http.ResponseWriter, *http.Request) {})
		req := httptest.NewRequest(http.MethodGet, APIPrefix+"/requirements/"+testUUID(t, 1998), nil)
		req = req.WithContext(middleware.WithPrincipal(req.Context(), *humanP(testUUID(t, 1999))))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		e := assertError(t, rec, http.StatusInternalServerError, CodeInternal)
		if !e.Retryable || loaded {
			t.Errorf("lookup failure retryable=%v loaded=%v, want retryable and loader not run", e.Retryable, loaded)
		}
		records := auditSink.Records()
		if len(records) == 0 {
			t.Fatal("lookup failure produced no platform audit")
		}
		last := records[len(records)-1]
		assertDesensitizedAudit(t, last, AuditCategoryCollabSecurity, "", string(PermRequirementRead), "tenant_lookup_failed", http.MethodGet, APIPrefix+"/requirements/{id}")
		if last.Metadata["error_code"] != CodeInternal || last.Metadata["reason"] != "tenant_lookup_failed" {
			t.Errorf("lookup failure audit = %+v", last)
		}
		if e.TraceID != last.RequestID {
			t.Errorf("lookup failure trace_id %q != audit request_id %q", e.TraceID, last.RequestID)
		}
	})
}

type failingResolveDirectory struct {
	*MemoryDirectory
}

func (d *failingResolveDirectory) ResolveIdentity(_ context.Context, p middleware.Principal, _ string) (Identity, *Error) {
	id := Identity{
		UserID:          p.UserID,
		EffectiveUserID: p.UserID,
		Source:          "jwt",
	}
	return id, withResolutionAudit(ErrInternal(), resolutionAudit{security: true, reason: "tenant_lookup_failed"})
}

func TestHTTPPolicyStoreFailureStopsAuthorization(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	createBody := jsonBody(map[string]any{"scope": projA, "title": "policy failure"})
	headers := writeHeaders("policy-fail-key", "")

	rec := h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, headers)
	decodeSuccess(t, rec, http.StatusCreated)
	if h.callsFor("createRequirement") != 1 {
		t.Fatalf("create calls = %d, want 1", h.callsFor("createRequirement"))
	}

	h.rt.Authorizer().Policies = failingPolicyStore{}
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), createBody, headers)
	e := assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if !e.Retryable {
		t.Error("policy store failure INTERNAL must be retryable")
	}
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("policy store failure must not replay a stored response")
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("handler ran during policy failure: calls = %d", h.callsFor("createRequirement"))
	}
	last := lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInternal || last.Action != string(PermRequirementCreate) || last.ActorID != h.memberA {
		t.Errorf("policy failure audit = %+v", last)
	}

	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", humanP(h.memberA), jsonBody(map[string]any{"scope": projA, "title": "fresh"}), writeHeaders("policy-fail-fresh", ""))
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("handler ran during policy failure for fresh key: calls = %d", h.callsFor("createRequirement"))
	}

	h.audit.Reset()
	rec = h.do(http.MethodGet, APIPrefix+"/requirements/"+h.reqA, humanP(h.memberA), "", nil)
	assertError(t, rec, http.StatusInternalServerError, CodeInternal)
	if h.callsFor("getRequirement") != 0 {
		t.Errorf("get handler ran during policy failure: calls = %d", h.callsFor("getRequirement"))
	}
	last = lastAudit(t, h.audit)
	if last.Result != "denied" || last.ReasonCode != CodeInternal || last.Action != string(PermRequirementRead) {
		t.Errorf("policy failure object audit = %+v", last)
	}
}

func TestHTTPDelegationIdempotencyIsolation(t *testing.T) {
	h := newHarness(t)
	projA := h.projAScope()
	taskLead := testUUID(t, 1001)
	taskMember2 := testUUID(t, 1002)
	future := time.Now().Add(24 * time.Hour)
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskLead, AgentID: h.agentA, UserID: h.leadA, TenantID: h.tenantA, Epoch: 2, ExpiresAt: future})
	h.dir.AddTaskBinding(TaskBinding{TaskID: taskMember2, AgentID: h.agentA, UserID: h.memberA, TenantID: h.tenantA, Epoch: 1, ExpiresAt: future})
	h.policies.Add(Policy{ID: testUUID(t, 1010), TenantID: h.tenantA, Scope: projA, Action: PermRequirementCreate, SubjectKind: SubjectAgent, SubjectID: h.agentA, Effect: EffectAllow})

	body := jsonBody(map[string]any{"scope": projA, "title": "delegation"})
	headers := writeHeaders("shared-idem-key", "")
	memberTask := taskP(h.agentA, h.taskA, h.memberA)
	leadTask := taskP(h.agentA, taskLead, h.leadA)
	memberTask2 := taskP(h.agentA, taskMember2, h.memberA)

	rec := h.do(http.MethodPost, APIPrefix+"/requirements", memberTask, body, headers)
	firstBody := rec.Body.String()
	decodeSuccess(t, rec, http.StatusCreated)
	if h.callsFor("createRequirement") != 1 {
		t.Fatalf("first create calls = %d, want 1", h.callsFor("createRequirement"))
	}
	// Same delegation replay returns the stored response.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", memberTask, body, headers)
	if rec.Code != http.StatusCreated || rec.Body.String() != firstBody || rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("same delegation replay status=%d replayed=%q body=%s", rec.Code, rec.Header().Get(HeaderReplayed), rec.Body.String())
	}
	if h.callsFor("createRequirement") != 1 {
		t.Errorf("same delegation replay re-ran handler: calls = %d", h.callsFor("createRequirement"))
	}

	// Same agent and key/body but a different effective task user must not
	// reuse the cached response.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", leadTask, body, headers)
	decodeSuccess(t, rec, http.StatusCreated)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("different effective user unexpectedly replayed cached response")
	}
	if h.callsFor("createRequirement") != 2 {
		t.Errorf("different effective user calls = %d, want 2", h.callsFor("createRequirement"))
	}

	// Same agent and effective user but a different task must not share cache.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", memberTask2, body, headers)
	decodeSuccess(t, rec, http.StatusCreated)
	if rec.Header().Get(HeaderReplayed) == "true" {
		t.Error("different task unexpectedly replayed cached response")
	}
	if h.callsFor("createRequirement") != 3 {
		t.Errorf("different task calls = %d, want 3", h.callsFor("createRequirement"))
	}
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", memberTask2, body, headers)
	if rec.Code != http.StatusCreated || rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("second task replay status=%d replayed=%q", rec.Code, rec.Header().Get(HeaderReplayed))
	}
	if h.callsFor("createRequirement") != 3 {
		t.Errorf("second task replay re-ran handler: calls = %d", h.callsFor("createRequirement"))
	}

	// The original delegation still replays its own stored response.
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", memberTask, body, headers)
	if rec.Code != http.StatusCreated || rec.Body.String() != firstBody || rec.Header().Get(HeaderReplayed) != "true" {
		t.Errorf("original delegation replay status=%d replayed=%q", rec.Code, rec.Header().Get(HeaderReplayed))
	}
	if h.callsFor("createRequirement") != 3 {
		t.Errorf("original delegation replay re-ran handler: calls = %d", h.callsFor("createRequirement"))
	}

	// Audit records carry the delegation context (agent, effective user, task).
	h.policies.Add(Policy{ID: testUUID(t, 1011), TenantID: h.tenantA, Scope: Scope{Kind: ScopeKindTenant, TenantID: h.tenantA}, Action: PermRequirementCreate, SubjectKind: SubjectUser, SubjectID: h.leadA, Effect: EffectDeny})
	h.audit.Reset()
	rec = h.do(http.MethodPost, APIPrefix+"/requirements", leadTask, jsonBody(map[string]any{"scope": projA, "title": "audit"}), writeHeaders("audit-delegation", ""))
	assertError(t, rec, http.StatusForbidden, CodeDenied)
	last := lastAudit(t, h.audit)
	if last.Metadata["agent_id"] != h.agentA || last.Metadata["effective_user_id"] != h.leadA || last.Metadata["task_id"] != taskLead {
		t.Errorf("delegation audit metadata = %+v", last.Metadata)
	}
}

func TestHTTPCursorBoundToTenantContext(t *testing.T) {
	h := newHarness(t)
	h.dir.AddMembership(MembershipRecord{TenantID: h.tenantB, UserID: h.memberA, Role: "member"})
	path := APIPrefix + "/templates?scope_kind=tenant"
	headersA := map[string]string{HeaderTenantID: h.tenantA}
	headersB := map[string]string{HeaderTenantID: h.tenantB}

	rec := h.do(http.MethodGet, path, humanP(h.memberA), "", headersA)
	body := decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["scope_key"] != h.tenantA {
		t.Fatalf("tenant A list item = %#v", body["items"])
	}
	cursor, _ := body["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("missing next_cursor")
	}

	// The cursor is reusable under the same tenant context.
	rec = h.do(http.MethodGet, path+"&cursor="+cursor, humanP(h.memberA), "", headersA)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["after_id"] != h.cursorNext {
		t.Errorf("same-tenant cursor page = %#v", body["items"])
	}

	// Switching the tenant context rejects the old cursor.
	rec = h.do(http.MethodGet, path+"&cursor="+cursor, humanP(h.memberA), "", headersB)
	e := assertError(t, rec, http.StatusBadRequest, CodeInvalidField)
	if e.Field != "cursor" {
		t.Errorf("cursor tenant mismatch field = %q, want cursor", e.Field)
	}

	// A fresh list under tenant B works and proves the context switched.
	rec = h.do(http.MethodGet, path, humanP(h.memberA), "", headersB)
	body = decodeSuccess(t, rec, http.StatusOK)
	if body["items"].([]any)[0].(map[string]any)["scope_key"] != h.tenantB {
		t.Errorf("tenant B list item = %#v", body["items"])
	}
}
