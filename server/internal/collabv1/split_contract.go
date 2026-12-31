package collabv1

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Split contract limits and schema identifier from the split.v1 design.
const (
	SplitSchemaV1 = "split.v1"

	SplitKindEpic     = "epic"
	SplitKindStory    = "story"
	SplitKindIssue    = "issue"
	SplitKindSubIssue = "sub_issue"
	// SplitTraceKindRun is a read-only execution run summary node attached to a
	// visible issue in GET /split/trace. Runs are never split targets.
	SplitTraceKindRun = "run"

	SplitSourceRequirement = "requirement"
	SplitSourceEpic        = "epic"
	SplitSourceStory       = "story"

	SplitBatchStatusDraft      = "draft"
	SplitBatchStatusGenerating = "generating"
	SplitBatchStatusReview     = "review"
	SplitBatchStatusCommitted  = "committed"
	SplitBatchStatusFailed     = "failed"

	SplitNodeOriginManual = "manual"
	SplitNodeOriginAgent  = "agent"

	SplitExecutorLocal    = "local"
	SplitExecutorExternal = "external"

	SplitAttemptStatusPending    = "pending"
	SplitAttemptStatusRunning    = "running"
	SplitAttemptStatusSucceeded  = "succeeded"
	SplitAttemptStatusFailed     = "failed"
	SplitAttemptStatusCancelled  = "cancelled"
	SplitAttemptStatusSuperseded = "superseded"

	SplitAttemptErrorInvalidOutput = "AGENT_INVALID_OUTPUT"
	SplitAttemptErrorTimeout       = "AGENT_TIMEOUT"
	SplitAttemptErrorFailed        = "AGENT_FAILED"

	SplitKindStoryTypeUser    = "user_story"
	SplitKindStoryTypeEnabler = "enabler_story"

	SplitOwnerTypeUser  = "user"
	SplitOwnerTypeAgent = "agent"

	SplitMaxNodes        = 100
	SplitMaxTreeDepth    = 4
	SplitMaxPayloadBytes = 1 << 20
	SplitLayerTimeout    = 120 * time.Second
	SplitLocalIDMaxLen   = 64
)

var splitSlugRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

// SplitSource identifies the requirement, epic, or story a batch splits.
type SplitSource struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Rev  int64  `json:"rev"`
}

// Validate checks the split source shape.
func (s SplitSource) Validate() *Error {
	switch s.Kind {
	case SplitSourceRequirement, SplitSourceEpic, SplitSourceStory:
	default:
		return ErrInvalidField("source.kind", "source kind must be requirement, epic or story")
	}
	if !validUUID(s.ID) {
		return ErrInvalidField("source.id", "source id must be a UUID")
	}
	if s.Rev < 1 {
		return ErrInvalidField("source.rev", "source rev must be at least 1")
	}
	return nil
}

// SplitStep selects one consecutive split layer and its optional candidate
// agent and external profile binding. A nil AgentID and nil ProfileID mark a
// manual layer that pauses generation for prefilling. External batches store
// the server-resolved binding snapshot (generation, model, template digest and
// policy revision) on the step so later reads and retries reuse it.
type SplitStep struct {
	Kind           string  `json:"kind"`
	AgentID        *string `json:"agent_id"`
	ProfileID      *string `json:"profile_id,omitempty"`
	Generation     int64   `json:"generation,omitempty"`
	Model          string  `json:"model,omitempty"`
	TemplateDigest string  `json:"template_digest,omitempty"`
	PolicyRev      int64   `json:"policy_rev,omitempty"`
}

// SplitManual reports whether a step is the explicit manual choice (both the
// profile and agent selections are empty).
func (s SplitStep) SplitManual() bool {
	return s.AgentID == nil && s.ProfileID == nil
}

// SplitHasClientSnapshot reports whether a step carries server-owned binding
// snapshot fields that must never be accepted from a create request.
func (s SplitStep) SplitHasClientSnapshot() bool {
	return s.Generation != 0 || s.Model != "" || s.TemplateDigest != "" || s.PolicyRev != 0
}

