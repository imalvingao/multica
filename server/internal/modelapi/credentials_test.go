package modelapi

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func credentialTestRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	// t.TempDir may include symlinked parents on some platforms; the final
	// component itself is a real directory.
	info, err := os.Lstat(root)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("temp root is not a real directory: %v", err)
	}
	return root
}

func writeCredentialFile(t *testing.T, root, tenantID, versionID string, mode os.FileMode, content []byte) string {
	t.Helper()
	dir := filepath.Join(root, tenantID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir tenant dir: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatalf("chmod tenant dir: %v", err)
	}
	path := filepath.Join(dir, versionID)
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatalf("write credential file: %v", err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatalf("chmod credential file: %v", err)
	}
	return path
}

func credentialManifest(t *testing.T, root string, versions []map[string]any) []byte {
	t.Helper()
	if versions == nil {
		versions = []map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{"versions": versions})
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	return raw
}

func validCredentialEntry(tenantID, versionID, baseURL, env string, expires time.Time) map[string]any {
	return map[string]any{
		"version_id":  versionID,
		"tenant_id":   tenantID,
		"base_url":    baseURL,
		"environment": env,
		"expires_at":  expires.Format(time.RFC3339),
		"revoked":     false,
	}
}

func TestCanonicalEndpointMatchesEgressPolicy(t *testing.T) {
	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{raw: "https://models.example.com/v1", want: "https://models.example.com/v1"},
		{raw: "https://MODELS.EXAMPLE.COM/v1", want: "https://models.example.com/v1"},
		{raw: "https://models.example.com:8443/v1", want: "https://models.example.com:8443/v1"},
		{raw: "https://models.example.com:443/v1", want: "https://models.example.com/v1"},
		{raw: "https://models.example.com/v1/", wantErr: true},
		{raw: "http://models.example.com/v1", wantErr: true},
		{raw: "https://models.example.com/v1?x=1", wantErr: true},
		{raw: "https://models.example.com/v1#frag", wantErr: true},
		{raw: "https://user:pass@models.example.com/v1", wantErr: true},
		{raw: "https://127.0.0.1/v1", wantErr: true},
		{raw: "https://10.0.0.5/v1", wantErr: true},
	}
	for _, tc := range cases {
		got, err := CanonicalEndpoint(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Errorf("CanonicalEndpoint(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("CanonicalEndpoint(%q) error = %v", tc.raw, err)
			continue
		}
		if got != tc.want {
			t.Errorf("CanonicalEndpoint(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestDecodeSecretManifestValidAndLookupBinding(t *testing.T) {
	root := credentialTestRoot(t)
	tenantID := uuid.NewString()
	versionID := uuid.NewString()
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	raw := credentialManifest(t, root, []map[string]any{
		validCredentialEntry(tenantID, versionID, "https://models.example.com/v1", "production", expires),
	})
	catalog, err := DecodeSecretManifest(root, raw)
	if err != nil {
		t.Fatalf("DecodeSecretManifest: %v", err)
	}
	now := expires.Add(-time.Minute)
	got, bindingErr := catalog.LookupBinding(uuid.MustParse(tenantID), uuid.MustParse(versionID), "https://models.example.com/v1", "production", now)
	if bindingErr != nil {
		t.Fatalf("LookupBinding: %v", bindingErr)
	}
	if got.TenantID.String() != tenantID || got.VersionID.String() != versionID || got.Revoked {
		t.Fatalf("LookupBinding entry = %+v", got)
	}

	// Expiry is exclusive: at expires_at the version is already expired.
	if _, err := catalog.LookupBinding(uuid.MustParse(tenantID), uuid.MustParse(versionID), "https://models.example.com/v1", "production", expires); err == nil || err.Status != SecretBindingExpired {
		t.Fatalf("expiry boundary status = %v, want expired", err)
	}

	otherTenant := uuid.NewString()
	statusCases := []struct {
		name        string
		tenantID    string
		versionID   string
		baseURL     string
		environment string
		now         time.Time
		want        SecretBindingStatus
	}{
		{name: "ok", tenantID: tenantID, versionID: versionID, baseURL: "https://models.example.com/v1", environment: "production", now: now, want: SecretBindingOK},
		{name: "unknown_version", tenantID: tenantID, versionID: uuid.NewString(), baseURL: "https://models.example.com/v1", environment: "production", now: now, want: SecretBindingNotFound},
		{name: "other_tenant_hides_version", tenantID: otherTenant, versionID: versionID, baseURL: "https://models.example.com/v1", environment: "production", now: now, want: SecretBindingNotFound},
		{name: "endpoint_mismatch", tenantID: tenantID, versionID: versionID, baseURL: "https://models.example.com/v2", environment: "production", now: now, want: SecretBindingEndpointMismatch},
		{name: "invalid_endpoint", tenantID: tenantID, versionID: versionID, baseURL: "http://models.example.com/v1", environment: "production", now: now, want: SecretBindingEndpointMismatch},
		{name: "environment_mismatch", tenantID: tenantID, versionID: versionID, baseURL: "https://models.example.com/v1", environment: "staging", now: now, want: SecretBindingEnvironmentMismatch},
		{name: "expired", tenantID: tenantID, versionID: versionID, baseURL: "https://models.example.com/v1", environment: "production", now: expires, want: SecretBindingExpired},
	}
	for _, tc := range statusCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := catalog.LookupBinding(uuid.MustParse(tc.tenantID), uuid.MustParse(tc.versionID), tc.baseURL, tc.environment, tc.now)
			if tc.want == SecretBindingOK {
				if err != nil {
					t.Fatalf("LookupBinding error = %v", err)
				}
				return
			}
			if err == nil || err.Status != tc.want {
				t.Fatalf("LookupBinding status = %v, want %v", err, tc.want)
			}
		})
	}

	revokedRaw := credentialManifest(t, root, []map[string]any{{
		"version_id":  versionID,
		"tenant_id":   tenantID,
		"base_url":    "https://models.example.com/v1",
		"environment": "production",
		"expires_at":  expires.Format(time.RFC3339),
		"revoked":     true,
	}})
	revoked, err := DecodeSecretManifest(root, revokedRaw)
	if err != nil {
		t.Fatalf("DecodeSecretManifest revoked: %v", err)
	}
	if _, err := revoked.LookupBinding(uuid.MustParse(tenantID), uuid.MustParse(versionID), "https://models.example.com/v1", "production", now); err == nil || err.Status != SecretBindingRevoked {
		t.Fatalf("revoked status = %v, want revoked", err)
	}
}

