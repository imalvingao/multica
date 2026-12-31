package collabv1

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// Model API deployment migration operations (ARC-MUL-430 3.4.5): offline
// dry-run, idempotent import of approved tenants as disabled drafts,
// conversion of legacy workspace defaults to explicit choices, atomic switch
// from legacy to tenant mode, controlled policy recompilation and rollback to
// a manual-only fail-closed state. Every mutation and rejection writes an
// audit_event row in the model_api category; audit metadata never carries
// credential material, credential references, request values or raw errors.

const (
	ModelAPIActionImported           = "tenant_model_config.imported"
	ModelAPIActionImportNoop         = "tenant_model_config.import_noop"
	ModelAPIActionImportRejected     = "tenant_model_config.import_rejected"
	ModelAPIActionRecompiled         = "tenant_model_config.recompiled"
	ModelAPIActionRecompileNoop      = "tenant_model_config.recompile_noop"
	ModelAPIActionRecompileRejected  = "tenant_model_config.recompile_rejected"
	ModelAPIActionSwitchEnabled      = "tenant_model_config.switched_enabled"
	ModelAPIActionDeploymentSwitched = "model_api_deployment.switched"
	ModelAPIActionSwitchRejected     = "model_api_deployment.switch_rejected"
	ModelAPIActionEgressClosed       = "model_api_deployment.egress_closed"
	ModelAPIActionDeploymentRolled   = "model_api_deployment.rolled_back"
	ModelAPIActionRollbackRejected   = "model_api_deployment.rollback_rejected"
)

const (
	DeploymentTargetTenantConfig = "tenant_model_config"
	DeploymentTargetMode         = "model_api_deployment_mode"
)

// Deployment proof actions. Each offline operation signature binds the action
// name to the canonical request digest so a proof cannot be replayed across
// operations or tenants.
const (
	DeploymentProofActionDryRun              = "dry-run"
	DeploymentProofActionImport              = "import"
	DeploymentProofActionRecompile           = "recompile"
	DeploymentProofActionSwitch              = "switch"
	DeploymentProofActionRollbackCloseEgress = "rollback-close-egress"
	DeploymentProofActionRollbackRevokeJobs  = "rollback-revoke-jobs"
	DeploymentProofActionRollback            = "rollback"
	RollbackCloseEgressRequestDigest         = "rollback-close-egress"
)

// Fixed rejection reasons. They are safe to store in audit rows and return to
// operators; they never embed values or errors from dependencies.
const (
	DeploymentReasonUnauthorized       = "UNAUTHORIZED_OPERATOR"
	DeploymentReasonInvalidManifest    = "INVALID_MANIFEST"
	DeploymentReasonApprovalInvalid    = "APPROVAL_INVALID"
	DeploymentReasonPolicyUnavailable  = "POLICY_UNAVAILABLE"
	DeploymentReasonTenantNotFound     = "TENANT_NOT_FOUND"
	DeploymentReasonTenantInactive     = "TENANT_INACTIVE"
	DeploymentReasonAdminApproval      = "TENANT_ADMIN_APPROVAL_REQUIRED"
	DeploymentReasonCredentialRejected = "CREDENTIAL_BINDING_REJECTED"
	DeploymentReasonInvalidConfig      = "INVALID_CONFIG"
	DeploymentReasonImportConflict     = "IMPORT_CONFLICT"
	DeploymentReasonSwitchPrecondition = "SWITCH_PRECONDITION_FAILED"
	DeploymentReasonDefaultConflict    = "LEGACY_DEFAULT_CONFLICT"
	DeploymentReasonModeClosed         = "DEPLOYMENT_MODE_CLOSED"
	DeploymentReasonNotTenantMode      = "NOT_TENANT_MODE"
	DeploymentReasonRollbackFailed     = "ROLLBACK_PHASE_FAILED"
)

// DeploymentError is a safe, typed deployment operation failure.
type DeploymentError struct {
	Code   string
	Reason string
}

func (e *DeploymentError) Error() string {
	if e == nil {
		return "modelapi deployment error"
	}
	if e.Reason == "" || e.Reason == e.Code {
		return "modelapi deployment error: " + e.Code
	}
	return "modelapi deployment error: " + e.Code + " (" + e.Reason + ")"
}

func deploymentErr(reason string) *DeploymentError {
	return &DeploymentError{Code: reason, Reason: reason}
}

// ModelAPIDeploymentDB is the primary database handle used by deployment
// operations. *pgxpool.Pool satisfies it.
type ModelAPIDeploymentDB interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Begin(ctx context.Context) (pgx.Tx, error)
}

type deploymentResolverDB struct {
	db ModelAPIDeploymentDB
}

func (d deploymentResolverDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return d.db.QueryRow(ctx, sql, args...)
}

func (d deploymentResolverDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return d.db.Query(ctx, sql, args...)
}

func (d deploymentResolverDB) Begin(ctx context.Context) (pgx.Tx, error) {
	return d.db.Begin(ctx)
}

// ApprovedTenantSpec is one tenant entry of the deployment-approved import
// list. It carries non-secret configuration only; secret_version is the
// non-authoritative identifier of an immutable deployment credential version
// bound to this tenant, endpoint and environment by the controlled manifest.
type ApprovedTenantSpec struct {
	TenantID        string             `json:"tenant_id"`
	BaseURL         string             `json:"base_url"`
	Environment     string             `json:"environment"`
	EgressPermit    bool               `json:"egress_permit"`
	Limits          modelapi.Limits    `json:"limits"`
	DefaultProfiles map[string]string  `json:"default_profiles"`
	Profiles        []modelapi.Profile `json:"profiles"`
	SecretVersion   string             `json:"secret_version"`
	ApprovedBy      string             `json:"approved_by"`
}

// ApprovedList is the offline approved tenant manifest. It is a deployment
// approval artifact signed by a deployment-controlled approval authority key:
// the signature covers the approval metadata, the deployment identity allowed
// to execute it and every tenant's full approved configuration (including the
// tenant admin approver). An operator cannot replace approved content or the
// approver by editing the file because the signature no longer verifies.
type ApprovedList struct {
	ApprovalID         string               `json:"approval_id"`
	ApprovedAt         string               `json:"approved_at"`
	AuthorizationRef   string               `json:"authorization_ref"`
	DeploymentIdentity string               `json:"deployment_identity"`
	Tenants            []ApprovedTenantSpec `json:"tenants"`
	Signature          string               `json:"signature"`
}

func validateApprovedListStructure(list ApprovedList) error {
	if !ValidUUID(list.ApprovalID) || !ValidUUID(list.DeploymentIdentity) {
		return deploymentErr(DeploymentReasonInvalidManifest)
	}
	if _, err := time.Parse(time.RFC3339, strings.TrimSpace(list.ApprovedAt)); err != nil {
		return deploymentErr(DeploymentReasonInvalidManifest)
	}
	ref := strings.TrimSpace(list.AuthorizationRef)
	if ref == "" || len(ref) > 256 {
		return deploymentErr(DeploymentReasonInvalidManifest)
	}
	sigRaw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(list.Signature))
	if err != nil || len(sigRaw) != ed25519.SignatureSize {
		return deploymentErr(DeploymentReasonInvalidManifest)
	}
	seen := map[string]bool{}
	for _, spec := range list.Tenants {
		if !ValidUUID(spec.TenantID) || !ValidUUID(spec.ApprovedBy) || !ValidUUID(spec.SecretVersion) {
			return deploymentErr(DeploymentReasonInvalidManifest)
		}
		key := strings.ToLower(spec.TenantID)
		if seen[key] {
			return deploymentErr(DeploymentReasonInvalidManifest)
		}
		seen[key] = true
	}
	return nil
}

func approvedListPayload(list ApprovedList, includeSignature bool) ([]byte, error) {
	cp := ApprovedList{
		ApprovalID:         list.ApprovalID,
		ApprovedAt:         list.ApprovedAt,
		AuthorizationRef:   list.AuthorizationRef,
		DeploymentIdentity: list.DeploymentIdentity,
		Tenants:            make([]ApprovedTenantSpec, len(list.Tenants)),
	}
	if includeSignature {
		cp.Signature = list.Signature
	}
	copy(cp.Tenants, list.Tenants)
	sort.Slice(cp.Tenants, func(i, j int) bool {
		return strings.ToLower(cp.Tenants[i].TenantID) < strings.ToLower(cp.Tenants[j].TenantID)
	})
	for i := range cp.Tenants {
		defaults := make(map[string]string, len(cp.Tenants[i].DefaultProfiles))
		for k, v := range cp.Tenants[i].DefaultProfiles {
			defaults[k] = v
		}
		cp.Tenants[i].DefaultProfiles = defaults
		profiles := append([]modelapi.Profile{}, cp.Tenants[i].Profiles...)
		for j := range profiles {
			steps := append([]string{}, profiles[j].Steps...)
			sort.Strings(steps)
			profiles[j].Steps = steps
		}
		sort.Slice(profiles, func(a, b int) bool { return profiles[a].ID < profiles[b].ID })
		cp.Tenants[i].Profiles = profiles
	}
	return json.Marshal(cp)
}

// SignApprovedList creates the approval signature over the canonical manifest
// payload with the deployment approval authority private key.
func SignApprovedList(list ApprovedList, privateKey ed25519.PrivateKey) (ApprovedList, error) {
	if len(privateKey) != ed25519.PrivateKeySize {
		return ApprovedList{}, deploymentErr(DeploymentReasonApprovalInvalid)
	}
	list.Signature = ""
	payload, err := approvedListPayload(list, false)
	if err != nil {
		return ApprovedList{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	list.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload))
	return list, nil
}

// VerifyApprovedListApproval verifies the manifest structure and approval
// signature against the deployment trust approval keys.
func VerifyApprovedListApproval(list ApprovedList, trust *modelapi.DeploymentTrust) error {
	if trust == nil {
		return deploymentErr(DeploymentReasonUnauthorized)
	}
	if err := validateApprovedListStructure(list); err != nil {
		return err
	}
	signature, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(list.Signature))
	payload, err := approvedListPayload(list, false)
	if err != nil || !trust.VerifyApprovalSignature(payload, signature) {
		return deploymentErr(DeploymentReasonApprovalInvalid)
	}
	return nil
}

