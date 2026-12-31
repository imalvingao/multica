package handler

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// gsDeploymentSnapshot preserves the global deployment marker and legacy
// shared state around each GS test so shared-database runs stay isolated.
type gsDeploymentSnapshot struct {
	modeFound             bool
	mode                  string
	egress, paused        bool
	modeRev               int64
	switchedAt, updatedAt *time.Time
	switchedBy, updatedBy *string
	splitFound            bool
	splitEnabled          bool
	splitGeneration       int64
	splitDigest           string
	splitRev              int64
}

func gsProtectDeploymentState(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	snap := gsDeploymentSnapshot{}
	err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev, switched_at, switched_by::text, updated_at, updated_by::text
		FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&snap.mode, &snap.egress, &snap.paused, &snap.modeRev, &snap.switchedAt, &snap.switchedBy, &snap.updatedAt, &snap.updatedBy)
	if err == nil {
		snap.modeFound = true
	}
	err = testPool.QueryRow(ctx, `
		SELECT enabled, generation, digest, rev FROM collab.split_llm_config WHERE name='current'
	`).Scan(&snap.splitEnabled, &snap.splitGeneration, &snap.splitDigest, &snap.splitRev)
	if err == nil {
		snap.splitFound = true
	}
	t.Cleanup(func() {
		cleanupCtx := context.Background()
		_, _ = testPool.Exec(cleanupCtx, `DELETE FROM model_api_deployment_mode WHERE name='current'`)
		if snap.modeFound {
			_, _ = testPool.Exec(cleanupCtx, `
				INSERT INTO model_api_deployment_mode (name, mode, egress_enabled, scheduling_paused, rev, switched_at, switched_by, updated_at, updated_by)
				VALUES ('current', $1, $2, $3, $4, $5, $6::uuid, $7, $8::uuid)
			`, snap.mode, snap.egress, snap.paused, snap.modeRev, snap.switchedAt, snap.switchedBy, snap.updatedAt, snap.updatedBy)
		} else {
			_, _ = testPool.Exec(cleanupCtx, `
				INSERT INTO model_api_deployment_mode (name, mode, egress_enabled, scheduling_paused, rev)
				VALUES ('current', 'legacy', true, false, 1)
			`)
		}
		_, _ = testPool.Exec(cleanupCtx, `DELETE FROM collab.split_llm_config WHERE name='current'`)
		if snap.splitFound {
			_, _ = testPool.Exec(cleanupCtx, `
				INSERT INTO collab.split_llm_config (name, enabled, generation, digest, rev)
				VALUES ('current', $1, $2, $3, $4)
			`, snap.splitEnabled, snap.splitGeneration, snap.splitDigest, snap.splitRev)
		}
	})
}

func gsSetDeploymentMode(t *testing.T, mode string, egress, paused bool) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO model_api_deployment_mode (name, mode, egress_enabled, scheduling_paused, rev, updated_at)
		VALUES ('current', $1, $2, $3, 2, now())
		ON CONFLICT (name) DO UPDATE SET
			mode=EXCLUDED.mode, egress_enabled=EXCLUDED.egress_enabled,
			scheduling_paused=EXCLUDED.scheduling_paused, rev=model_api_deployment_mode.rev+1, updated_at=now()
	`, mode, egress, paused)
	if err != nil {
		t.Fatalf("set deployment mode %s: %v", mode, err)
	}
}

func gsDeleteDeploymentMode(t *testing.T) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `DELETE FROM model_api_deployment_mode WHERE name='current'`); err != nil {
		t.Fatalf("delete deployment mode marker: %v", err)
	}
}

func gsSeedLegacySharedState(t *testing.T, generation int64) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO collab.split_llm_config (name, enabled, generation, digest, rev)
		VALUES ('current', true, $1, 'legacy-digest', 3)
		ON CONFLICT (name) DO UPDATE SET enabled=true, generation=EXCLUDED.generation, digest=EXCLUDED.digest, rev=3
	`, generation)
	if err != nil {
		t.Fatalf("seed legacy shared state: %v", err)
	}
}

func gsSeedWorkspaceSplitConfig(t *testing.T, tenantID, workspaceID string, defaults, agents map[string]string, bindings map[string]map[string]string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"default_profiles": defaults,
		"default_agents":   agents,
		"bindings":         bindings,
	})
	if err != nil {
		t.Fatalf("marshal split_config: %v", err)
	}
	if _, err := testPool.Exec(context.Background(), `
		UPDATE workspace
		SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), '{split_config}', $3::jsonb)
		WHERE id=$1::uuid AND tenant_id=$2::uuid
	`, workspaceID, tenantID, string(payload)); err != nil {
		t.Fatalf("seed workspace split_config: %v", err)
	}
}

type gsScenario struct {
	t                 *testing.T
	now               time.Time
	fixture           *csFixture
	tenantID          string
	adminID           string
	ownerID           string
	wsID              string
	baseURL           string
	secret            string
	verID             uuid.UUID
	limits            modelapi.Limits
	defaults          map[string]string
	profiles          []modelapi.Profile
	tplBody           string
	policy            modelapi.DeploymentPolicy
	catalog           *modelapi.SecretCatalog
	operatorID        string
	operatorPriv      ed25519.PrivateKey
	otherOperatorID   string
	otherOperatorPriv ed25519.PrivateKey
	approvalPriv      ed25519.PrivateKey
	approvalID        string
	approvalRef       string
	trust             *modelapi.DeploymentTrust
	spec              collabv1.ApprovedTenantSpec
}

func gsNewScenario(t *testing.T, tenantName string) *gsScenario {
	t.Helper()
	gsProtectDeploymentState(t)
	now := time.Now().UTC().Truncate(time.Second)
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	ownerID := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, tenantName, map[string]string{ownerID: "owner", adminID: "owner"})
	baseURL := "https://gs.example.test/v1"
	secret := "gs-upstream-secret-" + uuid.NewString()[:8]
	verID := fixture.addVersion(tenantID, secret, baseURL, "production", now.Add(2*time.Hour), false)
	tplBody := "gs template body"
	limits := modelapi.Limits{MaxConcurrency: 2, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 12000}
	defaults := map[string]string{"epic": "p1", "story": "p1", "issue": "p1"}
	profiles := []modelapi.Profile{{
		ID: "p1", Label: "GS Profile", Model: "model-gs", Steps: []string{"epic", "story", "issue"},
		Enabled: true, MaxInputBytes: 4096, MaxOutputTokens: 1024, MaxCostPerCallMicros: 8000,
	}}
	s := &gsScenario{
		t: t, now: now, fixture: fixture, tenantID: tenantID, adminID: adminID, ownerID: ownerID,
		wsID: wsID, baseURL: baseURL, secret: secret, verID: verID, limits: limits,
		defaults: defaults, profiles: profiles, tplBody: tplBody,
	}
	s.policy = s.buildPolicy(tplBody, []string{tenantID}, []string{wsID})
	s.catalog = s.loadCatalog()
	s.operatorID = uuid.NewString()
	s.otherOperatorID = uuid.NewString()
	operatorPub, operatorPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate operator key: %v", err)
	}
	otherPub, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate other operator key: %v", err)
	}
	approvalPub, approvalPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate approval key: %v", err)
	}
	s.operatorPriv = operatorPriv
	s.otherOperatorPriv = otherPriv
	s.approvalPriv = approvalPriv
	trust, err := modelapi.NewDeploymentTrust(map[string]ed25519.PublicKey{
		s.operatorID:      operatorPub,
		s.otherOperatorID: otherPub,
	}, []ed25519.PublicKey{approvalPub})
	if err != nil {
		t.Fatalf("new deployment trust: %v", err)
	}
	s.trust = trust
	s.approvalID = uuid.NewString()
	s.approvalRef = "GS-APPROVAL-" + uuid.NewString()[:8]
	s.spec = collabv1.ApprovedTenantSpec{
		TenantID: tenantID, BaseURL: baseURL, Environment: "production", EgressPermit: true,
		Limits: limits, DefaultProfiles: defaults, Profiles: profiles,
		SecretVersion: verID.String(), ApprovedBy: adminID,
	}
	return s
}

func (s *gsScenario) buildPolicy(tplBody string, tenants, workspaces []string) modelapi.DeploymentPolicy {
	s.t.Helper()
	raw := esPolicyJSON(s.t, "production", true, esPolicyControlsAllDisabled(),
		splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
		tenants, workspaces,
		[]map[string]any{esTemplate("p1", "tpl-gs", 1, tplBody)})
	return esDecodePolicy(s.t, raw)
}

func (s *gsScenario) loadCatalog() *modelapi.SecretCatalog {
	s.t.Helper()
	catalog, err := modelapi.LoadSecretCatalogFromEnv()
	if err != nil {
		s.t.Fatalf("load catalog: %v", err)
	}
	return catalog
}

func (s *gsScenario) options(policy modelapi.DeploymentPolicy, operator string) collabv1.ModelAPIDeploymentOptions {
	return collabv1.ModelAPIDeploymentOptions{
		OperatorID:   operator,
		Trust:        s.trust,
		Policy:       policy,
		Catalog:      s.catalog,
		LegacyConfig: &splitllm.Config{Profiles: []splitllm.Profile{{ID: "p1"}}},
		Now:          s.now,
	}
}

func (s *gsScenario) signedList(specs ...collabv1.ApprovedTenantSpec) collabv1.ApprovedList {
	s.t.Helper()
	list := collabv1.ApprovedList{
		ApprovalID:         s.approvalID,
		ApprovedAt:         s.now.Format(time.RFC3339),
		AuthorizationRef:   s.approvalRef,
		DeploymentIdentity: s.operatorID,
		Tenants:            specs,
	}
	signed, err := collabv1.SignApprovedList(list, s.approvalPriv)
	if err != nil {
		s.t.Fatalf("sign approved list: %v", err)
	}
	return signed
}

func (s *gsScenario) listOptions(policy modelapi.DeploymentPolicy, operator string, key ed25519.PrivateKey, action string, list collabv1.ApprovedList) collabv1.ModelAPIDeploymentOptions {
	opts := s.options(policy, operator)
	if len(key) == ed25519.PrivateKeySize {
		opts.OperatorProof = modelapi.SignDeploymentProof(key, action, collabv1.ApprovedListProofDigest(list))
	}
	return opts
}

