// Command modelapi-migrate runs the offline Model API deployment operations
// for the split external executor (ARC-MUL-430 3.4.5): redacted dry-run,
// idempotent import of approved tenants as disabled drafts, controlled policy
// recompilation, the atomic legacy to tenant switch and the fail-closed
// rollback phases.
//
// Every operation is restricted to the deployment operator identities listed
// in MULTICA_MODEL_API_DEPLOYMENT_IDENTITIES; the operator running the command
// is read from -operator or MULTICA_MODEL_API_DEPLOYMENT_IDENTITY. Output is
// non-secret JSON. Credential material, credential file paths and credential
// references are never printed.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/collabv1"
	"github.com/multica-ai/multica/server/internal/modelapi"
	"github.com/multica-ai/multica/server/internal/splitllm"
)

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: modelapi-migrate <dry-run|import|recompile|switch|rollback-close-egress|rollback-revoke-jobs|rollback> [flags]")
}

type output struct {
	OK      bool   `json:"ok"`
	Command string `json:"command"`
	Error   string `json:"error,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Result  any    `json:"result,omitempty"`
}

func writeOutput(out output) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(out)
}

func writeError(command string, err error) {
	out := output{OK: false, Command: command, Error: "operation failed"}
	var derr *collabv1.DeploymentError
	if errors.As(err, &derr) {
		out.Reason = derr.Reason
	}
	writeOutput(out)
}

func loadApprovedList(path string) (collabv1.ApprovedList, error) {
	if strings.TrimSpace(path) == "" {
		return collabv1.ApprovedList{}, errors.New("approved list file is required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return collabv1.ApprovedList{}, errors.New("approved list file is unavailable")
	}
	list, err := collabv1.DecodeApprovedList(raw)
	if err != nil {
		return collabv1.ApprovedList{}, errors.New("approved list manifest is invalid")
	}
	return list, nil
}

func loadLegacyConfigIfConfigured() (*splitllm.Config, error) {
	if strings.TrimSpace(os.Getenv(splitllm.EnvConfigFile)) == "" && strings.TrimSpace(os.Getenv(splitllm.EnvConfigJSON)) == "" {
		return nil, nil
	}
	cfg, err := splitllm.LoadFromEnv()
	if err != nil {
		return nil, errors.New("legacy split configuration is unavailable")
	}
	return &cfg, nil
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	command := os.Args[1]
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var (
		operator  string
		listPath  string
		tenantID  string
		tenantCSV string
	)
	fs.StringVar(&operator, "operator", os.Getenv("MULTICA_MODEL_API_DEPLOYMENT_IDENTITY"), "deployment operator identity UUID")
	fs.StringVar(&listPath, "list", "", "approved tenant manifest JSON file")
	fs.StringVar(&tenantID, "tenant", "", "tenant UUID for recompile")
	fs.StringVar(&tenantCSV, "tenants", "", "comma-separated tenant UUIDs for rollback job revocation")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}

	dbURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbURL == "" {
		writeOutput(output{OK: false, Command: command, Error: "DATABASE_URL is required"})
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		writeOutput(output{OK: false, Command: command, Error: "database connection configuration is invalid"})
		os.Exit(1)
	}
	defer pool.Close()

	opts := collabv1.ModelAPIDeploymentOptions{
		OperatorID:          operator,
		AuthorizedOperators: modelapi.LoadDeploymentIdentitiesFromEnv(os.Getenv),
		Now:                 time.Now().UTC(),
	}
	needsPolicy := command == "dry-run" || command == "import" || command == "recompile" || command == "switch"
	if needsPolicy {
		policy, perr := modelapi.LoadDeploymentPolicyFromEnv()
		if perr != nil {
			writeOutput(output{OK: false, Command: command, Error: "deployment policy is unavailable", Reason: collabv1.DeploymentReasonPolicyUnavailable})
			os.Exit(1)
		}
		opts.Policy = policy
	}
	needsCatalog := command == "dry-run" || command == "import" || command == "switch"
	if needsCatalog {
		catalog, cerr := modelapi.LoadSecretCatalogFromEnv()
		if cerr != nil {
			writeOutput(output{OK: false, Command: command, Error: "credential catalog is unavailable", Reason: collabv1.DeploymentReasonCredentialRejected})
			os.Exit(1)
		}
		opts.Catalog = catalog
	}
	if command == "dry-run" || command == "switch" {
		legacy, lerr := loadLegacyConfigIfConfigured()
		if lerr != nil {
			writeOutput(output{OK: false, Command: command, Error: "legacy split configuration is unavailable"})
			os.Exit(1)
		}
		opts.LegacyConfig = legacy
	}

	var result any
	switch command {
	case "dry-run":
		list, lerr := loadApprovedList(listPath)
		if lerr != nil {
			writeOutput(output{OK: false, Command: command, Error: lerr.Error(), Reason: collabv1.DeploymentReasonInvalidManifest})
			os.Exit(1)
		}
		report, rerr := collabv1.DryRunApprovedImport(ctx, pool, opts, list)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"tenants": report}
	case "import":
		list, lerr := loadApprovedList(listPath)
		if lerr != nil {
			writeOutput(output{OK: false, Command: command, Error: lerr.Error(), Reason: collabv1.DeploymentReasonInvalidManifest})
			os.Exit(1)
		}
		imported := make([]collabv1.ImportResult, 0, len(list.Tenants))
		for _, spec := range list.Tenants {
			res, ierr := collabv1.ImportApprovedTenant(ctx, pool, opts, spec)
			if ierr != nil {
				writeError(command, ierr)
				os.Exit(1)
			}
			imported = append(imported, res)
		}
		result = map[string]any{"tenants": imported}
	case "recompile":
		res, rerr := collabv1.RecompileTenantPolicy(ctx, pool, opts, tenantID)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = res
	case "switch":
		list, lerr := loadApprovedList(listPath)
		if lerr != nil {
			writeOutput(output{OK: false, Command: command, Error: lerr.Error(), Reason: collabv1.DeploymentReasonInvalidManifest})
			os.Exit(1)
		}
		res, serr := collabv1.SwitchToTenantMode(ctx, pool, opts, list)
		if serr != nil {
			writeError(command, serr)
			os.Exit(1)
		}
		result = res
	case "rollback-close-egress":
		rev, rerr := collabv1.RollbackCloseEgress(ctx, pool, opts)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"mode_rev": rev, "egress_enabled": false, "scheduling_paused": true}
	case "rollback-revoke-jobs":
		tenants := splitTenantIDs(tenantCSV)
		revoked, rerr := collabv1.RollbackRevokeJobs(ctx, pool, opts, tenants)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"revoked_jobs": revoked, "tenants": len(tenants)}
	case "rollback":
		revoked, rerr := collabv1.RollbackDeployment(ctx, pool, opts, splitTenantIDs(tenantCSV))
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"revoked_jobs": revoked, "egress_enabled": false, "scheduling_paused": true, "mode": modelapi.DeploymentModeTenant}
	default:
		usage()
		os.Exit(2)
	}
	writeOutput(output{OK: true, Command: command, Result: result})
}

func splitTenantIDs(raw string) []string {
	out := make([]string, 0)
	seen := map[string]bool{}
	for _, item := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(item))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}
