package splitllm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Provider output limits.
const (
	// MaxOutputContentBytes is the maximum assistant content accepted from one
	// provider response (1 MiB, matching the split.v1 payload bound).
	MaxOutputContentBytes = 1 << 20
	// MaxJSONNestingDepth bounds JSON nesting before duplicate-key scanning so
	// hostile payloads cannot exhaust the parser stack.
	MaxJSONNestingDepth = 32
)

var (
	// ErrInvalidOutput reports that the provider response violated the single
	// message, single choice, non-tool, strict split.v1 contract.
	ErrInvalidOutput = errors.New("splitllm: provider output is invalid")
)

// CandidateOutput is the strict split.v1 envelope returned by the model.
type CandidateOutput struct {
	Schema string          `json:"schema"`
	Step   string          `json:"step"`
	Items  []CandidateItem `json:"items"`
}

// CandidateItem is one proposed candidate node. Only title, description,
// criteria, story type, priority and a short reason may be proposed; people,
// references, identifiers, confirmation and dispatch fields are server-owned
// and rejected by strict decoding.
type CandidateItem struct {
	Parent string          `json:"parent"`
	Fields CandidateFields `json:"fields"`
	Reason string          `json:"reason,omitempty"`
}

// CandidateFields is the strict candidate field subset.
type CandidateFields struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Type        string   `json:"type,omitempty"`
	Priority    string   `json:"priority,omitempty"`
}

// checkStrictJSON requires a single JSON object root and rejects duplicate
// keys at every nesting level and excessive nesting depth.
func checkStrictJSON(raw []byte, maxDepth int) error {
	if !utf8.Valid(raw) {
		return errors.New("payload is not valid UTF-8")
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("payload must be a single JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := scanJSONValue(dec, 0, maxDepth); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("payload has trailing content")
	}
	return nil
}

func scanJSONValue(dec *json.Decoder, depth, maxDepth int) error {
	tok, err := dec.Token()
	if err != nil {
		return errors.New("payload is not valid JSON")
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	depth++
	if depth > maxDepth {
		return errors.New("payload exceeds the JSON nesting limit")
	}
	switch delim {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return errors.New("payload is not valid JSON")
			}
			key, ok := keyTok.(string)
			if !ok {
				return errors.New("payload object key is invalid")
			}
			if seen[key] {
				return errors.New("payload contains a duplicate key")
			}
			seen[key] = true
			if err := scanJSONValue(dec, depth, maxDepth); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("payload is not valid JSON")
		}
		return nil
	case '[':
		for dec.More() {
			if err := scanJSONValue(dec, depth, maxDepth); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return errors.New("payload is not valid JSON")
		}
		return nil
	default:
		return errors.New("payload is not valid JSON")
	}
}

