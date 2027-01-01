package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Split eligibility blocker codes returned by GET /split/options and mapped to
// the contract error envelope by write guards.
const (
	SplitBlockerArchived           = "ARCHIVED"
	SplitBlockerTemplateNotAllowed = "TEMPLATE_NOT_ALLOWED"
	SplitBlockerNotRDAllowed       = "NOT_RD_ALLOWED"
	SplitBlockerGatePending        = "GATE_PENDING"
	SplitBlockerBaselineRequired   = "BASELINE_REQUIRED"
	SplitBlockerBaselineChanged    = "BASELINE_CHANGED"
	SplitBlockerHandoverPending    = "HANDOVER_PENDING"
	SplitBlockerRoleUnmapped       = "ROLE_UNMAPPED"
	SplitBlockerSolutionRequired   = "SOLUTION_REQUIRED"
	SplitBlockerPortUnavailable    = "PORT_UNAVAILABLE"
)

// SplitAttachmentRef is one authorized attachment reference copied into the
// controlled split source snapshot. It carries metadata only, never file bytes
// or download credentials.
type SplitAttachmentRef struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	SHA256      string `json:"sha256"`
	Rev         int64  `json:"rev"`
}

// SplitRequirementSnapshot is the controlled source snapshot derived from the
// requirement chain for split prefill and previews. It pins the requirement
// version and confirmed baseline and carries fields that have no direct target
// column so previews can show them without widening visibility.
type SplitRequirementSnapshot struct {
	RequirementID    string               `json:"requirement_id"`
	RequirementRev   int64                `json:"requirement_rev"`
	RequirementCode  string               `json:"requirement_code"`
	RequirementTitle string               `json:"requirement_title"`
	Goal             string               `json:"goal,omitempty"`
	Scope            string               `json:"scope,omitempty"`
	GoalScope        string               `json:"goal_scope,omitempty"`
	Constraints      []string             `json:"constraints"`
	Acceptance       []string             `json:"acceptance"`
	Priority         string               `json:"priority,omitempty"`
	Roles            []RequirementRole    `json:"roles"`
	Attachments      []SplitAttachmentRef `json:"attachments"`
	BaselineID       string               `json:"baseline_id"`
	BaselineNo       int64                `json:"baseline_no"`
	CustomFields     map[string]any       `json:"custom_fields"`
}

// SplitSolutionSnapshot pins the version metadata of solution records that a
// split source depends on. Hashing it into the source snapshot makes a
// solution activation ("换版") change the snapshot hash, so drafts previewed
// against the previous version conflict instead of silently binding new work.
type SplitSolutionSnapshot struct {
	ID       string `json:"id"`
	EpicID   string `json:"epic_id"`
	Type     string `json:"type"`
	No       string `json:"no"`
	Tag      string `json:"tag"`
	Rev      int64  `json:"rev"`
	Active   bool   `json:"active"`
	Archived bool   `json:"archived"`
}

// SplitResolvedSource is the trusted server-side projection of one split
// source (requirement, epic, or story). Write guards, options previews and
// commit flows consume this value; clients never supply any of its derived
// fields.
type SplitResolvedSource struct {
	Kind              string
	ID                string
	Rev               int64
	Scope             Scope
	Title             string
	State             string
	Archived          bool
	TemplateID        string
	TemplateRev       int64
	BaselineID        string
	BaselineNo        int64
	PolicyRev         int64
	Policy            SplitPolicyConfig
	SnapshotHash      string
	Prefill           SplitNodeFields
	Blockers          []SplitBlocker
	Existing          []SplitExisting
	ExistingPrimaryID string
	SolutionRefs      []string
	Solutions         []SplitSolutionSnapshot
	// UnmappedFields names source custom fields that could not be projected
	// onto the pinned template definitions because no matching definition or
	// value type exists. The raw values remain only in the controlled source
	// snapshot and are surfaced in the options preview for transparency.
	UnmappedFields []string
	Ancestors      map[string]string
	Snapshot       SplitRequirementSnapshot
	Requirement    RequirementRecord
	Epic           *EpicRecord
	Story          *StoryRecord
	Baseline       *BaselineRecord
	Template       *TemplateRecord
}

// Eligible reports whether every eligibility gate passed.
func (s *SplitResolvedSource) Eligible() bool { return s != nil && len(s.Blockers) == 0 }

// SplitIssueLookup resolves linked issue metadata for the options existing
// list. Implementations must scope lookups by tenant so foreign identifiers
// look missing; callers authorize each returned target before exposing it.
type SplitIssueLookup interface {
	LookupIssue(ctx context.Context, tenantID, issueID string) (StoryIssue, *Error)
}

// SplitEligibilityResolver evaluates the §3.2 eligibility gates from the
// authoritative collab domain stores. It is stateless and safe for concurrent
// use. Every store is fail-closed: a nil required store or an unexpected store
// error is returned as an internal error rather than granting eligibility.
type SplitEligibilityResolver struct {
	Requirements RequirementStore
	Templates    TemplateStore
	Reviews      ReviewStore
	Baselines    BaselineStore
	Handovers    HandoverStore
	Epics        EpicStore
	Stories      StoryStore
	Solutions    SolutionStore
	Attachments  AttachmentStore
	Policies     SplitPolicyReader
	Authz        *Authorizer
	Directory    Directory
	Issues       SplitIssueLookup
}

func newSplitBlocker(code, field string) SplitBlocker {
	return SplitBlocker{Code: code, Field: field}
}

// sortSplitBlockers returns a deterministic blocker order: the gate order is
// preserved per source while duplicate code/field pairs are removed.
func sortSplitBlockers(blockers []SplitBlocker) []SplitBlocker {
	out := make([]SplitBlocker, 0, len(blockers))
	seen := map[string]bool{}
	for _, b := range blockers {
		key := b.Code + "\x00" + b.Field
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, b)
	}
	return out
}

// SplitBlockersToError maps the first eligibility blocker to the split.v1
// error envelope.
func SplitBlockersToError(blockers []SplitBlocker) *Error {
	for _, b := range blockers {
		if err := splitBlockerToError(b); err != nil {
			return err
		}
	}
	return nil
}

