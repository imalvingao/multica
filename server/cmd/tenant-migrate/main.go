// Command tenant-migrate performs the multi-tenant data migration and
// readiness checks. See docs/tenant-saas.md for the exact upgrade order.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbstartup"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
)

func usage() {
	fmt.Fprintln(os.Stderr, "Usage: tenant-migrate <inventory|preflight|apply|verify|rollback> [flags]")
}

func main() {
	logger.Init()
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	opts := tenantmigrate.Options{}
	var jsonOut bool
	fs.StringVar(&opts.AdminEmail, "admin-email", "", "first default-tenant admin email (overrides DEFAULT_TENANT_ADMIN_EMAIL)")
	fs.StringVar(&opts.DefaultTenantName, "default-tenant-name", "", "default tenant name (overrides DEFAULT_TENANT_NAME)")
	fs.IntVar(&opts.BatchSize, "batch-size", 1000, "rows per backfill batch")
	fs.StringVar(&opts.ReportDir, "report-dir", "", "directory to write JSON/Markdown reports into")
	fs.BoolVar(&opts.AllowConflicts, "allow-conflicts", false, "preflight only: continue while conflicts remain pending_confirmation")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "apply only: validate and open a transaction without committing")
	fs.BoolVar(&jsonOut, "json", false, "print machine-readable JSON to stdout")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	settings := dbstartup.SettingsFromEnv()
	cfg, err := dbstartup.ParsePoolConfig(dbURL, settings.ConnectTimeout)
	if err != nil {
		slog.Error("invalid DATABASE_URL", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		slog.Error("connect database", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		slog.Error("ping database", "error", err)
		os.Exit(1)
	}

	exit := 0
	switch cmd {
	case "inventory":
		inv, conf, err := tenantmigrate.Inventory(ctx, pool, opts)
		if err != nil {
			fail(err)
		}
		paths, err := tenantmigrate.WriteReports(opts.ReportDir, &inv, &conf, nil)
		if err != nil {
			fail(err)
		}
		emit(jsonOut, map[string]any{
			"workspaces": len(inv.Workspaces), "conflicts": conf.Summary, "readiness": conf.Readiness, "reports": paths,
		})
		fmt.Printf("inventory: %d workspace(s), %d conflict(s), ready_for_tenant_mode=%v\n", len(inv.Workspaces), conf.Summary.Total, conf.Readiness.ReadyForTenantMode)
	case "preflight":
		res, err := tenantmigrate.Preflight(ctx, pool, opts)
		if err != nil {
			fail(err)
		}
		if opts.ReportDir != "" {
			if _, werr := tenantmigrate.WriteReports(opts.ReportDir, nil, nil, nil); werr != nil {
				slog.Warn("write reports", "error", werr)
			}
		}
		emit(jsonOut, res)
		fmt.Printf("preflight: ok, default_tenant=%q planned_status=%s admin_configured=%v conflicts=%d\n",
			res.DefaultTenant.Name, res.DefaultTenant.PlannedStatus, res.DefaultTenant.AdminEmailConfigured, res.ConflictSummary.Total)
	case "apply":
		res, err := tenantmigrate.Apply(ctx, pool, opts)
		if err != nil {
			fail(err)
		}
		emit(jsonOut, res)
		fmt.Printf("apply: default_tenant=%s status=%s run=%s dry_run=%v counts=%v\n", res.DefaultTenantID, res.DefaultTenantStatus, res.MigrationRunID, res.DryRun, res.Counts)
		if res.DryRun && res.DefaultTenantID == "" {
			fmt.Println("apply: dry-run requested; no permanent changes")
		}
		if !res.DryRun {
			fmt.Println("next: run `migrate up --to 993` (constraint migration) and then `tenant-migrate verify`")
		}
	case "verify":
		rep, err := tenantmigrate.Verify(ctx, pool)
		if err != nil {
			fail(err)
		}
		paths, err := tenantmigrate.WriteReports(opts.ReportDir, nil, nil, &rep)
		if err != nil {
			fail(err)
		}
		emit(jsonOut, map[string]any{"verify": rep, "reports": paths})
		if !rep.Readiness.ReadyForTenantMode {
			exit = 1
		}
		fmt.Printf("verify: ready_for_tenant_mode=%v default_tenant=%+v blockers=%d\n", rep.Readiness.ReadyForTenantMode, rep.Readiness.DefaultTenant, len(rep.Readiness.Blockers))
		for _, b := range rep.Readiness.Blockers {
			fmt.Printf("  blocker %s: %s\n", b.Code, b.Message)
		}
		if exit != 0 {
			fmt.Println("verify: NOT ready for tenant mode (exit 1)")
		}
	case "rollback":
		counts, err := tenantmigrate.Rollback(ctx, pool, opts)
		if err != nil {
			fail(err)
		}
		emit(jsonOut, map[string]any{"rolled_back": counts})
		fmt.Printf("rollback: cleared %v\nnext: run `migrate down --to 986`\n", counts)
	default:
		usage()
		os.Exit(2)
	}
	os.Exit(exit)
}

func fail(err error) {
	slog.Error("tenant-migrate failed", "error", err)
	fmt.Fprintf(os.Stderr, "error: %v\n", err)
	os.Exit(1)
}

func emit(jsonOut bool, v any) {
	if !jsonOut {
		return
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}
