package modelapi

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/google/uuid"
)

// Deployment trust roots for controlled offline deployment operations
// (ARC-MUL-430 3.4.5). Operators no longer authenticate with a caller-supplied
// UUID: each authorized deployment identity is bound to an Ed25519 public key,
// every operation carries a proof signed by the matching private key, and the
// approved tenant manifest is signed by a separate deployment approval
// authority key. The operator/approval environment is the deployment trust
// root and is never read from the approved list file itself.
const (
	// EnvDeploymentIdentityKeys is a JSON object mapping canonical deployment
	// operator UUIDs to base64-encoded Ed25519 public keys.
	EnvDeploymentIdentityKeys = "MULTICA_MODEL_API_DEPLOYMENT_IDENTITY_KEYS"
	// EnvApprovalPublicKeys is a comma-separated list of base64-encoded Ed25519
	// public keys trusted to sign the approved tenant deployment manifest.
	EnvApprovalPublicKeys = "MULTICA_MODEL_API_APPROVAL_PUBLIC_KEYS"
	// EnvDeploymentIdentityKeyFile names the file holding the base64-encoded
	// Ed25519 private key (32-byte seed or 64-byte expanded key) of the
	// deployment identity executing the offline command.
	EnvDeploymentIdentityKeyFile = "MULTICA_MODEL_API_DEPLOYMENT_IDENTITY_KEY_FILE"
)

// DeploymentTrust holds the deployment-controlled verification roots: the
// authorized operator identities and the approval authority signing keys.
type DeploymentTrust struct {
	operators    map[string]ed25519.PublicKey
	approvalKeys []ed25519.PublicKey
}

// NewDeploymentTrust validates and copies the deployment trust roots.
func NewDeploymentTrust(operators map[string]ed25519.PublicKey, approvalKeys []ed25519.PublicKey) (*DeploymentTrust, error) {
	if len(approvalKeys) == 0 {
		return nil, errors.New("modelapi: deployment approval key is required")
	}
	trust := &DeploymentTrust{
		operators:    make(map[string]ed25519.PublicKey, len(operators)),
		approvalKeys: make([]ed25519.PublicKey, 0, len(approvalKeys)),
	}
	for rawID, key := range operators {
		id := strings.ToLower(strings.TrimSpace(rawID))
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return nil, errors.New("modelapi: deployment identity UUID is invalid")
		}
		if len(key) != ed25519.PublicKeySize {
			return nil, errors.New("modelapi: deployment identity key is invalid")
		}
		trust.operators[id] = append(ed25519.PublicKey(nil), key...)
	}
	for _, key := range approvalKeys {
		if len(key) != ed25519.PublicKeySize {
			return nil, errors.New("modelapi: deployment approval key is invalid")
		}
		trust.approvalKeys = append(trust.approvalKeys, append(ed25519.PublicKey(nil), key...))
	}
	return trust, nil
}

// OperatorAuthorized reports whether operatorID has a registered deployment key.
func (t *DeploymentTrust) OperatorAuthorized(operatorID string) bool {
	_, ok := t.OperatorPublicKey(operatorID)
	return ok
}

// OperatorPublicKey returns the registered Ed25519 public key for operatorID.
func (t *DeploymentTrust) OperatorPublicKey(operatorID string) (ed25519.PublicKey, bool) {
	if t == nil {
		return nil, false
	}
	id := strings.ToLower(strings.TrimSpace(operatorID))
	if _, err := uuid.Parse(id); err != nil {
		return nil, false
	}
	key, ok := t.operators[id]
	return key, ok
}

// DeploymentProofMessage returns the canonical signed message binding one
// deployment operation action to its request digest.
func DeploymentProofMessage(action, requestDigest string) []byte {
	return []byte("multica.model-api.deployment.v1\n" + strings.TrimSpace(action) + "\n" + strings.TrimSpace(requestDigest))
}

// SignDeploymentProof signs one deployment operation proof with the operator
// private key.
func SignDeploymentProof(privateKey ed25519.PrivateKey, action, requestDigest string) []byte {
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil
	}
	return ed25519.Sign(privateKey, DeploymentProofMessage(action, requestDigest))
}

