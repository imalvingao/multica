package handler

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/notify"
	"github.com/multica-ai/multica/server/internal/verification"
)

func (h *Handler) verificationService() *verification.Service {
	if h.VerificationService != nil {
		return h.VerificationService
	}
	return verification.New(h.pool(), notify.NewDispatcher())
}

func applicationJSON(t tenantRow) map[string]any {
	return map[string]any{
		"id": t.ID, "company_name": t.Name, "name": t.Name, "status": t.Status,
		"contact_name": t.ContactName, "contact_email": t.ContactEmail, "contact_phone": t.ContactPhone,
		"contact_title": t.ContactTitle, "note": t.ApplicationNote,
		"email_verified": t.EmailVerifiedAt != nil, "phone_verified": t.PhoneVerifiedAt != nil,
		"email_verified_at": t.EmailVerifiedAt, "phone_verified_at": t.PhoneVerifiedAt,
		"review_note": t.ReviewNote, "submitted_at": t.SubmittedAt, "created_at": t.CreatedAt, "updated_at": t.UpdatedAt,
	}
}

func (h *Handler) requireOnboardingCaller(w http.ResponseWriter, r *http.Request) (authz.Actor, bool) {
	if !onboardingEnabled() {
		writeSAASError(w, authz.ErrNotFound)
		return authz.Actor{}, false
	}
	if !tenantModeIsTenant() {
		writeSAASError(w, authz.ErrTenantModeUnavail)
		return authz.Actor{}, false
	}
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, false
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrForbidden)
		return authz.Actor{}, false
	}
	return actor, true
}

// CreateOnboardingApplication starts a self-service tenant application.
func (h *Handler) CreateOnboardingApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		CompanyName  string `json:"company_name"`
		ContactName  string `json:"contact_name"`
		ContactEmail string `json:"contact_email"`
		ContactPhone string `json:"contact_phone"`
		ContactTitle string `json:"contact_title"`
		Note         string `json:"note"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	req.CompanyName = strings.TrimSpace(req.CompanyName)
	req.ContactName = strings.TrimSpace(req.ContactName)
	req.ContactEmail = strings.ToLower(strings.TrimSpace(req.ContactEmail))
	req.ContactPhone = normalizePhone(req.ContactPhone)
	if req.CompanyName == "" || req.ContactName == "" || req.ContactEmail == "" || req.ContactPhone == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := verification.NormalizeTarget("email", req.ContactEmail); err != nil {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := verification.NormalizeTarget("phone", req.ContactPhone); err != nil {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	ctx := r.Context()
	var existing string
	err := h.DB.QueryRow(ctx, `
		SELECT id::text FROM tenant WHERE source='self_service' AND applicant_user_id=$1::uuid
		  AND status IN ('pending_verification','pending_review') ORDER BY created_at DESC LIMIT 1
	`, actor.UserID).Scan(&existing)
	if err == nil {
		writeSAASError(w, authz.ErrConflict)
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeSAASError(w, err)
		return
	}
	var pendingEmail int
	_ = h.DB.QueryRow(ctx, `
		SELECT count(*) FROM tenant WHERE source='self_service' AND lower(contact_email)=$1
		  AND status IN ('pending_verification','pending_review')
	`, req.ContactEmail).Scan(&pendingEmail)
	if pendingEmail > 0 {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO tenant (name, status, source, applicant_user_id, contact_name, contact_email, contact_phone, contact_title, application_note, submitted_at)
		VALUES ($1, 'pending_verification', 'self_service', $2::uuid, $3, $4, $5, $6, $7, now())
		RETURNING id::text
	`, req.CompanyName, actor.UserID, req.ContactName, req.ContactEmail, req.ContactPhone, strings.TrimSpace(req.ContactTitle), strings.TrimSpace(req.Note)).Scan(&id); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: id, Category: audit.CategoryTenant, Action: "tenant.application.submitted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: id, Metadata: map[string]any{"company_name": req.CompanyName}})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	t, _ := h.getTenantRow(ctx, id)
	writeJSON(w, http.StatusCreated, map[string]any{"application": applicationJSON(t)})
}