// Validate checks a split step.
func (s SplitStep) Validate(field string) *Error {
	if !validSplitKind(s.Kind) {
		return ErrInvalidField(field+".kind", "step kind must be epic, story, issue or sub_issue")
	}
	if s.AgentID != nil && !validUUID(*s.AgentID) {
		return ErrInvalidField(field+".agent_id", "agent_id must be null or a UUID")
	}
	if s.ProfileID != nil {
		if strings.TrimSpace(*s.ProfileID) == "" || len(*s.ProfileID) > 128 {
			return ErrInvalidField(field+".profile_id", "profile_id must be 1 to 128 characters")
		}
	} else if s.Generation != 0 || s.Model != "" || s.TemplateDigest != "" || s.PolicyRev != 0 {
		return ErrInvalidField(field+".profile_id", "binding snapshot fields require profile_id")
	}
	if s.Generation < 0 {
		return ErrInvalidField(field+".generation", "generation must not be negative")
	}
	if len(s.Model) > 128 || len(s.TemplateDigest) > 128 {
		return ErrInvalidField(field+".model", "binding snapshot fields exceed 128 characters")
	}
	if s.PolicyRev < 0 {
		return ErrInvalidField(field+".policy_rev", "policy_rev must not be negative")
	}
	return nil
}

// SplitOwner assigns a node to a user or agent.
type SplitOwner struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// Validate checks an optional node owner.
func (o *SplitOwner) Validate(field string) *Error {
	if o == nil {
		return nil
	}
	if o.Type != SplitOwnerTypeUser && o.Type != SplitOwnerTypeAgent {
		return ErrInvalidField(field+".type", "owner type must be user or agent")
	}
	if !validUUID(o.ID) {
		return ErrInvalidField(field+".id", "owner id must be a UUID")
	}
	return nil
}

// SplitNodeFields holds the editable node fields accepted by the split tree.
// Source, revision, scope, origin, run and audit values are derived by the
// server and are not part of this payload.
type SplitNodeFields struct {
	Title        string         `json:"title"`
	Description  string         `json:"description,omitempty"`
	Criteria     []string       `json:"criteria,omitempty"`
	Type         string         `json:"type,omitempty"`
	Priority     string         `json:"priority,omitempty"`
	Owner        *SplitOwner    `json:"owner,omitempty"`
	Followers    []string       `json:"followers,omitempty"`
	SolutionRefs []string       `json:"solution_refs,omitempty"`
	Custom       map[string]any `json:"custom,omitempty"`
	Comment      string         `json:"comment,omitempty"`
}

// Validate checks node fields for a target kind.
func (f SplitNodeFields) Validate(fieldPrefix, kind string) *Error {
	if strings.TrimSpace(f.Title) == "" {
		return ErrInvalidField(fieldPrefix+".title", "title must not be blank")
	}
	if len(f.Description) > 20000 {
		return ErrInvalidField(fieldPrefix+".description", "description exceeds 20000 bytes")
	}
	for _, criterion := range f.Criteria {
		if strings.TrimSpace(criterion) == "" {
			return ErrInvalidField(fieldPrefix+".criteria", "criteria entries must not be blank")
		}
	}
	if kind == SplitKindStory {
		if f.Type != "" && f.Type != SplitKindStoryTypeUser && f.Type != SplitKindStoryTypeEnabler {
			return ErrInvalidField(fieldPrefix+".type", "story type must be user_story or enabler_story")
		}
	} else if f.Type != "" {
		return ErrInvalidField(fieldPrefix+".type", "type is only allowed on story nodes")
	}
	if err := f.Owner.Validate(fieldPrefix + ".owner"); err != nil {
		return err
	}
	for _, follower := range f.Followers {
		if !validUUID(follower) {
			return ErrInvalidField(fieldPrefix+".followers", "followers must contain user UUIDs")
		}
	}
	for _, ref := range f.SolutionRefs {
		if !validUUID(ref) {
			return ErrInvalidField(fieldPrefix+".solution_refs", "solution_refs must contain solution version UUIDs")
		}
	}
	if len(f.Comment) > 4000 {
		return ErrInvalidField(fieldPrefix+".comment", "comment exceeds 4000 bytes")
	}
	return nil
}

