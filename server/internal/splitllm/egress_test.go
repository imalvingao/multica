package splitllm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const probeBaseURL = "https://api.example.com/v1"

func testPolicy(t *testing.T) EgressPolicy {
	t.Helper()
	policy, err := NewEgressPolicy(probeBaseURL)
	if err != nil {
		t.Fatalf("NewEgressPolicy(%q): %v", probeBaseURL, err)
	}
	return policy
}

func verifiedTLSState() *tls.ConnectionState {
	return &tls.ConnectionState{
		HandshakeComplete: true,
		VerifiedChains:    [][]*x509.Certificate{{&x509.Certificate{}}},
	}
}

func validChatRequest(method string) *http.Request {
	req, _ := http.NewRequest(method, "https://api.example.com/v1/chat/completions", strings.NewReader(validChatBody()))
	req.Header.Set("Authorization", "Bearer test-token")
	req.Header.Set("Content-Type", "application/json")
	return req
}

func validChatBody() string {
	return `{"model":"model-a","messages":[{"role":"system","content":"system template"},{"role":"user","content":"{\"step\":\"epic\"}"}],"max_completion_tokens":128,"n":1,"store":false}`
}

func TestNewEgressPolicyMatrix(t *testing.T) {
	accepted := []struct {
		raw  string
		host string
		port string
		path string
	}{
		{"https://api.example.com/v1", "api.example.com", "443", "/v1/chat/completions"},
		{"https://api.example.com", "api.example.com", "443", "/chat/completions"},
		{"https://api.example.com:8443/v1", "api.example.com", "8443", "/v1/chat/completions"},
		{"https://API.EXAMPLE.COM/v1", "api.example.com", "443", "/v1/chat/completions"},
		{"https://93.184.216.34/v1", "93.184.216.34", "443", "/v1/chat/completions"},
		{"https://[2606:2800:220:1:248:1893:25c8:1946]/v1", "2606:2800:220:1:248:1893:25c8:1946", "443", "/v1/chat/completions"},
	}
	for _, tc := range accepted {
		t.Run("accept "+tc.raw, func(t *testing.T) {
			policy, err := NewEgressPolicy(tc.raw)
			if err != nil {
				t.Fatalf("unexpected rejection: %v", err)
			}
			if policy.Host() != tc.host || policy.Port() != tc.port || policy.EndpointPath() != tc.path {
				t.Fatalf("policy = %s %s %s, want %s %s %s", policy.Host(), policy.Port(), policy.EndpointPath(), tc.host, tc.port, tc.path)
			}
			if !strings.HasPrefix(policy.EndpointURL(), "https://") || !strings.HasSuffix(policy.EndpointURL(), tc.path) {
				t.Fatalf("endpoint URL = %q", policy.EndpointURL())
			}
		})
	}

	rejected := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"leading space", " https://api.example.com/v1"},
		{"trailing space", "https://api.example.com/v1 "},
		{"trailing slash", "https://api.example.com/v1/"},
		{"trailing slash root", "https://api.example.com/"},
		{"http", "http://api.example.com/v1"},
		{"ftp", "ftp://api.example.com/v1"},
		{"no scheme", "api.example.com/v1"},
		{"opaque", "https:api.example.com"},
		{"missing host", "https:///v1"},
		{"localhost", "https://localhost/v1"},
		{"localhost subdomain", "https://api.localhost/v1"},
		{"loopback v4", "https://127.0.0.1/v1"},
		{"loopback v6", "https://[::1]/v1"},
		{"private 10", "https://10.1.2.3/v1"},
		{"private 172", "https://172.16.0.1/v1"},
		{"private 192", "https://192.168.1.1/v1"},
		{"link local metadata", "https://169.254.169.254/latest"},
		{"metadata v6", "https://[fd00:ec2::254]/latest"},
		{"unique local v6", "https://[fc00::1]/v1"},
		{"cgnat", "https://100.64.0.1/v1"},
		{"unspecified", "https://0.0.0.0/v1"},
		{"documentation", "https://192.0.2.10/v1"},
		{"multicast", "https://224.0.0.1/v1"},
		{"userinfo", "https://user:pass@api.example.com/v1"},
		{"query", "https://api.example.com/v1?x=1"},
		{"force query", "https://api.example.com/v1?"},
		{"fragment", "https://api.example.com/v1#frag"},
		{"bad host underscore", "https://api_example.com/v1"},
		{"bad host dot", "https://api..example.com/v1"},
		{"trailing dot", "https://api.example.com./v1"},
		{"empty port", "https://api.example.com:/v1"},
		{"zero port", "https://api.example.com:0/v1"},
		{"leading zero port", "https://api.example.com:0443/v1"},
		{"too large port", "https://api.example.com:70000/v1"},
		{"non numeric port", "https://api.example.com:abc/v1"},
		{"double slash path", "https://api.example.com//v1"},
		{"path traversal", "https://api.example.com/v1/../admin"},
		{"dot path", "https://api.example.com/./v1"},
		{"path percent", "https://api.example.com/v1%2fchat"},
		{"path backslash", "https://api.example.com/v1\\chat"},
		{"path space encoded", "https://api.example.com/v1%20x"},
	}
	for _, tc := range rejected {
		t.Run("reject "+tc.name, func(t *testing.T) {
			if _, err := NewEgressPolicy(tc.raw); err == nil {
				t.Fatalf("NewEgressPolicy(%q) accepted, want rejection", tc.raw)
			}
		})
	}
}

