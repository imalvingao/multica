package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/migrations"
	"github.com/multica-ai/multica/server/internal/dbstartup"
)

func runCollabCommand(args []string) error {
	direction, targetVersion, err := parseCollabArgs(args)
	if err != nil {
		return err
	}

	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}

	startupSettings := dbstartup.SettingsFromEnv()
	poolConfig, err := dbstartup.ParsePoolConfig(dbURL, startupSettings.ConnectTimeout)
	if err != nil {
		return fmt.Errorf("unable to connect to database: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return fmt.Errorf("unable to connect to database: %w", err)
	}
	defer pool.Close()

	retryOptions := startupSettings.RetryOptions()
	retryOptions.ShouldRetry = dbstartup.IsTransientDatabaseError
	if err := dbstartup.Retry(ctx, retryOptions, pool.Ping); err != nil {
		return fmt.Errorf("unable to ping database: %w", err)
	}

	result, err := migrations.Run(ctx, pool, migrations.Options{
		Direction:     migrations.Direction(direction),
		TargetVersion: targetVersion,
	})
	if err != nil {
		return err
	}
	slog.Info("collab migration run complete",
		"direction", direction,
		"target", targetVersion,
		"applied", result.Applied,
		"rolled_back", result.RolledBack,
	)
	fmt.Printf("collab migration %s complete: applied=%d rolled_back=%d\n", direction, len(result.Applied), len(result.RolledBack))
	return nil
}

func parseCollabArgs(args []string) (direction string, targetVersion string, err error) {
	if len(args) == 0 {
		return "", "", fmt.Errorf("usage: migrate collab <up|down> [--to <version>]")
	}
	direction = args[0]
	if direction != "up" && direction != "down" {
		return "", "", fmt.Errorf("invalid collab migration direction %q (want \"up\" or \"down\")", direction)
	}
	for i := 1; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--to":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--to requires a collab migration version")
			}
			i++
			targetVersion = strings.TrimSpace(args[i])
			if targetVersion == "" {
				return "", "", fmt.Errorf("--to requires a non-empty collab migration version")
			}
		case strings.HasPrefix(arg, "--to="):
			targetVersion = strings.TrimSpace(strings.TrimPrefix(arg, "--to="))
			if targetVersion == "" {
				return "", "", fmt.Errorf("--to requires a non-empty collab migration version")
			}
		default:
			return "", "", fmt.Errorf("unknown collab migrate argument %q", arg)
		}
	}
	return direction, targetVersion, nil
}
