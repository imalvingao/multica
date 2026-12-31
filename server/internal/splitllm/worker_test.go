package splitllm

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type fakeInvoker struct {
	mu       sync.Mutex
	calls    []Invocation
	invoke   func(context.Context, Invocation) (Result, error)
	canceled chan struct{}
}

func (f *fakeInvoker) Invoke(ctx context.Context, inv Invocation) (Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, inv)
	fn := f.invoke
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, inv)
	}
	return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 1}, nil
}

func (f *fakeInvoker) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeInvoker) last() Invocation {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		return Invocation{}
	}
	return f.calls[len(f.calls)-1]
}

type fakeWriter struct {
	mu      sync.Mutex
	writes  []Job
	results []Result
	err     error
}

func (f *fakeWriter) WriteBack(_ context.Context, job Job, result Result) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	f.writes = append(f.writes, job)
	f.results = append(f.results, result)
	return nil
}

func (f *fakeWriter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.writes)
}

type fakeSource struct {
	mu   sync.Mutex
	jobs []Job
}

func (f *fakeSource) Claim(context.Context) (*Job, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.jobs) == 0 {
		return nil, nil
	}
	job := f.jobs[0]
	f.jobs = f.jobs[1:]
	return &job, nil
}

type fakeSecrets struct {
	mu    sync.Mutex
	value string
	err   error
	refs  []string
}

func (f *fakeSecrets) ResolveSecret(_ context.Context, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refs = append(f.refs, ref)
	if f.err != nil {
		return "", f.err
	}
	return f.value, nil
}

type workerHarness struct {
	t        *testing.T
	cfg      Config
	local    func() (Config, error)
	state    *MemoryStateStore
	recorder *MemoryChangeRecorder
	secrets  *fakeSecrets
	invoker  *fakeInvoker
	writer   *fakeWriter
	source   *fakeSource
	sendOK   bool
	writeOK  bool
	sendHits int
	writeHit int
	now      time.Time
	worker   *Worker
}

func newWorkerHarness(t *testing.T, mutate ...func(*Config)) *workerHarness {
	t.Helper()
	cfg := validConfig()
	for _, fn := range mutate {
		fn(&cfg)
	}
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("harness config invalid: %v", err)
	}
	h := &workerHarness{
		t:       t,
		cfg:     cfg,
		state:   NewMemoryStateStore(SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4}, nil),
		secrets: &fakeSecrets{value: "super-secret-key"},
		invoker: &fakeInvoker{},
		writer:  &fakeWriter{},
		source:  &fakeSource{},
		sendOK:  true,
		writeOK: true,
		now:     time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC),
	}
	h.local = func() (Config, error) { return h.cfg, nil }
	h.worker = NewWorker(WorkerOptions{
		LocalConfig:  func() (Config, error) { return h.local() },
		State:        h.state,
		Secrets:      h.secrets,
		Invoker:      h.invoker,
		Writer:       h.writer,
		Source:       h.source,
		Now:          func() time.Time { return h.now },
		PollInterval: 5 * time.Millisecond,
		Guard: Guard{
			AuthorizeSend: func(context.Context, Job) error {
				h.sendHits++
				if !h.sendOK {
					return errors.New("send denied")
				}
				return nil
			},
			AuthorizeWriteBack: func(context.Context, Job) error {
				h.writeHit++
				if !h.writeOK {
					return errors.New("writeback denied")
				}
				return nil
			},
		},
	})
	return h
}

