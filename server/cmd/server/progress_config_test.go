package main

import "testing"

func TestParseAgentProgressCheckpointExtensions(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want int
	}{
		{"", 0},
		{"0", 0},
		{"1", 1},
		{"2", 2},
		{" 1 ", 1},
	} {
		got, err := parseAgentProgressCheckpointExtensions(tc.raw)
		if err != nil {
			t.Fatalf("parseAgentProgressCheckpointExtensions(%q) failed: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("parseAgentProgressCheckpointExtensions(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
	for _, raw := range []string{"-1", "3", "1.5", "two", "999"} {
		got, err := parseAgentProgressCheckpointExtensions(raw)
		if err == nil {
			t.Fatalf("parseAgentProgressCheckpointExtensions(%q) = %d, want error", raw, got)
		}
		if got != 0 {
			t.Fatalf("parseAgentProgressCheckpointExtensions(%q) returned %d alongside error", raw, got)
		}
	}
}
