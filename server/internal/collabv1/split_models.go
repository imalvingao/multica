package collabv1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Split contract v1 (ARC-MUL-372). Kinds and stages of the one-click split
// flow from a requirement to epics, stories and the Multica main issue.

const (
	SplitSourceRequirement = "requirement"
	SplitSourceEpic        = "epic"
	SplitSourceStory       = "story"

	SplitKindEpic     = "epic"
	SplitKindStory    = "story"
	SplitKindIssue    = "issue"
	SplitKindSubIssue = "sub_issue"

	SplitStatusDraft      = "draft"
	SplitStatusGenerating = "generating"
	SplitStatusReview     = "review"
	SplitStatusFailed     = "failed"
	SplitStatusCommitted  = "committed"

	SplitOriginManual = "manual"
	SplitOriginAgent  = "agent"

	SplitAttemptQueued     = "queued"
	SplitAttemptRunning    = "running"
	SplitAttemptSucceeded  = "succeeded"
	SplitAttemptFailed     = "failed"
	SplitAttemptCancelled  = "cancelled"
	SplitAttemptSuperseded = "superseded"

	SplitStoryTypeUser    = "user_story"
	SplitStoryTypeEnabler = "enabler_story"

	splitMaxNodes      = 100
	splitMaxDepth      = 4
	splitMaxTreeBytes  = 1 << 20
	splitMaxTitleBytes = 4000
	splitMaxDescBytes  = 20000
	splitMaxCriteria   = 200
	splitMaxCriterion  = 4000
	splitMaxCustomSize = 65536
	splitMaxCommentLen = 4000
)

var splitLocalIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// SplitSourceRef identifies the upstream object of a batch.
type SplitSourceRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Rev  int64  `json:"rev"`
}

// SplitStep requests one generation layer. A nil AgentID means manual
// prefill: generation pauses at that layer.
type SplitStep struct {
	Kind    string  `json:"kind"`
	AgentID *string `json:"agent_id"`
}

// SplitStepView is the options view of an available layer.
type SplitStepView struct {
	Kind           string  `json:"kind"`
	DefaultAgentID *string `json:"default_agent_id"`
	ManualAllowed  bool    `json:"manual_allowed"`
}

// SplitActorRef is an owner suggestion (user or agent).
type SplitActorRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// SplitNodeFields holds the user-editable candidate fields.
type SplitNodeFields struct {
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	Criteria     []string       `json:"criteria"`
	Type         string         `json:"type"`
	Priority     string         `json:"priority"`
	Owner        *SplitActorRef `json:"owner"`
	Followers    []string       `json:"followers"`
	SolutionRefs []string       `json:"solution_refs"`
	Custom       map[string]any `json:"custom"`
	Comment      string         `json:"comment,omitempty"`
}

// SplitNode is one candidate object in a batch tree.
type SplitNode struct {
	LocalID       string          `json:"local_id"`
	ParentLocalID *string         `json:"parent_local_id"`
	Kind          string          `json:"kind"`
	Fields        SplitNodeFields `json:"fields"`
	Reason        string          `json:"reason"`
	Origin        string          `json:"origin"`
	AttemptID     string          `json:"attempt_id,omitempty"`
	Edited        bool            `json:"edited"`
	TargetID      *string         `json:"target_id,omitempty"`
}

// SplitAttemptView is the public attempt row of a batch.
type SplitAttemptView struct {
	Step      string  `json:"step"`
	Attempt   int     `json:"attempt"`
	RunID     *string `json:"run_id"`
	Status    string  `json:"status"`
	ErrorCode string  `json:"error_code,omitempty"`
}