func splitBlockerToError(b SplitBlocker) *Error {
	switch b.Code {
	case SplitBlockerArchived:
		return newError(http.StatusConflict, CodeInvalidEdge, "source is archived", b.Field)
	case SplitBlockerTemplateNotAllowed:
		return newError(http.StatusForbidden, CodeDenied, "pinned template does not allow research and development", b.Field)
	case SplitBlockerNotRDAllowed:
		return newError(http.StatusForbidden, CodeDenied, "source state is not eligible for research and development", b.Field)
	case SplitBlockerGatePending:
		return newError(http.StatusConflict, CodeGatePending, "requirement review has not passed", b.Field)
	case SplitBlockerBaselineRequired:
		return newError(http.StatusUnprocessableEntity, CodeBaselineRequired, "a confirmed baseline is required", b.Field)
	case SplitBlockerBaselineChanged:
		return newError(http.StatusConflict, "BASELINE_CHANGED", "baseline changed; refresh and review again", b.Field)
	case SplitBlockerHandoverPending:
		return newError(http.StatusConflict, "HANDOVER_PENDING", "handover is pending or locked", b.Field)
	case SplitBlockerRoleUnmapped:
		return newError(http.StatusUnprocessableEntity, CodeRoleUnmapped, "required role has no eligible assignee", b.Field)
	case SplitBlockerSolutionRequired:
		return newError(http.StatusUnprocessableEntity, "SOLUTION_REQUIRED", "an active solution is required for this layer", b.Field)
	case SplitBlockerPortUnavailable:
		return newError(http.StatusServiceUnavailable, "PORT_UNAVAILABLE", "a required capability is unavailable", b.Field)
	default:
		return newError(http.StatusConflict, b.Code, "source is not eligible for splitting", b.Field)
	}
}

func splitBlockerField(err *Error, field string, aliases ...string) *Error {
	if err == nil || field == "" {
		return err
	}
	if err.Field == "" {
		err.Field = field
		return err
	}
	for _, alias := range aliases {
		if err.Field == alias {
			err.Field = field
			return err
		}
	}
	return err
}

// LoadBase loads the source object header (scope, rev, state) for tenant
// visibility and permission checks. It never evaluates eligibility and never
// leaks cross-tenant records: records from another tenant return NOT_FOUND.
func (r *SplitEligibilityResolver) LoadBase(ctx context.Context, ident Identity, kind, sourceID string) (SplitResolvedSource, *Error) {
	if r == nil {
		return SplitResolvedSource{}, ErrInternal()
	}
	if kind != SplitSourceRequirement && kind != SplitSourceEpic && kind != SplitSourceStory {
		return SplitResolvedSource{}, ErrInvalidField("kind", "kind must be requirement, epic or story")
	}
	if !ValidUUID(sourceID) {
		return SplitResolvedSource{}, ErrInvalidField("id", "id must be a UUID")
	}
	if ident.TenantID == "" {
		return SplitResolvedSource{}, ErrNotFound()
	}
	switch kind {
	case SplitSourceRequirement:
		if r.Requirements == nil {
			return SplitResolvedSource{}, ErrInternal()
		}
		rec, err := r.Requirements.GetByID(ctx, sourceID)
		if err != nil {
			return SplitResolvedSource{}, err
		}
		if rec.Scope.TenantID != ident.TenantID {
			return SplitResolvedSource{}, ErrNotFound()
		}
		return SplitResolvedSource{Kind: kind, ID: rec.ID, Rev: rec.Rev, Scope: rec.Scope, Title: rec.Title, State: rec.State, Archived: rec.Archived(), TemplateID: rec.TemplateID, TemplateRev: rec.TemplateRev}, nil
	case SplitSourceEpic:
		if r.Epics == nil {
			return SplitResolvedSource{}, ErrInternal()
		}
		rec, err := r.Epics.GetByID(ctx, sourceID)
		if err != nil {
			return SplitResolvedSource{}, err
		}
		if rec.Scope.TenantID != ident.TenantID {
			return SplitResolvedSource{}, ErrNotFound()
		}
		copyRec := cloneEpicRecord(rec)
		return SplitResolvedSource{Kind: kind, ID: rec.ID, Rev: rec.Rev, Scope: rec.Scope, Title: rec.Title, State: rec.State, Archived: rec.Archived(), BaselineID: rec.BaselineID, Epic: &copyRec}, nil
	case SplitSourceStory:
		if r.Stories == nil {
			return SplitResolvedSource{}, ErrInternal()
		}
		rec, err := r.Stories.GetByID(ctx, sourceID)
		if err != nil {
			return SplitResolvedSource{}, err
		}
		if rec.Scope.TenantID != ident.TenantID {
			return SplitResolvedSource{}, ErrNotFound()
		}
		copyRec := cloneStoryRecord(rec)
		return SplitResolvedSource{Kind: kind, ID: rec.ID, Rev: rec.Rev, Scope: rec.Scope, Title: rec.Title, State: rec.State, Archived: rec.Archived(), BaselineID: rec.BaselineID, Story: &copyRec}, nil
	}
	return SplitResolvedSource{}, ErrInvalidField("kind", "kind must be requirement, epic, or story")
}