func TestDecodeSecretManifestRejectsUnsafeAndMalformedInput(t *testing.T) {
	root := credentialTestRoot(t)
	tenantID := uuid.NewString()
	versionID := uuid.NewString()
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	valid := validCredentialEntry(tenantID, versionID, "https://models.example.com/v1", "production", expires)

	rootFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(rootFile, []byte("x"), 0o600); err != nil {
		t.Fatalf("write root file: %v", err)
	}
	symlinkRoot := filepath.Join(t.TempDir(), "link-root")
	if err := os.Symlink(root, symlinkRoot); err != nil {
		t.Fatalf("symlink root: %v", err)
	}

	mutate := func(fn func(map[string]any)) []byte {
		entry := map[string]any{}
		for k, v := range valid {
			entry[k] = v
		}
		fn(entry)
		return credentialManifest(t, root, []map[string]any{entry})
	}

	cases := []struct {
		name string
		root string
		raw  []byte
	}{
		{name: "relative_root", root: "relative/root", raw: credentialManifest(t, root, []map[string]any{valid})},
		{name: "root_slash", root: "/", raw: credentialManifest(t, root, []map[string]any{valid})},
		{name: "missing_root", root: filepath.Join(t.TempDir(), "missing"), raw: credentialManifest(t, root, []map[string]any{valid})},
		{name: "root_is_file", root: rootFile, raw: credentialManifest(t, root, []map[string]any{valid})},
		{name: "root_is_symlink", root: symlinkRoot, raw: credentialManifest(t, root, []map[string]any{valid})},
		{name: "empty_manifest", root: root, raw: []byte("  ")},
		{name: "unknown_field", root: root, raw: []byte(`{"versions":[],"extra":1}`)},
		{name: "trailing_content", root: root, raw: []byte(`{"versions":[]} {}`)},
		{name: "missing_versions", root: root, raw: []byte(`{}`)},
		{name: "null_versions", root: root, raw: []byte(`{"versions":null}`)},
		{name: "invalid_version_id", root: root, raw: mutate(func(e map[string]any) { e["version_id"] = "not-a-uuid" })},
		{name: "uppercase_version_id", root: root, raw: mutate(func(e map[string]any) { e["version_id"] = strings.ToUpper(versionID) })},
		{name: "invalid_tenant_id", root: root, raw: mutate(func(e map[string]any) { e["tenant_id"] = uuid.NewString() + "x" })},
		{name: "non_canonical_base_url_slash", root: root, raw: mutate(func(e map[string]any) { e["base_url"] = "https://models.example.com/v1/" })},
		{name: "non_canonical_base_url_case", root: root, raw: mutate(func(e map[string]any) { e["base_url"] = "https://Models.Example.com/v1" })},
		{name: "base_url_private", root: root, raw: mutate(func(e map[string]any) { e["base_url"] = "https://10.0.0.5/v1" })},
		{name: "base_url_http", root: root, raw: mutate(func(e map[string]any) { e["base_url"] = "http://models.example.com/v1" })},
		{name: "invalid_environment", root: root, raw: mutate(func(e map[string]any) { e["environment"] = "" })},
		{name: "invalid_expires_at", root: root, raw: mutate(func(e map[string]any) { e["expires_at"] = "tomorrow" })},
		{name: "duplicate_version_id", root: root, raw: credentialManifest(t, root, []map[string]any{valid, valid})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			catalog, err := DecodeSecretManifest(tc.root, tc.raw)
			if err == nil {
				t.Fatalf("DecodeSecretManifest accepted unsafe input: %+v", catalog)
			}
		})
	}
}

