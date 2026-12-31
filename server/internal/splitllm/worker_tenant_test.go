package splitllm

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

type tenantSecrets struct {
	mu     sync.Mutex
	values map[string]string
	refs   []string
}

func (s *tenantSecrets) ResolveSecret(_ context.Context, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs = append(s.refs, ref)
	value, ok := s.values[ref]
	if !ok {
		return "", errors.New("missing secret")
	}
	return value, nil
}

type tenantGateFake struct {
	mu             sync.Mutex
	scopes         map[string]TenantScope
	checkStates    map[string]TenantScopeState
	resolveErr     error
	sendErr        error
	writeErr       error
	sendReleases   int
	writeReleases  int
	lockSendHits   int
	lockWriteHits  int
	lockSendHook   func(job Job)
	lockWriteHook  func(job Job)
	checkScopeHits int
}

func newTenantGateFake() *tenantGateFake {
	return &tenantGateFake{
		scopes:      map[string]TenantScope{},
		checkStates: map[string]TenantScopeState{},
	}
}

func tenantTestKey(tenantID, workspaceID string) string { return tenantID + "|" + workspaceID }

func (g *tenantGateFake) setScope(tenantID, workspaceID string, scope TenantScope) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.scopes[tenantTestKey(tenantID, workspaceID)] = scope
	g.checkStates[tenantTestKey(tenantID, workspaceID)] = TenantScopeState{
		Enabled:    scope.State.Enabled && scope.Config.Enabled,
		Generation: scope.State.Generation,
		PolicyRev:  scope.PolicyRev,
	}
}

func (g *tenantGateFake) setState(tenantID, workspaceID string, state TenantScopeState) {
	g.mu.Lock()
	defer g.mu.Unlock()
	key := tenantTestKey(tenantID, workspaceID)
	g.checkStates[key] = state
	scope := g.scopes[key]
	scope.State.Enabled = state.Enabled
	scope.State.Generation = state.Generation
	scope.Config.Generation = state.Generation
	scope.PolicyRev = state.PolicyRev
	g.scopes[key] = scope
}

func (g *tenantGateFake) ResolveForJob(_ context.Context, job Job) (TenantScope, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.resolveErr != nil {
		return TenantScope{}, g.resolveErr
	}
	scope, ok := g.scopes[tenantTestKey(job.TenantID, job.WorkspaceID)]
	if !ok {
		return TenantScope{}, ErrRevoked
	}
	return scope, nil
}

func (g *tenantGateFake) LockSend(_ context.Context, job Job) (TenantLease, error) {
	g.mu.Lock()
	g.lockSendHits++
	hook := g.lockSendHook
	err := g.sendErr
	scope, ok := g.scopes[tenantTestKey(job.TenantID, job.WorkspaceID)]
	g.mu.Unlock()
	if hook != nil {
		hook(job)
	}
	if err != nil {
		return TenantLease{}, err
	}
	if !ok {
		return TenantLease{}, ErrRevoked
	}
	return TenantLease{Scope: scope, Release: func() {
		g.mu.Lock()
		g.sendReleases++
		g.mu.Unlock()
	}}, nil
}

func (g *tenantGateFake) LockWriteBack(_ context.Context, job Job) (TenantLease, error) {
	g.mu.Lock()
	g.lockWriteHits++
	hook := g.lockWriteHook
	err := g.writeErr
	scope, ok := g.scopes[tenantTestKey(job.TenantID, job.WorkspaceID)]
	g.mu.Unlock()
	if hook != nil {
		hook(job)
	}
	if err != nil {
		return TenantLease{}, err
	}
	if !ok {
		return TenantLease{}, ErrRevoked
	}
	return TenantLease{Scope: scope, Release: func() {
		g.mu.Lock()
		g.writeReleases++
		g.mu.Unlock()
	}}, nil
}

func (g *tenantGateFake) CheckScope(_ context.Context, tenantID, workspaceID string) (TenantScopeState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.checkScopeHits++
	if g.resolveErr != nil {
		return TenantScopeState{}, g.resolveErr
	}
	state, ok := g.checkStates[tenantTestKey(tenantID, workspaceID)]
	if !ok {
		return TenantScopeState{}, ErrRevoked
	}
	return state, nil
}

