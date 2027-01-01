package collabv1

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// SplitExternalCallFacts identifies one persisted external split call during
// pre-send and pre-writeback revalidation. The worker passes only server-owned
// facts already captured on the batch, step and attempt rows.
type SplitExternalCallFacts struct {
	TenantID       string
	WorkspaceID    string
	ProjectID      string
	BatchID        string
	AttemptID      string
	CallID         string
	Step           string
	Attempt        int
	ProfileID      string
	AgentID        string
	Model          string
	TemplateDigest string
	Generation     int64
	PolicyRev      int64
	SourceKind     string
	SourceID       string
	SourceRev      int64
	SnapshotHash   string
	BaselineID     string
}

// SplitExternalConfigAdapter implements the external configuration, options
// and binding ports over the in-process splitllm configuration plus the
// shared PostgreSQL state row and workspace split configuration.
type SplitExternalConfigAdapter struct {
	LocalConfig    func() (splitllm.Config, error)
	State          splitllm.StateStore
	Authz          *Authorizer
	Resolver       *SplitEligibilityResolver
	Guard          *SplitGuard
	Config         SplitWorkspaceConfigReader
	Directory      SplitAgentDirectory
	IssueSupported func() bool
	// BannedAgents and BannedGroups are the deployment-controlled fixed
	// protected target ids (the two protected dispatch-prohibited Agents and
	// their Squad).
	// They come from a controlled source, never from mutable workspace settings,
	// and are merged with workspace exclusions on every recomputation.
	BannedAgents []string
	BannedGroups []string
	// ProtectedTargetsErr fails closed when the fixed protected ids could not
	// be loaded from their controlled source.
	ProtectedTargetsErr error
	// ModelPolicy is the optional enterprise workspace model policy projection
	// (workspace choices, enterprise defaults, availability and workspace
	// policy revision). Nil keeps the legacy deployment-wide behavior.
	ModelPolicy SplitWorkspaceModelPolicyLoader
	// TenantResolver resolves the immutable per-(tenant, workspace) config,
	// state and workspace model policy from the primary database (ARC-MUL-430
	// 3.4.1). When set the adapter runs in tenant mode: LocalConfig, State and
	// ModelPolicy are ignored and there is no fallback to any deployment
	// singleton. The production wiring injects it explicitly for tenant mode
	// and installs a fail-closed resolver when dependencies are missing.
	TenantResolver SplitTenantResolver
	Batches        SplitBatchStore
	Now            func() time.Time
}

// NewSplitExternalConfigAdapter builds the production external adapter.
func NewSplitExternalConfigAdapter(deps SplitExternalConfigAdapter) *SplitExternalConfigAdapter {
	adapter := deps
	if adapter.LocalConfig == nil {
		adapter.LocalConfig = splitllm.LoadFromEnv
	}
	return &adapter
}

var _ SplitExternalConfigReader = (*SplitExternalConfigAdapter)(nil)
var _ SplitExternalOptionsProvider = (*SplitExternalConfigAdapter)(nil)
var _ SplitExternalBindingResolver = (*SplitExternalConfigAdapter)(nil)

