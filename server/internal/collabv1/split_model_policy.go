package collabv1

import (
	"context"
	"sync"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

// SplitWorkspaceModelPolicy is the enterprise tenant model configuration
// projected for one workspace: explicit workspace choices, the tenant's
// enterprise default profiles, availability and the workspace-scoped policy
// revision. It is the seam between the model API configuration (choices and
// tenant defaults) and the split.v1 options/binding projection.
type SplitWorkspaceModelPolicy struct {
	// Available is false when the tenant model API configuration cannot serve
	// external calls (missing, disabled, rotation pending, no secret, permit
	// denied or invalid defaults). UnavailableReason then carries the frozen
	// M1 reason code and is safe to expose to business users.
	Available         bool
	UnavailableReason string
	// Choices maps a split step to the profile explicitly selected by this
	// workspace. A present key restricts the step to that profile and never
	// falls back to the enterprise default when the choice is invalid.
	Choices map[string]string
	// EnterpriseDefaults maps a split step to the tenant default profile.
	EnterpriseDefaults map[string]string
	ChoiceRev          int64
	// PolicyRev is the workspace-scoped split policy revision derived from
	// ChoiceRev. Changing workspace A's choices never changes workspace B's
	// policy revision.
	PolicyRev int64
}

// Clone returns a defensive copy of the projection.
func (p SplitWorkspaceModelPolicy) Clone() SplitWorkspaceModelPolicy {
	out := p
	out.Choices = cloneStringMap(p.Choices)
	out.EnterpriseDefaults = cloneStringMap(p.EnterpriseDefaults)
	return out
}

// SplitWorkspaceModelPolicyLoader resolves the enterprise workspace model
// policy for the split options and binding paths. It is optional on the
// external adapter: nil keeps the legacy deployment-wide behavior.
type SplitWorkspaceModelPolicyLoader interface {
	LoadSplitWorkspaceModelPolicy(ctx context.Context, tenantID, workspaceID string) (SplitWorkspaceModelPolicy, *Error)
}

// MemorySplitWorkspaceModelPolicyLoader is a concurrency-safe in-memory policy
// loader for tests and contract harnesses.
type MemorySplitWorkspaceModelPolicyLoader struct {
	mu       sync.RWMutex
	policies map[string]SplitWorkspaceModelPolicy
}

// NewMemorySplitWorkspaceModelPolicyLoader builds an empty memory loader.
func NewMemorySplitWorkspaceModelPolicyLoader() *MemorySplitWorkspaceModelPolicyLoader {
	return &MemorySplitWorkspaceModelPolicyLoader{policies: map[string]SplitWorkspaceModelPolicy{}}
}

// SetPolicy seeds or replaces the policy for one workspace.
func (l *MemorySplitWorkspaceModelPolicyLoader) SetPolicy(tenantID, workspaceID string, policy SplitWorkspaceModelPolicy) {
	if l == nil {
		return
	}
	l.mu.Lock()
	l.policies[splitWorkspaceConfigKey(tenantID, workspaceID)] = policy.Clone()
	l.mu.Unlock()
}

// LoadSplitWorkspaceModelPolicy implements SplitWorkspaceModelPolicyLoader.
func (l *MemorySplitWorkspaceModelPolicyLoader) LoadSplitWorkspaceModelPolicy(_ context.Context, tenantID, workspaceID string) (SplitWorkspaceModelPolicy, *Error) {
	if l == nil {
		return SplitWorkspaceModelPolicy{}, ErrInternal()
	}
	l.mu.RLock()
	policy, ok := l.policies[splitWorkspaceConfigKey(tenantID, workspaceID)]
	l.mu.RUnlock()
	if !ok {
		// No explicitly seeded policy behaves like a missing tenant model
		// configuration: fail closed with the frozen MISSING reason.
		return SplitWorkspaceModelPolicy{UnavailableReason: "MISSING", PolicyRev: 1}, nil
	}
	return policy.Clone(), nil
}

// modelPolicy loads the optional enterprise projection. A nil loader returns
// (nil, nil) so the adapter keeps its legacy behavior.
func (a *SplitExternalConfigAdapter) modelPolicy(ctx context.Context, tenantID, workspaceID string) (*SplitWorkspaceModelPolicy, *Error) {
	if a == nil || a.ModelPolicy == nil {
		return nil, nil
	}
	policy, err := a.ModelPolicy.LoadSplitWorkspaceModelPolicy(ctx, tenantID, workspaceID)
	if err != nil {
		return nil, err
	}
	if policy.ChoiceRev < 0 {
		policy.ChoiceRev = 0
	}
	if policy.PolicyRev < 1 {
		policy.PolicyRev = 1
	}
	if policy.Choices == nil {
		policy.Choices = map[string]string{}
	}
	if policy.EnterpriseDefaults == nil {
		policy.EnterpriseDefaults = map[string]string{}
	}
	return &policy, nil
}

// UsesWorkspaceModelPolicy reports whether this adapter projects the
// enterprise workspace model policy. Generate paths use it to re-resolve the
// persisted binding snapshot against the current choices so a deleted or
// replaced choice can never be used for a new generation.
func (a *SplitExternalConfigAdapter) UsesWorkspaceModelPolicy() bool {
	return a != nil && (a.ModelPolicy != nil || a.TenantResolver != nil)
}

// splitExternalPolicyRev returns the policy revision that external bindings
// and send revalidation must match for this adapter. In enterprise projection
// mode it is the workspace-scoped policy revision; in legacy mode it stays the
// shared state revision.
func splitExternalPolicyRev(policy *SplitWorkspaceModelPolicy, state splitllm.SharedState) int64 {
	if policy != nil {
		if policy.PolicyRev >= 1 {
			return policy.PolicyRev
		}
		return 1
	}
	return state.Rev
}
