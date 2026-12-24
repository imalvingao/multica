package verification

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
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
	defer pool.Close()

	var captured string
	notify.SetLogHook(func(channel, target, purpose, code, requestID string) {
		captured = code
	})
	t.Cleanup(func() { notify.SetLogHook(nil) })

	s := New(pool, notify.NewDispatcher())
	target := "verify-" + strings.ReplaceAll(t.Name(), "/", "-") + "@example.test"
	purpose := "tenant_apply_email"
	t.Cleanup(func() {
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
