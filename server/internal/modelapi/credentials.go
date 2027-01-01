package modelapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// Deployment-side credential configuration for the tenant model API
// (ARC-MUL-430 3.3). A read-only secret volume mounted at EnvModelAPISecretRoot
// holds one immutable file per tenant and credential version at
// <root>/<tenant_id>/<version_id>. EnvModelAPISecretManifest points at the
// controlled catalog manifest that binds each version id to its tenant,
// canonical endpoint, environment, validity window and revocation state.
const (
	// EnvModelAPISecretRoot names the fixed, deployment-owned secret root.
	EnvModelAPISecretRoot = "MULTICA_MODEL_API_SECRET_ROOT"
	// EnvModelAPISecretManifest names the controlled catalog manifest file.
	EnvModelAPISecretManifest = "MULTICA_MODEL_API_SECRET_MANIFEST"
	// MaxSecretFileBytes bounds one credential version file.
	MaxSecretFileBytes = 16 * 1024
)

// SecretBindingStatus classifies why a credential version cannot be used.
type SecretBindingStatus int

const (
	SecretBindingOK SecretBindingStatus = iota
	SecretBindingNotFound
	SecretBindingRevoked
	SecretBindingExpired
	SecretBindingEndpointMismatch
	SecretBindingEnvironmentMismatch
)

// SecretBindingError reports a credential version that is not usable for the
// requested tenant, endpoint and environment. It never carries credential
// material or raw paths.
type SecretBindingError struct {
	Status SecretBindingStatus
}

func (e *SecretBindingError) Error() string {
	switch e.Status {
	case SecretBindingNotFound:
		return "modelapi: credential version is not registered"
	case SecretBindingRevoked:
		return "modelapi: credential version is revoked"
	case SecretBindingExpired:
		return "modelapi: credential version is expired"
	case SecretBindingEndpointMismatch:
		return "modelapi: credential version is bound to a different endpoint"
	case SecretBindingEnvironmentMismatch:
		return "modelapi: credential version is bound to a different environment"
	default:
		return "modelapi: credential version is not usable"
	}
}

// SecretVersion is one immutable credential version registered in the
// deployment manifest.
type SecretVersion struct {
	VersionID   uuid.UUID
	TenantID    uuid.UUID
	BaseURL     string
	Environment string
	ExpiresAt   time.Time
	Revoked     bool
}

// SecretCatalog is the validated deployment credential manifest bound to its
// fixed root.
type SecretCatalog struct {
	root                string
	versions            map[uuid.UUID]SecretVersion
	manifestFingerprint string
	secretReads         atomic.Int64
}

type secretManifestJSON struct {
	Versions []secretVersionJSON `json:"versions"`
}

type secretVersionJSON struct {
	VersionID   string `json:"version_id"`
	TenantID    string `json:"tenant_id"`
	BaseURL     string `json:"base_url"`
	Environment string `json:"environment"`
	ExpiresAt   string `json:"expires_at"`
	Revoked     bool   `json:"revoked"`
}

// CanonicalEndpoint validates raw with the same egress policy rules used at
// send time and returns the canonical endpoint form (lowercase scheme/host,
// no default port, base path without trailing slash).
func CanonicalEndpoint(raw string) (string, error) {
	policy, err := splitllm.NewEgressPolicy(raw)
	if err != nil {
		return "", err
	}
	basePath := strings.TrimSuffix(policy.EndpointPath(), "/chat/completions")
	host := policy.Host()
	authority := host
	if policy.Port() != "443" {
		authority = net.JoinHostPort(host, policy.Port())
	} else if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	return "https://" + authority + basePath, nil
}

