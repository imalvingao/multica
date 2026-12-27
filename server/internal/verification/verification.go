// Package verification implements channel-bound verification codes with TTL,
// single use, attempt limits, resend cooldown and daily caps, shared by tenant
// onboarding and contact verification. Log-mode delivery still stores and
// verifies the code; it never skips verification.
package verification

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/audit"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/notify"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	PurposeTenantApplyEmail   = auth.VerificationPurposeTenantApplyEmail
	PurposeTenantApplyPhone   = auth.VerificationPurposeTenantApplyPhone
	PurposeTenantContactEmail = auth.VerificationPurposeTenantContactEmail
	PurposeTenantContactPhone = auth.VerificationPurposeTenantContactPhone

	CodeTTL        = 10 * time.Minute
	MaxAttempts    = 5
	ResendCooldown = 60 * time.Second
	DailySendLimit = 10
	LockDuration   = 15 * time.Minute
	CodeDigits     = 6
)

// Error maps verification failures to the API envelope.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

var (
	ErrInvalidCode = &Error{http.StatusBadRequest, "verification_invalid", "verification code is invalid"}
	ErrExpired     = &Error{http.StatusBadRequest, "verification_expired", "verification code has expired"}
	ErrUsed        = &Error{http.StatusBadRequest, "verification_used", "verification code has already been used"}
	ErrLocked      = &Error{http.StatusTooManyRequests, "verification_locked", "too many failed attempts; try again later"}
	ErrRateLimited = &Error{http.StatusTooManyRequests, "rate_limited", "too many verification code requests; try again later"}
	ErrBadChannel  = &Error{http.StatusUnprocessableEntity, "validation_failed", "channel must be email or phone"}
	ErrBadTarget   = &Error{http.StatusUnprocessableEntity, "validation_failed", "invalid verification target"}
	ErrBadPurpose  = &Error{http.StatusUnprocessableEntity, "validation_failed", "invalid verification purpose"}
)

// tenantCodePurposes are stored in the tenant-owned tenant_verification_code
// table. Upstream migration 1110 rebuilt verification_code_purpose_check with
// only the sign-in purposes, so tenant onboarding and contact codes must not
// write to the upstream verification_code table.
var tenantCodePurposes = map[string]bool{
	PurposeTenantApplyEmail:   true,
	PurposeTenantApplyPhone:   true,
	PurposeTenantContactEmail: true,
	PurposeTenantContactPhone: true,
}

// upstreamCodePurposes stay in the upstream verification_code table.
var upstreamCodePurposes = map[string]bool{
	auth.VerificationPurposeLogin:           true,
	auth.VerificationPurposeAccountDeletion: true,
	auth.VerificationPurposeTwoFactor:       true,
}

// codeStoreTable routes purpose to its storage table. The result comes from
// the closed sets above and never from caller input.
func codeStoreTable(purpose string) (string, error) {
	if tenantCodePurposes[purpose] {
		return "tenant_verification_code", nil
	}
	if upstreamCodePurposes[purpose] {
		return "verification_code", nil
	}
	return "", ErrBadPurpose
}

// Result is returned by Send.
type Result struct {
	Mode         string `json:"mode"`
	TargetMasked string `json:"target_masked"`
	ExpiresIn    int    `json:"expires_in"`
	NextSendAt   string `json:"next_send_at"`
}

// Service owns verification code persistence and delivery.
type Service struct {
	pool       *pgxpool.Pool
	dispatcher *notify.Dispatcher
	now        func() time.Time
}

// New builds a verification service.
func New(pool *pgxpool.Pool, dispatcher *notify.Dispatcher) *Service {
	if dispatcher == nil {
		dispatcher = notify.NewDispatcher()
	}
	return &Service{pool: pool, dispatcher: dispatcher, now: func() time.Time { return time.Now().UTC() }}
}

// SetClock overrides the clock in tests.
func (s *Service) SetClock(fn func() time.Time) { s.now = fn }

// Dispatcher returns the underlying delivery dispatcher.
func (s *Service) Dispatcher() *notify.Dispatcher { return s.dispatcher }

