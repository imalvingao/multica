package handler

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/collab/shared"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// optionLabelResolver resolves display labels for trace filter option
// candidates. It only returns labels for objects the caller can read in the
// requested scope and for directory entries the caller can read through the
// same directory rules as the corresponding list APIs. Missing entries fall
// back to event/audit metadata in the trace handlers.
type optionLabelResolver struct {
	db           dbExecutor
	authorizer   *collabv1.Authorizer
	requirements collabv1.RequirementStore
	epics        collabv1.EpicStore
	solutions    collabv1.SolutionStore
	stories      collabv1.StoryStore
	baselines    collabv1.BaselineStore
	changes      collabv1.ChangeStore
	acceptances  collabv1.AcceptanceStore
	handovers    collabv1.HandoverStore
	planning     collabv1.PlanningStore
}

func newOptionLabelResolver(h *Handler, auth *collabv1.Authorizer, deps optionLabelStores) *optionLabelResolver {
	return &optionLabelResolver{
		db:           h.DB,
		authorizer:   auth,
		requirements: deps.requirements,
		epics:        deps.epics,
		solutions:    deps.solutions,
		stories:      deps.stories,
		baselines:    deps.baselines,
		changes:      deps.changes,
		acceptances:  deps.acceptances,
		handovers:    deps.handovers,
		planning:     deps.planning,
	}
}

type optionLabelStores struct {
	requirements collabv1.RequirementStore
	epics        collabv1.EpicStore
	solutions    collabv1.SolutionStore
	stories      collabv1.StoryStore
	baselines    collabv1.BaselineStore
	changes      collabv1.ChangeStore
	acceptances  collabv1.AcceptanceStore
	handovers    collabv1.HandoverStore
	planning     collabv1.PlanningStore
}

type optionScopeAuthorizer struct {
	authorizer *collabv1.Authorizer
	ctx        context.Context
	identity   collabv1.Identity
	decisions  map[string]bool
}

func newOptionScopeAuthorizer(ctx context.Context, authorizer *collabv1.Authorizer, identity collabv1.Identity) *optionScopeAuthorizer {
	return &optionScopeAuthorizer{
		authorizer: authorizer,
		ctx:        ctx,
		identity:   identity,
		decisions:  map[string]bool{},
	}
}

func optionScopeKey(scope collabv1.Scope) string {
	return fmt.Sprintf("%s|%s|%s|%s", scope.Kind, scope.TenantID, scope.WorkspaceID, scope.ProjectID)
}

// canRead caches decisions by the exact permission and full record scope. A
// workspace-level list can contain records from child projects with different
// visibility, so the request scope check alone is not sufficient.
func (a *optionScopeAuthorizer) canRead(perm collabv1.Permission, scope collabv1.Scope) bool {
	if a == nil || a.authorizer == nil {
		return false
	}
	key := string(perm) + "\x00" + optionScopeKey(scope)
	if allowed, ok := a.decisions[key]; ok {
		return allowed
	}
	allowed, err := a.authorizer.CanAccessScope(a.ctx, a.identity, perm, scope)
	if err != nil {
		allowed = false
	}
	a.decisions[key] = allowed
	return allowed
}

// recordAllowed requires both that the record belongs inside the requested
// scope and that the caller can read the record's actual scope.
func (a *optionScopeAuthorizer) recordAllowed(perm collabv1.Permission, requested, recordScope collabv1.Scope) bool {
	if !collabv1.ScopeCovers(requested, recordScope) {
		return false
	}
	return a.canRead(perm, recordScope)
}

func planningScope(meta shared.RecordMeta) collabv1.Scope {
	out := collabv1.Scope{
		Kind:     collabv1.ScopeKind(meta.ScopeKind),
		TenantID: meta.TenantID.String(),
	}
	if meta.WorkspaceID != nil {
		out.WorkspaceID = meta.WorkspaceID.String()
	}
	if meta.ProjectID != nil {
		out.ProjectID = meta.ProjectID.String()
	}
	return out
}

