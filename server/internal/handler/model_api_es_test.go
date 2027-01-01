package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

func esPolicyControlsAllDisabled() splitllm.ProviderControls {
	return splitllm.ProviderControls{
		ToolsDisabled:              true,
		BrowsingDisabled:           true,
		CodeExecutionDisabled:      true,
		PersistentSessionsDisabled: true,
		DelegatedAnswersDisabled:   true,
	}
}

func esPolicyJSON(t *testing.T, env string, permit bool, controls splitllm.ProviderControls, limits splitllm.Limits, tenants, workspaces []string, templates []map[string]any) []byte {
	t.Helper()
	payload := map[string]any{
		"environment":              env,
		"production_egress_permit": permit,
		"provider_controls":        controls,
		"limits": map[string]any{
			"max_concurrency":          limits.MaxConcurrency,
			"max_requests_per_minute":  limits.MaxRequestsPerMinute,
			"max_cost_per_call_micros": limits.MaxCostPerCallMicros,
		},
		"tenant_whitelist":    tenants,
		"workspace_whitelist": workspaces,
		"templates":           templates,
	}
	raw, err := jsonMarshal(payload)
	if err != nil {
		t.Fatalf("marshal deployment policy: %v", err)
	}
	return raw
}

func esTemplate(profileID, templateID string, version int64, body string) map[string]any {
	return map[string]any{
		"profile_id":                       profileID,
		"template_id":                      templateID,
		"template_version":                 version,
		"body":                             body,
		"input_micros_per_million_tokens":  1000,
		"output_micros_per_million_tokens": 1000,
	}
}

func esDecodePolicy(t *testing.T, raw []byte) modelapi.DeploymentPolicy {
	t.Helper()
	policy, err := modelapi.DecodeDeploymentPolicy(raw)
	if err != nil {
		t.Fatalf("decode deployment policy: %v", err)
	}
	return policy
}

func esSeedConfig(t *testing.T, tenantID, actorID, baseURL, environment string, permit, enabled bool, limits map[string]int64, defaults map[string]string, secretVersion *string, rev, generation int64, policyDigest string, rotationPending bool) {
	t.Helper()
	limitsRaw, err := jsonMarshal(limits)
	if err != nil {
		t.Fatalf("marshal limits: %v", err)
	}
	defaultsRaw, err := jsonMarshal(defaults)
	if err != nil {
		t.Fatalf("marshal defaults: %v", err)
	}
	_, err = testPool.Exec(context.Background(), `
		INSERT INTO tenant_model_config (
			tenant_id, base_url, environment, egress_permit, enabled, limits, default_profiles,
			secret_version, rev, generation, digest, policy_digest, rotation_pending, created_by, updated_by
		) VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb,$7::jsonb,$8::uuid,$9,$10,'',$11,$12,$13::uuid,$13::uuid)
		ON CONFLICT (tenant_id) DO UPDATE SET
			base_url=EXCLUDED.base_url, environment=EXCLUDED.environment, egress_permit=EXCLUDED.egress_permit,
			enabled=EXCLUDED.enabled, limits=EXCLUDED.limits, default_profiles=EXCLUDED.default_profiles,
			secret_version=EXCLUDED.secret_version, rev=EXCLUDED.rev, generation=EXCLUDED.generation,
			policy_digest=EXCLUDED.policy_digest, rotation_pending=EXCLUDED.rotation_pending,
			updated_by=EXCLUDED.updated_by
	`, tenantID, baseURL, environment, permit, enabled, string(limitsRaw), string(defaultsRaw),
		secretVersion, rev, generation, policyDigest, rotationPending, actorID)
	if err != nil {
		t.Fatalf("seed tenant_model_config: %v", err)
	}
}

