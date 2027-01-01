package splitllm

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/pkg/llm"
	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/shared"
)

// Failure taxonomy codes. The provider codes carry the agent_error. prefix so
// the scheduler's transient-error allowlist can recognize them; the layer
// codes match the split.v1 scheduler contract.
const (
	ErrorCodeInvalidOutput    = "AGENT_INVALID_OUTPUT"
	ErrorCodeTimeout          = "AGENT_TIMEOUT"
	ErrorCodeFailed           = "AGENT_FAILED"
	ErrorCodeProviderNetwork  = "agent_error.provider_network"
	ErrorCodeProviderServer   = "agent_error.provider_server_error"
	ErrorCodeProviderCapacity = "agent_error.provider_capacity_or_rate_limit"
)

// LayerCallTimeout is the maximum lifetime of one provider call, including
// connection setup, so an invocation never outlives the 120 second layer
// budget even when no explicit job deadline was supplied.
const LayerCallTimeout = 120 * time.Second

const maxModelNameBytes = 128

var (
	// ErrInvocationRejected reports an invocation that failed pre-send
	// validation (credentials, template, policy or layer input). No request is
	// sent when it is returned.
	ErrInvocationRejected = errors.New("splitllm: external invocation rejected")
	// ErrProviderOutputRejected is returned by the completion validator.
	ErrProviderOutputRejected = ErrInvalidOutput
	// ErrCredentialReflected reports that the provider response echoed the
	// credential in its headers or body. The response is discarded before
	// parsing and never returned, logged or stored.
	ErrCredentialReflected = errors.New("splitllm: provider response reflected credential")
)

// AdapterOptions configures the controlled external adapter. Egress is
// normally zero (real resolver, hardened TLS transport); tests inject a
// capture transport through Egress.BaseTransport and may shorten CallTimeout.
type AdapterOptions struct {
	Egress      EgressOptions
	CallTimeout time.Duration
	Now         func() time.Time
}

// Adapter is the controlled provider adapter. It performs exactly one
// non-streaming chat completion request per invocation against the fixed
// provider endpoint, sends only the fixed system template and the
// desensitized layer payload, rejects tools/truncation/multiple choices and
// strictly validates the split.v1 response. It never confirms, dispatches or
// writes business objects.
type Adapter struct {
	egress      EgressOptions
	callTimeout time.Duration
	now         func() time.Time
}