func (s *gsScenario) tenantOptions(policy modelapi.DeploymentPolicy, operator string, key ed25519.PrivateKey, action string, tenantIDs []string) collabv1.ModelAPIDeploymentOptions {
	opts := s.options(policy, operator)
	if len(key) == ed25519.PrivateKeySize {
		opts.OperatorProof = modelapi.SignDeploymentProof(key, action, collabv1.TenantIDsProofDigest(tenantIDs))
	}
	return opts
}

func (s *gsScenario) closeEgressOptions(policy modelapi.DeploymentPolicy, operator string, key ed25519.PrivateKey) collabv1.ModelAPIDeploymentOptions {
	opts := s.options(policy, operator)
	if len(key) == ed25519.PrivateKeySize {
		opts.OperatorProof = modelapi.SignDeploymentProof(key, collabv1.DeploymentProofActionRollbackCloseEgress, collabv1.RollbackCloseEgressRequestDigest)
	}
	return opts
}

func gsAuditCount(t *testing.T, tenantID, action, result, reason string) int {
	t.Helper()
	var n int
	query := `SELECT count(*) FROM audit_event WHERE category='model_api' AND action=$1 AND result=$2`
	args := []any{action, result}
	if tenantID != "" {
		query += ` AND tenant_id=$3::uuid`
		args = append(args, tenantID)
	}
	if reason != "" {
		query += fmt.Sprintf(` AND reason_code=$%d`, len(args)+1)
		args = append(args, reason)
	}
	if err := testPool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("audit count: %v", err)
	}
	return n
}

func gsAuditCountForTarget(t *testing.T, targetID, action, result, reason string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM audit_event
		WHERE category='model_api' AND target_id=$1::uuid AND action=$2 AND result=$3
		  AND ($4 = '' OR reason_code=$4)
	`, targetID, action, result, reason).Scan(&n); err != nil {
		t.Fatalf("audit count for target: %v", err)
	}
	return n
}

// TestModelAPIGSDryRunImportIdempotencyAndIsolation covers MAP-01 C01SG,
// MAP-08 C01SU and MAP-07 C04SG: repeated import of the approved list keeps one
// root per tenant with unchanged revision/generation, unlisted tenants are
// untouched, cross-tenant credential copies are rejected and the dry-run report
// exposes permit matches, profile mapping, invalid defaults and missing
// bindings without any credential material.
func TestModelAPIGSDryRunImportIdempotencyAndIsolation(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-import")
	unlistedTenant, unlistedAdmin := newModelAPITenant(t)
	unlistedOwner := newModelAPIUserWithTenantRole(t, unlistedTenant, "member", "active")
	unlistedWS := newModelAPIWorkspace(t, unlistedTenant, "gs-unlisted", map[string]string{unlistedOwner: "owner"})
	baseBefore := esAuditRowCount(t, unlistedTenant)
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})

	list := s.signedList(s.spec)
	opts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionDryRun, list)

	// Unauthorized dry-run is rejected and audited, with no report returned.
	unauthorizedDryRun := s.listOptions(s.policy, uuid.NewString(), nil, collabv1.DeploymentProofActionDryRun, list)
	if _, err := collabv1.DryRunApprovedImport(ctx, testPool, unauthorizedDryRun, list); err == nil {
		t.Fatal("dry-run accepted an unauthorized identity")
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionImportRejected, "denied", collabv1.DeploymentReasonUnauthorized); got < 1 {
		t.Fatalf("unauthorized dry-run audit rows = %d, want >= 1", got)
	}

	report, err := collabv1.DryRunApprovedImport(ctx, testPool, opts, list)
	if err != nil {
		t.Fatalf("dry-run approved import: %v", err)
	}
	if len(report) != 1 {
		t.Fatalf("dry-run entries = %d, want 1", len(report))
	}
	entry := report[0]
	if !entry.EnvironmentMatch || !entry.EndpointValid || !entry.TenantWhitelisted || !entry.CredentialVersionOK {
		t.Fatalf("dry-run flags = %+v", entry)
	}
	if entry.WorkspaceTotal != 1 || entry.EndpointPermitMatches != 1 {
		t.Fatalf("dry-run permit match counts total=%d matches=%d, want 1/1", entry.WorkspaceTotal, entry.EndpointPermitMatches)
	}
	if len(entry.ProfileMappings) != 1 || entry.ProfileMappings[0].ProfileID != "p1" ||
		!entry.ProfileMappings[0].TemplateBound || !entry.ProfileMappings[0].LegacyProfileMatched {
		t.Fatalf("dry-run profile mappings = %+v", entry.ProfileMappings)
	}
	if len(entry.InvalidDefaults) != 0 || len(entry.MissingBindings) != 0 {
		t.Fatalf("dry-run unexpected problems defaults=%+v bindings=%+v", entry.InvalidDefaults, entry.MissingBindings)
	}
	if entry.LegacyDefaultsToMove != 1 {
		t.Fatalf("dry-run legacy defaults to move = %d, want 1", entry.LegacyDefaultsToMove)
	}
	rawReport, _ := json.Marshal(report)
	for _, forbidden := range []string{s.secret, s.verID.String(), s.fixture.root, s.fixture.manifestPath} {
		if strings.Contains(string(rawReport), forbidden) {
			t.Fatalf("dry-run report leaked forbidden value %q", forbidden)
		}
	}

	// Invalid default and missing binding are reported per-tenant.
	broken := s.spec
	broken.DefaultProfiles = map[string]string{"epic": "missing-profile"}
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"story": "p1"},
		map[string]string{"story": ""},
		map[string]map[string]string{"story": {"p1": ""}})
	brokenList := s.signedList(broken)
	brokenOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionDryRun, brokenList)
	brokenReport, err := collabv1.DryRunApprovedImport(ctx, testPool, brokenOpts, brokenList)
	if err != nil {
		t.Fatalf("dry-run broken list: %v", err)
	}
	if len(brokenReport[0].InvalidDefaults) == 0 || len(brokenReport[0].MissingBindings) == 0 {
		t.Fatalf("dry-run did not report invalid defaults/bindings: %+v", brokenReport[0])
	}
	// Restore a valid legacy config for the import/switch tests below.
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})

	// Cross-tenant credential copy is rejected and audited.
	crossSpec := s.spec
	otherTenant, _ := newModelAPITenant(t)
	crossSpec.TenantID = otherTenant
	crossSpec.ApprovedBy = newModelAPIUserWithTenantRole(t, otherTenant, "admin", "active")
	crossList := s.signedList(crossSpec)
	crossOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, crossList)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, crossOpts, crossList, crossSpec); err == nil {
		t.Fatal("import accepted a credential version bound to another tenant")
	}
	if got := gsAuditCountForTarget(t, otherTenant, collabv1.ModelAPIActionImportRejected, "denied", collabv1.DeploymentReasonCredentialRejected); got != 1 {
		t.Fatalf("cross-tenant credential rejection audit rows = %d, want 1", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, otherTenant); got != 0 {
		t.Fatalf("cross-tenant import wrote %d config rows, want 0", got)
	}

	// Repeated import of the approved list keeps one root per tenant with the
	// same revision and generation; the draft stays disabled.
	importList := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, importList)
	first, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, importList, s.spec)
	if err != nil {
		t.Fatalf("first import: %v", err)
	}
	if !first.Imported || first.Repeated || first.Rev != 1 || first.Generation < 1 {
		t.Fatalf("first import result = %+v", first)
	}
	var enabled bool
	if err := testPool.QueryRow(ctx, `SELECT enabled FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&enabled); err != nil {
		t.Fatalf("load imported root: %v", err)
	}
	if enabled {
		t.Fatal("imported draft must stay disabled")
	}
	var storedPolicyDigest string
	if err := testPool.QueryRow(ctx, `SELECT policy_digest FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&storedPolicyDigest); err != nil {
		t.Fatalf("load imported policy digest: %v", err)
	}
	wantDigest, _ := modelapi.CompilePolicyDigest(s.policy)
	if storedPolicyDigest != wantDigest {
		t.Fatalf("imported policy_digest = %q, want %q", storedPolicyDigest, wantDigest)
	}
	second, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, importList, s.spec)
	if err != nil {
		t.Fatalf("repeated import: %v", err)
	}
	if !second.Repeated || second.Imported || second.Rev != first.Rev || second.Generation != first.Generation {
		t.Fatalf("repeated import result = %+v, want repeated rev=%d gen=%d", second, first.Rev, first.Generation)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID); got != 1 {
		t.Fatalf("tenant_model_config roots after repeated import = %d, want 1", got)
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionImported, "success", ""); got != 1 {
		t.Fatalf("imported audit rows = %d, want 1", got)
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionImportNoop, "success", ""); got != 1 {
		t.Fatalf("import_noop audit rows = %d, want 1", got)
	}

	// MAP-08 C01SU: unlisted tenant deployment data is unchanged.
	if got := esAuditRowCount(t, unlistedTenant) - baseBefore; got != 0 {
		t.Fatalf("unlisted tenant audit rows changed by %d", got)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, unlistedTenant); got != 0 {
		t.Fatalf("unlisted tenant config rows = %d, want 0", got)
	}
	var unlistedCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM workspace WHERE tenant_id=$1::uuid`, unlistedTenant).Scan(&unlistedCount); err != nil {
		t.Fatalf("count unlisted workspaces: %v", err)
	}
	if unlistedCount != 1 || unlistedWS == "" {
		t.Fatalf("unlisted tenant workspaces = %d, want 1", unlistedCount)
	}
	if got := gsAuditCount(t, unlistedTenant, collabv1.ModelAPIActionImported, "success", ""); got != 0 {
		t.Fatalf("unlisted tenant import audit rows = %d, want 0", got)
	}

	// A differing existing root is rejected as a conflict without overwrite.
	changed := s.spec
	changed.Limits = modelapi.Limits{MaxConcurrency: 3, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 12000}
	changedList := s.signedList(changed)
	changedOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, changedList)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, changedOpts, changedList, changed); err == nil {
		t.Fatal("import overwrote a differing existing root instead of rejecting conflict")
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionImportRejected, "denied", collabv1.DeploymentReasonImportConflict); got != 1 {
		t.Fatalf("import conflict audit rows = %d, want 1", got)
	}
	var storedLimits string
	if err := testPool.QueryRow(ctx, `SELECT limits::text FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&storedLimits); err != nil {
		t.Fatalf("load stored limits: %v", err)
	}
	if !strings.Contains(storedLimits, `"max_concurrency": 2`) && !strings.Contains(storedLimits, `"max_concurrency":2`) {
		t.Fatalf("conflicting import changed stored limits: %s", storedLimits)
	}
	_ = unlistedAdmin
}

func esAuditRowCount(t *testing.T, tenantID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM audit_event WHERE tenant_id=$1::uuid
	`, tenantID).Scan(&n); err != nil {
		t.Fatalf("audit row count: %v", err)
	}
	return n
}

