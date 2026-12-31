// Package splitllm owns the deployment configuration, shared generation state
// and the in-process worker skeleton for the external split executor.
//
// It is intentionally independent from the local restricted-task runner and
// from the assist LLM configuration: separate switch, endpoint, secret
// reference, limits and audit path. Every failure mode is fail-closed.
package splitllm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/google/uuid"
)

const (
	// EnvConfigFile names a file containing the splitllm deployment JSON.
	EnvConfigFile = "MULTICA_SPLIT_LLM_CONFIG_FILE"
	// EnvConfigJSON carries the splitllm deployment JSON inline.
	EnvConfigJSON = "MULTICA_SPLIT_LLM_CONFIG"
	// MaxDigestLength matches collab.split_llm_config.digest char_length(128).
	MaxDigestLength = 128
	// MaxSecretBytes bounds a server-side resolved credential.
	MaxSecretBytes = 16 * 1024
	// MaxTemplateBytes bounds one read-only versioned template body.
	MaxTemplateBytes = 1 << 20
)

// Limits are the deployment-wide concurrency, request-rate and cost ceilings.
// Every value must be positive; zero or missing limits disable egress.
type Limits struct {
	MaxConcurrency       int   `json:"max_concurrency"`
	MaxRequestsPerMinute int   `json:"max_requests_per_minute"`
	MaxCostPerCallMicros int64 `json:"max_cost_per_call_micros"`
	// Per-tenant ceilings isolate tenants from one another: one tenant cannot
	// exhaust the deployment concurrency, request rate or spend budget.
	MaxConcurrencyPerTenant       int   `json:"max_concurrency_per_tenant"`
	MaxRequestsPerMinutePerTenant int   `json:"max_requests_per_minute_per_tenant"`
	MaxCostPerTenantMicros        int64 `json:"max_cost_per_tenant_micros"`
	// CostWindowMinutes bounds the rolling window for per-tenant spend. A
	// window elapses measured from the first settled call in that window.
	CostWindowMinutes int `json:"cost_window_minutes"`
}

// Template is a read-only versioned prompt template. The body stays on the
// server and is never included in options, queue payloads, logs or errors.
type Template struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
	Body    string `json:"body"`
	Digest  string `json:"digest,omitempty"`
}

// Profile is one selectable model profile. Steps are the split layer kinds the
// profile may draft (epic, story, issue). Profiles are never addressable via
// the browser except through the sanitized options projection.
type Profile struct {
	ID                   string   `json:"id"`
	Label                string   `json:"label"`
	Steps                []string `json:"steps"`
	Model                string   `json:"model"`
	TemplateID           string   `json:"template_id"`
	TemplateVersion      int64    `json:"template_version"`
	TemplateDigest       string   `json:"template_digest"`
	Enabled              bool     `json:"enabled"`
	MaxInputBytes        int64    `json:"max_input_bytes"`
	MaxOutputTokens      int      `json:"max_output_tokens"`
	MaxCostPerCallMicros int64    `json:"max_cost_per_call_micros,omitempty"`
	// Pricing is the explicit, deployment-admin supplied price basis for the
	// profile's model in micro-units of currency per million tokens. Missing
	// or non-positive pricing rejects the profile: an unknown cost is never
	// treated as zero.
	InputMicrosPerMillionTokens  int64 `json:"input_micros_per_million_tokens"`
	OutputMicrosPerMillionTokens int64 `json:"output_micros_per_million_tokens"`
}

// ProviderControls attests provider-side controls that must be enforced for
// the configured endpoint. All five capabilities must be disableable at the
// provider; an endpoint that cannot disable tools, browsing, code execution,
// persistent sessions or delegated answers is rejected at configuration
// validation so external egress never starts against it.
type ProviderControls struct {
	ToolsDisabled              bool `json:"tools_disabled"`
	BrowsingDisabled           bool `json:"browsing_disabled"`
	CodeExecutionDisabled      bool `json:"code_execution_disabled"`
	PersistentSessionsDisabled bool `json:"persistent_sessions_disabled"`
	DelegatedAnswersDisabled   bool `json:"delegated_answers_disabled"`
}