// validateCandidateOutputShape enforces exact, case-sensitive key names and
// JSON value types at every level of the candidate output. It distinguishes an
// omitted optional key from an explicit null or mistyped value, both of which
// are rejected. checkStrictJSON has already rejected duplicate keys, invalid
// UTF-8 and trailing content before this runs.
func validateCandidateOutputShape(raw []byte) error {
	root, err := strictJSONObject(raw, "candidate output")
	if err != nil {
		return err
	}
	if err := checkStrictObjectKeys(root, "candidate output",
		[]string{"schema", "step", "items"},
		[]string{"schema", "step", "items"}); err != nil {
		return err
	}
	if _, err := strictJSONString(root["schema"], "schema"); err != nil {
		return err
	}
	if _, err := strictJSONString(root["step"], "step"); err != nil {
		return err
	}
	items, err := strictJSONArray(root["items"], "items")
	if err != nil {
		return err
	}
	for i, itemRaw := range items {
		prefix := fmt.Sprintf("items[%d]", i)
		item, err := strictJSONObject(itemRaw, prefix)
		if err != nil {
			return err
		}
		if err := checkStrictObjectKeys(item, prefix,
			[]string{"parent", "fields", "reason"},
			[]string{"parent", "fields"}); err != nil {
			return err
		}
		if _, err := strictJSONString(item["parent"], prefix+".parent"); err != nil {
			return err
		}
		if reason, ok := item["reason"]; ok {
			if _, err := strictJSONString(reason, prefix+".reason"); err != nil {
				return err
			}
		}
		fields, err := strictJSONObject(item["fields"], prefix+".fields")
		if err != nil {
			return err
		}
		if err := checkStrictObjectKeys(fields, prefix+".fields",
			[]string{"title", "description", "criteria", "type", "priority"},
			[]string{"title"}); err != nil {
			return err
		}
		if _, err := strictJSONString(fields["title"], prefix+".fields.title"); err != nil {
			return err
		}
		for _, key := range []string{"description", "type", "priority"} {
			if value, ok := fields[key]; ok {
				if _, err := strictJSONString(value, prefix+".fields."+key); err != nil {
					return err
				}
			}
		}
		if criteriaRaw, ok := fields["criteria"]; ok {
			criteria, err := strictJSONArray(criteriaRaw, prefix+".fields.criteria")
			if err != nil {
				return err
			}
			for j, criterionRaw := range criteria {
				if _, err := strictJSONString(criterionRaw, fmt.Sprintf("%s.fields.criteria[%d]", prefix, j)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func strictJSONObject(raw []byte, field string) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("payload: %s must be a JSON object", field)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil || object == nil {
		return nil, fmt.Errorf("payload: %s must be a JSON object", field)
	}
	return object, nil
}

func strictJSONArray(raw []byte, field string) ([]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, fmt.Errorf("payload: %s must be a JSON array", field)
	}
	var array []json.RawMessage
	if err := json.Unmarshal(trimmed, &array); err != nil || array == nil {
		return nil, fmt.Errorf("payload: %s must be a JSON array", field)
	}
	return array, nil
}

func strictJSONString(raw []byte, field string) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", fmt.Errorf("payload: %s must be a JSON string", field)
	}
	var value string
	if err := json.Unmarshal(trimmed, &value); err != nil {
		return "", fmt.Errorf("payload: %s must be a JSON string", field)
	}
	return value, nil
}

func checkStrictObjectKeys(object map[string]json.RawMessage, field string, allowed, required []string) error {
	allowedSet := make(map[string]bool, len(allowed))
	for _, key := range allowed {
		allowedSet[key] = true
	}
	for key := range object {
		if !allowedSet[key] {
			return fmt.Errorf("payload: %s has unknown or mis-cased key %q", field, key)
		}
	}
	for _, key := range required {
		if _, ok := object[key]; !ok {
			return fmt.Errorf("payload: %s is missing required key %q", field, key)
		}
	}
	return nil
}

// DecodeAndValidateCandidateOutput strictly decodes, validates and reserializes
// one provider assistant content string against the prepared layer prompt.
// The returned canonical bytes never contain markdown wrapping, duplicate
// keys, trailing content or unknown fields.
func DecodeAndValidateCandidateOutput(content []byte, prompt PreparedPrompt) (CandidateOutput, []byte, error) {
	trimmed := bytes.TrimSpace(content)
	if len(trimmed) == 0 {
		return CandidateOutput{}, nil, fmt.Errorf("%w: content is empty", ErrInvalidOutput)
	}
	if len(trimmed) > MaxOutputContentBytes {
		return CandidateOutput{}, nil, fmt.Errorf("%w: content exceeds the size limit", ErrInvalidOutput)
	}
	if trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return CandidateOutput{}, nil, fmt.Errorf("%w: content must be one JSON object without wrappers", ErrInvalidOutput)
	}
	if err := checkStrictJSON(trimmed, MaxJSONNestingDepth); err != nil {
		return CandidateOutput{}, nil, fmt.Errorf("%w: %v", ErrInvalidOutput, err)
	}
	if err := validateCandidateOutputShape(trimmed); err != nil {
		return CandidateOutput{}, nil, fmt.Errorf("%w: %v", ErrInvalidOutput, err)
	}
	var out CandidateOutput
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return CandidateOutput{}, nil, fmt.Errorf("%w: decode candidate output: %v", ErrInvalidOutput, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return CandidateOutput{}, nil, fmt.Errorf("%w: trailing content after candidate output", ErrInvalidOutput)
	}
	if err := ValidateCandidateOutput(out, prompt); err != nil {
		return CandidateOutput{}, nil, err
	}
	canonical, err := json.Marshal(out)
	if err != nil {
		return CandidateOutput{}, nil, fmt.Errorf("%w: reserialize candidate output", ErrInvalidOutput)
	}
	if len(canonical) > MaxOutputContentBytes {
		return CandidateOutput{}, nil, fmt.Errorf("%w: canonical output exceeds the size limit", ErrInvalidOutput)
	}
	return out, canonical, nil
}