func (h *workerHarness) job() Job {
	return Job{
		ID:             uuid.NewString(),
		TenantID:       testTenant,
		WorkspaceID:    testWorkspace,
		BatchID:        uuid.NewString(),
		AttemptID:      uuid.NewString(),
		CallID:         uuid.NewString(),
		SourceKind:     "requirement",
		SourceID:       uuid.NewString(),
		SourceRev:      2,
		BaselineID:     uuid.NewString(),
		SnapshotHash:   "sha256:snapshot",
		Step:           "epic",
		Attempt:        1,
		Executor:       "external",
		ProfileID:      "p1",
		AgentID:        uuid.NewString(),
		Generation:     h.cfg.Generation,
		PolicyRev:      4,
		Model:          "model-a",
		TemplateDigest: TemplateBodyDigest("epic prompt v2"),
		ActorID:        uuid.NewString(),
		Deadline:       h.now.Add(time.Minute),
	}
}

func TestWorkerSuccessfulSendRechecksSecretAndWriteback(t *testing.T) {
	h := newWorkerHarness(t)
	job := h.job()
	if err := h.worker.Process(context.Background(), job); err != nil {
		t.Fatalf("Process: %v", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("invoker=%d writer=%d, want 1/1", h.invoker.count(), h.writer.count())
	}
	inv := h.invoker.last()
	if inv.Secret != "super-secret-key" || inv.BaseURL != "https://api.example.com/v1" ||
		inv.Model != "model-a" || inv.TemplateBody != "epic prompt v2" ||
		inv.TemplateDigest != TemplateBodyDigest("epic prompt v2") ||
		inv.MaxInputBytes != 4096 || inv.MaxOutputTokens != 1024 || inv.MaxCostPerCallMicros != 5000 {
		t.Fatalf("invocation = %+v", inv)
	}
	if len(h.secrets.refs) != 1 || h.secrets.refs[0] != "env:SPLIT_LLM_API_KEY" {
		t.Fatalf("secret refs = %+v", h.secrets.refs)
	}
	if h.sendHits != 1 || h.writeHit != 1 {
		t.Fatalf("guard hits send=%d writeback=%d", h.sendHits, h.writeHit)
	}
	if h.worker.ActiveCalls() != 0 {
		t.Fatalf("active calls after completion = %d", h.worker.ActiveCalls())
	}
	// The write-back carries only the non-secret job facts and result.
	written := h.writer.writes[0]
	if written.CallID != job.CallID || strings.Contains(strings.Join([]string{written.Model, written.TemplateDigest, written.SourceKind}, " "), "super-secret-key") {
		t.Fatalf("written job = %+v", written)
	}
	if string(h.writer.results[0].Output) != `{"items":[]}` {
		t.Fatalf("written result = %+v", h.writer.results[0])
	}
}

func TestWorkerRefusalMatrixZeroEgress(t *testing.T) {
	ctx := context.Background()
	t.Run("shared state disabled", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.state = NewMemoryStateStore(SharedState{Enabled: false, Generation: 3, Digest: h.cfg.Digest(), Rev: 4}, nil)
		h.worker.state = h.state
		if err := h.worker.RefreshState(ctx); !errors.Is(err, ErrRevoked) {
			t.Fatalf("RefreshState = %v, want ErrRevoked", err)
		}
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if h.invoker.count() != 0 || h.writer.count() != 0 {
			t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
		}
	})
	t.Run("local config disabled", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.cfg.Enabled = false
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if h.invoker.count() != 0 || h.writer.count() != 0 {
			t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
		}
	})
	t.Run("missing production egress permit", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.cfg.ProductionEgressPermit = false
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if h.invoker.count() != 0 || h.writer.count() != 0 {
			t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
		}
	})
	t.Run("missing limits invalid config", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.cfg.Limits.MaxConcurrency = 0
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if h.invoker.count() != 0 {
			t.Fatalf("invoker calls = %d", h.invoker.count())
		}
	})
	t.Run("local digest mismatch", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.state = NewMemoryStateStore(SharedState{Enabled: true, Generation: 3, Digest: "sha256:other-instance-digest", Rev: 4}, nil)
		h.worker.state = h.state
		if err := h.worker.RefreshState(ctx); !errors.Is(err, ErrRevoked) {
			t.Fatalf("RefreshState = %v, want ErrRevoked", err)
		}
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
		if h.invoker.count() != 0 {
			t.Fatalf("invoker calls = %d", h.invoker.count())
		}
	})
	t.Run("stale job generation and policy revision", func(t *testing.T) {
		for name, mutate := range map[string]func(*Job){
			"generation":   func(j *Job) { j.Generation = 2 },
			"policy rev":   func(j *Job) { j.PolicyRev = 3 },
			"profile id":   func(j *Job) { j.ProfileID = "p2" },
			"model":        func(j *Job) { j.Model = "model-x" },
			"digest":       func(j *Job) { j.TemplateDigest = TemplateBodyDigest("other") },
			"step support": func(j *Job) { j.Step = "issue" },
			"tenant":       func(j *Job) { j.TenantID = "99999999-9999-4999-8999-999999999999" },
			"workspace":    func(j *Job) { j.WorkspaceID = "99999999-9999-4999-8999-999999999999" },
			"deadline":     func(j *Job) { j.Deadline = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC) },
		} {
			t.Run(name, func(t *testing.T) {
				h := newWorkerHarness(t)
				job := h.job()
				mutate(&job)
				if err := h.worker.Process(ctx, job); err == nil {
					t.Fatalf("Process succeeded for %s refusal", name)
				}
				if h.invoker.count() != 0 || h.writer.count() != 0 {
					t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
				}
			})
		}
	})
	t.Run("missing secret", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.secrets.err = errors.New("secret is unavailable")
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrSecretUnavailable) {
			t.Fatalf("Process = %v, want ErrSecretUnavailable", err)
		}
		if h.invoker.count() != 0 || h.writer.count() != 0 {
			t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
		}
	})
	t.Run("send guard denied", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.sendOK = false
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrSendDenied) {
			t.Fatalf("Process = %v, want ErrSendDenied", err)
		}
		if h.invoker.count() != 0 || h.writer.count() != 0 {
			t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
		}
	})
	t.Run("writeback guard denied drops result", func(t *testing.T) {
		h := newWorkerHarness(t)
		h.writeOK = false
		if err := h.worker.Process(ctx, h.job()); !errors.Is(err, ErrWriteBackDenied) {
			t.Fatalf("Process = %v, want ErrWriteBackDenied", err)
		}
		if h.invoker.count() != 1 || h.writer.count() != 0 {
			t.Fatalf("invoker=%d writer=%d, want 1/0", h.invoker.count(), h.writer.count())
		}
	})
}

