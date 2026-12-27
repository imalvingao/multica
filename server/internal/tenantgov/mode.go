// Package tenantgov holds the tenant governance use-case rules that sit behind
// the existing route registration functions: rollout-mode route availability,
// registration review, invitation acceptance, platform read-only audit, tenant
// suspension, member exit and agent ownership transfer. Handlers keep transport
// concerns (decoding, persistence, response writing) and delegate the business
// decisions to this package so the same rules can be replayed without HTTP.
package tenantgov

import (
	"os"
	"strings"
)

// Mode is the tenant rollout mode selected by MULTICA_TENANT_MODE.
type Mode string

const (
	// ModeLegacy keeps pre-multi-tenant behavior: new tenant routes are hidden.
	ModeLegacy Mode = "legacy"
	// ModeDual keeps reads and migration confirmations open; other new writes
	// answer 403 tenant_mode_unavailable.
	ModeDual Mode = "dual"
	// ModeTenant enables the full tenant governance surface.
	ModeTenant Mode = "tenant"
)

// ModeFromEnv resolves the active mode from MULTICA_TENANT_MODE. Empty and
// unrecognized values fall back to legacy.
func ModeFromEnv() Mode {
	return ParseMode(os.Getenv("MULTICA_TENANT_MODE"))
}

// ParseMode normalizes a raw mode value to a known mode, falling back to legacy.
func ParseMode(raw string) Mode {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ModeDual):
		return ModeDual
	case string(ModeTenant):
		return ModeTenant
	default:
		return ModeLegacy
	}
}

// NameFromEnv returns the normalized raw MULTICA_TENANT_MODE value ("legacy"
// when unset), preserving unrecognized values for status/config reporting.
func NameFromEnv() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	if mode == "" {
		return string(ModeLegacy)
	}
	return mode
}

// SaaSEnabled reports whether tenant-aware endpoints are reachable at all.
func (m Mode) SaaSEnabled() bool {
	return m == ModeDual || m == ModeTenant
}

// IsTenant reports whether full tenant mode is active.
func (m Mode) IsTenant() bool {
	return m == ModeTenant
}

// Valid reports whether m is one of the known modes.
func (m Mode) Valid() bool {
	return m == ModeLegacy || m == ModeDual || m == ModeTenant
}

// PlatformConsoleEnabled reports whether the platform console is enabled.
// The default is on; only an explicit false-like value disables it.
func PlatformConsoleEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PLATFORM_CONSOLE_ENABLED")))
	return v == "" || v == "1" || v == "true" || v == "yes" || v == "on"
}

// OnboardingEnabled reports whether self-service onboarding is on. The
// documented switch is TENANT_ONBOARDING_ENABLED; the legacy ONBOARDING_ENABLED
// name is honoured only when the documented variable is unset.
func OnboardingEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("TENANT_ONBOARDING_ENABLED")))
	if v == "" {
		v = strings.ToLower(strings.TrimSpace(os.Getenv("ONBOARDING_ENABLED")))
	}
	return v == "" || v == "1" || v == "true" || v == "yes" || v == "on"
}