// SplitAttempt is the persisted attempt record.
type SplitAttempt struct {
	BatchID    string
	TenantID   string
	Step       string
	Attempt    int
	AgentID    string
	TaskID     string
	RunID      string
	InputHash  string
	OutputHash string
	Status     string
	Deadline   *time.Time
	ErrorCode  string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// SplitViolation localizes one validation failure in the candidate tree.
type SplitViolation struct {
	LocalID string `json:"local_id"`
	Field   string `json:"field"`
	Code    string `json:"code"`
}

// SplitResultItem is one committed object reference.
type SplitResultItem struct {
	LocalID  string  `json:"local_id"`
	Kind     string  `json:"kind"`
	ID       string  `json:"id"`
	Code     string  `json:"code"`
	ParentID *string `json:"parent_id"`
}

// SplitBlocker explains why an entry is not allowed.
type SplitBlocker struct {
	Code  string `json:"code"`
	Field string `json:"field,omitempty"`
}

// SplitExisting is an already linked downstream object.
type SplitExisting struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Title string `json:"title"`
}

// SplitBatch is the persisted batch aggregate.
type SplitBatch struct {
	ID                string
	TenantID          string
	Scope             Scope
	Source            SplitSourceRef
	BaselineID        string
	TemplateRev       int64
	SnapshotHash      string
	Snapshot          SplitSnapshot
	Steps             []SplitStep
	IncludeChildren   bool
	ExistingPrimaryID string
	Status            string
	Rev               int64
	TreeHash          string
	ActorKind         string
	ActorID           string
	ConfirmedBy       string
	ConfirmedAt       *time.Time
	Result            []SplitResultItem
	Nodes             []SplitNode
	Attempts          []SplitAttempt
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// SplitSnapshot freezes the source context captured when the batch opened so
// confirmation can revalidate the same baseline, revision and policy.
type SplitSnapshot struct {
	SourceKind   string            `json:"source_kind"`
	SourceID     string            `json:"source_id"`
	SourceRev    int64             `json:"source_rev"`
	BaselineID   string            `json:"baseline_id,omitempty"`
	BaselineNo   string            `json:"baseline_no,omitempty"`
	TemplateRev  int64             `json:"template_rev,omitempty"`
	PolicyRev    int64             `json:"policy_rev,omitempty"`
	Title        string            `json:"title,omitempty"`
	Code         string            `json:"code,omitempty"`
	Ancestors    map[string]string `json:"ancestors,omitempty"`
	SolutionRefs []string          `json:"solution_refs,omitempty"`
}

// SplitBatchView is the HTTP representation of a batch.
type SplitBatchView struct {
	ID                string             `json:"id"`
	Rev               int64              `json:"rev"`
	Status            string             `json:"status"`
	Source            SplitSourceRef     `json:"source"`
	SnapshotHash      string             `json:"snapshot_hash"`
	Steps             []SplitStep        `json:"steps"`
	IncludeChildren   bool               `json:"include_children"`
	ExistingPrimaryID *string            `json:"existing_primary_id,omitempty"`
	Nodes             []SplitNode        `json:"nodes"`
	Attempts          []SplitAttemptView `json:"attempts"`
	Violations        []SplitViolation   `json:"violations"`
	TreeHash          string             `json:"tree_hash"`
	Result            []SplitResultItem  `json:"result"`
}

// SplitOptionsView is the eligibility and prefill response.
type SplitOptionsView struct {
	Allowed           bool            `json:"allowed"`
	Blockers          []SplitBlocker  `json:"blockers"`
	SourceRev         int64           `json:"source_rev"`
	BaselineID        string          `json:"baseline_id,omitempty"`
	SnapshotHash      string          `json:"snapshot_hash"`
	Steps             []SplitStepView `json:"steps"`
	Prefill           SplitNodeFields `json:"prefill"`
	Existing          []SplitExisting `json:"existing"`
	PolicyRev         int64           `json:"policy_rev"`
	ExistingPrimaryID string          `json:"existing_primary_id,omitempty"`
	Notes             []string        `json:"notes,omitempty"`
}

// SplitTraceNode is one node of the bidirectional trace graph.
type SplitTraceNode struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Code   string `json:"code"`
	Title  string `json:"title"`
	Rev    int64  `json:"rev"`
	Status string `json:"status"`
	URL    string `json:"url"`
}

// SplitTraceEdge is one edge between trace nodes.
type SplitTraceEdge struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Type    string `json:"type"`
	Primary bool   `json:"primary"`
}