// Evaluate completes eligibility, trusted prefill, policy, existing children
// and the canonical snapshot hash for a previously loaded source header.
func (r *SplitEligibilityResolver) Evaluate(ctx context.Context, ident Identity, base SplitResolvedSource) (*SplitResolvedSource, *Error) {
	if r == nil {
		return nil, ErrInternal()
	}
	out := base
	out.Ancestors = map[string]string{}
	out.Blockers = []SplitBlocker{}
	out.Existing = []SplitExisting{}
	out.SolutionRefs = []string{}
	out.Solutions = []SplitSolutionSnapshot{}
	out.UnmappedFields = []string{}
	out.Policy = DefaultSplitPolicyConfig()
	out.PolicyRev = SplitDefaultPolicyRev

	switch base.Kind {
	case SplitSourceRequirement:
		if r.Requirements == nil {
			return nil, ErrInternal()
		}
		req, err := r.Requirements.GetByID(ctx, base.ID)
		if err != nil {
			return nil, err
		}
		if req.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		out.Requirement = req
		out.Scope = req.Scope
		out.Rev = req.Rev
		out.State = req.State
		out.Title = req.Title
		out.Archived = req.Archived()
		out.TemplateID = req.TemplateID
		out.TemplateRev = req.TemplateRev
		out.Ancestors[SplitSourceRequirement] = req.ID

		policyRev, policy, perr := r.policyFor(ctx, req.Scope.TenantID, req.TemplateID)
		if perr != nil {
			return nil, perr
		}
		out.PolicyRev, out.Policy = policyRev, policy
		blockers, baseline, tpl, berr := r.requirementEligibility(ctx, req)
		if berr != nil {
			return nil, berr
		}
		out.Blockers = append(out.Blockers, blockers...)
		out.Baseline = baseline
		out.Template = tpl
		if baseline != nil {
			out.BaselineID = baseline.ID
			out.BaselineNo = baseline.No
		} else {
			out.BaselineID = req.CurrentBaseline
		}
		snap, snapErr := r.requirementSnapshot(ctx, req, out.BaselineID, out.BaselineNo)
		if snapErr != nil {
			return nil, snapErr
		}
		out.Snapshot = snap
		out.Prefill, out.UnmappedFields = splitRequirementPrefill(req, snap, splitTemplateFieldDefs(tpl))
		existing, exErr := r.requirementExisting(ctx, ident, req)
		if exErr != nil {
			return nil, exErr
		}
		out.Existing = existing
		out.SnapshotHash = splitSnapshotHash(out)

	case SplitSourceEpic:
		if r.Epics == nil || r.Requirements == nil {
			return nil, ErrInternal()
		}
		epic, err := r.Epics.GetByID(ctx, base.ID)
		if err != nil {
			return nil, err
		}
		if epic.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		req, rerr := r.Requirements.GetByID(ctx, epic.RequirementID)
		if rerr != nil {
			return nil, rerr
		}
		if req.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		epicCopy := cloneEpicRecord(epic)
		out.Epic = &epicCopy
		out.Requirement = req
		out.Scope = epic.Scope
		out.Rev = epic.Rev
		out.State = epic.State
		out.Title = epic.Title
		out.Archived = epic.Archived()
		out.TemplateID = req.TemplateID
		out.TemplateRev = req.TemplateRev
		out.Ancestors[SplitSourceEpic] = epic.ID
		out.Ancestors[SplitSourceRequirement] = req.ID

		policyRev, policy, perr := r.policyFor(ctx, req.Scope.TenantID, req.TemplateID)
		if perr != nil {
			return nil, perr
		}
		out.PolicyRev, out.Policy = policyRev, policy
		blockers, baseline, tpl, berr := r.requirementEligibility(ctx, req)
		if berr != nil {
			return nil, berr
		}
		out.Blockers = append(out.Blockers, blockers...)
		out.Baseline = baseline
		out.Template = tpl
		if epic.Archived() {
			out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerArchived, "source"))
		}
		if baseline != nil {
			out.BaselineID = baseline.ID
			out.BaselineNo = baseline.No
			if epic.BaselineID != "" && epic.BaselineID != baseline.ID {
				out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerBaselineChanged, "baseline"))
			}
		} else {
			out.BaselineID = epic.BaselineID
		}
		activeSolutionRecords, solErr := r.epicActiveSolutionRecords(ctx, epic)
		if solErr != nil {
			return nil, solErr
		}
		activeSolutions := splitSolutionIDs(activeSolutionRecords)
		out.SolutionRefs = activeSolutions
		out.Solutions = splitSolutionSnapshots(activeSolutionRecords)
		if splitTemplateRequiresSolution(tpl) && len(activeSolutions) == 0 {
			out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerSolutionRequired, "solution_refs"))
		}
		snap, snapErr := r.requirementSnapshot(ctx, req, out.BaselineID, out.BaselineNo)
		if snapErr != nil {
			return nil, snapErr
		}
		out.Snapshot = snap
		out.Prefill, out.UnmappedFields = splitEpicPrefill(epic, req, snap, activeSolutions, splitTemplateFieldDefs(tpl))
		existing, exErr := r.epicExisting(ctx, ident, epic)
		if exErr != nil {
			return nil, exErr
		}
		out.Existing = existing
		out.Blockers = sortSplitBlockers(out.Blockers)
		out.SnapshotHash = splitSnapshotHash(out)

	case SplitSourceStory:
		if r.Stories == nil || r.Epics == nil || r.Requirements == nil {
			return nil, ErrInternal()
		}
		story, err := r.Stories.GetByID(ctx, base.ID)
		if err != nil {
			return nil, err
		}
		if story.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		epic, eerr := r.Epics.GetByID(ctx, story.EpicID)
		if eerr != nil {
			return nil, eerr
		}
		if epic.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		req, rerr := r.Requirements.GetByID(ctx, epic.RequirementID)
		if rerr != nil {
			return nil, rerr
		}
		if req.Scope.TenantID != ident.TenantID {
			return nil, ErrNotFound()
		}
		storyCopy := cloneStoryRecord(story)
		epicCopy := cloneEpicRecord(epic)
		out.Story = &storyCopy
		out.Epic = &epicCopy
		out.Requirement = req
		out.Scope = story.Scope
		out.Rev = story.Rev
		out.State = story.State
		out.Title = story.Title
		out.Archived = story.Archived()
		out.TemplateID = req.TemplateID
		out.TemplateRev = req.TemplateRev
		out.Ancestors[SplitSourceStory] = story.ID
		out.Ancestors[SplitSourceEpic] = epic.ID
		out.Ancestors[SplitSourceRequirement] = req.ID

		policyRev, policy, perr := r.policyFor(ctx, req.Scope.TenantID, req.TemplateID)
		if perr != nil {
			return nil, perr
		}
		out.PolicyRev, out.Policy = policyRev, policy
		blockers, baseline, tpl, berr := r.requirementEligibility(ctx, req)
		if berr != nil {
			return nil, berr
		}
		out.Blockers = append(out.Blockers, blockers...)
		out.Baseline = baseline
		out.Template = tpl
		if story.Archived() {
			out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerArchived, "source"))
		}
		if epic.Archived() {
			out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerArchived, "epic"))
		}
		if baseline != nil {
			out.BaselineID = baseline.ID
			out.BaselineNo = baseline.No
			if story.BaselineID != "" && story.BaselineID != baseline.ID {
				out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerBaselineChanged, "baseline"))
			}
			if epic.BaselineID != "" && epic.BaselineID != baseline.ID {
				out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerBaselineChanged, "baseline"))
			}
		} else {
			out.BaselineID = story.BaselineID
		}
		out.SolutionRefs = sortedStrings(story.SolutionRefs)
		activeStorySolutions, storySolErr := r.storyActiveSolutions(ctx, story)
		if storySolErr != nil {
			return nil, storySolErr
		}
		referencedSolutions, refSolErr := r.storyReferencedSolutionRecords(ctx, story)
		if refSolErr != nil {
			return nil, refSolErr
		}
		out.Solutions = splitSolutionSnapshots(referencedSolutions)
		if splitTemplateRequiresSolution(tpl) && len(activeStorySolutions) == 0 {
			out.Blockers = append(out.Blockers, newSplitBlocker(SplitBlockerSolutionRequired, "solution_refs"))
		}
		snap, snapErr := r.requirementSnapshot(ctx, req, out.BaselineID, out.BaselineNo)
		if snapErr != nil {
			return nil, snapErr
		}
		out.Snapshot = snap
		out.Prefill, out.UnmappedFields = splitStoryPrefill(story, splitTemplateFieldDefs(tpl))
		storyExisting, storyPrimary, storyExErr := r.storyExisting(ctx, ident, story)
		if storyExErr != nil {
			return nil, storyExErr
		}
		out.Existing, out.ExistingPrimaryID = storyExisting, storyPrimary
		out.Blockers = sortSplitBlockers(out.Blockers)
		out.SnapshotHash = splitSnapshotHash(out)
	default:
		return nil, ErrInvalidField("kind", "kind must be requirement, epic, or story")
	}
	// Ensure JSON arrays never serialize as null.
	if out.Ancestors == nil {
		out.Ancestors = map[string]string{}
	}
	if out.Prefill.Criteria == nil {
		out.Prefill.Criteria = []string{}
	}
	if out.Prefill.Followers == nil {
		out.Prefill.Followers = []string{}
	}
	if out.Prefill.SolutionRefs == nil {
		out.Prefill.SolutionRefs = []string{}
	}
	if out.Prefill.Custom == nil {
		out.Prefill.Custom = map[string]any{}
	}
	if out.UnmappedFields == nil {
		out.UnmappedFields = []string{}
	}
	return &out, nil
}

