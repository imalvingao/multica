package collabv1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// SplitTemplateAdapter resolves template scope for split policy routes.
type SplitTemplateAdapter struct {
	Templates TemplateStore
}

// TemplateScope implements SplitTemplatePort.
func (a *SplitTemplateAdapter) TemplateScope(ctx context.Context, templateID string) (Scope, bool, *Error) {
	if a == nil || a.Templates == nil {
		return Scope{}, false, ErrInternal()
	}
	rec, err := a.Templates.GetByID(ctx, templateID)
	if err != nil {
		if err.Code == CodeNotFound {
			return Scope{}, false, nil
		}
		return Scope{}, false, err
	}
	return rec.Scope, true, nil
}

type splitStoryLinker interface {
	ListLinks(ctx context.Context, tenantID, storyID string) ([]WorkLinkRecord, *Error)
}

// SplitSourceAdapter loads requirement, epic and story eligibility, trusted
// prefill, ancestor versions and existing downstream objects from the
// collabv1 research domain stores.
type SplitSourceAdapter struct {
	Requirements RequirementStore
	Epics        EpicStore
	Stories      StoryStore
	Baselines    BaselineStore
	Handovers    HandoverStore
	Templates    TemplateStore
	Solutions    SolutionStore
	Policies     SplitPolicyStore
}

var _ SplitSourcePort = (*SplitSourceAdapter)(nil)

func splitHashJSON(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func splitValueString(values map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := values[k]; ok {
			switch t := v.(type) {
			case string:
				if strings.TrimSpace(t) != "" {
					return t
				}
			case map[string]any:
				if s, ok := t["text"].(string); ok && strings.TrimSpace(s) != "" {
					return s
				}
			}
		}
	}
	return ""
}

func splitValueStrings(values map[string]any, keys ...string) []string {
	for _, k := range keys {
		if v, ok := values[k]; ok {
			switch t := v.(type) {
			case []any:
				out := []string{}
				for _, item := range t {
					if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
						out = append(out, s)
					}
				}
				if len(out) > 0 {
					return out
				}
			case []string:
				return append([]string{}, t...)
			}
		}
	}
	return []string{}
}

func (a *SplitSourceAdapter) policyFor(ctx context.Context, templateID string) (int64, SplitPolicyConfig) {
	if a.Policies == nil || !ValidUUID(templateID) {
		return 0, DefaultSplitPolicy()
	}
	rev, cfg, err := a.Policies.GetPolicy(ctx, templateID)
	if err != nil {
		return 0, DefaultSplitPolicy()
	}
	return rev, cfg
}

func (a *SplitSourceAdapter) loadTemplate(ctx context.Context, templateID string) (TemplateRecord, bool) {
	if a.Templates == nil || !ValidUUID(templateID) {
		return TemplateRecord{}, false
	}
	rec, err := a.Templates.GetByID(ctx, templateID)
	if err != nil {
		return TemplateRecord{}, false
	}
	return rec, true
}

func (a *SplitSourceAdapter) activeHandover(ctx context.Context, rec RequirementRecord) bool {
	if strings.TrimSpace(rec.HandoverLockID) != "" {
		return true
	}
	if a.Handovers == nil {
		return false
	}
	active := true
	list, err := a.Handovers.List(ctx, rec.Scope.TenantID, rec.Scope, HandoverFilter{
		SubjectKind: "requirement", SubjectID: rec.ID, Active: &active,
	})
	if err != nil {
		return true
	}
	for _, h := range list {
		if handoverActive(h.Status) {
			return true
		}
	}
	return false
}

func splitRequirementStateBlockers(state string) []SplitBlocker {
	switch state {
	case TemplateStateInDevelopment, TemplateStateAccepting, TemplateStateDone, TemplateStateClosed:
		return nil
	case TemplateStateHandingOver, TemplateStateBaselined:
		return []SplitBlocker{{Code: "HANDOVER_PENDING", Field: "handover"}}
	default:
		return []SplitBlocker{{Code: "NOT_RD_ALLOWED", Field: "state"}}
	}
}

func splitRoleBlockers(rec RequirementRecord) []SplitBlocker {
	for _, role := range rec.Roles {
		if len(role.Users) == 0 {
			return []SplitBlocker{{Code: CodeRoleUnmapped, Field: "roles." + role.Role}}
		}
	}
	return nil
}

type splitRequirementState struct {
	rec      RequirementRecord
	template TemplateRecord
	hasTmpl  bool
	baseline BaselineRecord
	hasBase  bool
	anc      map[string]string
}

