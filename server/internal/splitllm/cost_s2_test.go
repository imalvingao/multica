package splitllm

import (
	"context"
	"errors"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestComputeCostMicrosPricingAndFailClosed(t *testing.T) {
	cost, err := ComputeCostMicros(100, 50, 1_000_000, 2_000_000)
	if err != nil || cost != 200 {
		t.Fatalf("cost = %d err=%v, want 200", cost, err)
	}
	// Fractional micro-units round up so cost is never under-counted.
	cost, err = ComputeCostMicros(1, 0, 1, 1)
	if err != nil || cost != 1 {
		t.Fatalf("ceil cost = %d err=%v, want 1", cost, err)
	}
	for _, tc := range []struct {
		name               string
		prompt, completion int64
		inPrice, outPrice  int64
	}{
		{"missing input price", 1, 1, 0, 1},
		{"missing output price", 1, 1, 1, 0},
		{"negative input price", 1, 1, -1, 1},
		{"negative tokens", -1, 1, 1, 1},
		{"overflow result", math.MaxInt64 / 2, 0, 1_000_000, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ComputeCostMicros(tc.prompt, tc.completion, tc.inPrice, tc.outPrice); !errors.Is(err, PricingError) {
				t.Fatalf("err = %v, want PricingError", err)
			}
		})
	}
	if _, err := WorstCaseCallCostMicros(1000, 128, 1_000_000, 1_000_000); err != nil {
		t.Fatalf("worst case: %v", err)
	}
	if _, err := WorstCaseCallCostMicros(-1, 128, 1, 1); !errors.Is(err, PricingError) {
		t.Fatalf("negative bytes err = %v, want PricingError", err)
	}
}

func TestTenantKeyedDigestIsScopedAndDeterministic(t *testing.T) {
	base := TenantKeyedDigest("secret-a", "tenant-a", "input", []byte("payload"))
	if !strings.HasPrefix(base, "hmac-sha256:") || len(base) != len("hmac-sha256:")+64 {
		t.Fatalf("digest = %q", base)
	}
	if base != TenantKeyedDigest("secret-a", "tenant-a", "input", []byte("payload")) {
		t.Fatalf("digest is not deterministic")
	}
	if base == TenantKeyedDigest("secret-b", "tenant-a", "input", []byte("payload")) ||
		base == TenantKeyedDigest("secret-a", "tenant-b", "input", []byte("payload")) ||
		base == TenantKeyedDigest("secret-a", "tenant-a", "result", []byte("payload")) {
		t.Fatalf("digest must change with secret, tenant or domain")
	}
	if base == TenantKeyedDigest("secret-a", "tenant-a", "input", []byte("other")) {
		t.Fatalf("digest must change with payload")
	}
}

func TestStatusClassAndRetryAfterParsing(t *testing.T) {
	for status, want := range map[int]string{0: "none", 200: "2xx", 401: "4xx", 429: "429", 500: "5xx", 503: "5xx", 302: "3xx"} {
		if got := statusClass(status); got != want {
			t.Fatalf("statusClass(%d) = %q, want %q", status, got, want)
		}
	}
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		header string
		want   time.Duration
	}{
		{"", 0},
		{"-5", 0},
		{"3", 3 * time.Second},
		{"999999999999", 24 * time.Hour},
		{now.Add(5 * time.Second).Format(http.TimeFormat), 5 * time.Second},
		{now.Add(-5 * time.Second).Format(http.TimeFormat), 0},
		{"garbage", 0},
	}
	for _, tc := range cases {
		if got := parseRetryAfter(tc.header, now); got != tc.want {
			t.Fatalf("parseRetryAfter(%q) = %s, want %s", tc.header, got, tc.want)
		}
	}
}

