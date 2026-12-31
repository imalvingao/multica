package modelapi

import (
	"reflect"
	"testing"
)

func TestProjectStepDefaultsChoicesThenEnterpriseNoInvalidFallback(t *testing.T) {
	enterprise := map[string]string{"epic": "p1", "story": "p2", "issue": "p3", "sub_issue": "px"}
	choices := map[string]string{"epic": "p9"}

	got := ProjectStepDefaults(enterprise, choices)
	want := map[string]string{"epic": "p9", "story": "p2", "issue": "p3"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("projected defaults = %+v, want %+v", got, want)
	}

	// An explicit invalid choice is preserved and never falls back to the
	// enterprise default for the same step.
	if got["epic"] != "p9" {
		t.Fatalf("explicit invalid choice fell back: %+v", got)
	}

	// Empty explicit choices restore inheritance from enterprise defaults.
	cleared := ProjectStepDefaults(enterprise, map[string]string{"epic": ""})
	if cleared["epic"] != "p1" || cleared["story"] != "p2" || cleared["issue"] != "p3" {
		t.Fatalf("cleared projection = %+v", cleared)
	}
	if _, ok := cleared["sub_issue"]; ok {
		t.Fatalf("unsupported step leaked into projection: %+v", cleared)
	}
	if got := ProjectStepDefaults(nil, nil); len(got) != 0 || got == nil {
		t.Fatalf("empty projection = %#v, want empty non-nil map", got)
	}
}

func TestWorkspacePolicyRevIsMonotonicPerWorkspace(t *testing.T) {
	if got := WorkspacePolicyRev(0); got != 1 {
		t.Fatalf("initial policy rev = %d, want 1", got)
	}
	prev := WorkspacePolicyRev(0)
	for choiceRev := int64(1); choiceRev <= 5; choiceRev++ {
		next := WorkspacePolicyRev(choiceRev)
		if next != prev+1 {
			t.Fatalf("policy rev %d = %d, want %d", choiceRev, next, prev+1)
		}
		prev = next
	}
	if WorkspacePolicyRev(-3) != 1 {
		t.Fatalf("negative choice rev must clamp to initial revision")
	}
}
