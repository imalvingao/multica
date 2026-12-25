package handler

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func sendCodeValidationHandler(t *testing.T) (*Handler, *atomic.Int32) {
	t.Helper()
	var sends atomic.Int32
	emailSvc := service.NewEmailService()
	emailSvc.SetVerificationCodeSender(func(to, code string) error {
		sends.Add(1)
		return nil
	})
	h := *testHandler
	h.cfg = Config{AllowSignup: true}
	h.EmailService = emailSvc
	return &h, &sends
}

func TestSendCodeRejectsInvalidEmailBeforeStoringOrSending(t *testing.T) {
	token := uuid.NewString()
	// All generated invalid addresses carry the per-test token so the cleanup
	// below only touches rows this test could have created.
	cleanupPattern := "%" + token + "%"
	t.Cleanup(func() {
		_, _ = testPool.Exec(t.Context(), `DELETE FROM verification_code WHERE email = $1`, "not-an-email")
	})
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email LIKE $1`, cleanupPattern)

	cases := []struct {
		name  string
		email string
		want  string
	}{
		{"missing at and domain", "not-an-email", "email is invalid"},
		{"missing domain", "sendcode-invalid-" + token + "@", "email is invalid"},
		{"missing local part", "@sendcode-invalid-" + token + ".example.com", "email is invalid"},
		{"display name form", "Send Code <sendcode-invalid-" + token + "@example.com>", "email is invalid"},
		{"space in domain", "sendcode-invalid-" + token + "@exa mple.com", "email is invalid"},
		{"header injection", "sendcode-invalid-" + token + "@example.com\r\nBcc: x@example.com", "email is invalid"},
		{"too long", strings.Repeat("a", 250) + "-" + token + "@example.com", "email is too long"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, sends := sendCodeValidationHandler(t)
			before := dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email LIKE $1 OR email = $2`, cleanupPattern, tc.email)
			resp := testutil.Call(t, h.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": tc.email})).
				Want(http.StatusBadRequest)
			if got := resp.Map()["error"]; got != tc.want {
				t.Fatalf("expected error %q, got %v", tc.want, got)
			}
			after := dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email LIKE $1 OR email = $2`, cleanupPattern, tc.email)
			if after != before {
				t.Fatalf("invalid email stored %d verification_code row(s)", after-before)
			}
			if n := sends.Load(); n != 0 {
				t.Fatalf("invalid email triggered %d email send(s)", n)
			}
		})
	}
}

func TestSendCodeAcceptsValidEmailAndKeepsRateLimit(t *testing.T) {
	h, sends := sendCodeValidationHandler(t)
	email := "sendcode-valid-" + uuid.NewString() + "@example.com"
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email = $1`, email)
	dbfx.Cleanup(t, `DELETE FROM verification_code_lockout WHERE email = $1`, email)
	dbfx.Cleanup(t, testutil.DeleteUserByEmail, email)

	// Surrounding whitespace and uppercase input still normalize to the same
	// lowercase address used for storage, verification and rate limiting.
	resp := testutil.Call(t, h.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": " " + strings.ToUpper(email) + " "})).
		Want(http.StatusOK)
	if got := resp.Map()["message"]; got != "Verification code sent" {
		t.Fatalf("unexpected success response: %v", resp.Map())
	}
	if count := dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email = $1`, email); count != 1 {
		t.Fatalf("expected 1 stored verification code, got %d", count)
	}
	if n := sends.Load(); n != 1 {
		t.Fatalf("expected 1 email send, got %d", n)
	}

	// A second request within 60 seconds is still rate limited.
	testutil.Call(t, h.SendCode, testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": email})).
		Want(http.StatusTooManyRequests)
	if count := dbfx.Count(t, `SELECT count(*) FROM verification_code WHERE email = $1`, email); count != 1 {
		t.Fatalf("rate-limited request changed stored code count to %d", count)
	}
	if n := sends.Load(); n != 1 {
		t.Fatalf("rate-limited request triggered %d total email send(s)", n)
	}
}