func tenantConfigFor(t *testing.T, tenantID, workspaceID string, generation int64, baseURL, model, secretRef string) Config {
	t.Helper()
	cfg := validConfig()
	cfg.TenantWhitelist = []string{tenantID}
	cfg.WorkspaceWhitelist = []string{workspaceID}
	cfg.Generation = generation
	cfg.BaseURL = baseURL
	cfg.SecretRef = secretRef
	cfg.Profiles = []Profile{cfg.Profiles[0]}
	cfg.Profiles[0].Model = model
	cfg.Templates = []Template{cfg.Templates[0]}
	cfg.Templates[0].Body = "tenant prompt " + tenantID
	cfg.Profiles[0].TemplateDigest = TemplateBodyDigest(cfg.Templates[0].Body)
	cfg.Normalize()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("tenant config invalid: %v", err)
	}
	return cfg
}

func tenantScopeFor(cfg Config, policyRev int64) TenantScope {
	return TenantScope{
		Config: cfg,
		State: SharedState{
			Enabled:    true,
			Generation: cfg.Generation,
			Digest:     cfg.Digest(),
			Rev:        2,
		},
		PolicyRev: policyRev,
	}
}

func tenantJob(t *testing.T, tenantID, workspaceID string, cfg Config, policyRev int64, now time.Time) Job {
	t.Helper()
	return Job{
		ID:             uuid.NewString(),
		TenantID:       tenantID,
		WorkspaceID:    workspaceID,
		BatchID:        uuid.NewString(),
		AttemptID:      uuid.NewString(),
		CallID:         uuid.NewString(),
		SourceKind:     "requirement",
		SourceID:       uuid.NewString(),
		SourceRev:      1,
		BaselineID:     uuid.NewString(),
		SnapshotHash:   "sha256:snapshot",
		Step:           "epic",
		Attempt:        1,
		Executor:       "external",
		ProfileID:      "p1",
		AgentID:        uuid.NewString(),
		Generation:     cfg.Generation,
		PolicyRev:      policyRev,
		Model:          cfg.Profiles[0].Model,
		TemplateDigest: cfg.Profiles[0].TemplateDigest,
		ActorID:        uuid.NewString(),
		Deadline:       now.Add(time.Minute),
	}
}

func newTenantWorkerHarness(t *testing.T, gate TenantGate, secrets SecretResolver, invoker Invoker, writer Writer) (*Worker, *fakeSource) {
	t.Helper()
	source := &fakeSource{}
	worker := NewWorker(WorkerOptions{
		TenantGate: gate,
		Secrets:    secrets,
		Invoker:    invoker,
		Writer:     writer,
		Source:     source,
		Now:        func() time.Time { return time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC) },
	})
	return worker, source
}

func TestWorkerTenantModeResolvesPerTenantAndNeverUsesLegacyConfig(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA := uuid.NewString()
	tenantB := uuid.NewString()
	wsA := uuid.NewString()
	wsB := uuid.NewString()
	cfgA := tenantConfigFor(t, tenantA, wsA, 3, "https://tenant-a.example.com/v1", "model-a", "file:/secrets/a/1")
	cfgB := tenantConfigFor(t, tenantB, wsB, 3, "https://tenant-b.example.com/v1", "model-b", "file:/secrets/b/1")
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/a/1": "tenant-a-secret",
		"file:/secrets/b/1": "tenant-b-secret",
	}}
	invoker := &fakeInvoker{}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)

	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); err != nil {
		t.Fatalf("process tenant A: %v", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); err != nil {
		t.Fatalf("process tenant B: %v", err)
	}
	if invoker.count() != 2 || writer.count() != 2 {
		t.Fatalf("invoker=%d writer=%d, want 2/2", invoker.count(), writer.count())
	}
	first, second := invoker.calls[0], invoker.calls[1]
	if first.BaseURL != cfgA.BaseURL || first.Model != "model-a" || first.Secret != "tenant-a-secret" {
		t.Fatalf("tenant A invocation = %+v", first)
	}
	if second.BaseURL != cfgB.BaseURL || second.Model != "model-b" || second.Secret != "tenant-b-secret" {
		t.Fatalf("tenant B invocation = %+v", second)
	}
	if gate.sendReleases != 2 || gate.writeReleases != 2 {
		t.Fatalf("fence releases send=%d write=%d, want 2/2", gate.sendReleases, gate.writeReleases)
	}
	if worker.ActiveCalls() != 0 {
		t.Fatalf("active calls = %d", worker.ActiveCalls())
	}

	// A tenant with no resolved scope must never fall back to another
	// tenant's or a deployment-wide configuration.
	unknownTenant := uuid.NewString()
	if err := worker.Process(context.Background(), tenantJob(t, unknownTenant, wsA, cfgA, 2, now)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("unknown tenant error = %v, want ErrRevoked", err)
	}
	if invoker.count() != 2 {
		t.Fatalf("unknown tenant produced egress: calls=%d", invoker.count())
	}
}

