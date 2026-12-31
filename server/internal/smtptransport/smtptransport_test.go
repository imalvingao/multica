package smtptransport

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixtureMessage struct {
	From string
	To   string
	Data string
}

type smtpFixture struct {
	t           *testing.T
	listener    net.Listener
	addr        string
	tlsConfig   *tls.Config
	implicit    bool
	startTLS    bool
	authMechs   string
	rejectPlain bool
	user        string
	pass        string

	mu            sync.Mutex
	ehloNames     []string
	plainAttempts int
	loginAttempts int
	sawTLS        bool
	messages      []fixtureMessage
}

func newTestCertificate(t *testing.T) tls.Certificate {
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

func startSMTPFixture(t *testing.T, cfg *smtpFixture) *smtpFixture {
	t.Helper()
	cfg.t = t
	cfg.tlsConfig = &tls.Config{Certificates: []tls.Certificate{newTestCertificate(t)}, MinVersion: tls.VersionTLS12}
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

func (s *smtpFixture) hostPort() (string, string) {
	host, port, _ := net.SplitHostPort(s.addr)
	return host, port
}

func (s *smtpFixture) handle(conn net.Conn) {
	defer conn.Close()
	if !s.implicit {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}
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
		case upper == "HELO":
			writeLine("250 fixture")
		case strings.HasPrefix(upper, "STARTTLS"):
			if !s.startTLS || tlsActive {
				writeLine("454 TLS not available")
				continue
			}
			writeLine("220 Ready to start TLS")
			_ = rw.Flush()
			tlsConn := tls.Server(conn, s.tlsConfig)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			rw = bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
			tlsActive = true
			s.mu.Lock()
			s.sawTLS = true
			s.mu.Unlock()
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			s.mu.Lock()
			s.plainAttempts++
			s.mu.Unlock()
			if s.rejectPlain {
				writeLine("504 5.7.4 Unrecognized authentication type")
				continue
			}
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "AUTH LOGIN"):
			s.mu.Lock()
			s.loginAttempts++
			s.mu.Unlock()
			writeLine("334 VXNlcm5hbWU6")
			userLine := readLine()
			userBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(userLine))
			writeLine("334 UGFzc3dvcmQ6")
			passLine := readLine()
			passBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(passLine))
			if string(userBytes) == s.user && string(passBytes) == s.pass {
				writeLine("235 2.7.0 Authentication successful")
			} else {
				writeLine("535 5.7.8 Authentication failed")
			}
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
			s.messages = append(s.messages, fixtureMessage{Data: b.String()})
			s.mu.Unlock()
			writeLine("250 OK")
		case strings.HasPrefix(upper, "QUIT"):
			writeLine("221 bye")
			return
		case upper == "*":
			writeLine("501 authentication cancelled")
		default:
			s.t.Logf("unhandled SMTP command: %q", line)
			writeLine("500 unrecognized command")
		}
	}
}

