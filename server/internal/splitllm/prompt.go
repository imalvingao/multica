package splitllm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Prompt and layer input limits. They mirror the split.v1 contract bounds so
// the adapter can reject out-of-contract input before any egress.
const (
	// MaxPromptPayloadBytes bounds the serialized, desensitized user payload.
	MaxPromptPayloadBytes = 1 << 20
	// MaxLayerInputBytes bounds the raw JSON layer input accepted by the adapter.
	MaxLayerInputBytes = 1 << 20
	// MaxPromptTitleBytes matches the epic/story/issue title bound.
	MaxPromptTitleBytes = 4000
	// MaxPromptDescriptionBytes matches the story description bound.
	MaxPromptDescriptionBytes = 20000
	// MaxPromptCriteriaItems caps criteria entries in one layer text.
	MaxPromptCriteriaItems = 50
	// MaxPromptCriterionBytes caps one criteria entry in the outbound payload.
	MaxPromptCriterionBytes = 1000
	// MaxPromptReasonBytes matches the candidate reason bound.
	MaxPromptReasonBytes = 4000
	// MaxPromptParents caps allowed parents per layer at the tree node budget.
	MaxPromptParents = 100
	// MaxTreeNodes matches the split.v1 tree-wide node budget.
	MaxTreeNodes = 100
	// MaxTreeDepth matches the split.v1 tree depth budget.
	MaxTreeDepth = 4
)

var (
	// ErrPromptRejected reports that the outbound prompt could not be built
	// safely (invalid layer input, desensitization failure or size overflow).
	// No request is sent when it is returned.
	ErrPromptRejected = errors.New("splitllm: outbound prompt rejected")
	// ErrDesensitizationFailed reports that a forbidden link, identifier or
	// secret pattern remained after redaction. No request is sent.
	ErrDesensitizationFailed = fmt.Errorf("%w: desensitization failed", ErrPromptRejected)
	// ErrInputTooLarge reports that the serialized outbound payload exceeds the
	// profile input limit. No request is sent.
	ErrInputTooLarge = fmt.Errorf("%w: input exceeds the profile limit", ErrPromptRejected)
)

// LayerInput is the restricted JSON payload of one candidate layer. It mirrors
// the split.v1 layer input contract (collabv1.SplitLayerInput). BatchID and
// ExistingPrimaryID are accepted from the server-owned input but are never
// included in the outbound payload.
type LayerInput struct {
	Schema         string           `json:"schema"`
	BatchID        string           `json:"batch_id,omitempty"`
	Step           string           `json:"step"`
	Source         LayerSource      `json:"source"`
	Parents        []LayerParent    `json:"parents"`
	Constraints    LayerConstraints `json:"constraints"`
	RemainingQuota int              `json:"remaining_quota"`
}

// LayerSource is the authorized subset of the split source fields.
type LayerSource struct {
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
}

// LayerParent is one allowed parent key and its authorized text fields.
type LayerParent struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Type        string   `json:"type,omitempty"`
	Priority    string   `json:"priority,omitempty"`
}

// LayerConstraints are the server-owned limits attached to one layer input.
type LayerConstraints struct {
	OutputSchema      string `json:"output_schema"`
	MaxNodes          int    `json:"max_nodes"`
	MaxDepth          int    `json:"max_depth"`
	IncludeChildren   bool   `json:"include_children"`
	ExistingPrimaryID string `json:"existing_primary_id,omitempty"`
	TemplateRev       int64  `json:"template_rev,omitempty"`
}

// Outbound payload wire types. Only these fields may leave the server.
type outboundSource struct {
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
}

type outboundParent struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Type        string   `json:"type,omitempty"`
	Priority    string   `json:"priority,omitempty"`
}

type outboundConstraints struct {
	OutputSchema    string `json:"output_schema"`
	MaxNodes        int    `json:"max_nodes"`
	MaxDepth        int    `json:"max_depth"`
	IncludeChildren bool   `json:"include_children"`
	TemplateRev     int64  `json:"template_rev,omitempty"`
}

type outboundPayload struct {
	Schema         string              `json:"schema"`
	Step           string              `json:"step"`
	Source         outboundSource      `json:"source"`
	Parents        []outboundParent    `json:"parents"`
	Constraints    outboundConstraints `json:"constraints"`
	RemainingQuota int                 `json:"remaining_quota"`
}