// SplitNode is one editable node of a split batch tree.
type SplitNode struct {
	LocalID       string          `json:"local_id"`
	ParentLocalID *string         `json:"parent_local_id"`
	Kind          string          `json:"kind"`
	Reason        string          `json:"reason"`
	Fields        SplitNodeFields `json:"fields"`
}

// Validate checks a split node for local parent and field rules.
func (n SplitNode) Validate() *Error {
	if strings.TrimSpace(n.LocalID) == "" || len(n.LocalID) > SplitLocalIDMaxLen {
		return ErrInvalidField("local_id", "local_id must be 1 to 64 characters")
	}
	if !validSplitKind(n.Kind) {
		return ErrInvalidField("kind", "kind must be epic, story, issue or sub_issue")
	}
	if n.ParentLocalID != nil {
		if strings.TrimSpace(*n.ParentLocalID) == "" || len(*n.ParentLocalID) > SplitLocalIDMaxLen {
			return ErrInvalidField("parent_local_id", "parent_local_id must be empty or 1 to 64 characters")
		}
		if *n.ParentLocalID == n.LocalID {
			return ErrInvalidField("parent_local_id", "a node cannot be its own parent")
		}
	}
	if len(n.Reason) > 4000 {
		return ErrInvalidField("reason", "reason exceeds 4000 bytes")
	}
	if err := n.Fields.Validate("fields", n.Kind); err != nil {
		return err
	}
	return nil
}

// ValidateSplitNodeLayers enforces the direct-next-layer and root rules.
// sourceKind is requirement, epic, or story. A story source may start at issue
// (normal split) or, when existingPrimaryID is set, append sub_issue roots to
// that existing primary issue.
func ValidateSplitNodeLayers(nodes []SplitNode, sourceKind string, existingPrimaryID *string) *Error {
	if existingPrimaryID != nil {
		if sourceKind != SplitSourceStory {
			return ErrInvalidField("existing_primary_id", "existing_primary_id is only allowed for story sources")
		}
		if !validUUID(*existingPrimaryID) {
			return ErrInvalidField("existing_primary_id", "existing_primary_id must be a UUID")
		}
	}
	allowedRoot := map[string]bool{}
	switch sourceKind {
	case SplitSourceRequirement:
		allowedRoot[SplitKindEpic] = true
	case SplitSourceEpic:
		allowedRoot[SplitKindStory] = true
	case SplitSourceStory:
		if existingPrimaryID != nil {
			allowedRoot[SplitKindSubIssue] = true
		} else {
			allowedRoot[SplitKindIssue] = true
		}
	default:
		return ErrInvalidField("source.kind", "source kind must be requirement, epic or story")
	}
	byID := make(map[string]SplitNode, len(nodes))
	for _, node := range nodes {
		if err := node.Validate(); err != nil {
			return ErrInvalidField("nodes", "invalid node: "+err.Field+" "+err.Message)
		}
		if _, exists := byID[node.LocalID]; exists {
			return ErrInvalidField("nodes", "duplicate local_id "+node.LocalID)
		}
		byID[node.LocalID] = node
		if node.ParentLocalID == nil && !allowedRoot[node.Kind] {
			return ErrInvalidField("nodes", "root kind is not the direct next layer of the source")
		}
	}
	for _, node := range nodes {
		if node.ParentLocalID == nil {
			continue
		}
		parent, ok := byID[*node.ParentLocalID]
		if !ok {
			return ErrInvalidField("nodes", "unknown parent_local_id "+*node.ParentLocalID)
		}
		if !validSplitChild(parent.Kind, node.Kind) {
			return ErrInvalidField("nodes", "invalid parent kind "+parent.Kind+" for "+node.Kind)
		}
	}
	return nil
}

func validSplitChild(parentKind, childKind string) bool {
	switch parentKind {
	case SplitKindEpic:
		return childKind == SplitKindStory
	case SplitKindStory:
		return childKind == SplitKindIssue
	case SplitKindIssue:
		return childKind == SplitKindSubIssue
	default:
		return false
	}
}

