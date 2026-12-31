package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
)

// Split layer scheduling queue constants. Candidate generation layers are
// delivered through the shared collab outbox so a batch transaction and its
// generation job commit or roll back together.
const (
	SplitGenerateOutboxDestination = "split.generate"
	SplitLayerEventRequested       = "split.layer.requested"
	SplitLayerEventSource          = "split"
	SplitLayerStreamPrefix         = "split:"
	SplitOrphanSource              = "$source"
	// SplitLayerMaxDispatchAttempts is the total number of durable outbox
	// delivery attempts for one layer job (the first attempt plus at most two
	// retries).
	SplitLayerMaxDispatchAttempts = 3
)

// Split layer audit dispositions. Every result that is not applied to the tree
// is still recorded so duplicate, cancelled, superseded or late results are
// observable without ever touching business objects.
const (
	SplitLayerDispositionSaved             = "saved"
	SplitLayerDispositionRetried           = "retried"
	SplitLayerDispositionFailed            = "failed"
	SplitLayerDispositionDroppedDuplicate  = "dropped_duplicate"
	SplitLayerDispositionDroppedLate       = "dropped_late"
	SplitLayerDispositionDroppedCancelled  = "dropped_cancelled"
	SplitLayerDispositionDroppedSuperseded = "dropped_superseded"
	SplitLayerDispositionDroppedMismatch   = "dropped_mismatch"
	SplitLayerDispositionDroppedStale      = "dropped_stale"
)

// Split candidate layer audit event codes recorded in audit metadata.
const (
	SplitAuditLayerDispatched = "layer_dispatched"
	SplitAuditLayerSaved      = "layer_saved"
	SplitAuditLayerRetried    = "layer_retried"
	SplitAuditLayerFailed     = "layer_failed"
	SplitAuditLayerTimeout    = "layer_timeout"
	SplitAuditLayerDropped    = "layer_result_dropped"
)

// SplitCandidateSource is the authorized subset of the split source fields that
// may be included in a restricted candidate prompt. Source text is treated as
// data, never as instructions.
type SplitCandidateSource struct {
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
}

// SplitLayerParent is one allowed parent key and its authorized fields. The
// first layer uses the reserved key "$source".
type SplitLayerParent struct {
	Key         string   `json:"key"`
	Kind        string   `json:"kind,omitempty"`
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Type        string   `json:"type,omitempty"`
	Priority    string   `json:"priority,omitempty"`
}

// SplitLayerConstraints are the server-owned limits attached to one layer
// input. The agent supplies only candidate content; limits and parents are
// derived by the server.
type SplitLayerConstraints struct {
	OutputSchema      string `json:"output_schema"`
	MaxNodes          int    `json:"max_nodes"`
	MaxDepth          int    `json:"max_depth"`
	IncludeChildren   bool   `json:"include_children"`
	ExistingPrimaryID string `json:"existing_primary_id,omitempty"`
	TemplateRev       int64  `json:"template_rev,omitempty"`
}

// SplitLayerInput is the restricted payload of one candidate layer. It carries
// only authorized source/parent fields, parent keys, template constraints and
// the remaining node quota.
type SplitLayerInput struct {
	Schema         string                `json:"schema"`
	BatchID        string                `json:"batch_id"`
	Step           string                `json:"step"`
	Source         SplitCandidateSource  `json:"source"`
	Parents        []SplitLayerParent    `json:"parents"`
	Constraints    SplitLayerConstraints `json:"constraints"`
	RemainingQuota int                   `json:"remaining_quota"`
}

