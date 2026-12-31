package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ---- flexible story request fields ----

type flexBool struct {
	Set     bool
	Null    bool
	Invalid bool
	Value   bool
}

func (f *flexBool) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Null = true
		return nil
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		f.Invalid = true
		return nil
	}
	f.Value = b
	return nil
}

type flexRaw struct {
	Set     bool
	Null    bool
	Invalid bool
	Raw     json.RawMessage
}

func (f *flexRaw) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Null = true
		return nil
	}
	if len(trimmed) == 0 {
		f.Invalid = true
		return nil
	}
	f.Raw = append([]byte(nil), trimmed...)
	return nil
}

type storyOwnerValue struct {
	Set     bool
	Null    bool
	Invalid bool
	Type    string
	ID      string
}

func (v *storyOwnerValue) UnmarshalJSON(data []byte) error {
	v.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		v.Null = true
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		v.Type = "user"
		v.ID = strings.TrimSpace(s)
		return nil
	}
	var obj struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		v.Invalid = true
		return nil
	}
	v.Type = strings.TrimSpace(obj.Type)
	v.ID = strings.TrimSpace(obj.ID)
	if v.Type == "" || v.ID == "" {
		v.Invalid = true
	}
	return nil
}

func (v storyOwnerValue) validate(field string) (string, string, *Error) {
	if v.Invalid {
		return "", "", ErrInvalidField(field, field+" must be a canonical UUID or an object with type user/agent and canonical UUID id")
	}
	if v.Null || v.ID == "" {
		return "", "", nil
	}
	typ, err := storyOwnerTypeLabel(v.Type)
	if err != nil {
		copied := *err
		copied.Field = field
		return "", "", &copied
	}
	if !ValidUUID(v.ID) || strings.ToLower(v.ID) != v.ID {
		return "", "", ErrInvalidField(field, field+" id must be a canonical UUID")
	}
	return typ, v.ID, nil
}

// ---- request DTOs ----

type storyCreateRequest struct {
	Scope        *Scope          `json:"scope"`
	Epic         flexString      `json:"epic"`
	Type         flexString      `json:"type"`
	Title        flexString      `json:"title"`
	Description  flexString      `json:"description"`
	State        flexString      `json:"state"`
	Owner        storyOwnerValue `json:"owner"`
	Followers    flexStringList  `json:"followers"`
	SolutionRefs flexStringList  `json:"solution_refs"`
	Criteria     flexStringList  `json:"criteria"`
	Custom       flexRaw         `json:"custom"`
	StateLinkage flexRaw         `json:"state_linkage"`
	Progress     flexInt         `json:"progress"`
}

func (r *storyCreateRequest) RequestScope() *Scope { return r.Scope }

type storyPatchRequest struct {
	Type         flexString      `json:"type"`
	Title        flexString      `json:"title"`
	Description  flexString      `json:"description"`
	State        flexString      `json:"state"`
	Owner        storyOwnerValue `json:"owner"`
	Followers    flexStringList  `json:"followers"`
	SolutionRefs flexStringList  `json:"solution_refs"`
	Criteria     flexStringList  `json:"criteria"`
	Custom       flexRaw         `json:"custom"`
	StateLinkage flexRaw         `json:"state_linkage"`
	Progress     flexInt         `json:"progress"`
}

type storyEvidenceRequest struct {
	Issue        flexString `json:"issue"`
	Run          flexString `json:"run"`
	PR           flexString `json:"pr"`
	Test         flexString `json:"test"`
	Delivery     flexString `json:"delivery"`
	TestRef      flexString `json:"test_ref"`
	DeliveryNote flexString `json:"delivery_note"`
}

type storyLinkRequest struct {
	Issue     flexString            `json:"issue"`
	Primary   flexBool              `json:"primary"`
	Iteration flexString            `json:"iteration"`
	Release   flexString            `json:"release"`
	Evidence  *storyEvidenceRequest `json:"evidence"`
}

type storyDispatchRequest struct {
	Issue         flexString      `json:"issue"`
	SubIssues     flexStringList  `json:"sub_issues"`
	Assignee      storyOwnerValue `json:"assignee"`
	Stage         flexString      `json:"stage"`
	GenerateIssue flexBool        `json:"generate_issue"`
	Title         flexString      `json:"title"`
	Description   flexString      `json:"description"`
}

// ---- service ----

// StoryDeps bundles stores used by the story delivery routes.
type StoryDeps struct {
	Stories      StoryDeliveryStore
	Epics        EpicStore
	Solutions    SolutionStore
	Baselines    BaselineStore
	Requirements RequirementStore
	Templates    TemplateStore
	Planning     PlanningStore
	Upstream     StoryIssuePort
	// UpstreamPG is the underlying PostgreSQL issue read port used for
	// transactional target revalidation even when Upstream is wrapped with an
	// issue-creation adapter.
	UpstreamPG *PGStoryUpstreamPort
	Tx         PGTxBeginner
}

type StoryService struct {
	Stories      StoryDeliveryStore
	Epics        EpicStore
	Solutions    SolutionStore
	Baselines    BaselineStore
	Requirements RequirementStore
	Templates    TemplateStore
	Planning     PlanningStore
	Upstream     StoryIssuePort
	Tx           PGTxBeginner
	Audit        AuditSink
	Now          func() time.Time
	authz        *Authorizer
}

func NewStoryService(deps StoryDeps) *StoryService {
	return &StoryService{
		Stories: deps.Stories, Epics: deps.Epics, Solutions: deps.Solutions,
		Baselines: deps.Baselines, Requirements: deps.Requirements,
		Templates: deps.Templates, Planning: deps.Planning, Upstream: deps.Upstream,
		Tx:    bindTxStarter(deps.Tx),
		Audit: NopAuditSink{}, Now: time.Now,
	}
}

func (s *StoryService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func storyLoader(store StoryStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return storyResourceMeta(rec), nil
	}
}

// RegisterStoryRoutes mounts the full story slice: CRUD, links, dispatch, and
// evidence/trace detail.
func RegisterStoryRoutes(rt *Router, deps StoryDeps) *StoryService {
	if rt == nil {
		panic("collabv1: router is required for story routes")
	}
	if deps.Stories == nil {
		panic("collabv1: story store is required")
	}
	if deps.Epics == nil {
		panic("collabv1: epic store is required for story routes")
	}
	svc := NewStoryService(deps)
	if pgStore, ok := deps.Stories.(*PGStoryStore); ok {
		upstreamPG := deps.UpstreamPG
		if upstreamPG == nil {
			if port, ok := deps.Upstream.(*PGStoryUpstreamPort); ok {
				upstreamPG = port
			}
		}
		if upstreamPG != nil {
			pgStore.SetUpstreamPort(upstreamPG)
		}
	}
	if memStory, ok := deps.Stories.(*MemoryStoryStore); ok {
		if memPlanning, ok := deps.Planning.(*MemoryPlanningStore); ok {
			if memSync, ok := memPlanning.SyncStore().(*MemorySyncStore); ok {
				memStory.SetSyncStore(memSync)
			}
		}
	}
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := storyLoader(deps.Stories)
	rt.RegisterEndpoint(http.MethodGet, "/stories", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/stories", nil, func() any { return &storyCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/stories/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/stories/{id}", loader, nil, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodDelete, "/stories/{id}", loader, nil, svc.handleArchive)
	rt.RegisterEndpoint(http.MethodPost, "/stories/{id}/links", loader, func() any { return &storyLinkRequest{} }, svc.handleLinks)
	rt.RegisterEndpoint(http.MethodPost, "/stories/{id}/dispatch", loader, func() any { return &storyDispatchRequest{} }, svc.handleDispatch)
	return svc
}

func (s *StoryService) allowedActions(ctx context.Context, ident Identity, rec StoryRecord) []string {
	actions := []string{}
	if s == nil || s.authz == nil || rec.Archived() {
		return actions
	}
	a := s.authz
	if !a.tenantModeEnabled() || ident.PlatformAdmin {
		return actions
	}
	scope := rec.Scope
	if scope.TenantID == "" || scope.Validate() != nil {
		return actions
	}
	if ident.TenantID != "" && ident.TenantID != scope.TenantID {
		return actions
	}
	access, err := a.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return actions
	}
	if err := a.checkAccess(ident, scope, access, true); err != nil {
		return actions
	}
	readable, allowErr := a.allowed(ctx, ident, access, scope, PermStoryRead)
	if allowErr != nil || !readable {
		return actions
	}
	can := func(perm Permission) bool {
		spec, ok := LookupPermission(perm)
		if !ok || (spec.HumanOnly && !ident.IsHuman()) {
			return false
		}
		allowed, allowErr := a.allowed(ctx, ident, access, scope, perm)
		return allowErr == nil && allowed
	}
	if can(PermStoryUpdate) {
		actions = append(actions, "update")
	}
	if can(PermStoryArchive) {
		actions = append(actions, "archive")
	}
	if can(PermStoryDispatch) {
		actions = append(actions, "dispatch")
	}
	return actions
}

