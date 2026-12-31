package collabv1

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// SplitTenantResolution is the immutable per-(tenant, workspace) resolution
// returned by a SplitTenantResolver: the tenant-scoped splitllm config and
// shared state plus the workspace-scoped model policy projection.
type SplitTenantResolution struct {
	Config splitllm.Config
	State  splitllm.SharedState
	Policy SplitWorkspaceModelPolicy
}

// SplitTenantResolver resolves one tenant/workspace scope from the primary
// database in tenant mode. Implementations must never fall back to a
// deployment singleton and must fail closed on missing dependencies.
type SplitTenantResolver interface {
	ResolveSplitTenant(ctx context.Context, tenantID, workspaceID string) (SplitTenantResolution, *Error)
}

// ModelAPITenantResolver adapts the modelapi per-tenant resolver to the split
// external adapter. DeploymentMode, when set, fences every resolution on the
// authoritative deployment mode marker so a switched, egress-closed or paused
// deployment fails closed on every instance without restart.
type ModelAPITenantResolver struct {
	Resolver       *modelapi.Resolver
	DeploymentMode modelapi.DeploymentModeProvider
}

// tenantEgressAvailable checks the deployment mode marker. A missing marker
// keeps the explicit environment tenant mode; a present marker must be tenant
// mode with egress open and scheduling running.
func tenantEgressAvailable(ctx context.Context, provider modelapi.DeploymentModeProvider) bool {
	if provider == nil {
		return true
	}
	state, err := provider.LoadDeploymentMode(ctx)
	if err != nil {
		return false
	}
	if !state.Found {
		return true
	}
	return state.TenantEgressOpen()
}

// ResolveSplitTenant implements SplitTenantResolver.
func (r *ModelAPITenantResolver) ResolveSplitTenant(ctx context.Context, tenantID, workspaceID string) (SplitTenantResolution, *Error) {
	if r == nil || r.Resolver == nil {
		return SplitTenantResolution{}, splitErrLLMUnavailable("config")
	}
	resolved, err := r.Resolver.Resolve(ctx, tenantID, workspaceID)
	if err != nil {
		return SplitTenantResolution{}, splitErrLLMUnavailable("config")
	}
	policy := SplitWorkspaceModelPolicy{
		Available:          resolved.Available,
		Choices:            cloneStringMap(resolved.Choices),
		EnterpriseDefaults: cloneStringMap(resolved.EnterpriseDefaults),
		ChoiceRev:          resolved.ChoiceRev,
		PolicyRev:          resolved.PolicyRev,
	}
	if !resolved.Available {
		policy.UnavailableReason = string(resolved.Reason)
	}
	if !tenantEgressAvailable(ctx, r.DeploymentMode) {
		policy.Available = false
		policy.UnavailableReason = string(modelapi.ReasonPolicyDenied)
	}
	return SplitTenantResolution{Config: resolved.Config, State: resolved.State, Policy: policy}, nil
}

// UnavailableSplitTenantResolver is the fail-closed tenant resolver installed
// when tenant-mode dependencies are missing or invalid. It never serves a
// configuration and never errors, so callers project blocked steps with the
// safe reason instead of falling back to any legacy singleton.
type UnavailableSplitTenantResolver struct {
	Reason string
}

// ResolveSplitTenant implements SplitTenantResolver.
func (r UnavailableSplitTenantResolver) ResolveSplitTenant(context.Context, string, string) (SplitTenantResolution, *Error) {
	reason := strings.TrimSpace(r.Reason)
	if reason == "" {
		reason = string(modelapi.ReasonPolicyDenied)
	}
	cfg := splitllm.Config{}
	cfg.Normalize()
	return SplitTenantResolution{
		Config: cfg,
		State:  splitllm.SharedState{Enabled: false, Rev: 1},
		Policy: SplitWorkspaceModelPolicy{
			Available:          false,
			UnavailableReason:  reason,
			Choices:            map[string]string{},
			EnterpriseDefaults: map[string]string{},
			PolicyRev:          1,
		},
	}, nil
}

func (a *SplitExternalConfigAdapter) tenantMode() bool {
	return a != nil && a.TenantResolver != nil
}