func normalizePhone(phone string) string {
	return strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(strings.TrimSpace(phone))
}

func (h *Handler) loadOwnApplication(ctx context.Context, actor authz.Actor, id string) (tenantRow, error) {
	t, err := h.getTenantRow(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return t, authz.ErrNotFound
		}
		return t, err
	}
	if t.Source != authz.TenantSourceSelfService || t.ApplicantUserID == nil || *t.ApplicantUserID != actor.UserID {
		return t, authz.ErrNotFound
	}
	return t, nil
}

// GetMyOnboardingApplication returns the caller's latest application.
func (h *Handler) GetMyOnboardingApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	var id string
	err := h.DB.QueryRow(ctx, `
		SELECT id::text FROM tenant WHERE source='self_service' AND applicant_user_id=$1::uuid ORDER BY created_at DESC LIMIT 1
	`, actor.UserID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"application": nil})
		return
	} else if err != nil {
		writeSAASError(w, err)
		return
	}
	t, err := h.loadOwnApplication(ctx, actor, id)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	history, _ := audit.List(ctx, h.pool(), audit.Filter{TenantID: id, ActionLike: "tenant.application.%"})
	if history == nil {
		history = []audit.Row{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(t), "history": history})
}

// GetOnboardingApplication returns one application for its applicant.
func (h *Handler) GetOnboardingApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	t, err := h.loadOwnApplication(r.Context(), actor, chi.URLParam(r, "id"))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(t)})
}

