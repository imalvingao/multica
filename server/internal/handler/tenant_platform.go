package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ---------------------------------------------------------------------------
// Platform admin bootstrap
// ---------------------------------------------------------------------------

// EnsurePlatformAdmins grants platform_admin to existing users whose email is
// listed in PLATFORM_ADMIN_EMAILS. It is idempotent and safe to call at boot
// and on login. Grants are audited.
func (h *Handler) EnsurePlatformAdmins(ctx context.Context) {
	if !tenantSaaSEnabled() {
		return
	}
	raw := strings.TrimSpace(getenv("PLATFORM_ADMIN_EMAILS"))
	if raw == "" {
		return
	}
	for _, email := range strings.Split(raw, ",") {
		email = strings.TrimSpace(strings.ToLower(email))
		if email == "" {
			continue
		}
		var userID string
		err := h.DB.QueryRow(ctx, `SELECT id::text FROM "user" WHERE lower(email)=$1 AND deleted_at IS NULL`, email).Scan(&userID)
		if err != nil {
			continue // granted on first login/registration of that email
		}
		h.grantPlatformAdmin(ctx, userID)
	}
}

// EnsurePlatformAdminForUser grants platform_admin when the signed-in user's
// email is listed in PLATFORM_ADMIN_EMAILS. Called on login and registration
// (design §3.3c: boot plus registration) so accounts created after server
// start still bootstrap as platform admins. Idempotent and audited.
func (h *Handler) EnsurePlatformAdminForUser(ctx context.Context, userID, email string) {
	if !tenantSaaSEnabled() {
		return
	}
	raw := strings.TrimSpace(getenv("PLATFORM_ADMIN_EMAILS"))
	if raw == "" || userID == "" {
		return
	}
	email = strings.ToLower(strings.TrimSpace(email))
	for _, listed := range strings.Split(raw, ",") {
		if strings.TrimSpace(strings.ToLower(listed)) == email {
			h.grantPlatformAdmin(ctx, userID)
			return
		}
	}
}

func (h *Handler) grantPlatformAdmin(ctx context.Context, userID string) {
	tag, err := h.DB.Exec(ctx, `
		INSERT INTO platform_admin (user_id, role, created_by_system)
		VALUES ($1::uuid, 'super_admin', true)
		ON CONFLICT (user_id) DO NOTHING
	`, userID)
	if err != nil {
		return
	}
	if tag.RowsAffected() > 0 {
		_ = audit.Record(ctx, h.DB, audit.Event{
			Category: audit.CategoryAuth, Action: "platform_admin.granted",
			ActorType: audit.ActorSystem, TargetType: "platform_admin", TargetID: userID,
			Result: audit.ResultSuccess, Metadata: map[string]any{"source": "PLATFORM_ADMIN_EMAILS"},
		})
	}
}

// PlatformMe returns the caller's platform admin status.
func (h *Handler) PlatformMe(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	_, grantedAt, _ := h.isPlatformAdmin(r.Context(), actor.UserID)
	writeJSON(w, http.StatusOK, map[string]any{
		"is_platform_admin": true, "user_id": actor.UserID, "granted_at": tsStr(&grantedAt),
	})
}

// ---------------------------------------------------------------------------
// Tenant administration
// ---------------------------------------------------------------------------

type platformTenantItem struct {
	ID                          string  `json:"id"`
	Name                        string  `json:"name"`
	Status                      string  `json:"status"`
	Source                      string  `json:"source"`
	ContactName                 *string `json:"contact_name,omitempty"`
	ContactEmail                *string `json:"contact_email,omitempty"`
	ContactPhone                *string `json:"contact_phone,omitempty"`
	CreatedAt                   string  `json:"created_at"`
	ActivatedAt                 *string `json:"activated_at,omitempty"`
	MemberCount                 int     `json:"member_count"`
	WorkspaceCount              int     `json:"workspace_count"`
	AdminCount                  int     `json:"admin_count"`
	PendingAdminInvitationCount int     `json:"pending_admin_invitation_count"`
	AdminState                  string  `json:"admin_state"`
	ReadyToActivate             bool    `json:"ready_to_activate"`
}

func (h *Handler) PlatformListTenants(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	ctx := r.Context()
	q := r.URL.Query()
	statusFilter := q.Get("status")
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	adminStateFilter := q.Get("admin_state")
	limit, cursor := pageParams(r)

	rows, err := h.DB.Query(ctx, `
		SELECT t.id::text, t.name, t.status, t.source, t.contact_name, t.contact_email, t.contact_phone, t.created_at, t.activated_at,
		  (SELECT count(*) FROM tenant_membership tm WHERE tm.tenant_id=t.id AND tm.status='active')::int,
		  (SELECT count(*) FROM workspace w WHERE w.tenant_id=t.id)::int,
		  (SELECT count(*) FROM tenant_membership tm WHERE tm.tenant_id=t.id AND tm.role='admin' AND tm.status='active')::int,
		  (SELECT count(*) FROM tenant_invitation ti WHERE ti.tenant_id=t.id AND ti.role='admin' AND ti.status='pending' AND ti.expires_at > now())::int
		FROM tenant t
		ORDER BY t.created_at DESC, t.id DESC
	`)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []platformTenantItem{}
	for rows.Next() {
		var it platformTenantItem
		var createdAt time.Time
		var activatedAt *time.Time
		if err := rows.Scan(&it.ID, &it.Name, &it.Status, &it.Source, &it.ContactName, &it.ContactEmail, &it.ContactPhone, &createdAt, &activatedAt,
			&it.MemberCount, &it.WorkspaceCount, &it.AdminCount, &it.PendingAdminInvitationCount); err != nil {
			writeSAASError(w, err)
			return
		}
		it.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		it.ActivatedAt = tsPtr(activatedAt)
		if it.ContactEmail != nil {
			m := maskEmail(*it.ContactEmail)
			it.ContactEmail = &m
		}
		if it.ContactPhone != nil {
			m := maskPhone(*it.ContactPhone)
			it.ContactPhone = &m
		}
		switch {
		case it.AdminCount > 0:
			it.AdminState = "ok"
		case it.PendingAdminInvitationCount > 0:
			it.AdminState = "pending"
		default:
			it.AdminState = "missing"
		}
		it.ReadyToActivate = (it.Status == authz.TenantPendingAdmin || it.Status == authz.TenantPendingReview) && it.AdminCount > 0
		if statusFilter != "" && it.Status != statusFilter {
			continue
		}
		if adminStateFilter != "" && it.AdminState != adminStateFilter {
			continue
		}
		if search != "" && !strings.Contains(strings.ToLower(it.Name), search) {
			continue
		}
		if cursor != "" && it.ID >= cursor {
			continue
		}
		items = append(items, it)
	}
	total := len(items)
	next := any(nil)
	if len(items) > limit {
		items = items[:limit]
		next = items[limit-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next, "total": total})
}

