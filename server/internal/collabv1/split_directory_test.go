package collabv1

import (
	"context"
	"net/http"
	"testing"
)

type splitCapabilityStub struct {
	allow map[string]bool
	err   *Error
	calls int
}

func (s *splitCapabilityStub) SupportsRestrictedTask(_ context.Context, agent SplitAgentCandidate) (bool, *Error) {
	s.calls++
	if s.err != nil {
		return false, s.err
	}
	return s.allow[agent.ID], nil
}

func splitCandidate(id, name string) SplitAgentCandidate {
	return SplitAgentCandidate{
		ID:                id,
		Name:              name,
		TenantID:          "tenant-a",
		WorkspaceID:       "ws-a",
		ScopeType:         "workspace",
		LifecycleStatus:   "active",
		Visibility:        "workspace",
		RestrictedCapable: true,
	}
}

func splitCandidateIDs(list []SplitAgentCandidate) []string {
	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.ID)
	}
	return out
}

func TestFilterSplitAgentsRules(t *testing.T) {
	base := SplitDirectoryFilter{TenantID: "tenant-a", WorkspaceID: "ws-a", ViewerID: "viewer", ProjectID: "proj-a"}

	t.Run("eligible sorted deduplicated and filtered", func(t *testing.T) {
		eligibleA := splitCandidate("agent-b", "Beta")
		eligibleB := splitCandidate("agent-a", "Alpha")
		project := splitCandidate("agent-proj", "Project Agent")
		project.ScopeType = "project"
		project.ScopeID = "proj-a"
		tenant := splitCandidate("agent-tenant", "Tenant Agent")
		tenant.ScopeType = "tenant"
		tenant.WorkspaceID = "ws-other"
		tenant.ScopeID = "tenant-a"

		otherTenant := splitCandidate("other-tenant", "Other Tenant")
		otherTenant.TenantID = "tenant-b"
		otherWorkspace := splitCandidate("other-ws", "Other Workspace")
		otherWorkspace.WorkspaceID = "ws-b"
		otherProject := splitCandidate("other-proj", "Other Project")
		otherProject.ScopeType = "project"
		otherProject.ScopeID = "proj-b"
		emptyProject := splitCandidate("empty-proj", "Empty Project")
		emptyProject.ScopeType = "project"
		emptyProject.ScopeID = ""
		personal := splitCandidate("personal", "Personal")
		personal.ScopeType = "personal"
		personal.ScopeID = "viewer"
		unknownScope := splitCandidate("unknown-scope", "Unknown Scope")
		unknownScope.ScopeType = "weird"
		archived := splitCandidate("archived", "Archived")
		archived.Archived = true
		inactive := splitCandidate("inactive", "Inactive")
		inactive.LifecycleStatus = "archived"
		paused := splitCandidate("paused", "Paused")
		paused.LifecycleStatus = "paused"
		privateOwner := splitCandidate("private-owner", "Private Owner")
		privateOwner.Visibility = "private"
		privateOwner.OwnerID = "viewer"
		privateManager := splitCandidate("private-manager", "Private Manager")
		privateManager.Visibility = "private"
		privateManager.ManagerUserID = "viewer"
		privateOther := splitCandidate("private-other", "Private Other")
		privateOther.Visibility = "private"
		privateOther.OwnerID = "someone"
		privateOther.ManagerUserID = "someone-else"
		oddVisibility := splitCandidate("odd-visibility", "Odd Visibility")
		oddVisibility.Visibility = "secret"
		public := splitCandidate("public", "Public")
		public.Visibility = "public"
		emptyVisibility := splitCandidate("empty-visibility", "Empty Visibility")
		emptyVisibility.Visibility = ""
		notCapable := splitCandidate("not-capable", "Not Capable")
		notCapable.RestrictedCapable = false
		bannedAgent := splitCandidate("banned-agent", "Banned Agent")
		bannedAgent.GroupIDs = []string{"group-with-banned"}
		groupPeer := splitCandidate("group-peer", "Group Peer")
		groupPeer.GroupIDs = []string{"group-with-banned", "other-group"}
		bannedGroupMember := splitCandidate("banned-group-member", "Banned Group Member")
		bannedGroupMember.GroupIDs = []string{"group-banned"}
		plain := splitCandidate("plain", "Plain")

		candidates := []SplitAgentCandidate{
			eligibleA, eligibleB, eligibleA, // duplicate id
			project, tenant,
			otherTenant, otherWorkspace, otherProject, emptyProject, personal, unknownScope,
			archived, inactive, paused,
			privateOwner, privateManager, privateOther, oddVisibility,
			public, emptyVisibility, notCapable,
			bannedAgent, groupPeer, bannedGroupMember, plain,
		}
		filter := base
		filter.BannedAgentIDs = []string{"banned-agent"}
		filter.BannedGroupIDs = []string{"group-banned"}

		got, err := FilterSplitAgents(context.Background(), candidates, filter, nil)
		if err != nil {
			t.Fatalf("FilterSplitAgents: %+v", err)
		}
		want := map[string]bool{
			"agent-a": true, "agent-b": true, "agent-proj": true, "agent-tenant": true,
			"private-owner": true, "private-manager": true, "public": true, "empty-visibility": true,
			"plain": true,
		}
		if len(got) != len(want) {
			t.Fatalf("eligible ids = %v, want %v", splitCandidateIDs(got), want)
		}
		for i, c := range got {
			if !want[c.ID] {
				t.Fatalf("unexpected eligible candidate %+v", c)
			}
			if i > 0 {
				prev := got[i-1]
				if prev.Name > c.Name || (prev.Name == c.Name && prev.ID >= c.ID) {
					t.Fatalf("order not sorted: %q/%q before %q/%q", prev.Name, prev.ID, c.Name, c.ID)
				}
			}
		}
		// The returned slice is a defensive copy.
		got[0].GroupIDs = append(got[0].GroupIDs, "mutated")
		if len(candidates[0].GroupIDs) != 0 {
			t.Fatalf("candidate mutated through result: %+v", candidates[0].GroupIDs)
		}
	})

	t.Run("workspace filter with no project excludes project agents", func(t *testing.T) {
		project := splitCandidate("agent-proj", "Project Agent")
		project.ScopeType = "project"
		project.ScopeID = "proj-a"
		workspace := splitCandidate("agent-ws", "Workspace Agent")
		got, err := FilterSplitAgents(context.Background(), []SplitAgentCandidate{project, workspace}, SplitDirectoryFilter{
			TenantID: "tenant-a", WorkspaceID: "ws-a", ViewerID: "viewer",
		}, nil)
		if err != nil {
			t.Fatalf("FilterSplitAgents: %+v", err)
		}
		if len(got) != 1 || got[0].ID != "agent-ws" {
			t.Fatalf("eligible = %+v, want only workspace agent", got)
		}
	})

	t.Run("private visibility with empty viewer is excluded", func(t *testing.T) {
		private := splitCandidate("private", "Private")
		private.Visibility = "private"
		private.OwnerID = "someone"
		got, err := FilterSplitAgents(context.Background(), []SplitAgentCandidate{private}, SplitDirectoryFilter{
			TenantID: "tenant-a", WorkspaceID: "ws-a",
		}, nil)
		if err != nil {
			t.Fatalf("FilterSplitAgents: %+v", err)
		}
		if len(got) != 0 {
			t.Fatalf("eligible = %+v, want empty", got)
		}
	})

	t.Run("capability checker overrides flag and errors fail closed", func(t *testing.T) {
		flagged := splitCandidate("flagged", "Flagged")
		flagged.RestrictedCapable = false
		allowed := splitCandidate("allowed", "Allowed")
		checker := &splitCapabilityStub{allow: map[string]bool{"flagged": true, "allowed": false}}
		got, err := FilterSplitAgents(context.Background(), []SplitAgentCandidate{flagged, allowed}, base, checker)
		if err != nil {
			t.Fatalf("FilterSplitAgents: %+v", err)
		}
		if len(got) != 1 || got[0].ID != "flagged" {
			t.Fatalf("eligible = %+v, want flagged only", got)
		}
		if checker.calls != 2 {
			t.Fatalf("capability calls = %d, want 2", checker.calls)
		}

		boom := ErrInternal()
		got, err = FilterSplitAgents(context.Background(), []SplitAgentCandidate{flagged}, base, &splitCapabilityStub{err: boom})
		if err == nil || err.Code != boom.Code || err.Status != http.StatusInternalServerError {
			t.Fatalf("error = %+v, want internal error", err)
		}
		if len(got) != 0 {
			t.Fatalf("eligible with failing checker = %+v, want none", got)
		}
	})

	t.Run("blank banned ids and duplicate group membership", func(t *testing.T) {
		a := splitCandidate("a", "A")
		a.GroupIDs = []string{" ", "g1"}
		b := splitCandidate("b", "B")
		b.GroupIDs = []string{"g1"}
		got, err := FilterSplitAgents(context.Background(), []SplitAgentCandidate{a, b}, SplitDirectoryFilter{
			TenantID: "tenant-a", WorkspaceID: "ws-a", BannedGroupIDs: []string{" ", "g1"},
		}, nil)
		if err != nil {
			t.Fatalf("FilterSplitAgents: %+v", err)
		}
		if len(got) != 0 {
			t.Fatalf("eligible = %+v, want empty", got)
		}
	})
}

