package handler

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

// EnvSplitLLMMode selects the split external model execution mode. It is an
// explicit deployment switch: "tenant" uses the per-tenant resolver and worker
// fence, while empty or "legacy" keeps the pre-tenant deployment singleton.
// Unknown values fail closed in tenant mode rather than falling back.
const EnvSplitLLMMode = "MULTICA_SPLIT_LLM_MODE"

type modelAPIResolverDB struct {
	query dbExecutor
	tx    txStarter
}

func (d modelAPIResolverDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return d.query.QueryRow(ctx, sql, args...)
}

func (d modelAPIResolverDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return d.query.Query(ctx, sql, args...)
}

func (d modelAPIResolverDB) Begin(ctx context.Context) (pgx.Tx, error) {
	if d.tx == nil {
		return nil, errors.New("handler: split tenant resolver has no transaction starter")
	}
	return d.tx.Begin(ctx)
}

func (h *Handler) splitTenantModeRequested() bool {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv(EnvSplitLLMMode)))
	return mode != "" && mode != "legacy"
}

func (h *Handler) modelAPIDeploymentPolicy() (modelapi.DeploymentPolicy, error) {
	if h.ModelAPIDeploymentPolicy != nil {
		return h.ModelAPIDeploymentPolicy()
	}
	return modelapi.LoadDeploymentPolicyFromEnv()
}

// modelAPICompiledPolicyDigest returns the current deployment policy digest
// used for controlled compilation on tenant config writes. An unavailable or
// unready policy returns the empty string so the resolver keeps failing closed
// until a valid policy is compiled.
func (h *Handler) modelAPICompiledPolicyDigest() string {
	policy, err := h.modelAPIDeploymentPolicy()
	if err != nil || !policy.Ready() {
		return ""
	}
	digest, err := modelapi.CompilePolicyDigest(policy)
	if err != nil {
		return ""
	}
	return digest
}

// legacySplitLLMLocalConfig returns the D7 legacy deployment config loader.
// The legacy path reads only MULTICA_SPLIT_LLM_CONFIG_FILE and
// MULTICA_SPLIT_LLM_CONFIG and is fenced on the authoritative deployment mode
// marker: an unreadable marker fails closed, and once tenant mode commits (or
// scheduling is paused for a switch) the legacy config is never read again even
// when tenant configuration is missing. Loading is lazy so a closed deployment
// does not read legacy configuration at all.
func (h *Handler) legacySplitLLMLocalConfig() func() (splitllm.Config, error) {
	modeProvider := h.splitDeploymentModeProvider()
	var loaded bool
	var cfg splitllm.Config
	var loadErr error
	return func() (splitllm.Config, error) {
		if modeProvider != nil {
			state, modeErr := modeProvider.LoadDeploymentMode(context.Background())
			if modeErr != nil {
				return splitllm.Config{}, errors.New("splitllm: deployment mode is unavailable")
			}
			if state.Found && (!state.LegacyReadable() || state.SchedulingPaused) {
				return splitllm.Config{}, errors.New("splitllm: legacy deployment mode is closed")
			}
		}
		if !loaded {
			cfg, loadErr = splitllm.LoadFromEnv()
			loaded = true
		}
		return cfg, loadErr
	}
}

func (h *Handler) splitDeploymentModeProvider() modelapi.DeploymentModeProvider {
	db := h.splitResolverDB()
	if db == nil {
		return nil
	}
	return modelapi.PGDeploymentModeProvider{DB: db}
}

// tenantSplitLLMWiring holds the tenant-mode resolver, listener and worker
// dependencies. Missing or invalid deployment dependencies degrade to a
// fail-closed resolver/gate; they never fall back to the legacy singleton.
type tenantSplitLLMWiring struct {
	resolver       collabv1.SplitTenantResolver
	secrets        splitllm.SecretResolver
	gate           splitllm.TenantGate
	tenantModeLive bool
}

func (h *Handler) buildTenantSplitLLMWiring(batches collabv1.SplitBatchStore) tenantSplitLLMWiring {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv(EnvSplitLLMMode)))
	if mode != "tenant" {
		return tenantSplitLLMWiring{
			resolver: collabv1.UnavailableSplitTenantResolver{Reason: string(modelapi.ReasonPolicyDenied)},
			gate:     &collabv1.ModelAPISplitTenantGate{},
		}
	}
	policy, policyErr := h.modelAPIDeploymentPolicy()
	var catalog *modelapi.SecretCatalog
	var catalogErr error
	if policyErr == nil && policy.Ready() {
		catalog, catalogErr = h.modelAPISecretCatalog()
	}
	if policyErr != nil || !policy.Ready() {
		return tenantSplitLLMWiring{
			resolver: collabv1.UnavailableSplitTenantResolver{Reason: string(modelapi.ReasonPolicyDenied)},
			gate:     &collabv1.ModelAPISplitTenantGate{DB: h.splitResolverDB(), Batches: batches},
		}
	}
	if catalogErr != nil || catalog == nil {
		return tenantSplitLLMWiring{
			resolver: collabv1.UnavailableSplitTenantResolver{Reason: string(modelapi.ReasonNoSecret)},
			gate:     &collabv1.ModelAPISplitTenantGate{DB: h.splitResolverDB(), Batches: batches},
		}
	}
	db := h.splitResolverDB()
	modeProvider := h.splitDeploymentModeProvider()
	if modeProvider != nil {
		modeState, modeErr := modeProvider.LoadDeploymentMode(context.Background())
		if modeErr != nil || (modeState.Found && modeState.Mode != modelapi.DeploymentModeTenant) {
			// A new instance in tenant mode must verify the committed primary
			// database marker; a mismatch or unreadable marker fails closed.
			return tenantSplitLLMWiring{
				resolver: collabv1.UnavailableSplitTenantResolver{Reason: string(modelapi.ReasonPolicyDenied)},
				gate: &collabv1.ModelAPISplitTenantGate{
					DB: h.splitResolverDB(), Batches: batches, DeploymentMode: modeProvider,
				},
			}
		}
	}
	resolver := modelapi.NewResolver(modelapi.ResolverDeps{
		DB:          db,
		Policy:      policy,
		Secrets:     catalog,
		LoadSecrets: h.modelAPISecretCatalog,
		Now:         h.ModelAPINow,
	})
	return tenantSplitLLMWiring{
		resolver: &collabv1.ModelAPITenantResolver{Resolver: resolver, DeploymentMode: modeProvider},
		secrets:  catalog.SecretResolver(),
		gate: &collabv1.ModelAPISplitTenantGate{
			DB:             db,
			Resolver:       resolver,
			Secrets:        catalog,
			LoadSecrets:    h.modelAPISecretCatalog,
			Batches:        batches,
			DeploymentMode: modeProvider,
			Now:            h.ModelAPINow,
		},
		tenantModeLive: true,
	}
}

func (h *Handler) splitResolverDB() modelapi.ResolverDB {
	if h == nil || h.DB == nil {
		return nil
	}
	return modelAPIResolverDB{query: h.DB, tx: h.TxStarter}
}
