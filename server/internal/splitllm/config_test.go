package splitllm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testTenant    = "11111111-1111-4111-8111-111111111111"
	testWorkspace = "22222222-2222-4222-8222-222222222222"
)

func validConfig() Config {
	cfg := Config{
		Enabled:                true,
		Environment:            "test",
		ProductionEgressPermit: true,
		ProviderControls: ProviderControls{
			ToolsDisabled:              true,
			BrowsingDisabled:           true,
			CodeExecutionDisabled:      true,
			PersistentSessionsDisabled: true,
			DelegatedAnswersDisabled:   true,
		},
		TenantWhitelist:    []string{testTenant},
		WorkspaceWhitelist: []string{testWorkspace},
		BaseURL:            "https://api.example.com/v1",
		SecretRef:          "env:SPLIT_LLM_API_KEY",
		Generation:         3,
		Limits: Limits{
			MaxConcurrency:                2,
			MaxRequestsPerMinute:          60,
			MaxCostPerCallMicros:          5000,
			MaxConcurrencyPerTenant:       1,
			MaxRequestsPerMinutePerTenant: 60,
			MaxCostPerTenantMicros:        1_000_000,
			CostWindowMinutes:             1,
		},
		Templates: []Template{
			{ID: "tpl-epic", Version: 2, Body: "epic prompt v2"},
			{ID: "tpl-story", Version: 1, Body: "story prompt v1"},
		},
		Profiles: []Profile{
			{ID: "p1", Label: "Primary", Steps: []string{"epic", "story"}, Model: "model-a", TemplateID: "tpl-epic", TemplateVersion: 2, TemplateDigest: TemplateBodyDigest("epic prompt v2"), Enabled: true, MaxInputBytes: 4096, MaxOutputTokens: 1024, InputMicrosPerMillionTokens: 1000, OutputMicrosPerMillionTokens: 1000},
			{ID: "p2", Label: "Secondary", Steps: []string{"story"}, Model: "model-b", TemplateID: "tpl-story", TemplateVersion: 1, TemplateDigest: TemplateBodyDigest("story prompt v1"), Enabled: true, MaxInputBytes: 2048, MaxOutputTokens: 512, MaxCostPerCallMicros: 1000, InputMicrosPerMillionTokens: 2000, OutputMicrosPerMillionTokens: 1000},
		},
	}
	return cfg
}

func TestConfigDefaultsDisabled(t *testing.T) {
	cfg, err := LoadFrom(func(string) string { return "" }, func(string) ([]byte, error) {
		t.Fatal("file reader must not run without env config")
		return nil, nil
	})
	if err != nil {
		t.Fatalf("missing config error = %v", err)
	}
	if cfg.Enabled {
		t.Fatalf("default enabled = true, want false")
	}
	if cfg.Allows(testTenant, testWorkspace) {
		t.Fatalf("disabled config must not allow egress")
	}
	if cfg.Generation != 0 {
		t.Fatalf("default generation = %d", cfg.Generation)
	}
}

func TestConfigLoadEnvInlineAndFile(t *testing.T) {
	raw := `{"enabled":false}`
	cfg, err := LoadFrom(func(key string) string {
		if key == EnvConfigJSON {
			return raw
		}
		return ""
	}, func(string) ([]byte, error) { return nil, nil })
	if err != nil || cfg.Enabled {
		t.Fatalf("inline disabled load = %+v, %v", cfg, err)
	}
	cfg2, err := LoadFrom(func(key string) string {
		if key == EnvConfigFile {
			return "/etc/split.json"
		}
		return ""
	}, func(path string) ([]byte, error) {
		if path != "/etc/split.json" {
			t.Fatalf("read file path = %q", path)
		}
		return []byte(raw), nil
	})
	if err != nil || cfg2.Enabled {
		t.Fatalf("file disabled load = %+v, %v", cfg2, err)
	}
	if _, err := LoadFrom(func(key string) string { return "x" }, func(string) ([]byte, error) { return []byte(raw), nil }); err == nil {
		t.Fatalf("both env vars set must fail")
	}
	if _, err := LoadFrom(func(key string) string {
		if key == EnvConfigJSON {
			return `{"enabled":false,"unknown":1}`
		}
		return ""
	}, func(string) ([]byte, error) { return nil, nil }); err == nil {
		t.Fatalf("unknown field must fail")
	}
	if _, err := LoadFrom(func(key string) string {
		if key == EnvConfigJSON {
			return `{"enabled":false} {}`
		}
		return ""
	}, func(string) ([]byte, error) { return nil, nil }); err == nil {
		t.Fatalf("trailing content must fail")
	}
}