// SplitTraceProgress is the read-only roll-up shown on a trace response.
type SplitTraceProgress struct {
	Value      string `json:"value"`
	UpdatedAt  string `json:"updated_at"`
	SyncStatus string `json:"sync_status"`
}

// SplitTraceView is the trace response.
type SplitTraceView struct {
	Nodes      []SplitTraceNode    `json:"nodes"`
	Edges      []SplitTraceEdge    `json:"edges"`
	Progress   *SplitTraceProgress `json:"progress"`
	NextCursor string              `json:"next_cursor"`
}

// SplitOrigin is one created-object origin record for fingerprint detection.
type SplitOrigin struct {
	ID          string
	TenantID    string
	Scope       Scope
	ParentKind  string
	ParentID    string
	BaselineID  string
	Kind        string
	Fingerprint string
	TargetID    string
	BatchID     string
	LocalID     string
	CreatedAt   time.Time
}

// splitStepChain returns the allowed next layers for a source kind.
func splitStepChain(sourceKind string) []string {
	switch sourceKind {
	case SplitSourceRequirement:
		return []string{SplitKindEpic, SplitKindStory, SplitKindIssue}
	case SplitSourceEpic:
		return []string{SplitKindStory, SplitKindIssue}
	case SplitSourceStory:
		return []string{SplitKindIssue}
	default:
		return nil
	}
}

// splitChildKind returns the kind that may hang under parentKind.
func splitChildKind(sourceKind, parentKind string) string {
	chain := splitStepChain(sourceKind)
	if len(chain) == 0 {
		return ""
	}
	if parentKind == "" {
		return chain[0]
	}
	for i, kind := range chain {
		if kind == parentKind && i+1 < len(chain) {
			return chain[i+1]
		}
	}
	if parentKind == SplitKindIssue {
		return SplitKindSubIssue
	}
	return ""
}

func validSplitKind(kind string) bool {
	switch kind {
	case SplitKindEpic, SplitKindStory, SplitKindIssue, SplitKindSubIssue:
		return true
	}
	return false
}

func validSourceKind(kind string) bool {
	switch kind {
	case SplitSourceRequirement, SplitSourceEpic, SplitSourceStory:
		return true
	}
	return false
}

