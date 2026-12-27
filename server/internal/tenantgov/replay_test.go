package tenantgov

import "testing"

func TestReplaySetIsFixedAndComplete(t *testing.T) {
	set := ReplaySet()
	if len(set) != 43 {
		t.Fatalf("ReplaySet() has %d scenarios, want 43", len(set))
	}
	seen := map[string]bool{}
	perFlow := map[string]int{}
	for _, sc := range set {
		if sc.ID == "" || sc.Flow == "" || sc.Description == "" {
			t.Errorf("scenario missing metadata: %+v", sc)
		}
		if seen[sc.ID] {
			t.Errorf("duplicate scenario id %q", sc.ID)
		}
		seen[sc.ID] = true
		perFlow[sc.Flow]++
	}
	wantFlows := map[string]int{
		FlowRegistrationReview:    8,
		FlowInvitation:            9,
		FlowPlatformReadOnlyAudit: 5,
		FlowTenantSuspend:         7,
		FlowMemberExit:            6,
		FlowAgentOwnership:        8,
	}
	if len(perFlow) != len(wantFlows) {
		t.Fatalf("replay covers %d flows, want %d: %v", len(perFlow), len(wantFlows), perFlow)
	}
	for flow, want := range wantFlows {
		if perFlow[flow] != want {
			t.Errorf("flow %s has %d scenarios, want %d", flow, perFlow[flow], want)
		}
	}
}

func TestReplaySetMatchesRulesInEveryMode(t *testing.T) {
	modes := []Mode{ModeLegacy, ModeDual, ModeTenant}
	for _, sc := range ReplaySet() {
		for _, mode := range modes {
			want := sc.Expect(mode)
			got := sc.Run(mode)
			if got != want {
				t.Errorf("scenario %s mode %s: run = %+v, expect = %+v", sc.ID, mode, got, want)
			}
			if !want.Allow && (want.Status == 0 || want.Code == "" && sc.Flow != FlowInvitation) {
				t.Errorf("scenario %s mode %s: denial missing status/code: %+v", sc.ID, mode, want)
			}
		}
	}
}

func TestReplaySetModeConvergence(t *testing.T) {
	// In tenant mode every flow reaches its business outcome; dual mode opens
	// reads and migration confirmations while refusing full-mode routes. Legacy
	// hides the governance surface with 404.
	for _, sc := range ReplaySet() {
		legacy := sc.Expect(ModeLegacy)
		dual := sc.Expect(ModeDual)
		tenant := sc.Expect(ModeTenant)
		if sc.Flow == FlowInvitation {
			if legacy.Status != 404 || legacy.Code != "" || legacy.Message != "invitation not found" {
				t.Errorf("scenario %s: legacy invitation response = %+v, want plain 404", sc.ID, legacy)
			}
		} else if legacy.Status != 404 || legacy.Code != "not_found" {
			t.Errorf("scenario %s: legacy = %+v, want 404 not_found", sc.ID, legacy)
		}
		if dual.Allow && !tenant.Allow {
			t.Errorf("scenario %s: dual allows but tenant denies", sc.ID)
		}
		if tenant.Allow && !dual.Allow {
			// Full-mode routes and onboarding are intentionally hidden in dual.
			if dual.Status != 403 || dual.Code != "tenant_mode_unavailable" {
				t.Errorf("scenario %s: tenant allows but dual denied with %+v, want tenant_mode_unavailable", sc.ID, dual)
			}
		}
	}
}
