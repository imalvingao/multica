package collabv1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// Split batch operation names namespace idempotency receipts per operation and
// resource path so keys never collide across endpoints or batches.
const (
	SplitReceiptOperationCreate         = "split.batch.create"
	SplitReceiptOperationTreePrefix     = "split.batch.tree:"
	SplitReceiptOperationGeneratePrefix = "split.batch.generate:"
	SplitReceiptOperationCancelPrefix   = "split.batch.cancel:"
	SplitReceiptOperationConfirmPrefix  = "split.batch.confirm:"
)

// SplitTreeViolation codes reported in SplitBatch.Violations.
const (
	SplitViolationMissingLayer    = "MISSING_LAYER"
	SplitViolationMissingChild    = "MISSING_CHILD"
	SplitViolationMissingPrimary  = "MISSING_PRIMARY"
	SplitViolationMultiplePrimary = "MULTIPLE_PRIMARY"
	SplitViolationQuotaExceeded   = "QUOTA_EXCEEDED"
	SplitViolationDepthExceeded   = "DEPTH_EXCEEDED"
	SplitViolationLayerInvalid    = "INVALID_LAYER"
	SplitViolationUnknownParent   = "UNKNOWN_PARENT"
	SplitViolationDuplicateID     = "DUPLICATE_LOCAL_ID"
)

// SplitOutboxDestination names the transactional outbox queue written with a
// confirmed batch. Later slices consume it for status synchronization and
// notifications.
const SplitOutboxDestination = "split.confirm"

// SplitExternalGenerateOutboxDestination is the dedicated outbox queue for
// external executor generation jobs. The legacy local worker only claims
// SplitGenerateOutboxDestination and therefore never consumes external jobs.
const SplitExternalGenerateOutboxDestination = "split.external.generate"

// SplitCodeLLMUnavailable is the stable 503 error code returned when external
// execution is disabled, unconfigured or its generation is unavailable.
const SplitCodeLLMUnavailable = "SPLIT_LLM_UNAVAILABLE"

func splitErrLLMUnavailable(field string) *Error {
	if field == "" {
		field = "executor"
	}
	return newError(503, SplitCodeLLMUnavailable, "external split executor is unavailable", field)
}

func splitExecutorOrDefault(executor string) string {
	if executor == "" {
		return SplitExecutorLocal
	}
	return executor
}

// normalizeSplitAttemptRecord validates and normalizes the executor binding
// fields of one persisted attempt. Local attempts carry no profile snapshot;
// external attempts carry the complete binding snapshot, a unique call id and
// no task/run link.
func normalizeSplitAttemptRecord(rec *SplitAttemptRecord) *Error {
	if rec == nil {
		return ErrInternal()
	}
	rec.Executor = splitExecutorOrDefault(rec.Executor)
	switch rec.Executor {
	case SplitExecutorLocal:
		if rec.ProfileID != "" || rec.Generation != 0 || rec.Model != "" || rec.TemplateDigest != "" || rec.PolicyRev != 0 || rec.CallID != "" {
			return ErrInternal()
		}
	case SplitExecutorExternal:
		if strings.TrimSpace(rec.ProfileID) == "" || len(rec.ProfileID) > 128 ||
			rec.Generation < 1 || strings.TrimSpace(rec.Model) == "" || len(rec.Model) > 128 ||
			strings.TrimSpace(rec.TemplateDigest) == "" || len(rec.TemplateDigest) > 128 ||
			rec.PolicyRev < 1 || !ValidUUID(rec.CallID) || rec.TaskID != "" || rec.RunID != "" {
			return ErrInternal()
		}
	default:
		return ErrInternal()
	}
	return nil
}