func TestAdapterPricingAndUsageFailClosed(t *testing.T) {
	t.Run("missing pricing rejects before egress", func(t *testing.T) {
		h := newAdapterHarness(t, nil)
		h.respondOK(validEpicOutput)
		inv := validAdapterInvocation(t)
		inv.InputMicrosPerMillionTokens = 0
		if _, err := h.adapter.Invoke(context.Background(), inv); !errors.Is(err, ErrInvocationRejected) {
			t.Fatalf("Invoke err = %v, want ErrInvocationRejected", err)
		}
		if h.count() != 0 {
			t.Fatalf("outbound requests = %d, want 0", h.count())
		}
	})
	t.Run("usage maps to cost and tenant-keyed digests", func(t *testing.T) {
		h := newAdapterHarness(t, nil)
		h.respondOK(validEpicOutput)
		inv := validAdapterInvocation(t)
		result, err := h.adapter.Invoke(context.Background(), inv)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.ErrorCode != "" || !result.UsageKnown || result.CostMicros != 200 ||
			result.InputTokens != 100 || result.OutputTokens != 50 ||
			result.StatusClass != "2xx" || result.DurationMS < 0 {
			t.Fatalf("result = %+v", result)
		}
		if !strings.HasPrefix(result.InputDigest, "hmac-sha256:") || !strings.HasPrefix(result.ResultDigest, "hmac-sha256:") {
			t.Fatalf("digests = input:%q result:%q", result.InputDigest, result.ResultDigest)
		}
		otherTenant := inv
		otherTenant.Job.TenantID = uuid.NewString()
		h2 := newAdapterHarness(t, nil)
		h2.respondOK(validEpicOutput)
		other, err := h2.adapter.Invoke(context.Background(), otherTenant)
		if err != nil {
			t.Fatalf("other tenant Invoke: %v", err)
		}
		if other.InputDigest == result.InputDigest || other.ResultDigest == result.ResultDigest {
			t.Fatalf("tenant-keyed digests must differ across tenants")
		}
	})
	t.Run("missing usage marks cost unknown", func(t *testing.T) {
		h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
			return okResponse(req, completionJSON(validEpicOutput, func(msg, choice, root map[string]any) {
				delete(root, "usage")
			})), nil
		})
		result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.UsageKnown || result.CostMicros != 0 || result.ErrorCode != "" {
			t.Fatalf("missing usage result = %+v", result)
		}
	})
}

func TestAdapterRetryableAndTerminalProviderClassification(t *testing.T) {
	t.Run("429 honors Retry-After and is retryable capacity", func(t *testing.T) {
		h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
			resp := jsonResponse(req, http.StatusTooManyRequests, `{"error":{"message":"synthetic rate limit body sentinel","type":"rate_limit_error"}}`)
			resp.Header.Set("Retry-After", "3")
			return resp, nil
		})
		result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.ErrorCode != ErrorCodeProviderCapacity || !result.Retryable ||
			result.RetryAfter != 3*time.Second || result.StatusClass != "429" || result.ProviderStatus != 429 {
			t.Fatalf("result = %+v", result)
		}
		if strings.Contains(result.StatusClass, "sentinel") {
			t.Fatalf("status class leaked body")
		}
	})
	t.Run("503 is retryable server error", func(t *testing.T) {
		h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
			resp := jsonResponse(req, http.StatusServiceUnavailable, `{"error":{"message":"overloaded"}}`)
			resp.Header.Set("Retry-After", "1")
			return resp, nil
		})
		result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.ErrorCode != ErrorCodeProviderServer || !result.Retryable ||
			result.RetryAfter != time.Second || result.StatusClass != "5xx" {
			t.Fatalf("result = %+v", result)
		}
	})
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"hard quota 429", 429, `{"error":{"message":"quota","code":"insufficient_quota","type":"insufficient_quota"}}`},
		{"hard quota 402", 402, `{"error":{"message":"billing"}}`},
		{"credential 429", 429, `{"error":{"message":"bad key","code":"invalid_api_key","type":"authentication_error"}}`},
		{"credential 401", 401, `{"error":{"message":"bad key","type":"authentication_error"}}`},
		{"policy 400", 400, `{"error":{"message":"policy rejected"}}`},
	} {
		t.Run(tc.name+" is terminal AGENT_FAILED", func(t *testing.T) {
			h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
				return jsonResponse(req, tc.status, tc.body), nil
			})
			result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
			if err != nil {
				t.Fatalf("Invoke: %v", err)
			}
			if result.ErrorCode != ErrorCodeFailed || result.Retryable || result.RetryAfter != 0 {
				t.Fatalf("result = %+v, want terminal AGENT_FAILED", result)
			}
		})
	}
	t.Run("isolation TLS failure is terminal AGENT_FAILED", func(t *testing.T) {
		h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
			resp := okResponse(req, completionJSON(validEpicOutput, nil))
			resp.TLS = nil
			return resp, nil
		})
		result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.ErrorCode != ErrorCodeFailed || result.Retryable {
			t.Fatalf("result = %+v", result)
		}
	})
	t.Run("network failure is retryable provider network", func(t *testing.T) {
		h := newAdapterHarness(t, func(req *http.Request, n int) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		})
		result, err := h.adapter.Invoke(context.Background(), validAdapterInvocation(t))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if result.ErrorCode != ErrorCodeProviderNetwork || !result.Retryable {
			t.Fatalf("result = %+v", result)
		}
	})
}

