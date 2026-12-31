package collabv1

import (
	"context"
	"strings"
)

// SplitExternalConfig is the shared external-executor generation state read by
// the split service. The concrete deployment configuration loader belongs to
// the external configuration slice; this contract only exposes the switch,
// monotonic generation and policy revision so every write can fail closed when
// external execution is disabled or unavailable.
type SplitExternalConfig struct {
	Enabled    bool
	Generation int64
	PolicyRev  int64
	// UnavailableReason is set only by the enterprise workspace model policy
	// projection when the tenant model configuration cannot serve external
	// calls. It carries a frozen M1 reason code and never any management field.
	UnavailableReason string
}

// SplitExternalConfigReader loads the current external-executor switch and
// generation for a tenant workspace. A nil reader keeps the service on the
// legacy local executor.
type SplitExternalConfigReader interface {
	LoadSplitExternalConfig(ctx context.Context, tenantID, workspaceID string) (SplitExternalConfig, *Error)
}

// SplitExternalOptions is the external-mode options increment resolved by the
// configuration and eligibility slice. Each step carries only eligible model
// profiles and its optional blocker.
type SplitExternalOptions struct {
	Steps []SplitOptionStep
}

// SplitExternalOptionsProvider resolves external-mode options increments.
type SplitExternalOptionsProvider interface {
	ResolveSplitExternalOptions(ctx context.Context, ident Identity, src *SplitResolvedSource, workspaceCfg SplitWorkspaceConfig, cfg SplitExternalConfig) (SplitExternalOptions, *Error)
}

// SplitExternalBindingRequest asks the configuration slice to revalidate and
// resolve one explicit profile/agent binding for a split step. AgentID may be
// empty during batch creation when the server resolves the configured default
// agent for the profile.
type SplitExternalBindingRequest struct {
	Step       string
	ProfileID  string
	AgentID    string
	Generation int64
}

// SplitExternalBindingResolution is the server-owned binding snapshot stored
// on the batch step, attempt and outbox job.
type SplitExternalBindingResolution struct {
	ProfileID      string
	AgentID        string
	Generation     int64
	Model          string
	TemplateDigest string
	PolicyRev      int64
}

// SplitExternalBindingResolver revalidates profile/agent bindings against the
// current external configuration and resolves their snapshot. Nil keeps
// external profile bindings unavailable with 503 SPLIT_LLM_UNAVAILABLE.
type SplitExternalBindingResolver interface {
	ResolveSplitBinding(ctx context.Context, ident Identity, src *SplitResolvedSource, req SplitExternalBindingRequest) (SplitExternalBindingResolution, *Error)
}

func (s *SplitService) splitExternalConfig(ctx context.Context, scope Scope) (SplitExternalConfig, *Error) {
	if s == nil || s.ExternalConfig == nil {
		return SplitExternalConfig{}, nil
	}
	cfg, err := s.ExternalConfig.LoadSplitExternalConfig(ctx, scope.TenantID, scope.WorkspaceID)
	if err != nil {
		return SplitExternalConfig{}, err
	}
	if !cfg.Enabled {
		return cfg, nil
	}
	if cfg.Generation < 0 || cfg.PolicyRev < 1 {
		return SplitExternalConfig{}, splitErrLLMUnavailable("executor")
	}
	if cfg.Generation < 1 && cfg.UnavailableReason == "" {
		return SplitExternalConfig{}, splitErrLLMUnavailable("executor")
	}
	return cfg, nil
}

func validateSplitExternalResolution(req SplitExternalBindingRequest, res SplitExternalBindingResolution) *Error {
	if strings.TrimSpace(res.ProfileID) == "" || len(res.ProfileID) > 128 {
		return ErrInternal()
	}
	if req.ProfileID != "" && res.ProfileID != req.ProfileID {
		return ErrInternal()
	}
	if req.AgentID != "" && res.AgentID != req.AgentID {
		return ErrInternal()
	}
	if !ValidUUID(res.AgentID) {
		return ErrInternal()
	}
	if res.Generation < 1 || res.Generation != req.Generation {
		return ErrInternal()
	}
	if strings.TrimSpace(res.Model) == "" || len(res.Model) > 128 ||
		strings.TrimSpace(res.TemplateDigest) == "" || len(res.TemplateDigest) > 128 ||
		res.PolicyRev < 1 {
		return ErrInternal()
	}
	return nil
}

func splitApplyStepResolution(step SplitStep, res SplitExternalBindingResolution) SplitStep {
	profileID := res.ProfileID
	agentID := res.AgentID
	return SplitStep{
		Kind:           step.Kind,
		AgentID:        &agentID,
		ProfileID:      &profileID,
		Generation:     res.Generation,
		Model:          res.Model,
		TemplateDigest: res.TemplateDigest,
		PolicyRev:      res.PolicyRev,
	}
}

func splitStepSnapshotMatches(a, b SplitStep) bool {
	if a.Kind != b.Kind || a.Generation != b.Generation || a.Model != b.Model ||
		a.TemplateDigest != b.TemplateDigest || a.PolicyRev != b.PolicyRev {
		return false
	}
	if (a.ProfileID == nil) != (b.ProfileID == nil) || (a.AgentID == nil) != (b.AgentID == nil) {
		return false
	}
	if a.ProfileID != nil && *a.ProfileID != *b.ProfileID {
		return false
	}
	if a.AgentID != nil && *a.AgentID != *b.AgentID {
		return false
	}
	return true
}

