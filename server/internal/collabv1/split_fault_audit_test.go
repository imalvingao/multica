package collabv1

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/splitllm"
)

// splitProviderStub is a controlled local provider used by the K4/K7
// integration tests. It replaces only the HTTP transport beneath the real
// egress guard, so request validation, TLS-state enforcement, response-size
// checks and adapter classification run unchanged. No real network or external
// API is contacted.
type splitProviderStub struct {
	mu       sync.Mutex
	calls    int
	requests [][]byte
	respond  func(req *http.Request, n int) (*http.Response, error)
}

func (p *splitProviderStub) RoundTrip(req *http.Request) (*http.Response, error) {
	var raw []byte
	if req.Body != nil {
		raw, _ = io.ReadAll(req.Body)
	}
	p.mu.Lock()
	p.calls++
	n := p.calls
	p.requests = append(p.requests, raw)
	fn := p.respond
	p.mu.Unlock()
	if fn == nil {
		return splitProviderJSON(req, http.StatusOK, nil, "", true), nil
	}
	return fn(req, n)
}

func (p *splitProviderStub) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

func (p *splitProviderStub) captured() [][]byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]byte, len(p.requests))
	copy(out, p.requests)
	return out
}

func splitProviderJSON(req *http.Request, status int, headers map[string]string, body string, verifiedTLS bool) *http.Response {
	header := http.Header{"Content-Type": []string{"application/json"}}
	for k, v := range headers {
		header.Set(k, v)
	}
	var state *tls.ConnectionState
	if verifiedTLS {
		state = &tls.ConnectionState{
			HandshakeComplete: true,
			VerifiedChains:    [][]*x509.Certificate{{{}}},
		}
	}
	return &http.Response{
		StatusCode: status,
		Status:     fmt.Sprintf("%d", status),
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
		TLS:        state,
		Request:    req,
	}
}

func splitProviderCompletionBody(model string, message map[string]any, extraRoot map[string]any) string {
	root := map[string]any{
		"id":     "chatcmpl-k7-sentinel-raw",
		"object": "chat.completion",
		"model":  model,
		"choices": []any{map[string]any{
			"index":         0,
			"message":       message,
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens":     100,
			"completion_tokens": 50,
			"total_tokens":      150,
		},
	}
	for k, v := range extraRoot {
		root[k] = v
	}
	raw, err := json.Marshal(root)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

func splitProviderCompletion(model, content string) string {
	return splitProviderCompletionBody(model, map[string]any{"role": "assistant", "content": content}, nil)
}

func splitProviderErrorBody(code, sentinel string) string {
	raw, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": sentinel,
			"type":    "provider_error",
			"code":    code,
		},
	})
	return string(raw)
}

func splitFaultAdapter(env *splitExternalBridgeEnv, provider *splitProviderStub, timeout time.Duration) *splitllm.Adapter {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return splitllm.NewAdapter(splitllm.AdapterOptions{
		Egress:      splitllm.EgressOptions{BaseTransport: provider},
		CallTimeout: timeout,
		Now:         func() time.Time { return env.now },
	})
}

func splitFaultEpicOutput(t *testing.T) string {
	t.Helper()
	return splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Fault Fixture Epic One"),
		splitCandidateItem(SplitOrphanSource, "Fault Fixture Epic Two"),
	})
}

func splitFaultStoryOutput(t *testing.T) string {
	t.Helper()
	return splitCandidateJSON(t, SplitKindStory, []map[string]any{
		splitCandidateItem("e1", "Fault Fixture Story One"),
		splitCandidateItem("e2", "Fault Fixture Story Two"),
	})
}

func splitPlainSuccessProvider(t *testing.T, epicOutput, storyOutput string) *splitProviderStub {
	t.Helper()
	return &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
		content := storyOutput
		if n == 1 {
			content = epicOutput
		}
		return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", content), true), nil
	}}
}

func splitAuditJSON(records []AuditRecord) string {
	raw, err := json.Marshal(records)
	if err != nil {
		return fmt.Sprintf("%+v", records)
	}
	return string(raw)
}

func splitAssertNoSentinel(t *testing.T, label string, payload string, sentinels []string) {
	t.Helper()
	lower := strings.ToLower(payload)
	for _, sentinel := range sentinels {
		if sentinel == "" {
			continue
		}
		if strings.Contains(lower, strings.ToLower(sentinel)) {
			t.Fatalf("%s leaked sentinel %q", label, sentinel)
		}
	}
}

func splitAssertNoForbiddenAuditKeys(t *testing.T, records []AuditRecord) {
	t.Helper()
	forbidden := []string{"body", "payload", "raw_error", "message", "headers", "authorization", "sdk_debug", "request_body", "response_body"}
	for _, rec := range records {
		for _, key := range forbidden {
			if _, exists := rec.Metadata[key]; exists {
				t.Fatalf("audit metadata contains forbidden key %q: %+v", key, rec.Metadata)
			}
		}
	}
}

func splitAuditInt64(t *testing.T, meta map[string]any, key string) int64 {
	t.Helper()
	switch v := meta[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	default:
		t.Fatalf("audit metadata %s = %#v, want numeric", key, meta[key])
		return 0
	}
}

