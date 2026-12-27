package migrations

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// SchemaName is the isolated PostgreSQL namespace for the collab extension.
	SchemaName = "collab"
	// ledgerTable is the independent collab migration ledger:
	// schema_version(version, checksum, applied_at).
	ledgerTable = "collab.schema_version"
	// AdvisoryLockKey serializes collab migrations on a dedicated session lock.
	// It is distinct from the core migration runner's advisory lock so both
	// version spaces can run independently without sharing progress.
	AdvisoryLockKey int64 = 0x434f4c4c41423031 // "COLLAB01"
)

// Direction is a migration direction.
type Direction string

const (
	Up   Direction = "up"
	Down Direction = "down"
)

// Options controls one collab migration run.
type Options struct {
	Direction Direction
	// TargetVersion bounds the run when set: up applies migrations up to and
	// including it, down rolls back migrations newer than it.
	TargetVersion string
	// FS overrides the embedded migration files (tests only).
	FS fs.FS
}

// Result lists the versions changed by a run.
type Result struct {
	Applied    []string
	RolledBack []string
}

// Run applies or rolls back collab migrations serially under the dedicated
// advisory lock. Each migration SQL file and its ledger row commit atomically;
// checksums are verified for every already-applied migration.
func Run(ctx context.Context, pool *pgxpool.Pool, opts Options) (Result, error) {
	var result Result
	if pool == nil {
		return result, fmt.Errorf("database pool is nil")
	}
	if opts.Direction != Up && opts.Direction != Down {
		return result, fmt.Errorf("invalid direction %q (want %q or %q)", opts.Direction, Up, Down)
	}
	planFS := opts.FS
	if planFS == nil {
		planFS = embeddedFS
	}
	plan, err := LoadPlan(planFS)
	if err != nil {
		return result, err
	}

	targetIndex := -1
	if opts.TargetVersion != "" {
		targetIndex, err = findVersion(plan, opts.TargetVersion)
		if err != nil {
			return result, err
		}
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return result, fmt.Errorf("acquire collab migration connection: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", AdvisoryLockKey); err != nil {
		return result, fmt.Errorf("acquire collab migration advisory lock: %w", err)
	}
	defer func() {
		if _, err := conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", AdvisoryLockKey); err != nil {
			slog.Warn("failed to release collab migration advisory lock", "error", err)
		}
	}()

	if err := ensureLedger(ctx, conn); err != nil {
		return result, err
	}

	applied, err := loadApplied(ctx, conn)
	if err != nil {
		return result, err
	}
	if err := verifyAppliedPrefix(plan, applied); err != nil {
		return result, err
	}

	switch opts.Direction {
	case Up:
		for i := len(applied); i < len(plan); i++ {
			if targetIndex >= 0 && i > targetIndex {
				break
			}
			if err := applyOne(ctx, conn, plan[i]); err != nil {
				return result, err
			}
			result.Applied = append(result.Applied, plan[i].Version)
		}
	case Down:
		for i := len(applied) - 1; i >= 0; i-- {
			if targetIndex >= 0 && i <= targetIndex {
				break
			}
			if err := rollbackOne(ctx, conn, plan[i]); err != nil {
				return result, err
			}
			result.RolledBack = append(result.RolledBack, plan[i].Version)
		}
	}
	return result, nil
}

func findVersion(plan []Migration, target string) (int, error) {
	for i, migration := range plan {
		if migration.Version == target {
			return i, nil
		}
	}
	return -1, fmt.Errorf("unknown collab migration version %q", target)
}

