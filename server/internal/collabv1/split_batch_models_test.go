package collabv1

import (
	"context"
	"reflect"
	"testing"
)

func splitViolationCodes(violations []SplitViolation) []string {
	out := make([]string, 0, len(violations))
	for _, v := range violations {
		out = append(out, v.LocalID+"|"+v.Field+"|"+v.Code)
	}
	return out
}

func TestSplitTreeHashCanonicalAndOrdering(t *testing.T) {
	tree := splitTestTreeEpicStory()
	hash := ComputeSplitTreeHash(tree)
	if len(hash) != 64 {
		t.Fatalf("tree hash length = %d", len(hash))
	}
	reversed := []SplitNode{tree[2], tree[0], tree[1]}
	if got := ComputeSplitTreeHash(reversed); got != hash {
		t.Fatalf("reordered tree hash = %s, want %s", got, hash)
	}
	edited := splitTestTreeEpicStory()
	edited[1].Fields.Title = "Story one edited"
	if got := ComputeSplitTreeHash(edited); got == hash {
		t.Fatalf("edited tree kept the same hash")
	}
	if got := ComputeSplitTreeHash(nil); got != "" {
		t.Fatalf("empty tree hash = %q, want blank", got)
	}
	ordered := orderSplitNodes(reversed)
	ids := []string{}
	for _, node := range ordered {
		ids = append(ids, node.LocalID)
	}
	if !reflect.DeepEqual(ids, []string{"e1", "s1", "s2"}) {
		t.Fatalf("topological order = %v", ids)
	}
	// orderSplitNodes is stable for siblings and does not mutate its input.
	if reversed[0].LocalID != "s2" {
		t.Fatalf("orderSplitNodes mutated input")
	}
}

func TestSplitTreeViolations(t *testing.T) {
	epicStory := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}
	reqNodes := func(nodes ...SplitNode) []SplitNode { return nodes }
	e1 := splitTestNode("e1", "", SplitKindEpic, "Epic one")
	s1 := splitTestNode("s1", "e1", SplitKindStory, "Story one")

	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStory, reqNodes(e1))); !reflect.DeepEqual(got, []string{"e1|nodes|MISSING_CHILD"}) {
		t.Fatalf("missing child violations = %v", got)
	}
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStory, reqNodes(e1, s1))); len(got) != 0 {
		t.Fatalf("complete tree violations = %v", got)
	}
	// An issue node under an epic is not a valid story child layer, but the
	// structural layer mismatch surfaces as an invalid layer violation.
	issueUnderEpic := splitTestNode("i1", "e1", SplitKindIssue, "Issue one")
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStory, reqNodes(e1, issueUnderEpic))); len(got) < 2 {
		t.Fatalf("invalid layer violations = %v", got)
	}

	epicStoryIssue := []SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory), splitManualStep(SplitKindIssue)}
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStoryIssue, reqNodes(e1, s1))); !reflect.DeepEqual(got, []string{"s1|nodes|MISSING_PRIMARY"}) {
		t.Fatalf("missing primary violations = %v", got)
	}
	i1 := splitTestNode("i1", "s1", SplitKindIssue, "Issue one")
	i2 := splitTestNode("i2", "s1", SplitKindIssue, "Issue two")
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStoryIssue, reqNodes(e1, s1, i1, i2))); !reflect.DeepEqual(got, []string{"s1|nodes|MULTIPLE_PRIMARY"}) {
		t.Fatalf("multiple primary violations = %v", got)
	}

	storyIssue := []SplitStep{splitManualStep(SplitKindIssue)}
	sourceRoot1 := splitTestNode("i1", "", SplitKindIssue, "Primary one")
	sourceRoot2 := splitTestNode("i2", "", SplitKindIssue, "Primary two")
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceStory, nil, storyIssue, reqNodes(sourceRoot1, sourceRoot2))); !reflect.DeepEqual(got, []string{"|nodes|MULTIPLE_PRIMARY"}) {
		t.Fatalf("story multiple primary violations = %v", got)
	}
	storyWrongLayer := splitTestNode("s1", "", SplitKindStory, "Wrong root")
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceStory, nil, storyIssue, reqNodes(storyWrongLayer))); !reflect.DeepEqual(got, []string{"|nodes|MISSING_PRIMARY", "s1|kind|INVALID_LAYER"}) {
		t.Fatalf("story wrong layer violations = %v", got)
	}

	appendSteps := []SplitStep{splitManualStep(SplitKindSubIssue)}
	sub := splitTestNode("u1", "", SplitKindSubIssue, "Sub issue")
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceStory, nil, appendSteps, reqNodes(sub))); len(got) != 0 {
		t.Fatalf("append violations = %v", got)
	}
	if got := splitViolationCodes(ComputeSplitTreeViolations(SplitSourceStory, nil, appendSteps, reqNodes(sourceRoot1))); len(got) < 2 {
		t.Fatalf("append wrong layer violations = %v", got)
	}
	if got := ComputeSplitTreeViolations(SplitSourceRequirement, nil, epicStory, []SplitNode{}); len(got) != 0 {
		t.Fatalf("empty tree violations = %v, expected none from the pure helper", got)
	}
}