// AllDisabled reports whether every required provider control is attested.
func (p ProviderControls) AllDisabled() bool {
	return p.ToolsDisabled && p.BrowsingDisabled && p.CodeExecutionDisabled &&
		p.PersistentSessionsDisabled && p.DelegatedAnswersDisabled
}

// Config is the deployment-admin controlled splitllm configuration. Enabled
// defaults to false; every other field is validated when enabled.
type Config struct {
	Enabled                bool             `json:"enabled"`
	Environment            string           `json:"environment"`
	ProductionEgressPermit bool             `json:"production_egress_permit"`
	ProviderControls       ProviderControls `json:"provider_controls"`
	TenantWhitelist        []string         `json:"tenant_whitelist"`
	WorkspaceWhitelist     []string         `json:"workspace_whitelist"`
	BaseURL                string           `json:"base_url"`
	SecretRef              string           `json:"secret_ref"`
	Generation             int64            `json:"generation"`
	Limits                 Limits           `json:"limits"`
	Templates              []Template       `json:"templates"`
	Profiles               []Profile        `json:"profiles"`

	// secretFingerprint is the non-secret fingerprint of the credential resolved
	// for this generation when the configuration was loaded. It binds the
	// generation digest to one immutable credential version without retaining
	// or serializing the credential itself.
	secretFingerprint string
}