func splitStepKinds(sourceKind string) []string {
	switch sourceKind {
	case SplitSourceRequirement:
		return []string{SplitKindEpic, SplitKindStory, SplitKindIssue, SplitKindSubIssue}
	case SplitSourceEpic:
		return []string{SplitKindStory, SplitKindIssue, SplitKindSubIssue}
	case SplitSourceStory:
		return []string{SplitKindIssue, SplitKindSubIssue}
	default:
		return nil
	}
}

// SplitBatchCreateRequest is the POST /split/batches body. Executor and
// Generation are omitted by legacy local requests; executor external requires
// an explicit generation and profile bindings on agent steps.
type SplitBatchCreateRequest struct {
	Source          SplitSource `json:"source"`
	SnapshotHash    string      `json:"snapshot_hash"`
	Steps           []SplitStep `json:"steps"`
	IncludeChildren bool        `json:"include_children"`
	ExistingPrimary *string     `json:"existing_primary_id,omitempty"`
	Executor        string      `json:"executor,omitempty"`
	Generation      int64       `json:"generation,omitempty"`
}

// Validate checks a batch create request.
func (r SplitBatchCreateRequest) Validate() *Error {
	if err := r.Source.Validate(); err != nil {
		return err
	}
	executor := r.Executor
	if executor == "" {
		executor = SplitExecutorLocal
	}
	switch executor {
	case SplitExecutorLocal:
		if r.Generation != 0 {
			return ErrInvalidField("generation", "generation must be omitted for local executor")
		}
	case SplitExecutorExternal:
		if r.Generation < 1 {
			return ErrInvalidField("generation", "generation must be at least 1 for external executor")
		}
	default:
		return ErrInvalidField("executor", "executor must be local or external")
	}
	if strings.TrimSpace(r.SnapshotHash) == "" || len(r.SnapshotHash) > 128 {
		return ErrInvalidField("snapshot_hash", "snapshot_hash must be 1 to 128 characters")
	}
	if len(r.Steps) > SplitMaxTreeDepth {
		return ErrInvalidField("steps", "steps exceed the maximum split depth")
	}
	if r.ExistingPrimary != nil && !validUUID(*r.ExistingPrimary) {
		return ErrInvalidField("existing_primary_id", "existing_primary_id must be a UUID")
	}
	for i, step := range r.Steps {
		field := "steps[" + itoa(i) + "]"
		if err := step.Validate(field); err != nil {
			return err
		}
		if step.SplitHasClientSnapshot() {
			return ErrInvalidField(field+".profile_id", "binding snapshot fields are server-owned")
		}
		switch executor {
		case SplitExecutorLocal:
			if step.ProfileID != nil {
				return ErrInvalidField(field+".profile_id", "profile_id is only allowed for external executor")
			}
		case SplitExecutorExternal:
			if step.Kind == SplitKindSubIssue {
				return ErrInvalidField(field+".kind", "sub_issue layers are not extended to external executor")
			}
			if step.AgentID != nil && step.ProfileID == nil {
				return newError(409, "REV_CONFLICT", "refresh split options; external executor requires profile_id and agent_id bindings", field+".profile_id")
			}
		}
	}
	if r.ExistingPrimary != nil {
		if r.Source.Kind != SplitSourceStory {
			return ErrInvalidField("existing_primary_id", "existing_primary_id is only allowed for story sources")
		}
		if len(r.Steps) != 1 || r.Steps[0].Kind != SplitKindSubIssue {
			return ErrInvalidField("existing_primary_id", "existing_primary_id requires a single sub_issue step")
		}
		if r.Steps[0].AgentID != nil {
			return ErrInvalidField("steps[0].agent_id", "existing primary append requires a manual sub_issue step")
		}
		return nil
	}
	sequence := splitStepKinds(r.Source.Kind)
	for i, step := range r.Steps {
		if i >= len(sequence) || step.Kind != sequence[i] {
			return ErrInvalidField("steps["+itoa(i)+"].kind", "steps must follow the consecutive split layers from the source")
		}
		if step.Kind == SplitKindSubIssue && !r.IncludeChildren {
			return ErrInvalidField("include_children", "include_children must be true to include the sub_issue layer")
		}
	}
	return nil
}

