package modelapi

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// Deployment-side policy for tenant model API mode (ARC-MUL-430 3.4.2). The
// deployment owns the environment binding, the egress permit and provider
// control attestations, the deployment-wide limit ceilings, the tenant and
// workspace whitelist and the read-only template catalog bound to tenant
// profile ids. Tenant configuration selects endpoint, profiles and limits but
// can never widen this policy.
const (
	// EnvModelAPIPolicyFile names a file containing the tenant model API
	// deployment policy JSON.
	EnvModelAPIPolicyFile = "MULTICA_MODEL_API_POLICY_FILE"
	// EnvModelAPIPolicyJSON carries the tenant model API deployment policy
	// inline. It is mutually exclusive with EnvModelAPIPolicyFile.
	EnvModelAPIPolicyJSON = "MULTICA_MODEL_API_POLICY"
)

// TemplateBinding binds one tenant profile id to an immutable, deployment
// published template version. The body is a read-only release artifact and is
// never accepted from tenant configuration or user input.
type TemplateBinding struct {
	ProfileID       string `json:"profile_id"`
	TemplateID      string `json:"template_id"`
	TemplateVersion int64  `json:"template_version"`
	Body            string `json:"body"`
}

// DeploymentPolicy is the validated deployment policy for tenant model API
// mode. It is immutable after DecodeDeploymentPolicy / Prepare so it can be
// shared by every per-tenant resolver call.
type DeploymentPolicy struct {
	Environment            string                    `json:"environment"`
	ProductionEgressPermit bool                      `json:"production_egress_permit"`
	ProviderControls       splitllm.ProviderControls `json:"provider_controls"`
	Limits                 splitllm.Limits           `json:"limits"`
	TenantWhitelist        []string                  `json:"tenant_whitelist"`
	WorkspaceWhitelist     []string                  `json:"workspace_whitelist"`
	Templates              []TemplateBinding         `json:"templates"`

	tenantSet    map[string]bool
	workspaceSet map[string]bool
	bindings     map[string]splitllm.Template
	ready        bool
}

// Ready reports whether the policy was decoded and validated. A zero or
// partially built policy is never ready and all tenant resolutions fail
// closed.
func (p DeploymentPolicy) Ready() bool { return p.ready }

// Digest returns the stable digest of this validated deployment policy: the
// environment binding, egress permit, provider controls, limit ceilings,
// sorted tenant/workspace whitelists and sorted read-only template bindings.
// A tenant configuration compiled against one policy digest is disabled when
// any of these inputs changes until it is recompiled, audited and published
// under a new generation (ARC-MUL-430 3.1, 3.4.2).
func (p DeploymentPolicy) Digest() string {
	if !p.ready {
		return ""
	}
	type templateDigest struct {
		ProfileID       string `json:"profile_id"`
		TemplateID      string `json:"template_id"`
		TemplateVersion int64  `json:"template_version"`
		BodyDigest      string `json:"body_digest"`
	}
	templates := make([]templateDigest, 0, len(p.bindings))
	for profileID, tpl := range p.bindings {
		templates = append(templates, templateDigest{
			ProfileID:       profileID,
			TemplateID:      tpl.ID,
			TemplateVersion: tpl.Version,
			BodyDigest:      tpl.Digest,
		})
	}
	sort.Slice(templates, func(i, j int) bool { return templates[i].ProfileID < templates[j].ProfileID })
	payload := struct {
		Environment            string                    `json:"environment"`
		ProductionEgressPermit bool                      `json:"production_egress_permit"`
		ProviderControls       splitllm.ProviderControls `json:"provider_controls"`
		Limits                 splitllm.Limits           `json:"limits"`
		TenantWhitelist        []string                  `json:"tenant_whitelist"`
		WorkspaceWhitelist     []string                  `json:"workspace_whitelist"`
		Templates              []templateDigest          `json:"templates"`
	}{
		Environment:            p.Environment,
		ProductionEgressPermit: p.ProductionEgressPermit,
		ProviderControls:       p.ProviderControls,
		Limits:                 p.Limits,
		TenantWhitelist:        p.TenantWhitelist,
		WorkspaceWhitelist:     p.WorkspaceWhitelist,
		Templates:              templates,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// AllowsTenant reports whether tenantID is in the deployment tenant whitelist.
func (p DeploymentPolicy) AllowsTenant(tenantID string) bool {
	if !p.ready {
		return false
	}
	return p.tenantSet[strings.ToLower(strings.TrimSpace(tenantID))]
}

// AllowsWorkspace reports whether workspaceID is in the deployment workspace
// whitelist.
func (p DeploymentPolicy) AllowsWorkspace(workspaceID string) bool {
	if !p.ready {
		return false
	}
	return p.workspaceSet[strings.ToLower(strings.TrimSpace(workspaceID))]
}

// TemplateFor returns the deployment template bound to one tenant profile id.
func (p DeploymentPolicy) TemplateFor(profileID string) (splitllm.Template, bool) {
	if !p.ready {
		return splitllm.Template{}, false
	}
	tpl, ok := p.bindings[profileID]
	return tpl, ok
}

// LoadDeploymentPolicyFromEnv loads the tenant model API deployment policy
// from the environment. Missing or malformed configuration is an error so
// callers fail closed.
func LoadDeploymentPolicyFromEnv() (DeploymentPolicy, error) {
	return LoadDeploymentPolicyFrom(os.Getenv, os.ReadFile)
}

// LoadDeploymentPolicyFrom loads the deployment policy using injected
// environment and file readers for tests.
func LoadDeploymentPolicyFrom(getenv func(string) string, readFile func(string) ([]byte, error)) (DeploymentPolicy, error) {
	if getenv == nil || readFile == nil {
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy readers are required")
	}
	inline := strings.TrimSpace(getenv(EnvModelAPIPolicyJSON))
	filePath := strings.TrimSpace(getenv(EnvModelAPIPolicyFile))
	if inline != "" && filePath != "" {
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy inline and file sources are mutually exclusive")
	}
	switch {
	case filePath != "":
		data, err := readFile(filePath)
		if err != nil {
			return DeploymentPolicy{}, errors.New("modelapi: deployment policy file is unavailable")
		}
		return DecodeDeploymentPolicy(data)
	case inline != "":
		return DecodeDeploymentPolicy([]byte(inline))
	default:
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy is not configured")
	}
}

// DecodeDeploymentPolicy strictly parses, normalizes and validates a
// deployment policy document.
func DecodeDeploymentPolicy(raw []byte) (DeploymentPolicy, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy is empty")
	}
	policy := DeploymentPolicy{}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&policy); err != nil {
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy is malformed")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return DeploymentPolicy{}, errors.New("modelapi: deployment policy has trailing content")
	}
	if err := policy.Prepare(); err != nil {
		return DeploymentPolicy{}, err
	}
	return policy, nil
}

