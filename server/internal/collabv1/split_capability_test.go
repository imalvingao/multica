package collabv1

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type splitStubRow struct {
	exists bool
	err    error
}

func (r splitStubRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) > 0 {
		if p, ok := dest[0].(*bool); ok {
			*p = r.exists
		}
	}
	return nil
}

type splitStubBatchRow struct {
	values [7]string
	err    error
}

func (r splitStubBatchRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != len(r.values) {
		return errors.New("unexpected batch scan destination count")
	}
	for i := range dest {
		p, ok := dest[i].(*string)
		if !ok {
			return errors.New("unexpected batch scan destination type")
		}
		*p = r.values[i]
	}
	return nil
}

type splitStubDB struct {
	memberExists bool
	batch        splitStubBatchRow
	batchMissing bool
	err          error
}

type splitClaimSourceStub struct {
	err *Error
}

func (s *splitClaimSourceStub) AuthorizeClaimSource(context.Context, Identity, string, string, string) *Error {
	return s.err
}

func (s *splitStubDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (s *splitStubDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("not supported")
}

func (s *splitStubDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	if strings.Contains(sql, "FROM collab.split_batch") {
		if s.batchMissing {
			return splitStubBatchRow{err: pgx.ErrNoRows}
		}
		return s.batch
	}
	return splitStubRow{exists: s.memberExists, err: s.err}
}

func TestDecodeSplitWorkspaceConfig(t *testing.T) {
	epicID := testUUID(t, 50001)
	storyID := testUUID(t, 50002)
	bannedAgent := testUUID(t, 50003)
	bannedGroup := testUUID(t, 50004)
	cfg, err := DecodeSplitWorkspaceConfig([]byte(`{"default_agents":{"epic":"` + epicID + `","story":"` + storyID + `"},"banned_agents":["` + bannedAgent + `"],"banned_groups":["` + bannedGroup + `"]}`))
	if err != nil {
		t.Fatalf("decode valid config: %+v", err)
	}
	if cfg.DefaultAgents[SplitKindEpic] != epicID || cfg.DefaultAgents[SplitKindStory] != storyID {
		t.Fatalf("default agents = %+v", cfg.DefaultAgents)
	}
	if len(cfg.BannedAgents) != 1 || cfg.BannedAgents[0] != bannedAgent || len(cfg.BannedGroups) != 1 || cfg.BannedGroups[0] != bannedGroup {
		t.Fatalf("bans = %+v / %+v", cfg.BannedAgents, cfg.BannedGroups)
	}
	for _, raw := range []string{"", "{}", "null"} {
		empty, derr := DecodeSplitWorkspaceConfig([]byte(raw))
		if derr != nil || len(empty.DefaultAgents) != 0 || len(empty.BannedAgents) != 0 || len(empty.BannedGroups) != 0 {
			t.Fatalf("decode %q = %+v, %+v", raw, empty, derr)
		}
	}
	bad := []string{
		`{"default_agents":{"epic":"not-a-uuid"}}`,
		`{"default_agents":{"story":"` + epicID + `"},"unknown":true}`,
		`{"default_agents":{"sub_issue":"` + epicID + `"}}`,
		`{"banned_agents":["bad"]}`,
		`{"banned_groups":"not-an-array"}`,
		`{"default_agents":[]}`,
	}
	for _, raw := range bad {
		if _, derr := DecodeSplitWorkspaceConfig([]byte(raw)); derr == nil || derr.Code != CodeInternal {
			t.Fatalf("decode invalid %s = %+v, want INTERNAL", raw, derr)
		}
	}
}

func TestSplitOptionsWorkspaceConfigDefaultsAndCapabilityFiltering(t *testing.T) {
	policyEpic := testUUID(t, 50101)
	defaultEpic := testUUID(t, 50102)
	defaultStory := testUUID(t, 50103)
	defaultIssueNoCapability := testUUID(t, 50104)
	bannedAgent := testUUID(t, 50105)
	groupMember := testUUID(t, 50106)
	explicitGroupMember := testUUID(t, 50107)
	explicitBannedGroup := testUUID(t, 50108)
	sharedGroup := testUUID(t, 50109)
	inactiveAgent := testUUID(t, 50110)
	noCapability := testUUID(t, 50111)
	normalAgent := testUUID(t, 50112)

	capability := NewMemorySplitAgentCapabilityChecker()
	workspaceCfg := NewMemorySplitWorkspaceConfigReader()
	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.IssueSupported = func() bool { return true }
		deps.Capability = capability
		deps.WorkspaceConfig = workspaceCfg
	})
	workspaceCfg.SetConfig(f.tenantA, f.wsA1, SplitWorkspaceConfig{
		DefaultAgents: map[string]string{
			SplitKindEpic:  defaultEpic,
			SplitKindStory: defaultStory,
			SplitKindIssue: defaultIssueNoCapability,
		},
		BannedAgents: []string{bannedAgent},
		BannedGroups: []string{explicitBannedGroup},
	})
	add := func(id, name string, mutate func(*SplitAgentCandidate)) {
		c := SplitAgentCandidate{
			ID: id, Name: name, TenantID: f.tenantA, WorkspaceID: f.wsA1,
			ScopeType: "workspace", ScopeID: f.wsA1, LifecycleStatus: "active", Visibility: "workspace",
			RestrictedCapable: false, // the real capability checker decides, never the raw flag
		}
		if mutate != nil {
			mutate(&c)
		}
		f.addAgent(c)
		if c.ID != bannedAgent {
			capability.SetCapability(c.ID, id != noCapability && id != defaultIssueNoCapability)
		}
	}
	add(policyEpic, "Policy Epic", nil)
	add(defaultEpic, "Workspace Epic", nil)
	add(defaultStory, "Workspace Story", nil)
	add(defaultIssueNoCapability, "Issue No Capability", nil)
	add(bannedAgent, "Banned Agent", func(c *SplitAgentCandidate) { c.GroupIDs = []string{sharedGroup} })
	add(groupMember, "Group Member", func(c *SplitAgentCandidate) { c.GroupIDs = []string{sharedGroup} })
	add(explicitGroupMember, "Explicit Group Member", func(c *SplitAgentCandidate) { c.GroupIDs = []string{explicitBannedGroup} })
	add(inactiveAgent, "Archived", func(c *SplitAgentCandidate) { c.Archived = true; c.LifecycleStatus = "active" })
	add(noCapability, "No Capability", nil)
	add(normalAgent, "Normal", nil)
	capability.SetCapability(normalAgent, true)

	req, _ := f.eligibleRequirement("workspace config split", nil)
	eligible, aerr := f.svc.Guard().EligibleAgents(f.ctx, f.human(f.memberA), &SplitResolvedSource{Scope: req.Scope})
	if aerr != nil {
		t.Fatalf("eligible agents: %+v", aerr)
	}
	got := map[string]bool{}
	for _, candidate := range eligible {
		got[candidate.ID] = true
	}
	for _, id := range []string{policyEpic, defaultEpic, defaultStory, normalAgent} {
		if !got[id] {
			t.Fatalf("eligible missing %s: %+v", id, eligible)
		}
	}
	for _, id := range []string{bannedAgent, groupMember, explicitGroupMember, inactiveAgent, noCapability, defaultIssueNoCapability} {
		if got[id] {
			t.Fatalf("eligible leaked %s: %+v", id, eligible)
		}
	}

	// Template policy beats workspace default; workspace default fills when the
	// template leaves the layer empty; an ineligible workspace default falls
	// back to manual selection.
	policy := DefaultSplitPolicyConfig()
	policy.Agents.Epic = &policyEpic
	f.splitPolicies.SetPolicy(f.tenantA, f.template.ID, 7, policy)
	resp, oerr := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if oerr != nil {
		t.Fatalf("options: %+v", oerr)
	}
	if !resp.Allowed || len(resp.Steps) != 3 {
		t.Fatalf("options allowed=%v steps=%+v blockers=%+v", resp.Allowed, resp.Steps, resp.Blockers)
	}
	if resp.Steps[0].DefaultAgentID == nil || *resp.Steps[0].DefaultAgentID != policyEpic {
		t.Fatalf("epic default = %+v, want template policy %s", resp.Steps[0], policyEpic)
	}
	if resp.Steps[1].DefaultAgentID == nil || *resp.Steps[1].DefaultAgentID != defaultStory {
		t.Fatalf("story default = %+v, want workspace default %s", resp.Steps[1], defaultStory)
	}
	if resp.Steps[2].DefaultAgentID != nil {
		t.Fatalf("issue default = %q, want nil for agent without restricted capability", *resp.Steps[2].DefaultAgentID)
	}
	for _, step := range resp.Steps {
		if !step.AgentAvailable || step.AgentUnavailableReason != "" || !step.ManualAllowed {
			t.Fatalf("step = %+v, want available with manual fallback", step)
		}
	}

	// Revoking every Agent's restricted capability disables the agent
	// operation for each layer and reports NO_ELIGIBLE_AGENT while manual
	// editing stays possible.
	for _, id := range []string{policyEpic, defaultEpic, defaultStory, normalAgent} {
		capability.SetCapability(id, false)
	}
	resp, oerr = f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if oerr != nil {
		t.Fatalf("options after capability revocation: %+v", oerr)
	}
	for _, step := range resp.Steps {
		if step.AgentAvailable || step.AgentUnavailableReason != "NO_ELIGIBLE_AGENT" {
			t.Fatalf("step = %+v, want agent unavailable NO_ELIGIBLE_AGENT", step)
		}
		if step.DefaultAgentID != nil || !step.ManualAllowed {
			t.Fatalf("step = %+v, want manual fallback with no default", step)
		}
	}
}

