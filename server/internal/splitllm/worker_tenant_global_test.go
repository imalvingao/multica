package splitllm

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func tenantLimitConfig(t *testing.T, tenantID, workspaceID string, limits Limits) Config {
	t.Helper()
	cfg := tenantConfigFor(t, tenantID, workspaceID, 3, "https://tenant.example.com/v1", "model-a", "file:/secrets/global/"+tenantID)
	cfg.Limits = limits
	if err := cfg.Validate(); err != nil {
		t.Fatalf("tenant limit config invalid: %v", err)
	}
	return cfg
}

func newTestTenantWorker(t *testing.T, gate TenantGate, secrets SecretResolver, invoker Invoker, writer Writer, clock func() time.Time) *Worker {
	t.Helper()
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	worker.now = clock
	return worker
}

func successfulTenantResult(inv Invocation) Result {
	return Result{
		ProviderStatus: 200,
		Output:         []byte(`{"tenant":"` + inv.Job.TenantID + `"}`),
		UsageKnown:     true,
		CostMicros:     0,
	}
}

func TestWorkerTenantModeEnforcesGlobalConcurrencyAcrossTenants(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	limits := Limits{
		MaxConcurrency:                1,
		MaxRequestsPerMinute:          10,
		MaxCostPerCallMicros:          5000,
		MaxConcurrencyPerTenant:       1,
		MaxRequestsPerMinutePerTenant: 10,
		MaxCostPerTenantMicros:        100_000,
		CostWindowMinutes:             1,
	}
	cfgA := tenantLimitConfig(t, tenantA, wsA, limits)
	cfgB := tenantLimitConfig(t, tenantB, wsB, limits)
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		cfgA.SecretRef: "secret-a",
		cfgB.SecretRef: "secret-b",
	}}
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Job.TenantID == tenantA {
			once.Do(func() { close(started) })
			<-release
		}
		return successfulTenantResult(inv), nil
	}}
	writer := &fakeWriter{}
	worker := newTestTenantWorker(t, gate, secrets, invoker, writer, func() time.Time { return now })

	doneA := make(chan error, 1)
	go func() { doneA <- worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("tenant A call did not start")
	}

	errB := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now))
	if !errors.Is(errB, ErrCapacity) {
		t.Fatalf("tenant B while deployment concurrency is full: err=%v, want ErrCapacity", errB)
	}
	if got := invoker.count(); got != 1 {
		t.Fatalf("outbound calls while deployment concurrency is full = %d, want 1", got)
	}
	if got := writer.count(); got != 0 {
		t.Fatalf("write-backs while deployment concurrency is full = %d, want 0", got)
	}

	close(release)
	if err := <-doneA; err != nil {
		t.Fatalf("tenant A process: %v", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); err != nil {
		t.Fatalf("tenant B after tenant A finished: %v", err)
	}
	if got := invoker.count(); got != 2 {
		t.Fatalf("outbound calls after tenant A finished = %d, want 2", got)
	}
}

func TestWorkerTenantModeEnforcesGlobalRateAcrossTenants(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	limits := Limits{
		MaxConcurrency:                2,
		MaxRequestsPerMinute:          1,
		MaxCostPerCallMicros:          5000,
		MaxConcurrencyPerTenant:       1,
		MaxRequestsPerMinutePerTenant: 1,
		MaxCostPerTenantMicros:        100_000,
		CostWindowMinutes:             1,
	}
	cfgA := tenantLimitConfig(t, tenantA, wsA, limits)
	cfgB := tenantLimitConfig(t, tenantB, wsB, limits)
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		cfgA.SecretRef: "secret-a",
		cfgB.SecretRef: "secret-b",
	}}
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		return successfulTenantResult(inv), nil
	}}
	writer := &fakeWriter{}
	var clockMu sync.Mutex
	current := now
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return current
	}
	setClock := func(next time.Time) {
		clockMu.Lock()
		current = next
		clockMu.Unlock()
	}
	worker := newTestTenantWorker(t, gate, secrets, invoker, writer, clock)

	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); err != nil {
		t.Fatalf("tenant A process: %v", err)
	}
	if got := invoker.count(); got != 1 {
		t.Fatalf("outbound calls after tenant A = %d, want 1", got)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); !errors.Is(err, ErrRateLimit) {
		t.Fatalf("tenant B in same minute with deployment RPM full: err=%v, want ErrRateLimit", err)
	}
	if got := invoker.count(); got != 1 {
		t.Fatalf("outbound calls after global rate rejection = %d, want 1", got)
	}

	next := now.Add(61 * time.Second)
	setClock(next)
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, next)); err != nil {
		t.Fatalf("tenant B after deployment rate window: %v", err)
	}
	if got := invoker.count(); got != 2 {
		t.Fatalf("outbound calls after rate window expired = %d, want 2", got)
	}
}