// TestModelAPIGSAuthorizationAndApproval covers MAP-04 C03SG and MAP-10 C05SG:
// deployment operations are restricted to authorized deployment identities,
// enterprise config still requires tenant admin approval, and switch
// success/rejection paths are audited.
func TestModelAPIGSAuthorizationAndApproval(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-auth")
	gsSeedLegacySharedState(t, 701)
	list := s.signedList(s.spec)
	unauthorizedImport := s.listOptions(s.policy, uuid.NewString(), nil, collabv1.DeploymentProofActionImport, list)
	unauthorizedSwitch := s.listOptions(s.policy, uuid.NewString(), nil, collabv1.DeploymentProofActionSwitch, list)
	unauthorizedRecompile := s.tenantOptions(s.policy, uuid.NewString(), nil, collabv1.DeploymentProofActionRecompile, []string{s.tenantID})
	unauthorizedClose := s.closeEgressOptions(s.policy, uuid.NewString(), nil)
	unauthorizedRevoke := s.tenantOptions(s.policy, uuid.NewString(), nil, collabv1.DeploymentProofActionRollbackRevokeJobs, []string{s.tenantID})

	// Unauthorized import/switch/recompile/rollback are rejected and audited.
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, unauthorizedImport, list, s.spec); err == nil {
		t.Fatal("unauthorized import succeeded")
	}
	if _, err := collabv1.SwitchToTenantMode(ctx, testPool, unauthorizedSwitch, list); err == nil {
		t.Fatal("unauthorized switch succeeded")
	}
	if _, err := collabv1.RecompileTenantPolicy(ctx, testPool, unauthorizedRecompile, s.tenantID); err == nil {
		t.Fatal("unauthorized recompile succeeded")
	}
	if _, err := collabv1.RollbackCloseEgress(ctx, testPool, unauthorizedClose); err == nil {
		t.Fatal("unauthorized rollback close egress succeeded")
	}
	if _, err := collabv1.RollbackRevokeJobs(ctx, testPool, unauthorizedRevoke, []string{s.tenantID}); err == nil {
		t.Fatal("unauthorized rollback revoke jobs succeeded")
	}
	if gsAuditCount(t, "", collabv1.ModelAPIActionImportRejected, "denied", collabv1.DeploymentReasonUnauthorized) < 1 {
		t.Fatal("unauthorized import not audited")
	}
	if gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonUnauthorized) < 1 {
		t.Fatal("unauthorized switch not audited")
	}
	if gsAuditCount(t, "", collabv1.ModelAPIActionRecompileRejected, "denied", collabv1.DeploymentReasonUnauthorized) < 1 {
		t.Fatal("unauthorized recompile not audited")
	}
	if gsAuditCount(t, "", collabv1.ModelAPIActionRollbackRejected, "denied", collabv1.DeploymentReasonUnauthorized) < 1 {
		t.Fatal("unauthorized rollback not audited")
	}

	// Import requires an active tenant admin approval, not merely a listed
	// tenant. A non-admin approver is rejected and audited.
	nonAdmin := newModelAPIUserWithTenantRole(t, s.tenantID, "member", "active")
	unapproved := s.spec
	unapproved.ApprovedBy = nonAdmin
	unapprovedList := s.signedList(unapproved)
	unapprovedImport := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, unapprovedList)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, unapprovedImport, unapprovedList, unapproved); err == nil {
		t.Fatal("import accepted a non-admin approver")
	}
	importList := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, importList)
	switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionImportRejected, "denied", collabv1.DeploymentReasonAdminApproval); got != 1 {
		t.Fatalf("admin approval rejection audit rows = %d, want 1", got)
	}
	// The enterprise configuration endpoint still requires tenant admin auth
	// even when the deployment operator is authorized.
	body := modelAPISample(t, "positive/put_tenant_first_create_request.json")
	testHandler.ModelAPIEgress = splitllm.EgressOptions{}
	denied := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: nonAdmin, tenantID: s.tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusForbidden)
	_ = denied
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID); got != 0 {
		t.Fatalf("forbidden PUT wrote %d config rows", got)
	}

	// Switch preflight failure (legacy default referencing an unapproved
	// profile) rejects and audits with zero marker mutation.
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "missing-profile"}, nil, nil)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, importList, s.spec); err != nil {
		t.Fatalf("import approved tenant: %v", err)
	}
	if _, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list); err == nil {
		t.Fatal("switch accepted an unconvertible legacy default")
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonDefaultConflict); got < 1 {
		t.Fatalf("legacy default conflict rejection audit rows = %d, want >= 1", got)
	}
	var modeCount int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM model_api_deployment_mode WHERE mode='tenant'`).Scan(&modeCount); err != nil {
		t.Fatalf("count tenant marker: %v", err)
	}
	if modeCount != 0 {
		t.Fatalf("rejected switch committed tenant mode rows = %d", modeCount)
	}

	// After fixing the legacy default, switch succeeds and writes the switch
	// audit and per-tenant enable audit; a second switch returns already-tenant
	// and is audited as a rejection precondition.
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
	switchedBefore := gsAuditCount(t, "", collabv1.ModelAPIActionDeploymentSwitched, "success", "")
	result, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list)
	if err != nil {
		t.Fatalf("switch to tenant mode: %v", err)
	}
	if !result.Switched || result.TenantsEnabled != 1 || result.DefaultsConverted != 1 || result.ModeRev < 1 {
		t.Fatalf("switch result = %+v", result)
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionDeploymentSwitched, "success", "") - switchedBefore; got != 1 {
		t.Fatalf("deployment switch audit rows = %d, want 1", got)
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionSwitchEnabled, "success", ""); got != 1 {
		t.Fatalf("tenant switched_enabled audit rows = %d, want 1", got)
	}
	again, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list)
	if err != nil {
		t.Fatalf("repeat switch: %v", err)
	}
	if again.Switched || !again.AlreadyTenant {
		t.Fatalf("repeat switch result = %+v, want already-tenant rejection", again)
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonSwitchPrecondition); got < 1 {
		t.Fatal("repeat switch precondition rejection not audited")
	}
}

// TestModelAPIGSControlledCompileAndStaleFailClosed covers the GS handoff
// requirement: a normally created config compiled against the current policy
// becomes callable, a policy/template/manifest change leaves resolution
// fail-closed (STALE / NO_SECRET), and controlled recompilation with audit and
// generation advance restores usability without relaxing the resolver digest
// check.
func TestModelAPIGSControlledCompileAndStaleFailClosed(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-compile")
	policyRaw := esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
		splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
		[]string{s.tenantID}, []string{s.wsID},
		[]map[string]any{esTemplate("p1", "tpl-gs", 1, s.tplBody)})
	t.Setenv(modelapi.EnvModelAPIPolicyJSON, string(policyRaw))
	t.Setenv(modelapi.EnvModelAPIPolicyFile, "")

	now := s.now
	bodyObj := map[string]any{
		"base_url": s.baseURL, "environment": "production", "egress_permit": true,
		"limits": map[string]any{
			"max_concurrency": s.limits.MaxConcurrency, "max_requests_per_minute": s.limits.MaxRequestsPerMinute,
			"max_cost_per_call_micros": s.limits.MaxCostPerCallMicros,
		},
		"default_profiles": s.defaults,
		"profiles": []map[string]any{{
			"id": "p1", "label": "GS Profile", "model": "model-gs",
			"steps": []string{"epic", "story", "issue"}, "enabled": true,
			"max_input_bytes": 4096, "max_output_tokens": 1024, "max_cost_per_call_micros": 8000,
		}},
	}
	body, _ := json.Marshal(bodyObj)
	created := testutil.Call(t, testHandler.PutTenantModelAPI, newTenantModelAPIReq(t, http.MethodPut, modelAPIRequestOptions{
		userID: s.adminID, tenantID: s.tenantID, body: body, ifMatch: `"0"`, idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	var createdResp modelapi.TenantConfigResponse
	created.JSON(&createdResp)
	var storedDigest, storedPolicyDigest string
	if err := testPool.QueryRow(ctx, `
		SELECT digest, policy_digest FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, s.tenantID).Scan(&storedDigest, &storedPolicyDigest); err != nil {
		t.Fatalf("load created config digests: %v", err)
	}
	wantPolicyDigest, _ := modelapi.CompilePolicyDigest(s.policy)
	if storedPolicyDigest != wantPolicyDigest {
		t.Fatalf("PUT T policy_digest = %q, want compiled %q", storedPolicyDigest, wantPolicyDigest)
	}
	if storedDigest == "" {
		t.Fatal("PUT T stored an empty config digest")
	}
	// Secret binding and enable are tenant-admin controlled.
	bind := testutil.Call(t, testHandler.PutTenantModelAPISecret, csBindReq(t, s.tenantID, s.adminID, s.verID.String(), `"1"`, uuid.NewString())).Want(http.StatusOK)
	var boundResp modelapi.TenantConfigResponse
	bind.JSON(&boundResp)
	enabled := testutil.Call(t, testHandler.PutTenantModelAPIState, newTenantModelAPIStateReq(t, modelAPIRequestOptions{
		userID: s.adminID, tenantID: s.tenantID, body: bsStateBody(true),
		ifMatch: fmt.Sprintf(`"%d"`, boundResp.Rev), idemKey: uuid.NewString(),
	})).Want(http.StatusOK)
	var enabledResp modelapi.TenantConfigResponse
	enabled.JSON(&enabledResp)
	if enabledResp.Generation <= createdResp.Generation {
		t.Fatalf("enabled generation = %d, want > created generation %d", enabledResp.Generation, createdResp.Generation)
	}

	resolver := esTestResolver(t, s.policy, s.catalog, now)
	res, err := resolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil {
		t.Fatalf("resolve compiled config: %v", err)
	}
	if !res.Available || res.Reason != "" || res.Config.Generation != enabledResp.Generation {
		t.Fatalf("compiled config resolution = available:%v reason:%s gen:%d, want gen %d", res.Available, res.Reason, res.Config.Generation, enabledResp.Generation)
	}

	// Template body change (policy digest changed): resolution must stay
	// STALE until an explicit controlled recompile runs.
	changedPolicy := s.buildPolicy("gs template body v2", []string{s.tenantID}, []string{s.wsID})
	changedResolver := esTestResolver(t, changedPolicy, s.catalog, now)
	stale, err := changedResolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil {
		t.Fatalf("resolve stale config: %v", err)
	}
	if stale.Available || stale.Reason != modelapi.ReasonStale {
		t.Fatalf("changed template resolution = available:%v reason:%s, want STALE", stale.Available, stale.Reason)
	}
	// Tenant gate also fails closed on STALE before any egress.
	gate := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: changedResolver, Secrets: s.catalog,
		Batches: &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
		Now:     func() time.Time { return now },
	}
	fx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), enabledResp.Generation, 1, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), now)
	gate.Batches.(*fakeSplitBatchStore).batches[fx.rec.ID] = fx.rec
	if _, err := gate.ResolveForJob(ctx, fx.job); err == nil {
		t.Fatal("STALE config gate accepted an external job")
	}

	// Manifest change (credential revoked) fails closed with NO_SECRET.
	s.fixture.setRevoked(s.verID, true)
	revokedCatalog := s.loadCatalog()
	revokedResolver := esTestResolver(t, s.policy, revokedCatalog, now)
	revokedRes, err := revokedResolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil {
		t.Fatalf("resolve revoked credential: %v", err)
	}
	if revokedRes.Available || revokedRes.Reason != modelapi.ReasonNoSecret {
		t.Fatalf("revoked manifest resolution = available:%v reason:%s, want NO_SECRET", revokedRes.Available, revokedRes.Reason)
	}
	s.fixture.setRevoked(s.verID, false)
	if restored, err := esTestResolver(t, s.policy, s.loadCatalog(), now).Resolve(ctx, s.tenantID, s.wsID); err != nil || !restored.Available {
		t.Fatalf("restored manifest resolution = %+v err=%v", restored, err)
	}

	// Controlled recompile under the new policy: audit + generation advance,
	// then resolution becomes available again.
	opts := s.tenantOptions(changedPolicy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionRecompile, []string{s.tenantID})
	recompiled, err := collabv1.RecompileTenantPolicy(ctx, testPool, opts, s.tenantID)
	if err != nil {
		t.Fatalf("recompile tenant policy: %v", err)
	}
	if !recompiled.Recompiled || recompiled.Noop || recompiled.Generation <= enabledResp.Generation || recompiled.Rev <= enabledResp.Rev {
		t.Fatalf("recompile result = %+v, enabled gen=%d rev=%d", recompiled, enabledResp.Generation, enabledResp.Rev)
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionRecompiled, "success", ""); got != 1 {
		t.Fatalf("recompiled audit rows = %d, want 1", got)
	}
	noop, err := collabv1.RecompileTenantPolicy(ctx, testPool, opts, s.tenantID)
	if err != nil {
		t.Fatalf("repeat recompile: %v", err)
	}
	if !noop.Noop || noop.Generation != recompiled.Generation {
		t.Fatalf("repeat recompile result = %+v, want noop gen=%d", noop, recompiled.Generation)
	}
	if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionRecompileNoop, "success", ""); got != 1 {
		t.Fatalf("recompile_noop audit rows = %d, want 1", got)
	}
	restored, err := changedResolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil {
		t.Fatalf("resolve recompiled config: %v", err)
	}
	if !restored.Available || restored.Reason != "" || restored.Config.Generation != recompiled.Generation {
		t.Fatalf("recompiled resolution = available:%v reason:%s gen:%d, want gen %d", restored.Available, restored.Reason, restored.Config.Generation, recompiled.Generation)
	}
	// Old-generation outbox/replay job remains rejected after recompile.
	if _, err := gate.ResolveForJob(ctx, fx.job); err == nil {
		t.Fatal("stale-generation job accepted after recompile")
	}
}

