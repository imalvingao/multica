package splitllm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func baseEpicLayer() LayerInput {
	return LayerInput{
		Schema:  "split.v1",
		BatchID: "batch-uuid-11111111-1111-4111-8111-111111111111",
		Step:    "epic",
		Source: LayerSource{
			Kind:        "requirement",
			Title:       "Requirement title",
			Description: "Requirement description",
			Criteria:    []string{"criterion one", "criterion two"},
		},
		Parents: []LayerParent{
			{Key: "$source", Kind: "requirement", Title: "Requirement title", Description: "Requirement description", Criteria: []string{"criterion one"}},
		},
		Constraints: LayerConstraints{
			OutputSchema:    "split.v1",
			MaxNodes:        100,
			MaxDepth:        4,
			IncludeChildren: true,
			TemplateRev:     7,
		},
		RemainingQuota: 10,
	}
}

func baseStoryLayer() LayerInput {
	return LayerInput{
		Schema: "split.v1",
		Step:   "story",
		Source: LayerSource{
			Kind:        "requirement",
			Title:       "Requirement title",
			Description: "Requirement description",
			Criteria:    []string{"criterion one"},
		},
		Parents: []LayerParent{
			{Key: "e1", Kind: "epic", Title: "Epic one", Description: "Epic description", Criteria: []string{"epic criterion"}},
		},
		Constraints: LayerConstraints{
			OutputSchema:    "split.v1",
			MaxNodes:        100,
			MaxDepth:        4,
			IncludeChildren: true,
			TemplateRev:     3,
		},
		RemainingQuota: 8,
	}
}

func baseIssueLayer() LayerInput {
	return LayerInput{
		Schema: "split.v1",
		Step:   "issue",
		Source: LayerSource{
			Kind:        "requirement",
			Title:       "Requirement title",
			Description: "Requirement description",
			Criteria:    []string{"criterion one"},
		},
		Parents: []LayerParent{
			{Key: "s1", Kind: "story", Title: "Story one", Type: "user_story", Priority: "high"},
			{Key: "s2", Kind: "story", Title: "Story two", Type: "enabler_story", Priority: "low"},
		},
		Constraints: LayerConstraints{
			OutputSchema:    "split.v1",
			MaxNodes:        100,
			MaxDepth:        4,
			IncludeChildren: true,
			TemplateRev:     2,
		},
		RemainingQuota: 6,
	}
}