// tenantScopeState resolves the tenant scope and fails closed on any
// inconsistent or invalid configuration/state pair. In unavailable cases the
// returned config and state are disabled and the policy carries the safe
// reason so options can project blocked steps; dependency and protected-target
// failures return an error instead.
func (a *SplitExternalConfigAdapter) tenantScopeState(ctx context.Context, tenantID, workspaceID string) (splitllm.Config, splitllm.SharedState, SplitWorkspaceModelPolicy, *Error) {
	if !a.tenantMode() || !ValidUUID(tenantID) || !ValidUUID(workspaceID) {
		return splitllm.Config{}, splitllm.SharedState{}, SplitWorkspaceModelPolicy{}, splitErrLLMUnavailable("config")
	}
	res, err := a.TenantResolver.ResolveSplitTenant(ctx, tenantID, workspaceID)
	if err != nil {
		return splitllm.Config{}, splitllm.SharedState{}, SplitWorkspaceModelPolicy{}, err
	}
	policy := res.Policy.Clone()
	if policy.ChoiceRev < 0 {
		policy.ChoiceRev = 0
	}
	if policy.PolicyRev < 1 {
		policy.PolicyRev = 1
	}
	if policy.Choices == nil {
		policy.Choices = map[string]string{}
	}
	if policy.EnterpriseDefaults == nil {
		policy.EnterpriseDefaults = map[string]string{}
	}
	cfg := res.Config
	state := res.State
	if state.Rev < 1 {
		state.Rev = 1
	}
	markUnavailable := func(reason string) {
		if strings.TrimSpace(reason) == "" {
			reason = string(modelapi.ReasonInvalid)
		}
		policy.Available = false
		policy.UnavailableReason = reason
		cfg.Enabled = false
		cfg.Normalize()
		state.Enabled = false
	}
	if !policy.Available {
		markUnavailable(policy.UnavailableReason)
		return cfg, state, policy, nil
	}
	if !state.Enabled || !cfg.Enabled {
		markUnavailable(string(modelapi.ReasonInvalid))
		return cfg, state, policy, nil
	}
	if cfg.Validate() != nil || state.Generation < 1 || cfg.Generation != state.Generation ||
		state.Digest == "" || state.Digest != cfg.Digest() {
		markUnavailable(string(modelapi.ReasonInvalid))
		return cfg, state, policy, nil
	}
	if a.ProtectedTargetsErr != nil || !splitProtectedTargetsReady(a.BannedAgents, a.BannedGroups) {
		return splitllm.Config{}, splitllm.SharedState{}, SplitWorkspaceModelPolicy{}, splitErrLLMUnavailable("protected_targets")
	}
	return cfg, state, policy, nil
}

func (a *SplitExternalConfigAdapter) loadTenantExternalConfig(ctx context.Context, tenantID, workspaceID string) (SplitExternalConfig, *Error) {
	cfg, state, policy, err := a.tenantScopeState(ctx, tenantID, workspaceID)
	if err != nil {
		return SplitExternalConfig{}, err
	}
	if !policy.Available {
		return SplitExternalConfig{
			Enabled:           true,
			Generation:        state.Generation,
			PolicyRev:         policy.PolicyRev,
			UnavailableReason: policy.UnavailableReason,
		}, nil
	}
	if !state.Enabled || !cfg.Enabled {
		return SplitExternalConfig{
			Enabled:           true,
			Generation:        state.Generation,
			PolicyRev:         policy.PolicyRev,
			UnavailableReason: string(modelapi.ReasonInvalid),
		}, nil
	}
	return SplitExternalConfig{
		Enabled:    true,
		Generation: state.Generation,
		PolicyRev:  splitExternalPolicyRev(&policy, state),
	}, nil
}