// TestModelAPIGSSwitchAndInterruptedRollbackDrill covers MAP-13 C07S3 and the
// switch lifecycle: legacy to tenant switch converts defaults, old generation
// is revoked and legacy config is never read again; an interrupted rollback
// (egress closed, jobs revoked) leaves only the manual path usable and old job
// replay produces zero outbound.
func TestModelAPIGSSwitchAndInterruptedRollbackDrill(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-drill")
	gsSeedLegacySharedState(t, 901)
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
	list := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, list)
	switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)
	closeOpts := s.closeEgressOptions(s.policy, s.operatorID, s.operatorPriv)
	revokeOpts := s.tenantOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionRollbackRevokeJobs, []string{s.tenantID})

	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, list, s.spec); err != nil {
		t.Fatalf("import approved tenant: %v", err)
	}
	// Legacy path is readable before the switch.
	legacyCfg := &splitllm.Config{
		Enabled: true, Environment: "production", ProductionEgressPermit: true,
		ProviderControls: esPolicyControlsAllDisabled(),
		TenantWhitelist:  []string{s.tenantID}, WorkspaceWhitelist: []string{s.wsID},
		BaseURL: s.baseURL, SecretRef: "env:GS_TEST_SECRET", Generation: 901,
		Limits:    splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
		Templates: []splitllm.Template{{ID: "tpl-gs", Version: 1, Body: s.tplBody}},
		Profiles:  []splitllm.Profile{{ID: "p1", Label: "GS", Model: "model-gs", Steps: []string{"epic", "story", "issue"}, TemplateID: "tpl-gs", TemplateVersion: 1, Enabled: true, MaxInputBytes: 4096, MaxOutputTokens: 1024, MaxCostPerCallMicros: 8000}},
	}
	// D7 legacy loader: only MULTICA_SPLIT_LLM_CONFIG* envs are read and the
	// marker fence closes it after switch.
	t.Setenv(splitllm.EnvConfigJSON, "")
	t.Setenv(splitllm.EnvConfigFile, "")
	legacyLoader := testHandler.legacySplitLLMLocalConfig()
	if _, err := legacyLoader(); err != nil {
		t.Fatalf("legacy loader failed in legacy mode without extra env: %v", err)
	}

	result, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list)
	if err != nil {
		t.Fatalf("switch to tenant mode: %v", err)
	}
	if !result.Switched || result.TenantsEnabled != 1 || result.DefaultsConverted != 1 {
		t.Fatalf("switch result = %+v", result)
	}
	var mode string
	var rev int64
	if err := testPool.QueryRow(ctx, `
		SELECT mode, rev FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&mode, &rev); err != nil {
		t.Fatalf("load marker: %v", err)
	}
	if mode != modelapi.DeploymentModeTenant {
		t.Fatalf("marker mode = %q, want tenant", mode)
	}
	var gen int64
	if err := testPool.QueryRow(ctx, `SELECT generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&gen); err != nil {
		t.Fatalf("load switched generation: %v", err)
	}
	if gen <= 901 {
		t.Fatalf("switched generation = %d, want > legacy generation 901", gen)
	}
	// Generation sequence promoted beyond legacy generation.
	var seq int64
	if err := testPool.QueryRow(ctx, `SELECT last_value FROM tenant_model_generation_seq`).Scan(&seq); err != nil {
		t.Fatalf("read generation sequence: %v", err)
	}
	if seq < gen || seq <= 901 {
		t.Fatalf("generation sequence last_value = %d, want >= %d and > 901", seq, gen)
	}
	// Legacy shared state disabled, defaults converted to explicit choice.
	var legacyEnabled bool
	if err := testPool.QueryRow(ctx, `SELECT enabled FROM collab.split_llm_config WHERE name='current'`).Scan(&legacyEnabled); err != nil {
		t.Fatalf("load legacy shared state: %v", err)
	}
	if legacyEnabled {
		t.Fatal("legacy shared state stayed enabled after switch")
	}
	var choiceProfile string
	if err := testPool.QueryRow(ctx, `
		SELECT profile_id FROM workspace_model_choice_item
		WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid AND step='epic'
	`, s.tenantID, s.wsID).Scan(&choiceProfile); err != nil {
		t.Fatalf("load converted legacy default choice: %v", err)
	}
	if choiceProfile != "p1" {
		t.Fatalf("converted epic choice = %q, want p1", choiceProfile)
	}
	var switchedLimits, switchedDefaults string
	if err := testPool.QueryRow(ctx, `
		SELECT limits::text, default_profiles::text FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, s.tenantID).Scan(&switchedLimits, &switchedDefaults); err != nil {
		t.Fatalf("load switched config snapshot: %v", err)
	}
	if !strings.Contains(switchedLimits, `"max_concurrency": 2`) && !strings.Contains(switchedLimits, `"max_concurrency":2`) {
		t.Fatalf("switched limits = %s, want approved limits", switchedLimits)
	}
	if !strings.Contains(switchedDefaults, `"epic": "p1"`) && !strings.Contains(switchedDefaults, `"epic":"p1"`) {
		t.Fatalf("switched defaults = %s, want approved defaults", switchedDefaults)
	}
	var switchedDigest, switchedPolicyDigest string
	if err := testPool.QueryRow(ctx, `
		SELECT digest, policy_digest FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, s.tenantID).Scan(&switchedDigest, &switchedPolicyDigest); err != nil {
		t.Fatalf("load switched digests: %v", err)
	}
	wantPolicyDigest, _ := modelapi.CompilePolicyDigest(s.policy)
	if switchedPolicyDigest != wantPolicyDigest {
		t.Fatalf("switched policy_digest = %q, want approved policy digest %q", switchedPolicyDigest, wantPolicyDigest)
	}
	expectedProfile := s.profiles[0]
	expectedProfile.Steps = []string{"epic", "issue", "story"}
	wantConfigDigest := modelapi.ConfigDigest(s.baseURL, "production", true, true, s.limits, s.defaults,
		[]modelapi.Profile{expectedProfile}, s.verID.String(), wantPolicyDigest)
	if switchedDigest != wantConfigDigest {
		t.Fatalf("switched digest = %q, want snapshot digest %q", switchedDigest, wantConfigDigest)
	}
	// Legacy loader is closed after switch even with malformed legacy env set;
	// the fence returns before any legacy config is read or parsed.
	t.Setenv(splitllm.EnvConfigJSON, "{invalid-legacy-json")
	t.Setenv(splitllm.EnvConfigFile, "")
	if _, err := legacyLoader(); err == nil {
		t.Fatal("legacy config loader remained readable after switch")
	} else if !strings.Contains(err.Error(), "closed") {
		t.Fatalf("legacy loader error = %q, want closed fence", err)
	}

	// Tenant resolver is callable after switch.
	resolver := esTestResolver(t, s.policy, s.catalog, s.now)
	res, err := resolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil || !res.Available || res.Config.Generation != gen {
		t.Fatalf("post-switch resolution = %+v err=%v", res, err)
	}
	// Old-generation job is rejected before outbound.
	gate := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: resolver, Secrets: s.catalog,
		Batches:        &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
		DeploymentMode: testHandler.splitDeploymentModeProvider(),
		Now:            func() time.Time { return s.now },
	}
	oldFx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), 901, 1, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), s.now)
	gate.Batches.(*fakeSplitBatchStore).batches[oldFx.rec.ID] = oldFx.rec
	if _, err := gate.ResolveForJob(ctx, oldFx.job); err == nil {
		t.Fatal("old-generation job was accepted after switch")
	}
	// Current-generation job resolves while tenant egress is open.
	currentFx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), gen, res.PolicyRev, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), s.now)
	gate.Batches.(*fakeSplitBatchStore).batches[currentFx.rec.ID] = currentFx.rec
	if _, err := gate.ResolveForJob(ctx, currentFx.job); err != nil {
		t.Fatalf("current generation job rejected while tenant mode open: %v", err)
	}

	// Seed an old external outbox job that would replay after rollback.
	eventID := uuid.NewString()
	oldJobID := uuid.NewString()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO collab.event (id, tenant_id, scope_kind, workspace_id, scope_key, created_by, updated_by, stream, seq, type, actor, source)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, $3::uuid, $4::uuid, $4::uuid, $5, 1, 'split.layer.requested', '{}'::jsonb, 'split.layer')
	`, eventID, s.tenantID, s.wsID, s.operatorID, "gs-old-"+oldJobID[:8]); err != nil {
		t.Fatalf("seed old collab event: %v", err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO collab.outbox (id, tenant_id, scope_kind, workspace_id, scope_key, created_by, updated_by, event_id, destination, attempt, next_at, status)
		VALUES ($1::uuid, $2::uuid, 'workspace', $3::uuid, $3::uuid, $4::uuid, $4::uuid, $5::uuid, $6, 0, now() - interval '1 hour', 'pending')
	`, oldJobID, s.tenantID, s.wsID, s.operatorID, eventID, collabv1.SplitExternalGenerateOutboxDestination); err != nil {
		t.Fatalf("seed old external outbox job: %v", err)
	}

	// Interrupted rollback: only phase 1 (close egress) commits.
	egressClosedBefore := gsAuditCount(t, "", collabv1.ModelAPIActionEgressClosed, "success", "")
	closeRev, err := collabv1.RollbackCloseEgress(ctx, testPool, closeOpts)
	if err != nil {
		t.Fatalf("rollback close egress: %v", err)
	}
	if closeRev <= rev {
		t.Fatalf("rollback close rev = %d, want > %d", closeRev, rev)
	}
	var markerMode string
	var egressOpen, paused bool
	if err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&markerMode, &egressOpen, &paused); err != nil {
		t.Fatalf("load rolled back marker: %v", err)
	}
	if markerMode != modelapi.DeploymentModeTenant || egressOpen || !paused {
		t.Fatalf("interrupted rollback marker = mode:%s egress:%v paused:%v, want tenant/closed/paused", markerMode, egressOpen, paused)
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionEgressClosed, "success", "") - egressClosedBefore; got != 1 {
		t.Fatalf("egress closed audit rows = %d, want 1", got)
	}

	// Old-generation and current-generation job replay has zero outbound and
	// zero write-back: resolve, send fence, write-back fence and the real worker
	// all revoke before resolution or provider invocation.
	for name, job := range map[string]splitllm.Job{"old-generation": oldFx.job, "current-generation": currentFx.job} {
		if _, err := gate.ResolveForJob(ctx, job); err == nil {
			t.Fatalf("%s job accepted after rollback closed egress", name)
		} else if !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("%s resolve error after rollback = %v, want revoked", name, err)
		}
		if _, err := gate.LockSend(ctx, job); err == nil {
			t.Fatalf("%s job acquired send fence after rollback", name)
		} else if !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("%s send fence error after rollback = %v, want revoked", name, err)
		}
		if _, err := gate.LockWriteBack(ctx, job); err == nil {
			t.Fatalf("%s job acquired write-back fence after rollback", name)
		} else if !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("%s write-back fence error after rollback = %v, want revoked", name, err)
		}
		invoker := &esFakeInvoker{}
		writer := &esFakeWriter{}
		worker := splitllm.NewWorker(splitllm.WorkerOptions{
			TenantGate: gate,
			Secrets:    s.catalog.SecretResolver(),
			Invoker:    invoker,
			Writer:     writer,
			Now:        func() time.Time { return s.now },
		})
		if err := worker.Process(ctx, job); err == nil {
			t.Fatalf("%s job replayed after rollback succeeded", name)
		} else if !errors.Is(err, splitllm.ErrRevoked) && !errors.Is(err, splitllm.ErrStale) {
			t.Fatalf("%s replay error = %v, want revoked/stale", name, err)
		}
		if invoker.count() != 0 || writer.count() != 0 {
			t.Fatalf("%s replay outbound=%d writeback=%d, want 0/0", name, invoker.count(), writer.count())
		}
	}
	// The tenant resolver path is fail-closed (policy denied) after egress is
	// closed even though the stored configuration is kept.
	tenantResolver := &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: testHandler.splitDeploymentModeProvider()}
	rolled, rerr := tenantResolver.ResolveSplitTenant(ctx, s.tenantID, s.wsID)
	if rerr != nil {
		t.Fatalf("resolve tenant split policy after rollback: %+v", rerr)
	}
	if rolled.Policy.Available || rolled.Policy.UnavailableReason == "" {
		t.Fatalf("tenant policy after rollback = available:%v reason:%s, want unavailable", rolled.Policy.Available, rolled.Policy.UnavailableReason)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID); got != 1 {
		t.Fatalf("rollback deleted tenant config rows = %d, want kept", got)
	}

	// Manual path remains allowed in split external options while external
	// profiles are blocked; old external job claims yield nothing after revoke.
	adapter := collabv1.NewSplitExternalConfigAdapter(collabv1.SplitExternalConfigAdapter{
		TenantResolver: &collabv1.ModelAPITenantResolver{
			Resolver:       resolver,
			DeploymentMode: testHandler.splitDeploymentModeProvider(),
		},
		BannedAgents: []string{uuid.NewString(), uuid.NewString()},
		BannedGroups: []string{uuid.NewString()},
	})
	options, oerr := adapter.ResolveSplitExternalOptions(ctx, collabv1.Identity{TenantID: s.tenantID, UserID: s.ownerID, EffectiveUserID: s.ownerID}, &collabv1.SplitResolvedSource{
		Kind: collabv1.SplitSourceRequirement,
		Scope: collabv1.Scope{
			Kind: collabv1.ScopeKindProject, TenantID: s.tenantID, WorkspaceID: s.wsID, ProjectID: uuid.NewString(),
		},
	}, collabv1.SplitWorkspaceConfig{}, collabv1.SplitExternalConfig{Enabled: true, Generation: gen, PolicyRev: 1})
	if oerr != nil {
		t.Fatalf("manual options after rollback: %+v", oerr)
	}
	if len(options.Steps) == 0 {
		t.Fatal("manual options returned no steps after rollback")
	}
	for _, step := range options.Steps {
		if !step.ManualAllowed {
			t.Fatalf("rollback removed manual fallback for step %s", step.Kind)
		}
		if len(step.Profiles) != 0 {
			t.Fatalf("rollback left external profiles for step %s: %+v", step.Kind, step.Profiles)
		}
	}

	// Phase 2 revokes queued external jobs; the queue claims nothing new.
	rolledBackBefore := gsAuditCount(t, "", collabv1.ModelAPIActionDeploymentRolled, "success", "")
	revoked, err := collabv1.RollbackRevokeJobs(ctx, testPool, revokeOpts, []string{s.tenantID})
	if err != nil {
		t.Fatalf("rollback revoke jobs: %v", err)
	}
	if revoked < 1 {
		t.Fatalf("revoked jobs = %d, want >= 1", revoked)
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionDeploymentRolled, "success", "") - rolledBackBefore; got != 1 {
		t.Fatalf("rolled back audit rows = %d, want 1", got)
	}
	var outboxStatus string
	if err := testPool.QueryRow(ctx, `SELECT status FROM collab.outbox WHERE id=$1::uuid`, oldJobID).Scan(&outboxStatus); err != nil {
		t.Fatalf("load revoked outbox row: %v", err)
	}
	if outboxStatus != "dead" {
		t.Fatalf("old outbox job status = %q, want dead", outboxStatus)
	}
	queue := collabv1.NewPGSplitExternalLayerQueue(testPool)
	claimed, qerr := queue.ClaimSplitExternalLayers(ctx, time.Now().UTC(), time.Minute, 20)
	if qerr != nil {
		t.Fatalf("claim external layers: %+v", qerr)
	}
	for _, job := range claimed {
		if job.TenantID == s.tenantID {
			t.Fatalf("revoked tenant external job was claimed: %+v", job)
		}
	}
	// Rollback never reopens legacy mode; a second rollback close is rejected
	// because the marker is tenant (egress already closed) only if switched
	// back. Legacy loader remains closed.
	if _, err := legacyLoader(); err == nil {
		t.Fatal("legacy config loader reopened after rollback")
	}
	_ = legacyCfg
}

