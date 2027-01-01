package modelapi

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

func validPolicyJSON(t *testing.T) []byte {
	t.Helper()
	policy := map[string]any{
		"environment":              "production",
		"production_egress_permit": true,
		"provider_controls": map[string]bool{
			"tools_disabled":               true,
			"browsing_disabled":            true,
			"code_execution_disabled":      true,
			"persistent_sessions_disabled": true,
			"delegated_answers_disabled":   true,
		},
		"limits": map[string]any{
			"max_concurrency":          4,
			"max_requests_per_minute":  60,
			"max_cost_per_call_micros": 5000,
		},
		"tenant_whitelist":    []string{"11111111-1111-4111-8111-111111111111", "11111111-1111-4111-8111-111111111111"},
		"workspace_whitelist": []string{"22222222-2222-4222-8222-222222222222"},
		"templates": []map[string]any{
			{
				"profile_id":                       "p1",
				"template_id":                      "tpl-epic",
				"template_version":                 1,
				"body":                             "server rendered template body",
				"input_micros_per_million_tokens":  1000,
				"output_micros_per_million_tokens": 2000,
			},
		},
	}
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatalf("marshal policy: %v", err)
	}
	return raw
}

func TestDecodeDeploymentPolicyNormalizesAndValidates(t *testing.T) {
	policy, err := DecodeDeploymentPolicy(validPolicyJSON(t))
	if err != nil {
		t.Fatalf("decode valid policy: %v", err)
	}
	if !policy.Ready() {
		t.Fatal("policy not ready after decode")
	}
	if len(policy.TenantWhitelist) != 1 || !policy.AllowsTenant("11111111-1111-4111-8111-111111111111") {
		t.Fatalf("tenant whitelist not deduped/normalized: %+v", policy.TenantWhitelist)
	}
	if policy.AllowsTenant("33333333-3333-4333-8333-333333333333") || !policy.AllowsWorkspace("22222222-2222-4222-8222-222222222222") {
		t.Fatalf("whitelist lookup mismatch")
	}
	if policy.Limits.MaxConcurrencyPerTenant != 4 || policy.Limits.MaxRequestsPerMinutePerTenant != 60 ||
		policy.Limits.MaxCostPerTenantMicros != 5000*60 || policy.Limits.CostWindowMinutes != 1 {
		t.Fatalf("per-tenant limit defaults = %+v", policy.Limits)
	}
	if input, output, ok := policy.TemplatePricingFor("p1"); !ok || input != 1000 || output != 2000 {
		t.Fatalf("template pricing = %d/%d ok=%v", input, output, ok)
	}
	tpl, ok := policy.TemplateFor("p1")
	if !ok || tpl.ID != "tpl-epic" || tpl.Version != 1 || tpl.Digest != splitllm.TemplateBodyDigest("server rendered template body") {
		t.Fatalf("template binding = %+v ok=%v", tpl, ok)
	}
	var zero DeploymentPolicy
	if zero.Ready() || zero.AllowsTenant("11111111-1111-4111-8111-111111111111") {
		t.Fatal("zero policy must fail closed")
	}
}

func TestDecodeDeploymentPolicyRejectsMalformedAndUnsafeInput(t *testing.T) {
	base := func(t *testing.T) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(validPolicyJSON(t), &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return m
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"unknown field", func(m map[string]any) { m["unexpected"] = true }},
		{"empty environment", func(m map[string]any) { m["environment"] = " " }},
		{"environment control char", func(m map[string]any) { m["environment"] = "prod\n" }},
		{"non positive limit", func(m map[string]any) {
			m["limits"] = map[string]any{"max_concurrency": 0, "max_requests_per_minute": 1, "max_cost_per_call_micros": 1}
		}},
		{"empty tenant whitelist", func(m map[string]any) { m["tenant_whitelist"] = []string{} }},
		{"invalid tenant id", func(m map[string]any) { m["tenant_whitelist"] = []string{"not-a-uuid"} }},
		{"uppercase tenant id", func(m map[string]any) { m["tenant_whitelist"] = []string{"AAAAAAAA-AAAA-4AAA-8AAA-AAAAAAAAAAAA"} }},
		{"empty workspace whitelist", func(m map[string]any) { m["workspace_whitelist"] = []string{} }},
		{"duplicate template profile", func(m map[string]any) {
			m["templates"] = []map[string]any{
				{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "body a", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000},
				{"profile_id": "p1", "template_id": "b", "template_version": 1, "body": "body b", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000},
			}
		}},
		{"conflicting template body", func(m map[string]any) {
			m["templates"] = []map[string]any{
				{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "body a", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000},
				{"profile_id": "p2", "template_id": "a", "template_version": 1, "body": "body b", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000},
			}
		}},
		{"invalid profile id", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "BAD ID", "template_id": "a", "template_version": 1, "body": "body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"missing template version", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "body": "body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"empty template body", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"oversized template body", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": strings.Repeat("x", splitllm.MaxTemplateBytes+1), "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"missing template input pricing", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "body", "output_micros_per_million_tokens": 1000}}
		}},
		{"missing template output pricing", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "body", "input_micros_per_million_tokens": 1000}}
		}},
		{"non positive template pricing", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "a", "template_version": 1, "body": "body", "input_micros_per_million_tokens": -1, "output_micros_per_million_tokens": 1000}}
		}},
		{"negative per tenant limit", func(m map[string]any) {
			m["limits"] = map[string]any{"max_concurrency": 4, "max_requests_per_minute": 60, "max_cost_per_call_micros": 5000, "max_concurrency_per_tenant": -1}
		}},
		{"per tenant concurrency above global", func(m map[string]any) {
			m["limits"] = map[string]any{"max_concurrency": 4, "max_requests_per_minute": 60, "max_cost_per_call_micros": 5000, "max_concurrency_per_tenant": 5}
		}},
		{"per tenant rate above global", func(m map[string]any) {
			m["limits"] = map[string]any{"max_concurrency": 4, "max_requests_per_minute": 60, "max_cost_per_call_micros": 5000, "max_requests_per_minute_per_tenant": 61}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := base(t)
			tc.mutate(m)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if _, err := DecodeDeploymentPolicy(raw); err == nil {
				t.Fatalf("expected rejection for %s", tc.name)
			}
		})
	}
	if _, err := DecodeDeploymentPolicy([]byte(`{"environment":"production"} trailing`)); err == nil {
		t.Fatal("trailing content must be rejected")
	}
	if _, err := DecodeDeploymentPolicy(nil); err == nil {
		t.Fatal("empty policy must be rejected")
	}
}

