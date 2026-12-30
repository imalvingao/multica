package handler

import (
	"context"
	"errors"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/offboarding"
	"github.com/multica-ai/multica/server/internal/tenantgov"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
)

// ListTenants returns the tenants the caller belongs to as an active member.
// Restricted guests are excluded entirely.
func (h *Handler) ListTenants(w http.ResponseWriter, r *http.Request) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrForbidden)
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT t.id::text, t.name, t.status, tm.role,
		  COALESCE((SELECT array_agg(w.id::text ORDER BY w.name) FROM workspace w JOIN member m ON m.workspace_id=w.id AND m.user_id=$1::uuid WHERE w.tenant_id=t.id), '{}')
		FROM tenant_membership tm JOIN tenant t ON t.id=tm.tenant_id
		WHERE tm.user_id=$1::uuid AND tm.status='active'
		ORDER BY t.name
	`, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, status, role string
		var wsIDs []string
		if err := rows.Scan(&id, &name, &status, &role, &wsIDs); err != nil {
			writeSAASError(w, err)
			return
		}
		if wsIDs == nil {
			wsIDs = []string{}
		}
		items = append(items, map[string]any{
			"id": id, "name": name, "status": status, "role": role,
			"workspace_ids": wsIDs, "pending": status != authz.TenantActive,
		})
	}
	if err := rows.Err(); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GetTenant returns tenant basics, caller role and joined workspaces.
func (h *Handler) GetTenant(w http.ResponseWriter, r *http.Request) {
	actor, scope, tenant, ok := h.requireActiveTenantMember(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT w.id::text, w.name, w.slug, m.role
		FROM member m JOIN workspace w ON w.id=m.workspace_id
		WHERE w.tenant_id=$1::uuid AND m.user_id=$2::uuid
		ORDER BY w.name
	`, tenant.ID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	workspaces := []map[string]any{}
	for rows.Next() {
		var id, name, slug, role string
		if err := rows.Scan(&id, &name, &slug, &role); err != nil {
			writeSAASError(w, err)
			return
		}
		workspaces = append(workspaces, map[string]any{"id": id, "name": name, "slug": slug, "role": role, "join_state": "joined"})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": tenant.ID, "name": tenant.Name, "status": tenant.Status,
		"my_role": scope.Role, "workspaces": workspaces,
	})
}

// GetTenantDirectory lists active tenant members with directory-safe fields
// only (no email, no phone, no restricted guests).
func (h *Handler) GetTenantDirectory(w http.ResponseWriter, r *http.Request) {
	_, _, tenant, ok := h.requireActiveTenantMember(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT tm.user_id::text, u.name, COALESCE(u.avatar_url,''), COALESCE(tm.department,''), COALESCE(tm.title,''), tm.joined_at
		FROM tenant_membership tm JOIN "user" u ON u.id=tm.user_id
		WHERE tm.tenant_id=$1::uuid AND tm.status='active' AND tm.role IN ('admin','member')
		ORDER BY u.name
	`, tenant.ID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var uid, name, avatar, dept, title string
		var joined time.Time
		if err := rows.Scan(&uid, &name, &avatar, &dept, &title, &joined); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{
			"user_id": uid, "name": name, "avatar_url": avatar, "department": dept, "title": title,
			"joined_at": joined.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// PatchTenant renames the tenant (tenant admin only).
func (h *Handler) PatchTenant(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name *string `json:"name"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Name == nil || strings.TrimSpace(*req.Name) == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := h.DB.Exec(r.Context(), `UPDATE tenant SET name=$2, updated_at=now() WHERE id=$1::uuid`, tenant.ID, strings.TrimSpace(*req.Name)); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(r.Context(), h.DB, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryTenant, Action: "tenant.updated", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenant.ID})
	updated, _ := h.getTenantRow(r.Context(), tenant.ID)
	writeJSON(w, http.StatusOK, updated)
}

