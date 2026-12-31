package collabv1

import (
	"errors"
	"os"
	"sort"
	"strings"
)

const (
	// EnvSplitProtectedAgentIDs carries the comma-separated stable ids of the
	// protected dispatch-prohibited Agents. It is deployment-controlled and
	// independent from editable workspace split_config exclusions.
	EnvSplitProtectedAgentIDs = "MULTICA_SPLIT_PROTECTED_AGENT_IDS"
	// EnvSplitProtectedGroupIDs carries the comma-separated stable ids of the
	// protected dispatch-prohibited Squads/groups.
	EnvSplitProtectedGroupIDs = "MULTICA_SPLIT_PROTECTED_GROUP_IDS"
)

// SplitProtectedTargets are the stable platform ids that must never be used as
// external split bindings or dispatch targets. They are separate from the
// workspace-editable split_config ban lists and cannot be cleared through
// workspace settings.
type SplitProtectedTargets struct {
	AgentIDs []string
	GroupIDs []string
}

// LoadSplitProtectedTargetsFromEnv reads the fixed protected ids from the
// deployment-controlled environment. Missing or malformed ids fail closed so
// external execution cannot start without the stable exclusions.
func LoadSplitProtectedTargetsFromEnv() (SplitProtectedTargets, error) {
	return ParseSplitProtectedTargets(os.Getenv(EnvSplitProtectedAgentIDs), os.Getenv(EnvSplitProtectedGroupIDs))
}

// ParseSplitProtectedTargets strictly parses and validates the controlled
// protected target lists. At least two distinct protected Agent ids and one
// protected Squad/group id are required.
func ParseSplitProtectedTargets(agentRaw, groupRaw string) (SplitProtectedTargets, error) {
	agents, err := parseProtectedUUIDList(agentRaw)
	if err != nil {
		return SplitProtectedTargets{}, errors.New("split protected targets: invalid protected agent id")
	}
	groups, err := parseProtectedUUIDList(groupRaw)
	if err != nil {
		return SplitProtectedTargets{}, errors.New("split protected targets: invalid protected squad id")
	}
	if len(agents) < 2 {
		return SplitProtectedTargets{}, errors.New("split protected targets: two or more protected agent ids are required")
	}
	if len(groups) < 1 {
		return SplitProtectedTargets{}, errors.New("split protected targets: at least one protected squad id is required")
	}
	return SplitProtectedTargets{AgentIDs: agents, GroupIDs: groups}, nil
}

func parseProtectedUUIDList(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}, nil
	}
	seen := map[string]bool{}
	out := make([]string, 0, 2)
	for _, part := range strings.Split(trimmed, ",") {
		id := strings.ToLower(strings.TrimSpace(part))
		if !ValidUUID(id) {
			return nil, errors.New("invalid id")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	sort.Strings(out)
	return out, nil
}

func splitProtectedTargetsReady(agentIDs, groupIDs []string) bool {
	if len(agentIDs) < 2 || len(groupIDs) < 1 {
		return false
	}
	for _, list := range [][]string{agentIDs, groupIDs} {
		for _, id := range list {
			if !ValidUUID(strings.ToLower(strings.TrimSpace(id))) {
				return false
			}
		}
	}
	return true
}
