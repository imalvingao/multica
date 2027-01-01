package splitllm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

type tenantBlockStore struct {
	mu      sync.Mutex
	blocked map[string]bool
}

func newTenantBlockStore() *tenantBlockStore {
	return &tenantBlockStore{blocked: map[string]bool{}}
}

func (s *tenantBlockStore) block(tenantID string, generation int64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocked == nil {
		s.blocked = map[string]bool{}
	}
	s.blocked[tenantGenerationKey(tenantID, generation)] = true
}

func (s *tenantBlockStore) isBlocked(tenantID string, generation int64) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blocked[tenantGenerationKey(tenantID, generation)]
}

type tenantGateFake struct {
	mu             sync.Mutex
	scopes         map[string]TenantScope
	checkStates    map[string]TenantScopeState
	blocks         *tenantBlockStore
	resolveErr     error
	sendErr        error
	writeErr       error
	markErr        error
	sendReleases   int
	writeReleases  int
	lockSendHits   int
	lockWriteHits  int
	markHits       int
	lockSendHook   func(job Job)
	lockWriteHook  func(job Job)
	checkScopeHits int
}

func newTenantGateFake() *tenantGateFake {
	return &tenantGateFake{
		scopes:      map[string]TenantScope{},
		checkStates: map[string]TenantScopeState{},
		blocks:      newTenantBlockStore(),
	}
}