func gsRequireDeploymentReason(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected deployment rejection %s, got nil", want)
	}
	var derr *collabv1.DeploymentError
	if !errors.As(err, &derr) || derr.Reason != want {
		t.Fatalf("deployment error = %v, want reason %s", err, want)
	}
}

// TestModelAPIGSApprovalManifestAndIdentityBinding covers the approval chain
// required for MAP-04 C03SG: the approved list is signed by a deployment
// approval authority key and names the deployment identity allowed to execute
// it; each operation carries a proof from that identity's registered key.
// Filling any active tenant admin UUID, replacing approved content or
// impersonating a deployment identity without the matching approval/key proof
// is rejected and audited.
func TestModelAPIGSApprovalManifestAndIdentityBinding(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-approval")
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	otherAdmin := newModelAPIUserWithTenantRole(t, s.tenantID, "admin", "active")
	goodList := s.signedList(s.spec)
	noConfig := func(label string) {
		t.Helper()
		if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID); got != 0 {
			t.Fatalf("%s wrote %d tenant_model_config rows", label, got)
		}
	}
	importRejected := func(label, reason string) {
		t.Helper()
		if got := gsAuditCount(t, s.tenantID, collabv1.ModelAPIActionImportRejected, "denied", reason); got < 1 {
			t.Fatalf("%s: import rejection reason %s not audited", label, reason)
		}
	}
	switchRejected := func(label, reason string) {
		t.Helper()
		if got := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", reason); got < 1 {
			t.Fatalf("%s: switch rejection reason %s not audited", label, reason)
		}
	}

	// 1. Only filling another active tenant admin UUID into the signed manifest
	// invalidates the approval signature.
	tamperedAdmin := goodList
	tamperedAdmin.Tenants = []collabv1.ApprovedTenantSpec{s.spec}
	tamperedAdmin.Tenants[0].ApprovedBy = otherAdmin
	adminImport := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, tamperedAdmin)
	_, err := collabv1.ImportApprovedTenant(ctx, testPool, adminImport, tamperedAdmin, tamperedAdmin.Tenants[0])
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonApprovalInvalid)
	importRejected("tampered approved_by", collabv1.DeploymentReasonApprovalInvalid)
	noConfig("tampered approved_by import")
	adminSwitch := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, tamperedAdmin)
	_, err = collabv1.SwitchToTenantMode(ctx, testPool, adminSwitch, tamperedAdmin)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonApprovalInvalid)
	switchRejected("tampered approved_by", collabv1.DeploymentReasonApprovalInvalid)
	noConfig("tampered approved_by switch")

	// 2. Replacing approved content (limits/base_url/secret) after signing
	// invalidates the approval signature.
	tamperedContent := goodList
	tamperedContent.Tenants = []collabv1.ApprovedTenantSpec{s.spec}
	tamperedContent.Tenants[0].Limits.MaxConcurrency = 3
	contentImport := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, tamperedContent)
	_, err = collabv1.ImportApprovedTenant(ctx, testPool, contentImport, tamperedContent, tamperedContent.Tenants[0])
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonApprovalInvalid)
	importRejected("replaced approved content", collabv1.DeploymentReasonApprovalInvalid)
	noConfig("replaced approved content import")
	contentSwitch := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, tamperedContent)
	_, err = collabv1.SwitchToTenantMode(ctx, testPool, contentSwitch, tamperedContent)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonApprovalInvalid)
	switchRejected("replaced approved content", collabv1.DeploymentReasonApprovalInvalid)
	noConfig("replaced approved content switch")

	// 3. Impersonating a deployment identity fails: another authorized
	// identity cannot execute a manifest bound to the first identity, and the
	// first identity's UUID with another key fails the proof verification.
	otherOperatorImport := s.listOptions(s.policy, s.otherOperatorID, s.otherOperatorPriv, collabv1.DeploymentProofActionImport, goodList)
	_, err = collabv1.ImportApprovedTenant(ctx, testPool, otherOperatorImport, goodList, s.spec)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonUnauthorized)
	importRejected("identity mismatch", collabv1.DeploymentReasonUnauthorized)
	noConfig("identity mismatch import")
	wrongKeyImport := s.listOptions(s.policy, s.operatorID, s.otherOperatorPriv, collabv1.DeploymentProofActionImport, goodList)
	_, err = collabv1.ImportApprovedTenant(ctx, testPool, wrongKeyImport, goodList, s.spec)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonUnauthorized)
	importRejected("forged operator proof", collabv1.DeploymentReasonUnauthorized)
	noConfig("forged operator proof import")
	otherOperatorSwitch := s.listOptions(s.policy, s.otherOperatorID, s.otherOperatorPriv, collabv1.DeploymentProofActionSwitch, goodList)
	_, err = collabv1.SwitchToTenantMode(ctx, testPool, otherOperatorSwitch, goodList)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonUnauthorized)
	switchRejected("identity mismatch", collabv1.DeploymentReasonUnauthorized)
	noConfig("identity mismatch switch")

	// 4. A valid manifest signature from an untrusted approval key is rejected.
	otherApprovalPub, _, gerr := ed25519.GenerateKey(rand.Reader)
	if gerr != nil {
		t.Fatalf("generate untrusted approval key: %v", gerr)
	}
	wrongTrust, terr := modelapi.NewDeploymentTrust(map[string]ed25519.PublicKey{
		s.operatorID: s.operatorPriv.Public().(ed25519.PublicKey),
	}, []ed25519.PublicKey{otherApprovalPub})
	if terr != nil {
		t.Fatalf("new wrong trust: %v", terr)
	}
	wrongTrustOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, goodList)
	wrongTrustOpts.Trust = wrongTrust
	_, err = collabv1.ImportApprovedTenant(ctx, testPool, wrongTrustOpts, goodList, s.spec)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonApprovalInvalid)
	importRejected("untrusted approval key", collabv1.DeploymentReasonApprovalInvalid)
	noConfig("untrusted approval key import")

	// 5. The valid signed manifest plus proof succeeds, and the import audit
	// records the approval binding metadata without secret material.
	validImport := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, goodList)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, validImport, goodList, s.spec); err != nil {
		t.Fatalf("valid signed import: %v", err)
	}
	var approvalID, approvalDigest string
	if err := testPool.QueryRow(ctx, `
		SELECT metadata->>'approval_id', metadata->>'approval_digest'
		FROM audit_event
		WHERE tenant_id=$1::uuid AND action=$2 AND result='success'
		ORDER BY occurred_at DESC LIMIT 1
	`, s.tenantID, collabv1.ModelAPIActionImported).Scan(&approvalID, &approvalDigest); err != nil {
		t.Fatalf("load import approval audit metadata: %v", err)
	}
	if approvalID != s.approvalID || approvalDigest != collabv1.ApprovedListProofDigest(goodList) {
		t.Fatalf("import audit approval binding = %s/%s, want %s/%s", approvalID, approvalDigest, s.approvalID, collabv1.ApprovedListProofDigest(goodList))
	}
}

