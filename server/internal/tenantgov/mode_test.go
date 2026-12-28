package tenantgov

import "testing"

func TestParseMode(t *testing.T) {
	cases := []struct {
		raw  string
		want Mode
	}{
		{"", ModeLegacy},
		{"legacy", ModeLegacy},
		{"legacy ", ModeLegacy},
		{"dual", ModeDual},
		{" DUAL ", ModeDual},
		{"tenant", ModeTenant},
		{"TENANT", ModeTenant},
		{"unknown", ModeLegacy},
	}
	for _, tc := range cases {
		if got := ParseMode(tc.raw); got != tc.want {
			t.Errorf("ParseMode(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestModeFromEnvAndName(t *testing.T) {
	t.Setenv("MULTICA_TENANT_MODE", "")
	if got := ModeFromEnv(); got != ModeLegacy {
		t.Fatalf("ModeFromEnv() with empty env = %q, want legacy", got)
	}
	if got := NameFromEnv(); got != "legacy" {
		t.Fatalf("NameFromEnv() with empty env = %q, want legacy", got)
	}

	t.Setenv("MULTICA_TENANT_MODE", " Dual ")
	if got := ModeFromEnv(); got != ModeDual {
		t.Fatalf("ModeFromEnv() = %q, want dual", got)
	}
	if got := NameFromEnv(); got != "dual" {
		t.Fatalf("NameFromEnv() = %q, want dual", got)
	}

	t.Setenv("MULTICA_TENANT_MODE", "unknown")
	if got := ModeFromEnv(); got != ModeLegacy {
		t.Fatalf("ModeFromEnv() unknown = %q, want legacy fallback", got)
	}
	if got := NameFromEnv(); got != "unknown" {
		t.Fatalf("NameFromEnv() unknown = %q, want raw preserved", got)
	}
}

func TestModePredicates(t *testing.T) {
	cases := []struct {
		mode      Mode
		saas      bool
		isTenant  bool
		valid     bool
		checkName string
	}{
		{ModeLegacy, false, false, true, "legacy"},
		{ModeDual, true, false, true, "dual"},
		{ModeTenant, true, true, true, "tenant"},
		{Mode("other"), false, false, false, "other"},
	}
	for _, tc := range cases {
		if got := tc.mode.SaaSEnabled(); got != tc.saas {
			t.Errorf("%s.SaaSEnabled() = %v, want %v", tc.checkName, got, tc.saas)
		}
		if got := tc.mode.IsTenant(); got != tc.isTenant {
			t.Errorf("%s.IsTenant() = %v, want %v", tc.checkName, got, tc.isTenant)
		}
		if got := tc.mode.Valid(); got != tc.valid {
			t.Errorf("%s.Valid() = %v, want %v", tc.checkName, got, tc.valid)
		}
	}
}

func TestPlatformConsoleEnabled(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"", true},
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{"on", true},
		{"0", false},
		{"false", false},
		{"no", false},
		{"off", false},
	}
	for _, tc := range cases {
		t.Setenv("PLATFORM_CONSOLE_ENABLED", tc.raw)
		if got := PlatformConsoleEnabled(); got != tc.want {
			t.Errorf("PlatformConsoleEnabled(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func TestOnboardingEnabledPrecedence(t *testing.T) {
	cases := []struct {
		name   string
		docVar string
		oldVar string
		want   bool
	}{
		{"both unset defaults on", "", "", true},
		{"documented flag on", "true", "", true},
		{"documented flag off", "false", "", false},
		{"documented flag wins over legacy on", "0", "1", false},
		{"legacy fallback when documented unset", "", "yes", true},
		{"legacy off when documented unset", "", "0", false},
		{"documented empty falls back to legacy", " ", "on", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TENANT_ONBOARDING_ENABLED", tc.docVar)
			t.Setenv("ONBOARDING_ENABLED", tc.oldVar)
			if got := OnboardingEnabled(); got != tc.want {
				t.Fatalf("OnboardingEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}
