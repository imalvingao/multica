package collabv1

import (
	"encoding/json"
	"strings"
)

// SplitPolicyConfig is the per-template status roll-up policy of split.v1.
// The zero config is normalized to the contract defaults before use.
type SplitPolicyConfig struct {
	Enabled           bool               `json:"enabled"`
	Agents            map[string]*string `json:"agents"`
	StoryToEpic       map[string]string  `json:"story_to_epic"`
	EpicToRequirement map[string]string  `json:"epic_to_requirement"`
}

// DefaultSplitPolicy returns a fresh copy of the contract default policy.
func DefaultSplitPolicy() SplitPolicyConfig {
	return SplitPolicyConfig{
		Enabled: true,
		Agents: map[string]*string{
			SplitKindEpic:  nil,
			SplitKindStory: nil,
			SplitKindIssue: nil,
		},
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

// normalizeSplitPolicy fills omitted collections with default mappings and
// validates state slugs and agent references.
func normalizeSplitPolicy(in SplitPolicyConfig) (SplitPolicyConfig, *Error) {
	def := DefaultSplitPolicy()
	out := SplitPolicyConfig{Enabled: in.Enabled}
	out.Agents = map[string]*string{}
	for _, kind := range []string{SplitKindEpic, SplitKindStory, SplitKindIssue} {
		if in.Agents == nil {
			out.Agents[kind] = nil
			continue
		}
		agent, ok := in.Agents[kind]
		if !ok || agent == nil {
			out.Agents[kind] = nil
			continue
		}
		id := strings.TrimSpace(*agent)
		if id == "" {
			out.Agents[kind] = nil
			continue
		}
		if !ValidUUID(id) || strings.ToLower(id) != id {
			return out, ErrInvalidField("agents."+kind, "agent id must be a canonical UUID or null")
		}
		copyID := id
		out.Agents[kind] = &copyID
	}
	if in.StoryToEpic == nil {
		out.StoryToEpic = def.StoryToEpic
	} else {
		out.StoryToEpic = map[string]string{}
		for k, v := range in.StoryToEpic {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			if !configSlugRe.MatchString(key) || !configSlugRe.MatchString(val) {
				return out, ErrInvalidField("story_to_epic", "state mapping keys and values must match ^[a-z][a-z0-9_-]{0,63}$")
			}
			out.StoryToEpic[key] = val
		}
	}
	if in.EpicToRequirement == nil {
		out.EpicToRequirement = def.EpicToRequirement
	} else {
		out.EpicToRequirement = map[string]string{}
		for k, v := range in.EpicToRequirement {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			if !configSlugRe.MatchString(key) || !configSlugRe.MatchString(val) {
				return out, ErrInvalidField("epic_to_requirement", "state mapping keys and values must match ^[a-z][a-z0-9_-]{0,63}$")
			}
			out.EpicToRequirement[key] = val
		}
	}
	if len(out.StoryToEpic) > 100 || len(out.EpicToRequirement) > 100 {
		return out, ErrInvalidField("config", "state mappings must have at most 100 entries")
	}
	return out, nil
}

// cloneSplitPolicy returns a deep copy safe for concurrent readers.
func cloneSplitPolicy(in SplitPolicyConfig) SplitPolicyConfig {
	out := in
	out.Agents = make(map[string]*string, len(in.Agents))
	for k, v := range in.Agents {
		if v == nil {
			out.Agents[k] = nil
			continue
		}
		c := *v
		out.Agents[k] = &c
	}
	out.StoryToEpic = make(map[string]string, len(in.StoryToEpic))
	for k, v := range in.StoryToEpic {
		out.StoryToEpic[k] = v
	}
	out.EpicToRequirement = make(map[string]string, len(in.EpicToRequirement))
	for k, v := range in.EpicToRequirement {
		out.EpicToRequirement[k] = v
	}
	return out
}

// mapSplitState maps a child state through a mapping table. The boolean is
// false when the source state is not mapped, which keeps the target unchanged.
func mapSplitState(table map[string]string, state string) (string, bool) {
	if len(table) == 0 {
		return "", false
	}
	mapped, ok := table[strings.TrimSpace(state)]
	if !ok || mapped == "" {
		return "", false
	}
	return mapped, true
}

func splitInitialState(state string) bool {
	switch state {
	case "draft", "todo", "pending", "planned", "new":
		return true
	}
	return false
}

// rollupSplitStates aggregates mapped child states. Any blocked wins, then all
// done, then all initial, otherwise active. An empty set has no roll-up.
func rollupSplitStates(states []string, initial string) (string, bool) {
	if len(states) == 0 {
		return "", false
	}
	blocked := false
	allDone := true
	allInitial := true
	for _, s := range states {
		if s == "blocked" {
			blocked = true
		}
		if s != "done" {
			allDone = false
		}
		if !splitInitialState(s) {
			allInitial = false
		}
	}
	if blocked {
		return "blocked", true
	}
	if allDone {
		return "done", true
	}
	if allInitial {
		return initial, true
	}
	return "active", true
}

// splitPolicyJSON encodes the policy for persistence.
func splitPolicyJSON(cfg SplitPolicyConfig) ([]byte, error) {
	return json.Marshal(cfg)
}

// decodeSplitPolicy reads a persisted policy, applying defaults when empty.
func decodeSplitPolicy(raw []byte) (SplitPolicyConfig, *Error) {
	if len(raw) == 0 {
		return DefaultSplitPolicy(), nil
	}
	var cfg SplitPolicyConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return DefaultSplitPolicy(), ErrInternal()
	}
	normalized, err := normalizeSplitPolicy(cfg)
	if err != nil {
		return DefaultSplitPolicy(), err
	}
	return normalized, nil
}