func (a *SplitExternalConfigAdapter) now() time.Time {
	if a != nil && a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// ready loads and cross-checks the process-local configuration and the shared
// multi-instance state. Any missing configuration, invalid digest, mismatch or
// unavailable state fails closed.
func (a *SplitExternalConfigAdapter) ready(ctx context.Context) (splitllm.Config, splitllm.SharedState, *Error) {
	if a == nil || a.LocalConfig == nil || a.State == nil {
		return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("config")
	}
	cfg, err := a.LocalConfig()
	if err != nil {
		return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("config")
	}
	if err := cfg.Validate(); err != nil {
		return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("config")
	}
	state, err := a.State.Load(ctx)
	if err != nil {
		return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("state")
	}
	if state.Rev < 1 {
		return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("state")
	}
	if state.Enabled {
		if !cfg.Enabled || state.Generation < 1 || state.Generation != cfg.Generation || state.Digest != cfg.Digest() {
			return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("config")
		}
		if a.ProtectedTargetsErr != nil || !splitProtectedTargetsReady(a.BannedAgents, a.BannedGroups) {
			return splitllm.Config{}, splitllm.SharedState{}, splitErrLLMUnavailable("protected_targets")
		}
	}
	return cfg, state, nil
}

// LoadSplitExternalConfig returns the shared switch and generation. The
// process-local enabled flag and shared enabled flag are both required for
// egress; a shared-enabled state without a matching local configuration fails
// closed instead of silently falling back.
func (a *SplitExternalConfigAdapter) LoadSplitExternalConfig(ctx context.Context, tenantID, workspaceID string) (SplitExternalConfig, *Error) {
	if !ValidUUID(tenantID) || !ValidUUID(workspaceID) {
		return SplitExternalConfig{}, ErrInternal()
	}
	if a.tenantMode() {
		return a.loadTenantExternalConfig(ctx, tenantID, workspaceID)
	}
	cfg, state, err := a.ready(ctx)
	if err != nil {
		return SplitExternalConfig{}, err
	}
	if !state.Enabled || !cfg.Enabled {
		return SplitExternalConfig{Enabled: false}, nil
	}
	policy, perr := a.modelPolicy(ctx, tenantID, workspaceID)
	if perr != nil {
		return SplitExternalConfig{}, perr
	}
	if policy != nil {
		return SplitExternalConfig{
			Enabled:           true,
			Generation:        state.Generation,
			PolicyRev:         policy.PolicyRev,
			UnavailableReason: policy.UnavailableReason,
		}, nil
	}
	return SplitExternalConfig{Enabled: true, Generation: state.Generation, PolicyRev: state.Rev}, nil
}

func splitExternalBindingDenied() *Error {
	return newError(403, CodeRoleForbidden, "profile binding is not allowed", "binding")
}

// splitProhibitedAgentName reports whether an Agent display name matches a
// protected dispatch-prohibited target. Stable ids from the controlled
// protected-target source are the primary enforcement; the normalized name
// check remains defense in depth for unconfigured test harnesses.
func splitProhibitedAgentName(name string) bool {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return strings.Contains(b.String(), "dsharness")
}

type splitExternalAllowAllCapability struct{}

func (splitExternalAllowAllCapability) SupportsRestrictedTask(context.Context, SplitAgentCandidate) (bool, *Error) {
	// External execution does not start the Agent runtime; the server-owned
	// permit, whitelist and directory eligibility checks gate egress instead.
	return true, nil
}

// eligibleExternalAgents recomputes workspace-visible individual Agents from
// the current directory, applying platform and workspace bans, prohibiting the
// protected dispatch targets and every squad containing them.
func (a *SplitExternalConfigAdapter) eligibleExternalAgents(ctx context.Context, ident Identity, src *SplitResolvedSource, wsCfg SplitWorkspaceConfig) ([]SplitAgentCandidate, *Error) {
	if a == nil || src == nil {
		return []SplitAgentCandidate{}, nil
	}
	if a.Directory == nil {
		return []SplitAgentCandidate{}, nil
	}
	candidates, err := a.Directory.ListSplitAgents(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
	if err != nil {
		return nil, err
	}
	bannedAgents := append(append([]string{}, a.BannedAgents...), wsCfg.BannedAgents...)
	for _, candidate := range candidates {
		if splitProhibitedAgentName(candidate.Name) {
			bannedAgents = append(bannedAgents, candidate.ID)
		}
	}
	bannedGroups := append(append([]string{}, a.BannedGroups...), wsCfg.BannedGroups...)
	projectID := ""
	if src.Scope.Kind == ScopeKindProject {
		projectID = src.Scope.ProjectID
	}
	return FilterSplitAgents(ctx, candidates, SplitDirectoryFilter{
		TenantID:        src.Scope.TenantID,
		WorkspaceID:     src.Scope.WorkspaceID,
		ViewerID:        effectiveUser(ident),
		ProjectID:       projectID,
		StrictWorkspace: true,
		BannedAgentIDs:  bannedAgents,
		BannedGroupIDs:  bannedGroups,
	}, splitExternalAllowAllCapability{})
}

func (a *SplitExternalConfigAdapter) workspaceCfg(ctx context.Context, src *SplitResolvedSource) (SplitWorkspaceConfig, *Error) {
	if a == nil || a.Config == nil || src == nil {
		return emptySplitWorkspaceConfig(), nil
	}
	return a.Config.LoadSplitWorkspaceConfig(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
}

// splitExternalBindingAgent resolves the Agent configured for a step/profile.
// Precedence: explicit workspace binding for the step and profile (presence,
// even if the value is invalid, stops the search), then the template split
// policy Agent for the step (presence stops the search), then the workspace
// default Agent for the step. Only a missing value continues the search.
func splitExternalBindingAgent(step, profileID string, src *SplitResolvedSource, wsCfg SplitWorkspaceConfig) (string, bool) {
	if byProfile, ok := wsCfg.Bindings[step]; ok {
		if agentID, exists := byProfile[profileID]; exists {
			return agentID, true
		}
	}
	if src != nil {
		var configured *string
		switch step {
		case SplitKindEpic:
			configured = src.Policy.Agents.Epic
		case SplitKindStory:
			configured = src.Policy.Agents.Story
		case SplitKindIssue:
			configured = src.Policy.Agents.Issue
		}
		if configured != nil {
			return *configured, true
		}
	}
	if agentID := strings.TrimSpace(wsCfg.DefaultAgents[step]); agentID != "" {
		return agentID, true
	}
	return "", false
}

func (a *SplitExternalConfigAdapter) stepPermitted(ctx context.Context, ident Identity, src *SplitResolvedSource, step string) (bool, *Error) {
	if a == nil || a.Authz == nil || src == nil {
		return false, nil
	}
	allowed, err := a.Authz.EffectiveScopePermission(ctx, ident, splitTargetPermission(step), src.Scope)
	if err != nil {
		return false, err
	}
	return allowed, nil
}

// bindingAgentStepPermitted re-checks the bound Agent principal's own step
// permission in addition to the human caller's permission. External execution
// never starts the Agent runtime, but the bound Agent must still be an active,
// workspace-scoped principal explicitly granted the target step action.
func (a *SplitExternalConfigAdapter) bindingAgentStepPermitted(ctx context.Context, ident Identity, src *SplitResolvedSource, step, agentID string) (bool, *Error) {
	if a == nil || a.Authz == nil || src == nil || !ValidUUID(agentID) {
		return false, nil
	}
	caller := effectiveUser(ident)
	if caller == "" {
		return false, nil
	}
	agentIdent := Identity{
		TenantID:        src.Scope.TenantID,
		UserID:          caller,
		EffectiveUserID: caller,
		AgentID:         agentID,
		ActorType:       authz.ActorAgent,
		Source:          authz.SourceTaskToken,
		CredentialType:  "task_token",
	}
	allowed, err := a.Authz.EffectiveScopePermission(ctx, agentIdent, splitTargetPermission(step), src.Scope)
	if err != nil {
		return false, err
	}
	return allowed, nil
}

func splitExternalStepChain(src *SplitResolvedSource, issueSupported bool) []SplitOptionStep {
	if src == nil {
		return []SplitOptionStep{}
	}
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
		steps = append(steps, SplitOptionStep{
			Kind:          kind,
			ManualAllowed: manual,
			Profiles:      []SplitProfileOption{},
		})
	}
	return steps
}

// splitBlockedExternalSteps marks every external step unavailable with a safe
// reason code while preserving the manual fallback. No management field is
// ever placed in the response.
func splitBlockedExternalSteps(steps []SplitOptionStep, reason string) []SplitOptionStep {
	if strings.TrimSpace(reason) == "" {
		reason = "MISSING"
	}
	for i := range steps {
		steps[i].Profiles = []SplitProfileOption{}
		steps[i].DefaultProfileID = nil
		steps[i].DefaultAgentID = nil
		steps[i].AgentAvailable = false
		steps[i].AgentUnavailableReason = reason
		steps[i].Blocker = &SplitBlocker{Code: reason, Field: "steps[" + itoa(i) + "].profiles"}
	}
	return steps
}

// ResolveSplitExternalOptions returns per-step qualified profiles. Only
// non-secret profile fields are exposed; missing permits, whitelist entry,
// bindings, eligible Agents or actor permissions produce an empty profile list
// with NO_ELIGIBLE_PROFILE (or NO_BINDING when a candidate profile has no
// effective binding) while preserving the manual fallback.
func (a *SplitExternalConfigAdapter) ResolveSplitExternalOptions(ctx context.Context, ident Identity, src *SplitResolvedSource, workspaceCfg SplitWorkspaceConfig, cfg SplitExternalConfig) (SplitExternalOptions, *Error) {
	if a == nil || src == nil {
		return SplitExternalOptions{}, ErrInternal()
	}
	issueSupported := true
	if a.IssueSupported != nil {
		issueSupported = a.IssueSupported()
	}
	steps := splitExternalStepChain(src, issueSupported)
	if a.tenantMode() {
		localCfg, state, policy, rerr := a.tenantScopeState(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
		if rerr != nil {
			return SplitExternalOptions{}, rerr
		}
		if !policy.Available {
			return SplitExternalOptions{Steps: splitBlockedExternalSteps(steps, policy.UnavailableReason)}, nil
		}
		if !state.Enabled || !localCfg.Enabled {
			return SplitExternalOptions{Steps: splitBlockedExternalSteps(steps, string(modelapi.ReasonInvalid))}, nil
		}
		return a.resolveSplitOptionsCore(ctx, ident, src, workspaceCfg, cfg, localCfg, state, &policy, steps)
	}
	policy, perr := a.modelPolicy(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
	if perr != nil {
		return SplitExternalOptions{}, perr
	}
	if cfg.UnavailableReason != "" {
		return SplitExternalOptions{Steps: splitBlockedExternalSteps(steps, cfg.UnavailableReason)}, nil
	}
	if policy != nil && !policy.Available {
		return SplitExternalOptions{Steps: splitBlockedExternalSteps(steps, policy.UnavailableReason)}, nil
	}
	localCfg, state, rerr := a.ready(ctx)
	if rerr != nil {
		return SplitExternalOptions{}, rerr
	}
	return a.resolveSplitOptionsCore(ctx, ident, src, workspaceCfg, cfg, localCfg, state, policy, steps)
}

func (a *SplitExternalConfigAdapter) resolveSplitOptionsCore(ctx context.Context, ident Identity, src *SplitResolvedSource, workspaceCfg SplitWorkspaceConfig, cfg SplitExternalConfig, localCfg splitllm.Config, state splitllm.SharedState, policy *SplitWorkspaceModelPolicy, steps []SplitOptionStep) (SplitExternalOptions, *Error) {
	expectedPolicyRev := splitExternalPolicyRev(policy, state)
	if !state.Enabled || !localCfg.Enabled || state.Generation != cfg.Generation || expectedPolicyRev != cfg.PolicyRev {
		return SplitExternalOptions{}, splitErrLLMUnavailable("options")
	}
	allowedWorkspace := localCfg.Allows(src.Scope.TenantID, src.Scope.WorkspaceID)
	eligible, err := a.eligibleExternalAgents(ctx, ident, src, workspaceCfg)
	if err != nil {
		return SplitExternalOptions{}, err
	}
	var projectedDefaults map[string]string
	if policy != nil {
		projectedDefaults = modelapi.ProjectStepDefaults(policy.EnterpriseDefaults, policy.Choices)
	}
	for i := range steps {
		step := &steps[i]
		step.Profiles = []SplitProfileOption{}
		step.Blocker = &SplitBlocker{Code: "NO_ELIGIBLE_PROFILE", Field: "steps[" + itoa(i) + "].profiles"}
		step.AgentAvailable = false
		step.AgentUnavailableReason = "NO_ELIGIBLE_PROFILE"
		if !allowedWorkspace || step.Kind == SplitKindSubIssue {
			continue
		}
		permitted, perr := a.stepPermitted(ctx, ident, src, step.Kind)
		if perr != nil {
			return SplitExternalOptions{}, perr
		}
		if !permitted {
			continue
		}
		explicitChoice := ""
		hasExplicitChoice := false
		if policy != nil {
			if choice, ok := policy.Choices[step.Kind]; ok && strings.TrimSpace(choice) != "" {
				explicitChoice = choice
				hasExplicitChoice = true
			}
		}
		missingBinding := false
		for _, profile := range localCfg.Profiles {
			if hasExplicitChoice && profile.ID != explicitChoice {
				continue
			}
			if !splitllm.ProfileSupportsStep(profile, step.Kind) {
				continue
			}
			if _, _, ok := localCfg.Profile(profile.ID); !ok {
				continue
			}
			agentID, bound := splitExternalBindingAgent(step.Kind, profile.ID, src, workspaceCfg)
			if !bound {
				missingBinding = true
				continue
			}
			if _, ok := FindSplitAgent(eligible, agentID); !ok {
				continue
			}
			agentAllowed, aperr := a.bindingAgentStepPermitted(ctx, ident, src, step.Kind, agentID)
			if aperr != nil {
				return SplitExternalOptions{}, aperr
			}
			if !agentAllowed {
				continue
			}
			step.Profiles = append(step.Profiles, SplitProfileOption{
				ID:              profile.ID,
				Label:           profile.Label,
				Model:           profile.Model,
				TemplateVersion: profile.TemplateVersion,
				AgentID:         agentID,
			})
		}
		if len(step.Profiles) == 0 {
			if policy != nil && missingBinding {
				step.Blocker = &SplitBlocker{Code: "NO_BINDING", Field: "steps[" + itoa(i) + "].profiles"}
				step.AgentUnavailableReason = "NO_BINDING"
			}
			continue
		}
		step.Blocker = nil
		step.AgentAvailable = true
		step.AgentUnavailableReason = ""
		defaultID := ""
		if policy != nil {
			defaultID = strings.TrimSpace(projectedDefaults[step.Kind])
		} else {
			defaultID = strings.TrimSpace(workspaceCfg.DefaultProfiles[step.Kind])
		}
		if defaultID != "" {
			for _, option := range step.Profiles {
				if option.ID == defaultID {
					id := defaultID
					agentID := option.AgentID
					step.DefaultProfileID = &id
					step.DefaultAgentID = &agentID
					break
				}
			}
		}
	}
	return SplitExternalOptions{Steps: steps}, nil
}

// ResolveSplitBinding revalidates a profile/agent binding against the current
// configuration, workspace bindings, directory eligibility, actor permissions
// and generation, returning the server-owned snapshot.
func (a *SplitExternalConfigAdapter) ResolveSplitBinding(ctx context.Context, ident Identity, src *SplitResolvedSource, req SplitExternalBindingRequest) (SplitExternalBindingResolution, *Error) {
	if a == nil || src == nil {
		return SplitExternalBindingResolution{}, ErrNotFound()
	}
	if a.Guard == nil || a.Authz == nil {
		return SplitExternalBindingResolution{}, ErrInternal()
	}
	if err := a.Guard.AuthorizeSourceRead(ctx, ident, src, src.Scope); err != nil {
		return SplitExternalBindingResolution{}, err
	}
	if !ident.IsHuman() || ident.IsAgent() {
		return SplitExternalBindingResolution{}, ErrHumanRequired("split writes require a human session")
	}
	if req.Step != SplitKindEpic && req.Step != SplitKindStory && req.Step != SplitKindIssue {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	var localCfg splitllm.Config
	var state splitllm.SharedState
	var policy *SplitWorkspaceModelPolicy
	if a.tenantMode() {
		tenantCfg, tenantState, tenantPolicy, rerr := a.tenantScopeState(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
		if rerr != nil {
			return SplitExternalBindingResolution{}, rerr
		}
		if !tenantPolicy.Available || !tenantState.Enabled || !tenantCfg.Enabled {
			return SplitExternalBindingResolution{}, splitErrLLMUnavailable("binding")
		}
		localCfg, state, policy = tenantCfg, tenantState, &tenantPolicy
	} else {
		var perr *Error
		policy, perr = a.modelPolicy(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
		if perr != nil {
			return SplitExternalBindingResolution{}, perr
		}
		if policy != nil && !policy.Available {
			return SplitExternalBindingResolution{}, splitErrLLMUnavailable("binding")
		}
		var rerr *Error
		localCfg, state, rerr = a.ready(ctx)
		if rerr != nil {
			return SplitExternalBindingResolution{}, rerr
		}
		if !state.Enabled || !localCfg.Enabled {
			return SplitExternalBindingResolution{}, splitErrLLMUnavailable("binding")
		}
	}
	return a.resolveSplitBindingState(ctx, ident, src, req, policy, localCfg, state)
}

func (a *SplitExternalConfigAdapter) resolveSplitBindingState(ctx context.Context, ident Identity, src *SplitResolvedSource, req SplitExternalBindingRequest, policy *SplitWorkspaceModelPolicy, localCfg splitllm.Config, state splitllm.SharedState) (SplitExternalBindingResolution, *Error) {
	if req.Generation != state.Generation {
		return SplitExternalBindingResolution{}, newError(409, "REV_CONFLICT", "external configuration generation changed; refresh split options", "binding.generation")
	}
	if !localCfg.Allows(src.Scope.TenantID, src.Scope.WorkspaceID) {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	permitted, perr := a.stepPermitted(ctx, ident, src, req.Step)
	if perr != nil {
		return SplitExternalBindingResolution{}, perr
	}
	if !permitted {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	requestedProfileID := strings.TrimSpace(req.ProfileID)
	if policy != nil {
		if choice, ok := policy.Choices[req.Step]; ok && strings.TrimSpace(choice) != "" && requestedProfileID != choice {
			// An explicit workspace choice restricts this step to the chosen
			// profile; never fall back to another profile or enterprise default.
			return SplitExternalBindingResolution{}, newError(409, "REV_CONFLICT", "workspace model choice restricts this step; refresh split options", "binding.profile_id")
		}
	}
	profile, _, ok := localCfg.Profile(requestedProfileID)
	if !ok || !splitllm.ProfileSupportsStep(profile, req.Step) {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	wsCfg, cfgErr := a.workspaceCfg(ctx, src)
	if cfgErr != nil {
		return SplitExternalBindingResolution{}, cfgErr
	}
	boundAgent, bound := splitExternalBindingAgent(req.Step, profile.ID, src, wsCfg)
	if !bound || !ValidUUID(boundAgent) {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	if req.AgentID != "" && req.AgentID != boundAgent {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	eligible, err := a.eligibleExternalAgents(ctx, ident, src, wsCfg)
	if err != nil {
		return SplitExternalBindingResolution{}, err
	}
	if _, ok := FindSplitAgent(eligible, boundAgent); !ok {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	agentAllowed, aperr := a.bindingAgentStepPermitted(ctx, ident, src, req.Step, boundAgent)
	if aperr != nil {
		return SplitExternalBindingResolution{}, aperr
	}
	if !agentAllowed {
		return SplitExternalBindingResolution{}, splitExternalBindingDenied()
	}
	return SplitExternalBindingResolution{
		ProfileID:      profile.ID,
		AgentID:        boundAgent,
		Generation:     state.Generation,
		Model:          profile.Model,
		TemplateDigest: profile.TemplateDigest,
		PolicyRev:      splitExternalPolicyRev(policy, state),
	}, nil
}

func splitExternalFactMatchesStep(step SplitStep, facts SplitExternalCallFacts) bool {
	if step.Kind != facts.Step || step.Generation != facts.Generation ||
		step.Model != facts.Model || step.TemplateDigest != facts.TemplateDigest || step.PolicyRev != facts.PolicyRev {
		return false
	}
	if step.ProfileID == nil || *step.ProfileID != facts.ProfileID {
		return false
	}
	if step.AgentID == nil || *step.AgentID != facts.AgentID {
		return false
	}
	return true
}

// RevalidateSplitExternalCall rechecks identity, permissions, tenant/project
// scope, source revision/snapshot/baseline, policy revision and the binding
// snapshot before an outbound call or its write-back. phase is "send" or
// "writeback".
func (a *SplitExternalConfigAdapter) RevalidateSplitExternalCall(ctx context.Context, facts SplitExternalCallFacts, phase string) *Error {
	if a == nil || a.Batches == nil || a.Guard == nil || a.Resolver == nil {
		return ErrInternal()
	}
	if !ValidUUID(facts.TenantID) || !ValidUUID(facts.BatchID) || !ValidUUID(facts.AttemptID) ||
		!ValidUUID(facts.CallID) || !ValidUUID(facts.AgentID) || !ValidUUID(facts.SourceID) {
		return ErrInternal()
	}
	if facts.Step != SplitKindEpic && facts.Step != SplitKindStory && facts.Step != SplitKindIssue {
		return ErrInternal()
	}
	var localCfg splitllm.Config
	var state splitllm.SharedState
	var policy *SplitWorkspaceModelPolicy
	var expectedPolicyRev int64
	if a.tenantMode() {
		tenantCfg, tenantState, tenantPolicy, rerr := a.tenantScopeState(ctx, facts.TenantID, facts.WorkspaceID)
		if rerr != nil {
			return rerr
		}
		localCfg, state, policy = tenantCfg, tenantState, &tenantPolicy
		if !tenantPolicy.Available {
			return splitErrLLMUnavailable("executor")
		}
		expectedPolicyRev = splitExternalPolicyRev(policy, state)
		if !state.Enabled || !localCfg.Enabled || state.Generation != facts.Generation || expectedPolicyRev != facts.PolicyRev {
			return splitErrLLMUnavailable("executor")
		}
		if !localCfg.Allows(facts.TenantID, facts.WorkspaceID) {
			return splitExternalBindingDenied()
		}
	} else {
		var rerr *Error
		localCfg, state, rerr = a.ready(ctx)
		if rerr != nil {
			return rerr
		}
		var perr *Error
		policy, perr = a.modelPolicy(ctx, facts.TenantID, facts.WorkspaceID)
		if perr != nil {
			return perr
		}
		if policy != nil && !policy.Available {
			return splitErrLLMUnavailable("executor")
		}
		expectedPolicyRev = splitExternalPolicyRev(policy, state)
		if !state.Enabled || !localCfg.Enabled || state.Generation != facts.Generation || expectedPolicyRev != facts.PolicyRev {
			return splitErrLLMUnavailable("executor")
		}
		if !localCfg.Allows(facts.TenantID, facts.WorkspaceID) {
			return splitExternalBindingDenied()
		}
	}
	batch, berr := a.Batches.GetBatch(ctx, facts.TenantID, facts.BatchID)
	if berr != nil {
		return berr
	}
	if splitExecutorOrDefault(batch.Executor) != SplitExecutorExternal || batch.Generation < facts.Generation {
		return newError(409, "REV_CONFLICT", "external batch binding is no longer current", "batch")
	}
	if batch.Scope.TenantID != facts.TenantID || batch.Scope.WorkspaceID != facts.WorkspaceID || batch.Scope.ProjectID != facts.ProjectID {
		return newError(409, "REV_CONFLICT", "external batch scope changed", "scope")
	}
	if batch.Status != SplitBatchStatusGenerating {
		return newError(409, "REV_CONFLICT", "external batch is not generating", "status")
	}
	if batch.CreatedBy == "" || batch.Source.Kind != facts.SourceKind || batch.Source.ID != facts.SourceID || batch.Source.Rev != facts.SourceRev {
		return newError(409, "REV_CONFLICT", "external batch source changed", "source")
	}
	if batch.SnapshotHash != facts.SnapshotHash || batch.BaselineID != facts.BaselineID {
		return newError(409, "REV_CONFLICT", "external batch snapshot changed", "snapshot_hash")
	}
	step, ok := splitFindStep(batch.Steps, facts.Step)
	if !ok || !splitExternalFactMatchesStep(step, facts) {
		return newError(409, "REV_CONFLICT", "external step binding changed", "steps")
	}
	var attempt *SplitAttemptRecord
	for i := range batch.Attempts {
		rec := &batch.Attempts[i]
		if rec.Step != facts.Step {
			continue
		}
		if rec.Attempt > facts.Attempt {
			return newError(409, "REV_CONFLICT", "a newer attempt exists for this step", "attempt")
		}
		if rec.ID == facts.AttemptID {
			attempt = rec
		}
	}
	if attempt == nil || attempt.Attempt != facts.Attempt || attempt.CallID != facts.CallID ||
		attempt.AgentID != facts.AgentID || attempt.ProfileID != facts.ProfileID ||
		attempt.Executor != SplitExecutorExternal || attempt.Generation != facts.Generation ||
		attempt.Model != facts.Model || attempt.TemplateDigest != facts.TemplateDigest ||
		attempt.PolicyRev != facts.PolicyRev {
		return newError(409, "REV_CONFLICT", "external attempt binding changed", "attempt")
	}
	if attempt.Status != SplitAttemptStatusPending && attempt.Status != SplitAttemptStatusRunning {
		return newError(409, "REV_CONFLICT", "external attempt is not active", "attempt")
	}
	if !attempt.Deadline.IsZero() && a.now().After(attempt.Deadline) {
		return newError(409, "REV_CONFLICT", "external attempt deadline passed", "deadline")
	}
	ident := Identity{
		TenantID:        batch.Scope.TenantID,
		UserID:          batch.CreatedBy,
		EffectiveUserID: batch.CreatedBy,
		ActorType:       "user",
		Source:          "jwt",
		CredentialType:  "session",
	}
	if err := a.Guard.AuthorizeSourceRead(ctx, ident, &SplitResolvedSource{
		Kind:  facts.SourceKind,
		ID:    facts.SourceID,
		Rev:   facts.SourceRev,
		Scope: batch.Scope,
	}, batch.Scope); err != nil {
		return err
	}
	fresh, rerr := a.Resolver.Resolve(ctx, ident, facts.SourceKind, facts.SourceID)
	if rerr != nil {
		return rerr
	}
	if len(fresh.Blockers) > 0 {
		return SplitBlockersToError(fresh.Blockers)
	}
	if fresh.Scope != batch.Scope || fresh.Rev != batch.Source.Rev || fresh.BaselineID != batch.BaselineID || fresh.SnapshotHash != batch.SnapshotHash {
		return newError(409, "REV_CONFLICT", "split source changed after the binding snapshot", "source")
	}
	res, resErr := a.ResolveSplitBinding(ctx, ident, fresh, SplitExternalBindingRequest{
		Step:       facts.Step,
		ProfileID:  facts.ProfileID,
		AgentID:    facts.AgentID,
		Generation: facts.Generation,
	})
	if resErr != nil {
		return resErr
	}
	if res.ProfileID != facts.ProfileID || res.AgentID != facts.AgentID || res.Generation != facts.Generation ||
		res.Model != facts.Model || res.TemplateDigest != facts.TemplateDigest || res.PolicyRev != facts.PolicyRev {
		return newError(409, "REV_CONFLICT", "external binding snapshot is stale", "binding")
	}
	if phase == "writeback" {
		if res.Generation != state.Generation || res.PolicyRev != expectedPolicyRev {
			return newError(409, "REV_CONFLICT", "external generation changed before write-back", "generation")
		}
	}
	return nil
}
