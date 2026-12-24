// Package notify resolves verification delivery channels (email via SMTP or
// Resend, SMS via Aliyun or Tencent Cloud, or the controlled log mode) and
// exposes the resolved modes for /api/config and startup guards.
package notify

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/smtp"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Channel mode names.
const (
	ModeLog    = "log"
	ModeSMTP   = "smtp"
	ModeResend = "resend"
	ModeSMS    = "sms"
)

// ChannelStatus describes one delivery channel without leaking credentials.
type ChannelStatus struct {
	Mode       string `json:"mode"`
	Configured bool   `json:"configured"`
	Provider   string `json:"provider,omitempty"`
}

// Config is the resolved channel configuration.
type Config struct {
	Email                ChannelStatus
	SMS                  ChannelStatus
	ProductionLogMode    bool
	AllowLogInProduction bool
	LogModeAck           bool
	AppEnv               string
}

// FromEnv resolves channel modes from the process environment. SMTP and SMS
// are decided independently and never substitute for each other.
func FromEnv() Config {
	email := ChannelStatus{Mode: ModeLog}
	switch {
	case strings.TrimSpace(os.Getenv("SMTP_HOST")) != "":
		email = ChannelStatus{Mode: ModeSMTP, Configured: true, Provider: "smtp"}
	case strings.TrimSpace(os.Getenv("RESEND_API_KEY")) != "" && strings.TrimSpace(os.Getenv("RESEND_FROM_EMAIL")) != "":
		email = ChannelStatus{Mode: ModeResend, Configured: true, Provider: "resend"}
	}
	sms := ChannelStatus{Mode: ModeLog}
	provider := strings.ToLower(strings.TrimSpace(os.Getenv("SMS_PROVIDER")))
	switch provider {
	case "aliyun":
		if os.Getenv("SMS_ALIYUN_ACCESS_KEY_ID") != "" && os.Getenv("SMS_ALIYUN_ACCESS_KEY_SECRET") != "" && os.Getenv("SMS_ALIYUN_SIGN_NAME") != "" && os.Getenv("SMS_ALIYUN_TEMPLATE_CODE") != "" {
			sms = ChannelStatus{Mode: ModeSMS, Configured: true, Provider: "aliyun"}
		}
	case "tencent":
		if os.Getenv("SMS_TENCENT_SECRET_ID") != "" && os.Getenv("SMS_TENCENT_SECRET_KEY") != "" && os.Getenv("SMS_TENCENT_APP_ID") != "" && os.Getenv("SMS_TENCENT_SIGN_NAME") != "" && os.Getenv("SMS_TENCENT_TEMPLATE_ID") != "" {
			sms = ChannelStatus{Mode: ModeSMS, Configured: true, Provider: "tencent"}
		}
	}
	cfg := Config{
		Email:                email,
		SMS:                  sms,
		AppEnv:               strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV"))),
		AllowLogInProduction: envTrue("VERIFICATION_ALLOW_LOG_MODE_IN_PRODUCTION"),
		LogModeAck:           envTrue("VERIFICATION_LOG_MODE_ACK"),
	}
	cfg.ProductionLogMode = cfg.AppEnv == "production" && (cfg.Email.Mode == ModeLog || cfg.SMS.Mode == ModeLog)
	return cfg
}

