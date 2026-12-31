package splitllm

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Egress limits. Only the inference POST to the fixed provider endpoint is
// permitted; responses are read through a bounded stream.
const (
	// MaxResponseStreamBytes bounds the raw provider response body. It leaves
	// room for JSON escaping of a 1 MiB assistant content string plus envelope.
	MaxResponseStreamBytes = 8 << 20
	// MaxOutboundRequestBytes bounds the serialized inference request body.
	MaxOutboundRequestBytes = 8 << 20
	// egressDialTimeout bounds one connection attempt.
	egressDialTimeout = 10 * time.Second
)

var (
	// ErrEgressDenied reports a request or dial that violated the egress policy.
	ErrEgressDenied = errors.New("splitllm: outbound request denied by egress policy")
	// ErrEgressRedirect reports a provider redirect response; redirects are
	// never followed.
	ErrEgressRedirect = errors.New("splitllm: provider redirect refused")
	// ErrEgressTLS reports a response without a verified TLS connection.
	ErrEgressTLS = errors.New("splitllm: provider TLS verification failed")
	// ErrResponseTooLarge reports a provider response stream over the limit.
	ErrResponseTooLarge = errors.New("splitllm: provider response exceeds the stream size limit")
)

var dnsLabelRe = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)*$`)

// EgressPolicy is the fixed provider target: HTTPS host, port, base path and
// the single allowed inference endpoint (POST basePath + /chat/completions).
type EgressPolicy struct {
	host         string
	port         string
	basePath     string
	endpointPath string
}

// NewEgressPolicy parses and validates a configured base URL. Only public
// HTTPS origins without credentials, query, fragment or traversal are accepted.
func NewEgressPolicy(baseURL string) (EgressPolicy, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" || raw != baseURL || raw != strings.TrimRight(raw, "/") {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url must be a single HTTPS URL without a trailing slash")
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.Opaque != "" {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url must be an absolute HTTPS URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url must not contain credentials, query or fragment")
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url must be an absolute HTTPS URL")
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url must not target localhost")
	}
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicEgressIP(ip) {
			return EgressPolicy{}, fmt.Errorf("splitllm: base_url must not target a private or metadata address")
		}
	} else if !dnsLabelRe.MatchString(host) {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url host is invalid")
	}
	port := parsed.Port()
	explicitPort := port != ""
	if strings.HasSuffix(parsed.Host, ":") {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url port is invalid")
	}
	if port == "" {
		port = "443"
	} else if !validPortNumber(port) {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url port is invalid")
	}
	// Verify the authority has no unexpected form (for example malformed IPv6).
	if explicitPort {
		if !strings.EqualFold(parsed.Host, net.JoinHostPort(host, port)) {
			return EgressPolicy{}, fmt.Errorf("splitllm: base_url host is invalid")
		}
	} else if strings.Contains(host, ":") {
		if !strings.EqualFold(parsed.Host, "["+host+"]") {
			return EgressPolicy{}, fmt.Errorf("splitllm: base_url host is invalid")
		}
	} else if !strings.EqualFold(parsed.Host, host) {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url host is invalid")
	}
	if parsed.RawPath != "" {
		return EgressPolicy{}, fmt.Errorf("splitllm: base_url path is invalid")
	}
	basePath := parsed.Path
	if basePath == "/" {
		basePath = ""
	}
	if basePath != "" {
		if !strings.HasPrefix(basePath, "/") || strings.HasSuffix(basePath, "/") ||
			strings.Contains(basePath, "//") || strings.ContainsAny(basePath, " \t\r\n\\?#%") ||
			hasDotSegment(basePath) {
			return EgressPolicy{}, fmt.Errorf("splitllm: base_url path is invalid")
		}
	}
	return EgressPolicy{
		host:         host,
		port:         port,
		basePath:     basePath,
		endpointPath: basePath + "/chat/completions",
	}, nil
}

func validPortNumber(port string) bool {
	if port == "" || len(port) > 5 || port[0] == '0' {
		return false
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func hasDotSegment(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

// Host returns the fixed provider hostname.
func (p EgressPolicy) Host() string { return p.host }

// Port returns the fixed provider port.
func (p EgressPolicy) Port() string { return p.port }

// EndpointPath returns the single allowed POST path.
func (p EgressPolicy) EndpointPath() string { return p.endpointPath }

func (p EgressPolicy) authority() string {
	if p.port == "443" {
		if strings.Contains(p.host, ":") {
			return "[" + p.host + "]"
		}
		return p.host
	}
	return net.JoinHostPort(p.host, p.port)
}

// EndpointURL returns the canonical inference endpoint URL.
func (p EgressPolicy) EndpointURL() string {
	return "https://" + p.authority() + p.endpointPath
}

func (p EgressPolicy) validate() error {
	if p.host == "" || p.port == "" || p.endpointPath == "" {
		return fmt.Errorf("%w: egress policy is incomplete", ErrEgressDenied)
	}
	if p.port != "443" && !validPortNumber(p.port) {
		return fmt.Errorf("%w: egress policy port is invalid", ErrEgressDenied)
	}
	if !strings.HasPrefix(p.endpointPath, "/") || strings.Contains(p.endpointPath, "//") || hasDotSegment(p.endpointPath) {
		return fmt.Errorf("%w: egress policy path is invalid", ErrEgressDenied)
	}
	return nil
}

// IsPublicEgressIP reports whether ip is a publicly routable unicast address.
// Loopback, private, link-local (including metadata endpoints), CGNAT,
// unspecified, multicast, documentation, benchmarking and reserved ranges are
// rejected.
func IsPublicEgressIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
			return false
		}
		switch {
		case ip[0] == 0:
			return false
		case ip[0] == 10:
			return false
		case ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127:
			return false
		case ip[0] == 127:
			return false
		case ip[0] == 169 && ip[1] == 254:
			return false
		case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
			return false
		case ip[0] == 192 && ip[1] == 168:
			return false
		case ip[0] == 192 && ip[1] == 0 && (ip[2] == 0 || ip[2] == 2):
			return false
		case ip[0] == 198 && (ip[1] == 18 || ip[1] == 19):
			return false
		case ip[0] == 198 && ip[1] == 51 && ip[2] == 100:
			return false
		case ip[0] == 203 && ip[1] == 0 && ip[2] == 113:
			return false
		case ip[0] >= 240:
			return false
		}
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if len(ip) == net.IPv6len {
		// Documentation (2001:db8::/32), Teredo (2001::/32), discard (100::/64).
		if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8 {
			return false
		}
		if ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x00 && ip[3] == 0x00 {
			return false
		}
		if ip[0] == 0x01 && ip[1] == 0x00 && ip[2] == 0 && ip[3] == 0 &&
			ip[4] == 0 && ip[5] == 0 && ip[6] == 0 && ip[7] == 0 {
			return false
		}
		if ip[0] == 0x20 && ip[1] == 0x02 {
			// 6to4 embeds an IPv4 address in bytes 2..5.
			if !IsPublicEgressIP(net.IP(ip[2:6])) {
				return false
			}
		}
	}
	return true
}

// IPResolver resolves a provider hostname before dialing. net.Resolver
// satisfies it; tests inject deterministic results.
type IPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// EgressOptions customizes the guarded HTTP client. Zero values use the real
// network resolver/dialer and hardened TLS transport. BaseTransport is a test
// seam; when set it replaces only the underlying transport and still passes
// through every request, redirect, TLS-state and response-size guard.
type EgressOptions struct {
	Resolver         IPResolver
	Dialer           *net.Dialer
	DialFunc         func(ctx context.Context, network, addr string) (net.Conn, error)
	BaseTransport    http.RoundTripper
	MaxResponseBytes int64
}

// NewEgressHTTPClient builds the only HTTP client allowed to reach the
// provider. It disables proxy use, refuses redirects, verifies TLS, pins the
// dialed address to publicly resolved IPs, validates the request target and
// request shape, and bounds the response stream.
func NewEgressHTTPClient(policy EgressPolicy, opts EgressOptions) (*http.Client, error) {
	if err := policy.validate(); err != nil {
		return nil, err
	}
	base := opts.BaseTransport
	if base == nil {
		base = newEgressTransport(policy, opts)
	}
	maxResponse := int64(MaxResponseStreamBytes)
	if opts.MaxResponseBytes > 0 && opts.MaxResponseBytes < maxResponse {
		maxResponse = opts.MaxResponseBytes
	}
	guard := &egressGuardTransport{policy: policy, base: base, maxResponseBytes: maxResponse}
	return &http.Client{
		Transport: guard,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return ErrEgressRedirect
		},
	}, nil
}

func newEgressTransport(policy EgressPolicy, opts EgressOptions) *http.Transport {
	resolver := opts.Resolver
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	dialer := opts.Dialer
	if dialer == nil {
		dialer = &net.Dialer{Timeout: egressDialTimeout, KeepAlive: 30 * time.Second}
	}
	var transport *http.Transport
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	} else {
		transport = &http.Transport{}
	}
	// Never consult environment or system proxy settings.
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return dialEgress(ctx, policy, resolver, dialer, opts.DialFunc, network, addr)
	}
	transport.TLSClientConfig = &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: policy.host,
	}
	transport.ForceAttemptHTTP2 = true
	transport.MaxResponseHeaderBytes = 64 << 10
	return transport
}

func dialEgress(ctx context.Context, policy EgressPolicy, resolver IPResolver, dialer *net.Dialer, dialFunc func(context.Context, string, string) (net.Conn, error), network, addr string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("%w: unsupported network", ErrEgressDenied)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid dial target", ErrEgressDenied)
	}
	if !strings.EqualFold(host, policy.host) || port != policy.port {
		return nil, fmt.Errorf("%w: dial target does not match the fixed provider", ErrEgressDenied)
	}
	ips, err := resolveEgressIPs(ctx, policy.host, resolver)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, ip := range ips {
		target := net.JoinHostPort(ip.String(), policy.port)
		var conn net.Conn
		var dialErr error
		if dialFunc != nil {
			conn, dialErr = dialFunc(ctx, "tcp", target)
		} else {
			conn, dialErr = dialer.DialContext(ctx, "tcp", target)
		}
		if dialErr != nil {
			lastErr = dialErr
			continue
		}
		if err := verifyRemoteAddr(conn, ips); err != nil {
			_ = conn.Close()
			return nil, err
		}
		return conn, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w: provider dial failed", ErrEgressDenied)
}

func resolveEgressIPs(ctx context.Context, host string, resolver IPResolver) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !IsPublicEgressIP(ip) {
			return nil, fmt.Errorf("%w: provider address is private or metadata", ErrEgressDenied)
		}
		return []net.IP{ip}, nil
	}
	if resolver == nil {
		return nil, fmt.Errorf("%w: provider resolver is unavailable", ErrEgressDenied)
	}
	addrs, err := resolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("splitllm: resolve provider host: %w", err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: provider host did not resolve", ErrEgressDenied)
	}
	seen := map[string]bool{}
	ips := make([]net.IP, 0, len(addrs))
	for _, addr := range addrs {
		if addr.IP == nil || !IsPublicEgressIP(addr.IP) {
			return nil, fmt.Errorf("%w: provider resolved to a private or metadata address", ErrEgressDenied)
		}
		key := addr.IP.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		ips = append(ips, addr.IP)
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: provider host did not resolve", ErrEgressDenied)
	}
	return ips, nil
}

func verifyRemoteAddr(conn net.Conn, allowed []net.IP) error {
	if conn == nil {
		return fmt.Errorf("%w: connection is missing", ErrEgressDenied)
	}
	remote, ok := conn.RemoteAddr().(*net.TCPAddr)
	if !ok || remote == nil || remote.IP == nil {
		return fmt.Errorf("%w: connection peer cannot be verified", ErrEgressDenied)
	}
	if !IsPublicEgressIP(remote.IP) {
		return fmt.Errorf("%w: connection peer is private or metadata", ErrEgressDenied)
	}
	for _, ip := range allowed {
		if ip.Equal(remote.IP) {
			return nil
		}
	}
	return fmt.Errorf("%w: connection peer does not match the resolved provider address", ErrEgressDenied)
}

type egressGuardTransport struct {
	policy           EgressPolicy
	base             http.RoundTripper
	maxResponseBytes int64
}

func (t *egressGuardTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.policy.ValidateRequest(req); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, fmt.Errorf("%w: request body is required", ErrEgressDenied)
	}
	raw, err := readBoundedBody(req.Body, MaxOutboundRequestBytes)
	if err != nil {
		return nil, err
	}
	if err := validateOutboundChatBody(raw); err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Body = io.NopCloser(bytes.NewReader(raw))
	clone.ContentLength = int64(len(raw))
	clone.GetBody = nil
	clone.Header = req.Header.Clone()
	resp, err := t.base.RoundTrip(clone)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("%w: provider returned no response", ErrEgressDenied)
	}
	if resp.Body == nil {
		resp.Body = io.NopCloser(bytes.NewReader(nil))
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_ = resp.Body.Close()
		return nil, ErrEgressRedirect
	}
	if resp.TLS == nil || !resp.TLS.HandshakeComplete || len(resp.TLS.VerifiedChains) == 0 {
		_ = resp.Body.Close()
		return nil, ErrEgressTLS
	}
	if resp.ContentLength > t.maxResponseBytes {
		_ = resp.Body.Close()
		return nil, ErrResponseTooLarge
	}
	resp.Body = &limitedResponseBody{rc: resp.Body, remaining: t.maxResponseBytes}
	return resp, nil
}

func readBoundedBody(rc io.ReadCloser, limit int64) ([]byte, error) {
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read request body", ErrEgressDenied)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: request body exceeds the size limit", ErrEgressDenied)
	}
	return data, nil
}

type limitedResponseBody struct {
	rc        io.ReadCloser
	remaining int64
}

func (b *limitedResponseBody) Read(p []byte) (int, error) {
	if b.remaining < 0 {
		return 0, ErrResponseTooLarge
	}
	if b.remaining == 0 {
		var probe [1]byte
		n, err := b.rc.Read(probe[:])
		if n > 0 {
			b.remaining = -1
			return 0, ErrResponseTooLarge
		}
		return 0, err
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.rc.Read(p)
	b.remaining -= int64(n)
	return n, err
}

func (b *limitedResponseBody) Close() error {
	return b.rc.Close()
}

var rejectedHeaders = []string{
	"Proxy-Authorization",
	"Proxy-Connection",
	"Cookie",
	"X-Api-Key",
	"Api-Key",
}

// ValidateRequest checks that req is the single allowed POST to the fixed
// provider endpoint and carries no proxy or extra credential headers.
func (p EgressPolicy) ValidateRequest(req *http.Request) error {
	if req == nil || req.URL == nil {
		return fmt.Errorf("%w: request is missing", ErrEgressDenied)
	}
	if req.Method != http.MethodPost {
		return fmt.Errorf("%w: only POST is allowed", ErrEgressDenied)
	}
	u := req.URL
	if u.Scheme != "https" || u.Opaque != "" || u.User != nil {
		return fmt.Errorf("%w: only HTTPS requests are allowed", ErrEgressDenied)
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" {
		return fmt.Errorf("%w: query and fragment are not allowed", ErrEgressDenied)
	}
	if !strings.EqualFold(u.Hostname(), p.host) || effectivePort(u.Port()) != p.port {
		return fmt.Errorf("%w: host or port does not match the fixed provider", ErrEgressDenied)
	}
	if u.Path != p.endpointPath || u.RawPath != "" {
		return fmt.Errorf("%w: path does not match the inference endpoint", ErrEgressDenied)
	}
	if req.Host != "" && !strings.EqualFold(req.Host, u.Host) {
		return fmt.Errorf("%w: Host header does not match the provider", ErrEgressDenied)
	}
	for _, name := range rejectedHeaders {
		if values := req.Header.Values(name); len(values) > 0 {
			return fmt.Errorf("%w: header %s is not allowed", ErrEgressDenied, name)
		}
	}
	for name := range req.Header {
		if strings.Contains(strings.ToLower(name), "proxy") {
			return fmt.Errorf("%w: proxy headers are not allowed", ErrEgressDenied)
		}
	}
	auth := req.Header.Values("Authorization")
	if len(auth) != 1 || !strings.HasPrefix(auth[0], "Bearer ") || len(strings.TrimPrefix(auth[0], "Bearer ")) == 0 {
		return fmt.Errorf("%w: bearer authorization is required", ErrEgressDenied)
	}
	if ct := req.Header.Values("Content-Type"); len(ct) != 1 || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(ct[0])), "application/json") {
		return fmt.Errorf("%w: JSON content type is required", ErrEgressDenied)
	}
	return nil
}

func effectivePort(port string) string {
	if port == "" {
		return "443"
	}
	return port
}

type outboundChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// validateOutboundChatBody enforces the single inference request shape: one
// system template message followed by one serialized user data message, a
// single choice, no streaming and no tools, browsing or function fields.
func validateOutboundChatBody(raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: request body is empty", ErrEgressDenied)
	}
	if len(raw) > MaxOutboundRequestBytes {
		return fmt.Errorf("%w: request body exceeds the size limit", ErrEgressDenied)
	}
	if err := checkStrictJSON(raw, MaxJSONNestingDepth); err != nil {
		return fmt.Errorf("%w: %v", ErrEgressDenied, err)
	}
	var body struct {
		Model               string                `json:"model"`
		Messages            []outboundChatMessage `json:"messages"`
		MaxCompletionTokens *int64                `json:"max_completion_tokens"`
		N                   *int64                `json:"n"`
		Stream              *bool                 `json:"stream"`
		Store               *bool                 `json:"store"`
		Thinking            json.RawMessage       `json:"thinking"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		return fmt.Errorf("%w: request body contains a forbidden field", ErrEgressDenied)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return fmt.Errorf("%w: request body has trailing content", ErrEgressDenied)
	}
	if strings.TrimSpace(body.Model) == "" || len(body.Model) > 128 {
		return fmt.Errorf("%w: request model is invalid", ErrEgressDenied)
	}
	for _, r := range body.Model {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%w: request model is invalid", ErrEgressDenied)
		}
	}
	if len(body.Messages) != 2 {
		return fmt.Errorf("%w: exactly two messages are required", ErrEgressDenied)
	}
	if body.Messages[0].Role != "system" || body.Messages[1].Role != "user" {
		return fmt.Errorf("%w: messages must be one system template followed by one user payload", ErrEgressDenied)
	}
	for _, msg := range body.Messages {
		var content string
		if err := json.Unmarshal(msg.Content, &content); err != nil || strings.TrimSpace(content) == "" {
			return fmt.Errorf("%w: message content must be a non-empty string", ErrEgressDenied)
		}
	}
	if body.MaxCompletionTokens == nil || *body.MaxCompletionTokens <= 0 {
		return fmt.Errorf("%w: max_completion_tokens is required", ErrEgressDenied)
	}
	if body.N != nil && *body.N != 1 {
		return fmt.Errorf("%w: only a single choice is allowed", ErrEgressDenied)
	}
	if body.Stream != nil && *body.Stream {
		return fmt.Errorf("%w: streaming is not allowed", ErrEgressDenied)
	}
	if body.Store != nil && *body.Store {
		return fmt.Errorf("%w: storing provider responses is not allowed", ErrEgressDenied)
	}
	if len(body.Thinking) > 0 {
		var thinking struct {
			Type string `json:"type"`
		}
		tdec := json.NewDecoder(bytes.NewReader(body.Thinking))
		tdec.DisallowUnknownFields()
		if err := tdec.Decode(&thinking); err != nil || thinking.Type != "disabled" {
			return fmt.Errorf("%w: only thinking disabled is allowed", ErrEgressDenied)
		}
	}
	return nil
}