// LoadSecretCatalogFromEnv reads the deployment manifest path and fixed root
// from the environment. Missing or malformed deployment configuration fails
// closed.
func LoadSecretCatalogFromEnv() (*SecretCatalog, error) {
	root := strings.TrimSpace(os.Getenv(EnvModelAPISecretRoot))
	manifestPath := strings.TrimSpace(os.Getenv(EnvModelAPISecretManifest))
	if root == "" || manifestPath == "" {
		return nil, errors.New("modelapi: credential deployment is not configured")
	}
	file, err := os.Open(manifestPath)
	if err != nil {
		return nil, errors.New("modelapi: credential manifest is unavailable")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 8<<20 {
		return nil, errors.New("modelapi: credential manifest is unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 8<<20+1))
	if err != nil || len(raw) == 0 || len(raw) > 8<<20 {
		return nil, errors.New("modelapi: credential manifest is unavailable")
	}
	catalog, err := DecodeSecretManifest(root, raw)
	if err != nil {
		return nil, err
	}
	catalog.manifestFingerprint = manifestFingerprint(raw, info.ModTime(), info.Size())
	return catalog, nil
}

func manifestFingerprint(raw []byte, modTime time.Time, size int64) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]) + ":" + modTime.UTC().Format(time.RFC3339Nano) + ":" + strconv.FormatInt(size, 10)
}

// DecodeSecretManifest strictly parses and validates a credential catalog
// manifest against its fixed root directory.
func DecodeSecretManifest(root string, raw []byte) (*SecretCatalog, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || root == string(filepath.Separator) {
		return nil, errors.New("modelapi: credential root must be an absolute non-root directory")
	}
	rootInfo, err := os.Lstat(root)
	if err != nil {
		return nil, errors.New("modelapi: credential root is unavailable")
	}
	if rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, errors.New("modelapi: credential root must be a real directory")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("modelapi: credential manifest is empty")
	}
	var manifest secretManifestJSON
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return nil, errors.New("modelapi: credential manifest is malformed")
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("modelapi: credential manifest has trailing content")
	}
	if manifest.Versions == nil {
		return nil, errors.New("modelapi: credential manifest is missing versions")
	}
	catalog := &SecretCatalog{
		root:                root,
		versions:            make(map[uuid.UUID]SecretVersion, len(manifest.Versions)),
		manifestFingerprint: manifestFingerprint(raw, time.Time{}, int64(len(raw))),
	}
	for _, entry := range manifest.Versions {
		versionID, err := uuid.Parse(entry.VersionID)
		if err != nil || versionID == uuid.Nil || entry.VersionID != versionID.String() {
			return nil, errors.New("modelapi: credential manifest version_id is invalid")
		}
		tenantID, err := uuid.Parse(entry.TenantID)
		if err != nil || tenantID == uuid.Nil || entry.TenantID != tenantID.String() {
			return nil, errors.New("modelapi: credential manifest tenant_id is invalid")
		}
		canonical, err := CanonicalEndpoint(entry.BaseURL)
		if err != nil || canonical != entry.BaseURL {
			return nil, errors.New("modelapi: credential manifest base_url must be a canonical HTTPS endpoint")
		}
		if err := validateEnvironment(entry.Environment); err != nil {
			return nil, errors.New("modelapi: credential manifest environment is invalid")
		}
		expiresAt, err := time.Parse(time.RFC3339, entry.ExpiresAt)
		if err != nil {
			return nil, errors.New("modelapi: credential manifest expires_at is invalid")
		}
		if _, exists := catalog.versions[versionID]; exists {
			return nil, errors.New("modelapi: credential manifest contains a duplicate version_id")
		}
		catalog.versions[versionID] = SecretVersion{
			VersionID:   versionID,
			TenantID:    tenantID,
			BaseURL:     canonical,
			Environment: entry.Environment,
			ExpiresAt:   expiresAt,
			Revoked:     entry.Revoked,
		}
	}
	return catalog, nil
}

