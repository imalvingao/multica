package collabv1

import (
	"context"
	"strings"
	"sync"

	"github.com/multica-ai/multica/server/internal/collab/shared"
)

type gateConfigKey struct {
	scope Scope
	reqID string
	stage string
	role  string
}

// GateConfigRegistry is a concurrency-safe trusted server-side gate config
// source. The template/gate domain populates entries from its authoritative
// configuration; HTTP callers never write to it. ResolveGateConfig returns the
// zero GateConfig (not exempt, no mode override, default gate.vote action)
// when no trusted configuration exists for the requested key.
type GateConfigRegistry struct {
	mu      sync.RWMutex
	entries map[gateConfigKey]GateConfig
}

func NewGateConfigRegistry() *GateConfigRegistry {
	return &GateConfigRegistry{entries: map[gateConfigKey]GateConfig{}}
}

// SetGateConfig installs or replaces the trusted configuration for one
// requirement stage role. Invalid scope, identifiers or config values are
// rejected so misconfiguration cannot widen resolution.
func (r *GateConfigRegistry) SetGateConfig(scope Scope, reqID, stage, role string, cfg GateConfig) *Error {
	if r == nil {
		return ErrInternal()
	}
	if aerr := scope.Validate(); aerr != nil {
		return aerr
	}
	if _, aerr := parseUUIDField("req", reqID); aerr != nil {
		return aerr
	}
	stage = strings.TrimSpace(stage)
	if stage == "" {
		return ErrInvalidField("stage", "stage is required")
	}
	role, aerr := normalizeRole(role)
	if aerr != nil {
		return aerr
	}
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode != "" && !shared.ValidBindingMode(mode) {
		return ErrInvalidField("mode", "mode must be all, any, sequential or primary")
	}
	cfg.Mode = mode
	if cfg.Action != "" && !isResolutionAction(cfg.Action) {
		return ErrInvalidField("action", "action must be gate.vote, acceptance.decide, acceptance.user_confirm or baseline.confirm")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries[gateConfigKey{scope: scope, reqID: reqID, stage: stage, role: role}] = cfg
	return nil
}

// ResolveGateConfig implements GateConfigReader using only trusted entries.
func (r *GateConfigRegistry) ResolveGateConfig(_ context.Context, scope Scope, reqID, stage, role string) (GateConfig, *Error) {
	if r == nil {
		return GateConfig{}, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg, ok := r.entries[gateConfigKey{scope: scope, reqID: reqID, stage: strings.TrimSpace(stage), role: strings.TrimSpace(role)}]
	if !ok {
		return GateConfig{}, nil
	}
	return cfg, nil
}