// normalizeSplitNodeFields validates and canonicalizes candidate fields for a
// node of the given kind.
func normalizeSplitNodeFields(kind string, in SplitNodeFields) (SplitNodeFields, *Error) {
	out := SplitNodeFields{
		Title:        strings.TrimSpace(in.Title),
		Description:  strings.TrimSpace(in.Description),
		Criteria:     make([]string, 0, len(in.Criteria)),
		Type:         strings.TrimSpace(in.Type),
		Priority:     strings.TrimSpace(in.Priority),
		Followers:    []string{},
		SolutionRefs: []string{},
		Custom:       map[string]any{},
		Comment:      strings.TrimSpace(in.Comment),
	}
	if out.Title == "" {
		return out, ErrInvalidField("title", "title is required")
	}
	if len(out.Title) > splitMaxTitleBytes {
		return out, ErrInvalidField("title", "title must be at most 4000 characters")
	}
	if len(out.Description) > splitMaxDescBytes {
		return out, ErrInvalidField("description", "description must be at most 20000 characters")
	}
	if len(in.Criteria) > splitMaxCriteria {
		return out, ErrInvalidField("criteria", "criteria must have at most 200 items")
	}
	for _, c := range in.Criteria {
		item := strings.TrimSpace(c)
		if item == "" {
			return out, ErrInvalidField("criteria", "criteria items must not be empty")
		}
		if len(item) > splitMaxCriterion {
			return out, ErrInvalidField("criteria", "criteria items must be at most 4000 characters")
		}
		out.Criteria = append(out.Criteria, item)
	}
	switch kind {
	case SplitKindStory:
		if out.Type == "" {
			out.Type = SplitStoryTypeUser
		}
		if out.Type != SplitStoryTypeUser && out.Type != SplitStoryTypeEnabler {
			return out, ErrInvalidField("type", "type must be user_story or enabler_story")
		}
	default:
		if out.Type != "" {
			return out, ErrInvalidField("type", "type is only allowed on story nodes")
		}
	}
	if len(out.Priority) > 32 {
		return out, ErrInvalidField("priority", "priority must be at most 32 characters")
	}
	if in.Owner != nil {
		owner := &SplitActorRef{Type: strings.TrimSpace(in.Owner.Type), ID: strings.TrimSpace(in.Owner.ID)}
		if owner.Type != "user" && owner.Type != "agent" {
			return out, ErrInvalidField("owner", "owner type must be user or agent")
		}
		if !ValidUUID(owner.ID) || strings.ToLower(owner.ID) != owner.ID {
			return out, ErrInvalidField("owner", "owner id must be a canonical UUID")
		}
		out.Owner = owner
	}
	if len(in.Followers) > 100 {
		return out, ErrInvalidField("followers", "followers must have at most 100 entries")
	}
	for _, f := range in.Followers {
		id := strings.TrimSpace(f)
		if !ValidUUID(id) || strings.ToLower(id) != id {
			return out, ErrInvalidField("followers", "followers must be canonical UUIDs")
		}
		out.Followers = append(out.Followers, id)
	}
	if len(in.SolutionRefs) > 100 {
		return out, ErrInvalidField("solution_refs", "solution_refs must have at most 100 entries")
	}
	for _, s := range in.SolutionRefs {
		id := strings.TrimSpace(s)
		if !ValidUUID(id) || strings.ToLower(id) != id {
			return out, ErrInvalidField("solution_refs", "solution_refs must be canonical UUIDs")
		}
		out.SolutionRefs = append(out.SolutionRefs, id)
	}
	if len(in.Custom) > 0 {
		raw, err := json.Marshal(in.Custom)
		if err != nil {
			return out, ErrInvalidField("custom", "custom must be a JSON object")
		}
		if len(raw) > splitMaxCustomSize {
			return out, ErrInvalidField("custom", "custom must be at most 64 KiB")
		}
		out.Custom = in.Custom
	}
	if len(out.Comment) > splitMaxCommentLen {
		return out, ErrInvalidField("comment", "comment must be at most 4000 characters")
	}
	return out, nil
}

// normalizeSplitNode validates one node's identity and fields.
func normalizeSplitNode(sourceKind string, node SplitNode, index int) (SplitNode, *Error) {
	node.LocalID = strings.TrimSpace(node.LocalID)
	if node.LocalID == "" {
		node.LocalID = defaultSplitLocalID(node.Kind, index)
	}
	if !splitLocalIDRe.MatchString(node.LocalID) {
		return node, ErrInvalidField("local_id", "local_id must match ^[A-Za-z0-9_-]{1,64}$")
	}
	node.Kind = strings.TrimSpace(node.Kind)
	if !validSplitKind(node.Kind) {
		return node, ErrInvalidField("kind", "kind must be epic, story, issue or sub_issue")
	}
	if !splitKindAllowedForSource(sourceKind, node.Kind) {
		return node, ErrInvalidField("kind", "kind is not allowed for this source")
	}
	if node.ParentLocalID != nil {
		parent := strings.TrimSpace(*node.ParentLocalID)
		if parent == "" {
			node.ParentLocalID = nil
		} else {
			node.ParentLocalID = &parent
		}
	}
	origin := strings.TrimSpace(node.Origin)
	if origin == "" {
		origin = SplitOriginManual
	}
	if origin != SplitOriginManual && origin != SplitOriginAgent {
		return node, ErrInvalidField("origin", "origin must be manual or agent")
	}
	node.Origin = origin
	node.Reason = strings.TrimSpace(node.Reason)
	if len(node.Reason) > splitMaxCriterion {
		return node, ErrInvalidField("reason", "reason must be at most 4000 characters")
	}
	fields, err := normalizeSplitNodeFields(node.Kind, node.Fields)
	if err != nil {
		return node, err
	}
	node.Fields = fields
	return node, nil
}

func splitKindAllowedForSource(sourceKind, kind string) bool {
	switch sourceKind {
	case SplitSourceRequirement:
		return kind == SplitKindEpic || kind == SplitKindStory || kind == SplitKindIssue
	case SplitSourceEpic:
		return kind == SplitKindStory || kind == SplitKindIssue
	case SplitSourceStory:
		return kind == SplitKindIssue || kind == SplitKindSubIssue
	}
	return false
}