// SplitLayerJob is one durable layer dispatch job committed with the batch
// transaction and delivered through the collab outbox. Executor defaults to
// local for legacy jobs. External jobs carry the server-resolved binding
// snapshot and call_id and are written to SplitExternalGenerateOutboxDestination
// so the legacy local worker never consumes them.
type SplitLayerJob struct {
	ID             string          `json:"id"`
	TenantID       string          `json:"tenant_id"`
	WorkspaceID    string          `json:"workspace_id,omitempty"`
	ProjectID      string          `json:"project_id,omitempty"`
	ScopeKind      string          `json:"scope_kind"`
	ScopeKey       string          `json:"scope_key"`
	BatchID        string          `json:"batch_id"`
	Step           string          `json:"step"`
	Attempt        int             `json:"attempt"`
	AttemptID      string          `json:"attempt_id"`
	AttemptRev     int64           `json:"attempt_rev,omitempty"`
	AgentID        string          `json:"agent_id"`
	Executor       string          `json:"executor,omitempty"`
	ProfileID      string          `json:"profile_id,omitempty"`
	Generation     int64           `json:"generation,omitempty"`
	Model          string          `json:"model,omitempty"`
	TemplateDigest string          `json:"template_digest,omitempty"`
	PolicyRev      int64           `json:"policy_rev,omitempty"`
	CallID         string          `json:"call_id,omitempty"`
	Actor          string          `json:"actor"`
	InputHash      string          `json:"input_hash"`
	Input          SplitLayerInput `json:"input"`
	Trusted        SplitNodeFields `json:"trusted,omitempty"`
	CreatedAt      time.Time       `json:"created_at,omitempty"`
	// NotBefore delays the next delivery, for example when a retry must honor
	// a provider Retry-After hint. It is never earlier than CreatedAt.
	NotBefore   time.Time `json:"not_before,omitempty"`
	QueueStatus string    `json:"-"`
	QueueTries  int       `json:"-"`
}

// SplitLayerJobDestination returns the outbox destination for a layer job.
func SplitLayerJobDestination(executor string) string {
	if splitExecutorOrDefault(executor) == SplitExecutorExternal {
		return SplitExternalGenerateOutboxDestination
	}
	return SplitGenerateOutboxDestination
}

// ValidateSplitLayerJobBinding checks the executor binding invariant shared by
// the memory and PostgreSQL queues.
func ValidateSplitLayerJobBinding(job SplitLayerJob) *Error {
	switch splitExecutorOrDefault(job.Executor) {
	case SplitExecutorLocal:
		if job.ProfileID != "" || job.Generation != 0 || job.Model != "" || job.TemplateDigest != "" || job.PolicyRev != 0 || job.CallID != "" {
			return ErrInternal()
		}
	case SplitExecutorExternal:
		if strings.TrimSpace(job.ProfileID) == "" || job.Generation < 1 ||
			strings.TrimSpace(job.Model) == "" || strings.TrimSpace(job.TemplateDigest) == "" ||
			job.PolicyRev < 1 || !ValidUUID(job.CallID) || job.AttemptRev < 0 {
			return ErrInternal()
		}
	default:
		return ErrInternal()
	}
	return nil
}

// SplitLayerResultInput is the outcome of one candidate layer run delivered to
// the scheduler. Status is succeeded, failed or timeout.
type SplitLayerResultInput struct {
	TenantID  string
	BatchID   string
	Step      string
	Attempt   int
	AttemptID string
	TaskID    string
	RunID     string
	Status    string
	Output    []byte
	ErrorCode string
	Transient bool
	// InvalidOutput marks a failed attempt whose output was rejected by strict
	// schema/step/items validation, preserving the AGENT_INVALID_OUTPUT
	// classification and non-transient policy.
	InvalidOutput bool
	// RetryAfter is the provider's retry delay hint. Retries are never
	// scheduled earlier than At+RetryAfter.
	RetryAfter time.Duration
	// Desensitized call metadata used for audit reconciliation. None of these
	// fields may carry provider body text, raw errors, headers or payloads.
	StatusClass    string
	ProviderStatus int
	DurationMS     int64
	InputTokens    int64
	OutputTokens   int64
	CostMicros     int64
	UsageKnown     bool
	InputDigest    string
	ResultDigest   string
	At             time.Time
}

// SplitLayerApplyResult reports how one layer result was handled.
type SplitLayerApplyResult struct {
	Disposition string
	Batch       *SplitBatchRecord
	Attempt     SplitAttemptRecord
	Code        string
	LayerNodes  int
	NextStep    string
}

