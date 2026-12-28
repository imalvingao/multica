package collabimport

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/multica-ai/multica/server/internal/collabv1"
)

func TestParseInputsPauseBeforeWrites(t *testing.T) {
	ids := newFixtureIDs("unit-pause")
	sample := baseSample()
	manifest := baseManifest(ids)
	manifest.SampleSHA256 = ""
	manifestBytes := rawManifestBytes(t, manifest)
	sampleBytes := rawSampleBytes(t, sample)

	cases := []struct {
		name            string
		manifestPresent bool
		samplePresent   bool
		manifest        []byte
		sample          []byte
		wantReason      string
		wantBlocking    string
	}{
		{name: "missing sample", manifestPresent: true, samplePresent: false, manifest: manifestBytes, wantReason: PauseMissingSample},
		{name: "missing manifest", manifestPresent: false, samplePresent: true, sample: sampleBytes, wantReason: PauseMissingManifest},
		{name: "empty authorized", manifestPresent: true, samplePresent: true, manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Authorized = nil }), sample: sampleBytes, wantReason: PauseMissingAuthorization},
		{name: "missing approved_by", manifestPresent: true, samplePresent: true, manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.ApprovedBy = " " }), sample: sampleBytes, wantReason: PauseMissingAuthorization, wantBlocking: "approved_by"},
		{name: "missing approved_at", manifestPresent: true, samplePresent: true, manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.ApprovedAt = "" }), sample: sampleBytes, wantReason: PauseMissingAuthorization, wantBlocking: "approved_at"},
		{name: "missing authorization_ref", manifestPresent: true, samplePresent: true, manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.AuthorizationRef = "" }), sample: sampleBytes, wantReason: PauseMissingAuthorization, wantBlocking: "authorization_ref"},
		{name: "missing backup_ref", manifestPresent: true, samplePresent: true, manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.BackupRef = "" }), sample: sampleBytes, wantReason: PauseMissingAuthorization, wantBlocking: "backup_ref"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := ParseInputs(tc.manifest, tc.sample, tc.manifestPresent, tc.samplePresent)
			if !in.Paused {
				t.Fatalf("expected paused inputs")
			}
			if in.PauseReason != tc.wantReason {
				t.Fatalf("pause reason = %q, want %q", in.PauseReason, tc.wantReason)
			}
			if tc.wantBlocking != "" && !strings.Contains(strings.Join(in.Blocking, "; "), tc.wantBlocking) {
				t.Fatalf("blocking issues %v do not mention %q", in.Blocking, tc.wantBlocking)
			}
			rep, _ := (&Service{}).earlyReport(in)
			if rep.Status != StatusPaused || rep.PauseReason != tc.wantReason {
				t.Fatalf("early report status=%q pause=%q", rep.Status, rep.PauseReason)
			}
		})
	}
}

func mutateManifestRaw(t *testing.T, base *AuthorizationManifest, mutate func(*AuthorizationManifest)) []byte {
	t.Helper()
	cp := *base
	mutate(&cp)
	return rawManifestBytes(t, &cp)
}