func defaultSplitLocalID(kind string, index int) string {
	prefix := map[string]string{
		SplitKindEpic:     "e",
		SplitKindStory:    "s",
		SplitKindIssue:    "i",
		SplitKindSubIssue: "si",
	}[kind]
	if prefix == "" {
		prefix = "n"
	}
	return prefix + itoa(index+1)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// validateSplitSteps ensures steps are contiguous in the source chain.
func validateSplitSteps(sourceKind string, steps []SplitStep, existingPrimaryID string) ([]SplitStep, *Error) {
	chain := splitStepChain(sourceKind)
	if sourceKind == SplitSourceStory && existingPrimaryID != "" {
		if len(steps) != 1 || steps[0].Kind != SplitKindSubIssue || steps[0].AgentID != nil {
			return nil, ErrInvalidField("steps", "appending to an existing primary issue requires steps=[{kind:sub_issue,agent_id:null}]")
		}
		return []SplitStep{{Kind: SplitKindSubIssue}}, nil
	}
	if len(steps) > len(chain) {
		return nil, ErrInvalidField("steps", "too many steps for this source")
	}
	out := make([]SplitStep, 0, len(steps))
	for i, step := range steps {
		kind := strings.TrimSpace(step.Kind)
		if i >= len(chain) || kind != chain[i] {
			return nil, ErrInvalidField("steps", "steps must be contiguous from the next layer")
		}
		var agentID *string
		if step.AgentID != nil {
			id := strings.TrimSpace(*step.AgentID)
			if id != "" {
				if !ValidUUID(id) || strings.ToLower(id) != id {
					return nil, ErrInvalidField("steps", "agent_id must be a canonical UUID or null")
				}
				agentID = &id
			}
		}
		out = append(out, SplitStep{Kind: kind, AgentID: agentID})
	}
	if len(out) == 0 {
		return nil, ErrInvalidField("steps", "at least one step is required")
	}
	return out, nil
}

// ValidateSplitTree checks structure and bounds of a candidate tree. It
// returns violations rather than a single error so the UI can localize them.
func ValidateSplitTree(sourceKind string, nodes []SplitNode, includeChildren bool, existingPrimaryID string) []SplitViolation {
	violations := []SplitViolation{}
	if len(nodes) > splitMaxNodes {
		violations = append(violations, SplitViolation{LocalID: "", Field: "nodes", Code: "too_many_nodes"})
	}
	byID := make(map[string]SplitNode, len(nodes))
	for _, n := range nodes {
		if _, dup := byID[n.LocalID]; dup {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "local_id", Code: "duplicate_local_id"})
		}
		byID[n.LocalID] = n
	}
	chain := splitStepChain(sourceKind)
	chainIndex := map[string]int{}
	for i, k := range chain {
		chainIndex[k] = i
	}
	for _, n := range nodes {
		if strings.TrimSpace(n.Fields.Title) == "" {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "title", Code: "required"})
		}
		if n.Kind == SplitKindSubIssue && !includeChildren {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "sub_issue_not_allowed"})
		}
		depth := 1
		if n.ParentLocalID == nil || *n.ParentLocalID == "" {
			if existingPrimaryID != "" {
				if n.Kind != SplitKindSubIssue {
					violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "existing_primary_requires_sub_issue"})
				}
				continue
			}
			want := ""
			if len(chain) > 0 {
				want = chain[0]
			}
			if n.Kind != want {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "root_kind_mismatch"})
			}
			continue
		}
		parent, ok := byID[*n.ParentLocalID]
		if !ok {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "parent_local_id", Code: "parent_not_found"})
			continue
		}
		wantChild := ""
		if n.Kind == SplitKindSubIssue {
			if parent.Kind != SplitKindIssue {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "sub_issue_parent_must_be_issue"})
			}
		} else {
			if idx, ok := chainIndex[parent.Kind]; ok && idx+1 < len(chain) {
				wantChild = chain[idx+1]
			}
			if n.Kind != wantChild {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "child_kind_mismatch"})
			}
			if n.Kind == SplitKindIssue && existingPrimaryID != "" {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "primary_issue_already_exists"})
			}
		}
		cur := parent
		seen := map[string]bool{n.LocalID: true}
		for cur.ParentLocalID != nil && *cur.ParentLocalID != "" {
			if seen[cur.LocalID] {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "parent_local_id", Code: "cycle"})
				break
			}
			seen[cur.LocalID] = true
			next, ok := byID[*cur.ParentLocalID]
			if !ok {
				violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "parent_local_id", Code: "parent_not_found"})
				break
			}
			cur = next
			depth++
		}
		if depth > splitMaxDepth {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "parent_local_id", Code: "too_deep"})
		}
	}
	// A story may only own one primary issue in a batch.
	primaryByStory := map[string]int{}
	for _, n := range nodes {
		if n.Kind == SplitKindIssue && n.ParentLocalID != nil {
			primaryByStory[*n.ParentLocalID]++
		}
	}
	for _, n := range nodes {
		if n.Kind == SplitKindStory && primaryByStory[n.LocalID] > 1 {
			violations = append(violations, SplitViolation{LocalID: n.LocalID, Field: "kind", Code: "multiple_primary_issues"})
		}
	}
	return violations
}