// Resolve loads and evaluates one source after tenant scoping. Callers must
// authorize reads (SplitGuard.AuthorizeSourceRead) before using the result.
func (r *SplitEligibilityResolver) Resolve(ctx context.Context, ident Identity, kind, sourceID string) (*SplitResolvedSource, *Error) {
	base, err := r.LoadBase(ctx, ident, kind, sourceID)
	if err != nil {
		return nil, err
	}
	return r.Evaluate(ctx, ident, base)
}

func (r *SplitEligibilityResolver) policyFor(ctx context.Context, tenantID, templateID string) (int64, SplitPolicyConfig, *Error) {
	if r.Policies == nil || !ValidUUID(templateID) {
		return SplitDefaultPolicyRev, DefaultSplitPolicyConfig(), nil
	}
	rev, cfg, err := r.Policies.LatestPolicy(ctx, tenantID, templateID)
	if err != nil {
		return 0, SplitPolicyConfig{}, err
	}
	if rev < 1 {
		rev = SplitDefaultPolicyRev
	}
	if cfg.StoryToEpic == nil || cfg.EpicToRequirement == nil {
		cfg = DefaultSplitPolicyConfig()
	}
	return rev, cloneSplitPolicyConfig(cfg), nil
}

// requirementEligibility evaluates the shared §3.2 gates for a requirement.
func (r *SplitEligibilityResolver) requirementEligibility(ctx context.Context, req RequirementRecord) ([]SplitBlocker, *BaselineRecord, *TemplateRecord, *Error) {
	blockers := []SplitBlocker{}
	if req.Archived() {
		blockers = append(blockers, newSplitBlocker(SplitBlockerArchived, "source"))
	}

	// Pinned template must be an active version that defines a baseline
	// confirmed state and allows the current requirement state after it.
	if r.Templates == nil {
		return nil, nil, nil, ErrInternal()
	}
	tpl, tplErr := r.Templates.GetByID(ctx, req.TemplateID)
	var templateCfg TemplateConfig
	templateUsable := false
	if tplErr != nil {
		if tplErr.Code != CodeNotFound {
			return nil, nil, nil, tplErr
		}
		blockers = append(blockers, newSplitBlocker(SplitBlockerTemplateNotAllowed, "template"))
	} else if tpl.State != TemplateVersionActive {
		blockers = append(blockers, newSplitBlocker(SplitBlockerTemplateNotAllowed, "template"))
	} else {
		templateCfg = tpl.TemplateConfig()
		templateCfg.Normalize()
		templateUsable = true
		if findStateDef(templateCfg, req.State) == nil {
			blockers = append(blockers, newSplitBlocker(SplitBlockerNotRDAllowed, "state"))
		} else if !splitStateAllowsRD(templateCfg, req.State) {
			blockers = append(blockers, newSplitBlocker(SplitBlockerNotRDAllowed, "state"))
		}
		if !splitTemplateHasBaselineState(templateCfg) {
			blockers = append(blockers, newSplitBlocker(SplitBlockerTemplateNotAllowed, "template"))
		}
		// Template-driven handover requirement: a baseline-confirmed state
		// with a handover-required outgoing edge is not yet ready, and the
		// handing_over state always means a handover is still in flight.
		// Templates without handover-required edges (handover-exempt) still
		// pass the R&D qualification checks above.
		if splitStateHandoverPending(templateCfg, req.State) {
			blockers = append(blockers, newSplitBlocker(SplitBlockerHandoverPending, "handover"))
		}
	}

	// Review gate: the latest review must be a complete passed review.
	if r.Reviews == nil {
		return nil, nil, nil, ErrInternal()
	}
	reviews, revErr := r.Reviews.ListByRequirement(ctx, req.Scope.TenantID, req.ID)
	if revErr != nil && revErr.Code != CodeNotFound {
		return nil, nil, nil, revErr
	}
	if !splitLatestReviewPassed(reviews) {
		blockers = append(blockers, newSplitBlocker(SplitBlockerGatePending, "review"))
	}

	// Current confirmed baseline gate.
	if r.Baselines == nil {
		return nil, nil, nil, ErrInternal()
	}
	baseline, baseErr := r.Baselines.CurrentConfirmed(ctx, req.ID)
	baselineConfirmed := false
	if baseErr != nil {
		var zero BaselineRecord
		baseline = zero
		if baseErr.Code == CodeBaselineRequired || baseErr.Code == CodeNotFound {
			blockers = append(blockers, newSplitBlocker(SplitBlockerBaselineRequired, "baseline"))
		} else {
			return nil, nil, nil, baseErr
		}
	} else if baseline.State != "confirmed" || baseline.RequirementID != req.ID {
		blockers = append(blockers, newSplitBlocker(SplitBlockerBaselineRequired, "baseline"))
	} else {
		baselineConfirmed = true
	}

	// In-flight handover lock, active handover orders, and acceptance evidence
	// for every handover-required template edge on the path from the current
	// confirmed baseline to the source state. Only an accepted handover whose
	// acceptance happened at or after the current baseline confirmation, with
	// every recipient accepting, satisfies the required handover gate.
	if req.HandoverLockID != "" {
		if !hasSplitBlocker(blockers, SplitBlockerHandoverPending) {
			blockers = append(blockers, newSplitBlocker(SplitBlockerHandoverPending, "handover"))
		}
	}
	var handovers []HandoverRecord
	if r.Handovers != nil {
		listed, hErr := r.Handovers.List(ctx, req.Scope.TenantID, req.Scope, HandoverFilter{
			SubjectKind: "requirement",
			SubjectID:   req.ID,
		})
		if hErr != nil {
			return nil, nil, nil, hErr
		}
		handovers = listed
		for _, h := range handovers {
			if handoverActive(h.Status) {
				if !hasSplitBlocker(blockers, SplitBlockerHandoverPending) {
					blockers = append(blockers, newSplitBlocker(SplitBlockerHandoverPending, "handover"))
				}
				break
			}
		}
	}
	if templateUsable && baselineConfirmed {
		required := splitRequiredHandoverEdgesForState(templateCfg, req.State)
		if len(required) > 0 && (r.Handovers == nil || !splitRequiredHandoversAccepted(required, baseline, handovers)) {
			if !hasSplitBlocker(blockers, SplitBlockerHandoverPending) {
				blockers = append(blockers, newSplitBlocker(SplitBlockerHandoverPending, "handover"))
			}
		}
	}

	// Required roles must resolve to at least one eligible active member.
	for _, role := range req.Roles {
		if strings.TrimSpace(role.Role) == "" {
			continue
		}
		ok, roleErr := r.roleHasEligibleMember(ctx, req, role)
		if roleErr != nil {
			return nil, nil, nil, roleErr
		}
		if !ok {
			blockers = append(blockers, newSplitBlocker(SplitBlockerRoleUnmapped, "roles."+role.Role))
		}
	}

	blockers = sortSplitBlockers(blockers)
	var basePtr *BaselineRecord
	if baseErr == nil {
		cp := baseline.clone()
		basePtr = &cp
	}
	return blockers, basePtr, r.templateSnapshot(req.TemplateID, tpl, tplErr), nil
}