func TestConfigProviderControlsJSONRequiredWhenEnabled(t *testing.T) {
	cfg := validConfig()
	cfg.Normalize()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal valid config: %v", err)
	}
	decoded, err := DecodeConfig(raw)
	if err != nil {
		t.Fatalf("decode valid config: %v", err)
	}
	if !decoded.ProviderControls.AllDisabled() {
		t.Fatalf("decoded provider controls = %+v, want all disabled", decoded.ProviderControls)
	}
	// An enabled config without the provider_controls attestation is refused.
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatalf("unmarshal generic: %v", err)
	}
	delete(generic, "provider_controls")
	missing, err := json.Marshal(generic)
	if err != nil {
		t.Fatalf("marshal missing controls: %v", err)
	}
	if _, err := DecodeConfig(missing); err == nil || !strings.Contains(err.Error(), "provider_controls") {
		t.Fatalf("enabled config without provider_controls error = %v", err)
	}
	// Partial attestation is refused as well.
	partial := validConfig()
	partial.Normalize()
	partial.ProviderControls.DelegatedAnswersDisabled = false
	if err := partial.Validate(); err == nil || !strings.Contains(err.Error(), "provider_controls") {
		t.Fatalf("partial provider_controls error = %v", err)
	}
	// A disabled configuration needs no attestation and permits no egress.
	disabled := Config{Enabled: false}
	disabled.Normalize()
	if err := disabled.Validate(); err != nil {
		t.Fatalf("disabled config rejected: %v", err)
	}
}

func TestConfigValidationMatrix(t *testing.T) {
	base := validConfig()
	base.Normalize()
	if err := base.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"missing permit", func(c *Config) { c.ProductionEgressPermit = false }, "permit"},
		{"missing environment", func(c *Config) { c.Environment = "" }, "environment"},
		{"provider tools not disabled", func(c *Config) { c.ProviderControls.ToolsDisabled = false }, "provider_controls"},
		{"provider browsing not disabled", func(c *Config) { c.ProviderControls.BrowsingDisabled = false }, "provider_controls"},
		{"provider code execution not disabled", func(c *Config) { c.ProviderControls.CodeExecutionDisabled = false }, "provider_controls"},
		{"provider persistent sessions not disabled", func(c *Config) { c.ProviderControls.PersistentSessionsDisabled = false }, "provider_controls"},
		{"provider delegated answers not disabled", func(c *Config) { c.ProviderControls.DelegatedAnswersDisabled = false }, "provider_controls"},
		{"provider controls omitted", func(c *Config) { c.ProviderControls = ProviderControls{} }, "provider_controls"},
		{"missing tenant whitelist", func(c *Config) { c.TenantWhitelist = nil }, "whitelist"},
		{"invalid workspace whitelist", func(c *Config) { c.WorkspaceWhitelist = []string{"not-a-uuid"} }, "whitelist"},
		{"http base url", func(c *Config) { c.BaseURL = "http://api.example.com/v1" }, "https"},
		{"localhost base url", func(c *Config) { c.BaseURL = "https://localhost/v1" }, "localhost"},
		{"private ip base url", func(c *Config) { c.BaseURL = "https://10.0.0.5/v1" }, "private"},
		{"link local metadata", func(c *Config) { c.BaseURL = "https://169.254.169.254/latest" }, "private"},
		{"base url query", func(c *Config) { c.BaseURL = "https://api.example.com/v1?x=1" }, "query"},
		{"empty secret ref", func(c *Config) { c.SecretRef = "" }, "secret_ref"},
		{"bare secret ref", func(c *Config) { c.SecretRef = "sk-raw" }, "secret_ref"},
		{"relative file secret", func(c *Config) { c.SecretRef = "file:key.txt" }, "absolute"},
		{"missing generation", func(c *Config) { c.Generation = 0 }, "generation"},
		{"zero limits", func(c *Config) { c.Limits.MaxConcurrency = 0 }, "limits"},
		{"missing rate limit", func(c *Config) { c.Limits.MaxRequestsPerMinute = 0 }, "limits"},
		{"missing cost limit", func(c *Config) { c.Limits.MaxCostPerCallMicros = 0 }, "limits"},
		{"missing tenant concurrency", func(c *Config) { c.Limits.MaxConcurrencyPerTenant = 0 }, "per-tenant"},
		{"missing tenant rate", func(c *Config) { c.Limits.MaxRequestsPerMinutePerTenant = 0 }, "per-tenant"},
		{"missing tenant cost", func(c *Config) { c.Limits.MaxCostPerTenantMicros = 0 }, "per-tenant"},
		{"missing cost window", func(c *Config) { c.Limits.CostWindowMinutes = 0 }, "per-tenant"},
		{"tenant concurrency over global", func(c *Config) { c.Limits.MaxConcurrencyPerTenant = 3 }, "per-tenant"},
		{"tenant rate over global", func(c *Config) { c.Limits.MaxRequestsPerMinutePerTenant = 61 }, "per-tenant"},
		{"profile missing input pricing", func(c *Config) { c.Profiles[0].InputMicrosPerMillionTokens = 0 }, "pricing"},
		{"profile missing output pricing", func(c *Config) { c.Profiles[0].OutputMicrosPerMillionTokens = 0 }, "pricing"},
		{"profile negative pricing", func(c *Config) { c.Profiles[0].InputMicrosPerMillionTokens = -1 }, "pricing"},
		{"no templates", func(c *Config) { c.Templates = nil }, "template"},
		{"template digest mismatch", func(c *Config) { c.Templates[0].Digest = "sha256:bad" }, "digest"},
		{"duplicate template version", func(c *Config) { c.Templates = append(c.Templates, c.Templates[0]) }, "template"},
		{"profile digest mismatch", func(c *Config) { c.Profiles[0].TemplateDigest = TemplateBodyDigest("tampered") }, "digest"},
		{"profile missing template", func(c *Config) { c.Profiles[0].TemplateID = "missing" }, "template"},
		{"profile invalid step", func(c *Config) { c.Profiles[0].Steps = []string{"sub_issue"} }, "step"},
		{"profile duplicate step", func(c *Config) { c.Profiles[0].Steps = []string{"epic", "epic"} }, "step"},
		{"profile missing model", func(c *Config) { c.Profiles[0].Model = "" }, "model"},
		{"profile zero input", func(c *Config) { c.Profiles[0].MaxInputBytes = 0 }, "limits"},
		{"profile zero output", func(c *Config) { c.Profiles[0].MaxOutputTokens = 0 }, "limits"},
		{"profile cost over global", func(c *Config) { c.Profiles[0].MaxCostPerCallMicros = 6000 }, "cost"},
		{"duplicate profile id", func(c *Config) { c.Profiles = append(c.Profiles, c.Profiles[0]) }, "profile"},
		{"profile invalid id", func(c *Config) { c.Profiles[0].ID = "bad id" }, "profile"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validConfig()
			tc.mutate(&cfg)
			cfg.Normalize()
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("expected validation error containing %q", tc.want)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.want)
			}
		})
	}
	// Disabled profile stays in config and is not selectable.
	cfg := validConfig()
	cfg.Profiles[0].Enabled = false
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled profile config rejected: %v", err)
	}
	if _, _, ok := cfg.Profile("p1"); ok {
		t.Fatalf("disabled profile must not resolve")
	}
}