// SplitTreeHash computes the canonical hash over the editable tree parts.
func SplitTreeHash(nodes []SplitNode, steps []SplitStep, includeChildren bool, existingPrimaryID string) string {
	sorted := append([]SplitNode(nil), nodes...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].LocalID < sorted[j].LocalID })
	type canonNode struct {
		LocalID       string          `json:"local_id"`
		ParentLocalID *string         `json:"parent_local_id"`
		Kind          string          `json:"kind"`
		Fields        SplitNodeFields `json:"fields"`
		Reason        string          `json:"reason"`
		Origin        string          `json:"origin"`
		Edited        bool            `json:"edited"`
	}
	canon := struct {
		Nodes             []canonNode `json:"nodes"`
		Steps             []SplitStep `json:"steps"`
		IncludeChildren   bool        `json:"include_children"`
		ExistingPrimaryID string      `json:"existing_primary_id"`
	}{Steps: append([]SplitStep{}, steps...), IncludeChildren: includeChildren, ExistingPrimaryID: existingPrimaryID}
	for _, n := range sorted {
		canon.Nodes = append(canon.Nodes, canonNode{
			LocalID: n.LocalID, ParentLocalID: n.ParentLocalID, Kind: n.Kind,
			Fields: n.Fields, Reason: n.Reason, Origin: n.Origin, Edited: n.Edited,
		})
	}
	raw, _ := json.Marshal(canon)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// SplitFingerprint hashes the normalized title and acceptance content so
