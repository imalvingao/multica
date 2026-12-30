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
// requested scope; everything else falls back to event/audit metadata in the
// trace handlers.
type optionLabelResolver struct {
	db           dbExecutor
	authorizer   *collabv1.Authorizer
	requirements collabv1.RequirementStore
	epics        collabv1.EpicStore
	solutions    collabv1.SolutionStore
	stories      collabv1.StoryStore
	baselines    collabv1.BaselineStore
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
	acceptances  collabv1.AcceptanceStore
	handovers    collabv1.HandoverStore
	planning     collabv1.PlanningStore
}

func (r *optionLabelResolver) readable(ctx context.Context, identity collabv1.Identity, perm collabv1.Permission, recScope collabv1.Scope) bool {
	if r.authorizer == nil {
		return false
	}
	allowed, err := r.authorizer.CanAccessScope(ctx, identity, perm, recScope)
	return err == nil && allowed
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

// ResolveOptionLabels implements trace.OptionLabelResolver.
func (r *optionLabelResolver) ResolveOptionLabels(ctx context.Context, identity collabv1.Identity, scope collabv1.Scope, kind string, ids []string) (map[string]trace.OptionLabel, error) {
	out := map[string]trace.OptionLabel{}
	if r == nil || len(ids) == 0 {
		return out, nil
	}
	prefix, entityKind, hasKind := strings.Cut(kind, ":")
	if !hasKind {
		return out, nil
	}
	if prefix == "actor" {
		switch entityKind {
		case "user":
			r.resolveUsers(ctx, scope, ids, out)
		case "agent":
			r.resolveAgents(ctx, scope, ids, out)
		}
		return out, nil
	}
	if prefix != "entity" && prefix != "context_ref" {
		return out, nil
	}
	for _, rawID := range ids {
		if !collabv1.ValidUUID(rawID) {
			continue
		}
		switch entityKind {
		case "requirement":
			if r.requirements == nil {
				continue
			}
			rec, err := r.requirements.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermRequirementRead, rec.Scope) {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: rec.Title, Hint: "requirement " + rec.State}
		case "epic":
			if r.epics == nil {
				continue
			}
			rec, err := r.epics.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermEpicRead, rec.Scope) {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: rec.Title, Hint: joinHint("epic", rec.Code)}
		case "solution":
			if r.solutions == nil {
				continue
			}
			rec, err := r.solutions.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermSolutionRead, rec.Scope) {
				continue
			}
			label := strings.TrimSpace(rec.No)
			if strings.TrimSpace(rec.Tag) != "" {
				label = joinHint(rec.No, rec.Tag)
			}
			if label == "" {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: label, Hint: joinHint("solution", rec.Type)}
		case "story":
			if r.stories == nil {
				continue
			}
			rec, err := r.stories.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermStoryRead, rec.Scope) {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: rec.Title, Hint: joinHint("story", rec.State)}
		case "iteration":
			if r.planning == nil {
				continue
			}
			parsed, parseErr := uuid.Parse(rawID)
			if parseErr != nil {
				continue
			}
			rec, err := r.planning.GetIteration(ctx, parsed)
			if err != nil || !r.readable(ctx, identity, collabv1.PermIterationRead, planningScope(rec.RecordMeta)) {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: rec.Name, Hint: joinHint("iteration", rec.State)}
		case "release":
			if r.planning == nil {
				continue
			}
			parsed, parseErr := uuid.Parse(rawID)
			if parseErr != nil {
				continue
			}
			rec, err := r.planning.GetRelease(ctx, parsed)
			if err != nil || !r.readable(ctx, identity, collabv1.PermReleaseRead, planningScope(rec.RecordMeta)) {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: rec.Name, Hint: joinHint("release", rec.Number)}
		case "baseline":
			if r.baselines == nil {
				continue
			}
			rec, err := r.baselines.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermBaselineRead, rec.Scope) {
				continue
			}
			label := rec.Title
			if strings.TrimSpace(label) == "" {
				label = rec.Target
			}
			if strings.TrimSpace(label) == "" {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: label, Hint: fmt.Sprintf("baseline #%d", rec.No)}
		case "acceptance":
			if r.acceptances == nil {
				continue
			}
			rec, err := r.acceptances.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermAcceptanceRead, rec.Scope) {
				continue
			}
			label := rec.Name
			if strings.TrimSpace(label) == "" {
				label = rec.Key
			}
			if strings.TrimSpace(label) == "" {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: label, Hint: joinHint("acceptance", rec.Status)}
		case "handover":
			if r.handovers == nil {
				continue
			}
			rec, err := r.handovers.GetByID(ctx, rawID)
			if err != nil || !r.readable(ctx, identity, collabv1.PermHandoverRead, rec.Scope) {
				continue
			}
			label := strings.TrimSpace(rec.Comment)
			if label == "" && rec.FromState != "" && rec.ToState != "" {
				label = rec.FromState + " -> " + rec.ToState
			}
			if label == "" {
				continue
			}
			out[rawID] = trace.OptionLabel{Label: label, Hint: joinHint("handover", rec.Status)}
		case "issue":
			r.resolveIssues(ctx, scope, rawID, out)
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