func TestIsPublicEgressIPMatrix(t *testing.T) {
	public := []string{
		"93.184.216.34", "8.8.8.8", "1.1.1.1", "172.32.0.1", "100.128.0.1",
		"2606:2800:220:1:248:1893:25c8:1946", "2001:4860:4860::8888",
	}
	for _, raw := range public {
		if ip := net.ParseIP(raw); ip == nil || !IsPublicEgressIP(ip) {
			t.Fatalf("%s must be public", raw)
		}
	}
	private := []string{
		"", "0.0.0.0", "10.0.0.1", "100.64.0.1", "127.0.0.1", "169.254.169.254",
		"172.16.0.1", "192.168.0.1", "192.0.0.1", "192.0.2.1", "198.18.0.1",
		"198.51.100.1", "203.0.113.1", "224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::1", "::", "fe80::1", "fc00::1", "fd00:ec2::254", "ff02::1",
		"2001:db8::1", "2001::1", "100::1", "2002:0a00:0001::1", "2002:c0a8:0101::1",
	}
	for _, raw := range private {
		if raw == "" {
			if IsPublicEgressIP(nil) {
				t.Fatalf("nil ip must be rejected")
			}
			continue
		}
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("parse %s", raw)
		}
		if IsPublicEgressIP(ip) {
			t.Fatalf("%s must be rejected", raw)
		}
	}
}