func (h *Handler) PlatformCreateTenant(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	var req struct {
		Name       string `json:"name"`
		AdminEmail string `json:"admin_email"`
		Activate   *bool  `json:"activate"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.AdminEmail = strings.ToLower(strings.TrimSpace(req.AdminEmail))
	if req.Name == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	status := authz.TenantPendingAdmin
	if !activate && req.AdminEmail == "" {
		status = authz.TenantPendingAdmin
	}
	var tenantID string
	var adminUserID string
	var adminFound bool
	if req.AdminEmail != "" {
		err := tx.QueryRow(ctx, `SELECT id::text FROM "user" WHERE lower(email)=$1 AND deleted_at IS NULL`, req.AdminEmail).Scan(&adminUserID)
		if err == nil {
			adminFound = true
			if activate {
				status = authz.TenantActive
			} else {
				status = authz.TenantPendingReview
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, err)
			return
		} else {
			// Unregistered admin email: pending_admin with invitation, or
			// pending_review with invitation when activate=false. Never active
			// without an active admin.
			if activate {
				status = authz.TenantPendingAdmin
			} else {
				status = authz.TenantPendingReview
			}
		}
	}
	if err := tx.QueryRow(ctx, `
		INSERT INTO tenant (name, status, source, submitted_at, activated_at)
		VALUES ($1, $2, 'platform', now(), CASE WHEN $2='active' THEN now() ELSE NULL END)
		RETURNING id::text
	`, req.Name, status).Scan(&tenantID); err != nil {
		writeSAASError(w, err)
		return
	}
	var invitation map[string]any
	if adminFound {
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
			VALUES ($1::uuid, $2::uuid, 'admin', 'active', now())
		`, tenantID, adminUserID); err != nil {
			writeSAASError(w, err)
			return
		}
		if err := bumpUserAuthzEpoch(ctx, tx, adminUserID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.admin.assigned", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "user", TargetID: adminUserID, Metadata: map[string]any{"old": nil, "new": "admin"}})
	} else if req.AdminEmail != "" {
		var invID string
		var expiresAt time.Time
		if err := tx.QueryRow(ctx, `
			INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
			VALUES ($1::uuid, $2::uuid, $3, 'admin', 'pending', now() + interval '7 days')
			RETURNING id::text, expires_at
		`, tenantID, actor.UserID, req.AdminEmail).Scan(&invID, &expiresAt); err != nil {
			writeSAASError(w, err)
			return
		}
		invitation = map[string]any{"id": invID, "email": maskEmail(req.AdminEmail), "role": "admin", "status": "pending", "expires_at": expiresAt.UTC().Format(time.RFC3339)}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryMember, Action: "tenant.invitation.created", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant_invitation", TargetID: invID, Metadata: map[string]any{"role": "admin", "email": maskEmail(req.AdminEmail)}})
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.created", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID, Metadata: map[string]any{"source": "platform", "status": status, "name": req.Name}})
	if status == authz.TenantActive {
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.activated", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID})
	}
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, err := h.getTenantRow(ctx, tenantID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	resp := map[string]any{"tenant": tenant}
	if invitation != nil {
		resp["invitation"] = invitation
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) PlatformGetTenant(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	ctx := r.Context()
	tenant, err := h.getTenantRow(ctx, tenantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	admins, pending, err := h.platformTenantAdmins(ctx, tenantID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	var members, workspaces, projects, agents int
	_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND status='active'`, tenantID).Scan(&members)
	_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM workspace WHERE tenant_id=$1::uuid`, tenantID).Scan(&workspaces)
	_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE w.tenant_id=$1::uuid`, tenantID).Scan(&projects)
	_ = h.DB.QueryRow(ctx, `SELECT count(*) FROM agent WHERE tenant_id=$1::uuid`, tenantID).Scan(&agents)
	readiness, _ := tenantmigrate.ComputeReadiness(ctx, h.pool())
	pendingConflicts := 0
	if inv, conf, ierr := tenantmigrate.Inventory(ctx, h.pool(), tenantmigrate.Options{}); ierr == nil {
		_ = inv
		for _, it := range conf.Items {
			if it.Status == "pending_confirmation" {
				pendingConflicts++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant": tenant, "admins": admins, "pending_admin_invitations": pending,
		"application": map[string]any{
			"source": tenant.Source, "contact_name": tenant.ContactName, "contact_email": tenant.ContactEmail,
			"contact_phone": tenant.ContactPhone, "application_note": tenant.ApplicationNote,
			"review_note": tenant.ReviewNote, "email_verified_at": tenant.EmailVerifiedAt, "phone_verified_at": tenant.PhoneVerifiedAt,
		},
		"usage":     map[string]any{"members": members, "workspaces": workspaces, "projects": projects, "agents": agents},
		"migration": map[string]any{"ready_for_tenant_mode": readiness.ReadyForTenantMode, "pending_conflicts": pendingConflicts, "blockers": readiness.Blockers},
	})
}

// pool returns the underlying pool when DB is one (handler tests and server).
func (h *Handler) pool() *pgxpool.Pool {
	if p, ok := h.DB.(*pgxpool.Pool); ok {
		return p
	}
	if p, ok := h.TxStarter.(*pgxpool.Pool); ok {
		return p
	}
	return nil
}

type platformAdminItem struct {
	UserID    string `json:"user_id"`
	Name      string `json:"name"`
	Email     string `json:"email"`
	Status    string `json:"status"`
	GrantedAt string `json:"granted_at"`
}

type platformAdminInvitation struct {
	ID        string `json:"id"`
	Email     string `json:"email"`
	Role      string `json:"role"`
	ExpiresAt string `json:"expires_at"`
}

func (h *Handler) platformTenantAdmins(ctx context.Context, tenantID string) ([]platformAdminItem, []platformAdminInvitation, error) {
	rows, err := h.DB.Query(ctx, `
		SELECT tm.user_id::text, u.name, u.email, tm.status, tm.joined_at
		FROM tenant_membership tm JOIN "user" u ON u.id=tm.user_id
		WHERE tm.tenant_id=$1::uuid AND tm.role='admin'
		ORDER BY tm.joined_at
	`, tenantID)
	if err != nil {
		return nil, nil, err
	}
	admins := []platformAdminItem{}
	for rows.Next() {
		var a platformAdminItem
		var joined time.Time
		if err := rows.Scan(&a.UserID, &a.Name, &a.Email, &a.Status, &joined); err != nil {
			rows.Close()
			return nil, nil, err
		}
		a.Email = maskEmail(a.Email)
		a.GrantedAt = joined.UTC().Format(time.RFC3339)
		admins = append(admins, a)
	}
	rows.Close()
	invRows, err := h.DB.Query(ctx, `
		SELECT id::text, invitee_email, role, expires_at FROM tenant_invitation
		WHERE tenant_id=$1::uuid AND role='admin' AND status='pending' AND expires_at > now()
		ORDER BY created_at
	`, tenantID)
	if err != nil {
		return admins, []platformAdminInvitation{}, err
	}
	defer invRows.Close()
	pending := []platformAdminInvitation{}
	for invRows.Next() {
		var inv platformAdminInvitation
		var expires time.Time
		if err := invRows.Scan(&inv.ID, &inv.Email, &inv.Role, &expires); err != nil {
			return admins, nil, err
		}
		inv.Email = maskEmail(inv.Email)
		inv.ExpiresAt = expires.UTC().Format(time.RFC3339)
		pending = append(pending, inv)
	}
	return admins, pending, invRows.Err()
}

func (h *Handler) PlatformUpdateTenant(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	var req struct {
		Name *string `json:"name"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeSAASError(w, authz.ErrValidation)
			return
		}
		if _, err := h.DB.Exec(r.Context(), `UPDATE tenant SET name=$2, updated_at=now() WHERE id=$1::uuid`, tenantID, name); err != nil {
			writeSAASError(w, err)
			return
		}
	}
	tenant, err := h.getTenantRow(r.Context(), tenantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(r.Context(), h.DB, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.updated", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID})
	writeJSON(w, http.StatusOK, tenant)
}

func (h *Handler) PlatformListAdmins(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	admins, pending, err := h.platformTenantAdmins(r.Context(), tenantID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": admins, "pending_invitations": pending})
}

func (h *Handler) PlatformAssignAdmin(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	var req struct {
		UserID   string `json:"user_id"`
		Email    string `json:"email"`
		Activate *bool  `json:"activate"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if (req.UserID == "") == (email == "") {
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
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if status == authz.TenantPendingVerification || status == authz.TenantRejected {
		writeSAASError(w, authz.ErrTenantNotReady)
		return
	}
	var userID, userName, userEmail string
	if req.UserID != "" {
		err = tx.QueryRow(ctx, `SELECT id::text, name, email FROM "user" WHERE id=$1::uuid AND deleted_at IS NULL`, req.UserID).Scan(&userID, &userName, &userEmail)
	} else {
		err = tx.QueryRow(ctx, `SELECT id::text, name, email FROM "user" WHERE lower(email)=$1 AND deleted_at IS NULL`, email).Scan(&userID, &userName, &userEmail)
	}
	activate := true
	if req.Activate != nil {
		activate = *req.Activate
	}
	var invitation map[string]any
	if errors.Is(err, pgx.ErrNoRows) {
		if email == "" {
			writeSAASError(w, authz.ErrValidation)
			return
		}
		// Unregistered email: create or reuse a pending admin invitation.
		var invID, invStatus string
		var expiresAt time.Time
		qerr := tx.QueryRow(ctx, `
			SELECT id::text, status, expires_at FROM tenant_invitation
			WHERE tenant_id=$1::uuid AND lower(invitee_email)=$2 AND role='admin' AND status='pending' AND expires_at > now()
			FOR UPDATE
		`, tenantID, email).Scan(&invID, &invStatus, &expiresAt)
		if errors.Is(qerr, pgx.ErrNoRows) {
			qerr = tx.QueryRow(ctx, `
				INSERT INTO tenant_invitation (tenant_id, inviter_id, invitee_email, role, status, expires_at)
				VALUES ($1::uuid, $2::uuid, $3, 'admin', 'pending', now() + interval '7 days')
				RETURNING id::text, status, expires_at
			`, tenantID, actor.UserID, email).Scan(&invID, &invStatus, &expiresAt)
		}
		if qerr != nil {
			writeSAASError(w, qerr)
			return
		}
		invitation = map[string]any{"id": invID, "email": maskEmail(email), "role": "admin", "status": invStatus, "expires_at": expiresAt.UTC().Format(time.RFC3339)}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryMember, Action: "tenant.invitation.created", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant_invitation", TargetID: invID, Metadata: map[string]any{"role": "admin"}})
		if status == authz.TenantPendingReview && activate {
			if _, err := tx.Exec(ctx, `UPDATE tenant SET status='pending_admin', updated_at=now() WHERE id=$1::uuid AND status='pending_review'`, tenantID); err != nil {
				writeSAASError(w, err)
				return
			}
			status = authz.TenantPendingAdmin
		}
		if err := tx.Commit(ctx); err != nil {
			writeSAASError(w, err)
			return
		}
		tenant, _ := h.getTenantRow(ctx, tenantID)
		writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant, "invitation": invitation})
		return
	} else if err != nil {
		writeSAASError(w, err)
		return
	}
	// Existing user: upsert admin membership.
	if _, err := tx.Exec(ctx, `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
		VALUES ($1::uuid, $2::uuid, 'admin', 'active', now())
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET role='admin', status='active', left_at=NULL, updated_at=now()
	`, tenantID, userID); err != nil {
		writeSAASError(w, err)
		return
	}
	if err := bumpUserAuthzEpoch(ctx, tx, userID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.admin.assigned", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "user", TargetID: userID, Metadata: map[string]any{"new": "admin", "email": maskEmail(userEmail)}})
	activated := false
	if status == authz.TenantPendingAdmin && activate {
		if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', activated_at=now(), updated_at=now() WHERE id=$1::uuid`, tenantID); err != nil {
			writeSAASError(w, err)
			return
		}
		activated = true
	} else if status == authz.TenantPendingReview && activate {
		if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', activated_at=now(), updated_at=now() WHERE id=$1::uuid`, tenantID); err != nil {
			writeSAASError(w, err)
			return
		}
		activated = true
	}
	if activated {
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.activated", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID})
	}
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant": tenant,
		"admin":  platformAdminItem{UserID: userID, Name: userName, Email: maskEmail(userEmail), Status: "active", GrantedAt: time.Now().UTC().Format(time.RFC3339)},
	})
}

func (h *Handler) PlatformRevokeAdmin(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	userID := chi.URLParam(r, "userId")
	if _, err := util.ParseUUID(userID); err != nil {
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
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	tag, err := tx.Exec(ctx, `
		UPDATE tenant_membership SET role='member', updated_at=now()
		WHERE tenant_id=$1::uuid AND user_id=$2::uuid AND role='admin' AND status='active'
	`, tenantID, userID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if tag.RowsAffected() == 0 {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	var adminCount int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenantID).Scan(&adminCount)
	if adminCount == 0 && status == authz.TenantActive {
		writeSAASError(w, authz.ErrLastTenantAdmin)
		return
	}
	if adminCount == 0 && status == authz.TenantPendingAdmin {
		// stays pending_admin
	}
	if err := bumpUserAuthzEpoch(ctx, tx, userID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.admin.revoked", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "user", TargetID: userID, Metadata: map[string]any{"old": "admin", "new": "member"}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant})
}

func (h *Handler) PlatformActivateTenant(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if status == authz.TenantActive {
		tenant, _ := h.getTenantRow(ctx, tenantID)
		writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant})
		return
	}
	if status != authz.TenantPendingAdmin && status != authz.TenantPendingReview {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	var admins int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenantID).Scan(&admins)
	if admins < 1 {
		writeSAASError(w, authz.ErrTenantAdminReq)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', activated_at=now(), updated_at=now() WHERE id=$1::uuid`, tenantID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.activated", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant})
}

func (h *Handler) PlatformSuspendTenant(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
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
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if status != authz.TenantActive {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tenant SET status='suspended', suspended_at=now(), suspend_reason=$2, authz_version=authz_version+1, updated_at=now()
		WHERE id=$1::uuid
	`, tenantID, req.Reason); err != nil {
		writeSAASError(w, err)
		return
	}
	stopped, err := suspendTenantConvergence(ctx, tx, tenantID)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.suspended", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID, Metadata: map[string]any{"reason": req.Reason, "stopped_tasks": stopped}})
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryOffboarding, Action: "offboarding.completed", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID, Metadata: map[string]any{"stopped_reason": "tenant_suspended", "stopped_tasks": stopped}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	if h.Hub != nil {
		rows, qerr := h.DB.Query(ctx, `SELECT id::text FROM workspace WHERE tenant_id=$1::uuid`, tenantID)
		var wsIDs []string
		if qerr == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					wsIDs = append(wsIDs, id)
				}
			}
			rows.Close()
		}
		notice, _ := json.Marshal(map[string]any{"type": "tenant:suspended", "payload": map[string]string{"tenant_id": tenantID, "reason": req.Reason}})
		h.Hub.DisconnectWorkspaces(wsIDs, notice)
	}
	tenant, _ := h.getTenantRow(ctx, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant, "stopped_tasks": stopped})
}

func (h *Handler) PlatformResumeTenant(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, `SELECT status FROM tenant WHERE id=$1::uuid FOR UPDATE`, tenantID).Scan(&status); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if status != authz.TenantSuspended {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	var admins int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM tenant_membership WHERE tenant_id=$1::uuid AND role='admin' AND status='active'`, tenantID).Scan(&admins)
	if admins < 1 {
		writeSAASError(w, authz.ErrTenantAdminReq)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', suspended_at=NULL, suspend_reason=NULL, authz_version=authz_version+1, updated_at=now() WHERE id=$1::uuid`, tenantID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.resumed", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: tenantID})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant})
}

// suspendTenantConvergence cancels queued work and revokes live task tokens for
// every agent in the tenant. Running tasks observe revoked tokens on their next
// protected call and stop.
func suspendTenantConvergence(ctx context.Context, tx pgx.Tx, tenantID string) (int, error) {
	tag, err := tx.Exec(ctx, `
		UPDATE agent_task_queue q SET status='cancelled', stopped_reason='tenant_suspended',
			completed_at=COALESCE(completed_at, now()), error=COALESCE(error, 'stopped: tenant suspended'),
			failure_reason=COALESCE(failure_reason, 'tenant_suspended'),
			cancelled_by_type=COALESCE(cancelled_by_type, 'system'),
			prepare_lease_expires_at=NULL
		WHERE q.status IN ('queued','dispatched','deferred','waiting_local_directory')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
	`, tenantID)
	if err != nil {
		return 0, err
	}
	stopped := int(tag.RowsAffected())
	running, err := tx.Exec(ctx, `
		UPDATE agent_task_queue q SET stopped_reason='tenant_suspended'
		WHERE q.status IN ('running','claimed')
		  AND q.agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid)
	`, tenantID)
	if err == nil {
		stopped += int(running.RowsAffected())
	}
	if _, err := tx.Exec(ctx, `
		UPDATE task_token SET revoked_at=now()
		WHERE revoked_at IS NULL AND (tenant_id=$1::uuid OR agent_id IN (SELECT id FROM agent WHERE tenant_id=$1::uuid))
	`, tenantID); err != nil {
		return 0, err
	}
	return stopped, nil
}

// ---------------------------------------------------------------------------
// Applications review
// ---------------------------------------------------------------------------

func (h *Handler) PlatformListApplications(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	ctx := r.Context()
	statusFilter := r.URL.Query().Get("status")
	rows, err := h.DB.Query(ctx, `SELECT `+tenantColumns+` FROM tenant WHERE source='self_service' ORDER BY created_at DESC`)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		t, err := scanTenant(rows)
		if err != nil {
			writeSAASError(w, err)
			return
		}
		if statusFilter != "" && t.Status != statusFilter {
			continue
		}
		if t.Status == authz.TenantActive || t.Status == authz.TenantSuspended {
			continue
		}
		items = append(items, map[string]any{
			"id": t.ID, "name": t.Name, "status": t.Status, "contact_name": t.ContactName,
			"contact_email": maskEmailPtr(t.ContactEmail), "contact_phone": maskPhonePtr(t.ContactPhone),
			"contact_title": t.ContactTitle, "application_note": t.ApplicationNote,
			"email_verified_at": t.EmailVerifiedAt, "phone_verified_at": t.PhoneVerifiedAt,
			"review_note": t.ReviewNote, "submitted_at": t.SubmittedAt, "created_at": t.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": nil})
}

func maskEmailPtr(v *string) *string {
	if v == nil {
		return nil
	}
	m := maskEmail(*v)
	return &m
}

func maskPhonePtr(v *string) *string {
	if v == nil {
		return nil
	}
	m := maskPhone(*v)
	return &m
}

func (h *Handler) PlatformGetApplication(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	id := chi.URLParam(r, "id")
	tenant, err := h.getTenantRow(r.Context(), id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	history, _ := audit.List(r.Context(), h.pool(), audit.Filter{TenantID: id, ActionLike: "tenant.application.%"})
	if history == nil {
		history = []audit.Row{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"application": tenant, "contact_email": maskEmailPtr(tenant.ContactEmail), "contact_phone": maskPhonePtr(tenant.ContactPhone),
		"history": history,
	})
}

func (h *Handler) PlatformApproveApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var status, source string
	var applicantID *string
	var emailVerified, phoneVerified *time.Time
	if err := tx.QueryRow(ctx, `SELECT status, source, applicant_user_id::text, email_verified_at, phone_verified_at FROM tenant WHERE id=$1::uuid FOR UPDATE`, id).Scan(&status, &source, &applicantID, &emailVerified, &phoneVerified); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if source != authz.TenantSourceSelfService || status != authz.TenantPendingReview {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	if emailVerified == nil || phoneVerified == nil {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if applicantID == nil || *applicantID == "" {
		writeSAASError(w, authz.ErrTenantAdminReq)
		return
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO tenant_membership (tenant_id, user_id, role, status, joined_at)
		VALUES ($1::uuid, $2::uuid, 'admin', 'active', now())
		ON CONFLICT (tenant_id, user_id) DO UPDATE SET role='admin', status='active', left_at=NULL, updated_at=now()
	`, id, *applicantID); err != nil {
		writeSAASError(w, err)
		return
	}
	if err := bumpUserAuthzEpoch(ctx, tx, *applicantID); err != nil {
		writeSAASError(w, err)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant SET status='active', activated_at=now(), reviewed_by=$2::uuid, reviewed_at=now(), updated_at=now() WHERE id=$1::uuid`, id, actor.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: id, Category: audit.CategoryTenant, Action: "tenant.application.approved", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: id, Metadata: map[string]any{"applicant_user_id": *applicantID}})
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: id, Category: audit.CategoryTenant, Action: "tenant.admin.assigned", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "user", TargetID: *applicantID, Metadata: map[string]any{"new": "admin"}})
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: id, Category: audit.CategoryTenant, Action: "tenant.activated", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: id})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, id)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant, "admin": map[string]any{"user_id": *applicantID}})
}