// TestModelAPIGSSwitchSnapshotValidation covers the switch preflight snapshot
// requirements for MAP-04 C03SG: an approved list whose limits differ from the
// stored tenant root is rejected before any marker mutation, and a concurrent
// modification after preflight (limits or revision/generation) is rejected
// under the lock with audit, leaving no tenant enabled and no egress restored.
func TestModelAPIGSSwitchSnapshotValidation(t *testing.T) {
	t.Run("approved limits mismatch rejects preflight", func(t *testing.T) {
		ctx := context.Background()
		s := gsNewScenario(t, "gs-limit-mismatch")
		gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
		gsSeedLegacySharedState(t, 911)
		gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
			map[string]string{"epic": "p1"},
			map[string]string{"epic": "agent-legacy"},
			map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
		importList := s.signedList(s.spec)
		importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, importList)
		if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, importList, s.spec); err != nil {
			t.Fatalf("import approved tenant: %v", err)
		}
		mismatch := s.spec
		mismatch.Limits.MaxConcurrency = 3
		mismatchList := s.signedList(mismatch)
		mismatchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, mismatchList)
		before := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonSwitchPrecondition)
		_, err := collabv1.SwitchToTenantMode(ctx, testPool, mismatchOpts, mismatchList)
		gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonSwitchPrecondition)
		if got := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonSwitchPrecondition) - before; got != 1 {
			t.Fatalf("limits mismatch rejection audit rows = %d, want 1", got)
		}
		var mode string
		var paused bool
		if err := testPool.QueryRow(ctx, `SELECT mode, scheduling_paused FROM model_api_deployment_mode WHERE name='current'`).Scan(&mode, &paused); err != nil {
			t.Fatalf("load marker after limits mismatch: %v", err)
		}
		if mode != modelapi.DeploymentModeLegacy || paused {
			t.Fatalf("limits mismatch mutated marker = mode:%s paused:%v, want legacy/open", mode, paused)
		}
		var enabled bool
		if err := testPool.QueryRow(ctx, `SELECT enabled FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&enabled); err != nil {
			t.Fatalf("load root enabled after limits mismatch: %v", err)
		}
		if enabled {
			t.Fatal("limits mismatch enabled tenant configuration")
		}
	})

	for _, tc := range []struct {
		name string
		sql  string
	}{
		{
			name: "limits changed after preflight",
			sql:  `UPDATE tenant_model_config SET limits='{"max_concurrency": 3, "max_requests_per_minute": 60, "max_cost_per_call_micros": 12000}'::jsonb WHERE tenant_id=$1::uuid`,
		},
		{
			name: "revision and generation changed after preflight",
			sql:  `UPDATE tenant_model_config SET rev=rev+1, generation=generation+1 WHERE tenant_id=$1::uuid`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			s := gsNewScenario(t, "gs-concurrent-"+strings.ReplaceAll(tc.name, " ", "-"))
			gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
			gsSeedLegacySharedState(t, 912)
			gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
				map[string]string{"epic": "p1"},
				map[string]string{"epic": "agent-legacy"},
				map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
			list := s.signedList(s.spec)
			importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, list)
			if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, list, s.spec); err != nil {
				t.Fatalf("import approved tenant: %v", err)
			}
			switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)

			// Hold the tenant row lock and change the stored configuration after
			// preflight would read it; the switch must block at the commit lock
			// and then reject against its preflight snapshot.
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin concurrent modification tx: %v", err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			var lockedStatus string
			if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, s.tenantID).Scan(&lockedStatus); err != nil {
				t.Fatalf("lock tenant row: %v", err)
			}
			if _, err := tx.Exec(ctx, tc.sql, s.tenantID); err != nil {
				t.Fatalf("concurrent modify tenant config: %v", err)
			}
			done := make(chan error, 1)
			go func() {
				_, serr := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list)
				done <- serr
			}()
			deadline := time.Now().Add(10 * time.Second)
			for {
				var paused bool
				if qerr := testPool.QueryRow(ctx, `SELECT scheduling_paused FROM model_api_deployment_mode WHERE name='current'`).Scan(&paused); qerr != nil {
					t.Fatalf("poll marker pause: %v", qerr)
				}
				if paused {
					break
				}
				select {
				case serr := <-done:
					t.Fatalf("switch returned before phase 1 completion: %v", serr)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("switch did not pause scheduling before commit")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatalf("commit concurrent modification: %v", err)
			}
			select {
			case serr := <-done:
				gsRequireDeploymentReason(t, serr, collabv1.DeploymentReasonSwitchPrecondition)
			case <-time.After(10 * time.Second):
				t.Fatal("switch did not finish after concurrent modification commit")
			}

			var mode string
			var paused bool
			if err := testPool.QueryRow(ctx, `SELECT mode, scheduling_paused FROM model_api_deployment_mode WHERE name='current'`).Scan(&mode, &paused); err != nil {
				t.Fatalf("load marker after concurrent rejection: %v", err)
			}
			if mode != modelapi.DeploymentModeLegacy || !paused {
				t.Fatalf("concurrent rejection marker = mode:%s paused:%v, want legacy paused fail-closed", mode, paused)
			}
			var enabled bool
			if err := testPool.QueryRow(ctx, `SELECT enabled FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&enabled); err != nil {
				t.Fatalf("load root enabled after concurrent rejection: %v", err)
			}
			if enabled {
				t.Fatal("concurrent modification rejection still enabled tenant configuration")
			}
			var legacyEnabled bool
			if err := testPool.QueryRow(ctx, `SELECT enabled FROM collab.split_llm_config WHERE name='current'`).Scan(&legacyEnabled); err != nil {
				t.Fatalf("load legacy shared state after concurrent rejection: %v", err)
			}
			if legacyEnabled {
				t.Fatal("concurrent modification rejection left legacy shared state enabled")
			}
			var mismatchAudits int
			if err := testPool.QueryRow(ctx, `
				SELECT count(*) FROM audit_event
				WHERE tenant_id=$1::uuid AND action=$2 AND result='denied' AND reason_code=$3
				  AND metadata->>'snapshot_mismatch' = 'true'
			`, s.tenantID, collabv1.ModelAPIActionSwitchRejected, collabv1.DeploymentReasonSwitchPrecondition).Scan(&mismatchAudits); err != nil {
				t.Fatalf("count snapshot mismatch audits: %v", err)
			}
			if mismatchAudits != 1 {
				t.Fatalf("snapshot mismatch audit rows = %d, want 1", mismatchAudits)
			}
			// No external path is open after the rejected switch: legacy is
			// paused/closed, tenant resolution is unavailable and the worker
			// gate rejects before outbound.
			if _, err := testHandler.legacySplitLLMLocalConfig()(); err == nil {
				t.Fatal("legacy loader remained readable after rejected switch")
			}
			resolver := esTestResolver(t, s.policy, s.catalog, s.now)
			tenantResolver := &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: testHandler.splitDeploymentModeProvider()}
			rolled, rerr := tenantResolver.ResolveSplitTenant(ctx, s.tenantID, s.wsID)
			if rerr != nil || rolled.Policy.Available {
				t.Fatalf("tenant resolver after rejected switch = %+v err=%v, want unavailable", rolled, rerr)
			}
			gate := &collabv1.ModelAPISplitTenantGate{
				DB: testPool, Resolver: resolver, Secrets: s.catalog,
				Batches:        &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
				DeploymentMode: testHandler.splitDeploymentModeProvider(),
				Now:            func() time.Time { return s.now },
			}
			if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND enabled`, s.tenantID); got != 0 {
				t.Fatalf("enabled tenant config rows after rejection = %d, want 0", got)
			}
			var gen int64
			if err := testPool.QueryRow(ctx, `SELECT generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&gen); err != nil {
				t.Fatalf("load generation for gate check: %v", err)
			}
			fx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), gen, 1, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), s.now)
			gate.Batches.(*fakeSplitBatchStore).batches[fx.rec.ID] = fx.rec
			if _, err := gate.ResolveForJob(ctx, fx.job); !errors.Is(err, splitllm.ErrRevoked) {
				t.Fatalf("gate after rejected switch error = %v, want revoked", err)
			}
		})
	}
}

