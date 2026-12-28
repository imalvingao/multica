package trace

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

var traceBaseTime = time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

// traceSalt keeps fixture IDs unique per fixture so DB-backed tests remain
// repeatable in a shared isolated test database without deleting append-only
// audit rows; a fresh salt is assigned by newTraceFixture.

func newTraceSalt() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
}

var traceSalt = newTraceSalt()

func traceUUID(n int) string {
	return fmt.Sprintf("%s-0000-4000-8000-%012d", traceSalt, n)
}

type traceFixture struct {
	t            *testing.T
	dir          *collabv1.MemoryDirectory
	policies     *collabv1.MemoryPolicyStore
	audit        *MemoryAuditLog
	events       *MemoryEventStore
	relations    *MemoryRelationStore
	authorizer   *collabv1.Authorizer
	svc          *Service
	now          time.Time
	tenantA      string
	tenantB      string
	wsA1         string
	wsB1         string
	projA        string
	projPriv     string
	projB        string
	adminA       string
	memberA      string
	guestA       string
	restrictedA  string
	outsiderB    string
	platformUser string
	agentA       string
	taskA        string
	reqA         string
	reqPriv      string
	reqB         string
	solutionA    string
	baselineA    string
	acceptanceA  string
	handoverA    string
	gateA        string
	epicA        string
	storyA       string
	evidenceA    string
	releaseA     string
	idAdminA     collabv1.Identity
	idMemberA    collabv1.Identity
	idGuestA     collabv1.Identity
	idRestricted collabv1.Identity
	idOutsiderB  collabv1.Identity
	idPlatform   collabv1.Identity
	idAgentA     collabv1.Identity
	policySeq    int
}

func newTraceFixture(t *testing.T) *traceFixture {
	t.Helper()
	traceSalt = newTraceSalt()
	f := &traceFixture{
		t:            t,
		dir:          collabv1.NewMemoryDirectory(),
		policies:     collabv1.NewMemoryPolicyStore(),
		audit:        NewMemoryAuditLog(),
		events:       NewMemoryEventStore(),
		relations:    NewMemoryRelationStore(),
		now:          traceBaseTime,
		tenantA:      traceUUID(1),
		tenantB:      traceUUID(2),
		wsA1:         traceUUID(10),
		wsB1:         traceUUID(11),
		projA:        traceUUID(20),
		projPriv:     traceUUID(21),
		projB:        traceUUID(22),
		adminA:       traceUUID(30),
		memberA:      traceUUID(31),
		guestA:       traceUUID(32),
		restrictedA:  traceUUID(33),
		outsiderB:    traceUUID(34),
		platformUser: traceUUID(35),
		agentA:       traceUUID(40),
		taskA:        traceUUID(50),
		reqA:         traceUUID(100),
		reqPriv:      traceUUID(101),
		reqB:         traceUUID(102),
		solutionA:    traceUUID(110),
		baselineA:    traceUUID(111),
		acceptanceA:  traceUUID(112),
		handoverA:    traceUUID(113),
		gateA:        traceUUID(114),
		epicA:        traceUUID(115),
		storyA:       traceUUID(116),
		evidenceA:    traceUUID(117),
		releaseA:     traceUUID(118),
	}
	f.audit.Now = func() time.Time { return f.now }
	f.dir.SetClock(func() time.Time { return f.now })

	f.dir.AddTenant(collabv1.TenantRecord{ID: f.tenantA})
	f.dir.AddTenant(collabv1.TenantRecord{ID: f.tenantB})
	f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantA, UserID: f.adminA, Role: "admin"})
	f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantA, UserID: f.memberA, Role: "member"})
	f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantA, UserID: f.guestA, Role: "guest"})
	f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantA, UserID: f.restrictedA, Role: "guest", Status: "restricted"})
	f.dir.AddMembership(collabv1.MembershipRecord{TenantID: f.tenantB, UserID: f.outsiderB, Role: "member"})
	f.dir.AddPlatformAdmin(f.platformUser)

	f.dir.AddWorkspace(collabv1.WorkspaceRecord{ID: f.wsA1, TenantID: f.tenantA})
	f.dir.AddWorkspace(collabv1.WorkspaceRecord{ID: f.wsB1, TenantID: f.tenantB})
	f.dir.AddWorkspaceMember(f.wsA1, f.adminA, "owner")
	f.dir.AddWorkspaceMember(f.wsA1, f.memberA, "member")
	f.dir.AddWorkspaceMember(f.wsA1, f.guestA, "guest")
	f.dir.AddWorkspaceMember(f.wsA1, f.restrictedA, "guest")
	f.dir.AddWorkspaceMember(f.wsB1, f.outsiderB, "owner")

	f.dir.AddProject(collabv1.ProjectRecord{ID: f.projA, WorkspaceID: f.wsA1, TenantID: f.tenantA, Visibility: "members", LeadUserID: f.adminA})
	f.dir.AddProject(collabv1.ProjectRecord{ID: f.projPriv, WorkspaceID: f.wsA1, TenantID: f.tenantA, Visibility: "members", LeadUserID: f.adminA})
	f.dir.AddProject(collabv1.ProjectRecord{ID: f.projB, WorkspaceID: f.wsB1, TenantID: f.tenantB, Visibility: "members", LeadUserID: f.outsiderB})
	for _, u := range []string{f.adminA, f.memberA, f.guestA} {
		f.dir.AddProjectMember(f.projA, u)
	}
	f.dir.AddProjectMember(f.projPriv, f.adminA)
	f.dir.AddProjectMember(f.projB, f.outsiderB)

	future := f.now.Add(24 * time.Hour)
	f.dir.AddAgent(collabv1.AgentRecord{ID: f.agentA, TenantID: f.tenantA, WorkspaceID: f.wsA1, ScopeType: "project", ScopeID: f.projA, ManagerUserID: f.memberA})
	f.dir.AddTaskBinding(collabv1.TaskBinding{TaskID: f.taskA, AgentID: f.agentA, UserID: f.memberA, TenantID: f.tenantA, Epoch: 1, ExpiresAt: future})

	f.authorizer = &collabv1.Authorizer{
		Directory:    f.dir,
		Policies:     f.policies,
		Audit:        f.audit,
		TenantModeOn: true,
		Now:          func() time.Time { return f.now },
	}
	f.svc = NewService(f.events, f.relations, f.audit, f.audit, f.authorizer)
	f.svc.Now = func() time.Time { return f.now }

	f.idAdminA = collabv1.Identity{TenantID: f.tenantA, UserID: f.adminA, EffectiveUserID: f.adminA, ActorType: "user", Source: "jwt"}
	f.idMemberA = collabv1.Identity{TenantID: f.tenantA, UserID: f.memberA, EffectiveUserID: f.memberA, ActorType: "user", Source: "jwt"}
	f.idGuestA = collabv1.Identity{TenantID: f.tenantA, UserID: f.guestA, EffectiveUserID: f.guestA, ActorType: "user", Source: "jwt"}
	f.idRestricted = collabv1.Identity{TenantID: f.tenantA, UserID: f.restrictedA, EffectiveUserID: f.restrictedA, ActorType: "user", Source: "jwt"}
	f.idOutsiderB = collabv1.Identity{TenantID: f.tenantB, UserID: f.outsiderB, EffectiveUserID: f.outsiderB, ActorType: "user", Source: "jwt"}
	f.idPlatform = collabv1.Identity{UserID: f.platformUser, EffectiveUserID: f.platformUser, ActorType: "platform_admin", Source: "platform", PlatformAdmin: true}
	f.idAgentA = collabv1.Identity{TenantID: f.tenantA, UserID: f.memberA, EffectiveUserID: f.memberA, AgentID: f.agentA, TaskID: f.taskA, ActorType: "agent", Source: "task_token"}
	return f
}