// VerifyOperatorProof verifies that proof was signed by the registered key for
// operatorID over the exact action and request digest.
func (t *DeploymentTrust) VerifyOperatorProof(operatorID, action, requestDigest string, proof []byte) bool {
	key, ok := t.OperatorPublicKey(operatorID)
	if !ok || len(proof) != ed25519.SignatureSize || strings.TrimSpace(action) == "" || strings.TrimSpace(requestDigest) == "" {
		return false
	}
	return ed25519.Verify(key, DeploymentProofMessage(action, requestDigest), proof)
}

// VerifyApprovalSignature verifies a manifest signature against any configured
// deployment approval authority key.
func (t *DeploymentTrust) VerifyApprovalSignature(payload, signature []byte) bool {
	if t == nil || len(signature) != ed25519.SignatureSize {
		return false
	}
	for _, key := range t.approvalKeys {
		if ed25519.Verify(key, payload, signature) {
			return true
		}
	}
	return false
}

func decodeTrustedPublicKey(raw string) (ed25519.PublicKey, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, errors.New("modelapi: deployment public key is empty")
	}
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(value)
	}
	if err != nil || len(decoded) != ed25519.PublicKeySize {
		return nil, errors.New("modelapi: deployment public key is invalid")
	}
	return ed25519.PublicKey(decoded), nil
}

// LoadDeploymentTrustFromEnv parses the deployment trust roots from the
// controlled process environment. Missing or malformed trust material is an
// error so deployment operations fail closed.
func LoadDeploymentTrustFromEnv(getenv func(string) string) (*DeploymentTrust, error) {
	if getenv == nil {
		return nil, errors.New("modelapi: deployment trust environment is unavailable")
	}
	rawOperators := strings.TrimSpace(getenv(EnvDeploymentIdentityKeys))
	if rawOperators == "" {
		return nil, errors.New("modelapi: deployment identity keys are missing")
	}
	var operatorKeys map[string]string
	if err := json.Unmarshal([]byte(rawOperators), &operatorKeys); err != nil || len(operatorKeys) == 0 {
		return nil, errors.New("modelapi: deployment identity keys are malformed")
	}
	operators := make(map[string]ed25519.PublicKey, len(operatorKeys))
	for rawID, rawKey := range operatorKeys {
		id := strings.ToLower(strings.TrimSpace(rawID))
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return nil, errors.New("modelapi: deployment identity UUID is invalid")
		}
		key, err := decodeTrustedPublicKey(rawKey)
		if err != nil {
			return nil, err
		}
		operators[id] = key
	}
	rawApproval := strings.TrimSpace(getenv(EnvApprovalPublicKeys))
	if rawApproval == "" {
		return nil, errors.New("modelapi: deployment approval keys are missing")
	}
	parts := strings.Split(rawApproval, ",")
	approvalKeys := make([]ed25519.PublicKey, 0, len(parts))
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			continue
		}
		key, err := decodeTrustedPublicKey(part)
		if err != nil {
			return nil, err
		}
		approvalKeys = append(approvalKeys, key)
	}
	return NewDeploymentTrust(operators, approvalKeys)
}

// LoadDeploymentIdentityPrivateKeyFromFile reads the operator Ed25519 private
// key from a deployment-controlled file.
func LoadDeploymentIdentityPrivateKeyFromFile(path string) (ed25519.PrivateKey, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("modelapi: deployment identity key file is required")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("modelapi: deployment identity key file is unavailable")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("modelapi: deployment identity key file is unreadable")
	}
	value := strings.TrimSpace(string(raw))
	decoded, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(value)
	}
	if err != nil {
		return nil, errors.New("modelapi: deployment identity key is invalid")
	}
	switch len(decoded) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(decoded), nil
	case ed25519.PrivateKeySize:
		key := ed25519.PrivateKey(decoded)
		if !ed25519.Verify(key.Public().(ed25519.PublicKey),
			[]byte("modelapi-key-check"), ed25519.Sign(key, []byte("modelapi-key-check"))) {
			return nil, errors.New("modelapi: deployment identity key is invalid")
		}
		return key, nil
	default:
		return nil, errors.New("modelapi: deployment identity key is invalid")
	}
}

// LoadDeploymentIdentityPrivateKeyFromEnv loads the operator private key named
// by EnvDeploymentIdentityKeyFile.
func LoadDeploymentIdentityPrivateKeyFromEnv(getenv func(string) string) (ed25519.PrivateKey, error) {
	if getenv == nil {
		return nil, errors.New("modelapi: deployment identity key environment is unavailable")
	}
	return LoadDeploymentIdentityPrivateKeyFromFile(getenv(EnvDeploymentIdentityKeyFile))
}