// ModelAPISplitTenantGate implements splitllm.TenantGate over the primary
// database. Every send and write-back acquires a shared row fence on the
// tenant row (FOR SHARE) so tenant configuration writers (which take FOR
// UPDATE) serialize against in-flight sends and write-backs. The resolved
// config, generation, policy revision, binding snapshot and credential
// version binding are all revalidated under the fence from primary rows.
type ModelAPISplitTenantGate struct {
	DB       modelapi.ResolverDB
	Resolver *modelapi.Resolver
	Secrets  *modelapi.SecretCatalog
	// LoadSecrets optionally reloads the deployment credential catalog at the
	// send and write-back fences so a manifest revocation or rotation takes
	// effect before any new provider call or result adoption.
	LoadSecrets func() (*modelapi.SecretCatalog, error)
	Batches     SplitBatchStore
	// DeploymentMode fences every send and write-back on the authoritative
	// deployment mode marker: tenant mode must be active with egress open and
	// scheduling running, otherwise the job is revoked with zero outbound.
	DeploymentMode modelapi.DeploymentModeProvider
	Now            func() time.Time
}

func (g *ModelAPISplitTenantGate) now() time.Time {
	if g != nil && g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *ModelAPISplitTenantGate) secretsNow() (*modelapi.SecretCatalog, error) {
	if g == nil {
		return nil, splitllm.ErrSecretUnavailable
	}
	if g.LoadSecrets != nil {
		catalog, err := g.LoadSecrets()
		if err != nil || catalog == nil {
			return nil, splitllm.ErrSecretUnavailable
		}
		return catalog, nil
	}
	if g.Secrets == nil {
		return nil, splitllm.ErrSecretUnavailable
	}
	return g.Secrets, nil
}

func (g *ModelAPISplitTenantGate) ready() error {
	if g == nil || g.DB == nil || g.Resolver == nil || g.Batches == nil ||
		(g.Secrets == nil && g.LoadSecrets == nil) {
		return splitllm.ErrRevoked
	}
	return nil
}

// checkDeploymentMode enforces the deployment mode marker fence: once the
// marker exists, tenant egress must be active and open. Marker read failures
// fail closed.
func (g *ModelAPISplitTenantGate) checkDeploymentMode(ctx context.Context) error {
	if g == nil || g.DeploymentMode == nil {
		return nil
	}
	state, err := g.DeploymentMode.LoadDeploymentMode(ctx)
	if err != nil {
		return splitllm.ErrRevoked
	}
	if !state.Found {
		return nil
	}
	if !state.TenantEgressOpen() {
		return splitllm.ErrRevoked
	}
	return nil
}

// verifyOwnership confirms that the shared queue job's tenant, workspace,
// project and attempt identity all belong to the persisted batch/attempt row
// before any resolution or provider call uses them.
func (g *ModelAPISplitTenantGate) verifyOwnership(ctx context.Context, job splitllm.Job) error {
	if g.ready() != nil {
		return splitllm.ErrRevoked
	}
	if !ValidUUID(job.TenantID) || !ValidUUID(job.WorkspaceID) || !ValidUUID(job.BatchID) {
		return splitllm.ErrRevoked
	}
	batch, berr := g.Batches.GetBatch(ctx, job.TenantID, job.BatchID)
	if berr != nil {
		return splitllm.ErrRevoked
	}
	if batch.Scope.TenantID != job.TenantID || batch.Scope.WorkspaceID != job.WorkspaceID ||
		batch.Scope.ProjectID != job.ProjectID || batch.ID != job.BatchID {
		return splitllm.ErrRevoked
	}
	if splitExecutorOrDefault(batch.Executor) != SplitExecutorExternal {
		return splitllm.ErrRevoked
	}
	idx := splitFindAttemptIndex(batch.Attempts, job.Step, job.Attempt)
	if idx < 0 {
		return splitllm.ErrRevoked
	}
	attempt := batch.Attempts[idx]
	if attempt.ID != job.AttemptID || attempt.CallID != job.CallID ||
		attempt.AgentID != job.AgentID || attempt.ProfileID != job.ProfileID ||
		attempt.Executor != SplitExecutorExternal || attempt.Generation != job.Generation ||
		attempt.Model != job.Model || attempt.TemplateDigest != job.TemplateDigest ||
		attempt.PolicyRev != job.PolicyRev {
		return splitllm.ErrRevoked
	}
	step, ok := splitFindStep(batch.Steps, job.Step)
	if !ok || step.Generation != job.Generation || step.Model != job.Model ||
		step.TemplateDigest != job.TemplateDigest || step.PolicyRev != job.PolicyRev ||
		step.ProfileID == nil || *step.ProfileID != job.ProfileID ||
		step.AgentID == nil || *step.AgentID != job.AgentID {
		return splitllm.ErrRevoked
	}
	return nil
}

