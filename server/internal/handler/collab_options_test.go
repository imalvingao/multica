package handler

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/collabv1"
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
	visibleID := "66666666-6666-4666-8666-666666666666"
	hiddenID := "77777777-7777-4777-8777-777777777777"
	reqStore := collabv1.NewMemoryRequirementStore()
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	for _, rec := range []collabv1.RequirementRecord{
		{ID: visibleID, Scope: readableScope, Type: "requirement", Title: "Visible requirement", State: "draft", Rev: 1},
		{ID: hiddenID, Scope: hiddenScope, Type: "requirement", Title: "Hidden requirement", State: "draft", Rev: 1},
	} {
		if _, createErr := reqStore.Create(ctx, rec, admin, now); createErr != nil {
			t.Fatalf("seed requirement: %+v", createErr)
		}
	}

	resolver := &optionLabelResolver{authorizer: auth, requirements: reqStore}
	identity := collabv1.Identity{TenantID: tenant, UserID: admin, EffectiveUserID: admin, ActorType: "user", Source: "jwt"}
	labels, err := resolver.ResolveOptionLabels(ctx, identity, readableScope, "entity:requirement", []string{visibleID, hiddenID, "not-a-uuid", "88888888-8888-4888-8888-888888888888"})
	if err != nil {
		t.Fatalf("ResolveOptionLabels() error = %v", err)
	}
	if len(labels) != 1 || labels[visibleID].Label != "Visible requirement" {
		t.Fatalf("labels = %+v, want only visible requirement", labels)
	}
	if _, ok := labels[hiddenID]; ok {
		t.Fatalf("resolver returned label for unreadable scope: %+v", labels)
	}
	// Unknown kinds fail closed.
	if empty, err := resolver.ResolveOptionLabels(ctx, identity, readableScope, "bogus:kind", []string{visibleID}); err != nil || len(empty) != 0 {
		t.Fatalf("unknown kind labels = %+v err=%v", empty, err)
	}
	if empty, err := resolver.ResolveOptionLabels(ctx, identity, readableScope, "entity:requirement", nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty ids labels = %+v err=%v", empty, err)
	}
}