// ApprovedListProofDigest returns the canonical digest bound into an operator
// operation proof for a list-scoped command (dry-run, import, switch).
func ApprovedListProofDigest(list ApprovedList) string {
	payload, _ := approvedListPayload(list, true)
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// TenantIDsProofDigest returns the canonical digest bound into an operator
// operation proof for rollback job revocation commands.
func TenantIDsProofDigest(tenantIDs []string) string {
	canonical := make([]string, 0, len(tenantIDs))
	for _, id := range tenantIDs {
		canonical = append(canonical, strings.ToLower(strings.TrimSpace(id)))
	}
	sort.Strings(canonical)
	raw, _ := json.Marshal(canonical)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// DecodeApprovedList strictly parses the signed approved tenant manifest.
func DecodeApprovedList(raw []byte) (ApprovedList, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ApprovedList{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	var list ApprovedList
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&list); err != nil {
		return ApprovedList{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return ApprovedList{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	if err := validateApprovedListStructure(list); err != nil {
		return ApprovedList{}, err
	}
	return list, nil
}

// ModelAPIDeploymentOptions carries the deployment identity proof, trust
// roots, validated policy and credential catalog used by every deployment
// operation.
type ModelAPIDeploymentOptions struct {
	OperatorID    string
	Trust         *modelapi.DeploymentTrust
	OperatorProof []byte
	Policy        modelapi.DeploymentPolicy
	Catalog       *modelapi.SecretCatalog
	// LegacyConfig is optional legacy deployment config context for dry-run
	// profile mapping. It is never read by import, switch or rollback.
	LegacyConfig *splitllm.Config
	Now          time.Time
}

func (o ModelAPIDeploymentOptions) now() time.Time {
	if o.Now.IsZero() {
		return time.Now().UTC()
	}
	return o.Now.UTC()
}

// authorized verifies the operation proof signed by the registered deployment
// identity key over the action and canonical request digest. A caller-supplied
// operator UUID without the matching private key is rejected.
func (o ModelAPIDeploymentOptions) authorized(action, requestDigest string) bool {
	if o.Trust == nil || !ValidUUID(o.OperatorID) {
		return false
	}
	return o.Trust.VerifyOperatorProof(strings.ToLower(strings.TrimSpace(o.OperatorID)), action, requestDigest, o.OperatorProof)
}

// verifyApprovedListForExecution verifies the signed manifest and binds the
// executing deployment identity to the identity named in the signed approval.
func (o ModelAPIDeploymentOptions) verifyApprovedListForExecution(list ApprovedList) *DeploymentError {
	if err := VerifyApprovedListApproval(list, o.Trust); err != nil {
		var derr *DeploymentError
		if errors.As(err, &derr) {
			return derr
		}
		return deploymentErr(DeploymentReasonApprovalInvalid)
	}
	if !strings.EqualFold(strings.TrimSpace(o.OperatorID), strings.TrimSpace(list.DeploymentIdentity)) {
		return deploymentErr(DeploymentReasonUnauthorized)
	}
	return nil
}

func (o ModelAPIDeploymentOptions) operatorUUID() string {
	if !ValidUUID(o.OperatorID) {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(o.OperatorID))
}

func approvalAuditMeta(list ApprovedList) map[string]any {
	return map[string]any{
		"approval_id":         list.ApprovalID,
		"approval_digest":     ApprovedListProofDigest(list),
		"authorization_ref":   strings.TrimSpace(list.AuthorizationRef),
		"deployment_identity": strings.ToLower(strings.TrimSpace(list.DeploymentIdentity)),
	}
}

func requireLegacyDeploymentMode(ctx context.Context, db ModelAPIDeploymentDB) *DeploymentError {
	state, err := modelapi.LoadDeploymentMode(ctx, db)
	if err != nil || !state.LegacyReadable() {
		return deploymentErr(DeploymentReasonModeClosed)
	}
	return nil
}

func deploymentAudit(ctx context.Context, execer audit.Execer, tenantID, targetType, targetID, action, result, reason, operatorID string, meta map[string]any) error {
	if meta == nil {
		meta = map[string]any{}
	}
	if operatorID != "" {
		meta["operator_id"] = operatorID
	}
	ev := audit.Event{
		TenantID:   tenantID,
		Category:   audit.CategoryModelAPI,
		Action:     action,
		ActorType:  audit.ActorSystem,
		ActorID:    operatorID,
		TargetType: targetType,
		TargetID:   targetID,
		Result:     result,
		ReasonCode: reason,
		Metadata:   meta,
	}
	return audit.Record(ctx, execer, ev)
}

func (o ModelAPIDeploymentOptions) rejectAudit(ctx context.Context, db ModelAPIDeploymentDB, tenantID, targetType, targetID, action, reason string, meta map[string]any) {
	_ = deploymentAudit(ctx, db, validTenantOrEmpty(tenantID), targetType, targetID, action, audit.ResultDenied, reason, o.operatorUUID(), meta)
}

func validTenantOrEmpty(value string) string {
	if ValidUUID(value) {
		return value
	}
	return ""
}

// ---------------------------------------------------------------------------
// Dry-run
// ---------------------------------------------------------------------------

// DryRunProfileMapping reports how one approved profile maps to the legacy
// deployment and the read-only template catalog. It contains no secret data.
type DryRunProfileMapping struct {
	ProfileID            string   `json:"profile_id"`
	Model                string   `json:"model"`
	Steps                []string `json:"steps"`
	Enabled              bool     `json:"enabled"`
	TemplateBound        bool     `json:"template_bound"`
	LegacyProfileMatched bool     `json:"legacy_profile_matched"`
}

// DryRunDefaultProblem reports one invalid default or missing binding.
type DryRunDefaultProblem struct {
	Step      string `json:"step"`
	ProfileID string `json:"profile_id"`
	Reason    string `json:"reason"`
}

// DryRunBindingProblem reports one missing workspace/axis binding for a legacy
// default profile.
type DryRunBindingProblem struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Step        string `json:"step"`
	ProfileID   string `json:"profile_id"`
	Reason      string `json:"reason"`
}

// DryRunTenant is the redacted per-tenant dry-run report. It reports endpoint
// permit match counts, profile mappings, invalid defaults and missing
// bindings. Credential material, credential file paths and credential
// references never appear.
type DryRunTenant struct {
	TenantID              string                 `json:"tenant_id"`
	Environment           string                 `json:"environment"`
	EnvironmentMatch      bool                   `json:"environment_match"`
	EndpointValid         bool                   `json:"endpoint_valid"`
	TenantWhitelisted     bool                   `json:"tenant_whitelisted"`
	WorkspaceTotal        int                    `json:"workspace_total"`
	EndpointPermitMatches int                    `json:"endpoint_permit_matches"`
	CredentialVersionOK   bool                   `json:"credential_version_ok"`
	ProfileMappings       []DryRunProfileMapping `json:"profile_mappings"`
	InvalidDefaults       []DryRunDefaultProblem `json:"invalid_defaults"`
	MissingBindings       []DryRunBindingProblem `json:"missing_bindings"`
	LegacyDefaultsToMove  int                    `json:"legacy_defaults_to_move"`
}

// DryRunApprovedImport validates an approved list against the deployment
// policy, credential catalog and legacy configuration and returns the
// redacted per-tenant report. It performs no writes.
func DryRunApprovedImport(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, list ApprovedList) ([]DryRunTenant, error) {
	if !opts.authorized(DeploymentProofActionDryRun, ApprovedListProofDigest(list)) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionImportRejected, DeploymentReasonUnauthorized, nil)
		return nil, deploymentErr(DeploymentReasonUnauthorized)
	}
	if derr := opts.verifyApprovedListForExecution(list); derr != nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionImportRejected, derr.Reason, nil)
		return nil, derr
	}
	if derr := requireLegacyDeploymentMode(ctx, db); derr != nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionImportRejected, derr.Reason, nil)
		return nil, derr
	}
	if !opts.Policy.Ready() || opts.Catalog == nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionImportRejected, DeploymentReasonPolicyUnavailable, nil)
		return nil, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	report := make([]DryRunTenant, 0, len(list.Tenants))
	for _, spec := range list.Tenants {
		entry, err := dryRunTenant(ctx, db, opts, spec)
		if err != nil {
			return nil, err
		}
		report = append(report, entry)
	}
	return report, nil
}