// PreparedPrompt is a validated, desensitized outbound payload and the layer
// facts needed to validate the provider response.
type PreparedPrompt struct {
	Payload        []byte
	Step           string
	Parents        []string
	RemainingQuota int
	MaxNodes       int
}

// DecodeLayerInput strictly decodes a raw layer input JSON document. Duplicate
// keys, unknown fields and trailing content are rejected.
func DecodeLayerInput(raw []byte) (LayerInput, error) {
	if len(raw) == 0 {
		return LayerInput{}, fmt.Errorf("%w: layer input is empty", ErrPromptRejected)
	}
	if len(raw) > MaxLayerInputBytes {
		return LayerInput{}, fmt.Errorf("%w: layer input exceeds the size limit", ErrInputTooLarge)
	}
	if err := checkStrictJSON(raw, MaxJSONNestingDepth); err != nil {
		return LayerInput{}, fmt.Errorf("%w: %v", ErrPromptRejected, err)
	}
	var input LayerInput
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil {
		return LayerInput{}, fmt.Errorf("%w: decode layer input: %v", ErrPromptRejected, err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return LayerInput{}, fmt.Errorf("%w: unexpected trailing layer input content", ErrPromptRejected)
	}
	return input, nil
}

var (
	sourceKindRe = regexp.MustCompile(`^(requirement|epic|story)$`)
)

func validLayerStep(step string) bool {
	switch step {
	case "epic", "story", "issue":
		return true
	default:
		return false
	}
}

// validLayerParentKey accepts only the reserved source key or a server-generated
// temporary local id for the parent kind. Real business identifiers (including
// UUIDs) and arbitrary caller-chosen keys are rejected before any request.
func validLayerParentKey(key, parentKind string) bool {
	// The reserved source key is valid for any direct start (requirement to
	// epic, epic to story, story to issue); the loop below enforces uniqueness,
	// source-kind equality and adjacent layer ordering.
	if key == "$source" {
		switch parentKind {
		case "requirement", "epic", "story":
			return true
		default:
			return false
		}
	}
	switch parentKind {
	case "epic":
		return validServerTempKey(key, "e")
	case "story":
		return validServerTempKey(key, "s")
	case "issue":
		return validServerTempKey(key, "i")
	case "sub_issue":
		return validServerTempKey(key, "si")
	default:
		return false
	}
}

func validServerTempKey(key, prefix string) bool {
	if !strings.HasPrefix(key, prefix) {
		return false
	}
	suffix := key[len(prefix):]
	if suffix == "" || suffix[0] == '0' || len(suffix) > 18 {
		return false
	}
	for _, r := range suffix {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func validPriority(priority string) bool {
	switch priority {
	case "", "urgent", "high", "medium", "low", "none":
		return true
	default:
		return false
	}
}

func nextLayerStep(parentKind string) string {
	switch parentKind {
	case "requirement":
		return "epic"
	case "epic":
		return "story"
	case "story":
		return "issue"
	default:
		return ""
	}
}

// BuildPromptPayload validates, desensitizes and serializes one layer input
// into the restricted outbound payload. It fails closed on any invalid field,
// failed desensitization or profile size overflow; callers must not send a
// request when it returns an error.
func BuildPromptPayload(input LayerInput, maxInputBytes int64) (PreparedPrompt, error) {
	if maxInputBytes <= 0 {
		return PreparedPrompt{}, fmt.Errorf("%w: input limit is not configured", ErrPromptRejected)
	}
	if input.Schema != "split.v1" {
		return PreparedPrompt{}, fmt.Errorf("%w: schema must be split.v1", ErrPromptRejected)
	}
	if !validLayerStep(input.Step) {
		return PreparedPrompt{}, fmt.Errorf("%w: step must be epic, story or issue", ErrPromptRejected)
	}
	if !sourceKindRe.MatchString(input.Source.Kind) {
		return PreparedPrompt{}, fmt.Errorf("%w: source kind is invalid", ErrPromptRejected)
	}
	if input.Constraints.OutputSchema != "split.v1" {
		return PreparedPrompt{}, fmt.Errorf("%w: constraints output_schema must be split.v1", ErrPromptRejected)
	}
	if input.Constraints.MaxNodes < 1 || input.Constraints.MaxNodes > MaxTreeNodes {
		return PreparedPrompt{}, fmt.Errorf("%w: constraints max_nodes is out of range", ErrPromptRejected)
	}
	if input.Constraints.MaxDepth < 1 || input.Constraints.MaxDepth > MaxTreeDepth {
		return PreparedPrompt{}, fmt.Errorf("%w: constraints max_depth is out of range", ErrPromptRejected)
	}
	if input.Constraints.TemplateRev < 0 {
		return PreparedPrompt{}, fmt.Errorf("%w: constraints template_rev is invalid", ErrPromptRejected)
	}
	if strings.TrimSpace(input.Constraints.ExistingPrimaryID) != "" {
		return PreparedPrompt{}, fmt.Errorf("%w: existing primary append is not supported for external layers", ErrPromptRejected)
	}
	if input.RemainingQuota < 1 || input.RemainingQuota > input.Constraints.MaxNodes {
		return PreparedPrompt{}, fmt.Errorf("%w: remaining_quota is out of range", ErrPromptRejected)
	}
	if len(input.Parents) == 0 || len(input.Parents) > MaxPromptParents {
		return PreparedPrompt{}, fmt.Errorf("%w: parent list is empty or exceeds the node budget", ErrPromptRejected)
	}

	sourceTitle, err := desensitizeText(input.Source.Title)
	if err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: source title: %v", ErrDesensitizationFailed, err)
	}
	sourceTitle = strings.TrimSpace(sourceTitle)
	if err := validatePromptTitle(sourceTitle); err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: source title: %v", ErrPromptRejected, err)
	}
	sourceDescription, err := desensitizeText(input.Source.Description)
	if err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: source description: %v", ErrDesensitizationFailed, err)
	}
	if err := validatePromptDescription(strings.TrimSpace(sourceDescription)); err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: source description: %v", ErrPromptRejected, err)
	}
	sourceCriteria, err := desensitizeCriteria(input.Source.Criteria)
	if err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: source criteria: %v", ErrDesensitizationFailed, err)
	}

	seenKeys := make(map[string]bool, len(input.Parents))
	parents := make([]outboundParent, 0, len(input.Parents))
	allowedParents := make([]string, 0, len(input.Parents))
	hasSourceParent := false
	for i, parent := range input.Parents {
		if !validLayerParentKey(parent.Key, parent.Kind) {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].key is not a server-generated temporary key for its kind", ErrPromptRejected, i)
		}
		if seenKeys[parent.Key] {
			return PreparedPrompt{}, fmt.Errorf("%w: duplicate parent key", ErrPromptRejected)
		}
		seenKeys[parent.Key] = true
		if parent.Key == "$source" {
			hasSourceParent = true
			if len(input.Parents) != 1 {
				return PreparedPrompt{}, fmt.Errorf("%w: the source parent cannot be combined with other parents", ErrPromptRejected)
			}
			if parent.Kind != input.Source.Kind {
				return PreparedPrompt{}, fmt.Errorf("%w: source parent kind does not match the source", ErrPromptRejected)
			}
		}
		if parent.Kind == "" || nextLayerStep(parent.Kind) != input.Step {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].kind does not precede step %s", ErrPromptRejected, i, input.Step)
		}
		title, terr := desensitizeText(parent.Title)
		if terr != nil {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].title: %v", ErrDesensitizationFailed, i, terr)
		}
		title = strings.TrimSpace(title)
		if err := validatePromptTitle(title); err != nil {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].title: %v", ErrPromptRejected, i, err)
		}
		description, derr := desensitizeText(parent.Description)
		if derr != nil {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].description: %v", ErrDesensitizationFailed, i, derr)
		}
		if err := validatePromptDescription(strings.TrimSpace(description)); err != nil {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].description: %v", ErrPromptRejected, i, err)
		}
		criteria, cerr := desensitizeCriteria(parent.Criteria)
		if cerr != nil {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].criteria: %v", ErrDesensitizationFailed, i, cerr)
		}
		if parent.Kind == "story" {
			if parent.Type != "" && parent.Type != "user_story" && parent.Type != "enabler_story" {
				return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].type is invalid for a story parent", ErrPromptRejected, i)
			}
		} else if parent.Type != "" {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].type is only allowed on story parents", ErrPromptRejected, i)
		}
		if !validPriority(parent.Priority) {
			return PreparedPrompt{}, fmt.Errorf("%w: parents[%d].priority is invalid", ErrPromptRejected, i)
		}
		allowedParents = append(allowedParents, parent.Key)
		parents = append(parents, outboundParent{
			Key:         parent.Key,
			Kind:        parent.Kind,
			Title:       title,
			Description: strings.TrimSpace(description),
			Criteria:    criteria,
			Type:        parent.Type,
			Priority:    parent.Priority,
		})
	}
	if hasSourceParent && input.Source.Kind != parentKindBefore(input.Step) {
		return PreparedPrompt{}, fmt.Errorf("%w: source kind cannot start a %s layer", ErrPromptRejected, input.Step)
	}
	if !hasSourceParent && input.Source.Kind == parentKindBefore(input.Step) {
		// A first-layer source always uses the reserved "$source" key. Deeper
		// layers have non-source kind parents, so this catches inconsistent input.
		return PreparedPrompt{}, fmt.Errorf("%w: first layer must use the $source parent key", ErrPromptRejected)
	}

	payload := outboundPayload{
		Schema: "split.v1",
		Step:   input.Step,
		Source: outboundSource{
			Kind:        input.Source.Kind,
			Title:       sourceTitle,
			Description: strings.TrimSpace(sourceDescription),
			Criteria:    sourceCriteria,
		},
		Parents: parents,
		Constraints: outboundConstraints{
			OutputSchema:    input.Constraints.OutputSchema,
			MaxNodes:        input.Constraints.MaxNodes,
			MaxDepth:        input.Constraints.MaxDepth,
			IncludeChildren: input.Constraints.IncludeChildren,
			TemplateRev:     input.Constraints.TemplateRev,
		},
		RemainingQuota: input.RemainingQuota,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return PreparedPrompt{}, fmt.Errorf("%w: serialize payload: %v", ErrPromptRejected, err)
	}
	limit := int64(MaxPromptPayloadBytes)
	if maxInputBytes < limit {
		limit = maxInputBytes
	}
	if int64(len(raw)) > limit {
		return PreparedPrompt{}, ErrInputTooLarge
	}
	return PreparedPrompt{
		Payload:        raw,
		Step:           input.Step,
		Parents:        allowedParents,
		RemainingQuota: input.RemainingQuota,
		MaxNodes:       input.Constraints.MaxNodes,
	}, nil
}