func (h *Handler) PlatformRejectApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if req.Reason == "" {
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
	var status, source string
	if err := tx.QueryRow(ctx, `SELECT status, source FROM tenant WHERE id=$1::uuid FOR UPDATE`, id).Scan(&status, &source); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		writeSAASError(w, err)
		return
	}
	if source != authz.TenantSourceSelfService || status != authz.TenantPendingReview {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE tenant SET status='rejected', review_note=$2, reviewed_by=$3::uuid, reviewed_at=now(), updated_at=now() WHERE id=$1::uuid`, id, req.Reason, actor.UserID); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: id, Category: audit.CategoryTenant, Action: "tenant.application.rejected", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TargetType: "tenant", TargetID: id, Metadata: map[string]any{"review_note": req.Reason}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	tenant, _ := h.getTenantRow(ctx, id)
	writeJSON(w, http.StatusOK, map[string]any{"tenant": tenant})
}

// ---------------------------------------------------------------------------
// Migration reports / conflict resolution (platform proxy)
// ---------------------------------------------------------------------------

func (h *Handler) PlatformResolveConflicts(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	tenantID := chi.URLParam(r, "tid")
	if _, ok := parseUUIDOrBadRequest(w, tenantID, "tenant id"); !ok {
		return
	}
	var exists bool
	if err := h.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM tenant WHERE id=$1::uuid)`, tenantID).Scan(&exists); err != nil {
		writeSAASError(w, err)
		return
	}
	if !exists {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	h.resolveMigrationConflicts(w, r, actor, tenantID, true)
}