func dryRunTenant(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, spec ApprovedTenantSpec) (DryRunTenant, error) {
	now := opts.now()
	out := DryRunTenant{
		TenantID:          spec.TenantID,
		Environment:       spec.Environment,
		EnvironmentMatch:  spec.Environment == opts.Policy.Environment,
		TenantWhitelisted: opts.Policy.AllowsTenant(spec.TenantID),
		ProfileMappings:   []DryRunProfileMapping{},
		InvalidDefaults:   []DryRunDefaultProblem{},
		MissingBindings:   []DryRunBindingProblem{},
	}
	if _, err := modelapi.CanonicalEndpoint(spec.BaseURL); err == nil {
		out.EndpointValid = true
	}
	tenantUUID, _ := uuid.Parse(spec.TenantID)
	secretUUID, err := uuid.Parse(spec.SecretVersion)
	if err == nil && secretUUID != uuid.Nil && opts.Catalog != nil {
		if _, berr := opts.Catalog.LookupBinding(tenantUUID, secretUUID, spec.BaseURL, spec.Environment, now); berr == nil {
			out.CredentialVersionOK = true
		}
	}
	var workspaces []string
	rows, err := db.Query(ctx, `SELECT id::text FROM workspace WHERE tenant_id=$1::uuid ORDER BY id`, spec.TenantID)
	if err != nil {
		return DryRunTenant{}, errors.New("modelapi deployment: load tenant workspaces failed")
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return DryRunTenant{}, errors.New("modelapi deployment: scan workspace failed")
		}
		workspaces = append(workspaces, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return DryRunTenant{}, errors.New("modelapi deployment: read workspaces failed")
	}
	rows.Close()
	out.WorkspaceTotal = len(workspaces)
	if out.EndpointValid && out.EnvironmentMatch && out.TenantWhitelisted && out.CredentialVersionOK {
		for _, ws := range workspaces {
			if opts.Policy.AllowsWorkspace(ws) {
				out.EndpointPermitMatches++
			}
		}
	}

	legacyProfiles := map[string]bool{}
	if opts.LegacyConfig != nil {
		for _, p := range opts.LegacyConfig.Profiles {
			legacyProfiles[p.ID] = true
		}
	}
	specProfiles := map[string]modelapi.Profile{}
	for _, p := range spec.Profiles {
		specProfiles[p.ID] = p
	}
	for _, p := range spec.Profiles {
		_, bound := opts.Policy.TemplateFor(p.ID)
		out.ProfileMappings = append(out.ProfileMappings, DryRunProfileMapping{
			ProfileID:            p.ID,
			Model:                p.Model,
			Steps:                append([]string{}, p.Steps...),
			Enabled:              p.Enabled,
			TemplateBound:        bound,
			LegacyProfileMatched: legacyProfiles[p.ID],
		})
	}
	// Invalid defaults in the approved spec (same rules as PUT T).
	for _, step := range sortedStringMapKeys(spec.DefaultProfiles) {
		profileID := spec.DefaultProfiles[step]
		reason := ""
		if !modelapi.IsSupportedStep(step) {
			reason = "step_not_supported"
		} else if p, ok := specProfiles[profileID]; !ok {
			reason = "profile_missing"
		} else if !p.Enabled {
			reason = "profile_disabled"
		} else if !profileStepsContain(p.Steps, step) {
			reason = "step_not_supported"
		}
		if reason != "" {
			out.InvalidDefaults = append(out.InvalidDefaults, DryRunDefaultProblem{Step: step, ProfileID: profileID, Reason: reason})
		}
	}
	// Legacy workspace defaults and bindings.
	for _, ws := range workspaces {
		wsCfg, ok, err := loadLegacyWorkspaceSplitConfig(ctx, db, spec.TenantID, ws)
		if err != nil {
			return DryRunTenant{}, err
		}
		if !ok {
			continue
		}
		for _, step := range sortedStringMapKeys(wsCfg.DefaultProfiles) {
			profileID := wsCfg.DefaultProfiles[step]
			if profileID == "" {
				continue
			}
			out.LegacyDefaultsToMove++
			problem := ""
			if !modelapi.IsSupportedStep(step) {
				problem = "step_not_supported"
			} else if _, ok := specProfiles[profileID]; !ok {
				problem = "profile_not_approved"
			} else if p := specProfiles[profileID]; !p.Enabled {
				problem = "profile_disabled"
			} else if !profileStepsContain(specProfiles[profileID].Steps, step) {
				problem = "step_not_supported"
			}
			if problem != "" {
				out.MissingBindings = append(out.MissingBindings, DryRunBindingProblem{
					WorkspaceID: ws, Step: step, ProfileID: profileID, Reason: problem,
				})
				continue
			}
			if !legacyBindingPresent(wsCfg, step, profileID) {
				out.MissingBindings = append(out.MissingBindings, DryRunBindingProblem{
					WorkspaceID: ws, Step: step, ProfileID: profileID, Reason: "binding_missing",
				})
			}
		}
	}
	return out, nil
}

// EnabledDefaultsIncomplete reports whether an approved config would fail the
// complete-default rule when enabled.
func (s ApprovedTenantSpec) EnabledDefaultsIncomplete() bool {
	for _, step := range modelapi.SupportedSteps {
		if _, ok := s.DefaultProfiles[step]; !ok {
			return true
		}
	}
	return false
}

func sortedStringMapKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func profileStepsContain(steps []string, step string) bool {
	for _, s := range steps {
		if s == step {
			return true
		}
	}
	return false
}

type legacyWorkspaceSplitConfig struct {
	DefaultProfiles map[string]string
	DefaultAgents   map[string]string
	Bindings        map[string]map[string]string
}

func legacyBindingPresent(cfg legacyWorkspaceSplitConfig, step, profileID string) bool {
	if byProfile, ok := cfg.Bindings[step]; ok {
		if agent, exists := byProfile[profileID]; exists {
			return strings.TrimSpace(agent) != ""
		}
	}
	return strings.TrimSpace(cfg.DefaultAgents[step]) != ""
}

