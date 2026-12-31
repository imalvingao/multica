// Command modelapi-migrate runs the offline Model API deployment operations
// for the split external executor (ARC-MUL-430 3.4.5): redacted dry-run,
// idempotent import of approved tenants as disabled drafts, controlled policy
// recompilation, the atomic legacy to tenant switch and the fail-closed
// rollback phases.
//
// Every operation is authenticated with an Ed25519 proof signed by the
// deployment operator private key registered for the operator identity in
// MULTICA_MODEL_API_DEPLOYMENT_IDENTITY_KEYS. The approved tenant manifest is
// verified against the deployment approval public keys in
// MULTICA_MODEL_API_APPROVAL_PUBLIC_KEYS; operator-supplied metadata cannot
// replace approved content. Output is non-secret JSON. Credential material,
// credential file paths and credential references are never printed.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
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

	"github.com/multica-ai/multica/server/internal/audit"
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

func reasonOf(err error, fallback string) string {
	var derr *collabv1.DeploymentError
	if errors.As(err, &derr) && derr.Reason != "" {
		return derr.Reason
	}
	return fallback
}

func writeError(command string, err error) {
	out := output{OK: false, Command: command, Error: "operation failed"}
	var derr *collabv1.DeploymentError
	if errors.As(err, &derr) {
		out.Reason = derr.Reason
	}
	writeOutput(out)
}

func cliRejectionAction(command string) string {
	switch command {
	case "dry-run", "import":
		return collabv1.ModelAPIActionImportRejected
	case "recompile":
		return collabv1.ModelAPIActionRecompileRejected
	case "switch":
		return collabv1.ModelAPIActionSwitchRejected
	case "rollback-close-egress", "rollback-revoke-jobs", "rollback":
		return collabv1.ModelAPIActionRollbackRejected
	default:
		return ""
	}
}

// recordCLIRejection records one redacted denied audit event for a command that
// is rejected before entering a deployment operation (trust, manifest approval,
// identity binding, policy/catalog availability, deployment mode or legacy
// configuration). It is only called on those early exits, so a request rejected
// by the deployment library, which already audits transactionally, is never
// double counted. An unverified supplied operator UUID is never recorded as an
// authenticated actor or operator_id.
func recordCLIRejection(ctx context.Context, pool *pgxpool.Pool, command, reason string, identityVerified bool, operatorID string) {
	if pool == nil || strings.TrimSpace(reason) == "" {
		return
	}
	action := cliRejectionAction(command)
	if action == "" {
		return
	}
	meta := map[string]any{
		"source":            "cli",
		"command":           command,
		"identity_verified": identityVerified,
	}
	actorID := ""
	if identityVerified && collabv1.ValidUUID(operatorID) {
		actorID = strings.ToLower(strings.TrimSpace(operatorID))
		meta["operator_id"] = actorID
	}
	auditCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = audit.Record(auditCtx, pool, audit.Event{
		Category:   audit.CategoryModelAPI,
		Action:     action,
		ActorType:  audit.ActorSystem,
		ActorID:    actorID,
		TargetType: collabv1.DeploymentTargetMode,
		Result:     audit.ResultDenied,
		ReasonCode: reason,
		Metadata:   meta,
	})
}

func loadApprovedList(path string) (collabv1.ApprovedList, error) {
	if strings.TrimSpace(path) == "" {
		return collabv1.ApprovedList{}, collabv1DeploymentError(collabv1.DeploymentReasonInvalidManifest)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return collabv1.ApprovedList{}, collabv1DeploymentError(collabv1.DeploymentReasonInvalidManifest)
	}
	list, err := collabv1.DecodeApprovedList(raw)
	if err != nil {
		return collabv1.ApprovedList{}, err
	}
	return list, nil
}