// ---------------------------------------------------------------------------
// Audit query APIs
// ---------------------------------------------------------------------------

func (h *Handler) PlatformAuditEvents(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	h.listAuditEvents(w, r, audit.Filter{
		TenantID: r.URL.Query().Get("tenant_id"),
		Category: r.URL.Query().Get("category"),
		Action:   r.URL.Query().Get("action"),
	})
}

func (h *Handler) PlatformContentAccessLog(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requirePlatformAdmin(w, r); !ok {
		return
	}
	h.listAuditEvents(w, r, audit.Filter{
		TenantID: r.URL.Query().Get("tenant_id"),
		Category: audit.CategoryPlatformAccess,
	})
}

func (h *Handler) listAuditEvents(w http.ResponseWriter, r *http.Request, f audit.Filter) {
	if v := r.URL.Query().Get("from"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			f.From = t
		}
	}
	if v := r.URL.Query().Get("to"); v != "" {
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			f.To = t
		}
	}
	items, err := audit.List(r.Context(), h.pool(), f)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": nil})
}

// ---------------------------------------------------------------------------
// Super-admin read-only content namespace (allowlist + per-access audit)
// ---------------------------------------------------------------------------

// contentReadOnlyMiddleware rejects any non-GET method under the platform
// read-only content namespace with 405 method_not_allowed.
func contentReadOnlyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErrorCode(w, http.StatusMethodNotAllowed, "method_not_allowed", "platform content namespace is read-only")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type platformAuditMeta struct {
	WorkspaceID string
	ProjectID   string
	TargetType  string
	TargetID    string
	ResultCount int
}