func TestSplitNodeFingerprintAndAppendMode(t *testing.T) {
	base := SplitNodeFields{Title: "  Add  Project   Filter ", Criteria: []string{"Criteria  One", "Second"}}
	upper := SplitNodeFields{Title: "add project filter", Criteria: []string{"criteria one", "SECOND"}}
	fp1 := splitNodeFingerprint("requirement", "parent-1", "baseline-1", SplitKindEpic, base)
	fp2 := splitNodeFingerprint("requirement", "parent-1", "baseline-1", SplitKindEpic, upper)
	if fp1 != fp2 {
		t.Fatalf("normalized fingerprints differ: %s vs %s", fp1, fp2)
	}
	otherCriteria := base
	otherCriteria.Criteria = []string{"Criteria One"}
	if got := splitNodeFingerprint("requirement", "parent-1", "baseline-1", SplitKindEpic, otherCriteria); got == fp1 {
		t.Fatalf("different criteria produced the same fingerprint")
	}
	if got := splitNodeFingerprint("requirement", "parent-2", "baseline-1", SplitKindEpic, base); got == fp1 {
		t.Fatalf("different parent produced the same fingerprint")
	}
	if got := splitNodeFingerprint("requirement", "parent-1", "baseline-1", SplitKindStory, base); got == fp1 {
		t.Fatalf("different kind produced the same fingerprint")
	}

	if !splitBatchAppendMode([]SplitStep{splitManualStep(SplitKindSubIssue)}) {
		t.Fatalf("single sub_issue step should be append mode")
	}
	if splitBatchAppendMode([]SplitStep{splitManualStep(SplitKindEpic), splitManualStep(SplitKindStory)}) {
		t.Fatalf("epic/story steps must not be append mode")
	}
	if splitBatchAppendMode(nil) {
		t.Fatalf("empty steps must not be append mode")
	}
}

func TestSplitApplyTreeEditPreservesMetadata(t *testing.T) {
	existing := []SplitNodeRecord{
		{
			SplitNode:      splitTestNode("s1", "e1", SplitKindStory, "Story one"),
			Origin:         SplitNodeOriginAgent,
			AttemptID:      "00000000-0000-4000-8000-000000000010",
			OriginalFields: SplitNodeFields{Title: "Story one", Description: "Story one description", Criteria: []string{"Criterion s1"}, Type: SplitKindStoryTypeUser},
			Diff:           map[string]any{},
		},
	}
	updated := splitTestNode("s1", "e1", SplitKindStory, "Story one edited")
	updated.Fields.Criteria = []string{"Criterion s1", "New criterion"}
	nodes := []SplitNode{updated, splitTestNode("s2", "e1", SplitKindStory, "Story two")}
	out := splitApplyTreeEdit(existing, nodes)
	if len(out) != 2 {
		t.Fatalf("edited nodes = %+v", out)
	}
	s1 := out[0]
	if s1.LocalID != "s1" || s1.Origin != SplitNodeOriginAgent || s1.AttemptID == "" {
		t.Fatalf("s1 metadata = %+v", s1)
	}
	if !s1.Edited || len(s1.Diff) == 0 || s1.OriginalFields.Title != "Story one" {
		t.Fatalf("s1 edit diff = %+v original=%+v", s1.Diff, s1.OriginalFields)
	}
	if _, ok := s1.Diff["title"]; !ok {
		t.Fatalf("s1 diff missing title: %+v", s1.Diff)
	}
	s2 := out[1]
	if s2.Origin != SplitNodeOriginManual || s2.Edited || s2.OriginalFields.Title != "Story two" || s2.Diff == nil {
		t.Fatalf("new node metadata = %+v", s2)
	}
}