func TestSplitOptionsCapabilityPortUnavailableIsReported(t *testing.T) {
	f := newSplitFixtureWith(t, func(deps *SplitDeps) {
		deps.Capability = nil
	})
	agentID := testUUID(t, 50201)
	f.addAgent(SplitAgentCandidate{
		ID: agentID, Name: "Legacy Agent", TenantID: f.tenantA, WorkspaceID: f.wsA1,
		ScopeType: "workspace", ScopeID: f.wsA1, LifecycleStatus: "active", Visibility: "workspace",
		RestrictedCapable: false,
	})
	req, _ := f.eligibleRequirement("capability port unavailable", nil)
	resp, err := f.svc.Options(f.ctx, f.human(f.memberA), SplitSourceRequirement, req.ID, Scope{})
	if err != nil {
		t.Fatalf("options: %+v", err)
	}
	if len(resp.Steps) == 0 {
		t.Fatal("options returned no steps")
	}
	for _, step := range resp.Steps {
		if step.AgentAvailable || step.AgentUnavailableReason != "CAPABILITY_PORT_UNAVAILABLE" {
			t.Fatalf("step = %+v, want CAPABILITY_PORT_UNAVAILABLE", step)
		}
		if step.DefaultAgentID != nil {
			t.Fatalf("step = %+v, want no default when capability port is missing", step)
		}
		if step.Kind != SplitKindIssue && !step.ManualAllowed {
			t.Fatalf("step = %+v, want manual fallback", step)
		}
	}
}