// platformRead is the fail-closed read helper: it runs fn, buffers the response,
// records the platform_access audit event BEFORE writing any bytes, and returns
// nothing if the audit insert fails.
func (h *Handler) platformRead(w http.ResponseWriter, r *http.Request, tenantID string, meta platformAuditMeta, fn func(context.Context) (any, error)) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var exists bool
	if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenant WHERE id=$1::uuid)`, tenantID).Scan(&exists); err != nil || !exists {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	if !authz.CanReadPlatformContent(true, meta.TargetType) {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	data, err := fn(ctx)
	if err != nil {
		ev := audit.Event{Category: audit.CategoryPlatformAccess, Action: "platform.content.read", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TenantID: tenantID, WorkspaceID: meta.WorkspaceID, ProjectID: meta.ProjectID, TargetType: meta.TargetType, TargetID: meta.TargetID}
		if errors.Is(err, pgx.ErrNoRows) {
			ev.Result = audit.ResultDenied
			ev.ReasonCode = "not_found"
			_ = recordAudit(ctx, h.DB, r, ev)
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		ev.Result = audit.ResultFailure
		ev.ReasonCode = "query_failed"
		_ = recordAudit(ctx, h.DB, r, ev)
		writeSAASError(w, err)
		return
	}
	body, err := json.Marshal(data)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	var count int
	if m, ok := data.(map[string]any); ok {
		switch items := m["items"].(type) {
		case []any:
			count = len(items)
		case []map[string]any:
			count = len(items)
		}
	}
	ev := audit.Event{
		Category: audit.CategoryPlatformAccess, Action: "platform.content.read",
		ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TenantID: tenantID,
		WorkspaceID: meta.WorkspaceID, ProjectID: meta.ProjectID, TargetType: meta.TargetType, TargetID: meta.TargetID,
		Result: audit.ResultSuccess,
		Metadata: map[string]any{
			"route": r.Method + " " + r.URL.Path, "query_digest": r.URL.RawQuery,
			"result_count": count,
		},
	}
	if err := recordAudit(ctx, h.DB, r, ev); err != nil {
		// Fail closed: never write business content when audit fails.
		writeErrorCode(w, http.StatusServiceUnavailable, "audit_unavailable", "audit logging unavailable; request refused")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(append(body, '\n'))
}

func (h *Handler) platformWorkspaceInTenant(ctx context.Context, tenantID, workspaceID string) error {
	var ok bool
	if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM workspace WHERE id=$1::uuid AND tenant_id=$2::uuid)`, workspaceID, tenantID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return pgx.ErrNoRows
	}
	return nil
}

func (h *Handler) PlatformContentWorkspaces(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "workspace"}, func(ctx context.Context) (any, error) {
		rows, err := h.DB.Query(ctx, `SELECT id::text, name, slug, created_at, updated_at FROM workspace WHERE tenant_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, tenantID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, name, slug string
			var created, updated time.Time
			if err := rows.Scan(&id, &name, &slug, &created, &updated); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "name": name, "slug": slug, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentWorkspace(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "workspace", TargetID: wid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var id, name, slug string
		var description *string
		var created, updated time.Time
		if err := h.DB.QueryRow(ctx, `SELECT id::text, name, slug, description, created_at, updated_at FROM workspace WHERE id=$1::uuid`, wid).Scan(&id, &name, &slug, &description, &created, &updated); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "name": name, "slug": slug, "description": description, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)}, nil
	})
}

func (h *Handler) PlatformContentProjects(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "project"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, title, description, status, visibility, legacy_access, created_at FROM project WHERE workspace_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, title, status, visibility string
			var desc *string
			var legacy bool
			var created time.Time
			if err := rows.Scan(&id, &title, &desc, &status, &visibility, &legacy, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "title": title, "description": desc, "status": status, "visibility": visibility, "legacy_access": legacy, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentProject(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, pid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "pid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, ProjectID: pid, TargetType: "project", TargetID: pid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var id, title, status, visibility string
		var desc *string
		var legacy bool
		var created time.Time
		if err := h.DB.QueryRow(ctx, `SELECT id::text, title, description, status, visibility, legacy_access, created_at FROM project WHERE id=$1::uuid AND workspace_id=$2::uuid`, pid, wid).Scan(&id, &title, &desc, &status, &visibility, &legacy, &created); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "title": title, "description": desc, "status": status, "visibility": visibility, "legacy_access": legacy, "created_at": created.UTC().Format(time.RFC3339)}, nil
	})
}

func (h *Handler) PlatformContentIssues(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "issue"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `
			SELECT i.id::text, COALESCE(w.issue_prefix,''), i.number, i.title, i.description,
			       i.status, i.priority, COALESCE(i.project_id::text,''), i.created_at, i.updated_at
			FROM issue i JOIN workspace w ON w.id=i.workspace_id
			WHERE i.workspace_id=$1::uuid ORDER BY i.created_at DESC LIMIT 100
		`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, prefix, title, status, priority, projectID string
			var number int32
			var desc *string
			var created, updated time.Time
			if err := rows.Scan(&id, &prefix, &number, &title, &desc, &status, &priority, &projectID, &created, &updated); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "identifier": service.IssueIdentifier(prefix, number), "number": number, "title": title, "description": desc, "status": status, "priority": priority, "project_id": projectID, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentIssue(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, issueID := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "issueId")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "issue", TargetID: issueID}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var id, prefix, title, status, priority, projectID string
		var number int32
		var desc *string
		var created, updated time.Time
		if err := h.DB.QueryRow(ctx, `
			SELECT i.id::text, COALESCE(w.issue_prefix,''), i.number, i.title, i.description,
			       i.status, i.priority, COALESCE(i.project_id::text,''), i.created_at, i.updated_at
			FROM issue i JOIN workspace w ON w.id=i.workspace_id
			WHERE i.id=$1::uuid AND i.workspace_id=$2::uuid
		`, issueID, wid).Scan(&id, &prefix, &number, &title, &desc, &status, &priority, &projectID, &created, &updated); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "identifier": service.IssueIdentifier(prefix, number), "number": number, "title": title, "description": desc, "status": status, "priority": priority, "project_id": projectID, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)}, nil
	})
}

func (h *Handler) PlatformContentIssueComments(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, issueID := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "issueId")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "comment", TargetID: issueID}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var exists bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM issue WHERE id=$1::uuid AND workspace_id=$2::uuid)`, issueID, wid).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `
			SELECT c.id::text, c.author_type, COALESCE(c.author_id::text,''),
			       COALESCE(u.name, a.name, ''), c.content, c.created_at
			FROM comment c
			LEFT JOIN "user" u ON c.author_type IN ('member','user') AND u.id=c.author_id
			LEFT JOIN agent a ON c.author_type='agent' AND a.id=c.author_id
			WHERE c.issue_id=$1::uuid ORDER BY c.created_at ASC LIMIT 200
		`, issueID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, authorType, authorID, authorName, content string
			var created time.Time
			if err := rows.Scan(&id, &authorType, &authorID, &authorName, &content, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "author_type": authorType, "author_id": authorID, "author_name": authorName, "content": content, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentDocs(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "doc"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, title, revision, version_count, created_at, updated_at FROM doc WHERE workspace_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, title string
			var revision int64
			var versionCount int
			var created, updated time.Time
			if err := rows.Scan(&id, &title, &revision, &versionCount, &created, &updated); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "title": title, "revision": revision, "version_count": versionCount, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentDoc(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, docID := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "docId")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "doc", TargetID: docID}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var id, title, content string
		var revision int64
		var versionCount int
		var created, updated time.Time
		if err := h.DB.QueryRow(ctx, `SELECT id::text, title, content, revision, version_count, created_at, updated_at FROM doc WHERE id=$1::uuid AND workspace_id=$2::uuid`, docID, wid).Scan(&id, &title, &content, &revision, &versionCount, &created, &updated); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "title": title, "content": content, "revision": revision, "version_count": versionCount, "created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339)}, nil
	})
}

