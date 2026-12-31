package notify

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type notifySMTPFixture struct {
	listener      net.Listener
	addr          string
	tlsConfig     *tls.Config
	implicit      bool
	startTLS      bool
	authMechs     string
	rejectPlain   bool
	mu            sync.Mutex
	ehloNames     []string
	plainAttempts atomic.Int32
	loginAttempts atomic.Int32
	messages      []string
}

func notifyTestCert(t *testing.T) tls.Certificate {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}

func startNotifySMTPFixture(t *testing.T, cfg *notifySMTPFixture) *notifySMTPFixture {
	t.Helper()
	cfg.tlsConfig = &tls.Config{Certificates: []tls.Certificate{notifyTestCert(t)}, MinVersion: tls.VersionTLS12}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	if cfg.implicit {
		l = tls.NewListener(l, cfg.tlsConfig)
	}
	cfg.listener = l
	cfg.addr = l.Addr().String()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go cfg.handle(conn)
		}
	}()
	t.Cleanup(func() {
		_ = l.Close()
		<-done
	})
	return cfg
}

func (s *notifySMTPFixture) handle(conn net.Conn) {
	defer conn.Close()
	rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
	writeLine := func(format string, args ...any) {
		fmt.Fprintf(rw, format+"\r\n", args...)
		_ = rw.Flush()
	}
	readLine := func() string {
		line, err := rw.ReadString('\n')
		if err != nil {
			return ""
		}
		return strings.TrimRight(line, "\r\n")
	}
	tlsActive := s.implicit
	writeLine("220 fixture ESMTP")
	for {
		line := readLine()
		if line == "" {
			return
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			name := strings.TrimSpace(line[len("EHLO"):])
			s.mu.Lock()
			s.ehloNames = append(s.ehloNames, name)
			s.mu.Unlock()
			writeLine("250-fixture Hello")
			if s.startTLS && !tlsActive {
				writeLine("250-STARTTLS")
			}
			if s.authMechs != "" {
				writeLine("250-AUTH " + s.authMechs)
			}
			writeLine("250-8BITMIME")
			writeLine("250 OK")
		case strings.HasPrefix(upper, "STARTTLS"):
			writeLine("220 Ready to start TLS")
			_ = rw.Flush()
			tlsConn := tls.Server(conn, s.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
			tlsActive = true
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			s.plainAttempts.Add(1)
			if s.rejectPlain {
				writeLine("504 5.7.4 Unrecognized authentication type")
				continue
			}
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			s.loginAttempts.Add(1)
			writeLine("334 VXNlcm5hbWU6")
			_ = readLine()
			writeLine("334 UGFzc3dvcmQ6")
			_ = readLine()
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 Start mail input; end with <CRLF>.<CRLF>")
			var b strings.Builder
			for {
				dataLine, err := rw.ReadString('\n')
				if err != nil {
					return
				}
				if strings.TrimRight(dataLine, "\r\n") == "." {
					break
				}
				b.WriteString(dataLine)
			}
			s.mu.Lock()
			s.messages = append(s.messages, b.String())
			s.mu.Unlock()
			writeLine("250 OK")
		case strings.HasPrefix(upper, "QUIT"):
			writeLine("221 bye")
			return
		case upper == "*":
			writeLine("501 authentication cancelled")
		default:
			writeLine("500 unrecognized command")
		}
	}
}

func (s *notifySMTPFixture) recordMessage() (string, int, []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	msg := ""
	if len(s.messages) > 0 {
		msg = s.messages[0]
	}
	return msg, len(s.messages), append([]string(nil), s.ehloNames...)
}

func setNotifySMTPEnv(t *testing.T, host, port string) {
	t.Helper()
	t.Setenv("APP_ENV", "test")
	t.Setenv("SMTP_HOST", host)
	t.Setenv("SMTP_PORT", port)
	t.Setenv("SMTP_USERNAME", "user@example.test")
	t.Setenv("SMTP_PASSWORD", "synthetic-password")
	t.Setenv("SMTP_FROM_EMAIL", "noreply@example.test")
	t.Setenv("RESEND_FROM_EMAIL", "")
	t.Setenv("SMTP_TLS", "")
	t.Setenv("SMTP_TLS_INSECURE", "")
	t.Setenv("SMTP_EHLO_NAME", "")
	t.Setenv("SMTP_USE_LOG_MODE", "")
	t.Setenv("RESEND_API_KEY", "")
}

func TestDispatcherSendSMTPStrictTLSRejectsSelfSigned(t *testing.T) {
	srv := startNotifySMTPFixture(t, &notifySMTPFixture{startTLS: true, authMechs: "PLAIN LOGIN"})
	host, port, _ := net.SplitHostPort(srv.addr)
	setNotifySMTPEnv(t, host, port)

	d := NewDispatcher()
	mode, err := d.Send(context.Background(), "email", "member@example.test", "tenant_apply_email", "482913", "req-strict")
	if mode != ModeSMTP {
		t.Fatalf("mode = %q, want smtp", mode)
	}
	if err == nil {
		t.Fatal("expected strict TLS verification to reject the self-signed fixture")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "certificate") && !strings.Contains(strings.ToLower(err.Error()), "x509") {
		t.Fatalf("expected certificate error, got: %v", err)
	}
	if _, count, _ := srv.recordMessage(); count != 0 {
		t.Fatalf("message must not be delivered after certificate rejection")
	}
}

func TestDispatcherSendSMTPInsecureOptInUsesEHLOAndSTARTTLS(t *testing.T) {
	srv := startNotifySMTPFixture(t, &notifySMTPFixture{startTLS: true, authMechs: "PLAIN LOGIN"})
	host, port, _ := net.SplitHostPort(srv.addr)
	setNotifySMTPEnv(t, host, port)
	t.Setenv("SMTP_TLS_INSECURE", "true")
	t.Setenv("SMTP_EHLO_NAME", "onboarding.example.test")

	d := NewDispatcher()
	mode, err := d.Send(context.Background(), "email", "member@example.test", "tenant_apply_email", "482913", "req-ok")
	if mode != ModeSMTP || err != nil {
		t.Fatalf("Send = (%q, %v), want smtp/nil", mode, err)
	}
	msg, count, ehloNames := srv.recordMessage()
	if count != 1 {
		t.Fatalf("delivered messages = %d, want 1", count)
	}
	if len(ehloNames) == 0 || ehloNames[0] != "onboarding.example.test" {
		t.Fatalf("EHLO names = %v, want configured onboarding.example.test", ehloNames)
	}
	if !strings.Contains(msg, "Your Multica verification code") || !strings.Contains(msg, "Content-Type: text/plain") {
		t.Fatalf("unexpected delivered verification message format")
	}
	if !strings.Contains(msg, "Your verification code is 482913. This code expires in 10 minutes.") {
		t.Fatalf("unexpected delivered verification email body")
	}
}

func TestDispatcherSendSMTPImplicitTLSAuthFallback(t *testing.T) {
	srv := startNotifySMTPFixture(t, &notifySMTPFixture{
		implicit:    true,
		authMechs:   "PLAIN LOGIN",
		rejectPlain: true,
	})
	host, port, _ := net.SplitHostPort(srv.addr)
	setNotifySMTPEnv(t, host, port)
	t.Setenv("SMTP_TLS", "implicit")
	t.Setenv("SMTP_TLS_INSECURE", "true")

	d := NewDispatcher()
	mode, err := d.Send(context.Background(), "email", "member@example.test", "tenant_apply_email", "482913", "req-implicit")
	if mode != ModeSMTP || err != nil {
		t.Fatalf("Send = (%q, %v), want smtp/nil", mode, err)
	}
	if srv.plainAttempts.Load() != 1 || srv.loginAttempts.Load() != 1 {
		t.Fatalf("expected PLAIN then LOGIN fallback, got plain=%d login=%d", srv.plainAttempts.Load(), srv.loginAttempts.Load())
	}
	if _, count, _ := srv.recordMessage(); count != 1 {
		t.Fatalf("delivered messages = %d, want 1", count)
	}
}

func TestDispatcherSendSMTPDoesNotLeakVerificationCode(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()
	setNotifySMTPEnv(t, host, port)

	d := NewDispatcher()
	_, err = d.Send(context.Background(), "email", "member@example.test", "tenant_apply_email", "482913", "req-dial")
	if err == nil {
		t.Fatal("expected dial failure")
	}
	if strings.Contains(err.Error(), "482913") {
		t.Fatalf("diagnostic error leaked verification code")
	}
}