func sharedScopeFor(scope collabv1.Scope) (shared.Scope, bool) {
	tenantID, err := uuid.Parse(scope.TenantID)
	if err != nil {
		return shared.Scope{}, false
	}
	var workspaceID, projectID *uuid.UUID
	if scope.WorkspaceID != "" {
		parsed, parseErr := uuid.Parse(scope.WorkspaceID)
		if parseErr != nil {
			return shared.Scope{}, false
		}
		workspaceID = &parsed
	}
	if scope.ProjectID != "" {
		parsed, parseErr := uuid.Parse(scope.ProjectID)
		if parseErr != nil {
			return shared.Scope{}, false
		}
		projectID = &parsed
	}
	out, err := shared.NewScope(shared.ScopeKind(scope.Kind), tenantID, workspaceID, projectID)
	return out, err == nil
}

// ResolveOptionLabels implements trace.OptionLabelResolver. Every path is
// batch-oriented: one scope authorization and one ID-filtered query per kind,
// never one lookup per candidate.
func (r *optionLabelResolver) ResolveOptionLabels(ctx context.Context, identity collabv1.Identity, scope collabv1.Scope, kind string, ids []string) (map[string]trace.OptionLabel, error) {
	out := map[string]trace.OptionLabel{}
	if r == nil || len(ids) == 0 {
		return out, nil
	}
	prefix, entityKind, hasKind := strings.Cut(kind, ":")
	if !hasKind {
		return out, nil
	}
	normalized := make([]string, 0, len(ids))
	originals := map[string][]string{}
	for _, raw := range ids {
		trimmed := strings.TrimSpace(raw)
		if !collabv1.ValidUUID(trimmed) {
			continue
		}
		low := strings.ToLower(trimmed)
		if _, seen := originals[low]; !seen {
			normalized = append(normalized, low)
		}
		originals[low] = append(originals[low], raw)
	}
	if len(normalized) == 0 {
		return out, nil
	}
	auth := newOptionScopeAuthorizer(ctx, r.authorizer, identity)
	resolved := map[string]trace.OptionLabel{}
	switch prefix {
	case "actor":
		switch entityKind {
		case "user":
			r.resolveUsers(ctx, identity, scope, normalized, resolved)
		case "agent":
			r.resolveAgents(ctx, identity, scope, normalized, resolved)
		}
	case "entity", "context_ref":
		switch entityKind {
		case "requirement":
			r.resolveRequirements(ctx, auth, scope, normalized, resolved)
		case "epic":
			r.resolveEpics(ctx, auth, scope, normalized, resolved)
		case "solution":
			r.resolveSolutions(ctx, auth, scope, normalized, resolved)
		case "story":
			r.resolveStories(ctx, auth, scope, normalized, resolved)
		case "iteration":
			r.resolveIterations(ctx, auth, scope, normalized, resolved)
		case "release":
			r.resolveReleases(ctx, auth, scope, normalized, resolved)
		case "baseline":
			r.resolveBaselines(ctx, auth, scope, normalized, resolved)
		case "acceptance":
			r.resolveAcceptances(ctx, auth, scope, normalized, resolved)
		case "handover":
			r.resolveHandovers(ctx, auth, scope, normalized, resolved)
		case "change":
			r.resolveChanges(ctx, auth, scope, normalized, resolved)
		case "issue":
			r.resolveIssues(ctx, scope, normalized, resolved)
		}
	}
	for low, label := range resolved {
		for _, raw := range originals[low] {
			out[raw] = label
		}
	}
	return out, nil
}

func joinHint(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return strings.Join(out, " · ")
}

func (r *optionLabelResolver) resolveRequirements(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.requirements == nil || !auth.canRead(collabv1.PermRequirementRead, scope) {
		return
	}
	records, err := r.requirements.List(ctx, scope.TenantID, scope, collabv1.RequirementFilter{IDs: ids, IncludeArchived: true})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermRequirementRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Title)
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("requirement", rec.State)}
	}
}

func (r *optionLabelResolver) resolveEpics(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.epics == nil || !auth.canRead(collabv1.PermEpicRead, scope) {
		return
	}
	records, err := r.epics.List(ctx, scope.TenantID, scope, collabv1.EpicFilter{IDs: ids, IncludeArchive: true})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermEpicRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Title)
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("epic", rec.Code)}
	}
}