func TestWorkerCostLimitRejectsResult(t *testing.T) {
	h := newWorkerHarness(t)
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		return Result{ProviderStatus: 200, Output: []byte(`{}`), UsageKnown: true, CostMicros: 5001}, nil
	}
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCostLimit) {
		t.Fatalf("Process = %v, want ErrCostLimit", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 0 {
		t.Fatalf("cost over cap invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	neg := newWorkerHarness(t)
	neg.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		return Result{ProviderStatus: 200, Output: []byte(`{}`), UsageKnown: true, CostMicros: -1}, nil
	}
	if err := neg.worker.Process(context.Background(), neg.job()); !errors.Is(err, ErrCostLimit) {
		t.Fatalf("negative cost Process = %v, want ErrCostLimit", err)
	}
	if neg.writer.count() != 0 {
		t.Fatalf("negative cost writeback = %d", neg.writer.count())
	}
}

func TestWorkerProfileCostCapPassedToInvoker(t *testing.T) {
	// Profile-specific cost cap is passed to the invoker; p2 has 1000 micros.
	h2 := newWorkerHarness(t, func(c *Config) {
		c.Profiles[1].Steps = []string{"epic", "story"}
	})
	job := h2.job()
	job.ProfileID = "p2"
	job.Model = "model-b"
	job.TemplateDigest = TemplateBodyDigest("story prompt v1")
	if err := h2.worker.Process(context.Background(), job); err != nil {
		t.Fatalf("profile cost cap process: %v", err)
	}
	if h2.invoker.last().MaxCostPerCallMicros != 1000 {
		t.Fatalf("profile cost cap = %d, want 1000", h2.invoker.last().MaxCostPerCallMicros)
	}
}

func TestWorkerQueuedRevocationNoSend(t *testing.T) {
	h := newWorkerHarness(t)
	h.state = NewMemoryStateStore(SharedState{Enabled: false, Generation: 3, Digest: h.cfg.Digest(), Rev: 4}, nil)
	h.worker.state = h.state
	h.source.jobs = append(h.source.jobs, h.job())
	dispatched, err := h.worker.DispatchOnce(context.Background())
	if dispatched || !errors.Is(err, ErrRevoked) {
		t.Fatalf("DispatchOnce = %v, %v; want false ErrRevoked", dispatched, err)
	}
	if len(h.source.jobs) != 1 {
		t.Fatalf("source job must not be claimed while revoked")
	}
	if h.invoker.count() != 0 || h.writer.count() != 0 {
		t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerQueuedJobGuardDeniedNoSend(t *testing.T) {
	h := newWorkerHarness(t)
	h.sendOK = false
	h.source.jobs = append(h.source.jobs, h.job())
	dispatched, err := h.worker.DispatchOnce(context.Background())
	if !dispatched || !errors.Is(err, ErrSendDenied) {
		t.Fatalf("DispatchOnce = %v, %v; want true ErrSendDenied", dispatched, err)
	}
	if h.invoker.count() != 0 || h.writer.count() != 0 {
		t.Fatalf("egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerInFlightRevocationBroadcastCancelsNoWriteback(t *testing.T) {
	h := newWorkerHarness(t)
	started := make(chan struct{})
	canceled := make(chan struct{})
	h.invoker.invoke = func(ctx context.Context, _ Invocation) (Result, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return Result{}, ctx.Err()
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("invoker did not start")
	}
	h.worker.BroadcastRevocation()
	select {
	case err := <-done:
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("Process = %v, want ErrRevoked", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Process did not return after revocation")
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight invoker context was not cancelled")
	}
	if h.writer.count() != 0 {
		t.Fatalf("writeback after revocation = %d", h.writer.count())
	}
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrRevoked) {
		t.Fatalf("post-revocation Process = %v, want ErrRevoked", err)
	}
	if h.invoker.count() != 1 {
		t.Fatalf("invoker calls after revocation = %d, want 1", h.invoker.count())
	}
}

func TestWorkerGenerationSwitchInFlightResultNotAdopted(t *testing.T) {
	h := newWorkerHarness(t)
	started := make(chan struct{})
	release := make(chan struct{})
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		close(started)
		<-release
		return Result{ProviderStatus: 200, Output: []byte(`{"stale":true}`), UsageKnown: true, CostMicros: 1}, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("invoker did not start")
	}
	// Another operator rotates to generation 4 while the call is in flight.
	cfg4 := validConfig()
	cfg4.Generation = 4
	cfg4.Normalize()
	h.state.mu.Lock()
	h.state.state = SharedState{Enabled: true, Generation: 4, Digest: cfg4.Digest(), Rev: 5}
	h.state.mu.Unlock()
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, ErrRevoked) && !errors.Is(err, ErrStale) {
			t.Fatalf("Process = %v, want ErrRevoked or ErrStale", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Process did not return after generation switch")
	}
	if h.writer.count() != 0 {
		t.Fatalf("stale generation writeback = %d", h.writer.count())
	}
	if h.invoker.count() != 1 {
		t.Fatalf("invoker calls = %d, want 1", h.invoker.count())
	}
}

func TestWorkerGenerationSwitchWithBroadcastDropsInFlight(t *testing.T) {
	h := newWorkerHarness(t)
	started := make(chan struct{})
	release := make(chan struct{})
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		close(started)
		<-release
		return Result{ProviderStatus: 200, Output: []byte(`{"stale":true}`), UsageKnown: true, CostMicros: 1}, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	<-started
	h.worker.BroadcastRevocation()
	close(release)
	if err := <-done; !errors.Is(err, ErrRevoked) {
		t.Fatalf("Process = %v, want ErrRevoked", err)
	}
	if h.writer.count() != 0 {
		t.Fatalf("writeback after generation switch = %d", h.writer.count())
	}
}

func TestWorkerConcurrencyAndRateLimits(t *testing.T) {
	h := newWorkerHarness(t, func(c *Config) {
		c.Limits.MaxConcurrency = 1
		c.Limits.MaxRequestsPerMinute = 2
		c.Limits.MaxConcurrencyPerTenant = 1
		c.Limits.MaxRequestsPerMinutePerTenant = 2
	})
	started := make(chan struct{})
	release := make(chan struct{})
	block := true
	var mu sync.Mutex
	h.invoker.invoke = func(context.Context, Invocation) (Result, error) {
		mu.Lock()
		isBlock := block
		mu.Unlock()
		if isBlock {
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
		}
		return Result{ProviderStatus: 200, Output: []byte(`{}`), UsageKnown: true, CostMicros: 1}, nil
	}
	done := make(chan error, 1)
	go func() { done <- h.worker.Process(context.Background(), h.job()) }()
	<-started
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrCapacity) {
		t.Fatalf("second concurrent Process = %v, want ErrCapacity", err)
	}
	if h.invoker.count() != 1 {
		t.Fatalf("invoker calls while at capacity = %d", h.invoker.count())
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("first Process: %v", err)
	}
	// Rate limit: two sends allowed in one minute; third is denied until the window moves.
	mu.Lock()
	block = false
	mu.Unlock()
	if err := h.worker.Process(context.Background(), h.job()); err != nil {
		t.Fatalf("second send: %v", err)
	}
	if err := h.worker.Process(context.Background(), h.job()); !errors.Is(err, ErrRateLimit) {
		t.Fatalf("third send = %v, want ErrRateLimit", err)
	}
	if h.invoker.count() != 2 {
		t.Fatalf("invoker calls at rate limit = %d, want 2", h.invoker.count())
	}
	h.now = h.now.Add(61 * time.Second)
	if err := h.worker.Process(context.Background(), h.job()); err != nil {
		t.Fatalf("send after rate window: %v", err)
	}
	if h.invoker.count() != 3 || h.writer.count() != 3 {
		t.Fatalf("after window invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerDeadlineCancelsInFlight(t *testing.T) {
	h := newWorkerHarness(t)
	started := make(chan struct{})
	canceled := make(chan struct{})
	h.invoker.invoke = func(ctx context.Context, _ Invocation) (Result, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return Result{}, ctx.Err()
	}
	job := h.job()
	job.Deadline = time.Now().Add(80 * time.Millisecond)
	// Use the real clock for the timer while keeping state/binding checks valid.
	h.worker.now = time.Now
	h.now = time.Now()
	err := h.worker.Process(context.Background(), job)
	if !errors.Is(err, ErrDeadline) {
		t.Fatalf("Process = %v, want ErrDeadline", err)
	}
	select {
	case <-started:
	default:
		t.Fatal("invoker did not start")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("deadline did not cancel invoker context")
	}
	if h.writer.count() != 0 {
		t.Fatalf("writeback after deadline = %d", h.writer.count())
	}
}

func TestWorkerDispatchOnceSuccess(t *testing.T) {
	h := newWorkerHarness(t)
	job := h.job()
	h.source.jobs = append(h.source.jobs, job)
	dispatched, err := h.worker.DispatchOnce(context.Background())
	if !dispatched || err != nil {
		t.Fatalf("DispatchOnce = %v, %v", dispatched, err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	if h.writer.writes[0].CallID != job.CallID {
		t.Fatalf("written call id = %q, want %q", h.writer.writes[0].CallID, job.CallID)
	}
}

func TestWorkerIncompleteHasZeroEgress(t *testing.T) {
	cfg := validConfig()
	cfg.Normalize()
	w := NewWorker(WorkerOptions{LocalConfig: func() (Config, error) { return cfg, nil }, State: NewMemoryStateStore(SharedState{Enabled: true, Generation: cfg.Generation, Digest: cfg.Digest(), Rev: 4}, nil)})
	if w.Complete() {
		t.Fatalf("worker with no source/invoker/writer must be incomplete")
	}
	if dispatched, err := w.DispatchOnce(context.Background()); dispatched || !errors.Is(err, ErrWorkerIncomplete) {
		t.Fatalf("DispatchOnce = %v, %v; want false ErrWorkerIncomplete", dispatched, err)
	}
	if err := w.Process(context.Background(), Job{}); !errors.Is(err, ErrWorkerIncomplete) {
		t.Fatalf("Process = %v, want ErrWorkerIncomplete", err)
	}
}

func TestWorkerPinnedSecretVersionRejectsSameReferenceRotation(t *testing.T) {
	h := newWorkerHarness(t, func(c *Config) {
		*c = c.BindSecretFingerprint(SecretFingerprint("super-secret-key"))
	})
	if err := h.worker.Process(context.Background(), h.job()); err != nil {
		t.Fatalf("initial Process: %v", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("initial egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	loaded, err := h.state.Load(context.Background())
	if err != nil {
		t.Fatalf("load state: %v", err)
	}
	for _, value := range []string{"super-secret-key", "rotated-secret-key"} {
		if strings.Contains(loaded.Digest, value) || strings.Contains(h.cfg.Digest(), value) || strings.Contains(h.cfg.SecretFingerprint(), value) {
			t.Fatalf("digest/state leaked raw secret %q", value)
		}
	}
	// Same secret_ref resolves a new credential value under the same generation.
	h.secrets.value = "rotated-secret-key"
	err = h.worker.Process(context.Background(), h.job())
	if !errors.Is(err, ErrStale) && !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("rotated secret Process = %v, want ErrStale or ErrSecretUnavailable", err)
	}
	if err != nil && strings.Contains(err.Error(), "rotated-secret-key") {
		t.Fatalf("rotation error leaked secret: %v", err)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("rotated secret caused egress invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
	if rerr := h.worker.RefreshState(context.Background()); !errors.Is(rerr, ErrStale) {
		t.Fatalf("RefreshState after same-generation rotation = %v, want ErrStale", rerr)
	}
	if h.invoker.count() != 1 || h.writer.count() != 1 {
		t.Fatalf("revoked worker sent after rotation invoker=%d writer=%d", h.invoker.count(), h.writer.count())
	}
}

func TestWorkerCrossInstanceSecretMismatchAndRotation(t *testing.T) {
	cfgA := validConfig().BindSecretFingerprint(SecretFingerprint("secret-value-a"))
	cfgB := validConfig().BindSecretFingerprint(SecretFingerprint("secret-value-b"))
	cfgA.Normalize()
	cfgB.Normalize()
	if cfgA.Digest() == cfgB.Digest() {
		t.Fatalf("different secret versions at the same generation must have different digests")
	}
	recorder := &MemoryChangeRecorder{}
	state := NewMemoryStateStore(SharedState{Enabled: true, Generation: 3, Digest: cfgA.Digest(), Rev: 4}, recorder)
	secrets := &fakeSecrets{value: "secret-value-b"}
	invoker := &fakeInvoker{}
	writer := &fakeWriter{}
	worker := NewWorker(WorkerOptions{
		LocalConfig: func() (Config, error) { return cfgB, nil },
		State:       state,
		Secrets:     secrets,
		Invoker:     invoker,
		Writer:      writer,
		Now:         func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
	})
	job := Job{
		ID: uuid.NewString(), TenantID: testTenant, WorkspaceID: testWorkspace,
		BatchID: uuid.NewString(), AttemptID: uuid.NewString(), CallID: uuid.NewString(),
		SourceKind: "requirement", SourceID: uuid.NewString(), SourceRev: 2,
		BaselineID: uuid.NewString(), SnapshotHash: "sha256:snapshot", Step: "epic",
		Attempt: 1, Executor: "external", ProfileID: "p1", AgentID: uuid.NewString(),
		Generation: 3, PolicyRev: 4, Model: "model-a",
		TemplateDigest: TemplateBodyDigest("epic prompt v2"), ActorID: uuid.NewString(),
		Deadline: time.Date(2026, 12, 31, 12, 1, 0, 0, time.UTC),
	}
	if err := worker.RefreshState(context.Background()); !errors.Is(err, ErrRevoked) {
		t.Fatalf("cross-instance secret mismatch RefreshState = %v, want ErrRevoked", err)
	}
	if err := worker.Process(context.Background(), job); !errors.Is(err, ErrRevoked) {
		t.Fatalf("cross-instance secret mismatch Process = %v, want ErrRevoked", err)
	}
	if invoker.count() != 0 || writer.count() != 0 {
		t.Fatalf("cross-instance secret mismatch egress invoker=%d writer=%d", invoker.count(), writer.count())
	}

	// Rotating the credential requires a generation bump and records the
	// operator and change summary. The digest remains non-secret.
	if _, err := state.Publish(context.Background(), PublishRequest{
		Operator: "ops-peer", ChangeSummary: "rotate secret without generation bump",
		Enabled: true, Generation: 3, Digest: cfgB.Digest(),
	}); !errors.Is(err, ErrGenerationNotMonotonic) {
		t.Fatalf("same-generation secret rotation publish = %v, want ErrGenerationNotMonotonic", err)
	}
	if len(recorder.Records()) != 0 {
		t.Fatalf("rejected rotation recorded changes: %+v", recorder.Records())
	}
	rotatedCfg := cfgB
	rotatedCfg.Generation = 4
	rotatedCfg.Normalize()
	rotated, err := state.Publish(context.Background(), PublishRequest{
		Operator: "ops-peer", ChangeSummary: "rotate credential generation 4",
		Enabled: true, Generation: 4, Digest: rotatedCfg.Digest(),
	})
	if err != nil {
		t.Fatalf("generation 4 publish: %v", err)
	}
	if rotated.Generation != 4 || rotated.Rev != 5 {
		t.Fatalf("rotated shared state = %+v", rotated)
	}
	records := recorder.Records()
	if len(records) != 1 || records[0].Operator != "ops-peer" || !strings.Contains(records[0].ChangeSummary, "rotate credential") {
		t.Fatalf("rotation change record = %+v", records)
	}
	for _, value := range []string{"secret-value-a", "secret-value-b"} {
		if strings.Contains(records[0].After.Digest, value) || strings.Contains(records[0].ChangeSummary, value) {
			t.Fatalf("rotation record leaked secret %q: %+v", value, records[0])
		}
	}
	worker.localConfig = func() (Config, error) { return rotatedCfg, nil }
	if err := worker.RefreshState(context.Background()); err != nil {
		t.Fatalf("RefreshState after generation rotation: %v", err)
	}
	job.Generation = 4
	job.PolicyRev = rotated.Rev
	if err := worker.Process(context.Background(), job); err != nil {
		t.Fatalf("Process after generation rotation: %v", err)
	}
	if invoker.count() != 1 || writer.count() != 1 {
		t.Fatalf("rotated worker egress invoker=%d writer=%d, want 1/1", invoker.count(), writer.count())
	}
	if invoker.last().Secret != "secret-value-b" {
		t.Fatalf("rotated invocation used the wrong credential version")
	}
}

func TestWorkerRunCancelsInFlightWhenPeerDisablesOrSwitchesGeneration(t *testing.T) {
	for _, mode := range []string{"disable", "generation-switch"} {
		t.Run(mode, func(t *testing.T) {
			cfg := validConfig().BindSecretFingerprint(SecretFingerprint("super-secret-key"))
			cfg.Normalize()
			recorder := &MemoryChangeRecorder{}
			state := NewMemoryStateStore(SharedState{Enabled: true, Generation: 3, Digest: cfg.Digest(), Rev: 4}, recorder)
			started := make(chan struct{})
			canceled := make(chan struct{})
			invoker := &fakeInvoker{invoke: func(ctx context.Context, _ Invocation) (Result, error) {
				close(started)
				<-ctx.Done()
				close(canceled)
				return Result{}, ctx.Err()
			}}
			writer := &fakeWriter{}
			source := &fakeSource{}
			job := Job{
				ID: uuid.NewString(), TenantID: testTenant, WorkspaceID: testWorkspace,
				BatchID: uuid.NewString(), AttemptID: uuid.NewString(), CallID: uuid.NewString(),
				SourceKind: "requirement", SourceID: uuid.NewString(), SourceRev: 2,
				BaselineID: uuid.NewString(), SnapshotHash: "sha256:snapshot", Step: "epic",
				Attempt: 1, Executor: "external", ProfileID: "p1", AgentID: uuid.NewString(),
				Generation: 3, PolicyRev: 4, Model: "model-a",
				TemplateDigest: TemplateBodyDigest("epic prompt v2"), ActorID: uuid.NewString(),
				Deadline: time.Date(2026, 12, 31, 12, 5, 0, 0, time.UTC),
			}
			source.jobs = append(source.jobs, job)
			worker := NewWorker(WorkerOptions{
				LocalConfig:  func() (Config, error) { return cfg, nil },
				State:        state,
				Secrets:      &fakeSecrets{value: "super-secret-key"},
				Invoker:      invoker,
				Writer:       writer,
				Source:       source,
				Now:          func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
				PollInterval: 5 * time.Millisecond,
			})
			runCtx, cancelRun := context.WithCancel(context.Background())
			runDone := make(chan struct{})
			go func() {
				worker.Run(runCtx)
				close(runDone)
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				cancelRun()
				t.Fatal("worker Run did not start the in-flight invocation")
			}
			// A peer instance/operator publishes the shared switch change. The
			// worker under test is not asked to refresh or broadcast manually.
			req := PublishRequest{
				Operator: "ops-peer", ChangeSummary: "peer disables in-flight call",
				Enabled: false, Generation: 3, Digest: cfg.Digest(),
			}
			if mode == "generation-switch" {
				cfg4 := validConfig().BindSecretFingerprint(SecretFingerprint("super-secret-key"))
				cfg4.Generation = 4
				cfg4.Normalize()
				req.Enabled = true
				req.Generation = 4
				req.Digest = cfg4.Digest()
				req.ChangeSummary = "peer switches generation during in-flight call"
			}
			if _, err := state.Publish(context.Background(), req); err != nil {
				cancelRun()
				t.Fatalf("peer publish: %v", err)
			}
			select {
			case <-canceled:
			case <-time.After(2 * time.Second):
				cancelRun()
				t.Fatal("in-flight invocation was not cancelled by Run's shared-state monitor")
			}
			select {
			case <-time.After(25 * time.Millisecond):
			}
			if writer.count() != 0 {
				cancelRun()
				t.Fatalf("revoked in-flight result was adopted: writes=%d", writer.count())
			}
			cancelRun()
			select {
			case <-runDone:
			case <-time.After(2 * time.Second):
				t.Fatal("worker Run did not stop after context cancellation")
			}
			if invoker.count() != 1 || writer.count() != 0 {
				t.Fatalf("Run revocation egress invoker=%d writer=%d, want 1/0", invoker.count(), writer.count())
			}
		})
	}
}