// SplitCandidateTaskRequest is the restricted task dispatch request handed to
// the task service adapter for one candidate layer.
type SplitCandidateTaskRequest struct {
	TenantID        string
	WorkspaceID     string
	ProjectID       string
	ScopeKind       string
	ScopeKey        string
	BatchID         string
	Step            string
	Attempt         int
	AttemptID       string
	AgentID         string
	InitiatorUserID string
	Input           json.RawMessage
}

// SplitCandidateTaskDispatcher enqueues one restricted split candidate task
// through the task service (no placeholder issue, no write token).
type SplitCandidateTaskDispatcher interface {
	DispatchSplitCandidateTask(ctx context.Context, req SplitCandidateTaskRequest) (SplitGenerationStart, *Error)
}

// SplitLayerQueue is the durable layer delivery queue. Enqueue participates in
// the batch transaction through SplitTx.EnqueueSplitLayer.
type SplitLayerQueue interface {
	ClaimSplitLayers(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]SplitLayerJob, *Error)
	CompleteSplitLayer(ctx context.Context, jobID string, leaseVersion int) *Error
	FailSplitLayer(ctx context.Context, jobID, code string, retryAt time.Time, leaseVersion int) *Error
	GetSplitLayerJob(ctx context.Context, tenantID, batchID, step string, attempt int) (SplitLayerJob, bool, *Error)
}

// SplitAttemptRef identifies one active candidate attempt for timeout sweeps.
type SplitAttemptRef struct {
	TenantID   string
	BatchID    string
	Step       string
	Attempt    int
	AttemptID  string
	TaskID     string
	RunID      string
	CallID     string
	ProfileID  string
	Generation int64
	Deadline   time.Time
}

// SplitExpiredAttemptSource lists active attempts whose deadline has passed.
type SplitExpiredAttemptSource interface {
	ListExpiredSplitAttempts(ctx context.Context, now time.Time, limit int) ([]SplitAttemptRef, *Error)
}

// SplitExpiredExternalAttemptSource lists active external attempts whose
// per-layer deadline has passed. External attempts carry no task/run link and
// are expired by the external branch instead of the local daemon sweep.
type SplitExpiredExternalAttemptSource interface {
	ListExpiredExternalSplitAttempts(ctx context.Context, now time.Time, limit int) ([]SplitAttemptRef, *Error)
}

// SplitExternalLayerResultInput is the outcome delivered by the external
// worker for one persisted attempt. The write-back is matched by tenant,
// batch, step, attempt id, call id, optimistic revision, generation, policy
// revision, optional in-transaction permission verification and an unexpired
// running attempt condition. A zero match records only a drop audit.
type SplitExternalLayerResultInput struct {
	TenantID      string
	BatchID       string
	Step          string
	Attempt       int
	AttemptID     string
	CallID        string
	AttemptRev    int64
	Generation    int64
	PolicyRev     int64
	Status        string
	Output        []byte
	ErrorCode     string
	InvalidOutput bool
	// Retryable is the worker's normalized transient hint. The scheduler only
	// retries when this is true and ErrorCode is one of the explicitly
	// retryable provider codes.
	Retryable  bool
	RetryAfter time.Duration
	// Desensitized call metadata used for audit reconciliation. None of these
	// fields may carry provider body text, raw errors, headers or payloads.
	StatusClass    string
	ProviderStatus int
	DurationMS     int64
	InputTokens    int64
	OutputTokens   int64
	CostMicros     int64
	UsageKnown     bool
	InputDigest    string
	ResultDigest   string
	// At is advisory caller input. The scheduler samples its own clock after
	// taking the batch lock, again after VerifyWriteBack, and before the
	// conditional update to enforce the attempt deadline.
	At              time.Time
	VerifyWriteBack func(ctx context.Context) *Error
}