func (h *Handler) PlatformContentChatSessions(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "chat_session"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, agent_id::text, creator_id::text, title, execution_scope, execution_namespace, created_at FROM chat_session WHERE workspace_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, agentID, creatorID, title, scope, ns string
			var created time.Time
			if err := rows.Scan(&id, &agentID, &creatorID, &title, &scope, &ns, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "agent_id": agentID, "creator_id": creatorID, "title": title, "execution_scope": scope, "execution_namespace": ns, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentChatMessages(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, sid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "sid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "chat_message", TargetID: sid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM chat_session WHERE id=$1::uuid AND workspace_id=$2::uuid)`, sid, wid).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, role, content, created_at FROM chat_message WHERE chat_session_id=$1::uuid ORDER BY created_at ASC LIMIT 200`, sid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, role, content string
			var created time.Time
			if err := rows.Scan(&id, &role, &content, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "role": role, "content": content, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

// sanitizedAgentColumns is the allowlist for agent DTOs in the platform
// read-only namespace. Credentials (secrets, env, mcp config, runtime keys)
// are permanently absent.
const sanitizedAgentColumns = `a.id::text, a.name, a.description, a.workspace_id::text, a.scope_type, a.scope_id::text,
	a.lifecycle_status, a.model, a.runtime_mode, a.visibility, COALESCE(a.owner_id::text,''), COALESCE(a.manager_user_id::text,''),
	a.legacy_invocation, a.created_at`

func scanSanitizedAgent(row interface{ Scan(...any) error }) (map[string]any, error) {
	var id, name, description, wsID, scopeType, scopeID, lifecycle, model, runtimeMode, visibility, ownerID, managerID string
	var modelPtr, scopeIDPtr *string
	var legacy bool
	var created time.Time
	err := row.Scan(&id, &name, &description, &wsID, &scopeType, &scopeIDPtr, &lifecycle, &modelPtr, &runtimeMode, &visibility, &ownerID, &managerID, &legacy, &created)
	if err != nil {
		return nil, err
	}
	if scopeIDPtr != nil {
		scopeID = *scopeIDPtr
	}
	if modelPtr != nil {
		model = *modelPtr
	}
	_ = scopeType
	return map[string]any{
		"id": id, "name": name, "description": description, "workspace_id": wsID, "scope_type": scopeType, "scope_id": scopeID,
		"lifecycle_status": lifecycle, "model": model, "runtime_mode": runtimeMode, "visibility": visibility,
		"owner_id": ownerID, "manager_user_id": managerID, "legacy_invocation": legacy,
		"created_at": created.UTC().Format(time.RFC3339),
	}, nil
}

func (h *Handler) PlatformContentWorkspaceAgents(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "agent_config"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.workspace_id=$1::uuid ORDER BY a.created_at DESC LIMIT 100`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			a, err := scanSanitizedAgent(rows)
			if err != nil {
				return nil, err
			}
			items = append(items, a)
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentWorkspaceAgent(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "agent_config", TargetID: aid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		row := h.DB.QueryRow(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.id=$1::uuid AND a.workspace_id=$2::uuid`, aid, wid)
		return scanSanitizedAgent(row)
	})
}

func (h *Handler) PlatformContentAgentRuns(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "run", TargetID: aid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `
			SELECT id::text, status, COALESCE(error,''), COALESCE(failure_reason,''), COALESCE(stopped_reason,''),
			       execution_scope, execution_namespace, created_at, completed_at
			FROM agent_task_queue WHERE agent_id=$1::uuid AND workspace_id=$2::uuid ORDER BY created_at DESC LIMIT 100
		`, aid, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, status, errMsg, failureReason, stoppedReason, scope, ns string
			var created time.Time
			var completed *time.Time
			if err := rows.Scan(&id, &status, &errMsg, &failureReason, &stoppedReason, &scope, &ns, &created, &completed); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "status": status, "error": errMsg, "failure_reason": failureReason, "stopped_reason": stoppedReason, "execution_scope": scope, "execution_namespace": ns, "created_at": created.UTC().Format(time.RFC3339), "completed_at": tsPtr(completed)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentAgents(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tid")
	scope := r.URL.Query().Get("scope_type")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "agent_config"}, func(ctx context.Context) (any, error) {
		rows, err := h.DB.Query(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.tenant_id=$1::uuid AND ($2='' OR a.scope_type=$2) ORDER BY a.created_at DESC LIMIT 100`, tenantID, scope)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			a, err := scanSanitizedAgent(rows)
			if err != nil {
				return nil, err
			}
			items = append(items, a)
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentAgentByID(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "agent_config", TargetID: aid}, func(ctx context.Context) (any, error) {
		row := h.DB.QueryRow(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.id=$1::uuid AND a.tenant_id=$2::uuid`, aid, tenantID)
		return scanSanitizedAgent(row)
	})
}

func (h *Handler) PlatformContentAgentRunsAny(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "run", TargetID: aid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent WHERE id=$1::uuid AND tenant_id=$2::uuid)`, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `
			SELECT q.id::text, q.status, COALESCE(q.error,''), COALESCE(q.failure_reason,''), COALESCE(q.stopped_reason,''),
			       q.execution_scope, q.execution_namespace, q.result, q.created_at, q.completed_at
			FROM agent_task_queue q WHERE q.agent_id=$1::uuid ORDER BY q.created_at DESC LIMIT 100
		`, aid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, status, errMsg, failureReason, stoppedReason, scope, ns string
			var result []byte
			var created time.Time
			var completed *time.Time
			if err := rows.Scan(&id, &status, &errMsg, &failureReason, &stoppedReason, &scope, &ns, &result, &created, &completed); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "status": status, "error": errMsg, "failure_reason": failureReason, "stopped_reason": stoppedReason, "execution_scope": scope, "execution_namespace": ns, "result": json.RawMessage(result), "created_at": created.UTC().Format(time.RFC3339), "completed_at": tsPtr(completed)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentPersonalAgents(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tid")
	owner := r.URL.Query().Get("owner_user_id")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "personal_agent"}, func(ctx context.Context) (any, error) {
		rows, err := h.DB.Query(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.tenant_id=$1::uuid AND a.scope_type='personal' AND ($2='' OR a.scope_id=$2::uuid) ORDER BY a.created_at DESC LIMIT 100`, tenantID, owner)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			a, err := scanSanitizedAgent(rows)
			if err != nil {
				return nil, err
			}
			items = append(items, a)
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentPersonalAgent(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "personal_agent", TargetID: aid}, func(ctx context.Context) (any, error) {
		row := h.DB.QueryRow(ctx, `SELECT `+sanitizedAgentColumns+` FROM agent a WHERE a.id=$1::uuid AND a.tenant_id=$2::uuid AND a.scope_type='personal'`, aid, tenantID)
		return scanSanitizedAgent(row)
	})
}