func TestWorkerTenantModeGlobalSpareConcurrencyAllowsAnotherTenant(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	limits := Limits{
		MaxConcurrency:                2,
		MaxRequestsPerMinute:          10,
		MaxCostPerCallMicros:          5000,
		MaxConcurrencyPerTenant:       1,
		MaxRequestsPerMinutePerTenant: 10,
		MaxCostPerTenantMicros:        100_000,
		CostWindowMinutes:             1,
	}
	cfgA := tenantLimitConfig(t, tenantA, wsA, limits)
	cfgB := tenantLimitConfig(t, tenantB, wsB, limits)
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		cfgA.SecretRef: "secret-a",
		cfgB.SecretRef: "secret-b",
	}}
	started := make(chan string, 2)
	release := make(chan struct{})
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		started <- inv.Job.TenantID
		<-release
		return successfulTenantResult(inv), nil
	}}
	writer := &fakeWriter{}
	worker := newTestTenantWorker(t, gate, secrets, invoker, writer, func() time.Time { return now })

	doneA := make(chan error, 1)
	go func() { doneA <- worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)) }()
	select {
	case got := <-started:
		if got != tenantA {
			t.Fatalf("first started tenant = %s, want A", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tenant A call did not start")
	}
	// Tenant A is at its per-tenant concurrency ceiling while the deployment
	// ceiling still has one slot for tenant B; a third A call remains refused.
	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrCapacity) {
		t.Fatalf("second tenant A call at tenant ceiling: err=%v, want ErrCapacity", err)
	}
	doneB := make(chan error, 1)
	go func() { doneB <- worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)) }()
	select {
	case got := <-started:
		if got != tenantB {
			t.Fatalf("second started tenant = %s, want B", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tenant B was not allowed while deployment concurrency had spare capacity")
	}
	close(release)
	if err := <-doneA; err != nil {
		t.Fatalf("tenant A process: %v", err)
	}
	if err := <-doneB; err != nil {
		t.Fatalf("tenant B process: %v", err)
	}
	if got := invoker.count(); got != 2 {
		t.Fatalf("outbound calls = %d, want 2", got)
	}
}

func TestWorkerTenantModeGlobalSpareRateAllowsAnotherTenant(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	limits := Limits{
		MaxConcurrency:                2,
		MaxRequestsPerMinute:          2,
		MaxCostPerCallMicros:          5000,
		MaxConcurrencyPerTenant:       1,
		MaxRequestsPerMinutePerTenant: 1,
		MaxCostPerTenantMicros:        100_000,
		CostWindowMinutes:             1,
	}
	cfgA := tenantLimitConfig(t, tenantA, wsA, limits)
	cfgB := tenantLimitConfig(t, tenantB, wsB, limits)
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		cfgA.SecretRef: "secret-a",
		cfgB.SecretRef: "secret-b",
	}}
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		return successfulTenantResult(inv), nil
	}}
	writer := &fakeWriter{}
	worker := newTestTenantWorker(t, gate, secrets, invoker, writer, func() time.Time { return now })

	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); err != nil {
		t.Fatalf("tenant A process: %v", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrRateLimit) {
		t.Fatalf("second tenant A call at tenant rate ceiling: err=%v, want ErrRateLimit", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); err != nil {
		t.Fatalf("tenant B with deployment rate spare: %v", err)
	}
	if got := invoker.count(); got != 2 {
		t.Fatalf("outbound calls = %d, want 2", got)
	}
}
