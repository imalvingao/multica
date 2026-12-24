package main

import "testing"

func TestParseTargetVersionArg(t *testing.T) {
	cases := []struct {
		args    []string
		want    int
		wantErr bool
	}{
		{[]string{}, 0, false},
		{[]string{"--to", "992"}, 992, false},
		{[]string{"--to=993"}, 993, false},
		{[]string{"--to=993_tenant_constraints"}, 993, false},
		{[]string{"--to"}, 0, true},
		{[]string{"--to", "abc"}, 0, true},
		{[]string{"--to", "0"}, 0, true},
	}
	for _, tc := range cases {
		got, err := parseTargetVersionArg(tc.args)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseTargetVersionArg(%v) expected error, got %d", tc.args, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("parseTargetVersionArg(%v) = %d, %v; want %d, nil", tc.args, got, err, tc.want)
		}
	}
}

func TestMigrationVersionNumber(t *testing.T) {
	if n, ok := migrationVersionNumber("993_tenant_constraints"); !ok || n != 993 {
		t.Fatalf("got %d %v", n, ok)
	}
	if _, ok := migrationVersionNumber("no_number"); ok {
		t.Fatal("expected non-numeric prefix to be rejected")
	}
}