// normalizeSplitBatchExecutor validates the immutable execution mode and
// generation of a batch record.
func normalizeSplitBatchExecutor(executor string, generation int64) (string, int64, *Error) {
	executor = splitExecutorOrDefault(executor)
	switch executor {
	case SplitExecutorLocal:
		if generation != 0 {
			return "", 0, ErrInternal()
		}
	case SplitExecutorExternal:
		if generation < 1 {
			return "", 0, ErrInternal()
		}
	default:
		return "", 0, ErrInternal()
	}
	return executor, generation, nil
}

// SplitBatchRecord is the persisted internal batch state used by the draft and
// confirmation transaction framework.
type SplitBatchRecord struct {
	ID              string
	Scope           Scope
	Rev             int64
	CreatedBy       string
	UpdatedBy       string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Actor           string
	Executor        string
	Generation      int64
	Source          SplitSource
	BaselineID      string
	TemplateRev     int64
	SnapshotHash    string
	Steps           []SplitStep
	Status          string
	TreeHash        string
	IncludeChildren bool
	ConfirmedBy     string
	ConfirmedAt     *time.Time
	Result          []SplitResultItem
	Nodes           []SplitNodeRecord
	Attempts        []SplitAttemptRecord
	Violations      []SplitViolation
}

// SplitNodeRecord is one persisted split node including audit metadata that is
// not part of the editable contract payload.
type SplitNodeRecord struct {
	SplitNode
	Origin         string
	AttemptID      string
	Edited         bool
	OriginalFields SplitNodeFields
	Diff           map[string]any
	TargetID       string
}

// SplitAttemptRecord is one persisted candidate generation attempt. External
// attempts carry a unique CallID and a server-resolved profile binding
// snapshot; local attempts keep all binding snapshot fields empty.
type SplitAttemptRecord struct {
	ID      string
	Step    string
	Attempt int
	// Rev is the optimistic revision of the persisted attempt row. New rows
	// start at 1; every persisted update bumps it. External calls use it to
	// fence both the pending->running claim and the terminal write-back.
	Rev            int64
	AgentID        string
	TaskID         string
	RunID          string
	Executor       string
	ProfileID      string
	Generation     int64
	Model          string
	TemplateDigest string
	PolicyRev      int64
	CallID         string
	InputHash      string
	OutputHash     string
	Status         string
	Deadline       time.Time
	ErrorCode      string
}

// SplitReceiptRecord is the persisted idempotency receipt of one split write.
type SplitReceiptRecord struct {
	Scope       Scope
	Actor       string
	Operation   string
	Key         string
	RequestHash string
	BatchID     string
	StatusCode  int
	Response    []byte
	CreatedAt   time.Time
}

// SplitOriginRecord maps one committed split node to its created target for
// duplicate detection and trace lookups.
type SplitOriginRecord struct {
	Scope       Scope
	ParentKind  string
	ParentID    string
	BaselineID  string
	Kind        string
	Fingerprint string
	TargetID    string
	BatchID     string
	LocalID     string
	CreatedBy   string
}

// SplitRecordedTarget is a target object created through the test write port.
// The PostgreSQL transaction writes real domain rows instead and treats this
// journal as a no-op.
type SplitRecordedTarget struct {
	LocalID  string
	Kind     string
	ID       string
	Code     string
	ParentID string
	BatchID  string
}

// SplitConfirmationEvent is the outbox event emitted atomically with a
// committed batch.
type SplitConfirmationEvent struct {
	ID           string
	Scope        Scope
	SourceKind   string
	SourceID     string
	BaselineID   string
	BatchID      string
	TreeHash     string
	SnapshotHash string
	Executor     string
	Generation   int64
	ConfirmedBy  string
	Result       []SplitResultItem
	RunIDs       []string
	At           time.Time
}

// SplitTreeUpdateRequest is the PUT /split/batches/{b}/tree body.
type SplitTreeUpdateRequest struct {
	Nodes           []SplitNode `json:"nodes"`
	Steps           []SplitStep `json:"steps"`
	IncludeChildren bool        `json:"include_children"`
}