func (r *optionLabelResolver) resolveSolutions(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.solutions == nil || !auth.canRead(collabv1.PermSolutionRead, scope) {
		return
	}
	records, err := r.solutions.List(ctx, scope.TenantID, scope, collabv1.SolutionFilter{IDs: ids, IncludeArchive: true})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermSolutionRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.No)
		if strings.TrimSpace(rec.Tag) != "" {
			label = joinHint(rec.No, rec.Tag)
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("solution", rec.Type)}
	}
}

func (r *optionLabelResolver) resolveStories(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.stories == nil || !auth.canRead(collabv1.PermStoryRead, scope) {
		return
	}
	records, err := r.stories.List(ctx, scope.TenantID, scope, collabv1.StoryFilter{IDs: ids, IncludeArchive: true})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermStoryRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Title)
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("story", rec.State)}
	}
}

func (r *optionLabelResolver) resolveIterations(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.planning == nil || !auth.canRead(collabv1.PermIterationRead, scope) {
		return
	}
	sharedScope, ok := sharedScopeFor(scope)
	if !ok {
		return
	}
	tenantID, err := uuid.Parse(scope.TenantID)
	if err != nil {
		return
	}
	records, listErr := r.planning.ListIterations(ctx, collabv1.IterationFilter{TenantID: tenantID, Scope: sharedScope, IDs: ids, IncludeArchived: true})
	if listErr != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermIterationRead, scope, planningScope(rec.RecordMeta)) {
			continue
		}
		label := strings.TrimSpace(rec.Name)
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID.String())] = trace.OptionLabel{Label: label, Hint: joinHint("iteration", rec.State)}
	}
}

func (r *optionLabelResolver) resolveReleases(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.planning == nil || !auth.canRead(collabv1.PermReleaseRead, scope) {
		return
	}
	sharedScope, ok := sharedScopeFor(scope)
	if !ok {
		return
	}
	tenantID, err := uuid.Parse(scope.TenantID)
	if err != nil {
		return
	}
	records, listErr := r.planning.ListReleases(ctx, collabv1.ReleaseFilter{TenantID: tenantID, Scope: sharedScope, IDs: ids, IncludeArchived: true})
	if listErr != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermReleaseRead, scope, planningScope(rec.RecordMeta)) {
			continue
		}
		label := strings.TrimSpace(rec.Name)
		if label == "" {
			label = strings.TrimSpace(rec.Number)
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID.String())] = trace.OptionLabel{Label: label, Hint: joinHint("release", rec.Number)}
	}
}

func (r *optionLabelResolver) resolveBaselines(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.baselines == nil || !auth.canRead(collabv1.PermBaselineRead, scope) {
		return
	}
	records, err := r.baselines.List(ctx, scope.TenantID, scope, collabv1.BaselineFilter{IDs: ids})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermBaselineRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Title)
		if label == "" {
			label = strings.TrimSpace(rec.Target)
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: fmt.Sprintf("baseline #%d", rec.No)}
	}
}

func (r *optionLabelResolver) resolveAcceptances(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.acceptances == nil || !auth.canRead(collabv1.PermAcceptanceRead, scope) {
		return
	}
	records, err := r.acceptances.List(ctx, scope.TenantID, scope, collabv1.AcceptanceFilter{IDs: ids})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermAcceptanceRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Name)
		if label == "" {
			label = strings.TrimSpace(rec.Key)
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("acceptance", rec.Status)}
	}
}

func (r *optionLabelResolver) resolveHandovers(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.handovers == nil || !auth.canRead(collabv1.PermHandoverRead, scope) {
		return
	}
	records, err := r.handovers.List(ctx, scope.TenantID, scope, collabv1.HandoverFilter{IDs: ids})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermHandoverRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Comment)
		if label == "" && rec.FromState != "" && rec.ToState != "" {
			label = rec.FromState + " -> " + rec.ToState
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("handover", rec.Status)}
	}
}

func (r *optionLabelResolver) resolveChanges(ctx context.Context, auth *optionScopeAuthorizer, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.changes == nil || !auth.canRead(collabv1.PermChangeRead, scope) {
		return
	}
	records, err := r.changes.List(ctx, scope.TenantID, scope, collabv1.ChangeFilter{IDs: ids, IncludeArchived: true})
	if err != nil {
		return
	}
	for _, rec := range records {
		if !auth.recordAllowed(collabv1.PermChangeRead, scope, rec.Scope) {
			continue
		}
		label := strings.TrimSpace(rec.Reason)
		if label == "" {
			label = strings.TrimSpace(rec.Kind)
		}
		if label == "" {
			continue
		}
		out[strings.ToLower(rec.ID)] = trace.OptionLabel{Label: label, Hint: joinHint("change", rec.Kind, rec.State)}
	}
}