func TestSecretCatalogResolveSecretHardening(t *testing.T) {
	root := credentialTestRoot(t)
	tenantID := uuid.NewString()
	versionID := uuid.NewString()
	secret := "sk-credential-unit-test-" + uuid.NewString()[:8]
	writeCredentialFile(t, root, tenantID, versionID, 0o600, []byte(secret+"\r\n"))
	catalog, err := DecodeSecretManifest(root, credentialManifest(t, root, nil))
	if err != nil {
		t.Fatalf("DecodeSecretManifest: %v", err)
	}
	tenantUUID, versionUUID := uuid.MustParse(tenantID), uuid.MustParse(versionID)

	got, err := catalog.ResolveSecret(context.Background(), tenantUUID, versionUUID)
	if err != nil {
		t.Fatalf("ResolveSecret: %v", err)
	}
	if got != secret {
		t.Fatalf("ResolveSecret = %q, want trimmed secret", got)
	}

	t.Run("missing", func(t *testing.T) {
		if _, err := catalog.ResolveSecret(context.Background(), tenantUUID, uuid.New()); err == nil {
			t.Fatal("missing file resolved")
		}
	})
	t.Run("nil_uuid", func(t *testing.T) {
		if _, err := catalog.ResolveSecret(context.Background(), uuid.Nil, versionUUID); err == nil {
			t.Fatal("nil tenant resolved")
		}
		if _, err := catalog.ResolveSecret(context.Background(), tenantUUID, uuid.Nil); err == nil {
			t.Fatal("nil version resolved")
		}
	})

	cases := []struct {
		name  string
		setup func(t *testing.T, root string) (tenant, version string)
	}{
		{
			name: "symlink_file",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				target := writeCredentialFile(t, root, tid, uuid.NewString(), 0o600, []byte("sk-target"))
				dir := filepath.Join(root, tid)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				if err := os.Symlink(target, filepath.Join(dir, vid)); err != nil {
					t.Fatalf("symlink: %v", err)
				}
				return tid, vid
			},
		},
		{
			name: "symlink_tenant_dir",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				realTenant := uuid.NewString()
				writeCredentialFile(t, root, realTenant, vid, 0o600, []byte("sk-target"))
				if err := os.Symlink(filepath.Join(root, realTenant), filepath.Join(root, tid)); err != nil {
					t.Fatalf("symlink tenant dir: %v", err)
				}
				return tid, vid
			},
		},
		{
			name: "broad_permissions",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				writeCredentialFile(t, root, tid, vid, 0o644, []byte("sk-target"))
				return tid, vid
			},
		},
		{
			name: "owner_write_only",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				writeCredentialFile(t, root, tid, vid, 0o200, []byte("sk-target"))
				return tid, vid
			},
		},
		{
			name: "empty_file",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				writeCredentialFile(t, root, tid, vid, 0o600, nil)
				return tid, vid
			},
		},
		{
			name: "blank_secret",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				writeCredentialFile(t, root, tid, vid, 0o600, []byte(" \r\n"))
				return tid, vid
			},
		},
		{
			name: "oversize_file",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				writeCredentialFile(t, root, tid, vid, 0o600, []byte(strings.Repeat("a", MaxSecretFileBytes+1)))
				return tid, vid
			},
		},
		{
			name: "directory_at_version_path",
			setup: func(t *testing.T, root string) (string, string) {
				tid, vid := uuid.NewString(), uuid.NewString()
				dir := filepath.Join(root, tid, vid)
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				return tid, vid
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseRoot := credentialTestRoot(t)
			tid, vid := tc.setup(t, caseRoot)
			caseCatalog, err := DecodeSecretManifest(caseRoot, credentialManifest(t, caseRoot, nil))
			if err != nil {
				t.Fatalf("DecodeSecretManifest: %v", err)
			}
			if _, err := caseCatalog.ResolveSecret(context.Background(), uuid.MustParse(tid), uuid.MustParse(vid)); err == nil {
				t.Fatal("unsafe credential file was resolved")
			} else if strings.Contains(err.Error(), "sk-target") || strings.Contains(err.Error(), caseRoot) {
				t.Fatalf("error leaked secret or path: %v", err)
			}
		})
	}
}

