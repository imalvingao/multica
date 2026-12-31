package modelapi

import (
	"testing"

	"github.com/google/uuid"
)

func TestDeploymentModeStateSemantics(t *testing.T) {
	cases := []struct {
		name         string
		state        DeploymentModeState
		egressOpen   bool
		legacyActive bool
	}{
		{"tenant open", DeploymentModeState{Mode: DeploymentModeTenant, EgressEnabled: true, Found: true}, true, false},
		{"tenant egress closed", DeploymentModeState{Mode: DeploymentModeTenant, EgressEnabled: false, Found: true}, false, false},
		{"tenant paused", DeploymentModeState{Mode: DeploymentModeTenant, EgressEnabled: true, SchedulingPaused: true, Found: true}, false, false},
		{"legacy", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: true, Found: true}, false, true},
		{"legacy paused", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: true, SchedulingPaused: true, Found: true}, false, true},
		{"missing row default", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: true}, false, true},
	}
	for _, tc := range cases {
		if got := tc.state.TenantEgressOpen(); got != tc.egressOpen {
			t.Fatalf("%s: TenantEgressOpen = %v, want %v", tc.name, got, tc.egressOpen)
		}
		if got := tc.state.LegacyReadable(); got != tc.legacyActive {
			t.Fatalf("%s: LegacyReadable = %v, want %v", tc.name, got, tc.legacyActive)
		}
	}
}

func TestDeploymentIdentityAuthorization(t *testing.T) {
	allowed := uuid.NewString()
	other := uuid.NewString()
	ids := ParseDeploymentIdentities([]string{" " + allowed + " ", allowed, "not-a-uuid", "00000000-0000-0000-0000-000000000000"})
	if len(ids) != 1 || ids[0] != allowed {
		t.Fatalf("ParseDeploymentIdentities = %v, want [%s]", ids, allowed)
	}
	env := map[string]string{EnvDeploymentIdentities: allowed + "," + other}
	loaded := LoadDeploymentIdentitiesFromEnv(func(key string) string { return env[key] })
	if !IsAuthorizedDeploymentIdentity(allowed, loaded) || !IsAuthorizedDeploymentIdentity(other, loaded) {
		t.Fatal("configured deployment identities must be authorized")
	}
	if IsAuthorizedDeploymentIdentity(uuid.NewString(), loaded) {
		t.Fatal("unlisted identity must not be authorized")
	}
	if IsAuthorizedDeploymentIdentity("", loaded) || IsAuthorizedDeploymentIdentity("not-a-uuid", loaded) {
		t.Fatal("malformed identity must not be authorized")
	}
	if len(LoadDeploymentIdentitiesFromEnv(func(string) string { return " " })) != 0 {
		t.Fatal("empty environment must authorize nobody")
	}
}

func deploymentTestPolicy(t *testing.T) DeploymentPolicy {
	t.Helper()
	policy, err := DecodeDeploymentPolicy(validPolicyJSON(t))
	if err != nil {
		t.Fatalf("decode policy: %v", err)
	}
	return policy
}

func TestCompilePolicyDigestRequiresReadyPolicy(t *testing.T) {
	var zero DeploymentPolicy
	if _, err := CompilePolicyDigest(zero); err == nil {
		t.Fatal("unprepared policy must fail compilation")
	}
	policy := deploymentTestPolicy(t)
	first, err := CompilePolicyDigest(policy)
	if err != nil {
		t.Fatalf("compile policy digest: %v", err)
	}
	second, err := CompilePolicyDigest(policy)
	if err != nil || first != second || first == "" {
		t.Fatalf("policy digest must be deterministic: %q %q err=%v", first, second, err)
	}
	if first != policy.Digest() {
		t.Fatalf("compiled digest %q != policy digest %q", first, policy.Digest())
	}
}

func TestConfigDigestSensitivity(t *testing.T) {
	limits := Limits{MaxConcurrency: 2, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 1000}
	defaults := map[string]string{"epic": "p1", "story": "p1", "issue": "p1"}
	profiles := []Profile{{ID: "p1", Label: "P1", Model: "model-a", Steps: []string{"epic", "story", "issue"}, Enabled: true, MaxInputBytes: 4096, MaxOutputTokens: 1024, MaxCostPerCallMicros: 900}}
	base := ConfigDigest("https://models.example.test/v1", "production", true, true, limits, defaults, profiles, "ver-1", "policy-1")
	if base == "" || base != ConfigDigest("https://models.example.test/v1", "production", true, true, limits, defaults, profiles, "ver-1", "policy-1") {
		t.Fatal("config digest must be deterministic")
	}
	if base == ConfigDigest("https://models.example.test/v1", "production", true, true, limits, defaults, profiles, "ver-1", "policy-2") {
		t.Fatal("policy digest change must change config digest")
	}
	if base == ConfigDigest("https://models.example.test/v1", "production", true, false, limits, defaults, profiles, "ver-1", "policy-1") {
		t.Fatal("enabled change must change config digest")
	}
	if base == ConfigDigest("https://models.example.test/v1", "production", true, true, limits, defaults, profiles, "ver-2", "policy-1") {
		t.Fatal("secret version change must change config digest")
	}
}