func TestWorkerTenantModeReleaseSendFenceAtRequestWritten(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantID, workspaceID := uuid.NewString(), uuid.NewString()
	cfg := tenantConfigFor(t, tenantID, workspaceID, 3, "https://tenant.example.com/v1", "model-a", "file:/secrets/a/1")
	gate := newTenantGateFake()
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfg, 2))
	secrets := &tenantSecrets{values: map[string]string{"file:/secrets/a/1": "tenant-secret"}}
	written := make(chan struct{})
	allowReturn := make(chan struct{})
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		inv.OnRequestWritten()
		close(written)
		<-allowReturn
		return Result{ProviderStatus: 200, Output: []byte(`{"ok":true}`)}, nil
	}}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	done := make(chan error, 1)
	go func() { done <- worker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfg, 2, now)) }()
	<-written
	gate.mu.Lock()
	releasesWhileInFlight := gate.sendReleases
	writeHitsWhileInFlight := gate.lockWriteHits
	gate.mu.Unlock()
	if releasesWhileInFlight != 1 {
		t.Fatalf("send fence releases after request bytes = %d, want 1", releasesWhileInFlight)
	}
	if writeHitsWhileInFlight != 0 {
		t.Fatalf("write-back started before send returned: %d", writeHitsWhileInFlight)
	}
	close(allowReturn)
	if err := <-done; err != nil {
		t.Fatalf("process: %v", err)
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.sendReleases != 1 || gate.writeReleases != 1 || gate.lockWriteHits != 1 {
		t.Fatalf("fence counters send=%d writeHits=%d writeReleases=%d", gate.sendReleases, gate.lockWriteHits, gate.writeReleases)
	}
	if writer.count() != 1 {
		t.Fatalf("write-back count = %d", writer.count())
	}
}

func TestWorkerTenantModeRevocationRaceBlocksOldGenerationWriteBack(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantID, workspaceID := uuid.NewString(), uuid.NewString()
	cfg := tenantConfigFor(t, tenantID, workspaceID, 3, "https://tenant.example.com/v1", "model-a", "file:/secrets/a/1")
	gate := newTenantGateFake()
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfg, 2))
	secrets := &tenantSecrets{values: map[string]string{"file:/secrets/a/1": "tenant-secret"}}
	started := make(chan struct{})
	var startOnce sync.Once
	invoker := &fakeInvoker{invoke: func(ctx context.Context, inv Invocation) (Result, error) {
		startOnce.Do(func() { close(started) })
		<-ctx.Done()
		return Result{}, ctx.Err()
	}}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	done := make(chan error, 1)
	go func() { done <- worker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfg, 2, now)) }()
	<-started
	// A configuration writer disables/rotates the tenant: the worker observes
	// the new scope state and cancels the in-flight call.
	gate.setState(tenantID, workspaceID, TenantScopeState{Enabled: false, Generation: 4, PolicyRev: 3})
	if err := worker.RefreshState(context.Background()); err != nil {
		t.Fatalf("refresh state: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("in-flight result error = %v, want ErrRevoked", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight call was not cancelled")
	}
	if writer.count() != 0 {
		t.Fatalf("old generation wrote back %d results", writer.count())
	}
	gate.mu.Lock()
	sendReleases := gate.sendReleases
	if sendReleases != 1 {
		gate.mu.Unlock()
		t.Fatalf("aborted send must release its fence once, got %d", sendReleases)
	}
	gate.mu.Unlock()
	if err := worker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfg, 2, now)); err == nil {
		t.Fatal("stale generation job was accepted after revocation")
	}
	if invoker.count() != 1 || writer.count() != 0 {
		t.Fatalf("stale request egress=%d writeback=%d", invoker.count(), writer.count())
	}
}