// SplitAttemptSummary is the attempt view embedded in a batch response.
// CallID is the server-assigned external call identifier for external attempts
// and is omitted for local attempts.
type SplitAttemptSummary struct {
	Step      string  `json:"step"`
	Attempt   int     `json:"attempt"`
	RunID     *string `json:"run_id"`
	CallID    *string `json:"call_id,omitempty"`
	Status    string  `json:"status"`
	ErrorCode string  `json:"error_code"`
}

// SplitViolation locates one validation problem in a batch tree.
type SplitViolation struct {
	LocalID string `json:"local_id"`
	Field   string `json:"field"`
	Code    string `json:"code"`
}

// SplitResultItem maps one local node to the object created at commit.
type SplitResultItem struct {
	LocalID  string  `json:"local_id"`
	Kind     string  `json:"kind"`
	ID       string  `json:"id"`
	Code     string  `json:"code"`
	ParentID *string `json:"parent_id"`
}

// SplitBatch is the GET/POST/PUT batch response payload. Executor locks the
// execution mode chosen when the batch was created; legacy batches report
// local and never switch to external automatically.
type SplitBatch struct {
	ID              string                `json:"id"`
	Rev             int64                 `json:"rev"`
	Status          string                `json:"status"`
	Executor        string                `json:"executor"`
	Generation      int64                 `json:"generation"`
	Source          SplitSource           `json:"source"`
	SnapshotHash    string                `json:"snapshot_hash"`
	Steps           []SplitStep           `json:"steps"`
	IncludeChildren bool                  `json:"include_children"`
	Nodes           []SplitNode           `json:"nodes"`
	Attempts        []SplitAttemptSummary `json:"attempts"`
	Violations      []SplitViolation      `json:"violations"`
	TreeHash        string                `json:"tree_hash"`
	Result          []SplitResultItem     `json:"result"`
}

// SplitCandidateItem is one candidate node produced by an agent run.
type SplitCandidateItem struct {
	Parent string               `json:"parent"`
	Fields SplitCandidateFields `json:"fields"`
	Reason string               `json:"reason,omitempty"`
}

// SplitCandidateFields is the strict subset of node fields an agent may
// propose. People and solution references are merged from trusted server
// prefill and are rejected if an agent tries to set them.
type SplitCandidateFields struct {
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Type        string   `json:"type,omitempty"`
	Priority    string   `json:"priority,omitempty"`
}

// SplitCandidateOutput is the strict split.v1 agent output envelope.
type SplitCandidateOutput struct {
	Schema string               `json:"schema"`
	Step   string               `json:"step"`
	Items  []SplitCandidateItem `json:"items"`
}

// DecodeSplitCandidateOutput strictly decodes and validates an agent candidate
// output. Unknown fields and non-object payloads are rejected.
func DecodeSplitCandidateOutput(data []byte) (SplitCandidateOutput, *Error) {
	var out SplitCandidateOutput
	if err := DecodeStrict(data, &out); err != nil {
		return SplitCandidateOutput{}, err
	}
	if err := out.Validate(); err != nil {
		return SplitCandidateOutput{}, err
	}
	return out, nil
}

// Validate checks the schema, step, non-empty items and candidate field rules.
func (o SplitCandidateOutput) Validate() *Error {
	if o.Schema != SplitSchemaV1 {
		return ErrInvalidField("schema", "schema must be split.v1")
	}
	if !validSplitKind(o.Step) {
		return ErrInvalidField("step", "step must be epic, story, issue or sub_issue")
	}
	if len(o.Items) == 0 {
		return ErrInvalidField("items", "candidate output must contain at least one item")
	}
	for i, item := range o.Items {
		prefix := "items[" + itoa(i) + "]"
		if strings.TrimSpace(item.Parent) == "" {
			return ErrInvalidField(prefix+".parent", "parent must be an allowed parent key")
		}
		if len(item.Reason) > 4000 {
			return ErrInvalidField(prefix+".reason", "reason exceeds 4000 bytes")
		}
		if err := (SplitNodeFields{
			Title:       item.Fields.Title,
			Description: item.Fields.Description,
			Criteria:    item.Fields.Criteria,
			Type:        item.Fields.Type,
			Priority:    item.Fields.Priority,
		}).Validate(prefix+".fields", o.Step); err != nil {
			return err
		}
	}
	return nil
}

