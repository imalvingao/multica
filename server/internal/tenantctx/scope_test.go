package tenantctx

import (
	"context"
	"testing"
)

func TestModeFromEnv(t *testing.T) {
	cases := []struct {
		value string
		want  Mode
	}{
		{"", ModeLegacy},
		{"legacy", ModeLegacy},
		{"dual", ModeDual},
		{"tenant", ModeTenant},
		{"  TENANT  ", ModeTenant},
		{"Dual", ModeDual},
		{"unknown", ModeLegacy},
		{"shadow", ModeLegacy},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("MULTICA_TENANT_MODE", tc.value)
			if got := ModeFromEnv(); got != tc.want {
				t.Fatalf("ModeFromEnv() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestModeHelpers(t *testing.T) {
	if ModeLegacy.TenantChecksEnabled() {
		t.Fatal("legacy must not enforce tenant checks")
	}
	if !ModeDual.TenantChecksEnabled() || !ModeTenant.TenantChecksEnabled() {
		t.Fatal("dual and tenant must enforce tenant checks")
	}
	for _, mode := range []Mode{ModeLegacy, ModeDual, ModeTenant} {
		if !mode.Valid() {
			t.Fatalf("%q should be valid", mode)
		}
	}
	if Mode("bogus").Valid() {
		t.Fatal("unknown mode must not be valid")
	}
}

func TestAdapterMatchesRevocationSet(t *testing.T) {
	mismatches := CheckRevocationSet(context.Background(), NewAdapter())
	if len(mismatches) != 0 {
		for _, m := range mismatches {
			t.Errorf("mismatch: %s", m.String())
		}
		t.Fatalf("adapter has %d revocation-set mismatches", len(mismatches))
	}
	if got := len(RevocationSet()); got != 24 {
		t.Fatalf("revocation set has %d scenarios, expected 24", got)
	}
}

// forgivingPort is a deliberately wrong port that allows everything once the
// token is not revoked. The comparison set must report mismatches for it.
type forgivingPort struct{}

func (forgivingPort) AuthorizeToken(_ context.Context, _ Mode, f TokenFacts) Decision {
	if f.State == TokenNotFound || f.State == TokenLookupUnavailable || f.State == TokenRequestCanceled {
		return Deny(401, "", "invalid token")
	}
	if f.Revoked {
		return Deny(401, "token_revoked", "token revoked")
	}
	return Allow
}

func (forgivingPort) AuthorizeWorkspace(_ context.Context, _ Mode, f WorkspaceFacts) Decision {
	if !f.MemberFound {
		return Deny(404, "", "workspace not found")
	}
	return Allow
}

func TestCheckRevocationSetDetectsExpandedPort(t *testing.T) {
	mismatches := CheckRevocationSet(context.Background(), forgivingPort{})
	if len(mismatches) == 0 {
		t.Fatal("forgiving port must produce mismatches")
	}
	seen := map[Mode]int{}
	for _, m := range mismatches {
		seen[m.Mode]++
	}
	for _, mode := range []Mode{ModeLegacy, ModeDual, ModeTenant} {
		if seen[mode] == 0 {
			t.Errorf("expected mismatches for mode %s", mode)
		}
	}
}

func TestRevocationSetCoversAcceptanceScenarios(t *testing.T) {
	wantIDs := []string{
		"token_active",
		"token_revoked",
		"token_expired",
		"token_epoch_bumped",
		"token_epoch_lookup_error",
		"token_epoch_default_missing_row",
		"token_epoch_default_missing_row_nondefault",
		"token_lookup_unavailable",
		"token_request_canceled",
		"workspace_member_removed",
		"workspace_tenant_context_missing",
		"request_tenant_header_mismatch",
		"request_tenant_header_match",
		"task_token_tenant_mismatch",
		"task_token_tenant_match",
		"tenant_membership_removed_human",
		"tenant_membership_left_human",
		"tenant_membership_removed_task_token",
		"tenant_restricted_guest_non_guest_role",
		"tenant_restricted_guest_guest_role",
		"tenant_suspended",
		"tenant_pending_review",
		"tenant_status_unknown",
		"workspace_active_member",
	}
	want := map[string]bool{}
	for _, id := range wantIDs {
		want[id] = true
	}

	ids := map[string]bool{}
	tokenCount, workspaceCount := 0, 0
	for _, sc := range RevocationSet() {
		if sc.ID == "" || sc.Description == "" {
			t.Fatalf("scenario missing id or description: %+v", sc)
		}
		if ids[sc.ID] {
			t.Fatalf("duplicate scenario id %q", sc.ID)
		}
		ids[sc.ID] = true
		if !want[sc.ID] {
			t.Errorf("unexpected scenario id %q", sc.ID)
		}
		switch sc.Stage {
		case stageToken:
			tokenCount++
		case stageWorkspace:
			workspaceCount++
		default:
			t.Errorf("scenario %q has unexpected stage %q", sc.ID, sc.Stage)
		}
	}
	for _, id := range wantIDs {
		if !ids[id] {
			t.Errorf("revocation set is missing required scenario %q", id)
		}
	}
	if tokenCount != 9 || workspaceCount != 15 {
		t.Errorf("scenario counts = %d token + %d workspace, want 9 + 15", tokenCount, workspaceCount)
	}
	if len(ids) != len(wantIDs) {
		t.Errorf("scenario count = %d, want %d", len(ids), len(wantIDs))
	}
}