func TestValidateRequestMatrix(t *testing.T) {
	policy := testPolicy(t)
	if err := policy.ValidateRequest(validChatRequest(http.MethodPost)); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*http.Request)
	}{
		{"nil", nil},
		{"method get", func(r *http.Request) { r.Method = http.MethodGet }},
		{"method put", func(r *http.Request) { r.Method = http.MethodPut }},
		{"different host", func(r *http.Request) { r.URL.Host = "evil.example.com" }},
		{"sibling subdomain", func(r *http.Request) { r.URL.Host = "api.example.com.evil.test" }},
		{"different port", func(r *http.Request) { r.URL.Host = "api.example.com:8443" }},
		{"different path", func(r *http.Request) { r.URL.Path = "/v1/completions" }},
		{"escape path", func(r *http.Request) { r.URL.Path = "/v1/chat/completions/../x" }},
		{"raw path set", func(r *http.Request) { r.URL.RawPath = "/v1/chat%2fcompletions" }},
		{"query", func(r *http.Request) { r.URL.RawQuery = "a=1" }},
		{"fragment", func(r *http.Request) { r.URL.Fragment = "x" }},
		{"http scheme", func(r *http.Request) { r.URL.Scheme = "http" }},
		{"userinfo", func(r *http.Request) { r.URL.User = url.UserPassword("u", "p") }},
		{"host header mismatch", func(r *http.Request) { r.Host = "evil.example.com" }},
		{"proxy authorization", func(r *http.Request) { r.Header.Set("Proxy-Authorization", "Basic x") }},
		{"proxy connection", func(r *http.Request) { r.Header.Set("Proxy-Connection", "keep-alive") }},
		{"x proxy header", func(r *http.Request) { r.Header.Set("X-Custom-Proxy", "http://proxy") }},
		{"cookie", func(r *http.Request) { r.Header.Set("Cookie", "a=b") }},
		{"x api key", func(r *http.Request) { r.Header.Set("X-Api-Key", "k") }},
		{"api key", func(r *http.Request) { r.Header.Set("Api-Key", "k") }},
		{"missing auth", func(r *http.Request) { r.Header.Del("Authorization") }},
		{"basic auth", func(r *http.Request) { r.Header.Set("Authorization", "Basic abc") }},
		{"empty bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer ") }},
		{"double auth", func(r *http.Request) { r.Header.Add("Authorization", "Bearer other") }},
		{"missing content type", func(r *http.Request) { r.Header.Del("Content-Type") }},
		{"text content type", func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }},
		{"double content type", func(r *http.Request) { r.Header.Add("Content-Type", "application/json") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var req *http.Request
			if tc.mutate == nil {
				req = nil
			} else {
				req = validChatRequest(http.MethodPost)
				tc.mutate(req)
			}
			err := policy.ValidateRequest(req)
			if err == nil {
				t.Fatalf("request accepted, want rejection")
			}
			if !errors.Is(err, ErrEgressDenied) {
				t.Fatalf("error = %v, want ErrEgressDenied", err)
			}
		})
	}
}

func TestValidateOutboundChatBodyMatrix(t *testing.T) {
	if err := validateOutboundChatBody([]byte(validChatBody())); err != nil {
		t.Fatalf("valid body rejected: %v", err)
	}
	// Optional fields that the SDK may emit are allowed only in the safe form.
	withStreamFalse := `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"stream":false,"thinking":{"type":"disabled"}}`
	if err := validateOutboundChatBody([]byte(withStreamFalse)); err != nil {
		t.Fatalf("stream false and thinking disabled rejected: %v", err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"empty", ""},
		{"not object", `[]`},
		{"duplicate key", `{"model":"model-a","model":"model-b","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"trailing", validChatBody() + `{}`},
		{"unknown top field", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"tools":[]}`},
		{"tool choice", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"tool_choice":"auto"}`},
		{"function call field", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"functions":[]}`},
		{"temperature", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"temperature":1}`},
		{"missing model", `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"model control char", `{"model":"model\u0001","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"model too long", `{"model":"` + strings.Repeat("a", 129) + `","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"one message", `{"model":"model-a","messages":[{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"three messages", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"},{"role":"user","content":"u2"}],"max_completion_tokens":128}`},
		{"system not first", `{"model":"model-a","messages":[{"role":"user","content":"u"},{"role":"system","content":"s"}],"max_completion_tokens":128}`},
		{"assistant role", `{"model":"model-a","messages":[{"role":"assistant","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"content array", `{"model":"model-a","messages":[{"role":"system","content":[{"type":"text","text":"s"}]},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"content empty", `{"model":"model-a","messages":[{"role":"system","content":" "},{"role":"user","content":"u"}],"max_completion_tokens":128}`},
		{"missing max tokens", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}]}`},
		{"zero max tokens", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":0}`},
		{"n two", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"n":2}`},
		{"stream true", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"stream":true}`},
		{"store true", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"store":true}`},
		{"thinking enabled", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"thinking":{"type":"enabled"}}`},
		{"thinking unknown", `{"model":"model-a","messages":[{"role":"system","content":"s"},{"role":"user","content":"u"}],"max_completion_tokens":128,"thinking":{"type":"disabled","budget":10}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOutboundChatBody([]byte(tc.body))
			if err == nil {
				t.Fatalf("body accepted, want rejection")
			}
			if !errors.Is(err, ErrEgressDenied) {
				t.Fatalf("error = %v, want ErrEgressDenied", err)
			}
		})
	}
}

func TestEgressGuardRejectsRedirectAndUnverifiedTLS(t *testing.T) {
	policy := testPolicy(t)
	cases := []struct {
		name   string
		status int
		tls    *tls.ConnectionState
		want   error
	}{
		{"redirect 302", http.StatusFound, verifiedTLSState(), ErrEgressRedirect},
		{"redirect 301", http.StatusMovedPermanently, verifiedTLSState(), ErrEgressRedirect},
		{"redirect 307", http.StatusTemporaryRedirect, verifiedTLSState(), ErrEgressRedirect},
		{"no tls state", http.StatusOK, nil, ErrEgressTLS},
		{"handshake incomplete", http.StatusOK, &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{}}}, ErrEgressTLS},
		{"no verified chains", http.StatusOK, &tls.ConnectionState{HandshakeComplete: true}, ErrEgressTLS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: tc.status,
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader("{}")),
					TLS:        tc.tls,
					Request:    req,
				}, nil
			})
			client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base})
			if err != nil {
				t.Fatalf("client: %v", err)
			}
			resp, err := client.Do(validChatRequest(http.MethodPost))
			if err == nil {
				resp.Body.Close()
				t.Fatalf("request accepted, want %v", tc.want)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestEgressGuardRejectsBadRequestBodyBeforeBase(t *testing.T) {
	policy := testPolicy(t)
	called := 0
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		called++
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`)), TLS: verifiedTLSState(), Request: req}, nil
	})
	client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	req := validChatRequest(http.MethodPost)
	req.Body = io.NopCloser(strings.NewReader(`{"model":"model-a","messages":[],"max_completion_tokens":1}`))
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatalf("bad body accepted")
	}
	if called != 0 {
		t.Fatalf("base transport called %d times, want 0", called)
	}
	if !errors.Is(err, ErrEgressDenied) {
		t.Fatalf("error = %v, want ErrEgressDenied", err)
	}
}