// ValidateSplitCandidateForParents additionally checks candidate parent keys,
// per-parent coverage, the single-primary rule for the issue step, and the
// remaining node quota for the layer.
func ValidateSplitCandidateForParents(out SplitCandidateOutput, allowedParents []string, remaining int) *Error {
	if err := out.Validate(); err != nil {
		return err
	}
	allowed := make(map[string]bool, len(allowedParents))
	for _, parent := range allowedParents {
		allowed[parent] = true
	}
	counts := make(map[string]int, len(allowedParents))
	for i, item := range out.Items {
		if !allowed[item.Parent] {
			return ErrInvalidField("items["+itoa(i)+"].parent", "parent is not an allowed parent key")
		}
		counts[item.Parent]++
	}
	for _, parent := range allowedParents {
		if counts[parent] == 0 {
			return ErrInvalidField("items", "candidate output has no item for parent "+parent)
		}
		if out.Step == SplitKindIssue && counts[parent] != 1 {
			return ErrInvalidField("items", "issue step must contain exactly one item per parent")
		}
	}
	if remaining >= 0 && len(out.Items) > remaining {
		return ErrInvalidField("items", "candidate output exceeds the remaining node quota")
	}
	return nil
}

// SplitTraceNode is one node in the trace graph. Kind is requirement, epic,
// story, issue or sub_issue.
type SplitTraceNode struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Code   string `json:"code"`
	Title  string `json:"title"`
	Rev    int64  `json:"rev"`
	Status string `json:"status"`
	URL    string `json:"url"`
}

// SplitTraceEdge links two trace nodes. From and To use the kind/id node key
// form, for example "issue/<uuid>".
type SplitTraceEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

// SplitTraceProgress is the projected progress attached to a trace response.
type SplitTraceProgress struct {
	Value      string `json:"value"`
	UpdatedAt  string `json:"updated_at"`
	SyncStatus string `json:"sync_status"`
}

// SplitTraceResponse is the GET /split/trace response payload.
type SplitTraceResponse struct {
	Nodes      []SplitTraceNode   `json:"nodes"`
	Edges      []SplitTraceEdge   `json:"edges"`
	Progress   SplitTraceProgress `json:"progress"`
	NextCursor string             `json:"next_cursor"`
}

// SplitBlocker reports why splitting a source is currently blocked.
type SplitBlocker struct {
	Code  string `json:"code"`
	Field string `json:"field"`
}

// SplitProfileOption describes one eligible external model profile for a
// split step. Only non-secret fields are exposed: never the endpoint, secret
// reference or template body.
type SplitProfileOption struct {
	ID              string `json:"id"`
	Label           string `json:"label"`
	Model           string `json:"model"`
	TemplateVersion int64  `json:"template_version"`
	AgentID         string `json:"agent_id"`
}

// SplitOptionStep is one selectable layer in the split options response.
// AgentAvailable reports whether at least one eligible restricted-task Agent
// exists for this layer. When false, agent generation is disabled and the
// layer falls back to manual editing; AgentUnavailableReason carries the
// stable reason code (NO_ELIGIBLE_AGENT, CAPABILITY_PORT_UNAVAILABLE or
// ELIGIBILITY_PORT_UNAVAILABLE). External mode fills DefaultProfileID,
// Profiles and Blocker while preserving ManualAllowed.
type SplitOptionStep struct {
	Kind                   string               `json:"kind"`
	DefaultAgentID         *string              `json:"default_agent_id"`
	DefaultProfileID       *string              `json:"default_profile_id"`
	ManualAllowed          bool                 `json:"manual_allowed"`
	AgentAvailable         bool                 `json:"agent_available"`
	AgentUnavailableReason string               `json:"agent_unavailable_reason,omitempty"`
	Profiles               []SplitProfileOption `json:"profiles"`
	Blocker                *SplitBlocker        `json:"blocker,omitempty"`
}