func (r *optionLabelResolver) resolveUsers(ctx context.Context, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.db == nil {
		return
	}
	for _, rawID := range ids {
		if !collabv1.ValidUUID(rawID) || !collabv1.ValidUUID(scope.TenantID) {
			continue
		}
		var label string
		err := r.db.QueryRow(ctx, `
			SELECT COALESCE(NULLIF(u.name, ''), u.email)
			FROM "user" u
			WHERE u.id = $1::uuid
			  AND (EXISTS (
			          SELECT 1 FROM tenant_membership tm
			           WHERE tm.tenant_id = $2::uuid AND tm.user_id = u.id AND tm.status = 'active'
			       )
			       OR EXISTS (
			          SELECT 1 FROM member m
			          JOIN workspace w ON w.id = m.workspace_id
			          WHERE m.user_id = u.id
			            AND w.tenant_id = $2::uuid
			            AND (NULLIF($3::text, '')::uuid IS NULL OR m.workspace_id = NULLIF($3::text, '')::uuid)
			       ))`, rawID, scope.TenantID, scope.WorkspaceID).Scan(&label)
		if err != nil || strings.TrimSpace(label) == "" {
			continue
		}
		out[rawID] = trace.OptionLabel{Label: label, Hint: "user"}
	}
}

func (r *optionLabelResolver) resolveAgents(ctx context.Context, scope collabv1.Scope, ids []string, out map[string]trace.OptionLabel) {
	if r.db == nil {
		return
	}
	for _, rawID := range ids {
		if !collabv1.ValidUUID(rawID) || !collabv1.ValidUUID(scope.TenantID) {
			continue
		}
		var label string
		err := r.db.QueryRow(ctx, `
			SELECT a.name
			FROM agent a
			JOIN workspace w ON w.id = a.workspace_id
			WHERE a.id = $1::uuid
			  AND w.tenant_id = $2::uuid
			  AND a.visibility = 'workspace'
			  AND (NULLIF($3::text, '')::uuid IS NULL OR a.workspace_id = NULLIF($3::text, '')::uuid)`,
			rawID, scope.TenantID, scope.WorkspaceID).Scan(&label)
		if err != nil || strings.TrimSpace(label) == "" {
			continue
		}
		out[rawID] = trace.OptionLabel{Label: label, Hint: "agent"}
	}
}

func (r *optionLabelResolver) resolveIssues(ctx context.Context, scope collabv1.Scope, rawID string, out map[string]trace.OptionLabel) {
	if r.db == nil || !collabv1.ValidUUID(rawID) || !collabv1.ValidUUID(scope.TenantID) {
		return
	}
	var identifier, title string
	err := r.db.QueryRow(ctx, `
		SELECT CASE WHEN w.issue_prefix <> '' THEN w.issue_prefix || '-' || i.number::text ELSE i.id::text END,
		       i.title
		FROM issue i
		JOIN workspace w ON w.id = i.workspace_id
		WHERE i.id = $1::uuid
		  AND w.tenant_id = $2::uuid
		  AND (NULLIF($3::text, '')::uuid IS NULL OR i.workspace_id = NULLIF($3::text, '')::uuid)
		  AND (
		      i.project_id IS NULL
		      OR NOT EXISTS (SELECT 1 FROM project p WHERE p.id = i.project_id AND p.visibility = 'private')
		      OR (NULLIF($4::text, '')::uuid IS NOT NULL AND i.project_id = NULLIF($4::text, '')::uuid)
		  )`, rawID, scope.TenantID, scope.WorkspaceID, scope.ProjectID).Scan(&identifier, &title)
	if err != nil || strings.TrimSpace(title) == "" {
		return
	}
	out[rawID] = trace.OptionLabel{Label: title, Hint: joinHint("issue", identifier)}
}