func validateResolvedTenantScope(res modelapi.Resolved, job splitllm.Job, secrets *modelapi.SecretCatalog, now time.Time) error {
	if !res.Available || !res.State.Enabled || !res.Config.Enabled {
		return splitllm.ErrRevoked
	}
	if res.TenantID != job.TenantID || res.WorkspaceID != job.WorkspaceID {
		return splitllm.ErrRevoked
	}
	cfg := res.Config
	cfg.Normalize()
	if cfg.Validate() != nil {
		return splitllm.ErrRevoked
	}
	if res.State.Generation != job.Generation || cfg.Generation != job.Generation ||
		res.State.Rev < 1 || res.PolicyRev < 1 || res.PolicyRev != job.PolicyRev {
		return splitllm.ErrStale
	}
	if res.State.Digest == "" || res.State.Digest != cfg.Digest() {
		return splitllm.ErrStale
	}
	if !cfg.Allows(job.TenantID, job.WorkspaceID) {
		return splitllm.ErrRevoked
	}
	profile, tpl, ok := cfg.Profile(job.ProfileID)
	if !ok || !splitllm.ProfileSupportsStep(profile, job.Step) || profile.Model != job.Model ||
		profile.TemplateDigest != job.TemplateDigest || tpl.ID != profile.TemplateID || tpl.Version != profile.TemplateVersion {
		return splitllm.ErrStale
	}
	if profile.MaxCostPerCallMicros > 0 && profile.MaxCostPerCallMicros > cfg.Limits.MaxCostPerCallMicros {
		return splitllm.ErrStale
	}
	if secrets == nil {
		return splitllm.ErrSecretUnavailable
	}
	tenantUUID, err := uuid.Parse(job.TenantID)
	if err != nil || tenantUUID == uuid.Nil {
		return splitllm.ErrRevoked
	}
	secretUUID, err := uuid.Parse(res.SecretVersion)
	if err != nil || secretUUID == uuid.Nil {
		return splitllm.ErrSecretUnavailable
	}
	if _, berr := secrets.LookupBinding(tenantUUID, secretUUID, cfg.BaseURL, cfg.Environment, now); berr != nil {
		return splitllm.ErrSecretUnavailable
	}
	expectedRef, err := secrets.SecretRef(tenantUUID, secretUUID)
	if err != nil || cfg.SecretRef != expectedRef {
		return splitllm.ErrSecretUnavailable
	}
	return nil
}

func resolvedTenantScope(res modelapi.Resolved) splitllm.TenantScope {
	cfg := res.Config
	cfg.Normalize()
	return splitllm.TenantScope{Config: cfg, State: res.State, PolicyRev: res.PolicyRev}
}

// ResolveForJob implements splitllm.TenantGate.
func (g *ModelAPISplitTenantGate) ResolveForJob(ctx context.Context, job splitllm.Job) (splitllm.TenantScope, error) {
	if err := g.checkDeploymentMode(ctx); err != nil {
		return splitllm.TenantScope{}, err
	}
	if err := g.verifyOwnership(ctx, job); err != nil {
		return splitllm.TenantScope{}, err
	}
	res, err := g.Resolver.Resolve(ctx, job.TenantID, job.WorkspaceID)
	if err != nil {
		return splitllm.TenantScope{}, err
	}
	catalog, cerr := g.secretsNow()
	if cerr != nil {
		return splitllm.TenantScope{}, cerr
	}
	if err := validateResolvedTenantScope(res, job, catalog, g.now()); err != nil {
		return splitllm.TenantScope{}, err
	}
	return resolvedTenantScope(res), nil
}

