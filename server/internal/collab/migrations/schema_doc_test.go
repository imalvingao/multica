package migrations

import (
	"os"
	"strings"
	"testing"
)

func TestSchemaV01BaselineChangeDocConsistency(t *testing.T) {
	raw, err := os.ReadFile("SCHEMA_V01.md")
	if err != nil {
		t.Fatalf("read SCHEMA_V01.md: %v", err)
	}
	doc := string(raw)
	for _, want := range []string{
		"`no` (nullable, positive, unique per tenant and requirement:",
		"draft rows must have `no` NULL",
		"confirmed and superseded rows require a",
		"`baseline_scope_list_idx` and\n`change_scope_list_idx` on `(tenant_id, scope_kind, scope_key, updated_at DESC, id)`",
		"`baseline_requirement_list_idx` and `change_requirement_list_idx` on\n`(tenant_id, requirement_id, created_at ASC, id)`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("SCHEMA_V01.md baseline/change documentation missing %q", want)
		}
	}
}

func TestSchemaV01EpicSolutionDocConsistency(t *testing.T) {
	raw, err := os.ReadFile("SCHEMA_V01.md")
	if err != nil {
		t.Fatalf("read SCHEMA_V01.md: %v", err)
	}
	doc := string(raw)
	for _, want := range []string{
		"`v01.0069_epic_solution_core`",
		"`collab.epic`, `collab.solution`, and `collab.story` (increment `v01.0069_epic_solution_core`)",
		"`solution_active_unique`",
		"`solution_active_not_archived_check`",
		"`epic_scope_list_idx`",
		"`story_epic_list_idx`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("SCHEMA_V01.md epic/solution documentation missing %q", want)
		}
	}
}
