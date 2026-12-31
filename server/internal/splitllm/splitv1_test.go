package splitllm

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func epicPrompt() PreparedPrompt {
	return PreparedPrompt{Step: "epic", Parents: []string{"$source"}, RemainingQuota: 5, MaxNodes: 100, Payload: []byte(`{}`)}
}

func storyPrompt() PreparedPrompt {
	return PreparedPrompt{Step: "story", Parents: []string{"e1", "e2"}, RemainingQuota: 5, MaxNodes: 100, Payload: []byte(`{}`)}
}

func issuePrompt() PreparedPrompt {
	return PreparedPrompt{Step: "issue", Parents: []string{"s1"}, RemainingQuota: 5, MaxNodes: 100, Payload: []byte(`{}`)}
}

const validEpicOutput = `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","description":"Desc","criteria":["C1"],"priority":"high"},"reason":"independent"}]}`

func TestDecodeAndValidateCandidateOutputValid(t *testing.T) {
	out, canonical, err := DecodeAndValidateCandidateOutput([]byte("  "+validEpicOutput+"\n"), epicPrompt())
	if err != nil {
		t.Fatalf("valid output rejected: %v", err)
	}
	if out.Schema != "split.v1" || out.Step != "epic" || len(out.Items) != 1 || out.Items[0].Parent != "$source" {
		t.Fatalf("decoded = %+v", out)
	}
	if out.Items[0].Fields.Title != "Epic A" || out.Items[0].Fields.Priority != "high" {
		t.Fatalf("fields = %+v", out.Items[0].Fields)
	}
	if string(canonical) != validEpicOutput {
		t.Fatalf("canonical = %s, want %s", canonical, validEpicOutput)
	}

	story := `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Story A","type":"user_story"}},{"parent":"e1","fields":{"title":"Story B","type":"enabler_story","priority":"low"}},{"parent":"e2","fields":{"title":"Story C"}}]}`
	out, _, err = DecodeAndValidateCandidateOutput([]byte(story), storyPrompt())
	if err != nil {
		t.Fatalf("valid multi-item story output rejected: %v", err)
	}
	if len(out.Items) != 3 || out.Items[0].Fields.Type != "user_story" {
		t.Fatalf("decoded story = %+v", out)
	}

	issue := `{"schema":"split.v1","step":"issue","items":[{"parent":"s1","fields":{"title":"Issue A","priority":"urgent","criteria":["done"]},"reason":"primary"}]}`
	if _, _, err := DecodeAndValidateCandidateOutput([]byte(issue), issuePrompt()); err != nil {
		t.Fatalf("valid issue output rejected: %v", err)
	}

	// Non-story steps must not carry the story type.
	epicWithType := `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","type":"user_story"}}]}`
	if _, _, err := DecodeAndValidateCandidateOutput([]byte(epicWithType), epicPrompt()); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("epic with type error = %v, want ErrInvalidOutput", err)
	}
}