// TestSplitExternalK4StoryFaultFixturesVerifyErrorClassesAndZeroAutoRetry
// drives the real adapter, worker and bridge against controlled local
// provider fixtures. Each story-layer fault is injected twice; the epic layer
// succeeds first so the reviewed node tree must be preserved. All faults map
// to exactly one of AGENT_INVALID_OUTPUT, AGENT_TIMEOUT or AGENT_FAILED and
// trigger zero automatic reruns and zero business writes.
func TestSplitExternalK4StoryFaultFixturesVerifyErrorClassesAndZeroAutoRetry(t *testing.T) {
	sourceSentinel := "K4-SENTINEL-SOURCE-9d1e"
	authSentinel := "AUTH-SENTINEL-BODY-4b2c"
	cases := []struct {
		name          string
		wantCode      string
		wantEvent     string
		wantStatusCls string
		wantProvider  int
		timeout       time.Duration
		respond       func(req *http.Request, n int, epic, story string) (*http.Response, error)
	}{
		{
			name:          "invalid json",
			wantCode:      SplitAttemptErrorInvalidOutput,
			wantEvent:     SplitAuditLayerFailed,
			wantStatusCls: "2xx",
			wantProvider:  200,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				content := epic
				if n >= 2 {
					content = `{"schema":"split.v1","step":"story","items":[`
				}
				return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", content), true), nil
			},
		},
		{
			name:          "out of bounds parent",
			wantCode:      SplitAttemptErrorInvalidOutput,
			wantEvent:     SplitAuditLayerFailed,
			wantStatusCls: "2xx",
			wantProvider:  200,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				content := epic
				if n >= 2 {
					content = splitCandidateJSON(t, SplitKindStory, []map[string]any{
						splitCandidateItem("e999", "Out Of Bounds Story"),
					})
				}
				return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", content), true), nil
			},
		},
		{
			name:          "tool return",
			wantCode:      SplitAttemptErrorInvalidOutput,
			wantEvent:     SplitAuditLayerFailed,
			wantStatusCls: "2xx",
			wantProvider:  200,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				if n == 1 {
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", epic), true), nil
				}
				msg := map[string]any{
					"role":    "assistant",
					"content": "",
					"tool_calls": []any{map[string]any{
						"id":   "call_fixture_1",
						"type": "function",
						"function": map[string]any{
							"name":      "unsupported_tool",
							"arguments": "{}",
						},
					}},
				}
				return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletionBody("model-two", msg, nil), true), nil
			},
		},
		{
			name:          "timeout",
			wantCode:      SplitAttemptErrorTimeout,
			wantEvent:     SplitAuditLayerTimeout,
			wantStatusCls: "none",
			wantProvider:  0,
			timeout:       40 * time.Millisecond,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				if n == 1 {
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", epic), true), nil
				}
				<-req.Context().Done()
				return nil, req.Context().Err()
			},
		},
		{
			name:          "authentication failure",
			wantCode:      SplitAttemptErrorFailed,
			wantEvent:     SplitAuditLayerFailed,
			wantStatusCls: "4xx",
			wantProvider:  401,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				if n == 1 {
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", epic), true), nil
				}
				return splitProviderJSON(req, http.StatusUnauthorized, nil,
					splitProviderErrorBody("invalid_api_key", authSentinel), true), nil
			},
		},
		{
			name:          "isolation failure",
			wantCode:      SplitAttemptErrorFailed,
			wantEvent:     SplitAuditLayerFailed,
			wantStatusCls: "none",
			wantProvider:  0,
			respond: func(req *http.Request, n int, epic, _ string) (*http.Response, error) {
				if n == 1 {
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", epic), true), nil
				}
				// A response without a verified TLS state is rejected by the
				// egress guard before any body is read.
				return splitProviderJSON(req, http.StatusOK, nil,
					splitProviderCompletion("model-two", "untrusted TLS body"), false), nil
			},
		},
	}
	sentinels := []string{sourceSentinel, authSentinel, "provider-secret", splitExtTemplateOne, splitExtTemplateTwo, splitExtTemplateThree}

	for _, tc := range cases {
		tc := tc
		for run := 1; run <= 2; run++ {
			t.Run(fmt.Sprintf("%s/run-%d", tc.name, run), func(t *testing.T) {
				env := newSplitExternalBridgeEnv(t)
				batch := env.createLayered(t, tc.name+" "+sourceSentinel, 2)
				epicOut := splitFaultEpicOutput(t)
				storyOut := splitFaultStoryOutput(t)
				provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
					return tc.respond(req, n, epicOut, storyOut)
				}}
				adapter := splitFaultAdapter(env, provider, tc.timeout)
				worker := env.newBridgeWorker(adapter)

				/* 1) Epic layer succeeds through the real adapter. */
				epicJob := env.claim(t)
				if err := worker.Process(env.ctx, *epicJob); err != nil {
					t.Fatalf("process epic: %v", err)
				}
				afterEpic := env.rec(t, batch.ID)
				if afterEpic.Status != SplitBatchStatusGenerating || len(afterEpic.Nodes) != 2 || provider.count() != 1 {
					t.Fatalf("after epic status=%s nodes=%d providerCalls=%d", afterEpic.Status, len(afterEpic.Nodes), provider.count())
				}

				/* 2) Story layer injects the fault exactly once. */
				storyJob := env.claim(t)
				if storyJob.Step != SplitKindStory || storyJob.Attempt != 1 {
					t.Fatalf("second claimed job = %+v, want story attempt 1", storyJob)
				}
				var processErr error
				if tc.timeout > 0 {
					done := make(chan error, 1)
					go func() { done <- worker.Process(env.ctx, *storyJob) }()
					select {
					case processErr = <-done:
					case <-time.After(2 * time.Second):
						t.Fatal("story timeout fixture did not return promptly")
					}
				} else {
					processErr = worker.Process(env.ctx, *storyJob)
				}
				if processErr != nil {
					t.Fatalf("story fault should be written back as a provider outcome, got error: %v", processErr)
				}
				if provider.count() != 2 {
					t.Fatalf("provider outbound calls = %d, want 2 (epic + one story fault)", provider.count())
				}
				if got := len(provider.captured()); got != 2 {
					t.Fatalf("captured outbound requests = %d, want 2", got)
				}

				/* 3) Exactly the mapped error class, zero automatic rerun. */
				rec := env.rec(t, batch.ID)
				if rec.Status != SplitBatchStatusFailed {
					t.Fatalf("batch status = %s, want failed", rec.Status)
				}
				if !splitExtHasAttempt(rec, SplitKindStory, 1) || splitExtHasAttempt(rec, SplitKindStory, 2) {
					t.Fatalf("story attempts = %+v, want only attempt 1", rec.Attempts)
				}
				attempt := splitExtAttemptRec(t, rec, SplitKindStory, 1)
				if attempt.Status != SplitAttemptStatusFailed || attempt.ErrorCode != tc.wantCode || attempt.CallID != storyJob.CallID {
					t.Fatalf("story attempt = %+v, want failed %s call=%s", attempt, tc.wantCode, storyJob.CallID)
				}
				if len(rec.Nodes) != 2 {
					t.Fatalf("reviewed epic nodes after story failure = %d, want 2", len(rec.Nodes))
				}
				for _, node := range rec.Nodes {
					if node.Kind != SplitKindEpic {
						t.Fatalf("unexpected preserved node kind %s", node.Kind)
					}
				}
				if env.writerCalls() != 0 {
					t.Fatalf("failed story wrote business objects: %d", env.writerCalls())
				}
				if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
					t.Fatalf("unexpected automatic retry job: %+v err=%v", next, err)
				}
				extJobs, _, extPending := splitExtJobCounts(env.store)
				if extJobs != 2 || extPending != 0 {
					t.Fatalf("outbox after terminal fault = external:%d pending:%d, want 2/0", extJobs, extPending)
				}

				/* 4) Audit carries the mapped class, metadata and initiator; no sentinel leaks. */
				records := env.audit.Records()
				auditJSON := splitAuditJSON(records)
				splitAssertNoSentinel(t, "audit records", auditJSON, sentinels)
				batchJSON, _ := json.Marshal(rec)
				splitAssertNoSentinel(t, "stored batch", string(batchJSON), sentinels)
				splitAssertNoForbiddenAuditKeys(t, records)

				failureAudits := splitBatchFindAudit(records, batch.ID, "failed", "")
				matched := 0
				for _, a := range failureAudits {
					if ev, _ := a.Metadata["event"].(string); ev != tc.wantEvent {
						continue
					}
					if code, _ := a.Metadata["code"].(string); code != tc.wantCode {
						continue
					}
					matched++
					if got, _ := a.Metadata["call_id"].(string); got != storyJob.CallID {
						t.Fatalf("failure audit call_id = %q, want %q", got, storyJob.CallID)
					}
					if got, _ := a.Metadata["status_class"].(string); got != tc.wantStatusCls {
						t.Fatalf("failure audit status_class = %q, want %q", got, tc.wantStatusCls)
					}
					if got := splitAuditInt64(t, a.Metadata, "provider_status"); got != int64(tc.wantProvider) {
						t.Fatalf("failure audit provider_status = %d, want %d", got, tc.wantProvider)
					}
					if got, _ := a.Metadata["notify_user_id"].(string); got != env.memberA {
						t.Fatalf("failure audit notify_user_id = %q, want initiator %q", got, env.memberA)
					}
					if got, _ := a.Metadata["input_digest"].(string); !strings.HasPrefix(got, "hmac-sha256:") {
						t.Fatalf("failure audit input_digest = %q, want tenant-keyed digest", got)
					}
				}
				if matched != 1 {
					t.Fatalf("failure audit %s/%s count = %d, want 1; records=%+v", tc.wantEvent, tc.wantCode, matched, failureAudits)
				}
			})
		}
	}
}