func TestParseInputsStrictValidation(t *testing.T) {
	ids := newFixtureIDs("unit-validate")
	sample := baseSample()
	manifest := baseManifest(ids)
	manifest.SampleSHA256 = ""
	sampleBytes := rawSampleBytes(t, sample)
	manifestBytes := rawManifestBytes(t, manifest)

	cases := []struct {
		name       string
		manifest   []byte
		sample     []byte
		wantSubstr string
	}{
		{name: "manifest unknown field", manifest: []byte(strings.Replace(string(manifestBytes), `{`, `{"unexpected":true,`, 1)), sample: sampleBytes, wantSubstr: "unknown field unexpected"},
		{name: "sample unknown field", manifest: manifestBytes, sample: []byte(strings.Replace(string(sampleBytes), `{`, `{"unexpected":true,`, 1)), wantSubstr: "unknown field unexpected"},
		{name: "manifest malformed", manifest: []byte("{not-json"), sample: sampleBytes, wantSubstr: "manifest:"},
		{name: "manifest wrong format", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Format = "other" }), sample: sampleBytes, wantSubstr: "manifest.format"},
		{name: "sample wrong format", manifest: manifestBytes, sample: mutateSampleRaw(t, sample, func(s *Sample) { s.Format = "other" }), wantSubstr: "sample.format"},
		{name: "source mismatch", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Source = "another-source" }), sample: sampleBytes, wantSubstr: "must match"},
		{name: "missing batch", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Batch = "" }), sample: sampleBytes, wantSubstr: "batch is required"},
		{name: "invalid operator uuid", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.OperatorUserID = "not-a-uuid" }), sample: sampleBytes, wantSubstr: "operator_user_id"},
		{name: "invalid tenant uuid", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Target.TenantID = "bad" }), sample: sampleBytes, wantSubstr: "tenant_id"},
		{name: "missing default tenant old id", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Target.DefaultTenantOldID = "" }), sample: sampleBytes, wantSubstr: "default_tenant_old_id"},
		{name: "invalid approved_at", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.ApprovedAt = "2026/12/27" }), sample: sampleBytes, wantSubstr: "approved_at"},
		{name: "sample checksum mismatch", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.SampleSHA256 = strings.Repeat("a", 64) }), sample: sampleBytes, wantSubstr: "does not match manifest.sample_sha256"},
		{name: "duplicate authorization", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Authorized = append(m.Authorized, m.Authorized[0]) }), sample: sampleBytes, wantSubstr: "duplicate authorization"},
		{name: "resolution invalid kind", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) {
			m.Resolutions = append(m.Resolutions, Resolution{Kind: "bogus", OldID: "x", Action: "exclude"})
		}), sample: sampleBytes, wantSubstr: "resolutions[1]"},
		{name: "resolution invalid action", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) {
			m.Resolutions = append(m.Resolutions, Resolution{Kind: "project", OldID: "legacy-proj-1", Action: "guess"})
		}), sample: sampleBytes, wantSubstr: "action must be map or exclude"},
		{name: "resolution map missing id", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) {
			m.Resolutions = append(m.Resolutions, Resolution{Kind: "project", OldID: "legacy-proj-1", Action: "map"})
		}), sample: sampleBytes, wantSubstr: "map requires a canonical UUID"},
		{name: "workspace mapping invalid uuid", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Target.Workspaces[0].WorkspaceID = "nope" }), sample: sampleBytes, wantSubstr: "workspaces[0]"},
		{name: "project mapping missing workspace old id", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Target.Projects[0].WorkspaceOldID = "" }), sample: sampleBytes, wantSubstr: "projects[0]"},
		{name: "user mapping invalid uuid", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.Users[0].UserID = "nope" }), sample: sampleBytes, wantSubstr: "users[0]"},
		{name: "invalid role map target", manifest: mutateManifestRaw(t, manifest, func(m *AuthorizationManifest) { m.RoleMap["legacy_product"] = "Invalid Role" }), sample: sampleBytes, wantSubstr: "role_map"},
		{name: "duplicate source old id", manifest: manifestBytes, sample: mutateSampleRaw(t, sample, func(s *Sample) { s.Requirements = append(s.Requirements, s.Requirements[0]) }), wantSubstr: "duplicate source old_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := ParseInputs(tc.manifest, tc.sample, true, true)
			if in.Paused {
				t.Fatalf("validation failure should block, not pause (reason=%s)", in.PauseReason)
			}
			if len(in.Blocking) == 0 {
				t.Fatalf("expected blocking issues")
			}
			if !strings.Contains(strings.Join(in.Blocking, "; "), tc.wantSubstr) {
				t.Fatalf("blocking issues %v do not contain %q", in.Blocking, tc.wantSubstr)
			}
			rep, _ := (&Service{}).earlyReport(in)
			if rep.Status != StatusBlocked {
				t.Fatalf("early report status = %q, want blocked", rep.Status)
			}
		})
	}
}

func mutateSampleRaw(t *testing.T, base *Sample, mutate func(*Sample)) []byte {
	t.Helper()
	cp := *base
	cp.Teams = append([]SourceTeam(nil), base.Teams...)
	cp.Requirements = append([]SourceRequirement(nil), base.Requirements...)
	cp.Edges = append([]SourceEdge(nil), base.Edges...)
	cp.Files = append([]SourceFile(nil), base.Files...)
	mutate(&cp)
	return rawSampleBytes(t, &cp)
}