func TestLoadSecretCatalogFromEnvFailsClosed(t *testing.T) {
	t.Setenv(EnvModelAPISecretRoot, "")
	t.Setenv(EnvModelAPISecretManifest, "")
	if _, err := LoadSecretCatalogFromEnv(); err == nil {
		t.Fatal("missing deployment configuration loaded")
	}

	root := credentialTestRoot(t)
	tenantID := uuid.NewString()
	versionID := uuid.NewString()
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	manifestPath := filepath.Join(t.TempDir(), "manifest.json")
	raw := credentialManifest(t, root, []map[string]any{
		validCredentialEntry(tenantID, versionID, "https://models.example.com/v1", "production", expires),
	})
	if err := os.WriteFile(manifestPath, raw, 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	t.Setenv(EnvModelAPISecretRoot, root)
	t.Setenv(EnvModelAPISecretManifest, manifestPath)
	catalog, err := LoadSecretCatalogFromEnv()
	if err != nil {
		t.Fatalf("LoadSecretCatalogFromEnv: %v", err)
	}
	if _, err := catalog.LookupBinding(uuid.MustParse(tenantID), uuid.MustParse(versionID), "https://models.example.com/v1", "production", time.Now().UTC()); err != nil {
		t.Fatalf("loaded catalog lookup: %v", err)
	}

	t.Setenv(EnvModelAPISecretManifest, filepath.Join(t.TempDir(), "absent.json"))
	if _, err := LoadSecretCatalogFromEnv(); err == nil {
		t.Fatal("missing manifest loaded")
	}
}

func TestSecretCatalogProveReadableDoesNotReadPlaintext(t *testing.T) {
	root := credentialTestRoot(t)
	tenantID := uuid.NewString()
	versionID := uuid.NewString()
	secret := "sk-prove-only-" + uuid.NewString()[:8]
	writeCredentialFile(t, root, tenantID, versionID, 0o600, []byte(secret+"\n"))
	catalog, err := DecodeSecretManifest(root, credentialManifest(t, root, nil))
	if err != nil {
		t.Fatalf("DecodeSecretManifest: %v", err)
	}
	tenantUUID, versionUUID := uuid.MustParse(tenantID), uuid.MustParse(versionID)
	if gets := catalog.ReadCount(); gets != 0 {
		t.Fatalf("fresh catalog ReadCount = %d, want 0", gets)
	}
	if err := catalog.ProveReadable(tenantUUID, versionUUID); err != nil {
		t.Fatalf("ProveReadable valid: %v", err)
	}
	if gets := catalog.ReadCount(); gets != 0 {
		t.Fatalf("ProveReadable read count = %d, want 0", gets)
	}
	got, err := catalog.ResolveSecret(context.Background(), tenantUUID, versionUUID)
	if err != nil {
		t.Fatalf("ResolveSecret: %v", err)
	}
	if got != secret {
		t.Fatalf("ResolveSecret = %q, want secret", got)
	}
	if gets := catalog.ReadCount(); gets != 1 {
		t.Fatalf("ResolveSecret read count = %d, want 1", gets)
	}
	if err := catalog.ProveReadable(tenantUUID, versionUUID); err != nil {
		t.Fatalf("ProveReadable after send: %v", err)
	}
	if gets := catalog.ReadCount(); gets != 1 {
		t.Fatalf("ProveReadable after send changed read count to %d, want 1", gets)
	}

	// Missing, symlinked and over-permissive files fail the proof without
	// reading plaintext.
	missingUUID := uuid.New()
	if err := catalog.ProveReadable(tenantUUID, missingUUID); err == nil {
		t.Fatal("ProveReadable accepted a missing file")
	}
	if gets := catalog.ReadCount(); gets != 1 {
		t.Fatalf("missing proof read count = %d, want 1", gets)
	}
	linkRoot := credentialTestRoot(t)
	linkTenant := uuid.NewString()
	linkVersion := uuid.NewString()
	target := writeCredentialFile(t, linkRoot, linkTenant, uuid.NewString(), 0o600, []byte(secret+"\n"))
	tenantDir := filepath.Join(linkRoot, linkTenant)
	if err := os.MkdirAll(tenantDir, 0o700); err != nil {
		t.Fatalf("mkdir link tenant dir: %v", err)
	}
	if err := os.Symlink(target, filepath.Join(tenantDir, linkVersion)); err != nil {
		t.Fatalf("symlink credential: %v", err)
	}
	linkCatalog, err := DecodeSecretManifest(linkRoot, credentialManifest(t, linkRoot, nil))
	if err != nil {
		t.Fatalf("DecodeSecretManifest link: %v", err)
	}
	if err := linkCatalog.ProveReadable(uuid.MustParse(linkTenant), uuid.MustParse(linkVersion)); err == nil {
		t.Fatal("ProveReadable accepted a symlink")
	}
	if gets := linkCatalog.ReadCount(); gets != 0 {
		t.Fatalf("symlink proof read count = %d, want 0", gets)
	}
	broadRoot := credentialTestRoot(t)
	broadTenant := uuid.NewString()
	broadVersion := uuid.NewString()
	writeCredentialFile(t, broadRoot, broadTenant, broadVersion, 0o644, []byte(secret+"\n"))
	broadCatalog, err := DecodeSecretManifest(broadRoot, credentialManifest(t, broadRoot, nil))
	if err != nil {
		t.Fatalf("DecodeSecretManifest broad: %v", err)
	}
	if err := broadCatalog.ProveReadable(uuid.MustParse(broadTenant), uuid.MustParse(broadVersion)); err == nil {
		t.Fatal("ProveReadable accepted broad file permissions")
	}
	if gets := broadCatalog.ReadCount(); gets != 0 {
		t.Fatalf("broad proof read count = %d, want 0", gets)
	}
}