// LookupBinding verifies that versionID belongs to tenantID and is valid,
// unrevoked and bound to the exact canonical endpoint and environment at now.
func (c *SecretCatalog) LookupBinding(tenantID, versionID uuid.UUID, storedBaseURL, environment string, now time.Time) (SecretVersion, *SecretBindingError) {
	entry, ok := c.versions[versionID]
	if !ok || entry.TenantID != tenantID {
		// A credential version belonging to another tenant is indistinguishable
		// from an unknown one so callers cannot probe other tenants.
		return SecretVersion{}, &SecretBindingError{Status: SecretBindingNotFound}
	}
	if entry.Revoked {
		return SecretVersion{}, &SecretBindingError{Status: SecretBindingRevoked}
	}
	if !now.Before(entry.ExpiresAt) {
		return SecretVersion{}, &SecretBindingError{Status: SecretBindingExpired}
	}
	canonical, err := CanonicalEndpoint(storedBaseURL)
	if err != nil || canonical != entry.BaseURL {
		return SecretVersion{}, &SecretBindingError{Status: SecretBindingEndpointMismatch}
	}
	if environment != entry.Environment {
		return SecretVersion{}, &SecretBindingError{Status: SecretBindingEnvironmentMismatch}
	}
	return entry, nil
}

// SecretRef returns the fixed-root file reference for one tenant credential
// version. Both identifiers are validated UUIDs so the reference can never
// escape the root.
func (c *SecretCatalog) SecretRef(tenantID, versionID uuid.UUID) (string, error) {
	if tenantID == uuid.Nil || versionID == uuid.Nil {
		return "", errors.New("modelapi: credential identifiers are invalid")
	}
	return "file:" + filepath.Join(c.root, tenantID.String(), versionID.String()), nil
}

// Fingerprint identifies the loaded deployment manifest state. It changes when
// the manifest content, size or modification time changes so an admitted
// request can detect that the catalog was touched (including a transient
// revoke followed by restore) before it reaches the send boundary.
func (c *SecretCatalog) Fingerprint() string {
	if c == nil {
		return ""
	}
	return c.manifestFingerprint
}

// ReadCount reports how many times credential plaintext has been read through
// ResolveSecret for this catalog instance. Management binding and admission
// checks must not increase it; only the authorized send path reads plaintext.
func (c *SecretCatalog) ReadCount() int64 {
	if c == nil {
		return 0
	}
	return c.secretReads.Load()
}

// ProveReadable verifies the credential file is present and passes the same
// type, path, permission and size checks as ResolveSecret without reading any
// credential bytes. Management callers use this as a readability proof.
func (c *SecretCatalog) ProveReadable(tenantID, versionID uuid.UUID) error {
	if c == nil || tenantID == uuid.Nil || versionID == uuid.Nil {
		return errors.New("modelapi: credential identifiers are invalid")
	}
	file, err := openControlledSecretFile(c.root, tenantID.String(), versionID.String())
	if err != nil {
		return errors.New("modelapi: credential file is unavailable")
	}
	return file.Close()
}

// ResolveSecret reads one credential version through the shared file resolver
// with hardened open-time checks. The returned value must only be held for the
// lifetime of the outbound request and never logged or serialized. This is the
// only catalog method that reads plaintext and it is reserved for the
// authorized send boundary.
func (c *SecretCatalog) ResolveSecret(ctx context.Context, tenantID, versionID uuid.UUID) (string, error) {
	ref, err := c.SecretRef(tenantID, versionID)
	if err != nil {
		return "", err
	}
	resolver := &splitllm.EnvSecretResolver{
		ReadFile: func(path string) ([]byte, error) {
			return readControlledSecretFile(c.root, tenantID.String(), versionID.String())
		},
	}
	value, err := resolver.ResolveSecret(ctx, ref)
	if err != nil {
		return "", errors.New("modelapi: credential file is unavailable")
	}
	c.secretReads.Add(1)
	return value, nil
}

// SecretResolver returns a splitllm.SecretResolver that only accepts
// references under this catalog's fixed root and re-applies the hardened
// file checks on every read. It is reserved for the authorized tenant-mode
// send boundary; the reference format is file:<root>/<tenant_id>/<version_id>.
func (c *SecretCatalog) SecretResolver() splitllm.SecretResolver {
	return &catalogSecretResolver{catalog: c}
}

type catalogSecretResolver struct {
	catalog *SecretCatalog
}