func (a *SplitSourceAdapter) loadRequirementState(ctx context.Context, ident Identity, req RequirementRecord) (splitRequirementState, *Error) {
	st := splitRequirementState{rec: req, anc: map[string]string{"requirement": req.ID}}
	if req.Scope.TenantID != ident.TenantID {
		return st, ErrNotFound()
	}
	if t, ok := a.loadTemplate(ctx, req.TemplateID); ok {
		st.template = t
		st.hasTmpl = true
	}
	if a.Baselines != nil {
		base, err := a.Baselines.CurrentConfirmed(ctx, req.ID)
		if err == nil {
			st.baseline = base
			st.hasBase = true
		}
	}
	return st, nil
}

func (a *SplitSourceAdapter) requirementBlockers(ctx context.Context, st splitRequirementState) []SplitBlocker {
	var blockers []SplitBlocker
	if st.rec.Archived() {
		blockers = append(blockers, SplitBlocker{Code: "ARCHIVED", Field: "source"})
	}
	if !st.hasBase {
		blockers = append(blockers, SplitBlocker{Code: "BASELINE_REQUIRED", Field: "baseline"})
	}
	if a.activeHandover(ctx, st.rec) {
		blockers = append(blockers, SplitBlocker{Code: "HANDOVER_PENDING", Field: "handover"})
	}
	if st.hasTmpl && st.template.State == "archived" {
		blockers = append(blockers, SplitBlocker{Code: "NOT_RD_ALLOWED", Field: "template"})
	}
	blockers = append(blockers, splitRequirementStateBlockers(st.rec.State)...)
	blockers = append(blockers, splitRoleBlockers(st.rec)...)
	return blockers
}

func (a *SplitSourceAdapter) requirementPrefill(st splitRequirementState) SplitNodeFields {
	values := st.rec.Values
	fields := SplitNodeFields{
		Title:        strings.TrimSpace(st.rec.Title),
		Description:  splitValueString(values, "description", "background", "summary"),
		Criteria:     splitValueStrings(values, "acceptance_criteria", "criteria", "acceptance"),
		Priority:     strings.TrimSpace(st.rec.Priority),
		Followers:    []string{},
		SolutionRefs: []string{},
		Custom:       map[string]any{},
	}
	if ValidUUID(st.rec.Owner) {
		fields.Owner = &SplitActorRef{Type: "user", ID: st.rec.Owner}
	}
	if fields.Criteria == nil {
		fields.Criteria = []string{}
	}
	return fields
}

func (a *SplitSourceAdapter) requirementExisting(ctx context.Context, st splitRequirementState) []SplitExisting {
	if a.Epics == nil {
		return []SplitExisting{}
	}
	list, err := a.Epics.List(ctx, st.rec.Scope.TenantID, st.rec.Scope, EpicFilter{RequirementID: st.rec.ID})
	if err != nil {
		return []SplitExisting{}
	}
	out := []SplitExisting{}
	for _, e := range list {
		if e.Archived() {
			continue
		}
		out = append(out, SplitExisting{Kind: SplitKindEpic, ID: e.ID, Title: e.Title})
	}
	return out
}

func (a *SplitSourceAdapter) Load(ctx context.Context, ident Identity, kind, sourceID string) (SplitSourceContext, *Error) {
	switch kind {
	case SplitSourceRequirement:
		return a.loadRequirement(ctx, ident, sourceID)
	case SplitSourceEpic:
		return a.loadEpic(ctx, ident, sourceID)
	case SplitSourceStory:
		return a.loadStory(ctx, ident, sourceID)
	default:
		return SplitSourceContext{}, ErrInvalidField("kind", "kind must be requirement, epic or story")
	}
}

