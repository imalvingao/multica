package collabv1

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func readSplitSample(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "split_v1", name))
	if err != nil {
		t.Fatalf("read split sample %s: %v", name, err)
	}
	return data
}

func TestSplitSamplesAreValid(t *testing.T) {
	// Node sample from the split.v1 contract.
	var node SplitNode
	if err := DecodeStrict(readSplitSample(t, "node.json"), &node); err != nil {
		t.Fatalf("decode node sample: %+v", err)
	}
	if err := node.Validate(); err != nil {
		t.Fatalf("validate node sample: %+v", err)
	}
	if node.LocalID != "s1" || node.ParentLocalID == nil || *node.ParentLocalID != "e1" ||
		node.Kind != SplitKindStory || node.Fields.Type != SplitKindStoryTypeUser ||
		len(node.Fields.SolutionRefs) != 2 || node.Fields.Owner == nil {
		t.Fatalf("node sample = %+v", node)
	}

	// Batch create requests: agent-driven and pure manual.
	for _, tc := range []struct {
		file   string
		manual bool
	}{
		{"batch_create_request.json", false},
		{"batch_create_manual_request.json", true},
	} {
		var req SplitBatchCreateRequest
		if err := DecodeStrict(readSplitSample(t, tc.file), &req); err != nil {
			t.Fatalf("decode %s: %+v", tc.file, err)
		}
		if err := req.Validate(); err != nil {
			t.Fatalf("validate %s: %+v", tc.file, err)
		}
		if len(req.Steps) != 3 || req.IncludeChildren {
			t.Fatalf("%s steps=%v include_children=%v", tc.file, req.Steps, req.IncludeChildren)
		}
		for i, step := range req.Steps {
			if tc.manual && step.AgentID != nil {
				t.Errorf("%s step %d agent_id = %v, want null", tc.file, i, *step.AgentID)
			}
			if !tc.manual && step.AgentID == nil {
				t.Errorf("%s step %d agent_id = null, want set", tc.file, i)
			}
		}
	}

	// Strict agent candidate output sample.
	candidate, err := DecodeSplitCandidateOutput(readSplitSample(t, "candidate_output.json"))
	if err != nil {
		t.Fatalf("decode candidate sample: %+v", err)
	}
	if candidate.Schema != SplitSchemaV1 || candidate.Step != SplitKindStory || len(candidate.Items) != 1 {
		t.Fatalf("candidate sample = %+v", candidate)
	}
	if candidate.Items[0].Parent != "e1" || candidate.Items[0].Fields.Type != SplitKindStoryTypeUser {
		t.Fatalf("candidate item = %+v", candidate.Items[0])
	}
	if err := ValidateSplitCandidateForParents(candidate, []string{"e1"}, SplitMaxNodes); err != nil {
		t.Fatalf("candidate parent/quota validation: %+v", err)
	}

	// Review and committed batch responses.
	var review SplitBatch
	if err := DecodeStrict(readSplitSample(t, "batch_response.json"), &review); err != nil {
		t.Fatalf("decode review batch sample: %+v", err)
	}
	if review.Status != SplitBatchStatusReview || review.Result != nil || len(review.Nodes) != 2 {
		t.Fatalf("review batch sample = %+v", review)
	}
	for _, node := range review.Nodes {
		if err := node.Validate(); err != nil {
			t.Errorf("review batch node %s invalid: %+v", node.LocalID, err)
		}
	}
	if review.Source.Rev != 5 || review.TreeHash == "" || review.Attempts[0].RunID == nil {
		t.Errorf("review batch metadata = %+v", review)
	}
	var committed SplitBatch
	if err := DecodeStrict(readSplitSample(t, "batch_committed_response.json"), &committed); err != nil {
		t.Fatalf("decode committed batch sample: %+v", err)
	}
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 2 {
		t.Fatalf("committed batch sample = %+v", committed)
	}
	for _, item := range committed.Result {
		if !validUUID(item.ID) || item.Code == "" {
			t.Errorf("committed result item = %+v", item)
		}
	}
	if committed.Result[0].ParentID != nil || committed.Result[1].ParentID == nil ||
		*committed.Result[1].ParentID != committed.Result[0].ID {
		t.Errorf("committed parent links = %+v", committed.Result)
	}

	// Trace response.
	var trace SplitTraceResponse
	if err := DecodeStrict(readSplitSample(t, "trace_response.json"), &trace); err != nil {
		t.Fatalf("decode trace sample: %+v", err)
	}
	if len(trace.Nodes) != 4 || len(trace.Edges) != 3 || trace.Progress.Value != "in_progress" ||
		trace.Progress.UpdatedAt != "2026-12-31T09:00:00Z" || trace.Progress.SyncStatus != "success" ||
		trace.NextCursor != "" {
		t.Fatalf("trace sample = %+v", trace)
	}
	nodeKeys := map[string]bool{}
	for _, node := range trace.Nodes {
		if node.Kind == "" || !validUUID(node.ID) || node.Code == "" || node.Title == "" || node.Rev < 1 || node.Status == "" || node.URL == "" {
			t.Errorf("trace node incomplete: %+v", node)
		}
		nodeKeys[node.Kind+"/"+node.ID] = true
	}
	for _, edge := range trace.Edges {
		if !nodeKeys[edge.From] || !nodeKeys[edge.To] || edge.Type == "" || !edge.Primary {
			t.Errorf("trace edge = %+v", edge)
		}
	}
	if _, err := time.Parse(time.RFC3339, trace.Progress.UpdatedAt); err != nil {
		t.Errorf("trace progress updated_at = %q: %v", trace.Progress.UpdatedAt, err)
	}

	// Default template policy response.
	policy, err := DecodeSplitPolicy(readSplitSample(t, "split_policy_default.json"))
	if err != nil {
		t.Fatalf("decode policy sample: %+v", err)
	}
	if policy.Rev != 1 || !reflect.DeepEqual(policy.Config, DefaultSplitPolicyConfig()) {
		t.Fatalf("policy sample = %+v, want default config", policy)
	}
	if policy.Config.Agents.Epic != nil || policy.Config.Agents.Story != nil || policy.Config.Agents.Issue != nil {
		t.Fatalf("default policy agents must be null: %+v", policy.Config.Agents)
	}
	if policy.Config.StoryToEpic["in_progress"] != "active" || policy.Config.StoryToEpic["todo"] != "draft" ||
		policy.Config.EpicToRequirement["draft"] != "pending" || policy.Config.EpicToRequirement["active"] != "in_progress" {
		t.Fatalf("default policy mappings = %+v / %+v", policy.Config.StoryToEpic, policy.Config.EpicToRequirement)
	}

	// Options response.
	var options SplitOptionsResponse
	if err := DecodeStrict(readSplitSample(t, "options_response.json"), &options); err != nil {
		t.Fatalf("decode options sample: %+v", err)
	}
	if !options.Allowed || len(options.Blockers) != 0 || options.SourceRev != 5 || options.PolicyRev != 1 ||
		options.BaselineID == "" || options.SnapshotHash == "" || len(options.Steps) != 3 ||
		options.Steps[0].Kind != SplitKindEpic || options.Steps[0].DefaultAgentID == nil || !options.Steps[0].ManualAllowed {
		t.Fatalf("options sample = %+v", options)
	}
	if options.Prefill["title"] != "Project filtering requirement" || len(options.Existing) != 1 {
		t.Fatalf("options prefill/existing = %+v / %+v", options.Prefill, options.Existing)
	}
}