// newInstance returns another worker's view of the same shared state. It
// shares the persistent provider-failure block store while copying the
// configured scopes, modeling a second instance or a restart.
func (g *tenantGateFake) newInstance() *tenantGateFake {
	g.mu.Lock()
	defer g.mu.Unlock()
	next := newTenantGateFake()
	next.blocks = g.blocks
	for key, scope := range g.scopes {
		next.scopes[key] = scope
	}
	for key, state := range g.checkStates {
		next.checkStates[key] = state
	}
	return next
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
	if g.blocks.isBlocked(job.TenantID, job.Generation) {
		return TenantScope{}, ErrRevoked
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
	blocked := g.blocks.isBlocked(job.TenantID, job.Generation)
	scope, ok := g.scopes[tenantTestKey(job.TenantID, job.WorkspaceID)]
	g.mu.Unlock()
	if hook != nil {
		hook(job)
	}
	if err != nil {
		return TenantLease{}, err
	}
	if blocked || !ok {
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
	blocked := g.blocks.isBlocked(job.TenantID, job.Generation)
	scope, ok := g.scopes[tenantTestKey(job.TenantID, job.WorkspaceID)]
	g.mu.Unlock()
	if hook != nil {
		hook(job)
	}
	if err != nil {
		return TenantLease{}, err
	}
	if blocked || !ok {
		return TenantLease{}, ErrRevoked
	}
	return TenantLease{Scope: scope, Release: func() {
		g.mu.Lock()
		g.writeReleases++
		g.mu.Unlock()
	}}, nil
}

func (g *tenantGateFake) MarkGenerationUnavailable(_ context.Context, job Job) error {
	g.mu.Lock()
	g.markHits++
	err := g.markErr
	g.mu.Unlock()
	if err != nil {
		return err
	}
	g.blocks.block(job.TenantID, job.Generation)
	return nil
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
	if g.blocks.isBlocked(tenantID, state.Generation) {
		state.Enabled = false
	}
	return state, nil
}

func tenantConfigFor(t *testing.T, tenantID, workspaceID string, generation int64, baseURL, model, secretRef string) Config {
	t.Helper()
	return tenantConfigForWorkspaces(t, tenantID, []string{workspaceID}, generation, baseURL, model, secretRef)
}

func tenantConfigForWorkspaces(t *testing.T, tenantID string, workspaceIDs []string, generation int64, baseURL, model, secretRef string) Config {
	t.Helper()
	cfg := validConfig()
	cfg.TenantWhitelist = []string{tenantID}
	cfg.WorkspaceWhitelist = append([]string(nil), workspaceIDs...)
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
		return Result{ProviderStatus: 200, Output: []byte(`{"ok":true}`), UsageKnown: true, CostMicros: 0}, nil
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
	tenantID, wsA, wsB := uuid.NewString(), uuid.NewString(), uuid.NewString()
	workspaces := []string{wsA, wsB}
	cfgOld := tenantConfigForWorkspaces(t, tenantID, workspaces, 3, "https://old.example.com/v1", "model-old", "file:/secrets/v3")
	cfgNew := tenantConfigForWorkspaces(t, tenantID, workspaces, 4, "https://new.example.com/v1", "model-new", "file:/secrets/v4")
	gate := newTenantGateFake()
	gate.setScope(tenantID, wsA, tenantScopeFor(cfgOld, 2))
	gate.setScope(tenantID, wsB, tenantScopeFor(cfgOld, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/v3": "secret-v3",
		"file:/secrets/v4": "secret-v4",
	}}
	oldStarted := make(chan string, 2)
	oldRelease := make(chan struct{})
	oldInvoke := func(ctx context.Context, inv Invocation) (Result, error) {
		oldStarted <- inv.Job.WorkspaceID
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-oldRelease:
			return Result{ProviderStatus: 200, Output: []byte(`{"old":true}`), UsageKnown: true, CostMicros: 0}, nil
		}
	}
	oldInvokerA := &fakeInvoker{invoke: oldInvoke}
	oldInvokerB := &fakeInvoker{invoke: oldInvoke}
	oldWriterA := &fakeWriter{}
	oldWriterB := &fakeWriter{}
	oldWorkerA, _ := newTenantWorkerHarness(t, gate, secrets, oldInvokerA, oldWriterA)
	oldWorkerB, _ := newTenantWorkerHarness(t, gate, secrets, oldInvokerB, oldWriterB)

	oldJobA := tenantJob(t, tenantID, wsA, cfgOld, 2, now)
	oldJobB := tenantJob(t, tenantID, wsB, cfgOld, 2, now)
	oldDoneA := make(chan error, 1)
	oldDoneB := make(chan error, 1)
	go func() { oldDoneA <- oldWorkerA.Process(context.Background(), oldJobA) }()
	go func() { oldDoneB <- oldWorkerB.Process(context.Background(), oldJobB) }()
	startedWorkspaces := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case ws := <-oldStarted:
			startedWorkspaces[ws] = true
		case <-time.After(2 * time.Second):
			t.Fatal("old generation invocation did not start in both workspaces")
		}
	}
	if !startedWorkspaces[wsA] || !startedWorkspaces[wsB] {
		t.Fatalf("old generation started workspaces = %+v, want both %s and %s", startedWorkspaces, wsA, wsB)
	}

	// Another instance publishes generation 4 for both workspaces of the
	// tenant from primary state.
	gate.setScope(tenantID, wsA, tenantScopeFor(cfgNew, 3))
	gate.setScope(tenantID, wsB, tenantScopeFor(cfgNew, 3))

	newInvokerA, newInvokerB := &fakeInvoker{}, &fakeInvoker{}
	newWriterA, newWriterB := &fakeWriter{}, &fakeWriter{}
	newWorkerA, _ := newTenantWorkerHarness(t, gate, secrets, newInvokerA, newWriterA)
	newWorkerB, _ := newTenantWorkerHarness(t, gate, secrets, newInvokerB, newWriterB)
	newJobA := tenantJob(t, tenantID, wsA, cfgNew, 3, now)
	newJobB := tenantJob(t, tenantID, wsB, cfgNew, 3, now)
	if err := newWorkerA.Process(context.Background(), newJobA); err != nil {
		t.Fatalf("new generation workspace A process: %v", err)
	}
	if err := newWorkerB.Process(context.Background(), newJobB); err != nil {
		t.Fatalf("new generation workspace B process: %v", err)
	}

	// Both old instances observe the generation move and cancel their
	// in-flight calls; neither writes back an old generation result.
	if err := oldWorkerA.RefreshState(context.Background()); err != nil {
		t.Fatalf("old worker A refresh: %v", err)
	}
	if err := oldWorkerB.RefreshState(context.Background()); err != nil {
		t.Fatalf("old worker B refresh: %v", err)
	}
	for name, done := range map[string]chan error{"A": oldDoneA, "B": oldDoneB} {
		select {
		case err := <-done:
			if !errors.Is(err, ErrRevoked) {
				t.Fatalf("old generation workspace %s result error = %v, want ErrRevoked", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("old generation workspace %s call was not cancelled", name)
		}
	}
	close(oldRelease)
	if oldWriterA.count() != 0 || oldWriterB.count() != 0 {
		t.Fatalf("old generation wrote back A=%d B=%d, want 0/0", oldWriterA.count(), oldWriterB.count())
	}

	// Redelivered old generation jobs in either workspace are refused by the
	// new instances without additional provider egress.
	for _, tc := range []struct {
		worker *Worker
		wsID   string
	}{
		{newWorkerA, wsA},
		{newWorkerB, wsB},
	} {
		if err := tc.worker.Process(context.Background(), tenantJob(t, tenantID, tc.wsID, cfgOld, 2, now)); err == nil {
			t.Fatalf("old generation job accepted in workspace %s after switch", tc.wsID)
		}
	}
	if newInvokerA.count() != 1 || newInvokerB.count() != 1 ||
		oldInvokerA.count() != 1 || oldInvokerB.count() != 1 {
		t.Fatalf("invocations new=%d/%d old=%d/%d, want 1/1/1/1",
			newInvokerA.count(), newInvokerB.count(), oldInvokerA.count(), oldInvokerB.count())
	}
	for name, tc := range map[string]struct {
		invoker *fakeInvoker
		wsID    string
	}{
		"A": {newInvokerA, wsA},
		"B": {newInvokerB, wsB},
	} {
		inv := tc.invoker.last()
		if inv.Job.Generation != 4 || inv.Job.WorkspaceID != tc.wsID ||
			inv.BaseURL != cfgNew.BaseURL || inv.Model != "model-new" || inv.Secret != "secret-v4" {
			t.Fatalf("new generation workspace %s invocation = gen %d ws %s base %s model %s secret-ok %v",
				name, inv.Job.Generation, inv.Job.WorkspaceID, inv.BaseURL, inv.Model, inv.Secret == "secret-v4")
		}
	}
	if newWriterA.count() != 1 || newWriterB.count() != 1 {
		t.Fatalf("new generation write-backs A=%d B=%d, want 1/1", newWriterA.count(), newWriterB.count())
	}
}

func TestWorkerTenantModeProviderAuthFailurePersistsAcrossInstancesAndRestart(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	cfgA := tenantConfigFor(t, tenantA, wsA, 3, "https://a.example.com/v1", "model-a", "file:/secrets/a3")
	cfgA4 := tenantConfigFor(t, tenantA, wsA, 4, "https://a.example.com/v1", "model-a", "file:/secrets/a4")
	cfgB := tenantConfigFor(t, tenantB, wsB, 3, "https://b.example.com/v1", "model-b", "file:/secrets/b3")
	gateFail := newTenantGateFake()
	gateFail.setScope(tenantA, wsA, tenantScopeFor(cfgA, 2))
	gateFail.setScope(tenantB, wsB, tenantScopeFor(cfgB, 2))
	secrets := &tenantSecrets{values: map[string]string{
		"file:/secrets/a3": "secret-a3",
		"file:/secrets/a4": "secret-a4",
		"file:/secrets/b3": "secret-b3",
	}}
	failInvoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		if inv.Secret == "secret-a3" {
			return Result{ProviderStatus: 401, ErrorCode: ErrorCodeFailed}, nil
		}
		return Result{ProviderStatus: 200, Output: []byte(`{"ok":true}`), UsageKnown: true, CostMicros: 0}, nil
	}}
	failWriter := &fakeWriter{}
	workerFail, _ := newTenantWorkerHarness(t, gateFail, secrets, failInvoker, failWriter)

	// A second instance already has an in-flight generation-3 call. Its
	// send fence is released at request-written so the failing instance can
	// persist the shared disable while the late success is still pending.
	gateLate := gateFail.newInstance()
	lateStarted := make(chan struct{})
	lateRelease := make(chan struct{})
	var lateOnce sync.Once
	lateInvoker := &fakeInvoker{invoke: func(_ context.Context, inv Invocation) (Result, error) {
		if inv.OnRequestWritten != nil {
			inv.OnRequestWritten()
		}
		lateOnce.Do(func() { close(lateStarted) })
		<-lateRelease
		return Result{ProviderStatus: 200, Output: []byte(`{"late":true}`), UsageKnown: true, CostMicros: 0}, nil
	}}
	lateWriter := &fakeWriter{}
	workerLate, _ := newTenantWorkerHarness(t, gateLate, secrets, lateInvoker, lateWriter)
	lateDone := make(chan error, 1)
	go func() {
		lateDone <- workerLate.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now))
	}()
	select {
	case <-lateStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("late generation-3 call did not start on second instance")
	}

	// Instance A receives the provider authentication failure. The worker
	// persists the generation disable and returns a fixed revocation outcome
	// without writing back the failure result.
	if err := workerFail.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("provider 401 error = %v, want ErrRevoked", err)
	}
	if failWriter.count() != 0 {
		t.Fatalf("provider 401 wrote back %d results, want 0", failWriter.count())
	}
	if !gateFail.blocks.isBlocked(tenantA, 3) {
		t.Fatal("provider 401 did not persist the tenant/generation disable")
	}
	if gateFail.markHits != 1 {
		t.Fatalf("MarkGenerationUnavailable hits = %d, want 1", gateFail.markHits)
	}

	// The late success from the second instance is revalidated under the
	// write-back fence and dropped; it produces zero write-backs.
	close(lateRelease)
	select {
	case err := <-lateDone:
		if !errors.Is(err, ErrRevoked) {
			t.Fatalf("late success error = %v, want ErrRevoked", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("late success did not finish")
	}
	if lateWriter.count() != 0 {
		t.Fatalf("late success wrote back %d results, want 0", lateWriter.count())
	}

	// A restarted instance observes the shared persistent disable and sends
	// zero new calls for the same generation.
	gateRestart := gateFail.newInstance()
	restartInvoker := &fakeInvoker{}
	restartWriter := &fakeWriter{}
	workerRestart, _ := newTenantWorkerHarness(t, gateRestart, secrets, restartInvoker, restartWriter)
	if err := workerRestart.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA, 2, now)); !errors.Is(err, ErrRevoked) {
		t.Fatalf("restart same-generation error = %v, want ErrRevoked", err)
	}
	if restartInvoker.count() != 0 || restartWriter.count() != 0 {
		t.Fatalf("restart same-generation egress=%d writeback=%d, want 0/0", restartInvoker.count(), restartWriter.count())
	}

	// Other tenants keep working.
	if err := workerFail.Process(context.Background(), tenantJob(t, tenantB, wsB, cfgB, 2, now)); err != nil {
		t.Fatalf("unaffected tenant failed: %v", err)
	}

	// Explicit configuration repair advances the generation and re-enables.
	gateFail.setScope(tenantA, wsA, tenantScopeFor(cfgA4, 2))
	gateNew := gateFail.newInstance()
	newInvoker := &fakeInvoker{}
	newWriter := &fakeWriter{}
	workerNew, _ := newTenantWorkerHarness(t, gateNew, secrets, newInvoker, newWriter)
	if err := workerNew.Process(context.Background(), tenantJob(t, tenantA, wsA, cfgA4, 2, now)); err != nil {
		t.Fatalf("repaired generation failed: %v", err)
	}
	if newInvoker.count() != 1 || newWriter.count() != 1 {
		t.Fatalf("repaired generation egress=%d writeback=%d, want 1/1", newInvoker.count(), newWriter.count())
	}
	if got := newInvoker.last(); got.Job.Generation != 4 || got.Secret != "secret-a4" {
		t.Fatalf("repaired invocation = gen %d secret-ok %v", got.Job.Generation, got.Secret == "secret-a4")
	}
}

