package collabv1

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"
)

// ---- flexible request fields ----
//
// Strict decoding rejects unknown fields and maps type mismatches to a
// generic error without a field name. These wrappers accept any JSON value so
// the handler can reject wrong types with an attributable field.

type flexString struct {
	Set     bool
	Null    bool
	Invalid bool
	Value   string
}

func (f *flexString) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Null = true
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		f.Invalid = true
		return nil
	}
	f.Value = s
	return nil
}

type flexStringList struct {
	Set     bool
	Null    bool
	Invalid bool
	Value   []string
}

func (f *flexStringList) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Null = true
		return nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		f.Invalid = true
		return nil
	}
	values := make([]string, 0, len(raw))
	for _, elem := range raw {
		var s string
		if err := json.Unmarshal(elem, &s); err != nil {
			f.Invalid = true
			f.Value = nil
			return nil
		}
		values = append(values, s)
	}
	f.Value = values
	return nil
}

type flexInt struct {
	Set     bool
	Null    bool
	Invalid bool
	Value   int
}

func (f *flexInt) UnmarshalJSON(data []byte) error {
	f.Set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		f.Null = true
		return nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		f.Invalid = true
		return nil
	}
	f.Value = n
	return nil
}

func validateEpicProgress(raw flexInt) (int, *Error) {
	if raw.Invalid || raw.Null {
		return 0, ErrInvalidField("progress", "progress must be an integer between 0 and 100")
	}
	if raw.Value < 0 || raw.Value > 100 {
		return 0, ErrInvalidField("progress", "progress must be an integer between 0 and 100")
	}
	return raw.Value, nil
}

// ---- shared helpers ----

func epicArchivedError() *Error { return ErrInvalidEdge("epic is archived") }

func solutionArchivedError() *Error { return ErrInvalidEdge("solution version is archived") }

func parseBoolQuery(raw, field string) (bool, *Error) {
	switch strings.TrimSpace(raw) {
	case "":
		return false, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, ErrInvalidField(field, field+" must be true or false")
	}
}

func parseCanonicalUUIDQuery(raw, field string) (string, *Error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	if !ValidUUID(value) || strings.ToLower(value) != value {
		return "", ErrInvalidField(field, field+" must be a canonical UUID")
	}
	return value, nil
}

func parseSlugQuery(raw, field string) (string, *Error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", nil
	}
	if !configSlugRe.MatchString(value) {
		return "", ErrInvalidField(field, "field must match ^[a-z][a-z0-9_-]{0,63}$")
	}
	return value, nil
}

// paginateViews slices records ordered by (sortKey DESC, id DESC) using the
// opaque cursor page. The cursor points at the last returned item.
func paginateViews[T any](items []T, sortKey func(T) string, idOf func(T) string, page Page, r *http.Request) ([]T, string) {
	start := 0
	for start < len(items) && page.AfterKey != "" {
		it := items[start]
		key := sortKey(it)
		if key > page.AfterKey || (key == page.AfterKey && idOf(it) >= page.AfterID) {
			start++
			continue
		}
		break
	}
	if page.Limit <= 0 || start >= len(items) {
		return items[start:], ""
	}
	end := start + page.Limit
	nextCursor := ""
	if end < len(items) {
		nextCursor = EncodeCursor(r, sortKey(items[end-1]), idOf(items[end-1]))
	} else {
		end = len(items)
	}
	return items[start:end], nextCursor
}

func recordEpicSolutionAudit(ctx context.Context, r *http.Request, sink AuditSink, occurredAt time.Time, ident Identity, action string, scope Scope, targetType, targetID string, metadata map[string]any) {
	if sink == nil {
		return
	}
	actorType := "user"
	if ident.IsAgent() {
		actorType = "agent"
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	sink.Record(ctx, AuditRecord{
		OccurredAt:  occurredAt,
		TenantID:    scope.TenantID,
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		Category:    AuditCategoryCollab,
		Action:      action,
		ActorType:   actorType,
		ActorID:     ident.ActorID(),
		TargetType:  targetType,
		TargetID:    targetID,
		Result:      "success",
		RequestID:   TraceID(r),
		Metadata:    metadata,
	})
}

// authorizeRelatedRead performs a secondary object read check for a related
// resource and records the authorizer's desensitized denial audit when hidden.
func authorizeRelatedRead(ctx context.Context, a *Authorizer, ident Identity, perm Permission, requested Scope, res *ResourceMeta) *Error {
	if a == nil {
		return nil
	}
	_, err := a.AuthorizeObject(ctx, ident, perm, requested, res)
	return err
}

func withNotFoundField(err *Error, field string) *Error {
	if err == nil {
		return nil
	}
	if err.Code == CodeNotFound && err.Field == "" {
		copied := *err
		copied.Field = field
		return &copied
	}
	return err
}

// referenceState captures tenant-wide solution/story references used for
// stale markers. It is computed per request from the read-core projections.
type referenceState struct {
	bySolution map[string]SolutionRecord
	active     map[string]bool
	referenced map[string]bool
}

func solutionTypeKey(epicID, typ string) string { return epicID + "|" + typ }

func loadReferenceState(ctx context.Context, solutions SolutionStore, stories StoryStore, tenantID string) (referenceState, *Error) {
	rs := referenceState{
		bySolution: map[string]SolutionRecord{},
		active:     map[string]bool{},
		referenced: map[string]bool{},
	}
	if solutions == nil {
		return rs, nil
	}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: tenantID}
	records, err := solutions.List(ctx, tenantID, tenantScope, SolutionFilter{IncludeArchive: true})
	if err != nil {
		return rs, err
	}
	for _, rec := range records {
		rs.bySolution[rec.ID] = rec
		if rec.Active && !rec.Archived() {
			rs.active[solutionTypeKey(rec.EpicID, rec.Type)] = true
		}
	}
	if stories == nil {
		return rs, nil
	}
	storyRecords, storyErr := stories.List(ctx, tenantID, tenantScope, StoryFilter{IncludeArchive: false})
	if storyErr != nil {
		return rs, storyErr
	}
	for _, story := range storyRecords {
		for _, ref := range story.SolutionRefs {
			rs.referenced[ref] = true
		}
	}
	return rs, nil
}