func (a *SplitSourceAdapter) loadRequirement(ctx context.Context, ident Identity, sourceID string) (SplitSourceContext, *Error) {
	if a.Requirements == nil {
		return SplitSourceContext{}, ErrInternal()
	}
	req, err := a.Requirements.GetByID(ctx, sourceID)
	if err != nil {
		return SplitSourceContext{}, err
	}
	if req.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	st, serr := a.loadRequirementState(ctx, ident, req)
	if serr != nil {
		return SplitSourceContext{}, serr
	}
	policyRev, policy := a.policyFor(ctx, req.TemplateID)
	blockers := a.requirementBlockers(ctx, st)
	baselineID := ""
	snapshot := map[string]any{
		"kind": SplitSourceRequirement, "id": req.ID, "rev": req.Rev, "title": req.Title, "state": req.State,
		"template_id": req.TemplateID, "template_rev": req.TemplateRev, "policy_rev": policyRev,
		"roles": req.Roles, "values": req.Values, "ancestors": st.anc,
	}
	if st.hasBase {
		baselineID = st.baseline.ID
		snapshot["baseline_id"] = st.baseline.ID
		snapshot["baseline_no"] = st.baseline.No
	} else {
		snapshot["baseline_id"] = req.CurrentBaseline
	}
	return SplitSourceContext{
		Kind: SplitSourceRequirement, ID: req.ID, Rev: req.Rev, Scope: req.Scope, Title: req.Title, Code: req.ID,
		BaselineID: baselineID, BaselineNo: baselineNoString(st),
		TemplateRev: req.TemplateRev, PolicyRev: policyRev, Policy: policy,
		Ancestors: st.anc, SolutionRefs: []string{}, Prefill: a.requirementPrefill(st),
		Blockers: blockers, Existing: a.requirementExisting(ctx, st),
		SnapshotHash: splitHashJSON(snapshot), Archived: req.Archived(),
	}, nil
}

func (a *SplitSourceAdapter) loadEpic(ctx context.Context, ident Identity, sourceID string) (SplitSourceContext, *Error) {
	if a.Epics == nil {
		return SplitSourceContext{}, ErrInternal()
	}
	epic, err := a.Epics.GetByID(ctx, sourceID)
	if err != nil {
		return SplitSourceContext{}, err
	}
	if epic.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	return a.epicContext(ctx, ident, epic)
}

func (a *SplitSourceAdapter) epicContext(ctx context.Context, ident Identity, epic EpicRecord) (SplitSourceContext, *Error) {
	if a.Requirements == nil {
		return SplitSourceContext{}, ErrInternal()
	}
	req, rerr := a.Requirements.GetByID(ctx, epic.RequirementID)
	if rerr != nil || req.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	st, serr := a.loadRequirementState(ctx, ident, req)
	if serr != nil {
		return SplitSourceContext{}, serr
	}
	policyRev, policy := a.policyFor(ctx, req.TemplateID)
	blockers := a.requirementBlockers(ctx, st)
	if epic.Archived() {
		blockers = append(blockers, SplitBlocker{Code: "ARCHIVED", Field: "source"})
	}
	if st.hasBase && epic.BaselineID != st.baseline.ID {
		blockers = append(blockers, SplitBlocker{Code: "BASELINE_CHANGED", Field: "baseline"})
	}
	anc := map[string]string{"epic": epic.ID, "requirement": req.ID}
	solutions := a.epicSolutionRefs(ctx, epic)
	snapshot := map[string]any{
		"kind": SplitSourceEpic, "id": epic.ID, "rev": epic.Rev, "title": epic.Title, "state": epic.State,
		"baseline_id": epic.BaselineID, "requirement_id": req.ID, "requirement_rev": req.Rev,
		"template_rev": req.TemplateRev, "policy_rev": policyRev, "ancestors": anc, "solution_refs": solutions,
	}
	existing := a.epicExisting(ctx, epic)
	return SplitSourceContext{
		Kind: SplitSourceEpic, ID: epic.ID, Rev: epic.Rev, Scope: epic.Scope, Title: epic.Title, Code: epic.Code,
		BaselineID: epic.BaselineID, BaselineNo: baselineNoString(st), TemplateRev: req.TemplateRev,
		PolicyRev: policyRev, Policy: policy, Ancestors: anc, SolutionRefs: solutions,
		Prefill:  SplitNodeFields{Title: strings.TrimSpace(epic.Title), Criteria: []string{}, Followers: []string{}, SolutionRefs: append([]string{}, solutions...), Custom: map[string]any{}},
		Blockers: blockers, Existing: existing, SnapshotHash: splitHashJSON(snapshot), Archived: epic.Archived(),
	}, nil
}

func baselineNoString(st splitRequirementState) string {
	if !st.hasBase {
		return ""
	}
	return fmt.Sprint(st.baseline.No)
}