func TestSplitApplyTreeEditComputesNetDiffAgainstOriginal(t *testing.T) {
	original := splitTestNode("s1", "e1", SplitKindStory, "Story one")
	original.Reason = "original reason"
	existing := []SplitNodeRecord{
		{
			SplitNode:      cloneSplitNode(original),
			Origin:         SplitNodeOriginAgent,
			AttemptID:      "00000000-0000-4000-8000-000000000010",
			OriginalFields: cloneSplitFields(original.Fields),
			Diff:           map[string]any{},
		},
	}
	edit := func(title, reason string) SplitNode {
		node := splitTestNode("s1", "e1", SplitKindStory, title)
		node.Reason = reason
		return node
	}
	apply := func(prev []SplitNodeRecord, node SplitNode) SplitNodeRecord {
		t.Helper()
		out := splitApplyTreeEdit(prev, []SplitNode{node})
		if len(out) != 1 {
			t.Fatalf("out = %+v", out)
		}
		return out[0]
	}

	first := apply(existing, edit("Story B", "reason B"))
	if !first.Edited || first.OriginalFields.Title != "Story one" {
		t.Fatalf("first edit = %+v", first)
	}
	firstTitle, _ := first.Diff["title"].(map[string]any)
	firstReason, _ := first.Diff["reason"].(map[string]any)
	if firstTitle["from"] != "Story one" || firstTitle["to"] != "Story B" || firstReason["from"] != "original reason" || firstReason["to"] != "reason B" {
		t.Fatalf("first diff = %+v", first.Diff)
	}

	second := apply([]SplitNodeRecord{first}, edit("Story C", "reason C"))
	secondTitle, _ := second.Diff["title"].(map[string]any)
	secondReason, _ := second.Diff["reason"].(map[string]any)
	if !second.Edited || secondTitle["from"] != "Story one" || secondTitle["to"] != "Story C" || secondReason["from"] != "original reason" || secondReason["to"] != "reason C" {
		t.Fatalf("consecutive edit diff must stay relative to original: %+v", second.Diff)
	}

	reverted := apply([]SplitNodeRecord{second}, original)
	if !reverted.Edited {
		t.Fatalf("historical edited flag lost after revert: %+v", reverted)
	}
	if len(reverted.Diff) != 0 {
		t.Fatalf("revert must clear net diff, got %+v", reverted.Diff)
	}
	if reverted.OriginalFields.Title != "Story one" || reverted.Reason != "original reason" {
		t.Fatalf("revert metadata = %+v", reverted)
	}

	again := apply([]SplitNodeRecord{reverted}, edit("Story D", "reason D"))
	againTitle, _ := again.Diff["title"].(map[string]any)
	againReason, _ := again.Diff["reason"].(map[string]any)
	if !again.Edited || againTitle["from"] != "Story one" || againTitle["to"] != "Story D" || againReason["from"] != "original reason" || againReason["to"] != "reason D" {
		t.Fatalf("edit after revert diff = %+v", again.Diff)
	}
	if _, ok := again.Diff["reason"].(map[string]any); !ok {
		t.Fatalf("missing reason diff after revert: %+v", again.Diff)
	}
}

func TestSplitReceiptHashAndFaultInjector(t *testing.T) {
	hashA := splitReceiptRequestHash(map[string]any{"a": 1, "b": "two", "c": map[string]any{"x": true, "y": []int{1, 2}}})
	hashB := splitReceiptRequestHash(map[string]any{"c": map[string]any{"y": []int{1, 2}, "x": true}, "b": "two", "a": 1})
	if hashA != hashB {
		t.Fatalf("canonical request hash depends on map insertion order: %s vs %s", hashA, hashB)
	}
	hashC := splitReceiptRequestHash(map[string]any{"a": 2, "b": "two", "c": map[string]any{"x": true, "y": []int{1, 2}}})
	if hashA == hashC {
		t.Fatalf("different request payloads produced the same hash")
	}
	if splitReceiptLockKey(Scope{}, "actor", "op", "k") == "" || splitBatchLockKey("t", "b") == "" {
		t.Fatalf("lock keys must not be empty")
	}

	injector := &MemorySplitFaultInjector{}
	if err := injector.TripSplitFault(context.Background(), SplitFaultPoint{Phase: SplitFaultConfirmAfterLock}); err != nil {
		t.Fatalf("unconfigured injector tripped: %+v", err)
	}
	injector.FailSplitAt(SplitFaultPoint{Phase: SplitFaultConfirmWriteNode, LocalID: "i1"}, nil)
	if err := injector.TripSplitFault(context.Background(), SplitFaultPoint{Phase: SplitFaultConfirmAfterLock}); err != nil {
		t.Fatalf("wrong phase tripped: %+v", err)
	}
	if err := injector.TripSplitFault(context.Background(), SplitFaultPoint{Phase: SplitFaultConfirmWriteNode, LocalID: "s1"}); err != nil {
		t.Fatalf("wrong local id tripped: %+v", err)
	}
	err := injector.TripSplitFault(context.Background(), SplitFaultPoint{Phase: SplitFaultConfirmWriteNode, LocalID: "i1"})
	if err == nil || err.Code != "FAULT_INJECTED" {
		t.Fatalf("matching fault = %+v", err)
	}
	injector.Clear()
	if err := injector.TripSplitFault(context.Background(), SplitFaultPoint{Phase: SplitFaultConfirmWriteNode, LocalID: "i1"}); err != nil {
		t.Fatalf("cleared injector tripped: %+v", err)
	}
}
