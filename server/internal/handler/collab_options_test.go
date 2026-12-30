package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestOptionLabelResolverReadableOnly(t *testing.T) {
	ctx := context.Background()
	tenant := "11111111-1111-4111-8111-111111111111"
	ws := "22222222-2222-4222-8222-222222222222"
	projReadable := "33333333-3333-4333-8333-333333333333"
	projHidden := "44444444-4444-4444-8444-444444444444"
	admin := "55555555-5555-4555-8555-555555555555"
	dir := collabv1.NewMemoryDirectory()
	dir.AddTenant(collabv1.TenantRecord{ID: tenant})
	dir.AddMembership(collabv1.MembershipRecord{TenantID: tenant, UserID: admin, Role: "admin"})
	dir.AddWorkspace(collabv1.WorkspaceRecord{ID: ws, TenantID: tenant})
	dir.AddWorkspaceMember(ws, admin, "owner")
	dir.AddProject(collabv1.ProjectRecord{ID: projReadable, WorkspaceID: ws, TenantID: tenant, Visibility: "members", LeadUserID: admin})
	dir.AddProjectMember(projReadable, admin)
	dir.AddProject(collabv1.ProjectRecord{ID: projHidden, WorkspaceID: ws, TenantID: tenant, Visibility: "private", LeadUserID: "99999999-9999-4999-8999-999999999999"})
	auth := &collabv1.Authorizer{
		Directory:    dir,
		Policies:     collabv1.NewMemoryPolicyStore(),
		TenantModeOn: true,
		Now:          time.Now,
	}
	readableScope := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: projReadable}
	hiddenScope := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: tenant, WorkspaceID: ws, ProjectID: projHidden}
	workspaceScope := collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: tenant, WorkspaceID: ws}
	visibleID := "66666666-6666-4666-8666-666666666666"
	hiddenID := "77777777-7777-4777-8777-777777777777"
	reqStore := collabv1.NewMemoryRequirementStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	for _, rec := range []collabv1.RequirementRecord{
		{ID: visibleID, Scope: readableScope, Type: "requirement", Title: "Visible requirement", State: "draft", Rev: 1},
		{ID: hiddenID, Scope: hiddenScope, Type: "requirement", Title: "Hidden requirement", State: "hidden-state", Rev: 1},
	} {
		if _, createErr := reqStore.Create(ctx, rec, admin, now); createErr != nil {
			t.Fatalf("seed requirement: %+v", createErr)
		}
	}

	resolver := &optionLabelResolver{authorizer: auth, requirements: reqStore}
	identity := collabv1.Identity{TenantID: tenant, UserID: admin, EffectiveUserID: admin, ActorType: "user", Source: "jwt"}
	// A workspace-scope list returns records from child projects, but label
	// visibility must still be checked against each record's actual scope.
	labels, err := resolver.ResolveOptionLabels(ctx, identity, workspaceScope, "entity:requirement", []string{visibleID, hiddenID, "not-a-uuid", "88888888-8888-4888-8888-888888888888"})
	if err != nil {
		t.Fatalf("ResolveOptionLabels() error = %v", err)
	}
	if len(labels) != 1 || labels[visibleID].Label != "Visible requirement" {
		t.Fatalf("labels = %+v, want only readable project requirement", labels)
	}
	if _, ok := labels[hiddenID]; ok {
		t.Fatalf("resolver returned label for unreadable project scope: %+v", labels)
	}
	// Unknown kinds fail closed.
	if empty, err := resolver.ResolveOptionLabels(ctx, identity, workspaceScope, "bogus:kind", []string{visibleID}); err != nil || len(empty) != 0 {
		t.Fatalf("unknown kind labels = %+v err=%v", empty, err)
	}
	if empty, err := resolver.ResolveOptionLabels(ctx, identity, workspaceScope, "entity:requirement", nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty ids labels = %+v err=%v", empty, err)
	}

	// A visible workspace event can reference an unreadable private-project
	// requirement. Its title must neither be returned nor matched by q.
	events := trace.NewMemoryEventStore()
	events.Now = func() time.Time { return now }
	for _, refID := range []string{visibleID, hiddenID} {
		if _, appendErr := events.Append(ctx, trace.EventInput{
			TenantID: tenant, Scope: workspaceScope, Source: trace.SourceDemand,
			EntityType: "requirement", EntityID: refID, Type: "demand.requirement.updated",
			Actor: trace.UserActor(admin), OccurredAt: now,
			Refs: map[string]any{}, Payload: map[string]any{},
		}); appendErr != nil {
			t.Fatalf("append option event: %v", appendErr)
		}
	}
	audit := trace.NewMemoryAuditLog()
	audit.Now = func() time.Time { return now }
	router := chi.NewRouter()
	rt := collabv1.Mount(router, collabv1.Deps{
		Directory: dir, Policies: collabv1.NewMemoryPolicyStore(), Audit: audit,
		Now: func() time.Time { return now },
	})
	svc := trace.NewService(events, trace.NewMemoryRelationStore(), audit, audit, nil)
	svc.Authorizer = rt.Authorizer()
	svc.Now = func() time.Time { return now }
	svc.OptionLabels = resolver
	trace.RegisterHandlers(rt, svc)
	doOptions := func(query string) ([]trace.OptionItem, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet,
			"/api/collab/v1/events/options?field=entity&entity_type=requirement&scope_kind=workspace&workspace_id="+ws+query, nil)
		req = req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{
			CredentialType: middleware.CredentialSessionBearer, UserID: admin,
		}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("options status = %d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Items []trace.OptionItem `json:"items"`
		}
		if decodeErr := json.Unmarshal(rec.Body.Bytes(), &env); decodeErr != nil {
			t.Fatalf("decode options: %v body=%s", decodeErr, rec.Body.String())
		}
		return env.Items, rec.Body.String()
	}
	items, body := doOptions("")
	if len(items) != 2 {
		t.Fatalf("entity options = %+v body=%s, want visible and fallback hidden candidates", items, body)
	}
	var visibleItem, hiddenItem trace.OptionItem
	for _, item := range items {
		switch item.ID {
		case visibleID:
			visibleItem = item
		case hiddenID:
			hiddenItem = item
		}
	}
	if visibleItem.Label != "Visible requirement" {
		t.Fatalf("readable project label = %+v", visibleItem)
	}
	if hiddenItem.ID == "" || hiddenItem.Label == "Hidden requirement" || hiddenItem.Label == "" {
		t.Fatalf("unreadable project label = %+v", hiddenItem)
	}
	if strings.Contains(body, "Hidden requirement") || strings.Contains(body, "hidden-state") {
		t.Fatalf("options leaked unreadable object title/state: %s", body)
	}
	qItems, qBody := doOptions("&q=" + url.QueryEscape("Hidden requirement"))
	if len(qItems) != 0 {
		t.Fatalf("q matched unreadable object title: %s", qBody)
	}
	readableQ, readableQBody := doOptions("&q=" + url.QueryEscape("Visible requirement"))
	if len(readableQ) != 1 || readableQ[0].ID != visibleID {
		t.Fatalf("q readable title = %+v body=%s", readableQ, readableQBody)
	}
}
