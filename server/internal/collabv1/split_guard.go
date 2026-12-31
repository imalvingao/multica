package collabv1

import (
	"context"
	"net/http"
)

// SplitIssueProjectGuard is the optional issue-project permission hook owned by
// the issue binding slice. When present, it verifies the caller may create or
// link an issue in the target project without widening the source scope.
type SplitIssueProjectGuard interface {
	AuthorizeIssueTarget(ctx context.Context, ident Identity, source SplitResolvedSource, projectID string) *Error
}

// SplitWriteInput bundles the facts a split write guard needs before any state
// can change. The source must come from SplitEligibilityResolver.
type SplitWriteInput struct {
	Source               *SplitResolvedSource
	Steps                []SplitStep
	Nodes                []SplitNode
	RequestedScope       Scope
	ExpectedSourceRev    int64
	ExpectedBaselineID   string
	ExpectedSnapshotHash string
	ExistingPrimaryID    *string
	IssueSupported       bool
	IssueProjectID       string
	Operation            string
}

// SplitGuard enforces split.v1 read/write authorization, initiator-only draft
// mutation and the counterexample cases required by AC7. All denials are
// audited; cross-tenant and hidden objects are rejected through the shared
// Authorizer so responses carry no object information.
type SplitGuard struct {
	Authz         *Authorizer
	Resolver      *SplitEligibilityResolver
	Directory     SplitAgentDirectory
	Capability    SplitAgentCapabilityChecker
	Config        SplitWorkspaceConfigReader
	IssueProjects SplitIssueProjectGuard
	BannedAgents  []string
	BannedGroups  []string
}

func splitSourceReadPermission(kind string) Permission {
	switch kind {
	case SplitSourceRequirement:
		return PermRequirementRead
	case SplitSourceEpic:
		return PermEpicRead
	case SplitSourceStory:
		return PermStoryRead
	default:
		return PermStoryRead
	}
}

func splitTargetPermission(kind string) Permission {
	switch kind {
	case SplitKindEpic:
		return PermEpicCreate
	case SplitKindStory:
		return PermStoryCreate
	case SplitKindIssue, SplitKindSubIssue:
		return PermStoryDispatch
	default:
		return PermStoryUpdate
	}
}

func splitTargetReadPermission(kind string) Permission {
	switch kind {
	case SplitKindEpic:
		return PermEpicRead
	case SplitKindStory:
		return PermStoryRead
	default:
		return PermStoryRead
	}
}

func splitSourceResourceMeta(src *SplitResolvedSource) *ResourceMeta {
	if src == nil {
		return nil
	}
	return &ResourceMeta{
		ID:      src.ID,
		Kind:    src.Kind,
		Subtype: src.Kind,
		Scope:   src.Scope,
		State:   src.State,
		Rev:     src.Rev,
	}
}

func splitBatchResourceMeta(scope Scope, batchID string, rev int64) *ResourceMeta {
	return &ResourceMeta{ID: batchID, Kind: "split_batch", Subtype: "split_batch", Scope: scope, Rev: rev}
}

func (g *SplitGuard) auditDenied(ctx context.Context, ident Identity, perm Permission, scope Scope, res *ResourceMeta, err *Error, extras ...map[string]any) {
	if g == nil || err == nil {
		return
	}
	if g.Authz != nil {
		g.Authz.audit(ctx, ident, perm, scope, res, "denied", err.Code, extras...)
	}
}

// AuditMissingSource records a desensitized loader-miss denial when a source
// lookup fails or belongs to another tenant.
func (g *SplitGuard) AuditMissingSource(ctx context.Context, ident Identity, kind, sourceID string) {
	if g == nil || g.Authz == nil || sourceID == "" {
		return
	}
	perm := splitSourceReadPermission(kind)
	if perm == "" {
		perm = PermStoryRead
	}
	g.Authz.AuditLoaderMiss(ctx, ident, perm, sourceID)
}