// NewAdapter builds the adapter with safe defaults.
func NewAdapter(opts AdapterOptions) *Adapter {
	timeout := opts.CallTimeout
	if timeout <= 0 {
		timeout = LayerCallTimeout
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Adapter{egress: opts.Egress, callTimeout: timeout, now: now}
}

type preparedInvocation struct {
	prompt PreparedPrompt
	policy EgressPolicy
}

// Invoke performs one governed external inference call. Pre-send validation
// failures return an error with zero egress; provider outcomes (including
// timeouts and invalid output) return a Result carrying the failure code and
// retryable flag with no raw provider body or secret in the error.
func (a *Adapter) Invoke(ctx context.Context, inv Invocation) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return Result{}, ctx.Err()
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{ErrorCode: ErrorCodeTimeout}, nil
	}
	prepared, err := prepareInvocation(inv, a.now())
	if err != nil {
		if errors.Is(err, ErrInvocationDeadline) {
			return Result{ErrorCode: ErrorCodeTimeout, Retryable: false, StatusClass: statusClass(0)}, nil
		}
		return Result{}, err
	}
	start := a.now()
	inputDigest := TenantKeyedDigest(inv.Secret, inv.Job.TenantID, "input", prepared.prompt.Payload)
	finish := func(r Result) Result {
		r.InputDigest = inputDigest
		r.DurationMS = a.now().Sub(start).Milliseconds()
		if r.DurationMS < 0 {
			r.DurationMS = 0
		}
		if r.StatusClass == "" {
			r.StatusClass = statusClass(r.ProviderStatus)
		}
		return r
	}
	httpClient, err := NewEgressHTTPClient(prepared.policy, a.egress)
	if err != nil {
		return Result{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	// Check every provider response for reflected credentials before the SDK
	// parses it. A reflection hit discards the response without exposing it.
	httpClient.Transport = &credentialReflectionTransport{base: httpClient.Transport, secret: inv.Secret}
	noRetries, err := llm.Retries(0)
	if err != nil {
		return Result{}, fmt.Errorf("%w: retry configuration rejected", ErrInvocationRejected)
	}
	client := llm.New(llm.Config{
		APIKey:       inv.Secret,
		BaseURL:      inv.BaseURL,
		DefaultModel: inv.Model,
		MaxRetries:   noRetries,
		HTTPClient:   httpClient,
	})
	if !client.Enabled() {
		return Result{}, fmt.Errorf("%w: provider client is not configured", ErrInvocationRejected)
	}

	timeout := a.callTimeout
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	if !inv.Job.Deadline.IsZero() {
		remaining := inv.Job.Deadline.Sub(a.now())
		if remaining <= 0 {
			cancel()
			return finish(Result{ErrorCode: ErrorCodeTimeout, Retryable: false}), nil
		}
		if remaining < timeout {
			cancel()
			callCtx, cancel = context.WithDeadline(ctx, inv.Job.Deadline)
		}
	}
	defer cancel()
	if inv.OnRequestWritten != nil {
		trace := &httptrace.ClientTrace{
			WroteRequest: func(httptrace.WroteRequestInfo) {
				inv.OnRequestWritten()
			},
		}
		callCtx = httptrace.WithClientTrace(callCtx, trace)
	}

	params := openai.ChatCompletionNewParams{
		Model: shared.ChatModel(inv.Model),
		Messages: []openai.ChatCompletionMessageParamUnion{
			openai.SystemMessage(inv.TemplateBody),
			openai.UserMessage(string(prepared.prompt.Payload)),
		},
		MaxCompletionTokens: param.NewOpt(int64(inv.MaxOutputTokens)),
		N:                   param.NewOpt(int64(1)),
		Store:               param.NewOpt(false),
	}
	completion, err := client.Chat(callCtx, params)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(callCtx.Err(), context.Canceled) {
			return Result{}, context.Canceled
		}
		return finish(classifyProviderError(callCtx, err, a.now())), nil
	}
	output, verr := validateCompletion(completion, prepared.prompt)
	inputTokens, outputTokens, costMicros, usageKnown := completionUsageCost(completion, inv)
	if verr != nil {
		return finish(Result{
			ProviderStatus: 200,
			ErrorCode:      ErrorCodeInvalidOutput,
			Retryable:      false,
			CostMicros:     costMicros,
			InputTokens:    inputTokens,
			OutputTokens:   outputTokens,
			UsageKnown:     usageKnown,
		}), nil
	}
	result := Result{
		ProviderStatus: 200,
		Output:         output,
		Retryable:      false,
		CostMicros:     costMicros,
		InputTokens:    inputTokens,
		OutputTokens:   outputTokens,
		UsageKnown:     usageKnown,
		ResultDigest:   TenantKeyedDigest(inv.Secret, inv.Job.TenantID, "result", output),
	}
	return finish(result), nil
}

var ErrInvocationDeadline = errors.New("splitllm: invocation deadline already passed")

func prepareInvocation(inv Invocation, now time.Time) (preparedInvocation, error) {
	if err := inv.Job.Validate(); err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	if !inv.Job.Deadline.IsZero() && !now.Before(inv.Job.Deadline) {
		return preparedInvocation{}, ErrInvocationDeadline
	}
	policy, err := NewEgressPolicy(inv.BaseURL)
	if err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	if err := validateHeaderSafeValue("credential", inv.Secret, MaxSecretBytes); err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	if err := validateHeaderSafeValue("model", inv.Model, maxModelNameBytes); err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	if inv.Job.Model != "" && inv.Job.Model != inv.Model {
		return preparedInvocation{}, fmt.Errorf("%w: model does not match the job snapshot", ErrInvocationRejected)
	}
	if strings.TrimSpace(inv.TemplateID) == "" || inv.TemplateVersion < 1 {
		return preparedInvocation{}, fmt.Errorf("%w: template identity is incomplete", ErrInvocationRejected)
	}
	if inv.TemplateBody == "" || len(inv.TemplateBody) > MaxTemplateBytes || !utf8.ValidString(inv.TemplateBody) {
		return preparedInvocation{}, fmt.Errorf("%w: template body is missing or invalid", ErrInvocationRejected)
	}
	computedDigest := TemplateBodyDigest(inv.TemplateBody)
	if inv.TemplateDigest == "" || inv.TemplateDigest != computedDigest {
		return preparedInvocation{}, fmt.Errorf("%w: template digest does not match the template body", ErrInvocationRejected)
	}
	if inv.Job.TemplateDigest != "" && inv.Job.TemplateDigest != inv.TemplateDigest {
		return preparedInvocation{}, fmt.Errorf("%w: template digest does not match the job snapshot", ErrInvocationRejected)
	}
	if inv.MaxInputBytes <= 0 || inv.MaxOutputTokens <= 0 || inv.MaxCostPerCallMicros < 0 {
		return preparedInvocation{}, fmt.Errorf("%w: profile limits are invalid", ErrInvocationRejected)
	}
	if inv.InputMicrosPerMillionTokens <= 0 || inv.OutputMicrosPerMillionTokens <= 0 {
		// Unknown pricing fails closed before any egress; cost is never
		// assumed to be zero.
		return preparedInvocation{}, fmt.Errorf("%w: profile pricing is unavailable", ErrInvocationRejected)
	}
	if len(inv.Job.Input) == 0 {
		return preparedInvocation{}, fmt.Errorf("%w: layer input is missing", ErrInvocationRejected)
	}
	layer, err := DecodeLayerInput(inv.Job.Input)
	if err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	if layer.Step != inv.Job.Step {
		return preparedInvocation{}, fmt.Errorf("%w: layer input step does not match the job step", ErrInvocationRejected)
	}
	prompt, err := BuildPromptPayload(layer, inv.MaxInputBytes)
	if err != nil {
		return preparedInvocation{}, fmt.Errorf("%w: %v", ErrInvocationRejected, err)
	}
	return preparedInvocation{prompt: prompt, policy: policy}, nil
}