func (h *Handler) PlatformContentPersonalAgentRuns(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "run", TargetID: aid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent WHERE id=$1::uuid AND tenant_id=$2::uuid AND scope_type='personal')`, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `
			SELECT q.id::text, q.status, COALESCE(q.error,''), COALESCE(q.failure_reason,''), COALESCE(q.stopped_reason,''),
			       q.execution_scope, q.execution_namespace, q.result, q.created_at, q.completed_at
			FROM agent_task_queue q WHERE q.agent_id=$1::uuid ORDER BY q.created_at DESC LIMIT 100
		`, aid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, status, errMsg, failureReason, stoppedReason, scope, ns string
			var result []byte
			var created time.Time
			var completed *time.Time
			if err := rows.Scan(&id, &status, &errMsg, &failureReason, &stoppedReason, &scope, &ns, &result, &created, &completed); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "status": status, "error": errMsg, "failure_reason": failureReason, "stopped_reason": stoppedReason, "execution_scope": scope, "execution_namespace": ns, "result": json.RawMessage(result), "created_at": created.UTC().Format(time.RFC3339), "completed_at": tsPtr(completed)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentPersonalAgentChatSessions(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "chat_session", TargetID: aid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent WHERE id=$1::uuid AND tenant_id=$2::uuid AND scope_type='personal')`, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, creator_id::text, title, execution_scope, execution_namespace, created_at FROM chat_session WHERE agent_id=$1::uuid ORDER BY created_at DESC LIMIT 100`, aid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, creator, title, scope, ns string
			var created time.Time
			if err := rows.Scan(&id, &creator, &title, &scope, &ns, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "creator_id": creator, "title": title, "execution_scope": scope, "execution_namespace": ns, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentPersonalAgentChatMessages(w http.ResponseWriter, r *http.Request) {
	tenantID, aid, sid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid"), chi.URLParam(r, "sid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "chat_message", TargetID: sid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM chat_session cs JOIN agent a ON a.id=cs.agent_id WHERE cs.id=$1::uuid AND cs.agent_id=$2::uuid AND a.tenant_id=$3::uuid AND a.scope_type='personal')`, sid, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, role, content, created_at FROM chat_message WHERE chat_session_id=$1::uuid ORDER BY created_at ASC LIMIT 200`, sid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, role, content string
			var created time.Time
			if err := rows.Scan(&id, &role, &content, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "role": role, "content": content, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func (h *Handler) PlatformContentAttachmentMeta(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, attID := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "attachmentId")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "attachment", TargetID: attID}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var id, filename, contentType, url string
		var size int64
		var uploaderType, uploaderID string
		var created time.Time
		if err := h.DB.QueryRow(ctx, `SELECT id::text, filename, content_type, url, size_bytes, uploader_type, uploader_id::text, created_at FROM attachment WHERE id=$1::uuid AND workspace_id=$2::uuid`, attID, wid).Scan(&id, &filename, &contentType, &url, &size, &uploaderType, &uploaderID, &created); err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "filename": filename, "content_type": contentType, "size_bytes": size, "uploader_type": uploaderType, "uploader_id": uploaderID, "created_at": created.UTC().Format(time.RFC3339)}, nil
	})
}

func (h *Handler) PlatformContentAttachmentDownload(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tenantID, wid, attID := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "attachmentId")
	if actor.PlatformAdmin {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
	}
	var att db.Attachment
	err := h.DB.QueryRow(ctx, `
		SELECT id, workspace_id, issue_id, comment_id, uploader_type, uploader_id, filename, url, content_type, size_bytes, created_at
		FROM attachment WHERE id=$1::uuid AND workspace_id=$2::uuid
	`, attID, wid).Scan(&att.ID, &att.WorkspaceID, &att.IssueID, &att.CommentID, &att.UploaderType, &att.UploaderID, &att.Filename, &att.Url, &att.ContentType, &att.SizeBytes, &att.CreatedAt)
	if err != nil {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	ev := audit.Event{
		Category: audit.CategoryPlatformAccess, Action: "platform.content.read",
		ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TenantID: tenantID, WorkspaceID: wid,
		TargetType: "attachment", TargetID: attID, Result: audit.ResultSuccess,
		Metadata: map[string]any{"route": r.Method + " " + r.URL.Path, "download": true},
	}
	if err := recordAudit(ctx, h.DB, r, ev); err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "audit_unavailable", "audit logging unavailable; request refused")
		return
	}
	if h.Storage == nil {
		writeFeatureDisabled(w, "storage_not_configured", "storage not configured")
		return
	}
	h.proxyAttachmentDownload(w, r, att, h.Storage.KeyFromURL(att.Url), true)
}

func (h *Handler) PlatformContentAttachmentAny(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requirePlatformAdmin(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tenantID, attID := chi.URLParam(r, "tid"), chi.URLParam(r, "attachmentId")
	var wid, url string
	var filename, contentType string
	var size int64
	err := h.DB.QueryRow(ctx, `
		SELECT a.workspace_id::text, a.url, a.filename, a.content_type, a.size_bytes
		FROM attachment a JOIN workspace w ON w.id=a.workspace_id
		WHERE a.id=$1::uuid AND w.tenant_id=$2::uuid
	`, attID, tenantID).Scan(&wid, &url, &filename, &contentType, &size)
	if err != nil {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	var att db.Attachment
	err = h.DB.QueryRow(ctx, `
		SELECT id, workspace_id, issue_id, comment_id, uploader_type, uploader_id, filename, url, content_type, size_bytes, created_at
		FROM attachment WHERE id=$1::uuid
	`, attID).Scan(&att.ID, &att.WorkspaceID, &att.IssueID, &att.CommentID, &att.UploaderType, &att.UploaderID, &att.Filename, &att.Url, &att.ContentType, &att.SizeBytes, &att.CreatedAt)
	if err != nil {
		writeSAASError(w, authz.ErrNotFound)
		return
	}
	ev := audit.Event{Category: audit.CategoryPlatformAccess, Action: "platform.content.read", ActorType: audit.ActorPlatformAdmin, ActorID: actor.UserID, TenantID: tenantID, WorkspaceID: wid, TargetType: "attachment", TargetID: attID, Result: audit.ResultSuccess, Metadata: map[string]any{"route": r.Method + " " + r.URL.Path, "download": true}}
	if err := recordAudit(ctx, h.DB, r, ev); err != nil {
		writeErrorCode(w, http.StatusServiceUnavailable, "audit_unavailable", "audit logging unavailable; request refused")
		return
	}
	if h.Storage == nil {
		writeFeatureDisabled(w, "storage_not_configured", "storage not configured")
		return
	}
	h.proxyAttachmentDownload(w, r, att, h.Storage.KeyFromURL(url), true)
}

// PlatformContentSearch performs a tenant-scoped read-only search.
func (h *Handler) PlatformContentSearch(w http.ResponseWriter, r *http.Request) {
	tenantID := chi.URLParam(r, "tid")
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "search"}, func(ctx context.Context) (any, error) {
		if query == "" {
			return map[string]any{"items": []any{}, "next_cursor": nil}, nil
		}
		like := "%" + query + "%"
		items := []map[string]any{}
		type q struct {
			typ, sql string
		}
		queries := []q{
			{"issue", `SELECT i.id::text, w.id::text, i.title, COALESCE(i.description,''), COALESCE(w.issue_prefix,''), i.number FROM issue i JOIN workspace w ON w.id=i.workspace_id WHERE w.tenant_id=$1::uuid AND (i.title ILIKE $2 OR COALESCE(i.description,'') ILIKE $2) LIMIT 20`},
			{"project", `SELECT p.id::text, p.workspace_id::text, p.title, COALESCE(p.description,''), ''::text, 0 FROM project p JOIN workspace w ON w.id=p.workspace_id WHERE w.tenant_id=$1::uuid AND (p.title ILIKE $2 OR COALESCE(p.description,'') ILIKE $2) LIMIT 20`},
			{"doc", `SELECT d.id::text, d.workspace_id::text, d.title, COALESCE(d.content,''), ''::text, 0 FROM doc d JOIN workspace w ON w.id=d.workspace_id WHERE w.tenant_id=$1::uuid AND (d.title ILIKE $2 OR d.content ILIKE $2) LIMIT 20`},
		}
		for _, qq := range queries {
			rows, err := h.DB.Query(ctx, qq.sql, tenantID, like)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id, workspaceID, title, snippet, prefix string
				var number int32
				if err := rows.Scan(&id, &workspaceID, &title, &snippet, &prefix, &number); err != nil {
					rows.Close()
					return nil, err
				}
				item := map[string]any{"type": qq.typ, "id": id, "title": title, "workspace_id": workspaceID, "snippet": snippet}
				if qq.typ == "issue" {
					item["identifier"] = service.IssueIdentifier(prefix, number)
				}
				items = append(items, item)
			}
			rows.Close()
		}
		return map[string]any{"items": items, "next_cursor": nil}, nil
	})
}

// PlatformContentAttachments lists attachment metadata for a workspace
// (read-only). URLs and credentials are never included.
func (h *Handler) PlatformContentAttachments(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "attachment"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `
			SELECT id::text, filename, content_type, size_bytes, COALESCE(issue_id::text,''),
			       COALESCE(comment_id::text,''), uploader_type, created_at
			FROM attachment WHERE workspace_id=$1::uuid ORDER BY created_at DESC LIMIT 100
		`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, filename, contentType, issueID, commentID, uploaderType string
			var size int64
			var created time.Time
			if err := rows.Scan(&id, &filename, &contentType, &size, &issueID, &commentID, &uploaderType, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{
				"id": id, "filename": filename, "content_type": contentType,
				"size": size, "size_bytes": size, "issue_id": issueID,
				"comment_id": commentID, "uploader_type": uploaderType,
				"created_at": created.UTC().Format(time.RFC3339),
			})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

// PlatformContentAutopilots lists workspace autopilot configurations in the
// read-only namespace (metadata only, no credentials).
func (h *Handler) PlatformContentAutopilots(w http.ResponseWriter, r *http.Request) {
	tenantID, wid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "autopilot"}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		rows, err := h.DB.Query(ctx, `
			SELECT id::text, title, COALESCE(description,''), status, execution_mode,
			       COALESCE(assignee_type,''), COALESCE(assignee_id::text,''), COALESCE(project_id::text,''),
			       COALESCE(pause_reason,''), created_at, updated_at
			FROM autopilot WHERE workspace_id=$1::uuid ORDER BY created_at DESC LIMIT 100
		`, wid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, title, desc, status, mode, assigneeType, assigneeID, projectID, pauseReason string
			var created, updated time.Time
			if err := rows.Scan(&id, &title, &desc, &status, &mode, &assigneeType, &assigneeID, &projectID, &pauseReason, &created, &updated); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{
				"id": id, "title": title, "description": desc, "status": status,
				"execution_mode": mode, "assignee_type": assigneeType, "assignee_id": assigneeID,
				"project_id": projectID, "pause_reason": pauseReason,
				"created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339),
			})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

// PlatformContentAutopilotRuns lists runs of one autopilot in a workspace.
func (h *Handler) PlatformContentAutopilotRuns(w http.ResponseWriter, r *http.Request) {
	tenantID, wid, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "wid"), chi.URLParam(r, "autopilotId")
	h.platformRead(w, r, tenantID, platformAuditMeta{WorkspaceID: wid, TargetType: "run", TargetID: aid}, func(ctx context.Context) (any, error) {
		if err := h.platformWorkspaceInTenant(ctx, tenantID, wid); err != nil {
			return nil, err
		}
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM autopilot WHERE id=$1::uuid AND workspace_id=$2::uuid)`, aid, wid).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `
			SELECT id::text, status, COALESCE(failure_reason,''), COALESCE(reason_code,''),
			       source, triggered_at, completed_at, created_at
			FROM autopilot_run WHERE autopilot_id=$1::uuid ORDER BY created_at DESC LIMIT 100
		`, aid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, status, failureReason, reasonCode, source string
			var triggeredAt, created time.Time
			var completed *time.Time
			if err := rows.Scan(&id, &status, &failureReason, &reasonCode, &source, &triggeredAt, &completed, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{
				"id": id, "status": status, "error": failureReason, "failure_reason": failureReason,
				"reason_code": reasonCode, "summary": reasonCode, "source": source,
				"started_at": triggeredAt.UTC().Format(time.RFC3339), "completed_at": tsPtr(completed),
				"created_at": created.UTC().Format(time.RFC3339),
			})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