// AuthorizeSourceRead authorizes reading a loaded split source. requestedScope
// defaults to the source's own scope when zero; a caller-supplied scope is
// validated after visibility and action permission so hidden objects stay 404.
func (g *SplitGuard) AuthorizeSourceRead(ctx context.Context, ident Identity, src *SplitResolvedSource, requestedScope Scope) *Error {
	if g == nil || g.Authz == nil {
		return ErrInternal()
	}
	if src == nil {
		return ErrNotFound()
	}
	if requestedScope.Kind == "" && requestedScope.TenantID == "" && requestedScope.WorkspaceID == "" && requestedScope.ProjectID == "" {
		requestedScope = src.Scope
	}
	meta := splitSourceResourceMeta(src)
	_, err := g.Authz.AuthorizeObject(ctx, ident, splitSourceReadPermission(src.Kind), requestedScope, meta)
	return err
}

// EligibleAgents returns the filtered, runnable, workspace-visible Agent
// directory for a source scope. Banned Agents, banned groups, groups containing
// banned Agents, inactive/archived Agents, private Agents not owned/managed by
// the viewer, personal Agents and Agents lacking restricted-task capability are
// excluded.
func (g *SplitGuard) EligibleAgents(ctx context.Context, ident Identity, src *SplitResolvedSource) ([]SplitAgentCandidate, *Error) {
	if g == nil || g.Directory == nil || src == nil {
		return []SplitAgentCandidate{}, nil
	}
	cfg, err := g.workspaceConfig(ctx, src)
	if err != nil {
		return nil, err
	}
	return g.eligibleAgentsWithConfig(ctx, ident, src, cfg)
}