func TestSplitClaimGuardRevocation(t *testing.T) {
	tenant := testUUID(t, 50300)
	workspace := testUUID(t, 50301)
	initiator := testUUID(t, 50303)
	otherOwner := testUUID(t, 50304)

	allowed := testUUID(t, 50310)
	privateOwnedByInitiator := testUUID(t, 50311)
	privateOwnedByOther := testUUID(t, 50312)
	banned := testUUID(t, 50313)
	groupOfBanned := testUUID(t, 50314)
	memberOfGroupWithBanned := testUUID(t, 50315)
	explicitBannedGroup := testUUID(t, 50316)
	memberOfExplicitBannedGroup := testUUID(t, 50317)
	archived := testUUID(t, 50318)
	paused := testUUID(t, 50319)
	noCapability := testUUID(t, 50320)
	otherProject := testUUID(t, 50321)

	dir := NewMemorySplitAgentDirectory()
	add := func(id string, mutate func(*SplitAgentCandidate)) {
		c := SplitAgentCandidate{
			ID: id, Name: id, TenantID: tenant, WorkspaceID: workspace,
			ScopeType: "workspace", LifecycleStatus: "active", Visibility: "workspace",
		}
		if mutate != nil {
			mutate(&c)
		}
		dir.AddAgent(c)
	}
	add(allowed, nil)
	add(privateOwnedByInitiator, func(c *SplitAgentCandidate) { c.Visibility = "private"; c.OwnerID = initiator })
	add(privateOwnedByOther, func(c *SplitAgentCandidate) { c.Visibility = "private"; c.OwnerID = otherOwner })
	add(banned, func(c *SplitAgentCandidate) { c.GroupIDs = []string{groupOfBanned} })
	add(memberOfGroupWithBanned, func(c *SplitAgentCandidate) { c.GroupIDs = []string{groupOfBanned} })
	add(memberOfExplicitBannedGroup, func(c *SplitAgentCandidate) { c.GroupIDs = []string{explicitBannedGroup} })
	add(archived, func(c *SplitAgentCandidate) { c.Archived = true })
	add(paused, func(c *SplitAgentCandidate) { c.LifecycleStatus = "paused" })
	add(noCapability, nil)
	add(otherProject, func(c *SplitAgentCandidate) { c.ScopeType = "project"; c.ScopeID = testUUID(t, 50399) })

	capability := NewMemorySplitAgentCapabilityChecker()
	for _, id := range []string{allowed, privateOwnedByInitiator, privateOwnedByOther, banned, memberOfGroupWithBanned, memberOfExplicitBannedGroup, archived, paused, otherProject} {
		capability.SetCapability(id, true)
	}
	cfg := NewMemorySplitWorkspaceConfigReader()
	cfg.SetConfig(tenant, workspace, SplitWorkspaceConfig{
		DefaultAgents: map[string]string{},
		BannedAgents:  []string{banned},
		BannedGroups:  []string{explicitBannedGroup},
	})
	batchID := testUUID(t, 50350)
	sourceID := testUUID(t, 50351)
	source := &splitClaimSourceStub{}
	db := &splitStubDB{
		memberExists: true,
		batch: splitStubBatchRow{values: [7]string{
			"workspace", workspace, "", workspace, initiator, SplitSourceRequirement, sourceID,
		}},
	}
	guard := &SplitClaimGuard{Directory: dir, Capability: capability, Config: cfg, Source: source, DB: db}
	input := func(agentID string) SplitClaimInput {
		return SplitClaimInput{
			TenantID: tenant, WorkspaceID: workspace, ScopeKind: "workspace", ScopeKey: workspace,
			BatchID: batchID, Step: SplitKindEpic, Attempt: 1, AgentID: agentID, InitiatorID: initiator,
		}
	}
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err != nil {
		t.Fatalf("eligible agent denied: %+v", err)
	}
	if err := guard.AuthorizeClaim(context.Background(), input(privateOwnedByInitiator)); err != nil {
		t.Fatalf("initiator-owned private agent denied: %+v", err)
	}
	for name, id := range map[string]string{
		"private other":           privateOwnedByOther,
		"banned agent":            banned,
		"group with banned agent": memberOfGroupWithBanned,
		"explicit banned group":   memberOfExplicitBannedGroup,
		"archived agent":          archived,
		"paused agent":            paused,
		"missing capability":      noCapability,
		"other project agent":     otherProject,
		"unknown agent":           testUUID(t, 50398),
	} {
		if err := guard.AuthorizeClaim(context.Background(), input(id)); err == nil {
			t.Fatalf("%s allowed, want denial", name)
		} else if err.Code != CodeRoleForbidden {
			t.Fatalf("%s err = %+v, want ROLE_FORBIDDEN", name, err)
		}
	}

	// Losing read access to the source while retaining workspace membership
	// blocks dispatch even though the agent is still eligible.
	source.err = ErrNotFound()
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err == nil || err.Code != CodeNotFound {
		t.Fatalf("revoked source err = %+v, want NOT_FOUND", err)
	}
	// Losing the step permission also blocks dispatch.
	source.err = ErrDenied("permission denied: epic.create")
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err == nil || err.Code != CodeDenied {
		t.Fatalf("revoked step permission err = %+v, want DENIED", err)
	}
	source.err = nil
	// A mismatched task context cannot substitute its own source/scope; the
	// batch row is authoritative.
	badScope := input(allowed)
	badScope.ScopeKey = testUUID(t, 50352)
	if err := guard.AuthorizeClaim(context.Background(), badScope); err == nil || err.Code != CodeDenied {
		t.Fatalf("scope mismatch err = %+v, want DENIED", err)
	}
	badInitiator := input(allowed)
	badInitiator.InitiatorID = otherOwner
	if err := guard.AuthorizeClaim(context.Background(), badInitiator); err == nil || err.Code != CodeDenied {
		t.Fatalf("initiator mismatch err = %+v, want DENIED", err)
	}
	db.memberExists = false
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err == nil || err.Code != CodeDenied {
		t.Fatalf("removed initiator err = %+v, want DENIED", err)
	}
	db.memberExists = true
	db.err = errors.New("db down")
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err == nil || err.Code != CodeInternal {
		t.Fatalf("member lookup error = %+v, want INTERNAL", err)
	}
	db.err = nil
	db.batchMissing = true
	if err := guard.AuthorizeClaim(context.Background(), input(allowed)); err == nil || err.Code != CodeDenied {
		t.Fatalf("missing batch err = %+v, want DENIED", err)
	}
	db.batchMissing = false
	if err := guard.AuthorizeClaim(context.Background(), SplitClaimInput{TenantID: "bad"}); err == nil || err.Code != CodeInvalidField {
		t.Fatalf("invalid input err = %+v, want INVALID_FIELD", err)
	}
}