// PlatformContentAgentChatSessions lists chat sessions of one tenant agent.
func (h *Handler) PlatformContentAgentChatSessions(w http.ResponseWriter, r *http.Request) {
	tenantID, aid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "chat_session", TargetID: aid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM agent WHERE id=$1::uuid AND tenant_id=$2::uuid)`, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `
			SELECT id::text, COALESCE(title,''), COALESCE(creator_id::text,''), agent_id::text,
			       created_at, updated_at
			FROM chat_session WHERE agent_id=$1::uuid ORDER BY created_at DESC LIMIT 100
		`, aid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, title, creatorID, agentID string
			var created, updated time.Time
			if err := rows.Scan(&id, &title, &creatorID, &agentID, &created, &updated); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{
				"id": id, "title": title, "creator_id": creatorID, "agent_id": agentID,
				"created_at": created.UTC().Format(time.RFC3339), "updated_at": updated.UTC().Format(time.RFC3339),
			})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

// PlatformContentAgentChatMessages lists messages of one tenant agent session.
func (h *Handler) PlatformContentAgentChatMessages(w http.ResponseWriter, r *http.Request) {
	tenantID, aid, sid := chi.URLParam(r, "tid"), chi.URLParam(r, "aid"), chi.URLParam(r, "sid")
	h.platformRead(w, r, tenantID, platformAuditMeta{TargetType: "chat_message", TargetID: sid}, func(ctx context.Context) (any, error) {
		var ok bool
		if err := h.DB.QueryRow(ctx, `
			SELECT EXISTS(SELECT 1 FROM chat_session cs JOIN agent a ON a.id=cs.agent_id
			              WHERE cs.id=$1::uuid AND cs.agent_id=$2::uuid AND a.tenant_id=$3::uuid)
		`, sid, aid, tenantID).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			return nil, pgx.ErrNoRows
		}
		rows, err := h.DB.Query(ctx, `SELECT id::text, role, content, created_at FROM chat_message WHERE chat_session_id=$1::uuid ORDER BY created_at ASC LIMIT 200`, sid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, role, content string
			var created time.Time
			if err := rows.Scan(&id, &role, &content, &created); err != nil {
				return nil, err
			}
			items = append(items, map[string]any{"id": id, "role": role, "content": content, "created_at": created.UTC().Format(time.RFC3339)})
		}
		return map[string]any{"items": items, "next_cursor": nil}, rows.Err()
	})
}

func getenv(key string) string { return os.Getenv(key) }
