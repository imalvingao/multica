package main

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collab/trace"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// fixtureOptionLabels resolves display labels for the trace option endpoints
// (/events/options, /audit/options, /context/options) from the isolated
// fixture database, applying the same record-scope read check as the product
// handler. Only the seeded label columns are covered here; the product
// handlers themselves serve the option endpoints, filtering and pagination.
type fixtureOptionLabels struct {
	pool  *pgxpool.Pool
	authz *collabv1.Authorizer
}

var fixtureUserNames = map[string]string{
	adminID:  "Ada Admin",
	leadID:   "Lea Lead",
	memberID: "Mo Member",
	guestID:  "Gus Guest",
}

type fixtureOptionQuery struct {
	perm     collabv1.Permission
	name     string
	query    string
	hideHint bool
}

var fixtureOptionQueries = map[string]fixtureOptionQuery{
	"requirement": {
		perm:  collabv1.PermRequirementRead,
		name:  "requirement",
		query: `SELECT id::text, title, state, scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.requirement WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"epic": {
		perm:  collabv1.PermEpicRead,
		name:  "epic",
		query: `SELECT id::text, title, COALESCE(code, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.epic WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"solution": {
		perm:  collabv1.PermSolutionRead,
		name:  "solution",
		query: `SELECT id::text, no, COALESCE(tag, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.solution WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"story": {
		perm:  collabv1.PermStoryRead,
		name:  "story",
		query: `SELECT id::text, title, state, scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.story WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"baseline": {
		perm:  collabv1.PermBaselineRead,
		name:  "baseline",
		query: `SELECT id::text, title, COALESCE(no::text, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.baseline WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"change": {
		perm:  collabv1.PermChangeRead,
		name:  "change",
		query: `SELECT id::text, reason, COALESCE(kind, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.change_req WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"acceptance": {
		perm:  collabv1.PermAcceptanceRead,
		name:  "acceptance",
		query: `SELECT id::text, COALESCE(name, ''), COALESCE(key, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.acceptance WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"handover": {
		perm:  collabv1.PermHandoverRead,
		name:  "handover",
		query: `SELECT id::text, COALESCE(comment, ''), COALESCE(from_state, '') || '→' || COALESCE(to_state, ''), scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.handover WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"iteration": {
		perm:  collabv1.PermIterationRead,
		name:  "iteration",
		query: `SELECT id::text, name, state, scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.iteration WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
	"release": {
		perm:  collabv1.PermReleaseRead,
		name:  "release",
		query: `SELECT id::text, COALESCE(NULLIF(name, ''), number), number, scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, '') FROM collab.release WHERE id = ANY($1::uuid[]) AND tenant_id = $2::uuid`,
	},
}

func (r *fixtureOptionLabels) ResolveOptionLabels(
	ctx context.Context,
	id collabv1.Identity,
	scope collabv1.Scope,
	kind string,
	ids []string,
) (map[string]trace.OptionLabel, error) {
	out := map[string]trace.OptionLabel{}
	if r == nil || r.pool == nil || len(ids) == 0 {
		return out, nil
	}
	prefix, entityKind, hasKind := strings.Cut(kind, ":")
	if !hasKind {
		return out, nil
	}
	normalized := make([]string, 0, len(ids))
	originals := map[string][]string{}
	for _, raw := range ids {
		low := strings.ToLower(strings.TrimSpace(raw))
		if !collabv1.ValidUUID(low) {
			continue
		}
		if _, seen := originals[low]; !seen {
			normalized = append(normalized, low)
		}
		originals[low] = append(originals[low], raw)
	}
	if len(normalized) == 0 {
		return out, nil
	}
	resolved := map[string]trace.OptionLabel{}
	if prefix == "actor" && entityKind == "user" {
		for _, low := range normalized {
			if name, ok := fixtureUserNames[low]; ok {
				resolved[low] = trace.OptionLabel{Label: name, Hint: "user"}
			}
		}
	}
	if prefix == "entity" || prefix == "context_ref" {
		spec, ok := fixtureOptionQueries[entityKind]
		if ok {
			rows, err := r.pool.Query(ctx, spec.query, normalized, scope.TenantID)
			if err == nil {
				for rows.Next() {
					var rowID, primary, secondary, scopeKind, tenant, workspace, project string
					if scanErr := rows.Scan(&rowID, &primary, &secondary, &scopeKind, &tenant, &workspace, &project); scanErr != nil {
						break
					}
					recScope := collabv1.Scope{
						Kind:        collabv1.ScopeKind(scopeKind),
						TenantID:    tenant,
						WorkspaceID: workspace,
						ProjectID:   project,
					}
					if !collabv1.ScopeCovers(scope, recScope) {
						continue
					}
					allowed, authErr := r.authz.CanAccessScope(ctx, id, spec.perm, recScope)
					if authErr != nil || !allowed {
						continue
					}
					label := strings.TrimSpace(primary)
					hint := strings.TrimSpace(secondary)
					if label == "" {
						label = hint
						hint = ""
					}
					if label == "" {
						continue
					}
					if hint != "" {
						hint = spec.name + " · " + hint
					} else {
						hint = spec.name
					}
					resolved[strings.ToLower(rowID)] = trace.OptionLabel{Label: label, Hint: hint}
				}
				rows.Close()
			}
		}
	}
	for low, label := range resolved {
		for _, raw := range originals[low] {
			out[raw] = label
		}
	}
	return out, nil
}