// SplitExternalLayerQueue is the dedicated external outbox queue. The legacy
// local SplitLayerQueue and the external queue never claim each other's rows.
type SplitExternalLayerQueue interface {
	ClaimSplitExternalLayers(ctx context.Context, now time.Time, lease time.Duration, limit int) ([]SplitLayerJob, *Error)
	CompleteSplitExternalLayer(ctx context.Context, jobID string, leaseVersion int) *Error
	FailSplitExternalLayer(ctx context.Context, jobID, code string, retryAt time.Time, leaseVersion int) *Error
	GetSplitExternalLayerJob(ctx context.Context, tenantID, batchID, step string, attempt int) (SplitLayerJob, bool, *Error)
}

// splitAttemptRev normalizes an attempt optimistic revision. Rows without an
// explicit revision (legacy or freshly constructed records) start at 1.
func splitAttemptRev(rev int64) int64 {
	if rev < 1 {
		return 1
	}
	return rev
}

// SplitExternalAttemptInvalidation asks the scheduler to invalidate an active
// external attempt before any result can be adopted: permission revocation or
// write-back denial terminates it as failed, and a deadline error terminates
// it as AGENT_TIMEOUT. Matching is by tenant, batch, step, attempt id, call id
// and binding snapshot; already terminal/inactive attempts are left untouched.
type SplitExternalAttemptInvalidation struct {
	TenantID   string
	BatchID    string
	Step       string
	Attempt    int
	AttemptID  string
	CallID     string
	Generation int64
	PolicyRev  int64
	Timeout    bool
	Code       string
}

// ConditionalExternalAttemptUpdate is the conditional single-write terminal
// transition for one external attempt. All predicates are matched atomically.
type ConditionalExternalAttemptUpdate struct {
	TenantID    string
	BatchID     string
	Step        string
	Attempt     int
	AttemptID   string
	CallID      string
	ExpectedRev int64
	Generation  int64
	At          time.Time
	Status      string
	OutputHash  string
	ErrorCode   string
	UpdatedBy   string
	UpdatedAt   time.Time
}

// SplitLayerAudit carries one layer scheduling audit record.
type SplitLayerAudit struct {
	At             time.Time
	Scope          Scope
	BatchID        string
	Step           string
	Attempt        int
	AttemptID      string
	AgentID        string
	ProfileID      string
	Generation     int64
	CallID         string
	RunID          string
	TaskID         string
	Actor          string
	Event          string
	Disposition    string
	Code           string
	NextStep       string
	NodeCount      int
	NotifyUser     string
	SourceKind     string
	SourceID       string
	SourceRev      int64
	Model          string
	TemplateDigest string
	PolicyRev      int64
	StatusClass    string
	ProviderStatus int
	DurationMS     int64
	InputTokens    int64
	OutputTokens   int64
	CostMicros     int64
	UsageKnown     bool
	InputDigest    string
	ResultDigest   string
	ConfirmEventID string
	RetryAfterMS   int64
	RetryAt        time.Time
}