func envTrue(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// ValidateProduction refuses to boot a production process when a channel is
// silently in log mode unless the operator explicitly acknowledged controlled
// trial operation, and refuses the development verification-code bypass.
func (c Config) ValidateProduction() error {
	if c.AppEnv != "production" {
		return nil
	}
	if strings.TrimSpace(os.Getenv("MULTICA_DEV_VERIFICATION_CODE")) != "" {
		return errors.New("MULTICA_DEV_VERIFICATION_CODE must not be set when APP_ENV=production")
	}
	logChannels := []string{}
	if c.Email.Mode == ModeLog {
		logChannels = append(logChannels, "email (configure SMTP_HOST or RESEND_API_KEY)")
	}
	if c.SMS.Mode == ModeLog {
		logChannels = append(logChannels, "sms (configure SMS_PROVIDER=aliyun|tencent with credentials)")
	}
	if len(logChannels) == 0 {
		return nil
	}
	if c.AllowLogInProduction && c.LogModeAck {
		slog.Warn("verification log mode enabled in production (controlled trial only)",
			"channels", strings.Join(logChannels, "; "),
			"required_action", "configure real SMTP/SMS delivery before public launch")
		return nil
	}
	return fmt.Errorf("verification channel(s) in log mode under APP_ENV=production: %s; set VERIFICATION_ALLOW_LOG_MODE_IN_PRODUCTION=true and VERIFICATION_LOG_MODE_ACK=true only for a controlled trial, see docs/tenant-saas.md",
		strings.Join(logChannels, "; "))
}

// MaskTarget masks an email or phone while keeping a recognizable prefix.
func MaskTarget(channel, target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	if channel == "email" {
		local, domain, ok := strings.Cut(target, "@")
		if !ok {
			if len(target) <= 1 {
				return "*"
			}
			return target[:1] + "***"
		}
		keep := 1
		if len(local) == 0 {
			keep = 0
		}
		return local[:keep] + "***@" + domain
	}
	if len(target) <= 4 {
		return "***" + target[len(target)-min(2, len(target)):]
	}
	return target[:3] + "****" + target[len(target)-2:]
}

// LogHook receives log-mode verification codes (used by tests to read the
// code the same way an operator would read it from the server log).
var (
	logHookMu sync.RWMutex
	logHook   func(channel, target, purpose, code, requestID string)
)

// SetLogHook installs a test-only observer for log-mode codes.
func SetLogHook(fn func(channel, target, purpose, code, requestID string)) {
	logHookMu.Lock()
	logHook = fn
	logHookMu.Unlock()
}

// Dispatcher delivers verification codes through the configured channel.
type Dispatcher struct {
	cfg    Config
	client *http.Client
}

// NewDispatcher builds a dispatcher from the current environment.
func NewDispatcher() *Dispatcher {
	return &Dispatcher{cfg: FromEnv(), client: &http.Client{Timeout: 10 * time.Second}}
}

// NewDispatcherWithConfig is used by tests.
func NewDispatcherWithConfig(cfg Config) *Dispatcher {
	return &Dispatcher{cfg: cfg, client: &http.Client{Timeout: 10 * time.Second}}
}

// Config returns the resolved channel configuration.
func (d *Dispatcher) Config() Config { return d.cfg }

// Send delivers code to target. Log mode still returns nil after logging: the
// code is stored and verified exactly like a real delivery.
func (d *Dispatcher) Send(ctx context.Context, channel, target, purpose, code, requestID string) (mode string, err error) {
	switch channel {
	case "email":
		if d.cfg.Email.Mode == ModeLog {
			d.logCode("email", target, purpose, code, requestID)
			return ModeLog, nil
		}
		if d.cfg.Email.Mode == ModeSMTP {
			return ModeSMTP, d.sendSMTP(target, purpose, code)
		}
		return ModeResend, d.sendResend(ctx, target, purpose, code)
	case "sms", "phone":
		// Onboarding exposes the channel as "phone" while delivery config is
		// keyed by the SMS provider.
		if d.cfg.SMS.Mode == ModeLog {
			d.logCode(channel, target, purpose, code, requestID)
			return ModeLog, nil
		}
		switch d.cfg.SMS.Provider {
		case "aliyun":
			return ModeSMS, d.sendAliyun(ctx, target, purpose, code)
		case "tencent":
			return ModeSMS, d.sendTencent(ctx, target, purpose, code)
		}
		return ModeSMS, fmt.Errorf("unsupported sms provider %q", d.cfg.SMS.Provider)
	default:
		return "", fmt.Errorf("unsupported verification channel %q", channel)
	}
}

func (d *Dispatcher) logCode(channel, target, purpose, code, requestID string) {
	masked := MaskTarget(channel, target)
	slog.Info(fmt.Sprintf("[verification-log-mode] channel=%s target=%s purpose=%s code=%s request_id=%s", channel, masked, purpose, code, requestID),
		"verification_log_mode", true, "channel", channel, "target", masked, "purpose", purpose, "code", code, "request_id", requestID)
	logHookMu.RLock()
	hook := logHook
	logHookMu.RUnlock()
	if hook != nil {
		hook(channel, masked, purpose, code, requestID)
	}
}

func (d *Dispatcher) sendSMTP(to, purpose, code string) error {
	host := os.Getenv("SMTP_HOST")
	port := os.Getenv("SMTP_PORT")
	if port == "" {
		port = "587"
	}
	from := os.Getenv("SMTP_FROM_EMAIL")
	if from == "" {
		from = os.Getenv("SMTP_USERNAME")
	}
	subject := "Your Multica verification code"
	body := fmt.Sprintf("Your verification code is %s. It expires in 10 minutes.", code)
	msg := strings.Join([]string{
		"From: " + from,
		"To: " + to,
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")
	var auth smtp.Auth
	if user, pass := os.Getenv("SMTP_USERNAME"), os.Getenv("SMTP_PASSWORD"); user != "" {
		auth = smtp.PlainAuth("", user, pass, host)
	}
	return smtp.SendMail(host+":"+port, auth, from, []string{to}, []byte(msg))
}

func (d *Dispatcher) sendResend(ctx context.Context, to, purpose, code string) error {
	payload, _ := json.Marshal(map[string]any{
		"from":    os.Getenv("RESEND_FROM_EMAIL"),
		"to":      []string{to},
		"subject": "Your Multica verification code",
		"text":    fmt.Sprintf("Your verification code is %s. It expires in 10 minutes.", code),
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.resend.com/emails", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("RESEND_API_KEY"))
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("resend: status %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

// sendAliyun implements the Aliyun SMS SendSms RPC with HMAC-SHA1 signing.
func (d *Dispatcher) sendAliyun(ctx context.Context, to, purpose, code string) error {
	endpoint := os.Getenv("SMS_ALIYUN_ENDPOINT")
	if endpoint == "" {
		endpoint = "https://dysmsapi.aliyuncs.com/"
	}
	params := map[string]string{
		"AccessKeyId":      os.Getenv("SMS_ALIYUN_ACCESS_KEY_ID"),
		"Action":           "SendSms",
		"Format":           "JSON",
		"PhoneNumbers":     to,
		"SignName":         os.Getenv("SMS_ALIYUN_SIGN_NAME"),
		"SignatureMethod":  "HMAC-SHA1",
		"SignatureNonce":   randomHex(16),
		"SignatureVersion": "1.0",
		"TemplateCode":     os.Getenv("SMS_ALIYUN_TEMPLATE_CODE"),
		"TemplateParam":    `{"code":"` + code + `"}`,
		"Timestamp":        time.Now().UTC().Format("2006-01-02T15:04:05Z"),
		"Version":          "2017-05-25",
	}
	canonical := encodeAliyunParams(params)
	stringToSign := "POST&%2F&" + url.QueryEscape(canonical)
	mac := hmac.New(sha1.New, []byte(os.Getenv("SMS_ALIYUN_ACCESS_KEY_SECRET")+"&"))
	mac.Write([]byte(stringToSign))
	params["Signature"] = base64.StdEncoding.EncodeToString(mac.Sum(nil))
	form := "?" + encodeAliyunParams(params)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+form, nil)
	if err != nil {
		return err
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("aliyun sms: status %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		Code string `json:"Code"`
	}
	if json.Unmarshal(body, &result) == nil && result.Code != "" && result.Code != "OK" {
		return fmt.Errorf("aliyun sms: code %s", result.Code)
	}
	return nil
}

func encodeAliyunParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, aliyunEscape(k)+"="+aliyunEscape(params[k]))
	}
	return strings.Join(parts, "&")
}

func aliyunEscape(v string) string {
	e := url.QueryEscape(v)
	e = strings.ReplaceAll(e, "+", "%20")
	e = strings.ReplaceAll(e, "*", "%2A")
	e = strings.ReplaceAll(e, "%7E", "~")
	return e
}

// sendTencent implements the Tencent Cloud SendSms API with TC3-HMAC-SHA256.
func (d *Dispatcher) sendTencent(ctx context.Context, to, purpose, code string) error {
	endpoint := os.Getenv("SMS_TENCENT_ENDPOINT")
	if endpoint == "" {
		endpoint = "https://sms.tencentcloudapi.com/"
	}
	host := "sms.tencentcloudapi.com"
	if u, err := url.Parse(endpoint); err == nil && u.Host != "" {
		host = u.Host
	}
	region := os.Getenv("SMS_TENCENT_REGION")
	if region == "" {
		region = "ap-guangzhou"
	}
	phone := to
	if !strings.HasPrefix(phone, "+") {
		phone = "+86" + phone
	}
	payload, _ := json.Marshal(map[string]any{
		"PhoneNumberSet":   []string{phone},
		"SmsSdkAppId":      os.Getenv("SMS_TENCENT_APP_ID"),
		"SignName":         os.Getenv("SMS_TENCENT_SIGN_NAME"),
		"TemplateId":       os.Getenv("SMS_TENCENT_TEMPLATE_ID"),
		"TemplateParamSet": []string{code},
	})
	ts := time.Now().Unix()
	date := time.Unix(ts, 0).UTC().Format("2006-01-02")
	contentType := "application/json; charset=utf-8"
	canonicalHeaders := "content-type:" + contentType + "\nhost:" + host + "\nx-tc-action:sendSms\n"
	signedHeaders := "content-type;host;x-tc-action"
	hashedPayload := sha256Hex(payload)
	canonicalRequest := "POST\n/\n\n" + canonicalHeaders + "\n" + signedHeaders + "\n" + hashedPayload
	scope := date + "/sms/tc3_request"
	stringToSign := "TC3-HMAC-SHA256\n" + fmt.Sprint(ts) + "\n" + scope + "\n" + sha256Hex([]byte(canonicalRequest))
	secretDate := hmacSHA256([]byte("TC3"+os.Getenv("SMS_TENCENT_SECRET_KEY")), date)
	secretService := hmacSHA256(secretDate, "sms")
	secretSigning := hmacSHA256(secretService, "tc3_request")
	signature := hex.EncodeToString(hmacSHA256(secretSigning, stringToSign))
	authHeader := fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		os.Getenv("SMS_TENCENT_SECRET_ID"), scope, signedHeaders, signature)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Host", host)
	req.Header.Set("X-TC-Action", "SendSms")
	req.Header.Set("X-TC-Timestamp", fmt.Sprint(ts))
	req.Header.Set("X-TC-Version", "2021-01-11")
	req.Header.Set("X-TC-Region", region)
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("tencent sms: status %d: %s", resp.StatusCode, string(body))
	}
	var result struct {
		Response struct {
			Error *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if json.Unmarshal(body, &result) == nil && result.Response.Error != nil {
		return fmt.Errorf("tencent sms: %s: %s", result.Response.Error.Code, result.Response.Error.Message)
	}
	return nil
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprint(time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
