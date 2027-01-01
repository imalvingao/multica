package collabv1

import (
	"context"
	"strings"
	"time"
)

// SplitDeps aggregates the stores and ports used by the split eligibility,
// directory and guard surface. B7 mounts the read-only options endpoint; later
// split slices add write endpoints over the same service.
type SplitDeps struct {
	Requirements    RequirementStore
	Templates       TemplateStore
	Reviews         ReviewStore
	Baselines       BaselineStore
	Handovers       HandoverStore
	Epics           EpicStore
	Stories         StoryStore
	Solutions       SolutionStore
	Attachments     AttachmentStore
	Policies        SplitPolicyReader
	Agents          SplitAgentDirectory
	Issues          SplitIssueLookup
	Capability      SplitAgentCapabilityChecker
	WorkspaceConfig SplitWorkspaceConfigReader
	IssueProjects   SplitIssueProjectGuard
	BannedAgents    []string
	BannedGroups    []string
	// WorkspaceDefaultAgents optionally maps a split layer kind (epic, story,
	// issue) to a workspace default Agent id. Explicit step selection wins,
	// then the template split policy, then this workspace default, and finally
	// manual prefill when nothing is eligible.
	WorkspaceDefaultAgents map[string]string
	// IssueSupported reports whether the atomic issue/sub_issue creation port
	// is wired. Nil disables issue layers (manual_allowed=false and
	// PORT_UNAVAILABLE on write).
	IssueSupported func() bool
	Audit          AuditSink
	// CallAudits reads layer audit events for the in-batch call detail view.
	// When nil, an Audit sink implementing SplitCallAuditSource is used.
	CallAudits SplitCallAuditSource
	Now        func() time.Time
	// Batches persists split drafts, receipts, origins and confirmation
	// events. B5 mounts the draft and confirmation transaction framework over
	// this store; later slices reuse it.
	Batches SplitBatchStore
	// Writers maps a node kind (epic, story, issue, sub_issue) to its
	// transactional target write port. Confirmation fails with
	// PORT_UNAVAILABLE when a required node kind has no writer.
	Writers map[string]SplitTargetWriter
	// Generator starts agent candidate layers; nil disables agent layers.
	Generator SplitGenerationPort
	// Faults optionally injects failures at transaction boundaries for tests
	// and drills.
	Faults SplitFaultInjector
	// SourceLocker row-locks the source chain inside the confirmation
	// transaction. Nil skips locking (memory-backed tests).
	SourceLocker SplitSourceLocker
	// Progress reads split_progress projections for trace responses.
	Progress SplitProgressReader
	// StateSync drives the two-hop state sync recompute after a policy switch.
	StateSync SplitStateSync
	// Replay is the split.confirm outbox store used by the manual retry endpoint.
	Replay SplitReplayStore
	// ExternalConfig reads the shared external-executor switch and generation.
	// Nil keeps split writes on the legacy local executor.
	ExternalConfig SplitExternalConfigReader
	// ExternalOptions resolves external-mode profile options per layer; nil
	// keeps the local agent options response.
	ExternalOptions SplitExternalOptionsProvider
	// ExternalBindings revalidates and resolves external profile/agent
	// bindings; nil rejects external profile writes with 503.
	ExternalBindings SplitExternalBindingResolver
}

// SplitService owns the split options read model and the shared eligibility,
// directory and authorization guard used by all split flows.
type SplitService struct {
	Requirements           RequirementStore
	Templates              TemplateStore
	Reviews                ReviewStore
	Baselines              BaselineStore
	Handovers              HandoverStore
	Epics                  EpicStore
	Stories                StoryStore
	Solutions              SolutionStore
	Attachments            AttachmentStore
	Policies               SplitPolicyReader
	Agents                 SplitAgentDirectory
	Issues                 SplitIssueLookup
	Capability             SplitAgentCapabilityChecker
	WorkspaceConfig        SplitWorkspaceConfigReader
	IssueProjects          SplitIssueProjectGuard
	WorkspaceDefaultAgents map[string]string
	IssueSupported         func() bool
	Audit                  AuditSink
	CallAudits             SplitCallAuditSource
	Now                    func() time.Time
	Batches                SplitBatchStore
	Writers                map[string]SplitTargetWriter
	Generator              SplitGenerationPort
	Faults                 SplitFaultInjector
	SourceLocker           SplitSourceLocker
	Progress               SplitProgressReader
	StateSync              SplitStateSync
	Replay                 SplitReplayStore
	ExternalConfig         SplitExternalConfigReader
	ExternalOptions        SplitExternalOptionsProvider
	ExternalBindings       SplitExternalBindingResolver

	guard    *SplitGuard
	resolver *SplitEligibilityResolver
	authz    *Authorizer
}