func (g *ModelAPISplitTenantGate) lockTenantFence(ctx context.Context, job splitllm.Job) (splitllm.TenantLease, error) {
	if err := g.checkDeploymentMode(ctx); err != nil {
		return splitllm.TenantLease{}, err
	}
	if err := g.verifyOwnership(ctx, job); err != nil {
		return splitllm.TenantLease{}, err
	}
	tx, err := g.DB.Begin(ctx)
	if err != nil {
		return splitllm.TenantLease{}, errors.New("modelapi: begin tenant fence failed")
	}
	release := func() {
		_ = tx.Rollback(context.Background())
	}
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR SHARE`, job.TenantID).Scan(&status); err != nil {
		release()
		return splitllm.TenantLease{}, splitllm.ErrRevoked
	}
	if status != authz.TenantActive {
		release()
		return splitllm.TenantLease{}, splitllm.ErrRevoked
	}
	res, err := g.Resolver.ResolveWith(ctx, tx, job.TenantID, job.WorkspaceID)
	if err != nil {
		release()
		return splitllm.TenantLease{}, err
	}
	catalog, cerr := g.secretsNow()
	if cerr != nil {
		release()
		return splitllm.TenantLease{}, cerr
	}
	if err := validateResolvedTenantScope(res, job, catalog, g.now()); err != nil {
		release()
		return splitllm.TenantLease{}, err
	}
	return splitllm.TenantLease{Scope: resolvedTenantScope(res), Release: release}, nil
}

// LockSend implements splitllm.TenantGate.
func (g *ModelAPISplitTenantGate) LockSend(ctx context.Context, job splitllm.Job) (splitllm.TenantLease, error) {
	return g.lockTenantFence(ctx, job)
}

// LockWriteBack implements splitllm.TenantGate.
func (g *ModelAPISplitTenantGate) LockWriteBack(ctx context.Context, job splitllm.Job) (splitllm.TenantLease, error) {
	return g.lockTenantFence(ctx, job)
}

// MarkGenerationUnavailable implements splitllm.TenantGate. It persists the
// provider authentication/configuration failure for the job's tenant and
// generation under the exclusive tenant row fence so configuration writers and
// other instances serialize with it. A configuration change that advances the
// generation re-enables egress for the new generation only.
func (g *ModelAPISplitTenantGate) MarkGenerationUnavailable(ctx context.Context, job splitllm.Job) error {
	if err := g.verifyOwnership(ctx, job); err != nil {
		return err
	}
	if job.Generation < 1 {
		return splitllm.ErrStale
	}
	tx, err := g.DB.Begin(ctx)
	if err != nil {
		return errors.New("modelapi: begin generation unavailable transaction failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, job.TenantID).Scan(&status); err != nil {
		return splitllm.ErrRevoked
	}
	if status != authz.TenantActive {
		return splitllm.ErrRevoked
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_model_config
		SET provider_unavailable_generation = GREATEST(provider_unavailable_generation, $2)
		WHERE tenant_id = $1::uuid AND generation = $2
	`, job.TenantID, job.Generation); err != nil {
		return errors.New("modelapi: mark generation unavailable failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("modelapi: commit generation unavailable failed")
	}
	return nil
}

// CheckScope implements splitllm.TenantGate.
func (g *ModelAPISplitTenantGate) CheckScope(ctx context.Context, tenantID, workspaceID string) (splitllm.TenantScopeState, error) {
	if g == nil || g.Resolver == nil || g.DB == nil {
		return splitllm.TenantScopeState{}, errors.New("modelapi: tenant gate is incomplete")
	}
	if err := g.checkDeploymentMode(ctx); err != nil {
		return splitllm.TenantScopeState{}, err
	}
	res, err := g.Resolver.Resolve(ctx, tenantID, workspaceID)
	if err != nil {
		return splitllm.TenantScopeState{}, err
	}
	cfg := res.Config
	cfg.Normalize()
	enabled := res.Available && res.State.Enabled && cfg.Enabled &&
		cfg.Validate() == nil && res.State.Generation >= 1 && res.State.Generation == cfg.Generation &&
		res.State.Digest != "" && res.State.Digest == cfg.Digest()
	return splitllm.TenantScopeState{
		Enabled:    enabled,
		Generation: res.State.Generation,
		PolicyRev:  res.PolicyRev,
	}, nil
}

var _ splitllm.TenantGate = (*ModelAPISplitTenantGate)(nil)
