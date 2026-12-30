package migrations

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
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
// advisory lock. Transactional migrations execute their SQL and ledger row in
// one transaction. Single-statement concurrent index migrations execute outside
// a transaction with a registered invalid-index cleanup, then record or delete
// their ledger row in a short transaction. Checksums are verified for every
// already-applied migration.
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
	cleanups := ConcurrentIndexCleanups(plan)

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

	// Poll a non-blocking try-lock instead of waiting inside pg_advisory_lock.
	// A session blocked in pg_advisory_lock keeps its statement snapshot open,
	// which can deadlock against another runner's CREATE INDEX CONCURRENTLY
	// waiting for old snapshots to drain.
	if err := acquireAdvisoryLock(ctx, conn); err != nil {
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
			migration := plan[i]
			spec, concurrent := cleanups[migration.Version]
			if concurrent {
				if err := applyConcurrentIndex(ctx, conn, migration, spec); err != nil {
					return result, err
				}
			} else if err := applyTransactional(ctx, conn, migration); err != nil {
				return result, err
			}
			result.Applied = append(result.Applied, migration.Version)
		}
	case Down:
		for i := len(applied) - 1; i >= 0; i-- {
			if targetIndex >= 0 && i <= targetIndex {
				break
			}
			migration := plan[i]
			spec, concurrent := cleanups[migration.Version]
			if concurrent {
				if err := rollbackConcurrentIndex(ctx, conn, migration, spec); err != nil {
					return result, err
				}
			} else if err := rollbackTransactional(ctx, conn, migration); err != nil {
				return result, err
			}
			result.RolledBack = append(result.RolledBack, migration.Version)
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

func acquireAdvisoryLock(ctx context.Context, conn *pgxpool.Conn) error {
	for {
		var locked bool
		if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", AdvisoryLockKey).Scan(&locked); err != nil {
			return err
		}
		if locked {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// ensureLedger creates the isolated schema and ledger only when they are
// absent, and refuses to adopt a foreign collab schema that already contains
// objects without a compatible ledger. This keeps strict object ownership:
// an existing business table is never silently reused.
func ensureLedger(ctx context.Context, conn *pgxpool.Conn) error {
	var schemaExists bool
	if err := conn.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, SchemaName,
	).Scan(&schemaExists); err != nil {
		return fmt.Errorf("inspect collab schema: %w", err)
	}

	if !schemaExists {
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin collab ledger bootstrap: %w", err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, "CREATE SCHEMA "+SchemaName); err != nil {
			return fmt.Errorf("create collab schema: %w", err)
		}
		if _, err := tx.Exec(ctx, ledgerCreateTableSQL()); err != nil {
			return fmt.Errorf("create collab schema_version table: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit collab ledger bootstrap: %w", err)
		}
		return nil
	}

	var ledgerExists bool
	if err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE n.nspname = $1 AND c.relname = 'schema_version' AND c.relkind = 'r'
		)
	`, SchemaName).Scan(&ledgerExists); err != nil {
		return fmt.Errorf("inspect collab schema_version ledger: %w", err)
	}
	if !ledgerExists {
		var objectCount int
		if err := conn.QueryRow(ctx, `
			SELECT (SELECT count(*) FROM pg_class WHERE relnamespace = $1::regnamespace)
			     + (SELECT count(*) FROM pg_proc WHERE pronamespace = $1::regnamespace)
		`, SchemaName).Scan(&objectCount); err != nil {
			return fmt.Errorf("inspect existing collab schema objects: %w", err)
		}
		if objectCount > 0 {
			return fmt.Errorf("collab schema already contains %d object(s) without schema_version ledger; refusing to adopt existing objects", objectCount)
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin collab ledger bootstrap: %w", err)
		}
		defer tx.Rollback(ctx)
		if _, err := tx.Exec(ctx, ledgerCreateTableSQL()); err != nil {
			return fmt.Errorf("create collab schema_version table: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit collab ledger bootstrap: %w", err)
		}
		return nil
	}

	if err := verifyLedgerShape(ctx, conn); err != nil {
		return err
	}
	return nil
}

func ledgerCreateTableSQL() string {
	return fmt.Sprintf(`
		CREATE TABLE %s (
			version TEXT PRIMARY KEY,
			checksum TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)
	`, ledgerTable)
}

func verifyLedgerShape(ctx context.Context, conn *pgxpool.Conn) error {
	rows, err := conn.Query(ctx, `
		SELECT column_name, data_type, is_nullable
		FROM information_schema.columns
		WHERE table_schema = $1 AND table_name = 'schema_version'
		ORDER BY ordinal_position
	`, SchemaName)
	if err != nil {
		return fmt.Errorf("inspect collab schema_version columns: %w", err)
	}
	defer rows.Close()

	type column struct {
		name, dataType, nullable string
	}
	var got []column
	for rows.Next() {
		var col column
		if err := rows.Scan(&col.name, &col.dataType, &col.nullable); err != nil {
			return fmt.Errorf("scan collab schema_version column: %w", err)
		}
		got = append(got, col)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate collab schema_version columns: %w", err)
	}
	want := []column{
		{name: "version", dataType: "text", nullable: "NO"},
		{name: "checksum", dataType: "text", nullable: "NO"},
		{name: "applied_at", dataType: "timestamp with time zone", nullable: "NO"},
	}
	if len(got) != len(want) {
		return fmt.Errorf("collab.schema_version has %d column(s), want %d; refusing to adopt incompatible ledger", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			return fmt.Errorf("collab.schema_version column %d = %+v, want %+v; refusing to adopt incompatible ledger", i+1, got[i], want[i])
		}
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
			return fmt.Errorf("applied collab migration %q does not match local migration %q", row.Version, migration.Version)
		}
		if row.Checksum != migration.Checksum {
			return fmt.Errorf("collab migration %q checksum mismatch: applied %s, local %s", migration.Version, row.Checksum, migration.Checksum)
		}
	}
	return nil
}

func applyTransactional(ctx context.Context, conn *pgxpool.Conn, migration Migration) error {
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

func applyConcurrentIndex(ctx context.Context, conn *pgxpool.Conn, migration Migration, spec ConcurrentIndexSpec) error {
	if err := cleanupInvalidConcurrentIndex(ctx, conn, spec); err != nil {
		return fmt.Errorf("prepare collab migration %q: %w", migration.Version, err)
	}
	if _, err := conn.Exec(ctx, migration.UpSQL); err != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		if cleanupErr := cleanupInvalidConcurrentIndex(cleanupCtx, conn, spec); cleanupErr != nil {
			return fmt.Errorf("apply collab migration %q: %w (invalid-index cleanup failed: %v)", migration.Version, err, cleanupErr)
		}
		return fmt.Errorf("apply collab migration %q: %w", migration.Version, err)
	}
	if err := recordLedger(ctx, conn, migration); err != nil {
		qualified := pgx.Identifier{spec.Schema, spec.Name}.Sanitize()
		dropSQL := "DROP INDEX CONCURRENTLY IF EXISTS " + qualified
		if _, dropErr := conn.Exec(context.WithoutCancel(ctx), dropSQL); dropErr != nil {
			return fmt.Errorf("%w (failed to remove newly built index %s after ledger error: %v)", err, qualified, dropErr)
		}
		return err
	}
	slog.Info("collab migration applied", "version", migration.Version, "direction", string(Up), "concurrent_index", spec.Name)
	return nil
}

func rollbackTransactional(ctx context.Context, conn *pgxpool.Conn, migration Migration) error {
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

func rollbackConcurrentIndex(ctx context.Context, conn *pgxpool.Conn, migration Migration, spec ConcurrentIndexSpec) error {
	if err := cleanupInvalidConcurrentIndex(ctx, conn, spec); err != nil {
		return fmt.Errorf("prepare rollback collab migration %q: %w", migration.Version, err)
	}
	if _, err := conn.Exec(ctx, migration.DownSQL); err != nil {
		if cleanupErr := cleanupInvalidConcurrentIndex(context.WithoutCancel(ctx), conn, spec); cleanupErr != nil {
			return fmt.Errorf("rollback collab migration %q: %w (invalid-index cleanup failed: %v)", migration.Version, err, cleanupErr)
		}
		return fmt.Errorf("rollback collab migration %q: %w", migration.Version, err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rollback ledger update for collab migration %q: %w", migration.Version, err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM %s WHERE version = $1", ledgerTable), migration.Version); err != nil {
		return fmt.Errorf("remove collab migration %q from schema_version: %w", migration.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rollback ledger update for collab migration %q: %w", migration.Version, err)
	}
	slog.Info("collab migration rolled back", "version", migration.Version, "direction", string(Down), "concurrent_index", spec.Name)
	return nil
}

func recordLedger(ctx context.Context, conn *pgxpool.Conn, migration Migration) error {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin ledger record for collab migration %q: %w", migration.Version, err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, fmt.Sprintf("INSERT INTO %s (version, checksum) VALUES ($1, $2)", ledgerTable), migration.Version, migration.Checksum); err != nil {
		return fmt.Errorf("record collab migration %q: %w", migration.Version, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit ledger record for collab migration %q: %w", migration.Version, err)
	}
	return nil
}

// cleanupInvalidConcurrentIndex is the registered cleanup for a concurrent
// index migration. It only drops an INVALID index that matches the expected
// schema and table, so an interrupted build can be retried safely while a
// foreign relation with the same name is preserved and fails closed.
func cleanupInvalidConcurrentIndex(ctx context.Context, conn *pgxpool.Conn, spec ConcurrentIndexSpec) error {
	regclass := pgx.Identifier{spec.Schema, spec.Name}.Sanitize()
	var schemaName, relationName, relationKind string
	var isValid bool
	var tableSchema, tableName string
	err := conn.QueryRow(ctx, `
		SELECT n.nspname, c.relname, c.relkind::text, COALESCE(i.indisvalid, FALSE),
		       COALESCE(tn.nspname, ''), COALESCE(tc.relname, '')
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_index i ON i.indexrelid = c.oid
		LEFT JOIN pg_class tc ON tc.oid = i.indrelid
		LEFT JOIN pg_namespace tn ON tn.oid = tc.relnamespace
		WHERE c.oid = to_regclass($1)
	`, regclass).Scan(&schemaName, &relationName, &relationKind, &isValid, &tableSchema, &tableName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect concurrent index %s: %w", regclass, err)
	}
	if relationKind != "i" {
		return fmt.Errorf("relation %s exists but is not an index (relkind %q); refusing to replace it", regclass, relationKind)
	}
	if schemaName != spec.Schema || relationName != spec.Name || tableSchema != spec.Schema || tableName != spec.Table {
		return fmt.Errorf("relation %s belongs to %s.%s, want %s.%s; refusing to drop a foreign index", regclass, tableSchema, tableName, spec.Schema, spec.Table)
	}
	if isValid {
		return nil
	}

	qualified := pgx.Identifier{schemaName, relationName}.Sanitize()
	if _, err := conn.Exec(ctx, "DROP INDEX CONCURRENTLY IF EXISTS "+qualified); err != nil {
		return fmt.Errorf("drop invalid concurrent index %s: %w", qualified, err)
	}
	slog.Warn("removed invalid concurrent index before migration retry", "index", qualified)
	return nil
}

// EmbeddedPlan loads the migration plan embedded in the binary.
func EmbeddedPlan() ([]Migration, error) {
	return LoadPlan(embeddedFS)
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
