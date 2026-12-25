package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// resolveAgentCreateScope validates and normalizes the requested ownership
// scope for POST /api/agents. The default (no scope_type) stays workspace.
// Personal and tenant scope require an explicit X-Tenant-ID context so a
// personal agent can never exist without its enterprise binding.
func (h *Handler) resolveAgentCreateScope(ctx context.Context, r *http.Request, workspaceID, ownerID, memberRole, requestedType, requestedID string) (string, string, *authz.Error) {
	var wsTenantID string
	if err := h.DB.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id=$1::uuid`, workspaceID).Scan(&wsTenantID); err != nil {
		return "", "", authz.ErrValidation
	}
	tenantHeader := strings.TrimSpace(r.Header.Get("X-Tenant-ID"))
	if tenantHeader != "" {
		if _, err := util.ParseUUID(tenantHeader); err != nil {
			return "", "", authz.ErrValidation
		}
		if tenantHeader != wsTenantID {
			return "", "", authz.ErrCrossTenantScope
		}
	}
	scopeType := strings.ToLower(strings.TrimSpace(requestedType))
	if scopeType == "" {
		scopeType = authz.ScopeWorkspace
	}
	if !authz.ValidScopeType(scopeType) {
		return "", "", authz.ErrValidation
	}
	contextTenantID := wsTenantID
	if tenantHeader != "" {
		contextTenantID = tenantHeader
	}
	scopeID := strings.TrimSpace(requestedID)

	activeMember := func(tenantID string) (string, bool) {
		var role, status, tenantStatus string
		err := h.DB.QueryRow(ctx, `
			SELECT tm.role, tm.status, t.status
			FROM tenant_membership tm JOIN tenant t ON t.id=tm.tenant_id
			WHERE tm.tenant_id=$1::uuid AND tm.user_id=$2::uuid
		`, tenantID, ownerID).Scan(&role, &status, &tenantStatus)
		return role, err == nil && status == authz.MembershipActive && tenantStatus == authz.TenantActive
	}

	switch scopeType {
	case authz.ScopePersonal:
		if tenantHeader == "" {
			return "", "", authz.ErrValidation
		}
		if scopeID == "" {
			scopeID = ownerID
		}
		if _, err := util.ParseUUID(scopeID); err != nil || scopeID != ownerID {
			return "", "", authz.ErrValidation
		}
		role, active := activeMember(contextTenantID)
		if !active || role == authz.TenantRoleGuest {
			return "", "", authz.ErrForbidden
		}
		return scopeType, scopeID, nil

	case authz.ScopeTenant:
		if tenantHeader == "" {
			return "", "", authz.ErrValidation
		}
		if scopeID == "" {
			scopeID = contextTenantID
		}
		if _, err := util.ParseUUID(scopeID); err != nil {
			return "", "", authz.ErrValidation
		}
		if scopeID != contextTenantID {
			return "", "", authz.ErrCrossTenantScope
		}
		role, active := activeMember(contextTenantID)
		if !active || role == authz.TenantRoleGuest {
			return "", "", authz.ErrForbidden
		}
		return scopeType, scopeID, nil

	case authz.ScopeWorkspace:
		if scopeID == "" {
			scopeID = workspaceID
		}
		if _, err := util.ParseUUID(scopeID); err != nil {
			return "", "", authz.ErrValidation
		}
		var targetTenantID string
		if err := h.DB.QueryRow(ctx, `SELECT tenant_id::text FROM workspace WHERE id=$1::uuid`, scopeID).Scan(&targetTenantID); err != nil {
			return "", "", authz.ErrValidation
		}
		if targetTenantID != contextTenantID {
			return "", "", authz.ErrCrossTenantScope
		}
		role := memberRole
		if scopeID != workspaceID {
			if err := h.DB.QueryRow(ctx, `SELECT role FROM member WHERE workspace_id=$1::uuid AND user_id=$2::uuid`, scopeID, ownerID).Scan(&role); err != nil {
				if err == pgx.ErrNoRows {
					return "", "", authz.ErrForbidden
				}
				return "", "", authz.ErrValidation
			}
		}
		if !roleAllowed(role, "owner", "admin", "member") {
			return "", "", authz.ErrForbidden
		}
		return scopeType, scopeID, nil

	case authz.ScopeProject:
		if scopeID == "" {
			return "", "", authz.ErrValidation
		}
		projectID, err := util.ParseUUID(scopeID)
		if err != nil {
			return "", "", authz.ErrValidation
		}
		var projectWorkspaceID, projectTenantID string
		if err := h.DB.QueryRow(ctx, `
			SELECT p.workspace_id::text, w.tenant_id::text
			FROM project p JOIN workspace w ON w.id=p.workspace_id
			WHERE p.id=$1::uuid
		`, scopeID).Scan(&projectWorkspaceID, &projectTenantID); err != nil {
			return "", "", authz.ErrValidation
		}
		if projectTenantID != contextTenantID {
			return "", "", authz.ErrCrossTenantScope
		}
		wsUUID, err := util.ParseUUID(projectWorkspaceID)
		if err != nil {
			return "", "", authz.ErrValidation
		}
		ids, err := h.Queries.ListProjectMemberUserIDs(ctx, db.ListProjectMemberUserIDsParams{ProjectID: projectID, WorkspaceID: wsUUID})
		if err != nil {
			return "", "", authz.ErrValidation
		}
		ownerUUID, err := util.ParseUUID(ownerID)
		if err != nil {
			return "", "", authz.ErrForbidden
		}
		for _, id := range ids {
			if id.Valid && id.Bytes == ownerUUID.Bytes {
				return scopeType, scopeID, nil
			}
		}
		return "", "", authz.ErrForbidden
	}
	return "", "", authz.ErrValidation
}