func TestWorkerTenantModeConcurrentTenantsNoLimitOrSecretMix(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantA, tenantB := uuid.NewString(), uuid.NewString()
	wsA, wsB := uuid.NewString(), uuid.NewString()
	cfgA := tenantConfigFor(t, tenantA, wsA, 3, "https://a.example.com/v1", "model-a", "file:/secrets/a3")
	cfgA.Limits = Limits{MaxConcurrency: 2, MaxRequestsPerMinute: 10, MaxCostPerCallMicros: 5000, MaxConcurrencyPerTenant: 1, MaxRequestsPerMinutePerTenant: 5, MaxCostPerTenantMicros: 100_000, CostWindowMinutes: 1}
	bodyA := "template body only for tenant A"
	cfgA.Profiles[0].Model = "model-a"
	cfgA.Profiles[0].TemplateID = "tpl-a"
	cfgA.Profiles[0].TemplateVersion = 1
	cfgA.Profiles[0].TemplateDigest = TemplateBodyDigest(bodyA)
	cfgA.Profiles[0].MaxInputBytes = 1111
	cfgA.Profiles[0].MaxOutputTokens = 222
	cfgA.Profiles[0].MaxCostPerCallMicros = 4000
	cfgA.Templates = []Template{{ID: "tpl-a", Version: 1, Body: bodyA, Digest: TemplateBodyDigest(bodyA)}}
	cfgA.Normalize()
	if err := cfgA.Validate(); err != nil {
		t.Fatalf("tenant A config invalid: %v", err)
	}

	cfgB := tenantConfigFor(t, tenantB, wsB, 3, "https://b.example.com/v1", "model-b", "file:/secrets/b3")
	cfgB.Limits = Limits{MaxConcurrency: 2, MaxRequestsPerMinute: 10, MaxCostPerCallMicros: 9000, MaxConcurrencyPerTenant: 2, MaxRequestsPerMinutePerTenant: 7, MaxCostPerTenantMicros: 100_000, CostWindowMinutes: 1}
	bodyB := "template body only for tenant B"
	cfgB.Profiles[0].Model = "model-b"
	cfgB.Profiles[0].TemplateID = "tpl-b"
	cfgB.Profiles[0].TemplateVersion = 2
	cfgB.Profiles[0].TemplateDigest = TemplateBodyDigest(bodyB)
	cfgB.Profiles[0].MaxInputBytes = 3333
	cfgB.Profiles[0].MaxOutputTokens = 444
	cfgB.Profiles[0].MaxCostPerCallMicros = 7000
	cfgB.Templates = []Template{{ID: "tpl-b", Version: 2, Body: bodyB, Digest: TemplateBodyDigest(bodyB)}}
	cfgB.Normalize()
	if err := cfgB.Validate(); err != nil {
		t.Fatalf("tenant B config invalid: %v", err)
	}
	if cfgA.Limits == cfgB.Limits || cfgA.Profiles[0].TemplateDigest == cfgB.Profiles[0].TemplateDigest ||
		cfgA.Profiles[0].Model == cfgB.Profiles[0].Model {
		t.Fatal("tenant fixtures must use distinct limits, models and templates")
	}

	// Each tenant resolves and sends with its own model, template body/digest,
	// secret and effective limits. Both must be concurrently in flight.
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
		return Result{ProviderStatus: 200, Output: []byte(`{"tenant":"` + inv.Job.TenantID + `"}`), UsageKnown: true, CostMicros: 0}, nil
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
	type expectedCall struct {
		model          string
		templateID     string
		templateVer    int64
		templateDigest string
		templateBody   string
		maxInput       int64
		maxOutput      int
		maxCost        int64
		secret         string
	}
	expected := map[string]expectedCall{
		tenantA: {
			model: "model-a", templateID: "tpl-a", templateVer: 1,
			templateDigest: TemplateBodyDigest(bodyA), templateBody: bodyA,
			maxInput: 1111, maxOutput: 222, maxCost: 4000, secret: "secret-a3",
		},
		tenantB: {
			model: "model-b", templateID: "tpl-b", templateVer: 2,
			templateDigest: TemplateBodyDigest(bodyB), templateBody: bodyB,
			maxInput: 3333, maxOutput: 444, maxCost: 7000, secret: "secret-b3",
		},
	}
	seenTenants := map[string]bool{}
	for _, call := range invoker.calls {
		want, ok := expected[call.Job.TenantID]
		if !ok {
			t.Fatalf("unexpected tenant invocation: %s", call.Job.TenantID)
		}
		seenTenants[call.Job.TenantID] = true
		if call.Job.Model != want.model || call.Model != want.model ||
			call.Job.TemplateDigest != want.templateDigest || call.TemplateDigest != want.templateDigest ||
			call.TemplateID != want.templateID || call.TemplateVersion != want.templateVer ||
			call.TemplateBody != want.templateBody ||
			call.MaxInputBytes != want.maxInput || call.MaxOutputTokens != want.maxOutput ||
			call.MaxCostPerCallMicros != want.maxCost || call.Secret != want.secret {
			t.Fatalf("tenant %s invocation mixed fields: model=%s template=%s/%d digest-ok=%v limits=%d/%d/%d secret-ok=%v",
				call.Job.TenantID, call.Model, call.TemplateID, call.TemplateVersion,
				call.TemplateDigest == want.templateDigest, call.MaxInputBytes, call.MaxOutputTokens,
				call.MaxCostPerCallMicros, call.Secret == want.secret)
		}
	}
	if !seenTenants[tenantA] || !seenTenants[tenantB] {
		t.Fatalf("invocations did not cover both tenants: %+v", seenTenants)
	}
}

