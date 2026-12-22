package selfhosttelemetry

import (
	"log/slog"
)

// Config is read once during API server startup.
//
// Self-contained build: telemetry is permanently disabled. No usage data is
// collected, written to the ledger, or sent to any endpoint.
type Config struct {
	Enabled bool
}

// ConfigFromDoNotTrack — self-contained build hard-disables telemetry.
// DO_NOT_TRACK has no effect; the returned Config is always disabled.
func ConfigFromDoNotTrack(raw string) Config {
	_ = raw
	return Config{Enabled: false}
}

// LogStartupStatus makes the disabled state observable at startup.
func LogStartupStatus(logger *slog.Logger, config Config) {
	if config.Enabled {
		logger.Info("self-host telemetry enabled")
		return
	}
	logger.Info("self-host telemetry disabled (self-contained build)")
}