func (s *StoryService) authorizeParentEpic(ctx context.Context, ident Identity, epic EpicRecord, requested Scope) *Error {
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermEpicRead, requested, epicResourceMeta(epic)); authErr != nil {
		return withEpicNotFoundField(authErr)
	}
	if s.authz == nil && epic.Scope.TenantID != requested.TenantID {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermEpicRead, requested, epic.Scope, epicResourceMeta(epic), assocErr, map[string]any{"relation": "epic"})
		return withEpicNotFoundField(assocErr)
	}
	return nil
}

func (s *StoryService) loadParentEpic(ctx context.Context, ident Identity, story StoryRecord) (EpicRecord, *Error) {
	if s.Epics == nil {
		return EpicRecord{}, ErrInternal()
	}
	epic, err := s.Epics.GetByID(ctx, story.EpicID)
	if err != nil {
		if err.Code == CodeNotFound {
			return EpicRecord{}, withEpicNotFoundField(ErrNotFound())
		}
		return EpicRecord{}, err
	}
	if authErr := s.authorizeParentEpic(ctx, ident, epic, story.Scope); authErr != nil {
		return EpicRecord{}, authErr
	}
	if epic.Archived() {
		return EpicRecord{}, epicArchivedError()
	}
	return epic, nil
}

// loadPinnedBaseline validates the baseline pinned by an existing epic for
// story delivery writes. A pinned baseline remains usable after a confirmed
// change supersedes it, as long as it was confirmed by a human (confirmed_at
// is set) and its requirement is still readable and unarchived.
func (s *StoryService) loadPinnedBaseline(ctx context.Context, ident Identity, perm Permission, baselineID string, scope Scope) (BaselineRecord, RequirementRecord, *Error) {
	if s.Baselines == nil || s.Requirements == nil {
		return BaselineRecord{}, RequirementRecord{}, ErrInternal()
	}
	baseline, err := s.Baselines.GetByID(ctx, baselineID)
	if err != nil {
		if err.Code == CodeNotFound {
			return BaselineRecord{}, RequirementRecord{}, newError(http.StatusConflict, CodeBaselineRequired, "baseline must be confirmed", "baseline")
		}
		return BaselineRecord{}, RequirementRecord{}, err
	}
	target := &ResourceMeta{Kind: "story", Subtype: "story", Scope: scope}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermBaselineRead, scope, baselineResourceMeta(baseline)); authErr != nil {
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(authErr, "baseline")
	}
	if s.authz == nil && baseline.Scope.TenantID != scope.TenantID {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermBaselineRead, scope, baseline.Scope, baselineResourceMeta(baseline), assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(assocErr, "baseline")
	}
	if assocErr := ValidateAssociationScopes(scope, baseline.Scope); assocErr != nil {
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, perm, scope, baseline.Scope, target, assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	pinnedStateOK := baseline.State == "confirmed" || baseline.State == "superseded"
	if !pinnedStateOK || baseline.ConfirmedAt == nil || strings.TrimSpace(baseline.RequirementID) == "" {
		return BaselineRecord{}, RequirementRecord{}, newError(http.StatusConflict, CodeBaselineRequired, "baseline must be confirmed", "baseline")
	}
	requirement, reqErr := s.Requirements.GetByID(ctx, baseline.RequirementID)
	if reqErr != nil {
		if reqErr.Code == CodeNotFound {
			return BaselineRecord{}, RequirementRecord{}, newError(http.StatusConflict, CodeBaselineRequired, "baseline must be confirmed", "baseline")
		}
		return BaselineRecord{}, RequirementRecord{}, reqErr
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermRequirementRead, scope, requirementResourceMeta(requirement)); authErr != nil {
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(authErr, "baseline")
	}
	if baseline.Scope.TenantID != scope.TenantID || requirement.Scope.TenantID != scope.TenantID {
		assocErr := ErrNotFound()
		if s.authz == nil {
			if requirement.Scope.TenantID != scope.TenantID {
				auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermRequirementRead, scope, requirement.Scope, requirementResourceMeta(requirement), assocErr, map[string]any{"relation": "requirement"})
			} else {
				auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermBaselineRead, scope, baseline.Scope, baselineResourceMeta(baseline), assocErr, map[string]any{"relation": "baseline"})
			}
		}
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(assocErr, "baseline")
	}
	if !baselineScopeMatches(baseline.Scope, requirement.Scope) {
		assocErr := ErrScopeMismatch("baseline scope does not match the requirement scope")
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, perm, scope, requirement.Scope, target, assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	if assocErr := ValidateAssociationScopes(scope, requirement.Scope); assocErr != nil {
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, perm, scope, requirement.Scope, target, assocErr, map[string]any{"relation": "requirement"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	if requirement.Archived() {
		return BaselineRecord{}, RequirementRecord{}, ErrInvalidEdge("requirement is archived")
	}
	return baseline, requirement, nil
}

func (s *StoryService) templateLinkage(ctx context.Context, ident Identity, requested Scope, requirement RequirementRecord) map[string]string {
	if s.Templates == nil || requirement.TemplateID == "" || !ValidUUID(requirement.TemplateID) {
		return map[string]string{}
	}
	rec, err := s.Templates.GetByID(ctx, requirement.TemplateID)
	if err != nil || rec.Scope.TenantID != requested.TenantID {
		return map[string]string{}
	}
	meta := &ResourceMeta{ID: rec.ID, Kind: "template", Subtype: "template", Scope: rec.Scope, State: rec.State, Rev: rec.Rev}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermTemplateRead, requested, meta); authErr != nil {
		return map[string]string{}
	}
	return cloneStringMap(rec.StoryStateLinkage)
}

func parseStoryRawObject(raw flexRaw, field string) (map[string]any, *Error) {
	if !raw.Set || raw.Null {
		return map[string]any{}, nil
	}
	if raw.Invalid {
		return nil, ErrInvalidField(field, field+" must be a JSON object")
	}
	var out map[string]any
	if err := json.Unmarshal(raw.Raw, &out); err != nil || out == nil {
		return nil, ErrInvalidField(field, field+" must be a JSON object")
	}
	return out, nil
}

func parseStoryRawLinkage(raw flexRaw) (map[string]string, *Error) {
	if !raw.Set || raw.Null {
		return map[string]string{}, nil
	}
	if raw.Invalid {
		return nil, ErrInvalidField("state_linkage", "state_linkage must be an object mapping state slugs")
	}
	var out map[string]string
	if err := json.Unmarshal(raw.Raw, &out); err != nil || out == nil {
		return nil, ErrInvalidField("state_linkage", "state_linkage must be an object mapping state slugs")
	}
	return normalizeStoryStateLinkage(out)
}

func (s *StoryService) validateStorySolutionRefs(ctx context.Context, ident Identity, requested Scope, tenantID, epicID string, refs []string) *Error {
	if s.Solutions == nil {
		if len(refs) == 0 {
			return nil
		}
		return ErrInternal()
	}
	for _, refID := range refs {
		sol, err := s.Solutions.GetByID(ctx, refID)
		if err != nil {
			if err.Code == CodeNotFound {
				return ErrNotFoundWithField("solution_refs", "solution reference not found")
			}
			return err
		}
		if sol.Scope.TenantID != tenantID {
			return ErrNotFoundWithField("solution_refs", "solution reference not found")
		}
		if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermSolutionRead, requested, solutionResourceMeta(sol)); authErr != nil {
			if authErr.Code == CodeNotFound {
				return ErrNotFoundWithField("solution_refs", "solution reference not found")
			}
			return authErr
		}
		if sol.Archived() {
			return ErrInvalidEdge("solution reference is archived")
		}
		if sol.EpicID != epicID {
			return ErrInvalidEdge("solution reference must belong to the story epic")
		}
	}
	return nil
}

func ErrNotFoundWithField(field, message string) *Error {
	return newError(http.StatusNotFound, CodeNotFound, message, field)
}

func (s *StoryService) validateIssueForStory(ctx context.Context, story Scope, issueID, field string) (StoryIssue, *Error) {
	if s.Upstream == nil {
		return StoryIssue{}, ErrNotFoundWithField(field, field+" is not available")
	}
	issue, err := s.Upstream.LookupIssue(ctx, story.TenantID, issueID)
	if err != nil {
		if err.Code == CodeNotFound {
			return StoryIssue{}, ErrNotFoundWithField(field, field+" not found")
		}
		return StoryIssue{}, err
	}
	if issue.TenantID != story.TenantID || !ScopeCovers(story, issue.Scope()) {
		scoped := ErrScopeMismatch(field + " is outside the story scope")
		scoped.Field = field
		return StoryIssue{}, scoped
	}
	return issue, nil
}

