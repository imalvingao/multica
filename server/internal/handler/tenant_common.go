package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/authz"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/tenantmigrate"
	"github.com/multica-ai/multica/server/internal/verification"
)

// tenantSaaSEnabled reports whether tenant-aware endpoints are available. In
// legacy mode (the default) new tenant routes stay hidden, matching the design
// requirement that new rules never activate implicitly.
func tenantSaaSEnabled() bool {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	return mode == "dual" || mode == "tenant"
}

// tenantModeEnforced mirrors middleware.tenantModeEnforced for handler code.
func tenantModeEnforced() bool { return tenantSaaSEnabled() }

func tenantModeIsTenant() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")), "tenant")
}

func platformConsoleEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("PLATFORM_CONSOLE_ENABLED")))
	return v == "" || v == "1" || v == "true" || v == "yes" || v == "on"
}

// onboardingEnabled reports whether self-service tenant onboarding is on.
// The documented switch is TENANT_ONBOARDING_ENABLED; the legacy
// ONBOARDING_ENABLED name is still honoured only when the documented variable
// is unset, so operators can migrate without a flag flip.
func onboardingEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("TENANT_ONBOARDING_ENABLED")))
	if v == "" {
		v = strings.ToLower(strings.TrimSpace(os.Getenv("ONBOARDING_ENABLED")))
	}
	return v == "" || v == "1" || v == "true" || v == "yes" || v == "on"
}

// tenantModeName returns the normalized MULTICA_TENANT_MODE value.
func tenantModeName() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("MULTICA_TENANT_MODE")))
	if mode == "" {
		return "legacy"
	}
	return mode
}

// writeSAASError maps authz/verification errors to the response envelope.
func writeSAASError(w http.ResponseWriter, err error) {
	if err == nil {
		return
	}
	var azErr *authz.Error
	if errors.As(err, &azErr) {
		writeErrorCode(w, azErr.Status, azErr.Code, azErr.Message)
		return
	}
	var vErr *verification.Error
	if errors.As(err, &vErr) {
		writeErrorCode(w, vErr.Status, vErr.Code, vErr.Message)
		return
	}
	slog.Error("tenant saas handler failure", "error", err)
	writeErrorCode(w, http.StatusInternalServerError, "internal_error", "internal error")
}

func requestID(r *http.Request) string {
	if v := r.Header.Get("X-Request-ID"); v != "" {
		return v
	}
	return randomID()
}

func requestIP(r *http.Request) string {
	host := r.RemoteAddr
	if i := strings.LastIndex(host, ":"); i > 0 {
		host = host[:i]
	}
	return host
}

// actorFromRequest builds the authorization actor for the authenticated caller.
func (h *Handler) actorFromRequest(r *http.Request) (authz.Actor, error) {
	userID := r.Header.Get("X-User-ID")
	if userID == "" {
		return authz.Actor{}, authz.ErrUnauthenticated
	}
	actorType := authz.ActorUser
	source := authz.SourceJWT
	agentID := ""
	if r.Header.Get("X-Actor-Source") == "task_token" {
		actorType = authz.ActorAgent
		source = authz.SourceTaskToken
		agentID = r.Header.Get("X-Agent-ID")
	}
	epoch, _ := h.userAuthzEpoch(r.Context(), userID)
	return authz.Actor{UserID: userID, AgentID: agentID, ActorType: actorType, Source: source, Epoch: epoch}, nil
}

func (h *Handler) userAuthzEpoch(ctx context.Context, userID string) (int64, error) {
	epoch := authz.DefaultUserAuthzEpoch
	err := h.DB.QueryRow(ctx, `SELECT epoch FROM user_authz_epoch WHERE user_id=$1::uuid`, userID).Scan(&epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return authz.DefaultUserAuthzEpoch, nil
	}
	return epoch, err
}