func loadLegacyWorkspaceSplitConfig(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, tenantID, workspaceID string) (legacyWorkspaceSplitConfig, bool, error) {
	cfg := legacyWorkspaceSplitConfig{
		DefaultProfiles: map[string]string{},
		DefaultAgents:   map[string]string{},
		Bindings:        map[string]map[string]string{},
	}
	var raw []byte
	err := q.QueryRow(ctx, `
		SELECT COALESCE(settings -> $3, '{}'::jsonb)
		FROM workspace
		WHERE id=$1::uuid AND tenant_id=$2::uuid
	`, workspaceID, tenantID, SplitWorkspaceConfigSettingKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return cfg, false, nil
	}
	if err != nil {
		return cfg, false, errors.New("modelapi deployment: load workspace split config failed")
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return cfg, false, nil
	}
	var decoded struct {
		DefaultProfiles map[string]string            `json:"default_profiles"`
		DefaultAgents   map[string]string            `json:"default_agents"`
		Bindings        map[string]map[string]string `json:"bindings"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return cfg, false, errors.New("modelapi deployment: workspace split config is malformed")
	}
	if decoded.DefaultProfiles != nil {
		cfg.DefaultProfiles = decoded.DefaultProfiles
	}
	if decoded.DefaultAgents != nil {
		cfg.DefaultAgents = decoded.DefaultAgents
	}
	if decoded.Bindings != nil {
		cfg.Bindings = decoded.Bindings
	}
	return cfg, true, nil
}

// ---------------------------------------------------------------------------
// Import
// ---------------------------------------------------------------------------

// ImportResult summarizes one idempotent import call.
type ImportResult struct {
	TenantID   string `json:"tenant_id"`
	Imported   bool   `json:"imported"`
	Repeated   bool   `json:"repeated"`
	Rev        int64  `json:"rev"`
	Generation int64  `json:"generation"`
}

type deploymentConfigRow struct {
	BaseURL             string
	Environment         string
	EgressPermit        bool
	Enabled             bool
	Limits              modelapi.Limits
	DefaultProfiles     map[string]string
	SecretVersion       string
	Rev                 int64
	Generation          int64
	Digest              string
	PolicyDigest        string
	RotationPending     bool
	ProviderUnavailable int64
}

type deploymentQueryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func loadDeploymentRootForUpdate(ctx context.Context, q deploymentQueryer, tenantID string, forUpdate bool) (*deploymentConfigRow, []modelapi.Profile, error) {
	lock := ""
	if forUpdate {
		lock = " FOR UPDATE"
	}
	var row deploymentConfigRow
	var limitsRaw, defaultsRaw []byte
	err := q.QueryRow(ctx, `
		SELECT base_url, environment, egress_permit, enabled, limits, default_profiles,
		       COALESCE(secret_version::text,''), rev, generation, digest, policy_digest,
		       rotation_pending, provider_unavailable_generation
		FROM tenant_model_config
		WHERE tenant_id=$1::uuid`+lock, tenantID).Scan(
		&row.BaseURL, &row.Environment, &row.EgressPermit, &row.Enabled,
		&limitsRaw, &defaultsRaw, &row.SecretVersion, &row.Rev, &row.Generation,
		&row.Digest, &row.PolicyDigest, &row.RotationPending, &row.ProviderUnavailable,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, errors.New("modelapi deployment: load tenant model config failed")
	}
	if err := json.Unmarshal(limitsRaw, &row.Limits); err != nil {
		return nil, nil, errors.New("modelapi deployment: tenant model limits are malformed")
	}
	row.DefaultProfiles = map[string]string{}
	if len(defaultsRaw) > 0 {
		if err := json.Unmarshal(defaultsRaw, &row.DefaultProfiles); err != nil {
			return nil, nil, errors.New("modelapi deployment: tenant model defaults are malformed")
		}
	}
	profiles, err := loadDeploymentProfiles(ctx, q, tenantID)
	if err != nil {
		return nil, nil, err
	}
	return &row, profiles, nil
}

func loadDeploymentProfiles(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, tenantID string) ([]modelapi.Profile, error) {
	rows, err := q.Query(ctx, `
		SELECT id, label, model, steps, enabled,
		       max_input_bytes, max_output_tokens, max_cost_per_call_micros
		FROM tenant_model_profile
		WHERE tenant_id=$1::uuid AND deleted_at IS NULL
		ORDER BY id
	`, tenantID)
	if err != nil {
		return nil, errors.New("modelapi deployment: load tenant profiles failed")
	}
	defer rows.Close()
	out := []modelapi.Profile{}
	for rows.Next() {
		var p modelapi.Profile
		if err := rows.Scan(&p.ID, &p.Label, &p.Model, &p.Steps, &p.Enabled,
			&p.MaxInputBytes, &p.MaxOutputTokens, &p.MaxCostPerCallMicros); err != nil {
			return nil, errors.New("modelapi deployment: scan tenant profile failed")
		}
		if p.Steps == nil {
			p.Steps = []string{}
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, errors.New("modelapi deployment: read tenant profiles failed")
	}
	return out, nil
}

func specToPutRequest(spec ApprovedTenantSpec) modelapi.PutTenantRequest {
	defaults := spec.DefaultProfiles
	if defaults == nil {
		defaults = map[string]string{}
	}
	profiles := spec.Profiles
	if profiles == nil {
		profiles = []modelapi.Profile{}
	}
	return modelapi.PutTenantRequest{
		BaseURL:         spec.BaseURL,
		Environment:     spec.Environment,
		EgressPermit:    spec.EgressPermit,
		Limits:          spec.Limits,
		DefaultProfiles: defaults,
		Profiles:        profiles,
	}
}

func sortedProfiles(in []modelapi.Profile) []modelapi.Profile {
	out := make([]modelapi.Profile, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	for i := range out {
		steps := append([]string{}, out[i].Steps...)
		sort.Strings(steps)
		out[i].Steps = steps
	}
	return out
}

func profilesEquivalent(a, b []modelapi.Profile) bool {
	sa, sb := sortedProfiles(a), sortedProfiles(b)
	if len(sa) != len(sb) {
		return false
	}
	for i := range sa {
		if sa[i].ID != sb[i].ID || sa[i].Label != sb[i].Label || sa[i].Model != sb[i].Model ||
			sa[i].Enabled != sb[i].Enabled || sa[i].MaxInputBytes != sb[i].MaxInputBytes ||
			sa[i].MaxOutputTokens != sb[i].MaxOutputTokens || sa[i].MaxCostPerCallMicros != sb[i].MaxCostPerCallMicros ||
			strings.Join(sa[i].Steps, ",") != strings.Join(sb[i].Steps, ",") {
			return false
		}
	}
	return true
}

func mapsEquivalent(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

func approvedSpecsEquivalent(a, b ApprovedTenantSpec) bool {
	if !strings.EqualFold(strings.TrimSpace(a.TenantID), strings.TrimSpace(b.TenantID)) ||
		a.BaseURL != b.BaseURL || a.Environment != b.Environment ||
		a.EgressPermit != b.EgressPermit || a.Limits != b.Limits ||
		!mapsEquivalent(a.DefaultProfiles, b.DefaultProfiles) ||
		!profilesEquivalent(a.Profiles, b.Profiles) ||
		!strings.EqualFold(strings.TrimSpace(a.SecretVersion), strings.TrimSpace(b.SecretVersion)) ||
		!strings.EqualFold(strings.TrimSpace(a.ApprovedBy), strings.TrimSpace(b.ApprovedBy)) {
		return false
	}
	return true
}

func approvedSpecInList(list ApprovedList, spec ApprovedTenantSpec) (ApprovedTenantSpec, bool) {
	for _, entry := range list.Tenants {
		if strings.EqualFold(strings.TrimSpace(entry.TenantID), strings.TrimSpace(spec.TenantID)) {
			return entry, true
		}
	}
	return ApprovedTenantSpec{}, false
}

func mergeAuditMeta(meta map[string]any, extra map[string]any) map[string]any {
	if meta == nil {
		meta = map[string]any{}
	}
	for k, v := range extra {
		meta[k] = v
	}
	return meta
}

func specMatchesRoot(spec ApprovedTenantSpec, req modelapi.PutTenantRequest, root *deploymentConfigRow, profiles []modelapi.Profile) bool {
	if root.BaseURL != spec.BaseURL || root.Environment != spec.Environment ||
		root.EgressPermit != spec.EgressPermit || root.Limits != spec.Limits ||
		!mapsEquivalent(root.DefaultProfiles, req.DefaultProfiles) ||
		!strings.EqualFold(root.SecretVersion, spec.SecretVersion) {
		return false
	}
	return profilesEquivalent(profiles, req.Profiles)
}

func validateApprovedSpec(opts ModelAPIDeploymentOptions, spec ApprovedTenantSpec, stateEnabled bool) *DeploymentError {
	ctx := context.Background()
	req := specToPutRequest(spec)
	if ce := modelapi.ValidatePutTenant(req, stateEnabled); ce != nil {
		if ce.Code == modelapi.CodeUnsafeEndpoint {
			return deploymentErr(DeploymentReasonInvalidConfig)
		}
		return deploymentErr(DeploymentReasonInvalidConfig)
	}
	if spec.Environment != opts.Policy.Environment {
		return deploymentErr(DeploymentReasonInvalidConfig)
	}
	if _, err := modelapi.CanonicalEndpoint(spec.BaseURL); err != nil {
		return deploymentErr(DeploymentReasonInvalidConfig)
	}
	// Credential binding is checked before the tenant whitelist so a copied
	// cross-tenant credential is always classified as a rejected credential
	// binding rather than a generic policy precondition.
	secretUUID, err := uuid.Parse(spec.SecretVersion)
	if err != nil || secretUUID == uuid.Nil || opts.Catalog == nil {
		return deploymentErr(DeploymentReasonCredentialRejected)
	}
	tenantUUID, err := uuid.Parse(spec.TenantID)
	if err != nil || tenantUUID == uuid.Nil {
		return deploymentErr(DeploymentReasonInvalidManifest)
	}
	// A credential version bound to another tenant, endpoint or environment is
	// rejected: cross-tenant credential copies can never be imported.
	if _, berr := opts.Catalog.LookupBinding(tenantUUID, secretUUID, spec.BaseURL, spec.Environment, opts.now()); berr != nil {
		return deploymentErr(DeploymentReasonCredentialRejected)
	}
	if !opts.Policy.AllowsTenant(spec.TenantID) {
		return deploymentErr(DeploymentReasonSwitchPrecondition)
	}
	for _, p := range spec.Profiles {
		if !p.Enabled {
			continue
		}
		if _, ok := opts.Policy.TemplateFor(p.ID); !ok {
			return deploymentErr(DeploymentReasonInvalidConfig)
		}
	}
	_ = ctx
	return nil
}

// ImportApprovedTenant imports or verifies one approved tenant as a disabled
// draft. The signed approved list is verified before any write and the spec
// must exactly match the signed entry for that tenant. The operation is
// idempotent: an identical existing root keeps one row, revision and
// generation, while a differing existing root is rejected as a conflict without
// overwriting administrator-maintained configuration. Enabling is never
// performed by import; it requires later controlled deployment switch.
func ImportApprovedTenant(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, list ApprovedList, spec ApprovedTenantSpec) (ImportResult, error) {
	if !opts.authorized(DeploymentProofActionImport, ApprovedListProofDigest(list)) {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonUnauthorized, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonUnauthorized)
	}
	if derr := opts.verifyApprovedListForExecution(list); derr != nil {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, derr.Reason, nil)
		return ImportResult{}, derr
	}
	if derr := requireLegacyDeploymentMode(ctx, db); derr != nil {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, derr.Reason, nil)
		return ImportResult{}, derr
	}
	approved, ok := approvedSpecInList(list, spec)
	if !ok || !approvedSpecsEquivalent(approved, spec) {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonInvalidManifest, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	if !opts.Policy.Ready() || opts.Catalog == nil {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonPolicyUnavailable, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	if !ValidUUID(spec.TenantID) || !ValidUUID(spec.ApprovedBy) {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, "", ModelAPIActionImportRejected, DeploymentReasonInvalidManifest, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	req := specToPutRequest(spec)
	if verr := validateApprovedSpec(opts, spec, false); verr != nil {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, verr.Reason, nil)
		return ImportResult{}, verr
	}
	operatorID := opts.operatorUUID()
	approvalMeta := approvalAuditMeta(list)
	policyDigest, derr := modelapi.CompilePolicyDigest(opts.Policy)
	if derr != nil {
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonPolicyUnavailable, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}

	tx, err := db.Begin(ctx)
	if err != nil {
		return ImportResult{}, errors.New("modelapi deployment: begin import failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()

	// Serialize on the tenant row with the same lock order used by HTTP
	// writers and recheck existence and the approving tenant admin.
	var tenantStatus string
	err = tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, spec.TenantID).Scan(&tenantStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonTenantNotFound, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonTenantNotFound)
	}
	if err != nil {
		return ImportResult{}, errors.New("modelapi deployment: lock tenant failed")
	}
	var approvalRole, approvalStatus string
	err = tx.QueryRow(ctx, `
		SELECT role, status FROM tenant_membership
		WHERE tenant_id=$1::uuid AND user_id=$2::uuid
	`, spec.TenantID, spec.ApprovedBy).Scan(&approvalRole, &approvalStatus)
	if errors.Is(err, pgx.ErrNoRows) || err != nil || approvalRole != authz.TenantRoleAdmin || approvalStatus != authz.MembershipActive {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonAdminApproval, nil)
		return ImportResult{}, deploymentErr(DeploymentReasonAdminApproval)
	}

	root, profiles, err := loadDeploymentRootForUpdate(ctx, tx, spec.TenantID, true)
	if err != nil {
		return ImportResult{}, err
	}
	if root != nil {
		if specMatchesRoot(spec, req, root, profiles) {
			meta := mergeAuditMeta(map[string]any{
				"scope": "tenant", "target": DeploymentTargetTenantConfig,
				"before_version": root.Rev, "after_version": root.Rev,
				"changed_fields": []string{}, "changed_count": 0,
				"repeated": true, "approved_by": spec.ApprovedBy,
			}, approvalMeta)
			if err := deploymentAudit(ctx, tx, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportNoop, audit.ResultSuccess, "", operatorID, meta); err != nil {
				return ImportResult{}, errors.New("modelapi deployment: audit import noop failed")
			}
			if err := tx.Commit(ctx); err != nil {
				return ImportResult{}, errors.New("modelapi deployment: commit import noop failed")
			}
			return ImportResult{TenantID: spec.TenantID, Repeated: true, Rev: root.Rev, Generation: root.Generation}, nil
		}
		_ = tx.Rollback(ctx)
		meta := mergeAuditMeta(map[string]any{
			"scope": "tenant", "target": DeploymentTargetTenantConfig,
			"before_version": root.Rev, "after_version": nil,
			"changed_fields": []string{}, "changed_count": 0,
			"repeated": false, "approved_by": spec.ApprovedBy,
		}, approvalMeta)
		opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImportRejected, DeploymentReasonImportConflict, meta)
		return ImportResult{}, deploymentErr(DeploymentReasonImportConflict)
	}

	limitsJSON, _ := json.Marshal(req.Limits)
	defaultsJSON, _ := json.Marshal(req.DefaultProfiles)
	storedProfiles := sortedProfiles(req.Profiles)
	digest := modelapi.ConfigDigest(req.BaseURL, req.Environment, req.EgressPermit, false, req.Limits, req.DefaultProfiles, storedProfiles, strings.ToLower(spec.SecretVersion), policyDigest)
	var gen int64
	if err := tx.QueryRow(ctx, `SELECT nextval('tenant_model_generation_seq')`).Scan(&gen); err != nil {
		return ImportResult{}, errors.New("modelapi deployment: allocate generation failed")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO tenant_model_config (
			tenant_id, base_url, environment, egress_permit, enabled, limits, default_profiles,
			secret_version, rev, generation, digest, policy_digest, created_by, updated_by
		) VALUES ($1::uuid, $2, $3, $4, false, $5::jsonb, $6::jsonb, $7::uuid, 1, $8, $9, $10, $11::uuid, $11::uuid)
	`, spec.TenantID, req.BaseURL, req.Environment, req.EgressPermit, string(limitsJSON), string(defaultsJSON),
		strings.ToLower(spec.SecretVersion), gen, digest, policyDigest, operatorID); err != nil {
		return ImportResult{}, errors.New("modelapi deployment: insert imported config failed")
	}
	for _, p := range storedProfiles {
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenant_model_profile (
				tenant_id, id, label, model, steps, enabled,
				max_input_bytes, max_output_tokens, max_cost_per_call_micros
			) VALUES ($1::uuid, $2, $3, $4, $5::text[], $6, $7, $8, $9)
		`, spec.TenantID, p.ID, p.Label, p.Model, p.Steps, p.Enabled,
			p.MaxInputBytes, p.MaxOutputTokens, p.MaxCostPerCallMicros); err != nil {
			return ImportResult{}, errors.New("modelapi deployment: insert imported profile failed")
		}
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1::uuid, $2, 1, $3)
	`, spec.TenantID, modelapi.OutboxTenantScope, ModelAPIActionImported); err != nil {
		return ImportResult{}, errors.New("modelapi deployment: insert import outbox failed")
	}
	meta := mergeAuditMeta(map[string]any{
		"scope": "tenant", "target": DeploymentTargetTenantConfig,
		"before_version": 0, "after_version": 1,
		"changed_fields": []string{"base_url", "environment", "egress_permit", "limits", "default_profiles", "profiles", "secret_version"},
		"changed_count":  7, "repeated": false, "approved_by": spec.ApprovedBy, "enabled": false,
	}, approvalMeta)
	if err := deploymentAudit(ctx, tx, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionImported, audit.ResultSuccess, "", operatorID, meta); err != nil {
		return ImportResult{}, errors.New("modelapi deployment: audit import failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return ImportResult{}, errors.New("modelapi deployment: commit import failed")
	}
	return ImportResult{TenantID: spec.TenantID, Imported: true, Rev: 1, Generation: gen}, nil
}

// ---------------------------------------------------------------------------
// Controlled policy recompilation
// ---------------------------------------------------------------------------

// RecompileResult summarizes one controlled recompilation.
type RecompileResult struct {
	TenantID   string `json:"tenant_id"`
	Recompiled bool   `json:"recompiled"`
	Noop       bool   `json:"noop"`
	Rev        int64  `json:"rev"`
	Generation int64  `json:"generation"`
}

// RecompileTenantPolicy recompiles the stored policy digest of one tenant
// under the current validated deployment policy. Under the exclusive tenant
// row fence it updates policy_digest, advances the revision and generation,
// recomputes the non-secret config digest, records one audit row and an outbox
// event. The resolver's digest check is never relaxed: a mismatched config
// stays STALE until this controlled operation runs.
func RecompileTenantPolicy(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, tenantID string) (RecompileResult, error) {
	if !opts.authorized(DeploymentProofActionRecompile, TenantIDsProofDigest([]string{tenantID})) {
		opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonUnauthorized, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonUnauthorized)
	}
	if !ValidUUID(tenantID) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetTenantConfig, "", ModelAPIActionRecompileRejected, DeploymentReasonInvalidManifest, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonInvalidManifest)
	}
	if !opts.Policy.Ready() {
		opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonPolicyUnavailable, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	policyDigest, derr := modelapi.CompilePolicyDigest(opts.Policy)
	if derr != nil {
		opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonPolicyUnavailable, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	operatorID := opts.operatorUUID()
	tx, err := db.Begin(ctx)
	if err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: begin recompile failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonTenantNotFound, nil)
			return RecompileResult{}, deploymentErr(DeploymentReasonTenantNotFound)
		}
		return RecompileResult{}, errors.New("modelapi deployment: lock tenant failed")
	}
	root, profiles, err := loadDeploymentRootForUpdate(ctx, tx, tenantID, true)
	if err != nil {
		return RecompileResult{}, err
	}
	if root == nil {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonTenantNotFound, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonTenantNotFound)
	}
	if root.PolicyDigest == policyDigest {
		meta := map[string]any{
			"scope": "tenant", "target": DeploymentTargetTenantConfig,
			"before_version": root.Rev, "after_version": root.Rev,
			"changed_fields": []string{}, "changed_count": 0, "recompiled": false,
		}
		if err := deploymentAudit(ctx, tx, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileNoop, audit.ResultSuccess, "", operatorID, meta); err != nil {
			return RecompileResult{}, errors.New("modelapi deployment: audit recompile noop failed")
		}
		if err := tx.Commit(ctx); err != nil {
			return RecompileResult{}, errors.New("modelapi deployment: commit recompile noop failed")
		}
		return RecompileResult{TenantID: tenantID, Noop: true, Rev: root.Rev, Generation: root.Generation}, nil
	}
	if root.Rev >= modelapi.MaxSafeInteger {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompileRejected, DeploymentReasonSwitchPrecondition, nil)
		return RecompileResult{}, deploymentErr(DeploymentReasonSwitchPrecondition)
	}
	newRev := root.Rev + 1
	var newGen int64
	if err := tx.QueryRow(ctx, `SELECT nextval('tenant_model_generation_seq')`).Scan(&newGen); err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: allocate generation failed")
	}
	storedProfiles := sortedProfiles(profiles)
	digest := modelapi.ConfigDigest(root.BaseURL, root.Environment, root.EgressPermit, root.Enabled, root.Limits, root.DefaultProfiles, storedProfiles, strings.ToLower(root.SecretVersion), policyDigest)
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_model_config SET
			rev=$2, generation=$3, policy_digest=$4, digest=$5,
			updated_at=now(), updated_by=$6::uuid
		WHERE tenant_id=$1::uuid
	`, tenantID, newRev, newGen, policyDigest, digest, operatorID); err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: update recompiled config failed")
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
		VALUES ($1::uuid, $2, $3, $4)
	`, tenantID, modelapi.OutboxTenantScope, newRev, ModelAPIActionRecompiled); err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: insert recompile outbox failed")
	}
	meta := map[string]any{
		"scope": "tenant", "target": DeploymentTargetTenantConfig,
		"before_version": root.Rev, "after_version": newRev,
		"changed_fields": []string{"policy_digest"}, "changed_count": 1, "recompiled": true,
	}
	if err := deploymentAudit(ctx, tx, tenantID, DeploymentTargetTenantConfig, tenantID, ModelAPIActionRecompiled, audit.ResultSuccess, "", operatorID, meta); err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: audit recompile failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return RecompileResult{}, errors.New("modelapi deployment: commit recompile failed")
	}
	return RecompileResult{TenantID: tenantID, Recompiled: true, Rev: newRev, Generation: newGen}, nil
}