func (s *StoryService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req storyCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Epic.Invalid || req.Epic.Null || strings.TrimSpace(req.Epic.Value) == "" {
		WriteError(w, r, withEpicNotFoundField(ErrNotFound()))
		return
	}
	epicID := strings.TrimSpace(req.Epic.Value)
	if !ValidUUID(epicID) || strings.ToLower(epicID) != epicID {
		WriteError(w, r, ErrInvalidField("epic", "epic must be a canonical UUID"))
		return
	}
	epicRec, epicErr := s.Epics.GetByID(r.Context(), epicID)
	if epicErr != nil {
		if epicErr.Code == CodeNotFound {
			WriteError(w, r, withEpicNotFoundField(ErrNotFound()))
			return
		}
		WriteError(w, r, epicErr)
		return
	}
	if authErr := s.authorizeParentEpic(r.Context(), ident, epicRec, scope); authErr != nil {
		WriteError(w, r, authErr)
		return
	}
	if epicRec.Archived() {
		WriteError(w, r, epicArchivedError())
		return
	}
	if assocErr := ValidateAssociationScopes(epicRec.Scope, scope); assocErr != nil {
		auditAssociationDenied(r.Context(), s.authz, s.Audit, ident, PermStoryCreate, scope, epicRec.Scope, &ResourceMeta{Kind: "story", Subtype: "story", Scope: scope}, assocErr, map[string]any{"relation": "epic"})
		WriteError(w, r, assocErr)
		return
	}
	baseline, requirement, baseErr := s.loadPinnedBaseline(r.Context(), ident, PermStoryCreate, epicRec.BaselineID, epicRec.Scope)
	if baseErr != nil {
		WriteError(w, r, baseErr)
		return
	}
	if req.Title.Invalid || req.Title.Null {
		WriteError(w, r, ErrInvalidField("title", "title is required"))
		return
	}
	title, err := normalizeEpicTitle(req.Title.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	description := ""
	if req.Description.Set {
		if req.Description.Invalid || req.Description.Null {
			WriteError(w, r, ErrInvalidField("description", "description must be a string"))
			return
		}
		description, err = normalizeStoryDescription(req.Description.Value, true)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	typ := StoryTypeUser
	if req.Type.Set {
		if req.Type.Invalid || req.Type.Null {
			WriteError(w, r, ErrInvalidField("type", "type must be user_story or enabler_story"))
			return
		}
		typ, err = normalizeStoryType(req.Type.Value, false)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	state := EpicStateDraft
	if req.State.Set {
		if req.State.Invalid || req.State.Null {
			WriteError(w, r, ErrInvalidField("state", "state must match ^[a-z][a-z0-9_-]{0,63}$"))
			return
		}
		state, err = normalizeStoryState(req.State.Value, false)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	ownerType, ownerID := "", ""
	if req.Owner.Set {
		ownerType, ownerID, err = req.Owner.validate("owner")
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	followers := []string{}
	if req.Followers.Set {
		if req.Followers.Invalid || req.Followers.Null {
			WriteError(w, r, ErrInvalidField("followers", "followers must be a string array"))
			return
		}
		followers, err = normalizeUUIDList(req.Followers.Value, "followers")
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	solutionRefs := []string{}
	if req.SolutionRefs.Set {
		if req.SolutionRefs.Invalid || req.SolutionRefs.Null {
			WriteError(w, r, ErrInvalidField("solution_refs", "solution_refs must be a string array"))
			return
		}
		solutionRefs, err = normalizeUUIDList(req.SolutionRefs.Value, "solution_refs")
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if refErr := s.validateStorySolutionRefs(r.Context(), ident, scope, scope.TenantID, epicRec.ID, solutionRefs); refErr != nil {
			WriteError(w, r, refErr)
			return
		}
	}
	criteria := []string{}
	if req.Criteria.Set {
		if req.Criteria.Invalid || req.Criteria.Null {
			WriteError(w, r, ErrInvalidField("criteria", "criteria must be a string array"))
			return
		}
		criteria, err = normalizeStoryCriteria(req.Criteria.Value)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	custom, err := parseStoryRawObject(req.Custom, "custom")
	if err != nil {
		WriteError(w, r, err)
		return
	}
	custom, err = normalizeStoryCustom(custom)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	var linkage map[string]string
	if req.StateLinkage.Set && !req.StateLinkage.Null {
		linkage, err = parseStoryRawLinkage(req.StateLinkage)
	} else if req.StateLinkage.Set && req.StateLinkage.Null {
		linkage = map[string]string{}
	} else {
		linkage = s.templateLinkage(r.Context(), ident, scope, requirement)
	}
	if err != nil {
		WriteError(w, r, err)
		return
	}
	progress := 0
	if req.Progress.Set {
		progress, err = validateEpicProgress(req.Progress)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	rec := StoryRecord{
		Scope: scope, EpicID: epicRec.ID, Type: typ, Title: title, Description: description,
		State: state, OwnerType: ownerType, OwnerID: ownerID, Followers: followers,
		SolutionRefs: solutionRefs, Criteria: criteria, Custom: custom, StateLinkage: linkage,
		BaselineID: baseline.ID, Progress: progress,
	}
	created, err := s.Stories.Create(r.Context(), rec, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, created)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "story.create", created.Scope, "story", created.ID, map[string]any{
		"epic_id": created.EpicID, "baseline_id": created.BaselineID, "state": created.State,
	})
	WriteData(w, r, http.StatusCreated, view, s.allowedActions(r.Context(), ident, created))
}

func (s *StoryService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Stories.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, rec)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, rec))
}

func (s *StoryService) handlePatch(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	var req storyPatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if !req.Type.Set && !req.Title.Set && !req.Description.Set && !req.State.Set && !req.Owner.Set &&
		!req.Followers.Set && !req.SolutionRefs.Set && !req.Criteria.Set && !req.Custom.Set &&
		!req.StateLinkage.Set && !req.Progress.Set {
		WriteError(w, r, ErrInvalidField("", "at least one editable field must be provided"))
		return
	}
	current, err := s.Stories.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if _, epicErr := s.loadParentEpic(r.Context(), ident, current); epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, storyArchivedError())
		return
	}
	candidate := cloneStoryRecord(current)
	changed := []string{}
	if req.Type.Set {
		if req.Type.Invalid || req.Type.Null {
			WriteError(w, r, ErrInvalidField("type", "type must be user_story or enabler_story"))
			return
		}
		typ, typErr := normalizeStoryType(req.Type.Value, false)
		if typErr != nil {
			WriteError(w, r, typErr)
			return
		}
		candidate.Type = typ
		changed = append(changed, "type")
	}
	if req.Title.Set {
		if req.Title.Invalid || req.Title.Null {
			WriteError(w, r, ErrInvalidField("title", "title must be a non-empty string"))
			return
		}
		title, titleErr := normalizeEpicTitle(req.Title.Value)
		if titleErr != nil {
			WriteError(w, r, titleErr)
			return
		}
		candidate.Title = title
		changed = append(changed, "title")
	}
	if req.Description.Set {
		if req.Description.Invalid || req.Description.Null {
			WriteError(w, r, ErrInvalidField("description", "description must be a string"))
			return
		}
		description, descErr := normalizeStoryDescription(req.Description.Value, true)
		if descErr != nil {
			WriteError(w, r, descErr)
			return
		}
		candidate.Description = description
		changed = append(changed, "description")
	}
	if req.State.Set {
		if req.State.Invalid || req.State.Null {
			WriteError(w, r, ErrInvalidField("state", "state must match ^[a-z][a-z0-9_-]{0,63}$"))
			return
		}
		state, stateErr := normalizeStoryState(req.State.Value, false)
		if stateErr != nil {
			WriteError(w, r, stateErr)
			return
		}
		candidate.State = state
		changed = append(changed, "state")
	}
	if req.Owner.Set {
		ownerType, ownerID, ownerErr := req.Owner.validate("owner")
		if ownerErr != nil {
			WriteError(w, r, ownerErr)
			return
		}
		candidate.OwnerType = ownerType
		candidate.OwnerID = ownerID
		changed = append(changed, "owner")
	}
	if req.Followers.Set {
		if req.Followers.Invalid || req.Followers.Null {
			WriteError(w, r, ErrInvalidField("followers", "followers must be a string array"))
			return
		}
		followers, followersErr := normalizeUUIDList(req.Followers.Value, "followers")
		if followersErr != nil {
			WriteError(w, r, followersErr)
			return
		}
		candidate.Followers = followers
		changed = append(changed, "followers")
	}
	if req.SolutionRefs.Set {
		if req.SolutionRefs.Invalid || req.SolutionRefs.Null {
			WriteError(w, r, ErrInvalidField("solution_refs", "solution_refs must be a string array"))
			return
		}
		refs, refsErr := normalizeUUIDList(req.SolutionRefs.Value, "solution_refs")
		if refsErr != nil {
			WriteError(w, r, refsErr)
			return
		}
		if refErr := s.validateStorySolutionRefs(r.Context(), ident, scope, current.Scope.TenantID, current.EpicID, refs); refErr != nil {
			WriteError(w, r, refErr)
			return
		}
		candidate.SolutionRefs = refs
		changed = append(changed, "solution_refs")
	}
	if req.Criteria.Set {
		if req.Criteria.Invalid || req.Criteria.Null {
			WriteError(w, r, ErrInvalidField("criteria", "criteria must be a string array"))
			return
		}
		criteria, criteriaErr := normalizeStoryCriteria(req.Criteria.Value)
		if criteriaErr != nil {
			WriteError(w, r, criteriaErr)
			return
		}
		candidate.Criteria = criteria
		changed = append(changed, "criteria")
	}
	if req.Custom.Set {
		custom, customErr := parseStoryRawObject(req.Custom, "custom")
		if customErr != nil {
			WriteError(w, r, customErr)
			return
		}
		custom, customErr = normalizeStoryCustom(custom)
		if customErr != nil {
			WriteError(w, r, customErr)
			return
		}
		candidate.Custom = custom
		changed = append(changed, "custom")
	}
	if req.StateLinkage.Set {
		linkage, linkageErr := parseStoryRawLinkage(req.StateLinkage)
		if linkageErr != nil {
			WriteError(w, r, linkageErr)
			return
		}
		candidate.StateLinkage = linkage
		changed = append(changed, "state_linkage")
	}
	if req.Progress.Set {
		progress, progressErr := validateEpicProgress(req.Progress)
		if progressErr != nil {
			WriteError(w, r, progressErr)
			return
		}
		candidate.Progress = progress
		changed = append(changed, "progress")
	}
	updated, err := s.Stories.Update(r.Context(), current.Scope.TenantID, current.ID, meta.Rev, candidate, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, updated)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "story.update", updated.Scope, "story", updated.ID, map[string]any{"fields": changed})
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, updated))
}