// bumpUserAuthzEpoch increments the user's authorization epoch in the given
// transaction. Any membership/role/status change for a user calls it so stale
// task tokens are rejected on their next request.
func bumpUserAuthzEpoch(ctx context.Context, tx pgx.Tx, userID string) error {
	if userID == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO user_authz_epoch (user_id, epoch, updated_at) VALUES ($1::uuid, 2, now())
		ON CONFLICT (user_id) DO UPDATE SET epoch = user_authz_epoch.epoch + 1, updated_at = now()
	`, userID)
	return err
}

type tenantRow struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Status          string  `json:"status"`
	Source          string  `json:"source"`
	ContactName     *string `json:"contact_name,omitempty"`
	ContactEmail    *string `json:"contact_email,omitempty"`
	ContactPhone    *string `json:"contact_phone,omitempty"`
	ContactTitle    *string `json:"contact_title,omitempty"`
	ApplicationNote *string `json:"application_note,omitempty"`
	ReviewNote      *string `json:"review_note,omitempty"`
	ReviewedBy      *string `json:"reviewed_by,omitempty"`
	ReviewedAt      *string `json:"reviewed_at,omitempty"`
	SubmittedAt     *string `json:"submitted_at,omitempty"`
	ActivatedAt     *string `json:"activated_at,omitempty"`
	SuspendedAt     *string `json:"suspended_at,omitempty"`
	SuspendReason   *string `json:"suspend_reason,omitempty"`
	EmailVerifiedAt *string `json:"email_verified_at,omitempty"`
	PhoneVerifiedAt *string `json:"phone_verified_at,omitempty"`
	VerifiedEmail   *string `json:"-"`
	VerifiedPhone   *string `json:"-"`
	ApplicantUserID *string `json:"applicant_user_id,omitempty"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
}

const tenantColumns = `id::text, name, status, source, contact_name, contact_email, contact_phone, contact_title,
	application_note, review_note, reviewed_by::text, reviewed_at, submitted_at, activated_at, suspended_at,
	suspend_reason, email_verified_at, phone_verified_at, verified_email, verified_phone, applicant_user_id::text, created_at, updated_at`

func scanTenant(row interface{ Scan(...any) error }) (tenantRow, error) {
	var t tenantRow
	var reviewedAt, submittedAt, activatedAt, suspendedAt, emailVerifiedAt, phoneVerifiedAt *time.Time
	var createdAt, updatedAt time.Time
	err := row.Scan(&t.ID, &t.Name, &t.Status, &t.Source, &t.ContactName, &t.ContactEmail, &t.ContactPhone, &t.ContactTitle,
		&t.ApplicationNote, &t.ReviewNote, &t.ReviewedBy, &reviewedAt, &submittedAt, &activatedAt, &suspendedAt,
		&t.SuspendReason, &emailVerifiedAt, &phoneVerifiedAt, &t.VerifiedEmail, &t.VerifiedPhone, &t.ApplicantUserID, &createdAt, &updatedAt)
	if err != nil {
		return t, err
	}
	ts := func(tm *time.Time) *string {
		if tm == nil {
			return nil
		}
		s := tm.UTC().Format(time.RFC3339)
		return &s
	}
	t.ReviewedAt, t.SubmittedAt, t.ActivatedAt, t.SuspendedAt = ts(reviewedAt), ts(submittedAt), ts(activatedAt), ts(suspendedAt)
	t.EmailVerifiedAt, t.PhoneVerifiedAt = ts(emailVerifiedAt), ts(phoneVerifiedAt)
	t.CreatedAt, t.UpdatedAt = createdAt.UTC().Format(time.RFC3339), updatedAt.UTC().Format(time.RFC3339)
	return t, nil
}

func (h *Handler) getTenantRow(ctx context.Context, id string) (tenantRow, error) {
	return scanTenant(h.DB.QueryRow(ctx, `SELECT `+tenantColumns+` FROM tenant WHERE id=$1::uuid`, id))
}