func (f *traceFixture) scopeTenantA() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: f.tenantA}
}

func (f *traceFixture) scopeTenantB() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindTenant, TenantID: f.tenantB}
}

func (f *traceFixture) scopeProjectA() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: f.tenantA, WorkspaceID: f.wsA1, ProjectID: f.projA}
}

func (f *traceFixture) scopeProjectPriv() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: f.tenantA, WorkspaceID: f.wsA1, ProjectID: f.projPriv}
}

func (f *traceFixture) scopeProjectB() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: f.tenantB, WorkspaceID: f.wsB1, ProjectID: f.projB}
}

func (f *traceFixture) scopeWorkspaceA() collabv1.Scope {
	return collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: f.tenantA, WorkspaceID: f.wsA1}
}

func (f *traceFixture) nextPolicyID(prefix string) string {
	f.policySeq++
	return fmt.Sprintf("%s-%d", prefix, f.policySeq)
}

func (f *traceFixture) denyUser(userID string, perm collabv1.Permission, scope collabv1.Scope) {
	f.policies.Add(collabv1.Policy{
		ID:          f.nextPolicyID("deny"),
		TenantID:    scope.TenantID,
		Scope:       scope,
		Action:      perm,
		SubjectKind: collabv1.SubjectUser,
		SubjectID:   userID,
		Effect:      collabv1.EffectDeny,
		Rev:         1,
	})
}

func (f *traceFixture) allowUser(userID string, perm collabv1.Permission, scope collabv1.Scope) {
	f.policies.Add(collabv1.Policy{
		ID:          f.nextPolicyID("allow"),
		TenantID:    scope.TenantID,
		Scope:       scope,
		Action:      perm,
		SubjectKind: collabv1.SubjectUser,
		SubjectID:   userID,
		Effect:      collabv1.EffectAllow,
		Rev:         1,
	})
}

func (f *traceFixture) eventInput(entityType, entityID, typ string, scope collabv1.Scope, at time.Time) EventInput {
	return EventInput{
		TenantID:     scope.TenantID,
		Scope:        scope,
		Source:       SourceDemand,
		EntityType:   entityType,
		EntityID:     entityID,
		Type:         typ,
		Actor:        SystemActor(),
		OccurredAt:   at,
		Refs:         map[string]any{},
		Payload:      map[string]any{},
		BeforeRefs:   []string{},
		AfterRefs:    []string{},
		EvidenceRefs: []string{},
	}
}

func (f *traceFixture) appendEvent(input EventInput) EventEnvelope {
	f.t.Helper()
	if input.Actor.Type == "" {
		input.Actor = SystemActor()
	}
	if input.Source == "" {
		input.Source = SourceDemand
	}
	if input.Refs == nil {
		input.Refs = map[string]any{}
	}
	if input.Payload == nil {
		input.Payload = map[string]any{}
	}
	if input.TenantID == "" {
		input.TenantID = input.Scope.TenantID
	}
	ev, err := f.svc.AppendEvent(context.Background(), input)
	if err != nil {
		f.t.Fatalf("AppendEvent(%s) error = %v", input.Type, err)
	}
	return ev
}

func (s *MemoryEventStore) testCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.events)
}