func TestLoadInputsFromFiles(t *testing.T) {
	ids := newFixtureIDs("unit-load")
	sample := baseSample()
	manifest := baseManifest(ids)
	sampleBytes := rawSampleBytes(t, sample)
	sum := sha256Hex(sampleBytes)
	manifest.SampleSHA256 = sum
	manifestBytes := rawManifestBytes(t, manifest)

	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "manifest.json")
	samplePath := filepath.Join(dir, "sample.json")
	if err := os.WriteFile(manifestPath, manifestBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(samplePath, sampleBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	in := LoadInputs(manifestPath, samplePath)
	if in.Paused || len(in.Blocking) > 0 {
		t.Fatalf("valid files should load: paused=%v blocking=%v", in.Paused, in.Blocking)
	}
	if in.ManifestSHA256 == "" || in.SampleSHA256 != sum {
		t.Fatalf("unexpected digests manifest=%q sample=%q", in.ManifestSHA256, in.SampleSHA256)
	}

	if got := LoadInputs(manifestPath, ""); !got.Paused || got.PauseReason != PauseMissingSample {
		t.Fatalf("empty sample path should pause: paused=%v reason=%q", got.Paused, got.PauseReason)
	}
	if got := LoadInputs(manifestPath, filepath.Join(dir, "missing.json")); !got.Paused || got.PauseReason != PauseMissingSample {
		t.Fatalf("missing sample file should pause: paused=%v reason=%q", got.Paused, got.PauseReason)
	}
	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := LoadInputs(manifestPath, empty); !got.Paused || got.PauseReason != PauseMissingSample {
		t.Fatalf("empty sample file should pause: paused=%v reason=%q", got.Paused, got.PauseReason)
	}
	if got := LoadInputs("", samplePath); !got.Paused || got.PauseReason != PauseMissingManifest {
		t.Fatalf("missing manifest should pause: paused=%v reason=%q", got.Paused, got.PauseReason)
	}
}

func sha256Hex(data []byte) string {
	sum := sha256Bytes(data)
	return sum
}

func TestIDsAreDeterministicAndDistinct(t *testing.T) {
	tenant := "11111111-1111-4111-8111-111111111111"
	a := ObjectID(tenant, "src", KindRequirement, "r1")
	b := ObjectID(tenant, "src", KindRequirement, "r1")
	c := ObjectID(tenant, "src", KindRequirement, "r2")
	d := ObjectID(tenant, "src", KindTeam, "r1")
	e := ObjectID("22222222-2222-4222-8222-222222222222", "src", KindRequirement, "r1")
	if a != b {
		t.Fatalf("ObjectID not deterministic: %s != %s", a, b)
	}
	if a == c || a == d || a == e {
		t.Fatalf("ObjectID collision across kind/old id/tenant")
	}
	if !validCanonicalUUID(a) {
		t.Fatalf("ObjectID %q is not canonical uuid", a)
	}
	if RunID(tenant, "src", "b1") != RunID(tenant, "src", "b1") || RunID(tenant, "src", "b1") == RunID(tenant, "src", "b2") {
		t.Fatalf("RunID deterministic/distinct check failed")
	}
}

func TestMapRoleAndResolutions(t *testing.T) {
	ids := newFixtureIDs("unit-map")
	in := newTestInputs(t, ids, nil, nil)
	target := testTargetState(in)
	e := newEngine(t.Context(), nil, in, target, time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC), false, false)

	if role, ok := e.mapRole("legacy_product"); !ok || role != "product_manager" {
		t.Fatalf("mapRole(legacy_product) = %q, %v", role, ok)
	}
	if role, ok := e.mapRole("legacy_mystery"); ok {
		t.Fatalf("unknown role must not map, got %q", role)
	}
	if role, ok := e.mapRole(""); ok {
		t.Fatalf("empty role must not map, got %q", role)
	}

	if scope, reason, _ := e.resolveScope(nil); reason != "" || scope.Kind != "tenant" || scope.TenantID != ids.TenantID {
		t.Fatalf("nil scope_ref should resolve to tenant, got %+v reason=%q", scope, reason)
	}
	wsScope := collabv1.Scope{Kind: collabv1.ScopeKindWorkspace, TenantID: ids.TenantID, WorkspaceID: ids.WorkspaceID}
	projScope := collabv1.Scope{Kind: collabv1.ScopeKindProject, TenantID: ids.TenantID, WorkspaceID: ids.WorkspaceID, ProjectID: ids.ProjectID}
	e.orgScope["legacy-team-ws"] = wsScope
	e.orgScope["legacy-team-proj"] = projScope
	if scope, reason, _ := e.resolveBindingScope(nil, "legacy-team-ws"); reason != "" || scope != wsScope {
		t.Fatalf("binding without scope_ref must inherit workspace team scope, got %+v reason=%q", scope, reason)
	}
	if scope, reason, _ := e.resolveBindingScope(nil, "legacy-team-proj"); reason != "" || scope != projScope {
		t.Fatalf("binding without scope_ref must inherit project team scope, got %+v reason=%q", scope, reason)
	}
	if scope, reason, _ := e.resolveBindingScope(nil, "legacy-team-missing"); reason != "" || scope.Kind != collabv1.ScopeKindTenant || scope.TenantID != ids.TenantID {
		t.Fatalf("missing team scope fallback = %+v reason=%q", scope, reason)
	}
	if scope, reason, _ := e.resolveBindingScope(&SourceScopeRef{Kind: "project", ProjectOldID: testProjectOldID}, "legacy-team-ws"); reason != "" || scope.Kind != collabv1.ScopeKindProject || scope.ProjectID != ids.ProjectID {
		t.Fatalf("explicit binding scope_ref should resolve normally, got %+v reason=%q", scope, reason)
	}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "tenant", TenantOldID: "other-tenant"}); reason != QuarantineScopeConflict {
		t.Fatalf("unknown tenant_old_id reason = %q", reason)
	}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "workspace", WorkspaceOldID: "missing"}); reason != QuarantineScopeUnmapped {
		t.Fatalf("unmapped workspace reason = %q", reason)
	}
	// Ambiguity and administrator resolution for workspace mappings.
	e.target.workspaceOldToID[testWorkspaceOldID] = []string{ids.WorkspaceID, ids.Project2ID}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "workspace", WorkspaceOldID: testWorkspaceOldID}); reason != QuarantineScopeAmbiguous {
		t.Fatalf("ambiguous workspace reason = %q", reason)
	}
	e.auth.resolutions[importOldKey("workspace", testWorkspaceOldID)] = Resolution{Kind: "workspace", OldID: testWorkspaceOldID, Action: "map", WorkspaceID: ids.WorkspaceID}
	if scope, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "workspace", WorkspaceOldID: testWorkspaceOldID}); reason != "" || scope.WorkspaceID != ids.WorkspaceID {
		t.Fatalf("resolved workspace = %+v reason=%q", scope, reason)
	}
	e.auth.resolutions[importOldKey("workspace", testWorkspaceOldID)] = Resolution{Kind: "workspace", OldID: testWorkspaceOldID, Action: "map", WorkspaceID: ids.User4}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "workspace", WorkspaceOldID: testWorkspaceOldID}); reason != QuarantineScopeConflict {
		t.Fatalf("unverified workspace resolution reason = %q", reason)
	}
	e.target.workspaceOldToID[testWorkspaceOldID] = []string{ids.WorkspaceID}

	// Project ambiguity, mismatch and resolution.
	e.target.projectOldToID[testProjectOldID] = []string{ids.ProjectID, ids.Project2ID}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "project", ProjectOldID: testProjectOldID}); reason != QuarantineScopeAmbiguous {
		t.Fatalf("ambiguous project reason = %q", reason)
	}
	e.auth.resolutions[importOldKey("project", testProjectOldID)] = Resolution{Kind: "project", OldID: testProjectOldID, Action: "map", ProjectID: ids.ProjectID}
	scope, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "project", ProjectOldID: testProjectOldID})
	if reason != "" || scope.ProjectID != ids.ProjectID || scope.WorkspaceID != ids.WorkspaceID {
		t.Fatalf("resolved project scope = %+v reason=%q", scope, reason)
	}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "project", ProjectOldID: testProjectOldID, WorkspaceOldID: "other-ws"}); reason != QuarantineScopeConflict {
		t.Fatalf("project workspace mismatch reason = %q", reason)
	}
	if _, reason, _ := e.resolveScope(&SourceScopeRef{Kind: "unknown"}); reason != QuarantineScopeConflict {
		t.Fatalf("unsupported scope kind reason = %q", reason)
	}

	// User mappings: unmapped, ambiguous, resolution, not found, not member.
	if _, reason, _ := e.resolveUser("legacy-missing"); reason != QuarantineUserUnmapped {
		t.Fatalf("unmapped user reason = %q", reason)
	}
	e.target.userOldToID["legacy-user-1"] = []string{ids.User1, ids.User2}
	if _, reason, _ := e.resolveUser("legacy-user-1"); reason != QuarantineUserAmbiguous {
		t.Fatalf("ambiguous user reason = %q", reason)
	}
	e.auth.resolutions[importOldKey("user", "legacy-user-1")] = Resolution{Kind: "user", OldID: "legacy-user-1", Action: "map", UserID: ids.User1}
	if userID, reason, _ := e.resolveUser("legacy-user-1"); reason != "" || userID != ids.User1 {
		t.Fatalf("resolved user = %q reason=%q", userID, reason)
	}
	e.target.userOldToID[testWorkspaceOldID] = nil
	e.target.userOldToID["legacy-gone"] = []string{ids.User4}
	if _, reason, _ := e.resolveUser("legacy-gone"); reason != QuarantineUserNotFound && reason != QuarantineUserNotMember {
		t.Fatalf("missing/inactive member user reason = %q", reason)
	}
	e.target.validUsers[ids.User4] = true
	e.target.userOldToID["legacy-gone"] = []string{ids.User4}
	if _, reason, _ := e.resolveUser("legacy-gone"); reason != QuarantineUserNotMember {
		t.Fatalf("non-member user reason = %q", reason)
	}
}