// duplicate creation under the same parent and baseline is detected.
func SplitFingerprint(kind string, fields SplitNodeFields) string {
	h := sha256.New()
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(strings.ToLower(strings.TrimSpace(fields.Title))))
	h.Write([]byte{0})
	for _, c := range fields.Criteria {
		h.Write([]byte(strings.ToLower(strings.TrimSpace(c))))
		h.Write([]byte{1})
	}
	if kind == SplitKindStory {
		h.Write([]byte{0})
		h.Write([]byte(fields.Type))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// splitNodeView ensures JSON arrays serialize as [] instead of null.
func normalizeSplitNodeSlices(nodes []SplitNode) []SplitNode {
	for i := range nodes {
		if nodes[i].Fields.Criteria == nil {
			nodes[i].Fields.Criteria = []string{}
		}
		if nodes[i].Fields.Followers == nil {
			nodes[i].Fields.Followers = []string{}
		}
		if nodes[i].Fields.SolutionRefs == nil {
			nodes[i].Fields.SolutionRefs = []string{}
		}
		if nodes[i].Fields.Custom == nil {
			nodes[i].Fields.Custom = map[string]any{}
		}
	}
	return nodes
}

// View renders a batch for the HTTP contract.
func (b SplitBatch) View() SplitBatchView {
	view := SplitBatchView{
		ID: b.ID, Rev: b.Rev, Status: b.Status, Source: b.Source,
		SnapshotHash: b.SnapshotHash, Steps: append([]SplitStep{}, b.Steps...),
		IncludeChildren: b.IncludeChildren,
		Nodes:           normalizeSplitNodeSlices(append([]SplitNode{}, b.Nodes...)),
		Violations:      []SplitViolation{}, Result: []SplitResultItem{},
		TreeHash: b.TreeHash, Attempts: []SplitAttemptView{},
	}
	if view.Steps == nil {
		view.Steps = []SplitStep{}
	}
	if b.ExistingPrimaryID != "" {
		id := b.ExistingPrimaryID
		view.ExistingPrimaryID = &id
	}
	for _, a := range b.Attempts {
		av := SplitAttemptView{Step: a.Step, Attempt: a.Attempt, Status: a.Status, ErrorCode: a.ErrorCode}
		if a.RunID != "" {
			run := a.RunID
			av.RunID = &run
		}
		view.Attempts = append(view.Attempts, av)
	}
	if b.Result != nil {
		view.Result = b.Result
	}
	return view
}

// SplitSourceContext is the trusted upstream context loaded by a source port.
type SplitSourceContext struct {
	Kind              string
	ID                string
	Rev               int64
	Scope             Scope
	Title             string
	Code              string
	BaselineID        string
	BaselineNo        string
	TemplateRev       int64
	PolicyRev         int64
	Policy            SplitPolicyConfig
	Ancestors         map[string]string
	SolutionRefs      []string
	Prefill           SplitNodeFields
	Allowed           bool
	Blockers          []SplitBlocker
	Existing          []SplitExisting
	ExistingPrimaryID string
	SnapshotHash      string
	Archived          bool
}

// SplitAgentSummary is one selectable agent from the authorized directory.
type SplitAgentSummary struct {
	ID   string
	Name string
}

// errSplitNotFound is a convenience wrapper for hidden cross-tenant ids.
func errSplitNotFound(field string) *Error {
	err := ErrNotFound()
	if field != "" {
		err.Field = field
	}
	return err
}

// errSplitBaselineRequired matches contract 422 BASELINE_REQUIRED.
func errSplitBaselineRequired(field string) *Error {
	return newError(http.StatusUnprocessableEntity, CodeBaselineRequired, "baseline must be confirmed", field)
}

// errSplitBaselineChanged matches contract 409 BASELINE_CHANGED.
func errSplitBaselineChanged(field string) *Error {
	return newError(http.StatusConflict, "BASELINE_CHANGED", "baseline changed; refresh and review again", field)
}

// errSplitInvalidTree matches contract 422 INVALID_TREE.
func errSplitInvalidTree(msg string) *Error {
	return newError(http.StatusUnprocessableEntity, "INVALID_TREE", msg, "")
}

// errSplitRoleUnmapped matches contract 422 ROLE_UNMAPPED.
func errSplitRoleUnmapped(field string) *Error {
	return newError(http.StatusUnprocessableEntity, CodeRoleUnmapped, "required role is unmapped", field)
}

// errSplitPortUnavailable matches contract 503 PORT_UNAVAILABLE.
func errSplitPortUnavailable(field string) *Error {
	return newError(http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "capability is not available", field)
}

// errSplitAlreadyLinked matches contract 409 ALREADY_LINKED.
func errSplitAlreadyLinked(existingID string) *Error {
	err := newError(http.StatusConflict, "ALREADY_LINKED", "resource is already linked", "")
	if existingID != "" {
		err.Message = "resource is already linked: " + existingID
	}
	return err
}

// errSplitKeyReused matches contract 409 KEY_REUSED.
func errSplitKeyReused() *Error {
	return newError(http.StatusConflict, "KEY_REUSED", "idempotency key was reused with a different payload", HeaderIdempotencyKey)
}

// errSplitHandoverPending matches contract 409 HANDOVER_PENDING.
func errSplitHandoverPending(field string) *Error {
	return newError(http.StatusConflict, "HANDOVER_PENDING", "handover is pending", field)
}