func TestEgressGuardResponseSizeLimit(t *testing.T) {
	policy := testPolicy(t)
	t.Run("content length over limit", func(t *testing.T) {
		base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    200,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader(strings.Repeat("a", 64))),
				ContentLength: 64,
				TLS:           verifiedTLSState(),
				Request:       req,
			}, nil
		})
		client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base, MaxResponseBytes: 32})
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		resp, err := client.Do(validChatRequest(http.MethodPost))
		if err == nil {
			resp.Body.Close()
			t.Fatalf("oversized content length accepted")
		}
		if !errors.Is(err, ErrResponseTooLarge) {
			t.Fatalf("error = %v, want ErrResponseTooLarge", err)
		}
	})
	t.Run("streamed body over limit", func(t *testing.T) {
		base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    200,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader(strings.Repeat("a", 64))),
				ContentLength: -1,
				TLS:           verifiedTLSState(),
				Request:       req,
			}, nil
		})
		client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base, MaxResponseBytes: 32})
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		resp, err := client.Do(validChatRequest(http.MethodPost))
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		_, readErr := io.ReadAll(resp.Body)
		if !errors.Is(readErr, ErrResponseTooLarge) {
			t.Fatalf("read error = %v, want ErrResponseTooLarge", readErr)
		}
	})
	t.Run("exact limit accepted", func(t *testing.T) {
		base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    200,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader(strings.Repeat("a", 32))),
				ContentLength: -1,
				TLS:           verifiedTLSState(),
				Request:       req,
			}, nil
		})
		client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base, MaxResponseBytes: 32})
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		resp, err := client.Do(validChatRequest(http.MethodPost))
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(resp.Body)
		if readErr != nil || len(data) != 32 {
			t.Fatalf("read = %d bytes, %v; want 32 bytes, nil", len(data), readErr)
		}
	})
	t.Run("empty body after exact limit accepted", func(t *testing.T) {
		base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    200,
				Header:        make(http.Header),
				Body:          io.NopCloser(strings.NewReader("")),
				ContentLength: -1,
				TLS:           verifiedTLSState(),
				Request:       req,
			}, nil
		})
		client, err := NewEgressHTTPClient(policy, EgressOptions{BaseTransport: base, MaxResponseBytes: 32})
		if err != nil {
			t.Fatalf("client: %v", err)
		}
		resp, err := client.Do(validChatRequest(http.MethodPost))
		if err != nil {
			t.Fatalf("do: %v", err)
		}
		defer resp.Body.Close()
		data, readErr := io.ReadAll(resp.Body)
		if readErr != nil || len(data) != 0 {
			t.Fatalf("read = %d bytes, %v; want 0 bytes, nil", len(data), readErr)
		}
	})
}