func parentKindBefore(step string) string {
	switch step {
	case "epic":
		return "requirement"
	case "story":
		return "epic"
	case "issue":
		return "story"
	default:
		return ""
	}
}

func validatePromptTitle(title string) error {
	if strings.TrimSpace(title) == "" {
		return errors.New("title must not be blank")
	}
	if len(title) > MaxPromptTitleBytes {
		return errors.New("title exceeds the size limit")
	}
	return nil
}

func validatePromptDescription(description string) error {
	if len(description) > MaxPromptDescriptionBytes {
		return errors.New("description exceeds the size limit")
	}
	return nil
}

func desensitizeCriteria(raw []string) ([]string, error) {
	if len(raw) > MaxPromptCriteriaItems {
		return nil, fmt.Errorf("criteria exceeds the item limit of %d", MaxPromptCriteriaItems)
	}
	out := make([]string, 0, len(raw))
	for _, criterion := range raw {
		trimmed := strings.TrimSpace(criterion)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > MaxPromptCriterionBytes {
			return nil, fmt.Errorf("criteria entry exceeds the size limit of %d bytes", MaxPromptCriterionBytes)
		}
		sanitized, err := desensitizeText(trimmed)
		if err != nil {
			return nil, err
		}
		sanitized = strings.TrimSpace(sanitized)
		if len(sanitized) > MaxPromptCriterionBytes {
			return nil, fmt.Errorf("criteria entry exceeds the size limit of %d bytes after redaction", MaxPromptCriterionBytes)
		}
		if sanitized == "" {
			continue
		}
		out = append(out, sanitized)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// Desensitize patterns. Redaction is fail-closed: after replacing every match
// the text is scanned again and any residual forbidden pattern rejects the
// layer so untrusted input never leaves with links, identifiers or secrets.
var (
	rePrivateKeyBlock  = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reMarkdownLink     = regexp.MustCompile(`!?\[[^\]\n]{0,500}\]\([^)\n]+\)`)
	reSchemeLink       = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]{1,15}://[^\s<>"'\x60)\]]+`)
	reWWWLink          = regexp.MustCompile(`(?i)\bwww\.[a-z0-9-]+(?:\.[a-z0-9-]+)+[^\s<>"'\x60)\]]*`)
	reEmail            = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	reUUID             = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reLongHex          = regexp.MustCompile(`(?i)\b[0-9a-f]{16,}\b`)
	reIPv4             = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reMentionHandle    = regexp.MustCompile(`(^|[^A-Za-z0-9._%+-])@[A-Za-z0-9_.-]{2,64}`)
	reSecretPrefixes   = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9]{16,}|github_pat_[a-z0-9_]{16,}|xox[baprs]-[a-z0-9-]{8,})\b`)
	reAWSKey           = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	reJWT              = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\b`)
	reBearer           = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{6,}`)
	reKeyValueSecret   = regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|auth[_-]?token|token|secret|password|passwd|pwd|credential)s?\s*[:=：]\s*["']?[^\s,;'"<>]{3,}`)
	reAttachmentMarker = regexp.MustCompile(`(?i)\battachment(?:[_-]?(?:id|url|key|token))?\s*[:=：]\s*["']?[^\s,;'"<>]{1,512}`)
)

