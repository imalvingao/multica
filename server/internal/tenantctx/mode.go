// Package tenantctx provides the tenant-context adapter that sits in front of
// the request middleware which resolves workspace membership and task-token
// state. It keeps the legacy decision logic authoritative, shadows the unified
// scope port against it, and latches a fail-safe switch whenever the port
// would widen the allowed set or differ without explanation.
package tenantctx

import (
	"os"
	"strings"
)

// Mode is the tenant rollout mode selected by MULTICA_TENANT_MODE.
type Mode string

const (
	// ModeLegacy keeps pre-multi-tenant behavior unchanged; tenant checks are off.
	ModeLegacy Mode = "legacy"
	// ModeDual runs the unified port in shadow mode; legacy stays authoritative.
	ModeDual Mode = "dual"
	// ModeTenant lets the unified port decide until the fail-safe switch stops.
	ModeTenant Mode = "tenant"
)

// ModeFromEnv resolves the active mode from MULTICA_TENANT_MODE.
// Unrecognized or empty values fall back to legacy, matching the existing
// middleware behavior. The env var is read on every call so a mode change does
// not require rebuilding middleware.
func ModeFromEnv() Mode {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE"))) {
	case string(ModeDual):
		return ModeDual
	case string(ModeTenant):
		return ModeTenant
	default:
		return ModeLegacy
	}
}

// TenantChecksEnabled reports whether tenant membership and tenant headers are
// enforced in this mode.
func (m Mode) TenantChecksEnabled() bool {
	return m == ModeDual || m == ModeTenant
}

// Valid reports whether m is one of the known modes.
func (m Mode) Valid() bool {
	return m == ModeLegacy || m == ModeDual || m == ModeTenant
}