// ---------------------------------------------------------------------------
// Switch and rollback
// ---------------------------------------------------------------------------

// DefaultConversion is one planned legacy default to explicit workspace
// choice conversion.
type DefaultConversion struct {
	WorkspaceID string
	Step        string
	ProfileID   string
	HasHeader   bool
	ChoiceRev   int64
}

// DefaultConflict records a legacy default that cannot be converted.
type DefaultConflict struct {
	WorkspaceID string
	Step        string
	ProfileID   string
	Reason      string
}

// SwitchResult summarizes a switch attempt.
type SwitchResult struct {
	Switched          bool     `json:"switched"`
	AlreadyTenant     bool     `json:"already_tenant"`
	TenantsEnabled    int      `json:"tenants_enabled"`
	DefaultsConverted int      `json:"defaults_converted"`
	ModeRev           int64    `json:"mode_rev"`
	TenantIDs         []string `json:"tenant_ids"`
}

type switchTenantSnapshot struct {
	spec     ApprovedTenantSpec
	root     deploymentConfigRow
	profiles []modelapi.Profile
}

type switchPreflight struct {
	tenants      []ApprovedTenantSpec
	snapshots    map[string]switchTenantSnapshot
	conversions  map[string][]DefaultConversion
	legacyGen    int64
	policyDigest string
}

func rootMatchesApprovedSpec(root *deploymentConfigRow, profiles []modelapi.Profile, spec ApprovedTenantSpec, policyDigest string) bool {
	if root == nil || root.RotationPending || root.PolicyDigest == "" || root.PolicyDigest != policyDigest {
		return false
	}
	if root.BaseURL != spec.BaseURL || root.Environment != spec.Environment ||
		root.EgressPermit != spec.EgressPermit || root.Limits != spec.Limits ||
		!mapsEquivalent(root.DefaultProfiles, spec.DefaultProfiles) ||
		!strings.EqualFold(root.SecretVersion, spec.SecretVersion) ||
		!profilesEquivalent(profiles, spec.Profiles) {
		return false
	}
	storedProfiles := sortedProfiles(profiles)
	expected := modelapi.ConfigDigest(root.BaseURL, root.Environment, root.EgressPermit, root.Enabled,
		root.Limits, root.DefaultProfiles, storedProfiles, strings.ToLower(root.SecretVersion), policyDigest)
	return root.Digest != "" && root.Digest == expected
}