func TestSplitLimitsMatchContract(t *testing.T) {
	if SplitMaxNodes != 100 || SplitMaxTreeDepth != 4 || SplitMaxPayloadBytes != 1<<20 {
		t.Fatalf("split limits = nodes:%d depth:%d bytes:%d", SplitMaxNodes, SplitMaxTreeDepth, SplitMaxPayloadBytes)
	}
	if SplitLayerTimeout != 120*time.Second {
		t.Fatalf("split layer timeout = %v, want 120s", SplitLayerTimeout)
	}
	if SplitAttemptErrorInvalidOutput != "AGENT_INVALID_OUTPUT" ||
		SplitAttemptErrorTimeout != "AGENT_TIMEOUT" ||
		SplitAttemptErrorFailed != "AGENT_FAILED" {
		t.Fatal("split attempt error codes drifted from contract")
	}
}

func TestDecodeSplitCandidateOutputRejectsInvalid(t *testing.T) {
	valid := string(readSplitSample(t, "candidate_output.json"))
	cases := []struct {
		name  string
		body  string
		field string
	}{
		{"wrong schema", strings.Replace(valid, `"split.v1"`, `"split.v2"`, 1), "schema"},
		{"missing schema", strings.Replace(valid, `"schema": "split.v1",`, ``, 1), "schema"},
		{"unknown step", strings.Replace(valid, `"step": "story"`, `"step": "task"`, 1), "step"},
		{"empty items", `{"schema":"split.v1","step":"story","items":[]}`, "items"},
		{"missing items", `{"schema":"split.v1","step":"story"}`, "items"},
		{"unknown top-level field", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"A"},"local_id":"x"}]}`, "local_id"},
		{"agent supplies owner", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"A","owner":{"type":"user","id":"50000000-0000-4000-8000-000000000001"}}}]}`, "owner"},
		{"agent supplies followers", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"A","followers":[]}}]}`, "followers"},
		{"blank title", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"   "}}]}`, "items[0].fields.title"},
		{"invalid story type", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"A","type":"epic"}}]}`, "items[0].fields.type"},
		{"type on epic", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"A","type":"user_story"}}]}`, "items[0].fields.type"},
		{"blank criterion", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"A","criteria":[""]}}]}`, "items[0].fields.criteria"},
		{"blank parent", `{"schema":"split.v1","step":"story","items":[{"parent":"  ","fields":{"title":"A"}}]}`, "items[0].parent"},
		{"non-object", `[]`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeSplitCandidateOutput([]byte(tc.body))
			if err == nil {
				t.Fatalf("invalid candidate output accepted: %s", tc.body)
			}
			if err.Status != 400 || err.Code != CodeInvalidField {
				t.Fatalf("error = %d/%s, want 400/INVALID_FIELD", err.Status, err.Code)
			}
			if tc.field != "" && err.Field != tc.field {
				t.Errorf("error field = %q, want %q", err.Field, tc.field)
			}
		})
	}

	validOut, err := DecodeSplitCandidateOutput([]byte(valid))
	if err != nil {
		t.Fatalf("valid sample rejected: %+v", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, []string{"e2"}, 10); err == nil || err.Field != "items[0].parent" {
		t.Errorf("unknown parent error = %+v, want items[0].parent", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, []string{}, 10); err == nil || err.Field != "items[0].parent" {
		t.Errorf("empty allowed parents error = %+v, want items[0].parent", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, nil, 10); err == nil || err.Field != "items[0].parent" {
		t.Errorf("nil allowed parents error = %+v, want items[0].parent", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, []string{"e1", "e2"}, 10); err == nil || err.Field != "items" {
		t.Errorf("missing parent coverage error = %+v, want items", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, []string{"e1"}, 0); err == nil || err.Field != "items" {
		t.Errorf("quota exceeded error = %+v, want items", err)
	}
	if err := ValidateSplitCandidateForParents(validOut, []string{"e1"}, 1); err != nil {
		t.Errorf("exact quota rejected: %+v", err)
	}

	// Multiple children are valid for epic/story layers, while the issue layer
	// requires exactly one primary issue for every requested parent.
	twoStories := SplitCandidateOutput{
		Schema: SplitSchemaV1,
		Step:   SplitKindStory,
		Items: []SplitCandidateItem{
			{Parent: "e1", Fields: SplitCandidateFields{Title: "Story A"}},
			{Parent: "e1", Fields: SplitCandidateFields{Title: "Story B"}},
		},
	}
	if err := ValidateSplitCandidateForParents(twoStories, []string{"e1"}, 10); err != nil {
		t.Errorf("multiple stories for one parent rejected: %+v", err)
	}
	issueOut := SplitCandidateOutput{
		Schema: SplitSchemaV1,
		Step:   SplitKindIssue,
		Items: []SplitCandidateItem{
			{Parent: "s1", Fields: SplitCandidateFields{Title: "Main A"}},
			{Parent: "s2", Fields: SplitCandidateFields{Title: "Main B"}},
		},
	}
	if err := ValidateSplitCandidateForParents(issueOut, []string{"s1", "s2"}, 10); err != nil {
		t.Errorf("one primary per parent rejected: %+v", err)
	}
	duplicatePrimary := SplitCandidateOutput{
		Schema: SplitSchemaV1,
		Step:   SplitKindIssue,
		Items: []SplitCandidateItem{
			{Parent: "s1", Fields: SplitCandidateFields{Title: "Main A"}},
			{Parent: "s1", Fields: SplitCandidateFields{Title: "Extra main"}},
		},
	}
	if err := ValidateSplitCandidateForParents(duplicatePrimary, []string{"s1"}, 10); err == nil || err.Field != "items" {
		t.Errorf("duplicate primary issue error = %+v, want items", err)
	}
	if err := ValidateSplitCandidateForParents(duplicatePrimary, []string{"s1", "s2"}, 10); err == nil || err.Field != "items" {
		t.Errorf("duplicate primary with missing parent error = %+v, want items", err)
	}
	missingMain := SplitCandidateOutput{
		Schema: SplitSchemaV1,
		Step:   SplitKindIssue,
		Items:  []SplitCandidateItem{{Parent: "s1", Fields: SplitCandidateFields{Title: "Main A"}}},
	}
	if err := ValidateSplitCandidateForParents(missingMain, []string{"s1", "s2"}, 10); err == nil || err.Field != "items" {
		t.Errorf("missing story primary error = %+v, want items", err)
	}
}

func validSplitNodeForTest(id string, parent *string, kind string) SplitNode {
	return SplitNode{
		LocalID:       id,
		ParentLocalID: parent,
		Kind:          kind,
		Reason:        "reason",
		Fields:        SplitNodeFields{Title: "Title " + id},
	}
}

func TestSplitNodeAndLayerValidation(t *testing.T) {
	node := validSplitNodeForTest("s1", strPtr("e1"), SplitKindStory)
	if err := node.Validate(); err != nil {
		t.Fatalf("valid node rejected: %+v", err)
	}

	bad := []struct {
		name  string
		mut   func(*SplitNode)
		field string
	}{
		{"blank local_id", func(n *SplitNode) { n.LocalID = " " }, "local_id"},
		{"long local_id", func(n *SplitNode) { n.LocalID = strings.Repeat("a", 65) }, "local_id"},
		{"bad kind", func(n *SplitNode) { n.Kind = "task" }, "kind"},
		{"self parent", func(n *SplitNode) { n.ParentLocalID = strPtr("s1") }, "parent_local_id"},
		{"blank parent", func(n *SplitNode) { n.ParentLocalID = strPtr(" ") }, "parent_local_id"},
		{"blank title", func(n *SplitNode) { n.Fields.Title = " " }, "fields.title"},
		{"too long reason", func(n *SplitNode) { n.Reason = strings.Repeat("r", 4001) }, "reason"},
		{"bad owner type", func(n *SplitNode) {
			n.Fields.Owner = &SplitOwner{Type: "team", ID: "50000000-0000-4000-8000-000000000001"}
		}, "fields.owner.type"},
		{"bad owner id", func(n *SplitNode) { n.Fields.Owner = &SplitOwner{Type: SplitOwnerTypeAgent, ID: "agent"} }, "fields.owner.id"},
		{"bad follower", func(n *SplitNode) { n.Fields.Followers = []string{"user"} }, "fields.followers"},
		{"bad solution ref", func(n *SplitNode) { n.Fields.SolutionRefs = []string{"v1"} }, "fields.solution_refs"},
		{"bad story type", func(n *SplitNode) { n.Fields.Type = "bug" }, "fields.type"},
		{"blank criterion", func(n *SplitNode) { n.Fields.Criteria = []string{" "} }, "fields.criteria"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			n := validSplitNodeForTest("s1", strPtr("e1"), SplitKindStory)
			tc.mut(&n)
			err := n.Validate()
			if err == nil || err.Field != tc.field {
				t.Fatalf("Validate() = %+v, want field %q", err, tc.field)
			}
		})
	}
	if n := validSplitNodeForTest("s1", nil, SplitKindEpic); n.Validate() != nil {
		t.Fatalf("root node rejected: %+v", n.Validate())
	}
	epicWithType := validSplitNodeForTest("e1", nil, SplitKindEpic)
	epicWithType.Fields.Type = SplitKindStoryTypeUser
	if err := epicWithType.Validate(); err == nil || err.Field != "fields.type" {
		t.Fatalf("type on epic = %+v, want fields.type", err)
	}

	e1 := validSplitNodeForTest("e1", nil, SplitKindEpic)
	s1 := validSplitNodeForTest("s1", strPtr("e1"), SplitKindStory)
	i1 := validSplitNodeForTest("i1", strPtr("s1"), SplitKindIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{e1, s1, i1}, SplitSourceRequirement, nil); err != nil {
		t.Fatalf("valid requirement tree rejected: %+v", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{e1, s1}, SplitSourceEpic, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("epic root for epic source = %+v, want nodes", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{s1}, SplitSourceRequirement, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("story root for requirement source = %+v, want nodes", err)
	}
	issueRoot := validSplitNodeForTest("i1", nil, SplitKindIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{issueRoot}, SplitSourceStory, nil); err != nil {
		t.Fatalf("issue root rejected for story source: %+v", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{issueRoot}, SplitSourceRequirement, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("requirement direct to issue root = %+v, want nodes", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{s1, issueRoot}, SplitSourceStory, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("story root for story source = %+v, want nodes", err)
	}
	sub := validSplitNodeForTest("sub1", strPtr("i1"), SplitKindSubIssue)
	issueTree := validSplitNodeForTest("i1", nil, SplitKindIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{issueTree, sub}, SplitSourceStory, nil); err != nil {
		t.Fatalf("sub-issue under issue rejected: %+v", err)
	}
	storyWithSub := validSplitNodeForTest("s1", nil, SplitKindStory)
	subUnderStory := validSplitNodeForTest("sub1", strPtr("s1"), SplitKindSubIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{storyWithSub, subUnderStory}, SplitSourceEpic, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("sub_issue directly under story = %+v, want nodes", err)
	}
	rootSub := validSplitNodeForTest("sub1", nil, SplitKindSubIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{rootSub}, SplitSourceStory, nil); err == nil || err.Field != "nodes" {
		t.Fatalf("sub_issue root without existing primary = %+v, want nodes", err)
	}
	existingPrimary := "84000000-0000-4000-8000-000000000001"
	if err := ValidateSplitNodeLayers([]SplitNode{rootSub}, SplitSourceStory, &existingPrimary); err != nil {
		t.Fatalf("sub_issue append root rejected: %+v", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{rootSub}, SplitSourceEpic, &existingPrimary); err == nil || err.Field != "existing_primary_id" {
		t.Fatalf("existing primary on epic source = %+v, want existing_primary_id", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{rootSub}, SplitSourceStory, strPtr("primary")); err == nil || err.Field != "existing_primary_id" {
		t.Fatalf("invalid existing primary = %+v, want existing_primary_id", err)
	}
	if err := ValidateSplitNodeLayers([]SplitNode{issueRoot}, SplitSourceStory, &existingPrimary); err == nil || err.Field != "nodes" {
		t.Fatalf("new primary issue during append mode = %+v, want nodes", err)
	}
	dup := validSplitNodeForTest("e1", nil, SplitKindEpic)
	if err := ValidateSplitNodeLayers([]SplitNode{e1, dup}, SplitSourceRequirement, nil); err == nil {
		t.Fatal("duplicate local_id accepted")
	}
	orphan := validSplitNodeForTest("s1", strPtr("missing"), SplitKindStory)
	if err := ValidateSplitNodeLayers([]SplitNode{orphan}, SplitSourceRequirement, nil); err == nil {
		t.Fatal("orphan parent accepted")
	}
	wrongChild := validSplitNodeForTest("i1", strPtr("e1"), SplitKindIssue)
	if err := ValidateSplitNodeLayers([]SplitNode{e1, wrongChild}, SplitSourceRequirement, nil); err == nil {
		t.Fatal("issue directly under epic accepted")
	}
	emptySource := validSplitNodeForTest("e1", nil, SplitKindEpic)
	if err := ValidateSplitNodeLayers([]SplitNode{emptySource}, "task", nil); err == nil || err.Field != "source.kind" {
		t.Fatalf("unknown source kind = %+v, want source.kind", err)
	}
}

func TestSplitBatchCreateRequestValidation(t *testing.T) {
	agent := "30000000-0000-4000-8000-000000000001"
	storyID := "82000000-0000-4000-8000-000000000001"
	primaryID := "84000000-0000-4000-8000-000000000001"
	req := SplitBatchCreateRequest{
		Source:       SplitSource{Kind: SplitSourceRequirement, ID: "20000000-0000-4000-8000-000000000001", Rev: 1},
		SnapshotHash: "hash",
		Steps:        []SplitStep{{Kind: SplitKindEpic, AgentID: &agent}},
	}
	if err := req.Validate(); err != nil {
		t.Fatalf("valid request rejected: %+v", err)
	}
	full := req
	full.Steps = []SplitStep{{Kind: SplitKindEpic}, {Kind: SplitKindStory}, {Kind: SplitKindIssue}, {Kind: SplitKindSubIssue}}
	full.IncludeChildren = false
	if err := full.Validate(); err == nil || err.Field != "include_children" {
		t.Fatalf("full request without include_children = %+v, want include_children rejection", err)
	}
	full.IncludeChildren = true
	if err := full.Validate(); err != nil {
		t.Fatalf("full consecutive request with include_children rejected: %+v", err)
	}
	appendSub := SplitBatchCreateRequest{
		Source:          SplitSource{Kind: SplitSourceStory, ID: storyID, Rev: 1},
		SnapshotHash:    "hash",
		Steps:           []SplitStep{{Kind: SplitKindSubIssue}},
		ExistingPrimary: &primaryID,
	}
	// Existing primary append is a separate manual path and does not use the
	// ordinary split child-inclusion toggle.
	if err := appendSub.Validate(); err != nil {
		t.Fatalf("existing primary append request rejected: %+v", err)
	}
	normalStory := appendSub
	normalStory.ExistingPrimary = nil
	normalStory.Steps = []SplitStep{{Kind: SplitKindIssue}, {Kind: SplitKindSubIssue}}
	normalStory.IncludeChildren = false
	if err := normalStory.Validate(); err == nil || err.Field != "include_children" {
		t.Fatalf("story issue/sub_issue without include_children = %+v, want include_children rejection", err)
	}
	normalStory.IncludeChildren = true
	if err := normalStory.Validate(); err != nil {
		t.Fatalf("story issue/sub_issue request with include_children rejected: %+v", err)
	}
	mainOnly := req
	mainOnly.Steps = []SplitStep{{Kind: SplitKindEpic}, {Kind: SplitKindStory}, {Kind: SplitKindIssue}}
	if err := mainOnly.Validate(); err != nil {
		t.Fatalf("requirement request ending at primary issue rejected: %+v", err)
	}
	mainOnlyStory := appendSub
	mainOnlyStory.ExistingPrimary = nil
	mainOnlyStory.Steps = []SplitStep{{Kind: SplitKindIssue}}
	if err := mainOnlyStory.Validate(); err != nil {
		t.Fatalf("story request ending at primary issue rejected: %+v", err)
	}
	var omittedChildren SplitBatchCreateRequest
	if err := DecodeStrict([]byte(`{"source":{"kind":"story","id":"`+storyID+`","rev":1},"snapshot_hash":"hash","steps":[{"kind":"issue"},{"kind":"sub_issue"}]}`), &omittedChildren); err != nil {
		t.Fatalf("decode request with omitted include_children: %+v", err)
	}
	if err := omittedChildren.Validate(); err == nil || err.Field != "include_children" {
		t.Fatalf("omitted include_children request = %+v, want include_children rejection", err)
	}
	bad := []struct {
		name  string
		mut   func(*SplitBatchCreateRequest)
		field string
	}{
		{"bad source kind", func(r *SplitBatchCreateRequest) { r.Source.Kind = "story_epic" }, "source.kind"},
		{"bad source id", func(r *SplitBatchCreateRequest) { r.Source.ID = "R" }, "source.id"},
		{"zero source rev", func(r *SplitBatchCreateRequest) { r.Source.Rev = 0 }, "source.rev"},
		{"blank snapshot", func(r *SplitBatchCreateRequest) { r.SnapshotHash = " " }, "snapshot_hash"},
		{"long snapshot", func(r *SplitBatchCreateRequest) { r.SnapshotHash = strings.Repeat("h", 129) }, "snapshot_hash"},
		{"bad step kind", func(r *SplitBatchCreateRequest) { r.Steps = []SplitStep{{Kind: "task"}} }, "steps[0].kind"},
		{"bad agent id", func(r *SplitBatchCreateRequest) { r.Steps = []SplitStep{{Kind: SplitKindEpic, AgentID: strPtr("A")}} }, "steps[0].agent_id"},
		{"requirement skips to issue", func(r *SplitBatchCreateRequest) {
			r.Steps = []SplitStep{{Kind: SplitKindIssue}}
		}, "steps[0].kind"},
		{"requirement skips story", func(r *SplitBatchCreateRequest) {
			r.Steps = []SplitStep{{Kind: SplitKindEpic}, {Kind: SplitKindIssue}}
		}, "steps[1].kind"},
		{"epic skips to issue", func(r *SplitBatchCreateRequest) {
			r.Source.Kind = SplitSourceEpic
			r.Steps = []SplitStep{{Kind: SplitKindIssue}}
		}, "steps[0].kind"},
		{"story normal starts sub_issue", func(r *SplitBatchCreateRequest) {
			r.Source.Kind = SplitSourceStory
			r.Steps = []SplitStep{{Kind: SplitKindSubIssue}}
		}, "steps[0].kind"},
		{"too many steps", func(r *SplitBatchCreateRequest) {
			r.Steps = append([]SplitStep{}, r.Steps...)
			for i := 0; i < SplitMaxTreeDepth; i++ {
				r.Steps = append(r.Steps, SplitStep{Kind: SplitKindStory})
			}
		}, "steps"},
		{"bad existing primary", func(r *SplitBatchCreateRequest) { r.ExistingPrimary = strPtr("story") }, "existing_primary_id"},
		{"existing primary on requirement", func(r *SplitBatchCreateRequest) {
			r.ExistingPrimary = &primaryID
			r.Steps = []SplitStep{{Kind: SplitKindSubIssue}}
		}, "existing_primary_id"},
		{"existing primary without sub_issue step", func(r *SplitBatchCreateRequest) {
			r.Source.Kind = SplitSourceStory
			r.ExistingPrimary = &primaryID
			r.Steps = []SplitStep{{Kind: SplitKindIssue}}
		}, "existing_primary_id"},
		{"existing primary with agent sub_issue", func(r *SplitBatchCreateRequest) {
			r.Source.Kind = SplitSourceStory
			r.ExistingPrimary = &primaryID
			r.Steps = []SplitStep{{Kind: SplitKindSubIssue, AgentID: &agent}}
		}, "steps[0].agent_id"},
	}
	for _, tc := range bad {
		t.Run(tc.name, func(t *testing.T) {
			r := req
			r.Steps = append([]SplitStep{}, req.Steps...)
			tc.mut(&r)
			err := r.Validate()
			if err == nil || err.Field != tc.field {
				t.Fatalf("Validate() = %+v, want field %q", err, tc.field)
			}
		})
	}
}

func TestSplitPolicyConfigValidation(t *testing.T) {
	if err := DefaultSplitPolicyConfig().Validate(); err != nil {
		t.Fatalf("default policy invalid: %+v", err)
	}
	badAgent := DefaultSplitPolicyConfig()
	badAgent.Agents.Epic = strPtr("agent")
	if err := badAgent.Validate(); err == nil || err.Field != "config.agents.epic" {
		t.Fatalf("bad agent = %+v, want config.agents.epic", err)
	}
	missing := DefaultSplitPolicyConfig()
	missing.StoryToEpic = nil
	if err := missing.Validate(); err == nil || err.Field != "config.story_to_epic" {
		t.Fatalf("missing map = %+v, want config.story_to_epic", err)
	}
	badTarget := DefaultSplitPolicyConfig()
	badTarget.EpicToRequirement["draft"] = "Pending"
	if err := badTarget.Validate(); err == nil || err.Field != "config.epic_to_requirement" {
		t.Fatalf("bad target = %+v, want config.epic_to_requirement", err)
	}
	if _, err := DecodeSplitPolicy([]byte(`{"rev":0,"config":{"enabled":true,"agents":{},"story_to_epic":{},"epic_to_requirement":{}}}`)); err == nil || err.Field != "rev" {
		t.Fatalf("zero policy rev = %+v, want rev", err)
	}
	if _, err := DecodeSplitPolicy([]byte(`{"rev":1,"config":{"enabled":true,"agents":{},"story_to_epic":{},"epic_to_requirement":{}},"extra":true}`)); err == nil || err.Field != "extra" {
		t.Fatalf("unknown policy field = %+v, want extra", err)
	}
}

func TestDefaultSplitPolicyConfigIsFreshCopy(t *testing.T) {
	first := DefaultSplitPolicyConfig()
	first.StoryToEpic["custom"] = "done"
	second := DefaultSplitPolicyConfig()
	if _, ok := second.StoryToEpic["custom"]; ok {
		t.Fatal("DefaultSplitPolicyConfig returned shared map state")
	}
}

// TestSplitOptionsAvailabilitySamples validates the additive split.v1
// availability fields while keeping the frozen options_response.json sample
// untouched. agent_available is always emitted as a JSON boolean; only
// agent_unavailable_reason may be omitted when the layer is available.
func TestSplitOptionsAvailabilitySamples(t *testing.T) {
	// The frozen sample remains decodable without the additive fields.
	var frozen SplitOptionsResponse
	if err := DecodeStrict(readSplitSample(t, "options_response.json"), &frozen); err != nil {
		t.Fatalf("decode frozen options sample: %+v", err)
	}
	if len(frozen.Steps) != 3 {
		t.Fatalf("frozen options steps = %+v", frozen.Steps)
	}

	samples := []struct {
		file        string
		available   bool
		reason      string
		hasDefaults bool
	}{
		{"options_response_agent_available.json", true, "", true},
		{"options_response_agent_disabled.json", false, "NO_ELIGIBLE_AGENT", false},
	}
	for _, tc := range samples {
		t.Run(tc.file, func(t *testing.T) {
			raw := readSplitSample(t, tc.file)
			var options SplitOptionsResponse
			if err := DecodeStrict(raw, &options); err != nil {
				t.Fatalf("decode %s: %+v", tc.file, err)
			}
			if !options.Allowed || len(options.Steps) != 3 {
				t.Fatalf("%s allowed=%v steps=%+v", tc.file, options.Allowed, options.Steps)
			}
			for _, step := range options.Steps {
				if step.AgentAvailable != tc.available {
					t.Fatalf("%s step %s agent_available=%v, want %v", tc.file, step.Kind, step.AgentAvailable, tc.available)
				}
				if step.AgentUnavailableReason != tc.reason {
					t.Fatalf("%s step %s reason=%q, want %q", tc.file, step.Kind, step.AgentUnavailableReason, tc.reason)
				}
				if tc.hasDefaults != (step.DefaultAgentID != nil) {
					t.Fatalf("%s step %s default_agent_id=%v, want defaults=%v", tc.file, step.Kind, step.DefaultAgentID, tc.hasDefaults)
				}
				if !step.ManualAllowed {
					t.Fatalf("%s step %s must keep manual fallback", tc.file, step.Kind)
				}
			}
			// Verify the wire shape: agent_available is always present, and the
			// reason is emitted only for unavailable layers.
			var wire struct {
				Steps []map[string]json.RawMessage `json:"steps"`
			}
			if err := json.Unmarshal(raw, &wire); err != nil {
				t.Fatalf("decode %s wire: %v", tc.file, err)
			}
			for _, step := range wire.Steps {
				available, ok := step["agent_available"]
				if !ok {
					t.Fatalf("%s step missing agent_available: %+v", tc.file, step)
				}
				var got bool
				if err := json.Unmarshal(available, &got); err != nil || got != tc.available {
					t.Fatalf("%s agent_available raw=%s err=%v, want %v", tc.file, available, err, tc.available)
				}
				_, hasReason := step["agent_unavailable_reason"]
				if hasReason != (tc.reason != "") {
					t.Fatalf("%s reason presence=%v, want %v: %+v", tc.file, hasReason, tc.reason != "", step)
				}
			}
		})
	}

	// Marshaling a disabled step always emits agent_available:false even when
	// the zero value is used, while the empty reason stays omitted.
	encoded, err := json.Marshal(SplitOptionsResponse{
		Blockers: []SplitBlocker{},
		Steps:    []SplitOptionStep{{Kind: SplitKindEpic}},
		Prefill:  map[string]any{},
		Existing: []SplitExisting{},
	})
	if err != nil {
		t.Fatalf("marshal options response: %v", err)
	}
	var wire struct {
		Steps []map[string]json.RawMessage `json:"steps"`
	}
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatalf("decode marshaled options: %v", err)
	}
	if len(wire.Steps) != 1 {
		t.Fatalf("marshaled steps = %+v", wire.Steps)
	}
	if got, ok := wire.Steps[0]["agent_available"]; !ok || string(got) != "false" {
		t.Fatalf("agent_available = %s (present=%v), want false", got, ok)
	}
	if _, ok := wire.Steps[0]["agent_unavailable_reason"]; ok {
		t.Fatalf("empty agent_unavailable_reason must be omitted: %+v", wire.Steps[0])
	}
}