func (rs referenceState) solutionStale(sol SolutionRecord) bool {
	if !rs.referenced[sol.ID] || sol.Active {
		return false
	}
	return rs.active[solutionTypeKey(sol.EpicID, sol.Type)]
}

func (rs referenceState) storyStale(story StoryRecord) bool {
	for _, refID := range story.SolutionRefs {
		sol, ok := rs.bySolution[refID]
		if !ok {
			return true
		}
		if !sol.Active && rs.active[solutionTypeKey(sol.EpicID, sol.Type)] {
			return true
		}
	}
	return false
}

// ---- epics ----

// EpicDeps bundles stores used by the epic routes.
type EpicDeps struct {
	Epics        EpicStore
	Baselines    BaselineStore
	Requirements RequirementStore
	Solutions    SolutionStore
	Stories      StoryStore
}

type EpicService struct {
	Epics        EpicStore
	Baselines    BaselineStore
	Requirements RequirementStore
	Solutions    SolutionStore
	Stories      StoryStore
	Audit        AuditSink
	Now          func() time.Time
	authz        *Authorizer
}

func NewEpicService(deps EpicDeps) *EpicService {
	return &EpicService{
		Epics: deps.Epics, Baselines: deps.Baselines, Requirements: deps.Requirements,
		Solutions: deps.Solutions, Stories: deps.Stories,
		Audit: NopAuditSink{}, Now: time.Now,
	}
}

func (s *EpicService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func epicLoader(store EpicStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return epicResourceMeta(rec), nil
	}
}

type epicCreateRequest struct {
	Scope     *Scope         `json:"scope"`
	Title     flexString     `json:"title"`
	Baseline  flexString     `json:"baseline"`
	Owner     flexString     `json:"owner"`
	Followers flexStringList `json:"followers"`
	Progress  flexInt        `json:"progress"`
}

func (r *epicCreateRequest) RequestScope() *Scope { return r.Scope }

type epicPatchRequest struct {
	Title     flexString     `json:"title"`
	Owner     flexString     `json:"owner"`
	Followers flexStringList `json:"followers"`
	Progress  flexInt        `json:"progress"`
}

// RegisterEpicRoutes mounts epic CRUD routes on the collaboration router.
func RegisterEpicRoutes(rt *Router, deps EpicDeps) *EpicService {
	if rt == nil {
		panic("collabv1: router is required for epic routes")
	}
	if deps.Epics == nil {
		panic("collabv1: epic store is required")
	}
	svc := NewEpicService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := epicLoader(deps.Epics)
	rt.RegisterEndpoint(http.MethodGet, "/epics", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/epics", nil, func() any { return &epicCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/epics/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/epics/{id}", loader, nil, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodDelete, "/epics/{id}", loader, nil, svc.handleArchive)
	return svc
}

func (s *EpicService) allowedActions(ctx context.Context, ident Identity, rec EpicRecord) []string {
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
	if ident.TenantID != "" && scope.TenantID != ident.TenantID {
		return actions
	}
	access, err := a.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return actions
	}
	if err := a.checkAccess(ident, scope, access, true); err != nil {
		return actions
	}
	readable, allowErr := a.allowed(ctx, ident, access, scope, PermEpicRead)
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
	if can(PermEpicUpdate) {
		actions = append(actions, "update")
	}
	if can(PermEpicArchive) {
		actions = append(actions, "archive")
	}
	return actions
}

func (s *EpicService) requirementTitle(ctx context.Context, ident Identity, rec EpicRecord, cache map[string]string) (string, *Error) {
	cacheKey := "req:" + rec.RequirementID + "|base:" + rec.BaselineID
	if cache != nil {
		if title, ok := cache[cacheKey]; ok {
			return title, nil
		}
	}
	title := ""
	if s.Requirements != nil && rec.RequirementID != "" {
		req, err := s.Requirements.GetByID(ctx, rec.RequirementID)
		if err != nil {
			if err.Code != CodeNotFound {
				return "", err
			}
		} else {
			authErr := authorizeRelatedRead(ctx, s.authz, ident, PermRequirementRead, rec.Scope, requirementResourceMeta(req))
			switch {
			case authErr != nil:
				if authErr.Code == CodeInternal {
					return "", authErr
				}
			case s.authz == nil && req.Scope.TenantID != rec.Scope.TenantID:
				// Hidden without an authorizer.
			default:
				title = req.Title
			}
		}
	}
	if title == "" && s.Baselines != nil && rec.BaselineID != "" {
		baseline, err := s.Baselines.GetByID(ctx, rec.BaselineID)
		if err != nil {
			if err.Code != CodeNotFound {
				return "", err
			}
		} else {
			authErr := authorizeRelatedRead(ctx, s.authz, ident, PermBaselineRead, rec.Scope, baselineResourceMeta(baseline))
			switch {
			case authErr != nil:
				if authErr.Code == CodeInternal {
					return "", authErr
				}
			case s.authz == nil && baseline.Scope.TenantID != rec.Scope.TenantID:
				// Hidden without an authorizer.
			default:
				if t, ok := baseline.Snapshot["title"].(string); ok && strings.TrimSpace(t) != "" {
					title = t
				} else {
					title = baseline.Title
				}
			}
		}
	}
	if cache != nil {
		cache[cacheKey] = title
	}
	return title, nil
}

