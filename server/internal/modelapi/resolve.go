package modelapi

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

// ResolverDeps configures the per-tenant model API resolver. DB is the primary
// PostgreSQL database (strongly consistent reads). Policy is the validated
// deployment policy; a zero or unready policy fails every tenant closed with
// POLICY_DENIED instead of falling back to any legacy deployment singleton.
// Secrets is the deployment credential catalog; nil fails tenants closed with
// NO_SECRET.
type ResolverDeps struct {
	DB      ResolverDB
	Policy  DeploymentPolicy
	Secrets *SecretCatalog
	// LoadSecrets optionally reloads the deployment credential catalog for
	// every resolution so manifest revocations and rotation take effect
	// immediately across instances. When set it takes precedence over the
	// static Secrets catalog; a loader failure fails closed as NO_SECRET.
	LoadSecrets func() (*SecretCatalog, error)
	Now         func() time.Time
}

// Queryer is the read interface needed by the resolver.
type Queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// Beginner starts the read-only snapshot transaction used by Resolve.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// ResolverDB is the primary database handle used by the resolver.
type ResolverDB interface {
	Queryer
	Beginner
}

// Resolver resolves the immutable tenant model configuration, tenant state,
// workspace selection and workspace policy revision for one (tenant,
// workspace) from the primary database (ARC-MUL-430 3.4.1). It holds no
// mutable cache: every call reads the primary rows so multi-instance changes
// take effect immediately.
type Resolver struct {
	db          ResolverDB
	policy      DeploymentPolicy
	secrets     *SecretCatalog
	loadSecrets func() (*SecretCatalog, error)
	now         func() time.Time
}

// NewResolver builds a per-tenant resolver.
func NewResolver(deps ResolverDeps) *Resolver {
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Resolver{db: deps.DB, policy: deps.Policy, secrets: deps.Secrets, loadSecrets: deps.LoadSecrets, now: now}
}

// secretsForResolve returns the deployment catalog for one resolution. A
// configured loader always takes precedence so a manifest revocation is seen
// without restarting any instance; loader failures fail closed.
func (r *Resolver) secretsForResolve() *SecretCatalog {
	if r == nil {
		return nil
	}
	if r.loadSecrets != nil {
		catalog, err := r.loadSecrets()
		if err != nil {
			return nil
		}
		return catalog
	}
	return r.secrets
}

// Resolved is the immutable per-(tenant, workspace) resolution result. Config
// and State are tenant-scoped and identical for every workspace of one tenant
// at one committed revision; Choices, ChoiceRev and PolicyRev are
// workspace-scoped.
type Resolved struct {
	TenantID           string
	WorkspaceID        string
	Config             splitllm.Config
	State              splitllm.SharedState
	Choices            map[string]string
	EnterpriseDefaults map[string]string
	ChoiceRev          int64
	PolicyRev          int64
	Rev                int64
	Generation         int64
	Available          bool
	Reason             Reason
	SecretVersion      string
	CatalogFingerprint string
}

type modelConfigRootRow struct {
	BaseURL         string
	Environment     string
	EgressPermit    bool
	Enabled         bool
	Limits          Limits
	DefaultProfiles map[string]string
	SecretVersion   string
	Rev             int64
	Generation      int64
	PolicyDigest    string
	// ProviderUnavailableGeneration is the generation whose provider
	// authentication/configuration failure was persisted by the worker. A
	// matching current generation fails closed; a later explicit generation
	// advance re-enables egress.
	ProviderUnavailableGeneration int64
	RotationPending               bool
}

type tenantSnapshot struct {
	tenantID         string
	workspaceID      string
	tenantStatus     string
	tenantExists     bool
	workspaceTenant  string
	workspaceExists  bool
	tenantWorkspaces []string
	root             *modelConfigRootRow
	profiles         []Profile
	choiceRev        int64
	choices          map[string]string
}

