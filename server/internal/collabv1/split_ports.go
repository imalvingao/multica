package collabv1

import (
	"context"
	"encoding/json"
)

// SplitSourcePort loads the upstream requirement, epic or story together with
// its eligibility blockers, trusted prefill and existing downstream links.
type SplitSourcePort interface {
	Load(ctx context.Context, id Identity, kind, sourceID string) (SplitSourceContext, *Error)
}

// SplitCommitRequest carries everything the commit port needs to write one
// confirmed batch. The port assigns target IDs and returns them in tree order.
type SplitCommitRequest struct {
	Identity Identity
	Batch    SplitBatch
	Nodes    []SplitNode
	Scope    Scope
}

// SplitCommitPort writes the confirmed candidate tree into the research domain
// in one transaction and links every created object back to its source.
type SplitCommitPort interface {
	// IssueSupported reports whether issue and sub_issue nodes can be created
	// transactionally. When false the service rejects issue commits with
	// PORT_UNAVAILABLE and reports the disabled layer in options.
	IssueSupported() bool
	Commit(ctx context.Context, req SplitCommitRequest) ([]SplitResultItem, *Error)
}

// SplitAgentRequest is the isolated input handed to a restricted agent run for
// one layer of the tree.
type SplitAgentRequest struct {
	Identity  Identity
	Batch     SplitBatch
	Scope     Scope
	Step      string
	Attempt   int
	AgentID   string
	Parents   []SplitNode
	Existing  []SplitNode
	Remaining int
}

// SplitAgentItem is one candidate item returned by an agent run.
type SplitAgentItem struct {
	Parent string          `json:"parent"`
	Fields SplitNodeFields `json:"fields"`
	Reason string          `json:"reason"`
}

// SplitAgentOutput is the strict split.v1 generation envelope.
type SplitAgentOutput struct {
	Schema string           `json:"schema"`
	Step   string           `json:"step"`
	Items  []SplitAgentItem `json:"items"`
}

// ValidateSplitAgentOutput checks the strict output envelope and the item
// boundaries before the service merges results into the candidate tree.
func ValidateSplitAgentOutput(step string, out SplitAgentOutput, allowedParents map[string]bool, maxItems int) *Error {
	if out.Schema != "split.v1" {
		return newError(422, "AGENT_INVALID_OUTPUT", "agent output schema must be split.v1", "schema")
	}
	if out.Step != step {
		return newError(422, "AGENT_INVALID_OUTPUT", "agent output step does not match the requested step", "step")
	}
	if len(out.Items) == 0 {
		return newError(422, "AGENT_INVALID_OUTPUT", "agent output must not be empty", "items")
	}
	if maxItems > 0 && len(out.Items) > maxItems {
		return newError(422, "AGENT_INVALID_OUTPUT", "agent output exceeds the remaining node quota", "items")
	}
	seen := map[string]bool{}
	covered := map[string]bool{}
	for _, item := range out.Items {
		if !allowedParents[item.Parent] {
			return newError(422, "AGENT_INVALID_OUTPUT", "agent output references an unknown parent", "parent")
		}
		covered[item.Parent] = true
		key := item.Parent + "\x00" + item.Fields.Title + "\x00" + item.Fields.Type
		if seen[key] {
			return newError(422, "AGENT_INVALID_OUTPUT", "agent output contains duplicate items", "items")
		}
		seen[key] = true
	}
	for parent := range allowedParents {
		if !covered[parent] {
			return newError(422, "AGENT_INVALID_OUTPUT", "every requested parent requires at least one item", "items")
		}
	}
	return nil
}

// SplitAgentPort runs one restricted candidate generation layer.
type SplitAgentPort interface {
	Available() bool
	DefaultAgent(ctx context.Context, id Identity, scope Scope, step string, policy SplitPolicyConfig) *string
	Generate(ctx context.Context, req SplitAgentRequest) (SplitAgentOutput, *Error)
}

// SplitTracePort reads the bidirectional trace graph for one object.
type SplitTracePort interface {
	Trace(ctx context.Context, ident Identity, kind, resourceID, cursor string, limit int) (SplitTraceView, *Error)
}

// SplitReceiptView is the stored response shape for idempotent replay.
type SplitReceiptView struct {
	BatchID string
	Status  int
	Body    json.RawMessage
}
