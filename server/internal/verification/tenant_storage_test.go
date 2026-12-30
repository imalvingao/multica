package verification

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/notify"
)

func tenantStorageTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping verification DB test")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// TestTenantVerificationUsesDedicatedStorage guards the regression fixed by
// migration 1129: tenant purposes are stored in tenant_verification_code and
// tenant_verification_throttle, never in upstream verification_code, and both
// sides reject purposes they do not own.
func TestTenantVerificationUsesDedicatedStorage(t *testing.T) {
	pool := tenantStorageTestPool(t)
	ctx := context.Background()

	target := "tenant-storage-" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "-")) + "@example.test"
	authEmail := "auth-storage-" + strings.ReplaceAll(t.Name(), "/", "-") + "@example.test"
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenant_verification_code WHERE target=$1`, target)
		_, _ = pool.Exec(context.Background(), `DELETE FROM tenant_verification_throttle WHERE target=$1`, target)
		_, _ = pool.Exec(context.Background(), `DELETE FROM verification_code WHERE email=$1`, authEmail)
	})

	var captured string
	notify.SetLogHook(func(channel, deliveredTarget, purpose, code, requestID string) {
		if channel == "email" && requestID == "req-tenant-send" && purpose == PurposeTenantApplyEmail {
			captured = code
		}
	})
	t.Cleanup(func() { notify.SetLogHook(nil) })

	s := New(pool, notify.NewDispatcher())
	beforeUpstream := countVerificationCodes(t, ctx, pool, `SELECT count(*) FROM verification_code WHERE channel='email' AND target=$1`, target)
	if _, err := s.Send(ctx, "email", target, PurposeTenantApplyEmail, "req-tenant-send"); err != nil {
		t.Fatalf("send tenant code: %v", err)
	}
	if captured == "" {
		t.Fatal("tenant code delivery did not capture a code")
	}
	if got := countVerificationCodes(t, ctx, pool, `SELECT count(*) FROM tenant_verification_code WHERE channel='email' AND target=$1 AND purpose=$2`, target, PurposeTenantApplyEmail); got != 1 {
		t.Fatalf("tenant_verification_code rows = %d, want 1", got)
	}
	if got := countVerificationCodes(t, ctx, pool, `SELECT count(*) FROM tenant_verification_throttle WHERE channel='email' AND target=$1 AND purpose=$2`, target, PurposeTenantApplyEmail); got != 1 {
		t.Fatalf("tenant_verification_throttle rows = %d, want 1", got)
	}
	if got := countVerificationCodes(t, ctx, pool, `SELECT count(*) FROM verification_code WHERE channel='email' AND target=$1`, target); got != beforeUpstream {
		t.Fatalf("upstream verification_code rows changed: before=%d after=%d", beforeUpstream, got)
	}
	if err := s.Verify(ctx, "email", target, PurposeTenantApplyEmail, captured, "req-tenant-verify"); err != nil {
		t.Fatalf("verify tenant code: %v", err)
	}
	if got := countVerificationCodes(t, ctx, pool, `SELECT count(*) FROM verification_code WHERE channel='email' AND target=$1`, target); got != beforeUpstream {
		t.Fatalf("verify touched upstream verification_code: before=%d after=%d", beforeUpstream, got)
	}

	// The service rejects any purpose outside the tenant set before touching
	// the database.
	for _, purpose := range []string{"login", "account_deletion", "two_factor", "not_a_purpose"} {
		if _, err := s.Send(ctx, "email", target, purpose, "req-bad-purpose"); !errors.Is(err, ErrBadPurpose) {
			t.Errorf("Send purpose %q error = %v, want ErrBadPurpose", purpose, err)
		}
		if err := s.Verify(ctx, "email", target, purpose, captured, "req-bad-purpose"); !errors.Is(err, ErrBadPurpose) {
			t.Errorf("Verify purpose %q error = %v, want ErrBadPurpose", purpose, err)
		}
	}

	// Upstream CHECK still accepts its three purposes and rejects tenant and
	// unknown purposes.
	for _, purpose := range []string{"login", "account_deletion", "two_factor"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO verification_code (email, expires_at, purpose)
			VALUES ($1, now() + interval '10 minutes', $2)
		`, authEmail, purpose); err != nil {
			t.Errorf("upstream verification_code rejected purpose %q: %v", purpose, err)
		}
	}
	for _, purpose := range []string{PurposeTenantApplyEmail, "not_a_purpose"} {
		if err := insertVerificationCode(ctx, pool, authEmail, purpose); !isCheckViolation(err) {
			t.Errorf("upstream verification_code purpose %q error = %v, want check violation", purpose, err)
		}
	}

	// Dedicated tenant CHECK accepts exactly the four tenant purposes and
	// rejects upstream purposes and unknown values.
	for _, purpose := range []string{
		PurposeTenantApplyEmail,
		PurposeTenantApplyPhone,
		PurposeTenantContactEmail,
		PurposeTenantContactPhone,
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_verification_code (channel, target, purpose, code_hash, expires_at)
			VALUES ('email', $1, $2, 'hash', now() + interval '10 minutes')
		`, target, purpose); err != nil {
			t.Errorf("tenant_verification_code rejected purpose %q: %v", purpose, err)
		}
	}
	for _, purpose := range []string{"login", "account_deletion", "two_factor", "not_a_purpose"} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO tenant_verification_code (channel, target, purpose, code_hash, expires_at)
			VALUES ('email', $1, $2, 'hash', now() + interval '10 minutes')
		`, target, purpose); !isCheckViolation(err) {
			t.Errorf("tenant_verification_code purpose %q error = %v, want check violation", purpose, err)
		}
	}
}

func insertVerificationCode(ctx context.Context, pool *pgxpool.Pool, email, purpose string) error {
	_, err := pool.Exec(ctx, `
		INSERT INTO verification_code (email, expires_at, purpose)
		VALUES ($1, now() + interval '10 minutes', $2)
	`, email, purpose)
	return err
}

func isCheckViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23514"
}

func countVerificationCodes(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count verification rows: %v", err)
	}
	return n
}