func (s *StoryService) handleArchive(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	current, err := s.Stories.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if _, epicErr := s.loadParentEpic(r.Context(), ident, current); epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, ErrInvalidEdge("story is already archived"))
		return
	}
	archived, err := s.Stories.Archive(r.Context(), scope.TenantID, current.ID, meta.Rev, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, archived)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "story.archive", archived.Scope, "story", archived.ID, nil)
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, archived))
}

func (s *StoryService) validateIterationForStory(ctx context.Context, ident Identity, requested Scope, storyScope Scope, iterationID string) (Iteration, *Error) {
	if s.Planning == nil {
		return Iteration{}, ErrNotFoundWithField("iteration", "iteration not found")
	}
	parsed, parseErr := uuid.Parse(iterationID)
	if parseErr != nil {
		return Iteration{}, ErrInvalidField("iteration", "iteration must be a canonical UUID")
	}
	iter, err := s.Planning.GetIteration(ctx, parsed)
	if err != nil {
		if err.Code == CodeNotFound {
			return Iteration{}, ErrNotFoundWithField("iteration", "iteration not found")
		}
		return Iteration{}, err
	}
	meta, metaErr := iterationMetaFor(iter)
	if metaErr != nil {
		return Iteration{}, metaErr
	}
	target := &ResourceMeta{Kind: "story", Subtype: "story", Scope: storyScope}
	if iter.TenantID.String() != requested.TenantID {
		assocErr := ErrNotFoundWithField("iteration", "iteration not found")
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, requested, meta.Scope, target, assocErr, map[string]any{"relation": "iteration"})
		return Iteration{}, assocErr
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermIterationRead, requested, meta); authErr != nil {
		if authErr.Code == CodeNotFound {
			return Iteration{}, ErrNotFoundWithField("iteration", "iteration not found")
		}
		return Iteration{}, authErr
	}
	if s.authz == nil && meta.Scope.TenantID != storyScope.TenantID {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, storyScope, meta.Scope, target, assocErr, map[string]any{"relation": "iteration"})
		return Iteration{}, ErrNotFoundWithField("iteration", "iteration not found")
	}
	if assocErr := ValidateAssociationScopes(meta.Scope, storyScope); assocErr != nil {
		assocErr.Field = "iteration"
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, requested, meta.Scope, target, assocErr, map[string]any{"relation": "iteration"})
		return Iteration{}, assocErr
	}
	if iter.ArchivedAt != nil {
		return Iteration{}, ErrInvalidEdge("iteration is archived")
	}
	return iter, nil
}

func (s *StoryService) validateReleaseForStory(ctx context.Context, ident Identity, requested Scope, storyScope Scope, releaseID string) (Release, *Error) {
	if s.Planning == nil {
		return Release{}, ErrNotFoundWithField("release", "release not found")
	}
	parsed, parseErr := uuid.Parse(releaseID)
	if parseErr != nil {
		return Release{}, ErrInvalidField("release", "release must be a canonical UUID")
	}
	rel, err := s.Planning.GetRelease(ctx, parsed)
	if err != nil {
		if err.Code == CodeNotFound {
			return Release{}, ErrNotFoundWithField("release", "release not found")
		}
		return Release{}, err
	}
	meta, metaErr := releaseMetaFor(rel)
	if metaErr != nil {
		return Release{}, metaErr
	}
	target := &ResourceMeta{Kind: "story", Subtype: "story", Scope: storyScope}
	if rel.TenantID.String() != requested.TenantID {
		assocErr := ErrNotFoundWithField("release", "release not found")
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, requested, meta.Scope, target, assocErr, map[string]any{"relation": "release"})
		return Release{}, assocErr
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermReleaseRead, requested, meta); authErr != nil {
		if authErr.Code == CodeNotFound {
			return Release{}, ErrNotFoundWithField("release", "release not found")
		}
		return Release{}, authErr
	}
	if s.authz == nil && meta.Scope.TenantID != storyScope.TenantID {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, storyScope, meta.Scope, target, assocErr, map[string]any{"relation": "release"})
		return Release{}, ErrNotFoundWithField("release", "release not found")
	}
	if assocErr := ValidateAssociationScopes(meta.Scope, storyScope); assocErr != nil {
		assocErr.Field = "release"
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermStoryUpdate, requested, meta.Scope, target, assocErr, map[string]any{"relation": "release"})
		return Release{}, assocErr
	}
	if rel.ArchivedAt != nil {
		return Release{}, ErrInvalidEdge("release is archived")
	}
	return rel, nil
}

func (s *StoryService) storyHasIssueLink(ctx context.Context, tenantID, storyID, issueID string) (bool, *Error) {
	links, err := s.Stories.ListLinks(ctx, tenantID, storyID)
	if err != nil {
		return false, err
	}
	for _, link := range links {
		if link.IssueID == issueID {
			return true, nil
		}
	}
	return false, nil
}