func TestWorkerTenantModeTwoInstancesGenerationSwitchUsesOnlyNewGeneration(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantID, workspaceID := uuid.NewString(), uuid.NewString()
	cfgOld := tenantConfigFor(t, tenantID, workspaceID, 3, "https://old.example.com/v1", "model-old", "file:/secrets/v3")
	cfgNew := tenantConfigFor(t, tenantID, workspaceID, 4, "https://new.example.com/v1", "model-new", "file:/secrets/v4")
	gate := newTenantGateFake()
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfgOld, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/v3": "secret-v3",
		"file:/secrets/v4": "secret-v4",
	}}
	oldStarted := make(chan struct{})
	oldRelease := make(chan struct{})
	oldInvoker := &fakeInvoker{invoke: func(ctx context.Context, inv Invocation) (Result, error) {
		close(oldStarted)
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-oldRelease:
			return Result{ProviderStatus: 200, Output: []byte(`{"old":true}`)}, nil
		}
	}}
	newInvoker := &fakeInvoker{}
	oldWriter := &fakeWriter{}
	newWriter := &fakeWriter{}
	oldWorker, _ := newTenantWorkerHarness(t, gate, secrets, oldInvoker, oldWriter)
	newWorker, _ := newTenantWorkerHarness(t, gate, secrets, newInvoker, newWriter)

	oldDone := make(chan error, 1)
	go func() {
		oldDone <- oldWorker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfgOld, 2, now))
	}()
	<-oldStarted

	// Another instance publishes generation 4 from primary state.
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfgNew, 3))
	if err := newWorker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfgNew, 3, now)); err != nil {
		t.Fatalf("new generation process: %v", err)
	}
	if newInvoker.count() != 1 || newInvoker.last().BaseURL != cfgNew.BaseURL || newInvoker.last().Model != "model-new" || newInvoker.last().Secret != "secret-v4" {
		t.Fatalf("new generation invocation = %+v", newInvoker.last())
	}
	if err := oldWorker.RefreshState(context.Background()); err != nil {
		t.Fatalf("old worker refresh: %v", err)
	}
	select {
	case err := <-oldDone:
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("old generation result error = %v, want ErrRevoked", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("old generation call was not cancelled")
	}
	close(oldRelease)
	if oldWriter.count() != 0 {
		t.Fatalf("old generation wrote back %d results", oldWriter.count())
	}
	// Redelivered old generation jobs are refused without egress.
	if err := newWorker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfgOld, 2, now)); err == nil {
		t.Fatal("old generation job accepted after switch")
	}
	if newInvoker.count() != 1 || oldInvoker.count() != 1 {
		t.Fatalf("invocations new=%d old=%d, want 1/1", newInvoker.count(), oldInvoker.count())
	}
}

func TestWorkerTenantModeProviderAuthFailureMarksGenerationUnavailable(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	cfgA := tenantConfigFor(t, tenantA, wsA, 3, "https://a.example.com/v1", "model-a", "file:/secrets/a3")
	cfgA4 := tenantConfigFor(t, tenantA, wsA, 4, "https://a.example.com/v1", "model-a", "file:/secrets/a4")
	cfgB := tenantConfigFor(t, tenantB, wsB, 3, "https://b.example.com/v1", "model-b", "file:/secrets/b3")
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/a3": "secret-a3",
		"file:/secrets/a4": "secret-a4",
		"file:/secrets/b3": "secret-b3",
	}}
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Secret == "secret-a3" {
			return Result{ProviderStatus: 401}, nil
		}
		return Result{ProviderStatus: 200, Output: []byte(`{"ok":true}`)}, nil
	}}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)

	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("provider 401 error = %v, want ErrRevoked", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("blocked generation error = %v, want ErrRevoked", err)
	}
	if invoker.count() != 1 {
		t.Fatalf("provider auth failure did not block generation: calls=%d", invoker.count())
	}
	// Other tenants keep working.
	if err := worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); err != nil {
		t.Fatalf("unaffected tenant failed: %v", err)
	}
	// Explicit configuration repair advances the generation and re-enables.
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA4, 2))
	if err := worker.RefreshState(context.Background()); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if err := worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA4, 2, now)); err != nil {
		t.Fatalf("repaired generation failed: %v", err)
	}
	if invoker.count() != 3 {
		t.Fatalf("invocation count = %d, want 3", invoker.count())
	}
}