func TestWorkerPerCallBudgetRefusalAndTenantIsolation(t *testing.T) {
	tenantB := uuid.NewString()
	h := newWorkerHarness(t, func(c *Config) {
		c.TenantWhitelist = append(c.TenantWhitelist, tenantB)
		c.Limits.MaxCostPerCallMicros = 100_000
		c.Limits.MaxCostPerTenantMicros = 52_000
	})
	// First call settles nearly the whole tenant budget.
	first := h.job()
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 51_999}, nil
	}
	if err := h.worker.Process(context.Background(), first); err != nil {
		t.Fatalf("first Process: %v", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("first invoker=%d writer=%d, want 1/1", h.invoker.count(), h.writer.count())
	}
	// The next pre-call worst-case cost no longer fits the tenant budget: zero send.
	second := h.job()
	if err := h.worker.Process(context.Background(), second); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("second Process = %v, want ErrBudgetExceeded", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("budget exhaustion sent: invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	// Another tenant keeps its own budget and can still send.
	third := h.job()
	third.TenantID = tenantB
	if err := h.worker.Process(context.Background(), third); err != nil {
		t.Fatalf("other tenant Process: %v", err)
	}
	if h.invoker.count() != 2 || h.writer.count() != 2 {
		t.Fatalf("other tenant invoker=%d writer=%d, want 2/2", h.invoker.count(), h.writer.count())
	}
	snap := h.worker.Metrics()
	if snap.BudgetRejections != 1 {
		t.Fatalf("budget rejections = %d, want 1", snap.BudgetRejections)
	}
	if got := snap.PerTenant[tenantKey(testTenant)].BudgetDenied; got != 1 {
		t.Fatalf("tenant A budget denied = %d, want 1", got)
	}
	if got := snap.PerTenant[tenantKey(tenantB)].BudgetDenied; got != 0 {
		t.Fatalf("tenant B budget denied = %d, want 0", got)
	}
}

func TestWorkerUnknownCostIsNotAdopted(t *testing.T) {
	h := newWorkerHarness(t)
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: false, CostMicros: 0}, nil
	}
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCostUnknown) {
		t.Fatalf("Process = %v, want ErrCostUnknown", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 0 {
		t.Fatalf("unknown cost invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerPerTenantConcurrencyIsolation(t *testing.T) {
	tenantB := uuid.NewString()
	h := newWorkerHarness(t, func(c *Config) {
		c.TenantWhitelist = append(c.TenantWhitelist, tenantB)
		c.Limits.MaxConcurrency = 2
		c.Limits.MaxConcurrencyPerTenant = 1
		c.Limits.MaxRequestsPerMinute = 10
		c.Limits.MaxRequestsPerMinutePerTenant = 10
	})
	started := make(chan struct{})
	release := make(chan struct{})
	var calls int
	h.invoker.invoke = func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Job.TenantID == testTenant {
			calls++
			if calls == 1 {
				close(started)
				<-release
			}
		}
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	<-started
	// The same tenant is isolated at its own concurrency cap.
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCapacity) {
		t.Fatalf("same tenant second Process = %v, want ErrCapacity", err)
	}
	// Another tenant is not blocked by tenant A's in-flight call.
	jobB := h.job()
	jobB.TenantID = tenantB
	if err := h.worker.Process(context.Background(), jobB); err != nil {
		t.Fatalf("tenant B Process: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("tenant A first Process: %v", err)
	}
	if h.invoker.count() != 2 || h.writer.count() != 2 {
		t.Fatalf("invoker=%d writer=%d, want 2/2", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerPerTenantRateIsolation(t *testing.T) {
	tenantB := uuid.NewString()
	h := newWorkerHarness(t, func(c *Config) {
		c.TenantWhitelist = append(c.TenantWhitelist, tenantB)
		c.Limits.MaxRequestsPerMinute = 10
		c.Limits.MaxRequestsPerMinutePerTenant = 1
		c.Limits.MaxConcurrencyPerTenant = 2
	})
	if err := h.worker.Process(context.Background(), h.job()); err != nil {
		t.Fatalf("tenant A first Process: %v", err)
	}
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrRateLimit) {
		t.Fatalf("tenant A second Process = %v, want ErrRateLimit", err)
	}
	jobB := h.job()
	jobB.TenantID = tenantB
	if err := h.worker.Process(context.Background(), jobB); err != nil {
		t.Fatalf("tenant B Process: %v", err)
	}
	if h.invoker.count() != 2 || h.writer.count() != 2 {
		t.Fatalf("invoker=%d writer=%d, want 2/2", h.invoker.count(), h.writer.count())
	}
	snap := h.worker.Metrics()
	if snap.PerTenant[tenantKey(testTenant)].RateLimited != 1 {
		t.Fatalf("tenant A rate limited = %d, want 1", snap.PerTenant[tenantKey(testTenant)].RateLimited)
	}
	if snap.PerTenant[tenantKey(tenantB)].RateLimited != 0 {
		t.Fatalf("tenant B rate limited = %d, want 0", snap.PerTenant[tenantKey(tenantB)].RateLimited)
	}
}

func TestWorkerMetricsMonitorQueueP95ProviderErrorsAndCost(t *testing.T) {
	h := newWorkerHarness(t)
	call := 0
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		call++
		h.now = h.now.Add(100 * time.Millisecond)
		switch call {
		case 1:
			return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 100}, nil
		case 2:
			return Result{ProviderStatus: 429, ErrorCode: ErrorCodeProviderCapacity, Retryable: true, RetryAfter: time.Second, UsageKnown: true, CostMicros: 50}, nil
		default:
			return Result{ProviderStatus: 200, ErrorCode: ErrorCodeInvalidOutput, Retryable: false}, nil
		}
	}
	for i, wait := range []time.Duration{time.Second, 2 * time.Second, 3 * time.Second} {
		job := h.job()
		job.QueuedAt = h.now.Add(-wait)
		job.CallID = uuid.NewString()
		job.AttemptID = uuid.NewString()
		job.ID = uuid.NewString()
		if err := h.worker.Process(context.Background(), job); err != nil {
			t.Fatalf("job %d Process: %v", i+1, err)
		}
	}
	snap := h.worker.Metrics()
	if snap.Dispatched != 3 || snap.Succeeded != 1 || snap.Failed != 2 {
		t.Fatalf("counters dispatched=%d succeeded=%d failed=%d", snap.Dispatched, snap.Succeeded, snap.Failed)
	}
	if snap.ProviderRateLimited != 1 || snap.StructuralFailures != 1 {
		t.Fatalf("provider rate=%d structural=%d", snap.ProviderRateLimited, snap.StructuralFailures)
	}
	if snap.CostMicros != 150 {
		t.Fatalf("cost micros = %d, want 150", snap.CostMicros)
	}
	if snap.QueueWaitSamples != 3 || snap.QueueWaitP95MS < 3000 {
		t.Fatalf("queue samples=%d p95=%d, want 3 and >=3000", snap.QueueWaitSamples, snap.QueueWaitP95MS)
	}
	if snap.CallDurationP95MS < 100 {
		t.Fatalf("call p95 = %d, want >=100", snap.CallDurationP95MS)
	}
	per := snap.PerTenant[tenantKey(testTenant)]
	if per.Dispatched != 3 || per.Succeeded != 1 || per.Failed != 2 || per.CostMicros != 150 {
		t.Fatalf("per tenant metrics = %+v", per)
	}
}

func testWorkerDefaultWorstCaseCost(t *testing.T) int64 {
	t.Helper()
	cfg := validConfig()
	cfg.Normalize()
	profile, tpl, ok := cfg.Profile("p1")
	if !ok {
		t.Fatal("default profile p1 missing")
	}
	cost, err := WorstCaseCallCostMicros(
		worstCaseRequestBytes(tpl.Body, nil),
		profile.MaxOutputTokens,
		profile.InputMicrosPerMillionTokens,
		profile.OutputMicrosPerMillionTokens,
	)
	if err != nil || cost <= 0 {
		t.Fatalf("default worst-case cost = %d err=%v", cost, err)
	}
	return cost
}

func TestWorkerInFlightBudgetReservationBlocksConcurrentTenantOverspend(t *testing.T) {
	worst := testWorkerDefaultWorstCaseCost(t)
	budget := worst*2 - 1
	tenantB := uuid.NewString()
	h := newWorkerHarness(t, func(c *Config) {
		c.TenantWhitelist = append(c.TenantWhitelist, tenantB)
		c.Limits.MaxConcurrency = 2
		c.Limits.MaxConcurrencyPerTenant = 2
		c.Limits.MaxCostPerTenantMicros = budget
		c.Limits.MaxRequestsPerMinute = 10
		c.Limits.MaxRequestsPerMinutePerTenant = 10
	})
	started := make(chan struct{})
	release := make(chan struct{})
	var blockOnce sync.Once
	h.invoker.invoke = func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Job.TenantID == testTenant {
			blockOnce.Do(func() {
				close(started)
				<-release
			})
		}
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	<-started

	// The first in-flight call reserves its worst-case upper bound. A second
	// concurrent call for the same tenant must not fit the remaining budget.
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("same-tenant concurrent Process = %v, want ErrBudgetExceeded", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 0 {
		t.Fatalf("same-tenant overspend invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
	}

	// Another tenant has its own budget and can still send while tenant A is in flight.
	jobB := h.job()
	jobB.TenantID = tenantB
	if err := h.worker.Process(context.Background(), jobB); err != nil {
		t.Fatalf("tenant B Process: %v", err)
	}
	if h.invoker.count() != 2 || h.writer.count() != 1 {
		t.Fatalf("tenant B invoker=%d writer=%d, want 2/1", h.invoker.count(), h.writer.count())
	}

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("tenant A first Process: %v", err)
	}
	if h.invoker.count() != 2 || h.writer.count() != 2 {
		t.Fatalf("after settlement invoker=%d writer=%d, want 2/2", h.invoker.count(), h.writer.count())
	}
	snap := h.worker.Metrics()
	if snap.BudgetRejections != 1 || snap.PerTenant[tenantKey(testTenant)].BudgetDenied != 1 {
		t.Fatalf("budget rejections=%d tenant A denied=%d, want 1/1",
			snap.BudgetRejections, snap.PerTenant[tenantKey(testTenant)].BudgetDenied)
	}
	if snap.PerTenant[tenantKey(tenantB)].BudgetDenied != 0 {
		t.Fatalf("tenant B budget denied = %d, want 0", snap.PerTenant[tenantKey(tenantB)].BudgetDenied)
	}
}

func TestWorkerReservationSettlementAndUnknownCostHandling(t *testing.T) {
	worst := testWorkerDefaultWorstCaseCost(t)
	newBudgetHarness := func(t *testing.T, budget int64) *workerHarness {
		t.Helper()
		return newWorkerHarness(t, func(c *Config) {
			c.Limits.MaxConcurrency = 2
			c.Limits.MaxConcurrencyPerTenant = 2
			c.Limits.MaxCostPerTenantMicros = budget
			c.Limits.MaxRequestsPerMinute = 10
			c.Limits.MaxRequestsPerMinutePerTenant = 10
		})
	}
	okResult := Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}

	t.Run("settlement releases reservation and charges actual cost", func(t *testing.T) {
		h := newBudgetHarness(t, worst*2-1)
		h.invoker.invoke = func(context.Context, Invocation) (Result, error) { return okResult, nil }
		if err := h.worker.Process(context.Background(), h.job()); err != nil {
			t.Fatalf("first Process: %v", err)
		}
		if err := h.worker.Process(context.Background(), h.job()); err != nil {
			t.Fatalf("second Process after settlement: %v", err)
		}
		if h.invoker.count() != 2 || h.writer.count() != 2 {
			t.Fatalf("invoker=%d writer=%d, want 2/2", h.invoker.count(), h.writer.count())
		}
		snap := h.worker.Metrics()
		if got := snap.PerTenant[tenantKey(testTenant)].SpendMicros; got != 2 {
			t.Fatalf("settled spend = %d, want 2", got)
		}
	})

	t.Run("missing usage conservatively consumes reservation", func(t *testing.T) {
		h := newBudgetHarness(t, worst+1)
		h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
			return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: false, CostMicros: 0}, nil
		}
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCostUnknown) {
			t.Fatalf("unknown usage Process = %v, want ErrCostUnknown", err)
		}
		if h.invoker.count() != 1 || h.writer.count() != 0 {
			t.Fatalf("unknown usage invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
		}
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("next Process after unknown usage = %v, want ErrBudgetExceeded", err)
		}
		if h.invoker.count() != 1 {
			t.Fatalf("next call sent after unknown usage: invoker=%d, want 1", h.invoker.count())
		}
		snap := h.worker.Metrics()
		if got := snap.PerTenant[tenantKey(testTenant)].SpendMicros; got != worst {
			t.Fatalf("conservative unknown-cost spend = %d, want %d", got, worst)
		}
	})

	t.Run("invalid negative cost conservatively consumes reservation", func(t *testing.T) {
		h := newBudgetHarness(t, worst+1)
		h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
			return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: -1}, nil
		}
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCostLimit) {
			t.Fatalf("negative cost Process = %v, want ErrCostLimit", err)
		}
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("next Process after invalid cost = %v, want ErrBudgetExceeded", err)
		}
		if h.invoker.count() != 1 || h.writer.count() != 0 {
			t.Fatalf("invalid cost invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
		}
	})

	t.Run("timeout conservatively consumes reservation", func(t *testing.T) {
		h := newBudgetHarness(t, worst+1)
		h.invoker.invoke = func(ctx context.Context, _ Invocation) (Result, error) {
			if h.invoker.count() == 1 {
				<-ctx.Done()
				return Result{}, ctx.Err()
			}
			return okResult, nil
		}
		first := h.job()
		first.Deadline = h.now.Add(25 * time.Millisecond)
		if err := h.worker.Process(context.Background(), first); !errors.Is(err, ErrDeadline) {
			t.Fatalf("timeout Process = %v, want ErrDeadline", err)
		}
		if h.invoker.count() != 1 || h.writer.count() != 0 {
			t.Fatalf("timeout invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
		}
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrBudgetExceeded) {
			t.Fatalf("next Process after timeout = %v, want ErrBudgetExceeded", err)
		}
		if h.invoker.count() != 1 {
			t.Fatalf("next call sent after timeout: invoker=%d, want 1", h.invoker.count())
		}
	})

	t.Run("pre-send failure releases reservation", func(t *testing.T) {
		h := newBudgetHarness(t, worst+1)
		locker := &fakeCallLocker{err: ErrCallAlreadyClaimed}
		h.worker.locker = locker
		if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCallAlreadyClaimed) {
			t.Fatalf("pre-send denied Process = %v, want ErrCallAlreadyClaimed", err)
		}
		if h.invoker.count() != 0 {
			t.Fatalf("pre-send denied invoker=%d, want 0", h.invoker.count())
		}
		locker.mu.Lock()
		locker.err = nil
		locker.mu.Unlock()
		h.invoker.invoke = func(context.Context, Invocation) (Result, error) { return okResult, nil }
		if err := h.worker.Process(context.Background(), h.job()); err != nil {
			t.Fatalf("Process after pre-send failure: %v", err)
		}
		if h.invoker.count() != 1 || h.writer.count() != 1 {
			t.Fatalf("after release invoker=%d writer=%d, want 1/1", h.invoker.count(), h.writer.count())
		}
	})
}
