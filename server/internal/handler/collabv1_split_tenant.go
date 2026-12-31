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
	resolver := modelapi.NewResolver(modelapi.ResolverDeps{
		DB:          db,
		Policy:      policy,
		Secrets:     catalog,
		LoadSecrets: h.modelAPISecretCatalog,
		Now:         h.ModelAPINow,
	})
	return tenantSplitLLMWiring{
		resolver: &collabv1.ModelAPITenantResolver{Resolver: resolver},
		secrets:  catalog.SecretResolver(),
		gate: &collabv1.ModelAPISplitTenantGate{
			DB:          db,
			Resolver:    resolver,
			Secrets:     catalog,
			LoadSecrets: h.modelAPISecretCatalog,
			Batches:     batches,
			Now:         h.ModelAPINow,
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