// TestSplitExternalK4RateLimitAndServerErrorRetryOnceHonorsRetryAfter covers
// controlled 429/503 first-failure-then-success flows: at most two outbound
// story calls, Retry-After honored through the durable queue, one automatic
// retry with a fresh call id, and no third call after success.
func TestSplitExternalK4RateLimitAndServerErrorRetryOnceHonorsRetryAfter(t *testing.T) {
	cases := []struct {
		name         string
		status       int
		retryAfter   time.Duration
		wantCode     string
		wantStatusCl string
	}{
		{name: "429 rate limited", status: http.StatusTooManyRequests, retryAfter: 3 * time.Second, wantCode: splitllm.ErrorCodeProviderCapacity, wantStatusCl: "429"},
		{name: "503 server error", status: http.StatusServiceUnavailable, retryAfter: 2 * time.Second, wantCode: splitllm.ErrorCodeProviderServer, wantStatusCl: "5xx"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			env := newSplitExternalBridgeEnv(t)
			batch := env.createLayered(t, "K4 retry "+tc.name+" sentinel-body-retry", 2)
			epicOut := splitFaultEpicOutput(t)
			storyOut := splitFaultStoryOutput(t)
			retrySentinel := "RETRY-SENTINEL-BODY-" + strconv.Itoa(tc.status)
			provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
				switch n {
				case 1:
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", epicOut), true), nil
				case 2:
					return splitProviderJSON(req, tc.status, map[string]string{
						"Retry-After": strconv.Itoa(int(tc.retryAfter.Seconds())),
					}, splitProviderErrorBody("provider_fixture_"+strconv.Itoa(tc.status), retrySentinel), true), nil
				default:
					return splitProviderJSON(req, http.StatusOK, nil, splitProviderCompletion("model-two", storyOut), true), nil
				}
			}}
			adapter := splitFaultAdapter(env, provider, 0)
			worker := env.newBridgeWorker(adapter)

			epicJob := env.claim(t)
			if err := worker.Process(env.ctx, *epicJob); err != nil {
				t.Fatalf("process epic: %v", err)
			}
			storyJob1 := env.claim(t)
			if err := worker.Process(env.ctx, *storyJob1); err != nil {
				t.Fatalf("process story first failure: %v", err)
			}
			if provider.count() != 2 {
				t.Fatalf("outbound calls after first story failure = %d, want 2", provider.count())
			}
			afterFirst := env.rec(t, batch.ID)
			if afterFirst.Status != SplitBatchStatusGenerating || len(afterFirst.Nodes) != 2 {
				t.Fatalf("batch after first failure status=%s nodes=%d", afterFirst.Status, len(afterFirst.Nodes))
			}
			attempt1 := splitExtAttemptRec(t, afterFirst, SplitKindStory, 1)
			if attempt1.Status != SplitAttemptStatusFailed || attempt1.ErrorCode != tc.wantCode {
				t.Fatalf("first story attempt = %+v, want failed %s", attempt1, tc.wantCode)
			}
			if !splitExtHasAttempt(afterFirst, SplitKindStory, 2) {
				t.Fatalf("missing automatic retry attempt: %+v", afterFirst.Attempts)
			}
			attempt2 := splitExtAttemptRec(t, afterFirst, SplitKindStory, 2)
			if attempt2.Status != SplitAttemptStatusPending || attempt2.CallID == "" || attempt2.CallID == attempt1.CallID ||
				!attempt2.Deadline.Equal(attempt1.Deadline) {
				t.Fatalf("auto retry attempt = %+v, original deadline=%s", attempt2, attempt1.Deadline)
			}

			records := env.audit.Records()
			splitAssertNoSentinel(t, "audit records", splitAuditJSON(records), []string{retrySentinel, "provider-secret", splitExtTemplateTwo})
			retriedAudits := splitBatchFindAudit(records, batch.ID, "success", "")
			retried := 0
			for _, a := range retriedAudits {
				if ev, _ := a.Metadata["event"].(string); ev != SplitAuditLayerRetried {
					continue
				}
				retried++
				if got, _ := a.Metadata["code"].(string); got != tc.wantCode {
					t.Fatalf("retry audit code = %q, want %q", got, tc.wantCode)
				}
				if got, _ := a.Metadata["call_id"].(string); got != attempt1.CallID {
					t.Fatalf("retry audit call_id = %q, want %q", got, attempt1.CallID)
				}
				if got, _ := a.Metadata["status_class"].(string); got != tc.wantStatusCl {
					t.Fatalf("retry audit status_class = %q, want %q", got, tc.wantStatusCl)
				}
				if got := splitAuditInt64(t, a.Metadata, "retry_after_ms"); got != tc.retryAfter.Milliseconds() {
					t.Fatalf("retry audit retry_after_ms = %d, want %d", got, tc.retryAfter.Milliseconds())
				}
				if retryAt, _ := a.Metadata["retry_at"].(string); retryAt == "" {
					t.Fatalf("retry audit retry_at missing: %+v", a.Metadata)
				}
				if got := splitAuditInt64(t, a.Metadata, "provider_status"); got != int64(tc.status) {
					t.Fatalf("retry audit provider_status = %d, want %d", got, tc.status)
				}
			}
			if retried != 1 {
				t.Fatalf("layer_retried audit count = %d, want 1", retried)
			}

			/* Queue must not release the retry before Retry-After elapses. */
			if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
				t.Fatalf("retry claimable before Retry-After: %+v err=%v", next, err)
			}
			env.advance(tc.retryAfter - time.Second)
			if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
				t.Fatalf("retry claimable one second before Retry-After: %+v err=%v", next, err)
			}
			env.advance(time.Second)
			storyJob2 := env.claim(t)
			if storyJob2.CallID != attempt2.CallID || storyJob2.Attempt != 2 || storyJob2.ID == storyJob1.ID {
				t.Fatalf("retry job = %+v, want call=%s attempt=2", storyJob2, attempt2.CallID)
			}
			if err := worker.Process(env.ctx, *storyJob2); err != nil {
				t.Fatalf("process story retry: %v", err)
			}
			if provider.count() != 3 {
				t.Fatalf("outbound calls after retry success = %d, want 3 (epic + 2 story)", provider.count())
			}
			final := env.rec(t, batch.ID)
			if final.Status != SplitBatchStatusReview || len(final.Nodes) != 4 {
				t.Fatalf("final batch status=%s nodes=%d, want review/4", final.Status, len(final.Nodes))
			}
			if got := splitExtAttemptRec(t, final, SplitKindStory, 1); got.Status != SplitAttemptStatusFailed || got.ErrorCode != tc.wantCode {
				t.Fatalf("preserved first attempt = %+v", got)
			}
			if got := splitExtAttemptRec(t, final, SplitKindStory, 2); got.Status != SplitAttemptStatusSucceeded || got.ErrorCode != "" {
				t.Fatalf("retry attempt = %+v, want succeeded", got)
			}
			if env.writerCalls() != 0 {
				t.Fatalf("pre-confirm writer calls = %d, want 0", env.writerCalls())
			}
			if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
				t.Fatalf("third story attempt created after success: %+v err=%v", next, err)
			}
			splitAssertNoSentinel(t, "stored batch", fmt.Sprintf("%+v", final), []string{retrySentinel, "provider-secret"})
		})
	}
}