func (s *StoryService) validateStoryEvidence(ctx context.Context, story StoryRecord, req *storyEvidenceRequest) (StoryEvidenceInput, *Error) {
	if req == nil {
		return StoryEvidenceInput{}, ErrInvalidField("evidence", "evidence must be an object")
	}
	fieldErr := func(raw flexString, field string) (string, *Error) {
		if !raw.Set {
			return "", nil
		}
		if raw.Invalid || raw.Null {
			return "", ErrInvalidField(field, field+" must be a string")
		}
		return raw.Value, nil
	}
	issueID, err := fieldErr(req.Issue, "evidence.issue")
	if err != nil {
		return StoryEvidenceInput{}, err
	}
	runID, err := fieldErr(req.Run, "evidence.run")
	if err != nil {
		return StoryEvidenceInput{}, err
	}
	prID, err := fieldErr(req.PR, "evidence.pr")
	if err != nil {
		return StoryEvidenceInput{}, err
	}
	testRef, err := fieldErr(req.Test, "evidence.test")
	if err != nil {
		return StoryEvidenceInput{}, err
	}
	if req.TestRef.Set {
		v, vErr := fieldErr(req.TestRef, "evidence.test_ref")
		if vErr != nil {
			return StoryEvidenceInput{}, vErr
		}
		if v != "" {
			testRef = v
		}
	}
	delivery, err := fieldErr(req.Delivery, "evidence.delivery")
	if err != nil {
		return StoryEvidenceInput{}, err
	}
	if req.DeliveryNote.Set {
		v, vErr := fieldErr(req.DeliveryNote, "evidence.delivery_note")
		if vErr != nil {
			return StoryEvidenceInput{}, vErr
		}
		if v != "" {
			delivery = v
		}
	}
	in, nerr := normalizeStoryEvidenceInput(StoryEvidenceInput{
		IssueID: issueID, RunID: runID, PRID: prID, TestRef: testRef, DeliveryNote: delivery,
	})
	if nerr != nil {
		return StoryEvidenceInput{}, nerr
	}
	if in.IssueID != "" {
		if _, ierr := s.validateIssueForStory(ctx, story.Scope, in.IssueID, "evidence.issue"); ierr != nil {
			return StoryEvidenceInput{}, ierr
		}
		linked, lerr := s.storyHasIssueLink(ctx, story.Scope.TenantID, story.ID, in.IssueID)
		if lerr != nil {
			return StoryEvidenceInput{}, lerr
		}
		if !linked {
			return StoryEvidenceInput{}, newError(http.StatusUnprocessableEntity, CodeInvalidEdge, "evidence issue must be linked to the story", "evidence.issue")
		}
	}
	if in.RunID != "" {
		if s.Upstream == nil {
			return StoryEvidenceInput{}, ErrNotFoundWithField("evidence.run", "evidence.run is not available")
		}
		run, rerr := s.Upstream.LookupRun(ctx, story.Scope.TenantID, in.RunID)
		if rerr != nil {
			if rerr.Code == CodeNotFound {
				return StoryEvidenceInput{}, ErrNotFoundWithField("evidence.run", "evidence.run not found")
			}
			return StoryEvidenceInput{}, rerr
		}
		if _, ierr := s.validateIssueForStory(ctx, story.Scope, run.IssueID, "evidence.run"); ierr != nil {
			return StoryEvidenceInput{}, ierr
		}
		linked, lerr := s.storyHasIssueLink(ctx, story.Scope.TenantID, story.ID, run.IssueID)
		if lerr != nil {
			return StoryEvidenceInput{}, lerr
		}
		if !linked {
			return StoryEvidenceInput{}, newError(http.StatusUnprocessableEntity, CodeInvalidEdge, "evidence run issue must be linked to the story", "evidence.run")
		}
	}
	if in.PRID != "" {
		if s.Upstream == nil {
			return StoryEvidenceInput{}, ErrNotFoundWithField("evidence.pr", "evidence.pr is not available")
		}
		pr, perr := s.Upstream.LookupPullRequest(ctx, story.Scope.TenantID, in.PRID)
		if perr != nil {
			if perr.Code == CodeNotFound {
				return StoryEvidenceInput{}, ErrNotFoundWithField("evidence.pr", "evidence.pr not found")
			}
			return StoryEvidenceInput{}, perr
		}
		if _, ierr := s.validateIssueForStory(ctx, story.Scope, pr.IssueID, "evidence.pr"); ierr != nil {
			return StoryEvidenceInput{}, ierr
		}
		linked, lerr := s.storyHasIssueLink(ctx, story.Scope.TenantID, story.ID, pr.IssueID)
		if lerr != nil {
			return StoryEvidenceInput{}, lerr
		}
		if !linked {
			return StoryEvidenceInput{}, newError(http.StatusUnprocessableEntity, CodeInvalidEdge, "evidence pr issue must be linked to the story", "evidence.pr")
		}
	}
	return in, nil
}

func (s *StoryService) handleLinks(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	current, err := s.Stories.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	epicRec, epicErr := s.loadParentEpic(r.Context(), ident, current)
	if epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, storyArchivedError())
		return
	}
	if _, _, baseErr := s.loadPinnedBaseline(r.Context(), ident, PermStoryUpdate, epicRec.BaselineID, epicRec.Scope); baseErr != nil {
		WriteError(w, r, baseErr)
		return
	}
	var req storyLinkRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if !req.Issue.Set && !req.Iteration.Set && !req.Release.Set && req.Evidence == nil {
		WriteError(w, r, ErrInvalidField("", "at least one of issue, iteration, release, or evidence must be provided"))
		return
	}
	mutation := StoryLinkMutation{}
	if req.Primary.Set && (req.Primary.Invalid || req.Primary.Null) {
		WriteError(w, r, ErrInvalidField("primary", "primary must be a boolean"))
		return
	}
	if req.Issue.Set {
		mutation.SetIssue = true
		if req.Issue.Invalid {
			WriteError(w, r, ErrInvalidField("issue", "issue must be a canonical UUID or null"))
			return
		}
		if req.Issue.Null {
			mutation.IssueID = ""
		} else {
			issueID := strings.TrimSpace(req.Issue.Value)
			if !ValidUUID(issueID) || strings.ToLower(issueID) != issueID {
				WriteError(w, r, ErrInvalidField("issue", "issue must be a canonical UUID"))
				return
			}
			if _, issueErr := s.validateIssueForStory(r.Context(), current.Scope, issueID, "issue"); issueErr != nil {
				WriteError(w, r, issueErr)
				return
			}
			mutation.IssueID = issueID
			mutation.Primary = req.Primary.Set && req.Primary.Value
		}
	} else if req.Primary.Set && req.Primary.Value {
		WriteError(w, r, ErrInvalidField("primary", "primary requires issue"))
		return
	}
	if req.Iteration.Set {
		mutation.SetIteration = true
		if req.Iteration.Invalid {
			WriteError(w, r, ErrInvalidField("iteration", "iteration must be a canonical UUID or null"))
			return
		}
		if req.Iteration.Null || strings.TrimSpace(req.Iteration.Value) == "" {
			mutation.IterationID = ""
		} else {
			iterID := strings.TrimSpace(req.Iteration.Value)
			if !ValidUUID(iterID) || strings.ToLower(iterID) != iterID {
				WriteError(w, r, ErrInvalidField("iteration", "iteration must be a canonical UUID"))
				return
			}
			if _, iterErr := s.validateIterationForStory(r.Context(), ident, scope, current.Scope, iterID); iterErr != nil {
				WriteError(w, r, iterErr)
				return
			}
			mutation.IterationID = iterID
		}
	}
	if req.Release.Set {
		mutation.SetRelease = true
		if req.Release.Invalid {
			WriteError(w, r, ErrInvalidField("release", "release must be a canonical UUID or null"))
			return
		}
		if req.Release.Null || strings.TrimSpace(req.Release.Value) == "" {
			mutation.ReleaseID = ""
		} else {
			releaseID := strings.TrimSpace(req.Release.Value)
			if !ValidUUID(releaseID) || strings.ToLower(releaseID) != releaseID {
				WriteError(w, r, ErrInvalidField("release", "release must be a canonical UUID"))
				return
			}
			if _, relErr := s.validateReleaseForStory(r.Context(), ident, scope, current.Scope, releaseID); relErr != nil {
				WriteError(w, r, relErr)
				return
			}
			mutation.ReleaseID = releaseID
		}
	}
	if req.Evidence != nil {
		ev, evErr := s.validateStoryEvidence(r.Context(), current, req.Evidence)
		if evErr != nil {
			WriteError(w, r, evErr)
			return
		}
		mutation.Evidence = &ev
	}
	updated, err := s.Stories.ApplyLinks(r.Context(), current.Scope.TenantID, current.ID, meta.Rev, mutation, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, updated)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	metadata := map[string]any{}
	if mutation.SetIssue {
		metadata["issue_id"] = mutation.IssueID
		metadata["primary"] = mutation.Primary
	}
	if mutation.SetIteration {
		metadata["iteration_id"] = mutation.IterationID
	}
	if mutation.SetRelease {
		metadata["release_id"] = mutation.ReleaseID
	}
	if mutation.Evidence != nil {
		metadata["has_evidence"] = true
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "story.link", updated.Scope, "story", updated.ID, metadata)
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, updated))
}