// SplitGenerateBinding is the explicit profile/agent switch accepted by
// POST /split/batches/{b}/generate for an unexecuted or failed external layer.
type SplitGenerateBinding struct {
	ProfileID  string `json:"profile_id"`
	AgentID    string `json:"agent_id"`
	Generation int64  `json:"generation"`
}

// Validate checks the explicit generation binding shape.
func (b SplitGenerateBinding) Validate() *Error {
	if strings.TrimSpace(b.ProfileID) == "" || len(b.ProfileID) > 128 {
		return ErrInvalidField("binding.profile_id", "profile_id must be 1 to 128 characters")
	}
	if !validUUID(b.AgentID) {
		return ErrInvalidField("binding.agent_id", "agent_id must be a UUID")
	}
	if b.Generation < 1 {
		return ErrInvalidField("binding.generation", "generation must be at least 1")
	}
	return nil
}

// normalizeSplitGenerateBinding trims request binding strings and canonicalizes
// the agent UUID so equivalent explicit bindings share one fingerprint. A nil
// binding stays distinct from an explicit binding even when the server-side
// snapshot resolves to the same values.
func normalizeSplitGenerateBinding(b *SplitGenerateBinding) *SplitGenerateBinding {
	if b == nil {
		return nil
	}
	return &SplitGenerateBinding{
		ProfileID:  strings.TrimSpace(b.ProfileID),
		AgentID:    strings.ToLower(strings.TrimSpace(b.AgentID)),
		Generation: b.Generation,
	}
}

// splitGenerateBindingFingerprint returns the normalized request binding for
// receipt hashing: nil (omitted) is distinct from an explicit object.
func splitGenerateBindingFingerprint(b *SplitGenerateBinding) any {
	if b == nil {
		return nil
	}
	return map[string]any{
		"profile_id": b.ProfileID,
		"agent_id":   b.AgentID,
		"generation": b.Generation,
	}
}

// SplitGenerateRequest is the POST /split/batches/{b}/generate body.
type SplitGenerateRequest struct {
	Step    string                `json:"step"`
	RetryOf *int                  `json:"retry_of,omitempty"`
	Binding *SplitGenerateBinding `json:"binding,omitempty"`
}

// SplitCancelRequest is the POST /split/batches/{b}/cancel body.
type SplitCancelRequest struct{}

// SplitConfirmRequest is the POST /split/batches/{b}/confirm body.
type SplitConfirmRequest struct {
	TreeHash     string `json:"tree_hash"`
	SnapshotHash string `json:"snapshot_hash"`
}

// Contract converts the internal record to the split.v1 Batch payload.
func (r SplitBatchRecord) Contract() SplitBatch {
	steps := cloneSplitSteps(r.Steps)
	if steps == nil {
		steps = []SplitStep{}
	}
	nodes := make([]SplitNode, 0, len(r.Nodes))
	for _, node := range r.Nodes {
		nodes = append(nodes, node.SplitNode)
	}
	attempts := make([]SplitAttemptSummary, 0, len(r.Attempts))
	for _, attempt := range r.Attempts {
		var runID *string
		if attempt.RunID != "" {
			id := attempt.RunID
			runID = &id
		}
		var callID *string
		if attempt.CallID != "" {
			id := attempt.CallID
			callID = &id
		}
		attempts = append(attempts, SplitAttemptSummary{
			Step:      attempt.Step,
			Attempt:   attempt.Attempt,
			RunID:     runID,
			CallID:    callID,
			Status:    attempt.Status,
			ErrorCode: attempt.ErrorCode,
		})
	}
	violations := append([]SplitViolation{}, r.Violations...)
	if violations == nil {
		violations = []SplitViolation{}
	}
	var result []SplitResultItem
	if r.Status == SplitBatchStatusCommitted && r.Result != nil {
		result = append([]SplitResultItem{}, r.Result...)
	}
	return SplitBatch{
		ID:              r.ID,
		Rev:             r.Rev,
		Status:          r.Status,
		Executor:        splitExecutorOrDefault(r.Executor),
		Generation:      r.Generation,
		Source:          r.Source,
		SnapshotHash:    r.SnapshotHash,
		Steps:           steps,
		IncludeChildren: r.IncludeChildren,
		Nodes:           nodes,
		Attempts:        attempts,
		Violations:      violations,
		TreeHash:        r.TreeHash,
		Result:          result,
	}
}