func TestEgressHardenedTransportConfig(t *testing.T) {
	policy := testPolicy(t)
	transport := newEgressTransport(policy, EgressOptions{})
	if transport.Proxy != nil {
		t.Fatalf("proxy must be disabled")
	}
	if transport.TLSClientConfig == nil {
		t.Fatalf("TLS config is missing")
	}
	if transport.TLSClientConfig.InsecureSkipVerify {
		t.Fatalf("TLS verification must not be skipped")
	}
	if transport.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		t.Fatalf("TLS minimum version = %x, want >= TLS 1.2", transport.TLSClientConfig.MinVersion)
	}
	if transport.TLSClientConfig.ServerName != policy.Host() {
		t.Fatalf("TLS server name = %q, want %q", transport.TLSClientConfig.ServerName, policy.Host())
	}
	if !transport.ForceAttemptHTTP2 {
		t.Fatalf("HTTP/2 should remain enabled")
	}
	if transport.MaxResponseHeaderBytes != 64<<10 {
		t.Fatalf("max response header bytes = %d", transport.MaxResponseHeaderBytes)
	}
	if transport.DialContext == nil {
		t.Fatalf("guarded dialer is missing")
	}
}

type fakeResolver struct {
	addrs []net.IPAddr
	err   error
}

func (f fakeResolver) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f.addrs, f.err
}

type fakeConn struct {
	remote net.Addr
	closed bool
}

func (c *fakeConn) Read([]byte) (int, error)    { return 0, io.EOF }
func (c *fakeConn) Write(p []byte) (int, error) { return len(p), nil }
func (c *fakeConn) Close() error                { c.closed = true; return nil }
func (c *fakeConn) LocalAddr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(93, 184, 216, 34), Port: 443}
}
func (c *fakeConn) RemoteAddr() net.Addr             { return c.remote }
func (c *fakeConn) SetDeadline(time.Time) error      { return nil }
func (c *fakeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *fakeConn) SetWriteDeadline(time.Time) error { return nil }