func TestDecodeAndValidateCandidateOutputStrictDecodeMatrix(t *testing.T) {
	cases := []struct {
		name    string
		content string
		prompt  PreparedPrompt
	}{
		{"empty", "", epicPrompt()},
		{"whitespace", "  \n\t ", epicPrompt()},
		{"markdown fence", "```json\n" + validEpicOutput + "\n```", epicPrompt()},
		{"prose prefix", "Here is the output: " + validEpicOutput, epicPrompt()},
		{"prose suffix", validEpicOutput + " Hope this helps.", epicPrompt()},
		{"array root", `[{"schema":"split.v1","step":"epic","items":[]}]`, epicPrompt()},
		{"string root", `"ok"`, epicPrompt()},
		{"null root", `null`, epicPrompt()},
		{"truncated", `{"schema":"split.v1","step":"epic","items":[`, epicPrompt()},
		{"trailing object", validEpicOutput + `{}`, epicPrompt()},
		{"trailing comma content", validEpicOutput + `,`, epicPrompt()},
		{"duplicate root key", `{"schema":"split.v1","schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"duplicate step key", `{"schema":"split.v1","step":"epic","step":"story","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"duplicate item key", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"duplicate fields key", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","title":"Epic B"}}]}`, epicPrompt()},
		{"unknown root field confirm", `{"schema":"split.v1","step":"epic","confirm":true,"items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown root field dispatch", `{"schema":"split.v1","step":"epic","dispatch":{"agent":"x"},"items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown root field batch_id", `{"schema":"split.v1","batch_id":"x","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown item field local_id", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","local_id":"e1","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown item field id", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","id":"11111111-1111-4111-8111-111111111111","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown item field status", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","status":"confirmed","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown item field confirm", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","confirm":true,"fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown item field dispatch", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","dispatch":true,"fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"unknown fields owner", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","owner":"11111111-1111-4111-8111-111111111111"}}]}`, epicPrompt()},
		{"unknown fields followers", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","followers":[]}}]}`, epicPrompt()},
		{"unknown fields solution_refs", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","solution_refs":[]}}]}`, epicPrompt()},
		{"unknown fields comment", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","comment":"x"}}]}`, epicPrompt()},
		{"unknown fields custom", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","custom":{}}}]}`, epicPrompt()},
		{"unknown fields confirm", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","confirm":true}}]}`, epicPrompt()},
		{"wrong schema", `{"schema":"split.v2","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"missing schema", `{"step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"step invalid", `{"schema":"split.v1","step":"requirement","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"step sub_issue", `{"schema":"split.v1","step":"sub_issue","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"step mismatch", `{"schema":"split.v1","step":"story","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"items missing", `{"schema":"split.v1","step":"epic"}`, epicPrompt()},
		{"items null", `{"schema":"split.v1","step":"epic","items":null}`, epicPrompt()},
		{"items empty", `{"schema":"split.v1","step":"epic","items":[]}`, epicPrompt()},
		{"parent missing", `{"schema":"split.v1","step":"epic","items":[{"fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"parent blank", `{"schema":"split.v1","step":"epic","items":[{"parent":" ","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"parent unknown", `{"schema":"split.v1","step":"epic","items":[{"parent":"e1","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"parent wrong key for story", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, storyPrompt()},
		{"missing parent coverage", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Story A"}}]}`, storyPrompt()},
		{"issue multiple per parent", `{"schema":"split.v1","step":"issue","items":[{"parent":"s1","fields":{"title":"Issue A"}},{"parent":"s1","fields":{"title":"Issue B"}}]}`, issuePrompt()},
		{"duplicate normalized title", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Story  A"}},{"parent":"e1","fields":{"title":"story a"}},{"parent":"e2","fields":{"title":"Story B"}}]}`, storyPrompt()},
		{"title blank", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"   "}}]}`, epicPrompt()},
		{"title missing", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{}}]}`, epicPrompt()},
		{"title too long", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"` + strings.Repeat("a", 4001) + `"}}]}`, epicPrompt()},
		{"description too long", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","description":"` + strings.Repeat("a", 20001) + `"}}]}`, epicPrompt()},
		{"criteria too many", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":[` + repeatedJSONString("c", 201) + `]}}]}`, epicPrompt()},
		{"criteria blank entry", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":["ok","  "]}}]}`, epicPrompt()},
		{"criteria too long", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":["` + strings.Repeat("c", 4001) + `"]}}]}`, epicPrompt()},
		{"story type invalid", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Story A","type":"bug"}},{"parent":"e2","fields":{"title":"Story B"}}]}`, storyPrompt()},
		{"priority invalid", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","priority":"critical"}}]}`, epicPrompt()},
		{"reason too long", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"},"reason":"` + strings.Repeat("r", 4001) + `"}]}`, epicPrompt()},
		{"quota exceeded", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"S1"}},{"parent":"e1","fields":{"title":"S2"}},{"parent":"e1","fields":{"title":"S3"}},{"parent":"e1","fields":{"title":"S4"}},{"parent":"e2","fields":{"title":"S5"}},{"parent":"e2","fields":{"title":"S6"}}]}`, storyPrompt()},
		{"max nodes exceeded", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"S1"}},{"parent":"e2","fields":{"title":"S2"}}]}`, PreparedPrompt{Step: "story", Parents: []string{"e1", "e2"}, RemainingQuota: 5, MaxNodes: 1}},
		{"nesting too deep", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","custom":` + strings.Repeat("[", MaxJSONNestingDepth+2) + strings.Repeat("]", MaxJSONNestingDepth+2) + `}}]}`, epicPrompt()},
		{"wrong field type", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":"not-a-list"}}]}`, epicPrompt()},
		{"description explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","description":null}}]}`, epicPrompt()},
		{"criteria explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":null}}]}`, epicPrompt()},
		{"type explicit null", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Story A","type":null}},{"parent":"e2","fields":{"title":"Story B"}}]}`, storyPrompt()},
		{"priority explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","priority":null}}]}`, epicPrompt()},
		{"reason explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"},"reason":null}]}`, epicPrompt()},
		{"parent explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":null,"fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"fields explicit null", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":null}]}`, epicPrompt()},
		{"root schema explicit null", `{"schema":null,"step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"case-aliased duplicate title key", `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"TITLE":"alt","title":"Story A"}},{"parent":"e2","fields":{"title":"Story B"}}]}`, storyPrompt()},
		{"case-aliased root key", `{"Schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A"}}]}`, epicPrompt()},
		{"criteria null element", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","criteria":[null]}}]}`, epicPrompt()},
		{"title numeric type", `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":123}}]}`, epicPrompt()},
		{"invalid utf8", "{\"schema\":\"split.v1\",\"step\":\"epic\",\"items\":[{\"parent\":\"$source\",\"fields\":{\"title\":\"\xff\"}}]}", epicPrompt()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := DecodeAndValidateCandidateOutput([]byte(tc.content), tc.prompt)
			if err == nil {
				t.Fatalf("content accepted, want rejection")
			}
			if !errors.Is(err, ErrInvalidOutput) {
				t.Fatalf("error = %v, want ErrInvalidOutput", err)
			}
		})
	}
}

func TestDecodeAndValidateCandidateOutputSizeLimit(t *testing.T) {
	padding := strings.Repeat("a", MaxOutputContentBytes)
	content := `{"schema":"split.v1","step":"epic","items":[{"parent":"$source","fields":{"title":"Epic A","description":"` + padding + `"}}]}`
	if len(content) <= MaxOutputContentBytes {
		t.Fatalf("test content length %d must exceed the limit", len(content))
	}
	_, _, err := DecodeAndValidateCandidateOutput([]byte(content), epicPrompt())
	if !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("oversize error = %v, want ErrInvalidOutput", err)
	}
	// Exactly at the limit stays under the size guard (but fails on field bounds).
	exact := `{"a":1}`
	exact += strings.Repeat(" ", MaxOutputContentBytes-len(exact))
	if _, _, err := DecodeAndValidateCandidateOutput([]byte(exact), epicPrompt()); err == nil || strings.Contains(err.Error(), "size limit") {
		t.Fatalf("exact-size content error = %v, want schema rejection, not size rejection", err)
	}
}