func (r *SplitEligibilityResolver) templateSnapshot(templateID string, tpl TemplateRecord, tplErr *Error) *TemplateRecord {
	if tplErr != nil {
		return nil
	}
	cp := cloneTemplateRecord(tpl)
	return &cp
}

func hasSplitBlocker(blockers []SplitBlocker, code string) bool {
	for _, b := range blockers {
		if b.Code == code {
			return true
		}
	}
	return false
}

func splitTemplateHasBaselineState(cfg TemplateConfig) bool {
	for _, st := range cfg.States {
		if st.BaselineConfirmed {
			return true
		}
	}
	return false
}

func splitStateAllowsRD(cfg TemplateConfig, state string) bool {
	starts := make([]string, 0, 1)
	for _, st := range cfg.States {
		if st.BaselineConfirmed {
			starts = append(starts, st.Code)
		}
	}
	if len(starts) == 0 {
		return false
	}
	reached := map[string]bool{}
	queue := append([]string{}, starts...)
	for _, s := range starts {
		reached[s] = true
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == state {
			return true
		}
		for _, edge := range cfg.Edges {
			if edge.From != cur || reached[edge.To] {
				continue
			}
			if findStateDef(cfg, edge.To) == nil {
				continue
			}
			reached[edge.To] = true
			queue = append(queue, edge.To)
		}
	}
	return reached[state]
}

func splitStateHandoverPending(cfg TemplateConfig, state string) bool {
	if state == TemplateStateHandingOver {
		return true
	}
	st := findStateDef(cfg, state)
	if st == nil || !st.BaselineConfirmed {
		return false
	}
	for _, edge := range cfg.Edges {
		if edge.From == state && edge.HandoverRequired {
			return true
		}
	}
	return false
}

// splitStateReachable reports whether to is reachable from from by following
// template edges. It treats from == to as reachable with an empty path.
func splitStateReachable(cfg TemplateConfig, from, to string) bool {
	if from == to {
		return findStateDef(cfg, from) != nil
	}
	seen := map[string]bool{}
	queue := []string{from}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, edge := range cfg.Edges {
			if edge.From != cur || seen[edge.To] || findStateDef(cfg, edge.To) == nil {
				continue
			}
			if edge.To == to {
				return true
			}
			seen[edge.To] = true
			queue = append(queue, edge.To)
		}
	}
	return false
}

// splitRequiredHandoverEdgesForState returns every handover-required template
// edge that lies on a path from a baseline-confirmed state to state. A
// handover-exempt template (no required edges) returns nil.
func splitRequiredHandoverEdgesForState(cfg TemplateConfig, state string) []EdgeDef {
	out := []EdgeDef{}
	for _, edge := range cfg.Edges {
		if !edge.HandoverRequired || !splitStateReachable(cfg, edge.To, state) {
			continue
		}
		fromBaseline := false
		for _, st := range cfg.States {
			if st.BaselineConfirmed && splitStateReachable(cfg, st.Code, edge.From) {
				fromBaseline = true
				break
			}
		}
		if fromBaseline {
			out = append(out, edge)
		}
	}
	return out
}

// splitRequiredHandoversAccepted verifies that an accepted handover record
// exists for every required edge, all recipients accepted, and the acceptance
// happened at or after the current baseline was confirmed. Handovers accepted
// for an older baseline, rejected orders, partial acceptance, and missing
// records never satisfy the gate.
func splitRequiredHandoversAccepted(required []EdgeDef, baseline BaselineRecord, records []HandoverRecord) bool {
	if len(required) == 0 {
		return true
	}
	if baseline.ConfirmedAt == nil {
		return false
	}
	baselineAt := baseline.ConfirmedAt.UTC()
	for _, edge := range required {
		matched := false
		for _, rec := range records {
			if rec.SubjectKind != "requirement" || rec.SubjectID != baseline.RequirementID {
				continue
			}
			if rec.FromState != edge.From || rec.ToState != edge.To {
				continue
			}
			if rec.Status != HandoverStatusAccepted || rec.AcceptedAt == nil {
				continue
			}
			if rec.AcceptedAt.UTC().Before(baselineAt) {
				continue
			}
			if len(rec.Recipients) == 0 {
				continue
			}
			allAccepted := true
			for _, recipient := range rec.Recipients {
				if recipient.Decision != HandoverRecipientAccepted {
					allAccepted = false
					break
				}
			}
			if !allAccepted {
				continue
			}
			matched = true
			break
		}
		if !matched {
			return false
		}
	}
	return true
}

func splitLatestReviewPassed(records []ReviewRecord) bool {
	if len(records) == 0 {
		return false
	}
	latest := records[len(records)-1]
	return latest.Result == ReviewResultPassed &&
		strings.TrimSpace(latest.Opinion) != "" &&
		strings.TrimSpace(latest.ReviewerID) != ""
}

func (r *SplitEligibilityResolver) roleHasEligibleMember(ctx context.Context, req RequirementRecord, role RequirementRole) (bool, *Error) {
	if len(role.Users) == 0 {
		return false, nil
	}
	for _, userID := range role.Users {
		if !ValidUUID(userID) {
			continue
		}
		if r.Authz != nil {
			member, err := r.Authz.ActiveTenantMember(ctx, req.Scope.TenantID, userID)
			if err != nil {
				return false, err
			}
			if !member {
				continue
			}
			allowed, err := r.Authz.CandidateAllowed(ctx, req.Scope.TenantID, userID, PermRequirementRead, req.Scope)
			if err != nil {
				return false, err
			}
			if allowed {
				return true, nil
			}
			continue
		}
		if r.Directory != nil {
			access, err := r.Directory.LoadAccess(ctx, humanCandidateIdentity(req.Scope.TenantID, userID), req.Scope)
			if err != nil {
				if err.Code == CodeInternal {
					return false, err
				}
				continue
			}
			if access.Tenant.Status == "active" && access.Tenant.MembershipStatus == "active" && access.Tenant.Role != "" {
				if req.Scope.Kind == ScopeKindTenant || access.Workspace.Role != "" {
					return true, nil
				}
			}
			continue
		}
		return false, nil
	}
	return false, nil
}

// authorizeExistingTarget checks the caller's secondary read permission for
// one downstream target before it may appear in the options existing list. A
// missing Authorizer hides the target (fail-closed); permission denials are
// audited by the shared Authorizer and hidden; internal failures propagate so
// callers never treat an unavailable decision as authorization.
func (r *SplitEligibilityResolver) authorizeExistingTarget(ctx context.Context, ident Identity, perm Permission, meta *ResourceMeta) (bool, *Error) {
	if r == nil || r.Authz == nil || meta == nil {
		return false, nil
	}
	_, err := r.Authz.AuthorizeObject(ctx, ident, perm, meta.Scope, meta)
	if err == nil {
		return true, nil
	}
	if err.Status >= http.StatusInternalServerError {
		return false, err
	}
	return false, nil
}