func (a *SplitSourceAdapter) epicSolutionRefs(ctx context.Context, epic EpicRecord) []string {
	if a.Solutions == nil {
		return []string{}
	}
	list, err := a.Solutions.List(ctx, epic.Scope.TenantID, epic.Scope, SolutionFilter{EpicID: epic.ID})
	if err != nil {
		return []string{}
	}
	out := []string{}
	for _, s := range list {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	sort.Strings(out)
	return out
}

func (a *SplitSourceAdapter) epicExisting(ctx context.Context, epic EpicRecord) []SplitExisting {
	if a.Stories == nil {
		return []SplitExisting{}
	}
	list, err := a.Stories.List(ctx, epic.Scope.TenantID, epic.Scope, StoryFilter{EpicID: epic.ID})
	if err != nil {
		return []SplitExisting{}
	}
	out := []SplitExisting{}
	for _, s := range list {
		if s.Archived() {
			continue
		}
		out = append(out, SplitExisting{Kind: SplitKindStory, ID: s.ID, Title: s.Title})
	}
	return out
}

func (a *SplitSourceAdapter) loadStory(ctx context.Context, ident Identity, sourceID string) (SplitSourceContext, *Error) {
	if a.Stories == nil || a.Epics == nil {
		return SplitSourceContext{}, ErrInternal()
	}
	story, err := a.Stories.GetByID(ctx, sourceID)
	if err != nil {
		return SplitSourceContext{}, err
	}
	if story.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	epic, eerr := a.Epics.GetByID(ctx, story.EpicID)
	if eerr != nil || epic.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	req, rerr := a.Requirements.GetByID(ctx, epic.RequirementID)
	if rerr != nil || req.Scope.TenantID != ident.TenantID {
		return SplitSourceContext{}, ErrNotFound()
	}
	st, serr := a.loadRequirementState(ctx, ident, req)
	if serr != nil {
		return SplitSourceContext{}, serr
	}
	policyRev, policy := a.policyFor(ctx, req.TemplateID)
	blockers := a.requirementBlockers(ctx, st)
	if story.Archived() {
		blockers = append(blockers, SplitBlocker{Code: "ARCHIVED", Field: "source"})
	}
	if epic.Archived() {
		blockers = append(blockers, SplitBlocker{Code: "ARCHIVED", Field: "epic"})
	}
	if st.hasBase && story.BaselineID != "" && story.BaselineID != st.baseline.ID {
		blockers = append(blockers, SplitBlocker{Code: "BASELINE_CHANGED", Field: "baseline"})
	}
	primary := ""
	existing := []SplitExisting{}
	if linker, ok := a.Stories.(splitStoryLinker); ok {
		if links, lerr := linker.ListLinks(ctx, ident.TenantID, story.ID); lerr == nil {
			for _, l := range links {
				if l.IssueID == "" {
					continue
				}
				if l.Primary {
					primary = l.IssueID
					existing = append(existing, SplitExisting{Kind: SplitKindIssue, ID: l.IssueID, Title: ""})
				}
			}
		}
	}
	anc := map[string]string{"story": story.ID, "epic": epic.ID, "requirement": req.ID}
	refs := append([]string{}, story.SolutionRefs...)
	snapshot := map[string]any{
		"kind": SplitSourceStory, "id": story.ID, "rev": story.Rev, "title": story.Title, "state": story.State,
		"baseline_id": story.BaselineID, "epic_id": epic.ID, "epic_rev": epic.Rev,
		"requirement_id": req.ID, "requirement_rev": req.Rev, "template_rev": req.TemplateRev,
		"policy_rev": policyRev, "ancestors": anc, "solution_refs": refs, "existing_primary": primary,
	}
	prefill := SplitNodeFields{
		Title: strings.TrimSpace(story.Title), Description: story.Description,
		Criteria: append([]string{}, story.Criteria...), Priority: "",
		Followers: append([]string{}, story.Followers...), SolutionRefs: refs, Custom: map[string]any{},
	}
	if prefill.Criteria == nil {
		prefill.Criteria = []string{}
	}
	if story.OwnerType != "" && ValidUUID(story.OwnerID) {
		prefill.Owner = &SplitActorRef{Type: story.OwnerType, ID: story.OwnerID}
	}
	return SplitSourceContext{
		Kind: SplitSourceStory, ID: story.ID, Rev: story.Rev, Scope: story.Scope, Title: story.Title, Code: story.ID,
		BaselineID: story.BaselineID, BaselineNo: baselineNoString(st), TemplateRev: req.TemplateRev,
		PolicyRev: policyRev, Policy: policy, Ancestors: anc, SolutionRefs: refs,
		Prefill: prefill, Blockers: blockers, Existing: existing, ExistingPrimaryID: primary,
		SnapshotHash: splitHashJSON(snapshot), Archived: story.Archived(),
	}, nil
}

// ---- commit port ----

// SplitPGCommitAdapter writes confirmed epic and story nodes inside the
// ambient transaction. Issue and sub-issue creation is not available on this
// server, so IssueSupported reports false and the service disables those
// layers instead of weakening the single-transaction guarantee.
type SplitPGCommitAdapter struct {
	db        PGExecutor
	tx        PGTxBeginner
	Epics     EpicStore
	Stories   StoryStore
	issuePort bool
}

var _ SplitCommitPort = (*SplitPGCommitAdapter)(nil)

// NewSplitPGCommitAdapter builds the production commit adapter over a
// PostgreSQL executor. Stores are constructed with the ambient transaction
// binding so the whole batch commits or rolls back with the confirm receipt.
func NewSplitPGCommitAdapter(db PGExecutor, tx PGTxBeginner) *SplitPGCommitAdapter {
	bound := bindTxDB(db)
	epics := NewPGEpicStoreWithTx(bound, tx)
	stories := NewPGStoryStoreWithTx(bound, tx)
	return &SplitPGCommitAdapter{db: bound, tx: bindTxStarter(tx), Epics: epics, Stories: stories}
}

// SetIssuePort enables issue creation when a transactional issue port is
// supplied. It exists for the B3a extension point; the default build keeps
// issue layers disabled.
func (a *SplitPGCommitAdapter) SetIssuePort(enabled bool) { a.issuePort = enabled }

func (a *SplitPGCommitAdapter) IssueSupported() bool { return a != nil && a.issuePort }

func splitOwnerFromFields(fields SplitNodeFields, allowAgent bool) (ownerType, ownerID, userID string) {
	if fields.Owner == nil {
		return "", "", ""
	}
	id := strings.TrimSpace(fields.Owner.ID)
	if !ValidUUID(id) {
		return "", "", ""
	}
	switch fields.Owner.Type {
	case "user":
		return "user", id, id
	case "agent":
		if allowAgent {
			return "agent", id, ""
		}
	}
	return "", "", ""
}

func splitFilterUUIDs(list []string, limit int) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range list {
		v := strings.TrimSpace(raw)
		if !ValidUUID(v) || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func (a *SplitPGCommitAdapter) Commit(ctx context.Context, req SplitCommitRequest) ([]SplitResultItem, *Error) {
	if a == nil || a.Epics == nil || a.Stories == nil {
		return nil, ErrInternal()
	}
	if contextTxFrom(ctx) == nil && a.tx == nil {
		return nil, ErrInternal()
	}
	b := req.Batch
	now := time.Now().UTC()
	if !now.IsZero() && !b.CreatedAt.IsZero() && now.Before(b.CreatedAt) {
		now = b.CreatedAt
	}
	created := map[string]SplitResultItem{}
	items := make([]SplitResultItem, 0, len(req.Nodes))
	actor := req.Identity.ActorID()
	for _, n := range req.Nodes {
		var parentID *string
		if n.ParentLocalID != nil {
			if p, ok := created[*n.ParentLocalID]; ok {
				copyID := p.ID
				parentID = &copyID
			}
		}
		switch n.Kind {
		case SplitKindEpic:
			if b.Source.Kind != SplitSourceRequirement {
				return nil, errSplitInvalidTree("epic nodes require a requirement source")
			}
			if !ValidUUID(b.BaselineID) {
				return nil, errSplitBaselineRequired("baseline")
			}
			owner, _, userID := splitOwnerFromFields(n.Fields, true)
			rec := EpicRecord{
				Scope: b.Scope, Title: strings.TrimSpace(n.Fields.Title), State: EpicStateDraft,
				BaselineID: b.BaselineID, RequirementID: b.Source.ID,
				OwnerID: userID, Followers: splitFilterUUIDs(n.Fields.Followers, 50), Progress: 0,
			}
			_ = owner
			out, err := a.Epics.Create(ctx, rec, actor, now)
			if err != nil {
				return nil, err
			}
			item := SplitResultItem{LocalID: n.LocalID, Kind: SplitKindEpic, ID: out.ID, Code: out.Code, ParentID: parentID}
			created[n.LocalID] = item
			items = append(items, item)
		case SplitKindStory:
			if b.Source.Kind != SplitSourceEpic {
				return nil, errSplitInvalidTree("story nodes require an epic source")
			}
			epicID := b.Source.ID
			if parentID != nil {
				if p, ok := created[*n.ParentLocalID]; ok && p.Kind == SplitKindEpic {
					epicID = p.ID
				}
			}
			if !ValidUUID(epicID) {
				return nil, errSplitInvalidTree("story node has no parent epic")
			}
			storyType := strings.TrimSpace(n.Fields.Type)
			if storyType == "" {
				storyType = SplitStoryTypeUser
			}
			if storyType != SplitStoryTypeUser && storyType != SplitStoryTypeEnabler {
				return nil, errSplitInvalidTree("story type must be user_story or enabler_story")
			}
			ownerType, ownerID, _ := splitOwnerFromFields(n.Fields, true)
			rec := StoryRecord{
				Scope: b.Scope, EpicID: epicID, Type: storyType,
				Title: strings.TrimSpace(n.Fields.Title), Description: n.Fields.Description,
				State: EpicStateDraft, OwnerType: ownerType, OwnerID: ownerID,
				Followers:    splitFilterUUIDs(n.Fields.Followers, 50),
				SolutionRefs: append([]string{}, n.Fields.SolutionRefs...),
				Criteria:     append([]string{}, n.Fields.Criteria...),
				Custom:       n.Fields.Custom, StateLinkage: map[string]string{},
				BaselineID: b.BaselineID, Progress: 0,
			}
			if rec.Criteria == nil {
				rec.Criteria = []string{}
			}
			if rec.Custom == nil {
				rec.Custom = map[string]any{}
			}
			out, err := a.Stories.Create(ctx, rec, actor, now)
			if err != nil {
				return nil, err
			}
			pid := epicID
			item := SplitResultItem{LocalID: n.LocalID, Kind: SplitKindStory, ID: out.ID, Code: "", ParentID: &pid}
			created[n.LocalID] = item
			items = append(items, item)
		case SplitKindIssue, SplitKindSubIssue:
			return nil, errSplitPortUnavailable(n.Kind)
		default:
			return nil, errSplitInvalidTree("unknown node kind " + n.Kind)
		}
	}
	return items, nil
}

// ---- trace port ----

// SplitTraceAdapter reads the bidirectional trace graph from the research
// tables and work links. It validates read permission on the source object.
type SplitTraceAdapter struct {
	db     PGExecutor
	authz  *Authorizer
	Issues string
}

var _ SplitTracePort = (*SplitTraceAdapter)(nil)

func NewSplitTraceAdapter(db PGExecutor, authz *Authorizer) *SplitTraceAdapter {
	return &SplitTraceAdapter{db: bindTxDB(db), authz: authz}
}

func splitTraceEdgeKey(kind, id string) string { return kind + "/" + id }

func (a *SplitTraceAdapter) authorize(ctx context.Context, ident Identity, kind, resourceID string) (Scope, int64, *Error) {
	if a.authz == nil {
		return Scope{}, 0, ErrInternal()
	}
	var scope Scope
	var rev int64
	var tenantID string
	var err error
	switch kind {
	case SplitSourceRequirement:
		err = a.db.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, workspace_id::text, project_id::text, rev FROM collab.requirement WHERE id = $1::uuid`, resourceID).
			Scan(&tenantID, &scope.Kind, &scope.WorkspaceID, &scope.ProjectID, &rev)
	case SplitSourceEpic:
		err = a.db.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, workspace_id::text, project_id::text, rev FROM collab.epic WHERE id = $1::uuid`, resourceID).
			Scan(&tenantID, &scope.Kind, &scope.WorkspaceID, &scope.ProjectID, &rev)
	case SplitSourceStory:
		err = a.db.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, workspace_id::text, project_id::text, rev FROM collab.story WHERE id = $1::uuid`, resourceID).
			Scan(&tenantID, &scope.Kind, &scope.WorkspaceID, &scope.ProjectID, &rev)
	case "issue":
		// Issues have no tenant column: resolve tenant and scope through the
		// authenticated work link so cross-tenant lookups stay hidden.
		var scopeKind string
		var wsID, projID *string
		err = a.db.QueryRow(ctx, `SELECT tenant_id::text, scope_kind, workspace_id::text, project_id::text
			FROM collab.work_link WHERE issue_id = $1::uuid AND tenant_id = $2::uuid
			ORDER BY is_primary DESC, created_at ASC LIMIT 1`, resourceID, ident.TenantID).
			Scan(&tenantID, &scopeKind, &wsID, &projID)
		if err == nil {
			scope = Scope{Kind: ScopeKind(scopeKind), TenantID: tenantID}
			if wsID != nil {
				scope.WorkspaceID = *wsID
			}
			if projID != nil {
				scope.ProjectID = *projID
			}
			rev = 1
		}
	default:
		return Scope{}, 0, ErrInvalidField("kind", "unsupported trace kind")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return Scope{}, 0, ErrNotFound()
	}
	if err != nil {
		return Scope{}, 0, ErrInternal()
	}
	if tenantID != ident.TenantID {
		return Scope{}, 0, ErrNotFound()
	}
	scope.TenantID = tenantID
	perm := splitSourcePerm(kind)
	if kind == "issue" {
		perm = PermStoryRead
	}
	if _, aerr := a.authz.AuthorizeObject(ctx, ident, perm, scope, &ResourceMeta{ID: resourceID, Kind: kind, Subtype: kind, Scope: scope, Rev: rev}); aerr != nil {
		return Scope{}, 0, aerr
	}
	return scope, rev, nil
}

type SplitTraceRow struct {
	kind, id, code, title, status, workspaceID, projectID string
	rev                                                   int64
}

func (a *SplitTraceAdapter) loadNode(ctx context.Context, kind, id string) (SplitTraceRow, bool) {
	var row SplitTraceRow
	var err error
	var ws, proj *string
	switch kind {
	case SplitSourceRequirement:
		err = a.db.QueryRow(ctx, `SELECT title, state, rev, workspace_id::text, project_id::text FROM collab.requirement WHERE id = $1::uuid`, id).
			Scan(&row.title, &row.status, &row.rev, &ws, &proj)
	case SplitSourceEpic:
		err = a.db.QueryRow(ctx, `SELECT code, title, state, rev, workspace_id::text, project_id::text FROM collab.epic WHERE id = $1::uuid`, id).
			Scan(&row.code, &row.title, &row.status, &row.rev, &ws, &proj)
	case SplitSourceStory:
		err = a.db.QueryRow(ctx, `SELECT title, state, rev, workspace_id::text, project_id::text FROM collab.story WHERE id = $1::uuid`, id).
			Scan(&row.title, &row.status, &row.rev, &ws, &proj)
	case "issue":
		var number string
		err = a.db.QueryRow(ctx, `SELECT number::text, title, status FROM issue WHERE id = $1::uuid`, id).
			Scan(&number, &row.title, &row.status)
		if err == nil {
			row.code = "#" + number
		}
	default:
		return row, false
	}
	if err != nil {
		return row, false
	}
	row.id = id
	row.kind = kind
	if ws != nil {
		row.workspaceID = *ws
	}
	if proj != nil {
		row.projectID = *proj
	}
	return row, true
}

// Trace implements SplitTracePort for requirement, epic, story and issue
// nodes. It returns ancestors, descendants and issue links reachable from the
// requested object within the caller's tenant.
func (a *SplitTraceAdapter) Trace(ctx context.Context, ident Identity, kind, resourceID, cursor string, limit int) (SplitTraceView, *Error) {
	if a == nil || a.db == nil {
		return SplitTraceView{}, ErrInternal()
	}
	if _, _, err := a.authorize(ctx, ident, kind, resourceID); err != nil {
		return SplitTraceView{}, err
	}
	if cursor != "" {
		// Cursors are opaque offsets in this adapter; the graph is bounded by
		// the one-to-many shape of the domain.
		if _, perr := parseTraceCursor(cursor); perr != nil {
			return SplitTraceView{}, perr
		}
	}
	nodes := []SplitTraceNode{}
	edges := []SplitTraceEdge{}
	seen := map[string]bool{}
	addNode := func(row SplitTraceRow) {
		key := splitTraceEdgeKey(row.kind, row.id)
		if seen[key] {
			return
		}
		seen[key] = true
		nodes = append(nodes, SplitTraceNode{Kind: row.kind, ID: row.id, Code: row.code, Title: row.title, Rev: row.rev, Status: row.status, URL: ""})
	}
	addEdge := func(fromKind, fromID, toKind, toID, typ string, primary bool) {
		edges = append(edges, SplitTraceEdge{From: splitTraceEdgeKey(fromKind, fromID), To: splitTraceEdgeKey(toKind, toID), Type: typ, Primary: primary})
	}
	addIssueAndLinks := func(storyID string) {
		rows, err := a.db.Query(ctx, `SELECT issue_id::text, is_primary FROM collab.work_link WHERE story_id = $1::uuid AND issue_id IS NOT NULL ORDER BY is_primary DESC, created_at ASC`, storyID)
		if err != nil {
			return
		}
		defer rows.Close()
		for rows.Next() {
			var issueID string
			var primary bool
			if serr := rows.Scan(&issueID, &primary); serr != nil {
				continue
			}
			if row, ok := a.loadNode(ctx, "issue", issueID); ok {
				addNode(row)
				addEdge(SplitSourceStory, storyID, "issue", issueID, "work_link", primary)
			}
		}
	}
	var expandEpic func(string, bool)
	expandRequirement := func(reqID string) {
		rows, err := a.db.Query(ctx, `SELECT id::text FROM collab.epic WHERE requirement_id = $1::uuid AND archived_at IS NULL ORDER BY id`, reqID)
		if err != nil {
			return
		}
		epicIDs := []string{}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				epicIDs = append(epicIDs, id)
			}
		}
		rows.Close()
		for _, epicID := range epicIDs {
			if row, ok := a.loadNode(ctx, SplitSourceEpic, epicID); ok {
				addNode(row)
				addEdge(SplitSourceRequirement, reqID, SplitSourceEpic, epicID, "contains", true)
			}
			expandEpic(epicID, false)
		}
	}
	expandEpic = func(epicID string, includeReq bool) {
		if includeReq {
			reqRows, err := a.db.Query(ctx, `SELECT requirement_id::text FROM collab.epic WHERE id = $1::uuid`, epicID)
			if err == nil {
				var reqID string
				if reqRows.Next() && reqRows.Scan(&reqID) == nil {
					if row, ok := a.loadNode(ctx, SplitSourceRequirement, reqID); ok {
						addNode(row)
						addEdge(SplitSourceRequirement, reqID, SplitSourceEpic, epicID, "contains", true)
					}
				}
				reqRows.Close()
			}
		}
		rows, err := a.db.Query(ctx, `SELECT id::text FROM collab.story WHERE epic_id = $1::uuid AND archived_at IS NULL ORDER BY id`, epicID)
		if err != nil {
			return
		}
		storyIDs := []string{}
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				storyIDs = append(storyIDs, id)
			}
		}
		rows.Close()
		for _, storyID := range storyIDs {
			if row, ok := a.loadNode(ctx, SplitSourceStory, storyID); ok {
				addNode(row)
				addEdge(SplitSourceEpic, epicID, SplitSourceStory, storyID, "contains", true)
			}
			addIssueAndLinks(storyID)
		}
	}
	switch kind {
	case SplitSourceRequirement:
		if row, ok := a.loadNode(ctx, SplitSourceRequirement, resourceID); ok {
			addNode(row)
		}
		expandRequirement(resourceID)
	case SplitSourceEpic:
		if row, ok := a.loadNode(ctx, SplitSourceEpic, resourceID); ok {
			addNode(row)
		}
		expandEpic(resourceID, true)
	case SplitSourceStory:
		if row, ok := a.loadNode(ctx, SplitSourceStory, resourceID); ok {
			addNode(row)
		}
		var epicID string
		if err := a.db.QueryRow(ctx, `SELECT epic_id::text FROM collab.story WHERE id = $1::uuid`, resourceID).Scan(&epicID); err == nil {
			if row, ok := a.loadNode(ctx, SplitSourceEpic, epicID); ok {
				addNode(row)
				addEdge(SplitSourceEpic, epicID, SplitSourceStory, resourceID, "contains", true)
			}
			expandEpic(epicID, true)
		}
		addIssueAndLinks(resourceID)
	case "issue":
		if row, ok := a.loadNode(ctx, "issue", resourceID); ok {
			addNode(row)
		}
		rows, err := a.db.Query(ctx, `SELECT story_id::text, is_primary FROM collab.work_link WHERE issue_id = $1::uuid`, resourceID)
		if err == nil {
			for rows.Next() {
				var storyID string
				var primary bool
				if rows.Scan(&storyID, &primary) == nil {
					addEdge(SplitSourceStory, storyID, "issue", resourceID, "work_link", primary)
					var epicID string
					if a.db.QueryRow(ctx, `SELECT epic_id::text FROM collab.story WHERE id = $1::uuid`, storyID).Scan(&epicID) == nil {
						if row, ok := a.loadNode(ctx, SplitSourceEpic, epicID); ok {
							addNode(row)
							addEdge(SplitSourceEpic, epicID, SplitSourceStory, storyID, "contains", true)
						}
						expandEpic(epicID, true)
					}
					if row, ok := a.loadNode(ctx, SplitSourceStory, storyID); ok {
						addNode(row)
					}
				}
			}
			rows.Close()
		}
	}
	if len(nodes) > limit {
		nodes = nodes[:limit]
	}
	return SplitTraceView{Nodes: nodes, Edges: edges}, nil
}

func parseTraceCursor(cursor string) (int, *Error) {
	var n int
	if _, err := fmt.Sscanf(cursor, "%d", &n); err != nil || n < 0 {
		return 0, ErrInvalidField("cursor", "invalid trace cursor")
	}
	return n, nil
}
