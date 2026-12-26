package tenantmigrate

import (
	"encoding/json"
	"testing"
)

func TestConflictDecisionPolicyIsConsistent(t *testing.T) {
	types := []string{
		"guest_membership",
		"legacy_project_visibility",
		"legacy_private_project_admin_access",
		"private_agent_scope",
		"agent_member_targets",
		"orphan_private_agent",
		"orphan_runtime",
		"multi_workspace_owner",
		"unknown_future_type",
	}
	for _, typ := range types {
		supported := SupportedDecisions(typ)
		if len(supported) == 0 {
			t.Fatalf("type %q: supported decisions is empty", typ)
		}
		recommended := RecommendedResolution(typ)
		if !IsSupportedDecision(typ, recommended) {
			t.Fatalf("type %q: recommended %q not in supported %v", typ, recommended, supported)
		}
	}
}

func TestConflictDecisionPolicyPerType(t *testing.T) {
	cases := []struct {
		typ         string
		recommended string
		supported   []string
	}{
		{"guest_membership", "keep_guest", []string{"promote_member", "keep_guest"}},
		{"legacy_project_visibility", "convert_project", []string{"convert_project", "keep_legacy"}},
		{"legacy_private_project_admin_access", "keep_legacy", []string{"convert_project", "keep_legacy"}},
		{"private_agent_scope", "keep_legacy", []string{"keep_legacy"}},
		{"agent_member_targets", "keep_legacy", []string{"keep_legacy"}},
		{"orphan_private_agent", "keep_legacy", []string{"keep_legacy"}},
		{"orphan_runtime", "keep_legacy", []string{"keep_legacy"}},
		{"multi_workspace_owner", "keep_legacy", []string{"keep_legacy"}},
		{"unknown_future_type", "keep_legacy", []string{"keep_legacy"}},
	}
	for _, tc := range cases {
		if got := RecommendedResolution(tc.typ); got != tc.recommended {
			t.Fatalf("RecommendedResolution(%q) = %q, want %q", tc.typ, got, tc.recommended)
		}
		got := SupportedDecisions(tc.typ)
		if len(got) != len(tc.supported) {
			t.Fatalf("SupportedDecisions(%q) = %v, want %v", tc.typ, got, tc.supported)
		}
		for i := range got {
			if got[i] != tc.supported[i] {
				t.Fatalf("SupportedDecisions(%q) = %v, want %v", tc.typ, got, tc.supported)
			}
		}
	}
}

func TestConflictDecisionValidation(t *testing.T) {
	// The legacy private agent migration is out of scope for this patch:
	// convert_to_personal must be rejected and keep_legacy accepted.
	for _, decision := range []string{"convert_to_personal", "convert_project", "bogus", ""} {
		if IsSupportedDecision("private_agent_scope", decision) {
			t.Fatalf("private_agent_scope accepted unsupported decision %q", decision)
		}
	}
	if !IsSupportedDecision("private_agent_scope", "keep_legacy") {
		t.Fatal("private_agent_scope rejected keep_legacy")
	}
	if IsSupportedDecision("agent_member_targets", "convert_project") {
		t.Fatal("agent_member_targets accepted convert_project")
	}
	if !IsSupportedDecision("agent_member_targets", "keep_legacy") {
		t.Fatal("agent_member_targets rejected keep_legacy")
	}
	for _, decision := range []string{"promote_member", "keep_guest"} {
		if !IsSupportedDecision("guest_membership", decision) {
			t.Fatalf("guest_membership rejected %q", decision)
		}
	}
	if IsSupportedDecision("guest_membership", "keep_legacy") {
		t.Fatal("guest_membership accepted keep_legacy")
	}
	if !IsSupportedDecision("unknown_future_type", "keep_legacy") {
		t.Fatal("unknown type rejected keep_legacy")
	}
	if IsSupportedDecision("unknown_future_type", "convert_project") {
		t.Fatal("unknown type accepted convert_project")
	}
}

func TestSupportedDecisionsReturnsCopy(t *testing.T) {
	first := SupportedDecisions("guest_membership")
	first[0] = "mutated"
	if got := SupportedDecisions("guest_membership")[0]; got != "promote_member" {
		t.Fatalf("SupportedDecisions leaked internal slice: %q", got)
	}
}

func TestConflictItemSerializesSupportedDecisions(t *testing.T) {
	item := ConflictItem{
		ID:                    "agent-private:a1",
		Type:                  "private_agent_scope",
		RecommendedResolution: RecommendedResolution("private_agent_scope"),
		SupportedDecisions:    SupportedDecisions("private_agent_scope"),
	}
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatalf("marshal conflict item: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("unmarshal conflict item: %v", err)
	}
	if payload["recommended_resolution"] != "keep_legacy" {
		t.Fatalf("recommended_resolution = %v, want keep_legacy", payload["recommended_resolution"])
	}
	decisions, ok := payload["supported_decisions"].([]any)
	if !ok || len(decisions) != 1 || decisions[0] != "keep_legacy" {
		t.Fatalf("supported_decisions = %v, want [keep_legacy]", payload["supported_decisions"])
	}
}
