package collabv1

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// PGSplitAgentDirectory lists platform Agent rows for the split candidate
// picker from the existing agent and squad_member tables. It applies only the
// structural workspace/tenant query here; visibility, lifecycle, restricted
// task capability and group bans are enforced by FilterSplitAgents.
type PGSplitAgentDirectory struct {
	db PGExecutor
}

func NewPGSplitAgentDirectory(db PGExecutor) *PGSplitAgentDirectory {
	return &PGSplitAgentDirectory{db: bindTxDB(db)}
}

func (d *PGSplitAgentDirectory) ListSplitAgents(ctx context.Context, tenantID, workspaceID string) ([]SplitAgentCandidate, *Error) {
	if d == nil || d.db == nil || !ValidUUID(tenantID) || !ValidUUID(workspaceID) {
		return []SplitAgentCandidate{}, nil
	}
	rows, err := d.db.Query(ctx, `
		SELECT a.id::text, a.name, COALESCE(a.tenant_id::text, w.tenant_id::text), a.workspace_id::text,
		       COALESCE(a.scope_type, ''), COALESCE(a.scope_id::text, ''),
		       COALESCE(a.lifecycle_status, 'active'), a.archived_at IS NOT NULL,
		       COALESCE(a.visibility, 'workspace'),
		       COALESCE(a.owner_id::text, ''), COALESCE(a.manager_user_id::text, ''),
		       COALESCE(array_agg(sm.squad_id::text) FILTER (WHERE sm.squad_id IS NOT NULL), '{}'::text[])
		FROM agent a
		JOIN workspace w ON w.id = a.workspace_id
		LEFT JOIN squad_member sm ON sm.member_type = 'agent' AND sm.member_id = a.id
		WHERE w.tenant_id = $2::uuid
		  AND a.tenant_id = $2::uuid
		  AND a.archived_at IS NULL
		  AND (a.workspace_id = $1::uuid OR (a.scope_type = 'tenant' AND a.tenant_id = $2::uuid))
		GROUP BY a.id, a.name, a.tenant_id, w.tenant_id, a.workspace_id, a.scope_type, a.scope_id,
		         a.lifecycle_status, a.archived_at, a.visibility, a.owner_id, a.manager_user_id
		ORDER BY a.name ASC, a.id ASC
	`, workspaceID, tenantID)
	if err != nil {
		return nil, ErrInternal()
	}
	defer rows.Close()
	out := make([]SplitAgentCandidate, 0)
	for rows.Next() {
		var candidate SplitAgentCandidate
		var groups []string
		if scanErr := rows.Scan(
			&candidate.ID, &candidate.Name, &candidate.TenantID, &candidate.WorkspaceID,
			&candidate.ScopeType, &candidate.ScopeID, &candidate.LifecycleStatus, &candidate.Archived,
			&candidate.Visibility, &candidate.OwnerID, &candidate.ManagerUserID, &groups,
		); scanErr != nil {
			return nil, ErrInternal()
		}
		candidate.GroupIDs = groups
		// Restricted-task capability is supplied by the runner port; the raw
		// platform row alone never claims the capability.
		candidate.RestrictedCapable = false
		out = append(out, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, ErrInternal()
	}
	return out, nil
}

// PGSplitIssueTitleResolver resolves issue titles for the options existing
// list, tenant-scoped so cross-tenant issue ids look missing.
type PGSplitIssueTitleResolver struct {
	db PGExecutor
}

func NewPGSplitIssueTitleResolver(db PGExecutor) *PGSplitIssueTitleResolver {
	return &PGSplitIssueTitleResolver{db: bindTxDB(db)}
}

func (r *PGSplitIssueTitleResolver) IssueTitle(ctx context.Context, tenantID, issueID string) (string, *Error) {
	if r == nil || r.db == nil || !ValidUUID(tenantID) || !ValidUUID(issueID) {
		return "", ErrNotFound()
	}
	var title string
	err := r.db.QueryRow(ctx, `
		SELECT i.title
		FROM issue i
		JOIN workspace w ON w.id = i.workspace_id
		WHERE i.id = $1::uuid AND w.tenant_id = $2::uuid
	`, issueID, tenantID).Scan(&title)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotFound()
		}
		return "", ErrInternal()
	}
	return title, nil
}

var (
	_ SplitAgentDirectory = (*PGSplitAgentDirectory)(nil)
	_ SplitTitleResolver  = (*PGSplitIssueTitleResolver)(nil)
)