func TestDialEgressPinsResolvedPublicAddress(t *testing.T) {
	policy := testPolicy(t)
	resolver := fakeResolver{addrs: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("93.184.216.35")}}}
	var dialed []string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = append(dialed, network+" "+addr)
		host, _, _ := net.SplitHostPort(addr)
		return &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP(host), Port: 443}}, nil
	}
	conn, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:443")
	if err != nil {
		t.Fatalf("dialEgress: %v", err)
	}
	if conn == nil {
		t.Fatalf("connection is nil")
	}
	if len(dialed) != 1 || dialed[0] != "tcp 93.184.216.34:443" {
		t.Fatalf("dial calls = %v, want resolved public IP pinned", dialed)
	}

	t.Run("wrong host refused", func(t *testing.T) {
		called := false
		dial := func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not dial")
		}
		if _, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "evil.example.com:443"); !errors.Is(err, ErrEgressDenied) || called {
			t.Fatalf("error = %v, dialed = %v", err, called)
		}
	})
	t.Run("wrong port refused", func(t *testing.T) {
		called := false
		dial := func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not dial")
		}
		if _, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:8443"); !errors.Is(err, ErrEgressDenied) || called {
			t.Fatalf("error = %v, dialed = %v", err, called)
		}
	})
	t.Run("unsupported network refused", func(t *testing.T) {
		if _, err := dialEgress(context.Background(), policy, resolver, nil, nil, "unix", "/tmp/sock"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("private resolution refused", func(t *testing.T) {
		called := false
		dial := func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not dial")
		}
		bad := fakeResolver{addrs: []net.IPAddr{{IP: net.ParseIP("10.0.0.5")}}}
		if _, err := dialEgress(context.Background(), policy, bad, nil, dial, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) || called {
			t.Fatalf("error = %v, dialed = %v", err, called)
		}
	})
	t.Run("mixed public and private resolution refused", func(t *testing.T) {
		called := false
		dial := func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not dial")
		}
		mixed := fakeResolver{addrs: []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}, {IP: net.ParseIP("169.254.169.254")}}}
		if _, err := dialEgress(context.Background(), policy, mixed, nil, dial, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) || called {
			t.Fatalf("error = %v, dialed = %v", err, called)
		}
	})
	t.Run("empty resolution refused", func(t *testing.T) {
		empty := fakeResolver{}
		if _, err := dialEgress(context.Background(), policy, empty, nil, nil, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("resolver error propagates", func(t *testing.T) {
		failing := fakeResolver{err: errors.New("dns failure")}
		if _, err := dialEgress(context.Background(), policy, failing, nil, nil, "tcp", "api.example.com:443"); err == nil || !strings.Contains(err.Error(), "resolve") {
			t.Fatalf("error = %v, want resolution error", err)
		}
	})
	t.Run("peer mismatch refused and closed", func(t *testing.T) {
		conn := &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("93.184.216.99"), Port: 443}}
		dial := func(context.Context, string, string) (net.Conn, error) { return conn, nil }
		if _, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("error = %v", err)
		}
		if !conn.closed {
			t.Fatalf("mismatched connection must be closed")
		}
	})
	t.Run("private peer refused and closed", func(t *testing.T) {
		conn := &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.20"), Port: 443}}
		dial := func(context.Context, string, string) (net.Conn, error) { return conn, nil }
		if _, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) {
			t.Fatalf("error = %v", err)
		}
		if !conn.closed {
			t.Fatalf("private peer connection must be closed")
		}
	})
	t.Run("non TCP peer refused", func(t *testing.T) {
		conn := &fakeConn{remote: &net.UnixAddr{Name: "/tmp/x", Net: "unix"}}
		dial := func(context.Context, string, string) (net.Conn, error) { return conn, nil }
		if _, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:443"); !errors.Is(err, ErrEgressDenied) || !conn.closed {
			t.Fatalf("error = %v, closed = %v", err, conn.closed)
		}
	})
	t.Run("fallback to second public address", func(t *testing.T) {
		attempts := 0
		dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
			attempts++
			if attempts == 1 {
				return nil, errors.New("first unreachable")
			}
			host, _, _ := net.SplitHostPort(addr)
			return &fakeConn{remote: &net.TCPAddr{IP: net.ParseIP(host), Port: 443}}, nil
		}
		conn, err := dialEgress(context.Background(), policy, resolver, nil, dial, "tcp", "api.example.com:443")
		if err != nil || conn == nil || attempts != 2 {
			t.Fatalf("conn = %v, err = %v, attempts = %d", conn, err, attempts)
		}
	})
}

func TestEgressHTTPClientRealTLSToUntrustedSelfSignedServerRejected(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request must not reach the server over an unverified TLS connection")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	serverURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse server URL: %v", err)
	}
	policy := testPolicy(t)
	// Resolve to a public address so dialEgress reaches the TLS handshake,
	// while the dial function routes the socket to the local test server.
	publicIP := net.ParseIP("93.184.216.34")
	resolver := fakeResolver{addrs: []net.IPAddr{{IP: publicIP}}}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, dialErr := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, serverURL.Host)
		if dialErr != nil {
			return nil, dialErr
		}
		return &publicPeerConn{Conn: conn, local: publicIP}, nil
	}
	client, err := NewEgressHTTPClient(policy, EgressOptions{Resolver: resolver, DialFunc: dial})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	resp, err := client.Do(validChatRequest(http.MethodPost))
	if err == nil {
		resp.Body.Close()
		t.Fatalf("self-signed TLS server accepted")
	}
	if !errors.Is(err, ErrEgressTLS) && !isTLSVerificationError(err) && !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("error = %v, want TLS verification failure", err)
	}
}

// publicPeerConn presents the dial target's public TCP address as the remote
// address while carrying the real TLS bytes of the local test server.
type publicPeerConn struct {
	net.Conn
	local net.IP
}

func (c *publicPeerConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: c.local, Port: 443}
}