func (r *catalogSecretResolver) ResolveSecret(ctx context.Context, ref string) (string, error) {
	unavailable := errors.New("modelapi: credential reference is not allowed")
	if r == nil || r.catalog == nil || r.catalog.root == "" || !strings.HasPrefix(ref, "file:") {
		return "", unavailable
	}
	path := strings.TrimPrefix(ref, "file:")
	prefix := r.catalog.root + string(filepath.Separator)
	if !strings.HasPrefix(path, prefix) {
		return "", unavailable
	}
	segments := strings.Split(strings.TrimPrefix(path, prefix), string(filepath.Separator))
	if len(segments) != 2 {
		return "", unavailable
	}
	tenantID, err := uuid.Parse(segments[0])
	if err != nil || tenantID == uuid.Nil || tenantID.String() != segments[0] {
		return "", unavailable
	}
	versionID, err := uuid.Parse(segments[1])
	if err != nil || versionID == uuid.Nil || versionID.String() != segments[1] {
		return "", unavailable
	}
	expected, err := r.catalog.SecretRef(tenantID, versionID)
	if err != nil || expected != ref {
		return "", unavailable
	}
	value, err := r.catalog.ResolveSecret(ctx, tenantID, versionID)
	if err != nil {
		return "", errors.New("modelapi: credential file is unavailable")
	}
	return value, nil
}

// readControlledSecretFile opens <root>/<tenantID>/<versionID> and enforces
// the deployment credential file rules: no symlinks in any owned component,
// regular file only, no group/other permission bits, bounded size and an
// open-time identity recheck after the file descriptor is obtained.
func openControlledSecretFile(root, tenantID, versionID string) (*os.File, error) {
	unavailable := errors.New("modelapi: credential file is unavailable")
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, unavailable
	}
	if _, err := uuid.Parse(tenantID); err != nil {
		return nil, unavailable
	}
	if _, err := uuid.Parse(versionID); err != nil {
		return nil, unavailable
	}
	rootInfo, err := os.Lstat(root)
	if err != nil || rootInfo.Mode()&os.ModeSymlink != 0 || !rootInfo.IsDir() {
		return nil, unavailable
	}
	tenantDir := filepath.Join(root, tenantID)
	if filepath.Dir(tenantDir) != root {
		return nil, unavailable
	}
	tenantInfo, err := os.Lstat(tenantDir)
	if err != nil || tenantInfo.Mode()&os.ModeSymlink != 0 || !tenantInfo.IsDir() {
		return nil, unavailable
	}
	path := filepath.Join(tenantDir, versionID)
	if filepath.Dir(path) != tenantDir {
		return nil, unavailable
	}
	linkInfo, err := os.Lstat(path)
	if err != nil {
		return nil, unavailable
	}
	if linkInfo.Mode()&os.ModeSymlink != 0 || !linkInfo.Mode().IsRegular() {
		return nil, unavailable
	}
	if err := checkSecretFileMode(linkInfo.Mode()); err != nil {
		return nil, unavailable
	}
	if linkInfo.Size() <= 0 || linkInfo.Size() > MaxSecretFileBytes {
		return nil, unavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, unavailable
	}
	openInfo, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, unavailable
	}
	if openInfo.Mode()&os.ModeSymlink != 0 || !openInfo.Mode().IsRegular() || !os.SameFile(linkInfo, openInfo) {
		_ = file.Close()
		return nil, unavailable
	}
	if err := checkSecretFileMode(openInfo.Mode()); err != nil {
		_ = file.Close()
		return nil, unavailable
	}
	if openInfo.Size() <= 0 || openInfo.Size() > MaxSecretFileBytes {
		_ = file.Close()
		return nil, unavailable
	}
	return file, nil
}

func readControlledSecretFile(root, tenantID, versionID string) ([]byte, error) {
	file, err := openControlledSecretFile(root, tenantID, versionID)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, MaxSecretFileBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxSecretFileBytes {
		return nil, errors.New("modelapi: credential file is unavailable")
	}
	return data, nil
}

func checkSecretFileMode(mode os.FileMode) error {
	// Owner read is required; group and other permission bits are never
	// allowed on a mounted credential file.
	if mode.Perm()&0o077 != 0 || mode.Perm()&0o400 == 0 {
		return errors.New("modelapi: credential file permissions are too broad")
	}
	return nil
}
