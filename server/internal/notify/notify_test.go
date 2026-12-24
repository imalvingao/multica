package notify

import (
	"context"
	"testing"
)

func TestFromEnvLogModeAndProductionGuard(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	for _, k := range []string{"SMTP_HOST", "RESEND_API_KEY", "SMS_PROVIDER", "SMS_ALIYUN_ACCESS_KEY_ID", "SMTP_USE_LOG_MODE", "SMS_USE_LOG_MODE", "VERIFICATION_ALLOW_LOG_MODE_IN_PRODUCTION", "VERIFICATION_LOG_MODE_ACK"} {
		t.Setenv(k, "")
	}
	cfg := FromEnv()
	if cfg.Email.Mode != ModeLog || cfg.SMS.Mode != ModeLog {
		t.Fatalf("expected log/log in dev without providers, got %s/%s", cfg.Email.Mode, cfg.SMS.Mode)
	}
	if err := cfg.ValidateProduction(); err != nil {
		t.Fatalf("dev log mode must be allowed: %v", err)
	}

	t.Setenv("APP_ENV", "production")
	t.Setenv("MULTICA_DEV_VERIFICATION_CODE", "")
	cfg = FromEnv()
	if err := cfg.ValidateProduction(); err == nil {
		t.Fatal("production without configured channels must be rejected")
	}
	t.Setenv("VERIFICATION_ALLOW_LOG_MODE_IN_PRODUCTION", "true")
	cfg = FromEnv()
	if err := cfg.ValidateProduction(); err == nil {
		t.Fatal("production log mode without explicit ACK must be rejected")
	}
	t.Setenv("VERIFICATION_LOG_MODE_ACK", "true")
	cfg = FromEnv()
	if err := cfg.ValidateProduction(); err != nil {
		t.Fatalf("explicitly acknowledged log mode should pass: %v", err)
	}
}

func TestFromEnvIndependentChannelConfiguration(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("SMTP_HOST", "smtp.example.test")
	t.Setenv("SMTP_PORT", "587")
	t.Setenv("SMTP_USERNAME", "user")
	t.Setenv("SMTP_PASSWORD", "pass")
	t.Setenv("SMTP_FROM", "noreply@example.test")
	t.Setenv("SMS_PROVIDER", "")
	cfg := FromEnv()
	if cfg.Email.Mode != ModeSMTP {
		t.Fatalf("expected smtp mode, got %s", cfg.Email.Mode)
	}
	if cfg.SMS.Mode != ModeLog {
		t.Fatalf("SMS must stay log mode independently, got %s", cfg.SMS.Mode)
	}
	if cfg.Email.Mode != ModeSMTP || cfg.SMS.Mode != ModeLog {
		t.Fatalf("channel modes must be independent, got email=%s sms=%s", cfg.Email.Mode, cfg.SMS.Mode)
	}
}

func TestSendLogModeUsesDispatcherAndMasking(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	for _, k := range []string{"SMTP_HOST", "RESEND_API_KEY", "SMS_PROVIDER", "SMS_USE_LOG_MODE", "SMTP_USE_LOG_MODE"} {
		t.Setenv(k, "")
	}
	var calls []string
	SetLogHook(func(channel, target, purpose, code, requestID string) {
		calls = append(calls, channel+"|"+target+"|"+purpose+"|"+code+"|"+requestID)
	})
	t.Cleanup(func() { SetLogHook(nil) })
	d := NewDispatcher()
	if mode, err := d.Send(context.Background(), "email", "alice@example.test", "tenant_apply_email", "123456", "req-1"); err != nil || mode != ModeLog {
		t.Fatalf("send log mode email: mode=%q err=%v", mode, err)
	}
	if mode, err := d.Send(context.Background(), "sms", "+8613800000000", "tenant_apply_phone", "654321", "req-2"); err != nil || mode != ModeLog {
		t.Fatalf("send log mode sms: mode=%q err=%v", mode, err)
	}
	if len(calls) != 2 || calls[0] != "email|a***@example.test|tenant_apply_email|123456|req-1" {
		t.Fatalf("unexpected log hook calls: %v", calls)
	}
	if got := MaskTarget("email", "alice@example.test"); got != "a***@example.test" {
		t.Fatalf("unexpected email mask: %q", got)
	}
	if got := MaskTarget("sms", "+8613800000000"); got != "+86****00" {
		t.Fatalf("unexpected sms mask: %q", got)
	}
}

func TestSendMapsPhoneChannelToSMS(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	for _, k := range []string{"SMTP_HOST", "RESEND_API_KEY", "SMS_PROVIDER", "SMS_USE_LOG_MODE", "SMTP_USE_LOG_MODE"} {
		t.Setenv(k, "")
	}
	var calls []string
	SetLogHook(func(channel, target, purpose, code, requestID string) {
		calls = append(calls, channel+"|"+target+"|"+purpose+"|"+code+"|"+requestID)
	})
	t.Cleanup(func() { SetLogHook(nil) })
	d := NewDispatcher()
	if mode, err := d.Send(context.Background(), "phone", "+8613800000000", "tenant_apply_phone", "654321", "req-phone"); err != nil || mode != ModeLog {
		t.Fatalf("send log mode phone: mode=%q err=%v", mode, err)
	}
	if len(calls) != 1 || calls[0] != "phone|+86****00|tenant_apply_phone|654321|req-phone" {
		t.Fatalf("unexpected phone log hook calls: %v", calls)
	}
}