// TestModelAPIGSDeploymentModeFenceFailClosed covers the deployment mode
// marker fence across empty/missing markers, mixed legacy/tenant instances,
// paused scheduling and rollback: legacy reads, tenant resolution, send,
// write-back and the worker all fail closed with zero outbound/write-back.
func TestModelAPIGSDeploymentModeFenceFailClosed(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-fence")
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	gsSeedLegacySharedState(t, 913)
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
	list := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, list)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, list, s.spec); err != nil {
		t.Fatalf("import approved tenant: %v", err)
	}
	switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)
	if result, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list); err != nil || !result.Switched {
		t.Fatalf("switch to tenant mode: %+v err=%v", result, err)
	}
	var gen int64
	if err := testPool.QueryRow(ctx, `SELECT generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&gen); err != nil {
		t.Fatalf("load switched generation: %v", err)
	}
	resolver := esTestResolver(t, s.policy, s.catalog, s.now)
	res, err := resolver.Resolve(ctx, s.tenantID, s.wsID)
	if err != nil || !res.Available {
		t.Fatalf("tenant-open resolution = %+v err=%v", res, err)
	}
	gate := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: resolver, Secrets: s.catalog,
		Batches:        &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
		DeploymentMode: testHandler.splitDeploymentModeProvider(),
		Now:            func() time.Time { return s.now },
	}
	fx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), gen, res.PolicyRev, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), s.now)
	gate.Batches.(*fakeSplitBatchStore).batches[fx.rec.ID] = fx.rec
	if _, err := gate.ResolveForJob(ctx, fx.job); err != nil {
		t.Fatalf("tenant-open gate resolution: %v", err)
	}

	assertExternalClosed := func(name string) {
		t.Helper()
		t.Setenv(splitllm.EnvConfigJSON, "{invalid-legacy-json")
		t.Setenv(splitllm.EnvConfigFile, "")
		if _, err := testHandler.legacySplitLLMLocalConfig()(); err == nil || !strings.Contains(err.Error(), "closed") {
			t.Fatalf("%s: legacy loader error = %v, want closed without reading legacy env", name, err)
		}
		tenantResolver := &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: testHandler.splitDeploymentModeProvider()}
		projected, rerr := tenantResolver.ResolveSplitTenant(ctx, s.tenantID, s.wsID)
		if rerr != nil || projected.Policy.Available {
			t.Fatalf("%s: tenant resolver = %+v err=%v, want unavailable", name, projected, rerr)
		}
		for _, call := range []struct {
			name string
			fn   func() error
		}{
			{"resolve", func() error { _, e := gate.ResolveForJob(ctx, fx.job); return e }},
			{"send", func() error { _, e := gate.LockSend(ctx, fx.job); return e }},
			{"writeback", func() error { _, e := gate.LockWriteBack(ctx, fx.job); return e }},
		} {
			if err := call.fn(); !errors.Is(err, splitllm.ErrRevoked) {
				t.Fatalf("%s: %s fence error = %v, want revoked", name, call.name, err)
			}
		}
		invoker := &esFakeInvoker{}
		writer := &esFakeWriter{}
		worker := splitllm.NewWorker(splitllm.WorkerOptions{
			TenantGate: gate,
			Secrets:    s.catalog.SecretResolver(),
			Invoker:    invoker,
			Writer:     writer,
			Now:        func() time.Time { return s.now },
		})
		if err := worker.Process(ctx, fx.job); !errors.Is(err, splitllm.ErrRevoked) && !errors.Is(err, splitllm.ErrStale) {
			t.Fatalf("%s: worker error = %v, want revoked/stale", name, err)
		}
		if invoker.count() != 0 || writer.count() != 0 {
			t.Fatalf("%s: worker outbound=%d writeback=%d, want 0/0", name, invoker.count(), writer.count())
		}
	}
	assertLegacyOpen := func(name string) {
		t.Helper()
		t.Setenv(splitllm.EnvConfigJSON, "")
		t.Setenv(splitllm.EnvConfigFile, "")
		if _, err := testHandler.legacySplitLLMLocalConfig()(); err != nil {
			t.Fatalf("%s: legacy loader failed while legacy mode open: %v", name, err)
		}
		tenantResolver := &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: testHandler.splitDeploymentModeProvider()}
		projected, rerr := tenantResolver.ResolveSplitTenant(ctx, s.tenantID, s.wsID)
		if rerr != nil || projected.Policy.Available {
			t.Fatalf("%s: tenant resolver = %+v err=%v, want unavailable while legacy open", name, projected, rerr)
		}
		if _, err := gate.ResolveForJob(ctx, fx.job); !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("%s: tenant gate error = %v, want revoked while legacy open", name, err)
		}
	}

	// Tenant open: tenant path works, legacy is closed without reading env.
	t.Setenv(splitllm.EnvConfigJSON, "{invalid-legacy-json")
	t.Setenv(splitllm.EnvConfigFile, "")
	if _, err := testHandler.legacySplitLLMLocalConfig()(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("tenant-open legacy loader error = %v, want closed", err)
	}

	// Missing marker row: every path is closed.
	gsDeleteDeploymentMode(t)
	if _, err := modelapi.LoadDeploymentMode(ctx, testPool); err == nil {
		t.Fatal("missing marker row was treated as readable")
	}
	assertExternalClosed("missing marker")

	// Restored tenant open for baseline, then mixed legacy instance: legacy is
	// readable while tenant resolution/send/write-back are closed.
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	assertLegacyOpen("legacy open")
	assertLegacyOpen("legacy-open second instance")

	// Paused legacy: both modes closed.
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, true)
	assertExternalClosed("legacy paused")

	// Rollback fence (tenant mode, egress closed, scheduling paused): both
	// external paths closed while data remains.
	gsSetDeploymentMode(t, modelapi.DeploymentModeTenant, false, true)
	assertExternalClosed("rollback fence")
}

// TestModelAPIGSLegacyEgressClosedFailClosed covers the remaining MAP-13 C07S3
// combination: current marker present, legacy mode, egress_enabled=false and
// scheduling_paused=false. Legacy reads, tenant resolution, dry-run, switch,
// send and write-back must all fail closed without parsing malformed legacy
// configuration or changing the marker.
func TestModelAPIGSLegacyEgressClosedFailClosed(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-legacy-egress-closed")
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	gsSeedLegacySharedState(t, 914)
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
	list := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, list)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, list, s.spec); err != nil {
		t.Fatalf("import approved tenant: %v", err)
	}
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, false, false)
	var beforeMode string
	var beforeEgress, beforePaused bool
	var beforeRev int64
	if err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev
		FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&beforeMode, &beforeEgress, &beforePaused, &beforeRev); err != nil {
		t.Fatalf("load marker before closed checks: %v", err)
	}

	t.Setenv(splitllm.EnvConfigJSON, "{invalid-legacy-json")
	t.Setenv(splitllm.EnvConfigFile, "")
	if _, err := testHandler.legacySplitLLMLocalConfig()(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("legacy loader with egress closed = %v, want closed without parsing legacy env", err)
	}

	dryOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionDryRun, list)
	if _, err := collabv1.DryRunApprovedImport(ctx, testPool, dryOpts, list); err == nil {
		t.Fatal("dry-run succeeded with legacy egress closed")
	} else {
		gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonModeClosed)
	}
	switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)
	if _, err := collabv1.SwitchToTenantMode(ctx, testPool, switchOpts, list); err == nil {
		t.Fatal("switch succeeded with legacy egress closed")
	} else {
		gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonModeClosed)
	}

	var afterMode string
	var afterEgress, afterPaused bool
	var afterRev int64
	if err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev
		FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&afterMode, &afterEgress, &afterPaused, &afterRev); err != nil {
		t.Fatalf("load marker after closed checks: %v", err)
	}
	if afterMode != beforeMode || afterEgress != beforeEgress || afterPaused != beforePaused || afterRev != beforeRev {
		t.Fatalf("marker changed after legacy egress closed rejections: before=%s/%v/%v/%d after=%s/%v/%v/%d",
			beforeMode, beforeEgress, beforePaused, beforeRev, afterMode, afterEgress, afterPaused, afterRev)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND enabled`, s.tenantID); got != 0 {
		t.Fatalf("enabled tenant config rows = %d, want 0", got)
	}

	resolver := esTestResolver(t, s.policy, s.catalog, s.now)
	tenantResolver := &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: testHandler.splitDeploymentModeProvider()}
	projected, rerr := tenantResolver.ResolveSplitTenant(ctx, s.tenantID, s.wsID)
	if rerr != nil || projected.Policy.Available {
		t.Fatalf("tenant resolver with legacy egress closed = %+v err=%v, want unavailable", projected, rerr)
	}
	gate := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: resolver, Secrets: s.catalog,
		Batches:        &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
		DeploymentMode: testHandler.splitDeploymentModeProvider(),
		Now:            func() time.Time { return s.now },
	}
	var gen int64
	if err := testPool.QueryRow(ctx, `SELECT generation FROM tenant_model_config WHERE tenant_id=$1::uuid`, s.tenantID).Scan(&gen); err != nil {
		t.Fatalf("load tenant generation: %v", err)
	}
	fx := esBuildBatchFixture(t, s.tenantID, s.wsID, uuid.NewString(), gen, 1, "model-gs", splitllm.TemplateBodyDigest(s.tplBody), s.now)
	gate.Batches.(*fakeSplitBatchStore).batches[fx.rec.ID] = fx.rec
	for _, call := range []struct {
		name string
		fn   func() error
	}{
		{"resolve", func() error { _, e := gate.ResolveForJob(ctx, fx.job); return e }},
		{"send", func() error { _, e := gate.LockSend(ctx, fx.job); return e }},
		{"writeback", func() error { _, e := gate.LockWriteBack(ctx, fx.job); return e }},
	} {
		if err := call.fn(); !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("legacy egress closed %s error = %v, want revoked", call.name, err)
		}
	}
	invoker := &esFakeInvoker{}
	writer := &esFakeWriter{}
	worker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: gate,
		Secrets:    s.catalog.SecretResolver(),
		Invoker:    invoker,
		Writer:     writer,
		Now:        func() time.Time { return s.now },
	})
	if err := worker.Process(ctx, fx.job); !errors.Is(err, splitllm.ErrRevoked) && !errors.Is(err, splitllm.ErrStale) {
		t.Fatalf("legacy egress closed worker error = %v, want revoked/stale", err)
	}
	if invoker.count() != 0 || writer.count() != 0 {
		t.Fatalf("legacy egress closed worker outbound=%d writeback=%d, want 0/0", invoker.count(), writer.count())
	}
}

