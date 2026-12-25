// Package smtptransport is the shared SMTP transport used by both account
// email delivery and onboarding/notification verification delivery. It owns
// TLS mode selection, certificate verification policy, EHLO naming, auth
// mechanism fallback, and timeouts so every delivery path applies the same
// operator configuration and security defaults.
package smtptransport

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"slices"
	"strings"
	"time"
)

const (
	defaultDialTimeout = 10 * time.Second
	defaultDeadline    = 30 * time.Second
)

// Config is the resolved SMTP relay configuration.
type Config struct {
	Host        string
	Port        string
	Username    string
	Password    string
	From        string
	EHLOName    string
	TLSInsecure bool
	TLSImplicit bool
	DialTimeout time.Duration
	Deadline    time.Duration
}

// ConfigFromEnv resolves SMTP configuration from the process environment.
// It returns non-secret configuration warnings for operators (for example an
// unrecognized SMTP_TLS value). The caller supplies the default port so each
// existing entry point keeps its documented default.
func ConfigFromEnv(defaultPort string) (Config, []string) {
	var warnings []string
	host := strings.TrimSpace(os.Getenv("SMTP_HOST"))
	port := strings.TrimSpace(os.Getenv("SMTP_PORT"))
	if port == "" {
		port = defaultPort
	}
	from := strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL"))
	if from == "" {
		from = strings.TrimSpace(os.Getenv("RESEND_FROM_EMAIL"))
	}
	insecure := strings.EqualFold(strings.TrimSpace(os.Getenv("SMTP_TLS_INSECURE")), "true")

	var ehlo string
	if host != "" {
		ehlo = strings.TrimSpace(os.Getenv("SMTP_EHLO_NAME"))
		if ehlo == "" {
			hostname, err := os.Hostname()
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("os.Hostname() failed (%v); SMTP EHLO falls back to \"localhost\" — set SMTP_EHLO_NAME for strict relays", err))
			} else {
				ehlo = hostname
			}
		}
	}

	mode := strings.ToLower(strings.TrimSpace(os.Getenv("SMTP_TLS")))
	implicit := mode == "implicit" || mode == "smtps" || mode == "ssl"
	if mode == "" && port == "465" {
		implicit = true
	}
	if mode != "" && !implicit && mode != "starttls" {
		warnings = append(warnings, fmt.Sprintf("SMTP_TLS=%q not recognized, falling back to starttls", mode))
	}

	return Config{
		Host:        host,
		Port:        port,
		Username:    os.Getenv("SMTP_USERNAME"),
		Password:    os.Getenv("SMTP_PASSWORD"),
		From:        from,
		EHLOName:    ehlo,
		TLSInsecure: insecure,
		TLSImplicit: implicit,
	}, warnings
}

// AuthClient is the subset of *smtp.Client used by auth negotiation and tests.
type AuthClient interface {
	Auth(smtp.Auth) error
	Extension(string) (bool, string)
}

type clientAdapter struct {
	client *smtp.Client
}

func (a clientAdapter) Auth(auth smtp.Auth) error {
	return a.client.Auth(auth)
}

func (a clientAdapter) Extension(name string) (bool, string) {
	return a.client.Extension(name)
}

// IsLocalhost reports whether name is a loopback host allowed to run unencrypted
// LOGIN auth for local relays and tests.
func IsLocalhost(name string) bool {
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}

// LoginAuth implements the SMTP AUTH LOGIN mechanism with the same TLS and
// host checks as PLAIN.
type LoginAuth struct {
	Username string
	Password string
	Host     string
}

// Start begins the LOGIN exchange.
func (a *LoginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !IsLocalhost(server.Name) {
		return "", nil, fmt.Errorf("unencrypted connection")
	}
	if server.Name != a.Host {
		return "", nil, fmt.Errorf("wrong host name: %q does not match expected %q", server.Name, a.Host)
	}
	return "LOGIN", nil, nil
}

// Next responds to server LOGIN challenges.
func (a *LoginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}

	raw := strings.TrimSpace(string(fromServer))
	challenge := strings.ToLower(raw)
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil {
		challenge = strings.ToLower(strings.TrimSpace(string(decoded)))
	}

	switch {
	case strings.Contains(challenge, "username") || strings.Contains(challenge, "user name"):
		return []byte(a.Username), nil
	case strings.Contains(challenge, "password"):
		return []byte(a.Password), nil
	default:
		return nil, fmt.Errorf("unexpected LOGIN challenge %q", raw)
	}
}

// AuthWithFallback negotiates PLAIN or LOGIN. It returns true when PLAIN was
// rejected as an unsupported mechanism and the caller must reconnect and retry
// with LOGIN (RFC 4954 504).
func AuthWithFallback(c AuthClient, host, username, password string) (bool, error) {
	ok, authLine := c.Extension("AUTH")
	mechs := strings.Fields(strings.ToUpper(authLine))
	supportsLogin := ok && slices.Contains(mechs, "LOGIN")
	if supportsLogin && !slices.Contains(mechs, "PLAIN") {
		return false, c.Auth(&LoginAuth{Username: username, Password: password, Host: host})
	}

	plainErr := c.Auth(smtp.PlainAuth("", username, password, host))
	if plainErr == nil {
		return false, nil
	}

	// 504 is the RFC 4954 reply for an unsupported mechanism; providers word
	// its text differently, so match the code rather than the message.
	var tpErr *textproto.Error
	is504 := errors.As(plainErr, &tpErr) && tpErr.Code == 504
	if !is504 && !strings.Contains(strings.ToLower(plainErr.Error()), "unrecognized authentication type") {
		return false, plainErr
	}
	if !supportsLogin {
		return false, plainErr
	}
	return true, plainErr
}