func validateHeaderSafeValue(field, value string, maxBytes int) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("%s is required", field)
	}
	if len(value) > maxBytes {
		return fmt.Errorf("%s exceeds the size limit", field)
	}
	for _, r := range value {
		if r < 0x21 || r > 0x7e {
			return fmt.Errorf("%s contains unsupported characters", field)
		}
	}
	return nil
}

func classifyProviderError(ctx context.Context, err error, now time.Time) Result {
	if errors.Is(err, ErrCredentialReflected) {
		status, _ := reflectedCredentialStatus(err)
		return Result{ProviderStatus: status, ErrorCode: ErrorCodeFailed, Retryable: false}
	}
	if errors.Is(err, ErrResponseTooLarge) {
		return Result{ErrorCode: ErrorCodeInvalidOutput, Retryable: false}
	}
	if errors.Is(err, ErrEgressDenied) || errors.Is(err, ErrEgressRedirect) || errors.Is(err, ErrEgressTLS) {
		return Result{ErrorCode: ErrorCodeFailed, Retryable: false}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Result{ErrorCode: ErrorCodeTimeout, Retryable: false}
	}
	var apiErr *openai.Error
	if errors.As(err, &apiErr) {
		status := apiErr.StatusCode
		// Hard quota exhaustion and credential failures are terminal: they map
		// to AGENT_FAILED and never trigger an automatic rerun, even when the
		// provider returns them with a retryable-looking status.
		if isHardQuotaError(apiErr) || isCredentialError(apiErr) {
			return Result{ProviderStatus: status, ErrorCode: ErrorCodeFailed, Retryable: false}
		}
		switch {
		case status == 429:
			return Result{
				ProviderStatus: status,
				ErrorCode:      ErrorCodeProviderCapacity,
				Retryable:      true,
				RetryAfter:     retryAfterFromError(apiErr, now),
			}
		case status >= 500 && status <= 599:
			return Result{
				ProviderStatus: status,
				ErrorCode:      ErrorCodeProviderServer,
				Retryable:      true,
				RetryAfter:     retryAfterFromError(apiErr, now),
			}
		case status == 408:
			return Result{
				ProviderStatus: status,
				ErrorCode:      ErrorCodeProviderNetwork,
				Retryable:      true,
				RetryAfter:     retryAfterFromError(apiErr, now),
			}
		default:
			return Result{ProviderStatus: status, ErrorCode: ErrorCodeFailed, Retryable: false}
		}
	}
	if isTLSVerificationError(err) {
		return Result{ErrorCode: ErrorCodeFailed, Retryable: false}
	}
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &syntaxErr) || errors.As(err, &typeErr) {
		return Result{ErrorCode: ErrorCodeInvalidOutput, Retryable: false}
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return Result{ErrorCode: ErrorCodeProviderNetwork, Retryable: true}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return Result{ErrorCode: ErrorCodeProviderNetwork, Retryable: true}
	}
	// A provider 200 response whose body cannot be decoded is invalid output;
	// the SDK surfaces JSON decode failures without an API error status.
	if strings.Contains(err.Error(), "error parsing response json") ||
		strings.Contains(err.Error(), "invalid character") ||
		strings.Contains(err.Error(), "cannot unmarshal") ||
		strings.Contains(err.Error(), "unexpected end of JSON input") {
		return Result{ErrorCode: ErrorCodeInvalidOutput, Retryable: false}
	}
	return Result{ErrorCode: ErrorCodeFailed, Retryable: false}
}