func switchSnapshotsEquivalent(a, b switchTenantSnapshot, c deploymentConfigRow, profiles []modelapi.Profile) bool {
	return a.root.BaseURL == b.root.BaseURL && a.root.Environment == b.root.Environment &&
		a.root.EgressPermit == b.root.EgressPermit && a.root.Enabled == b.root.Enabled &&
		a.root.Limits == b.root.Limits && mapsEquivalent(a.root.DefaultProfiles, b.root.DefaultProfiles) &&
		strings.EqualFold(a.root.SecretVersion, b.root.SecretVersion) &&
		a.root.Rev == b.root.Rev && a.root.Generation == b.root.Generation &&
		a.root.Digest == b.root.Digest && a.root.PolicyDigest == b.root.PolicyDigest &&
		a.root.RotationPending == b.root.RotationPending && a.root.ProviderUnavailable == b.root.ProviderUnavailable &&
		c.BaseURL == b.root.BaseURL && c.Environment == b.root.Environment &&
		c.EgressPermit == b.root.EgressPermit && c.Enabled == b.root.Enabled &&
		c.Limits == b.root.Limits && mapsEquivalent(c.DefaultProfiles, b.root.DefaultProfiles) &&
		strings.EqualFold(c.SecretVersion, b.root.SecretVersion) &&
		c.Rev == b.root.Rev && c.Generation == b.root.Generation &&
		c.Digest == b.root.Digest && c.PolicyDigest == b.root.PolicyDigest &&
		c.RotationPending == b.root.RotationPending && c.ProviderUnavailable == b.root.ProviderUnavailable &&
		profilesEquivalent(a.profiles, b.profiles) && profilesEquivalent(profiles, b.profiles)
}

// SwitchToTenantMode performs the controlled legacy to tenant deployment
// switch (ARC-MUL-430 3.4.5):
//  1. preflight validates every approved tenant (signed approval, policy,
//     templates, secret binding, admin approval, complete defaults, full
//     stored configuration snapshot) and plans legacy default conversion; any
//     conflict or unauthorized operator rejects with audit and zero mutation;
//  2. scheduling is paused durably in the primary mode marker;
//  3. the legacy deployment singleton is disabled (old generation revoked);
//  4. one atomic transaction re-locks every tenant root, re-validates the full
//     configuration, rotation state and revision/generation against the
//     preflight snapshot, promotes the generation sequence, enables the exact
//     approved snapshot under new generations, converts valid legacy defaults
//     to explicit choices and commits the tenant mode marker with egress open
//     and scheduling resumed.
func SwitchToTenantMode(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, list ApprovedList) (SwitchResult, error) {
	if !opts.authorized(DeploymentProofActionSwitch, ApprovedListProofDigest(list)) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonUnauthorized, nil)
		return SwitchResult{}, deploymentErr(DeploymentReasonUnauthorized)
	}
	if derr := opts.verifyApprovedListForExecution(list); derr != nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, derr.Reason, nil)
		return SwitchResult{}, derr
	}
	if !opts.Policy.Ready() || opts.Catalog == nil || len(list.Tenants) == 0 {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonPolicyUnavailable, nil)
		return SwitchResult{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	modeState, modeErr := modelapi.LoadDeploymentMode(ctx, db)
	if modeErr != nil || !modeState.Found {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonModeClosed, nil)
		return SwitchResult{}, deploymentErr(DeploymentReasonModeClosed)
	}
	if modeState.Mode == modelapi.DeploymentModeTenant {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, map[string]any{"already_tenant": true})
		return SwitchResult{AlreadyTenant: true, ModeRev: modeState.Rev}, nil
	}
	if !modeState.LegacyReadable() {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonModeClosed, nil)
		return SwitchResult{}, deploymentErr(DeploymentReasonModeClosed)
	}
	preflight, verr := planSwitch(ctx, db, opts, list)
	if verr != nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, verr.Reason, nil)
		return SwitchResult{}, verr
	}
	operatorID := opts.operatorUUID()
	approvalMeta := approvalAuditMeta(list)

	// Phase 1: pause scheduling durably so no new scheduling starts while the
	// old generation is drained and the marker flips.
	if err := pauseSchedulingForSwitch(ctx, db, operatorID); err != nil {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonModeClosed, nil)
		return SwitchResult{}, deploymentErr(DeploymentReasonModeClosed)
	}
	// Phase 2: revoke the old generation by disabling the legacy shared state
	// row (monotonic disable keeps its generation and increments rev).
	if err := disableLegacySharedState(ctx, db); err != nil {
		return SwitchResult{}, err
	}

	// Phase 3: atomic revalidation + enable + convert + marker update + resume.
	tx, err := db.Begin(ctx)
	if err != nil {
		return SwitchResult{}, errors.New("modelapi deployment: begin switch failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var mode string
	var modeRev int64
	var modeEgress, modePaused bool
	if err := tx.QueryRow(ctx, `
		SELECT mode, rev, egress_enabled, scheduling_paused
		FROM model_api_deployment_mode WHERE name='current' FOR UPDATE
	`).Scan(&mode, &modeRev, &modeEgress, &modePaused); err != nil {
		return SwitchResult{}, errors.New("modelapi deployment: lock deployment mode failed")
	}
	if mode == modelapi.DeploymentModeTenant {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, map[string]any{"already_tenant": true})
		return SwitchResult{AlreadyTenant: true, ModeRev: modeRev}, nil
	}
	if mode != modelapi.DeploymentModeLegacy {
		return SwitchResult{}, errors.New("modelapi deployment: invalid deployment mode")
	}
	if !modeEgress || !modePaused {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonModeClosed, mergeAuditMeta(map[string]any{"mode_mismatch": true}, approvalMeta))
		return SwitchResult{}, deploymentErr(DeploymentReasonModeClosed)
	}
	policyDigest := preflight.policyDigest
	validated := make([]switchTenantSnapshot, 0, len(preflight.tenants))
	for _, spec := range preflight.tenants {
		var tenantStatus string
		if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, spec.TenantID).Scan(&tenantStatus); err != nil || tenantStatus != authz.TenantActive {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonTenantInactive, nil)
			return SwitchResult{}, deploymentErr(DeploymentReasonTenantInactive)
		}
		var approvalRole, approvalStatus string
		if err := tx.QueryRow(ctx, `
			SELECT role, status FROM tenant_membership
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, spec.TenantID, spec.ApprovedBy).Scan(&approvalRole, &approvalStatus); err != nil ||
			approvalRole != authz.TenantRoleAdmin || approvalStatus != authz.MembershipActive {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonAdminApproval, nil)
			return SwitchResult{}, deploymentErr(DeploymentReasonAdminApproval)
		}
		root, profiles, err := loadDeploymentRootForUpdate(ctx, tx, spec.TenantID, true)
		if err != nil {
			return SwitchResult{}, err
		}
		snapshot, ok := preflight.snapshots[spec.TenantID]
		if !ok || root == nil || !rootMatchesApprovedSpec(root, profiles, spec, policyDigest) ||
			!switchSnapshotsEquivalent(snapshot, snapshot, *root, profiles) {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, mergeAuditMeta(map[string]any{"snapshot_mismatch": true}, approvalMeta))
			return SwitchResult{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		if root.Rev >= modelapi.MaxSafeInteger {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, nil)
			return SwitchResult{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		validated = append(validated, switchTenantSnapshot{spec: spec, root: *root, profiles: profiles})
	}
	if err := promoteGenerationSequence(ctx, tx, preflight.legacyGen); err != nil {
		return SwitchResult{}, err
	}
	tenantIDs := make([]string, 0, len(validated))
	totalDefaults := 0
	for _, entry := range validated {
		spec := entry.spec
		root := entry.root
		profiles := entry.profiles
		newRev := root.Rev + 1
		var newGen int64
		if err := tx.QueryRow(ctx, `SELECT nextval('tenant_model_generation_seq')`).Scan(&newGen); err != nil {
			return SwitchResult{}, errors.New("modelapi deployment: allocate generation failed")
		}
		storedProfiles := sortedProfiles(profiles)
		digest := modelapi.ConfigDigest(root.BaseURL, root.Environment, root.EgressPermit, true,
			root.Limits, root.DefaultProfiles, storedProfiles, strings.ToLower(root.SecretVersion), policyDigest)
		limitsJSON, _ := json.Marshal(root.Limits)
		defaultsJSON, _ := json.Marshal(root.DefaultProfiles)
		tag, err := tx.Exec(ctx, `
			UPDATE tenant_model_config SET
				base_url=$2, environment=$3, egress_permit=$4,
				limits=$5::jsonb, default_profiles=$6::jsonb, secret_version=$7::uuid,
				enabled=true, rev=$8, generation=$9, digest=$10, policy_digest=$11,
				updated_at=now(), updated_by=$12::uuid
			WHERE tenant_id=$1::uuid AND rev=$13 AND generation=$14
		`, spec.TenantID, root.BaseURL, root.Environment, root.EgressPermit,
			string(limitsJSON), string(defaultsJSON), strings.ToLower(root.SecretVersion),
			newRev, newGen, digest, policyDigest, operatorID, root.Rev, root.Generation)
		if err != nil {
			return SwitchResult{}, errors.New("modelapi deployment: enable approved config failed")
		}
		if tag.RowsAffected() != 1 {
			_ = tx.Rollback(ctx)
			opts.rejectAudit(ctx, db, spec.TenantID, DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, mergeAuditMeta(map[string]any{"snapshot_mismatch": true}, approvalMeta))
			return SwitchResult{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
			VALUES ($1::uuid, $2, $3, $4)
		`, spec.TenantID, modelapi.OutboxTenantScope, newRev, ModelAPIActionSwitchEnabled); err != nil {
			return SwitchResult{}, errors.New("modelapi deployment: insert switch outbox failed")
		}
		meta := mergeAuditMeta(map[string]any{
			"scope": "tenant", "target": DeploymentTargetTenantConfig,
			"before_version": root.Rev, "after_version": newRev,
			"changed_fields": []string{"enabled"}, "changed_count": 1,
		}, approvalMeta)
		if err := deploymentAudit(ctx, tx, spec.TenantID, DeploymentTargetTenantConfig, spec.TenantID, ModelAPIActionSwitchEnabled, audit.ResultSuccess, "", operatorID, meta); err != nil {
			return SwitchResult{}, errors.New("modelapi deployment: audit switch enable failed")
		}
		converted, cerr := applyLegacyDefaults(ctx, tx, spec.TenantID, operatorID, preflight.conversions[spec.TenantID])
		if cerr != nil {
			return SwitchResult{}, cerr
		}
		totalDefaults += converted
		tenantIDs = append(tenantIDs, spec.TenantID)
	}
	var newModeRev int64
	err = tx.QueryRow(ctx, `
		UPDATE model_api_deployment_mode SET
			mode='tenant', egress_enabled=true, scheduling_paused=false,
			rev=rev+1, switched_at=now(), switched_by=$1::uuid, updated_at=now(), updated_by=$1::uuid
		WHERE name='current' AND mode='legacy'
		RETURNING rev
	`, operatorID).Scan(&newModeRev)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionSwitchRejected, DeploymentReasonSwitchPrecondition, map[string]any{"already_tenant": true})
		return SwitchResult{AlreadyTenant: true, ModeRev: modeRev}, nil
	}
	if err != nil {
		return SwitchResult{}, errors.New("modelapi deployment: update deployment mode failed")
	}
	meta := mergeAuditMeta(map[string]any{
		"scope": "deployment", "target": DeploymentTargetMode,
		"before_version": modeRev, "after_version": newModeRev,
		"changed_fields": []string{"mode", "egress_enabled", "scheduling_paused"}, "changed_count": 3,
		"tenants": len(tenantIDs), "defaults_converted": totalDefaults, "legacy_generation": preflight.legacyGen,
	}, approvalMeta)
	if err := deploymentAudit(ctx, tx, "", DeploymentTargetMode, "", ModelAPIActionDeploymentSwitched, audit.ResultSuccess, "", operatorID, meta); err != nil {
		return SwitchResult{}, errors.New("modelapi deployment: audit switch failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return SwitchResult{}, errors.New("modelapi deployment: commit switch failed")
	}
	return SwitchResult{
		Switched: true, TenantsEnabled: len(tenantIDs), DefaultsConverted: totalDefaults,
		ModeRev: newModeRev, TenantIDs: tenantIDs,
	}, nil
}