func testTargetState(in *Inputs) targetState {
	m := in.Manifest
	ts := targetState{
		tenantID:            m.Target.TenantID,
		operatorID:          m.OperatorUserID,
		workspaceOldToID:    map[string][]string{},
		projectOldToID:      map[string][]string{},
		projectWorkspaceID:  map[string]string{},
		projectWorkspaceOld: map[string]string{},
		userOldToID:         map[string][]string{},
		validWorkspaces:     map[string]bool{},
		validProjects:       map[string]bool{},
		validUsers:          map[string]bool{},
		memberUsers:         map[string]bool{},
	}
	for _, w := range m.Target.Workspaces {
		ts.workspaceOldToID[w.OldID] = append(ts.workspaceOldToID[w.OldID], w.WorkspaceID)
		ts.validWorkspaces[w.WorkspaceID] = true
	}
	for _, p := range m.Target.Projects {
		ts.projectOldToID[p.OldID] = append(ts.projectOldToID[p.OldID], p.ProjectID)
		ts.projectWorkspaceOld[p.ProjectID] = p.WorkspaceOldID
		for _, w := range m.Target.Workspaces {
			if w.OldID == p.WorkspaceOldID {
				ts.projectWorkspaceID[p.ProjectID] = w.WorkspaceID
			}
		}
		ts.validProjects[p.ProjectID] = true
	}
	for _, u := range m.Users {
		ts.userOldToID[u.OldID] = append(ts.userOldToID[u.OldID], u.UserID)
		ts.validUsers[u.UserID] = true
		ts.memberUsers[u.UserID] = true
	}
	return ts
}