// PatchOnboardingApplication updates application fields, resets verification
// for changed channels and handles re-submission after rejection.
func (h *Handler) PatchOnboardingApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		CompanyName  *string `json:"company_name"`
		ContactName  *string `json:"contact_name"`
		ContactEmail *string `json:"contact_email"`
		ContactPhone *string `json:"contact_phone"`
		ContactTitle *string `json:"contact_title"`
		Note         *string `json:"note"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	ctx := r.Context()
	t, err := h.loadOwnApplication(ctx, actor, chi.URLParam(r, "id"))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if t.Status != authz.TenantPendingVerification && t.Status != authz.TenantRejected {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	name := t.Name
	if req.CompanyName != nil && strings.TrimSpace(*req.CompanyName) != "" {
		name = strings.TrimSpace(*req.CompanyName)
	}
	contactName := tenantDerefStr(t.ContactName)
	if req.ContactName != nil {
		contactName = strings.TrimSpace(*req.ContactName)
	}
	email := strings.ToLower(strings.TrimSpace(tenantDerefStr(t.ContactEmail)))
	if req.ContactEmail != nil {
		email = strings.ToLower(strings.TrimSpace(*req.ContactEmail))
	}
	phone := normalizePhone(tenantDerefStr(t.ContactPhone))
	if req.ContactPhone != nil {
		phone = normalizePhone(*req.ContactPhone)
	}
	title := tenantDerefStr(t.ContactTitle)
	if req.ContactTitle != nil {
		title = strings.TrimSpace(*req.ContactTitle)
	}
	note := tenantDerefStr(t.ApplicationNote)
	if req.Note != nil {
		note = strings.TrimSpace(*req.Note)
	}
	if name == "" || contactName == "" || email == "" || phone == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := verification.NormalizeTarget("email", email); err != nil {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	if _, err := verification.NormalizeTarget("phone", phone); err != nil {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	emailChanged := email != strings.ToLower(strings.TrimSpace(tenantDerefStr(t.ContactEmail)))
	phoneChanged := phone != normalizePhone(tenantDerefStr(t.ContactPhone))
	status := t.Status
	if t.Status == authz.TenantRejected {
		// Resubmission returns to verification unless both channels remain valid.
		status = authz.TenantPendingVerification
	}
	ctx2 := r.Context()
	tx, err := h.TxStarter.Begin(ctx2)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx2)
	if _, err := tx.Exec(ctx2, `
		UPDATE tenant SET
			name=$2, contact_name=$3, contact_email=$4, contact_phone=$5, contact_title=$6, application_note=$7,
			status=$8,
			email_verified_at = CASE WHEN $9 THEN NULL ELSE email_verified_at END,
			verified_email = CASE WHEN $9 THEN NULL ELSE verified_email END,
			phone_verified_at = CASE WHEN $10 THEN NULL ELSE phone_verified_at END,
			verified_phone = CASE WHEN $10 THEN NULL ELSE verified_phone END,
			updated_at=now()
		WHERE id=$1::uuid
	`, t.ID, name, contactName, email, phone, title, note, status, emailChanged, phoneChanged); err != nil {
		writeSAASError(w, err)
		return
	}
	action := "tenant.application.updated"
	if t.Status == authz.TenantRejected {
		action = "tenant.application.resubmitted"
	}
	_ = recordAudit(ctx2, tx, r, audit.Event{TenantID: t.ID, Category: audit.CategoryTenant, Action: action, ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: t.ID})
	// If resubmitted and both channels are still verified, enter review.
	if t.Status == authz.TenantRejected {
		var bothVerified bool
		_ = tx.QueryRow(ctx2, `SELECT email_verified_at IS NOT NULL AND phone_verified_at IS NOT NULL AND verified_email=$2 AND verified_phone=$3 FROM tenant WHERE id=$1::uuid`, t.ID, email, phone).Scan(&bothVerified)
		if bothVerified {
			_, _ = tx.Exec(ctx2, `UPDATE tenant SET status='pending_review', submitted_at=now(), updated_at=now() WHERE id=$1::uuid`, t.ID)
		}
	}
	if err := tx.Commit(ctx2); err != nil {
		writeSAASError(w, err)
		return
	}
	updated, _ := h.getTenantRow(ctx2, t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(updated)})
}

func tenantDerefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// SendOnboardingVerification sends an email or SMS verification code to the
// application's contact target.
func (h *Handler) SendOnboardingVerification(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		Channel string `json:"channel"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Channel != "email" && req.Channel != "phone" {
		writeSAASError(w, verification.ErrBadChannel)
		return
	}
	ctx := r.Context()
	t, err := h.loadOwnApplication(ctx, actor, chi.URLParam(r, "id"))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if t.Status == authz.TenantRejected {
		// allow resend only after editing? reject sends is confusing; permit for pending states.
		writeSAASError(w, authz.ErrConflict)
		return
	}
	var target, purpose string
	if req.Channel == "email" {
		target = tenantDerefStr(t.ContactEmail)
		purpose = verification.PurposeTenantApplyEmail
	} else {
		target = tenantDerefStr(t.ContactPhone)
		purpose = verification.PurposeTenantApplyPhone
	}
	if target == "" {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	res, err := h.verificationService().Send(ctx, req.Channel, target, purpose, requestID(r))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mode": res.Mode, "target_masked": res.TargetMasked, "expires_in": res.ExpiresIn, "next_send_at": res.NextSendAt,
	})
}