func (r *SplitEligibilityResolver) requirementExisting(ctx context.Context, ident Identity, req RequirementRecord) ([]SplitExisting, *Error) {
	out := []SplitExisting{}
	if r.Epics == nil {
		return out, nil
	}
	epics, err := r.Epics.List(ctx, req.Scope.TenantID, req.Scope, EpicFilter{RequirementID: req.ID})
	if err != nil {
		return out, err
	}
	for _, epic := range epics {
		if epic.Archived() {
			continue
		}
		allowed, authErr := r.authorizeExistingTarget(ctx, ident, PermEpicRead, epicResourceMeta(epic))
		if authErr != nil {
			return nil, authErr
		}
		if !allowed {
			continue
		}
		out = append(out, SplitExisting{Kind: SplitKindEpic, ID: epic.ID, Title: epic.Title})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *SplitEligibilityResolver) epicExisting(ctx context.Context, ident Identity, epic EpicRecord) ([]SplitExisting, *Error) {
	out := []SplitExisting{}
	if r.Stories == nil {
		return out, nil
	}
	stories, err := r.Stories.List(ctx, epic.Scope.TenantID, epic.Scope, StoryFilter{EpicID: epic.ID})
	if err != nil {
		return out, err
	}
	for _, story := range stories {
		if story.Archived() {
			continue
		}
		allowed, authErr := r.authorizeExistingTarget(ctx, ident, PermStoryRead, storyResourceMeta(story))
		if authErr != nil {
			return nil, authErr
		}
		if !allowed {
			continue
		}
		out = append(out, SplitExisting{Kind: SplitKindStory, ID: story.ID, Title: story.Title})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// splitTemplateRequiresSolution reports whether the pinned template declares
// a mandatory solution field. Templates without such a field treat solutions
// as optional; when required, epic and story layers need a current active
// solution before splitting further.
func splitTemplateRequiresSolution(tpl *TemplateRecord) bool {
	if tpl == nil {
		return false
	}
	for _, field := range tpl.Fields {
		if !field.Required {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(field.Key)) {
		case "solution", "solutions", "solution_refs", "solution_ids":
			return true
		}
	}
	return false
}

func (r *SplitEligibilityResolver) epicActiveSolutionRecords(ctx context.Context, epic EpicRecord) ([]SolutionRecord, *Error) {
	if r.Solutions == nil {
		return []SolutionRecord{}, nil
	}
	solutions, err := r.Solutions.List(ctx, epic.Scope.TenantID, epic.Scope, SolutionFilter{EpicID: epic.ID})
	if err != nil {
		return nil, err
	}
	out := []SolutionRecord{}
	for _, solution := range solutions {
		if solution.Active && !solution.Archived() {
			out = append(out, cloneSolutionRecord(solution))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (r *SplitEligibilityResolver) storyReferencedSolutionRecords(ctx context.Context, story StoryRecord) ([]SolutionRecord, *Error) {
	if r.Solutions == nil || len(story.SolutionRefs) == 0 {
		return []SolutionRecord{}, nil
	}
	out := []SolutionRecord{}
	seen := map[string]bool{}
	for _, ref := range sortedStrings(story.SolutionRefs) {
		if seen[ref] || !ValidUUID(ref) {
			continue
		}
		seen[ref] = true
		rec, err := r.Solutions.GetByID(ctx, ref)
		if err != nil {
			if err.Code == CodeNotFound {
				continue
			}
			return nil, err
		}
		if rec.Scope.TenantID != story.Scope.TenantID {
			continue
		}
		out = append(out, cloneSolutionRecord(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func splitSolutionIDs(records []SolutionRecord) []string {
	out := make([]string, 0, len(records))
	for _, rec := range records {
		out = append(out, rec.ID)
	}
	sort.Strings(out)
	return out
}

func splitSolutionSnapshots(records []SolutionRecord) []SplitSolutionSnapshot {
	out := make([]SplitSolutionSnapshot, 0, len(records))
	for _, rec := range records {
		out = append(out, SplitSolutionSnapshot{
			ID:       rec.ID,
			EpicID:   rec.EpicID,
			Type:     rec.Type,
			No:       rec.No,
			Tag:      rec.Tag,
			Rev:      rec.Rev,
			Active:   rec.Active,
			Archived: rec.Archived(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (r *SplitEligibilityResolver) storyActiveSolutions(ctx context.Context, story StoryRecord) ([]string, *Error) {
	if r.Solutions == nil || len(story.SolutionRefs) == 0 {
		return []string{}, nil
	}
	out := []string{}
	seen := map[string]bool{}
	for _, ref := range story.SolutionRefs {
		if seen[ref] || !ValidUUID(ref) {
			continue
		}
		seen[ref] = true
		rec, err := r.Solutions.GetByID(ctx, ref)
		if err != nil {
			if err.Code == CodeNotFound {
				continue
			}
			return nil, err
		}
		if rec.Scope.TenantID != story.Scope.TenantID {
			continue
		}
		if rec.Active && !rec.Archived() {
			out = append(out, rec.ID)
		}
	}
	sort.Strings(out)
	return out, nil
}

type splitStoryLinkLister interface {
	ListLinks(ctx context.Context, tenantID, storyID string) ([]WorkLinkRecord, *Error)
}

func (r *SplitEligibilityResolver) storyExisting(ctx context.Context, ident Identity, story StoryRecord) ([]SplitExisting, string, *Error) {
	out := []SplitExisting{}
	primary := ""
	lister, ok := r.Stories.(splitStoryLinkLister)
	if !ok {
		return out, primary, nil
	}
	links, err := lister.ListLinks(ctx, story.Scope.TenantID, story.ID)
	if err != nil {
		return out, primary, err
	}
	// Without both the issue lookup port and the permission port, linked
	// issue metadata and primary-edge hints stay hidden.
	if r.Issues == nil || r.Authz == nil {
		return out, primary, nil
	}
	for _, link := range links {
		if link.IssueID == "" || !ValidUUID(link.IssueID) {
			continue
		}
		issue, lookErr := r.Issues.LookupIssue(ctx, story.Scope.TenantID, link.IssueID)
		if lookErr != nil {
			if lookErr.Status >= http.StatusInternalServerError {
				return nil, "", lookErr
			}
			continue
		}
		if issue.ID != link.IssueID || issue.TenantID != story.Scope.TenantID {
			continue
		}
		meta := storyIssueResourceMeta(issue)
		// Authorize the issue target (including its project scope) before
		// enforcing containment so denials are audited and hidden.
		allowed, authErr := r.authorizeExistingTarget(ctx, ident, PermStoryRead, meta)
		if authErr != nil {
			return nil, "", authErr
		}
		if !allowed || !ScopeCovers(story.Scope, issue.Scope()) {
			continue
		}
		if link.Primary {
			primary = link.IssueID
		}
		// Legacy and new work_link rows share one primary/sub-issue semantic:
		// the single primary edge is the story's main issue and every other
		// linked issue is an execution sub-issue.
		kind := SplitKindSubIssue
		if link.Primary {
			kind = SplitKindIssue
		}
		out = append(out, SplitExisting{Kind: kind, ID: link.IssueID, Title: issue.Title})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, primary, nil
}

func splitRequirementCodeForID(id string) string {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(id), "-", ""))
	if len(clean) > 8 {
		clean = clean[:8]
	}
	if clean == "" {
		return "REQ"
	}
	return "REQ-" + clean
}

func splitRequirementKnownValueKeys() map[string]bool {
	return map[string]bool{
		"title": true, "owner": true, "priority": true,
		"description": true, "background": true, "summary": true,
		"goal": true, "scope": true,
		"acceptance_criteria": true, "criteria": true, "acceptance": true,
		"constraints": true, "followers": true, "solution_refs": true,
	}
}

// splitRequirementCustomFields copies every non-built-in requirement value
// into the controlled source snapshot. Mapping into target prefill is decided
// separately against the pinned template field definitions; entries that do
// not match remain only in this snapshot and are listed as unmapped.
func splitRequirementCustomFields(values map[string]any) map[string]any {
	known := splitRequirementKnownValueKeys()
	out := map[string]any{}
	for key, value := range values {
		if known[key] || value == nil {
			continue
		}
		out[key] = cloneSplitJSONValue(value)
	}
	return out
}

// splitTemplateFieldDefs returns the custom field definitions of the trusted
// pinned template keyed by field key.
func splitTemplateFieldDefs(tpl *TemplateRecord) map[string]FieldDef {
	out := map[string]FieldDef{}
	if tpl == nil {
		return out
	}
	for _, field := range tpl.Fields {
		out[field.Key] = field
	}
	return out
}

// splitCloneTemplateFields deep copies the pinned template custom field
// definitions for a target write request.
func splitCloneTemplateFields(tpl *TemplateRecord) []FieldDef {
	if tpl == nil || len(tpl.Fields) == 0 {
		return []FieldDef{}
	}
	out := make([]FieldDef, 0, len(tpl.Fields))
	for _, field := range tpl.Fields {
		cp := field
		cp.Options = append([]string{}, field.Options...)
		out = append(out, cp)
	}
	return out
}

// splitMappedCustomFields projects source custom values onto the pinned
// template definitions. A value is mapped only when the template defines the
// key and the value satisfies that definition's type/options. Anything else
// is reported as unmapped and stays only in the controlled source snapshot.
func splitMappedCustomFields(raw map[string]any, defs map[string]FieldDef) (map[string]any, []string) {
	mapped := map[string]any{}
	unmapped := []string{}
	for key, value := range raw {
		def, ok := defs[key]
		if !ok || value == nil {
			unmapped = append(unmapped, key)
			continue
		}
		if err := validateConfigValue("custom."+key, def.Type, def.Options, value); err != nil {
			unmapped = append(unmapped, key)
			continue
		}
		mapped[key] = cloneSplitJSONValue(value)
	}
	sort.Strings(unmapped)
	return mapped, unmapped
}

func (r *SplitEligibilityResolver) requirementSnapshot(ctx context.Context, req RequirementRecord, baselineID string, baselineNo int64) (SplitRequirementSnapshot, *Error) {
	snap := SplitRequirementSnapshot{
		RequirementID:    req.ID,
		RequirementRev:   req.Rev,
		RequirementCode:  splitRequirementCodeForID(req.ID),
		RequirementTitle: strings.TrimSpace(req.Title),
		Goal:             strings.TrimSpace(splitValueString(req.Values, "goal")),
		Scope:            strings.TrimSpace(splitValueString(req.Values, "scope")),
		Constraints:      splitValueStrings(req.Values, "constraints"),
		Acceptance:       splitValueStrings(req.Values, "acceptance_criteria", "criteria", "acceptance"),
		Priority:         strings.TrimSpace(req.Priority),
		Roles:            append([]RequirementRole{}, req.Roles...),
		Attachments:      []SplitAttachmentRef{},
		BaselineID:       baselineID,
		BaselineNo:       baselineNo,
		CustomFields:     splitRequirementCustomFields(req.Values),
	}
	if snap.Constraints == nil {
		snap.Constraints = []string{}
	}
	if snap.Acceptance == nil {
		snap.Acceptance = []string{}
	}
	if snap.Roles == nil {
		snap.Roles = []RequirementRole{}
	}
	if snap.Goal != "" && snap.Scope != "" {
		snap.GoalScope = snap.Goal + " / " + snap.Scope
	} else if snap.Goal != "" {
		snap.GoalScope = snap.Goal
	} else {
		snap.GoalScope = snap.Scope
	}
	if r.Attachments != nil {
		attachments, aerr := r.Attachments.List(ctx, req.Scope.TenantID, req.Scope, AttachmentFilter{RequirementID: req.ID})
		if aerr != nil {
			return SplitRequirementSnapshot{}, aerr
		}
		for _, att := range attachments {
			if att.ID == "" || att.RequirementID != req.ID {
				continue
			}
			snap.Attachments = append(snap.Attachments, SplitAttachmentRef{
				ID:          att.ID,
				Filename:    att.Filename,
				ContentType: att.ContentType,
				SizeBytes:   att.SizeBytes,
				SHA256:      att.SHA256,
				Rev:         att.Rev,
			})
		}
	}
	sort.Slice(snap.Attachments, func(i, j int) bool { return snap.Attachments[i].ID < snap.Attachments[j].ID })
	return snap, nil
}

func splitRequirementDescription(req RequirementRecord, snap SplitRequirementSnapshot) string {
	parts := make([]string, 0, 3)
	if desc := strings.TrimSpace(splitValueString(req.Values, "description", "background", "summary")); desc != "" {
		parts = append(parts, desc)
	}
	if snap.GoalScope != "" {
		parts = append(parts, "目标范围："+snap.GoalScope)
	}
	if len(snap.Constraints) > 0 {
		parts = append(parts, "约束："+strings.Join(snap.Constraints, "；"))
	}
	return strings.Join(parts, "\n")
}

func splitRequirementPrefill(req RequirementRecord, snap SplitRequirementSnapshot, fieldDefs map[string]FieldDef) (SplitNodeFields, []string) {
	custom, unmapped := splitMappedCustomFields(snap.CustomFields, fieldDefs)
	fields := SplitNodeFields{
		Title:        strings.TrimSpace(req.Title),
		Description:  splitRequirementDescription(req, snap),
		Criteria:     append([]string{}, snap.Acceptance...),
		Priority:     strings.TrimSpace(req.Priority),
		Followers:    splitValueStrings(req.Values, "followers"),
		SolutionRefs: splitValueStrings(req.Values, "solution_refs"),
		Custom:       custom,
	}
	if fields.Criteria == nil {
		fields.Criteria = []string{}
	}
	if fields.Custom == nil {
		fields.Custom = map[string]any{}
	}
	if ValidUUID(req.Owner) {
		fields.Owner = &SplitOwner{Type: SplitOwnerTypeUser, ID: req.Owner}
	}
	return fields, unmapped
}

func splitEpicPrefill(epic EpicRecord, req RequirementRecord, snap SplitRequirementSnapshot, solutions []string, fieldDefs map[string]FieldDef) (SplitNodeFields, []string) {
	fields, unmapped := splitRequirementPrefill(req, snap, fieldDefs)
	fields.Title = strings.TrimSpace(epic.Title)
	fields.SolutionRefs = append([]string{}, solutions...)
	if len(fields.Criteria) == 0 {
		fields.Criteria = []string{}
	}
	return fields, unmapped
}

func splitStoryPrefill(story StoryRecord, fieldDefs map[string]FieldDef) (SplitNodeFields, []string) {
	custom, unmapped := splitMappedCustomFields(story.Custom, fieldDefs)
	fields := SplitNodeFields{
		Title:        strings.TrimSpace(story.Title),
		Description:  story.Description,
		Criteria:     append([]string{}, story.Criteria...),
		Followers:    append([]string{}, story.Followers...),
		SolutionRefs: append([]string{}, story.SolutionRefs...),
		Custom:       custom,
	}
	if fields.Custom == nil {
		fields.Custom = map[string]any{}
	}
	if story.OwnerType == SplitOwnerTypeUser || story.OwnerType == SplitOwnerTypeAgent {
		if ValidUUID(story.OwnerID) {
			fields.Owner = &SplitOwner{Type: story.OwnerType, ID: story.OwnerID}
		}
	}
	return fields, unmapped
}

func splitValueString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := values[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return typed
			}
		case map[string]any:
			if text, ok := typed["text"].(string); ok && strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

func splitValueStrings(values map[string]any, keys ...string) []string {
	for _, key := range keys {
		value, ok := values[key]
		if !ok || value == nil {
			continue
		}
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return []string{typed}
			}
		case map[string]any:
			if text, ok := typed["text"].(string); ok && strings.TrimSpace(text) != "" {
				return []string{text}
			}
		case []string:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if strings.TrimSpace(item) != "" {
					out = append(out, item)
				}
			}
			if len(out) > 0 {
				return out
			}
		case []any:
			out := make([]string, 0, len(typed))
			for _, item := range typed {
				if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
					out = append(out, text)
				}
			}
			if len(out) > 0 {
				return out
			}
		}
	}
	return []string{}
}

func sortedStrings(values []string) []string {
	out := append([]string{}, values...)
	sort.Strings(out)
	return out
}

// splitSnapshotHash hashes a canonical JSON projection covering the full
// ancestor chain, pinned versions, effective split policy, current confirmed
// baseline, roles and solution references. Any material change to those inputs
// changes the hash, so a stale options preview cannot confirm a write.
func splitSnapshotHash(src SplitResolvedSource) string {
	payload := map[string]any{
		"kind":              src.Kind,
		"id":                src.ID,
		"rev":               src.Rev,
		"title":             src.Title,
		"state":             src.State,
		"scope":             src.Scope,
		"template_id":       src.TemplateID,
		"template_rev":      src.TemplateRev,
		"policy_rev":        src.PolicyRev,
		"policy":            src.Policy,
		"baseline_id":       src.BaselineID,
		"baseline_no":       src.BaselineNo,
		"snapshot":          src.Snapshot,
		"ancestors":         src.Ancestors,
		"solution_refs":     sortedStrings(src.SolutionRefs),
		"solution_versions": src.Solutions,
		"unmapped_fields":   sortedStrings(src.UnmappedFields),
		"roles":             src.Requirement.Roles,
		"values":            src.Requirement.Values,
		"owner":             src.Requirement.Owner,
		"priority":          src.Requirement.Priority,
		"requirement": map[string]any{
			"id":               src.Requirement.ID,
			"rev":              src.Requirement.Rev,
			"state":            src.Requirement.State,
			"title":            src.Requirement.Title,
			"current_baseline": src.Requirement.CurrentBaseline,
			"owner":            src.Requirement.Owner,
			"priority":         src.Requirement.Priority,
		},
	}
	if src.Template != nil {
		payload["template_state"] = src.Template.State
		payload["template_rev_record"] = src.Template.Rev
	}
	if src.Baseline != nil {
		payload["baseline_rev"] = src.Baseline.Rev
		payload["baseline_snapshot"] = src.Baseline.Snapshot
	}
	if src.Epic != nil {
		payload["epic"] = map[string]any{
			"id":          src.Epic.ID,
			"rev":         src.Epic.Rev,
			"state":       src.Epic.State,
			"title":       src.Epic.Title,
			"baseline_id": src.Epic.BaselineID,
			"requirement": src.Epic.RequirementID,
		}
	}
	if src.Story != nil {
		payload["story"] = map[string]any{
			"id":            src.Story.ID,
			"rev":           src.Story.Rev,
			"state":         src.Story.State,
			"title":         src.Story.Title,
			"description":   src.Story.Description,
			"criteria":      src.Story.Criteria,
			"owner_type":    src.Story.OwnerType,
			"owner_id":      src.Story.OwnerID,
			"followers":     src.Story.Followers,
			"solution_refs": sortedStrings(src.Story.SolutionRefs),
			"custom":        src.Story.Custom,
			"baseline_id":   src.Story.BaselineID,
			"epic_id":       src.Story.EpicID,
		}
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RevalidateForWrite re-evaluates eligibility immediately before a write and
// verifies that the caller's previewed baseline and snapshot still match. It
// returns the fresh resolved source for guards and commit adapters.
func (r *SplitEligibilityResolver) RevalidateForWrite(ctx context.Context, ident Identity, kind, sourceID string, expectedBaselineID, expectedSnapshotHash string) (*SplitResolvedSource, *Error) {
	src, err := r.Resolve(ctx, ident, kind, sourceID)
	if err != nil {
		return nil, err
	}
	if expectedBaselineID != "" && src.BaselineID != expectedBaselineID {
		return src, newError(http.StatusConflict, "BASELINE_CHANGED", "baseline changed; refresh and review again", "baseline_id")
	}
	if expectedSnapshotHash != "" && src.SnapshotHash != expectedSnapshotHash {
		return src, newError(http.StatusConflict, "BASELINE_CHANGED", "source snapshot changed; refresh and review again", "snapshot_hash")
	}
	if err := SplitBlockersToError(src.Blockers); err != nil {
		return src, err
	}
	return src, nil
}

// NowUTC returns the normalized timestamp used by split services.
func splitNow(now func() time.Time) time.Time {
	if now == nil {
		return time.Now().UTC()
	}
	return now().UTC()
}

var _ = splitBlockerField