// TestSplitExternalK4ExhaustedBudgetSendsNothing verifies budget refusal
// before egress: when the tenant budget is exhausted no provider request is
// made, and when the next layer's per-call budget is exhausted after an
// earlier successful layer no further outbound call is made.
func TestSplitExternalK4ExhaustedBudgetSendsNothing(t *testing.T) {
	t.Run("tenant budget exhausted sends zero", func(t *testing.T) {
		env := newSplitExternalBridgeEnvWithOptions(t, splitExternalRealOptions{mutateConfig: func(cfg *splitllm.Config) {
			cfg.Limits.MaxCostPerCallMicros = 1
			cfg.Limits.MaxCostPerTenantMicros = 1
		}})
		batch := env.createLayered(t, "K4 exhausted budget zero send", 1)
		provider := splitPlainSuccessProvider(t, splitFaultEpicOutput(t), splitFaultStoryOutput(t))
		adapter := splitFaultAdapter(env, provider, 0)
		worker := env.newBridgeWorker(adapter)
		job := env.claim(t)
		if err := worker.Process(env.ctx, *job); !errors.Is(err, splitllm.ErrBudgetExceeded) {
			t.Fatalf("Process = %v, want ErrBudgetExceeded", err)
		}
		if provider.count() != 0 {
			t.Fatalf("provider outbound calls = %d, want 0", provider.count())
		}
		rec := env.rec(t, batch.ID)
		attempt := splitExtAttemptRec(t, rec, SplitKindEpic, 1)
		if rec.Status != SplitBatchStatusFailed || attempt.Status != SplitAttemptStatusFailed || attempt.ErrorCode != SplitAttemptErrorFailed {
			t.Fatalf("budget refusal state = batch:%s attempt:%+v", rec.Status, attempt)
		}
		if env.writerCalls() != 0 {
			t.Fatalf("budget refusal wrote business objects")
		}
		if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
			t.Fatalf("budget refusal created retry job: %+v err=%v", next, err)
		}
		extJobs, _, extPending := splitExtJobCounts(env.store)
		if extJobs != 1 || extPending != 0 {
			t.Fatalf("outbox after budget refusal = external:%d pending:%d, want 1/0", extJobs, extPending)
		}
		records := env.audit.Records()
		splitAssertNoForbiddenAuditKeys(t, records)
		failed := splitBatchFindAudit(records, batch.ID, "failed", "")
		if len(failed) != 1 {
			t.Fatalf("budget refusal failure audits = %d, want 1", len(failed))
		}
		if got, _ := failed[0].Metadata["notify_user_id"].(string); got != env.memberA {
			t.Fatalf("budget refusal notify_user_id = %q, want %q", got, env.memberA)
		}
		if got := splitAuditInt64(t, failed[0].Metadata, "cost_micros"); got != 0 {
			t.Fatalf("refused call cost_micros = %d, want 0", got)
		}
	})

	t.Run("next layer budget exhaustion sends nothing further", func(t *testing.T) {
		env := newSplitExternalBridgeEnvWithOptions(t, splitExternalRealOptions{mutateConfig: func(cfg *splitllm.Config) {
			for i := range cfg.Profiles {
				if cfg.Profiles[i].ID == "p2" {
					cfg.Profiles[i].MaxCostPerCallMicros = 1
				}
			}
		}})
		batch := env.createLayered(t, "K4 layer budget exhausted", 2)
		provider := splitPlainSuccessProvider(t, splitFaultEpicOutput(t), splitFaultStoryOutput(t))
		adapter := splitFaultAdapter(env, provider, 0)
		worker := env.newBridgeWorker(adapter)

		epicJob := env.claim(t)
		if err := worker.Process(env.ctx, *epicJob); err != nil {
			t.Fatalf("process epic: %v", err)
		}
		if provider.count() != 1 {
			t.Fatalf("epic provider calls = %d, want 1", provider.count())
		}
		storyJob := env.claim(t)
		if err := worker.Process(env.ctx, *storyJob); !errors.Is(err, splitllm.ErrBudgetExceeded) {
			t.Fatalf("story Process = %v, want ErrBudgetExceeded", err)
		}
		if provider.count() != 1 {
			t.Fatalf("provider calls after story budget refusal = %d, want still 1", provider.count())
		}
		rec := env.rec(t, batch.ID)
		if rec.Status != SplitBatchStatusFailed || len(rec.Nodes) != 2 {
			t.Fatalf("batch after story refusal = status:%s nodes:%d, want failed/2 preserved", rec.Status, len(rec.Nodes))
		}
		storyAttempt := splitExtAttemptRec(t, rec, SplitKindStory, 1)
		if storyAttempt.Status != SplitAttemptStatusFailed || storyAttempt.ErrorCode != SplitAttemptErrorFailed {
			t.Fatalf("story attempt after refusal = %+v", storyAttempt)
		}
		if splitExtHasAttempt(rec, SplitKindStory, 2) {
			t.Fatalf("budget refusal created retry attempt: %+v", rec.Attempts)
		}
		if env.writerCalls() != 0 {
			t.Fatalf("budget refusal wrote business objects")
		}
		records := env.audit.Records()
		splitAssertNoForbiddenAuditKeys(t, records)
		failed := splitBatchFindAudit(records, batch.ID, "failed", "")
		if len(failed) != 1 {
			t.Fatalf("story refusal failure audits = %d, want 1", len(failed))
		}
		if got, _ := failed[0].Metadata["notify_user_id"].(string); got != env.memberA {
			t.Fatalf("story refusal notify_user_id = %q, want %q", got, env.memberA)
		}
	})
}