func TestLoadDeploymentPolicyFromEnvSources(t *testing.T) {
	raw := string(validPolicyJSON(t))
	inline, err := LoadDeploymentPolicyFrom(func(key string) string {
		if key == EnvModelAPIPolicyJSON {
			return raw
		}
		return ""
	}, func(string) ([]byte, error) { t.Fatal("file reader must not run for inline policy"); return nil, nil })
	if err != nil || !inline.Ready() {
		t.Fatalf("inline load: policy=%+v err=%v", inline.Ready(), err)
	}
	file, err := LoadDeploymentPolicyFrom(func(key string) string {
		if key == EnvModelAPIPolicyFile {
			return "/policy.json"
		}
		return ""
	}, func(path string) ([]byte, error) {
		if path != "/policy.json" {
			t.Fatalf("path = %q", path)
		}
		return []byte(raw), nil
	})
	if err != nil || !file.Ready() {
		t.Fatalf("file load: err=%v", err)
	}
	if _, err := LoadDeploymentPolicyFrom(func(key string) string {
		switch key {
		case EnvModelAPIPolicyJSON:
			return raw
		case EnvModelAPIPolicyFile:
			return "/policy.json"
		}
		return ""
	}, func(string) ([]byte, error) { return nil, nil }); err == nil {
		t.Fatal("both sources must be mutually exclusive")
	}
	if _, err := LoadDeploymentPolicyFrom(func(string) string { return "" }, func(string) ([]byte, error) { return nil, nil }); err == nil {
		t.Fatal("missing policy must error")
	}
	if _, err := LoadDeploymentPolicyFrom(nil, nil); err == nil {
		t.Fatal("nil readers must error")
	}
}

func TestDeploymentPolicyDigestCoversPolicyAndTemplates(t *testing.T) {
	base, err := DecodeDeploymentPolicy(validPolicyJSON(t))
	if err != nil {
		t.Fatalf("decode base: %v", err)
	}
	dup, err := DecodeDeploymentPolicy(validPolicyJSON(t))
	if err != nil {
		t.Fatalf("decode dup: %v", err)
	}
	if base.Digest() == "" || base.Digest() != dup.Digest() {
		t.Fatalf("digest not deterministic: %q %q", base.Digest(), dup.Digest())
	}
	if (DeploymentPolicy{}).Digest() != "" {
		t.Fatal("zero policy digest must be empty")
	}
	mutations := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"environment", func(m map[string]any) { m["environment"] = "staging" }},
		{"egress permit", func(m map[string]any) { m["production_egress_permit"] = false }},
		{"provider control", func(m map[string]any) {
			m["provider_controls"] = map[string]bool{"tools_disabled": false, "browsing_disabled": true, "code_execution_disabled": true, "persistent_sessions_disabled": true, "delegated_answers_disabled": true}
		}},
		{"limits", func(m map[string]any) {
			m["limits"] = map[string]any{"max_concurrency": 5, "max_requests_per_minute": 60, "max_cost_per_call_micros": 5000}
		}},
		{"tenant whitelist", func(m map[string]any) {
			m["tenant_whitelist"] = []string{"11111111-1111-4111-8111-111111111111", "33333333-3333-4333-8333-333333333333"}
		}},
		{"workspace whitelist", func(m map[string]any) {
			m["workspace_whitelist"] = []string{"22222222-2222-4222-8222-222222222222", "44444444-4444-4444-8444-444444444444"}
		}},
		{"template body", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "tpl-epic", "template_version": 1, "body": "changed body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"template version", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "tpl-epic", "template_version": 2, "body": "server rendered template body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"template binding id", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p2", "template_id": "tpl-epic", "template_version": 1, "body": "server rendered template body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 2000}}
		}},
		{"template pricing", func(m map[string]any) {
			m["templates"] = []map[string]any{{"profile_id": "p1", "template_id": "tpl-epic", "template_version": 1, "body": "server rendered template body", "input_micros_per_million_tokens": 1000, "output_micros_per_million_tokens": 3000}}
		}},
	}
	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			var m map[string]any
			if err := json.Unmarshal(validPolicyJSON(t), &m); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			tc.mutate(m)
			raw, err := json.Marshal(m)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			changed, err := DecodeDeploymentPolicy(raw)
			if err != nil {
				t.Fatalf("decode changed: %v", err)
			}
			if changed.Digest() == base.Digest() {
				t.Fatalf("digest did not change for %s", tc.name)
			}
		})
	}
}