// cloneSplitBatchRecord returns a deep copy safe to mutate inside a
// transaction or return to callers.
func cloneSplitBatchRecord(in SplitBatchRecord) SplitBatchRecord {
	out := in
	out.Steps = cloneSplitSteps(in.Steps)
	out.Result = cloneSplitResult(in.Result)
	out.Nodes = make([]SplitNodeRecord, len(in.Nodes))
	for i, node := range in.Nodes {
		out.Nodes[i] = cloneSplitNodeRecord(node)
	}
	out.Attempts = append([]SplitAttemptRecord{}, in.Attempts...)
	out.Violations = append([]SplitViolation{}, in.Violations...)
	if in.ConfirmedAt != nil {
		at := *in.ConfirmedAt
		out.ConfirmedAt = &at
	}
	return out
}

func cloneSplitNodeRecord(in SplitNodeRecord) SplitNodeRecord {
	out := in
	out.SplitNode = cloneSplitNode(in.SplitNode)
	out.OriginalFields = cloneSplitFields(in.OriginalFields)
	out.Diff = cloneSplitJSONMap(in.Diff)
	return out
}

func cloneSplitNode(in SplitNode) SplitNode {
	out := in
	if in.ParentLocalID != nil {
		parent := *in.ParentLocalID
		out.ParentLocalID = &parent
	}
	out.Fields = cloneSplitFields(in.Fields)
	return out
}

func cloneSplitFields(in SplitNodeFields) SplitNodeFields {
	out := in
	if in.Criteria != nil {
		out.Criteria = append([]string{}, in.Criteria...)
	}
	if in.Owner != nil {
		owner := *in.Owner
		out.Owner = &owner
	}
	if in.Followers != nil {
		out.Followers = append([]string{}, in.Followers...)
	}
	if in.SolutionRefs != nil {
		out.SolutionRefs = append([]string{}, in.SolutionRefs...)
	}
	out.Custom = cloneSplitJSONMap(in.Custom)
	return out
}

func cloneSplitJSONMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneSplitJSONValue(v)
	}
	return out
}

func cloneSplitJSONValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, inner := range typed {
			out[k] = cloneSplitJSONValue(inner)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, inner := range typed {
			out[i] = cloneSplitJSONValue(inner)
		}
		return out
	default:
		return v
	}
}

func cloneSplitSteps(in []SplitStep) []SplitStep {
	if in == nil {
		return nil
	}
	out := make([]SplitStep, len(in))
	for i, step := range in {
		out[i] = SplitStep{
			Kind:           step.Kind,
			Generation:     step.Generation,
			Model:          step.Model,
			TemplateDigest: step.TemplateDigest,
			PolicyRev:      step.PolicyRev,
		}
		if step.AgentID != nil {
			id := *step.AgentID
			out[i].AgentID = &id
		}
		if step.ProfileID != nil {
			id := *step.ProfileID
			out[i].ProfileID = &id
		}
	}
	return out
}

func cloneSplitResult(in []SplitResultItem) []SplitResultItem {
	if in == nil {
		return nil
	}
	out := make([]SplitResultItem, len(in))
	for i, item := range in {
		out[i] = item
		if item.ParentID != nil {
			parent := *item.ParentID
			out[i].ParentID = &parent
		}
	}
	return out
}