// loadTenantScope resolves tenant existence and the caller's membership.
func (h *Handler) loadTenantScope(ctx context.Context, tenantID, userID string) (authz.TenantScope, tenantRow, error) {
	t, err := h.getTenantRow(ctx, tenantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return authz.TenantScope{}, tenantRow{}, authz.ErrNotFound
		}
		return authz.TenantScope{}, tenantRow{}, err
	}
	scope := authz.TenantScope{TenantID: t.ID, Status: t.Status}
	row := h.DB.QueryRow(ctx, `SELECT role, status FROM tenant_membership WHERE tenant_id=$1::uuid AND user_id=$2::uuid`, tenantID, userID)
	if err := row.Scan(&scope.Role, &scope.MembershipStatus); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return authz.TenantScope{}, tenantRow{}, err
	}
	return scope, t, nil
}

// requireActiveTenantMember resolves the tenant path param and requires an
// active tenant membership. Outsiders (no membership row) get 404; restricted
// guests and memberships that have been removed/left are forbidden (403), never
// leaking tenant internals. Only MembershipActive may reach tenant governance.
func (h *Handler) requireActiveTenantMember(w http.ResponseWriter, r *http.Request) (authz.Actor, authz.TenantScope, tenantRow, bool) {
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrForbidden)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	tid := chi.URLParam(r, "tid")
	scope, tenant, err := h.loadTenantScope(r.Context(), tid, actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	if scope.MembershipStatus == "" {
		writeSAASError(w, authz.ErrNotFound)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	if scope.MembershipStatus != authz.MembershipActive {
		// restricted, left, removed and any non-active value are revoked for
		// tenant governance reads and writes.
		writeSAASError(w, authz.ErrForbidden)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	if err := authz.RequireTenantActive(scope.Status); err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, authz.TenantScope{}, tenantRow{}, false
	}
	return actor, scope, tenant, true
}

func (h *Handler) requireTenantAdmin(w http.ResponseWriter, r *http.Request) (authz.Actor, authz.TenantScope, tenantRow, bool) {
	actor, scope, tenant, ok := h.requireActiveTenantMember(w, r)
	if !ok {
		return actor, scope, tenant, false
	}
	if scope.Role != authz.TenantRoleAdmin {
		writeSAASError(w, authz.ErrForbidden)
		return actor, scope, tenant, false
	}
	return actor, scope, tenant, true
}

// requirePlatformAdmin verifies /api/platform/* access.
func (h *Handler) requirePlatformAdmin(w http.ResponseWriter, r *http.Request) (authz.Actor, bool) {
	if !platformConsoleEnabled() {
		writeSAASError(w, authz.ErrNotFound)
		return authz.Actor{}, false
	}
	actor, err := h.actorFromRequest(r)
	if err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, false
	}
	if actor.ActorType != authz.ActorUser {
		writeSAASError(w, authz.ErrPlatformRequired)
		return authz.Actor{}, false
	}
	ok, grantedAt, err := h.isPlatformAdmin(r.Context(), actor.UserID)
	if err != nil {
		writeSAASError(w, err)
		return authz.Actor{}, false
	}
	if !ok {
		writeSAASError(w, authz.ErrPlatformRequired)
		return authz.Actor{}, false
	}
	actor.ActorType = authz.ActorPlatformAdmin
	actor.PlatformAdmin = true
	actor.Source = authz.SourcePlatform
	_ = grantedAt
	return actor, true
}

func (h *Handler) isPlatformAdmin(ctx context.Context, userID string) (bool, time.Time, error) {
	var grantedAt time.Time
	err := h.DB.QueryRow(ctx, `SELECT created_at FROM platform_admin WHERE user_id=$1::uuid AND revoked_at IS NULL`, userID).Scan(&grantedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, time.Time{}, nil
	}
	if err != nil {
		return false, time.Time{}, err
	}
	return true, grantedAt, nil
}

// recordAudit writes one audit row through the given executor (a tx or DB).
func recordAudit(ctx context.Context, db audit.Execer, r *http.Request, ev audit.Event) error {
	if ev.RequestID == "" && r != nil {
		ev.RequestID = requestID(r)
	}
	if ev.IP == "" && r != nil {
		ev.IP = requestIP(r)
	}
	return audit.Record(ctx, db, ev)
}