// Prepare normalizes and validates the policy and builds its immutable lookup
// indexes. It must be called before a policy is shared by resolvers.
func (p *DeploymentPolicy) Prepare() error {
	if p == nil {
		return errors.New("modelapi: deployment policy is nil")
	}
	env := strings.TrimSpace(p.Environment)
	if env == "" || len(env) > 32 || env != p.Environment {
		return errors.New("modelapi: deployment policy environment must be 1 to 32 trimmed bytes")
	}
	for i := 0; i < len(env); i++ {
		if env[i] < 0x20 || env[i] == 0x7f {
			return errors.New("modelapi: deployment policy environment contains control characters")
		}
	}
	if p.Limits.MaxConcurrency <= 0 || p.Limits.MaxRequestsPerMinute <= 0 || p.Limits.MaxCostPerCallMicros <= 0 {
		return errors.New("modelapi: deployment policy limits must be positive")
	}
	tenants, err := normalizePolicyUUIDList(p.TenantWhitelist)
	if err != nil {
		return errors.New("modelapi: deployment policy tenant_whitelist is invalid")
	}
	if len(tenants) == 0 {
		return errors.New("modelapi: deployment policy tenant_whitelist is required")
	}
	workspaces, err := normalizePolicyUUIDList(p.WorkspaceWhitelist)
	if err != nil {
		return errors.New("modelapi: deployment policy workspace_whitelist is invalid")
	}
	if len(workspaces) == 0 {
		return errors.New("modelapi: deployment policy workspace_whitelist is required")
	}
	bindings := make(map[string]splitllm.Template, len(p.Templates))
	templates := make(map[string]splitllm.Template, len(p.Templates))
	for _, binding := range p.Templates {
		if !profileIDPattern.MatchString(binding.ProfileID) {
			return errors.New("modelapi: deployment policy template profile_id is invalid")
		}
		if _, exists := bindings[binding.ProfileID]; exists {
			return errors.New("modelapi: deployment policy contains a duplicate template profile_id")
		}
		if strings.TrimSpace(binding.TemplateID) == "" || len(binding.TemplateID) > 128 ||
			strings.TrimSpace(binding.TemplateID) != binding.TemplateID {
			return errors.New("modelapi: deployment policy template_id is invalid")
		}
		if binding.TemplateVersion < 1 {
			return errors.New("modelapi: deployment policy template_version is required")
		}
		if binding.Body == "" || len(binding.Body) > splitllm.MaxTemplateBytes {
			return errors.New("modelapi: deployment policy template body is required and bounded")
		}
		tpl := splitllm.Template{
			ID:      binding.TemplateID,
			Version: binding.TemplateVersion,
			Body:    binding.Body,
			Digest:  splitllm.TemplateBodyDigest(binding.Body),
		}
		tplKey := tpl.ID + "|" + strconv.FormatInt(tpl.Version, 10)
		if existing, ok := templates[tplKey]; ok && existing.Body != tpl.Body {
			return errors.New("modelapi: deployment policy declares conflicting bodies for one template version")
		}
		templates[tplKey] = tpl
		bindings[binding.ProfileID] = tpl
	}
	p.Environment = env
	p.TenantWhitelist = tenants
	p.WorkspaceWhitelist = workspaces
	p.tenantSet = make(map[string]bool, len(tenants))
	for _, id := range tenants {
		p.tenantSet[id] = true
	}
	p.workspaceSet = make(map[string]bool, len(workspaces))
	for _, id := range workspaces {
		p.workspaceSet[id] = true
	}
	p.bindings = bindings
	p.ready = true
	return nil
}

func normalizePolicyUUIDList(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		configID := strings.TrimSpace(raw)
		parsed, err := uuid.Parse(configID)
		if err != nil || parsed == uuid.Nil || parsed.String() != configID {
			return nil, errors.New("invalid id")
		}
		if seen[configID] {
			continue
		}
		seen[configID] = true
		out = append(out, configID)
	}
	sort.Strings(out)
	return out, nil
}