// Resolve reads one consistent snapshot from the primary database and returns
// the immutable tenant configuration, state, selection and policy revision.
// Infrastructure failures return an error so callers fail closed.
func (r *Resolver) Resolve(ctx context.Context, tenantID, workspaceID string) (Resolved, error) {
	if r == nil || r.db == nil {
		return Resolved{}, errors.New("modelapi: resolver database is unavailable")
	}
	if !validUUIDText(tenantID) || !validUUIDText(workspaceID) {
		return Resolved{}, errors.New("modelapi: resolver identifiers are invalid")
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return Resolved{}, errors.New("modelapi: begin resolve transaction failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ, READ ONLY"); err != nil {
		return Resolved{}, errors.New("modelapi: configure resolve snapshot failed")
	}
	resolved, err := r.ResolveWith(ctx, tx, tenantID, workspaceID)
	if err != nil {
		return Resolved{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Resolved{}, errors.New("modelapi: commit resolve snapshot failed")
	}
	return resolved, nil
}

// ResolveWith resolves using the caller-owned transaction or querier. Callers
// that hold the shared tenant fence pass that transaction so the resolution
// observes the state protected by the fence.
func (r *Resolver) ResolveWith(ctx context.Context, q Queryer, tenantID, workspaceID string) (Resolved, error) {
	if r == nil || q == nil {
		return Resolved{}, errors.New("modelapi: resolver database is unavailable")
	}
	if !validUUIDText(tenantID) || !validUUIDText(workspaceID) {
		return Resolved{}, errors.New("modelapi: resolver identifiers are invalid")
	}
	snap, err := r.loadSnapshot(ctx, q, tenantID, workspaceID)
	if err != nil {
		return Resolved{}, err
	}
	return r.assemble(snap, r.secretsForResolve()), nil
}

func validUUIDText(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed != uuid.Nil && parsed.String() == value
}

func (r *Resolver) loadSnapshot(ctx context.Context, q Queryer, tenantID, workspaceID string) (tenantSnapshot, error) {
	snap := tenantSnapshot{
		tenantID:    tenantID,
		workspaceID: workspaceID,
		choices:     map[string]string{},
		profiles:    []Profile{},
	}
	err := q.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, tenantID).Scan(&snap.tenantStatus)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		snap.tenantExists = false
	case err != nil:
		return tenantSnapshot{}, errors.New("modelapi: load tenant failed")
	default:
		snap.tenantExists = true
	}
	err = q.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id=$1::uuid`, workspaceID).Scan(&snap.workspaceTenant)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		snap.workspaceExists = false
	case err != nil:
		return tenantSnapshot{}, errors.New("modelapi: load workspace failed")
	default:
		snap.workspaceExists = true
	}
	rows, err := q.Query(ctx, `SELECT id::text FROM workspace WHERE tenant_id=$1::uuid ORDER BY id`, tenantID)
	if err != nil {
		return tenantSnapshot{}, errors.New("modelapi: load tenant workspaces failed")
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return tenantSnapshot{}, errors.New("modelapi: scan tenant workspace failed")
		}
		snap.tenantWorkspaces = append(snap.tenantWorkspaces, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return tenantSnapshot{}, errors.New("modelapi: read tenant workspaces failed")
	}
	rows.Close()

	var root modelConfigRootRow
	var limitsRaw, defaultsRaw []byte
	var secretVersion string
	err = q.QueryRow(ctx, `
		SELECT base_url, environment, egress_permit, enabled, limits, default_profiles,
		       COALESCE(secret_version::text,''), rev, generation, policy_digest,
		       provider_unavailable_generation, rotation_pending
		FROM tenant_model_config
		WHERE tenant_id=$1::uuid
	`, tenantID).Scan(
		&root.BaseURL, &root.Environment, &root.EgressPermit, &root.Enabled,
		&limitsRaw, &defaultsRaw, &secretVersion, &root.Rev, &root.Generation,
		&root.PolicyDigest, &root.ProviderUnavailableGeneration, &root.RotationPending,
	)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		snap.root = nil
	case err != nil:
		return tenantSnapshot{}, errors.New("modelapi: load tenant model config failed")
	default:
		if err := json.Unmarshal(limitsRaw, &root.Limits); err != nil {
			return tenantSnapshot{}, errors.New("modelapi: tenant model limits are malformed")
		}
		root.DefaultProfiles = map[string]string{}
		if len(defaultsRaw) > 0 {
			if err := json.Unmarshal(defaultsRaw, &root.DefaultProfiles); err != nil {
				return tenantSnapshot{}, errors.New("modelapi: tenant model defaults are malformed")
			}
			if root.DefaultProfiles == nil {
				root.DefaultProfiles = map[string]string{}
			}
		}
		root.SecretVersion = secretVersion
		snap.root = &root
	}

	profiles, err := q.Query(ctx, `
		SELECT id, label, model, steps, enabled,
		       max_input_bytes, max_output_tokens, max_cost_per_call_micros
		FROM tenant_model_profile
		WHERE tenant_id=$1::uuid AND deleted_at IS NULL
		ORDER BY id
	`, tenantID)
	if err != nil {
		return tenantSnapshot{}, errors.New("modelapi: load tenant model profiles failed")
	}
	for profiles.Next() {
		var p Profile
		if err := profiles.Scan(&p.ID, &p.Label, &p.Model, &p.Steps, &p.Enabled,
			&p.MaxInputBytes, &p.MaxOutputTokens, &p.MaxCostPerCallMicros); err != nil {
			profiles.Close()
			return tenantSnapshot{}, errors.New("modelapi: scan tenant model profile failed")
		}
		if p.Steps == nil {
			p.Steps = []string{}
		}
		snap.profiles = append(snap.profiles, p)
	}
	if err := profiles.Err(); err != nil {
		profiles.Close()
		return tenantSnapshot{}, errors.New("modelapi: read tenant model profiles failed")
	}
	profiles.Close()

	err = q.QueryRow(ctx, `
		SELECT choice_rev FROM workspace_model_choice
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID).Scan(&snap.choiceRev)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		snap.choiceRev = 0
	case err != nil:
		return tenantSnapshot{}, errors.New("modelapi: load workspace model choices failed")
	}
	items, err := q.Query(ctx, `
		SELECT step, profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		ORDER BY step
	`, tenantID, workspaceID)
	if err != nil {
		return tenantSnapshot{}, errors.New("modelapi: load workspace model choice items failed")
	}
	for items.Next() {
		var step, profileID string
		if err := items.Scan(&step, &profileID); err != nil {
			items.Close()
			return tenantSnapshot{}, errors.New("modelapi: scan workspace model choice item failed")
		}
		snap.choices[step] = profileID
	}
	if err := items.Err(); err != nil {
		items.Close()
		return tenantSnapshot{}, errors.New("modelapi: read workspace model choice items failed")
	}
	items.Close()
	return snap, nil
}

