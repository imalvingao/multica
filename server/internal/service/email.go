package service

import (
	"fmt"
	"html"
	"os"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/smtptransport"
	"github.com/resend/resend-go/v2"
)

// maxSubjectFieldRunes bounds how much user-controlled text (workspace name,
// inviter name) can land in an email Subject. Prevents attackers from stuffing
// a full phishing pitch into a workspace name that gets sent from our domain.
const maxSubjectFieldRunes = 60

type EmailService struct {
	client          *resend.Client
	fromEmail       string
	smtpHost        string
	smtpPort        string
	smtpUsername    string
	smtpPassword    string
	smtpTLSInsecure bool
	smtpTLSImplicit bool
	smtpEHLOName    string

	codeSenderMu  sync.RWMutex
	codeSender    func(to, code string) error
	accountSender func(OutboundEmail) error
}

// SetVerificationCodeSender installs an optional override for verification code
// delivery (intended for tests to capture generated codes without persisting
// plaintext in the database or logging them to stdout). Passing nil clears it.
func (s *EmailService) SetVerificationCodeSender(fn func(to, code string) error) {
	s.codeSenderMu.Lock()
	s.codeSender = fn
	s.codeSenderMu.Unlock()
}

// Compatibility aliases keep the account email tests close to the shared
// transport implementation.
type smtpAuthClient = smtptransport.AuthClient
type loginAuth = smtptransport.LoginAuth

func smtpAuthWithFallback(c smtpAuthClient, host, username, password string) (bool, error) {
	return smtptransport.AuthWithFallback(c, host, username, password)
}

func resolveFromEmail(smtpHost string) string {
	resendFrom := strings.TrimSpace(os.Getenv("RESEND_FROM_EMAIL"))
	if smtpHost == "" {
		if resendFrom != "" {
			return resendFrom
		}
		return "noreply@multica.ai"
	}
	if smtpFrom := strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL")); smtpFrom != "" {
		return smtpFrom
	}
	return resendFrom
}

func NewEmailService() *EmailService {
	apiKey := os.Getenv("RESEND_API_KEY")
	smtpCfg, warnings := smtptransport.ConfigFromEnv("25")
	smtpHost := smtpCfg.Host
	smtpPort := smtpCfg.Port
	from := resolveFromEmail(smtpHost)
	for _, warning := range warnings {
		fmt.Printf("EmailService: %s\n", warning)
	}

	var client *resend.Client
	if apiKey != "" {
		client = resend.NewClient(apiKey)
	}

	switch {
	case smtpHost != "":
		tlsLabel := "starttls"
		if smtpCfg.TLSImplicit {
			tlsLabel = "implicit-tls"
		}
		fmt.Printf("EmailService: SMTP relay %s:%s (%s) from=%s\n", smtpHost, smtpPort, tlsLabel, from)
	case client != nil:
		fmt.Printf("EmailService: Resend API from=%s\n", from)
	default:
		fmt.Println("EmailService: DEV mode — codes printed to stdout (set MULTICA_DEV_VERIFICATION_CODE in .env for a fixed local code)")
	}

	return &EmailService{
		client:          client,
		fromEmail:       from,
		smtpHost:        smtpHost,
		smtpPort:        smtpPort,
		smtpUsername:    smtpCfg.Username,
		smtpPassword:    smtpCfg.Password,
		smtpTLSInsecure: smtpCfg.TLSInsecure,
		smtpTLSImplicit: smtpCfg.TLSImplicit,
		smtpEHLOName:    smtpCfg.EHLOName,
	}
}

// sendSMTP delivers an HTML email via an SMTP server.
// Supports unauthenticated relay (SMTP_USERNAME empty) and authenticated SMTP.
// Upgrades to STARTTLS when advertised by the server.
// Set SMTP_TLS_INSECURE=true for self-signed or private CA certificates.
func (s *EmailService) sendSMTP(to, subject, htmlBody string) error {
	if strings.TrimSpace(s.fromEmail) == "" {
		return fmt.Errorf("SMTP_FROM_EMAIL or RESEND_FROM_EMAIL is required when SMTP_HOST is set")
	}
	cfg := smtptransport.Config{
		Host:        s.smtpHost,
		Port:        s.smtpPort,
		Username:    s.smtpUsername,
		Password:    s.smtpPassword,
		From:        s.fromEmail,
		EHLOName:    s.smtpEHLOName,
		TLSInsecure: s.smtpTLSInsecure,
		TLSImplicit: s.smtpTLSImplicit,
	}
	return cfg.SendHTML(to, subject, htmlBody)
}