func (g *SplitGuard) workspaceConfig(ctx context.Context, src *SplitResolvedSource) (SplitWorkspaceConfig, *Error) {
	empty := SplitWorkspaceConfig{DefaultAgents: map[string]string{}}
	if g == nil || g.Config == nil || src == nil {
		return empty, nil
	}
	return g.Config.LoadSplitWorkspaceConfig(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
}

func (g *SplitGuard) eligibleAgentsWithConfig(ctx context.Context, ident Identity, src *SplitResolvedSource, cfg SplitWorkspaceConfig) ([]SplitAgentCandidate, *Error) {
	if g == nil || g.Directory == nil || src == nil {
		return []SplitAgentCandidate{}, nil
	}
	candidates, err := g.Directory.ListSplitAgents(ctx, src.Scope.TenantID, src.Scope.WorkspaceID)
	if err != nil {
		return nil, err
	}
	projectID := ""
	if src.Scope.Kind == ScopeKindProject {
		projectID = src.Scope.ProjectID
	}
	return FilterSplitAgents(ctx, candidates, SplitDirectoryFilter{
		TenantID:       src.Scope.TenantID,
		WorkspaceID:    src.Scope.WorkspaceID,
		ViewerID:       effectiveUser(ident),
		ProjectID:      projectID,
		BannedAgentIDs: append(append([]string{}, g.BannedAgents...), cfg.BannedAgents...),
		BannedGroupIDs: append(append([]string{}, g.BannedGroups...), cfg.BannedGroups...),
	}, g.Capability)
}

func (g *SplitGuard) eligibleAgentsForWrite(ctx context.Context, ident Identity, src *SplitResolvedSource) ([]SplitAgentCandidate, *Error) {
	if g == nil || g.Directory == nil {
		if src == nil {
			return nil, ErrInternal()
		}
		return []SplitAgentCandidate{}, nil
	}
	return g.EligibleAgents(ctx, ident, src)
}

// AuthorizeWrite validates a split write (create, tree replace, generate, or
// confirm) before any state changes. It is strictly human-only, re-checks
// source read visibility and eligibility, verifies baseline/snapshot/rev
// preconditions, target permissions per layer, selected Agent eligibility and
// assigned owner/follower permissions. Denials are audited.
func (g *SplitGuard) AuthorizeWrite(ctx context.Context, ident Identity, in SplitWriteInput) *Error {
	if g == nil || g.Authz == nil {
		return ErrInternal()
	}
	if in.Source == nil {
		return ErrNotFound()
	}
	src := in.Source
	operation := in.Operation
	if operation == "" {
		operation = "write"
	}
	primaryPerm := splitWriteAuditPermission(in)
	deny := func(err *Error, extras map[string]any) *Error {
		if extras == nil {
			extras = map[string]any{}
		}
		extras["operation"] = operation
		g.auditDenied(ctx, ident, primaryPerm, src.Scope, splitBatchResourceMeta(src.Scope, "", src.Rev), err, extras)
		return err
	}

	// Visibility and source read permission first: hidden and cross-tenant
	// sources keep the shared 404 behavior and desensitized audit record.
	if err := g.AuthorizeSourceRead(ctx, ident, src, in.RequestedScope); err != nil {
		return err
	}

	// Split drafts and confirmation are human-only; Agent credentials are
	// never allowed to write, even when the effective user is the initiator.
	if !ident.IsHuman() || ident.IsAgent() {
		return deny(ErrHumanRequired("split writes require a human session"), map[string]any{"reason": "agent_credential"})
	}

	// Re-evaluate eligibility from the current state (ancestors included).
	if len(src.Blockers) > 0 {
		if err := SplitBlockersToError(src.Blockers); err != nil {
			return deny(err, map[string]any{"blocker": src.Blockers[0].Code, "field": src.Blockers[0].Field})
		}
	}
	if in.ExpectedSourceRev > 0 && src.Rev != in.ExpectedSourceRev {
		return deny(ErrRevConflict("source rev changed; refresh options and try again"), map[string]any{"expected_rev": in.ExpectedSourceRev, "actual_rev": src.Rev})
	}
	if in.ExpectedBaselineID != "" && src.BaselineID != in.ExpectedBaselineID {
		err := newError(http.StatusConflict, "BASELINE_CHANGED", "baseline changed; refresh and review again", "baseline_id")
		return deny(err, nil)
	}
	if in.ExpectedSnapshotHash != "" && src.SnapshotHash != in.ExpectedSnapshotHash {
		err := newError(http.StatusConflict, "BASELINE_CHANGED", "source snapshot changed; refresh and review again", "snapshot_hash")
		return deny(err, nil)
	}

	eligible, dirErr := g.eligibleAgentsForWrite(ctx, ident, src)
	if dirErr != nil {
		return dirErr
	}

	// Layer permissions and selected Agent eligibility (steps).
	for i, step := range in.Steps {
		if err := g.authorizeTargetKind(ctx, ident, src, step.Kind, in); err != nil {
			field := "steps[" + itoa(i) + "].kind"
			splitBlockerField(err, field, step.Kind)
			return deny(err, map[string]any{"step": step.Kind})
		}
		// External profile steps are validated by the server-side binding
		// resolver against external eligibility, which replaces the local
		// runtime capability probe. Local agent steps keep the directory check.
		if step.AgentID != nil && step.ProfileID == nil {
			if _, ok := FindSplitAgent(eligible, *step.AgentID); !ok {
				err := newError(http.StatusUnprocessableEntity, CodeRoleForbidden, "selected agent is not eligible for split generation", "steps["+itoa(i)+"].agent_id")
				return deny(err, map[string]any{"step": step.Kind, "field": "steps[" + itoa(i) + "].agent_id"})
			}
		}
	}

	// Node-level target and actor permissions.
	for i, node := range in.Nodes {
		if err := g.authorizeTargetKind(ctx, ident, src, node.Kind, in); err != nil {
			field := "nodes[" + itoa(i) + "].kind"
			splitBlockerField(err, field, node.Kind)
			return deny(err, map[string]any{"kind": node.Kind})
		}
		if err := g.authorizeNodeActors(ctx, ident, src, node, i, eligible); err != nil {
			return deny(err, map[string]any{"kind": node.Kind})
		}
	}

	// Story append with an existing primary issue requires the issue layer and
	// must not contradict the story's current primary link.
	if in.ExistingPrimaryID != nil {
		if src.Kind != SplitSourceStory {
			err := ErrInvalidField("existing_primary_id", "existing_primary_id is only allowed for story sources")
			return deny(err, nil)
		}
		if len(in.Steps) != 1 || in.Steps[0].Kind != SplitKindSubIssue {
			err := ErrInvalidField("existing_primary_id", "existing_primary_id requires a single sub_issue step")
			return deny(err, nil)
		}
		if !in.IssueSupported {
			err := newError(http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "issue creation is unavailable on this server", "issue")
			return deny(err, map[string]any{"step": SplitKindSubIssue})
		}
		if src.ExistingPrimaryID == "" || src.ExistingPrimaryID != *in.ExistingPrimaryID {
			err := newError(http.StatusConflict, "ALREADY_LINKED", "story primary issue does not match the requested existing_primary_id", "existing_primary_id")
			return deny(err, nil)
		}
	}
	return nil
}

func splitWriteAuditPermission(in SplitWriteInput) Permission {
	for _, step := range in.Steps {
		if perm := splitTargetPermission(step.Kind); perm != "" {
			return perm
		}
	}
	for _, node := range in.Nodes {
		if perm := splitTargetPermission(node.Kind); perm != "" {
			return perm
		}
	}
	if in.Source != nil {
		return splitSourceReadPermission(in.Source.Kind)
	}
	return PermStoryUpdate
}

func (g *SplitGuard) authorizeTargetKind(ctx context.Context, ident Identity, src *SplitResolvedSource, kind string, in SplitWriteInput) *Error {
	switch kind {
	case SplitKindEpic, SplitKindStory:
	case SplitKindIssue, SplitKindSubIssue:
		if !in.IssueSupported {
			return newError(http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "issue creation is unavailable on this server", kind)
		}
	default:
		return ErrInvalidField("kind", "kind must be epic, story, issue or sub_issue")
	}
	perm := splitTargetPermission(kind)
	if _, err := g.Authz.AuthorizeScope(ctx, ident, perm, src.Scope); err != nil {
		return err
	}
	if kind == SplitKindIssue || kind == SplitKindSubIssue {
		// Binding an issue to a story maintains the story work links.
		if _, err := g.Authz.AuthorizeScope(ctx, ident, PermStoryUpdate, src.Scope); err != nil {
			return err
		}
		if g.IssueProjects != nil {
			if err := g.IssueProjects.AuthorizeIssueTarget(ctx, ident, *src, in.IssueProjectID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *SplitGuard) authorizeNodeActors(ctx context.Context, ident Identity, src *SplitResolvedSource, node SplitNode, index int, eligible []SplitAgentCandidate) *Error {
	fields := node.Fields
	readPerm := splitTargetReadPermission(node.Kind)
	fieldPrefix := "nodes[" + itoa(index) + "].fields."
	if fields.Owner != nil {
		switch fields.Owner.Type {
		case SplitOwnerTypeUser:
			ok, err := g.userCanBeAssigned(ctx, ident, src, fields.Owner.ID, readPerm)
			if err != nil {
				return err
			}
			if !ok {
				return newError(http.StatusUnprocessableEntity, CodeRoleForbidden, "owner is not an eligible member for this scope", fieldPrefix+"owner")
			}
		case SplitOwnerTypeAgent:
			if _, ok := FindSplitAgent(eligible, fields.Owner.ID); !ok {
				return newError(http.StatusUnprocessableEntity, CodeRoleForbidden, "owner agent is not eligible for this scope", fieldPrefix+"owner")
			}
		default:
			return ErrInvalidField(fieldPrefix+"owner.type", "owner type must be user or agent")
		}
	}
	for _, follower := range fields.Followers {
		ok, err := g.userCanBeAssigned(ctx, ident, src, follower, readPerm)
		if err != nil {
			return err
		}
		if !ok {
			return newError(http.StatusUnprocessableEntity, CodeRoleForbidden, "follower is not an eligible member for this scope", fieldPrefix+"followers")
		}
	}
	return nil
}

func (g *SplitGuard) userCanBeAssigned(ctx context.Context, ident Identity, src *SplitResolvedSource, userID string, readPerm Permission) (bool, *Error) {
	if !ValidUUID(userID) || g.Authz == nil {
		return false, nil
	}
	member, err := g.Authz.ActiveTenantMember(ctx, src.Scope.TenantID, userID)
	if err != nil {
		return false, err
	}
	if !member {
		return false, nil
	}
	return g.Authz.CandidateAllowed(ctx, src.Scope.TenantID, userID, readPerm, src.Scope)
}

// AuthorizeClaimSource revalidates the current source read permission and
// the target step permission for a split candidate claim. It recovers the
// source from the server-side batch, loads the current source header through
// the B7 resolver, and runs the same source/step authorization path as split
// writes. A source that disappeared, changed scope or lost read/step
// permission is denied before any candidate input is dispatched.
func (g *SplitGuard) AuthorizeClaimSource(ctx context.Context, ident Identity, sourceKind, sourceID, step string) *Error {
	if g == nil || g.Resolver == nil || g.Authz == nil {
		return ErrInternal()
	}
	base, err := g.Resolver.LoadBase(ctx, ident, sourceKind, sourceID)
	if err != nil {
		return err
	}
	// Claim dispatch checks source/step authorization only; issue creation is
	// deferred to the confirm slice, so the issue port gate does not apply here.
	return g.AuthorizeWrite(ctx, ident, SplitWriteInput{
		Source:         &base,
		Steps:          []SplitStep{{Kind: step}},
		IssueSupported: true,
		Operation:      "split_claim",
	})
}

// AuthorizeDraftMutation enforces the initiator-only human draft rule for
// editing, generating, cancelling and confirming a batch. Agents and any user
// other than the recorded human initiator are rejected with an audited denial
// that carries no initiator identifiers.
func (g *SplitGuard) AuthorizeDraftMutation(ctx context.Context, ident Identity, src *SplitResolvedSource, batchID string, initiatorKind, initiatorID string) *Error {
	if g == nil || g.Authz == nil {
		return ErrInternal()
	}
	if src == nil {
		return ErrNotFound()
	}
	perm := splitSourceReadPermission(src.Kind)
	if err := g.AuthorizeSourceRead(ctx, ident, src, src.Scope); err != nil {
		return err
	}
	meta := splitBatchResourceMeta(src.Scope, batchID, src.Rev)
	if !ident.IsHuman() || ident.IsAgent() {
		err := ErrHumanRequired("split drafts can only be modified by the human initiator")
		g.auditDenied(ctx, ident, perm, src.Scope, meta, err, map[string]any{"reason": "agent_credential"})
		return err
	}
	if initiatorKind != "user" || initiatorID == "" || ident.UserID == "" || ident.UserID != initiatorID {
		err := ErrDenied("only the human initiator may modify this split draft")
		g.auditDenied(ctx, ident, perm, src.Scope, meta, err, map[string]any{"reason": "initiator_mismatch"})
		return err
	}
	return nil
}

// AuthorizeConfirm combines the initiator-only human confirmation rule with a
// fresh eligibility and snapshot revalidation against the current stores. It
// rejects forgeable client "confirmed_by" values implicitly because the actor
// is always derived from the server-verified Identity.
func (g *SplitGuard) AuthorizeConfirm(ctx context.Context, ident Identity, src *SplitResolvedSource, batchID string, initiatorKind, initiatorID string, in SplitWriteInput) *Error {
	if g == nil {
		return ErrInternal()
	}
	if src == nil {
		return ErrNotFound()
	}
	if err := g.AuthorizeDraftMutation(ctx, ident, src, batchID, initiatorKind, initiatorID); err != nil {
		return err
	}
	fresh := src
	if g.Resolver != nil {
		resolved, err := g.Resolver.RevalidateForWrite(ctx, ident, src.Kind, src.ID, in.ExpectedBaselineID, in.ExpectedSnapshotHash)
		if err != nil {
			perm := splitWriteAuditPermission(in)
			g.auditDenied(ctx, ident, perm, src.Scope, splitBatchResourceMeta(src.Scope, batchID, src.Rev), err, map[string]any{"operation": "confirm"})
			return err
		}
		fresh = resolved
	}
	in.Source = fresh
	return g.AuthorizeWrite(ctx, ident, in)
}