// ValidateCandidateOutput enforces the full split.v1 field, parent coverage,
// hierarchy, count and trusted-field rules for one layer.
func ValidateCandidateOutput(out CandidateOutput, prompt PreparedPrompt) error {
	if out.Schema != "split.v1" {
		return fmt.Errorf("%w: schema must be split.v1", ErrInvalidOutput)
	}
	if !validLayerStep(out.Step) {
		return fmt.Errorf("%w: step must be epic, story or issue", ErrInvalidOutput)
	}
	if out.Step != prompt.Step {
		return fmt.Errorf("%w: step does not match the requested layer", ErrInvalidOutput)
	}
	if len(out.Items) == 0 {
		return fmt.Errorf("%w: items must not be empty", ErrInvalidOutput)
	}
	if len(out.Items) > MaxTreeNodes {
		return fmt.Errorf("%w: items exceed the tree node budget", ErrInvalidOutput)
	}
	if prompt.RemainingQuota >= 0 && len(out.Items) > prompt.RemainingQuota {
		return fmt.Errorf("%w: items exceed the remaining node quota", ErrInvalidOutput)
	}
	if prompt.MaxNodes > 0 && len(out.Items) > prompt.MaxNodes {
		return fmt.Errorf("%w: items exceed the layer node limit", ErrInvalidOutput)
	}
	allowed := make(map[string]bool, len(prompt.Parents))
	for _, parent := range prompt.Parents {
		if parent == "" {
			return fmt.Errorf("%w: allowed parent key is empty", ErrInvalidOutput)
		}
		allowed[parent] = true
	}
	counts := make(map[string]int, len(prompt.Parents))
	seenTitles := make(map[string]map[string]bool, len(prompt.Parents))
	for i, item := range out.Items {
		prefix := fmt.Sprintf("items[%d]", i)
		if strings.TrimSpace(item.Parent) == "" {
			return fmt.Errorf("%w: %s.parent must be an allowed parent key", ErrInvalidOutput, prefix)
		}
		if !allowed[item.Parent] {
			return fmt.Errorf("%w: %s.parent is not an allowed parent key", ErrInvalidOutput, prefix)
		}
		counts[item.Parent]++
		if err := validateCandidateFields(item.Fields, out.Step, prefix+".fields"); err != nil {
			return err
		}
		if len(item.Reason) > MaxPromptReasonBytes {
			return fmt.Errorf("%w: %s.reason exceeds the size limit", ErrInvalidOutput, prefix)
		}
		titleKey := normalizeCandidateTitle(item.Fields.Title)
		if seenTitles[item.Parent] == nil {
			seenTitles[item.Parent] = map[string]bool{}
		}
		if seenTitles[item.Parent][titleKey] {
			return fmt.Errorf("%w: %s.fields.title duplicates another candidate under parent %s", ErrInvalidOutput, prefix, item.Parent)
		}
		seenTitles[item.Parent][titleKey] = true
	}
	for _, parent := range prompt.Parents {
		if counts[parent] == 0 {
			return fmt.Errorf("%w: items has no candidate for parent %s", ErrInvalidOutput, parent)
		}
		if out.Step == "issue" && counts[parent] != 1 {
			return fmt.Errorf("%w: issue step must contain exactly one item per parent", ErrInvalidOutput)
		}
	}
	return nil
}

func validateCandidateFields(fields CandidateFields, step, prefix string) error {
	title := strings.TrimSpace(fields.Title)
	if title == "" {
		return fmt.Errorf("%w: %s.title must not be blank", ErrInvalidOutput, prefix)
	}
	if len(title) > MaxPromptTitleBytes {
		return fmt.Errorf("%w: %s.title exceeds the size limit", ErrInvalidOutput, prefix)
	}
	if len(fields.Description) > MaxPromptDescriptionBytes {
		return fmt.Errorf("%w: %s.description exceeds the size limit", ErrInvalidOutput, prefix)
	}
	if len(fields.Criteria) > 200 {
		return fmt.Errorf("%w: %s.criteria exceeds the item limit", ErrInvalidOutput, prefix)
	}
	for _, criterion := range fields.Criteria {
		value := strings.TrimSpace(criterion)
		if value == "" {
			return fmt.Errorf("%w: %s.criteria entries must not be blank", ErrInvalidOutput, prefix)
		}
		if len(value) > 4000 {
			return fmt.Errorf("%w: %s.criteria entries exceed the size limit", ErrInvalidOutput, prefix)
		}
	}
	switch step {
	case "story":
		if fields.Type != "" && fields.Type != "user_story" && fields.Type != "enabler_story" {
			return fmt.Errorf("%w: %s.type must be user_story or enabler_story", ErrInvalidOutput, prefix)
		}
	default:
		if fields.Type != "" {
			return fmt.Errorf("%w: %s.type is only allowed on story nodes", ErrInvalidOutput, prefix)
		}
	}
	if !validPriority(fields.Priority) {
		return fmt.Errorf("%w: %s.priority must be urgent, high, medium, low or none", ErrInvalidOutput, prefix)
	}
	return nil
}

func normalizeCandidateTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(title), " "))
}