// NewSplitService builds the split service from dependency ports.
func NewSplitService(deps SplitDeps) *SplitService {
	svc := &SplitService{
		Requirements:           deps.Requirements,
		Templates:              deps.Templates,
		Reviews:                deps.Reviews,
		Baselines:              deps.Baselines,
		Handovers:              deps.Handovers,
		Epics:                  deps.Epics,
		Stories:                deps.Stories,
		Solutions:              deps.Solutions,
		Attachments:            deps.Attachments,
		Policies:               deps.Policies,
		Agents:                 deps.Agents,
		Issues:                 deps.Issues,
		Capability:             deps.Capability,
		WorkspaceConfig:        deps.WorkspaceConfig,
		IssueProjects:          deps.IssueProjects,
		WorkspaceDefaultAgents: cloneStringMap(deps.WorkspaceDefaultAgents),
		IssueSupported:         deps.IssueSupported,
		Audit:                  deps.Audit,
		CallAudits:             deps.CallAudits,
		Now:                    deps.Now,
		Batches:                deps.Batches,
		Writers:                cloneSplitWriters(deps.Writers),
		Generator:              deps.Generator,
		Faults:                 deps.Faults,
		SourceLocker:           deps.SourceLocker,
		Progress:               deps.Progress,
		StateSync:              deps.StateSync,
		Replay:                 deps.Replay,
		ExternalConfig:         deps.ExternalConfig,
		ExternalOptions:        deps.ExternalOptions,
		ExternalBindings:       deps.ExternalBindings,
	}
	if svc.Audit == nil {
		svc.Audit = NopAuditSink{}
	}
	if svc.CallAudits == nil {
		if src, ok := svc.Audit.(SplitCallAuditSource); ok {
			svc.CallAudits = src
		}
	}
	if svc.Now == nil {
		svc.Now = time.Now
	}
	svc.resolver = &SplitEligibilityResolver{
		Requirements: svc.Requirements,
		Templates:    svc.Templates,
		Reviews:      svc.Reviews,
		Baselines:    svc.Baselines,
		Handovers:    svc.Handovers,
		Epics:        svc.Epics,
		Stories:      svc.Stories,
		Solutions:    svc.Solutions,
		Attachments:  svc.Attachments,
		Policies:     svc.Policies,
		Issues:       svc.Issues,
	}
	svc.guard = &SplitGuard{
		Resolver:      svc.resolver,
		Directory:     svc.Agents,
		Capability:    svc.Capability,
		Config:        svc.WorkspaceConfig,
		IssueProjects: svc.IssueProjects,
		BannedAgents:  append([]string{}, deps.BannedAgents...),
		BannedGroups:  append([]string{}, deps.BannedGroups...),
	}
	return svc
}

// Guard returns the shared split guard; later slices mount additional routes
// on the same service and reuse this guard.
func (s *SplitService) Guard() *SplitGuard { return s.guard }

// Resolver returns the shared eligibility resolver.
func (s *SplitService) Resolver() *SplitEligibilityResolver { return s.resolver }

// SetAuthorizer binds the mounted ScopePort to the service guard and resolver.
// It is called by RegisterSplitRoutes and by tests mounting the service.
func (s *SplitService) SetAuthorizer(a *Authorizer) {
	s.authz = a
	if s.guard != nil {
		s.guard.Authz = a
	}
	if s.resolver != nil {
		s.resolver.Authz = a
	}
	if a != nil {
		if a.Audit != nil && s.Audit == nil {
			s.Audit = a.Audit
		}
		if a.Now != nil {
			s.Now = a.Now
		}
	}
}