func TestMemorySplitAgentDirectoryAndFind(t *testing.T) {
	dir := NewMemorySplitAgentDirectory()
	inScope := splitCandidate("ws-agent", "Workspace")
	tenantScoped := splitCandidate("tenant-agent", "Tenant")
	tenantScoped.ScopeType = "tenant"
	tenantScoped.ScopeID = "tenant-a"
	tenantScoped.WorkspaceID = "ws-origin"
	otherWorkspace := splitCandidate("other-agent", "Other")
	otherWorkspace.WorkspaceID = "ws-b"
	otherTenant := splitCandidate("other-tenant", "Other Tenant")
	otherTenant.TenantID = "tenant-b"
	for _, c := range []SplitAgentCandidate{inScope, tenantScoped, otherWorkspace, otherTenant} {
		dir.AddAgent(c)
	}
	// Replacing an existing id keeps one row.
	replacement := splitCandidate("ws-agent", "Workspace Renamed")
	dir.AddAgent(replacement)
	dir.AddAgent(SplitAgentCandidate{})

	list, err := dir.ListSplitAgents(context.Background(), "tenant-a", "ws-a")
	if err != nil {
		t.Fatalf("ListSplitAgents: %+v", err)
	}
	if len(list) != 2 || list[0].ID != "ws-agent" || list[0].Name != "Workspace Renamed" || list[1].ID != "tenant-agent" {
		t.Fatalf("listed = %+v", list)
	}
	// Callers cannot mutate directory state through listed candidates.
	list[1].GroupIDs = append(list[1].GroupIDs, "mutated")
	again, _ := dir.ListSplitAgents(context.Background(), "tenant-a", "ws-a")
	if len(again[1].GroupIDs) != 0 {
		t.Fatalf("directory state mutated: %+v", again[1].GroupIDs)
	}

	found, ok := FindSplitAgent(list, "tenant-agent")
	if !ok || found.ID != "tenant-agent" {
		t.Fatalf("FindSplitAgent = %+v, %v", found, ok)
	}
	if _, ok := FindSplitAgent(list, "missing"); ok {
		t.Fatal("FindSplitAgent found missing agent")
	}

	var nilDir *MemorySplitAgentDirectory
	empty, err := nilDir.ListSplitAgents(context.Background(), "tenant-a", "ws-a")
	if err != nil || len(empty) != 0 {
		t.Fatalf("nil directory list = %+v, %+v", empty, err)
	}
	nilDir.AddAgent(inScope)
}