func TestValidateCandidateOutputNormalizedDuplicateTitlePerParentAllowed(t *testing.T) {
	// The same normalized title under different parents is allowed; only the
	// same parent may not repeat it.
	content := `{"schema":"split.v1","step":"story","items":[{"parent":"e1","fields":{"title":"Shared"}},{"parent":"e2","fields":{"title":"Shared"}}]}`
	if _, _, err := DecodeAndValidateCandidateOutput([]byte(content), storyPrompt()); err != nil {
		t.Fatalf("same title under different parents rejected: %v", err)
	}
	out, canonical, err := DecodeAndValidateCandidateOutput([]byte(content), storyPrompt())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	var decoded CandidateOutput
	if err := json.Unmarshal(canonical, &decoded); err != nil {
		t.Fatalf("canonical is not JSON: %v", err)
	}
	if len(out.Items) != 2 || len(decoded.Items) != 2 {
		t.Fatalf("items lost in canonical roundtrip")
	}
	if strings.ContainsAny(string(canonical), "\n\t") {
		t.Fatalf("canonical output should be compact: %q", canonical)
	}
}

func repeatedJSONString(value string, n int) string {
	parts := make([]string, n)
	for i := range parts {
		parts[i] = `"` + value + `"`
	}
	return strings.Join(parts, ",")
}