type optionDirectoryAccess struct {
	tenantID        string
	workspaceID     string
	scopeKind       collabv1.ScopeKind
	role            string
	tenantAdmin     bool
	workspaceMember bool
}

// directoryAccess mirrors the original directory endpoints: workspace/project
// scopes require the caller to be a current workspace member, while tenant
// scope requires active tenant membership and is read-only over the tenant
// directory. A caller who cannot read the directory gets no directory labels.
func (r *optionLabelResolver) directoryAccess(ctx context.Context, identity collabv1.Identity, scope collabv1.Scope) (optionDirectoryAccess, bool) {
	viewer := strings.TrimSpace(identity.EffectiveUserID)
	if viewer == "" {
		viewer = strings.TrimSpace(identity.UserID)
	}
	if r.db == nil || !collabv1.ValidUUID(viewer) || !collabv1.ValidUUID(scope.TenantID) {
		return optionDirectoryAccess{}, false
	}
	switch scope.Kind {
	case collabv1.ScopeKindTenant:
		var role string
		err := r.db.QueryRow(ctx, `
			SELECT tm.role
			FROM tenant_membership tm
			JOIN tenant t ON t.id = tm.tenant_id
			WHERE tm.tenant_id = $1::uuid
			  AND tm.user_id = $2::uuid
			  AND tm.status = 'active'
			  AND t.status = 'active'`, scope.TenantID, viewer).Scan(&role)
		if err != nil || (role != "admin" && role != "member") {
			return optionDirectoryAccess{}, false
		}
		return optionDirectoryAccess{
			tenantID:    scope.TenantID,
			scopeKind:   scope.Kind,
			role:        role,
			tenantAdmin: role == "admin",
		}, true
	case collabv1.ScopeKindWorkspace, collabv1.ScopeKindProject:
		if !collabv1.ValidUUID(scope.WorkspaceID) {
			return optionDirectoryAccess{}, false
		}
		if scope.Kind == collabv1.ScopeKindProject && !collabv1.ValidUUID(scope.ProjectID) {
			return optionDirectoryAccess{}, false
		}
		var role string
		err := r.db.QueryRow(ctx, `
			SELECT m.role
			FROM member m
			JOIN workspace w ON w.id = m.workspace_id
			WHERE m.workspace_id = $1::uuid
			  AND m.user_id = $2::uuid
			  AND w.tenant_id = $3::uuid`, scope.WorkspaceID, viewer, scope.TenantID).Scan(&role)
		if err != nil || strings.TrimSpace(role) == "" {
			return optionDirectoryAccess{}, false
		}
		return optionDirectoryAccess{
			tenantID:        scope.TenantID,
			workspaceID:     scope.WorkspaceID,
			scopeKind:       scope.Kind,
			role:            role,
			workspaceMember: true,
		}, true
	default:
		return optionDirectoryAccess{}, false
	}
}

func scanOptionDirectoryLabels(ctx context.Context, db dbExecutor, query string, args ...any) map[string]string {
	out := map[string]string{}
	if db == nil {
		return out
	}
	rows, err := db.Query(ctx, query, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if scanErr := rows.Scan(&id, &name); scanErr != nil {
			return map[string]string{}
		}
		name = strings.TrimSpace(name)
		if name == "" || !collabv1.ValidUUID(id) {
			continue
		}
		out[strings.ToLower(id)] = name
	}
	if rows.Err() != nil {
		return map[string]string{}
	}
	return out
}