// SendVerificationCode sends a one-time login code. The code is server-generated
// (6-digit numeric) so no user-controlled text reaches the email body here.
// Delivery priority: test override → SMTP relay → Resend API → stdout fallback
// (when no email backend is configured, preserving single-machine self-host
// log-based first sign-in; production deployments configure SMTP or Resend so
// this fallback is never reached).
func (s *EmailService) SendVerificationCode(to, code string) error {
	s.codeSenderMu.RLock()
	sender := s.codeSender
	s.codeSenderMu.RUnlock()
	if sender != nil {
		return sender(to, code)
	}

	body := fmt.Sprintf(
		`<div style="font-family: sans-serif; max-width: 400px; margin: 0 auto;">
			<h2>Your verification code</h2>
			<p style="font-size: 32px; font-weight: bold; letter-spacing: 8px; margin: 24px 0;">%s</p>
			<p>This code expires in 10 minutes.</p>
			<p style="color: #666; font-size: 14px;">If you didn't request this code, you can safely ignore this email.</p>
		</div>`, code)

	if s.smtpHost != "" {
		return s.sendSMTP(to, "Your Multica verification code", body)
	}
	if s.client == nil {
		fmt.Printf("[DEV] Verification code for %s: %s\n", to, code)
		return nil
	}
	params := &resend.SendEmailRequest{
		From:    s.fromEmail,
		To:      []string{to},
		Subject: "Your Multica verification code",
		Html:    body,
	}
	_, err := s.client.Emails.Send(params)
	return err
}

// SendInvitationEmail notifies the invitee that they have been invited to a workspace.
// invitationID is included in the URL so the email deep-links to /invite/{id}.
func (s *EmailService) SendInvitationEmail(to, inviterName, workspaceName, invitationID string) error {
	appURL := strings.TrimSpace(os.Getenv("FRONTEND_ORIGIN"))
	if appURL == "" {
		appURL = "https://multica.ai"
	}
	inviteURL := fmt.Sprintf("%s/invite/%s", appURL, invitationID)

	if s.smtpHost != "" {
		params := buildInvitationParams(s.fromEmail, to, inviterName, workspaceName, inviteURL)
		return s.sendSMTP(to, params.Subject, params.Html)
	}
	if s.client == nil {
		fmt.Printf("[DEV] Invitation email to %s: %s invited you to %s — %s\n", to, inviterName, workspaceName, inviteURL)
		return nil
	}
	params := buildInvitationParams(s.fromEmail, to, inviterName, workspaceName, inviteURL)
	_, err := s.client.Emails.Send(params)
	return err
}

// buildInvitationParams assembles the email request for an invitation.
// Separated from SendInvitationEmail so the sanitization behavior is unit-testable
// without needing to mock the Resend SDK or an SMTP server.
func buildInvitationParams(from, to, inviterName, workspaceName, inviteURL string) *resend.SendEmailRequest {
	safeWorkspace := html.EscapeString(workspaceName)
	safeInviter := html.EscapeString(inviterName)
	subjectInviter := sanitizeSubjectField(inviterName)
	subjectWorkspace := sanitizeSubjectField(workspaceName)

	return &resend.SendEmailRequest{
		From:    from,
		To:      []string{to},
		Subject: fmt.Sprintf("%s invited you to %s on Multica", subjectInviter, subjectWorkspace),
		Html: fmt.Sprintf(
			`<div style="font-family: sans-serif; max-width: 480px; margin: 0 auto;">
				<h2>You're invited to join %s</h2>
				<p><strong>%s</strong> invited you to collaborate in the <strong>%s</strong> workspace on Multica.</p>
				<p style="margin: 24px 0;">
					<a href="%s" style="display: inline-block; padding: 12px 24px; background: #000; color: #fff; text-decoration: none; border-radius: 6px; font-weight: 500;">Accept invitation</a>
				</p>
				<p style="color: #666; font-size: 14px;">You'll need to sign in to accept or decline the invitation.</p>
			</div>`, safeWorkspace, safeInviter, safeWorkspace, inviteURL),
	}
}

// sanitizeSubjectField prepares user-controlled text for the email Subject line.
// Subject is not HTML-rendered, so HTML-escaping would leak literal entities
// (e.g. &lt;script&gt;) into the recipient's inbox. Instead strip control
// characters (defense in depth against header-injection-adjacent abuse even
// though Resend also filters CR/LF) and cap length so attackers can't stuff
// a full phishing subject into a workspace name.
func sanitizeSubjectField(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	cleaned := b.String()
	if utf8.RuneCountInString(cleaned) <= maxSubjectFieldRunes {
		return cleaned
	}
	runes := []rune(cleaned)
	return string(runes[:maxSubjectFieldRunes-1]) + "…"
}