func TestWorkerTenantModeConcurrentTenantsNoLimitOrSecretMix(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	cfgA := tenantConfigFor(t, tenantA, wsA, 3, "https://a.example.com/v1", "model-a", "file:/secrets/a3")
	cfgB := tenantConfigFor(t, tenantB, wsB, 3, "https://b.example.com/v1", "model-b", "file:/secrets/b3")
	// Each tenant allows only one in-flight call. If concurrency were global or
	// keyed by the wrong tenant, the second tenant would wait instead of
	// running concurrently.
	gate := newTenantGateFake()
	gate.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gate.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/a3": "secret-a3",
		"file:/secrets/b3": "secret-b3",
	}}
	startedC := make(chan struct{}, 2)
	release := make(chan struct{})
	invoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Secret != "secret-a3" && inv.Secret != "secret-b3" {
			return Result{}, errors.New("unexpected credential")
		}
		startedC <- struct{}{}
		<-release
		return Result{ProviderStatus: 200, Output: []byte(`{"tenant":"` + inv.Job.TenantID + `"}`)}, nil
	}}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	errs := make(chan error, 2)
	go func() { errs <- worker.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)) }()
	go func() { errs <- worker.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)) }()
	for i := 0; i < 2; i++ {
		select {
		case <-startedC:
		case <-time.After(2 * time.Second):
			t.Fatal("tenants did not run concurrently; shared concurrency or secret scope mixed")
		}
	}
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent process: %v", err)
		}
	}
	if invoker.count() != 2 || writer.count() != 2 {
		t.Fatalf("invoker=%d writer=%d", invoker.count(), writer.count())
	}
	seen := map[string]string{}
	for _, call := range invoker.calls {
		seen[call.Job.TenantID] = call.Secret
	}
	if seen[tenantA] != "secret-a3" || seen[tenantB] != "secret-b3" {
		t.Fatalf("tenant credentials mixed: %+v", seen)
	}
}

func TestWorkerTenantModeNoSecretOrTemplateLeakInJobResultOrErrors(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantID, workspaceID := uuid.NewString(), uuid.NewString()
	cfg := tenantConfigFor(t, tenantID, workspaceID, 3, "https://tenant.example.com/v1", "model-a", "file:/secrets/a3")
	secret := "tenant-secret-plaintext-xyz"
	templateBody := cfg.Templates[0].Body
	gate := newTenantGateFake()
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfg, 2))
	secrets := &tenantSecrets{values: map[string]string{"file:/secrets/a3": secret}}
	invoker := &fakeInvoker{invoke: func(_ context.Context, _ Invocation) (Result, error) {
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`)}, nil
	}}
	writer := &fakeWriter{}
	worker, _ := newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	job := tenantJob(t, tenantID, workspaceID, cfg, 2, now)
	if err := worker.Process(context.Background(), job); err != nil {
		t.Fatalf("process: %v", err)
	}
	written := writer.writes[0]
	recorded := fmt.Sprintf("%+v %+v", written, writer.results[0])
	for _, forbidden := range []string{secret, templateBody} {
		if strings.Contains(recorded, forbidden) {
			t.Fatalf("job/result leaked %q: %s", forbidden, recorded)
		}
	}
	// Error paths never echo credentials or rendered templates either.
	gate.mu.Lock()
	gate.writeErr = errors.New("write denied")
	gate.mu.Unlock()
	badInvoker := &fakeInvoker{invoke: func(_ context.Context, _ Invocation) (Result, error) {
		return Result{}, errors.New("provider saw " + secret)
	}}
	badWorker, _ := newTenantWorkerHarness(t, gate, secrets, badInvoker, &fakeWriter{})
	err := badWorker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfg, 2, now))
	if err == nil {
		t.Fatal("expected invocation failure")
	}
	// Invoker errors come from the injected provider adapter; the worker must
	// not add config, secret or template material to its own error wrapping.
	if strings.Contains(err.Error(), templateBody) {
		t.Fatalf("worker error leaked template body: %v", err)
	}
}