// splitNodeHashFields is the canonical hash projection of node fields.
type splitNodeHashFields struct {
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	Criteria     []string       `json:"criteria"`
	Type         string         `json:"type"`
	Priority     string         `json:"priority"`
	Owner        *SplitOwner    `json:"owner"`
	Followers    []string       `json:"followers"`
	SolutionRefs []string       `json:"solution_refs"`
	Custom       map[string]any `json:"custom"`
	Comment      string         `json:"comment"`
}

type splitNodeHashEntry struct {
	LocalID       string              `json:"local_id"`
	ParentLocalID *string             `json:"parent_local_id"`
	Kind          string              `json:"kind"`
	Reason        string              `json:"reason"`
	Fields        splitNodeHashFields `json:"fields"`
}

func canonicalSplitNodeHash(nodes []SplitNode) []splitNodeHashEntry {
	entries := make([]splitNodeHashEntry, 0, len(nodes))
	for _, node := range nodes {
		criteria := append([]string{}, node.Fields.Criteria...)
		if criteria == nil {
			criteria = []string{}
		}
		followers := append([]string{}, node.Fields.Followers...)
		if followers == nil {
			followers = []string{}
		}
		refs := append([]string{}, node.Fields.SolutionRefs...)
		if refs == nil {
			refs = []string{}
		}
		custom := cloneSplitJSONMap(node.Fields.Custom)
		if custom == nil {
			custom = map[string]any{}
		}
		var owner *SplitOwner
		if node.Fields.Owner != nil {
			copied := *node.Fields.Owner
			owner = &copied
		}
		entries = append(entries, splitNodeHashEntry{
			LocalID:       node.LocalID,
			ParentLocalID: node.ParentLocalID,
			Kind:          node.Kind,
			Reason:        node.Reason,
			Fields: splitNodeHashFields{
				Title:        node.Fields.Title,
				Description:  node.Fields.Description,
				Criteria:     criteria,
				Type:         node.Fields.Type,
				Priority:     node.Fields.Priority,
				Owner:        owner,
				Followers:    followers,
				SolutionRefs: refs,
				Custom:       custom,
				Comment:      node.Fields.Comment,
			},
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].LocalID < entries[j].LocalID })
	return entries
}

