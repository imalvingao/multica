package modelapi

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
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

	// EnvDeploymentIdentities lists the deployment operator identities
	// (comma-separated UUIDs) authorized to run offline import, switch,
	// rollback and recompilation commands.
	EnvDeploymentIdentities = "MULTICA_MODEL_API_DEPLOYMENT_IDENTITIES"
)

// DeploymentModeState is the authoritative deployment mode marker. A missing
// row reads as legacy mode with egress enabled and scheduling running.
type DeploymentModeState struct {
	Mode             string
	EgressEnabled    bool
	SchedulingPaused bool
	Rev              int64
	Found            bool
}

// LoadDeploymentMode reads the primary database mode marker. A missing row is
// an explicit legacy default; unreadable or malformed rows return an error so
// callers fail closed.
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
		return DeploymentModeState{
			Mode:          DeploymentModeLegacy,
			EgressEnabled: true,
			Rev:           0,
			Found:         false,
		}, nil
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

// TenantEgressOpen reports whether tenant-mode external egress may run. Both
// the tenant mode and the egress switch must be open and scheduling must not
// be paused.
func (s DeploymentModeState) TenantEgressOpen() bool {
	return s.Mode == DeploymentModeTenant && s.EgressEnabled && !s.SchedulingPaused
}

// LegacyReadable reports whether the legacy deployment singleton may still be
// read. Once the marker commits tenant mode the legacy path is closed even if
// the legacy config is present.
func (s DeploymentModeState) LegacyReadable() bool {
	return s.Mode == DeploymentModeLegacy
}

// ParseDeploymentIdentities canonicalizes an authorized operator identity list.
// Invalid entries are ignored so one malformed value cannot authorize or
// break valid identities.
func ParseDeploymentIdentities(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, raw := range values {
		id := strings.ToLower(strings.TrimSpace(raw))
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// LoadDeploymentIdentitiesFromEnv parses the authorized deployment operator
// identities from the deployment environment.
func LoadDeploymentIdentitiesFromEnv(getenv func(string) string) []string {
	if getenv == nil {
		return nil
	}
	raw := strings.TrimSpace(getenv(EnvDeploymentIdentities))
	if raw == "" {
		return nil
	}
	return ParseDeploymentIdentities(strings.Split(raw, ","))
}

// IsAuthorizedDeploymentIdentity reports whether operatorID is one of the
// configured deployment operator identities. Offline import, switch, rollback
// and recompilation commands are restricted to these identities.
func IsAuthorizedDeploymentIdentity(operatorID string, authorized []string) bool {
	id := strings.ToLower(strings.TrimSpace(operatorID))
	if _, err := uuid.Parse(id); err != nil {
		return false
	}
	for _, allowed := range authorized {
		if strings.ToLower(strings.TrimSpace(allowed)) == id {
			return true
		}
	}
	return false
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