func TestAuthorizationView(t *testing.T) {
	ids := newFixtureIDs("unit-authview")
	manifest := baseManifest(ids)
	manifest.Resolutions = append(manifest.Resolutions, Resolution{Kind: "project", OldID: testProjectOldID, Action: "map", ProjectID: ids.ProjectID})
	v := newAuthorizationView(manifest)
	if v.isAuthorized(KindRequirement, "legacy-req-4") {
		t.Fatalf("excluded requirement must not be authorized")
	}
	if v.isAuthorized(KindRequirement, "legacy-req-3") {
		t.Fatalf("unlisted requirement must not be authorized")
	}
	if !v.isAuthorized(KindRequirement, "legacy-req-1") {
		t.Fatalf("listed requirement must be authorized")
	}
	if v.excluded[importOldKey(KindRequirement, "legacy-req-4")] != true {
		t.Fatalf("exclusion not indexed")
	}
	if _, ok := v.resolutions[importOldKey("project", testProjectOldID)]; !ok {
		t.Fatalf("project resolution not indexed")
	}
	idx := buildSourceIndex(baseSample())
	if got := v.authorizedCount(idx, KindRequirement); got != 2 {
		t.Fatalf("authorized requirements = %d, want 2", got)
	}
	if got := v.excludedCount(idx, KindRequirement); got != 1 {
		t.Fatalf("excluded requirements = %d, want 1", got)
	}
}

func TestContentTypeCompatible(t *testing.T) {
	cases := []struct {
		declared string
		detected string
		want     bool
	}{
		{"text/plain", "text/plain; charset=utf-8", true},
		{"application/json", "text/plain; charset=utf-8", true},
		{"application/octet-stream", "application/pdf", true},
		{"application/octet-stream", "text/plain; charset=utf-8", true},
		{"application/octet-stream", "text/xml; charset=utf-8", false},
		{"application/octet-stream", "application/xml", false},
		{"application/octet-stream", "image/svg+xml", false},
		{"image/png", "image/png", true},
		{"image/png", "text/plain; charset=utf-8", false},
		{"image/svg+xml", "text/plain; charset=utf-8", false},
		{"image/svg+xml; charset=utf-8", "image/svg+xml", false},
		{"text/plain", "image/svg+xml", false},
		{"application/xml", "text/xml; charset=utf-8", true},
		{"text/plain", "text/xml; charset=utf-8", false},
		{"text/plain", "application/octet-stream", false},
		{"", "text/plain", false},
	}
	for _, tc := range cases {
		if got := contentTypeCompatible(tc.declared, tc.detected); got != tc.want {
			t.Errorf("contentTypeCompatible(%q, %q) = %v, want %v", tc.declared, tc.detected, got, tc.want)
		}
	}
}

func encodeUTF16(s string, order binary.ByteOrder, bom bool) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, 0, (len(units)+1)*2)
	add := func(unit uint16) {
		var b [2]byte
		order.PutUint16(b[:], unit)
		out = append(out, b[:]...)
	}
	if bom {
		add(0xFEFF)
	}
	for _, unit := range units {
		add(unit)
	}
	return out
}