// gsFlipEgressDB flips the marker egress flag immediately after the switch
// initial mode read, simulating a concurrent close between preflight and the
// conditional pause update.
type gsFlipEgressDB struct {
	*pgxpool.Pool
	flipped bool
}

func (d *gsFlipEgressDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := d.Pool.QueryRow(ctx, sql, args...)
	if !d.flipped && strings.Contains(sql, "FROM model_api_deployment_mode") {
		return gsFlipEgressRow{row: row, flip: func() {
			d.flipped = true
			_, _ = d.Pool.Exec(context.Background(), `UPDATE model_api_deployment_mode SET egress_enabled=false WHERE name='current'`)
		}}
	}
	return row
}

type gsFlipEgressRow struct {
	row  pgx.Row
	flip func()
}

func (r gsFlipEgressRow) Scan(dest ...any) error {
	if err := r.row.Scan(dest...); err != nil {
		return err
	}
	r.flip()
	return nil
}

// TestModelAPIGSSwitchPauseRequiresEgressOpen verifies the conditional switch
// pause update only accepts a marker with legacy mode and explicit open egress:
// an egress close racing after the initial mode read rejects without pausing,
// mutating the marker, enabling tenant configuration or leaving egress open.
func TestModelAPIGSSwitchPauseRequiresEgressOpen(t *testing.T) {
	ctx := context.Background()
	s := gsNewScenario(t, "gs-switch-pause-egress")
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	gsSeedLegacySharedState(t, 915)
	gsSeedWorkspaceSplitConfig(t, s.tenantID, s.wsID,
		map[string]string{"epic": "p1"},
		map[string]string{"epic": "agent-legacy"},
		map[string]map[string]string{"epic": {"p1": "agent-legacy"}})
	list := s.signedList(s.spec)
	importOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionImport, list)
	if _, err := collabv1.ImportApprovedTenant(ctx, testPool, importOpts, list, s.spec); err != nil {
		t.Fatalf("import approved tenant: %v", err)
	}
	var beforeMode string
	var beforeEgress, beforePaused bool
	var beforeRev int64
	if err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev
		FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&beforeMode, &beforeEgress, &beforePaused, &beforeRev); err != nil {
		t.Fatalf("load marker before switch: %v", err)
	}
	beforeRejected := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonModeClosed)

	db := &gsFlipEgressDB{Pool: testPool}
	switchOpts := s.listOptions(s.policy, s.operatorID, s.operatorPriv, collabv1.DeploymentProofActionSwitch, list)
	_, err := collabv1.SwitchToTenantMode(ctx, db, switchOpts, list)
	gsRequireDeploymentReason(t, err, collabv1.DeploymentReasonModeClosed)
	if !db.flipped {
		t.Fatal("test did not flip egress between mode read and switch pause")
	}
	if got := gsAuditCount(t, "", collabv1.ModelAPIActionSwitchRejected, "denied", collabv1.DeploymentReasonModeClosed) - beforeRejected; got != 1 {
		t.Fatalf("closed switch rejection audit rows = %d, want 1", got)
	}
	var afterMode string
	var afterEgress, afterPaused bool
	var afterRev int64
	if err := testPool.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev
		FROM model_api_deployment_mode WHERE name='current'
	`).Scan(&afterMode, &afterEgress, &afterPaused, &afterRev); err != nil {
		t.Fatalf("load marker after rejected switch: %v", err)
	}
	if afterMode != modelapi.DeploymentModeLegacy || afterEgress || afterPaused || afterRev != beforeRev {
		t.Fatalf("marker after egress-close race = mode:%s egress:%v paused:%v rev:%d, want legacy/false/false/%d",
			afterMode, afterEgress, afterPaused, afterRev, beforeRev)
	}
	if got := modelAPICount(t, `SELECT count(*) FROM tenant_model_config WHERE tenant_id=$1::uuid AND enabled`, s.tenantID); got != 0 {
		t.Fatalf("enabled tenant config rows after egress-close race = %d, want 0", got)
	}
	t.Setenv(splitllm.EnvConfigJSON, "{invalid-legacy-json")
	t.Setenv(splitllm.EnvConfigFile, "")
	if _, err := testHandler.legacySplitLLMLocalConfig()(); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("legacy loader after egress-close race = %v, want closed", err)
	}
}
