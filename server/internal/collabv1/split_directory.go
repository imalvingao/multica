package collabv1

import (
	"context"
	"sort"
	"strings"
	"sync"
)

// SplitAgentCandidate describes one existing platform Agent as seen by the
// split directory. It intentionally carries only the facts needed to decide
// workspace visibility, restricted-task run capability and group exclusion.
type SplitAgentCandidate struct {
	ID                string
	Name              string
	TenantID          string
	WorkspaceID       string
	ScopeType         string
	ScopeID           string
	LifecycleStatus   string
	Archived          bool
	Visibility        string
	OwnerID           string
	ManagerUserID     string
	RestrictedCapable bool
	GroupIDs          []string
}

// Clone returns a defensive copy of the candidate.
func (c SplitAgentCandidate) Clone() SplitAgentCandidate {
	c.GroupIDs = append([]string{}, c.GroupIDs...)
	return c
}

// SplitAgentDirectory lists workspace Agents for the split candidate picker.
// Implementations must return all Agents of the tenant workspace (including
// tenant-scoped Agents) without applying caller visibility or run capability;
// FilterSplitAgents and the guard apply those filters on the server side.
type SplitAgentDirectory interface {
	ListSplitAgents(ctx context.Context, tenantID, workspaceID string) ([]SplitAgentCandidate, *Error)
}

// SplitAgentCapabilityChecker is the run-capability port owned by the
// restricted-task runner slice. Returning false removes the Agent from the
// eligible directory even when the Agent record is otherwise active.
type SplitAgentCapabilityChecker interface {
	SupportsRestrictedTask(ctx context.Context, agent SplitAgentCandidate) (bool, *Error)
}

// SplitDirectoryFilter describes one server-side directory query.
type SplitDirectoryFilter struct {
	TenantID        string
	WorkspaceID     string
	ViewerID        string
	ProjectID       string // source project scope, empty for workspace/tenant sources
	StrictWorkspace bool   // require candidate.WorkspaceID to equal WorkspaceID (no tenant cross-workspace listing)
	BannedAgentIDs  []string
	BannedGroupIDs  []string
}

// FilterSplitAgents applies the split.v1 directory rules:
//   - same tenant and workspace (tenant-scoped Agents are already listed)
//   - active lifecycle, not archived
//   - workspace-visible (private only for the owner or manager; personal
//     Agents are never workspace-visible)
//   - supports restricted tasks
//   - excludes banned Agents, banned groups, and every group that contains a
//     banned Agent
//
// The returned slice is deduplicated and sorted by name then id so default
// Agent selection and API responses are deterministic.
func FilterSplitAgents(ctx context.Context, candidates []SplitAgentCandidate, filter SplitDirectoryFilter, capability SplitAgentCapabilityChecker) ([]SplitAgentCandidate, *Error) {
	bannedAgents := map[string]bool{}
	for _, id := range filter.BannedAgentIDs {
		if strings.TrimSpace(id) != "" {
			bannedAgents[strings.TrimSpace(id)] = true
		}
	}
	bannedGroups := map[string]bool{}
	for _, id := range filter.BannedGroupIDs {
		if strings.TrimSpace(id) != "" {
			bannedGroups[strings.TrimSpace(id)] = true
		}
	}
	// Any group that contains a banned Agent is banned as a whole.
	for _, candidate := range candidates {
		if !bannedAgents[candidate.ID] {
			continue
		}
		for _, groupID := range candidate.GroupIDs {
			if strings.TrimSpace(groupID) != "" {
				bannedGroups[strings.TrimSpace(groupID)] = true
			}
		}
	}

	viewer := strings.TrimSpace(filter.ViewerID)
	out := make([]SplitAgentCandidate, 0, len(candidates))
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if candidate.ID == "" || seen[candidate.ID] {
			continue
		}
		if candidate.TenantID != filter.TenantID {
			continue
		}
		scopeType := strings.TrimSpace(candidate.ScopeType)
		if candidate.WorkspaceID != filter.WorkspaceID {
			if filter.StrictWorkspace || scopeType != "tenant" {
				continue
			}
		}
		if candidate.Archived || candidate.LifecycleStatus != "active" {
			continue
		}
		switch scopeType {
		case "", "tenant", "workspace":
		case "project":
			if filter.ProjectID == "" || candidate.ScopeID != filter.ProjectID {
				continue
			}
		default:
			// personal Agents and unknown scopes are not workspace candidates.
			continue
		}
		switch strings.TrimSpace(candidate.Visibility) {
		case "", "workspace", "public":
		case "private":
			if viewer == "" || (candidate.OwnerID != viewer && candidate.ManagerUserID != viewer) {
				continue
			}
		default:
			continue
		}
		if bannedAgents[candidate.ID] {
			continue
		}
		groupBanned := false
		for _, groupID := range candidate.GroupIDs {
			if bannedGroups[strings.TrimSpace(groupID)] {
				groupBanned = true
				break
			}
		}
		if groupBanned {
			continue
		}
		capable := candidate.RestrictedCapable
		if capability != nil {
			ok, err := capability.SupportsRestrictedTask(ctx, candidate)
			if err != nil {
				return nil, err
			}
			capable = ok
		}
		if !capable {
			continue
		}
		seen[candidate.ID] = true
		out = append(out, candidate.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// FindSplitAgent returns the eligible candidate with the given id.
func FindSplitAgent(eligible []SplitAgentCandidate, agentID string) (SplitAgentCandidate, bool) {
	for _, candidate := range eligible {
		if candidate.ID == agentID {
			return candidate, true
		}
	}
	return SplitAgentCandidate{}, false
}

// MemorySplitAgentDirectory is a concurrency-safe in-memory SplitAgentDirectory
// for tests and the contract harness.
type MemorySplitAgentDirectory struct {
	mu     sync.RWMutex
	agents []SplitAgentCandidate
	byID   map[string]int
}

func NewMemorySplitAgentDirectory() *MemorySplitAgentDirectory {
	return &MemorySplitAgentDirectory{byID: map[string]int{}}
}

// AddAgent inserts or replaces one candidate by id.
func (d *MemorySplitAgentDirectory) AddAgent(candidate SplitAgentCandidate) {
	if d == nil || candidate.ID == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if idx, ok := d.byID[candidate.ID]; ok {
		d.agents[idx] = candidate.Clone()
		return
	}
	d.byID[candidate.ID] = len(d.agents)
	d.agents = append(d.agents, candidate.Clone())
}

func (d *MemorySplitAgentDirectory) ListSplitAgents(_ context.Context, tenantID, workspaceID string) ([]SplitAgentCandidate, *Error) {
	if d == nil {
		return []SplitAgentCandidate{}, nil
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	out := make([]SplitAgentCandidate, 0, len(d.agents))
	for _, candidate := range d.agents {
		if candidate.TenantID != tenantID {
			continue
		}
		if candidate.WorkspaceID == workspaceID || candidate.ScopeType == "tenant" {
			out = append(out, candidate.Clone())
		}
	}
	return out, nil
}

var _ SplitAgentDirectory = (*MemorySplitAgentDirectory)(nil)