func TestSplitGuardEligibleAgentsDirectoryScope(t *testing.T) {
	f := newSplitFixture(t)
	req, baseline := f.eligibleRequirement("directory scope", nil)
	otherProjectEpic := f.seedEpic(req, baseline.ID, "Other Project", TemplateStateInDevelopment)
	// Move the epic to another project to check project scoping.
	f.epics.mu.Lock()
	epic := f.epics.records[otherProjectEpic.ID]
	epic.Scope.ProjectID = f.projA2
	f.epics.records[epic.ID] = cloneEpicRecord(epic)
	f.epics.mu.Unlock()
	otherProjectEpic = f.epics.records[otherProjectEpic.ID]

	f.addAgent(SplitAgentCandidate{ID: testUUID(t, 41001), Name: "Project A", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "project", ScopeID: f.projA, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: testUUID(t, 41002), Name: "Project A2", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "project", ScopeID: f.projA2, LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: testUUID(t, 41003), Name: "Workspace", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "workspace", RestrictedCapable: true})
	f.addAgent(SplitAgentCandidate{ID: testUUID(t, 41004), Name: "Private", TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "workspace", LifecycleStatus: "active", Visibility: "private", OwnerID: f.leadA, RestrictedCapable: true})

	projSrc := &SplitResolvedSource{Kind: SplitSourceRequirement, ID: req.ID, Scope: f.projAScope()}
	eligible, err := f.svc.Guard().EligibleAgents(f.ctx, f.human(f.memberA), projSrc)
	if err != nil {
		t.Fatalf("EligibleAgents: %+v", err)
	}
	if ids := splitCandidateIDs(eligible); len(ids) != 2 || ids[0] != testUUID(t, 41001) || ids[1] != testUUID(t, 41003) {
		t.Fatalf("project A eligible = %v", ids)
	}
	eligibleLead, err := f.svc.Guard().EligibleAgents(f.ctx, f.human(f.leadA), projSrc)
	if err != nil {
		t.Fatalf("EligibleAgents lead: %+v", err)
	}
	if len(eligibleLead) != 3 {
		t.Fatalf("project A eligible for lead = %v", splitCandidateIDs(eligibleLead))
	}

	epicSrc := &SplitResolvedSource{Kind: SplitSourceEpic, ID: otherProjectEpic.ID, Scope: otherProjectEpic.Scope}
	eligibleA2, err := f.svc.Guard().EligibleAgents(f.ctx, f.human(f.memberA), epicSrc)
	if err != nil {
		t.Fatalf("EligibleAgents epic: %+v", err)
	}
	if ids := splitCandidateIDs(eligibleA2); len(ids) != 2 || ids[0] != testUUID(t, 41002) || ids[1] != testUUID(t, 41003) {
		t.Fatalf("project A2 eligible = %v", ids)
	}
}