func cloneSplitWriters(in map[string]SplitTargetWriter) map[string]SplitTargetWriter {
	if in == nil {
		return nil
	}
	out := make(map[string]SplitTargetWriter, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *SplitService) issueSupported() bool {
	return s != nil && s.IssueSupported != nil && s.IssueSupported()
}

// Options evaluates split eligibility for a requirement, epic, or story and
// returns blockers, trusted prefill, selectable layers with default Agents,
// existing downstream children and the canonical snapshot hash.
func (s *SplitService) Options(ctx context.Context, ident Identity, kind, sourceID string, requested Scope) (*SplitOptionsResponse, *Error) {
	if s == nil || s.resolver == nil || s.guard == nil {
		return nil, ErrInternal()
	}
	kind = strings.TrimSpace(kind)
	sourceID = strings.TrimSpace(sourceID)
	base, err := s.resolver.LoadBase(ctx, ident, kind, sourceID)
	if err != nil {
		if err.Code == CodeNotFound {
			s.guard.AuditMissingSource(ctx, ident, kind, sourceID)
		}
		return nil, err
	}
	if err := s.guard.AuthorizeSourceRead(ctx, ident, &base, requested); err != nil {
		return nil, err
	}
	src, err := s.resolver.Evaluate(ctx, ident, base)
	if err != nil {
		return nil, err
	}
	workspaceCfg, cfgErr := s.guard.workspaceConfig(ctx, src)
	if cfgErr != nil {
		return nil, cfgErr
	}
	eligible, err := s.guard.eligibleAgentsWithConfig(ctx, ident, src, workspaceCfg)
	if err != nil {
		return nil, err
	}
	workspaceDefaults := mergeSplitWorkspaceDefaults(s.WorkspaceDefaultAgents, workspaceCfg.DefaultAgents)
	unavailable := s.splitAgentUnavailableReason(eligible)
	blockers := append([]SplitBlocker{}, src.Blockers...)
	if blockers == nil {
		blockers = []SplitBlocker{}
	}
	// Evaluate filters existing downstream targets per hop with this request
	// identity before they reach this read model; unfiltered IDs and titles
	// never leave the resolver.
	existing := append([]SplitExisting{}, src.Existing...)
	if existing == nil {
		existing = []SplitExisting{}
	}
	externalCfg, cfgErr := s.splitExternalConfig(ctx, src.Scope)
	if cfgErr != nil {
		return nil, cfgErr
	}
	executor := SplitExecutorLocal
	generation := int64(0)
	steps := s.optionsSteps(src, eligible, workspaceDefaults, unavailable)
	if externalCfg.Enabled {
		if s.ExternalOptions == nil {
			return nil, splitErrLLMUnavailable("options")
		}
		resolved, rerr := s.ExternalOptions.ResolveSplitExternalOptions(ctx, ident, src, workspaceCfg, externalCfg)
		if rerr != nil {
			return nil, rerr
		}
		executor = SplitExecutorExternal
		generation = externalCfg.Generation
		steps = make([]SplitOptionStep, 0, len(resolved.Steps))
		for _, step := range resolved.Steps {
			if step.Profiles == nil {
				step.Profiles = []SplitProfileOption{}
			}
			if step.DefaultProfileID != nil && !splitProfileOptionExists(step.Profiles, *step.DefaultProfileID) {
				step.DefaultProfileID = nil
			}
			if step.Blocker == nil && len(step.Profiles) == 0 && step.AgentAvailable {
				step.AgentAvailable = false
			}
			steps = append(steps, step)
		}
	}
	resp := &SplitOptionsResponse{
		Allowed:      len(blockers) == 0,
		Blockers:     blockers,
		SourceRev:    src.Rev,
		BaselineID:   src.BaselineID,
		SnapshotHash: src.SnapshotHash,
		Executor:     executor,
		Generation:   generation,
		Steps:        steps,
		Prefill:      splitOptionsPrefill(src),
		Existing:     existing,
		PolicyRev:    src.PolicyRev,
	}
	return resp, nil
}

func splitProfileOptionExists(profiles []SplitProfileOption, id string) bool {
	for _, profile := range profiles {
		if profile.ID == id {
			return true
		}
	}
	return false
}

func mergeSplitWorkspaceDefaults(base, dynamic map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range dynamic {
		out[k] = v
	}
	return out
}

func (s *SplitService) splitAgentUnavailableReason(eligible []SplitAgentCandidate) string {
	if len(eligible) > 0 {
		return ""
	}
	if s == nil || s.Agents == nil {
		return "ELIGIBILITY_PORT_UNAVAILABLE"
	}
	if s.Capability == nil {
		return "CAPABILITY_PORT_UNAVAILABLE"
	}
	return "NO_ELIGIBLE_AGENT"
}

func (s *SplitService) optionsSteps(src *SplitResolvedSource, eligible []SplitAgentCandidate, workspaceDefaults map[string]string, unavailableReason string) []SplitOptionStep {
	if src == nil {
		return []SplitOptionStep{}
	}
	issueSupported := s.issueSupported()
	chain := []string{}
	switch src.Kind {
	case SplitSourceRequirement:
		chain = []string{SplitKindEpic, SplitKindStory, SplitKindIssue}
	case SplitSourceEpic:
		chain = []string{SplitKindStory, SplitKindIssue}
	case SplitSourceStory:
		if src.ExistingPrimaryID != "" {
			chain = []string{SplitKindSubIssue}
		} else {
			chain = []string{SplitKindIssue}
		}
	}
	steps := make([]SplitOptionStep, 0, len(chain))
	for _, kind := range chain {
		manual := true
		if kind == SplitKindIssue || kind == SplitKindSubIssue {
			manual = issueSupported
		}
		var defaultAgent *string
		if manual {
			defaultAgent = splitResolveDefaultAgent(kind, src.Policy, eligible, workspaceDefaults)
		}
		steps = append(steps, SplitOptionStep{
			Kind:                   kind,
			DefaultAgentID:         defaultAgent,
			ManualAllowed:          manual,
			AgentAvailable:         len(eligible) > 0,
			AgentUnavailableReason: unavailableReason,
			Profiles:               []SplitProfileOption{},
		})
	}
	return steps
}

func splitResolveDefaultAgent(kind string, policy SplitPolicyConfig, eligible []SplitAgentCandidate, workspaceDefaults map[string]string) *string {
	var configured *string
	switch kind {
	case SplitKindEpic:
		configured = policy.Agents.Epic
	case SplitKindStory:
		configured = policy.Agents.Story
	case SplitKindIssue:
		configured = policy.Agents.Issue
	}
	if configured != nil {
		if _, ok := FindSplitAgent(eligible, *configured); ok {
			id := *configured
			return &id
		}
	}
	if fallback := strings.TrimSpace(workspaceDefaults[kind]); fallback != "" {
		if _, ok := FindSplitAgent(eligible, fallback); ok {
			id := fallback
			return &id
		}
	}
	return nil
}

func splitOptionsPrefill(src *SplitResolvedSource) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	out := splitPrefillMap(src.Prefill)
	unmapped := append([]string{}, src.UnmappedFields...)
	if unmapped == nil {
		unmapped = []string{}
	}
	out["unmapped_fields"] = unmapped
	snap := src.Snapshot
	if snap.RequirementID == "" {
		return out
	}
	constraints := append([]string{}, snap.Constraints...)
	if constraints == nil {
		constraints = []string{}
	}
	roles := append([]RequirementRole{}, snap.Roles...)
	if roles == nil {
		roles = []RequirementRole{}
	}
	attachments := append([]SplitAttachmentRef{}, snap.Attachments...)
	if attachments == nil {
		attachments = []SplitAttachmentRef{}
	}
	out["requirement_id"] = snap.RequirementID
	out["requirement_rev"] = snap.RequirementRev
	out["requirement_code"] = snap.RequirementCode
	out["requirement_title"] = snap.RequirementTitle
	out["baseline_id"] = snap.BaselineID
	out["baseline_no"] = snap.BaselineNo
	out["goal"] = snap.Goal
	out["scope"] = snap.Scope
	out["goal_scope"] = snap.GoalScope
	out["constraints"] = constraints
	out["roles"] = roles
	out["attachments"] = attachments
	return out
}

func splitPrefillMap(fields SplitNodeFields) map[string]any {
	criteria := append([]string{}, fields.Criteria...)
	if criteria == nil {
		criteria = []string{}
	}
	followers := append([]string{}, fields.Followers...)
	if followers == nil {
		followers = []string{}
	}
	refs := append([]string{}, fields.SolutionRefs...)
	if refs == nil {
		refs = []string{}
	}
	custom := cloneValues(fields.Custom)
	if custom == nil {
		custom = map[string]any{}
	}
	var owner any
	if fields.Owner != nil {
		owner = map[string]any{"type": fields.Owner.Type, "id": fields.Owner.ID}
	}
	return map[string]any{
		"title":         fields.Title,
		"description":   fields.Description,
		"criteria":      criteria,
		"priority":      fields.Priority,
		"owner":         owner,
		"followers":     followers,
		"solution_refs": refs,
		"custom":        custom,
	}
}