func encodeUTF32(s string, order binary.ByteOrder, bom bool) []byte {
	runes := []rune(s)
	out := make([]byte, 0, (len(runes)+1)*4)
	add := func(cp uint32) {
		var b [4]byte
		order.PutUint32(b[:], cp)
		out = append(out, b[:]...)
	}
	if bom {
		add(0xFEFF)
	}
	for _, r := range runes {
		add(uint32(r))
	}
	return out
}

func TestLooksLikeSVGContent(t *testing.T) {
	svg := `<?xml version="1.0" encoding="UTF-16"?><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`
	svgLE := strings.Replace(svg, `encoding="UTF-16"`, `encoding="UTF-16LE"`, 1)
	svgBE := strings.Replace(svg, `encoding="UTF-16"`, `encoding="UTF-16BE"`, 1)
	prefixedSVG := `<?xml version="1.0" encoding="UTF-16"?><s:svg xmlns:s="http://www.w3.org/2000/svg"><s:script>alert(1)</s:script></s:svg>`
	plainText := "Synthetic legacy requirement attachment.\n"
	cases := []struct {
		name string
		data []byte
		want bool
	}{
		{"plain svg root", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`), true},
		{"bom declaration comment", []byte("\xef\xbb\xbf  <?xml version=\"1.0\"?>\n<!-- diagram -->\n<svg xmlns=\"http://www.w3.org/2000/svg\"></svg>"), true},
		{"prefixed svg root", []byte(`<svg:svg xmlns:svg="http://www.w3.org/2000/svg"><svg:script>alert(1)</svg:script></svg:svg>`), true},
		{"arbitrary prefix svg namespace", []byte(`<s:svg xmlns:s="http://www.w3.org/2000/svg"></s:svg>`), true},
		{"svg doctype", []byte(`<!DOCTYPE svg PUBLIC "-//W3C//DTD SVG 1.1//EN" "http://www.w3.org/Graphics/SVG/1.1/DTD/svg11.dtd"><root></root>`), true},
		{"malformed svg markup", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><unclosed`), true},
		{"utf16le bom svg", encodeUTF16(svg, binary.LittleEndian, true), true},
		{"utf16be bom svg", encodeUTF16(svg, binary.BigEndian, true), true},
		{"utf16le no bom svg", encodeUTF16(svg, binary.LittleEndian, false), true},
		{"utf16be no bom svg", encodeUTF16(svg, binary.BigEndian, false), true},
		{"utf16le declared encoding svg", encodeUTF16(svgLE, binary.LittleEndian, true), true},
		{"utf16be declared encoding svg", encodeUTF16(svgBE, binary.BigEndian, true), true},
		{"utf16le prefixed svg", encodeUTF16(prefixedSVG, binary.LittleEndian, true), true},
		{"utf16be prefixed svg", encodeUTF16(prefixedSVG, binary.BigEndian, true), true},
		{"utf32le bom svg", encodeUTF32(svg, binary.LittleEndian, true), true},
		{"utf32be bom svg", encodeUTF32(svg, binary.BigEndian, true), true},
		{"utf32le no bom svg", encodeUTF32(svg, binary.LittleEndian, false), true},
		{"utf32be no bom svg", encodeUTF32(svg, binary.BigEndian, false), true},
		{"plain text", []byte(plainText), false},
		{"utf16le plain text", encodeUTF16(plainText, binary.LittleEndian, true), false},
		{"utf16be plain text", encodeUTF16(plainText, binary.BigEndian, true), false},
		{"utf32le plain text", encodeUTF32(plainText, binary.LittleEndian, true), false},
		{"utf32be plain text", encodeUTF32(plainText, binary.BigEndian, true), false},
		{"html without svg", []byte(`<html><body>not svg</body></html>`), false},
		{"similar element name", []byte(`<svgification>plain text</svgification>`), false},
		{"json", []byte(`{"svg":"text"}`), false},
		{"empty", nil, false},
	}
	encoders := []struct {
		name   string
		encode func(string, bool) []byte
	}{
		{"utf16le", func(s string, bom bool) []byte { return encodeUTF16(s, binary.LittleEndian, bom) }},
		{"utf16be", func(s string, bom bool) []byte { return encodeUTF16(s, binary.BigEndian, bom) }},
		{"utf32le", func(s string, bom bool) []byte { return encodeUTF32(s, binary.LittleEndian, bom) }},
		{"utf32be", func(s string, bom bool) []byte { return encodeUTF32(s, binary.BigEndian, bom) }},
	}
	prefixes := []struct {
		name string
		text string
	}{
		{"long-comment", `<?xml version="1.0" encoding="UTF-16"?><!--` + strings.Repeat("A", 5000) + `--><svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{"long-whitespace", `<?xml version="1.0" encoding="UTF-16"?>` + strings.Repeat(" \n", 3000) + `<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`},
		{"long-comment-prefixed-root", `<?xml version="1.0" encoding="UTF-16"?><!--` + strings.Repeat("A", 5000) + `--><s:svg xmlns:s="http://www.w3.org/2000/svg"><s:script>alert(1)</s:script></s:svg>`},
	}
	for _, enc := range encoders {
		for _, bom := range []bool{false, true} {
			bomLabel := "nobom"
			if bom {
				bomLabel = "bom"
			}
			for _, prefix := range prefixes {
				data := enc.encode(prefix.text, bom)
				if len(data) <= 8192 {
					t.Fatalf("%s %s %s fixture must exceed the old 8192-byte window, got %d", enc.name, bomLabel, prefix.name, len(data))
				}
				cases = append(cases, struct {
					name string
					data []byte
					want bool
				}{enc.name + "-" + bomLabel + "-" + prefix.name, data, true})
			}
		}
	}
	longPlainText := strings.Repeat("普通文本 sample 123\n", 1200)
	for _, enc := range encoders {
		for _, bom := range []bool{false, true} {
			bomLabel := "nobom"
			if bom {
				bomLabel = "bom"
			}
			cases = append(cases, struct {
				name string
				data []byte
				want bool
			}{enc.name + "-" + bomLabel + "-long-plain-text", enc.encode(longPlainText, bom), false})
		}
	}
	for _, tc := range cases {
		if got := looksLikeSVGContent(tc.data); got != tc.want {
			t.Errorf("looksLikeSVGContent(%s) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestContentTypeCompatibleWithData(t *testing.T) {
	text := "普通文本 sample 123\n"
	encoders := []struct {
		name   string
		encode func(string, bool) []byte
	}{
		{"utf16le", func(s string, bom bool) []byte { return encodeUTF16(s, binary.LittleEndian, bom) }},
		{"utf16be", func(s string, bom bool) []byte { return encodeUTF16(s, binary.BigEndian, bom) }},
		{"utf32le", func(s string, bom bool) []byte { return encodeUTF32(s, binary.LittleEndian, bom) }},
		{"utf32be", func(s string, bom bool) []byte { return encodeUTF32(s, binary.BigEndian, bom) }},
	}
	for _, enc := range encoders {
		for _, bom := range []bool{false, true} {
			name := enc.name
			if bom {
				name += "-bom"
			} else {
				name += "-nobom"
			}
			data := enc.encode(text, bom)
			if !isUnicodeTextContent(data) {
				t.Errorf("%s: isUnicodeTextContent = false, want true", name)
			}
			if !contentTypeCompatibleWithData("text/plain", "application/octet-stream", data) {
				t.Errorf("%s: text/plain must be compatible with recognized Unicode text", name)
			}
			if !contentTypeCompatibleWithData("text/plain; charset=utf-8", "application/octet-stream", data) {
				t.Errorf("%s: parametrized text/plain must be compatible with recognized Unicode text", name)
			}
			if !contentTypeCompatibleWithData("application/octet-stream", "application/octet-stream", data) {
				t.Errorf("%s: octet-stream declaration must remain compatible", name)
			}
		}
	}
	longText := strings.Repeat("普通文本 sample 123\n", 1200)
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"long utf16le", encodeUTF16(longText, binary.LittleEndian, false)},
		{"long utf16be", encodeUTF16(longText, binary.BigEndian, true)},
		{"long utf32le", encodeUTF32(longText, binary.LittleEndian, false)},
		{"long utf32be", encodeUTF32(longText, binary.BigEndian, true)},
	} {
		if !contentTypeCompatibleWithData("text/plain", "application/octet-stream", tc.data) {
			t.Errorf("%s: long Unicode text must be compatible", tc.name)
		}
	}

	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 'I', 'H', 'D', 'R'}
	negative := []struct {
		name     string
		declared string
		detected string
		data     []byte
	}{
		{"png as text against png sniff", "text/plain", "image/png", png},
		{"png as text against octet sniff", "text/plain", "application/octet-stream", png},
		{"control bytes", "text/plain", "application/octet-stream", []byte("hello\x00world")},
		{"binary bytes", "text/plain", "application/octet-stream", []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05}},
		{"unpaired utf16 bom", "text/plain", "application/octet-stream", []byte{0xFF, 0xFE, 0x00, 0xD8, 'A', 0x00}},
		{"bom only utf32", "text/plain", "application/octet-stream", []byte{0xFF, 0xFE, 0x00, 0x00}},
		{"invalid utf32 scalar", "text/plain", "application/octet-stream", []byte{0xFF, 0xFE, 0x00, 0x00, 0x00, 0x00, 0x11, 0x00}},
		{"empty unicode text", "text/plain", "application/octet-stream", nil},
		{"xml is not relaxed", "text/xml", "application/octet-stream", encodeUTF16("<root/>", binary.LittleEndian, true)},
		{"svg declared", "text/svg", "application/octet-stream", encodeUTF16("hello", binary.LittleEndian, true)},
	}
	for _, tc := range negative {
		if contentTypeCompatibleWithData(tc.declared, tc.detected, tc.data) {
			t.Errorf("%s: contentTypeCompatibleWithData = true, want false", tc.name)
		}
	}
	if !contentTypeCompatibleWithData("image/png", "image/png", png) {
		t.Errorf("matching png declaration must remain compatible")
	}
	if !contentTypeCompatibleWithData("application/octet-stream", "image/png", png) {
		t.Errorf("octet-stream declaration must remain compatible with arbitrary binary")
	}
}

func TestReportRenderingAndFiles(t *testing.T) {
	ids := newFixtureIDs("unit-report")
	in := newTestInputs(t, ids, nil, nil)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	svc := &Service{Now: func() time.Time { return now }, BuildSHA: "build-test-sha"}
	rep := newBaseReport(svc, in)
	rep.Status = StatusApplied
	rep.RunID = RunID(ids.TenantID, testSource, testBatch)
	rep.Totals = KindCount{Kind: "total", SourceTotal: 17, AuthorizedTotal: 15, Success: 15, Created: 15}
	rep.Checks = Checks{SourceAccounting: true, AuthorizedSet: true, NoPrivilegeEscalation: true, OrphanZero: true, SampleDownload: true, RerunZeroNew: true, QuarantineZero: true, TenantPreflight: true, DBConsistent: true, Passed: true}
	rep.Quarantined = append(rep.Quarantined, QuarantineItem{Kind: KindMember, OldID: "legacy-member-unknown", Reason: QuarantineRoleUnmapped, Field: "legacy_role", Detail: "no mapping", Stage: StagePeopleRoles})
	rep.Authorization = AuthDiff{ExpectedGrants: 5, ActualGrants: 5, Passed: true}
	rep.DB = DBWindow{AppliedAt: now.Format(time.RFC3339Nano), RowsByKind: map[string]int{KindRequirement: 2}, ImportedIDs: map[string][]string{KindRequirement: {"id-1"}}, EventIDs: []string{"evt-1"}}

	jsonBytes, err := RenderJSON(rep)
	if err != nil {
		t.Fatalf("RenderJSON: %v", err)
	}
	var decoded Report
	if err := json.Unmarshal(jsonBytes, &decoded); err != nil {
		t.Fatalf("report JSON invalid: %v", err)
	}
	if decoded.Status != StatusApplied || decoded.BuildSHA != "build-test-sha" || decoded.Totals.Created != 15 {
		t.Fatalf("decoded report mismatch: %+v", decoded)
	}
	md := RenderMarkdown(rep)
	for _, want := range []string{"collab_import_report_v1", "build-test-sha", "no_privilege_escalation", "legacy-member-unknown", "role_unmapped", "evt-1"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown report missing %q", want)
		}
	}

	dir := filepath.Join(t.TempDir(), "out")
	jsonPath, mdPath, err := WriteReportFiles(rep, dir)
	if err != nil {
		t.Fatalf("WriteReportFiles: %v", err)
	}
	if filepath.Base(jsonPath) != "import-report.json" || filepath.Base(mdPath) != "import-report.md" {
		t.Fatalf("unexpected report file names %q %q", jsonPath, mdPath)
	}
	written, err := os.ReadFile(mdPath)
	if err != nil || !strings.Contains(string(written), "no_privilege_escalation") {
		t.Fatalf("markdown file not written correctly: %v", err)
	}
}

func TestParseTimeAndSplitOldKey(t *testing.T) {
	if ts, ok := parseTimeOrZero(""); !ok || !ts.IsZero() {
		t.Fatalf("empty time should be zero ok")
	}
	if _, ok := parseTimeOrZero("not-time"); ok {
		t.Fatalf("invalid time should fail")
	}
	if ts, ok := parseTimeOrZero("2026-12-27T10:00:00Z"); !ok || ts.Year() != 2026 {
		t.Fatalf("valid time parse failed: %v %v", ts, ok)
	}
	kind, oldID, ok := splitOldKey("requirement:legacy-req-1")
	if !ok || kind != KindRequirement || oldID != "legacy-req-1" {
		t.Fatalf("splitOldKey = %q %q %v", kind, oldID, ok)
	}
	if _, _, ok := splitOldKey("nocolon"); ok {
		t.Fatalf("splitOldKey should reject missing separator")
	}
}