func TestConfigProfileAndDigestRotation(t *testing.T) {
	cfg := validConfig()
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	profile, tpl, ok := cfg.Profile("p1")
	if !ok || profile.Model != "model-a" || tpl.Body != "epic prompt v2" || tpl.Digest != TemplateBodyDigest("epic prompt v2") {
		t.Fatalf("profile resolve = %+v, %+v, %v", profile, tpl, ok)
	}
	d1 := cfg.Digest()
	if !strings.HasPrefix(d1, "sha256:") || len(d1) != len("sha256:")+64 {
		t.Fatalf("digest shape = %q", d1)
	}
	cfg2 := validConfig()
	cfg2.Normalize()
	if cfg2.Digest() != d1 {
		t.Fatalf("digest must be stable under normalization/order")
	}
	rotations := []struct {
		name string
		mut  func(*Config)
	}{
		{"generation", func(c *Config) { c.Generation = 4 }},
		{"secret ref", func(c *Config) { c.SecretRef = "env:OTHER_SPLIT_KEY" }},
		{"base url", func(c *Config) { c.BaseURL = "https://api2.example.com/v1" }},
		{"template body", func(c *Config) {
			c.Templates[0].Body = "epic prompt v3"
			c.Templates[0].Digest = TemplateBodyDigest("epic prompt v3")
			for i := range c.Profiles {
				if c.Profiles[i].TemplateID == "tpl-epic" {
					c.Profiles[i].TemplateDigest = TemplateBodyDigest("epic prompt v3")
				}
			}
		}},
		{"model", func(c *Config) { c.Profiles[0].Model = "model-c" }},
		{"pricing", func(c *Config) { c.Profiles[0].InputMicrosPerMillionTokens = 1500 }},
		{"tenant limits", func(c *Config) { c.Limits.MaxCostPerTenantMicros = 2_000_000 }},
		{"limits", func(c *Config) { c.Limits.MaxRequestsPerMinute = 30 }},
		{"whitelist", func(c *Config) {
			c.WorkspaceWhitelist = append(c.WorkspaceWhitelist, "33333333-3333-4333-8333-333333333333")
		}},
		{"provider controls", func(c *Config) { c.ProviderControls.BrowsingDisabled = false }},
		{"enabled", func(c *Config) { c.Enabled = false }},
	}
	for _, rot := range rotations {
		t.Run(rot.name, func(t *testing.T) {
			c := validConfig()
			rot.mut(&c)
			c.Normalize()
			if c.Digest() == d1 {
				t.Fatalf("digest unchanged after %s rotation", rot.name)
			}
		})
	}
}

