package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/tenantgov"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// listMyTenantInvitations returns pending, unexpired enterprise invitations
// addressed to the signed-in user (design §6.2C).
func (h *Handler) listMyTenantInvitations(ctx context.Context, user db.User) ([]map[string]any, error) {
	rows, err := h.DB.Query(ctx, `
		SELECT ti.id::text, ti.tenant_id::text, t.name, COALESCE(ti.inviter_id::text,''),
		       ti.invitee_email, ti.role, ti.status, ti.expires_at, ti.accepted_at,
		       COALESCE(ti.accepted_by::text,''), ti.created_at
		FROM tenant_invitation ti
		JOIN tenant t ON t.id = ti.tenant_id
		WHERE ti.status='pending'
		  AND ti.expires_at > now()
		  AND (lower(ti.invitee_email)=lower($1) OR ti.invitee_user_id=$2::uuid)
		ORDER BY ti.created_at DESC
	`, user.Email, uuidToString(user.ID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id, tid, tenantName, inviterID, inviteeEmail, role, status, acceptedBy string
		var expires time.Time
		var acceptedAt *time.Time
		var created time.Time
		if err := rows.Scan(&id, &tid, &tenantName, &inviterID, &inviteeEmail, &role, &status, &expires, &acceptedAt, &acceptedBy, &created); err != nil {
			return nil, err
		}
		items = append(items, map[string]any{
			"id": id, "tenant_id": tid, "tenant_name": tenantName, "inviter_id": inviterID,
			"invitee_email": inviteeEmail, "role": role, "status": status,
			"expires_at": expires.UTC().Format(time.RFC3339), "accepted_at": tsPtr(acceptedAt),
			"accepted_by": acceptedBy, "created_at": created.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// acceptTenantInvitation handles POST /api/invitations/{id}/accept for an
// enterprise invitation: target-account check, expiry, restricted-guest guard,
// membership upsert, pending_admin first-admin activation in the same tx, and
// audit.
func (h *Handler) acceptTenantInvitation(w http.ResponseWriter, r *http.Request, userID string, invitationUUID pgtype.UUID) {
	if !tenantSaaSEnabled() {
		writeError(w, http.StatusNotFound, "invitation not found")
		return
	}
	ctx := r.Context()
	user, err := h.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	defer tx.Rollback(ctx)

	var tenantID, inviteeEmail, role, status, inviterID, tenantName, tenantStatus string
	var inviteeUserID pgtype.UUID
	var expires, created time.Time
	err = tx.QueryRow(ctx, `
		SELECT ti.tenant_id::text, ti.invitee_email, ti.invitee_user_id, ti.role, ti.status,
		       ti.expires_at, ti.created_at, COALESCE(ti.inviter_id::text,''), t.name, t.status
		FROM tenant_invitation ti JOIN tenant t ON t.id = ti.tenant_id
		WHERE ti.id=$1::uuid
		FOR UPDATE OF ti
	`, invitationUUID).Scan(&tenantID, &inviteeEmail, &inviteeUserID, &role, &status, &expires, &created, &inviterID, &tenantName, &tenantStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "invitation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	same := sameInvitee(userID, user.Email, inviteeEmail, inviteeUserID)
	expired := expires.Before(time.Now())
	membershipExists := false
	if same && status == "accepted" {
		_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid)`, tenantID, userID).Scan(&membershipExists)
	}
	pre := tenantgov.DecideInvitationAccept(tenantgov.InvitationFacts{
		SameInvitee:      same,
		InvitationStatus: status,
		MembershipExists: membershipExists,
		Expired:          expired,
		TenantStatus:     tenantStatus,
		InvitationRole:   role,
	})
	if !pre.Allow || pre.Idempotent {
		if pre.PersistExpired {
			_, _ = tx.Exec(ctx, `UPDATE tenant_invitation SET status='expired', updated_at=now() WHERE id=$1::uuid AND status='pending'`, invitationUUID)
			_ = tx.Commit(ctx)
		}
		if pre.Idempotent {
			_ = tx.Commit(ctx)
			writeJSON(w, http.StatusOK, map[string]any{
				"status": "accepted", "tenant_id": tenantID, "tenant_name": tenantName,
				"role": role, "user_id": userID, "idempotent": true,
			})
			return
		}
		writeSAASError(w, tenantGovError(pre.Decision))
		return
	}

	var tmRole, tmStatus string
	tmErr := tx.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid FOR UPDATE`, tenantID, userID).Scan(&tmRole, &tmStatus)
	if tmErr != nil && !errors.Is(tmErr, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	// A migrated restricted guest stays restricted until a tenant admin (or
	// platform admin) confirms promotion in the migration conflict report.
	d := tenantgov.DecideInvitationAccept(tenantgov.InvitationFacts{
		SameInvitee:      same,
		InvitationStatus: status,
		MembershipExists: membershipExists,
		Expired:          expired,
		TenantStatus:     tenantStatus,
		MembershipFound:  tmErr == nil,
		MembershipRole:   tmRole,
		MembershipStatus: tmStatus,
		InvitationRole:   role,
	})
	if !d.Allow {
		writeSAASError(w, tenantGovError(d.Decision))
		return
	}
	if tmErr == nil {
		if _, err := tx.Exec(ctx, `
			UPDATE tenant_membership
			SET role=$3, status='active', joined_at=COALESCE(joined_at, now()), left_at=NULL,
			    invited_by=COALESCE(NULLIF($4,'')::uuid, invited_by), updated_at=now()
			WHERE tenant_id=$1::uuid AND user_id=$2::uuid
		`, tenantID, userID, role, inviterID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to accept invitation")
			return
		}
	} else {
		if _, err := tx.Exec(ctx, `
			INSERT INTO tenant_membership (tenant_id, user_id, role, status, invited_by, joined_at)
			VALUES ($1::uuid, $2::uuid, $3, 'active', NULLIF($4,'')::uuid, now())
		`, tenantID, userID, role, inviterID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to accept invitation")
			return
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tenant_invitation SET status='accepted', accepted_by=$2::uuid, accepted_at=now(), updated_at=now()
		WHERE id=$1::uuid AND status='pending'
	`, invitationUUID, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	// Accepting the first admin invitation of a pending_admin tenant activates
	// that tenant in the same transaction.
	if d.ActivateTenant {
		if _, err := tx.Exec(ctx, `
			UPDATE tenant SET status='active', activated_at=COALESCE(activated_at, now()), updated_at=now()
			WHERE id=$1::uuid AND status='pending_admin'
		`, tenantID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to accept invitation")
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{
			TenantID: tenantID, Category: audit.CategoryTenant, Action: "tenant.activated",
			ActorType: audit.ActorUser, ActorID: userID, TargetType: "tenant", TargetID: tenantID,
			Metadata: map[string]any{"via": "admin_invitation_accept", "invitation_id": uuidToString(invitationUUID)},
		})
		tenantStatus = "active"
	}
	if err := bumpUserAuthzEpoch(ctx, tx, userID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{
		TenantID: tenantID, Category: audit.CategoryMember, Action: "tenant.member.joined",
		ActorType: audit.ActorUser, ActorID: userID, TargetType: "user", TargetID: userID,
		Metadata: map[string]any{"via": "tenant_invitation", "invitation_id": uuidToString(invitationUUID), "role": role},
	})
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "accepted", "tenant_id": tenantID, "tenant_name": tenantName,
		"tenant_status": tenantStatus, "role": role, "user_id": userID,
	})
}

// declineTenantInvitation handles POST /api/invitations/{id}/decline for an
// enterprise invitation.
func (h *Handler) declineTenantInvitation(w http.ResponseWriter, r *http.Request, userID string, invitationUUID pgtype.UUID) {
	if !tenantSaaSEnabled() {
		writeError(w, http.StatusNotFound, "invitation not found")
		return
	}
	ctx := r.Context()
	user, err := h.Queries.GetUser(ctx, parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to decline invitation")
		return
	}
	defer tx.Rollback(ctx)
	var tenantID, inviteeEmail, status string
	var inviteeUserID pgtype.UUID
	err = tx.QueryRow(ctx, `
		SELECT tenant_id::text, invitee_email, invitee_user_id, status
		FROM tenant_invitation WHERE id=$1::uuid FOR UPDATE
	`, invitationUUID).Scan(&tenantID, &inviteeEmail, &inviteeUserID, &status)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "invitation not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to decline invitation")
		return
	}
	if d := tenantgov.DecideInvitationDecline(sameInvitee(userID, user.Email, inviteeEmail, inviteeUserID)); !d.Allow {
		writeSAASError(w, tenantGovError(d))
		return
	}
	if status == "pending" {
		if _, err := tx.Exec(ctx, `UPDATE tenant_invitation SET status='declined', updated_at=now() WHERE id=$1::uuid AND status='pending'`, invitationUUID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to decline invitation")
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{
			TenantID: tenantID, Category: audit.CategoryMember, Action: "tenant.invitation.declined",
			ActorType: audit.ActorUser, ActorID: userID, TargetType: "tenant_invitation", TargetID: uuidToString(invitationUUID),
		})
		if err := tx.Commit(ctx); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to decline invitation")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func sameInvitee(userID, userEmail, inviteeEmail string, inviteeUserID pgtype.UUID) bool {
	if inviteeUserID.Valid && uuidToString(inviteeUserID) == userID {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(userEmail), strings.TrimSpace(inviteeEmail))
}