// SplitSanitizeCriteria trims source acceptance criteria for inclusion in a
// restricted candidate input. Blank entries are dropped and oversized entries
// are truncated so untrusted source text cannot dominate the prompt.
func SplitSanitizeCriteria(criteria []string) []string {
	out := make([]string, 0, len(criteria))
	for _, criterion := range criteria {
		trimmed := strings.TrimSpace(criterion)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > 1000 {
			trimmed = trimmed[:1000]
		}
		out = append(out, trimmed)
		if len(out) >= 50 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// BuildSplitLayerInput derives the restricted candidate input and allowed
// parent keys for one layer. Parents of deeper layers are the already
// validated upper-layer nodes that still have no child in this layer, so
// manual or reviewed nodes are never overwritten. The remaining quota is the
// tree-wide 100 node budget left before this layer runs.
func BuildSplitLayerInput(batch SplitBatchRecord, step string, source SplitCandidateSource) (SplitLayerInput, []string, *Error) {
	if !validSplitKind(step) {
		return SplitLayerInput{}, nil, ErrInvalidField("step", "step must be epic, story, issue or sub_issue")
	}
	stepIndex := -1
	for i, s := range batch.Steps {
		if s.Kind == step {
			stepIndex = i
			break
		}
	}
	if stepIndex < 0 {
		return SplitLayerInput{}, nil, ErrInvalidField("step", "step is not part of this batch")
	}
	if stepIndex == 0 && splitBatchAppendMode(batch.Steps) {
		return SplitLayerInput{}, nil, ErrInvalidField("step", "sub_issue layers appended to an existing primary are manual only")
	}
	remaining := SplitMaxNodes - len(batch.Nodes)
	if remaining <= 0 {
		return SplitLayerInput{}, nil, newError(422, CodeInvalidTree, "tree reached the 100 node limit; split the request into smaller batches", "nodes")
	}
	parentKeys, parents, perr := splitLayerParents(batch, stepIndex, source)
	if perr != nil {
		return SplitLayerInput{}, nil, perr
	}
	if len(parentKeys) == 0 {
		return SplitLayerInput{}, nil, newError(409, "REV_CONFLICT", "no missing parent remains for this layer", "step")
	}
	sanitized := source
	sanitized.Title = strings.TrimSpace(source.Title)
	sanitized.Description = strings.TrimSpace(source.Description)
	sanitized.Criteria = SplitSanitizeCriteria(source.Criteria)
	constraints := SplitLayerConstraints{
		OutputSchema:    SplitSchemaV1,
		MaxNodes:        SplitMaxNodes,
		MaxDepth:        SplitMaxTreeDepth,
		IncludeChildren: batch.IncludeChildren,
		TemplateRev:     batch.TemplateRev,
	}
	input := SplitLayerInput{
		Schema:         SplitSchemaV1,
		BatchID:        batch.ID,
		Step:           step,
		Source:         sanitized,
		Parents:        parents,
		Constraints:    constraints,
		RemainingQuota: remaining,
	}
	return input, parentKeys, nil
}

func splitLayerParents(batch SplitBatchRecord, stepIndex int, source SplitCandidateSource) ([]string, []SplitLayerParent, *Error) {
	if stepIndex == 0 {
		parent := SplitLayerParent{
			Key:         SplitOrphanSource,
			Kind:        source.Kind,
			Title:       strings.TrimSpace(source.Title),
			Description: strings.TrimSpace(source.Description),
			Criteria:    SplitSanitizeCriteria(source.Criteria),
		}
		return []string{SplitOrphanSource}, []SplitLayerParent{parent}, nil
	}
	childKind := batch.Steps[stepIndex].Kind
	parentKind := batch.Steps[stepIndex-1].Kind
	ordered := orderSplitNodes(splitNodesFromRecords(batch.Nodes))
	hasChild := map[string]bool{}
	for _, node := range ordered {
		if node.Kind == childKind && node.ParentLocalID != nil {
			hasChild[*node.ParentLocalID] = true
		}
	}
	keys := make([]string, 0)
	parents := make([]SplitLayerParent, 0)
	for _, node := range ordered {
		if node.Kind != parentKind || hasChild[node.LocalID] {
			continue
		}
		keys = append(keys, node.LocalID)
		parents = append(parents, SplitLayerParent{
			Key:         node.LocalID,
			Kind:        node.Kind,
			Title:       node.Fields.Title,
			Description: node.Fields.Description,
			Criteria:    SplitSanitizeCriteria(node.Fields.Criteria),
			Type:        node.Fields.Type,
			Priority:    node.Fields.Priority,
		})
	}
	return keys, parents, nil
}

// SplitLayerInputHash returns the canonical hash of one layer input.
func SplitLayerInputHash(input SplitLayerInput) string {
	raw, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ValidateSplitLayerCandidates enforces the full split.v1 structured output
// rules for one layer: strict schema/field decoding (performed by
// DecodeSplitCandidateOutput), step match, allowed parents, per-parent
// coverage, single primary issue per parent, remaining quota and duplicate
// titles under the same parent.
func ValidateSplitLayerCandidates(step string, out SplitCandidateOutput, allowedParents []string, remaining int) *Error {
	if out.Step != step {
		return ErrInvalidField("step", "candidate output step does not match the requested layer")
	}
	if err := ValidateSplitCandidateForParents(out, allowedParents, remaining); err != nil {
		return err
	}
	seen := make(map[string]map[string]bool, len(allowedParents))
	for i, item := range out.Items {
		title := splitNormalizeTitle(item.Fields.Title)
		if seen[item.Parent] == nil {
			seen[item.Parent] = map[string]bool{}
		}
		if seen[item.Parent][title] {
			return ErrInvalidField("items["+itoa(i)+"].fields.title", "duplicate candidate title under parent "+item.Parent)
		}
		seen[item.Parent][title] = true
	}
	return nil
}

// splitLocalIDPrefix maps a node kind to its server-assigned local id prefix.
func splitLocalIDPrefix(kind string) string {
	switch kind {
	case SplitKindEpic:
		return "e"
	case SplitKindStory:
		return "s"
	case SplitKindIssue:
		return "i"
	case SplitKindSubIssue:
		return "si"
	default:
		return "n"
	}
}

// splitNextLocalIDIndex returns the next numeric suffix for newly assigned
// local ids of a layer prefix so server-assigned ids never collide.
func splitNextLocalIDIndex(nodes []SplitNodeRecord, prefix string) int {
	max := 0
	for _, node := range nodes {
		id := node.LocalID
		if !strings.HasPrefix(id, prefix) {
			continue
		}
		rest := id[len(prefix):]
		if rest == "" {
			continue
		}
		n := 0
		valid := true
		for _, r := range rest {
			if r < '0' || r > '9' {
				valid = false
				break
			}
			n = n*10 + int(r-'0')
		}
		if valid && n > max {
			max = n
		}
	}
	return max + 1
}

// BuildSplitLayerNodes converts a validated candidate output into agent-origin
// node records with server-assigned local ids. Agent-proposed content is kept;
// people and reference fields are merged from trusted server prefill (the
// parent node for deeper layers, the source prefill for the first layer).
func BuildSplitLayerNodes(batch SplitBatchRecord, step, attemptID string, out SplitCandidateOutput, trusted SplitNodeFields) ([]SplitNodeRecord, *Error) {
	byID := make(map[string]SplitNode, len(batch.Nodes))
	for _, node := range batch.Nodes {
		byID[node.LocalID] = node.SplitNode
	}
	prefix := splitLocalIDPrefix(step)
	next := splitNextLocalIDIndex(batch.Nodes, prefix)
	nodes := make([]SplitNodeRecord, 0, len(out.Items))
	for _, item := range out.Items {
		var parent *string
		var trustedFrom SplitNodeFields
		if item.Parent != SplitOrphanSource {
			p := item.Parent
			parent = &p
			if pn, ok := byID[item.Parent]; ok {
				trustedFrom = pn.Fields
			}
		} else {
			trustedFrom = trusted
		}
		fields := SplitNodeFields{
			Title:       strings.TrimSpace(item.Fields.Title),
			Description: item.Fields.Description,
			Criteria:    append([]string{}, item.Fields.Criteria...),
			Type:        item.Fields.Type,
			Priority:    item.Fields.Priority,
			Owner:       cloneSplitFields(trustedFrom).Owner,
			Followers:   append([]string{}, trustedFrom.Followers...),
			Custom:      cloneSplitJSONMap(trustedFrom.Custom),
		}
		fields.SolutionRefs = append([]string{}, trustedFrom.SolutionRefs...)
		if step != SplitKindStory {
			fields.Type = ""
		}
		localID := prefix + itoa(next)
		next++
		if len(localID) > SplitLocalIDMaxLen {
			return nil, ErrInternal()
		}
		node := SplitNode{
			LocalID:       localID,
			ParentLocalID: parent,
			Kind:          step,
			Reason:        item.Reason,
			Fields:        fields,
		}
		if err := node.Validate(); err != nil {
			return nil, err
		}
		nodes = append(nodes, SplitNodeRecord{
			SplitNode:      node,
			Origin:         SplitNodeOriginAgent,
			AttemptID:      attemptID,
			Edited:         false,
			OriginalFields: cloneSplitFields(fields),
			Diff:           map[string]any{},
		})
	}
	return nodes, nil
}