func (s *StoryService) handleDispatch(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	_, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	current, err := s.Stories.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	epicRec, epicErr := s.loadParentEpic(r.Context(), ident, current)
	if epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, storyArchivedError())
		return
	}
	baselineRec, requirementRec, baseErr := s.loadPinnedBaseline(r.Context(), ident, PermStoryDispatch, epicRec.BaselineID, epicRec.Scope)
	if baseErr != nil {
		WriteError(w, r, baseErr)
		return
	}
	var req storyDispatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if !req.Issue.Set && !req.SubIssues.Set && !req.Assignee.Set && !req.Stage.Set && !req.GenerateIssue.Set {
		WriteError(w, r, ErrInvalidField("", "at least one dispatch field must be provided"))
		return
	}
	if req.GenerateIssue.Set && req.GenerateIssue.Invalid {
		WriteError(w, r, ErrInvalidField("generate_issue", "generate_issue must be a boolean"))
		return
	}
	if req.GenerateIssue.Null {
		WriteError(w, r, ErrInvalidField("generate_issue", "generate_issue must be a boolean"))
		return
	}
	mutation := StoryDispatchMutation{
		AssigneeType: current.DispatchAssigneeType,
		AssigneeID:   current.DispatchAssigneeID,
		Stage:        current.DispatchStage,
		DispatchedBy: ident.ActorID(),
		DispatchedAt: s.now(),
	}
	primaryIssueID := ""
	if req.Issue.Set && !req.Issue.Null {
		if req.Issue.Invalid {
			WriteError(w, r, ErrInvalidField("issue", "issue must be a canonical UUID"))
			return
		}
		issueID := strings.TrimSpace(req.Issue.Value)
		if issueID != "" {
			if !ValidUUID(issueID) || strings.ToLower(issueID) != issueID {
				WriteError(w, r, ErrInvalidField("issue", "issue must be a canonical UUID"))
				return
			}
			if _, ierr := s.validateIssueForStory(r.Context(), current.Scope, issueID, "issue"); ierr != nil {
				WriteError(w, r, ierr)
				return
			}
			primaryIssueID = issueID
		}
	} else if req.Issue.Set && req.Issue.Null {
		WriteError(w, r, ErrInvalidField("issue", "issue must be a canonical UUID"))
		return
	}
	wantGenerateIssue := false
	var generateCreator StoryIssueCreatorTx
	generateTitle := ""
	generateDescription := ""
	if req.GenerateIssue.Set && req.GenerateIssue.Value {
		if primaryIssueID != "" {
			WriteError(w, r, ErrInvalidField("issue", "provide either issue or generate_issue"))
			return
		}
		if req.Title.Invalid || req.Title.Null {
			WriteError(w, r, ErrInvalidField("title", "title is required when generate_issue is true"))
			return
		}
		title, titleErr := normalizeEpicTitle(req.Title.Value)
		if titleErr != nil {
			WriteError(w, r, titleErr)
			return
		}
		description := ""
		if req.Description.Set {
			if req.Description.Invalid || req.Description.Null {
				WriteError(w, r, ErrInvalidField("description", "description must be a string"))
				return
			}
			description, err = normalizeStoryDescription(req.Description.Value, true)
			if err != nil {
				WriteError(w, r, err)
				return
			}
		}
		creator, ok := s.Upstream.(StoryIssueCreatorTx)
		if !ok || creator == nil || s.Tx == nil {
			WriteError(w, r, ErrSplitPortUnavailable("issue"))
			return
		}
		generateCreator = creator
		wantGenerateIssue = true
		generateTitle = title
		generateDescription = description
	}
	if req.SubIssues.Set {
		if req.SubIssues.Invalid || req.SubIssues.Null {
			WriteError(w, r, ErrInvalidField("sub_issues", "sub_issues must be a string array"))
			return
		}
		subIDs, subErr := normalizeUUIDList(req.SubIssues.Value, "sub_issues")
		if subErr != nil {
			WriteError(w, r, subErr)
			return
		}
		for _, subID := range subIDs {
			if _, ierr := s.validateIssueForStory(r.Context(), current.Scope, subID, "sub_issues"); ierr != nil {
				WriteError(w, r, ierr)
				return
			}
		}
		for _, subID := range subIDs {
			if subID != primaryIssueID {
				mutation.SubIssueIDs = append(mutation.SubIssueIDs, subID)
			}
		}
	}
	if req.Assignee.Set {
		typ, id, aerr := req.Assignee.validate("assignee")
		if aerr != nil {
			WriteError(w, r, aerr)
			return
		}
		mutation.AssigneeType = typ
		mutation.AssigneeID = id
	}
	if req.Stage.Set {
		if req.Stage.Invalid {
			WriteError(w, r, ErrInvalidField("stage", "stage must match ^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$"))
			return
		}
		stage := ""
		if !req.Stage.Null {
			var stageErr *Error
			stage, stageErr = dispatchStageError(req.Stage.Value)
			if stageErr != nil {
				WriteError(w, r, stageErr)
				return
			}
		}
		mutation.Stage = stage
	}
	applyDispatch := func(ctx context.Context) (StoryRecord, *Error) {
		mutation.PrimaryIssueID = primaryIssueID
		return s.Stories.ApplyDispatch(ctx, current.Scope.TenantID, current.ID, meta.Rev, mutation, ident.ActorID(), s.now())
	}
	var updated StoryRecord
	var dispatchErr *Error
	if wantGenerateIssue {
		chain := splitIssueStoryChain{
			Story: current, EpicID: epicRec.ID, EpicCode: epicRec.Code, EpicTitle: epicRec.Title,
			EpicRev: epicRec.Rev, EpicBaseID: epicRec.BaselineID, ReqID: requirementRec.ID,
			ReqTitle: requirementRec.Title, ReqRev: requirementRec.Rev, ReqBaseID: requirementRec.CurrentBaseline,
			BaseNo: baselineRec.No, BaseTitle: baselineRec.Title, BaseRev: baselineRec.Rev, BaseState: baselineRec.State,
		}
		values := splitIssueNodeValues{Description: generateDescription, Criteria: append([]string{}, current.Criteria...)}
		generatedDescription, descErr := splitBuildIssueDescription(values, chain)
		if descErr != nil {
			WriteError(w, r, ErrInvalidField("description", descErr.Message))
			return
		}
		tx, txErr := s.Tx.Begin(r.Context())
		if txErr != nil || tx == nil {
			WriteError(w, r, ErrInternal())
			return
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback(context.Background())
			}
		}()
		txCtx := withContextTx(r.Context(), tx)
		if locker, ok := s.Stories.(StoryPrimaryEdgeLocker); ok && locker != nil {
			primary, lockErr := locker.LockStoryPrimaryEdge(txCtx, current.Scope.TenantID, current.ID, meta.Rev)
			if lockErr != nil {
				WriteError(w, r, lockErr)
				return
			}
			if primary != "" {
				WriteError(w, r, ErrSplitAlreadyLinked("story already has a primary issue: "+primary, "issue"))
				return
			}
		}
		created, createErr := generateCreator.CreateUnassignedIssueTx(txCtx, tx, current.Scope.TenantID, ident.ActorID(), current.Scope, generateTitle, generatedDescription)
		if createErr != nil {
			WriteError(w, r, createErr)
			return
		}
		if created.TenantID != current.Scope.TenantID || !ScopeCovers(current.Scope, created.Scope()) {
			WriteError(w, r, ErrScopeMismatch("generated issue is outside the story scope"))
			return
		}
		primaryIssueID = created.ID
		updated, dispatchErr = applyDispatch(txCtx)
		if dispatchErr != nil {
			WriteError(w, r, dispatchErr)
			return
		}
		if commitErr := tx.Commit(txCtx); commitErr != nil {
			WriteError(w, r, ErrInternal())
			return
		}
		committed = true
	} else {
		updated, dispatchErr = applyDispatch(r.Context())
	}
	if dispatchErr != nil {
		WriteError(w, r, dispatchErr)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, updated)
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "story.dispatch", updated.Scope, "story", updated.ID, map[string]any{
		"primary_issue_id": primaryIssueID,
		"sub_issue_count":  len(mutation.SubIssueIDs),
		"stage":            mutation.Stage,
		"assignee_type":    mutation.AssigneeType,
	})
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, updated))
}

// ---- detail projection: links, evidence gaps, and trace ----

func storyIssueResourceMeta(issue StoryIssue) *ResourceMeta {
	return &ResourceMeta{
		ID: issue.ID, Kind: "issue", Subtype: "issue",
		Scope: issue.Scope(), State: issue.Status, Rev: issue.Rev,
	}
}

// resolveVisibleIssue returns the upstream issue only when it belongs to the
// tenant, falls within the supplied containment scope (story scope for detail
// reads or requested scope for list reverse filters), and is readable by the
// caller under the story read permission used for execution targets.
func (s *StoryService) resolveVisibleIssue(ctx context.Context, ident Identity, containment Scope, issueID string) (StoryIssue, bool) {
	if s.Upstream == nil || issueID == "" {
		return StoryIssue{}, false
	}
	issue, err := s.Upstream.LookupIssue(ctx, containment.TenantID, issueID)
	if err != nil || issue.TenantID != containment.TenantID || !ScopeCovers(containment, issue.Scope()) {
		return StoryIssue{}, false
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermStoryRead, issue.Scope(), storyIssueResourceMeta(issue)); authErr != nil {
		return StoryIssue{}, false
	}
	return issue, true
}

func (s *StoryService) readVisibleIteration(ctx context.Context, ident Identity, tenantID, iterationID string) (Iteration, *ResourceMeta, bool) {
	if s.Planning == nil {
		return Iteration{}, nil, false
	}
	parsed, err := uuid.Parse(iterationID)
	if err != nil {
		return Iteration{}, nil, false
	}
	iter, aerr := s.Planning.GetIteration(ctx, parsed)
	if aerr != nil || iter.TenantID.String() != tenantID {
		return Iteration{}, nil, false
	}
	meta, metaErr := iterationMetaFor(iter)
	if metaErr != nil || meta.Scope.TenantID != tenantID {
		return Iteration{}, nil, false
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermIterationRead, meta.Scope, meta); authErr != nil {
		return Iteration{}, nil, false
	}
	return iter, meta, true
}

