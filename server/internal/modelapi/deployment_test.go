package modelapi

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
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
		{"legacy egress closed", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: false, Found: true}, false, false},
		{"legacy egress closed and paused", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: false, SchedulingPaused: false, Found: true}, false, false},
		{"legacy paused", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: true, SchedulingPaused: true, Found: true}, false, false},
		{"missing row is closed", DeploymentModeState{Mode: DeploymentModeLegacy, EgressEnabled: true}, false, false},
		{"zero state is closed", DeploymentModeState{}, false, false},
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

func testDeploymentKeyPair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate deployment key: %v", err)
	}
	return pub, priv
}

func TestDeploymentIdentityAuthorizationAndProofs(t *testing.T) {
	operatorID := uuid.NewString()
	otherID := uuid.NewString()
	operatorPub, operatorPriv := testDeploymentKeyPair(t)
	otherPub, otherPriv := testDeploymentKeyPair(t)
	_, approvalPriv := testDeploymentKeyPair(t)
	approvalPub := approvalPriv.Public().(ed25519.PublicKey)

	trust, err := NewDeploymentTrust(map[string]ed25519.PublicKey{
		operatorID: operatorPub,
		otherID:    otherPub,
	}, []ed25519.PublicKey{approvalPub})
	if err != nil {
		t.Fatalf("new deployment trust: %v", err)
	}
	digest := "digest-1"
	proof := SignDeploymentProof(operatorPriv, "switch", digest)
	if !trust.OperatorAuthorized(operatorID) || trust.OperatorAuthorized(uuid.NewString()) {
		t.Fatal("operator authorization mismatch")
	}
	if !trust.VerifyOperatorProof(operatorID, "switch", digest, proof) {
		t.Fatal("valid operator proof rejected")
	}
	if trust.VerifyOperatorProof(operatorID, "rollback", digest, proof) {
		t.Fatal("proof replayed across actions accepted")
	}
	if trust.VerifyOperatorProof(operatorID, "switch", "digest-2", proof) {
		t.Fatal("proof accepted for another digest")
	}
	if trust.VerifyOperatorProof(otherID, "switch", digest, proof) {
		t.Fatal("impersonated operator identity accepted with other identity proof")
	}
	if trust.VerifyOperatorProof(operatorID, "switch", digest, SignDeploymentProof(otherPriv, "switch", digest)) {
		t.Fatal("impersonated operator identity accepted with wrong key")
	}
	if trust.VerifyOperatorProof(uuid.NewString(), "switch", digest, proof) {
		t.Fatal("unlisted operator identity accepted")
	}
	if trust.VerifyOperatorProof("not-a-uuid", "switch", digest, proof) {
		t.Fatal("malformed operator identity accepted")
	}
	if trust.VerifyOperatorProof(operatorID, "switch", digest, []byte("forged")) {
		t.Fatal("malformed proof accepted")
	}

	// Environment trust roots parse strictly and fail closed when missing.
	env := map[string]string{
		EnvDeploymentIdentityKeys: `{"` + operatorID + `":"` + base64.StdEncoding.EncodeToString(operatorPub) + `"}`,
		EnvApprovalPublicKeys:     base64.StdEncoding.EncodeToString(approvalPub),
	}
	loaded, err := LoadDeploymentTrustFromEnv(func(key string) string { return env[key] })
	if err != nil || !loaded.VerifyOperatorProof(operatorID, "switch", digest, proof) {
		t.Fatalf("load deployment trust from env: %v", err)
	}
	if _, err := LoadDeploymentTrustFromEnv(func(string) string { return "" }); err == nil {
		t.Fatal("empty trust environment accepted")
	}
	if _, err := LoadDeploymentTrustFromEnv(func(key string) string {
		if key == EnvDeploymentIdentityKeys {
			return `{"not-a-uuid":"` + base64.StdEncoding.EncodeToString(operatorPub) + `"}`
		}
		return env[key]
	}); err == nil {
		t.Fatal("malformed identity UUID accepted")
	}
	if _, err := LoadDeploymentTrustFromEnv(func(key string) string {
		if key == EnvApprovalPublicKeys {
			return ""
		}
		return env[key]
	}); err == nil {
		t.Fatal("missing approval key accepted")
	}

	// Private key loading accepts a base64 32-byte seed or 64-byte key and
	// rejects malformed files.
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "operator.key")
	if err := os.WriteFile(keyPath, []byte(base64.StdEncoding.EncodeToString(operatorPriv.Seed())), 0o600); err != nil {
		t.Fatalf("write identity key: %v", err)
	}
	loadedKey, err := LoadDeploymentIdentityPrivateKeyFromFile(keyPath)
	if err != nil || !loadedKey.Equal(operatorPriv) {
		t.Fatalf("load identity key: %v", err)
	}
	badPath := filepath.Join(dir, "bad.key")
	if err := os.WriteFile(badPath, []byte("not-a-key"), 0o600); err != nil {
		t.Fatalf("write bad key: %v", err)
	}
	if _, err := LoadDeploymentIdentityPrivateKeyFromFile(badPath); err == nil {
		t.Fatal("malformed identity key accepted")
	}
	if _, err := LoadDeploymentIdentityPrivateKeyFromFile(filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("missing identity key accepted")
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