func planSwitch(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, list ApprovedList) (switchPreflight, *DeploymentError) {
	plan := switchPreflight{
		tenants:     append([]ApprovedTenantSpec{}, list.Tenants...),
		snapshots:   map[string]switchTenantSnapshot{},
		conversions: map[string][]DefaultConversion{},
	}
	sort.Slice(plan.tenants, func(i, j int) bool { return plan.tenants[i].TenantID < plan.tenants[j].TenantID })
	policyDigest, derr := modelapi.CompilePolicyDigest(opts.Policy)
	if derr != nil {
		return switchPreflight{}, deploymentErr(DeploymentReasonPolicyUnavailable)
	}
	plan.policyDigest = policyDigest
	for _, spec := range plan.tenants {
		if err := validateApprovedSpec(opts, spec, true); err != nil {
			return switchPreflight{}, err
		}
		if !spec.EgressPermit {
			return switchPreflight{}, deploymentErr(DeploymentReasonInvalidConfig)
		}
		var tenantStatus string
		err := db.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid`, spec.TenantID).Scan(&tenantStatus)
		if errors.Is(err, pgx.ErrNoRows) {
			return switchPreflight{}, deploymentErr(DeploymentReasonTenantNotFound)
		}
		if err != nil {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		if tenantStatus != authz.TenantActive {
			return switchPreflight{}, deploymentErr(DeploymentReasonTenantInactive)
		}
		var approvalRole, approvalStatus string
		err = db.QueryRow(ctx, `
			SELECT role, status FROM tenant_membership
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, spec.TenantID, spec.ApprovedBy).Scan(&approvalRole, &approvalStatus)
		if errors.Is(err, pgx.ErrNoRows) || err != nil || approvalRole != authz.TenantRoleAdmin || approvalStatus != authz.MembershipActive {
			return switchPreflight{}, deploymentErr(DeploymentReasonAdminApproval)
		}
		root, profiles, err := loadDeploymentRootForUpdate(ctx, db, spec.TenantID, false)
		if err != nil || root == nil {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		if !rootMatchesApprovedSpec(root, profiles, spec, policyDigest) {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		if root.Rev < 1 || root.Generation < 1 {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		plan.snapshots[spec.TenantID] = switchTenantSnapshot{spec: spec, root: *root, profiles: profiles}
		tenantUUID, _ := uuid.Parse(spec.TenantID)
		secretUUID, _ := uuid.Parse(spec.SecretVersion)
		if opts.Catalog != nil {
			if _, berr := opts.Catalog.LookupBinding(tenantUUID, secretUUID, spec.BaseURL, spec.Environment, opts.now()); berr != nil {
				return switchPreflight{}, deploymentErr(DeploymentReasonCredentialRejected)
			}
			if perr := opts.Catalog.ProveReadable(tenantUUID, secretUUID); perr != nil {
				return switchPreflight{}, deploymentErr(DeploymentReasonCredentialRejected)
			}
		}
		// The approved config must resolve to a valid enabled configuration
		// for at least one whitelisted workspace, including every template
		// binding referenced by enabled profiles.
		var workspaces []string
		rows, err := db.Query(ctx, `SELECT id::text FROM workspace WHERE tenant_id=$1::uuid ORDER BY id`, spec.TenantID)
		if err != nil {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
			}
			workspaces = append(workspaces, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		rows.Close()
		permittedWorkspaces := 0
		for _, ws := range workspaces {
			if opts.Policy.AllowsWorkspace(ws) {
				permittedWorkspaces++
			}
		}
		if permittedWorkspaces == 0 {
			return switchPreflight{}, deploymentErr(DeploymentReasonSwitchPrecondition)
		}
		// Validate legacy defaults and plan their conversion to choices.
		for _, ws := range workspaces {
			wsCfg, ok, lerr := loadLegacyWorkspaceSplitConfig(ctx, db, spec.TenantID, ws)
			if lerr != nil {
				return switchPreflight{}, deploymentErr(DeploymentReasonDefaultConflict)
			}
			if !ok || len(wsCfg.DefaultProfiles) == 0 {
				continue
			}
			existingHeader, existingItems, ierr := loadWorkspaceChoiceItems(ctx, db, spec.TenantID, ws)
			if ierr != nil {
				return switchPreflight{}, deploymentErr(DeploymentReasonDefaultConflict)
			}
			for _, step := range sortedStringMapKeys(wsCfg.DefaultProfiles) {
				profileID := wsCfg.DefaultProfiles[step]
				if profileID == "" {
					continue
				}
				if !modelapi.IsSupportedStep(step) {
					return switchPreflight{}, deploymentErr(DeploymentReasonDefaultConflict)
				}
				var matched *modelapi.Profile
				for i := range profiles {
					if profiles[i].ID == profileID {
						matched = &profiles[i]
						break
					}
				}
				if matched == nil || !matched.Enabled || !profileStepsContain(matched.Steps, step) {
					// Legacy default must reference an enabled profile of the
					// same tenant that supports the step.
					return switchPreflight{}, deploymentErr(DeploymentReasonDefaultConflict)
				}
				if existingProfile, exists := existingItems[step]; exists {
					if existingProfile != profileID {
						return switchPreflight{}, deploymentErr(DeploymentReasonDefaultConflict)
					}
					continue
				}
				plan.conversions[spec.TenantID] = append(plan.conversions[spec.TenantID], DefaultConversion{
					WorkspaceID: ws, Step: step, ProfileID: profileID,
					HasHeader: existingHeader, ChoiceRev: 0,
				})
			}
		}
	}
	plan.legacyGen = loadLegacyGeneration(ctx, db)
	return plan, nil
}

func loadWorkspaceChoiceItems(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, tenantID, workspaceID string) (bool, map[string]string, error) {
	items := map[string]string{}
	var choiceRev int64
	err := q.QueryRow(ctx, `
		SELECT choice_rev FROM workspace_model_choice
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID).Scan(&choiceRev)
	hasHeader := true
	if errors.Is(err, pgx.ErrNoRows) {
		hasHeader = false
	} else if err != nil {
		return false, nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT step, profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
	`, tenantID, workspaceID)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var step, profileID string
		if err := rows.Scan(&step, &profileID); err != nil {
			return false, nil, err
		}
		items[step] = profileID
	}
	if err := rows.Err(); err != nil {
		return false, nil, err
	}
	return hasHeader, items, nil
}

func applyLegacyDefaults(ctx context.Context, tx pgx.Tx, tenantID, operatorID string, conversions []DefaultConversion) (int, error) {
	if len(conversions) == 0 {
		return 0, nil
	}
	byWorkspace := map[string][]DefaultConversion{}
	for _, c := range conversions {
		byWorkspace[c.WorkspaceID] = append(byWorkspace[c.WorkspaceID], c)
	}
	workspaces := make([]string, 0, len(byWorkspace))
	for ws := range byWorkspace {
		workspaces = append(workspaces, ws)
	}
	sort.Strings(workspaces)
	total := 0
	for _, ws := range workspaces {
		hasHeader, _, err := loadWorkspaceChoiceItems(ctx, tx, tenantID, ws)
		if err != nil {
			return 0, errors.New("modelapi deployment: reload workspace choices failed")
		}
		if hasHeader {
			if _, err := tx.Exec(ctx, `
				UPDATE workspace_model_choice
				SET choice_rev = choice_rev + 1, updated_at = now(), updated_by = $3::uuid
				WHERE tenant_id = $1::uuid AND workspace_id = $2::uuid
			`, tenantID, ws, operatorID); err != nil {
				return 0, errors.New("modelapi deployment: update workspace choice header failed")
			}
		} else {
			if _, err := tx.Exec(ctx, `
				INSERT INTO workspace_model_choice (tenant_id, workspace_id, choice_rev, updated_at, updated_by)
				VALUES ($1::uuid, $2::uuid, 1, now(), $3::uuid)
			`, tenantID, ws, operatorID); err != nil {
				return 0, errors.New("modelapi deployment: insert workspace choice header failed")
			}
		}
		var choiceRev int64
		if err := tx.QueryRow(ctx, `
			SELECT choice_rev FROM workspace_model_choice
			WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid
		`, tenantID, ws).Scan(&choiceRev); err != nil {
			return 0, errors.New("modelapi deployment: load workspace choice revision failed")
		}
		for _, c := range byWorkspace[ws] {
			if _, err := tx.Exec(ctx, `
				INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
				VALUES ($1::uuid, $2::uuid, $3, $4)
				ON CONFLICT (tenant_id, workspace_id, step) DO UPDATE SET profile_id = EXCLUDED.profile_id
			`, tenantID, ws, c.Step, c.ProfileID); err != nil {
				return 0, errors.New("modelapi deployment: convert legacy default failed")
			}
			total++
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO model_change_outbox (tenant_id, workspace_scope, rev, kind)
			VALUES ($1::uuid, $2, $3, $4)
		`, tenantID, ws, choiceRev, "workspace_model_choice.legacy_defaults_migrated"); err != nil {
			return 0, errors.New("modelapi deployment: insert choice migration outbox failed")
		}
	}
	return total, nil
}

func loadLegacyGeneration(ctx context.Context, db ModelAPIDeploymentDB) int64 {
	var exists bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('collab.split_llm_config') IS NOT NULL`).Scan(&exists); err != nil || !exists {
		return 0
	}
	var gen int64
	if err := db.QueryRow(ctx, `SELECT generation FROM collab.split_llm_config WHERE name='current'`).Scan(&gen); err != nil {
		return 0
	}
	if gen < 0 {
		return 0
	}
	return gen
}

func pauseSchedulingForSwitch(ctx context.Context, db ModelAPIDeploymentDB, operatorID string) error {
	tx, err := db.Begin(ctx)
	if err != nil {
		return errors.New("modelapi deployment: begin pause failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	tag, err := tx.Exec(ctx, `
		UPDATE model_api_deployment_mode SET
			scheduling_paused = true,
			rev = rev + 1,
			updated_at = now(),
			updated_by = $1::uuid
		WHERE name = 'current' AND mode = 'legacy' AND egress_enabled = true AND scheduling_paused = false
	`, operatorID)
	if err != nil {
		return errors.New("modelapi deployment: pause scheduling failed")
	}
	if tag.RowsAffected() != 1 {
		return errors.New("modelapi deployment: deployment mode is closed or already paused")
	}
	if err := tx.Commit(ctx); err != nil {
		return errors.New("modelapi deployment: commit pause failed")
	}
	return nil
}

func disableLegacySharedState(ctx context.Context, db ModelAPIDeploymentDB) error {
	var exists bool
	if err := db.QueryRow(ctx, `SELECT to_regclass('collab.split_llm_config') IS NOT NULL`).Scan(&exists); err != nil {
		return errors.New("modelapi deployment: check legacy shared state failed")
	}
	if !exists {
		return nil
	}
	_, err := db.Exec(ctx, `
		UPDATE collab.split_llm_config
		SET enabled = false, rev = rev + 1, updated_at = now()
		WHERE name = 'current'
	`)
	if err != nil {
		return errors.New("modelapi deployment: revoke legacy shared state failed")
	}
	return nil
}

func promoteGenerationSequence(ctx context.Context, tx pgx.Tx, legacyGeneration int64) error {
	var last int64
	var called bool
	if err := tx.QueryRow(ctx, `SELECT last_value, is_called FROM tenant_model_generation_seq`).Scan(&last, &called); err != nil {
		return errors.New("modelapi deployment: read generation sequence failed")
	}
	target := last
	if !called {
		target = 1
	}
	if legacyGeneration > target {
		target = legacyGeneration
	}
	if target < 1 {
		target = 1
	}
	if _, err := tx.Exec(ctx, `SELECT setval('tenant_model_generation_seq', $1, true)`, target); err != nil {
		return errors.New("modelapi deployment: promote generation sequence failed")
	}
	return nil
}

// RollbackCloseEgress is the first rollback phase: it closes tenant egress
// and keeps scheduling paused while preserving data and the tenant mode fence.
// It never reopens legacy mode. Because this phase commits first, an
// interruption after it leaves the deployment fail-closed.
func RollbackCloseEgress(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions) (int64, error) {
	if !opts.authorized(DeploymentProofActionRollbackCloseEgress, RollbackCloseEgressRequestDigest) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionRollbackRejected, DeploymentReasonUnauthorized, nil)
		return 0, deploymentErr(DeploymentReasonUnauthorized)
	}
	return rollbackCloseEgressCore(ctx, db, opts)
}

func rollbackCloseEgressCore(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions) (int64, error) {
	operatorID := opts.operatorUUID()
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, errors.New("modelapi deployment: begin rollback close failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var mode string
	var rev int64
	err = tx.QueryRow(ctx, `
		SELECT mode, rev FROM model_api_deployment_mode WHERE name='current' FOR UPDATE
	`).Scan(&mode, &rev)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && mode != modelapi.DeploymentModeTenant) {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionRollbackRejected, DeploymentReasonNotTenantMode, nil)
		return 0, deploymentErr(DeploymentReasonNotTenantMode)
	}
	if err != nil {
		return 0, errors.New("modelapi deployment: lock deployment mode failed")
	}
	var newRev int64
	if err := tx.QueryRow(ctx, `
		UPDATE model_api_deployment_mode SET
			egress_enabled = false, scheduling_paused = true,
			rev = rev + 1, updated_at = now(), updated_by = $1::uuid
		WHERE name='current'
		RETURNING rev
	`, operatorID).Scan(&newRev); err != nil {
		return 0, errors.New("modelapi deployment: close egress failed")
	}
	meta := map[string]any{
		"scope": "deployment", "target": DeploymentTargetMode,
		"before_version": rev, "after_version": newRev,
		"changed_fields": []string{"egress_enabled", "scheduling_paused"}, "changed_count": 2,
		"mode": modelapi.DeploymentModeTenant,
	}
	if err := deploymentAudit(ctx, tx, "", DeploymentTargetMode, "", ModelAPIActionEgressClosed, audit.ResultSuccess, "", operatorID, meta); err != nil {
		return 0, errors.New("modelapi deployment: audit egress close failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, errors.New("modelapi deployment: commit rollback close failed")
	}
	return newRev, nil
}

// RollbackRevokeJobs is the second rollback phase: queued external split jobs
// for the affected tenants are revoked (marked dead in the outbox) so they are
// never claimed, and the rollback is audited. The manual split path is
// untouched and remains available.
func RollbackRevokeJobs(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, tenantIDs []string) (int, error) {
	if !opts.authorized(DeploymentProofActionRollbackRevokeJobs, TenantIDsProofDigest(tenantIDs)) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionRollbackRejected, DeploymentReasonUnauthorized, nil)
		return 0, deploymentErr(DeploymentReasonUnauthorized)
	}
	return rollbackRevokeJobsCore(ctx, db, opts, tenantIDs)
}

func rollbackRevokeJobsCore(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, tenantIDs []string) (int, error) {
	operatorID := opts.operatorUUID()
	tx, err := db.Begin(ctx)
	if err != nil {
		return 0, errors.New("modelapi deployment: begin rollback revoke failed")
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	var mode string
	var rev int64
	err = tx.QueryRow(ctx, `
		SELECT mode, rev FROM model_api_deployment_mode WHERE name='current' FOR UPDATE
	`).Scan(&mode, &rev)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && mode != modelapi.DeploymentModeTenant) {
		_ = tx.Rollback(ctx)
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionRollbackRejected, DeploymentReasonNotTenantMode, nil)
		return 0, deploymentErr(DeploymentReasonNotTenantMode)
	}
	if err != nil {
		return 0, errors.New("modelapi deployment: lock deployment mode failed")
	}
	revoked := 0
	if len(tenantIDs) > 0 {
		tag, err := tx.Exec(ctx, `
			UPDATE collab.outbox
			SET status = 'dead', lease = NULL, updated_at = now(), updated_by = $2::uuid
			WHERE destination = $3
			  AND status IN ('pending', 'leased')
			  AND tenant_id = ANY($1::uuid[])
		`, tenantIDs, operatorID, SplitExternalGenerateOutboxDestination)
		if err != nil {
			return 0, errors.New("modelapi deployment: revoke external jobs failed")
		}
		revoked = int(tag.RowsAffected())
	}
	meta := map[string]any{
		"scope": "deployment", "target": DeploymentTargetMode,
		"before_version": rev, "after_version": rev,
		"changed_fields": []string{}, "changed_count": 0,
		"revoked_jobs": revoked, "tenants": len(tenantIDs),
		"mode": modelapi.DeploymentModeTenant,
	}
	if err := deploymentAudit(ctx, tx, "", DeploymentTargetMode, "", ModelAPIActionDeploymentRolled, audit.ResultSuccess, "", operatorID, meta); err != nil {
		return 0, errors.New("modelapi deployment: audit rollback failed")
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, errors.New("modelapi deployment: commit rollback revoke failed")
	}
	return revoked, nil
}

// RollbackDeployment runs both rollback phases in order: close egress first,
// then revoke queued jobs. Mode stays tenant as a permanent fence; data is
// retained; legacy mode is never reopened.
func RollbackDeployment(ctx context.Context, db ModelAPIDeploymentDB, opts ModelAPIDeploymentOptions, tenantIDs []string) (int, error) {
	if !opts.authorized(DeploymentProofActionRollback, TenantIDsProofDigest(tenantIDs)) {
		opts.rejectAudit(ctx, db, "", DeploymentTargetMode, "", ModelAPIActionRollbackRejected, DeploymentReasonUnauthorized, nil)
		return 0, deploymentErr(DeploymentReasonUnauthorized)
	}
	if _, err := rollbackCloseEgressCore(ctx, db, opts); err != nil {
		return 0, err
	}
	return rollbackRevokeJobsCore(ctx, db, opts, tenantIDs)
}
