package modelapi

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// Deployment modes for the split external executor (ARC-MUL-430 3.4.5). The
// mode marker lives in the primary database so every new instance verifies
// the same committed value; once switched to tenant mode the legacy
// deployment singleton is never read again, even when tenant configuration is
// missing.
const (
	DeploymentModeLegacy = "legacy"
	DeploymentModeTenant = "tenant"
)

// DeploymentModeState is the authoritative deployment mode marker. The 1158
// migration initializes the single current row; a missing row or unreadable
// marker is a closed deployment and callers must fail closed.
type DeploymentModeState struct {
	Mode             string
	EgressEnabled    bool
	SchedulingPaused bool
	Rev              int64
	Found            bool
}

// LoadDeploymentMode reads the primary database mode marker. A missing row is
// never treated as an implicit legacy default: it returns an error so legacy
// reads, tenant resolution, sends and write-backs all fail closed. Unreadable
// or malformed rows return an error as well.
func LoadDeploymentMode(ctx context.Context, q Queryer) (DeploymentModeState, error) {
	if q == nil {
		return DeploymentModeState{}, errors.New("modelapi: deployment mode reader is unavailable")
	}
	var state DeploymentModeState
	err := q.QueryRow(ctx, `
		SELECT mode, egress_enabled, scheduling_paused, rev
		FROM model_api_deployment_mode
		WHERE name = 'current'
	`).Scan(&state.Mode, &state.EgressEnabled, &state.SchedulingPaused, &state.Rev)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeploymentModeState{}, errors.New("modelapi: deployment mode marker is missing")
	}
	if err != nil {
		return DeploymentModeState{}, errors.New("modelapi: load deployment mode failed")
	}
	if state.Mode != DeploymentModeLegacy && state.Mode != DeploymentModeTenant {
		return DeploymentModeState{}, errors.New("modelapi: deployment mode is invalid")
	}
	if state.Rev < 1 {
		return DeploymentModeState{}, errors.New("modelapi: deployment mode revision is invalid")
	}
	state.Found = true
	return state, nil
}

// TenantEgressOpen reports whether tenant-mode external egress may run. The
// marker must be present, in tenant mode, with egress enabled and scheduling
// not paused.
func (s DeploymentModeState) TenantEgressOpen() bool {
	return s.Found && s.Mode == DeploymentModeTenant && s.EgressEnabled && !s.SchedulingPaused
}

// LegacyReadable reports whether the legacy deployment singleton may still be
// read. The marker must be present, in legacy mode, with legacy egress
// explicitly enabled and scheduling not paused; once egress is closed, the
// marker commits tenant mode or is missing, the legacy path is closed even if
// the legacy config is present.
func (s DeploymentModeState) LegacyReadable() bool {
	return s.Found && s.Mode == DeploymentModeLegacy && s.EgressEnabled && !s.SchedulingPaused
}

// DeploymentModeProvider loads the authoritative deployment mode marker. Every
// resolution, fence and adapter check calls it so an atomic marker update is
// observed by all instances without restart.
type DeploymentModeProvider interface {
	LoadDeploymentMode(ctx context.Context) (DeploymentModeState, error)
}

// PGDeploymentModeProvider reads the marker from the primary database.
type PGDeploymentModeProvider struct {
	DB Queryer
}

// LoadDeploymentMode implements DeploymentModeProvider.
func (p PGDeploymentModeProvider) LoadDeploymentMode(ctx context.Context) (DeploymentModeState, error) {
	return LoadDeploymentMode(ctx, p.DB)
}