// NormalizeTarget canonicalizes email (lowercase) and phone (strip spaces and
// dashes) targets.
func NormalizeTarget(channel, target string) (string, error) {
	t := strings.TrimSpace(target)
	switch channel {
	case "email":
		t = strings.ToLower(t)
		if len(t) < 3 || !strings.Contains(t, "@") || strings.HasPrefix(t, "@") || strings.HasSuffix(t, "@") {
			return "", ErrBadTarget
		}
	case "phone":
		t = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(t)
		if len(t) < 5 || !strings.HasPrefix(t, "+") && !isDigits(t) {
			return "", ErrBadTarget
		}
	default:
		return "", ErrBadChannel
	}
	return t, nil
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return len(s) > 0
}

func generateCode() string {
	max := big.NewInt(1000000)
	n, err := rand.Int(rand.Reader, max)
	if err != nil {
		// crypto/rand failure is fatal for security; fall back to time-based
		// digits only to keep the process responding (extremely unlikely).
		return fmt.Sprintf("%06d", time.Now().UnixNano()%1000000)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// Send creates a fresh code (invalidating older ones), enforces cooldown and
// daily caps, and delivers through the resolved channel.
func (s *Service) Send(ctx context.Context, channel, target, purpose, requestID string) (Result, error) {
	target, err := NormalizeTarget(channel, target)
	if err != nil {
		return Result{}, err
	}
	purpose = strings.TrimSpace(purpose)
	table, err := codeStoreTable(purpose)
	if err != nil {
		return Result{}, err
	}
	now := s.now()
	code := generateCode()
	hash := auth.HashVerificationCodeForChannel(channel, purpose, target, code)
	mode := s.modeFor(channel)
	masked := notify.MaskTarget(channel, target)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		INSERT INTO verification_throttle (channel, target, purpose, window_start, send_count)
		VALUES ($1, $2, $3, now(), 0)
		ON CONFLICT (channel, target, purpose) DO NOTHING
	`, channel, target, purpose); err != nil {
		return Result{}, err
	}
	var sendCount int
	var windowStart time.Time
	if err := tx.QueryRow(ctx, `
		SELECT send_count, window_start FROM verification_throttle
		WHERE channel=$1 AND target=$2 AND purpose=$3 FOR UPDATE
	`, channel, target, purpose).Scan(&sendCount, &windowStart); err != nil {
		return Result{}, err
	}
	var lastSent *time.Time
	if err := tx.QueryRow(ctx, fmt.Sprintf(`
		SELECT max(created_at) FROM %s
		WHERE channel=$1 AND target=$2 AND purpose=$3
	`, table), channel, target, purpose).Scan(&lastSent); err != nil {
		return Result{}, err
	}
	if lastSent != nil {
		elapsed := now.Sub(*lastSent)
		if elapsed < ResendCooldown {
			// Surface the cooldown deadline through a wrapped error carrying
			// retry timing would leak details; the handler returns 429.
			return Result{}, ErrRateLimited
		}
	}
	var recent int
	if err := tx.QueryRow(ctx, fmt.Sprintf(`
		SELECT count(*) FROM %s
		WHERE channel=$1 AND target=$2 AND purpose=$3 AND created_at > $4
	`, table), channel, target, purpose, now.Add(-24*time.Hour)).Scan(&recent); err != nil {
		return Result{}, err
	}
	if recent >= DailySendLimit {
		return Result{}, ErrRateLimited
	}
	// Invalidate older unused codes so only the newest one can verify.
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		UPDATE %s SET used = true
		WHERE channel=$1 AND target=$2 AND purpose=$3 AND used = false
	`, table), channel, target, purpose); err != nil {
		return Result{}, err
	}
	expiresAt := now.Add(CodeTTL)
	if _, err := tx.Exec(ctx, fmt.Sprintf(`
		INSERT INTO %s (email, channel, target, purpose, code, code_hash, expires_at, used, attempts)
		VALUES ($1, $2, $3, $4, '', $5, $6, false, 0)
	`, table), target, channel, target, purpose, hash, expiresAt); err != nil {
		return Result{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE verification_throttle SET
			send_count = CASE WHEN window_start < $4 THEN 1 ELSE send_count + 1 END,
			window_start = CASE WHEN window_start < $4 THEN $5 ELSE window_start END,
			updated_at = $5
		WHERE channel=$1 AND target=$2 AND purpose=$3
	`, channel, target, purpose, now.Add(-24*time.Hour), now); err != nil {
		return Result{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Category:   audit.CategoryVerification,
		Action:     "verification.sent",
		ActorType:  audit.ActorTypeFromContext(ctx),
		ActorID:    audit.ActorIDFromContext(ctx),
		TargetType: "verification",
		TargetID:   "",
		Result:     audit.ResultSuccess,
		Metadata: map[string]any{
			"channel": channel, "target": masked, "purpose": purpose, "mode": mode,
		},
		RequestID: requestID,
	}); err != nil {
		return Result{}, err
	}
	// Deliver before committing so a failed send rolls back both the stored
	// code and its throttle counters. Otherwise an undelivered code would
	// stay in place (or be burned as used), and the recipient could not retry.
	if _, err := s.dispatcher.Send(ctx, channel, target, purpose, code, requestID); err != nil {
		return Result{}, fmt.Errorf("deliver verification code: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{
		Mode:         mode,
		TargetMasked: masked,
		ExpiresIn:    int(CodeTTL.Seconds()),
		NextSendAt:   now.Add(ResendCooldown).Format(time.RFC3339),
	}, nil
}

func (s *Service) modeFor(channel string) string {
	cfg := s.dispatcher.Config()
	if channel == "email" {
		return cfg.Email.Mode
	}
	return cfg.SMS.Mode
}

// Verify redeems a code for (channel, target, purpose) enforcing expiry,
// single use, attempt cap and lockout. Errors never reveal whether a code
// existed for another target or purpose.
func (s *Service) Verify(ctx context.Context, channel, target, purpose, code, requestID string) error {
	target, err := NormalizeTarget(channel, target)
	if err != nil {
		return err
	}
	purpose = strings.TrimSpace(purpose)
	table, err := codeStoreTable(purpose)
	if err != nil {
		return err
	}
	if strings.TrimSpace(code) == "" {
		return ErrInvalidCode
	}
	now := s.now()
	masked := notify.MaskTarget(channel, target)

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `
		INSERT INTO verification_throttle (channel, target, purpose, window_start, send_count)
		VALUES ($1, $2, $3, now(), 0)
		ON CONFLICT (channel, target, purpose) DO NOTHING
	`, channel, target, purpose); err != nil {
		return err
	}
	var failures int
	var lockedUntil *time.Time
	if err := tx.QueryRow(ctx, `
		SELECT consecutive_failures, locked_until FROM verification_throttle
		WHERE channel=$1 AND target=$2 AND purpose=$3 FOR UPDATE
	`, channel, target, purpose).Scan(&failures, &lockedUntil); err != nil {
		return err
	}
	if lockedUntil != nil && lockedUntil.After(now) {
		if err := audit.Record(ctx, tx, audit.Event{Category: audit.CategoryVerification, Action: "verification.failed", ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx), TargetType: "verification", Result: audit.ResultDenied, ReasonCode: "locked", Metadata: map[string]any{"channel": channel, "target": masked, "purpose": purpose}, RequestID: requestID}); err != nil {
			return err
		}
		_ = tx.Commit(ctx)
		return ErrLocked
	}

	var id string
	var storedHash string
	var expiresAt time.Time
	var used bool
	var attempts int
	err = tx.QueryRow(ctx, fmt.Sprintf(`
		SELECT id::text, code_hash, expires_at, used, attempts
		FROM %s
		WHERE channel=$1 AND target=$2 AND purpose=$3
		ORDER BY created_at DESC LIMIT 1 FOR UPDATE
	`, table), channel, target, purpose).Scan(&id, &storedHash, &expiresAt, &used, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		// Unknown target/purpose: count as a failure without revealing why.
		if err := recordFailure(ctx, tx, channel, target, purpose, failures, masked, requestID, "invalid"); err != nil {
			return err
		}
		_ = tx.Commit(ctx)
		return ErrInvalidCode
	} else if err != nil {
		return err
	}
	if used {
		if err := audit.Record(ctx, tx, audit.Event{Category: audit.CategoryVerification, Action: "verification.failed", ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx), TargetType: "verification", TargetID: id, Result: audit.ResultDenied, ReasonCode: "used", Metadata: map[string]any{"channel": channel, "target": masked, "purpose": purpose}, RequestID: requestID}); err != nil {
			return err
		}
		_ = tx.Commit(ctx)
		return ErrUsed
	}
	if !expiresAt.After(now) {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET used = true WHERE id=$1`, table), id); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Category: audit.CategoryVerification, Action: "verification.failed", ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx), TargetType: "verification", TargetID: id, Result: audit.ResultDenied, ReasonCode: "expired", Metadata: map[string]any{"channel": channel, "target": masked, "purpose": purpose}, RequestID: requestID}); err != nil {
			return err
		}
		return commitErr(ctx, tx, ErrExpired)
	}
	if attempts >= MaxAttempts {
		lockUntil := now.Add(LockDuration)
		if _, err := tx.Exec(ctx, `UPDATE verification_throttle SET locked_until=$4, updated_at=$5 WHERE channel=$1 AND target=$2 AND purpose=$3`, channel, target, purpose, lockUntil, now); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Category: audit.CategoryVerification, Action: "verification.failed", ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx), TargetType: "verification", TargetID: id, Result: audit.ResultDenied, ReasonCode: "attempts_exceeded", Metadata: map[string]any{"channel": channel, "target": masked, "purpose": purpose}, RequestID: requestID}); err != nil {
			return err
		}
		return commitErr(ctx, tx, ErrLocked)
	}

	if !auth.VerifyVerificationCodeHashForChannel(channel, purpose, target, code, storedHash) {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET attempts = attempts + 1 WHERE id=$1`, table), id); err != nil {
			return err
		}
		if err := recordFailure(ctx, tx, channel, target, purpose, failures, masked, requestID, "invalid", id); err != nil {
			return err
		}
		if failures+1 >= MaxAttempts {
			return commitErr(ctx, tx, ErrLocked)
		}
		return commitErr(ctx, tx, ErrInvalidCode)
	}

	if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET used = true, attempts = attempts + 1 WHERE id=$1`, table), id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE verification_throttle SET consecutive_failures = 0, locked_until = NULL, updated_at = $4
		WHERE channel=$1 AND target=$2 AND purpose=$3
	`, channel, target, purpose, now); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{Category: audit.CategoryVerification, Action: "verification.verified", ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx), TargetType: "verification", TargetID: id, Result: audit.ResultSuccess, Metadata: map[string]any{"channel": channel, "target": masked, "purpose": purpose}, RequestID: requestID}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func recordFailure(ctx context.Context, tx pgx.Tx, channel, target, purpose string, failures int, masked, requestID, reason string, targetID ...string) error {
	now := time.Now().UTC()
	newFailures := failures + 1
	var lockUntil *time.Time
	if newFailures >= MaxAttempts {
		t := now.Add(LockDuration)
		lockUntil = &t
	}
	if _, err := tx.Exec(ctx, `
		UPDATE verification_throttle
		SET consecutive_failures = $4, locked_until = COALESCE($5, locked_until), updated_at = $6
		WHERE channel=$1 AND target=$2 AND purpose=$3
	`, channel, target, purpose, newFailures, lockUntil, now); err != nil {
		return err
	}
	ev := audit.Event{
		Category: audit.CategoryVerification, Action: "verification.failed",
		ActorType: audit.ActorTypeFromContext(ctx), ActorID: audit.ActorIDFromContext(ctx),
		TargetType: "verification", Result: audit.ResultDenied, ReasonCode: reason,
		Metadata:  map[string]any{"channel": channel, "target": masked, "purpose": purpose},
		RequestID: requestID,
	}
	if len(targetID) > 0 {
		ev.TargetID = targetID[0]
	}
	return audit.Record(ctx, tx, ev)
}

func commitErr(ctx context.Context, tx pgx.Tx, err error) error {
	if cerr := tx.Commit(ctx); cerr != nil {
		return cerr
	}
	return err
}

// ParseUUID is a tiny convenience for callers converting audit ids.
var ParseUUID = util.ParseUUID