func TestBuildPromptPayloadEmitsOnlyAllowedFields(t *testing.T) {
	for _, tc := range []struct {
		step  string
		input LayerInput
	}{
		{"epic", baseEpicLayer()},
		{"story", baseStoryLayer()},
		{"issue", baseIssueLayer()},
	} {
		t.Run(tc.step, func(t *testing.T) {
			prepared, err := BuildPromptPayload(tc.input, 1<<20)
			if err != nil {
				t.Fatalf("BuildPromptPayload: %v", err)
			}
			var payload map[string]any
			if err := json.Unmarshal(prepared.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			assertExactKeys(t, payload, "schema", "step", "source", "parents", "constraints", "remaining_quota")
			source, ok := payload["source"].(map[string]any)
			if !ok {
				t.Fatalf("source = %T", payload["source"])
			}
			allowedSource := []string{"kind", "title", "description", "criteria"}
			for key := range source {
				if !containsString(allowedSource, key) {
					t.Fatalf("unexpected source field %q", key)
				}
			}
			constraints, ok := payload["constraints"].(map[string]any)
			if !ok {
				t.Fatalf("constraints = %T", payload["constraints"])
			}
			allowedConstraints := []string{"output_schema", "max_nodes", "max_depth", "include_children", "template_rev"}
			for key := range constraints {
				if !containsString(allowedConstraints, key) {
					t.Fatalf("unexpected constraints field %q", key)
				}
			}
			parents, ok := payload["parents"].([]any)
			if !ok || len(parents) != len(tc.input.Parents) {
				t.Fatalf("parents = %v", payload["parents"])
			}
			allowedParent := []string{"key", "kind", "title", "description", "criteria", "type", "priority"}
			for _, raw := range parents {
				parent, ok := raw.(map[string]any)
				if !ok {
					t.Fatalf("parent = %T", raw)
				}
				for key := range parent {
					if !containsString(allowedParent, key) {
						t.Fatalf("unexpected parent field %q", key)
					}
				}
			}
			if _, leaked := payload["batch_id"]; leaked {
				t.Fatalf("batch_id must not be serialized")
			}
			if _, leaked := constraints["existing_primary_id"]; leaked {
				t.Fatalf("existing_primary_id must not be serialized")
			}
			if prepared.Step != tc.input.Step || prepared.RemainingQuota != tc.input.RemainingQuota || prepared.MaxNodes != tc.input.Constraints.MaxNodes {
				t.Fatalf("prepared metadata = %+v", prepared)
			}
			// Deterministic serialization.
			again, err := BuildPromptPayload(tc.input, 1<<20)
			if err != nil {
				t.Fatalf("second BuildPromptPayload: %v", err)
			}
			if string(again.Payload) != string(prepared.Payload) {
				t.Fatalf("payload is not deterministic")
			}
		})
	}
}

func TestBuildPromptPayloadDirectSourceStarts(t *testing.T) {
	starts := []struct {
		name  string
		layer LayerInput
	}{
		{"requirement to epic", baseEpicLayer()},
		{"epic to story", func() LayerInput {
			layer := baseStoryLayer()
			layer.Source = LayerSource{Kind: "epic", Title: "Epic source", Description: "Epic source description", Criteria: []string{"epic criterion"}}
			layer.Parents = []LayerParent{{Key: "$source", Kind: "epic", Title: "Epic one", Description: "Epic description", Criteria: []string{"epic criterion"}}}
			return layer
		}()},
		{"story to issue", func() LayerInput {
			layer := baseIssueLayer()
			layer.Source = LayerSource{Kind: "story", Title: "Story source", Description: "Story source description", Criteria: []string{"story criterion"}}
			layer.Parents = []LayerParent{{Key: "$source", Kind: "story", Title: "Story one", Type: "user_story", Priority: "high"}}
			return layer
		}()},
	}
	for _, tc := range starts {
		t.Run(tc.name, func(t *testing.T) {
			prepared, err := BuildPromptPayload(tc.layer, 1<<20)
			if err != nil {
				t.Fatalf("BuildPromptPayload: %v", err)
			}
			if prepared.Step != tc.layer.Step || len(prepared.Parents) != 1 || prepared.Parents[0] != "$source" {
				t.Fatalf("prepared = %+v, want single $source parent", prepared)
			}
			var payload outboundPayload
			if err := json.Unmarshal(prepared.Payload, &payload); err != nil {
				t.Fatalf("unmarshal payload: %v", err)
			}
			if len(payload.Parents) != 1 || payload.Parents[0].Key != "$source" || payload.Parents[0].Kind != tc.layer.Source.Kind {
				t.Fatalf("payload parents = %+v, want $source kind %q", payload.Parents, tc.layer.Source.Kind)
			}
		})
	}
}

func TestBuildPromptPayloadExcludesBatchIDAndExistingPrimary(t *testing.T) {
	input := baseEpicLayer()
	input.BatchID = "11111111-1111-4111-8111-111111111111"
	prepared, err := BuildPromptPayload(input, 1<<20)
	if err != nil {
		t.Fatalf("BuildPromptPayload: %v", err)
	}
	if strings.Contains(string(prepared.Payload), input.BatchID) {
		t.Fatalf("payload leaked batch id: %s", prepared.Payload)
	}
	input.Constraints.ExistingPrimaryID = "22222222-2222-4222-8222-222222222222"
	if _, err := BuildPromptPayload(input, 1<<20); !errors.Is(err, ErrPromptRejected) {
		t.Fatalf("existing_primary_id error = %v, want ErrPromptRejected", err)
	}
}

func TestBuildPromptPayloadValidationMatrix(t *testing.T) {
	cases := []struct {
		name   string
		base   func() LayerInput
		mutate func(*LayerInput)
		want   error
	}{
		{"zero input limit", baseEpicLayer, func(*LayerInput) {}, ErrPromptRejected},
		{"schema", baseEpicLayer, func(i *LayerInput) { i.Schema = "split.v2" }, ErrPromptRejected},
		{"step invalid", baseEpicLayer, func(i *LayerInput) { i.Step = "sub_issue" }, ErrPromptRejected},
		{"step requirement", baseEpicLayer, func(i *LayerInput) { i.Step = "requirement" }, ErrPromptRejected},
		{"source kind invalid", baseEpicLayer, func(i *LayerInput) { i.Source.Kind = "issue" }, ErrPromptRejected},
		{"output schema", baseEpicLayer, func(i *LayerInput) { i.Constraints.OutputSchema = "split.v2" }, ErrPromptRejected},
		{"max nodes zero", baseEpicLayer, func(i *LayerInput) { i.Constraints.MaxNodes = 0 }, ErrPromptRejected},
		{"max nodes over 100", baseEpicLayer, func(i *LayerInput) { i.Constraints.MaxNodes = 101 }, ErrPromptRejected},
		{"max depth zero", baseEpicLayer, func(i *LayerInput) { i.Constraints.MaxDepth = 0 }, ErrPromptRejected},
		{"max depth over 4", baseEpicLayer, func(i *LayerInput) { i.Constraints.MaxDepth = 5 }, ErrPromptRejected},
		{"negative template rev", baseEpicLayer, func(i *LayerInput) { i.Constraints.TemplateRev = -1 }, ErrPromptRejected},
		{"existing primary", baseEpicLayer, func(i *LayerInput) { i.Constraints.ExistingPrimaryID = "abc" }, ErrPromptRejected},
		{"quota zero", baseEpicLayer, func(i *LayerInput) { i.RemainingQuota = 0 }, ErrPromptRejected},
		{"quota over nodes", baseEpicLayer, func(i *LayerInput) { i.RemainingQuota = 101 }, ErrPromptRejected},
		{"no parents", baseEpicLayer, func(i *LayerInput) { i.Parents = nil }, ErrPromptRejected},
		{"too many parents", baseEpicLayer, func(i *LayerInput) {
			parents := make([]LayerParent, 0, 101)
			for n := 0; n < 101; n++ {
				parents = append(parents, LayerParent{Key: "e" + itoaTest(n+1), Kind: "story", Title: "t"})
			}
			i.Step = "issue"
			i.Parents = parents
		}, ErrPromptRejected},
		{"invalid parent key uppercase", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "E1" }, ErrPromptRejected},
		{"invalid parent key dash start", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "-e1" }, ErrPromptRejected},
		{"invalid parent key dots", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "e.1" }, ErrPromptRejected},
		{"invalid parent key too long", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "e" + strings.Repeat("a", 64) }, ErrPromptRejected},
		{"invalid parent key synthetic UUID", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "abcdef01-2345-4678-9123-456789abcdef" }, ErrPromptRejected},
		{"invalid parent key wrong kind prefix", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "s1" }, ErrPromptRejected},
		{"invalid parent key zero suffix", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "e0" }, ErrPromptRejected},
		{"duplicate parent key", baseIssueLayer, func(i *LayerInput) { i.Parents[1].Key = "s1" }, ErrPromptRejected},
		{"source parent combined", baseEpicLayer, func(i *LayerInput) {
			i.Parents = append(i.Parents, LayerParent{Key: "e1", Kind: "requirement", Title: "x"})
		}, ErrPromptRejected},
		{"source parent mixed with temp key", baseStoryLayer, func(i *LayerInput) {
			i.Source.Kind = "epic"
			i.Parents = []LayerParent{
				{Key: "$source", Kind: "epic", Title: "Epic source"},
				{Key: "e1", Kind: "epic", Title: "Epic one"},
			}
		}, ErrPromptRejected},
		{"source key wrong non-adjacent level", baseStoryLayer, func(i *LayerInput) {
			i.Source.Kind = "requirement"
			i.Parents = []LayerParent{{Key: "$source", Kind: "requirement", Title: "Requirement source"}}
		}, ErrPromptRejected},
		{"source key kind mismatch with source", baseStoryLayer, func(i *LayerInput) {
			i.Source.Kind = "requirement"
			i.Parents = []LayerParent{{Key: "$source", Kind: "epic", Title: "Epic source"}}
		}, ErrPromptRejected},
		{"arbitrary parent key", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Key = "parent-alpha" }, ErrPromptRejected},
		{"source parent kind mismatch", baseEpicLayer, func(i *LayerInput) { i.Parents[0].Kind = "epic" }, ErrPromptRejected},
		{"parent kind empty", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Kind = "" }, ErrPromptRejected},
		{"parent kind same step", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Kind = "story" }, ErrPromptRejected},
		{"parent kind skips layer", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Kind = "requirement" }, ErrPromptRejected},
		{"first layer missing source key", baseEpicLayer, func(i *LayerInput) { i.Parents[0].Key = "r1" }, ErrPromptRejected},
		{"deep layer with source key and wrong source kind", baseStoryLayer, func(i *LayerInput) {
			i.Parents[0] = LayerParent{Key: "$source", Kind: "epic", Title: "Epic one"}
		}, ErrPromptRejected},
		{"source title blank", baseEpicLayer, func(i *LayerInput) { i.Source.Title = "   " }, ErrPromptRejected},
		{"source title too long", baseEpicLayer, func(i *LayerInput) { i.Source.Title = strings.Repeat("z", 4001) }, ErrPromptRejected},
		{"source description too long", baseEpicLayer, func(i *LayerInput) { i.Source.Description = strings.Repeat("z", 20001) }, ErrPromptRejected},
		{"source description invalid utf8", baseEpicLayer, func(i *LayerInput) { i.Source.Description = string([]byte{0xff, 0xfe}) }, ErrDesensitizationFailed},
		{"source title control char", baseEpicLayer, func(i *LayerInput) { i.Source.Title = "bad\x00title" }, ErrDesensitizationFailed},
		{"source title newline control", baseEpicLayer, func(i *LayerInput) { i.Source.Title = "bad\x07title" }, ErrDesensitizationFailed},
		{"source description control char", baseEpicLayer, func(i *LayerInput) { i.Source.Description = "bad\x1bdesc" }, ErrDesensitizationFailed},
		{"source criteria invalid utf8", baseEpicLayer, func(i *LayerInput) { i.Source.Criteria = []string{string([]byte{0xff})} }, ErrDesensitizationFailed},
		{"parent title blank", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Title = "" }, ErrPromptRejected},
		{"parent description too long", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Description = strings.Repeat("z", 20001) }, ErrPromptRejected},
		{"parent description control char", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Description = "x\x00y" }, ErrDesensitizationFailed},
		{"parent criteria invalid utf8", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Criteria = []string{string([]byte{0xff})} }, ErrDesensitizationFailed},
		{"story parent type invalid", baseIssueLayer, func(i *LayerInput) { i.Parents[0].Type = "bug" }, ErrPromptRejected},
		{"epic parent type set", baseStoryLayer, func(i *LayerInput) { i.Parents[0].Type = "user_story" }, ErrPromptRejected},
		{"parent priority invalid", baseIssueLayer, func(i *LayerInput) { i.Parents[0].Priority = "critical" }, ErrPromptRejected},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			limit := int64(1 << 20)
			if tc.name == "zero input limit" {
				limit = 0
			}
			input := tc.base()
			tc.mutate(&input)
			_, err := BuildPromptPayload(input, limit)
			if err == nil {
				t.Fatalf("expected error")
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestBuildPromptPayloadSizeLimit(t *testing.T) {
	input := baseEpicLayer()
	prepared, err := BuildPromptPayload(input, 1<<20)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := BuildPromptPayload(input, int64(len(prepared.Payload)-1)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("error = %v, want ErrInputTooLarge", err)
	}
	if _, err := BuildPromptPayload(input, int64(len(prepared.Payload))); err != nil {
		t.Fatalf("exact limit rejected: %v", err)
	}
}

func TestBuildPromptPayloadDesensitizesAndFailsClosed(t *testing.T) {
	replacements := []struct {
		name     string
		text     string
		forbids  []string
		expected string
	}{
		{"markdown link", "see [spec](https://internal.example/doc)", []string{"https://", "internal.example", "spec]("}, "[redacted-link]"},
		{"bare url", "fetch https://93.184.216.34/latest now", []string{"93.184.216.34", "https://"}, "[redacted-link]"},
		{"mention scheme", "ask [secret](mention://doc/abc)", []string{"mention://", "abc"}, "[redacted-link]"},
		{"www link", "open www.internal.example/path", []string{"www.internal.example"}, "[redacted-link]"},
		{"email", "contact owner@internal.example", []string{"owner@internal.example"}, "[redacted-email]"},
		{"uuid", "ref 11111111-1111-4111-8111-111111111111", []string{"11111111-1111-4111-8111-111111111111"}, "[redacted-id]"},
		{"long hex", "token 0123456789abcdef0123", []string{"0123456789abcdef0123"}, "[redacted-id]"},
		{"ipv4", "host 10.20.30.40", []string{"10.20.30.40"}, "[redacted-host]"},
		{"mention handle", "ping @alice-dev please", []string{"@alice-dev"}, "[redacted-mention]"},
		{"sk secret", "key sk-synthetic1234567890", []string{"sk-synthetic1234567890"}, "[redacted-secret]"},
		{"github token", "token ghp_synthetic1234567890abcd", []string{"ghp_synthetic1234567890abcd"}, "[redacted-secret]"},
		{"aws key", "AKIA1234567890ABCDEF", []string{"AKIA1234567890ABCDEF"}, "[redacted-secret]"},
		{"jwt", "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.signature123456", []string{"eyJhbGciOiJIUzI1NiJ9"}, "[redacted-secret]"},
		{"bearer", "Authorization: Bearer synthetictoken123", []string{"synthetictoken123"}, "[redacted-secret]"},
		{"key value secret", "api_key=synthetic-secret-value", []string{"synthetic-secret-value"}, "[redacted-secret]"},
		{"attachment marker", "attachment_id=att-synthetic-1", []string{"att-synthetic-1"}, "[redacted-attachment]"},
		{"private key block", "-----BEGIN PRIVATE KEY-----\nMIIEow\n-----END PRIVATE KEY-----", []string{"BEGIN PRIVATE KEY", "MIIEow"}, "[redacted-secret]"},
	}
	for _, tc := range replacements {
		t.Run(tc.name, func(t *testing.T) {
			input := baseEpicLayer()
			input.Source.Title = "Requirement " + tc.text
			input.Source.Description = "Description " + tc.text
			input.Source.Criteria = []string{"Criterion " + tc.text}
			input.Parents[0].Title = "Parent " + tc.text
			input.Parents[0].Description = "Description " + tc.text
			input.Parents[0].Criteria = []string{"Criterion " + tc.text}
			prepared, err := BuildPromptPayload(input, 1<<20)
			if err != nil {
				t.Fatalf("BuildPromptPayload: %v", err)
			}
			body := string(prepared.Payload)
			for _, forbidden := range tc.forbids {
				if strings.Contains(strings.ToLower(body), strings.ToLower(forbidden)) {
					t.Fatalf("payload leaked %q: %s", forbidden, body)
				}
			}
			if !strings.Contains(body, tc.expected) {
				t.Fatalf("payload missing placeholder %q: %s", tc.expected, body)
			}
		})
	}
}

func TestBuildPromptPayloadCriteriaBounds(t *testing.T) {
	boundaryCriteria := func(n, size int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = strings.Repeat("z", size)
		}
		return out
	}
	for _, scope := range []string{"source", "parent"} {
		t.Run(scope+"/count boundary", func(t *testing.T) {
			input := baseStoryLayer()
			if scope == "source" {
				input.Source.Criteria = boundaryCriteria(MaxPromptCriteriaItems, 4)
			} else {
				input.Parents[0].Criteria = boundaryCriteria(MaxPromptCriteriaItems, 4)
			}
			if _, err := BuildPromptPayload(input, 1<<20); err != nil {
				t.Fatalf("boundary criteria rejected: %v", err)
			}
		})
		t.Run(scope+"/count over by one", func(t *testing.T) {
			input := baseStoryLayer()
			criteria := boundaryCriteria(MaxPromptCriteriaItems+1, 4)
			if scope == "source" {
				input.Source.Criteria = criteria
			} else {
				input.Parents[0].Criteria = criteria
			}
			if _, err := BuildPromptPayload(input, 1<<20); !errors.Is(err, ErrPromptRejected) {
				t.Fatalf("over-limit criteria error = %v, want ErrPromptRejected", err)
			}
		})
		t.Run(scope+"/size boundary", func(t *testing.T) {
			input := baseStoryLayer()
			criteria := []string{strings.Repeat("z", MaxPromptCriterionBytes)}
			if scope == "source" {
				input.Source.Criteria = criteria
			} else {
				input.Parents[0].Criteria = criteria
			}
			if _, err := BuildPromptPayload(input, 1<<20); err != nil {
				t.Fatalf("boundary criterion rejected: %v", err)
			}
		})
		t.Run(scope+"/size over by one byte", func(t *testing.T) {
			input := baseStoryLayer()
			criteria := []string{strings.Repeat("z", MaxPromptCriterionBytes+1)}
			if scope == "source" {
				input.Source.Criteria = criteria
			} else {
				input.Parents[0].Criteria = criteria
			}
			if _, err := BuildPromptPayload(input, 1<<20); !errors.Is(err, ErrPromptRejected) {
				t.Fatalf("oversize criterion error = %v, want ErrPromptRejected", err)
			}
		})
	}
	// All-blank criteria are omitted.
	blank := baseEpicLayer()
	blank.Source.Criteria = []string{" ", "\t"}
	blank.Parents[0].Criteria = nil
	prepared, err := BuildPromptPayload(blank, 1<<20)
	if err != nil {
		t.Fatalf("blank criteria: %v", err)
	}
	if strings.Contains(string(prepared.Payload), `"criteria"`) {
		t.Fatalf("blank criteria serialized: %s", prepared.Payload)
	}
}

