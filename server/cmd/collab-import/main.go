// Command collab-import runs the authorized legacy-sample mapping, staged
// import, reverse reconciliation and reversible cutover defined by ARCH-MUL-002
// §3.2. It reuses upstream master data and the collab v01 schema.
//
// Usage:
//
//	collab-import plan     --manifest FILE --sample FILE [--report-dir DIR] [--json]
//	collab-import apply    --manifest FILE --sample FILE [--report-dir DIR] [--json]
//	collab-import reconcile --manifest FILE --sample FILE [--report-dir DIR] [--json]
//	collab-import cutover  --manifest FILE --sample FILE (--close-writes | --switch) ...
//	collab-import fallback --manifest FILE --sample FILE ...
//	collab-import rollback --manifest FILE --sample FILE (--isolated-db | --verified-backup) ...
//
// DATABASE_URL must point at the isolated target database. Missing sample or
// authorization manifest pauses with exit code 2 and writes nothing.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collabimport"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitPaused = 2
)

type commonFlags struct {
	manifest    string
	sample      string
	reportDir   string
	jsonOutput  bool
	sampleLimit int
	buildSHA    string
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func usage() {
	fmt.Fprint(os.Stderr, `collab-import - authorized sample mapping, import and reverse reconciliation

Subcommands:
  plan       read-only mapping preview and preflight
  apply      staged transactional import + reverse reconciliation
  reconcile  read-only reverse reconciliation of the applied import
  cutover    --close-writes stops writes; --switch reconciles and switches read path
  fallback   force old read path, close writes, freeze queue, preserve new writes
  rollback   delete imported rows in reverse dependency order (isolated/backup only)

Inputs:
  --manifest FILE      authorization manifest (collab_import_authorization_v1)
  --sample FILE        authorized source sample (collab_import_v1)
  --report-dir DIR     write import-report.json and import-report.md into DIR
  --json               print the JSON report to stdout (default: Markdown)
  --sample-limit N     verify at most N attachment downloads during reconciliation
  --build-sha SHA      build identifier recorded in the report and events
  DATABASE_URL         isolated target PostgreSQL connection URL
`)
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		usage()
		if len(args) == 0 {
			return exitFailed
		}
		return exitOK
	}
	sub := args[0]
	fs := flag.NewFlagSet("collab-import "+sub, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var cf commonFlags
	fs.StringVar(&cf.manifest, "manifest", "", "authorization manifest path")
	fs.StringVar(&cf.sample, "sample", "", "authorized source sample path")
	fs.StringVar(&cf.reportDir, "report-dir", "", "directory for import-report.json and import-report.md")
	fs.BoolVar(&cf.jsonOutput, "json", false, "print JSON report to stdout")
	fs.IntVar(&cf.sampleLimit, "sample-limit", 0, "verify at most N attachment downloads (0 = all)")
	fs.StringVar(&cf.buildSHA, "build-sha", "", "build SHA recorded in reports and events")
	var closeWrites, switchRead, isolatedDB, verifiedBackup bool
	switch sub {
	case "cutover":
		fs.BoolVar(&closeWrites, "close-writes", false, "close writes at the import boundary")
		fs.BoolVar(&switchRead, "switch", false, "reconcile incrementally and switch to the new read path")
	case "rollback":
		fs.BoolVar(&isolatedDB, "isolated-db", false, "assert the target is an isolated database")
		fs.BoolVar(&verifiedBackup, "verified-backup", false, "assert a verified backup exists")
	case "plan", "apply", "reconcile", "fallback":
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", sub)
		usage()
		return exitFailed
	}
	if err := fs.Parse(args[1:]); err != nil {
		return exitFailed
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "unexpected arguments: %s\n", strings.Join(fs.Args(), " "))
		return exitFailed
	}
	if strings.TrimSpace(cf.buildSHA) == "" {
		cf.buildSHA = detectBuildSHA()
	}

	in := collabimport.LoadInputs(cf.manifest, cf.sample)
	needDB := !in.Paused && len(in.Blocking) == 0
	svc := &collabimport.Service{
		Now:         nil,
		BuildSHA:    cf.buildSHA,
		SampleLimit: cf.sampleLimit,
	}
	var pool *pgxpool.Pool
	if needDB {
		url := strings.TrimSpace(os.Getenv("DATABASE_URL"))
		if url == "" {
			fmt.Fprintln(os.Stderr, "DATABASE_URL is required for this command")
			return exitFailed
		}
		ctx := context.Background()
		var err error
		pool, err = pgxpool.New(ctx, url)
		if err != nil {
			fmt.Fprintf(os.Stderr, "connect database: %v\n", err)
			return exitFailed
		}
		defer pool.Close()
		if err := pool.Ping(ctx); err != nil {
			fmt.Fprintf(os.Stderr, "ping database: %v\n", err)
			return exitFailed
		}
		svc.Pool = pool
	}

	ctx := context.Background()
	var rep *collabimport.Report
	var err error
	switch sub {
	case "plan":
		rep, err = svc.Plan(ctx, in)
	case "apply":
		rep, err = svc.Apply(ctx, in)
	case "reconcile":
		rep, err = svc.Reconcile(ctx, in)
	case "cutover":
		if closeWrites == switchRead {
			fmt.Fprintln(os.Stderr, "cutover requires exactly one of --close-writes or --switch")
			return exitFailed
		}
		rep, err = svc.Cutover(ctx, in, closeWrites, switchRead)
	case "fallback":
		rep, err = svc.Fallback(ctx, in)
	case "rollback":
		rep, err = svc.Rollback(ctx, in, collabimport.RollbackOptions{IsolatedDB: isolatedDB, VerifiedBackup: verifiedBackup})
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s failed: %v\n", sub, err)
		return exitFailed
	}

	if cf.reportDir != "" {
		jsonPath, mdPath, err := collabimport.WriteReportFiles(rep, cf.reportDir)
		if err != nil {
			fmt.Fprintf(os.Stderr, "write report: %v\n", err)
			return exitFailed
		}
		fmt.Fprintf(os.Stderr, "wrote %s and %s\n", jsonPath, mdPath)
	}
	if cf.jsonOutput {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			fmt.Fprintf(os.Stderr, "encode report: %v\n", err)
			return exitFailed
		}
		fmt.Println(string(data))
	} else {
		fmt.Print(collabimport.RenderMarkdown(rep))
	}
	return exitCodeFor(rep.Status)
}

func exitCodeFor(status string) int {
	switch status {
	case collabimport.StatusPlanned, collabimport.StatusApplied, collabimport.StatusReconciled,
		collabimport.StatusWritesClosed, collabimport.StatusSwitched, collabimport.StatusRolledBack:
		return exitOK
	case collabimport.StatusPaused:
		return exitPaused
	default:
		return exitFailed
	}
}

func detectBuildSHA() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && setting.Value != "" {
				return setting.Value
			}
		}
	}
	return ""
}