func TestConfigAllowsRequiresExactWhitelist(t *testing.T) {
	cfg := validConfig()
	cfg.Normalize()
	if !cfg.Allows(strings.ToUpper(testTenant), testWorkspace) {
		t.Fatalf("uppercase uuid should match normalized whitelist")
	}
	if cfg.Allows("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa", testWorkspace) {
		t.Fatalf("non-whitelisted tenant must not be allowed")
	}
	if cfg.Allows(testTenant, "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb") {
		t.Fatalf("non-whitelisted workspace must not be allowed")
	}
	disabled := cfg
	disabled.Enabled = false
	if disabled.Allows(testTenant, testWorkspace) {
		t.Fatalf("disabled config must not allow")
	}
}

func TestSecretResolverEnvAndFileAndNoLeak(t *testing.T) {
	t.Setenv("SPLIT_LLM_TEST_KEY", "super-secret-value")
	resolver := &EnvSecretResolver{
		Getenv: func(name string) string {
			if name == "SPLIT_LLM_TEST_KEY" {
				return "super-secret-value"
			}
			return ""
		},
		ReadFile: os.ReadFile,
	}
	got, err := resolver.ResolveSecret(context.Background(), "env:SPLIT_LLM_TEST_KEY")
	if err != nil || got != "super-secret-value" {
		t.Fatalf("env secret = %q, %v", got, err)
	}
	if _, err := resolver.ResolveSecret(context.Background(), "env:MISSING_SPLIT_KEY"); err == nil {
		t.Fatalf("missing env secret must fail")
	} else if strings.Contains(err.Error(), "super-secret-value") {
		t.Fatalf("secret leaked in error: %v", err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("file-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = resolver.ResolveSecret(context.Background(), "file:"+path)
	if err != nil || got != "file-secret-value" {
		t.Fatalf("file secret = %q, %v", got, err)
	}
	if _, err := resolver.ResolveSecret(context.Background(), "file:"+filepath.Join(dir, "missing")); err == nil {
		t.Fatalf("missing file secret must fail")
	} else if strings.Contains(err.Error(), "file-secret-value") {
		t.Fatalf("secret leaked in error: %v", err)
	}
	if _, err := resolver.ResolveSecret(context.Background(), "raw-secret"); err == nil {
		t.Fatalf("bare secret ref must fail")
	}
	if _, err := NewEnvSecretResolver().ResolveSecret(context.Background(), "env:SPLIT_LLM_TEST_KEY"); err != nil {
		t.Fatalf("default resolver failed: %v", err)
	}
	var _ = errors.New
}

func TestConfigSecretVersionBindingAndDigestRotation(t *testing.T) {
	dir := t.TempDir()
	secretPath := filepath.Join(dir, "provider-key")
	if err := os.WriteFile(secretPath, []byte("secret-version-one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := validConfig()
	cfg.SecretRef = "file:" + secretPath
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	load := func() (Config, error) {
		return LoadFrom(func(key string) string {
			if key == EnvConfigJSON {
				return string(raw)
			}
			return ""
		}, os.ReadFile)
	}
	first, err := load()
	if err != nil {
		t.Fatalf("load first secret version: %v", err)
	}
	if first.SecretFingerprint() != SecretFingerprint("secret-version-one") {
		t.Fatalf("secret fingerprint not bound: %q", first.SecretFingerprint())
	}
	if strings.Contains(first.Digest(), "secret-version-one") || strings.Contains(first.SecretFingerprint(), "secret-version-one") {
		t.Fatalf("digest or fingerprint leaked the raw secret")
	}
	if first.Digest() == cfg.Digest() {
		t.Fatalf("secret-bound digest must differ from fingerprint-less digest")
	}
	if err := os.WriteFile(secretPath, []byte("secret-version-two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := load()
	if err != nil {
		t.Fatalf("load rotated secret version: %v", err)
	}
	if second.Generation != first.Generation || second.SecretFingerprint() == first.SecretFingerprint() {
		t.Fatalf("same-generation secret rotation did not change the bound fingerprint")
	}
	if second.Digest() == first.Digest() {
		t.Fatalf("same-reference secret rotation must change the digest")
	}
	if err := os.Remove(secretPath); err != nil {
		t.Fatal(err)
	}
	missing, err := load()
	if err == nil {
		t.Fatalf("missing secret must fail closed during config load: %+v", missing)
	}
	if strings.Contains(err.Error(), "secret-version-one") || strings.Contains(err.Error(), "secret-version-two") {
		t.Fatalf("missing-secret error leaked a credential value: %v", err)
	}
}