// assemble builds the immutable resolution result from one database snapshot.
// It never performs I/O except non-secret credential catalog checks, so the
// same snapshot always yields identical Config, State, choices and policy
// revision.
func (r *Resolver) assemble(snap tenantSnapshot, catalog *SecretCatalog) Resolved {
	resolved := Resolved{
		TenantID:           snap.tenantID,
		WorkspaceID:        snap.workspaceID,
		Choices:            cloneChoices(snap.choices),
		EnterpriseDefaults: map[string]string{},
		ChoiceRev:          snap.choiceRev,
		PolicyRev:          WorkspacePolicyRev(snap.choiceRev),
		Config:             splitllm.Config{},
	}
	if snap.root == nil {
		resolved.Reason = ReasonMissing
		resolved.Config.Normalize()
		resolved.State = splitllm.SharedState{Enabled: false, Generation: 0, Digest: "", Rev: 1}
		return resolved
	}
	root := snap.root
	resolved.Rev = root.Rev
	resolved.Generation = root.Generation
	resolved.EnterpriseDefaults = cloneChoices(root.DefaultProfiles)
	resolved.SecretVersion = root.SecretVersion

	reason := r.availabilityReason(snap, catalog)
	available := reason == ""

	cfg, cfgErr := r.buildConfig(snap, catalog)
	if available && cfgErr != nil {
		available = false
		reason = ReasonInvalid
	}
	if !available {
		cfg.Enabled = false
		cfg.Normalize()
	}
	resolved.Config = cfg
	resolved.Available = available
	resolved.Reason = reason
	if catalog != nil {
		resolved.CatalogFingerprint = catalog.Fingerprint()
	}
	resolved.State = splitllm.SharedState{
		Enabled:    available,
		Generation: root.Generation,
		Digest:     cfg.Digest(),
		Rev:        maxInt64(1, root.Rev),
	}
	if available {
		if err := cfg.Validate(); err != nil {
			// Fail closed if the assembled configuration is not valid for the
			// shared worker/adapter validators.
			cfg.Enabled = false
			cfg.Normalize()
			resolved.Config = cfg
			resolved.Available = false
			resolved.Reason = ReasonInvalid
			resolved.State.Enabled = false
			resolved.State.Digest = cfg.Digest()
		}
	}
	return resolved
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func cloneChoices(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// availabilityReason applies the M1 availability precedence (MISSING, DISABLED,
// POLICY_DENIED, NO_SECRET, INVALID) followed by the tenant-mode deployment
// policy checks. The empty string means available.
func (r *Resolver) availabilityReason(snap tenantSnapshot, catalog *SecretCatalog) Reason {
	root := snap.root
	if root == nil {
		return ReasonMissing
	}
	if !root.Enabled {
		return ReasonDisabled
	}
	if root.RotationPending {
		return ReasonPolicyDenied
	}
	if !root.EgressPermit {
		return ReasonPolicyDenied
	}
	if strings.TrimSpace(root.SecretVersion) == "" {
		return ReasonNoSecret
	}
	secretVersion, err := uuid.Parse(root.SecretVersion)
	if err != nil || secretVersion == uuid.Nil {
		return ReasonNoSecret
	}
	if !modelDefaultsComplete(root.DefaultProfiles, snap.profiles) {
		return ReasonInvalid
	}
	policy := r.policy
	if !policy.Ready() {
		return ReasonPolicyDenied
	}
	if root.Environment != policy.Environment {
		return ReasonPolicyDenied
	}
	if !policy.ProductionEgressPermit || !policy.ProviderControls.AllDisabled() {
		return ReasonPolicyDenied
	}
	if root.PolicyDigest == "" || root.PolicyDigest != policy.Digest() {
		// Deployment policy, template catalog or whitelist changed after the
		// tenant configuration was compiled. Fail closed until a controlled
		// recompilation updates the digest under a new generation.
		return ReasonStale
	}
	if !snap.tenantExists || snap.tenantStatus != "active" || !policy.AllowsTenant(snap.tenantID) {
		return ReasonPolicyDenied
	}
	if !snap.workspaceExists || snap.workspaceTenant != snap.tenantID || !policy.AllowsWorkspace(snap.workspaceID) {
		return ReasonPolicyDenied
	}
	if len(tenantWorkspaceWhitelist(snap.tenantWorkspaces, policy)) == 0 {
		return ReasonPolicyDenied
	}
	if root.ProviderUnavailableGeneration >= root.Generation {
		// The worker persisted a provider authentication/configuration failure
		// for this tenant generation. Every instance and restart fails closed
		// until an explicit configuration change advances the generation.
		return ReasonUpstream
	}
	if catalog == nil {
		return ReasonNoSecret
	}
	tenantUUID, _ := uuid.Parse(snap.tenantID)
	if _, bindingErr := catalog.LookupBinding(tenantUUID, secretVersion, root.BaseURL, root.Environment, r.now()); bindingErr != nil {
		return ReasonNoSecret
	}
	if err := catalog.ProveReadable(tenantUUID, secretVersion); err != nil {
		return ReasonNoSecret
	}
	if _, _, err := buildTenantProfiles(snap, policy); err != nil {
		return ReasonInvalid
	}
	return ""
}

func tenantWorkspaceWhitelist(all []string, policy DeploymentPolicy) []string {
	out := make([]string, 0, len(all))
	for _, id := range all {
		if policy.AllowsWorkspace(id) {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func modelDefaultsComplete(defaults map[string]string, profiles []Profile) bool {
	byID := make(map[string]Profile, len(profiles))
	for _, p := range profiles {
		byID[p.ID] = p
	}
	for step, profileID := range defaults {
		if !IsSupportedStep(step) {
			return false
		}
		profile, ok := byID[profileID]
		if !ok || !profile.Enabled || !profileSupportsStep(profile, step) {
			return false
		}
	}
	for _, step := range SupportedSteps {
		if _, ok := defaults[step]; !ok {
			return false
		}
	}
	return true
}

func intLimit(value int64) (int, bool) {
	converted := int(value)
	if converted < 1 || int64(converted) != value {
		return 0, false
	}
	return converted, true
}

// buildTenantProfiles maps tenant model profiles to immutable splitllm
// profiles using the deployment template catalog, and returns the distinct
// templates referenced. Missing bindings or out-of-range limits invalidate the
// configuration.
func buildTenantProfiles(snap tenantSnapshot, policy DeploymentPolicy) ([]splitllm.Profile, []splitllm.Template, error) {
	out := make([]splitllm.Profile, 0, len(snap.profiles))
	templates := map[string]splitllm.Template{}
	order := make([]string, 0, len(snap.profiles))
	for _, p := range snap.profiles {
		if !p.Enabled {
			continue
		}
		tpl, ok := policy.TemplateFor(p.ID)
		if !ok {
			return nil, nil, errors.New("profile has no deployment template binding")
		}
		inputPricing, outputPricing, ok := policy.TemplatePricingFor(p.ID)
		if !ok || inputPricing <= 0 || outputPricing <= 0 {
			return nil, nil, errors.New("profile has no deployment template pricing")
		}
		maxOutput, ok := intLimit(p.MaxOutputTokens)
		if !ok {
			return nil, nil, errors.New("profile max_output_tokens is out of range")
		}
		steps := append([]string{}, p.Steps...)
		out = append(out, splitllm.Profile{
			ID:                           p.ID,
			Label:                        p.Label,
			Steps:                        steps,
			Model:                        p.Model,
			TemplateID:                   tpl.ID,
			TemplateVersion:              tpl.Version,
			TemplateDigest:               tpl.Digest,
			Enabled:                      true,
			MaxInputBytes:                p.MaxInputBytes,
			MaxOutputTokens:              maxOutput,
			MaxCostPerCallMicros:         p.MaxCostPerCallMicros,
			InputMicrosPerMillionTokens:  inputPricing,
			OutputMicrosPerMillionTokens: outputPricing,
		})
		key := tpl.ID + "|" + tpl.Digest
		if _, seen := templates[key]; !seen {
			templates[key] = tpl
			order = append(order, key)
		}
	}
	list := make([]splitllm.Template, 0, len(order))
	for _, key := range order {
		list = append(list, templates[key])
	}
	return out, list, nil
}

func (r *Resolver) buildConfig(snap tenantSnapshot, catalog *SecretCatalog) (splitllm.Config, error) {
	root := snap.root
	policy := r.policy
	cfg := splitllm.Config{
		Enabled:                false,
		Environment:            root.Environment,
		ProductionEgressPermit: policy.ProductionEgressPermit,
		ProviderControls:       policy.ProviderControls,
		BaseURL:                root.BaseURL,
		Generation:             root.Generation,
	}
	if !policy.Ready() {
		cfg.Normalize()
		return cfg, errors.New("deployment policy is not ready")
	}
	profiles, templates, err := buildTenantProfiles(snap, policy)
	if err != nil {
		// Still return a normalized disabled config so disabled resolution
		// stays deterministic.
		cfg.Normalize()
		return cfg, err
	}
	tenantUUID, err := uuid.Parse(snap.tenantID)
	if err != nil {
		return cfg, errors.New("tenant id is invalid")
	}
	secretVersion, err := uuid.Parse(root.SecretVersion)
	if err != nil || secretVersion == uuid.Nil {
		return cfg, errors.New("credential version is invalid")
	}
	secretRef := ""
	if catalog != nil {
		ref, refErr := catalog.SecretRef(tenantUUID, secretVersion)
		if refErr != nil {
			return cfg, refErr
		}
		secretRef = ref
	}
	// Deployment-wide ceilings stay separate from this tenant's effective
	// allowance so one tenant's smaller root limits cannot tighten the shared
	// deployment ceiling for other tenants. The tenant ceiling is its root
	// limit capped by the deployment per-tenant and global ceilings.
	perTenantConcurrency, ok := intLimit(minInt64(root.Limits.MaxConcurrency, int64(policy.Limits.MaxConcurrencyPerTenant)))
	if !ok {
		return cfg, errors.New("max_concurrency is out of range")
	}
	perTenantRequests, ok := intLimit(minInt64(root.Limits.MaxRequestsPerMinute, int64(policy.Limits.MaxRequestsPerMinutePerTenant)))
	if !ok {
		return cfg, errors.New("max_requests_per_minute is out of range")
	}
	limits := splitllm.Limits{
		MaxConcurrency:                policy.Limits.MaxConcurrency,
		MaxRequestsPerMinute:          policy.Limits.MaxRequestsPerMinute,
		MaxCostPerCallMicros:          minInt64(root.Limits.MaxCostPerCallMicros, policy.Limits.MaxCostPerCallMicros),
		MaxConcurrencyPerTenant:       perTenantConcurrency,
		MaxRequestsPerMinutePerTenant: perTenantRequests,
		MaxCostPerTenantMicros:        policy.Limits.MaxCostPerTenantMicros,
		CostWindowMinutes:             policy.Limits.CostWindowMinutes,
	}
	whitelist := tenantWorkspaceWhitelist(snap.tenantWorkspaces, policy)
	cfg.Enabled = true
	cfg.SecretRef = secretRef
	cfg.Limits = limits
	cfg.Templates = templates
	cfg.Profiles = profiles
	cfg.TenantWhitelist = []string{snap.tenantID}
	cfg.WorkspaceWhitelist = whitelist
	cfg.Normalize()
	return cfg, nil
}