func splitStepBindingSnapshot(step SplitStep) map[string]any {
	out := map[string]any{
		"kind":       step.Kind,
		"agent_id":   nil,
		"profile_id": nil,
	}
	if step.AgentID != nil {
		out["agent_id"] = *step.AgentID
	}
	if step.ProfileID != nil {
		out["profile_id"] = *step.ProfileID
	}
	if step.ProfileID != nil {
		out["generation"] = step.Generation
		out["model"] = step.Model
		out["template_digest"] = step.TemplateDigest
		out["policy_rev"] = step.PolicyRev
	}
	return out
}

func (s *SplitService) splitResolveCreateSteps(ctx context.Context, ident Identity, src *SplitResolvedSource, cfg SplitExternalConfig, steps []SplitStep) ([]SplitStep, *Error) {
	out := make([]SplitStep, 0, len(steps))
	for i, step := range steps {
		if step.SplitManual() {
			out = append(out, SplitStep{Kind: step.Kind})
			continue
		}
		if s.ExternalBindings == nil || step.ProfileID == nil {
			return nil, splitErrLLMUnavailable("steps[" + itoa(i) + "].profile_id")
		}
		agentID := ""
		if step.AgentID != nil {
			agentID = *step.AgentID
		}
		req := SplitExternalBindingRequest{
			Step:       step.Kind,
			ProfileID:  *step.ProfileID,
			AgentID:    agentID,
			Generation: cfg.Generation,
		}
		res, err := s.ExternalBindings.ResolveSplitBinding(ctx, ident, src, req)
		if err != nil {
			return nil, err
		}
		if err := validateSplitExternalResolution(req, res); err != nil {
			return nil, err
		}
		out = append(out, splitApplyStepResolution(step, res))
	}
	return out, nil
}

func splitExternalAttemptInputHash(batchID, step string, attempt int, treeHash, snapshotHash string, rec SplitAttemptRecord) string {
	return splitReceiptRequestHash(map[string]any{
		"batch_id":        batchID,
		"step":            step,
		"attempt":         attempt,
		"tree_hash":       treeHash,
		"snapshot_hash":   snapshotHash,
		"executor":        SplitExecutorExternal,
		"profile_id":      rec.ProfileID,
		"generation":      rec.Generation,
		"model":           rec.Model,
		"template_digest": rec.TemplateDigest,
		"policy_rev":      rec.PolicyRev,
	})
}

func splitFindExistingStep(steps []SplitStep, kind string) (SplitStep, bool) {
	for _, step := range steps {
		if step.Kind == kind {
			return step, true
		}
	}
	return SplitStep{}, false
}

// splitMergeTreeSteps preserves server-owned executor binding snapshots on
// tree updates. External binding changes are only accepted through the
// generate endpoint, so a tree edit can keep or clear an existing binding but
// cannot switch profiles, agents or generations.
func (s *SplitService) splitMergeTreeSteps(batch SplitBatchRecord, requested []SplitStep) ([]SplitStep, *Error) {
	executor := splitExecutorOrDefault(batch.Executor)
	out := make([]SplitStep, 0, len(requested))
	for i, step := range requested {
		field := "steps[" + itoa(i) + "]"
		if executor == SplitExecutorLocal {
			if step.ProfileID != nil || step.SplitHasClientSnapshot() {
				return nil, ErrInvalidField(field+".profile_id", "profile_id is only allowed for external executor")
			}
			out = append(out, SplitStep{Kind: step.Kind, AgentID: cloneStringPtr(step.AgentID)})
			continue
		}
		existing, ok := splitFindExistingStep(batch.Steps, step.Kind)
		if !ok || existing.ProfileID == nil {
			if step.ProfileID != nil || step.AgentID != nil || step.SplitHasClientSnapshot() {
				conflict := newError(409, "REV_CONFLICT", "external binding changes require the generate endpoint", field+".profile_id")
				return nil, conflict
			}
			out = append(out, SplitStep{Kind: step.Kind})
			continue
		}
		if step.ProfileID != nil && *step.ProfileID != *existing.ProfileID {
			conflict := newError(409, "REV_CONFLICT", "external binding changes require the generate endpoint", field+".profile_id")
			return nil, conflict
		}
		if step.AgentID != nil && existing.AgentID != nil && *step.AgentID != *existing.AgentID {
			conflict := newError(409, "REV_CONFLICT", "external binding changes require the generate endpoint", field+".agent_id")
			return nil, conflict
		}
		if step.SplitHasClientSnapshot() && (step.Generation != existing.Generation || step.Model != existing.Model ||
			step.TemplateDigest != existing.TemplateDigest || step.PolicyRev != existing.PolicyRev) {
			conflict := newError(409, "REV_CONFLICT", "binding snapshot does not match the current step binding", field+".generation")
			return nil, conflict
		}
		if step.SplitManual() {
			out = append(out, SplitStep{Kind: step.Kind})
			continue
		}
		out = append(out, splitStepSnapshot(existing))
	}
	return out, nil
}

func cloneStringPtr(in *string) *string {
	if in == nil {
		return nil
	}
	v := *in
	return &v
}

func splitStepSnapshot(step SplitStep) SplitStep {
	return SplitStep{
		Kind:           step.Kind,
		AgentID:        cloneStringPtr(step.AgentID),
		ProfileID:      cloneStringPtr(step.ProfileID),
		Generation:     step.Generation,
		Model:          step.Model,
		TemplateDigest: step.TemplateDigest,
		PolicyRev:      step.PolicyRev,
	}
}