// ListTenantMembers returns the tenant admin member directory (masked emails).
func (h *Handler) ListTenantMembers(w http.ResponseWriter, r *http.Request) {
	_, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	includeRestricted := r.URL.Query().Get("include_restricted") == "true"
	rows, err := h.DB.Query(r.Context(), `
		SELECT tm.user_id::text, u.name, u.email, tm.role, tm.status, COALESCE(tm.department,''), COALESCE(tm.title,''), tm.joined_at
		FROM tenant_membership tm JOIN "user" u ON u.id=tm.user_id
		WHERE tm.tenant_id=$1::uuid AND tm.status IN ('active','restricted')
		ORDER BY tm.role, u.name
	`, tenant.ID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	restricted := []map[string]any{}
	for rows.Next() {
		var uid, name, email, role, status, dept, title string
		var joined time.Time
		if err := rows.Scan(&uid, &name, &email, &role, &status, &dept, &title, &joined); err != nil {
			writeSAASError(w, err)
			return
		}
		isRestricted := role == authz.TenantRoleGuest && status == authz.MembershipRestricted
		if isRestricted && !includeRestricted {
			continue
		}
		item := map[string]any{
			"user_id": uid, "name": name, "email": maskEmail(email), "role": role, "status": status,
			"department": dept, "title": title, "joined_at": joined.UTC().Format(time.RFC3339),
		}
		if isRestricted {
			restricted = append(restricted, item)
		} else {
			items = append(items, item)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "restricted_items": restricted})
}

// PatchTenantMember updates a member's role/department/title with last-admin
// protection and no role changes for restricted guests.
func (h *Handler) PatchTenantMember(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	targetID := chi.URLParam(r, "userId")
	var req struct {
		Role       *string `json:"role"`
		Department *string `json:"department"`
		Title      *string `json:"title"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Role != nil && *req.Role != authz.TenantRoleAdmin && *req.Role != authz.TenantRoleMember {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var role, status string
	if err := tx.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid FOR UPDATE`, tenant.ID, targetID).Scan(&role, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if authz.IsRestrictedGuest(role, status) {
		writeSAASError(w, authz.ErrGuestConfirm)
		return
	}
	if req.Role != nil && *req.Role != role {
		if role == authz.TenantRoleAdmin && tenant.Status == authz.TenantActive {
			var admins int
			_ = tx.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenant.ID).Scan(&admins)
			if admins <= 1 {
				writeSAASError(w, authz.ErrLastTenantAdmin)
				return
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET role=$3, updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, targetID, *req.Role); err != nil {
			writeSAASError(w, err)
			return
		}
		if err := bumpUserAuthzEpoch(ctx, tx, targetID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.member.role_changed", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: targetID, Metadata: map[string]any{"old": role, "new": *req.Role}})
	}
	if req.Department != nil || req.Title != nil {
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_membership SET
				department = CASE WHEN $3::text IS NULL THEN department ELSE $3 END,
				title = CASE WHEN $4::text IS NULL THEN title ELSE $4 END,
				updated_at = now()
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, tenant.ID, targetID, req.Department, req.Title); err != nil {
			writeSAASError(w, err)
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	member, err := h.getTenantMemberResponse(ctx, tenant.ID, targetID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

// getTenantMemberResponse loads one tenant membership row in the admin
// directory shape (masked email), used by member patch and admin transfer.
func (h *Handler) getTenantMemberResponse(ctx context.Context, tenantID, userID string) (map[string]any, error) {
	var uid, name, email, role, status, dept, title, invitedBy string
	var joined time.Time
	var leftAt *time.Time
	err := h.DB.QueryRow(ctx, `
		SELECT tm.user_id::text, u.name, u.email, tm.role, tm.status,
		       COALESCE(tm.department,''), COALESCE(tm.title,''), COALESCE(tm.invited_by::text,''),
		       tm.joined_at, tm.left_at
		FROM tenant_membership tm JOIN "user" u ON u.id=tm.user_id
		WHERE tm.tenant_id=$1::uuid AND tm.user_id=$2::uuid
	`, tenantID, userID).Scan(&uid, &name, &email, &role, &status, &dept, &title, &invitedBy, &joined, &leftAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, authz.ErrNotFound
		}
		return nil, err
	}
	return map[string]any{
		"user_id": uid, "name": name, "email": maskEmail(email), "role": role, "status": status,
		"department": dept, "title": title, "invited_by": invitedBy,
		"joined_at": joined.UTC().Format(time.RFC3339), "left_at": tsPtr(leftAt), "last_active_at": nil,
	}, nil
}

// RemoveTenantMember removes a member and triggers offboarding convergence.
func (h *Handler) RemoveTenantMember(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	targetID := chi.URLParam(r, "userId")
	if err := h.removeTenantMemberCore(w, r, actor, tenant, targetID); err != nil {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (h *Handler) removeTenantMemberCore(w http.ResponseWriter, r *http.Request, actor authz.Actor, tenant tenantRow, targetID string) error {
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return err
	}
	defer tx.Rollback(ctx)
	// Lock tenant row first (AGENTS.md lock order: tenant before member/task rows).
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenant.ID).Scan(&status); err != nil {
		writeSAASError(w, err)
		return err
	}
	var role, memStatus string
	if err := tx.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid FOR UPDATE`, tenant.ID, targetID).Scan(&role, &memStatus); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return err
		}
		writeSAASError(w, err)
		return err
	}
	admins := 2
	if role == authz.TenantRoleAdmin && memStatus == authz.MembershipActive && status == authz.TenantActive {
		admins = 0
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenant.ID).Scan(&admins)
	}
	if d := tenantgov.DecideMemberRemove(true, role, memStatus, status, admins); !d.Allow {
		err := tenantGovError(d.Decision)
		writeSAASError(w, err)
		return err
	} else if d.RestrictedGuestOnly {
		// Removing a restricted guest removes only the restricted relationship;
		// their workspace guest rows are handled by the workspace removal path.
		if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET status='removed', left_at=now(), updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, targetID); err != nil {
			writeSAASError(w, err)
			return err
		}
		if err := bumpUserAuthzEpoch(ctx, tx, targetID); err != nil {
			writeSAASError(w, err)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return err
		}
		return nil
	}
	stats, err := offboarding.RemoveTenantMember(ctx, tx, tenant.ID, targetID)
	if err != nil {
		writeSAASError(w, err)
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET status='removed', left_at=now(), updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, targetID); err != nil {
		writeSAASError(w, err)
		return err
	}
	if err := bumpUserAuthzEpoch(ctx, tx, targetID); err != nil {
		writeSAASError(w, err)
		return err
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.member.removed", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: targetID, Metadata: map[string]any{"old_role": role, "stats": stats}})
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryOffboarding, Action: "offboarding.completed", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: targetID, Metadata: map[string]any{"stopped_reason": "member_removed", "stats": stats}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return err
	}
	if h.Hub != nil {
		for _, wsID := range stats.WorkspaceIDs {
			h.Hub.DisconnectMember(wsID, targetID, "")
		}
	}
	return nil
}

// LeaveTenant lets a member leave the tenant with the same convergence.
func (h *Handler) LeaveTenant(w http.ResponseWriter, r *http.Request) {
	actor, scope, tenant, ok := h.requireActiveTenantMember(w, r)
	if !ok {
		return
	}
	admins := 2
	if scope.Role == authz.TenantRoleAdmin && tenant.Status == authz.TenantActive {
		admins = 0
		_ = h.DB.QueryRow(r.Context(), `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenant.ID).Scan(&admins)
	}
	if d := tenantgov.DecideMemberLeave(scope.Role, tenant.Status, admins); !d.Allow {
		writeSAASError(w, tenantGovError(d))
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenant.ID).Scan(&status); err != nil {
		writeSAASError(w, err)
		return
	}
	stats, err := offboarding.RemoveTenantMember(ctx, tx, tenant.ID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET status='left', left_at=now(), updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, actor.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	if err := bumpUserAuthzEpoch(ctx, tx, actor.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.member.left", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: actor.UserID, Metadata: map[string]any{"stats": stats}})
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryOffboarding, Action: "offboarding.completed", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: actor.UserID, Metadata: map[string]any{"stopped_reason": "member_left", "stats": stats}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	if h.Hub != nil {
		for _, wsID := range stats.WorkspaceIDs {
			h.Hub.DisconnectMember(wsID, actor.UserID, "")
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "stats": stats})
}

// TenantAdminTransfer hands admin status to an active member.
func (h *Handler) TenantAdminTransfer(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		UserID     string `json:"user_id"`
		DemoteSelf bool   `json:"demote_self"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.UserID == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if req.UserID == actor.UserID {
		// Idempotent: caller is already admin.
		member, err := h.getTenantMemberResponse(r.Context(), tenant.ID, actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, member)
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var role, status string
	if err := tx.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid FOR UPDATE`, tenant.ID, req.UserID).Scan(&role, &status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if status != authz.MembershipActive {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET role='admin', updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, req.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	if err := bumpUserAuthzEpoch(ctx, tx, req.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.DemoteSelf {
		if _, err := tx.Exec(ctx, `UPDATE tenant_membership SET role='member', updated_at=now() WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenant.ID, actor.UserID); err != nil {
			writeSAASError(w, err)
			return
		}
		if err := bumpUserAuthzEpoch(ctx, tx, actor.UserID); err != nil {
			writeSAASError(w, err)
			return
		}
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.admin.transferred", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "user", TargetID: req.UserID, Metadata: map[string]any{"old_role": role, "new_role": "admin", "demote_self": req.DemoteSelf}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	member, err := h.getTenantMemberResponse(ctx, tenant.ID, req.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, member)
}

// ListTenantInvitations lists pending tenant invitations for admins.
func (h *Handler) ListTenantInvitations(w http.ResponseWriter, r *http.Request) {
	_, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT id::text, invitee_email, role, status, expires_at, created_at
		FROM tenant_invitation WHERE tenant_id=$1::uuid AND status='pending'
		ORDER BY created_at DESC
	`, tenant.ID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, email, role, status string
		var expires, created time.Time
		if err := rows.Scan(&id, &email, &role, &status, &expires, &created); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "email": maskEmail(email), "role": role, "status": status, "expires_at": expires.UTC().Format(time.RFC3339), "created_at": created.UTC().Format(time.RFC3339)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// CreateTenantInvitation invites a user to the tenant with role admin|member.
func (h *Handler) CreateTenantInvitation(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" || (req.Role != authz.TenantRoleAdmin && req.Role != authz.TenantRoleMember) {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	var actorEmail string
	_ = h.DB.QueryRow(ctx, `SELECT lower(email) FROM "user" WHERE id=$1::uuid`, actor.UserID).Scan(&actorEmail)
	if actorEmail == email {
		_ = recordAudit(ctx, h.DB, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryAuth, Action: "authz.self_grant_denied", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant_invitation", Result: audit.ResultDenied, ReasonCode: "self_grant_forbidden"})
		writeSAASError(w, authz.ErrSelfGrantForbidden)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var invID string
	var expires time.Time
	err = tx.QueryRow(ctx, `
		INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
		VALUES ($1::uuid, $2::uuid, $3, $4, 'pending', now() + interval '7 days')
		RETURNING id::text, expires_at
	`, tenant.ID, actor.UserID, email, req.Role).Scan(&invID, &expires)
	if err != nil {
		if strings.Contains(err.Error(), "uq_tenant_invitation_pending_email") || strings.Contains(err.Error(), "duplicate key") {
			writeSAASError(w, authz.ErrConflict)
			return
		}
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.invitation.created", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant_invitation", TargetID: invID, Metadata: map[string]any{"role": req.Role, "email": maskEmail(email)}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"invitation": map[string]any{"id": invID, "email": maskEmail(email), "role": req.Role, "status": "pending", "expires_at": expires.UTC().Format(time.RFC3339)}})
}

// RevokeTenantInvitation revokes a pending tenant invitation.
func (h *Handler) RevokeTenantInvitation(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	invID := chi.URLParam(r, "invId")
	if _, err := h.DB.Exec(r.Context(), `UPDATE tenant_invitation SET status='revoked', updated_at=now() WHERE id=$1::uuid AND tenant_id=$2::uuid AND status='pending'`, invID, tenant.ID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(r.Context(), h.DB, r, audit.Event{TenantID: tenant.ID, Category: audit.CategoryMember, Action: "tenant.invitation.revoked", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant_invitation", TargetID: invID})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ListTenantWorkspaces returns tenant workspaces scoped by role (R5): tenant
// admins see governance metadata for all workspaces; plain members only the
// workspaces they joined; restricted guests are rejected earlier.
func (h *Handler) ListTenantWorkspaces(w http.ResponseWriter, r *http.Request) {
	actor, scope, tenant, ok := h.requireActiveTenantMember(w, r)
	if !ok {
		return
	}
	if scope.Role == authz.TenantRoleAdmin {
		rows, err := h.DB.Query(r.Context(), `
			SELECT w.id::text, w.name, w.slug, w.created_at,
			  (SELECT count(*) FROM member m WHERE m.workspace_id=w.id)::int,
			  COALESCE((SELECT m.role FROM member m WHERE m.workspace_id=w.id AND m.user_id=$2::uuid), ''),
			  EXISTS(SELECT 1 FROM workspace_join_request jr WHERE jr.workspace_id=w.id AND jr.user_id=$2::uuid AND jr.status='pending')
			FROM workspace w WHERE w.tenant_id=$1::uuid ORDER BY w.created_at DESC
		`, tenant.ID, actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, name, slug, role string
			var created time.Time
			var count int
			var pending bool
			if err := rows.Scan(&id, &name, &slug, &created, &count, &role, &pending); err != nil {
				writeSAASError(w, err)
				return
			}
			item := map[string]any{"id": id, "name": name, "slug": slug, "member_count": count, "created_at": created.UTC().Format(time.RFC3339), "role": nil, "join_state": nil}
			if role != "" {
				item["role"] = role
				item["join_state"] = "joined"
			} else if pending {
				item["join_state"] = "pending"
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			writeSAASError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT w.id::text, w.name, w.slug, m.role
		FROM workspace w JOIN member m ON m.workspace_id=w.id AND m.user_id=$2::uuid
		WHERE w.tenant_id=$1::uuid ORDER BY w.name
	`, tenant.ID, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, slug, role string
		if err := rows.Scan(&id, &name, &slug, &role); err != nil {
			writeSAASError(w, err)
			return
		}
		items = append(items, map[string]any{"id": id, "name": name, "slug": slug, "role": role, "join_state": "joined"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// CreateTenantWorkspace lets a tenant admin create a workspace; the creator
// becomes owner of the brand-new workspace (not a self-grant over existing data).
func (h *Handler) CreateTenantWorkspace(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	if strings.EqualFold(getenv("DISABLE_WORKSPACE_CREATION"), "true") {
		writeFeatureDisabled(w, "workspace_creation_disabled", "workspace creation is disabled")
		return
	}
	var req struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	slug := strings.ToLower(strings.TrimSpace(req.Slug))
	if slug == "" {
		slug = slugifyWorkspaceName(req.Name)
	}
	if slug == "" || !workspaceSlugPattern.MatchString(slug) {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	// Ensure slug uniqueness by suffixing.
	finalSlug := slug
	for i := 0; i < 10; i++ {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace WHERE slug=$1)`, finalSlug).Scan(&exists); err != nil {
			writeSAASError(w, err)
			return
		}
		if !exists {
			break
		}
		finalSlug = slug + "-" + randomID()[:6]
	}
	var wsID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, issue_prefix, tenant_id)
		VALUES ($1, $2, $3, $4::uuid) RETURNING id::text
	`, req.Name, finalSlug, defaultIssuePrefixFromSlug(finalSlug), tenant.ID).Scan(&wsID); err != nil {
		writeSAASError(w, err)
		return
	}
	if err := h.Queries.WithTx(tx).InsertWorkspaceMemberIfMissing(ctx, db.InsertWorkspaceMemberIfMissingParams{
		WorkspaceID: parseUUID(wsID), UserID: parseUUID(actor.UserID), Role: "owner",
	}); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenant.ID, WorkspaceID: wsID, Category: audit.CategoryWorkspace, Action: "workspace.created", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "workspace", TargetID: wsID, Metadata: map[string]any{"name": req.Name, "slug": finalSlug}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": wsID, "name": req.Name, "slug": finalSlug, "tenant_id": tenant.ID})
}

func slugifyWorkspaceName(name string) string {
	var sb strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			sb.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				sb.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(sb.String(), "-")
}

// ListTenantAuditEvents returns tenant audit history for tenant admins,
// excluding platform access logs.
func (h *Handler) ListTenantAuditEvents(w http.ResponseWriter, r *http.Request) {
	_, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	items, err := audit.List(r.Context(), h.pool(), audit.Filter{
		TenantID:          tenant.ID,
		Category:          r.URL.Query().Get("category"),
		Action:            r.URL.Query().Get("action"),
		ExcludeCategories: []string{audit.CategoryPlatformAccess, audit.CategoryPlatform},
	})
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": nil})
}

// ListTenantAgents returns the tenant governance view of agents across all
// scopes (tenant/workspace/project/personal), optionally filtered by
// scope_type. ?pending=transfer returns the tenant's pending transfer items
// instead (used by the tenant agents page todo list).
func (h *Handler) ListTenantAgents(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	if r.URL.Query().Get("pending") == "transfer" {
		items, err := h.queryAgentTransfers(r.Context(), tenant.ID, "", "", actor.UserID)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		pending := []map[string]any{}
		for _, it := range items {
			if it["status"] == "pending" {
				pending = append(pending, it)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": pending})
		return
	}
	scopeType := strings.TrimSpace(r.URL.Query().Get("scope_type"))
	if scopeType != "" && !authz.ValidScopeType(scopeType) {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	rows, err := h.DB.Query(r.Context(), `
		SELECT id::text, name, COALESCE(description,''), COALESCE(scope_type,'workspace'),
		       COALESCE(scope_id::text, workspace_id::text), COALESCE(lifecycle_status,'active'),
		       COALESCE(manager_user_id::text,''), COALESCE(created_by::text,''),
		       paused_at, COALESCE(pause_reason,''), COALESCE(legacy_invocation, true),
		       workspace_id::text, created_at
		FROM agent
		WHERE tenant_id=$1::uuid AND ($2='' OR scope_type=$2)
		ORDER BY created_at DESC
	`, tenant.ID, scopeType)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, name, desc, st, scopeID, lifecycle, manager, createdBy, pauseReason, wsID string
		var pausedAt *time.Time
		var legacy bool
		var created time.Time
		if err := rows.Scan(&id, &name, &desc, &st, &scopeID, &lifecycle, &manager, &createdBy, &pausedAt, &pauseReason, &legacy, &wsID, &created); err != nil {
			writeSAASError(w, err)
			return
		}
		scopePending, transferID := h.agentGovernancePending(parseUUID(id))
		items = append(items, map[string]any{
			"id": id, "name": name, "description": desc, "scope_type": st, "scope_id": scopeID,
			"lifecycle_status": lifecycle, "manager_user_id": manager, "created_by": createdBy,
			"paused_at": tsPtr(pausedAt), "pause_reason": nullText(pauseReason),
			"legacy_invocation": legacy, "workspace_id": wsID,
			"scope_change_pending": scopePending, "pending_transfer_id": transferID,
			"created_at": created.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		writeSAASError(w, err)
		return
	}
	var pendingTransfers, pendingScopeChanges int
	_ = h.DB.QueryRow(r.Context(), `SELECT count(*) FROM agent_transfer WHERE tenant_id=$1::uuid AND status='pending'`, tenant.ID).Scan(&pendingTransfers)
	_ = h.DB.QueryRow(r.Context(), `SELECT count(*) FROM agent_scope_change_request WHERE tenant_id=$1::uuid AND status='pending'`, tenant.ID).Scan(&pendingScopeChanges)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":                      items,
		"pending_scope_change_count": pendingScopeChanges,
		"pending_transfer_count":     pendingTransfers,
		"pending_scope_changes":      pendingScopeChanges,
		"pending_transfers":          pendingTransfers,
	})
}

// ListTenantMigrationReports returns the tenant-scoped migration conflict
// report for tenant admins. Workspaces, guests and projects outside the
// tenant are never scanned or reported.
func (h *Handler) ListTenantMigrationReports(w http.ResponseWriter, r *http.Request) {
	actor, _, tenant, ok := h.requireTenantAdmin(w, r)
	if !ok {
		return
	}
	h.writeMigrationReport(w, r, tenant.ID, actor.UserID)
}

// PlatformMigrationReports is the super-admin proxy for one tenant's report.
func (h *Handler) PlatformMigrationReports(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tid := chi.URLParam(r, "tid")
	if _, ok := parseUUIDOrBadRequest(w, tid, "tenant id"); !ok {
		return
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM tenant WHERE id=$1::uuid)`, tid).Scan(&exists); err != nil {
		writeSAASError(w, err)
		return
	}
	if !exists {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	h.writeMigrationReport(w, r, tid, actor.UserID)
}

func (h *Handler) writeMigrationReport(w http.ResponseWriter, r *http.Request, tenantID, actorUserID string) {
	resp, err := h.buildMigrationReport(r.Context(), tenantID, actorUserID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) buildMigrationReport(ctx context.Context, tenantID, actorUserID string) (map[string]any, error) {
	inv, conf, err := tenantmigrate.Inventory(ctx, h.pool(), tenantmigrate.Options{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	pendingProjects, pendingGuests := 0, 0
	for _, it := range conf.Items {
		if it.Status != "pending_confirmation" {
			continue
		}
		if it.Type == "guest_membership" {
			pendingGuests++
		} else if it.Type == "legacy_project_visibility" || it.Type == "legacy_private_project_admin_access" {
			pendingProjects++
		}
	}
	conflicts := h.serializeConflictItems(ctx, tenantID, actorUserID, conf.Items)
	blockers := make([]string, 0, len(conf.Readiness.Blockers))
	for _, b := range conf.Readiness.Blockers {
		if b.Message != "" {
			blockers = append(blockers, b.Code+": "+b.Message)
		} else {
			blockers = append(blockers, b.Code)
		}
	}
	readiness := map[string]any{
		"ready_for_tenant_mode": conf.Readiness.ReadyForTenantMode,
		"default_tenant":        conf.Readiness.DefaultTenant,
		"blockers":              blockers,
		"blocker_details":       conf.Readiness.Blockers,
	}
	adminState := "missing"
	if conf.Readiness.DefaultTenant.ID != "" {
		if conf.Readiness.DefaultTenant.AdminCount > 0 {
			adminState = "ok"
		} else {
			adminState = "pending"
		}
	}
	return map[string]any{
		"tenant_id":                  tenantID,
		"inventory":                  inv,
		"conflicts":                  conflicts,
		"conflicts_report":           conf,
		"readiness":                  readiness,
		"pending_project_count":      pendingProjects,
		"pending_guest_count":        pendingGuests,
		"pending_projects":           pendingProjects,
		"pending_guests":             pendingGuests,
		"default_tenant_admin_state": adminState,
	}, nil
}

// serializeConflictItems decorates raw tenantmigrate conflict items with the
// display and hash fields the migration UI consumes (and keeps expected_hash
// for conflict resolution callers). supported_decisions comes from the same
// mapping the resolver validates against; self_grant_blocked mirrors
// computeProjectConversionPlan for the current actor on project conflicts.
func (h *Handler) serializeConflictItems(ctx context.Context, tenantID, actorUserID string, items []tenantmigrate.ConflictItem) []map[string]any {
	wsNames := map[string]string{}
	if rows, err := h.DB.Query(ctx, `SELECT id::text, name FROM workspace WHERE tenant_id=$1::uuid`, tenantID); err == nil {
		for rows.Next() {
			var id, name string
			if rows.Scan(&id, &name) == nil {
				wsNames[id] = name
			}
		}
		rows.Close()
	}
	projectTitles := map[string]string{}
	if rows, err := h.DB.Query(ctx, `
		SELECT p.id::text, p.title FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE w.tenant_id=$1::uuid
	`, tenantID); err == nil {
		for rows.Next() {
			var id, title string
			if rows.Scan(&id, &title) == nil {
				projectTitles[id] = title
			}
		}
		rows.Close()
	}
	userNames := map[string][2]string{}
	out := make([]map[string]any, 0, len(items))
	for _, c := range items {
		projectID := ""
		projectTitle := ""
		if c.ObjectType == "project" {
			projectID = c.ObjectID
			projectTitle = projectTitles[c.ObjectID]
		}
		userName, userEmail := "", ""
		if c.UserID != "" {
			if v, ok := userNames[c.UserID]; ok {
				userName, userEmail = v[0], v[1]
			} else {
				_ = h.DB.QueryRow(ctx, `SELECT name, COALESCE(email,'') FROM "user" WHERE id=$1::uuid`, c.UserID).Scan(&userName, &userEmail)
				userNames[c.UserID] = [2]string{userName, userEmail}
			}
		}
		summary := c.Type
		if c.Type == "guest_membership" {
			summary = "guest_membership"
		}
		supportedDecisions := tenantmigrate.SupportedDecisions(c.Type)
		recommendedResolution := tenantmigrate.RecommendedResolution(c.Type)
		selfGrantBlocked := false
		if c.Type == "legacy_project_visibility" || c.Type == "legacy_private_project_admin_access" {
			if plan, err := h.computeProjectConversionPlan(ctx, c.WorkspaceID, c.ObjectID, actorUserID); err == nil {
				selfGrantBlocked = plan.SelfBlocked
			}
		}
		out = append(out, map[string]any{
			"id":                           c.ID,
			"type":                         c.Type,
			"status":                       c.Status,
			"hash":                         c.ExpectedHash,
			"expected_hash":                c.ExpectedHash,
			"summary":                      summary,
			"workspace_id":                 c.WorkspaceID,
			"workspace_name":               wsNames[c.WorkspaceID],
			"object_type":                  c.ObjectType,
			"object_id":                    c.ObjectID,
			"project_id":                   projectID,
			"project_title":                projectTitle,
			"user_id":                      c.UserID,
			"user_name":                    userName,
			"user_email":                   maskEmail(userEmail),
			"existing_projects":            c.ExistingProjects,
			"current_effective_access":     c.CurrentEffectiveAccess,
			"target_rule_effective_access": c.TargetRuleEffectiveAccess,
			"impact":                       c.Impact,
			"recommended_resolution":       recommendedResolution,
			"supported_decisions":          supportedDecisions,
			"self_grant_blocked":           selfGrantBlocked,
			"resolved_by":                  c.ResolvedBy,
			"resolution":                   c.Resolution,
			"member_count":                 len(c.CurrentEffectiveAccess),
		})
	}
	return out
}

var _ = context.Background