type epicDetailData struct {
	requirementTitle      string
	solutionIDs           []string
	storyIDs              []string
	hasUnarchivedChildren bool
}

func (s *EpicService) loadDetailData(ctx context.Context, ident Identity, rec EpicRecord, cache map[string]string) (epicDetailData, *Error) {
	data := epicDetailData{solutionIDs: []string{}, storyIDs: []string{}}
	if s.Solutions != nil {
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: rec.Scope.TenantID}
		sols, err := s.Solutions.List(ctx, rec.Scope.TenantID, tenantScope, SolutionFilter{EpicID: rec.ID})
		if err != nil {
			return epicDetailData{}, err
		}
		if len(sols) > 0 {
			data.hasUnarchivedChildren = true
		}
		sort.SliceStable(sols, func(i, j int) bool {
			if !sols[i].CreatedAt.Equal(sols[j].CreatedAt) {
				return sols[i].CreatedAt.Before(sols[j].CreatedAt)
			}
			return sols[i].ID < sols[j].ID
		})
		for _, sol := range sols {
			authErr := authorizeRelatedRead(ctx, s.authz, ident, PermSolutionRead, sol.Scope, solutionResourceMeta(sol))
			if authErr != nil {
				if authErr.Code == CodeInternal {
					return epicDetailData{}, authErr
				}
				continue
			}
			data.solutionIDs = append(data.solutionIDs, sol.ID)
		}
	}
	if s.Stories != nil {
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: rec.Scope.TenantID}
		stories, err := s.Stories.List(ctx, rec.Scope.TenantID, tenantScope, StoryFilter{EpicID: rec.ID})
		if err != nil {
			return epicDetailData{}, err
		}
		if len(stories) > 0 {
			data.hasUnarchivedChildren = true
		}
		sort.SliceStable(stories, func(i, j int) bool {
			if !stories[i].CreatedAt.Equal(stories[j].CreatedAt) {
				return stories[i].CreatedAt.Before(stories[j].CreatedAt)
			}
			return stories[i].ID < stories[j].ID
		})
		for _, story := range stories {
			authErr := authorizeRelatedRead(ctx, s.authz, ident, PermStoryRead, story.Scope, storyResourceMeta(story))
			if authErr != nil {
				if authErr.Code == CodeInternal {
					return epicDetailData{}, authErr
				}
				continue
			}
			data.storyIDs = append(data.storyIDs, story.ID)
		}
	}
	title, titleErr := s.requirementTitle(ctx, ident, rec, cache)
	if titleErr != nil {
		return epicDetailData{}, titleErr
	}
	data.requirementTitle = title
	return data, nil
}

func (s *EpicService) detailView(ctx context.Context, ident Identity, rec EpicRecord, cache map[string]string) (EpicView, *Error) {
	data, err := s.loadDetailData(ctx, ident, rec, cache)
	if err != nil {
		return EpicView{}, err
	}
	return rec.View(data.requirementTitle, data.solutionIDs, data.storyIDs, true), nil
}

func (s *EpicService) loadConfirmedBaseline(ctx context.Context, ident Identity, baselineID string, scope Scope) (BaselineRecord, RequirementRecord, *Error) {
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
	target := &ResourceMeta{Kind: "epic", Subtype: "epic", Scope: scope}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermBaselineRead, scope, baselineResourceMeta(baseline)); authErr != nil {
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(authErr, "baseline")
	}
	if s.authz == nil && baseline.Scope.TenantID != scope.TenantID {
		assocErr := ErrNotFound()
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermBaselineRead, scope, baseline.Scope, baselineResourceMeta(baseline), assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, withNotFoundField(assocErr, "baseline")
	}
	if assocErr := ValidateAssociationScopes(scope, baseline.Scope); assocErr != nil {
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermEpicCreate, scope, baseline.Scope, target, assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	if baseline.State != "confirmed" || strings.TrimSpace(baseline.RequirementID) == "" {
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
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermEpicCreate, scope, requirement.Scope, target, assocErr, map[string]any{"relation": "baseline"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	if assocErr := ValidateAssociationScopes(scope, requirement.Scope); assocErr != nil {
		auditAssociationDenied(ctx, s.authz, s.Audit, ident, PermEpicCreate, scope, requirement.Scope, target, assocErr, map[string]any{"relation": "requirement"})
		return BaselineRecord{}, RequirementRecord{}, assocErr
	}
	if requirement.Archived() {
		return BaselineRecord{}, RequirementRecord{}, ErrInvalidEdge("requirement is archived")
	}
	return baseline, requirement, nil
}

func (s *EpicService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req epicCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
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
	if req.Baseline.Invalid || req.Baseline.Null || strings.TrimSpace(req.Baseline.Value) == "" {
		WriteError(w, r, ErrInvalidField("baseline", "baseline is required"))
		return
	}
	baselineID := strings.TrimSpace(req.Baseline.Value)
	if !ValidUUID(baselineID) || strings.ToLower(baselineID) != baselineID {
		WriteError(w, r, ErrInvalidField("baseline", "baseline must be a canonical UUID"))
		return
	}
	baseline, requirement, baseErr := s.loadConfirmedBaseline(r.Context(), ident, baselineID, scope)
	if baseErr != nil {
		WriteError(w, r, baseErr)
		return
	}
	owner := ""
	if req.Owner.Set {
		if req.Owner.Invalid {
			WriteError(w, r, ErrInvalidField("owner", "owner must be a string or null"))
			return
		}
		if !req.Owner.Null {
			owner, err = normalizeOwnerID(req.Owner.Value)
			if err != nil {
				WriteError(w, r, err)
				return
			}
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
	progress := 0
	if req.Progress.Set {
		progress, err = validateEpicProgress(req.Progress)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	}
	rec := EpicRecord{
		Scope:         scope,
		Title:         title,
		State:         EpicStateDraft,
		BaselineID:    baseline.ID,
		RequirementID: baseline.RequirementID,
		OwnerID:       owner,
		Followers:     followers,
		Progress:      progress,
	}
	created, err := s.Epics.Create(r.Context(), rec, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := created.View(requirement.Title, []string{}, []string{}, true)
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "epic.create", created.Scope, "epic", created.ID, map[string]any{
		"baseline_id": created.BaselineID, "requirement_id": created.RequirementID,
	})
	WriteData(w, r, http.StatusCreated, view, s.allowedActions(r.Context(), ident, created))
}

func (s *EpicService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Epics.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view, viewErr := s.detailView(r.Context(), ident, rec, map[string]string{})
	if viewErr != nil {
		WriteError(w, r, viewErr)
		return
	}
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, rec))
}

func (s *EpicService) handlePatch(w http.ResponseWriter, r *http.Request) {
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
	var req epicPatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if !req.Title.Set && !req.Owner.Set && !req.Followers.Set && !req.Progress.Set {
		WriteError(w, r, ErrInvalidField("", "at least one editable field must be provided"))
		return
	}
	current, err := s.Epics.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, epicArchivedError())
		return
	}
	candidate := cloneEpicRecord(current)
	changed := []string{}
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
	if req.Owner.Set {
		if req.Owner.Invalid {
			WriteError(w, r, ErrInvalidField("owner", "owner must be a string or null"))
			return
		}
		if req.Owner.Null {
			candidate.OwnerID = ""
		} else {
			owner, ownerErr := normalizeOwnerID(req.Owner.Value)
			if ownerErr != nil {
				WriteError(w, r, ownerErr)
				return
			}
			candidate.OwnerID = owner
		}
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
	if req.Progress.Set {
		progress, progressErr := validateEpicProgress(req.Progress)
		if progressErr != nil {
			WriteError(w, r, progressErr)
			return
		}
		candidate.Progress = progress
		changed = append(changed, "progress")
	}
	detail, detailErr := s.loadDetailData(r.Context(), ident, current, map[string]string{})
	if detailErr != nil {
		WriteError(w, r, detailErr)
		return
	}
	updated, err := s.Epics.Update(r.Context(), scope.TenantID, current.ID, meta.Rev, candidate, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := updated.View(detail.requirementTitle, detail.solutionIDs, detail.storyIDs, true)
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "epic.update", updated.Scope, "epic", updated.ID, map[string]any{"fields": changed})
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, updated))
}