func TestWorkerTenantModeNoSecretOrTemplateLeakInJobResultOrErrors(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	tenantID, workspaceID := uuid.NewString(), uuid.NewString()
	cfg := tenantConfigFor(t, tenantID, workspaceID, 3, "https://tenant.example.com/v1", "model-a", "file:/secrets/a3")
	secret := "tenant-secret-plaintext-xyz"
	templateBody := cfg.Templates[0].Body
	var logBuf bytes.Buffer
	oldLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, nil)))
	defer slog.SetDefault(oldLogger)

	gate := newTenantGateFake()
	gate.setScope(tenantID, workspaceID, tenantScopeFor(cfg, 2))
	secrets := &tenantSecrets{values: map[string]string{"file:/secrets/a3": secret}}
	var worker *Worker
	var trackingDump string
	invoker := &fakeInvoker{invoke: func(_ context.Context, _ Invocation) (Result, error) {
		worker.mu.Lock()
		trackingDump = fmt.Sprintf("%+v", worker.active)
		worker.mu.Unlock()
		return Result{ProviderStatus: 200, Output: []byte(`{"items":[]}`), UsageKnown: true, CostMicros: 0}, nil
	}}
	writer := &fakeWriter{}
	worker, _ = newTenantWorkerHarness(t, gate, secrets, invoker, writer)
	acker := &fakeAcker{}
	worker.acker = acker
	job := tenantJob(t, tenantID, workspaceID, cfg, 2, now)
	jobJSON, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("marshal job: %v", err)
	}
	jobSurface := fmt.Sprintf("%+v %s", job, string(jobJSON))
	for _, forbidden := range []string{secret, templateBody, cfg.BaseURL, cfg.SecretRef} {
		if strings.Contains(jobSurface, forbidden) {
			t.Fatalf("job/queue payload leaked config material %q: %s", forbidden, jobSurface)
		}
	}
	if err := worker.Process(context.Background(), job); err != nil {
		t.Fatalf("process: %v", err)
	}
	written := writer.writes[0]
	resultSurface := fmt.Sprintf("%+v %+v", written, writer.results[0])
	for name, surface := range map[string]string{
		"job/queue":       jobSurface,
		"worker tracking": trackingDump,
		"logs":            logBuf.String(),
		"write-back":      resultSurface,
	} {
		for _, forbidden := range []string{secret, templateBody, cfg.BaseURL, cfg.SecretRef} {
			if strings.Contains(surface, forbidden) {
				t.Fatalf("%s leaked %q: %s", name, forbidden, surface)
			}
		}
	}

	// Error paths never echo credentials, templates or raw provider text.
	gate.mu.Lock()
	gate.writeErr = errors.New("write denied")
	gate.mu.Unlock()
	rawProviderErr := errors.New("provider saw " + secret + " while rendering " + templateBody + " at " + cfg.BaseURL)
	badInvoker := &fakeInvoker{invoke: func(_ context.Context, _ Invocation) (Result, error) {
		return Result{}, rawProviderErr
	}}
	badWriter := &fakeWriter{}
	badWorker, _ := newTenantWorkerHarness(t, gate, secrets, badInvoker, badWriter)
	badAcker := &fakeAcker{}
	badWorker.acker = badAcker
	err = badWorker.Process(context.Background(), tenantJob(t, tenantID, workspaceID, cfg, 2, now))
	if err == nil {
		t.Fatal("expected invocation failure")
	}
	if !errors.Is(err, ErrInvocationFailed) {
		t.Fatalf("invoker error = %v, want fixed ErrInvocationFailed", err)
	}
	if len(badAcker.errs) != 1 || !errors.Is(badAcker.errs[0], ErrInvocationFailed) {
		t.Fatalf("acker error = %v, want fixed ErrInvocationFailed", badAcker.errs)
	}
	errorSurface := err.Error() + " " + badAcker.errs[0].Error()
	for _, forbidden := range []string{secret, templateBody, cfg.BaseURL, cfg.SecretRef, "provider saw"} {
		if strings.Contains(errorSurface, forbidden) {
			t.Fatalf("worker error leaked raw provider/config material %q: %s", forbidden, errorSurface)
		}
	}
	if badWriter.count() != 0 {
		t.Fatalf("failed invocation produced %d write-backs", badWriter.count())
	}
}