func (s *StoryService) readVisibleRelease(ctx context.Context, ident Identity, tenantID, releaseID string) (Release, *ResourceMeta, bool) {
	if s.Planning == nil {
		return Release{}, nil, false
	}
	parsed, err := uuid.Parse(releaseID)
	if err != nil {
		return Release{}, nil, false
	}
	rel, aerr := s.Planning.GetRelease(ctx, parsed)
	if aerr != nil || rel.TenantID.String() != tenantID {
		return Release{}, nil, false
	}
	meta, metaErr := releaseMetaFor(rel)
	if metaErr != nil || meta.Scope.TenantID != tenantID {
		return Release{}, nil, false
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermReleaseRead, meta.Scope, meta); authErr != nil {
		return Release{}, nil, false
	}
	return rel, meta, true
}

func (s *StoryService) visibleExplicitEvidence(ctx context.Context, ident Identity, storyScope Scope, ev EvidenceRecord) bool {
	if ev.IssueID != "" {
		if _, ok := s.resolveVisibleIssue(ctx, ident, storyScope, ev.IssueID); !ok {
			return false
		}
	}
	if ev.RunID != "" {
		if s.Upstream == nil {
			return false
		}
		run, err := s.Upstream.LookupRun(ctx, storyScope.TenantID, ev.RunID)
		if err != nil || run.TenantID != storyScope.TenantID {
			return false
		}
		if _, ok := s.resolveVisibleIssue(ctx, ident, storyScope, run.IssueID); !ok {
			return false
		}
	}
	if ev.PRID != "" {
		if s.Upstream == nil {
			return false
		}
		pr, err := s.Upstream.LookupPullRequest(ctx, storyScope.TenantID, ev.PRID)
		if err != nil || pr.TenantID != storyScope.TenantID {
			return false
		}
		if _, ok := s.resolveVisibleIssue(ctx, ident, storyScope, pr.IssueID); !ok {
			return false
		}
	}
	return true
}

func (s *StoryService) detailView(ctx context.Context, ident Identity, rec StoryRecord) (StoryView, *Error) {
	refs, refErr := loadReferenceState(ctx, s.Solutions, s.Stories, rec.Scope.TenantID)
	if refErr != nil {
		return StoryView{}, refErr
	}
	view := rec.View(refs.storyStale(rec))
	links, linkErr := s.Stories.ListLinks(ctx, rec.Scope.TenantID, rec.ID)
	if linkErr != nil {
		return StoryView{}, linkErr
	}
	explicit, evErr := s.Stories.ListEvidence(ctx, rec.Scope.TenantID, rec.ID)
	if evErr != nil {
		return StoryView{}, evErr
	}
	linkViews := make([]WorkLinkView, 0, len(links))
	visibleIssueIDs := make([]string, 0)
	visibleIssueSet := map[string]bool{}
	visibleIteration, visibleRelease := "", ""
	for _, link := range links {
		lv := storyLinkRecordToView(link)
		switch {
		case link.IssueID != "":
			if issue, ok := s.resolveVisibleIssue(ctx, ident, rec.Scope, link.IssueID); ok {
				lv.TargetTitle = issue.Title
				lv.TargetState = issue.Status
				lv.IssueNumber = issue.Number
				if !visibleIssueSet[issue.ID] {
					visibleIssueSet[issue.ID] = true
					visibleIssueIDs = append(visibleIssueIDs, issue.ID)
				}
			} else {
				lv.Unavailable = true
			}
		case link.IterationID != "":
			if iter, meta, ok := s.readVisibleIteration(ctx, ident, rec.Scope.TenantID, link.IterationID); ok && ScopeCovers(meta.Scope, rec.Scope) {
				lv.TargetTitle = iter.Name
				lv.TargetState = iter.State
				if visibleIteration == "" {
					visibleIteration = link.IterationID
				}
			} else {
				lv.Unavailable = true
			}
		case link.ReleaseID != "":
			if rel, meta, ok := s.readVisibleRelease(ctx, ident, rec.Scope.TenantID, link.ReleaseID); ok && ScopeCovers(meta.Scope, rec.Scope) {
				lv.TargetTitle = strings.TrimSpace(rel.Number + " " + rel.Name)
				lv.TargetState = rel.State
				if visibleRelease == "" {
					visibleRelease = link.ReleaseID
				}
			} else {
				lv.Unavailable = true
			}
		}
		linkViews = append(linkViews, lv)
	}
	evidenceViews := make([]EvidenceView, 0, len(explicit))
	explicitRuns := map[string]bool{}
	explicitPRs := map[string]bool{}
	hasRun, hasPR, hasTest, hasDelivery := false, false, false, false
	evidenceIDs := make([]string, 0, len(explicit))
	visibleExplicit := make([]EvidenceRecord, 0, len(explicit))
	for _, ev := range explicit {
		if !s.visibleExplicitEvidence(ctx, ident, rec.Scope, ev) {
			continue
		}
		visibleExplicit = append(visibleExplicit, ev)
		evidenceIDs = append(evidenceIDs, ev.ID)
		vv := storyEvidenceRecordToView(ev)
		evidenceViews = append(evidenceViews, vv)
		if ev.RunID != "" {
			hasRun = true
			explicitRuns[ev.RunID] = true
		}
		if ev.PRID != "" {
			hasPR = true
			explicitPRs[ev.PRID] = true
		}
		if strings.TrimSpace(ev.TestRef) != "" {
			hasTest = true
		}
		if strings.TrimSpace(ev.DeliveryNote) != "" {
			hasDelivery = true
		}
	}
	runsTrace := make([]string, 0)
	prTrace := make([]string, 0)
	if s.Upstream != nil && len(visibleIssueIDs) > 0 {
		upstream, err := s.Upstream.ListEvidenceForIssues(ctx, rec.Scope.TenantID, visibleIssueIDs)
		if err == nil {
			for _, run := range upstream.Runs {
				if run.ID == "" || explicitRuns[run.ID] || run.TenantID != rec.Scope.TenantID || !visibleIssueSet[run.IssueID] {
					continue
				}
				hasRun = true
				runsTrace = appendUniqueString(runsTrace, run.ID)
				issueID := run.IssueID
				runID := run.ID
				evidenceViews = append(evidenceViews, EvidenceView{
					ID: run.ID, Source: "upstream", Kind: "run",
					IssueID: &issueID, RunID: &runID, Status: run.Status,
					Title: "run " + run.Status, CreatedAt: formatTime(run.CreatedAt),
				})
			}
			for _, pr := range upstream.PullRequests {
				if pr.ID == "" || explicitPRs[pr.ID] || pr.TenantID != rec.Scope.TenantID || !visibleIssueSet[pr.IssueID] {
					continue
				}
				hasPR = true
				prTrace = appendUniqueString(prTrace, pr.ID)
				issueID := pr.IssueID
				prID := pr.ID
				evidenceViews = append(evidenceViews, EvidenceView{
					ID: pr.ID, Source: "upstream", Kind: "pr",
					IssueID: &issueID, PRID: &prID, Status: pr.State,
					Title: pr.Title, URL: pr.URL, CreatedAt: formatTime(pr.UpdatedAt),
				})
			}
		}
	}
	// Explicit run/pr IDs also appear in trace lists when their evidence is visible.
	for _, ev := range visibleExplicit {
		if ev.RunID != "" {
			runsTrace = appendUniqueString(runsTrace, ev.RunID)
		}
		if ev.PRID != "" {
			prTrace = appendUniqueString(prTrace, ev.PRID)
		}
	}
	sort.Strings(runsTrace)
	sort.Strings(prTrace)
	missing := []string{}
	if !hasRun {
		missing = append(missing, "run")
	}
	if !hasPR {
		missing = append(missing, "pr")
	}
	if !hasTest {
		missing = append(missing, "test")
	}
	if !hasDelivery {
		missing = append(missing, "delivery")
	}
	trace := s.buildTrace(ctx, ident, rec, visibleIssueIDs, visibleIteration, visibleRelease, evidenceIDs, runsTrace, prTrace)
	view.Links = &linkViews
	view.Evidence = &evidenceViews
	view.MissingEvidence = &missing
	view.Trace = &trace
	return view, nil
}

func appendUniqueString(list []string, value string) []string {
	for _, existing := range list {
		if existing == value {
			return list
		}
	}
	return append(list, value)
}

