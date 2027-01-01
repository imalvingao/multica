package modelapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// CompilePolicyDigest returns the deployment policy digest that a tenant
// configuration stores after controlled compilation. The digest covers the
// normalized deployment environment binding, egress permit, provider control
// attestations, deployment limits, sorted tenant/workspace whitelists and
// sorted read-only template manifest bindings. An unready policy cannot
// compile; the resolver keeps failing closed with STALE until a valid policy
// is compiled under a new generation (ARC-MUL-430 3.1, 3.4.2).
func CompilePolicyDigest(policy DeploymentPolicy) (string, error) {
	if !policy.Ready() {
		return "", errors.New("modelapi: deployment policy is not ready for compilation")
	}
	digest := policy.Digest()
	if digest == "" {
		return "", errors.New("modelapi: deployment policy digest is empty")
	}
	return digest, nil
}

// ConfigDigest computes the stored non-secret configuration digest. It covers
// the normalized configuration, the immutable secret version identifier and
// the compiled policy digest; credential material is never part of the input.
func ConfigDigest(baseURL, environment string, egressPermit, enabled bool, limits Limits, defaults map[string]string, profiles []Profile, secretVersion, policyDigest string) string {
	payload := struct {
		BaseURL         string            `json:"base_url"`
		Environment     string            `json:"environment"`
		EgressPermit    bool              `json:"egress_permit"`
		Enabled         bool              `json:"enabled"`
		Limits          Limits            `json:"limits"`
		DefaultProfiles map[string]string `json:"default_profiles"`
		Profiles        []Profile         `json:"profiles"`
		SecretVersion   string            `json:"secret_version"`
		PolicyDigest    string            `json:"policy_digest"`
	}{
		BaseURL:         baseURL,
		Environment:     environment,
		EgressPermit:    egressPermit,
		Enabled:         enabled,
		Limits:          limits,
		DefaultProfiles: defaults,
		Profiles:        profiles,
		SecretVersion:   secretVersion,
		PolicyDigest:    policyDigest,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
