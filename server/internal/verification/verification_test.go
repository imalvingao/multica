package verification

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/notify"
)

func TestSendAndVerifySingleUseWithLogMode(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping verification DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	var captured string
	notify.SetLogHook(func(channel, target, purpose, code, requestID string) {
		captured = code
	})
	t.Cleanup(func() { notify.SetLogHook(nil) })

	s := New(pool, notify.NewDispatcher())
	target := "verify-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")) + "@example.test"
	purpose := "tenant_apply_email"
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
		_, _ = pool.Exec(ctx, `DELETE FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
		_, _ = pool.Exec(ctx, `DELETE FROM verification_throttle WHERE target=$1 AND purpose=$2`, target, purpose)
	})

	res, err := s.Send(ctx, "email", target, purpose, "req-test-1")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if res.ExpiresIn <= 0 || captured == "" || len(captured) != 6 {
		t.Fatalf("expected 6-digit code and positive ttl, got code=%q ttl=%d", captured, res.ExpiresIn)
	}
	var tenantRows, upstreamRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&tenantRows); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&upstreamRows); err != nil {
		t.Fatal(err)
	}
	if tenantRows != 1 || upstreamRows != 0 {
		t.Fatalf("tenant code storage: tenant_verification_code=%d verification_code=%d, want 1 and 0", tenantRows, upstreamRows)
	}
	if err := s.Verify(ctx, "email", target, purpose, "000000", "req-test-2"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("wrong code: got %v want ErrInvalidCode", err)
	}
	if err := s.Verify(ctx, "email", target, purpose, captured, "req-test-3"); err != nil {
		t.Fatalf("verify correct code: %v", err)
	}
	if err := s.Verify(ctx, "email", target, purpose, captured, "req-test-4"); !errors.Is(err, ErrUsed) {
		t.Fatalf("reused code: got %v want ErrUsed", err)
	}
	// Resending within the cooldown must be throttled.
	if _, err := s.Send(ctx, "email", target, purpose, "req-test-5"); err == nil {
		t.Fatal("expected cooldown throttle on immediate resend")
	}
}

func TestSendDeliveryFailureRollsBackForImmediateRetry(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping verification DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	target := "+8613800000999"
	purpose := "tenant_apply_phone"
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
		_, _ = pool.Exec(ctx, `DELETE FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
		_, _ = pool.Exec(ctx, `DELETE FROM verification_throttle WHERE target=$1 AND purpose=$2`, target, purpose)
	})

	bad := notify.NewDispatcherWithConfig(notify.Config{
		Email: notify.ChannelStatus{Mode: notify.ModeLog},
		SMS:   notify.ChannelStatus{Mode: notify.ModeSMS, Provider: "unsupported"},
	})
	if _, err := New(pool, bad).Send(ctx, "phone", target, purpose, "req-fail-1"); err == nil {
		t.Fatal("expected delivery failure for unsupported sms provider")
	}
	var codes, upstreamCodes, throttles int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&codes); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&upstreamCodes); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_throttle WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&throttles); err != nil {
		t.Fatal(err)
	}
	if codes != 0 || upstreamCodes != 0 || throttles != 0 {
		t.Fatalf("failed delivery left code/throttle rows: codes=%d upstreamCodes=%d throttles=%d", codes, upstreamCodes, throttles)
	}

	var captured string
	notify.SetLogHook(func(channel, target, purpose, code, requestID string) { captured = code })
	t.Cleanup(func() { notify.SetLogHook(nil) })
	good := notify.NewDispatcherWithConfig(notify.Config{
		Email: notify.ChannelStatus{Mode: notify.ModeLog},
		SMS:   notify.ChannelStatus{Mode: notify.ModeLog},
	})
	res, err := New(pool, good).Send(ctx, "phone", target, purpose, "req-retry-1")
	if err != nil {
		t.Fatalf("retry after delivery failure must succeed immediately: %v", err)
	}
	if res.Mode != notify.ModeLog || captured == "" {
		t.Fatalf("retry result mode=%q code=%q", res.Mode, captured)
	}
	if err := New(pool, good).Verify(ctx, "phone", target, purpose, captured, "req-retry-2"); err != nil {
		t.Fatalf("verify retried code: %v", err)
	}
}

func TestInvalidPurposeIsRejectedBeforeStorage(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping verification DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	target := "invalid-purpose-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")) + "@example.test"
	purpose := "not_a_verification_purpose"
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM verification_throttle WHERE target=$1 AND purpose=$2`, target, purpose)
	})

	s := New(pool, notify.NewDispatcher())
	if _, err := s.Send(ctx, "email", target, purpose, "req-bad-purpose-1"); !errors.Is(err, ErrBadPurpose) {
		t.Fatalf("send with invalid purpose: got %v want ErrBadPurpose", err)
	}
	if err := s.Verify(ctx, "email", target, purpose, "123456", "req-bad-purpose-2"); !errors.Is(err, ErrBadPurpose) {
		t.Fatalf("verify with invalid purpose: got %v want ErrBadPurpose", err)
	}
	var tenantRows, upstreamRows, throttleRows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenant_verification_code WHERE target=$1`, target).Scan(&tenantRows); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_code WHERE target=$1`, target).Scan(&upstreamRows); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_throttle WHERE target=$1`, target).Scan(&throttleRows); err != nil {
		t.Fatal(err)
	}
	if tenantRows != 0 || upstreamRows != 0 || throttleRows != 0 {
		t.Fatalf("invalid purpose wrote rows: tenant=%d upstream=%d throttle=%d", tenantRows, upstreamRows, throttleRows)
	}
}

func TestUpstreamPurposesKeepUpstreamStore(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping verification DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	base := strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-"))
	upstreamPurposes := []string{
		auth.VerificationPurposeLogin,
		auth.VerificationPurposeAccountDeletion,
		auth.VerificationPurposeTwoFactor,
	}
	s := New(pool, notify.NewDispatcher())
	for _, purpose := range upstreamPurposes {
		target := "upstream-purpose-" + purpose + "-" + base + "@example.test"
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
			_, _ = pool.Exec(ctx, `DELETE FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose)
			_, _ = pool.Exec(ctx, `DELETE FROM verification_throttle WHERE target=$1 AND purpose=$2`, target, purpose)
		})

		if _, err := s.Send(ctx, "email", target, purpose, "req-upstream-1"); err != nil {
			t.Fatalf("send upstream purpose %s: %v", purpose, err)
		}
		var tenantRows, upstreamRows int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM tenant_verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&tenantRows); err != nil {
			t.Fatal(err)
		}
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM verification_code WHERE target=$1 AND purpose=$2`, target, purpose).Scan(&upstreamRows); err != nil {
			t.Fatal(err)
		}
		if tenantRows != 0 || upstreamRows != 1 {
			t.Fatalf("upstream purpose %s storage: tenant_verification_code=%d verification_code=%d, want 0 and 1", purpose, tenantRows, upstreamRows)
		}
	}
}
