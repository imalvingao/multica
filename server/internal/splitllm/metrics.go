package splitllm

import (
	"math"
	"sort"
	"strings"
	"time"
)

// maxMetricSamples bounds the rolling latency sample window so monitoring
// memory stays constant.
const maxMetricSamples = 1024

type costEntry struct {
	at     time.Time
	micros int64
}

type tenantMetricCounters struct {
	Dispatched   int64 `json:"dispatched"`
	Succeeded    int64 `json:"succeeded"`
	Failed       int64 `json:"failed"`
	CostMicros   int64 `json:"cost_micros"`
	RateLimited  int64 `json:"rate_limited"`
	BudgetDenied int64 `json:"budget_denied"`
}

type workerMetrics struct {
	dispatched          int64
	succeeded           int64
	failed              int64
	providerRateLimited int64
	providerServerError int64
	structuralFailures  int64
	budgetRejections    int64
	costLimitRejections int64
	costMicros          int64
	queueWaitMS         []int64
	callDurationMS      []int64
	tenants             map[string]*tenantMetricCounters
}

// TenantMetrics is one tenant's isolated monitoring view.
type TenantMetrics struct {
	Active         int   `json:"active"`
	RequestsMinute int   `json:"requests_last_minute"`
	SpendMicros    int64 `json:"spend_micros"`
	Dispatched     int64 `json:"dispatched"`
	Succeeded      int64 `json:"succeeded"`
	Failed         int64 `json:"failed"`
	CostMicros     int64 `json:"cost_micros"`
	RateLimited    int64 `json:"rate_limited"`
	BudgetDenied   int64 `json:"budget_denied"`
}

// MetricsSnapshot is a point-in-time monitoring snapshot of the worker. It
// exposes only counters and latencies: no tenant identifiers beyond opaque
// tenant keys already known to the caller, no prompt or provider body content.
type MetricsSnapshot struct {
	Active              int                      `json:"active"`
	Dispatched          int64                    `json:"dispatched"`
	Succeeded           int64                    `json:"succeeded"`
	Failed              int64                    `json:"failed"`
	ProviderRateLimited int64                    `json:"provider_rate_limited"`
	ProviderServerError int64                    `json:"provider_server_error"`
	StructuralFailures  int64                    `json:"structural_failures"`
	BudgetRejections    int64                    `json:"budget_rejections"`
	CostLimitRejections int64                    `json:"cost_limit_rejections"`
	CostMicros          int64                    `json:"cost_micros"`
	QueueWaitP95MS      int64                    `json:"queue_wait_p95_ms"`
	CallDurationP95MS   int64                    `json:"call_duration_p95_ms"`
	QueueWaitSamples    int                      `json:"queue_wait_samples"`
	PerTenant           map[string]TenantMetrics `json:"per_tenant"`
}

func tenantKey(tenantID string) string {
	return strings.ToLower(strings.TrimSpace(tenantID))
}

func (w *Worker) metricTenantLocked(tenant string) *tenantMetricCounters {
	if w.metrics.tenants == nil {
		w.metrics.tenants = map[string]*tenantMetricCounters{}
	}
	counters := w.metrics.tenants[tenant]
	if counters == nil {
		counters = &tenantMetricCounters{}
		w.metrics.tenants[tenant] = counters
	}
	return counters
}

func appendSample(samples []int64, value int64) []int64 {
	if value < 0 {
		value = 0
	}
	samples = append(samples, value)
	if len(samples) > maxMetricSamples {
		samples = append([]int64(nil), samples[len(samples)-maxMetricSamples:]...)
	}
	return samples
}

func percentile95(samples []int64) int64 {
	if len(samples) == 0 {
		return 0
	}
	copied := append([]int64(nil), samples...)
	sort.Slice(copied, func(i, j int) bool { return copied[i] < copied[j] })
	idx := (len(copied)*95 + 99) / 100
	if idx < 1 {
		idx = 1
	}
	if idx > len(copied) {
		idx = len(copied)
	}
	return copied[idx-1]
}

func (w *Worker) recordQueueWait(job Job, now time.Time) {
	if job.QueuedAt.IsZero() {
		return
	}
	waitMS := now.Sub(job.QueuedAt).Milliseconds()
	if waitMS < 0 {
		waitMS = 0
	}
	w.mu.Lock()
	w.metrics.queueWaitMS = appendSample(w.metrics.queueWaitMS, waitMS)
	w.mu.Unlock()
}

func (w *Worker) recordDispatched(tenant string) {
	w.mu.Lock()
	w.metrics.dispatched++
	w.metricTenantLocked(tenant).Dispatched++
	w.mu.Unlock()
}