// TestSplitExternalK7AuditReconciliationConfirmAndSentinelScan exercises a
// complete two-layer external generation with the real adapter over a local
// fixture, edits the reviewed tree, confirms it, and reconciles the audit
// trail by call_id: input/result digests, model/profile/template/policy
// metadata, result, edit/confirm reference, dropped-result reason, separate
// sentinel scans of runtime logs and audit records (no body, credential,
// template or SDK payload), and zero business writes before confirm.
func TestSplitExternalK7AuditReconciliationConfirmAndSentinelScan(t *testing.T) {
	var runtimeLogs bytes.Buffer
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&runtimeLogs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previousLogger)
	var stdLogs bytes.Buffer
	previousLogWriter := log.Writer()
	log.SetOutput(&stdLogs)
	defer log.SetOutput(previousLogWriter)

	sourceSentinel := "K7-SENTINEL-SOURCE-BODY-7f3a"
	providerBodySentinel := "K7-SENTINEL-PROVIDER-BODY-5c8d"
	env := newSplitExternalBridgeEnv(t)
	batch := env.createLayered(t, "K7 audit reconciliation "+sourceSentinel, 2)

	epicOut := splitFaultEpicOutput(t)
	storyOut := splitFaultStoryOutput(t)
	provider := &splitProviderStub{respond: func(req *http.Request, n int) (*http.Response, error) {
		content := storyOut
		if n == 1 {
			content = epicOut
		}
		body := splitProviderCompletionBody("model-two", map[string]any{"role": "assistant", "content": content}, map[string]any{
			"system_fingerprint": providerBodySentinel,
			"extra_debug":        map[string]any{"raw": providerBodySentinel},
		})
		return splitProviderJSON(req, http.StatusOK, nil, body, true), nil
	}}
	adapter := splitFaultAdapter(env, provider, 0)
	worker := env.newBridgeWorker(adapter)

	epicJob := env.claim(t)
	epicCallID := epicJob.CallID
	if err := worker.Process(env.ctx, *epicJob); err != nil {
		t.Fatalf("process epic: %v", err)
	}
	storyJob := env.claim(t)
	storyCallID := storyJob.CallID
	if err := worker.Process(env.ctx, *storyJob); err != nil {
		t.Fatalf("process story: %v", err)
	}
	if provider.count() != 2 {
		t.Fatalf("provider calls = %d, want 2", provider.count())
	}
	beforeEdit := env.rec(t, batch.ID)
	if beforeEdit.Status != SplitBatchStatusReview || len(beforeEdit.Nodes) != 4 {
		t.Fatalf("before edit status=%s nodes=%d", beforeEdit.Status, len(beforeEdit.Nodes))
	}
	if len(env.store.Targets()) != 0 || len(env.store.Origins()) != 0 || len(env.store.Events()) != 0 {
		t.Fatalf("business objects created before confirm: targets=%d origins=%d events=%d",
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}
	if env.writerCalls() != 0 {
		t.Fatalf("writer called before confirm: %d", env.writerCalls())
	}

	/* Human edit before confirm; confirm must reference the edited tree hash. */
	contract := beforeEdit.Contract()
	editedNodes := append([]SplitNode{}, contract.Nodes...)
	editedNodes[0].Fields.Title = editedNodes[0].Fields.Title + " edited"
	editedRec := env.putTree(t, SplitBatch{ID: contract.ID, Rev: contract.Rev}, uuid.NewString(), editedNodes, contract.Steps, contract.IncludeChildren)
	edited := splitDecodeBatch(t, editedRec, http.StatusOK)
	if edited.TreeHash == beforeEdit.TreeHash || len(edited.Nodes) != 4 {
		t.Fatalf("edited tree hash=%s nodes=%d, want new hash and 4 nodes", edited.TreeHash, len(edited.Nodes))
	}
	if len(env.store.Targets()) != 0 {
		t.Fatalf("editing before confirm created targets: %d", len(env.store.Targets()))
	}

	confirmKey := uuid.NewString()
	confirmRec := env.confirmBatch(t, humanP(env.memberA), edited, confirmKey, edited.TreeHash, edited.SnapshotHash, edited.Rev)
	committed := splitDecodeBatch(t, confirmRec, http.StatusOK)
	if committed.Status != SplitBatchStatusCommitted || len(committed.Result) != 4 {
		t.Fatalf("confirmed batch = status:%s results=%d", committed.Status, len(committed.Result))
	}
	if len(env.store.Targets()) != 4 || len(env.store.Events()) != 1 {
		t.Fatalf("after confirm targets=%d events=%d, want 4/1", len(env.store.Targets()), len(env.store.Events()))
	}
	confirmEvent := env.store.Events()[0]

	/* Reconcile audit trail by call_id. */
	records := env.audit.Records()
	sentenceList := []string{sourceSentinel, providerBodySentinel, "provider-secret",
		splitExtTemplateOne, splitExtTemplateTwo, splitExtTemplateThree}
	splitAssertNoSentinel(t, "audit records", splitAuditJSON(records), sentenceList)
	splitAssertNoForbiddenAuditKeys(t, records)

	savedByCall := map[string]AuditRecord{}
	for _, rec := range records {
		if rec.TargetID != batch.ID {
			continue
		}
		if ev, _ := rec.Metadata["event"].(string); ev != SplitAuditLayerSaved {
			continue
		}
		callID, _ := rec.Metadata["call_id"].(string)
		if callID == "" {
			t.Fatalf("layer_saved audit missing call_id: %+v", rec.Metadata)
		}
		savedByCall[callID] = rec
	}
	if len(savedByCall) != 2 {
		t.Fatalf("layer_saved audits by call_id = %d, want 2", len(savedByCall))
	}
	checks := []struct {
		step      string
		callID    string
		attemptID string
		profileID string
		model     string
		template  string
	}{
		{SplitKindEpic, epicCallID, epicJob.AttemptID, "p1", "model-one", splitExtTemplateOne},
		{SplitKindStory, storyCallID, storyJob.AttemptID, "p2", "model-two", splitExtTemplateTwo},
	}
	for _, want := range checks {
		rec, ok := savedByCall[want.callID]
		if !ok {
			t.Fatalf("missing layer_saved audit for call_id %s", want.callID)
		}
		meta := rec.Metadata
		if rec.TenantID != env.tenantA || rec.WorkspaceID != env.wsA1 || rec.ProjectID == "" {
			t.Fatalf("audit scope mismatch for %s: tenant=%s workspace=%s project=%s", want.step, rec.TenantID, rec.WorkspaceID, rec.ProjectID)
		}
		if got, _ := meta["step"].(string); got != want.step {
			t.Fatalf("audit step = %q, want %q", got, want.step)
		}
		if got, _ := meta["attempt_id"].(string); got != want.attemptID {
			t.Fatalf("audit attempt_id = %q, want %q", got, want.attemptID)
		}
		if got, _ := meta["profile_id"].(string); got != want.profileID {
			t.Fatalf("audit profile_id = %q, want %q", got, want.profileID)
		}
		if got, _ := meta["model"].(string); got != want.model {
			t.Fatalf("audit model = %q, want %q", got, want.model)
		}
		if got, _ := meta["generation"].(int64); got != 3 {
			t.Fatalf("audit generation = %v, want 3", meta["generation"])
		}
		if got := splitAuditInt64(t, meta, "policy_rev"); got != 4 {
			t.Fatalf("audit policy_rev = %d, want 4", got)
		}
		if got, _ := meta["template_digest"].(string); got != splitllm.TemplateBodyDigest(want.template) {
			t.Fatalf("audit template_digest = %q, want %q", got, splitllm.TemplateBodyDigest(want.template))
		}
		if got, _ := meta["source_kind"].(string); got != SplitSourceRequirement {
			t.Fatalf("audit source_kind = %q, want requirement", got)
		}
		if got, _ := meta["source_id"].(string); got != beforeEdit.Source.ID {
			t.Fatalf("audit source_id = %q, want %q", got, beforeEdit.Source.ID)
		}
		if got := splitAuditInt64(t, meta, "source_rev"); got != beforeEdit.Source.Rev {
			t.Fatalf("audit source_rev = %d, want %d", got, beforeEdit.Source.Rev)
		}
		if got, _ := meta["scope_kind"].(string); got == "" {
			t.Fatalf("audit scope_kind missing: %+v", meta)
		}
		if got, _ := meta["scope_key"].(string); got == "" {
			t.Fatalf("audit scope_key missing: %+v", meta)
		}
		if got, _ := meta["status_class"].(string); got != "2xx" {
			t.Fatalf("audit status_class = %q, want 2xx", got)
		}
		if got := splitAuditInt64(t, meta, "provider_status"); got != 200 {
			t.Fatalf("audit provider_status = %d, want 200", got)
		}
		if _, exists := meta["duration_ms"]; !exists {
			t.Fatalf("audit duration_ms missing: %+v", meta)
		}
		if got := splitAuditInt64(t, meta, "input_tokens"); got != 100 {
			t.Fatalf("audit input_tokens = %d, want 100", got)
		}
		if got := splitAuditInt64(t, meta, "output_tokens"); got != 50 {
			t.Fatalf("audit output_tokens = %d, want 50", got)
		}
		if got := splitAuditInt64(t, meta, "cost_micros"); got != 1 {
			t.Fatalf("audit cost_micros = %d, want 1", got)
		}
		if known, _ := meta["usage_known"].(bool); !known {
			t.Fatalf("audit usage_known = %v, want true", meta["usage_known"])
		}
		for _, digestKey := range []string{"input_digest", "result_digest"} {
			if got, _ := meta[digestKey].(string); !strings.HasPrefix(got, "hmac-sha256:") || len(got) != len("hmac-sha256:")+64 {
				t.Fatalf("audit %s = %q, want tenant-keyed hmac-sha256 digest", digestKey, got)
			}
		}
		if got, _ := meta["disposition"].(string); got != SplitLayerDispositionSaved {
			t.Fatalf("audit disposition = %q, want saved", got)
		}
		binding, ok := meta["binding"].(map[string]any)
		if !ok || binding["call_id"] != want.callID || binding["profile_id"] != want.profileID ||
			binding["model"] != want.model || binding["generation"] != int64(3) {
			t.Fatalf("audit binding = %#v", meta["binding"])
		}
	}

	/* Confirm audit references the edited tree, event id and every call id. */
	confirmAudits := splitBatchFindAudit(records, batch.ID, "success", "confirm")
	if len(confirmAudits) != 1 {
		t.Fatalf("confirm audits = %d, want 1", len(confirmAudits))
	}
	cm := confirmAudits[0].Metadata
	if got, _ := cm["confirm_event_id"].(string); got != confirmEvent.ID {
		t.Fatalf("confirm audit event id = %q, want %q", got, confirmEvent.ID)
	}
	if got, _ := cm["tree_hash"].(string); got != edited.TreeHash {
		t.Fatalf("confirm audit tree_hash = %q, want edited hash %q", got, edited.TreeHash)
	}
	if got, _ := cm["source_rev"].(int64); got != beforeEdit.Source.Rev {
		t.Fatalf("confirm audit source_rev = %v, want %d", cm["source_rev"], beforeEdit.Source.Rev)
	}
	if got, _ := cm["generation"].(int64); got != 3 {
		t.Fatalf("confirm audit generation = %v, want 3", cm["generation"])
	}
	callIDsRaw, ok := cm["call_ids"].([]string)
	if !ok || len(callIDsRaw) != 2 {
		t.Fatalf("confirm audit call_ids = %#v, want 2 call ids", cm["call_ids"])
	}
	callSet := map[string]bool{}
	for _, id := range callIDsRaw {
		callSet[id] = true
	}
	if !callSet[epicCallID] || !callSet[storyCallID] {
		t.Fatalf("confirm audit call_ids = %v, want %s and %s", callIDsRaw, epicCallID, storyCallID)
	}
	if confirmEvent.BatchID != batch.ID || confirmEvent.TreeHash != edited.TreeHash || confirmEvent.Generation != 3 {
		t.Fatalf("confirm event = %+v", confirmEvent)
	}

	/* A late duplicate result is dropped and audited by call_id with reason. */
	beforeDropRev := env.rec(t, batch.ID).Rev
	lateOut := splitCandidateJSON(t, SplitKindEpic, []map[string]any{
		splitCandidateItem(SplitOrphanSource, "Late Duplicate Epic"),
	})
	if err := env.bridge.WriteBack(env.ctx, *epicJob, splitllm.Result{
		ProviderStatus: 200, Output: []byte(lateOut), UsageKnown: true, CostMicros: 1,
		StatusClass: "2xx", InputDigest: "hmac-sha256:" + strings.Repeat("a", 64),
		ResultDigest: "hmac-sha256:" + strings.Repeat("b", 64),
	}); err != nil {
		t.Fatalf("late duplicate write-back: %v", err)
	}
	afterDrop := env.rec(t, batch.ID)
	if afterDrop.Rev != beforeDropRev || afterDrop.Status != SplitBatchStatusCommitted || len(env.store.Targets()) != 4 || len(env.store.Events()) != 1 {
		t.Fatalf("late duplicate mutated committed state: rev %d->%d status=%s targets=%d events=%d",
			beforeDropRev, afterDrop.Rev, afterDrop.Status, len(env.store.Targets()), len(env.store.Events()))
	}
	dropAudits := splitBatchFindAudit(env.audit.Records(), batch.ID, "denied", "")
	droppedByCall := 0
	for _, a := range dropAudits {
		if ev, _ := a.Metadata["event"].(string); ev != SplitAuditLayerDropped {
			continue
		}
		if got, _ := a.Metadata["call_id"].(string); got != epicCallID {
			continue
		}
		droppedByCall++
		if got, res := a.Metadata["disposition"].(string), SplitLayerDispositionDroppedDuplicate; got != res {
			t.Fatalf("drop audit disposition = %q, want %q", got, res)
		}
		if got, _ := a.Metadata["code"].(string); got != "ATTEMPT_ALREADY_TERMINAL" {
			t.Fatalf("drop audit code = %q, want ATTEMPT_ALREADY_TERMINAL", got)
		}
	}
	if droppedByCall != 1 {
		t.Fatalf("dropped audit for call %s = %d, want 1", epicCallID, droppedByCall)
	}

	/* Runtime logs and final audit are scanned separately for sentinels. */
	splitAssertNoSentinel(t, "runtime slog output", runtimeLogs.String(), sentenceList)
	splitAssertNoSentinel(t, "runtime stdlib log output", stdLogs.String(), sentenceList)
	finalRecords := env.audit.Records()
	splitAssertNoSentinel(t, "final audit records", splitAuditJSON(finalRecords), sentenceList)
	splitAssertNoForbiddenAuditKeys(t, finalRecords)

	/*
		This package has no training store or training write API. The K7 flow's
		actual persistence boundaries are MemorySplitStore (batch/tree plus
		confirmation targets/events), MemoryAuditSink (audit records), and the
		read-only source snapshot. Verify those boundaries and zero extra
		generation calls directly; do not infer storage behavior from audit text.
	*/
	if len(env.store.Targets()) != 4 || len(env.store.Origins()) != 4 || len(env.store.Events()) != 1 {
		t.Fatalf("final business writes targets=%d origins=%d events=%d, want 4/4/1",
			len(env.store.Targets()), len(env.store.Origins()), len(env.store.Events()))
	}
	if provider.count() != 2 {
		t.Fatalf("provider calls at end = %d, want 2", provider.count())
	}
	if next, err := env.bridge.Claim(env.ctx); err != nil || next != nil {
		t.Fatalf("unexpected extra generation job after confirm: %+v err=%v", next, err)
	}
}
