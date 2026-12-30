package main

import (
	"strings"
	"testing"
)

func TestParseCollabArgs(t *testing.T) {
	valid := []struct {
		name    string
		args    []string
		wantDir string
		wantTo  string
	}{
		{"up", []string{"up"}, "up", ""},
		{"down", []string{"down"}, "down", ""},
		{"up with separate target", []string{"up", "--to", "v01.0001_shared_foundation"}, "up", "v01.0001_shared_foundation"},
		{"down with equals target", []string{"down", "--to=v01.0001_shared_foundation"}, "down", "v01.0001_shared_foundation"},
		{"target trimmed", []string{"up", "--to", "  v01.0001_shared_foundation  "}, "up", "v01.0001_shared_foundation"},
		{"equals target trimmed", []string{"up", "--to= v01.0001_shared_foundation "}, "up", "v01.0001_shared_foundation"},
	}
	for _, tt := range valid {
		t.Run(tt.name, func(t *testing.T) {
			direction, target, err := parseCollabArgs(tt.args)
			if err != nil {
				t.Fatalf("parseCollabArgs(%v) error = %v", tt.args, err)
			}
			if direction != tt.wantDir || target != tt.wantTo {
				t.Errorf("parseCollabArgs(%v) = (%q, %q), want (%q, %q)", tt.args, direction, target, tt.wantDir, tt.wantTo)
			}
		})
	}

	invalid := []struct {
		name string
		args []string
		want string
	}{
		{"no args", nil, "usage:"},
		{"empty direction", []string{""}, "invalid collab migration direction"},
		{"unknown direction", []string{"sideways"}, "invalid collab migration direction"},
		{"missing target", []string{"up", "--to"}, "--to requires"},
		{"empty separate target", []string{"up", "--to", "  "}, "--to requires"},
		{"empty equals target", []string{"up", "--to="}, "--to requires"},
		{"unknown flag", []string{"up", "--force"}, "unknown collab migrate argument"},
		{"positional extra", []string{"up", "v01.0001_shared_foundation"}, "unknown collab migrate argument"},
	}
	for _, tt := range invalid {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parseCollabArgs(tt.args)
			if err == nil {
				t.Fatalf("parseCollabArgs(%v) should fail", tt.args)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want substring %q", err.Error(), tt.want)
			}
		})
	}
}