func (s *EpicService) handleArchive(w http.ResponseWriter, r *http.Request) {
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
	current, err := s.Epics.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, ErrInvalidEdge("epic is already archived"))
		return
	}
	detail, detailErr := s.loadDetailData(r.Context(), ident, current, map[string]string{})
	if detailErr != nil {
		WriteError(w, r, detailErr)
		return
	}
	if detail.hasUnarchivedChildren {
		WriteError(w, r, ErrInvalidEdge("epic has associated solution versions or stories and cannot be archived"))
		return
	}
	archived, err := s.Epics.Archive(r.Context(), scope.TenantID, current.ID, meta.Rev, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := archived.View(detail.requirementTitle, detail.solutionIDs, detail.storyIDs, true)
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "epic.archive", archived.Scope, "epic", archived.ID, nil)
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, archived))
}

func (s *EpicService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	filter := EpicFilter{}
	var ferr *Error
	if filter.RequirementID, ferr = parseCanonicalUUIDQuery(q.Get("requirement_id"), "requirement_id"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.BaselineID, ferr = parseCanonicalUUIDQuery(q.Get("baseline_id"), "baseline_id"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.State, ferr = parseSlugQuery(q.Get("state"), "state"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.OwnerID, ferr = parseCanonicalUUIDQuery(q.Get("owner"), "owner"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.IncludeArchive, ferr = parseBoolQuery(q.Get("include_archived"), "include_archived"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.Q, _, ferr = ParseQ(r); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Epics.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	type epicListItem struct {
		key  string
		view EpicView
	}
	items := make([]epicListItem, 0, len(records))
	titleCache := map[string]string{}
	for _, rec := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermEpicRead, scope, epicResourceMeta(rec)); authErr != nil {
				continue
			}
		}
		title, titleErr := s.requirementTitle(r.Context(), ident, rec, titleCache)
		if titleErr != nil {
			WriteError(w, r, titleErr)
			return
		}
		view := rec.View(title, nil, nil, false)
		items = append(items, epicListItem{key: rec.UpdatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: view})
	}
	paged, nextCursor := paginateViews(items, func(it epicListItem) string { return it.key }, func(it epicListItem) string { return it.view.ID }, page, r)
	views := make([]EpicView, 0, len(paged))
	for _, it := range paged {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

// ---- solutions ----

// SolutionDeps bundles stores used by the solution routes.
type SolutionDeps struct {
	Solutions   SolutionStore
	Epics       EpicStore
	Attachments AttachmentStore
	Stories     StoryStore
}

type SolutionService struct {
	Solutions   SolutionStore
	Epics       EpicStore
	Attachments AttachmentStore
	Stories     StoryStore
	Audit       AuditSink
	Now         func() time.Time
	authz       *Authorizer
}

func NewSolutionService(deps SolutionDeps) *SolutionService {
	return &SolutionService{
		Solutions: deps.Solutions, Epics: deps.Epics, Attachments: deps.Attachments, Stories: deps.Stories,
		Audit: NopAuditSink{}, Now: time.Now,
	}
}

func (s *SolutionService) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func solutionLoader(store SolutionStore) ResourceLoader {
	return func(ctx context.Context, _ *http.Request, id string) (*ResourceMeta, *Error) {
		rec, err := store.GetByID(ctx, id)
		if err != nil {
			return nil, err
		}
		return solutionResourceMeta(rec), nil
	}
}

type solutionCreateRequest struct {
	Scope  *Scope     `json:"scope"`
	Epic   flexString `json:"epic"`
	Type   flexString `json:"type"`
	No     flexString `json:"no"`
	Tag    flexString `json:"tag"`
	Reason flexString `json:"reason"`
	File   flexString `json:"file"`
}

func (r *solutionCreateRequest) RequestScope() *Scope { return r.Scope }

type solutionPatchRequest struct {
	No     flexString `json:"no"`
	Tag    flexString `json:"tag"`
	Reason flexString `json:"reason"`
	File   flexString `json:"file"`
}

type solutionActivateRequest struct {
	Reason flexString `json:"reason"`
}

// RegisterSolutionRoutes mounts solution version and activation routes.
func RegisterSolutionRoutes(rt *Router, deps SolutionDeps) *SolutionService {
	if rt == nil {
		panic("collabv1: router is required for solution routes")
	}
	if deps.Solutions == nil {
		panic("collabv1: solution store is required")
	}
	svc := NewSolutionService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	loader := solutionLoader(deps.Solutions)
	rt.RegisterEndpoint(http.MethodGet, "/solutions", nil, nil, svc.handleList)
	rt.RegisterEndpoint(http.MethodPost, "/solutions", nil, func() any { return &solutionCreateRequest{} }, svc.handleCreate)
	rt.RegisterEndpoint(http.MethodGet, "/solutions/{id}", loader, nil, svc.handleGet)
	rt.RegisterEndpoint(http.MethodPatch, "/solutions/{id}", loader, nil, svc.handlePatch)
	rt.RegisterEndpoint(http.MethodDelete, "/solutions/{id}", loader, nil, svc.handleArchive)
	rt.RegisterEndpoint(http.MethodPost, "/solutions/{id}/activate", loader, func() any { return &solutionActivateRequest{} }, svc.handleActivate)
	return svc
}

func (s *SolutionService) allowedActions(ctx context.Context, ident Identity, rec SolutionRecord) []string {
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
	if ident.TenantID != "" && scope.TenantID != ident.TenantID {
		return actions
	}
	access, err := a.Directory.LoadAccess(ctx, ident, scope)
	if err != nil {
		return actions
	}
	if err := a.checkAccess(ident, scope, access, true); err != nil {
		return actions
	}
	readable, allowErr := a.allowed(ctx, ident, access, scope, PermSolutionRead)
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
	canUpdate := can(PermSolutionUpdate)
	if canUpdate {
		actions = append(actions, "update")
	}
	if canUpdate && !rec.Active {
		actions = append(actions, "activate")
	}
	if can(PermSolutionArchive) {
		actions = append(actions, "archive")
	}
	return actions
}

func attachmentMetaFromRecord(rec AttachmentRecord) *AttachmentMeta {
	return &AttachmentMeta{ID: rec.ID, Filename: rec.Filename, ContentType: rec.ContentType, SizeBytes: rec.SizeBytes}
}

func (s *SolutionService) attachmentMetaForRecord(ctx context.Context, ident Identity, requested Scope, tenantID string, rec AttachmentRecord) *AttachmentMeta {
	if rec.ID == "" || rec.Scope.TenantID != tenantID {
		return nil
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermAttachmentRead, requested, attachmentResourceMeta(rec)); authErr != nil {
		return nil
	}
	return attachmentMetaFromRecord(rec)
}

func (s *SolutionService) attachmentMetaFor(ctx context.Context, ident Identity, requested Scope, tenantID, fileID string) *AttachmentMeta {
	if fileID == "" || s.Attachments == nil {
		return nil
	}
	rec, err := s.Attachments.GetMeta(ctx, fileID)
	if err != nil {
		return nil
	}
	return s.attachmentMetaForRecord(ctx, ident, requested, tenantID, rec)
}

func (s *SolutionService) loadAttachmentRecords(ctx context.Context, tenantID string) map[string]AttachmentRecord {
	recordsByID := map[string]AttachmentRecord{}
	if s.Attachments == nil {
		return recordsByID
	}
	tenantScope := Scope{Kind: ScopeKindTenant, TenantID: tenantID}
	records, err := s.Attachments.List(ctx, tenantID, tenantScope, AttachmentFilter{})
	if err != nil {
		return recordsByID
	}
	for _, rec := range records {
		if rec.Scope.TenantID != tenantID {
			continue
		}
		recordsByID[rec.ID] = rec
	}
	return recordsByID
}

func (s *SolutionService) attachmentMetaFromRecords(ctx context.Context, ident Identity, requested Scope, tenantID string, records map[string]AttachmentRecord, fileID string) *AttachmentMeta {
	if fileID == "" {
		return nil
	}
	rec, ok := records[fileID]
	if !ok {
		return nil
	}
	return s.attachmentMetaForRecord(ctx, ident, requested, tenantID, rec)
}

func (s *SolutionService) validateSolutionFile(ctx context.Context, ident Identity, raw string, epic EpicRecord) (string, *AttachmentMeta, *Error) {
	fileID := strings.TrimSpace(raw)
	if fileID == "" || !ValidUUID(fileID) || strings.ToLower(fileID) != fileID {
		return "", nil, ErrInvalidField("file", "file must reference an uploaded attachment")
	}
	if s.Attachments == nil {
		return "", nil, ErrInvalidField("file", "file must reference an uploaded attachment")
	}
	rec, err := s.Attachments.GetMeta(ctx, fileID)
	if err != nil {
		if err.Code == CodeNotFound {
			return "", nil, ErrInvalidField("file", "file must reference an uploaded attachment")
		}
		return "", nil, err
	}
	if authErr := authorizeRelatedRead(ctx, s.authz, ident, PermAttachmentRead, rec.Scope, attachmentResourceMeta(rec)); authErr != nil {
		return "", nil, authErr
	}
	if rec.Scope.TenantID != epic.Scope.TenantID {
		return "", nil, ErrNotFound()
	}
	if rec.RequirementID == "" || rec.RequirementID != epic.RequirementID {
		return "", nil, ErrInvalidField("file", "file must belong to the epic requirement")
	}
	lowerName := strings.ToLower(rec.Filename)
	if strings.HasSuffix(lowerName, ".svg") || strings.HasSuffix(lowerName, ".svgz") {
		return "", nil, ErrInvalidField("file", "SVG files are not allowed")
	}
	if strings.Contains(normalizeMediaType(rec.ContentType), "svg") {
		return "", nil, ErrInvalidField("file", "SVG content is not allowed")
	}
	if rec.SizeBytes <= 0 {
		return "", nil, ErrInvalidField("file", "file must not be empty")
	}
	if rec.SizeBytes > MaxAttachmentBytes {
		return "", nil, ErrInvalidField("file", "file must be at most 50 MB")
	}
	return rec.ID, attachmentMetaFromRecord(rec), nil
}

func epicNotFoundWithField() *Error {
	return newError(http.StatusNotFound, CodeNotFound, "epic not found", "epic")
}

func withEpicNotFoundField(err *Error) *Error {
	return withNotFoundField(err, "epic")
}

func (s *SolutionService) authorizeParentEpic(ctx context.Context, ident Identity, epic EpicRecord, requested Scope) *Error {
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

func (s *SolutionService) loadEpicForSolution(ctx context.Context, epicID string) (EpicRecord, *Error) {
	if s.Epics == nil {
		return EpicRecord{}, ErrInternal()
	}
	epicNotFound := newError(http.StatusNotFound, CodeNotFound, "epic not found", "epic")
	epicID = strings.TrimSpace(epicID)
	if epicID == "" || !ValidUUID(epicID) || strings.ToLower(epicID) != epicID {
		return EpicRecord{}, epicNotFound
	}
	rec, err := s.Epics.GetByID(ctx, epicID)
	if err != nil {
		if err.Code == CodeNotFound {
			return EpicRecord{}, epicNotFound
		}
		return EpicRecord{}, err
	}
	return rec, nil
}

func (s *SolutionService) handleCreate(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	var req solutionCreateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Epic.Invalid || req.Epic.Null || strings.TrimSpace(req.Epic.Value) == "" {
		WriteError(w, r, newError(http.StatusNotFound, CodeNotFound, "epic not found", "epic"))
		return
	}
	epic, epicErr := s.loadEpicForSolution(r.Context(), req.Epic.Value)
	if epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if parentErr := s.authorizeParentEpic(r.Context(), ident, epic, scope); parentErr != nil {
		WriteError(w, r, parentErr)
		return
	}
	if epic.Archived() {
		WriteError(w, r, epicArchivedError())
		return
	}
	if assocErr := ValidateAssociationScopes(scope, epic.Scope); assocErr != nil {
		auditAssociationDenied(r.Context(), s.authz, s.Audit, ident, PermSolutionCreate, scope, epic.Scope, &ResourceMeta{Kind: "solution", Subtype: "solution", Scope: scope}, assocErr, map[string]any{"relation": "epic"})
		WriteError(w, r, assocErr)
		return
	}
	if req.Type.Invalid || req.Type.Null {
		WriteError(w, r, ErrInvalidField("type", "type must be product or tech"))
		return
	}
	typ, err := normalizeSolutionType(req.Type.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if req.No.Invalid || req.No.Null {
		WriteError(w, r, ErrInvalidField("no", "no is required"))
		return
	}
	no, err := normalizeSolutionNo(req.No.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Tag.Invalid || req.Tag.Null {
		WriteError(w, r, ErrInvalidField("tag", "tag is required"))
		return
	}
	tag, err := normalizeSolutionTag(req.Tag.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Reason.Invalid || req.Reason.Null {
		WriteError(w, r, ErrInvalidField("reason", "reason is required"))
		return
	}
	reason, err := normalizeSolutionReason(req.Reason.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	fileID := ""
	var fileMeta *AttachmentMeta
	if req.File.Set && !req.File.Null {
		if req.File.Invalid {
			WriteError(w, r, ErrInvalidField("file", "file must reference an uploaded attachment"))
			return
		}
		fileID, fileMeta, err = s.validateSolutionFile(r.Context(), ident, req.File.Value, epic)
		if err != nil {
			WriteError(w, r, err)
			return
		}
	} else if req.File.Set && req.File.Null {
		fileID = ""
	}
	rec := SolutionRecord{
		Scope:  scope,
		EpicID: epic.ID,
		Type:   typ,
		No:     no,
		Tag:    tag,
		Reason: reason,
		FileID: fileID,
		Active: false,
	}
	created, err := s.Solutions.Create(r.Context(), rec, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := created.View(fileMeta, false)
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "solution.create", created.Scope, "solution", created.ID, map[string]any{
		"epic_id": created.EpicID, "type": created.Type, "no": created.No,
	})
	WriteData(w, r, http.StatusCreated, view, s.allowedActions(r.Context(), ident, created))
}

func (s *SolutionService) handleGet(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, _ := ScopeFromContext(r.Context())
	meta, ok := ResourceFromContext(r.Context())
	if !ok || meta == nil {
		WriteError(w, r, ErrNotFound())
		return
	}
	rec, err := s.Solutions.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if scope.TenantID == "" {
		scope = rec.Scope
	}
	refs, refErr := loadReferenceState(r.Context(), s.Solutions, s.Stories, rec.Scope.TenantID)
	if refErr != nil {
		WriteError(w, r, refErr)
		return
	}
	fileMeta := s.attachmentMetaFor(r.Context(), ident, scope, rec.Scope.TenantID, rec.FileID)
	WriteData(w, r, http.StatusOK, rec.View(fileMeta, refs.solutionStale(rec)), s.allowedActions(r.Context(), ident, rec))
}

func (s *SolutionService) handlePatch(w http.ResponseWriter, r *http.Request) {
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
	var req solutionPatchRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if !req.No.Set && !req.Tag.Set && !req.Reason.Set && !req.File.Set {
		WriteError(w, r, ErrInvalidField("", "at least one editable field must be provided"))
		return
	}
	current, err := s.Solutions.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	epic, epicErr := s.loadEpicForSolution(r.Context(), current.EpicID)
	if epicErr != nil {
		WriteError(w, r, epicErr)
		return
	}
	if parentErr := s.authorizeParentEpic(r.Context(), ident, epic, scope); parentErr != nil {
		WriteError(w, r, parentErr)
		return
	}
	if current.Archived() {
		WriteError(w, r, solutionArchivedError())
		return
	}
	candidate := cloneSolutionRecord(current)
	changed := []string{}
	var fileMeta *AttachmentMeta
	if req.No.Set {
		if req.No.Invalid || req.No.Null {
			WriteError(w, r, ErrInvalidField("no", "no is required"))
			return
		}
		no, noErr := normalizeSolutionNo(req.No.Value)
		if noErr != nil {
			WriteError(w, r, noErr)
			return
		}
		candidate.No = no
		changed = append(changed, "no")
	}
	if req.Tag.Set {
		if req.Tag.Invalid || req.Tag.Null {
			WriteError(w, r, ErrInvalidField("tag", "tag is required"))
			return
		}
		tag, tagErr := normalizeSolutionTag(req.Tag.Value)
		if tagErr != nil {
			WriteError(w, r, tagErr)
			return
		}
		candidate.Tag = tag
		changed = append(changed, "tag")
	}
	if req.Reason.Set {
		if req.Reason.Invalid || req.Reason.Null {
			WriteError(w, r, ErrInvalidField("reason", "reason is required"))
			return
		}
		reason, reasonErr := normalizeSolutionReason(req.Reason.Value)
		if reasonErr != nil {
			WriteError(w, r, reasonErr)
			return
		}
		candidate.Reason = reason
		changed = append(changed, "reason")
	}
	if req.File.Set {
		if req.File.Invalid {
			WriteError(w, r, ErrInvalidField("file", "file must reference an uploaded attachment"))
			return
		}
		if req.File.Null || strings.TrimSpace(req.File.Value) == "" {
			candidate.FileID = ""
		} else {
			fileID, validatedMeta, fileErr := s.validateSolutionFile(r.Context(), ident, req.File.Value, epic)
			if fileErr != nil {
				WriteError(w, r, fileErr)
				return
			}
			candidate.FileID = fileID
			fileMeta = validatedMeta
		}
		changed = append(changed, "file")
	}
	refs, refErr := loadReferenceState(r.Context(), s.Solutions, s.Stories, current.Scope.TenantID)
	if refErr != nil {
		WriteError(w, r, refErr)
		return
	}
	if !req.File.Set && candidate.FileID != "" {
		fileMeta = s.attachmentMetaFor(r.Context(), ident, scope, current.Scope.TenantID, candidate.FileID)
	}
	updated, err := s.Solutions.Update(r.Context(), scope.TenantID, current.ID, meta.Rev, candidate, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := updated.View(fileMeta, refs.solutionStale(updated))
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "solution.update", updated.Scope, "solution", updated.ID, map[string]any{"fields": changed})
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, updated))
}

func (s *SolutionService) handleArchive(w http.ResponseWriter, r *http.Request) {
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
	current, err := s.Solutions.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, ErrInvalidEdge("solution version is already archived"))
		return
	}
	if !solutionIsDraft(current) {
		WriteError(w, r, ErrInvalidEdge("only unactivated draft solution versions can be archived"))
		return
	}
	if s.Stories != nil {
		tenantScope := Scope{Kind: ScopeKindTenant, TenantID: current.Scope.TenantID}
		referencing, listErr := s.Stories.List(r.Context(), current.Scope.TenantID, tenantScope, StoryFilter{SolutionRef: current.ID, IncludeArchive: false})
		if listErr != nil {
			WriteError(w, r, listErr)
			return
		}
		if len(referencing) > 0 {
			WriteError(w, r, ErrInvalidEdge("solution version is referenced by stories and cannot be archived"))
			return
		}
	}
	fileMeta := s.attachmentMetaFor(r.Context(), ident, scope, current.Scope.TenantID, current.FileID)
	archived, err := s.Solutions.Archive(r.Context(), scope.TenantID, current.ID, meta.Rev, ident.ActorID(), s.now())
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := archived.View(fileMeta, false)
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "solution.archive", archived.Scope, "solution", archived.ID, nil)
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, archived))
}

func (s *SolutionService) handleActivate(w http.ResponseWriter, r *http.Request) {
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
	var req solutionActivateRequest
	if err := DecodeBody(r, &req); err != nil {
		WriteError(w, r, err)
		return
	}
	if req.Reason.Invalid || req.Reason.Null || strings.TrimSpace(req.Reason.Value) == "" {
		WriteError(w, r, ErrInvalidField("reason", "reason is required"))
		return
	}
	reason, err := normalizeSolutionReason(req.Reason.Value)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	current, err := s.Solutions.GetByID(r.Context(), meta.ID)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	if current.Archived() {
		WriteError(w, r, ErrInvalidEdge("archived solution version cannot be activated"))
		return
	}
	fileMeta := s.attachmentMetaFor(r.Context(), ident, scope, current.Scope.TenantID, current.FileID)
	result, err := s.Solutions.Activate(r.Context(), SolutionActivateInput{
		TenantID:    scope.TenantID,
		SolutionID:  current.ID,
		ExpectedRev: meta.Rev,
		Reason:      reason,
		ActorID:     ident.ActorID(),
		Now:         s.now(),
	})
	if err != nil {
		WriteError(w, r, err)
		return
	}
	view := result.Solution.View(fileMeta, false)
	deactivatedIDs := make([]string, 0, len(result.Deactivated))
	for _, rec := range result.Deactivated {
		deactivatedIDs = append(deactivatedIDs, rec.ID)
	}
	recordEpicSolutionAudit(r.Context(), r, s.Audit, s.now(), ident, "solution.activate", result.Solution.Scope, "solution", result.Solution.ID, map[string]any{
		"epic_id": result.Solution.EpicID, "type": result.Solution.Type, "deactivated_count": len(deactivatedIDs), "deactivated_ids": deactivatedIDs,
	})
	WriteData(w, r, http.StatusOK, view, s.allowedActions(r.Context(), ident, result.Solution))
}

func (s *SolutionService) handleList(w http.ResponseWriter, r *http.Request) {
	ident, _ := IdentityFromContext(r.Context())
	scope, ok := ScopeFromContext(r.Context())
	if !ok {
		WriteError(w, r, ErrInternal())
		return
	}
	q := r.URL.Query()
	filter := SolutionFilter{}
	var ferr *Error
	epicRaw := q.Get("epic")
	if strings.TrimSpace(epicRaw) == "" {
		epicRaw = q.Get("epic_id")
	}
	if filter.EpicID, ferr = parseCanonicalUUIDQuery(epicRaw, "epic"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if rawType := strings.TrimSpace(q.Get("type")); rawType != "" {
		normalized, typeErr := normalizeSolutionType(rawType)
		if typeErr != nil {
			WriteError(w, r, typeErr)
			return
		}
		filter.Type = normalized
	}
	if filter.IncludeArchive, ferr = parseBoolQuery(q.Get("include_archived"), "include_archived"); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	if filter.Q, _, ferr = ParseQ(r); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
	}
	records, err := s.Solutions.List(r.Context(), scope.TenantID, scope, filter)
	if err != nil {
		WriteError(w, r, err)
		return
	}
	refs, refErr := loadReferenceState(r.Context(), s.Solutions, s.Stories, scope.TenantID)
	if refErr != nil {
		WriteError(w, r, refErr)
		return
	}
	attachmentRecords := s.loadAttachmentRecords(r.Context(), scope.TenantID)
	type solutionListItem struct {
		key  string
		view SolutionView
	}
	items := make([]solutionListItem, 0, len(records))
	for _, rec := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermSolutionRead, scope, solutionResourceMeta(rec)); authErr != nil {
				continue
			}
		}
		fileMeta := s.attachmentMetaFromRecords(r.Context(), ident, scope, rec.Scope.TenantID, attachmentRecords, rec.FileID)
		view := rec.View(fileMeta, refs.solutionStale(rec))
		items = append(items, solutionListItem{key: rec.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000000Z"), view: view})
	}
	paged, nextCursor := paginateViews(items, func(it solutionListItem) string { return it.key }, func(it solutionListItem) string { return it.view.ID }, page, r)
	views := make([]SolutionView, 0, len(paged))
	for _, it := range paged {
		views = append(views, it.view)
	}
	WriteList(w, r, views, nextCursor)
}

// ---- stories (read-only related query, T-08a) ----

// StoryQueryDeps bundles stores used by the story query route.
type StoryQueryDeps struct {
	Stories   StoryStore
	Solutions SolutionStore
}

type StoryQueryService struct {
	Stories   StoryStore
	Solutions SolutionStore
	Audit     AuditSink
	Now       func() time.Time
	authz     *Authorizer
}

func NewStoryQueryService(deps StoryQueryDeps) *StoryQueryService {
	return &StoryQueryService{Stories: deps.Stories, Solutions: deps.Solutions, Audit: NopAuditSink{}, Now: time.Now}
}

func storyResourceMeta(rec StoryRecord) *ResourceMeta {
	state := rec.State
	if rec.Archived() {
		state = "archived"
	}
	return &ResourceMeta{ID: rec.ID, Kind: "story", Subtype: "story", Scope: rec.Scope, State: state, Rev: rec.Rev}
}

// RegisterStoryQueryRoutes mounts the read-only story query route required by
// epic related-story views and solution stale detection. Full story CRUD,
// links, and dispatch belong to the story slice.
func RegisterStoryQueryRoutes(rt *Router, deps StoryQueryDeps) *StoryQueryService {
	if rt == nil {
		panic("collabv1: router is required for story query routes")
	}
	if deps.Stories == nil {
		panic("collabv1: story store is required")
	}
	svc := NewStoryQueryService(deps)
	if a := rt.Authorizer(); a != nil {
		svc.authz = a
		if a.Audit != nil {
			svc.Audit = a.Audit
		}
		if a.Now != nil {
			svc.Now = a.Now
		}
	}
	rt.RegisterEndpoint(http.MethodGet, "/stories", nil, nil, svc.handleList)
	return svc
}

func (s *StoryQueryService) handleList(w http.ResponseWriter, r *http.Request) {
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
	if filter.Q, _, ferr = ParseQ(r); ferr != nil {
		WriteError(w, r, ferr)
		return
	}
	page, pageErr := PageFromRequest(r)
	if pageErr != nil {
		WriteError(w, r, pageErr)
		return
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
	for _, rec := range records {
		if s.authz != nil {
			if _, authErr := s.authz.AuthorizeObject(r.Context(), ident, PermStoryRead, scope, storyResourceMeta(rec)); authErr != nil {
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
	WriteList(w, r, views, nextCursor)
}