func (c Config) dialTimeout() time.Duration {
	if c.DialTimeout > 0 {
		return c.DialTimeout
	}
	return defaultDialTimeout
}

func (c Config) deadline() time.Duration {
	if c.Deadline > 0 {
		return c.Deadline
	}
	return defaultDeadline
}

func (c Config) openClient() (*smtp.Client, error) {
	addr := net.JoinHostPort(c.Host, c.Port)
	tlsCfg := &tls.Config{
		ServerName:         c.Host,
		InsecureSkipVerify: c.TLSInsecure, //nolint:gosec // explicit opt-in via SMTP_TLS_INSECURE=true
	}

	var conn net.Conn
	var err error
	if c.TLSImplicit {
		dialer := &net.Dialer{Timeout: c.dialTimeout()}
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = net.DialTimeout("tcp", addr, c.dialTimeout())
	}
	if err != nil {
		return nil, fmt.Errorf("smtp dial %s: %w", addr, err)
	}
	if err = conn.SetDeadline(time.Now().Add(c.deadline())); err != nil {
		conn.Close()
		return nil, fmt.Errorf("smtp set deadline: %w", err)
	}

	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("smtp client: %w", err)
	}

	if c.EHLOName != "" {
		if err = client.Hello(c.EHLOName); err != nil {
			client.Close()
			return nil, fmt.Errorf("smtp EHLO %s: %w", c.EHLOName, err)
		}
	}

	if !c.TLSImplicit {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err = client.StartTLS(tlsCfg); err != nil {
				client.Close()
				return nil, fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}
	return client, nil
}

func (c Config) openAuthenticatedClient() (*smtp.Client, error) {
	client, err := c.openClient()
	if err != nil {
		return nil, err
	}
	if c.Username == "" {
		return client, nil
	}

	fallbackToLogin, authErr := AuthWithFallback(clientAdapter{client: client}, c.Host, c.Username, c.Password)
	if authErr == nil {
		return client, nil
	}
	if !fallbackToLogin {
		client.Close()
		return nil, fmt.Errorf("smtp auth: %w", authErr)
	}

	client.Close()
	client, err = c.openClient()
	if err != nil {
		return nil, fmt.Errorf("smtp auth: plain auth failed (%v); login reconnect failed: %w", authErr, err)
	}
	if err = client.Auth(&LoginAuth{Username: c.Username, Password: c.Password, Host: c.Host}); err != nil {
		client.Close()
		return nil, fmt.Errorf("smtp auth: plain auth failed (%v); login auth fallback failed: %w", authErr, err)
	}
	return client, nil
}

// SendHTML delivers an HTML email through the configured relay.
func (c Config) SendHTML(to, subject, htmlBody string) error {
	return c.send(to, subject, "text/html", htmlBody)
}

// SendPlain delivers a plain-text email through the configured relay.
func (c Config) SendPlain(to, subject, textBody string) error {
	return c.send(to, subject, "text/plain", textBody)
}

func (c Config) send(to, subject, contentType, body string) error {
	if strings.TrimSpace(c.From) == "" {
		return fmt.Errorf("SMTP_FROM_EMAIL or RESEND_FROM_EMAIL is required when SMTP_HOST is set")
	}
	if strings.TrimSpace(c.Host) == "" {
		return fmt.Errorf("SMTP_HOST is required")
	}

	client, err := c.openAuthenticatedClient()
	if err != nil {
		return err
	}
	defer client.Close()

	// Probe 8BITMIME after (possible) STARTTLS so the extension list is current.
	// Use quoted-printable for relays that don't advertise 8BITMIME — safer for
	// non-ASCII workspace/inviter names crossing strict or older SMTP hops.
	has8Bit, _ := client.Extension("8BITMIME")
	encodedSubject := mime.QEncoding.Encode("utf-8", subject)
	msgID := fmt.Sprintf("<%d@%s>", time.Now().UnixNano(), c.Host)

	var bodyBytes []byte
	var cte string
	if has8Bit {
		bodyBytes = []byte(body)
		cte = "8bit"
	} else {
		var buf strings.Builder
		qpw := quotedprintable.NewWriter(&buf)
		_, _ = qpw.Write([]byte(body))
		_ = qpw.Close()
		bodyBytes = []byte(buf.String())
		cte = "quoted-printable"
	}

	if err = client.Mail(c.From); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err = client.Rcpt(to); err != nil {
		return fmt.Errorf("smtp RCPT TO <%s>: %w", to, err)
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}
	headers := "From: " + c.From + "\r\n" +
		"To: " + to + "\r\n" +
		"Subject: " + encodedSubject + "\r\n" +
		"Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n" +
		"Message-ID: " + msgID + "\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: " + contentType + "; charset=UTF-8\r\n" +
		"Content-Transfer-Encoding: " + cte + "\r\n" +
		"\r\n"
	if _, err = fmt.Fprintf(w, "%s%s", headers, bodyBytes); err != nil {
		return fmt.Errorf("smtp write body: %w", err)
	}
	if err = w.Close(); err != nil {
		return fmt.Errorf("smtp end data: %w", err)
	}
	return client.Quit()
}