func (s *StoryService) buildTrace(ctx context.Context, ident Identity, rec StoryRecord, issueIDs []string, iterationID, releaseID string, evidenceIDs, runs, prs []string) StoryTraceView {
	trace := StoryTraceView{
		BaselineID: rec.BaselineID, EpicID: rec.EpicID,
		SolutionRefs: append([]string{}, rec.SolutionRefs...),
		Issues:       append([]string{}, issueIDs...), Runs: append([]string{}, runs...), PullRequests: append([]string{}, prs...),
		EvidenceIDs: append([]string{}, evidenceIDs...),
	}
	if trace.SolutionRefs == nil {
		trace.SolutionRefs = []string{}
	}
	if trace.Issues == nil {
		trace.Issues = []string{}
	}
	if trace.Runs == nil {
		trace.Runs = []string{}
	}
	if trace.PullRequests == nil {
		trace.PullRequests = []string{}
	}
	if trace.EvidenceIDs == nil {
		trace.EvidenceIDs = []string{}
	}
	if iterationID != "" {
		v := iterationID
		trace.Iteration = &v
	}
	if releaseID != "" {
		v := releaseID
		trace.Release = &v
	}
	if s.Epics != nil {
		if epic, err := s.Epics.GetByID(ctx, rec.EpicID); err == nil && epic.Scope.TenantID == rec.Scope.TenantID {
			trace.RequirementID = epic.RequirementID
			if trace.BaselineID == "" {
				trace.BaselineID = epic.BaselineID
			}
			if s.Requirements != nil && epic.RequirementID != "" {
				if req, rerr := s.Requirements.GetByID(ctx, epic.RequirementID); rerr == nil && req.Scope.TenantID == rec.Scope.TenantID {
					if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermRequirementRead, rec.Scope, requirementResourceMeta(req)); authErr == nil {
						trace.RequirementTitle = req.Title
					}
				}
			}
		}
	}
	return trace
}

func (s *StoryService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	filter := StoryFilter{}
	var ferr *Error
	epicRaw := q.Get("epic")
	if strings.TrimSpace(epicRaw) == "" {
		epicRaw = q.Get("epic_id")
	}
	if filter.EpicID, ferr = parseCanonicalUUIDQuery(epicRaw, "epic"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	requirementID, ferr := parseCanonicalUUIDQuery(q.Get("requirement_id"), "requirement_id")
	if ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.BaselineID, ferr = parseCanonicalUUIDQuery(q.Get("baseline_id"), "baseline_id"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.OwnerID, ferr = parseCanonicalUUIDQuery(q.Get("owner"), "owner"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	issueRaw := q.Get("issue")
	if strings.TrimSpace(issueRaw) == "" {
		issueRaw = q.Get("issue_id")
	}
	if filter.IssueID, ferr = parseCanonicalUUIDQuery(issueRaw, "issue"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	iterRaw := q.Get("iteration")
	if strings.TrimSpace(iterRaw) == "" {
		iterRaw = q.Get("iteration_id")
	}
	if filter.IterationID, ferr = parseCanonicalUUIDQuery(iterRaw, "iteration"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	relRaw := q.Get("release")
	if strings.TrimSpace(relRaw) == "" {
		relRaw = q.Get("release_id")
	}
	if filter.ReleaseID, ferr = parseCanonicalUUIDQuery(relRaw, "release"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	runRaw := q.Get("run")
	if strings.TrimSpace(runRaw) == "" {
		runRaw = q.Get("run_id")
	}
	if filter.RunID, ferr = parseCanonicalUUIDQuery(runRaw, "run"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	prRaw := q.Get("pr")
	if strings.TrimSpace(prRaw) == "" {
		prRaw = q.Get("pr_id")
	}
	if filter.PRID, ferr = parseCanonicalUUIDQuery(prRaw, "pr"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if rawType := strings.TrimSpace(q.Get("type")); rawType != "" {
		if rawType != StoryTypeUser && rawType != StoryTypeEnabler {
			WriteError(w, r, ErrInvalidField("type", "type must be user_story or enabler_story"))
			return
		}
		filter.Type = rawType
	}
	if filter.State, ferr = parseSlugQuery(q.Get("state"), "state"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.SolutionRef, ferr = parseCanonicalUUIDQuery(q.Get("solution_ref"), "solution_ref"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.IncludeArchive, ferr = parseBoolQuery(q.Get("include_archived"), "include_archived"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	if requirementID != "" {
		if s.Epics == nil {
			WriteError(w, r, ErrInternal())
			return
		}
		epics, eerr := s.Epics.List(r.Context(), scope.TenantID, scope, EpicFilter{RequirementID: requirementID, IncludeArchive: true})
		if eerr != nil {
			WriteError(w, r, eerr)
			return
		}
		filter.EpicIDs = make([]string, 0, len(epics))
		for _, epic := range epics {
			filter.EpicIDs = append(filter.EpicIDs, epic.ID)
		}
		if len(filter.EpicIDs) == 0 {
			WriteList(w, r, []StoryView{}, "")
			return
		}
	}
	var filterIssueScopes []Scope
	var filterIterationScope, filterReleaseScope *Scope
	if filter.IssueID != "" {
		issue, visible := s.resolveVisibleIssue(r.Context(), ident, scope, filter.IssueID)
		if !visible {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		filterIssueScopes = append(filterIssueScopes, issue.Scope())
	}
	if filter.IterationID != "" {
		_, meta, visible := s.readVisibleIteration(r.Context(), ident, scope.TenantID, filter.IterationID)
		if !visible {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		targetScope := meta.Scope
		filterIterationScope = &targetScope
	}
	if filter.ReleaseID != "" {
		_, meta, visible := s.readVisibleRelease(r.Context(), ident, scope.TenantID, filter.ReleaseID)
		if !visible {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		targetScope := meta.Scope
		filterReleaseScope = &targetScope
	}
	if filter.RunID != "" {
		if s.Upstream == nil {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		run, runErr := s.Upstream.LookupRun(r.Context(), scope.TenantID, filter.RunID)
		if runErr != nil {
			if runErr.Code == CodeNotFound {
				WriteList(w, r, []StoryView{}, "")
				return
			}
			WriteError(w, r, runErr)
			return
		}
		issue, visible := s.resolveVisibleIssue(r.Context(), ident, scope, run.IssueID)
		if !visible {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		filter.RunIssueID = run.IssueID
		filterIssueScopes = append(filterIssueScopes, issue.Scope())
	}
	if filter.PRID != "" {
		if s.Upstream == nil {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		pr, prErr := s.Upstream.LookupPullRequest(r.Context(), scope.TenantID, filter.PRID)
		if prErr != nil {
			if prErr.Code == CodeNotFound {
				WriteList(w, r, []StoryView{}, "")
				return
			}
			WriteError(w, r, prErr)
			return
		}
		issue, visible := s.resolveVisibleIssue(r.Context(), ident, scope, pr.IssueID)
		if !visible {
			WriteList(w, r, []StoryView{}, "")
			return
		}
		filter.PRIssueID = pr.IssueID
		filterIssueScopes = append(filterIssueScopes, issue.Scope())
	}
	records, err := s.Stories.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	refs, refErr := loadReferenceState(r.Context(), s.Solutions, s.Stories, scope.TenantID)
	if refErr != nil {
		WriteError(w, r, refErr)
		return
	}
	type storyListItem struct {
		key  string
		view StoryView
	}
	items := make([]storyListItem, 0, len(records))
	// Read visibility depends only on the resource scope, so evaluate each
	// distinct scope once per list request instead of once per story. List
	// filtering is side-effect free and must not emit one audit row per item.
	scopeReadAllowed := map[Scope]bool{}
	for _, rec := range records {
		visibleTarget := true
		for _, issueScope := range filterIssueScopes {
			if !ScopeCovers(rec.Scope, issueScope) {
				visibleTarget = false
				break
			}
		}
		if !visibleTarget {
			continue
		}
		if filterIterationScope != nil && !ScopeCovers(*filterIterationScope, rec.Scope) {
			continue
		}
		if filterReleaseScope != nil && !ScopeCovers(*filterReleaseScope, rec.Scope) {
			continue
		}
		if s.authz != nil {
			allowed, evaluated := scopeReadAllowed[rec.Scope]
			if !evaluated {
				var authErr *Error
				allowed, authErr = s.authz.CanAccessScope(r.Context(), ident, PermStoryRead, rec.Scope)
				if authErr != nil {
					allowed = false
				}
				scopeReadAllowed[rec.Scope] = allowed
			}
			if !allowed {
				continue
			}
		}
		view := rec.View(refs.storyStale(rec))
		items = append(items, storyListItem{key: rec.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: view})
	}
	paged, nextCursor := paginateViews(items, func(it storyListItem) string { return it.key }, func(it storyListItem) string { return it.view.ID }, page, r)
	views := make([]StoryView, 0, len(paged))
	for _, it := range paged {
		views = append(views, it.view)
	}
	if s.authz != nil {
		s.authz.AuditSuccess(r.Context(), ident, PermStoryRead, &ResourceMeta{
			ID: scope.ScopeKey(), Kind: "scope", Scope: scope,
		}, map[string]any{
			"operation": "story.list",
			"count":     len(views),
		})
	}
	WriteList(w, r, views, nextCursor)
}