// resolveUsers returns names only, never emails, and only for users who are
// still present in the directory scope the caller can read.
func (r *optionLabelResolver) resolveUsers(ctx context.Context, identity collabv1.Identity, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	access, ok := r.directoryAccess(ctx, identity, scope)
	if !ok {
		return
	}
	var labels map[string]string
	if access.scopeKind == collabv1.ScopeKindTenant {
		labels = scanOptionDirectoryLabels(ctx, r.db, `
			SELECT u.id::text, COALESCE(u.name, '')
			FROM "user" u
			JOIN tenant_membership tm ON tm.user_id = u.id
			WHERE tm.tenant_id = $1::uuid
			  AND tm.status = 'active'
			  AND tm.role IN ('admin', 'member')
			  AND u.id = ANY($2::uuid[])
			  AND btrim(COALESCE(u.name, '')) <> ''`, access.tenantID, ids)
	} else {
		labels = scanOptionDirectoryLabels(ctx, r.db, `
			SELECT u.id::text, COALESCE(u.name, '')
			FROM "user" u
			JOIN member m ON m.user_id = u.id
			JOIN workspace w ON w.id = m.workspace_id
			WHERE m.workspace_id = $1::uuid
			  AND w.tenant_id = $2::uuid
			  AND u.id = ANY($3::uuid[])
			  AND btrim(COALESCE(u.name, '')) <> ''`, access.workspaceID, access.tenantID, ids)
	}
	for id, name := range labels {
		out[id] = trace.OptionLabel{Label: name, Hint: "user"}
	}
}

// resolveAgents mirrors the agent directory visibility gate: workspace scope
// needs a current workspace member caller and a workspace-visible active
// agent; tenant scope directory reads are tenant-admin only.
func (r *optionLabelResolver) resolveAgents(ctx context.Context, identity collabv1.Identity, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	access, ok := r.directoryAccess(ctx, identity, scope)
	if !ok {
		return
	}
	var labels map[string]string
	if access.scopeKind == collabv1.ScopeKindTenant {
		if !access.tenantAdmin {
			return
		}
		labels = scanOptionDirectoryLabels(ctx, r.db, `
			SELECT a.id::text, COALESCE(a.name, '')
			FROM agent a
			JOIN workspace w ON w.id = a.workspace_id
			WHERE w.tenant_id = $1::uuid
			  AND a.id = ANY($2::uuid[])
			  AND a.archived_at IS NULL
			  AND btrim(COALESCE(a.name, '')) <> ''`, access.tenantID, ids)
	} else {
		if access.role == "guest" {
			return
		}
		labels = scanOptionDirectoryLabels(ctx, r.db, `
			SELECT a.id::text, COALESCE(a.name, '')
			FROM agent a
			JOIN workspace w ON w.id = a.workspace_id
			WHERE a.workspace_id = $1::uuid
			  AND w.tenant_id = $2::uuid
			  AND a.id = ANY($3::uuid[])
			  AND a.archived_at IS NULL
			  AND a.visibility = 'workspace'
			  AND btrim(COALESCE(a.name, '')) <> ''`, access.workspaceID, access.tenantID, ids)
	}
	for id, name := range labels {
		out[id] = trace.OptionLabel{Label: name, Hint: "agent"}
	}
}

func (r *optionLabelResolver) resolveIssues(ctx context.Context, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.db == nil || !collabv1.ValidUUID(scope.TenantID) || len(ids) == 0 {
		return
	}
	rows, err := r.db.Query(ctx, `
		SELECT i.id::text,
		       CASE WHEN w.issue_prefix <> '' THEN w.issue_prefix || '-' || i.number::text ELSE i.id::text END,
		       i.title
		FROM issue i
		JOIN workspace w ON w.id = i.workspace_id
		WHERE i.id = ANY($1::uuid[])
		  AND w.tenant_id = $2::uuid
		  AND (NULLIF($3::text, '')::uuid IS NULL OR i.workspace_id = NULLIF($3::text, '')::uuid)
		  AND (
		      i.project_id IS NULL
		      OR NOT EXISTS (SELECT 1 FROM project p WHERE p.id = i.project_id AND p.visibility = 'private')
		      OR (NULLIF($4::text, '')::uuid IS NOT NULL AND i.project_id = NULLIF($4::text, '')::uuid)
		  )`, ids, scope.TenantID, scope.WorkspaceID, scope.ProjectID)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id, identifier, title string
		if scanErr := rows.Scan(&id, &identifier, &title); scanErr != nil {
			return
		}
		title = strings.TrimSpace(title)
		if title == "" {
			continue
		}
		out[strings.ToLower(id)] = trace.OptionLabel{Label: title, Hint: joinHint("issue", identifier)}
	}
}