func esSeedProfile(t *testing.T, tenantID, profileID, label, model string, steps []string, enabled bool, maxInput, maxOutput, maxCost int64) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO tenant_model_profile (
			tenant_id, id, label, model, steps, enabled, max_input_bytes, max_output_tokens, max_cost_per_call_micros
		) VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (tenant_id, id) DO UPDATE SET
			label=EXCLUDED.label, model=EXCLUDED.model, steps=EXCLUDED.steps, enabled=EXCLUDED.enabled,
			max_input_bytes=EXCLUDED.max_input_bytes, max_output_tokens=EXCLUDED.max_output_tokens,
			max_cost_per_call_micros=EXCLUDED.max_cost_per_call_micros, deleted_at=NULL
	`, tenantID, profileID, label, model, steps, enabled, maxInput, maxOutput, maxCost)
	if err != nil {
		t.Fatalf("seed tenant_model_profile: %v", err)
	}
}

func esSeedChoices(t *testing.T, tenantID, workspaceID, actorID string, choiceRev int64, choices map[string]string) {
	t.Helper()
	ctx := context.Background()
	_, err := testPool.Exec(ctx, `
		INSERT INTO workspace_model_choice (tenant_id, workspace_id, choice_rev, updated_by)
		VALUES ($1::uuid,$2::uuid,$3,$4::uuid)
		ON CONFLICT (tenant_id, workspace_id) DO UPDATE SET choice_rev=EXCLUDED.choice_rev, updated_by=EXCLUDED.updated_by
	`, tenantID, workspaceID, choiceRev, actorID)
	if err != nil {
		t.Fatalf("seed workspace_model_choice: %v", err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM workspace_model_choice_item WHERE tenant_id=$1::uuid AND workspace_id=$2::uuid`, tenantID, workspaceID); err != nil {
		t.Fatalf("clear choice items: %v", err)
	}
	for step, profileID := range choices {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO workspace_model_choice_item (tenant_id, workspace_id, step, profile_id)
			VALUES ($1::uuid,$2::uuid,$3,$4)
		`, tenantID, workspaceID, step, profileID); err != nil {
			t.Fatalf("seed choice item: %v", err)
		}
	}
}

func esSecretVersionPtr(id uuid.UUID) *string {
	s := id.String()
	return &s
}

func esTestResolver(t *testing.T, policy modelapi.DeploymentPolicy, catalog *modelapi.SecretCatalog, now time.Time) *modelapi.Resolver {
	t.Helper()
	return modelapi.NewResolver(modelapi.ResolverDeps{
		DB:      testPool,
		Policy:  policy,
		Secrets: catalog,
		Now:     func() time.Time { return now },
	})
}

func TestModelAPIResolverTenantIsolationLimitsAndStableWhitelist(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	fixture := newCSFixture(t)
	tenantA, adminA := newModelAPITenant(t)
	tenantB, adminB := newModelAPITenant(t)
	ownerA := newModelAPIUserWithTenantRole(t, tenantA, "member", "active")
	ownerB := newModelAPIUserWithTenantRole(t, tenantB, "member", "active")
	wsA1 := newModelAPIWorkspace(t, tenantA, "res-a1", map[string]string{ownerA: "owner"})
	wsA2 := newModelAPIWorkspace(t, tenantA, "res-a2", map[string]string{ownerA: "owner"})
	wsB1 := newModelAPIWorkspace(t, tenantB, "res-b1", map[string]string{ownerB: "owner"})

	baseA := "https://tenant-a.example.test/v1"
	baseB := "https://tenant-b.example.test/v1"
	upstreamSecretA := "upstream-secret-a-plaintext"
	upstreamSecretB := "upstream-secret-b-plaintext"
	verA := fixture.addVersion(tenantA, upstreamSecretA, baseA, "production", now.Add(2*time.Hour), false)
	verB := fixture.addVersion(tenantB, upstreamSecretB, baseB, "production", now.Add(2*time.Hour), false)
	catalog, err := modelapi.LoadSecretCatalogFromEnv()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	policyLimits := splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000}
	templates := []map[string]any{
		esTemplate("p1", "tpl-one", 1, "template body one for tenant A"),
		esTemplate("p2", "tpl-two", 2, "template body two for tenant B"),
	}
	policy := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), policyLimits,
		[]string{tenantA, tenantB}, []string{wsA1, wsA2, wsB1}, templates))
	digest := policy.Digest()
	if digest == "" {
		t.Fatal("policy digest empty")
	}

	esSeedConfig(t, tenantA, adminA, baseA, "production", true, true,
		map[string]int64{"max_concurrency": 2, "max_requests_per_minute": 50, "max_cost_per_call_micros": 20000},
		map[string]string{"epic": "p2", "story": "p1", "issue": "p1"},
		esSecretVersionPtr(verA), 3, 701, digest, false)
	esSeedProfile(t, tenantA, "p1", "Profile one", "model-a", []string{"epic", "story", "issue"}, true, 4096, 1024, 10000)
	esSeedProfile(t, tenantA, "p2", "Profile two", "model-a2", []string{"epic"}, true, 4096, 1024, 12000)
	esSeedChoices(t, tenantA, wsA1, ownerA, 2, map[string]string{"epic": "p2"})
	esSeedChoices(t, tenantA, wsA2, ownerA, 4, map[string]string{})

	esSeedConfig(t, tenantB, adminB, baseB, "production", true, true,
		map[string]int64{"max_concurrency": 10, "max_requests_per_minute": 500, "max_cost_per_call_micros": 99000},
		map[string]string{"epic": "p2", "story": "p2", "issue": "p2"},
		esSecretVersionPtr(verB), 1, 702, digest, false)
	esSeedProfile(t, tenantB, "p2", "Profile two", "model-b", []string{"epic", "story", "issue"}, true, 4096, 1024, 9000)
	esSeedChoices(t, tenantB, wsB1, ownerB, 1, map[string]string{"story": "p2"})

	resolver := esTestResolver(t, policy, catalog, now)
	const workers = 12
	var wg sync.WaitGroup
	errCh := make(chan error, workers*5)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for iter := 0; iter < 5; iter++ {
				switch (worker + iter) % 3 {
				case 0:
					res, err := resolver.Resolve(context.Background(), tenantA, wsA1)
					if err != nil {
						errCh <- fmt.Errorf("resolve A1: %w", err)
						return
					}
					if !res.Available || res.Reason != "" {
						errCh <- fmt.Errorf("A1 unavailable: %s", res.Reason)
						return
					}
					cfg := res.Config
					if cfg.BaseURL != baseA || cfg.Generation != 701 || cfg.Environment != "production" ||
						cfg.Limits.MaxConcurrency != 4 || cfg.Limits.MaxRequestsPerMinute != 60 ||
						cfg.Limits.MaxCostPerCallMicros != 15000 ||
						cfg.Limits.MaxConcurrencyPerTenant != 2 || cfg.Limits.MaxRequestsPerMinutePerTenant != 50 ||
						cfg.Limits.MaxCostPerTenantMicros != 15000*60 || cfg.Limits.CostWindowMinutes != 1 {
						errCh <- fmt.Errorf("A1 config mismatch: %+v", cfg)
						return
					}
					wantWhitelist := []string{wsA1, wsA2}
					sort.Strings(wantWhitelist)
					if len(cfg.WorkspaceWhitelist) != 2 || cfg.WorkspaceWhitelist[0] != wantWhitelist[0] || cfg.WorkspaceWhitelist[1] != wantWhitelist[1] {
						errCh <- fmt.Errorf("A1 whitelist not stable full tenant set: %+v", cfg.WorkspaceWhitelist)
						return
					}
					expectedRef, _ := catalog.SecretRef(uuid.MustParse(tenantA), verA)
					if cfg.SecretRef != expectedRef || strings.Contains(expectedRef, upstreamSecretA) {
						errCh <- fmt.Errorf("A1 secret ref mismatch: %q", cfg.SecretRef)
						return
					}
					if len(cfg.Profiles) != 2 || len(cfg.Templates) != 2 {
						errCh <- fmt.Errorf("A1 profiles/templates = %d/%d", len(cfg.Profiles), len(cfg.Templates))
						return
					}
					for _, tpl := range cfg.Templates {
						if (tpl.ID == "tpl-one" && tpl.Digest != splitllm.TemplateBodyDigest("template body one for tenant A")) ||
							(tpl.ID == "tpl-two" && tpl.Digest != splitllm.TemplateBodyDigest("template body two for tenant B")) {
							errCh <- fmt.Errorf("A1 template digest mismatch: %+v", tpl)
							return
						}
					}
					if res.Choices["epic"] != "p2" || res.ChoiceRev != 2 || res.PolicyRev != 3 ||
						!res.State.Enabled || res.State.Generation != 701 || res.State.Rev != 3 ||
						res.State.Digest != cfg.Digest() || res.CatalogFingerprint != catalog.Fingerprint() {
						errCh <- fmt.Errorf("A1 state/choices mismatch: %+v", res)
						return
					}
				case 1:
					res1, err := resolver.Resolve(context.Background(), tenantA, wsA2)
					if err != nil {
						errCh <- fmt.Errorf("resolve A2: %w", err)
						return
					}
					resA1, err := resolver.Resolve(context.Background(), tenantA, wsA1)
					if err != nil {
						errCh <- fmt.Errorf("resolve A1 compare: %w", err)
						return
					}
					if !res1.Available || len(res1.Choices) != 0 || res1.ChoiceRev != 4 || res1.PolicyRev != 5 {
						errCh <- fmt.Errorf("A2 choices mismatch: %+v", res1)
						return
					}
					// Tenant-scoped Config and State digest are independent of the
					// current workspace choice and identical across workspaces.
					if res1.Config.Digest() != resA1.Config.Digest() || res1.State.Digest != resA1.State.Digest ||
						res1.Config.BaseURL != resA1.Config.BaseURL || res1.PolicyRev == resA1.PolicyRev {
						errCh <- fmt.Errorf("A1/A2 shared tenant config mismatch")
						return
					}
				case 2:
					res, err := resolver.Resolve(context.Background(), tenantB, wsB1)
					if err != nil {
						errCh <- fmt.Errorf("resolve B1: %w", err)
						return
					}
					cfg := res.Config
					if !res.Available || cfg.BaseURL != baseB || cfg.Generation != 702 ||
						cfg.Limits.MaxConcurrency != 4 || cfg.Limits.MaxRequestsPerMinute != 60 ||
						cfg.Limits.MaxCostPerCallMicros != 15000 ||
						cfg.Limits.MaxConcurrencyPerTenant != 4 || cfg.Limits.MaxRequestsPerMinutePerTenant != 60 ||
						cfg.Limits.MaxCostPerTenantMicros != 15000*60 || cfg.Limits.CostWindowMinutes != 1 {
						errCh <- fmt.Errorf("B config mismatch: %+v", cfg)
						return
					}
					if len(cfg.Profiles) != 1 || cfg.Profiles[0].Model != "model-b" || len(cfg.WorkspaceWhitelist) != 1 || cfg.WorkspaceWhitelist[0] != wsB1 {
						errCh <- fmt.Errorf("B profiles/whitelist mismatch: %+v", cfg)
						return
					}
					expectedRef, _ := catalog.SecretRef(uuid.MustParse(tenantB), verB)
					if cfg.SecretRef != expectedRef || res.Choices["story"] != "p2" || res.ChoiceRev != 1 || res.PolicyRev != 2 {
						errCh <- fmt.Errorf("B secret/choices mismatch: %+v", res)
						return
					}
					raw := fmt.Sprintf("%+v", res)
					for _, forbidden := range []string{upstreamSecretA, upstreamSecretB} {
						if strings.Contains(raw, forbidden) {
							errCh <- fmt.Errorf("resolution leaked credential %q", forbidden)
							return
						}
					}
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

type esResolverScenario struct {
	name      string
	setup     func(t *testing.T, env *esScenarioEnv)
	policy    func(env *esScenarioEnv) modelapi.DeploymentPolicy
	wantAvail bool
	wantCode  modelapi.Reason
}

type esScenarioEnv struct {
	tenantID string
	adminID  string
	ownerID  string
	wsID     string
	wsOther  string
	baseURL  string
	verID    uuid.UUID
	fixture  *csFixture
	limits   splitllm.Limits
	tplBody  string
}

func esRunScenario(t *testing.T, sc esResolverScenario) modelapi.Resolved {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	ownerID := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, "scenario-ws", map[string]string{ownerID: "owner"})
	wsOther := newModelAPIWorkspace(t, tenantID, "scenario-other", map[string]string{ownerID: "owner"})
	baseURL := "https://scenario.example.test/v1"
	verID := fixture.addVersion(tenantID, "scenario-secret-plaintext", baseURL, "production", now.Add(2*time.Hour), false)
	env := &esScenarioEnv{
		tenantID: tenantID, adminID: adminID, ownerID: ownerID, wsID: wsID, wsOther: wsOther,
		baseURL: baseURL, verID: verID, fixture: fixture,
		limits:  splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
		tplBody: "scenario server template body",
	}
	policy := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
		[]string{tenantID}, []string{wsID, wsOther},
		[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
	digest := policy.Digest()
	defaults := map[string]string{"epic": "p1", "story": "p1", "issue": "p1"}
	esSeedConfig(t, tenantID, adminID, baseURL, "production", true, true,
		map[string]int64{"max_concurrency": 2, "max_requests_per_minute": 50, "max_cost_per_call_micros": 12000},
		defaults, esSecretVersionPtr(verID), 1, 900, digest, false)
	esSeedProfile(t, tenantID, "p1", "Scenario profile", "model-scenario", []string{"epic", "story", "issue"}, true, 4096, 1024, 8000)
	if sc.setup != nil {
		sc.setup(t, env)
	}
	catalog, err := modelapi.LoadSecretCatalogFromEnv()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	if sc.policy != nil {
		policy = sc.policy(env)
	}
	resolver := esTestResolver(t, policy, catalog, now)
	res, err := resolver.Resolve(context.Background(), tenantID, wsID)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if res.Available != sc.wantAvail {
		t.Fatalf("available = %v reason=%s, want available=%v (%s)", res.Available, res.Reason, sc.wantAvail, sc.name)
	}
	if sc.wantCode != "" && res.Reason != sc.wantCode {
		t.Fatalf("reason = %s, want %s (%s)", res.Reason, sc.wantCode, sc.name)
	}
	if !res.Available {
		if res.Config.Enabled || res.State.Enabled {
			t.Fatalf("unavailable resolution kept enabled config/state (%s)", sc.name)
		}
	}
	return res
}

func TestModelAPIResolverAvailabilityPolicyAndCredentialMatrix(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "missing", wantCode: modelapi.ReasonMissing,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `DELETE FROM tenant_model_config WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("delete config: %v", err)
				}
			},
		})
	})
	t.Run("disabled", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "disabled", wantCode: modelapi.ReasonDisabled,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET enabled=false WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("disable: %v", err)
				}
			},
		})
	})
	t.Run("rotation pending", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "rotation pending", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET rotation_pending=true WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("set rotation pending: %v", err)
				}
			},
		})
	})
	t.Run("egress permit missing", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "egress permit", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET egress_permit=false WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("clear egress: %v", err)
				}
			},
		})
	})
	t.Run("environment mismatch", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "environment", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET environment='staging' WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("change env: %v", err)
				}
			},
		})
	})
	t.Run("no secret version", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "no secret", wantCode: modelapi.ReasonNoSecret,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET secret_version=NULL WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("null secret: %v", err)
				}
			},
		})
	})
	t.Run("secret revoked", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "revoked secret", wantCode: modelapi.ReasonNoSecret,
			setup: func(t *testing.T, env *esScenarioEnv) {
				env.fixture.setRevoked(env.verID, true)
			},
		})
	})
	t.Run("secret endpoint mismatch", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "endpoint mismatch", wantCode: modelapi.ReasonNoSecret,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET base_url='https://other.example.test/v1' WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("change base url: %v", err)
				}
			},
		})
	})
	if t.Run("policy digest mismatch", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "policy digest mismatch", wantCode: modelapi.ReasonStale,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest='sha256:stale' WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("stale digest: %v", err)
				}
			},
		})
	}); t.Failed() {
		t.Fatal("policy digest mismatch failed")
	}
	t.Run("template changed after compile disables until recompile", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "template changed", wantCode: modelapi.ReasonStale,
			policy: func(env *esScenarioEnv) modelapi.DeploymentPolicy {
				return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
					[]string{env.tenantID}, []string{env.wsID, env.wsOther},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, "changed template body")}))
			},
		})
	})
	t.Run("whitelist change disables until recompile", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "whitelist changed", wantCode: modelapi.ReasonStale,
			policy: func(env *esScenarioEnv) modelapi.DeploymentPolicy {
				return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
					[]string{env.tenantID}, []string{env.wsID},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
			},
		})
	})
	t.Run("tenant not whitelisted", func(t *testing.T) {
		outerTenant := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
		policyFn := func(env *esScenarioEnv) modelapi.DeploymentPolicy {
			return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
				[]string{outerTenant}, []string{env.wsID, env.wsOther},
				[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
		}
		esRunScenario(t, esResolverScenario{
			name: "tenant whitelist", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				// Store the digest of the policy that does not include the tenant
				// so only the whitelist check rejects it.
				otherPolicy := policyFn(env)
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, otherPolicy.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: policyFn,
		})
	})
	t.Run("workspace not whitelisted", func(t *testing.T) {
		policyFn := func(env *esScenarioEnv) modelapi.DeploymentPolicy {
			return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
				[]string{env.tenantID}, []string{env.wsOther},
				[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
		}
		esRunScenario(t, esResolverScenario{
			name: "workspace whitelist", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				p := policyFn(env)
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, p.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: policyFn,
		})
	})
	t.Run("tenant suspended", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "tenant suspended", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant SET status='suspended' WHERE id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("suspend tenant: %v", err)
				}
			},
		})
	})
	t.Run("provider auth failure generation unavailable", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "provider unavailable generation", wantCode: modelapi.ReasonUpstream,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `
					UPDATE tenant_model_config SET provider_unavailable_generation=900 WHERE tenant_id=$1::uuid
				`, env.tenantID); err != nil {
					t.Fatalf("mark provider unavailable generation: %v", err)
				}
			},
		})
	})
	t.Run("incomplete defaults", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "incomplete defaults", wantCode: modelapi.ReasonInvalid,
			setup: func(t *testing.T, env *esScenarioEnv) {
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET default_profiles='{"epic":"p1"}'::jsonb WHERE tenant_id=$1::uuid`, env.tenantID); err != nil {
					t.Fatalf("incomplete defaults: %v", err)
				}
			},
		})
	})
	t.Run("missing deployment template binding", func(t *testing.T) {
		policyFn := func(env *esScenarioEnv) modelapi.DeploymentPolicy {
			return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
				[]string{env.tenantID}, []string{env.wsID, env.wsOther}, []map[string]any{}))
		}
		esRunScenario(t, esResolverScenario{
			name: "missing template", wantCode: modelapi.ReasonInvalid,
			setup: func(t *testing.T, env *esScenarioEnv) {
				p := policyFn(env)
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, p.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: policyFn,
		})
	})
	t.Run("profile cost exceeds stricter deployment ceiling", func(t *testing.T) {
		strictLimits := splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 5000}
		policyFn := func(env *esScenarioEnv) modelapi.DeploymentPolicy {
			return esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), strictLimits,
				[]string{env.tenantID}, []string{env.wsID, env.wsOther},
				[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
		}
		esRunScenario(t, esResolverScenario{
			name: "profile cost", wantCode: modelapi.ReasonInvalid,
			setup: func(t *testing.T, env *esScenarioEnv) {
				p := policyFn(env)
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, p.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: policyFn,
		})
	})
	t.Run("deployment permit off", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "deployment permit off", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				p := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
					[]string{env.tenantID}, []string{env.wsID, env.wsOther},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, p.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: func(env *esScenarioEnv) modelapi.DeploymentPolicy {
				return esDecodePolicy(t, esPolicyJSON(t, "production", false, esPolicyControlsAllDisabled(), env.limits,
					[]string{env.tenantID}, []string{env.wsID, env.wsOther},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
			},
		})
	})
	t.Run("deployment control enabled", func(t *testing.T) {
		esRunScenario(t, esResolverScenario{
			name: "control enabled", wantCode: modelapi.ReasonPolicyDenied,
			setup: func(t *testing.T, env *esScenarioEnv) {
				p := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), env.limits,
					[]string{env.tenantID}, []string{env.wsID, env.wsOther},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
				if _, err := testPool.Exec(context.Background(), `UPDATE tenant_model_config SET policy_digest=$2 WHERE tenant_id=$1::uuid`, env.tenantID, p.Digest()); err != nil {
					t.Fatalf("set digest: %v", err)
				}
			},
			policy: func(env *esScenarioEnv) modelapi.DeploymentPolicy {
				controls := esPolicyControlsAllDisabled()
				controls.BrowsingDisabled = false
				return esDecodePolicy(t, esPolicyJSON(t, "production", true, controls, env.limits,
					[]string{env.tenantID}, []string{env.wsID, env.wsOther},
					[]map[string]any{esTemplate("p1", "tpl-one", 1, env.tplBody)}))
			},
		})
	})
}

// fakeSplitBatchStore serves one persisted batch per ID for gate ownership
// checks without touching the collab split tables.
type fakeSplitBatchStore struct {
	mu      sync.Mutex
	batches map[string]collabv1.SplitBatchRecord
}

func (f *fakeSplitBatchStore) GetBatch(_ context.Context, tenantID, batchID string) (collabv1.SplitBatchRecord, *collabv1.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.batches[batchID]
	if !ok || rec.Scope.TenantID != tenantID {
		return collabv1.SplitBatchRecord{}, collabv1.ErrNotFound()
	}
	return rec, nil
}

func (f *fakeSplitBatchStore) GetReceipt(context.Context, collabv1.Scope, string, string, string) (collabv1.SplitReceiptRecord, bool, *collabv1.Error) {
	return collabv1.SplitReceiptRecord{}, false, nil
}

func (f *fakeSplitBatchStore) RunSplitTx(context.Context, collabv1.Scope, []string, func(context.Context, collabv1.SplitTx) *collabv1.Error) *collabv1.Error {
	return collabv1.ErrInternal()
}

type esBatchFixture struct {
	rec       collabv1.SplitBatchRecord
	job       splitllm.Job
	projectID string
	callID    string
	agentID   string
}

func esBuildBatchFixture(t *testing.T, tenantID, workspaceID, projectID string, generation, policyRev int64, model, templateDigest string, now time.Time) esBatchFixture {
	t.Helper()
	batchID := uuid.NewString()
	attemptID := uuid.NewString()
	callID := uuid.NewString()
	agentID := uuid.NewString()
	profileID := "p1"
	step := collabv1.SplitStep{
		Kind: "epic", AgentID: &agentID, ProfileID: &profileID,
		Generation: generation, Model: model, TemplateDigest: templateDigest, PolicyRev: policyRev,
	}
	attempt := collabv1.SplitAttemptRecord{
		ID: attemptID, Step: "epic", Attempt: 1, Rev: 1, AgentID: agentID,
		Executor: collabv1.SplitExecutorExternal, ProfileID: profileID,
		Generation: generation, Model: model, TemplateDigest: templateDigest, PolicyRev: policyRev,
		CallID: callID, Status: "pending", Deadline: now.Add(time.Minute),
	}
	rec := collabv1.SplitBatchRecord{
		ID: batchID,
		Scope: collabv1.Scope{
			Kind: collabv1.ScopeKindProject, TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID,
		},
		Executor:   collabv1.SplitExecutorExternal,
		Generation: generation,
		Steps:      []collabv1.SplitStep{step},
		Attempts:   []collabv1.SplitAttemptRecord{attempt},
	}
	job := splitllm.Job{
		ID: uuid.NewString(), TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID,
		BatchID: batchID, AttemptID: attemptID, CallID: callID,
		SourceKind: "requirement", SourceID: uuid.NewString(), SourceRev: 1,
		BaselineID: uuid.NewString(), SnapshotHash: "sha256:snapshot",
		Step: "epic", Attempt: 1, Executor: collabv1.SplitExecutorExternal,
		ProfileID: profileID, AgentID: agentID, Generation: generation, PolicyRev: policyRev,
		Model: model, TemplateDigest: templateDigest, ActorID: uuid.NewString(),
		Deadline: now.Add(time.Minute),
	}
	return esBatchFixture{rec: rec, job: job, projectID: projectID, callID: callID, agentID: agentID}
}

type esFakeInvoker struct {
	mu     sync.Mutex
	calls  []splitllm.Invocation
	invoke func(context.Context, splitllm.Invocation) (splitllm.Result, error)
}

func (f *esFakeInvoker) Invoke(ctx context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, inv)
	fn := f.invoke
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, inv)
	}
	return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 0}, nil
}

func (f *esFakeInvoker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type esFakeWriter struct {
	mu      sync.Mutex
	writes  []splitllm.Job
	results []splitllm.Result
}

func (f *esFakeWriter) WriteBack(_ context.Context, job splitllm.Job, result splitllm.Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.writes = append(f.writes, job)
	f.results = append(f.results, result)
	return nil
}

func (f *esFakeWriter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

type esGateEnv struct {
	tenantID  string
	adminID   string
	ownerID   string
	wsID      string
	projectID string
	baseURL   string
	secret    string
	verID     uuid.UUID
	policy    modelapi.DeploymentPolicy
	catalog   *modelapi.SecretCatalog
	resolver  *modelapi.Resolver
	batches   *fakeSplitBatchStore
	gate      *collabv1.ModelAPISplitTenantGate
	now       time.Time
	fixture   *csFixture
}

func esSetupGateEnv(t *testing.T) *esGateEnv {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Second)
	fixture := newCSFixture(t)
	tenantID, adminID := newModelAPITenant(t)
	ownerID := newModelAPIUserWithTenantRole(t, tenantID, "member", "active")
	wsID := newModelAPIWorkspace(t, tenantID, "gate-ws", map[string]string{ownerID: "owner"})
	baseURL := "https://gate.example.test/v1"
	secret := "gate-upstream-secret-plaintext"
	verID := fixture.addVersion(tenantID, secret, baseURL, "production", now.Add(2*time.Hour), false)
	catalog, err := modelapi.LoadSecretCatalogFromEnv()
	if err != nil {
		t.Fatalf("load catalog: %v", err)
	}
	tplBody := "gate template body"
	limits := splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000}
	policy := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(), limits,
		[]string{tenantID}, []string{wsID},
		[]map[string]any{esTemplate("p1", "tpl-gate", 1, tplBody)}))
	esSeedConfig(t, tenantID, adminID, baseURL, "production", true, true,
		map[string]int64{"max_concurrency": 2, "max_requests_per_minute": 50, "max_cost_per_call_micros": 12000},
		map[string]string{"epic": "p1", "story": "p1", "issue": "p1"},
		esSecretVersionPtr(verID), 1, 801, policy.Digest(), false)
	esSeedProfile(t, tenantID, "p1", "Gate profile", "model-gate", []string{"epic", "story", "issue"}, true, 4096, 1024, 8000)
	resolver := esTestResolver(t, policy, catalog, now)
	return &esGateEnv{
		tenantID: tenantID, adminID: adminID, ownerID: ownerID, wsID: wsID, projectID: uuid.NewString(),
		baseURL: baseURL, secret: secret, verID: verID, policy: policy, catalog: catalog,
		resolver: resolver, batches: &fakeSplitBatchStore{batches: map[string]collabv1.SplitBatchRecord{}},
		now: now, fixture: fixture,
	}
}

func (e *esGateEnv) templateDigest() string { return splitllm.TemplateBodyDigest("gate template body") }

func (e *esGateEnv) newGate() *collabv1.ModelAPISplitTenantGate {
	return &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: e.resolver, Secrets: e.catalog, Batches: e.batches,
		Now: func() time.Time { return e.now },
	}
}

func (e *esGateEnv) addBatch(t *testing.T, generation, policyRev int64) esBatchFixture {
	t.Helper()
	fx := esBuildBatchFixture(t, e.tenantID, e.wsID, e.projectID, generation, policyRev, "model-gate", e.templateDigest(), e.now)
	e.batches.mu.Lock()
	e.batches.batches[fx.rec.ID] = fx.rec
	e.batches.mu.Unlock()
	return fx
}

func TestModelAPISplitTenantGateOwnershipFenceAndWorkerRace(t *testing.T) {
	ctx := context.Background()
	env := esSetupGateEnv(t)
	gate := env.newGate()
	jobFx := env.addBatch(t, 801, 1)
	job := jobFx.job

	// Ownership: every mismatch between queue job facts and persisted batch /
	// attempt facts is refused before resolution or provider egress.
	if scope, err := gate.ResolveForJob(ctx, job); err != nil || scope.State.Generation != 801 || scope.PolicyRev != 1 ||
		scope.Config.BaseURL != env.baseURL || scope.Config.Profiles[0].Model != "model-gate" {
		t.Fatalf("ResolveForJob = %+v err=%v", scope, err)
	}
	badJobs := []func(*splitllm.Job){
		func(j *splitllm.Job) { j.BatchID = uuid.NewString() },
		func(j *splitllm.Job) { j.ProjectID = uuid.NewString() },
		func(j *splitllm.Job) { j.WorkspaceID = uuid.NewString() },
		func(j *splitllm.Job) { j.TenantID = uuid.NewString() },
		func(j *splitllm.Job) { j.AttemptID = uuid.NewString() },
		func(j *splitllm.Job) { j.CallID = uuid.NewString() },
		func(j *splitllm.Job) { j.AgentID = uuid.NewString() },
		func(j *splitllm.Job) { j.ProfileID = "p2" },
		func(j *splitllm.Job) { j.Generation = 999 },
		func(j *splitllm.Job) { j.PolicyRev = 99 },
		func(j *splitllm.Job) { j.Model = "other-model" },
		func(j *splitllm.Job) { j.TemplateDigest = splitllm.TemplateBodyDigest("other") },
	}
	for i, mutate := range badJobs {
		bad := job
		mutate(&bad)
		if _, err := gate.ResolveForJob(ctx, bad); err == nil {
			t.Fatalf("ownership mismatch %d accepted", i)
		}
		if _, err := gate.LockSend(ctx, bad); err == nil {
			t.Fatalf("ownership mismatch %d acquired send fence", i)
		}
		if _, err := gate.LockWriteBack(ctx, bad); err == nil {
			t.Fatalf("ownership mismatch %d acquired write-back fence", i)
		}
	}

	// A mock batch that disagrees with its persisted scope is also refused.
	wrongScope := jobFx.rec
	wrongScope.Scope.WorkspaceID = uuid.NewString()
	env.batches.mu.Lock()
	env.batches.batches[jobFx.rec.ID] = wrongScope
	env.batches.mu.Unlock()
	if _, err := gate.ResolveForJob(ctx, job); err == nil {
		t.Fatal("batch scope mismatch accepted")
	}
	env.batches.mu.Lock()
	env.batches.batches[jobFx.rec.ID] = jobFx.rec
	env.batches.mu.Unlock()

	// Shared tenant fence serializes configuration writers (FOR UPDATE) and
	// rejects sends while the tenant row is exclusively locked.
	lease, err := gate.LockSend(ctx, job)
	if err != nil {
		t.Fatalf("LockSend: %v", err)
	}
	blockedCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	tx, beginErr := testPool.Begin(blockedCtx)
	if beginErr == nil {
		var status string
		lockErr := tx.QueryRow(blockedCtx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, env.tenantID).Scan(&status)
		_ = tx.Rollback(context.Background())
		if lockErr == nil {
			cancel()
			lease.Release()
			t.Fatal("configuration writer acquired FOR UPDATE while send fence held")
		}
	} else {
		cancel()
		lease.Release()
		t.Fatalf("begin blocked tx: %v", beginErr)
	}
	cancel()
	lease.Release()

	exclusiveCtx, cancelEx := context.WithTimeout(ctx, 2*time.Second)
	defer cancelEx()
	exclusiveTx, err := testPool.Begin(exclusiveCtx)
	if err != nil {
		t.Fatalf("begin exclusive tx: %v", err)
	}
	defer exclusiveTx.Rollback(context.Background())
	var lockedStatus string
	if err := exclusiveTx.QueryRow(exclusiveCtx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, env.tenantID).Scan(&lockedStatus); err != nil {
		t.Fatalf("acquire tenant FOR UPDATE: %v", err)
	}
	sendCtx, cancelSend := context.WithTimeout(ctx, 250*time.Millisecond)
	if _, err := gate.LockSend(sendCtx, job); err == nil {
		cancelSend()
		t.Fatal("LockSend succeeded while tenant configuration writer held FOR UPDATE")
	}
	cancelSend()
	if err := exclusiveTx.Commit(exclusiveCtx); err != nil {
		t.Fatalf("commit exclusive tx: %v", err)
	}
	lease2, err := gate.LockSend(ctx, job)
	if err != nil {
		t.Fatalf("LockSend after writer commit: %v", err)
	}
	lease2.Release()

	// Worker integration: old call sends bytes (releases send fence), then a
	// configuration writer disables and advances generation. The earlier call's
	// result must not write back, while a new generation job is served only by
	// the new configuration.
	oldInvocationStarted := make(chan struct{})
	releaseOldResult := make(chan struct{})
	var startOnce sync.Once
	invoker := &esFakeInvoker{invoke: func(ctx context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		if inv.OnRequestWritten != nil {
			inv.OnRequestWritten()
		}
		startOnce.Do(func() { close(oldInvocationStarted) })
		if inv.Job.Generation == 801 {
			select {
			case <-releaseOldResult:
			case <-ctx.Done():
				return splitllm.Result{}, ctx.Err()
			}
		}
		return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 0}, nil
	}}
	writer := &esFakeWriter{}
	source := &esQueueSource{}
	oldWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: gate,
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    invoker,
		Writer:     writer,
		Source:     source,
		Now:        func() time.Time { return env.now },
	})
	oldDone := make(chan error, 1)
	go func() { oldDone <- oldWorker.Process(ctx, job) }()
	select {
	case <-oldInvocationStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("old generation invocation did not start")
	}

	// Verify the send fence was released once request bytes were written:
	// a configuration transaction can now take the exclusive tenant lock.
	txCtx, cancelTx := context.WithTimeout(ctx, 3*time.Second)
	defer cancelTx()
	cfgTx, err := testPool.Begin(txCtx)
	if err != nil {
		t.Fatalf("begin config tx: %v", err)
	}
	var st string
	if err := cfgTx.QueryRow(txCtx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, env.tenantID).Scan(&st); err != nil {
		_ = cfgTx.Rollback(context.Background())
		t.Fatalf("config writer blocked by released send fence: %v", err)
	}
	if _, err := cfgTx.Exec(txCtx, `
		UPDATE tenant_model_config
		SET enabled=true, generation=802, rev=2,
		    base_url='https://gate-new.example.test/v1'
		WHERE tenant_id=$1::uuid
	`, env.tenantID); err != nil {
		_ = cfgTx.Rollback(context.Background())
		t.Fatalf("advance generation: %v", err)
	}
	if err := cfgTx.Commit(txCtx); err != nil {
		t.Fatalf("commit config tx: %v", err)
	}

	// New generation requires a matching secret bound to the new endpoint.
	newBase := "https://gate-new.example.test/v1"
	newSecret := "gate-new-upstream-secret"
	newVer := env.fixture.addVersion(env.tenantID, newSecret, newBase, "production", env.now.Add(2*time.Hour), false)
	catalog2, err := modelapi.LoadSecretCatalogFromEnv()
	if err != nil {
		t.Fatalf("reload catalog: %v", err)
	}
	if _, err := testPool.Exec(ctx, `UPDATE tenant_model_config SET secret_version=$2::uuid WHERE tenant_id=$1::uuid`, env.tenantID, newVer); err != nil {
		t.Fatalf("bind new secret version: %v", err)
	}
	policyOld := env.policy
	policyNew := esDecodePolicy(t, esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
		splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
		[]string{env.tenantID}, []string{env.wsID},
		[]map[string]any{esTemplate("p1", "tpl-gate", 1, "gate template body")}))
	if policyNew.Digest() != policyOld.Digest() {
		t.Fatalf("unchanged policy digest moved")
	}
	resolver2 := esTestResolver(t, policyNew, catalog2, env.now)
	gate2 := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: resolver2, Secrets: catalog2, Batches: env.batches,
		Now: func() time.Time { return env.now },
	}
	newWorker2 := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: gate2,
		Secrets:    catalog2.SecretResolver(),
		Invoker:    invoker,
		Writer:     writer,
		Source:     source,
		Now:        func() time.Time { return env.now },
	})

	newFx := env.addBatch(t, 802, 1)
	if err := newWorker2.Process(ctx, newFx.job); err != nil {
		t.Fatalf("new generation process: %v", err)
	}
	if invoker.count() != 2 {
		t.Fatalf("invocation count = %d, want 2", invoker.count())
	}
	invoker.mu.Lock()
	newCall := invoker.calls[len(invoker.calls)-1]
	invoker.mu.Unlock()
	if newCall.Job.Generation != 802 || newCall.BaseURL != newBase || newCall.Model != "model-gate" || newCall.Secret != newSecret {
		t.Fatalf("new generation invocation = gen %d base %s model %s secret-ok %v", newCall.Job.Generation, newCall.BaseURL, newCall.Model, newCall.Secret == newSecret)
	}

	// Old worker observes the generation move: it cancels the in-flight call
	// if still active and refuses the stale write-back.
	if err := oldWorker.RefreshState(ctx); err != nil {
		t.Fatalf("old worker refresh: %v", err)
	}
	close(releaseOldResult)
	select {
	case err := <-oldDone:
		if err == nil {
			t.Fatal("old generation process succeeded after generation change")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("old generation process did not finish")
	}
	if writer.count() != 1 {
		t.Fatalf("write-back count = %d, want only the new generation write", writer.count())
	}
	writer.mu.Lock()
	writtenJob := writer.writes[0]
	writer.mu.Unlock()
	if writtenJob.Generation != 802 || writtenJob.BatchID != newFx.rec.ID {
		t.Fatalf("unexpected write-back job: generation=%d batch=%s", writtenJob.Generation, writtenJob.BatchID)
	}
}

type esQueueSource struct {
	mu   sync.Mutex
	jobs []splitllm.Job
}

func (s *esQueueSource) Claim(context.Context) (*splitllm.Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.jobs) == 0 {
		return nil, nil
	}
	job := s.jobs[0]
	s.jobs = s.jobs[1:]
	return &job, nil
}

func TestTenantSplitLLMWiringModeSelectionAndFailClosed(t *testing.T) {
	gsProtectDeploymentState(t)
	gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	now := time.Now().UTC().Truncate(time.Second)
	env := esSetupGateEnv(t)
	baseHandler := &Handler{DB: testPool, TxStarter: testPool}
	batches := env.batches
	_ = now

	t.Run("legacy default keeps tenant mode off", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "")
		if baseHandler.splitTenantModeRequested() {
			t.Fatal("empty mode must stay legacy")
		}
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive {
			t.Fatal("legacy mode reported live tenant wiring")
		}
	})
	t.Run("tenant mode without policy fails closed", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "tenant")
		t.Setenv(modelapi.EnvModelAPIPolicyJSON, "")
		t.Setenv(modelapi.EnvModelAPIPolicyFile, "")
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive || wiring.gate == nil || wiring.resolver == nil {
			t.Fatalf("missing policy wiring = %+v", wiring)
		}
		if _, err := wiring.gate.ResolveForJob(context.Background(), env.addBatch(t, 801, 1).job); err == nil {
			t.Fatal("fail-closed gate accepted a job without deployment policy")
		}
		res, rerr := wiring.resolver.ResolveSplitTenant(context.Background(), env.tenantID, env.wsID)
		if rerr != nil || res.Policy.Available || res.Config.Enabled || res.State.Enabled {
			t.Fatalf("fail-closed resolver served tenant: %+v err=%v", res, rerr)
		}
	})
	t.Run("unknown mode fails closed", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "unexpected")
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive {
			t.Fatal("unknown mode became live")
		}
		fx := env.addBatch(t, 801, 1)
		if _, err := wiring.gate.ResolveForJob(context.Background(), fx.job); err == nil {
			t.Fatal("unknown mode gate accepted a job")
		}
	})
	t.Run("tenant mode with valid policy and catalog resolves", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "tenant")
		gsSetDeploymentMode(t, modelapi.DeploymentModeTenant, true, false)
		policyRaw := esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
			splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
			[]string{env.tenantID}, []string{env.wsID},
			[]map[string]any{esTemplate("p1", "tpl-gate", 1, "gate template body")})
		t.Setenv(modelapi.EnvModelAPIPolicyJSON, string(policyRaw))
		t.Setenv(modelapi.EnvModelAPIPolicyFile, "")
		t.Setenv(modelapi.EnvModelAPISecretRoot, env.fixture.root)
		t.Setenv(modelapi.EnvModelAPISecretManifest, env.fixture.manifestPath)
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if !wiring.tenantModeLive || wiring.secrets == nil || wiring.gate == nil || wiring.resolver == nil {
			t.Fatalf("valid tenant wiring incomplete: %+v", wiring)
		}
		res, err := wiring.resolver.ResolveSplitTenant(context.Background(), env.tenantID, env.wsID)
		if err != nil || !res.Policy.Available || !res.State.Enabled || !res.Config.Enabled || res.Config.BaseURL != env.baseURL {
			t.Fatalf("tenant wiring resolution = %+v err=%v", res, err)
		}
	})
	t.Run("tenant mode with legacy marker fails closed", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "tenant")
		gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
		policyRaw := esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
			splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
			[]string{env.tenantID}, []string{env.wsID},
			[]map[string]any{esTemplate("p1", "tpl-gate", 1, "gate template body")})
		t.Setenv(modelapi.EnvModelAPIPolicyJSON, string(policyRaw))
		t.Setenv(modelapi.EnvModelAPIPolicyFile, "")
		t.Setenv(modelapi.EnvModelAPISecretRoot, env.fixture.root)
		t.Setenv(modelapi.EnvModelAPISecretManifest, env.fixture.manifestPath)
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive {
			t.Fatal("legacy marker allowed tenant-mode wiring")
		}
		if _, err := wiring.gate.ResolveForJob(context.Background(), env.addBatch(t, 801, 1).job); err == nil {
			t.Fatal("legacy marker tenant gate accepted a job")
		}
	})
	t.Run("tenant mode with missing marker fails closed", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "tenant")
		gsDeleteDeploymentMode(t)
		policyRaw := esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
			splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
			[]string{env.tenantID}, []string{env.wsID},
			[]map[string]any{esTemplate("p1", "tpl-gate", 1, "gate template body")})
		t.Setenv(modelapi.EnvModelAPIPolicyJSON, string(policyRaw))
		t.Setenv(modelapi.EnvModelAPIPolicyFile, "")
		t.Setenv(modelapi.EnvModelAPISecretRoot, env.fixture.root)
		t.Setenv(modelapi.EnvModelAPISecretManifest, env.fixture.manifestPath)
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive {
			t.Fatal("missing marker allowed tenant-mode wiring")
		}
		if _, err := wiring.gate.ResolveForJob(context.Background(), env.addBatch(t, 801, 1).job); err == nil {
			t.Fatal("missing marker tenant gate accepted a job")
		}
		gsSetDeploymentMode(t, modelapi.DeploymentModeLegacy, true, false)
	})
	t.Run("tenant mode missing catalog fails closed", func(t *testing.T) {
		t.Setenv(EnvSplitLLMMode, "tenant")
		policyRaw := esPolicyJSON(t, "production", true, esPolicyControlsAllDisabled(),
			splitllm.Limits{MaxConcurrency: 4, MaxRequestsPerMinute: 60, MaxCostPerCallMicros: 15000},
			[]string{env.tenantID}, []string{env.wsID},
			[]map[string]any{esTemplate("p1", "tpl-gate", 1, "gate template body")})
		t.Setenv(modelapi.EnvModelAPIPolicyJSON, string(policyRaw))
		t.Setenv(modelapi.EnvModelAPIPolicyFile, "")
		t.Setenv(modelapi.EnvModelAPISecretRoot, "")
		t.Setenv(modelapi.EnvModelAPISecretManifest, "")
		wiring := baseHandler.buildTenantSplitLLMWiring(batches)
		if wiring.tenantModeLive {
			t.Fatal("missing catalog wiring became live")
		}
		res, err := wiring.resolver.ResolveSplitTenant(context.Background(), env.tenantID, env.wsID)
		if err != nil || res.Policy.Available || res.Policy.UnavailableReason != string(modelapi.ReasonNoSecret) {
			t.Fatalf("missing catalog resolution = %+v err=%v", res, err)
		}
		fx := env.addBatch(t, 801, 1)
		if _, err := wiring.gate.ResolveForJob(context.Background(), fx.job); err == nil {
			t.Fatal("gate accepted job without catalog")
		}
	})
}

func TestModelAPISplitTenantGateProviderAuthFailurePersistsAcrossInstances(t *testing.T) {
	ctx := context.Background()
	env := esSetupGateEnv(t)
	failFx := env.addBatch(t, 801, 1)
	lateFx := env.addBatch(t, 801, 1)
	restartFx := env.addBatch(t, 801, 1)

	if res, err := env.resolver.Resolve(ctx, env.tenantID, env.wsID); err != nil || !res.Available {
		t.Fatalf("initial resolution unavailable: %+v err=%v", res, err)
	}

	// A second instance has an in-flight generation 801 call whose request
	// bytes are already written (send fence released) when the failing
	// instance receives the provider 401.
	lateGate := env.newGate()
	lateStarted := make(chan struct{})
	lateRelease := make(chan struct{})
	var lateOnce sync.Once
	lateInvoker := &esFakeInvoker{invoke: func(_ context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		if inv.OnRequestWritten != nil {
			inv.OnRequestWritten()
		}
		lateOnce.Do(func() { close(lateStarted) })
		<-lateRelease
		return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 0}, nil
	}}
	lateWriter := &esFakeWriter{}
	lateWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: lateGate,
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    lateInvoker,
		Writer:     lateWriter,
		Now:        func() time.Time { return env.now },
	})
	lateDone := make(chan error, 1)
	go func() { lateDone <- lateWorker.Process(ctx, lateFx.job) }()
	select {
	case <-lateStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("late generation 801 invocation did not start")
	}

	failInvoker := &esFakeInvoker{invoke: func(_ context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		if inv.OnRequestWritten != nil {
			inv.OnRequestWritten()
		}
		return splitllm.Result{ProviderStatus: 401, ErrorCode: splitllm.ErrorCodeFailed}, nil
	}}
	failWriter := &esFakeWriter{}
	failWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: env.newGate(),
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    failInvoker,
		Writer:     failWriter,
		Now:        func() time.Time { return env.now },
	})
	if err := failWorker.Process(ctx, failFx.job); !errors.Is(err, splitllm.ErrRevoked) {
		t.Fatalf("provider 401 error = %v, want ErrRevoked", err)
	}
	if failWriter.count() != 0 {
		t.Fatalf("provider 401 wrote back %d results, want 0", failWriter.count())
	}
	var unavailableGeneration int64
	if err := testPool.QueryRow(ctx, `
		SELECT provider_unavailable_generation FROM tenant_model_config WHERE tenant_id=$1::uuid
	`, env.tenantID).Scan(&unavailableGeneration); err != nil {
		t.Fatalf("read persisted generation failure: %v", err)
	}
	if unavailableGeneration != 801 {
		t.Fatalf("persisted provider_unavailable_generation = %d, want 801", unavailableGeneration)
	}
	res, err := env.resolver.Resolve(ctx, env.tenantID, env.wsID)
	if err != nil {
		t.Fatalf("resolve after provider failure: %v", err)
	}
	if res.Available || res.Reason != modelapi.ReasonUpstream || res.State.Enabled || res.Config.Enabled {
		t.Fatalf("resolution after provider failure = available:%v reason:%s state:%v config:%v, want fail closed UPSTREAM",
			res.Available, res.Reason, res.State.Enabled, res.Config.Enabled)
	}

	// The late success from the other instance is revalidated under the
	// write-back fence and dropped with zero write-backs.
	close(lateRelease)
	select {
	case err := <-lateDone:
		if !errors.Is(err, splitllm.ErrRevoked) {
			t.Fatalf("late success error = %v, want ErrRevoked", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("late success did not finish")
	}
	if lateWriter.count() != 0 {
		t.Fatalf("late success wrote back %d results, want 0", lateWriter.count())
	}

	// A restarted instance using a fresh gate and worker observes the shared
	// persistent disable and sends zero calls for the same generation.
	restartInvoker := &esFakeInvoker{}
	restartWriter := &esFakeWriter{}
	restartWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: env.newGate(),
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    restartInvoker,
		Writer:     restartWriter,
		Now:        func() time.Time { return env.now },
	})
	if err := restartWorker.Process(ctx, restartFx.job); !errors.Is(err, splitllm.ErrRevoked) {
		t.Fatalf("restart same-generation error = %v, want ErrRevoked", err)
	}
	if restartInvoker.count() != 0 || restartWriter.count() != 0 {
		t.Fatalf("restart same-generation egress=%d writeback=%d, want 0/0", restartInvoker.count(), restartWriter.count())
	}

	// An explicit configuration change advances the generation; only the new
	// generation becomes available again.
	if _, err := testPool.Exec(ctx, `
		UPDATE tenant_model_config SET generation=802, rev=2 WHERE tenant_id=$1::uuid
	`, env.tenantID); err != nil {
		t.Fatalf("advance generation to 802: %v", err)
	}
	res2, err := env.resolver.Resolve(ctx, env.tenantID, env.wsID)
	if err != nil || !res2.Available || res2.Reason != "" || res2.State.Generation != 802 {
		t.Fatalf("new generation resolution = %+v err=%v, want available 802", res2, err)
	}
	newFx := env.addBatch(t, 802, 1)
	newInvoker := &esFakeInvoker{}
	newWriter := &esFakeWriter{}
	newWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: env.newGate(),
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    newInvoker,
		Writer:     newWriter,
		Now:        func() time.Time { return env.now },
	})
	if err := newWorker.Process(ctx, newFx.job); err != nil {
		t.Fatalf("new generation process: %v", err)
	}
	if newInvoker.count() != 1 || newWriter.count() != 1 {
		t.Fatalf("new generation egress=%d writeback=%d, want 1/1", newInvoker.count(), newWriter.count())
	}
	if newInvoker.calls[0].Job.Generation != 802 {
		t.Fatalf("new generation invocation = %d, want 802", newInvoker.calls[0].Job.Generation)
	}
}

func TestModelAPISplitTenantGateCredentialRevocationRaceBlocksWriteBackAndOldGeneration(t *testing.T) {
	ctx := context.Background()
	env := esSetupGateEnv(t)
	dynamicResolver := modelapi.NewResolver(modelapi.ResolverDeps{
		DB:          testPool,
		Policy:      env.policy,
		Secrets:     env.catalog,
		LoadSecrets: modelapi.LoadSecretCatalogFromEnv,
		Now:         func() time.Time { return env.now },
	})
	gate := &collabv1.ModelAPISplitTenantGate{
		DB: testPool, Resolver: dynamicResolver, Secrets: env.catalog,
		LoadSecrets: modelapi.LoadSecretCatalogFromEnv, Batches: env.batches,
		Now: func() time.Time { return env.now },
	}
	fx := env.addBatch(t, 801, 1)
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	invoker := &esFakeInvoker{invoke: func(ctx context.Context, inv splitllm.Invocation) (splitllm.Result, error) {
		if inv.OnRequestWritten != nil {
			inv.OnRequestWritten()
		}
		once.Do(func() { close(started) })
		select {
		case <-release:
			return splitllm.Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 0}, nil
		case <-ctx.Done():
			return splitllm.Result{}, ctx.Err()
		}
	}}
	writer := &esFakeWriter{}
	worker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: gate,
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    invoker,
		Writer:     writer,
		Now:        func() time.Time { return env.now },
	})
	done := make(chan error, 1)
	go func() { done <- worker.Process(ctx, fx.job) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("invocation did not start")
	}
	// Revoke the credential version after request bytes were sent and before
	// the result is written back. The send fence was already released at
	// request-written, so the manifest update must be observed by the
	// write-back fence and by every newer admission.
	env.fixture.setRevoked(env.verID, true)
	close(release)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("revoked generation wrote back a successful result")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revoked invocation did not finish")
	}
	if writer.count() != 0 {
		t.Fatalf("revoked credential produced %d write-backs", writer.count())
	}
	if err := worker.Process(ctx, fx.job); err == nil {
		t.Fatal("new send admitted with revoked credential")
	}
	if invoker.count() != 1 {
		t.Fatalf("revoked credential produced %d provider calls, want 1 (already-sent call)", invoker.count())
	}
	// Rotation binds a fresh credential version with a new generation.
	newSecret := "gate-rotated-secret-plaintext"
	newVer := env.fixture.addVersion(env.tenantID, newSecret, env.baseURL, "production", env.now.Add(2*time.Hour), false)
	if _, err := testPool.Exec(ctx, `UPDATE tenant_model_config SET secret_version=$2::uuid, generation=802, rev=2 WHERE tenant_id=$1::uuid`, env.tenantID, newVer); err != nil {
		t.Fatalf("rotate config: %v", err)
	}
	newFx := env.addBatch(t, 802, 1)
	rotatedInvoker := &esFakeInvoker{}
	rotatedWriter := &esFakeWriter{}
	rotatedWorker := splitllm.NewWorker(splitllm.WorkerOptions{
		TenantGate: gate,
		Secrets:    env.catalog.SecretResolver(),
		Invoker:    rotatedInvoker,
		Writer:     rotatedWriter,
		Now:        func() time.Time { return env.now },
	})
	if err := rotatedWorker.Process(ctx, newFx.job); err != nil {
		t.Fatalf("rotated generation failed: %v", err)
	}
	if rotatedInvoker.count() != 1 || rotatedInvoker.calls[0].Secret != newSecret || rotatedWriter.count() != 1 {
		t.Fatalf("rotated call count invoker=%d writer=%d secret-ok=%v",
			rotatedInvoker.count(), rotatedWriter.count(), len(rotatedInvoker.calls) == 1 && rotatedInvoker.calls[0].Secret == newSecret)
	}
	// The old generation remains refused after rotation.
	if err := rotatedWorker.Process(ctx, fx.job); err == nil {
		t.Fatal("old generation job accepted after rotation")
	}
}