func collabv1DeploymentError(reason string) error {
	return &collabv1.DeploymentError{Code: reason, Reason: reason}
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
		operator    string
		identityKey string
		listPath    string
		tenantID    string
		tenantCSV   string
	)
	fs.StringVar(&operator, "operator", os.Getenv("MULTICA_MODEL_API_DEPLOYMENT_IDENTITY"), "deployment operator identity UUID")
	fs.StringVar(&identityKey, "identity-key", os.Getenv(modelapi.EnvDeploymentIdentityKeyFile), "deployment operator Ed25519 private key file")
	fs.StringVar(&listPath, "list", "", "signed approved tenant manifest JSON file")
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

	// Authenticate the execution identity before any operation input or
	// legacy configuration is consulted. A caller-supplied operator UUID does
	// not authorize anything without the matching private key proof.
	trust, terr := modelapi.LoadDeploymentTrustFromEnv(os.Getenv)
	if terr != nil {
		recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonUnauthorized, false, "")
		writeOutput(output{OK: false, Command: command, Error: "deployment trust is unavailable", Reason: collabv1.DeploymentReasonUnauthorized})
		os.Exit(1)
	}
	privateKey, kerr := modelapi.LoadDeploymentIdentityPrivateKeyFromFile(identityKey)
	if kerr != nil {
		recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonUnauthorized, false, "")
		writeOutput(output{OK: false, Command: command, Error: "deployment identity key is unavailable", Reason: collabv1.DeploymentReasonUnauthorized})
		os.Exit(1)
	}
	operator = strings.ToLower(strings.TrimSpace(operator))
	publicKey, ok := trust.OperatorPublicKey(operator)
	if !ok || !bytes.Equal(publicKey, privateKey.Public().(ed25519.PublicKey)) {
		recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonUnauthorized, false, "")
		writeOutput(output{OK: false, Command: command, Error: "deployment identity is unauthorized", Reason: collabv1.DeploymentReasonUnauthorized})
		os.Exit(1)
	}

	opts := collabv1.ModelAPIDeploymentOptions{
		OperatorID: operator,
		Trust:      trust,
		Now:        time.Now().UTC(),
	}

	needsList := command == "dry-run" || command == "import" || command == "switch"
	var list collabv1.ApprovedList
	if needsList {
		var lerr error
		list, lerr = loadApprovedList(listPath)
		if lerr != nil {
			reason := reasonOf(lerr, collabv1.DeploymentReasonInvalidManifest)
			recordCLIRejection(ctx, pool, command, reason, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "approved list manifest is invalid", Reason: reason})
			os.Exit(1)
		}
		if verr := collabv1.VerifyApprovedListApproval(list, trust); verr != nil {
			reason := reasonOf(verr, collabv1.DeploymentReasonApprovalInvalid)
			recordCLIRejection(ctx, pool, command, reason, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "approved list manifest is not authorized", Reason: reason})
			os.Exit(1)
		}
		if !strings.EqualFold(list.DeploymentIdentity, operator) {
			recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonUnauthorized, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "deployment identity is not authorized for this approval", Reason: collabv1.DeploymentReasonUnauthorized})
			os.Exit(1)
		}
	}

	var action, digest string
	tenantIDs := splitTenantIDs(tenantCSV)
	switch command {
	case "dry-run":
		action, digest = collabv1.DeploymentProofActionDryRun, collabv1.ApprovedListProofDigest(list)
	case "import":
		action, digest = collabv1.DeploymentProofActionImport, collabv1.ApprovedListProofDigest(list)
	case "switch":
		action, digest = collabv1.DeploymentProofActionSwitch, collabv1.ApprovedListProofDigest(list)
	case "recompile":
		action, digest = collabv1.DeploymentProofActionRecompile, collabv1.TenantIDsProofDigest([]string{tenantID})
	case "rollback-close-egress":
		action, digest = collabv1.DeploymentProofActionRollbackCloseEgress, collabv1.RollbackCloseEgressRequestDigest
	case "rollback-revoke-jobs":
		action, digest = collabv1.DeploymentProofActionRollbackRevokeJobs, collabv1.TenantIDsProofDigest(tenantIDs)
	case "rollback":
		action, digest = collabv1.DeploymentProofActionRollback, collabv1.TenantIDsProofDigest(tenantIDs)
	default:
		usage()
		os.Exit(2)
	}
	opts.OperatorProof = modelapi.SignDeploymentProof(privateKey, action, digest)

	needsPolicy := command == "dry-run" || command == "import" || command == "recompile" || command == "switch"
	if needsPolicy {
		policy, perr := modelapi.LoadDeploymentPolicyFromEnv()
		if perr != nil {
			recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonPolicyUnavailable, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "deployment policy is unavailable", Reason: collabv1.DeploymentReasonPolicyUnavailable})
			os.Exit(1)
		}
		opts.Policy = policy
	}
	needsCatalog := command == "dry-run" || command == "import" || command == "switch"
	if needsCatalog {
		catalog, cerr := modelapi.LoadSecretCatalogFromEnv()
		if cerr != nil {
			recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonCredentialRejected, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "credential catalog is unavailable", Reason: collabv1.DeploymentReasonCredentialRejected})
			os.Exit(1)
		}
		opts.Catalog = catalog
	}

	// The legacy configuration may only be read after the deployment identity,
	// approval manifest and authoritative deployment mode marker are verified.
	// A paused or already-switched deployment reads zero legacy configuration.
	if command == "dry-run" || command == "switch" {
		modeState, merr := modelapi.LoadDeploymentMode(ctx, pool)
		if merr != nil || !modeState.LegacyReadable() {
			recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonModeClosed, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "legacy deployment mode is closed", Reason: collabv1.DeploymentReasonModeClosed})
			os.Exit(1)
		}
		legacy, lerr := loadLegacyConfigIfConfigured()
		if lerr != nil {
			recordCLIRejection(ctx, pool, command, collabv1.DeploymentReasonInvalidConfig, true, operator)
			writeOutput(output{OK: false, Command: command, Error: "legacy split configuration is unavailable", Reason: collabv1.DeploymentReasonInvalidConfig})
			os.Exit(1)
		}
		opts.LegacyConfig = legacy
	}

	var result any
	switch command {
	case "dry-run":
		report, rerr := collabv1.DryRunApprovedImport(ctx, pool, opts, list)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"tenants": report}
	case "import":
		imported := make([]collabv1.ImportResult, 0, len(list.Tenants))
		for _, spec := range list.Tenants {
			res, ierr := collabv1.ImportApprovedTenant(ctx, pool, opts, list, spec)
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
		revoked, rerr := collabv1.RollbackRevokeJobs(ctx, pool, opts, tenantIDs)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"revoked_jobs": revoked, "tenants": len(tenantIDs)}
	case "rollback":
		revoked, rerr := collabv1.RollbackDeployment(ctx, pool, opts, tenantIDs)
		if rerr != nil {
			writeError(command, rerr)
			os.Exit(1)
		}
		result = map[string]any{"revoked_jobs": revoked, "egress_enabled": false, "scheduling_paused": true, "mode": modelapi.DeploymentModeTenant}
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