type redactionRule struct {
	re   *regexp.Regexp
	repl string
}

var redactionRules = []redactionRule{
	{rePrivateKeyBlock, "[redacted-secret]"},
	{reMarkdownLink, "[redacted-link]"},
	{reSchemeLink, "[redacted-link]"},
	{reWWWLink, "[redacted-link]"},
	{reEmail, "[redacted-email]"},
	{reUUID, "[redacted-id]"},
	{reLongHex, "[redacted-id]"},
	{reIPv4, "[redacted-host]"},
	{reSecretPrefixes, "[redacted-secret]"},
	{reAWSKey, "[redacted-secret]"},
	{reJWT, "[redacted-secret]"},
	{reBearer, "[redacted-secret]"},
	{reKeyValueSecret, "[redacted-secret]"},
	{reAttachmentMarker, "[redacted-attachment]"},
	{reMentionHandle, "${1}[redacted-mention]"},
}

var (
	reResidualLink     = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]{1,15}://|\bwww\.`)
	reResidualEmail    = regexp.MustCompile(`\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b`)
	reResidualUUID     = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reResidualHex      = regexp.MustCompile(`(?i)\b[0-9a-f]{16,}\b`)
	reResidualIPv4     = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	reResidualMention  = regexp.MustCompile(`(^|[^A-Za-z0-9._%+-])@[A-Za-z0-9_.-]{2,64}`)
	reResidualSecret   = regexp.MustCompile(`(?i)\b(?:sk-[a-z0-9_-]{8,}|gh[pousr]_[a-z0-9]{16,}|github_pat_|xox[baprs]-|AKIA[0-9A-Z]{16}|eyJ[A-Za-z0-9_-]{8,}\.|Bearer\s+[A-Za-z0-9._~+/=-]{6,})\b`)
	reResidualKeyValue = regexp.MustCompile(`(?i)\b(?:api[_-]?key|access[_-]?token|auth[_-]?token|token|secret|password|passwd|pwd|credential)s?\s*[:=：]`)
	reResidualPEM      = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
)

// desensitizeText redacts links, real identifiers, mentions, attachment
// markers and secret-like values, then verifies none survived.
func desensitizeText(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("text is not valid UTF-8")
	}
	for _, r := range raw {
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return "", errors.New("text contains a control character")
		}
	}
	out := raw
	for _, rule := range redactionRules {
		out = rule.re.ReplaceAllString(out, rule.repl)
	}
	if hasResidualForbidden(out) {
		return "", errors.New("forbidden pattern remained after redaction")
	}
	return out, nil
}

func hasResidualForbidden(text string) bool {
	return reResidualLink.MatchString(text) ||
		reResidualEmail.MatchString(text) ||
		reResidualUUID.MatchString(text) ||
		reResidualHex.MatchString(text) ||
		reResidualIPv4.MatchString(text) ||
		reResidualMention.MatchString(text) ||
		reResidualSecret.MatchString(text) ||
		reResidualKeyValue.MatchString(text) ||
		reResidualPEM.MatchString(text)
}