func auditSelfGrantDenied(ctx context.Context, tx pgx.Tx, r *http.Request, actor authz.Actor, tenantID, action, targetType, targetID string) {
	_ = recordAudit(ctx, tx, r, audit.Event{
		TenantID: tenantID, Category: audit.CategoryAuth, Action: "authz.self_grant_denied",
		ActorType: actor.ActorType, ActorID: actor.UserID, TargetType: targetType, TargetID: targetID,
		Result: audit.ResultDenied, ReasonCode: "self_grant_forbidden",
		Metadata: map[string]any{"route": r.Method + " " + r.URL.Path, "action": action},
	})
}

func decodeJSONBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return authz.ErrValidation
	}
	return nil
}

func maskEmail(email string) string {
	email = strings.TrimSpace(email)
	local, domain, ok := strings.Cut(email, "@")
	if !ok || local == "" {
		return "***"
	}
	return local[:1] + "***@" + domain
}

func maskPhone(phone string) string {
	phone = strings.TrimSpace(phone)
	if len(phone) <= 4 {
		return "***"
	}
	return phone[:3] + "****" + phone[len(phone)-2:]
}

// interval helper for SQL building with validated values.
func validChannel(channel string) bool { return channel == "email" || channel == "phone" }

// pageParams parses limit/cursor for simple list endpoints.
func pageParams(r *http.Request) (int, string) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 100 {
		limit = 100
	}
	return limit, r.URL.Query().Get("cursor")
}

// requireTenantModeFull guards endpoints that only exist in full tenant mode.
// Legacy hides the route (404); dual answers 403 tenant_mode_unavailable.
func requireTenantModeFull(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tenantModeIsTenant() {
			next.ServeHTTP(w, r)
			return
		}
		if tenantSaaSEnabled() {
			writeSAASError(w, authz.ErrTenantModeUnavail)
			return
		}
		writeSAASError(w, authz.ErrNotFound)
	})
}

// requireTenantSaaSEnabled hides the route entirely in legacy mode. Dual and
// tenant keep the existing handler-level checks.
func requireTenantSaaSEnabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !tenantSaaSEnabled() {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireTenantOnboardingMode allows self-service onboarding only in full
// tenant mode. Legacy hides it; dual reports the documented 403.
func requireTenantOnboardingMode(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tenantModeIsTenant() {
			next.ServeHTTP(w, r)
			return
		}
		if tenantSaaSEnabled() {
			writeSAASError(w, authz.ErrTenantModeUnavail)
			return
		}
		writeSAASError(w, authz.ErrNotFound)
	})
}

// requireTenantControlPlaneMode gates /api/tenants/*: legacy hides the routes;
// dual is the migration validation period, so read endpoints and migration
// confirmation writes stay open while other new writes answer 403
// tenant_mode_unavailable; tenant mode opens everything.
func requireTenantControlPlaneMode(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tenantModeIsTenant() {
			next.ServeHTTP(w, r)
			return
		}
		if !tenantSaaSEnabled() {
			writeSAASError(w, authz.ErrNotFound)
			return
		}
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		p := r.URL.Path
		if strings.HasSuffix(p, "/migration/conflicts/resolve") || strings.HasSuffix(p, "/migration/access-conversion/batch") {
			next.ServeHTTP(w, r)
			return
		}
		writeSAASError(w, authz.ErrTenantModeUnavail)
	})
}

// publicBaseURL returns the configured app origin for links in emails.
func publicBaseURL() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_APP_URL")), "/"); v != "" {
		return v
	}
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_ORIGIN")), "/"); v != "" {
		return v
	}
	return ""
}

var _ = url.Values{}
var _ = middleware.MemberFromContext
var _ = tenantmigrate.ModeLegacy
var _ = context.Background

func nullID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func tsStr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func tsPtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}
