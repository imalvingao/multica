package main

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/collabv1"
)

// fixtureReleaseContent resolves release content references owned by domains
// outside the planning slice (story, baseline and change requests) from the
// isolated fixture database. Production wires the owning-domain readers; the
// harness implements the same contract with plain fixture queries.
type fixtureReleaseContent struct {
	pool *pgxpool.Pool
}

type contentRowScanner interface {
	Scan(dest ...any) error
}

func scanReleaseContentRow(kind string, id uuid.UUID, row contentRowScanner) (collabv1.ReleaseContentInfo, *collabv1.Error) {
	var scopeKind, tenantID, workspaceID, projectID, state string
	var rev int64
	if err := row.Scan(&scopeKind, &tenantID, &workspaceID, &projectID, &state, &rev); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return collabv1.ReleaseContentInfo{}, collabv1.ErrNotFound()
		}
		return collabv1.ReleaseContentInfo{}, collabv1.ErrInternal()
	}
	perm := collabv1.PermStoryRead
	switch kind {
	case "baseline":
		perm = collabv1.PermBaselineRead
	case "change":
		perm = collabv1.PermChangeRead
	}
	return collabv1.ReleaseContentInfo{
		Kind:           kind,
		ID:             id,
		Scope:          collabv1.Scope{Kind: collabv1.ScopeKind(scopeKind), TenantID: tenantID, WorkspaceID: workspaceID, ProjectID: projectID},
		State:          state,
		Rev:            rev,
		ReadPermission: perm,
	}, nil
}

func releaseContentQuery(kind string) (string, bool) {
	switch kind {
	case "story":
		return `SELECT scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), state, rev FROM collab.story WHERE id = $1::uuid`, true
	case "baseline":
		return `SELECT scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), state, rev FROM collab.baseline WHERE id = $1::uuid`, true
	case "change":
		return `SELECT scope_kind, tenant_id::text, COALESCE(workspace_id::text, ''), COALESCE(project_id::text, ''), state, rev FROM collab.change_req WHERE id = $1::uuid`, true
	default:
		return "", false
	}
}

func (r *fixtureReleaseContent) LoadReleaseContent(ctx context.Context, kind string, id uuid.UUID) (collabv1.ReleaseContentInfo, *collabv1.Error) {
	sql, ok := releaseContentQuery(kind)
	if !ok {
		return collabv1.ReleaseContentInfo{}, collabv1.ErrNotFound()
	}
	if r == nil || r.pool == nil {
		return collabv1.ReleaseContentInfo{}, collabv1.ErrInternal()
	}
	return scanReleaseContentRow(kind, id, r.pool.QueryRow(ctx, sql, id.String()))
}

func (r *fixtureReleaseContent) LoadReleaseContentTx(ctx context.Context, q collabv1.RequirementQueryer, kind string, id uuid.UUID) (collabv1.ReleaseContentInfo, *collabv1.Error) {
	sql, ok := releaseContentQuery(kind)
	if !ok {
		return collabv1.ReleaseContentInfo{}, collabv1.ErrNotFound()
	}
	if q == nil {
		return r.LoadReleaseContent(ctx, kind, id)
	}
	return scanReleaseContentRow(kind, id, q.QueryRow(ctx, sql, id.String()))
}