// TemplateBodyDigest computes the canonical digest of a template body.
func TemplateBodyDigest(body string) string {
	sum := sha256.Sum256([]byte(body))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// LoadFromEnv loads the deployment configuration from the environment. Missing
// configuration is a valid disabled configuration; malformed configuration is
// an error so callers fail closed and never fall back to an older value.
func LoadFromEnv() (Config, error) {
	return LoadFrom(os.Getenv, os.ReadFile)
}

// LoadFrom loads configuration using injected env/file readers for tests.
func LoadFrom(getenv func(string) string, readFile func(string) ([]byte, error)) (Config, error) {
	if getenv == nil || readFile == nil {
		return Config{}, errors.New("splitllm: configuration readers are required")
	}
	inline := strings.TrimSpace(getenv(EnvConfigJSON))
	filePath := strings.TrimSpace(getenv(EnvConfigFile))
	if inline != "" && filePath != "" {
		return Config{}, fmt.Errorf("splitllm: %s and %s are mutually exclusive", EnvConfigJSON, EnvConfigFile)
	}
	var raw []byte
	switch {
	case filePath != "":
		data, err := readFile(filePath)
		if err != nil {
			return Config{}, fmt.Errorf("splitllm: read config file: %w", err)
		}
		raw = data
	case inline != "":
		raw = []byte(inline)
	default:
		cfg := Config{}
		cfg.Normalize()
		return cfg, cfg.Validate()
	}
	cfg, err := DecodeConfig(raw)
	if err != nil {
		return Config{}, err
	}
	if cfg.Enabled {
		resolver := &EnvSecretResolver{Getenv: getenv, ReadFile: readFile}
		secret, resolveErr := resolver.ResolveSecret(context.Background(), cfg.SecretRef)
		if resolveErr != nil {
			return Config{}, resolveErr
		}
		cfg = cfg.BindSecretFingerprint(SecretFingerprint(secret))
	}
	return cfg, nil
}

// DecodeConfig strictly decodes, normalizes and validates a config document.
func DecodeConfig(raw []byte) (Config, error) {
	cfg := Config{}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("splitllm: decode config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return Config{}, errors.New("splitllm: unexpected trailing config content")
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// clone deep-copies slice fields so Normalize or Digest never mutates a
// configuration shared with another goroutine.
func (c Config) clone() Config {
	out := c
	if c.TenantWhitelist != nil {
		out.TenantWhitelist = append([]string(nil), c.TenantWhitelist...)
	}
	if c.WorkspaceWhitelist != nil {
		out.WorkspaceWhitelist = append([]string(nil), c.WorkspaceWhitelist...)
	}
	if c.Templates != nil {
		out.Templates = append([]Template(nil), c.Templates...)
	}
	if c.Profiles != nil {
		out.Profiles = make([]Profile, len(c.Profiles))
		for i, profile := range c.Profiles {
			if profile.Steps != nil {
				profile.Steps = append([]string(nil), profile.Steps...)
			}
			out.Profiles[i] = profile
		}
	}
	return out
}

// Normalize produces deterministic ordering for whitelists, templates and
// profiles so the canonical digest is independent of JSON ordering.
func (c *Config) Normalize() {
	if c.TenantWhitelist == nil {
		c.TenantWhitelist = []string{}
	}
	if c.WorkspaceWhitelist == nil {
		c.WorkspaceWhitelist = []string{}
	}
	c.TenantWhitelist = normalizeUniqueSorted(c.TenantWhitelist)
	c.WorkspaceWhitelist = normalizeUniqueSorted(c.WorkspaceWhitelist)
	if c.Templates == nil {
		c.Templates = []Template{}
	}
	for i := range c.Templates {
		c.Templates[i].ID = strings.TrimSpace(c.Templates[i].ID)
		if c.Templates[i].Digest == "" && c.Templates[i].Body != "" {
			c.Templates[i].Digest = TemplateBodyDigest(c.Templates[i].Body)
		}
	}
	sort.Slice(c.Templates, func(i, j int) bool {
		if c.Templates[i].ID != c.Templates[j].ID {
			return c.Templates[i].ID < c.Templates[j].ID
		}
		return c.Templates[i].Version < c.Templates[j].Version
	})
	if c.Profiles == nil {
		c.Profiles = []Profile{}
	}
	for i := range c.Profiles {
		c.Profiles[i].ID = strings.TrimSpace(c.Profiles[i].ID)
		c.Profiles[i].Label = strings.TrimSpace(c.Profiles[i].Label)
		c.Profiles[i].Model = strings.TrimSpace(c.Profiles[i].Model)
		c.Profiles[i].TemplateID = strings.TrimSpace(c.Profiles[i].TemplateID)
		if c.Profiles[i].Steps == nil {
			c.Profiles[i].Steps = []string{}
		}
		steps := make([]string, 0, len(c.Profiles[i].Steps))
		for _, step := range c.Profiles[i].Steps {
			steps = append(steps, strings.TrimSpace(step))
		}
		sort.Strings(steps)
		c.Profiles[i].Steps = steps
	}
	sort.Slice(c.Profiles, func(i, j int) bool { return c.Profiles[i].ID < c.Profiles[j].ID })
}

func normalizeUniqueSorted(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func validProfileID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '.' || r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

func validStep(step string) bool {
	switch step {
	case "epic", "story", "issue":
		return true
	default:
		return false
	}
}

func validUUIDString(value string) bool {
	parsed, err := uuid.Parse(value)
	return err == nil && parsed.String() == strings.ToLower(value)
}

// Validate fails closed on any malformed or unsafe configuration. A disabled
// configuration has no additional requirements; an enabled one must prove its
// permit, whitelist, endpoint, secret reference, limits, templates and profiles.
func (c Config) Validate() error {
	if !c.Enabled {
		if c.Generation < 0 {
			return errors.New("splitllm: generation must not be negative")
		}
		return nil
	}
	env := strings.TrimSpace(c.Environment)
	if env == "" || len(env) > 32 {
		return errors.New("splitllm: environment is required and must be at most 32 characters")
	}
	if !c.ProductionEgressPermit {
		return errors.New("splitllm: production_egress_permit is required to enable egress")
	}
	if !c.ProviderControls.AllDisabled() {
		return errors.New("splitllm: provider_controls must attest that tools, browsing, code execution, persistent sessions and delegated answers are disabled")
	}
	if len(c.TenantWhitelist) == 0 || len(c.WorkspaceWhitelist) == 0 {
		return errors.New("splitllm: tenant_whitelist and workspace_whitelist are required")
	}
	for _, id := range c.TenantWhitelist {
		if !validUUIDString(id) {
			return errors.New("splitllm: tenant_whitelist contains an invalid id")
		}
	}
	for _, id := range c.WorkspaceWhitelist {
		if !validUUIDString(id) {
			return errors.New("splitllm: workspace_whitelist contains an invalid id")
		}
	}
	if err := validateBaseURL(c.BaseURL); err != nil {
		return err
	}
	if err := validateSecretRef(c.SecretRef); err != nil {
		return err
	}
	if c.Generation < 1 {
		return errors.New("splitllm: generation must be at least 1 when enabled")
	}
	if c.Limits.MaxConcurrency <= 0 || c.Limits.MaxRequestsPerMinute <= 0 || c.Limits.MaxCostPerCallMicros <= 0 {
		return errors.New("splitllm: concurrency, request rate and cost limits must be positive")
	}
	if c.Limits.MaxConcurrencyPerTenant <= 0 || c.Limits.MaxRequestsPerMinutePerTenant <= 0 ||
		c.Limits.MaxCostPerTenantMicros <= 0 || c.Limits.CostWindowMinutes <= 0 {
		return errors.New("splitllm: per-tenant concurrency, request rate and cost limits must be positive")
	}
	if c.Limits.MaxConcurrencyPerTenant > c.Limits.MaxConcurrency || c.Limits.MaxRequestsPerMinutePerTenant > c.Limits.MaxRequestsPerMinute {
		return errors.New("splitllm: per-tenant concurrency and request rate limits must not exceed the global limits")
	}
	if len(c.Templates) == 0 {
		return errors.New("splitllm: at least one read-only template is required")
	}
	templates := map[string]Template{}
	for _, tpl := range c.Templates {
		if tpl.ID == "" || len(tpl.ID) > 128 || tpl.Version < 1 {
			return errors.New("splitllm: template id and fixed version are required")
		}
		if tpl.Body == "" || len(tpl.Body) > MaxTemplateBytes {
			return errors.New("splitllm: template body is required and bounded")
		}
		computed := TemplateBodyDigest(tpl.Body)
		if tpl.Digest != computed {
			return errors.New("splitllm: template digest does not match the template body")
		}
		key := fmt.Sprintf("%s\x00%d", tpl.ID, tpl.Version)
		if _, exists := templates[key]; exists {
			return errors.New("splitllm: duplicate template id and version")
		}
		templates[key] = tpl
	}
	if len(c.Profiles) == 0 {
		return errors.New("splitllm: at least one profile is required when enabled")
	}
	seenProfiles := map[string]bool{}
	for _, p := range c.Profiles {
		if !validProfileID(p.ID) {
			return errors.New("splitllm: invalid profile id")
		}
		if seenProfiles[p.ID] {
			return errors.New("splitllm: duplicate profile id")
		}
		seenProfiles[p.ID] = true
		if p.Label == "" || len(p.Label) > 128 {
			return errors.New("splitllm: profile label is required and bounded")
		}
		if len(p.Steps) == 0 {
			return errors.New("splitllm: profile steps are required")
		}
		seenSteps := map[string]bool{}
		for _, step := range p.Steps {
			if !validStep(step) {
				return errors.New("splitllm: profile steps must be epic, story or issue")
			}
			if seenSteps[step] {
				return errors.New("splitllm: duplicate profile step")
			}
			seenSteps[step] = true
		}
		if p.Model == "" || len(p.Model) > 128 {
			return errors.New("splitllm: profile model is required and bounded")
		}
		if p.TemplateVersion < 1 {
			return errors.New("splitllm: profile template_version is required")
		}
		key := fmt.Sprintf("%s\x00%d", p.TemplateID, p.TemplateVersion)
		tpl, ok := templates[key]
		if !ok {
			return errors.New("splitllm: profile references an unknown template version")
		}
		if p.TemplateDigest == "" || len(p.TemplateDigest) > MaxDigestLength || p.TemplateDigest != tpl.Digest {
			return errors.New("splitllm: profile template_digest does not match the fixed template")
		}
		if p.MaxInputBytes <= 0 || p.MaxOutputTokens <= 0 {
			return errors.New("splitllm: profile input and output limits must be positive")
		}
		if p.MaxCostPerCallMicros < 0 || (p.MaxCostPerCallMicros > 0 && p.MaxCostPerCallMicros > c.Limits.MaxCostPerCallMicros) {
			return errors.New("splitllm: profile cost limit must be between 0 and limits.max_cost_per_call_micros")
		}
		if p.InputMicrosPerMillionTokens <= 0 || p.OutputMicrosPerMillionTokens <= 0 {
			return errors.New("splitllm: profile token pricing must be positive")
		}
	}
	return nil
}

func validateBaseURL(raw string) error {
	_, err := NewEgressPolicy(raw)
	return err
}

func validateSecretRef(ref string) error {
	if ref == "" || len(ref) > 256 {
		return errors.New("splitllm: secret_ref is required and bounded")
	}
	switch {
	case strings.HasPrefix(ref, "env:"):
		name := strings.TrimPrefix(ref, "env:")
		if name == "" {
			return errors.New("splitllm: env secret_ref requires a variable name")
		}
		for _, r := range name {
			if !(r >= 'A' && r <= 'Z') && !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' {
				return errors.New("splitllm: env secret_ref variable name is invalid")
			}
		}
	case strings.HasPrefix(ref, "file:"):
		path := strings.TrimPrefix(ref, "file:")
		if path == "" || !strings.HasPrefix(path, "/") {
			return errors.New("splitllm: file secret_ref requires an absolute path")
		}
	default:
		return errors.New("splitllm: secret_ref must use env: or file:")
	}
	return nil
}

// Allows reports whether the deployment configuration explicitly permits the
// tenant and workspace. Missing configuration never allows egress.
func (c Config) Allows(tenantID, workspaceID string) bool {
	if !c.Enabled {
		return false
	}
	return containsString(c.TenantWhitelist, strings.ToLower(strings.TrimSpace(tenantID))) &&
		containsString(c.WorkspaceWhitelist, strings.ToLower(strings.TrimSpace(workspaceID)))
}

func containsString(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// SecretFingerprint returns the non-secret fingerprint of a resolved
// credential. Including it in Config.Digest binds the shared generation digest
// to one immutable credential version without ever exposing the credential.
func SecretFingerprint(secret string) string {
	sum := sha256.Sum256([]byte("splitllm-secret-v1\x00" + secret))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// SecretFingerprint returns the non-secret credential fingerprint bound to
// this configuration generation, if the configuration was loaded with its
// credential resolved.
func (c Config) SecretFingerprint() string { return c.secretFingerprint }

// BindSecretFingerprint returns a copy of the configuration bound to the given
// non-secret credential fingerprint.
func (c Config) BindSecretFingerprint(fingerprint string) Config {
	c.secretFingerprint = fingerprint
	return c
}

// Digest returns the non-secret canonical configuration digest stored in the
// shared state row. It covers the secret reference and the non-secret
// fingerprint of the resolved credential version (never the credential
// itself), templates (including computed body digests), model profiles, limits
// and the generation so secret, template or model rotation changes the digest.
func (c Config) Digest() string {
	normalized := c.clone()
	type canonical struct {
		Enabled                bool             `json:"enabled"`
		Environment            string           `json:"environment"`
		ProductionEgressPermit bool             `json:"production_egress_permit"`
		ProviderControls       ProviderControls `json:"provider_controls"`
		TenantWhitelist        []string         `json:"tenant_whitelist"`
		WorkspaceWhitelist     []string         `json:"workspace_whitelist"`
		BaseURL                string           `json:"base_url"`
		SecretRef              string           `json:"secret_ref"`
		SecretFingerprint      string           `json:"secret_fingerprint,omitempty"`
		Generation             int64            `json:"generation"`
		Limits                 Limits           `json:"limits"`
		Templates              []Template       `json:"templates"`
		Profiles               []Profile        `json:"profiles"`
	}
	normalized.Normalize()
	payload, _ := json.Marshal(canonical{
		Enabled:                normalized.Enabled,
		Environment:            normalized.Environment,
		ProductionEgressPermit: normalized.ProductionEgressPermit,
		ProviderControls:       normalized.ProviderControls,
		TenantWhitelist:        normalized.TenantWhitelist,
		WorkspaceWhitelist:     normalized.WorkspaceWhitelist,
		BaseURL:                normalized.BaseURL,
		SecretRef:              normalized.SecretRef,
		SecretFingerprint:      normalized.secretFingerprint,
		Generation:             normalized.Generation,
		Limits:                 normalized.Limits,
		Templates:              normalized.Templates,
		Profiles:               normalized.Profiles,
	})
	sum := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Profile resolves one profile and its fixed template. Disabled profiles and
// profiles referencing a missing or mismatched template are not returned.
func (c Config) Profile(id string) (Profile, Template, bool) {
	for _, p := range c.Profiles {
		if p.ID != id {
			continue
		}
		tpl, ok := c.template(p.TemplateID, p.TemplateVersion)
		if !ok || !p.Enabled || p.TemplateDigest != tpl.Digest || tpl.Digest != TemplateBodyDigest(tpl.Body) {
			return Profile{}, Template{}, false
		}
		copied := p
		copied.Steps = append([]string{}, p.Steps...)
		return copied, tpl, true
	}
	return Profile{}, Template{}, false
}

func (c Config) template(id string, version int64) (Template, bool) {
	for _, tpl := range c.Templates {
		if tpl.ID == id && tpl.Version == version {
			return tpl, true
		}
	}
	return Template{}, false
}

// ProfileSupportsStep reports whether a profile is enabled and covers step.
func ProfileSupportsStep(p Profile, step string) bool {
	if !p.Enabled {
		return false
	}
	for _, s := range p.Steps {
		if s == step {
			return true
		}
	}
	return false
}

// SecretResolver resolves a server-side secret reference. Implementations must
// never log the value or return it in an error message.
type SecretResolver interface {
	ResolveSecret(ctx context.Context, ref string) (string, error)
}

// EnvSecretResolver resolves env: and file: references on the server only.
type EnvSecretResolver struct {
	Getenv   func(string) string
	ReadFile func(string) ([]byte, error)
}

// NewEnvSecretResolver builds the default OS-backed resolver.
func NewEnvSecretResolver() *EnvSecretResolver {
	return &EnvSecretResolver{Getenv: os.Getenv, ReadFile: os.ReadFile}
}

// ResolveSecret resolves ref and enforces a non-empty bounded credential.
func (r *EnvSecretResolver) ResolveSecret(_ context.Context, ref string) (string, error) {
	if err := validateSecretRef(ref); err != nil {
		return "", err
	}
	getenv, readFile := r.Getenv, r.ReadFile
	if getenv == nil {
		getenv = os.Getenv
	}
	if readFile == nil {
		readFile = os.ReadFile
	}
	var value string
	switch {
	case strings.HasPrefix(ref, "env:"):
		value = getenv(strings.TrimPrefix(ref, "env:"))
	case strings.HasPrefix(ref, "file:"):
		data, err := readFile(strings.TrimPrefix(ref, "file:"))
		if err != nil {
			return "", errors.New("splitllm: secret file is unavailable")
		}
		if len(data) > MaxSecretBytes {
			return "", errors.New("splitllm: secret file exceeds the size limit")
		}
		value = strings.TrimRight(string(data), "\r\n")
	}
	if strings.TrimSpace(value) == "" {
		return "", errors.New("splitllm: secret is unavailable")
	}
	if len(value) > MaxSecretBytes {
		return "", errors.New("splitllm: secret exceeds the size limit")
	}
	return value, nil
}