// SplitExisting summarizes an existing child object under the source.
type SplitExisting struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SplitOptionsResponse is the GET /split/options response payload. Executor
// and Generation report the active execution mode for the source scope.
type SplitOptionsResponse struct {
	Allowed      bool              `json:"allowed"`
	Blockers     []SplitBlocker    `json:"blockers"`
	SourceRev    int64             `json:"source_rev"`
	BaselineID   string            `json:"baseline_id"`
	SnapshotHash string            `json:"snapshot_hash"`
	Executor     string            `json:"executor"`
	Generation   int64             `json:"generation"`
	Steps        []SplitOptionStep `json:"steps"`
	Prefill      map[string]any    `json:"prefill"`
	Existing     []SplitExisting   `json:"existing"`
	PolicyRev    int64             `json:"policy_rev"`
}

// SplitPolicyAgents holds the optional default candidate agent per layer.
type SplitPolicyAgents struct {
	Epic  *string `json:"epic"`
	Story *string `json:"story"`
	Issue *string `json:"issue"`
}

// SplitPolicyConfig is the template split policy configuration. Values in the
// mapping objects are target state codes; the defaults mirror the contract.
type SplitPolicyConfig struct {
	Enabled           bool              `json:"enabled"`
	Agents            SplitPolicyAgents `json:"agents"`
	StoryToEpic       map[string]string `json:"story_to_epic"`
	EpicToRequirement map[string]string `json:"epic_to_requirement"`
}

// SplitPolicy is the GET/PUT /templates/{id}/split-policy payload.
type SplitPolicy struct {
	Rev    int64             `json:"rev"`
	Config SplitPolicyConfig `json:"config"`
}

// DefaultSplitPolicyConfig returns a fresh copy of the default split policy
// config from the contract. Templates without a stored policy use these values.
func DefaultSplitPolicyConfig() SplitPolicyConfig {
	return SplitPolicyConfig{
		Enabled: true,
		Agents:  SplitPolicyAgents{},
		StoryToEpic: map[string]string{
			"draft":       "draft",
			"todo":        "draft",
			"in_progress": "active",
			"active":      "active",
			"blocked":     "blocked",
			"done":        "done",
		},
		EpicToRequirement: map[string]string{
			"draft":   "pending",
			"active":  "in_progress",
			"blocked": "blocked",
			"done":    "done",
		},
	}
}

// Validate checks agent identifiers and mapping slugs. Template-aware source
// coverage and target enum checks run when a policy is published.
func (c SplitPolicyConfig) Validate() *Error {
	for field, agent := range map[string]*string{
		"agents.epic":  c.Agents.Epic,
		"agents.story": c.Agents.Story,
		"agents.issue": c.Agents.Issue,
	} {
		if agent != nil && !validUUID(*agent) {
			return ErrInvalidField("config."+field, "agent id must be null or a UUID")
		}
	}
	if c.StoryToEpic == nil {
		return ErrInvalidField("config.story_to_epic", "story_to_epic mapping is required")
	}
	if c.EpicToRequirement == nil {
		return ErrInvalidField("config.epic_to_requirement", "epic_to_requirement mapping is required")
	}
	for field, mapping := range map[string]map[string]string{
		"story_to_epic":       c.StoryToEpic,
		"epic_to_requirement": c.EpicToRequirement,
	} {
		for source, target := range mapping {
			if !splitSlugRe.MatchString(source) {
				return ErrInvalidField("config."+field, "mapping source state must be a slug")
			}
			if !splitSlugRe.MatchString(target) {
				return ErrInvalidField("config."+field, "mapping target state must be a slug")
			}
		}
	}
	return nil
}

// DecodeSplitPolicy strictly decodes a policy response sample or stored config.
func DecodeSplitPolicy(data []byte) (SplitPolicy, *Error) {
	var policy SplitPolicy
	if err := DecodeStrict(data, &policy); err != nil {
		return SplitPolicy{}, err
	}
	if policy.Rev < 1 {
		return SplitPolicy{}, ErrInvalidField("rev", "rev must be at least 1")
	}
	if err := policy.Config.Validate(); err != nil {
		return SplitPolicy{}, err
	}
	return policy, nil
}

func validSplitKind(kind string) bool {
	switch kind {
	case SplitKindEpic, SplitKindStory, SplitKindIssue, SplitKindSubIssue:
		return true
	default:
		return false
	}
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