func TestConfigFromEnv_ParsesSharedTLSAndAuthOptions(t *testing.T) {
	t.Setenv("SMTP_HOST", "smtp.example.test")
	t.Setenv("SMTP_PORT", "")
	t.Setenv("SMTP_USERNAME", "user")
	t.Setenv("SMTP_PASSWORD", "pass")
	t.Setenv("SMTP_FROM_EMAIL", "from@example.test")
	t.Setenv("SMTP_TLS", "")
	t.Setenv("SMTP_TLS_INSECURE", "")
	t.Setenv("SMTP_EHLO_NAME", "mail.example.test")

	cfg, warnings := ConfigFromEnv("25")
	if cfg.Port != "25" || cfg.From != "from@example.test" || cfg.TLSImplicit || cfg.TLSInsecure {
		t.Fatalf("unexpected default config: %+v", cfg)
	}
	if cfg.EHLOName != "mail.example.test" {
		t.Fatalf("EHLO name = %q", cfg.EHLOName)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	t.Setenv("SMTP_PORT", "465")
	cfg, _ = ConfigFromEnv("25")
	if !cfg.TLSImplicit {
		t.Fatal("port 465 should default to implicit TLS")
	}

	t.Setenv("SMTP_TLS", "starttls")
	cfg, _ = ConfigFromEnv("25")
	if cfg.TLSImplicit {
		t.Fatal("explicit starttls must override port 465 default")
	}

	t.Setenv("SMTP_TLS_INSECURE", "true")
	cfg, _ = ConfigFromEnv("25")
	if !cfg.TLSInsecure {
		t.Fatal("SMTP_TLS_INSECURE=true must opt in to skipped verification")
	}
}

func TestSendHTML_StrictTLSRejectsSelfSignedCertificate(t *testing.T) {
	for _, implicit := range []bool{false, true} {
		t.Run(fmt.Sprintf("implicit=%v", implicit), func(t *testing.T) {
			srv := startSMTPFixture(t, &smtpFixture{implicit: implicit, startTLS: !implicit})
			host, port := srv.hostPort()
			cfg := Config{
				Host:        host,
				Port:        port,
				From:        "from@example.test",
				TLSImplicit: implicit,
			}
			err := cfg.SendHTML("to@example.test", "Subject", "<p>body</p>")
			if err == nil {
				t.Fatal("expected strict TLS verification to reject the self-signed fixture")
			}
			if !strings.Contains(strings.ToLower(err.Error()), "certificate") && !strings.Contains(strings.ToLower(err.Error()), "x509") {
				t.Fatalf("expected certificate verification error, got: %v", err)
			}
			srv.mu.Lock()
			messageCount := len(srv.messages)
			srv.mu.Unlock()
			if messageCount != 0 {
				t.Fatalf("message must not be delivered after certificate rejection")
			}
		})
	}
}

func TestSendHTML_InsecureOptInDeliversOverSTARTTLS(t *testing.T) {
	srv := startSMTPFixture(t, &smtpFixture{startTLS: true, authMechs: "PLAIN LOGIN", user: "user", pass: "pass"})
	host, port := srv.hostPort()
	cfg := Config{
		Host:        host,
		Port:        port,
		Username:    "user",
		Password:    "pass",
		From:        "from@example.test",
		EHLOName:    "client.example.test",
		TLSInsecure: true,
	}
	if err := cfg.SendHTML("to@example.test", "Subject", "<p>Hello</p>"); err != nil {
		t.Fatalf("send with explicit insecure opt-in failed: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if !srv.sawTLS {
		t.Fatal("expected STARTTLS upgrade")
	}
	if len(srv.ehloNames) == 0 || srv.ehloNames[0] != "client.example.test" {
		t.Fatalf("expected configured EHLO name, got %v", srv.ehloNames)
	}
	if len(srv.messages) != 1 || !strings.Contains(srv.messages[0].Data, "Hello") {
		t.Fatalf("expected delivered message, got %+v", srv.messages)
	}
}

func TestSendPlain_ImplicitTLSAndAuthFallback(t *testing.T) {
	srv := startSMTPFixture(t, &smtpFixture{
		implicit:    true,
		authMechs:   "PLAIN LOGIN",
		rejectPlain: true,
		user:        "user",
		pass:        "pass",
	})
	host, port := srv.hostPort()
	cfg := Config{
		Host:        host,
		Port:        port,
		Username:    "user",
		Password:    "pass",
		From:        "from@example.test",
		TLSInsecure: true,
		TLSImplicit: true,
	}
	if err := cfg.SendPlain("to@example.test", "Your code", "secret-code-123456"); err != nil {
		t.Fatalf("implicit TLS send with LOGIN fallback failed: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.plainAttempts != 1 || srv.loginAttempts != 1 {
		t.Fatalf("expected PLAIN attempt followed by LOGIN fallback, got plain=%d login=%d", srv.plainAttempts, srv.loginAttempts)
	}
	if len(srv.messages) != 1 || !strings.Contains(srv.messages[0].Data, "secret-code-123456") {
		t.Fatalf("expected delivered verification body, got %+v", srv.messages)
	}
}

func TestSend_DoesNotLeakBodyOrPasswordInDiagnostics(t *testing.T) {
	// A closed port forces a dial error away from any SMTP server.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, port, _ := net.SplitHostPort(l.Addr().String())
	_ = l.Close()

	cfg := Config{
		Host:        host,
		Port:        port,
		Username:    "user",
		Password:    "super-secret-password",
		From:        "from@example.test",
		TLSInsecure: true,
	}
	err = cfg.SendPlain("to@example.test", "Your code", "verification-code-987654")
	if err == nil {
		t.Fatal("expected dial failure")
	}
	for _, secret := range []string{"verification-code-987654", "super-secret-password"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("diagnostic error leaked secret: %v", err)
		}
	}
}