// credentialReflectionError keeps only the provider HTTP status code for
// classification. It never retains or formats response headers, body text or
// credential material; its message is the fixed safe sentinel.
type credentialReflectionError struct {
	statusCode int
}

func (e *credentialReflectionError) Error() string { return ErrCredentialReflected.Error() }

func (e *credentialReflectionError) Unwrap() error { return ErrCredentialReflected }

func (e *credentialReflectionError) safeStatus() (int, bool) {
	if e == nil || e.statusCode < 100 || e.statusCode > 599 {
		return 0, false
	}
	return e.statusCode, true
}

func reflectedCredentialStatus(err error) (int, bool) {
	var reflection *credentialReflectionError
	if errors.As(err, &reflection) {
		return reflection.safeStatus()
	}
	return 0, false
}

func newCredentialReflectionError(statusCode int) error {
	return &credentialReflectionError{statusCode: statusCode}
}

// credentialReflectionTransport inspects provider response headers and body
// before the OpenAI SDK parses it. Any reflected credential is discarded and
// replaced with a fixed safe sentinel carrying only the HTTP status code so
// authentication/configuration failures still trigger shared generation
// fences without exposing response content.
type credentialReflectionTransport struct {
	base   http.RoundTripper
	secret string
}

func (t *credentialReflectionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t == nil || t.base == nil {
		return nil, errors.New("splitllm: provider transport is unavailable")
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || t.secret == "" {
		return resp, err
	}
	for _, values := range resp.Header {
		for _, value := range values {
			if strings.Contains(value, t.secret) {
				if resp.Body != nil {
					_ = resp.Body.Close()
				}
				return nil, newCredentialReflectionError(resp.StatusCode)
			}
		}
	}
	if resp.Body == nil {
		return resp, nil
	}
	data, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if bytes.Contains(data, []byte(t.secret)) {
		return nil, newCredentialReflectionError(resp.StatusCode)
	}
	if readErr != nil {
		return nil, readErr
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp, nil
}

func isTLSVerificationError(err error) bool {
	var certErr *tls.CertificateVerificationError
	var hostErr x509.HostnameError
	var unknownErr x509.UnknownAuthorityError
	var sysErr x509.SystemRootsError
	var recordErr tls.RecordHeaderError
	return errors.As(err, &certErr) || errors.As(err, &hostErr) || errors.As(err, &unknownErr) ||
		errors.As(err, &sysErr) || errors.As(err, &recordErr)
}

// isHardQuotaError reports whether the provider rejected the call because the
// account quota or billing is exhausted. Such errors are terminal and must not
// be retried automatically.
func isHardQuotaError(apiErr *openai.Error) bool {
	if apiErr == nil {
		return false
	}
	if apiErr.StatusCode == 402 {
		return true
	}
	for _, value := range []string{apiErr.Code, apiErr.Type} {
		lower := strings.ToLower(strings.TrimSpace(value))
		if lower == "" {
			continue
		}
		for _, marker := range []string{"insufficient_quota", "billing", "quota", "hard_limit"} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

// isCredentialError reports whether the provider rejected the configured
// credential. Credential failures are terminal and never rerun automatically.
func isCredentialError(apiErr *openai.Error) bool {
	if apiErr == nil {
		return false
	}
	if apiErr.StatusCode == 401 || apiErr.StatusCode == 403 {
		return true
	}
	for _, value := range []string{apiErr.Code, apiErr.Type} {
		lower := strings.ToLower(strings.TrimSpace(value))
		if lower == "" {
			continue
		}
		for _, marker := range []string{"invalid_api_key", "authentication", "unauthorized", "invalid_auth", "credential", "access_denied", "permission_denied"} {
			if strings.Contains(lower, marker) {
				return true
			}
		}
	}
	return false
}

// retryAfterFromError reads the provider's Retry-After header (delta seconds
// or HTTP date) without surfacing any other header or body content.
func retryAfterFromError(apiErr *openai.Error, now time.Time) time.Duration {
	if apiErr == nil || apiErr.Response == nil {
		return 0
	}
	return parseRetryAfter(apiErr.Response.Header.Get("Retry-After"), now)
}

func parseRetryAfter(header string, now time.Time) time.Duration {
	value := strings.TrimSpace(header)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds <= 0 {
			return 0
		}
		const maxRetryAfter = 24 * time.Hour
		if seconds > int64(maxRetryAfter/time.Second) {
			return maxRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		delay := at.Sub(now)
		if delay > 0 {
			if delay > 24*time.Hour {
				return 24 * time.Hour
			}
			return delay
		}
	}
	return 0
}

// completionUsageCost reads provider-reported token usage and converts it to
// cost using the profile pricing. Missing or invalid usage yields
// usageKnown=false and cost 0, which callers must treat as unknown cost.
func completionUsageCost(completion *openai.ChatCompletion, inv Invocation) (inputTokens, outputTokens, costMicros int64, usageKnown bool) {
	if completion == nil {
		return 0, 0, 0, false
	}
	usage := completion.Usage
	if !usage.JSON.PromptTokens.Valid() || !usage.JSON.CompletionTokens.Valid() {
		return 0, 0, 0, false
	}
	if usage.PromptTokens <= 0 || usage.CompletionTokens <= 0 {
		return 0, 0, 0, false
	}
	cost, err := ComputeCostMicros(
		usage.PromptTokens,
		usage.CompletionTokens,
		inv.InputMicrosPerMillionTokens,
		inv.OutputMicrosPerMillionTokens,
	)
	if err != nil {
		return usage.PromptTokens, usage.CompletionTokens, 0, false
	}
	return usage.PromptTokens, usage.CompletionTokens, cost, true
}

func validateCompletion(completion *openai.ChatCompletion, prompt PreparedPrompt) ([]byte, error) {
	if completion == nil {
		return nil, fmt.Errorf("%w: provider returned no completion", ErrInvalidOutput)
	}
	if len(completion.Choices) != 1 {
		return nil, fmt.Errorf("%w: provider must return exactly one choice", ErrInvalidOutput)
	}
	choice := completion.Choices[0]
	if choice.Index != 0 {
		return nil, fmt.Errorf("%w: choice index must be zero", ErrInvalidOutput)
	}
	if choice.FinishReason != "stop" {
		return nil, fmt.Errorf("%w: finish_reason must be stop", ErrInvalidOutput)
	}
	msg := choice.Message
	if string(msg.Role) != "assistant" {
		return nil, fmt.Errorf("%w: message role must be assistant", ErrInvalidOutput)
	}
	if len(msg.ToolCalls) > 0 || msg.FunctionCall.Name != "" || msg.FunctionCall.Arguments != "" ||
		msg.Refusal != "" || len(msg.Annotations) > 0 {
		return nil, fmt.Errorf("%w: tool calls, refusals and annotations are rejected", ErrInvalidOutput)
	}
	if err := rejectProviderMessageExtras(msg); err != nil {
		return nil, err
	}
	if len(msg.Content) == 0 {
		return nil, fmt.Errorf("%w: message content is empty", ErrInvalidOutput)
	}
	if len(msg.Content) > MaxOutputContentBytes {
		return nil, fmt.Errorf("%w: message content exceeds the size limit", ErrInvalidOutput)
	}
	_, canonical, err := DecodeAndValidateCandidateOutput([]byte(msg.Content), prompt)
	if err != nil {
		return nil, err
	}
	return canonical, nil
}

func rejectProviderMessageExtras(msg openai.ChatCompletionMessage) error {
	raw := strings.TrimSpace(msg.RawJSON())
	if raw == "" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return fmt.Errorf("%w: provider message is not valid JSON", ErrInvalidOutput)
	}
	if v, ok := fields["tool_calls"]; ok && !emptyOrNullJSON(v, true) {
		return fmt.Errorf("%w: tool calls are rejected", ErrInvalidOutput)
	}
	if v, ok := fields["function_call"]; ok && !emptyOrNullJSON(v, false) {
		return fmt.Errorf("%w: function calls are rejected", ErrInvalidOutput)
	}
	if v, ok := fields["audio"]; ok && !emptyOrNullJSON(v, false) {
		return fmt.Errorf("%w: audio output is rejected", ErrInvalidOutput)
	}
	if v, ok := fields["refusal"]; ok && !isJSONNull(v) {
		var refusal string
		if err := json.Unmarshal(v, &refusal); err != nil || strings.TrimSpace(refusal) != "" {
			return fmt.Errorf("%w: model refusals are rejected", ErrInvalidOutput)
		}
	}
	if v, ok := fields["annotations"]; ok && !emptyOrNullJSON(v, true) {
		return fmt.Errorf("%w: annotations are rejected", ErrInvalidOutput)
	}
	return nil
}

func isJSONNull(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// emptyOrNullJSON reports whether raw is null, an empty object or (when
// allowEmptyArray) an empty array.
func emptyOrNullJSON(raw json.RawMessage, allowEmptyArray bool) bool {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return true
	}
	if allowEmptyArray && trimmed == "[]" {
		return true
	}
	return false
}