// ComputeSplitTreeHash returns the canonical tree hash of a candidate node
// tree. An empty tree has no hash (blank), matching the committed-batch rule.
func ComputeSplitTreeHash(nodes []SplitNode) string {
	if len(nodes) == 0 {
		return ""
	}
	raw, err := json.Marshal(canonicalSplitNodeHash(nodes))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// orderSplitNodes returns nodes in deterministic topological order: parents
// precede children, ties broken by local_id.
func orderSplitNodes(nodes []SplitNode) []SplitNode {
	if len(nodes) == 0 {
		return []SplitNode{}
	}
	byID := make(map[string]SplitNode, len(nodes))
	for _, node := range nodes {
		byID[node.LocalID] = node
	}
	depth := make(map[string]int, len(nodes))
	for _, node := range nodes {
		d := 1
		seen := map[string]bool{node.LocalID: true}
		cur := node
		for cur.ParentLocalID != nil {
			parent, ok := byID[*cur.ParentLocalID]
			if !ok || seen[parent.LocalID] {
				break
			}
			seen[parent.LocalID] = true
			d++
			cur = parent
		}
		depth[node.LocalID] = d
	}
	out := append([]SplitNode{}, nodes...)
	sort.SliceStable(out, func(i, j int) bool {
		if depth[out[i].LocalID] != depth[out[j].LocalID] {
			return depth[out[i].LocalID] < depth[out[j].LocalID]
		}
		return out[i].LocalID < out[j].LocalID
	})
	return out
}

func splitNodeDepth(node SplitNode, byID map[string]SplitNode) int {
	depth := 1
	seen := map[string]bool{node.LocalID: true}
	cur := node
	for cur.ParentLocalID != nil {
		parent, ok := byID[*cur.ParentLocalID]
		if !ok || seen[parent.LocalID] {
			break
		}
		seen[parent.LocalID] = true
		depth++
		cur = parent
	}
	return depth
}

// splitBatchAppendMode reports whether a batch appends sub-issues under an
// existing story primary issue (steps=[{kind:sub_issue}]).
func splitBatchAppendMode(steps []SplitStep) bool {
	return len(steps) == 1 && steps[0].Kind == SplitKindSubIssue
}

// validateSplitStepsForSource validates a step sequence for a source kind,
// including the story existing-primary append special case.
func validateSplitStepsForSource(sourceKind string, steps []SplitStep, includeChildren bool, existingPrimary *string) *Error {
	if len(steps) > SplitMaxTreeDepth {
		return ErrInvalidField("steps", "steps exceed the maximum split depth")
	}
	for i, step := range steps {
		if err := step.Validate("steps[" + itoa(i) + "]"); err != nil {
			return err
		}
	}
	if existingPrimary != nil {
		if sourceKind != SplitSourceStory {
			return ErrInvalidField("existing_primary_id", "existing_primary_id is only allowed for story sources")
		}
		if !validUUID(*existingPrimary) {
			return ErrInvalidField("existing_primary_id", "existing_primary_id must be a UUID")
		}
		if len(steps) != 1 || steps[0].Kind != SplitKindSubIssue {
			return ErrInvalidField("existing_primary_id", "existing_primary_id requires a single sub_issue step")
		}
		if steps[0].AgentID != nil || steps[0].ProfileID != nil {
			return ErrInvalidField("steps[0].agent_id", "existing primary append requires a manual sub_issue step")
		}
		return nil
	}
	sequence := splitStepKinds(sourceKind)
	for i, step := range steps {
		if i >= len(sequence) || step.Kind != sequence[i] {
			return ErrInvalidField("steps["+itoa(i)+"].kind", "steps must follow the consecutive split layers from the source")
		}
		if step.Kind == SplitKindSubIssue && !includeChildren {
			return ErrInvalidField("include_children", "include_children must be true to include the sub_issue layer")
		}
	}
	return nil
}

func splitSelectedLayerKinds(steps []SplitStep) map[string]int {
	out := make(map[string]int, len(steps))
	for i, step := range steps {
		out[step.Kind] = i
	}
	return out
}

// ValidateSplitTreeStructure rejects malformed candidate trees that cannot be
// normalized or persisted: invalid node fields, duplicate local ids, unknown
// parents, illegal parent/child layers and roots that are not the direct next
// layer of the source.
func ValidateSplitTreeStructure(sourceKind string, existingPrimary *string, nodes []SplitNode) *Error {
	allowedRoot := map[string]bool{}
	switch sourceKind {
	case SplitSourceRequirement:
		allowedRoot[SplitKindEpic] = true
	case SplitSourceEpic:
		allowedRoot[SplitKindStory] = true
	case SplitSourceStory:
		if existingPrimary != nil {
			allowedRoot[SplitKindSubIssue] = true
		} else {
			allowedRoot[SplitKindIssue] = true
		}
	default:
		return ErrInvalidField("source.kind", "source kind must be requirement, epic or story")
	}
	if len(nodes) > SplitMaxNodes {
		return newError(HTTPStatusUnprocessable, CodeInvalidTree, "tree exceeds the 100 node limit", "nodes")
	}
	byID := make(map[string]SplitNode, len(nodes))
	for _, node := range nodes {
		if err := node.Validate(); err != nil {
			return newError(HTTPStatusUnprocessable, CodeInvalidTree, "node "+node.LocalID+": "+err.Message, "nodes")
		}
		if _, exists := byID[node.LocalID]; exists {
			return newError(HTTPStatusUnprocessable, CodeInvalidTree, "duplicate local_id "+node.LocalID, "nodes")
		}
		byID[node.LocalID] = node
		if node.ParentLocalID == nil && !allowedRoot[node.Kind] {
			return newError(HTTPStatusUnprocessable, CodeInvalidTree, "node "+node.LocalID+" root kind is not the direct next layer of the source", "nodes")
		}
	}
	for _, node := range nodes {
		if node.ParentLocalID == nil {
			continue
		}
		parent, ok := byID[*node.ParentLocalID]
		if !ok {
			return newError(HTTPStatusUnprocessable, CodeInvalidTree, "node "+node.LocalID+" has unknown parent "+*node.ParentLocalID, "nodes")
		}
		if !validSplitChild(parent.Kind, node.Kind) {
			return newError(HTTPStatusUnprocessable, CodeInvalidTree, "node "+node.LocalID+" has invalid parent kind "+parent.Kind, "nodes")
		}
	}
	return nil
}

// ComputeSplitTreeViolations evaluates semantic tree completeness against the
// selected layers: each selected layer must be present, every parent of a
// selected deeper layer must have at least one child, and every story must
// carry exactly one primary issue when the issue layer is selected.
func ComputeSplitTreeViolations(sourceKind string, existingPrimary *string, steps []SplitStep, nodes []SplitNode) []SplitViolation {
	violations := make([]SplitViolation, 0)
	if len(nodes) == 0 {
		return violations
	}
	if len(nodes) > SplitMaxNodes {
		violations = append(violations, SplitViolation{Field: "nodes", Code: SplitViolationQuotaExceeded})
	}
	byID := make(map[string]SplitNode, len(nodes))
	for _, node := range nodes {
		byID[node.LocalID] = node
	}
	selected := splitSelectedLayerKinds(steps)
	children := make(map[string][]SplitNode, len(nodes))
	roots := make([]SplitNode, 0)
	for _, node := range nodes {
		if node.ParentLocalID == nil {
			roots = append(roots, node)
		} else {
			children[*node.ParentLocalID] = append(children[*node.ParentLocalID], node)
		}
		if _, ok := selected[node.Kind]; !ok {
			violations = append(violations, SplitViolation{LocalID: node.LocalID, Field: "kind", Code: SplitViolationLayerInvalid})
		}
		if depth := splitNodeDepth(node, byID); depth > SplitMaxTreeDepth {
			violations = append(violations, SplitViolation{LocalID: node.LocalID, Field: "parent_local_id", Code: SplitViolationDepthExceeded})
		}
	}
	if len(steps) == 0 {
		return sortSplitViolations(violations)
	}
	firstKind := steps[0].Kind
	rootCount := 0
	for _, root := range roots {
		if root.Kind == firstKind {
			rootCount++
		}
	}
	switch {
	case firstKind == SplitKindIssue:
		if rootCount == 0 {
			violations = append(violations, SplitViolation{Field: "nodes", Code: SplitViolationMissingPrimary})
		} else if rootCount > 1 {
			violations = append(violations, SplitViolation{Field: "nodes", Code: SplitViolationMultiplePrimary})
		}
	case firstKind == SplitKindSubIssue:
		if rootCount == 0 {
			violations = append(violations, SplitViolation{Field: "nodes", Code: SplitViolationMissingChild})
		}
	default:
		if rootCount == 0 {
			violations = append(violations, SplitViolation{Field: "nodes", Code: SplitViolationMissingLayer})
		}
	}
	for _, node := range nodes {
		stepIndex, ok := selected[node.Kind]
		if !ok || stepIndex+1 >= len(steps) {
			continue
		}
		childKind := steps[stepIndex+1].Kind
		if childKind == SplitKindSubIssue {
			// Sub-issues are optional: the child toggle allows zero or more.
			continue
		}
		count := 0
		for _, child := range children[node.LocalID] {
			if child.Kind == childKind {
				count++
			}
		}
		if childKind == SplitKindIssue {
			switch {
			case count == 0:
				violations = append(violations, SplitViolation{LocalID: node.LocalID, Field: "nodes", Code: SplitViolationMissingPrimary})
			case count > 1:
				violations = append(violations, SplitViolation{LocalID: node.LocalID, Field: "nodes", Code: SplitViolationMultiplePrimary})
			}
			continue
		}
		if count == 0 {
			violations = append(violations, SplitViolation{LocalID: node.LocalID, Field: "nodes", Code: SplitViolationMissingChild})
		}
	}
	return sortSplitViolations(violations)
}

func sortSplitViolations(in []SplitViolation) []SplitViolation {
	out := append([]SplitViolation{}, in...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LocalID != out[j].LocalID {
			return out[i].LocalID < out[j].LocalID
		}
		if out[i].Field != out[j].Field {
			return out[i].Field < out[j].Field
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// splitNormalizeTitle folds whitespace and case for duplicate detection.
func splitNormalizeTitle(title string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(title)), " "))
}

// splitNodeFingerprint hashes the normalized parent, baseline, kind, title and
// acceptance criteria used to detect duplicate objects created by an earlier
// manual flow or split batch.
func splitNodeFingerprint(parentKind, parentID, baselineID, kind string, fields SplitNodeFields) string {
	criteria := make([]string, 0, len(fields.Criteria))
	for _, criterion := range fields.Criteria {
		normalized := splitNormalizeTitle(criterion)
		if normalized != "" {
			criteria = append(criteria, normalized)
		}
	}
	payload := map[string]any{
		"parent_kind": parentKind,
		"parent_id":   parentID,
		"baseline_id": baselineID,
		"kind":        kind,
		"title":       splitNormalizeTitle(fields.Title),
		"criteria":    criteria,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func splitFieldsDiff(original, updated SplitNodeFields) map[string]any {
	before, after := splitFieldsMap(original), splitFieldsMap(updated)
	diff := map[string]any{}
	for key, from := range before {
		to, ok := after[key]
		if !ok || !reflect.DeepEqual(from, to) {
			diff[key] = map[string]any{"from": from, "to": to}
		}
	}
	for key, to := range after {
		if _, ok := before[key]; !ok {
			diff[key] = map[string]any{"from": nil, "to": to}
		}
	}
	return diff
}

func splitFieldsMap(fields SplitNodeFields) map[string]any {
	raw, _ := json.Marshal(fields)
	out := map[string]any{}
	_ = json.Unmarshal(raw, &out)
	return out
}

// splitReceiptRequestHash hashes a canonical request description.
func splitReceiptRequestHash(payload any) string {
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// splitReceiptLockKey builds the transaction advisory lock key that serializes
// concurrent requests sharing one receipt key.
func splitReceiptLockKey(scope Scope, actor, operation, key string) string {
	return "split-receipt:" + string(scope.Kind) + ":" + scope.TenantID + ":" + scope.ScopeKey() + ":" + actor + ":" + operation + ":" + key
}

func splitBatchLockKey(tenantID, batchID string) string {
	return "split-batch:" + tenantID + ":" + batchID
}

func splitMarshalJSON(v any) []byte {
	raw, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return raw
}

func splitErrInvalidTree(message, field string) *Error {
	if field == "" {
		field = "nodes"
	}
	return newError(HTTPStatusUnprocessable, CodeInvalidTree, message, field)
}

func splitErrCommitUnknown() *Error {
	err := newError(500, CodeInternal, "commit result unknown; reload the batch and replay with the same idempotency key", "")
	err.commitUnknown = true
	return err
}

func isSplitCommitUnknown(err *Error) bool {
	return err != nil && err.commitUnknown
}

func splitErrTxNotStarted() *Error {
	err := newError(500, CodeInternal, "internal error", "")
	err.txNotStarted = true
	return err
}

func isSplitTxNotStarted(err *Error) bool {
	return err != nil && err.txNotStarted
}

func splitErrPortUnavailable(kind string) *Error {
	return newError(503, "PORT_UNAVAILABLE", "a required capability is unavailable for "+kind, kind)
}

var _ = fmt.Sprintf