// VerifyOnboardingChannel redeems a channel code; both channels verified moves
// the application into pending_review.
func (h *Handler) VerifyOnboardingChannel(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	var req struct {
		Channel string `json:"channel"`
		Code    string `json:"code"`
	}
	if err := decodeJSONBody(r, &req); err != nil {
		writeSAASError(w, err)
		return
	}
	if req.Channel != "email" && req.Channel != "phone" {
		writeSAASError(w, verification.ErrBadChannel)
		return
	}
	ctx := r.Context()
	t, err := h.loadOwnApplication(ctx, actor, chi.URLParam(r, "id"))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if t.Status == authz.TenantActive || t.Status == authz.TenantSuspended || t.Status == authz.TenantPendingReview {
		writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(t)})
		return
	}
	var target, purpose, verifyColumn string
	if req.Channel == "email" {
		target = tenantDerefStr(t.ContactEmail)
		purpose = verification.PurposeTenantApplyEmail
		verifyColumn = "email_verified_at"
	} else {
		target = tenantDerefStr(t.ContactPhone)
		purpose = verification.PurposeTenantApplyPhone
		verifyColumn = "phone_verified_at"
	}
	if err := h.verificationService().Verify(ctx, req.Channel, target, purpose, req.Code, requestID(r)); err != nil {
		writeSAASError(w, err)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if req.Channel == "email" {
		if _, err := tx.Exec(ctx, `UPDATE tenant SET email_verified_at=now(), verified_email=$2, updated_at=now() WHERE id=$1::uuid`, t.ID, target); err != nil {
			writeSAASError(w, err)
			return
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE tenant SET phone_verified_at=now(), verified_phone=$2, updated_at=now() WHERE id=$1::uuid`, t.ID, target); err != nil {
			writeSAASError(w, err)
			return
		}
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: t.ID, Category: audit.CategoryVerification, Action: "verification.verified", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: t.ID, Metadata: map[string]any{"channel": req.Channel, "purpose": purpose}})
	var both bool
	if err := tx.QueryRow(ctx, `
		SELECT email_verified_at IS NOT NULL AND phone_verified_at IS NOT NULL
		  AND COALESCE(verified_email,'') = $2 AND COALESCE(verified_phone,'') = $3
		FROM tenant WHERE id=$1::uuid
	`, t.ID, strings.ToLower(strings.TrimSpace(tenantDerefStr(t.ContactEmail))), normalizePhone(tenantDerefStr(t.ContactPhone))).Scan(&both); err != nil {
		writeSAASError(w, err)
		return
	}
	if both {
		if _, err := tx.Exec(ctx, `UPDATE tenant SET status='pending_review', submitted_at=COALESCE(submitted_at, now()), updated_at=now() WHERE id=$1::uuid AND status IN ('pending_verification','rejected','pending_review')`, t.ID); err != nil {
			writeSAASError(w, err)
			return
		}
		_ = recordAudit(ctx, tx, r, audit.Event{TenantID: t.ID, Category: audit.CategoryTenant, Action: "tenant.application.submitted", ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: t.ID, Metadata: map[string]any{"channels": "email+phone"}})
	}
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	_ = verifyColumn
	updated, _ := h.getTenantRow(ctx, t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(updated)})
}

// SubmitOnboardingApplication submits (or resubmits) an application after both
// channels are verified.
func (h *Handler) SubmitOnboardingApplication(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireOnboardingCaller(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	t, err := h.loadOwnApplication(ctx, actor, chi.URLParam(r, "id"))
	if err != nil {
		writeSAASError(w, err)
		return
	}
	if t.Status == authz.TenantPendingReview || t.Status == authz.TenantActive {
		writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(t)})
		return
	}
	if t.Status != authz.TenantPendingVerification && t.Status != authz.TenantRejected {
		writeSAASError(w, authz.ErrConflict)
		return
	}
	if t.EmailVerifiedAt == nil || t.PhoneVerifiedAt == nil ||
		tenantDerefStr(t.VerifiedEmail) != strings.ToLower(strings.TrimSpace(tenantDerefStr(t.ContactEmail))) ||
		tenantDerefStr(t.VerifiedPhone) != normalizePhone(tenantDerefStr(t.ContactPhone)) {
		writeSAASError(w, authz.ErrValidation)
		return
	}
	wasRejected := t.Status == authz.TenantRejected
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeSAASError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE tenant SET status='pending_review', submitted_at=now(), updated_at=now() WHERE id=$1::uuid`, t.ID); err != nil {
		writeSAASError(w, err)
		return
	}
	action := "tenant.application.submitted"
	if wasRejected {
		action = "tenant.application.resubmitted"
	}
	_ = recordAudit(ctx, tx, r, audit.Event{TenantID: t.ID, Category: audit.CategoryTenant, Action: action, ActorType: audit.ActorUser, ActorID: actor.UserID, TargetType: "tenant", TargetID: t.ID})
	if err := tx.Commit(ctx); err != nil {
		writeSAASError(w, err)
		return
	}
	updated, _ := h.getTenantRow(ctx, t.ID)
	writeJSON(w, http.StatusOK, map[string]any{"application": applicationJSON(updated)})
}