func (w *Worker) recordProviderResult(tenant string, result Result, durationMS int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	counters := w.metricTenantLocked(tenant)
	if durationMS >= 0 {
		w.metrics.callDurationMS = appendSample(w.metrics.callDurationMS, durationMS)
	}
	if result.ProviderStatus == 429 || result.ErrorCode == ErrorCodeProviderCapacity {
		w.metrics.providerRateLimited++
		counters.RateLimited++
	}
	if result.ErrorCode == ErrorCodeProviderServer {
		w.metrics.providerServerError++
	}
	if result.ErrorCode == ErrorCodeInvalidOutput {
		w.metrics.structuralFailures++
	}
	if result.UsageKnown && result.CostMicros > 0 {
		w.metrics.costMicros += result.CostMicros
		counters.CostMicros += result.CostMicros
	}
}

func (w *Worker) recordSucceeded(tenant string) {
	w.mu.Lock()
	w.metrics.succeeded++
	w.metricTenantLocked(tenant).Succeeded++
	w.mu.Unlock()
}

func (w *Worker) recordFailed(tenant string) {
	w.mu.Lock()
	w.metrics.failed++
	w.metricTenantLocked(tenant).Failed++
	w.mu.Unlock()
}

func (w *Worker) recordBudgetRejection(tenant string) {
	w.mu.Lock()
	w.metrics.budgetRejections++
	w.metricTenantLocked(tenant).BudgetDenied++
	w.mu.Unlock()
}

func (w *Worker) recordRateLimited(tenant string) {
	w.mu.Lock()
	w.metricTenantLocked(tenant).RateLimited++
	w.mu.Unlock()
}

func (w *Worker) recordCostLimitRejection() {
	w.mu.Lock()
	w.metrics.costLimitRejections++
	w.mu.Unlock()
}

// addTenantSpendLocked adds settled actual cost or a conservative unknown-cost
// reservation charge to the tenant's rolling spend ledger. The caller must
// hold w.mu.
func (w *Worker) addTenantSpendLocked(tenant string, micros int64, now time.Time, window time.Duration) {
	if micros <= 0 {
		return
	}
	w.pruneTenantSpendLocked(tenant, now, window)
	w.tenantSpend[tenant] = append(w.tenantSpend[tenant], costEntry{at: now, micros: micros})
}

func (w *Worker) pruneTenantSpendLocked(tenant string, now time.Time, window time.Duration) {
	entries := w.tenantSpend[tenant]
	if len(entries) == 0 {
		return
	}
	cutoff := now.Add(-window)
	kept := entries[:0]
	for _, entry := range entries {
		if entry.at.After(cutoff) {
			kept = append(kept, entry)
		}
	}
	if len(kept) == 0 {
		delete(w.tenantSpend, tenant)
		return
	}
	w.tenantSpend[tenant] = kept
}

func (w *Worker) tenantSpendWithinWindowLocked(tenant string, now time.Time, window time.Duration) int64 {
	w.pruneTenantSpendLocked(tenant, now, window)
	var total int64
	for _, entry := range w.tenantSpend[tenant] {
		if entry.micros > 0 && total > math.MaxInt64-entry.micros {
			return math.MaxInt64
		}
		total += entry.micros
	}
	return total
}

// Metrics returns a monitoring snapshot of queueing latency, call latency,
// provider rate limiting and server errors, structural failures and cost.
func (w *Worker) Metrics() MetricsSnapshot {
	if w == nil {
		return MetricsSnapshot{PerTenant: map[string]TenantMetrics{}}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	snapshot := MetricsSnapshot{
		Active:              len(w.active),
		Dispatched:          w.metrics.dispatched,
		Succeeded:           w.metrics.succeeded,
		Failed:              w.metrics.failed,
		ProviderRateLimited: w.metrics.providerRateLimited,
		ProviderServerError: w.metrics.providerServerError,
		StructuralFailures:  w.metrics.structuralFailures,
		BudgetRejections:    w.metrics.budgetRejections,
		CostLimitRejections: w.metrics.costLimitRejections,
		CostMicros:          w.metrics.costMicros,
		QueueWaitP95MS:      percentile95(w.metrics.queueWaitMS),
		CallDurationP95MS:   percentile95(w.metrics.callDurationMS),
		QueueWaitSamples:    len(w.metrics.queueWaitMS),
		PerTenant:           map[string]TenantMetrics{},
	}
	now := w.now()
	window := w.costWindow
	if window <= 0 {
		window = time.Minute
	}
	for tenant, counters := range w.metrics.tenants {
		snapshot.PerTenant[tenant] = TenantMetrics{
			Active:         w.activeByTenant[tenant],
			RequestsMinute: len(w.sendTimesByTenant[tenant]),
			SpendMicros:    w.tenantSpendWithinWindowLocked(tenant, now, window),
			Dispatched:     counters.Dispatched,
			Succeeded:      counters.Succeeded,
			Failed:         counters.Failed,
			CostMicros:     counters.CostMicros,
			RateLimited:    counters.RateLimited,
			BudgetDenied:   counters.BudgetDenied,
		}
	}
	return snapshot
}