func TestBuildPromptPayloadPreservesChineseText(t *testing.T) {
	input := baseEpicLayer()
	input.Source.Title = "支持外部模型拆解需求"
	input.Source.Description = "保留中文正文与验收标准，避免与敏感标识混淆。"
	input.Source.Criteria = []string{"能够生成史诗与故事"}
	prepared, err := BuildPromptPayload(input, 1<<20)
	if err != nil {
		t.Fatalf("BuildPromptPayload: %v", err)
	}
	if !strings.Contains(string(prepared.Payload), "支持外部模型拆解需求") {
		t.Fatalf("Chinese title not preserved: %s", prepared.Payload)
	}
	if !strings.Contains(string(prepared.Payload), "能够生成史诗与故事") {
		t.Fatalf("Chinese criterion not preserved: %s", prepared.Payload)
	}
}

func TestDecodeLayerInputStrict(t *testing.T) {
	valid, err := json.Marshal(baseEpicLayer())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	decoded, err := DecodeLayerInput(valid)
	if err != nil {
		t.Fatalf("DecodeLayerInput: %v", err)
	}
	if decoded.Step != "epic" || decoded.RemainingQuota != 10 || len(decoded.Parents) != 1 {
		t.Fatalf("decoded = %+v", decoded)
	}
	// batch_id and existing_primary_id are accepted on the wire input.
	withFields := strings.Replace(string(valid), `"constraints":{`, `"constraints":{"existing_primary_id":"",`, 1)
	if _, err := DecodeLayerInput([]byte(withFields)); err != nil {
		t.Fatalf("empty existing_primary_id rejected: %v", err)
	}
	cases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"not object", `[]`},
		{"truncated", `{"schema":"split.v1"`},
		{"duplicate root key", `{"schema":"split.v1","schema":"split.v1"}`},
		{"duplicate nested key", `{"schema":"split.v1","source":{"kind":"requirement","kind":"requirement"},"parents":[{"key":"$source","kind":"requirement","title":"t","title":"t2"}],"constraints":{},"step":"epic","remaining_quota":1}`},
		{"unknown root field", strings.Replace(string(valid), `"schema":"split.v1"`, `"schema":"split.v1","trusted":{}`, 1)},
		{"unknown source field", strings.Replace(string(valid), `"kind":"requirement"`, `"kind":"requirement","id":"11111111-1111-4111-8111-111111111111"`, 1)},
		{"unknown parent field", strings.Replace(string(valid), `"key":"$source"`, `"key":"$source","id":"x"`, 1)},
		{"unknown constraints field", strings.Replace(string(valid), `"output_schema":"split.v1"`, `"output_schema":"split.v1","tools":[]`, 1)},
		{"trailing object", string(valid) + `{}`},
		{"trailing garbage", string(valid) + `x`},
		{"markdown fence", "```json\n" + string(valid) + "\n```"},
		{"invalid utf8", `{"schema":"` + string([]byte{0xff}) + `"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeLayerInput([]byte(tc.raw)); err == nil {
				t.Fatalf("input accepted, want rejection")
			}
		})
	}
	oversize := `{"schema":"split.v1","pad":"` + strings.Repeat("a", MaxLayerInputBytes) + `"}`
	if _, err := DecodeLayerInput([]byte(oversize)); !errors.Is(err, ErrInputTooLarge) {
		t.Fatalf("oversize error = %v, want ErrInputTooLarge", err)
	}
}

func assertExactKeys(t *testing.T, m map[string]any, want ...string) {
	t.Helper()
	if len(m) != len(want) {
		t.Fatalf("keys = %v, want exactly %v", mapKeys(m), want)
	}
	for _, key := range want {
		if _, ok := m[key]; !ok {
			t.Fatalf("missing key %q in %v", key, mapKeys(m))
		}
	}
}

func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	return out
}

func itoaTest(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