func ensureLedger(ctx context.Context, conn *pgxpool.Conn) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin collab ledger bootstrap: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, fmt.Sprintf("CREATE SCHEMA IF NOT EXISTS %s", SchemaName)); err != nil {
		return fmt.Errorf("create collab schema: %w", err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s (
			version TEXT PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`, ledgerTable)); err != nil {
		return fmt.Errorf("create collab schema_version table: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit collab ledger bootstrap: %w", err)
	}
	return nil
}

type appliedMigration struct {
	Version  string
	Checksum string
}

func loadApplied(ctx context.Context, conn *pgxpool.Conn) ([]appliedMigration, error) {
	rows, err := conn.Query(ctx, fmt.Sprintf("SELECT version, checksum FROM %s ORDER BY version", ledgerTable))
	if err != nil {
		return nil, fmt.Errorf("read collab schema_version: %w", err)
	}
	defer rows.Close()

	var applied []appliedMigration
	for rows.Next() {
		var row appliedMigration
		if err := rows.Scan(&row.Version, &row.Checksum); err != nil {
			return nil, fmt.Errorf("scan collab schema_version: %w", err)
		}
		applied = append(applied, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate collab schema_version: %w", err)
	}
	return applied, nil
}

// verifyAppliedPrefix checks that recorded versions are an ordered prefix of
// the local plan and that every checksum still matches the paired SQL files.
func verifyAppliedPrefix(plan []Migration, applied []appliedMigration) error {
	if len(applied) > len(plan) {
		return fmt.Errorf("collab schema_version has %d applied migrations but local plan only has %d", len(applied), len(plan))
	}
	for i, row := range applied {
		migration := plan[i]
		if row.Version != migration.Version {
			if i < len(applied) && row.Version > migration.Version {
				return fmt.Errorf("collab migrations are not a prefix: applied %q but local next is %q", row.Version, migration.Version)
			}
			// A stale applied version not in the local plan. Report the first
			// mismatch clearly.
			return fmt.Errorf("applied collab migration %q does not match local migration %q", row.Version, migration.Version)
		}
		if row.Checksum != migration.Checksum {
			return fmt.Errorf("collab migration %q checksum mismatch: applied %s, local %s", migration.Version, row.Checksum, migration.Checksum)
		}
	}
	return nil
}

func applyOne(ctx context.Context, conn *pgxpool.Conn, migration Migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin collab migration %q: %w", migration.Version, err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, migration.UpSQL); err != nil {
		return fmt.Errorf("apply collab migration %q: %w", migration.Version, err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("INSERT INTO %s (version, checksum) VALUES ($1, $2)", ledgerTable), migration.Version, migration.Checksum); err != nil {
		return fmt.Errorf("record collab migration %q: %w", migration.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit collab migration %q: %w", migration.Version, err)
	}
	slog.Info("collab migration applied", "version", migration.Version, "direction", string(Up))
	return nil
}

func rollbackOne(ctx context.Context, conn *pgxpool.Conn, migration Migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rollback collab migration %q: %w", migration.Version, err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, migration.DownSQL); err != nil {
		return fmt.Errorf("rollback collab migration %q: %w", migration.Version, err)
	}
	if _, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE version = $1", ledgerTable), migration.Version); err != nil {
		return fmt.Errorf("remove collab migration %q from schema_version: %w", migration.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rollback collab migration %q: %w", migration.Version, err)
	}
	slog.Info("collab migration rolled back", "version", migration.Version, "direction", string(Down))
	return nil
}

// PlanVersions returns the ordered version identifiers in the embedded plan.
func PlanVersions() ([]string, error) {
	plan, err := LoadPlan(embeddedFS)
	if err != nil {
		return nil, err
	}
	versions := make([]string, 0, len(plan))
	for _, migration := range plan {
		versions = append(versions, migration.Version)
	}
	return versions, nil
}

// EmbeddedPlan returns the embedded migration plan. It is used by tests and by
// documentation checks.
func EmbeddedPlan() ([]Migration, error) {
	return LoadPlan(embeddedFS)
}

// IsValidVersion reports whether version is present in the embedded plan.
func IsValidVersion(version string) bool {
	versions, err := PlanVersions()
	if err != nil {
		return false
	}
	for _, candidate := range versions {
		if strings.TrimSpace(candidate) == strings.TrimSpace(version) {
			return true
		}
	}
	return false
}
